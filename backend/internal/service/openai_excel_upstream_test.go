package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
				require.NoError(t, err)
				if toolCase == "tool_choice_none" {
					catalog += " This request sets tool_choice:none. Do not invoke any tools, including native web search."
				}
				wantPrefix := []string{catalog}
				if toolCase == "tools" {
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
			for _, value := range sent["input"].([]any) {
				item := value.(map[string]any)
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
	}

	ctx, degradations := withExcelDegradations(context.Background())
	b, err := normalizeExcelResponsesBody(ctx, account, excelJSON(t, map[string]any{"model": "gpt-5.6-sol", "input": "hello", "tool_choice": "auto"}), nil, true)
	require.NoError(t, err)
	require.NotContains(t, excelObject(t, b), "tool_choice")
	require.Empty(t, degradations.list())

	// none is enforced locally and does not advertise executable tools upstream.
	for _, choice := range []any{"none", map[string]any{"type": "none"}} {
		ctx, degradations := withExcelDegradations(context.Background())
		raw := map[string]any{"model": "gpt-5.6-sol", "input": "hello", "tool_choice": choice, "tools": []any{map[string]any{"type": "function", "name": "secret_lookup", "parameters": map[string]any{"type": "object"}}}}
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
			require.NotContains(t, string(b), "For Bash")
		} else {
		}
	}
	for _, value := range []any{"true", float64(1), nil, []any{}, map[string]any{}} {
		b, err := normalizeExcelResponsesBody(ctx, excelTestAccount(), excelJSON(t, map[string]any{"model": "gpt-5.6-sol", "input": "hello", "parallel_tool_calls": value, "tools": []any{map[string]any{"type": "function", "name": "lookup"}}}), nil, true)
		require.NoError(t, err)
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
