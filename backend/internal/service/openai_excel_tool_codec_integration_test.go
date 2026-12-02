//go:build unit

package service

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestExcelToolCodecHistoryCurrentProtocolAndStablePrefix(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		t.Run(string(protocol), func(t *testing.T) {
			raw := excelCodecRequest()
			history := raw["input"].([]any)
			history[1].(map[string]any)["id"] = "client-function-result"
			calls, results := map[string]map[string]any{}, map[string]map[string]any{}
			for _, index := range []int{0, 2} {
				call, result := history[index].(map[string]any), history[index+1].(map[string]any)
				callID := call["call_id"].(string)
				calls[callID], results[callID] = call, result
			}
			body := excelJSON(t, raw)
			settings := defaultOpenAIExcelSettings()
			settings.ToolTransport = OpenAIExcelToolTransportConfig{Default: protocol, Models: map[string]ExcelToolProtocol{}}
			var previous, previousNormalized []byte
			for attempt := 0; attempt < 2; attempt++ {
				prepared, err := prepareExcelTools(raw)
				require.NoError(t, err)
				normalized, err := normalizeExcelResponsesBodyPrepared(context.Background(), excelTestAccount(), body, nil, true, prepared, settings)
				require.NoError(t, err)
				if previousNormalized != nil {
					require.Equal(t, previousNormalized, normalized, "unchanged protocol settings changed request bytes")
				}
				previousNormalized = normalized
				var request map[string]any
				require.NoError(t, decodeExcelToolJSON(normalized, &request))
				input := request["input"].([]any)
				require.Empty(t, prepared.RequestNonce)
				require.NotContains(t, string(normalized), excelRAWRuntimePrefix)
				encoded := excelJSON(t, input)
				if previous != nil {
					require.Equal(t, previous, encoded, "stable prefix changed across requests")
				}
				previous = encoded
				callCount, resultCount := 0, 0
				for _, value := range input {
					item := value.(map[string]any)
					callID, _ := item["call_id"].(string)
					switch item["type"] {
					case "function_call":
						callCount++
						require.Equal(t, excelFunctionOutputItemID(callID), item["id"])
						assertExcelToolOuterOrder(t, item["arguments"].(string))
						envelope := excelFixtureDecodeHistory(t, item, protocol)
						call := calls[callID]
						require.NotNil(t, call)
						require.Equal(t, excelCallQualifiedName(call), envelope["name"])
						if call["type"] == "custom_tool_call" {
							require.Equal(t, call["input"], envelope["input"])
						} else {
							arguments := envelope["arguments"]
							if text, ok := arguments.(string); ok {
								require.NoError(t, decodeExcelToolJSON([]byte(text), &arguments))
							}
							var expected any
							require.NoError(t, decodeExcelToolJSON([]byte(call["arguments"].(string)), &expected))
							require.Equal(t, expected, arguments)
						}
					case "function_call_output":
						resultCount++
						result := results[callID]
						require.NotNil(t, result)
						expected := cloneExcelObject(result)
						expected["type"] = "function_call_output"
						require.Equal(t, expected, item)
					}
				}
				require.Equal(t, 2, callCount)
				require.Equal(t, 2, resultCount)
				repeated, err := normalizeExcelResponsesBodyPrepared(context.Background(), excelTestAccount(), normalized, nil, true, prepared, settings)
				require.NoError(t, err)
				require.Equal(t, normalized, repeated, "repeat normalize changed request")
				require.Equal(t, body, excelJSON(t, raw), "history input was modified")
			}
		})
	}
}

func TestExcelToolCodecHistoryCacheCurrentProtocol(t *testing.T) {
	for _, tc := range []struct {
		protocol ExcelToolProtocol
		index    int
		identity string
	}{
		{ExcelToolProtocolRAW, 0, "present"},
		{ExcelToolProtocolRAW, 2, "missing"},
		{ExcelToolProtocolJSON, 0, "null"},
		{ExcelToolProtocolJSON, 2, "present"},
		{ExcelToolProtocolJSONRaw, 0, "missing"},
		{ExcelToolProtocolJSONRaw, 2, "null"},
	} {
		raw := excelCodecRequest()
		call := raw["input"].([]any)[tc.index].(map[string]any)
		output := raw["input"].([]any)[tc.index+1].(map[string]any)
		t.Run(string(tc.protocol)+"/"+call["type"].(string)+"/"+tc.identity, func(t *testing.T) {
			if tc.identity == "present" {
				output["id"] = "cached-result-" + call["call_id"].(string)
			} else if tc.identity == "null" {
				output["id"] = nil
			}
			input := []any{call, output}
			before := excelJSON(t, input)
			prepared, err := prepareExcelTools(raw, tc.protocol)
			require.NoError(t, err)
			cold, err := replayExcelInputPrepared(input, t.Name(), prepared, prepared.catalog)
			require.NoError(t, err)
			native, client, _, err := excelRebuildHistoryCallPrepared(call, "", prepared, prepared.catalog)
			require.NoError(t, err)
			other := ExcelToolProtocolJSON
			if tc.protocol == ExcelToolProtocolJSON {
				other = ExcelToolProtocolRAW
			}
			kind, payload := "function", any(map[string]any{"a": "head"})
			if call["type"] == "custom_tool_call" {
				kind, payload = "custom", call["input"]
			}
			old, err := excelEncodeToolOuter(other, strings.Repeat("f", 32), excelCallQualifiedName(call), kind, payload)
			require.NoError(t, err)
			native["arguments"] = old
			excelToolReplay.put(t.Name(), call["call_id"].(string), map[string]any{"native": native, "client": client})
			hot, err := replayExcelInputPrepared(input, t.Name(), prepared, prepared.catalog)
			require.NoError(t, err)
			require.Equal(t, cold, hot, "cache wrapper changed visible history")
			cached, err := replayExcelInputPrepared([]any{output}, t.Name(), prepared, prepared.catalog)
			require.NoError(t, err)
			require.Equal(t, cold, cached, "cache-only history differs")
			require.Len(t, cached, 2)
			replayedCall, replayedResult := cached[0].(map[string]any), cached[1].(map[string]any)
			require.Equal(t, excelFunctionOutputItemID(call["call_id"].(string)), replayedCall["id"])
			require.Equal(t, call["call_id"], replayedCall["call_id"])
			expected := cloneExcelObject(output)
			expected["type"] = "function_call_output"
			require.Equal(t, expected, replayedResult)
			require.Equal(t, before, excelJSON(t, input), "cached replay modified input")
		})
	}
}

func TestExcelToolCodecCachedGroupCompleteness(t *testing.T) {
	raw := map[string]any{"tools": []any{map[string]any{"type": "function", "name": "tool", "parameters": map[string]any{"type": "object"}}}}
	prepared, err := prepareExcelTools(raw)
	if err != nil {
		t.Fatal(err)
	}
	native := excelNativeCall(t, map[string]any{"name": "tool", "arguments": map[string]any{"value": "first"}})
	native["call_id"] = "call_group"
	mapped := []any{excelTestDirectCall("tool", "call_group_first", `{"value":"first"}`), excelTestDirectCall("tool", "call_group_second", `{"value":"second"}`)}
	children := []any{"call_group_first", "call_group_second"}
	records := map[string]map[string]any{}
	for _, value := range mapped {
		client := value.(map[string]any)
		records[client["call_id"].(string)] = map[string]any{"native": native, "client": client, "batch": true, "children": children}
	}
	if err := excelToolReplay.putBatch(t.Name(), records); err != nil {
		t.Fatal(err)
	}
	first := map[string]any{"type": "function_call_output", "id": "group-first-result", "call_id": mapped[0].(map[string]any)["call_id"], "output": "first result"}
	second := map[string]any{"type": "function_call_output", "call_id": mapped[1].(map[string]any)["call_id"], "output": "second result"}
	if _, err := replayExcelInputPrepared([]any{first}, t.Name(), prepared, prepared.catalog); err == nil {
		t.Fatal("incomplete cached transaction accepted")
	}
	out, err := replayExcelInputPrepared([]any{first, second}, t.Name(), prepared, prepared.catalog)
	if err != nil {
		t.Fatal(err)
	}
	calls, outputs := 0, 0
	expectedResults := map[string]map[string]any{first["call_id"].(string): first, second["call_id"].(string): second}
	for _, value := range out {
		item := value.(map[string]any)
		if item["type"] == "function_call" {
			calls++
			_ = excelFixtureDecodeHistory(t, item, ExcelToolProtocolRAW)
		}
		if item["type"] == "function_call_output" {
			outputs++
			require.Equal(t, expectedResults[item["call_id"].(string)], item)
		}
	}
	if calls != 2 || outputs != 2 {
		t.Fatalf("group semantics were not independently encoded: calls=%d outputs=%d", calls, outputs)
	}
}

func TestExcelToolCodecNativePlanReplayPolicy(t *testing.T) {
	raw := map[string]any{"tools": []any{map[string]any{"type": "function", "name": "update_plan", "parameters": map[string]any{"type": "object"}}}}
	prepared, err := prepareExcelTools(raw)
	require.NoError(t, err)
	native := map[string]any{"type": "function_call", "name": "update_plan", "call_id": "call_native_plan_codec", "id": "fc_native_plan_codec", "status": "completed", "arguments": `{"plan":[]}`}
	mapped, records, _, err := prepareExcelOutput([]any{native}, prepared.catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
	require.NoError(t, err)
	scope := t.Name()
	require.NoError(t, excelToolReplay.putBatch(scope, records))
	for _, tc := range []struct {
		name     string
		visible  bool
		failed   bool
		identity string
	}{
		{"cached/success", false, false, "present"},
		{"cached/error", false, true, "missing"},
		{"visible/success", true, false, "null"},
		{"visible/error", true, true, "present"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := map[string]any{"type": "function_call_output", "call_id": native["call_id"], "output": "Plan updated"}
			if tc.identity == "present" {
				result["id"] = "native-plan-result"
			} else if tc.identity == "null" {
				result["id"] = nil
			}
			if tc.failed {
				result["is_error"] = true
			}
			input := []any{result}
			if tc.visible {
				input = []any{mapped[0], result}
			}
			before := excelJSON(t, input)
			out, err := replayExcelInputPrepared(input, scope, prepared, prepared.catalog)
			require.NoError(t, err)
			_ = excelFixtureDecodeHistory(t, out[0].(map[string]any), ExcelToolProtocolRAW)
			replayed := out[1].(map[string]any)
			if tc.failed {
				require.JSONEq(t, `{"is_error":true,"output":"Plan updated"}`, replayed["output"].(string))
			} else {
				require.Equal(t, `{"status":"ok"}`, replayed["output"])
			}
			expectedID, expectedExists := result["id"]
			actualID, actualExists := replayed["id"]
			require.Equal(t, expectedExists, actualExists)
			require.Equal(t, expectedID, actualID)
			require.Equal(t, native["call_id"], replayed["call_id"])
			require.NotContains(t, replayed, "is_error")
			require.NotContains(t, replayed, "_excel_tool_result_error")
			require.Equal(t, before, excelJSON(t, input))
		})
	}
}

func TestExcelToolCodecSelectionBeforeRAWRestrictions(t *testing.T) {
	raw := map[string]any{"model": "gpt-5.6-sol", "tools": []any{map[string]any{"type": "function", "name": "example", "parameters": map[string]any{"type": "object"}}}, "input": []any{
		map[string]any{"type": "function_call", "call_id": "call_slash", "name": "example", "arguments": `{"a/b":"original"}`},
		map[string]any{"type": "function_call_output", "call_id": "call_slash", "output": "done"},
	}}
	body, _ := json.Marshal(raw)
	settings := defaultOpenAIExcelSettings()
	settings.ToolTransport.Models["gpt-5.6-sol"] = ExcelToolProtocolJSON
	prepared, err := prepareExcelTools(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeExcelResponsesBodyPrepared(context.Background(), excelTestAccount(), body, nil, true, prepared, settings); err != nil {
		t.Fatal(err)
	}
	if prepared.Protocol != ExcelToolProtocolJSON || prepared.RequestNonce != "" {
		t.Fatal("actual model override was not selected")
	}
	settings.ToolTransport.Models["gpt-5.6-sol"] = ExcelToolProtocolRAW
	if err := prepared.selectProtocol(settings.ToolTransport, "gpt-5.6-sol"); err != nil || prepared.Protocol != ExcelToolProtocolJSON {
		t.Fatal("request protocol snapshot changed")
	}
	fresh, _ := prepareExcelTools(raw)
	if _, err := normalizeExcelResponsesBodyPrepared(context.Background(), excelTestAccount(), body, nil, true, fresh, settings); err == nil {
		t.Fatal("RAW accepted slash string field")
	}
}

func TestExcelToolCodecSelectionUsesActualModel(t *testing.T) {
	account := excelTestAccount()
	account.Credentials["model_mapping"] = map[string]any{"Client-Alias": "Actual-Model"}
	raw := map[string]any{"model": "Client-Alias", "tools": []any{map[string]any{"type": "function", "name": "tool", "parameters": map[string]any{"type": "object"}}}, "input": []any{map[string]any{"type": "function_call", "call_id": "call_actual_model", "name": "tool", "arguments": `{"a/b":"value"}`}}}
	body, _ := json.Marshal(raw)
	settings := defaultOpenAIExcelSettings()
	settings.ToolTransport.Models = map[string]ExcelToolProtocol{"Client-Alias": ExcelToolProtocolRAW, "Actual-Model": ExcelToolProtocolJSON}
	prepared, err := prepareExcelTools(raw)
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := normalizeExcelResponsesBodyPrepared(context.Background(), account, body, nil, true, prepared, settings)
	if err != nil {
		t.Fatal(err)
	}
	var request map[string]any
	if err := decodeExcelToolJSON(normalized, &request); err != nil {
		t.Fatal(err)
	}
	if prepared.Protocol != ExcelToolProtocolJSON || prepared.RequestNonce != "" || request["model"] != "Actual-Model" {
		t.Fatal("tool protocol did not use the exact actual upstream model")
	}
	settings.ToolTransport.Models = map[string]ExcelToolProtocol{"actual-model": ExcelToolProtocolJSON}
	fresh, err := prepareExcelTools(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeExcelResponsesBodyPrepared(context.Background(), account, body, nil, true, fresh, settings); err == nil || fresh.Protocol != ExcelToolProtocolRAW {
		t.Fatal("model selector rewrote model ID case")
	}
}

func TestExcelToolCodecPlainTextNoRuntime(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		raw := map[string]any{"model": "gpt-5.6-sol", "input": "hello"}
		if disabled {
			raw["tools"] = []any{map[string]any{"type": "function", "name": "disabled/raw_name", "parameters": map[string]any{"type": "object"}}}
			raw["tool_choice"] = "none"
		}
		prepared, err := prepareExcelTools(raw)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(raw)
		normalized, err := normalizeExcelResponsesBodyPrepared(context.Background(), excelTestAccount(), body, nil, true, prepared)
		if err != nil {
			t.Fatal(err)
		}
		if prepared.RequestNonce != "" || strings.Contains(string(normalized), "excel2api.probe.raw") || strings.Contains(string(normalized), excelRAWRuntimePrefix) {
			t.Fatal("plain text acquired tool protocol state")
		}
	}
}

func TestExcelToolCodecStreamPublishesBeforeTerminal(t *testing.T) {
	for _, protocol := range []ExcelToolProtocol{ExcelToolProtocolRAW, ExcelToolProtocolJSON, ExcelToolProtocolJSONRaw} {
		for _, kind := range []string{"function", "custom"} {
			t.Run(string(protocol)+"/"+kind, func(t *testing.T) {
				var payload any = map[string]any{"content": "前缀😀\r\n\\\"stream-tail"}
				if kind == "custom" {
					payload = "前缀😀\r\n\\\"stream-tail"
				}
				nonce := strings.Repeat("1", 32)
				outer, err := excelEncodeToolOuter(protocol, nonce, "functions.tool", kind, payload)
				if err != nil {
					t.Fatal(err)
				}
				native := map[string]any{"type": "function_call", "name": "run_officejs", "call_id": "call_stream", "id": "fc_stream", "status": "completed", "arguments": outer}
				reader, writer := io.Pipe()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				catalog := excelToolCatalog{"functions.tool": {kind: kind, name: "tool", namespace: "functions"}}
				body := newExcelStreamBodyWithOptions(ctx, reader, catalog, t.Name(), time.Hour, false, excelCodecDeclaredTestOptions(excelToolOptions{Protocol: protocol, RequestNonce: nonce, parallel: true}, "functions.tool", kind, "content"))
				defer body.Close()
				events := make(chan map[string]any, 128)
				go func() {
					scanner := bufio.NewScanner(body)
					for scanner.Scan() {
						line := scanner.Text()
						if strings.HasPrefix(line, "data: ") {
							var event map[string]any
							if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event) == nil {
								events <- event
							}
						}
					}
					close(events)
				}()
				split := strings.Index(outer, "stream-tail")
				if split < 0 {
					t.Fatal("missing split")
				}
				first := excelFrame(t, earlyParityStart(native, 0)) + excelFrame(t, earlyParityDelta(native, 0, outer[:split]))
				if _, err := io.WriteString(writer, first); err != nil {
					t.Fatal(err)
				}
				identity, delta := false, false
				deadline := time.NewTimer(2 * time.Second)
				defer deadline.Stop()
				for !identity || !delta {
					select {
					case event, ok := <-events:
						if !ok {
							t.Fatal("stream ended before terminal")
						}
						typ, _ := event["type"].(string)
						if typ == "response.output_item.added" {
							identity = true
							item := event["item"].(map[string]any)
							if item["name"] != "tool" || item["namespace"] != "functions" || item["call_id"] != native["call_id"] {
								t.Fatal("streamed namespace or correlation changed")
							}
							wantID := native["id"]
							if kind == "custom" {
								wantID = "ctc_" + native["call_id"].(string)
								if protocol == ExcelToolProtocolRAW || protocol == ExcelToolProtocolJSONRaw {
									wantID = "ctc_" + excelDigest(native["call_id"])[:32]
								}
							}
							if item["id"] != wantID {
								t.Fatal("streamed client item identity changed")
							}
						}
						if strings.HasSuffix(typ, ".delta") {
							delta = true
						}
						if strings.HasSuffix(typ, ".done") || typ == "response.completed" {
							t.Fatalf("completion published before terminal: %s", typ)
						}
					case <-deadline.C:
						t.Fatal("identity/arguments delta buffered until terminal")
					}
				}
				rest := excelFrame(t, earlyParityDelta(native, 0, outer[split:]))
				rest += excelFrame(t, map[string]any{"type": "response.function_call_arguments.done", "output_index": 0, "item_id": native["id"], "arguments": outer})
				rest += excelFrame(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
				rest += excelFrame(t, earlyParityCompleted(native))
				if _, err := io.WriteString(writer, rest); err != nil {
					t.Fatal(err)
				}
				_ = writer.Close()
				completed, done := false, false
				for event := range events {
					typ, _ := event["type"].(string)
					if typ == "response.completed" {
						completed = true
					}
					if typ == "response.output_item.done" {
						done = true
					}
				}
				<-body.done
				_, _, _, err = body.state.snapshot()
				if err != nil || !completed || !done {
					t.Fatalf("terminal=%v done=%v err=%v", completed, done, err)
				}
			})
		}
	}
}
