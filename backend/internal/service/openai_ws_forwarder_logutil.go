package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

func normalizeOpenAIWSLogValue(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "-"
	}
	return openAIWSLogValueReplacer.Replace(trimmed)
}

func truncateOpenAIWSLogValue(value string, maxLen int) string {
	normalized := normalizeOpenAIWSLogValue(value)
	if normalized == "-" || maxLen <= 0 {
		return normalized
	}
	if len(normalized) <= maxLen {
		return normalized
	}
	return normalized[:maxLen] + "..."
}

func openAIWSHeaderValueForLog(headers http.Header, key string) string {
	if headers == nil {
		return "-"
	}
	return truncateOpenAIWSLogValue(headers.Get(key), openAIWSHeaderValueMaxLen)
}

func hasOpenAIWSHeader(headers http.Header, key string) bool {
	if headers == nil {
		return false
	}
	return strings.TrimSpace(headers.Get(key)) != ""
}

type openAIWSSessionHeaderResolution struct {
	SessionID          string
	ConversationID     string
	SessionSource      string
	ConversationSource string
}

func resolveOpenAIWSSessionHeaders(c *gin.Context, promptCacheKey string) openAIWSSessionHeaderResolution {
	resolution := openAIWSSessionHeaderResolution{
		SessionSource:      "none",
		ConversationSource: "none",
	}
	if c != nil && c.Request != nil {
		if sessionID := strings.TrimSpace(c.Request.Header.Get("session-id")); sessionID != "" {
			resolution.SessionID = sessionID
			resolution.SessionSource = "header_session-id"
		} else if sessionID := strings.TrimSpace(c.Request.Header.Get("session_id")); sessionID != "" {
			resolution.SessionID = sessionID
			resolution.SessionSource = "header_session_id"
		}
		if conversationID := strings.TrimSpace(c.Request.Header.Get("conversation_id")); conversationID != "" {
			resolution.ConversationID = conversationID
			resolution.ConversationSource = "header_conversation_id"
			if resolution.SessionID == "" {
				resolution.SessionID = conversationID
				resolution.SessionSource = "header_conversation_id"
			}
		}
	}

	cacheKey := strings.TrimSpace(promptCacheKey)
	if cacheKey != "" {
		if resolution.SessionID == "" {
			resolution.SessionID = cacheKey
			resolution.SessionSource = "prompt_cache_key"
		}
	}
	return resolution
}

func shouldLogOpenAIWSEvent(idx int, eventType string) bool {
	if idx <= openAIWSEventLogHeadLimit {
		return true
	}
	if openAIWSEventLogEveryN > 0 && idx%openAIWSEventLogEveryN == 0 {
		return true
	}
	if eventType == "error" || isOpenAIWSTerminalEvent(eventType) {
		return true
	}
	return false
}

func shouldLogOpenAIWSBufferedEvent(idx int) bool {
	if idx <= openAIWSBufferLogHeadLimit {
		return true
	}
	if openAIWSBufferLogEveryN > 0 && idx%openAIWSBufferLogEveryN == 0 {
		return true
	}
	return false
}

func openAIWSEventMayContainModel(eventType string) bool {
	switch eventType {
	case "response.created",
		"response.in_progress",
		"response.completed",
		"response.done",
		"response.failed",
		"response.incomplete",
		"response.cancelled",
		"response.canceled":
		return true
	default:
		trimmed := strings.TrimSpace(eventType)
		if trimmed == eventType {
			return false
		}
		switch trimmed {
		case "response.created",
			"response.in_progress",
			"response.completed",
			"response.done",
			"response.failed",
			"response.incomplete",
			"response.cancelled",
			"response.canceled":
			return true
		default:
			return false
		}
	}
}

func openAIWSEventMayContainToolCalls(eventType string) bool {
	eventType = strings.TrimSpace(eventType)
	if eventType == "" {
		return false
	}
	if strings.Contains(eventType, "function_call") || strings.Contains(eventType, "tool_call") {
		return true
	}
	switch eventType {
	case "response.output_item.added", "response.output_item.done", "response.completed", "response.done":
		return true
	default:
		return false
	}
}

func openAIWSEventShouldParseUsage(eventType string) bool {
	eventType = strings.TrimSpace(eventType)
	if eventType == "error" || openAIStreamEventTypeIsTerminal(eventType) {
		return true
	}
	return strings.HasPrefix(eventType, "response.") && !strings.HasSuffix(eventType, ".delta")
}

func openAIWSMessageShouldParseUsage(eventType string, message []byte) bool {
	return openAIWSEventShouldParseUsage(eventType) && bytes.Contains(message, []byte(`"usage"`))
}

func parseOpenAIWSEventEnvelope(message []byte) (eventType string, responseID string, response gjson.Result) {
	if len(message) == 0 {
		return "", "", gjson.Result{}
	}
	values := gjson.GetManyBytes(message, "type", "response.id", "id", "response")
	eventType = strings.TrimSpace(values[0].String())
	if id := strings.TrimSpace(values[1].String()); id != "" {
		responseID = id
	} else {
		responseID = strings.TrimSpace(values[2].String())
	}
	return eventType, responseID, values[3]
}

func openAIWSMessageLikelyContainsToolCalls(message []byte) bool {
	if len(message) == 0 {
		return false
	}
	return bytes.Contains(message, []byte(`"tool_calls"`)) ||
		bytes.Contains(message, []byte(`"tool_call"`)) ||
		bytes.Contains(message, []byte(`"function_call"`))
}

func parseOpenAIWSResponseUsageFromCompletedEvent(message []byte, usage *OpenAIUsage) {
	if usage == nil || len(message) == 0 || !bytes.Contains(message, []byte(`"usage"`)) {
		return
	}
	if parsedUsage, ok := extractOpenAIUsageFromJSONBytes(message); ok {
		if openAIStreamEventTypeIsTerminal(effectiveOpenAISSEEventType(message, "")) {
			if !openAIUsageHasTokens(&parsedUsage) && openAIUsageHasTokens(usage) {
				return
			}
			*usage = parsedUsage
		} else {
			mergeOpenAIUsageNonZero(usage, parsedUsage)
		}
	}
}

func parseOpenAIWSErrorEventFields(message []byte) (code string, errType string, errMessage string) {
	if len(message) == 0 {
		return "", "", ""
	}
	values := gjson.GetManyBytes(message, "error.code", "error.type", "error.message")
	return strings.TrimSpace(values[0].String()), strings.TrimSpace(values[1].String()), strings.TrimSpace(values[2].String())
}

func summarizeOpenAIWSErrorEventFieldsFromRaw(codeRaw, errTypeRaw, errMessageRaw string) (code string, errType string, errMessage string) {
	code = truncateOpenAIWSLogValue(codeRaw, openAIWSLogValueMaxLen)
	errType = truncateOpenAIWSLogValue(errTypeRaw, openAIWSLogValueMaxLen)
	errMessage = truncateOpenAIWSLogValue(errMessageRaw, openAIWSLogValueMaxLen)
	return code, errType, errMessage
}

func normalizeOpenAIWSResponseCompletedError(message []byte) []byte {
	if len(message) == 0 {
		return message
	}
	codeRaw, errTypeRaw, errMessageRaw := parseOpenAIWSErrorEventFields(message)
	if strings.TrimSpace(errMessageRaw) == "" {
		return message
	}
	responseID := extractOpenAIResponseIDFromJSONBytes(message)
	if responseID == "" {
		responseID = strings.TrimSpace(gjson.GetBytes(message, "response.id").String())
	}
	payload := gin.H{
		"type": "response.completed",
		"response": gin.H{
			"id":     responseID,
			"status": "failed",
			"error": gin.H{
				"type":    strings.TrimSpace(errTypeRaw),
				"code":    strings.TrimSpace(codeRaw),
				"message": strings.TrimSpace(errMessageRaw),
			},
		},
	}
	if rebuilt, err := json.Marshal(payload); err == nil {
		return rebuilt
	}
	return message
}

func summarizeOpenAIWSErrorEventFields(message []byte) (code string, errType string, errMessage string) {
	if len(message) == 0 {
		return "-", "-", "-"
	}
	return summarizeOpenAIWSErrorEventFieldsFromRaw(parseOpenAIWSErrorEventFields(message))
}

func summarizeOpenAIWSPayloadKeySizes(payload map[string]any, topN int) string {
	if len(payload) == 0 {
		return "-"
	}
	type keySize struct {
		Key  string
		Size int
	}
	sizes := make([]keySize, 0, len(payload))
	for key, value := range payload {
		size := estimateOpenAIWSPayloadValueSize(value, openAIWSPayloadSizeEstimateDepth)
		sizes = append(sizes, keySize{Key: key, Size: size})
	}
	sort.Slice(sizes, func(i, j int) bool {
		if sizes[i].Size == sizes[j].Size {
			return sizes[i].Key < sizes[j].Key
		}
		return sizes[i].Size > sizes[j].Size
	})

	if topN <= 0 || topN > len(sizes) {
		topN = len(sizes)
	}
	parts := make([]string, 0, topN)
	for idx := 0; idx < topN; idx++ {
		item := sizes[idx]
		parts = append(parts, fmt.Sprintf("%s:%d", item.Key, item.Size))
	}
	return strings.Join(parts, ",")
}

func estimateOpenAIWSPayloadValueSize(value any, depth int) int {
	if depth <= 0 {
		return -1
	}
	switch v := value.(type) {
	case nil:
		return 0
	case string:
		return len(v)
	case []byte:
		return len(v)
	case bool:
		return 1
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return 8
	case float32, float64:
		return 8
	case map[string]any:
		if len(v) == 0 {
			return 2
		}
		total := 2
		count := 0
		for key, item := range v {
			count++
			if count > openAIWSPayloadSizeEstimateMaxItems {
				return -1
			}
			itemSize := estimateOpenAIWSPayloadValueSize(item, depth-1)
			if itemSize < 0 {
				return -1
			}
			total += len(key) + itemSize + 3
			if total > openAIWSPayloadSizeEstimateMaxBytes {
				return -1
			}
		}
		return total
	case []any:
		if len(v) == 0 {
			return 2
		}
		total := 2
		limit := len(v)
		if limit > openAIWSPayloadSizeEstimateMaxItems {
			return -1
		}
		for i := 0; i < limit; i++ {
			itemSize := estimateOpenAIWSPayloadValueSize(v[i], depth-1)
			if itemSize < 0 {
				return -1
			}
			total += itemSize + 1
			if total > openAIWSPayloadSizeEstimateMaxBytes {
				return -1
			}
		}
		return total
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return -1
		}
		if len(raw) > openAIWSPayloadSizeEstimateMaxBytes {
			return -1
		}
		return len(raw)
	}
}

func openAIWSPayloadString(payload map[string]any, key string) string {
	if len(payload) == 0 {
		return ""
	}
	raw, ok := payload[key]
	if !ok {
		return ""
	}
	switch v := raw.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(v)
	case []byte:
		return strings.TrimSpace(string(v))
	default:
		return ""
	}
}

func openAIWSPayloadStringFromRaw(payload []byte, key string) string {
	if len(payload) == 0 || strings.TrimSpace(key) == "" {
		return ""
	}
	return strings.TrimSpace(gjson.GetBytes(payload, key).String())
}

func openAIWSPayloadBoolFromRaw(payload []byte, key string, defaultValue bool) bool {
	if len(payload) == 0 || strings.TrimSpace(key) == "" {
		return defaultValue
	}
	value := gjson.GetBytes(payload, key)
	if !value.Exists() {
		return defaultValue
	}
	if value.Type != gjson.True && value.Type != gjson.False {
		return defaultValue
	}
	return value.Bool()
}

func openAIWSSessionHashesFromID(sessionID string) (string, string) {
	return deriveOpenAISessionHashes(sessionID)
}

func extractOpenAIWSImageURL(value any) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		if raw, ok := v["url"].(string); ok {
			return strings.TrimSpace(raw)
		}
	}
	return ""
}

func summarizeOpenAIWSInput(input any) string {
	items, ok := input.([]any)
	if !ok || len(items) == 0 {
		return "-"
	}

	itemCount := len(items)
	textChars := 0
	imageDataURLs := 0
	imageDataURLChars := 0
	imageRemoteURLs := 0

	handleContentItem := func(contentItem map[string]any) {
		contentType, _ := contentItem["type"].(string)
		switch strings.TrimSpace(contentType) {
		case "input_text", "output_text", "text":
			if text, ok := contentItem["text"].(string); ok {
				textChars += len(text)
			}
		case "input_image":
			imageURL := extractOpenAIWSImageURL(contentItem["image_url"])
			if imageURL == "" {
				return
			}
			if strings.HasPrefix(strings.ToLower(imageURL), "data:image/") {
				imageDataURLs++
				imageDataURLChars += len(imageURL)
				return
			}
			imageRemoteURLs++
		}
	}

	handleInputItem := func(inputItem map[string]any) {
		if content, ok := inputItem["content"].([]any); ok {
			for _, rawContent := range content {
				contentItem, ok := rawContent.(map[string]any)
				if !ok {
					continue
				}
				handleContentItem(contentItem)
			}
			return
		}

		itemType, _ := inputItem["type"].(string)
		switch strings.TrimSpace(itemType) {
		case "input_text", "output_text", "text":
			if text, ok := inputItem["text"].(string); ok {
				textChars += len(text)
			}
		case "input_image":
			imageURL := extractOpenAIWSImageURL(inputItem["image_url"])
			if imageURL == "" {
				return
			}
			if strings.HasPrefix(strings.ToLower(imageURL), "data:image/") {
				imageDataURLs++
				imageDataURLChars += len(imageURL)
				return
			}
			imageRemoteURLs++
		}
	}

	for _, rawItem := range items {
		inputItem, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		handleInputItem(inputItem)
	}

	return fmt.Sprintf(
		"items=%d,text_chars=%d,image_data_urls=%d,image_data_url_chars=%d,image_remote_urls=%d",
		itemCount,
		textChars,
		imageDataURLs,
		imageDataURLChars,
		imageRemoteURLs,
	)
}

func dropOpenAIWSPayloadKey(payload map[string]any, key string, removed *[]string) {
	if len(payload) == 0 || strings.TrimSpace(key) == "" {
		return
	}
	if _, exists := payload[key]; !exists {
		return
	}
	delete(payload, key)
	*removed = append(*removed, key)
}

// applyOpenAIWSRetryPayloadStrategy 在 WS 连续失败时仅移除无语义字段，
// 避免重试成功却改变原始请求语义。
// 注意：prompt_cache_key 不应在重试中移除；它常用于会话稳定标识（session_id 兜底）。
func applyOpenAIWSRetryPayloadStrategy(payload map[string]any, attempt int) (strategy string, removedKeys []string) {
	if len(payload) == 0 {
		return "empty", nil
	}
	if attempt <= 1 {
		return "full", nil
	}

	removed := make([]string, 0, 2)
	if attempt >= 2 {
		dropOpenAIWSPayloadKey(payload, "include", &removed)
	}

	if len(removed) == 0 {
		return "full", nil
	}
	sort.Strings(removed)
	return "trim_optional_fields", removed
}

func logOpenAIWSModeInfo(format string, args ...any) {
	logger.LegacyPrintf("service.openai_gateway", "[OpenAI WS Mode][openai_ws_mode=true] "+format, args...)
}

func logOpenAIWSModeWarn(format string, args ...any) {
	logger.LegacyPrintf("service.openai_gateway", "[warn] [OpenAI WS Mode][openai_ws_mode=true] "+format, args...)
}

func isOpenAIWSModeDebugEnabled() bool {
	return logger.L().Core().Enabled(zap.DebugLevel)
}

func logOpenAIWSModeDebug(format string, args ...any) {
	if !isOpenAIWSModeDebugEnabled() {
		return
	}
	logger.LegacyPrintf("service.openai_gateway", "[debug] [OpenAI WS Mode][openai_ws_mode=true] "+format, args...)
}

func logOpenAIWSBindResponseAccountWarn(groupID, accountID int64, responseID string, err error) {
	if err == nil {
		return
	}
	logger.L().Warn(
		"openai.ws_bind_response_account_failed",
		zap.Int64("group_id", groupID),
		zap.Int64("account_id", accountID),
		zap.String("response_id", truncateOpenAIWSLogValue(responseID, openAIWSIDValueMaxLen)),
		zap.Error(err),
	)
}

func summarizeOpenAIWSReadCloseError(err error) (status string, reason string) {
	if err == nil {
		return "-", "-"
	}
	statusCode := coderws.CloseStatus(err)
	if statusCode == -1 {
		return "-", "-"
	}
	closeStatus := fmt.Sprintf("%d(%s)", int(statusCode), statusCode.String())
	closeReason := "-"
	var closeErr coderws.CloseError
	if errors.As(err, &closeErr) {
		reasonText := strings.TrimSpace(closeErr.Reason)
		if reasonText != "" {
			closeReason = normalizeOpenAIWSLogValue(reasonText)
		}
	}
	return normalizeOpenAIWSLogValue(closeStatus), closeReason
}

func unwrapOpenAIWSDialBaseError(err error) error {
	if err == nil {
		return nil
	}
	var dialErr *openAIWSDialError
	if errors.As(err, &dialErr) && dialErr != nil && dialErr.Err != nil {
		return dialErr.Err
	}
	return err
}

func openAIWSDialRespHeaderForLog(err error, key string) string {
	var dialErr *openAIWSDialError
	if !errors.As(err, &dialErr) || dialErr == nil || dialErr.ResponseHeaders == nil {
		return "-"
	}
	return truncateOpenAIWSLogValue(dialErr.ResponseHeaders.Get(key), openAIWSHeaderValueMaxLen)
}

func classifyOpenAIWSDialError(err error) string {
	if err == nil {
		return "-"
	}
	baseErr := unwrapOpenAIWSDialBaseError(err)
	if baseErr == nil {
		return "-"
	}
	if errors.Is(baseErr, context.DeadlineExceeded) {
		return "ctx_deadline_exceeded"
	}
	if errors.Is(baseErr, context.Canceled) {
		return "ctx_canceled"
	}
	var netErr net.Error
	if errors.As(baseErr, &netErr) && netErr.Timeout() {
		return "net_timeout"
	}
	if status := coderws.CloseStatus(baseErr); status != -1 {
		return normalizeOpenAIWSLogValue(fmt.Sprintf("ws_close_%d", int(status)))
	}
	message := strings.ToLower(strings.TrimSpace(baseErr.Error()))
	switch {
	case strings.Contains(message, "handshake not finished"):
		return "handshake_not_finished"
	case strings.Contains(message, "bad handshake"):
		return "bad_handshake"
	case strings.Contains(message, "connection refused"):
		return "connection_refused"
	case strings.Contains(message, "no such host"):
		return "dns_not_found"
	case strings.Contains(message, "tls"):
		return "tls_error"
	case strings.Contains(message, "i/o timeout"):
		return "io_timeout"
	case strings.Contains(message, "context deadline exceeded"):
		return "ctx_deadline_exceeded"
	default:
		return "dial_error"
	}
}

func summarizeOpenAIWSDialError(err error) (
	statusCode int,
	dialClass string,
	closeStatus string,
	closeReason string,
	respServer string,
	respVia string,
	respCFRay string,
	respRequestID string,
) {
	dialClass = "-"
	closeStatus = "-"
	closeReason = "-"
	respServer = "-"
	respVia = "-"
	respCFRay = "-"
	respRequestID = "-"
	if err == nil {
		return
	}
	var dialErr *openAIWSDialError
	if errors.As(err, &dialErr) && dialErr != nil {
		statusCode = dialErr.StatusCode
		respServer = openAIWSDialRespHeaderForLog(err, "server")
		respVia = openAIWSDialRespHeaderForLog(err, "via")
		respCFRay = openAIWSDialRespHeaderForLog(err, "cf-ray")
		respRequestID = openAIWSDialRespHeaderForLog(err, "x-request-id")
	}
	dialClass = normalizeOpenAIWSLogValue(classifyOpenAIWSDialError(err))
	closeStatus, closeReason = summarizeOpenAIWSReadCloseError(unwrapOpenAIWSDialBaseError(err))
	return
}

// IsOpenAIWSTransportFailure reports only failures on the upstream websocket
// network path. Client input/policy errors, local scheduling errors, client
// disconnects, idle timeouts, lease loss, and session preemption are excluded.
func IsOpenAIWSTransportFailure(err error) bool {
	if err == nil || IsOpenAIWSSessionPreemptedError(err) || errors.Is(err, context.Canceled) || errors.Is(err, ErrOpenAIWSIngressLeaseLost) {
		return false
	}
	var failoverErr *UpstreamFailoverError
	if errors.As(err, &failoverErr) && failoverErr != nil {
		return failoverErr.ProxyPoolTransportFailure
	}
	var turnErr *openAIWSIngressTurnError
	if errors.As(err, &turnErr) && turnErr != nil {
		switch turnErr.stage {
		case "write_upstream", "read_upstream":
			return isOpenAIWSNetworkTransportError(turnErr.cause, true)
		default:
			return false
		}
	}
	var dialErr *openAIWSDialError
	if errors.As(err, &dialErr) && dialErr != nil {
		// A non-zero HTTP status means the upstream handshake completed and was
		// rejected; it is an upstream response, not a transport failure.
		if dialErr.StatusCode != 0 {
			return false
		}
		return isOpenAIWSNetworkTransportError(dialErr.Err, true)
	}
	return isOpenAIWSNetworkTransportError(err, false)
}

func isOpenAIWSNetworkTransportError(err error, allowDeadline bool) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, errOpenAIWSPassthroughActiveTurnTimeout) || errors.Is(err, errOpenAIWSPreflightPingTimeout) {
		return true
	}
	var closeErr *OpenAIWSClientCloseError
	if errors.As(err, &closeErr) && closeErr != nil {
		underlying := closeErr.Unwrap()
		// Some preflight ping failures are deliberately mapped to the same
		// client close reason used for continuation-capacity failures. Inspect
		// the wrapped cause before applying the business-close reason gate.
		if errors.Is(underlying, errOpenAIWSPreflightPingTimeout) || isOpenAIWSNetworkTransportError(underlying, false) {
			return true
		}
		reason := strings.ToLower(closeErr.Reason())
		switch {
		case strings.Contains(reason, "upstream websocket connect timeout"),
			strings.Contains(reason, "upstream websocket read timeout"):
			return true
		case strings.Contains(reason, "upstream websocket proxy failed"):
			return isOpenAIWSNetworkTransportError(underlying, false)
		default:
			return false
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return allowDeadline
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr != nil {
		return true
	}
	message := strings.ToLower(strings.TrimSpace(err.Error()))
	for _, marker := range []string{
		"no such host", "temporary failure in name resolution", "connection refused",
		"connection reset", "broken pipe", "unexpected eof", "tls", "i/o timeout",
		"dial tcp", "proxyconnect tcp", "no route to host", "read tcp", "write tcp",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

// Ignored response errors are diagnostic context only, never the cause of the
// current turn's failure. Preserve Unwrap for transport classification.
type openAIWSIgnoredErrorContext struct {
	cause   error
	details []json.RawMessage
}

func (e *openAIWSIgnoredErrorContext) Error() string { return e.cause.Error() }
func (e *openAIWSIgnoredErrorContext) Unwrap() error { return e.cause }

func redactOpenAIWSDiagnostic(text string) string {
	text = openAIWSClientErrorSecretPattern.ReplaceAllString(text, "[redacted]")
	text = openAIWSDiagnosticCookiePattern.ReplaceAllString(text, "${1}[redacted]")
	return logredact.RedactText(strings.ToValidUTF8(text, ""), "api_key", "apikey", "token", "authorization", "cookie", "set-cookie")
}

// openAIWSFailureDetail keeps transport and HTTP status in separate channels.
// coder/websocket already bounds rejected handshake bodies to 1 KiB; reaching
// that boundary alone is not proof of truncation.
func openAIWSFailureDetail(source string, body []byte, headers http.Header, err error) string {
	const limit = 8192
	truncated := len(body) > limit
	if truncated {
		body = body[:limit]
	}
	redact := redactOpenAIWSDiagnostic
	detail := map[string]any{"source": source, "body": redact(string(body)), "body_truncated": truncated}
	if source == "protocol_frame" {
		detail["http_status_kind"] = "protocol_mapping"
	} else if source == "handshake" {
		detail["http_status_kind"] = "handshake_response"
	}
	if source == "handshake" && len(body) >= 1024 && !truncated {
		detail["body_may_be_truncated"] = true
	}
	if id := headers.Get("x-request-id"); id != "" {
		detail["upstream_request_id"] = truncateString(redact(id), 256)
	}
	if gjson.ValidBytes(body) {
		_, responseID, _ := parseOpenAIWSEventEnvelope(body)
		if responseID != "" {
			detail["response_id"] = truncateString(redact(responseID), 256)
		}
	}
	if err != nil {
		detail["error"] = truncateString(redact(err.Error()), 1024)
		if status := coderws.CloseStatus(err); status != -1 {
			detail["ws_close_code"] = int(status)
		}
		var ignored *openAIWSIgnoredErrorContext
		if errors.As(err, &ignored) && len(ignored.details) > 0 {
			detail["ignored_response_errors"] = ignored.details
		}
	}
	encoded, _ := json.Marshal(detail)
	return string(encoded)
}

// RecordOpenAIWSFinalUpstreamError is only for a final, non-retrying handler
// branch. Local model/billing/control errors are deliberately not upstream errors.
func RecordOpenAIWSFinalUpstreamError(c *gin.Context, err error) bool {
	if c == nil || err == nil || errors.Is(err, context.Canceled) || errors.Is(err, ErrOpenAIWSIngressLeaseLost) || IsOpenAIWSSessionPreemptedError(err) {
		return false
	}
	var headers http.Header
	status, source := http.StatusBadGateway, ""
	var dialErr *openAIWSDialError
	var failoverErr *UpstreamFailoverError
	var turnErr *openAIWSIngressTurnError
	var closeErr *OpenAIWSClientCloseError
	if errors.As(err, &closeErr) && !errors.As(err, &dialErr) && !errors.As(err, &failoverErr) &&
		!IsOpenAIWSTransportFailure(err) && !errors.Is(err, errOpenAIWSPassthroughFirstOutputTimeout) {
		return false
	}
	switch {
	case errors.As(err, &dialErr):
		status, headers, source = dialErr.StatusCode, dialErr.ResponseHeaders, "handshake"
	case errors.As(err, &failoverErr):
		// Account-auth also classifies actual upstream access rejection. Local
		// credential acquisition failures must remain outside upstream Ops.
		if failoverErr.IsCredentialFailure() && failoverErr.Reason != OpenAIUpstreamAccessStateReason {
			return false
		}
		status, headers, source = failoverErr.StatusCode, failoverErr.ResponseHeaders, "upstream_response"
	case errors.As(err, &turnErr) && (turnErr.stage == "read_upstream" || turnErr.stage == "write_upstream"):
		source = turnErr.stage
	case IsOpenAIWSTransportFailure(err):
		source = "upstream_transport"
	default:
		return false
	}
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	if previous, ok := GetOpsStreamError(c); ok && previous.Turn == c.GetInt(OpsStreamTurnKey) {
		return true
	}
	body := OpenAIWSResponseBody(err)
	code, message := OpenAIWSClientUpstreamError(err)
	if code == "" {
		code = "upstream_websocket_error"
	}
	if message == "" {
		message = "upstream websocket request failed"
	}
	SetOpsUpstreamError(c, status, message, openAIWSFailureDetail(source, body, headers, err))
	MarkOpsStreamFailure(c, "upstream_error", code, message, status)
	return true
}

// OpenAIWSResponseBody returns a copy of the bounded upstream handshake body
// carried by a failover or dial error. It is intended for diagnostics only.
func OpenAIWSResponseBody(err error) []byte {
	if err == nil {
		return nil
	}
	var failoverErr *UpstreamFailoverError
	if errors.As(err, &failoverErr) && failoverErr != nil && len(failoverErr.ResponseBody) > 0 {
		return append([]byte(nil), failoverErr.ResponseBody...)
	}
	var dialErr *openAIWSDialError
	if errors.As(err, &dialErr) && dialErr != nil && len(dialErr.ResponseBody) > 0 {
		return append([]byte(nil), dialErr.ResponseBody...)
	}
	return nil
}

// OpenAIWSClientUpstreamError only accepts structured upstream error fields, never
// transport Error() strings or arbitrary HTTP bodies. Wrappers retain these via Unwrap.
func OpenAIWSClientUpstreamError(err error) (code, message string) {
	var failoverErr *UpstreamFailoverError
	if errors.As(err, &failoverErr) && failoverErr != nil && failoverErr.IsCredentialFailure() {
		return "", ""
	}
	body := OpenAIWSResponseBody(err)
	if !gjson.ValidBytes(body) {
		return "", ""
	}
	body, _ = sanitizeOpenAICapacityShedErrorCodeForClient(body)
	for _, path := range []string{"error", "response.error"} {
		upstream := gjson.GetBytes(body, path)
		if !upstream.IsObject() {
			continue
		}
		if value := upstream.Get("code"); value.Type == gjson.String {
			code = strings.TrimSpace(value.String())
			// Codes are protocol identifiers, not a second free-text channel.
			if !openAIWSClientErrorCodePattern.MatchString(code) {
				code = ""
			}
		}
		if value := upstream.Get("message"); value.Type == gjson.String {
			// Some gateways serialize transport diagnostics as error.message.
			// Do not promote those internal addresses to a client-visible reason.
			if !isOpenAIWSNetworkTransportError(errors.New(value.String()), false) {
				message = openAIWSClientErrorSecretPattern.ReplaceAllString(value.String(), "[redacted]")
				message = logredact.RedactText(message, "api_key", "apikey", "token", "authorization")
				message = strings.ToValidUTF8(message, "")
			}
		}
		return code, message
	}
	return "", ""
}

var (
	openAIWSClientErrorCodePattern   = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)
	openAIWSClientErrorSecretPattern = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*://[^\s"<>]+|bearer\s+[^\s",;]+|sk-[a-z0-9_-]+|eyJ[a-z0-9_-]*\.[a-z0-9_-]+\.[a-z0-9_-]+)`)
	openAIWSDiagnosticCookiePattern  = regexp.MustCompile(`(?i)(\b(?:set-cookie|cookie)\s*[:=]\s*)[^\r\n"<>]+`)
)

func isOpenAIWSClientDisconnectError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, context.Canceled) {
		return true
	}
	switch coderws.CloseStatus(err) {
	case coderws.StatusNormalClosure, coderws.StatusGoingAway, coderws.StatusNoStatusRcvd, coderws.StatusAbnormalClosure:
		return true
	}
	message := strings.ToLower(strings.TrimSpace(err.Error()))
	if message == "" {
		return false
	}
	return strings.Contains(message, "failed to read frame header: eof") ||
		strings.Contains(message, "unexpected eof") ||
		strings.Contains(message, "use of closed network connection") ||
		strings.Contains(message, "connection reset by peer") ||
		strings.Contains(message, "broken pipe") ||
		strings.Contains(message, "an existing connection was forcibly closed by the remote host") ||
		strings.Contains(message, "an established connection was aborted")
}

func classifyOpenAIWSReadFallbackReason(err error) string {
	if err == nil {
		return "read_event"
	}
	switch coderws.CloseStatus(err) {
	case coderws.StatusPolicyViolation:
		return "policy_violation"
	case coderws.StatusMessageTooBig:
		return "message_too_big"
	default:
		return "read_event"
	}
}

func sortedKeys(m map[string]any) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
