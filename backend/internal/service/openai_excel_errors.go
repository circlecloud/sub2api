package service

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// Local provenance is represented by a Go type, never inferred from public codes.
type excelToolValidationError struct{ reason, code, kind, message string }

func (e excelToolValidationError) Error() string { return e.message + " (" + e.reason + ")" }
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


