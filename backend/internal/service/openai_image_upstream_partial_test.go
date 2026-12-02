//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIImageNativeStreamingWireContract(t *testing.T) {
	for _, input := range []struct{ name, format string }{{"GIF JSON", "gif"}, {"GIF multipart", "gif"}, {"SVG JSON", "svg"}} {
		for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
			t.Run(input.name+"/"+string(downstream), func(t *testing.T) {
				body := []byte(fmt.Sprintf(`{"model":"gpt-image-2","prompt":"draw","stream":true,"partial_images":3,"output_format":%q,"keep":"value"}`, input.format))
				contentType := "application/json"
				if input.name == "GIF multipart" {
					body, contentType = buildOpenAIImagesMultipartTestBody(t, map[string]string{
						"model": "gpt-image-2", "prompt": "draw", "stream": "true", "partial_images": "3", "output_format": "gif", "keep": "value",
					}, []openAIImagesMultipartTestFile{{fieldName: "image", fileName: "reference.png", contentType: "image/png", data: []byte("fixture bytes")}})
				}
				original := append([]byte(nil), body...)
				task := &OpenAIImageTask{Downstream: downstream, OutputFormat: input.format}
				got, gotType, err := rewriteOpenAIImageUpstreamPartialBudget(task, body, contentType, false)
				require.NoError(t, err)
				require.Equal(t, original, body)
				if downstream == OpenAIImageProtocolImages {
					require.Equal(t, original, got)
					require.Equal(t, contentType, gotType)
					return
				}
				if input.name == "GIF multipart" {
					request := httptest.NewRequest("POST", "/", bytes.NewReader(got))
					request.Header.Set("Content-Type", gotType)
					require.NoError(t, request.ParseMultipartForm(1<<20))
					defer request.MultipartForm.RemoveAll()
					require.NotContains(t, request.MultipartForm.Value, "stream")
					require.NotContains(t, request.MultipartForm.Value, "partial_images")
					require.Equal(t, "gif", request.FormValue("output_format"))
					require.Equal(t, "value", request.FormValue("keep"))
					require.Equal(t, "reference.png", request.MultipartForm.File["image"][0].Filename)
					require.Contains(t, string(got), "fixture bytes")
				} else {
					require.False(t, gjson.GetBytes(got, "stream").Exists())
					require.False(t, gjson.GetBytes(got, "partial_images").Exists())
					require.Equal(t, input.format, gjson.GetBytes(got, "output_format").String())
					require.Equal(t, "value", gjson.GetBytes(got, "keep").String())
				}
			})
		}
	}
}

func TestOpenAIImagesParsedArtifactIdentity(t *testing.T) {
	body := []byte(`{"data":[{"item_id":"second","id":"other","output_index":1,"b64_json":"YQ=="},{"id":"first","output_index":0,"url":"https://storage.test/original.png"},{"b64_json":"Yg==","output_index":-1},{},{"b64_json":"Yw==","output_index":1.5}]}`)
	images, _, _, err := parseOpenAIImageImagesJSONBody(body, &OpenAIImageTask{Model: "gpt-image-2"})
	require.NoError(t, err)
	require.Len(t, images, 4)
	require.Equal(t, "second", images[0].sourceItemID)
	require.Equal(t, "first", images[1].sourceItemID)
	require.Equal(t, "https://storage.test/original.png", images[1].URL)
	for i, want := range []int{1, 0, 2, 4} {
		require.NotNil(t, images[i].sourceOutputIndex)
		require.Equal(t, want, *images[i].sourceOutputIndex)
	}
}

func TestOpenAIImageUpstreamPartialToolAuthority(t *testing.T) {
	for _, tc := range []struct{ top, tool int }{{3, -1}, {3, 0}, {3, 1}, {1, 3}} {
		for _, enabled := range []bool{false, true} {
			for _, responses := range []bool{false, true} {
				t.Run(fmt.Sprintf("top_%d/tool_%d/enabled_%t/responses_%t", tc.top, tc.tool, enabled, responses), func(t *testing.T) {
					toolField := ""
					if tc.tool >= 0 {
						toolField = fmt.Sprintf(",\"partial_images\":%d", tc.tool)
					}
					original := []byte(fmt.Sprintf(`{"model":"gpt-image-2","input":"draw","partial_images":%d,"tools":[{"type":"image_generation"%s}]}`, tc.top, toolField))
					task, err := ParseOpenAIResponsesImageTask(original)
					require.NoError(t, err)
					if enabled {
						task.imagePostProcessor = &openAIImagePostProcessor{}
					}
					var body []byte
					path := "partial_images"
					if responses {
						body, _, err = buildOpenAIImageResponsesUpstreamRequest(task, "gpt-image-2", openAIImagesResponsesMainModel)
						path = `tools.#(type=="image_generation").partial_images`
						require.Equal(t, int64(tc.top), gjson.GetBytes(body, "partial_images").Int())
					} else {
						body, _, err = (&OpenAIGatewayService{}).buildOpenAIImageImagesUpstreamBody(context.Background(), task, task.ToImagesRequest(), "gpt-image-2")
					}
					require.NoError(t, err)
					got := gjson.GetBytes(body, path)
					if tc.tool < 0 {
						require.False(t, got.Exists(), string(body))
					} else {
						want := tc.tool
						if enabled && want > 0 {
							want--
						}
						require.True(t, got.Exists(), string(body))
						require.Equal(t, int64(want), got.Int())
					}
					require.Equal(t, original, task.Body)
					require.Equal(t, max(0, tc.tool), task.partialImageLimit())
				})
			}
		}
	}
}

func TestOpenAIImageUpstreamPartialTransportPayload(t *testing.T) {
	for _, route := range []string{"images", "responses", "codex"} {
		for _, enabled := range []bool{false, true} {
			for _, value := range []int{-1, 0, 1, 2, 3} {
				t.Run(fmt.Sprintf("%s/enabled_%t/N_%d", route, enabled, value), func(t *testing.T) {
					task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", ContentType: "application/json", Endpoint: openAIImagesGenerationsEndpoint}
					if value >= 0 {
						task.PartialImages = &value
					}
					if enabled {
						task.imagePostProcessor = &openAIImagePostProcessor{}
					}
					recorder := &httpUpstreamRecorder{err: errors.New("captured request")}
					svc := &OpenAIGatewayService{httpUpstream: recorder}
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest("POST", task.Endpoint, nil)
					var err error
					switch route {
					case "images":
						_, err = svc.ForwardOpenAIImageToImages(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), task, "")
					case "responses":
						_, err = svc.ForwardOpenAIImageToResponses(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), task, "")
					case "codex":
						_, err = svc.forwardOpenAIImageToCodexImages(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), task, "")
					}
					require.Error(t, err)
					require.NotEmpty(t, recorder.lastBody, "request must reach the in-memory transport")
					path := "partial_images"
					if route == "responses" {
						path = `tools.#(type=="image_generation").partial_images`
						require.False(t, gjson.GetBytes(recorder.lastBody, "partial_images").Exists())
					}
					got := gjson.GetBytes(recorder.lastBody, path)
					if value < 0 {
						require.False(t, got.Exists())
					} else {
						want := value
						if enabled && want > 0 {
							want--
						}
						require.True(t, got.Exists(), string(recorder.lastBody))
						require.Equal(t, int64(want), got.Int())
						require.Equal(t, value, *task.PartialImages)
					}
				})
			}
		}
	}
}

func TestOpenAIImageUpstreamPartialPayloadBudget(t *testing.T) {
	for _, route := range []string{"images_json", "images_multipart", "responses", "images_to_responses", "responses_to_images", "codex_images", "codex_responses"} {
		for _, enabled := range []bool{false, true} {
			for _, value := range []int{-1, 0, 1, 2, 3} {
				t.Run(fmt.Sprintf("%s/enabled_%t/N_%d", route, enabled, value), func(t *testing.T) {
					var partial *int
					field := ""
					if value >= 0 {
						partial = &value
						field = fmt.Sprintf(",\"partial_images\":%d", value)
					}
					body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","stream":true` + field + `}`)
					contentType := "application/json"
					if route == "images_multipart" {
						var form bytes.Buffer
						writer := multipart.NewWriter(&form)
						require.NoError(t, writer.WriteField("model", "gpt-image-2"))
						require.NoError(t, writer.WriteField("prompt", "draw a cat"))
						if partial != nil {
							require.NoError(t, writer.WriteField("partial_images", strconv.Itoa(value)))
						}
						file, err := writer.CreateFormFile("image", "reference.png")
						require.NoError(t, err)
						_, err = file.Write([]byte{0, 1, 2, 255})
						require.NoError(t, err)
						require.NoError(t, writer.Close())
						body, contentType = form.Bytes(), writer.FormDataContentType()
					}
					task, err := OpenAIImagesRequestToTask(&OpenAIImagesRequest{
						Model: "gpt-image-2", Prompt: "draw a cat", Stream: true,
						Endpoint: openAIImagesGenerationsEndpoint, ContentType: contentType,
						PartialImages: partial, Body: body,
					}, body)
					require.NoError(t, err)
					if route == "responses" || route == "responses_to_images" {
						body = []byte(`{"model":"gpt-image-2","input":"draw a cat","stream":true,"tools":[{"type":"web_search"},{"type":"image_generation"` + field + `}]}`)
						task, err = ParseOpenAIResponsesImageTask(body)
						require.NoError(t, err)
					}
					if enabled {
						task.imagePostProcessor = &openAIImagePostProcessor{}
					}
					originalBody := bytes.Clone(task.Body)
					originalBudget := task.partialImageLimit()
					want := value
					if enabled && want > 0 {
						want--
					}
					for attempt := 0; attempt < 3; attempt++ {
						current := task
						if attempt == 2 {
							current = cloneOpenAIImageTask(task)
						}
						var output []byte
						var ct string
						responses := false
						switch route {
						case "responses", "images_to_responses":
							responses = true
							output, _, err = buildOpenAIImageResponsesUpstreamRequest(current, "gpt-image-2", openAIImagesResponsesMainModel)
						case "codex_images", "codex_responses":
							model := "gpt-image-2"
							if route == "codex_responses" {
								model, responses = "gpt-image-1", true
							}
							output, _, err = buildOpenAIImageCodexUpstreamPayload(current, current.ToImagesRequest(), model)
						default:
							output, ct, err = (&OpenAIGatewayService{}).buildOpenAIImageImagesUpstreamBody(context.Background(), current, current.ToImagesRequest(), "gpt-image-2")
						}
						require.NoError(t, err)
						if route == "images_multipart" {
							_, params, err := mime.ParseMediaType(ct)
							require.NoError(t, err)
							form, err := multipart.NewReader(bytes.NewReader(output), params["boundary"]).ReadForm(1024)
							require.NoError(t, err)
							t.Cleanup(func() { _ = form.RemoveAll() })
							if want < 0 {
								require.Empty(t, form.Value["partial_images"])
							} else {
								require.Equal(t, []string{strconv.Itoa(want)}, form.Value["partial_images"])
							}
							require.Equal(t, int64(4), form.File["image"][0].Size)
						} else {
							path := "partial_images"
							if responses {
								path = `tools.#(type=="image_generation").partial_images`
								require.False(t, gjson.GetBytes(output, "partial_images").Exists())
							}
							got := gjson.GetBytes(output, path)
							if want < 0 {
								require.False(t, got.Exists(), string(output))
							} else {
								require.True(t, got.Exists(), string(output))
								require.Equal(t, int64(want), got.Int(), string(output))
							}
						}
						require.Equal(t, originalBody, task.Body)
						require.Equal(t, originalBody, current.Body)
						require.Equal(t, originalBudget, task.partialImageLimit())
						require.Equal(t, partial, task.PartialImages)
					}
				})
			}
		}
	}
}
