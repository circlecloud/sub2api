package service

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/stretchr/testify/require"
)

// These tests exercise the public stream body, not the incremental parser.
// An in_progress barrier acknowledges all earlier upstream frames without
// releasing the next fragment or terminal response. Deadlines only bound hangs.
const earlyParityDeadline = 5 * time.Second

type earlyParityStream struct {
	t      *testing.T
	w      *io.PipeWriter
	body   *excelStreamBody
	frames chan excelSSEFrame
	cancel context.CancelFunc
	scope  string
	events []map[string]any
	stage  int
}

func newEarlyParityStream(t *testing.T, parallel bool, catalogs ...excelToolCatalog) *earlyParityStream {
	t.Helper()
	catalog := excelTestCatalog(map[string]string{"lookup": "function", "patch": "custom"})
	if len(catalogs) > 0 {
		catalog = catalogs[0]
	}
	return newEarlyParityStreamWithOptions(t, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: parallel})
}

func newEarlyParityStreamWithOptions(t *testing.T, catalog excelToolCatalog, opts excelToolOptions) *earlyParityStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r, w := io.Pipe()
	scope := fmt.Sprintf("%s/%d", t.Name(), time.Now().UnixNano())
	body := newExcelStreamBodyWithOptions(ctx, r, catalog, scope, time.Hour, false, opts)
	s := &earlyParityStream{t: t, w: w, body: body, frames: make(chan excelSSEFrame), cancel: cancel, scope: scope}
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		readExcelSSEFrames(ctx, body, s.frames)
	}()
	t.Cleanup(func() {
		cancel()
		_ = w.Close()
		_ = body.Close()
		deadline := time.NewTimer(earlyParityDeadline)
		defer deadline.Stop()
		for _, done := range []<-chan struct{}{body.done, readerDone} {
			select {
			case <-done:
			case <-deadline.C:
				t.Error("stream goroutine did not exit after cancellation and closing both pipes")
				return
			}
		}
	})
	return s
}

func (s *earlyParityStream) write(raw string, bytewise bool) <-chan error {
	done := make(chan error, 1)
	go func() {
		if !bytewise {
			_, err := io.WriteString(s.w, raw)
			done <- err
			return
		}
		// Split wire bytes, including UTF-8 continuation bytes, rather than
		// passing invalid Go strings through a JSON encoder.
		for i := 0; i < len(raw); i++ {
			if _, err := io.WriteString(s.w, raw[i:i+1]); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	return done
}

func (s *earlyParityStream) observe(frame excelSSEFrame) map[string]any {
	s.t.Helper()
	e := excelObject(s.t, []byte(frame.data))
	require.Equal(s.t, float64(len(s.events)), e["sequence_number"])
	require.NotContains(s.t, frame.data, "OUTER_PRIVATE")
	require.NotContains(s.t, frame.data, "run_officejs")
	s.events = append(s.events, e)
	return e
}

func (s *earlyParityStream) gate(bytewise bool, events ...map[string]any) {
	s.t.Helper()
	s.stage++
	barrier := fmt.Sprintf("early_parity_barrier_%d", s.stage)
	events = append(events, map[string]any{"type": "response.in_progress", "response": map[string]any{"id": barrier, "status": "in_progress"}})
	var raw strings.Builder
	for _, event := range events {
		raw.WriteString(excelFrame(s.t, event))
	}
	written := s.write(raw.String(), bytewise)
	deadline := time.NewTimer(earlyParityDeadline)
	defer deadline.Stop()
	for {
		select {
		case frame, ok := <-s.frames:
			require.True(s.t, ok, "stream closed before upstream barrier %s", barrier)
			require.NoError(s.t, frame.err)
			e := s.observe(frame)
			if e["type"] == "response.in_progress" && e["response"].(map[string]any)["id"] == barrier {
				select {
				case err := <-written:
					require.NoError(s.t, err)
				case <-deadline.C:
					s.t.Fatal("upstream pipe write did not finish after its barrier was observed")
				}
				s.assertPreviewOnly()
				return
			}
		case <-deadline.C:
			s.t.Fatalf("preview did not reach %s before the next upstream stage was released", barrier)
		}
	}
}

func (s *earlyParityStream) drain() error {
	s.t.Helper()
	deadline := time.NewTimer(earlyParityDeadline)
	defer deadline.Stop()
	var readErr error
	for {
		select {
		case frame, ok := <-s.frames:
			if !ok {
				return readErr
			}
			if frame.err != nil {
				readErr = frame.err
			} else {
				s.observe(frame)
			}
		case <-deadline.C:
			s.t.Fatal("stream did not finish after its terminal response or upstream EOF")
			return nil
		}
	}
}

func (s *earlyParityStream) finish(events ...map[string]any) error {
	s.t.Helper()
	var raw strings.Builder
	for _, event := range events {
		raw.WriteString(excelFrame(s.t, event))
	}
	written := s.write(raw.String(), false)
	err := s.drain()
	select {
	case writeErr := <-written:
		if err == nil {
			require.NoError(s.t, writeErr)
		}
	case <-time.After(earlyParityDeadline):
		s.t.Fatal("terminal writer did not exit after the stream closed")
	}
	return err
}

func (s *earlyParityStream) starts() map[int]map[string]any {
	s.t.Helper()
	starts := map[int]map[string]any{}
	for _, event := range s.events {
		if event["type"] == "response.output_item.added" {
			index := int(event["output_index"].(float64))
			require.NotContains(s.t, starts, index, "public output index must have one owner")
			starts[index] = event["item"].(map[string]any)
		}
	}
	return starts
}

func (s *earlyParityStream) preview(index int) string {
	var text strings.Builder
	for _, event := range s.events {
		if (event["type"] == "response.function_call_arguments.delta" || event["type"] == "response.custom_tool_call_input.delta") && event["output_index"] == float64(index) {
			text.WriteString(event["delta"].(string))
		}
	}
	return text.String()
}

func (s *earlyParityStream) assertPreviewOnly() {
	s.t.Helper()
	argumentDone, itemDone := map[string]bool{}, map[string]bool{}
	for _, event := range s.events {
		kind := event["type"].(string)
		id, _ := event["item_id"].(string)
		if kind == "response.function_call_arguments.delta" || kind == "response.custom_tool_call_input.delta" {
			require.False(s.t, argumentDone[id], "delta followed member completion")
		}
		if kind == "response.function_call_arguments.done" || kind == "response.custom_tool_call_input.done" {
			require.False(s.t, argumentDone[id], "duplicate argument completion")
			argumentDone[id] = true
		}
		if kind == "response.output_item.done" {
			item := event["item"].(map[string]any)
			if item["type"] == "function_call" || item["type"] == "custom_tool_call" {
				id = item["id"].(string)
				require.True(s.t, argumentDone[id], "item completion needs argument completion")
				require.False(s.t, itemDone[id], "duplicate item completion")
				itemDone[id] = true
			}
		}
		require.NotEqual(s.t, "response.completed", kind)
	}
	for _, item := range s.starts() {
		// Ordinary message items may finish while tool previews remain gated.
		if item["type"] != "function_call" && item["type"] != "custom_tool_call" {
			continue
		}
		require.Equal(s.t, "in_progress", item["status"])
		field := "arguments"
		if item["type"] == "custom_tool_call" {
			field = "input"
		}
		require.Equal(s.t, "", item[field])
		_, cached := excelToolReplay.get(s.scope, item["call_id"].(string))
		require.False(s.t, cached, "preview must not commit replay")
	}
}

func (s *earlyParityStream) assertCompleted(want ...string) {
	s.t.Helper()
	// The adapter stages replay; its consumer acknowledges successful delivery
	// only after the complete terminal and writer transaction are available.
	select {
	case <-s.body.done:
	case <-time.After(earlyParityDeadline):
		s.t.Fatal("stream did not finish its replay transaction after terminal delivery")
	}
	require.NotEmpty(s.t, s.events)
	last := s.events[len(s.events)-1]
	require.Equal(s.t, "response.completed", last["type"])
	// The test consumer has received the complete successful terminal.
	s.body.confirmDelivery(true)
	output := last["response"].(map[string]any)["output"].([]any)
	require.Len(s.t, output, len(want))
	starts := s.starts()
	require.Len(s.t, starts, len(want))
	ids, callIDs := map[string]bool{}, map[string]bool{}
	for index, value := range output {
		call := value.(map[string]any)
		id, callID := call["id"].(string), call["call_id"].(string)
		require.NotEmpty(s.t, id)
		require.NotEmpty(s.t, callID)
		require.False(s.t, ids[id], "public item IDs collided")
		require.False(s.t, callIDs[callID], "public call IDs collided")
		ids[id], callIDs[callID] = true, true
		for _, key := range []string{"id", "call_id", "name", "type", "namespace"} {
			require.Equal(s.t, starts[index][key], call[key], "identity changed at completion: %s", key)
		}
		field, prefix := "arguments", "response.function_call_arguments"
		if call["type"] == "custom_tool_call" {
			field, prefix = "input", "response.custom_tool_call_input"
		}
		require.Equal(s.t, want[index], call[field])
		var preview strings.Builder
		argumentDone, itemDone := 0, 0
		for _, event := range s.events {
			if event["item_id"] == id {
				require.Equal(s.t, float64(index), event["output_index"])
				switch event["type"] {
				case prefix + ".delta":
					require.Zero(s.t, argumentDone, "delta followed executable done")
					preview.WriteString(event["delta"].(string))
					require.True(s.t, strings.HasPrefix(want[index], preview.String()), "preview must be a byte-exact final argument prefix")
				case prefix + ".done":
					argumentDone++
					require.Equal(s.t, want[index], event[field])
				}
			}
			if event["type"] == "response.output_item.done" && event["item"].(map[string]any)["id"] == id {
				itemDone++
				require.Equal(s.t, 1, argumentDone)
				require.Equal(s.t, float64(index), event["output_index"])
				require.Equal(s.t, call, event["item"])
			}
		}
		require.Equal(s.t, want[index], preview.String())
		require.Equal(s.t, 1, argumentDone)
		require.Equal(s.t, 1, itemDone)
		_, cached := excelToolReplay.get(s.scope, callID)
		require.True(s.t, cached, "validated completed calls must be replayable")
	}
}

func earlyParityEncoded(t *testing.T, text string) string {
	t.Helper()
	encoded := string(excelJSON(t, text))
	return encoded[1 : len(encoded)-1]
}

func earlyParityJSONArguments(t *testing.T, code any) string {
	t.Helper()
	return string(excelJSON(t, map[string]any{"summary": "Call client tool", "code": code, "extended_summary": "Client tool arguments", "destructive": false, "references": []any{}}))
}

func earlyParityNative(arguments string) map[string]any {
	return map[string]any{"type": "function_call", "name": "run_officejs", "id": "fc_transport", "call_id": "call_transport", "status": "completed", "arguments": arguments}
}

func earlyParityStart(item map[string]any, index int) map[string]any {
	start := cloneExcelObject(item)
	field := "arguments"
	if item["type"] == "custom_tool_call" {
		field = "input"
	}
	start[field], start["status"] = "", "in_progress"
	return map[string]any{"type": "response.output_item.added", "output_index": index, "item": start}
}

func earlyParityDelta(item map[string]any, index int, text string) map[string]any {
	prefix := "response.function_call_arguments"
	if item["type"] == "custom_tool_call" {
		prefix = "response.custom_tool_call_input"
	}
	return map[string]any{"type": prefix + ".delta", "output_index": index, "item_id": item["id"], "delta": text}
}

func earlyParityCompleted(items ...any) map[string]any {
	return map[string]any{"type": "response.completed", "response": excelCompletedResponse(items)}
}

func TestExcelMessagesOrderedMembersAndTerminalGate(t *testing.T) {
	for _, split := range []bool{false, true} {
		for _, ending := range []string{"completed", "failed", "incomplete", "cancelled", "eof", "cancel"} {
			t.Run(fmt.Sprintf("split=%t/%s", split, ending), func(t *testing.T) {
				s := newEarlyParityStreamWithOptions(t, excelTestCatalog(map[string]string{"lookup": "function"}), excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true, deferToolPreviews: true})
				natives := []any{excelTestDirectCall("lookup", "first", `{"q":"first"}`), excelTestDirectCall("lookup", "second", `{"q":"second"}`)}
				for index, value := range natives {
					native := value.(map[string]any)
					raw := native["arguments"].(string)
					s.gate(false, earlyParityStart(native, index))
					if split {
						at := len(raw) / 2
						s.gate(true, earlyParityDelta(native, index, raw[:at]))
						s.gate(true, earlyParityDelta(native, index, raw[at:]))
					} else {
						s.gate(false, earlyParityDelta(native, index, raw))
					}
					s.gate(false, map[string]any{"type": "response.output_item.done", "output_index": index, "item": native})
				}
				require.Len(t, s.starts(), 2, "complete validated members are delivered before terminal")
				done := 0
				for _, event := range s.events {
					if event["type"] == "response.output_item.done" {
						done++
					}
				}
				require.Equal(t, 2, done)
				if ending == "eof" {
					_ = s.w.Close()
					_ = s.drain()
				} else if ending == "cancel" {
					s.cancel()
					_ = s.drain()
				} else {
					response := excelCompletedResponse(natives)
					response["status"] = ending
					_ = s.finish(map[string]any{"type": "response." + ending, "response": response})
				}
				state := apicompat.NewResponsesEventToAnthropicState()
				starts, stops := map[int]string{}, map[int]bool{}
				arguments := map[int]string{}
				for _, value := range s.events {
					var event apicompat.ResponsesStreamEvent
					require.NoError(t, decodeExcelRequestJSON(excelJSON(t, value), &event))
					for _, converted := range apicompat.ResponsesEventToAnthropicEvents(&event, state) {
						if converted.ContentBlock != nil && converted.ContentBlock.Type == "tool_use" {
							require.NotNil(t, converted.Index)
							starts[*converted.Index] = converted.ContentBlock.ID
						}
						if converted.Delta != nil && converted.Delta.Type == "input_json_delta" {
							require.NotNil(t, converted.Index)
							require.False(t, stops[*converted.Index], "tool arguments must never follow content_block_stop")
							arguments[*converted.Index] += converted.Delta.PartialJSON
						}
						if converted.Type == "content_block_stop" && converted.Index != nil {
							stops[*converted.Index] = true
						}
					}
				}
				if ending == "completed" {
					s.assertCompleted(`{"q":"first"}`, `{"q":"second"}`)
					require.Len(t, starts, 2)
					require.Len(t, stops, 2)
					require.Equal(t, `{"q":"first"}`, arguments[0])
					require.Equal(t, `{"q":"second"}`, arguments[1])
				} else {
					require.Len(t, starts, 2)
					require.Len(t, stops, 2)
					require.Equal(t, `{"q":"first"}`, arguments[0])
					require.Equal(t, `{"q":"second"}`, arguments[1])
					s.assertPreviewOnly()
					calls, _, _, err := prepareExcelOutput(natives, excelTestCatalog(map[string]string{"lookup": "function"}), excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
					require.NoError(t, err)
					for _, value := range calls {
						_, cached := excelToolReplay.get(s.scope, value.(map[string]any)["call_id"].(string))
						require.False(t, cached)
					}
				}
			})
		}
	}
}

func TestExcelMessagesDeferredToolsPreserveTextOrder(t *testing.T) {
	s := newEarlyParityStreamWithOptions(t, excelTestCatalog(map[string]string{"lookup": "function"}), excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true, deferToolPreviews: true})
	text := func(id, value string) map[string]any {
		return map[string]any{"type": "message", "id": id, "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": value}}}
	}
	before, after := text("msg_before", "before tools"), text("msg_after", "after tools")
	first := excelTestDirectCall("lookup", "first", `{"q":"first"}`)
	second := excelTestDirectCall("lookup", "second", `{"q":"second"}`)
	s.gate(false, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": before}, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg_before", "delta": "before tools"}, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": before})
	state := apicompat.NewResponsesEventToAnthropicState()
	consumed := 0
	var parts []string
	toolStops := map[int]bool{}
	tools := map[int]bool{}
	consume := func() {
		for _, value := range s.events[consumed:] {
			var event apicompat.ResponsesStreamEvent
			require.NoError(t, decodeExcelRequestJSON(excelJSON(t, value), &event))
			for _, out := range apicompat.ResponsesEventToAnthropicEvents(&event, state) {
				if out.ContentBlock != nil && out.ContentBlock.Type == "tool_use" {
					tools[*out.Index] = true
					parts = append(parts, "tool")
				}
				if out.Delta != nil && out.Delta.Type == "text_delta" {
					parts = append(parts, out.Delta.Text)
				}
				if out.Delta != nil && out.Delta.Type == "input_json_delta" {
					require.False(t, toolStops[*out.Index])
				}
				if out.Type == "content_block_stop" && out.Index != nil && tools[*out.Index] {
					toolStops[*out.Index] = true
				}
			}
		}
		consumed = len(s.events)
	}
	consume()
	require.Equal(t, []string{"before tools"}, parts)
	for index, native := range []map[string]any{first, second} {
		s.gate(false, earlyParityStart(native, index+1), earlyParityDelta(native, index+1, native["arguments"].(string)), map[string]any{"type": "response.output_item.done", "output_index": index + 1, "item": native})
	}
	s.gate(false, map[string]any{"type": "response.output_item.added", "output_index": 3, "item": after}, map[string]any{"type": "response.output_text.delta", "output_index": 3, "item_id": "msg_after", "delta": "after tools"}, map[string]any{"type": "response.output_item.done", "output_index": 3, "item": after})
	consume()
	require.Equal(t, []string{"before tools", "tool", "tool", "after tools"}, parts, "complete members preserve public output order before terminal")
	require.NoError(t, s.finish(earlyParityCompleted(before, first, second, after)))
	consume()
	require.Equal(t, []string{"before tools", "tool", "tool", "after tools"}, parts, "already-published text must not replay at terminal")
	require.Len(t, toolStops, 2)
}

func TestExcelMessagesTerminalOnlyTextOrder(t *testing.T) {
	s := newEarlyParityStreamWithOptions(t, excelTestCatalog(map[string]string{"lookup": "function"}), excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true, deferToolPreviews: true})
	text := func(id, value string) map[string]any {
		return map[string]any{"type": "message", "id": id, "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": value}}}
	}
	first := excelTestDirectCall("lookup", "first", `{"q":"first"}`)
	second := excelTestDirectCall("lookup", "second", `{"q":"second"}`)
	created := map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_terminal_only", "status": "in_progress", "output": []any{}}}
	require.NoError(t, s.finish(created, earlyParityCompleted(text("before", "before tools"), first, second, text("after", "after tools"))))
	state := apicompat.NewResponsesEventToAnthropicState()
	var parts []string
	for _, value := range s.events {
		var event apicompat.ResponsesStreamEvent
		require.NoError(t, decodeExcelRequestJSON(excelJSON(t, value), &event))
		for _, out := range apicompat.ResponsesEventToAnthropicEvents(&event, state) {
			if out.ContentBlock != nil && out.ContentBlock.Type == "tool_use" {
				parts = append(parts, "tool")
			}
			if out.Delta != nil && out.Delta.Type == "text_delta" {
				parts = append(parts, out.Delta.Text)
			}
		}
	}
	require.Equal(t, []string{"before tools", "tool", "tool", "after tools"}, parts)
}

func TestExcelEarlyParityRootAndNamespacedPlanIdentity(t *testing.T) {
	_, catalog, err := excelTestToolInstructions(ExcelToolProtocolJSON, []any{map[string]any{"type": "function", "name": "update_plan"}, map[string]any{"type": "namespace", "name": "ns", "tools": []any{map[string]any{"type": "function", "name": "update_plan"}}}})
	require.NoError(t, err)
	s := newEarlyParityStream(t, true, catalog)
	root := map[string]any{"type": "function_call", "name": "update_plan", "id": "fc_root", "call_id": "call_root", "status": "completed", "arguments": `{"summary":"work","plan":[{"description":"work","status":"doing"}]}`}
	ns := map[string]any{"type": "function_call", "name": "update_plan", "namespace": "ns", "id": "fc_ns", "call_id": "call_ns", "status": "completed", "arguments": `{ "summary":"ordinary", "plan":[{"description":"x","status":"doing"}] }`}
	s.gate(true, earlyParityStart(root, 0), earlyParityStart(ns, 1), earlyParityDelta(ns, 1, ns["arguments"].(string)), earlyParityDelta(root, 0, root["arguments"].(string)))
	starts := s.starts()
	require.Len(t, starts, 2)
	require.Equal(t, root["call_id"], starts[0]["call_id"])
	require.Equal(t, "call_ns", starts[1]["call_id"])
	require.Equal(t, "fc_ns", starts[1]["id"])
	require.Equal(t, ns["arguments"], s.preview(1))
	expected, _, _, err := prepareExcelOutput([]any{root, ns}, catalog, excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true})
	require.NoError(t, err)
	require.NoError(t, s.finish(earlyParityCompleted(root, ns)))
	s.assertCompleted(expected[0].(map[string]any)["arguments"].(string), ns["arguments"].(string))
	terminal := s.events[len(s.events)-1]["response"].(map[string]any)["output"].([]any)
	for i, value := range terminal {
		call, want := value.(map[string]any), expected[i].(map[string]any)
		for _, key := range []string{"id", "call_id", "name", "namespace", "type"} {
			require.Equal(t, want[key], call[key])
		}
	}
}

func TestExcelEarlyParityNameClosureAndRawArguments(t *testing.T) {
	s := newEarlyParityStream(t, false)
	argument := `{ "q" : "你好\n\"quoted", "decimal":1.0, "exponent":1e+02 }`
	parts := []string{
		`{"summary":"OUTER_PRIVATE","code":"` + earlyParityEncoded(t, `{"name":"look`),
		earlyParityEncoded(t, `up"`),
		earlyParityEncoded(t, `,"arguments":`+argument[:strings.Index(argument, "quoted")]),
		earlyParityEncoded(t, argument[strings.Index(argument, "quoted"):]+`}`) + `","extended_summary":"Client tool arguments","destructive":false,"references":[]}`,
	}
	native := earlyParityNative(strings.Join(parts, ""))
	s.gate(false, earlyParityStart(native, 0), earlyParityDelta(native, 0, parts[0]))
	require.Empty(t, s.starts(), "catalog name token has not closed")
	s.gate(false, earlyParityDelta(native, 0, parts[1]))
	require.Len(t, s.starts(), 1, "closed catalog name should expose identity before arguments")
	require.Empty(t, s.preview(0))
	s.gate(true, earlyParityDelta(native, 0, parts[2]))
	require.Equal(t, argument[:strings.Index(argument, "quoted")], s.preview(0))
	s.gate(true, earlyParityDelta(native, 0, parts[3]))
	require.Equal(t, argument, s.preview(0))
	s.gate(false, map[string]any{"type": "response.function_call_arguments.done", "output_index": 0, "item_id": native["id"], "arguments": native["arguments"]}, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
	require.NoError(t, s.finish(earlyParityCompleted(native)))
	s.assertCompleted(argument)
}

func TestExcelChatMemberGateAndTerminalAccounting(t *testing.T) {
	for _, parallel := range []bool{false, true} {
		for _, ending := range []string{"completed", "failed", "missing_usage"} {
			t.Run(fmt.Sprintf("parallel=%t/%s", parallel, ending), func(t *testing.T) {
				s := newEarlyParityStream(t, parallel)
				native := excelTestDirectCall("lookup", "first", `{"q":"first"}`)
				second := excelTestDirectCall("lookup", "second", `{"q":"second"}`)
				output := []any{native}
				if parallel {
					output = append(output, second)
				}
				state := apicompat.NewResponsesEventToChatState()
				state.IncludeUsage = true
				consumed, finishes, usages := 0, 0, 0
				arguments, names, ids := map[int]string{}, map[int]string{}, map[int]string{}
				terminalReleased := false
				consume := func() {
					for _, raw := range s.events[consumed:] {
						var event apicompat.ResponsesStreamEvent
						require.NoError(t, decodeExcelRequestJSON(excelJSON(t, raw), &event))
						for _, chunk := range apicompat.ResponsesEventToChatChunks(&event, state) {
							if chunk.Usage != nil {
								require.True(t, terminalReleased, "Chat usage cannot precede terminal")
								usages++
							}
							for _, choice := range chunk.Choices {
								if choice.FinishReason != nil {
									require.True(t, terminalReleased, "Chat finish_reason belongs to the entire response")
									finishes++
								}
								for _, tool := range choice.Delta.ToolCalls {
									require.NotNil(t, tool.Index)
									index := *tool.Index
									if tool.ID != "" {
										ids[index] = tool.ID
									}
									if tool.Function.Name != "" {
										names[index] = tool.Function.Name
									}
									arguments[index] += tool.Function.Arguments
								}
							}
						}
					}
					consumed = len(s.events)
				}
				s.gate(true, map[string]any{"type": "response.created", "response": map[string]any{"id": "chat_member_gate", "status": "in_progress", "usage": excelMeasuredUsage()}}, earlyParityStart(native, 0), earlyParityDelta(native, 0, native["arguments"].(string)), map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
				consume()
				require.Equal(t, `{"q":"first"}`, arguments[0])
				require.Equal(t, "lookup", names[0])
				require.NotEmpty(t, ids[0])
				require.NotContains(t, arguments, 1, "B has not been released by the upstream gate")
				require.Zero(t, finishes)
				require.Zero(t, usages)
				memberDone := 0
				for _, event := range s.events {
					if event["type"] == "response.output_item.done" {
						memberDone++
					}
				}
				require.Equal(t, 1, memberDone, "Chat receives A after the adapter completes A, before terminal")
				terminal, _, measured, stateErr := s.body.state.snapshot()
				require.Empty(t, terminal)
				require.Empty(t, measured, "created usage must not become final accounting")
				require.NoError(t, stateErr)
				_, cached := excelToolReplay.get(s.scope, ids[0])
				require.False(t, cached, "early member completion does not commit replay")
				terminalReleased = true
				response := excelCompletedResponse(output)
				response["status"] = ending
				if ending == "missing_usage" {
					response["status"] = "completed"
					delete(response, "usage")
				}
				var err error
				if ending == "completed" {
					if parallel {
						s.gate(false, earlyParityStart(second, 1), earlyParityDelta(second, 1, second["arguments"].(string)), map[string]any{"type": "response.output_item.done", "output_index": 1, "item": second})
					}
					err = s.finish(map[string]any{"type": "response.completed", "response": response})
				} else {
					err = s.finish(map[string]any{"type": "response." + response["status"].(string), "response": response})
				}
				consume()
				if ending == "completed" {
					require.NoError(t, err)
					require.Equal(t, 1, finishes)
					require.Equal(t, 1, usages)
					if parallel {
						require.Equal(t, `{"q":"second"}`, arguments[1])
						s.assertCompleted(`{"q":"first"}`, `{"q":"second"}`)
					} else {
						s.assertCompleted(`{"q":"first"}`)
					}
				} else {
					if ending == "missing_usage" {
						require.ErrorContains(t, err, "missing valid usage")
						require.Zero(t, usages)
					}
					_, _, _, stateErr = s.body.state.snapshot()
					require.Error(t, stateErr)
					s.assertPreviewOnly()
					_, cached = excelToolReplay.get(s.scope, ids[0])
					require.False(t, cached)
				}
				require.Equal(t, `{"q":"first"}`, arguments[0], "terminal cannot replay A arguments")
			})
		}
	}
}

func TestExcelEarlyParityNativeArgumentsDoneNeedsItemDone(t *testing.T) {
	s := newEarlyParityStream(t, false)
	native := map[string]any{"type": "function_call", "name": "lookup", "id": "direct", "call_id": "direct_call", "status": "completed", "arguments": `{"q":"native"}`}
	s.gate(false, earlyParityStart(native, 0), earlyParityDelta(native, 0, native["arguments"].(string)), map[string]any{"type": "response.function_call_arguments.done", "output_index": 0, "item_id": "direct", "arguments": native["arguments"]})
	for _, event := range s.events {
		require.NotEqual(t, "response.function_call_arguments.done", event["type"])
	}
	s.gate(false, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native}, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
	done := 0
	for _, event := range s.events {
		if event["type"] == "response.output_item.done" {
			done++
		}
	}
	require.Equal(t, 1, done)
	require.NoError(t, s.finish(earlyParityCompleted(native)))
	s.assertCompleted(`{"q":"native"}`)
}

func TestExcelEarlyParityInvalidTailNeverCommits(t *testing.T) {
	for _, tc := range []struct {
		name, prefix, suffix string
	}{
		{"duplicate_key", `{"name":"lookup","arguments":{"q":"preview"}`, `,"arguments":{"q":"revised"}}`},
		{"trailing_value", `{"name":"lookup","arguments":{"q":"preview"}}`, ` true`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newEarlyParityStream(t, false)
			first := `{"summary":"Call client tool","code":"` + earlyParityEncoded(t, tc.prefix)
			last := earlyParityEncoded(t, tc.suffix) + `","extended_summary":"Client tool arguments","destructive":false,"references":[]}`
			native := earlyParityNative(first + last)
			s.gate(false, earlyParityStart(native, 0), earlyParityDelta(native, 0, first))
			require.Equal(t, `{"q":"preview"}`, s.preview(0))
			_ = s.finish(earlyParityDelta(native, 0, last), earlyParityCompleted(native))
			s.assertPreviewOnly()
			_, _, _, err := s.body.state.snapshot()
			require.Error(t, err)
			_, cached := excelToolReplay.get(s.scope, native["call_id"].(string))
			require.False(t, cached)
			require.NotContains(t, fmt.Sprint(s.events), "PRIVATE_UNKNOWN")
		})
	}
}

func TestExcelEarlyParityCancellationNeverCommits(t *testing.T) {
	s := newEarlyParityStream(t, false)
	inner := `{"name":"lookup","arguments":{"q":"preview"}}`
	first := `{"summary":"Call client tool","code":"` + earlyParityEncoded(t, inner)
	native := earlyParityNative(first)
	s.gate(false, earlyParityStart(native, 0), earlyParityDelta(native, 0, first))
	require.Equal(t, `{"q":"preview"}`, s.preview(0))
	require.NoError(t, s.w.CloseWithError(context.Canceled))
	require.Error(t, s.drain())
	s.assertPreviewOnly()
	_, cached := excelToolReplay.get(s.scope, native["call_id"].(string))
	require.False(t, cached)
}

func TestExcelJSONFailureKeepsCompletionAndReplayGated(t *testing.T) {
	for _, suffix := range []string{
		`,"arguments":{"q":"PRIVATE_UNKNOWN"}}`,
		`,"extra":true}`,
		`,"name":"unknown"}`,
		`} true`,
		``,
	} {
		t.Run(excelDigest(suffix)[:8], func(t *testing.T) {
			opts := excelToolOptions{Protocol: ExcelToolProtocolJSON, parallel: true, schemas: map[string]any{"lookup": map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}}}}
			opts = excelTestCompiledOptions(t, opts)
			s := newEarlyParityStreamWithOptions(t, excelTestCatalog(map[string]string{"lookup": "function", "patch": "custom"}), opts)
			first := `{"summary":"Call client tool","code":"` + earlyParityEncoded(t, `{"name":"lookup","arguments":{"q":"first"}`)
			last := earlyParityEncoded(t, suffix) + `","extended_summary":"Client tool arguments","destructive":false,"references":[]}`
			native := earlyParityNative(first + last)
			s.gate(false, earlyParityStart(native, 0), earlyParityDelta(native, 0, first))
			require.Equal(t, `{"q":"first"}`, s.preview(0))
			assertExcelInnerFailedPrefix(t, s.events, 0)
			require.Error(t, s.finish(earlyParityDelta(native, 0, last), earlyParityCompleted(native)))
			errors := 0
			for _, event := range s.events {
				if event["type"] == "response.failed" {
					errors++
					response := event["response"].(map[string]any)
					detail := response["error"].(map[string]any)
					require.Equal(t, "server_error", detail["type"])
					require.NotContains(t, detail, "reason")
					require.NotEmpty(t, detail["message"])
					if output, _ := response["output"].([]any); len(output) > 0 {
						require.Equal(t, false, response["retryable"])
					}
				}
				if item, ok := event["item"].(map[string]any); ok {
					_, cached := excelToolReplay.get(s.scope, item["call_id"].(string))
					require.False(t, cached)
				}
			}
			require.Equal(t, 1, errors)
			require.NotContains(t, fmt.Sprint(s.events), "PRIVATE_UNKNOWN")
		})
	}
	for _, ending := range []string{"failed", "incomplete"} {
		t.Run(ending, func(t *testing.T) {
			s := newEarlyParityStream(t, true)
			first := `{"summary":"Call client tool","code":"` + earlyParityEncoded(t, `{"name":"lookup","arguments":{"q":"first"}`)
			native := earlyParityNative(first)
			s.gate(false, earlyParityStart(native, 0), earlyParityDelta(native, 0, first))
			response := excelCompletedResponse([]any{native})
			response["status"] = ending
			require.NoError(t, s.finish(map[string]any{"type": "response." + ending, "response": response}))
			assertExcelInnerFailedPrefix(t, s.events, 0)
			_, cached := excelToolReplay.get(s.scope, s.starts()[0]["call_id"].(string))
			require.False(t, cached)
		})
	}
}

func TestExcelEarlyParityCustomRawUnicode(t *testing.T) {
	for _, namespace := range []string{"", "functions"} {
		for _, direct := range []bool{false, true} {
			t.Run(fmt.Sprintf("namespace=%s/direct_%t", namespace, direct), func(t *testing.T) {
				name := "patch"
				tools := []any{map[string]any{"type": "custom", "name": name}}
				if namespace != "" {
					name = "exec"
					tools = excelTestNamespaceTools(namespace, map[string]any{"type": "custom", "name": name})
				}
				_, catalog, err := excelCanonicalTools(tools)
				require.NoError(t, err)
				s := newEarlyParityStreamWithOptions(t, catalog, excelTestJSONOptions(t, map[string]any{"tools": tools}))
				parts := []string{"begin你好", "\nline", "😀\t\"quoted", "\"\\end"}
				want := []string{"begin你好", "begin你好\nline", "begin你好\nline😀\t\"quoted", "begin你好\nline😀\t\"quoted\"\\end"}
				var native map[string]any
				if direct {
					native = map[string]any{"type": "custom_tool_call", "name": name, "id": "custom_direct", "call_id": "custom_call", "status": "completed", "input": strings.Join(parts, "")}
					if namespace != "" {
						native["namespace"] = namespace
					}
				} else {
					key := excelQualifiedToolName(name, namespace)
					inner := []string{`{"name":` + string(excelJSON(t, key)) + `,"input":"begin你好`, `\nline\uD83D`, `\uDE00\t\"quoted`, `\"\\end"}`}
					for i, part := range inner {
						parts[i] = earlyParityEncoded(t, part)
					}
					parts[0] = `{"summary":"Call client tool","code":"` + parts[0]
					parts[len(parts)-1] += `","extended_summary":"Client tool arguments","destructive":false,"references":[]}`
					native = earlyParityNative(strings.Join(parts, ""))
				}
				for i, part := range parts {
					events := []map[string]any{earlyParityDelta(native, 0, part)}
					if i == 0 {
						events = append([]map[string]any{earlyParityStart(native, 0)}, events...)
					}
					s.gate(true, events...)
					require.Equal(t, want[i], s.preview(0))
					call := s.starts()[0]
					require.Equal(t, name, call["name"])
					if namespace == "" {
						require.NotContains(t, call, "namespace")
					} else {
						require.Equal(t, namespace, call["namespace"])
					}
					require.Equal(t, native["call_id"], call["call_id"])
					wantID := native["id"]
					if !direct {
						wantID = "ctc_" + native["call_id"].(string)
					}
					require.Equal(t, wantID, call["id"])
				}
				field, event := excelCallField(native)
				require.NoError(t, s.finish(map[string]any{"type": event + ".done", "output_index": 0, "item_id": native["id"], field: native[field]}, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native}, earlyParityCompleted(native)))
				s.assertCompleted(want[len(want)-1])
			})
		}
	}
}

func TestExcelEarlyParityNamespacedBareNative(t *testing.T) {
	for _, kind := range []string{"function", "custom"} {
		for _, terminalOnly := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/terminal_only=%t", kind, terminalOnly), func(t *testing.T) {
				tools := excelTestNamespaceTools("functions", map[string]any{"type": kind, "name": "exec"})
				_, catalog, err := excelCanonicalTools(tools)
				require.NoError(t, err)
				opts := excelTestJSONOptions(t, map[string]any{"input": []any{map[string]any{"type": "additional_tools", "tools": tools}}})
				s := newEarlyParityStreamWithOptions(t, catalog, opts)
				parts := []string{`{"large":900719925474`, `0993,"unicode":"合成\\n"}`}
				field, callType := "arguments", "function_call"
				if kind == "custom" {
					parts, field, callType = []string{"synthetic\n合成", "\\n9007199254740993"}, "input", "custom_tool_call"
				}
				native := map[string]any{"type": callType, "name": "exec", "id": "native_item", "call_id": "native_call", "status": "completed", field: strings.Join(parts, "")}
				for _, phase := range []string{"created", "in_progress"} {
					s.gate(false, map[string]any{"type": "response." + phase, "response": map[string]any{"id": "interim", "status": "in_progress", "output": []any{native}, "tools": []any{"internal"}}})
					require.Empty(t, s.starts())
				}
				if !terminalOnly {
					s.gate(true, earlyParityStart(native, 0), earlyParityDelta(native, 0, parts[0]))
					require.Equal(t, parts[0], s.preview(0))
					require.Equal(t, "exec", s.starts()[0]["name"])
					if kind == "custom" {
						require.NotContains(t, s.starts()[0], "namespace")
					} else {
						require.Equal(t, "functions", s.starts()[0]["namespace"])
						require.Equal(t, "functions.exec", excelCallQualifiedName(s.starts()[0]))
					}
					s.gate(true, earlyParityDelta(native, 0, parts[1]))
					require.Equal(t, strings.Join(parts, ""), s.preview(0))
				}
				var completion []map[string]any
				if kind == "custom" && !terminalOnly {
					completion = append(completion, map[string]any{"type": "response.custom_tool_call_input.done", "output_index": 0, "item_id": native["id"], "input": native["input"]}, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native})
				}
				completion = append(completion, earlyParityCompleted(native))
				require.NoError(t, s.finish(completion...))
				s.assertCompleted(strings.Join(parts, ""))
				require.Equal(t, "exec", s.starts()[0]["name"])
				if kind == "custom" {
					require.NotContains(t, s.starts()[0], "namespace")
				} else {
					require.Equal(t, "functions", s.starts()[0]["namespace"])
				}
				cached, ok := excelToolReplay.get(s.scope, "native_call")
				require.True(t, ok)
				require.Equal(t, native, cached["native"])
			})
		}
	}
}

func TestExcelNativeCustomPhasesPublishBeforeTerminal(t *testing.T) {
	for _, repairEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("repair=%t", repairEnabled), func(t *testing.T) {
			tools := append(excelTestNamespaceTools("functions", map[string]any{"type": "custom", "name": "exec"}), map[string]any{"type": "function", "name": "lookup"})
			_, catalog, err := excelCanonicalTools(tools)
			require.NoError(t, err)
			opts := excelTestJSONOptions(t, map[string]any{"tools": tools, "parallel_tool_calls": true})
			if repairEnabled {
				settings := defaultOpenAIExcelSettings()
				settings.ProtocolRepairEnabled = true
				opts.runtime = &excelStreamRuntime{settings: settings}
			}
			s := newEarlyParityStreamWithOptions(t, catalog, opts)
			native := map[string]any{"type": "custom_tool_call", "name": "functions.exec", "namespace": "functions", "id": "native_custom", "call_id": "native_custom_call", "input": "合成\r\nopaque", "status": "completed", "arguments": nil, "extension": map[string]any{"keep": true}}
			phases := []map[string]any{
				earlyParityStart(native, 0),
				{"type": "response.custom_tool_call_input.delta", "output_index": 0, "item_id": native["id"], "delta": "", "extension": "empty"},
				{"type": "response.custom_tool_call_input.delta", "output_index": 0, "item_id": native["id"], "delta": native["input"], "extension": "opaque"},
				{"type": "response.custom_tool_call_input.done", "output_index": 0, "item_id": native["id"], "input": native["input"], "extension": nil},
				{"type": "response.output_item.done", "output_index": 0, "item": native, "extension": "closed"},
			}
			for _, phase := range phases {
				phase["sequence_number"] = 900
				written := s.write(excelFrame(t, phase), false)
				deadline := time.NewTimer(earlyParityDeadline)
				found := false
				for !found {
					select {
					case frame, ok := <-s.frames:
						require.True(t, ok)
						require.NoError(t, frame.err)
						got := s.observe(frame)
						if got["type"] == phase["type"] {
							delete(got, "sequence_number")
							want := cloneExcelObject(phase)
							delete(want, "sequence_number")
							require.True(t, excelJSONEqual(want, got), "native phase changed: want=%v got=%v", want, got)
							found = true
						}
					case <-deadline.C:
						t.Fatal("native phase was withheld until terminal")
					}
				}
				deadline.Stop()
				require.NoError(t, <-written)
				_, cached := excelToolReplay.get(s.scope, "native_custom_call")
				require.False(t, cached)
			}
			wrapped := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "mixed"}})
			require.NoError(t, s.finish(earlyParityCompleted(native, wrapped)))
			s.assertCompleted(native["input"].(string), `{"q":"mixed"}`)
		})
	}
}

func TestExcelEarlyParityDerivesMissingNativeItemIdentity(t *testing.T) {
	for _, id := range []any{nil, "", false, []any{"opaque"}, map[string]any{"opaque": true}} {
		t.Run(fmt.Sprintf("%T", id), func(t *testing.T) {
			native := excelNativeCall(t, map[string]any{"name": "lookup", "arguments": map[string]any{"q": "stable"}})
			native["id"] = id
			s := newEarlyParityStream(t, true)
			s.gate(false, earlyParityStart(native, 0), earlyParityDelta(native, 0, native["arguments"].(string)))
			require.Len(t, s.starts(), 1)
			require.Equal(t, excelClientItemID(native, false), s.starts()[0]["id"])
			require.Equal(t, native["call_id"], s.starts()[0]["call_id"])
			require.Equal(t, id, native["id"], "client identity must not mutate the upstream snapshot")
			require.NoError(t, s.finish(map[string]any{"type": "response.function_call_arguments.done", "output_index": 0, "item_id": native["id"], "arguments": native["arguments"]}, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": native}, earlyParityCompleted(native)))
			s.assertCompleted(`{"q":"stable"}`)
		})
	}
}
