package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestExcelQuotaExhaustionStopsReplay(t *testing.T) {
	clock := time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC)
	reset := clock.Add(28 * 24 * time.Hour).Unix()
	for _, shape := range []string{"terminal", "bare_eof", "bare_failed", "flat_eof", "flat_failed"} {
		for _, field := range []string{"type", "code"} {
			for _, permission := range []string{"true", "false", "missing"} {
				for _, explicit := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/%s/%s/status=%v", shape, field, permission, explicit), func(t *testing.T) {
						detail := map[string]any{field: "usage_limit_reached", "message": "The usage limit has been reached", "plan_type": "free", "resets_at": reset, "resets_in_seconds": 2456635, "credentials": "secret"}
						if explicit {
							detail["status_code"] = 429
						}
						response := map[string]any{"status": "failed", "output": []any{}, "error": detail}
						if permission != "missing" {
							response["retryable"] = permission == "true"
						}
						event := map[string]any{"type": "response.failed", "response": response}
						if shape != "terminal" {
							permissionResponse := map[string]any{}
							if permission != "missing" {
								permissionResponse["retryable"] = permission == "true"
							}
							event = map[string]any{"type": "error", "error": detail, "response": permissionResponse}
							if strings.HasPrefix(shape, "flat") {
								delete(event, "error")
								for key, value := range detail {
									if key == "type" {
										event["error_type"] = value
									} else {
										event[key] = value
									}
								}
							}
						}
						wire := excelFrame(t, event)
						if strings.HasSuffix(shape, "failed") {
							delete(response, "error")
							wire += excelFrame(t, map[string]any{"type": "response.failed", "response": response})
						}
						calls := 0
						settings := excelRuntimeRetryDefaults()
						settings.RetryStatusCodes = []int{429}
						settings.RetrySSEErrorCodes = []string{"usage_limit_reached"}
						body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: &excelStreamRuntime{settings: settings, retry: func(context.Context, http.Header) (io.ReadCloser, error) { calls++; return nil, nil }}})
						defer body.Close()
						raw, err := io.ReadAll(body)
						require.NoError(t, err)
						<-body.done
						require.Zero(t, calls)
						require.NotContains(t, string(raw), "secret")
						terminal, final, _, _ := body.state.snapshot()
						require.Equal(t, "response.failed", terminal)
						require.Equal(t, false, final["retryable"])
						safe := final["error"].(map[string]any)
						require.Equal(t, "free", safe["plan_type"])
						require.Equal(t, float64(reset), excelNumber(safe["resets_at"]))
						require.Equal(t, float64(2456635), excelNumber(safe["resets_in_seconds"]))
						require.Equal(t, explicit, safe["status_code"] != nil)
						if explicit {
							require.Equal(t, float64(429), excelNumber(safe["status_code"]))
						}
						if permission != "missing" {
							require.Equal(t, permission == "true", final["upstream_retryable"])
						}
						require.Equal(t, explicit, body.state.finalHTTPError != nil)
						require.NotNil(t, body.state.quotaDetail)
					})
				}
			}
		}
	}
}

func TestExcelQuotaRetainsUsageAndPublishedTools(t *testing.T) {
	for _, mode := range []string{"usage", "business", "tool", "reconnect"} {
		t.Run(mode, func(t *testing.T) {
			call := excelTestDirectCall("lookup", "safe_call", `{"q":"safe"}`)
			response := map[string]any{"status": "failed", "output": []any{}, "retryable": true, "error": map[string]any{"type": "usage_limit_reached", "message": "quota", "plan_type": "free"}}
			wire := ""
			if mode == "usage" {
				response["usage"] = excelMeasuredUsage()
			}
			if mode == "business" {
				wire = excelFrame(t, map[string]any{"type": "response.output_text.delta", "delta": "answer", "item_id": "m"})
			}
			if mode == "tool" {
				wire = excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": call}) + excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": call})
				response["output"] = []any{call}
			}
			quotaWire := excelFrame(t, map[string]any{"type": "response.failed", "response": response})
			wire += quotaWire
			if mode == "reconnect" {
				wire = excelExplicitFailure("429", "rate_limit_exceeded", "temporary")
			}
			calls := 0
			runtime := &excelStreamRuntime{settings: excelRuntimeRetryDefaults(), retry: func(context.Context, http.Header) (io.ReadCloser, error) {
				calls++
				return io.NopCloser(strings.NewReader(quotaWire)), nil
			}}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: runtime})
			defer body.Close()
			_, err := io.ReadAll(body)
			require.NoError(t, err)
			<-body.done
			expected := 0
			if mode == "reconnect" {
				expected = 1
			}
			require.Equal(t, expected, calls)
			_, final, usage, _ := body.state.snapshot()
			require.Equal(t, false, final["retryable"])
			require.Equal(t, true, final["upstream_retryable"])
			require.Equal(t, "usage_limit_reached", final["error"].(map[string]any)["type"])
			if mode == "usage" {
				require.True(t, excelUsagePresent(usage))
			}
			if mode == "tool" {
				require.Len(t, final["output"].([]any), 1)
			}
		})
	}
}

func TestExcelQuotaEvidenceValidation(t *testing.T) {
	for _, value := range []any{nil, true, -1, 0, 1.5, "invalid", map[string]any{"token": "secret"}, 1e30} {
		detail := excelSafeErrorDetail(map[string]any{"error": map[string]any{"type": "usage_limit_reached", "resets_at": value, "resets_in_seconds": value, "plan_type": value}})
		require.NotContains(t, detail, "resets_at")
		require.NotContains(t, detail, "resets_in_seconds")
	}
	require.False(t, excelQuotaExhausted(map[string]any{"error": map[string]any{"type": "rate_limit_exceeded", "message": "usage_limit_reached"}}))
}

func TestExcelToolValidatorReasons(t *testing.T) {
	catalog := excelTestCatalog(map[string]string{"lookup": "function"})
	for _, tc := range []struct {
		name   string
		call   map[string]any
		reason string
	}{
		{"transport_type", map[string]any{"type": "custom_tool_call", "name": "run_officejs", "arguments": earlyParityJSONArguments(t, `{"name":"lookup","arguments":{}}`)}, "catalog_mismatch"},
		{"transport_arguments_type", map[string]any{"type": "function_call", "name": "run_officejs", "arguments": 1}, "outer_arguments_type"},
		{"transport_json", map[string]any{"type": "function_call", "name": "run_officejs", "arguments": "{"}, "outer_invalid_json"},
		{"transport_object", map[string]any{"type": "function_call", "name": "run_officejs", "arguments": "[]"}, "outer_invalid_json"},
		{"code_json", map[string]any{"type": "function_call", "name": "run_officejs", "arguments": earlyParityJSONArguments(t, "{")}, "inner_fields_invalid"},
		{"catalog", map[string]any{"type": "function_call", "name": "unknown"}, "catalog_mismatch"},
		{"native_type", map[string]any{"type": "custom_tool_call", "name": "lookup"}, "call_type_mismatch"},
		{"native_json", map[string]any{"type": "function_call", "name": "lookup", "id": "fc", "call_id": "call", "arguments": "{"}, "arguments_invalid_json"},
		{"native_object", map[string]any{"type": "function_call", "name": "lookup", "id": "fc", "call_id": "call", "arguments": "[]"}, "arguments_object_type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := decodeExcelToolBatch(tc.call, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			require.Error(t, err)
			var local excelToolValidationError
			require.ErrorAs(t, err, &local)
			require.Equal(t, tc.reason, local.reason)
		})
	}
}

func TestExcelToolFailureClassification(t *testing.T) {
	for _, tc := range []struct {
		reason, kind, code string
		retry              bool
	}{
		{"outer_invalid_json", "tool_decode_error", "invalid_tool_arguments_json", true},
		{"inner_invalid_json", "tool_decode_error", "invalid_inner_tool_arguments_json", true},
		{"json_raw_metadata_invalid", "tool_decode_error", "invalid_json_raw_tool_metadata", true},
		{"arguments_object_type", "tool_validation_error", "invalid_tool_arguments_object", false},
		{"catalog_mismatch", "tool_validation_error", "tool_not_allowed", true},
		{"schema_mismatch", "tool_validation_error", "tool_arguments_schema_mismatch", false},
		{"streamed_identity_mismatch", "tool_validation_error", "streamed_tool_identity_mismatch", false},
		{"streamed_arguments_mismatch", "tool_validation_error", "streamed_tool_arguments_mismatch", false},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			local := excelToolError(tc.reason).(excelToolValidationError)
			require.Equal(t, tc.kind, local.kind)
			require.Equal(t, tc.code, local.code)
			detail, retry := excelToolFailure(excelToolParseError{err: local})
			require.Equal(t, "server_error", detail["type"])
			wantCode := "invalid_prompt"
			if tc.retry {
				wantCode = "server_error"
			}
			require.Equal(t, wantCode, detail["code"])
			require.NotContains(t, detail, "reason")
			require.NotContains(t, detail["message"], tc.reason)
			require.Equal(t, tc.retry, retry)
		})
	}
	detail, retry := excelToolFailure(errors.New("invalid_tool_arguments_json secret payload"))
	require.Equal(t, "invalid_prompt", detail["code"])
	require.False(t, retry)
	require.NotContains(t, detail["message"], "secret")
}

func TestExcelRetryableThreeStates(t *testing.T) {
	for _, tc := range []struct {
		name, value    string
		known, allowed bool
	}{
		{"true", `true`, true, true}, {"false", `false`, true, false}, {"null", `null`, false, false}, {"string", `"true"`, false, false}, {"number", `1`, false, false}, {"missing", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, wrapped := range []bool{false, true} {
				raw := `{}`
				if tc.value != "" {
					raw = `{"retryable":` + tc.value + `}`
				}
				if wrapped {
					raw = `{"response":` + raw + `}`
				}
				var payload map[string]any
				require.NoError(t, json.Unmarshal([]byte(raw), &payload))
				allowed, known := excelResponseRetryable(payload)
				require.Equal(t, tc.known, known)
				require.Equal(t, tc.allowed, allowed)
			}
		})
	}
}

func TestExcelSafeDiagnosticEnvelopes(t *testing.T) {
	for _, raw := range []string{
		`{"type":"error","error_type":"tool_history_error","code":"invalid_tool_history","status_code":422,"param":null,"credentials":"secret"}`,
		`{"type":"error","status_code":422,"error":{"type":"tool_history_error","code":"invalid_tool_history","param":null,"credentials":"secret"}}`,
		`{"type":"response.failed","response":{"status_code":422,"error":{"type":"tool_history_error","code":"invalid_tool_history","param":null,"credentials":"secret"}}}`,
	} {
		var payload map[string]any
		require.NoError(t, decodeExcelToolJSON([]byte(raw), &payload))
		detail := excelSafeErrorDetail(payload)
		require.Equal(t, "tool_history_error", detail["type"])
		require.Equal(t, "invalid_tool_history", detail["code"])
		require.Equal(t, json.Number("422"), detail["status_code"])
		require.Contains(t, detail, "param")
		require.Nil(t, detail["param"])
		require.NotContains(t, detail, "credentials")
	}
}

func TestExcelSSETopLevelRetryableIsNotResponsePermission(t *testing.T) {
	for _, typ := range []string{"error", "response.failed"} {
		_, known := excelResponseRetryable(map[string]any{"type": typ, "retryable": true})
		require.False(t, known)
	}
}

func TestExcelErrorFrameTerminalIntegration(t *testing.T) {
	for _, follow := range []bool{false, true} {
		t.Run(map[bool]string{false: "eof", true: "failed"}[follow], func(t *testing.T) {
			bare := map[string]any{"type": "error", "error_type": "tool_validation_error", "code": "tool_not_allowed", "reason": "catalog_mismatch", "reason_code": "blocked", "message": "safe diagnostic", "param": "tools", "status_code": 422, "headers": map[string]any{"Retry-After": "2", "Authorization": "secret"}, "response": map[string]any{"retryable": false, "usage": excelMeasuredUsage()}}
			wire := excelFrame(t, bare)
			if follow {
				wire += excelFrame(t, map[string]any{"type": "response.failed", "response": map[string]any{"id": "final", "status": "failed", "output": []any{}, "error": map[string]any{"message": "terminal diagnostic"}, "usage": excelMeasuredUsage(), "retryable": false}})
			}
			calls := 0
			exhaustion := &excelRetryExhaustion{}
			exhaustion.exhausted.Store(true)
			runtime := &excelStreamRuntime{settings: excelRuntimeRetryDefaults(), exhaustion: exhaustion, retry: func(context.Context, http.Header) (io.ReadCloser, error) { calls++; return nil, nil }}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: runtime})
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			<-body.done
			require.Zero(t, calls)
			require.Equal(t, 1, strings.Count(string(raw), `"type":"response.failed"`))
			require.NotContains(t, string(raw), "secret")
			_, response, usage, stateErr := body.state.snapshot()
			require.Error(t, stateErr)
			require.True(t, excelUsagePresent(usage))
			require.Equal(t, false, response["retryable"])
			detail := response["error"].(map[string]any)
			require.Equal(t, "tool_validation_error", detail["type"])
			require.Equal(t, "tool_not_allowed", detail["code"])
			require.Equal(t, "catalog_mismatch", detail["reason"])
			require.Equal(t, "blocked", detail["reason_code"])
			require.Equal(t, "tools", detail["param"])
			require.NotNil(t, body.state.finalHTTPError)
			require.Equal(t, 422, body.state.finalHTTPError.status)
			require.Equal(t, "2", body.state.finalHTTPError.headers.Get("Retry-After"))
			if follow {
				require.Equal(t, "final", response["id"])
				require.Equal(t, "terminal diagnostic", detail["message"])
				require.NotEmpty(t, usage)
			}
		})
	}
}

func TestExcelRetryableWireAndGate(t *testing.T) {
	for _, value := range []string{"true", "false", "null", `"true"`, "missing"} {
		for _, gate := range []string{"none", "usage", "business"} {
			t.Run(value+"/"+gate, func(t *testing.T) {
				response := map[string]any{"status": "failed", "output": []any{}, "error": map[string]any{"type": "tool_decode_error", "code": "unknown", "message": "try again"}}
				if value != "missing" {
					var v any
					require.NoError(t, json.Unmarshal([]byte(value), &v))
					response["retryable"] = v
				}
				wire := ""
				if gate == "usage" {
					response["usage"] = excelMeasuredUsage()
				}
				if gate == "business" {
					wire = excelFrame(t, map[string]any{"type": "response.output_text.delta", "delta": "answer", "item_id": "m"})
				}
				wire += excelFrame(t, map[string]any{"type": "response.failed", "response": response})
				calls := 0
				runtime := &excelStreamRuntime{settings: excelRuntimeRetryDefaults(), retry: func(context.Context, http.Header) (io.ReadCloser, error) { calls++; return nil, nil }}
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: runtime})
				defer body.Close()
				raw, err := io.ReadAll(body)
				require.NoError(t, err)
				<-body.done
				expected := 0
				if value == "true" && gate == "none" {
					expected = 1
				}
				require.Equal(t, expected, calls)
				_, final, _, _ := body.state.snapshot()
				if value == "true" || value == "false" {
					require.Equal(t, value == "true", final["retryable"])
				} else {
					require.NotContains(t, final, "retryable")
				}
				require.False(t, gjson.GetBytes(raw, "retryable").Exists())
			})
		}
	}
}
