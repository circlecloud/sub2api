//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func backendAnimatedGIFForTest(t *testing.T) []byte {
	t.Helper()
	palette := color.Palette{color.Black, color.White}
	first := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
	second := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
	second.SetColorIndex(1, 1, 1)
	var output bytes.Buffer
	require.NoError(t, gif.EncodeAll(&output, &gif.GIF{Image: []*image.Paletted{first, second}, Delay: []int{8, 12}}))
	return output.Bytes()
}

func backendFormatSSEForTest(t *testing.T, userID, text, pointer, model string) []byte {
	t.Helper()
	var events []map[string]any
	if pointer != "" {
		events = append(events, map[string]any{"conversation_id": "conv_format", "parent_id": userID,
			"message": map[string]any{"id": "tool_format", "author": map[string]any{"role": "tool"}, "metadata": map[string]any{"async_task_type": "image_gen"},
				"content": map[string]any{"content_type": "multimodal_text", "parts": []any{map[string]any{"asset_pointer": pointer}}}}})
		userID = "tool_format"
	}
	if text != "" {
		events = append(events, map[string]any{"conversation_id": "conv_format", "parent_id": userID,
			"usage": map[string]int{"input_tokens": 13, "output_tokens": 8},
			"message": map[string]any{"id": "assistant_format", "author": map[string]any{"role": "assistant"}, "channel": "final", "end_turn": true,
				"metadata": map[string]any{"model_slug": model}, "content": map[string]any{"content_type": "text", "parts": []string{text}}}})
	}
	var output strings.Builder
	for _, event := range events {
		encoded, err := json.Marshal(event)
		require.NoError(t, err)
		output.WriteString("data: " + string(encoded) + "\n\n")
	}
	output.WriteString("data: [DONE]\n\n")
	return []byte(output.String())
}

func TestOpenAIImageBackendGIFNormalResultAndSandboxRecovery(t *testing.T) {
	gifBytes := backendAnimatedGIFForTest(t)
	pngBytes := sandboxPNGForTest(t)
	for _, normalGIF := range []bool{true, false} {
		t.Run(fmt.Sprintf("normal_gif_%t", normalGIF), func(t *testing.T) {
			posts, sandboxDownloads := 0, 0
			client := newOpenAIImageTestReqClient(t, func(r *http.Request) (*http.Response, error) {
				switch {
				case r.URL.String() == openAIChatGPTConversationURL:
					posts++
					payload, readErr := io.ReadAll(r.Body)
					require.NoError(t, readErr)
					userID := gjson.GetBytes(payload, "messages.0.id").String()
					return newOpenAIImageTestHTTPResponse(r, 200, http.Header{"Content-Type": {"text/event-stream"}}, backendFormatSSEForTest(t, userID, "[Download animation](sandbox:/mnt/data/animation.gif)", "file-service://format-output", "")), nil
				case r.URL.String() == openAIChatGPTFilesURL+"/format-output/download":
					return newOpenAIImageTestHTTPResponse(r, 200, nil, []byte(`{"download_url":"https://files.example.com/format-output"}`)), nil
				case r.URL.String() == "https://files.example.com/format-output":
					data := pngBytes
					if normalGIF {
						data = gifBytes
					}
					return newOpenAIImageTestHTTPResponse(r, 200, nil, data), nil
				default:
					t.Fatalf("unexpected format request %s", r.URL.Path)
					return nil, fmt.Errorf("unexpected request")
				}
			})
			oldFactory := openAIWebSandboxDownloaderFactory
			openAIWebSandboxDownloaderFactory = func(client *req.Client, headers http.Header, budget *openAIWebSandboxBudget) *openAIWebSandboxDownloader {
				d := sandboxDownloaderForTest(budget.ctx, func(r *http.Request) (*http.Response, error) {
					switch r.URL.Path {
					case "/backend-api/files/format-output/download":
						return sandboxResponseForTest(200, []byte(`{"download_url":"https://files.oaiusercontent.com/normal-format"}`), ""), nil
					case "/normal-format":
						data := pngBytes
						if normalGIF {
							data = gifBytes
						}
						return sandboxResponseForTest(200, data, ""), nil
					case "/backend-api/conversation/conv_format/interpreter/download":
						sandboxDownloads++
						require.Equal(t, "assistant_format", r.URL.Query().Get("message_id"))
						return sandboxResponseForTest(200, []byte(`{"download_url":"https://files.oaiusercontent.com/format.gif"}`), ""), nil
					default:
						sandboxDownloads++
						return sandboxResponseForTest(200, gifBytes, ""), nil
					}
				})
				d.budget = budget
				return d
			}
			t.Cleanup(func() { openAIWebSandboxDownloaderFactory = oldFactory })
			parsed := &OpenAIImagesRequest{Model: "gpt-image-2", OutputFormat: "gif", N: 1, FrameCount: new(120), FrameDurationMS: new(10000)}
			payload := buildOpenAIImageConversationRequest(parsed, "parent_format", nil, "auto")
			result, executeErr := (&OpenAIGatewayService{}).executeOpenAIImageBackendConversation(context.Background(), nil, testOpenAIImageBackendAccount(), parsed, client, nil, nil, payload, nil, "auto", 1, defaultOpenAIImageBackendTimingOptions(), 4096)
			require.NoError(t, executeErr)
			require.NotNil(t, result)
			require.Len(t, result.Items, 1)
			require.Equal(t, "gif", result.Items[0].OutputFormat)
			require.Equal(t, 2, result.Items[0].FrameCount)
			require.Equal(t, []int{80, 120}, result.Items[0].FrameDurationsMS)
			actual, decodeErr := base64.StdEncoding.DecodeString(result.Items[0].B64JSON)
			require.NoError(t, decodeErr)
			require.Equal(t, gifBytes, actual)
			require.Equal(t, 1, posts)
			require.Equal(t, 13, result.Usage.InputTokens)
			if normalGIF {
				require.Zero(t, sandboxDownloads)
			} else {
				require.Equal(t, 2, sandboxDownloads)
			}
		})
	}
}

func backendSVGDeltaBatchesForTest(t *testing.T, userID string, data []byte, encoding bool) []byte {
	t.Helper()
	var stream strings.Builder
	emit := func(event string, value any) {
		if event != "" {
			stream.WriteString("event: " + event + "\n")
		}
		encoded, err := json.Marshal(value)
		require.NoError(t, err)
		stream.WriteString("data: " + string(encoded) + "\n\n")
	}
	if encoding {
		emit("delta_encoding", "v1")
	}
	emit("delta", map[string]any{"o": "add", "p": "", "v": map[string]any{"conversation_id": "conv_svg_stream", "message": map[string]any{"id": userID, "author": map[string]any{"role": "user"}, "content": map[string]any{"content_type": "text", "parts": []string{"draw a simple circle"}}}}})
	emit("delta", map[string]any{"v": map[string]any{"conversation_id": "conv_svg_stream", "parent_id": userID, "message": map[string]any{"id": "assistant_svg_stream", "author": map[string]any{"role": "assistant"}, "channel": "final", "status": "in_progress", "content": map[string]any{"content_type": "text", "parts": []string{""}}}}})
	patch := func(path, operation string, value any) map[string]any {
		return map[string]any{"p": path, "o": operation, "v": value}
	}
	emit("delta", map[string]any{"o": "patch", "v": []any{patch("/message/content/parts/0", "append", "<escape>"+string(data[:1]))}})
	// Non-delta metadata does not reset v1's last explicit outer operation.
	emit("", map[string]any{"type": "title_generation", "conversation_id": "conv_svg_stream", "title": "SVG"})
	rest := string(data[1:]) + "</escape>"
	for _, part := range []string{rest[:len(rest)/2], rest[len(rest)/2:]} {
		emit("delta", map[string]any{"v": []any{patch("/message/content/parts/0", "append", part)}})
	}
	emit("delta", map[string]any{"v": []any{patch("/message/status", "replace", "finished_successfully"), patch("/message/end_turn", "replace", true)}})
	emit("", map[string]any{"type": "conversation_detail_metadata", "conversation_id": "conv_svg_stream"})
	emit("", map[string]any{"type": "message_stream_complete", "conversation_id": "conv_svg_stream", "usage": map[string]int{"input_tokens": 13, "output_tokens": 8}})
	stream.WriteString("data: [DONE]\n\n")
	return []byte(stream.String())
}

func assertOpenAIImageBackendSVGStreamDelivery(t *testing.T, streamForUser func(string) []byte, expected []byte, interrupted bool, expectedCode string, usage OpenAIUsage) {
	t.Helper()
	posts := 0
	client := newOpenAIImageTestReqClient(t, func(r *http.Request) (*http.Response, error) {
		require.Equal(t, openAIChatGPTConversationURL, r.URL.String())
		posts++
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		stream := streamForUser(gjson.GetBytes(body, "messages.0.id").String())
		response := newOpenAIImageTestHTTPResponse(r, 200, http.Header{"Content-Type": {"text/event-stream"}}, stream)
		if interrupted {
			stream = bytes.TrimSuffix(stream, []byte("data: [DONE]\n\n"))
			response.Body = io.NopCloser(io.MultiReader(bytes.NewReader(stream), openAIImageEvidenceFailingReader{io.ErrUnexpectedEOF}))
		}
		return response, nil
	})
	parsed := &OpenAIImagesRequest{Model: "auto", ExplicitModel: true, OutputFormat: "svg", Size: "auto", N: 1, ResponseFormat: "b64_json"}
	payload := buildOpenAIImageConversationRequest(parsed, "parent_svg_stream", nil, "auto")
	prepareOpenAIImageBackendSVGConversationPayload(payload, parsed)
	result, executeErr := (&OpenAIGatewayService{}).executeOpenAIImageBackendConversation(context.Background(), nil, testOpenAIImageBackendAccount(), parsed, client, nil, nil, payload, nil, "auto", 1, defaultOpenAIImageBackendTimingOptions(), 4096)
	require.NotNil(t, result)
	require.Equal(t, 1, posts)
	require.Equal(t, usage, result.Usage)
	if expectedCode == "" {
		require.NoError(t, executeErr)
		require.Len(t, result.Items, 1)
		actual, err := base64.StdEncoding.DecodeString(result.Items[0].B64JSON)
		require.NoError(t, err)
		require.True(t, bytes.Equal(expected, actual), "SVG bytes must survive stream assembly")
	} else {
		var public *OpenAIImagesUpstreamError
		require.ErrorAs(t, executeErr, &public)
		require.Equal(t, expectedCode, public.Code)
	}
	imageResult, err := openAIImageResultFromBackendExecution(result)
	require.NoError(t, err)
	task := &OpenAIImageTask{Model: "auto", Downstream: OpenAIImageProtocolResponses, OutputFormat: "svg", N: 1, ResponseFormat: "b64_json", Stream: true}
	write := func(c *gin.Context) error {
		if executeErr != nil {
			return writeOpenAIImageBackendFailureEgress(c, task, imageResult, task.Downstream, executeErr)
		}
		return WriteOpenAIImageResponsesEgress(c, task, imageResult)
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	require.NoError(t, write(c))
	completed, failed := 0, 0
	for _, event := range parseOpenAIImageTestSSEEvents(recorder.Body.String()) {
		if event.Name != "response.completed" && event.Name != "response.failed" {
			continue
		}
		require.Equal(t, int64(usage.InputTokens), gjson.Get(event.Data, "response.usage.input_tokens").Int())
		require.Equal(t, int64(usage.OutputTokens), gjson.Get(event.Data, "response.usage.output_tokens").Int())
		if event.Name == "response.completed" {
			completed++
			require.NotEmpty(t, gjson.Get(event.Data, `response.output.#(type=="image_generation_call")`).Raw)
			for _, item := range gjson.Get(event.Data, "response.output").Array() {
				if item.Get("type").String() == "image_generation_call" {
					actual, err := base64.StdEncoding.DecodeString(item.Get("result").String())
					require.NoError(t, err)
					require.True(t, bytes.Equal(expected, actual), "native Responses must preserve SVG bytes")
				}
			}
		} else {
			failed++
		}
	}
	targetRecorder := httptest.NewRecorder()
	target, _ := gin.CreateTestContext(targetRecorder)
	target.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/fixture/test", nil)
	inner, _ := gin.CreateTestContext(httptest.NewRecorder())
	inner.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	adapter := newAccountTestOpenAIImageResponseWriter(inner.Writer, target, task.Downstream)
	adapter.requestOutputFormat = "svg"
	inner.Writer = adapter
	progress := NewOpenAIResponsesImageProgressWriter(inner, "auto")
	inner.Request = inner.Request.WithContext(WithOpenAIResponsesImageProgressWriter(inner.Request.Context(), progress))
	require.NoError(t, progress.EnsureImageGenerationStarted())
	require.NoError(t, write(inner))
	finalizeErr := adapter.finalize()
	successes, failures, images := 0, 0, 0
	for _, event := range parseAccountTestImageModeEvents(t, targetRecorder.Body.String()) {
		if event.Type == "test_complete" && event.Success {
			successes++
		}
		if event.Type == "error" {
			failures++
		}
		if event.Type == "image" {
			images++
			require.True(t, strings.HasPrefix(event.ImageURL, "data:image/svg+xml;base64,"))
			actual, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(event.ImageURL, "data:image/svg+xml;base64,"))
			require.NoError(t, err)
			require.True(t, bytes.Equal(expected, actual), "account SSE must preserve SVG bytes")
		}
	}
	if expectedCode == "" {
		require.NoError(t, finalizeErr)
		require.Equal(t, 1, completed)
		require.Zero(t, failed)
		require.Equal(t, 1, successes)
		require.Equal(t, 1, images)
		require.Zero(t, failures)
	} else {
		require.Error(t, finalizeErr)
		require.Zero(t, completed)
		require.Equal(t, 1, failed)
		require.Zero(t, successes)
		require.Equal(t, 1, failures)
	}
	t.Logf("fixture_posts=%d response_completed=%d response_failed=%d test_complete_success=%d input_tokens=%d output_tokens=%d svg_bytes=%d", posts, completed, failed, successes, result.Usage.InputTokens, result.Usage.OutputTokens, len(expected))
}

func TestOpenAIImageBackendSVGV1PatchBatches(t *testing.T) {
	data := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><rect width="16" height="16" fill="white"/><circle cx="8" cy="8" r="5" fill="blue"/></svg>`)
	for _, tc := range []struct {
		name                  string
		encoding, interrupted bool
		code                  string
	}{
		{name: "inherited patch batches", encoding: true},
		{name: "no encoding negotiation", code: "invalid_image_format"},
		{name: "interrupted after valid SVG", encoding: true, interrupted: true, code: "upstream_stream_incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertOpenAIImageBackendSVGStreamDelivery(t, func(userID string) []byte {
				return backendSVGDeltaBatchesForTest(t, userID, data, tc.encoding)
			}, data, tc.interrupted, tc.code, OpenAIUsage{InputTokens: 13, OutputTokens: 8, TextInputTokens: 13, TextOutputTokens: 8})
		})
	}
}

func TestOpenAIImageBackendGIFEncodingMetadata(t *testing.T) {
	data := backendAnimatedGIFForTest(t)
	info, err := validateOpenAIImageGIF(context.Background(), data)
	require.NoError(t, err)
	const encoding = "event: delta_encoding\ndata: \"v1\"\n\n"
	for _, tc := range []struct {
		name, prefix, trailer, code string
		readError                   bool
	}{
		{name: "message objects"},
		{name: "v1 encoding metadata", prefix: encoding},
		{name: "unsupported encoding", prefix: "event: delta_encoding\ndata: \"v2\"\n\n", code: "upstream_stream_incomplete"},
		{name: "unframed scalar", prefix: "data: \"v1\"\n\n", code: "upstream_stream_incomplete"},
		{name: "malformed metadata", prefix: "event: delta_encoding\ndata: {\"message\":\n\n", code: "upstream_stream_incomplete"},
		{name: "event scope ends at blank line", prefix: encoding + "data: \"v1\"\n\n", code: "upstream_stream_incomplete"},
		{name: "explicit upstream error", prefix: encoding, trailer: "data: {\"type\":\"error\",\"error\":{\"code\":\"server_error\"}}\n\n", code: "server_error"},
		{name: "interrupted stream", prefix: encoding, readError: true, code: "upstream_stream_incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts := 0
			client := newOpenAIImageTestReqClient(t, func(r *http.Request) (*http.Response, error) {
				require.Equal(t, openAIChatGPTConversationURL, r.URL.String())
				posts++
				body, readErr := io.ReadAll(r.Body)
				require.NoError(t, readErr)
				userID := gjson.GetBytes(body, "messages.0.id").String()
				stream := backendFormatSSEForTest(t, userID, "Completed", "file-service://encoding-output", "")
				stream = bytes.Replace(stream, []byte("data: [DONE]\n\n"), []byte(tc.trailer+"data: [DONE]\n\n"), 1)
				stream = append([]byte(tc.prefix), stream...)
				response := newOpenAIImageTestHTTPResponse(r, 200, http.Header{"Content-Type": {"text/event-stream"}}, stream)
				if tc.readError {
					stream = bytes.TrimSuffix(stream, []byte("data: [DONE]\n\n"))
					response.Body = io.NopCloser(io.MultiReader(bytes.NewReader(stream), openAIImageEvidenceFailingReader{io.ErrUnexpectedEOF}))
				}
				return response, nil
			})
			oldFactory := openAIWebSandboxDownloaderFactory
			openAIWebSandboxDownloaderFactory = func(_ *req.Client, _ http.Header, budget *openAIWebSandboxBudget) *openAIWebSandboxDownloader {
				d := sandboxDownloaderForTest(budget.ctx, func(r *http.Request) (*http.Response, error) {
					if r.URL.Path == "/backend-api/files/encoding-output/download" {
						return sandboxResponseForTest(200, []byte(`{"download_url":"https://files.oaiusercontent.com/encoding.gif"}`), ""), nil
					}
					require.Equal(t, "/encoding.gif", r.URL.Path)
					return sandboxResponseForTest(200, data, ""), nil
				})
				d.budget = budget
				return d
			}
			t.Cleanup(func() { openAIWebSandboxDownloaderFactory = oldFactory })
			parsed := &OpenAIImagesRequest{Model: "gpt-image-2", OutputFormat: "gif", N: 1}
			payload := buildOpenAIImageConversationRequest(parsed, "parent_format", nil, "auto")
			result, executeErr := (&OpenAIGatewayService{}).executeOpenAIImageBackendConversation(context.Background(), nil, testOpenAIImageBackendAccount(), parsed, client, nil, nil, payload, nil, "auto", 1, defaultOpenAIImageBackendTimingOptions(), 4096)
			require.NotNil(t, result)
			require.Len(t, result.Items, 1)
			require.Equal(t, info.FrameCount, result.Items[0].FrameCount)
			require.Equal(t, 1, posts)
			require.Equal(t, 13, result.Usage.InputTokens)
			require.Equal(t, 8, result.Usage.OutputTokens)
			if tc.code == "" {
				require.NoError(t, executeErr)
				require.Nil(t, result.Evidence.FirstError)
				require.False(t, result.Evidence.streamIncomplete)
			} else {
				var public *OpenAIImagesUpstreamError
				require.ErrorAs(t, executeErr, &public)
				require.Equal(t, tc.code, public.Code)
			}
			imageResult, convertErr := openAIImageResultFromBackendExecution(result)
			require.NoError(t, convertErr)
			task := &OpenAIImageTask{Model: parsed.Model, Downstream: OpenAIImageProtocolResponses, OutputFormat: "gif", N: 1, ResponseFormat: "b64_json", Stream: true}
			write := func(c *gin.Context) error {
				if executeErr != nil {
					return writeOpenAIImageBackendFailureEgress(c, task, imageResult, task.Downstream, executeErr)
				}
				return WriteOpenAIImageResponsesEgress(c, task, imageResult)
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			require.NoError(t, write(c))
			completed, failed := 0, 0
			for _, event := range parseOpenAIImageTestSSEEvents(recorder.Body.String()) {
				if event.Name == "response.completed" || event.Name == "response.failed" {
					require.Equal(t, int64(13), gjson.Get(event.Data, "response.usage.input_tokens").Int())
					require.Equal(t, int64(8), gjson.Get(event.Data, "response.usage.output_tokens").Int())
					if event.Name == "response.completed" {
						completed++
					} else {
						failed++
					}
				}
			}
			targetRecorder := httptest.NewRecorder()
			target, _ := gin.CreateTestContext(targetRecorder)
			target.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/fixture/test", nil)
			inner, _ := gin.CreateTestContext(httptest.NewRecorder())
			inner.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			adapter := newAccountTestOpenAIImageResponseWriter(inner.Writer, target, task.Downstream)
			adapter.requestOutputFormat = "gif"
			inner.Writer = adapter
			progress := NewOpenAIResponsesImageProgressWriter(inner, parsed.Model)
			inner.Request = inner.Request.WithContext(WithOpenAIResponsesImageProgressWriter(inner.Request.Context(), progress))
			require.NoError(t, progress.EmitReasoning("Preparing image"))
			require.NoError(t, progress.EnsureImageGenerationStarted())
			require.NoError(t, write(inner))
			finalizeErr := adapter.finalize()
			successes, images, failures := 0, 0, 0
			for _, event := range parseAccountTestImageModeEvents(t, targetRecorder.Body.String()) {
				if event.Type == "test_complete" && event.Success {
					successes++
				}
				if event.Type == "error" {
					failures++
				}
				if event.Type == "image" {
					images++
					require.True(t, strings.HasPrefix(event.ImageURL, "data:image/gif;base64,"))
					actual, decodeErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(event.ImageURL, "data:image/gif;base64,"))
					require.NoError(t, decodeErr)
					require.True(t, bytes.Equal(data, actual), "original GIF bytes must survive egress")
				}
			}
			if tc.code == "" {
				require.NoError(t, finalizeErr)
				require.Equal(t, 1, completed)
				require.Zero(t, failed)
				require.Equal(t, 1, successes)
				require.Equal(t, 1, images)
				require.Zero(t, failures)
			} else {
				require.Error(t, finalizeErr)
				require.Zero(t, completed)
				require.Equal(t, 1, failed)
				require.Zero(t, successes)
				require.Equal(t, 1, failures)
			}
			t.Logf("frames=%d fixture_posts=%d response_completed=%d test_complete_success=%d input_tokens=%d output_tokens=%d", info.FrameCount, posts, completed, successes, result.Usage.InputTokens, result.Usage.OutputTokens)
		})
	}
}

func TestOpenAIImageBackendGIFOrdinaryStopsAtExpectedImages(t *testing.T) {
	first := backendAnimatedGIFForTest(t)
	animation, err := gif.DecodeAll(bytes.NewReader(first))
	require.NoError(t, err)
	animation.Image[0].SetColorIndex(1, 0, 1)
	var changed bytes.Buffer
	require.NoError(t, gif.EncodeAll(&changed, animation))
	payloads := [][]byte{first, changed.Bytes()}
	for _, expected := range []int{1, 2} {
		t.Run(fmt.Sprint(expected), func(t *testing.T) {
			posts, badReads := 0, 0
			reads := make(map[string]int)
			parts := make([]any, 0, expected+1)
			for i := 0; i < expected; i++ {
				parts = append(parts, map[string]any{"asset_pointer": fmt.Sprintf("file-service://good-%d", i)})
			}
			parts = append(parts, map[string]any{"asset_pointer": "file-service://bad"})
			client := newOpenAIImageTestReqClient(t, func(r *http.Request) (*http.Response, error) {
				require.Equal(t, openAIChatGPTConversationURL, r.URL.String())
				posts++
				body, readErr := io.ReadAll(r.Body)
				require.NoError(t, readErr)
				userID := gjson.GetBytes(body, "messages.0.id").String()
				event, marshalErr := json.Marshal(map[string]any{
					"conversation_id": "conv_format", "parent_id": userID,
					"usage": map[string]int{"input_tokens": 13, "output_tokens": 8},
					"message": map[string]any{"id": "assistant_format", "author": map[string]any{"role": "assistant"}, "channel": "final", "end_turn": true,
						"content": map[string]any{"content_type": "multimodal_text", "parts": parts}},
				})
				require.NoError(t, marshalErr)
				return newOpenAIImageTestHTTPResponse(r, 200, http.Header{"Content-Type": {"text/event-stream"}}, []byte("data: "+string(event)+"\n\ndata: [DONE]\n\n")), nil
			})
			oldFactory := openAIWebSandboxDownloaderFactory
			openAIWebSandboxDownloaderFactory = func(_ *req.Client, _ http.Header, budget *openAIWebSandboxBudget) *openAIWebSandboxDownloader {
				d := sandboxDownloaderForTest(budget.ctx, func(r *http.Request) (*http.Response, error) {
					if strings.Contains(r.URL.Path, "/bad/") || r.URL.Path == "/bad" {
						badReads++
						return sandboxResponseForTest(401, nil, ""), nil
					}
					for i, payload := range payloads {
						name := fmt.Sprintf("good-%d", i)
						if r.URL.Path == "/backend-api/files/"+name+"/download" {
							reads[name+" metadata"]++
							return sandboxResponseForTest(200, []byte(`{"download_url":"https://files.oaiusercontent.com/`+name+`"}`), ""), nil
						}
						if r.URL.Path == "/"+name {
							reads[name+" payload"]++
							return sandboxResponseForTest(200, payload, ""), nil
						}
					}
					t.Fatalf("unexpected ordinary request %s", r.URL.Path)
					return nil, fmt.Errorf("unexpected ordinary request")
				})
				d.budget = budget
				return d
			}
			t.Cleanup(func() { openAIWebSandboxDownloaderFactory = oldFactory })
			parsed := &OpenAIImagesRequest{Model: "gpt-image-2", OutputFormat: "gif", N: expected}
			payload := buildOpenAIImageConversationRequest(parsed, "parent_format", nil, "auto")
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), NewOpenAIResponsesImageProgressWriter(c, parsed.Model))
			result, executeErr := (&OpenAIGatewayService{}).executeOpenAIImageBackendConversation(ctx, nil, testOpenAIImageBackendAccount(), parsed, client, nil, nil, payload, nil, "auto", expected, defaultOpenAIImageBackendTimingOptions(), 4096)
			require.NoError(t, executeErr)
			require.NotNil(t, result)
			require.Len(t, result.Items, expected)
			require.Equal(t, 1, posts)
			require.Zero(t, badReads)
			require.Len(t, reads, expected*2)
			for _, count := range reads {
				require.Equal(t, 1, count)
			}
			var downloadProgress []string
			for _, event := range parseOpenAIImageTestSSEEvents(recorder.Body.String()) {
				if event.Name == "response.reasoning_summary_text.delta" {
					if text := gjson.Get(event.Data, "delta").String(); strings.HasPrefix(text, "下载第 ") {
						downloadProgress = append(downloadProgress, text)
					}
				}
			}
			wantProgress := []string{"下载第 1 张结果图"}
			if expected == 2 {
				wantProgress = append(wantProgress, "下载第 2 张结果图")
			}
			require.Equal(t, wantProgress, downloadProgress)
			require.Equal(t, 13, result.Usage.InputTokens)
			require.Equal(t, 8, result.Usage.OutputTokens)
		})
	}
}

func TestOpenAIImageBackendGIFDetailRecoversScopedPointers(t *testing.T) {
	gifBytes := backendAnimatedGIFForTest(t)
	animation, err := gif.DecodeAll(bytes.NewReader(gifBytes))
	require.NoError(t, err)
	animation.Image[0].SetColorIndex(1, 0, 1)
	var changed bytes.Buffer
	require.NoError(t, gif.EncodeAll(&changed, animation))
	refreshedGIF := changed.Bytes()
	pngBytes := sandboxPNGForTest(t)
	for _, tc := range []struct {
		name         string
		previous     bool
		initialError bool
		expected     int
	}{
		{"refresh ordinary GIF before sandbox", false, false, 1},
		{"preserve previous GIF and shared budget", true, false, 2},
		{"preserve initial transfer error", false, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts, details, sandboxReads := 0, 0, 0
			reads := make(map[string]int)
			userID := ""
			parts := []any{}
			if tc.previous {
				parts = append(parts, map[string]any{"asset_pointer": "file-service://previous"})
			}
			parts = append(parts, map[string]any{"asset_pointer": "file-service://initial"})
			tool := func(output []any) map[string]any {
				return map[string]any{"id": "tool_format", "author": map[string]any{"role": "tool"}, "metadata": map[string]any{"async_task_type": "image_gen"}, "content": map[string]any{"content_type": "multimodal_text", "parts": output}}
			}
			final := func(text string) map[string]any {
				return map[string]any{"id": "assistant_format", "author": map[string]any{"role": "assistant"}, "channel": "final", "end_turn": true, "usage": map[string]int{"input_tokens": 13, "output_tokens": 8}, "content": map[string]any{"content_type": "text", "parts": []string{text}}}
			}
			client := newOpenAIImageTestReqClient(t, func(r *http.Request) (*http.Response, error) {
				require.Equal(t, openAIChatGPTConversationURL, r.URL.String())
				posts++
				body, readErr := io.ReadAll(r.Body)
				require.NoError(t, readErr)
				userID = gjson.GetBytes(body, "messages.0.id").String()
				var stream strings.Builder
				for _, event := range []map[string]any{
					{"conversation_id": "conv_format", "parent_id": userID, "message": tool(parts)},
					{"conversation_id": "conv_format", "parent_id": "tool_format", "message": final("Generation complete")},
				} {
					encoded, marshalErr := json.Marshal(event)
					require.NoError(t, marshalErr)
					stream.WriteString("data: " + string(encoded) + "\n\n")
				}
				stream.WriteString("data: [DONE]\n\n")
				return newOpenAIImageTestHTTPResponse(r, 200, http.Header{"Content-Type": {"text/event-stream"}}, []byte(stream.String())), nil
			})
			var downloadBudget *openAIWebSandboxBudget
			oldFactory := openAIWebSandboxDownloaderFactory
			openAIWebSandboxDownloaderFactory = func(_ *req.Client, _ http.Header, budget *openAIWebSandboxBudget) *openAIWebSandboxDownloader {
				downloadBudget = budget
				d := sandboxDownloaderForTest(budget.ctx, func(r *http.Request) (*http.Response, error) {
					switch {
					case r.URL.Path == "/backend-api/conversation/conv_format":
						details++
						updated := append(append([]any(nil), parts...), map[string]any{"asset_pointer": "file-service://refreshed"})
						body, marshalErr := json.Marshal(map[string]any{"conversation_id": "conv_format", "current_node": "assistant_format", "mapping": map[string]any{
							userID:             map[string]any{"message": map[string]any{"id": userID, "author": map[string]any{"role": "user"}}},
							"tool_format":      map[string]any{"parent": userID, "message": tool(updated)},
							"assistant_format": map[string]any{"parent": "tool_format", "message": final("[GIF](sandbox:/mnt/data/invalid.gif)")},
						}})
						require.NoError(t, marshalErr)
						return sandboxResponseForTest(200, body, ""), nil
					case strings.Contains(r.URL.Path, "/interpreter/download"):
						sandboxReads++
						return sandboxResponseForTest(503, nil, ""), nil
					case strings.HasPrefix(r.URL.Path, "/backend-api/files/"):
						id := strings.Split(r.URL.Path, "/")[3]
						reads[id+" metadata"]++
						return sandboxResponseForTest(200, []byte(`{"download_url":"https://files.oaiusercontent.com/`+id+`"}`), ""), nil
					default:
						id := strings.TrimPrefix(r.URL.Path, "/")
						reads[id+" payload"]++
						switch id {
						case "initial":
							if tc.initialError {
								return sandboxResponseForTest(401, nil, ""), nil
							}
							return sandboxResponseForTest(200, pngBytes, ""), nil
						case "previous":
							return sandboxResponseForTest(200, gifBytes, ""), nil
						case "refreshed":
							return sandboxResponseForTest(200, refreshedGIF, ""), nil
						default:
							t.Fatalf("unexpected recovery path %s", r.URL.Path)
							return nil, fmt.Errorf("unexpected recovery request")
						}
					}
				})
				d.budget = budget
				return d
			}
			t.Cleanup(func() { openAIWebSandboxDownloaderFactory = oldFactory })
			parsed := &OpenAIImagesRequest{Model: "gpt-image-2", OutputFormat: "gif", N: tc.expected, ResponseFormat: "b64_json"}
			payload := buildOpenAIImageConversationRequest(parsed, "parent_format", nil, "auto")
			result, executeErr := (&OpenAIGatewayService{}).executeOpenAIImageBackendConversation(context.Background(), nil, testOpenAIImageBackendAccount(), parsed, client, nil, nil, payload, nil, "auto", tc.expected, defaultOpenAIImageBackendTimingOptions(), 4096)
			require.Equal(t, tc.initialError, executeErr != nil)
			require.NotNil(t, result)
			require.Len(t, result.Items, tc.expected)
			require.Equal(t, tc.initialError, result.Incomplete)
			require.Equal(t, 1, posts)
			require.Equal(t, 1, details)
			require.Zero(t, sandboxReads)
			require.Equal(t, 13, result.Usage.InputTokens)
			require.Equal(t, 8, result.Usage.OutputTokens)
			for _, count := range reads {
				require.Equal(t, 1, count)
			}
			require.Equal(t, 1, reads["initial payload"])
			require.Equal(t, 1, reads["refreshed payload"])
			expectedBytes, expectedImages := len(refreshedGIF), 1
			if !tc.initialError {
				expectedBytes += len(pngBytes)
				expectedImages++
			}
			if tc.previous {
				expectedBytes += len(gifBytes)
				expectedImages++
				actual, decodeErr := base64.StdEncoding.DecodeString(result.Items[0].B64JSON)
				require.NoError(t, decodeErr)
				require.Equal(t, gifBytes, actual)
			}
			require.EqualValues(t, expectedBytes, downloadBudget.Downloaded)
			require.Equal(t, expectedImages, downloadBudget.Images)
		})
	}
}

func TestOpenAIImageBackendGIFSandboxStopsAtExpectedImages(t *testing.T) {
	gifBytes := backendAnimatedGIFForTest(t)
	for _, expected := range []int{1, 2} {
		t.Run(fmt.Sprint(expected), func(t *testing.T) {
			posts, metadataReads, goodPayloads, badPayloads := 0, 0, 0, 0
			client := newOpenAIImageTestReqClient(t, func(r *http.Request) (*http.Response, error) {
				require.Equal(t, openAIChatGPTConversationURL, r.URL.String())
				posts++
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				userID := gjson.GetBytes(body, "messages.0.id").String()
				return newOpenAIImageTestHTTPResponse(r, 200, http.Header{"Content-Type": {"text/event-stream"}}, backendFormatSSEForTest(t, userID, "[first](sandbox:/mnt/data/a.gif) [later](sandbox:/mnt/data/z.gif)", "", "")), nil
			})
			oldFactory := openAIWebSandboxDownloaderFactory
			openAIWebSandboxDownloaderFactory = func(_ *req.Client, _ http.Header, budget *openAIWebSandboxBudget) *openAIWebSandboxDownloader {
				d := sandboxDownloaderForTest(budget.ctx, func(r *http.Request) (*http.Response, error) {
					if strings.HasSuffix(r.URL.Path, "/interpreter/download") {
						metadataReads++
						name := "good"
						if r.URL.Query().Get("sandbox_path") == "/mnt/data/z.gif" {
							name = "bad"
						}
						return sandboxResponseForTest(200, []byte(`{"download_url":"https://files.oaiusercontent.com/`+name+`"}`), ""), nil
					}
					if r.URL.Path == "/bad" {
						badPayloads++
						return sandboxResponseForTest(503, nil, ""), nil
					}
					goodPayloads++
					return sandboxResponseForTest(200, gifBytes, ""), nil
				})
				d.budget = budget
				return d
			}
			t.Cleanup(func() { openAIWebSandboxDownloaderFactory = oldFactory })
			parsed := &OpenAIImagesRequest{Model: "gpt-image-2", OutputFormat: "gif", N: expected}
			payload := buildOpenAIImageConversationRequest(parsed, "parent_format", nil, "auto")
			result, executeErr := (&OpenAIGatewayService{}).executeOpenAIImageBackendConversation(context.Background(), nil, testOpenAIImageBackendAccount(), parsed, client, nil, nil, payload, nil, "auto", expected, defaultOpenAIImageBackendTimingOptions(), 4096)
			require.Equal(t, expected > 1, executeErr != nil)
			require.NotNil(t, result)
			require.Len(t, result.Items, 1)
			require.Equal(t, expected > 1, result.Incomplete)
			require.Equal(t, 1, posts)
			require.Equal(t, expected, metadataReads)
			require.Equal(t, 1, goodPayloads)
			require.Equal(t, expected-1, badPayloads)
			require.Equal(t, 13, result.Usage.InputTokens)
			require.Equal(t, 8, result.Usage.OutputTokens)
			actual, err := base64.StdEncoding.DecodeString(result.Items[0].B64JSON)
			require.NoError(t, err)
			require.Equal(t, gifBytes, actual)
		})
	}
}

func TestOpenAIImageBackendSandboxImagesAndZIPExecuteOnce(t *testing.T) {
	pngBytes := sandboxPNGForTest(t)
	for _, archive := range []bool{false, true} {
		t.Run(fmt.Sprintf("zip_%t", archive), func(t *testing.T) {
			name, mimeType, payloadBytes := "result.png", "image/png", pngBytes
			if archive {
				name, mimeType = "result.zip", "application/zip"
				payloadBytes = sandboxZIPForTest(t, sandboxZIPEntryForTest{Name: "drawing.png", Data: pngBytes})
			}
			posts := 0
			client := newOpenAIImageTestReqClient(t, func(r *http.Request) (*http.Response, error) {
				require.Equal(t, openAIChatGPTConversationURL, r.URL.String())
				posts++
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				userID := gjson.GetBytes(body, "messages.0.id").String()
				return newOpenAIImageTestHTTPResponse(r, 200, http.Header{"Content-Type": {"text/event-stream"}}, backendFormatSSEForTest(t, userID, "[Download](sandbox:/mnt/data/"+name+")", "", "")), nil
			})
			oldFactory := openAIWebSandboxDownloaderFactory
			openAIWebSandboxDownloaderFactory = func(client *req.Client, headers http.Header, budget *openAIWebSandboxBudget) *openAIWebSandboxDownloader {
				d := sandboxDownloaderForTest(budget.ctx, func(r *http.Request) (*http.Response, error) {
					if strings.Contains(r.URL.Path, "/interpreter/download") {
						return sandboxResponseForTest(200, []byte(`{"download_url":"https://files.oaiusercontent.com/`+name+`"}`), ""), nil
					}
					response := sandboxResponseForTest(200, payloadBytes, "")
					response.Header.Set("Content-Type", mimeType)
					return response, nil
				})
				d.budget = budget
				return d
			}
			t.Cleanup(func() { openAIWebSandboxDownloaderFactory = oldFactory })
			parsed := &OpenAIImagesRequest{Model: "gpt-image-2", N: 1}
			payload := buildOpenAIImageConversationRequest(parsed, "parent_format", nil, "auto")
			result, err := (&OpenAIGatewayService{}).executeOpenAIImageBackendConversation(context.Background(), nil, testOpenAIImageBackendAccount(), parsed, client, nil, nil, payload, nil, "auto", 1, defaultOpenAIImageBackendTimingOptions(), 4096)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, 1, posts)
			require.Len(t, result.Items, 1)
			actual, err := base64.StdEncoding.DecodeString(result.Items[0].B64JSON)
			require.NoError(t, err)
			require.Equal(t, pngBytes, actual)
			require.Equal(t, "3x2", result.Items[0].Size)
			require.Equal(t, 13, result.Usage.InputTokens)
		})
	}
}

func TestOpenAIImageBackendSVGValidationKeepsUsageWithoutRegeneration(t *testing.T) {
	for _, text := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><path d="M0 0 L16 16"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		"I cannot return an SVG document.",
	} {
		t.Run(fmt.Sprintf("valid_%t", strings.Contains(text, "<path")), func(t *testing.T) {
			posts := 0
			client := newOpenAIImageTestReqClient(t, func(r *http.Request) (*http.Response, error) {
				require.Equal(t, openAIChatGPTConversationURL, r.URL.String())
				posts++
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.False(t, gjson.GetBytes(body, "system_hints").Exists())
				require.False(t, gjson.GetBytes(body, "messages.0.metadata.system_hints").Exists())
				userID := gjson.GetBytes(body, "messages.0.id").String()
				return newOpenAIImageTestHTTPResponse(r, 200, http.Header{"Content-Type": {"text/event-stream"}}, backendFormatSSEForTest(t, userID, text, "", "gpt-text-returned")), nil
			})
			parsed := &OpenAIImagesRequest{Model: "auto", ExplicitModel: true, OutputFormat: "svg", N: 1}
			payload := buildOpenAIImageConversationRequest(parsed, "parent_format", nil, "auto")
			prepareOpenAIImageBackendSVGConversationPayload(payload, parsed)
			result, err := (&OpenAIGatewayService{}).executeOpenAIImageBackendConversation(context.Background(), nil, testOpenAIImageBackendAccount(), parsed, client, nil, nil, payload, nil, "auto", 1, defaultOpenAIImageBackendTimingOptions(), 4096)
			require.NotNil(t, result)
			require.Equal(t, 1, posts)
			require.Equal(t, 13, result.Usage.InputTokens)
			require.Equal(t, 8, result.Usage.OutputTokens)
			require.Equal(t, "gpt-text-returned", result.UpstreamResponseModel)
			if strings.Contains(text, "<path") {
				require.NoError(t, err)
				require.Len(t, result.Items, 1)
				require.Equal(t, "svg", result.Items[0].OutputFormat)
			} else {
				require.Error(t, err)
				require.Empty(t, result.Items)
				var upstreamErr *OpenAIImagesUpstreamError
				require.ErrorAs(t, err, &upstreamErr)
				require.Equal(t, "invalid_image_format", upstreamErr.Code)
			}
		})
	}
}

func TestOpenAIImageBackendSVGUsesConfiguredTextModelMapping(t *testing.T) {
	for _, tc := range []struct{ request, target string }{
		{"text-exact", "text-exact-target"}, {"text-long-name", "text-long-target"}, {"text-other", "text-wildcard-target"}, {"another-text", "auto"}, {"image-only-map", "gpt-image-2"},
	} {
		t.Run(tc.request, func(t *testing.T) {
			repo := newOpenAIImageBackendModelMappingRepoStub()
			repo.values[SettingKeyOpenAIWebBackendModelMapping] = `{"default_model":"auto","model_mapping":{"text-exact":"text-exact-target","text-*":"text-wildcard-target","text-long-*":"text-long-target","image-only-map":"gpt-image-2"}}`
			gateway := &OpenAIGatewayService{cfg: &config.Config{}, settingService: NewSettingService(repo, &config.Config{})}
			posts := 0
			client := newOpenAIImageTestReqClient(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case openAIChatGPTStartURL:
					return newOpenAIImageTestHTTPResponse(r, 200, nil, nil), nil
				case openAIChatGPTChatRequirementsURL:
					return newOpenAIImageTestHTTPResponse(r, 200, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
				case openAIChatGPTConversationInitURL:
					return newOpenAIImageTestHTTPResponse(r, 200, nil, []byte(`{}`)), nil
				case openAIChatGPTConversationPrepareURL:
					body, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					require.Equal(t, tc.target, gjson.GetBytes(body, "model").String())
					require.False(t, gjson.GetBytes(body, "system_hints").Exists())
					return newOpenAIImageTestHTTPResponse(r, 200, nil, []byte(`{"conduit_token":"conduit"}`)), nil
				case openAIChatGPTConversationURL:
					posts++
					body, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					require.Equal(t, tc.target, gjson.GetBytes(body, "model").String())
					userID := gjson.GetBytes(body, "messages.0.id").String()
					return newOpenAIImageTestHTTPResponse(r, 200, http.Header{"Content-Type": {"text/event-stream"}}, backendFormatSSEForTest(t, userID, `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><path d="M0 0 L16 16"/></svg>`, "", "actual-text-model")), nil
				default:
					t.Fatalf("unexpected mapped SVG request %s", r.URL.Path)
					return nil, fmt.Errorf("unexpected request")
				}
			})
			withOpenAIWebBackendAPIClientFactory(t, func(string) (*req.Client, error) { return client, nil })
			parsed := &OpenAIImagesRequest{Model: tc.request, RequestModel: tc.request, ExplicitModel: true, OutputFormat: "svg", Prompt: "draw vector", N: 1}
			result, err := gateway.executeOpenAIWebBackend(context.Background(), nil, testOpenAIImageBackendAccount(), parsed, "")
			if tc.target == "gpt-image-2" {
				require.ErrorContains(t, err, "text model")
				require.Nil(t, result)
				require.Zero(t, posts)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, tc.target, result.UpstreamModel)
			require.Equal(t, "actual-text-model", result.UpstreamResponseModel)
			require.Equal(t, 1, posts)
			require.Equal(t, 13, result.Usage.InputTokens)
		})
	}
}
