// Package lmdetector loads verified reference bundles and runs the pinned SDK's
// offline fingerprint analysis. Fingerprints are not model identity attestations.
package lmdetector

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	lmfpd "github.com/Ikaleio/lm-detector/sdk/go"
)

const (
	SDKVersion   = "v0.2.1-0.20261118004648-33fb43f26670"
	EngineCommit = "33fb43f26670be0ed7817ab13e5c4c4731ccb76a"

	ProbabilityStatusPartialEstimated = "partial_estimated"
)

var ErrNotReady = errors.New("lm-detector reference bundle is not loaded")

type Challenge = lmfpd.Challenge
type Output = lmfpd.Output
type Analysis = lmfpd.Analysis
type Candidate = lmfpd.AnalysisResult

// Snapshot is immutable and safe to keep for an entire detection round, even
// while a new bundle is activated. The SDK detector never escapes this package.
type Snapshot struct {
	detector            *lmfpd.Detector
	metadata            Metadata
	probabilityTau      float64
	probabilityTauValid bool
}

func GenerateChallenges(count int) ([]Challenge, error) { return lmfpd.GenerateChallenges(count) }
func ParseNumbers(text string) []int                    { return lmfpd.ParseNumbers(text) }

func (s *Snapshot) Metadata() Metadata {
	if s == nil {
		return Metadata{}
	}
	m := s.metadata
	m.Models = append([]Model(nil), m.Models...)
	return m
}

// Analyze only scores saved outputs. The caller must leave Text empty for
// cancelled/interrupted requests; normal completion and the reference protocol's
// target-count stopping rule are eligible. It must not stop at the minimum count.
func (s *Snapshot) Analyze(outputs []Output) (*Analysis, error) {
	if s == nil || s.detector == nil {
		return nil, ErrNotReady
	}
	analysis, err := s.detector.Analyze(outputs, false)
	if err != nil {
		return nil, err
	}
	// The SDK reuses this one pointer from its detector. Detach it so callers
	// cannot mutate the snapshot through a returned analysis.
	if analysis.Calibration != nil && analysis.Calibration.SHA256 != nil {
		hash := *analysis.Calibration.SHA256
		analysis.Calibration.SHA256 = &hash
	}
	return analysis, nil
}

// AnalyzeWithProbabilities adds relative estimates for one or two valid outputs.
// Three valid outputs retain the SDK's original calibration and ranking.
func (s *Snapshot) AnalyzeWithProbabilities(outputs []Output) (*Analysis, error) {
	analysis, err := s.Analyze(outputs)
	if err != nil {
		return nil, err
	}
	s.applyPartialProbabilities(analysis)
	return analysis, nil
}

// readProbabilityTemperature reads only the header of an already verified binary.
// The SDK remains responsible for decoding and validating the ranker weights.
func readProbabilityTemperature(data []byte, models []Model) (float64, bool) {
	if len(data) < 4 {
		return 0, false
	}
	headerLength := uint64(binary.LittleEndian.Uint32(data[:4]))
	if headerLength > uint64(len(data)-4) {
		return 0, false
	}
	header := data[4 : 4+int(headerLength)]
	if err := rejectDuplicateKeys(header); err != nil {
		return 0, false
	}
	var raw struct {
		BaseSHA256            string   `json:"base_sha256"`
		SourceReferenceSHA256 string   `json:"source_reference_sha256"`
		ModelIDs              []string `json:"model_ids"`
		Calibration           *struct {
			Schema  string  `json:"schema"`
			Method  string  `json:"method"`
			Tau     float64 `json:"tau"`
			Binding *struct {
				BaseSHA256      string   `json:"base_sha256"`
				ReferenceSHA256 string   `json:"reference_sha256"`
				ModelIDs        []string `json:"model_ids"`
			} `json:"binding"`
		} `json:"calibration"`
	}
	if err := json.Unmarshal(header, &raw); err != nil {
		return 0, false
	}
	c := raw.Calibration
	if c == nil || c.Binding == nil || c.Schema != "shared-confidence-v2" || c.Method != "ranking-temperature" ||
		math.IsNaN(c.Tau) || math.IsInf(c.Tau, 0) || c.Tau < .001 || c.Tau > 1000 ||
		raw.BaseSHA256 == "" || raw.SourceReferenceSHA256 == "" ||
		c.Binding.BaseSHA256 != raw.BaseSHA256 || c.Binding.ReferenceSHA256 != raw.SourceReferenceSHA256 ||
		len(models) == 0 || len(raw.ModelIDs) != len(models) || !slices.Equal(c.Binding.ModelIDs, raw.ModelIDs) {
		return 0, false
	}
	for i, model := range models {
		if raw.ModelIDs[i] != model.ID {
			return 0, false
		}
	}
	return c.Tau, true
}

func (s *Snapshot) applyPartialProbabilities(analysis *Analysis) bool {
	if s == nil || !s.probabilityTauValid || math.IsNaN(s.probabilityTau) || math.IsInf(s.probabilityTau, 0) ||
		s.probabilityTau < .001 || s.probabilityTau > 1000 || analysis == nil || analysis.Decision != "partial" ||
		(analysis.UsedOutputs != 1 && analysis.UsedOutputs != 2) || len(analysis.Results) == 0 ||
		len(analysis.Results) != len(s.metadata.Models) || analysis.Prediction != analysis.Results[0].Model {
		return false
	}
	remaining := make(map[string]bool, len(s.metadata.Models))
	for _, model := range s.metadata.Models {
		if remaining[model.ID] {
			return false
		}
		remaining[model.ID] = true
	}
	maximum := math.Inf(-1)
	for _, result := range analysis.Results {
		if !remaining[result.Model] || math.IsNaN(result.Score) || math.IsInf(result.Score, 0) {
			return false
		}
		delete(remaining, result.Model)
		maximum = math.Max(maximum, result.Score)
	}
	probabilities := make([]float64, len(analysis.Results))
	sum := 0.0
	for i, result := range analysis.Results {
		// Subtract before multiplying: finite extreme scores may yield -Inf,
		// whose zero weight is valid. The maximum always contributes one.
		weight := math.Exp(s.probabilityTau * (result.Score - maximum))
		if math.IsNaN(weight) || math.IsInf(weight, 0) {
			return false
		}
		probabilities[i] = weight
		sum += weight
	}
	if math.IsNaN(sum) || math.IsInf(sum, 0) || sum <= 0 {
		return false
	}
	for i := range probabilities {
		probabilities[i] /= sum
		if math.IsNaN(probabilities[i]) || math.IsInf(probabilities[i], 0) || probabilities[i] < 0 || probabilities[i] > 1 {
			return false
		}
	}
	// Commit only after validating the complete candidate distribution.
	for i := range analysis.Results {
		analysis.Results[i].Probability = &probabilities[i]
	}
	analysis.Probability = analysis.Results[0].Probability
	analysis.ProbabilityStatus = ProbabilityStatusPartialEstimated
	return true
}

// loadSDK uses only a local directory, never the SDK's remote cache or transport.
func loadSDK(ctx context.Context, dir string) (d *lmfpd.Detector, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			d, err = nil, fmt.Errorf("invalid detector binary: %v", recovered)
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d, err = lmfpd.Load(ctx, lmfpd.LoadOptions{Sources: []string{dir}})
	if err != nil {
		return nil, err
	}
	// SDK Load verifies metadata binding but does not exercise the numerical
	// ranker. Reject malformed heads before a candidate becomes active.
	check, err := d.Analyze([]lmfpd.Output{{
		Text:          strings.Repeat("47, 203, 12, 289, 156, 84, 231, 19, 312, 105, ", 30),
		ExpectedCount: 300,
	}}, false)
	if err != nil || check == nil || check.Decision != "partial" || len(check.Results) == 0 {
		return nil, errors.New("reference detector cannot score saved outputs")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return d, nil
}
