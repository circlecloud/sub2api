// Adapted from narrafork-unified-gateway internal/antigravity/agcore/claude_types.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"encoding/json"
	"strings"
)

// ThinkingConfig Thinking 配置
type ThinkingConfig struct {
	Type         string `json:"type"`                    // "enabled" / "adaptive" / "disabled"
	BudgetTokens int    `json:"budget_tokens,omitempty"` // thinking budget
}

// ClaudeTool Claude 工具定义
// 支持两种格式：
// 1. 标准格式: { "name": "...", "description": "...", "input_schema": {...} }
// 2. Custom 格式 (MCP): { "type": "custom", "name": "...", "custom": { "description": "...", "input_schema": {...} } }
type ClaudeTool struct {
	Type        string          `json:"type,omitempty"` // "custom" 或空（标准格式）
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`  // 标准格式使用
	InputSchema map[string]any  `json:"input_schema,omitempty"` // 标准格式使用
	Custom      *CustomToolSpec `json:"custom,omitempty"`       // custom 格式使用
}

// CustomToolSpec MCP custom 工具规格
type CustomToolSpec struct {
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
}

// SystemBlock system prompt 数组形式的元素
type SystemBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ClaudeResponse Claude Messages API 响应
type ClaudeResponse struct {
	ID           string              `json:"id"`
	Type         string              `json:"type"` // "message"
	Role         string              `json:"role"` // "assistant"
	Model        string              `json:"model"`
	Content      []ClaudeContentItem `json:"content"`
	StopReason   string              `json:"stop_reason,omitempty"`   // end_turn, tool_use, max_tokens
	StopSequence *string             `json:"stop_sequence,omitempty"` // null 或具体值
	Usage        ClaudeUsage         `json:"usage"`
}

// ClaudeContentItem Claude 响应内容项
type ClaudeContentItem struct {
	Type string `json:"type"` // text, thinking, tool_use

	// text
	Text string `json:"text,omitempty"`

	// thinking
	Thinking  string `json:"thinking,omitempty"`
	Signature string `json:"signature,omitempty"`

	// tool_use
	ID    string `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
	Input any    `json:"input,omitempty"`
}

// signedTextBlock carries an upstream signature on the text part that it
// signed. A signature-only part has empty text: it stays a text block so the
// client can echo it back to the same kind of Gemini part.
func signedTextBlock(text, signature string) ClaudeContentItem {
	return ClaudeContentItem{Type: "text", Text: text, Signature: signature}
}

// MarshalJSON keeps the text field present on text blocks. Anthropic requires
// it, and omitempty would otherwise drop it from a signature-only block.
func (c ClaudeContentItem) MarshalJSON() ([]byte, error) {
	type wire ClaudeContentItem
	if c.Type != "text" {
		return json.Marshal(wire(c))
	}
	return json.Marshal(struct {
		Type      string `json:"type"`
		Text      string `json:"text"`
		Signature string `json:"signature,omitempty"`
	}{Type: c.Type, Text: c.Text, Signature: c.Signature})
}

// ClaudeUsage Claude 用量统计
type ClaudeUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens,omitempty"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens,omitempty"`
	ImageOutputTokens        int `json:"image_output_tokens,omitempty"`
	// Accounting metadata; OutputTokens already includes thinking tokens.
	ThinkingTokens int `json:"-"`
	SearchCount    int `json:"-"`
}

// nonNegative 将 token 计数下限截到 0。Gemini 的 promptTokenCount 理论上包含
// cachedContentTokenCount，减去缓存后应 >= 0；但上游偶发异常（cached > prompt）
// 会得到负值，进而在 gateway 侧产生负计费。这里统一兜底。
func nonNegative(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

// mapStopReason 把 Gemini 的 finishReason 映射为 Claude 的 stop_reason。
//
// 存在工具调用时优先返回 tool_use（Gemini 的 finishReason 此时通常是 STOP）。
// 安全类截断（SAFETY / RECITATION / BLOCKLIST / PROHIBITED_CONTENT / SPII /
// IMAGE_SAFETY）映射为 Anthropic 的 refusal，让下游能把它和正常 end_turn
// 区分开并禁止 reasoning-only / 空响应自动重试。原始词汇继续走
// UsageReport.StopReason，不另外加 SSE 字段。
// policyBlocked 覆盖 finishReason：输入侧策略阻断（AGCAP-20260920-B/G07）压根不带
// finishReason，所以任何以 finishReason 为唯一输入的映射都会把它报成 end_turn。
// usedTool 不可能与它同时为真（被阻断的请求没有生成任何工具调用），但这里仍把
// policyBlocked 排在最前，让"上游拒绝受理"永远不被其他分支盖掉。
func mapStopReasonWithBlock(finishReason string, usedTool, policyBlocked bool) string {
	if policyBlocked {
		return "refusal"
	}
	return mapStopReason(finishReason, usedTool)
}

func mapStopReason(finishReason string, usedTool bool) string {
	if usedTool {
		return "tool_use"
	}
	switch finishReason {
	case "MAX_TOKENS":
		return "max_tokens"
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY":
		return "refusal"
	default:

		return "end_turn"
	}
}

// modelDef Antigravity 模型定义（内部使用）
type modelDef struct {
	ID          string
	DisplayName string
	CreatedAt   string // 仅 Claude API 格式使用
	IsReasoning bool
}

// Claude model capabilities are explicit rather than inferred from a model-name
// suffix.
//
// Claude 5.5 (registry 2026-11-02, AGCAP-20261102-A): six physical IDs, the tier
// in the ID, sent as thinkingConfig.thinkingLevel (6/6 captured requests, no
// thinkingBudget), maxOutputTokens 128000 (6/6), context 1000000. The 4.6 IDs
// (claude-opus-4-6-thinking / claude-sonnet-4-6 and the -thinking alias) are no
// longer in the registry and were removed rather than kept as dormant entries
// that would invite re-exposure.
var claudeModelDescriptors = map[string]ModelDescriptor{
	"claude-opus-5-5-low":      {ExternalModel: "claude-opus-5-5-low", PhysicalModel: "claude-opus-5-5-low", DisplayName: "Claude Opus 5.5 Low", Family: "claude", ThinkingCapable: true, ThinkingLevel: ThinkingLevelLow, MaxOutputTokens: 128000, ContextWindow: 1000000, ModelEnum: "MODEL_PLACEHOLDER_M400"},
	"claude-opus-5-5-medium":   {ExternalModel: "claude-opus-5-5-medium", PhysicalModel: "claude-opus-5-5-medium", DisplayName: "Claude Opus 5.5 Medium", Family: "claude", ThinkingCapable: true, ThinkingLevel: ThinkingLevelMedium, MaxOutputTokens: 128000, ContextWindow: 1000000, ModelEnum: "MODEL_PLACEHOLDER_M401"},
	"claude-opus-5-5-high":     {ExternalModel: "claude-opus-5-5-high", PhysicalModel: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 High", Family: "claude", ThinkingCapable: true, ThinkingLevel: ThinkingLevelHigh, MaxOutputTokens: 128000, ContextWindow: 1000000, ModelEnum: "MODEL_PLACEHOLDER_M402"},
	"claude-sonnet-5-5-low":    {ExternalModel: "claude-sonnet-5-5-low", PhysicalModel: "claude-sonnet-5-5-low", DisplayName: "Claude Sonnet 5.5 Low", Family: "claude", ThinkingCapable: true, ThinkingLevel: ThinkingLevelLow, MaxOutputTokens: 128000, ContextWindow: 1000000, ModelEnum: "MODEL_PLACEHOLDER_M403"},
	"claude-sonnet-5-5-medium": {ExternalModel: "claude-sonnet-5-5-medium", PhysicalModel: "claude-sonnet-5-5-medium", DisplayName: "Claude Sonnet 5.5 Medium", Family: "claude", ThinkingCapable: true, ThinkingLevel: ThinkingLevelMedium, MaxOutputTokens: 128000, ContextWindow: 1000000, ModelEnum: "MODEL_PLACEHOLDER_M404"},
	"claude-sonnet-5-5-high":   {ExternalModel: "claude-sonnet-5-5-high", PhysicalModel: "claude-sonnet-5-5-high", DisplayName: "Claude Sonnet 5.5 High", Family: "claude", ThinkingCapable: true, ThinkingLevel: ThinkingLevelHigh, MaxOutputTokens: 128000, ContextWindow: 1000000, ModelEnum: "MODEL_PLACEHOLDER_M405"},
}

// ClaudeModelDescriptor returns the explicit capability descriptor for a Claude
// external or physical model. Unknown models deliberately return false.
func ClaudeModelDescriptor(model string) (ModelDescriptor, bool) {
	d, ok := claudeModelDescriptors[normalizeModelID(model)]
	return d, ok
}

// IsClaudeThinkingModel is the public compatibility-aware capability predicate.
func IsClaudeThinkingModel(model string) bool {
	d, ok := ClaudeModelDescriptor(model)
	return ok && d.ThinkingCapable
}

// Selected Gemini public catalog IDs (registry 2026-11-02). The 2.5 labels are
// public names and must not copy the live registry's "Gemini 3.5 Flash Lite".
// Retired upstream and therefore not listed: gemini-3.6-flash-*, gemini-3.7-flash-*
// (incl. tiered), gemini-3.1-pro-low/-high (gemini-pro-agent).
var geminiModels = []modelDef{
	{ID: "gemini-4-hydrogen-low", DisplayName: "Gemini 4 Hydrogen (Low)"},
	{ID: "gemini-4-hydrogen-medium", DisplayName: "Gemini 4 Hydrogen (Medium)"},
	{ID: "gemini-4-hydrogen-high", DisplayName: "Gemini 4 Hydrogen (High)"},
	{ID: "gemini-4-hydrogen-xhigh", DisplayName: "Gemini 4 Hydrogen (XHigh)"},

	{ID: "gemini-4-carbon-low", DisplayName: "Gemini 4 Carbon (Low)"},
	{ID: "gemini-4-carbon-medium", DisplayName: "Gemini 4 Carbon (Medium)"},
	{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)"},
	{ID: "gemini-4-argon-low", DisplayName: "Gemini 4 Argon Low", CreatedAt: "2026-11-02T00:00:00Z"},
	{ID: "gemini-4-argon-medium", DisplayName: "Gemini 4 Argon Medium", CreatedAt: "2026-11-02T00:00:00Z"},
	{ID: "gemini-4-argon-high", DisplayName: "Gemini 4 Argon High", CreatedAt: "2026-11-02T00:00:00Z"},
	{ID: "gemini-2.5-flash", DisplayName: "Gemini 2.5 Flash"},
	{ID: "gemini-2.5-flash-lite", DisplayName: "Gemini 2.5 Flash Lite"},
	{ID: "gemini-2.5-flash-thinking", DisplayName: "Gemini 2.5 Flash Thinking"},
	{ID: "gemini-3-flash", DisplayName: "Gemini 3 Flash", CreatedAt: "2026-02-19T00:00:00Z"},
	{ID: "gemini-3.5-flash-lite", DisplayName: "Gemini 3.5 Flash Lite"},
	{ID: "gemini-3.8-flash-low", DisplayName: "Gemini 3.8 Flash Low", CreatedAt: "2026-09-03T00:00:00Z"},
	{ID: "gemini-3.8-flash-medium", DisplayName: "Gemini 3.8 Flash Medium", CreatedAt: "2026-09-03T00:00:00Z"},
	{ID: "gemini-3.8-flash-high", DisplayName: "Gemini 3.8 Flash High", CreatedAt: "2026-09-03T00:00:00Z"},
	{ID: "gemini-3.1-flash-image", DisplayName: "Gemini 3.1 Flash Image", CreatedAt: "2026-08-14T00:00:00Z"},

	{ID: "gemini-3.1-flash-lite", DisplayName: "Gemini 3.1 Flash Lite", CreatedAt: "2026-08-14T00:00:00Z"},
}

// IsGeminiReasoningModel 判断是否为不支持参数和强制 ToolConfig 的 Gemini 推理模型
func IsGeminiReasoningModel(modelID string) bool {
	lowerID := strings.ToLower(modelID)
	for _, m := range geminiModels {
		if strings.Contains(lowerID, m.ID) && m.IsReasoning {
			return true
		}
	}
	return false
}
