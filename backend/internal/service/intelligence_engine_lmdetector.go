package service

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/lmdetector"
)

type lmDetector struct{}

func (lmDetector) ID() string               { return IntelligenceEngineLMDetector }
func (lmDetector) AccountConfigKey() string { return IntelligenceDetectionLMDetectorConfigExtraKey }
func (lmDetector) ImportFormat() string     { return "application/zip" }
func (lmDetector) RuleDigest(c OpenAIIntelligenceDetectionConfig, r OpenAIIntelligenceDetectionRule) string {
	c = c.withSamplingDefaults().withLinkedModelRulesDefaults()
	fields := []any{IntelligenceEngineLMDetector, lmdetector.EngineCommit, c.configRevision(), c.ParallelRequests, c.LooseMode, c.Clone().DegradedModelRules, r.Model, r.ExpectedModelID}
	if c.MatchPassRate != intelligenceDefaultMatchPassRate || c.MismatchPassRate != intelligenceDefaultMismatchPassRate || c.RequestErrorRetryCount != intelligenceDefaultRequestErrorRetryCount {
		fields = append(fields, c.MatchPassRate, c.MismatchPassRate, c.RequestErrorRetryCount)
	}
	if !c.LinkedModelRulesOAuthOnly {
		fields = append(fields, "linked_model_rules_oauth_only", false)
	}
	raw, _ := json.Marshal(fields)
	return intelligenceHash(raw)
}
func (lmDetector) ResolveTargets(ctx context.Context, s *SettingService, a *Account, c OpenAIIntelligenceDetectionConfig, disabled, projection bool) ([]IntelligenceAccountTarget, error) {
	return resolveLMIntelligenceTargets(ctx, s, a, c, disabled, projection)
}
func (lmDetector) ResolveRule(c OpenAIIntelligenceDetectionConfig, r OpenAIIntelligenceDetectionRule, t IntelligenceAccountTarget) OpenAIIntelligenceDetectionRule {
	return (&SettingService{}).lmResolvedRule(r, c, t.LMBank)
}
func (lmDetector) PrepareConfig(ctx context.Context, s *SettingService, c OpenAIIntelligenceDetectionConfig) error {
	if len(c.ModelMappings) == 0 {
		return nil
	}
	if s == nil || s.intelligenceStore == nil {
		return ErrLMDetectorBankUnavailable
	}
	snapshot, err := s.intelligenceStore.lmSnapshot(ctx)
	if err != nil {
		return err
	}
	for _, m := range c.ModelMappings {
		if !lmHasModel(snapshot, m.ExpectedModelID) {
			return ErrLMDetectorBankInvalidFormat
		}
	}
	return nil
}
func (lmDetector) NewRound(t IntelligenceAccountTarget, started time.Time, id string) IntelligenceRound {
	meta := lmdetector.Metadata{}
	if t.LMBank != nil {
		meta = t.LMBank.Metadata()
	}
	var matchPassRate, mismatchPassRate float64 = intelligenceDefaultMatchPassRate, intelligenceDefaultMismatchPassRate
	if t.Rule.samplingConfigResolved {
		matchPassRate, mismatchPassRate = t.Rule.matchPassRate, t.Rule.mismatchPassRate
	}
	result := newLMResult(meta, t.Rule, t.Target.Model, started, id)
	result.RequestParameters["match_pass_rate"] = matchPassRate
	result.RequestParameters["mismatch_pass_rate"] = mismatchPassRate
	requestErrorRetryCount := intelligenceDefaultRequestErrorRetryCount
	if t.Rule.samplingConfigResolved {
		requestErrorRetryCount = t.Rule.requestErrorRetryCount
	}
	result.RequestParameters["request_error_retry_count"] = requestErrorRetryCount
	result.RequestParameters["parallel_requests"] = t.Rule.parallelRequests
	result.RequestParameters["loose_mode"] = t.Rule.looseMode
	if t.Rule.parallelRequests {
		result.RequestParameters["sample_order"] = "parallel"
	}
	return &lmDetectorRound{snapshot: t.LMBank, result: result, matchPassRate: matchPassRate, mismatchPassRate: mismatchPassRate, samplingConfigResolved: true}
}
func (lmDetector) Statuses(ctx context.Context, s *SettingService, store *IntelligenceStore, accounts []*Account, c OpenAIIntelligenceDetectionConfig) map[int64]*IntelligenceStatus {
	return buildLMIntelligenceStatuses(ctx, s, store, accounts, c)
}
func (lmDetector) Previous(ctx context.Context, store *IntelligenceStore, t IntelligenceTarget) (*IntelligenceModel, error) {
	latest, err := store.lmLatest(ctx, t)
	if latest == nil || err != nil {
		return nil, err
	}
	return &IntelligenceModel{LastAttemptAt: latest.CheckedAt}, nil
}
func (d lmDetector) PreviousMany(ctx context.Context, store *IntelligenceStore, targets []IntelligenceTarget) ([]*IntelligenceModel, error) {
	result := make([]*IntelligenceModel, len(targets))
	for i, t := range targets {
		var err error
		result[i], err = d.Previous(ctx, store, t)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}
func (lmDetector) PrepareRound(ctx context.Context, s *OpenAIIntelligenceService, c OpenAIIntelligenceDetectionConfig) error {
	if c.BankAutoUpdateEnabled && time.Now().After(s.lmAutoNext) {
		s.lmAutoNext = time.Now().Add(6 * time.Hour)
		updateCtx, stop := context.WithTimeout(ctx, 2*time.Minute)
		_, _ = s.settings.UpdateLMDetectorBank(updateCtx, nil, 0)
		stop()
	}
	_, err := s.store.lmSnapshot(ctx)
	return err
}
func (lmDetector) Persist(ctx context.Context, s *OpenAIIntelligenceService, t IntelligenceAccountTarget, _ *IntelligenceModel, r IntelligenceResult) (IntelligenceResult, bool, string) {
	return s.finishLMResult(ctx, t, r)
}
func (lmDetector) Interrupt(r IntelligenceResult, reason string) IntelligenceResult {
	if r.LMDetector != nil && (r.LMDetector.Execution.Reason == "" || r.LMDetector.Execution.Reason == "unknown" || r.LMDetector.Execution.Status == "discarded") {
		r.LMDetector.Execution.Status = "failed"
		if reason == "cancelled" {
			r.LMDetector.Execution.Status = "cancelled"
		}
		r.LMDetector.Execution.Reason = reason
	}
	return r
}
func (lmDetector) Blocked(ctx context.Context, store *IntelligenceStore, _ *Account, t IntelligenceAccountTarget) bool {
	return store.lmCooldown(ctx, t.Target) != nil
}
func (lmDetector) BankStatus(ctx context.Context, s *SettingService) LMDetectorBankStatus {
	return s.LMDetectorBankStatus(ctx)
}
func (lmDetector) UpdateBank(ctx context.Context, s *SettingService, reader io.ReaderAt, size int64) (LMDetectorBankStatus, error) {
	return s.UpdateLMDetectorBank(ctx, reader, size)
}

type lmDetectorRound struct {
	snapshot               *lmdetector.Snapshot
	result                 *LMDetectorResult
	outputs                []lmdetector.Output
	matchPassRate          float64
	mismatchPassRate       float64
	samplingConfigResolved bool
}

func (*lmDetectorRound) Challenges() ([]IntelligenceChallenge, error) {
	challenges, err := lmdetector.GenerateChallenges(intelligenceSamples)
	if err != nil {
		return nil, err
	}
	result := make([]IntelligenceChallenge, 0, len(challenges))
	for _, c := range challenges {
		result = append(result, IntelligenceChallenge{c.ID, c.Prompt, c.ExpectedCount})
	}
	return result, nil
}
func (r *lmDetectorRound) AdmissionReason() string {
	if r.snapshot == nil {
		return "bank_unavailable"
	}
	return ""
}
func (*lmDetectorRound) Count(text string) int { return len(lmdetector.ParseNumbers(text)) }
func (*lmDetectorRound) Valid(c IntelligenceChallenge, text string) bool {
	return len(lmdetector.ParseNumbers(text)) >= max(80, int(math.Ceil(float64(c.ExpectedCount)*0.55)))
}
func (r *lmDetectorRound) Accept(s intelligenceAcceptedSample) {
	completion, text := "interrupted", ""
	if s.Sample.Valid {
		completion, text = "natural", s.Sample.Answer
		if s.TargetStopped {
			completion = "target_reached"
		}
	}
	r.result.Samples = append(r.result.Samples, LMDetectorSample{IntelligenceSample: *s.Sample, TargetCount: s.Challenge.ExpectedCount, Completion: completion})
	r.result.Execution.CompletedSamples = len(r.result.Samples)
	r.outputs = append(r.outputs, lmdetector.Output{Text: text, ExpectedCount: s.Challenge.ExpectedCount})
	if s.Parameters != nil {
		for _, key := range intelligenceWireParameterNames {
			delete(r.result.RequestParameters, key)
		}
	}
	for key, value := range s.Parameters {
		r.result.RequestParameters[key] = value
	}
}
func (r *lmDetectorRound) Continue(index, _ int) bool {
	if len(r.result.Samples) > 0 && r.result.Samples[len(r.result.Samples)-1].Valid && r.snapshot != nil {
		analyzed, err := r.snapshot.AnalyzeWithProbabilities(r.outputs)
		var matchPassRate, mismatchPassRate float64 = intelligenceDefaultMatchPassRate, intelligenceDefaultMismatchPassRate
		if r.samplingConfigResolved {
			matchPassRate, mismatchPassRate = r.matchPassRate, r.mismatchPassRate
		}
		if err == nil && lmAnalysisCanStop(analyzed, r.result.ExpectedModelID, matchPassRate, mismatchPassRate) {
			return false
		}
	}
	return index < intelligenceSamples
}

func lmAnalysisCanStop(analyzed *lmdetector.Analysis, expectedModelID string, passRates ...float64) bool {
	if expectedModelID == "" || analyzed == nil || analyzed.Prediction == "" || len(analyzed.Results) == 0 || analyzed.Results[0].Model != analyzed.Prediction || analyzed.UsedOutputs < 1 || analyzed.UsedOutputs > intelligenceSamples || (analyzed.Decision != "partial" && analyzed.Decision != "scored") {
		return false
	}
	probability := lmFiniteProbability(analyzed.Probability)
	if probability == nil {
		return false
	}
	threshold := float64(intelligenceDefaultMatchPassRate)
	index := 0
	if analyzed.Prediction != expectedModelID {
		threshold, index = intelligenceDefaultMismatchPassRate, 1
	}
	if len(passRates) > index {
		threshold = passRates[index]
	}
	return !math.IsNaN(threshold) && !math.IsInf(threshold, 0) && threshold >= 0 && threshold <= 100 && *probability > threshold/100
}
func (*lmDetectorRound) NormalizeRequest(raw []byte) ([]byte, error) {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	delete(payload, "reasoning_effort")
	delete(payload, "reasoning")
	delete(payload, "temperature")
	delete(payload, "seed")
	return json.Marshal(payload)
}
func (r *lmDetectorRound) Finish(reason string, s intelligenceRoundStats) IntelligenceResult {
	lmAnalyze(r.snapshot, r.outputs, r.result)
	if reason == "" && r.result.Analysis.Status != "not_model" && len(r.result.Analysis.Candidates) == 0 {
		reason = "analysis_failed"
	}
	r.result.Execution.Status = "completed"
	if reason == "account_rate_limited" {
		if r.result.Analysis.ValidSamples == 0 {
			r.result.Execution.Status = "discarded"
		} else {
			if r.result.RequestParameters == nil {
				r.result.RequestParameters = make(map[string]any)
			}
			r.result.RequestParameters["stop_reason"] = reason
			reason = ""
		}
	}
	if reason != "" && r.result.Execution.Status != "discarded" {
		r.result.Execution.Status = "failed"
		if reason == "cancelled" {
			r.result.Execution.Status = "cancelled"
		}
	}
	r.result.Execution.Reason = reason
	r.result.Execution.Requests = s.Requests
	r.result.RoundID = s.RoundID
	r.result.CheckedAt = s.CheckedAt
	r.result.DurationMS = s.DurationMS
	r.result.Usage = s.Usage
	r.result.TotalCost = s.TotalCost
	r.result.ResponseModel = s.ResponseModel
	return IntelligenceResult{LMDetector: r.result}
}
