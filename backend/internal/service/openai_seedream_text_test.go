//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type imageTextRouteFormat struct{ name, mime, content string }

func TestImageTextRouteMatrix(t *testing.T) {
	runImageTextRouteMatrix(t, []imageTextRouteFormat{{"brief.txt", "text/plain", "绘制蓝色海报"}})
}

func runImageTextRouteMatrix(t *testing.T, formats []imageTextRouteFormat) {
	t.Helper()
	for _, format := range formats {
		for _, mixed := range []bool{false, true} {
			for _, enabled := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/mixed=%t/render=%t", format.name, mixed, enabled), func(t *testing.T) {
					task := seedreamTextResponsesTask(t, format.content, mixed)
					for i := range task.referenceInputs {
						if task.referenceInputs[i].FieldName == "file" {
							task.referenceInputs[i].FileName = format.name
							task.referenceInputs[i].Value = "data:" + format.mime + ";base64," + base64.StdEncoding.EncodeToString([]byte(format.content))
							// Keep the Responses envelope consistent for adapters that reparse it.
							path := fmt.Sprintf("input.0.content.%d", i+1)
							var err error
							task.Body, err = sjson.SetBytes(task.Body, path+".filename", format.name)
							require.NoError(t, err)
							task.Body, err = sjson.SetBytes(task.Body, path+".file_data", task.referenceInputs[i].Value)
							require.NoError(t, err)
						}
					}
					task.normalize()
					require.NoError(t, normalizeOpenAIImageTaskReferenceValues(task))
					snapshot := cloneOpenAIImageTask(task)
					imageCount := 0
					if mixed {
						imageCount = 1
					}
					for attempt := 0; attempt < 2; attempt++ {
						for _, route := range []OpenAIImageProtocol{OpenAIImageProtocolResponses, OpenAIImageProtocolFireFly, OpenAIImageProtocolBackend, OpenAIImageProtocolExcel} {
							local, err := prepareOpenAIImageRouteTextTask(task, route)
							require.NoError(t, err)
							require.Equal(t, task.Prompt, local.Prompt)
							if route == OpenAIImageProtocolResponses || route == OpenAIImageProtocolFireFly || route == OpenAIImageProtocolExcel {
								require.Equal(t, snapshot, local)
							} else {
								require.False(t, openAIImageTaskHasFileReference(local))
								require.Len(t, local.referenceInputs, imageCount)
							}
							if route == OpenAIImageProtocolExcel {
								prepared, err := prepareExcelImageTask(local)
								require.NoError(t, err)
								require.False(t, openAIImageTaskHasFileReference(prepared))
								require.Len(t, prepared.referenceInputs, imageCount)
								require.Contains(t, prepared.Prompt, task.Prompt)
								require.Contains(t, prepared.Prompt, format.name)
								require.Equal(t, 1, strings.Count(prepared.Prompt, format.content))
								twice, err := prepareExcelImageTask(prepared)
								require.NoError(t, err)
								require.Equal(t, prepared.Prompt, twice.Prompt)
								require.Equal(t, prepared.referenceInputs, twice.referenceInputs)
								require.Equal(t, snapshot, local)
							}
						}
						files, err := (&OpenAIGatewayService{}).collectFireFlyTextFileReferences(context.Background(), nil, task.ToImagesRequest(), nil)
						require.NoError(t, err)
						require.Equal(t, 1, strings.Count(buildImagePromptWithTextFiles(task.Prompt, files), format.content))
						var options []openAITextRenderBodyOptions
						if enabled {
							options = append(options, openAITextRenderBodyOptions{Context: context.Background(), MaxBytes: 20 << 20})
						}
						body, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), "seedream", options...)
						require.NoError(t, err)
						if enabled {
							require.NotContains(t, gjson.GetBytes(body, "prompt").String(), format.content)
							require.Len(t, seedreamTextImages(t, body), imageCount+1)
						} else {
							require.Equal(t, 1, strings.Count(gjson.GetBytes(body, "prompt").String(), format.content))
							require.Len(t, seedreamTextImages(t, body), imageCount)
						}
						parsed := task.ToImagesRequest()
						body, ct, err := (&OpenAIGatewayService{}).buildOpenAIResponsesImagesBridgeBody(context.Background(), task, parsed, "gpt-image-2", enabled)
						require.NoError(t, err)
						if mixed {
							request := &OpenAIImagesRequest{ContentType: ct, Body: body}
							require.NoError(t, parseOpenAIImagesMultipartRequest(body, ct, request))
							require.NotContains(t, request.Prompt, format.content)
							expected := imageCount
							if enabled {
								expected++
							}
							require.Len(t, request.Uploads, expected)
						} else {
							require.Equal(t, task.Prompt, gjson.GetBytes(body, "prompt").String())
						}
						require.Equal(t, snapshot, task)
					}
				})
			}
		}
	}
}

func TestImageTextContentSafetyWithBOM(t *testing.T) {
	for _, tc := range []struct {
		name, content, wantError string
	}{
		{name: "UTF8 BOM text", content: "\ufeff中文\t资料\r\n正文"},
		{name: "BOM NUL", content: "\ufeffa\x00b", wantError: "binary"},
		{name: "BOM control", content: "\ufeffa\x01b", wantError: "binary"},
		{name: "BOM DEL", content: "\ufeffa\x7fb", wantError: "binary"},
		{name: "late control", content: strings.Repeat("a", 600) + "\x00", wantError: "binary"},
		{name: "BOM PDF", content: "\ufeff%PDF-1.4", wantError: "PDF"},
		{name: "spaced BOM PDF", content: " \r\n\ufeff\t %PDF-1.4", wantError: "PDF"},
	} {
		for _, uploaded := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/uploaded=%t", tc.name, uploaded), func(t *testing.T) {
				data := []byte(tc.content)
				err := validateImageTextFileContent(data)
				if tc.wantError == "" {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, tc.wantError)
				}
				task := seedreamTextResponsesTask(t, tc.content, true)
				if uploaded {
					for i := range task.referenceInputs {
						if task.referenceInputs[i].FieldName == "file" {
							task.referenceInputs[i] = openAIReferenceInput{FieldName: "file", Upload: &OpenAIImagesUpload{FieldName: "file", FileName: "brief.txt", ContentType: "text/plain", Data: data}}
						}
					}
				}
				task.normalize()
				require.NoError(t, normalizeOpenAIImageTaskReferenceValues(task))
				snapshot := cloneOpenAIImageTask(task)
				_, files, classifyErr := classifyOpenAIResponsesImagesReferences(task)
				_, fireflyErr := (&OpenAIGatewayService{}).collectFireFlyTextFileReferences(context.Background(), nil, task.ToImagesRequest(), nil)
				if tc.wantError == "" {
					require.NoError(t, classifyErr)
					require.NoError(t, fireflyErr)
					require.Equal(t, tc.content, files[0].Content)
					body, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), "seedream")
					require.NoError(t, err)
					require.Contains(t, gjson.GetBytes(body, "prompt").String(), tc.content)
				} else {
					require.ErrorContains(t, classifyErr, tc.wantError)
					require.ErrorContains(t, fireflyErr, tc.wantError)
					for _, enabled := range []bool{false, true} {
						var options []openAITextRenderBodyOptions
						if enabled {
							options = append(options, openAITextRenderBodyOptions{Context: context.Background(), MaxBytes: 20 << 20})
						}
						_, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), "seedream", options...)
						require.ErrorContains(t, err, tc.wantError)
						_, _, err = (&OpenAIGatewayService{}).buildOpenAIResponsesImagesBridgeBody(context.Background(), task, task.ToImagesRequest(), "gpt-image-2", enabled)
						require.ErrorContains(t, err, tc.wantError)
					}
				}
				require.Equal(t, snapshot, task)
				require.Equal(t, tc.content, string(data))
			})
		}
	}
}

func TestImageTextRouteSafety(t *testing.T) {
	for _, input := range []openAIReferenceInput{
		{FieldName: "file", FileName: "brief.txt", Value: "https://example.com/brief.txt"},
		{FieldName: "file", RefID: "file-123"},
		{FieldName: "file", FileName: "brief.txt", Value: "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte("%PDF-1.4"))},
		{FieldName: "file", FileName: "brief.txt", Value: "data:text/plain;base64,/w=="},
	} {
		task := &OpenAIImageTask{Prompt: "draw", referenceInputs: []openAIReferenceInput{input}}
		_, err := prepareOpenAIImageRouteTextTask(task, OpenAIImageProtocolBackend)
		require.Error(t, err)
		_, err = validateOpenAIResponsesToImagesFallbackTask(task)
		require.Error(t, err)
		local, err := prepareOpenAIImageRouteTextTask(task, OpenAIImageProtocolResponses)
		require.NoError(t, err)
		require.Equal(t, task, local)
		require.Equal(t, input, task.referenceInputs[0])
	}
}

func seedreamTextResponsesTask(t *testing.T, text string, image bool) *OpenAIImageTask {
	t.Helper()
	content := []any{map[string]any{"type": "input_text", "text": "请根据附件绘制海报"}}
	if image {
		content = append(content, map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + openAIImagesTestPNGBase64})
	}
	content = append(content, map[string]any{"type": "input_file", "filename": "资料.txt", "file_data": "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte(text))})
	body, err := json.Marshal(map[string]any{"model": "gpt-image-2", "input": []any{map[string]any{"role": "user", "content": content}}})
	require.NoError(t, err)
	task, err := ParseOpenAIResponsesImageTask(body)
	require.NoError(t, err)
	return task
}

func seedreamTextUpstream() *httpUpstreamRecorder {
	return &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"aGVsbG8="}]}`))}}
}

func forwardSeedreamText(t *testing.T, ctx context.Context, task *OpenAIImageTask, enabled bool, cfg *config.Config) (*httpUpstreamRecorder, error) {
	t.Helper()
	account := seedreamTestAccount()
	account.Extra = map[string]any{openAIImagesEditsTextAsImageKey: enabled}
	upstream := seedreamTextUpstream()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, task.Endpoint, nil)
	_, err := (&OpenAIGatewayService{httpUpstream: upstream, cfg: cfg}).ForwardOpenAIImageToImages(ctx, c, account, task, "")
	return upstream, err
}

func seedreamTextImages(t *testing.T, body []byte) []string {
	t.Helper()
	image := gjson.GetBytes(body, "image")
	if !image.Exists() {
		return nil
	}
	if image.Type == gjson.String {
		return []string{image.String()}
	}
	var images []string
	for _, value := range image.Array() {
		images = append(images, value.String())
	}
	return images
}

func assertSeedreamTextPNG(t *testing.T, value string) []byte {
	t.Helper()
	require.True(t, strings.HasPrefix(value, "data:image/png;base64,"))
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, "data:image/png;base64,"))
	require.NoError(t, err)
	image, err := png.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	require.Equal(t, openAITextPageWidth, image.Bounds().Dx())
	require.Equal(t, openAITextPageHeight, image.Bounds().Dy())
	return data
}

func TestSeedreamTextReferenceResponsesForwardAndRetry(t *testing.T) {
	runSeedreamTextReferenceResponsesForwardAndRetry(t, "商品材料说明，最后一行必须保留", 1, []bool{true})
}

func runSeedreamTextReferenceResponsesForwardAndRetry(t *testing.T, text string, pages int, withImages []bool) {
	t.Helper()
	for _, withImage := range withImages {
		task := seedreamTextResponsesTask(t, text, withImage)
		task.normalize()
		snapshot := cloneOpenAIImageTask(task)
		originalBody := append([]byte(nil), task.Body...)
		for _, enabled := range []bool{false, true, true, false} {
			upstream, err := forwardSeedreamText(t, context.Background(), task, enabled, nil)
			require.NoError(t, err)
			require.Equal(t, "application/json", upstream.lastReq.Header.Get("Content-Type"))
			require.Equal(t, "/api/v3/images/generations", upstream.lastReq.URL.Path)
			images := seedreamTextImages(t, upstream.lastBody)
			originalCount := 0
			if withImage {
				originalCount = 1
				require.Equal(t, "data:image/png;base64,"+openAIImagesTestPNGBase64, images[0])
			}
			prompt := gjson.GetBytes(upstream.lastBody, "prompt").String()
			if enabled {
				require.Equal(t, task.Prompt+"\n\n"+openAITextReferenceNote, prompt)
				require.NotContains(t, prompt, text)
				require.Len(t, images, originalCount+pages)
				for _, value := range images[originalCount:] {
					assertSeedreamTextPNG(t, value)
				}
				_, files, err := classifyOpenAIResponsesImagesReferences(task)
				require.NoError(t, err)
				expected, err := renderOpenAITextReferencePages(context.Background(), files, originalCount, false)
				require.NoError(t, err)
				for i, upload := range expected {
					require.Equal(t, upload.Data, assertSeedreamTextPNG(t, images[originalCount+i]))
				}
			} else {
				require.Contains(t, prompt, text)
				require.Len(t, images, originalCount)
			}
			require.Equal(t, snapshot, task)
			require.Equal(t, originalBody, task.Body)
		}
	}
}

func TestSeedreamTextReferenceDirectJSONKeepsInstructions(t *testing.T) {
	prompt := strings.Repeat("绘制一只蓝色猫。", 600)
	for _, endpoint := range []string{openAIImagesGenerationsEndpoint, openAIImagesEditsEndpoint} {
		body, err := json.Marshal(map[string]any{"model": "gpt-image-2", "prompt": prompt, "image": []string{"https://example.com/original.png", "data:image/png;base64," + openAIImagesTestPNGBase64}, "watermark": false})
		require.NoError(t, err)
		task := seedreamTaskFromJSON(t, endpoint, string(body))
		var previous []byte
		for _, enabled := range []bool{false, true} {
			upstream, err := forwardSeedreamText(t, context.Background(), task, enabled, nil)
			require.NoError(t, err)
			require.Equal(t, prompt, gjson.GetBytes(upstream.lastBody, "prompt").String())
			require.Equal(t, []string{"https://example.com/original.png", "data:image/png;base64," + openAIImagesTestPNGBase64}, seedreamTextImages(t, upstream.lastBody))
			if enabled {
				require.JSONEq(t, string(previous), string(upstream.lastBody))
			}
			previous = upstream.lastBody
		}
	}
}

func TestSeedreamTextReferenceDirectJSONRejectsUnconsumedFiles(t *testing.T) {
	text := strings.Repeat("private attachment content ", 300)
	for _, endpoint := range []string{openAIImagesGenerationsEndpoint, openAIImagesEditsEndpoint} {
		for _, field := range []string{"file", "files", "file[]", "files[]"} {
			for _, attachment := range []any{text, map[string]any{"filename": "brief.txt", "file_data": "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte(text))}, []any{map[string]any{"text": text}}} {
				body, err := json.Marshal(map[string]any{"model": "gpt-image-2", "prompt": "draw a poster", "image": "https://example.com/original.png", field: attachment})
				require.NoError(t, err)
				task := seedreamTaskFromJSON(t, endpoint, string(body))
				snapshot := cloneOpenAIImageTask(task)
				upstream, err := forwardSeedreamText(t, context.Background(), task, true, nil)
				var textErr *OpenAIImagesTextRenderError
				require.ErrorAs(t, err, &textErr)
				require.Equal(t, 400, textErr.StatusCode)
				require.ErrorContains(t, err, "Direct Images JSON file attachments are not supported")
				require.NotContains(t, err.Error(), text)
				require.Nil(t, upstream.lastReq)
				require.Empty(t, upstream.lastBody)
				require.Equal(t, snapshot, task)
				// Disabled keeps the existing provider-extension pass-through.
				upstream, err = forwardSeedreamText(t, context.Background(), task, false, nil)
				require.NoError(t, err)
				var forwarded map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(upstream.lastBody, &forwarded))
				want, err := json.Marshal(attachment)
				require.NoError(t, err)
				require.JSONEq(t, string(want), string(forwarded[field]))
			}
		}
	}
}

func TestSeedreamTextReferenceSerializedBudgetCountsOriginalOnce(t *testing.T) {
	original := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	_, err := rand.New(rand.NewSource(1)).Read(original.Pix)
	require.NoError(t, err)
	var imageBytes bytes.Buffer
	require.NoError(t, png.Encode(&imageBytes, original))
	body, ct := buildOpenAIImagesMultipartTestBody(t, map[string]string{"model": "gpt-image-2", "prompt": "<产品>海报", "n": "2", "watermark": "false"}, []openAIImagesMultipartTestFile{
		{fieldName: "image", fileName: "original.png", contentType: "image/png", data: imageBytes.Bytes()},
		{fieldName: "file", fileName: "brief.txt", contentType: "text/plain", data: []byte("蓝色产品")},
	})
	parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, ContentType: ct, Body: body, Multipart: true}
	require.NoError(t, parseOpenAIImagesMultipartRequest(body, ct, parsed))
	task, err := OpenAIImagesRequestToTask(parsed, body)
	require.NoError(t, err)
	baseline, err := forwardSeedreamText(t, context.Background(), task, true, nil)
	require.NoError(t, err)
	images := seedreamTextImages(t, baseline.lastBody)
	require.Len(t, images, 2)
	require.Equal(t, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(imageBytes.Bytes()), images[0])
	rendered := assertSeedreamTextPNG(t, images[1])
	actualSize := len(baseline.lastBody)
	oldEstimate := len(body) + len(task.Prompt) + (len(images)+32)*1024 + base64.StdEncoding.EncodedLen(imageBytes.Len()) + base64.StdEncoding.EncodedLen(len(rendered))
	require.Greater(t, oldEstimate, actualSize+1)
	require.Less(t, len(body), actualSize-1)
	for _, limit := range []int{actualSize + 1, actualSize, actualSize - 1} {
		cfg := &config.Config{}
		cfg.Gateway.MaxBodySize = int64(limit)
		upstream, err := forwardSeedreamText(t, context.Background(), task, true, cfg)
		if limit >= actualSize {
			require.NoError(t, err)
			require.Equal(t, baseline.lastBody, upstream.lastBody)
		} else {
			var textErr *OpenAIImagesTextRenderError
			require.ErrorAs(t, err, &textErr)
			require.ErrorContains(t, err, "serialized request limit")
			require.Nil(t, upstream.lastReq)
		}
	}
}

func TestSeedreamTextReferenceMultipartForward(t *testing.T) {
	image, err := base64.StdEncoding.DecodeString(openAIImagesTestPNGBase64)
	require.NoError(t, err)
	for _, field := range []string{"file", "files[]"} {
		text := strings.Repeat("附件内容，保持原图的色彩与主体。\n", 42)
		body, ct := buildOpenAIImagesMultipartTestBody(t, map[string]string{"model": "gpt-image-2", "prompt": "编辑产品", "watermark": "false"}, []openAIImagesMultipartTestFile{
			{fieldName: "image[]", fileName: "original.png", contentType: "image/png", data: image},
			{fieldName: field, fileName: "资料.txt", contentType: "text/plain", data: []byte(text)},
		})
		parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, ContentType: ct, Body: body, Multipart: true}
		require.NoError(t, parseOpenAIImagesMultipartRequest(body, ct, parsed))
		task, err := OpenAIImagesRequestToTask(parsed, body)
		require.NoError(t, err)
		task.normalize()
		snapshot := cloneOpenAIImageTask(task)
		for _, enabled := range []bool{false, true, true, false} {
			upstream, err := forwardSeedreamText(t, context.Background(), task, enabled, nil)
			require.Equal(t, snapshot, task)
			if !enabled {
				require.NoError(t, err)
				require.Equal(t, 1, strings.Count(gjson.GetBytes(upstream.lastBody, "prompt").String(), text))
				require.Len(t, seedreamTextImages(t, upstream.lastBody), 1)
				continue
			}
			require.NoError(t, err)
			images := seedreamTextImages(t, upstream.lastBody)
			require.Len(t, images, 3)
			require.Equal(t, "data:image/png;base64,"+openAIImagesTestPNGBase64, images[0])
			assertSeedreamTextPNG(t, images[1])
			assertSeedreamTextPNG(t, images[2])
			require.Equal(t, "编辑产品\n\n"+openAITextReferenceNote, gjson.GetBytes(upstream.lastBody, "prompt").String())
			require.False(t, gjson.GetBytes(upstream.lastBody, "watermark").Bool())
			require.Equal(t, body, task.Body)
		}
	}
}

func TestImageTextMultipartRouteMatrix(t *testing.T) {
	runImageTextMultipartRouteMatrix(t, []openAIImagesMultipartTestFile{
		{fieldName: "file[]", fileName: "brief.txt", contentType: "text/plain", data: []byte("中文说明")},
	})
}

func runImageTextMultipartRouteMatrix(t *testing.T, textFiles []openAIImagesMultipartTestFile) {
	t.Helper()
	image, err := base64.StdEncoding.DecodeString(openAIImagesTestPNGBase64)
	require.NoError(t, err)
	for _, mixed := range []bool{false, true} {
		for _, enabled := range []bool{false, true} {
			files := append([]openAIImagesMultipartTestFile(nil), textFiles...)
			if mixed {
				files = append(files, openAIImagesMultipartTestFile{fieldName: "image[]", fileName: "original.png", contentType: "image/png", data: image})
			}
			body, ct := buildOpenAIImagesMultipartTestBody(t, map[string]string{"model": "gpt-image-2", "prompt": "绘制海报", "watermark": "false", "custom_option": "keep"}, files)
			parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, ContentType: ct, Body: body, Multipart: true}
			require.NoError(t, parseOpenAIImagesMultipartRequest(body, ct, parsed))
			task, err := OpenAIImagesRequestToTask(parsed, body)
			require.NoError(t, err)
			snapshot := cloneOpenAIImageTask(task)
			for attempt := 0; attempt < 2; attempt++ {
				var options []openAITextRenderBodyOptions
				if enabled {
					options = append(options, openAITextRenderBodyOptions{Context: context.Background(), MaxBytes: 20 << 20})
				}
				seedBody, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), "seedream", options...)
				require.NoError(t, err)
				prompt := gjson.GetBytes(seedBody, "prompt").String()
				if enabled {
					require.Equal(t, task.Prompt+"\n\n"+openAITextReferenceNote, prompt)
				} else {
					for _, file := range files {
						if file.fieldName == "file[]" {
							require.Equal(t, 1, strings.Count(prompt, string(file.data)))
						}
					}
				}
				native := task.ToImagesRequest()
				nativeBody, nativeCT, err := (&OpenAIGatewayService{}).buildOpenAIImageImagesUpstreamBody(context.Background(), task, native, "gpt-image-2", enabled)
				require.NoError(t, err)
				if mixed {
					parts := readTextReferenceTestParts(t, nativeBody, nativeCT)
					for _, part := range parts {
						require.NotEqual(t, "file[]", part.name)
						if part.name == "custom_option" {
							require.Equal(t, "keep", string(part.data))
						}
						if part.file == "original.png" {
							require.Equal(t, image, part.data)
						}
					}
				} else {
					require.Equal(t, openAIImagesGenerationsEndpoint, native.Endpoint)
					require.Equal(t, task.Prompt, gjson.GetBytes(nativeBody, "prompt").String())
				}
				require.Equal(t, snapshot, task)
			}
		}
	}
}

func TestSeedreamTextReferenceLocalFailures(t *testing.T) {
	for _, tc := range []struct {
		name, text, message string
		limit               int64
		cancel              bool
	}{
		{name: "text bytes", text: strings.Repeat("a", openAITextMaxBytes+1), message: "64 KiB"},
		{name: "pages", text: strings.Repeat("line\n", openAITextLinesPerPage*4), message: "4 pages"},
		{name: "unsupported glyph", text: "unsupported \u200b", message: "unsupported character"},
		{name: "request budget", text: "资料", limit: 1024, message: "serialized request limit"},
		{name: "cancelled", text: "资料", cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := seedreamTextResponsesTask(t, tc.text, true)
			cfg := &config.Config{}
			cfg.Gateway.MaxBodySize = tc.limit
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			upstream, err := forwardSeedreamText(t, ctx, task, true, cfg)
			require.Error(t, err)
			require.Nil(t, upstream.lastReq)
			if tc.cancel {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				var textErr *OpenAIImagesTextRenderError
				require.ErrorAs(t, err, &textErr)
				require.Equal(t, "text_reference_invalid", textErr.Code)
				require.ErrorContains(t, err, tc.message)
			}
		})
	}
}

func TestSeedreamTextReferenceNativeEditsForwardUnchanged(t *testing.T) {
	task := seedreamTextResponsesTask(t, "蓝色产品", true)
	account := seedreamTestAccount()
	account.Credentials[openAIEndpointCapabilitiesCredentialKey] = []string{"images_edits"}
	account.Extra = map[string]any{openAIImagesEditsTextAsImageKey: true}
	upstream := seedreamTextUpstream()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	_, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageToImages(context.Background(), c, account, task, "")
	require.NoError(t, err)
	require.Equal(t, openAIImagesEditsEndpoint, upstream.lastReq.URL.Path)
	parts := readTextReferenceTestParts(t, upstream.lastBody, upstream.lastReq.Header.Get("Content-Type"))
	images := 0
	for _, part := range parts {
		if part.name == "prompt" {
			require.Equal(t, task.Prompt+"\n\n"+openAITextReferenceNote, string(part.data))
		}
		if part.file != "" {
			images++
		}
	}
	require.Equal(t, 2, images)
}

func TestSeedreamTextReferenceInternalFailure(t *testing.T) {
	_, err := loadOpenAITextFont()
	require.NoError(t, err)
	previous := openAITextFontErr
	openAITextFontErr = io.ErrUnexpectedEOF
	t.Cleanup(func() { openAITextFontErr = previous })
	upstream, err := forwardSeedreamText(t, context.Background(), seedreamTextResponsesTask(t, "资料", true), true, nil)
	var textErr *OpenAIImagesTextRenderError
	require.ErrorAs(t, err, &textErr)
	require.Equal(t, 500, textErr.StatusCode)
	require.Equal(t, "text_reference_render_failed", textErr.Code)
	require.Nil(t, upstream.lastReq)
}

func TestSeedreamTextReferenceDefaultAndAdminWrites(t *testing.T) {
	account := seedreamTestAccount()
	require.True(t, account.SupportsOpenAIImagesEditsTextAsImage())
	require.False(t, account.IsOpenAIImagesEditsTextAsImageEnabled())
	for _, value := range []bool{true, false} {
		repo := &imagesEditsTextConfigRepoStub{longContextBillingRepoStub: &longContextBillingRepoStub{}}
		svc := &adminServiceImpl{accountRepo: repo}
		created, err := svc.CreateAccount(context.Background(), &CreateAccountInput{Name: "seedream", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: account.Credentials, Extra: map[string]any{openAIImagesEditsTextAsImageKey: value}, SkipDefaultGroupBind: true})
		require.NoError(t, err)
		require.Equal(t, value, created.IsOpenAIImagesEditsTextAsImageEnabled())
		require.Equal(t, value, repo.createdAccount.Extra[openAIImagesEditsTextAsImageKey])
		_, err = svc.UpdateAccount(context.Background(), created.ID, &UpdateAccountInput{Extra: map[string]any{openAIImagesEditsTextAsImageKey: !value}})
		require.NoError(t, err)
		require.Equal(t, !value, repo.account.Extra[openAIImagesEditsTextAsImageKey])
		err = svc.UpdateAccountExtra(context.Background(), created.ID, map[string]any{openAIImagesEditsTextAsImageKey: value})
		require.NoError(t, err)
		require.Equal(t, 1, repo.updateExtraCalls)
		require.Equal(t, value, repo.extraUpdates[openAIImagesEditsTextAsImageKey])
		_, err = svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{created.ID}, Extra: map[string]any{openAIImagesEditsTextAsImageKey: !value}})
		require.NoError(t, err)
		require.Equal(t, 1, repo.bulkUpdateCalls)
		require.Equal(t, !value, repo.lastBulkUpdate.Extra[openAIImagesEditsTextAsImageKey])
	}
}
