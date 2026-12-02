package service

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/stretchr/testify/require"
	"io"
	"strings"
	"testing"
	"time"
)

func TestExcelJSONTransportWrapperRejections(t *testing.T) {
	inner := `{"name":"lookup","arguments":{}}`
	for _, raw := range []string{"```", "Result\n```", "[true]\n```json\n" + inner + "\n```", "[1]\n```json\n" + inner + "\n```", inner + "; execute()", "const x = " + inner + "; execute()", inner + " {}", "```json\n" + inner} {
		require.NotPanics(t, func() { _, err := decodeExcelTransportCode(raw); require.Error(t, err, raw) })
	}
}

func TestExcelJSONStrictNumbersAndBounds(t *testing.T) {
	for _, raw := range []string{`{"n":9007199254740993}`, `{"n":1e2}`, `{"n":-9007199254740993,"v":[{"n":9007199254740993}]}`} {
		var value any
		require.NoError(t, decodeExcelToolJSON([]byte(raw), &value))
		encoded, err := json.Marshal(value)
		require.NoError(t, err)
		require.JSONEq(t, raw, string(encoded))
		if strings.Contains(raw, "9007199254740993") {
			require.Contains(t, string(encoded), "9007199254740993")
		}
	}
	for _, raw := range []string{`{"x":1,"x":2}`, `{"x":{"a":1,"a":2}}`, `{"x":1} {}`, `[1,]`, `{"x":NaN}`, strings.Repeat("[", 129) + strings.Repeat("]", 129)} {
		var value any
		require.Error(t, decodeExcelToolJSON([]byte(raw), &value), raw)
	}
	for _, number := range []json.Number{"1e1000000000", "1e-1000000000", json.Number(strings.Repeat("9", 4097))} {
		require.False(t, excelTestSchemaMatches(t, number, map[string]any{"type": "integer"}))
	}
	require.True(t, excelTestSchemaMatches(t, json.Number("9007199254740993"), map[string]any{"type": "integer"}))
	require.False(t, excelTestSchemaMatches(t, json.Number("9007199254740993.1"), map[string]any{"type": "integer"}))
	require.True(t, excelTestSchemaMatches(t, json.Number("1e2"), map[string]any{"type": "number", "enum": []any{float64(100)}}))
	require.False(t, excelJSONEqual(json.Number("9007199254740993"), json.Number("9007199254740992")))
	require.True(t, excelUsagePresent(map[string]any{"input_tokens": json.Number("12"), "output_tokens": json.Number("3")}))
}

func excelJSONStreamRun(t *testing.T, native map[string]any, size int, tail []map[string]any, catalogs ...excelToolCatalog) ([]map[string]any, *excelStreamBody, error) {
	t.Helper()
	catalog := excelTestCatalog(map[string]string{"lookup": "function", "patch": "custom", "update_plan": "function"})
	if len(catalogs) > 0 {
		catalog = catalogs[0]
	}
	field, _ := excelCallField(native)
	text := native[field].(string)
	start := cloneExcelObject(native)
	start[field] = ""
	start["status"] = "in_progress"
	wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": start})
	_, prefix := excelCallField(native)
	// Fixtures use ASCII JSON escapes at the outer wire so byte-sized chunks
	// remain valid SSE strings; direct custom fixtures use rune-safe chunks.
	for i := 0; i < len(text); i += size {
		end := min(len(text), i+size)
		wire += excelFrame(t, map[string]any{"type": prefix + ".delta", "output_index": 0, "item_id": native["id"], "delta": text[i:end]})
	}
	if tail == nil {
		tail = []map[string]any{{"type": prefix + ".done", "output_index": 0, "item_id": native["id"], field: text}, {"type": "response.output_item.done", "output_index": 0, "item": native}, {"type": "response.completed", "response": excelCompletedResponse([]any{native})}}
	}
	for _, e := range tail {
		wire += excelFrame(t, e)
	}
	body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), catalog, t.Name()+fmt.Sprint(size), time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
	t.Cleanup(func() { _ = body.Close() })
	data, err := io.ReadAll(body)
	<-body.done
	body.confirmDelivery(err == nil)
	var events []map[string]any
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "data: ") {
			events = append(events, excelObject(t, []byte(strings.TrimPrefix(line, "data: "))))
		}
	}
	return events, body, err
}
func TestExcelNamespacePlanStreamIdentityAcrossSplits(t *testing.T) {
	_, namespaced, err := excelTestToolInstructions(ExcelToolProtocolJSON, []any{map[string]any{"type": "namespace", "name": "sheet.tools", "tools": []any{map[string]any{"type": "function", "name": "inspect"}, map[string]any{"type": "custom", "name": "patch"}, map[string]any{"type": "function", "name": "run_officejs"}, map[string]any{"type": "function", "name": "update_plan"}}}})
	require.NoError(t, err)
	functionPlan := excelTestCatalog(map[string]string{"update_plan": "function"})
	customPlan := excelTestCatalog(map[string]string{"update_plan": "custom"})
	fixtures := []struct {
		name    string
		native  map[string]any
		catalog excelToolCatalog
	}{
		{"namespace", excelNativeCall(t, map[string]any{"name": "sheet.tools.inspect", "arguments": map[string]any{"n": json.Number("9007199254740993")}}), namespaced},
		{"namespace_custom", excelNativeCall(t, map[string]any{"name": "sheet.tools.patch", "input": "patch\nraw"}), namespaced},
		{"namespace_transport_leaf", map[string]any{"type": "function_call", "name": "run_officejs", "namespace": "sheet.tools", "id": "fc_namespace_transport", "call_id": "call_namespace_transport", "status": "completed", "arguments": "{}"}, namespaced},
		{"namespace_plan", map[string]any{"type": "function_call", "name": "update_plan", "namespace": "sheet.tools", "id": "fc_namespace_plan", "call_id": "call_namespace_plan", "status": "completed", "arguments": `{"plan":[{"description":"x","status":"doing"}]}`}, namespaced},
		{"native_plan", map[string]any{"type": "function_call", "name": "update_plan", "id": "fc_native_plan", "call_id": "call_native_plan", "status": "completed", "arguments": `{"summary":"work","plan":[{"id":"step1","description":"work","status":"in_progress","result":""}]}`}, functionPlan},
		{"transport_plan", excelNativeCall(t, map[string]any{"name": "update_plan", "arguments": map[string]any{"plan": []any{}}}), functionPlan},
		{"custom_plan", excelNativeCall(t, map[string]any{"name": "update_plan", "input": "raw"}), customPlan},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			for _, size := range []int{1, 7, 10000} {
				events, _, err := excelJSONStreamRun(t, fixture.native, size, nil, fixture.catalog)
				require.NoError(t, err)
				out := excelAssertStreamBytes(t, events)
				expected, _, _, err := prepareExcelOutput([]any{fixture.native}, fixture.catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
				require.NoError(t, err)
				for i, value := range out {
					call := value.(map[string]any)
					want := expected[i].(map[string]any)
					for _, key := range []string{"id", "call_id", "type", "name", "namespace"} {
						require.Equal(t, want[key], call[key])
					}
					history, err := replayExcelInputPrepared([]any{call, map[string]any{"type": call["type"].(string) + "_output", "call_id": call["call_id"], "output": "Plan updated"}}, t.Name()+"/empty-cache", &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
					require.NoError(t, err)
					require.Equal(t, call["call_id"], history[0].(map[string]any)["call_id"])
				}
			}
		})
	}
}

func TestExcelThreeIngressStreamHistoryRoundTrip(t *testing.T) {
	fixtures := []map[string]any{
		excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"n": json.Number("9007199254740993")}}),
		{"type": "function_call", "name": "update_plan", "id": "fc_plan_roundtrip", "call_id": "call_plan_roundtrip", "status": "completed", "arguments": `{"summary":"work","plan":[]}`},
	}
	for _, native := range fixtures {
		t.Run(native["name"].(string), func(t *testing.T) {
			events, _, err := excelJSONStreamRun(t, native, 7, nil)
			require.NoError(t, err)
			output := excelAssertStreamBytes(t, events)
			call := output[0].(map[string]any)
			var final apicompat.ResponsesResponse
			require.NoError(t, decodeExcelRequestJSON(excelJSON(t, events[len(events)-1]["response"]), &final))
			chatState := apicompat.NewResponsesEventToChatState()
			chatState.IncludeUsage = true
			messageState := apicompat.NewResponsesEventToAnthropicState()
			chatCall := apicompat.ChatToolCall{Type: "function"}
			block := apicompat.AnthropicContentBlock{Type: "tool_use"}
			var chatArgs, messageArgs strings.Builder
			chatFinish, messageFinish := "", ""
			chatUsage, messageUsage := false, false
			for _, event := range events {
				var typed apicompat.ResponsesStreamEvent
				require.NoError(t, decodeExcelRequestJSON(excelJSON(t, event), &typed))
				for _, chunk := range apicompat.ResponsesEventToChatChunks(&typed, chatState) {
					wire, err := apicompat.ChatChunkToSSE(chunk)
					require.NoError(t, err)
					require.Contains(t, wire, "data:")
					if chunk.Usage != nil {
						chatUsage = true
						require.Equal(t, 100, chunk.Usage.PromptTokens)
					}
					for _, choice := range chunk.Choices {
						if choice.FinishReason != nil {
							chatFinish = *choice.FinishReason
						}
						for _, tool := range choice.Delta.ToolCalls {
							if tool.ID != "" {
								chatCall.ID = tool.ID
							}
							if tool.Function.Name != "" {
								chatCall.Function.Name = tool.Function.Name
							}
							chatArgs.WriteString(tool.Function.Arguments)
						}
					}
				}
				for _, event := range apicompat.ResponsesEventToAnthropicEvents(&typed, messageState) {
					wire, err := apicompat.ResponsesAnthropicEventToSSE(event)
					require.NoError(t, err)
					require.Contains(t, wire, "data:")
					if event.ContentBlock != nil && event.ContentBlock.Type == "tool_use" {
						block = *event.ContentBlock
					}
					if event.Delta != nil {
						messageArgs.WriteString(event.Delta.PartialJSON)
						if event.Delta.StopReason != "" {
							messageFinish = event.Delta.StopReason
						}
					}
					if event.Usage != nil {
						messageUsage = true
					}
				}
			}
			chatCall.Function.Arguments = chatArgs.String()
			block.Input = json.RawMessage(messageArgs.String())
			require.Equal(t, call["call_id"], chatCall.ID)
			require.Equal(t, call["call_id"], block.ID)
			require.Equal(t, call["arguments"], chatCall.Function.Arguments)
			require.Equal(t, call["arguments"], string(block.Input))
			require.Equal(t, "tool_calls", chatFinish)
			require.Equal(t, "tool_use", messageFinish)
			require.True(t, chatUsage)
			require.True(t, messageUsage)
			require.Equal(t, chatCall, apicompat.ResponsesToChatCompletions(&final, "model").Choices[0].Message.ToolCalls[0])
			require.Equal(t, block, apicompat.ResponsesToAnthropic(&final, "model").Content[0])
			chatRequest := &apicompat.ChatCompletionsRequest{Model: "gpt-5.6-sol", Messages: []apicompat.ChatMessage{{Role: "assistant", ToolCalls: []apicompat.ChatToolCall{chatCall}}, {Role: "tool", ToolCallID: chatCall.ID, Content: json.RawMessage(`"Plan updated"`)}}}
			chatNext, err := apicompat.ChatCompletionsToResponses(chatRequest)
			require.NoError(t, err)
			messageRequest := &apicompat.AnthropicRequest{Model: "gpt-5.6-sol", MaxTokens: 100, Messages: []apicompat.AnthropicMessage{{Role: "assistant", Content: excelJSON(t, []apicompat.AnthropicContentBlock{block})}, {Role: "user", Content: excelJSON(t, []apicompat.AnthropicContentBlock{{Type: "tool_result", ToolUseID: block.ID, Content: json.RawMessage(`"Plan updated"`)}})}}}
			messageNext, err := apicompat.AnthropicToResponses(messageRequest)
			require.NoError(t, err)
			responseNext := map[string]any{"input": []any{call, map[string]any{"type": "function_call_output", "call_id": call["call_id"], "output": "Plan updated"}}}
			for ingress, next := range map[string]any{"responses": responseNext, "chat": chatNext, "messages": messageNext} {
				var raw map[string]any
				require.NoError(t, decodeExcelRequestJSON(excelJSON(t, next), &raw))
				history, err := replayExcelInputPrepared(raw["input"].([]any), t.Name()+"/empty/"+ingress, &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
				require.NoError(t, err)
				var replayedCall, replayedOutput map[string]any
				for _, value := range history {
					item := value.(map[string]any)
					if item["type"] == "function_call" {
						replayedCall = item
					}
					if item["type"] == "function_call_output" {
						replayedOutput = item
					}
				}
				require.NotNil(t, replayedCall)
				require.NotNil(t, replayedOutput)
				require.Equal(t, call["call_id"], replayedCall["call_id"])
				require.Equal(t, call["call_id"], replayedOutput["call_id"])
				rebuilt, err := excelTestDecodeJSONCall(replayedCall, excelTestCatalog(map[string]string{"lookup": "function", "update_plan": "function"}))
				require.NoError(t, err)
				require.True(t, excelToolOperationEqual(call, rebuilt))
				require.Equal(t, "Plan updated", replayedOutput["output"])
				if call["name"] == "update_plan" {
					require.Equal(t, "run_officejs", replayedCall["name"])
				} else {
					require.Contains(t, replayedCall["arguments"], "9007199254740993")
				}
			}
		})
	}
}

func excelAssertStreamBytes(t *testing.T, events []map[string]any) []any {
	t.Helper()
	require.NotEmpty(t, events)
	last := events[len(events)-1]
	require.Equal(t, "response.completed", last["type"])
	output := last["response"].(map[string]any)["output"].([]any)
	for index, raw := range output {
		call := raw.(map[string]any)
		field, prefix := excelCallField(call)
		var text strings.Builder
		added, done, itemDone := 0, 0, 0
		for seq, e := range events {
			require.Equal(t, float64(seq), e["sequence_number"])
			if item, ok := e["item"].(map[string]any); ok && item["id"] == call["id"] {
				require.Equal(t, float64(index), e["output_index"])
				for _, key := range []string{"id", "call_id", "name", "namespace", "type"} {
					require.Equal(t, call[key], item[key], key)
				}
				if e["type"] == "response.output_item.added" {
					added++
					require.Equal(t, "", item[field])
				}
				if e["type"] == "response.output_item.done" {
					itemDone++
					require.Equal(t, call, item)
				}
			}
			if e["item_id"] != call["id"] {
				continue
			}
			require.Equal(t, float64(index), e["output_index"])
			if e["type"] == prefix+".delta" {
				text.WriteString(e["delta"].(string))
			}
			if e["type"] == prefix+".done" {
				done++
				require.Equal(t, call[field], e[field])
			}
		}
		require.Equal(t, 1, added)
		require.Equal(t, 1, done)
		require.Equal(t, 1, itemDone)
		require.Equal(t, call[field], text.String())
	}
	return output
}
func TestExcelJSONStreamAllChunkings(t *testing.T) {
	arguments := `{ "n" : 9007199254740993, "s":"a\\b\n\"\u4f60\u597d\uD83D\uDE00", "nested":[true,null,{"n":1e2}] }`
	for _, inner := range []string{`{"name":"lookup","arguments":` + arguments + `}`, `{"arguments":` + arguments + `,"name":"lookup"}`, `{"name":"patch","input":"a\n\uD83D\uDE00\\\"b"}`} {
		for _, size := range []int{1, 2, 3, 7, 31, 4096} {
			t.Run(fmt.Sprintf("%x/%d", excelDigest(inner)[:8], size), func(t *testing.T) {
				native := excelNativeCall(t, map[string]any{})
				native["arguments"] = earlyParityJSONArguments(t, inner)
				events, _, err := excelJSONStreamRun(t, native, size, nil)
				require.NoError(t, err)
				calls := excelAssertStreamBytes(t, events)
				if calls[0].(map[string]any)["type"] == "function_call" {
					require.Equal(t, arguments, calls[0].(map[string]any)["arguments"])
				} else {
					require.Equal(t, "a\n😀\\\"b", calls[0].(map[string]any)["input"])
				}
			})
		}
	}
}
func TestExcelJSONStreamRejectsUnsafeTerminal(t *testing.T) {
	for _, inner := range []string{`{"name":"unknown","arguments":{"q":"PRIVATE"}}`, `{"name":"lookup","arguments":{"q":1,"q":2}}`, `{"name":"lookup","arguments":{},"name":"patch"}`, `{"name":"lookup","arguments":{}} trailing`, `{"name":"lookup","arguments":{},"parallel":true,"calls":[]}`} {
		t.Run(excelDigest(inner)[:8], func(t *testing.T) {
			native := excelNativeCall(t, map[string]any{})
			native["arguments"] = earlyParityJSONArguments(t, inner)
			events, body, err := excelJSONStreamRun(t, native, 7, nil)
			require.Error(t, err)
			memberDone := 0
			for _, e := range events {
				kind := e["type"].(string)
				require.NotEqual(t, "response.completed", kind)
				if kind == "response.output_item.done" {
					memberDone++
				}
				require.NotContains(t, string(excelJSON(t, e)), "PRIVATE")
			}
			require.Zero(t, memberDone, "completion requires a validated terminal")
			_, _, _, stateErr := body.state.snapshot()
			require.Error(t, stateErr)
			_, ok := excelToolReplay.get(t.Name()+"7", native["call_id"].(string))
			require.False(t, ok)
		})
	}
}
func TestExcelJSONStreamRejectsSnapshotRevision(t *testing.T) {
	for _, stage := range []string{"arguments.done", "item.done", "completed"} {
		t.Run(stage, func(t *testing.T) {
			native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "old"}})
			revised := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "new"}})
			var tail []map[string]any
			if stage == "arguments.done" {
				tail = append(tail, map[string]any{"type": "response.function_call_arguments.done", "output_index": 0, "item_id": native["id"], "arguments": revised["arguments"]})
			}
			if stage == "item.done" {
				tail = append(tail, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": revised})
			}
			tail = append(tail, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{revised})})
			events, _, err := excelJSONStreamRun(t, native, 7, tail)
			require.Error(t, err)
			memberDone := 0
			for _, e := range events {
				require.NotEqual(t, "response.completed", e["type"])
				if e["type"] == "response.output_item.done" {
					memberDone++
					require.Equal(t, `{"q":"old"}`, e["item"].(map[string]any)["arguments"])
				}
			}
			require.Zero(t, memberDone, "revised snapshots cannot authorize completion")
		})
	}
}
func TestExcelJSONDirectCalls(t *testing.T) {
	for _, native := range []map[string]any{
		{"type": "function_call", "id": "direct", "call_id": "direct_call", "name": "lookup", "arguments": `{ "n":9007199254740993 }`, "status": "completed"},
		{"type": "custom_tool_call", "id": "custom", "call_id": "custom_call", "name": "patch", "input": "raw\ninput", "status": "completed"},
		{"type": "function_call", "id": "plan", "call_id": "plan_call", "name": "update_plan", "arguments": `{"summary":"Working","plan":[{"description":"Do work","status":"doing"}]}`, "status": "completed"},
	} {
		t.Run(native["name"].(string), func(t *testing.T) {
			events, _, err := excelJSONStreamRun(t, native, 3, nil)
			require.NoError(t, err)
			calls := excelAssertStreamBytes(t, events)
			if native["name"] == "update_plan" {
				require.JSONEq(t, `{"plan":[{"step":"Do work","status":"in_progress"}],"explanation":"Working"}`, calls[0].(map[string]any)["arguments"].(string))
			}
		})
	}
}
func TestExcelJSONBatchMCPMediaManifest(t *testing.T) {
	wrapped := map[string]any{"isError": false, "content": []any{map[string]any{"type": "text", "text": "before image"}, map[string]any{"type": "image", "mimeType": "image/png", "data": "aW1hZ2U="}, map[string]any{"type": "text", "text": "after image"}}, "structuredContent": map[string]any{"n": json.Number("9007199254740993")}}
	for _, output := range []any{wrapped, string(excelJSON(t, wrapped))} {
		ordered := []any{map[string]any{"call_id": "child_a", "output": output}, map[string]any{"call_id": "child_b", "output": "recorded failure"}}
		value, err := excelBatchReplayOutput(ordered)
		require.NoError(t, err)
		parts, ok := value.([]any)
		require.True(t, ok)
		require.Len(t, parts, 3)
		text := parts[0].(map[string]any)["text"].(string)
		require.Contains(t, text, "before image")
		require.Contains(t, text, "after image")
		require.Contains(t, text, "9007199254740993")
		require.Contains(t, text, "recorded failure")
		require.NotContains(t, text, "aW1hZ2U=")
		require.Contains(t, parts[1].(map[string]any)["text"], "child_a")
		require.Equal(t, map[string]any{"type": "input_image", "image_url": "data:image/png;base64,aW1hZ2U="}, parts[2])
		require.Contains(t, string(excelJSON(t, wrapped)), "aW1hZ2U=", "caller input must not be mutated")
	}
}

func TestExcelJSONReplayTransactionIsolation(t *testing.T) {
	cache := newExcelReplayCache(2, time.Hour)
	cache.put("other", "old", map[string]any{"v": "other"})
	cache.put("scope", "old", map[string]any{"v": "prior"})
	finish, err := cache.beginBatch("scope", map[string]map[string]any{"old": {"v": "prior"}, "new": {"v": "new"}})
	require.NoError(t, err)
	_, ok := cache.get("scope", "new")
	require.False(t, ok)
	old, ok := cache.get("scope", "old")
	require.True(t, ok)
	require.Equal(t, "prior", old["v"])
	_, ok = cache.get("other", "old")
	require.True(t, ok, "pending records must not evict other committed scope entries")
	finish(false)
	finish(true)
	_, ok = cache.get("scope", "new")
	require.False(t, ok)
	_, ok = cache.get("other", "old")
	require.True(t, ok)
	finish, err = cache.beginBatch("scope", map[string]map[string]any{"new": {"v": "new"}})
	require.NoError(t, err)
	cache.put("scope", "new", map[string]any{"v": "concurrent"})
	finish(false)
	current, ok := cache.get("scope", "new")
	require.True(t, ok)
	require.Equal(t, "concurrent", current["v"], "rollback cannot erase a different writer's entry")
}

// Transactions are interleaved explicitly so failures do not depend on
// goroutine scheduling: completion order, not reservation order, defines LRU.
func TestExcelJSONReplayTransactionCommitOrder(t *testing.T) {
	cache := newExcelReplayCache(1, time.Hour)
	finishA, err := cache.beginBatch("A", map[string]map[string]any{"call": {"v": "A"}})
	require.NoError(t, err)
	finishB, err := cache.beginBatch("B", map[string]map[string]any{"call": {"v": "B"}})
	require.NoError(t, err)
	_, visible := cache.get("A", "call")
	require.False(t, visible)
	_, visible = cache.get("B", "call")
	require.False(t, visible)
	finishB(true)
	b, visible := cache.get("B", "call")
	require.True(t, visible)
	require.Equal(t, "B", b["v"])
	finishA(true)
	a, visible := cache.get("A", "call")
	require.True(t, visible, "most recently completed transaction must remain replayable")
	require.Equal(t, "A", a["v"])
	_, visible = cache.get("B", "call")
	require.False(t, visible)
	require.Len(t, cache.entries, 1)
	require.Equal(t, 1, cache.lru.Len())
}

func TestExcelJSONReplayRollbackDoesNotResurrectEvictedPrevious(t *testing.T) {
	cache := newExcelReplayCache(1, time.Hour)
	cache.put("A", "call", map[string]any{"v": "A"})
	finishA, err := cache.beginBatch("A", map[string]map[string]any{"call": {"v": "A"}})
	require.NoError(t, err)
	finishB, err := cache.beginBatch("B", map[string]map[string]any{"call": {"v": "B"}})
	require.NoError(t, err)
	a, visible := cache.get("A", "call")
	require.True(t, visible, "reservation alone cannot evict the existing committed record")
	require.Equal(t, "A", a["v"])
	_, visible = cache.get("B", "call")
	require.False(t, visible)
	finishB(true)
	_, visible = cache.get("A", "call")
	require.False(t, visible, "previous is a committed record subject to ordinary capacity eviction")
	b, visible := cache.get("B", "call")
	require.True(t, visible)
	require.Equal(t, "B", b["v"])
	finishA(false)
	_, visible = cache.get("A", "call")
	require.False(t, visible, "rollback must not resurrect a legitimately evicted record")
	b, visible = cache.get("B", "call")
	require.True(t, visible)
	require.Equal(t, "B", b["v"])
	require.Len(t, cache.entries, 1)
	require.Equal(t, 1, cache.lru.Len())
}

func TestExcelJSONReplayReservationPreservesCommittedRecency(t *testing.T) {
	for _, readPrevious := range []bool{false, true} {
		t.Run(fmt.Sprint(readPrevious), func(t *testing.T) {
			cache := newExcelReplayCache(2, time.Hour)
			cache.put("A", "call", map[string]any{"v": "A"})
			cache.put("B", "call", map[string]any{"v": "B"})
			finishA, err := cache.beginBatch("A", map[string]map[string]any{"call": {"v": "A"}})
			require.NoError(t, err)
			if readPrevious {
				_, visible := cache.get("A", "call")
				require.True(t, visible)
			}
			finishC, err := cache.beginBatch("C", map[string]map[string]any{"call": {"v": "C"}})
			require.NoError(t, err)
			// A pending new entry cannot displace either existing committed entry.
			require.Len(t, cache.entries, 3)
			finishC(true)
			finishA(false)
			_, a := cache.get("A", "call")
			_, b := cache.get("B", "call")
			_, c := cache.get("C", "call")
			require.Equal(t, readPrevious, a)
			require.Equal(t, !readPrevious, b)
			require.True(t, c)
			require.Len(t, cache.entries, 2)
			require.Equal(t, 2, cache.lru.Len())
		})
	}
}

func TestExcelJSONTerminalWriteCancellationRollsBackReplay(t *testing.T) {
	for _, closeBody := range []bool{false, true} {
		t.Run(fmt.Sprint(closeBody), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			scope := t.Name()
			excelToolReplay.put(scope, "prior", map[string]any{"v": "keep"})
			native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "result"}})
			wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{native})})
			body := newExcelStreamBodyWithOptions(ctx, io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), scope, time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			defer body.Close()
			reader := bufio.NewReader(body)
			for {
				line, err := reader.ReadString('\n')
				require.NoError(t, err)
				if line == "\n" {
					break
				}
			}
			// The validated terminal is now blocked writing subsequent tool frames.
			_, cached := excelToolReplay.get(scope, "call_native")
			require.False(t, cached)
			if closeBody {
				require.NoError(t, body.Close())
			} else {
				cancel()
			}
			select {
			case <-body.done:
			case <-time.After(3 * time.Second):
				t.Fatal("cancel did not release the terminal pipe writer")
			}
			_, cached = excelToolReplay.get(scope, "call_native")
			require.False(t, cached)
			previous, cached := excelToolReplay.get(scope, "prior")
			require.True(t, cached)
			require.Equal(t, "keep", previous["v"])
			terminal, _, _, err := body.state.snapshot()
			require.NotEqual(t, "response.completed", terminal)
			require.Error(t, err)
		})
	}
}

func TestExcelJSONReadTerminalWithoutDeliveryRollsBackReplay(t *testing.T) {
	for _, reject := range []string{"writer_error", "short_write", "close"} {
		t.Run(reject, func(t *testing.T) {
			scope := t.Name()
			native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "result"}})
			wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{native})})
			body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), scope, time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
			data, err := io.ReadAll(body)
			require.NoError(t, err)
			<-body.done
			require.Contains(t, string(data), "event: response.completed")
			_, committed := excelToolReplay.get(scope, native["call_id"].(string))
			require.False(t, committed, "handler buffering must not acknowledge the HTTP write")
			if reject != "close" {
				writer := &excelRejectedDeliveryWriter{short: reject == "short_write"}
				n, writeErr := writer.Write(data)
				delivered := writeErr == nil && n == len(data)
				require.False(t, delivered)
				body.confirmDelivery(delivered)
			}
			require.NoError(t, body.Close())
			body.confirmDelivery(true)
			_, committed = excelToolReplay.get(scope, native["call_id"].(string))
			require.False(t, committed, "failed/abandoned delivery cannot later be committed")
		})
	}
}

type excelRejectedDeliveryWriter struct{ short bool }

func (w *excelRejectedDeliveryWriter) Write(data []byte) (int, error) {
	if w.short {
		return len(data) - 1, nil
	}
	return 0, io.ErrClosedPipe
}

func TestExcelJSONCompletedDeliveryImmediatelyReplaysAndCloses(t *testing.T) {
	for attempt := 0; attempt < 10; attempt++ {
		scope := fmt.Sprintf("%s/%d", t.Name(), attempt)
		native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"n": json.Number("9007199254740993")}})
		wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{native})})
		body := newExcelStreamBodyWithOptions(context.Background(), io.NopCloser(strings.NewReader(wire)), excelTestCatalog(map[string]string{"lookup": "function"}), scope, time.Hour, false, excelToolOptions{Protocol: ExcelToolProtocolJSON})
		reader := bufio.NewReader(body)
		var completed map[string]any
		terminalFrame := false
		for {
			line, err := reader.ReadString('\n')
			require.NoError(t, err)
			if strings.HasPrefix(line, "data: ") {
				event := excelObject(t, []byte(strings.TrimSpace(strings.TrimPrefix(line, "data: "))))
				if event["type"] == "response.completed" {
					completed = event
					terminalFrame = true
				}
			}
			if terminalFrame && line == "\n" {
				break
			}
		}
		call := completed["response"].(map[string]any)["output"].([]any)[0].(map[string]any)
		_, committedBeforeDelivery := excelToolReplay.get(scope, call["call_id"].(string))
		require.False(t, committedBeforeDelivery, "reading the terminal is not client delivery")
		body.confirmDelivery(true)
		require.NoError(t, body.Close())
		replay, err := replayExcelInputPrepared([]any{call, map[string]any{"type": "function_call_output", "call_id": call["call_id"], "output": "already executed"}}, scope, &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
		require.NoError(t, err)
		require.Len(t, replay, 2)
		require.Equal(t, call["call_id"], replay[0].(map[string]any)["call_id"])
		_, committed := excelToolReplay.get(scope, call["call_id"].(string))
		require.True(t, committed, "successful client delivery must acknowledge replay commit")
		cached, err := replayExcelInputPrepared([]any{map[string]any{"type": "function_call_output", "call_id": call["call_id"], "output": "already executed"}}, scope, &excelPreparedTools{Protocol: ExcelToolProtocolJSON})
		require.NoError(t, err)
		require.Equal(t, replay, cached)
		terminal, _, _, stateErr := body.state.snapshot()
		require.Equal(t, "response.completed", terminal)
		require.NoError(t, stateErr)
	}
}

func TestExcelJSONRejectedTerminalDoesNotRebuildToolPreviews(t *testing.T) {
	accumulator := apicompat.NewBufferedResponseAccumulator()
	for _, raw := range []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_preview","call_id":"call_preview","name":"lookup","arguments":"","status":"in_progress"}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_preview","delta":"{\"n\":9007199254740993}"}`,
	} {
		var event apicompat.ResponsesStreamEvent
		require.NoError(t, json.Unmarshal([]byte(raw), &event))
		accumulator.ProcessEvent(&event)
	}
	require.True(t, accumulator.HasContent())
	for _, status := range []string{"failed", "incomplete", "cancelled", "canceled"} {
		t.Run(status, func(t *testing.T) {
			for _, output := range []string{`[]`, `[{"type":"message","id":"safe_message","role":"assistant","content":[{"type":"output_text","text":"preserved context"}]}]`} {
				raw := []byte(fmt.Sprintf(`{"type":"response.%s","response":{"status":"%s","output":%s,"usage":{"input_tokens":12,"output_tokens":3}}}`, status, status, output))
				normalized, changed := normalizeResponsesStreamingTerminalOutput(raw, accumulator, newResponsesStreamOutputItems(), nil, true)
				require.False(t, changed)
				require.Equal(t, raw, normalized, "Excel adapter terminal is authoritative, including usage and safe text")
				require.NotContains(t, string(normalized), "function_call")
			}
		})
	}
	// Default behavior for ordinary OpenAI still reconstructs a terminal whose
	// output is missing, as does the existing successful-completion path.
	for _, status := range []string{"incomplete", "cancelled", "canceled", "completed"} {
		raw := []byte(fmt.Sprintf(`{"type":"response.%s","response":{"status":"%s","output":[]}}`, status, status))
		normalized, changed := normalizeResponsesStreamingTerminalOutput(raw, accumulator, newResponsesStreamOutputItems(), nil)
		require.True(t, changed)
		require.Contains(t, string(normalized), "call_preview")
		if status == "completed" {
			guarded, changed := normalizeResponsesStreamingTerminalOutput(raw, accumulator, newResponsesStreamOutputItems(), nil, true)
			require.True(t, changed)
			require.Equal(t, normalized, guarded)
		}
	}
}

func TestExcelJSONParserOnlyScansNewBytes(t *testing.T) {
	inner := `{"name":"lookup","arguments":{"q":"` + strings.Repeat("x", 100000) + `"}}`
	raw := earlyParityJSONArguments(t, inner)
	p := newExcelTransportParserWithOptions(excelToolOptions{Protocol: ExcelToolProtocolJSON})
	received := 0
	for i := 0; i < len(raw); i += 5 {
		p.outer.feed(raw[i:min(i+5, len(raw))])
		for _, parts := range p.arguments {
			for _, part := range parts {
				received += len(part)
			}
		}
		clear(p.arguments)
		clear(p.names)
	}
	require.False(t, p.outer.invalid)
	require.False(t, p.inner.invalid)
	require.Equal(t, len(raw), p.outer.scanned)
	require.Equal(t, len(inner), p.inner.scanned)
	require.Equal(t, 100008, received)
}
