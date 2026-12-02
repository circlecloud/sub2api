// Adapted from narrafork-unified-gateway internal/antigravity/agcore/gemini_models.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import "strings"

// ModelDescriptor describes the capability of a client-facing or physical model.
//
// External model IDs and upstream physical IDs are deliberately represented in
// the same table.  This avoids deriving capabilities from spelling conventions
// (in particular Claude's historical "-thinking" suffix) and lets an alias keep
// its capability when it maps to a different physical model.
type ModelDescriptor struct {
	ExternalModel   string
	PhysicalModel   string
	DisplayName     string
	Family          string // "gemini" or "claude"
	ThinkingCapable bool
	ThinkingBudget  int
	MaxOutputTokens int
	ContextWindow   int64
	ModelEnum       string
	AdaptiveHigh    bool
	// ThinkingLevel selects the thinkingLevel wire shape (LOW/MEDIUM/HIGH)
	// instead of thinkingBudget. Set only for models whose captured requests use
	// it; empty keeps the historical thinkingBudget shape.
	ThinkingLevel string
}

// Captured thinkingLevel values (AGCAP-20261102-A argon + Claude 5.5;
// AGCAP-20261102-B Gemini 3.8 Flash tiers).
const (
	ThinkingLevelLow    = "LOW"
	ThinkingLevelMedium = "MEDIUM"
	ThinkingLevelHigh   = "HIGH"
	ThinkingLevelXHigh  = "XHIGH"
)

// geminiModelDescriptors is the protocol registry for known physical model IDs.
// Keep this table explicit: model enums and thinking budgets are server registry
// facts, not values that can safely be inferred from a suffix. Compatibility-only
// bare names deliberately stay out of this table.
var geminiModelDescriptors = map[string]ModelDescriptor{

	webSearchFallbackModel:  {ExternalModel: webSearchFallbackModel, PhysicalModel: webSearchFallbackModel, DisplayName: "Gemini 3.5 Flash Lite", Family: "gemini", MaxOutputTokens: 65535, ContextWindow: 1048576, ModelEnum: "MODEL_PLACEHOLDER_M198"},
	"gemini-3.1-flash-lite": {ExternalModel: "gemini-3.1-flash-lite", PhysicalModel: "gemini-3.1-flash-lite", DisplayName: "Gemini 3.1 Flash Lite", Family: "gemini", MaxOutputTokens: 65535, ContextWindow: 1048576, ModelEnum: "MODEL_PLACEHOLDER_M50"},

	"gemini-4-hydrogen-low":    {ExternalModel: "gemini-4-hydrogen-low", PhysicalModel: "gemini-4-hydrogen-low", DisplayName: "Gemini 4 Hydrogen (Low)", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelLow, MaxOutputTokens: 262144, ContextWindow: 1048576, ModelEnum: "MODEL_PLACEHOLDER_M527"},
	"gemini-4-hydrogen-medium": {ExternalModel: "gemini-4-hydrogen-medium", PhysicalModel: "gemini-4-hydrogen-medium", DisplayName: "Gemini 4 Hydrogen (Medium)", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelMedium, MaxOutputTokens: 262144, ContextWindow: 1048576, ModelEnum: "MODEL_PLACEHOLDER_M526"},
	"gemini-4-hydrogen-high":   {ExternalModel: "gemini-4-hydrogen-high", PhysicalModel: "gemini-4-hydrogen-high", DisplayName: "Gemini 4 Hydrogen (High)", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelHigh, MaxOutputTokens: 262144, ContextWindow: 1048576, ModelEnum: "MODEL_PLACEHOLDER_M525"},
	"gemini-4-hydrogen-xhigh":  {ExternalModel: "gemini-4-hydrogen-xhigh", PhysicalModel: "gemini-4-hydrogen-xhigh", DisplayName: "Gemini 4 Hydrogen (XHigh)", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelXHigh, MaxOutputTokens: 262144, ContextWindow: 1048576, ModelEnum: "MODEL_PLACEHOLDER_M528"},

	"gemini-4-carbon-low":    {ExternalModel: "gemini-4-carbon-low", PhysicalModel: "gemini-4-carbon-low", DisplayName: "Gemini 4 Carbon (Low)", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelLow, MaxOutputTokens: 65536, ContextWindow: 1048576},
	"gemini-4-carbon-medium": {ExternalModel: "gemini-4-carbon-medium", PhysicalModel: "gemini-4-carbon-medium", DisplayName: "Gemini 4 Carbon (Medium)", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelMedium, MaxOutputTokens: 65536, ContextWindow: 1048576},
	"gemini-4-carbon-high":   {ExternalModel: "gemini-4-carbon-high", PhysicalModel: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelHigh, MaxOutputTokens: 65536, ContextWindow: 1048576},

	"gemini-4-argon-low":    {ExternalModel: "gemini-4-argon-low", PhysicalModel: "gemini-4-argon-low", DisplayName: "Gemini 4 Argon Low", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelLow, MaxOutputTokens: 65536, ContextWindow: 1048576, ModelEnum: "MODEL_PLACEHOLDER_M419"},
	"gemini-4-argon-medium": {ExternalModel: "gemini-4-argon-medium", PhysicalModel: "gemini-4-argon-medium", DisplayName: "Gemini 4 Argon Medium", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelMedium, MaxOutputTokens: 65536, ContextWindow: 1048576, ModelEnum: "MODEL_PLACEHOLDER_M418"},
	"gemini-4-argon-high":   {ExternalModel: "gemini-4-argon-high", PhysicalModel: "gemini-4-argon-high", DisplayName: "Gemini 4 Argon High", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelHigh, MaxOutputTokens: 65536, ContextWindow: 1048576, ModelEnum: "MODEL_PLACEHOLDER_M417"},

	"gemini-3.8-flash-tiered": {ExternalModel: "gemini-3.8-flash-tiered", PhysicalModel: "gemini-3.8-flash-tiered", DisplayName: "Gemini 3.8 Flash Tiered", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelHigh, MaxOutputTokens: 65536, ContextWindow: 1048576, ModelEnum: "MODEL_PLACEHOLDER_M322"},
	"gemini-3.8-flash-low":    {ExternalModel: "gemini-3.8-flash-low", PhysicalModel: "gemini-3.8-flash-low", DisplayName: "Gemini 3.8 Flash Low", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelLow, MaxOutputTokens: 65536, ContextWindow: 1048576, ModelEnum: "MODEL_PLACEHOLDER_M320"},
	"gemini-3.8-flash-medium": {ExternalModel: "gemini-3.8-flash-medium", PhysicalModel: "gemini-3.8-flash-medium", DisplayName: "Gemini 3.8 Flash Medium", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelMedium, MaxOutputTokens: 65536, ContextWindow: 1048576, ModelEnum: "MODEL_PLACEHOLDER_M319"},
	"gemini-3.8-flash-high":   {ExternalModel: "gemini-3.8-flash-high", PhysicalModel: "gemini-3.8-flash-high", DisplayName: "Gemini 3.8 Flash High", Family: "gemini", ThinkingCapable: true, ThinkingLevel: ThinkingLevelHigh, MaxOutputTokens: 65536, ContextWindow: 1048576, ModelEnum: "MODEL_PLACEHOLDER_M318"},
}

// GeminiModelDescriptor returns the explicit registry descriptor for model.
// The bool is false for unknown IDs; callers may then use their compatibility
// fallback without inventing an enum or pretending a registry entry exists.
func GeminiModelDescriptor(model string) (ModelDescriptor, bool) {
	m := normalizeModelID(model)
	d, ok := geminiModelDescriptors[m]
	return d, ok
}

func normalizeModelID(model string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(model)), "models/")
}

// NormalizeModelID canonicalizes model IDs from registry responses and client
// requests. fetchAvailableModels currently returns bare IDs, while a few older
// fixtures and compatibility callers use the public "models/" prefix.
func NormalizeModelID(model string) string {
	return normalizeModelID(model)
}

// StaticModelDescriptor returns the shipped metadata for a known physical or
// external model. Live registry metadata may override individual fields, but
// this fallback keeps existing monolith/distributed behaviour intact when an
// older registry omits optional fields.
func StaticModelDescriptor(model string) (ModelDescriptor, bool) {
	if descriptor, ok := GeminiModelDescriptor(model); ok {
		return descriptor, true
	}
	return ClaudeModelDescriptor(model)
}

// CompatiblePhysicalModels returns the physical ID selected by an unconfigured
// request. Exact physical IDs always select themselves and never cross tiers.
// Built-in request aliases resolve before independent physical metadata.
// The caller applies operator mappings only outside selected physical IDs/aliases.
func CompatiblePhysicalModels(model string) []string {
	normalized := normalizeModelID(model)
	if physical := PhysicalModelID(normalized); physical != normalized {
		return []string{physical}
	}
	if descriptor, ok := StaticModelDescriptor(normalized); ok && descriptor.PhysicalModel != "" {
		return []string{normalizeModelID(descriptor.PhysicalModel)}
	}
	return []string{normalized}
}

// normalizeGeminiModelName 去掉 "models/" 前缀并转小写。
func normalizeGeminiModelName(model string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(model)), "models/")
}

// IsImageModel 报告是否为 Gemini 图片生成模型（请求侧需注入
// responseModalities:["TEXT","IMAGE"] 才会输出图片）。
func IsImageModel(model string) bool {
	m := normalizeGeminiModelName(model)
	switch {
	case m == "gemini-3.1-flash-image" || strings.HasPrefix(m, "gemini-3.1-flash-image-"):
		return true
	case m == "gemini-3-pro-image" || strings.HasPrefix(m, "gemini-3-pro-image-"):
		return true
	}
	return false
}
