package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

var excelImageTestPNGBase64 = func() string {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}()

func excelImageTaskFixture() *OpenAIImageTask {
	return &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Endpoint: openAIImagesGenerationsEndpoint, Model: "gpt-image-2", RequestModel: "gpt-image-2", Prompt: "draw a cat", N: 1}
}
func excelImageAccountFixture() *Account {
	account := excelTestAccount()
	account.Credentials = map[string]any{"model_mapping": map[string]any{"gpt-image-2": "gpt-image-2", "channel-image-alias": "gpt-image-2"}}
	return account
}
func excelImageServiceFixture(transport *excelTestHTTP, accounts ...*Account) *OpenAIGatewayService {
	cfg := &config.Config{Excel: config.DefaultExcelConfig()}
	parent, route := excelTestParent(), excelImageAccountFixture()
	if len(accounts) > 0 {
		route = accounts[0]
	}
	limiter := NewRateLimitService(&excelTempRuleRepo{parent: parent, route: route}, nil, cfg, nil, nil)
	return &OpenAIGatewayService{
		cfg:              cfg,
		accountRepo:      &excelTestRepo{parent: parent, route: route},
		rateLimitService: limiter,
		httpUpstream:     transport,
		billingService:   &BillingService{fallbackPrices: map[string]*ModelPricing{"gpt-image-2": {InputPricePerToken: 1e-6, OutputPricePerToken: 2e-6}}},
	}
}
func excelImageResponseFixture(usage string) string {
	suffix := ""
	if usage != "" {
		suffix = `,"usage":` + usage
	}
	return `{"data":[{"b64_json":"` + excelImageTestPNGBase64 + `"}]` + suffix + `}`
}

// imageProgressBoundaryBody exposes the first body read without relying on
// scheduling delays or a real network connection.
type imageProgressBoundaryBody struct {
	io.Reader
	beforeRead func()
	closed     bool
}

func (b *imageProgressBoundaryBody) Read(p []byte) (int, error) {
	if b.beforeRead != nil {
		before := b.beforeRead
		b.beforeRead = nil
		before()
	}
	return b.Reader.Read(p)
}

func (b *imageProgressBoundaryBody) Close() error {
	b.closed = true
	return nil
}

func TestImageHTTPProgressObservableBoundaries(t *testing.T) {
	for _, protocol := range []string{"excel", "images"} {
		for _, outcome := range []string{"success", "transport_error", "empty_response", "http_error", "read_error"} {
			t.Run(protocol+"/"+outcome, func(t *testing.T) {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
				writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
				reporter := writer.imagesProgressReporter()
				type checkpoint struct{ boundary, stage, body string }
				checkpoints := make(chan checkpoint, 3)
				release := make(chan struct{})
				defer close(release)
				observe := func(boundary string) {
					checkpoints <- checkpoint{boundary, reporter.currentStageText, recorder.Body.String()}
					<-release
				}
				ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
				ctx = context.WithValue(ctx, openAIImageRouteObserverKey{}, func(string, int) { observe("before_do") })
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
				body := &imageProgressBoundaryBody{Reader: strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":1}`))}
				body.beforeRead = func() {
					observe("read_body")
				}
				if outcome == "read_error" {
					body.Reader = iotest.ErrReader(errors.New("body interrupted"))
				}
				upstream := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					observe("in_do")
					switch outcome {
					case "transport_error":
						return nil, errors.New("transport interrupted")
					case "empty_response":
						return nil, nil
					case "http_error":
						return &http.Response{StatusCode: 400, Header: http.Header{}, Body: body}, nil
					default:
						return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: body}, nil
					}
				}}
				done := make(chan error, 1)
				go func() {
					task := excelImageTaskFixture()
					task.Downstream, task.Stream = OpenAIImageProtocolResponses, true
					var err error
					if protocol == "excel" {
						_, err = excelImageServiceFixture(upstream).forwardExcelImages(ctx, c, excelImageAccountFixture(), task, "")
					} else {
						_, err = (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageToImages(ctx, c, &Account{ID: 401, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key"}}, task, "")
					}
					done <- err
				}()
				awaitCheckpoint := func(boundary, stage string) string {
					t.Helper()
					select {
					case got := <-checkpoints:
						require.Equal(t, boundary, got.boundary)
						require.Equal(t, stage, got.stage)
						require.NotContains(t, got.body, "正在提交生成任务")
						require.NotContains(t, got.body, "正在等待生成结果")
						return got.body
					case err := <-done:
						t.Fatalf("finished before %s: %v", boundary, err)
					case <-time.After(5 * time.Second):
						t.Fatalf("did not reach %s", boundary)
					}
					return ""
				}
				assertStageDuration := func(stream, stage string, minimumMs int) {
					t.Helper()
					matched := 0
					for _, line := range strings.Split(stream, "\n") {
						if !strings.HasPrefix(line, "data: ") {
							continue
						}
						event := gjson.Parse(strings.TrimPrefix(line, "data: "))
						text := event.Get("text").String()
						if event.Get("type").String() != "response.reasoning_summary_text.done" || !strings.HasPrefix(text, stage) {
							continue
						}
						matched++
						_, duration, found := strings.Cut(text, "耗时: ")
						require.True(t, found, text)
						var elapsedMs int
						_, err := fmt.Sscanf(duration, "%dms", &elapsedMs)
						require.NoError(t, err)
						require.GreaterOrEqual(t, elapsedMs, minimumMs, stage)
					}
					require.Equal(t, 1, matched, "one completed duration for %s", stage)
				}
				before := awaitCheckpoint("before_do", "构建生成请求…")
				require.NotContains(t, before, "正在请求上游")
				release <- struct{}{}
				inDo := awaitCheckpoint("in_do", "正在请求上游…")
				require.NotContains(t, inDo, "正在读取响应")
				require.NotContains(t, inDo, "response.image_generation_call.in_progress", "progress alone must not commit generation or prevent failover")
				release <- struct{}{}
				if outcome != "transport_error" && outcome != "empty_response" {
					stage := "正在读取响应…"
					if outcome == "http_error" {
						stage = ""
					}
					atRead := awaitCheckpoint("read_body", stage)
					require.Contains(t, atRead, "传输计时不可用")
					require.NotContains(t, atRead, "正在等待响应")
					release <- struct{}{}
				}
				select {
				case err := <-done:
					if outcome == "success" {
						require.NoError(t, err)
					} else {
						require.Error(t, err)
						require.Contains(t, recorder.Body.String(), "失败：")
					}
				case <-time.After(5 * time.Second):
					t.Fatal("forward did not finish")
				}
				require.Equal(t, 1, upstream.calls)
				if outcome != "transport_error" && outcome != "empty_response" {
					require.True(t, body.closed)
				}
				require.Contains(t, recorder.Body.String(), "传输计时不可用")
				if outcome == "success" || outcome == "read_error" {
					assertStageDuration(recorder.Body.String(), "正在读取响应…", 0)
				}
			})
		}
	}
}

func TestImageHTTPProgressTraceAttempts(t *testing.T) {
	for _, scenario := range []string{"retry", "missing_write", "write_error", "missing_trace", "late_callback"} {
		t.Run(scenario, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
			writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
			p := writer.imagesProgressReporter()
			req := httptest.NewRequest(http.MethodPost, "http://upstream.test", nil)
			req, finish, err := p.traceGeneration(req)
			require.NoError(t, err)
			trace := httptrace.ContextClientTrace(req.Context())
			switch scenario {
			case "retry":
				for i := 0; i < 2; i++ {
					trace.GetConn("upstream.test")
					trace.WroteHeaders()
					require.Equal(t, "正在请求上游…", p.currentStageText)
					trace.WroteRequest(httptrace.WroteRequestInfo{})
					require.Equal(t, "正在等待响应…", p.currentStageText)
				}
			case "missing_write":
				trace.WroteHeaders()
			case "write_error":
				trace.WroteHeaders()
				trace.WroteRequest(httptrace.WroteRequestInfo{Err: io.ErrClosedPipe})
				require.Contains(t, recorder.Body.String(), "失败：")
			}
			beforeFinish := recorder.Body.String()
			require.NoError(t, finish())
			if scenario == "write_error" {
				// Do may return much later; the failed write was already timed.
				require.Equal(t, beforeFinish, recorder.Body.String())
			}
			if scenario == "late_callback" {
				before := recorder.Body.String()
				trace.GetConn("upstream.test")
				trace.WroteHeaders()
				trace.WroteRequest(httptrace.WroteRequestInfo{})
				require.Equal(t, before, recorder.Body.String())
			}
			var stages []string
			for _, line := range strings.Split(recorder.Body.String(), "\n") {
				if strings.HasPrefix(line, "data: ") {
					event := gjson.Parse(strings.TrimPrefix(line, "data: "))
					if event.Get("type").String() == "response.reasoning_summary_text.done" {
						stages = append(stages, event.Get("text").String())
					}
				}
			}
			if scenario == "retry" {
				require.Len(t, stages, 4)
				for i, stage := range stages {
					prefix := "正在请求上游… 耗时:"
					if i%2 == 1 {
						prefix = "正在等待响应… 耗时:"
					}
					require.True(t, strings.HasPrefix(stage, prefix), stage)
				}
			} else {
				require.NotContains(t, recorder.Body.String(), "正在等待响应")
				if scenario != "write_error" {
					require.NotContains(t, recorder.Body.String(), "耗时:")
					require.Contains(t, recorder.Body.String(), "传输计时不可用")
				}
			}
		})
	}
}

func TestImageHTTPProgressDisabledTrace(t *testing.T) {
	var progress *imageProgressReporter
	req := httptest.NewRequest(http.MethodPost, "http://upstream.test", nil)
	traced, finish, err := progress.traceGeneration(req)
	require.NoError(t, err)
	require.Same(t, req, traced, "other channels do not install a trace without a progress writer")
	require.Nil(t, httptrace.ContextClientTrace(traced.Context()))
	require.NoError(t, finish())
}

func TestExcelImageAttemptTimingMilliseconds(t *testing.T) {
	for _, tc := range []struct {
		name             string
		prepare, sending time.Duration
		missingPrepare   bool
		missingSend      bool
	}{
		{name: "phase_sum", prepare: 2112 * time.Millisecond, sending: 1089 * time.Millisecond},
		{name: "rounding", prepare: 2112500 * time.Microsecond, sending: 1089750 * time.Microsecond},
		{name: "zero"},
		{name: "no_preparation_boundary", missingPrepare: true},
		{name: "no_send_boundary", prepare: time.Second, missingSend: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now().Add(-time.Minute)
			timing := &excelImageAttemptTiming{startedAt: start}
			if !tc.missingPrepare {
				timing.requestStartedAt = start.Add(tc.prepare)
			}
			if !tc.missingPrepare && !tc.missingSend {
				timing.requestSentAt = timing.requestStartedAt.Add(tc.sending)
			}
			result := &OpenAIImageResult{}
			timing.applyToResult(result)
			if tc.missingPrepare {
				require.Nil(t, result.FirstByteMs)
			} else {
				require.NotNil(t, result.FirstByteMs)
				require.Equal(t, int(tc.prepare.Milliseconds()), *result.FirstByteMs)
			}
			if tc.missingPrepare || tc.missingSend {
				require.Nil(t, result.FirstTokenMs)
				require.Nil(t, result.StreamFirstEventMs)
				return
			}
			require.NotNil(t, result.FirstTokenMs)
			require.NotNil(t, result.StreamFirstEventMs)
			require.Equal(t, int(tc.sending.Milliseconds()), *result.StreamFirstEventMs)
			require.Equal(t, int((tc.prepare + tc.sending).Milliseconds()), *result.FirstTokenMs)
			require.InDelta(t, *result.FirstTokenMs, *result.FirstByteMs+*result.StreamFirstEventMs, 1)
			require.GreaterOrEqual(t, result.Duration.Milliseconds(), int64(*result.FirstTokenMs))
		})
	}
}

func TestExcelImageProcessingStart(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			c, _ := excelTestContext("")
			ctx := c.Request.Context()
			before := time.Now()
			var writer *OpenAIResponsesImageProgressWriter
			if stream {
				writer = NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
				writer.startedAt = before.Add(-time.Second)
				ctx = WithOpenAIResponsesImageProgressWriter(ctx, writer)
			}
			start := excelImageProcessingStartedAt(ctx, c)
			if stream {
				require.Equal(t, writer.startedAt, start)
			} else {
				require.False(t, start.Before(before), "start at processing, not request creation/authentication")
				require.False(t, start.After(time.Now()))
			}
			value, exists := c.Get(excelImageStartedAtKey)
			require.True(t, exists)
			require.Equal(t, start, value)
			require.Equal(t, start, excelImageProcessingStartedAt(context.WithValue(ctx, excelImageAdmissionTaskKey{}, excelImageTaskFixture()), c), "retain R across account attempts")
		})
	}
}

func TestExcelImageHTTPTraceObservations(t *testing.T) {
	for _, progressOutput := range []bool{false, true} {
		for _, scenario := range []string{"success", "missing_write", "write_error", "missing_trace", "late_callback"} {
			t.Run(fmt.Sprintf("progress=%t/%s", progressOutput, scenario), func(t *testing.T) {
				c, recorder := excelTestContext("")
				var progress *imageProgressReporter
				prepareStartedAt := time.Now().Add(-time.Second)
				if progressOutput {
					writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
					writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
					progress = writer.imagesProgressReporter()
					require.NoError(t, progress.startStageAt("构建生成请求…", prepareStartedAt))
				}
				var headers, writes int
				existing := &httptrace.ClientTrace{
					WroteHeaders: func() { headers++ },
					WroteRequest: func(httptrace.WroteRequestInfo) { writes++ },
				}
				req := c.Request.WithContext(httptrace.WithClientTrace(c.Request.Context(), existing))
				timing := &excelImageAttemptTiming{startedAt: time.Now().Add(-2 * time.Second)}
				req, finish, err := progress.traceGeneration(req, timing)
				require.NoError(t, err)
				trace := httptrace.ContextClientTrace(req.Context())
				require.NotNil(t, trace)
				boundary := timing.requestStartedAt
				if progressOutput {
					require.Equal(t, boundary, progress.currentStageStartedAt)
					require.Equal(t, "正在请求上游…", progress.currentStageText)
					require.Contains(t, recorder.Body.String(), fmt.Sprintf("构建生成请求… 耗时: %dms", boundary.Sub(prepareStartedAt).Milliseconds()), "the previous stage ends at exactly B")
				}
				if scenario != "missing_trace" && scenario != "late_callback" {
					trace.WroteHeaders()
					require.Equal(t, 1, headers, "compose the existing trace")
					require.Equal(t, boundary, timing.requestStartedAt, "headers must not reset Excel's request clock")
					if progressOutput {
						require.Equal(t, boundary, progress.currentStageStartedAt)
					}
				}
				switch scenario {
				case "success":
					trace.WroteRequest(httptrace.WroteRequestInfo{})
					require.Equal(t, 1, writes)
					require.False(t, timing.requestSentAt.IsZero())
					if progressOutput {
						require.Equal(t, "正在等待响应…", progress.currentStageText)
						require.Equal(t, timing.requestSentAt, progress.currentStageStartedAt)
					}
				case "write_error":
					trace.WroteRequest(httptrace.WroteRequestInfo{Err: io.ErrClosedPipe})
					require.Equal(t, 1, writes)
				}
				require.NoError(t, finish())
				if scenario == "late_callback" {
					before := recorder.Body.String()
					lateDone := make(chan struct{})
					go func() {
						trace.WroteHeaders()
						trace.WroteRequest(httptrace.WroteRequestInfo{})
						close(lateDone)
					}()
					<-lateDone
					require.Equal(t, before, recorder.Body.String(), "finish fences late progress writes")
					require.Equal(t, 1, headers)
					require.Equal(t, 1, writes, "an existing callback still receives its event")
				}
				result := &OpenAIImageResult{}
				timing.applyToResult(result)
				require.NotNil(t, result.FirstByteMs)
				if scenario == "success" {
					require.NotNil(t, result.FirstTokenMs)
					require.NotNil(t, result.StreamFirstEventMs)
					if progressOutput {
						require.Contains(t, recorder.Body.String(), fmt.Sprintf("正在请求上游… 耗时: %dms", *result.StreamFirstEventMs))
					}
				} else {
					require.True(t, timing.requestSentAt.IsZero())
					require.Nil(t, result.FirstTokenMs)
					require.Nil(t, result.StreamFirstEventMs)
					require.NotContains(t, recorder.Body.String(), "正在等待响应")
				}
			})
		}
	}
}

func TestExcelImageStageTimingAcrossReferences(t *testing.T) {
	imageBytes, err := base64.StdEncoding.DecodeString(excelImageTestPNGBase64)
	require.NoError(t, err)
	for _, stream := range []bool{false, true} {
		for _, referenceCount := range []int{0, 1, 2} {
			t.Run(fmt.Sprintf("stream=%t/references=%d", stream, referenceCount), func(t *testing.T) {
				c, recorder := excelTestContext("")
				ctx := c.Request.Context()
				var progress *imageProgressReporter
				var writer *OpenAIResponsesImageProgressWriter
				if stream {
					writer = NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
					writer.startedAt = writer.startedAt.Add(-100 * time.Millisecond)
					writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
					progress = writer.imagesProgressReporter()
					ctx = WithOpenAIResponsesImageProgressWriter(ctx, writer)
				}
				task := excelImageTaskFixture()
				task.Downstream, task.Stream = OpenAIImageProtocolResponses, stream
				if referenceCount > 0 {
					task.Endpoint = openAIImagesEditsEndpoint
				}
				for i := 0; i < referenceCount; i++ {
					task.InputImageURLs = append(task.InputImageURLs, fmt.Sprintf("https://cdn.example.invalid/reference-%d.png", i))
				}
				var preparedAt, requestAt, requestBoundary, beforeSend, afterSend time.Time
				ctx = context.WithValue(ctx, openAIImageRouteObserverKey{}, func(string, int) {
					preparedAt = time.Now()
					_, initialized := c.Get(excelImageStartedAtKey)
					require.True(t, initialized, "capture R before preparing references")
					if stream {
						expected := "构建生成请求…"
						if referenceCount == 1 {
							expected = "正在下载 reference-0.png"
						} else if referenceCount > 1 {
							expected = "正在拼接参考图片…"
						}
						require.Equal(t, expected, progress.currentStageText)
					}
					// The preparation stage remains open until traceGeneration starts.
					time.Sleep(5 * time.Millisecond)
				})
				c.Request = c.Request.WithContext(ctx)
				downloads := 0
				upstream := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					if req.Method == http.MethodGet {
						downloads++
						require.Nil(t, httptrace.ContextClientTrace(req.Context()), "reference downloads do not observe generation's send boundary")
						_, initialized := c.Get(excelImageStartedAtKey)
						require.True(t, initialized)
						time.Sleep(5 * time.Millisecond)
						return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(bytes.NewReader(imageBytes))}, nil
					}
					requestAt = time.Now()
					if stream {
						requestBoundary = progress.currentStageStartedAt
						require.Equal(t, "正在请求上游…", progress.currentStageText)
					}
					require.Nil(t, req.GetBody, "generation remains non-replayable")
					trace := httptrace.ContextClientTrace(req.Context())
					require.NotNil(t, trace)
					require.NotNil(t, trace.WroteRequest)
					time.Sleep(10 * time.Millisecond) // Connection setup belongs to the send stage.
					if trace.WroteHeaders != nil {
						trace.WroteHeaders()
					}
					time.Sleep(15 * time.Millisecond) // Request-body sending.
					beforeSend = time.Now()
					trace.WroteRequest(httptrace.WroteRequestInfo{})
					afterSend = time.Now()
					if stream {
						require.Equal(t, "正在等待响应…", progress.currentStageText)
					}
					time.Sleep(40 * time.Millisecond) // Waiting must not enter any first metric.
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":2}`)))}, nil
				}}
				account := excelImageAccountFixture()
				plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
				require.NoError(t, err)
				result, err := excelImageServiceFixture(upstream).ForwardOpenAIImageByRoute(ctx, c, account, task, plan, "")
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, referenceCount, downloads)
				require.Equal(t, referenceCount+1, upstream.calls)
				require.Equal(t, stream, result.StreamCompleted)
				require.NotNil(t, result.FirstByteMs)
				require.NotNil(t, result.StreamFirstEventMs)
				require.NotNil(t, result.FirstTokenMs)
				start := excelImageProcessingStartedAt(ctx, c)
				require.GreaterOrEqual(t, *result.FirstByteMs, int(preparedAt.Sub(start).Milliseconds()))
				require.GreaterOrEqual(t, *result.StreamFirstEventMs, 25)
				require.GreaterOrEqual(t, *result.FirstTokenMs, int(beforeSend.Sub(start).Milliseconds()))
				require.LessOrEqual(t, *result.FirstTokenMs, int(afterSend.Sub(start).Milliseconds()), "stop at WroteRequest, not Do returning after the wait")
				require.InDelta(t, *result.FirstTokenMs, *result.FirstByteMs+*result.StreamFirstEventMs, 1)
				require.GreaterOrEqual(t, result.Duration.Milliseconds()-int64(*result.FirstTokenMs), int64(40))
				if stream {
					require.Equal(t, writer.startedAt, start)
					require.Equal(t, int(requestBoundary.Sub(start).Milliseconds()), *result.FirstByteMs)
					require.Contains(t, recorder.Body.String(), fmt.Sprintf("正在请求上游… 耗时: %dms", *result.StreamFirstEventMs))
				} else {
					require.LessOrEqual(t, *result.FirstByteMs, int(requestAt.Sub(start).Milliseconds()))
				}
			})
		}
	}
}

func TestExcelImageStageTimingAccountAttempts(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, observeSecondSend := range []bool{false, true} {
			t.Run(fmt.Sprintf("stream=%t/observe_second_send=%t", stream, observeSecondSend), func(t *testing.T) {
				c, recorder := excelTestContext("")
				ctx := c.Request.Context()
				if stream {
					writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
					writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
					ctx = WithOpenAIResponsesImageProgressWriter(ctx, writer)
				}
				task := excelImageTaskFixture()
				task.Downstream, task.Stream = OpenAIImageProtocolResponses, stream
				var previousTrace *httptrace.ClientTrace
				var secondSendAt time.Time
				attempt := 0
				upstream := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					attempt++
					trace := httptrace.ContextClientTrace(req.Context())
					require.NotNil(t, trace)
					if attempt == 1 {
						previousTrace = trace
						trace.WroteRequest(httptrace.WroteRequestInfo{})
						return &http.Response{StatusCode: 429, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"rate limited"}}`))}, nil
					}
					before := recorder.Body.String()
					previousTrace.WroteRequest(httptrace.WroteRequestInfo{})
					require.Equal(t, before, recorder.Body.String(), "finished attempt cannot modify the new attempt")
					if observeSecondSend {
						trace.WroteRequest(httptrace.WroteRequestInfo{})
						secondSendAt = time.Now()
					}
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":2}`)))}, nil
				}}
				svc := excelImageServiceFixture(upstream)
				account := excelImageAccountFixture()
				result, err := svc.forwardExcelImages(ctx, c, account, task, "")
				require.Error(t, err)
				require.Nil(t, result)
				start := excelImageProcessingStartedAt(ctx, c)
				time.Sleep(10 * time.Millisecond)
				secondStartedAt := time.Now()
				result, err = svc.forwardExcelImages(ctx, c, account, task, "")
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, start, excelImageProcessingStartedAt(ctx, c))
				require.NotNil(t, result.FirstByteMs)
				require.GreaterOrEqual(t, *result.FirstByteMs, int(secondStartedAt.Sub(start).Milliseconds()), "preparation uses the shared processing clock")
				if observeSecondSend {
					require.NotNil(t, result.FirstTokenMs)
					require.NotNil(t, result.StreamFirstEventMs)
					require.LessOrEqual(t, *result.FirstTokenMs, int(secondSendAt.Sub(start).Milliseconds()))
					require.InDelta(t, *result.FirstTokenMs, *result.FirstByteMs+*result.StreamFirstEventMs, 1)
				} else {
					require.Nil(t, result.FirstTokenMs, "do not carry T from the prior account attempt")
					require.Nil(t, result.StreamFirstEventMs)
				}
				require.Equal(t, 2, upstream.calls, "attempts are only issued by the caller")
			})
		}
	}
}

func TestExcelImageProgressWriteFailureKeepsSendTiming(t *testing.T) {
	downstream := &excelFailingHTTPWriter{ResponseRecorder: httptest.NewRecorder(), marker: "正在等待响应"}
	c, _ := gin.CreateTestContext(downstream)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
	ctx := WithOpenAIResponsesImageProgressWriter(c.Request.Context(), writer)
	c.Request = c.Request.WithContext(ctx)
	upstream := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		trace := httptrace.ContextClientTrace(req.Context())
		require.NotNil(t, trace)
		trace.WroteRequest(httptrace.WroteRequestInfo{})
		require.True(t, downstream.failed, "fail progress after the successful send")
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":10,"output_tokens":20}`)))}, nil
	}}
	task := excelImageTaskFixture()
	task.Downstream, task.Stream = OpenAIImageProtocolResponses, true
	result, err := excelImageServiceFixture(upstream).forwardExcelImages(ctx, c, excelImageAccountFixture(), task, "")
	require.Error(t, err)
	require.NotNil(t, result)
	require.True(t, result.ClientDisconnected)
	require.Equal(t, 10, result.Usage.InputTokens)
	require.Equal(t, 20, result.Usage.OutputTokens)
	require.NotNil(t, result.FirstByteMs)
	require.NotNil(t, result.StreamFirstEventMs)
	require.NotNil(t, result.FirstTokenMs)
	require.InDelta(t, *result.FirstTokenMs, *result.FirstByteMs+*result.StreamFirstEventMs, 1)
	require.Equal(t, 1, upstream.calls)
}

// Each checkpoint blocks the producer: assertions never race the SSE writer.
// A partial status/header block specifically proves first-byte != full headers.
func TestImageHTTPProgressRealTransportBoundaries(t *testing.T) {
	for _, scenario := range []struct {
		outcome string
		excel   bool
	}{
		{"success", false}, {"read_error", false}, {"wait_cancel", false}, {"upload_error", false},
		{"success", true}, {"read_error", true}, {"wait_cancel", true}, {"upload_error", true},
	} {
		outcome := scenario.outcome
		t.Run(fmt.Sprintf("excel=%t/%s", scenario.excel, outcome), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
			writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
			p := writer.imagesProgressReporter()
			type snapshot struct {
				boundary, stage, stream string
				at                      time.Time
			}
			checkpoints := make(chan snapshot)
			release := make(chan struct{})
			defer close(release)
			observe := func(boundary string) {
				checkpoints <- snapshot{boundary, p.currentStageText, recorder.Body.String(), time.Now()}
				<-release
			}
			allowPartial, allowHeaders, allowBody := make(chan struct{}), make(chan struct{}), make(chan struct{})
			wait := func(ch <-chan struct{}) bool {
				select {
				case <-ch:
					return true
				case <-ctx.Done():
					return false
				}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					return
				}
				if !wait(allowPartial) {
					return
				}
				conn, rw, err := w.(http.Hijacker).Hijack()
				if err != nil {
					return
				}
				defer conn.Close()
				_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 4\r\n")
				_ = rw.Flush()
				if !wait(allowHeaders) {
					return
				}
				_, _ = rw.WriteString("Content-Type: application/json\r\n\r\n")
				_ = rw.Flush()
				if !wait(allowBody) {
					return
				}
				if outcome == "read_error" {
					_, _ = rw.WriteString("{")
				} else {
					_, _ = rw.WriteString("null")
				}
				_ = rw.Flush()
			}))
			defer server.Close()
			defer cancel() // Release server gates before Close on assertion failure.
			reader, body := io.Pipe()
			defer reader.Close()
			defer body.Close()
			trace := &httptrace.ClientTrace{
				WroteHeaders: func() { observe("upload") },
				WroteRequest: func(info httptrace.WroteRequestInfo) {
					if info.Err == nil {
						observe("wait")
					}
				},
				GotFirstResponseByte: func() { observe("partial_headers") },
			}
			req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodPost, server.URL, reader)
			require.NoError(t, err)
			require.NoError(t, p.BuildingRequest())
			var timing *excelImageAttemptTiming
			if scenario.excel {
				timing = &excelImageAttemptTiming{startedAt: writer.startedAt}
			}
			req, finish, err := p.traceGeneration(req, timing)
			require.NoError(t, err)
			done := make(chan error, 1)
			var readDuration time.Duration
			go func() {
				resp, err := server.Client().Do(req)
				progressErr := finish()
				if err != nil {
					done <- err
					return
				}
				defer resp.Body.Close()
				if progressErr != nil {
					done <- progressErr
					return
				}
				if err := p.startStage("正在读取响应…"); err != nil {
					done <- err
					return
				}
				observe("read")
				measured := &imageProgressBody{ReadCloser: &imageProgressBoundaryBody{Reader: resp.Body, beforeRead: func() { observe("reading_body") }}}
				_, err = io.ReadAll(measured)
				readDuration = measured.duration
				if progressErr := p.finishReading(measured); err == nil {
					err = progressErr
				}
				observe("decoded") // Local CPU starts after the read stage closes.
				done <- err
			}()
			checkpoint := func(boundary, stage string) snapshot {
				t.Helper()
				select {
				case got := <-checkpoints:
					require.Equal(t, boundary, got.boundary)
					require.Equal(t, stage, got.stage)
					return got
				case err := <-done:
					t.Fatalf("finished before %s: %v", boundary, err)
				case <-time.After(5 * time.Second):
					t.Fatalf("missing %s", boundary)
				}
				return snapshot{}
			}
			upload := checkpoint("upload", "正在请求上游…")
			require.NotContains(t, upload.stream, "正在等待响应")
			release <- struct{}{}
			if outcome == "upload_error" {
				require.NoError(t, body.CloseWithError(errors.New("upload failed")))
			} else {
				_, err = body.Write([]byte("request body"))
				require.NoError(t, err)
				require.NoError(t, body.Close())
				waiting := checkpoint("wait", "正在等待响应…")
				require.Contains(t, waiting.stream, "耗时:")
				release <- struct{}{}
				close(allowPartial)
				partial := checkpoint("partial_headers", "正在等待响应…")
				require.NotContains(t, partial.stream, "正在读取响应")
				release <- struct{}{}
				if outcome == "wait_cancel" {
					cancel()
				} else {
					close(allowHeaders)
					reading := checkpoint("read", "正在读取响应…")
					require.Contains(t, reading.stream, "正在等待响应… 耗时:")
					release <- struct{}{}
					checkpoint("reading_body", "正在读取响应…")
					close(allowBody)
					release <- struct{}{}
					decoded := checkpoint("decoded", "")
					require.Contains(t, decoded.stream, fmt.Sprintf("正在读取响应… 耗时: %dms", readDuration.Milliseconds()))
					require.LessOrEqual(t, readDuration, decoded.at.Sub(reading.at))
					release <- struct{}{}
				}
			}
			select {
			case err := <-done:
				if outcome == "success" {
					require.NoError(t, err)
				} else {
					require.Error(t, err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("transport did not finish")
			}
			if outcome == "upload_error" {
				require.NotContains(t, recorder.Body.String(), "正在等待响应")
			}
			if timing != nil {
				result := &OpenAIImageResult{}
				timing.applyToResult(result)
				require.NotNil(t, result.FirstByteMs)
				if outcome == "upload_error" {
					require.Nil(t, result.FirstTokenMs)
					require.Nil(t, result.StreamFirstEventMs)
				} else {
					require.NotNil(t, result.FirstTokenMs)
					require.NotNil(t, result.StreamFirstEventMs)
					require.InDelta(t, *result.FirstTokenMs, *result.FirstByteMs+*result.StreamFirstEventMs, 1)
					require.Contains(t, recorder.Body.String(), fmt.Sprintf("正在请求上游… 耗时: %dms", *result.StreamFirstEventMs))
				}
			}
		})
	}
}

func TestExcelRemoteImageAdmissionAndMaterialization(t *testing.T) {
	data, err := base64.StdEncoding.DecodeString(excelImageTestPNGBase64)
	require.NoError(t, err)
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprint(mixed), func(t *testing.T) {
			refs := `{"type":"input_image","image_url":"https://cdn.example.invalid/a.png?signature=secret"}`
			if mixed {
				refs += `,{"type":"input_image","image_url":"https://cdn.example.invalid/a.png?signature=secret"},{"type":"input_image","image_url":"data:image/png;base64,` + excelImageTestPNGBase64 + `"},{"type":"input_file","filename":"note.txt","file_data":"data:text/plain;base64,bm90ZXM="}`
			}
			task, err := ParseOpenAIResponsesImageTask([]byte(`{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_text","text":"draw"},` + refs + `]}]}`))
			require.NoError(t, err)
			before := cloneOpenAIImageTask(task)
			tr := &excelTestHTTP{do: func(req *http.Request, proxy string, accountID int64, concurrency int) (*http.Response, error) {
				require.Equal(t, http.MethodGet, req.Method)
				require.Empty(t, proxy)
				require.Zero(t, accountID)
				require.Empty(t, req.Header.Get("Authorization"))
				require.Empty(t, req.Header.Get("Cookie"))
				require.True(t, HTTPUpstreamPublicHostsOnly(req.Context()))
				require.True(t, HTTPUpstreamPinnedPublicDownload(req.Context()))
				_, deadline := req.Context().Deadline()
				require.True(t, deadline)
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(bytes.NewReader(data))}, nil
			}}
			svc := excelImageServiceFixture(tr)
			require.True(t, excelImageAdmissionCompatible(WithExcelImageAdmissionTask(context.Background(), task), excelImageAccountFixture()))
			_, err = PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: excelImageAccountFixture()})
			require.NoError(t, err)
			require.Zero(t, tr.calls)
			prepared, err := svc.materializeExcelImageReferences(context.Background(), task, config.DefaultExcelConfig(), nil)
			require.NoError(t, err)
			body, contentType, err := buildExcelImageBody(prepared, "gpt-image-2", config.DefaultExcelConfig())
			require.NoError(t, err)
			_, params, err := mime.ParseMediaType(contentType)
			require.NoError(t, err)
			form, err := multipart.NewReader(bytes.NewReader(body), params["boundary"]).ReadForm(1 << 20)
			require.NoError(t, err)
			defer form.RemoveAll()
			require.Len(t, form.File["image"], 1)
			if mixed {
				require.Equal(t, 1, strings.Count(form.Value["prompt"][0], "notes"))
			}
			require.Equal(t, 1, tr.calls)
			require.Equal(t, before, task)
		})
	}
}

func TestExcelRemoteImageValidationAndFailures(t *testing.T) {
	for _, raw := range []string{"http://localhost/a", "https://127.0.0.1/a", "https://10.0.0.1/a", "https://[::1]/a", "file:///tmp/a", "ftp://example.com/a", "https://user:secret@example.com/a", "https://example.com/a#fragment"} {
		err := validateExcelRemoteImageURL(raw)
		require.Error(t, err)
		require.NotContains(t, err.Error(), raw)
	}
	data, err := base64.StdEncoding.DecodeString(excelImageTestPNGBase64)
	require.NoError(t, err)
	for _, mode := range []string{"status", "MIME", "bytes", "pixels", "corrupt", "timeout", "canceled", "transport"} {
		t.Run(mode, func(t *testing.T) {
			task := excelImageTaskFixture()
			task.Endpoint = openAIImagesEditsEndpoint
			task.InputImageURLs = []string{"https://cdn.example.invalid/a?signature=secret"}
			tr := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				require.Equal(t, http.MethodGet, req.Method, "no generation may be submitted")
				status, ct, body := 200, "image/png", data
				switch mode {
				case "status":
					status = 404
				case "MIME":
					ct = "image/jpeg"
				case "bytes":
					body = bytes.Repeat([]byte("a"), 100)
				case "pixels":
					body = bytes.Clone(data)
					binary.BigEndian.PutUint32(body[16:20], 4097)
					binary.BigEndian.PutUint32(body[20:24], 4097)
					binary.BigEndian.PutUint32(body[29:33], crc32.ChecksumIEEE(body[12:29]))
				case "corrupt":
					body = data[:len(data)-12]
				case "timeout":
					return nil, context.DeadlineExceeded
				case "canceled":
					return nil, context.Canceled
				case "transport":
					return nil, fmt.Errorf("GET %s failed", req.URL)
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {ct}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
			}}
			svc := excelImageServiceFixture(tr)
			if mode == "bytes" {
				svc.cfg.Excel.MaxImageBytes = 50
			}
			c, _ := excelTestContext("")
			result, err := svc.forwardExcelImages(context.Background(), c, excelImageAccountFixture(), task, "")
			require.Nil(t, result)
			var failure *OpenAIImagesUpstreamError
			require.ErrorAs(t, err, &failure)
			require.Equal(t, "reference_image_download_failed", failure.Code)
			require.NotContains(t, err.Error(), "secret")
			require.Equal(t, 1, tr.calls)
		})
	}
}

func TestExcelImagePromptSizes(t *testing.T) {
	cases := []struct{ size, want string }{
		{"", "auto"}, {"auto", "auto"},
		{"1024x1024", "auto"}, {"1536x1024", "auto"}, {"1024x1536", "auto"},
		{"1280x720", "auto"}, {"720x1280", "auto"},
		{"2048x2048", "auto"}, {"3072x2048", "auto"}, {"2048x3072", "auto"},
		{"1920x1080", "auto"}, {"1080x1920", "auto"},
		{"18446744073709551616x18446744073709551616", "auto"},
		{"24000000000000000000x13500000000000000000", "auto"},
		{"1025x1024", "auto"}, {"1921x1080", "auto"}, {"1600x1000", "auto"}, {"16:9", ""},
		{"0x1024", ""}, {"-1x-1", ""}, {"1.5x1", ""}, {"+1x1", ""}, {"1X1", ""},
		{"1x", ""}, {"abc", ""}, {"1x1x1", ""},
		{"18446744073709551617x18446744073709551616", "auto"},
	}
	for _, tc := range cases {
		t.Run(tc.size, func(t *testing.T) {
			task := excelImageTaskFixture()
			task.Size, task.SizeTier = tc.size, "4K"
			before := *task
			account := excelImageAccountFixture()
			prepared, err := prepareExcelImageTask(task)
			valid := tc.want != "" || tc.size == ""
			require.Equal(t, valid, excelImageAdmissionCompatible(WithExcelImageAdmissionTask(context.Background(), task), account))
			_, reason := EvaluateOpenAIImageAccount(NewOpenAIImageSchedulingRequirements(task, "", false, nil), account)
			body, _, bodyErr := buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig())
			if valid {
				require.NoError(t, err)
				require.NoError(t, bodyErr)
				require.Empty(t, reason)
				require.Equal(t, tc.want, prepared.Size)
				require.Equal(t, normalizeOpenAIImageSizeTier(tc.want), prepared.SizeTier)
				require.Equal(t, tc.want, gjson.GetBytes(body, "size").String())
				changes, err := adaptExcelImageParameters(cloneOpenAIImageTask(task))
				require.NoError(t, err)
				if tc.size != tc.want {
					require.Contains(t, changes, ExcelImageParameterAdaptation{Field: "size", Original: tc.size, Value: tc.want, Reason: "excel_parameter_adapted"})
				}
			} else {
				require.ErrorContains(t, err, "size")
				require.Error(t, bodyErr)
				require.Equal(t, "image_size_incompatible", reason)
				tr := &excelTestHTTP{}
				c, _ := excelTestContext("")
				_, err := excelImageServiceFixture(tr, account).forwardExcelImages(c.Request.Context(), c, account, task, "")
				require.ErrorContains(t, err, "size")
				require.Zero(t, tr.calls)
			}
			require.Equal(t, &before, task)
		})
	}
}

func TestExcelImageAdmissionAndPlanner(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*OpenAIImageTask)
	}{
		{"mask", func(v *OpenAIImageTask) { v.HasMask = true }},
		{"output_format", func(v *OpenAIImageTask) { v.OutputFormat = "unknown" }},
		{"empty_prompt", func(v *OpenAIImageTask) { v.Prompt = " " }},
		{"too_many_outputs", func(v *OpenAIImageTask) { v.N = 4 }},
		{"private_remote", func(v *OpenAIImageTask) {
			v.Endpoint = openAIImagesEditsEndpoint
			v.InputImageURLs = []string{"http://127.0.0.1/image.png"}
		}},
		{"file", func(v *OpenAIImageTask) {
			v.Endpoint = openAIImagesEditsEndpoint
			v.referenceInputs = []openAIReferenceInput{{FieldName: "image", RefID: "file-x"}}
		}},
		{"empty_edit", func(v *OpenAIImageTask) { v.Endpoint = openAIImagesEditsEndpoint }},
		{"chat", func(v *OpenAIImageTask) { v.Downstream = OpenAIImageProtocolChatCompletions }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := excelImageTaskFixture()
			tc.change(task)
			account := excelImageAccountFixture()
			_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
			require.Error(t, err)
			ctx := WithExcelImageAdmissionTask(context.Background(), task)
			require.False(t, excelImageAdmissionCompatible(ctx, account))
			require.True(t, excelImageAdmissionCompatible(ctx, &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}))
			tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				t.Fatal("invalid task spent an upstream request")
				return nil, nil
			}}
			c, _ := excelTestContext("")
			_, err = excelImageServiceFixture(tr).forwardExcelImages(ctx, c, account, task, "")
			require.Error(t, err)
			require.Zero(t, tr.calls)
		})
	}
	account := excelImageAccountFixture()
	task := excelImageTaskFixture()
	plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
	require.NoError(t, err)
	require.Equal(t, OpenAIImageProtocolExcel, plan.Upstream)
	require.True(t, account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityNative))
	for _, capability := range []OpenAIEndpointCapability{OpenAIEndpointCapabilityImagesEdits, OpenAIEndpointCapabilityImagesGenerations} {
		require.True(t, account.SupportsOpenAIEndpointCapability(capability))
		require.True(t, accountSupportsOpenAICompatibleEndpointCapability(account, capability))
	}
	task.RequestModel = "gpt-image-2-extra"
	_, err = PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
	require.Error(t, err)
}

func TestExcelResponsesImagePreparationPreservesExplicitCount(t *testing.T) {
	body := []byte(`{"model":"gpt-image-2","prompt":"draw","stream":true,"n":2}`)
	task, err := ParseOpenAIResponsesImageTask(body)
	require.NoError(t, err)
	before := cloneOpenAIImageTask(task)
	prepared, err := prepareExcelImageTask(task)
	require.NoError(t, err)
	require.False(t, prepared.Stream)
	require.Equal(t, OpenAIImageProtocolImages, prepared.Downstream)
	upstreamBody, _, err := buildExcelImageBody(prepared, "gpt-image-2", config.DefaultExcelConfig())
	require.NoError(t, err)
	require.Equal(t, int64(2), gjson.GetBytes(upstreamBody, "n").Int())
	require.Equal(t, before, task)
}

func TestExcelResponsesImageAdmissionRejectsUnsupportedRequests(t *testing.T) {
	for _, options := range []string{
		`"output_format":"gif"`, `"partial_images":0.5`,
	} {
		t.Run(options, func(t *testing.T) {
			task, err := ParseOpenAIResponsesImageTask([]byte(`{"model":"gpt-image-2","stream":true,"input":"draw","tools":[{"type":"image_generation",` + options + `}]}`))
			require.NoError(t, err)
			assertExcelResponsesTaskRejected(t, task)
		})
	}
	for _, reference := range []string{
		`{"type":"input_image","image_url":"http://localhost/a.png"}`,
		`{"type":"input_file","file_data":"data:application/pdf;base64,JVBERi0=","filename":"test.pdf"}`,
	} {
		task, err := ParseOpenAIResponsesImageTask([]byte(`{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_text","text":"draw"},` + reference + `]}]}`))
		require.NoError(t, err)
		assertExcelResponsesTaskRejected(t, task)
	}
}

func assertExcelResponsesTaskRejected(t *testing.T, task *OpenAIImageTask) {
	t.Helper()
	account := excelImageAccountFixture()
	before := cloneOpenAIImageTask(task)
	require.False(t, excelImageAdmissionCompatible(WithExcelImageAdmissionTask(context.Background(), task), account))
	_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
	require.Error(t, err)
	_, _, err = buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig())
	require.Error(t, err)
	plans, err := PlanOpenAIResponsesImageRouteCandidates(OpenAIImageRoutePlanInput{Task: task})
	require.NoError(t, err)
	for _, plan := range plans {
		require.NotEqual(t, OpenAIImageProtocolExcel, plan.Upstream)
	}
	require.Equal(t, before, task)
}

func TestExcelResponsesImageBridge(t *testing.T) {
	for _, format := range []string{"png", "jpeg", "webp"} {
		for _, stream := range []bool{false, true} {
			for _, editing := range []bool{false, true} {
				t.Run(fmt.Sprintf("format=%s/stream=%t/edit=%t", format, stream, editing), func(t *testing.T) {
					input := `"draw a cat"`
					if editing {
						input = `[{"role":"user","content":[{"type":"input_text","text":"draw a cat"},{"type":"input_image","image_url":"data:image/png;base64,` + excelImageTestPNGBase64 + `"}]}]`
					}
					body := []byte(fmt.Sprintf(`{"model":"gpt-image-2","input":%s,"stream":%t,"tools":[{"type":"image_generation","quality":"high","output_format":%q}]}`, input, stream, format))
					task, err := ParseOpenAIResponsesImageTask(body)
					require.NoError(t, err)
					before := cloneOpenAIImageTask(task)
					account := excelImageAccountFixture()
					plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
					require.NoError(t, err)
					require.Equal(t, OpenAIImageProtocolResponses, plan.Downstream)
					require.True(t, excelImageAdmissionCompatible(WithExcelImageAdmissionTask(context.Background(), task), account))
					tr := &excelTestHTTP{do: func(req *http.Request, _ string, id int64, concurrency int) (*http.Response, error) {
						require.Equal(t, int64(41), id)
						require.Equal(t, 4, concurrency)
						if editing {
							require.Equal(t, excelImagesEndpointPrefix+"edits", req.URL.Path)
						} else {
							require.Equal(t, excelImagesEndpointPrefix+"generations", req.URL.Path)
							upstreamBody, err := io.ReadAll(req.Body)
							require.NoError(t, err)
							require.False(t, gjson.GetBytes(upstreamBody, "stream").Exists())
							require.Equal(t, "high", gjson.GetBytes(upstreamBody, "quality").String())
						}
						return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":2}`)))}, nil
					}}
					c, rec := excelTestContext("")
					if stream {
						c.Request = c.Request.WithContext(WithOpenAIResponsesImageProgressWriter(c.Request.Context(), NewOpenAIResponsesImageProgressWriter(c, task.Model)))
					}
					result, err := excelImageServiceFixture(tr, account).ForwardOpenAIImageByRoute(c.Request.Context(), c, account, task, plan, "")
					require.NoError(t, err)
					require.Equal(t, stream, result.StreamCompleted)
					require.Equal(t, 1, result.Usage.InputTokens)
					require.Equal(t, 2, result.Usage.OutputTokens)
					require.Zero(t, result.Usage.ThinkingTokens)
					require.Equal(t, before, task)
					require.Contains(t, rec.Body.String(), "image_generation_call")
					require.Contains(t, rec.Body.String(), `"output_format":"`+format+`"`)
					if stream {
						require.Contains(t, rec.Body.String(), "response.completed")
					}
				})
			}
		}
	}
}

func TestExcelImageParameterWhitelists(t *testing.T) {
	for _, value := range []string{"", "auto", "low", "medium", "high", "xhigh", "opaque", "transparent", "other"} {
		t.Run(value, func(t *testing.T) {
			task := excelImageTaskFixture()
			task.Quality, task.Background = value, value
			prepared, err := prepareExcelImageTask(task)
			require.NoError(t, err)
			quality := "auto"
			if value == "low" || value == "medium" || value == "high" {
				quality = value
			}
			background := "auto"
			if value == "opaque" {
				background = value
			}
			require.Equal(t, quality, prepared.Quality)
			require.Equal(t, background, prepared.Background)
			require.Equal(t, value, task.Quality)
			require.Equal(t, value, task.Background)
		})
	}
}

func TestExcelImagePromptDimensionOrder(t *testing.T) {
	for _, editing := range []bool{false, true} {
		for _, size := range []string{"", "auto", "2048x2048", "1600x1000"} {
			t.Run(fmt.Sprintf("edit=%t/size=%s", editing, size), func(t *testing.T) {
				refs := `{"type":"input_file","filename":"note.txt","file_data":"data:text/plain;base64,bm90ZXM="}`
				if editing {
					refs += `,{"type":"input_image","image_url":"data:image/png;base64,` + excelImageTestPNGBase64 + `"}`
				}
				task, err := ParseOpenAIResponsesImageTask([]byte(`{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_text","text":"draw"},` + refs + `]}]}`))
				require.NoError(t, err)
				task.Size = size
				before := *task
				prepared, err := prepareExcelImageTask(task)
				require.NoError(t, err)
				again, err := prepareExcelImageTask(prepared)
				require.NoError(t, err)
				require.Equal(t, prepared.Prompt, again.Prompt)
				require.Equal(t, 1, strings.Count(prepared.Prompt, "notes"))
				if size != "" && size != "auto" {
					require.True(t, strings.HasPrefix(prepared.Prompt, "draw\n图片尺寸: "+size))
					require.Equal(t, 1, strings.Count(prepared.Prompt, "图片尺寸:"))
					require.Less(t, strings.Index(prepared.Prompt, "图片尺寸:"), strings.Index(prepared.Prompt, "notes"))
				} else {
					require.NotContains(t, prepared.Prompt, "图片尺寸:")
				}
				require.Equal(t, &before, task)
			})
		}
	}
}

func TestExcelImageOutputTranscoding(t *testing.T) {
	for _, format := range []string{"png", "jpeg", "webp"} {
		t.Run(format, func(t *testing.T) {
			tr := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.Equal(t, "auto", gjson.GetBytes(body, "size").String())
				require.Equal(t, "png", gjson.GetBytes(body, "output_format").String())
				require.False(t, gjson.GetBytes(body, "output_compression").Exists())
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":2}`)))}, nil
			}}
			task := excelImageTaskFixture()
			compression := 75
			task.OutputFormat, task.OutputCompression, task.Size = format, &compression, "2048x2048"
			before := *task
			c, _ := excelTestContext("")
			result, err := excelImageServiceFixture(tr).forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), task, "")
			require.NoError(t, err)
			require.Equal(t, &before, task)
			require.Equal(t, 1, tr.calls)
			require.Equal(t, 2, result.Usage.OutputTokens)
			require.Equal(t, []string{"1x1"}, result.ImageOutputSizes)
			artifact := result.Images[0]
			require.Equal(t, format, artifact.OutputFormat)
			require.Equal(t, "image/"+format, artifact.MIMEType)
			data, err := base64.StdEncoding.DecodeString(artifact.B64JSON)
			require.NoError(t, err)
			decoded, actualFormat, err := image.Decode(bytes.NewReader(data))
			require.NoError(t, err)
			require.Equal(t, format, actualFormat)
			if format == "jpeg" {
				r, g, b, _ := decoded.At(0, 0).RGBA()
				require.Greater(t, r, uint32(65000))
				require.Greater(t, g, uint32(65000))
				require.Greater(t, b, uint32(65000))
			}
		})
	}
}

type excelTranscodeObjectStore struct {
	openAIChatImageMaterializerObjectStore
	t      *testing.T
	format string
}

func (s excelTranscodeObjectStore) Upload(_ context.Context, key string, body io.Reader, contentType string) (int64, error) {
	data, err := io.ReadAll(body)
	require.NoError(s.t, err)
	_, actual, err := image.Decode(bytes.NewReader(data))
	require.NoError(s.t, err)
	require.Equal(s.t, s.format, actual)
	require.Equal(s.t, "image/"+s.format, contentType)
	ext := s.format
	if ext == "jpeg" {
		ext = "jpg"
	}
	require.True(s.t, strings.HasSuffix(key, "."+ext), key)
	s.stub.calls++
	return int64(len(data)), nil
}

func TestExcelImageTranscodedObjectStorage(t *testing.T) {
	for _, format := range []string{"png", "jpeg", "webp"} {
		for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/%t", format, downstream, stream), func(t *testing.T) {
					tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
						return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":2}`)))}, nil
					}}
					stub := &openAIChatImageMaterializerStub{publicURL: "https://cdn.example.com/generated." + format}
					svc := excelImageServiceFixture(tr)
					svc.SetOpenAIChatImageObjectStorageService(NewOpenAIChatImageObjectStorageService(openAIChatImageMaterializerSettingRepo{}, nil, func(context.Context, *S3CompatibleConfig) (ObjectStore, error) {
						return excelTranscodeObjectStore{openAIChatImageMaterializerObjectStore: openAIChatImageMaterializerObjectStore{stub: stub}, t: t, format: format}, nil
					}))
					task := excelImageTaskFixture()
					task.OutputFormat, task.ResponseFormat, task.Downstream, task.Stream = format, "url", downstream, stream
					account := excelImageAccountFixture()
					plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
					require.NoError(t, err)
					c, rec := excelTestContext("")
					result, err := svc.ForwardOpenAIImageByRoute(c.Request.Context(), c, account, task, plan, "")
					require.NoError(t, err)
					require.Equal(t, 1, stub.calls)
					require.Equal(t, 2, result.Usage.OutputTokens)
					require.Contains(t, rec.Body.String(), stub.publicURL)
				})
			}
		}
	}
}

func TestExcelImageTranscodingFailureRetainsMeasurement(t *testing.T) {
	var large bytes.Buffer
	require.NoError(t, png.Encode(&large, image.NewRGBA(image.Rect(0, 0, 20000, 1))))
	body := `{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(large.Bytes()) + `"}],"usage":{"input_tokens":1,"output_tokens":2}}`
	tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}}
	task := excelImageTaskFixture()
	task.OutputFormat = "webp"
	c, _ := excelTestContext("")
	result, err := excelImageServiceFixture(tr).forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), task, "")
	require.ErrorContains(t, err, "conversion failed")
	require.True(t, result.BillableFailure)
	require.Equal(t, 2, result.Usage.OutputTokens)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, []string{"20000x1"}, result.ImageOutputSizes)
	require.Equal(t, 1, tr.calls)
}

func TestExcelImageGenerationNAndJSON(t *testing.T) {
	for _, raw := range []string{"0", "4", "true", "1.5", "1.0", "null", `"1"`} {
		task := excelImageTaskFixture()
		task.Body = []byte(`{"n":` + raw + `}`)
		_, _, err := buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig())
		require.Error(t, err, raw)
	}
	for _, n := range []int{0, 1, 3} {
		task := excelImageTaskFixture()
		task.Size = "1280x720"
		task.Quality = "high"
		task.Background = "opaque"
		if n > 0 {
			task.N = n
			task.ExplicitN = true
			task.Body = []byte(fmt.Sprintf(`{"n":%d}`, n))
		}
		body, ct, err := buildExcelImageBody(task, "operator-image-model", config.DefaultExcelConfig())
		require.NoError(t, err)
		require.Equal(t, "application/json", ct)
		require.Equal(t, "operator-image-model", gjson.GetBytes(body, "model").String())
		require.Equal(t, "png", gjson.GetBytes(body, "output_format").String())
		require.Equal(t, n > 0, gjson.GetBytes(body, "n").Exists())
		if n > 0 {
			require.EqualValues(t, n, gjson.GetBytes(body, "n").Int())
		}
	}
}

func TestExcelImageEditMultipart(t *testing.T) {
	for _, count := range []int{1, 2, 4} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			task := excelImageTaskFixture()
			task.Endpoint = openAIImagesEditsEndpoint
			for i := 0; i < count; i++ {
				task.InputImageURLs = append(task.InputImageURLs, "data:image/png;base64,"+excelImageTestPNGBase64)
			}
			task.N = 3
			task.ExplicitN = true
			body, ct, err := buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig())
			require.NoError(t, err)
			typ, p, err := mime.ParseMediaType(ct)
			require.NoError(t, err)
			require.Equal(t, "multipart/form-data", typ)
			reader := multipart.NewReader(bytes.NewReader(body), p["boundary"])
			seen := 0
			fields := map[string]string{}
			for {
				part, err := reader.NextPart()
				if err == io.EOF {
					break
				}
				require.NoError(t, err)
				data, err := io.ReadAll(part)
				require.NoError(t, err)
				if part.FileName() != "" {
					seen++
					require.Equal(t, "image", part.FormName())
					require.Equal(t, "image/webp", part.Header.Get("Content-Type"))
					require.True(t, strings.HasSuffix(part.FileName(), ".webp"))
					_, format, err := image.Decode(bytes.NewReader(data))
					require.NoError(t, err)
					require.Equal(t, "webp", format)
				} else {
					fields[part.FormName()] = string(data)
				}
			}
			require.Equal(t, 1, seen)
			require.Equal(t, "3", fields["n"])
			require.Equal(t, "gpt-image-2", fields["model"])
			cfg := config.DefaultExcelConfig()
			cfg.MaxImagesPerRequest = count - 1
			_, _, err = buildExcelImageBody(task, "gpt-image-2", cfg)
			require.Error(t, err)
			cfg = config.DefaultExcelConfig()
			cfg.MaxImageBytes = 4
			_, _, err = buildExcelImageBody(task, "gpt-image-2", cfg)
			require.NoError(t, err)
		})
	}
	data, err := base64.StdEncoding.DecodeString(excelImageTestPNGBase64)
	require.NoError(t, err)
	task := excelImageTaskFixture()
	task.Endpoint = openAIImagesEditsEndpoint
	task.Uploads = []OpenAIImagesUpload{{FieldName: "image", ContentType: "image/png", Data: data}}
	_, _, err = buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig())
	require.NoError(t, err)
	task.Uploads[0].ContentType = "image/jpeg"
	_, _, err = buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig())
	require.Error(t, err)
}

func TestExcelImageForwardInheritedModels(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	ctx := context.Background()
	settingsService := NewSettingService(&gatewayForwardingSettingRepoStub{values: map[string]string{}}, &config.Config{})
	settings, err := settingsService.GetAllSettings(ctx)
	require.NoError(t, err)
	settings.OpenAIExcelFreeModels = []string{"gpt-image-2"}
	settings.OpenAIExcelPaidModels = []string{"gpt-image-2"}
	require.NoError(t, settingsService.UpdateOpenAISettings(ctx, settings))
	tr := &excelTestHTTP{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
		require.Equal(t, int64(41), id)
		require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
		require.Equal(t, "parent-account", req.Header.Get("ChatGPT-Account-ID"))
		require.Equal(t, excelImagesEndpointPrefix+"generations", req.URL.Path)
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.Equal(t, "gpt-image-2", gjson.GetBytes(body, "model").String())
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":2}`)))}, nil
	}}
	account := excelImageAccountFixture()
	account.Credentials = map[string]any{}
	svc := excelImageServiceFixture(tr, account)
	svc.settingService = settingsService
	c, _ := excelTestContext("")
	result, err := svc.forwardExcelImages(c.Request.Context(), c, account, excelImageTaskFixture(), "")
	require.NoError(t, err)
	require.Equal(t, "gpt-image-2", result.BillingModel)
	require.Equal(t, 1, tr.calls)
	require.Empty(t, account.Credentials)
	settings.OpenAIExcelFreeModels = []string{}
	settings.OpenAIExcelPaidModels = []string{}
	require.NoError(t, settingsService.UpdateOpenAISettings(ctx, settings))
	c, _ = excelTestContext("")
	_, err = svc.forwardExcelImages(c.Request.Context(), c, account, excelImageTaskFixture(), "")
	require.Error(t, err)
	require.Equal(t, 1, tr.calls, "empty default lists must reject before submitting")
}

func TestExcelImageForwardResourcesAndMeasuredUsage(t *testing.T) {
	for _, editing := range []bool{false, true} {
		t.Run(fmt.Sprint(editing), func(t *testing.T) {
			account := excelImageAccountFixture()
			proxyID := int64(9)
			account.ProxyID = &proxyID
			account.Proxy = &Proxy{ID: proxyID, Protocol: "http", Host: "127.0.0.1", Port: 8080}
			tr := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
				require.Equal(t, int64(41), id)
				require.Equal(t, 4, n)
				require.Contains(t, proxy, "127.0.0.1:8080")
				require.Equal(t, "Bearer parent-token", req.Header.Get("Authorization"))
				require.Equal(t, "parent-account", req.Header.Get("ChatGPT-Account-ID"))
				require.Equal(t, "excel", req.Header.Get("X-OpenAI-Internal-Basispoints-Client-Editor"))
				require.Empty(t, req.Header.Get("OpenAI-Beta"))
				require.Equal(t, "bps.openai.com", req.URL.Host)
				require.Nil(t, req.GetBody, "non-idempotent image submissions must not be replayable")
				deadline, ok := req.Context().Deadline()
				require.True(t, ok)
				require.Greater(t, time.Until(deadline), 590*time.Second)
				timeout, ok := HTTPUpstreamResponseHeaderTimeoutFromContext(req.Context())
				require.True(t, ok)
				require.Equal(t, 600*time.Second, timeout)
				if editing {
					require.Equal(t, excelImagesEndpointPrefix+"edits", req.URL.Path)
					require.Contains(t, req.Header.Get("Content-Type"), "multipart/form-data; boundary=")
				} else {
					require.Equal(t, excelImagesEndpointPrefix+"generations", req.URL.Path)
					body, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					require.Equal(t, "gpt-image-2", gjson.GetBytes(body, "model").String())
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":0,"output_tokens":0}`)))}, nil
			}}
			svc := excelImageServiceFixture(tr, account)
			svc.settingService = excelSettingsWithLegacyRows(t)
			c, rec := excelTestContext("")
			task := excelImageTaskFixture()
			if editing {
				task.Endpoint = openAIImagesEditsEndpoint
				task.InputImageURLs = []string{"data:image/png;base64," + excelImageTestPNGBase64}
			}
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
			require.NoError(t, err)
			result, err := svc.ForwardOpenAIImageByRoute(c.Request.Context(), c, account, task, plan, "channel-image-alias")
			require.NoError(t, err)
			require.Equal(t, 1, tr.calls)
			require.Equal(t, 1, result.ImageCount)
			require.True(t, result.ResponsesFinalUsageCaptured)
			require.Empty(t, result.ImageInputSize)
			require.True(t, result.imageInputSizeCaptured)
			require.Equal(t, []string{"1x1"}, result.ImageOutputSizes)
			require.Equal(t, OpenAIUsage{}, result.Usage)
			require.Equal(t, "gpt-image-2", result.BillingModel)
			require.Equal(t, 200, rec.Code)
			require.Equal(t, excelImageTestPNGBase64, gjson.Get(rec.Body.String(), "data.0.b64_json").String())
		})
	}
}

func TestExcelImageRequestedDimensions(t *testing.T) {
	for _, size := range []string{"", "auto", "1024x1024", "1920x1080", "1080x1920", "3072x2048"} {
		t.Run("size="+size, func(t *testing.T) {
			mapped, err := normalizeExcelImageSize(size)
			require.NoError(t, err)
			tr := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.Equal(t, mapped, gjson.GetBytes(body, "size").String())
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":0,"output_tokens":0}`)))}, nil
			}}
			svc := excelImageServiceFixture(tr)
			c, _ := excelTestContext("")
			task := excelImageTaskFixture()
			task.Size = size
			result, err := svc.forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), task, "")
			require.NoError(t, err)
			require.Equal(t, size, result.ImageInputSize)
			require.Equal(t, size, task.Size)
			require.True(t, result.imageInputSizeCaptured)
			require.Equal(t, []string{"1x1"}, result.ImageOutputSizes)
			require.Equal(t, 1, result.ImageCount)
			require.Equal(t, 1, tr.calls)
		})
	}
}

func TestExcelImageErrorsAndNoReplay(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"empty", `{"data":[]}`, 200}, {"bad_json", `not json`, 200}, {"bad_base64", `{"data":[{"b64_json":"invalid"}]}`, 200}, {"url", `{"data":[{"url":"https://example.invalid/a.png"}]}`, 200},
		{"missing_usage", excelImageResponseFixture(""), 200}, {"partial_usage", excelImageResponseFixture(`{"input_tokens":1}`), 200},
		{"auth", `{"error":{"type":"invalid_request_error","code":"employee_api_key_requires_corporate_network","message":"Your IP is not authorized to make this request."},"diagnostic":"private-upstream-detail"}`, 401}, {"forbidden", `{"error":{"message":"denied"}}`, 403}, {"quota", `{"error":{"message":"limited"}}`, 429}, {"overloaded", `{"error":{"message":"busy"}}`, 503},
		{"redirect", `redirect`, 302},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			}}
			c, rec := excelTestContext("")
			svc := excelImageServiceFixture(tr)
			result, err := svc.forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), excelImageTaskFixture(), "")
			require.Error(t, err)
			require.Equal(t, 1, tr.calls)
			var failover *UpstreamFailoverError
			require.Equal(t, tc.status == http.StatusUnauthorized, errors.As(err, &failover))
			if failover != nil {
				require.Nil(t, result)
				require.False(t, c.Writer.Written())
				require.Empty(t, rec.Body.String())
				require.Equal(t, http.StatusUnauthorized, failover.StatusCode)
				require.False(t, failover.RetryableOnSameAccount)
				require.Equal(t, "employee_api_key_requires_corporate_network", gjson.GetBytes(failover.ResponseBody, "error.code").String())
				require.NotContains(t, string(failover.ResponseBody), "private-upstream-detail")
				require.NotContains(t, err.Error(), "corporate_network")
				require.Equal(t, []int64{41}, svc.rateLimitService.accountRepo.(*excelTempRuleRepo).errorIDs)
			}
		})
	}
	tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) { return nil, context.DeadlineExceeded }}
	c, _ := excelTestContext("")
	_, err := excelImageServiceFixture(tr).forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), excelImageTaskFixture(), "")
	require.Error(t, err)
	require.Equal(t, 1, tr.calls)
	var failover *UpstreamFailoverError
	require.False(t, errors.As(err, &failover))
}

func TestExcelImageIOErrorDiagnostics(t *testing.T) {
	const bearerToken = "excel-transport-bearer-secret"
	const cookieToken = "excel-transport-cookie-secret"
	const queryToken = "excel-transport-query-secret"
	const proxyPassword = "excel-transport-proxy-secret"
	const requestID = "req-excel-image-read-error"
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	for _, tc := range []struct {
		name, stage, reason, errorType, code, message string
		status                                        int
		cause                                         error
		bodyRead, longCause                           bool
	}{
		{
			name: "transport_failed", stage: "request_send", reason: "proxyconnect tcp: connection reset by peer",
			errorType: "upstream_error", code: "transport_error", status: http.StatusBadGateway,
			message: "Excel image transport failed; execution status is unknown",
		},
		{
			name: "request_timeout", stage: "request_send", reason: "TLS handshake: context deadline exceeded", cause: context.DeadlineExceeded,
			errorType: "upstream_error", code: "upstream_timeout", status: http.StatusGatewayTimeout,
			message: "Excel image request timed out; execution status is unknown",
		},
		{
			name: "response_timeout", stage: "response_body_read", reason: "read: context deadline exceeded", cause: context.DeadlineExceeded, bodyRead: true,
			errorType: "upstream_error", code: "upstream_timeout", status: http.StatusGatewayTimeout,
			message: "Excel image response timed out; execution status is unknown",
		},
		{
			name: "response_read_failed", stage: "response_body_read", reason: "http2: stream error: INTERNAL_ERROR; received from peer", bodyRead: true,
			errorType: "api_error", code: "invalid_image_response", status: http.StatusBadGateway,
			message: "Excel image response read failed",
		},
		{
			name: "bounded_cause", stage: "request_send", reason: "lookup: no such host", longCause: true,
			errorType: "upstream_error", code: "transport_error", status: http.StatusBadGateway,
			message: "Excel image transport failed; execution status is unknown",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs.Reset()
			account := excelImageAccountFixture()
			account.Name = "Excel image route"
			account.Proxy = &Proxy{ID: 72, Name: "Excel image proxy", Protocol: ProxyProtocolHTTP, Host: "proxy.example.invalid", Port: 8080, Username: "proxy-user", Password: proxyPassword}
			account.ProxyID = &account.Proxy.ID
			rawCause := tc.reason + "; Authorization: Bearer " + bearerToken + "; Cookie: \"session=" + cookieToken + "\"; https://proxy-user:" + proxyPassword + "@proxy.example.invalid/private-proxy-path?access_token=" + queryToken + "; credential echo parent-token"
			if tc.longCause {
				rawCause += strings.Repeat(" ordinary diagnostic", 200)
			}
			ioErr := errors.New(rawCause)
			if tc.cause != nil {
				ioErr = fmt.Errorf("%s: %w", rawCause, tc.cause)
			}
			var body *imageProgressBoundaryBody
			tr := &excelTestHTTP{do: func(req *http.Request, proxy string, _ int64, _ int) (*http.Response, error) {
				require.Nil(t, req.GetBody)
				require.Contains(t, proxy, proxyPassword)
				if !tc.bodyRead {
					return nil, ioErr
				}
				body = &imageProgressBoundaryBody{Reader: io.MultiReader(strings.NewReader(`{"private_response":"body-must-not-be-recorded"}`), iotest.ErrReader(ioErr))}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"X-Request-Id": {requestID}}, Body: body}, nil
			}}
			c, rec := excelTestContext("")
			svc := excelImageServiceFixture(tr, account)
			// Low-level I/O diagnostics do not depend on raw upstream body logging.
			svc.cfg.Gateway.LogUpstreamErrorBody = false
			task := excelImageTaskFixture()
			result, err := svc.forwardExcelImages(c.Request.Context(), c, account, task, "")
			require.Nil(t, result)
			var upstreamErr *OpenAIImagesUpstreamError
			require.ErrorAs(t, err, &upstreamErr)
			require.Equal(t, tc.status, upstreamErr.StatusCode)
			require.Equal(t, tc.errorType, upstreamErr.ErrorType)
			require.Equal(t, tc.code, upstreamErr.Code)
			require.Equal(t, tc.message, upstreamErr.Message)
			publicBody := openAIImagesUpstreamErrorBody(upstreamErr)
			require.Equal(t, tc.message, gjson.GetBytes(publicBody, "error.message").String())
			require.NotContains(t, string(publicBody), tc.reason)
			require.Equal(t, 1, tr.calls)
			var failover *UpstreamFailoverError
			require.False(t, errors.As(err, &failover))
			require.False(t, c.Writer.Written())
			require.Empty(t, rec.Body.String())
			if body != nil {
				require.True(t, body.closed)
			}

			message := "Excel image transport failed"
			if tc.bodyRead {
				message = "Excel image response read failed"
			}
			require.Equal(t, http.StatusBadGateway, c.GetInt(OpsUpstreamStatusCodeKey))
			require.Equal(t, message, c.GetString(OpsUpstreamErrorMessageKey))
			detail := c.GetString(OpsUpstreamErrorDetailKey)
			require.True(t, json.Valid([]byte(detail)))
			require.Equal(t, tc.stage, gjson.Get(detail, "error_stage").String())
			require.Equal(t, "direct", gjson.Get(detail, "target_type").String())
			cause := gjson.Get(detail, "error_cause").String()
			require.Contains(t, cause, tc.reason)
			require.Contains(t, cause, "[redacted]")
			require.LessOrEqual(t, len(cause), 2048)
			if tc.longCause {
				require.Len(t, cause, 2048)
			}
			value, exists := c.Get(OpsUpstreamErrorsKey)
			require.True(t, exists)
			events := value.([]*OpsUpstreamErrorEvent)
			require.Len(t, events, 1)
			event := events[0]
			require.Equal(t, "request_error", event.Kind)
			require.Equal(t, tc.stage, event.Stage)
			require.Equal(t, message, event.Message)
			require.Equal(t, detail, event.Detail)
			require.Equal(t, account.ID, event.AccountID)
			require.Equal(t, account.Name, event.AccountName)
			require.Equal(t, account.Platform, event.Platform)
			if tc.bodyRead {
				require.Equal(t, http.StatusOK, event.UpstreamStatusCode)
				require.Equal(t, requestID, event.UpstreamRequestID)
			} else {
				require.Zero(t, event.UpstreamStatusCode)
				require.Empty(t, event.UpstreamRequestID)
			}
			require.Equal(t, account.ProxyID, event.ProxyID)
			require.Equal(t, account.Proxy.Name, event.ProxyName)
			require.Empty(t, event.UpstreamURL)
			require.Empty(t, event.UpstreamResponseBody)
			entry := &OpsInsertErrorLogInput{UpstreamErrors: events}
			require.NoError(t, SanitizeOpsUpstreamErrorsForQueue(entry))
			require.NotNil(t, entry.UpstreamErrorsJSON)
			storedEvents, err := ParseOpsUpstreamErrors(*entry.UpstreamErrorsJSON)
			require.NoError(t, err)
			require.Len(t, storedEvents, 1)
			require.JSONEq(t, detail, storedEvents[0].Detail)

			var completed gjson.Result
			for _, line := range strings.Split(logs.String(), "\n") {
				if gjson.Get(line, "msg").String() == "excel.images.completed" {
					require.False(t, completed.Exists(), "exactly one completion log per attempt")
					completed = gjson.Parse(line)
				}
			}
			require.True(t, completed.Exists())
			require.Equal(t, tc.code, completed.Get("error_class").String())
			require.Equal(t, tc.stage, completed.Get("error_stage").String())
			require.Equal(t, "direct", completed.Get("target_type").String())
			require.Equal(t, cause, completed.Get("error_cause").String())
			for _, secret := range []string{bearerToken, cookieToken, queryToken, proxyPassword, "parent-token", "private-proxy-path", "body-must-not-be-recorded", task.Prompt} {
				require.NotContains(t, detail, secret)
				require.NotContains(t, *entry.UpstreamErrorsJSON, secret)
				require.NotContains(t, logs.String(), secret)
			}
		})
	}
}

func TestExcelImageSafetyViolations(t *testing.T) {
	const message = "Your request was rejected by the safety system. safety_violations=[sexual]."
	const requestID = "req-excel-image-safety"
	for _, tc := range []struct {
		name, message   string
		status          int
		nested          bool
		safetyViolation bool
		messageObject   bool
	}{
		{name: "http_error", message: message, status: http.StatusForbidden, safetyViolation: true},
		{name: "json_error_with_usage", message: message, status: http.StatusOK, safetyViolation: true},
		{name: "nested_error_with_usage", message: strings.ReplaceAll(message, "safety_violations", "SAFETY_VIOLATIONS"), status: http.StatusOK, nested: true, safetyViolation: true},
		{name: "other_error", message: `{"prompt":"safety_violations"}`, status: http.StatusBadRequest, messageObject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errorObj := gin.H{"type": "upstream_error", "code": "moderation_blocked", "message": tc.message, "param": "prompt", "status": http.StatusUnprocessableEntity}
			if tc.messageObject {
				errorObj["message"] = json.RawMessage(tc.message)
			}
			payload := gin.H{"id": "resp-excel-safety", "diagnostic": "safety_violations"}
			if tc.nested {
				payload["data"] = []gin.H{{"error": errorObj}}
			} else {
				payload["error"] = errorObj
			}
			if tc.status == http.StatusOK {
				payload["usage"] = json.RawMessage(`{"input_tokens":3,"output_tokens":7,"input_tokens_details":{"text_tokens":3},"output_tokens_details":{"image_tokens":7}}`)
			}
			body, err := json.Marshal(payload)
			require.NoError(t, err)
			headers := http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {requestID}, "Retry-After": {"9"}}
			var original *OpenAIImagesUpstreamError
			if tc.status == http.StatusOK {
				_, _, _, parseErr := parseOpenAIImageImagesJSONBody(body, excelImageTaskFixture())
				require.ErrorAs(t, parseErr, &original)
			} else {
				original = openAIImagesUpstreamErrorFromHTTP(tc.status, headers, body)
				original.Message = sanitizeExcelHTTPErrorText(original.Message)
			}
			tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Header: headers, Body: io.NopCloser(bytes.NewReader(body))}, nil
			}}
			c, rec := excelTestContext("")
			account, task := excelImageAccountFixture(), excelImageTaskFixture()
			task.Prompt = "draw the word safety_violations"
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
			require.NoError(t, err)
			require.Equal(t, OpenAIImageProtocolExcel, plan.Upstream)
			result, err := excelImageServiceFixture(tr, account).ForwardOpenAIImageByRoute(c.Request.Context(), c, account, task, plan, "")
			var upstreamErr *OpenAIImagesUpstreamError
			require.ErrorAs(t, err, &upstreamErr)
			require.Equal(t, original.Error(), upstreamErr.Error())
			require.Equal(t, openAIImagesUpstreamErrorBody(original), openAIImagesUpstreamErrorBody(upstreamErr))
			original.ExcelSafetyViolation = tc.safetyViolation
			require.Equal(t, original, upstreamErr, "only the wire-output flag may differ from the original parsed error")
			if tc.status == http.StatusOK {
				require.Equal(t, http.StatusUnprocessableEntity, upstreamErr.StatusCode)
				require.Equal(t, "resp-excel-safety", upstreamErr.UpstreamRequestID)
				require.NotNil(t, result)
				require.Equal(t, requestID, result.RequestID)
				require.Equal(t, headers, result.ResponseHeaders)
				require.Equal(t, OpenAIUsage{InputTokens: 3, OutputTokens: 7, TextInputTokens: 3, ImageOutputTokens: 7}, result.Usage)
				require.True(t, result.UpstreamError)
				require.True(t, result.BillableFailure)
				require.True(t, result.ResponsesFinalUsageCaptured)
			} else {
				require.Nil(t, result)
				require.Equal(t, tc.status, upstreamErr.StatusCode)
				require.Equal(t, requestID, upstreamErr.UpstreamRequestID)
				require.Equal(t, headers, upstreamErr.ResponseHeaders)
			}
			var failover *UpstreamFailoverError
			require.False(t, errors.As(err, &failover))
			require.Equal(t, 1, tr.calls)
			require.Empty(t, rec.Body.String())
		})
	}
}

func TestExcelImageUnauthorizedFailoverOutputSafety(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		semanticOutput, committed bool
	}{
		{name: "gateway_progress"},
		{name: "semantic_output", semanticOutput: true},
		{name: "committed", committed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"denied"}}`))}, nil
			}}
			c, _ := excelTestContext("")
			writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
			if tc.semanticOutput {
				require.NoError(t, writer.EmitReasoning("already delivered"))
			}
			if tc.committed {
				MarkResponseCommitted(c)
			}
			ctx := WithOpenAIResponsesImageProgressWriter(c.Request.Context(), writer)
			task := excelImageTaskFixture()
			task.Downstream, task.Stream = OpenAIImageProtocolResponses, true
			result, err := excelImageServiceFixture(tr).forwardExcelImages(ctx, c, excelImageAccountFixture(), task, "")
			require.Nil(t, result)
			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover)
			require.Equal(t, !tc.semanticOutput && !tc.committed, failover.SafeToFailoverAfterWrite)
			require.Equal(t, tc.semanticOutput, writer.HasSemanticOutput())
			require.Equal(t, 1, tr.calls)
		})
	}
}

func TestExcelImageHTTPErrorOpsDetails(t *testing.T) {
	const message = "Your IP is not authorized to make this request."
	const code = "employee_api_key_requires_corporate_network"
	const requestID = "req-excel-image-corporate-network"
	const proxyPassword = "upstream-proxy-password"
	const responseToken = "upstream-token-secret"
	const unsafeBodyDetail = "Upstream error body is not complete valid JSON; original contents cannot be safely retained"
	for _, tc := range []struct {
		name          string
		enabled       bool
		limit         int
		padding       int
		wantLimit     int
		nilConfig     bool
		direct        bool
		readTruncated bool
	}{
		{name: "structured_body", enabled: true, limit: 4096, wantLimit: 4096},
		{name: "default_limit", enabled: true, padding: 3000, wantLimit: 2048},
		{name: "configured_limit", enabled: true, limit: 256, padding: 3000, wantLimit: 256},
		{name: "disabled_direct", limit: 4096, direct: true},
		{name: "nil_config", nilConfig: true},
		{name: "read_limit", enabled: true, limit: 4096, padding: int(openAIUpstreamErrorBodyReadLimitForConfig(nil)) + 1, wantLimit: 4096, readTruncated: true},
		{name: "read_limit_disabled", limit: 4096, padding: int(openAIUpstreamErrorBodyReadLimitForConfig(nil)) + 1, readTruncated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, privateKey := newTestAgentIdentityKey(t)
			identity := key.runtimeID + ` parent-token AgentAssertion echoed-assertion`
			safeIdentity := `[redacted] [redacted] AgentAssertion [redacted]`
			errorFields := `"error":{"type":"invalid_request_error","code":"` + code + `","message":"` + message + `","param":"api_key"},"diagnostic":"ordinary diagnostic","identity":"`
			suffix := `","padding":"` + strings.Repeat("x", tc.padding) + `"}`
			body := `{"proxy_password":"` + proxyPassword + `","token":"` + responseToken + `",` + errorFields + identity + suffix
			bodyReader := strings.NewReader(body)
			safeBody := `{"proxy_password":"[REDACTED]","token":"[REDACTED]",` + errorFields + safeIdentity + suffix
			var safePayload map[string]any
			require.NoError(t, json.Unmarshal([]byte(safeBody), &safePayload))
			safeJSON, err := json.Marshal(safePayload)
			require.NoError(t, err)
			safeBody = string(safeJSON)
			account := excelImageAccountFixture()
			account.Name = "Excel image route"
			account.Proxy = &Proxy{ID: 72, Name: "Excel image proxy", Protocol: ProxyProtocolHTTP, Host: "proxy.example.invalid", Port: 8080, Username: "proxy-user", Password: "proxy-secret"}
			account.ProxyID = &account.Proxy.ID
			if tc.direct {
				account.Proxy, account.ProxyID = nil, nil
			}
			tr := &excelTestHTTP{do: func(_ *http.Request, proxy string, accountID int64, _ int) (*http.Response, error) {
				require.Equal(t, *account.ParentAccountID, accountID)
				if tc.direct {
					require.Empty(t, proxy)
				} else {
					require.Contains(t, proxy, "proxy-user:proxy-secret@")
				}
				return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{"X-Request-Id": {requestID}}, Body: io.NopCloser(bodyReader)}, nil
			}}
			svc := excelImageServiceFixture(tr, account)
			svc.cfg.Gateway.LogUpstreamErrorBody = tc.enabled
			svc.cfg.Gateway.LogUpstreamErrorBodyMaxBytes = tc.limit
			if tc.nilConfig {
				svc.cfg = nil
			}
			parent := svc.accountRepo.(*excelTestRepo).parent
			parent.Credentials["auth_mode"] = OpenAIAuthModeAgentIdentity
			parent.Credentials["agent_runtime_id"] = key.runtimeID
			parent.Credentials["agent_private_key"] = privateKey
			parent.Credentials["task_id"] = key.taskID
			c, _ := excelTestContext("")
			task := excelImageTaskFixture()
			result, err := svc.forwardExcelImages(c.Request.Context(), c, account, task, "")
			require.Nil(t, result)
			var upstreamErr *OpenAIImagesUpstreamError
			require.ErrorAs(t, err, &upstreamErr)
			require.Equal(t, http.StatusForbidden, upstreamErr.StatusCode)
			require.Equal(t, "invalid_request_error", upstreamErr.ErrorType)
			require.Equal(t, code, upstreamErr.Code)
			require.Equal(t, message, upstreamErr.Message)
			require.Equal(t, "api_key", upstreamErr.Param)
			require.Equal(t, requestID, upstreamErr.UpstreamRequestID)
			require.Equal(t, 1, tr.calls)
			if tc.readTruncated {
				readLimit := openAIUpstreamErrorBodyReadLimitForConfig(svc.cfg)
				require.Greater(t, int64(len(body)), readLimit)
				require.True(t, json.Valid([]byte(body)))
				require.False(t, json.Valid([]byte(body[:readLimit])))
				require.Equal(t, len(body)-int(readLimit), bodyReader.Len())
			}
			var failover *UpstreamFailoverError
			require.False(t, errors.As(err, &failover))
			wantDetail := ""
			if tc.wantLimit > 0 {
				if tc.readTruncated {
					wantDetail = unsafeBodyDetail
				} else {
					wantDetail = strings.TrimSpace(safeBody[:min(len(safeBody), tc.wantLimit)])
				}
			}
			require.Equal(t, http.StatusForbidden, c.GetInt(OpsUpstreamStatusCodeKey))
			require.Equal(t, message, c.GetString(OpsUpstreamErrorMessageKey))
			require.Equal(t, wantDetail, c.GetString(OpsUpstreamErrorDetailKey))
			value, exists := c.Get(OpsUpstreamErrorsKey)
			require.True(t, exists)
			events := value.([]*OpsUpstreamErrorEvent)
			require.Len(t, events, 1)
			event := events[0]
			require.Equal(t, "http_error", event.Kind)
			require.Equal(t, http.StatusForbidden, event.UpstreamStatusCode)
			require.Equal(t, requestID, event.UpstreamRequestID)
			require.Equal(t, message, event.Message)
			require.Equal(t, wantDetail, event.Detail)
			require.Equal(t, account.ID, event.AccountID)
			require.Equal(t, account.Name, event.AccountName)
			require.Equal(t, account.Platform, event.Platform)
			if tc.direct {
				require.Nil(t, event.ProxyID)
				require.Equal(t, opsProxyNameDirect, event.ProxyName)
			} else {
				require.Equal(t, account.ProxyID, event.ProxyID)
				require.Equal(t, account.Proxy.Name, event.ProxyName)
			}
			require.Empty(t, event.UpstreamURL)
			require.NotContains(t, event.Detail, task.Prompt)
			if tc.wantLimit > 0 {
				require.LessOrEqual(t, len(event.Detail), tc.wantLimit)
				require.NotEqual(t, "{}", event.Detail)
				if tc.readTruncated {
					require.Equal(t, unsafeBodyDetail, event.Detail)
				} else {
					require.Contains(t, event.Detail, code)
					require.Contains(t, event.Detail, "ordinary diagnostic")
					if len(safeBody) <= tc.wantLimit {
						require.JSONEq(t, safeBody, event.Detail)
					}
				}
			}
			queuedDetail, _ := SanitizeOpsErrorBodyForQueue(event.Detail)
			storedDetail, _ := sanitizeErrorBodyForStorage(event.Detail, opsMaxStoredErrorBodyBytes)
			require.Equal(t, event.Detail, queuedDetail)
			require.Equal(t, event.Detail, storedDetail)
			entry := &OpsInsertErrorLogInput{UpstreamErrors: events}
			require.NoError(t, SanitizeOpsUpstreamErrorsForQueue(entry))
			require.NotNil(t, entry.UpstreamErrorsJSON)
			storedEvents, err := ParseOpsUpstreamErrors(*entry.UpstreamErrorsJSON)
			require.NoError(t, err)
			require.Len(t, storedEvents, 1)
			require.Equal(t, event.Detail, storedEvents[0].Detail)
			for _, secret := range []string{proxyPassword, responseToken, key.runtimeID, "parent-token", "echoed-assertion", "proxy-secret"} {
				require.NotContains(t, event.Detail, secret)
				require.NotContains(t, queuedDetail, secret)
				require.NotContains(t, storedDetail, secret)
				require.NotContains(t, *entry.UpstreamErrorsJSON, secret)
			}
		})
	}
}

func TestExcelImageMissingPriceAndWrongProtocolSpendNothing(t *testing.T) {
	tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		t.Fatal("unexpected upstream request")
		return nil, nil
	}}
	svc := excelImageServiceFixture(tr)
	svc.billingService = &BillingService{}
	c, _ := excelTestContext("")
	task := excelImageTaskFixture()
	account := excelImageAccountFixture()
	_, err := svc.forwardExcelImages(c.Request.Context(), c, account, task, "")
	require.ErrorContains(t, err, "pricing")
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolBackend, OpenAIImageProtocolResponses, OpenAIImageProtocolFireFly} {
		_, err = svc.forwardOpenAIImageByRouteUpstream(c.Request.Context(), c, account, task, protocol, "")
		require.Error(t, err)
	}
	_, err = svc.ForwardOpenAIImageToResponses(c.Request.Context(), c, account, task, "")
	require.Error(t, err)
	_, err = svc.ForwardOpenAIImageToBackend(c.Request.Context(), account, task, "")
	require.Error(t, err)
	require.False(t, canUseOpenAICodexImages(task, account))
	require.Zero(t, tr.calls)
}

func TestExcelImageCountPricingAndMissingUsage(t *testing.T) {
	tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture("")))}, nil
	}}
	svc := excelImageServiceFixture(tr)
	groupID := int64(10)
	key := &APIKey{GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI}}
	svc.resolver = newChannelPricingResolverForTest(t, groupID, PlatformOpenAI, "gpt-image-2", ChannelModelPricing{BillingMode: BillingModeImage, PerRequestPrice: floatPtr(0.03)})
	c, _ := excelTestContext("")
	c.Set("api_key", key)
	result, err := svc.forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), excelImageTaskFixture(), "")
	require.NoError(t, err)
	require.False(t, result.ResponsesFinalUsageCaptured)
	applyOpenAIImageTokenUsageFallback(excelImageTaskFixture(), result)
	require.Equal(t, OpenAIUsage{}, result.Usage)
	require.Equal(t, 1, result.ImageCount)
}

func TestExcelImageDownstreamWriteFailureRetainsBillableResult(t *testing.T) {
	tr := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":10,"output_tokens":20}`)))}, nil
	}}
	svc := excelImageServiceFixture(tr)
	writer := &excelFailingHTTPWriter{ResponseRecorder: httptest.NewRecorder()}
	c, _ := gin.CreateTestContext(writer)
	c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
	task := excelImageTaskFixture()
	account := excelImageAccountFixture()
	plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
	require.NoError(t, err)
	result, err := svc.ForwardOpenAIImageByRoute(c.Request.Context(), c, account, task, plan, "")
	require.Error(t, err)
	require.NotNil(t, result)
	require.True(t, result.ClientDisconnected)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, 10, result.Usage.InputTokens)
	require.Equal(t, 20, result.Usage.OutputTokens)
	require.Equal(t, 1, tr.calls)
}

func TestExcelImageAdmissionImageToolModes(t *testing.T) {
	intent := WithOpenAIImageGenerationIntent(context.Background())
	invalidTask := excelImageTaskFixture()
	invalidTask.HasMask = true
	disabledModelTask := excelImageTaskFixture()
	disabledModelTask.Model, disabledModelTask.RequestModel = "gpt-image-2.5", "gpt-image-2.5"
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want bool
	}{
		{"no_tool", context.Background(), true},
		{"optional_tool", WithOpenAIImageGenerationToolMode(intent, OpenAIImageGenerationToolOptional), true},
		{"forced_tool", WithOpenAIImageGenerationToolMode(intent, OpenAIImageGenerationToolForced), false},
		{"forced_tool_image_task", WithOpenAIForcedImageToolTask(WithOpenAIImageGenerationToolMode(intent, OpenAIImageGenerationToolForced), excelImageTaskFixture()), true},
		{"forced_tool_invalid_task", WithOpenAIForcedImageToolTask(WithOpenAIImageGenerationToolMode(intent, OpenAIImageGenerationToolForced), invalidTask), false},
		{"forced_tool_disabled_image_model", WithOpenAIForcedImageToolTask(WithOpenAIImageGenerationToolMode(intent, OpenAIImageGenerationToolForced), disabledModelTask), false},
		{"optional_tool_ignores_task", WithOpenAIForcedImageToolTask(WithOpenAIImageGenerationToolMode(intent, OpenAIImageGenerationToolOptional), invalidTask), true},
		{"intent_without_tool_mode", intent, false},
		{"image_model_task", WithExcelImageAdmissionTask(intent, excelImageTaskFixture()), true},
		{"image_model_invalid_task", WithExcelImageAdmissionTask(intent, invalidTask), false},
		{"images_endpoint", WithOpenAIImagesEndpoint(intent), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, excelImageAdmissionCompatible(tc.ctx, excelImageAccountFixture()))
			require.True(t, excelImageAdmissionCompatible(tc.ctx, &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}))
		})
	}
}

func TestClassifyAndStripOptionalImageGenerationTool(t *testing.T) {
	for _, tc := range []struct {
		name  string
		model string
		body  string
		mode  OpenAIImageGenerationToolMode
		strip bool
	}{
		{"no_tool", "gpt-5.6-sol", `{"model":"gpt-5.6-sol","tools":[{"type":"function","name":"f"}]}`, OpenAIImageGenerationToolNone, false},
		{"optional", "gpt-5.6-sol", `{"model":"gpt-5.6-sol","tools":[{"type":"function","name":"f"},{"type":"image_generation"}]}`, OpenAIImageGenerationToolOptional, true},
		{"auto_choice", "gpt-5.6-sol", `{"model":"gpt-5.6-sol","tools":[{"type":"image_generation"}],"tool_choice":"auto"}`, OpenAIImageGenerationToolOptional, true},
		{"forced", "gpt-5.6-sol", `{"model":"gpt-5.6-sol","tools":[{"type":"image_generation"}],"tool_choice":{"type":"image_generation"}}`, OpenAIImageGenerationToolForced, false},
		{"image_model", "gpt-image-2", `{"model":"gpt-image-2","tools":[{"type":"image_generation"}]}`, OpenAIImageGenerationToolNone, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.body)
			require.Equal(t, tc.mode, ClassifyOpenAIImageGenerationTool(tc.model, body))
			stripped := stripOptionalOpenAIImageGenerationTools(body)
			require.Equal(t, tc.body, string(body), "caller body is preserved for failover")
			require.Equal(t, tc.strip, string(stripped) != tc.body)
			if tc.strip {
				require.NotContains(t, string(stripped), "image_generation")
				require.Equal(t, gjson.Get(tc.body, "model").String(), gjson.GetBytes(stripped, "model").String())
			}
		})
	}
}

func TestBuildOpenAIForcedImageToolTask(t *testing.T) {
	const ref = "data:image/png;base64,iVBORw0KGgo="
	for _, tc := range []struct {
		name       string
		downstream OpenAIImageProtocol
		body       string
		model      string
		prompt     string
		size       string
		refs       int
		stream     bool
	}{
		{"responses_default_model", OpenAIImageProtocolResponses, `{"model":"gpt-6-luna","input":"draw a cat","tools":[{"type":"image_generation","size":"1024x1536"}],"tool_choice":{"type":"image_generation"}}`, "gpt-image-2", "draw a cat", "1024x1536", 0, false},
		{"responses_tool_model_last_user", OpenAIImageProtocolResponses, `{"model":"gpt-6-luna","stream":true,"input":[{"role":"user","content":"old"},{"role":"assistant","content":"ok"},{"role":"user","content":[{"type":"input_text","text":"draw a dog"},{"type":"input_image","image_url":"` + ref + `"}]}],"tools":[{"type":"image_generation","model":"gpt-image-2.5"}],"tool_choice":{"type":"image_generation"}}`, "gpt-image-2.5", "draw a dog", "", 1, true},
		{"chat_default_model_last_user", OpenAIImageProtocolChatCompletions, `{"model":"gpt-6-luna","messages":[{"role":"system","content":"be nice"},{"role":"user","content":"old"},{"role":"user","content":[{"type":"text","text":"draw a dog"},{"type":"image_url","image_url":{"url":"` + ref + `"}}]}],"tools":[{"type":"image_generation","size":"1536x1024"}],"tool_choice":{"type":"image_generation"}}`, "gpt-image-2", "draw a dog", "1536x1024", 1, false},
		{"chat_tool_model", OpenAIImageProtocolChatCompletions, `{"model":"gpt-6-luna","stream":true,"messages":[{"role":"user","content":"draw a cat"}],"tools":[{"type":"image_generation","model":"gpt-image-2.5"}],"tool_choice":{"type":"image_generation"}}`, "gpt-image-2.5", "draw a cat", "", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, err := BuildOpenAIForcedImageToolTask(tc.downstream, []byte(tc.body))
			require.NoError(t, err)
			require.Equal(t, tc.downstream, task.Downstream)
			require.Equal(t, tc.model, task.Model)
			require.Equal(t, tc.prompt, task.Prompt)
			require.Equal(t, tc.size, task.Size)
			require.Equal(t, tc.stream, task.Stream)
			require.Equal(t, tc.refs, len(task.InputImageURLs)+len(task.referenceInputs)-min(len(task.InputImageURLs), len(task.referenceInputs)))
		})
	}
	_, err := BuildOpenAIForcedImageToolTask(OpenAIImageProtocolChatCompletions, []byte(`{"model":"gpt-6-luna","messages":[{"role":"system","content":"x"}]}`))
	require.Error(t, err)
}
