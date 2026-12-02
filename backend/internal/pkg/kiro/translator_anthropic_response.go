package kiro

// Anthropic response translator.
//
// This file converts Kiro upstream events (decoded by EventStreamDecoder) to the
// Anthropic /v1/messages SSE/JSON shape. It is the canonical Kiro -> Anthropic
// response translator and is consumed by:
//   - service.kiroStreamWriter (streaming /v1/messages)
//   - service.writeKiroNonStreamingClaudeResponse (non-streaming /v1/messages)
//   - service.KiroGatewayService.ForwardAsChatCompletions / ForwardAsResponses
//     (OpenAI inbound paths, via the apicompat Anthropic <-> OpenAI bridge)
//
// The translator is IO-free: it returns structured frames/values rather than
// writing SSE bytes directly, so callers can either serialize them as Anthropic
// SSE or feed them into the apicompat OpenAI translation pipeline.

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tiktoken-go/tokenizer"
)

// AnthropicStreamFrame is one Anthropic SSE frame: an event name plus a
// structured data payload (which gets JSON-encoded and written as
// `event: <Event>\ndata: <json>\n\n`).
type AnthropicStreamFrame struct {
	Event string
	Data  map[string]any
}

// AnthropicResponseUsage mirrors the Anthropic usage block emitted on
// message_delta and the non-streaming /v1/messages response.
type AnthropicResponseUsage struct {
	InputTokens  int `json:"input_tokens,omitempty"`
	OutputTokens int `json:"output_tokens"`
	// CacheReadInputTokens is the share of the input already present in the
	// previous request's context for the same session (see
	// SplitCachedInputTokens). InputTokens excludes it, as in Anthropic usage.
	CacheReadInputTokens int `json:"cache_read_input_tokens,omitempty"`
	// ThinkingTokens is the estimated thinking share already included in
	// OutputTokens. It is internal accounting only and never serialized.
	ThinkingTokens int `json:"-"`
}

// AnthropicResponseAggregate is the non-streaming Anthropic response shape.
type AnthropicResponseAggregate struct {
	ID           string           `json:"id"`
	Type         string           `json:"type"`
	Role         string           `json:"role"`
	Model        string           `json:"model"`
	Content      []map[string]any `json:"content"`
	StopReason   string           `json:"stop_reason"`
	StopSequence *string          `json:"stop_sequence"`
	Usage        AnthropicResponseUsage
}

// AnthropicStreamConverter consumes a stream of KiroEvent values and emits
// Anthropic SSE frames. One instance per request; not safe for concurrent use.
const defaultAnthropicContextWindow = 200_000

type AnthropicStreamConverter struct {
	model         string
	messageID     string
	startedAt     time.Time
	firstTokenAt  time.Time
	contextWindow int

	// Streaming bookkeeping.
	started      bool
	textOpen     bool
	thinkingOpen bool
	// thinkingSignature is held until the open thinking block closes.
	thinkingSignature string
	sawToolUse        bool
	nextIndex         int
	stopReason        string

	// Usage accumulation.
	inputTokens  int
	outputTokens int
	// cachedContext is the previous request's usage for the same session; the
	// share of inputTokens it covers is reported as cache read.
	cachedContext CachedContext
	// outputText accumulates emitted text/thinking/tool input so output tokens
	// can be estimated when upstream does not report outputTokens.
	outputText strings.Builder
	// thinkingText accumulates visible thinking text only, for the thinking
	// share of output tokens.
	thinkingText strings.Builder

	// Finish marks whether Finish() has already produced its frames.
	finished bool
}

// NewAnthropicStreamConverter constructs a converter that emits Anthropic SSE
// frames for the given upstream model. The model field is echoed back in
// message_start and the non-streaming response.
func NewAnthropicStreamConverter(model string) *AnthropicStreamConverter {
	return NewAnthropicStreamConverterWithContextWindow(model, defaultAnthropicContextWindow)
}

func NewAnthropicStreamConverterWithContextWindow(model string, contextWindow int) *AnthropicStreamConverter {
	return NewAnthropicStreamConverterAtWithContextWindow(model, time.Now(), contextWindow)
}

// NewAnthropicStreamConverterAt is like NewAnthropicStreamConverter but lets
// the caller pin the start timestamp (used for first-token latency tracking).
func NewAnthropicStreamConverterAt(model string, start time.Time) *AnthropicStreamConverter {
	return NewAnthropicStreamConverterAtWithContextWindow(model, start, defaultAnthropicContextWindow)
}

func NewAnthropicStreamConverterAtWithContextWindow(model string, start time.Time, contextWindow int) *AnthropicStreamConverter {
	return &AnthropicStreamConverter{
		model:         model,
		messageID:     "msg_" + uuid.NewString(),
		startedAt:     start,
		contextWindow: normalizeAnthropicContextWindow(contextWindow),
	}
}

// Begin returns the initial message_start frame. Callers MUST emit this frame
// before any HandleEvent output.
func (c *AnthropicStreamConverter) Begin() AnthropicStreamFrame {
	c.started = true
	return AnthropicStreamFrame{
		Event: "message_start",
		Data: map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":            c.messageID,
				"type":          "message",
				"role":          "assistant",
				"content":       []any{},
				"model":         c.model,
				"stop_reason":   nil,
				"stop_sequence": nil,
				"usage": map[string]int{
					"input_tokens": 0,
				},
			},
		},
	}
}

// HandleEvent translates one KiroEvent into 0..N Anthropic SSE frames. It
// returns an error when the event payload contains JSON-unencodable data (e.g.
// a tool_use input map carrying unsupported types); callers should surface the
// error to the client as an Anthropic upstream_error.
func (c *AnthropicStreamConverter) HandleEvent(event KiroEvent) ([]AnthropicStreamFrame, error) {
	// usage and contextUsage events update accounting state but produce no frames here;
	// they are flushed in Finish() via message_delta.
	if event.ContextUsagePercentage != nil {
		c.inputTokens = inputTokensFromContextUsage(*event.ContextUsagePercentage, c.contextWindow)
		if *event.ContextUsagePercentage >= 100 {
			c.stopReason = "model_context_window_exceeded"
		}
		return nil, nil
	}
	if event.Usage != nil {
		if event.Usage.InputTokens > 0 || c.inputTokens == 0 {
			c.inputTokens = event.Usage.InputTokens
		}
		c.outputTokens = event.Usage.OutputTokens
		return nil, nil
	}

	switch event.Type {
	case EventTypeToolUseStart:
		c.markFirstToken()
		return nil, nil
	case EventTypeTextDelta:
		if event.Text == "" {
			return nil, nil
		}
		c.markFirstToken()
		c.outputText.WriteString(event.Text)
		out := c.closeThinkingBlock()
		if !c.textOpen {
			c.textOpen = true
			out = append(out, AnthropicStreamFrame{
				Event: "content_block_start",
				Data: map[string]any{
					"type":  "content_block_start",
					"index": c.nextIndex,
					"content_block": map[string]any{
						"type": "text",
						"text": "",
					},
				},
			})
		}
		out = append(out, AnthropicStreamFrame{
			Event: "content_block_delta",
			Data: map[string]any{
				"type":  "content_block_delta",
				"index": c.nextIndex,
				"delta": map[string]string{
					"type": "text_delta",
					"text": event.Text,
				},
			},
		})
		return out, nil
	case EventTypeThinkingDelta:
		return c.thinkingFrames(event), nil
	case EventTypeToolUse:
		return c.toolUseFrames(event.ToolUse)
	}
	return nil, nil
}

func (c *AnthropicStreamConverter) toolUseFrames(tool *KiroToolUse) ([]AnthropicStreamFrame, error) {
	if tool == nil {
		return nil, nil
	}
	out := c.closeOpenBlock()
	c.markFirstToken()
	idx := c.nextIndex
	inputJSON, err := json.Marshal(tool.Input)
	if err != nil {
		return nil, fmt.Errorf("marshal tool_use input: %w", err)
	}
	c.outputText.WriteString(tool.Name)
	c.outputText.Write(inputJSON)
	out = append(out, AnthropicStreamFrame{
		Event: "content_block_start",
		Data: map[string]any{
			"type":  "content_block_start",
			"index": idx,
			"content_block": map[string]any{
				"type":  "tool_use",
				"id":    tool.ToolUseID,
				"name":  tool.Name,
				"input": map[string]any{},
			},
		},
	})
	if len(inputJSON) > 0 && string(inputJSON) != "null" {
		out = append(out, AnthropicStreamFrame{
			Event: "content_block_delta",
			Data: map[string]any{
				"type":  "content_block_delta",
				"index": idx,
				"delta": map[string]string{
					"type":         "input_json_delta",
					"partial_json": string(inputJSON),
				},
			},
		})
	}
	out = append(out, AnthropicStreamFrame{
		Event: "content_block_stop",
		Data: map[string]any{
			"type":  "content_block_stop",
			"index": idx,
		},
	})
	c.nextIndex++
	c.sawToolUse = true
	return out, nil
}

// thinkingFrames translates one reasoning event. Visible thinking text is
// streamed as thinking_delta; the signature is held until the block closes and
// emitted as signature_delta right before content_block_stop, because Kiro may
// report it on a later event than the text. redacted_thinking is complete on
// arrival and gets its own start/stop pair.
func (c *AnthropicStreamConverter) thinkingFrames(event KiroEvent) []AnthropicStreamFrame {
	if event.Text == "" && event.Signature == "" && event.RedactedContent == "" {
		return nil
	}
	c.markFirstToken()
	var out []AnthropicStreamFrame
	if event.RedactedContent != "" {
		out = append(out, c.closeOpenBlock()...)
		idx := c.nextIndex
		out = append(out,
			AnthropicStreamFrame{
				Event: "content_block_start",
				Data: map[string]any{
					"type":  "content_block_start",
					"index": idx,
					"content_block": map[string]any{
						"type": "redacted_thinking",
						"data": event.RedactedContent,
					},
				},
			},
			contentBlockStopFrame(idx),
		)
		c.nextIndex++
	}
	if event.Text == "" && event.Signature == "" {
		return out
	}
	if !c.thinkingOpen {
		out = append(out, c.closeTextBlock()...)
		c.thinkingOpen = true
		out = append(out, AnthropicStreamFrame{
			Event: "content_block_start",
			Data: map[string]any{
				"type":  "content_block_start",
				"index": c.nextIndex,
				"content_block": map[string]any{
					"type":      "thinking",
					"thinking":  "",
					"signature": "",
				},
			},
		})
	}
	if event.Text != "" {
		c.outputText.WriteString(event.Text)
		c.thinkingText.WriteString(event.Text)
		out = append(out, AnthropicStreamFrame{
			Event: "content_block_delta",
			Data: map[string]any{
				"type":  "content_block_delta",
				"index": c.nextIndex,
				"delta": map[string]string{
					"type":     "thinking_delta",
					"thinking": event.Text,
				},
			},
		})
	}
	if event.Signature != "" {
		c.thinkingSignature = event.Signature
	}
	return out
}

// closeOpenBlock closes whichever content block is currently open. Block
// indexes are monotonic and never reused.
func (c *AnthropicStreamConverter) closeOpenBlock() []AnthropicStreamFrame {
	return append(c.closeTextBlock(), c.closeThinkingBlock()...)
}

func (c *AnthropicStreamConverter) closeTextBlock() []AnthropicStreamFrame {
	if !c.textOpen {
		return nil
	}
	c.textOpen = false
	idx := c.nextIndex
	c.nextIndex++
	return []AnthropicStreamFrame{contentBlockStopFrame(idx)}
}

// closeThinkingBlock emits the pending signature_delta (if any) before the
// block's content_block_stop; clients read the signature at stop time.
func (c *AnthropicStreamConverter) closeThinkingBlock() []AnthropicStreamFrame {
	if !c.thinkingOpen {
		return nil
	}
	c.thinkingOpen = false
	idx := c.nextIndex
	c.nextIndex++
	var out []AnthropicStreamFrame
	if c.thinkingSignature != "" {
		out = append(out, AnthropicStreamFrame{
			Event: "content_block_delta",
			Data: map[string]any{
				"type":  "content_block_delta",
				"index": idx,
				"delta": map[string]string{
					"type":      "signature_delta",
					"signature": c.thinkingSignature,
				},
			},
		})
		c.thinkingSignature = ""
	}
	return append(out, contentBlockStopFrame(idx))
}

func contentBlockStopFrame(idx int) AnthropicStreamFrame {
	return AnthropicStreamFrame{
		Event: "content_block_stop",
		Data: map[string]any{
			"type":  "content_block_stop",
			"index": idx,
		},
	}
}

// Finish flushes any open content block and emits the trailing message_delta
// (with usage + stop_reason) and message_stop frames.
func (c *AnthropicStreamConverter) Finish() []AnthropicStreamFrame {
	if c.finished {
		return nil
	}
	c.finished = true
	out := c.closeOpenBlock()
	stopReason := c.stopReason
	if stopReason == "" {
		stopReason = "end_turn"
		if c.sawToolUse {
			stopReason = "tool_use"
		}
	}
	usage := map[string]int{
		"output_tokens": c.OutputTokens(),
	}
	if c.inputTokens > 0 {
		input, cacheRead := SplitCachedInputTokens(c.inputTokens, c.cachedContext)
		usage["input_tokens"] = input
		if cacheRead > 0 {
			usage["cache_read_input_tokens"] = cacheRead
		}
	}
	out = append(out, AnthropicStreamFrame{
		Event: "message_delta",
		Data: map[string]any{
			"type": "message_delta",
			"delta": map[string]any{
				"stop_reason":   stopReason,
				"stop_sequence": nil,
			},
			"usage": usage,
		},
	})
	out = append(out, AnthropicStreamFrame{
		Event: "message_stop",
		Data: map[string]any{
			"type": "message_stop",
		},
	})
	return out
}

// ErrorFrame builds an Anthropic-style error SSE frame. If a content block is
// open it returns a closing frame plus the error frame; otherwise just the
// error frame.
func (c *AnthropicStreamConverter) ErrorFrame(errType, message string) []AnthropicStreamFrame {
	if errType == "" {
		errType = "upstream_error"
	}
	if message == "" {
		message = "upstream error"
	}
	out := c.closeOpenBlock()
	out = append(out, AnthropicStreamFrame{
		Event: "error",
		Data: map[string]any{
			"type": "error",
			"error": map[string]string{
				"type":    errType,
				"message": message,
			},
		},
	})
	return out
}

// MessageID returns the synthetic message id used in the message_start frame.
func (c *AnthropicStreamConverter) MessageID() string { return c.messageID }

// Model returns the upstream model echoed in the response.
func (c *AnthropicStreamConverter) Model() string { return c.model }

// SetCachedContext sets the previous request's usage for the same session.
// The input it covers (see SplitCachedInputTokens) is reported as
// cache_read_input_tokens.
func (c *AnthropicStreamConverter) SetCachedContext(prev CachedContext) {
	c.cachedContext = prev
}

// InputTokens returns the uncached share of the observed input token count.
func (c *AnthropicStreamConverter) InputTokens() int {
	input, _ := SplitCachedInputTokens(c.inputTokens, c.cachedContext)
	return input
}

// CacheReadInputTokens returns the share of the observed input token count
// already present in the previous request's context.
func (c *AnthropicStreamConverter) CacheReadInputTokens() int {
	_, cacheRead := SplitCachedInputTokens(c.inputTokens, c.cachedContext)
	return cacheRead
}

// TotalInputTokens returns the observed input token count before the cache
// split; it equals InputTokens() + CacheReadInputTokens().
func (c *AnthropicStreamConverter) TotalInputTokens() int { return c.inputTokens }

// CachedContext is the previous request's usage for the same session: its
// total input (before any cache split) and its output.
type CachedContext struct {
	InputTokens  int
	OutputTokens int
}

// SplitCachedInputTokens splits a total input token count into the uncached
// share and the share already present in the previous request's context:
//
//   - total >= prev input + prev output: the conversation continued, so the
//     previous input and output are both read from cache;
//   - total >= prev input: the previous output was dropped or rewritten
//     (regenerated, or resent after a disconnect), so only the previous
//     input is;
//   - otherwise the context was compacted, rewritten or replaced, and
//     nothing is.
//
// A negative previous output counts as 0. input + cacheRead always equals
// total.
func SplitCachedInputTokens(total int, prev CachedContext) (input, cacheRead int) {
	if total <= 0 || prev.InputTokens <= 0 {
		return total, 0
	}
	prevOutput := max(prev.OutputTokens, 0)
	switch {
	case total >= prev.InputTokens+prevOutput:
		cacheRead = prev.InputTokens + prevOutput
	case total >= prev.InputTokens:
		cacheRead = prev.InputTokens
	}
	return total - cacheRead, cacheRead
}

// OutputTokens returns the most recently observed upstream output token count,
// falling back to an estimate of the emitted content when upstream reports none.
func (c *AnthropicStreamConverter) OutputTokens() int {
	if c.outputTokens > 0 {
		return c.outputTokens
	}
	return EstimateOutputTokens(c.outputText.String())
}

// ThinkingTokens returns the estimated thinking share of OutputTokens. Kiro does
// not report reasoning tokens, so visible thinking text is estimated locally.
func (c *AnthropicStreamConverter) ThinkingTokens() int {
	return clampThinkingTokens(c.thinkingText.String(), c.OutputTokens())
}

// clampThinkingTokens estimates thinking tokens and bounds them to
// [0, outputTokens] so the thinking share never exceeds total output.
func clampThinkingTokens(thinkingText string, outputTokens int) int {
	n := EstimateOutputTokens(thinkingText)
	if n > outputTokens {
		n = outputTokens
	}
	if n < 0 {
		return 0
	}
	return n
}

// FirstTokenLatency returns the time from converter start to the first textual
// or tool-call event. Returns 0 if no token has been observed yet.
func (c *AnthropicStreamConverter) FirstTokenLatency() time.Duration {
	if c.firstTokenAt.IsZero() {
		return 0
	}
	return c.firstTokenAt.Sub(c.startedAt)
}

// FirstTokenAt returns the wall-clock time of the first textual or tool-call
// event, or the zero time if no token has been observed yet.
func (c *AnthropicStreamConverter) FirstTokenAt() time.Time {
	if c == nil {
		return time.Time{}
	}
	return c.firstTokenAt
}

func (c *AnthropicStreamConverter) markFirstToken() {
	if !c.firstTokenAt.IsZero() {
		return
	}
	c.firstTokenAt = time.Now()
}

// AggregateAnthropicResponse collapses a slice of KiroEvent into a non-streaming
// Anthropic /v1/messages response. The model parameter is echoed back to the
// caller as the response model.
func AggregateAnthropicResponse(model string, events []KiroEvent) *AnthropicResponseAggregate {
	return AggregateAnthropicResponseWithContextWindow(model, events, defaultAnthropicContextWindow)
}

func AggregateAnthropicResponseWithContextWindow(model string, events []KiroEvent, contextWindow int) *AnthropicResponseAggregate {
	contextWindow = normalizeAnthropicContextWindow(contextWindow)
	usage := AnthropicResponseUsage{}
	blocks := make([]map[string]any, 0)
	hasToolUse := false
	var stopReason string
	var textBuf, thinkingBuf, thinkingSignature string
	var outputText, thinkingText strings.Builder
	thinkingPending := false

	flushText := func() {
		if textBuf == "" {
			return
		}
		blocks = append(blocks, map[string]any{"type": "text", "text": textBuf})
		textBuf = ""
	}
	flushThinking := func() {
		if !thinkingPending {
			return
		}
		blocks = append(blocks, map[string]any{"type": "thinking", "thinking": thinkingBuf, "signature": thinkingSignature})
		thinkingBuf, thinkingSignature, thinkingPending = "", "", false
	}

	for _, event := range events {
		switch event.Type {
		case EventTypeTextDelta:
			if event.Text == "" {
				continue
			}
			flushThinking()
			textBuf += event.Text
			outputText.WriteString(event.Text)
		case EventTypeThinkingDelta:
			if event.RedactedContent != "" {
				flushText()
				flushThinking()
				blocks = append(blocks, map[string]any{"type": "redacted_thinking", "data": event.RedactedContent})
			}
			if event.Text == "" && event.Signature == "" {
				continue
			}
			flushText()
			thinkingPending = true
			thinkingBuf += event.Text
			outputText.WriteString(event.Text)
			thinkingText.WriteString(event.Text)
			if event.Signature != "" {
				thinkingSignature = event.Signature
			}
		case EventTypeToolUse:
			flushThinking()
			flushText()
			if event.ToolUse != nil {
				input := event.ToolUse.Input
				if input == nil {
					input = map[string]any{}
				}
				outputText.WriteString(event.ToolUse.Name)
				if inputJSON, err := json.Marshal(input); err == nil {
					outputText.Write(inputJSON)
				}
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    event.ToolUse.ToolUseID,
					"name":  event.ToolUse.Name,
					"input": input,
				})
				hasToolUse = true
			}
		case EventTypeUsage:
			if event.Usage != nil {
				if event.Usage.InputTokens > 0 || usage.InputTokens == 0 {
					usage.InputTokens = event.Usage.InputTokens
				}
				usage.OutputTokens = event.Usage.OutputTokens
			}
		case EventTypeContextUsage:
			if event.ContextUsagePercentage != nil {
				usage.InputTokens = inputTokensFromContextUsage(*event.ContextUsagePercentage, contextWindow)
				if *event.ContextUsagePercentage >= 100 {
					stopReason = "model_context_window_exceeded"
				}
			}
		}
	}
	flushThinking()
	flushText()
	if usage.OutputTokens <= 0 {
		usage.OutputTokens = EstimateOutputTokens(outputText.String())
	}
	usage.ThinkingTokens = clampThinkingTokens(thinkingText.String(), usage.OutputTokens)

	if blocks == nil {
		blocks = []map[string]any{}
	}
	if stopReason == "" {
		stopReason = "end_turn"
		if hasToolUse {
			stopReason = "tool_use"
		}
	}

	return &AnthropicResponseAggregate{
		ID:           "msg_" + uuid.NewString(),
		Type:         "message",
		Role:         "assistant",
		Model:        model,
		Content:      blocks,
		StopReason:   stopReason,
		StopSequence: nil,
		Usage:        usage,
	}
}

// inputTokensFromContextUsage backs out an approximate input-token count from
// the Kiro contextUsagePercentage event using the configured context window.
func inputTokensFromContextUsage(percentage float64, contextWindow int) int {
	if percentage <= 0 || contextWindow <= 0 {
		return 0
	}
	if percentage > 100 {
		percentage = 100
	}
	return int(math.Round(percentage * float64(contextWindow) / 100))
}

func normalizeAnthropicContextWindow(contextWindow int) int {
	if contextWindow <= 0 {
		return defaultAnthropicContextWindow
	}
	return contextWindow
}

var (
	outputTokenCodecOnce sync.Once
	outputTokenCodec     tokenizer.Codec
)

// outputTokensCodec caches the o200k_base codec, the encoding the local
// Anthropic count_tokens estimate uses for Claude models.
func outputTokensCodec() tokenizer.Codec {
	outputTokenCodecOnce.Do(func() {
		codec, err := tokenizer.Get(tokenizer.O200kBase)
		if err == nil {
			outputTokenCodec = codec
		}
	})
	return outputTokenCodec
}

// EstimateOutputTokens counts tokens for generated content when Kiro omits
// tokenUsage.outputTokens, using the o200k_base tokenizer. When the tokenizer
// is unavailable it falls back to a character heuristic.
func EstimateOutputTokens(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if codec := outputTokensCodec(); codec != nil {
		if n, err := codec.Count(s); err == nil {
			return n
		}
	}
	return estimateOutputTokensByChars(s)
}

// estimateOutputTokensByChars approximates ~4 runes per token for ASCII-heavy
// text and ~1 rune per token for CJK-heavy text.
func estimateOutputTokensByChars(s string) int {
	runes := []rune(s)
	if len(runes) == 0 {
		return 0
	}
	ascii := 0
	for _, r := range runes {
		if r <= 0x7f {
			ascii++
		}
	}
	if float64(ascii)/float64(len(runes)) >= 0.8 {
		return (len(runes) + 3) / 4
	}
	return len(runes)
}
