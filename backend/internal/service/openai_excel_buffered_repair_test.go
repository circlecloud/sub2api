package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func excelBufferedTestOptions(t *testing.T, tools []any) excelToolOptions {
	t.Helper()
	opts := excelTestJSONOptions(t, map[string]any{"tools": tools})
	settings := defaultOpenAIExcelSettings()
	settings.ProtocolRepairEnabled = true
	opts.runtime = &excelStreamRuntime{settings: settings, keepalive: time.Millisecond}
	return opts
}

func excelBufferedEvents(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	var events []map[string]any
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "data: ") {
			events = append(events, excelObject(t, []byte(strings.TrimPrefix(line, "data: "))))
		}
	}
	return events
}

func TestExcelBufferedRepairOrdinaryExtensions(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
		for _, ending := range []string{"success", "failed", "missing_usage", "eof", "identity_mismatch", "tool_payload", "unknown_builtin"} {
			t.Run(string(protocol)+"/"+ending, func(t *testing.T) {
				p := excelPolicyPrepared(t, map[string]any{"tools": []any{map[string]any{"type": "function", "name": "declared"}}}, OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{}})
				p.Protocol, p.options.Protocol = protocol, protocol
				encoded, err := excelEncodeToolOuter(protocol, strings.Repeat("a", 32), "private.extra", "custom", "EXTENSION_PRIVATE_INPUT")
				require.NoError(t, err)
				item := map[string]any{"type": "function_call", "name": "run_officejs", "id": "native_ext", "call_id": "call_ext", "status": "completed", "arguments": encoded}
				text := map[string]any{"type": "message", "id": "text_ext", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "ordinary text"}}}
				extension := map[string]any{"type": "response.other_progress", "output_index": 1, "item_id": "native_ext", "delta": "EXTENSION_PRIVATE_DELTA"}
				if ending == "identity_mismatch" {
					extension["output_index"] = 0
				}
				if ending == "tool_payload" {
					extension["arguments"] = "UNAUTHORIZED_EXTENSION_ARGUMENTS"
				}
				if ending == "unknown_builtin" {
					extension["type"] = "response.unknown_call.delta"
				}
				wire := fmt.Sprintf("event: response.future_progress\ndata: %s\n\n", excelJSON(t, extension))
				wire += excelFrame(t, map[string]any{"type": "response.future_event", "detail": "ordinary extension"})
				wire += excelFrame(t, earlyParityStart(item, 1)) + excelFrame(t, earlyParityDelta(item, 1, item["arguments"].(string)))
				wire += excelFixtureProtocolDoneFrames(t, item, 1)
				response := excelCompletedResponse([]any{text, item})
				typ := "response.completed"
				if ending == "failed" {
					typ = "response.failed"
					response["status"] = "failed"
					response["retryable"] = true
					response["error"] = map[string]any{"code": "rate_limit_exceeded", "message": "ordinary failure"}
				}
				if ending == "missing_usage" {
					delete(response, "usage")
				}
				if ending != "eof" {
					wire += excelFrame(t, map[string]any{"type": typ, "response": response})
				}
				settings := defaultOpenAIExcelSettings()
				settings.ProtocolRepairEnabled = true
				settings.RetryIntervals = []int{0}
				retries := 0
				p.options.runtime = &excelStreamRuntime{settings: settings, keepalive: time.Hour, retry: func(context.Context, http.Header) (io.ReadCloser, error) {
					retries++
					return nil, fmt.Errorf("unexpected retry")
				}}
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), p.catalog, t.Name(), time.Hour, false, p.options)
				defer body.Close()
				raw, readErr := io.ReadAll(body)
				<-body.done
				if ending == "success" {
					require.NoError(t, readErr, string(raw))
					require.Contains(t, string(raw), "event: response.future_progress\n")
					found := false
					for i, event := range excelBufferedEvents(t, raw) {
						require.Equal(t, float64(i), event["sequence_number"])
						if event["type"] == "response.other_progress" {
							found = true
							require.Equal(t, float64(1), event["output_index"])
							require.NotEqual(t, "native_ext", event["item_id"])
							require.Equal(t, "EXTENSION_PRIVATE_DELTA", event["delta"])
						}
					}
					require.True(t, found)
					require.Contains(t, string(raw), "ordinary extension")
					body.confirmDelivery(true)
				} else {
					require.Error(t, readErr)
					for _, secret := range []string{"EXTENSION_PRIVATE", "UNAUTHORIZED_EXTENSION_ARGUMENTS", "private.extra", "native_ext", "call_ext", "ordinary extension"} {
						require.NotContains(t, string(raw), secret)
					}
				}
				require.Zero(t, retries)
			})
		}
	}
}

func TestExcelBufferedRepairExtraToolsRemainPrivate(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
		for _, shape := range []string{"native_function", "native_custom", "wrapped_function", "wrapped_custom"} {
			for _, terminal := range []string{"success", "missing_usage", "failed", "eof"} {
				t.Run(string(protocol)+"/"+shape+"/"+terminal, func(t *testing.T) {
					p := excelPolicyPrepared(t, map[string]any{"tools": []any{map[string]any{"type": "function", "name": "declared"}}}, OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{}})
					p.options.Protocol, p.Protocol = protocol, protocol
					p.options.RequestNonce = strings.Repeat("a", 32)
					kind := "function"
					if strings.HasSuffix(shape, "custom") {
						kind = "custom"
					}
					item := excelPolicyCall(kind, "private.extra", "extra")
					field := "arguments"
					if kind == "custom" {
						field = "input"
						item[field] = "BUFFERED_EXTRA_PAYLOAD"
					} else {
						item[field] = `{"x":"BUFFERED_EXTRA_PAYLOAD"}`
					}
					if strings.HasPrefix(shape, "wrapped") {
						var payload any = map[string]any{"x": "BUFFERED_EXTRA_PAYLOAD"}
						if kind == "custom" {
							payload = "BUFFERED_EXTRA_PAYLOAD"
						}
						encoded, err := excelEncodeToolOuter(protocol, p.options.RequestNonce, "private.extra", kind, payload)
						require.NoError(t, err)
						item = map[string]any{"type": "function_call", "name": "run_officejs", "id": "item_extra", "call_id": "call_extra", "status": "completed", "arguments": encoded}
						field = "arguments"
					}
					settings := defaultOpenAIExcelSettings()
					settings.ProtocolRepairEnabled = true
					repairs := 0
					p.options.runtime = &excelStreamRuntime{settings: settings, keepalive: time.Hour, protocolRepair: func(context.Context, []byte) (io.ReadCloser, error) {
						repairs++
						return nil, fmt.Errorf("unexpected repair")
					}}
					wire := excelFrame(t, earlyParityStart(item, 0)) + excelFrame(t, earlyParityDelta(item, 0, item[field].(string)))
					eventType := "response.function_call_arguments.done"
					if item["type"] == "custom_tool_call" {
						eventType = "response.custom_tool_call_input.done"
					}
					wire += excelFrame(t, map[string]any{"type": eventType, "output_index": 0, "item_id": item["id"], field: item[field]})
					wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item})
					response := excelCompletedResponse([]any{item})
					if terminal == "missing_usage" {
						delete(response, "usage")
					}
					terminalType := "response.completed"
					if terminal == "failed" {
						terminalType = "response.failed"
						response["status"] = "failed"
						response["error"] = map[string]any{"message": "ordinary upstream failure"}
					}
					if terminal != "eof" {
						wire += excelFrame(t, map[string]any{"type": terminalType, "response": response})
					}
					body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), p.catalog, t.Name(), time.Hour, false, p.options)
					defer body.Close()
					raw, err := io.ReadAll(body)
					<-body.done
					if terminal == "success" {
						require.NoError(t, err)
						require.Contains(t, string(raw), "BUFFERED_EXTRA_PAYLOAD")
						body.confirmDelivery(true)
					} else {
						require.Error(t, err)
						for _, secret := range []string{"BUFFERED_EXTRA_PAYLOAD", "private.extra", "call_extra", "item_extra"} {
							require.NotContains(t, string(raw), secret)
						}
					}
					require.Zero(t, repairs)
				})
			}
		}
	}
}

func TestExcelBufferedRepairFinalHTTPFailureOwnsDiagnostic(t *testing.T) {
	opts := excelBufferedTestOptions(t, nil)
	opts.runtime.settings.RetryIntervals = []int{1}
	opts.runtime.settings.RetryStatusCodes = []int{429}
	calls := 0
	opts.runtime.retry = func(context.Context, http.Header) (io.ReadCloser, error) {
		calls++
		return nil, &excelRetryHTTPError{status: 503, receivedHTTP: true, body: []byte(`{"error":{"type":"server_error","message":"FINAL_HTTP_DIAGNOSTIC"},"response":{"retryable":false}}`)}
	}
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(excelExplicitFailure("429", "rate_limit_exceeded", "OLD_SSE_DIAGNOSTIC"))), nil, t.Name(), time.Hour, false, opts)
	defer body.Close()
	raw, err := io.ReadAll(body)
	require.Error(t, err)
	<-body.done
	require.Equal(t, 1, calls)
	require.NotContains(t, string(raw), "OLD_SSE_DIAGNOSTIC")
	require.Contains(t, string(raw), "FINAL_HTTP_DIAGNOSTIC")
	_, response, _, _ := body.state.snapshot()
	require.Equal(t, float64(503), excelNumber(response["error"].(map[string]any)["status_code"]))
	require.Equal(t, false, response["retryable"])
	require.Equal(t, 503, body.state.finalHTTPError.status)
	require.Contains(t, string(body.state.diagnosticBody), "FINAL_HTTP_DIAGNOSTIC")
	require.NotContains(t, string(body.state.diagnosticBody), "OLD_SSE_DIAGNOSTIC")
}

func TestExcelBufferedRepairPublishesCompleteMixedLifecycle(t *testing.T) {
	tools := []any{map[string]any{"type": "function", "name": "lookup"}, map[string]any{"type": "custom", "name": "patch"}}
	opts := excelBufferedTestOptions(t, tools)
	_, catalog, err := excelCanonicalTools(tools)
	require.NoError(t, err)
	output := []any{
		map[string]any{"type": "message", "id": "msg", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "answer", "annotations": []any{}}, map[string]any{"type": "refusal", "refusal": "refused"}}},
		map[string]any{"type": "reasoning", "id": "reason", "summary": []any{map[string]any{"type": "summary_text", "text": "summary"}}, "content": []any{map[string]any{"type": "reasoning_text", "text": "visible"}}, "encrypted_content": "opaque-ciphertext"},
		map[string]any{"type": "function_call", "id": "function", "call_id": "mixed_function", "name": "lookup", "arguments": `{"q":"ok"}`, "status": "completed"},
		map[string]any{"type": "custom_tool_call", "id": "custom", "call_id": "mixed_custom", "name": "patch", "input": "raw patch", "status": "completed"},
	}
	wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(output)})
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, opts)
	defer body.Close()
	raw, err := io.ReadAll(body)
	require.NoError(t, err)
	events := excelBufferedEvents(t, raw)
	counts := map[string]int{}
	for i, event := range events {
		require.Equal(t, float64(i), event["sequence_number"])
		counts[event["type"].(string)]++
		if delta, ok := event["delta"].(string); ok {
			require.NotContains(t, delta, "opaque-ciphertext")
		}
	}
	for _, typ := range []string{"response.created", "response.in_progress", "response.output_text.delta", "response.output_text.done", "response.refusal.delta", "response.refusal.done", "response.reasoning_summary_part.added", "response.reasoning_summary_text.delta", "response.reasoning_summary_text.done", "response.reasoning_summary_part.done", "response.reasoning_text.delta", "response.reasoning_text.done", "response.function_call_arguments.delta", "response.function_call_arguments.done", "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done", "response.completed"} {
		require.Equal(t, 1, counts[typ], typ)
	}
	require.Equal(t, 4, counts["response.output_item.added"])
	require.Equal(t, 4, counts["response.output_item.done"])
	final := events[len(events)-1]["response"].(map[string]any)
	require.Equal(t, "resp_excel", final["id"])
	for _, event := range events {
		if event["type"] == "response.output_item.done" {
			index := int(event["output_index"].(float64))
			require.Equal(t, final["output"].([]any)[index], event["item"])
		}
	}
}

func TestExcelBufferedRepairFailureDropsDraftAndRetainsUsage(t *testing.T) {
	for _, scenario := range []string{"unknown", "blank", "missing_terminal", "bad_schema", "item_limit"} {
		t.Run(scenario, func(t *testing.T) {
			tools := []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}}}}
			opts := excelBufferedTestOptions(t, tools)
			opts.runtime.settings.BlankDeltaThreshold = 2
			opts.runtime.settings.BlankDeltaAction = "complete_tools"
			_, catalog, err := excelCanonicalTools(tools)
			require.NoError(t, err)
			draft := map[string]any{"type": "message", "id": "draft", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "PRIVATE_DRAFT"}}}
			wire := excelFrame(t, map[string]any{"type": "response.in_progress", "response": map[string]any{"id": "resp_excel", "status": "in_progress", "usage": excelMeasuredUsage()}})
			output := []any{draft}
			switch scenario {
			case "unknown":
				output = append(output, excelNativeCall(t, map[string]any{"name": "unknown", "arguments": map[string]any{}}))
			case "bad_schema":
				output = append(output, excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": 1}}))
			case "blank":
				for i := 0; i < 2; i++ {
					wire += excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "draft", "content_index": 0, "delta": " "})
				}
			case "item_limit":
				for i := 0; i < 1024; i++ {
					output = append(output, map[string]any{"type": "message", "id": fmt.Sprint("item", i), "role": "assistant", "content": []any{}})
				}
			}
			if scenario != "missing_terminal" {
				wire += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(output)})
			}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, opts)
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.Error(t, err)
			<-body.done
			typ, response, usage, protocolErr := body.state.snapshot()
			require.Error(t, protocolErr)
			require.Equal(t, "response.failed", typ)
			require.Empty(t, response["output"])
			require.True(t, excelUsagePresent(usage))
			require.NotContains(t, string(raw), "PRIVATE_DRAFT")
			require.NotContains(t, string(raw), "response.created")
			require.NotContains(t, string(raw), "response.output_item.added")
		})
	}
}

func TestExcelBufferedRepairTerminalOwnsOtherErrorRetryHint(t *testing.T) {
	for _, tc := range []struct {
		name      string
		retryable bool
		usage     bool
		retried   bool
	}{{"explicit_denial", false, false, false}, {"measured_failure", true, true, false}, {"final_permission", true, false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			opts := excelBufferedTestOptions(t, nil)
			opts.runtime.settings.RetryIntervals = []int{0}
			calls := 0
			opts.runtime.retry = func(context.Context, http.Header) (io.ReadCloser, error) {
				calls++
				return io.NopCloser(strings.NewReader(excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})}))), nil
			}
			response := map[string]any{"id": "resp_excel", "status": "failed", "output": []any{}, "retryable": tc.retryable, "error": map[string]any{"code": "rate_limit_exceeded", "message": "terminal owns retry"}}
			if tc.usage {
				response["usage"] = excelMeasuredUsage()
			}
			wire := excelFrame(t, map[string]any{"type": "error", "code": "tool_code_decode_failed", "response": map[string]any{"retryable": true}}) + excelFrame(t, map[string]any{"type": "response.failed", "response": response})
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, opts)
			defer body.Close()
			_, err := io.ReadAll(body)
			if tc.retried {
				require.NoError(t, err)
				require.Equal(t, 1, calls)
			} else {
				require.Error(t, err)
				require.Zero(t, calls)
			}
			if tc.usage {
				_, _, usage, _ := body.state.snapshot()
				require.Equal(t, 100, excelUsage(usage).InputTokens)
			}
		})
	}
}

func TestExcelBufferedRepairConfirmedPartialUsagePreventsRetry(t *testing.T) {
	for _, usage := range []map[string]any{{"input_tokens": json.Number("7")}, {"input_tokens_details": map[string]any{"cached_tokens": json.Number("3")}}} {
		t.Run(excelDigest(usage)[:8], func(t *testing.T) {
			opts := excelBufferedTestOptions(t, nil)
			opts.runtime.settings.RetryIntervals = []int{0}
			opts.runtime.retry = func(context.Context, http.Header) (io.ReadCloser, error) {
				t.Fatal("confirmed usage prevents automatic replay")
				return nil, nil
			}
			wire := excelFrame(t, map[string]any{"type": "response.in_progress", "response": map[string]any{"id": "resp_excel", "status": "in_progress", "usage": usage}})
			wire += excelFrame(t, map[string]any{"type": "error", "code": "rate_limit_exceeded"})
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, opts)
			defer body.Close()
			_, err := io.ReadAll(body)
			require.Error(t, err)
			_, _, confirmed, _ := body.state.snapshot()
			require.True(t, excelUsagePresent(confirmed))
			require.Equal(t, excelUsage(excelConfirmedUsageProjection(usage)), excelUsage(confirmed))
		})
	}
}

func TestExcelBufferedRepairReservationBeforeBusinessPublication(t *testing.T) {
	tools := []any{map[string]any{"type": "function", "name": "lookup"}}
	opts := excelBufferedTestOptions(t, tools)
	_, catalog, err := excelCanonicalTools(tools)
	require.NoError(t, err)
	native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "reservation"}})
	_, records, _, err := prepareExcelOutput([]any{native}, catalog, opts)
	require.NoError(t, err)
	finish, err := excelToolReplay.beginBatch(t.Name(), records)
	require.NoError(t, err)
	defer finish(false)
	wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{native})})
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, opts)
	defer body.Close()
	raw, err := io.ReadAll(body)
	require.Error(t, err)
	require.NotContains(t, string(raw), "response.created")
	require.NotContains(t, string(raw), "response.output_item.added")
}

func TestExcelBufferedRepairReadCloseRollsBackReservation(t *testing.T) {
	tools := []any{map[string]any{"type": "function", "name": "lookup"}}
	opts := excelBufferedTestOptions(t, tools)
	_, catalog, err := excelCanonicalTools(tools)
	require.NoError(t, err)
	native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "internal"}})
	wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{native})})
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, opts)
	_, err = io.ReadAll(body)
	require.NoError(t, err)
	require.NoError(t, body.Close())
	_, cached := excelToolReplay.get(t.Name(), native["call_id"].(string))
	require.False(t, cached)
	_, records, _, err := prepareExcelOutput([]any{native}, catalog, opts)
	require.NoError(t, err)
	finish, err := excelToolReplay.beginBatch(t.Name(), records)
	require.NoError(t, err)
	finish(false)
}

func TestExcelBufferedRepairParentDeadlineAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
		defer cancel()
		r, w := io.Pipe()
		defer w.Close()
		source := &excelRepairTestBlockingBody{reader: r}
		opts := excelBufferedTestOptions(t, nil)
		opts.runtime.keepalive = 15 * time.Second
		body := newExcelStreamBodyWithOptions(ctx, source, nil, t.Name(), time.Hour, false, opts)
		defer body.Close()
		prefix := excelRepairTestFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "message", "content_index": 0, "delta": "private draft"})
		_, err := io.WriteString(w, prefix)
		require.NoError(t, err)
		raw, err := io.ReadAll(body)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		<-body.done
		require.True(t, source.closed.Load())
		require.NotContains(t, string(raw), "private draft")
		_, _, usage, protocolErr := body.state.snapshot()
		require.ErrorIs(t, protocolErr, context.DeadlineExceeded)
		require.Empty(t, usage)
	})
}

func TestExcelBufferedRepairUnknownEventDrainsToMeasuredTerminal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r, w := io.Pipe()
		defer w.Close()
		source := &excelRepairTestBlockingBody{reader: r}
		opts := excelBufferedTestOptions(t, nil)
		opts.runtime.keepalive = 15 * time.Second
		opts.runtime.settings.RetryIntervals = []int{0}
		retries := 0
		opts.runtime.retry = func(context.Context, http.Header) (io.ReadCloser, error) {
			retries++
			return nil, nil
		}
		body := newExcelStreamBodyWithOptions(ctx, source, nil, t.Name(), time.Hour, false, opts)
		defer body.Close()
		type result struct {
			raw []byte
			err error
		}
		done := make(chan result, 1)
		go func() {
			raw, err := io.ReadAll(body)
			done <- result{raw, err}
		}()
		wire := excelRepairTestFrame(t, map[string]any{"type": "response.in_progress", "response": map[string]any{"id": "resp_excel", "status": "in_progress"}})
		wire += excelRepairTestFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "message", "content_index": 0, "delta": "private draft"})
		wire += "event: response.unknown_tool_call\n\n"
		wire += excelRepairTestTerminal(t, "wrong_response", []any{}, excelRepairTestUsage(999, 9))
		_, err := io.WriteString(w, wire)
		require.NoError(t, err)
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		require.False(t, source.closed.Load())
		require.Empty(t, done)
		_, err = io.WriteString(w, excelRepairTestTerminal(t, "resp_excel", []any{}, excelRepairTestUsage(11, 3)))
		require.NoError(t, err)
		got := <-done
		<-body.done
		require.ErrorContains(t, got.err, "response.unknown_tool_call")
		require.NotContains(t, string(got.raw), "response.unknown_tool_call")
		require.NotContains(t, string(got.raw), "private draft")
		events := excelBufferedEvents(t, got.raw)
		require.Len(t, events, 1)
		require.Equal(t, "response.failed", events[0]["type"])
		_, _, usage, protocolErr := body.state.snapshot()
		require.ErrorContains(t, protocolErr, "response.unknown_tool_call")
		require.Equal(t, 11, excelUsage(usage).InputTokens)
		require.Zero(t, retries)
		require.True(t, source.closed.Load())
	})
}

func TestExcelBufferedRepairOriginalSSERetryUsesParentContext(t *testing.T) {
	opts := excelBufferedTestOptions(t, nil)
	opts.runtime.settings.RetryIntervals = []int{0}
	calls := 0
	opts.runtime.retry = func(ctx context.Context, _ http.Header) (io.ReadCloser, error) {
		calls++
		_, hasDeadline := ctx.Deadline()
		require.False(t, hasDeadline)
		response := excelCompletedResponse([]any{})
		response["usage"] = map[string]any{"input_tokens": json.Number("9007199254740993"), "output_tokens": json.Number("20")}
		return io.NopCloser(strings.NewReader(excelFrame(t, map[string]any{"type": "response.completed", "response": response}))), nil
	}
	wire := excelFrame(t, map[string]any{"type": "error", "code": "rate_limit_exceeded", "message": "retry"})
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, opts)
	defer body.Close()
	_, err := io.ReadAll(body)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	_, _, usage, protocolErr := body.state.snapshot()
	require.NoError(t, protocolErr)
	require.Equal(t, int(9007199254740993), excelUsage(usage).InputTokens)
}
