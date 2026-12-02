package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"
)

// Request credentials stay in memory and are applied only at public boundaries.
// Internal classification always consumes the original upstream diagnostic.
type excelErrorRedactor struct{ values []string }
type excelErrorRedactorContextKey struct{}

var excelCredentialPattern = regexp.MustCompile(`(?i)(?:\b(?:bearer|basic|agentassertion)\s+[^\s"',;<>]+|\bsk-[a-z0-9_-]+|\beyJ[a-z0-9_-]*\.[a-z0-9_-]+\.[a-z0-9_-]+)`)
var excelCredentialAssignmentPattern = regexp.MustCompile(`(?i)((?:authorization|proxy.authorization|x.api.key|api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|session[_-]?token|client[_-]?secret|password|token|cookie)["']?\s*[=:]\s*)(?:"[^"\r\n]*"|'[^'\r\n]*'|[^\s,;&<>]+)`)
var excelCookieHeaderPattern = regexp.MustCompile(`(?im)(\b(?:set-cookie|cookie)\s*:\s*)[^\r\n]+`)

func newExcelErrorRedactor(values ...string) *excelErrorRedactor {
	unique := map[string]bool{}
	add := func(value string) {
		if value != "" && value != "[redacted]" {
			unique[value] = true
		}
	}
	for _, value := range values {
		value = strings.TrimSpace(value)
		add(value)
		for _, prefix := range []string{"Bearer ", "Basic ", "AgentAssertion "} {
			if len(value) > len(prefix) && strings.EqualFold(value[:len(prefix)], prefix) {
				add(strings.TrimSpace(value[len(prefix):]))
			}
		}
	}
	redactor := &excelErrorRedactor{}
	for value := range unique {
		redactor.values = append(redactor.values, value)
	}
	sort.Slice(redactor.values, func(i, j int) bool { return len(redactor.values[i]) > len(redactor.values[j]) })
	return redactor
}

// Parse cookie values only from Cookie headers. The standard parser removes
// valid quoting without treating base64 padding in unrelated credentials as data.
func excelErrorHeaderCredentials(headers ...http.Header) []string {
	var values []string
	for _, header := range headers {
		for key, entries := range header {
			if !excelSensitiveErrorKey(key) {
				continue
			}
			values = append(values, entries...)
			if strings.EqualFold(key, "Cookie") {
				request := &http.Request{Header: http.Header{"Cookie": entries}}
				for _, cookie := range request.Cookies() {
					values = append(values, cookie.Value)
				}
			}
		}
	}
	return values
}

func withExcelErrorRedactor(ctx context.Context, redactor *excelErrorRedactor) context.Context {
	return context.WithValue(ctx, excelErrorRedactorContextKey{}, redactor)
}

func excelErrorRedactorFromContext(ctx context.Context) *excelErrorRedactor {
	if ctx != nil {
		redactor, _ := ctx.Value(excelErrorRedactorContextKey{}).(*excelErrorRedactor)
		return redactor
	}
	return nil
}

func (r *excelErrorRedactor) text(text string) string {
	if r != nil {
		for _, value := range r.values {
			text = strings.ReplaceAll(text, value, "[redacted]")
		}
	}
	text = excelCookieHeaderPattern.ReplaceAllString(text, "${1}[redacted]")
	text = excelCredentialPattern.ReplaceAllString(text, "[redacted]")
	return excelCredentialAssignmentPattern.ReplaceAllString(text, "${1}[redacted]")
}

func excelSensitiveErrorKey(key string) bool {
	key = strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "", ".", "").Replace(key))
	switch key {
	case "authorization", "authorizationheader", "proxyauthorization", "cookie", "cookieheader", "setcookie", "apikey", "xapikey", "xauthtoken", "token", "accesstoken", "refreshtoken", "idtoken", "sessiontoken", "sessionkey", "clientsecret", "password", "passwd", "passphrase", "secret", "credentials", "credential", "privatekey", "agentprivatekey", "agentassertion", "jwt", "signature":
		return true
	}
	return strings.HasSuffix(key, "token") || strings.HasSuffix(key, "apikey") || strings.HasSuffix(key, "privatekey")
}

func excelInternalErrorKey(key string) bool {
	switch strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(key)) {
	case "raw", "rawbody", "rawrequest", "rawresponse", "requestbody", "responsebody", "stack", "stacktrace", "traceback", "cause", "diagnostic", "diagnostics", "logs", "log", "requestheaders":
		return true
	}
	return false
}

func (r *excelErrorRedactor) redact(value any) any {
	switch value := value.(type) {
	case map[string]any:
		public := make(map[string]any, len(value))
		for key, nested := range value {
			if excelInternalErrorKey(key) {
				continue
			}
			if excelSensitiveErrorKey(key) {
				public[key] = "[redacted]"
			} else {
				public[key] = r.redact(nested)
			}
		}
		return public
	case []any:
		public := make([]any, len(value))
		for index, nested := range value {
			public[index] = r.redact(nested)
		}
		return public
	case string:
		return r.text(value)
	default:
		return value
	}
}

func (r *excelErrorRedactor) bytes(body []byte) []byte {
	var value any
	if decodeExcelRequestJSON(body, &value) == nil {
		if encoded, err := json.Marshal(r.redact(value)); err == nil {
			return encoded
		}
	}
	return []byte(r.text(string(body)))
}

// Schema keys describe client business fields. On failures only their string
// values need credential filtering; the schema structure remains intact.
func (r *excelErrorRedactor) redactStrings(value any) any {
	switch value := value.(type) {
	case map[string]any:
		public := make(map[string]any, len(value))
		for key, nested := range value {
			public[key] = r.redactStrings(nested)
		}
		return public
	case []any:
		public := make([]any, len(value))
		for index, nested := range value {
			public[index] = r.redactStrings(nested)
		}
		return public
	case string:
		return r.text(value)
	default:
		return value
	}
}

// Only failure or diagnostic envelopes enter recursive credential filtering.
func (r *excelErrorRedactor) publicEnvelope(event map[string]any) map[string]any {
	typ, _ := event["type"].(string)
	switch typ {
	case "error", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
	default:
		if !excelResponseCarriesError(event) {
			return event
		}
	}
	response, _ := event["response"].(map[string]any)
	tools, hadTools := response["tools"]
	copy := make(map[string]any, len(event))
	for key, value := range event {
		copy[key] = value
	}
	if response != nil {
		copyResponse := make(map[string]any, len(response))
		for key, value := range response {
			if key != "tools" {
				copyResponse[key] = value
			}
		}
		copy["response"] = copyResponse
	}
	public := r.redact(copy).(map[string]any)
	if hadTools {
		public["response"].(map[string]any)["tools"] = r.redactStrings(tools)
	}
	return public
}

// Local provenance is represented by a Go type, never inferred from public codes.
type excelToolValidationError struct{ reason, code, kind, message string }

func (e excelToolValidationError) Error() string { return e.message + " (" + e.reason + ")" }

// Only locally decoded wrappers may carry this diagnostic. Public upstream error
// codes cannot manufacture repair eligibility. Target is a bounded identifier.
type excelUnknownToolWrapperError struct{ Target string }

func (e excelUnknownToolWrapperError) Error() string { return e.Unwrap().Error() }
func (e excelUnknownToolWrapperError) Unwrap() error { return excelToolError("catalog_mismatch") }

func excelUnknownWrapper(name string) error {
	if len(name) > 256 {
		name = ""
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("_.-", r)) {
			name = ""
			break
		}
	}
	return excelUnknownToolWrapperError{Target: name}
}

func excelToolError(reason string) error {
	kind, code, message := "tool_validation_error", "tool_conversion_failed", "The bridge could not validate the tool call."
	switch reason {
	case "outer_call_type":
		code, message = "invalid_tool_transport_type", "The transport must be a supported function call."
	case "outer_arguments_type", "arguments_type":
		code, message = "invalid_tool_arguments_type", "Function arguments must be a JSON string."
	case "outer_invalid_json", "arguments_invalid_json":
		kind, code, message = "tool_decode_error", "invalid_tool_arguments_json", "Function arguments are not valid JSON."
	case "outer_object_type", "arguments_object_type":
		code, message = "invalid_tool_arguments_object", "Function arguments must decode to an object."
	case "nested_invalid_json":
		kind, code, message = "tool_decode_error", "invalid_nested_tool_arguments_json", "Nested transport arguments are not valid JSON."
	case "nested_arguments_type":
		code, message = "invalid_nested_tool_arguments_type", "Nested transport arguments must be an object."
	case "nested_transport_limit":
		kind, code, message = "tool_decode_error", "tool_transport_nesting_limit", "Tool transport nesting exceeds the supported limit."
	case "inner_decode_failed":
		kind, code, message = "tool_decode_error", "tool_code_decode_failed", "The tool code payload could not be decoded as a JSON object or array."
	case "raw_marker_name":
		code, message = "invalid_raw_tool_marker", "The raw transport marker must contain an exact catalog tool name."
	case "raw_code_type":
		code, message = "invalid_raw_tool_code_type", "Raw transport code must be a string."
	case "raw_metadata_type":
		code, message = "invalid_raw_tool_metadata_type", "Raw function metadata must be a JSON string."
	case "raw_metadata_invalid_json":
		kind, code, message = "tool_decode_error", "invalid_raw_tool_metadata_json", "Raw function metadata must contain valid JSON without duplicate keys."
	case "json_raw_metadata_invalid":
		kind, code, message = "tool_decode_error", "invalid_json_raw_tool_metadata", "JSON RAW function metadata must contain a valid nonconflicting JSON object."
	case "raw_metadata_object_type":
		code, message = "invalid_raw_tool_metadata_object", "Raw function metadata must contain one JSON object."
	case "raw_duplicate_payload":
		code, message = "conflicting_raw_tool_payload", "Raw function metadata duplicates or conflicts with the raw payload field."
	case "raw_invalid_unicode":
		code, message = "invalid_raw_tool_unicode", "The raw tool transport must contain valid UTF-8 text."
	case "raw_transport_mismatch":
		code, message = "raw_tool_transport_mismatch", "The raw transport mode does not match the declared catalog tool kind and schema."
	case "envelope_name_conflict", "envelope_arguments_conflict":
		code, message = "conflicting_tool_envelope_fields", "The tool envelope contains conflicting aliases."
	case "schema_invalid":
		code, message = "invalid_tool_parameters_schema", "The client tool parameters schema is invalid or exceeds validation limits."
	case "protocol_repair_failed", "protocol_repair_exhausted":
		code, message = "tool_protocol_repair_failed", "The bridge could not obtain a valid corrected tool response."
	case "inner_invalid_json":
		kind, code, message = "tool_decode_error", "invalid_inner_tool_arguments_json", "Inner tool arguments are not valid JSON."
	case "nested_payload_limit":
		kind, code, message = "tool_decode_error", "tool_payload_nesting_limit", "Tool payload nesting exceeds the supported limit."
	case "ambiguous_transport_envelope":
		code, message = "ambiguous_tool_transport", "A transport cannot declare both a single call and a parallel batch."
	case "batch_item_type":
		code, message = "invalid_tool_batch_item", "The batch or one of its members has an invalid structure."
	case "multiple_calls":
		code, message = "multiple_tool_calls_not_allowed", "This request does not allow multiple tool calls."
	case "catalog_mismatch":
		code, message = "tool_not_allowed", "The tool is not declared by the client or is not allowed in this request."
	case "call_type_mismatch":
		code, message = "tool_call_type_mismatch", "The call type does not match the declared tool type."
	case "schema_mismatch":
		code, message = "tool_arguments_schema_mismatch", "Tool arguments do not match the declared schema."
	case "invalid_native_identity":
		code, message = "invalid_tool_call_identity", "The tool call identity is invalid."
	case "invalid_tool_name":
		code, message = "invalid_tool_name", "Tool names must be nonempty and contain only ASCII letters, digits, underscores, or hyphens."
	case "custom_input_type":
		code, message = "invalid_custom_tool_input_type", "Custom tool input must be a string."
	case "incomplete_tool_call":
		code, message = "incomplete_tool_call", "The tool call has not completed."
	case "parallel_not_enabled":
		code, message = "parallel_tool_calls_not_allowed", "This request does not allow a parallel tool batch."
	case "empty_batch":
		code, message = "empty_tool_batch", "A tool batch must contain at least one call."
	case "nested_batch_transport":
		code, message = "nested_tool_batch_transport", "A batch member cannot contain another tool transport."
	case "streamed_identity_mismatch":
		code, message = "streamed_tool_identity_mismatch", "The final tool identity differs from the published stream."
	case "streamed_arguments_mismatch":
		code, message = "streamed_tool_arguments_mismatch", "The final tool arguments differ from the published stream."
	case "duplicate_call_identity":
		code, message = "duplicate_tool_call_identity", "Tool call identities must be unique within a response."
	}
	return excelToolValidationError{reason: reason, code: code, kind: kind, message: message}
}

func excelToolCodeJSONError() error {
	err := excelToolError("inner_decode_failed").(excelToolValidationError)
	err.code, err.message = "invalid_tool_code_json", "The tool code payload is not valid JSON."
	return err
}

const (
	excelPublicFailureMessage        = "The server had an error processing your request. Please try again later."
	excelPublicPartialFailureMessage = "The server had an error processing your request. Some tool calls have already completed; their effects are not rolled back. Do not automatically retry this request."
)

// Only ordinary causes remain discoverable after an Excel stream is adopted.
// A failover cause must never authorize another execution of delivered tools.
type excelSafeUpstreamError struct{ cause error }

func (e *excelSafeUpstreamError) Error() string { return excelPublicFailureMessage }
func (e *excelSafeUpstreamError) Unwrap() error { return e.cause }

func excelSafeError(err error) error {
	if err == nil {
		return nil
	}
	var failover *UpstreamFailoverError
	if errors.As(err, &failover) {
		return &excelSafeUpstreamError{}
	}
	return &excelSafeUpstreamError{cause: err}
}

func excelFailureDiagnosticBody(payload map[string]any) []byte {
	detail := excelStreamFailureDetail(payload)
	if len(detail) == 0 {
		return nil
	}
	diagnostic := map[string]any{"error": detail}
	root := payload
	if response, ok := payload["response"].(map[string]any); ok {
		root = response
	}
	for _, key := range []string{"incomplete_details", "status_details"} {
		if value, exists := root[key]; exists {
			diagnostic[key] = value
		}
	}
	body, _ := json.Marshal(diagnostic)
	return body
}

func excelGatewayFailure(err error) bool {
	var tool excelToolValidationError
	var httpErr *excelRetryHTTPError
	return err != nil && !errors.As(err, &tool) && !errors.As(err, &httpErr) && !IsModelRouterBlocked(err)
}

func excelToolFailure(err error) (map[string]any, bool) {
	return excelPublicFailure(err, false)
}

// Retry permission comes only from locally owned errors, never upstream fields.
// The diagnostic remains available through the original error for internal policy.
func excelPublicFailure(err error, partial bool) (map[string]any, bool) {
	var local excelToolValidationError
	retryable := errors.As(err, &local) && (local.kind == "tool_decode_error" || local.reason == "catalog_mismatch") && !partial
	code, message := "invalid_prompt", excelPublicFailureMessage
	if retryable {
		code = "server_error"
	}
	if partial {
		message = excelPublicPartialFailureMessage
	}
	return map[string]any{"type": "server_error", "code": code, "message": message}, retryable
}

func excelMarkPartialFailure(response map[string]any) {
	excelForbidReplay(response)
	response["partial"] = true
	detail := excelSafeErrorDetail(response)
	detail["message"] = excelPublicPartialFailureMessage
	if detail["type"] == "server_error" {
		detail["code"] = "invalid_prompt"
	}
	response["error"] = detail
}

// SSE and HTTP envelopes carry retryable inside response; JSON Responses use root.
// Invalid or missing values are not permission to advertise a retry.
func excelResponseRetryable(payload map[string]any) (bool, bool) {
	if response, ok := payload["response"].(map[string]any); ok {
		value, valid := response["retryable"].(bool)
		return value, valid
	}
	if typ, _ := payload["type"].(string); typ == "error" || strings.HasPrefix(typ, "response.") {
		return false, false
	}
	value, valid := payload["retryable"].(bool)
	return value, valid
}

// Quota exhaustion is a structured fact, not a message or a generic 429.
func excelQuotaExhausted(payload map[string]any) bool {
	detail := excelSafeErrorDetail(payload)
	for _, key := range []string{"type", "code"} {
		switch detail[key] {
		case "usage_limit_reached", "insufficient_quota":
			return true
		}
	}
	return false
}

// Preserve upstream permission separately when local safety forbids replay.
func excelForbidReplay(response map[string]any) {
	if _, preserved := response["upstream_retryable"].(bool); !preserved {
		if value, ok := response["retryable"].(bool); ok {
			response["upstream_retryable"] = value
		}
	}
	response["retryable"] = false
}

func excelSafeErrorDetail(payload map[string]any) map[string]any {
	root := payload
	if response, ok := root["response"].(map[string]any); ok {
		root = response
	}
	detail, nested := root["error"].(map[string]any)
	if !nested {
		detail, nested = payload["error"].(map[string]any)
	}
	if !nested {
		detail = root
		if payload["type"] == "error" {
			detail = payload
		}
	}
	code, _ := detail["code"].(string)
	kind, _ := detail["type"].(string)
	if !nested && kind == "error" {
		kind, _ = detail["error_type"].(string)
	}
	safe, known := excelPublicErrorCode(code)
	if !known {
		safe, _ = excelPublicErrorCode(kind)
	}
	redactor := (*excelErrorRedactor)(nil)
	explicitDetail := nested || payload["type"] == "error" || detail["message"] != nil || detail["code"] != nil || detail["error_type"] != nil
	for _, key := range []string{"message", "code", "param", "reason", "reason_code", "request_id", "metadata", "details"} {
		if !explicitDetail && (key == "metadata" || key == "details") {
			continue
		}
		if value, exists := detail[key]; exists {
			safe[key] = redactor.redact(value)
		}
	}
	if kind != "" {
		safe["type"] = redactor.text(kind)
	}
	if message, ok := safe["message"].(string); !ok || message == "" {
		safe["message"] = excelPublicFailureMessage
	}
	if partial, _ := root["partial"].(bool); partial {
		safe["message"] = excelPublicPartialFailureMessage
	}
	if upstream, ok := root["upstream_retryable"].(bool); ok {
		safe["upstream_retryable"] = upstream
	}
	if plan, ok := detail["plan_type"].(string); ok {
		switch plan {
		case "free", "plus", "pro", "team", "business", "enterprise", "edu", "go":
			safe["plan_type"] = plan
		}
	}
	for _, key := range []string{"resets_at", "resets_in_seconds"} {
		value := detail[key]
		if text, ok := value.(string); ok {
			if parsed, err := strconv.ParseInt(text, 10, 64); err == nil {
				value = parsed
			}
		}
		if number, ok := excelNumericValue(value); ok && number > 0 && number <= 253402300799 && math.Trunc(number) == number {
			safe[key] = int64(number)
		}
	}
	statusValue, exists := detail["status_code"]
	if !exists {
		statusValue, exists = root["status_code"]
	}
	if !exists {
		statusValue = payload["status_code"]
	}
	if status, ok := excelNumericValue(statusValue); ok && status >= 400 && status <= 599 && status == float64(int(status)) {
		safe["status_code"] = statusValue
	}
	return safe
}

// Local fallback text is used only when the upstream has no decodable error.
// Classification never grants retry permission or local repair provenance.
func excelPublicErrorCode(code string) (map[string]any, bool) {
	publicCode := code
	kind, message := "server_error", excelPublicFailureMessage
	switch code {
	case "usage_limit_reached", "insufficient_quota":
		kind, message = code, "The usage limit has been reached. Please check your plan and billing details."
	case "rate_limit_exceeded", "rate_limit_error":
		kind, message = "rate_limit_error", "Upstream rate limit exceeded, please retry later"
	case "server_is_overloaded", "server_overloaded", "overloaded_error":
		publicCode = "server_error"
		kind, message = "server_error", "The server is temporarily overloaded. Please try again later."
	case "context_length_exceeded":
		kind, message = "invalid_request_error", "The request exceeds the model context window. Please shorten the input."
	case "invalid_request_error":
		kind, message = "invalid_request_error", "Invalid request. Please check your input."
	case "invalid_prompt":
		kind = "server_error"
	case "model_not_found", "not_found_error":
		kind, message = "not_found_error", "The requested resource is unavailable."
	case "content_policy_violation", "content_filter":
		kind, message = "invalid_request_error", "The request could not be completed because of content policy."
	case "authentication_error":
		kind, message = "authentication_error", "Upstream authentication failed, please contact administrator"
	case "permission_error":
		kind, message = "permission_error", "Upstream access forbidden, please contact administrator"
	case "server_error", "upstream_error", "api_error":
		kind = code
	default:
		return map[string]any{"type": kind, "code": "server_error", "message": message}, false
	}
	return map[string]any{"type": kind, "code": publicCode, "message": message}, true
}

func excelPublicHTTPErrorDetail(status int, payload map[string]any) map[string]any {
	safe := excelSafeErrorDetail(payload)
	if safe["code"] != "server_error" || safe["type"] != "server_error" {
		return safe
	}
	var code string
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		code = "invalid_request_error"
	case http.StatusUnauthorized:
		code = "authentication_error"
	case http.StatusForbidden:
		code = "permission_error"
	case http.StatusNotFound:
		code = "not_found_error"
	case http.StatusTooManyRequests:
		code = "rate_limit_exceeded"
	default:
		return safe
	}
	root := payload
	if response, ok := payload["response"].(map[string]any); ok {
		root = response
	}
	detail, ok := root["error"].(map[string]any)
	if !ok {
		detail, ok = payload["error"].(map[string]any)
	}
	if !ok {
		detail = root
	}
	kind, _ := detail["type"].(string)
	_, hasCode := detail["code"]
	mapped, _ := excelPublicErrorCode(code)
	for key, value := range mapped {
		if key == "type" && kind != "" && kind != "error" || key == "code" && hasCode {
			continue
		}
		if key != "message" || safe["message"] == excelPublicFailureMessage {
			safe[key] = value
		}
	}
	return safe
}

// Called only at the publication boundary: policy and provenance must inspect
// the original event before this allowlisted projection is made.
func excelPublicResponseEnvelope(event map[string]any, validatedOutput ...bool) map[string]any {
	typ, _ := event["type"].(string)
	response, _ := event["response"].(map[string]any)
	if typ == "" {
		if status, _ := response["status"].(string); status == "failed" || status == "incomplete" || status == "cancelled" || status == "canceled" {
			typ = "response." + status
		} else if _, failed := event["error"].(map[string]any); failed {
			typ = "error"
		}
	}
	failure := true
	switch typ {
	case "error", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
	case "response.created", "response.in_progress", "response.completed", "response.done":
		if !excelResponseCarriesError(event) {
			return event
		}
		failure = false
	default:
		if excelResponseCarriesError(event) {
			return excelPublicDiagnosticEvent(event, len(validatedOutput) > 0 && validatedOutput[0])
		}
		return event
	}
	public := map[string]any{"type": typ}
	if sequence, ok := excelNumericValue(event["sequence_number"]); ok && sequence >= 0 && sequence == math.Trunc(sequence) {
		public["sequence_number"] = event["sequence_number"]
	}
	safe := map[string]any{}
	for _, key := range []string{"id", "model"} {
		if value, ok := response[key].(string); ok && len(value) <= 256 && openAIWSClientErrorCodePattern.MatchString(value) {
			safe[key] = value
		}
	}
	if created, ok := excelNumericValue(response["created_at"]); ok && created >= 0 && created <= 253402300799 && created == math.Trunc(created) {
		safe["created_at"] = response["created_at"]
	}
	for _, key := range []string{"retryable", "upstream_retryable", "partial"} {
		if value, ok := response[key].(bool); ok {
			safe[key] = value
		}
	}
	if output, ok := response["output"].([]any); ok {
		if len(validatedOutput) > 0 && validatedOutput[0] {
			safe["output"] = excelPublicOutputProjection(output, true)
		} else if typ == "response.incomplete" || !failure && response["error"] == nil && event["error"] == nil {
			safe["output"] = excelPublicOutputProjection(output, false)
		}
	}
	if usage, ok := response["usage"].(map[string]any); ok && excelUsagePresent(usage) {
		safe["usage"] = excelPublicUsageProjection(usage)
	}
	for _, key := range []string{"incomplete_details", "status_details"} {
		if details, ok := response[key].(map[string]any); ok {
			safe[key] = (*excelErrorRedactor)(nil).redact(details)
		}
	}
	detail := excelSafeErrorDetail(event)
	if typ == "error" {
		public["error"] = detail
	} else {
		safe["object"] = "response"
		status, _ := response["status"].(string)
		switch status {
		case "queued", "in_progress", "completed", "failed", "incomplete", "cancelled", "canceled":
			safe["status"] = status
		default:
			if failure {
				safe["status"] = strings.TrimPrefix(typ, "response.")
			}
		}
		if typ == "response.failed" || response["error"] != nil || event["error"] != nil {
			safe["error"] = detail
		} else if _, present := response["error"]; present {
			safe["error"] = nil
		}
		if _, exists := safe["output"]; !exists {
			safe["output"] = []any{}
		}
	}
	if len(safe) > 0 {
		public["response"] = safe
	}
	responseError, _ := response["error"].(map[string]any)
	eventError, _ := event["error"].(map[string]any)
	if headers := excelSafeRetryHeaders(event, response, responseError, eventError); len(headers) > 0 {
		values := map[string]any{}
		for key := range headers {
			values[key] = headers.Get(key)
		}
		safe["headers"] = values
		public["response"] = safe
	}
	return public
}

func excelResponseCarriesError(event map[string]any) bool {
	return excelCarriesError(event)
}

func excelCarriesError(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		if value["error"] != nil || value["status_details"] != nil {
			return true
		}
		for _, key := range []string{"response", "item", "part", "output", "content", "summary", "annotation", "annotations", "action", "sources"} {
			if excelCarriesError(value[key]) {
				return true
			}
		}
	case []any:
		for _, item := range value {
			if excelCarriesError(item) {
				return true
			}
		}
	}
	return false
}

func excelPublicDiagnosticEvent(event map[string]any, validatedTools bool) map[string]any {
	public := map[string]any{"type": event["type"]}
	for _, key := range []string{"sequence_number", "output_index", "content_index", "summary_index", "annotation_index"} {
		if value, ok := excelNumericValue(event[key]); ok && value >= 0 && value == math.Trunc(value) {
			public[key] = event[key]
		}
	}
	for _, key := range []string{"item_id", "call_id", "response_id"} {
		if value, ok := event[key].(string); ok && len(value) <= 256 && openAIWSClientErrorCodePattern.MatchString(value) {
			public[key] = value
		}
	}
	typ, _ := event["type"].(string)
	field := ""
	switch typ {
	case "response.output_text.delta", "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.refusal.delta":
		field = "delta"
	case "response.output_text.done", "response.reasoning_summary_text.done", "response.reasoning_text.done":
		field = "text"
	case "response.refusal.done":
		field = "refusal"
	case "response.output_text.annotation.added":
		if annotation, ok := event["annotation"].(map[string]any); ok {
			if projected := excelPublicAnnotations([]any{annotation}); len(projected) == 1 {
				public["annotation"] = projected[0]
			}
		}
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		if validatedTools {
			field = "delta"
		}
	case "response.function_call_arguments.done":
		if validatedTools {
			field = "arguments"
		}
	case "response.custom_tool_call_input.done":
		if validatedTools {
			field = "input"
		}
	case "response.output_item.added", "response.output_item.done":
		if item, ok := event["item"].(map[string]any); ok {
			if projected := excelPublicOutputProjection([]any{item}, validatedTools); len(projected) == 1 {
				public["item"] = projected[0]
			}
		}
	case "response.content_part.added", "response.content_part.done", "response.reasoning_summary_part.added", "response.reasoning_summary_part.done":
		if part, ok := event["part"].(map[string]any); ok {
			if projected := excelPublicTextPart(part); projected != nil {
				public["part"] = projected
			}
		}
	}
	if field != "" {
		if value, ok := event[field].(string); ok {
			public[field] = value
		}
	}
	if event["error"] != nil {
		public["error"] = excelSafeErrorDetail(event)
	}
	return public
}

func excelPublicTextPart(part map[string]any) map[string]any {
	kind, _ := part["type"].(string)
	if kind != "output_text" && kind != "summary_text" && kind != "reasoning_text" && kind != "refusal" {
		return nil
	}
	field := "text"
	if kind == "refusal" {
		field = "refusal"
	}
	if text, ok := part[field].(string); ok {
		public := map[string]any{"type": kind, field: text}
		if annotations, ok := part["annotations"].([]any); ok && kind == "output_text" {
			public["annotations"] = excelPublicAnnotations(annotations)
		}
		return public
	}
	return nil
}

func excelPublicAnnotations(annotations []any) []any {
	safe := make([]any, 0, len(annotations))
	for _, raw := range annotations {
		annotation, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		kind, _ := annotation["type"].(string)
		public := map[string]any{"type": kind}
		switch kind {
		case "url_citation":
			rawURL, _ := annotation["url"].(string)
			if publicURL := rawURL; publicURL != "" {
				public["url"] = publicURL
			} else {
				continue
			}
			if title, ok := annotation["title"].(string); ok {
				public["title"] = title
			}
		case "file_citation", "file_path", "container_file_citation":
			for _, key := range []string{"file_id", "container_id"} {
				if value, ok := annotation[key].(string); ok && len(value) <= 256 && openAIWSClientErrorCodePattern.MatchString(value) {
					public[key] = value
				}
			}
			if filename, ok := annotation["filename"].(string); ok {
				public["filename"] = filename
			}
		default:
			continue
		}
		for _, key := range []string{"index", "start_index", "end_index"} {
			if value, ok := excelNumericValue(annotation[key]); ok && value >= 0 && value == math.Trunc(value) {
				public[key] = annotation[key]
			}
		}
		safe = append(safe, public)
	}
	return safe
}

func excelPublicWebSearch(item map[string]any) map[string]any {
	public := map[string]any{"type": "web_search_call"}
	if id, ok := item["id"].(string); ok && len(id) <= 256 && openAIWSClientErrorCodePattern.MatchString(id) {
		public["id"] = id
	}
	if status, _ := item["status"].(string); status == "in_progress" || status == "completed" || status == "searching" || status == "failed" {
		public["status"] = status
	}
	action, _ := item["action"].(map[string]any)
	kind, _ := action["type"].(string)
	if kind != "search" && kind != "open_page" && kind != "find_in_page" {
		return public
	}
	safe := map[string]any{"type": kind}
	if kind == "search" {
		if query, ok := action["query"].(string); ok {
			safe["query"] = query
		}
		if queries, ok := action["queries"].([]any); ok {
			values := make([]any, 0, len(queries))
			for _, query := range queries {
				if text, ok := query.(string); ok {
					values = append(values, text)
				}
			}
			safe["queries"] = values
		}
		if sources, ok := action["sources"].([]any); ok {
			values := make([]any, 0, len(sources))
			for _, raw := range sources {
				source, ok := raw.(map[string]any)
				if !ok || source["type"] != "url" {
					continue
				}
				rawURL, _ := source["url"].(string)
				if publicURL := rawURL; publicURL != "" {
					values = append(values, map[string]any{"type": "url", "url": publicURL})
				}
			}
			safe["sources"] = values
		}
	} else {
		rawURL, _ := action["url"].(string)
		if publicURL := rawURL; publicURL != "" {
			safe["url"] = publicURL
		}
		if kind == "find_in_page" {
			if pattern, ok := action["pattern"].(string); ok {
				safe["pattern"] = pattern
			}
		}
	}
	public["action"] = safe
	return public
}

// Ordinary text always uses the public content structure. Only locally validated
// client calls may retain tool arguments; arbitrary metadata/errors never pass.
func excelPublicOutputProjection(output []any, validatedTools bool) []any {
	safe := make([]any, 0, len(output))
	for _, raw := range output {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := item["type"].(string)
		if validatedTools && typ == "web_search_call" {
			safe = append(safe, excelPublicWebSearch(item))
			continue
		}
		if validatedTools && (typ == "function_call" || typ == "custom_tool_call") {
			projected := map[string]any{"type": typ}
			for _, key := range []string{"id", "call_id", "name", "namespace", "arguments", "input"} {
				if value, ok := item[key].(string); ok {
					projected[key] = value
				}
			}
			if status, _ := item["status"].(string); status == "in_progress" || status == "completed" || status == "incomplete" {
				projected["status"] = status
			}
			safe = append(safe, projected)
			continue
		}
		if typ != "message" && typ != "reasoning" {
			continue
		}
		projected := map[string]any{"type": typ}
		if id, ok := item["id"].(string); ok && len(id) <= 256 && openAIWSClientErrorCodePattern.MatchString(id) {
			projected["id"] = id
		}
		if status, _ := item["status"].(string); status == "in_progress" || status == "completed" || status == "incomplete" {
			projected["status"] = status
		}
		if typ == "message" {
			projected["role"] = "assistant"
		}
		for _, key := range []string{"content", "summary"} {
			parts, _ := item[key].([]any)
			var content []any
			for _, rawPart := range parts {
				part, ok := rawPart.(map[string]any)
				if !ok {
					continue
				}
				if projected := excelPublicTextPart(part); projected != nil {
					content = append(content, projected)
				}
			}
			if len(content) > 0 {
				projected[key] = content
			}
		}
		safe = append(safe, projected)
	}
	return safe
}

func excelPublicUsageProjection(usage map[string]any) map[string]any {
	safe := map[string]any{}
	for _, key := range []string{"input_tokens", "output_tokens", "total_tokens"} {
		if _, err := excelExactUsageInteger(usage[key]); err == nil {
			safe[key] = usage[key]
		}
	}
	for _, key := range []string{"input_tokens_details", "output_tokens_details"} {
		details, _ := usage[key].(map[string]any)
		projected := map[string]any{}
		for _, counter := range []string{"cached_tokens", "cache_write_tokens", "reasoning_tokens", "text_tokens", "audio_tokens", "image_tokens", "accepted_prediction_tokens", "rejected_prediction_tokens"} {
			if _, err := excelExactUsageInteger(details[counter]); err == nil {
				projected[counter] = details[counter]
			}
		}
		if cached, ok := details["cached_tokens_details"].(map[string]any); ok {
			if _, err := excelExactUsageInteger(cached["image_tokens"]); err == nil {
				projected["cached_tokens_details"] = map[string]any{"image_tokens": cached["image_tokens"]}
			}
		}
		if len(projected) > 0 {
			safe[key] = projected
		}
	}
	if estimated, ok := usage["proxy_computed"].(bool); ok {
		safe["proxy_computed"] = estimated
	}
	return safe
}

// Both Excel transports have projected error envelopes before the shared writer;
// retained output here is already validated or stripped at that source boundary.
func excelPreserveFailureFields(original, sanitized []byte, declared ...[]any) []byte {
	var payload map[string]any
	if decodeExcelRequestJSON(original, &payload) != nil {
		return sanitized
	}
	public := excelPublicResponseEnvelope(payload, true)
	if len(declared) > 0 {
		// The source boundary has already restored and redacted this request
		// catalog. Restoring the original request again would undo redaction.
		response, _ := payload["response"].(map[string]any)
		if tools, exists := response["tools"].([]any); exists {
			if projected, ok := public["response"].(map[string]any); ok {
				projected["tools"] = cloneExcelTools(tools)
			}
		}
	}
	if encoded, err := json.Marshal(public); err == nil {
		return encoded
	}
	return sanitized
}

func excelSafeRetryHeaders(objects ...map[string]any) http.Header {
	result := http.Header{}
	connection := map[string]bool{}
	for _, object := range objects {
		headers, _ := object["headers"].(map[string]any)
		for key, raw := range headers {
			if strings.EqualFold(key, "Connection") {
				if value, ok := raw.(string); ok {
					for _, name := range strings.Split(value, ",") {
						connection[strings.ToLower(strings.TrimSpace(name))] = true
					}
				}
			}
		}
	}
	for _, object := range objects {
		headers, _ := object["headers"].(map[string]any)
		for key, raw := range headers {
			name := strings.ToLower(key)
			if connection[name] {
				continue
			}
			switch name {
			case "x-request-id", "request-id", "openai-request-id", "x-amzn-requestid":
				if value, ok := raw.(string); ok && len(value) > 0 && len(value) <= 256 && httpguts.ValidHeaderFieldValue(value) {
					result.Set(key, (*excelErrorRedactor)(nil).text(value))
				}
				continue
			case "retry-after", "retry-after-ms",
				"x-ratelimit-limit-requests", "x-ratelimit-remaining-requests", "x-ratelimit-reset-requests",
				"x-ratelimit-limit-tokens", "x-ratelimit-remaining-tokens", "x-ratelimit-reset-tokens":
			default:
				continue
			}
			value, ok := raw.(string)
			if !ok || len(value) == 0 || len(value) > 128 || !httpguts.ValidHeaderFieldValue(value) {
				continue
			}
			number, numberErr := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
			valid := numberErr == nil && number <= 253402300799
			if name == "retry-after-ms" {
				milliseconds, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				valid = err == nil && !math.IsNaN(milliseconds) && !math.IsInf(milliseconds, 0) && milliseconds >= 0 && milliseconds < float64(1<<63)/float64(time.Millisecond)
			}
			if !valid && strings.HasPrefix(name, "x-ratelimit-reset-") {
				duration, err := time.ParseDuration(value)
				valid = err == nil && duration >= 0
			}
			if !valid && name == "retry-after" {
				_, err := http.ParseTime(value)
				valid = err == nil
			}
			if valid {
				result.Set(key, value)
			}
		}
	}
	return result
}
