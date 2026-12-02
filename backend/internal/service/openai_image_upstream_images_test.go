package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Each chunk is a separate delayed transport read, keeping first byte, first
// output and completion distinguishable without relying on goroutine scheduling.
type imageTimingChunkReader struct {
	chunks  []string
	pending *strings.Reader
}

func (r *imageTimingChunkReader) Read(p []byte) (int, error) {
	if r.pending == nil || r.pending.Len() == 0 {
		if len(r.chunks) == 0 {
			return 0, io.EOF
		}
		time.Sleep(15 * time.Millisecond)
		r.pending = strings.NewReader(r.chunks[0])
		r.chunks = r.chunks[1:]
	}
	return r.pending.Read(p)
}

func TestForwardOpenAIImageToImages_UpstreamTiming(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name        string
		contentType string
		stream      bool
	}{
		{name: "seedream JSON", contentType: "application/json"},
		{name: "SSE", contentType: "text/event-stream", stream: true},
		{name: "SSE with JSON content type", contentType: "application/json", stream: true},
		{name: "SSE without content type", stream: true},
	} {
		for _, orchestrated := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/orchestrated=%t", tc.name, orchestrated), func(t *testing.T) {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
				writer.reasoningTokenCounter = func(string, string) (int, error) { return 0, nil }
				ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
				encoded := encodeOpenAIImageTestWebPVP8X(1536, 1024)
				chunks := []string{fmt.Sprintf(`{"data":[{"b64_json":%q}],"usage":{"input_tokens":7,"output_tokens":11,"total_tokens":18}}`, encoded)}
				if tc.stream {
					chunks = []string{
						": keepalive\n\n",
						"data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"preview\"}\n\n",
						fmt.Sprintf("data: {\"type\":\"image_generation.completed\",\"b64_json\":%q,\"usage\":{\"input_tokens\":7,\"output_tokens\":11,\"total_tokens\":18}}\n\n", encoded),
					}
				}
				svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: &http.Response{
					StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {tc.contentType}},
					Body: io.NopCloser(&imageTimingChunkReader{chunks: chunks}),
				}}}
				account := testOpenAIImageImagesAPIKeyAccount(nil)
				account.Credentials[openAIEndpointCapabilitiesCredentialKey] = []string{"seedream"}
				task := &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", Stream: true, Downstream: OpenAIImageProtocolResponses}
				var forward *OpenAIForwardResult
				if orchestrated {
					var err error
					forward, err = svc.ForwardOpenAIImageByRoute(ctx, c, account, task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}, "")
					require.NoError(t, err)
				} else {
					result, err := svc.ForwardOpenAIImageToImages(ctx, c, account, task, "")
					require.NoError(t, err)
					forward = openAIImageResultToForwardResult(task, result)
					require.Equal(t, result.FirstByteMs, forward.FirstByteMs)
					require.Equal(t, result.FirstTokenMs, forward.FirstTokenMs)
					require.Equal(t, result.StreamFirstEventMs, forward.StreamFirstEventMs)
				}
				require.Contains(t, recorder.Body.String(), "event: response.created\n")
				require.Contains(t, recorder.Body.String(), "event: response.reasoning_summary_text.delta\n")
				// Without a TLS trace, Seedream leaves both readiness latencies unknown.
				require.Nil(t, forward.FirstByteMs)
				require.Nil(t, forward.FirstTokenMs)
				require.Nil(t, forward.StreamFirstEventMs)
				require.Equal(t, 1, forward.ImageCount)
				require.Equal(t, 7, forward.Usage.InputTokens)
				require.Equal(t, 11, forward.Usage.OutputTokens)
				require.GreaterOrEqual(t, forward.Duration.Milliseconds(), int64(10*len(chunks)))
			})
		}
	}
}

func TestParseOpenAIImageImagesUpstreamResponse_CreatedAt(t *testing.T) {
	for _, tt := range []struct {
		name, created string
		want          int64
	}{
		{"reported", `1710000000`, 1710000000},
		{"missing", ``, 0},
		{"zero", `0`, 0},
		{"negative", `-1`, 0},
		{"string", `"1710000000"`, 0},
		{"fractional", `1710000000.5`, 0},
		{"null", `null`, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			field := ""
			if tt.created != "" {
				field = `"created":` + tt.created + `,`
			}
			resp := &http.Response{Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{` + field + `"data":[{"b64_json":"aGVsbG8="}]}`))}
			defer func() { _ = resp.Body.Close() }()
			var createdAt int64
			task := &OpenAIImageTask{}
			images, _, _, _, err := (&OpenAIGatewayService{}).parseOpenAIImageImagesUpstreamResponse(resp, task, time.Now(), &createdAt)
			require.NoError(t, err)
			require.Equal(t, tt.want, createdAt)
			before := time.Now().Unix()
			body, err := BuildOpenAIImageImagesEgressBody(task, &OpenAIImageResult{Images: images, CreatedAt: createdAt})
			require.NoError(t, err)
			if tt.want > 0 {
				require.Equal(t, tt.want, gjson.GetBytes(body, "created").Int())
			} else {
				require.GreaterOrEqual(t, gjson.GetBytes(body, "created").Int(), before)
				require.LessOrEqual(t, gjson.GetBytes(body, "created").Int(), time.Now().Unix())
			}
		})
	}
}

func TestParseOpenAIImageImagesUpstreamResponse_NoOutputTiming(t *testing.T) {
	for _, contentType := range []string{"application/json", "text/event-stream"} {
		resp := &http.Response{Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(": keepalive\n\ndata: [DONE]\n\n"))}
		start := time.Now().Add(-time.Second)
		tracker := trackResponseFirstByte(resp, start)
		_, _, firstTokenMs, _, err := (&OpenAIGatewayService{}).parseOpenAIImageImagesUpstreamResponse(resp, &OpenAIImageTask{}, start, nil)
		require.Error(t, err)
		require.NotNil(t, tracker.Value())
		require.Nil(t, firstTokenMs)
		first, stream := tracker.OutputLatencies()
		require.Nil(t, first)
		require.Nil(t, stream)
	}
}

func TestForwardOpenAIImageToImages_RequestAndOutputSizes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, size := range []string{"", "auto", "1024x1024"} {
		for _, multipartInput := range []bool{false, true} {
			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("size=%s/multipart=%t/sse=%t", size, multipartInput, stream), func(t *testing.T) {
					body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`)
					contentType := "application/json"
					endpoint := openAIImagesGenerationsEndpoint
					if size != "" {
						body = []byte(fmt.Sprintf(`{"model":"gpt-image-2","prompt":"draw a cat","size":%q}`, size))
					}
					if multipartInput {
						var buffer bytes.Buffer
						writer := multipart.NewWriter(&buffer)
						require.NoError(t, writer.WriteField("model", "gpt-image-2"))
						require.NoError(t, writer.WriteField("prompt", "draw a cat"))
						if size != "" {
							require.NoError(t, writer.WriteField("size", size))
						}
						part, err := writer.CreateFormFile("image", "input.png")
						require.NoError(t, err)
						_, err = part.Write([]byte("reference"))
						require.NoError(t, err)
						require.NoError(t, writer.Close())
						body, contentType = buffer.Bytes(), writer.FormDataContentType()
						endpoint = openAIImagesEditsEndpoint
					}
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
					c.Request.Header.Set("Content-Type", contentType)
					payload := fmt.Sprintf(`{"data":[{"b64_json":%q,"size":"1024x1024"},{"url":"https://example.invalid/two","size":"4096x4096"}]}`, encodeOpenAIImageTestWebPVP8X(1536, 1024))
					responseType := "application/json"
					if stream {
						payload = fmt.Sprintf("data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"preview\"}\n\ndata: {\"type\":\"image_generation.completed\",\"b64_json\":%q,\"size\":\"1024x1024\"}\n\ndata: {\"type\":\"image_generation.completed\",\"url\":\"https://example.invalid/two\",\"size\":\"4096x4096\"}\n\n", encodeOpenAIImageTestWebPVP8X(1536, 1024))
						responseType = "text/event-stream"
					}
					svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {responseType}}, Body: io.NopCloser(strings.NewReader(payload))}}}
					parsed, err := svc.ParseOpenAIImagesRequest(c, body)
					require.NoError(t, err)
					task, err := OpenAIImagesRequestToTask(parsed, body)
					require.NoError(t, err)
					result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), task, "")
					require.NoError(t, err)
					require.Equal(t, size, result.ImageInputSize)
					require.Equal(t, []string{"1536x1024", "4096x4096"}, result.ImageOutputSizes)
					require.Equal(t, 2, result.ImageCount)
					require.Zero(t, result.Images[0].Width)
					require.Zero(t, result.Images[0].Height)
					forward := openAIImageResultToForwardResult(task, result)
					ApplyOpenAIImageBillingResolution(forward)
					ApplyOpenAIImageBillingResolution(forward)
					require.Equal(t, size, forward.ImageInputSize)
					require.Equal(t, "1536x1024", forward.ImageOutputSize)
					require.Equal(t, ImageBillingSize4K, forward.ImageSize)
					require.Equal(t, map[string]int{"2K": 1, "4K": 1}, forward.ImageSizeBreakdown)
				})
			}
		}
	}
}

func TestParseOpenAIImageImagesSSEBody_FinalSizeUpgrade(t *testing.T) {
	for _, eventType := range []string{"image_generation.completed", "image_generation.partial_succeeded"} {
		t.Run(eventType, func(t *testing.T) {
			body := fmt.Sprintf("data: {\"type\":%q,\"id\":\"img\",\"url\":\"https://example.invalid/one\",\"size\":\"1024x1024\"}\n\ndata: {\"type\":%q,\"id\":\"img\",\"b64_json\":%q,\"size\":\"1024x1024\"}\n\ndata: {\"type\":%q,\"id\":\"img\",\"url\":\"https://example.invalid/one\",\"size\":\"4096x4096\"}\n\n", eventType, eventType, encodeOpenAIImageTestWebPVP8X(1536, 1024), eventType)
			images, _, count, err := parseOpenAIImageImagesSSEBody([]byte(body), &OpenAIImageTask{})
			require.NoError(t, err)
			require.Equal(t, 1, count)
			require.Len(t, images, 1)
			require.Equal(t, "1536x1024", images[0].outputSize)
		})
	}
}

func TestForwardOpenAIImageToImages_PreservesSizesAfterStreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
	payload := "data: {\"type\":\"image_generation.completed\",\"url\":\"https://example.invalid/final\",\"size\":\"1536x1024\"}\n\ndata: {\"type\":\"error\",\"error\":{\"message\":\"late upstream failure\",\"type\":\"server_error\"}}\n\n"
	svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(payload))}}}
	task := &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, Size: "1024x1024"}
	result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), task, "")
	require.Error(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, "1024x1024", result.ImageInputSize)
	require.Equal(t, []string{"1536x1024"}, result.ImageOutputSizes)
}

func TestForwardOpenAIImageToImages_SafetyRefusalErrorContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name       string
		body       string
		wantSafety bool
		code       string
		param      string
	}{
		{
			name:       "message only safety refusal",
			body:       `{"error":{"message":"Your request was rejected by the safety system."}}`,
			wantSafety: true,
		},
		{
			name:       "policy code with prompt parameter",
			body:       `{"error":{"type":"invalid_request_error","code":"content_filter","message":"Content filtered","param":"prompt"}}`,
			wantSafety: true,
			code:       "content_filter",
			param:      "prompt",
		},
		{
			name: "parameter validation with safety words",
			body: `{"error":{"message":"Invalid moderation argument for the safety system","param":"moderation"}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))
			body := &trackingReadCloser{Reader: strings.NewReader(tc.body)}
			header := http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req_image_safety"}}
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusBadRequest, Header: header, Body: body,
			}}
			svc := &OpenAIGatewayService{httpUpstream: upstream}

			result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
				Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw a cat",
				Endpoint: openAIImagesGenerationsEndpoint, ContentType: "application/json",
				Body: []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`), N: 1,
			}, "")
			require.Nil(t, result)
			require.Error(t, err)
			require.True(t, body.closed)
			var failoverErr *UpstreamFailoverError
			require.False(t, errors.As(err, &failoverErr))
			var upstreamErr *OpenAIImagesUpstreamError
			if !tc.wantSafety {
				require.False(t, errors.As(err, &upstreamErr))
				require.EqualError(t, err, "upstream returned status 400: Invalid moderation argument for the safety system")
				return
			}
			require.ErrorAs(t, err, &upstreamErr)
			require.True(t, IsOpenAIImagesSafetyRefusal(upstreamErr))
			require.Equal(t, http.StatusBadRequest, upstreamErr.StatusCode)
			require.Equal(t, "invalid_request_error", upstreamErr.ErrorType)
			require.Equal(t, tc.code, upstreamErr.Code)
			require.Equal(t, tc.param, upstreamErr.Param)
			require.Equal(t, gjson.Get(tc.body, "error.message").String(), upstreamErr.Message)
			require.Equal(t, "req_image_safety", upstreamErr.UpstreamRequestID)
			header.Set("X-Request-Id", "mutated")
			require.Equal(t, "req_image_safety", upstreamErr.ResponseHeaders.Get("X-Request-Id"))
		})
	}
}

func TestForwardOpenAIImageToImages(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("rejects nil context task account and oauth", func(t *testing.T) {
		svc := &OpenAIGatewayService{}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))
		account := testOpenAIImageImagesAPIKeyAccount(nil)
		task := &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}

		result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, account, nil, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "image task is required")

		result, err = svc.ForwardOpenAIImageToImages(context.Background(), nil, account, task, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "request context is required")

		result, err = svc.ForwardOpenAIImageToImages(context.Background(), c, nil, task, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "requires an openai api key account")

		result, err = (&OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{}}).ForwardOpenAIImageToImages(nil, c, account, task, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "upstream context is required")

		result, err = svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesOAuthAccount(), task, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "does not support openai oauth")
	})

	t.Run("json success rewrites model and returns canonical result", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		requestBody := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","n":2,"size":"1024x1024","response_format":"url","quality":"high"}`)
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_native_json"},
			},
			Body: io.NopCloser(strings.NewReader(`{"created":1710000000,"data":[{"b64_json":"aGVsbG8=","revised_prompt":"draw a cat","output_format":"webp"},{"url":"data:image/jpeg;base64,ZGF0YQ==","revised_prompt":"draw a dog"}],"usage":{"input_tokens":11,"output_tokens":22,"input_tokens_details":{"cached_tokens":3},"output_tokens_details":{"image_tokens":7}}}`)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(map[string]any{
			"gpt-image-2-proxy": "gpt-image-9",
		}), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ContentType:    "application/json",
			Size:           "1024x1024",
			ExplicitSize:   true,
			Quality:        "high",
			N:              2,
			ResponseFormat: "url",
			Body:           append([]byte(nil), requestBody...),
		}, "gpt-image-2-proxy")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotNil(t, upstream.lastReq)
		require.Equal(t, http.MethodPost, upstream.lastReq.Method)
		require.Equal(t, "application/json", upstream.lastReq.Header.Get("Content-Type"))
		require.Equal(t, "gpt-image-9", gjson.GetBytes(upstream.lastBody, "model").String())
		require.Equal(t, "draw a cat", gjson.GetBytes(upstream.lastBody, "prompt").String())
		require.Equal(t, int64(2), gjson.GetBytes(upstream.lastBody, "n").Int())
		require.False(t, gjson.GetBytes(upstream.lastBody, "response_format").Exists())
		require.Empty(t, rec.Body.String())
		require.Equal(t, "req_native_json", result.RequestID)
		require.EqualValues(t, 1710000000, result.CreatedAt)
		require.Equal(t, OpenAIImageProtocolImages, result.UpstreamProtocol)
		require.Equal(t, openAIImagesGenerationsEndpoint, result.UpstreamEndpoint)
		require.Equal(t, "gpt-image-2", result.Model)
		require.Equal(t, "gpt-image-9", result.UpstreamModel)
		require.Equal(t, OpenAIUsage{InputTokens: 11, OutputTokens: 22, CacheReadInputTokens: 3, TextInputTokens: 11, TextOutputTokens: 15, ImageOutputTokens: 7}, result.Usage)
		require.Equal(t, 2, result.ImageCount)
		require.Equal(t, "1K", result.ImageSize)
		require.NotNil(t, result.ReasoningEffort)
		require.Equal(t, "high", *result.ReasoningEffort)
		require.Nil(t, result.FirstTokenMs)
		require.GreaterOrEqual(t, result.Duration, time.Duration(0))
		require.Equal(t, "req_native_json", result.ResponseHeaders.Get("X-Request-Id"))
		upstream.resp.Header.Set("X-Request-Id", "mutated")
		require.Equal(t, "req_native_json", result.ResponseHeaders.Get("X-Request-Id"))
		require.Len(t, result.Images, 2)
		require.Equal(t, "aGVsbG8=", result.Images[0].B64JSON)
		require.Equal(t, "draw a cat", result.Images[0].RevisedPrompt)
		require.Equal(t, "webp", result.Images[0].OutputFormat)
		require.Equal(t, "image/webp", result.Images[0].MIMEType)
		require.Equal(t, "data:image/jpeg;base64,ZGF0YQ==", result.Images[1].URL)
		require.Equal(t, "ZGF0YQ==", result.Images[1].B64JSON)
		require.Equal(t, "draw a dog", result.Images[1].RevisedPrompt)
		require.Equal(t, "jpg", result.Images[1].OutputFormat)
		require.Equal(t, "image/jpeg", result.Images[1].MIMEType)
	})

	t.Run("account mapping rewrites to arbitrary provider model", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"aGVsbG8="}]}`)),
		}}
		account := testOpenAIImageImagesAPIKeyAccount(map[string]any{
			"gpt-image-2": "doubao-seedream-5-0-pro-260628",
		})
		account.Credentials["base_url"] = "https://ark.example.test/api/v3"

		result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageToImages(context.Background(), c, account, &OpenAIImageTask{
			Downstream:  OpenAIImageProtocolImages,
			Model:       "gpt-image-2",
			Prompt:      "draw a cat",
			Endpoint:    openAIImagesGenerationsEndpoint,
			ContentType: "application/json",
			Body:        []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`),
			N:           1,
		}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotNil(t, upstream.lastReq)
		require.Equal(t, "/api/v3/images/generations", upstream.lastReq.URL.Path)
		require.Equal(t, "doubao-seedream-5-0-pro-260628", gjson.GetBytes(upstream.lastBody, "model").String())
		require.Equal(t, "doubao-seedream-5-0-pro-260628", result.UpstreamModel)
		require.Equal(t, "gpt-image-2", result.Model)
	})

	t.Run("bodyless request rejects missing prompt", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		result, err := (&OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{}}).ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Model:      "gpt-image-2",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "prompt is required")
	})

	t.Run("bodyless edit request is rejected", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesEditsEndpoint, bytes.NewReader(nil))

		result, err := (&OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{}}).ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Model:      "gpt-image-2",
			Prompt:     "edit this image",
			Endpoint:   openAIImagesEditsEndpoint,
			N:          1,
		}, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "original images request body is required")
	})

	t.Run("bodyless structured requests are rejected before upstream", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*OpenAIImageTask)
		}{
			{
				name: "input image urls",
				mutate: func(task *OpenAIImageTask) {
					task.InputImageURLs = []string{"https://example.com/source.png"}
				},
			},
			{
				name: "uploads",
				mutate: func(task *OpenAIImageTask) {
					task.Uploads = []OpenAIImagesUpload{{FileName: "source.png", ContentType: "image/png", Data: []byte("png")}}
				},
			},
			{
				name: "mask url",
				mutate: func(task *OpenAIImageTask) {
					task.MaskImageURL = "https://example.com/mask.png"
				},
			},
			{
				name: "mask upload",
				mutate: func(task *OpenAIImageTask) {
					task.MaskUpload = &OpenAIImagesUpload{FileName: "mask.png", ContentType: "image/png", Data: []byte("mask")}
				},
			},
			{
				name: "reference inputs",
				mutate: func(task *OpenAIImageTask) {
					task.referenceInputs = []openAIReferenceInput{{FieldName: "image", Value: "data:image/png;base64,AAAA"}}
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))
				upstream := &httpUpstreamRecorder{}
				task := &OpenAIImageTask{
					Downstream: OpenAIImageProtocolImages,
					Model:      "gpt-image-2",
					Prompt:     "draw a cat",
					Endpoint:   openAIImagesGenerationsEndpoint,
					N:          1,
				}
				tc.mutate(task)

				result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), task, "")
				require.Nil(t, result)
				require.ErrorContains(t, err, "original images request body is required")
				require.Nil(t, upstream.lastReq)
				require.Empty(t, rec.Body.String())
			})
		}
	})

	t.Run("sse success builds minimal request and collects completed images", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_native_sse"},
			},
			Body: io.NopCloser(strings.NewReader(
				"data: {\"type\":\"image_generation.started\"}\n\n" +
					"data: {\"type\":\"image_generation.completed\",\"b64_json\":\"aGVsbG8=\",\"revised_prompt\":\"draw a cat\",\"output_format\":\"png\"}\n\n" +
					"data: {\"type\":\"image_generation.completed\",\"url\":\"data:image/webp;base64,d29ybGQ=\",\"revised_prompt\":\"draw a dog\",\"usage\":{\"input_tokens\":5,\"output_tokens\":9,\"input_tokens_details\":{\"cached_tokens\":2},\"output_tokens_details\":{\"image_tokens\":4}}}\n\n" +
					"data: [DONE]\n\n",
			)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			Size:           "1024x1024",
			ExplicitSize:   true,
			Quality:        "medium",
			N:              2,
			Stream:         true,
			ResponseFormat: "url",
		}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, "application/json", upstream.lastReq.Header.Get("Content-Type"))
		require.Equal(t, "gpt-image-2", gjson.GetBytes(upstream.lastBody, "model").String())
		require.Equal(t, "draw a cat", gjson.GetBytes(upstream.lastBody, "prompt").String())
		require.Equal(t, int64(2), gjson.GetBytes(upstream.lastBody, "n").Int())
		require.Equal(t, "1024x1024", gjson.GetBytes(upstream.lastBody, "size").String())
		require.False(t, gjson.GetBytes(upstream.lastBody, "response_format").Exists())
		require.True(t, gjson.GetBytes(upstream.lastBody, "stream").Bool())
		require.Empty(t, rec.Body.String())
		require.Equal(t, "req_native_sse", result.RequestID)
		require.Equal(t, OpenAIImageProtocolImages, result.UpstreamProtocol)
		require.Equal(t, openAIImagesGenerationsEndpoint, result.UpstreamEndpoint)
		require.Equal(t, "gpt-image-2", result.Model)
		require.Equal(t, "gpt-image-2", result.UpstreamModel)
		require.Equal(t, OpenAIUsage{InputTokens: 5, OutputTokens: 9, CacheReadInputTokens: 2, TextInputTokens: 5, TextOutputTokens: 5, ImageOutputTokens: 4}, result.Usage)
		require.Equal(t, 2, result.ImageCount)
		require.Equal(t, "1K", result.ImageSize)
		require.NotNil(t, result.ReasoningEffort)
		require.Equal(t, "medium", *result.ReasoningEffort)
		require.NotNil(t, result.FirstTokenMs)
		require.GreaterOrEqual(t, *result.FirstTokenMs, 0)
		require.GreaterOrEqual(t, result.Duration, time.Duration(0))
		require.Len(t, result.Images, 2)
		require.Equal(t, "aGVsbG8=", result.Images[0].B64JSON)
		require.Equal(t, "draw a cat", result.Images[0].RevisedPrompt)
		require.Equal(t, "png", result.Images[0].OutputFormat)
		require.Equal(t, "image/png", result.Images[0].MIMEType)
		require.Equal(t, "data:image/webp;base64,d29ybGQ=", result.Images[1].URL)
		require.Equal(t, "d29ybGQ=", result.Images[1].B64JSON)
		require.Equal(t, "draw a dog", result.Images[1].RevisedPrompt)
		require.Equal(t, "webp", result.Images[1].OutputFormat)
		require.Equal(t, "image/webp", result.Images[1].MIMEType)
	})

	t.Run("responses fallback json without final image returns structured failover error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))
		header := http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_empty_images_json"},
			"X-Upstream":   []string{"first"},
		}
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader(`{"created":1710000000,"data":[],"usage":{"input_tokens":1,"output_tokens":0}}`)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream:   OpenAIImageProtocolResponses,
			Model:        "gpt-image-2",
			RequestModel: "gpt-image-2",
			Prompt:       "draw a cat",
			Endpoint:     openAIImagesGenerationsEndpoint,
			N:            1,
		}, "")

		require.Nil(t, result)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
		require.True(t, failoverErr.SafeToFailoverAfterWrite)
		require.Equal(t, "req_empty_images_json", failoverErr.UpstreamRequestID)
		require.Equal(t, openAIImagesGenerationsEndpoint, failoverErr.UpstreamEndpoint)
		require.Equal(t, "req_empty_images_json", failoverErr.ResponseHeaders.Get("X-Request-Id"))
		require.Equal(t, "first", failoverErr.ResponseHeaders.Get("X-Upstream"))
		require.Contains(t, string(failoverErr.ResponseBody), `"code":"no_image_output"`)
		var upstreamErr *OpenAIImagesUpstreamError
		require.ErrorAs(t, err, &upstreamErr)
		require.Equal(t, "no_image_output", upstreamErr.Code)
		require.Equal(t, "req_empty_images_json", upstreamErr.UpstreamRequestID)
		require.Equal(t, openAIImagesGenerationsEndpoint, upstreamErr.UpstreamEndpoint)
		header.Set("X-Upstream", "mutated")
		require.Equal(t, "first", failoverErr.ResponseHeaders.Get("X-Upstream"))
	})

	t.Run("responses fallback sse server error returns structured failover error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_sse_header"},
			},
			Body: io.NopCloser(strings.NewReader(
				"event: response.failed\n" +
					`data: {"type":"response.failed","response":{"id":"resp_sse_failed","status":"failed","error":{"type":"server_error","code":"server_error","message":"image generation unavailable"}}}` + "\n\n",
			)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream:   OpenAIImageProtocolResponses,
			Model:        "gpt-image-2",
			RequestModel: "gpt-image-2",
			Prompt:       "draw a cat",
			Endpoint:     openAIImagesGenerationsEndpoint,
			N:            1,
			Stream:       true,
		}, "")

		require.Nil(t, result)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
		require.Equal(t, "resp_sse_failed", failoverErr.UpstreamRequestID)
		require.Equal(t, "req_sse_header", failoverErr.ResponseHeaders.Get("X-Request-Id"))
		require.Equal(t, openAIImagesGenerationsEndpoint, failoverErr.UpstreamEndpoint)
		var upstreamErr *OpenAIImagesUpstreamError
		require.ErrorAs(t, err, &upstreamErr)
		require.Equal(t, "server_error", upstreamErr.Code)
		require.Equal(t, "resp_sse_failed", upstreamErr.UpstreamRequestID)
	})

	t.Run("responses fallback sse moderation failure does not fail over", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"X-Request-Id": []string{"req_moderation_header"},
			},
			Body: io.NopCloser(strings.NewReader(
				`event: response.failed` + "\n" +
					`data: {"type":"response.failed","id":"resp_moderation","error":{"type":"image_generation_user_error","code":"moderation_blocked","message":"prompt rejected by moderation"}}` + "\n\n",
			)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream:   OpenAIImageProtocolResponses,
			Model:        "gpt-image-2",
			RequestModel: "gpt-image-2",
			Prompt:       "draw a cat",
			Endpoint:     openAIImagesGenerationsEndpoint,
			N:            1,
			Stream:       true,
		}, "")

		require.Nil(t, result)
		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(err, &failoverErr))
		var upstreamErr *OpenAIImagesUpstreamError
		require.ErrorAs(t, err, &upstreamErr)
		require.Equal(t, http.StatusBadRequest, upstreamErr.StatusCode)
		require.Equal(t, "moderation_blocked", upstreamErr.Code)
		require.Equal(t, "resp_moderation", upstreamErr.UpstreamRequestID)
		require.Equal(t, "req_moderation_header", upstreamErr.ResponseHeaders.Get("X-Request-Id"))
		require.Equal(t, openAIImagesGenerationsEndpoint, upstreamErr.UpstreamEndpoint)
	})

	t.Run("failover http error returns typed error and closes body", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		body := &trackingReadCloser{Reader: strings.NewReader(`{"error":{"type":"rate_limit_exceeded","code":"rate_limit_exceeded","message":"rate limited"}}`)}
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_native_rate_limit"},
			},
			Body: body,
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream:  OpenAIImageProtocolImages,
			Model:       "gpt-image-2",
			Prompt:      "draw a cat",
			Endpoint:    openAIImagesGenerationsEndpoint,
			ContentType: "application/json",
			Body:        []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`),
			N:           1,
		}, "")
		require.Nil(t, result)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
		require.False(t, failoverErr.RetryableOnSameAccount)
		require.JSONEq(t, `{"error":{"type":"rate_limit_exceeded","code":"rate_limit_exceeded","message":"rate limited"}}`, string(failoverErr.ResponseBody))
		var upstreamErr *OpenAIImagesUpstreamError
		require.ErrorAs(t, err, &upstreamErr)
		require.Equal(t, http.StatusTooManyRequests, upstreamErr.StatusCode)
		require.Equal(t, "rate_limit_exceeded", upstreamErr.Code)
		require.Equal(t, "rate limited", upstreamErr.Message)
		require.Equal(t, "req_native_rate_limit", upstreamErr.UpstreamRequestID)
		require.True(t, body.closed)
		require.Empty(t, rec.Body.String())
	})

	t.Run("ordinary non failover 400 keeps plain error contract and closes body", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		body := &trackingReadCloser{Reader: strings.NewReader(`{"error":{"message":"invalid prompt"}}`)}
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       body,
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream:  OpenAIImageProtocolImages,
			Model:       "gpt-image-2",
			Prompt:      "draw a cat",
			Endpoint:    openAIImagesGenerationsEndpoint,
			ContentType: "application/json",
			Body:        []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`),
			N:           1,
		}, "")
		require.Nil(t, result)
		require.EqualError(t, err, "upstream returned status 400: invalid prompt")
		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(err, &failoverErr))
		require.True(t, body.closed)
		require.Empty(t, rec.Body.String())
	})

	t.Run("native client keeps structured non failover error and closes body", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))
		c.Request.Header.Set("X-Codex-Image-Turn-Id", "native-turn")
		body := &trackingReadCloser{Reader: strings.NewReader(`{"error":{"type":"invalid_request_error","code":"native_route_rejected","message":"invalid prompt","param":"prompt"}}`)}
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req_native_error"}},
			Body:       body,
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}
		result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream:  OpenAIImageProtocolImages,
			Model:       "gpt-image-2",
			Prompt:      "draw a cat",
			Endpoint:    openAIImagesGenerationsEndpoint,
			ContentType: "application/json",
			Body:        []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`),
			N:           1,
		}, "")
		require.Nil(t, result)
		var upstreamErr *OpenAIImagesUpstreamError
		require.ErrorAs(t, err, &upstreamErr)
		require.Equal(t, http.StatusBadRequest, upstreamErr.StatusCode)
		require.Equal(t, "invalid_request_error", upstreamErr.ErrorType)
		require.Equal(t, "native_route_rejected", upstreamErr.Code)
		require.Equal(t, "invalid prompt", upstreamErr.Message)
		require.Equal(t, "prompt", upstreamErr.Param)
		require.Equal(t, "req_native_error", upstreamErr.UpstreamRequestID)
		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(err, &failoverErr))
		require.True(t, body.closed)
		require.Empty(t, rec.Body.String())
	})

	t.Run("upstream with no image output returns error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
			},
			Body: io.NopCloser(strings.NewReader(`{"created":1710000000,"data":[{"revised_prompt":"draw a cat"}],"usage":{"input_tokens":1,"output_tokens":2}}`)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "image output")
		require.Empty(t, rec.Body.String())
	})
}

func TestForwardOpenAIImageToImagesResponsesFormats(t *testing.T) {
	for _, test := range []struct {
		name, format string
		edit         bool
	}{
		{name: "GIF generation", format: "gif"},
		{name: "GIF edit", format: "gif", edit: true},
		{name: "SVG generation", format: "svg"},
	} {
		t.Run(test.name, func(t *testing.T) {
			options := `"output_format":"svg","svg":{"model":"author","reasoning":{"effort":"high"}}`
			data := []byte(openAIImageSpecialFormatsSVGFixture)
			if test.format == "gif" {
				options = `"output_format":"gif","frame_count":9,"frame_duration_ms":200`
				data = openAIImageSpecialFormatsGIF(t, 2)
			}
			input := `"draw"`
			if test.edit {
				input = `[{"role":"user","content":[{"type":"input_text","text":"animate"},{"type":"input_image","image_url":"data:image/png;base64,` + openAIImagesTestPNGBase64 + `"}]}]`
			}
			body := []byte(`{"model":"gpt-image-2","stream":true,"input":` + input + `,"tools":[{"type":"image_generation","partial_images":2,` + options + `}]}`)
			task, err := ParseOpenAIResponsesImageTask(body)
			require.NoError(t, err)
			encoded := base64.StdEncoding.EncodeToString(data)
			upstream := &httpUpstreamRecorder{resp: codexImageTestResponse(http.StatusOK, `{"output_format":"`+test.format+`","data":[{"b64_json":"`+encoded+`"}],"usage":{"input_tokens":3,"output_tokens":5}}`, "application/json")}
			svc := &OpenAIGatewayService{httpUpstream: upstream}
			account := testOpenAIImageImagesAPIKeyAccount(nil)
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
			require.NoError(t, err)
			require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)
			c, rec := newOpenAIImagesTestContext(t, body)
			c.Request.URL.Path = openAIImageResponsesUpstreamEndpoint
			result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, account, task, plan, "")
			require.NoError(t, err)
			require.Len(t, upstream.requests, 1)
			if test.edit {
				require.Equal(t, openAIImagesEditsEndpoint, upstream.lastReq.URL.Path)
				request := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(upstream.lastBody))
				request.Header.Set("Content-Type", upstream.lastReq.Header.Get("Content-Type"))
				require.NoError(t, request.ParseMultipartForm(1<<20))
				defer request.MultipartForm.RemoveAll()
				require.Equal(t, "gif", request.FormValue("output_format"))
				require.Equal(t, "9", request.FormValue("frame_count"))
				require.Equal(t, "200", request.FormValue("frame_duration_ms"))
				for _, field := range []string{"stream", "partial_images", "output_compression"} {
					require.NotContains(t, request.MultipartForm.Value, field)
				}
			} else {
				require.Equal(t, openAIImagesGenerationsEndpoint, upstream.lastReq.URL.Path)
				require.Equal(t, test.format, gjson.GetBytes(upstream.lastBody, "output_format").String())
				for _, field := range []string{"stream", "partial_images", "output_compression"} {
					require.False(t, gjson.GetBytes(upstream.lastBody, field).Exists(), field)
				}
				if test.format == "svg" {
					require.Equal(t, "author", gjson.GetBytes(upstream.lastBody, "svg.model").String())
				}
			}
			require.Equal(t, 1, result.ImageCount)
			var output string
			for _, event := range parseOpenAIImageTestSSEEvents(rec.Body.String()) {
				if event.Name == "response.output_item.done" {
					output = gjson.Get(event.Data, "item.result").String()
					require.Equal(t, test.format, gjson.Get(event.Data, "item.output_format").String())
				}
			}
			require.Equal(t, encoded, output)
			require.Equal(t, 3, result.Usage.InputTokens)
			require.Equal(t, 5, result.Usage.OutputTokens)
			require.Contains(t, rec.Body.String(), encoded)
			require.Equal(t, 1, strings.Count(rec.Body.String(), "event: response.completed"))
			require.NotContains(t, rec.Body.String(), "event: response.failed")
		})
	}
}

func TestForwardOpenAIImageToImages_ResponseFormat(t *testing.T) {
	for _, tc := range []struct {
		name           string
		requestModel   string
		upstreamModel  string
		endpoint       string
		responseFormat string
		upstreamFormat string
	}{
		{name: "alias to gpt generation url", requestModel: "image-alias", upstreamModel: "gpt-image-2", endpoint: openAIImagesGenerationsEndpoint, responseFormat: "url"},
		{name: "alias to gpt json edit base64", requestModel: "image-alias", upstreamModel: "gpt-image-2", endpoint: openAIImagesEditsEndpoint, responseFormat: "b64_json"},
		{name: "gpt to dall-e generation url", requestModel: "gpt-image-2", upstreamModel: "dall-e-3", endpoint: openAIImagesGenerationsEndpoint, responseFormat: "url", upstreamFormat: "url"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := map[string]any{
				"model": tc.requestModel, "prompt": "draw", "response_format": tc.responseFormat,
				"extension": map[string]any{"keep": true},
			}
			if tc.endpoint == openAIImagesEditsEndpoint {
				payload["images"] = []map[string]string{{"image_url": "data:image/png;base64,aW1hZ2U="}}
			}
			requestBody, err := json.Marshal(payload)
			require.NoError(t, err)
			c, rec := newOpenAIImagesTestContext(t, requestBody)
			c.Request.URL.Path = tc.endpoint
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"aGVsbG8="}]}`)),
			}}
			task := &OpenAIImageTask{
				Downstream: OpenAIImageProtocolImages, Model: tc.requestModel, Prompt: "draw",
				Endpoint: tc.endpoint, ContentType: "application/json", ResponseFormat: tc.responseFormat,
				Body: append([]byte(nil), requestBody...),
			}
			account := testOpenAIImageImagesAPIKeyAccount(map[string]any{tc.requestModel: tc.upstreamModel})
			result, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageToImages(context.Background(), c, account, task, "")
			require.NoError(t, err)
			require.Equal(t, tc.upstreamModel, gjson.GetBytes(upstream.lastBody, "model").String())
			require.Equal(t, tc.upstreamFormat, gjson.GetBytes(upstream.lastBody, "response_format").String())
			require.Equal(t, tc.upstreamFormat != "", gjson.GetBytes(upstream.lastBody, "response_format").Exists())
			require.True(t, gjson.GetBytes(upstream.lastBody, "extension.keep").Bool())
			if tc.endpoint == openAIImagesEditsEndpoint {
				require.Equal(t, "data:image/png;base64,aW1hZ2U=", gjson.GetBytes(upstream.lastBody, "images.0.image_url").String())
			}
			require.Equal(t, requestBody, task.Body)
			require.Equal(t, tc.responseFormat, task.ResponseFormat)
			require.NoError(t, WriteOpenAIImageImagesEgress(c, task, result))
			if tc.responseFormat == "url" {
				require.Equal(t, "data:image/png;base64,aGVsbG8=", gjson.GetBytes(rec.Body.Bytes(), "data.0.url").String())
				require.False(t, gjson.GetBytes(rec.Body.Bytes(), "data.0.b64_json").Exists())
			} else {
				require.Equal(t, "aGVsbG8=", gjson.GetBytes(rec.Body.Bytes(), "data.0.b64_json").String())
				require.False(t, gjson.GetBytes(rec.Body.Bytes(), "data.0.url").Exists())
			}
		})
	}
}

func TestBuildOpenAIImagesUpstreamBody_MultipartResponseFormat(t *testing.T) {
	var original bytes.Buffer
	writer := multipart.NewWriter(&original)
	for _, field := range []struct{ name, value string }{
		{"model", "gpt-image-2"}, {"prompt", "  edit unchanged  "}, {"response_format", "url"},
		{"vendor_option", "first"}, {"vendor_option", "second"},
	} {
		require.NoError(t, writer.WriteField(field.name, field.value))
	}
	file, err := writer.CreateFormFile("image", "source.bin")
	require.NoError(t, err)
	image := []byte{0, 0xff, '\r', '\n', 0x80, 'i', 'm', 'a', 'g', 'e'}
	_, err = file.Write(image)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	for _, model := range []string{"gpt-image-2", "dall-e-2"} {
		t.Run(model, func(t *testing.T) {
			parsed := &OpenAIImagesRequest{
				Model: "gpt-image-2", Prompt: "edit unchanged", ResponseFormat: "url",
				Endpoint: openAIImagesEditsEndpoint, ContentType: writer.FormDataContentType(),
				Body: append([]byte(nil), original.Bytes()...),
			}
			body, contentType, err := (&OpenAIGatewayService{}).buildOpenAIImageImagesUpstreamBody(context.Background(), nil, parsed, model)
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, parsed.Endpoint, bytes.NewReader(body))
			req.Header.Set("Content-Type", contentType)
			require.NoError(t, req.ParseMultipartForm(1<<20))
			t.Cleanup(func() { _ = req.MultipartForm.RemoveAll() })
			if model == "gpt-image-2" {
				require.NotContains(t, req.MultipartForm.Value, "response_format")
			} else {
				require.Equal(t, "url", req.FormValue("response_format"))
			}
			require.Equal(t, model, req.FormValue("model"))
			require.Equal(t, "  edit unchanged  ", req.FormValue("prompt"))
			require.Equal(t, []string{"first", "second"}, req.MultipartForm.Value["vendor_option"])
			require.Len(t, req.MultipartForm.File["image"], 1)
			upload := req.MultipartForm.File["image"][0]
			require.Equal(t, "source.bin", upload.Filename)
			require.Equal(t, "application/octet-stream", upload.Header.Get("Content-Type"))
			file, err := upload.Open()
			require.NoError(t, err)
			defer file.Close()
			data, err := io.ReadAll(file)
			require.NoError(t, err)
			require.Equal(t, image, data)
			require.Equal(t, original.Bytes(), parsed.Body)
			require.Equal(t, "url", parsed.ResponseFormat)
		})
	}
}

func TestBuildOpenAIImagesUpstreamBodyNativeFileResponseFormat(t *testing.T) {
	for _, withImage := range []bool{false, true} {
		for _, format := range []string{"", "url", "b64_json"} {
			t.Run(fmt.Sprintf("image=%t/format=%s", withImage, format), func(t *testing.T) {
				parsed := &OpenAIImagesRequest{
					Model: "gpt-image-2", Prompt: "draw", ResponseFormat: format,
					Endpoint: openAIImagesGenerationsEndpoint, ContentType: "application/json",
					referenceInputs: []openAIReferenceInput{{FieldName: "file", FileName: "notes.txt", Value: "data:text/plain;base64,bm90ZXM="}},
				}
				if withImage {
					parsed.Endpoint = openAIImagesEditsEndpoint
					parsed.referenceInputs = append(parsed.referenceInputs, openAIReferenceInput{FieldName: "image", Value: "data:image/png;base64," + base64.StdEncoding.EncodeToString(testFireFlyPNGBytes(t))})
				}
				svc := &OpenAIGatewayService{}
				task, err := OpenAIImagesRequestToTask(parsed, nil)
				require.NoError(t, err)
				require.Equal(t, OpenAIImageProtocolImages, task.Downstream)
				require.True(t, openAIImageTaskHasFileReference(task))
				body, contentType, err := svc.buildOpenAIImageImagesUpstreamBody(context.Background(), task, parsed, "mapped-model")
				require.NoError(t, err)
				if withImage {
					req := httptest.NewRequest(http.MethodPost, parsed.Endpoint, bytes.NewReader(body))
					req.Header.Set("Content-Type", contentType)
					require.NoError(t, req.ParseMultipartForm(1<<20))
					t.Cleanup(func() { _ = req.MultipartForm.RemoveAll() })
					require.Equal(t, format, req.FormValue("response_format"))
					_, exists := req.MultipartForm.Value["response_format"]
					require.Equal(t, format != "", exists)
					require.Len(t, req.MultipartForm.File["image"], 1)
				} else {
					require.Equal(t, format, gjson.GetBytes(body, "response_format").String())
					require.Equal(t, format != "", gjson.GetBytes(body, "response_format").Exists())
				}
				require.Equal(t, format, parsed.ResponseFormat)
				require.Equal(t, format, task.ResponseFormat)
			})
		}
	}
}

func TestBuildOpenAIResponsesImagesBridgeResponseFormat(t *testing.T) {
	for _, tc := range []struct {
		name           string
		model          string
		edit           bool
		format         string
		upstreamFormat string
	}{
		{name: "gpt generation default", model: "gpt-image-2"},
		{name: "gpt generation url", model: "gpt-image-2", format: "url"},
		{name: "gpt edit base64", model: "gpt-image-2", edit: true, format: "b64_json"},
		{name: "dall-e generation default", model: "dall-e-3", upstreamFormat: "b64_json"},
		{name: "dall-e generation url", model: "dall-e-3", format: "url", upstreamFormat: "url"},
		{name: "dall-e edit base64", model: "dall-e-2", edit: true, format: "b64_json", upstreamFormat: "b64_json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", Prompt: "draw", ResponseFormat: tc.format}
			if tc.edit {
				task.referenceInputs = []openAIReferenceInput{{FieldName: "image", Value: "data:image/png;base64,aW1hZ2U="}}
			}
			parsed := task.ToImagesRequest()
			body, contentType, err := (&OpenAIGatewayService{}).buildOpenAIResponsesImagesBridgeBody(context.Background(), task, parsed, tc.model)
			require.NoError(t, err)
			if tc.edit {
				req := httptest.NewRequest(http.MethodPost, openAIImagesEditsEndpoint, bytes.NewReader(body))
				req.Header.Set("Content-Type", contentType)
				require.NoError(t, req.ParseMultipartForm(1<<20))
				t.Cleanup(func() { _ = req.MultipartForm.RemoveAll() })
				require.Equal(t, tc.upstreamFormat, req.FormValue("response_format"))
				_, exists := req.MultipartForm.Value["response_format"]
				require.Equal(t, tc.upstreamFormat != "", exists)
			} else {
				require.Equal(t, tc.upstreamFormat, gjson.GetBytes(body, "response_format").String())
				require.Equal(t, tc.upstreamFormat != "", gjson.GetBytes(body, "response_format").Exists())
			}
			require.Equal(t, tc.format, task.ResponseFormat)
			require.Equal(t, tc.format, parsed.ResponseFormat)
		})
	}
}

func TestBuildOpenAIImagesUpstreamPayload_ResponsesBridge(t *testing.T) {
	t.Run("generation json", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			RequestModel:   "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			Size:           "1024x1536",
			ExplicitSize:   true,
			Quality:        "high",
			N:              2,
			OutputFormat:   "png",
			ResponseFormat: "b64_json",
		}
		parsed := &OpenAIImagesRequest{
			Endpoint:       task.Endpoint,
			Model:          task.Model,
			RequestModel:   task.RequestModel,
			Prompt:         task.Prompt,
			N:              task.N,
			Size:           task.Size,
			ExplicitSize:   task.ExplicitSize,
			Quality:        task.Quality,
			OutputFormat:   task.OutputFormat,
			ResponseFormat: task.ResponseFormat,
		}

		body, contentType, err := (&OpenAIGatewayService{}).buildOpenAIResponsesImagesBridgeBody(context.Background(), task, parsed, "gpt-image-9")
		require.NoError(t, err)
		require.Equal(t, "application/json", contentType)
		var payload map[string]any
		require.NoError(t, json.Unmarshal(body, &payload))
		require.Equal(t, "gpt-image-9", payload["model"])
		require.Equal(t, "draw a cat", payload["prompt"])
		require.Equal(t, float64(2), payload["n"])
		require.Equal(t, "1024x1536", payload["size"])
		require.Equal(t, "high", payload["quality"])
		require.Equal(t, "png", payload["output_format"])
		require.NotContains(t, payload, "response_format")
	})

	t.Run("edit multipart materializes image and mask", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:   OpenAIImageProtocolResponses,
			Model:        "gpt-image-2",
			RequestModel: "gpt-image-2",
			Prompt:       "replace the sky",
			Endpoint:     openAIImagesEditsEndpoint,
			N:            1,
			referenceInputs: []openAIReferenceInput{
				{FieldName: "image", Value: "data:image/png;base64,aW1hZ2U="},
				{FieldName: "mask", Value: "data:image/png;base64,bWFzaw=="},
			},
			MaskImageURL: "data:image/png;base64,bWFzaw==",
		}
		parsed := &OpenAIImagesRequest{
			Endpoint:        task.Endpoint,
			Model:           task.Model,
			RequestModel:    task.RequestModel,
			Prompt:          task.Prompt,
			N:               task.N,
			InputImageURLs:  append([]string(nil), task.InputImageURLs...),
			MaskImageURL:    task.MaskImageURL,
			referenceInputs: append([]openAIReferenceInput(nil), task.referenceInputs...),
		}

		body, contentType, err := (&OpenAIGatewayService{}).buildOpenAIResponsesImagesBridgeBody(context.Background(), task, parsed, "gpt-image-9")
		require.NoError(t, err)
		mediaType, params, err := mime.ParseMediaType(contentType)
		require.NoError(t, err)
		require.Equal(t, "multipart/form-data", mediaType)

		reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
		fields := map[string]string{}
		files := map[string][]byte{}
		for {
			part, nextErr := reader.NextPart()
			if errors.Is(nextErr, io.EOF) {
				break
			}
			require.NoError(t, nextErr)
			data, readErr := io.ReadAll(part)
			require.NoError(t, readErr)
			if part.FileName() == "" {
				fields[part.FormName()] = string(data)
			} else {
				files[part.FormName()] = data
				require.Equal(t, "image/png", part.Header.Get("Content-Type"))
			}
		}
		require.Equal(t, "gpt-image-9", fields["model"])
		require.Equal(t, "replace the sky", fields["prompt"])
		require.Equal(t, "1", fields["n"])
		require.Equal(t, []byte("image"), files["image"])
		require.Equal(t, []byte("mask"), files["mask"])
	})

	t.Run("input file is bridged as an edits image part", func(t *testing.T) {
		task := &OpenAIImageTask{
			Downstream:   OpenAIImageProtocolResponses,
			Model:        "gpt-image-2",
			RequestModel: "gpt-image-2",
			Prompt:       "edit the uploaded image",
			Endpoint:     openAIImagesEditsEndpoint,
			N:            1,
			referenceInputs: []openAIReferenceInput{{
				FieldName: "file",
				Value:     "data:image/png;base64,aW1hZ2U=",
				FileName:  "source.png",
			}},
		}
		parsed := task.ToImagesRequest()
		require.NotNil(t, parsed)

		body, contentType, err := (&OpenAIGatewayService{}).buildOpenAIResponsesImagesBridgeBody(context.Background(), task, parsed, "gpt-image-9")
		require.NoError(t, err)
		_, params, err := mime.ParseMediaType(contentType)
		require.NoError(t, err)
		reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
		var imagePart *multipart.Part
		for {
			part, nextErr := reader.NextPart()
			if errors.Is(nextErr, io.EOF) {
				break
			}
			require.NoError(t, nextErr)
			if part.FormName() == "image" {
				imagePart = part
				break
			}
		}
		require.NotNil(t, imagePart)
		require.Equal(t, "source.png", imagePart.FileName())
		data, err := io.ReadAll(imagePart)
		require.NoError(t, err)
		require.Equal(t, []byte("image"), data)
	})
}

func TestResponsesImagesBridgeTextAttachments(t *testing.T) {
	dataURL := func(mimeType, content string) string {
		return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString([]byte(content))
	}
	jsonText := "{\n  \"name\": \"商品\", \"image\": \"https://example.com/not-downloaded.png\"\n}"
	for _, imageCount := range []int{0, 2, 9, 16} {
		t.Run(fmt.Sprintf("images=%d", imageCount), func(t *testing.T) {
			content := []any{
				map[string]any{"type": "input_file", "filename": "商品信息.json", "file_data": dataURL("application/json", jsonText)},
				map[string]any{"type": "input_file", "filename": "要求.txt", "file_data": dataURL("text/plain", "保持原色\n不要裁剪")},
				map[string]any{"type": "input_text", "text": "制作商品详情图"},
			}
			for i := 0; i < imageCount; i++ {
				content = append(content, map[string]any{"type": "input_image", "image_url": dataURL("image/png", fmt.Sprintf("\x89PNG\r\n\x1a\nimage-%d", i))})
			}
			// Duplicate image references remain deduplicated by Responses ingress.
			if imageCount > 0 {
				content = append(content, content[len(content)-1])
			}
			raw, err := json.Marshal(map[string]any{"model": "gpt-image-2", "instructions": "not part of the prompt", "input": []any{
				map[string]any{"role": "user", "content": "earlier prompt"},
				map[string]any{"role": "user", "content": content},
			}})
			require.NoError(t, err)
			task, err := ParseOpenAIResponsesImageTask(raw)
			require.NoError(t, err)
			parsed := task.ToImagesRequest()
			capability, err := validateOpenAIResponsesToImagesFallbackTask(task)
			require.NoError(t, err)
			require.Equal(t, imageCount, openAIResponsesImagesFallbackImageInputCount(task))
			expectedPrompt := "制作商品详情图"
			for attempt := 0; attempt < 2; attempt++ {
				body, contentType, err := (&OpenAIGatewayService{}).buildOpenAIResponsesImagesBridgeBody(context.Background(), task, parsed, "mapped-image-model")
				require.NoError(t, err)
				if imageCount == 0 {
					require.Equal(t, OpenAIEndpointCapabilityImagesGenerations, capability)
					require.Equal(t, openAIImagesGenerationsEndpoint, parsed.Endpoint)
					require.Equal(t, "application/json", contentType)
					require.Equal(t, expectedPrompt, gjson.GetBytes(body, "prompt").String())
					require.Equal(t, "mapped-image-model", gjson.GetBytes(body, "model").String())
				} else {
					require.Equal(t, OpenAIEndpointCapabilityImagesEdits, capability)
					require.Equal(t, openAIImagesEditsEndpoint, parsed.Endpoint)
					_, params, err := mime.ParseMediaType(contentType)
					require.NoError(t, err)
					form, err := multipart.NewReader(bytes.NewReader(body), params["boundary"]).ReadForm(1 << 20)
					require.NoError(t, err)
					t.Cleanup(func() { _ = form.RemoveAll() })
					require.Equal(t, []string{expectedPrompt}, form.Value["prompt"])
					require.Equal(t, []string{"mapped-image-model"}, form.Value["model"])
					require.Len(t, form.File, 1)
					require.Len(t, form.File["image[]"], imageCount)
					for i, file := range form.File["image[]"] {
						reader, err := file.Open()
						require.NoError(t, err)
						data, err := io.ReadAll(reader)
						require.NoError(t, err)
						require.NoError(t, reader.Close())
						require.Equal(t, fmt.Sprintf("\x89PNG\r\n\x1a\nimage-%d", i), string(data))
					}
				}
			}
			require.Equal(t, "制作商品详情图", task.Prompt)
			require.Equal(t, task.Prompt, parsed.Prompt)
			require.Len(t, task.referenceInputs, imageCount+2)
			require.Equal(t, "file", task.referenceInputs[0].FieldName)
		})
	}
}

func TestForwardOpenAIImageToImages_TextAttachmentRouting(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, withImage := range []bool{false, true} {
		t.Run(fmt.Sprintf("image=%t", withImage), func(t *testing.T) {
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", Prompt: "draw", N: 1,
				referenceInputs: []openAIReferenceInput{{FieldName: "file", FileName: "商品信息.json", Value: "data:application/json;base64,e30="}},
			}
			var responses []*http.Response
			expectedEndpoint := openAIImagesGenerationsEndpoint
			if withImage {
				task.referenceInputs = append(task.referenceInputs, openAIReferenceInput{FieldName: "image", Value: "https://example.com/image.png"})
				responses = append(responses, &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/png"}}, Body: io.NopCloser(strings.NewReader("remote-image"))})
				expectedEndpoint = openAIImagesEditsEndpoint
			}
			responses = append(responses, &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"aW1hZ2U="}]}`))})
			upstream := &httpUpstreamRecorder{responses: responses}
			svc := &OpenAIGatewayService{httpUpstream: upstream}
			account := testOpenAIImageImagesAPIKeyAccount(nil)
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account, ResponsesImagesFallback: true})
			require.NoError(t, err)
			require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			result, err := svc.ForwardOpenAIImageToImages(context.Background(), c, account, task, "")
			require.NoError(t, err)
			require.Equal(t, expectedEndpoint, upstream.lastReq.URL.Path)
			require.Equal(t, expectedEndpoint, result.UpstreamEndpoint)
			if withImage {
				require.Equal(t, OpenAIEndpointCapabilityImagesEdits, plan.EndpointCapability)
				_, params, err := mime.ParseMediaType(upstream.lastReq.Header.Get("Content-Type"))
				require.NoError(t, err)
				form, err := multipart.NewReader(bytes.NewReader(upstream.lastBody), params["boundary"]).ReadForm(1 << 20)
				require.NoError(t, err)
				defer func() { _ = form.RemoveAll() }()
				require.Equal(t, []string{"draw"}, form.Value["prompt"])
				require.Len(t, form.File, 1)
				require.Len(t, form.File["image"], 1)
			} else {
				require.Equal(t, OpenAIEndpointCapabilityImagesGenerations, plan.EndpointCapability)
				require.Equal(t, "draw", gjson.GetBytes(upstream.lastBody, "prompt").String())
			}
			require.Equal(t, "draw", task.Prompt)
		})
	}
}

func TestResponsesImagesBridgeUploadedFiles(t *testing.T) {
	for _, tc := range []struct {
		name, mimeType, content, errorContains string
		images                                 int
	}{
		{name: "notes.txt", mimeType: "text/plain", content: "notes"},
		{name: "large.txt", mimeType: "text/plain", content: strings.Repeat("a", 33000)},
		{name: "empty.txt", mimeType: "text/plain"},
		{name: "blank.txt", mimeType: "text/plain", content: " \n\t"},
		{name: "image.json", mimeType: "image/png", content: "printable image bytes", images: 1},
		{name: "invalid.txt", mimeType: "text/plain", content: string([]byte{0xff, 0xfe}), errorContains: "UTF-8"},
		{name: "binary.txt", mimeType: "text/plain", content: "\x00\x01", errorContains: "binary"},
		{name: "doc.pdf", mimeType: "application/pdf", content: "%PDF-1.4", errorContains: "PDF"},
		{name: "disguised.txt", mimeType: "text/plain", content: "%PDF-1.4", errorContains: "PDF"},
		{name: "unknown.bin", mimeType: "application/octet-stream", content: "\x00\x01", errorContains: "binary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", Prompt: "draw", N: 1,
				Uploads: []OpenAIImagesUpload{{FieldName: "file", FileName: tc.name, ContentType: tc.mimeType, Data: []byte(tc.content)}},
			}
			capability, err := validateOpenAIResponsesToImagesFallbackTask(task)
			if tc.errorContains != "" {
				require.ErrorContains(t, err, tc.errorContains)
				_, _, err = (&OpenAIGatewayService{}).buildOpenAIResponsesImagesBridgeBody(context.Background(), task, task.ToImagesRequest(), "gpt-image-2")
				require.ErrorContains(t, err, tc.errorContains)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.images, openAIResponsesImagesFallbackImageInputCount(task))
			body, _, err := (&OpenAIGatewayService{}).buildOpenAIResponsesImagesBridgeBody(context.Background(), task, task.ToImagesRequest(), "gpt-image-2")
			require.NoError(t, err)
			if tc.images == 0 {
				require.Equal(t, OpenAIEndpointCapabilityImagesGenerations, capability)
				require.Equal(t, "draw", gjson.GetBytes(body, "prompt").String())
			} else {
				require.Equal(t, OpenAIEndpointCapabilityImagesEdits, capability)
				require.NotContains(t, string(body), "附加文件")
				require.Contains(t, string(body), tc.content)
			}
			require.Equal(t, "file", task.Uploads[0].FieldName)
		})
	}
}

func TestResponsesImagesBridgeInlineFileValidation(t *testing.T) {
	for _, tc := range []struct{ value, errorContains string }{
		{value: "data:text/plain;base64,"},
		{value: "data:text/plain;base64,IAo="},
		{value: "data:text/plain;base64", errorContains: "invalid data url"},
		{value: "data:text/plain;base64,!!!", errorContains: "invalid data url"},
		{value: "data:text/plain;base64,//4=", errorContains: "UTF-8"},
		{value: "data:application/pdf;base64,JVBERi0xLjQ=", errorContains: "PDF"},
		{value: "https://example.com/image.png", errorContains: "remote files"},
	} {
		t.Run(tc.value, func(t *testing.T) {
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", Prompt: "draw", N: 1,
				referenceInputs: []openAIReferenceInput{{FieldName: "file", FileName: "file.txt", Value: tc.value}},
			}
			body, _, err := (&OpenAIGatewayService{}).buildOpenAIResponsesImagesBridgeBody(context.Background(), task, task.ToImagesRequest(), "gpt-image-2")
			if tc.errorContains != "" {
				require.ErrorContains(t, err, tc.errorContains)
			} else {
				require.NoError(t, err)
				require.Equal(t, "draw", gjson.GetBytes(body, "prompt").String())
			}
		})
	}
	t.Run("retains text attachment limit", func(t *testing.T) {
		task := &OpenAIImageTask{Uploads: []OpenAIImagesUpload{{FieldName: "file", ContentType: "text/plain", Data: make([]byte, openAIImageMaxTextPartSize+1)}}}
		_, err := validateOpenAIResponsesToImagesFallbackTask(task)
		require.ErrorContains(t, err, "20MB")
	})
}

func TestResponsesImagesBridgeRejectsRemoteFilesWithoutAffectingNativeRoute(t *testing.T) {
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", Prompt: "draw", N: 1,
		referenceInputs: []openAIReferenceInput{{FieldName: "file", FileName: "notes.txt", Value: "https://example.com/notes.txt"}},
	}
	_, err := validateOpenAIResponsesToImagesFallbackTask(task)
	require.ErrorContains(t, err, "remote files are not supported")
	plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task})
	require.NoError(t, err)
	require.Equal(t, OpenAIImageProtocolResponses, plan.Upstream)
	_, err = PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, ResponsesImagesFallback: true})
	require.ErrorContains(t, err, "remote files are not supported")
}

func TestResolveOpenAIImageNativeAPIUpstreamModel(t *testing.T) {
	providerMappedAccount := testOpenAIImageImagesAPIKeyAccount(map[string]any{
		"gpt-image-2": "doubao-seedream-5-0-pro-260628",
	})
	unmatchedAccount := testOpenAIImageImagesAPIKeyAccount(map[string]any{
		"other-image": "doubao-seedream-5-0-pro-260628",
	})
	emptyMappedAccount := testOpenAIImageImagesAPIKeyAccount(map[string]any{
		"gpt-image-2": "   ",
	})

	require.Equal(t, "doubao-seedream-5-0-pro-260628", resolveOpenAIImageNativeAPIUpstreamModel(providerMappedAccount, "gpt-image-2"))
	require.Equal(t, "gpt-image-2", resolveOpenAIImageNativeAPIUpstreamModel(unmatchedAccount, "gpt-image-2"))
	require.Equal(t, "gpt-image-2", resolveOpenAIImageNativeAPIUpstreamModel(emptyMappedAccount, "gpt-image-2"))
}

func testOpenAIImageImagesAPIKeyAccount(mapping map[string]any) *Account {
	credentials := map[string]any{
		"api_key": "sk-native-test",
	}
	if mapping != nil {
		credentials["model_mapping"] = mapping
	}
	return &Account{
		ID:          401,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: credentials,
	}
}

func testOpenAIImageImagesOAuthAccount() *Account {
	return &Account{
		ID:          402,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "plus",
		},
	}
}
