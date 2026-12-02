package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func excelTestAccount() *Account {
	parent := int64(41)
	return &Account{ID: 42, ParentAccountID: &parent, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, UpstreamProtocol: UpstreamProtocolExcel, QuotaDimension: QuotaDimensionGlobal, Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5.6-sol": "gpt-5.6-sol"}}}
}
func excelJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}
func excelObject(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(b, &out))
	return out
}

func excelCodecRequest() map[string]any {
	return map[string]any{"model": "gpt-5.6-sol", "tools": []any{
		map[string]any{"type": "namespace", "name": "functions", "tools": []any{
			map[string]any{"type": "function", "name": "example", "parameters": map[string]any{"type": "object"}},
			map[string]any{"type": "custom", "name": "custom"},
		}},
	}, "input": []any{
		map[string]any{"type": "function_call", "call_id": "call_history_function", "name": "example", "namespace": "functions", "arguments": `{"z":"尾","a":"头","n":9007199254740993}`},
		map[string]any{"type": "function_call_output", "call_id": "call_history_function", "output": "recorded"},
		map[string]any{"type": "custom_tool_call", "call_id": "call_history_custom", "name": "custom", "namespace": "functions", "input": "原始\n\\\""},
		map[string]any{"type": "custom_tool_call_output", "call_id": "call_history_custom", "output": "custom recorded"},
		map[string]any{"type": "message", "role": "user", "content": "continue"},
	}}
}

func TestExcelResponsesCustomResultHistoryStablePrefix(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
		t.Run(string(protocol), func(t *testing.T) {
			root := map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "Inspect the sheet"}}}
			functionCall := map[string]any{"type": "function_call", "name": "lookup", "call_id": "call_history_lookup", "arguments": `{"cell":"A1"}`}
			functionResult := map[string]any{"type": "function_call_output", "id": "fco_history_lookup", "call_id": functionCall["call_id"], "output": "recorded"}
			customCall := map[string]any{"type": "custom_tool_call", "name": "exec", "namespace": "functions", "id": "ctc_history_exec", "call_id": "call_history_exec", "input": "text('ready');\n"}
			customResult := map[string]any{"type": "custom_tool_call_output", "id": "ctco_history_exec", "call_id": customCall["call_id"], "output": []any{map[string]any{"type": "input_text", "text": "ready"}}}
			history := []any{root, functionCall, functionResult, customCall, customResult}
			raw := map[string]any{"model": "gpt-5.6-sol", "prompt_cache_key": t.Name(), "input": history, "tools": []any{
				map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}},
				map[string]any{"type": "namespace", "name": "functions", "tools": []any{map[string]any{"type": "custom", "name": "exec"}}},
			}}
			settings := defaultOpenAIExcelSettings()
			settings.ToolTransport = OpenAIExcelToolTransportConfig{Default: protocol, Models: map[string]ExcelToolProtocol{}}
			account := excelTestAccount()
			ctx := context.Background()
			normalize := func(ctx context.Context, items []any, identityInput any) ([]byte, *excelPreparedTools) {
				t.Helper()
				request := cloneExcelObject(raw)
				request["input"] = items
				prepared, err := prepareExcelTools(request)
				require.NoError(t, err)
				body, err := normalizeExcelResponsesBodyPrepared(ctx, account, excelJSON(t, request), identityInput, true, prepared, settings)
				require.NoError(t, err)
				return body, prepared
			}
			wireInput := func(body []byte) json.RawMessage {
				t.Helper()
				var request struct{ Input json.RawMessage }
				require.NoError(t, json.Unmarshal(body, &request))
				return request.Input
			}

			cold, prepared := normalize(ctx, history, nil)
			fresh, _ := normalize(ctx, history, nil)
			require.Equal(t, cold, fresh)
			require.Equal(t, raw["prompt_cache_key"], excelObject(t, cold)["prompt_cache_key"])
			var items []map[string]any
			require.NoError(t, json.Unmarshal(wireInput(cold), &items))
			require.GreaterOrEqual(t, len(items), len(history))
			items = items[len(items)-len(history):]
			require.Equal(t, root, items[0])
			require.Equal(t, functionResult, items[2])
			wrapper := items[3]
			require.Equal(t, "function_call", wrapper["type"])
			require.Equal(t, "run_officejs", wrapper["name"])
			require.Equal(t, customCall["call_id"], wrapper["call_id"])
			require.Equal(t, excelFunctionOutputItemID(customCall["call_id"].(string)), wrapper["id"])
			decoded := excelFixtureDecodeHistory(t, wrapper, protocol)
			require.Equal(t, "functions.exec", decoded["name"])
			require.Equal(t, customCall["input"], decoded["input"])
			require.Equal(t, customResult, items[4])
			repairHistory, err := excelSummarizeRepairHistory(cold, prepared.catalog, prepared.options)
			require.NoError(t, err)
			require.Equal(t, 2, repairHistory.count)
			require.Equal(t, "custom", repairHistory.operations[1].kind)

			scope, _, _, err := excelSessionScope(ctx, account, raw, history)
			require.NoError(t, err)
			_, records, _, err := prepareExcelOutput([]any{items[1], wrapper}, prepared.catalog, prepared.options)
			require.NoError(t, err)
			require.NoError(t, excelToolReplay.putBatch(scope, records))
			hot, _ := normalize(ctx, history, nil)
			require.Equal(t, cold, hot)
			cached, _ := normalize(ctx, []any{root, functionResult, customResult}, history)
			require.Equal(t, cold, cached)
			independent := context.WithValue(ctx, excelIdentityContextKey{}, excelIdentity{UserID: 17})
			otherScope, _ := normalize(independent, history, nil)
			require.Equal(t, wireInput(cold), wireInput(otherScope))

			repeated, err := normalizeExcelResponsesBodyPrepared(ctx, account, cold, nil, true, prepared, settings)
			require.NoError(t, err)
			require.Equal(t, cold, repeated)
			next, _ := normalize(ctx, append(history, map[string]any{"type": "message", "role": "user", "content": "Continue"}), nil)
			prefix := strings.TrimSuffix(string(wireInput(cold)), "]") + ","
			require.True(t, strings.HasPrefix(string(wireInput(next)), prefix), "appending a turn changed the serialized history prefix")
		})
	}
}

func excelGuidancePublicOutbound(t *testing.T, payload map[string]any, output []any) (map[string]any, map[string]any, http.Header) {
	t.Helper()
	var outbound map[string]any
	transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		outbound = excelObject(t, body)
		require.Equal(t, basispointsExcelResponsesURL, req.URL.String())
		require.Equal(t, "excel", req.Header.Get("X-OpenAI-Internal-Basispoints-Client-Agent-Profile"))
		require.Equal(t, "basispoints-excel-plugin", req.Header.Get("X-OpenAI-Internal-Basispoints-Client-Product"))
		require.Equal(t, "office", req.Header.Get("X-OpenAI-Internal-Basispoints-Client-Host"))
		for _, key := range []string{"X-Codex-Turn-State", "Originator", "OpenAI-Beta", "Session-Id", "Conversation-Id"} {
			require.Empty(t, req.Header.Get(key), key)
		}
		response := excelCompletedResponse(excelFixtureProtocolOutput(t, req, output))
		response["tools"] = []any{"internal upstream tools"}
		source := excelFrame(t, map[string]any{"type": "response.completed", "response": response})
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
	}}
	raw := excelJSON(t, payload)
	c, w := excelTestContext(string(raw))
	c.Request.Header.Set("User-Agent", "codex_cli_rs/test")
	c.Request.Header.Set("Originator", "codex_cli_rs")
	c.Request.Header.Set("X-Codex-Turn-State", "client-private-state")
	c.Request.Header.Set("Session-Id", "client-private-session")
	result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
	require.NoError(t, err, w.Body.String())
	require.True(t, result.ResponsesFinalUsageCaptured)
	require.Equal(t, 1, transport.calls)
	require.NotNil(t, outbound)
	return outbound, excelObject(t, w.Body.Bytes()), w.Header()
}

func TestExcelGuidanceToolChoiceIngress(t *testing.T) {
	for _, path := range []string{"normalize", "public"} {
		for _, tc := range []struct {
			name             string
			choice           any
			exec, wait, none bool
		}{
			{name: "all", exec: true, wait: true},
			{name: "custom", choice: map[string]any{"type": "custom", "name": "exec", "namespace": "functions"}, exec: true},
			{name: "qualified_function", choice: map[string]any{"type": "function", "name": "functions.wait"}, wait: true},
			{name: "nested_function", choice: map[string]any{"type": "function", "function": map[string]any{"name": "functions.wait"}, "request_private_marker": "choice-only"}, wait: true},
			{name: "none", choice: "none", none: true},
			{name: "none_dictionary", choice: map[string]any{"type": "none"}, none: true},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				tools := []any{map[string]any{"type": "namespace", "name": "functions", "description": "Current client scope; functions.unlisted is documentation only.", "tools": []any{excelGuidanceTestTool("exec"), excelGuidanceTestTool("wait")}}}
				payload := map[string]any{"model": "gpt-5.6-sol", "input": "hello", "tools": tools, "instructions": "caller instructions", "prompt_cache_key": t.Name()}
				if tc.choice != nil {
					payload["tool_choice"] = tc.choice
				}
				before := excelJSON(t, payload)
				canonical, catalog, err := excelCanonicalTools(tools)
				require.NoError(t, err)
				// Guidance and delivery use the same fully qualified selected tool.
				envelope := map[string]any{"name": "functions.wait", "arguments": map[string]any{"cell_id": "running_cell"}}
				if tc.exec && !tc.wait {
					envelope = map[string]any{"name": "functions.exec", "input": "text(\"selected custom\")"}
				}
				native := excelNativeCall(t, envelope)
				native["call_id"] = t.Name()
				var outbound map[string]any
				var degraded string
				if path == "public" {
					output := []any{native}
					if tc.none {
						output = []any{}
					}
					var response map[string]any
					var headers http.Header
					outbound, response, headers = excelGuidancePublicOutbound(t, payload, output)
					degraded = headers.Get(excelRequestDegradedHeader)
					require.JSONEq(t, string(excelJSON(t, tools)), string(excelJSON(t, response["tools"])), "response metadata retains every declared tool even when guidance is narrowed")
					if !tc.none {
						calls := response["output"].([]any)
						require.Len(t, calls, 1)
						require.Equal(t, envelope["name"], excelCallQualifiedName(calls[0].(map[string]any)))
					}
				} else {
					ctx, degradations := withExcelDegradations(context.Background())
					body, err := normalizeExcelResponsesBody(ctx, excelTestAccount(), before, nil, false)
					require.NoError(t, err)
					outbound = excelObject(t, body)
					degraded = strings.Join(degradations.list(), ",")
					if tc.none {
						_, _, _, err := prepareExcelOutput([]any{native}, catalog, excelTestJSONOptions(t, payload))
						require.ErrorContains(t, err, "unauthorized")
					} else {
						calls, _, err := decodeExcelToolBatch(native, catalog, excelTestJSONOptions(t, payload))
						require.NoError(t, err)
						require.Len(t, calls, 1)
						require.Equal(t, envelope["name"], excelCallQualifiedName(calls[0]))
					}
				}
				require.Equal(t, before, excelJSON(t, payload))
				require.NotContains(t, outbound, "tool_choice")
				require.NotContains(t, outbound, "tools")
				require.NotContains(t, string(excelJSON(t, outbound)), "request_private_marker")
				require.NotContains(t, degraded, "tool_choice")
				input := outbound["input"].([]any)
				protocol := input[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
				require.Equal(t, tc.exec || tc.wait, strings.Contains(protocol, "Declared tool contract guidance:"))
				require.Equal(t, tc.exec, strings.Contains(protocol, "functions.exec: CUSTOM input"))
				require.Equal(t, tc.wait, strings.Contains(protocol, "functions.wait: cell_id is a string"))
				if tc.none {
					require.Contains(t, protocol, "Do not invoke any tools, including native web search")
					require.NotContains(t, protocol, "Namespace context")
					require.NotContains(t, protocol, "Available client tools:")
					require.NotContains(t, protocol, "Current client scope")
				} else {
					require.Contains(t, protocol, "Namespace context (not callable tools):")
					require.Contains(t, protocol, "Current client scope")
					_, declarations, found := strings.Cut(protocol, "Available client tools: ")
					require.True(t, found)
					require.JSONEq(t, string(excelJSON(t, excelFixturePromptCatalog(canonical, ExcelToolProtocolRAW))), declarations, "tool choice must not narrow the callable catalog")
					_, _, err := decodeExcelToolBatch(excelNativeCall(t, map[string]any{"name": "functions.unlisted", "arguments": map[string]any{}}), catalog, excelTestJSONOptions(t, payload))
					require.Error(t, err, "namespace descriptions are context, not authorization")
				}
			})
		}
	}
}

func TestExcelGuidanceMessagesPreservesOriginalChoice(t *testing.T) {
	for _, choice := range []map[string]any{{"type": "tool", "name": "wait"}, {"type": "tool", "name": "exec_command"}} {
		t.Run(choice["name"].(string), func(t *testing.T) {
			tools := []any{}
			for _, name := range []string{"wait", "exec_command"} {
				tool := excelGuidanceTestTool(name)
				tools = append(tools, map[string]any{"name": name, "description": tool["description"], "input_schema": tool["parameters"]})
			}
			payload := excelPublicRequest("messages", false)
			payload["messages"] = []any{map[string]any{"role": "user", "content": t.Name()}}
			payload["tools"], payload["tool_choice"], payload["prompt_cache_key"] = tools, choice, t.Name()
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				outbound := excelObject(t, body)
				require.NotContains(t, outbound, "tool_choice")
				input := outbound["input"].([]any)
				protocol := input[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
				require.Contains(t, protocol, "Declared tool contract guidance:")
				require.Contains(t, protocol, "Invoke only the selected tool "+choice["name"].(string))
				_, catalogJSON, found := strings.Cut(protocol, "Available client tools: ")
				require.True(t, found)
				var catalog []map[string]any
				require.NoError(t, json.Unmarshal([]byte(catalogJSON), &catalog))
				require.Len(t, catalog, 2)
				require.Equal(t, "exec_command", catalog[0]["name"])
				require.Equal(t, "wait", catalog[1]["name"])
				arguments := map[string]any{"cell_id": "running_cell"}
				if choice["name"] == "exec_command" {
					arguments = map[string]any{"cmd": "pwd"}
				}
				native := excelNativeCall(t, map[string]any{"name": choice["name"], "arguments": arguments})
				source := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(excelFixtureProtocolOutput(t, req, []any{native}))})
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
			}}
			raw := excelJSON(t, payload)
			c, w := excelTestContext(string(raw))
			result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "messages")
			require.NoError(t, err, w.Body.String())
			require.True(t, result.ResponsesFinalUsageCaptured)
			require.Equal(t, 1, transport.calls)
			require.NotContains(t, w.Header().Get(excelRequestDegradedHeader), "tool_choice")
		})
	}
}

func TestExcelGuidanceDeclarationAuthorityIngress(t *testing.T) {
	for _, path := range []string{"normalize", "public"} {
		for _, scenario := range []string{"explicit_known", "explicit_unknown", "later_dynamic_known", "later_dynamic_unknown", "history_only", "user_only"} {
			t.Run(path+"/"+scenario, func(t *testing.T) {
				declarations := func(known bool, description string) []any {
					tool := excelGuidanceTestTool("exec")
					if !known {
						tool["description"] = "Third-party custom executor with unrelated semantics."
					}
					return []any{map[string]any{"type": "namespace", "name": "functions", "description": description, "tools": []any{tool}}}
				}
				payload := map[string]any{"model": "gpt-5.6-sol", "prompt_cache_key": t.Name(), "input": []any{map[string]any{"role": "user", "content": "Use only current declarations."}}}
				input := payload["input"].([]any)
				known, callable := false, true
				namespaceContext := "Selected declaration context"
				switch scenario {
				case "explicit_known", "explicit_unknown":
					known = scenario == "explicit_known"
					input = append(input, map[string]any{"type": "additional_tools", "tools": declarations(known, "Discarded dynamic context")})
					payload["tools"] = declarations(known, namespaceContext)
				case "later_dynamic_known", "later_dynamic_unknown":
					known = scenario == "later_dynamic_known"
					input = append(input,
						map[string]any{"type": "additional_tools", "tools": declarations(known, "Discarded dynamic context")},
						map[string]any{"type": "tool_search_output", "tools": declarations(known, namespaceContext)},
					)
				case "history_only":
					callable = false
					input = append(input,
						map[string]any{"type": "custom_tool_call", "name": "exec", "namespace": "functions", "input": "text(\"history\")", "call_id": t.Name(), "status": "completed"},
						map[string]any{"type": "custom_tool_call_output", "call_id": t.Name(), "tools": declarations(true, namespaceContext), "output": string(excelJSON(t, declarations(true, namespaceContext)))},
					)
				case "user_only":
					callable = false
					input = append(input, map[string]any{"role": "user", "content": string(excelJSON(t, declarations(true, namespaceContext)))})
				}
				payload["input"] = input
				before := excelJSON(t, payload)
				var outbound map[string]any
				if path == "public" {
					outbound, _, _ = excelGuidancePublicOutbound(t, payload, []any{})
				} else {
					body, err := normalizeExcelResponsesBody(context.Background(), excelTestAccount(), before, nil, false)
					require.NoError(t, err)
					outbound = excelObject(t, body)
				}
				require.Equal(t, before, excelJSON(t, payload))
				messages := outbound["input"].([]any)
				protocol := messages[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
				require.Equal(t, known, strings.Contains(protocol, "functions.exec: CUSTOM input"))
				require.Equal(t, known, strings.Contains(protocol, "Declared tool contract guidance:"))
				require.Equal(t, callable, strings.Contains(protocol, "Namespace context (not callable tools):"))
				require.NotContains(t, protocol, "Discarded dynamic context")
				if callable {
					require.Contains(t, protocol, namespaceContext)
					_, catalogJSON, found := strings.Cut(protocol, "Available client tools: ")
					require.True(t, found)
					var catalog []map[string]any
					require.NoError(t, json.Unmarshal([]byte(catalogJSON), &catalog))
					require.Len(t, catalog, 1)
					require.Equal(t, "functions.exec", catalog[0]["name"])
				} else {
					require.Contains(t, protocol, "No client tools are available")
					require.NotContains(t, protocol, "Available client tools:")
				}
			})
		}
	}
}

func TestExcelPublicRAWTransportResponses(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			tools := excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"})
			_, _, err := excelCanonicalTools(tools)
			require.NoError(t, err)
			text := ""
			if stream {
				text = "```js\r\nprint(\"你好😀\")\\path\\u4e2d\\q\n```"
			}
			native := earlyParityNative("")
			native["name"] = "functions.run_officejs"
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				current := excelFixtureProtocolCall(t, req, native, map[string]any{"name": "functions.exec", "input": text})
				arguments := current["arguments"].(string)
				at := strings.Index(arguments, `,"code":`)
				wire := excelFrame(t, earlyParityStart(current, 0)) + excelFrame(t, earlyParityDelta(current, 0, arguments[:at])) + excelFrame(t, earlyParityDelta(current, 0, arguments[at:])) + excelFixtureProtocolDoneFrames(t, current, 0) + excelFrame(t, earlyParityCompleted(current))
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
			}}
			payload := excelPublicRequest("responses", stream)
			payload["tools"], payload["prompt_cache_key"] = tools, t.Name()
			scope, _, _, err := excelSessionScope(context.Background(), excelTestAccount(), payload, payload["input"])
			require.NoError(t, err)
			raw := excelJSON(t, payload)
			c, w := excelTestContext(string(raw))
			result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
			require.NoError(t, err, w.Body.String())
			require.True(t, result.ResponsesFinalUsageCaptured)
			var output []any
			if stream {
				var events []map[string]any
				for _, line := range strings.Split(w.Body.String(), "\n") {
					if strings.HasPrefix(line, "data: {") {
						events = append(events, excelObject(t, []byte(strings.TrimPrefix(line, "data: "))))
					}
				}
				output = excelAssertStreamBytes(t, events)
			} else {
				response := excelObject(t, w.Body.Bytes())
				require.Equal(t, "completed", response["status"])
				output = response["output"].([]any)
			}
			require.Len(t, output, 1)
			call := output[0].(map[string]any)
			require.Equal(t, "custom_tool_call", call["type"])
			require.Equal(t, "exec", call["name"])
			require.Equal(t, "functions", call["namespace"])
			require.Equal(t, text, call["input"])
			require.Equal(t, native["call_id"], call["call_id"])
			require.Equal(t, "ctc_"+excelDigest(native["call_id"])[:32], call["id"])
			_, cached := excelToolReplay.get(scope, call["call_id"].(string))
			require.True(t, cached, "public delivery commits the RAW replay transaction")
		})
	}
}

func TestExcelPublicDynamicNativeToolsAndStatelessHistory(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, kind := range []string{"function", "custom"} {
			for _, transported := range []bool{false, true} {
				for _, terminalOnly := range []bool{false, true} {
					name := kind + "/" + map[bool]string{true: "transport", false: "direct"}[transported] + "/" + map[bool]string{true: "stream", false: "buffered"}[stream] + "/" + map[bool]string{true: "terminal_only", false: "fragmented"}[terminalOnly]
					t.Run(name, func(t *testing.T) {
						tools := excelTestNamespaceTools("functions", map[string]any{"type": kind, "name": "exec", "parameters": map[string]any{"type": "object", "required": []any{"large"}}})
						payload := excelPublicRequest("responses", stream)
						payload["input"] = []any{map[string]any{"type": "additional_tools", "id": "synthetic_directory", "role": "system", "tools": tools}, map[string]any{"role": "user", "content": "synthetic tool request " + t.Name()}}
						field, callType, text := "arguments", "function_call", `{"large":9007199254740993, "text":"合成\\n"}`
						if kind == "custom" {
							field, callType, text = "input", "custom_tool_call", "synthetic\n合成\\n9007199254740993"
						}
						native := map[string]any{"type": callType, "name": "exec", "id": "native_item", "call_id": "native_call", "status": "completed", field: text}
						if kind == "custom" {
							// Native custom calls are delivered verbatim, so the upstream
							// item carries its declared namespace.
							native["namespace"] = "functions"
						}
						wireText, wantID := text, "native_item"
						if transported {
							native = excelNativeCall(t, map[string]any{"name": "functions.exec", field: text})
							native["id"], native["call_id"] = "native_item", "native_call"
							wireText = native["arguments"].(string)
							if kind == "custom" {
								wantID = "ctc_" + excelDigest("native_call")[:32]
							} else {
								text = `{"text":"合成\\n","large":9007199254740993}`
							}
						}
						assertIdentity := func(item map[string]any) {
							t.Helper()
							require.Equal(t, callType, item["type"])
							require.Equal(t, "exec", item["name"])
							require.Regexp(t, `^[a-zA-Z0-9_-]+$`, item["name"])
							require.Equal(t, "functions", item["namespace"])
							require.Equal(t, wantID, item["id"])
							require.Equal(t, "native_call", item["call_id"])
						}
						wireForRequest := func(req *http.Request) string {
							current := native
							if transported {
								current = excelFixtureProtocolCall(t, req, native, map[string]any{"name": "functions.exec", field: text})
								wireText = current["arguments"].(string)
							}
							response := excelCompletedResponse([]any{current})
							response["tools"] = []any{"upstream catalog"}
							wire := ""
							for _, phase := range []string{"created", "in_progress"} {
								wire += excelFrame(t, map[string]any{"type": "response." + phase, "response": map[string]any{"id": "interim", "status": "in_progress", "output": []any{current}, "tools": []any{"upstream catalog"}}})
							}
							if !terminalOnly {
								split := strings.Index(wireText, "合成")
								require.NotEqual(t, -1, split)
								wire += excelFrame(t, earlyParityStart(current, 0)) + excelFrame(t, earlyParityDelta(current, 0, wireText[:split])) + excelFrame(t, earlyParityDelta(current, 0, wireText[split:]))
								if transported {
									wire += excelFixtureProtocolDoneFrames(t, current, 0)
								} else {
									if kind == "custom" {
										wire += excelFrame(t, map[string]any{"type": "response.custom_tool_call_input.done", "output_index": 0, "item_id": current["id"], "input": wireText})
									}
									wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": current})
								}
							}
							return wire + excelFrame(t, map[string]any{"type": "response.completed", "response": response})
						}
						scope, turn, _, err := excelSessionScope(context.Background(), excelTestAccount(), payload, payload["input"])
						require.NoError(t, err)
						requests := 0
						transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
							requests++
							body, readErr := io.ReadAll(req.Body)
							require.NoError(t, readErr)
							outbound := excelObject(t, body)
							require.NotContains(t, outbound, "tools")
							input := outbound["input"].([]any)
							for _, value := range input {
								item := value.(map[string]any)
								require.NotEqual(t, "additional_tools", item["type"])
								require.NotEqual(t, "tool_search_output", item["type"])
							}
							if requests == 1 {
								require.Contains(t, string(excelJSON(t, input[:2])), "functions.exec")
								metadata := outbound["metadata"].(map[string]any)
								require.Equal(t, "task_"+scope, metadata["task_id"])
								require.Equal(t, "turn_"+turn, metadata["turn_id"])
								return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wireForRequest(req)))}, nil
							}
							require.Contains(t, string(excelJSON(t, input[0])), "tool_choice:none")
							foundCall, foundResult := false, false
							for _, value := range input {
								item := value.(map[string]any)
								if item["type"] == "function_call" {
									foundCall = true
									require.Equal(t, "run_officejs", item["name"])
									envelope := excelFixtureDecodeHistory(t, item, ExcelToolProtocolRAW)
									require.Equal(t, "functions.exec", envelope["name"])
									if kind == "custom" {
										require.Equal(t, text, envelope["input"])
									} else {
										encoded := string(excelJSON(t, envelope["arguments"]))
										require.JSONEq(t, text, encoded)
										require.Contains(t, encoded, "9007199254740993")
									}
								}
								if item["type"] == "function_call_output" {
									foundResult = true
									require.Equal(t, "native_call", item["call_id"])
									require.Equal(t, "synthetic result", item["output"])
								}
							}
							require.True(t, foundCall)
							require.True(t, foundResult)
							answer := map[string]any{"type": "message", "id": "answer", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "history accepted"}}}
							followup := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{answer})})
							return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(followup))}, nil
						}}
						service := excelPublicTestService(t, transport)
						raw := excelJSON(t, payload)
						c, w := excelTestContext(string(raw))
						setCodexToolNameReverse(c, map[string]string{"exec": "functions.exec"})
						_, err = excelPublicForward(service, c, excelTestAccount(), raw, "responses")
						require.NoError(t, err, w.Body.String())
						var completed, doneItem map[string]any
						if stream {
							added, done, argumentDone := 0, 0, 0
							prefix := "response.function_call_arguments"
							if kind == "custom" {
								prefix = "response.custom_tool_call_input"
							}
							var preview strings.Builder
							for _, line := range strings.Split(w.Body.String(), "\n") {
								if !strings.HasPrefix(line, "data: {") {
									continue
								}
								event := excelObject(t, []byte(strings.TrimPrefix(line, "data: ")))
								switch event["type"] {
								case "response.output_item.added":
									added++
									item := event["item"].(map[string]any)
									assertIdentity(item)
									require.Equal(t, float64(0), event["output_index"])
									require.Equal(t, "in_progress", item["status"])
									require.Equal(t, "", item[field])
								case "response.output_item.done":
									done++
									doneItem = event["item"].(map[string]any)
									assertIdentity(doneItem)
									require.Equal(t, float64(0), event["output_index"])
									require.Equal(t, text, doneItem[field])
									require.Equal(t, 1, argumentDone)
								case "response.custom_tool_call_input.delta", "response.function_call_arguments.delta":
									require.Equal(t, prefix+".delta", event["type"])
									require.Equal(t, wantID, event["item_id"])
									require.Equal(t, float64(0), event["output_index"])
									require.Zero(t, argumentDone)
									preview.WriteString(event["delta"].(string))
								case "response.custom_tool_call_input.done", "response.function_call_arguments.done":
									argumentDone++
									require.Equal(t, prefix+".done", event["type"])
									require.Equal(t, wantID, event["item_id"])
									require.Equal(t, float64(0), event["output_index"])
									require.Equal(t, text, event[field])
								case "response.completed":
									completed = event["response"].(map[string]any)
								}
							}
							require.Equal(t, 1, added)
							require.Equal(t, 1, done)
							require.Equal(t, 1, argumentDone)
							require.Equal(t, text, preview.String())
						} else {
							completed = excelObject(t, w.Body.Bytes())
						}
						require.NotNil(t, completed)
						require.Equal(t, "completed", completed["status"])
						require.JSONEq(t, string(excelJSON(t, tools)), string(excelJSON(t, completed["tools"])))
						output := completed["output"].([]any)
						require.Len(t, output, 1)
						call := output[0].(map[string]any)
						assertIdentity(call)
						require.Equal(t, "functions.exec", excelCallQualifiedName(call))
						require.Equal(t, text, call[field])
						if stream {
							require.Equal(t, doneItem, call)
						}
						// A different cache key gives a fresh replay scope: the complete
						// client history must be sufficient without a saved native item.
						payload["prompt_cache_key"], payload["tool_choice"] = t.Name()+"/stateless", "none"
						payload["input"] = append(payload["input"].([]any), call, map[string]any{"type": callType + "_output", "call_id": "native_call", "output": "synthetic result"})
						freshScope, _, _, err := excelSessionScope(context.Background(), excelTestAccount(), payload, payload["input"])
						require.NoError(t, err)
						require.NotEqual(t, scope, freshScope)
						_, exists := excelToolReplay.get(freshScope, "native_call")
						require.False(t, exists)
						raw = excelJSON(t, payload)
						c, w = excelTestContext(string(raw))
						_, err = excelPublicForward(service, c, excelTestAccount(), raw, "responses")
						require.NoError(t, err, w.Body.String())
						require.Contains(t, w.Body.String(), "history accepted")
						require.Equal(t, 2, requests)
					})
				}
			}
		}
	}
}

func TestExcelPublicToolPublicationTerminals(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, tc := range []struct {
			kind                      string
			transported, terminalOnly bool
			status, name              string
		}{
			// Native and transported tools retain declared literal names.
			{"function", false, false, "completed", "literal.exec"},
			{"function", true, false, "completed", "literal.exec"},
			{"custom", false, false, "completed", "literal.exec"},
			{"custom", true, false, "completed", "literal.exec"},
			{"function", false, false, "completed", "undeclared.exec"},
			{"custom", false, false, "completed", "undeclared.exec"},
			// Completed terminal-only responses validate tools before publication.
			{"function", false, true, "completed", "literal.exec"},
			{"function", true, true, "completed", "literal.exec"},
			{"custom", false, true, "completed", "literal.exec"},
			{"custom", true, true, "completed", "literal.exec"},
			// Validated prefixes survive upstream failures only in streaming mode.
			{"function", false, false, "failed", "exec_-A09"},
			{"function", true, false, "failed", "exec_-A09"},
			{"custom", false, false, "failed", "exec_-A09"},
			{"custom", true, false, "failed", "exec_-A09"},
			{"function", false, false, "incomplete", "exec_-A09"},
			{"function", true, false, "incomplete", "exec_-A09"},
			{"custom", false, false, "incomplete", "exec_-A09"},
			{"custom", true, false, "incomplete", "exec_-A09"},
			// Failed terminal-only responses discard tools without parsing them.
			{"function", false, true, "failed", "literal.exec"},
			{"function", false, true, "incomplete", "literal.exec"},
		} {
			t.Run(fmt.Sprintf("stream=%t/%s/transport=%t/terminal_only=%t/%s/%s", stream, tc.kind, tc.transported, tc.terminalOnly, tc.status, tc.name), func(t *testing.T) {
				valid := tc.name != "undeclared.exec"
				success := valid && tc.status == "completed"
				declaredName := tc.name
				if !valid {
					declaredName = "literal.exec"
				}
				tools := excelTestNamespaceTools("functions.nested", map[string]any{"type": tc.kind, "name": declaredName})
				payload := excelPublicRequest("responses", stream)
				payload["tools"], payload["prompt_cache_key"] = tools, t.Name()
				field, typ, text := "arguments", "function_call", ` {"value":"private_payload"} `
				if tc.kind == "custom" {
					field, typ, text = "input", "custom_tool_call", "private_payload\r\n\\n"
				}
				native := map[string]any{"type": typ, "name": tc.name, "namespace": "functions.nested", "id": "native_item", "call_id": "native_call", "status": "completed", field: text}
				if tc.transported {
					native = excelNativeCall(t, map[string]any{"name": "functions.nested." + tc.name, field: text})
				}
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					current := native
					if tc.transported {
						current = excelFixtureProtocolCall(t, req, native, map[string]any{"name": "functions.nested." + tc.name, field: text})
					}
					wire := ""
					if !tc.terminalOnly {
						wireField, _ := excelCallField(current)
						wireText := current[wireField].(string)
						split := strings.Index(wireText, "private_payload")
						require.NotEqual(t, -1, split)
						wire += excelFrame(t, earlyParityStart(current, 0)) + excelFrame(t, earlyParityDelta(current, 0, wireText[:split])) + excelFrame(t, earlyParityDelta(current, 0, wireText[split:]))
						if tc.transported {
							wire += excelFixtureProtocolDoneFrames(t, current, 0)
						} else {
							if tc.kind == "custom" {
								wire += excelFrame(t, map[string]any{"type": "response.custom_tool_call_input.done", "output_index": 0, "item_id": current["id"], "input": current["input"]})
							}
							wire += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": current})
						}
					}
					response := excelCompletedResponse([]any{current})
					response["status"] = tc.status
					if tc.status == "failed" {
						response["error"] = map[string]any{"code": "original_failure", "message": "original failure"}
					}
					if tc.status == "incomplete" {
						response["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
					}
					wire += excelFrame(t, map[string]any{"type": "response." + tc.status, "response": response})
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				raw := excelJSON(t, payload)
				c, w := excelTestContext(string(raw))
				setCodexToolNameReverse(c, map[string]string{tc.name: "functions.nested." + tc.name})
				_, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
				if success {
					require.NoError(t, err, w.Body.String())
				} else {
					require.Error(t, err)
				}
				require.Equal(t, 1, transport.calls)
				checkCall := func(call map[string]any) {
					t.Helper()
					require.True(t, valid, "invalid leaf name reached a public tool item")
					require.Equal(t, tc.name, call["name"])
					require.Equal(t, "functions.nested", call["namespace"])
					require.Equal(t, native["call_id"], call["call_id"])
				}
				done := 0
				if stream {
					for _, line := range strings.Split(w.Body.String(), "\n") {
						if !strings.HasPrefix(line, "data: {") {
							continue
						}
						event := excelObject(t, []byte(strings.TrimPrefix(line, "data: ")))
						if item, ok := event["item"].(map[string]any); ok && excelToolOutput(item) {
							checkCall(item)
							if event["type"] == "response.output_item.done" {
								done++
								if field == "arguments" {
									require.JSONEq(t, text, item[field].(string))
								} else {
									require.Equal(t, text, item[field])
								}
							}
						}
						if response, ok := event["response"].(map[string]any); ok {
							output, _ := response["output"].([]any)
							for _, rawCall := range output {
								checkCall(rawCall.(map[string]any))
							}
						}
					}
					wantDone := 0
					if success || valid && !tc.terminalOnly && !tc.transported {
						wantDone = 1
					}
					require.Equal(t, wantDone, done, w.Body.String())
				} else {
					got := excelObject(t, w.Body.Bytes())
					output, _ := got["output"].([]any)
					if success {
						require.Len(t, output, 1)
						call := output[0].(map[string]any)
						checkCall(call)
						if field == "arguments" {
							require.JSONEq(t, text, call[field].(string))
						} else {
							require.Equal(t, text, call[field])
						}
					} else {
						require.Empty(t, output)
					}
				}
				if !valid {
					require.NotContains(t, w.Body.String(), "private_payload")
					require.NotContains(t, w.Body.String(), "response.function_call_arguments.")
					require.NotContains(t, w.Body.String(), "response.custom_tool_call_input.")
					if tc.status == "completed" {
						require.Contains(t, w.Body.String(), "server_error")
						require.NotContains(t, w.Body.String(), "excel_tool_permission_denied")
						require.NotContains(t, w.Body.String(), "invalid_tool_name")
					} else {
						require.NotContains(t, w.Body.String(), "invalid_tool_name")
					}
				}
			})
		}
	}
}

func TestExcelPublicToolMarkerTextRemainsText(t *testing.T) {
	const text = "RAW\n<tool_call>{\"name\":\"functions.exec\",\"arguments\":{}}</tool_call>\n```json\n{\"name\":\"functions.exec\",\"input\":\"example\"}\n```"
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			message := map[string]any{"type": "message", "id": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": text}}}
			wire := excelFrame(t, earlyParityCompleted(message))
			transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
			}}
			payload := excelPublicRequest("responses", stream)
			payload["tools"] = excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"})
			raw := excelJSON(t, payload)
			c, w := excelTestContext(string(raw))
			_, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
			require.NoError(t, err, w.Body.String())
			var response map[string]any
			if stream {
				for _, line := range strings.Split(w.Body.String(), "\n") {
					if !strings.HasPrefix(line, "data: {") {
						continue
					}
					event := excelObject(t, []byte(strings.TrimPrefix(line, "data: ")))
					if event["type"] == "response.completed" {
						response = event["response"].(map[string]any)
					}
					if item, ok := event["item"].(map[string]any); ok {
						require.False(t, excelToolOutput(item))
					}
				}
			} else {
				response = excelObject(t, w.Body.Bytes())
			}
			require.NotNil(t, response)
			require.Equal(t, []any{message}, response["output"])
		})
	}
}

func TestExcelPublicResponseToolsMetadata(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, status := range []string{"completed", "failed", "incomplete"} {
			for _, present := range []bool{false, true} {
				for _, directory := range []string{"absent", "empty", "mixed", "none"} {
					name := directory + "/" + status + "/" + map[bool]string{true: "sse", false: "buffered_json"}[stream] + "/" + map[bool]string{true: "tools", false: "missing"}[present]
					t.Run(name, func(t *testing.T) {
						payload := excelPublicRequest("responses", stream)
						want := []any{}
						if directory == "empty" {
							payload["tools"] = []any{}
						}
						if directory == "mixed" || directory == "none" {
							want = []any{map[string]any{"type": "namespace", "name": "client", "tools": []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object", "properties": map[string]any{"tools": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}}}, map[string]any{"type": "custom", "name": "script", "format": map[string]any{"type": "text"}}}}, map[string]any{"type": "web_search"}, map[string]any{"type": "file_search"}}
							payload["tools"] = want
						}
						if directory == "none" {
							payload["tool_choice"] = "none"
						}
						business := map[string]any{"tools": []any{"business_catalog"}}
						response := excelCompletedResponse([]any{})
						response["status"] = status
						response["metadata"] = business
						if status == "failed" {
							response["error"] = map[string]any{"code": "original_failure", "message": "original failure"}
						}
						if status == "incomplete" {
							response["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
						}
						if present {
							response["tools"] = []any{map[string]any{"type": "function", "name": "run_officejs"}}
						}
						wire := ""
						for _, phase := range []string{"created", "in_progress"} {
							interim := cloneExcelObject(response)
							interim["status"] = "in_progress"
							delete(interim, "error")
							delete(interim, "incomplete_details")
							wire += excelFrame(t, map[string]any{"type": "response." + phase, "response": interim})
						}
						wire += excelFrame(t, map[string]any{"type": "response." + status, "response": response})
						transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
							return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
						}}
						raw := excelJSON(t, payload)
						c, w := excelTestContext(string(raw))
						_, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
						if status == "completed" {
							require.NoError(t, err, w.Body.String())
						} else {
							require.Error(t, err)
						}
						check := func(got map[string]any) {
							if present {
								require.JSONEq(t, string(excelJSON(t, want)), string(excelJSON(t, got["tools"])))
							} else {
								require.NotContains(t, got, "tools")
							}
							require.Equal(t, business, got["metadata"])
						}
						checkFailure := func(got map[string]any) {
							// Failure terminals restore only the locally declared catalog.
							if present {
								require.JSONEq(t, string(excelJSON(t, want)), string(excelJSON(t, got["tools"])))
							} else {
								require.NotContains(t, got, "tools")
							}
							require.NotContains(t, got, "metadata")
							require.Empty(t, got["output"])
							require.Equal(t, response["usage"], got["usage"])
							require.Equal(t, status, got["status"])
							if status == "failed" {
								wantError := cloneExcelObject(response["error"].(map[string]any))
								wantError["type"] = "server_error"
								require.Equal(t, wantError, got["error"])
							}
							if status == "incomplete" {
								require.Equal(t, response["incomplete_details"], got["incomplete_details"])
							}
						}
						if stream {
							count := 0
							for _, line := range strings.Split(w.Body.String(), "\n") {
								if !strings.HasPrefix(line, "data: {") {
									continue
								}
								event := excelObject(t, []byte(strings.TrimPrefix(line, "data: ")))
								if got, ok := event["response"].(map[string]any); ok {
									if event["type"] == "response.failed" || event["type"] == "response.incomplete" {
										checkFailure(got)
									} else {
										check(got)
									}
									count++
								}
							}
							require.Equal(t, 3, count, w.Body.String())
						} else {
							got := excelObject(t, w.Body.Bytes())
							if status == "completed" {
								check(got)
								require.Equal(t, status, got["status"])
								require.Equal(t, response["error"], got["error"])
							} else {
								checkFailure(got)
							}
						}
					})
				}
			}
		}
	}
}

func TestExcelResponsesPromptPrefixOrderAndTranslationPreservation(t *testing.T) {
	const instructions = "  请将用户提供的正文翻译成英文，保留换行和引号，仅返回译文。\n"
	const body = "第一行：\"你好\"\n第二行：C:\\work；字面量 \\n  "
	history := []any{
		map[string]any{"role": "user", "content": "请将接下来的正文翻译成英文，保留原有格式。"},
		map[string]any{"role": "assistant", "content": "请提供正文。"},
		map[string]any{"role": "user", "content": body},
	}
	tools := []any{map[string]any{"type": "function", "name": "Bash", "parameters": map[string]any{"type": "object", "properties": map[string]any{"command": map[string]any{"type": "string"}}}}}
	for _, toolCase := range []string{"tools", "no_tools", "tool_choice_none"} {
		for _, instructionCase := range []struct {
			name    string
			present bool
			text    string
		}{
			{name: "translation", present: true, text: instructions},
			{name: "absent"},
			{name: "empty", present: true},
			{name: "whitespace", present: true, text: " \n\t "},
		} {
			t.Run(toolCase+"/"+instructionCase.name, func(t *testing.T) {
				payload := excelPublicRequest("responses", false)
				payload["input"] = history
				delete(payload, "instructions")
				delete(payload, "tools")
				delete(payload, "tool_choice")
				if instructionCase.present {
					payload["instructions"] = instructionCase.text
				}
				if toolCase != "no_tools" {
					payload["tools"] = tools
				}
				if toolCase == "tool_choice_none" {
					payload["tool_choice"] = "none"
				}
				var activeTools any
				if toolCase == "tools" {
					activeTools = tools
				}
				promptPrepared, err := prepareExcelTools(map[string]any{"tools": activeTools, "tool_choice": payload["tool_choice"]})
				require.NoError(t, err)
				catalog, err := excelToolInstructionsPrepared(promptPrepared, activeTools, nil, excelAllowsMultipleToolCalls(payload))
				require.NoError(t, err)
				if toolCase == "tool_choice_none" {
					catalog += " This request sets tool_choice:none. Do not invoke any tools, including native web search."
				}
				wantPrefix := []string{catalog}
				if toolCase == "tools" {
					reminder, err := excelToolProtocolReminderPrepared(promptPrepared, excelAllowsMultipleToolCalls(payload))
					require.NoError(t, err)
					require.NotEmpty(t, reminder)
					wantPrefix = append(wantPrefix, reminder)
				}
				if instructionCase.name == "translation" {
					wantPrefix = append(wantPrefix, instructions)
				}
				raw := excelJSON(t, payload)
				c, _ := excelTestContext(string(raw))
				normalized, err := normalizeExcelResponsesBody(c, excelTestAccount(), raw, nil, false)
				require.NoError(t, err)
				outbound := excelObject(t, normalized)
				require.NotContains(t, outbound, "instructions")
				input := outbound["input"].([]any)
				require.NotContains(t, string(normalized), excelRAWRuntimePrefix)
				require.Len(t, input, len(wantPrefix)+len(history))
				for index, text := range wantPrefix {
					require.Equal(t, map[string]any{
						"type": "message", "role": "developer",
						"content": []any{map[string]any{"type": "input_text", "text": text}},
					}, input[index])
				}
				for index, original := range history {
					want := original.(map[string]any)
					message := input[len(wantPrefix)+index].(map[string]any)
					require.Equal(t, "message", message["type"])
					require.Equal(t, want["role"], message["role"], "history roles and order must remain unchanged")
					content := message["content"].([]any)
					require.Len(t, content, 1)
					part := content[0].(map[string]any)
					contentType := "input_text"
					if want["role"] == "assistant" {
						contentType = "output_text"
					}
					require.Equal(t, contentType, part["type"])
					require.Equal(t, want["content"], part["text"], "translation requirements and body must remain verbatim at the original history offset")
				}
			})
		}
	}
}

func TestExcelPublicOutboundToolResultIdentity(t *testing.T) {
	for _, tc := range []struct {
		protocol         ExcelToolProtocol
		cached           bool
		identifiedResult int
	}{
		{ExcelToolProtocolRAW, false, 1},
		{ExcelToolProtocolJSON, false, 3},
		{ExcelToolProtocolJSONRaw, false, 1},
		{ExcelToolProtocolJSON, true, 3},
	} {
		t.Run(fmt.Sprintf("%s/cached=%t", tc.protocol, tc.cached), func(t *testing.T) {
			payload := excelCodecRequest()
			payload["prompt_cache_key"] = t.Name()
			history := payload["input"].([]any)
			identified := history[tc.identifiedResult].(map[string]any)
			identified["id"] = "http-result-" + identified["call_id"].(string)
			calls, results := map[string]map[string]any{}, map[string]map[string]any{}
			for _, index := range []int{0, 2} {
				call, result := history[index].(map[string]any), history[index+1].(map[string]any)
				callID := call["call_id"].(string)
				calls[callID], results[callID] = call, result
			}
			if tc.cached {
				payload["input"] = []any{history[1], history[3]}
				prepared, err := prepareExcelTools(payload, tc.protocol)
				require.NoError(t, err)
				scope, _, _, err := excelSessionScope(context.Background(), excelTestAccount(), payload, payload["input"])
				require.NoError(t, err)
				records := map[string]map[string]any{}
				for callID, call := range calls {
					native, client, _, err := excelRebuildHistoryCallPrepared(call, scope, prepared, prepared.catalog)
					require.NoError(t, err)
					records[callID] = map[string]any{"native": native, "client": client}
				}
				require.NoError(t, excelToolReplay.putBatch(scope, records))
			}
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				outbound := excelObject(t, body)
				wireCalls, wireResults := map[string]map[string]any{}, map[string]map[string]any{}
				for _, value := range outbound["input"].([]any) {
					item := value.(map[string]any)
					callID, _ := item["call_id"].(string)
					if item["type"] == "function_call" {
						wireCalls[callID] = item
					} else if item["type"] == "function_call_output" {
						wireResults[callID] = item
					}
				}
				require.Len(t, wireCalls, 2)
				require.Len(t, wireResults, 2)
				for callID, result := range results {
					call, output := wireCalls[callID], wireResults[callID]
					require.NotNil(t, call)
					require.NotNil(t, output)
					require.Equal(t, excelFunctionOutputItemID(callID), call["id"])
					require.Equal(t, callID, output["call_id"])
					require.Equal(t, "function_call_output", output["type"])
					expectedID, expectedExists := result["id"]
					actualID, actualExists := output["id"]
					require.Equal(t, expectedExists, actualExists)
					require.Equal(t, expectedID, actualID)
					require.Equal(t, result["output"], output["output"])
					envelope := excelFixtureDecodeHistory(t, call, tc.protocol)
					require.Equal(t, excelCallQualifiedName(calls[callID]), envelope["name"])
				}
				return excelTestSSE(t), nil
			}}
			service := excelPublicTestService(t, transport)
			service.settingService = excelRuntimeSettings(t, "[]", "50", "error")
			require.NoError(t, service.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelToolTransport, fmt.Sprintf(`{"default":%q,"models":{}}`, tc.protocol)))
			raw := excelJSON(t, payload)
			c, w := excelTestContext(string(raw))
			_, err := excelPublicForward(service, c, excelTestAccount(), raw, "responses")
			require.NoError(t, err, w.Body.String())
			require.Equal(t, 1, transport.calls)
		})
	}
}

func TestExcelPublicOutboundPromptPrefixAndSerialization(t *testing.T) {
	for _, parallel := range []bool{false, true} {
		t.Run(map[bool]string{false: "single", true: "parallel"}[parallel], func(t *testing.T) {
			var previous []any
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				outbound := excelObject(t, body)
				input := outbound["input"].([]any)
				text := func(index int) string {
					message := input[index].(map[string]any)
					require.Equal(t, "developer", message["role"])
					return message["content"].([]any)[0].(map[string]any)["text"].(string)
				}
				require.Contains(t, text(0), "Shell quoting does not change JSON quoting")
				require.Contains(t, text(1), "Double quotes inside shell single quotes still need JSON escaping")
				require.Equal(t, "client instructions", text(2))
				for _, prompt := range []string{text(0), text(1)} {
					var innerText, outerText string
					for _, line := range strings.Split(prompt, "\n") {
						if strings.HasPrefix(line, "Inner JSON: ") {
							innerText = strings.TrimPrefix(line, "Inner JSON: ")
						}
						if strings.HasPrefix(line, "Outer arguments JSON: ") {
							outerText = strings.TrimPrefix(line, "Outer arguments JSON: ")
						}
					}
					require.NotEmpty(t, innerText)
					require.NotEmpty(t, outerText)
					outer := excelObject(t, []byte(outerText))
					require.Equal(t, innerText, outer["code"])
					inner := excelObject(t, []byte(outer["code"].(string)))
					require.Equal(t, "first line\nsecond \"quoted\" line; sh -c 'echo \"$HOME\"'; C:\\work; literal \\n", inner["arguments"].(map[string]any)["TEXT_FIELD"])
				}
				if previous != nil {
					require.Greater(t, len(input), len(previous))
					require.Equal(t, previous, input[:len(previous)], "each turn must strictly append after the stable developer prefix and history")
				}
				previous = input
				source := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
			}}
			payload := excelPublicRequest("responses", false)
			payload["instructions"] = "client instructions"
			payload["parallel_tool_calls"] = parallel
			payload["tools"] = []any{map[string]any{"type": "function", "name": "Bash", "parameters": map[string]any{"type": "object", "properties": map[string]any{"command": map[string]any{"type": "string"}}}}}
			history := []any{map[string]any{"role": "user", "content": "first"}}
			for turn := 0; turn < 3; turn++ {
				payload["input"] = history
				raw := excelJSON(t, payload)
				c, _ := excelTestContext(string(raw))
				service := excelPublicTestService(t, transport)
				service.settingService = excelRuntimeSettings(t, "[]", "50", "error")
				require.NoError(t, service.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelToolTransport, `{"default":"json","models":{}}`))
				result, err := excelPublicForward(service, c, excelTestAccount(), raw, "responses")
				require.NoError(t, err)
				require.True(t, result.ResponsesFinalUsageCaptured)
				history = append(history, map[string]any{"role": "assistant", "content": "reply"}, map[string]any{"role": "user", "content": "continue"})
			}
			require.Equal(t, 3, transport.calls)
		})
	}
}

func TestExcelContextCompactThresholdIngress(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, tc := range []struct {
			name       string
			threshold  string
			management any
			want       any
		}{
			{"default", "", nil, []any{map[string]any{"type": "compaction", "compact_threshold": float64(918000)}}},
			{"custom", "456789", nil, []any{map[string]any{"type": "compaction", "compact_threshold": float64(456789)}}},
			{"client", "456789", []any{map[string]any{"type": "compaction", "compact_threshold": float64(12345)}}, []any{map[string]any{"type": "compaction", "compact_threshold": float64(12345)}}},
			{"client_empty", "456789", []any{}, []any{}},
		} {
			t.Run(ingress+"/"+tc.name, func(t *testing.T) {
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					body, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					require.Equal(t, tc.want, excelObject(t, body)["context_management"])
					wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				}}
				s := excelPublicTestService(t, transport)
				s.settingService = excelRuntimeSettings(t, "[]", "50", "error")
				require.NoError(t, s.settingService.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelContextCompactThreshold, tc.threshold))
				payload := excelPublicRequest(ingress, false)
				if tc.management != nil {
					payload["context_management"] = tc.management
				}
				raw := excelJSON(t, payload)
				c, w := excelTestContext(string(raw))
				_, err := excelPublicForward(s, c, excelTestAccount(), raw, ingress)
				require.NoError(t, err, w.Body.String())
				require.Equal(t, 1, transport.calls)
			})
		}
	}
}

func TestExcelContextCompactThresholdRetrySnapshot(t *testing.T) {
	synctest.Test(t, excelTestContextCompactThresholdRetrySnapshot)
}

func excelTestContextCompactThresholdRetrySnapshot(t *testing.T) {
	t.Helper()
	settings := excelRuntimeSettings(t, "[1,1]", "50", "error")
	require.NoError(t, settings.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelContextCompactThreshold, "456789"))
	attempts := 0
	transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		attempts++
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.Equal(t, float64(456789), excelObject(t, body)["context_management"].([]any)[0].(map[string]any)["compact_threshold"])
		if attempts == 1 {
			require.NoError(t, settings.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelContextCompactThreshold, "654321"))
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After-Ms": []string{"1"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"rate_limit_exceeded"}}`))}, nil
		}
		wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
		if attempts == 2 {
			wire = excelFrame(t, map[string]any{"type": "error", "error": map[string]any{"code": "rate_limit_exceeded"}})
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Retry-After-Ms": []string{"1"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
	}}
	s := excelPublicTestService(t, transport)
	s.settingService = settings
	raw := excelJSON(t, excelPublicRequest("responses", true))
	c, w := excelTestContext(string(raw))
	result, err := excelPublicForward(s, c, excelTestAccount(), raw, "responses")
	require.NoError(t, err, w.Body.String())
	require.True(t, result.StreamCompleted)
	require.Equal(t, 3, attempts)
	require.Equal(t, 654321, settings.GetOpenAIExcelSettings(context.Background()).ContextCompactThreshold)
}

func TestExcelNormalizeCanonicalRequestBoundaries(t *testing.T) {
	account := excelTestAccount()
	ctx := context.WithValue(context.Background(), excelIdentityContextKey{}, excelIdentity{11, 12})
	for _, effort := range []string{"x-high", "extra-high", "extra_high"} {
		for _, management := range []any{nil, false, map[string]any{}} {
			raw := map[string]any{"model": "gpt-5.6-sol", "input": "hello", "reasoning": map[string]any{"effort": effort}, "context_management": management, "unknown_private": true, "parallel_tool_calls": true, "metadata": map[string]any{"task_id": "forged", "turn_id": "forged", "agent_iteration": 99, "bps_tools_version": "forged", "user_id": "forged", "big": json.Number("9007199254740993"), "bool": true, "float": 1.5, "nil": nil, "array": []any{}, strings.Repeat("界", 65): strings.Repeat("文", 513)}}
			b, err := normalizeExcelResponsesBody(ctx, account, excelJSON(t, raw), nil, true)
			require.NoError(t, err)
			out := excelObject(t, b)
			require.Len(t, out, 8)
			require.NotContains(t, out, "unknown_private")
			require.NotContains(t, out, "parallel_tool_calls")
			require.Equal(t, "xhigh", out["reasoning_effort"])
			require.Equal(t, float64(918000), out["context_management"].([]any)[0].(map[string]any)["compact_threshold"])
			meta := out["metadata"].(map[string]any)
			require.Equal(t, "1", meta["agent_iteration"])
			require.NotEqual(t, "forged", meta["task_id"])
			require.NotEqual(t, "forged", meta["turn_id"])
			require.Equal(t, "9007199254740993", meta["big"])
			require.Equal(t, "True", meta["bool"])
			require.Equal(t, "1.5", meta["float"])
			for _, key := range []string{"nil", "array", "bps_tools_version", "user_id"} {
				require.NotContains(t, meta, key)
			}
			require.Equal(t, strings.Repeat("文", 512), meta[strings.Repeat("界", 64)])
			items := out["input"].([]any)
			require.Equal(t, "developer", items[0].(map[string]any)["role"])
			require.Contains(t, string(b), "external API client")
		}
	}
	user := map[string]any{"role": "user", "content": "hello", "internal_chat_message_metadata_passthrough": map[string]any{"turn_id": "a"}}
	call := map[string]any{"type": "function_call", "name": "old_tool", "call_id": "visible", "arguments": "{}"}
	first := map[string]any{"model": "gpt-5.6-sol", "input": []any{user, call}}
	a, err := normalizeExcelResponsesBody(ctx, account, excelJSON(t, first), nil, true)
	require.NoError(t, err)
	user["internal_chat_message_metadata_passthrough"] = map[string]any{"turn_id": "b"}
	first["input"] = []any{user, call, map[string]any{"type": "function_call_output", "call_id": "visible", "output": ""}}
	b, err := normalizeExcelResponsesBody(ctx, account, excelJSON(t, first), nil, true)
	require.NoError(t, err)
	aa, bb := excelObject(t, a), excelObject(t, b)
	require.Equal(t, aa["input"], bb["input"].([]any)[:len(aa["input"].([]any))])
	require.Equal(t, aa["metadata"].(map[string]any)["task_id"], bb["metadata"].(map[string]any)["task_id"])
	require.Equal(t, aa["metadata"].(map[string]any)["turn_id"], bb["metadata"].(map[string]any)["turn_id"])
	require.Equal(t, "2", bb["metadata"].(map[string]any)["agent_iteration"])
	require.NotContains(t, string(b), "internal_chat_message_metadata_passthrough")
}

func TestExcelPublicCompatHistoryBoundaries(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, scenario := range []string{"pending", "empty_string", "empty_array", "missing_payload", "empty_payload", "null_payload", "bad_json", "array_payload", "bad_result", "omitted_result_content"} {
			t.Run(ingress+"/"+scenario, func(t *testing.T) {
				valid := scenario == "pending" || scenario == "empty_string" || scenario == "empty_array" || (ingress == "messages" && scenario == "omitted_result_content")
				var payload any = "{}"
				if ingress == "messages" {
					payload = map[string]any{}
				}
				switch scenario {
				case "empty_payload":
					payload = ""
				case "null_payload":
					payload = nil
				case "bad_json":
					payload = "{"
				case "array_payload":
					if ingress == "messages" {
						payload = []any{}
					} else {
						payload = "[]"
					}
				}
				var content any = ""
				if scenario == "empty_array" {
					content = []any{}
				}
				if scenario == "bad_result" {
					content = 123
				}
				raw := excelPublicRequest(ingress, false)
				switch ingress {
				case "responses":
					call := map[string]any{"type": "function_call", "name": "lookup", "call_id": "visible_boundary", "arguments": payload}
					if scenario == "missing_payload" {
						delete(call, "arguments")
					}
					items := []any{map[string]any{"role": "user", "content": "hello"}, call}
					if scenario != "pending" {
						result := map[string]any{"type": "function_call_output", "call_id": "visible_boundary", "output": content}
						if scenario == "omitted_result_content" {
							delete(result, "output")
						}
						items = append(items, result)
					}
					raw["input"] = items
				case "chat":
					function := map[string]any{"name": "lookup", "arguments": payload}
					if scenario == "missing_payload" {
						delete(function, "arguments")
					}
					messages := []any{map[string]any{"role": "user", "content": "hello"}, map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"type": "function", "id": "visible_boundary", "function": function}}}}
					if scenario != "pending" {
						result := map[string]any{"role": "tool", "tool_call_id": "visible_boundary", "content": content}
						if scenario == "omitted_result_content" {
							delete(result, "content")
						}
						messages = append(messages, result)
					}
					raw["messages"] = messages
				case "messages":
					call := map[string]any{"type": "tool_use", "name": "lookup", "id": "visible_boundary", "input": payload}
					if scenario == "missing_payload" {
						delete(call, "input")
					}
					messages := []any{map[string]any{"role": "user", "content": "hello"}, map[string]any{"role": "assistant", "content": []any{call}}}
					if scenario != "pending" {
						result := map[string]any{"type": "tool_result", "tool_use_id": "visible_boundary", "content": content}
						if scenario == "omitted_result_content" {
							delete(result, "content")
						}
						messages = append(messages, map[string]any{"role": "user", "content": []any{result}})
					}
					raw["messages"] = messages
				}
				var sent map[string]any
				transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					data, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					require.NoError(t, decodeExcelRequestJSON(data, &sent))
					return excelTestSSE(t), nil
				}}
				body := excelJSON(t, raw)
				c, w := excelTestContext(string(body))
				_, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), body, ingress)
				if !valid {
					require.Error(t, err)
					require.Equal(t, 400, w.Code)
					require.Zero(t, transport.calls)
					return
				}
				require.NoError(t, err)
				require.Equal(t, 1, transport.calls)
				calls, outputs := 0, 0
				for _, value := range sent["input"].([]any) {
					item := value.(map[string]any)
					if item["type"] == "function_call" {
						calls++
						require.Equal(t, "visible_boundary", item["call_id"])
						envelope := excelFixtureDecodeHistory(t, item, ExcelToolProtocolRAW)
						require.Equal(t, map[string]any{"name": "lookup", "arguments": map[string]any{}}, envelope)
					}
					if item["type"] == "function_call_output" {
						outputs++
						value, exists := item["output"]
						require.True(t, exists)
						require.Equal(t, content, value)
					}
				}
				require.Equal(t, 1, calls)
				if scenario == "pending" {
					require.Zero(t, outputs)
				} else {
					require.Equal(t, 1, outputs)
				}
			})
		}
	}
}

func TestExcelMessagesPublicCompletesToolsAfterTerminal(t *testing.T) {
	for _, ending := range []string{"completed", "failed", "incomplete", "eof"} {
		t.Run(ending, func(t *testing.T) {
			first := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "first"}})
			first["call_id"] = t.Name() + "_first"
			second := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "second"}})
			second["id"], second["call_id"] = "fc_second", t.Name()+"_second"
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				output := excelFixtureProtocolOutput(t, req, []any{first, second})
				source := ""
				for index, value := range output {
					call := value.(map[string]any)
					source += excelFrame(t, earlyParityStart(call, index)) + excelFrame(t, earlyParityDelta(call, index, call["arguments"].(string))) + excelFixtureProtocolDoneFrames(t, call, index)
				}
				if ending != "eof" {
					response := excelCompletedResponse(output)
					response["status"] = ending
					source += excelFrame(t, map[string]any{"type": "response." + ending, "response": response})
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
			}}
			payload := excelPublicRequest("messages", true)
			payload["parallel_tool_calls"] = true
			payload["tools"] = []any{map[string]any{"name": "lookup", "input_schema": map[string]any{"type": "object"}}}
			raw := excelJSON(t, payload)
			c, w := excelTestContext(string(raw))
			_, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "messages")
			if ending != "completed" {
				require.Error(t, err)
				require.NotContains(t, w.Body.String(), `"type":"message_stop"`)
			} else {
				require.NoError(t, err)
			}
			stopped := map[int]bool{}
			arguments := map[int]string{}
			count := 0
			for _, line := range strings.Split(w.Body.String(), "\n") {
				if !strings.HasPrefix(line, "data: {") {
					continue
				}
				event := excelObject(t, []byte(strings.TrimPrefix(line, "data: ")))
				index := int(excelNumber(event["index"]))
				switch event["type"] {
				case "content_block_start":
					if block, ok := event["content_block"].(map[string]any); ok && block["type"] == "tool_use" {
						count++
					}
				case "content_block_delta":
					if delta, ok := event["delta"].(map[string]any); ok && delta["type"] == "input_json_delta" {
						require.False(t, stopped[index])
						arguments[index] += delta["partial_json"].(string)
					}
				case "content_block_stop":
					stopped[index] = true
				}
			}
			if ending == "completed" {
				require.Equal(t, 2, count)
				require.Len(t, stopped, 2)
				require.Equal(t, `{"q":"first"}`, arguments[0])
				require.Equal(t, `{"q":"second"}`, arguments[1])
			} else {
				require.Equal(t, 1, count)
				require.Empty(t, stopped)
				require.Equal(t, `{"q":"first"}`, arguments[0])
			}
		})
	}
}

func TestExcelPublicTextEOFDoesNotPromoteInterimUsage(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		for _, stream := range []bool{false, true} {
			t.Run(ingress+map[bool]string{false: "/buffered", true: "/stream"}[stream], func(t *testing.T) {
				prior := excelCompletedResponse([]any{})
				prior["status"] = "in_progress"
				source := excelFrame(t, map[string]any{"type": "response.in_progress", "response": prior}) + excelFrame(t, map[string]any{"type": "response.output_text.delta", "item_id": "msg_eof", "output_index": 0, "content_index": 0, "delta": "partial"})
				transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
				}}
				raw := excelJSON(t, excelPublicRequest(ingress, stream))
				c, _ := excelTestContext(string(raw))
				result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, ingress)
				require.Error(t, err)
				require.NotNil(t, result)
				require.False(t, result.StreamCompleted)
				require.False(t, result.ResponsesFinalUsageCaptured)
				require.False(t, result.BillableFailure)
				require.Zero(t, result.Usage.InputTokens)
				require.Zero(t, result.Usage.OutputTokens)
			})
		}
	}
}

func TestExcelMessagesNativePlanErrorProvenance(t *testing.T) {
	for _, failed := range []bool{false, true} {
		for _, content := range []string{"Plan updated", "", "failed: permission denied"} {
			id := "call_bridge_v1_n_" + strings.Repeat("a", 32)
			payload := excelPublicRequest("messages", false)
			payload["messages"] = []any{map[string]any{"role": "user", "content": "hello"}, map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": id, "name": "update_plan", "input": map[string]any{"plan": []any{}}}}}, map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": content, "is_error": failed}}}}
			var sent map[string]any
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.NoError(t, decodeExcelRequestJSON(body, &sent))
				return excelTestSSE(t), nil
			}}
			raw := excelJSON(t, payload)
			c, _ := excelTestContext(string(raw))
			_, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "messages")
			require.NoError(t, err)
			found, foundCall := false, false
			for _, value := range sent["input"].([]any) {
				item := value.(map[string]any)
				if item["type"] == "function_call" {
					foundCall = true
					require.Equal(t, "update_plan", item["name"])
					require.Equal(t, id, item["call_id"])
					require.JSONEq(t, `{"summary":"Update task plan","plan":[]}`, item["arguments"].(string))
				}
				if item["type"] != "function_call_output" {
					continue
				}
				found = true
				require.NotContains(t, item, "_excel_tool_result_error")
				if failed {
					actual := excelObject(t, []byte(item["output"].(string)))
					require.Equal(t, true, actual["is_error"])
					require.Equal(t, content, actual["output"])
					require.NotContains(t, actual, "status")
				} else if content == "Plan updated" {
					require.Equal(t, `{"status":"ok"}`, item["output"])
				} else {
					require.Equal(t, content, item["output"])
				}
			}
			require.True(t, found)
			require.True(t, foundCall)
		}
	}
}

func TestExcelNormalizeRequest(t *testing.T) {
	account := excelTestAccount()
	ctx := context.WithValue(context.Background(), excelIdentityContextKey{}, excelIdentity{11, 12})
	original := map[string]any{"model": "gpt-5.6-sol", "input": "hello", "instructions": "policy", "reasoning": map[string]any{"effort": "high"}, "context_management": []any{}, "metadata": map[string]any{"task_id": "untrusted"}, "tools": []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}}
	b, err := normalizeExcelResponsesBody(ctx, account, excelJSON(t, original), nil, false)
	require.NoError(t, err)
	out := excelObject(t, b)
	require.Equal(t, true, out["stream"])
	require.Equal(t, false, out["store"])
	require.Equal(t, "explicit", out["model_selection"])
	require.Equal(t, "high", out["reasoning_effort"])
	require.Empty(t, out["context_management"])
	require.NotContains(t, out, "tools")
	require.NotContains(t, out, "instructions")
	require.NotContains(t, out, "reasoning")
	input := out["input"].([]any)
	require.Equal(t, "developer", input[0].(map[string]any)["role"])
	require.Contains(t, string(b), "as separate run_officejs calls")
	require.NotEqual(t, "untrusted", out["metadata"].(map[string]any)["task_id"])
}

// Fields Excel cannot carry are dropped from the forwarded body and recorded as
// degradations, so the request still reaches upstream.
func TestExcelNormalizeDropsUnsupportedFields(t *testing.T) {
	account := excelTestAccount()
	for _, field := range []string{"previous_response_id", "conversation", "background", "tool_choice", "include"} {
		ctx, degradations := withExcelDegradations(context.WithValue(context.Background(), excelIdentityContextKey{}, excelIdentity{11, 12}))
		raw := map[string]any{"model": "gpt-5.6-sol", "input": "hello"}
		switch field {
		case "include":
			raw[field] = []any{"reasoning.encrypted_content"}
		case "tool_choice":
			raw[field] = map[string]any{"type": "function", "name": "lookup"}
		default:
			raw[field] = "value"
		}
		b, err := normalizeExcelResponsesBody(ctx, account, excelJSON(t, raw), nil, true)
		require.NoError(t, err)
		require.NotContains(t, excelObject(t, b), field)
		if field == "tool_choice" {
			require.Empty(t, degradations.list())
			require.Contains(t, string(b), "Invoke only the selected tool lookup")
		} else {
			require.Equal(t, []string{field}, degradations.list())
		}
	}

	// Client tool_choice is removed from the wire and enforced locally.
	ctx, degradations := withExcelDegradations(context.Background())
	b, err := normalizeExcelResponsesBody(ctx, account, excelJSON(t, map[string]any{"model": "gpt-5.6-sol", "input": "hello", "tool_choice": "auto"}), nil, true)
	require.NoError(t, err)
	require.NotContains(t, excelObject(t, b), "tool_choice")
	require.Empty(t, degradations.list())

	// none is enforced locally and does not advertise executable tools upstream.
	for _, choice := range []any{"none", map[string]any{"type": "none"}} {
		ctx, degradations := withExcelDegradations(context.Background())
		raw := map[string]any{"model": "gpt-5.6-sol", "input": "hello", "tool_choice": choice, "tools": []any{map[string]any{"type": "function", "name": "secret_lookup", "parameters": map[string]any{"type": "object"}}}}
		require.True(t, excelTestJSONOptions(t, raw).toolsDisabled)
		b, err := normalizeExcelResponsesBody(ctx, account, excelJSON(t, raw), nil, true)
		require.NoError(t, err)
		require.NotContains(t, excelObject(t, b), "tool_choice")
		require.NotContains(t, string(b), "secret_lookup")
		require.Contains(t, string(b), "Do not invoke any tools, including native web search.")
		require.Empty(t, degradations.list())
	}

	history := map[string]any{"type": "function_call", "id": "historic_item", "call_id": "historic_call", "name": "historic_lookup", "arguments": "{}", "status": "completed"}
	noneRequest := map[string]any{"model": "gpt-5.6-sol", "tool_choice": "none", "input": []any{history, map[string]any{"type": "function_call_output", "call_id": "historic_call", "output": "historical result"}}}
	b, err = normalizeExcelResponsesBody(context.Background(), account, excelJSON(t, noneRequest), nil, true)
	require.NoError(t, err)
	require.Contains(t, string(b), "historical result")
	require.Contains(t, string(b), "historic_lookup")
	require.Contains(t, string(b), "No client tools are available")
	_, _, _, err = prepareExcelOutput([]any{history}, excelTestCatalog(map[string]string{"historic_lookup": "function"}), excelTestJSONOptions(t, noneRequest))
	require.ErrorContains(t, err, "unauthorized")

	// reasoning.summary is dropped while the effort it carries still applies.
	ctx, degradations = withExcelDegradations(context.Background())
	b, err = normalizeExcelResponsesBody(ctx, account, excelJSON(t, map[string]any{"model": "gpt-5.6-sol", "input": "hello", "store": true, "reasoning": map[string]any{"effort": "high", "summary": "detailed"}}), nil, true)
	require.NoError(t, err)
	out := excelObject(t, b)
	require.Equal(t, "high", out["reasoning_effort"])
	require.Equal(t, false, out["store"])
	require.NotContains(t, out, "reasoning")
	require.Equal(t, []string{"reasoning.summary", "store"}, degradations.list())
}

// Structured output is degraded, not refused: the format declaration is removed
// and reported, and the model is left unconstrained. The schema is never pushed
// into the prompt, so a client asking for JSON may receive ordinary prose.
func TestExcelNormalizeDegradesStructuredOutput(t *testing.T) {
	account := excelTestAccount()
	for _, shape := range []struct {
		field string
		want  string
	}{
		{"response_format", "response_format"},
		{"text", "text.format"},
		{"output_config", "output_config.format"},
	} {
		for _, format := range []map[string]any{
			{"type": "json_object"},
			{"type": "json_schema", "schema": map[string]any{"type": "object"}},
		} {
			ctx, degradations := withExcelDegradations(context.Background())
			raw := map[string]any{"model": "gpt-5.6-sol", "input": "hello"}
			if shape.field == "response_format" {
				raw[shape.field] = format
			} else {
				raw[shape.field] = map[string]any{"format": format}
			}
			b, err := normalizeExcelResponsesBody(ctx, account, excelJSON(t, raw), nil, true)
			require.NoError(t, err)
			out := excelObject(t, b)
			require.NotContains(t, out, shape.field)
			require.NotContains(t, string(b), "json_schema")
			require.NotContains(t, string(b), "json_object")
			require.Equal(t, []string{shape.want}, degradations.list())
		}
	}
}

// Excel carries function and custom tools for real; only upstream-native tool
// types with no Excel representation are dropped.
func TestExcelNormalizeKeepsRealToolsAndDropsNativeOnes(t *testing.T) {
	account := excelTestAccount()
	ctx, degradations := withExcelDegradations(context.Background())
	raw := map[string]any{"model": "gpt-5.6-sol", "input": "hello", "tools": []any{
		map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}},
		map[string]any{"type": "custom", "name": "patch"},
		map[string]any{"type": "web_search"},
	}}
	b, err := normalizeExcelResponsesBody(ctx, account, excelJSON(t, raw), nil, true)
	require.NoError(t, err)
	require.Contains(t, string(b), "lookup")
	require.Contains(t, string(b), "patch")
	outbound := excelObject(t, b)
	require.NotContains(t, outbound, "tools")
	catalogSeen := false
	for _, value := range outbound["input"].([]any) {
		item, _ := value.(map[string]any)
		if item["role"] != "developer" {
			continue
		}
		for _, part := range item["content"].([]any) {
			text, _ := part.(map[string]any)["text"].(string)
			if _, directory, ok := strings.Cut(text, "Available client tools: "); ok {
				catalogSeen = true
				var tools []any
				require.NoError(t, json.Unmarshal([]byte(directory), &tools))
				require.Len(t, tools, 2)
				for _, tool := range tools {
					require.Contains(t, []string{"function", "custom"}, tool.(map[string]any)["type"])
				}
			}
		}
	}
	require.True(t, catalogSeen)
	require.Contains(t, string(b), "Native web search may be used when available")
	require.Equal(t, []string{"tools"}, degradations.list())

	// A request whose only tools are unsupported keeps working without any tools.
	ctx, degradations = withExcelDegradations(context.Background())
	raw["tools"] = []any{map[string]any{"type": "file_search"}}
	b, err = normalizeExcelResponsesBody(ctx, account, excelJSON(t, raw), nil, true)
	require.NoError(t, err)
	require.NotContains(t, excelObject(t, b), "tools")
	require.NotContains(t, string(b), "file_search")
	require.Equal(t, []string{"tools"}, degradations.list())

	// An all-function request keeps the real tool chain untouched.
	ctx, degradations = withExcelDegradations(context.Background())
	raw["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}
	b, err = normalizeExcelResponsesBody(ctx, account, excelJSON(t, raw), nil, true)
	require.NoError(t, err)
	require.Contains(t, string(b), "lookup")
	require.Empty(t, degradations.list())
}

func TestExcelParallelRequestNormalizationAndPlainText(t *testing.T) {
	ctx := context.WithValue(context.Background(), excelIdentityContextKey{}, excelIdentity{11, 12})
	for _, parallel := range []bool{false, true} {
		raw := map[string]any{"model": "gpt-5.6-sol", "input": "hello", "parallel_tool_calls": parallel, "tools": []any{map[string]any{"type": "function", "name": "lookup"}}, "text": map[string]any{"format": map[string]any{"type": "text"}}, "response_format": map[string]any{"type": "text"}}
		b, err := normalizeExcelResponsesBody(ctx, excelTestAccount(), excelJSON(t, raw), nil, true)
		require.NoError(t, err)
		output := excelObject(t, b)
		require.NotContains(t, output, "text")
		require.NotContains(t, output, "response_format")
		require.NotContains(t, output, "parallel_tool_calls", "parallel permission stays in client protocol and validation, not upstream fields")
		if parallel {
			require.Contains(t, string(b), "as separate run_officejs calls")
			require.NotContains(t, string(b), "For Bash")
		} else {
			require.Contains(t, string(b), "Return at most one client tool call.")
		}
	}
	for _, value := range []any{"true", float64(1), nil, []any{}, map[string]any{}} {
		b, err := normalizeExcelResponsesBody(ctx, excelTestAccount(), excelJSON(t, map[string]any{"model": "gpt-5.6-sol", "input": "hello", "parallel_tool_calls": value, "tools": []any{map[string]any{"type": "function", "name": "lookup"}}}), nil, true)
		require.NoError(t, err)
		require.Contains(t, string(b), "Return at most one client tool call.")
	}
}

func TestExcelParallelPermissionIngress(t *testing.T) {
	for _, tc := range []struct {
		name             string
		value            any
		present, allowed bool
	}{
		{"missing", nil, false, true}, {"true", true, true, true},
		{"false", false, true, false}, {"null", nil, true, false},
		{"number", 1, true, false}, {"string", "true", true, false},
		{"array", []any{true}, true, false}, {"object", map[string]any{"enabled": true}, true, false},
	} {
		for _, ingress := range []string{"responses", "chat", "messages"} {
			for _, stream := range []bool{false, true} {
				for _, shape := range []string{"single", "multiple"} {
					t.Run(tc.name+"/"+ingress+"/"+map[bool]string{false: "buffered", true: "stream"}[stream]+"/"+shape, func(t *testing.T) {
						payload := excelPublicRequest(ingress, stream)
						tool := map[string]any{"name": "lookup", "parameters": map[string]any{"type": "object"}}
						switch ingress {
						case "responses":
							tool["type"] = "function"
						case "chat":
							tool = map[string]any{"type": "function", "function": tool}
						case "messages":
							tool = map[string]any{"name": "lookup", "input_schema": map[string]any{"type": "object"}}
						}
						payload["tools"] = []any{tool}
						delete(payload, "parallel_tool_calls")
						if tc.present {
							payload["parallel_tool_calls"] = tc.value
						}
						require.Equal(t, tc.allowed, excelAllowsMultipleToolCalls(payload))
						preparedRequest := map[string]any{"tools": []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}}
						if tc.present {
							preparedRequest["parallel_tool_calls"] = tc.value
						}
						require.Equal(t, tc.allowed, excelTestJSONOptions(t, preparedRequest).parallel)
						envelope := map[string]any{"name": "lookup", "arguments": map[string]any{"q": "hello"}}
						native := excelNativeCall(t, envelope)
						output := []any{native}
						if shape == "multiple" {
							second := excelNativeCall(t, envelope)
							second["id"], second["call_id"] = "fc_second", "call_second"
							output = append(output, second)
						}
						for index, item := range output {
							item.(map[string]any)["call_id"] = t.Name() + strings.Repeat("_", index+1)
						}
						transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
							body, err := io.ReadAll(req.Body)
							require.NoError(t, err)
							input := excelObject(t, body)["input"].([]any)
							for _, index := range []int{0, 1} {
								prompt := input[index].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
								require.Equal(t, tc.allowed, strings.Contains(prompt, "as separate run_officejs calls"))
								require.Equal(t, tc.allowed, strings.Contains(prompt, "The client decides execution order and concurrency."))
							}
							wireOutput := excelFixtureProtocolOutput(t, req, output)
							source := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse(wireOutput)})
							return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(source))}, nil
						}}
						raw := excelJSON(t, payload)
						c, _ := excelTestContext(string(raw))
						result, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, ingress)
						require.Equal(t, 1, transport.calls, "parallel permission reaches the selected Excel path")
						if shape == "single" || tc.allowed && shape == "multiple" {
							require.NoError(t, err)
							require.True(t, result.ResponsesFinalUsageCaptured)
						} else {
							require.Error(t, err)
						}
					})
				}
			}
		}
	}
}

func TestExcelIdentityScopeAndImageRewrite(t *testing.T) {
	account := excelTestAccount()
	ctx := context.WithValue(context.Background(), excelIdentityContextKey{}, excelIdentity{11, 12})
	identity := []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_image", "image_url": "data:image/png;base64,dGVzdA=="}}}}
	raw := map[string]any{"model": "gpt-5.6-sol", "input": identity, "prompt_cache_key": "session"}
	first, err := normalizeExcelResponsesBody(ctx, account, excelJSON(t, raw), identity, true)
	require.NoError(t, err)
	rewritten := cloneExcelObject(raw)
	rewritten["input"] = []any{map[string]any{"role": "user", "content": "[image omitted]"}}
	second, err := normalizeExcelResponsesBody(ctx, account, excelJSON(t, rewritten), identity, true)
	require.NoError(t, err)
	require.Equal(t, excelObject(t, first)["metadata"], excelObject(t, second)["metadata"])
	other, err := normalizeExcelResponsesBody(context.WithValue(ctx, excelIdentityContextKey{}, excelIdentity{99, 12}), account, excelJSON(t, raw), identity, true)
	require.NoError(t, err)
	require.NotEqual(t, excelObject(t, first)["metadata"], excelObject(t, other)["metadata"])
	parent := int64(77)
	otherAccount := *account
	otherAccount.ParentAccountID = &parent
	other, err = normalizeExcelResponsesBody(ctx, &otherAccount, excelJSON(t, raw), identity, true)
	require.NoError(t, err)
	require.NotEqual(t, excelObject(t, first)["metadata"], excelObject(t, other)["metadata"])
}

func TestExcelNormalizePreparedConsumesDynamicDirectoryCarriers(t *testing.T) {
	raw := map[string]any{"model": "gpt-5.6-sol", "input": []any{map[string]any{"type": "additional_tools", "tools": []any{map[string]any{"type": "function", "name": "lookup"}}}, map[string]any{"role": "user", "content": "hello"}, map[string]any{"type": "tool_search_output", "tools": []any{map[string]any{"type": "custom", "name": "patch"}}}}}
	wire, err := normalizeExcelResponsesBody(context.Background(), excelTestAccount(), excelJSON(t, raw), nil, false)
	require.NoError(t, err)
	out := excelObject(t, wire)
	for _, value := range out["input"].([]any) {
		item := value.(map[string]any)
		require.NotContains(t, []string{"additional_tools", "tool_search_output"}, item["type"])
	}
	require.Contains(t, string(wire), "lookup")
	require.Contains(t, string(wire), "patch")
	require.Len(t, raw["input"], 3, "normalization preserves the client's original map")
}

func TestExcelSchemaPreflightRejectsBeforeImageUpload(t *testing.T) {
	for _, schema := range []any{map[string]any{"$ref": "https://private.invalid/schema"}, map[string]any{"type": "not-a-type"}} {
		t.Run(excelDigest(schema)[:8], func(t *testing.T) {
			transport := &excelTestHTTP{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				t.Fatal("schema must fail before uploads and model requests")
				return nil, nil
			}}
			payload := excelPublicRequest("responses", false)
			payload["input"] = []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_image", "image_url": "data:image/png;base64,dGVzdA=="}}}}
			payload["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "parameters": schema}}
			raw := excelJSON(t, payload)
			c, w := excelTestContext(string(raw))
			_, err := excelPublicForward(excelPublicTestService(t, transport), c, excelTestAccount(), raw, "responses")
			require.Error(t, err)
			require.Equal(t, http.StatusBadRequest, w.Code)
			require.Equal(t, 0, transport.calls)
			require.NotContains(t, w.Body.String(), "private.invalid")
			require.NotContains(t, w.Body.String(), "not-a-type")
		})
	}
}

func TestExcelPreparedToolsReusedAfterRequestRewrite(t *testing.T) {
	raw := map[string]any{"model": "gpt-5.6-sol", "input": "hello", "tools": []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}}
	prepared, err := prepareExcelTools(raw)
	require.NoError(t, err)
	first, err := normalizeExcelResponsesBodyPrepared(context.Background(), excelTestAccount(), excelJSON(t, raw), raw["input"], true, prepared)
	require.NoError(t, err)
	rewritten := cloneExcelObject(raw)
	rewritten["input"] = "[image rewritten]"
	rewritten["tools"] = []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"$ref": "https://private.invalid/never-compile"}}}
	second, err := normalizeExcelResponsesBodyPrepared(context.Background(), excelTestAccount(), excelJSON(t, rewritten), raw["input"], true, prepared)
	require.NoError(t, err)
	require.Equal(t, excelObject(t, first)["metadata"], excelObject(t, second)["metadata"])
	require.NotContains(t, string(second), "private.invalid")
}

type excelTestRepo struct {
	AccountRepository
	parent      *Account
	route       *Account
	rateLimited []int64
}

func (r *excelTestRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if r.parent != nil && r.parent.ID == id {
		return r.parent, nil
	}
	if r.route != nil && r.route.ID == id {
		return r.route, nil
	}
	return nil, ErrAccountNotFound
}

func (r *excelTestRepo) SetRateLimited(_ context.Context, id int64, until time.Time) error {
	r.rateLimited = append(r.rateLimited, id)
	for _, account := range []*Account{r.parent, r.route} {
		if account != nil && account.ID == id {
			now := time.Now()
			account.RateLimitedAt, account.RateLimitResetAt = &now, &until
		}
	}
	return nil
}
func TestExcelRequestUsesParentHeadersWithoutCodex(t *testing.T) {
	account := excelTestAccount()
	parent := &Account{ID: 41, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "test-token", "chatgpt_account_id": "parent-id"}}
	s := &OpenAIGatewayService{accountRepo: &excelTestRepo{parent: parent}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader("{}"))
	c.Request.Header.Set("X-Codex-Turn-State", "forbidden")
	c.Request.Header.Set("Originator", "codex_cli_rs")
	req, err := s.buildUpstreamRequest(context.Background(), c, account, []byte(`{"model":"gpt-5.6-sol"}`), "test-token", true, "secret-session", true)
	require.NoError(t, err)
	require.Equal(t, basispointsExcelResponsesURL, req.URL.String())
	require.Equal(t, "Bearer test-token", req.Header.Get("Authorization"))
	require.Equal(t, "parent-id", req.Header.Get("ChatGPT-Account-ID"))
	require.Equal(t, "parent-id", req.Header.Get("X-OpenAI-Account-ID"))
	require.Equal(t, "chatgpt", req.Header.Get("X-Basispoints-Auth-Mode"))
	require.Equal(t, "identity", req.Header.Get("Accept-Encoding"))
	require.NotEqual(t, "chatgpt.com", req.Host)
	for _, header := range []string{"X-Codex-Turn-State", "Originator", "OpenAI-Beta", "session_id", "conversation_id"} {
		require.Empty(t, req.Header.Get(header), header)
	}
}
