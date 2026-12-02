package apicompat

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func assertThinkingRoundTrip(t *testing.T, outputs []ResponsesOutput, want []AnthropicContentBlock) {
	t.Helper()
	if len(outputs) != len(want) {
		t.Fatalf("output count = %d, want %d", len(outputs), len(want))
	}
	var roundTrip []ResponsesOutput
	var expected []AnthropicContentBlock
	for i, block := range want {
		outputType := map[string]string{"text": "message", "thinking": "reasoning", "redacted_thinking": "reasoning", "tool_use": "function_call"}[block.Type]
		if outputs[i].Type != outputType {
			t.Fatalf("output %d type = %q, want %q", i, outputs[i].Type, outputType)
		}
		if block.Type == "tool_use" {
			if outputs[i].Arguments != string(block.Input) || outputs[i].Name != block.Name {
				t.Fatalf("tool output changed: %#v", outputs[i])
			}
			continue // Request-side pairing removes unanswered tool calls.
		}
		roundTrip = append(roundTrip, outputs[i])
		expected = append(expected, block)
	}
	input, err := json.Marshal(roundTrip)
	if err != nil {
		t.Fatal(err)
	}
	_, messages, err := convertResponsesInputToAnthropic("", input, true)
	if err != nil {
		t.Fatal(err)
	}
	var got []AnthropicContentBlock
	for _, message := range messages {
		var blocks []AnthropicContentBlock
		if err := json.Unmarshal(message.Content, &blocks); err != nil {
			t.Fatal(err)
		}
		got = append(got, blocks...)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("round trip blocks = %#v, want %#v", got, expected)
	}
}

func TestAnthropicToResponses_Opus55ThinkingEnvelopeRoundTrip(t *testing.T) {
	blocks := []AnthropicContentBlock{
		{Type: "text", Text: "before"},
		{Type: "thinking", Thinking: "  original\n思考  ", Signature: "signed"},
		{Type: "text", Text: "between"},
		{Type: "thinking", Signature: "empty-signed"},
		{Type: "redacted_thinking", Data: "opaque-redacted"},
		{Type: "tool_use", ID: "toolu_1", Name: "lookup", Input: json.RawMessage(`{}`)},
		{Type: "text", Text: "after"},
	}
	out := AnthropicToResponsesResponse(&AnthropicResponse{Model: "claude-opus-5-5", Content: blocks})
	if len(out.Output) != len(blocks) {
		t.Fatalf("outputs = %d, want %d", len(out.Output), len(blocks))
	}
	for _, i := range []int{1, 3, 4} {
		if !strings.HasPrefix(out.Output[i].EncryptedContent, anthropicThinkingEnvelopePrefix) {
			t.Fatalf("output %d missing envelope", i)
		}
	}
	assertThinkingRoundTrip(t, out.Output, blocks)
	ordered := AnthropicToResponsesResponseWithOptions(&AnthropicResponse{Model: "claude-opus-5-5", Content: blocks}, AnthropicToResponsesResponseOptions{PreserveContentOrder: true})
	assertThinkingRoundTrip(t, ordered.Output, blocks)
}

func TestAnthropicEventToResponses_Opus55ThinkingEnvelopeRoundTrip(t *testing.T) {
	for _, enabledByMapping := range []bool{false, true} {
		t.Run(map[bool]string{false: "upstream-model", true: "mapped-model"}[enabledByMapping], func(t *testing.T) {
			state := NewAnthropicEventToResponsesState()
			state.Model = "client-alias"
			state.PreserveThinkingSignatures = enabledByMapping
			model := "claude-opus-5-5"
			if enabledByMapping {
				model = "upstream-alias"
			}
			var done []ResponsesOutput
			var final *ResponsesResponse
			feed := func(evt AnthropicStreamEvent) {
				for _, out := range AnthropicEventToResponsesEvents(&evt, state) {
					if out.Type == "response.output_item.done" {
						done = append(done, *out.Item)
					}
					if out.Type == "response.completed" {
						final = out.Response
					}
					if strings.Contains(out.Delta, "signature-") {
						t.Fatalf("signature exposed as visible delta: %q", out.Delta)
					}
				}
			}
			feed(AnthropicStreamEvent{Type: "message_start", Message: &AnthropicResponse{Model: model}})
			want := []AnthropicContentBlock{
				{Type: "text", Text: "before"},
				{Type: "thinking", Thinking: "initial plus delta", Signature: "signature-start-part1-part2"},
				{Type: "text", Text: "between"},
				{Type: "redacted_thinking", Data: "redacted-data"},
				{Type: "thinking", Signature: "signature-empty"},
				{Type: "thinking", Thinking: "last", Signature: "signature-last"},
				{Type: "tool_use", ID: "toolu_1", Name: "lookup", Input: json.RawMessage(`{}`)},
				{Type: "text", Text: "after"},
			}
			for i, block := range want {
				start := block
				if block.Type == "text" {
					start.Text = ""
				}
				if i == 1 {
					start.Thinking = "initial"
					start.Signature = "signature-start"
				}
				feed(AnthropicStreamEvent{Type: "content_block_start", Index: &i, ContentBlock: &start})
				if block.Type == "text" {
					feed(AnthropicStreamEvent{Type: "content_block_delta", Index: &i, Delta: &AnthropicDelta{Type: "text_delta", Text: block.Text}})
				}
				if i == 1 {
					feed(AnthropicStreamEvent{Type: "content_block_delta", Index: &i, Delta: &AnthropicDelta{Type: "thinking_delta", Thinking: " plus delta"}})
					for _, signature := range []string{"-part1", "-part2"} {
						feed(AnthropicStreamEvent{Type: "content_block_delta", Index: &i, Delta: &AnthropicDelta{Type: "signature_delta", Signature: signature}})
					}
				}
				feed(AnthropicStreamEvent{Type: "content_block_stop", Index: &i})
			}
			feed(AnthropicStreamEvent{Type: "message_stop"})
			if final == nil || final.Model != "client-alias" || !reflect.DeepEqual(done, final.Output) {
				t.Fatalf("done and completed output/model mismatch: %#v", final)
			}
			assertThinkingRoundTrip(t, final.Output, want)
			if !reflect.DeepEqual(state.CurrentThinking, AnthropicContentBlock{}) {
				t.Fatal("thinking state not cleared")
			}
		})
	}
}

func TestAnthropicThinkingEnvelope_InvalidInput(t *testing.T) {
	for _, payload := range []string{"%%%", base64.RawStdEncoding.EncodeToString([]byte(`{`)), base64.RawStdEncoding.EncodeToString([]byte(`{"type":"thinking"}`)), base64.RawStdEncoding.EncodeToString([]byte(`{"type":"redacted_thinking"}`)), base64.RawStdEncoding.EncodeToString([]byte(`{"type":"text","signature":"sig"}`))} {
		input, _ := json.Marshal([]ResponsesOutput{{Type: "reasoning", EncryptedContent: anthropicThinkingEnvelopePrefix + payload}})
		if _, _, err := convertResponsesInputToAnthropic("", input, true); err == nil {
			t.Errorf("accepted invalid envelope %q", payload)
		}
		if _, _, err := convertResponsesInputToAnthropic("", input, false); err != nil {
			t.Errorf("non-Opus input should ignore envelopes: %v", err)
		}
	}
}

func TestAnthropicToResponses_NonOpusThinkingAggregation(t *testing.T) {
	blocks := []AnthropicContentBlock{{Type: "text", Text: "first"}, {Type: "thinking", Thinking: "summary", Signature: "secret"}, {Type: "redacted_thinking", Data: "hidden"}, {Type: "text", Text: "last"}}
	resp := &AnthropicResponse{ID: "msg_default", Model: "claude-sonnet-4-5", Content: blocks}
	out := AnthropicToResponsesResponse(resp)
	if len(out.Output) != 2 || out.Output[0].Type != "reasoning" || out.Output[0].EncryptedContent != "" || len(out.Output[1].Content) != 2 {
		t.Fatalf("non-Opus aggregation changed: %#v", out.Output)
	}
	if out.Output[1].Content[0].Text != "first" || out.Output[1].Content[1].Text != "last" {
		t.Fatalf("non-Opus text parts changed: %#v", out.Output[1].Content)
	}
	zeroOptions := AnthropicToResponsesResponseWithOptions(resp, AnthropicToResponsesResponseOptions{})
	zeroOptions.CreatedAt = out.CreatedAt
	if len(zeroOptions.Output) != len(out.Output) {
		t.Fatalf("zero options output count = %d, want %d", len(zeroOptions.Output), len(out.Output))
	}
	for i := range zeroOptions.Output {
		zeroOptions.Output[i].ID = out.Output[i].ID
	}
	if !reflect.DeepEqual(zeroOptions, out) {
		t.Fatalf("zero options response = %#v, want %#v", zeroOptions, out)
	}
	state := NewAnthropicEventToResponsesState()
	AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "message_start", Message: &AnthropicResponse{Model: "claude-sonnet-4-5"}}, state)
	AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &AnthropicContentBlock{Type: "thinking"}}, state)
	AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "content_block_delta", Delta: &AnthropicDelta{Type: "thinking_delta", Thinking: "summary"}}, state)
	AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "content_block_delta", Delta: &AnthropicDelta{Type: "signature_delta", Signature: "secret"}}, state)
	AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "content_block_stop"}, state)
	if len(state.Outputs) != 1 || state.Outputs[0].EncryptedContent != "" || state.Outputs[0].Summary[0].Text != "summary" {
		t.Fatalf("non-Opus stream changed: %#v", state.Outputs)
	}
}

// TestAnthropicEventToResponses_TextEmitsContentPart pins that a message text
// stream emits response.content_part.added, and that it precedes the first
// output_text.delta for that part.
//
// Why: the OpenAI SDK's accumulating stream helper (client.responses.stream)
// only appends a content part to the message item when it sees
// content_part.added. The item is added with content: [], so a missing event
// makes the following output_text.delta index output.content[content_index] and
// raise IndexError. Raw event iteration does not accumulate, so a regression
// here is easy to miss.
func TestAnthropicEventToResponses_TextEmitsContentPart(t *testing.T) {
	state := NewAnthropicEventToResponsesState()
	state.Model = "claude-sonnet-4-5"

	var types []string
	feed := func(evt *AnthropicStreamEvent) {
		for _, out := range AnthropicEventToResponsesEvents(evt, state) {
			types = append(types, out.Type)
		}
	}

	idx := 0
	feed(&AnthropicStreamEvent{Type: "message_start", Message: &AnthropicResponse{ID: "msg_1", Model: "claude-sonnet-4-5"}})
	feed(&AnthropicStreamEvent{Type: "content_block_start", Index: &idx, ContentBlock: &AnthropicContentBlock{Type: "text"}})
	feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &idx, Delta: &AnthropicDelta{Type: "text_delta", Text: "Hel"}})
	feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &idx, Delta: &AnthropicDelta{Type: "text_delta", Text: "lo"}})
	feed(&AnthropicStreamEvent{Type: "content_block_stop", Index: &idx})
	feed(&AnthropicStreamEvent{Type: "message_stop"})

	posOf := func(target string) int {
		for i, ty := range types {
			if ty == target {
				return i
			}
		}
		return -1
	}

	partAdded := posOf("response.content_part.added")
	firstDelta := posOf("response.output_text.delta")

	if partAdded < 0 {
		t.Fatalf("response.content_part.added was not emitted; got %v", types)
	}
	if firstDelta < 0 {
		t.Fatalf("response.output_text.delta was not emitted; got %v", types)
	}
	if partAdded > firstDelta {
		t.Errorf("content_part.added must precede the first output_text.delta; got %v", types)
	}
	if posOf("response.content_part.done") < 0 {
		t.Errorf("response.content_part.done was not emitted; got %v", types)
	}
}

// TestAnthropicEventToResponses_DoneEventsCarryFullText pins that done events
// carry the part's full text (deltas carry increments only).
func TestAnthropicEventToResponses_DoneEventsCarryFullText(t *testing.T) {
	state := NewAnthropicEventToResponsesState()
	state.Model = "claude-sonnet-4-5"

	var events []ResponsesStreamEvent
	feed := func(evt *AnthropicStreamEvent) {
		events = append(events, AnthropicEventToResponsesEvents(evt, state)...)
	}

	idx := 0
	feed(&AnthropicStreamEvent{Type: "message_start", Message: &AnthropicResponse{ID: "msg_1"}})
	feed(&AnthropicStreamEvent{Type: "content_block_start", Index: &idx, ContentBlock: &AnthropicContentBlock{Type: "text"}})
	feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &idx, Delta: &AnthropicDelta{Type: "text_delta", Text: "Hello "}})
	feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &idx, Delta: &AnthropicDelta{Type: "text_delta", Text: "world"}})
	feed(&AnthropicStreamEvent{Type: "content_block_stop", Index: &idx})

	const want = "Hello world"
	var sawTextDone, sawPartDone bool
	for _, e := range events {
		switch e.Type {
		case "response.output_text.done":
			sawTextDone = true
			if e.Text != want {
				t.Errorf("output_text.done text = %q, want %q", e.Text, want)
			}
		case "response.content_part.done":
			sawPartDone = true
			if e.Part == nil || e.Part.Text != want {
				t.Errorf("content_part.done part = %+v, want text %q", e.Part, want)
			}
		}
	}
	if !sawTextDone || !sawPartDone {
		t.Errorf("missing done events: output_text.done=%v content_part.done=%v", sawTextDone, sawPartDone)
	}
}

// TestAnthropicEventToResponses_CompletedCarriesOutput pins that
// response.completed carries the full output list. The SDK's
// get_final_response() and tracing integrations parse the terminal event's
// response directly; an empty output leaves them with nothing (the text still
// renders from deltas, which is why this is invisible when only watching the
// stream).
func TestAnthropicEventToResponses_CompletedCarriesOutput(t *testing.T) {
	state := NewAnthropicEventToResponsesState()
	state.Model = "claude-sonnet-4-5"

	var events []ResponsesStreamEvent
	feed := func(evt *AnthropicStreamEvent) {
		events = append(events, AnthropicEventToResponsesEvents(evt, state)...)
	}

	idx := 0
	feed(&AnthropicStreamEvent{Type: "message_start", Message: &AnthropicResponse{ID: "msg_1"}})
	feed(&AnthropicStreamEvent{Type: "content_block_start", Index: &idx, ContentBlock: &AnthropicContentBlock{Type: "text"}})
	feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &idx, Delta: &AnthropicDelta{Type: "text_delta", Text: "4826"}})
	feed(&AnthropicStreamEvent{Type: "content_block_stop", Index: &idx})
	feed(&AnthropicStreamEvent{Type: "message_stop"})

	var completed *ResponsesStreamEvent
	for i := range events {
		if events[i].Type == "response.completed" {
			completed = &events[i]
		}
	}
	if completed == nil || completed.Response == nil {
		t.Fatalf("response.completed was not emitted")
	}
	if len(completed.Response.Output) == 0 {
		t.Fatalf("response.completed carries an empty output; clients would see no result")
	}
	msg := completed.Response.Output[0]
	if msg.Type != "message" || len(msg.Content) == 0 {
		t.Fatalf("output[0] = %+v, want a message with content", msg)
	}
	if msg.Content[0].Text != "4826" {
		t.Errorf("output[0].content[0].text = %q, want %q", msg.Content[0].Text, "4826")
	}
}

// TestAnthropicEventToResponses_ToolCallCompletedCarriesArguments pins that a
// function call's accumulated arguments survive into output_item.done and
// response.completed.
func TestAnthropicEventToResponses_ToolCallCompletedCarriesArguments(t *testing.T) {
	state := NewAnthropicEventToResponsesState()
	state.Model = "claude-sonnet-4-5"

	var events []ResponsesStreamEvent
	feed := func(evt *AnthropicStreamEvent) {
		events = append(events, AnthropicEventToResponsesEvents(evt, state)...)
	}

	idx := 0
	feed(&AnthropicStreamEvent{Type: "message_start", Message: &AnthropicResponse{ID: "msg_1"}})
	feed(&AnthropicStreamEvent{Type: "content_block_start", Index: &idx, ContentBlock: &AnthropicContentBlock{
		Type: "tool_use", ID: "toolu_1", Name: "get_weather",
	}})
	feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &idx, Delta: &AnthropicDelta{
		Type: "input_json_delta", PartialJSON: `{"city":`,
	}})
	feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &idx, Delta: &AnthropicDelta{
		Type: "input_json_delta", PartialJSON: `"SH"}`,
	}})
	feed(&AnthropicStreamEvent{Type: "content_block_stop", Index: &idx})
	feed(&AnthropicStreamEvent{Type: "message_stop"})

	var completed *ResponsesStreamEvent
	for i := range events {
		if events[i].Type == "response.completed" {
			completed = &events[i]
		}
	}
	if completed == nil || completed.Response == nil || len(completed.Response.Output) == 0 {
		t.Fatalf("response.completed carries no output")
	}
	fc := completed.Response.Output[0]
	if fc.Type != "function_call" {
		t.Fatalf("output[0].type = %q, want function_call", fc.Type)
	}
	if fc.Arguments != `{"city":"SH"}` {
		t.Errorf("arguments = %q, want %q", fc.Arguments, `{"city":"SH"}`)
	}
	if fc.Name != "get_weather" {
		t.Errorf("name = %q, want get_weather", fc.Name)
	}
}

// TestAnthropicEventToResponses_ThinkingAfterTextKeepsMessageOutput pins that a
// thinking block arriving after a text block closes the open message item
// instead of silently replacing it.
//
// Why: a message item is deliberately left open when its text block stops
// (more text blocks may follow in the same item). content_block_start therefore
// has to close whatever is open before starting a new item — tool_use already
// did, thinking did not, so it overwrote CurrentItemType/CurrentItemID and the
// accumulated CurrentContent never reached state.Outputs. response.completed
// then carried only the reasoning item and the client saw a successful response
// with no assistant text. Interleaved thinking (anthropic-beta
// interleaved-thinking-2025-05-14, forwarded by this gateway) produces exactly
// this text → thinking ordering.
func TestAnthropicEventToResponses_ThinkingAfterTextKeepsMessageOutput(t *testing.T) {
	state := NewAnthropicEventToResponsesState()
	state.Model = "claude-sonnet-4-5"

	var events []ResponsesStreamEvent
	feed := func(evt *AnthropicStreamEvent) {
		events = append(events, AnthropicEventToResponsesEvents(evt, state)...)
	}

	i0, i1 := 0, 1
	feed(&AnthropicStreamEvent{Type: "message_start", Message: &AnthropicResponse{ID: "msg_1"}})
	feed(&AnthropicStreamEvent{Type: "content_block_start", Index: &i0, ContentBlock: &AnthropicContentBlock{Type: "text"}})
	feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &i0, Delta: &AnthropicDelta{Type: "text_delta", Text: "answer"}})
	feed(&AnthropicStreamEvent{Type: "content_block_stop", Index: &i0})
	feed(&AnthropicStreamEvent{Type: "content_block_start", Index: &i1, ContentBlock: &AnthropicContentBlock{Type: "thinking"}})
	feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &i1, Delta: &AnthropicDelta{Type: "thinking_delta", Thinking: "hmm"}})
	feed(&AnthropicStreamEvent{Type: "content_block_stop", Index: &i1})
	feed(&AnthropicStreamEvent{Type: "message_stop"})

	var completed *ResponsesStreamEvent
	for i := range events {
		if events[i].Type == "response.completed" {
			completed = &events[i]
		}
	}
	if completed == nil || completed.Response == nil {
		t.Fatalf("response.completed was not emitted")
	}
	outputs := completed.Response.Output
	if len(outputs) != 2 {
		t.Fatalf("response.completed carries %d output items, want 2 (message + reasoning): %+v", len(outputs), outputs)
	}
	if outputs[0].Type != "message" {
		t.Fatalf("output[0].type = %q, want message", outputs[0].Type)
	}
	if len(outputs[0].Content) != 1 || outputs[0].Content[0].Text != "answer" {
		t.Errorf("assistant text lost: output[0].content = %+v", outputs[0].Content)
	}
	if outputs[1].Type != "reasoning" {
		t.Errorf("output[1].type = %q, want reasoning", outputs[1].Type)
	}

	// The two items must also occupy distinct output_index values; sharing one
	// index is how the reasoning item used to land on top of the message item.
	var addedIndexes []int
	for _, evt := range events {
		if evt.Type == "response.output_item.added" {
			addedIndexes = append(addedIndexes, evt.OutputIndex)
		}
	}
	if len(addedIndexes) != 2 || addedIndexes[0] == addedIndexes[1] {
		t.Errorf("output_item.added indexes = %v, want two distinct values", addedIndexes)
	}
}

// TestAnthropicEventToResponses_MultipleTextBlocksAdvanceContentIndex pins that
// each text block within one message item gets its own content_index.
//
// Why: content_index was assigned when the item opened and never advanced, so a
// second text block re-emitted content_part.added at index 0. The OpenAI SDK's
// accumulating stream helper writes parts at output.content[content_index], so
// the second part overwrote the first and the earlier text disappeared from the
// accumulated response.
func TestAnthropicEventToResponses_MultipleTextBlocksAdvanceContentIndex(t *testing.T) {
	state := NewAnthropicEventToResponsesState()
	state.Model = "claude-sonnet-4-5"

	var events []ResponsesStreamEvent
	feed := func(evt *AnthropicStreamEvent) {
		events = append(events, AnthropicEventToResponsesEvents(evt, state)...)
	}

	i0, i1 := 0, 1
	feed(&AnthropicStreamEvent{Type: "message_start", Message: &AnthropicResponse{ID: "msg_1"}})
	feed(&AnthropicStreamEvent{Type: "content_block_start", Index: &i0, ContentBlock: &AnthropicContentBlock{Type: "text"}})
	feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &i0, Delta: &AnthropicDelta{Type: "text_delta", Text: "first"}})
	feed(&AnthropicStreamEvent{Type: "content_block_stop", Index: &i0})
	feed(&AnthropicStreamEvent{Type: "content_block_start", Index: &i1, ContentBlock: &AnthropicContentBlock{Type: "text"}})
	feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &i1, Delta: &AnthropicDelta{Type: "text_delta", Text: "second"}})
	feed(&AnthropicStreamEvent{Type: "content_block_stop", Index: &i1})
	feed(&AnthropicStreamEvent{Type: "message_stop"})

	var partAdded []int
	for _, evt := range events {
		if evt.Type == "response.content_part.added" {
			partAdded = append(partAdded, evt.ContentIndex)
		}
	}
	if len(partAdded) != 2 {
		t.Fatalf("content_part.added emitted %d times, want 2", len(partAdded))
	}
	if partAdded[0] != 0 || partAdded[1] != 1 {
		t.Errorf("content_part.added indexes = %v, want [0 1]", partAdded)
	}

	// Every delta/done for a part must carry that part's index, otherwise the
	// SDK appends the text to the wrong slot.
	byIndex := map[int]string{}
	for _, evt := range events {
		if evt.Type == "response.output_text.delta" {
			byIndex[evt.ContentIndex] += evt.Delta
		}
	}
	if byIndex[0] != "first" || byIndex[1] != "second" {
		t.Errorf("output_text.delta grouped by content_index = %v, want {0:first 1:second}", byIndex)
	}
}

// TestAnthropicEventToResponses_ItemLifecycleIsBalanced is the invariant behind
// both regressions above: the converter must never leave an item that was
// announced with response.output_item.added without a matching
// response.output_item.done, and the terminal event must carry one output entry
// per announced item. Any future block type that forgets to close the open item
// breaks this, whatever the symptom looks like.
func TestAnthropicEventToResponses_ItemLifecycleIsBalanced(t *testing.T) {
	for _, tc := range []struct {
		name   string
		blocks []*AnthropicContentBlock
	}{
		{"text then thinking", []*AnthropicContentBlock{{Type: "text"}, {Type: "thinking"}}},
		{"thinking then text", []*AnthropicContentBlock{{Type: "thinking"}, {Type: "text"}}},
		{"text then tool_use", []*AnthropicContentBlock{{Type: "text"}, {Type: "tool_use", ID: "toolu_1", Name: "t"}}},
		{"text thinking text", []*AnthropicContentBlock{{Type: "text"}, {Type: "thinking"}, {Type: "text"}}},
		{"thinking text tool_use", []*AnthropicContentBlock{{Type: "thinking"}, {Type: "text"}, {Type: "tool_use", ID: "toolu_2", Name: "t"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := NewAnthropicEventToResponsesState()
			state.Model = "claude-sonnet-4-5"

			var events []ResponsesStreamEvent
			feed := func(evt *AnthropicStreamEvent) {
				events = append(events, AnthropicEventToResponsesEvents(evt, state)...)
			}

			feed(&AnthropicStreamEvent{Type: "message_start", Message: &AnthropicResponse{ID: "msg_1"}})
			for i, block := range tc.blocks {
				idx := i
				feed(&AnthropicStreamEvent{Type: "content_block_start", Index: &idx, ContentBlock: block})
				switch block.Type {
				case "text":
					feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &idx, Delta: &AnthropicDelta{Type: "text_delta", Text: "t"}})
				case "thinking":
					feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &idx, Delta: &AnthropicDelta{Type: "thinking_delta", Thinking: "r"}})
				case "tool_use":
					feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &idx, Delta: &AnthropicDelta{Type: "input_json_delta", PartialJSON: "{}"}})
				}
				feed(&AnthropicStreamEvent{Type: "content_block_stop", Index: &idx})
			}
			feed(&AnthropicStreamEvent{Type: "message_stop"})

			openIDs := map[string]int{}
			var order []string
			for _, evt := range events {
				switch evt.Type {
				case "response.output_item.added":
					if evt.Item == nil {
						t.Fatalf("output_item.added without item")
					}
					openIDs[evt.Item.ID]++
					order = append(order, evt.Item.ID)
				case "response.output_item.done":
					if evt.Item == nil {
						t.Fatalf("output_item.done without item")
					}
					openIDs[evt.Item.ID]--
				}
			}
			for id, n := range openIDs {
				if n != 0 {
					t.Errorf("item %s: output_item.added/done imbalance %+d", id, n)
				}
			}

			var completed *ResponsesStreamEvent
			for i := range events {
				if events[i].Type == "response.completed" {
					completed = &events[i]
				}
			}
			if completed == nil || completed.Response == nil {
				t.Fatalf("response.completed was not emitted")
			}
			if len(completed.Response.Output) != len(order) {
				t.Fatalf("response.completed carries %d outputs, want %d (one per announced item)",
					len(completed.Response.Output), len(order))
			}
			for i, id := range order {
				if completed.Response.Output[i].ID != id {
					t.Errorf("output[%d].id = %q, want %q (announcement order must be preserved)",
						i, completed.Response.Output[i].ID, id)
				}
			}
		})
	}
}

// TestAnthropicEventToResponses_ToolCallArgumentsDoneMatchesDeltas pins that
// response.function_call_arguments.done repeats exactly the arguments the deltas
// already streamed for that item.
//
// Why: clients reconcile the done event against the accumulated
// function_call_arguments.delta payloads and reject the whole call as
// inconsistent_tool_call when the two disagree — Qoder surfaces that as a bare
// "something went wrong" and never runs the tool. The field used to be left
// unset, so done carried "" while the deltas and the item carried the full JSON.
// TestAnthropicEventToResponses_ToolCallCompletedCarriesArguments did not catch
// it because it only looked at output_item.done and response.completed.
func TestAnthropicEventToResponses_ToolCallArgumentsDoneMatchesDeltas(t *testing.T) {
	state := NewAnthropicEventToResponsesState()
	state.Model = "claude-sonnet-4-5"

	var events []ResponsesStreamEvent
	feed := func(evt *AnthropicStreamEvent) {
		events = append(events, AnthropicEventToResponsesEvents(evt, state)...)
	}

	idx := 0
	feed(&AnthropicStreamEvent{Type: "message_start", Message: &AnthropicResponse{ID: "msg_1"}})
	feed(&AnthropicStreamEvent{Type: "content_block_start", Index: &idx, ContentBlock: &AnthropicContentBlock{
		Type: "tool_use", ID: "toolu_1", Name: "grep_search",
	}})
	// Anthropic streams arguments as JSON fragments; their sum is the contract
	// clients diff the done event against.
	feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &idx, Delta: &AnthropicDelta{
		Type: "input_json_delta", PartialJSON: `{"path":`,
	}})
	feed(&AnthropicStreamEvent{Type: "content_block_delta", Index: &idx, Delta: &AnthropicDelta{
		Type: "input_json_delta", PartialJSON: `".","pattern":"TODO"}`,
	}})
	feed(&AnthropicStreamEvent{Type: "content_block_stop", Index: &idx})

	var streamed, done string
	var sawDone bool
	for _, e := range events {
		switch e.Type {
		case "response.function_call_arguments.delta":
			streamed += e.Delta
		case "response.function_call_arguments.done":
			sawDone = true
			done = e.Arguments
		}
	}

	const want = `{"path":".","pattern":"TODO"}`
	if streamed != want {
		t.Fatalf("sum of deltas = %q, want %q", streamed, want)
	}
	if !sawDone {
		t.Fatalf("response.function_call_arguments.done was not emitted; got %d events", len(events))
	}
	if done != streamed {
		t.Errorf("function_call_arguments.done arguments = %q, want %q (must equal the streamed deltas)",
			done, streamed)
	}
}

func TestAnthropicEventToResponses_ReasoningDoneCarriesFullSummary(t *testing.T) {
	for _, tc := range []struct {
		name    string
		initial string
		deltas  []string
	}{
		{name: "multiple_deltas", deltas: []string{"  first", "\n思考", " last  "}},
		{name: "empty"},
		{name: "initial_and_deltas", initial: "initial", deltas: []string{" plus", " delta"}},
	} {
		for _, terminal := range []string{"end_turn", "max_tokens", "eof"} {
			t.Run(tc.name+"/"+terminal, func(t *testing.T) {
				state := NewAnthropicEventToResponsesState()
				state.ReasoningTokens = 9
				var events []ResponsesStreamEvent
				feed := func(evt AnthropicStreamEvent) {
					events = append(events, AnthropicEventToResponsesEvents(&evt, state)...)
				}
				feed(AnthropicStreamEvent{Type: "message_start", Message: &AnthropicResponse{
					Model: "gemini-test", Usage: AnthropicUsage{InputTokens: 11, CacheReadInputTokens: 3, CacheCreationInputTokens: 2},
				}})
				wantSummaries := []string{tc.initial + strings.Join(tc.deltas, ""), "second summary"}
				for i, summary := range wantSummaries {
					block := AnthropicContentBlock{Type: "thinking", Thinking: tc.initial}
					deltas := tc.deltas
					if i > 0 {
						block.Thinking = ""
						deltas = []string{"second", " summary"}
					}
					feed(AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &block})
					for _, delta := range deltas {
						feed(AnthropicStreamEvent{Type: "content_block_delta", Delta: &AnthropicDelta{Type: "thinking_delta", Thinking: delta}})
					}
					feed(AnthropicStreamEvent{Type: "content_block_delta", Delta: &AnthropicDelta{Type: "signature_delta", Signature: "opaque-signature"}})
					stopped := AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "content_block_stop"}, state)
					if len(stopped) != 2 || stopped[0].Type != "response.reasoning_summary_text.done" || stopped[1].Type != "response.output_item.done" {
						t.Fatalf("reasoning stop events = %#v", stopped)
					}
					if stopped[0].Text != summary || stopped[0].ItemID != stopped[1].Item.ID || stopped[0].OutputIndex != stopped[1].OutputIndex || stopped[0].SummaryIndex != 0 {
						t.Errorf("summary done = %#v, want text %q and matching item identity", stopped[0], summary)
					}
					wire, err := json.Marshal(stopped[0])
					if err != nil {
						t.Fatal(err)
					}
					var decoded map[string]any
					if err := json.Unmarshal(wire, &decoded); err != nil {
						t.Fatal(err)
					}
					if text, exists := decoded["text"]; !exists || text != summary {
						t.Errorf("summary done wire = %s, want explicit text %q", wire, summary)
					}
					events = append(events, stopped...)
					feed(AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &AnthropicContentBlock{Type: "text"}})
					feed(AnthropicStreamEvent{Type: "content_block_delta", Delta: &AnthropicDelta{Type: "text_delta", Text: "answer"}})
					feed(AnthropicStreamEvent{Type: "content_block_stop"})
				}
				stopReason := terminal
				if terminal == "eof" {
					stopReason = "end_turn"
				}
				feed(AnthropicStreamEvent{Type: "message_delta", Delta: &AnthropicDelta{StopReason: stopReason}, Usage: &AnthropicUsage{OutputTokens: 30}})
				if terminal == "eof" {
					events = append(events, FinalizeAnthropicResponsesStream(state)...)
				} else {
					feed(AnthropicStreamEvent{Type: "message_stop"})
				}
				var doneItems []ResponsesOutput
				var final *ResponsesResponse
				var summaries []string
				deltasByItem := map[string]string{}
				for _, event := range events {
					switch event.Type {
					case "response.reasoning_summary_text.delta":
						deltasByItem[event.ItemID] += event.Delta
					case "response.reasoning_summary_text.done":
						initial := ""
						if len(summaries) == 0 {
							initial = tc.initial
						}
						if event.Text != initial+deltasByItem[event.ItemID] {
							t.Errorf("done text %q does not match initial plus streamed deltas", event.Text)
						}
						summaries = append(summaries, event.Text)
					case "response.output_item.done":
						if event.Item.Type == "reasoning" {
							summary := ""
							if len(event.Item.Summary) > 0 {
								summary = event.Item.Summary[0].Text
							}
							if summary != summaries[len(summaries)-1] || event.Item.EncryptedContent != "" {
								t.Errorf("reasoning item and summary done differ: %#v", event.Item)
							}
						}
						doneItems = append(doneItems, *event.Item)
					case "response.completed", "response.incomplete":
						if final != nil {
							t.Fatal("multiple terminal events")
						}
						final = event.Response
					}
				}
				if !reflect.DeepEqual(summaries, wantSummaries) || final == nil || !reflect.DeepEqual(final.Output, doneItems) {
					t.Fatalf("summaries/final output mismatch: summaries=%#v final=%#v", summaries, final)
				}
				wantStatus := "completed"
				if terminal == "max_tokens" {
					wantStatus = "incomplete"
					if final.IncompleteDetails == nil || final.IncompleteDetails.Reason != "max_output_tokens" {
						t.Fatalf("incomplete details = %#v", final.IncompleteDetails)
					}
				}
				wantUsage := &ResponsesUsage{InputTokens: 16, OutputTokens: 30, TotalTokens: 46, CacheCreationInputTokens: 2, InputTokensDetails: &ResponsesInputTokensDetails{CachedTokens: 3}, OutputTokensDetails: &ResponsesOutputTokensDetails{ReasoningTokens: 9}}
				if final.Status != wantStatus || !reflect.DeepEqual(final.Usage, wantUsage) {
					t.Errorf("terminal status/usage = %s %#v, want %s %#v", final.Status, final.Usage, wantStatus, wantUsage)
				}
				if extra := FinalizeAnthropicResponsesStream(state); len(extra) != 0 {
					t.Fatalf("finalization emitted duplicate events: %#v", extra)
				}
			})
		}
	}
}

func TestAnthropicToResponses_PreserveContentOrder(t *testing.T) {
	message := func(texts ...string) ResponsesOutput {
		item := ResponsesOutput{Type: "message", Role: "assistant", Status: "completed"}
		for _, text := range texts {
			item.Content = append(item.Content, ResponsesContentPart{Type: "output_text", Text: text})
		}
		return item
	}
	reasoning := func(text string) ResponsesOutput {
		return ResponsesOutput{Type: "reasoning", Summary: []ResponsesSummary{{Type: "summary_text", Text: text}}}
	}
	tool := ResponsesOutput{Type: "function_call", CallID: "toolu_lookup", Name: "lookup", Arguments: `{"q":"value"}`, Status: "completed"}
	for _, tc := range []struct {
		name          string
		blocks        []AnthropicContentBlock
		want          []ResponsesOutput
		compareStream bool
	}{
		{
			name:          "alternating_text_thinking",
			compareStream: true,
			blocks: []AnthropicContentBlock{
				{Type: "text", Text: "A"}, {Type: "thinking", Thinking: "B", Signature: "opaque-B"},
				{Type: "text", Text: "C"}, {Type: "thinking", Thinking: "D", Signature: "opaque-D"}, {Type: "text", Text: "E"},
			},
			want: []ResponsesOutput{message("A"), reasoning("B"), message("C"), reasoning("D"), message("E")},
		},
		{
			name:          "tools_and_contiguous_text",
			compareStream: true,
			blocks: []AnthropicContentBlock{
				{Type: "text", Text: "A1"}, {Type: "text", Text: "A2"}, {Type: "thinking", Thinking: "B"},
				{Type: "text", Text: "C"}, {Type: "tool_use", ID: "toolu_lookup", Name: "lookup", Input: json.RawMessage(`{"q":"value"}`)},
				{Type: "text", Text: "D1"}, {Type: "text", Text: "D2"}, {Type: "thinking", Thinking: "E"}, {Type: "text", Text: "F"},
			},
			want: []ResponsesOutput{message("A1", "A2"), reasoning("B"), message("C"), tool, message("D1", "D2"), reasoning("E"), message("F")},
		},
		{
			name: "empty_and_opaque_blocks",
			blocks: []AnthropicContentBlock{
				{Type: "text", Text: "A"}, {Type: "thinking", Signature: "opaque-empty"}, {Type: "text", Text: "B"},
				{Type: "redacted_thinking", Data: "opaque-redacted"}, {Type: "text", Signature: "opaque-text"}, {Type: "text", Text: "C"},
			},
			want: []ResponsesOutput{message("A"), message("B"), message("C")},
		},
		{name: "empty_response", want: []ResponsesOutput{message("")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &AnthropicResponse{ID: "msg_order", Model: "gemini-test", StopReason: AnthropicStopReasonPtr("end_turn"), Content: tc.blocks,
				Usage: AnthropicUsage{InputTokens: 11, OutputTokens: 30, CacheReadInputTokens: 3, CacheCreationInputTokens: 2}}
			out := AnthropicToResponsesResponseWithOptions(resp, AnthropicToResponsesResponseOptions{PreserveContentOrder: true})
			for i := range out.Output {
				if out.Output[i].ID == "" {
					t.Errorf("output %d has no item ID", i)
				}
				out.Output[i].ID = ""
			}
			if !reflect.DeepEqual(out.Output, tc.want) {
				t.Fatalf("ordered output = %#v, want %#v", out.Output, tc.want)
			}
			if out.ID != resp.ID || out.Model != resp.Model || out.Status != "completed" || out.CreatedAt <= 0 {
				t.Errorf("response metadata = %#v", out)
			}
			wantUsage := &ResponsesUsage{InputTokens: 16, OutputTokens: 30, TotalTokens: 46, CacheCreationInputTokens: 2, InputTokensDetails: &ResponsesInputTokensDetails{CachedTokens: 3}}
			if !reflect.DeepEqual(out.Usage, wantUsage) {
				t.Errorf("usage = %#v, want %#v", out.Usage, wantUsage)
			}
			if !tc.compareStream {
				return
			}
			state := NewAnthropicEventToResponsesState()
			var final *ResponsesResponse
			var itemDone []ResponsesOutput
			feed := func(evt AnthropicStreamEvent) {
				for _, event := range AnthropicEventToResponsesEvents(&evt, state) {
					if event.Type == "response.output_item.done" {
						itemDone = append(itemDone, *event.Item)
					}
					if event.Type == "response.completed" {
						final = event.Response
					}
				}
			}
			feed(AnthropicStreamEvent{Type: "message_start", Message: resp})
			for _, block := range tc.blocks {
				start := block
				start.Text = ""
				start.Thinking = ""
				feed(AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &start})
				switch block.Type {
				case "text":
					feed(AnthropicStreamEvent{Type: "content_block_delta", Delta: &AnthropicDelta{Type: "text_delta", Text: block.Text}})
				case "thinking":
					feed(AnthropicStreamEvent{Type: "content_block_delta", Delta: &AnthropicDelta{Type: "thinking_delta", Thinking: block.Thinking}})
				}
				feed(AnthropicStreamEvent{Type: "content_block_stop"})
			}
			feed(AnthropicStreamEvent{Type: "message_delta", Delta: &AnthropicDelta{StopReason: "end_turn"}, Usage: &AnthropicUsage{OutputTokens: resp.Usage.OutputTokens}})
			feed(AnthropicStreamEvent{Type: "message_stop"})
			if final == nil || !reflect.DeepEqual(final.Output, itemDone) || !reflect.DeepEqual(final.Usage, out.Usage) || final.Status != out.Status {
				t.Fatalf("stream terminal output/usage differs: %#v", final)
			}
			streamOutput := append([]ResponsesOutput(nil), final.Output...)
			for i := range streamOutput {
				streamOutput[i].ID = ""
				if streamOutput[i].Type == "reasoning" {
					streamOutput[i].Status = ""
				}
			}
			if !reflect.DeepEqual(streamOutput, out.Output) || state.PreserveThinkingSignatures {
				t.Fatalf("stream and ordered non-stream output differ: stream=%#v non-stream=%#v", streamOutput, out.Output)
			}
		})
	}
}

func TestAnthropicEventToResponses_FinalizeOpenThinking(t *testing.T) {
	for _, tc := range []struct{ name, initial, delta string }{
		{name: "empty"},
		{name: "partial", initial: "initial", delta: " plus delta"},
	} {
		for _, terminal := range []string{"eof", "message_stop"} {
			for _, stopReason := range []string{"end_turn", "max_tokens"} {
				t.Run(tc.name+"/"+terminal+"/"+stopReason, func(t *testing.T) {
					text := tc.initial + tc.delta
					state := NewAnthropicEventToResponsesState()
					AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "message_start", Message: &AnthropicResponse{Model: "gemini-test", Usage: AnthropicUsage{InputTokens: 11}}}, state)
					AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &AnthropicContentBlock{Type: "thinking", Thinking: tc.initial}}, state)
					AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "content_block_delta", Delta: &AnthropicDelta{Type: "thinking_delta", Thinking: tc.delta}}, state)
					AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "content_block_delta", Delta: &AnthropicDelta{Type: "signature_delta", Signature: "opaque-signature"}}, state)
					AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "message_delta", Delta: &AnthropicDelta{StopReason: stopReason}, Usage: &AnthropicUsage{OutputTokens: 30}}, state)
					var events []ResponsesStreamEvent
					if terminal == "eof" {
						events = FinalizeAnthropicResponsesStream(state)
					} else {
						events = AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "message_stop"}, state)
					}
					wantTerminal, wantStatus := "response.completed", "completed"
					if stopReason == "max_tokens" {
						wantTerminal, wantStatus = "response.incomplete", "incomplete"
					}
					if len(events) != 3 || events[0].Type != "response.reasoning_summary_text.done" || events[1].Type != "response.output_item.done" || events[2].Type != wantTerminal {
						t.Fatalf("open thinking finalization events = %#v", events)
					}
					item := events[1].Item
					if item == nil || item.Type != "reasoning" || item.EncryptedContent != "" {
						t.Fatalf("finalized reasoning item = %#v", item)
					}
					if events[0].Text != text || events[0].ItemID != item.ID || events[0].OutputIndex != events[1].OutputIndex || events[0].SummaryIndex != 0 {
						t.Errorf("finalized summary done = %#v, want text %q and matching item identity", events[0], text)
					}
					if text == "" {
						if len(item.Summary) != 0 {
							t.Fatalf("empty thinking summary = %#v", item.Summary)
						}
					} else if !reflect.DeepEqual(item.Summary, []ResponsesSummary{{Type: "summary_text", Text: text}}) {
						t.Fatalf("finalized thinking summary = %#v, want %q", item.Summary, text)
					}
					final := events[2].Response
					if final == nil || !reflect.DeepEqual(final.Output, []ResponsesOutput{*item}) || final.Status != wantStatus || final.Usage == nil || final.Usage.InputTokens != 11 || final.Usage.OutputTokens != 30 {
						t.Fatalf("finalized response = %#v", final)
					}
					if wantStatus == "incomplete" && (final.IncompleteDetails == nil || final.IncompleteDetails.Reason != "max_output_tokens") {
						t.Fatalf("incomplete details = %#v", final.IncompleteDetails)
					}
					if len(FinalizeAnthropicResponsesStream(state)) != 0 || len(AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "message_stop"}, state)) != 0 || len(AnthropicEventToResponsesEvents(&AnthropicStreamEvent{Type: "content_block_stop"}, state)) != 0 {
						t.Fatal("finalization not settled")
					}
				})
			}
		}
	}
}
