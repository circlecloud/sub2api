package kiro

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/tiktoken-go/tokenizer"
)

func TestAnthropicStreamConverter_BeginEmitsMessageStart(t *testing.T) {
	conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
	frame := conv.Begin()
	if frame.Event != "message_start" {
		t.Fatalf("expected message_start, got %s", frame.Event)
	}
	msg, ok := frame.Data["message"].(map[string]any)
	if !ok {
		t.Fatalf("message field missing or wrong type: %#v", frame.Data["message"])
	}
	if msg["model"] != "claude-sonnet-4-6" {
		t.Fatalf("expected model=claude-sonnet-4-6, got %v", msg["model"])
	}
	if msg["role"] != "assistant" {
		t.Fatalf("expected role=assistant, got %v", msg["role"])
	}
}

func TestAnthropicStreamConverter_TextDeltaEmitsBlockStartAndDelta(t *testing.T) {
	conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
	conv.Begin()
	frames, err := conv.HandleEvent(KiroEvent{Type: EventTypeTextDelta, Text: "Hello"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(frames) != 2 {
		t.Fatalf("expected 2 frames, got %d", len(frames))
	}
	if frames[0].Event != "content_block_start" {
		t.Fatalf("frame[0]: expected content_block_start, got %s", frames[0].Event)
	}
	if frames[1].Event != "content_block_delta" {
		t.Fatalf("frame[1]: expected content_block_delta, got %s", frames[1].Event)
	}
	delta, _ := frames[1].Data["delta"].(map[string]string)
	if delta["text"] != "Hello" {
		t.Fatalf("delta.text mismatch: got %q", delta["text"])
	}
	// Subsequent delta on the same open block should not re-emit content_block_start.
	frames2, err := conv.HandleEvent(KiroEvent{Type: EventTypeTextDelta, Text: " world"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(frames2) != 1 {
		t.Fatalf("expected 1 frame on second delta, got %d", len(frames2))
	}
	if frames2[0].Event != "content_block_delta" {
		t.Fatalf("frame[0]: expected content_block_delta, got %s", frames2[0].Event)
	}
}

func TestAnthropicStreamConverter_ToolUseStartMarksFirstTokenWithoutFrames(t *testing.T) {
	start := time.Now().Add(-100 * time.Millisecond)
	conv := NewAnthropicStreamConverterAt("claude-sonnet-4-6", start)
	conv.Begin()
	frames, err := conv.HandleEvent(KiroEvent{Type: EventTypeToolUseStart, ToolUse: &KiroToolUse{ToolUseID: "toolu_1", Name: "lookup"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(frames) != 0 {
		t.Fatalf("tool_use_start should not emit frames, got %d", len(frames))
	}
	if conv.FirstTokenLatency() <= 0 {
		t.Fatalf("tool_use_start should mark first token latency")
	}
}

func TestAnthropicStreamConverter_ToolUseEmitsStartDeltaStop(t *testing.T) {
	conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
	conv.Begin()
	frames, err := conv.HandleEvent(KiroEvent{
		Type: EventTypeToolUse,
		ToolUse: &KiroToolUse{
			ToolUseID: "toolu_1",
			Name:      "lookup",
			Input:     map[string]any{"query": "weather"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(frames) != 3 {
		t.Fatalf("expected 3 frames, got %d", len(frames))
	}
	if frames[0].Event != "content_block_start" || frames[1].Event != "content_block_delta" || frames[2].Event != "content_block_stop" {
		t.Fatalf("unexpected frame sequence: %s, %s, %s", frames[0].Event, frames[1].Event, frames[2].Event)
	}
	cb, _ := frames[0].Data["content_block"].(map[string]any)
	if cb["type"] != "tool_use" || cb["id"] != "toolu_1" || cb["name"] != "lookup" {
		t.Fatalf("content_block fields wrong: %#v", cb)
	}
	delta, _ := frames[1].Data["delta"].(map[string]string)
	if delta["type"] != "input_json_delta" {
		t.Fatalf("delta.type wrong: %v", delta["type"])
	}
	var input map[string]any
	if err := json.Unmarshal([]byte(delta["partial_json"]), &input); err != nil {
		t.Fatalf("partial_json should be valid JSON: %v", err)
	}
	if input["query"] != "weather" {
		t.Fatalf("input.query mismatch: %v", input["query"])
	}
}

func TestAnthropicStreamConverter_ToolUseClosesOpenTextBlock(t *testing.T) {
	conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
	conv.Begin()
	_, err := conv.HandleEvent(KiroEvent{Type: EventTypeTextDelta, Text: "intro"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	frames, err := conv.HandleEvent(KiroEvent{
		Type:    EventTypeToolUse,
		ToolUse: &KiroToolUse{ToolUseID: "toolu_1", Name: "lookup", Input: map[string]any{}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Expect: content_block_stop (for text block) + content_block_start + maybe delta + content_block_stop
	if frames[0].Event != "content_block_stop" {
		t.Fatalf("expected first frame to be content_block_stop, got %s", frames[0].Event)
	}
	if frames[1].Event != "content_block_start" {
		t.Fatalf("expected second frame to be content_block_start, got %s", frames[1].Event)
	}
}

func TestAnthropicStreamConverter_FinishEmitsMessageDeltaAndStop(t *testing.T) {
	conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
	conv.Begin()
	if _, err := conv.HandleEvent(KiroEvent{Type: EventTypeTextDelta, Text: "Hi"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := conv.HandleEvent(KiroEvent{Type: EventTypeUsage, Usage: &Usage{InputTokens: 11, OutputTokens: 7}}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	frames := conv.Finish()
	if len(frames) < 3 {
		t.Fatalf("expected >= 3 frames at finish, got %d", len(frames))
	}
	if frames[0].Event != "content_block_stop" {
		t.Fatalf("expected content_block_stop first, got %s", frames[0].Event)
	}
	if frames[1].Event != "message_delta" {
		t.Fatalf("expected message_delta, got %s", frames[1].Event)
	}
	if frames[2].Event != "message_stop" {
		t.Fatalf("expected message_stop, got %s", frames[2].Event)
	}
	delta, _ := frames[1].Data["delta"].(map[string]any)
	if delta["stop_reason"] != "end_turn" {
		t.Fatalf("expected stop_reason=end_turn, got %v", delta["stop_reason"])
	}
	usage, _ := frames[1].Data["usage"].(map[string]int)
	if usage["input_tokens"] != 11 || usage["output_tokens"] != 7 {
		t.Fatalf("usage mismatch: %#v", usage)
	}
}

func TestAnthropicStreamConverter_CachedContextSplitsInputTokens(t *testing.T) {
	cases := []struct {
		name                 string
		total                int
		prev                 CachedContext
		wantInput, wantCache int
	}{
		{name: "no cached context", total: 11, wantInput: 11, wantCache: 0},
		{name: "negative previous input", total: 11, prev: CachedContext{InputTokens: -3, OutputTokens: 2}, wantInput: 11, wantCache: 0},
		{name: "continued reads previous input and output", total: 11, prev: CachedContext{InputTokens: 6, OutputTokens: 4}, wantInput: 1, wantCache: 10},
		{name: "continued exactly at previous input and output", total: 11, prev: CachedContext{InputTokens: 6, OutputTokens: 5}, wantInput: 0, wantCache: 11},
		{name: "regenerated reads previous input only", total: 11, prev: CachedContext{InputTokens: 8, OutputTokens: 5}, wantInput: 3, wantCache: 8},
		{name: "regenerated exactly at previous input", total: 11, prev: CachedContext{InputTokens: 11, OutputTokens: 5}, wantInput: 0, wantCache: 11},
		{name: "compacted context misses", total: 11, prev: CachedContext{InputTokens: 20, OutputTokens: 5}, wantInput: 11, wantCache: 0},
		{name: "legacy single value", total: 11, prev: CachedContext{InputTokens: 9}, wantInput: 2, wantCache: 9},
		{name: "negative previous output counts as zero", total: 11, prev: CachedContext{InputTokens: 6, OutputTokens: -4}, wantInput: 5, wantCache: 6},
		{name: "zero total input", total: 0, prev: CachedContext{InputTokens: 6, OutputTokens: 4}, wantInput: 0, wantCache: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if input, cache := SplitCachedInputTokens(tc.total, tc.prev); input != tc.wantInput || cache != tc.wantCache {
				t.Fatalf("SplitCachedInputTokens mismatch: input=%d cache=%d", input, cache)
			}

			conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
			conv.SetCachedContext(tc.prev)
			conv.Begin()
			if _, err := conv.HandleEvent(KiroEvent{Type: EventTypeUsage, Usage: &Usage{InputTokens: tc.total, OutputTokens: 7}}); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if conv.InputTokens() != tc.wantInput || conv.CacheReadInputTokens() != tc.wantCache || conv.TotalInputTokens() != tc.total {
				t.Fatalf("split mismatch: input=%d cache=%d total=%d", conv.InputTokens(), conv.CacheReadInputTokens(), conv.TotalInputTokens())
			}

			frames := conv.Finish()
			usage, _ := frames[len(frames)-2].Data["usage"].(map[string]int)
			cacheRead, hasCacheRead := usage["cache_read_input_tokens"]
			if usage["input_tokens"] != tc.wantInput || usage["output_tokens"] != 7 || cacheRead != tc.wantCache || hasCacheRead != (tc.wantCache > 0) {
				t.Fatalf("message_delta usage mismatch: %#v", usage)
			}
		})
	}
}

func TestAnthropicStreamConverter_EstimatesOutputTokensWithoutUpstreamUsage(t *testing.T) {
	conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
	conv.Begin()
	events := []KiroEvent{
		{Type: EventTypeThinkingDelta, Text: "think "},
		{Type: EventTypeTextDelta, Text: "Hello world"},
		{Type: EventTypeToolUse, ToolUse: &KiroToolUse{ToolUseID: "toolu_1", Name: "lookup", Input: map[string]any{"q": "x"}}},
		{Type: EventTypeUsage, Usage: &Usage{InputTokens: 11}},
	}
	for _, event := range events {
		if _, err := conv.HandleEvent(event); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	want := EstimateOutputTokens(`think Hello worldlookup{"q":"x"}`)
	if want <= 0 || conv.OutputTokens() != want {
		t.Fatalf("expected estimated output tokens %d, got %d", want, conv.OutputTokens())
	}
	frames := conv.Finish()
	usage, _ := frames[len(frames)-2].Data["usage"].(map[string]int)
	if usage["output_tokens"] != want {
		t.Fatalf("message_delta usage mismatch: %#v", usage)
	}
}

func TestAnthropicStreamConverter_PrefersUpstreamOutputTokens(t *testing.T) {
	conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
	conv.Begin()
	if _, err := conv.HandleEvent(KiroEvent{Type: EventTypeTextDelta, Text: "a fairly long piece of generated output text"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := conv.HandleEvent(KiroEvent{Type: EventTypeUsage, Usage: &Usage{OutputTokens: 3}}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if conv.OutputTokens() != 3 {
		t.Fatalf("expected upstream output tokens 3, got %d", conv.OutputTokens())
	}
}

func TestThinkingTokensEstimatedFromThinkingTextAndClampedToOutput(t *testing.T) {
	thinking := "let me reason about this carefully"
	estimated := EstimateOutputTokens(thinking)
	if estimated <= 1 {
		t.Fatalf("thinking estimate too small for clamp coverage: %d", estimated)
	}
	cases := []struct {
		name           string
		upstreamOutput int
		want           int
	}{
		{name: "estimated without upstream output", upstreamOutput: 0, want: estimated},
		{name: "clamped to upstream output", upstreamOutput: 1, want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			events := []KiroEvent{
				{Type: EventTypeThinkingDelta, Text: "let me reason "},
				{Type: EventTypeThinkingDelta, Text: "about this carefully", Signature: "sig-abc"},
				{Type: EventTypeThinkingDelta, RedactedContent: "opaque-redacted-payload"},
				{Type: EventTypeTextDelta, Text: "Here is the final answer."},
				{Type: EventTypeUsage, Usage: &Usage{InputTokens: 11, OutputTokens: tc.upstreamOutput}},
			}
			conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
			conv.Begin()
			for _, event := range events {
				if _, err := conv.HandleEvent(event); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			}
			agg := AggregateAnthropicResponse("claude-sonnet-4-6", events)

			results := []struct {
				name             string
				thinking, output int
			}{
				{name: "stream", thinking: conv.ThinkingTokens(), output: conv.OutputTokens()},
				{name: "aggregate", thinking: agg.Usage.ThinkingTokens, output: agg.Usage.OutputTokens},
			}
			for _, got := range results {
				if got.thinking != tc.want || got.thinking > got.output {
					t.Fatalf("%s: expected thinking tokens %d <= output %d, got %d", got.name, tc.want, got.output, got.thinking)
				}
				if tc.upstreamOutput == 0 && got.thinking >= got.output {
					t.Fatalf("%s: expected text to add output beyond thinking, thinking=%d output=%d", got.name, got.thinking, got.output)
				}
			}

			raw, err := json.Marshal(agg.Usage)
			if err != nil {
				t.Fatalf("marshal usage: %v", err)
			}
			var fields map[string]any
			if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 2 {
				t.Fatalf("thinking tokens must not be serialized, got %s", raw)
			}
		})
	}
}

func TestEstimateOutputTokens(t *testing.T) {
	codec, err := tokenizer.Get(tokenizer.O200kBase)
	if err != nil {
		t.Fatalf("load o200k_base: %v", err)
	}
	for _, text := range []string{"Hello world!", "你好世界，今天天气不错。", "line one\n\tline two  with   spaces"} {
		want, err := codec.Count(text)
		if err != nil {
			t.Fatalf("count %q: %v", text, err)
		}
		if got := EstimateOutputTokens(text); got != want || got <= 0 {
			t.Fatalf("EstimateOutputTokens(%q) = %d, want o200k count %d", text, got, want)
		}
	}
	if got := EstimateOutputTokens("  \n\t "); got != 0 {
		t.Fatalf("expected 0 for blank, got %d", got)
	}
	if got := EstimateOutputTokens("  Hello world!  "); got != EstimateOutputTokens("Hello world!") {
		t.Fatalf("surrounding whitespace should be trimmed, got %d", got)
	}
}

func TestEstimateOutputTokensByChars(t *testing.T) {
	if got := estimateOutputTokensByChars("Hello world!"); got != 3 {
		t.Fatalf("expected 3 for ascii text, got %d", got)
	}
	if got := estimateOutputTokensByChars("你好世界"); got != 4 {
		t.Fatalf("expected 4 for CJK text, got %d", got)
	}
}

func TestAnthropicStreamConverter_StopReasonToolUse(t *testing.T) {
	conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
	conv.Begin()
	if _, err := conv.HandleEvent(KiroEvent{
		Type:    EventTypeToolUse,
		ToolUse: &KiroToolUse{ToolUseID: "toolu_1", Name: "lookup", Input: map[string]any{}},
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	frames := conv.Finish()
	var deltaFrame map[string]any
	for _, f := range frames {
		if f.Event == "message_delta" {
			deltaFrame = f.Data["delta"].(map[string]any)
			break
		}
	}
	if deltaFrame["stop_reason"] != "tool_use" {
		t.Fatalf("expected stop_reason=tool_use, got %v", deltaFrame["stop_reason"])
	}
}

func TestAnthropicStreamConverter_ContextUsageSetsModelContextWindowExceeded(t *testing.T) {
	conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
	conv.Begin()
	pct := 100.0
	if _, err := conv.HandleEvent(KiroEvent{Type: EventTypeContextUsage, ContextUsagePercentage: &pct}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	frames := conv.Finish()
	var stopReason any
	for _, f := range frames {
		if f.Event == "message_delta" {
			delta := f.Data["delta"].(map[string]any)
			stopReason = delta["stop_reason"]
			break
		}
	}
	if stopReason != "model_context_window_exceeded" {
		t.Fatalf("expected stop_reason=model_context_window_exceeded, got %v", stopReason)
	}
	if conv.InputTokens() != 200_000 {
		t.Fatalf("expected default 200k input tokens, got %d", conv.InputTokens())
	}
}

func TestAnthropicStreamConverter_ContextUsageUsesConfiguredWindow(t *testing.T) {
	conv := NewAnthropicStreamConverterWithContextWindow("gpt-5.4", 1_000_000)
	conv.Begin()
	pct := 37.5
	if _, err := conv.HandleEvent(KiroEvent{Type: EventTypeContextUsage, ContextUsagePercentage: &pct}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if conv.InputTokens() != 375_000 {
		t.Fatalf("expected 375000 input tokens, got %d", conv.InputTokens())
	}
}

func TestAnthropicStreamConverter_ContextUsageClampsAbove100(t *testing.T) {
	conv := NewAnthropicStreamConverterWithContextWindow("gpt-5.4", 1_000_000)
	conv.Begin()
	pct := 102.3
	if _, err := conv.HandleEvent(KiroEvent{Type: EventTypeContextUsage, ContextUsagePercentage: &pct}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if conv.InputTokens() != 1_000_000 {
		t.Fatalf("expected clamped 1000000 input tokens, got %d", conv.InputTokens())
	}
}

func TestAnthropicStreamConverter_ToolUseMarshalErrorPropagates(t *testing.T) {
	conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
	conv.Begin()
	_, err := conv.HandleEvent(KiroEvent{
		Type: EventTypeToolUse,
		ToolUse: &KiroToolUse{
			ToolUseID: "toolu_bad",
			Name:      "bad",
			Input:     map[string]any{"unsupported": func() {}},
		},
	})
	if err == nil {
		t.Fatal("expected error for unmarshalable input, got nil")
	}
}

func TestAnthropicStreamConverter_EmptyTextDeltaIsDropped(t *testing.T) {
	conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
	conv.Begin()
	frames, err := conv.HandleEvent(KiroEvent{Type: EventTypeTextDelta, Text: ""})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(frames) != 0 {
		t.Fatalf("expected zero frames for empty text, got %d", len(frames))
	}
}

func TestAnthropicStreamConverter_ErrorFrameClosesOpenTextBlock(t *testing.T) {
	conv := NewAnthropicStreamConverter("claude-sonnet-4-6")
	conv.Begin()
	if _, err := conv.HandleEvent(KiroEvent{Type: EventTypeTextDelta, Text: "Hi"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	frames := conv.ErrorFrame("upstream_error", "boom")
	if len(frames) != 2 {
		t.Fatalf("expected 2 frames, got %d", len(frames))
	}
	if frames[0].Event != "content_block_stop" {
		t.Fatalf("expected content_block_stop first, got %s", frames[0].Event)
	}
	if frames[1].Event != "error" {
		t.Fatalf("expected error second, got %s", frames[1].Event)
	}
}

func TestAggregateAnthropicResponse_TextOnly(t *testing.T) {
	events := []KiroEvent{
		{Type: EventTypeTextDelta, Text: "Hello "},
		{Type: EventTypeTextDelta, Text: "world"},
		{Type: EventTypeUsage, Usage: &Usage{InputTokens: 11, OutputTokens: 7}},
	}
	resp := AggregateAnthropicResponse("claude-sonnet-4-6", events)
	if resp.Model != "claude-sonnet-4-6" {
		t.Fatalf("model mismatch: %s", resp.Model)
	}
	if len(resp.Content) != 1 {
		t.Fatalf("expected 1 block, got %d", len(resp.Content))
	}
	if resp.Content[0]["type"] != "text" || resp.Content[0]["text"] != "Hello world" {
		t.Fatalf("unexpected content: %#v", resp.Content[0])
	}
	if resp.StopReason != "end_turn" {
		t.Fatalf("expected stop_reason=end_turn, got %s", resp.StopReason)
	}
	if resp.Usage.InputTokens != 11 || resp.Usage.OutputTokens != 7 {
		t.Fatalf("usage mismatch: %+v", resp.Usage)
	}
}

func TestAggregateAnthropicResponse_EstimatesOutputTokensWithoutUpstreamUsage(t *testing.T) {
	events := []KiroEvent{
		{Type: EventTypeTextDelta, Text: "Hello world"},
		{Type: EventTypeToolUse, ToolUse: &KiroToolUse{ToolUseID: "toolu_1", Name: "lookup", Input: map[string]any{"q": "x"}}},
		{Type: EventTypeUsage, Usage: &Usage{InputTokens: 11}},
	}
	resp := AggregateAnthropicResponse("claude-sonnet-4-6", events)
	want := EstimateOutputTokens(`Hello worldlookup{"q":"x"}`)
	if want <= 0 || resp.Usage.OutputTokens != want {
		t.Fatalf("expected estimated output tokens %d, got %+v", want, resp.Usage)
	}
	if resp.Usage.InputTokens != 11 {
		t.Fatalf("input tokens mismatch: %+v", resp.Usage)
	}
}

func TestAggregateAnthropicResponse_ToolUseSetsStopReason(t *testing.T) {
	events := []KiroEvent{
		{Type: EventTypeToolUse, ToolUse: &KiroToolUse{ToolUseID: "toolu_1", Name: "lookup", Input: map[string]any{"q": "x"}}},
	}
	resp := AggregateAnthropicResponse("claude-sonnet-4-6", events)
	if resp.StopReason != "tool_use" {
		t.Fatalf("expected stop_reason=tool_use, got %s", resp.StopReason)
	}
}

func TestAggregateAnthropicResponse_ContextUsageOverridesStopReason(t *testing.T) {
	pct := 100.0
	events := []KiroEvent{
		{Type: EventTypeContextUsage, ContextUsagePercentage: &pct},
	}
	resp := AggregateAnthropicResponse("claude-sonnet-4-6", events)
	if resp.StopReason != "model_context_window_exceeded" {
		t.Fatalf("expected stop_reason=model_context_window_exceeded, got %s", resp.StopReason)
	}
	if resp.Usage.InputTokens != 200_000 {
		t.Fatalf("expected default 200000 input tokens, got %d", resp.Usage.InputTokens)
	}
}

func TestAggregateAnthropicResponse_ContextUsageUsesConfiguredWindow(t *testing.T) {
	pct := 37.5
	events := []KiroEvent{{Type: EventTypeContextUsage, ContextUsagePercentage: &pct}}
	resp := AggregateAnthropicResponseWithContextWindow("gpt-5.4", events, 1_000_000)
	if resp.Usage.InputTokens != 375_000 {
		t.Fatalf("expected 375000 input tokens, got %d", resp.Usage.InputTokens)
	}
}
