package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

const (
	IntelligenceEngineLMDetector                  = "lm-detector"
	intelligenceNamespace                         = "intelligence:engines:"
	intelligenceLMPrefix                          = intelligenceNamespace + IntelligenceEngineLMDetector + ":"
	IntelligenceDetectionLMDetectorConfigExtraKey = "intelligence_detection_lm_detector_config"
)

// IntelligenceDetector is a static, stateless adapter. A round owns its samples
// and immutable reference snapshot; adapters never dispatch provider requests.
type IntelligenceDetector interface {
	ID() string
	AccountConfigKey() string
	RuleDigest(OpenAIIntelligenceDetectionConfig, OpenAIIntelligenceDetectionRule) string
	ResolveTargets(context.Context, *SettingService, *Account, OpenAIIntelligenceDetectionConfig, bool, bool) ([]IntelligenceAccountTarget, error)
	ResolveRule(OpenAIIntelligenceDetectionConfig, OpenAIIntelligenceDetectionRule, IntelligenceAccountTarget) OpenAIIntelligenceDetectionRule
	PrepareConfig(context.Context, *SettingService, OpenAIIntelligenceDetectionConfig) error
	NewRound(IntelligenceAccountTarget, time.Time, string) IntelligenceRound
	Interrupt(IntelligenceResult, string) IntelligenceResult
	Statuses(context.Context, *SettingService, *IntelligenceStore, []*Account, OpenAIIntelligenceDetectionConfig) map[int64]*IntelligenceStatus
	Previous(context.Context, *IntelligenceStore, IntelligenceTarget) (*IntelligenceModel, error)
	PreviousMany(context.Context, *IntelligenceStore, []IntelligenceTarget) ([]*IntelligenceModel, error)
	PrepareRound(context.Context, *OpenAIIntelligenceService, OpenAIIntelligenceDetectionConfig) error
	Persist(context.Context, *OpenAIIntelligenceService, IntelligenceAccountTarget, *IntelligenceModel, IntelligenceResult) (IntelligenceResult, bool, string)
	Blocked(context.Context, *IntelligenceStore, *Account, IntelligenceAccountTarget) bool
	BankStatus(context.Context, *SettingService) LMDetectorBankStatus
	UpdateBank(context.Context, *SettingService, io.ReaderAt, int64) (LMDetectorBankStatus, error)
	ImportFormat() string
}

var intelligenceDetectors = map[string]IntelligenceDetector{
	IntelligenceEngineLMDetector: lmDetector{},
}

func IntelligenceDetectorByID(id string) (IntelligenceDetector, error) {
	detector, ok := intelligenceDetectors[id]
	if !ok {
		return nil, fmt.Errorf("unknown intelligence engine %q", id)
	}
	return detector, nil
}
func intelligenceDetector(id string) IntelligenceDetector {
	if id == "" {
		id = IntelligenceEngineLMDetector
	}
	return intelligenceDetectors[id]
}
func intelligencePrefix(engine string) string {
	if engine == "" {
		engine = IntelligenceEngineLMDetector
	}
	return intelligenceNamespace + engine + ":"
}

// IntelligenceResult preserves the native LM Detector result JSON document.
type IntelligenceResult struct {
	LMDetector *LMDetectorResult
}

func (r IntelligenceResult) MarshalJSON() ([]byte, error) {
	if r.LMDetector != nil {
		return json.Marshal(r.LMDetector)
	}
	return nil, fmt.Errorf("intelligence result must contain exactly one LM Detector result")
}
func (r *IntelligenceResult) UnmarshalJSON(raw []byte) error {
	var header struct {
		Engine string `json:"engine"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return err
	}
	*r = IntelligenceResult{}
	switch header.Engine {
	case IntelligenceEngineLMDetector:
		r.LMDetector = &LMDetectorResult{}
		return json.Unmarshal(raw, r.LMDetector)
	default:
		return fmt.Errorf("unknown intelligence result engine %q", header.Engine)
	}
}
func intelligenceRejectedResult(engine, model, reason string) IntelligenceResult {
	detector := intelligenceDetector(engine)
	if detector == nil {
		detector = lmDetector{}
	}
	round := detector.NewRound(IntelligenceAccountTarget{Target: IntelligenceTarget{Engine: engine, Model: model}, Rule: OpenAIIntelligenceDetectionRule{Model: model}}, time.Now(), "")
	return round.Finish(reason, intelligenceRoundStats{CheckedAt: time.Now().UTC()})
}
func (r IntelligenceResult) reason() string {
	if r.LMDetector != nil {
		return r.LMDetector.Execution.Reason
	}
	return "analysis_failed"
}
func (r IntelligenceResult) terminalStatus(outcome ...string) string {
	if r.LMDetector != nil {
		status := r.LMDetector.Execution.Status
		if status == "cancelled" || status == "failed" {
			return status
		}
		if len(outcome) > 0 && outcome[0] != "" {
			if outcome[0] == "cancelled" {
				return "cancelled"
			}
			return "failed"
		}
		if status == "completed" {
			return "completed"
		}
		return "failed"
	}

	reason := r.reason()
	if len(outcome) > 0 && outcome[0] != "" {
		reason = outcome[0]
	}
	if reason == "cancelled" {
		return "cancelled"
	}
	return "failed"
}

type IntelligenceChallenge struct {
	ID            string
	Prompt        string
	ExpectedCount int
}
type intelligenceRoundStats struct {
	RoundID           string
	CheckedAt         time.Time
	DurationMS        int64
	Samples, Requests int
	Usage             IntelligenceUsage
	TotalCost         *float64
	ResponseModel     string
}
type intelligenceAcceptedSample struct {
	Index         int
	Requests      int
	Challenge     IntelligenceChallenge
	Sample        *IntelligenceSample
	TargetStopped bool
	Parameters    map[string]any
}

// IntelligenceRound is local to one run. Count/Valid may run concurrently and
// must be read-only; Accept/Continue/Finish run serially after request workers.
type IntelligenceRound interface {
	Challenges() ([]IntelligenceChallenge, error)
	AdmissionReason() string
	Count(string) int
	Valid(IntelligenceChallenge, string) bool
	Accept(intelligenceAcceptedSample)
	Continue(int, int) bool
	Finish(string, intelligenceRoundStats) IntelligenceResult
	NormalizeRequest([]byte) ([]byte, error)
}

// IntelligenceAccountCanonicalView detaches the public view from cached rows.
func IntelligenceAccountCanonicalView(account *Account) *Account {
	if account == nil {
		return nil
	}
	return intelligenceSnapshotAccount(account)
}
