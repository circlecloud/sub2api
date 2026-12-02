// Adapted from narrafork-unified-gateway internal/shared/protocol/ir.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.

// Package protocol holds the protocol-neutral request IR shared by every
// channel that accepts Anthropic Messages, OpenAI Chat Completions or OpenAI
// Responses input.
//
// It deliberately depends on no HTTP transport, credential pool or channel
// configuration: a client protocol is decoded exactly once here, and each
// channel encodes the resulting CanonicalRequest into its own upstream wire
// format. Unlike the historical per-channel transformers, this layer returns an
// error for content it cannot preserve instead of silently turning malformed
// JSON or an unknown content/tool type into an empty message.
//
// Anything a specific upstream needs to decide (which model IDs mean image
// generation, which image parameters that upstream accepts) is supplied by the
// channel through Hooks rather than hard-coded here.
package protocol

import (
	"encoding/json"
	"errors"
)

// ClientProtocol identifies the client wire protocol.
type ClientProtocol string

const (
	ProtocolAnthropic       ClientProtocol = "anthropic"
	ProtocolOpenAIChat      ClientProtocol = "openai_chat"
	ProtocolOpenAIResponses ClientProtocol = "openai_responses"
)

// RequestIntent selects the upstream operation a decoded request maps to.
type RequestIntent string

const (
	IntentAgent      RequestIntent = "agent"
	IntentCheckpoint RequestIntent = "checkpoint"
	IntentImageGen   RequestIntent = "image_gen"
	IntentWebSearch  RequestIntent = "web_search"
)

// PartKind is the protocol-neutral content part kind.
type PartKind string

const (
	PartText       PartKind = "text"
	PartThinking   PartKind = "thinking"
	PartToolCall   PartKind = "tool_call"
	PartToolResult PartKind = "tool_result"
	PartImage      PartKind = "image"
	PartVideo      PartKind = "video"
	PartAudio      PartKind = "audio"
	PartDocument   PartKind = "document"
	// PartUpstreamOnly is a block the provider emitted and the client echoed back
	// which has no representation this gateway can forward (see
	// IsUpstreamOnlyAnthropicBlock).
	//
	// It is a real IR kind rather than "return nothing" so the distinction between
	// "the client sent a block we dropped" and "the client sent no content" stays
	// visible. That difference decides whether an empty message is an error: a turn
	// consisting solely of redacted_thinking is well-formed and must not be
	// rejected, whereas a genuinely empty content array is a different case.
	// Encoders skip this kind; nothing may be sent upstream for it.
	PartUpstreamOnly PartKind = "upstream_only"
)

var (
	// ErrInvalidClientJSON is returned before any protocol-specific processing.
	ErrInvalidClientJSON = errors.New("invalid client JSON")
	// ErrUnsupportedClientProtocol means the body does not identify one of the
	// supported request protocols (or contains conflicting protocol fields).
	ErrUnsupportedClientProtocol = errors.New("unsupported client protocol")
	// ErrUnknownContentType protects against dropping a content block we cannot
	// represent upstream. Callers may use errors.Is for coarse classification.
	ErrUnknownContentType = errors.New("unknown content type")
	// ErrInvalidThinkingBlock distinguishes malformed replayed thinking content
	// from the top-level thinking configuration. The two have different fixes for
	// the caller and must not collapse into one diagnostic.
	ErrInvalidThinkingBlock = errors.New("invalid thinking content block")
	// ErrUnknownToolCall protects against malformed tool-call arguments and
	// declarations. Duplicate ids and orphan results are intentionally dropped by
	// history normalization and do not use this sentinel.
	ErrUnknownToolCall = errors.New("unknown tool call")
)

// ImageConfig carries the resolution controls an image-capable upstream accepts.
// The permitted values and the wire spelling are upstream policy and live behind
// Hooks; this type only transports what a client asked for.
type ImageConfig struct {
	AspectRatio string `json:"aspectRatio,omitempty"` // "1:1", "16:9", "9:16", "4:3", "3:4"
	ImageSize   string `json:"imageSize,omitempty"`   // "1K", "2K", "4K"
}

// CanonicalImage is media in a transport-neutral representation. Data contains
// base64 without a data: prefix when present; URL is retained for diagnostics and
// for a future fetcher, but encoders reject remote URLs explicitly.
type CanonicalImage struct {
	MediaType string `json:"mediaType,omitempty"`
	Data      string `json:"data,omitempty"`
	URL       string `json:"url,omitempty"`
}

// CanonicalMedia shares the original image representation for inline video,
// audio and documents. Kind lives on CanonicalPart and is checked against MIME.
type CanonicalMedia = CanonicalImage

// CanonicalToolCall retains the provider's call id, name and JSON arguments.
type CanonicalToolCall struct {
	ID string `json:"id,omitempty"`
	// CallID and ItemID retain the two identifiers used by Responses. For Chat
	// and Anthropic they remain empty and ID is the sole provider identifier.
	CallID string          `json:"callId,omitempty"`
	ItemID string          `json:"itemId,omitempty"`
	Name   string          `json:"name"`
	Args   json.RawMessage `json:"args"`
}

// CanonicalToolResult retains the call id/name and the original JSON output.
// Parts is populated when output is a structured content array (for example an
// Anthropic tool result containing text and an image).
type CanonicalToolResult struct {
	ID      string          `json:"id,omitempty"`
	Name    string          `json:"name,omitempty"`
	Output  json.RawMessage `json:"output"`
	Parts   []CanonicalPart `json:"parts,omitempty"`
	IsError bool            `json:"isError,omitempty"`
}

// CanonicalPart is the common IR used by all supported client protocols.
// Thought and ThoughtSignature are deliberately independent: an upstream may emit
// a signature-only part and a signature can accompany a non-thought tool/image
// part, both of which must survive a round trip.
type CanonicalPart struct {
	Kind             PartKind        `json:"kind"`
	Text             string          `json:"text,omitempty"`
	Thought          bool            `json:"thought,omitempty"`
	ThoughtSignature string          `json:"thoughtSignature,omitempty"`
	Image            *CanonicalImage `json:"image,omitempty"`
	Media            *CanonicalMedia `json:"media,omitempty"`
	// Reasoning retains Responses reasoning item metadata; encrypted content is
	// not treated as an upstream signature or ordinary answer text.
	Reasoning  json.RawMessage      `json:"reasoning,omitempty"`
	ToolCall   *CanonicalToolCall   `json:"toolCall,omitempty"`
	ToolResult *CanonicalToolResult `json:"toolResult,omitempty"`
}

// CanonicalMessage is a conversation message. Roles are system, user,
// assistant/model (encoders map assistant to the upstream's own name), and tool.
type CanonicalMessage struct {
	Role  string          `json:"role"`
	Parts []CanonicalPart `json:"parts"`
}

// CanonicalTool describes a callable function or a protocol-native web search.
type CanonicalTool struct {
	Name        string         `json:"name,omitempty"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"inputSchema,omitempty"`
	Type        string         `json:"type,omitempty"`
	WebSearch   bool           `json:"webSearch,omitempty"`
	ImageConfig *ImageConfig   `json:"imageConfig,omitempty"`
}

// CanonicalThinking preserves thinking mode without tying it to a provider.
type CanonicalThinking struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budgetTokens,omitempty"`
	Effort       string `json:"effort,omitempty"`
}

// CanonicalToolChoice uses the upstream function-calling modes, with an optional
// named function. It is validated against declarations before transmission.
type CanonicalToolChoice struct {
	Mode string `json:"mode"`
	Name string `json:"name,omitempty"`
	// DisableParallelToolUse preserves Anthropic's client-side scheduling hint.
	// Whether an upstream can honour it is that channel's decision.
	DisableParallelToolUse bool `json:"disableParallelToolUse,omitempty"`
}

// CanonicalRequest is the protocol-neutral request IR.
type CanonicalRequest struct {
	Protocol          ClientProtocol       `json:"protocol"`
	Model             string               `json:"model"`
	System            []CanonicalPart      `json:"system,omitempty"`
	Messages          []CanonicalMessage   `json:"messages"`
	Tools             []CanonicalTool      `json:"tools,omitempty"`
	Thinking          *CanonicalThinking   `json:"thinking,omitempty"`
	MaxOutputTokens   int                  `json:"maxOutputTokens,omitempty"`
	Stream            bool                 `json:"stream,omitempty"`
	Temperature       *float64             `json:"temperature,omitempty"`
	TopP              *float64             `json:"topP,omitempty"`
	TopK              *int                 `json:"topK,omitempty"`
	Intent            RequestIntent        `json:"intent"`
	StopSequences     []string             `json:"stopSequences,omitempty"`
	ToolChoice        *CanonicalToolChoice `json:"toolChoice,omitempty"`
	ParallelToolCalls *bool                `json:"parallelToolCalls,omitempty"`
	// Metadata is client-local. In particular user_id is NOT an upstream session ID.
	Metadata    map[string]json.RawMessage `json:"metadata,omitempty"`
	Reasoning   json.RawMessage            `json:"reasoning,omitempty"`
	ImageConfig *ImageConfig               `json:"imageConfig,omitempty"`
}

// RequestIntent returns the selected intent, deriving the safe default when a
// caller constructed an IR value manually.
func (r *CanonicalRequest) RequestIntent() RequestIntent {
	if r == nil || r.Intent == "" {
		return IntentAgent
	}
	return r.Intent
}
