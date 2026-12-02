package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const excelPublicHTTPErrorBodyLimit = 64 * 1024

// Decode only bounded, complete UTF-8 errors. A compressed or malformed payload
// never becomes public text by accident, including a truncated JSON prefix.
func excelPublicHTTPErrorPayload(body []byte, headers http.Header) map[string]any {
	if len(body) > excelPublicHTTPErrorBodyLimit {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(headers.Get("Content-Encoding"))) {
	case "", "identity":
	case "gzip":
		reader, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil
		}
		decoded, err := io.ReadAll(io.LimitReader(reader, excelPublicHTTPErrorBodyLimit+1))
		_ = reader.Close()
		if err != nil || len(decoded) > excelPublicHTTPErrorBodyLimit {
			return nil
		}
		body = decoded
	default:
		return nil
	}
	var payload map[string]any
	fields := gin.H(excelSafeErrorDetail(payload))
	response, _ := payload["response"].(map[string]any)
	detail, _ := payload["error"].(map[string]any)
	values := map[string]any{}
	if len(headers) > 0 {
		safe := map[string]any{}
		for key := range headers {
			safe[key] = headers.Get(key)
		}
		fields["headers"] = safe
	}
	delete(fields, "message")
	if retryable, known := excelResponseRetryable(payload); known {
		fields["retryable"] = retryable
	}
	if excelQuotaExhausted(payload) {
		excelForbidReplay(fields)
	}
	return fields
}

// Unmatched final HTTP 400/422 remains request validation. Explicit Excel rules
// can instead identify an upstream route failure, without changing OpenAI policy.
func (s *OpenAIGatewayService) handleExcelHTTPClientError(ctx context.Context, resp *http.Response, c *gin.Context, account *Account, ingress string, requestedModel ...string) (*OpenAIForwardResult, error) {
	ensureExcelUpstreamAttempt(c, account)
	body := s.redactAgentIdentitySensitiveBody(ctx, account, s.readUpstreamErrorBody(resp))
	detail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		limit := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if limit <= 0 {
			limit = 2048
		}
		detail = truncateString(string(body), limit)
	}
	setOpsUpstreamError(c, resp.StatusCode, message, detail)
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID: opsUpstreamProxyID(account), ProxyName: opsUpstreamProxyName(account),
		Platform: account.Platform, AccountID: account.ID, AccountName: account.Name,
		UpstreamStatusCode: resp.StatusCode, UpstreamRequestID: resp.Header.Get("x-request-id"),
		Kind: "http_error", Message: message, Detail: detail,
	})
	if hit, code, cyberMessage := detectOpenAICyberPolicy(body); hit {
		MarkOpsCyberPolicy(c, CyberPolicyMark{Code: code, Message: cyberMessage, Body: truncateString(string(body), 4096), UpstreamStatus: resp.StatusCode})
		status, errType, message = ruleStatus, ruleType, sanitizeExcelHTTPErrorText(ruleMessage)
		fields = nil // A policy replacement must not leak the original error metadata.
	}
	writeErr := writeExcelHTTPError(c, ingress, status, errType, message, fields)
	return nil, errors.Join(fmt.Errorf("Excel upstream error: %d message=%s", resp.StatusCode, message), writeErr)
}

func (s *RateLimitService) handleExcelUpstreamError(ctx context.Context, route, parent *Account, status int, headers http.Header, body []byte, model string) bool {
	if s == nil {
		return false
	}
	sharedAuthFailure := isOpenAIHTTPUpstreamAccessStateError(status, "", body)
	switch extractUpstreamErrorCode(body) {
	case "token_invalidated", "token_revoked", "invalid_api_key", "invalid_token":
		sharedAuthFailure = true
	}
	if route != nil && route.IsBasispointsExcelShadow() && !isExcelImageQuotaRequest(ctx) && status == http.StatusTooManyRequests {
		if sharedAuthFailure {
			s.handleAuthError(ctx, parent, sanitizeUpstreamErrorMessage(extractUpstreamErrorMessage(body)))
			return true
		}
		s.handleExcelTextQuota(ctx, route, parent, headers, body)
		return false
	}
	if !sharedAuthFailure && isOpenAIRequestScopedCapacityShed("", body) {
		switch status {
		case http.StatusTooManyRequests:
			disposition, _ := classifyOpenAIOAuth429(headers, body)
			if disposition == openAIOAuth429Transient {
				return false
			}
		case 529:
			return false
		default:
			// Request capacity is not account health; explicit authentication still wins.
			if !excelSharedHTTPFailure(status, body) {
				return false
			}
		}
	}
	if route != nil && route.IsBasispointsExcelShadow() && isExcelImageQuotaRequest(ctx) && status == http.StatusTooManyRequests {
		if sharedAuthFailure {
			s.handleAuthError(ctx, parent, sanitizeUpstreamErrorMessage(extractUpstreamErrorMessage(body)))
			return true
		}
		return false
	}
	if excelSharedHTTPFailure(status, body) {
		switch status {
		case http.StatusUnauthorized:
			return s.HandleUpstreamError(ctx, parent, status, headers, body)
		case http.StatusTooManyRequests:
			s.handleExcelTextQuota(ctx, route, parent, headers, body)
		case 529:
		default:
			s.handleAuthError(ctx, parent, sanitizeUpstreamErrorMessage(extractUpstreamErrorMessage(body)))
			return true
		}
		return false
	}
	return s.HandleTempUnschedulable(ctx, route, status, body, model)
}

const OpenAIExcelTextRateLimitKey = "openai:excel_text"

func (s *RateLimitService) handleExcelTextQuota(ctx context.Context, route, parent *Account, headers http.Header, body []byte) {
	if s == nil || s.accountRepo == nil || route == nil || isExcelImageQuotaRequest(ctx) {
		return
	}
	now := time.Now()
	until := now.Add(time.Minute)
	if cooldown, ok := s.get429FallbackCooldown(ctx, route); ok && cooldown > 0 {
		until = now.Add(cooldown)
	}
	if reset := parseRetryAfterResetTime(headers, now); reset != nil && reset.After(now) {
		until = *reset
	} else if reset := calculateOpenAI429ResetTime(headers); reset != nil && reset.After(now) {
		until = *reset
	} else if reset := excelTextQuotaBodyReset(body, now); reset.After(now) {
		until = reset
	}
	if err := s.accountRepo.SetRateLimited(ctx, route.ID, until); err != nil {
		slog.Warn("excel_rate_limit_persist_failed", "account_id", route.ID, "error", err)
	}
}

func excelTextQuotaBodyReset(body []byte, now time.Time) time.Time {
	var payload map[string]any
	if json.Unmarshal(body, &payload) != nil {
		return time.Time{}
	}
	detail := excelSafeErrorDetail(payload)
	if unix, ok := detail["resets_at"].(int64); ok && unix > now.Unix() {
		return time.Unix(unix, 0)
	}
	if seconds, ok := detail["resets_in_seconds"].(int64); ok && seconds <= 253402300799-now.Unix() {
		return time.Unix(now.Unix()+seconds, 0)
	}
	return time.Time{}
}

// handleExcelHTTPError retains the shared response policy and Excel event owners.
// Queue heartbeats make retries/failover unsafe before any upstream SSE arrives.
func (s *OpenAIGatewayService) handleExcelHTTPError(ctx context.Context, resp *http.Response, c *gin.Context, account, parent *Account, model, ingress string) (*OpenAIForwardResult, error) {
	StopOpenAICompactSSEKeepaliveCommitted(c)
	failure := s.readUpstreamErrorBody(resp)
	failure = s.redactAgentIdentitySensitiveBody(ctx, account, failure)
	setOpsUpstreamError(c, resp.StatusCode, message, "")
	status := resp.StatusCode
	errType, _ := public["type"].(string)
	if ruleStatus, ruleType, ruleMessage, matched := applyExcelErrorPassthroughRule(c, resp.StatusCode, failure, status, errType, message); matched {
		writeErr := writeExcelHTTPError(c, ingress, ruleStatus, ruleType, ruleMessage, nil)
		return nil, errors.Join(fmt.Errorf("Excel upstream error: %d", resp.StatusCode), writeErr)
	}
	stateCtx, cancel := openAIAccountStateContext(ctx)
	defer cancel()
	localRuleMatched := s.rateLimitService.tryExcelLocalTempUnschedulable(stateCtx, account, resp.StatusCode, failure, model)
	shouldDisable := localRuleMatched
	if !localRuleMatched && account.ShouldHandleErrorCode(resp.StatusCode) {
		shouldDisable = s.rateLimitService.handleExcelUpstreamDefaultError(stateCtx, account, parent, resp.StatusCode, resp.Header, failure, model)
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID: opsUpstreamProxyID(account), ProxyName: opsUpstreamProxyName(account),
		Platform: account.Platform, AccountID: account.ID, AccountName: account.Name,
		UpstreamStatusCode: resp.StatusCode, UpstreamRequestID: resp.Header.Get("x-request-id"),
		Kind: "http_error", Message: message,
	})
	writeErr := writeExcelHTTPError(c, ingress, status, errType, message, fields)
	return nil, errors.Join(fmt.Errorf("Excel upstream error: %d", resp.StatusCode), writeErr)
}

// Written includes queue keepalives even before the first upstream SSE byte.
// A terminal marker is evidence of a successful write, not merely HTTP headers.
func writeExcelHTTPError(c *gin.Context, ingress string, status int, errType, message string, fields gin.H) error {
	// Synchronize with an optional keepalive goroutine before taking over writes.
	StopOpenAICompactSSEKeepaliveCommitted(c)
	if IsResponseCommitted(c) {
		return nil
	}
	streaming := c.Writer.Written()
	if streaming && !strings.Contains(strings.ToLower(c.Writer.Header().Get("Content-Type")), "text/event-stream") {
		err := fmt.Errorf("Excel error cannot be appended to a committed non-SSE response")
		_ = c.Error(err)
		return err
	}
	for _, key := range []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "Set-Cookie", "Authorization", "Content-Length", "Content-Encoding"} {
		c.Writer.Header().Del(key)
	}
	for key, values := range c.Writer.Header() {
		for index, value := range values {
			c.Writer.Header()[key][index] = redactor.text(value)
		}
	}
	for key, values := range excelSafeRetryHeaders(map[string]any{"headers": fields["headers"]}) {
		c.Writer.Header().Del(key)
		for _, value := range values {
			c.Writer.Header().Add(key, redactor.text(value))
		}
	}
	errorObject := gin.H{"type": redactor.text(errType), "message": message}
	if len(fields) > 0 {
		projected := excelSafeErrorDetail(map[string]any{"error": map[string]any(fields)})
		projected = redactor.redact(projected).(map[string]any)
		for _, key := range []string{"type", "code", "param", "reason", "reason_code", "request_id", "metadata", "details", "status_code", "plan_type", "resets_at", "resets_in_seconds", "upstream_retryable"} {
			if value, exists := projected[key]; exists {
				if key != "type" || fields["type"] != nil {
					errorObject[key] = value
				}
			}
		}
	}
	payload := gin.H{"error": errorObject}
	if ingress == "messages" {
		payload["type"] = "error"
	}
	prefix := ""
	if streaming {
		// Ops must not infer HTTP status from server_error or invalid_request_error.
		errorObject["status_code"] = status
		switch ingress {
		case "responses":
			// Strict Responses consumers require a terminal response event, not only error.
			payload = gin.H{
				"type": "response.failed", "sequence_number": 0,
				"response": gin.H{
					"id":     "resp_" + strings.ReplaceAll(uuid.NewString(), "-", ""),
					"object": "response", "status": "failed",
					"output": []any{}, "error": errorObject,
				},
			}
			prefix = "event: response.failed\n"
		case "messages":
			prefix = "event: error\n"
		}
	}
	if retryable, known := fields["retryable"].(bool); known {
		if response, ok := payload["response"].(gin.H); ok {
			response["retryable"] = retryable
		} else {
			payload["response"] = gin.H{"retryable": retryable}
		}
	} else if !excelTextRequest(c) && excelRetryExhausted(c) {
		payload["retryable"] = true
	}
	data, err := marshalOpenAIUpstreamJSON(payload)
	if err != nil {
		return err
	}
	if streaming {
		data = []byte(prefix + "data: " + string(data) + "\n\n")
	} else {
		c.Header("Content-Type", "application/json; charset=utf-8")
		c.Status(status)
	}
	n, err := c.Writer.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		_ = c.Error(err)
		return err
	}
	MarkResponseCommitted(c)
	if streaming {
		code, _ := errorObject["code"].(string)
		MarkOpsStreamFailure(c, errType, code, message, status)
		c.Writer.Flush()
	}
	return nil
}

// Reuse existing diagnostic redactors without widening ordinary OpenAI behavior.
func sanitizeExcelHTTPErrorText(message string) string {
	message = sanitizeFireFlyImageUpstreamErrorMessage(message)
	message = openAIWSClientErrorSecretPattern.ReplaceAllString(message, "[redacted]")
	return redactOpsSensitiveText(message)
}
