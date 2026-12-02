package service

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/google/uuid"
)

// IntelligenceDetectionConfigExtraKey is the canonical LM Detector account policy key.
const IntelligenceDetectionConfigExtraKey = IntelligenceDetectionLMDetectorConfigExtraKey

func intelligenceAccountPolicyValue(account *Account) any {
	if account == nil {
		return nil
	}
	if raw, exists := account.Extra[IntelligenceDetectionConfigExtraKey]; exists {
		return raw
	}
	return IntelligenceAccountCanonicalView(account).Extra[IntelligenceDetectionConfigExtraKey]
}

// IntelligenceAccountMode reports the route-local policy. Missing/null means
// inherit; malformed stored configuration fails closed and is reported invalid.
func IntelligenceAccountMode(account *Account) (mode string, valid bool) {
	if account == nil {
		return "inherit", true
	}
	raw := intelligenceAccountPolicyValue(account)
	if raw == nil {
		return "inherit", true
	}
	config, ok := raw.(map[string]any)
	if !ok {
		return "disabled", false
	}
	if revision, exists := config["activation_revision"]; exists {
		if _, ok := revision.(string); !ok {
			return "disabled", false
		}
	}
	mode = "inherit"
	if _, hasMode := config["mode"]; !hasMode {
		if _, hasRules := config["rules"]; !hasRules {
			return "disabled", false
		}
	}
	if rawMode, exists := config["mode"]; exists {
		mode, ok = rawMode.(string)
		if !ok {
			return "disabled", false
		}
	}
	if _, _, err := intelligenceAccountRules(account); err != nil {
		return "disabled", false
	}
	if mode != "inherit" && mode != "enabled" && mode != "disabled" {
		return "disabled", false
	}
	return mode, true
}

// IntelligenceAccountApplicable defines detection eligibility independently of
// the credential refresh semantics of IsOpenAIOAuth.
func IntelligenceAccountApplicable(account *Account) bool {
	return account != nil
}

// EffectiveIntelligenceAccountEnabled is shared by management, workers and
// scheduling. Eligibility and the global master switch always take precedence.
func EffectiveIntelligenceAccountEnabled(account *Account, enabled, defaultEnabled bool) bool {
	if !enabled || !IntelligenceAccountApplicable(account) {
		return false
	}
	mode, valid := IntelligenceAccountMode(account)
	return valid && (mode == "enabled" || (mode == "inherit" && defaultEnabled))
}

// IntelligenceAccountActivationRevision identifies one route-local activation
// generation. Legacy/implicit policies have an empty revision until a mode change.
func IntelligenceAccountActivationRevision(account *Account) string {
	if account == nil {
		return ""
	}
	config, _ := intelligenceAccountPolicyValue(account).(map[string]any)
	revision, _ := config["activation_revision"].(string)
	return revision
}

func validateIntelligenceAccountPolicyPatch(extra map[string]any) error {
	raw, provided := extra[IntelligenceDetectionConfigExtraKey]
	if !provided || raw == nil {
		return nil
	}
	config, ok := raw.(map[string]any)
	if !ok {
		return infraerrors.BadRequest("INVALID_INTELLIGENCE_ACCOUNT_CONFIG", "intelligence detection configuration must be an object or null")
	}
	for key := range config {
		if key != "mode" && key != "rules" && key != "activation_revision" {
			return infraerrors.BadRequest("INVALID_INTELLIGENCE_ACCOUNT_CONFIG", "intelligence detection configuration contains an unknown field")
		}
	}
	if _, _, err := intelligenceAccountRules(&Account{Extra: extra}); err != nil {
		return infraerrors.BadRequest("INVALID_INTELLIGENCE_ACCOUNT_CONFIG", err.Error())
	}
	if _, valid := IntelligenceAccountMode(&Account{Extra: extra}); !valid {
		return infraerrors.BadRequest("INVALID_INTELLIGENCE_ACCOUNT_CONFIG", "intelligence detection configuration.mode must be inherit, enabled or disabled")
	}
	return nil
}

// normalizeIntelligenceAccountPolicyExtra preserves omission even on replacement
// updates. A null patch is stored as explicit inherit so its revision survives
// JSONB null-removal and disabling/re-enabling cannot revive stale evidence.
// requested must be the original client patch, never a synthesized stored map.
func normalizeIntelligenceAccountPolicyField(previous *Account, extra, requested map[string]any) (map[string]any, error) {
	if err := validateIntelligenceAccountPolicyPatch(requested); err != nil {
		return nil, err
	}
	raw, selected := requested[IntelligenceDetectionConfigExtraKey]
	if config, ok := raw.(map[string]any); ok {
		if echoed, exists := config["activation_revision"]; exists {
			revision, valid := echoed.(string)
			if previous == nil || !valid || revision != IntelligenceAccountActivationRevision(previous) {
				return nil, infraerrors.BadRequest("INVALID_INTELLIGENCE_ACCOUNT_CONFIG", "activation_revision is server-managed")
			}
		}
	}
	if !selected {
		if previous != nil {
			if old, exists := previous.Extra[IntelligenceDetectionConfigExtraKey]; exists {
				extra = maps.Clone(extra)
				if extra == nil {
					extra = make(map[string]any)
				}
				extra[IntelligenceDetectionConfigExtraKey] = old
			}
		}
		return extra, nil
	}
	oldMode, oldValid := IntelligenceAccountMode(previous)
	oldRules, oldOverride, _ := intelligenceAccountRules(previous)
	mode, rules, override := "inherit", []OpenAIIntelligenceDetectionRule(nil), false
	if raw != nil {
		patch := raw.(map[string]any)
		mode = oldMode
		if value, exists := patch["mode"]; exists {
			mode = value.(string)
		}
		rules, override = oldRules, oldOverride
		if _, exists := patch["rules"]; exists {
			rules, override, _ = intelligenceAccountRules(&Account{Extra: requested})
		}
	}
	revision := IntelligenceAccountActivationRevision(previous)
	if previous == nil || mode != oldMode || !oldValid || override != oldOverride || !reflect.DeepEqual(rules, oldRules) {
		revision = uuid.NewString()
	}
	extra = maps.Clone(extra)
	if extra == nil {
		extra = make(map[string]any)
	}
	config := map[string]any{"mode": mode, "activation_revision": revision}
	if override {
		config["rules"] = intelligenceAccountRulesJSON(rules)
	}
	extra[IntelligenceDetectionConfigExtraKey] = config
	return extra, nil
}

// intelligenceAccountRules validates the same model constraints as global rules,
// while accepting only the editable account fields.
func intelligenceAccountRules(account *Account) ([]OpenAIIntelligenceDetectionRule, bool, error) {
	if account == nil {
		return nil, false, nil
	}
	config, _ := intelligenceAccountPolicyValue(account).(map[string]any)
	raw := config["rules"]
	if raw == nil {
		return nil, false, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, false, err
	}
	var entries []map[string]json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, false, err
	}
	if len(entries) == 0 {
		return nil, false, fmt.Errorf("account rules must not be empty")
	}
	for _, entry := range entries {
		for key := range entry {
			if key != "model" && key != "mode" {
				return nil, false, fmt.Errorf("unknown account rule field")
			}
		}
		if string(entry["model"]) == "null" || string(entry["mode"]) == "null" {
			return nil, false, fmt.Errorf("invalid account rule")
		}
	}
	var rules []OpenAIIntelligenceDetectionRule
	if err := json.Unmarshal(data, &rules); err != nil {
		return nil, false, err
	}
	normalized, err := NormalizeOpenAIIntelligenceDetectionConfig(OpenAIIntelligenceDetectionConfig{Rules: rules})
	return normalized.Rules, true, err
}

// PortableIntelligenceAccountExtra removes route-local server generations while
// retaining editable policy for export, import and duplication.
func PortableIntelligenceAccountExtra(extra map[string]any) map[string]any {
	out := IntelligenceAccountCanonicalView(&Account{Extra: extra}).Extra
	for _, key := range []string{IntelligenceDetectionLMDetectorConfigExtraKey} {
		if config, ok := out[key].(map[string]any); ok {
			config = maps.Clone(config)
			delete(config, "activation_revision")
			out[key] = config
		}
	}
	return out
}

func normalizeIntelligenceAccountPolicyExtra(previous *Account, extra, requested map[string]any) (map[string]any, error) {
	return normalizeIntelligenceAccountPolicyField(previous, extra, requested)
}

func intelligenceAccountRulesJSON(rules []OpenAIIntelligenceDetectionRule) []any {
	out := make([]any, 0, len(rules))
	for _, rule := range rules {
		out = append(out, map[string]any{"model": rule.Model, "mode": rule.EffectiveMode()})
	}
	return out
}

// EffectiveIntelligenceConfig keeps inherited identities compatible and gives
// overrides an identity independent of unrelated global model edits.
func EffectiveIntelligenceConfig(account *Account, cfg OpenAIIntelligenceDetectionConfig) OpenAIIntelligenceDetectionConfig {
	cfg = intelligenceLinkedAccountConfig(account, cfg)
	rules, override, err := intelligenceAccountRules(account)
	if err != nil {
		cfg.Rules = nil
		return cfg
	}
	if override {
		cfg.Rules = rules
		cfg.PolicyActivationRevision = cfg.effectivePolicyRevision()
		cfg.Revision = "account:" + cfg.PolicyActivationRevision
	}
	return cfg
}

// Excel shadows may edit only their route-local policy keys. Other inherited
// fields retain their existing guards; Spark shadows remain unsupported.
func isAllowedExcelShadowExtra(account *Account, extra map[string]any) bool {
	if !account.IsBasispointsExcelShadow() {
		return false
	}
	for key := range extra {
		if key != IntelligenceDetectionLMDetectorConfigExtraKey && key != AccountExtraOpenAIImageSizeTiers {
			return false
		}
	}
	return true
}
