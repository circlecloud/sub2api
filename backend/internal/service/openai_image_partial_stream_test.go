package service

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIImagePostprocessCachedIdentityThroughImagesEgress(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	processor := postprocessor(8, 8)
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Stream: true, PartialImages: postprocessPartialImages(1), imagePostProcessor: processor, Endpoint: openAIImagesGenerationsEndpoint}
	emitter := newOpenAIImagePreviewEmitter(c, task)
	original := postprocessFixture(t, 16, 16)
	images := []OpenAIImageArtifact{original, original}
	for i, index := range []int{1, 0} {
		images[i].sourceItemID = fmt.Sprintf("ig_%d", index)
		images[i].sourceOutputIndex = postprocessPartialImages(index)
	}
	emitter.bindFinalImages(images)
	for i, source := range images {
		images[i] = processor.ProcessWithPreview(source, func(preview OpenAIImageArtifact) {
			require.Equal(t, source.sourceItemID, preview.sourceItemID)
			require.Equal(t, *source.sourceOutputIndex, *preview.sourceOutputIndex)
			emitter.emit(preview, i, true)
		})
		require.Equal(t, source.sourceItemID, images[i].sourceItemID)
		require.Equal(t, *source.sourceOutputIndex, *images[i].sourceOutputIndex)
	}
	require.Len(t, processor.cache, 1)
	require.NoError(t, WriteOpenAIImageImagesEgress(c, task, &OpenAIImageResult{Images: images, Model: "gpt-image-2"}))
	var previews, finals []int
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		data, ok := extractOpenAISSEDataLine(line)
		if !ok {
			continue
		}
		switch gjson.Get(data, "type").String() {
		case "image_generation.partial_image":
			previews = append(previews, int(gjson.Get(data, "output_index").Int()))
		case "image_generation.completed":
			finals = append(finals, int(gjson.Get(data, "output_index").Int()))
		}
	}
	require.Equal(t, []int{1, 0}, previews)
	require.Equal(t, []int{1, 0}, finals)
}

func TestOpenAIImagePartialBudgetDirectDefaultAndZero(t *testing.T) {
	gin.SetMode(gin.TestMode)
	original := postprocessFixture(t, 16, 16)
	for _, budget := range []*int{nil, postprocessPartialImages(0)} {
		for _, enabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("budget_%v/enabled_%t", budget, enabled), func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Stream: true, Model: "gpt-image-2", PartialImages: budget}
				if enabled {
					task.imagePostProcessor = postprocessor(8, 8)
				}
				item := map[string]any{"type": "image_generation_call", "id": "ig_final", "result": original.B64JSON}
				frames := []string{
					`{"type":"response.output_text.delta","delta":"hello"}`,
					`{"type":"response.reasoning_text.delta","delta":"reason"}`,
					`{"type":"response.image_generation_call.partial_image","item_id":"ig_final","output_index":0,"partial_image_index":0,"partial_image_b64":"forbidden_preview"}`,
					postprocessStreamEvent(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item}),
					postprocessStreamEvent(t, map[string]any{"type": "response.completed", "response": map[string]any{"output": []any{item}, "usage": map[string]int{"input_tokens": 9, "output_tokens": 11}}}),
				}
				resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + strings.Join(frames, "\n\ndata: ") + "\n\ndata: [DONE]\n\n"))}
				svc := &OpenAIGatewayService{cfg: &config.Config{}}
				result, err := svc.streamOpenAIImageResponsesToClient(c, resp, task, "gpt-image-2", "gpt-image-2", &Account{ID: 1}, time.Now(), NewFirstByteTracker(time.Now()), "https://upstream.test/responses")
				require.NoError(t, err)
				require.Equal(t, 9, result.Usage.InputTokens)
				require.Equal(t, 11, result.Usage.OutputTokens)
				output := rec.Body.String()
				require.NotContains(t, output, "partial_image")
				require.Contains(t, output, "hello")
				require.Contains(t, output, "reason")
				require.Contains(t, output, "[DONE]")
				finals := 0
				for _, line := range strings.Split(output, "\n") {
					data, ok := extractOpenAISSEDataLine(line)
					if !ok {
						continue
					}
					var encoded string
					switch gjson.Get(data, "type").String() {
					case "response.output_item.done":
						encoded = gjson.Get(data, "item.result").String()
					case "response.completed":
						encoded = gjson.Get(data, "response.output.0.result").String()
					default:
						continue
					}
					finals++
					if enabled {
						require.NotEqual(t, original.B64JSON, encoded)
						require.NotEmpty(t, encoded)
					} else {
						require.Equal(t, original.B64JSON, encoded)
					}
				}
				require.Equal(t, 2, finals)
			})
		}
	}
}
