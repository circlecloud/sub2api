package antigravityide

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

// History fixtures use the same-family thought/answer/signature and tool-result
// shapes in fixed-source agcore/signature_replay_test.go. response.sse pins the
// cumulative-snapshot and explicit-zero rules in its response decoder.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
func fixedPlan() V1InternalPlan {
	return V1InternalPlan{Project: "fixture-project", Model: "gemini-3.8-flash-high", RequestID: "agent-cascade-trajectory-1", SessionID: "-12345", ConversationID: "cascade", TrajectoryID: "trajectory", Labels: map[string]string{"cascade_id": "cascade", "trajectory_id": "trajectory", "last_step_index": "0"}}
}
func object(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var result map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result
}
func parts(t *testing.T, data []byte) []map[string]any {
	t.Helper()
	request := object(t, data)["request"].(map[string]any)
	var result []map[string]any
	for _, content := range request["contents"].([]any) {
		for _, part := range content.(map[string]any)["parts"].([]any) {
			result = append(result, part.(map[string]any))
		}
	}
	return result
}

func TestMessagesSourceEnvelopeThinkingSystemAndToolSchema(t *testing.T) {
	wire, plan, err := PrepareMessages(fixture(t, "messages_history.json"), fixedPlan())
	if err != nil {
		t.Fatal(err)
	}
	envelope := object(t, wire)
	if envelope["project"] != "fixture-project" || envelope["requestId"] != "agent-cascade-trajectory-1" || envelope["userAgent"] != "antigravity" || envelope["requestType"] != "agent" || plan.EffectiveAction() != "streamGenerateContent" {
		t.Fatalf("envelope: %s", wire)
	}
	request := envelope["request"].(map[string]any)
	if request["sessionId"] != "-12345" {
		t.Fatalf("session: %v", request["sessionId"])
	}
	system := request["systemInstruction"].(map[string]any)
	systemParts := system["parts"].([]any)
	if system["role"] != "user" || len(systemParts) != 1 || systemParts[0].(map[string]any)["text"] != "caller first\n\ncaller second" {
		t.Fatalf("system: %v", system)
	}
	config := request["generationConfig"].(map[string]any)
	thinking := config["thinkingConfig"].(map[string]any)
	if thinking["thinkingLevel"] != "HIGH" || thinking["includeThoughts"] != true {
		t.Fatalf("thinking: %v", thinking)
	}
	if _, ok := thinking["thinkingBudget"]; ok {
		t.Fatalf("level also has budget: %v", thinking)
	}
	tool := request["tools"].([]any)[0].(map[string]any)
	declaration := tool["functionDeclarations"].([]any)[0].(map[string]any)
	schema := declaration["parameters"].(map[string]any)
	if _, ok := schema["$schema"]; ok {
		t.Fatalf("unclean schema: %v", schema)
	}
	if !bytes.Contains(wire, []byte(`"functionResponse"`)) || !bytes.Contains(wire, []byte("file body")) {
		t.Fatalf("missing tool result: %s", wire)
	}
	if _, ok := request["safetySettings"]; ok {
		t.Fatal("unexpected safetySettings")
	}
}

func TestSourceSignatureReplayRules(t *testing.T) {
	for _, test := range []struct {
		name, model, signature string
		keepThought            bool
	}{
		{"same-family", "gemini-3.8-flash-high", "EsgKCsUKQUJDRA==", true},
		{"unsigned-turn", "gemini-3.8-flash-high", "", false},
		{"cross-family", "claude-opus-5-5-high", "EsgKCsUKQUJDRA==", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			text := map[string]any{"type": "text", "text": "answer"}
			if test.signature != "" {
				text["signature"] = test.signature
			}
			body, _ := json.Marshal(map[string]any{"model": test.model, "max_tokens": 32768, "messages": []any{
				map[string]any{"role": "user", "content": "question"},
				map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "thinking", "thinking": "reason"}, text}},
				map[string]any{"role": "user", "content": "follow up"},
			}})
			plan := fixedPlan()
			plan.Model = test.model
			wire, err := EncodeMessages(body, plan)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, part := range parts(t, wire) {
				if thought, _ := part["thought"].(bool); thought {
					found = true
					if _, ok := part["thoughtSignature"]; ok {
						t.Fatalf("invented thought signature: %v", part)
					}
				}
			}
			if found != test.keepThought {
				t.Fatalf("thought kept=%v want %v: %s", found, test.keepThought, wire)
			}
		})
	}
}

func TestParallelToolSignaturesAndResultReplay(t *testing.T) {
	for _, signedLater := range []bool{false, true} {
		t.Run(map[bool]string{false: "unsigned", true: "later-real-signature"}[signedLater], func(t *testing.T) {
			second := map[string]any{"type": "tool_use", "id": "call2", "name": "lookup", "input": map[string]any{"n": 2}}
			if signedLater {
				second["signature"] = "EsgKCsUKQUJDRA=="
			}
			body, _ := json.Marshal(map[string]any{"model": "gemini-3.8-flash-high", "max_tokens": 32768, "tools": []any{map[string]any{"name": "lookup", "input_schema": map[string]any{"type": "object"}}}, "messages": []any{
				map[string]any{"role": "user", "content": "question"},
				map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "call1", "name": "lookup", "input": map[string]any{"n": 1}}, second}},
				map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "call1", "content": "one"}, map[string]any{"type": "tool_result", "tool_use_id": "call2", "content": "two"}}},
			}})
			wire, err := EncodeMessages(body, fixedPlan())
			if err != nil {
				t.Fatal(err)
			}
			var calls []map[string]any
			for _, part := range parts(t, wire) {
				if part["functionCall"] != nil {
					calls = append(calls, part)
				}
			}
			if len(calls) != 2 {
				t.Fatalf("calls %s", wire)
			}
			if signedLater {
				if calls[0]["thoughtSignature"] != nil || calls[1]["thoughtSignature"] != "EsgKCsUKQUJDRA==" {
					t.Fatalf("signed later: %v", calls)
				}
			} else if calls[0]["thoughtSignature"] != geminiUnsignedToolCallToken || calls[1]["thoughtSignature"] != nil {
				t.Fatalf("unsigned parallel: %v", calls)
			}
		})
	}
}

func TestNativeGeminiPreservesExtensionsAndSourceControls(t *testing.T) {
	wire, _, err := PrepareGemini(fixture(t, "gemini_history.json"), fixedPlan())
	if err != nil {
		t.Fatal(err)
	}
	request := object(t, wire)["request"].(map[string]any)
	config := request["generationConfig"].(map[string]any)
	if config["responseMimeType"] != "application/json" || config["responseSchema"] == nil || request["cachedContent"] != "fixture-cache" {
		t.Fatalf("native fields lost: %s", wire)
	}
	if _, ok := request["safetySettings"]; ok {
		t.Fatal("safetySettings retained")
	}
	if !bytes.Contains(wire, []byte(`"inlineData"`)) || !bytes.Contains(wire, []byte(`"thought":true`)) || !bytes.Contains(wire, []byte(`"thoughtSignature":"EsgKCsUKQUJDRA=="`)) {
		t.Fatalf("native history changed: %s", wire)
	}
	if _, _, err := PrepareGemini([]byte(`{"contents":[{"role":"user","parts":[{"text":"draw"}]}]}`), V1InternalPlan{Model: "gemini-3.1-flash-image"}); !errors.Is(err, ErrNativeGeminiRequest) {
		t.Fatalf("native image boundary: %v", err)
	}
}

func TestFiniteImageAndSearchPlans(t *testing.T) {
	for _, test := range []struct{ name, model, body, intent string }{
		{"search", "gemini-3.8-flash-high", `{"model":"gemini-3.8-flash-high","messages":[{"role":"user","content":"search for something"}],"tools":[{"type":"web_search_20250305","name":"web_search"}]}`, "web_search"},
		{"image", "gemini-3.1-flash-image", `{"model":"gemini-3.1-flash-image","messages":[{"role":"user","content":"draw a landscape"}]}`, "image_gen"},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire, plan, err := PrepareMessages([]byte(test.body), V1InternalPlan{Project: "project", Model: test.model})
			if err != nil {
				t.Fatal(err)
			}
			if plan.EffectiveAction() != "generateContent" || string(plan.Intent) != test.intent || plan.RequestType != test.intent {
				t.Fatalf("finite plan: %+v", plan)
			}
			if object(t, wire)["requestType"] != test.intent {
				t.Fatalf("finite envelope: %s", wire)
			}
			if test.name == "search" && (plan.Model != webSearchFallbackModel || plan.RequestID != "") {
				t.Fatalf("search envelope: %+v", plan)
			}
		})
	}
}

func TestSourceDefaultPromptAndNoFunctionsShape(t *testing.T) {
	wire, err := EncodeMessages([]byte(`{"model":"gemini-3.8-flash-high","max_tokens":1024,"messages":[{"role":"user","content":"hello"}]}`), fixedPlan())
	if err != nil {
		t.Fatal(err)
	}
	request := object(t, wire)["request"].(map[string]any)
	if _, ok := request["systemInstruction"]; ok {
		t.Fatalf("unexpected system injection: %s", wire)
	}
	tool := request["tools"].([]any)[0].(map[string]any)
	if len(tool["functionDeclarations"].([]any)) != 0 || request["toolConfig"].(map[string]any)["functionCallingConfig"].(map[string]any)["mode"] != "NONE" {
		t.Fatalf("no-functions: %s", wire)
	}
}

func TestSSEStreamingAggregationAndCumulativeUsage(t *testing.T) {
	reader := NewSSEReader(bytes.NewReader(fixture(t, "response.sse")), 0)
	stream := NewStreamingProcessor("requested-model")
	collector := NewNonStreamingProcessor()
	native := NewGeminiPassthroughProcessor()
	var frames []*V1InternalResponse
	var collected *ClaudeResponse
	var output bytes.Buffer
	for {
		frame, err := reader.ReadFrame()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		output.Write(stream.ProcessLine(frame.ProcessLine()))
		native.ProcessLine(frame.ProcessLine())
		collected, err = collector.ProcessLine(frame.ProcessLine(), "requested-model")
		if err != nil {
			t.Fatal(err)
		}
		if !frame.Done {
			decoded, err := DecodeV1InternalResponse([]byte(frame.Data))
			if err != nil {
				t.Fatal(err)
			}
			frames = append(frames, decoded)
		}
	}
	final, usage := stream.Finish()
	output.Write(final)
	if stream.Err() != nil || collector.ValidateTerminal() != nil || native.ValidateTerminal() != nil {
		t.Fatalf("terminal: %v / %v / %v", stream.Err(), collector.Err(), native.Err())
	}
	if usage.InputTokens != 100 || usage.CacheReadInputTokens != 0 || usage.OutputTokens != 13 || usage.ThinkingTokens != 5 {
		t.Fatalf("cumulative usage: %+v", usage)
	}
	if strings.Count(output.String(), "event: message_start") != 1 || strings.Count(output.String(), "event: message_stop") != 1 || !strings.Contains(output.String(), `"signature":"EsgKCsUKQUJDRA=="`) {
		t.Fatalf("events: %s", output.Bytes())
	}
	encoded, _ := json.Marshal(collected)
	if collected.Model != "requested-model" || collected.ID != "fixture-response" || collected.Usage.OutputTokens != 13 || !bytes.Contains(encoded, []byte("9007199254740993")) || !bytes.Contains(encoded, []byte("answer")) {
		t.Fatalf("Messages aggregate: %s", encoded)
	}
	response, nativeUsage, err := AggregateGemini(frames, native.TerminalSeen())
	if err != nil {
		t.Fatal(err)
	}
	if nativeUsage.OutputTokens != 13 || response.ResponseID != "fixture-response" || len(response.Candidates) != 1 || len(response.Candidates[0].Content.Parts) != 3 {
		t.Fatalf("native aggregate: %+v", response)
	}
}

func TestDoneTerminalAndTruncatedStream(t *testing.T) {
	content := `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]}}],"usageMetadata":{"promptTokenCount":3}}}`
	stream := NewStreamingProcessor("model")
	stream.ProcessLine(content)
	if final, usage := stream.Finish(); len(final) != 0 || !errors.Is(stream.Err(), ErrMissingTerminal) || usage.InputTokens != 3 {
		t.Fatalf("truncated: %q %+v %v", final, usage, stream.Err())
	}
	collector := NewNonStreamingProcessor()
	collector.ProcessLine(content, "model")
	collected, err := collector.ProcessLine("data: [DONE]", "model")
	if err != nil || collector.ValidateTerminal() != nil {
		t.Fatalf("DONE terminal: %v", err)
	}
	if len(collected.Content) != 1 || collected.Content[0].Text != "partial" {
		t.Fatalf("DONE aggregate: %+v", collected)
	}
	decoded, err := DecodeV1InternalResponse([]byte(strings.TrimPrefix(content, "data: ")))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AggregateGemini([]*V1InternalResponse{decoded}); !errors.Is(err, ErrMissingTerminal) {
		t.Fatalf("missing terminal allowed: %v", err)
	}
	if _, _, err := AggregateGemini([]*V1InternalResponse{decoded}, true); err != nil {
		t.Fatal(err)
	}
}

func TestSSEFrameBoundariesAndLimits(t *testing.T) {
	reader := NewSSEReader(strings.NewReader(": heartbeat\r\nevent: chunk\r\nid: 17\r\ndata: {\r\ndata: \"usageMetadata\":{}}\r\n\r\ndata: [DONE]"), 1024)
	frame, err := reader.ReadFrame()
	if err != nil {
		t.Fatal(err)
	}
	if frame.Event != "chunk" || frame.ID != "17" || frame.Data != "{\n\"usageMetadata\":{}}" {
		t.Fatalf("multiline: %+v", frame)
	}
	frame, err = reader.ReadFrame()
	if err != nil || !frame.Done {
		t.Fatalf("EOF frame: %+v %v", frame, err)
	}
	if _, err := NewSSEReader(strings.NewReader("data: "+strings.Repeat("x", 20)), 10).ReadFrame(); !errors.Is(err, ErrSSEFrameTooLarge) {
		t.Fatalf("frame limit: %v", err)
	}
}

func TestAggregatePreservesSignaturePartBoundaries(t *testing.T) {
	frame, err := DecodeV1InternalResponse([]byte(`{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"unsigned before"},{"text":"signed","thoughtSignature":"EsgKCsUKQUJDRA=="},{"text":"unsigned after"},{"thoughtSignature":"EsgKCsUKRUZHSA=="}]},"finishReason":"STOP"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	response, _, err := AggregateGemini([]*V1InternalResponse{frame})
	if err != nil {
		t.Fatal(err)
	}
	parts := response.Candidates[0].Content.Parts
	if len(parts) != 4 || parts[0].ThoughtSignature != "" || parts[1].Text != "signed" || parts[1].ThoughtSignature != "EsgKCsUKQUJDRA==" || parts[2].ThoughtSignature != "" || parts[3].Text != "" {
		t.Fatalf("signature boundaries changed: %+v", parts)
	}
}

func TestUpstreamErrorsAndLosslessArguments(t *testing.T) {
	upstream := ParseUpstreamError(429, []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"2s"}]}}`))
	if upstream.StatusCode != 429 || upstream.RetryDelay.Seconds() != 2 {
		t.Fatalf("RPC error: %+v", upstream)
	}
	if _, err := DecodeV1InternalResponse([]byte(`{"response":{"candidates":null}}`)); !errors.Is(err, ErrInvalidUpstreamResponse) {
		t.Fatalf("malformed accepted: %v", err)
	}
	stream := NewStreamingProcessor("model")
	stream.ProcessLine(`data: {"error":{"code":429,"status":"RESOURCE_EXHAUSTED"}}`)
	var observed *UpstreamError
	if !errors.As(stream.Err(), &observed) || observed.StatusCode != 429 {
		t.Fatalf("SSE RPC error: %v", stream.Err())
	}
}
