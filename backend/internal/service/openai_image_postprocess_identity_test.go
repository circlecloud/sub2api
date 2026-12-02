package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestBufferedImagePreviewIdentity(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, mode := range []string{"distinct", "duplicate", "missing", "native/duplicate", "native/missing"} {
			t.Run(string(downstream)+"/"+mode, func(t *testing.T) {
				indexMode := strings.TrimPrefix(mode, "native/")
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
				limit := 2
				task := &OpenAIImageTask{Downstream: downstream, N: 2, PartialImages: &limit, imagePostProcessor: &openAIImagePostProcessor{}}
				emitter := newOpenAIImagePreviewEmitter(c, task)
				first, second := 3, 7
				if indexMode == "duplicate" {
					second = first
				}
				images := []OpenAIImageArtifact{
					{sourceItemID: "a", sourceOutputIndex: &first, B64JSON: "c2FtZQ=="},
					{sourceItemID: "b", sourceOutputIndex: &second, B64JSON: "c2FtZQ=="},
				}
				// Reverse arrival, repeated bytes, and an upstream that exceeds its budget.
				for _, item := range []struct {
					id, value string
					index     int
				}{{"b", "Yg==", second}, {"a", "YQ==", first}} {
					suffix := fmt.Sprintf(",\"output_index\":%d", item.index)
					if indexMode == "missing" {
						suffix = ""
					}
					kind, field := "response.image_generation_call.partial_image", "partial_image_b64"
					if strings.HasPrefix(mode, "native/") {
						kind, field = "image_generation.partial_image", "b64_json"
					}
					for i := 0; i < 10; i++ {
						emitter.observe(fmt.Sprintf(`{"type":%q,"item_id":%q,%q:%q%s}`, kind, item.id, field, item.value, suffix))
					}
				}
				require.Len(t, emitter.pending, 2)
				for _, previews := range emitter.pending {
					require.Len(t, previews, 1)
				}
				require.Empty(t, rec.Body.String())
				emitter.bindFinalImages(images)
				require.Equal(t, "a", images[0].sourceItemID)
				for i, image := range images {
					emitter.emit(image, i, true)
					emitter.emit(image, i, true)
				}
				counts := map[int]int{}
				values := map[int][]string{}
				forEachOpenAISSEDataPayload(rec.Body.String(), func(payload []byte) {
					value := gjson.ParseBytes(payload)
					if value.Get("partial_image_index").Exists() {
						index := int(value.Get("output_index").Int())
						require.Equal(t, counts[index], int(value.Get("partial_image_index").Int()))
						counts[index]++
						encoded := value.Get("b64_json").String()
						if downstream == OpenAIImageProtocolResponses {
							encoded = value.Get("partial_image_b64").String()
						}
						values[index] = append(values[index], encoded)
					}
				})
				firstIndex := openAIImageArtifactStreamIndex(task, images[0], 0)
				secondIndex := openAIImageArtifactStreamIndex(task, images[1], 1)
				require.NotEqual(t, firstIndex, secondIndex)
				require.Equal(t, map[int]int{firstIndex: 2, secondIndex: 2}, counts)
				require.Equal(t, []string{"YQ==", "c2FtZQ=="}, values[firstIndex])
				require.Equal(t, []string{"Yg==", "c2FtZQ=="}, values[secondIndex])
				if downstream == OpenAIImageProtocolImages {
					task.Stream = true
					require.NoError(t, WriteOpenAIImageImagesEgress(c, task, &OpenAIImageResult{Images: images}))
					var completed []int
					forEachOpenAISSEDataPayload(rec.Body.String(), func(payload []byte) {
						if gjson.GetBytes(payload, "type").String() == "image_generation.completed" {
							require.True(t, gjson.GetBytes(payload, "output_index").Exists())
							completed = append(completed, int(gjson.GetBytes(payload, "output_index").Int()))
						}
					})
					require.Equal(t, []int{firstIndex, secondIndex}, completed)
				}
				if downstream == OpenAIImageProtocolResponses {
					final := emitter.rewriteFinalBody([]byte(`{"output":[{"id":"a"},{"id":"b"}]}`))
					require.Equal(t, emitter.itemIDs[0], gjson.GetBytes(final, "output.0.id").String())
					require.Equal(t, emitter.itemIDs[1], gjson.GetBytes(final, "output.1.id").String())
				}
			})
		}
	}
}

func TestBufferedImagePreviewRetentionLimits(t *testing.T) {
	for _, bound := range []string{"bytes", "identities"} {
		t.Run(bound, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			limit := 2
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, N: 2, PartialImages: &limit, Stream: true, imagePostProcessor: &openAIImagePostProcessor{}}
			first := `{"type":"response.image_generation_call.partial_image","item_id":"a","partial_image_b64":"YQ=="}`
			readLimit := int64(len(first))
			if bound == "identities" {
				task.N, readLimit = 1, 1024
			}
			emitter := newOpenAIImagePreviewEmitter(c, task, readLimit)
			require.Equal(t, readLimit, emitter.pendingLimit)
			emitter.observe(first)
			for i := 0; i < 20; i++ {
				emitter.observe(fmt.Sprintf(`{"type":"response.image_generation_call.partial_image","item_id":"unknown-%d","partial_image_b64":"Yg=="}`, i))
			}
			require.Len(t, emitter.pending, 1)
			require.LessOrEqual(t, emitter.pendingBytes, readLimit)
			images := []OpenAIImageArtifact{{sourceItemID: "a", B64JSON: "YQ=="}, {sourceItemID: "b", B64JSON: "Yg=="}}
			emitter.bindFinalImages(images)
			require.Nil(t, emitter.pending)
			require.Zero(t, emitter.pendingBytes)
			for i, image := range images {
				emitter.emit(image, i, true)
			}
			require.NoError(t, WriteOpenAIImageImagesEgress(c, task, &OpenAIImageResult{Images: images}))
			var finalImages []string
			forEachOpenAISSEDataPayload(rec.Body.String(), func(payload []byte) {
				if gjson.GetBytes(payload, "type").String() == "image_generation.completed" {
					finalImages = append(finalImages, gjson.GetBytes(payload, "b64_json").String())
				}
			})
			require.Equal(t, []string{"YQ==", "Yg=="}, finalImages)
		})
	}
}

func TestBufferedImageNativeAuthoritativeIndices(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run(string(downstream), func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			limit := 2
			task := &OpenAIImageTask{Downstream: downstream, N: 2, PartialImages: &limit, Stream: true, imagePostProcessor: &openAIImagePostProcessor{}}
			emitter := newOpenAIImagePreviewEmitter(c, task)
			emitter.observe(`{"type":"image_generation.partial_image","output_index":1,"b64_json":"Yg=="}`)
			emitter.observe(`{"type":"image_generation.partial_image","output_index":0,"b64_json":"YQ=="}`)
			if downstream == OpenAIImageProtocolImages {
				require.NotEmpty(t, rec.Body.String(), "explicit native Images indices stream immediately")
			} else {
				require.Empty(t, rec.Body.String(), "Responses waits for its final output order")
			}
			one, zero := 1, 0
			images := []OpenAIImageArtifact{{sourceOutputIndex: &one, B64JSON: "Yg=="}, {sourceOutputIndex: &zero, B64JSON: "YQ=="}}
			emitter.bindFinalImages(images)
			require.Equal(t, "Yg==", images[0].B64JSON)
			for i, image := range images {
				emitter.emit(image, i, true)
			}
			values := map[int][]string{}
			forEachOpenAISSEDataPayload(rec.Body.String(), func(payload []byte) {
				value := gjson.ParseBytes(payload)
				if value.Get("partial_image_index").Exists() {
					field := "b64_json"
					if downstream == OpenAIImageProtocolResponses {
						field = "partial_image_b64"
					}
					index := int(value.Get("output_index").Int())
					values[index] = append(values[index], value.Get(field).String())
				}
			})
			if downstream == OpenAIImageProtocolImages {
				require.Equal(t, map[int][]string{1: {"Yg==", "Yg=="}, 0: {"YQ==", "YQ=="}}, values)
				require.NoError(t, WriteOpenAIImageImagesEgress(c, task, &OpenAIImageResult{Images: images}))
				var indices []int
				forEachOpenAISSEDataPayload(rec.Body.String(), func(payload []byte) {
					if gjson.GetBytes(payload, "type").String() == "image_generation.completed" {
						indices = append(indices, int(gjson.GetBytes(payload, "output_index").Int()))
					}
				})
				require.Equal(t, []int{1, 0}, indices)
			} else {
				require.Equal(t, map[int][]string{0: {"Yg==", "Yg=="}, 1: {"YQ==", "YQ=="}}, values)
			}
		})
	}
}

func TestBufferedImageCodexParserPreservesIdentity(t *testing.T) {
	results, err := parseCodexDirectImagesResponse([]byte(`{"data":[{"id":"a","b64_json":"c2FtZQ=="},{"id":"b","b64_json":"c2FtZQ=="}]}`))
	require.NoError(t, err)
	require.Len(t, results, 2)
	require.Equal(t, "a", results[0].sourceItemID)
	require.Equal(t, "b", results[1].sourceItemID)
	require.Equal(t, 0, *results[0].sourceOutputIndex)
	require.Equal(t, 1, *results[1].sourceOutputIndex)
	results, err = parseCodexDirectImagesResponse([]byte(`{"data":[{"id":"b","output_index":1,"b64_json":"c2FtZQ==","url":"https://example.test/b.png"},{"id":"a","output_index":0,"b64_json":"c2FtZQ=="}]}`))
	require.NoError(t, err)
	require.Equal(t, 1, *results[0].sourceOutputIndex)
	require.Equal(t, 0, *results[1].sourceOutputIndex)
	require.Equal(t, "https://example.test/b.png", results[0].URL)
	_, err = parseCodexDirectImagesResponse([]byte(`{"data":[{"url":"https://example.test/b.png"}]}`))
	require.Error(t, err)
}

func TestBufferedImageParserPreservesIdentity(t *testing.T) {
	for _, terminal := range []string{"", `data: {"type":"response.failed","response":{"error":{"message":"failed"}}}` + "\n\n"} {
		body := []byte("data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"b\",\"type\":\"image_generation_call\",\"result\":\"c2FtZQ==\"}}\n\n" +
			"data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"a\",\"type\":\"image_generation_call\",\"result\":\"c2FtZQ==\"}}\n\n" +
			"data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"a\",\"type\":\"image_generation_call\",\"result\":\"c2FtZQ==\"}}\n\n" + terminal)
		results, _, _, _, _, err := collectOpenAIImagesFromResponsesBody(body)
		require.NoError(t, err)
		require.Len(t, results, 2)
		require.Equal(t, "b", results[0].sourceItemID)
		require.Equal(t, "a", results[1].sourceItemID)
		require.Nil(t, results[0].sourceOutputIndex)
	}
	results, _, _, _, err := extractOpenAIImagesFromResponsesCompleted([]byte(`{"type":"response.completed","response":{"output":[{"type":"message"},{"id":"a","type":"image_generation_call","result":"https://example.test/a.png"},{"id":"b","type":"image_generation_call","result":"c2FtZQ=="}]}}`))
	require.NoError(t, err)
	require.Len(t, results, 2)
	require.Equal(t, "a", results[0].sourceItemID)
	require.Equal(t, 1, *results[0].sourceOutputIndex)
	require.Equal(t, "https://example.test/a.png", results[0].URL)
	require.Equal(t, 2, *results[1].sourceOutputIndex)
}
