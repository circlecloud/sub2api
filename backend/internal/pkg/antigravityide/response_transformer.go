// Adapted from narrafork-unified-gateway internal/antigravity/agcore/response_transformer.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"crypto/rand"

	"fmt"
	"sync/atomic"
	"time"
)

// NonStreamingProcessor 非流式响应处理器
type NonStreamingProcessor struct {
	responseState
	contentBlocks     []ClaudeContentItem
	textBuilder       string
	thinkingBuilder   string
	thinkingSignature string
	hasToolCall       bool
	responseID        string
}

// NewNonStreamingProcessor 创建非流式响应处理器
func NewNonStreamingProcessor() *NonStreamingProcessor {
	return &NonStreamingProcessor{
		contentBlocks: make([]ClaudeContentItem, 0),
	}
}

// Process is the source-compatible helper for already decoded test/call sites.
func (p *NonStreamingProcessor) Process(geminiResp *GeminiResponse, responseID, originalModel string) *ClaudeResponse {
	response, _ := p.ProcessResponse(&V1InternalResponse{Response: *geminiResp, ResponseID: responseID}, originalModel)
	return response
}

// ProcessLine accepts a complete SSE data frame, including an explicit [DONE].
func (p *NonStreamingProcessor) ProcessLine(line, originalModel string) (*ClaudeResponse, error) {
	response := p.decodeLine(line)
	if response != nil {
		return p.ProcessResponse(response, originalModel)
	}
	if p.Err() != nil {
		return nil, p.Err()
	}
	if p.TerminalSeen() {
		p.flushThinking()
		p.flushText()
	}
	return p.buildResponse(&GeminiResponse{}, p.responseID, originalModel), nil
}

// ProcessResponse accumulates one decoded frame. Call ValidateTerminal at EOF;
// an ordinary content frame is not a complete generation by itself.
func (p *NonStreamingProcessor) ProcessResponse(v1Resp *V1InternalResponse, originalModel string) (*ClaudeResponse, error) {
	if v1Resp == nil {
		return nil, ErrInvalidUpstreamResponse
	}
	if id := firstNonEmpty(v1Resp.ResponseID, v1Resp.Response.ResponseID); id != "" {
		p.responseID = id
	}
	if !p.observe(v1Resp) {
		if p.Err() != nil {
			return nil, p.Err()
		}
		return p.buildResponse(&v1Resp.Response, p.responseID, originalModel), nil
	}
	geminiResp := &v1Resp.Response
	if len(geminiResp.Candidates) > 0 {
		candidate := &geminiResp.Candidates[0]
		if candidate.Content != nil {
			for _, part := range candidate.Content.Parts {
				p.processPart(&part)
			}
		}
		if candidate.GroundingMetadata != nil {
			p.processGrounding(candidate.GroundingMetadata)
		}
	}
	if p.Err() != nil {
		return nil, p.Err()
	}
	if p.TerminalSeen() {
		p.flushThinking()
		p.flushText()
	}
	return p.buildResponse(geminiResp, p.responseID, originalModel), nil
}

// processPart 处理单个 part
//
// A signature stays on the kind of part that carried it upstream: a signed
// answer part becomes a signed text block and a signature-only part becomes an
// empty text block with the signature. Rewriting them into synthetic empty
// thinking blocks moved the signature off the part it signed, and NarraFork
// drops empty thinking blocks, so the signature was silently lost.
func (p *NonStreamingProcessor) processPart(part *GeminiPart) {
	signature := part.ThoughtSignature

	if part.FunctionCall != nil {
		p.flushThinking()
		p.flushText()
		p.hasToolCall = true

		toolID := part.FunctionCall.ID
		if toolID == "" {
			toolID = fmt.Sprintf("%s-%s", part.FunctionCall.Name, generateRandomID())
		}

		item := ClaudeContentItem{
			Type:      "tool_use",
			ID:        toolID,
			Name:      part.FunctionCall.Name,
			Input:     part.FunctionCall.Args,
			Signature: signature,
		}
		p.contentBlocks = append(p.contentBlocks, item)
		return
	}

	if part.InlineData != nil && part.InlineData.Data != "" {
		asText := *part
		asText.Text = geminiInlineImageMarkdown(part.InlineData.MimeType, part.InlineData.Data)
		asText.InlineData = nil
		p.processPart(&asText)
		return
	}

	if part.Text == "" && !part.Thought && signature == "" {
		return
	}
	if part.Thought {
		p.flushText()
		p.thinkingBuilder += part.Text
		if signature != "" {
			p.thinkingSignature = signature
		}
		return
	}

	p.flushThinking()
	if signature != "" {

		p.flushText()
		p.contentBlocks = append(p.contentBlocks, signedTextBlock(part.Text, signature))
		return
	}

	stripped, cleaned := StripLeakedThinkingTags(part.Text)
	if stripped != "" {
		p.flushText()
		p.thinkingBuilder += stripped
		p.flushThinking()
	}
	if cleaned != "" {
		p.textBuilder += cleaned
	}
}

func (p *NonStreamingProcessor) processGrounding(grounding *GeminiGroundingMetadata) {
	groundingText := buildGroundingText(grounding)
	if groundingText == "" {
		return
	}

	p.flushThinking()
	p.flushText()
	p.textBuilder += groundingText
	p.flushText()
}

// flushText 刷新 text builder
func (p *NonStreamingProcessor) flushText() {
	if p.textBuilder == "" {
		return
	}

	p.contentBlocks = append(p.contentBlocks, ClaudeContentItem{
		Type: "text",
		Text: p.textBuilder,
	})
	p.textBuilder = ""
}

// flushThinking 刷新 thinking builder
func (p *NonStreamingProcessor) flushThinking() {
	if p.thinkingBuilder == "" && p.thinkingSignature == "" {
		return
	}

	p.contentBlocks = append(p.contentBlocks, ClaudeContentItem{
		Type:      "thinking",
		Thinking:  p.thinkingBuilder,
		Signature: p.thinkingSignature,
	})
	p.thinkingBuilder = ""
	p.thinkingSignature = ""
}

// buildResponse 构建最终响应
func (p *NonStreamingProcessor) buildResponse(geminiResp *GeminiResponse, responseID, originalModel string) *ClaudeResponse {
	finishReason := p.finishReason
	stopReason := mapStopReasonWithBlock(finishReason, p.hasToolCall, p.PolicyBlocked())
	usage := *p.UsageSnapshot()

	respID := responseID
	if respID == "" {
		respID = geminiResp.ResponseID
	}
	if respID == "" {
		respID = "msg_" + generateRandomID()
	}

	return &ClaudeResponse{
		ID:         respID,
		Type:       "message",
		Role:       "assistant",
		Model:      originalModel,
		Content:    p.contentBlocks,
		StopReason: stopReason,
		Usage:      usage,
	}
}

func buildGroundingText(grounding *GeminiGroundingMetadata) string {
	text, _ := groundingTextAndCitations(grounding, 0)
	return text
}

// fallbackCounter 降级伪随机 ID 的全局计数器，混入 seed 避免高并发下 UnixNano 相同导致碰撞。
var fallbackCounter uint64

// generateRandomID 生成密码学安全的随机 ID
func generateRandomID() string {
	const chars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	id := make([]byte, 12)
	randBytes := make([]byte, 12)
	if _, err := rand.Read(randBytes); err != nil {

		cnt := atomic.AddUint64(&fallbackCounter, 1)
		seed := uint64(time.Now().UnixNano()) ^ cnt
		seed ^= uint64(len(err.Error())) << 32
		for i := range id {
			seed ^= seed << 13
			seed ^= seed >> 7
			seed ^= seed << 17
			id[i] = chars[int(seed)%len(chars)]
		}
		return string(id)
	}
	for i, b := range randBytes {
		id[i] = chars[int(b)%len(chars)]
	}
	return string(id)
}
