package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type openAIResponsesImageProgressWriterContextKey struct{}

type OpenAIResponsesImageProgressWriter struct {
	mu                     sync.Mutex
	ctx                    *gin.Context
	responseID             string
	createdAt              int64
	startedAt              time.Time
	model                  string
	createdSent            bool
	semanticOutput         bool
	reasoningItemID        string
	reasoningOpen          bool
	reasoningClosed        bool
	reasoningSummary       []string
	reasoningPartText      string
	reasoningText          string
	reasoningTokensApplied int
	reasoningTokenCounter  func(model, text string) (int, error)
	reasoningPartOpen      bool
	reasoningPartIndex     int
	successSent            bool
	imageItemID            string
	imageItemOpen          bool
	routeMetadata          map[string]any
	imagesProgress         *imageProgressReporter
}

func NewOpenAIResponsesImageProgressWriter(c *gin.Context, model string) *OpenAIResponsesImageProgressWriter {
	now := time.Now()
	return &OpenAIResponsesImageProgressWriter{
		ctx:                   c,
		responseID:            "resp_" + strings.ReplaceAll(uuid.NewString(), "-", ""),
		createdAt:             now.Unix(),
		startedAt:             now,
		model:                 strings.TrimSpace(model),
		reasoningTokenCounter: countOpenAIResponsesImageReasoningTokens,
	}
}

// SetRouteMetadata sets routing metadata that will be included in the response.created event.
func (w *OpenAIResponsesImageProgressWriter) SetRouteMetadata(metadata map[string]any) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.routeMetadata = metadata
}

// AppendRouteMetadata merges additional metadata into the existing route metadata.
func (w *OpenAIResponsesImageProgressWriter) AppendRouteMetadata(metadata map[string]any) {
	if w == nil || len(metadata) == 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.routeMetadata == nil {
		w.routeMetadata = make(map[string]any)
	}
	for k, v := range metadata {
		w.routeMetadata[k] = v
	}
}

func WithOpenAIResponsesImageProgressWriter(ctx context.Context, writer *OpenAIResponsesImageProgressWriter) context.Context {
	if writer == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIResponsesImageProgressWriterContextKey{}, writer)
}

func OpenAIResponsesImageProgressWriterFromContext(ctx context.Context) *OpenAIResponsesImageProgressWriter {
	if ctx == nil {
		return nil
	}
	writer, _ := ctx.Value(openAIResponsesImageProgressWriterContextKey{}).(*OpenAIResponsesImageProgressWriter)
	return writer
}

func (w *OpenAIResponsesImageProgressWriter) HasSemanticOutput() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.semanticOutput
}

func (w *OpenAIResponsesImageProgressWriter) ResponseID() string {
	if w == nil {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.responseID
}

func (w *OpenAIResponsesImageProgressWriter) CreatedAt() int64 {
	if w == nil {
		return 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.createdAt
}

func (w *OpenAIResponsesImageProgressWriter) StartedImageItemID() string {
	if w == nil {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.imageItemID
}

func (w *OpenAIResponsesImageProgressWriter) EnsureCreated() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ensureCreatedLocked()
}

func (w *OpenAIResponsesImageProgressWriter) StartKeepalive(interval time.Duration) func() {
	if w == nil || interval <= 0 {
		return func() {}
	}
	ctx := context.Background()
	if w.ctx != nil && w.ctx.Request != nil && w.ctx.Request.Context() != nil {
		ctx = w.ctx.Request.Context()
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-ticker.C:
				w.mu.Lock()
				// A tick may have been selected before cancellation while another
				// progress write held the mutex. Do not write that queued heartbeat.
				select {
				case <-ctx.Done():
					w.mu.Unlock()
					return
				case <-stop:
					w.mu.Unlock()
					return
				default:
				}
				_ = w.writeKeepaliveLocked()
				w.mu.Unlock()
			}
		}
	}()
	return func() {
		once.Do(func() { close(stop) })
		// Join outside w.mu: the heartbeat may be finishing a write under it.
		// Every caller, including repeated/concurrent stops, waits for quiescence.
		<-done
	}
}

func (w *OpenAIResponsesImageProgressWriter) EmitReasoning(message string) error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.emitTextLocked(message, true)
}

func (w *OpenAIResponsesImageProgressWriter) EmitReasoningDelta(message string, closePart bool) error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.emitTextLocked(message, closePart)
}

// imagesProgressReporter shares stage timing and deduplication across the
// Images request, materialization and account failover.
func (w *OpenAIResponsesImageProgressWriter) imagesProgressReporter() *imageProgressReporter {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.imagesProgress == nil {
		w.imagesProgress = &imageProgressReporter{writer: w, progressOnly: true}
	}
	return w.imagesProgress
}

// EmitImageProgressDelta uses the existing reasoning output and token accounting.
// Status messages alone do not commit an upstream attempt or prevent failover.
func (w *OpenAIResponsesImageProgressWriter) EmitImageProgressDelta(message string, closePart bool) error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.emitTextWithKindLocked(message, closePart, true)
}

func (w *OpenAIResponsesImageProgressWriter) EnsureImageGenerationStarted() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.reasoningClosed {
		return nil
	}
	if err := w.ensureCreatedLocked(); err != nil {
		return err
	}
	return w.ensureImageGenerationItemLocked()
}

func (w *OpenAIResponsesImageProgressWriter) EmitSuccess() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.successSent {
		return nil
	}
	elapsed := time.Since(w.startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	if err := w.emitTextWithKindLocked(fmt.Sprintf("图片生成成功 耗时 %dms", elapsed.Milliseconds()), true, w.imagesProgress != nil); err != nil {
		return err
	}
	w.successSent = true
	return nil
}

func (w *OpenAIResponsesImageProgressWriter) ReasoningTokenCount() (int, error) {
	if w == nil {
		return 0, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reasoningTokenCountLocked()
}

func (w *OpenAIResponsesImageProgressWriter) ApplyReasoningUsage(usage *OpenAIUsage) error {
	if w == nil || usage == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	reasoningTokens, err := w.reasoningTokenCountLocked()
	if err != nil {
		w.recordReasoningUsageErrorLocked(err)
		return nil
	}
	delta := reasoningTokens - w.reasoningTokensApplied
	if delta <= 0 {
		return nil
	}
	usage.OutputTokens += delta
	usage.ThinkingTokens += delta
	w.reasoningTokensApplied = reasoningTokens
	return nil
}

func (w *OpenAIResponsesImageProgressWriter) reasoningTokenCountLocked() (int, error) {
	counter := w.reasoningTokenCounter
	if counter == nil {
		counter = countOpenAIResponsesImageReasoningTokens
	}
	return counter(w.model, w.reasoningText)
}

func (w *OpenAIResponsesImageProgressWriter) recordReasoningUsageErrorLocked(err error) {
	if err == nil {
		return
	}
	if w.ctx != nil {
		_ = w.ctx.Error(err)
	}
}

func countOpenAIResponsesImageReasoningTokens(model, text string) (int, error) {
	codec, err := openAIInputTokensCodecForModel(model)
	if err != nil {
		return 0, fmt.Errorf("load responses image reasoning tokenizer: %w", err)
	}
	reasoningTokens, err := codec.Count(text)
	if err != nil {
		return 0, fmt.Errorf("count responses image reasoning tokens: %w", err)
	}
	return reasoningTokens, nil
}

func (w *OpenAIResponsesImageProgressWriter) emitTextLocked(message string, closePart bool) error {
	return w.emitTextWithKindLocked(message, closePart, false)
}

func (w *OpenAIResponsesImageProgressWriter) emitTextWithKindLocked(message string, closePart, gatewayProgress bool) error {
	if gatewayProgress {
		semanticOutput := w.semanticOutput
		defer func() { w.semanticOutput = semanticOutput }()
	}
	if w.reasoningClosed {
		return nil
	}
	if err := w.ensureCreatedLocked(); err != nil {
		return err
	}
	delta := sanitizeOpenAIResponsesImageText(message)
	if strings.TrimSpace(delta) == "" {
		return nil
	}
	if gatewayProgress && closePart {
		delta += "\n"
	}
	if err := w.ensureReasoningItemLocked(); err != nil {
		return err
	}
	if !w.reasoningPartOpen {
		if err := w.openReasoningPartLocked(); err != nil {
			return err
		}
	}
	if err := writeOpenAIResponsesImageSSEEvent(w.ctx, "response.reasoning_summary_text.delta", map[string]any{
		"type":          "response.reasoning_summary_text.delta",
		"item_id":       w.reasoningItemID,
		"output_index":  0,
		"summary_index": w.reasoningPartIndex,
		"delta":         delta,
	}); err != nil {
		return err
	}
	w.reasoningPartText += delta
	w.reasoningText += delta
	w.semanticOutput = true
	if closePart {
		if err := w.closeReasoningPartLocked(); err != nil {
			return err
		}
	}
	return nil
}

func (w *OpenAIResponsesImageProgressWriter) RewriteResponseBody(responseBody []byte) ([]byte, error) {
	if w == nil || len(responseBody) == 0 {
		return responseBody, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	body, err := sjson.SetBytes(responseBody, "id", w.responseID)
	if err != nil {
		return nil, fmt.Errorf("rewrite responses image id: %w", err)
	}
	body, err = sjson.SetBytes(body, "created_at", w.createdAt)
	if err != nil {
		return nil, fmt.Errorf("rewrite responses image created_at: %w", err)
	}
	if w.imageItemID != "" && len(gjson.GetBytes(body, "output").Array()) > 0 {
		body, err = sjson.SetBytes(body, "output.0.id", w.imageItemID)
		if err != nil {
			return nil, fmt.Errorf("rewrite responses image item id: %w", err)
		}
	}
	if w.reasoningItemID == "" {
		return body, nil
	}
	body, err = prependOpenAIResponsesImageReasoningOutput(body, w.reasoningDoneItemLocked())
	if err != nil {
		return nil, err
	}
	return body, nil
}

func (w *OpenAIResponsesImageProgressWriter) CloseReasoning() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.reasoningClosed {
		return nil
	}
	if !w.reasoningOpen || w.reasoningItemID == "" {
		w.reasoningClosed = true
		return nil
	}
	if w.reasoningPartOpen {
		if err := w.closeReasoningPartLocked(); err != nil {
			return err
		}
	}
	if err := writeOpenAIResponsesImageSSEEvent(w.ctx, "response.output_item.done", map[string]any{
		"type":         "response.output_item.done",
		"output_index": 0,
		"item":         w.reasoningDoneItemLocked(),
	}); err != nil {
		return err
	}
	w.reasoningOpen = false
	w.reasoningClosed = true
	return nil
}

func (w *OpenAIResponsesImageProgressWriter) ensureReasoningItemLocked() error {
	if w.reasoningItemID != "" {
		return nil
	}
	w.reasoningItemID = "rs_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	w.reasoningOpen = true
	return writeOpenAIResponsesImageSSEEvent(w.ctx, "response.output_item.added", map[string]any{
		"type":         "response.output_item.added",
		"output_index": 0,
		"item": map[string]any{
			"id":      w.reasoningItemID,
			"type":    "reasoning",
			"summary": []any{},
		},
	})
}

func (w *OpenAIResponsesImageProgressWriter) ensureImageGenerationItemLocked() error {
	if w.imageItemOpen {
		return nil
	}
	if w.imageItemID == "" {
		w.imageItemID = "ig_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	if err := writeOpenAIResponsesImageSSEEvent(w.ctx, "response.output_item.added", map[string]any{
		"type":         "response.output_item.added",
		"output_index": 1,
		"item": map[string]any{
			"id":     w.imageItemID,
			"type":   "image_generation_call",
			"status": "in_progress",
			"result": "",
		},
	}); err != nil {
		return err
	}
	w.imageItemOpen = true
	return nil
}

func (w *OpenAIResponsesImageProgressWriter) openReasoningPartLocked() error {
	w.reasoningPartIndex = len(w.reasoningSummary)
	w.reasoningPartText = ""
	if err := writeOpenAIResponsesImageSSEEvent(w.ctx, "response.reasoning_summary_part.added", map[string]any{
		"type":          "response.reasoning_summary_part.added",
		"item_id":       w.reasoningItemID,
		"output_index":  0,
		"summary_index": w.reasoningPartIndex,
		"part": map[string]any{
			"type": "summary_text",
			"text": "",
		},
	}); err != nil {
		return err
	}
	w.reasoningPartOpen = true
	return nil
}

func (w *OpenAIResponsesImageProgressWriter) closeReasoningPartLocked() error {
	if !w.reasoningPartOpen {
		return nil
	}
	text := w.reasoningPartText
	if err := writeOpenAIResponsesImageSSEEvent(w.ctx, "response.reasoning_summary_text.done", map[string]any{
		"type":          "response.reasoning_summary_text.done",
		"item_id":       w.reasoningItemID,
		"output_index":  0,
		"summary_index": w.reasoningPartIndex,
		"text":          text,
	}); err != nil {
		return err
	}
	if err := writeOpenAIResponsesImageSSEEvent(w.ctx, "response.reasoning_summary_part.done", map[string]any{
		"type":          "response.reasoning_summary_part.done",
		"item_id":       w.reasoningItemID,
		"output_index":  0,
		"summary_index": w.reasoningPartIndex,
		"part": map[string]any{
			"type": "summary_text",
			"text": text,
		},
	}); err != nil {
		return err
	}
	w.reasoningSummary = append(w.reasoningSummary, text)
	w.reasoningPartText = ""
	w.reasoningPartOpen = false
	return nil
}

func (w *OpenAIResponsesImageProgressWriter) reasoningDoneItemLocked() map[string]any {
	item := map[string]any{
		"id":   w.reasoningItemID,
		"type": "reasoning",
	}
	lines := append([]string(nil), w.reasoningSummary...)
	if w.reasoningPartOpen {
		lines = append(lines, w.reasoningPartText)
	}
	summary := make([]map[string]string, 0, len(lines))
	for _, line := range lines {
		if line != "" {
			summary = append(summary, map[string]string{"type": "summary_text", "text": line})
		}
	}
	item["summary"] = summary
	return item
}

func sanitizeOpenAIResponsesImageText(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r", ""), "\n", "")
}

func prependOpenAIResponsesImageReasoningOutput(responseBody []byte, reasoningItem map[string]any) ([]byte, error) {
	var payload map[string]any
	if err := json.Unmarshal(responseBody, &payload); err != nil {
		return nil, fmt.Errorf("rewrite responses image reasoning output: %w", err)
	}
	outputs, _ := payload["output"].([]any)
	payload["output"] = append([]any{reasoningItem}, outputs...)
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("rewrite responses image reasoning output: %w", err)
	}
	return body, nil
}

func (w *OpenAIResponsesImageProgressWriter) writeKeepaliveLocked() error {
	if w == nil || w.ctx == nil || w.ctx.Writer == nil {
		return nil
	}
	if _, err := w.ctx.Writer.Write([]byte(":" + "\n\n")); err != nil {
		return err
	}
	w.ctx.Writer.Flush()
	return nil
}

func (w *OpenAIResponsesImageProgressWriter) ensureCreatedLocked() error {
	if w.createdSent {
		return nil
	}
	if w.ctx == nil {
		return fmt.Errorf("responses image progress writer requires request context")
	}
	if err := writeOpenAIResponsesImageSSEEvent(w.ctx, "response.created", map[string]any{
		"type":     "response.created",
		"response": w.responseEnvelopeLocked(),
	}); err != nil {
		return err
	}
	w.createdSent = true
	w.semanticOutput = true
	return nil
}

func (w *OpenAIResponsesImageProgressWriter) responseEnvelopeLocked() map[string]any {
	envelope := map[string]any{
		"id":         w.responseID,
		"object":     "response",
		"created_at": w.createdAt,
		"model":      w.model,
		"status":     "in_progress",
		"output":     []any{},
	}
	if len(w.routeMetadata) > 0 {
		envelope["metadata"] = w.routeMetadata
	}
	return envelope
}
