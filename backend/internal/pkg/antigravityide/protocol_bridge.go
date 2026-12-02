// Adapted from narrafork-unified-gateway internal/antigravity/agcore/protocol_bridge.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"encoding/json"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide/internal/protocol"
)

// ClientProtocol 等同于 protocol.ClientProtocol。
type ClientProtocol = protocol.ClientProtocol

const (
	ProtocolAnthropic       = protocol.ProtocolAnthropic
	ProtocolOpenAIChat      = protocol.ProtocolOpenAIChat
	ProtocolOpenAIResponses = protocol.ProtocolOpenAIResponses
)

// RequestIntent 等同于 protocol.RequestIntent。
type RequestIntent = protocol.RequestIntent

const (
	IntentAgent      = protocol.IntentAgent
	IntentCheckpoint = protocol.IntentCheckpoint
	IntentImageGen   = protocol.IntentImageGen
	IntentWebSearch  = protocol.IntentWebSearch

	// Request type values are kept as aliases so proxy code does not duplicate
	// captured strings when constructing a V1InternalPlan. They are the upstream
	// envelope's own spelling, which is why they stay here rather than moving to
	// the protocol package alongside the intents.
	AgentRequestType           = "agent"
	CheckpointRequestType      = "checkpoint"
	ImageGenerationRequestType = "image_gen"
	WebSearchRequestType       = "web_search"
)

const (
	PartText         = protocol.PartText
	PartThinking     = protocol.PartThinking
	PartToolCall     = protocol.PartToolCall
	PartToolResult   = protocol.PartToolResult
	PartImage        = protocol.PartImage
	PartVideo        = protocol.PartVideo
	PartAudio        = protocol.PartAudio
	PartDocument     = protocol.PartDocument
	PartUpstreamOnly = protocol.PartUpstreamOnly
)

var (
	ErrInvalidClientJSON         = protocol.ErrInvalidClientJSON
	ErrUnsupportedClientProtocol = protocol.ErrUnsupportedClientProtocol
	ErrUnknownContentType        = protocol.ErrUnknownContentType
	ErrInvalidThinkingBlock      = protocol.ErrInvalidThinkingBlock
	ErrUnknownToolCall           = protocol.ErrUnknownToolCall
)

type (
	CanonicalImage      = protocol.CanonicalImage
	CanonicalMedia      = protocol.CanonicalMedia
	CanonicalToolCall   = protocol.CanonicalToolCall
	CanonicalToolResult = protocol.CanonicalToolResult
	CanonicalPart       = protocol.CanonicalPart
	CanonicalMessage    = protocol.CanonicalMessage
	CanonicalTool       = protocol.CanonicalTool
	CanonicalThinking   = protocol.CanonicalThinking
	CanonicalToolChoice = protocol.CanonicalToolChoice
	CanonicalRequest    = protocol.CanonicalRequest
)

// antigravityDecoder 是本渠道唯一的解码器实例。它无请求状态，可并发使用，因此
// 作为包级变量而不是每请求新建。
//
// 注意 Finalize 里的顺序与上提前 DecodeClientRequestAsForModel 的尾部完全一致：
// 先 normalizeCanonicalRequestForPhysicalModel（它内部会再跑一次参数校验并按
// 物理模型裁剪），只有在 image_gen + 图片模型时才额外校验顶层图片参数与 intent
// 边界，最后才把 resolvedIntent 写回请求。把 intent 写回提前会让边界校验看到一个
// 还没被裁决的 intent。
// upstreamName 出现在共享包产生的 "... is not supported by X" 类拒绝文案里。
// 它必须与上提前硬编码的字符串逐字一致，否则既有的 400 文案会漂移。
const upstreamName = "Antigravity"

var antigravityDecoder = protocol.NewDecoder(protocol.Hooks{
	UpstreamName:        upstreamName,
	IsImageModel:        IsImageModel,
	ValidateImageConfig: validateImageConfig,

	ValidateWebSearchOptions: func(obj map[string]json.RawMessage) error {
		return protocol.RejectWebSearchOptions(obj, "the standalone executor")
	},

	StripRequestThinkingControls: isGeminiPhysicalModel,

	PreserveChatSystemPosition: true,

	DecodeReplayCipher: decodeReplayCipher,

	ReadChatMessageSignature: true,

	ResolvePhysicalModel: physicalModelForEncoding,

	Finalize: func(obj map[string]json.RawMessage, request *CanonicalRequest, finalModel string) error {
		normalized, resolvedIntent, err := normalizeCanonicalRequestForPhysicalModel(*request, finalModel, request.Intent)
		if err != nil {
			return err
		}
		if resolvedIntent == IntentImageGen && IsImageModel(finalModel) {
			if err := validateImageTopLevelParameters(obj); err != nil {
				return err
			}
			if err := validateIntentBoundary(normalized, finalModel, resolvedIntent); err != nil {
				return err
			}
		}

		if err := rejectUnsupportedClientFields(obj, request); err != nil {
			return err
		}

		if err := applyAnthropicOutputConfigEffort(obj, request, finalModel, resolvedIntent); err != nil {
			return err
		}
		request.Intent = resolvedIntent
		return nil
	},
})

// DecodeClientRequestAsForModel decodes one client protocol using the final
// upstream physical model as a semantic hint. Gemini carries its thinking tier
// in that physical model ID, so top-level client controls are removed before any
// protocol-specific parser can reject disabled, malformed or unknown values.
// The removal is deliberately shallow: historical reasoning/thought blocks and
// their signatures inside messages/input remain byte-for-byte available to the
// normal history decoders.
func DecodeClientRequestAsForModel(protocolID ClientProtocol, body []byte, physicalModel string) (*CanonicalRequest, error) {
	return antigravityDecoder.DecodeClientRequestAsForModel(protocolID, body, physicalModel)
}

var (
	decodeObject                 = protocol.DecodeObject
	stringField                  = protocol.StringField
	validateBase64               = protocol.ValidateBase64
	validateJSONValue            = protocol.ValidateJSONValue
	validateInlineMedia          = protocol.ValidateInlineMedia
	hasWebSearch                 = protocol.HasWebSearch
	isImageGenerationTool        = protocol.IsImageGenerationTool
	hasImageGenerationTool       = protocol.HasImageGenerationTool
	mergeImageConfig             = protocol.MergeImageConfig
	isUpstreamOnlyAnthropicBlock = protocol.IsUpstreamOnlyAnthropicBlock
	parseDataURI                 = protocol.ParseDataURI
)

// validateCanonicalParameters 仍按 Antigravity 接受的 imageConfig 取值校验。
func validateCanonicalParameters(r CanonicalRequest) error {
	return protocol.ValidateParameters(r, validateImageConfig)
}
