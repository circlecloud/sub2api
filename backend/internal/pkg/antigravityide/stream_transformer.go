// Adapted from narrafork-unified-gateway internal/antigravity/agcore/stream_transformer.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// BlockType 内容块类型
type BlockType int

const (
	BlockTypeNone BlockType = iota
	BlockTypeText
	BlockTypeThinking
	BlockTypeFunction
)

// UsageMapHook is a callback that can modify usage data before it's emitted in SSE events.
type UsageMapHook func(usageMap map[string]any)

// StreamingProcessor 流式响应处理器
type StreamingProcessor struct {
	responseState
	blockType        BlockType
	blockIndex       int
	messageStartSent bool
	messageStopSent  bool
	usedTool         bool
	pendingSignature string
	originalModel    string
	grounding        *GeminiGroundingMetadata
	usageMapHook     UsageMapHook

	// leakScanner 对无签名普通 text 做流式 <thinking>/<thought> 泄漏兜底：把上游被历史
	// 标签诱导、混进无标记正文的思考块分离到 thinking 通道。跨 chunk 半截标签由其内部
	// pending 缓冲。仅用于普通 text，thought:true 的 part 本就走 thinking，不经过它。
	leakScanner ThinkingTagScanner
}

// NewStreamingProcessor 创建流式响应处理器
func NewStreamingProcessor(originalModel string) *StreamingProcessor {
	return &StreamingProcessor{
		blockType:     BlockTypeNone,
		originalModel: originalModel,
	}
}

// SetUsageMapHook sets an optional hook that modifies usage maps before they are emitted.
func (p *StreamingProcessor) SetUsageMapHook(fn UsageMapHook) {
	p.usageMapHook = fn
}

func usageToMap(u ClaudeUsage) map[string]any {
	m := map[string]any{
		"input_tokens":  u.InputTokens,
		"output_tokens": u.OutputTokens,
	}
	if u.CacheCreationInputTokens > 0 {
		m["cache_creation_input_tokens"] = u.CacheCreationInputTokens
	}
	if u.CacheReadInputTokens > 0 {
		m["cache_read_input_tokens"] = u.CacheReadInputTokens
	}
	if u.ImageOutputTokens > 0 {
		m["image_output_tokens"] = u.ImageOutputTokens
	}
	return m
}

// ProcessLine accepts one complete SSE data frame (use SSEReader for multiline
// events). Decode errors remain observable through Err, never as fake success.
func (p *StreamingProcessor) ProcessLine(line string) []byte {
	return p.ProcessResponse(p.decodeLine(line))
}

// ProcessResponse also consumes a normalized non-streaming generateContent
// envelope, without re-encoding or parsing the JSON a second time.
func (p *StreamingProcessor) ProcessResponse(v1Resp *V1InternalResponse) []byte {
	if !p.observe(v1Resp) || p.messageStopSent {
		return nil
	}
	geminiResp := &v1Resp.Response
	var result bytes.Buffer
	if !p.messageStartSent {
		result.Write(p.emitMessageStart(v1Resp))
	}
	if len(geminiResp.Candidates) > 0 {
		candidate := &geminiResp.Candidates[0]
		if candidate.Content != nil {
			for _, part := range candidate.Content.Parts {
				result.Write(p.processPart(&part))
			}
		}
		p.responseState.captureGrounding(&p.grounding, candidate.GroundingMetadata)
	}

	return result.Bytes()
}

// Finish emits success only after an explicit terminal signal. On an incomplete
// transport it returns no completion bytes; Err and UsageSnapshot remain usable.
func (p *StreamingProcessor) Finish() ([]byte, *ClaudeUsage) {
	usage := p.UsageSnapshot()
	if p.ValidateTerminal() != nil || !p.messageStartSent {
		return nil, usage
	}
	return p.emitFinish(p.finishReason), usage
}

// MessageStartSent 报告流中是否已发出过 message_start 事件（即是否收到过有效的上游数据）
func (p *StreamingProcessor) MessageStartSent() bool {
	return p.messageStartSent
}

// emitMessageStart 发送 message_start 事件
func (p *StreamingProcessor) emitMessageStart(v1Resp *V1InternalResponse) []byte {
	if p.messageStartSent {
		return nil
	}

	usage := *p.UsageSnapshot()

	responseID := v1Resp.ResponseID
	if responseID == "" {
		responseID = v1Resp.Response.ResponseID
	}
	if responseID == "" {
		responseID = "msg_" + generateRandomID()
	}

	var usageValue any = usage
	if p.usageMapHook != nil {
		usageMap := usageToMap(usage)
		p.usageMapHook(usageMap)
		usageValue = usageMap
	}

	message := map[string]any{
		"id":            responseID,
		"type":          "message",
		"role":          "assistant",
		"content":       []any{},
		"model":         p.originalModel,
		"stop_reason":   nil,
		"stop_sequence": nil,
		"usage":         usageValue,
	}

	event := map[string]any{
		"type":    "message_start",
		"message": message,
	}

	p.messageStartSent = true
	return p.formatSSE("message_start", event)
}

// processPart 处理单个 part
//
// A signature stays on the kind of part that carried it upstream. An answer
// part's signature is emitted on that text block and a signature-only part
// becomes an empty text block with the signature. Neither is evidence of a
// thinking block, so neither is rewritten into a synthetic empty thinking block
// (NarraFork drops empty thinking blocks, which silently lost these signatures).
func (p *StreamingProcessor) processPart(part *GeminiPart) []byte {
	signature := part.ThoughtSignature

	if part.FunctionCall != nil {
		return p.processFunctionCall(part.FunctionCall, signature)
	}

	if part.InlineData != nil && part.InlineData.Data != "" {
		asText := *part
		asText.Text = geminiInlineImageMarkdown(part.InlineData.MimeType, part.InlineData.Data)
		asText.InlineData = nil
		return p.processPart(&asText)
	}

	if part.Text != "" || part.Thought || signature != "" {
		if part.Thought {
			return p.processThinking(part.Text, signature)
		}
		return p.processText(part.Text, signature)
	}
	return nil
}

// processThinking 处理 thinking
func (p *StreamingProcessor) processThinking(text, signature string) []byte {
	var result bytes.Buffer

	if p.blockType != BlockTypeThinking {
		_, _ = result.Write(p.startBlock(BlockTypeThinking, map[string]any{
			"type":     "thinking",
			"thinking": "",
		}))
	}

	if text != "" {
		_, _ = result.Write(p.emitDelta("thinking_delta", map[string]any{
			"thinking": text,
		}))
	}

	if signature != "" {
		p.pendingSignature = signature
	}

	return result.Bytes()
}

// processText 处理普通 text
func (p *StreamingProcessor) processText(text, signature string) []byte {
	var result bytes.Buffer

	if signature != "" {
		_, _ = result.Write(p.startBlock(BlockTypeText, map[string]any{
			"type":      "text",
			"text":      "",
			"signature": signature,
		}))
		if text != "" {
			_, _ = result.Write(p.emitDelta("text_delta", map[string]any{
				"text": text,
			}))
		}
		_, _ = result.Write(p.endBlock())
		return result.Bytes()
	}
	if text == "" {
		return nil
	}

	bodyText, reasoningText := p.leakScanner.Scan(text)

	if reasoningText != "" {
		if p.blockType != BlockTypeThinking {
			_, _ = result.Write(p.startBlock(BlockTypeThinking, map[string]any{
				"type":     "thinking",
				"thinking": "",
			}))
		}
		_, _ = result.Write(p.emitDelta("thinking_delta", map[string]any{
			"thinking": reasoningText,
		}))
	}

	if bodyText != "" {
		if p.blockType != BlockTypeText {
			_, _ = result.Write(p.startBlock(BlockTypeText, map[string]any{
				"type": "text",
				"text": "",
			}))
		}
		_, _ = result.Write(p.emitDelta("text_delta", map[string]any{
			"text": bodyText,
		}))
	}

	return result.Bytes()
}

// processFunctionCall 处理 function call
func (p *StreamingProcessor) processFunctionCall(fc *GeminiFunctionCall, signature string) []byte {
	var result bytes.Buffer

	p.usedTool = true

	toolID := fc.ID
	if toolID == "" {
		toolID = fmt.Sprintf("%s-%s", fc.Name, generateRandomID())
	}

	toolUse := map[string]any{
		"type":  "tool_use",
		"id":    toolID,
		"name":  fc.Name,
		"input": map[string]any{},
	}

	if signature != "" {
		toolUse["signature"] = signature
	}

	_, _ = result.Write(p.startBlock(BlockTypeFunction, toolUse))

	if fc.Args != nil {
		argsJSON, _ := json.Marshal(fc.Args)
		_, _ = result.Write(p.emitDelta("input_json_delta", map[string]any{
			"partial_json": string(argsJSON),
		}))
	}

	_, _ = result.Write(p.endBlock())

	return result.Bytes()
}

// startBlock 开始新的内容块
func (p *StreamingProcessor) startBlock(blockType BlockType, contentBlock map[string]any) []byte {
	var result bytes.Buffer

	if p.blockType != BlockTypeNone {
		_, _ = result.Write(p.endBlock())
	}

	event := map[string]any{
		"type":          "content_block_start",
		"index":         p.blockIndex,
		"content_block": contentBlock,
	}

	_, _ = result.Write(p.formatSSE("content_block_start", event))
	p.blockType = blockType

	return result.Bytes()
}

// endBlock 结束当前内容块
func (p *StreamingProcessor) endBlock() []byte {
	if p.blockType == BlockTypeNone {
		return nil
	}

	var result bytes.Buffer

	if p.blockType == BlockTypeThinking && p.pendingSignature != "" {
		_, _ = result.Write(p.emitDelta("signature_delta", map[string]any{
			"signature": p.pendingSignature,
		}))
		p.pendingSignature = ""
	}

	event := map[string]any{
		"type":  "content_block_stop",
		"index": p.blockIndex,
	}

	_, _ = result.Write(p.formatSSE("content_block_stop", event))

	p.blockIndex++
	p.blockType = BlockTypeNone

	return result.Bytes()
}

// emitDelta 发送 delta 事件
func (p *StreamingProcessor) emitDelta(deltaType string, deltaContent map[string]any) []byte {
	delta := map[string]any{
		"type": deltaType,
	}
	for k, v := range deltaContent {
		delta[k] = v
	}

	event := map[string]any{
		"type":  "content_block_delta",
		"index": p.blockIndex,
		"delta": delta,
	}

	return p.formatSSE("content_block_delta", event)
}

// emitFinish sends the one terminal sequence, after final usage is available.
func (p *StreamingProcessor) emitFinish(finishReason string) []byte {
	if p.messageStopSent || p.Err() != nil || !p.TerminalSeen() {
		return nil
	}

	var result bytes.Buffer

	if pending, inThinking := p.leakScanner.Flush(); pending != "" {
		if inThinking {
			if p.blockType != BlockTypeThinking {
				_, _ = result.Write(p.startBlock(BlockTypeThinking, map[string]any{
					"type":     "thinking",
					"thinking": "",
				}))
			}
			_, _ = result.Write(p.emitDelta("thinking_delta", map[string]any{"thinking": pending}))
		} else {
			if p.blockType != BlockTypeText {
				_, _ = result.Write(p.startBlock(BlockTypeText, map[string]any{
					"type": "text",
					"text": "",
				}))
			}
			_, _ = result.Write(p.emitDelta("text_delta", map[string]any{"text": pending}))
		}
	}

	_, _ = result.Write(p.endBlock())

	if p.grounding != nil {
		groundingText := buildGroundingText(p.grounding)
		if groundingText != "" {
			_, _ = result.Write(p.startBlock(BlockTypeText, map[string]any{
				"type": "text",
				"text": "",
			}))
			_, _ = result.Write(p.emitDelta("text_delta", map[string]any{
				"text": groundingText,
			}))
			_, _ = result.Write(p.endBlock())
		}
	}

	stopReason := mapStopReasonWithBlock(finishReason, p.usedTool, p.PolicyBlocked())

	usage := *p.UsageSnapshot()

	var usageValue any = usage
	if p.usageMapHook != nil {
		usageMap := usageToMap(usage)
		p.usageMapHook(usageMap)
		usageValue = usageMap
	}

	deltaEvent := map[string]any{
		"type": "message_delta",
		"delta": map[string]any{
			"stop_reason":   stopReason,
			"stop_sequence": nil,
		},
		"usage": usageValue,
	}

	_, _ = result.Write(p.formatSSE("message_delta", deltaEvent))

	p.messageStopSent = true
	stopEvent := map[string]any{
		"type": "message_stop",
	}
	_, _ = result.Write(p.formatSSE("message_stop", stopEvent))

	return result.Bytes()
}

// formatSSE 格式化 SSE 事件
func (p *StreamingProcessor) formatSSE(eventType string, data any) []byte {
	jsonData, err := json.Marshal(data)
	if err != nil {
		return nil
	}

	return []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", eventType, string(jsonData)))
}
