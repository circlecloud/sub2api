package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/gin-gonic/gin"
)

// kiroStreamWriter is a thin IO shim around kiro.AnthropicStreamConverter. The
// converter is the canonical Kiro -> Anthropic event translator (in pkg/kiro);
// this writer only handles the SSE serialization and HTTP flushing.
type kiroStreamWriter struct {
	c     *gin.Context
	conv  *kiro.AnthropicStreamConverter
	start time.Time
}

func newKiroStreamWriter(c *gin.Context, model string, start time.Time) *kiroStreamWriter {
	return newKiroStreamWriterWithContextWindow(c, model, start, defaultKiroContextWindow)
}

func newKiroStreamWriterWithContextWindow(c *gin.Context, model string, start time.Time, contextWindow int) *kiroStreamWriter {
	return &kiroStreamWriter{
		c:     c,
		conv:  kiro.NewAnthropicStreamConverterAtWithContextWindow(model, start, contextWindow),
		start: start,
	}
}

func (w *kiroStreamWriter) begin() error {
	if w == nil || w.c == nil {
		return nil
	}
	w.c.Writer.Header().Set("Content-Type", "text/event-stream")
	w.c.Writer.Header().Set("Cache-Control", "no-cache")
	w.c.Writer.Header().Set("Connection", "keep-alive")
	w.c.Writer.Header().Set("X-Accel-Buffering", "no")
	w.c.Status(http.StatusOK)
	return writeKiroFrame(w.c, w.conv.Begin())
}

func (w *kiroStreamWriter) handleEvent(event kiro.KiroEvent) error {
	if w == nil {
		return nil
	}
	frames, err := w.conv.HandleEvent(event)
	if err != nil {
		return err
	}
	if w.c == nil {
		return nil
	}
	for _, frame := range frames {
		if err := writeKiroFrame(w.c, frame); err != nil {
			return err
		}
	}
	return nil
}

// writeToolUse exists for legacy callers that emit a tool-use event directly.
// New code should funnel events through handleEvent instead.
func (w *kiroStreamWriter) writeToolUse(tool *kiro.KiroToolUse) error {
	if w == nil {
		return nil
	}
	return w.handleEvent(kiro.KiroEvent{Type: kiro.EventTypeToolUse, ToolUse: tool})
}

func (w *kiroStreamWriter) writeError(errType string, message string) error {
	if w == nil || w.c == nil {
		return fmt.Errorf("%s", message)
	}
	for _, frame := range w.conv.ErrorFrame(errType, message) {
		if err := writeKiroFrame(w.c, frame); err != nil {
			return err
		}
	}
	if message == "" {
		message = "upstream error"
	}
	return fmt.Errorf("%s", message)
}

func (w *kiroStreamWriter) finish() error {
	if w == nil || w.c == nil {
		return nil
	}
	for _, frame := range w.conv.Finish() {
		if err := writeKiroFrame(w.c, frame); err != nil {
			return err
		}
	}
	return nil
}

// usage bridges the converter's accumulated counters back into the legacy
// ClaudeUsage shape used by ForwardResult.
func (w *kiroStreamWriter) usage() ClaudeUsage {
	if w == nil {
		return ClaudeUsage{}
	}
	return kiroStreamConverterUsage(w.conv)
}

// kiroStreamConverterUsage reports the converter's usage with the input split
// into the uncached share and the cache-read share.
func kiroStreamConverterUsage(conv *kiro.AnthropicStreamConverter) ClaudeUsage {
	if conv == nil {
		return ClaudeUsage{}
	}
	return ClaudeUsage{
		InputTokens:          conv.InputTokens(),
		CacheReadInputTokens: conv.CacheReadInputTokens(),
		OutputTokens:         conv.OutputTokens(),
		ThinkingTokens:       conv.ThinkingTokens(),
	}
}

// writeKiroFrame serializes one AnthropicStreamFrame to the gin response
// writer in the Anthropic SSE wire format and flushes immediately.
func writeKiroFrame(c *gin.Context, frame kiro.AnthropicStreamFrame) error {
	if c == nil {
		return nil
	}
	payload, err := json.Marshal(frame.Data)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(c.Writer, "event: %s\n", frame.Event); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(c.Writer, "data: %s\n\n", payload); err != nil {
		return err
	}
	if flusher, ok := c.Writer.(http.Flusher); ok {
		flusher.Flush()
	}
	return nil
}

// writeKiroSSE is kept for tests/callers that emit one-off SSE frames outside
// the converter (e.g. ad-hoc errors). New code should prefer writeKiroFrame.
func writeKiroSSE(c *gin.Context, event string, data any) error {
	if c == nil {
		return nil
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(c.Writer, "event: %s\n", event); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(c.Writer, "data: %s\n\n", payload); err != nil {
		return err
	}
	if flusher, ok := c.Writer.(http.Flusher); ok {
		flusher.Flush()
	}
	return nil
}
