package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNormalizeOpenAISiwcRequestNativeAndInternalParameters(t *testing.T) {
	for _, field := range siwcUnsupportedFields {
		t.Run(field, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{"model": "visible", "input": "hello", field: 42})
			_, err := NormalizeOpenAISiwcRequest(raw, OpenAISiwcResponsesRequest)
			var parameter *OpenAISiwcProtocolError
			require.ErrorAs(t, err, &parameter)
			require.Equal(t, field, parameter.Param)
			require.Equal(t, 400, parameter.StatusCode)
			out, err := NormalizeOpenAISiwcRequest(raw, OpenAISiwcInternalRequest)
			require.NoError(t, err)
			require.False(t, gjson.GetBytes(out, field).Exists())
			require.True(t, gjson.GetBytes(out, "stream").Bool())
			require.False(t, gjson.GetBytes(out, "store").Bool())
			require.True(t, gjson.GetBytes(out, "input").IsArray())
		})
	}
	out, err := NormalizeOpenAISiwcRequest([]byte(`{"model":"visible","stream":false,"store":false,"input":[{"role":"system","content":"be brief"},{"role":"user","content":"hello"}]}`), OpenAISiwcResponsesRequest)
	require.NoError(t, err)
	require.Equal(t, "developer", gjson.GetBytes(out, "input.0.role").String())
	require.True(t, gjson.GetBytes(out, "stream").Bool())
	_, err = NormalizeOpenAISiwcRequest([]byte(`{"model":"visible","input":[],"store":true}`), OpenAISiwcResponsesRequest)
	require.Error(t, err)
	for _, mode := range []OpenAISiwcRequestMode{OpenAISiwcResponsesRequest, OpenAISiwcInternalRequest, OpenAISiwcMessagesRequest} {
		_, err := NormalizeOpenAISiwcRequest([]byte(`{"model":"visible","input":[],"previous_response_id":"resp_other"}`), mode)
		require.Error(t, err)
		var parameter *OpenAISiwcProtocolError
		require.ErrorAs(t, err, &parameter)
		require.Equal(t, "previous_response_id", parameter.Param)
	}
	out, err = NormalizeOpenAISiwcRequest([]byte(`{"model":"visible","input":[],"previous_response_id":"resp_same_connection"}`), OpenAISiwcWebSocketRequest)
	require.NoError(t, err)
	require.Equal(t, "resp_same_connection", gjson.GetBytes(out, "previous_response_id").String())
}

func TestNormalizeOpenAISiwcToolsAndHistoryAreReversible(t *testing.T) {
	raw := []byte(`{"model":"visible","input":[{"type":"function_call","call_id":"call_exact","namespace":"team","name":"send","arguments":"{\"x\":1}"},{"type":"function_call_output","call_id":"call_exact","output":"result"},{"type":"custom_tool_call","call_id":"custom_exact","name":"patch","input":"patch contents"},{"type":"custom_tool_call_output","call_id":"custom_exact","output":"applied"}],"tools":[{"type":"namespace","name":"team","tools":[{"type":"function","name":"send","parameters":{"type":"object"}}]},{"type":"custom","name":"patch","format":{"type":"text"}},{"type":"function","name":"plain","parameters":{"type":"object"}}],"tool_choice":{"type":"function","namespace":"team","name":"send"}}`)
	out, err := NormalizeOpenAISiwcRequest(raw, OpenAISiwcResponsesRequest)
	require.NoError(t, err)
	require.Equal(t, "namespace", gjson.GetBytes(out, "tools.0.type").String())
	require.Equal(t, "additional_tools", gjson.GetBytes(out, "input.0.type").String())
	require.Equal(t, "custom", gjson.GetBytes(out, "input.0.tools.0.type").String())
	require.Equal(t, "patch", gjson.GetBytes(out, "input.0.tools.0.name").String())
	require.Equal(t, "call_exact", gjson.GetBytes(out, "input.1.call_id").String())
	require.Equal(t, "team", gjson.GetBytes(out, "input.1.namespace").String())
	require.Equal(t, "custom_exact", gjson.GetBytes(out, "input.4.call_id").String())
	require.Equal(t, "team", gjson.GetBytes(out, "tool_choice.namespace").String())
	second, err := NormalizeOpenAISiwcRequest(out, OpenAISiwcResponsesRequest)
	require.NoError(t, err)
	require.JSONEq(t, string(out), string(second), "final normalization is idempotent")
	for _, raw := range []string{
		`{"input":[],"tools":[{"type":"function","name":"same"},{"type":"custom","name":"same"}]}`,
		`{"input":[],"tools":[{"type":"namespace","name":"a","tools":[{"type":"function","name":"same"}]},{"type":"namespace","name":"b","tools":[{"type":"function","name":"same"}]}],"tool_choice":{"type":"function","name":"same"}}`,
		`{"input":[{"type":"function_call_output","output":"missing id"}]}`,
	} {
		_, err := NormalizeOpenAISiwcRequest([]byte(raw), OpenAISiwcResponsesRequest)
		require.Error(t, err)
	}
}

func TestNormalizeOpenAISiwcAllowsImageAndFileInputsRejectsHostedCapabilities(t *testing.T) {
	out, err := NormalizeOpenAISiwcRequest([]byte(`{"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,c3ludGhldGlj"},{"type":"input_file","filename":"example.txt","file_data":"data:text/plain;base64,aGk="}]}],"tools":[{"type":"web_search"}]}`), OpenAISiwcResponsesRequest)
	require.NoError(t, err)
	require.Equal(t, "input_image", gjson.GetBytes(out, "input.0.content.0.type").String())
	require.Equal(t, "example.txt", gjson.GetBytes(out, "input.0.content.1.filename").String())
	for _, typ := range []string{"image_generation", "file_search", "code_interpreter", "computer", "computer_use_preview", "mcp", "tool_search", "programmatic_tool_calling", "audio", "video"} {
		t.Run(typ, func(t *testing.T) {
			_, err := NormalizeOpenAISiwcRequest([]byte(fmt.Sprintf(`{"input":[],"tools":[{"type":%q}]}`, typ)), OpenAISiwcResponsesRequest)
			require.Error(t, err)
		})
	}
	for _, typ := range []string{"input_audio", "input_video", "audio", "video"} {
		_, err := NormalizeOpenAISiwcRequest([]byte(fmt.Sprintf(`{"input":[{"role":"user","content":[{"type":%q}]}]}`, typ)), OpenAISiwcResponsesRequest)
		require.Error(t, err)
	}
}

func TestNormalizeOpenAISiwcToolChoiceCapabilities(t *testing.T) {
	for _, choice := range []string{`{"type":"file_search"}`, `{"type":"image_generation"}`, `{"type":"tool_search"}`, `{"type":"mcp"}`, `{"type":"allowed_tools","tools":[{"type":"function","name":"ok"},{"type":"code_interpreter"}]}`} {
		_, err := NormalizeOpenAISiwcRequest([]byte(`{"input":[],"tool_choice":`+choice+`}`), OpenAISiwcResponsesRequest)
		var failure *OpenAISiwcProtocolError
		require.ErrorAs(t, err, &failure)
		require.True(t, strings.HasPrefix(failure.Param, "tool_choice"))
	}
	for _, choice := range []string{`"auto"`, `"none"`, `"required"`, `{"type":"function","name":"send"}`, `{"type":"custom","name":"patch"}`, `{"type":"web_search"}`, `{"type":"namespace","name":"team"}`, `{"type":"allowed_tools","mode":"auto","tools":[{"type":"function","name":"send"},{"type":"web_search"}]}`} {
		_, err := NormalizeOpenAISiwcRequest([]byte(`{"input":[],"tool_choice":`+choice+`}`), OpenAISiwcResponsesRequest)
		require.NoError(t, err)
	}
}

func TestOpenAISiwcSSERequiresBlankLineAndStopsAtEveryFailureTerminal(t *testing.T) {
	completed := `{"type":"response.completed","response":{"status":"completed","output":[]}}`
	for _, suffix := range []string{"", "\n", "\n\n"} {
		_, err := ReadOpenAISiwcSSE(context.Background(), strings.NewReader("data: "+completed+suffix), 4096, nil)
		if suffix == "\n\n" {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
	}
	for _, typ := range []string{"response.error", "response.cancelled", "response.failed", "response.incomplete", "error"} {
		failure := fmt.Sprintf(`{"type":%q,"error":{"code":"subscription_sharing_usage_limit_exceeded"},"response":{"id":"resp_failed","status":"failed","usage":{"input_tokens":12,"output_tokens":7}}}`, typ)
		for _, tail := range []string{"", "data: " + completed + "\n\n"} {
			payload, err := ReadOpenAISiwcSSE(context.Background(), strings.NewReader("data: "+failure+"\n\n"+tail), 4096, nil)
			require.Error(t, err)
			require.JSONEq(t, failure, string(payload))
			var typed *OpenAISiwcProtocolError
			require.ErrorAs(t, err, &typed)
			require.Equal(t, 429, typed.StatusCode)
			require.NotNil(t, typed.Usage)
			require.Equal(t, 12, typed.Usage.InputTokens)
			require.Equal(t, 7, typed.Usage.OutputTokens)
		}
	}
}

func TestParseOpenAISiwcErrorHTTPStatusIsAuthoritative(t *testing.T) {
	for _, test := range []struct{ httpStatus, bodyStatus int }{{503, 429}, {429, 503}} {
		failure := ParseOpenAISiwcError(test.httpStatus, []byte(fmt.Sprintf(`{"error":{"status_code":%d,"code":"arbitrary_code","param":"tools"}}`, test.bodyStatus)), nil)
		require.Equal(t, test.httpStatus, failure.StatusCode)
		require.Equal(t, "arbitrary_code", failure.Code)
		require.Equal(t, test.httpStatus == 503, failure.Retryable)
	}
	failure := ParseOpenAISiwcError(0, []byte(`{"error":{"status_code":429,"code":"arbitrary_code"}}`), nil)
	require.Equal(t, 429, failure.StatusCode)
	failure = ParseOpenAISiwcError(503, []byte(`{"error":{"code":"chatpass_v2_scope_not_authorized","status_code":403}}`), nil)
	require.Equal(t, 503, failure.StatusCode)
	require.False(t, failure.Retryable, "authorization failures cannot be retried because of an outer 503")
}

func TestParseOpenAISiwcEligibilityErrorNeutralDiagnostic(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
		want   int
	}{
		{"direct_code", 403, `{"error":{"code":"subscription_sharing_user_not_eligible","param":"private_diagnostic","message":"private upstream diagnostic"}}`, 403},
		{"direct_type", 403, `{"error":{"type":"subscription_sharing_user_not_eligible","message":"private upstream diagnostic"}}`, 403},
		{"wrapped_code", 502, `{"error":{"type":"upstream_error","param":"private_diagnostic","message":"private wrapper diagnostic","upstream_error":{"code":"subscription_sharing_user_not_eligible","message":"private upstream diagnostic"}}}`, 502},
		{"wrapped_type", 502, `{"error":{"upstream_error":{"type":"subscription_sharing_user_not_eligible","message":"private upstream diagnostic"}}}`, 502},
		{"legacy", 403, `{"error":{"message":"User is not eligible for subscription sharing."}}`, 403},
		{"legacy_case_and_whitespace", 403, `{"error":{"message":"  USER IS NOT ELIGIBLE FOR SUBSCRIPTION SHARING.\n"}}`, 403},
		{"http_status_wins", 502, `{"error":{"status_code":403,"upstream_error":{"code":"subscription_sharing_user_not_eligible"}}}`, 502},
		{"outer_503_code", 503, `{"error":{"code":"subscription_sharing_user_not_eligible","status_code":403}}`, 503},
		{"outer_503_type", 503, `{"error":{"type":"subscription_sharing_user_not_eligible","status_code":403}}`, 503},
		{"outer_503_wrapper", 503, `{"error":{"upstream_error":{"type":"subscription_sharing_user_not_eligible"}}}`, 503},
		{"sse_response_error", 0, `{"type":"response.failed","response":{"error":{"type":"subscription_sharing_user_not_eligible","message":"private upstream diagnostic"}}}`, 403},
		{"ws_error_frame", 0, `{"type":"error","error":{"type":"subscription_sharing_user_not_eligible","message":"private upstream diagnostic"}}`, 403},
		{"ws_flat_error_frame", 0, `{"type":"error","code":"subscription_sharing_user_not_eligible","message":"private upstream diagnostic"}`, 403},
		{"ws_wrapped_error_frame", 0, `{"type":"error","status":502,"error":{"upstream_error":{"code":"subscription_sharing_user_not_eligible"}}}`, 502},
	} {
		t.Run(test.name, func(t *testing.T) {
			failure := ParseOpenAISiwcError(test.status, []byte(test.body), nil)
			require.Equal(t, test.want, failure.StatusCode)
			require.Equal(t, "subscription_sharing_user_not_eligible", failure.Code)
			require.Equal(t, "upstream_error", failure.Type)
			require.Empty(t, failure.Param)
			require.Equal(t, "ChatGPT plan usage is unavailable for the selected user, workspace, or policy. Review SIWC eligibility before trying again.", failure.Message)
			require.False(t, failure.Retryable)
			var eligibility *OpenAISiwcEligibilityError
			require.ErrorAs(t, fmt.Errorf("wrapped: %w", failure), &eligibility)
			require.True(t, IsOpenAISiwcEligibilityError(fmt.Errorf("wrapped: %w", failure)))
			public := string(siwcErrorJSON(failure))
			require.NotContains(t, public, "private")
			require.NotContains(t, public, "upstream_error\":{")
		})
	}
}

func TestParseOpenAISiwcEligibilityErrorRejectsUnrelatedPayloads(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
	}{
		{"ordinary_403", 403, `{"error":{"message":"Forbidden"}}`},
		{"ordinary_502", 502, `{"error":{"message":"Upstream access denied"}}`},
		{"unknown_code", 403, `{"error":{"code":"subscription_sharing_user_not_eligible_suffix"}}`},
		{"unknown_type", 502, `{"error":{"upstream_error":{"type":"subscription_sharing_unknown_error"}}}`},
		{"quoted_code", 403, `{"error":{"message":"unrelated quoted subscription_sharing_user_not_eligible text"}}`},
		{"legacy_prefix", 403, `{"error":{"message":"Error: User is not eligible for subscription sharing."}}`},
		{"legacy_suffix", 403, `{"error":{"message":"User is not eligible for subscription sharing. Please retry."}}`},
		{"legacy_wrapped", 502, `{"error":{"upstream_error":{"message":"User is not eligible for subscription sharing."}}}`},
		{"legacy_502", 502, `{"error":{"message":"User is not eligible for subscription sharing."}}`},
		{"legacy_detail", 403, `{"detail":"User is not eligible for subscription sharing."}`},
		{"html", 403, `<html>subscription_sharing_user_not_eligible User is not eligible for subscription sharing.</html>`},
		{"echoed_input", 403, `{"input":{"error":{"code":"subscription_sharing_user_not_eligible"}}}`},
		{"root_user_fields", 403, `{"code":"subscription_sharing_user_not_eligible","message":"User is not eligible for subscription sharing."}`},
		{"not_an_error_event", 403, `{"type":"response.output_text.delta","code":"subscription_sharing_user_not_eligible"}`},
		{"string_error", 403, `{"error":"subscription_sharing_user_not_eligible"}`},
		{"string_wrapper", 502, `{"error":{"upstream_error":"subscription_sharing_user_not_eligible"}}`},
		{"arbitrary_nested_error", 502, `{"error":{"data":{"code":"subscription_sharing_user_not_eligible"}}}`},
		{"numeric_code", 403, `{"error":{"code":123}}`},
		{"invalid_json", 403, `{"error":{"code":"subscription_sharing_user_not_eligible"}} broken`},
		{"wrong_status_400", 400, `{"error":{"code":"subscription_sharing_user_not_eligible"}}`},
		{"wrong_status_401", 401, `{"error":{"code":"subscription_sharing_user_not_eligible"}}`},
		{"quota_status", 429, `{"error":{"code":"subscription_sharing_usage_limit_exceeded"}}`},
		{"transient_status", 503, `{"error":{"code":"subscription_sharing_usage_unavailable"}}`},
		{"transient_type_only", 503, `{"error":{"type":"unknown_error","message":"ordinary diagnostic"}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			failure := ParseOpenAISiwcError(test.status, []byte(test.body), nil)
			require.False(t, IsOpenAISiwcEligibilityError(fmt.Errorf("wrapped: %w", failure)))
			require.Equal(t, test.status, failure.StatusCode)
			require.Equal(t, test.status == 503, failure.Retryable)
			require.Nil(t, errors.Unwrap(failure))
		})
	}
	require.False(t, IsOpenAISiwcEligibilityError(nil))
	require.False(t, IsOpenAISiwcEligibilityError(errors.New(siwcNotEligibleCode)))
}

func TestParseOpenAISiwcEligibilityErrorPreservesUsageAndIdentity(t *testing.T) {
	body := `{"type":"response.failed","request_id":"req_payload","error":{"upstream_error":{"code":"subscription_sharing_user_not_eligible","message":"private diagnostic"}},"response":{"id":"resp_failed","status":"failed","usage":{"input_tokens":12,"output_tokens":7,"input_tokens_details":{"cached_tokens":3}}}}`
	for _, requestID := range []string{"", "req_http"} {
		t.Run(requestID, func(t *testing.T) {
			failure := ParseOpenAISiwcError(502, []byte(body), http.Header{"X-Request-Id": {requestID}})
			require.Equal(t, "subscription_sharing_user_not_eligible", failure.Code)
			require.NotNil(t, failure.Usage)
			require.Equal(t, 12, failure.Usage.InputTokens)
			require.Equal(t, 7, failure.Usage.OutputTokens)
			require.Equal(t, 3, failure.Usage.CacheReadInputTokens)
			require.Equal(t, "resp_failed", failure.ResponseID)
			if requestID == "" {
				requestID = "req_payload"
			}
			require.Equal(t, requestID, failure.RequestID)
		})
	}
	terminal, err := ReadOpenAISiwcSSE(context.Background(), strings.NewReader("data: "+body+"\n\n"), 4096, nil)
	var failure *OpenAISiwcProtocolError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "subscription_sharing_user_not_eligible", failure.Code)
	require.Equal(t, "resp_failed", failure.ResponseID)
	require.Equal(t, 12, failure.Usage.InputTokens)
	require.JSONEq(t, body, string(terminal))
	flat := ParseOpenAISiwcError(0, []byte(`{"type":"error","code":"subscription_sharing_user_not_eligible","request_id":"req_ws","response_id":"resp_ws","usage":{"input_tokens":4,"output_tokens":2}}`), nil)
	require.True(t, IsOpenAISiwcEligibilityError(flat))
	require.Equal(t, "resp_ws", flat.ResponseID)
	require.Equal(t, "req_ws", flat.RequestID)
	require.Equal(t, 4, flat.Usage.InputTokens)
	require.Equal(t, 2, flat.Usage.OutputTokens)
}

func TestBuildOpenAISiwcHeadersHasOnlyPublicCredentialsAndValidatedTrace(t *testing.T) {
	inbound := http.Header{}
	for _, name := range []string{"Authorization", "Cookie", "Chatgpt-Account-Id", "OpenAI-Organization", "OpenAI-Project", "Session-Id", "session_id", "conversation_id", "X-Codex-Turn-State", "Originator", "OpenAI-Beta", "User-Agent", "X-Codex-Beta-Features"} {
		inbound.Set(name, "private-value")
	}
	inbound.Set("X-Client-Request-Id", "trace.valid-1")
	headers, err := BuildOpenAISiwcHeaders("synthetic-token", inbound)
	require.NoError(t, err)
	require.Len(t, headers, 4)
	require.Equal(t, "Bearer synthetic-token", headers.Get("Authorization"))
	require.Equal(t, "trace.valid-1", headers.Get("X-Client-Request-Id"))
	require.Equal(t, "application/json", headers.Get("Content-Type"))
	require.Equal(t, "text/event-stream", headers.Get("Accept"))
	for _, trace := range []string{"bad trace", "bad\r\ntrace", strings.Repeat("x", 129)} {
		inbound.Set("X-Client-Request-Id", trace)
		headers, err := BuildOpenAISiwcHeaders("synthetic-token", inbound)
		require.NoError(t, err)
		require.Empty(t, headers.Get("X-Client-Request-Id"))
	}
	_, err = BuildOpenAISiwcHeaders("bad\ncredential", nil)
	require.Error(t, err)
}

func TestReadOpenAISiwcSSEStrictTerminalAndMultilineFrames(t *testing.T) {
	completed := `{"type":"response.completed","response":{"id":"resp_ok","status":"completed","output":[{"type":"function_call","call_id":"call_tool","name":"go","arguments":"{}"}],"usage":{"input_tokens":9,"output_tokens":2}}}`
	for _, body := range []string{
		"data: " + completed + "\n\n",
		"event: response.completed\r\ndata: {\"type\":\"response.completed\",\r\ndata: \"response\":{\"status\":\"completed\",\"output\":[]}}\r\n\r\n",
	} {
		payload, err := ReadOpenAISiwcSSE(context.Background(), strings.NewReader(body), 4096, nil)
		require.NoError(t, err)
		require.Equal(t, "completed", gjson.GetBytes(payload, "response.status").String())
	}
	for _, body := range []string{
		"", "data: [DONE]\n\n", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n",
		"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"incomplete\"}}\n\n",
		"data: {\"type\":\"response.done\",\"response\":{\"status\":\"completed\"}}\n\n",
		"data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\"}}\n\n",
		"data: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\"}}\n\n",
		"data: {invalid}\n\n", "event: response.failed\ndata: " + completed + "\n\n",
	} {
		_, err := ReadOpenAISiwcSSE(context.Background(), strings.NewReader(body), 4096, nil)
		require.Error(t, err, "%q", body)
	}
	_, err := ReadOpenAISiwcSSE(context.Background(), strings.NewReader("data: "+completed+"\n\n"), 32, nil)
	require.Error(t, err)
}

func TestOpenAISiwcSSEErrorsKeepClassification(t *testing.T) {
	for _, test := range []struct {
		code   string
		status int
		retry  bool
	}{
		{"subscription_sharing_usage_limit_exceeded", 429, false}, {"subscription_sharing_usage_unavailable", 503, true}, {"subscription_sharing_user_unavailable", 503, true}, {"subscription_sharing_user_not_eligible", 403, false}, {"chatpass_v2_scope_not_authorized", 403, false}, {"subscription_sharing_unsupported_capability", 400, false}, {"subscription_sharing_invalid_user", 401, false},
	} {
		for _, typ := range []string{"error", "response.failed"} {
			body := fmt.Sprintf("data: {\"type\":%q,\"error\":{\"code\":%q,\"param\":\"tools[0].type\",\"message\":\"safe diagnostic\"},\"request_id\":\"req_safe\"}\n\n", typ, test.code)
			_, err := ReadOpenAISiwcSSE(context.Background(), strings.NewReader(body), 4096, nil)
			var failure *OpenAISiwcProtocolError
			require.ErrorAs(t, err, &failure)
			require.Equal(t, test.status, failure.StatusCode)
			require.Equal(t, test.code, failure.Code)
			if test.code == "subscription_sharing_user_not_eligible" {
				require.Empty(t, failure.Param)
			} else {
				require.Equal(t, "tools[0].type", failure.Param)
			}
			require.Equal(t, "req_safe", failure.RequestID)
			require.Equal(t, test.retry, failure.Retryable)
		}
	}
	err := ParseOpenAISiwcError(503, []byte(`{"detail":"subscription_sharing_invalid_user"}`), http.Header{"X-Request-Id": {"req_http"}})
	require.Empty(t, err.Code, "detail is not a stable error code")
	require.Equal(t, 503, err.StatusCode)
	require.Equal(t, "req_http", err.RequestID)
	for _, typ := range []string{"", "text/event-stream", "text/event-stream; charset=utf-8"} {
		require.NoError(t, ValidateOpenAISiwcSSEContentType(http.Header{"Content-Type": {typ}}))
	}
	for _, typ := range []string{"application/json", "text/html", "application/event-stream", "text/event-stream-invalid"} {
		require.Error(t, ValidateOpenAISiwcSSEContentType(http.Header{"Content-Type": {typ}}))
	}
}

func TestOpenAISiwcErrorDiagnosticRedactsSecrets(t *testing.T) {
	failure := ParseOpenAISiwcError(403, []byte(`{"error":{"code":"chatpass_v2_scope_not_authorized","message":"Authorization: Bearer synthetic-bearer-secret; access_token=synthetic-query-secret; refresh_token=synthetic-refresh-secret"}}`), nil)
	require.NotContains(t, failure.Message, "synthetic-bearer-secret")
	require.NotContains(t, failure.Message, "synthetic-query-secret")
	require.NotContains(t, failure.Message, "synthetic-refresh-secret")
	require.Equal(t, "chatpass_v2_scope_not_authorized", failure.Code)
}

func TestReadOpenAISiwcSSECancellationClosesUpstream(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := ReadOpenAISiwcSSE(ctx, reader, 4096, nil)
	require.ErrorIs(t, err, context.Canceled)
}

func TestOpenAISiwcIgnoredParameterNamesAndFailoverFamily(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	MarkOpenAISiwcRequest(c, OpenAISiwcChatRequest, []byte(`{"max_tokens":123456,"temperature":0.987654,"model":"visible"}`))
	require.Equal(t, "max_tokens, temperature", c.Writer.Header().Get("X-Sub2api-Ignored-Parameters"))
	names, ok := c.Get("openai_siwc_ignored_parameters")
	require.True(t, ok)
	require.Equal(t, []string{"max_tokens", "temperature"}, names)
	require.True(t, OpenAISiwcRequestSelected(c))
	require.False(t, OpenAISiwcFailoverAllowed(c, &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}))
	require.False(t, OpenAISiwcFailoverAllowed(c, &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}))
	require.True(t, OpenAISiwcFailoverAllowed(c, &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": "siwc"}}))
	_, err := ReadOpenAISiwcSSE(context.Background(), strings.NewReader("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"), 4096, func([]byte) error { return io.ErrClosedPipe })
	require.True(t, errors.Is(err, io.ErrClosedPipe))
}
