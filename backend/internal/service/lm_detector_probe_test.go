package service

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/lmdetector"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/stretchr/testify/require"
)

func intelligenceLMFixture(t *testing.T) (*lmdetector.Snapshot, []lmdetector.Output) {
	t.Helper()
	manager, err := lmdetector.NewManager(t.TempDir())
	require.NoError(t, err)
	archive := lmTestZIP(t, "2026-11-17T19:37:59Z", true)
	snapshot, err := manager.ImportZIP(context.Background(), bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	outputs := make([]lmdetector.Output, intelligenceSamples)
	for i := range outputs {
		outputs[i] = lmdetector.Output{Text: intelligenceRoundTextForFixture(), ExpectedCount: 310}
	}
	return snapshot, outputs
}
func intelligenceRoundTextForFixture() string {
	return strings.Repeat("47, 203, 12, 289, 156, 84, 231, 19, 312, 105, ", 31)
}

// A compact test observation lets transport regressions inspect execution,
// scoring and cost independently without exposing a second production result type.
type intelligenceProbeObservation struct {
	*LMDetectorResult
	Category, Reason, Verdict string
	UsedOutputs, Samples      int
	Diagnostics               []LMDetectorSample
	AffectsBlocking, Passed   bool
}

func (r intelligenceProbeObservation) MarshalJSON() ([]byte, error) {
	return json.Marshal(r.LMDetectorResult)
}

func observeLMProbe(result IntelligenceResult) intelligenceProbeObservation {
	native := result.LMDetector
	observation := intelligenceProbeObservation{LMDetectorResult: native, Category: native.Execution.Reason, Reason: native.Execution.Reason, UsedOutputs: native.Analysis.ValidSamples, Samples: native.Execution.CompletedSamples, Diagnostics: native.Samples}
	if native.Prediction != "" {
		observation.Verdict = native.Comparison.Status
	}
	if observation.Category == "" {
		observation.Category = native.Comparison.Status
	}
	observation.AffectsBlocking = native.Policy.Applied
	observation.Passed = native.Comparison.Status == "match"
	return observation
}
func (s *AccountTestService) probeLMForTest(ctx context.Context, account *Account, model string, rule OpenAIIntelligenceDetectionRule, banks ...*lmdetector.Snapshot) intelligenceProbeObservation {
	return s.probeLMEventsForTest(ctx, account, model, rule, nil, banks...)
}
func (s *AccountTestService) probeLMEventsForTest(ctx context.Context, account *Account, model string, rule OpenAIIntelligenceDetectionRule, emit IntelligenceEventSink, banks ...*lmdetector.Snapshot) intelligenceProbeObservation {
	return s.probeLMGuardedForTest(ctx, account, model, rule, emit, nil, banks...)
}
func (s *AccountTestService) probeLMGuardedForTest(ctx context.Context, account *Account, model string, rule OpenAIIntelligenceDetectionRule, emit IntelligenceEventSink, guard func(context.Context) error, banks ...*lmdetector.Snapshot) intelligenceProbeObservation {
	return s.probeLMBudgetForTest(ctx, account, model, rule, emit, guard, intelligenceSampleBudget{intelligenceSampleTimeout, intelligenceSampleExtendedTimeout}, banks...)
}
func (s *AccountTestService) probeLMBudgetForTest(ctx context.Context, account *Account, model string, rule OpenAIIntelligenceDetectionRule, emit IntelligenceEventSink, guard func(context.Context) error, budget intelligenceSampleBudget, banks ...*lmdetector.Snapshot) intelligenceProbeObservation {
	var snapshot *lmdetector.Snapshot
	if len(banks) == 1 {
		snapshot = banks[0]
	}
	target := IntelligenceAccountTarget{Target: IntelligenceTarget{Engine: IntelligenceEngineLMDetector, Model: model}, Rule: rule, LMBank: snapshot}
	if snapshot != nil && !rule.expectedResolved {
		cfg := DefaultOpenAIIntelligenceDetectionConfig()
		cfg.ParallelRequests, cfg.LooseMode = rule.parallelRequests, rule.looseMode
		if rule.samplingConfigResolved {
			cfg.MatchPassRate, cfg.MismatchPassRate = rule.matchPassRate, rule.mismatchPassRate
			cfg.RequestErrorRetryCount = rule.requestErrorRetryCount
		}
		target.Rule = (&SettingService{}).lmResolvedRule(rule, cfg, snapshot)
	}
	round := lmDetector{}.NewRound(target, time.Now(), "")
	return observeLMProbe(s.executeIntelligenceProbe(ctx, account, model, target.Rule, emit, guard, budget, round))
}

type intelligenceConcurrentHTTP struct {
	do func(*http.Request, string, int64, int) (*http.Response, error)
}

func (h *intelligenceConcurrentHTTP) Do(r *http.Request, p string, id int64, n int) (*http.Response, error) {
	if err := proberequest.Acquire(r.Context()); err != nil {
		return nil, err
	}
	response, err := h.do(r, p, id, n)
	proberequest.ObserveResponse(r.Context(), response)
	return response, err
}
func (h *intelligenceConcurrentHTTP) DoWithTLS(r *http.Request, p string, id int64, n int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return h.Do(r, p, id, n)
}

type lmTestRecord struct {
	IntelligenceModel
	History []intelligenceProbeObservation
}

func (s *IntelligenceStore) testLMRecord(ctx context.Context, t IntelligenceTarget) (*lmTestRecord, error) {
	latest, err := s.lmLatest(ctx, t)
	if err != nil {
		return nil, err
	}
	task := s.lmRunningTask(ctx, t)
	if latest == nil && task == nil {
		return nil, nil
	}
	record := &lmTestRecord{IntelligenceModel: IntelligenceModel{Model: t.Model, RequestModel: t.RequestModel, Latest: latest}}
	history, err := s.lmHistory(ctx, t.AccountID)
	if err != nil {
		return nil, err
	}
	for _, r := range history {
		if r.RequestModel == t.RequestModel && r.UpstreamModel == t.Model && r.RuleDigest == t.RuleDigest {
			record.History = append(record.History, observeLMProbe(IntelligenceResult{LMDetector: &r}))
		}
	}
	sort.SliceStable(record.History, func(i, j int) bool { return record.History[i].CheckedAt.Before(record.History[j].CheckedAt) })
	if latest != nil {
		record.LastAttemptAt = latest.CheckedAt
	}
	record.Blocked = s.lmCooldown(ctx, t) != nil
	if task != nil {
		record.Running = true
		record.TaskID = task.TaskID
		record.TaskSource = task.Source
		record.TaskRequestModel = task.RequestModel
		record.TaskUpstreamModel = task.UpstreamModel
	}
	return record, nil
}
func seedLMTestCooldown(t *testing.T, store *IntelligenceStore, target IntelligenceAccountTarget, cfg OpenAIIntelligenceDetectionConfig) {
	t.Helper()
	until := time.Now().Add(2 * time.Duration(cfg.IntervalMinutes) * time.Minute)
	raw, err := json.Marshal(lmCooldown{Until: until, Evidence: lmResultKey(target.Target), RoundID: "seed", CheckedAt: time.Now()})
	require.NoError(t, err)
	require.NoError(t, store.client.Set(context.Background(), lmCooldownKey(target.Target), raw, time.Until(until)).Err())
}

func intelligenceHasLMTestConclusion(r intelligenceProbeObservation) bool { return r.Prediction != "" }

func intelligencePatternTextForFixture() string {
	out := make([]string, 310)
	for i := range out {
		out[i] = fmtInt(i + 1)
	}
	return strings.Join(out, " ")
}
