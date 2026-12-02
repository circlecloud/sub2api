package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"reflect"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

func (s *SettingService) SetIntelligenceStore(store *IntelligenceStore) { s.intelligenceStore = store }
func intelligenceRulesFingerprint(c OpenAIIntelligenceDetectionConfig) string {
	c = c.withSamplingDefaults().withLinkedModelRulesDefaults().Clone()
	digests := make([]string, len(c.Rules))
	experiment := c.Clone()
	experiment.Revision = ""
	for i, r := range c.Rules {
		digests[i] = experiment.RuleDigest(r)
	}
	// Default sampling values retain the identity of previously published policies.
	var samplingConfig []any
	if c.MatchPassRate != intelligenceDefaultMatchPassRate || c.MismatchPassRate != intelligenceDefaultMismatchPassRate || c.RequestErrorRetryCount != intelligenceDefaultRequestErrorRetryCount {
		samplingConfig = []any{c.MatchPassRate, c.MismatchPassRate, c.RequestErrorRetryCount}
	}
	var linkedOAuthOnly *bool
	if !c.LinkedModelRulesOAuthOnly {
		linkedOAuthOnly = &c.LinkedModelRulesOAuthOnly
	}
	raw, _ := json.Marshal(struct {
		Enabled, Default          bool
		Rules                     []string
		ParallelRequests          bool `json:",omitempty"`
		LooseMode                 bool `json:",omitempty"`
		TriggerMode               string
		ConditionRules            []IntelligenceConditionRule
		DegradedModelRules        []OpenAIIntelligenceDegradedModelRule
		LinkedModelRules          []OpenAIIntelligenceLinkedModelRule `json:",omitempty"`
		SamplingConfig            []any                               `json:",omitempty"`
		LinkedModelRulesOAuthOnly *bool                               `json:",omitempty"`
	}{c.Enabled, c.GlobalDefaultEnabled, digests, c.ParallelRequests, c.LooseMode, c.TriggerMode, c.ConditionRules, c.DegradedModelRules, c.LinkedModelRules, samplingConfig, linkedOAuthOnly})
	return intelligenceHash(raw)
}
func (c OpenAIIntelligenceDetectionConfig) effectivePolicyRevision() string {
	if c.PolicyActivationRevision != "" {
		return c.PolicyActivationRevision
	}
	return c.configRevision()
}
func (c OpenAIIntelligenceDetectionConfig) RuleDigest(r OpenAIIntelligenceDetectionRule) string {
	detector := intelligenceDetector(c.engine())
	if detector == nil {
		return ""
	}
	digest := detector.RuleDigest(c, r)
	if len(c.LinkedModelRules) > 0 {
		raw, _ := json.Marshal([]any{digest, c.LinkedModelRules, c.IntervalMinutes, r.EffectiveMode()})
		digest = intelligenceHash(raw)
	}
	return digest
}
func parseIntelligenceConfig(raw string) OpenAIIntelligenceDetectionConfig {
	c := DefaultOpenAIIntelligenceDetectionConfig()
	if raw == "" || json.Unmarshal([]byte(raw), &c) != nil {
		return c
	}
	normalized, err := NormalizeOpenAIIntelligenceDetectionConfig(c)
	if err != nil {
		return DefaultOpenAIIntelligenceDetectionConfig()
	}
	return normalized
}
func (s *SettingService) GetOpenAIIntelligenceDetectionConfig(ctx context.Context) (OpenAIIntelligenceDetectionConfig, error) {
	return s.baseIntelligenceConfig(ctx)
}
func intelligenceNewRevision() (string, error) {
	var nonce [16]byte
	_, err := rand.Read(nonce[:])
	return hex.EncodeToString(nonce[:]), err
}

func (s *SettingService) prepareIntelligenceConfig(ctx context.Context, c OpenAIIntelligenceDetectionConfig) (OpenAIIntelligenceDetectionConfig, error) {
	c, err := NormalizeOpenAIIntelligenceDetectionConfig(c)
	if err != nil {
		return c, infraerrors.BadRequest("INVALID_INTELLIGENCE_DETECTION", err.Error())
	}
	previous, err := s.GetOpenAIIntelligenceDetectionConfig(ctx)
	if err != nil {
		return c, err
	}
	detector, _ := IntelligenceDetectorByID(c.engine())
	if err := detector.PrepareConfig(ctx, s, c); err != nil {
		return c, infraerrors.BadRequest("INTELLIGENCE_BANK_NOT_READY", err.Error())
	}
	for i := range c.Rules {
		c.Rules[i].Question = ""
		c.Rules[i].ExpectedAnswer = ""
		c.Rules[i].Attachments = nil
	}
	c.PolicyActivationRevision = previous.effectivePolicyRevision()
	if c.PolicyActivationRevision == "" || previous.Enabled != c.Enabled || previous.GlobalDefaultEnabled != c.GlobalDefaultEnabled || !reflect.DeepEqual(previous.LinkedModelRules, c.LinkedModelRules) {
		c.PolicyActivationRevision, err = intelligenceNewRevision()
		if err != nil {
			return c, err
		}
	}
	c.Revision = previous.configRevision()
	if c.Revision == "" || intelligenceRulesFingerprint(previous) != intelligenceRulesFingerprint(c) {
		c.Revision, err = intelligenceNewRevision()
	}
	return c, err
}
func (s *SettingService) annotateIntelligenceAvailability(_ context.Context, c OpenAIIntelligenceDetectionConfig) OpenAIIntelligenceDetectionConfig {
	return c.Clone()
}
