package antigravityide

import (
	"encoding/json"
	"sort"
	"strings"
)

// ModelIDs is an owned, sorted directory of the fixed source registry and its
// supported image executor. It is not a request-admission whitelist.
func ModelIDs() []string {
	ids := make(map[string]struct{}, len(geminiModelDescriptors)+len(claudeModelDescriptors)+2)
	for id := range geminiModelDescriptors {
		ids[id] = struct{}{}
	}
	for id := range claudeModelDescriptors {
		ids[id] = struct{}{}
	}
	ids["gemini-3.1-flash-image"] = struct{}{}
	ids["gpt-oss-120b-medium"] = struct{}{}
	result := make([]string, 0, len(ids))
	for id := range ids {
		result = append(result, id)
	}
	sort.Strings(result)
	return result
}

// ModelDescriptorFromAvailableModel adapts a single fetchAvailableModels.models
// entry using fixed-source model_registry.go descriptorFromRegistry semantics:
// maxTokens is context, not output; explicit live fields refine static defaults.
// thinkingLevel is read from raw registry extensions for newly introduced IDs.
func ModelDescriptorFromAvailableModel(model string, raw json.RawMessage) (ModelDescriptor, bool) {
	model = NormalizeModelID(model)
	var object map[string]json.RawMessage
	if model == "" || json.Unmarshal(raw, &object) != nil || object == nil {
		return ModelDescriptor{}, false
	}
	var entry struct {
		DisplayName      string `json:"displayName"`
		SupportsThinking *bool  `json:"supportsThinking"`
		ThinkingBudget   *int   `json:"thinkingBudget"`
		ThinkingLevel    string `json:"thinkingLevel"`
		MaxTokens        *int64 `json:"maxTokens"`
		MaxOutputTokens  *int   `json:"maxOutputTokens"`
		ContextWindow    *int64 `json:"contextWindow"`
		InputTokenLimit  *int64 `json:"inputTokenLimit"`
		ModelEnum        string `json:"modelEnum"`
	}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return ModelDescriptor{}, false
	}
	descriptor, _ := StaticModelDescriptor(model)
	descriptor.ExternalModel = model
	descriptor.PhysicalModel = model
	if name := strings.TrimSpace(entry.DisplayName); name != "" {
		descriptor.DisplayName = name
	}
	if descriptor.Family == "" {
		if strings.HasPrefix(model, "gemini-") {
			descriptor.Family = "gemini"
		} else if strings.HasPrefix(model, "claude-") {
			descriptor.Family = "claude"
		}
	}
	if entry.SupportsThinking != nil {
		descriptor.ThinkingCapable = *entry.SupportsThinking
	}
	if entry.ThinkingBudget != nil {
		descriptor.ThinkingBudget = *entry.ThinkingBudget
	}
	if level := strings.ToUpper(strings.TrimSpace(entry.ThinkingLevel)); level != "" {
		switch level {
		case ThinkingLevelLow, ThinkingLevelMedium, ThinkingLevelHigh, ThinkingLevelXHigh:
			descriptor.ThinkingLevel = level
		default:
			return ModelDescriptor{}, false
		}
	}
	if entry.MaxOutputTokens != nil && *entry.MaxOutputTokens > 0 {
		descriptor.MaxOutputTokens = *entry.MaxOutputTokens
	}
	switch {
	case entry.ContextWindow != nil && *entry.ContextWindow > 0:
		descriptor.ContextWindow = *entry.ContextWindow
	case entry.InputTokenLimit != nil && *entry.InputTokenLimit > 0:
		descriptor.ContextWindow = *entry.InputTokenLimit
	case entry.MaxTokens != nil && *entry.MaxTokens > 0:
		descriptor.ContextWindow = *entry.MaxTokens
	}
	if enum := strings.TrimSpace(entry.ModelEnum); enum != "" {
		descriptor.ModelEnum = enum
	}
	return descriptor, true
}

func matchingModelDescriptor(model string, descriptors []*ModelDescriptor) *ModelDescriptor {
	if len(descriptors) == 0 || descriptors[0] == nil {
		return nil
	}
	descriptor := *descriptors[0]
	if NormalizeModelID(descriptor.PhysicalModel) == "" || NormalizeModelID(descriptor.PhysicalModel) != NormalizeModelID(model) {
		return nil
	}
	return &descriptor
}
