//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Separate transport reads let the test inspect converted output before the
// next frame arrives, without depending on scanner or goroutine scheduling.
type messagesTimingChunkReader struct {
	chunks      []string
	pending     *strings.Reader
	index       int
	beforeChunk func(int)
}

func (r *messagesTimingChunkReader) Read(p []byte) (int, error) {
	if r.pending == nil || r.pending.Len() == 0 {
		if r.index == len(r.chunks) {
			return 0, io.EOF
		}
		if r.beforeChunk != nil {
			r.beforeChunk(r.index)
		}
		r.pending = strings.NewReader(r.chunks[r.index])
		r.index++
	}
	return r.pending.Read(p)
}

func messagesTimingSSE(payloads ...string) string {
	var stream strings.Builder
	for _, payload := range payloads {
		stream.WriteString("data: ")
		stream.WriteString(payload)
		stream.WriteString("\n\n")
	}
	return stream.String()
}

func TestAnthropicStreamEventHasOutput(t *testing.T) {
	for _, tc := range []struct {
		name  string
		event apicompat.AnthropicStreamEvent
		want  bool
	}{
		{name: "message start", event: apicompat.AnthropicStreamEvent{Type: "message_start"}},
		{name: "message stop", event: apicompat.AnthropicStreamEvent{Type: "message_stop"}},
		{name: "usage", event: apicompat.AnthropicStreamEvent{Type: "message_delta", Usage: &apicompat.AnthropicUsage{OutputTokens: 3}}},
		{name: "missing block", event: apicompat.AnthropicStreamEvent{Type: "content_block_start"}},
		{name: "empty text block", event: apicompat.AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &apicompat.AnthropicContentBlock{Type: "text"}}},
		{name: "text block", event: apicompat.AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &apicompat.AnthropicContentBlock{Type: "text", Text: "hello"}}, want: true},
		{name: "empty thinking block", event: apicompat.AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &apicompat.AnthropicContentBlock{Type: "thinking"}}},
		{name: "thinking block", event: apicompat.AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &apicompat.AnthropicContentBlock{Type: "thinking", Thinking: "reason"}}, want: true},
		{name: "tool missing name", event: apicompat.AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &apicompat.AnthropicContentBlock{Type: "tool_use", ID: "call_1"}}},
		{name: "tool missing id", event: apicompat.AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &apicompat.AnthropicContentBlock{Type: "tool_use", Name: "lookup"}}},
		{name: "tool whitespace identity", event: apicompat.AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &apicompat.AnthropicContentBlock{Type: "tool_use", ID: " ", Name: "lookup"}}},
		{name: "tool empty input", event: apicompat.AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &apicompat.AnthropicContentBlock{Type: "tool_use", ID: "call_1", Name: "lookup"}}, want: true},
		{name: "server tool", event: apicompat.AnthropicStreamEvent{Type: "content_block_start", ContentBlock: &apicompat.AnthropicContentBlock{Type: "server_tool_use", ID: "call_1", Name: "web_search"}}, want: true},
		{name: "missing delta", event: apicompat.AnthropicStreamEvent{Type: "content_block_delta"}},
		{name: "empty text delta", event: apicompat.AnthropicStreamEvent{Type: "content_block_delta", Delta: &apicompat.AnthropicDelta{Type: "text_delta"}}},
		{name: "text delta", event: apicompat.AnthropicStreamEvent{Type: "content_block_delta", Delta: &apicompat.AnthropicDelta{Type: "text_delta", Text: " "}}, want: true},
		{name: "empty thinking delta", event: apicompat.AnthropicStreamEvent{Type: "content_block_delta", Delta: &apicompat.AnthropicDelta{Type: "thinking_delta"}}},
		{name: "thinking delta", event: apicompat.AnthropicStreamEvent{Type: "content_block_delta", Delta: &apicompat.AnthropicDelta{Type: "thinking_delta", Thinking: "reason"}}, want: true},
		{name: "empty arguments", event: apicompat.AnthropicStreamEvent{Type: "content_block_delta", Delta: &apicompat.AnthropicDelta{Type: "input_json_delta"}}},
		{name: "arguments", event: apicompat.AnthropicStreamEvent{Type: "content_block_delta", Delta: &apicompat.AnthropicDelta{Type: "input_json_delta", PartialJSON: "{"}}, want: true},
		{name: "signature", event: apicompat.AnthropicStreamEvent{Type: "content_block_delta", Delta: &apicompat.AnthropicDelta{Type: "signature_delta", Signature: "signature"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, anthropicStreamEventHasOutput(tc.event))
		})
	}
}

func TestOpenAIMessagesStreamingTimingWaitsForConvertedOutput(t *testing.T) {
	created := messagesTimingSSE(
		`{"type":"response.created","response":{"id":"resp_timing","output":[]}}`,
		`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":""}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"delta":""}`,
		`invalid json`,
	)
	completed := messagesTimingSSE(`{"type":"response.completed","response":{"id":"resp_timing","status":"completed","output":[],"usage":{"input_tokens":5,"output_tokens":2}}}`)
	for _, tc := range []struct {
		name, prefix, output, laterOutput, want string
		terminal                                bool
	}{
		{
			name:        "text",
			output:      `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"hello"}`,
			laterOutput: `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":" again"}`,
			want:        `"text":"hello"`,
		},
		{
			name: "thinking",
			prefix: messagesTimingSSE(
				`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1"}}`,
				`{"type":"response.reasoning_summary_text.delta","output_index":0,"delta":""}`,
			),
			output:      `{"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"reason"}`,
			laterOutput: `{"type":"response.reasoning_text.delta","output_index":0,"delta":" more"}`,
			want:        `"thinking":"reason"`,
		},
		{
			name:        "tool with empty arguments",
			output:      `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":""}}`,
			laterOutput: `{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{}"}`,
			want:        `"type":"tool_use"`,
		},
		{
			name:        "custom tool with empty input",
			output:      `{"type":"response.output_item.added","output_index":0,"item":{"type":"custom_tool_call","id":"fc_1","call_id":"call_1","name":"apply_patch","input":""}}`,
			laterOutput: `{"type":"response.custom_tool_call_input.delta","output_index":0,"delta":"patch"}`,
			want:        `"name":"apply_patch"`,
		},
		{
			name:        "nonempty arguments after incomplete tool identity",
			prefix:      messagesTimingSSE(`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":""}}`),
			output:      `{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{}"}`,
			laterOutput: `{"type":"response.function_call_arguments.delta","output_index":0,"delta":" "}`,
			want:        `"partial_json":"{}"`,
		},
		{
			name:     "terminal text recovery",
			output:   `{"type":"response.completed","response":{"id":"resp_timing","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"recovered"}]}],"usage":{"input_tokens":5,"output_tokens":2}}}`,
			want:     `"text":"recovered"`,
			terminal: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			reader := &messagesTimingChunkReader{chunks: []string{created + tc.prefix, messagesTimingSSE(tc.output), messagesTimingSSE(tc.laterOutput) + completed}}
			start := time.Now().Add(-100 * time.Millisecond)
			resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(reader)}
			tracker := trackResponseFirstByte(resp, start)
			var observedFirst, observedStream *int
			reader.beforeChunk = func(index int) {
				if index == 1 {
					require.NotNil(t, tracker.Value())
					first, stream := tracker.OutputLatencies()
					require.Nil(t, first, "creation, empty blocks/deltas and invalid JSON are not output")
					require.Nil(t, stream)
					_, hasFirst := c.Get(OpsTimeToFirstTokenMsKey)
					_, hasStream := c.Get(OpsStreamFirstEventLatencyMsKey)
					require.False(t, hasFirst)
					require.False(t, hasStream)
					time.Sleep(20 * time.Millisecond)
				} else if index == 2 {
					observedFirst, observedStream = tracker.OutputLatencies()
					require.NotNil(t, observedFirst)
					require.NotNil(t, observedStream)
					time.Sleep(10 * time.Millisecond)
				}
			}
			result, err := (&OpenAIGatewayService{}).handleAnthropicStreamingResponse(context.Background(), resp, c, &Account{ID: 1, Platform: PlatformOpenAI}, "model", "model", "model", start.Add(-time.Minute))
			require.NoError(t, err)
			require.NotNil(t, result.FirstByteMs)
			require.NotNil(t, result.FirstTokenMs)
			require.NotNil(t, result.StreamFirstEventMs)
			require.GreaterOrEqual(t, *result.FirstTokenMs, 120)
			require.GreaterOrEqual(t, *result.StreamFirstEventMs, 20)
			require.Contains(t, []int{0, 1}, *result.FirstTokenMs-*result.FirstByteMs-*result.StreamFirstEventMs)
			require.Equal(t, tracker.Value(), result.FirstByteMs)
			require.Contains(t, rec.Body.String(), tc.want)
			if !tc.terminal {
				require.Equal(t, observedFirst, result.FirstTokenMs, "later output must not reset the first output")
				require.Equal(t, observedStream, result.StreamFirstEventMs)
			}
			first, ok := c.Get(OpsTimeToFirstTokenMsKey)
			require.True(t, ok)
			require.Equal(t, int64(*result.FirstTokenMs), first)
			stream, ok := c.Get(OpsStreamFirstEventLatencyMsKey)
			require.True(t, ok)
			require.Equal(t, int64(*result.StreamFirstEventMs), stream)
		})
	}
}

func TestOpenAIMessagesStreamingTimingWithoutOutput(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		wantErr    bool
	}{
		{name: "metadata only", body: messagesTimingSSE(`{"type":"response.created","response":{"id":"r"}}`, `{"type":"response.completed","response":{"id":"r","status":"completed","output":[],"usage":{"input_tokens":5,"output_tokens":2}}}`)},
		{name: "empty text and thinking", body: messagesTimingSSE(`{"type":"response.created","response":{"id":"r"}}`, `{"type":"response.output_text.delta","delta":""}`, `{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning"}}`, `{"type":"response.reasoning_summary_text.delta","output_index":0,"delta":""}`, `{"type":"response.completed","response":{"id":"r","status":"completed","output":[]}}`)},
		{name: "signature only", body: messagesTimingSSE(`{"type":"response.created","response":{"id":"r"}}`, `{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning"}}`, `{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","encrypted_content":"signature"}}`, `{"type":"response.completed","response":{"id":"r","status":"completed","output":[]}}`)},
		{name: "invalid JSON", body: messagesTimingSSE(`invalid json`), wantErr: true},
		{name: "empty frame", body: "data:\n\n", wantErr: true},
		{name: "done sentinel", body: "data: [DONE]\n\n", wantErr: true},
		{name: "terminal only", body: messagesTimingSSE(`{"type":"response.completed","response":{"id":"r","status":"completed","output":[]}}`)},
		{name: "error", body: messagesTimingSSE(`{"type":"response.failed","response":{"id":"r","status":"failed","error":{"type":"invalid_request_error","message":"invalid request"},"usage":{"input_tokens":5,"output_tokens":0}}}`), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body))}
			result, err := (&OpenAIGatewayService{}).handleAnthropicStreamingResponse(context.Background(), resp, c, &Account{ID: 1, Platform: PlatformOpenAI}, "model", "model", "model", time.Now())
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.NotNil(t, result)
			require.NotNil(t, result.FirstByteMs)
			require.Nil(t, result.FirstTokenMs)
			require.Nil(t, result.StreamFirstEventMs)
			_, hasFirst := c.Get(OpsTimeToFirstTokenMsKey)
			_, hasStream := c.Get(OpsStreamFirstEventLatencyMsKey)
			require.False(t, hasFirst)
			require.False(t, hasStream)
		})
	}
}

func TestOpenAIMessagesStreamingTimingPreservesObservedZero(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	start := time.Now().Add(-time.Second)
	tracker := NewFirstByteTracker(start)
	// A byte and visible output in the same sub-millisecond batch are real zero
	// measurements. Seed exact timestamps to keep the rounding test deterministic.
	tracker.MarkAt(start.Add(100 * time.Microsecond))
	tracker.RecordOutputAt(start.Add(300 * time.Microsecond))
	resp := &http.Response{Header: make(http.Header), Body: tracker.WrapReadCloser(io.NopCloser(strings.NewReader(messagesTimingSSE(
		`{"type":"response.output_text.delta","output_index":0,"delta":"hello"}`,
		`{"type":"response.completed","response":{"id":"r","status":"completed","output":[]}}`,
	))))}
	result, err := (&OpenAIGatewayService{}).handleAnthropicStreamingResponse(context.Background(), resp, c, &Account{ID: 1, Platform: PlatformOpenAI}, "model", "model", "model", start)
	require.NoError(t, err)
	require.NotNil(t, result.FirstByteMs)
	require.NotNil(t, result.FirstTokenMs)
	require.NotNil(t, result.StreamFirstEventMs)
	require.Zero(t, *result.FirstByteMs)
	require.Zero(t, *result.FirstTokenMs)
	require.Zero(t, *result.StreamFirstEventMs)
	first, hasFirst := c.Get(OpsTimeToFirstTokenMsKey)
	stream, hasStream := c.Get(OpsStreamFirstEventLatencyMsKey)
	require.True(t, hasFirst)
	require.True(t, hasStream)
	require.Equal(t, int64(0), first)
	require.Equal(t, int64(0), stream)
}

func TestAnthropicStreamDataHasOutput(t *testing.T) {
	for _, tc := range []struct {
		name, stream string
		want         bool
	}{
		{name: "event field", stream: "event: content_block_delta\ndata: {\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n", want: true},
		{name: "payload type wins", stream: "event: content_block_delta\ndata: {\"type\":\"ping\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n"},
		{name: "multiline", stream: "event: content_block_delta\r\ndata: {\"type\":\"content_block_delta\",\r\ndata: \"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"reason\"}}\r\n\r\n", want: true},
		{name: "unterminated frame", stream: "data: {\"type\":\"content_block_start\",\"content_block\":{\"type\":\"tool_use\",\"id\":\"call_1\",\"name\":\"lookup\"}}", want: true},
		{name: "event type reset", stream: "event: content_block_delta\ndata: {\"delta\":{\"type\":\"text_delta\",\"text\":\"\"}}\n\ndata: {\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n"},
		{name: "invalid JSON", stream: "event: content_block_delta\ndata: invalid JSON\n\n"},
		{name: "malformed multiline", stream: "data: invalid JSON\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n"},
		{name: "done", stream: "event: content_block_delta\ndata: [DONE]\n\n"},
		{name: "ping", stream: messagesTimingSSE(`{"type":"ping"}`)},
		{name: "metadata", stream: messagesTimingSSE(`{"type":"message_start","message":{"usage":{"input_tokens":5}}}`)},
		{name: "signature", stream: messagesTimingSSE(`{"type":"content_block_delta","delta":{"type":"signature_delta","signature":"signed"}}`)},
		{name: "terminal", stream: messagesTimingSSE(`{"type":"message_stop"}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, anthropicSSEHasOutput([]byte(tc.stream)))
		})
	}
}

func TestAnthropicFirstOutputObserverFrameLimit(t *testing.T) {
	line := "data: " + strings.Repeat("x", 1024)
	t.Run("stop after oversized unfinished frame", func(t *testing.T) {
		var observer anthropicFirstOutputObserver
		for i := 0; i < maxAnthropicFirstOutputFrameBytes/(len(line)+1)+32; i++ {
			require.False(t, observer.AddLine(line))
			require.LessOrEqual(t, observer.frameBytes, maxAnthropicFirstOutputFrameBytes)
		}
		require.True(t, observer.stopped)
		require.Zero(t, observer.frameBytes)
		require.Nil(t, observer.parser.dataLines)
		require.Empty(t, observer.parser.eventType)
		for _, line := range strings.Split(messagesTimingSSE(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"hello"}}`), "\n") {
			require.False(t, observer.AddLine(line), "timing stays unknown after the frame limit")
		}
		require.False(t, observer.Finish())
		require.Nil(t, observer.parser.dataLines)
	})
	t.Run("reset bytes at frame boundary", func(t *testing.T) {
		var observer anthropicFirstOutputObserver
		for frame := 0; frame < 4; frame++ {
			for i := 0; i < maxAnthropicFirstOutputFrameBytes/(len(line)+1)/2; i++ {
				require.False(t, observer.AddLine(line))
			}
			require.False(t, observer.AddLine(""))
			require.Zero(t, observer.frameBytes)
			require.False(t, observer.stopped)
			require.Nil(t, observer.parser.dataLines)
		}
		require.False(t, observer.AddLine(`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"hello"}}`))
		require.True(t, observer.AddLine(""))
		require.True(t, observer.stopped)
		require.Nil(t, observer.parser.dataLines)
	})
}

// Normalize the three native messages handlers without changing their timing or
// usage fields. GatewayService attaches FirstByteMs in its forwarding caller.
func messagesTimingNativeForward(path string, c *gin.Context, resp *http.Response, start time.Time) (*ForwardResult, error) {
	var stream *streamingResult
	var err error
	svc := &GatewayService{rateLimitService: &RateLimitService{}}
	switch path {
	case "gateway":
		stream, err = svc.handleStreamingResponse(context.Background(), resp, c, &Account{ID: 1}, start, "model", "model", false)
	case "apikey passthrough":
		stream, err = svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 1}, start, "model")
	case "openai native":
		result, nativeErr := (&OpenAIGatewayService{}).handleNativeAnthropicStreamingResponse(context.Background(), resp, c, &Account{ID: 1}, "model", "model", "model", nil, start)
		if result == nil {
			return nil, nativeErr
		}
		return &ForwardResult{
			FirstByteMs:        result.FirstByteMs,
			FirstTokenMs:       result.FirstTokenMs,
			StreamFirstEventMs: result.StreamFirstEventMs,
			ClientDisconnect:   result.ClientDisconnect,
			Usage:              ClaudeUsage{InputTokens: result.Usage.InputTokens, OutputTokens: result.Usage.OutputTokens},
		}, nativeErr
	}
	if stream == nil {
		return nil, err
	}
	return &ForwardResult{
		FirstByteMs:        responseFirstByteTracker(resp, start).Value(),
		FirstTokenMs:       stream.firstTokenMs,
		StreamFirstEventMs: stream.streamFirstEventMs,
		ClientDisconnect:   stream.clientDisconnect,
		Usage:              *stream.usage,
	}, err
}

const messagesTimingNativeMetadata = "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":5}}}\n\ndata: {\"type\":\"ping\"}\n\n"
const messagesTimingNativeTerminal = "data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":2}}\n\ndata: {\"type\":\"message_stop\"}\n\n"

func TestMessagesNativeStreamingTimingWaitsForOutput(t *testing.T) {
	for _, path := range []string{"gateway", "apikey passthrough", "openai native"} {
		for _, tc := range []struct{ name, output string }{
			{name: "text", output: `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`},
			{name: "thinking", output: `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"reason"}}`},
			{name: "tool", output: `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_1","name":"lookup","input":{}}}`},
			{name: "server tool", output: `{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"call_1","name":"web_search","input":{}}}`},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				reader := &messagesTimingChunkReader{chunks: []string{messagesTimingNativeMetadata, messagesTimingSSE(tc.output) + messagesTimingNativeTerminal}}
				start := time.Now().Add(-100 * time.Millisecond)
				resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(reader)}
				tracker := trackResponseFirstByte(resp, start)
				// Replay an upstream pre-read through the same instrumented body.
				prefix := make([]byte, len(messagesTimingNativeMetadata))
				_, err := io.ReadFull(resp.Body, prefix)
				require.NoError(t, err)
				tracked := resp.Body.(*firstByteReadCloser)
				tracked.ReadCloser = io.NopCloser(io.MultiReader(strings.NewReader(string(prefix)), tracked.ReadCloser))
				reader.beforeChunk = func(index int) {
					if index == 1 {
						require.NotNil(t, tracker.Value())
						first, stream := tracker.OutputLatencies()
						require.Nil(t, first, "message_start and ping are not output")
						require.Nil(t, stream)
						time.Sleep(20 * time.Millisecond)
					}
				}
				result, err := messagesTimingNativeForward(path, c, resp, start.Add(-time.Minute))
				require.NoError(t, err)
				require.Same(t, tracker, responseFirstByteTracker(resp, time.Now()))
				require.NotNil(t, result.FirstByteMs)
				require.NotNil(t, result.FirstTokenMs)
				require.NotNil(t, result.StreamFirstEventMs)
				require.GreaterOrEqual(t, *result.StreamFirstEventMs, 20)
				require.InDelta(t, *result.FirstTokenMs, *result.FirstByteMs+*result.StreamFirstEventMs, 1)
				require.Equal(t, tracker.Value(), result.FirstByteMs)
				require.Equal(t, 5, result.Usage.InputTokens)
				require.Equal(t, 2, result.Usage.OutputTokens)
				require.Contains(t, rec.Body.String(), tc.output)
			})
		}
	}
}

func TestMessagesNativeStreamingTimingFraming(t *testing.T) {
	for _, path := range []string{"apikey passthrough", "openai native"} {
		for _, tc := range []struct {
			name, body string
			incomplete bool
		}{
			{name: "event field", body: "event: content_block_delta\ndata: {\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n"},
			{name: "multiline", body: "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\ndata: \"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n"},
			{name: "unterminated frame", body: "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}", incomplete: true},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				body := messagesTimingNativeMetadata + tc.body
				if !tc.incomplete {
					body += messagesTimingNativeTerminal
				}
				resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
				result, err := messagesTimingNativeForward(path, c, resp, time.Now())
				if tc.incomplete {
					require.ErrorContains(t, err, "missing terminal event")
				} else {
					require.NoError(t, err)
				}
				require.NotNil(t, result.FirstTokenMs)
				require.NotNil(t, result.StreamFirstEventMs)
				require.Equal(t, 5, result.Usage.InputTokens)
				require.Contains(t, rec.Body.String(), tc.body)
			})
		}
	}
}

func TestMessagesNativeStreamingTimingFrameLimit(t *testing.T) {
	line := "data: " + strings.Repeat("x", 1024) + "\n"
	unfinished := strings.Repeat(line, maxAnthropicFirstOutputFrameBytes/len(line)+32)
	output := messagesTimingSSE(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`)
	body := messagesTimingNativeMetadata + unfinished + "\n" + output + messagesTimingNativeTerminal
	for _, path := range []string{"apikey passthrough", "openai native"} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
			result, err := messagesTimingNativeForward(path, c, resp, time.Now())
			require.NoError(t, err)
			require.NotNil(t, result.FirstByteMs)
			require.Nil(t, result.FirstTokenMs)
			require.Nil(t, result.StreamFirstEventMs)
			require.Equal(t, 5, result.Usage.InputTokens)
			require.Equal(t, 2, result.Usage.OutputTokens)
			require.Equal(t, body, rec.Body.String(), "the timing limit must not affect passthrough bytes")
		})
	}
}

func TestMessagesNativeStreamingTimingGatewayDeliveredData(t *testing.T) {
	for _, tc := range []struct {
		name, event, first, second string
		wantOutput                 bool
	}{
		{name: "split JSON", event: "content_block_delta", first: `{"type":"content_block_delta",`, second: `"delta":{"type":"text_delta","text":"hello"}}`},
		{name: "discarded second output", first: `{"type":"ping"}`, second: `{"type":"content_block_delta","delta":{"type":"text_delta","text":"hello"}}`},
		{name: "retained first output", first: `{"type":"content_block_delta","delta":{"type":"text_delta","text":"hello"}}`, second: `{"type":"ping"}`, wantOutput: true},
		{name: "event field retained output", event: "content_block_delta", first: `{"delta":{"type":"text_delta","text":"hello"}}`, second: `{"type":"ping"}`, wantOutput: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			frame := ""
			if tc.event != "" {
				frame = "event: " + tc.event + "\n"
			}
			frame += "data: " + tc.first + "\ndata: " + tc.second + "\n\n"
			resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(strings.NewReader(messagesTimingNativeMetadata + frame + messagesTimingNativeTerminal))}
			result, err := messagesTimingNativeForward("gateway", c, resp, time.Now())
			require.NoError(t, err)
			require.NotNil(t, result.FirstByteMs)
			require.Equal(t, tc.wantOutput, result.FirstTokenMs != nil)
			require.Equal(t, tc.wantOutput, result.StreamFirstEventMs != nil)
			require.Contains(t, rec.Body.String(), "data: "+tc.first+"\n\n")
			if !tc.wantOutput {
				require.NotContains(t, rec.Body.String(), "hello", "discarded or truncated payloads are not delivered output")
			}
			require.Equal(t, 5, result.Usage.InputTokens)
			require.Equal(t, 2, result.Usage.OutputTokens)
		})
	}
}

func TestMessagesNativeStreamingTimingWithoutOutput(t *testing.T) {
	for _, path := range []string{"gateway", "apikey passthrough", "openai native"} {
		for _, tc := range []struct{ name, body string }{
			{name: "metadata"},
			{name: "empty block", body: messagesTimingSSE(`{"type":"content_block_start","content_block":{"type":"text","text":""}}`)},
			{name: "empty deltas", body: messagesTimingSSE(`{"type":"content_block_delta","delta":{"type":"text_delta","text":""}}`, `{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":""}}`, `{"type":"content_block_delta","delta":{"type":"input_json_delta","partial_json":""}}`)},
			{name: "incomplete tool", body: messagesTimingSSE(`{"type":"content_block_start","content_block":{"type":"tool_use","id":"call_1","name":""}}`)},
			{name: "signature", body: messagesTimingSSE(`{"type":"content_block_delta","delta":{"type":"signature_delta","signature":"signed"}}`)},
			{name: "invalid JSON", body: messagesTimingSSE(`invalid json`)},
			{name: "empty frame", body: "data:\n\n"},
			{name: "done sentinel", body: "data: [DONE]\n\n"},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(strings.NewReader(messagesTimingNativeMetadata + tc.body + messagesTimingNativeTerminal))}
				result, err := messagesTimingNativeForward(path, c, resp, time.Now())
				require.NoError(t, err)
				require.NotNil(t, result.FirstByteMs)
				require.Nil(t, result.FirstTokenMs)
				require.Nil(t, result.StreamFirstEventMs)
				require.Equal(t, 5, result.Usage.InputTokens)
				require.Equal(t, 2, result.Usage.OutputTokens)
			})
		}
	}
}

func TestMessagesNativeStreamingTimingPreservesPartialUsage(t *testing.T) {
	for _, path := range []string{"gateway", "apikey passthrough", "openai native"} {
		for _, output := range []bool{false, true} {
			name := "metadata"
			body := messagesTimingNativeMetadata
			if output {
				name = "output"
				body += messagesTimingSSE(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`)
			}
			t.Run(path+"/"+name, func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				resp := &http.Response{Header: make(http.Header), Body: &antigravityCompatErrorReader{data: []byte(body), err: context.Canceled}}
				result, err := messagesTimingNativeForward(path, c, resp, time.Now())
				require.ErrorIs(t, err, context.Canceled)
				require.NotNil(t, result)
				require.Equal(t, path != "openai native", result.ClientDisconnect)
				require.Equal(t, 5, result.Usage.InputTokens)
				require.NotNil(t, result.FirstByteMs)
				if output {
					require.NotNil(t, result.FirstTokenMs)
					require.NotNil(t, result.StreamFirstEventMs)
				} else {
					require.Nil(t, result.FirstTokenMs)
					require.Nil(t, result.StreamFirstEventMs)
				}
			})
		}
	}
}

func TestMessagesNativeStreamingTimingPreservesObservedZero(t *testing.T) {
	for _, path := range []string{"gateway", "apikey passthrough", "openai native"} {
		t.Run(path, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			start := time.Now().Add(-time.Second)
			tracker := NewFirstByteTracker(start)
			tracker.MarkAt(start.Add(100 * time.Microsecond))
			tracker.RecordOutputAt(start.Add(300 * time.Microsecond))
			body := messagesTimingSSE(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`) + messagesTimingNativeTerminal
			resp := &http.Response{Header: make(http.Header), Body: tracker.WrapReadCloser(io.NopCloser(strings.NewReader(body)))}
			result, err := messagesTimingNativeForward(path, c, resp, start)
			require.NoError(t, err)
			require.NotNil(t, result.FirstTokenMs)
			require.NotNil(t, result.StreamFirstEventMs)
			require.Zero(t, *result.FirstByteMs)
			require.Zero(t, *result.FirstTokenMs)
			require.Zero(t, *result.StreamFirstEventMs)
		})
	}
}

func TestAntigravityMessagesStreamingTimingWaitsForOutput(t *testing.T) {
	for _, tc := range []struct{ name, part, want string }{
		{name: "text", part: `{"text":"hello"}`, want: `"text":"hello"`},
		{name: "thinking", part: `{"text":"reason","thought":true}`, want: `"thinking":"reason"`},
		{name: "tool", part: `{"functionCall":{"name":"lookup","args":{}}}`, want: `"type":"tool_use"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newAntigravityCompatService(config.GatewayConfig{}, nil)
			c, rec := newAntigravityCompatContext(http.MethodPost, "/v1/messages", nil)
			metadata := messagesTimingSSE(`{"response":{"usageMetadata":{"promptTokenCount":5}}}`)
			output := messagesTimingSSE(`{"response":{"candidates":[{"content":{"parts":[` + tc.part + `]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2}}}`)
			reader := &messagesTimingChunkReader{chunks: []string{metadata, output}}
			start := time.Now().Add(-100 * time.Millisecond)
			resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(reader)}
			tracker := trackResponseFirstByte(resp, start)
			reader.beforeChunk = func(index int) {
				if index == 1 {
					first, stream := tracker.OutputLatencies()
					require.Nil(t, first)
					require.Nil(t, stream)
					time.Sleep(20 * time.Millisecond)
				}
			}
			result, err := svc.handleClaudeStreamingResponse(c, resp, start.Add(-time.Minute), "model")
			require.NoError(t, err)
			require.NotNil(t, result.firstTokenMs)
			stream := tracker.StreamEventLatency()
			require.NotNil(t, stream)
			require.GreaterOrEqual(t, *stream, 20)
			require.InDelta(t, *result.firstTokenMs, *tracker.Value()+*stream, 1)
			require.Contains(t, rec.Body.String(), tc.want)
			require.Equal(t, 5, result.usage.InputTokens)
			require.Equal(t, 2, result.usage.OutputTokens)
		})
	}
}

func TestAntigravityMessagesStreamingTimingWithoutOutput(t *testing.T) {
	for _, part := range []string{"", `{"text":""}`, `{"thought":true,"thoughtSignature":"signed"}`} {
		t.Run(part, func(t *testing.T) {
			svc := newAntigravityCompatService(config.GatewayConfig{}, nil)
			c, _ := newAntigravityCompatContext(http.MethodPost, "/v1/messages", nil)
			body := messagesTimingSSE(`{"response":{"candidates":[{"content":{"parts":[` + part + `]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2}}}`)
			resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
			result, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "model")
			require.NoError(t, err)
			require.NotNil(t, responseFirstByteTracker(resp, time.Now()).Value())
			require.Nil(t, result.firstTokenMs)
			require.Nil(t, responseFirstByteTracker(resp, time.Now()).StreamEventLatency())
			require.Equal(t, 5, result.usage.InputTokens)
			require.Equal(t, 2, result.usage.OutputTokens)
		})
	}
}

func TestAntigravityMessagesStreamingTimingFinalOutput(t *testing.T) {
	svc := newAntigravityCompatService(config.GatewayConfig{}, nil)
	c, rec := newAntigravityCompatContext(http.MethodPost, "/v1/messages", nil)
	body := messagesTimingSSE(`{"response":{"candidates":[{"groundingMetadata":{"webSearchQueries":["lookup"]}}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2}}}`)
	resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
	result, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "model")
	require.NoError(t, err)
	require.NotNil(t, result.firstTokenMs)
	require.NotNil(t, responseFirstByteTracker(resp, time.Now()).StreamEventLatency())
	require.Contains(t, rec.Body.String(), "Web search queries: lookup")
	require.Equal(t, 5, result.usage.InputTokens)
	require.Equal(t, 2, result.usage.OutputTokens)
}

func TestAntigravityMessagesCollectionTimingScope(t *testing.T) {
	for _, trackFirstOutput := range []bool{false, true} {
		name := "messages"
		if trackFirstOutput {
			name = "compatibility adapters"
		}
		t.Run(name, func(t *testing.T) {
			svc := newAntigravityCompatService(config.GatewayConfig{}, nil)
			c, _ := newAntigravityCompatContext(http.MethodPost, "/v1/messages", nil)
			body := messagesTimingSSE(`{"response":{"candidates":[{"content":{"parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2}}}`)
			resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
			_, result, err := svc.collectClaudeStreamResponse(c, resp, time.Now(), "model", trackFirstOutput)
			require.NoError(t, err)
			require.NotNil(t, responseFirstByteTracker(resp, time.Now()).Value())
			require.Equal(t, trackFirstOutput, result.firstTokenMs != nil)
			require.Equal(t, trackFirstOutput, responseFirstByteTracker(resp, time.Now()).StreamEventLatency() != nil)
		})
	}
}

func TestAntigravityMessagesNonStreamingTiming(t *testing.T) {
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":32,"stream":false,"messages":[{"role":"user","content":"hi"}]}`)
	stream := messagesTimingSSE(`{"response":{"candidates":[{"content":{"parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2}}}`)
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}
	svc := newAntigravityCompatService(config.GatewayConfig{}, &httpUpstreamRecorder{resp: resp})
	c, rec := newAntigravityCompatContext(http.MethodPost, "/v1/messages", body)
	result, err := svc.Forward(context.Background(), c, newAntigravityCompatAccount(AccountTypeOAuth), body, false)
	require.NoError(t, err)
	require.NotNil(t, result.FirstByteMs)
	require.Nil(t, result.FirstTokenMs)
	require.Nil(t, result.StreamFirstEventMs)
	tracker := responseFirstByteTracker(resp, time.Now())
	require.Equal(t, tracker.Value(), result.FirstByteMs)
	require.Nil(t, tracker.StreamEventLatency())
	require.Contains(t, rec.Body.String(), `"text":"hello"`)
	require.Equal(t, 5, result.Usage.InputTokens)
	require.Equal(t, 2, result.Usage.OutputTokens)
}

func TestGeminiMessagesStreamingTimingToolOutput(t *testing.T) {
	for _, firstText := range []bool{false, true} {
		name := "tool only"
		first := messagesTimingSSE(`{"usageMetadata":{"promptTokenCount":5}}`)
		if firstText {
			name = "text before tool"
			first = messagesTimingSSE(`{"candidates":[{"content":{"parts":[{"text":"hello"}]}}]}`)
		}
		t.Run(name, func(t *testing.T) {
			c, rec := newAntigravityCompatContext(http.MethodPost, "/v1/messages", nil)
			tool := messagesTimingSSE(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"lookup","args":{}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2}}`)
			reader := &messagesTimingChunkReader{chunks: []string{first, tool}}
			start := time.Now().Add(-100 * time.Millisecond)
			resp := &http.Response{Header: make(http.Header), Body: io.NopCloser(reader)}
			tracker := trackResponseFirstByte(resp, start)
			var observedFirst, observedStream *int
			reader.beforeChunk = func(index int) {
				if index == 1 {
					observedFirst, observedStream = tracker.OutputLatencies()
					if firstText {
						require.NotNil(t, observedFirst)
					} else {
						require.Nil(t, observedFirst)
					}
					time.Sleep(20 * time.Millisecond)
				}
			}
			result, err := (&GeminiMessagesCompatService{}).handleStreamingResponse(c, resp, start.Add(-time.Minute), "model")
			require.NoError(t, err)
			require.NotNil(t, result.firstTokenMs)
			stream := tracker.StreamEventLatency()
			require.NotNil(t, stream)
			if firstText {
				require.Equal(t, observedFirst, result.firstTokenMs, "tool output must not replace earlier text timing")
				require.Equal(t, observedStream, stream)
			} else {
				require.GreaterOrEqual(t, *stream, 20)
			}
			require.InDelta(t, *result.firstTokenMs, *tracker.Value()+*stream, 1)
			require.Contains(t, rec.Body.String(), `"type":"tool_use"`)
			require.Contains(t, rec.Body.String(), `"name":"lookup"`)
			require.Equal(t, 5, result.usage.InputTokens)
			require.Equal(t, 2, result.usage.OutputTokens)
		})
	}
}
