package antigravityide

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestNativeAggregateRetainsRawExtensionsAndExplicitZeroUsage(t *testing.T) {
	reader := NewSSEReader(bytes.NewReader(fixture(t, "response_extensions.sse")), 0)
	var frames []*V1InternalResponse
	for {
		frame, err := reader.ReadFrame()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if frame.Done {
			continue
		}
		decoded, err := DecodeV1InternalResponse([]byte(frame.Data))
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, decoded)
	}
	response, usage, err := AggregateGemini(frames)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	result := object(t, encoded)
	if result["futureResponse"].(map[string]any)["version"] != "last" || result["finalExtension"] != "tail" {
		t.Fatalf("top-level extension lost: %s", encoded)
	}
	candidate := result["candidates"].([]any)[0].(map[string]any)
	if candidate["safetyRatings"] == nil || candidate["citationMetadata"] == nil || candidate["futureCandidate"] != "last" {
		t.Fatalf("candidate metadata lost: %s", encoded)
	}
	content := candidate["content"].(map[string]any)
	if content["futureContent"] != "content-extension" || content["parts"].([]any)[0].(map[string]any)["futurePart"].(map[string]any)["value"] != json.Number("9007199254740993") {
		t.Fatalf("content extension lost: %s", encoded)
	}
	if candidate["groundingMetadata"].(map[string]any)["providerGrounding"].(map[string]any)["value"] != json.Number("9007199254740993") {
		t.Fatalf("grounding extension lost: %s", encoded)
	}
	metadata := result["usageMetadata"].(map[string]any)
	for _, field := range []string{"cachedContentTokenCount", "thoughtsTokenCount"} {
		if value, exists := metadata[field]; !exists || value != json.Number("0") {
			t.Fatalf("explicit zero field %s omitted: %s", field, encoded)
		}
	}
	if metadata["futureUsage"].(map[string]any)["value"] != json.Number("9007199254740993") || usage.InputTokens != 10 || usage.OutputTokens != 5 || usage.ThinkingTokens != 0 || usage.CacheReadInputTokens != 0 {
		t.Fatalf("usage: %s %+v", encoded, usage)
	}
	// Reusing the decoded frames produces the same result: aggregation owns its maps.
	again, _, err := AggregateGemini(frames)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := json.Marshal(again)
	if string(encoded) != string(second) {
		t.Fatal("aggregation mutated input frames")
	}
}

func TestNativeAggregateTokenDetailExtensionsAndNullUpdates(t *testing.T) {
	reader := NewSSEReader(bytes.NewReader(fixture(t, "response_token_details.sse")), 0)
	var frames []*V1InternalResponse
	for {
		frame, err := reader.ReadFrame()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if frame.Done {
			continue
		}
		decoded, err := DecodeV1InternalResponse([]byte(frame.Data))
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, decoded)
	}
	response, usage, err := AggregateGemini(frames)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	result := object(t, encoded)
	if result["futureResponse"].(map[string]any)["value"] != json.Number("9007199254740993") || result["futureCounter"] != json.Number("0") {
		t.Fatalf("raw null/zero merge: %s", encoded)
	}
	if _, present := result["newUnknown"]; present {
		t.Fatalf("null-only update emitted: %s", encoded)
	}
	candidate := result["candidates"].([]any)[0].(map[string]any)
	if candidate["safetyRatings"] == nil || candidate["citationMetadata"] == nil {
		t.Fatalf("null cleared candidate metadata: %s", encoded)
	}
	metadata := result["usageMetadata"].(map[string]any)
	if metadata["futureUsage"] != "usage-metadata" {
		t.Fatalf("null cleared usage metadata: %s", encoded)
	}
	candidates := metadata["candidatesTokensDetails"].([]any)
	text := candidates[0].(map[string]any)
	image := candidates[1].(map[string]any)
	prompt := metadata["promptTokensDetails"].([]any)[0].(map[string]any)
	if text["tokenCount"] != json.Number("5") || text["futureDetail"].(map[string]any)["value"] != json.Number("9007199254740993") || image["tokenCount"] != json.Number("0") || image["futureDetail"] != "image-metadata" || prompt["tokenCount"] != json.Number("9") || prompt["futurePrompt"].(map[string]any)["value"] != json.Number("9007199254740993") {
		t.Fatalf("token detail extensions lost: %s", encoded)
	}
	if usage.InputTokens != 9 || usage.OutputTokens != 5 || usage.ImageOutputTokens != 0 {
		t.Fatalf("token detail accounting: %+v", usage)
	}
	if _, _, err := AggregateGemini(frames); err != nil {
		t.Fatal(err)
	}
	first, _ := json.Marshal(frames[0].Response)
	if !bytes.Contains(first, []byte(`"tokenCount":2`)) {
		t.Fatal("token detail merge mutated input snapshot")
	}
}

func TestNativeAggregatePreservesNestedCallSignaturePlacement(t *testing.T) {
	frame, err := DecodeV1InternalResponse([]byte(`{"response":{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{},"thoughtSignature":"EsgKCsUKQUJDRA==","futureCall":"retained"}}]},"finishReason":"STOP"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if frame.Response.Candidates[0].Content.Parts[0].ThoughtSignature != "EsgKCsUKQUJDRA==" {
		t.Fatal("normalized call signature missing")
	}
	response, _, err := AggregateGemini([]*V1InternalResponse{frame})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	part := object(t, encoded)["candidates"].([]any)[0].(map[string]any)["content"].(map[string]any)["parts"].([]any)[0].(map[string]any)
	if part["thoughtSignature"] != nil || part["functionCall"].(map[string]any)["thoughtSignature"] != "EsgKCsUKQUJDRA==" || part["functionCall"].(map[string]any)["futureCall"] != "retained" {
		t.Fatalf("signature moved: %s", encoded)
	}
}

func TestPlainFirstFrameRequiresExplicitCompletion(t *testing.T) {
	first := `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"hello "}]}}]}}`
	last := `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"world"}]},"finishReason":"STOP"}]}}`
	stream := NewStreamingProcessor("model")
	var output bytes.Buffer
	output.Write(stream.ProcessLine(first))
	if stream.TerminalSeen() || stream.PolicyBlocked() {
		t.Fatal("plain first content prematurely completed")
	}
	output.Write(stream.ProcessLine(last))
	final, _ := stream.Finish()
	output.Write(final)
	if stream.Err() != nil || !strings.Contains(output.String(), "world") || !strings.Contains(output.String(), `"stop_reason":"end_turn"`) {
		t.Fatalf("two-frame completion: %s %v", output.Bytes(), stream.Err())
	}
	collector := NewNonStreamingProcessor()
	collector.ProcessLine(first, "model")
	collected, err := collector.ProcessLine(last, "model")
	if err != nil || collector.ValidateTerminal() != nil || len(collected.Content) != 1 || collected.Content[0].Text != "hello world" {
		t.Fatalf("non-stream completion: %+v %v", collected, err)
	}
	truncated := NewStreamingProcessor("model")
	truncated.ProcessLine(first)
	final, _ = truncated.Finish()
	if len(final) != 0 || !errors.Is(truncated.Err(), ErrMissingTerminal) {
		t.Fatalf("plain truncated response accepted: %v", truncated.Err())
	}
	blocked := NewStreamingProcessor("model")
	blocked.ProcessLine(`data: {"response":{"promptFeedback":{"blockReason":"SAFETY","safetyRatings":[]}}}`)
	blocked.Finish()
	if blocked.Err() != nil || !blocked.TerminalSeen() || !blocked.PolicyBlocked() || blocked.UpstreamFinishReason() != "SAFETY" {
		t.Fatalf("explicit block rejected: %v", blocked.Err())
	}
}
