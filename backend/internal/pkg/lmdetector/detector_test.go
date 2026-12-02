package lmdetector

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func testSnapshot(t *testing.T, calibrated bool, options ...fixtureOptions) *Snapshot {
	t.Helper()
	manifest, binary := fixtureBundle(t, "2026-11-17T19:37:59Z", calibrated, options...)
	manager, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	archive := completeZIP(t, manifest, binary)
	snapshot, err := manager.ImportZIP(context.Background(), bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func modelLikeOutput() Output {
	return Output{Text: strings.Repeat("47, 203, 12, 289, 156, 84, 231, 19, 312, 105, ", 30), ExpectedCount: 300}
}

func TestAnalysisCannotMutateSnapshot(t *testing.T) {
	snapshot := testSnapshot(t, true)
	outputs := []Output{modelLikeOutput(), modelLikeOutput(), modelLikeOutput()}
	analysis, err := snapshot.Analyze(outputs)
	if err != nil {
		t.Fatal(err)
	}
	original := *analysis.Calibration.SHA256
	*analysis.Calibration.SHA256 = "changed"
	analysis.Results[0].Model = "changed"
	*analysis.Probability = 0
	other, err := snapshot.Analyze(outputs)
	if err != nil {
		t.Fatal(err)
	}
	if *other.Calibration.SHA256 != original || other.Results[0].Model == "changed" || *other.Probability == 0 {
		t.Fatal("analysis mutated the immutable detector")
	}
}

func TestFullAnalysisPreservesLowConfidenceRanking(t *testing.T) {
	for _, tc := range []struct {
		name        string
		scores      []float32
		tau         float64
		prediction  string
		probability float64
	}{
		{"forty_percent", []float32{1, 0, 0}, math.Log(4.0/3) / math.Sqrt(4.5), "synthetic-a", .4},
		{"equal_scores", []float32{0, 0, 0}, 1, "synthetic-a", 1.0 / 3},
		{"same_display_percent", []float32{1, 1.00001, -1}, .1, "synthetic-b", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := testSnapshot(t, true, fixtureOptions{Scores: tc.scores, Tau: &tc.tau})
			outputs := []Output{modelLikeOutput(), modelLikeOutput(), modelLikeOutput()}
			raw, err := snapshot.Analyze(outputs)
			if err != nil {
				t.Fatal(err)
			}
			analysis, err := snapshot.AnalyzeWithProbabilities(outputs)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(raw, analysis) || analysis.Prediction != tc.prediction || analysis.Results[0].Model != tc.prediction || analysis.Probability == nil || *analysis.Probability >= .6 {
				t.Fatalf("low-confidence SDK ranking changed: %+v", analysis)
			}
			if tc.probability > 0 && math.Abs(*analysis.Probability-tc.probability) > 1e-7 {
				t.Fatalf("probability = %v, want %v", *analysis.Probability, tc.probability)
			}
			if tc.name == "equal_scores" {
				for index, candidate := range analysis.Results {
					if candidate.Model != "synthetic-"+string(rune('a'+index)) {
						t.Fatalf("stable tie order changed: %+v", analysis.Results)
					}
				}
			}
			if tc.name == "same_display_percent" && math.Round(*analysis.Results[0].Probability*1000) != math.Round(*analysis.Results[1].Probability*1000) {
				t.Fatal("fixture must share its displayed percentage")
			}
		})
	}
}

func TestOfflineAnalysisContract(t *testing.T) {
	snapshot := testSnapshot(t, true)
	for count := 1; count <= 3; count++ {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			outputs := make([]Output, count)
			for i := range outputs {
				outputs[i] = modelLikeOutput()
			}
			analysis, err := snapshot.Analyze(outputs)
			if err != nil {
				t.Fatal(err)
			}
			want := "partial"
			if count == 3 {
				want = "scored"
			}
			if analysis.Decision != want || analysis.UsedOutputs != count || len(analysis.Results) != 2 {
				t.Fatalf("unexpected result: %+v", analysis)
			}
			if count < 3 {
				if analysis.Probability != nil || analysis.Calibration != nil {
					t.Fatal("partial analysis exposes probability")
				}
				for _, result := range analysis.Results {
					if result.Probability != nil {
						t.Fatal("partial candidate exposes probability")
					}
				}
			} else {
				if analysis.ProbabilityStatus != "reference_calibrated" || analysis.Probability == nil || analysis.Calibration == nil {
					t.Fatal("missing calibrated probability")
				}
				sum := 0.0
				for _, result := range analysis.Results {
					sum += *result.Probability
				}
				if math.Abs(sum-1) > 1e-12 {
					t.Fatal("probabilities do not sum to one")
				}
			}
		})
	}
	var sorted []string
	for i := 1; i <= 300; i++ {
		sorted = append(sorted, strconv.Itoa(i))
	}
	for count := 1; count <= 3; count++ {
		outputs := make([]Output, count)
		for i := range outputs {
			outputs[i] = Output{Text: strings.Join(sorted, ","), ExpectedCount: 300}
		}
		analysis, err := snapshot.Analyze(outputs)
		if err != nil {
			t.Fatal(err)
		}
		if analysis.Decision != "not_model" || len(analysis.Results) != 0 || analysis.Probability != nil || analysis.Prediction != "" {
			t.Fatalf("shape gate must run before partial ranking: %+v", analysis)
		}
	}
	analysis, err := snapshot.Analyze([]Output{{ExpectedCount: 300}, {ExpectedCount: 300}, {ExpectedCount: 300}})
	if err != nil || analysis.Decision != "unscorable" || analysis.UsedOutputs != 0 {
		t.Fatalf("unscorable: %+v, %v", analysis, err)
	}
	for _, outputs := range [][]Output{nil, {{Text: "1", ExpectedCount: 0}}, make([]Output, 4)} {
		if _, err := snapshot.Analyze(outputs); err == nil {
			t.Fatal("invalid output accepted")
		}
	}
	if _, err := (*Snapshot)(nil).Analyze([]Output{modelLikeOutput()}); err != ErrNotReady {
		t.Fatal(err)
	}
}

func TestUncalibratedAndMinimumCounts(t *testing.T) {
	snapshot := testSnapshot(t, false)
	outputs := []Output{modelLikeOutput(), modelLikeOutput(), modelLikeOutput()}
	analysis, err := snapshot.Analyze(outputs)
	if err != nil {
		t.Fatal(err)
	}
	if analysis.Decision != "scored" || analysis.Probability != nil || analysis.Calibration != nil || analysis.ProbabilityStatus != "unavailable" {
		t.Fatalf("uncalibrated result: %+v", analysis)
	}
	output := modelLikeOutput()
	output.ExpectedCount = 301
	output.Text = strings.Repeat("47,203,", 82) // 164 < ceil(.55*301)=166
	analysis, err = snapshot.Analyze([]Output{output})
	if err != nil || analysis.UsedOutputs != 0 || analysis.Diagnostics[0].MinimumNumbers != 166 {
		t.Fatalf("minimum gate: %+v, %v", analysis, err)
	}
	output.Text = strings.Repeat("47,203,", 83)
	analysis, err = snapshot.Analyze([]Output{output})
	if err != nil || analysis.UsedOutputs != 1 {
		t.Fatalf("minimum acceptance: %+v, %v", analysis, err)
	}
}

func TestGenerateChallengesAndParsing(t *testing.T) {
	for range 50 {
		challenges, err := GenerateChallenges(3)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[int]bool{}
		ids := map[string]bool{}
		for _, challenge := range challenges {
			if challenge.ExpectedCount < 292 || challenge.ExpectedCount > 332 || seen[challenge.ExpectedCount] || ids[challenge.ID] || challenge.Prompt == "" {
				t.Fatalf("invalid challenge: %+v", challenge)
			}
			seen[challenge.ExpectedCount], ids[challenge.ID] = true, true
		}
	}
	if _, err := GenerateChallenges(4); err == nil {
		t.Fatal("invalid challenge count accepted")
	}
	numbers := ParseNumbers("intro 12,13 text 47,203,12,289,0,356")
	if len(numbers) != 4 || numbers[0] != 47 || numbers[3] != 289 {
		t.Fatal(numbers)
	}
}

func TestReadProbabilityTemperature(t *testing.T) {
	calibration := func(h map[string]any) map[string]any { return h["calibration"].(map[string]any) }
	binding := func(h map[string]any) map[string]any { return calibration(h)["binding"].(map[string]any) }
	cases := []struct {
		name   string
		mutate func(map[string]any)
		models []Model
		tau    float64
		valid  bool
	}{
		{name: "default", tau: 1, valid: true},
		{name: "minimum", tau: .001, valid: true, mutate: func(h map[string]any) { calibration(h)["tau"] = .001 }},
		{name: "maximum", tau: 1000, valid: true, mutate: func(h map[string]any) { calibration(h)["tau"] = 1000 }},
		{name: "missing calibration", mutate: func(h map[string]any) { delete(h, "calibration") }},
		{name: "null calibration", mutate: func(h map[string]any) { h["calibration"] = nil }},
		{name: "schema", mutate: func(h map[string]any) { calibration(h)["schema"] = "other" }},
		{name: "method", mutate: func(h map[string]any) { calibration(h)["method"] = "other" }},
		{name: "missing tau", mutate: func(h map[string]any) { delete(calibration(h), "tau") }},
		{name: "null tau", mutate: func(h map[string]any) { calibration(h)["tau"] = nil }},
		{name: "string tau", mutate: func(h map[string]any) { calibration(h)["tau"] = "NaN" }},
		{name: "zero tau", mutate: func(h map[string]any) { calibration(h)["tau"] = 0 }},
		{name: "negative tau", mutate: func(h map[string]any) { calibration(h)["tau"] = -1 }},
		{name: "below minimum", mutate: func(h map[string]any) { calibration(h)["tau"] = math.Nextafter(.001, 0) }},
		{name: "above maximum", mutate: func(h map[string]any) { calibration(h)["tau"] = math.Nextafter(1000, math.Inf(1)) }},
		{name: "missing binding", mutate: func(h map[string]any) { delete(calibration(h), "binding") }},
		{name: "null binding", mutate: func(h map[string]any) { calibration(h)["binding"] = nil }},
		{name: "base mismatch", mutate: func(h map[string]any) { binding(h)["base_sha256"] = hashBytes([]byte("other")) }},
		{name: "reference mismatch", mutate: func(h map[string]any) { binding(h)["reference_sha256"] = hashBytes([]byte("other")) }},
		{name: "missing base", mutate: func(h map[string]any) { delete(h, "base_sha256"); delete(binding(h), "base_sha256") }},
		{name: "missing reference", mutate: func(h map[string]any) { delete(h, "source_reference_sha256"); delete(binding(h), "reference_sha256") }},
		{name: "binding model order", mutate: func(h map[string]any) {
			binding(h)["model_ids"] = []string{"synthetic-b", "synthetic-a", "synthetic-c"}
		}},
		{name: "binding model count", mutate: func(h map[string]any) { binding(h)["model_ids"] = []string{"synthetic-a"} }},
		{name: "missing model IDs", mutate: func(h map[string]any) { delete(h, "model_ids"); delete(binding(h), "model_ids") }},
		{name: "snapshot model count", models: []Model{{ID: "synthetic-a"}}},
		{name: "snapshot model order", models: []Model{{ID: "synthetic-b"}, {ID: "synthetic-a"}, {ID: "synthetic-c"}}},
		{name: "snapshot model identity", models: []Model{{ID: "synthetic-a"}, {ID: "synthetic-b"}, {ID: "unknown"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, data := fixtureBundle(t, "2026-11-17T19:37:59Z", true,
				fixtureOptions{Scores: []float32{1, 0, -1}, MutateHeader: tc.mutate})
			models := tc.models
			if models == nil {
				models = []Model{{ID: "synthetic-a"}, {ID: "synthetic-b"}, {ID: "synthetic-c"}}
			}
			tau, valid := readProbabilityTemperature(data, models)
			if valid != tc.valid || tau != tc.tau {
				t.Fatalf("temperature = (%v, %v), want (%v, %v)", tau, valid, tc.tau, tc.valid)
			}
		})
	}

	_, data := fixtureBundle(t, "2026-11-17T19:37:59Z", true)
	headerLength := int(binary.LittleEndian.Uint32(data[:4]))
	header := string(data[4 : 4+headerLength])
	pack := func(header string) []byte {
		data := make([]byte, 4+len(header))
		binary.LittleEndian.PutUint32(data, uint32(len(header)))
		copy(data[4:], header)
		return data
	}
	malformed := map[string][]byte{
		"empty": nil, "short": {1, 2, 3}, "length overflow": {255, 255, 255, 255},
		"length beyond data": {2, 0, 0, 0, '{'}, "empty header": {0, 0, 0, 0},
		"invalid JSON": pack("{"), "null JSON": pack("null"), "array JSON": pack("[]"),
		"trailing JSON":         pack(header + "{}"),
		"duplicate root":        pack(strings.Replace(header, `"base_sha256":`, `"base_sha256":"duplicate","base_sha256":`, 1)),
		"duplicate calibration": pack(strings.Replace(header, `"tau":1`, `"tau":2,"tau":1`, 1)),
		"duplicate binding":     pack(strings.Replace(header, `"reference_sha256":`, `"reference_sha256":"duplicate","reference_sha256":`, 1)),
		"infinite tau":          pack(strings.Replace(header, `"tau":1`, `"tau":1e1000`, 1)),
		"NaN tau":               pack(strings.Replace(header, `"tau":1`, `"tau":NaN`, 1)),
	}
	models := []Model{{ID: "synthetic-a"}, {ID: "synthetic-b"}}
	for name, data := range malformed {
		t.Run(name, func(t *testing.T) {
			if tau, valid := readProbabilityTemperature(data, models); valid || tau != 0 {
				t.Fatalf("malformed header accepted: (%v, %v)", tau, valid)
			}
		})
	}
	if _, valid := readProbabilityTemperature(pack(header), models); !valid {
		t.Fatal("temperature reader requires weight data")
	}
	if _, valid := readProbabilityTemperature(data, nil); valid {
		t.Fatal("temperature accepted without snapshot models")
	}
}

func TestAnalyzeWithProbabilities(t *testing.T) {
	tau := 2.0
	snapshot := testSnapshot(t, true, fixtureOptions{Scores: []float32{1, 0, -1, -2}, Tau: &tau})
	invalid := Output{ExpectedCount: 300}
	for _, outputs := range [][]Output{
		{modelLikeOutput()}, {modelLikeOutput(), modelLikeOutput()},
		{invalid, modelLikeOutput(), invalid}, {modelLikeOutput(), invalid, modelLikeOutput()},
		{modelLikeOutput(), modelLikeOutput(), modelLikeOutput()},
	} {
		t.Run(strconv.Itoa(len(outputs))+"-"+strconv.Itoa(len(ParseNumbers(outputs[0].Text))), func(t *testing.T) {
			raw, err := snapshot.Analyze(outputs)
			if err != nil {
				t.Fatal(err)
			}
			analysis, err := snapshot.AnalyzeWithProbabilities(outputs)
			if err != nil {
				t.Fatal(err)
			}
			if raw.UsedOutputs == 3 {
				if !reflect.DeepEqual(raw, analysis) {
					t.Fatalf("complete result differs from SDK: %+v", analysis)
				}
				return
			}
			if analysis.Decision != "partial" || analysis.UsedOutputs != raw.UsedOutputs || analysis.Calibration != nil ||
				analysis.ProbabilityStatus != ProbabilityStatusPartialEstimated || analysis.Probability == nil || len(analysis.Results) != 4 {
				t.Fatalf("invalid partial result: %+v", analysis)
			}
			sum := 0.0
			denominator := 0.0
			for _, candidate := range raw.Results {
				denominator += math.Exp(tau * (candidate.Score - raw.Results[0].Score))
			}
			for i, candidate := range analysis.Results {
				want := math.Exp(tau*(candidate.Score-analysis.Results[0].Score)) / denominator
				if candidate.Probability == nil || math.Abs(*candidate.Probability-want) > 1e-12 {
					t.Fatalf("candidate %d probability = %v, want %v", i, candidate.Probability, want)
				}
				sum += *candidate.Probability
			}
			if math.Abs(sum-1) > 1e-12 || *analysis.Probability != *analysis.Results[0].Probability {
				t.Fatal("partial probabilities are not normalized")
			}
			// Every other SDK field, including ranking, evidence and scope, stays intact.
			analysis.Probability, analysis.ProbabilityStatus = raw.Probability, raw.ProbabilityStatus
			for i := range analysis.Results {
				analysis.Results[i].Probability = nil
			}
			if !reflect.DeepEqual(raw, analysis) {
				t.Fatal("partial probabilities changed SDK scoring fields")
			}
		})
	}
}

func TestEnhancedAnalysisPreservesUnavailableAndErrors(t *testing.T) {
	var sorted []string
	for i := 1; i <= 300; i++ {
		sorted = append(sorted, strconv.Itoa(i))
	}
	for _, calibrated := range []bool{false, true} {
		snapshot := testSnapshot(t, calibrated)
		cases := [][]Output{
			nil, {{Text: "1", ExpectedCount: 0}}, make([]Output, 4),
			{{ExpectedCount: 300}}, {{Text: strings.Join(sorted, ","), ExpectedCount: 300}},
			{modelLikeOutput(), modelLikeOutput(), modelLikeOutput()},
		}
		if !calibrated {
			cases = append(cases, []Output{modelLikeOutput()}, []Output{modelLikeOutput(), modelLikeOutput()})
		}
		for _, outputs := range cases {
			raw, rawErr := snapshot.Analyze(outputs)
			analysis, err := snapshot.AnalyzeWithProbabilities(outputs)
			if !reflect.DeepEqual(raw, analysis) || !reflect.DeepEqual(rawErr, err) {
				t.Fatalf("enhanced result changed original semantics: raw=%+v/%v, enhanced=%+v/%v", raw, rawErr, analysis, err)
			}
		}
	}
	if _, err := (*Snapshot)(nil).AnalyzeWithProbabilities([]Output{modelLikeOutput()}); err != ErrNotReady {
		t.Fatal(err)
	}
}

func partialAnalysis(scores ...float64) (*Snapshot, *Analysis) {
	snapshot := &Snapshot{probabilityTau: 2, probabilityTauValid: true}
	analysis := &Analysis{Decision: "partial", UsedOutputs: 1, ProbabilityStatus: "unavailable"}
	for i, score := range scores {
		id := "model-" + strconv.Itoa(i)
		snapshot.metadata.Models = append(snapshot.metadata.Models, Model{ID: id})
		analysis.Results = append(analysis.Results, Candidate{Model: id, Score: score})
	}
	if len(analysis.Results) > 0 {
		analysis.Prediction = analysis.Results[0].Model
	}
	return snapshot, analysis
}

func TestApplyPartialProbabilitiesNumericalStability(t *testing.T) {
	denominator := 1 + math.Exp(-2) + math.Exp(-4) + math.Exp(-6)
	for _, tc := range []struct {
		name   string
		scores []float64
		want   []float64
	}{
		{"all candidates", []float64{2, 1, 0, -1}, []float64{1 / denominator, math.Exp(-2) / denominator, math.Exp(-4) / denominator, math.Exp(-6) / denominator}},
		{"ties", []float64{7, 7, 7, 7}, []float64{.25, .25, .25, .25}},
		{"positive extremes", []float64{math.MaxFloat64, math.MaxFloat64, 0}, []float64{.5, .5, 0}},
		{"subtraction overflow", []float64{math.MaxFloat64, -math.MaxFloat64}, []float64{1, 0}},
		{"negative extremes", []float64{-math.MaxFloat64, -math.MaxFloat64}, []float64{.5, .5}},
		{"tiny finite scores", []float64{math.SmallestNonzeroFloat64, 0, -math.SmallestNonzeroFloat64}, []float64{1.0 / 3, 1.0 / 3, 1.0 / 3}},
		{"single candidate", []float64{123}, []float64{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot, analysis := partialAnalysis(tc.scores...)
			if !snapshot.applyPartialProbabilities(analysis) {
				t.Fatal("valid distribution rejected")
			}
			sum := 0.0
			seen := map[*float64]bool{}
			for i, result := range analysis.Results {
				if result.Probability == nil || math.IsNaN(*result.Probability) || math.IsInf(*result.Probability, 0) ||
					math.Abs(*result.Probability-tc.want[i]) > 1e-12 || seen[result.Probability] ||
					result.Model != snapshot.metadata.Models[i].ID || result.Score != tc.scores[i] {
					t.Fatalf("invalid candidate %d: %+v", i, result)
				}
				seen[result.Probability] = true
				sum += *result.Probability
			}
			if math.Abs(sum-1) > 1e-12 || analysis.Probability == nil || *analysis.Probability != tc.want[0] ||
				analysis.Calibration != nil || analysis.Decision != "partial" || analysis.UsedOutputs != 1 ||
				analysis.ProbabilityStatus != ProbabilityStatusPartialEstimated {
				t.Fatalf("invalid distribution: %+v", analysis)
			}
		})
	}
	// The helper must preserve the SDK's supplied order, even with a later maximum.
	snapshot, analysis := partialAnalysis(0, 2, 1)
	analysis.UsedOutputs = 2
	if !snapshot.applyPartialProbabilities(analysis) || analysis.UsedOutputs != 2 ||
		analysis.ProbabilityStatus != ProbabilityStatusPartialEstimated || analysis.Results[0].Model != "model-0" ||
		*analysis.Probability != *analysis.Results[0].Probability || *analysis.Results[1].Probability <= *analysis.Probability {
		t.Fatal("probability computation changed candidate order")
	}
}

func TestApplyPartialProbabilitiesRejectsAtomically(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Snapshot, *Analysis)
	}{
		{"missing temperature", func(s *Snapshot, _ *Analysis) { s.probabilityTauValid = false }},
		{"NaN temperature", func(s *Snapshot, _ *Analysis) { s.probabilityTau = math.NaN() }},
		{"infinite temperature", func(s *Snapshot, _ *Analysis) { s.probabilityTau = math.Inf(1) }},
		{"negative infinite temperature", func(s *Snapshot, _ *Analysis) { s.probabilityTau = math.Inf(-1) }},
		{"zero temperature", func(s *Snapshot, _ *Analysis) { s.probabilityTau = 0 }},
		{"temperature below minimum", func(s *Snapshot, _ *Analysis) { s.probabilityTau = math.Nextafter(.001, 0) }},
		{"temperature above maximum", func(s *Snapshot, _ *Analysis) { s.probabilityTau = math.Nextafter(1000, math.Inf(1)) }},
		{"empty candidates", func(_ *Snapshot, a *Analysis) { a.Results = nil }},
		{"truncated candidates", func(_ *Snapshot, a *Analysis) { a.Results = a.Results[:2] }},
		{"extra candidate", func(_ *Snapshot, a *Analysis) { a.Results = append(a.Results, Candidate{Model: "other"}) }},
		{"duplicate candidate", func(_ *Snapshot, a *Analysis) { a.Results[2].Model = a.Results[1].Model }},
		{"unknown candidate", func(_ *Snapshot, a *Analysis) { a.Results[2].Model = "other" }},
		{"duplicate snapshot model", func(s *Snapshot, _ *Analysis) { s.metadata.Models[2].ID = s.metadata.Models[1].ID }},
		{"unknown snapshot model", func(s *Snapshot, _ *Analysis) { s.metadata.Models[2].ID = "other" }},
		{"NaN score", func(_ *Snapshot, a *Analysis) { a.Results[2].Score = math.NaN() }},
		{"infinite score", func(_ *Snapshot, a *Analysis) { a.Results[2].Score = math.Inf(1) }},
		{"negative infinite score", func(_ *Snapshot, a *Analysis) { a.Results[2].Score = math.Inf(-1) }},
		{"prediction mismatch", func(_ *Snapshot, a *Analysis) { a.Prediction = "model-1" }},
		{"empty prediction", func(_ *Snapshot, a *Analysis) { a.Prediction = "" }},
		{"no valid outputs", func(_ *Snapshot, a *Analysis) { a.UsedOutputs = 0 }},
		{"three valid outputs", func(_ *Snapshot, a *Analysis) { a.UsedOutputs = 3 }},
		{"too many valid outputs", func(_ *Snapshot, a *Analysis) { a.UsedOutputs = 4 }},
		{"scored", func(_ *Snapshot, a *Analysis) { a.Decision = "scored" }},
		{"not model", func(_ *Snapshot, a *Analysis) { a.Decision = "not_model" }},
		{"unscorable", func(_ *Snapshot, a *Analysis) { a.Decision = "unscorable" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot, analysis := partialAnalysis(2, 1, 0)
			tc.mutate(snapshot, analysis)
			before := *analysis
			before.Results = append([]Candidate(nil), analysis.Results...)
			if snapshot.applyPartialProbabilities(analysis) {
				t.Fatal("invalid distribution accepted")
			}
			// Normalize NaN only in comparison copies, retaining an exact field check.
			after := *analysis
			after.Results = append([]Candidate(nil), analysis.Results...)
			for i := range before.Results {
				if math.IsNaN(before.Results[i].Score) && math.IsNaN(after.Results[i].Score) {
					before.Results[i].Score, after.Results[i].Score = 0, 0
				}
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatal("rejected calculation partially changed the analysis")
			}
		})
	}
	_, analysis := partialAnalysis(1)
	if (*Snapshot)(nil).applyPartialProbabilities(analysis) || (&Snapshot{}).applyPartialProbabilities(nil) {
		t.Fatal("nil input accepted")
	}
}

func TestEnhancedAnalysisIsolation(t *testing.T) {
	tau := 3.0
	snapshot := testSnapshot(t, true, fixtureOptions{Scores: []float32{2, 1, 0}, Tau: &tau})
	outputs := []Output{modelLikeOutput(), modelLikeOutput()}
	baseline, err := snapshot.AnalyzeWithProbabilities(outputs)
	if err != nil {
		t.Fatal(err)
	}
	metadata := snapshot.Metadata()
	metadata.Models[0].ID = "changed"
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 3 {
				analysis, err := snapshot.AnalyzeWithProbabilities(outputs)
				if err != nil || !reflect.DeepEqual(baseline, analysis) {
					t.Errorf("analysis changed between calls: %+v, %v", analysis, err)
					return
				}
				*analysis.Results[1].Probability = -1
				if *analysis.Results[0].Probability < 0 || *analysis.Results[2].Probability < 0 {
					t.Error("candidate probability pointers alias")
				}
				*analysis.Probability = -1
				analysis.Results[0].Model = "changed"
			}
		}()
	}
	wg.Wait()
	if snapshot.probabilityTau != tau || !snapshot.probabilityTauValid {
		t.Fatal("analysis mutated snapshot temperature")
	}
	one := testSnapshot(t, true, fixtureOptions{Scores: []float32{1}})
	analysis, err := one.AnalyzeWithProbabilities([]Output{modelLikeOutput()})
	if err != nil || analysis.Probability == nil || *analysis.Probability != 1 || len(analysis.Results) != 1 {
		t.Fatalf("single-candidate estimate: %+v, %v", analysis, err)
	}
}
