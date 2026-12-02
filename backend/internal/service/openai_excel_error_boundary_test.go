package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestExcelPublicFailurePolicyUsesExplicitStatusOnce(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, explicit := range []bool{false, true} {
			t.Run(ingress+map[bool]string{false: "/diagnostic", true: "/status"}[explicit], func(t *testing.T) {
				detail := map[string]any{"type": "authentication_error", "code": "token_revoked", "reason": "upstream_reason", "message": "credential revoked"}
				if explicit {
					detail["status_code"] = 403
				}
				wire := excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": "m", "delta": "answer"})
				wire += excelFrame(t, map[string]any{"type": "error", "error": detail, "response": map[string]any{"retryable": true}})
				wire += excelFrame(t, map[string]any{"type": "response.failed", "response": map[string]any{"status": "failed", "output": []any{}, "error": detail, "retryable": false, "usage": excelMeasuredUsage()}})
				transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				svc := excelPublicTestService(t, transport)
				svc.settingService = excelConfiguredRetries(t, "[1]", "[403]", `["token_revoked"]`)
				repo := &excelExplicitPolicyRepo{}
				svc.rateLimitService = NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
				raw := excelJSON(t, excelPublicRequest(ingress, true))
				c, w := excelTestContext(string(raw))
				result, err := excelPublicForward(svc, c, excelTestAccount(), raw, ingress)
				require.Error(t, err)
				require.Equal(t, 1, transport.calls)
				require.True(t, result.ResponsesFinalUsageCaptured)
				if explicit {
					require.Equal(t, []int64{excelTestParent().ID}, repo.errorIDs)
				} else {
					require.Empty(t, repo.errorIDs)
				}
				require.Empty(t, repo.rateLimitedIDs)
				require.Empty(t, repo.tempIDs)
				if ingress == "responses" {
					count := 0
					for _, line := range strings.Split(w.Body.String(), "\n") {
						if !strings.HasPrefix(line, "data: ") {
							continue
						}
						payload := []byte(strings.TrimPrefix(line, "data: "))
						if gjson.GetBytes(payload, "type").String() != "response.failed" {
							continue
						}
						count++
						require.Equal(t, int64(100), gjson.GetBytes(payload, "response.usage.input_tokens").Int())
						require.False(t, gjson.GetBytes(payload, "response.retryable").Bool())
					}
					require.Equal(t, 1, count)
				}
			})
		}
	}
}

func TestExcelFinalRetryableOwnsBareErrorHint(t *testing.T) {
	for _, value := range []string{"missing", "null", `"true"`, "false", "true"} {
		t.Run(value, func(t *testing.T) {
			final := map[string]any{"status": "failed", "output": []any{}, "error": map[string]any{"code": "unknown", "message": "final"}}
			if value != "missing" {
				var v any
				require.NoError(t, json.Unmarshal([]byte(value), &v))
				final["retryable"] = v
			}
			wire := excelFrame(t, map[string]any{"type": "error", "error_type": "tool_decode_error", "code": "tool_code_decode_failed", "response": map[string]any{"retryable": true}}) + excelFrame(t, map[string]any{"type": "response.failed", "response": final})
			retries := 0
			runtime := &excelStreamRuntime{settings: excelRuntimeRetryDefaults(), retry: func(context.Context, http.Header) (io.ReadCloser, error) { retries++; return nil, nil }}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: runtime})
			defer body.Close()
			_, err := io.ReadAll(body)
			require.NoError(t, err)
			<-body.done
			_, response, _, _ := body.state.snapshot()
			allowed, known := excelResponseRetryable(response)
			require.Equal(t, value == "true" || value == "false", known)
			require.Equal(t, value == "true", allowed)
			expected := 0
			if value == "true" {
				expected = 1
			}
			require.Equal(t, expected, retries)
		})
	}
}

func TestExcelFailureHeadersAreWhitelisted(t *testing.T) {
	for _, retry := range []bool{false, true} {
		t.Run(map[bool]string{false: "sensitive_only", true: "mixed"}[retry], func(t *testing.T) {
			headers := map[string]any{"Authorization": "secret", "Cookie": "private", "Retry-After-Ms": "0\r\nX-Secret: value"}
			if retry {
				headers["Retry-After"] = "3"
			}
			response := map[string]any{"status": "failed", "output": []any{}, "error": map[string]any{"type": "server_error", "message": "safe"}, "headers": headers, "retryable": false}
			wire := excelFrame(t, map[string]any{"type": "response.failed", "response": response, "headers": headers})
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			<-body.done
			require.NotContains(t, string(raw), "secret")
			require.NotContains(t, string(raw), "private")
			require.NotContains(t, string(raw), "X-Secret")
			_, final, _, _ := body.state.snapshot()
			if retry {
				require.Equal(t, map[string]any{"Retry-After": "3"}, final["headers"])
			} else {
				require.NotContains(t, final, "headers")
			}
		})
	}
}

func TestExcelReconnectHTTPFailureOwnsTerminal(t *testing.T) {
	wire := excelFrame(t, map[string]any{"type": "response.failed", "response": map[string]any{"status": "failed", "output": []any{}, "retryable": true, "error": map[string]any{"status_code": 503, "code": "server_busy", "message": "first"}}})
	runtime := &excelStreamRuntime{settings: excelRuntimeRetryDefaults(), retry: func(context.Context, http.Header) (io.ReadCloser, error) {
		return nil, &excelRetryHTTPError{status: 422, body: []byte(`{"error":{"type":"tool_history_error","code":"invalid_tool_history","reason":"invalid_tool_history_origin","message":"final"},"response":{"retryable":false}}`)}
	}}
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: runtime})
	defer body.Close()
	raw, err := io.ReadAll(body)
	require.NoError(t, err)
	<-body.done
	require.Equal(t, 1, strings.Count(string(raw), `"type":"response.failed"`))
	require.NotContains(t, string(raw), "server_busy")
	_, final, _, _ := body.state.snapshot()
	require.Equal(t, false, final["retryable"])
	require.Equal(t, "invalid_tool_history", final["error"].(map[string]any)["code"])
	require.Equal(t, "final", final["error"].(map[string]any)["message"])
	require.Equal(t, 422, body.state.finalHTTPError.status)
}

func TestExcelBufferedToolFailureRetryPermission(t *testing.T) {
	first := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{}})
	second := excelNativeCall(t, map[string]any{"name": "unknown", "arguments": map[string]any{}})
	second["id"], second["call_id"] = "fc_second", "call_second"
	wire := excelFrame(t, earlyParityStart(first, 0)) + excelFrame(t, earlyParityDelta(first, 0, first["arguments"].(string))) + excelFixtureProtocolDoneFrames(t, first, 0)
	wire += excelFrame(t, earlyParityStart(second, 1)) + excelFrame(t, earlyParityDelta(second, 1, second["arguments"].(string))) + excelFrame(t, earlyParityCompleted(first, second))
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true, suppressFailedToolRetention: true})
	defer body.Close()
	_, err := io.ReadAll(body)
	require.Error(t, err)
	<-body.done
	_, final, _, _ := body.state.snapshot()
	require.Equal(t, true, final["retryable"])
	require.Empty(t, final["output"])
	require.Equal(t, "server_error", final["error"].(map[string]any)["code"])
}

func TestExcelPublishedToolFailureIdentityRetainsOutput(t *testing.T) {
	first := excelTestDirectCall("lookup", "call_first", `{}`)
	second := cloneExcelObject(first)
	second["id"], second["call_id"] = "fc_second", "call_second"
	second["status"], second["arguments"] = "in_progress", ""
	wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": first}) + excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": first}) + excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 1, "item": second}) + excelFrame(t, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 1, "item_id": "wrong", "delta": "{}"})
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
	defer body.Close()
	raw, err := io.ReadAll(body)
	require.Error(t, err)
	<-body.done
	require.Equal(t, 1, strings.Count(string(raw), `"type":"response.failed"`))
	_, final, _, _ := body.state.snapshot()
	require.Equal(t, false, final["retryable"])
	require.Len(t, final["output"], 1)
	require.Equal(t, "invalid_prompt", final["error"].(map[string]any)["code"])
	require.Contains(t, final["error"].(map[string]any)["message"], "Do not automatically retry")
}
