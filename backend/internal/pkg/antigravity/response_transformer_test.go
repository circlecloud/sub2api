//go:build unit

package antigravity

import (
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- Task 7: 验证 generateRandomID 和降级碰撞防护 ---

func TestGenerateRandomID_Uniqueness(t *testing.T) {
	seen := make(map[string]struct{}, 100)
	for i := 0; i < 100; i++ {
		id := generateRandomID()
		require.Len(t, id, 12, "ID 长度应为 12")
		_, dup := seen[id]
		require.False(t, dup, "第 %d 次调用生成了重复 ID: %s", i, id)
		seen[id] = struct{}{}
	}
}

func TestFallbackCounter_Increments(t *testing.T) {
	// 验证 fallbackCounter 的原子递增行为确保降级分支不会生成相同 seed
	before := atomic.LoadUint64(&fallbackCounter)
	cnt1 := atomic.AddUint64(&fallbackCounter, 1)
	cnt2 := atomic.AddUint64(&fallbackCounter, 1)
	require.Equal(t, before+1, cnt1, "第一次递增应为 before+1")
	require.Equal(t, before+2, cnt2, "第二次递增应为 before+2")
	require.NotEqual(t, cnt1, cnt2, "连续两次递增的计数器值应不同")
}

func TestFallbackCounter_ConcurrentIncrements(t *testing.T) {
	// 验证并发递增的原子性 — 每次递增都应产生唯一值
	const goroutines = 50
	results := make([]uint64, goroutines)
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func(idx int) {
			defer wg.Done()
			results[idx] = atomic.AddUint64(&fallbackCounter, 1)
		}(i)
	}
	wg.Wait()

	// 所有结果应唯一
	seen := make(map[uint64]bool, goroutines)
	for _, v := range results {
		assert.False(t, seen[v], "并发递增产生了重复值: %d", v)
		seen[v] = true
	}
}

func TestGenerateRandomID_Charset(t *testing.T) {
	const validChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	validSet := make(map[byte]struct{}, len(validChars))
	for i := 0; i < len(validChars); i++ {
		validSet[validChars[i]] = struct{}{}
	}

	for i := 0; i < 50; i++ {
		id := generateRandomID()
		for j := 0; j < len(id); j++ {
			_, ok := validSet[id[j]]
			require.True(t, ok, "ID 包含非法字符: %c (ID=%s)", id[j], id)
		}
	}
}

func TestGenerateRandomID_Length(t *testing.T) {
	for i := 0; i < 100; i++ {
		id := generateRandomID()
		assert.Len(t, id, 12, "每次生成的 ID 长度应为 12")
	}
}

func TestGenerateRandomID_ConcurrentUniqueness(t *testing.T) {
	// 验证并发调用不会产生重复 ID
	const goroutines = 100
	results := make([]string, goroutines)
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func(idx int) {
			defer wg.Done()
			results[idx] = generateRandomID()
		}(i)
	}
	wg.Wait()

	seen := make(map[string]bool, goroutines)
	for _, id := range results {
		assert.False(t, seen[id], "并发调用产生了重复 ID: %s", id)
		seen[id] = true
	}
}

// All parts and signatures are synthetic. Both response paths are replayed through
// the next Messages request twice, so signatures cannot migrate between blocks.
func TestMessagesSignatureRoundTrip(t *testing.T) {
	thinking := ClaudeContentItem{Type: "thinking", Thinking: "plan", Signature: "synthetic-thought"}
	signedText := ClaudeContentItem{Type: "text", Text: "answer", Signature: "synthetic-answer"}
	emptyText := ClaudeContentItem{Type: "text", Signature: "synthetic-empty"}
	plainText := ClaudeContentItem{Type: "text", Text: "body"}
	tool := ClaudeContentItem{Type: "tool_use", ID: "tool-synthetic", Name: "read", Input: map[string]any{"path": "fixture"}, Signature: "synthetic-tool"}
	toPart := func(block ClaudeContentItem) GeminiPart {
		part := GeminiPart{Text: block.Text, ThoughtSignature: block.Signature}
		if block.Type == "thinking" {
			part.Text, part.Thought = block.Thinking, true
		} else if block.Type == "tool_use" {
			part.FunctionCall = &GeminiFunctionCall{ID: block.ID, Name: block.Name, Args: block.Input}
		}
		return part
	}
	for _, tc := range []struct {
		name   string
		blocks []ClaudeContentItem
		parts  []GeminiPart
	}{
		{name: "same_part_thinking", blocks: []ClaudeContentItem{thinking}},
		{name: "same_part_text", blocks: []ClaudeContentItem{signedText}},
		{
			name:   "thought_signature_arrives_later",
			blocks: []ClaudeContentItem{thinking, emptyText, plainText},
			parts: []GeminiPart{
				{Text: "plan", Thought: true},
				{Thought: true, ThoughtSignature: thinking.Signature},
				{ThoughtSignature: emptyText.Signature},
				{Text: "body"},
			},
		},
		{
			name:   "thought_signature_before_text",
			blocks: []ClaudeContentItem{thinking, plainText},
			parts: []GeminiPart{
				{Thought: true, ThoughtSignature: thinking.Signature},
				{Text: "plan", Thought: true},
				{Text: "body"},
			},
		},
		{
			name:   "fragmented_text_around_signed_part",
			blocks: []ClaudeContentItem{plainText, signedText, plainText},
			parts: []GeminiPart{
				{Text: "bo"}, {Text: "dy"},
				{Text: signedText.Text, ThoughtSignature: signedText.Signature},
				{Text: "bo"}, {Text: "dy"},
			},
		},
		{name: "thought_then_independent_signature_then_body", blocks: []ClaudeContentItem{thinking, emptyText, plainText}},
		{name: "thought_then_independent_signature_at_end", blocks: []ClaudeContentItem{thinking, emptyText}},
		{name: "body_then_independent_signature_at_end", blocks: []ClaudeContentItem{plainText, emptyText}},
		{name: "signature_before_body", blocks: []ClaudeContentItem{emptyText, plainText}},
		{name: "signature_before_thinking", blocks: []ClaudeContentItem{emptyText, thinking, plainText}},
		{name: "consecutive_independent_signatures", blocks: []ClaudeContentItem{emptyText, {Type: "text", Signature: "synthetic-second"}, plainText}},
		{name: "alternating_blocks", blocks: []ClaudeContentItem{plainText, thinking, signedText, emptyText, tool, {Type: "text", Signature: "synthetic-after-tool"}, thinking, plainText}},
		{name: "signature_only", blocks: []ClaudeContentItem{emptyText}},
		{name: "multiple_signatures_only", blocks: []ClaudeContentItem{emptyText, {Type: "text", Signature: "synthetic-second"}}},
		{name: "thought_signature_only", blocks: []ClaudeContentItem{{Type: "thinking", Signature: "synthetic-thought-only"}}},
		{name: "empty_thought_signature_then_body", blocks: []ClaudeContentItem{{Type: "thinking", Signature: "synthetic-thought-only"}, plainText}},
		{name: "zero_content", blocks: []ClaudeContentItem{}},
	} {
		for _, wrapped := range []bool{false, true} {
			for _, mode := range []string{"nonstream", "stream_finish_reason", "stream_eof"} {
				name := tc.name + "/" + mode
				if wrapped {
					name += "/wrapped"
				} else {
					name += "/direct"
				}
				t.Run(name, func(t *testing.T) {
					wantReplayParts := make([]GeminiPart, 0, len(tc.blocks))
					for _, block := range tc.blocks {
						wantReplayParts = append(wantReplayParts, toPart(block))
					}
					parts := wantReplayParts
					if tc.parts != nil {
						parts = tc.parts
					}
					for round := 0; round < 2; round++ {
						usage := &GeminiUsageMetadata{PromptTokenCount: 100, CachedContentTokenCount: 30, CandidatesTokenCount: 20, ThoughtsTokenCount: 5}
						var blocks []ClaudeContentItem
						var gotUsage *ClaudeUsage
						if mode == "nonstream" {
							response := signatureTestResponse(parts, "STOP", usage)
							body, err := json.Marshal(response)
							require.NoError(t, err)
							if wrapped {
								body = append(append([]byte(`{"response":`), body...), '}')
							}
							body, gotUsage, err = TransformGeminiToClaude(body, "gemini-synthetic")
							require.NoError(t, err)
							var message ClaudeResponse
							require.NoError(t, json.Unmarshal(body, &message))
							blocks = message.Content
						} else {
							processor := NewStreamingProcessor("gemini-synthetic")
							var events []byte
							expectContent := false
							for _, part := range parts {
								body, err := json.Marshal(signatureTestResponse([]GeminiPart{part}, "", usage))
								require.NoError(t, err)
								if wrapped {
									body = append(append([]byte(`{"response":`), body...), '}')
								}
								emitted := processor.ProcessLine("data: " + string(body))
								events = append(events, emitted...)
								if part.Text != "" || part.FunctionCall != nil {
									expectContent = true
								}
								require.Equal(t, expectContent, processor.HasContent(), "opaque signature must not count as output")
								if part.Text == "" && part.FunctionCall == nil {
									require.NotContains(t, string(emitted), `"text_delta"`)
									require.NotContains(t, string(emitted), `"thinking_delta"`)
								}
							}
							finishReason := ""
							if mode == "stream_finish_reason" {
								finishReason = "STOP"
							}
							body, err := json.Marshal(signatureTestResponse(nil, finishReason, usage))
							require.NoError(t, err)
							if wrapped {
								body = append(append([]byte(`{"response":`), body...), '}')
							}
							events = append(events, processor.ProcessLine("data: "+string(body))...)
							final, finalUsage := processor.Finish()
							events = append(events, final...)
							gotUsage = finalUsage
							blocks = signatureTestBlocks(t, events)
							require.Equal(t, expectContent, processor.HasContent())
							again, _ := processor.Finish()
							require.Empty(t, again, "Finish must not repeat signatures or terminal events")
						}
						require.Equal(t, tc.blocks, blocks)
						require.Equal(t, &ClaudeUsage{InputTokens: 70, OutputTokens: 25, CacheReadInputTokens: 30, ThinkingTokens: 5}, gotUsage, "usage must not count opaque signatures or thoughts twice")

						content, err := json.Marshal(blocks)
						require.NoError(t, err)
						request, err := TransformClaudeToGemini(&ClaudeRequest{
							Model: "gemini-synthetic",
							Messages: []ClaudeMessage{
								{Role: "user", Content: json.RawMessage(`"start"`)},
								{Role: "assistant", Content: content},
								{Role: "user", Content: json.RawMessage(`"continue"`)},
							},
						}, "synthetic-project", "gemini-synthetic")
						require.NoError(t, err)
						var replay V1InternalRequest
						require.NoError(t, json.Unmarshal(request, &replay))
						if len(parts) == 0 {
							require.Len(t, replay.Request.Contents, 2)
						} else {
							require.Len(t, replay.Request.Contents, 3)
							require.Equal(t, "model", replay.Request.Contents[1].Role)
							require.Equal(t, wantReplayParts, replay.Request.Contents[1].Parts, "next Messages request must preserve signed part ownership")
							parts = replay.Request.Contents[1].Parts
						}
					}
				})
			}
		}
	}
}

func TestSignatureModesKeepProtocolSpecificMapping(t *testing.T) {
	for _, tc := range []struct {
		name          string
		parts         []GeminiPart
		messages      []ClaudeContentItem
		compatibility []ClaudeContentItem
	}{
		{
			name:          "signed_text",
			parts:         []GeminiPart{{Text: "answer", ThoughtSignature: "synthetic-text"}},
			messages:      []ClaudeContentItem{{Type: "text", Text: "answer", Signature: "synthetic-text"}},
			compatibility: []ClaudeContentItem{{Type: "text", Text: "answer"}, {Type: "thinking", Signature: "synthetic-text"}},
		},
		{
			name:          "independent_signature",
			parts:         []GeminiPart{{ThoughtSignature: "synthetic-empty"}},
			messages:      []ClaudeContentItem{{Type: "text", Signature: "synthetic-empty"}},
			compatibility: []ClaudeContentItem{},
		},
		{
			name:          "signed_thinking",
			parts:         []GeminiPart{{Text: "plan", Thought: true, ThoughtSignature: "synthetic-thought"}},
			messages:      []ClaudeContentItem{{Type: "thinking", Thinking: "plan", Signature: "synthetic-thought"}},
			compatibility: []ClaudeContentItem{{Type: "thinking", Thinking: "plan", Signature: "synthetic-thought"}},
		},
		{
			name: "thinking_text_and_independent_signature",
			parts: []GeminiPart{
				{Text: "plan", Thought: true, ThoughtSignature: "synthetic-thought"},
				{Text: "answer", ThoughtSignature: "synthetic-text"},
				{ThoughtSignature: "synthetic-empty"},
			},
			messages:      []ClaudeContentItem{{Type: "thinking", Thinking: "plan", Signature: "synthetic-thought"}, {Type: "text", Text: "answer", Signature: "synthetic-text"}, {Type: "text", Signature: "synthetic-empty"}},
			compatibility: []ClaudeContentItem{{Type: "thinking", Thinking: "plan", Signature: "synthetic-thought"}, {Type: "text", Text: "answer"}, {Type: "thinking", Signature: "synthetic-text"}},
		},
	} {
		for _, mode := range []SignatureMode{SignatureModeMessages, SignatureModeCompatibility} {
			name := tc.name + "/messages"
			want := tc.messages
			if mode == SignatureModeCompatibility {
				name = tc.name + "/compatibility"
				want = tc.compatibility
			}
			t.Run(name, func(t *testing.T) {
				body, err := json.Marshal(signatureTestResponse(tc.parts, "STOP", nil))
				require.NoError(t, err)
				converted, _, err := TransformGeminiToClaudeWithSignatureMode(body, "synthetic", mode)
				require.NoError(t, err)
				var response ClaudeResponse
				require.NoError(t, json.Unmarshal(converted, &response))
				require.Equal(t, want, response.Content)
				processor := NewStreamingProcessorWithSignatureMode("synthetic", mode)
				var events []byte
				for _, part := range tc.parts {
					body, err := json.Marshal(signatureTestResponse([]GeminiPart{part}, "", nil))
					require.NoError(t, err)
					events = append(events, processor.ProcessLine("data: "+string(body))...)
				}
				final, _ := processor.Finish()
				events = append(events, final...)
				require.Equal(t, want, signatureTestBlocks(t, events))
			})
		}
	}
}

func signatureTestResponse(parts []GeminiPart, finishReason string, usage *GeminiUsageMetadata) GeminiResponse {
	return GeminiResponse{
		ResponseID:    "synthetic-response",
		Candidates:    []GeminiCandidate{{Content: &GeminiContent{Role: "model", Parts: parts}, FinishReason: finishReason}},
		UsageMetadata: usage,
	}
}

// Reconstruct the public Messages stream and validate block lifetimes, rather
// than accepting signature strings that merely appear somewhere in the SSE.
func signatureTestBlocks(t *testing.T, events []byte) []ClaudeContentItem {
	t.Helper()
	blocks := make([]ClaudeContentItem, 0)
	open := -1
	messageStops := 0
	for _, line := range strings.Split(string(events), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event struct {
			Type         string          `json:"type"`
			Index        int             `json:"index"`
			ContentBlock json.RawMessage `json:"content_block"`
			Delta        struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Thinking    string `json:"thinking"`
				Signature   string `json:"signature"`
				PartialJSON string `json:"partial_json"`
			} `json:"delta"`
		}
		require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event))
		switch event.Type {
		case "content_block_start":
			require.Equal(t, -1, open)
			require.Equal(t, len(blocks), event.Index)
			var block ClaudeContentItem
			require.NoError(t, json.Unmarshal(event.ContentBlock, &block))
			if block.Type == "text" && block.Signature != "" {
				var raw map[string]any
				require.NoError(t, json.Unmarshal(event.ContentBlock, &raw))
				require.Contains(t, raw, "text", "signed text block must explicitly include text")
			}
			blocks = append(blocks, block)
			open = event.Index
		case "content_block_delta":
			require.Equal(t, open, event.Index)
			require.GreaterOrEqual(t, open, 0)
			block := &blocks[open]
			switch event.Delta.Type {
			case "text_delta":
				require.Equal(t, "text", block.Type)
				block.Text += event.Delta.Text
			case "thinking_delta":
				require.Equal(t, "thinking", block.Type)
				block.Thinking += event.Delta.Thinking
			case "signature_delta":
				require.Equal(t, "thinking", block.Type)
				block.Signature += event.Delta.Signature
			case "input_json_delta":
				require.NoError(t, json.Unmarshal([]byte(event.Delta.PartialJSON), &block.Input))
			}
		case "content_block_stop":
			require.Equal(t, open, event.Index)
			open = -1
		case "message_stop":
			require.Equal(t, -1, open)
			messageStops++
		}
	}
	require.Equal(t, -1, open)
	require.Equal(t, 1, messageStops)
	return blocks
}

func BenchmarkGenerateRandomID(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = generateRandomID()
	}
}
