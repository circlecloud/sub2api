package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"mime/multipart"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseOpenAIResponsesImageTaskFormatOptions(t *testing.T) {
	for _, test := range []struct {
		name, body, format, model, author string
		frames, duration                  *int
		n                                 int
	}{
		{name: "top frame options", body: `{"model":"gpt-image-2","input":"animate","frame_count":16,"frame_duration_ms":2000,"tools":[{"type":"image_generation","output_format":"gif","frame_count":2,"frame_duration_ms":20}]}`, format: "gif", model: "gpt-image-2", frames: new(16), duration: new(2000)},
		{name: "tool frame options", body: `{"model":"gpt-image-2","input":"animate","tools":[{"type":"image_generation","output_format":"gif","frame_count":120,"frame_duration_ms":10000}]}`, format: "gif", model: "gpt-image-2", frames: new(120), duration: new(10000)},
		{name: "text top with native image tool", body: `{"model":"gpt-5","input":"animate","tools":[{"type":"image_generation","model":"gpt-image-2.6-flare","output_format":"gif","frame_count":9,"frame_duration_ms":200}]}`, format: "gif", model: "gpt-image-2.6-flare", frames: new(9), duration: new(200)},
		{name: "omitted frames", body: `{"model":"gpt-image-2","input":"animate","tools":[{"type":"image_generation","output_format":"gif"}]}`, format: "gif", model: "gpt-image-2"},
		{name: "tool image count", body: `{"model":"gpt-image-2","input":"animate","tools":[{"type":"image_generation","output_format":"gif","n":2}]}`, format: "gif", model: "gpt-image-2", n: 2},
		{name: "tool image count overrides top", body: `{"model":"gpt-image-2","input":"animate","n":2,"tools":[{"type":"image_generation","output_format":"gif","n":1}]}`, format: "gif", model: "gpt-image-2", n: 1},
		{name: "native author", body: `{"model":"gpt-image-2","input":"icon","tools":[{"type":"image_generation","output_format":"svg","svg":{"model":"author","reasoning":{"effort":"high"}}}]}`, format: "svg", model: "gpt-image-2", author: "author"},
		{name: "top text model", body: `{"model":"gpt-5","input":"icon","tools":[{"type":"image_generation","output_format":"svg"}]}`, format: "svg", model: "gpt-5"},
		{name: "tool text model priority", body: `{"model":"gpt-image-2","input":"icon","tools":[{"type":"image_generation","model":"auto","output_format":"svg"}]}`, format: "svg", model: "auto"},
	} {
		t.Run(test.name, func(t *testing.T) {
			task, err := ParseOpenAIResponsesImageTask([]byte(test.body))
			require.NoError(t, err)
			require.Equal(t, OpenAIImageProtocolResponses, task.Downstream)
			require.Equal(t, test.model, task.RequestModel)
			if test.name == "text top with native image tool" {
				require.Equal(t, "gpt-5", task.Model)
				plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: testAccountImageModeAPIKey([]any{"images_generations"})})
				require.NoError(t, err)
				require.Equal(t, OpenAIImageProtocolImages, plan.Upstream)
			}
			require.Equal(t, test.format, task.OutputFormat)
			require.Equal(t, test.frames, task.FrameCount)
			require.Equal(t, test.duration, task.FrameDurationMS)
			if test.n > 0 {
				require.Equal(t, test.n, task.N)
				_, err := PrepareOpenAIImageBackendRouteTask(task)
				if test.n > 1 {
					require.ErrorContains(t, err, "only one image")
				} else {
					require.NoError(t, err)
				}
			}
			wire := task.ToImagesRequest()
			require.Equal(t, task.FrameCount, wire.FrameCount)
			require.Equal(t, task.FrameDurationMS, wire.FrameDurationMS)
			if test.author != "" {
				require.Equal(t, test.author, wire.SVG.Model)
				require.Equal(t, "high", wire.SVG.Reasoning.Effort)
			} else {
				require.Nil(t, wire.SVG)
			}
		})
	}
	for _, field := range []string{`"frame_count":2.5`, `"frame_count":true`, `"frame_duration_ms":"200"`, `"svg":[]`} {
		_, err := ParseOpenAIResponsesImageTask([]byte(`{"model":"gpt-image-2","input":"draw","tools":[{"type":"image_generation","output_format":"gif",` + field + `}]}`))
		require.Error(t, err)
	}
}

func TestOpenAIWebBackendExplicitNullSVGOption(t *testing.T) {
	for _, model := range []string{"gpt-image-2", "auto"} {
		for _, multipartBody := range []bool{false, true} {
			name := model + "/json"
			if multipartBody {
				name = model + "/multipart"
			}
			t.Run(name, func(t *testing.T) {
				body := []byte(`{"model":"` + model + `","prompt":"draw","output_format":"svg","svg":null}`)
				contentType := "application/json"
				if multipartBody {
					body, contentType = buildOpenAIImagesMultipartTestBody(t, map[string]string{
						"model": model, "prompt": "draw", "output_format": "svg", "svg": "null",
					}, nil)
				}
				parsed := &OpenAIImagesRequest{Endpoint: openAIImagesGenerationsEndpoint, N: 1, Body: body, ContentType: contentType}
				require.NoError(t, parseOpenAIImagesRequestBody(contentType, body, parsed))
				require.True(t, parsed.svgPresent)
				require.Nil(t, parsed.SVG)
				task, err := OpenAIImagesRequestToTask(parsed, body)
				require.NoError(t, err)
				task = cloneOpenAIImageTask(task)
				require.True(t, task.svgPresent)
				require.True(t, task.ToImagesRequest().svgPresent)
				_, err = PrepareOpenAIImageBackendRouteTask(task)
				require.ErrorContains(t, err, "native Images")
			})
		}
	}
	task, err := ParseOpenAIResponsesImageTask([]byte(`{"model":"auto","input":"draw","tools":[{"type":"image_generation","output_format":"svg","svg":null}]}`))
	require.NoError(t, err)
	require.True(t, task.svgPresent)
	_, err = PrepareOpenAIImageBackendRouteTask(task)
	require.ErrorContains(t, err, "native Images")
}

func TestOpenAIWebBackendMultipartGIFFrameOptions(t *testing.T) {
	for _, frames := range []string{"120", "2.5"} {
		t.Run(frames, func(t *testing.T) {
			var buffer bytes.Buffer
			writer := multipart.NewWriter(&buffer)
			for field, value := range map[string]string{"model": "gpt-image-2", "prompt": "animate", "output_format": "gif", "frame_count": frames, "frame_duration_ms": "10000", "output_compression": "100"} {
				require.NoError(t, writer.WriteField(field, value))
			}
			part, err := writer.CreateFormFile("image", "reference.png")
			require.NoError(t, err)
			image, err := base64.StdEncoding.DecodeString(openAIImagesTestPNGBase64)
			require.NoError(t, err)
			_, err = part.Write(image)
			require.NoError(t, err)
			require.NoError(t, writer.Close())
			parsed := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint, N: 1, Body: buffer.Bytes(), ContentType: writer.FormDataContentType()}
			err = parseOpenAIImagesRequestBody(parsed.ContentType, parsed.Body, parsed)
			if frames == "2.5" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			task, err := OpenAIImagesRequestToTask(parsed, parsed.Body)
			require.NoError(t, err)
			plan, err := planAccountTestOpenAIImageRoute(testAccountImageModeOAuth("free"), task)
			require.NoError(t, err)
			require.Equal(t, OpenAIImageProtocolBackend, plan.Upstream)
			require.Equal(t, new(120), task.FrameCount)
			require.Equal(t, new(10000), task.FrameDurationMS)
			require.Len(t, task.Uploads, 1)
			require.Equal(t, "gif", task.OutputFormat)
		})
	}
}

func TestPrepareOpenAIImageBackendWebFormatContract(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*OpenAIImageTask)
		want   string
	}{
		{name: "omitted frames"},
		{name: "minimum frames", mutate: func(task *OpenAIImageTask) { task.FrameCount, task.FrameDurationMS = new(2), new(20) }},
		{name: "maximum frames", mutate: func(task *OpenAIImageTask) { task.FrameCount, task.FrameDurationMS = new(120), new(10000) }},
		{name: "few frames", mutate: func(task *OpenAIImageTask) { task.FrameCount = new(1) }, want: "2 and 120"},
		{name: "many frames", mutate: func(task *OpenAIImageTask) { task.FrameCount = new(121) }, want: "2 and 120"},
		{name: "short duration", mutate: func(task *OpenAIImageTask) { task.FrameDurationMS = new(19) }, want: "20 and 10000"},
		{name: "long duration", mutate: func(task *OpenAIImageTask) { task.FrameDurationMS = new(10001) }, want: "20 and 10000"},
		{name: "compatible compression", mutate: func(task *OpenAIImageTask) { task.OutputCompression = new(100) }},
		{name: "compression", mutate: func(task *OpenAIImageTask) { task.OutputCompression = new(99) }, want: "output_compression=100"},
		{name: "mask", mutate: func(task *OpenAIImageTask) { task.HasMask = true }, want: "mask editing"},
		{name: "upscale", mutate: func(task *OpenAIImageTask) { task.imageUpscaleOverride = new(true) }, want: "upscaling"},
		{name: "native author", mutate: func(task *OpenAIImageTask) { task.SVG = &OpenAIImagesSVGOptions{Model: "author"} }, want: "native Images"},
		{name: "explicit null author", mutate: func(task *OpenAIImageTask) {
			task.Body = []byte(`{"model":"gpt-image-2","output_format":"gif","svg":null}`)
		}, want: "native Images"},
		{name: "non GIF frames", mutate: func(task *OpenAIImageTask) { task.OutputFormat, task.FrameCount = "png", new(2) }, want: "output_format=gif"},
		{name: "text SVG", mutate: func(task *OpenAIImageTask) { task.OutputFormat, task.Model, task.RequestModel = "svg", "auto", "auto" }},
		{name: "image SVG", mutate: func(task *OpenAIImageTask) { task.OutputFormat = "svg" }, want: "explicit text model"},
		{name: "multiple SVG", mutate: func(task *OpenAIImageTask) {
			task.OutputFormat, task.Model, task.RequestModel, task.N = "svg", "auto", "auto", 2
		}, want: "only one image"},
		{name: "SVG references", mutate: func(task *OpenAIImageTask) {
			task.OutputFormat, task.Model, task.RequestModel = "svg", "gpt-5", "gpt-5"
			task.InputImageURLs = []string{"data:image/png;base64," + openAIImagesTestPNGBase64}
			task.Endpoint = openAIImagesEditsEndpoint
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", RequestModel: "gpt-image-2", ExplicitModel: true, OutputFormat: "gif", Prompt: "draw", N: 1, Endpoint: openAIImagesGenerationsEndpoint}
			if test.mutate != nil {
				test.mutate(task)
			}
			before := *task
			prepared, err := PrepareOpenAIImageBackendRouteTask(task)
			if test.want != "" {
				require.ErrorContains(t, err, test.want)
				require.Nil(t, prepared)
			} else {
				require.NoError(t, err)
				require.Equal(t, task.OutputFormat, prepared.OutputFormat)
				require.Equal(t, task.FrameCount, prepared.FrameCount)
				require.Equal(t, task.FrameDurationMS, prepared.FrameDurationMS)
				require.Nil(t, prepared.SVG)
			}
			require.Equal(t, &before, task)
		})
	}
	for _, field := range []string{`"frame_count":null`, `"frame_count":true`, `"frame_count":2.5`, `"frame_duration_ms":"200"`, `"output_compression":null`} {
		task := &OpenAIImageTask{Model: "gpt-image-2", Prompt: "animate", N: 1, OutputFormat: "gif", Body: []byte(`{"model":"gpt-image-2","tools":[{"type":"image_generation","output_format":"gif",` + field + `}]}`)}
		_, err := PrepareOpenAIImageBackendRouteTask(task)
		require.ErrorContains(t, err, "must be an integer")
	}
	native := &OpenAIImagesRequest{Endpoint: openAIImagesGenerationsEndpoint, N: 1}
	require.NoError(t, parseOpenAIImagesRequestBody("application/json", []byte(`{"model":"gpt-image-2","prompt":"draw","output_format":"gif","frame_count":null,"frame_duration_ms":null}`), native))
	require.Nil(t, native.FrameCount)
	require.Nil(t, native.FrameDurationMS)
}

func TestParseOpenAIResponsesImageTask_MixedFileAndRemoteImagesPreservesBackendReferences(t *testing.T) {
	fileData := base64.StdEncoding.EncodeToString([]byte("商品信息"))
	body := []byte(`{
		"model":"gpt-image-2",
		"input":[{"role":"user","content":[
			{"type":"input_file","file_data":"data:text/plain;base64,` + fileData + `","filename":"商品信息.txt"},
			{"type":"input_image","image_url":"https://cbu01.example.com/source-1.jpg","detail":"auto"},
			{"type":"input_image","image_url":{"url":"https://cbu01.example.com/source-2.jpg"},"detail":"auto"},
			{"type":"input_text","text":"帮我制作一张1688电商平台的商品详情图片"}
		]}]
	}`)

	task, err := ParseOpenAIResponsesImageTask(body)
	require.NoError(t, err)
	require.Equal(t, []string{"https://cbu01.example.com/source-1.jpg", "https://cbu01.example.com/source-2.jpg"}, task.InputImageURLs)
	require.Equal(t, "帮我制作一张1688电商平台的商品详情图片", task.Prompt)
	require.Equal(t, openAIImagesEditsEndpoint, task.Endpoint)

	inputs, err := collectOpenAIReferenceInputs(task.ToImagesRequest())
	require.NoError(t, err)
	require.Len(t, inputs, 3)
	require.Equal(t, []string{"file", "image", "image"}, collectOpenAIReferenceInputFieldNames(inputs))
	require.Equal(t, "data:text/plain;base64,"+fileData, inputs[0].Value)
	require.Equal(t, "https://cbu01.example.com/source-1.jpg", inputs[1].Value)
	require.Equal(t, "https://cbu01.example.com/source-2.jpg", inputs[2].Value)

	remoteImage := func() *http.Response {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
			Body:       io.NopCloser(bytes.NewReader([]byte("remote-image-bytes"))),
		}
	}
	svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{responses: []*http.Response{remoteImage(), remoteImage()}}}
	uploads, err := svc.decodeOpenAIReferenceInputs(context.Background(), inputs)
	require.NoError(t, err)
	require.Len(t, uploads, 3)
	require.Equal(t, "商品信息.txt", uploads[0].FileName)
	require.Equal(t, "source-1.jpg", uploads[1].FileName)
	require.Equal(t, "source-2.jpg", uploads[2].FileName)
}

func TestParseOpenAIResponsesImageTask_MaskValidation(t *testing.T) {
	t.Run("tool mask joins image references and selects edits", func(t *testing.T) {
		task, err := ParseOpenAIResponsesImageTask([]byte(`{
			"model":"gpt-image-2",
			"input":[{"role":"user","content":[
				{"type":"input_text","text":"replace the sky"},
				{"type":"input_image","image_url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+iA0QAAAAASUVORK5CYII="}
			]}],
			"tools":[{"type":"image_generation","mask":{"image_url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+iA0QAAAAASUVORK5CYII="}}]
		}`))
		require.NoError(t, err)
		require.Equal(t, openAIImagesEditsEndpoint, task.Endpoint)
		require.True(t, task.HasMask)
		require.Equal(t, "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+iA0QAAAAASUVORK5CYII=", task.MaskImageURL)
		inputs, err := collectOpenAIReferenceInputs(task.ToImagesRequest())
		require.NoError(t, err)
		require.Equal(t, []string{"image", "mask"}, collectOpenAIReferenceInputFieldNames(inputs))
	})

	t.Run("native preupload image and mask are not subject to fallback classification", func(t *testing.T) {
		task, err := ParseOpenAIResponsesImageTask([]byte(`{
			"model":"gpt-image-2",
			"input":[{"role":"user","content":[
				{"type":"input_text","text":"replace the sky"},
				{"type":"input_image","image_url":"sub2api-image-ref://imgref_source_123"}
			]}],
			"mask":"sub2api-image-ref://imgref_mask_123"
		}`))
		require.NoError(t, err)
		require.True(t, task.HasMask)
		_, err = validateOpenAIResponsesToImagesFallbackTask(task)
		require.ErrorContains(t, err, "preupload references")
	})

	t.Run("mask without image is rejected", func(t *testing.T) {
		_, err := ParseOpenAIResponsesImageTask([]byte(`{
			"model":"gpt-image-2",
			"input":"replace the sky",
			"mask":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+iA0QAAAAASUVORK5CYII="
		}`))
		require.ErrorContains(t, err, "mask requires at least one image reference")
	})

	t.Run("unsupported mask object is rejected", func(t *testing.T) {
		_, err := ParseOpenAIResponsesImageTask([]byte(`{
			"model":"gpt-image-2",
			"input":"replace the sky",
			"mask":{"file_id":"file-123"}
		}`))
		require.ErrorContains(t, err, "mask.file_id is not supported")
	})

	t.Run("input file does not satisfy mask image requirement", func(t *testing.T) {
		_, err := ParseOpenAIResponsesImageTask([]byte(`{
			"model":"gpt-image-2",
			"input":[{"role":"user","content":[{"type":"input_text","text":"edit"},{"type":"input_file","file_data":"data:text/plain;base64,Zm9v"}]}],
			"mask":"https://example.com/mask.png"
		}`))
		require.ErrorContains(t, err, "mask cannot be combined with input_file")
	})

	t.Run("rejects unsupported image URL scheme", func(t *testing.T) {
		_, err := ParseOpenAIResponsesImageTask([]byte(`{
			"model":"gpt-image-2",
			"input":[{"role":"user","content":[{"type":"input_text","text":"edit"},{"type":"input_image","image_url":"mailto:user@example.com"}]}]
		}`))
		require.ErrorContains(t, err, "unsupported image reference scheme")
	})

	t.Run("rejects empty image URL values", func(t *testing.T) {
		for _, imageURL := range []string{`""`, `{}`} {
			body := []byte(`{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_text","text":"edit"},{"type":"input_image","image_url":` + imageURL + `}]}]}`)
			_, err := ParseOpenAIResponsesImageTask(body)
			require.Error(t, err)
		}
	})
}

func TestParseOpenAIResponsesImageTask_HistoryImageGenerationCallKeepsReferenceInput(t *testing.T) {
	body := []byte(`{
		"model":"gpt-image-2",
		"input":[
			{"type":"image_generation_call","result":"` + openAIImagesTestPNGBase64 + `"},
			{"role":"user","content":[
				{"type":"input_text","text":"edit"},
				{"type":"input_image","image_url":"https://example.com/current.png"}
			]}
		]
	}`)

	task, err := ParseOpenAIResponsesImageTask(body)
	require.NoError(t, err)
	require.Equal(t, []string{"data:image/png;base64," + openAIImagesTestPNGBase64, "https://example.com/current.png"}, task.InputImageURLs)
	require.Len(t, task.referenceInputs, 2)
	require.Equal(t, task.InputImageURLs[0], task.referenceInputs[0].Value)
	require.Equal(t, task.InputImageURLs[1], task.referenceInputs[1].Value)
}

func TestParseOpenAIResponsesImageTask(t *testing.T) {
	outputCompression := 80
	partialImages := 2
	toolPartialImages := 3

	tests := []struct {
		name                  string
		body                  []byte
		wantPrompt            string
		wantEndpoint          string
		wantModel             string
		wantRequestModel      string
		wantImages            []string
		wantStream            bool
		wantN                 int
		wantSize              string
		wantSizeTier          string
		wantQuality           string
		wantStyle             string
		wantResponseFormat    string
		wantBackground        string
		wantOutputFormat      string
		wantModeration        string
		wantInputFidelity     string
		wantOutputCompression *int
		wantPartialImages     *int
		wantNativeOptions     bool
		wantErr               string
	}{
		{
			name:               "input string uses generations endpoint",
			body:               []byte(`{"model":"gpt-image-2","input":"draw a dog"}`),
			wantPrompt:         "draw a dog",
			wantEndpoint:       openAIImagesGenerationsEndpoint,
			wantN:              1,
			wantSizeTier:       "2K",
			wantResponseFormat: "",
		},
		{
			name: "image tool fields keep 2048 edge responses request at 2K",
			body: []byte(`{
				"model":"gpt-image-2",
				"input":"draw a poster",
				"tools":[{"type":"image_generation","size":"1152x2048","quality":"high","background":"opaque","output_format":"png","moderation":"low","style":"vivid","partial_images":3}],
				"response_format":"url"
			}`),
			wantPrompt:         "draw a poster",
			wantEndpoint:       openAIImagesGenerationsEndpoint,
			wantN:              1,
			wantSize:           "1152x2048",
			wantSizeTier:       "2K",
			wantQuality:        "high",
			wantBackground:     "opaque",
			wantOutputFormat:   "png",
			wantModeration:     "low",
			wantStyle:          "vivid",
			wantPartialImages:  &toolPartialImages,
			wantResponseFormat: "url",
			wantNativeOptions:  true,
		},
		{
			name: "message array collects text, image urls, and native options",
			body: []byte(`{
				"model":"gpt-image-2",
				"input":[{"role":"user","content":[
					{"type":"input_text","text":"replace the background"},
					{"type":"input_image","image_url":"https://example.com/source.png"},
					{"type":"input_image","image_url":{"url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+iA0QAAAAASUVORK5CYII="}}
				]}],
				"stream":true,
				"n":2,
				"size":"1024x1024",
				"quality":"high",
				"background":"transparent",
				"output_format":"png",
				"moderation":"low",
				"input_fidelity":"high",
				"style":"vivid",
				"output_compression":80,
				"partial_images":2,
				"response_format":"url"
			}`),
			wantPrompt:            "replace the background",
			wantEndpoint:          openAIImagesEditsEndpoint,
			wantImages:            []string{"https://example.com/source.png", "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+iA0QAAAAASUVORK5CYII="},
			wantStream:            true,
			wantN:                 2,
			wantSize:              "1024x1024",
			wantSizeTier:          "1K",
			wantQuality:           "high",
			wantBackground:        "transparent",
			wantOutputFormat:      "png",
			wantModeration:        "low",
			wantInputFidelity:     "high",
			wantStyle:             "vivid",
			wantOutputCompression: &outputCompression,
			wantPartialImages:     &partialImages,
			wantResponseFormat:    "url",
			wantNativeOptions:     true,
		},
		{
			name:               "top level prompt remains compatible",
			body:               []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`),
			wantPrompt:         "draw a cat",
			wantEndpoint:       openAIImagesGenerationsEndpoint,
			wantN:              1,
			wantSizeTier:       "2K",
			wantResponseFormat: "",
		},
		{
			name:               "message string content remains compatible",
			body:               []byte(`{"model":"gpt-image-2","input":[{"role":"user","content":"draw a skyline"}]}`),
			wantPrompt:         "draw a skyline",
			wantEndpoint:       openAIImagesGenerationsEndpoint,
			wantN:              1,
			wantSizeTier:       "2K",
			wantResponseFormat: "",
		},
		{
			name:    "non image model is rejected",
			body:    []byte(`{"model":"gpt-5.4-mini","input":"hi"}`),
			wantErr: "responses image route requires an image model",
		},
		{
			name:    "missing prompt or input text is rejected",
			body:    []byte(`{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.com/source.png"}]}]}`),
			wantErr: "prompt or input text is required",
		},
		{
			name:    "invalid input type is rejected even with top level prompt",
			body:    []byte(`{"model":"gpt-image-2","prompt":"draw a cat","input":{}}`),
			wantErr: "invalid input field type",
		},
		{
			name:    "input array items must be objects",
			body:    []byte(`{"model":"gpt-image-2","input":["draw a dog"]}`),
			wantErr: "input array items must be objects",
		},
		{
			name:    "message content must be string or array",
			body:    []byte(`{"model":"gpt-image-2","input":[{"role":"user","content":{"type":"input_text","text":"draw a dog"}}]}`),
			wantErr: "input content must be a string or array",
		},
		{
			name:    "message content items must be objects",
			body:    []byte(`{"model":"gpt-image-2","input":[{"role":"user","content":["draw a dog"]}]}`),
			wantErr: "input content items must be objects",
		},
		{
			name:    "input_text text must be a string",
			body:    []byte(`{"model":"gpt-image-2","prompt":"draw a cat","input":[{"role":"user","content":[{"type":"input_text","text":["bad"]}]}]}`),
			wantErr: "input_text text must be a string",
		},
		{
			name:    "input_text missing text is rejected even with top level prompt",
			body:    []byte(`{"model":"gpt-image-2","prompt":"draw a cat","input":[{"role":"user","content":[{"type":"input_text"}]}]}`),
			wantErr: "input_text text is required",
		},
		{
			name:    "only input_text contributes to prompt",
			body:    []byte(`{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"text","text":"draw a dog"}]}]}`),
			wantErr: "prompt or input text is required",
		},
		{
			name:    "input_image file id is rejected",
			body:    []byte(`{"model":"gpt-image-2","prompt":"draw a cat","input":[{"role":"user","content":[{"type":"input_image","image_url":{"file_id":"file-123"}}]}]}`),
			wantErr: "input_image file_id is not supported",
		},
		{
			name:    "input_image image_url must be string or object with url",
			body:    []byte(`{"model":"gpt-image-2","prompt":"draw a cat","input":[{"role":"user","content":[{"type":"input_image","image_url":123}]}]}`),
			wantErr: "input_image image_url must be a string or object with url",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseOpenAIResponsesImageTask(tc.body)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}

			require.NoError(t, err)
			require.Equal(t, OpenAIImageProtocolResponses, got.Downstream)
			wantModel := tc.wantModel
			if wantModel == "" {
				wantModel = "gpt-image-2"
			}
			wantRequestModel := tc.wantRequestModel
			if wantRequestModel == "" {
				wantRequestModel = "gpt-image-2"
			}
			require.Equal(t, wantModel, got.Model)
			require.Equal(t, wantRequestModel, got.RequestModel)
			require.Equal(t, tc.wantPrompt, got.Prompt)
			require.Equal(t, tc.wantEndpoint, got.Endpoint)
			require.Equal(t, tc.wantImages, got.InputImageURLs)
			require.Equal(t, tc.wantStream, got.Stream)
			require.Equal(t, tc.wantN, got.N)
			require.Equal(t, tc.wantSize, got.Size)
			require.Equal(t, tc.wantSizeTier, got.SizeTier)
			require.Equal(t, tc.wantQuality, got.Quality)
			require.Equal(t, tc.wantBackground, got.Background)
			require.Equal(t, tc.wantOutputFormat, got.OutputFormat)
			require.Equal(t, tc.wantModeration, got.Moderation)
			require.Equal(t, tc.wantInputFidelity, got.InputFidelity)
			if tc.wantOutputCompression != nil {
				require.NotNil(t, got.OutputCompression)
				require.Equal(t, *tc.wantOutputCompression, *got.OutputCompression)
			} else {
				require.Nil(t, got.OutputCompression)
			}
			if tc.wantPartialImages != nil {
				require.NotNil(t, got.PartialImages)
				require.Equal(t, *tc.wantPartialImages, *got.PartialImages)
			} else {
				require.Nil(t, got.PartialImages)
			}
			require.Equal(t, tc.wantStyle, got.Style)
			require.Equal(t, tc.wantResponseFormat, got.ResponseFormat)
			require.Equal(t, tc.wantNativeOptions, got.HasNativeOptions)
			require.Equal(t, "application/json", got.ContentType)
			require.True(t, got.ExplicitModel)

			sum := sha256.Sum256(tc.body)
			require.Equal(t, hex.EncodeToString(sum[:8]), got.bodyHash)
			require.Equal(t, tc.body, got.Body)
		})
	}
}

func TestValidateOpenAIImageBackendRouteTask(t *testing.T) {
	basic := &OpenAIImageTask{
		Downstream:       OpenAIImageProtocolResponses,
		Model:            "gpt-image-2",
		Prompt:           "draw a cat",
		ResponseFormat:   "url",
		Stream:           true,
		N:                1,
		ExplicitModel:    true,
		HasNativeOptions: false,
	}
	require.NoError(t, ValidateOpenAIImageBackendRouteTask(basic))

	explicitSize := *basic
	explicitSize.Size = "1024x1024"
	explicitSize.ExplicitSize = true
	require.NoError(t, ValidateOpenAIImageBackendRouteTask(&explicitSize))

	quality := *basic
	quality.Quality = "high"
	quality.HasNativeOptions = true
	require.NoError(t, ValidateOpenAIImageBackendRouteTask(&quality))

	multipleImages := *basic
	multipleImages.N = 2
	require.ErrorContains(t, ValidateOpenAIImageBackendRouteTask(&multipleImages), "supports only one image per request")
}

func TestPrepareOpenAIImageBackendRoutePlanTask(t *testing.T) {
	originalSize, originalQuality := "2048x1536", "medium"
	partialImages := 2
	upscale := false
	original := &OpenAIImageTask{
		Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", RequestModel: "gpt-image-2",
		Endpoint: openAIImagesEditsEndpoint, Prompt: "draw a cat", decodedPrompt: "decoded cat", hasDecodedPrompt: true,
		N: 1, Size: "1536x1024", ExplicitSize: true, Quality: "high", Style: "vivid", OutputFormat: "png",
		ImagesCapability: OpenAIImagesCapabilityNative, HasNativeOptions: true, PartialImages: &partialImages,
		InputImageURLs: []string{"https://example.com/reference.png"}, Body: []byte(`{"prompt":"draw a cat"}`),
		originalSize: &originalSize, originalQuality: &originalQuality, originalQualitySource: "request",
		imageUpscaleOverride: &upscale,
	}
	before := *original

	planned, err := prepareOpenAIImageBackendRoutePlanTask(original)
	require.NoError(t, err)
	require.NotSame(t, original, planned)
	require.Equal(t, &before, original)
	require.Equal(t, OpenAIImagesCapabilityBasic, planned.ImagesCapability)
	require.Equal(t, "1536x1024", planned.Size)
	require.Equal(t, "2048x1536", planned.imageInputSize())
	require.Equal(t, "draw a cat", planned.Prompt)
	require.Equal(t, "decoded cat", planned.decodedPrompt)
	require.Equal(t, "high", planned.Quality)
	require.Equal(t, &originalQuality, planned.originalQuality)
	require.NotSame(t, original.originalQuality, planned.originalQuality)
	require.True(t, planned.ExplicitSize)
	require.True(t, planned.HasNativeOptions)
	require.Equal(t, original.InputImageURLs, planned.InputImageURLs)
	require.Equal(t, original.imageUpscaleOverride, planned.imageUpscaleOverride)
	require.Equal(t, original.PartialImages, planned.PartialImages)
	require.NotSame(t, original.PartialImages, planned.PartialImages)

	prepared, err := PrepareOpenAIImageBackendRouteTask(planned)
	require.NoError(t, err)
	require.Equal(t, "draw a cat\n\nImage size: 1536x1024\nStyle: vivid\nQuality: high", prepared.Prompt)
	require.Equal(t, "2048x1536", prepared.imageInputSize())
	require.Equal(t, &originalQuality, prepared.originalQuality)
	require.Empty(t, prepared.Size)
	require.Empty(t, prepared.Quality)
	require.Equal(t, "draw a cat", planned.Prompt)
	require.Equal(t, &before, original)

	// Account-local planning owns mutable request data as well as scalar options.
	planned.InputImageURLs[0] = "https://example.com/changed.png"
	planned.Body[0] = ' '
	*planned.PartialImages = 0
	require.Equal(t, "https://example.com/reference.png", original.InputImageURLs[0])
	require.Equal(t, byte('{'), original.Body[0])
	require.Equal(t, 2, *original.PartialImages)
}

func TestPrepareOpenAIImageBackendRoutePlanTaskRejectsParameters(t *testing.T) {
	_, err := prepareOpenAIImageBackendRoutePlanTask(nil)
	require.ErrorContains(t, err, "parsed image task is required")
	compression := 80
	for _, test := range []struct {
		name   string
		mutate func(*OpenAIImageTask)
		param  string
	}{
		{"multiple images", func(task *OpenAIImageTask) { task.N = 2 }, "n=2"},
		{"jpeg", func(task *OpenAIImageTask) { task.OutputFormat = "jpeg" }, "output_format=jpeg"},
		{"webp", func(task *OpenAIImageTask) { task.OutputFormat = "webp" }, "output_format=webp"},
		{"background", func(task *OpenAIImageTask) { task.Background = "transparent" }, "background=transparent"},
		{"moderation", func(task *OpenAIImageTask) { task.Moderation = "low" }, "moderation=low"},
		{"input fidelity", func(task *OpenAIImageTask) { task.InputFidelity = "high" }, "input_fidelity=high"},
		{"compression", func(task *OpenAIImageTask) { task.OutputCompression = &compression }, "output_compression=80"},
	} {
		t.Run(test.name, func(t *testing.T) {
			task := &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", N: 1, ImagesCapability: OpenAIImagesCapabilityNative}
			test.mutate(task)
			before := *task
			prepared, err := prepareOpenAIImageBackendRoutePlanTask(task)
			require.Nil(t, prepared)
			require.ErrorContains(t, err, test.param)
			require.Equal(t, &before, task)
		})
	}
}

func TestPrepareOpenAIImageBackendRouteTask(t *testing.T) {
	outputCompression := 80
	partialImages := 2
	original := &OpenAIImageTask{
		Downstream:        OpenAIImageProtocolResponses,
		Model:             "gpt-image-2",
		Prompt:            "draw a cat",
		Endpoint:          openAIImagesGenerationsEndpoint,
		ResponseFormat:    "url",
		Size:              "1024x1024",
		ExplicitSize:      true,
		Quality:           "high",
		Background:        "transparent",
		OutputFormat:      "png",
		Moderation:        "low",
		InputFidelity:     "high",
		Style:             "vivid",
		OutputCompression: &outputCompression,
		PartialImages:     &partialImages,
		HasNativeOptions:  true,
		ImagesCapability:  OpenAIImagesCapabilityNative,
		N:                 1,
	}

	prepared, err := PrepareOpenAIImageBackendRouteTask(original)
	require.NoError(t, err)
	require.NotNil(t, prepared)
	require.NotSame(t, original, prepared)
	require.Equal(t, "1024x1024", original.Size)
	require.Equal(t, "draw a cat", original.Prompt)
	require.Equal(t, "high", original.Quality)
	require.True(t, original.ExplicitSize)
	require.True(t, original.HasNativeOptions)
	require.NotNil(t, original.OutputCompression)
	require.NotNil(t, original.PartialImages)

	require.Equal(t, OpenAIImageProtocolResponses, prepared.Downstream)
	require.Equal(t, "", prepared.Size)
	require.Equal(t, "draw a cat\n\nImage size: 1024x1024\nStyle: vivid\nQuality: high\nBackground: transparent", prepared.Prompt)
	require.Equal(t, "1K", prepared.SizeTier)
	require.False(t, prepared.ExplicitSize)
	require.Equal(t, "", prepared.Quality)
	require.Equal(t, "", prepared.Background)
	require.Equal(t, "", prepared.OutputFormat)
	require.Equal(t, "", prepared.Moderation)
	require.Equal(t, "", prepared.InputFidelity)
	require.Equal(t, "", prepared.Style)
	require.Nil(t, prepared.OutputCompression)
	require.Nil(t, prepared.PartialImages)
	require.False(t, prepared.HasNativeOptions)
	require.Equal(t, OpenAIImagesCapabilityBasic, prepared.ImagesCapability)

	t.Run("appends arbitrary size hint into prompt", func(t *testing.T) {
		prepared, err := PrepareOpenAIImageBackendRouteTask(&OpenAIImageTask{
			Downstream:       OpenAIImageProtocolResponses,
			Model:            "gpt-image-2",
			Prompt:           "draw a dog",
			Endpoint:         openAIImagesGenerationsEndpoint,
			ResponseFormat:   "url",
			Size:             "1792*1024",
			Style:            "natural",
			Quality:          "medium",
			Background:       "white",
			ExplicitSize:     true,
			HasNativeOptions: true,
			N:                1,
		})
		require.NoError(t, err)
		require.Equal(t, "draw a dog\n\nImage size: 1792*1024\nStyle: natural\nQuality: medium\nBackground: white", prepared.Prompt)
		require.Equal(t, "", prepared.Size)
	})
}
