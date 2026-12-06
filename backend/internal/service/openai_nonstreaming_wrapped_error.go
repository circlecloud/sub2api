package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// extractOpenAIWrappedHTTPError inspects a non-streaming HTTP 200 JSON body
// that lacks a usage object (e.g. an upstream heartbeat wrapper streaming
// leading whitespace followed by an error JSON payload) and extracts the
// effective upstream HTTP error status and normalized JSON error body.
//
// Genuine success payloads (such as objects with "error": null or populated
// choices / completed output) and invalid/empty bodies return ok=false so
// existing success and parse-error semantics remain untouched.
func extractOpenAIWrappedHTTPError(body []byte) (int, []byte, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' || !gjson.ValidBytes(trimmed) {
		return 0, nil, false
	}

	root := gjson.ParseBytes(trimmed)
	if !root.IsObject() {
		return 0, nil, false
	}

	// Never misclassify a real completion/response body that omits usage.
	if choices := root.Get("choices"); choices.IsArray() && len(choices.Array()) > 0 {
		return 0, nil, false
	}
	if strings.EqualFold(strings.TrimSpace(root.Get("status").String()), "completed") {
		if output := root.Get("output"); output.IsArray() && len(output.Array()) > 0 {
			return 0, nil, false
		}
	}

	errField := root.Get("error")
	nestedResponseError := false
	if !errField.Exists() || errField.Type == gjson.Null {
		if strings.EqualFold(strings.TrimSpace(root.Get("response.status").String()), "failed") {
			candidate := root.Get("response.error")
			if candidate.Exists() && candidate.Type != gjson.Null {
				errField = candidate
				nestedResponseError = true
			}
		}
	}
	if !errField.Exists() || errField.Type == gjson.Null {
		return 0, nil, false
	}

	normalizedBody := trimmed
	switch errField.Type {
	case gjson.JSON:
		if !errField.IsObject() || !openAIWrappedErrorObjectHasSignal(errField) {
			return 0, nil, false
		}
		if nestedResponseError {
			normalizedBody = openAIStreamFailedEventPassthroughBody(trimmed, "")
		}
	case gjson.String:
		msg := strings.TrimSpace(errField.Str)
		if msg == "" {
			return 0, nil, false
		}
		if marshaled, err := marshalOpenAIUpstreamJSON(gin.H{"error": gin.H{"message": msg}}); err == nil {
			normalizedBody = marshaled
		}
	default:
		return 0, nil, false
	}

	statusCode := resolveOpenAIWrappedHTTPErrorStatus(root, errField, normalizedBody)
	return statusCode, normalizedBody, true
}

func openAIWrappedErrorObjectHasSignal(errObj gjson.Result) bool {
	if !errObj.IsObject() {
		return false
	}
	for _, key := range []string{"message", "code", "type", "param"} {
		v := errObj.Get(key)
		if !v.Exists() || v.Type == gjson.Null {
			continue
		}
		if v.Type == gjson.String {
			if strings.TrimSpace(v.Str) != "" {
				return true
			}
			continue
		}
		if v.Type == gjson.Number {
			return true
		}
	}
	for _, key := range []string{"upstream_status", "status_code", "status"} {
		if _, ok := parseWrappedHTTPStatus(errObj.Get(key)); ok {
			return true
		}
	}
	return false
}

func parseWrappedHTTPStatus(value gjson.Result) (int, bool) {
	if !value.Exists() || value.Type == gjson.Null {
		return 0, false
	}
	var raw string
	switch value.Type {
	case gjson.Number:
		raw = strings.TrimSpace(value.Raw)
	case gjson.String:
		raw = strings.TrimSpace(value.Str)
	default:
		return 0, false
	}
	if raw == "" {
		return 0, false
	}
	code, err := strconv.Atoi(raw)
	if err != nil || code < http.StatusBadRequest || code > 599 {
		return 0, false
	}
	return code, true
}

func resolveOpenAIWrappedHTTPErrorStatus(root, errField gjson.Result, normalizedBody []byte) int {
	explicitStatus := 0
	if errField.IsObject() {
		for _, key := range []string{"upstream_status", "status_code", "status"} {
			if code, ok := parseWrappedHTTPStatus(errField.Get(key)); ok {
				explicitStatus = code
				break
			}
		}
		if explicitStatus == 0 {
			if codeField := errField.Get("code"); codeField.Type == gjson.Number {
				if code, ok := parseWrappedHTTPStatus(codeField); ok {
					explicitStatus = code
				}
			}
		}
	}
	if explicitStatus == 0 {
		for _, key := range []string{"upstream_status", "status_code"} {
			if code, ok := parseWrappedHTTPStatus(root.Get(key)); ok {
				explicitStatus = code
				break
			}
		}
	}

	// cyber_policy is always a deterministic request-scoped rejection; never let
	// an HTTP 200 wrapper or a synthetic 5xx status turn it into a retryable 5xx.
	if hit, _, _ := detectOpenAICyberPolicy(normalizedBody); hit {
		if explicitStatus >= http.StatusBadRequest && explicitStatus < http.StatusInternalServerError {
			return explicitStatus
		}
		return http.StatusBadRequest
	}
	if explicitStatus != 0 {
		return explicitStatus
	}

	errMsg := strings.TrimSpace(extractUpstreamErrorMessage(normalizedBody))
	if isOpenAIContextWindowError(errMsg, normalizedBody) {
		return http.StatusBadRequest
	}

	errType := ""
	errCode := ""
	if errField.IsObject() {
		errType = strings.ToLower(strings.TrimSpace(errField.Get("type").String()))
		errCode = strings.ToLower(strings.TrimSpace(errField.Get("code").String()))
	}
	if errCode == "" {
		errCode = strings.ToLower(strings.TrimSpace(extractUpstreamErrorCode(normalizedBody)))
	}

	switch errType {
	case "invalid_request_error", "invalid_request", "validation_error", "bad_request_error", "content_policy_violation":
		return http.StatusBadRequest
	case "authentication_error":
		return http.StatusUnauthorized
	case "permission_error", "forbidden":
		return http.StatusForbidden
	case "not_found_error":
		return http.StatusNotFound
	case "rate_limit_error":
		return http.StatusTooManyRequests
	case "service_unavailable":
		return http.StatusServiceUnavailable
	}

	switch errCode {
	case "invalid_request_error",
		"invalid_function_parameters",
		"context_length_exceeded",
		"string_above_max_length",
		"content_policy_violation",
		"content_filter",
		"invalid_encrypted_content",
		"missing_required_parameter",
		"unsupported_parameter",
		"invalid_value",
		"model_not_found":
		return http.StatusBadRequest
	case "invalid_api_key", "authentication_error":
		return http.StatusUnauthorized
	case "rate_limit_exceeded", "insufficient_quota", "usage_limit_reached":
		return http.StatusTooManyRequests
	case "server_is_overloaded", "slow_down", "overloaded":
		return http.StatusServiceUnavailable
	}

	return http.StatusBadGateway
}

func cloneOpenAIWrappedErrorResponse(resp *http.Response, statusCode int, body []byte) *http.Response {
	headers := make(http.Header)
	if resp != nil && resp.Header != nil {
		headers = resp.Header.Clone()
	}
	headers.Del("Content-Length")
	headers.Del("Content-Encoding")
	headers.Del("Transfer-Encoding")
	if ct := strings.ToLower(strings.TrimSpace(headers.Get("Content-Type"))); !strings.Contains(ct, "json") {
		headers.Set("Content-Type", "application/json")
	}
	return &http.Response{
		StatusCode: statusCode,
		Header:     headers,
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func (s *OpenAIGatewayService) handleNonStreamingWrappedError(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	rawBody []byte,
	mappedModel string,
) (error, bool) {
	statusCode, normalizedBody, ok := extractOpenAIWrappedHTTPError(rawBody)
	if !ok {
		return nil, false
	}
	if ctx == nil {
		ctx = context.Background()
		if c != nil && c.Request != nil {
			ctx = c.Request.Context()
		}
	}

	body := s.redactAgentIdentitySensitiveBody(ctx, account, normalizedBody)
	cyberHit, cyberCode, cyberMsg := detectOpenAICyberPolicy(body)
	upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))

	// Compact keepalive may already have committed HTTP 200 SSE headers; emit a
	// terminal response.failed event rather than writing an HTTP status + JSON.
	if openAICompactClientWantsStream(c) && StopOpenAICompactSSEKeepaliveCommitted(c) {
		if cyberHit {
			MarkOpsCyberPolicy(c, CyberPolicyMark{
				Code:           cyberCode,
				Message:        cyberMsg,
				Body:           truncateString(string(body), 4096),
				UpstreamStatus: statusCode,
			})
			setOpsUpstreamError(c, statusCode, cyberMsg, truncateString(string(body), 2048))
			MarkResponseCommitted(c)
			clientMsg := cyberMsg
			if clientMsg == "" {
				clientMsg = "Request blocked by upstream cyber-security policy"
			}
			writeOpenAICompactSSEFailureWithCode(c, statusCode, cyberCode, clientMsg)
			if cyberMsg == "" {
				return fmt.Errorf("openai cyber_policy: %d", statusCode), true
			}
			return fmt.Errorf("openai cyber_policy: %s", cyberMsg), true
		}
		setOpsUpstreamError(c, statusCode, upstreamMsg, truncateString(string(body), 2048))
		MarkResponseCommitted(c)
		code := strings.TrimSpace(extractUpstreamErrorCode(body))
		clientMsg := upstreamMsg
		if clientMsg == "" {
			clientMsg = openAIUpstreamClientErrorFallbackMessage
		}
		writeOpenAICompactSSEFailureWithCode(c, statusCode, code, clientMsg)
		return fmt.Errorf("upstream error: %d message=%s", statusCode, clientMsg), true
	}

	errResp := cloneOpenAIWrappedErrorResponse(resp, statusCode, body)
	if account != nil {
		// cyber_policy is request-scoped and must never fail over or cool down
		// the selected upstream account.
		if !cyberHit {
			if failoverErr := s.failoverOpenAIUpstreamHTTPError(ctx, c, account, errResp, body, upstreamMsg, mappedModel); failoverErr != nil {
				return failoverErr, true
			}
		}
		_, err := s.handleErrorResponse(ctx, errResp, c, account, nil, mappedModel)
		if c != nil && c.Writer != nil && c.Writer.Written() {
			MarkResponseCommitted(c)
		}
		return err, true
	}

	// Nil-account fallback (primarily direct unit-test callers): preserve
	// cyber_policy and deterministic 400 semantics without dereferencing account.
	if cyberHit {
		MarkOpsCyberPolicy(c, CyberPolicyMark{
			Code:           cyberCode,
			Message:        cyberMsg,
			Body:           truncateString(string(body), 4096),
			UpstreamStatus: statusCode,
		})
		setOpsUpstreamError(c, statusCode, cyberMsg, truncateString(string(body), 2048))
		writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), errResp.Header, s.responseHeaderFilter)
		MarkResponseCommitted(c)
		c.Data(statusCode, errResp.Header.Get("Content-Type"), body)
		if cyberMsg == "" {
			return fmt.Errorf("openai cyber_policy: %d", statusCode), true
		}
		return fmt.Errorf("openai cyber_policy: %s", cyberMsg), true
	}
	setOpsUpstreamError(c, statusCode, upstreamMsg, truncateString(string(body), 2048))
	MarkResponseCommitted(c)
	if isOpenAIDeterministicClientError(statusCode) {
		writeOpenAIUpstreamClientError(c, statusCode, body, upstreamMsg)
		if upstreamMsg == "" {
			return fmt.Errorf("upstream error: %d", statusCode), true
		}
		return fmt.Errorf("upstream error: %d message=%s", statusCode, upstreamMsg), true
	}
	downstreamStatus := http.StatusBadGateway
	errType := "upstream_error"
	errMsg := "Upstream request failed"
	switch statusCode {
	case http.StatusUnauthorized:
		errMsg = "Upstream authentication failed, please contact administrator"
	case http.StatusPaymentRequired:
		errMsg = "Upstream payment required: insufficient balance or billing issue"
	case http.StatusForbidden:
		errMsg = "Upstream access forbidden, please contact administrator"
	case http.StatusTooManyRequests:
		downstreamStatus = http.StatusTooManyRequests
		errType = "rate_limit_error"
		errMsg = "Upstream rate limit exceeded, please retry later"
	}
	if isOpenAIContextWindowError(upstreamMsg, body) && upstreamMsg != "" {
		errMsg = upstreamMsg
	}
	c.JSON(downstreamStatus, gin.H{"error": gin.H{"type": errType, "message": errMsg}})
	if upstreamMsg == "" {
		return fmt.Errorf("upstream error: %d", statusCode), true
	}
	return fmt.Errorf("upstream error: %d message=%s", statusCode, upstreamMsg), true
}

func (s *OpenAIGatewayService) handleNonStreamingWrappedErrorPassthrough(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	rawBody []byte,
) (error, bool) {
	statusCode, normalizedBody, ok := extractOpenAIWrappedHTTPError(rawBody)
	if !ok {
		return nil, false
	}
	if ctx == nil {
		ctx = context.Background()
		if c != nil && c.Request != nil {
			ctx = c.Request.Context()
		}
	}

	errResp := cloneOpenAIWrappedErrorResponse(resp, statusCode, normalizedBody)
	if account != nil {
		if shouldFailoverOpenAIPassthroughResponse(account, statusCode, normalizedBody) {
			return s.handleFailoverErrorResponsePassthroughWithImageIntent(
				ctx,
				errResp,
				c,
				account,
				nil,
				normalizedBody,
				openAIImageIntentBoundary{},
			), true
		}
		return s.handleErrorResponsePassthrough(ctx, errResp, c, account, nil, normalizedBody), true
	}

	MarkResponseCommitted(c)
	body := normalizedBody
	cyberHit, cyberCode, cyberMsg := detectOpenAICyberPolicy(body)
	if cyberHit {
		MarkOpsCyberPolicy(c, CyberPolicyMark{
			Code:           cyberCode,
			Message:        cyberMsg,
			Body:           truncateString(string(body), 4096),
			UpstreamStatus: statusCode,
		})
	}
	upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	setOpsUpstreamError(c, statusCode, upstreamMsg, truncateString(string(body), 2048))
	writeSanitizedOpenAIPassthroughError(c, statusCode, errResp.Header)
	if cyberHit {
		if cyberMsg == "" {
			return fmt.Errorf("openai cyber_policy: %d", statusCode), true
		}
		return fmt.Errorf("openai cyber_policy: %s", cyberMsg), true
	}
	return fmt.Errorf("upstream error: %d (client response sanitized)", statusCode), true
}

func (s *OpenAIGatewayService) handleNonStreamingWrappedErrorChatCompletions(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	rawBody []byte,
	billingModel string,
	upstreamModel string,
) (error, bool) {
	statusCode, normalizedBody, ok := extractOpenAIWrappedHTTPError(rawBody)
	if !ok {
		return nil, false
	}
	if ctx == nil {
		ctx = context.Background()
		if c != nil && c.Request != nil {
			ctx = c.Request.Context()
		}
	}

	body := s.redactAgentIdentitySensitiveBody(ctx, account, normalizedBody)
	cyberHit, cyberCode, cyberMsg := detectOpenAICyberPolicy(body)
	upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	errResp := cloneOpenAIWrappedErrorResponse(resp, statusCode, body)

	if account != nil {
		if !cyberHit {
			if failoverErr := s.failoverOpenAIUpstreamHTTPError(ctx, c, account, errResp, body, upstreamMsg, upstreamModel); failoverErr != nil {
				return failoverErr, true
			}
		}
		_, err := s.handleChatCompletionsErrorResponse(errResp, c, account, billingModel)
		if c != nil && c.Writer != nil && c.Writer.Written() {
			MarkResponseCommitted(c)
		}
		return err, true
	}

	if cyberHit {
		MarkOpsCyberPolicy(c, CyberPolicyMark{
			Code:           cyberCode,
			Message:        cyberMsg,
			Body:           truncateString(string(body), 4096),
			UpstreamStatus: statusCode,
		})
		setOpsUpstreamError(c, statusCode, cyberMsg, truncateString(string(body), 2048))
		MarkResponseCommitted(c)
		clientMsg := cyberMsg
		if clientMsg == "" {
			clientMsg = "Request blocked by upstream cyber-security policy"
		}
		writeChatCompletionsError(c, statusCode, "invalid_request_error", clientMsg)
		if cyberMsg == "" {
			return fmt.Errorf("openai cyber_policy: %d", statusCode), true
		}
		return fmt.Errorf("openai cyber_policy: %s", cyberMsg), true
	}
	setOpsUpstreamError(c, statusCode, upstreamMsg, truncateString(string(body), 2048))
	MarkResponseCommitted(c)
	downstreamStatus := statusCode
	errType := "api_error"
	clientMsg := upstreamMsg
	switch statusCode {
	case http.StatusBadRequest:
		errType = "invalid_request_error"
	case http.StatusUnauthorized:
		downstreamStatus = http.StatusBadGateway
		errType = "upstream_error"
		clientMsg = "Upstream authentication failed, please contact administrator"
	case http.StatusPaymentRequired:
		downstreamStatus = http.StatusBadGateway
		errType = "upstream_error"
		clientMsg = "Upstream payment required: insufficient balance or billing issue"
	case http.StatusForbidden:
		downstreamStatus = http.StatusBadGateway
		errType = "upstream_error"
		clientMsg = "Upstream access forbidden, please contact administrator"
	case http.StatusNotFound:
		errType = "not_found_error"
	case http.StatusTooManyRequests:
		errType = "rate_limit_error"
	}
	if clientMsg == "" {
		clientMsg = fmt.Sprintf("Upstream error: %d", statusCode)
	}
	writeChatCompletionsError(c, downstreamStatus, errType, clientMsg)
	return fmt.Errorf("upstream error: %d %s", statusCode, upstreamMsg), true
}
