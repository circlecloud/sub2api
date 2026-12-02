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

func TestExcelTransportJSONRawFunctionSummaries(t *testing.T) {
	raw := []byte(`{
		"model":"gpt-5.6-sol", "input":"hello",
		"tools":[
			{"type":"function", "name":"count", "parameters":{
				"type":"object", "properties":{"amount":{"type":"integer"}}
			}},
			{"type":"custom", "name":"script"},
			{"type":"namespace", "name":"mcp__cua_repl", "tools":[
				{"type":"function", "name":"js", "parameters":{
					"type":"object", "additionalProperties":false,
					"properties":{"code":{"type":"string"}, "title":{"type":"string"},
						"timeout_ms":{"type":"integer"}, "completion_summary":{"type":"string"}},
					"oneOf":[
						{"type":"object", "additionalProperties":false, "required":["code"],
							"properties":{"code":{"type":"string"}, "title":{"type":"string"}, "timeout_ms":{"type":"integer"}}},
						{"type":"object", "additionalProperties":false, "required":["completion_summary"],
							"properties":{"completion_summary":{"type":"string"}}}
					]
				}}
			]},
			{"type":"function", "name":"attach", "parameters":{
				"type":"object", "required":["", "file\"name"],
				"properties":{"":{"type":"string"}, "雪":{"type":"string"}, "file\"name":{"type":"string"}}
			}}
		]
	}`)
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSONRaw, ExcelToolProtocolJSON, ExcelToolProtocolRAW} {
		t.Run(string(protocol), func(t *testing.T) {
			settings := defaultOpenAIExcelSettings()
			settings.ToolTransport.Default = protocol
			settings.JSONRawFields.References = []string{"雪", `file"name`}
			body, err := normalizeExcelResponsesBody(context.Background(), excelTestAccount(), raw, nil, false, settings)
			require.NoError(t, err)
			input := excelObject(t, body)["input"].([]any)
			require.GreaterOrEqual(t, len(input), 3)
			for _, item := range input[:2] {
				message := item.(map[string]any)
				require.Equal(t, "developer", message["role"])
				prompt := message["content"].([]any)[0].(map[string]any)["text"].(string)
				if protocol != ExcelToolProtocolJSONRaw {
					require.NotContains(t, prompt, "excel2api.probe.json/function/")
					continue
				}

				var example excelJSONRawToolOuter
				decodeExcelTransportPromptJSON(t, excelTransportPromptExample(t, prompt, "Outer arguments JSON: "), &example)
				require.Equal(t, "excel2api.probe.json/custom/script", example.Summary)
				require.Contains(t, prompt, `When client argument "code" is present (including an empty string), outer run_officejs.summary must be exactly "excel2api.probe.json/function/mcp__cua_repl.js/code".`)
				require.Contains(t, prompt, `Only if the complete original schema permits valid client arguments without "code" and that argument is omitted, use the all-metadata layout with outer run_officejs.summary exactly "excel2api.probe.json/function/mcp__cua_repl.js", outer run_officejs.code="", and outer run_officejs.references=[].`)
				for _, field := range []string{"completion_summary", "title", "timeout_ms"} {
					require.Contains(t, prompt, fmt.Sprintf(`Client argument %q -> the %q key of the JSON object encoded in outer run_officejs.extended_summary.`, field, field))
				}
				require.Contains(t, prompt, `Use the all-metadata layout with outer run_officejs.summary exactly "excel2api.probe.json/function/count", outer run_officejs.code="", and outer run_officejs.references=[].`)
				require.Contains(t, prompt, `When client argument "" is present (including an empty string), start outer run_officejs.summary with exactly "excel2api.probe.json/function/attach/".`)
				require.Contains(t, prompt, `Append '/' and the exact field name for each supplied bound reference string (including empty strings), in this order ["雪","file\"name"]. Match outer run_officejs.references to those suffixes, with no placeholders.`)
				require.Contains(t, prompt, `If the bound code and all listed references are supplied in schema-valid client arguments, outer run_officejs.summary must be exactly "excel2api.probe.json/function/attach//雪/file\"name".`)
				require.NotContains(t, prompt, `outer run_officejs.summary exactly "excel2api.probe.json/function/attach",`)
			}
		})
	}
}

func TestExcelTransportReferenceAndFieldConstraints(t *testing.T) {
	var raw map[string]any
	require.NoError(t, decodeExcelToolJSON([]byte(`{"tools":[{"type":"function","name":"edit","parameters":{"type":"object","properties":{"code":{"type":"string","enum":["inline","file\\path\"雪"]},"path":{"type":"string","enum":["Sheet1!A1","Sheet2!B2"]},"extra":{"enum":[{"items":["雪",null]},[1,true],false]},"mode":{"type":"string","enum":["inline","file"]}},"required":["code","path","mode","extra"]}}]}`), &raw))
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolJSON, ExcelToolProtocolRAW, ExcelToolProtocolJSONRaw} {
		prepared, err := prepareExcelTools(raw)
		require.NoError(t, err)
		fields := OpenAIExcelJSONRawFieldsConfig{Code: []string{"code"}, References: []string{"path"}, ExtendedSummary: []string{"mode"}, Methods: map[string]OpenAIExcelJSONRawFieldGroups{}}
		require.NoError(t, prepared.selectProtocol(OpenAIExcelToolTransportConfig{Default: protocol, Models: map[string]ExcelToolProtocol{}}, "model", fields))
		prompt := excelSelectedProtocolInstructions(prepared, true)
		if protocol != ExcelToolProtocolJSONRaw {
			require.Contains(t, prompt, "outer run_officejs.references=[]")
			require.Contains(t, prompt, "do not put workbook annotations")
			continue
		}
		require.Contains(t, prompt, `Client argument "code" -> outer run_officejs.code. Copy the complete original string unchanged. Required. Allowed values: ["inline","file\\path\"雪"].`)
		require.Contains(t, prompt, `Client argument "path" -> outer run_officejs.references[0]. Copy the complete original string unchanged. Required. Allowed values: ["Sheet1!A1","Sheet2!B2"].`)
		require.Contains(t, prompt, `Client argument "mode" -> the "mode" key of the JSON object encoded in outer run_officejs.extended_summary. Preserve its original JSON type and value. Required. Allowed values: ["inline","file"].`)
		require.Contains(t, prompt, `Allowed values: [{"items":["雪",null]},[1,true],false].`)
		require.Contains(t, prompt, "There is no three-reference limit")
	}
}

func TestExcelCustomScriptHistoryStaysInsideInput(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"exec", "// @exec: {\"yield_time_ms\": 1000, \"label\": \"合成\"}\nconst tasks = [\"C:\\\\work\", \"literal \\\\n\"];\r\n\tawait Promise.all(tasks.map(async value => tools.exec_command({cmd: value})));\ntext(\"quoted \\\"value\\\"\");\n"},
		{"apply_patch", "*** Begin Patch\n*** Add File: 合成.txt\n+first \"quoted\" line\n+second C:\\work; literal \\n\n*** End Patch\n"},
	} {
		for _, flattened := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/flattened=%t", tc.name, flattened), func(t *testing.T) {
				tools := []any{map[string]any{"type": "namespace", "name": "functions", "tools": []any{excelGuidanceTestTool(tc.name)}}}
				_, catalog, err := excelCanonicalTools(tools)
				require.NoError(t, err)
				history := map[string]any{"type": "custom_tool_call", "name": tc.name, "namespace": "functions", "call_id": t.Name(), "input": tc.input, "status": "completed"}
				if flattened {
					history["name"] = "functions." + tc.name
					delete(history, "namespace")
				}
				prepared, err := prepareExcelTools(map[string]any{"tools": tools})
				require.NoError(t, err)
				native, client, _, err := excelRebuildHistoryCallPrepared(history, t.Name(), prepared, catalog)
				require.NoError(t, err)
				require.Equal(t, []byte(tc.input), []byte(client["input"].(string)))
				assertEnvelope := func(native map[string]any) {
					t.Helper()
					require.Equal(t, "run_officejs", native["name"])
					require.Equal(t, t.Name(), native["call_id"])
					var outer map[string]any
					decodeExcelTransportPromptJSON(t, native["arguments"].(string), &outer)
					require.Equal(t, excelRAWMarkerPrefix+"custom/"+excelHistoryNonce(t.Name())+"/functions."+tc.name, outer["summary"])
					require.Equal(t, []byte(tc.input), []byte(outer["code"].(string)))
					calls, _, err := decodeExcelToolBatch(native, catalog, excelToolOptions{Protocol: ExcelToolProtocolRAW, RequestNonce: excelHistoryNonce(t.Name())})
					require.NoError(t, err)
					require.Len(t, calls, 1)
					require.Equal(t, tc.name, calls[0]["name"])
					require.Equal(t, "functions", calls[0]["namespace"])
					require.Equal(t, t.Name(), calls[0]["call_id"])
					require.Equal(t, tc.input, calls[0]["input"])
				}
				assertEnvelope(native)
				body, err := normalizeExcelResponsesBody(context.Background(), excelTestAccount(), excelJSON(t, map[string]any{
					"model": "gpt-5.6-sol", "tools": tools, "prompt_cache_key": t.Name(),
					"input": []any{history, map[string]any{"type": "custom_tool_call_output", "call_id": t.Name(), "output": "finished\n\"合成\""}},
				}), nil, false)
				require.NoError(t, err)
				input := excelObject(t, body)["input"].([]any)
				require.Len(t, input, 4)
				require.NotContains(t, string(body), excelRAWRuntimePrefix)
				assertEnvelope(input[2].(map[string]any))
				require.Equal(t, "function_call_output", input[3].(map[string]any)["type"])
				require.Equal(t, t.Name(), input[3].(map[string]any)["call_id"])
				require.Equal(t, "finished\n\"合成\"", input[3].(map[string]any)["output"])
				bad := cloneExcelObject(native)
				bad["arguments"] = string(excelJSON(t, map[string]any{"code": tc.input}))
				_, _, err = decodeExcelToolBatch(bad, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
				require.Error(t, err)
				_, _, _, err = excelRebuildHistoryCallPrepared(bad, t.Name(), &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
				require.Error(t, err)
			})
		}
	}
}

func TestExcelGuidanceStableProtocolPrefix(t *testing.T) {
	const caller = "  调用方要求：保留正文。\n"
	declarations := func(reverse bool) []any {
		leaves := []any{excelGuidanceTestTool("exec"), excelGuidanceTestTool("wait"), excelGuidanceTestTool("apply_patch")}
		if reverse {
			leaves[0], leaves[2] = leaves[2], leaves[0]
		}
		tools := []any{
			map[string]any{"type": "namespace", "name": "functions", "description": "Client workflow; functions.unlisted is only documentation.", "tools": leaves},
			map[string]any{"type": "namespace", "name": "workspace", "description": "Workspace ancestor", "tools": []any{
				map[string]any{"type": "namespace", "name": "files", "description": "File descendants", "tools": []any{map[string]any{"type": "function", "name": "lookup", "parameters": map[string]any{"type": "object"}}}},
			}},
			map[string]any{"type": "namespace", "name": "empty", "description": "Empty context must not appear", "tools": []any{}},
			excelGuidanceTestTool("update_plan"),
		}
		if reverse {
			tools[0], tools[2] = tools[2], tools[0]
		}
		return tools
	}
	for _, parallel := range []bool{false, true} {
		t.Run(fmt.Sprintf("parallel=%t", parallel), func(t *testing.T) {
			var prefix []any
			for turn := 0; turn < 2; turn++ {
				tools := declarations(turn == 1)
				before := excelJSON(t, tools)
				history := []any{map[string]any{"role": "user", "content": "first\n\"原文\""}}
				if turn == 1 {
					history = append(history, map[string]any{"role": "assistant", "content": "ack"}, map[string]any{"role": "user", "content": "continue"})
				}
				body, err := normalizeExcelResponsesBody(context.Background(), excelTestAccount(), excelJSON(t, map[string]any{
					"model": "gpt-5.6-sol", "tools": tools, "instructions": caller, "input": history, "parallel_tool_calls": parallel,
				}), nil, false)
				require.NoError(t, err)
				require.Equal(t, before, excelJSON(t, tools))
				input := excelObject(t, body)["input"].([]any)
				text := func(index int) string {
					message := input[index].(map[string]any)
					require.Equal(t, "developer", message["role"])
					return message["content"].([]any)[0].(map[string]any)["text"].(string)
				}
				protocol := text(0)
				guidanceAt := strings.Index(protocol, "Declared tool contract guidance:")
				namespaceAt := strings.Index(protocol, "Namespace context (not callable tools):")
				catalogAt := strings.Index(protocol, "Available client tools: ")
				require.GreaterOrEqual(t, guidanceAt, 0)
				require.Greater(t, namespaceAt, guidanceAt)
				require.Greater(t, catalogAt, namespaceAt)
				for _, marker := range []string{
					"functions.exec: CUSTOM input", "functions.wait: cell_id is a string", "functions.apply_patch: preserve the complete original patch",
					"Prefer native custom_tool_call when its native channel is available",
					"Only when the native custom channel is unavailable, use the selected run_officejs custom fallback",
					"after its result, take the next substantive action using the declared tool's applicable call path",
					"Workspace ancestor", "File descendants",
				} {
					require.Contains(t, protocol[:catalogAt], marker)
				}
				require.NotContains(t, protocol, "In JSON_ENVELOPE mode, place")
				require.NotContains(t, protocol, "Empty context must not appear")
				for _, prompt := range []string{protocol, text(1)} {
					require.Contains(t, prompt, "Polling still-running tasks")
					require.Contains(t, prompt, "after state changes or at the user's request")
					require.Contains(t, prompt, "only a display alias of the outer native transport")
					require.Contains(t, prompt, "including its functions. namespace prefix")
					require.Contains(t, prompt, "code is the complete opaque original input")
					var outer map[string]any
					decodeExcelTransportPromptJSON(t, excelTransportPromptExample(t, prompt, "Outer arguments JSON: "), &outer)
					inner, err := excelDecodeToolOuterValues(outer, excelToolOptions{Protocol: ExcelToolProtocolRAW, RequestNonce: strings.Repeat("0", 32)})
					require.NoError(t, err)
					require.Equal(t, "functions.apply_patch", inner.(*excelRawToolEnvelope).name)
				}
				require.Contains(t, text(1), "Reminder:")
				require.Equal(t, caller, text(2))
				require.Equal(t, "first\n\"原文\"", input[3].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
				if prefix != nil {
					require.Equal(t, prefix, input[:3], "declaration ordering and appended history must keep the complete fixed prefix stable")
				}
				prefix = input[:3]
				_, catalog, err := excelCanonicalTools(tools)
				require.NoError(t, err)
				require.Len(t, catalog, 5)
				_, _, err = decodeExcelToolBatch(excelNativeCall(t, map[string]any{"name": "functions.unlisted", "arguments": map[string]any{}}), catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON})
				require.Error(t, err, "namespace prose cannot authorize a callable")
			}
		})
	}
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

func TestExcelTransportPromptPreservesCallerInstructions(t *testing.T) {
	const caller = "  Emit meaningful incremental progress instead of repeated blank deltas.\n保留调用方原始 instructions。  "
	for _, tools := range [][]any{nil, {excelGuidanceTestTool("exec")}} {
		raw := map[string]any{"model": "gpt-5.6-sol", "instructions": caller, "input": "history"}
		if tools != nil {
			raw["tools"] = tools
		}
		body, err := normalizeExcelResponsesBody(context.Background(), excelTestAccount(), excelJSON(t, raw), nil, false)
		require.NoError(t, err)
		input := excelObject(t, body)["input"].([]any)
		callerAt := len(input) - 2
		require.NotContains(t, string(body), excelRAWRuntimePrefix)
		for _, message := range input[:callerAt] {
			text := message.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
			for _, injected := range []string{"Emit meaningful incremental progress", "repeated blank deltas", "End promptly after completing all tool JSON", "Preserve semantic whitespace in code and tool arguments"} {
				require.NotContains(t, text, injected)
			}
			require.Contains(t, text, "this request permits a text response")
			require.Contains(t, text, "This fallback does not override tool_choice or required-tool constraints")
		}
		require.Equal(t, caller, input[callerAt].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
		require.Equal(t, "history", input[callerAt+1].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
	}
}
