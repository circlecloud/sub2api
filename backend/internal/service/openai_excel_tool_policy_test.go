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

	"github.com/stretchr/testify/require"
)

func excelPolicyPrepared(t *testing.T, raw map[string]any, filter OpenAIExcelToolFilterConfig) *excelPreparedTools {
	t.Helper()
	p, err := prepareExcelTools(raw)
	require.NoError(t, err)
	require.NoError(t, p.freezePolicy(raw, filter))
	p.Protocol, p.options.Protocol = ExcelToolProtocolJSON, ExcelToolProtocolJSON
	return p
}

func excelPolicyCall(kind, name, id string) map[string]any {
	call := map[string]any{"type": "function_call", "name": name, "id": "item_" + id, "call_id": "call_" + id, "status": "completed", "arguments": `{"value":"合成"}`}
	if kind == "custom" {
		call["type"], call["input"] = "custom_tool_call", "raw\n合成"
		delete(call, "arguments")
	}
	return call
}

func TestExcelToolPolicyExtraAdmission(t *testing.T) {
	for _, kind := range []string{"function", "custom"} {
		for _, tc := range []struct {
			name, mode string
			names      []string
			allow      bool
		}{
			{"default", "whitelist", []string{}, false},
			{"listed", "whitelist", []string{"private.compute"}, true},
			{"leaf", "whitelist", []string{"compute"}, false},
			{"case", "whitelist", []string{"Private.compute"}, false},
			{"blocked", "blacklist", []string{"private.compute"}, false},
			{"other", "blacklist", []string{"other"}, true},
			{"empty", "blacklist", []string{}, true},
			{"off", "off", []string{"private.compute"}, true},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				p := excelPolicyPrepared(t, map[string]any{"tools": []any{}}, OpenAIExcelToolFilterConfig{Mode: tc.mode, Names: tc.names})
				item := excelPolicyCall(kind, "private.compute", "extra")
				before := cloneExcelObject(item)
				output, records, _, err := prepareExcelOutput([]any{item}, p.catalog, p.options)
				if !tc.allow {
					require.Error(t, err)
					return
				}
				require.NoError(t, err)
				require.Len(t, output, 1)
				require.Equal(t, "call_extra", output[0].(map[string]any)["call_id"])
				require.Equal(t, "item_extra", output[0].(map[string]any)["id"])
				require.Len(t, records, 1)
				require.Equal(t, before, item)
			})
		}
	}
}

func TestExcelToolPolicyDeclaredSchemaAndTypeHavePriority(t *testing.T) {
	raw := map[string]any{"tools": []any{map[string]any{"type": "function", "name": "exec", "parameters": map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "integer"}}, "required": []any{"x"}, "additionalProperties": false}}}}
	for _, mode := range []string{"whitelist", "blacklist", "off"} {
		p := excelPolicyPrepared(t, raw, OpenAIExcelToolFilterConfig{Mode: mode, Names: []string{"exec"}})
		valid := excelPolicyCall("function", "exec", "valid")
		valid["arguments"] = `{"x":1}`
		_, _, _, err := prepareExcelOutput([]any{valid}, p.catalog, p.options)
		require.NoError(t, err)
		invalid := cloneExcelObject(valid)
		invalid["arguments"] = `{"x":"1"}`
		_, _, _, err = prepareExcelOutput([]any{invalid}, p.catalog, p.options)
		require.Error(t, err)
		_, _, _, err = prepareExcelOutput([]any{excelPolicyCall("custom", "exec", "wrong_kind")}, p.catalog, p.options)
		require.Error(t, err)
	}
	raw = map[string]any{"tools": append(excelTestNamespaceTools("one", map[string]any{"type": "function", "name": "exec"}), excelTestNamespaceTools("two", map[string]any{"type": "custom", "name": "exec"})...)}
	p := excelPolicyPrepared(t, raw, OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{}})
	_, _, _, err := prepareExcelOutput([]any{excelPolicyCall("function", "exec", "ambiguous")}, p.catalog, p.options)
	require.Error(t, err)
}

func TestExcelToolPolicyChoiceAndWholeBatch(t *testing.T) {
	filter := OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{}}
	search := map[string]any{"type": "web_search_call", "id": "ws_synthetic", "status": "completed", "action": map[string]any{"type": "search", "query": "synthetic"}}
	for _, choice := range []any{"required", map[string]any{"type": "function", "name": "private.compute"}, map[string]any{"type": "function", "function": map[string]any{"name": "compute", "namespace": "private"}}} {
		p := excelPolicyPrepared(t, map[string]any{"tool_choice": choice}, filter)
		_, _, _, err := prepareExcelOutput([]any{}, p.catalog, p.options)
		require.Error(t, err)
		_, _, _, err = prepareExcelOutput([]any{excelPolicyCall("function", "private.compute", "chosen")}, p.catalog, p.options)
		require.NoError(t, err)
		if choice != "required" {
			_, _, _, err = prepareExcelOutput([]any{excelPolicyCall("function", "private.other", "wrong")}, p.catalog, p.options)
			require.Error(t, err)
			_, _, _, err = prepareExcelOutput([]any{excelPolicyCall("custom", "private.compute", "wrong_kind")}, p.catalog, p.options)
			require.Error(t, err)
			_, _, _, err = prepareExcelOutput([]any{search}, p.catalog, p.options)
			require.Error(t, err)
		}
	}
	p := excelPolicyPrepared(t, map[string]any{"tool_choice": "none"}, filter)
	for _, item := range []any{search, excelPolicyCall("function", "extra", "none"), excelPolicyCall("custom", "extra", "none")} {
		_, _, _, err := prepareExcelOutput([]any{item}, p.catalog, p.options)
		require.Error(t, err)
	}
	for _, flag := range []any{false, nil, "true"} {
		p = excelPolicyPrepared(t, map[string]any{"parallel_tool_calls": flag}, filter)
		for _, output := range [][]any{{search, excelPolicyCall("function", "extra", "f")}, {excelPolicyCall("custom", "extra", "c"), search}, {excelPolicyCall("function", "extra", "f"), excelPolicyCall("custom", "other", "c")}} {
			_, _, _, err := prepareExcelOutput(output, p.catalog, p.options)
			require.Error(t, err)
		}
	}
	p = excelPolicyPrepared(t, map[string]any{}, DefaultOpenAIExcelToolFilterConfig())
	_, _, _, err := prepareExcelOutput([]any{search}, p.catalog, p.options)
	require.NoError(t, err)
	for _, typ := range []string{"computer_call", "mcp_call", "code_interpreter_call", "unknown_call"} {
		p = excelPolicyPrepared(t, map[string]any{}, filter)
		_, _, _, err = prepareExcelOutput([]any{map[string]any{"type": typ, "id": "unsupported"}}, p.catalog, p.options)
		require.Error(t, err)
	}
}

func TestExcelToolPolicyFrozenSnapshotAndHistory(t *testing.T) {
	filter := OpenAIExcelToolFilterConfig{Mode: "whitelist", Names: []string{"private.compute"}}
	raw := map[string]any{"openai_excel_tool_filter": map[string]any{"mode": "off", "names": []any{}}, "tool_filter": map[string]any{"mode": "off"}, "tools": []any{}}
	p := excelPolicyPrepared(t, raw, filter)
	filter.Mode = "off"
	filter.Names[0] = "different"
	require.NoError(t, p.freezePolicy(raw, filter))
	_, _, _, err := prepareExcelOutput([]any{excelPolicyCall("function", "private.compute", "allowed")}, p.catalog, p.options)
	require.NoError(t, err)
	_, _, _, err = prepareExcelOutput([]any{excelPolicyCall("function", "different", "denied")}, p.catalog, p.options)
	require.Error(t, err)
	historyCall := excelPolicyCall("function", "previous", "history")
	result := map[string]any{"type": "function_call_output", "call_id": historyCall["call_id"], "output": "recorded"}
	history, err := replayExcelInputPrepared([]any{historyCall, result}, t.Name(), p, p.catalog)
	require.NoError(t, err)
	require.Len(t, history, 2)
	_, _, _, err = prepareExcelOutput([]any{historyCall}, p.catalog, p.options)
	require.Error(t, err)
	historyOptions := p.options
	historyOptions.history = true
	_, _, err = decodeExcelToolBatch(history[0].(map[string]any), p.catalog, historyOptions)
	require.NoError(t, err)
}

func TestExcelToolPolicyEmptyCatalogProtocolDecoding(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
		for _, kind := range []string{"function", "custom"} {
			t.Run(string(protocol)+"/"+kind, func(t *testing.T) {
				p := excelPolicyPrepared(t, map[string]any{"tools": []any{}}, OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{}})
				p.Protocol, p.options.Protocol, p.options.RequestNonce = protocol, protocol, strings.Repeat("a", 32)
				var payload any = map[string]any{"code": "x", "other": "r"}
				if kind == "custom" {
					payload = "raw\n合成"
				}
				encoded, err := excelEncodeToolOuter(protocol, p.options.RequestNonce, "private.compute", kind, payload)
				require.NoError(t, err)
				native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_original", "call_id": "call_original", "status": "completed", "arguments": encoded}
				output, _, _, err := prepareExcelOutput([]any{native}, p.catalog, p.options)
				require.NoError(t, err)
				require.Len(t, output, 1)
				require.Equal(t, "call_original", output[0].(map[string]any)["call_id"])
				require.Empty(t, p.catalog)
				require.Empty(t, p.declarations)
			})
		}
	}
}

func TestExcelToolPolicyAllMetadataDeferredDecoding(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
		t.Run(string(protocol), func(t *testing.T) {
			p := excelPolicyPrepared(t, map[string]any{"tools": []any{}}, OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{}})
			p.Protocol, p.options.Protocol = protocol, protocol
			encoded, err := excelEncodeToolOuter(protocol, strings.Repeat("a", 32), "private.compute", "function", map[string]any{"x": "ADMISSION_PAYLOAD"})
			require.NoError(t, err)
			native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_extra", "call_id": "call_extra", "status": "completed", "arguments": encoded}
			wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{native})})
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), p.catalog, t.Name(), 0, false, p.options)
			defer body.Close()
			output, readErr := io.ReadAll(body)
			<-body.done
			_, _, _, streamErr := body.state.snapshot()
			require.NoError(t, readErr, "%#v %s", streamErr, string(output))
		})
	}
}

func TestExcelToolPolicyNormalizeFreezesTrustedSettings(t *testing.T) {
	raw := map[string]any{"model": "gpt-5.6-sol", "input": "synthetic", "tools": []any{}, "tool_choice": "required", "openai_excel_tool_filter": map[string]any{"mode": "off", "names": []any{}}}
	p, err := prepareExcelTools(raw)
	require.NoError(t, err)
	settings := defaultOpenAIExcelSettings()
	settings.ToolFilter = OpenAIExcelToolFilterConfig{Mode: "whitelist", Names: []string{"private.compute"}}
	wire, err := normalizeExcelResponsesBodyPrepared(context.Background(), excelTestAccount(), excelJSON(t, raw), nil, true, p, settings)
	require.NoError(t, err)
	var outbound map[string]any
	require.NoError(t, json.Unmarshal(wire, &outbound))
	require.NotContains(t, outbound, "tools")
	require.NotContains(t, outbound, "openai_excel_tool_filter")
	require.Equal(t, "required", p.options.policy.choice)
	settings.ToolFilter.Names[0] = "different"
	require.True(t, p.options.policy.allowsExtra("private.compute"))
	require.False(t, p.options.policy.allowsExtra("different"))
	_, _, _, err = prepareExcelOutput([]any{}, p.catalog, p.options)
	require.Error(t, err)
	require.Contains(t, string(wire), "At least one permitted tool call is required")
}

func TestExcelToolPolicyExtraNativePlanKeepsArguments(t *testing.T) {
	p := excelPolicyPrepared(t, map[string]any{}, OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{}})
	call := excelPolicyCall("function", "update_plan", "extra_plan")
	call["arguments"] = `{ "summary":"native", "plan":[{"description":"step","status":"doing"}] }`
	output, _, _, err := prepareExcelOutput([]any{call}, p.catalog, p.options)
	require.NoError(t, err)
	require.Equal(t, call["arguments"], output[0].(map[string]any)["arguments"])
}

func TestExcelToolPolicyNativeNamespaceIdentity(t *testing.T) {
	p := excelPolicyPrepared(t, map[string]any{}, OpenAIExcelToolFilterConfig{Mode: "whitelist", Names: []string{"private.compute"}})
	for _, kind := range []string{"function", "custom"} {
		call := excelPolicyCall(kind, "compute", "namespace")
		call["namespace"] = "private"
		output, _, _, err := prepareExcelOutput([]any{call}, p.catalog, p.options)
		require.NoError(t, err)
		require.Equal(t, "compute", output[0].(map[string]any)["name"])
		require.Equal(t, "private", output[0].(map[string]any)["namespace"])
	}
}

func TestExcelToolPolicyTopLevelDeduplication(t *testing.T) {
	tool := map[string]any{"type": "function", "name": "exec", "parameters": map[string]any{"type": "object"}}
	raw := map[string]any{"tools": []any{tool, cloneExcelObject(tool)}, "input": "ordinary prompt"}
	require.NoError(t, excelCollectRequestTools(raw))
	require.Len(t, raw["tools"], 1)
	require.Equal(t, "ordinary prompt", raw["input"])
	p, err := prepareExcelTools(raw)
	require.NoError(t, err)
	require.Len(t, p.declarations, 1)
	require.Len(t, p.catalog, 1)
	conflict := cloneExcelObject(tool)
	conflict["type"] = "custom"
	raw = map[string]any{"tools": []any{tool, conflict}, "input": "ordinary prompt"}
	require.Error(t, excelCollectRequestTools(raw))
	literal := map[string]any{"type": "function", "name": "private.exec"}
	raw = map[string]any{"tools": append([]any{literal}, excelTestNamespaceTools("private", map[string]any{"type": "function", "name": "exec"})...)}
	require.Error(t, excelCollectRequestTools(raw))
}

func TestExcelToolPolicyDirectoryConflicts(t *testing.T) {
	for _, top := range []bool{false, true} {
		a := excelTestNamespaceTools("private", map[string]any{"type": "function", "name": "exec", "parameters": map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "integer"}}}})
		b := excelTestNamespaceTools("private", map[string]any{"type": "function", "name": "exec", "parameters": map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "string"}}}})
		raw := map[string]any{"input": []any{map[string]any{"type": "additional_tools", "tools": a}}}
		if top {
			raw["tools"] = b
		} else {
			raw["input"] = append(raw["input"].([]any), map[string]any{"type": "tool_search_output", "tools": b})
		}
		before := cloneExcelObject(raw)
		require.Error(t, excelCollectRequestTools(raw))
		require.Equal(t, before, raw)
		_, err := prepareExcelTools(raw)
		require.Error(t, err)
	}
}

func TestExcelToolPolicyPublicIngressMatrix(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
				for _, mode := range []string{"whitelist", "blacklist", "off"} {
					for _, allow := range []bool{false, true} {
						if mode == "off" && !allow {
							continue
						}
						t.Run(fmt.Sprintf("%s/stream=%v/%s/%s/allow=%v", ingress, stream, protocol, mode, allow), func(t *testing.T) {
							payload := excelPublicRequest(ingress, stream)
							payload["prompt_cache_key"] = t.Name()
							if ingress != "responses" {
								payload["messages"] = []any{map[string]any{"role": "user", "content": t.Name()}}
							}
							payload["tools"] = []any{}
							payload["openai_excel_tool_filter"] = map[string]any{"mode": "off", "names": []any{}}
							payload["tool_filter"] = map[string]any{"mode": "off"}
							filter := OpenAIExcelToolFilterConfig{Mode: mode, Names: []string{}}
							if mode == "whitelist" && allow || mode == "blacklist" && !allow {
								filter.Names = []string{"private.compute"}
							}
							transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
								wire, err := io.ReadAll(req.Body)
								require.NoError(t, err)
								require.NotContains(t, string(wire), "openai_excel_tool_filter")
								require.NotContains(t, excelObject(t, wire), "tools")
								encoded, err := excelEncodeToolOuter(protocol, strings.Repeat("a", 32), "private.compute", "function", map[string]any{"x": "ADMISSION_PAYLOAD"})
								require.NoError(t, err)
								native := map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_extra", "call_id": "call_extra", "status": "completed", "arguments": encoded}
								source := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{native})})
								return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
							}}
							service := excelPublicTestService(t, transport)
							service.settingService = excelRuntimeSettings(t, "[]", "10", "error")
							require.NoError(t, service.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelToolTransport, fmt.Sprintf(`{"default":%q,"models":{}}`, protocol)))
							require.NoError(t, service.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelToolFilter, string(excelJSON(t, filter))))
							raw := excelJSON(t, payload)
							c, w := excelTestContext(string(raw))
							result, err := excelPublicForward(service, c, excelTestAccount(), raw, ingress)
							require.Equal(t, 1, transport.calls)
							if allow {
								require.NoError(t, err, "%v %s", errors.Unwrap(err), w.Body.String())
								require.True(t, result.ResponsesFinalUsageCaptured)
								require.Contains(t, w.Body.String(), "ADMISSION_PAYLOAD")
								require.Contains(t, w.Body.String(), "private.compute")
							} else {
								require.Error(t, err)
								require.NotContains(t, w.Body.String(), "ADMISSION_PAYLOAD")
								require.NotContains(t, w.Body.String(), "private.compute")
							}
						})
					}
				}
			}
		}
	}
}

func TestExcelToolPolicyNativeCustomChoiceIdentity(t *testing.T) {
	for _, shape := range []string{"bare", "qualified_namespace"} {
		p := excelPolicyPrepared(t, map[string]any{"tools": excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"}), "tool_choice": map[string]any{"type": "custom", "name": "exec"}}, DefaultOpenAIExcelToolFilterConfig())
		item := excelPolicyCall("custom", "exec", "native_identity")
		if shape == "qualified_namespace" {
			item["name"], item["namespace"] = "functions.exec", "functions"
		}
		before := cloneExcelObject(item)
		call, err := decodeExcelDirectCall(item, p.catalog, p.options)
		require.NoError(t, err)
		require.Equal(t, before, call)
		output, _, _, err := prepareExcelOutput([]any{item}, p.catalog, p.options)
		require.NoError(t, err)
		require.Equal(t, []any{before}, output)
		delete(p.catalog, "functions.exec")
		require.Contains(t, p.options.policy.catalog, "functions.exec", "the policy keeps an independent frozen catalog")
		require.NoError(t, p.options.validateBatch(output))
	}
	tools := append(excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"}), excelTestNamespaceTools("other", map[string]any{"type": "function", "name": "exec"})...)
	p := excelPolicyPrepared(t, map[string]any{"tools": tools, "tool_choice": map[string]any{"type": "custom", "name": "functions.exec"}}, OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{}})
	_, _, _, err := prepareExcelOutput([]any{excelPolicyCall("custom", "exec", "ambiguous")}, p.catalog, p.options)
	require.Error(t, err)
	p = excelPolicyPrepared(t, map[string]any{"tool_choice": map[string]any{"type": "custom", "name": "private.exec"}}, OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{}})
	for _, item := range []map[string]any{excelPolicyCall("custom", "exec", "extra_leaf"), {"type": "custom_tool_call", "name": "private.exec", "namespace": "private", "id": "extra_namespace", "call_id": "extra_namespace", "input": "raw", "status": "completed"}} {
		_, _, _, err = prepareExcelOutput([]any{item}, p.catalog, p.options)
		require.Error(t, err)
	}
	tools = excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"}, map[string]any{"type": "custom", "name": "functions.exec"})
	p = excelPolicyPrepared(t, map[string]any{"tools": tools, "tool_choice": map[string]any{"type": "custom", "name": "functions.functions.exec"}}, DefaultOpenAIExcelToolFilterConfig())
	wrapped := excelNativeCall(t, map[string]any{"name": "functions.functions.exec", "input": "literal custom"})
	output, _, _, err := prepareExcelOutput([]any{wrapped}, p.catalog, p.options)
	require.NoError(t, err)
	require.Equal(t, "functions.exec", output[0].(map[string]any)["name"])
	require.Equal(t, "functions", output[0].(map[string]any)["namespace"])
	native := excelPolicyCall("custom", "functions.exec", "native_qualified")
	native["namespace"] = "functions"
	_, _, _, err = prepareExcelOutput([]any{native}, p.catalog, p.options)
	require.Error(t, err, "native custom preserves the existing exact-key priority")
}

func TestExcelToolPolicyNativeCustomChoicePublicIngress(t *testing.T) {
	for _, shape := range []string{"bare", "qualified_namespace"} {
		for _, stream := range []bool{false, true} {
			for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
				t.Run(fmt.Sprintf("%s/%v/%s", shape, stream, protocol), func(t *testing.T) {
					item := excelPolicyCall("custom", "exec", excelDigest(t.Name())[:16])
					if shape == "qualified_namespace" {
						item["name"], item["namespace"] = "functions.exec", "functions"
					}
					payload := excelPublicRequest("responses", stream)
					payload["input"], payload["prompt_cache_key"] = t.Name(), t.Name()
					payload["tools"] = excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"})
					payload["tool_choice"] = map[string]any{"type": "custom", "name": "exec"}
					transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						wire := excelFrame(t, earlyParityStart(item, 0)) + excelFrame(t, earlyParityDelta(item, 0, item["input"].(string)))
						wire += excelFrame(t, map[string]any{"type": "response.custom_tool_call_input.done", "output_index": 0, "item_id": item["id"], "input": item["input"]})
						wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item})
						wire += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{item})})
						return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
					}}
					service := excelPublicTestService(t, transport)
					service.settingService = excelRuntimeSettings(t, "[]", "10", "error")
					require.NoError(t, service.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelToolTransport, fmt.Sprintf(`{"default":%q,"models":{}}`, protocol)))
					raw := excelJSON(t, payload)
					c, w := excelTestContext(string(raw))
					result, err := excelPublicForward(service, c, excelTestAccount(), raw, "responses")
					require.NoError(t, err, "%v %s", errors.Unwrap(err), w.Body.String())
					require.True(t, result.ResponsesFinalUsageCaptured)
					if !stream {
						require.Equal(t, []any{item}, excelObject(t, w.Body.Bytes())["output"])
					} else {
						completed := false
						for _, event := range excelBufferedEvents(t, w.Body.Bytes()) {
							if event["type"] == "response.output_item.done" {
								require.Equal(t, item, event["item"])
							}
							if event["type"] == "response.completed" {
								completed = true
								require.Equal(t, []any{item}, event["response"].(map[string]any)["output"])
							}
						}
						require.True(t, completed)
					}
				})
			}
		}
	}
}

func TestExcelToolPolicyDeclaredChoiceResolution(t *testing.T) {
	for _, kind := range []string{"function", "custom"} {
		for _, choice := range []map[string]any{{"type": kind, "name": "exec"}, {"type": kind, "name": "codex_client__exec"}, {"type": kind, "name": "functions.exec"}, {"type": kind, "name": "exec", "namespace": "functions"}, {"type": kind, "name": "functions.exec", "namespace": "functions"}} {
			raw := map[string]any{"tools": excelTestNamespaceTools("functions", map[string]any{"type": kind, "name": "exec"}), "tool_choice": choice}
			p := excelPolicyPrepared(t, raw, DefaultOpenAIExcelToolFilterConfig())
			require.Equal(t, "functions.exec", p.options.policy.name)
			call := excelPolicyCall(kind, "exec", "resolved")
			call["namespace"] = "functions"
			_, _, _, err := prepareExcelOutput([]any{call}, p.catalog, p.options)
			require.NoError(t, err)
		}
	}
	ambiguous := append(excelTestNamespaceTools("first", map[string]any{"type": "function", "name": "exec"}), excelTestNamespaceTools("second", map[string]any{"type": "custom", "name": "exec"})...)
	for _, choice := range []any{map[string]any{"type": "function", "name": "exec"}, map[string]any{"type": "function", "name": "codex_client__exec"}, map[string]any{"type": "custom", "name": "first.exec"}} {
		_, err := prepareExcelTools(map[string]any{"tools": ambiguous, "tool_choice": choice})
		require.Error(t, err)
	}
	for _, both := range []bool{false, true} {
		tools := excelTestNamespaceTools("functions", map[string]any{"type": "function", "name": "functions.exec"})
		want := "functions.functions.exec"
		if both {
			tools = append(tools, excelTestNamespaceTools("functions", map[string]any{"type": "function", "name": "exec"})...)
			want = "functions.exec"
		}
		p := excelPolicyPrepared(t, map[string]any{"tools": tools, "tool_choice": map[string]any{"type": "function", "name": "functions.exec", "namespace": "functions"}}, DefaultOpenAIExcelToolFilterConfig())
		require.Equal(t, want, p.options.policy.name)
	}
	for _, namespace := range []string{"", "other"} {
		tools := []any{map[string]any{"type": "function", "name": "exec"}}
		if namespace != "" {
			tools = excelTestNamespaceTools(namespace, tools...)
		}
		p := excelPolicyPrepared(t, map[string]any{"tools": tools, "tool_choice": map[string]any{"type": "function", "name": "exec", "namespace": "functions"}}, OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{}})
		require.Equal(t, "functions.exec", p.options.policy.name)
		wrong := excelPolicyCall("function", "exec", "wrong_scope")
		if namespace != "" {
			wrong["namespace"] = namespace
		}
		_, _, _, err := prepareExcelOutput([]any{wrong}, p.catalog, p.options)
		require.Error(t, err)
		extra := excelPolicyCall("function", "exec", "explicit_scope")
		extra["namespace"] = "functions"
		_, _, _, err = prepareExcelOutput([]any{extra}, p.catalog, p.options)
		require.NoError(t, err)
	}
	p := excelPolicyPrepared(t, map[string]any{"tool_choice": map[string]any{"type": "function", "name": "codex_client__private.exec"}}, OpenAIExcelToolFilterConfig{Mode: "off", Names: []string{}})
	require.Equal(t, "codex_client__private.exec", p.options.policy.name)
	_, _, _, err := prepareExcelOutput([]any{excelPolicyCall("function", "private.exec", "unalias")}, p.catalog, p.options)
	require.Error(t, err)
}

func TestExcelToolPolicyDeclaredChoicePublicIngress(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
				t.Run(fmt.Sprintf("%s/%v/%s", ingress, stream, protocol), func(t *testing.T) {
					payload := excelPublicRequest(ingress, stream)
					payload["prompt_cache_key"] = t.Name()
					if ingress != "responses" {
						payload["messages"] = []any{map[string]any{"role": "user", "content": t.Name()}}
					}
					tool := map[string]any{"type": "function", "name": "exec", "parameters": map[string]any{"type": "object"}}
					call := excelPolicyCall("function", "exec", excelDigest(t.Name())[:16])
					switch ingress {
					case "responses":
						payload["tools"] = excelTestNamespaceTools("functions", tool)
						call["namespace"] = "functions"
						payload["tool_choice"] = map[string]any{"type": "function", "name": "functions.exec", "namespace": "functions"}
					case "chat":
						payload["tools"] = []any{map[string]any{"type": "function", "function": tool}}
						payload["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": "codex_client__exec"}}
					case "messages":
						payload["tools"] = []any{map[string]any{"name": "exec", "input_schema": map[string]any{"type": "object"}}}
						payload["tool_choice"] = map[string]any{"type": "tool", "name": "codex_client__exec"}
					}
					transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						source := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{call})})
						return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
					}}
					service := excelPublicTestService(t, transport)
					service.settingService = excelRuntimeSettings(t, "[]", "10", "error")
					require.NoError(t, service.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelToolTransport, fmt.Sprintf(`{"default":%q,"models":{}}`, protocol)))
					raw := excelJSON(t, payload)
					c, w := excelTestContext(string(raw))
					result, err := excelPublicForward(service, c, excelTestAccount(), raw, ingress)
					require.NoError(t, err, "%v %s", errors.Unwrap(err), w.Body.String())
					require.True(t, result.ResponsesFinalUsageCaptured)
					require.NotContains(t, w.Header().Get(excelRequestDegradedHeader), "tool_choice")
					require.Equal(t, 1, transport.calls)
				})
			}
		}
	}
}

func TestExcelToolPolicyPublicChoiceEnforcement(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			for _, scenario := range []string{"required_empty", "specific_other", "specific_kind", "none", "parallel"} {
				t.Run(fmt.Sprintf("%s/%v/%s", ingress, stream, scenario), func(t *testing.T) {
					payload := excelPublicRequest(ingress, stream)
					payload["prompt_cache_key"] = t.Name()
					var choice any = "required"
					if ingress == "messages" {
						choice = map[string]any{"type": "any"}
					}
					switch scenario {
					case "specific_other", "specific_kind":
						choice = map[string]any{"type": "function", "name": "private.compute"}
						if ingress == "chat" {
							choice = map[string]any{"type": "function", "function": map[string]any{"name": "compute", "namespace": "private"}}
						}
						if ingress == "messages" {
							choice = map[string]any{"type": "tool", "name": "private.compute"}
						}
					case "none":
						choice = "none"
						if ingress == "messages" {
							choice = map[string]any{"type": "none"}
						}
					case "parallel":
						choice = "auto"
						payload["parallel_tool_calls"] = false
						if ingress == "messages" {
							choice = map[string]any{"type": "any", "disable_parallel_tool_use": true}
							delete(payload, "parallel_tool_calls")
						}
					}
					payload["tool_choice"] = choice
					output := []any{}
					switch scenario {
					case "specific_other":
						output = []any{excelPolicyCall("function", "private.other", "other")}
					case "specific_kind":
						output = []any{excelPolicyCall("custom", "private.compute", "kind")}
					case "none":
						output = []any{excelPolicyCall("function", "private.compute", "none")}
					case "parallel":
						output = []any{excelPolicyCall("function", "private.compute", "one"), map[string]any{"type": "web_search_call", "id": "ws_native", "status": "completed"}}
					}
					transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						source := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(output)})
						return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
					}}
					service := excelPublicTestService(t, transport)
					service.settingService = excelRuntimeSettings(t, "[]", "10", "error")
					filterText := `{"mode":"off","names":[]}`
					if !stream {
						filterText = `{"mode":"whitelist","names":["private.compute","private.other"]}`
					}
					require.NoError(t, service.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelToolFilter, filterText))
					raw := excelJSON(t, payload)
					c, w := excelTestContext(string(raw))
					_, err := excelPublicForward(service, c, excelTestAccount(), raw, ingress)
					require.Error(t, err, w.Body.String())
					require.Equal(t, 1, transport.calls)
					require.NotContains(t, w.Body.String(), "call_one")
					require.NotContains(t, w.Body.String(), "call_other")
					require.NotContains(t, w.Header().Get(excelRequestDegradedHeader), "tool_choice")
				})
			}
		}
	}
}

func TestExcelToolPolicyInvalidChoiceRejectedBeforeUpstream(t *testing.T) {
	for _, choice := range []any{map[string]any{}, map[string]any{"type": "function"}, map[string]any{"type": "unknown"}, "unknown"} {
		_, err := prepareExcelTools(map[string]any{"tool_choice": choice})
		require.Error(t, err)
		payload := excelPublicRequest("responses", false)
		payload["tool_choice"] = choice
		transport := &excelTestHTTP{}
		raw := excelJSON(t, payload)
		c, w := excelTestContext(string(raw))
		_, err = excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
		require.Error(t, err)
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Zero(t, transport.calls)
	}
}

func TestExcelBridgeHistoryNativeSource(t *testing.T) {
	for _, failed := range []bool{false, true} {
		id := "call_bridge_v1_n_" + strings.Repeat("a", 32)
		call := map[string]any{"type": "function_call", "name": "update_plan", "call_id": id, "arguments": `{"explanation":"inspect","plan":[{"step":"read","status":"completed","annotation":"keep"}]}`}
		result := map[string]any{"type": "function_call_output", "call_id": id, "output": "Plan updated"}
		if failed {
			result["is_error"] = true
		}
		p := &excelPreparedTools{Protocol: ExcelToolProtocolJSON}
		out, err := replayExcelInputPrepared([]any{call, result}, t.Name(), p)
		require.NoError(t, err)
		native := out[0].(map[string]any)
		require.Equal(t, "update_plan", native["name"])
		require.Equal(t, id, native["call_id"])
		require.JSONEq(t, `{"summary":"inspect","plan":[{"id":"step1","result":"","description":"read","status":"completed","annotation":"keep"}]}`, native["arguments"].(string))
		if failed {
			require.Contains(t, out[1].(map[string]any)["output"], `"is_error":true`)
		} else {
			require.Equal(t, `{"status":"ok"}`, out[1].(map[string]any)["output"])
		}
		_, err = replayExcelInputPrepared([]any{call}, t.Name(), p)
		require.Error(t, err)
		wrong := cloneExcelObject(call)
		wrong["name"] = "other"
		_, err = replayExcelInputPrepared([]any{wrong, result}, t.Name(), p)
		require.Error(t, err)
		wrong = map[string]any{"type": "custom_tool_call", "name": "update_plan", "call_id": id, "input": "raw"}
		_, err = replayExcelInputPrepared([]any{wrong, map[string]any{"type": "custom_tool_call_output", "call_id": id, "output": "recorded"}}, t.Name(), p)
		require.Error(t, err)
	}
}
