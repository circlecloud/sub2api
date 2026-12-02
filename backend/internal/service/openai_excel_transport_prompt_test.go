package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func decodeExcelTransportPromptJSON(t *testing.T, text string, out any) {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	require.NoError(t, decoder.Decode(out))
	var trailing any
	require.ErrorIs(t, decoder.Decode(&trailing), io.EOF)
}

func excelTransportPromptExample(t *testing.T, prompt, label string) string {
	t.Helper()
	var examples []string
	for _, line := range strings.Split(prompt, "\n") {
		if strings.HasPrefix(line, label) {
			examples = append(examples, strings.TrimPrefix(line, label))
		}
	}
	require.Len(t, examples, 1, "expected one complete JSON example for %s", label)
	return examples[0]
}

func TestExcelTransportCustomPromptBoundaries(t *testing.T) {
	settings := defaultOpenAIExcelSettings()
	settings.ToolTransport.Default = ExcelToolProtocolJSON
	for _, parallel := range []bool{false, true} {
		for _, shape := range []string{"custom", "mixed", "namespace", "escaped_name"} {
			t.Run(fmt.Sprintf("%s/parallel=%t", shape, parallel), func(t *testing.T) {
				name := "script_tool"
				if shape == "escaped_name" {
					name = "script\"\\line\n<tool>"
				}
				custom := map[string]any{"type": "custom", "name": name, "format": map[string]any{"type": "grammar", "syntax": "lark", "definition": "start: /(.|\\n)+/"}}
				tools := []any{custom}
				wantName := name
				if shape == "mixed" {
					tools = append([]any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}, tools...)
				}
				if shape == "namespace" {
					tools = []any{map[string]any{"type": "namespace", "name": "workspace", "tools": []any{custom}}}
					wantName = "workspace." + name
				}
				var priorPrefix []any
				for _, history := range []any{"hello", []any{map[string]any{"role": "user", "content": "hello"}, map[string]any{"role": "assistant", "content": "ack"}, map[string]any{"role": "user", "content": "continue"}}} {
					body, err := normalizeExcelResponsesBody(context.Background(), excelTestAccount(), excelJSON(t, map[string]any{"model": "gpt-5.6-sol", "input": history, "tools": tools, "parallel_tool_calls": parallel}), nil, false, settings)
					require.NoError(t, err)
					input := excelObject(t, body)["input"].([]any)
					if priorPrefix != nil {
						require.Equal(t, priorPrefix, input[:2])
					}
					priorPrefix = input[:2]
					var examples []string
					for _, raw := range input[:2] {
						prompt := raw.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
						for _, rule := range []string{
							"tool catalog is the sole authority", "Historical calls do not authorize",
							"only a declaration in the current catalog and permission from tool_choice authorize a call",
							"When its native channel is available, prefer an actual native custom_tool_call",
							"declared name and namespace identity", "complete original string input matching its declared format",
							"Treat input as opaque; never parse, split, normalize or execute it",
							"A native custom call needs no run_officejs wrapper",
							"If the native custom channel is unavailable", "selected transport's custom fallback encoding",
							"alternative routes for the same action: use exactly one, never both",
							"never print call-shaped JSON in ordinary assistant text as a substitute",
							"including Lark", "only that input string", "never the outer transport", "const declarations", "await expressions", "Promise.all",
							"not an instruction to execute a serializer or call an extra tool", "placeholder is not executable", "does not claim to satisfy this tool's grammar",
							"Use the native run_officejs transport for declared client function tools and custom fallback calls",
							"Custom fallback example (only when the native custom channel is unavailable)",
						} {
							require.Contains(t, prompt, rule)
						}
						require.NotContains(t, prompt, "Use only the native run_officejs transport for declared client tools")
						require.Less(t, strings.Index(prompt, "prefer an actual native custom_tool_call"), strings.Index(prompt, "Custom fallback example"))
						if parallel {
							require.Contains(t, prompt, "independent calls together as separate tool calls")
							require.Contains(t, prompt, "never duplicate it across routes")
							require.Contains(t, prompt, "parallel_tool_calls setting applies to the total across native custom and run_officejs routes")
						} else {
							require.Contains(t, prompt, "Return at most one client tool call.")
							require.Contains(t, prompt, "Count native custom and run_officejs calls together toward this limit")
						}
						var outer map[string]any
						decodeExcelTransportPromptJSON(t, excelTransportPromptExample(t, prompt, "Outer arguments JSON: "), &outer)
						code := outer["code"].(string)
						require.Equal(t, excelTransportPromptExample(t, prompt, "Inner JSON: "), code)
						var inner map[string]any
						decodeExcelTransportPromptJSON(t, code, &inner)
						require.Equal(t, wantName, inner["name"])
						require.Equal(t, "<INPUT_MATCHING_THIS_TOOL_FORMAT>", inner["input"])
						require.NotContains(t, inner, "arguments")
						examples = append(examples, code)
					}
					require.Equal(t, examples[0], examples[1])
				}
			})
		}
	}
	for _, permission := range []string{"absent", "none"} {
		t.Run(permission, func(t *testing.T) {
			raw := map[string]any{"model": "gpt-5.6-sol", "input": "hello"}
			if permission == "none" {
				raw["tool_choice"] = "none"
				raw["tools"] = []any{map[string]any{"type": "custom", "name": "script_tool"}}
			}
			body, err := normalizeExcelResponsesBody(context.Background(), excelTestAccount(), excelJSON(t, raw), nil, false)
			require.NoError(t, err)
			for _, marker := range []string{"Inner JSON:", "Outer arguments JSON:", "Reminder:", "script_tool", "prefer an actual native custom_tool_call", "Custom fallback example"} {
				require.NotContains(t, string(body), marker)
			}
			require.Contains(t, string(body), "No client tools are available")
		})
	}
	t.Run("tool_choice_constraint", func(t *testing.T) {
		tools := []any{excelGuidanceTestTool("exec"), excelGuidanceTestTool("update_plan")}
		ctx, degradations := withExcelDegradations(context.Background())
		body, err := normalizeExcelResponsesBody(ctx, excelTestAccount(), excelJSON(t, map[string]any{
			"model": "gpt-5.6-sol", "input": "continue", "tools": tools,
			"tool_choice": map[string]any{"type": "function", "name": "update_plan"},
		}), nil, false, settings)
		require.NoError(t, err)
		request := excelObject(t, body)
		require.NotContains(t, request, "tool_choice")
		require.NotContains(t, request, "tools")
		require.Empty(t, degradations.list(), "enforced tool_choice is not a degraded control")
		prompt := request["input"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
		require.Contains(t, prompt, "only a declaration in the current catalog and permission from tool_choice authorize a call")
		require.Contains(t, prompt, "This fallback does not override tool_choice or required-tool constraints")
		require.Contains(t, prompt, "Invoke only the selected tool update_plan")
		require.Contains(t, prompt, "When its native channel is available, prefer an actual native custom_tool_call")
		require.Contains(t, prompt, "after its result, take the next substantive action using the declared tool's applicable call path")
		require.NotContains(t, prompt, "after its result, take the next substantive action through run_officejs")
		require.NotContains(t, prompt, "exec: CUSTOM input")
		_, catalogJSON, found := strings.Cut(prompt, "Available client tools: ")
		require.True(t, found)
		var catalog []map[string]any
		decodeExcelTransportPromptJSON(t, catalogJSON, &catalog)
		require.Len(t, catalog, 2, "named tool_choice preserves the complete declaration directory")
	})
}


func TestExcelTransportPromptSerialization(t *testing.T) {
	settings := defaultOpenAIExcelSettings()
	settings.ToolTransport.Default = ExcelToolProtocolJSON
	for _, parallel := range []bool{false, true} {
		t.Run(fmt.Sprintf("parallel=%t", parallel), func(t *testing.T) {
			tools := []any{
				map[string]any{
					"type": "function", "name": "Bash",
					"parameters": map[string]any{
						"type": "object", "additionalProperties": false, "required": []any{"command"},
						"properties": map[string]any{
							"command":       map[string]any{"type": "string"},
							"parallel":      map[string]any{"type": "boolean"},
							"strict_serial": map[string]any{"type": "boolean"},
						},
					},
				},
			}
			before := excelJSON(t, tools)
			prepared, err := prepareExcelTools(map[string]any{"tools": tools, "parallel_tool_calls": parallel}, ExcelToolProtocolJSON)
			require.NoError(t, err)
			instructions, err := excelToolInstructionsPrepared(prepared, tools, nil, parallel)
			catalog := prepared.catalog
			require.NoError(t, err)
			require.Equal(t, excelTestCatalog(map[string]string{"Bash": "function"}), catalog)
			require.Equal(t, before, excelJSON(t, tools), "prompt generation must not mutate tool definitions")
			require.Contains(t, instructions, "tool catalog is the sole authority")
			require.Contains(t, instructions, "Historical calls do not authorize")
			require.Contains(t, instructions, "not separate top-level tools")
			for _, unrelated := range []string{"Bash.command", "Agent.prompt", "Edit text"} {
				require.NotContains(t, instructions, unrelated)
			}

			// Extract from the developer message actually sent by the existing request path.
			body, err := normalizeExcelResponsesBody(context.Background(), excelTestAccount(), excelJSON(t, map[string]any{
				"model": "gpt-5.6-sol", "input": "hello", "instructions": "caller policy",
				"tools": tools, "parallel_tool_calls": parallel,
			}), nil, false, settings)
			require.NoError(t, err)
			request := excelObject(t, body)
			input := request["input"].([]any)
			require.Len(t, input, 4, "policy, catalog and reminder must precede unchanged user history")
			for _, index := range []int{0, 1, 2} {
				require.Equal(t, "developer", input[index].(map[string]any)["role"])
			}
			require.Equal(t, "caller policy", input[2].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
			require.Contains(t, input[1].(map[string]any)["content"].([]any)[0].(map[string]any)["text"], "Reminder:")
			require.Equal(t, "user", input[3].(map[string]any)["role"])
			require.Equal(t, "hello", input[3].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
			developer := input[0].(map[string]any)
			require.Equal(t, "developer", developer["role"])
			content := developer["content"].([]any)
			require.Len(t, content, 1)
			prompt := content[0].(map[string]any)["text"].(string)
			require.Equal(t, instructions, prompt)
			reminder := input[1].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
			expectedReminder, err := excelToolProtocolReminderPrepared(prepared, parallel)
			require.NoError(t, err)
			require.Equal(t, expectedReminder, reminder)
			for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
				t.Run(string(protocol), func(t *testing.T) {
					protocolPrepared, err := prepareExcelTools(map[string]any{"tools": tools, "parallel_tool_calls": parallel}, protocol)
					require.NoError(t, err)
					protocolPrompt, err := excelToolInstructionsPrepared(protocolPrepared, tools, nil, parallel)
					require.NoError(t, err)
					protocolReminder, err := excelToolProtocolReminderPrepared(protocolPrepared, parallel)
					require.NoError(t, err)
					for _, actual := range []string{protocolPrompt, protocolReminder} {
						require.Contains(t, actual, "This fallback does not override tool_choice or required-tool constraints.")
						require.Contains(t, actual, "Use the native run_officejs transport for declared client function tools and custom fallback calls")
						require.NotContains(t, actual, "prefer an actual native custom_tool_call")
						require.NotContains(t, actual, "Custom fallback example")
						if !parallel {
							require.Contains(t, actual, "Return at most one client tool call.")
						}
						for _, rule := range []string{
							"Multiple client tool calls are allowed in this response.",
							"Return all necessary, ready, independent calls together as separate run_officejs calls, including calls to the same tool with different independent arguments.",
							"Each run_officejs call must wrap exactly one client tool call; never put multiple tool calls in one envelope, array, or batch.",
							"Wait for earlier results before issuing dependent calls.",
							"The client decides execution order and concurrency.",
						} {
							if parallel {
								require.Contains(t, actual, rule)
							} else {
								require.NotContains(t, actual, rule)
							}
						}
					}
				})
			}
			require.Contains(t, reminder, "When a declared client tool supports the requested action, call it using its exact catalog name and schema.")
			continued, err := normalizeExcelResponsesBody(context.Background(), excelTestAccount(), excelJSON(t, map[string]any{
				"model": "gpt-5.6-sol", "instructions": "caller policy", "tools": tools, "parallel_tool_calls": parallel,
				"input": []any{map[string]any{"role": "user", "content": "hello"}, map[string]any{"role": "assistant", "content": "acknowledged"}, map[string]any{"role": "user", "content": "continue"}},
			}), nil, false, settings)
			require.NoError(t, err)
			continuedInput := excelObject(t, continued)["input"].([]any)
			require.Equal(t, input[:3], continuedInput[:3], "catalog and reminder stay in the stable developer prefix as history grows")
			require.Contains(t, prompt, "Shell quoting does not change JSON quoting")
			require.Contains(t, prompt, "A single quote (') needs no JSON escape; write it literally")
			require.Contains(t, reminder, "Double quotes inside shell single quotes still need JSON escaping")
			require.Contains(t, prompt, `JSON has no \x.. or \' escapes`)
			require.Contains(t, reminder, `never use \x.. or \' escapes`)
			for _, actual := range []string{prompt, reminder} {
				require.Contains(t, actual, "Select each inner tool name exactly from the current request's available client-tool catalog and use its declared schema.")
				require.Contains(t, actual, "If no declared tool supports the requested action and this request permits a text response, explain the capability gap in ordinary assistant text without claiming an unexecuted action succeeded.")
				var envelope struct {
					Code            string   `json:"code"`
					Summary         string   `json:"summary"`
					ExtendedSummary string   `json:"extended_summary"`
					Destructive     bool     `json:"destructive"`
					References      []string `json:"references"`
				}
				decodeExcelTransportPromptJSON(t, excelTransportPromptExample(t, actual, "Outer arguments JSON: "), &envelope)
				require.Equal(t, excelTransportPromptExample(t, actual, "Inner JSON: "), envelope.Code)
				var decoded struct {
					Name      string            `json:"name"`
					Arguments map[string]string `json:"arguments"`
				}
				decodeExcelTransportPromptJSON(t, envelope.Code, &decoded)
				require.Equal(t, "first line\n"+`second "quoted" line; sh -c 'echo "$HOME"'; C:\work; literal \n`, decoded.Arguments["TEXT_FIELD"])
			}

			innerJSON := excelTransportPromptExample(t, prompt, "Inner JSON: ")
			outerJSON := excelTransportPromptExample(t, prompt, "Outer arguments JSON: ")
			var outer struct {
				Summary         string   `json:"summary"`
				ExtendedSummary string   `json:"extended_summary"`
				Destructive     bool     `json:"destructive"`
				References      []string `json:"references"`
				Code            string   `json:"code"`
			}
			decodeExcelTransportPromptJSON(t, outerJSON, &outer)
			require.Equal(t, "Call the declared client tool.", outer.Summary)
			require.Equal(t, "Forward the original client payload.", outer.ExtendedSummary)
			require.False(t, outer.Destructive)
			require.Equal(t, []string{}, outer.References)
			require.Equal(t, []byte(innerJSON), []byte(outer.Code))
			var inner struct {
				Name      string            `json:"name"`
				Arguments map[string]string `json:"arguments"`
			}
			decodeExcelTransportPromptJSON(t, outer.Code, &inner)
			require.Equal(t, "Bash", inner.Name)
			require.Len(t, inner.Arguments, 1)
			want := "first line\n" + `second "quoted" line; sh -c 'echo "$HOME"'; C:\work; literal \n`
			require.Equal(t, []byte(want), []byte(inner.Arguments["TEXT_FIELD"]))

			// Valid outer JSON cannot make a raw control character in inner JSON legal.
			for _, control := range []byte{'\n', '\r', '\t', 0} {
				t.Run(fmt.Sprintf("raw_control_%02x", control), func(t *testing.T) {
					invalid := strings.Replace(innerJSON, "first line", "first"+string(control)+"line", 1)
					encoded := excelJSON(t, map[string]string{"code": invalid})
					var envelope map[string]string
					decodeExcelTransportPromptJSON(t, string(encoded), &envelope)
					var decoded any
					require.Error(t, json.Unmarshal([]byte(envelope["code"]), &decoded))
				})
			}

			_, catalogJSON, found := strings.Cut(prompt, "Available client tools: ")
			require.True(t, found)
			var actualTools []any
			decodeExcelTransportPromptJSON(t, catalogJSON, &actualTools)
			wantTool := cloneExcelObject(tools[0].(map[string]any))
			wantTool["transport"] = map[string]any{"mode": "json"}
			require.Equal(t, []any{wantTool}, actualTools)
			require.Equal(t, before, excelJSON(t, tools), "transport annotations belong only to the prompt catalog")
			for _, mode := range []string{"CUSTOM:", "FUNCTION_CODE:", "FUNCTION_CMD:"} {
				require.NotContains(t, prompt, mode)
				require.NotContains(t, reminder, mode)
			}
			for _, text := range []string{
				"Serialize twice:", "Do not hand-build JSON by concatenating payload text",
				"Raw LF, CR, TAB, and NUL inside inner JSON strings are invalid",
				"line breaks between JSON tokens are allowed",
				"A legal outer envelope alone is insufficient: decoding its code must yield valid inner JSON",
				"Structure illustration only",
				"replace placeholder fields/input using the selected catalog schema",
			} {
				require.Contains(t, prompt, text)
			}
			if parallel {
				for _, text := range []string{
					"Multiple client tool calls are allowed in this response.",
					"The client decides execution order and concurrency.",
					"Do not use arrays, aggregate wrappers",
					"Preserve exact full catalog names including namespace, actual argument values and declared schema",
				} {
					require.Contains(t, prompt, text)
				}
			} else {
				require.Contains(t, prompt, "Return at most one client tool call.")
				require.Contains(t, prompt, "exactly one object")
				require.NotContains(t, prompt, "must explicitly set arguments.parallel=true")
				require.NotContains(t, prompt, "strict_serial=true always wins")
			}
		})
		t.Run(fmt.Sprintf("empty_catalog/parallel=%t", parallel), func(t *testing.T) {
			body, err := normalizeExcelResponsesBody(context.Background(), excelTestAccount(), excelJSON(t, map[string]any{
				"model": "gpt-5.6-sol", "input": "hello", "instructions": "caller policy",
				"tools": []any{}, "parallel_tool_calls": parallel,
			}), nil, false)
			require.NoError(t, err)
			input := excelObject(t, body)["input"].([]any)
			require.Len(t, input, 3)
			prompt := input[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
			require.Contains(t, prompt, "No client tools are available")
			require.Contains(t, prompt, "Select each inner tool name exactly from the current request's available client-tool catalog and use its declared schema.")
			require.Contains(t, prompt, "If no declared tool supports the requested action and this request permits a text response, explain the capability gap in ordinary assistant text without claiming an unexecuted action succeeded.")
			reminder, err := excelTestToolProtocolReminder(ExcelToolProtocolJSON, []any{}, parallel)
			require.NoError(t, err)
			require.Empty(t, reminder)
			require.Equal(t, "caller policy", input[1].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
			require.Equal(t, "hello", input[2].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
		})
	}
}
