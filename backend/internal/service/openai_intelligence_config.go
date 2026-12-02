package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
)

const SettingKeyOpenAIIntelligenceDetection = "intelligence_detection:selection"
const intelligenceSamples = 3
const intelligenceDefaultAutoMaxAccounts = 4
const intelligenceDefaultAutoMaxTasksPerAccount = 2
const intelligenceDefaultMatchPassRate = 60
const intelligenceDefaultMismatchPassRate = 95
const intelligenceDefaultRequestErrorRetryCount = 1

type OpenAIIntelligenceDetectionConfig struct {
	samplingConfigResolved         bool
	linkedModelRulesConfigResolved bool
	LinkedModelRulesOAuthOnly      bool                                  `json:"linked_model_rules_oauth_only"`
	MatchPassRate                  float64                               `json:"match_pass_rate"`
	MismatchPassRate               float64                               `json:"mismatch_pass_rate"`
	RequestErrorRetryCount         int                                   `json:"request_error_retry_count"`
	Enabled                        bool                                  `json:"enabled"`
	GlobalDefaultEnabled           bool                                  `json:"global_default_enabled"`
	BankAutoUpdateEnabled          bool                                  `json:"bank_auto_update_enabled"`
	ParallelRequests               bool                                  `json:"parallel_requests"`
	LooseMode                      bool                                  `json:"loose_mode"`
	TriggerMode                    string                                `json:"trigger_mode"`
	ConditionRules                 []IntelligenceConditionRule           `json:"condition_rules"`
	IntervalMinutes                int                                   `json:"interval_minutes"`
	AutoMaxAccounts                int                                   `json:"auto_max_accounts"`
	AutoMaxTasksPerAccount         int                                   `json:"auto_max_tasks_per_account"`
	HistoryCount                   int                                   `json:"history_count"`
	Rules                          []OpenAIIntelligenceDetectionRule     `json:"rules"`
	ModelMappings                  []OpenAIIntelligenceModelMapping      `json:"model_mappings"`
	DegradedModelRules             []OpenAIIntelligenceDegradedModelRule `json:"degraded_model_rules"`
	LinkedModelRules               []OpenAIIntelligenceLinkedModelRule   `json:"linked_model_rules"`
	Engine                         string                                `json:"engine"`
	Revision                       string                                `json:"revision,omitempty"`
	PolicyActivationRevision       string                                `json:"policy_activation_revision,omitempty"`
}

const (
	IntelligenceModeObserve  = "observe"
	IntelligenceModeEnable   = "enable"
	IntelligenceModeDisabled = "disabled"
)

type OpenAIIntelligenceModelMapping struct {
	Model           string `json:"model"`
	ExpectedModelID string `json:"expected_model_id"`
}

type OpenAIIntelligenceLinkedModelRule struct {
	ID                   string   `json:"id"`
	RequestModels        []string `json:"request_models"`
	BlockedRequestModels []string `json:"blocked_request_models"`
}

type OpenAIIntelligenceDegradedModelRule struct {
	RequestModels []string `json:"request_models"`
	TargetModels  []string `json:"target_models"`
}

// Matching copies reuse the gateway's defined thinking suffixes; full base models and request IDs stay intact.
func intelligenceModelName(model string) string {
	name := parseGeminiThinkingVariant(model).base
	if _, _, suffix := splitOpenAICompatReasoningModel(name); suffix {
		if separator := strings.LastIndexAny(name, "-_ "); separator > 0 {
			return strings.TrimRight(name[:separator], "-_ ")
		}
	}
	return name
}

type OpenAIIntelligenceDetectionRule struct {
	requireFullSamples     bool
	matchPassRate          float64
	mismatchPassRate       float64
	requestErrorRetryCount int
	samplingConfigResolved bool
	expectedResolved       bool
	parallelRequests       bool
	looseMode              bool
	mappingWarning         string
	degradedRuleSelected   bool
	degradedTargetModels   []string
	Mode                   string `json:"mode"`
	Model                  string `json:"model"`
	ExpectedModelID        string `json:"expected_model_id"`
	// Provider payload fields are internal; editable policy is model and mode only.
	Question       string                                  `json:"-"`
	ExpectedAnswer string                                  `json:"-"`
	Attachments    []OpenAIIntelligenceDetectionAttachment `json:"-"`
}

// MarshalJSON exposes only editable policy; provider payload fields stay internal.
func (r OpenAIIntelligenceDetectionRule) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Model string `json:"model"`
		Mode  string `json:"mode"`
	}{r.Model, r.EffectiveMode()})
}

type OpenAIIntelligenceDetectionAttachment struct {
	Filename     string `json:"filename"`
	MIMEType     string `json:"mime_type"`
	Size         int    `json:"size"`
	DataBase64   string `json:"data_base64,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	RedisKey     string `json:"redis_key,omitempty"`
	Availability string `json:"availability,omitempty"`
}

func DefaultOpenAIIntelligenceDetectionConfig() OpenAIIntelligenceDetectionConfig {
	return OpenAIIntelligenceDetectionConfig{samplingConfigResolved: true, linkedModelRulesConfigResolved: true, LinkedModelRulesOAuthOnly: true, MatchPassRate: intelligenceDefaultMatchPassRate, MismatchPassRate: intelligenceDefaultMismatchPassRate, RequestErrorRetryCount: intelligenceDefaultRequestErrorRetryCount, Engine: IntelligenceEngineLMDetector, TriggerMode: IntelligenceTriggerInterval, ConditionRules: []IntelligenceConditionRule{}, IntervalMinutes: 20, AutoMaxAccounts: intelligenceDefaultAutoMaxAccounts, AutoMaxTasksPerAccount: intelligenceDefaultAutoMaxTasksPerAccount, HistoryCount: 5, Rules: []OpenAIIntelligenceDetectionRule{}, ModelMappings: []OpenAIIntelligenceModelMapping{}, DegradedModelRules: []OpenAIIntelligenceDegradedModelRule{}, LinkedModelRules: []OpenAIIntelligenceLinkedModelRule{}}
}

func (c OpenAIIntelligenceDetectionConfig) MarshalJSON() ([]byte, error) {
	type config OpenAIIntelligenceDetectionConfig
	return json.Marshal(config(c.withSamplingDefaults().withLinkedModelRulesDefaults()))
}

// UnmarshalJSON supplies defaults for older clients while preserving explicit zeroes.
func (c *OpenAIIntelligenceDetectionConfig) UnmarshalJSON(data []byte) error {
	type config OpenAIIntelligenceDetectionConfig
	decoded := config(*c)
	decoded.MatchPassRate = intelligenceDefaultMatchPassRate
	decoded.MismatchPassRate = intelligenceDefaultMismatchPassRate
	decoded.RequestErrorRetryCount = intelligenceDefaultRequestErrorRetryCount
	decoded.LinkedModelRulesOAuthOnly = true
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for field, raw := range fields {
		switch strings.ToLower(field) {
		case "linked_model_rules_oauth_only":
			if strings.TrimSpace(string(raw)) == "null" {
				return fmt.Errorf("intelligence detection %s must be a boolean", field)
			}
		case "match_pass_rate", "mismatch_pass_rate", "request_error_retry_count":
			if strings.TrimSpace(string(raw)) == "null" {
				return fmt.Errorf("intelligence detection %s must be a number", field)
			}
		}
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	decoded.samplingConfigResolved = true
	decoded.linkedModelRulesConfigResolved = true
	*c = OpenAIIntelligenceDetectionConfig(decoded)
	return nil
}

// Legacy Go literals have no presence information. Use the default constructor
// before setting a sampling value to zero explicitly.
func (c OpenAIIntelligenceDetectionConfig) withSamplingDefaults() OpenAIIntelligenceDetectionConfig {
	if !c.samplingConfigResolved {
		if c.MatchPassRate == 0 {
			c.MatchPassRate = intelligenceDefaultMatchPassRate
		}
		if c.MismatchPassRate == 0 {
			c.MismatchPassRate = intelligenceDefaultMismatchPassRate
		}
		if c.RequestErrorRetryCount == 0 {
			c.RequestErrorRetryCount = intelligenceDefaultRequestErrorRetryCount
		}
		c.samplingConfigResolved = true
	}
	return c
}

// Use the default constructor before explicitly disabling the OAuth-only scope.
func (c OpenAIIntelligenceDetectionConfig) withLinkedModelRulesDefaults() OpenAIIntelligenceDetectionConfig {
	if !c.linkedModelRulesConfigResolved {
		c.LinkedModelRulesOAuthOnly = true
		c.linkedModelRulesConfigResolved = true
	}
	return c
}

func (c OpenAIIntelligenceDetectionConfig) Clone() OpenAIIntelligenceDetectionConfig {
	c.LinkedModelRules = append([]OpenAIIntelligenceLinkedModelRule{}, c.LinkedModelRules...)
	for i := range c.LinkedModelRules {
		c.LinkedModelRules[i].RequestModels = slices.Clone(c.LinkedModelRules[i].RequestModels)
		c.LinkedModelRules[i].BlockedRequestModels = slices.Clone(c.LinkedModelRules[i].BlockedRequestModels)
	}
	c.DegradedModelRules = append([]OpenAIIntelligenceDegradedModelRule{}, c.DegradedModelRules...)
	for i := range c.DegradedModelRules {
		c.DegradedModelRules[i].RequestModels = append([]string{}, c.DegradedModelRules[i].RequestModels...)
		c.DegradedModelRules[i].TargetModels = append([]string{}, c.DegradedModelRules[i].TargetModels...)
	}
	c.ConditionRules = append([]IntelligenceConditionRule{}, c.ConditionRules...)
	for i := range c.ConditionRules {
		c.ConditionRules[i].Keywords = append([]string{}, c.ConditionRules[i].Keywords...)
	}
	c.ModelMappings = append([]OpenAIIntelligenceModelMapping{}, c.ModelMappings...)
	c.Rules = append([]OpenAIIntelligenceDetectionRule{}, c.Rules...)
	for i := range c.Rules {
		c.Rules[i].degradedTargetModels = slices.Clone(c.Rules[i].degradedTargetModels)
		c.Rules[i].Attachments = append([]OpenAIIntelligenceDetectionAttachment{}, c.Rules[i].Attachments...)
	}
	return c
}
func intelligenceHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
func (r OpenAIIntelligenceDetectionRule) EffectiveMode() string {
	if r.Mode == "" {
		return IntelligenceModeObserve
	}
	return r.Mode
}

func NormalizeOpenAIIntelligenceDetectionConfig(c OpenAIIntelligenceDetectionConfig) (OpenAIIntelligenceDetectionConfig, error) {
	c = normalizeIntelligenceEngine(c.withSamplingDefaults().withLinkedModelRulesDefaults().Clone())
	for _, rate := range []struct {
		name  string
		value float64
	}{{"match_pass_rate", c.MatchPassRate}, {"mismatch_pass_rate", c.MismatchPassRate}} {
		if math.IsNaN(rate.value) || math.IsInf(rate.value, 0) || rate.value < 0 || rate.value > 100 {
			return c, fmt.Errorf("intelligence detection %s must be a finite percentage between 0 and 100", rate.name)
		}
	}
	maxRequestBudget := min(uint64(^uint(0)>>1), uint64(1<<53-1))
	if c.RequestErrorRetryCount < 0 || uint64(c.RequestErrorRetryCount) > maxRequestBudget/intelligenceSamples-1 {
		return c, fmt.Errorf("intelligence detection request_error_retry_count must be a nonnegative integer with a nonoverflowing request budget")
	}
	if _, err := IntelligenceDetectorByID(c.Engine); err != nil {
		return c, err
	}
	if c.TriggerMode == "" {
		c.TriggerMode = IntelligenceTriggerInterval
	}
	if c.TriggerMode != IntelligenceTriggerInterval && c.TriggerMode != IntelligenceTriggerCondition {
		return c, fmt.Errorf("invalid intelligence trigger_mode")
	}
	if err := normalizeIntelligenceConditions(c.ConditionRules); err != nil {
		return c, err
	}
	if c.IntervalMinutes == 0 {
		c.IntervalMinutes = 20
	}
	if c.HistoryCount == 0 {
		c.HistoryCount = 5
	}
	if c.AutoMaxAccounts == 0 {
		c.AutoMaxAccounts = intelligenceDefaultAutoMaxAccounts
	}
	if c.AutoMaxTasksPerAccount == 0 {
		c.AutoMaxTasksPerAccount = intelligenceDefaultAutoMaxTasksPerAccount
	}
	if c.AutoMaxAccounts < 1 || c.AutoMaxAccounts > 64 {
		return c, fmt.Errorf("intelligence detection auto_max_accounts must be 1-64")
	}
	if c.AutoMaxTasksPerAccount < 1 || c.AutoMaxTasksPerAccount > 20 {
		return c, fmt.Errorf("intelligence detection auto_max_tasks_per_account must be 1-20")
	}
	if c.IntervalMinutes < 1 || c.IntervalMinutes > 1440 {
		return c, fmt.Errorf("intelligence detection interval_minutes must be 1-1440")
	}
	if c.HistoryCount < 1 || c.HistoryCount > 10 {
		return c, fmt.Errorf("intelligence detection history_count must be 1-10")
	}
	if len(c.Rules) > 20 {
		return c, fmt.Errorf("intelligence detection accepts at most 20 rules")
	}
	if len(c.DegradedModelRules) > 20 {
		return c, fmt.Errorf("intelligence detection accepts at most 20 degraded_model_rules")
	}
	seenRequests := map[string]bool{}
	for i := range c.DegradedModelRules {
		rule := &c.DegradedModelRules[i]
		for _, side := range []struct {
			name   string
			models *[]string
		}{{"request_models", &rule.RequestModels}, {"target_models", &rule.TargetModels}} {
			models := make([]string, 0, len(*side.models))
			for _, model := range *side.models {
				model = strings.TrimSpace(model)
				if model == "" || len(model) > 256 {
					return c, fmt.Errorf("intelligence degraded_model_rules %d: %s model is empty or too long", i+1, side.name)
				}
				if !slices.Contains(models, model) {
					models = append(models, model)
				}
			}
			if len(models) > 20 {
				return c, fmt.Errorf("intelligence degraded_model_rules %d: accepts at most 20 %s", i+1, side.name)
			}
			*side.models = models
		}
		if len(rule.RequestModels) == 0 {
			return c, fmt.Errorf("intelligence degraded_model_rules %d: request_models must not be empty", i+1)
		}
		for _, model := range rule.RequestModels {
			if seenRequests[model] {
				return c, fmt.Errorf("intelligence degraded_model_rules %d: request model %q appears in more than one rule", i+1, model)
			}
			seenRequests[model] = true
		}
	}
	seenMappings := map[string]bool{}
	for i := range c.ModelMappings {
		m := &c.ModelMappings[i]
		m.Model, m.ExpectedModelID = strings.TrimSpace(m.Model), strings.TrimSpace(m.ExpectedModelID)
		if m.Model == "" || len(m.Model) > 256 || m.ExpectedModelID == "" || len(m.ExpectedModelID) > 256 || seenMappings[m.Model] {
			return c, fmt.Errorf("intelligence mapping %d: model or expected_model_id is empty, duplicated or too long", i+1)
		}
		seenMappings[m.Model] = true
	}
	seen := map[string]bool{}
	for i := range c.Rules {
		r := &c.Rules[i]
		r.Mode = r.EffectiveMode()
		switch r.Mode {
		case IntelligenceModeObserve, IntelligenceModeEnable, IntelligenceModeDisabled:
		default:
			return c, fmt.Errorf("intelligence rule %d: invalid mode %q", i+1, r.Mode)
		}
		r.Model = strings.TrimSpace(r.Model)
		r.ExpectedModelID = r.Model
		if r.Model == "" || len(r.Model) > 256 || seen[r.Model] {
			return c, fmt.Errorf("intelligence rule %d: model is empty, duplicated or too long", i+1)
		}
		seen[r.Model] = true
	}
	if err := normalizeIntelligenceLinkedRules(&c); err != nil {
		return c, err
	}
	return c, nil
}
func (c OpenAIIntelligenceDetectionConfig) Validate() error {
	_, err := NormalizeOpenAIIntelligenceDetectionConfig(c)
	return err
}
