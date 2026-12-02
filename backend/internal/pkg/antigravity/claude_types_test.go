package antigravity

import (
	"encoding/json"
	"testing"
)

func TestTransformGeminiToClaude_ThoughtsTokenCountSetsThinkingTokens(t *testing.T) {
	body := []byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":11,"candidatesTokenCount":7,"thoughtsTokenCount":13,"cachedContentTokenCount":3}}}`)

	claudeBody, usage, err := TransformGeminiToClaude(body, "claude-sonnet-4-6-thinking")
	if err != nil {
		t.Fatalf("TransformGeminiToClaude returned error: %v", err)
	}
	if usage == nil {
		t.Fatal("expected usage")
	}
	if usage.OutputTokens != 20 {
		t.Fatalf("OutputTokens = %d, want 20", usage.OutputTokens)
	}
	if usage.ThinkingTokens != 13 {
		t.Fatalf("ThinkingTokens = %d, want 13", usage.ThinkingTokens)
	}
	usageMap := usageToMap(*usage)
	if usageMap["thinking_tokens"] != 13 {
		t.Fatalf("usageToMap thinking_tokens = %#v, want 13", usageMap["thinking_tokens"])
	}

	var resp map[string]any
	if err := json.Unmarshal(claudeBody, &resp); err != nil {
		t.Fatalf("unmarshal claude response: %v", err)
	}
	respUsage, ok := resp["usage"].(map[string]any)
	if !ok {
		t.Fatalf("response usage missing: %#v", resp["usage"])
	}
	if got := respUsage["thinking_tokens"]; got != float64(13) {
		t.Fatalf("response usage thinking_tokens = %#v, want 13", got)
	}
}

func TestTransformGeminiToClaude_ThoughtsTokenCountClampsInvalidValues(t *testing.T) {
	body := []byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":-4,"thoughtsTokenCount":-7,"cachedContentTokenCount":9}}}`)

	_, usage, err := TransformGeminiToClaude(body, "claude-sonnet-4-6-thinking")
	if err != nil {
		t.Fatalf("TransformGeminiToClaude returned error: %v", err)
	}
	if usage == nil {
		t.Fatal("expected usage")
	}
	if usage.InputTokens != 0 {
		t.Fatalf("InputTokens = %d, want 0", usage.InputTokens)
	}
	if usage.OutputTokens != 0 {
		t.Fatalf("OutputTokens = %d, want 0", usage.OutputTokens)
	}
	if usage.ThinkingTokens != 0 {
		t.Fatalf("ThinkingTokens = %d, want 0", usage.ThinkingTokens)
	}
}

func TestDefaultModels_ContainsNewAndLegacyImageModels(t *testing.T) {
	t.Parallel()

	models := DefaultModels()
	byID := make(map[string]ClaudeModel, len(models))
	for _, m := range models {
		byID[m.ID] = m
	}

	requiredIDs := []string{
		"gemini-4-carbon",
		"claude-fable-5-1",
		"claude-fable-5",
		"claude-opus-4-8",
		"claude-opus-4-6-thinking",
		"gemini-2.5-flash-image",
		"gemini-2.5-flash-image-preview",
		"gemini-3.1-flash-image",
		"gemini-3.1-flash-image-preview",
		"gemini-3-pro-image", // legacy compatibility
		"gemini-3.6-flash",
		"gemini-3.6-flash-high",
		"gemini-3.6-flash-low",
		"gemini-3.6-flash-medium",
		"gemini-3.6-flash-tiered",
		"gemini-3.7-flash",
		"gemini-3.7-flash-high",
		"gemini-3.7-flash-low",
		"gemini-3.7-flash-medium",
		"gemini-3.7-flash-tiered",
		"gemini-3.8-flash",
		"gemini-3.8-flash-high",
		"gemini-3.8-flash-low",
		"gemini-3.8-flash-medium",
		"gemini-3.8-flash-tiered",
		"gemini-4-argon-high",
		"gemini-4-argon-low",
		"gemini-4-argon-medium",
		"claude-opus-5-5-high",
		"claude-opus-5-5-low",
		"claude-opus-5-5-medium",
		"claude-sonnet-5-5-high",
		"claude-sonnet-5-5-low",
		"claude-sonnet-5-5-medium",
	}

	for _, id := range requiredIDs {
		if _, ok := byID[id]; !ok {
			t.Fatalf("expected model %q to be exposed in DefaultModels", id)
		}
	}
}

func TestClaudeContentItem_ThinkingAlwaysHasSignature(t *testing.T) {
	t.Parallel()

	data, err := json.Marshal(ClaudeContentItem{Type: "thinking", Thinking: "plan"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), `{"thinking":"plan","signature":"","type":"thinking"}`; got != want {
		t.Fatalf("thinking block = %s, want %s", got, want)
	}

	data, err = json.Marshal(ClaudeContentItem{Type: "text", Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), `{"type":"text","text":"hi"}`; got != want {
		t.Fatalf("text block = %s, want %s", got, want)
	}
}

func TestClaudeContentItem_SignedEmptyTextHasExplicitText(t *testing.T) {
	data, err := json.Marshal(ClaudeContentItem{Type: "text", Signature: "synthetic-text-signature"})
	if err != nil {
		t.Fatal(err)
	}
	var block map[string]any
	if err := json.Unmarshal(data, &block); err != nil {
		t.Fatal(err)
	}
	if text, ok := block["text"]; !ok || text != "" {
		t.Fatalf("signed empty text must include text:\"\": %s", data)
	}
	if block["signature"] != "synthetic-text-signature" || block["type"] != "text" {
		t.Fatalf("signature must remain on the text block: %s", data)
	}
	if _, ok := block["thinking"]; ok {
		t.Fatalf("text signature must not become thinking: %s", data)
	}
}

func TestIsGeminiReasoningModel_IncludesProAgent(t *testing.T) {
	t.Parallel()

	if !IsGeminiReasoningModel("gemini-4-carbon") {
		t.Fatal("expected Carbon to be recognized as a Gemini reasoning model")
	}
	if !IsGeminiReasoningModel("gemini-pro-agent") {
		t.Fatal("expected gemini-pro-agent to be recognized as a Gemini reasoning model")
	}
	if !IsGeminiReasoningModel("gemini-3.8-flash-high") {
		t.Fatal("expected gemini-3.8-flash-high to be recognized as a Gemini reasoning model")
	}
	if !IsGeminiReasoningModel("gemini-4-argon") {
		t.Fatal("expected gemini-4-argon to be recognized as a Gemini reasoning model")
	}
	if !IsGeminiReasoningModel("gemini-4-argon-high") {
		t.Fatal("expected gemini-4-argon-high to be recognized as a Gemini reasoning model")
	}
	if IsGeminiReasoningModel("gemini-2.5-flash") {
		t.Fatal("did not expect gemini-2.5-flash to be recognized as a Gemini reasoning model")
	}
}
