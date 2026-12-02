// Adapted from narrafork-unified-gateway internal/antigravity/agcore/gemini_types.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"encoding/json"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide/internal/protocol"
)

// V1InternalRequest v1internal 请求包装
type V1InternalRequest struct {
	Project     string        `json:"project"`
	RequestID   string        `json:"requestId,omitempty"`
	UserAgent   string        `json:"userAgent"`
	RequestType string        `json:"requestType,omitempty"`
	Model       string        `json:"model"`
	Request     GeminiRequest `json:"request"`
}

// GeminiRequest Gemini 请求内容
type GeminiRequest struct {
	Contents          []GeminiContent         `json:"contents"`
	SystemInstruction *GeminiContent          `json:"systemInstruction,omitempty"`
	GenerationConfig  *GeminiGenerationConfig `json:"generationConfig,omitempty"`
	Tools             []GeminiToolDeclaration `json:"tools,omitempty"`
	ToolConfig        *GeminiToolConfig       `json:"toolConfig,omitempty"`
	SafetySettings    []GeminiSafetySetting   `json:"safetySettings,omitempty"`
	// Labels 是官方客户端每个推理请求都带的一组字符串标签（抓包 16/16 条 agent
	// 请求都有）。缺失它是协议层可区分的特征，所以复刻。
	Labels    map[string]string `json:"labels,omitempty"`
	SessionID string            `json:"sessionId,omitempty"`
}

// GeminiContent Gemini 内容
type GeminiContent struct {
	extraFields map[string]json.RawMessage
	Role        string       `json:"role"` // user, model
	Parts       []GeminiPart `json:"parts"`
}

// GeminiPart Gemini 内容部分
type GeminiPart struct {
	signatureInCall  bool
	extraFields      map[string]json.RawMessage
	Text             string                  `json:"text,omitempty"`
	Thought          bool                    `json:"thought,omitempty"`
	ThoughtSignature string                  `json:"thoughtSignature,omitempty"`
	InlineData       *GeminiInlineData       `json:"inlineData,omitempty"`
	FunctionCall     *GeminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *GeminiFunctionResponse `json:"functionResponse,omitempty"`
}

// GeminiInlineData Gemini 内联数据（图片等）
type GeminiInlineData struct {
	extraFields map[string]json.RawMessage
	MimeType    string `json:"mimeType"`
	Data        string `json:"data"`
}

// GeminiFunctionCall Gemini 函数调用
type GeminiFunctionCall struct {
	extraFields map[string]json.RawMessage
	Name        string `json:"name"`
	Args        any    `json:"args,omitempty"`
	ID          string `json:"id,omitempty"`
}

// GeminiFunctionResponse Gemini 函数响应
type GeminiFunctionResponse struct {
	extraFields map[string]json.RawMessage
	Name        string         `json:"name"`
	Response    map[string]any `json:"response"`
	ID          string         `json:"id,omitempty"`
	// Media belongs beside response, never inside its output string/object.
	Parts []GeminiPart `json:"parts,omitempty"`
}

// GeminiGenerationConfig Gemini 生成配置
type GeminiGenerationConfig struct {
	MaxOutputTokens int                   `json:"maxOutputTokens,omitempty"`
	Temperature     *float64              `json:"temperature,omitempty"`
	TopP            *float64              `json:"topP,omitempty"`
	TopK            *int                  `json:"topK,omitempty"`
	ThinkingConfig  *GeminiThinkingConfig `json:"thinkingConfig,omitempty"`
	StopSequences   []string              `json:"stopSequences,omitempty"`
	ImageConfig     *GeminiImageConfig    `json:"imageConfig,omitempty"`
	// CandidateCount 是官方图片生成请求携带的字段（值恒为 1）。对话请求不带它。
	CandidateCount int `json:"candidateCount,omitempty"`
	// ResponseModalities declares output kinds for both generateContent and
	// streamGenerateContent. It is not a streaming-only control. Image-edit
	// requests explicitly select TEXT+IMAGE; the established text-to-image
	// request still leaves this optional field absent.
	ResponseModalities []string `json:"responseModalities,omitempty"`
}

// GeminiImageConfig Gemini 图片生成配置（gemini-3-pro-image / gemini-3.1-flash-image 等图片模型支持）
//
// 它现在是 protocol.ImageConfig 的**过渡类型别名**，而不是另一个结构体：IR 侧的
// CanonicalRequest.ImageConfig / CanonicalTool.ImageConfig 已经用共享类型，若这里
// 仍是独立结构体，两者就无法互相赋值。两边的 JSON tag 逐字相同
// （aspectRatio/imageSize，均 omitempty），所以 Gemini 线格式不变。
//
// 取值白名单（哪些 aspect ratio / image size 合法）仍是本渠道的知识，留在
// responses_request.go 的 validateImageConfig，并经 Hooks 注入共享解码器。
type GeminiImageConfig = protocol.ImageConfig

// GeminiThinkingConfig Gemini thinking 配置
//
// Two mutually exclusive wire shapes exist (AGCAP-20261102-A):
//
//	{"includeThoughts":true,"thinkingLevel":"LOW|MEDIUM|HIGH"}   level models
//	{"includeThoughts":true,"thinkingBudget":-1|0|N}             budget models
//
// The level models (gemini-4-argon-*, claude-*-5-5-*) never carry
// thinkingBudget; the budget models keep sending it even when it is 0 (flash-lite
// and checkpoint send an explicit 0, which is not the same as omitting it). A
// plain struct tag cannot express "omit budget only when a level is set", hence
// MarshalJSON. Decoding uses the ordinary tags.
type GeminiThinkingConfig struct {
	IncludeThoughts bool   `json:"includeThoughts"`
	ThinkingBudget  int    `json:"thinkingBudget"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
}

// MarshalJSON emits exactly one of thinkingLevel / thinkingBudget.
func (c GeminiThinkingConfig) MarshalJSON() ([]byte, error) {
	if c.ThinkingLevel != "" {
		return json.Marshal(struct {
			IncludeThoughts bool   `json:"includeThoughts"`
			ThinkingLevel   string `json:"thinkingLevel"`
		}{c.IncludeThoughts, c.ThinkingLevel})
	}
	return json.Marshal(struct {
		IncludeThoughts bool `json:"includeThoughts"`
		ThinkingBudget  int  `json:"thinkingBudget"`
	}{c.IncludeThoughts, c.ThinkingBudget})
}

// GeminiToolDeclaration Gemini 工具声明
type GeminiToolDeclaration struct {
	// FunctionDeclarations uses omitempty so a googleSearch-only tool does not
	// also claim an empty function list. A non-nil empty slice is an explicit
	// no-functions list and must be serialized as [] — see MarshalJSON.
	FunctionDeclarations []GeminiFunctionDecl `json:"functionDeclarations,omitempty"`
	GoogleSearch         *GeminiGoogleSearch  `json:"googleSearch,omitempty"`
}

// MarshalJSON keeps an explicit empty function list on the wire. encoding/json
// treats a non-nil empty slice as empty and omitempty would drop it, producing
// tools:[{}] — a shape the official client never sends and which Gemini 3.8
// still treats as an implicit function-calling surface.
func (t GeminiToolDeclaration) MarshalJSON() ([]byte, error) {
	if t.FunctionDeclarations == nil {
		type omitEmpty GeminiToolDeclaration
		return json.Marshal(omitEmpty(t))
	}
	return json.Marshal(struct {
		FunctionDeclarations []GeminiFunctionDecl `json:"functionDeclarations"`
		GoogleSearch         *GeminiGoogleSearch  `json:"googleSearch,omitempty"`
	}{FunctionDeclarations: t.FunctionDeclarations, GoogleSearch: t.GoogleSearch})
}

// GeminiFunctionDecl Gemini 函数声明
type GeminiFunctionDecl struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// GeminiGoogleSearch Gemini Google 搜索工具
type GeminiGoogleSearch struct {
	EnhancedContent *GeminiEnhancedContent `json:"enhancedContent,omitempty"`
}

// GeminiEnhancedContent 增强内容配置
type GeminiEnhancedContent struct {
	ImageSearch *GeminiImageSearch `json:"imageSearch,omitempty"`
}

// GeminiImageSearch 图片搜索配置
type GeminiImageSearch struct {
	MaxResultCount int `json:"maxResultCount,omitempty"`
}

// GeminiToolConfig Gemini 工具配置
type GeminiToolConfig struct {
	FunctionCallingConfig *GeminiFunctionCallingConfig `json:"functionCallingConfig,omitempty"`
}

// GeminiFunctionCallingConfig 函数调用配置
type GeminiFunctionCallingConfig struct {
	Mode                 string   `json:"mode,omitempty"` // VALIDATED, AUTO, ANY, NONE
	AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
}

// GeminiSafetySetting Gemini 安全设置
type GeminiSafetySetting struct {
	Category  string `json:"category"`
	Threshold string `json:"threshold"`
}

// V1InternalResponse v1internal 响应包装
type V1InternalResponse struct {
	Response     GeminiResponse `json:"response"`
	ResponseID   string         `json:"responseId,omitempty"`
	ModelVersion string         `json:"modelVersion,omitempty"`
	// Kind describes the original wire shape; normalization does not turn a
	// usage-only frame into content or a terminal signal.
	Kind GeminiJSONKind `json:"-"`
}

// GeminiResponse Gemini 响应
type GeminiResponse struct {
	extraFields    map[string]json.RawMessage
	Candidates     []GeminiCandidate     `json:"candidates,omitempty"`
	UsageMetadata  *GeminiUsageMetadata  `json:"usageMetadata,omitempty"`
	ResponseID     string                `json:"responseId,omitempty"`
	ModelVersion   string                `json:"modelVersion,omitempty"`
	PromptFeedback *GeminiPromptFeedback `json:"promptFeedback,omitempty"`
}

// GeminiPromptFeedback can terminate a request before any candidate exists.
type GeminiPromptFeedback struct {
	extraFields map[string]json.RawMessage
	BlockReason string `json:"blockReason,omitempty"`
}

// GeminiCandidate Gemini 候选响应
type GeminiCandidate struct {
	extraFields       map[string]json.RawMessage
	Content           *GeminiContent           `json:"content,omitempty"`
	FinishReason      string                   `json:"finishReason,omitempty"`
	Index             int                      `json:"index,omitempty"`
	GroundingMetadata *GeminiGroundingMetadata `json:"groundingMetadata,omitempty"`
}

// GeminiTokenDetail Gemini token 详情（按模态分类）
type GeminiTokenDetail struct {
	extraFields map[string]json.RawMessage
	Modality    string `json:"modality"`
	TokenCount  int    `json:"tokenCount"`
}

// GeminiUsageMetadata Gemini 用量元数据
type GeminiUsageMetadata struct {
	PromptTokenCount        int                 `json:"promptTokenCount,omitempty"`
	CandidatesTokenCount    int                 `json:"candidatesTokenCount,omitempty"`
	CachedContentTokenCount int                 `json:"cachedContentTokenCount,omitempty"`
	TotalTokenCount         int                 `json:"totalTokenCount,omitempty"`
	ThoughtsTokenCount      int                 `json:"thoughtsTokenCount,omitempty"` // thinking tokens（按输出价格计费）
	CandidatesTokensDetails []GeminiTokenDetail `json:"candidatesTokensDetails,omitempty"`
	PromptTokensDetails     []GeminiTokenDetail `json:"promptTokensDetails,omitempty"`
	// JSON presence is needed to distinguish an explicit final zero from a
	// missing field in a partial usage snapshot. MarshalJSON retains it when a
	// normalized envelope is passed to the very same streaming processor.
	present     usageFields
	decoded     bool
	extraFields map[string]json.RawMessage
}

// ImageOutputTokens 从 CandidatesTokensDetails 中提取 IMAGE 模态的 token 数
func (m *GeminiUsageMetadata) ImageOutputTokens() int {
	for _, d := range m.CandidatesTokensDetails {
		if d.Modality == "IMAGE" {
			return d.TokenCount
		}
	}
	return 0
}

// GeminiGroundingMetadata Gemini grounding 元数据（Web Search）
type GeminiGroundingMetadata struct {
	extraFields       map[string]json.RawMessage
	WebSearchQueries  []string                 `json:"webSearchQueries,omitempty"`
	GroundingChunks   []GeminiGroundingChunk   `json:"groundingChunks,omitempty"`
	GroundingSupports []GeminiGroundingSupport `json:"groundingSupports,omitempty"`
	SearchEntryPoint  *GeminiSearchEntryPoint  `json:"searchEntryPoint,omitempty"`
}

// GeminiGroundingSupport retains the exact segment/citation relationship. No
// HTML execution or outbound fetch is needed to decode grounding metadata.
type GeminiGroundingSupport struct {
	Segment               *GeminiGroundingSegment `json:"segment,omitempty"`
	GroundingChunkIndices []int                   `json:"groundingChunkIndices,omitempty"`
	ConfidenceScores      []float64               `json:"confidenceScores,omitempty"`
}

type GeminiGroundingSegment struct {
	PartIndex  int    `json:"partIndex,omitempty"`
	StartIndex int    `json:"startIndex,omitempty"`
	EndIndex   int    `json:"endIndex,omitempty"`
	Text       string `json:"text,omitempty"`
}

type GeminiSearchEntryPoint struct {
	RenderedContent string `json:"renderedContent,omitempty"`
	SDKBlob         string `json:"sdkBlob,omitempty"`
}

// GeminiGroundingChunk Gemini grounding chunk
type GeminiGroundingChunk struct {
	Web *GeminiGroundingWeb `json:"web,omitempty"`
}

// GeminiGroundingWeb Gemini grounding web 信息
type GeminiGroundingWeb struct {
	Title string `json:"title,omitempty"`
	URI   string `json:"uri,omitempty"`
}
