package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type postprocessObservedWriter struct {
	*httptest.ResponseRecorder
	heartbeat   chan struct{}
	failPreview bool
}

func (w *postprocessObservedWriter) WriteString(value string) (int, error) {
	return w.Write([]byte(value))
}
func (w *postprocessObservedWriter) Write(data []byte) (int, error) {
	if w.failPreview && strings.Contains(string(data), "partial_image") {
		return 0, errors.New("client disconnected")
	}
	if strings.HasPrefix(string(data), ":") {
		select {
		case w.heartbeat <- struct{}{}:
		default:
		}
	}
	return w.ResponseRecorder.Write(data)
}

func TestOpenAIImageTextRestoreStreamFallbackKeepsUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	original := postprocessFixture(t, 8, 8)
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run(string(protocol), func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/"+string(protocol), nil)
			p := postprocessor(8, 8)
			p.textRestore = true
			p.original = protocol == OpenAIImageProtocolResponses
			p.ctx = c.Request.Context()
			calls := 0
			p.upscale = func(context.Context, image.Image, int, int) (image.Image, error) {
				calls++
				return nil, &ImageUpscaleError{Code: "text_restore_unavailable", StatusCode: http.StatusServiceUnavailable}
			}
			p.upscaleBytes = func(context.Context, []byte) (*ImageUpscaleBytesResult, error) {
				calls++
				return nil, &ImageUpscaleError{Code: "text_restore_unavailable", StatusCode: http.StatusServiceUnavailable}
			}
			task := &OpenAIImageTask{Stream: true, Downstream: protocol, PartialImages: postprocessPartialImages(0), Model: "gpt-image-2", imagePostProcessor: p}
			item := map[string]any{"type": "image_generation_call", "id": "ig_text", "result": original.B64JSON, "output_format": "png", "status": "completed"}
			var events []string
			var errorEvent, successEvent string
			if protocol == OpenAIImageProtocolResponses {
				done := postprocessStreamEvent(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item})
				events = []string{done, done, postprocessStreamEvent(t, map[string]any{"type": "response.completed", "response": map[string]any{"output": []any{item}, "usage": map[string]int{"input_tokens": 9, "output_tokens": 11}}})}
				errorEvent, successEvent = "response.failed", "response.completed"
			} else {
				done := postprocessStreamEvent(t, map[string]any{"type": "image_generation.completed", "b64_json": original.B64JSON, "output_format": "png"})
				events = []string{done, done, postprocessStreamEvent(t, map[string]any{"type": "image_generation.completed", "usage": map[string]int{"input_tokens": 9, "output_tokens": 11}})}
				errorEvent, successEvent = "error", "image_generation.completed"
			}
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + strings.Join(events, "\n\ndata: ") + "\n\ndata: [DONE]\n\n"))}
			svc := &OpenAIGatewayService{}
			var err error
			var usage OpenAIUsage
			if protocol == OpenAIImageProtocolResponses {
				var result *OpenAIImageResult
				result, err = svc.streamOpenAIImageResponsesToClient(c, resp, task, "gpt-image-2", "gpt-image-2", &Account{ID: 1}, time.Now(), NewFirstByteTracker(time.Now()), "https://upstream.test/v1/responses")
				require.NotNil(t, result)
				require.True(t, result.ResponsesFinalUsageCaptured)
				usage = result.Usage
			} else {
				native := &openAIImageNativeAttempt{task: task, result: &OpenAIImageResult{}}
				usage, _, _, _, err = svc.handleOpenAIImagesStreamingResponse(resp, c, time.Now(), task.ToImagesRequest(), &Account{ID: 1}, native)
				require.False(t, native.safeToFailover)
			}
			require.NoError(t, err)
			require.Equal(t, 9, usage.InputTokens)
			require.Equal(t, 11, usage.OutputTokens)
			require.Equal(t, 1, calls)
			require.False(t, OpenAIImageStreamErrorCommunicated(c))
			output := recorder.Body.String()
			require.NotContains(t, output, "event: "+errorEvent+"\n")
			require.Contains(t, output, successEvent)
			require.Contains(t, output, original.B64JSON)
		})
	}
}

func TestOpenAIImageUpscaleProbeStreamFallbackKeepsUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	original := postprocessFixture(t, 16, 16)
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, ready := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/ready_%t", protocol, ready), func(t *testing.T) {
				var probes, posts atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						probes.Add(1)
						_, _ = fmt.Fprintf(w, `{"ready":%t,"text_restore":{"protocol":"flat-text-restore-v1","available":true,"ready":true}}`, ready)
						return
					}
					posts.Add(1)
					w.WriteHeader(http.StatusServiceUnavailable)
				}))
				defer server.Close()
				service, _ := newUpscaleFixture(t, server.URL)
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/"+string(protocol), nil)
				task := prepareImageUpscaleProbeTask(t, c.Request.Context(), service, protocol == OpenAIImageProtocolResponses, true)
				task.Stream, task.Downstream, task.Model, task.PartialImages = true, protocol, "gpt-image-2", postprocessPartialImages(0)
				// The upstream declaration is wrong; fallback delivery follows verified PNG bytes.
				item := map[string]any{"type": "image_generation_call", "id": "ig_probe", "result": original.B64JSON, "output_format": "webp", "status": "completed"}
				var events []string
				if protocol == OpenAIImageProtocolResponses {
					done := postprocessStreamEvent(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item})
					events = []string{done, done, postprocessStreamEvent(t, map[string]any{"type": "response.completed", "response": map[string]any{"output": []any{item}, "usage": map[string]int{"input_tokens": 9, "output_tokens": 11}}})}
				} else {
					done := postprocessStreamEvent(t, map[string]any{"type": "image_generation.completed", "b64_json": original.B64JSON, "output_format": "webp"})
					events = []string{done, done, postprocessStreamEvent(t, map[string]any{"type": "image_generation.completed", "usage": map[string]int{"input_tokens": 9, "output_tokens": 11}})}
				}
				resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + strings.Join(events, "\n\ndata: ") + "\n\ndata: [DONE]\n\n"))}
				gateway := &OpenAIGatewayService{}
				var usage OpenAIUsage
				var err error
				if protocol == OpenAIImageProtocolResponses {
					var result *OpenAIImageResult
					result, err = gateway.streamOpenAIImageResponsesToClient(c, resp, task, "gpt-image-2", "gpt-image-2", &Account{ID: 1}, time.Now(), NewFirstByteTracker(time.Now()), "https://upstream.test/responses")
					require.NotNil(t, result)
					require.True(t, result.ResponsesFinalUsageCaptured)
					usage = result.Usage
				} else {
					native := &openAIImageNativeAttempt{task: task, result: &OpenAIImageResult{}}
					usage, _, _, _, err = gateway.handleOpenAIImagesStreamingResponse(resp, c, time.Now(), task.ToImagesRequest(), &Account{ID: 1}, native)
					require.False(t, native.safeToFailover)
				}
				require.NoError(t, err)
				require.Equal(t, 9, usage.InputTokens)
				require.Equal(t, 11, usage.OutputTokens)
				require.EqualValues(t, 1, probes.Load())
				if ready {
					require.EqualValues(t, 1, posts.Load())
				} else {
					require.Zero(t, posts.Load())
				}
				require.Contains(t, recorder.Body.String(), original.B64JSON)
				require.Contains(t, recorder.Body.String(), `"output_format":"png"`)
				require.NotContains(t, recorder.Body.String(), `"output_format":"webp"`)
				require.NotContains(t, recorder.Body.String(), "response.failed")
				require.False(t, OpenAIImageStreamErrorCommunicated(c))
			})
		}
	}
}

func TestOpenAIImagePostprocessStreamInvalidOriginalFails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	valid := postprocessFixture(t, 16, 16)
	data, err := base64.StdEncoding.DecodeString(valid.B64JSON)
	require.NoError(t, err)
	invalid := base64.StdEncoding.EncodeToString(data[:33])
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run(string(protocol), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) }))
			defer server.Close()
			service, _ := newUpscaleFixture(t, server.URL)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/"+string(protocol), nil)
			task := prepareImageUpscaleProbeTask(t, c.Request.Context(), service, protocol == OpenAIImageProtocolResponses, false)
			task.Stream, task.Downstream, task.Model, task.PartialImages = true, protocol, "gpt-image-2", postprocessPartialImages(0)
			item := map[string]any{"type": "image_generation_call", "id": "ig_invalid", "result": invalid, "output_format": "png", "status": "completed"}
			var events []string
			terminalType := "image_generation.completed"
			if protocol == OpenAIImageProtocolResponses {
				// Even an early added frame may carry a completed-looking, invalid source.
				// Its payload must not escape before the later done frame rejects it.
				added := postprocessStreamEvent(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": item})
				events = []string{added, postprocessStreamEvent(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item}), postprocessStreamEvent(t, map[string]any{"type": "response.completed", "response": map[string]any{"output": []any{item}, "usage": map[string]int{"input_tokens": 9, "output_tokens": 11}}})}
				terminalType = "response.completed"
			} else {
				events = []string{postprocessStreamEvent(t, map[string]any{"type": "image_generation.completed", "b64_json": invalid, "output_format": "png"}), postprocessStreamEvent(t, map[string]any{"type": "image_generation.completed", "usage": map[string]int{"input_tokens": 9, "output_tokens": 11}})}
			}
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + strings.Join(events, "\n\ndata: ") + "\n\ndata: [DONE]\n\n"))}
			gateway := &OpenAIGatewayService{}
			var usage OpenAIUsage
			var streamErr error
			if protocol == OpenAIImageProtocolResponses {
				var result *OpenAIImageResult
				result, streamErr = gateway.streamOpenAIImageResponsesToClient(c, resp, task, "gpt-image-2", "gpt-image-2", &Account{ID: 1}, time.Now(), NewFirstByteTracker(time.Now()), "https://upstream.test/responses")
				require.NotNil(t, result)
				usage = result.Usage
			} else {
				native := &openAIImageNativeAttempt{task: task, result: &OpenAIImageResult{}}
				usage, _, _, _, streamErr = gateway.handleOpenAIImagesStreamingResponse(resp, c, time.Now(), task.ToImagesRequest(), &Account{ID: 1}, native)
				require.False(t, native.safeToFailover)
			}
			require.Error(t, task.imagePostProcessor.Err())
			require.True(t, streamErr != nil || OpenAIImageStreamErrorCommunicated(c), "an invalid source must produce an error, not a successful fallback")
			require.Equal(t, 9, usage.InputTokens)
			require.Equal(t, 11, usage.OutputTokens)
			require.Zero(t, calls.Load())
			require.NotContains(t, recorder.Body.String(), invalid)
			require.NotContains(t, recorder.Body.String(), "event: "+terminalType+"\n")
		})
	}
}

func TestOpenAIImagePostprocessDirectWaitDisconnect(t *testing.T) {
	testOpenAIImagePostprocessDirectWait(t, true)
}

func testOpenAIImagePostprocessDirectWait(t *testing.T, disconnect bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	original := postprocessFixture(t, 8, 8)
	t.Run(map[bool]string{false: "heartbeat", true: "disconnect"}[disconnect], func(t *testing.T) {
		writer := &postprocessObservedWriter{ResponseRecorder: httptest.NewRecorder(), heartbeat: make(chan struct{}, 4), failPreview: disconnect}
		c, _ := gin.CreateTestContext(writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		p := postprocessor(16, 16)
		p.ctx, p.cancel = context.WithCancel(c.Request.Context())
		defer p.Cancel()
		calls := 0
		p.upscale = func(ctx context.Context, _ image.Image, _, _ int) (image.Image, error) {
			calls++
			for i := 0; i < 1; i++ {
				select {
				case <-writer.heartbeat:
				case <-time.After(7 * time.Second):
					return nil, errors.New("heartbeat did not arrive")
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return image.NewNRGBA(image.Rect(0, 0, 16, 16)), nil
		}
		item := map[string]any{"type": "image_generation_call", "id": "ig_wait", "result": original.B64JSON, "output_format": "png", "status": "completed"}
		events := []string{postprocessStreamEvent(t, map[string]any{"type": "response.output_item.done", "item": item, "output_index": 0}), postprocessStreamEvent(t, map[string]any{"type": "response.completed", "response": map[string]any{"output": []any{item}, "usage": map[string]int{"input_tokens": 9, "output_tokens": 11}}})}
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + strings.Join(events, "\n\ndata: ") + "\n\ndata: [DONE]\n\n"))}
		cfg := &config.Config{}
		cfg.Gateway.ImageStreamKeepaliveInterval = 1
		cfg.Gateway.ImageStreamDataIntervalTimeout = 1
		svc := &OpenAIGatewayService{cfg: cfg}
		task := &OpenAIImageTask{Stream: true, Downstream: OpenAIImageProtocolResponses, PartialImages: postprocessPartialImages(3), Model: "gpt-image-2", imagePostProcessor: p}
		result, err := svc.streamOpenAIImageResponsesToClient(c, resp, task, "gpt-image-2", "gpt-image-2", &Account{ID: 1}, time.Now(), NewFirstByteTracker(time.Now()), "https://upstream.test/responses")
		require.NoError(t, err)
		require.Equal(t, 9, result.Usage.InputTokens)
		require.Equal(t, 11, result.Usage.OutputTokens)
		require.True(t, result.ResponsesFinalUsageCaptured)
		require.False(t, result.UpstreamError)
		if disconnect {
			require.Zero(t, calls)
			require.True(t, result.ClientDisconnected)
			require.ErrorIs(t, p.ctx.Err(), context.Canceled)
			require.NotContains(t, writer.Body.String(), "response.completed")
		} else {
			require.Equal(t, 1, calls)
			require.True(t, result.StreamCompleted)
			require.False(t, result.ClientDisconnected)
			require.Contains(t, writer.Body.String(), ":\n\n")
		}
	})
}

func postprocessPartialImages(value int) *int { return &value }

func postprocessStreamEvent(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	return string(data)
}

func TestOpenAIImageOriginalStreamMultiImageDelivery(t *testing.T) {
	for _, failure := range []bool{false, true} {
		for _, urls := range []bool{false, true} {
			t.Run(fmt.Sprintf("failure=%t/url=%t", failure, urls), func(t *testing.T) {
				p := postprocessor(16, 16)
				p.original = true
				output := upscaleWebP(t, 16, 16)
				encodedOutput := base64.StdEncoding.EncodeToString(output)
				originals := []OpenAIImageArtifact{postprocessFixture(t, 8, 8), postprocessFixture(t, 9, 9)}
				calls := 0
				p.upscaleBytes = func(_ context.Context, input []byte) (*ImageUpscaleBytesResult, error) {
					require.Equal(t, originals[calls].B64JSON, base64.StdEncoding.EncodeToString(input))
					calls++
					if failure {
						return nil, errors.New("dispatcher unavailable")
					}
					return &ImageUpscaleBytesResult{Data: output, MIME: "image/webp", Width: 16, Height: 16}, nil
				}
				p.fetch = func(_ context.Context, url string) (string, error) {
					for i := range originals {
						if url == fmt.Sprintf("https://images.test/%d.png", i) {
							return originals[i].B64JSON, nil
						}
					}
					return "", errors.New("unexpected source")
				}
				task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, PartialImages: postprocessPartialImages(3), imagePostProcessor: p}
				if urls {
					task.ResponseFormat = "url"
				}
				storage := &postprocessStorage{}
				stream := newOpenAIImageStreamPostProcessor(task, storage)
				var items []any
				var finalItems []string
				for i, original := range originals {
					item := map[string]any{"id": fmt.Sprintf("ig_%d", i), "type": "image_generation_call", "result": original.B64JSON, "output_format": "png"}
					if urls {
						delete(item, "result")
						item["url"] = fmt.Sprintf("https://images.test/%d.png", i)
					}
					items = append(items, item)
					var previews []string
					done := stream.Rewrite(postprocessStreamEvent(t, map[string]any{"type": "response.output_item.done", "output_index": i, "item": item}), func(data string) error { previews = append(previews, data); return nil })
					require.Len(t, previews, 1)
					require.Equal(t, original.B64JSON, gjson.Get(previews[0], "partial_image_b64").String())
					finalItems = append(finalItems, gjson.Get(done, "item").Raw)
					want := encodedOutput
					format := "webp"
					if failure {
						want, format = original.B64JSON, "png"
					}
					if urls {
						require.Len(t, storage.seen, i+1)
						require.Equal(t, want, storage.seen[i].B64JSON)
						require.Equal(t, "image/"+format, storage.seen[i].MIMEType)
					} else {
						require.Equal(t, want, gjson.Get(done, "item.result").String())
					}
					require.Equal(t, format, gjson.Get(done, "item.output_format").String())
				}
				completed := stream.Rewrite(postprocessStreamEvent(t, map[string]any{"type": "response.completed", "response": map[string]any{"output": items, "usage": map[string]int{"input_tokens": 9, "output_tokens": 11}}}), nil)
				for i, item := range finalItems {
					require.JSONEq(t, item, gjson.Get(completed, fmt.Sprintf("response.output.%d", i)).Raw)
				}
				require.Equal(t, 2, calls)
				require.Equal(t, int64(11), gjson.Get(completed, "response.usage.output_tokens").Int())
			})
		}
	}
}

func TestOpenAIImagePostprocessStreamFinalConsistency(t *testing.T) {
	original := postprocessFixture(t, 8, 8)
	for _, failure := range []bool{false, true} {
		for _, urls := range []bool{false, true} {
			t.Run(postprocessStreamEvent(t, []bool{failure, urls}), func(t *testing.T) {
				calls := 0
				p := postprocessor(16, 16)
				p.upscale = func(context.Context, image.Image, int, int) (image.Image, error) {
					calls++
					if failure {
						return nil, errors.New("unavailable")
					}
					return image.NewNRGBA(image.Rect(0, 0, 16, 16)), nil
				}
				task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, PartialImages: postprocessPartialImages(3), imagePostProcessor: p}
				if urls {
					task.ResponseFormat = "url"
				}
				storage := &postprocessStorage{}
				stream := newOpenAIImageStreamPostProcessor(task, storage)
				partial := `{"type":"response.image_generation_call.partial_image","item_id":"ig_a","output_index":2,"partial_image_index":4,"partial_image_b64":"preview"}`
				require.Equal(t, int64(0), gjson.Get(stream.Rewrite(partial, nil), "partial_image_index").Int())
				var previews []string
				emit := func(data string) error { previews = append(previews, data); return nil }
				item := map[string]any{"type": "image_generation_call", "id": "ig_a", "result": original.B64JSON, "output_format": "png", "status": "completed"}
				done := stream.Rewrite(postprocessStreamEvent(t, map[string]any{"type": "response.output_item.done", "output_index": 2, "item": item}), emit)
				completed := stream.Rewrite(postprocessStreamEvent(t, map[string]any{"type": "response.completed", "response": map[string]any{"output": []any{map[string]any{"type": "message"}, map[string]any{"type": "message"}, item}, "usage": map[string]int{"input_tokens": 9, "output_tokens": 11}}}), emit)
				require.Equal(t, 1, calls)
				require.Len(t, previews, 1)
				require.Equal(t, int64(1), gjson.Get(previews[0], "partial_image_index").Int())
				require.Equal(t, "ig_a", gjson.Get(previews[0], "item_id").String())
				require.Equal(t, int64(2), gjson.Get(previews[0], "output_index").Int())
				require.Equal(t, gjson.Get(done, "item").Raw, gjson.Get(completed, "response.output.2").Raw)
				require.Equal(t, int64(11), gjson.Get(completed, "response.usage.output_tokens").Int())
				if urls {
					require.Len(t, storage.seen, 1)
					require.Equal(t, "https://storage.test/final.png", gjson.Get(done, "item.url").String())
				} else {
					require.Empty(t, storage.seen)
					result := gjson.Get(done, "item.result").String()
					if failure {
						require.Equal(t, original.B64JSON, result)
					} else {
						require.NotEqual(t, original.B64JSON, result)
						require.Equal(t, "16x16", gjson.Get(done, "item.size").String())
					}
				}
			})
		}
	}
}

func TestOpenAIImagePostprocessURLPreviewBeforeDispatch(t *testing.T) {
	original := postprocessFixture(t, 8, 8)
	for _, failure := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "fallback"}[failure], func(t *testing.T) {
			p := postprocessor(16, 16)
			p.fetch = func(context.Context, string) (string, error) { return original.B64JSON, nil }
			var previews []string
			calls := 0
			p.upscale = func(context.Context, image.Image, int, int) (image.Image, error) {
				calls++
				require.Len(t, previews, 1, "downloaded original must be delivered before dispatch")
				require.Equal(t, original.B64JSON, gjson.Get(previews[0], "partial_image_b64").String())
				if failure {
					return nil, errors.New("unavailable")
				}
				return image.NewNRGBA(image.Rect(0, 0, 16, 16)), nil
			}
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, PartialImages: postprocessPartialImages(3), imagePostProcessor: p}
			stream := newOpenAIImageStreamPostProcessor(task, nil)
			item := map[string]any{"id": "ig_url", "type": "image_generation_call", "url": "https://images.test/original.png"}
			done := stream.Rewrite(postprocessStreamEvent(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item}), func(data string) error { previews = append(previews, data); return nil })
			require.Equal(t, 1, calls)
			require.Len(t, previews, 1)
			final := gjson.Get(done, "item.result").String()
			require.NotEmpty(t, final)
			if failure {
				require.Equal(t, original.B64JSON, final)
			} else {
				require.NotEqual(t, original.B64JSON, final)
			}
		})
	}
}

func TestOpenAIImagePostprocessTerminalAliases(t *testing.T) {
	original := postprocessFixture(t, 8, 8)
	for _, kind := range []string{"image_generation_call", "image_generation"} {
		task := &OpenAIImageTask{imagePostProcessor: postprocessor(4, 4)}
		stream := newOpenAIImageStreamPostProcessor(task, nil)
		item := map[string]any{"type": kind, "id": "ig_alias", "result": original.B64JSON, "b64_json": original.B64JSON, "mime_type": "image/png", "width": 8, "height": 8}
		done := stream.Rewrite(postprocessStreamEvent(t, map[string]any{"type": "response.output_item.done", "item": item}), nil)
		require.NotEqual(t, original.B64JSON, gjson.Get(done, "item.result").String())
		require.Equal(t, gjson.Get(done, "item.result").String(), gjson.Get(done, "item.b64_json").String())
		require.Equal(t, int64(4), gjson.Get(done, "item.width").Int())
		require.Equal(t, int64(4), gjson.Get(done, "item.height").Int())
	}
	task := &OpenAIImageTask{imagePostProcessor: postprocessor(4, 4)}
	stream := newOpenAIImageStreamPostProcessor(task, nil)
	done := stream.Rewrite(postprocessStreamEvent(t, map[string]any{"type": "response.image_generation_call.completed", "item_id": "ig_lifecycle", "result": original.B64JSON}), nil)
	require.NotEqual(t, original.B64JSON, gjson.Get(done, "result").String())
	require.Equal(t, "4x4", gjson.Get(done, "size").String())
}

func TestOpenAIImagePostprocessNativeMultipleFinals(t *testing.T) {
	p := postprocessor(4, 4)
	task := &OpenAIImageTask{imagePostProcessor: p}
	stream := newOpenAIImageStreamPostProcessor(task, nil)
	first, second := postprocessFixture(t, 8, 8), postprocessFixture(t, 16, 8)
	one := stream.Rewrite(postprocessStreamEvent(t, map[string]any{"type": "image_generation.completed", "b64_json": first.B64JSON}), nil)
	two := stream.Rewrite(postprocessStreamEvent(t, map[string]any{"type": "image_generation.completed", "b64_json": second.B64JSON}), nil)
	require.NotEqual(t, gjson.Get(one, "b64_json").String(), gjson.Get(two, "b64_json").String())
	require.Len(t, stream.images, 2)
}

func TestOpenAIImagePostprocessDirectStreamUsageAndOrder(t *testing.T) {
	gin.SetMode(gin.TestMode)
	original := postprocessFixture(t, 8, 8)
	p := postprocessor(16, 16)
	calls := 0
	p.upscale = func(context.Context, image.Image, int, int) (image.Image, error) {
		calls++
		return image.NewNRGBA(image.Rect(0, 0, 16, 16)), nil
	}
	item := map[string]any{"type": "image_generation_call", "id": "ig_one", "result": original.B64JSON, "output_format": "png", "status": "completed"}
	events := []string{
		`{"type":"response.created","response":{"id":"resp_one","output":[]}}`,
		`{"type":"response.image_generation_call.partial_image","item_id":"ig_one","output_index":0,"partial_image_index":0,"partial_image_b64":"preview"}`,
		postprocessStreamEvent(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item}),
		postprocessStreamEvent(t, map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_one", "output": []any{item}, "usage": map[string]int{"input_tokens": 9, "output_tokens": 11}}}),
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request = c.Request.WithContext(WithOpenAIResponsesImageProgressWriter(c.Request.Context(), NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")))
	p.ctx = c.Request.Context()
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + strings.Join(events, "\n\ndata: ") + "\n\ndata: [DONE]\n\n"))}
	task := &OpenAIImageTask{Stream: true, Downstream: OpenAIImageProtocolResponses, PartialImages: postprocessPartialImages(3), Model: "gpt-image-2", imagePostProcessor: p}
	s := &OpenAIGatewayService{}
	result, err := s.streamOpenAIImageResponsesToClient(c, resp, task, "gpt-image-2", "gpt-image-2", &Account{ID: 1}, time.Now(), NewFirstByteTracker(time.Now()), "https://upstream.test/v1/responses")
	require.NoError(t, err)
	require.True(t, result.StreamedDirect)
	require.True(t, result.StreamCompleted)
	require.Equal(t, 1, calls)
	require.Equal(t, 9, result.Usage.InputTokens)
	require.Equal(t, 11, result.Usage.OutputTokens)
	require.True(t, result.ResponsesFinalUsageCaptured)
	output := rec.Body.String()
	require.Equal(t, 1, strings.Count(output, `"type":"response.created"`))
	var done, completed string
	var partialCount int
	for _, line := range strings.Split(output, "\n") {
		data, ok := extractOpenAISSEDataLine(line)
		if !ok {
			continue
		}
		switch gjson.Get(data, "type").String() {
		case "response.image_generation_call.partial_image":
			partialCount++
		case "response.output_item.done":
			done = gjson.Get(data, "item.result").String()
		case "response.completed":
			completed = gjson.Get(data, "response.output.0.result").String()
		}
	}
	require.Equal(t, 2, partialCount)
	require.NotEqual(t, original.B64JSON, done)
	require.Equal(t, done, completed)
	require.Less(t, strings.Index(output, `"partial_image_index":1`), strings.Index(output, `"type":"response.output_item.done"`))
	require.True(t, strings.HasSuffix(output, "data: [DONE]\n\n"))
}

func TestOpenAIImagePostprocessImagesBridgePartialAndFinal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	original := postprocessFixture(t, 16, 16)
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run(string(downstream), func(t *testing.T) {
			partial := postprocessStreamEvent(t, map[string]any{"type": "image_generation.partial_image", "b64_json": original.B64JSON, "partial_image_index": 0, "output_format": "png"})
			final := postprocessStreamEvent(t, map[string]any{"type": "image_generation.completed", "b64_json": original.B64JSON, "output_format": "png", "usage": map[string]int{"input_tokens": 9, "output_tokens": 11}})
			upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + partial + "\n\ndata: " + final + "\n\ndata: [DONE]\n\n"))}}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			if downstream == OpenAIImageProtocolResponses {
				c.Request = c.Request.WithContext(WithOpenAIResponsesImageProgressWriter(c.Request.Context(), NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")))
			}
			s := &OpenAIGatewayService{httpUpstream: upstream}
			task := &OpenAIImageTask{Downstream: downstream, PartialImages: postprocessPartialImages(3), Model: "gpt-image-2", Prompt: "cat", Endpoint: openAIImagesGenerationsEndpoint, N: 1, Size: "8x8", Stream: true}
			task.SetOpenAIImageUpscalePolicy(nil, "true")
			result, err := s.ForwardOpenAIImageByRoute(c.Request.Context(), c, testOpenAIImageImagesAPIKeyAccount(nil), task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: downstream}, "")
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, 9, result.Usage.InputTokens)
			output := rec.Body.String()
			require.Contains(t, output, "partial_image")
			require.Contains(t, output, original.B64JSON)
			var finalB64, previewID, finalID string
			for _, line := range strings.Split(output, "\n") {
				data, ok := extractOpenAISSEDataLine(line)
				if !ok {
					continue
				}
				switch gjson.Get(data, "type").String() {
				case "image_generation.completed":
					finalB64 = gjson.Get(data, "b64_json").String()
				case "response.image_generation_call.partial_image":
					previewID = gjson.Get(data, "item_id").String()
				case "response.output_item.done":
					if gjson.Get(data, "item.type").String() == "image_generation_call" {
						finalID = gjson.Get(data, "item.id").String()
						finalB64 = gjson.Get(data, "item.result").String()
					}
				}
			}
			require.NotEmpty(t, finalB64)
			require.NotEqual(t, original.B64JSON, finalB64)
			img, _ := postprocessDecode(t, OpenAIImageArtifact{B64JSON: finalB64})
			require.Equal(t, 8, img.Bounds().Dx())
			if downstream == OpenAIImageProtocolResponses {
				require.NotEmpty(t, previewID)
				require.Equal(t, previewID, finalID)
			}
		})
	}
}
