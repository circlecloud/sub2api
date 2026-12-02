//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestSeedreamResponsesRouteContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const model = "doubao-seedream-5-0-flash-260915"
	require.True(t, IsOpenAIImageGenerationModel(model))
	require.True(t, isSeedreamImageModel(model))
	encoded := base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))
	for _, quality := range []string{"", "auto"} {
		t.Run("quality="+quality, func(t *testing.T) {
			qualityField := ""
			if quality != "" {
				qualityField = fmt.Sprintf(`,"quality":%q`, quality)
			}
			body := []byte(fmt.Sprintf(`{"model":%q,"n":1%s,"input":[{"role":"user","content":[{"type":"input_text","text":"保持主体，仅将背景改为浅蓝色"},{"type":"input_image","image_url":"data:image/png;base64,%s"}]}]}`, model, qualityField, encoded))
			task, err := ParseOpenAIResponsesImageTask(body)
			require.NoError(t, err)
			require.Equal(t, openAIImagesEditsEndpoint, task.Endpoint)
			upstream := &accountTestImageModeUpstream{responses: []*http.Response{
				accountTestImageModeResponse("application/json", `{"data":[{"url":"https://example.invalid/generated.png"}]}`),
				accountTestImageModeResponse("image/png", string(testFireFlyPNGBytes(t))),
			}}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
			result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageByRoute(context.Background(), c, seedreamTestAccount(), task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}, "")
			require.NoError(t, err)
			require.Equal(t, 1, result.ImageCount)
			require.Equal(t, 1, result.ImageInputCount)
			require.Len(t, upstream.requests, 2)
			require.Equal(t, "application/json", upstream.requests[0].Header.Get("Content-Type"))
			require.False(t, gjson.GetBytes(upstream.bodies[0], "size").Exists())
			require.Equal(t, "https://ark.cn-beijing.volces.com/api/v3/images/generations", upstream.requests[0].URL.String())
			require.Equal(t, model, gjson.GetBytes(upstream.bodies[0], "model").String())
			require.False(t, gjson.GetBytes(upstream.bodies[0], "quality").Exists())
			require.True(t, strings.HasPrefix(gjson.GetBytes(upstream.bodies[0], "image").String(), "data:image/png;base64,"))
			require.Contains(t, recorder.Body.String(), encoded)
		})
	}
}

// seedreamProgressUpstream blocks at the transport boundary so assertions never
// race with the progress writer while proving events precede HTTP completion.
type seedreamProgressUpstream struct {
	accountTestImageModeUpstream
	before func(*http.Request)
}

func (u *seedreamProgressUpstream) Do(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
	if u.before != nil {
		u.before(req)
	}
	return u.accountTestImageModeUpstream.Do(req, proxy, id, concurrency)
}

type seedreamHeartbeatWriter struct {
	gin.ResponseWriter
	heartbeat chan struct{}
}

func (w *seedreamHeartbeatWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	if string(data) == ":\n\n" {
		select {
		case w.heartbeat <- struct{}{}:
		default:
		}
	}
	return n, err
}

func TestSeedreamResultDownloadEventOrder(t *testing.T) {
	testSeedreamResultDownload(t, false)
}

func testSeedreamResultDownload(t *testing.T, waitForHeartbeat bool) {
	t.Helper()
	for _, tc := range []struct {
		name    string
		account *Account
	}{
		{name: "seedream", account: seedreamTestAccount()},
		{name: "apikey", account: testOpenAIImageImagesAPIKeyAccount(nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			heartbeats := make(chan struct{}, 1)
			c.Writer = &seedreamHeartbeatWriter{ResponseWriter: c.Writer, heartbeat: heartbeats}
			writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
			writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
			ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
			upstream := &seedreamProgressUpstream{accountTestImageModeUpstream: accountTestImageModeUpstream{responses: []*http.Response{
				accountTestImageModeResponse("application/json", `{"data":[{"url":"https://example.com/result.png"}]}`),
				accountTestImageModeResponse("image/png", string(testFireFlyPNGBytes(t))),
			}}, before: func(req *http.Request) {
				if req.Method == http.MethodGet && waitForHeartbeat {
					select {
					case <-heartbeats:
					case <-time.After(8 * time.Second):
						t.Error("keepalive stopped before result download")
					}
				}
			}}
			cfg := &config.Config{}
			cfg.Gateway.ImageStreamKeepaliveInterval = 5
			result, err := (&OpenAIGatewayService{httpUpstream: upstream, cfg: cfg}).ForwardOpenAIImageByRoute(ctx, c, tc.account, &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", Stream: true, Downstream: OpenAIImageProtocolResponses}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}, "")
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, 1, result.ImageCount)
			require.Len(t, upstream.requests, 2)
			require.Equal(t, http.MethodGet, upstream.requests[1].Method)
			require.Equal(t, "https://example.com/result.png", upstream.requests[1].URL.String())
			body := recorder.Body.String()
			require.Contains(t, body, base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t)))
			require.Contains(t, body, "event: response.created\n")
			require.Contains(t, body, "event: response.completed\n")
			require.Less(t, strings.Index(body, "event: response.created\n"), strings.Index(body, "event: response.completed\n"))
			if waitForHeartbeat {
				require.Contains(t, body, ":\n\n")
				require.Less(t, strings.LastIndex(body, ":\n\n"), strings.Index(body, "event: response.completed\n"))
			}
		})
	}
}

func TestSeedreamProgressWriterReusedAcrossFailover(t *testing.T) {
	for _, transportFailure := range []bool{false, true} {
		t.Run(fmt.Sprint(transportFailure), func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
			writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
			ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
			upstream := &httpUpstreamRecorder{resp: accountTestImageModeResponse("application/json", `{"data":[]}`)}
			if transportFailure {
				upstream.err = fmt.Errorf("mock dial failure")
			}
			svc := &OpenAIGatewayService{httpUpstream: upstream}
			task := &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", Stream: true, Downstream: OpenAIImageProtocolResponses}
			plan := OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}
			result, err := svc.ForwardOpenAIImageByRoute(ctx, c, seedreamTestAccount(), task, plan, "")
			require.Nil(t, result)
			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover)
			require.True(t, failover.SafeToFailoverAfterWrite)
			upstream.err = nil
			upstream.resp = accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`)
			_, err = svc.ForwardOpenAIImageByRoute(ctx, c, seedreamTestAccount(), task, plan, "")
			require.NoError(t, err)
			require.Equal(t, 1, strings.Count(recorder.Body.String(), "event: response.created\n"))
			require.Equal(t, 1, strings.Count(recorder.Body.String(), "event: response.completed\n"))
		})
	}
}

func TestSeedreamCreatedWhileUpstreamBlocked(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
	ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
	entered := make(chan string, 1)
	release := make(chan struct{})
	upstream := &seedreamProgressUpstream{accountTestImageModeUpstream: accountTestImageModeUpstream{responses: []*http.Response{
		accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`),
	}}, before: func(*http.Request) {
		entered <- recorder.Body.String()
		<-release
	}}
	done := make(chan error, 1)
	go func() {
		_, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageByRoute(ctx, c, seedreamTestAccount(), &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", Stream: true, Downstream: OpenAIImageProtocolResponses}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}, "")
		done <- err
	}()
	defer close(release)
	select {
	case body := <-entered:
		require.Equal(t, 1, strings.Count(body, "event: response.created\n"))
		require.Contains(t, body, "正在请求上游")
		require.NotContains(t, body, "event: response.completed\n")
	case <-time.After(5 * time.Second):
		t.Fatal("upstream transport was not entered")
	}
	// Release via a value; the deferred close also unblocks on assertion failure.
	release <- struct{}{}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("generation did not finish")
	}
}

type seedreamFailingProgressWriter struct {
	gin.ResponseWriter
	fail   bool
	failOn string
	cancel context.CancelFunc
}

func (w *seedreamFailingProgressWriter) Write(data []byte) (int, error) {
	if w.fail || (w.failOn != "" && strings.Contains(string(data), w.failOn)) {
		return 0, io.ErrClosedPipe
	}
	if w.cancel != nil {
		w.cancel()
	}
	return w.ResponseWriter.Write(data)
}

func TestExcelProgressFailurePreservesGeneration(t *testing.T) {
	for _, phase := range []string{"request", "waiting", "response"} {
		t.Run(phase, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			message := "正在请求上游"
			if phase == "response" {
				message = "正在读取响应"
			} else if phase == "waiting" {
				message = "正在等待响应"
			}
			c.Writer = &seedreamFailingProgressWriter{ResponseWriter: c.Writer, failOn: message}
			writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
			writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
			ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
			body := &imageProgressBoundaryBody{Reader: strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":12}`))}
			upstream := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				if phase == "waiting" {
					trace := httptrace.ContextClientTrace(req.Context())
					require.NotNil(t, trace)
					require.NotNil(t, trace.WroteRequest)
					trace.WroteRequest(httptrace.WroteRequestInfo{})
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: body}, nil
			}}
			task := excelImageTaskFixture()
			task.Downstream, task.Stream = OpenAIImageProtocolResponses, true
			result, err := excelImageServiceFixture(upstream).forwardExcelImages(ctx, c, excelImageAccountFixture(), task, "")
			require.ErrorIs(t, err, io.ErrClosedPipe)
			if phase == "request" {
				require.Zero(t, upstream.calls)
				require.Nil(t, result)
			} else {
				require.Equal(t, 1, upstream.calls)
				require.NotNil(t, result)
				require.Equal(t, 12, result.Usage.OutputTokens)
				require.Equal(t, 1, result.ImageCount)
				require.True(t, result.ClientDisconnected)
				require.True(t, body.closed)
			}
		})
	}
}

func TestSeedreamProgressFailurePreservesGeneration(t *testing.T) {
	for _, phase := range []string{"before submit", "cancel before submit", "after generation", "before download", "download progress"} {
		t.Run(phase, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			broken := &seedreamFailingProgressWriter{ResponseWriter: c.Writer, fail: phase == "before submit"}
			if phase == "cancel before submit" {
				broken.cancel = cancel
			}
			if phase == "download progress" {
				broken.failOn = "下载第"
			}
			c.Writer = broken
			writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
			ctx = WithOpenAIResponsesImageProgressWriter(ctx, writer)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
			response := accountTestImageModeResponse("application/json", `{"data":[{"url":"https://example.com/result.png"}],"usage":{"output_tokens":12}}`)
			if phase == "before download" {
				response.Body = &seedreamProgressReadCloser{Reader: response.Body, onEOF: func() { cancel() }}
			}
			upstream := &seedreamProgressUpstream{accountTestImageModeUpstream: accountTestImageModeUpstream{responses: []*http.Response{response}}, before: func(*http.Request) {
				if phase == "after generation" {
					broken.fail = true
				}
			}}
			result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageByRoute(ctx, c, seedreamTestAccount(), &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", Stream: true, Downstream: OpenAIImageProtocolResponses}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}, "")
			require.Error(t, err)
			var failover *UpstreamFailoverError
			require.NotErrorAs(t, err, &failover)
			if strings.Contains(phase, "submit") {
				require.Empty(t, upstream.requests)
				require.Nil(t, result)
			} else {
				require.Len(t, upstream.requests, 1)
				require.NotNil(t, result)
				require.Equal(t, 12, result.Usage.OutputTokens)
				require.Equal(t, 1, result.ImageCount)
			}
			require.NotContains(t, recorder.Body.String(), "event: response.completed\n")
		})
	}
}

type seedreamProgressReadCloser struct {
	io.Reader
	onEOF func()
}

func (r *seedreamProgressReadCloser) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == io.EOF {
		r.onEOF()
	}
	return n, err
}

func (r *seedreamProgressReadCloser) Close() error { return nil }

func TestSeedreamStreamingProgressBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, format            string
		inline, downloadFailure bool
	}{
		{name: "remote"},
		{name: "inline", inline: true},
		{name: "explicit url", format: "url"},
		{name: "download failure", downloadFailure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
			writer.reasoningTokenCounter = func(string, string) (int, error) { return 7, nil }
			ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
			image := `{"url":"https://example.com/result.png"}`
			if tc.inline {
				image = fmt.Sprintf(`{"b64_json":%q}`, base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t)))
			}
			download := accountTestImageModeResponse("image/png", string(testFireFlyPNGBytes(t)))
			if tc.downloadFailure {
				download.StatusCode = http.StatusBadGateway
			}
			upstream := &seedreamProgressUpstream{accountTestImageModeUpstream: accountTestImageModeUpstream{responses: []*http.Response{
				accountTestImageModeResponse("application/json", `{"data":[`+image+`],"usage":{"output_tokens":12}}`), download,
			}}}
			upstream.before = func(req *http.Request) {
				body := recorder.Body.String()
				require.Equal(t, 1, strings.Count(body, "event: response.created\n"))
				require.NotContains(t, body, "event: response.completed\n")
				if req.Method == http.MethodPost {
					require.Contains(t, body, "构建生成请求")
					require.Contains(t, body, "正在请求上游")
					require.NotContains(t, body, "下载第 1 张结果图")
				} else {
					require.Contains(t, body, "正在读取响应")
					require.Contains(t, body, "下载第 1 张结果图")
				}
			}
			task := &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", Stream: true, ResponseFormat: tc.format, Downstream: OpenAIImageProtocolResponses}
			result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageByRoute(ctx, c, seedreamTestAccount(), task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}, "")
			require.NotNil(t, result)
			require.Equal(t, 1, result.ImageCount)
			body := recorder.Body.String()
			require.Equal(t, 1, strings.Count(body, "event: response.created\n"))
			if tc.inline || tc.format == "url" {
				require.Len(t, upstream.requests, 1)
				require.NotContains(t, body, "下载第")
			} else {
				require.Len(t, upstream.requests, 2)
			}
			if tc.downloadFailure {
				require.Error(t, err)
				require.Equal(t, 12, result.Usage.OutputTokens)
				var failover *UpstreamFailoverError
				require.NotErrorAs(t, err, &failover)
				require.NotContains(t, body, "event: response.completed\n")
				return
			}
			require.NoError(t, err)
			require.Equal(t, 19, result.Usage.OutputTokens)
			require.Equal(t, 1, strings.Count(body, "event: response.completed\n"))
			for _, line := range strings.Split(body, "\n") {
				if strings.HasPrefix(line, "data: ") {
					payload := strings.TrimPrefix(line, "data: ")
					if id := gjson.Get(payload, "response.id").String(); id != "" {
						require.Equal(t, writer.ResponseID(), id)
					}
				}
			}
		})
	}
}

func TestImagesResponsesProgressFailover(t *testing.T) {
	for _, account := range []*Account{seedreamTestAccount(), testOpenAIImageImagesAPIKeyAccount(nil)} {
		for _, failure := range []string{"transport", "empty", "429"} {
			t.Run(fmt.Sprintf("seedream=%t/%s", account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedream), failure), func(t *testing.T) {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
				writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
				ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
				upstream := &httpUpstreamRecorder{resp: accountTestImageModeResponse("application/json", `{"data":[]}`)}
				if failure == "transport" {
					upstream.err = fmt.Errorf("mock dial failure")
				} else if failure == "429" {
					upstream.resp.StatusCode = http.StatusTooManyRequests
				}
				svc := &OpenAIGatewayService{httpUpstream: upstream}
				task := &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", Stream: true, Downstream: OpenAIImageProtocolResponses}
				plan := OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}
				result, err := svc.ForwardOpenAIImageByRoute(ctx, c, account, task, plan, "")
				require.Nil(t, result)
				var failover *UpstreamFailoverError
				require.ErrorAs(t, err, &failover)
				require.True(t, failover.SafeToFailoverAfterWrite)
				require.False(t, writer.HasSemanticOutput())
				require.Contains(t, recorder.Body.String(), "失败：")
				require.NotContains(t, recorder.Body.String(), "图片生成成功")
				upstream.err = nil
				upstream.resp = accountTestImageModeResponse("application/json", `{"data":[{"b64_json":"aGVsbG8="}]}`)
				_, err = svc.ForwardOpenAIImageByRoute(ctx, c, account, task, plan, "")
				require.NoError(t, err)
				deltas := ""
				for _, event := range parseOpenAIImageTestSSEEvents(recorder.Body.String()) {
					if event.Name == "response.reasoning_summary_text.delta" {
						deltas += gjson.Get(event.Data, "delta").String()
					}
					if id := gjson.Get(event.Data, "response.id").String(); id != "" {
						require.Equal(t, writer.ResponseID(), id)
					}
				}
				require.Equal(t, 1, strings.Count(deltas, "构建生成请求"))
				require.Equal(t, 2, strings.Count(deltas, "正在请求上游"))
				require.Equal(t, 1, strings.Count(recorder.Body.String(), "event: response.created\n"))
				require.Equal(t, 1, strings.Count(recorder.Body.String(), "event: response.completed\n"))
			})
		}
	}
}

func TestImagesResponsesProgressOutputPaths(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))
	for _, account := range []*Account{seedreamTestAccount(), testOpenAIImageImagesAPIKeyAccount(nil)} {
		for _, stream := range []bool{false, true} {
			for _, tc := range []struct {
				name, data, format string
				downloads          []int
				imageCount         int
				downloadFailure    bool
			}{
				{name: "base64", data: `{"b64_json":"` + encoded + `"}`, imageCount: 1},
				{name: "data URL", data: `{"url":"data:image/png;base64,` + encoded + `"}`, imageCount: 1},
				{name: "remote URL", data: `{"url":"https://example.com/result.png"}`, downloads: []int{1}, imageCount: 1},
				{name: "explicit URL", data: `{"url":"https://example.com/result.png"}`, format: "url", imageCount: 1},
				{name: "download failure", data: `{"url":"https://example.com/result.png"}`, downloads: []int{1}, imageCount: 1, downloadFailure: true},
				{name: "mixed", data: `{"b64_json":"` + encoded + `"},{"url":"https://example.com/second.png"},{"url":"data:image/png;base64,` + encoded + `"},{"url":"https://example.com/fourth.png"}`, downloads: []int{2, 4}, imageCount: 4},
			} {
				t.Run(fmt.Sprintf("seedream=%t/stream=%t/%s", account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedream), stream, tc.name), func(t *testing.T) {
					recorder := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(recorder)
					writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
					writer.reasoningTokenCounter = func(_, text string) (int, error) { return len(text), nil }
					ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
					upstream := &seedreamProgressUpstream{accountTestImageModeUpstream: accountTestImageModeUpstream{responses: []*http.Response{
						accountTestImageModeResponse("application/json", `{"data":[`+tc.data+`],"usage":{"output_tokens":12}}`),
					}}}
					for range tc.downloads {
						response := accountTestImageModeResponse("image/png", string(testFireFlyPNGBytes(t)))
						if tc.downloadFailure {
							response.StatusCode = http.StatusBadGateway
						}
						upstream.responses = append(upstream.responses, response)
					}
					upstream.before = func(req *http.Request) {
						if req.Method == http.MethodPost {
							require.False(t, writer.HasSemanticOutput(), "preparation must preserve failover eligibility")
						}
					}
					task := &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", Stream: stream, ResponseFormat: tc.format, Downstream: OpenAIImageProtocolResponses}
					result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageByRoute(ctx, c, account, task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}, "")
					if tc.downloadFailure {
						require.Error(t, err)
						require.NotNil(t, result)
						require.Equal(t, 12, result.Usage.OutputTokens)
						require.Equal(t, 1, result.ImageCount)
						require.Len(t, upstream.requests, 2)
						var failover *UpstreamFailoverError
						require.NotErrorAs(t, err, &failover)
						require.NotContains(t, recorder.Body.String(), "图片生成成功")
						require.NotContains(t, recorder.Body.String(), "event: response.completed")
						if stream {
							deltas := ""
							for _, event := range parseOpenAIImageTestSSEEvents(recorder.Body.String()) {
								if event.Name == "response.reasoning_summary_text.delta" {
									deltas += gjson.Get(event.Data, "delta").String()
								}
							}
							require.Regexp(t, `下载第 1 张结果图 失败：.+ 耗时: [0-9]+ms\n`, deltas)
						}
						return
					}
					require.NoError(t, err)
					require.Equal(t, tc.imageCount, result.ImageCount)
					require.Len(t, upstream.requests, 1+len(tc.downloads))
					body := recorder.Body.String()
					if !stream {
						require.True(t, gjson.Valid(body))
						require.False(t, gjson.Get(body, `output.#(type=="reasoning")`).Exists())
						require.NotContains(t, body, "event:")
						require.Equal(t, 12, result.Usage.OutputTokens)
						return
					}
					var deltas string
					var downloads []int
					added := map[int64]string{}
					for _, event := range parseOpenAIImageTestSSEEvents(body) {
						switch event.Name {
						case "response.reasoning_summary_text.delta":
							delta := gjson.Get(event.Data, "delta").String()
							deltas += delta
							if start := strings.Index(delta, "下载第 "); start >= 0 {
								var n int
								_, err := fmt.Sscanf(delta[start:], "下载第 %d 张结果图", &n)
								require.NoError(t, err)
								downloads = append(downloads, n)
							}
						case "response.output_item.added":
							index := gjson.Get(event.Data, "output_index").Int()
							require.NotContains(t, added, index)
							added[index] = gjson.Get(event.Data, "item.id").String()
						case "response.output_item.done":
							require.Equal(t, added[gjson.Get(event.Data, "output_index").Int()], gjson.Get(event.Data, "item.id").String())
						}
					}
					require.Equal(t, tc.downloads, downloads)
					lines := strings.Split(strings.TrimSuffix(deltas, "\n"), "\n")
					require.Len(t, lines, 4+len(tc.downloads))
					for _, line := range lines[:len(lines)-1] {
						if strings.HasPrefix(line, "正在请求上游") {
							require.Equal(t, "正在请求上游…（传输计时不可用）", line)
						} else {
							require.Regexp(t, `^.+ 耗时: [0-9]+ms$`, line)
						}
					}
					require.Regexp(t, `^图片生成成功 耗时 [0-9]+ms$`, lines[len(lines)-1])
					require.NotContains(t, deltas, "图片处理进度")
					require.Len(t, added, tc.imageCount+1)
					require.Equal(t, 12+len(deltas), result.Usage.OutputTokens)
					require.Equal(t, len(deltas), result.Usage.ThinkingTokens)
					require.Equal(t, 1, strings.Count(deltas, "构建生成请求"))
					require.Equal(t, 1, strings.Count(deltas, "正在请求上游"))
					require.Equal(t, 1, strings.Count(deltas, "正在读取响应"))
					require.Less(t, strings.Index(deltas, "构建生成请求"), strings.Index(deltas, "正在请求上游"))
					require.Less(t, strings.Index(deltas, "正在请求上游"), strings.Index(deltas, "正在读取响应"))
					require.Equal(t, 1, strings.Count(body, "event: response.created\n"))
					require.Equal(t, 1, strings.Count(body, "event: response.completed\n"))
					require.Equal(t, 1, strings.Count(body, "data: [DONE]"))
					require.NoError(t, writer.EmitImageProgressDelta("late progress", true))
					require.Equal(t, body, recorder.Body.String())
				})
			}
		}
	}
}

func seedreamTestAccount() *Account {
	return &Account{ID: 9301, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Credentials: map[string]any{"api_key": "test-ark-key", openAIEndpointCapabilitiesCredentialKey: []string{"seedream"}}}
}

func TestSeedreamResponsesURLMaterialization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	png := testFireFlyPNGBytes(t)
	encoded := base64.StdEncoding.EncodeToString(png)
	for _, tc := range []struct {
		name, format, image, download, wantError string
		downstream                               OpenAIImageProtocol
		status, calls                            int
		ordinary                                 bool
	}{
		{name: "default", calls: 2},
		{name: "base64", format: "b64_json", calls: 2},
		{name: "already inline", image: fmt.Sprintf(`{"url":"https://example.com/image.png","b64_json":%q}`, encoded), calls: 1},
		{name: "images url", downstream: OpenAIImageProtocolImages, format: "url", calls: 1},
		{name: "images default", downstream: OpenAIImageProtocolImages, wantError: "missing base64 payload", calls: 1},
		{name: "explicit url", format: "url", calls: 1},
		{name: "download status", status: 502, wantError: "unexpected status 502", calls: 2},
		{name: "non image", download: "<html>error</html>", wantError: "not an allowed image", calls: 2},
		{name: "private host", image: `{"url":"https://127.0.0.1/image.png"}`, wantError: "not allowed", calls: 1},
		{name: "ordinary default", ordinary: true, calls: 2},
		{name: "ordinary base64", ordinary: true, format: "b64_json", calls: 2},
		{name: "ordinary explicit url", ordinary: true, format: "url", calls: 1},
		{name: "ordinary already inline", ordinary: true, image: fmt.Sprintf(`{"url":"https://example.com/image.png","b64_json":%q}`, encoded), calls: 1},
		{name: "ordinary data URL", ordinary: true, image: fmt.Sprintf(`{"url":"data:image/png;base64,%s"}`, encoded), calls: 1},
		{name: "ordinary mixed images", ordinary: true, image: fmt.Sprintf(`{"url":"https://example.com/image.png"},{"b64_json":%q},{"url":"data:image/png;base64,%s"}`, encoded, encoded), calls: 2},
		{name: "ordinary download status", ordinary: true, status: 502, wantError: "unexpected status 502", calls: 2},
		{name: "ordinary non image", ordinary: true, download: "<html>error</html>", wantError: "not an allowed image", calls: 2},
		{name: "ordinary private host", ordinary: true, image: `{"url":"https://127.0.0.1/image.png"}`, wantError: "not allowed", calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, stream := range []bool{false, true} {
				// Images JSON preserves URL artifacts; Images SSE requires inline data.
				if stream && tc.downstream == OpenAIImageProtocolImages {
					continue
				}
				image := tc.image
				if image == "" {
					image = `{"url":"https://example.com/image.png"}`
				}
				download := tc.download
				if download == "" {
					download = string(png)
				}
				response := accountTestImageModeResponse("image/png", download)
				if tc.status != 0 {
					response.StatusCode = tc.status
				}
				upstream := &accountTestImageModeUpstream{responses: []*http.Response{
					accountTestImageModeResponse("application/json", `{"data":[`+image+`],"usage":{"output_tokens":12}}`), response,
				}}
				account := seedreamTestAccount()
				if tc.ordinary {
					account.Credentials[openAIEndpointCapabilitiesCredentialKey] = []string{"images_generations"}
				}
				downstream := tc.downstream
				if downstream == "" {
					downstream = OpenAIImageProtocolResponses
				}
				task := &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, Downstream: downstream, Stream: stream, ResponseFormat: tc.format}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageByRoute(context.Background(), c, account, task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: downstream}, "")
				require.NotNil(t, result)
				require.Equal(t, len(gjson.Parse("["+image+"]").Array()), result.ImageCount)
				require.Equal(t, 12, result.Usage.OutputTokens)
				require.Len(t, upstream.requests, tc.calls)
				if tc.ordinary {
					// GPT Image models omit response_format from the upstream request.
					require.Equal(t, "gpt-image-2", gjson.GetBytes(upstream.bodies[0], "model").String())
					require.False(t, gjson.GetBytes(upstream.bodies[0], "response_format").Exists())
				} else {
					wantFormat := tc.format
					if wantFormat == "" && downstream == OpenAIImageProtocolResponses {
						wantFormat = "b64_json"
					}
					require.Equal(t, wantFormat, gjson.GetBytes(upstream.bodies[0], "response_format").String())
				}
				require.False(t, gjson.GetBytes(upstream.bodies[0], "output_format").Exists())
				if tc.calls == 2 {
					require.Equal(t, http.MethodGet, upstream.requests[1].Method)
					require.Empty(t, upstream.requests[1].Header.Get("Authorization"))
					require.True(t, HTTPUpstreamPublicHostsOnly(upstream.requests[1].Context()))
					_, ok := upstream.requests[1].Context().Deadline()
					require.True(t, ok)
				}
				if tc.wantError != "" {
					require.ErrorContains(t, err, tc.wantError)
					var failover *UpstreamFailoverError
					require.NotErrorAs(t, err, &failover)
					require.Empty(t, recorder.Body.String())
					continue
				}
				require.NoError(t, err)
				if downstream == OpenAIImageProtocolResponses && tc.format != "url" {
					require.Contains(t, recorder.Body.String(), encoded)
					if stream {
						require.Equal(t, 1, strings.Count(recorder.Body.String(), "event: response.completed\n"))
					}
				} else {
					require.Contains(t, recorder.Body.String(), "https://example.com/image.png")
				}
			}
		})
	}
}

func TestSeedreamResponsesJPEGOutput(t *testing.T) {
	var jpg bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil))
	encoded := base64.StdEncoding.EncodeToString(jpg.Bytes())
	for _, outputFormat := range []string{"", "jpeg"} {
		for _, responseFormat := range []string{"", "url", "b64_json"} {
			for _, urlFallback := range []bool{false, true} {
				t.Run(fmt.Sprintf("output=%s/response=%s/fallback=%t", outputFormat, responseFormat, urlFallback), func(t *testing.T) {
					artifact := fmt.Sprintf(`{"b64_json":%q,"size":"2x2","output_format":"jpeg"}`, encoded)
					if urlFallback || responseFormat == "url" {
						artifact = `{"url":"https://example.com/generated.jpg","size":"2x2","output_format":"jpeg"}`
					}
					upstream := &accountTestImageModeUpstream{responses: []*http.Response{
						accountTestImageModeResponse("application/json", `{"data":[`+artifact+`],"usage":{"output_tokens":10}}`),
						accountTestImageModeResponse("image/jpeg", jpg.String()),
					}}
					task := &OpenAIImageTask{Model: "doubao-seedream-5-0-pro", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, Downstream: OpenAIImageProtocolResponses, ResponseFormat: responseFormat, OutputFormat: outputFormat}
					recorder := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(recorder)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
					result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageByRoute(context.Background(), c, seedreamTestAccount(), task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}, "")
					require.NoError(t, err)
					require.Equal(t, []string{"2x2"}, result.ImageOutputSizes)
					wantResponseFormat := responseFormat
					if wantResponseFormat == "" {
						wantResponseFormat = "b64_json"
					}
					require.Equal(t, wantResponseFormat, gjson.GetBytes(upstream.bodies[0], "response_format").String())
					require.Equal(t, outputFormat, gjson.GetBytes(upstream.bodies[0], "output_format").String())
					calls := 1
					if responseFormat == "url" {
						require.Contains(t, recorder.Body.String(), "https://example.com/generated.jpg")
					} else {
						require.Contains(t, recorder.Body.String(), encoded)
						require.Equal(t, "jpeg", gjson.Get(recorder.Body.String(), "output.0.output_format").String())
						if urlFallback {
							calls++
						}
					}
					require.Len(t, upstream.requests, calls)
				})
			}
		}
	}
}

func TestSeedreamResponsesPartialMaterializationKeepsUsage(t *testing.T) {
	for _, ordinary := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("ordinary=%t/stream=%t", ordinary, stream), func(t *testing.T) {
				upstream := &accountTestImageModeUpstream{responses: []*http.Response{
					accountTestImageModeResponse("application/json", `{"data":[{"url":"https://example.com/one.png"},{"url":"https://example.com/two.png"}],"usage":{"output_tokens":24}}`),
					accountTestImageModeResponse("image/png", string(testFireFlyPNGBytes(t))),
					{StatusCode: http.StatusBadGateway, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("failed"))},
				}}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				task := &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, Downstream: OpenAIImageProtocolResponses, Stream: stream}
				account := seedreamTestAccount()
				if ordinary {
					account.Credentials[openAIEndpointCapabilitiesCredentialKey] = []string{"images_generations"}
				}
				result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageByRoute(context.Background(), c, account, task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}, "")
				require.ErrorContains(t, err, "convert upstream image 2")
				require.NotNil(t, result)
				require.Equal(t, 2, result.ImageCount)
				require.Equal(t, 24, result.Usage.OutputTokens)
				require.Empty(t, recorder.Body.String())
				require.Len(t, upstream.requests, 3)
				require.Equal(t, http.MethodPost, upstream.requests[0].Method)
				require.Equal(t, http.MethodGet, upstream.requests[1].Method)
				require.Equal(t, http.MethodGet, upstream.requests[2].Method)
				var failover *UpstreamFailoverError
				require.NotErrorAs(t, err, &failover)
			})
		}
	}
}

func TestSeedreamFinalOutputSizes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("sse=%t", stream), func(t *testing.T) {
			payload := `{"data":[{"url":"https://example.invalid/one","size":"1536x1024"},{"url":"https://example.invalid/two"}]}`
			contentType := "application/json"
			if stream {
				payload = "data: {\"type\":\"image_generation.partial_succeeded\",\"url\":\"https://example.invalid/one\",\"size\":\"1536x1024\"}\n\ndata: {\"type\":\"image_generation.partial_succeeded\",\"url\":\"https://example.invalid/two\"}\n\ndata: {\"type\":\"image_generation.completed\",\"usage\":{\"output_tokens\":9}}\n\n"
				contentType = "text/event-stream"
			}
			svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(payload))}}}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
			task := &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, Size: "1024x1024"}
			result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, seedreamTestAccount(), task, "")
			require.NoError(t, err)
			require.Equal(t, "1024x1024", result.ImageInputSize)
			require.Equal(t, "1024x1024", task.Size)
			require.Equal(t, []string{"1536x1024", ""}, result.ImageOutputSizes)
			require.Equal(t, 2, result.ImageCount)
			forward := openAIImageResultToForwardResult(task, result)
			ApplyOpenAIImageBillingResolution(forward)
			require.Equal(t, "1536x1024", forward.ImageOutputSize)
			require.Equal(t, "2K", forward.ImageSize)
		})
	}
}

func TestSeedreamCapabilityContract(t *testing.T) {
	for _, raw := range []any{[]string{"seedream"}, []any{"seedream"}, map[string]bool{"seedream": true, "images_edits": false}, map[string]any{"seedream": true, "images_generations": false}} {
		a := seedreamTestAccount()
		a.Credentials[openAIEndpointCapabilitiesCredentialKey] = raw
		require.NoError(t, validateSeedreamAccountCredentials(a, a.Credentials))
		require.True(t, a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedream))
		require.Equal(t, OpenAIEndpointSupportUnsupported, a.OpenAIEndpointCapabilitySupport(OpenAIEndpointCapabilityImagesGenerations))
		for _, capability := range []OpenAIEndpointCapability{OpenAIEndpointCapabilityImagesGenerations, OpenAIEndpointCapabilityImagesEdits} {
			require.True(t, a.SupportsOpenAIEndpointCapability(capability))
			require.True(t, a.SupportsOpenAIResponsesImagesFallback(capability))
		}
		require.False(t, a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions))
		_, _, err := normalizeBulkOpenAIEndpointCapabilities(raw)
		require.NoError(t, err)
	}
	for _, raw := range []any{nil, []any{}, map[string]any{}, []string{"images_edits"}, map[string]bool{"seedream": false}} {
		a := seedreamTestAccount()
		a.Credentials[openAIEndpointCapabilitiesCredentialKey] = raw
		require.False(t, a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedream))
	}
	for _, raw := range []any{[]any{"seedream", "images_generations"}, []string{"images_edits", "seedream"}, map[string]bool{"images_edits": true, "seedream": true}, map[string]any{"seedream": "true"}, []any{"seedream", 1}} {
		a := seedreamTestAccount()
		a.Credentials[openAIEndpointCapabilitiesCredentialKey] = raw
		require.Error(t, validateSeedreamAccountCredentials(a, a.Credentials))
		_, _, err := normalizeBulkOpenAIEndpointCapabilities(raw)
		require.Error(t, err)
		_, err = buildAccountForCreate(&CreateAccountInput{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: a.Credentials}, nil)
		require.Error(t, err)
	}
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeSetupToken, AccountTypeWeb} {
		a := seedreamTestAccount()
		a.Type = accountType
		require.Error(t, validateSeedreamAccountCredentials(a, a.Credentials))
		require.False(t, a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedream))
	}
	a := seedreamTestAccount()
	a.Platform = PlatformAnthropic
	require.Error(t, validateSeedreamAccountCredentials(a, a.Credentials))
	require.False(t, a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedream))
}

func TestSeedreamScheduling(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	groupID := int64(9301)
	account := seedreamTestAccount()
	account.GroupIDs = []int64{groupID}
	svc := &OpenAIGatewayService{accountRepo: schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{*account}}}, cache: &schedulerTestGatewayCache{}, cfg: &config.Config{}, concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{})}
	for _, capability := range []OpenAIEndpointCapability{OpenAIEndpointCapabilityImagesGenerations, OpenAIEndpointCapabilityImagesEdits} {
		selected, _, err := svc.SelectAccountWithSchedulerForImagesEndpoint(context.Background(), &groupID, "", "doubao-seedream-4-0-250828", nil, capability, OpenAIImagesCapabilityNative)
		require.NoError(t, err)
		require.Equal(t, account.ID, selected.Account.ID)
		releaseOpenAIAccountSelection(selected)
		selected, _, err = svc.SelectAccountWithSchedulerForResponsesImagesFallback(context.Background(), &groupID, "doubao-seedream-4-0-250828", nil, capability, OpenAIImagesCapabilityNative)
		require.NoError(t, err)
		require.Equal(t, account.ID, selected.Account.ID)
		releaseOpenAIAccountSelection(selected)
	}
}

func TestSeedreamURL(t *testing.T) {
	for base, want := range map[string]string{
		"https://ark.example":                           "https://ark.example/api/v3/images/generations",
		"https://ark.example/api/v3/":                   "https://ark.example/api/v3/images/generations",
		"https://ark.example/proxy/api/v3?tenant=a":     "https://ark.example/proxy/api/v3/images/generations?tenant=a",
		"https://ark.example/v3":                        "https://ark.example/v3/images/generations",
		"https://ark.example/api/v3/images/generations": "https://ark.example/api/v3/images/generations",
	} {
		require.Equal(t, want, buildSeedreamImagesURL(base))
	}
}

func seedreamTaskFromJSON(t *testing.T, endpoint, body string) *OpenAIImageTask {
	t.Helper()
	req := &OpenAIImagesRequest{Endpoint: endpoint, ContentType: "application/json", Body: []byte(body)}
	require.NoError(t, parseOpenAIImagesJSONRequest(req.Body, req))
	task, err := OpenAIImagesRequestToTask(req, req.Body)
	require.NoError(t, err)
	return task
}

func TestSeedreamWatermark(t *testing.T) {
	for _, protocol := range []string{"responses", "generations", "edits", "multipart edits"} {
		for _, watermark := range []string{"", "true", "false", `"invalid"`, "null", "1", "{}", "[]"} {
			name := watermark
			if name == "" {
				name = "default"
			}
			t.Run(protocol+"/"+name, func(t *testing.T) {
				const model = "doubao-seedream-4-0-250828"
				option := ""
				if watermark != "" {
					option = `,"watermark":` + watermark
				}
				var task *OpenAIImageTask
				switch protocol {
				case "responses":
					var err error
					task, err = ParseOpenAIResponsesImageTask([]byte(`{"model":"` + model + `","input":"paint"` + option + `}`))
					require.NoError(t, err)
				case "multipart edits":
					var buf bytes.Buffer
					writer := multipart.NewWriter(&buf)
					require.NoError(t, writer.WriteField("model", model))
					require.NoError(t, writer.WriteField("prompt", "paint"))
					if watermark != "" {
						require.NoError(t, writer.WriteField("watermark", watermark))
					}
					part, err := writer.CreateFormFile("image", "a.png")
					require.NoError(t, err)
					_, err = part.Write(testFireFlyPNGBytes(t))
					require.NoError(t, err)
					require.NoError(t, writer.Close())
					parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, ContentType: writer.FormDataContentType(), Body: buf.Bytes(), Multipart: true}
					require.NoError(t, parseOpenAIImagesMultipartRequest(parsed.Body, parsed.ContentType, parsed))
					task, err = OpenAIImagesRequestToTask(parsed, parsed.Body)
					require.NoError(t, err)
				default:
					endpoint := openAIImagesGenerationsEndpoint
					if protocol == "edits" {
						endpoint = openAIImagesEditsEndpoint
						option += `,"image":"https://example.com/a.png"`
					}
					task = seedreamTaskFromJSON(t, endpoint, `{"model":"`+model+`","prompt":"paint"`+option+`}`)
				}
				original := string(task.Body)
				body, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), model)
				require.NoError(t, err)
				want := "false"
				if watermark == "true" {
					want = "true"
				}
				require.Equal(t, want, gjson.GetBytes(body, "watermark").Raw)
				require.Equal(t, original, string(task.Body))
			})
		}
	}
}

func TestSeedreamForwardJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, endpoint := range []string{openAIImagesGenerationsEndpoint, openAIImagesEditsEndpoint} {
		t.Run(endpoint, func(t *testing.T) {
			body := `{"model":"doubao-seedream-4-0-250828","prompt":"paint cats","image":["https://example.com/a.png","https://example.com/b.png"],"size":"2K","response_format":"url","watermark":false,"sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":4},"future_extension":{"enabled":true}}`
			task := seedreamTaskFromJSON(t, endpoint, body)
			upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"data":[{"url":"https://example.com/output.png"},{"b64_json":"aGVsbG8="}],"usage":{"output_tokens":12}}`))}}
			svc := &OpenAIGatewayService{httpUpstream: upstream}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, endpoint, nil)
			result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, seedreamTestAccount(), task, "")
			require.NoError(t, err)
			require.Equal(t, 2, result.ImageCount)
			require.Equal(t, 2, result.ImageInputCount)
			require.Equal(t, "https://ark.cn-beijing.volces.com/api/v3/images/generations", upstream.lastReq.URL.String())
			require.Equal(t, "Bearer test-ark-key", upstream.lastReq.Header.Get("Authorization"))
			require.Equal(t, openAIImagesGenerationsEndpoint, result.UpstreamEndpoint)
			require.Len(t, gjson.GetBytes(upstream.lastBody, "image").Array(), 2)
			require.True(t, gjson.GetBytes(upstream.lastBody, "future_extension.enabled").Bool())
			require.Equal(t, "false", gjson.GetBytes(upstream.lastBody, "watermark").Raw)
			require.Equal(t, 12, result.Usage.OutputTokens)
		})
	}
	t.Run("text and model mapping", func(t *testing.T) {
		task := seedreamTaskFromJSON(t, openAIImagesGenerationsEndpoint, `{"model":"gpt-image-2","prompt":"paint cats"}`)
		account := seedreamTestAccount()
		account.Credentials["model_mapping"] = map[string]any{"gpt-image-2": "ep-custom-deployment"}
		upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"aGVsbG8="}]}`))}}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
		result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageToImages(context.Background(), c, account, task, "")
		require.NoError(t, err)
		require.Equal(t, "ep-custom-deployment", result.UpstreamModel)
		require.False(t, gjson.GetBytes(upstream.lastBody, "image").Exists())
	})
}

func TestSeedreamMultipartAndResponses(t *testing.T) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	require.NoError(t, writer.WriteField("model", "doubao-seedream-4-0-250828"))
	require.NoError(t, writer.WriteField("prompt", "paint"))
	require.NoError(t, writer.WriteField("n", "2"))
	require.NoError(t, writer.WriteField("watermark", "false"))
	for key, value := range map[string]string{"quality": "auto", "moderation": "auto", "style": "vivid", "input_fidelity": "high", "output_compression": "90", "partial_images": "2"} {
		require.NoError(t, writer.WriteField(key, value))
	}
	mask, err := writer.CreateFormFile("mask", "mask.png")
	require.NoError(t, err)
	_, err = mask.Write([]byte("\x89PNG\r\n\x1a\nmask bytes"))
	require.NoError(t, err)
	part, err := writer.CreateFormFile("image[]", "a.png")
	require.NoError(t, err)
	_, err = part.Write([]byte("\x89PNG\r\n\x1a\nimage bytes"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, ContentType: writer.FormDataContentType(), Body: buf.Bytes(), Multipart: true}
	require.NoError(t, parseOpenAIImagesMultipartRequest(parsed.Body, parsed.ContentType, parsed))
	task, err := OpenAIImagesRequestToTask(parsed, parsed.Body)
	require.NoError(t, err)
	body, ct, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), task.Model)
	require.NoError(t, err)
	require.Equal(t, "application/json", ct)
	require.Equal(t, "data:image/png;base64,"+base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nimage bytes")), gjson.GetBytes(body, "image").String())
	for _, key := range []string{"mask", "quality", "moderation", "style", "input_fidelity", "output_compression", "partial_images"} {
		require.False(t, gjson.GetBytes(body, key).Exists(), key)
	}
	require.Equal(t, int64(2), gjson.GetBytes(body, "sequential_image_generation_options.max_images").Int())
	require.False(t, gjson.GetBytes(body, "n").Exists())
	task = &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", Prompt: "paint", InputImageURLs: []string{"https://example.com/a.png"}, Stream: true, N: 1}
	body, _, err = buildSeedreamImagesBody(task, task.ToImagesRequest(), "doubao-seedream-5-0-pro")
	require.NoError(t, err)
	require.Equal(t, "https://example.com/a.png", gjson.GetBytes(body, "image").String())
	require.False(t, gjson.GetBytes(body, "stream").Exists())
}

func TestSeedreamRejectsUnsupportedInputs(t *testing.T) {
	for _, body := range []string{`{"n":2.5}`, `{"image":15}`} {
		task := &OpenAIImageTask{Model: "doubao-seedream-4-0", Prompt: "paint", Downstream: OpenAIImageProtocolImages, ContentType: "application/json", Body: []byte(body)}
		_, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), task.Model)
		require.Error(t, err, body)
	}
	for _, model := range []string{"doubao-seedream-5-0-pro-260628", "doubao-seedream-5-0-flash"} {
		task := &OpenAIImageTask{N: 2, Prompt: "paint"}
		body, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), model)
		require.NoError(t, err)
		require.False(t, gjson.GetBytes(body, "sequential_image_generation").Exists())
	}
}

func TestSeedreamOpenAIOptionsCompatibility(t *testing.T) {
	for _, endpoint := range []string{openAIImagesGenerationsEndpoint, openAIImagesEditsEndpoint} {
		task := seedreamTaskFromJSON(t, endpoint, `{"model":"doubao-seedream-5-0-flash-260915","prompt":"paint","image":"https://example.com/main.png","mask":"https://example.com/mask.png","quality":"auto","moderation":"auto","style":"vivid","input_fidelity":"high","output_compression":90,"partial_images":2,"background":"auto","output_format":"webp","size":"auto","n":4,"stream":true,"watermark":false}`)
		body, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), task.Model)
		require.NoError(t, err)
		for _, key := range []string{"mask", "quality", "moderation", "style", "input_fidelity", "output_compression", "partial_images", "background", "output_format", "size", "n", "stream", "sequential_image_generation", "sequential_image_generation_options"} {
			require.False(t, gjson.GetBytes(body, key).Exists(), key)
		}
		require.Equal(t, "https://example.com/main.png", gjson.GetBytes(body, "image").String())
		require.Equal(t, "false", gjson.GetBytes(body, "watermark").Raw)
	}
	body := `{"model":"doubao-seedream-5-0-flash-260915","input":[{"role":"user","content":[{"type":"input_text","text":"paint"},{"type":"input_image","image_url":"https://example.com/main.png"}]}],"tools":[{"type":"image_generation","quality":"auto","moderation":"auto","input_fidelity":"high","output_compression":80,"partial_images":2,"size":"auto"}]}`
	task, err := ParseOpenAIResponsesImageTask([]byte(body))
	require.NoError(t, err)
	task.HasMask, task.MaskImageURL = true, "https://example.com/mask.png"
	converted, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), task.Model)
	require.NoError(t, err)
	require.Equal(t, "https://example.com/main.png", gjson.GetBytes(converted, "image").String())
	for _, key := range []string{"mask", "quality", "moderation", "input_fidelity", "output_compression", "partial_images", "size"} {
		require.False(t, gjson.GetBytes(converted, key).Exists(), key)
	}
}

func TestSeedreamResponsesPreuploadMaskIgnored(t *testing.T) {
	task, err := ParseOpenAIResponsesImageTask([]byte(`{"model":"doubao-seedream-5-0-flash-260915","input":[{"role":"user","content":[{"type":"input_text","text":"paint"},{"type":"input_image","image_url":"https://example.com/main.png"}]}],"mask":"sub2api-image-ref://imgref_mask_123"}`))
	require.NoError(t, err)
	original := *task
	original.referenceInputs = cloneOpenAIReferenceInputs(task.referenceInputs)
	body, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), task.Model)
	require.NoError(t, err)
	require.Equal(t, "https://example.com/main.png", gjson.GetBytes(body, "image").String())
	require.False(t, gjson.GetBytes(body, "mask").Exists())
	require.Equal(t, original, *task)
	// Other providers still apply the shared preupload-reference validation.
	_, _, err = classifyOpenAIResponsesImagesReferences(task)
	require.ErrorContains(t, err, "preupload references")
}

func TestSeedreamResponsesFileMaskIngressBoundary(t *testing.T) {
	// Ingress precedes account selection. A model name alone cannot establish
	// the selected provider, so file+mask retains the shared validation here.
	for _, model := range []string{"gpt-image-2", "doubao-seedream-5-0-flash-260915"} {
		body := fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":[{"type":"input_text","text":"paint"},{"type":"input_file","filename":"main.png","file_data":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+iA0QAAAAASUVORK5CYII="}]}],"mask":"https://example.com/mask.png"}`, model)
		_, err := ParseOpenAIResponsesImageTask([]byte(body))
		require.ErrorContains(t, err, "mask cannot be combined with input_file")
	}
}

func TestSeedreamSizeCompatibility(t *testing.T) {
	for _, tc := range []struct{ model, size, want string }{
		{"5-0-flash", "auto", ""}, {"5-0-flash", "1024x1024", "1024x1024"},
		{"5-0-flash", "2048x1024", "2048x1024"}, {"5-0-flash", "512x512", "2K"},
		{"5-0-flash", "4096x4096", "2K"}, {"5-0-flash", "4K", "2K"},
		{"5-0-flash", "1.5K", "1.5K"}, {"4-5", "1024x1024", "2K"},
		{"4-5", "3750x1250", "3750x1250"}, {"4-0", "1600x600", "1600x600"},
		{"4-0", "4K", "4K"}, {"5-0-lite", "3K", "3K"},
		{"unknown", "invalid", ""}, {"unknown", "2K", "2K"},
	} {
		t.Run(tc.model+"/"+tc.size, func(t *testing.T) {
			task := &OpenAIImageTask{Prompt: "paint", Size: tc.size, ExplicitSize: true}
			body, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), "doubao-seedream-"+tc.model)
			require.NoError(t, err)
			require.Equal(t, tc.want, gjson.GetBytes(body, "size").String())
		})
	}
}

func TestSeedreamOptionalFieldCompatibility(t *testing.T) {
	task := &OpenAIImageTask{Model: "doubao-seedream-4-0", Prompt: "paint", ContentType: "application/json", Body: []byte(`{"stream":"true","watermark":"invalid","response_format":"invalid"}`)}
	body, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), task.Model)
	require.NoError(t, err)
	for _, key := range []string{"stream", "response_format"} {
		require.False(t, gjson.GetBytes(body, key).Exists(), key)
	}
	require.Equal(t, "false", gjson.GetBytes(body, "watermark").Raw)
}

func TestSeedreamSequenceCompatibility(t *testing.T) {
	for _, options := range []string{
		`"n":4,"sequential_image_generation":"disabled"`,
		`"n":16`,
		`"sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":15}`,
		`"sequential_image_generation_options":{"max_images":100}`,
	} {
		task := seedreamTaskFromJSON(t, openAIImagesGenerationsEndpoint, `{"model":"doubao-seedream-4-0","prompt":"paint","image":"https://example.com/a.png",`+options+`}`)
		body, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), task.Model)
		require.NoError(t, err)
		require.NotEqual(t, "auto", gjson.GetBytes(body, "sequential_image_generation").String())
		require.False(t, gjson.GetBytes(body, "sequential_image_generation_options").Exists())
	}
}

func TestSeedreamLegacyCredentialsUpdate(t *testing.T) {
	for _, raw := range []any{[]any{"CHAT_COMPLETIONS", "future_endpoint"}, map[string]any{"unknown_capability": true}, "legacy"} {
		account := seedreamTestAccount()
		account.Credentials[openAIEndpointCapabilitiesCredentialKey] = raw
		repo := &imagesEditsTextConfigRepoStub{longContextBillingRepoStub: &longContextBillingRepoStub{account: account, accounts: []*Account{account}}}
		svc := &adminServiceImpl{accountRepo: repo}
		updated, err := svc.UpdateAccount(context.Background(), account.ID, &UpdateAccountInput{Name: "renamed", Credentials: map[string]any{openAIEndpointCapabilitiesCredentialKey: raw}})
		require.NoError(t, err)
		require.Equal(t, raw, updated.Credentials[openAIEndpointCapabilitiesCredentialKey])
	}
}

func TestSeedreamNativeExtensions(t *testing.T) {
	task := seedreamTaskFromJSON(t, openAIImagesGenerationsEndpoint, `{"model":"doubao-seedream-5-0-lite-260128","prompt":"paint a cat","size":"2K","output_format":"png","response_format":"url","watermark":false,"background":"transparent","layer_decomposition":true,"optimize_prompt_options":{"mode":"standard"},"tools":[{"type":"web_search"}]}`)
	body, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), task.Model)
	require.NoError(t, err)
	for _, key := range []string{"output_format", "background", "layer_decomposition", "optimize_prompt_options", "tools"} {
		require.JSONEq(t, gjson.GetBytes(task.Body, key).Raw, gjson.GetBytes(body, key).Raw)
	}
	for _, model := range []string{"doubao-seedream-5-0-pro", "doubao-seedream-5-0-flash"} {
		require.NoError(t, validateSeedreamImageFields(map[string]any{"sequential_image_generation": "disabled"}, model))
		require.Error(t, validateSeedreamImageFields(map[string]any{"image": make([]string, 11)}, model))
		require.NoError(t, validateSeedreamImageFields(map[string]any{"image": make([]string, 10)}, model))
	}
}

func TestSeedreamOutputFormatExtension(t *testing.T) {
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		task := &OpenAIImageTask{Downstream: protocol, Model: "doubao-seedream-5-0-lite", Prompt: "paint", OutputFormat: "png"}
		body, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), task.Model)
		require.NoError(t, err)
		require.Equal(t, "png", gjson.GetBytes(body, "output_format").String())
	}
}

func TestSeedreamLegacyForwardImages(t *testing.T) {
	task := seedreamTaskFromJSON(t, openAIImagesEditsEndpoint, `{"model":"doubao-seedream-4-0","prompt":"paint","image":"https://example.com/a.png"}`)
	upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"aGVsbG8="}]}`))}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, openAIImagesEditsEndpoint, nil)
	result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardImages(context.Background(), c, seedreamTestAccount(), task.Body, task.ToImagesRequest(), "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "/api/v3/images/generations", upstream.lastReq.URL.Path)
	require.Equal(t, "https://example.com/a.png", gjson.GetBytes(upstream.lastBody, "image").String())
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "aGVsbG8=", gjson.Get(rec.Body.String(), "data.0.b64_json").String())
}

func TestSeedreamAdminUpdates(t *testing.T) {
	for _, mode := range []string{"update", "bulk"} {
		for _, caps := range []any{[]any{"seedream", "images_edits"}, map[string]any{"seedream": true, "images_generations": true}, map[string]any{"seedream": "true"}} {
			account := seedreamTestAccount()
			repo := &imagesEditsTextConfigRepoStub{longContextBillingRepoStub: &longContextBillingRepoStub{account: account, accounts: []*Account{account}}}
			svc := &adminServiceImpl{accountRepo: repo}
			credentials := map[string]any{openAIEndpointCapabilitiesCredentialKey: caps}
			var err error
			if mode == "update" {
				_, err = svc.UpdateAccount(context.Background(), account.ID, &UpdateAccountInput{Credentials: credentials})
			} else {
				_, err = svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{account.ID}, Credentials: credentials})
			}
			require.Error(t, err, mode)
			require.Zero(t, repo.bulkUpdateCalls)
		}
	}
}

func TestSeedreamSSEAndLocalErrors(t *testing.T) {
	task := &OpenAIImageTask{Model: "doubao-seedream-4-0"}
	images, usage, count, err := parseOpenAIImageImagesSSEBody([]byte("data: {\"type\":\"image_generation.partial_succeeded\",\"url\":\"https://example.com/a.png\"}\n\ndata: {\"type\":\"image_generation.completed\",\"usage\":{\"output_tokens\":9}}\n\n"), task)
	require.NoError(t, err)
	require.Len(t, images, 1)
	require.Equal(t, 1, count)
	require.Equal(t, 9, usage.OutputTokens)
	upstream := &httpUpstreamRecorder{}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, openAIImagesEditsEndpoint, nil)
	// Missing prompt remains a local request error.
	_, err = (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageToImages(context.Background(), c, seedreamTestAccount(), task, "")
	var clientError *OpenAIImagesUpstreamError
	require.ErrorAs(t, err, &clientError)
	require.Equal(t, http.StatusBadRequest, clientError.StatusCode)
	require.Nil(t, upstream.lastReq)
}

func TestSeedreamCoreValidation(t *testing.T) {
	for _, task := range []*OpenAIImageTask{
		{Prompt: "paint"},
		{Model: "doubao-seedream-5-0-flash"},
		{Model: "doubao-seedream-5-0-flash", Prompt: "paint", Uploads: []OpenAIImagesUpload{{FieldName: "image", ContentType: "application/octet-stream", Data: []byte("broken image")}}},
	} {
		_, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), task.Model)
		require.Error(t, err)
	}
}

func TestSeedreamNetworkError(t *testing.T) {
	upstream := &httpUpstreamRecorder{err: fmt.Errorf("mock connection failed")}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
	task := seedreamTaskFromJSON(t, openAIImagesGenerationsEndpoint, `{"model":"doubao-seedream-5-0-flash","prompt":"paint","quality":"auto"}`)
	result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageToImages(context.Background(), c, seedreamTestAccount(), task, "")
	require.ErrorIs(t, err, upstream.err)
	require.Nil(t, result)
	require.Len(t, upstream.requests, 1)
}

func TestSeedreamUpstreamErrors(t *testing.T) {
	for _, status := range []int{400, 429, 500} {
		upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"InvalidParameter","message":"invalid size"}}`))}}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
		task := seedreamTaskFromJSON(t, openAIImagesGenerationsEndpoint, `{"model":"doubao-seedream-4-0","prompt":"paint"}`)
		result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageToImages(context.Background(), c, seedreamTestAccount(), task, "")
		require.Error(t, err)
		require.Nil(t, result)
	}
}
