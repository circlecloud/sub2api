package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"math"

	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/lmdetector"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func intelligenceTestStore(t *testing.T) (*IntelligenceStore, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return NewIntelligenceStore(client), mr
}
func intelligenceTestConfig() OpenAIIntelligenceDetectionConfig {
	c := DefaultOpenAIIntelligenceDetectionConfig()
	c.Enabled = true
	c.Rules = []OpenAIIntelligenceDetectionRule{{Model: "model", ExpectedModelID: "gpt-5.4"}}
	return c
}
func TestIntelligenceModelNamesReuseGatewayNormalization(t *testing.T) {
	require.Equal(t, "gemini-4-hydrogen", intelligenceModelName("gemini-4-hydrogen-low"))
	require.Equal(t, "gpt-5.5-codex", intelligenceModelName("gpt-5.5-codex-high"))
	require.Equal(t, "gpt-5.4-pro", intelligenceModelName("gpt-5.4-pro-high"))
	require.Equal(t, "gemini-4-pro", intelligenceModelName("gemini-4-pro"))
	require.Equal(t, "gemini-4-flash", intelligenceModelName("gemini-4-flash"))
	require.True(t, intelligenceSupportsModel([]string{"gpt-5.5-codex-high"}, "gpt-5.5-codex"))
}

func TestIntelligenceConfigValidationAndDigest(t *testing.T) {
	c, err := NormalizeOpenAIIntelligenceDetectionConfig(OpenAIIntelligenceDetectionConfig{})
	require.NoError(t, err)
	require.False(t, c.Enabled)
	require.False(t, c.GlobalDefaultEnabled)
	require.Equal(t, 20, c.IntervalMinutes)
	require.Equal(t, 5, c.HistoryCount)
	c = intelligenceTestConfig()
	c.Rules[0].Attachments = []OpenAIIntelligenceDetectionAttachment{{Filename: "legacy.png"}}
	copy := c.Clone()
	copy.Rules[0].ExpectedModelID = "other"
	copy.Rules[0].Attachments[0].Filename = "changed"
	require.Equal(t, "gpt-5.4", c.Rules[0].ExpectedModelID)
	require.Equal(t, "legacy.png", c.Rules[0].Attachments[0].Filename)
	digest := c.RuleDigest(c.Rules[0])
	c.HistoryCount = 10
	c.Rules[0].Question = "legacy question"
	c.Rules[0].ExpectedAnswer = "legacy answer"
	c.Rules[0].Attachments = nil
	require.Equal(t, digest, c.RuleDigest(c.Rules[0]))
	c.Rules[0].ExpectedModelID = "other"
	require.NotEqual(t, digest, c.RuleDigest(c.Rules[0]))
	c.Rules = append(c.Rules, c.Rules[0])
	require.Error(t, c.Validate())
	for _, tc := range []struct {
		name   string
		mutate func(*OpenAIIntelligenceDetectionConfig)
	}{
		{"empty model", func(c *OpenAIIntelligenceDetectionConfig) { c.Rules[0].Model = " " }},
		{"long model", func(c *OpenAIIntelligenceDetectionConfig) { c.Rules[0].Model = strings.Repeat("x", 257) }},
		{"interval", func(c *OpenAIIntelligenceDetectionConfig) { c.IntervalMinutes = 1441 }},
		{"history", func(c *OpenAIIntelligenceDetectionConfig) { c.HistoryCount = 11 }},
	} {
		t.Run(tc.name, func(t *testing.T) { c := intelligenceTestConfig(); tc.mutate(&c); require.Error(t, c.Validate()) })
	}
	c = intelligenceTestConfig()
	require.NoError(t, c.Validate())
}

func TestIntelligenceLinkedModelRulesOAuthConfig(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{{`{}`, true}, {`{"linked_model_rules_oauth_only":true}`, true}, {`{"linked_model_rules_oauth_only":false}`, false}} {
		var cfg OpenAIIntelligenceDetectionConfig
		require.NoError(t, json.Unmarshal([]byte(tc.raw), &cfg))
		cfg, err := NormalizeOpenAIIntelligenceDetectionConfig(cfg)
		require.NoError(t, err)
		require.Equal(t, tc.want, cfg.LinkedModelRulesOAuthOnly)
		require.Equal(t, tc.want, cfg.Clone().withLinkedModelRulesDefaults().LinkedModelRulesOAuthOnly)
		raw, err := intelligenceStorageJSON(cfg)
		require.NoError(t, err)
		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &fields))
		require.Contains(t, fields, "linked_model_rules_oauth_only")
		require.NotContains(t, string(raw), "linkedModelRulesConfigResolved")
		loaded := parseIntelligenceConfig(string(raw))
		require.Equal(t, tc.want, loaded.LinkedModelRulesOAuthOnly)
		for _, key := range []string{SettingKeyOpenAIIntelligenceDetection, intelligenceEngineSettingsKey(IntelligenceEngineLMDetector)} {
			repo := &modelRouterBlockRepo{values: map[string]string{key: string(raw)}}
			loaded, err := NewSettingService(repo, nil).GetOpenAIIntelligenceDetectionConfig(context.Background())
			require.NoError(t, err)
			require.Equal(t, tc.want, loaded.LinkedModelRulesOAuthOnly)
		}
	}
	require.True(t, OpenAIIntelligenceDetectionConfig{}.withLinkedModelRulesDefaults().LinkedModelRulesOAuthOnly)
	raw, err := json.Marshal(OpenAIIntelligenceDetectionConfig{})
	require.NoError(t, err)
	require.Contains(t, string(raw), `"linked_model_rules_oauth_only":true`)
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	cfg.LinkedModelRulesOAuthOnly = false
	normalized, err := NormalizeOpenAIIntelligenceDetectionConfig(cfg)
	require.NoError(t, err)
	require.False(t, normalized.LinkedModelRulesOAuthOnly)
	require.NotEqual(t, intelligenceRulesFingerprint(DefaultOpenAIIntelligenceDetectionConfig()), intelligenceRulesFingerprint(cfg))
	require.NoError(t, json.Unmarshal([]byte(`{}`), &cfg))
	require.True(t, cfg.LinkedModelRulesOAuthOnly)
	for _, raw := range []string{`null`, `"false"`, `0`, `1`} {
		var invalid OpenAIIntelligenceDetectionConfig
		require.Error(t, json.Unmarshal([]byte(`{"linked_model_rules_oauth_only":`+raw+`}`), &invalid))
	}
}

func TestIntelligenceSamplingConfigDefaultsAndRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, raw       string
		match, mismatch float64
		retries         int
	}{
		{"legacy", `{}`, 60, 95, 1},
		{"zero match", `{"match_pass_rate":0}`, 0, 95, 1},
		{"zero mismatch", `{"mismatch_pass_rate":0}`, 60, 0, 1},
		{"zero retries", `{"request_error_retry_count":0}`, 60, 95, 0},
		{"all zero", `{"match_pass_rate":0,"mismatch_pass_rate":0,"request_error_retry_count":0}`, 0, 0, 0},
		{"custom", `{"match_pass_rate":62.125,"mismatch_pass_rate":98.75,"request_error_retry_count":2}`, 62.125, 98.75, 2},
		{"maximum percentages", `{"match_pass_rate":100,"mismatch_pass_rate":100}`, 100, 100, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var decoded OpenAIIntelligenceDetectionConfig
			require.NoError(t, json.Unmarshal([]byte(tc.raw), &decoded))
			cfg, err := NormalizeOpenAIIntelligenceDetectionConfig(decoded)
			require.NoError(t, err)
			check := func(c OpenAIIntelligenceDetectionConfig) {
				t.Helper()
				require.Equal(t, tc.match, c.MatchPassRate)
				require.Equal(t, tc.mismatch, c.MismatchPassRate)
				require.Equal(t, tc.retries, c.RequestErrorRetryCount)
				require.True(t, c.samplingConfigResolved)
			}
			check(cfg)
			check(cfg.Clone())
			check(parseIntelligenceConfig(tc.raw))
			raw, err := intelligenceStorageJSON(cfg)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "samplingConfigResolved")
			check(parseIntelligenceConfig(string(raw)))
			for _, key := range []string{SettingKeyOpenAIIntelligenceDetection, intelligenceEngineSettingsKey(IntelligenceEngineLMDetector)} {
				repo := &modelRouterBlockRepo{values: map[string]string{key: string(raw)}}
				loaded, err := NewSettingService(repo, nil).GetOpenAIIntelligenceDetectionConfig(context.Background())
				require.NoError(t, err)
				check(loaded)
			}
		})
	}
	legacy, err := NormalizeOpenAIIntelligenceDetectionConfig(OpenAIIntelligenceDetectionConfig{})
	require.NoError(t, err)
	require.Equal(t, float64(60), legacy.MatchPassRate)
	require.Equal(t, float64(95), legacy.MismatchPassRate)
	require.Equal(t, 1, legacy.RequestErrorRetryCount)
	literal := OpenAIIntelligenceDetectionConfig{MatchPassRate: 75.5, RequestErrorRetryCount: 2}
	raw, err := json.Marshal(literal)
	require.NoError(t, err)
	loaded := parseIntelligenceConfig(string(raw))
	require.Equal(t, float64(75.5), loaded.MatchPassRate)
	require.Equal(t, float64(95), loaded.MismatchPassRate)
	require.Equal(t, 2, loaded.RequestErrorRetryCount)
	zero := DefaultOpenAIIntelligenceDetectionConfig()
	zero.MatchPassRate, zero.MismatchPassRate, zero.RequestErrorRetryCount = 0, 0, 0
	zero, err = NormalizeOpenAIIntelligenceDetectionConfig(zero)
	require.NoError(t, err)
	require.Zero(t, zero.MatchPassRate)
	require.Zero(t, zero.MismatchPassRate)
	require.Zero(t, zero.RequestErrorRetryCount)
	zero.MatchPassRate, zero.MismatchPassRate, zero.RequestErrorRetryCount = 75, 99, 2
	require.NoError(t, json.Unmarshal([]byte(`{}`), &zero))
	require.Equal(t, float64(60), zero.MatchPassRate)
	require.Equal(t, float64(95), zero.MismatchPassRate)
	require.Equal(t, 1, zero.RequestErrorRetryCount)
}

func TestIntelligenceSamplingConfigRejectsInvalidNumbers(t *testing.T) {
	for _, field := range []string{"match_pass_rate", "mismatch_pass_rate", "request_error_retry_count"} {
		for _, value := range []string{`null`, `"1"`, `true`, `1e1000`} {
			var c OpenAIIntelligenceDetectionConfig
			require.Error(t, json.Unmarshal([]byte(`{"`+field+`":`+value+`}`), &c), "%s=%s", field, value)
		}
	}
	var decoded OpenAIIntelligenceDetectionConfig
	require.Error(t, json.Unmarshal([]byte(`{"request_error_retry_count":1.5}`), &decoded))
	for _, field := range []string{"match_pass_rate", "mismatch_pass_rate"} {
		for _, value := range []float64{-1, 100.01, math.NaN(), math.Inf(1), math.Inf(-1)} {
			cfg := DefaultOpenAIIntelligenceDetectionConfig()
			if field == "match_pass_rate" {
				cfg.MatchPassRate = value
			} else {
				cfg.MismatchPassRate = value
			}
			require.ErrorContains(t, cfg.Validate(), field)
		}
	}
	maxRetries := int(min(uint64(^uint(0)>>1), uint64(1<<53-1))/intelligenceSamples - 1)
	for _, retries := range []int{-1, maxRetries + 1, int(^uint(0) >> 1)} {
		cfg := DefaultOpenAIIntelligenceDetectionConfig()
		cfg.RequestErrorRetryCount = retries
		require.ErrorContains(t, cfg.Validate(), "request_error_retry_count")
	}
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	cfg.RequestErrorRetryCount = maxRetries
	require.NoError(t, cfg.Validate())
	require.Greater(t, intelligenceSamples*(1+cfg.RequestErrorRetryCount), 0)
}

func TestIntelligenceSamplingDefaultFingerprintCompatibility(t *testing.T) {
	legacyEmpty := `{"Enabled":false,"Default":false,"Rules":[],"TriggerMode":"interval","ConditionRules":[],"DegradedModelRules":[]}`
	wantEmpty := intelligenceHash([]byte(legacyEmpty))
	require.Equal(t, wantEmpty, intelligenceRulesFingerprint(DefaultOpenAIIntelligenceDetectionConfig()))
	for _, raw := range []string{`{}`, `{"match_pass_rate":60,"mismatch_pass_rate":95,"request_error_retry_count":1}`} {
		var cfg OpenAIIntelligenceDetectionConfig
		require.NoError(t, json.Unmarshal([]byte(raw), &cfg))
		cfg, err := NormalizeOpenAIIntelligenceDetectionConfig(cfg)
		require.NoError(t, err)
		require.Equal(t, wantEmpty, intelligenceRulesFingerprint(cfg))
	}
	for _, linked := range []bool{false, true} {
		cfg := intelligenceTestConfig()
		cfg.Revision = "existing-revision"
		cfg.ParallelRequests, cfg.LooseMode = true, true
		rawRule, err := json.Marshal([]any{IntelligenceEngineLMDetector, lmdetector.EngineCommit, "", true, true, []OpenAIIntelligenceDegradedModelRule{}, "model", "gpt-5.4"})
		require.NoError(t, err)
		digest := intelligenceHash(rawRule)
		if linked {
			cfg.LinkedModelRules = []OpenAIIntelligenceLinkedModelRule{{ID: "group", RequestModels: []string{"model", "alias"}, BlockedRequestModels: []string{"alias"}}}
			rawRule, err = json.Marshal([]any{digest, cfg.LinkedModelRules, cfg.IntervalMinutes, cfg.Rules[0].EffectiveMode()})
			require.NoError(t, err)
			digest = intelligenceHash(rawRule)
		}
		legacy := `{"Enabled":true,"Default":false,"Rules":["` + digest + `"],"ParallelRequests":true,"LooseMode":true,"TriggerMode":"interval","ConditionRules":[],"DegradedModelRules":[]`
		if linked {
			legacy += `,"LinkedModelRules":[{"id":"group","request_models":["model","alias"],"blocked_request_models":["alias"]}]`
		}
		legacy += `}`
		require.Equal(t, intelligenceHash([]byte(legacy)), intelligenceRulesFingerprint(cfg), "default sampling preserves the original encoding, including linked policies")
	}
	repo := &modelRouterBlockRepo{values: map[string]string{SettingKeyOpenAIIntelligenceDetection: `{"engine":"lm-detector","revision":"existing-revision","policy_activation_revision":"existing-policy","rules":[]}`}}
	svc := NewSettingService(repo, nil)
	prepared, err := svc.prepareIntelligenceConfig(context.Background(), DefaultOpenAIIntelligenceDetectionConfig())
	require.NoError(t, err)
	require.Equal(t, "existing-revision", prepared.Revision)
	require.Equal(t, "existing-policy", prepared.PolicyActivationRevision)
}

func TestIntelligenceSamplingConfigIdentityAndRuleJSON(t *testing.T) {
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	fingerprint := intelligenceRulesFingerprint(cfg)
	for _, mutate := range []func(*OpenAIIntelligenceDetectionConfig){
		func(c *OpenAIIntelligenceDetectionConfig) { c.MatchPassRate = 0 },
		func(c *OpenAIIntelligenceDetectionConfig) { c.MatchPassRate = 61.25 },
		func(c *OpenAIIntelligenceDetectionConfig) { c.MismatchPassRate = 0 },
		func(c *OpenAIIntelligenceDetectionConfig) { c.MismatchPassRate = 99.25 },
		func(c *OpenAIIntelligenceDetectionConfig) { c.RequestErrorRetryCount = 0 },
		func(c *OpenAIIntelligenceDetectionConfig) { c.RequestErrorRetryCount = 2 },
	} {
		changed := cfg.Clone()
		mutate(&changed)
		require.NotEqual(t, fingerprint, intelligenceRulesFingerprint(changed), "sampling edits invalidate empty global rule configurations")
		active := intelligenceTestConfig()
		digest := active.RuleDigest(active.Rules[0])
		mutate(&active)
		require.NotEqual(t, digest, active.RuleDigest(active.Rules[0]))
	}
	rule := OpenAIIntelligenceDetectionRule{
		Model: "model", Mode: IntelligenceModeObserve,
		matchPassRate: 1.5, mismatchPassRate: 99.5, requestErrorRetryCount: 2, samplingConfigResolved: true,
	}
	raw, err := json.Marshal(rule)
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"model","mode":"observe"}`, string(raw))
}

func TestIntelligenceDegradedModelConfig(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		want      []OpenAIIntelligenceDegradedModelRule
	}{
		{"missing", `{}`, []OpenAIIntelligenceDegradedModelRule{}},
		{"null", `{"degraded_model_rules":null}`, []OpenAIIntelligenceDegradedModelRule{}},
		{"empty", `{"degraded_model_rules":[]}`, []OpenAIIntelligenceDegradedModelRule{}},
		{"multiple exact IDs", `{"degraded_model_rules":[{"request_models":[" request-high ","request-high","Request-high"],"target_models":[" custom-high ","custom-high","Custom-high","unknown-model"]},{"request_models":["strict-model"],"target_models":[]}]}`, []OpenAIIntelligenceDegradedModelRule{
			{RequestModels: []string{"request-high", "Request-high"}, TargetModels: []string{"custom-high", "Custom-high", "unknown-model"}},
			{RequestModels: []string{"strict-model"}, TargetModels: []string{}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg OpenAIIntelligenceDetectionConfig
			require.NoError(t, json.Unmarshal([]byte(tc.raw), &cfg))
			cfg, err := NormalizeOpenAIIntelligenceDetectionConfig(cfg)
			require.NoError(t, err)
			require.Equal(t, tc.want, cfg.DegradedModelRules)
			require.Equal(t, tc.want, parseIntelligenceConfig(tc.raw).DegradedModelRules)
			stored, err := intelligenceStorageJSON(cfg)
			require.NoError(t, err)
			require.Contains(t, string(stored), `"degraded_model_rules":[`)
			require.Equal(t, tc.want, parseIntelligenceConfig(string(stored)).DegradedModelRules)
			settings := NewSettingService(&modelRouterBlockRepo{values: map[string]string{SettingKeyOpenAIIntelligenceDetection: string(stored)}}, nil)
			loaded, err := settings.GetOpenAIIntelligenceDetectionConfig(context.Background())
			require.NoError(t, err)
			require.Equal(t, tc.want, loaded.DegradedModelRules)
		})
	}
	cfg := DefaultOpenAIIntelligenceDetectionConfig()
	require.Equal(t, []OpenAIIntelligenceDegradedModelRule{}, cfg.DegradedModelRules)
	cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{" request "}, TargetModels: []string{" target-high "}}}
	copy := cfg.Clone()
	copy.DegradedModelRules[0].RequestModels[0] = "changed-request"
	copy.DegradedModelRules[0].TargetModels[0] = "changed-target"
	require.Equal(t, " request ", cfg.DegradedModelRules[0].RequestModels[0])
	require.Equal(t, " target-high ", cfg.DegradedModelRules[0].TargetModels[0])
	normalized, err := NormalizeOpenAIIntelligenceDetectionConfig(cfg)
	require.NoError(t, err)
	require.Equal(t, "request", normalized.DegradedModelRules[0].RequestModels[0])
	require.Equal(t, " target-high ", cfg.DegradedModelRules[0].TargetModels[0])
	for _, requestSide := range []bool{true, false} {
		for _, models := range [][]string{{" "}, {strings.Repeat("x", 257)}, {strings.Repeat("界", 86)}} {
			invalid := normalized.Clone()
			if requestSide {
				invalid.DegradedModelRules[0].RequestModels = models
			} else {
				invalid.DegradedModelRules[0].TargetModels = models
			}
			require.Error(t, invalid.Validate())
		}
	}
	cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{}, TargetModels: []string{}}}
	require.ErrorContains(t, cfg.Validate(), "request_models must not be empty")
	cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{"request"}}, {RequestModels: []string{" request "}}}
	require.ErrorContains(t, cfg.Validate(), "appears in more than one rule")
	cfg.DegradedModelRules = make([]OpenAIIntelligenceDegradedModelRule, 20)
	for i := range cfg.DegradedModelRules {
		cfg.DegradedModelRules[i] = OpenAIIntelligenceDegradedModelRule{RequestModels: []string{strings.Repeat("x", i+1)}}
	}
	require.NoError(t, cfg.Validate())
	cfg.DegradedModelRules = append(cfg.DegradedModelRules, OpenAIIntelligenceDegradedModelRule{RequestModels: []string{"one-more"}})
	require.Error(t, cfg.Validate())
	models := make([]string, 20)
	for i := range models {
		models[i] = strings.Repeat("x", i+1)
	}
	cfg.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: models, TargetModels: models}}
	require.NoError(t, cfg.Validate())
	cfg.DegradedModelRules[0].RequestModels = []string{strings.Repeat("x", 256)}
	cfg.DegradedModelRules[0].TargetModels = []string{strings.Repeat("y", 256)}
	require.NoError(t, cfg.Validate())
	for _, requestSide := range []bool{true, false} {
		invalid := cfg.Clone()
		if requestSide {
			invalid.DegradedModelRules[0].RequestModels = append(models, "one-more")
		} else {
			invalid.DegradedModelRules[0].TargetModels = append(models, "one-more")
		}
		require.Error(t, invalid.Validate())
	}
	defaults := intelligenceTestConfig()
	implicit := defaults.Clone()
	implicit.DegradedModelRules = nil
	require.Equal(t, defaults.RuleDigest(defaults.Rules[0]), implicit.RuleDigest(implicit.Rules[0]))
	require.Equal(t, intelligenceRulesFingerprint(defaults), intelligenceRulesFingerprint(implicit))
}

func TestIntelligenceDegradedModelsChangePolicyIdentity(t *testing.T) {
	ctx := context.Background()
	repo := &modelRouterBlockRepo{values: map[string]string{}}
	svc := NewSettingService(repo, nil)
	stored, err := svc.prepareIntelligenceConfig(ctx, intelligenceTestConfig())
	require.NoError(t, err)
	raw, err := intelligenceStorageJSON(stored)
	require.NoError(t, err)
	repo.values[SettingKeyOpenAIIntelligenceDetection] = string(raw)
	changed := stored.Clone()
	changed.DegradedModelRules = []OpenAIIntelligenceDegradedModelRule{{RequestModels: []string{"model", "custom-model"}, TargetModels: []string{"custom-target"}}}
	changed, err = svc.prepareIntelligenceConfig(ctx, changed)
	require.NoError(t, err)
	require.NotEqual(t, stored.Revision, changed.Revision)
	require.NotEqual(t, intelligenceRulesFingerprint(stored), intelligenceRulesFingerprint(changed))
	account := &Account{Extra: map[string]any{IntelligenceDetectionConfigExtraKey: map[string]any{
		"mode": "enabled", "rules": []any{map[string]any{"model": "custom-model", "mode": "enable"}},
	}}}
	before, after := EffectiveIntelligenceConfig(account, stored), EffectiveIntelligenceConfig(account, changed)
	require.Equal(t, before.Revision, after.Revision, "account overrides deliberately share the activation revision")
	require.NotEqual(t, before.RuleDigest(before.Rules[0]), after.RuleDigest(after.Rules[0]))
}

func TestIntelligenceExperimentEpoch(t *testing.T) {
	ctx := context.Background()
	repo := &modelRouterBlockRepo{values: map[string]string{}}
	svc := NewSettingService(repo, nil)
	c := intelligenceTestConfig()
	c.Enabled = false
	stored, err := svc.prepareIntelligenceConfig(ctx, c)
	require.NoError(t, err)
	raw, err := json.Marshal(stored)
	require.NoError(t, err)
	repo.values[SettingKeyOpenAIIntelligenceDetection] = string(raw)
	same := stored.Clone()
	same.HistoryCount = 7
	same.Rules[0].Question = "legacy question"
	same, err = svc.prepareIntelligenceConfig(ctx, same)
	require.NoError(t, err)
	require.Equal(t, stored.Revision, same.Revision)
	changed := stored.Clone()
	changed.Rules[0].ExpectedModelID = "other"
	changed, err = svc.prepareIntelligenceConfig(ctx, changed)
	require.NoError(t, err)
	require.Equal(t, stored.Revision, changed.Revision)
	changed = stored.Clone()
	changed.GlobalDefaultEnabled = true
	changed, err = svc.prepareIntelligenceConfig(ctx, changed)
	require.NoError(t, err)
	require.NotEqual(t, stored.Revision, changed.Revision)
	require.Equal(t, IntelligenceEngineLMDetector, changed.Engine)
}

func TestIntelligenceSaveClearsLegacyAttachmentsAndPreservesRedisData(t *testing.T) {
	store, mr := intelligenceTestStore(t)
	ctx := context.Background()
	data := append([]byte{137, 80, 78, 71, 13, 10, 26, 10}, make([]byte, 32)...)
	hash := intelligenceHash(data)
	attachment := OpenAIIntelligenceDetectionAttachment{Filename: "legacy.png", MIMEType: "image/png", Size: len(data), SHA256: hash, RedisKey: "openai:intelligence:image:" + hash}
	mr.Set(attachment.RedisKey, base64.StdEncoding.EncodeToString(data))
	c := intelligenceTestConfig()
	c.Enabled = false
	c.Rules[0].Attachments = []OpenAIIntelligenceDetectionAttachment{attachment}
	svc := NewSettingService(&modelRouterBlockRepo{values: map[string]string{}}, nil)
	svc.SetIntelligenceStore(store)
	prepared, err := svc.prepareIntelligenceConfig(ctx, c)
	require.NoError(t, err)
	require.Empty(t, prepared.Rules[0].Attachments)
	require.True(t, mr.Exists(attachment.RedisKey))
	stored, err := mr.Get(attachment.RedisKey)
	require.NoError(t, err)
	require.Equal(t, base64.StdEncoding.EncodeToString(data), stored)
}
