package service

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func excelFrame(t *testing.T, event map[string]any) string {
	return "data: " + string(excelJSON(t, event)) + "\n\n"
}
func excelMeasuredUsage() map[string]any {
	return map[string]any{"input_tokens": float64(100), "output_tokens": float64(20), "input_tokens_details": map[string]any{"cached_tokens": float64(40), "cache_write_tokens": float64(15)}, "output_tokens_details": map[string]any{"reasoning_tokens": float64(7)}}
}
func excelCompletedResponse(output []any) map[string]any {
	return map[string]any{"id": "resp_excel", "model": "gpt-5.6-sol", "status": "completed", "output": output, "usage": excelMeasuredUsage()}
}

func TestExcelNativeCustomStreamTerminalContract(t *testing.T) {
	for _, scenario := range []string{"terminal_only", "terminal_only_null_status", "empty_input", "missing_input_done", "terminal_revised", "terminal_missing_id", "published_repair_failure"} {
		t.Run(scenario, func(t *testing.T) {
			native := map[string]any{"type": "custom_tool_call", "name": "patch", "id": "native_custom", "call_id": "native_custom_call", "status": "completed", "input": "opaque"}
			catalog := excelTestCatalog(map[string]string{"patch": "custom"})
			opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true}
			repairs := 0
			if scenario == "published_repair_failure" {
				settings := defaultOpenAIExcelSettings()
				settings.ProtocolRepairEnabled = true
				opts.runtime = &excelStreamRuntime{settings: settings, protocolRepair: func(context.Context, []byte) (io.ReadCloser, error) {
					repairs++
					return nil, fmt.Errorf("unexpected repair")
				}}
			}
			if scenario == "empty_input" {
				native["input"] = ""
			}
			if scenario == "terminal_only_null_status" {
				native["status"] = nil
			}
			var wire string
			if scenario != "terminal_only" && scenario != "terminal_only_null_status" && scenario != "terminal_missing_id" {
				wire += excelFrame(t, earlyParityStart(native, 0))
				if native["input"] != "" {
					wire += excelFrame(t, earlyParityDelta(native, 0, native["input"].(string)))
				}
				if scenario != "missing_input_done" && scenario != "published_repair_failure" {
					wire += excelFrame(t, map[string]any{"type": "response.custom_tool_call_input.done", "output_index": 0, "item_id": native["id"], "input": native["input"]})
					wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
				}
			}
			final := cloneExcelObject(native)
			if scenario == "terminal_revised" {
				final["extension"] = "revised"
			}
			if scenario == "terminal_missing_id" {
				final["id"] = nil
			}
			wire += excelFrame(t, earlyParityCompleted(final))
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, opts)
			defer body.Close()
			raw, _ := io.ReadAll(body)
			<-body.done
			terminal, response, _, err := body.state.snapshot()
			if scenario == "terminal_only" || scenario == "terminal_only_null_status" || scenario == "empty_input" {
				require.NoError(t, err)
				require.Equal(t, "response.completed", terminal)
				require.True(t, excelJSONEqual([]any{native}, response["output"]))
				require.Equal(t, 1, strings.Count(string(raw), "event: response.output_item.added\n"))
				require.Equal(t, 1, strings.Count(string(raw), "event: response.custom_tool_call_input.done\n"))
				require.Equal(t, 1, strings.Count(string(raw), "event: response.output_item.done\n"))
			} else {
				require.Error(t, err)
				require.Equal(t, "response.failed", terminal)
				require.NotContains(t, string(raw), "event: response.completed")
				_, cached := excelToolReplay.get(t.Name(), "native_custom_call")
				require.False(t, cached)
			}
			require.Zero(t, repairs, "published custom content prohibits repair")
		})
	}
}

func TestExcelNativeCustomCompletionRetainedOnFailure(t *testing.T) {
	for _, tc := range []struct {
		name, ending string
		repair       bool
	}{
		{"ordinary_terminal_revised", "terminal_revised", false},
		{"repair_terminal_revised", "terminal_revised", true},
		{"repair_incomplete", "incomplete", true},
		{"repair_eof", "eof", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ending := tc.ending
			tools := []any{map[string]any{"type": "custom", "name": "patch"}}
			_, catalog, err := excelCanonicalTools(tools)
			require.NoError(t, err)
			opts := excelBufferedTestOptions(t, tools)
			opts.parallel = true
			opts.runtime.settings.ProtocolRepairEnabled = tc.repair
			repairs := 0
			opts.runtime.protocolRepair = func(context.Context, []byte) (io.ReadCloser, error) {
				repairs++
				return nil, fmt.Errorf("unexpected repair")
			}
			native := map[string]any{"type": "custom_tool_call", "name": "patch", "namespace": nil, "id": "retained_custom", "call_id": "retained_call", "status": "completed", "input": "trusted opaque", "extension": nil}
			unfinished := map[string]any{"type": "custom_tool_call", "name": "patch", "id": "unfinished_custom", "call_id": "unfinished_call", "status": "in_progress", "input": "unfinished opaque"}
			message := map[string]any{"type": "message", "id": "message_prefix", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "prefix", "annotations": []any{}}}}
			wire := excelFrame(t, earlyParityStart(native, 1)) + excelFrame(t, earlyParityDelta(native, 1, native["input"].(string)))
			wire += excelFrame(t, map[string]any{"type": "response.custom_tool_call_input.done", "output_index": 1, "item_id": native["id"], "input": native["input"]})
			wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 1, "item": native})
			wire += excelFrame(t, earlyParityStart(unfinished, 2)) + excelFrame(t, earlyParityDelta(unfinished, 2, unfinished["input"].(string)))
			if ending != "eof" {
				final := cloneExcelObject(native)
				if ending == "terminal_revised" {
					final["input"] = "conflicting opaque"
				}
				response := excelCompletedResponse([]any{message, final, unfinished})
				typ := "response.completed"
				if ending == "incomplete" {
					typ, response["status"] = "response.incomplete", "incomplete"
					response["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
					response["retryable"] = true
				}
				wire += excelFrame(t, map[string]any{"type": typ, "response": response})
			}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, opts)
			defer body.Close()
			raw, _ := io.ReadAll(body)
			<-body.done
			terminal, response, _, err := body.state.snapshot()
			require.Error(t, err)
			wantTerminal := "response.failed"
			wantOutput := []any{native}
			if ending == "incomplete" {
				wantTerminal, wantOutput = "response.incomplete", []any{message, native}
			}
			require.Equal(t, wantTerminal, terminal)
			require.True(t, excelJSONEqual(wantOutput, response["output"]), "unexpected retained output: %v", response["output"])
			require.Equal(t, true, response["partial"])
			require.Equal(t, false, response["retryable"])
			events := excelBufferedEvents(t, raw)
			require.NotEmpty(t, events)
			wireResponse := events[len(events)-1]["response"].(map[string]any)
			require.True(t, excelJSONEqual(wantOutput, wireResponse["output"]))
			done := 0
			for _, event := range events {
				if item, ok := event["item"].(map[string]any); ok && event["type"] == "response.output_item.done" && item["type"] == "custom_tool_call" {
					done++
					require.True(t, excelJSONEqual(native, item))
					require.Equal(t, float64(1), event["output_index"])
				}
			}
			require.Equal(t, 1, done, "delivered native completion must not be synthesized again")
			require.Zero(t, repairs)
			body.confirmDelivery(true)
			for _, callID := range []string{"retained_call", "unfinished_call"} {
				_, cached := excelToolReplay.get(t.Name(), callID)
				require.False(t, cached)
			}
		})
	}
}

func TestExcelStreamToolPublicationNameValidation(t *testing.T) {
	const name = "functions.exec"
	for _, kind := range []string{"function", "custom"} {
		for _, route := range []string{"direct", "transport"} {
			t.Run(fmt.Sprintf("%s/%s", kind, route), func(t *testing.T) {
				tools := excelTestNamespaceTools("functions.nested", map[string]any{"type": kind, "name": name})
				_, catalog, err := excelCanonicalTools(tools)
				require.NoError(t, err)
				field, typ, payload := "arguments", "function_call", `{"value":"private_payload"}`
				if kind == "custom" {
					field, typ, payload = "input", "custom_tool_call", "private_payload"
				}
				native := map[string]any{"type": typ, "name": name, "namespace": "functions.nested", "id": "private_item", "call_id": "private_call", "status": "completed", field: payload}
				if route != "direct" {
					envelope := map[string]any{"name": "functions.nested." + name, field: payload}
					if kind == "function" {
						envelope[field] = map[string]any{"value": "private_payload"}
					}
					code := string(excelJSON(t, envelope))
					native = excelNativeCall(t, map[string]any{})
					native["id"], native["call_id"] = "private_item", "private_call"
					native["arguments"] = earlyParityJSONArguments(t, code)
				}
				wireField, _ := excelCallField(native)
				text := native[wireField].(string)
				split := strings.Index(text, "private_payload")
				require.NotEqual(t, -1, split)
				wire := excelFrame(t, earlyParityStart(native, 0))
				wire += excelFrame(t, earlyParityDelta(native, 0, text[:split]))
				wire += excelFrame(t, earlyParityDelta(native, 0, text[split:]))
				if kind == "custom" && route == "direct" {
					wire += excelFrame(t, map[string]any{"type": "response.custom_tool_call_input.done", "output_index": 0, "item_id": native["id"], "input": native["input"]})
				} else {
					wire += excelFrame(t, map[string]any{"type": "response.function_call_arguments.done", "output_index": 0, "item_id": native["id"], "arguments": native["arguments"]})
				}
				wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
				wire += excelFrame(t, earlyParityCompleted(native))
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
				defer body.Close()
				raw, _ := io.ReadAll(body)
				<-body.done
				terminal, response, _, err := body.state.snapshot()
				require.NoError(t, err)
				require.Equal(t, "response.completed", terminal)
				output := response["output"].([]any)
				require.Len(t, output, 1)
				call := output[0].(map[string]any)
				require.Equal(t, name, call["name"])
				require.Equal(t, "functions.nested", call["namespace"])
				require.Equal(t, "private_call", call["call_id"])
				require.Equal(t, payload, call[field])
				require.NotContains(t, string(raw), "run_officejs")
			})
		}
	}
}

func TestExcelStreamUndeclaredNameFailureRetainsValidatedPrefix(t *testing.T) {
	for _, kind := range []string{"function", "custom"} {
		t.Run(kind, func(t *testing.T) {
			tools := excelTestNamespaceTools("functions", map[string]any{"type": kind, "name": "exec"})
			_, catalog, err := excelCanonicalTools(tools)
			require.NoError(t, err)
			field, typ, text := "arguments", "function_call", ` {"safe":9007199254740993} `
			if kind == "custom" {
				field, typ, text = "input", "custom_tool_call", "safe\r\n\\input"
			}
			native := map[string]any{"type": typ, "name": "exec", "namespace": "functions", "id": "fc_valid", "call_id": "call_valid", "status": "completed", field: text}
			invalid := map[string]any{"type": typ, "name": "unlisted.exec", "namespace": "functions", "id": "fc_invalid", "call_id": "call_invalid", "status": "completed", field: "private_payload"}
			if kind == "function" {
				invalid[field] = `{"private":"private_payload"}`
			} else {
				invalid = excelNativeCall(t, map[string]any{"name": "functions.unlisted.exec", "input": "private_payload"})
				invalid["id"], invalid["call_id"] = "fc_invalid", "call_invalid"
			}
			wire := excelFrame(t, earlyParityStart(native, 0)) + excelFrame(t, earlyParityDelta(native, 0, text))
			if kind == "custom" {
				wire += excelFrame(t, map[string]any{"type": "response.custom_tool_call_input.done", "output_index": 0, "item_id": native["id"], "input": text})
			}
			wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
			invalidField, _ := excelCallField(invalid)
			wire += excelFrame(t, earlyParityStart(invalid, 1)) + excelFrame(t, earlyParityDelta(invalid, 1, invalid[invalidField].(string)))
			wire += excelFrame(t, earlyParityCompleted(native, invalid))
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
			defer body.Close()
			raw, _ := io.ReadAll(body)
			<-body.done
			terminal, response, _, err := body.state.snapshot()
			require.Error(t, err, "terminal=%s response=%v", terminal, response)
			require.Equal(t, "response.failed", terminal)
			output := response["output"].([]any)
			require.Len(t, output, 1)
			call := output[0].(map[string]any)
			require.Equal(t, "exec", call["name"])
			require.Equal(t, "functions", call["namespace"])
			require.Equal(t, typ, call["type"])
			require.Equal(t, text, call[field])
			require.Equal(t, false, response["retryable"])
			require.NotContains(t, string(raw), "unlisted.exec")
			require.NotContains(t, string(raw), "private_payload")
			require.Contains(t, string(raw), "response.output_item.done")
			_, cached := excelToolReplay.get(t.Name(), call["call_id"].(string))
			require.False(t, cached)
		})
	}
}

func TestExcelStreamNamespacedBareNativePermissionGates(t *testing.T) {
	for _, permission := range []string{"none", "ambiguous", "wrong_namespace", "malformed_namespace", "unknown_qualified", "wrong_type"} {
		for _, phase := range []string{"created", "in_progress", "added", "terminal"} {
			t.Run(permission+"/"+phase, func(t *testing.T) {
				tools := excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"})
				request := map[string]any{"input": []any{map[string]any{"type": "additional_tools", "tools": tools}}}
				item := map[string]any{"type": "custom_tool_call", "name": "exec", "id": "private_item", "call_id": "private_call", "input": "private_payload", "status": "completed"}
				switch permission {
				case "none":
					request["tool_choice"] = "none"
				case "ambiguous":
					tools = append(tools, excelTestNamespaceTools("other", map[string]any{"type": "function", "name": "exec"})...)
				case "wrong_namespace":
					item["namespace"] = "other"
				case "malformed_namespace":
					item["namespace"] = 7
				case "unknown_qualified":
					item["name"] = "other.exec"
				case "wrong_type":
					item["type"], item["arguments"] = "function_call", "{}"
				}
				_, catalog, err := excelCanonicalTools(tools)
				require.NoError(t, err)
				opts := excelTestJSONOptions(t, request)
				wire := ""
				switch phase {
				case "created", "in_progress":
					wire += excelFrame(t, map[string]any{"type": "response." + phase, "response": map[string]any{"id": "interim", "status": "in_progress", "output": []any{item}}})
				case "added":
					wire += excelFrame(t, earlyParityStart(item, 0))
					wire += excelFrame(t, earlyParityDelta(item, 0, "private_payload"))
				}
				wire += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{item})})
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, opts)
				defer body.Close()
				output, err := io.ReadAll(body)
				require.NoError(t, err)
				<-body.done
				for _, secret := range []string{"private_item", "private_call", "private_payload", "event: response.completed"} {
					require.NotContains(t, string(output), secret)
				}
				terminal, _, _, err := body.state.snapshot()
				require.Error(t, err)
				require.Equal(t, "response.failed", terminal)
				_, exists := excelToolReplay.get(t.Name(), "private_call")
				require.False(t, exists)
			})
		}
	}
}

func TestExcelStreamNativeSearchCallOrder(t *testing.T) {
	for _, status := range []string{"completed", "failed", "incomplete"} {
		for _, buffered := range []bool{false, true} {
			t.Run(status+map[bool]string{true: "/buffered", false: "/stream"}[buffered], func(t *testing.T) {
				search := func(id string) map[string]any {
					return map[string]any{"type": "web_search_call", "id": id, "status": "completed", "action": map[string]any{"type": "search", "query": id}}
				}
				first, last := search("search_first"), search("search_last")
				one := excelTestDirectCall("lookup", "call_one", `{"q":"one"}`)
				two := excelTestDirectCall("lookup", "call_two", `{"q":"two"}`)
				message := map[string]any{"type": "message", "id": "message_last", "status": "completed", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "done"}}}
				output := []any{first, one, two, last, message}
				wire := excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": first})
				wire += excelFrame(t, map[string]any{"type": "response.web_search_call.searching", "output_index": 3, "item_id": "search_last"})
				for i := 1; i < len(output); i++ {
					wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": i, "item": output[i]})
				}
				response := excelCompletedResponse(output)
				response["status"] = status
				wire += excelFrame(t, map[string]any{"type": "response." + status, "response": response})
				opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true, suppressFailedToolRetention: buffered}
				catalog := excelTestCatalog(map[string]string{"lookup": "function"})
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, opts)
				defer body.Close()
				data, err := io.ReadAll(body)
				require.NoError(t, err)
				<-body.done
				terminal, final, _, stateErr := body.state.snapshot()
				require.Equal(t, "response."+status, terminal)
				if status == "completed" {
					require.NoError(t, stateErr)
				} else {
					require.Error(t, stateErr)
				}
				want, _, _, err := prepareExcelOutput(output, catalog, opts)
				require.NoError(t, err)
				if buffered && status != "completed" {
					want = []any{first, last, message}
				}
				require.JSONEq(t, string(excelJSON(t, want)), string(excelJSON(t, final["output"])))
				searchStatusSeen := false
				for _, line := range strings.Split(string(data), "\n") {
					if !strings.HasPrefix(line, "data: {") {
						continue
					}
					event := excelObject(t, []byte(strings.TrimPrefix(line, "data: ")))
					if event["type"] == "response.web_search_call.searching" {
						require.Equal(t, float64(3), event["output_index"])
						searchStatusSeen = true
					}
					if event["type"] == "response.output_item.done" {
						item := event["item"].(map[string]any)
						if item["id"] == "search_first" {
							require.Equal(t, float64(0), event["output_index"])
						}
						if item["id"] == "search_last" {
							require.Equal(t, float64(3), event["output_index"])
						}
						if item["id"] == "message_last" {
							require.Equal(t, float64(4), event["output_index"])
						}
					}
				}
				require.True(t, searchStatusSeen)
			})
		}
	}
}

func TestExcelStreamNativeSearchLifecycle(t *testing.T) {
	for _, directory := range []string{"absent", "empty", "mixed", "none"} {
		for _, status := range []string{"completed", "failed", "incomplete", "cancelled"} {
			t.Run(directory+"/"+status, func(t *testing.T) {
				rawRequest := map[string]any{}
				if directory == "empty" {
					rawRequest["tools"] = []any{}
				}
				if directory == "mixed" || directory == "none" {
					rawRequest["tools"] = []any{map[string]any{"type": "function", "name": "lookup"}}
				}
				if directory == "none" {
					rawRequest["tool_choice"] = "none"
				}
				_, catalog, err := excelCanonicalTools(rawRequest["tools"])
				require.NoError(t, err)
				search := map[string]any{"type": "web_search_call", "id": "search_native", "status": "completed", "action": map[string]any{"type": "search", "query": "weather", "sources": []any{map[string]any{"type": "url", "url": "https://example.com/source"}}}}
				message := map[string]any{"type": "message", "id": "msg", "status": "completed", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "answer", "annotations": []any{map[string]any{"type": "url_citation", "url": "https://example.com/source", "title": "source", "start_index": 0, "end_index": 6}}}}}
				output := []any{search, message}
				wire := ""
				for _, phase := range []string{"created", "in_progress"} {
					wire += excelFrame(t, map[string]any{"type": "response." + phase, "response": map[string]any{"output": output, "tools": []any{"upstream"}}})
				}
				for _, phase := range []string{"in_progress", "searching", "completed"} {
					wire += excelFrame(t, map[string]any{"type": "response.web_search_call." + phase, "output_index": 0, "item_id": "search_native"})
				}
				for index, item := range output {
					for _, phase := range []string{"added", "done"} {
						wire += excelFrame(t, map[string]any{"type": "response.output_item." + phase, "output_index": index, "item": item})
					}
				}
				response := excelCompletedResponse(output)
				response["status"] = status
				response["tools"] = []any{"upstream"}
				if status == "failed" {
					response["error"] = map[string]any{"code": "original", "message": "original failure"}
				}
				if status == "incomplete" {
					response["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
				}
				wire += excelFrame(t, map[string]any{"type": "response." + status, "response": response})
				body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, excelTestJSONOptions(t, rawRequest))
				defer body.Close()
				data, err := io.ReadAll(body)
				require.NoError(t, err)
				<-body.done
				terminal, final, _, finalErr := body.state.snapshot()
				wantStatus := status
				if directory == "none" && status == "completed" {
					wantStatus = "failed"
				}
				require.Equal(t, "response."+wantStatus, terminal)
				if wantStatus == "completed" {
					require.NoError(t, finalErr)
				} else {
					require.Error(t, finalErr)
				}
				if directory == "none" {
					require.NotContains(t, string(data), "search_native")
					require.JSONEq(t, string(excelJSON(t, []any{message})), string(excelJSON(t, final["output"])))
				} else {
					require.Contains(t, string(data), "response.web_search_call.searching")
					require.JSONEq(t, string(excelJSON(t, output)), string(excelJSON(t, final["output"])))
				}
				if status != "completed" {
					if status == "failed" {
						require.Equal(t, excelSafeErrorDetail(response), final["error"])
						require.Contains(t, string(data), "original failure")
						require.Contains(t, string(body.state.diagnosticBody), "original failure")
					} else {
						require.Equal(t, response["error"], final["error"])
					}
					require.Equal(t, response["incomplete_details"], final["incomplete_details"])
				}
				require.Equal(t, cloneExcelTools(excelTestJSONOptions(t, rawRequest).declared), final["tools"])
				snapshots := 0
				for _, line := range strings.Split(string(data), "\n") {
					if !strings.HasPrefix(line, "data: {") {
						continue
					}
					event := excelObject(t, []byte(strings.TrimPrefix(line, "data: ")))
					if event["type"] == "response.created" || event["type"] == "response.in_progress" {
						interim := event["response"].(map[string]any)
						require.JSONEq(t, string(excelJSON(t, []any{message})), string(excelJSON(t, interim["output"])))
						snapshots++
					}
				}
				require.Equal(t, 2, snapshots)
			})
		}
	}
}

func TestExcelStreamOutputPermissions(t *testing.T) {
	for _, permission := range []string{"absent", "empty", "none", "file_search_call", "computer_call", "code_interpreter_call", "image_generation_call", "mcp_call", "local_shell_call"} {
		for _, stage := range []string{"created", "in_progress", "added", "done", "delta_first", "status_first", "terminal", "eof"} {
			for _, status := range []string{"completed", "failed", "incomplete", "cancelled"} {
				t.Run(permission+"/"+stage+"/"+status, func(t *testing.T) {
					catalog := excelToolCatalog(nil)
					opts := excelToolOptions{Protocol: ExcelToolProtocolJSON}
					kind, prefix := "function_call", "response.function_call_arguments"
					if permission == "empty" {
						catalog = excelToolCatalog{}
					}
					if permission == "none" || strings.HasSuffix(permission, "_call") {
						catalog = excelTestCatalog(map[string]string{"lookup": "function"})
					}
					if permission == "none" {
						opts.toolsDisabled = true
					}
					if strings.HasSuffix(permission, "_call") {
						kind, prefix = permission, "response."+permission
					}
					call := map[string]any{"type": kind, "id": "secret_tool_id", "call_id": "secret_call_id", "name": "lookup", "arguments": "secret_arguments", "status": "completed"}
					text := map[string]any{"type": "message", "id": "message_safe", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "safe answer"}, map[string]any{"type": "refusal", "refusal": "safe refusal"}}}
					reasoning := map[string]any{"type": "reasoning", "id": "reasoning_safe", "summary": []any{map[string]any{"type": "summary_text", "text": "safe summary"}}, "content": []any{map[string]any{"type": "reasoning_text", "text": "safe reasoning"}}, "encrypted_content": "safe_encrypted"}
					wire := ""
					toolEvent := ""
					switch stage {
					case "created", "in_progress":
						wire += excelFrame(t, map[string]any{"type": "response." + stage, "response": map[string]any{"status": "in_progress", "output": []any{text, reasoning, call}}})
					case "added", "done", "eof":
						event := stage
						if stage == "eof" {
							event = "added"
						}
						wire += excelFrame(t, map[string]any{"type": "response.output_item." + event, "output_index": 2, "item": call})
					case "delta_first", "status_first":
						suffix := ".delta"
						if stage == "status_first" {
							suffix = ".in_progress"
						}
						toolEvent = prefix + suffix
						wire += excelFrame(t, map[string]any{"type": toolEvent, "item_id": "secret_tool_id", "delta": "secret_arguments"})
					}
					if stage == "eof" {
						wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": text})
						wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 1, "item": reasoning})
					}
					if stage != "eof" {
						response := excelCompletedResponse([]any{text, reasoning, call})
						response["status"] = status
						if status != "completed" {
							response["error"] = map[string]any{"message": "original failure"}
							response["incomplete_details"] = map[string]any{"reason": "original reason"}
						}
						wire += excelFrame(t, map[string]any{"type": "response." + status, "response": response})
					}
					body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, opts)
					defer body.Close()
					raw, err := io.ReadAll(body)
					if toolEvent != "" && !excelLegalSSEEvent(toolEvent) {
						// Event types outside the Excel SSE allowlist fail the stream
						// before any tool payload can be published.
						require.ErrorContains(t, err, "unsupported Excel SSE event type")
						<-body.done
						for _, secret := range []string{"secret_tool_id", "secret_call_id", "secret_arguments", "event: response.completed"} {
							require.NotContains(t, string(raw), secret)
						}
						return
					}
					if stage == "delta_first" && (permission == "absent" || permission == "empty") {
						require.ErrorContains(t, err, "invalid_native_identity")
						<-body.done
						for _, secret := range []string{"secret_tool_id", "secret_call_id", "secret_arguments", "event: response.completed"} {
							require.NotContains(t, string(raw), secret)
						}
						terminal, _, usage, stateErr := body.state.snapshot()
						require.Equal(t, "response.failed", terminal)
						require.Error(t, stateErr)
						require.Empty(t, usage)
						return
					}
					require.NoError(t, err)
					<-body.done
					for _, secret := range []string{"secret_tool_id", "secret_call_id", "secret_arguments", "event: response.completed"} {
						require.NotContains(t, string(raw), secret)
					}
					terminal, response, usage, err := body.state.snapshot()
					require.Error(t, err)
					want := status
					if want == "completed" || stage == "eof" {
						want = "failed"
					}
					require.Equal(t, "response."+want, terminal)
					require.Len(t, response["output"], 2)
					for _, safe := range []string{"safe answer", "safe refusal", "safe summary", "safe reasoning"} {
						require.Contains(t, string(raw), safe)
					}
					// The local failure terminal uses the public text projection, so
					// opaque reasoning state is visible only from earlier snapshots.
					if stage == "created" || stage == "in_progress" || stage == "eof" {
						require.Contains(t, string(raw), "safe_encrypted")
					} else {
						require.NotContains(t, string(raw), "safe_encrypted")
					}
					if stage != "eof" {
						require.NotEmpty(t, usage)
						if status != "completed" {
							require.Contains(t, string(raw), "original failure")
							require.Contains(t, string(raw), "original reason")
							require.Contains(t, string(body.state.diagnosticBody), "original failure")
							require.Contains(t, string(body.state.diagnosticBody), "original reason")
						}
					}
					_, replayed := excelToolReplay.get(t.Name(), "secret_call_id")
					require.False(t, replayed)
				})
			}
		}
	}
}

func TestExcelBlankCompletionRejectsUnauthorizedSibling(t *testing.T) {
	call := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{}})
	wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": call})
	wire += excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 1, "item": map[string]any{"type": "file_search_call", "id": "secret_builtin"}})
	wire += excelFrame(t, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "item_id": call["id"], "delta": ""})
	counts := 0
	opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: &excelStreamRuntime{settings: OpenAIExcelSettings{BlankDeltaThreshold: 1, BlankDeltaAction: "complete_tools"}, count: func([]any) (map[string]any, error) { counts++; return excelMeasuredUsage(), nil }}}
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, opts)
	defer body.Close()
	raw, err := io.ReadAll(body)
	require.Error(t, err)
	require.Zero(t, counts)
	require.NotContains(t, string(raw), "secret_builtin")
	require.NotContains(t, string(raw), "event: response.completed")
	_, replayed := excelToolReplay.get(t.Name(), call["call_id"].(string))
	require.False(t, replayed)
}

func TestExcelBlockedToolBlankLimit(t *testing.T) {
	for _, withID := range []bool{true, false} {
		t.Run(fmt.Sprint(withID), func(t *testing.T) {
			wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "file_search_call", "id": "secret_builtin"}})
			for i := 0; i < 3; i++ {
				event := map[string]any{"type": "response.function_call_arguments.delta", "delta": " "}
				if withID {
					event["item_id"] = "secret_builtin"
				}
				wire += excelFrame(t, event)
			}
			counts := 0
			opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: &excelStreamRuntime{settings: OpenAIExcelSettings{BlankDeltaThreshold: 2, BlankDeltaAction: "complete_tools"}, count: func([]any) (map[string]any, error) { counts++; return excelMeasuredUsage(), nil }}}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, opts)
			defer body.Close()
			raw, err := io.ReadAll(body)
			if withID {
				require.ErrorContains(t, err, "upstream_blank_delta_limit")
			} else {
				require.ErrorContains(t, err, "invalid_native_identity")
			}
			require.Zero(t, counts)
			require.False(t, body.state.localUsage)
			require.NotContains(t, string(raw), "secret_builtin")
			require.NotContains(t, string(raw), "event: response.completed")
		})
	}
}

func TestExcelSnapshotPermissionFailureDoesNotRetry(t *testing.T) {
	for _, kind := range []string{"created", "in_progress"} {
		t.Run(kind, func(t *testing.T) {
			wire := excelFrame(t, map[string]any{"type": "response." + kind, "response": map[string]any{"output": []any{map[string]any{"type": "file_search_call", "id": "secret_builtin"}}}})
			wire += excelFrame(t, map[string]any{"type": "error", "error": map[string]any{"code": "rate_limit_exceeded"}})
			retries := 0
			opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, runtime: &excelStreamRuntime{settings: OpenAIExcelSettings{RetryIntervals: []int{1}, RetrySSEErrorCodes: []string{"rate_limit_exceeded"}}, retry: func(context.Context, http.Header) (io.ReadCloser, error) {
				retries++
				return io.NopCloser(strings.NewReader(excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})}))), nil
			}}}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, opts)
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			require.Zero(t, retries)
			_, _, _, err = body.state.snapshot()
			require.Error(t, err)
			require.NotContains(t, string(raw), "secret_builtin")
			require.NotContains(t, string(raw), "event: response.completed")
		})
	}
}

func TestExcelFailedOutputRetainsPublishedTools(t *testing.T) {
	for _, ending := range []string{"eof", "failed", "completed"} {
		t.Run(ending, func(t *testing.T) {
			call := excelTestDirectCall("lookup", "safe_call", `{"q":"safe"}`)
			text := map[string]any{"type": "message", "id": "text_safe", "content": []any{map[string]any{"type": "output_text", "text": "safe answer"}}}
			denied := map[string]any{"type": "file_search_call", "id": "secret_builtin"}
			wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": call}) + excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": call})
			wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 1, "item": text})
			wire += excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 2, "item": denied})
			if ending != "eof" {
				response := excelCompletedResponse([]any{call, text, denied})
				response["status"] = ending
				wire += excelFrame(t, map[string]any{"type": "response." + ending, "response": response})
			}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			terminal, response, _, err := body.state.snapshot()
			require.Error(t, err)
			require.Equal(t, "response.failed", terminal)
			output := response["output"].([]any)
			require.Len(t, output, 2)
			published := output[0].(map[string]any)
			require.Equal(t, "function_call", published["type"])
			require.Equal(t, "lookup", published["name"])
			require.Equal(t, "message", output[1].(map[string]any)["type"])
			require.Contains(t, string(raw), "safe answer")
			require.NotContains(t, string(raw), "secret_builtin")
			require.NotContains(t, string(raw), "event: response.completed")
			_, replayed := excelToolReplay.get(t.Name(), published["call_id"].(string))
			require.False(t, replayed)
		})
	}
}

func TestExcelFailureDoesNotCompleteAddedTool(t *testing.T) {
	call := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{}})
	call["arguments"] = ""
	call["status"] = "in_progress"
	wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": call})
	response := excelCompletedResponse([]any{call})
	response["status"] = "failed"
	wire += excelFrame(t, map[string]any{"type": "response.failed", "response": response})
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
	defer body.Close()
	raw, err := io.ReadAll(body)
	require.NoError(t, err)
	terminal, response, _, err := body.state.snapshot()
	require.Error(t, err)
	require.Equal(t, "response.failed", terminal)
	require.Empty(t, response["output"])
	require.NotContains(t, string(raw), "event: response.output_item.done")
	require.NotContains(t, string(raw), "event: response.completed")
	_, replayed := excelToolReplay.get(t.Name(), call["call_id"].(string))
	require.False(t, replayed)
}

func TestExcelToolDoneWriteFailureDoesNotPublishTerminal(t *testing.T) {
	call := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{}})
	catalog := excelTestCatalog(map[string]string{"lookup": "function"})
	calls, _, err := decodeExcelToolBatch(call, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
	require.NoError(t, err)
	wire := excelFrame(t, earlyParityStart(call, 0)) + excelFrame(t, earlyParityDelta(call, 0, call["arguments"].(string))) + excelFixtureProtocolDoneFrames(t, call, 0)
	response := excelCompletedResponse([]any{call})
	wire += excelFrame(t, map[string]any{"type": "response.completed", "response": response})
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
	defer body.Close()
	var delivered strings.Builder
	for !strings.HasSuffix(delivered.String(), "event: response.output_item.done\n") {
		var b [1]byte
		_, err := body.Read(b[:])
		require.NoError(t, err)
		delivered.WriteByte(b[0])
	}
	require.NoError(t, body.PipeReader.CloseWithError(io.ErrClosedPipe))
	<-body.done
	terminal, final, _, err := body.state.snapshot()
	require.Error(t, err)
	// A delivery failure is published as a gateway-owned failure, never as the
	// upstream completed terminal.
	require.Equal(t, "response.failed", terminal)
	require.Equal(t, "failed", final["status"])
	for _, call := range calls {
		_, replayed := excelToolReplay.get(t.Name(), call["call_id"].(string))
		require.False(t, replayed)
	}
}

func TestExcelSSEEventTypeContract(t *testing.T) {
	for _, tc := range []struct {
		name, event string
		payload     map[string]any
		valid       bool
	}{
		{"missing", "response.completed", map[string]any{"response": excelCompletedResponse([]any{})}, true},
		{"matching", "response.completed", map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})}, true},
		{"conflicting", "response.failed", map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})}, false},
		{"unsupported_tool_event", "response.invented_tool", map[string]any{"response": excelCompletedResponse([]any{})}, false},
		{"null", "response.completed", map[string]any{"type": nil, "response": excelCompletedResponse([]any{})}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := "event: " + tc.event + "\r\ndata: " + string(excelJSON(t, tc.payload)) + "\r\n\r\n"
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			defer body.Close()
			raw, err := io.ReadAll(body)
			if tc.valid {
				require.NoError(t, err)
				require.Contains(t, string(raw), "response.completed")
			} else {
				require.Error(t, err)
				require.NotContains(t, string(raw), "event: response.completed")
			}
		})
	}
}

func TestExcelStreamToolsPreserveIndexAndUsage(t *testing.T) {
	native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "ok"}})
	text := map[string]any{"type": "message", "id": "msg_1", "status": "completed", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "checking"}}}
	source := excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg_1", "delta": "checking"})
	source += excelFrame(t, earlyParityStart(native, 1)) + excelFrame(t, earlyParityDelta(native, 1, native["arguments"].(string))) + excelFixtureProtocolDoneFrames(t, native, 1)
	source += strings.TrimRight(excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{text, native})}), "\n")
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
	defer body.Close()
	raw, err := io.ReadAll(body)
	require.NoError(t, err)
	<-body.done
	require.Contains(t, string(raw), `"output_index":1`)
	require.Contains(t, string(raw), `"name":"lookup"`)
	require.NotContains(t, string(raw), "run_officejs")
	require.Less(t, strings.Index(string(raw), "checking"), strings.Index(string(raw), "response.function_call_arguments.delta"))
	terminal, _, usage, err := body.state.snapshot()
	require.NoError(t, err)
	require.Equal(t, "response.completed", terminal)
	tokens := excelUsage(usage)
	require.Equal(t, 100, tokens.InputTokens)
	require.Equal(t, 15, tokens.CacheCreationInputTokens)
	require.Equal(t, 40, tokens.CacheReadInputTokens)
	require.Equal(t, 7, tokens.ThinkingTokens)
}

func TestExcelStreamTerminalSemantics(t *testing.T) {
	for _, typ := range []string{"response.completed", "response.failed", "response.incomplete"} {
		t.Run(typ, func(t *testing.T) {
			response := excelCompletedResponse([]any{})
			response["status"] = strings.TrimPrefix(typ, "response.")
			source := excelFrame(t, map[string]any{"type": typ, "response": response})
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			<-body.done
			terminal, _, _, protocolErr := body.state.snapshot()
			require.Equal(t, typ, terminal)
			require.Contains(t, string(raw), typ)
			if typ == "response.completed" {
				require.NoError(t, protocolErr)
			} else {
				require.Error(t, protocolErr)
			}
		})
	}
	missing := excelCompletedResponse([]any{})
	delete(missing, "usage")
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(excelFrame(t, map[string]any{"type": "response.completed", "response": missing}))), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
	defer body.Close()
	raw, err := io.ReadAll(body)
	require.ErrorContains(t, err, "missing valid usage")
	require.Contains(t, string(raw), excelPublicFailureMessage)
	require.NotContains(t, string(raw), "missing valid usage")
	require.NotContains(t, string(raw), `event: response.completed`)
}

func TestExcelStreamTextEOFRequiresMeasuredTerminal(t *testing.T) {
	for _, phase := range []string{"final_answer", "commentary"} {
		t.Run(phase, func(t *testing.T) {
			item := map[string]any{"type": "message", "id": "msg", "status": "completed", "phase": phase}
			source := excelFrame(t, map[string]any{"type": "response.created", "response": excelCompletedResponse([]any{})}) + excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": item}) + strings.TrimRight(excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item}), "\n")
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.ErrorContains(t, err, "without a terminal response")
			require.NotContains(t, string(raw), "event: response.completed")
			<-body.done
			terminal, _, usage, stateErr := body.state.snapshot()
			require.Equal(t, "response.failed", terminal)
			require.Equal(t, 1, strings.Count(string(raw), "event: response.failed\n"))
			require.Contains(t, string(raw), excelPublicFailureMessage)
			require.NotContains(t, string(raw), "without a terminal response")
			require.True(t, body.state.gatewayFailure)
			require.Empty(t, usage, "interim usage cannot become final usage at EOF")
			require.ErrorContains(t, stateErr, "without a terminal response")
		})
	}
}

func TestExcelStreamRejectsMultipleNativeCalls(t *testing.T) {
	a := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{}})
	b := cloneExcelObject(a)
	b["id"] = "fc_two"
	b["call_id"] = "call_two"
	source := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{a, b})})
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), excelTestCatalog(map[string]string{"lookup": "function"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
	defer body.Close()
	raw, err := io.ReadAll(body)
	require.ErrorContains(t, err, "multiple")
	require.NotContains(t, string(raw), "run_officejs")
	require.NotContains(t, string(raw), "event: response.completed")
}

func TestExcelParallelStreamMemberPublicationAndAtomicReplay(t *testing.T) {
	for _, ending := range []string{"completed", "failed", "incomplete", "cancelled", "invalid_later", "missing_usage", "eof"} {
		t.Run(ending, func(t *testing.T) {
			scope := t.Name() + time.Now().String()
			a := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{}})
			c := excelNativeCall(t, map[string]any{"name": "patch", "input": "raw"})
			c["id"], c["call_id"] = "fc_custom", "call_custom"
			b := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{}})
			b["id"] = "fc_two"
			b["call_id"] = "call_two"
			text := map[string]any{"id": "msg_middle", "type": "message", "status": "completed", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "between"}}}
			source := excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "resp", "status": "in_progress", "output": []any{}}})
			for index, native := range []map[string]any{a, c} {
				source += excelFrame(t, earlyParityStart(native, index)) + excelFrame(t, earlyParityDelta(native, index, native["arguments"].(string))) + excelFixtureProtocolDoneFrames(t, native, index)
			}
			source += excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 2, "item": text}) + excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 2, "item_id": "msg_middle", "delta": "between"}) + excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 2, "item": text})
			response := excelCompletedResponse([]any{a, c, text, b})
			terminal := ending
			if ending == "invalid_later" {
				b["name"] = "native_unsupported"
				terminal = "completed"
			}
			if ending == "missing_usage" {
				delete(response, "usage")
				terminal = "completed"
			}
			response["status"] = terminal
			if ending != "eof" {
				if ending == "completed" {
					source += excelFrame(t, earlyParityStart(b, 3)) + excelFrame(t, earlyParityDelta(b, 3, b["arguments"].(string))) + excelFixtureProtocolDoneFrames(t, b, 3)
				}
				source += excelFrame(t, map[string]any{"type": "response." + terminal, "response": response})
			}
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), excelTestCatalog(map[string]string{"lookup": "function", "patch": "custom"}), scope, time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
			defer body.Close()
			raw, err := io.ReadAll(body)
			<-body.done
			require.NotContains(t, string(raw), "run_officejs")
			if ending != "completed" {
				require.NotContains(t, string(raw), "response.function_call_arguments.done")
				require.NotContains(t, string(raw), "response.custom_tool_call_input.done")
				require.NotContains(t, string(raw), "event: response.completed")
				_, _, _, stateErr := body.state.snapshot()
				require.Error(t, stateErr)
				for _, native := range []map[string]any{a, c, b} {
					_, cached := excelToolReplay.get(scope, native["call_id"].(string))
					require.False(t, cached)
				}
				return
			}
			require.NoError(t, err)
			_, final, _, stateErr := body.state.snapshot()
			require.NoError(t, stateErr)
			require.Len(t, final["output"], 4)
			sequence := 0
			indexes := map[string]int{}
			for _, line := range strings.Split(string(raw), "\n") {
				if !strings.HasPrefix(line, "data: ") {
					continue
				}
				event := excelObject(t, []byte(strings.TrimPrefix(line, "data: ")))
				require.Equal(t, float64(sequence), event["sequence_number"])
				sequence++
				if event["type"] == "response.output_item.done" {
					item := event["item"].(map[string]any)
					indexes[item["id"].(string)] = int(event["output_index"].(float64))
				}
				if event["type"] == "response.output_text.delta" {
					require.Equal(t, float64(2), event["output_index"])
				}
			}
			for i, item := range final["output"].([]any) {
				require.Equal(t, i, indexes[item.(map[string]any)["id"].(string)])
			}
		})
	}
}

// Each barrier is an upstream event emitted after the preceding delta. Seeing
// it proves the preview arrived without releasing the next chunk or terminal.
func TestExcelStreamGatedArgumentPreviews(t *testing.T) {
	cases := []struct {
		name     string
		inner    []string
		want     []map[int]string
		parallel bool
	}{
		{"function", []string{`{"name":"lookup","arguments":{ "n":9007199254740993,"s":"hello`, ` world", "nested":[true,{"n":1e2}]}}`}, []map[int]string{{0: `{ "n":9007199254740993,"s":"hello`}, {0: `{ "n":9007199254740993,"s":"hello world", "nested":[true,{"n":1e2}]}`}}, false},
		{"name_last", []string{`{"arguments":{"s":"hello`, ` world"},"name":"lookup"}`}, []map[int]string{{}, {0: `{"s":"hello world"}`}}, false},
		{"custom", []string{`{"name":"patch","input":"begin`, `\nline\uD83D`, `\uDE00\t\"quoted`, `\"\\end"}`}, []map[int]string{{0: "begin"}, {0: "begin\nline"}, {0: "begin\nline😀\t\"quoted"}, {0: "begin\nline😀\t\"quoted\"\\end"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r, w := io.Pipe()
			defer w.Close()
			body := newExcelStreamBodyWithOptions(ctx, r, excelTestCatalog(map[string]string{"lookup": "function", "patch": "custom"}), t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: tc.parallel})
			defer body.Close()
			frames := make(chan excelSSEFrame)
			go readExcelSSEFrames(ctx, body, frames)
			parts := make([]string, len(tc.inner))
			for i, inner := range tc.inner {
				encoded := string(excelJSON(t, inner))
				parts[i] = encoded[1 : len(encoded)-1]
			}
			parts[0] = `{"summary":"OUTER_PRIVATE","code":"` + parts[0]
			parts[len(parts)-1] += `","extended_summary":"Client tool arguments","destructive":false,"references":[]}`
			native := excelNativeCall(t, map[string]any{})
			native["arguments"] = strings.Join(parts, "")
			start := cloneExcelObject(native)
			start["arguments"] = ""
			start["status"] = "in_progress"
			sequence := 0
			previews := map[int]string{}
			starts := map[int]map[string]any{}
			var events []map[string]any
			consume := func(barrier string) {
				for {
					select {
					case frame, ok := <-frames:
						require.True(t, ok)
						require.NoError(t, frame.err)
						e := excelObject(t, []byte(frame.data))
						events = append(events, e)
						require.Equal(t, float64(sequence), e["sequence_number"])
						sequence++
						require.NotContains(t, frame.data, "OUTER_PRIVATE")
						require.NotContains(t, frame.data, "run_officejs")
						kind, _ := e["type"].(string)
						if kind == "response.output_item.added" {
							index := int(e["output_index"].(float64))
							require.Nil(t, starts[index])
							starts[index] = e["item"].(map[string]any)
						}
						if kind == "response.function_call_arguments.delta" || kind == "response.custom_tool_call_input.delta" {
							index := int(e["output_index"].(float64))
							previews[index] += e["delta"].(string)
							require.Equal(t, starts[index]["id"], e["item_id"])
						}
						if barrier != "terminal" {
							if kind == "response.function_call_arguments.done" || kind == "response.custom_tool_call_input.done" {
								index := int(e["output_index"].(float64))
								field := "arguments"
								if kind == "response.custom_tool_call_input.done" {
									field = "input"
								}
								require.Equal(t, previews[index], e[field])
							}
							require.NotEqual(t, "response.completed", kind)
						}
						if kind == "response.in_progress" && e["response"].(map[string]any)["id"] == barrier {
							return
						}
						if barrier == "terminal" && kind == "response.completed" {
							return
						}
					case <-time.After(3 * time.Second):
						t.Fatal("gated preview stalled")
					}
				}
			}
			for i, part := range parts {
				barrier := fmt.Sprint("barrier_", i)
				chunk := excelFrame(t, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "item_id": native["id"], "delta": part}) + excelFrame(t, map[string]any{"type": "response.in_progress", "response": map[string]any{"id": barrier, "status": "in_progress"}})
				if i == 0 {
					chunk = excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": start}) + chunk
				}
				go func() { _, _ = io.WriteString(w, chunk) }()
				consume(barrier)
				require.Equal(t, tc.want[i], previews)
				for _, item := range starts {
					_, cached := excelToolReplay.get(t.Name(), item["call_id"].(string))
					require.False(t, cached)
				}
			}
			tail := excelFrame(t, map[string]any{"type": "response.function_call_arguments.done", "output_index": 0, "item_id": native["id"], "arguments": native["arguments"]}) + excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native}) + excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{native})})
			go func() { _, _ = io.WriteString(w, tail) }()
			consume("terminal")
			final := events[len(events)-1]["response"].(map[string]any)["output"].([]any)
			require.Len(t, starts, len(final))
			for index, raw := range final {
				call := raw.(map[string]any)
				field := "arguments"
				if call["type"] == "custom_tool_call" {
					field = "input"
				}
				require.Equal(t, call[field], previews[index])
				require.Equal(t, call["call_id"], starts[index]["call_id"])
				dones, items := 0, 0
				for _, e := range events {
					if e["item_id"] == call["id"] && strings.HasSuffix(e["type"].(string), ".done") {
						dones++
						require.Equal(t, call[field], e[field])
					}
					if e["type"] == "response.output_item.done" && e["item"].(map[string]any)["id"] == call["id"] {
						items++
						require.Equal(t, call, e["item"])
					}
				}
				require.Equal(t, 1, dones)
				require.Equal(t, 1, items)
			}
		})
	}
}

func TestExcelStreamTerminalUsageDoesNotInheritInterim(t *testing.T) {
	for _, usage := range []any{nil, "invalid", map[string]any{"input_tokens": 1}, map[string]any{"input_tokens": -1, "output_tokens": 2}} {
		t.Run(fmt.Sprint(usage), func(t *testing.T) {
			response := excelCompletedResponse([]any{})
			response["usage"] = usage
			source := excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "usage_cache", "status": "in_progress", "usage": excelMeasuredUsage()}}) + excelFrame(t, map[string]any{"type": "response.completed", "response": response})
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			defer body.Close()
			raw, err := io.ReadAll(body)
			require.ErrorContains(t, err, "missing valid usage")
			<-body.done
			terminal, _, measured, stateErr := body.state.snapshot()
			require.Equal(t, "response.failed", terminal)
			require.Empty(t, measured)
			require.ErrorContains(t, stateErr, "missing valid usage")
			require.Contains(t, string(raw), excelPublicFailureMessage)
			require.NotContains(t, string(raw), "missing valid usage")
			require.NotContains(t, string(raw), "event: response.completed")
		})
	}
}

func TestExcelStreamTextSnapshotsRecoverOnlySuffix(t *testing.T) {
	for _, mode := range []string{"terminal_only", "text_done_only", "suffix", "rewrite"} {
		t.Run(mode, func(t *testing.T) {
			message := map[string]any{"type": "message", "id": "text", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "before after"}}}
			source := ""
			if mode == "suffix" || mode == "rewrite" {
				delta := "before"
				if mode == "rewrite" {
					delta = "different"
				}
				source += excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "text", "delta": delta})
			}
			if mode == "text_done_only" {
				source += excelFrame(t, map[string]any{"type": "response.output_text.done", "output_index": 0, "item_id": "text", "text": "before after"})
			}
			source += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{message})})
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(source)), nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			defer body.Close()
			raw, err := io.ReadAll(body)
			if mode == "rewrite" {
				require.ErrorContains(t, err, "text revised")
				return
			}
			require.NoError(t, err)
			var text strings.Builder
			for _, line := range strings.Split(string(raw), "\n") {
				if !strings.HasPrefix(line, "data: ") {
					continue
				}
				event := excelObject(t, []byte(strings.TrimPrefix(line, "data: ")))
				if event["type"] == "response.output_text.delta" {
					text.WriteString(event["delta"].(string))
				}
			}
			require.Equal(t, "before after", text.String())
		})
	}
}

func TestExcelStreamWaitsThroughHeartbeatsAndIgnoredExtension(t *testing.T) {
	for _, ending := range []string{"terminal", "eof"} {
		t.Run(ending, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			upstream, feed := io.Pipe()
			defer feed.Close()
			settings := excelRuntimeRetryDefaults()
			attempts := 0
			runtime := &excelStreamRuntime{settings: settings, retry: func(context.Context, http.Header) (io.ReadCloser, error) {
				attempts++
				return nil, nil
			}}
			body := newExcelStreamBodyWithOptions(ctx, upstream, nil, t.Name(), 5*time.Millisecond, false, excelToolOptions{Protocol: ExcelToolProtocolRAW, runtime: runtime})
			defer body.Close()
			var public strings.Builder
			read := make(chan error, 1)
			go func() {
				_, err := io.Copy(&public, body)
				read <- err
			}()

			preamble := excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_excel", "status": "in_progress", "retryable": true}})
			delta := func(text string) string {
				return excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg", "content_index": 0, "delta": text})
			}
			const heartbeats = ": keepalive\n\n: keepalive\n\nevent: keepalive\ndata: {\"type\":\"keepalive\",\"sequence_number\":3}\n\n"
			const ignored = "event: response.future_event\ndata: {invalid\n\n"
			_, err := io.WriteString(feed, heartbeats+preamble+delta("leading")+heartbeats+ignored+"data: [DONE]\n\n")
			require.NoError(t, err)
			select {
			case <-body.done:
				t.Fatal("adapter ended before upstream terminal or EOF")
			case <-time.After(30 * time.Millisecond):
			}

			if ending == "terminal" {
				message := map[string]any{"type": "message", "id": "msg", "status": "completed", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "leading tail"}}}
				_, err = io.WriteString(feed, delta(" tail")+excelFrame(t, earlyParityCompleted(message)))
				require.NoError(t, err)
				require.NoError(t, <-read)
			} else {
				require.NoError(t, feed.Close())
				require.ErrorContains(t, <-read, "ended without a terminal response")
			}
			<-body.done
			require.Zero(t, attempts)
			terminal, _, usage, stateErr := body.state.snapshot()
			require.Contains(t, public.String(), "leading")
			require.NotContains(t, public.String(), "event: keepalive")
			require.NotContains(t, public.String(), "response.future_event")
			if ending == "terminal" {
				require.NoError(t, stateErr)
				require.Equal(t, "response.completed", terminal)
				require.Equal(t, 100, excelUsage(usage).InputTokens)
				require.Contains(t, public.String(), `"delta":" tail"`)
			} else {
				require.Error(t, stateErr)
				require.Equal(t, "response.failed", terminal)
				require.Nil(t, usage)
				require.NotContains(t, public.String(), "event: response.completed")
			}
		})
	}
}

func TestExcelStreamHeartbeatsDoNotResetBlankDeltaGuard(t *testing.T) {
	settings := defaultOpenAIExcelSettings()
	settings.BlankDeltaThreshold = 2
	blank := excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg", "delta": " "})
	wire := blank + ": keepalive\n\nevent: keepalive\ndata: {\"type\":\"keepalive\",\"sequence_number\":3}\n\n" + blank
	wire += excelFrame(t, earlyParityCompleted())
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{
		Protocol: ExcelToolProtocolJSON, runtime: &excelStreamRuntime{settings: settings},
	})
	defer body.Close()
	out, err := io.ReadAll(body)
	require.ErrorContains(t, err, "upstream_blank_delta_limit")
	require.NotContains(t, string(out), "event: response.completed")
}

func TestExcelStreamDrainsAfterStrictSSEEventFailure(t *testing.T) {
	for _, ending := range []string{"terminal", "eof", "cancel"} {
		t.Run(ending, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			upstream, feed := io.Pipe()
			defer feed.Close()
			body := newExcelStreamBodyWithOptions(ctx, upstream, nil, t.Name(), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			defer body.Close()
			var public strings.Builder
			read := make(chan error, 1)
			go func() {
				_, err := io.Copy(&public, body)
				read <- err
			}()

			prefix := excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg", "delta": "accepted"})
			const unsupported = "event: response.shell_command.started\ndata: {\"type\":\"internal.private\",\"authorization\":\"PRIVATE_PAYLOAD\"}\n\n"
			_, err := io.WriteString(feed, prefix+unsupported)
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				_, _, _, err := body.state.snapshot()
				return err != nil && strings.Contains(err.Error(), "response.shell_command.started")
			}, time.Second, time.Millisecond)
			select {
			case <-body.done:
				t.Fatal("adapter released the upstream before its round ended")
			default:
			}

			_, err = io.WriteString(feed, "event: keepalive\ndata: {\"type\":\"keepalive\"}\n\n"+
				excelFrame(t, map[string]any{"type": "response.reasoning_text.delta", "item_id": "r", "delta": "PRIVATE_LATE_OUTPUT"}))
			require.NoError(t, err)
			switch ending {
			case "terminal":
				_, err = io.WriteString(feed, excelFrame(t, earlyParityCompleted()))
				require.NoError(t, err)
			case "eof":
				require.NoError(t, feed.Close())
			case "cancel":
				cancel()
			}
			if ending == "cancel" {
				require.ErrorIs(t, <-read, context.Canceled)
			} else {
				require.ErrorContains(t, <-read, "unsupported Excel SSE event type")
			}
			<-body.done
			_, _, usage, stateErr := body.state.snapshot()
			require.ErrorContains(t, stateErr, `event: "response.shell_command.started", type: "internal.private"`)
			require.Nil(t, usage)
			require.Contains(t, public.String(), "accepted")
			require.NotContains(t, public.String(), "PRIVATE_LATE_OUTPUT")
			require.NotContains(t, public.String(), "PRIVATE_PAYLOAD")
			require.NotContains(t, public.String(), "event: response.completed")
		})
	}
}

func TestExcelStreamSSEEventNamesInDiagnostics(t *testing.T) {
	const secret = "EXCEL_DIAGNOSTIC_CREDENTIAL"
	detail, _ := excelDashboardTestDetail(t, func(c *gin.Context) {
		wire := "event: response.future_compatible\n" + excelFrame(t, map[string]any{"type": "response.future_extension"})
		wire += "event: response.future_event\ndata: {invalid PRIVATE_EXTENSION_PAYLOAD\n\n"
		wire += "event: response.failed\n" + excelFrame(t, map[string]any{
			"type":          "internal.\n\t" + secret + strings.Repeat("x", 100) + "TRUNCATED_SUFFIX",
			"authorization": "PRIVATE_AUTHORIZATION_PAYLOAD",
		})
		wire += excelFrame(t, earlyParityCompleted())
		body := newExcelStreamBodyWithOptions(c.Request.Context(), io.NopCloser(strings.NewReader(wire)), nil, t.Name(), time.Hour, false, excelToolOptions{
			Protocol: ExcelToolProtocolRAW, redaction: newExcelErrorRedactor(secret),
		})
		defer body.Close()
		out, err := io.ReadAll(body)
		require.ErrorContains(t, err, "Excel SSE event type mismatch")
		require.Contains(t, string(out), "event: response.future_compatible")
		require.Contains(t, string(out), `"type":"response.future_extension"`)
		require.NotContains(t, string(out), "response.future_event")
		require.NotContains(t, string(out), "PRIVATE_AUTHORIZATION_PAYLOAD")
	})
	require.Len(t, detail.Errors, 2)
	ignored, failed := detail.Errors[0], detail.Errors[1]
	require.Equal(t, "stream_event_type", ignored.Stage)
	require.Contains(t, ignored.Message, `event: "response.future_event"`)
	require.Empty(t, ignored.Input)
	require.Equal(t, "stream_assembly", failed.Stage)
	require.Contains(t, failed.Message, `event: "response.failed", type: "internal.\n\t[redacted]`)
	require.Contains(t, failed.Message, `...")`)
	require.NotContains(t, failed.Message, "TRUNCATED_SUFFIX")
	require.NotContains(t, failed.Message, secret)
	require.Empty(t, failed.Input)
}

func TestExcelStreamRepeatsKeepaliveAndTextIsImmediate(t *testing.T) {
	reader, writer := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := newExcelStreamBodyWithOptions(ctx, reader, nil, t.Name(), 5*time.Millisecond, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
	defer body.Close()
	frames := make(chan excelSSEFrame)
	go func() {
		defer close(frames)
		scanner := bufio.NewScanner(body)
		for scanner.Scan() {
			select {
			case frames <- excelSSEFrame{data: scanner.Text()}:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		_, _ = fmt.Fprint(writer, excelFrame(t, map[string]any{"type": "response.created", "response": map[string]any{"id": "resp", "status": "in_progress"}})+excelFrame(t, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg_live", "content_index": 0, "delta": "immediate"}))
	}()
	heartbeats := 0
	sawText := false
	deadline := time.After(time.Second)
	for heartbeats < 2 || !sawText {
		select {
		case frame := <-frames:
			if strings.HasPrefix(frame.data, ": keepalive") {
				heartbeats++
			}
			if strings.Contains(frame.data, "immediate") {
				sawText = true
			}
		case <-deadline:
			t.Fatal("stream stalled instead of delivering text and repeated keepalives")
		}
	}
	require.True(t, sawText)
	cancel()
	_ = writer.Close()
}
