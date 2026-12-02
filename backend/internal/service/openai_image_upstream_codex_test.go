package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func codexImageTestResponse(status int, body, contentType string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {contentType}, "X-Request-Id": {"native-id"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestImageUsagePresenceFormalRoute(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			usage := `"usage":{"input_tokens":100,"output_tokens":0,"input_tokens_details":{"text_tokens":100,"image_tokens":0},"output_tokens_details":{"image_tokens":0}}`
			body, contentType := `{"data":[{"b64_json":"aGVsbG8="}],`+usage+`}`, "application/json"
			if stream {
				body, contentType = "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"aGVsbG8=\","+usage+"}\n\n", "text/event-stream"
			}
			svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: codexImageTestResponse(200, body, contentType)}}
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesEditsEndpoint, Stream: stream, Uploads: []OpenAIImagesUpload{{Data: []byte("image"), Width: 1024, Height: 1024}}, MaskUpload: &OpenAIImagesUpload{Data: []byte("mask"), Width: 1024, Height: 1024}}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", task.Endpoint, nil)
			account := testOpenAIImageResponsesOAuthAccount()
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
			require.NoError(t, err)
			result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, account, task, plan, "")
			require.NoError(t, err)
			require.Equal(t, 100, result.Usage.InputTokens)
			require.Equal(t, 100, result.Usage.TextInputTokens)
			require.Zero(t, result.Usage.ImageInputTokens)
			require.Zero(t, result.Usage.OutputTokens)
			require.Zero(t, result.Usage.ImageOutputTokens)
		})
	}
}

func TestImageUsageSnapshotFormalRoutes(t *testing.T) {
	cases := []struct {
		name, events                           string
		input, output, text, imageIn, imageOut int
	}{
		{"two_sources", `{"type":"image_generation.completed","b64_json":"aGVsbG8=","data":{"usage":{"input_tokens":100,"output_tokens":0,"input_tokens_details":{"text_tokens":100,"image_tokens":0},"output_tokens_details":{"image_tokens":0}}},"usage":{"input_tokens":900,"output_tokens":900,"input_tokens_details":{"image_tokens":900}}}`, 100, 0, 100, 0, 0},
		{"invalid_nested_source", `{"type":"image_generation.completed","b64_json":"aGVsbG8=","data":{"usage":null},"usage":{"input_tokens":100,"output_tokens":9,"input_tokens_details":{"text_tokens":100,"image_tokens":0}}}`, 100, 9, 100, 0, 9},
		{"authoritative_zero", `{"type":"image_generation.completed","b64_json":"aGVsbG8=","usage":{"input_tokens":100,"output_tokens":90,"input_tokens_details":{"text_tokens":10,"image_tokens":90},"output_tokens_details":{"image_tokens":90}}}` + "\n" + `{"type":"image_generation.completed","b64_json":"aGVsbG8=","usage":{"input_tokens":0,"output_tokens":0,"input_tokens_details":{"text_tokens":0,"image_tokens":0},"output_tokens_details":{"image_tokens":0}}}`, 0, 0, 0, 0, 0},
		{"missing_breakdown", `{"type":"image_generation.completed","b64_json":"aGVsbG8=","usage":{"input_tokens":1,"output_tokens":9}}`, 1, 9, -1, 2112, 9},
		{"cache_breakdown", `{"type":"image_generation.completed","b64_json":"aGVsbG8=","usage":{"input_tokens":100,"input_tokens_details":{"text_tokens":20,"image_tokens":80,"cached_tokens":50,"cached_tokens_details":{"text_tokens":10,"image_tokens":40}},"output_tokens":200}}`, 100, 200, 20, 80, 200},
		{"sparse_after_zero", `{"type":"image_generation.completed","b64_json":"aGVsbG8=","usage":{"input_tokens":100,"output_tokens":0,"input_tokens_details":{"text_tokens":100,"image_tokens":0},"output_tokens_details":{"image_tokens":0}}}` + "\n" + `{"type":"image_generation.completed","b64_json":"aGVsbG8=","usage":{"output_tokens":9}}`, 100, 9, 100, 0, 0},
	}
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, tc := range cases {
			t.Run(string(protocol)+"/"+tc.name, func(t *testing.T) {
				var body string
				for _, event := range strings.Split(tc.events, "\n") {
					body += "data: " + event + "\n\n"
				}
				// Repeated snapshots must not accumulate usage.
				body += "data: " + strings.Split(tc.events, "\n")[len(strings.Split(tc.events, "\n"))-1] + "\n\n"
				if protocol == OpenAIImageProtocolResponses {
					body += "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n"
				}
				svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: codexImageTestResponse(200, body, "text/event-stream")}}
				task := &OpenAIImageTask{Downstream: protocol, Model: "gpt-image-2", Prompt: "draw a cat", Endpoint: openAIImagesEditsEndpoint, Stream: true, Uploads: []OpenAIImagesUpload{{Data: []byte("image"), Width: 1024, Height: 1024}}, MaskUpload: &OpenAIImagesUpload{Data: []byte("mask"), Width: 1024, Height: 1024}}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest("POST", task.Endpoint, nil)
				account := testOpenAIImageResponsesOAuthAccount()
				plan := OpenAIImageRoutePlan{Downstream: protocol, Upstream: protocol}
				result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, account, task, plan, "")
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, tc.input, result.Usage.InputTokens)
				require.Equal(t, tc.output, result.Usage.OutputTokens)
				if tc.text >= 0 {
					require.Equal(t, tc.text, result.Usage.TextInputTokens)
				} else {
					require.Positive(t, result.Usage.TextInputTokens)
				}
				require.Equal(t, tc.imageIn, result.Usage.ImageInputTokens)
				require.Equal(t, tc.imageOut, result.Usage.ImageOutputTokens)
				require.False(t, result.ResponsesFinalUsageCaptured)
				if tc.name == "cache_breakdown" {
					require.Equal(t, 50, result.Usage.CacheReadInputTokens)
					require.Equal(t, 40, result.Usage.ImageCacheReadTokens)
				}
			})
		}
	}
}

func TestImageUsageBufferedFormalRoutes(t *testing.T) {
	for _, apiKey := range []bool{false, true} {
		for _, streamBody := range []bool{false, true} {
			t.Run(fmt.Sprintf("apikey=%v/sse=%v", apiKey, streamBody), func(t *testing.T) {
				usage := `"usage":{"input_tokens":100,"output_tokens":0,"input_tokens_details":{"text_tokens":100,"image_tokens":0},"output_tokens_details":{"image_tokens":0}}`
				body, contentType := `{"data":[{"b64_json":"aGVsbG8="}],`+usage+`}`, "application/json"
				account := testOpenAIImageImagesAPIKeyAccount(nil)
				protocol := OpenAIImageProtocolImages
				if !apiKey {
					account = testOpenAIImageResponsesOAuthAccount()
					protocol = OpenAIImageProtocolResponses
					body = `{"output":[{"type":"image_generation_call","result":"aGVsbG8="}],` + usage + `}`
				}
				if streamBody {
					body, contentType = "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"aGVsbG8=\","+usage+"}\n\n", "text/event-stream"
					if !apiKey {
						body += "data: {\"type\":\"response.completed\",\"response\":{\"output\":[{\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\"}]," + usage + "}}\n\n"
					}
				}
				svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: codexImageTestResponse(200, body, contentType)}}
				task := &OpenAIImageTask{Body: []byte(`{"model":"gpt-image-2","prompt":"draw","image":"data:image/png;base64,aGVsbG8="}`), ContentType: "application/json", Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesEditsEndpoint, Uploads: []OpenAIImagesUpload{{Data: []byte("image"), Width: 64, Height: 64}}, MaskUpload: &OpenAIImagesUpload{Data: []byte("mask"), Width: 64, Height: 64}}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest("POST", task.Endpoint, nil)
				result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, account, task, OpenAIImageRoutePlan{Downstream: OpenAIImageProtocolImages, Upstream: protocol}, "")
				require.NoError(t, err)
				require.Equal(t, 100, result.Usage.InputTokens)
				require.Equal(t, 100, result.Usage.TextInputTokens)
				require.Zero(t, result.Usage.ImageInputTokens)
				require.Zero(t, result.Usage.OutputTokens)
				require.Zero(t, result.Usage.ImageOutputTokens)
			})
		}
	}
}

func TestCodexImageLoggedDimensions(t *testing.T) {
	for _, size := range []string{"", "auto", "1024x1024"} {
		t.Run("size="+size, func(t *testing.T) {
			body := `{"data":[{"b64_json":"` + excelImageTestPNGBase64 + `","size":"2048x2048"},{"b64_json":"aGVsbG8="}],"usage":{"input_tokens":3,"output_tokens":5}}`
			svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: codexImageTestResponse(200, body, "application/json")}}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", openAIImagesGenerationsEndpoint, nil)
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Size: size, N: 2}
			result, err := svc.forwardOpenAIImageToCodexImages(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), task, "")
			require.NoError(t, err)
			require.Equal(t, size, result.ImageInputSize)
			require.True(t, result.imageInputSizeCaptured)
			require.Equal(t, []string{"1x1", ""}, result.ImageOutputSizes)
			require.Equal(t, 2, result.ImageCount)
			require.Equal(t, 3, result.Usage.InputTokens)
			require.Equal(t, 5, result.Usage.OutputTokens)
			require.Zero(t, result.Images[0].Width)
			require.Zero(t, result.Images[0].Height)
		})
	}
}

func TestCodexImageStreamingLoggedDimensions(t *testing.T) {
	for _, size := range []string{"", "1024x1024"} {
		t.Run("size="+size, func(t *testing.T) {
			body := "data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"" + excelImageTestPNGBase64 + "\"}\n\n" +
				"data: {\"type\":\"image_generation.completed\",\"b64_json\":\"" + excelImageTestPNGBase64 + "\",\"size\":\"2048x2048\"}\n\n" +
				"data: {\"type\":\"image_generation.completed\",\"b64_json\":\"aGVsbG8=\",\"usage\":{\"input_tokens\":3,\"output_tokens\":5}}\n\n" +
				"data: [DONE]\n\n"
			svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: codexImageTestResponse(200, body, "text/event-stream")}}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", openAIImagesGenerationsEndpoint, nil)
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Size: size, N: 2, Stream: true}
			result, err := svc.forwardOpenAIImageToCodexImages(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), task, "")
			require.NoError(t, err)
			require.Equal(t, size, result.ImageInputSize)
			require.True(t, result.imageInputSizeCaptured)
			require.Equal(t, []string{"1x1", ""}, result.ImageOutputSizes)
			require.Equal(t, 2, result.ImageCount)
			require.Equal(t, 3, result.Usage.InputTokens)
			require.Equal(t, 5, result.Usage.OutputTokens)
		})
	}
}

func TestCodexImageReadFailureResult(t *testing.T) {
	for _, mode := range []string{"json", "sse", "partial"} {
		t.Run(mode, func(t *testing.T) {
			stream := mode != "json"
			contentType := "application/json"
			if stream {
				contentType = "text/event-stream"
			}
			resp := codexImageTestResponse(200, "", contentType)
			var reader io.Reader = iotest.ErrReader(io.ErrUnexpectedEOF)
			if mode == "partial" {
				reader = io.MultiReader(strings.NewReader("data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"aGVsbG8=\"}\n\n"), reader)
			}
			resp.Body = io.NopCloser(reader)
			svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: resp}}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", openAIImagesGenerationsEndpoint, nil)
			partialImages := 1
			result, err := svc.forwardOpenAIImageToCodexImages(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Stream: stream, PartialImages: &partialImages}, "")
			var readErr *openAIUpstreamStreamReadError
			require.ErrorAs(t, err, &readErr)
			if mode == "partial" {
				require.NotNil(t, result)
				require.False(t, result.BillableFailure)
			} else {
				require.Nil(t, result)
			}
		})
	}
}

func TestCodexImageEmptyFailureResult(t *testing.T) {
	for _, body := range []string{`invalid`, `{"error":{"type":"invalid_request_error","code":"moderation_blocked","message":"policy rejected"}}`, `{"error":{"type":"server_error","code":"server_error","message":"backend unavailable"}}`} {
		svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: codexImageTestResponse(200, body, "application/json")}}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", openAIImagesGenerationsEndpoint, nil)
		result, err := svc.forwardOpenAIImageToCodexImages(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw"}, "")
		require.Error(t, err)
		require.Nil(t, result)
		if strings.Contains(body, "server_error") {
			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover)
		}
	}
}

type codexImageShortWriter struct{ http.ResponseWriter }

func (w codexImageShortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func TestCodexImageErrorFrameMarker(t *testing.T) {
	for _, mode := range []string{"success", "failure", "short"} {
		fail := mode != "success"
		var writer http.ResponseWriter = httptest.NewRecorder()
		if mode == "failure" {
			writer = &openAIImageResponsesFailingWriter{}
		} else if mode == "short" {
			writer = codexImageShortWriter{writer}
		}
		c, _ := gin.CreateTestContext(writer)
		c.Request = httptest.NewRequest("POST", openAIImagesGenerationsEndpoint, nil)
		svc := &OpenAIGatewayService{}
		err := svc.writeOpenAIImagesStreamEvent(c, c.Writer, "error", []byte(`{"error":{"message":"failed"}}`))
		require.Equal(t, !fail, OpenAIImageStreamErrorCommunicated(c))
		if fail {
			require.Error(t, err)
		}
	}
}

func TestCodexImageAttemptOutputBoundaries(t *testing.T) {
	for _, mode := range []string{"header", "unknown_body", "partial_short", "error_short", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			body := "data: {\"type\":\"error\",\"error\":{\"type\":\"server_error\",\"message\":\"failed\",\"status\":500}}\n\n"
			var w http.ResponseWriter = httptest.NewRecorder()
			if mode == "partial_short" || mode == "error_short" {
				w = codexImageShortWriter{w}
			}
			if mode == "partial_short" {
				body = "data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"aGVsbG8=\"}\n\n" + body
			}
			if mode == "error_short" {
				body = "data: {\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\",\"code\":\"moderation_blocked\",\"message\":\"policy rejected\",\"status\":400}}\n\n"
			}
			c, _ := gin.CreateTestContext(w)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c.Request = httptest.NewRequest("POST", openAIImagesGenerationsEndpoint, nil).WithContext(ctx)
			if mode == "header" {
				c.Writer.WriteHeaderNow()
			}
			if mode == "unknown_body" {
				_, _ = c.Writer.WriteString("unknown")
			}
			if mode == "canceled" {
				cancel()
			}
			svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: codexImageTestResponse(200, body, "text/event-stream")}}
			partialImages := 1
			result, err := svc.forwardOpenAIImageToCodexImages(ctx, c, testOpenAIImageResponsesOAuthAccount(), &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Stream: true, PartialImages: &partialImages}, "")
			require.Error(t, err)
			require.False(t, OpenAIImageStreamErrorCommunicated(c))
			if mode == "header" {
				var failover *UpstreamFailoverError
				require.Nil(t, result)
				require.ErrorAs(t, err, &failover)
				require.True(t, failover.SafeToFailoverAfterWrite)
			} else {
				require.NotNil(t, result)
				if mode != "unknown_body" {
					require.True(t, result.ClientDisconnected)
				}
			}
		})
	}
}

func TestCodexImageFirstFrameServerError(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: codexImageTestResponse(200, "data: {\"type\":\"error\",\"error\":{\"type\":\"server_error\",\"message\":\"failed\",\"status\":500}}\n\n", "text/event-stream")}
	svc := &OpenAIGatewayService{httpUpstream: upstream}
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, Stream: true}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, task.Endpoint, nil)
	require.NotPanics(t, func() {
		result, err := svc.forwardOpenAIImageToCodexImages(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), task, "")
		require.Nil(t, result)
		var failover *UpstreamFailoverError
		require.ErrorAs(t, err, &failover)
		require.Equal(t, "/backend-api/codex/images/generations", failover.UpstreamEndpoint)
	})
	require.Len(t, upstream.requests, 1)
}

func TestCodexImageFormalRoute(t *testing.T) {
	for _, status := range []int{200, 404, 405, 401, 403, 429, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			upstream := &httpUpstreamRecorder{responses: []*http.Response{
				codexImageTestResponse(status, `{"data":[{"b64_json":"aGVsbG8=","size":"1024x1024"}],"usage":{"input_tokens":5,"output_tokens":9}}`, "application/json"),
				codexImageTestResponse(200, `{"output":[{"type":"image_generation_call","result":"aGVsbG8=","output_format":"png"}],"usage":{"input_tokens":5,"output_tokens":9}}`, "application/json"),
			}}
			if status != 200 {
				upstream.responses[0] = codexImageTestResponse(status, `{"error":{"message":"unavailable"}}`, "application/json")
			}
			svc := &OpenAIGatewayService{httpUpstream: upstream}
			account := testOpenAIImageResponsesOAuthAccount()
			account.Credentials["model_mapping"] = map[string]any{"image-alias": "gpt-image-2", "gpt-image-2": "gpt-image-1"}
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "image-alias", RequestModel: "image-alias", Prompt: "  draw  ", Endpoint: openAIImagesEditsEndpoint, N: 2, InputImageURLs: []string{"https://example.com/reference.png"}, MaskImageURL: "https://example.com/reference.png", Size: "1024x1024", Quality: "high", Background: "transparent", OutputFormat: "png", Moderation: "low", Style: "vivid"}
			zero := 0
			task.OutputCompression = &zero
			task.PartialImages = &zero
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", task.Endpoint, nil)
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
			require.NoError(t, err)
			require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)
			result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, account, task, plan, "")
			if status == 200 || status == 404 || status == 405 {
				require.NoError(t, err)
				require.Equal(t, 1, result.ImageCount)
				if status == 200 {
					require.Equal(t, "native-id", result.RequestID)
					require.Equal(t, "gpt-image-2", result.UpstreamModel)
					require.Equal(t, "/backend-api/codex/images/edits", result.UpstreamEndpoint)
					require.Positive(t, result.Duration)
				}
			} else {
				require.Error(t, err)
			}
			require.Equal(t, "/backend-api/codex/images/edits", upstream.requests[0].URL.Path)
			body := upstream.bodies[0]
			require.Equal(t, "gpt-image-2", gjson.GetBytes(body, "model").String())
			require.Equal(t, "draw", gjson.GetBytes(body, "prompt").String())
			require.Equal(t, int64(2), gjson.GetBytes(body, "n").Int())
			require.True(t, gjson.GetBytes(body, "output_compression").Exists())
			require.True(t, gjson.GetBytes(body, "mask.image_url").Exists())
			if status == 404 || status == 405 {
				require.Len(t, upstream.requests, 2)
				require.Equal(t, "/backend-api/codex/responses", upstream.requests[1].URL.Path)
				fallback := upstream.bodies[1]
				require.Equal(t, "gpt-image-2", gjson.GetBytes(fallback, "tools.0.model").String())
				require.Equal(t, int64(2), gjson.GetBytes(fallback, "tools.0.n").Int())
				require.True(t, gjson.GetBytes(fallback, "tools.0.input_image_mask.image_url").Exists())
				require.True(t, gjson.GetBytes(fallback, "tools.0.output_compression").Exists())
			} else {
				require.Len(t, upstream.requests, 1)
			}
		})
	}
}

func TestCodexImageFidelityAndPartialFailure(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			response := codexImageTestResponse(404, `{"error":{"message":"unavailable"}}`, "application/json")
			if stream {
				response = codexImageTestResponse(200, "data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"aGVsbG8=\"}\n\ndata: {\"type\":\"image_generation.completed\",\"b64_json\":\"aGVsbG8=\",\"usage\":{\"input_tokens\":5,\"output_tokens\":9}}\n\ndata: {\"type\":\"error\",\"error\":{\"message\":\"failed\",\"status\":404}}\n\n", "text/event-stream")
			}
			upstream := &httpUpstreamRecorder{resp: response}
			svc := &OpenAIGatewayService{httpUpstream: upstream}
			account := testOpenAIImageResponsesOAuthAccount()
			partialImages := 1
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, InputFidelity: "high", Stream: stream, PartialImages: &partialImages}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", task.Endpoint, nil)
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
			require.NoError(t, err)
			result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, account, task, plan, "")
			require.Error(t, err)
			require.Len(t, upstream.requests, 1)
			if stream {
				require.NotNil(t, result)
				require.Equal(t, 1, result.ImageCount)
				require.Equal(t, 9, result.Usage.ImageOutputTokens)
				require.Contains(t, rec.Body.String(), "partial_image")
				require.Contains(t, rec.Body.String(), "failed")
			}
		})
	}
}

func TestCodexImageClientDisconnectDrainsUsage(t *testing.T) {
	body := strings.NewReader("data: {\"type\":\"image_generation.partial_image\",\"b64_json\":\"aGVsbG8=\"}\n\ndata: {\"type\":\"image_generation.completed\",\"b64_json\":\"aGVsbG8=\",\"usage\":{\"input_tokens\":5,\"output_tokens\":9}}\n\n")
	response := codexImageTestResponse(200, "", "text/event-stream")
	response.Body = io.NopCloser(body)
	upstream := &httpUpstreamRecorder{resp: response}
	svc := &OpenAIGatewayService{httpUpstream: upstream}
	account := testOpenAIImageResponsesOAuthAccount()
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, Stream: true}
	c, _ := gin.CreateTestContext(&openAIImageResponsesFailingWriter{})
	c.Request = httptest.NewRequest("POST", task.Endpoint, nil)
	plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
	require.NoError(t, err)
	result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, account, task, plan, "")
	require.NoError(t, err)
	require.True(t, result.ClientDisconnected)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, 9, result.Usage.ImageOutputTokens)
	require.Zero(t, body.Len())
	require.Len(t, upstream.requests, 1)
}

func TestCodexImageFallbackSafety(t *testing.T) {
	for _, mode := range []string{"fidelity", "frame_count", "frame_duration_ms", "svg", "gif_format", "svg_format", "markup_url", "markup_upload", "written", "canceled", "billable", "sse404", "fallback404"} {
		t.Run(mode, func(t *testing.T) {
			response := codexImageTestResponse(404, `{"error":{"message":"unavailable"}}`, "application/json")
			if mode == "billable" {
				response = codexImageTestResponse(404, `{"error":{"message":"failed"},"usage":{"input_tokens":5,"output_tokens":9}}`, "application/json")
			}
			if mode == "sse404" {
				response = codexImageTestResponse(200, "data: {\"type\":\"error\",\"error\":{\"message\":\"failed\",\"status\":404}}\n\n", "text/event-stream")
			}
			upstream := &httpUpstreamRecorder{responses: []*http.Response{response, codexImageTestResponse(404, `{"error":{"message":"unavailable"}}`, "application/json")}}
			svc := &OpenAIGatewayService{httpUpstream: upstream}
			account := testOpenAIImageResponsesOAuthAccount()
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, Stream: mode == "sse404"}
			zero := 0
			switch mode {
			case "fidelity":
				task.InputFidelity = "high"
			case "frame_count":
				task.FrameCount = &zero
			case "frame_duration_ms":
				task.FrameDurationMS = &zero
			case "svg":
				task.SVG = &OpenAIImagesSVGOptions{Model: "gpt-6-astra"}
			case "gif_format", "svg_format":
				task.OutputFormat = strings.TrimSuffix(mode, "_format")
			case "markup_url":
				task.Endpoint = openAIImagesEditsEndpoint
				task.InputImageURLs = []string{"https://example.com/reference.png"}
				task.MarkupImageURL = "https://example.com/markup.png"
			case "markup_upload":
				task.Endpoint = openAIImagesEditsEndpoint
				task.InputImageURLs = []string{"https://example.com/reference.png"}
				data, err := base64.StdEncoding.DecodeString(openAIImagesTestPNGBase64)
				require.NoError(t, err)
				task.MarkupUpload = &OpenAIImagesUpload{ContentType: "image/png", Data: data}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", task.Endpoint, nil).WithContext(ctx)
			if mode == "written" {
				_, _ = c.Writer.WriteString(" ")
			}
			if mode == "canceled" {
				cancel()
			}
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
			require.NoError(t, err)
			result, err := svc.ForwardOpenAIImageByRoute(ctx, c, account, task, plan, "")
			require.Error(t, err)
			if mode == "fallback404" {
				require.Len(t, upstream.requests, 2)
			} else {
				require.LessOrEqual(t, len(upstream.requests), 1)
			}
			if mode == "billable" {
				require.NotNil(t, result)
				require.True(t, result.BillableFailure)
				require.Equal(t, 9, result.Usage.ImageOutputTokens)
			}
		})
	}
}

func TestCodexImageShadowCredentials(t *testing.T) {
	parent := testOpenAIImageResponsesOAuthAccount()
	shadow := testOpenAIImageResponsesOAuthAccount()
	shadow.ID = parent.ID + 1
	shadow.ParentAccountID = &parent.ID
	delete(shadow.Credentials, "access_token")
	shadow.Credentials["model_mapping"] = map[string]any{"image-alias": "gpt-image-2"}
	upstream := &httpUpstreamRecorder{resp: codexImageTestResponse(200, `{"data":[{"b64_json":"aGVsbG8="}]}`, "application/json")}
	svc := &OpenAIGatewayService{httpUpstream: upstream, accountRepo: &stubOpenAIAccountRepo{accounts: []Account{*parent}}}
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "image-alias", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", task.Endpoint, nil)
	plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: shadow})
	require.NoError(t, err)
	result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, shadow, task, plan, "")
	require.NoError(t, err)
	require.Equal(t, "Bearer token-123", upstream.lastReq.Header.Get("Authorization"))
	require.Equal(t, "image-alias", result.Model)
	require.Equal(t, "gpt-image-2", result.UpstreamModel)
}

func TestCodexResponsesNativeFormats(t *testing.T) {
	for _, format := range []string{"gif", "svg"} {
		for _, status := range []int{http.StatusOK, http.StatusNotFound, http.StatusMethodNotAllowed} {
			t.Run(fmt.Sprintf("%s/%d", format, status), func(t *testing.T) {
				data := []byte(openAIImageSpecialFormatsSVGFixture)
				if format == "gif" {
					data = openAIImageSpecialFormatsGIF(t, 2)
				}
				encoded := base64.StdEncoding.EncodeToString(data)
				response := `{"output_format":"` + format + `","data":[{"b64_json":"` + encoded + `"}],"usage":{"input_tokens":3,"output_tokens":5}}`
				if status != http.StatusOK {
					response = `{"error":{"message":"native Images unavailable"}}`
				}
				upstream := &httpUpstreamRecorder{responses: []*http.Response{
					codexImageTestResponse(status, response, "application/json"),
					codexImageTestResponse(http.StatusOK, `{"output":[{"type":"image_generation_call","result":"unexpected-fallback"}]}`, "application/json"),
				}}
				body := []byte(`{"model":"gpt-image-2","stream":true,"input":"draw","tools":[{"type":"image_generation","output_format":"` + format + `","partial_images":2}]}`)
				task, err := ParseOpenAIResponsesImageTask(body)
				require.NoError(t, err)
				account := testOpenAIImageResponsesOAuthAccount()
				plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
				require.NoError(t, err)
				require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)
				c, rec := newOpenAIImagesTestContext(t, body)
				c.Request.URL.Path = openAIImageResponsesUpstreamEndpoint
				svc := &OpenAIGatewayService{httpUpstream: upstream}
				result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, account, task, plan, "")
				if status == http.StatusOK {
					require.NoError(t, err)
					require.Equal(t, 1, result.ImageCount)
					var output string
					for _, event := range parseOpenAIImageTestSSEEvents(rec.Body.String()) {
						if event.Name == "response.output_item.done" {
							output = gjson.Get(event.Data, "item.result").String()
							require.Equal(t, format, gjson.Get(event.Data, "item.output_format").String())
						}
					}
					require.Equal(t, encoded, output)
					require.Equal(t, 3, result.Usage.InputTokens)
					require.Equal(t, 5, result.Usage.OutputTokens)
					require.Equal(t, 1, strings.Count(rec.Body.String(), "event: response.completed"))
				} else {
					require.Error(t, err)
					require.NotContains(t, rec.Body.String(), "event: response.completed")
				}
				require.Len(t, upstream.requests, 1)
				require.Equal(t, "/backend-api/codex/images/generations", upstream.lastReq.URL.Path)
				require.Equal(t, format, gjson.GetBytes(upstream.lastBody, "output_format").String())
				for _, field := range []string{"stream", "partial_images", "output_compression"} {
					require.False(t, gjson.GetBytes(upstream.lastBody, field).Exists(), field)
				}
			})
		}
	}
}

func TestCodexImageEligibility(t *testing.T) {
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint}
	account := testOpenAIImageResponsesOAuthAccount()
	require.True(t, canUseOpenAICodexImages(task, account))
	task.Model = "gpt-image-1"
	require.False(t, canUseOpenAICodexImages(task, account))
	task.Model = "gpt-image-2"
	task.Downstream = OpenAIImageProtocolResponses
	require.False(t, canUseOpenAICodexImages(task, account))
	for _, format := range []string{"gif", "svg"} {
		task.OutputFormat = format
		require.True(t, canUseOpenAICodexImages(task, account))
		require.False(t, canFallbackCodexImagesToResponses(task))
	}
	task.OutputFormat = "png"
	require.False(t, canUseOpenAICodexImages(task, account), "ordinary Responses retains its native route")
	task.OutputFormat = ""
	task.Downstream = OpenAIImageProtocolImages
	task.preuploadBinding = &OpenAIImagePreuploadBinding{}
	require.False(t, canUseOpenAICodexImages(task, account))
	task.preuploadBinding = nil
	account.Type = AccountTypeAPIKey
	require.False(t, canUseOpenAICodexImages(task, account))
}

func TestCodexImageMappedModelFallbackProtection(t *testing.T) {
	cases := []struct {
		name, model, channelModel, upstreamModel string
		mapping                                  map[string]any
		fallback                                 bool
	}{
		{name: "flare", model: "gpt-image-2.6-flare", upstreamModel: "gpt-image-2.6-flare"},
		{name: "sunburst", model: "gpt-image-2.6-sunburst", upstreamModel: "gpt-image-2.6-sunburst"},
		{name: "account_alias_to_26", model: "image-alias", upstreamModel: "gpt-image-2.6-flare", mapping: map[string]any{"image-alias": "gpt-image-2.6-flare"}},
		{name: "channel_alias_to_26", model: "public-image", channelModel: "channel-image", upstreamModel: "gpt-image-2.6-sunburst", mapping: map[string]any{"channel-image": "gpt-image-2.6-sunburst"}},
		{name: "mapped_26_to_legacy", model: "gpt-image-2.6-flare", upstreamModel: "gpt-image-2", mapping: map[string]any{"gpt-image-2.6-flare": "gpt-image-2", "gpt-image-2": "gpt-image-1"}, fallback: true},
		{name: "legacy", model: "gpt-image-2", upstreamModel: "gpt-image-2", fallback: true},
	}
	for _, tc := range cases {
		for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
			t.Run(fmt.Sprintf("%s/%d", tc.name, status), func(t *testing.T) {
				upstream := &httpUpstreamRecorder{responses: []*http.Response{
					codexImageTestResponse(status, `{"error":{"message":"unavailable"}}`, "application/json"),
					codexImageTestResponse(200, `{"output":[{"type":"image_generation_call","result":"aGVsbG8="}]}`, "application/json"),
				}}
				svc := &OpenAIGatewayService{httpUpstream: upstream}
				account := testOpenAIImageResponsesOAuthAccount()
				if tc.mapping != nil {
					account.Credentials["model_mapping"] = tc.mapping
				}
				task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: tc.model, RequestModel: tc.model, Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest("POST", task.Endpoint, nil)
				plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account, ChannelMappedModel: tc.channelModel})
				require.NoError(t, err)
				require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)
				result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, account, task, plan, tc.channelModel)
				if tc.fallback {
					require.NoError(t, err)
					require.NotNil(t, result)
					require.Len(t, upstream.requests, 2)
					require.Equal(t, "/backend-api/codex/responses", upstream.requests[1].URL.Path)
					require.Equal(t, tc.upstreamModel, gjson.GetBytes(upstream.bodies[1], "tools.0.model").String())
				} else {
					require.Error(t, err)
					require.Nil(t, result)
					require.Len(t, upstream.requests, 1)
				}
				require.Equal(t, "/backend-api/codex/images/generations", upstream.requests[0].URL.Path)
				require.Equal(t, tc.upstreamModel, gjson.GetBytes(upstream.bodies[0], "model").String())
			})
		}
	}
}

func TestCodexImageNativeOptionsFromTask(t *testing.T) {
	markupBytes, err := base64.StdEncoding.DecodeString(openAIImagesTestPNGBase64)
	require.NoError(t, err)
	for name, options := range map[string]string{
		"animation": `"output_format":"gif","frame_count":3,"frame_duration_ms":120`,
		"svg":       `"output_format":"svg","svg":{"model":"gpt-6-astra","reasoning":{"effort":"high"}}`,
	} {
		for _, upload := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/upload=%v", name, upload), func(t *testing.T) {
				body := []byte(`{"model":"gpt-image-2.6-sunburst","prompt":"  draw  ","complexity":"high","images":[{"image_url":"https://example.com/reference.png"}],"markup":{"image_url":"https://example.com/markup.png"},"client_only":{"untrusted":true},` + options + `}`)
				contentType := "application/json"
				if upload {
					var buf bytes.Buffer
					writer := multipart.NewWriter(&buf)
					for field, value := range map[string]string{
						"model": "gpt-image-2.6-sunburst", "prompt": "  draw  ", "complexity": "high",
						"image": "https://example.com/reference.png", "client_only": "untrusted",
					} {
						require.NoError(t, writer.WriteField(field, value))
					}
					fields := gjson.Parse("{" + options + "}")
					fields.ForEach(func(key, value gjson.Result) bool {
						text := value.String()
						if value.IsObject() {
							text = value.Raw
						}
						require.NoError(t, writer.WriteField(key.String(), text))
						return true
					})
					header := textproto.MIMEHeader{}
					header.Set("Content-Disposition", `form-data; name="markup"; filename="markup.png"`)
					header.Set("Content-Type", "image/png")
					part, err := writer.CreatePart(header)
					require.NoError(t, err)
					_, err = part.Write(markupBytes)
					require.NoError(t, err)
					require.NoError(t, writer.Close())
					body, contentType = buf.Bytes(), writer.FormDataContentType()
				}
				c, _ := newOpenAIImagesTestContext(t, body)
				c.Request.URL.Path = openAIImagesEditsEndpoint
				c.Request.Header.Set("Content-Type", contentType)
				upstream := &httpUpstreamRecorder{resp: codexImageTestResponse(200, `{"data":[{"b64_json":"aGVsbG8="}]}`, "application/json")}
				svc := &OpenAIGatewayService{httpUpstream: upstream}
				parsed, err := svc.ParseOpenAIImagesRequest(c, body)
				require.NoError(t, err)
				require.Equal(t, upload, parsed.Multipart)
				if upload {
					require.NotNil(t, parsed.MarkupUpload)
				}
				task, err := OpenAIImagesRequestToTask(parsed, body)
				require.NoError(t, err)
				task = cloneOpenAIImageTask(task)
				account := testOpenAIImageResponsesOAuthAccount()
				plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
				require.NoError(t, err)
				result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, account, task, plan, "")
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, 2, result.ImageInputCount)
				require.Len(t, upstream.requests, 1)
				require.Equal(t, "/backend-api/codex/images/edits", upstream.requests[0].URL.Path)
				payload := upstream.bodies[0]
				require.Equal(t, "draw", gjson.GetBytes(payload, "prompt").String())
				require.Equal(t, "high", gjson.GetBytes(payload, "complexity").String())
				require.False(t, gjson.GetBytes(payload, "client_only").Exists())
				require.Equal(t, "https://example.com/reference.png", gjson.GetBytes(payload, "images.0.image_url").String())
				if upload {
					require.Equal(t, "data:image/png;base64,"+openAIImagesTestPNGBase64, gjson.GetBytes(payload, "markup.image_url").String())
				} else {
					require.Equal(t, "https://example.com/markup.png", gjson.GetBytes(payload, "markup.image_url").String())
				}
				if name == "animation" {
					require.Equal(t, "gif", gjson.GetBytes(payload, "output_format").String())
					require.Equal(t, int64(3), gjson.GetBytes(payload, "frame_count").Int())
					require.Equal(t, int64(120), gjson.GetBytes(payload, "frame_duration_ms").Int())
				} else {
					require.Equal(t, "svg", gjson.GetBytes(payload, "output_format").String())
					require.Equal(t, "gpt-6-astra", gjson.GetBytes(payload, "svg.model").String())
					require.Equal(t, "high", gjson.GetBytes(payload, "svg.reasoning.effort").String())
				}
				require.Equal(t, body, task.Body)
			})
		}
	}
}

func TestCodexImageRequiresNativeForFileReferences(t *testing.T) {
	for _, tc := range []struct {
		name, model, channelModel string
		mapping                   map[string]any
		rejected                  bool
	}{
		{name: "flare", model: "gpt-image-2.6-flare", rejected: true},
		{name: "sunburst", model: "gpt-image-2.6-sunburst", rejected: true},
		{name: "account_alias", model: "image-alias", mapping: map[string]any{"image-alias": "gpt-image-2.6-flare"}, rejected: true},
		{name: "channel_alias", model: "public-image", channelModel: "channel-image", mapping: map[string]any{"channel-image": "gpt-image-2.6-sunburst"}, rejected: true},
		{name: "legacy", model: "gpt-image-2"},
		{name: "mapped_to_legacy", model: "gpt-image-2.6-flare", mapping: map[string]any{"gpt-image-2.6-flare": "gpt-image-2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := testOpenAIImageResponsesOAuthAccount()
			if tc.mapping != nil {
				account.Credentials["model_mapping"] = tc.mapping
			}
			task := &OpenAIImageTask{
				Downstream: OpenAIImageProtocolImages, Model: tc.model, RequestModel: tc.model,
				Prompt: "draw from spec", Endpoint: openAIImagesGenerationsEndpoint,
				referenceInputs: []openAIReferenceInput{{FieldName: "file", Value: "data:text/plain;base64,c3BlYw==", FileName: "spec.txt"}},
			}
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account, ChannelMappedModel: tc.channelModel})
			if !tc.rejected {
				require.NoError(t, err)
				require.Equal(t, OpenAIImageProtocolResponses, plan.Upstream)
				return
			}
			require.ErrorContains(t, err, "native Images endpoint")
			upstream := &httpUpstreamRecorder{}
			svc := &OpenAIGatewayService{httpUpstream: upstream}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", task.Endpoint, nil)
			result, err := svc.forwardOpenAIImageToCodexImages(context.Background(), c, account, task, tc.channelModel)
			require.ErrorContains(t, err, "native Images endpoint")
			require.Nil(t, result)
			require.Empty(t, upstream.requests)
		})
	}

	t.Run("backend_preupload_binding", func(t *testing.T) {
		account := newOpenAIImagePreuploadBindingBackendAccount(101, 42, true)
		task := newOpenAIImagePreuploadBindingTask("imgref_ready", 42)
		task.Downstream = OpenAIImageProtocolImages
		task.Model, task.RequestModel = "gpt-image-2.6-flare", "gpt-image-2.6-flare"
		task.Endpoint = openAIImagesEditsEndpoint
		task.SetOpenAIImagePreuploadBinding(&OpenAIImagePreuploadBinding{AccountID: account.ID})
		plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
		require.NoError(t, err)
		require.Equal(t, OpenAIImageProtocolBackend, plan.Upstream)
		require.Equal(t, account.ID, task.OpenAIImagePreuploadBinding().AccountID)
	})
}
