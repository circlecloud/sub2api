package kiro

import "strings"

// AnthropicThinking is the Anthropic `thinking` request parameter.
type AnthropicThinking struct {
	Type         string `json:"type,omitempty"`
	BudgetTokens int    `json:"budget_tokens,omitempty"`
}

// AnthropicEffortConfig is the shape shared by `output_config` and `reasoning`.
type AnthropicEffortConfig struct {
	Effort string `json:"effort,omitempty"`
}

// RequestedEffort returns the effort the client asked for. Named selectors win
// (output_config.effort > reasoning.effort > reasoning_effort); otherwise the
// thinking parameter is bucketed by budget. "" means nothing was requested.
func (r AnthropicRequest) RequestedEffort() string {
	for _, value := range []string{
		effortConfigValue(r.OutputConfig),
		effortConfigValue(r.Reasoning),
		r.ReasoningEffort,
	} {
		if normalized := normalizeNamedEffort(value); normalized != "" {
			return normalized
		}
	}
	return effortForThinking(r.Thinking)
}

func effortConfigValue(config *AnthropicEffortConfig) string {
	if config == nil {
		return ""
	}
	return config.Effort
}

func normalizeNamedEffort(value string) string {
	switch normalized := strings.ToLower(strings.TrimSpace(value)); normalized {
	case "none", "low", "medium", "high", "xhigh", "max":
		return normalized
	default:
		return ""
	}
}

// effortForThinking buckets the Anthropic thinking budget. An enabled thinking
// block without budget_tokens means "on, depth unspecified" and maps to medium.
func effortForThinking(thinking *AnthropicThinking) string {
	if thinking == nil {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(thinking.Type)) {
	case "disabled":
		return "none"
	case "enabled", "adaptive":
	default:
		return ""
	}
	switch {
	case thinking.BudgetTokens <= 0:
		return "medium"
	case thinking.BudgetTokens < 4096:
		return "low"
	case thinking.BudgetTokens < 16384:
		return "medium"
	default:
		return "high"
	}
}

// BuildEffortFields returns the additionalModelRequestFields for a requested
// effort, or nil when nothing should be injected ("" or "none"). The effort
// value is passed through unchanged.
func BuildEffortFields(effort string) map[string]any {
	effort = strings.TrimSpace(effort)
	if effort == "" || strings.EqualFold(effort, "none") {
		return nil
	}
	return map[string]any{
		"thinking": map[string]any{
			"type":    "adaptive",
			"display": "summarized",
		},
		"output_config": map[string]any{"effort": effort},
	}
}
