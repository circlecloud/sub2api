package service

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const AntigravityModelCapabilitiesExtraKey = "antigravity_model_capabilities"

// AntigravityModelCapability contains only original fetchAvailableModels facts.
// Pointers preserve omitted fields, zero budgets and the dynamic -1 budget.
type AntigravityModelCapability struct {
	SupportsThinking *bool  `json:"supportsThinking,omitempty"`
	ThinkingBudget   *int64 `json:"thinkingBudget,omitempty"`
	MaxOutputTokens  *int64 `json:"maxOutputTokens,omitempty"`
}

type AntigravityModelCapabilitiesSnapshot struct {
	SourceBaseURL string                                `json:"source_base_url"`
	SyncedAt      string                                `json:"synced_at"`
	Models        map[string]AntigravityModelCapability `json:"models"`
}

func (a *Account) SetAntigravityModelCapabilitiesSnapshot(snapshot AntigravityModelCapabilitiesSnapshot) {
	if a == nil {
		return
	}
	if a.Extra == nil {
		a.Extra = make(map[string]any)
	}
	a.Extra[AntigravityModelCapabilitiesExtraKey] = snapshot
}

func (a *Account) GetAntigravityModelCapabilitiesSnapshot() *AntigravityModelCapabilitiesSnapshot {
	if a == nil || a.Extra == nil {
		return nil
	}
	raw := a.Extra[AntigravityModelCapabilitiesExtraKey]
	if raw == nil {
		return nil
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var snapshot AntigravityModelCapabilitiesSnapshot
	if json.Unmarshal(body, &snapshot) != nil || len(snapshot.Models) == 0 || antigravityCapabilityOrigin(snapshot.SourceBaseURL) == "" {
		return nil
	}
	if _, err := time.Parse(time.RFC3339, snapshot.SyncedAt); err != nil {
		return nil
	}
	return &snapshot
}

func (a *Account) GetAntigravityModelCapability(modelID, baseURL string) (AntigravityModelCapability, bool) {
	snapshot := a.GetAntigravityModelCapabilitiesSnapshot()
	if snapshot == nil || antigravityCapabilityOrigin(snapshot.SourceBaseURL) != antigravityCapabilityOrigin(baseURL) {
		return AntigravityModelCapability{}, false
	}
	capability, ok := snapshot.Models[strings.TrimSpace(modelID)]
	return capability, ok
}

// Include scheme and port so local/test or reverse-proxy origins cannot share
// capabilities merely because their DNS hostname happens to match.
func antigravityCapabilityOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

func extractAntigravityModelCapabilities(body []byte, baseURL, syncedAt string) *AntigravityModelCapabilitiesSnapshot {
	var response struct {
		Models map[string]json.RawMessage `json:"models"`
	}
	if json.Unmarshal(body, &response) != nil || antigravityCapabilityOrigin(baseURL) == "" {
		return nil
	}
	snapshot := &AntigravityModelCapabilitiesSnapshot{
		SourceBaseURL: baseURL,
		SyncedAt:      syncedAt,
		Models:        make(map[string]AntigravityModelCapability),
	}
	for modelID, raw := range response.Models {
		if strings.TrimSpace(modelID) == "" {
			continue
		}
		var capability AntigravityModelCapability
		if json.Unmarshal(raw, &capability) != nil {
			capability = AntigravityModelCapability{}
		}
		// Retain empty entries too: a successful sync replaces stale capability
		// facts even when the current upstream stops describing a listed model.
		snapshot.Models[strings.TrimSpace(modelID)] = capability
	}
	if len(snapshot.Models) == 0 {
		return nil
	}
	return snapshot
}

// These nine immutable physical Flash tiers and their 65536 output limit come
// from NUG agcore/gemini_thinking.go fixedGeminiPhysicalTierBudgets and
// agcore/gemini_models.go geminiModelDescriptors (fetchAvailableModels facts,
// cross-checked against captured IDE requests). No suffix-wide inference is used.
var antigravityFixedPhysicalThinkingBudgets = map[string]int64{
	"gemini-3.6-flash-low": 1000, "gemini-3.6-flash-medium": 4000, "gemini-3.6-flash-high": -1,
	"gemini-3.7-flash-low": 1000, "gemini-3.7-flash-medium": 4000, "gemini-3.7-flash-high": -1,
	"gemini-3.8-flash-low": 1000, "gemini-3.8-flash-medium": 4000, "gemini-3.8-flash-high": -1,
}

func antigravityCompatThinkingExplicitlyDisabled(body []byte) bool {
	for _, path := range []string{"reasoning.effort", "reasoning_effort", "thinking.type"} {
		value := gjson.GetBytes(body, path)
		if value.Type != gjson.String {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(value.String())) {
		case "none", "disabled":
			return true
		}
	}
	return false
}

// applyAntigravityCompatThinking is deliberately local to ordinary AG OAuth
// Responses/Chat. Messages and shared Gemini converters keep their own contract.
func applyAntigravityCompatThinking(body []byte, account *Account, modelID string, originalBody []byte, maxTokensBeforeThinking int) ([]byte, error) {
	if account == nil || account.Platform != PlatformAntigravity || account.Type != AccountTypeOAuth ||
		!strings.HasPrefix(modelID, "gemini-") || isGeminiImageGenerationIntent([]byte(gjson.GetBytes(body, "request").Raw), modelID) {
		return body, nil
	}
	if antigravityCompatThinkingExplicitlyDisabled(originalBody) {
		// The Anthropic bridge can pad the output limit for a budget that this
		// Gemini route will not use. Keep the unpadded Responses limit.
		const outputPath = "request.generationConfig.maxOutputTokens"
		if maxTokensBeforeThinking > 0 && gjson.GetBytes(body, outputPath).Int() > int64(maxTokensBeforeThinking) {
			var err error
			body, err = sjson.SetBytes(body, outputPath, maxTokensBeforeThinking)
			if err != nil {
				return nil, err
			}
		}
		return sjson.DeleteBytes(body, "request.generationConfig.thinkingConfig")
	}

	capability, known := account.GetAntigravityModelCapability(modelID, resolveAntigravityForwardBaseURL(account))
	budget, fixed := antigravityFixedPhysicalThinkingBudgets[modelID]
	var limit int64
	if fixed {
		// Static facts cover unknown fields, but an explicit same-origin
		// contradiction is not permission to override the current registry.
		if known && ((capability.SupportsThinking != nil && !*capability.SupportsThinking) ||
			(capability.ThinkingBudget != nil && *capability.ThinkingBudget != budget)) {
			return body, nil
		}
		limit = 65536
		if known && capability.MaxOutputTokens != nil {
			limit = *capability.MaxOutputTokens
		}
	} else {
		if !known || capability.SupportsThinking == nil || !*capability.SupportsThinking ||
			capability.ThinkingBudget == nil || capability.MaxOutputTokens == nil {
			return body, nil
		}
		budget, limit = *capability.ThinkingBudget, *capability.MaxOutputTokens
	}

	// NUG's v1internal capture establishes the budget range [-1, 65535]. A
	// complete, coherent output bound is required before changing a request.
	requested := gjson.GetBytes(body, "request.generationConfig.maxOutputTokens")
	maxOutput := requested.Int()
	if requested.Type != gjson.Number || maxOutput <= 0 || requested.Float() != float64(maxOutput) ||
		budget < -1 || budget > 65535 || limit <= 0 || maxOutput > limit || (budget > 0 && limit <= budget) {
		return body, nil
	}
	if budget > 0 && maxOutput <= budget {
		maxOutput = min(maxOutput+budget, limit)
	}
	updated, err := sjson.SetBytes(body, "request.generationConfig.thinkingConfig", map[string]any{
		"includeThoughts": true,
		"thinkingBudget":  budget,
	})
	if err != nil {
		return nil, err
	}
	if maxOutput != requested.Int() {
		return sjson.SetBytes(updated, "request.generationConfig.maxOutputTokens", maxOutput)
	}
	return updated, nil
}
