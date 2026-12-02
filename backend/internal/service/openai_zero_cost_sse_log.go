package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

const (
	openAIZeroCostSSELogEnabled  = true
	openAIZeroCostSSELogMaxBytes = 1 << 20
)

var openAIZeroCostSSERedactKeys = []string{
	"input",
	"instructions",
	"prompt",
	"content",
	"text",
	"result",
	"b64_json",
	"partial_image_b64",
	"image_url",
	"url",
	"urls",
	"images",
	"image",
	"data",
}

type OpenAIZeroCostSSESnapshot struct {
	Stream        string
	LineCount     int
	RawBytes      int
	CapturedBytes int
	Truncated     bool
	SHA256        string
	TerminalEvent string
	SawDone       bool
	SawFailed     bool
}

type openAIZeroCostSSECapture struct {
	maxBytes int
	hash     hash.Hash
	buf      strings.Builder

	lineCount     int
	rawBytes      int
	capturedBytes int
	truncated     bool
	terminalEvent string
	sawDone       bool
	sawFailed     bool
}

func newOpenAIZeroCostSSECapture(model string, maxBytes int) *openAIZeroCostSSECapture {
	if !openAIZeroCostSSELogEnabled || maxBytes <= 0 || !isOpenAIImageGenerationModel(model) {
		return nil
	}
	return &openAIZeroCostSSECapture{
		maxBytes: maxBytes,
		hash:     sha256.New(),
	}
}

func newOpenAIZeroCostSSECaptureForModel(model string) *openAIZeroCostSSECapture {
	return newOpenAIZeroCostSSECapture(model, openAIZeroCostSSELogMaxBytes)
}

func (c *openAIZeroCostSSECapture) AddLine(line string) {
	if c == nil {
		return
	}
	frame := line + "\n"
	c.lineCount++
	c.rawBytes += len(frame)
	_, _ = c.hash.Write([]byte(frame))
	c.observeLine(line)
	c.appendLimited(redactOpenAIZeroCostSSELine(line) + "\n")
}

func (c *openAIZeroCostSSECapture) Snapshot() *OpenAIZeroCostSSESnapshot {
	if c == nil || c.lineCount == 0 {
		return nil
	}
	return &OpenAIZeroCostSSESnapshot{
		Stream:        c.buf.String(),
		LineCount:     c.lineCount,
		RawBytes:      c.rawBytes,
		CapturedBytes: c.capturedBytes,
		Truncated:     c.truncated,
		SHA256:        hex.EncodeToString(c.hash.Sum(nil)),
		TerminalEvent: c.terminalEvent,
		SawDone:       c.sawDone,
		SawFailed:     c.sawFailed,
	}
}

func (c *openAIZeroCostSSECapture) observeLine(line string) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return
	}
	if strings.HasPrefix(trimmed, "event:") {
		eventType := strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
		c.observeEventType(eventType)
		return
	}
	data, ok := extractOpenAISSEDataLine(line)
	if !ok {
		return
	}
	trimmedData := strings.TrimSpace(data)
	if trimmedData == "[DONE]" {
		c.sawDone = true
		c.terminalEvent = "[DONE]"
		return
	}
	if trimmedData == "" || !json.Valid([]byte(trimmedData)) {
		return
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(trimmedData), &payload); err == nil {
		if eventType, ok := payload["type"].(string); ok {
			c.observeEventType(eventType)
		}
	}
}

func (c *openAIZeroCostSSECapture) observeEventType(eventType string) {
	eventType = strings.TrimSpace(eventType)
	if eventType == "" {
		return
	}
	if openAIZeroCostSSEEventIsTerminal(eventType) {
		c.terminalEvent = eventType
	}
	if eventType == "response.failed" || strings.Contains(strings.ToLower(eventType), "error") {
		c.sawFailed = true
	}
}

func (c *openAIZeroCostSSECapture) appendLimited(s string) {
	if c == nil || s == "" || c.maxBytes <= 0 {
		return
	}
	remaining := c.maxBytes - c.capturedBytes
	if remaining <= 0 {
		c.truncated = true
		return
	}
	if len(s) > remaining {
		c.buf.WriteString(s[:remaining])
		c.capturedBytes += remaining
		c.truncated = true
		return
	}
	c.buf.WriteString(s)
	c.capturedBytes += len(s)
}

func redactOpenAIZeroCostSSELine(line string) string {
	data, ok := extractOpenAISSEDataLine(line)
	if !ok {
		return logredact.RedactText(line, openAIZeroCostSSERedactKeys...)
	}
	trimmedData := strings.TrimSpace(data)
	if trimmedData == "" || trimmedData == "[DONE]" {
		return "data: " + trimmedData
	}
	if json.Valid([]byte(trimmedData)) {
		return "data: " + logredact.RedactJSON([]byte(trimmedData), openAIZeroCostSSERedactKeys...)
	}
	return "data: " + logredact.RedactText(trimmedData, openAIZeroCostSSERedactKeys...)
}

func openAIZeroCostSSEEventIsTerminal(eventType string) bool {
	switch strings.TrimSpace(eventType) {
	case "[DONE]", "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		return true
	default:
		return false
	}
}

func buildOpenAIZeroCostSSELogFields(result *OpenAIForwardResult, usageLog *UsageLog, account *Account, apiKey *APIKey) (map[string]any, bool) {
	if !shouldLogOpenAIZeroCostSSE(result, usageLog) {
		return nil, false
	}
	fields := map[string]any{
		"request_id":          usageLog.RequestID,
		"platform":            PlatformOpenAI,
		"model":               usageLog.Model,
		"stream":              result.Stream,
		"billing_mode":        usageLogBillingModeString(usageLog),
		"total_cost":          usageLog.TotalCost,
		"actual_cost":         usageLog.ActualCost,
		"input_tokens":        usageLog.InputTokens,
		"output_tokens":       usageLog.OutputTokens,
		"cache_read_tokens":   usageLog.CacheReadTokens,
		"image_output_tokens": usageLog.ImageOutputTokens,
		"image_count":         usageLog.ImageCount,
		"sse_line_count":      result.ZeroCostSSESnapshot.LineCount,
		"sse_raw_bytes":       result.ZeroCostSSESnapshot.RawBytes,
		"sse_captured_bytes":  result.ZeroCostSSESnapshot.CapturedBytes,
		"sse_truncated":       result.ZeroCostSSESnapshot.Truncated,
		"sse_sha256":          result.ZeroCostSSESnapshot.SHA256,
		"sse_terminal_event":  result.ZeroCostSSESnapshot.TerminalEvent,
		"sse_saw_done":        result.ZeroCostSSESnapshot.SawDone,
		"sse_saw_failed":      result.ZeroCostSSESnapshot.SawFailed,
		"sse_stream_redacted": result.ZeroCostSSESnapshot.Stream,
	}
	if clientRequestID := clientRequestIDFromUsageRequestID(usageLog.RequestID); clientRequestID != "" {
		fields["client_request_id"] = clientRequestID
	}
	if result.Duration > 0 {
		fields["duration_ms"] = result.Duration.Milliseconds()
	}
	if result.FirstByteMs != nil {
		fields["first_byte_ms"] = *result.FirstByteMs
	}
	if result.FirstTokenMs != nil {
		fields["first_token_ms"] = *result.FirstTokenMs
	}
	if result.StreamFirstEventMs != nil {
		fields["stream_first_event_ms"] = *result.StreamFirstEventMs
	}
	if account != nil {
		fields["account_id"] = account.ID
		if strings.TrimSpace(account.Platform) != "" {
			fields["platform"] = account.Platform
		}
	}
	if apiKey != nil {
		fields["api_key_id"] = apiKey.ID
		if apiKey.UserID > 0 {
			fields["user_id"] = apiKey.UserID
		}
		if apiKey.GroupID != nil {
			fields["group_id"] = *apiKey.GroupID
		} else if apiKey.Group != nil && apiKey.Group.ID > 0 {
			fields["group_id"] = apiKey.Group.ID
		}
	}
	return fields, true
}

func shouldLogOpenAIZeroCostSSE(result *OpenAIForwardResult, usageLog *UsageLog) bool {
	if !openAIZeroCostSSELogEnabled || result == nil || usageLog == nil || result.ZeroCostSSESnapshot == nil {
		return false
	}
	if !result.Stream || result.ImageCount != 0 || usageLog.ImageCount != 0 {
		return false
	}
	if usageLog.TotalCost != 0 || usageLog.ActualCost != 0 {
		return false
	}
	model := strings.TrimSpace(result.Model)
	if model == "" {
		model = strings.TrimSpace(usageLog.Model)
	}
	if !isOpenAIImageGenerationModel(model) {
		return false
	}
	if !result.ZeroCostSSESnapshot.SawDone && !isOpenAIZeroCostSSECompleteTerminalEvent(result.ZeroCostSSESnapshot.TerminalEvent) {
		return false
	}
	return strings.TrimSpace(result.ZeroCostSSESnapshot.Stream) != ""
}

func isOpenAIZeroCostSSECompleteTerminalEvent(eventType string) bool {
	switch strings.ToLower(strings.TrimSpace(eventType)) {
	case "[done]", "response.completed", "response.done":
		return true
	default:
		return false
	}
}

func WriteOpenAIStreamNoBillingSSELog(ctx context.Context, result *OpenAIForwardResult, account *Account, apiKey *APIKey, reason string) {
	if !openAIZeroCostSSELogEnabled || result == nil || result.ZeroCostSSESnapshot == nil || strings.TrimSpace(result.ZeroCostSSESnapshot.Stream) == "" {
		return
	}
	fields := map[string]any{
		"request_id":          result.RequestID,
		"upstream_request_id": result.RequestID,
		"platform":            PlatformOpenAI,
		"model":               result.Model,
		"stream":              result.Stream,
		"billing_action":      "skipped",
		"no_billing_reason":   strings.TrimSpace(reason),
		"stream_completed":    result.StreamCompleted,
		"stream_incomplete":   result.StreamIncomplete,
		"client_disconnected": result.ClientDisconnected,
		"stream_end_reason":   string(result.StreamEndReason),
		"image_count":         result.ImageCount,
		"input_tokens":        result.Usage.InputTokens,
		"output_tokens":       result.Usage.OutputTokens,
		"text_input_tokens":   result.Usage.TextInputTokens,
		"text_output_tokens":  result.Usage.TextOutputTokens,
		"image_input_tokens":  result.Usage.ImageInputTokens,
		"image_output_tokens": result.Usage.ImageOutputTokens,
		"thinking_tokens":     result.Usage.ThinkingTokens,
		"sse_line_count":      result.ZeroCostSSESnapshot.LineCount,
		"sse_raw_bytes":       result.ZeroCostSSESnapshot.RawBytes,
		"sse_captured_bytes":  result.ZeroCostSSESnapshot.CapturedBytes,
		"sse_truncated":       result.ZeroCostSSESnapshot.Truncated,
		"sse_sha256":          result.ZeroCostSSESnapshot.SHA256,
		"sse_terminal_event":  result.ZeroCostSSESnapshot.TerminalEvent,
		"sse_saw_done":        result.ZeroCostSSESnapshot.SawDone,
		"sse_saw_failed":      result.ZeroCostSSESnapshot.SawFailed,
		"sse_stream_redacted": result.ZeroCostSSESnapshot.Stream,
	}
	if ctx != nil {
		if clientRequestID, ok := ctx.Value(ctxkey.ClientRequestID).(string); ok && strings.TrimSpace(clientRequestID) != "" {
			fields["client_request_id"] = strings.TrimSpace(clientRequestID)
		}
	}
	if result.UpstreamModel != "" {
		fields["upstream_model"] = result.UpstreamModel
	}
	if result.UpstreamEndpoint != "" {
		fields["upstream_endpoint"] = result.UpstreamEndpoint
	}
	if result.Duration > 0 {
		fields["duration_ms"] = result.Duration.Milliseconds()
	}
	if result.FirstByteMs != nil {
		fields["first_byte_ms"] = *result.FirstByteMs
	}
	if result.FirstTokenMs != nil {
		fields["first_token_ms"] = *result.FirstTokenMs
	}
	if result.StreamFirstEventMs != nil {
		fields["stream_first_event_ms"] = *result.StreamFirstEventMs
	}
	if account != nil {
		fields["account_id"] = account.ID
		if strings.TrimSpace(account.Platform) != "" {
			fields["platform"] = account.Platform
		}
	}
	if apiKey != nil {
		fields["api_key_id"] = apiKey.ID
		if apiKey.UserID > 0 {
			fields["user_id"] = apiKey.UserID
		}
		if apiKey.GroupID != nil {
			fields["group_id"] = *apiKey.GroupID
		} else if apiKey.Group != nil && apiKey.Group.ID > 0 {
			fields["group_id"] = apiKey.Group.ID
		}
	}
	logger.WriteSinkEvent("warn", "openai.stream_no_billing_sse", "openai image stream skipped billing with captured SSE", fields)
}

func writeOpenAIZeroCostSSELog(result *OpenAIForwardResult, usageLog *UsageLog, account *Account, apiKey *APIKey) {
	fields, ok := buildOpenAIZeroCostSSELogFields(result, usageLog, account, apiKey)
	if !ok {
		return
	}
	logger.WriteSinkEvent("warn", "openai.zero_cost_sse", "openai zero-cost image stream captured", fields)
}

func usageLogBillingModeString(usageLog *UsageLog) string {
	if usageLog == nil || usageLog.BillingMode == nil {
		return ""
	}
	return strings.TrimSpace(*usageLog.BillingMode)
}

func clientRequestIDFromUsageRequestID(requestID string) string {
	requestID = strings.TrimSpace(requestID)
	if strings.HasPrefix(requestID, "client:") {
		return strings.TrimSpace(strings.TrimPrefix(requestID, "client:"))
	}
	return ""
}
