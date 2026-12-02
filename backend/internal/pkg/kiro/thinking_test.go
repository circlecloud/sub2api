package kiro

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestDecodeEventStreamPreservesReasoningSignatureAndRedacted(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(eventStreamFrame(t, "reasoningContentEvent", map[string]any{"text": "step 1"}))
	stream.Write(eventStreamFrame(t, "reasoningContentEvent", map[string]any{"reasoningSignature": "sig-a"}))
	stream.Write(eventStreamFrame(t, "reasoningContentEvent", map[string]any{"redacted_content": "enc"}))
	stream.Write(eventStreamFrame(t, "reasoningContentEvent", map[string]any{
		"reasoningContentEvent": map[string]any{"content": "wrapped", "signature": "sig-b"},
	}))

	events, err := DecodeEventStream(&stream)
	if err != nil {
		t.Fatalf("DecodeEventStream returned error: %v", err)
	}
	want := []KiroEvent{
		{Type: EventTypeThinkingDelta, Text: "step 1"},
		{Type: EventTypeThinkingDelta, Signature: "sig-a"},
		{Type: EventTypeThinkingDelta, RedactedContent: "enc"},
		{Type: EventTypeThinkingDelta, Text: "wrapped", Signature: "sig-b"},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %+v, want %+v", events, want)
	}
}

type frameSummary struct {
	Event string
	Index int
	Kind  string
	Value string
}

func summarizeFrames(frames []AnthropicStreamFrame) []frameSummary {
	out := make([]frameSummary, 0, len(frames))
	for _, frame := range frames {
		s := frameSummary{Event: frame.Event, Index: -1}
		if idx, ok := frame.Data["index"].(int); ok {
			s.Index = idx
		}
		switch frame.Event {
		case "content_block_start":
			block := frame.Data["content_block"].(map[string]any)
			s.Kind = block["type"].(string)
			if data, ok := block["data"].(string); ok {
				s.Value = data
			}
		case "content_block_delta":
			delta := frame.Data["delta"].(map[string]string)
			s.Kind = delta["type"]
			s.Value = delta["text"] + delta["thinking"] + delta["signature"] + delta["partial_json"]
		}
		out = append(out, s)
	}
	return out
}

func TestAnthropicStreamConverterEmitsThinkingBlocks(t *testing.T) {
	c := NewAnthropicStreamConverter("claude-sonnet-4.6")
	c.Begin()
	events := []KiroEvent{
		{Type: EventTypeThinkingDelta, Text: "think "},
		{Type: EventTypeThinkingDelta, Text: "more"},
		{Type: EventTypeThinkingDelta, Signature: "sig-1"},
		{Type: EventTypeTextDelta, Text: "answer"},
		{Type: EventTypeThinkingDelta, RedactedContent: "enc"},
		{Type: EventTypeThinkingDelta, Text: "again"},
		{Type: EventTypeToolUse, ToolUse: &KiroToolUse{ToolUseID: "t1", Name: "read", Input: map[string]any{}}},
	}
	var frames []AnthropicStreamFrame
	for _, event := range events {
		out, err := c.HandleEvent(event)
		if err != nil {
			t.Fatalf("HandleEvent returned error: %v", err)
		}
		frames = append(frames, out...)
	}
	frames = append(frames, c.Finish()...)

	want := []frameSummary{
		{"content_block_start", 0, "thinking", ""},
		{"content_block_delta", 0, "thinking_delta", "think "},
		{"content_block_delta", 0, "thinking_delta", "more"},
		{"content_block_delta", 0, "signature_delta", "sig-1"},
		{"content_block_stop", 0, "", ""},
		{"content_block_start", 1, "text", ""},
		{"content_block_delta", 1, "text_delta", "answer"},
		{"content_block_stop", 1, "", ""},
		{"content_block_start", 2, "redacted_thinking", "enc"},
		{"content_block_stop", 2, "", ""},
		{"content_block_start", 3, "thinking", ""},
		{"content_block_delta", 3, "thinking_delta", "again"},
		{"content_block_stop", 3, "", ""},
		{"content_block_start", 4, "tool_use", ""},
		{"content_block_delta", 4, "input_json_delta", "{}"},
		{"content_block_stop", 4, "", ""},
		{"message_delta", -1, "", ""},
		{"message_stop", -1, "", ""},
	}
	if got := summarizeFrames(frames); !reflect.DeepEqual(got, want) {
		t.Fatalf("frames =\n%+v\nwant\n%+v", got, want)
	}
}

func TestAnthropicStreamConverterFinishClosesThinkingWithSignature(t *testing.T) {
	c := NewAnthropicStreamConverter("m")
	c.Begin()
	if _, err := c.HandleEvent(KiroEvent{Type: EventTypeThinkingDelta, Text: "x", Signature: "sig"}); err != nil {
		t.Fatal(err)
	}
	got := summarizeFrames(c.Finish())
	want := []frameSummary{
		{"content_block_delta", 0, "signature_delta", "sig"},
		{"content_block_stop", 0, "", ""},
		{"message_delta", -1, "", ""},
		{"message_stop", -1, "", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("frames = %+v, want %+v", got, want)
	}
}

func TestAggregateAnthropicResponseSeparatesThinking(t *testing.T) {
	resp := AggregateAnthropicResponse("m", []KiroEvent{
		{Type: EventTypeThinkingDelta, Text: "a"},
		{Type: EventTypeThinkingDelta, Text: "b", Signature: "sig"},
		{Type: EventTypeTextDelta, Text: "hello"},
		{Type: EventTypeThinkingDelta, RedactedContent: "enc"},
		{Type: EventTypeTextDelta, Text: "bye"},
	})
	want := []map[string]any{
		{"type": "thinking", "thinking": "ab", "signature": "sig"},
		{"type": "text", "text": "hello"},
		{"type": "redacted_thinking", "data": "enc"},
		{"type": "text", "text": "bye"},
	}
	if !reflect.DeepEqual(resp.Content, want) {
		t.Fatalf("content = %+v, want %+v", resp.Content, want)
	}
}

func TestRequestedEffort(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"none requested", `{}`, ""},
		{"disabled", `{"thinking":{"type":"disabled"}}`, "none"},
		{"enabled no budget", `{"thinking":{"type":"enabled"}}`, "medium"},
		{"low budget", `{"thinking":{"type":"enabled","budget_tokens":2048}}`, "low"},
		{"medium budget", `{"thinking":{"type":"enabled","budget_tokens":8000}}`, "medium"},
		{"high budget", `{"thinking":{"type":"adaptive","budget_tokens":16384}}`, "high"},
		{"unknown type", `{"thinking":{"type":"weird","budget_tokens":20000}}`, ""},
		{"output_config wins", `{"output_config":{"effort":"MAX"},"reasoning":{"effort":"low"},"thinking":{"type":"enabled"}}`, "max"},
		{"reasoning next", `{"reasoning":{"effort":"xhigh"},"reasoning_effort":"low"}`, "xhigh"},
		{"reasoning_effort", `{"reasoning_effort":"high","thinking":{"type":"disabled"}}`, "high"},
		{"invalid named falls back", `{"output_config":{"effort":"bogus"},"thinking":{"type":"enabled","budget_tokens":1}}`, "low"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var req AnthropicRequest
			if err := json.Unmarshal([]byte(tc.body), &req); err != nil {
				t.Fatal(err)
			}
			if got := req.RequestedEffort(); got != tc.want {
				t.Fatalf("RequestedEffort = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuildEffortFields(t *testing.T) {
	for _, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
		want := map[string]any{
			"thinking":      map[string]any{"type": "adaptive", "display": "summarized"},
			"output_config": map[string]any{"effort": effort},
		}
		if got := BuildEffortFields(effort); !reflect.DeepEqual(got, want) {
			t.Fatalf("BuildEffortFields(%q) = %+v, want %+v", effort, got, want)
		}
	}
	for _, effort := range []string{"", "  ", "none", "NONE"} {
		if fields := BuildEffortFields(effort); fields != nil {
			t.Fatalf("effort %q injected %+v", effort, fields)
		}
	}
}

func TestTranslateAnthropicRequestInjectsEffort(t *testing.T) {
	req := AnthropicRequest{
		Model:    "claude-sonnet-4.6",
		Thinking: &AnthropicThinking{Type: "enabled", BudgetTokens: 20000},
		Messages: []AnthropicMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
	}
	payload, err := TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"thinking":      map[string]any{"type": "adaptive", "display": "summarized"},
		"output_config": map[string]any{"effort": "high"},
	}
	if !reflect.DeepEqual(payload.AdditionalModelRequestFields, want) {
		t.Fatalf("fields = %+v, want %+v", payload.AdditionalModelRequestFields, want)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		t.Fatal(err)
	}
	if _, ok := top["additionalModelRequestFields"]; !ok {
		t.Fatalf("additionalModelRequestFields missing at top level: %s", body)
	}

	req.OutputConfig = &AnthropicEffortConfig{Effort: "xhigh"}
	payload, err = TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatal(err)
	}
	if got := payload.AdditionalModelRequestFields["output_config"]; !reflect.DeepEqual(got, map[string]any{"effort": "xhigh"}) {
		t.Fatalf("output_config = %+v, want effort passed through", got)
	}

	req.OutputConfig = nil
	req.Thinking = &AnthropicThinking{Type: "disabled"}
	payload, err = TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatal(err)
	}
	if payload.AdditionalModelRequestFields != nil {
		t.Fatalf("disabled thinking injected %+v", payload.AdditionalModelRequestFields)
	}

	req.Thinking = nil
	payload, err = TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatal(err)
	}
	body, err = json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(body, []byte("additionalModelRequestFields")) {
		t.Fatalf("no effort requested but payload has fields: %s", body)
	}
}

func TestTranslateAnthropicRequestReplaysHistoryThinking(t *testing.T) {
	req := AnthropicRequest{
		Model: "claude-sonnet-4.6",
		Messages: []AnthropicMessage{
			{Role: "user", Content: json.RawMessage(`"q1"`)},
			{Role: "assistant", Content: json.RawMessage(`[
				{"type":"thinking","thinking":"first","signature":"sig-old"},
				{"type":"redacted_thinking","data":"enc"},
				{"type":"thinking","thinking":"second","signature":"sig-new"},
				{"type":"thinking","thinking":"third"},
				{"type":"text","text":"a1"}
			]`)},
			{Role: "user", Content: json.RawMessage(`"q2"`)},
			{Role: "assistant", Content: json.RawMessage(`[{"type":"thinking","thinking":"only","signature":"s"}]`)},
			{Role: "user", Content: json.RawMessage(`"q3"`)},
		},
	}
	payload, err := TranslateAnthropicRequest(req, "claude-sonnet-4.6")
	if err != nil {
		t.Fatal(err)
	}
	history := payload.ConversationState.History
	if len(history) != 3 {
		t.Fatalf("history len = %d, want 3 (thinking-only assistant dropped): %+v", len(history), history)
	}
	assistant := history[1].AssistantResponseMessage
	if assistant == nil || assistant.Content != "a1" {
		t.Fatalf("assistant = %+v", assistant)
	}
	want := &KiroReasoningContent{
		ReasoningText:   &KiroReasoningText{Text: "first\nsecond\nthird", Signature: "sig-new"},
		RedactedContent: "enc",
	}
	if !reflect.DeepEqual(assistant.ReasoningContent, want) {
		t.Fatalf("reasoning = %+v, want %+v", assistant.ReasoningContent, want)
	}
	body, err := json.Marshal(assistant)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON := `{"content":"a1","reasoning_content":{"reasoningText":{"text":"first\nsecond\nthird","signature":"sig-new"},"redactedContent":"enc"}}`
	if string(body) != wantJSON {
		t.Fatalf("assistant JSON = %s, want %s", body, wantJSON)
	}
}
