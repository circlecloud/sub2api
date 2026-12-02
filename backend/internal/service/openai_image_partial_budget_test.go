package service

import (
	"context"
	"errors"
	"fmt"
	"image"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIImagePartialBudget(t *testing.T) {
	original := postprocessFixture(t, 8, 8)
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolResponses, OpenAIImageProtocolImages} {
		for _, enabled := range []bool{false, true} {
			for _, requested := range []int{-1, 0, 1, 2, 3} {
				for _, failure := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/enabled_%t/n_%d/failure_%t", protocol, enabled, requested, failure), func(t *testing.T) {
						task := &OpenAIImageTask{Downstream: protocol}
						if requested >= 0 {
							task.PartialImages = postprocessPartialImages(requested)
						}
						calls := 0
						if enabled {
							task.imagePostProcessor = postprocessor(16, 16)
							task.imagePostProcessor.upscale = func(context.Context, image.Image, int, int) (image.Image, error) {
								calls++
								if failure {
									return nil, errors.New("unavailable")
								}
								return image.NewNRGBA(image.Rect(0, 0, 16, 16)), nil
							}
						}
						stream := newOpenAIImageStreamPostProcessor(task, nil)
						for itemIndex := 0; itemIndex < 2; itemIndex++ {
							id := fmt.Sprintf("ig_%d", itemIndex)
							sent := 0
							kind, field := "response.image_generation_call.partial_image", "partial_image_b64"
							if protocol == OpenAIImageProtocolImages {
								kind, field = "image_generation.partial_image", "b64_json"
							}
							for partialIndex := 0; partialIndex < 6; partialIndex++ {
								partial := postprocessStreamEvent(t, map[string]any{"type": kind, "item_id": id, "partial_image_index": partialIndex, field: fmt.Sprintf("preview%d", partialIndex)})
								out := stream.Rewrite(partial, nil)
								if out != "" {
									require.Equal(t, int64(sent), gjson.Get(out, "partial_image_index").Int())
									sent++
								}
								require.Empty(t, stream.Rewrite(partial, nil), "duplicate partial must not consume another slot")
							}
							local := 0
							emit := func(data string) error {
								local++
								require.Equal(t, original.B64JSON, gjson.Get(data, field).String())
								return nil
							}
							item := map[string]any{"type": "image_generation_call", "id": id, "result": original.B64JSON}
							var terminal string
							if protocol == OpenAIImageProtocolResponses {
								terminal = postprocessStreamEvent(t, map[string]any{"type": "response.output_item.done", "item": item})
							} else {
								terminal = postprocessStreamEvent(t, map[string]any{"type": "image_generation.completed", "item_id": id, "b64_json": original.B64JSON})
							}
							final := stream.Rewrite(terminal, emit)
							require.NotEmpty(t, final)
							require.Equal(t, final, stream.Rewrite(terminal, emit))
							budget := max(requested, 0)
							if enabled && budget > 0 {
								require.Equal(t, 1, local)
								require.Equal(t, budget-1, sent)
							} else {
								require.Zero(t, local)
								require.Equal(t, budget, sent)
							}
							resultPath := "item.result"
							if protocol == OpenAIImageProtocolImages {
								resultPath = "b64_json"
							}
							if enabled && !failure {
								require.NotEqual(t, original.B64JSON, gjson.Get(final, resultPath).String())
							} else {
								require.Equal(t, original.B64JSON, gjson.Get(final, resultPath).String())
							}
						}
						if enabled {
							require.Equal(t, 1, calls, "same-content items reuse processing, not preview identity")
						} else {
							require.Zero(t, calls)
						}
						for _, text := range []string{`{"type":"response.output_text.delta","delta":"hello"}`, `{"type":"response.reasoning_text.delta","delta":"reason"}`, `{"type":"error","message":"failed"}`, `{"type":"image_upscale.started"}`} {
							require.Equal(t, text, stream.Rewrite(text, nil))
						}
					})
				}
			}
		}
	}
}

func TestOpenAIImagePostprocessNativeURLRetainsFinalBase64(t *testing.T) {
	original := postprocessFixture(t, 16, 16)
	for _, preserve := range []bool{false, true} {
		t.Run(fmt.Sprint(preserve), func(t *testing.T) {
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, ResponseFormat: "url", imagePostProcessor: postprocessor(8, 8)}
			storage := &postprocessStorage{}
			stream := newOpenAIImageStreamPostProcessor(task, storage)
			stream.preserveNativeBase64 = preserve
			terminal := postprocessStreamEvent(t, map[string]any{"type": "image_generation.completed", "output_index": 0, "b64_json": original.B64JSON})
			final := stream.Rewrite(terminal, nil)
			require.Equal(t, "https://storage.test/final.png", gjson.Get(final, "url").String())
			encoded := gjson.Get(final, "b64_json").String()
			if preserve {
				require.NotEmpty(t, encoded)
				require.NotEqual(t, original.B64JSON, encoded)
				decoded, _ := postprocessDecode(t, OpenAIImageArtifact{B64JSON: encoded})
				require.Equal(t, 8, decoded.Bounds().Dx())
			} else {
				require.Empty(t, encoded)
			}
		})
	}
}

func TestOpenAIImagePartialBudgetSameSize(t *testing.T) {
	original := postprocessFixture(t, 8, 8)
	task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, PartialImages: postprocessPartialImages(1), imagePostProcessor: postprocessor(8, 8)}
	stream := newOpenAIImageStreamPostProcessor(task, nil)
	terminal := postprocessStreamEvent(t, map[string]any{"type": "response.output_item.done", "item": map[string]any{"id": "ig_same", "type": "image_generation_call", "result": original.B64JSON}})
	final := stream.Rewrite(terminal, func(string) error { t.Error("same-size final must not produce original preview"); return nil })
	require.Equal(t, original.B64JSON, gjson.Get(final, "item.result").String())
}

func TestOpenAIImagePartialBudgetIngressToolAuthority(t *testing.T) {
	for _, tc := range []struct {
		tool      string
		top, want int
	}{{`"partial_images":0`, 3, 0}, {`"partial_images":2`, 1, 2}, {`"description":"image"`, 3, 0}} {
		body := []byte(fmt.Sprintf(`{"model":"gpt-image-2","input":"cat","partial_images":%d,"tools":[{"type":"image_generation",%s}]}`, tc.top, tc.tool))
		task, err := ParseOpenAIResponsesImageTask(body)
		require.NoError(t, err)
		require.Equal(t, tc.want, task.partialImageLimit())
		if tc.want > 0 {
			require.NotNil(t, task.PartialImages)
			require.Equal(t, tc.want, *task.PartialImages)
		} else if task.PartialImages != nil {
			require.Zero(t, *task.PartialImages)
		}
		cloned := cloneOpenAIImageTask(task)
		cloned.PartialImages = nil
		require.Equal(t, tc.want, cloned.partialImageLimit())
	}
}
