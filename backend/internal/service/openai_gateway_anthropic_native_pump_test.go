package service

// 国产供应商 Anthropic 协议转换路径的上游读间隔超时回归测试（B3）：
// 上游挂住 SSE（不发数据也不断连）时，CC×anthropic / Responses×anthropic
// 的读循环必须按 gateway.stream_data_interval_timeout 结束，而不是永久阻塞。

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
)

func TestResponsesFromNativeAnthropic_ThinkingEnvelopeModelMapping(t *testing.T) {
	payload := strings.Join([]string{
		"event: message_start\n" + `data: {"type":"message_start","message":{"id":"msg_signed","model":"upstream-alias","content":[],"usage":{"input_tokens":10}}}`,
		"event: content_block_start\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		"event: content_block_delta\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"  original thinking  "}}`,
		"event: content_block_delta\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"signed-"}}`,
		"event: content_block_delta\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"complete"}}`,
		"event: content_block_stop\n" + `data: {"type":"content_block_stop","index":0}`,
		"event: content_block_start\n" + `data: {"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"opaque-redacted"}}`,
		"event: content_block_stop\n" + `data: {"type":"content_block_stop","index":1}`,
		"event: content_block_start\n" + `data: {"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`,
		"event: content_block_delta\n" + `data: {"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"ok"}}`,
		"event: content_block_stop\n" + `data: {"type":"content_block_stop","index":2}`,
		"event: message_delta\n" + `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
		"event: message_stop\n" + `data: {"type":"message_stop"}`,
	}, "\n\n") + "\n\n"
	for _, upstreamModel := range []string{"claude-opus-5-5", "claude-sonnet-4-5"} {
		for _, mode := range []string{"buffered", "stream"} {
			t.Run(upstreamModel+"/"+mode, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(payload))}
				svc := newNativeAnthropicHangTestService(1)
				var result *OpenAIForwardResult
				var err error
				if mode == "stream" {
					result, err = svc.handleResponsesStreamingFromNativeAnthropic(resp, c, "client-alias", "billing-alias", upstreamModel, nil, time.Now(), apicompat.ResponsesClientToolMapping{})
				} else {
					result, err = svc.handleResponsesBufferedFromNativeAnthropic(resp, c, "client-alias", "billing-alias", upstreamModel, nil, time.Now(), apicompat.ResponsesClientToolMapping{})
				}
				if err != nil {
					t.Fatal(err)
				}
				if result == nil || result.Model != "client-alias" || result.UpstreamModel != upstreamModel {
					t.Fatalf("forward result model mismatch: %#v", result)
				}
				var response *apicompat.ResponsesResponse
				if mode == "buffered" {
					if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
						t.Fatal(err)
					}
				} else {
					for _, line := range strings.Split(rec.Body.String(), "\n") {
						if !strings.HasPrefix(line, "data: ") {
							continue
						}
						var event apicompat.ResponsesStreamEvent
						if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
							t.Fatal(err)
						}
						if event.Response != nil && event.Response.Model != "client-alias" {
							t.Fatalf("stream response model = %q", event.Response.Model)
						}
						if event.Type == "response.completed" {
							response = event.Response
						}
					}
				}
				if response == nil || response.Model != "client-alias" {
					t.Fatalf("client response model mismatch: %#v", response)
				}
				var decoded []apicompat.AnthropicContentBlock
				for _, item := range response.Output {
					if item.EncryptedContent == "" {
						continue
					}
					const prefix = "anthropic-thinking-v1:"
					if !strings.HasPrefix(item.EncryptedContent, prefix) {
						t.Fatalf("unexpected thinking envelope: %q", item.EncryptedContent)
					}
					raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(item.EncryptedContent, prefix))
					if err != nil {
						t.Fatal(err)
					}
					var block apicompat.AnthropicContentBlock
					if err := json.Unmarshal(raw, &block); err != nil {
						t.Fatal(err)
					}
					decoded = append(decoded, block)
				}
				if upstreamModel != "claude-opus-5-5" {
					if len(decoded) != 0 || strings.Contains(rec.Body.String(), "anthropic-thinking-v1:") {
						t.Fatal("non-Opus model preserved thinking envelope")
					}
					return
				}
				if len(decoded) != 2 || decoded[0].Type != "thinking" || decoded[0].Thinking != "  original thinking  " || decoded[0].Signature != "signed-complete" || decoded[1].Type != "redacted_thinking" || decoded[1].Data != "opaque-redacted" {
					t.Fatalf("decoded signed blocks mismatch: %#v", decoded)
				}
				input, err := json.Marshal(response.Output)
				if err != nil {
					t.Fatal(err)
				}
				next, err := apicompat.ResponsesToAnthropicRequest(&apicompat.ResponsesRequest{Model: upstreamModel, Input: input})
				if err != nil {
					t.Fatal(err)
				}
				if len(next.Messages) != 1 || next.Messages[0].Role != "assistant" {
					t.Fatalf("next turn messages mismatch: %#v", next.Messages)
				}
				var blocks []apicompat.AnthropicContentBlock
				if err := json.Unmarshal(next.Messages[0].Content, &blocks); err != nil {
					t.Fatal(err)
				}
				if len(blocks) != 3 || blocks[0].Thinking != decoded[0].Thinking || blocks[0].Signature != decoded[0].Signature || blocks[1].Type != "redacted_thinking" || blocks[1].Data != decoded[1].Data || blocks[2].Type != "text" || blocks[2].Text != "ok" {
					t.Fatalf("next turn blocks mismatch: %#v", blocks)
				}
			})
		}
	}
}

func newNativeAnthropicHangTestService(intervalSec int) *OpenAIGatewayService {
	return &OpenAIGatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				StreamDataIntervalTimeout: intervalSec,
				MaxLineSize:               defaultMaxLineSize,
			},
		},
	}
}

func newHangingUpstreamResponse() (*http.Response, *io.PipeReader, *io.PipeWriter) {
	pr, pw := io.Pipe()
	return &http.Response{StatusCode: http.StatusOK, Body: pr, Header: http.Header{}}, pr, pw
}

// miniAnthropicSSEStream 是一段最小可转换的 Anthropic 事件流。
func miniAnthropicSSEStream() string {
	return strings.Join([]string{
		"event: message_start",
		`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"glm-4.7","usage":{"input_tokens":10,"output_tokens":1}}}`,
		"",
		"event: content_block_start",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		"",
		"event: content_block_delta",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`,
		"",
		"event: content_block_stop",
		`data: {"type":"content_block_stop","index":0}`,
		"",
		"event: message_delta",
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
		"",
		"event: message_stop",
		`data: {"type":"message_stop"}`,
		"",
		"",
	}, "\n")
}

func toolAnthropicSSEStream() string {
	return strings.Join([]string{
		"event: message_start",
		`data: {"type":"message_start","message":{"id":"msg_tool","type":"message","role":"assistant","content":[],"model":"glm-4.7","usage":{"input_tokens":10}}}`,
		"",
		"event: content_block_start",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"lookup","input":{}}}`,
		"",
		"event: content_block_delta",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"query\":\"status\"}"}}`,
		"",
		"event: content_block_stop",
		`data: {"type":"content_block_stop","index":0}`,
		"",
		"event: message_delta",
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`,
		"",
		"event: message_stop",
		`data: {"type":"message_stop"}`,
		"",
	}, "\n")
}

func TestAnthropicNativeLinePump_TimesOutWithoutData(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		scanner := bufio.NewScanner(pr)
		defer func() { _ = pr.Close() }()

		pump := newAnthropicNativeLinePump(scanner, 50*time.Millisecond)
		defer pump.stop()

		start := time.Now()
		_, err := pump.next()
		if err == nil || !strings.Contains(err.Error(), "stream data interval timeout") {
			t.Fatalf("expected interval timeout, got %v", err)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("timeout not respected: %v", elapsed)
		}
	})
}

func TestAnthropicNativeLinePump_DataResetsTimer(t *testing.T) {
	synctest.Test(t, runAnthropicNativeLinePumpDataResetsTimer)
}

func runAnthropicNativeLinePumpDataResetsTimer(t *testing.T) {
	pr, pw := io.Pipe()
	scanner := bufio.NewScanner(pr)
	pump := newAnthropicNativeLinePump(scanner, 1*time.Second)
	defer pump.stop()

	stopWriter := make(chan struct{})
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		defer func() { _ = pw.Close() }()
		_, _ = pw.Write([]byte("event: ping\n"))
		// 保持流打开且不再发数据：第二次 next 必须先因 idle 超时。
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-stopWriter:
		}
	}()
	defer func() {
		close(stopWriter)
		_ = pw.Close()
		_ = pr.Close()
		<-writerDone
	}()

	line, err := pump.next()
	if err != nil || line != "event: ping" {
		t.Fatalf("expected first line, got %q err=%v", line, err)
	}

	start := time.Now()
	_, err = pump.next()
	if err == nil || !strings.Contains(err.Error(), "stream data interval timeout") {
		t.Fatalf("expected interval timeout after data stops, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout not respected: %v", elapsed)
	}
}

func TestAnthropicNativeLinePump_SlowConsumerGetsBufferedLineInsteadOfIdle(t *testing.T) {
	synctest.Test(t, runAnthropicNativeLinePumpSlowConsumerGetsBufferedLineInsteadOfIdle)
}

func runAnthropicNativeLinePumpSlowConsumerGetsBufferedLineInsteadOfIdle(t *testing.T) {
	// 计时器与缓冲行同时就绪时 select 随机选择，多轮重复以覆盖两种选择。
	for round := 0; round < 64; round++ {
		pump := &anthropicNativeLinePump{
			events:   make(chan anthropicNativeLineEvent, 1),
			done:     make(chan struct{}),
			timer:    time.NewTimer(0),
			interval: time.Hour,
		}
		pump.events <- anthropicNativeLineEvent{line: "data: {}"}
		time.Sleep(time.Millisecond)

		line, err := pump.next()
		pump.stop()
		if err != nil || line != "data: {}" {
			t.Fatalf("round %d: expected buffered line, got %q err=%v", round, line, err)
		}
	}
}

func TestAnthropicNativeLinePump_ClientGoneKeepsPumpReadable(t *testing.T) {
	pr, pw := io.Pipe()
	scanner := bufio.NewScanner(pr)
	pump := newAnthropicNativeLinePump(scanner, 0)
	defer pump.stop()
	defer func() { _ = pr.Close() }()

	clientGone := make(chan struct{})
	close(clientGone)
	if _, err := pump.nextOrClientGone(clientGone); err != errAnthropicNativeClientGone {
		t.Fatalf("expected client gone, got %v", err)
	}

	go func() {
		_, _ = pw.Write([]byte("event: ping\n"))
		_ = pw.Close()
	}()
	line, err := pump.nextOrClientGone(nil)
	if err != nil || line != "event: ping" {
		t.Fatalf("expected the pending line after client gone, got %q err=%v", line, err)
	}
	if _, err := pump.next(); err != io.EOF {
		t.Fatalf("expected EOF, got %v", err)
	}
}

func TestAnthropicNativeLinePump_EnableIntervalBoundsDisabledPump(t *testing.T) {
	synctest.Test(t, runAnthropicNativeLinePumpEnableIntervalBoundsDisabledPump)
}

func runAnthropicNativeLinePumpEnableIntervalBoundsDisabledPump(t *testing.T) {
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	scanner := bufio.NewScanner(pr)
	defer func() { _ = pr.Close() }()

	pump := newAnthropicNativeLinePump(scanner, 0)
	defer pump.stop()
	pump.enableInterval(50 * time.Millisecond)

	start := time.Now()
	if _, err := pump.next(); err != errAnthropicNativeStreamIdle {
		t.Fatalf("expected interval timeout after enableInterval, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout not respected: %v", elapsed)
	}
}

func TestAnthropicNativeLinePump_EnableIntervalKeepsConfiguredInterval(t *testing.T) {
	synctest.Test(t, runAnthropicNativeLinePumpEnableIntervalKeepsConfiguredInterval)
}

func runAnthropicNativeLinePumpEnableIntervalKeepsConfiguredInterval(t *testing.T) {
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	scanner := bufio.NewScanner(pr)
	defer func() { _ = pr.Close() }()

	pump := newAnthropicNativeLinePump(scanner, 50*time.Millisecond)
	defer pump.stop()
	pump.enableInterval(time.Hour)

	if pump.interval != 50*time.Millisecond {
		t.Fatalf("configured interval must not change, got %v", pump.interval)
	}
	if _, err := pump.next(); err != errAnthropicNativeStreamIdle {
		t.Fatalf("expected interval timeout, got %v", err)
	}
}

func TestCCStreamingFromNativeAnthropic_HangTimesOut(t *testing.T) {
	synctest.Test(t, runCCStreamingFromNativeAnthropicHangTimesOut)
}

func runCCStreamingFromNativeAnthropicHangTimesOut(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newNativeAnthropicHangTestService(1)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)

	resp, pr, pw := newHangingUpstreamResponse()
	start := time.Now()
	res, err := svc.handleCCStreamingFromNativeAnthropic(resp, c, "glm-4.7", "glm-4.7", "glm-4.7", nil, start)
	_ = pw.Close()
	_ = pr.Close()

	if err == nil || !strings.Contains(err.Error(), "stream data interval timeout") {
		t.Fatalf("expected stream timeout error, got %v", err)
	}
	if res == nil {
		t.Fatalf("expected result carrying accumulated usage")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("handler did not respect interval bound: %v", elapsed)
	}
}

func TestCCBufferedFromNativeAnthropic_HangTimesOut(t *testing.T) {
	synctest.Test(t, runCCBufferedFromNativeAnthropicHangTimesOut)
}

func runCCBufferedFromNativeAnthropicHangTimesOut(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newNativeAnthropicHangTestService(1)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)

	resp, pr, pw := newHangingUpstreamResponse()
	start := time.Now()
	_, err := svc.handleCCBufferedFromNativeAnthropic(resp, c, "glm-4.7", "glm-4.7", "glm-4.7", nil, start)
	_ = pw.Close()
	_ = pr.Close()

	if err == nil || !strings.Contains(err.Error(), "stream data interval timeout") {
		t.Fatalf("expected stream timeout error, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("handler did not respect interval bound: %v", elapsed)
	}
	if !strings.Contains(rec.Body.String(), "Upstream stream data interval timeout") {
		t.Fatalf("expected 502 error body, got %q", rec.Body.String())
	}
}

func TestResponsesStreamingFromNativeAnthropic_HangTimesOut(t *testing.T) {
	synctest.Test(t, runResponsesStreamingFromNativeAnthropicHangTimesOut)
}

func runResponsesStreamingFromNativeAnthropicHangTimesOut(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newNativeAnthropicHangTestService(1)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)

	resp, pr, pw := newHangingUpstreamResponse()
	start := time.Now()
	res, err := svc.handleResponsesStreamingFromNativeAnthropic(resp, c, "glm-4.7", "glm-4.7", "glm-4.7", nil, start, apicompat.ResponsesClientToolMapping{})
	_ = pw.Close()
	_ = pr.Close()

	if err == nil || !strings.Contains(err.Error(), "stream data interval timeout") {
		t.Fatalf("expected stream timeout error, got %v", err)
	}
	if res == nil {
		t.Fatalf("expected result carrying accumulated usage")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("handler did not respect interval bound: %v", elapsed)
	}
}

func TestCCStreamingFromNativeAnthropic_HappyPathStillConverts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newNativeAnthropicHangTestService(5)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)

	resp, pr, pw := newHangingUpstreamResponse()
	go func() {
		_, _ = pw.Write([]byte(miniAnthropicSSEStream()))
		_ = pw.Close()
	}()
	defer func() { _ = pr.Close() }()

	res, err := svc.handleCCStreamingFromNativeAnthropic(resp, c, "glm-4.7", "glm-4.7", "glm-4.7", nil, time.Now())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res == nil {
		t.Fatalf("expected result")
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Hello") {
		t.Fatalf("expected converted text chunk, got %q", body)
	}
	if !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("expected [DONE] terminator, got %q", body)
	}
}

func TestCCBufferedFromNativeAnthropic_HappyPathStillConverts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newNativeAnthropicHangTestService(5)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)

	resp, pr, pw := newHangingUpstreamResponse()
	go func() {
		_, _ = pw.Write([]byte(miniAnthropicSSEStream()))
		_ = pw.Close()
	}()
	defer func() { _ = pr.Close() }()

	res, err := svc.handleCCBufferedFromNativeAnthropic(resp, c, "glm-4.7", "glm-4.7", "glm-4.7", nil, time.Now())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res == nil {
		t.Fatalf("expected result")
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Hello") {
		t.Fatalf("expected converted text in buffered response, got %q", body)
	}
	if res.Usage.InputTokens != 10 || res.Usage.OutputTokens != 5 {
		t.Fatalf("expected usage 10/5, got %+v", res.Usage)
	}
}

func TestCCBufferedFromNativeAnthropic_ToolArgumentsAreValidJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newNativeAnthropicHangTestService(5)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(toolAnthropicSSEStream())), Header: http.Header{}}

	_, err := svc.handleCCBufferedFromNativeAnthropic(resp, c, "glm-4.7", "glm-4.7", "glm-4.7", nil, time.Now())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var body struct {
		Choices []struct {
			Message struct {
				ToolCalls []struct {
					Function struct {
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Choices) != 1 || len(body.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected one tool call, got %s", rec.Body.String())
	}
	args := body.Choices[0].Message.ToolCalls[0].Function.Arguments
	if !json.Valid([]byte(args)) || args != `{"query":"status"}` {
		t.Fatalf("expected valid tool arguments, got %q", args)
	}
}

func TestResponsesBufferedFromNativeAnthropic_ToolArgumentsAreValidJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newNativeAnthropicHangTestService(5)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(toolAnthropicSSEStream())), Header: http.Header{}}

	_, err := svc.handleResponsesBufferedFromNativeAnthropic(resp, c, "glm-4.7", "glm-4.7", "glm-4.7", nil, time.Now(), apicompat.ResponsesClientToolMapping{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var body struct {
		Output []struct {
			Type      string `json:"type"`
			Arguments string `json:"arguments"`
		} `json:"output"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Output) != 1 || body.Output[0].Type != "function_call" {
		t.Fatalf("expected one function call, got %s", rec.Body.String())
	}
	if args := body.Output[0].Arguments; !json.Valid([]byte(args)) || args != `{"query":"status"}` {
		t.Fatalf("expected valid tool arguments, got %q", args)
	}
}
