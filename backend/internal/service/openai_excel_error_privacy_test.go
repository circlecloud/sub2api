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
	"testing/iotest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const excelPrivacySentinel = "EXCEL_PRIVATE_SENTINEL_4be910"

func excelPrivacyError() map[string]any {
	return map[string]any{
		"type": "tool_decode_error", "code": "invalid_tool_arguments_json",
		"message": "Workbook is temporarily locked. Authorization: Bearer " + excelPrivacySentinel,
		"reason":  "catalog_mismatch", "reason_code": "origin",
		"param": "input", "cause": excelPrivacySentinel,
		"rawbody": excelPrivacySentinel, "stack": excelPrivacySentinel,
		"input": excelPrivacySentinel, "access_token": excelPrivacySentinel,
	}
}

func requireExcelPublicPrivacy(t *testing.T, wire string) {
	t.Helper()
	for _, private := range []string{excelPrivacySentinel, "excel2api.probe.", "internal.diagnostic", "private.invalid", `"cause"`, `"rawbody"`, `"stack"`, `"access_token"`} {
		require.NotContains(t, wire, private)
	}
}

func requireExcelDiagnostic(t *testing.T, c *gin.Context, message string, status int) *OpsUpstreamErrorEvent {
	t.Helper()
	event := ExcelFinalUpstreamDiagnostic(c)
	require.NotNil(t, event)
	require.Contains(t, event.Message, message)
	require.Equal(t, status, event.UpstreamStatusCode)
	return event
}

func TestExcelGatewayFailureStatusAndDiagnostics(t *testing.T) {
	for _, repair := range []bool{false, true} {
		for _, issue := range []string{"missing_usage", "status_conflict", "blank"} {
			t.Run(fmt.Sprintf("repair=%t/%s", repair, issue), func(t *testing.T) {
				response := excelCompletedResponse([]any{})
				reason := "usage"
				if issue == "missing_usage" {
					delete(response, "usage")
				} else if issue == "status_conflict" {
					response["status"] = "cancelled"
					reason = "status"
				}
				wire := excelFrame(t, map[string]any{"type": "response.completed", "response": response})
				if issue == "blank" {
					wire = excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "message", "id": "blank", "role": "assistant", "content": []any{}}}) + excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "blank", "content_index": 0, "delta": " "}) + wire
					reason = "blank"
				}
				transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: http.Header{"X-Request-Id": {"protocol-source"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				svc := excelPublicTestService(t, transport)
				settings := excelRuntimeSettings(t, "[]", "1", "error")
				require.NoError(t, settings.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelProtocolRepairEnabled, fmt.Sprint(repair)))
				svc.settingService = settings
				raw := excelJSON(t, excelPublicRequest("responses", false))
				c, w := excelTestContext(string(raw))
				_, err := excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
				require.Error(t, err)
				require.Equal(t, 502, w.Code, w.Body.String())
				require.Contains(t, w.Body.String(), excelPublicFailureMessage)
				event := requireExcelDiagnostic(t, c, reason, 200)
				require.Equal(t, "protocol-source", event.UpstreamRequestID)
				require.NotContains(t, w.Body.String(), event.Message)
				value, _ := c.Get(OpsUpstreamErrorsKey)
				require.Len(t, value.([]*OpsUpstreamErrorEvent), 1)
			})
		}
	}
}

func TestExcelHiddenRepairTimeoutDiscardsLateCallback(t *testing.T) {
	for _, status := range []int{200, 503} {
		for _, seal := range []bool{false, true} {
			t.Run(fmt.Sprintf("status=%d/seal=%t", status, seal), func(t *testing.T) {
				diagnostics := &excelUpstreamDiagnostics{}
				selectedStatus, policyCalls := 200, 0
				selectedRequestID := "original"
				started, release, returned, closed := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
				source := &excelReasoningBody{Reader: strings.NewReader("late body"), onClose: func() { close(closed) }}
				_, err := excelRequestProtocolRepair(context.Background(), func(ctx context.Context, _ []byte) (io.ReadCloser, error) {
					close(started)
					<-release
					diagnostics.accept(ctx, func() {
						selectedStatus, selectedRequestID = status, "late"
						if status >= 400 {
							policyCalls++
						}
					})
					close(returned)
					return source, nil
				}, nil, time.Millisecond)
				require.ErrorContains(t, err, "activity timeout")
				if seal {
					diagnostics.seal()
				}
				<-started
				close(release)
				<-returned
				select {
				case <-closed:
				case <-time.After(time.Second):
					t.Fatal("late repair response body was not closed")
				}
				require.Equal(t, 200, selectedStatus)
				require.Equal(t, "original", selectedRequestID)
				require.Zero(t, policyCalls)
				require.Nil(t, diagnostics.seal())
			})
		}
	}
}

func TestExcelHiddenRepairFinalDiagnosticAndCause(t *testing.T) {
	for _, failure := range []string{"transport", "read", "http"} {
		t.Run(failure, func(t *testing.T) {
			calls := 0
			cause := fmt.Errorf("%s: %w", excelPrivacySentinel, io.ErrClosedPipe)
			unknown := excelNativeCall(t, map[string]any{"name": "unknown", "arguments": map[string]any{}})
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				calls++
				if calls == 2 {
					switch failure {
					case "transport":
						return nil, cause
					case "read":
						return &http.Response{StatusCode: 200, Header: http.Header{"X-Request-Id": {"repair-read"}}, Body: io.NopCloser(iotest.ErrReader(cause))}, nil
					default:
						return &http.Response{StatusCode: 503, Header: http.Header{"X-Request-Id": {"repair-http"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"` + excelPrivacySentinel + `"}}`))}, nil
					}
				}
				response := excelCompletedResponse(excelFixtureProtocolOutput(t, req, []any{unknown}))
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelFrame(t, map[string]any{"type": "response.completed", "response": response})))}, nil
			}}
			svc := excelPublicTestService(t, transport)
			excelEnableProtocolRepair(t, svc)
			raw := excelJSON(t, excelRepairIngressRequest("responses", false))
			c, w := excelTestContext(string(raw))
			result, err := excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
			require.Error(t, err)
			require.Equal(t, 2, calls)
			require.True(t, result.BillableFailure)
			require.Equal(t, 100, result.Usage.InputTokens)
			require.Equal(t, http.StatusOK, w.Code, "local tool failure keeps its accepted terminal semantics")
			require.NotContains(t, w.Body.String(), excelPrivacySentinel)
			require.NotContains(t, err.Error(), excelPrivacySentinel)
			status := 0
			if failure == "read" {
				status = 200
			} else if failure == "http" {
				status = 503
			}
			requireExcelDiagnostic(t, c, excelPrivacySentinel, status)
			if failure != "http" {
				require.ErrorIs(t, err, io.ErrClosedPipe)
			}
			var failover *UpstreamFailoverError
			require.False(t, errors.As(err, &failover))
		})
	}
	diagnostics := &excelUpstreamDiagnostics{}
	diagnostics.rememberFinal(200, nil, nil, io.ErrClosedPipe)
	final := diagnostics.seal()
	diagnostics.rememberFinal(503, nil, []byte("late callback"), nil)
	require.Same(t, final, diagnostics.seal())
	require.Equal(t, 200, final.status)
}

func TestExcelSafeErrorCauseAndReplayBoundary(t *testing.T) {
	for _, cause := range []error{io.ErrClosedPipe, context.DeadlineExceeded} {
		err := excelSafeError(fmt.Errorf("%s: %w", excelPrivacySentinel, cause))
		require.ErrorIs(t, err, cause)
		require.Equal(t, excelPublicFailureMessage, err.Error())
	}
	failover := &UpstreamFailoverError{StatusCode: 503, ResponseBody: []byte(excelPrivacySentinel)}
	var escaped *UpstreamFailoverError
	err := excelSafeError(fmt.Errorf("adopted stream: %w", failover))
	require.False(t, errors.As(err, &escaped))
	require.Equal(t, excelPublicFailureMessage, err.Error())
}

type excelPrivacyFailureRepo struct {
	*excelTestRepo
	errored []int64
}

func (r *excelPrivacyFailureRepo) SetError(_ context.Context, id int64, _ string) error {
	r.errored = append(r.errored, id)
	return nil
}

func TestExcelCorporateNetwork401RetainsFailoverBoundary(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprint(committed), func(t *testing.T) {
			const body = `{"error":{"code":"employee_api_key_requires_corporate_network","message":"Your IP is not authorized to make this request.","type":"invalid_request_error"},"status":401}`
			transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				return &http.Response{StatusCode: 401, Header: http.Header{"X-Request-Id": {"corporate-network"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			}}
			svc := excelPublicTestService(t, transport)
			repo := &excelPrivacyFailureRepo{excelTestRepo: &excelTestRepo{parent: excelTestParent(), route: excelTestAccount()}}
			svc.accountRepo = repo
			svc.rateLimitService = newExcelTestRateLimiter(t, repo)
			svc.settingService = excelConfiguredRetries(t, "[]", "[429]", "[]")
			raw := excelJSON(t, excelPublicRequest("responses", committed))
			c, w := excelTestContext(string(raw))
			if committed {
				c.Header("Content-Type", "text/event-stream")
				_, writeErr := c.Writer.WriteString(": keepalive\n\n")
				require.NoError(t, writeErr)
				c.Writer.Flush()
			}
			_, err := excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
			require.Error(t, err)
			var failover *UpstreamFailoverError
			require.Equal(t, !committed, errors.As(err, &failover))
			if !committed {
				require.False(t, c.Writer.Written())
				require.Empty(t, w.Body.String())
				require.Equal(t, 401, failover.StatusCode)
				require.Contains(t, string(failover.ResponseBody), "employee_api_key_requires_corporate_network")
			} else {
				require.Equal(t, 1, strings.Count(w.Body.String(), "event: response.failed\n"))
				require.Contains(t, w.Body.String(), "Your IP is not authorized")
			}
			require.Equal(t, 1, transport.calls)
			require.Equal(t, []int64{excelTestParent().ID}, repo.errored)
			event := requireExcelDiagnostic(t, c, "Your IP is not authorized", 401)
			require.Equal(t, "corporate-network", event.UpstreamRequestID)
			value, _ := c.Get(OpsUpstreamErrorsKey)
			require.Len(t, value.([]*OpsUpstreamErrorEvent), 1)
		})
	}
}

func excelTrustedFailureTools() []any {
	return []any{map[string]any{"type": "namespace", "name": "functions", "description": "local catalog", "tools": []any{map[string]any{"type": "function", "name": "lookup", "description": "message and error are business fields", "parameters": map[string]any{"type": "object", "properties": map[string]any{"message": map[string]any{"const": json.Number("9007199254740993")}, "error": map[string]any{"type": "string"}}}}}}}
}

func TestExcelTrustedFailureToolsAcrossProjectionBoundaries(t *testing.T) {
	tools := excelTrustedFailureTools()
	for _, repair := range []bool{false, true} {
		for _, present := range []bool{false, true} {
			for _, terminal := range []string{"response.failed", "response.incomplete"} {
				t.Run(fmt.Sprintf("repair=%t/present=%t/%s", repair, present, terminal), func(t *testing.T) {
					response := map[string]any{"status": strings.TrimPrefix(terminal, "response."), "output": []any{}, "error": excelPrivacyError()}
					if present {
						response["tools"] = []any{map[string]any{"name": excelPrivacySentinel}}
					}
					settings := defaultOpenAIExcelSettings()
					settings.ProtocolRepairEnabled = repair
					opts := excelToolOptions{declared: tools, runtime: &excelStreamRuntime{settings: settings}}
					body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(excelFrame(t, map[string]any{"type": terminal, "response": response}))), nil, t.Name(), time.Hour, false, opts)
					defer body.Close()
					raw, _ := io.ReadAll(body)
					<-body.done
					_, final, _, _ := body.state.snapshot()
					_, exists := final["tools"]
					require.Equal(t, present, exists)
					if present {
						require.JSONEq(t, string(excelJSON(t, tools)), string(excelJSON(t, final["tools"])))
						event := map[string]any{"type": terminal, "response": final}
						projected := excelPreserveFailureFields(excelJSON(t, event), nil, body.state.declared)
						require.Equal(t, "9007199254740993", gjson.GetBytes(projected, "response.tools.0.tools.0.parameters.properties.message.const").Raw)
						require.NotContains(t, string(projected), excelPrivacySentinel)
					}
					require.NotContains(t, string(raw), excelPrivacySentinel)
				})
			}
		}
	}
	public := excelPublicResponseEnvelope(map[string]any{"type": "response.failed", "response": map[string]any{"tools": tools}})
	require.NotContains(t, public["response"], "tools", "raw passthrough catalogs have no local trust source")
}

func TestExcelTrustedFailureToolsPublicWriters(t *testing.T) {
	for _, repair := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("repair=%t/stream=%t", repair, stream), func(t *testing.T) {
				response := map[string]any{"status": "failed", "output": []any{}, "tools": []any{map[string]any{"name": excelPrivacySentinel}}, "error": excelPrivacyError()}
				transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelFrame(t, map[string]any{"type": "response.failed", "response": response})))}, nil
				}}
				svc := excelPublicTestService(t, transport)
				settings := excelConfiguredRetries(t, "[]", "[]", "[]")
				require.NoError(t, settings.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelProtocolRepairEnabled, fmt.Sprint(repair)))
				svc.settingService = settings
				request := excelPublicRequest("responses", stream)
				request["tools"] = excelTrustedFailureTools()
				raw := excelJSON(t, request)
				c, w := excelTestContext(string(raw))
				_, err := excelPublicForward(svc, c, excelTestAccount(), raw, "responses")
				require.Error(t, err)
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				terminal := w.Body.Bytes()
				if stream {
					forEachOpenAISSEFrame(w.Body.String(), func(kind string, payload []byte) {
						if kind == "response.failed" {
							terminal = []byte(gjson.GetBytes(payload, "response").Raw)
						}
					})
				}
				require.Equal(t, "9007199254740993", gjson.GetBytes(terminal, "tools.0.tools.0.parameters.properties.message.const").Raw)
				require.Equal(t, "string", gjson.GetBytes(terminal, "tools.0.tools.0.parameters.properties.error.type").String())
				require.Equal(t, "local catalog", gjson.GetBytes(terminal, "tools.0.description").String())
				require.NotContains(t, w.Body.String(), excelPrivacySentinel)
			})
		}
	}
}

func TestExcelPublicErrorPrivacyProjection(t *testing.T) {
	for _, shape := range []string{"flat", "nested", "response"} {
		t.Run(shape, func(t *testing.T) {
			detail := excelPrivacyError()
			detail["status_code"] = 422
			payload := detail
			if shape == "nested" {
				payload = map[string]any{"type": "error", "error": detail}
			} else if shape == "response" {
				payload = map[string]any{"type": "response.failed", "response": map[string]any{"error": detail}}
			}
			public := excelSafeErrorDetail(payload)
			wire, err := json.Marshal(public)
			require.NoError(t, err)
			requireExcelPublicPrivacy(t, string(wire))
			require.Equal(t, "tool_decode_error", public["type"])
			require.Equal(t, "invalid_tool_arguments_json", public["code"])
			require.Contains(t, public["message"], "Workbook is temporarily locked.")
			require.Equal(t, "input", public["param"])
			require.Equal(t, 422, public["status_code"])
		})
	}
	for _, partial := range []bool{false, true} {
		for _, local := range []bool{false, true} {
			err := errors.New(excelPrivacySentinel + " invalid_tool_arguments_json")
			if local {
				err = fmt.Errorf("%s: %w", excelPrivacySentinel, excelToolError("outer_invalid_json"))
			}
			detail, retryable := excelPublicFailure(err, partial)
			wire, marshalErr := json.Marshal(detail)
			require.NoError(t, marshalErr)
			requireExcelPublicPrivacy(t, string(wire))
			require.Equal(t, local && !partial, retryable)
			if partial {
				require.Contains(t, detail["message"], "Do not automatically retry")
				require.Equal(t, "invalid_prompt", detail["code"])
			}
		}
	}
}

func TestExcelPublicFailureEnvelopePrivacy(t *testing.T) {
	for _, typ := range []string{"error", "response.failed", "response.incomplete", "response.cancelled"} {
		t.Run(typ, func(t *testing.T) {
			call := excelTestDirectCall("lookup", "call_public", `{}`)
			usage := excelMeasuredUsage()
			usage["rawbody"] = excelPrivacySentinel
			response := map[string]any{
				"status": strings.TrimPrefix(typ, "response."), "output": []any{call},
				"error": excelPrivacyError(), "usage": usage, "retryable": false,
				"metadata": excelPrivacySentinel, "instructions": excelPrivacySentinel,
				"status_details":     excelPrivacySentinel,
				"incomplete_details": map[string]any{"reason": "Bearer " + excelPrivacySentinel},
				"headers":            map[string]any{"Retry-After": "3", "X-Ratelimit-Secret": excelPrivacySentinel},
			}
			event := map[string]any{"type": typ, "response": response, "error": excelPrivacyError(), "diagnostic": excelPrivacySentinel}
			public := excelPublicResponseEnvelope(event, true)
			wire := excelJSON(t, public)
			requireExcelPublicPrivacy(t, string(wire))
			require.Equal(t, typ, public["type"])
			safe := public["response"].(map[string]any)
			require.Len(t, safe["output"], 1)
			require.Equal(t, false, safe["retryable"])
			require.Equal(t, map[string]any{"Retry-After": "3"}, safe["headers"])
			require.Equal(t, float64(100), excelNumber(safe["usage"].(map[string]any)["input_tokens"]))
			projected := excelPreserveFailureFields(excelJSON(t, event), []byte(`{}`))
			requireExcelPublicPrivacy(t, string(projected))
		})
	}
}

func TestExcelDiagnosticBusinessFramesPrivacy(t *testing.T) {
	for _, typ := range []string{"response.output_item.added", "response.output_item.done", "response.content_part.added", "response.content_part.done", "response.created", "response.in_progress", "response.completed"} {
		message := map[string]any{"type": "message", "id": "msg_public", "role": "assistant", "status": "completed", "error": excelPrivacyError(), "metadata": excelPrivacySentinel, "content": []any{map[string]any{"type": "output_text", "text": "Public answer", "error": excelPrivacyError()}}}
		event := map[string]any{"type": typ, "sequence_number": 2, "output_index": 0, "arguments": excelPrivacySentinel, "input": excelPrivacySentinel, "delta": excelPrivacySentinel, "text": excelPrivacySentinel}
		if strings.HasPrefix(typ, "response.output_item.") {
			event["item"] = message
		} else if strings.HasPrefix(typ, "response.content_part.") {
			event["part"] = map[string]any{"type": "output_text", "text": "Public answer", "error": excelPrivacyError(), "metadata": excelPrivacySentinel}
		} else {
			status := "in_progress"
			if typ == "response.completed" {
				status = "completed"
			}
			event["response"] = map[string]any{"status": status, "output": []any{message}, "metadata": excelPrivacySentinel}
		}
		public := excelPublicResponseEnvelope(event, true)
		wire := string(excelJSON(t, public))
		requireExcelPublicPrivacy(t, wire)
		require.Contains(t, wire, "Public answer")
		require.Equal(t, typ, public["type"])
	}
}

func TestExcelPublicBusinessReferencesPrivacy(t *testing.T) {
	for _, status := range []string{"failed", "incomplete"} {
		citation := map[string]any{"type": "url_citation", "url": "https://example.com/search?q=paper#result", "title": "Public source", "start_index": 0, "end_index": 6, "error": excelPrivacyError(), "metadata": excelPrivacySentinel}
		search := map[string]any{"type": "web_search_call", "id": "search_public", "status": "completed", "action": map[string]any{"type": "search", "query": "public query", "sources": []any{map[string]any{"type": "url", "url": "https://example.com/source", "error": excelPrivacyError()}}}, "error": excelPrivacyError()}
		message := map[string]any{"type": "message", "id": "msg_public", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "Public answer", "annotations": []any{citation}, "metadata": excelPrivacySentinel}}}
		response := map[string]any{"status": status, "output": []any{search, message}, "usage": excelMeasuredUsage(), "error": nil, "metadata": excelPrivacySentinel}
		if status == "failed" {
			response["error"] = excelPrivacyError()
		} else {
			response["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
		}
		public := excelPublicResponseEnvelope(map[string]any{"type": "response." + status, "response": response}, true)
		wire := string(excelJSON(t, public))
		requireExcelPublicPrivacy(t, wire)
		require.Equal(t, "web_search_call", gjson.Get(wire, "response.output.0.type").String())
		require.Equal(t, "public query", gjson.Get(wire, "response.output.0.action.query").String())
		require.Equal(t, "https://example.com/search?q=paper#result", gjson.Get(wire, "response.output.1.content.0.annotations.0.url").String())
		require.Len(t, gjson.Get(wire, "response.output.1.content.0.annotations").Array(), 1)
		require.Equal(t, "Public source", gjson.Get(wire, "response.output.1.content.0.annotations.0.title").String())
		if status == "incomplete" {
			require.Equal(t, gjson.Null, gjson.Get(wire, "response.error").Type)
			require.Equal(t, "max_output_tokens", gjson.Get(wire, "response.incomplete_details.reason").String())
		}
	}
}

func TestExcelPublicTruncationPrivacyPreservesTerminal(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		for _, ingress := range []string{"responses", "chat", "messages"} {
			for _, streaming := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/stream=%t", protocol, ingress, streaming), func(t *testing.T) {
					search := map[string]any{"type": "web_search_call", "id": "search_public", "status": "completed", "action": map[string]any{"type": "search", "query": "public query", "sources": []any{map[string]any{"type": "url", "url": "https://example.com/source"}}}, "error": excelPrivacyError()}
					message := map[string]any{"type": "message", "id": "msg_public", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "Public answer", "annotations": []any{map[string]any{"type": "url_citation", "url": "https://example.com/source", "title": "Public source", "start_index": 0, "end_index": 6, "error": excelPrivacyError()}}}}}
					response := excelCompletedResponse([]any{search, message})
					response["status"], response["error"] = "incomplete", nil
					response["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
					response["metadata"] = excelPrivacySentinel
					wire := excelFrame(t, map[string]any{"type": "response.incomplete", "response": response})
					transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
						return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
					}}
					svc := excelPublicTestService(t, transport)
					settings := excelConfiguredRetries(t, "[]", "[]", "[]")
					require.NoError(t, settings.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelToolTransport, fmt.Sprintf(`{"default":%q,"models":{}}`, protocol)))
					svc.settingService = settings
					raw := excelJSON(t, excelPublicRequest(ingress, streaming))
					c, w := excelTestContext(string(raw))
					_, _ = excelPublicForward(svc, c, excelTestAccount(), raw, ingress)
					require.Equal(t, 1, transport.calls)
					requireExcelPublicPrivacy(t, w.Body.String())
					require.NotContains(t, w.Body.String(), "server_error")
					if ingress == "responses" {
						require.Contains(t, w.Body.String(), "max_output_tokens")
						require.Contains(t, w.Body.String(), "web_search_call")
						require.Contains(t, w.Body.String(), "url_citation")
					} else if ingress == "chat" {
						require.Contains(t, w.Body.String(), `"finish_reason":"length"`)
					} else {
						require.Contains(t, w.Body.String(), `"stop_reason":"max_tokens"`)
					}
				})
			}
		}
	}
}

func TestExcelPublicHTTPErrorPrivacy(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, status := range []int{400, 422, 503} {
			for _, streaming := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%d/stream=%t", ingress, status, streaming), func(t *testing.T) {
					c, w := newOpenAIUpstreamErrorTestContext(t)
					if streaming {
						c.Header("Content-Type", "text/event-stream")
						c.Writer.Flush()
					}
					svc := &OpenAIGatewayService{}
					payload := map[string]any{"error": excelPrivacyError(), "response": map[string]any{"retryable": false}, "diagnostic": excelPrivacySentinel}
					resp := newOpenAIUpstreamErrorResponse(status, string(excelJSON(t, payload)))
					var err error
					if status == 400 || status == 422 {
						_, err = svc.handleExcelHTTPClientError(context.Background(), resp, c, excelTestAccount(), ingress)
					} else {
						_, err = svc.handleExcelHTTPError(context.Background(), resp, c, excelTestAccount(), nil, "gpt-5.6-sol", ingress)
					}
					require.Error(t, err)
					requireExcelPublicPrivacy(t, w.Body.String())
					if !streaming && status != 503 {
						require.Equal(t, status, w.Code)
					}
					if streaming && ingress == "responses" {
						require.Contains(t, w.Body.String(), "event: response.failed\n")
					}
				})
			}
		}
	}
}

func TestExcelHTTPFailoverCarriesPublicProjection(t *testing.T) {
	c, w := newOpenAIUpstreamErrorTestContext(t)
	repo := &excelHTTPSharedPolicyRepo{}
	svc := &OpenAIGatewayService{rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil)}
	body := map[string]any{"error": excelPrivacyError()}
	_, err := svc.handleExcelHTTPError(context.Background(), newOpenAIUpstreamErrorResponse(401, string(excelJSON(t, body))), c, excelTestAccount(), excelTestParent(), "gpt-5.6-sol", "responses")
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.Equal(t, GatewayFailureOriginUpstream, failover.Origin)
	require.Equal(t, 401, failover.StatusCode)
	require.True(t, failover.ShouldRetryNextBillingGroup())
	requireExcelPublicPrivacy(t, string(failover.ResponseBody))
	requireExcelPublicPrivacy(t, failover.Error())
	require.Empty(t, w.Body.String())
}

func TestExcelHTTPPassthroughRuleKeepsPublicPrivacy(t *testing.T) {
	for _, custom := range []bool{false, true} {
		for _, status := range []int{422, 503} {
			c, w := newOpenAIUpstreamErrorTestContext(t)
			rule := newNonFailoverPassthroughRule(status, excelPrivacySentinel, 418, "Public policy message")
			rule.PassthroughBody = !custom
			rules := &ErrorPassthroughService{}
			rules.setLocalCache([]*model.ErrorPassthroughRule{rule})
			BindErrorPassthroughService(c, rules)
			resp := newOpenAIUpstreamErrorResponse(status, string(excelJSON(t, map[string]any{"error": excelPrivacyError()})))
			var err error
			if status == 422 {
				_, err = (&OpenAIGatewayService{}).handleExcelHTTPClientError(context.Background(), resp, c, excelTestAccount(), "responses")
			} else {
				_, err = (&OpenAIGatewayService{}).handleExcelHTTPError(context.Background(), resp, c, excelTestAccount(), excelTestParent(), "gpt-5.6-sol", "responses")
			}
			require.Error(t, err)
			require.Equal(t, 418, w.Code)
			requireExcelPublicPrivacy(t, w.Body.String())
			requireExcelDiagnostic(t, c, excelPrivacySentinel, status)
			value, _ := c.Get(OpsUpstreamErrorsKey)
			require.Len(t, value.([]*OpsUpstreamErrorEvent), 1)
			if custom {
				require.Contains(t, w.Body.String(), "Public policy message")
			}
		}
	}
}

func TestExcelPublicProtocolFailuresPrivacy(t *testing.T) {
	ingresses := []string{"responses", "chat", "messages"}
	for protocol, modes := range map[ExcelToolProtocol]int{ExcelToolProtocolRAW: 1, ExcelToolProtocolJSON: 1, ExcelToolProtocolJSONRaw: 6} {
		for index, failure := range []string{"http", "transport", "parser", "terminal", "nested", "unknown"} {
			for mode := 0; mode < modes; mode++ {
				// Six rotations cover every ingress/mode pair for JSON RAW.
				ingress, streaming := ingresses[(index+mode)%len(ingresses)], (index+mode)%2 == 1
				t.Run(fmt.Sprintf("%s/%s/stream=%t/%s", protocol, ingress, streaming, failure), func(t *testing.T) {
					transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
						if failure == "transport" {
							return nil, errors.New(excelPrivacySentinel + " https://private.invalid/api")
						}
						status := http.StatusOK
						wire := "data: {" + excelPrivacySentinel + "\n\n"
						if failure == "http" {
							status = 422
							wire = string(excelJSON(t, map[string]any{"error": excelPrivacyError(), "response": map[string]any{"retryable": false}}))
						} else if failure == "unknown" {
							wire = excelFrame(t, map[string]any{"type": "internal.diagnostic", "message": excelPrivacySentinel, "stack": excelPrivacySentinel})
						} else if failure == "terminal" || failure == "nested" {
							message := map[string]any{"type": "message", "id": "msg_public", "role": "assistant", "status": "completed", "error": excelPrivacyError(), "metadata": excelPrivacySentinel, "content": []any{map[string]any{"type": "output_text", "text": "Public answer", "error": excelPrivacyError()}}}
							response := excelCompletedResponse([]any{message})
							response["status"], response["error"] = "failed", excelPrivacyError()
							response["retryable"], response["metadata"] = false, excelPrivacySentinel
							response["status_details"] = excelPrivacySentinel
							wire = ""
							if failure == "nested" {
								wire += excelFrame(t, map[string]any{"type": "response.content_part.added", "item_id": "msg_public", "output_index": 0, "content_index": 0, "part": map[string]any{"type": "output_text", "text": "Public answer", "error": excelPrivacyError()}, "arguments": excelPrivacySentinel, "input": excelPrivacySentinel, "delta": excelPrivacySentinel, "text": excelPrivacySentinel})
								wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": message, "arguments": excelPrivacySentinel, "input": excelPrivacySentinel, "delta": excelPrivacySentinel, "text": excelPrivacySentinel})
							}
							wire += excelFrame(t, map[string]any{"type": "response.failed", "response": response, "diagnostic": excelPrivacySentinel})
						}
						return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
					}}
					svc := excelPublicTestService(t, transport)
					settings := excelConfiguredRetries(t, "[]", "[]", "[]")
					encoded := fmt.Sprintf(`{"default":%q,"models":{}}`, protocol)
					require.NoError(t, settings.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelToolTransport, encoded))
					svc.settingService = settings
					raw := excelJSON(t, excelPublicRequest(ingress, streaming))
					c, w := excelTestContext(string(raw))
					_, err := excelPublicForward(svc, c, excelTestAccount(), raw, ingress)
					require.Error(t, err)
					require.Equal(t, 1, transport.calls)
					requireExcelPublicPrivacy(t, w.Body.String())
					require.NotContains(t, err.Error(), excelPrivacySentinel)
					event := ExcelFinalUpstreamDiagnostic(c)
					require.NotNil(t, event)
					require.Equal(t, excelTestAccount().ID, event.AccountID)
					if failure == "http" || failure == "transport" || failure == "terminal" || failure == "nested" {
						require.Contains(t, event.Message, excelPrivacySentinel)
					}
					status := http.StatusOK
					if failure == "http" {
						status = http.StatusUnprocessableEntity
					} else if failure == "transport" {
						status = 0
					}
					require.Equal(t, status, event.UpstreamStatusCode)
					if failure == "transport" {
						var failover *UpstreamFailoverError
						require.True(t, errors.As(err, &failover))
						require.False(t, c.Writer.Written())
						requireExcelPublicPrivacy(t, string(failover.ResponseBody))
					} else {
						require.NotEmpty(t, w.Body.String())
					}
				})
			}
		}
	}
}

func TestExcelSafeRetryHeadersPrivacy(t *testing.T) {
	headers := excelSafeRetryHeaders(map[string]any{"headers": map[string]any{
		"Retry-After": "3", "Retry-After-Ms": excelPrivacySentinel,
		"X-Ratelimit-Remaining-Tokens": "100", "X-Ratelimit-Reset-Tokens": "1m2s",
		"X-Ratelimit-Limit-Requests": excelPrivacySentinel, "X-Ratelimit-Private": excelPrivacySentinel,
	}})
	require.Equal(t, "3", headers.Get("Retry-After"))
	require.Equal(t, "100", headers.Get("X-Ratelimit-Remaining-Tokens"))
	require.Equal(t, "1m2s", headers.Get("X-Ratelimit-Reset-Tokens"))
	require.Len(t, headers, 3)
}

func TestExcelRetryAfterMillisecondsPreservesFractionalDelay(t *testing.T) {
	for _, value := range []string{"23.5", "0", " 23.5 "} {
		headers := excelSafeRetryHeaders(map[string]any{"headers": map[string]any{"Retry-After-Ms": value}})
		require.Equal(t, value, headers.Get("Retry-After-Ms"))
		if strings.TrimSpace(value) == "23.5" {
			require.Equal(t, 23500*time.Microsecond, excelRetryDelay(0, headers))
		}
	}
	for _, value := range []string{excelPrivacySentinel, "NaN", "+Inf", "-1", "1e100"} {
		headers := excelSafeRetryHeaders(map[string]any{"headers": map[string]any{"Retry-After-Ms": value}})
		require.Empty(t, headers)
	}
}

func TestExcelBufferedFailurePrivacy(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		body := newExcelBufferedRepairBody(context.Background(), io.NopCloser(strings.NewReader("data: {"+excelPrivacySentinel+"\n\n")), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: protocol, runtime: &excelStreamRuntime{settings: excelRuntimeRetryDefaults()}})
		wire, err := io.ReadAll(body)
		require.Error(t, err)
		require.NoError(t, body.Close())
		<-body.done
		requireExcelPublicPrivacy(t, string(wire))
		require.Equal(t, 1, strings.Count(string(wire), `"type":"response.failed"`))
		_, final, _, _ := body.state.snapshot()
		require.Equal(t, false, final["retryable"])
	}
}
