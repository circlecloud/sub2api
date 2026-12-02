//go:build unit

package service

import (
	"context"
	"fmt"
	"image"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCodexNativeImageStreamHeartbeatAndStorage(t *testing.T) {
	original := postprocessFixture(t, 8, 8)
	writer := &postprocessObservedWriter{ResponseRecorder: httptest.NewRecorder(), heartbeat: make(chan struct{}, 4)}
	c, _ := gin.CreateTestContext(writer)
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	budget := 1
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Stream: true, Endpoint: openAIImagesGenerationsEndpoint, PartialImages: &budget, ResponseFormat: "url"}
	p := postprocessor(16, 16)
	p.ctx, p.cancel = context.WithCancel(c.Request.Context())
	defer p.Cancel()
	task.imagePostProcessor = p
	p.preview = newOpenAIImagePreviewEmitter(c, task)
	stop := p.preview.startKeepalive(time.Millisecond)
	defer stop()
	p.upscale = func(ctx context.Context, _ image.Image, _, _ int) (image.Image, error) {
		for i := 0; i < 2; i++ {
			select {
			case <-writer.heartbeat:
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(5 * time.Second):
				return nil, fmt.Errorf("native upscale heartbeat missing")
			}
		}
		return image.NewNRGBA(image.Rect(0, 0, 16, 16)), nil
	}
	body := fmt.Sprintf("data: {\"type\":\"image_generation.completed\",\"output_index\":0,\"b64_json\":%q,\"output_format\":\"png\",\"usage\":{\"input_tokens\":9,\"output_tokens\":11}}\n\n", original.B64JSON)
	storage := &postprocessStorage{}
	svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: codexImageTestResponse(200, strings.Repeat(body, 10), "text/event-stream")}, openAIChatImageObjectStorage: storage}
	result, err := svc.forwardOpenAIImageToCodexImages(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), task, "")
	stop()
	require.NoError(t, err)
	require.True(t, result.StreamCompleted)
	require.Len(t, storage.seen, 1)
	require.Equal(t, "16x16", detectOpenAIImageResultSize(storage.seen[0].B64JSON))
	require.Contains(t, writer.Body.String(), ":\n\n")
	require.Contains(t, writer.Body.String(), "https://storage.test/final.png")
	for _, line := range strings.Split(writer.Body.String(), "\n") {
		data := strings.TrimPrefix(line, "data: ")
		if gjson.Get(data, "type").String() == "image_generation.completed" {
			require.Equal(t, "https://storage.test/final.png", gjson.Get(data, "url").String())
			require.Equal(t, "16x16", detectOpenAIImageResultSize(gjson.Get(data, "b64_json").String()))
		}
	}
	require.Equal(t, 11, result.Usage.OutputTokens)
}

func TestCodexBufferedImageIdentityAndURL(t *testing.T) {
	original := postprocessFixture(t, 8, 8)
	body := fmt.Sprintf(`{"data":[{"id":"image_second","output_index":1,"b64_json":%q,"url":"https://storage.test/original.png"},{"id":"image_first","output_index":0,"b64_json":%q}]}`, original.B64JSON, original.B64JSON)
	svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: codexImageTestResponse(200, body, "application/json")}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint}
	result, err := svc.forwardOpenAIImageToCodexImages(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), task, "")
	require.NoError(t, err)
	require.Len(t, result.Images, 2)
	require.Equal(t, "image_second", result.Images[0].sourceItemID)
	require.NotNil(t, result.Images[0].sourceOutputIndex)
	require.Equal(t, 1, *result.Images[0].sourceOutputIndex)
	require.Equal(t, "https://storage.test/original.png", result.Images[0].URL)
	require.Equal(t, "image_first", result.Images[1].sourceItemID)
	require.NotNil(t, result.Images[1].sourceOutputIndex)
	require.Zero(t, *result.Images[1].sourceOutputIndex)
}

func TestCodexNativeImageStreamPartialBudgetAndProcessing(t *testing.T) {
	original := postprocessFixture(t, 8, 8)
	for _, edits := range []bool{false, true} {
		for _, enabled := range []bool{false, true} {
			for _, budget := range []int{-1, 0, 1, 2, 3} {
				t.Run(fmt.Sprintf("edits_%t/enabled_%t/N_%d", edits, enabled, budget), func(t *testing.T) {
					recorder := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(recorder)
					c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
					task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Stream: true, Endpoint: openAIImagesGenerationsEndpoint}
					if edits {
						task.Endpoint = openAIImagesEditsEndpoint
						task.InputImageURLs = []string{"data:image/png;base64," + original.B64JSON}
					}
					if budget >= 0 {
						task.PartialImages = &budget
					}
					calls := 0
					if enabled {
						p := postprocessor(16, 16)
						p.ctx, p.cancel = context.WithCancel(c.Request.Context())
						defer p.Cancel()
						p.upscale = func(context.Context, image.Image, int, int) (image.Image, error) {
							calls++
							return image.NewNRGBA(image.Rect(0, 0, 16, 16)), nil
						}
						task.imagePostProcessor = p
					}
					var events strings.Builder
					for i := 0; i < 5; i++ {
						fmt.Fprintf(&events, "data: {\"type\":\"image_generation.partial_image\",\"output_index\":0,\"partial_image_index\":%d,\"b64_json\":\"upstream-%d\"}\n\n", i, i)
					}
					final := fmt.Sprintf("data: {\"type\":\"image_generation.completed\",\"output_index\":0,\"b64_json\":%q,\"output_format\":\"png\",\"usage\":{\"input_tokens\":9,\"output_tokens\":11}}\n\n", original.B64JSON)
					events.WriteString(final)
					events.WriteString(final)
					recorderUpstream := &httpUpstreamRecorder{resp: codexImageTestResponse(200, events.String(), "text/event-stream")}
					svc := &OpenAIGatewayService{httpUpstream: recorderUpstream}
					result, err := svc.forwardOpenAIImageToCodexImages(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), task, "")
					require.NoError(t, err)
					require.True(t, result.StreamedDirect)
					require.True(t, result.StreamCompleted)
					require.Equal(t, 9, result.Usage.InputTokens)
					require.Equal(t, 11, result.Usage.OutputTokens)
					partials, finals, originalPreviews := 0, 0, 0
					for _, line := range strings.Split(recorder.Body.String(), "\n") {
						if !strings.HasPrefix(line, "data: ") {
							continue
						}
						data := strings.TrimPrefix(line, "data: ")
						kind := gjson.Get(data, "type").String()
						if strings.HasSuffix(kind, ".partial_image") {
							partials++
							if gjson.Get(data, "b64_json").String() == original.B64JSON {
								originalPreviews++
							}
						}
						if strings.HasSuffix(kind, ".completed") {
							finals++
							want := "8x8"
							if enabled {
								want = "16x16"
							}
							require.Equal(t, want, detectOpenAIImageResultSize(gjson.Get(data, "b64_json").String()))
						}
						if edits && (strings.HasSuffix(kind, ".partial_image") || strings.HasSuffix(kind, ".completed")) {
							require.True(t, strings.HasPrefix(kind, "image_edit."), kind)
						}
					}
					require.Equal(t, max(0, budget), partials)
					require.Equal(t, 2, finals)
					if enabled {
						require.Equal(t, 1, calls)
						if budget > 0 {
							require.Equal(t, 1, originalPreviews)
						}
					} else {
						require.Zero(t, calls)
					}
				})
			}
		}
	}
}

func TestCodexNativeImageStreamPreviewDisconnectDrainsUsage(t *testing.T) {
	original := postprocessFixture(t, 8, 8)
	writer := &postprocessObservedWriter{ResponseRecorder: httptest.NewRecorder(), failPreview: true}
	c, _ := gin.CreateTestContext(writer)
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	p := postprocessor(16, 16)
	p.ctx, p.cancel = context.WithCancel(c.Request.Context())
	defer p.Cancel()
	calls := 0
	p.upscale = func(context.Context, image.Image, int, int) (image.Image, error) {
		calls++
		return image.NewNRGBA(image.Rect(0, 0, 16, 16)), nil
	}
	budget := 1
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Stream: true, Endpoint: openAIImagesGenerationsEndpoint, PartialImages: &budget, imagePostProcessor: p}
	body := fmt.Sprintf("data: {\"type\":\"image_generation.completed\",\"b64_json\":%q,\"output_format\":\"png\",\"usage\":{\"input_tokens\":9,\"output_tokens\":11}}\n\n", original.B64JSON)
	svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: codexImageTestResponse(200, body, "text/event-stream")}}
	result, err := svc.forwardOpenAIImageToCodexImages(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), task, "")
	require.NoError(t, err)
	require.True(t, result.ClientDisconnected)
	require.Equal(t, 9, result.Usage.InputTokens)
	require.Equal(t, 11, result.Usage.OutputTokens)
	require.ErrorIs(t, p.ctx.Err(), context.Canceled)
	require.Zero(t, calls)
	require.NotContains(t, writer.Body.String(), "image_generation.completed")
}
