package service

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIImageInputSizeSnapshotSurvivesDowngrade(t *testing.T) {
	for _, size := range []string{"", "auto", "1024x1024", "4K"} {
		t.Run(size, func(t *testing.T) {
			parsed := &OpenAIImagesRequest{Model: "gpt-image-2", Prompt: "draw", Size: size, N: 1}
			downgradeOpenAIImagesRequestForBackend(parsed)
			require.Empty(t, parsed.Size)
			require.Equal(t, size, parsed.imageInputSize())
			task, err := OpenAIImagesRequestToTask(parsed, nil)
			require.NoError(t, err)
			require.Equal(t, size, task.imageInputSize())
			cloned := cloneOpenAIImageTask(task)
			require.Equal(t, task.originalSize, cloned.originalSize)
			require.Equal(t, size, cloned.imageInputSize())
			require.Equal(t, size, cloned.ToImagesRequest().imageInputSize())
			prepared, err := PrepareOpenAIImageBackendRouteTask(&OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw", Size: size, N: 1})
			require.NoError(t, err)
			require.Empty(t, prepared.Size)
			require.Equal(t, size, prepared.imageInputSize())
		})
	}
}

func TestOpenAIImagesRequestToTask(t *testing.T) {
	body := []byte(`{"model":"gpt-image-2","prompt":"replace the background","size":"1024x1024","quality":"high","style":"vivid","response_format":"url","stream":true,"n":2}`)
	sum := sha256.Sum256(body)
	expectedHash := hex.EncodeToString(sum[:8])

	outputCompression := 72
	partialImages := 3
	maskUpload := &OpenAIImagesUpload{
		FieldName:   "mask",
		FileName:    "mask.png",
		ContentType: "image/png",
		Data:        []byte("mask"),
	}
	referenceUpload := &OpenAIImagesUpload{
		FieldName:   "image[]",
		FileName:    "ref.png",
		ContentType: "image/png",
		Data:        []byte("ref"),
	}
	parsed := &OpenAIImagesRequest{
		Endpoint:           openAIImagesEditsEndpoint,
		ContentType:        "application/json",
		Multipart:          false,
		Model:              "gpt-image-2",
		ExplicitModel:      true,
		Prompt:             "replace the background",
		Stream:             true,
		N:                  2,
		Size:               "1024x1024",
		ExplicitSize:       true,
		SizeTier:           "1K",
		ResponseFormat:     "url",
		Quality:            "high",
		Background:         "transparent",
		OutputFormat:       "png",
		Moderation:         "low",
		InputFidelity:      "high",
		Style:              "vivid",
		OutputCompression:  &outputCompression,
		PartialImages:      &partialImages,
		HasMask:            true,
		HasNativeOptions:   true,
		RequiredCapability: OpenAIImagesCapabilityNative,
		InputImageURLs:     []string{"https://example.com/source.png"},
		MaskImageURL:       "https://example.com/mask.png",
		Uploads: []OpenAIImagesUpload{{
			FieldName:   "image",
			FileName:    "source.png",
			ContentType: "image/png",
			Data:        []byte("png"),
		}},
		MaskUpload: maskUpload,
		referenceInputs: []openAIReferenceInput{{
			FieldName: "image[]",
			Upload:    referenceUpload,
		}, {
			FieldName: "mask",
			Value:     "https://example.com/mask.png",
		}},
		Body:     append([]byte(nil), body...),
		bodyHash: expectedHash,
	}

	task, err := OpenAIImagesRequestToTask(parsed, body)
	require.NoError(t, err)
	require.Equal(t, OpenAIImageProtocolImages, task.Downstream)
	require.Equal(t, parsed.Model, task.Model)
	require.Equal(t, parsed.Prompt, task.Prompt)
	require.Equal(t, parsed.Endpoint, task.Endpoint)
	require.Equal(t, parsed.ContentType, task.ContentType)
	require.Equal(t, parsed.ResponseFormat, task.ResponseFormat)
	require.Equal(t, parsed.Background, task.Background)
	require.Equal(t, parsed.OutputFormat, task.OutputFormat)
	require.Equal(t, parsed.Moderation, task.Moderation)
	require.Equal(t, parsed.InputFidelity, task.InputFidelity)
	require.Equal(t, *parsed.OutputCompression, *task.OutputCompression)
	require.Equal(t, *parsed.PartialImages, *task.PartialImages)
	require.Equal(t, parsed.InputImageURLs, task.InputImageURLs)
	require.Equal(t, parsed.MaskImageURL, task.MaskImageURL)
	require.Equal(t, parsed.Uploads, task.Uploads)
	require.Equal(t, *parsed.MaskUpload, *task.MaskUpload)
	require.Equal(t, parsed.referenceInputs[0].FieldName, task.referenceInputs[0].FieldName)
	require.Equal(t, parsed.referenceInputs[0].Upload.FileName, task.referenceInputs[0].Upload.FileName)
	require.Equal(t, parsed.referenceInputs[0].Upload.Data, task.referenceInputs[0].Upload.Data)
	require.Equal(t, parsed.referenceInputs[1], task.referenceInputs[1])
	require.Equal(t, body, task.Body)
	require.Equal(t, expectedHash, task.bodyHash)
	require.Equal(t, parsed.SizeTier, task.SizeTier)
	require.True(t, task.Stream)
	require.Equal(t, 2, task.N)
	require.True(t, task.ExplicitModel)
	require.True(t, task.ExplicitSize)
	require.True(t, task.HasMask)
	require.True(t, task.HasNativeOptions)

	require.NotSame(t, parsed.OutputCompression, task.OutputCompression)
	require.NotSame(t, parsed.PartialImages, task.PartialImages)
	require.NotSame(t, parsed.MaskUpload, task.MaskUpload)
	require.NotSame(t, parsed.referenceInputs[0].Upload, task.referenceInputs[0].Upload)
	parsed.OutputCompression = nil
	parsed.PartialImages = nil
	parsed.MaskUpload = nil
	parsed.Uploads[0].Data[0] = 'X'
	parsed.referenceInputs[0].Upload.Data[0] = 'X'
	parsed.Body[0] = 'X'

	roundTrip := task.ToImagesRequest()
	require.NotNil(t, roundTrip)
	require.Equal(t, parsed.Endpoint, roundTrip.Endpoint)
	require.Equal(t, parsed.Model, roundTrip.Model)
	require.Equal(t, parsed.Prompt, roundTrip.Prompt)
	require.Equal(t, parsed.ContentType, roundTrip.ContentType)
	require.Equal(t, "url", roundTrip.ResponseFormat)
	require.Equal(t, "transparent", roundTrip.Background)
	require.Equal(t, "png", roundTrip.OutputFormat)
	require.Equal(t, "low", roundTrip.Moderation)
	require.Equal(t, "high", roundTrip.InputFidelity)
	require.NotNil(t, roundTrip.OutputCompression)
	require.Equal(t, 72, *roundTrip.OutputCompression)
	require.NotNil(t, roundTrip.PartialImages)
	require.Equal(t, 3, *roundTrip.PartialImages)
	require.Equal(t, []string{"https://example.com/source.png"}, roundTrip.InputImageURLs)
	require.Equal(t, "https://example.com/mask.png", roundTrip.MaskImageURL)
	require.Equal(t, []OpenAIImagesUpload{{
		FieldName:   "image",
		FileName:    "source.png",
		ContentType: "image/png",
		Data:        []byte("png"),
	}}, roundTrip.Uploads)
	require.NotNil(t, roundTrip.MaskUpload)
	require.Equal(t, OpenAIImagesUpload{
		FieldName:   "mask",
		FileName:    "mask.png",
		ContentType: "image/png",
		Data:        []byte("mask"),
	}, *roundTrip.MaskUpload)
	require.Len(t, roundTrip.referenceInputs, 2)
	require.Equal(t, "image[]", roundTrip.referenceInputs[0].FieldName)
	require.NotNil(t, roundTrip.referenceInputs[0].Upload)
	require.Equal(t, "ref.png", roundTrip.referenceInputs[0].Upload.FileName)
	require.Equal(t, []byte("ref"), roundTrip.referenceInputs[0].Upload.Data)
	require.Equal(t, openAIReferenceInput{FieldName: "mask", Value: "https://example.com/mask.png"}, roundTrip.referenceInputs[1])
	require.True(t, roundTrip.HasMask)
	require.Equal(t, body, roundTrip.Body)
	require.Equal(t, expectedHash, roundTrip.bodyHash)
	require.Equal(t, OpenAIImagesCapabilityNative, roundTrip.RequiredCapability)
}

func TestNormalizeOpenAIImageReferenceURL(t *testing.T) {
	normalized, err := normalizeOpenAIImageReferenceURL(openAIImagesTestPNGBase64)
	require.NoError(t, err)
	require.Equal(t, "data:image/png;base64,"+openAIImagesTestPNGBase64, normalized)

	canonical, err := normalizeOpenAIImageReferenceURL("data:image/png;base64," + openAIImagesTestPNGBase64 + "===")
	require.NoError(t, err)
	require.Equal(t, "data:image/png;base64,"+openAIImagesTestPNGBase64, canonical)

	canonical, err = normalizeOpenAIImageReferenceURL("data:image/JPEG;base64," + openAIImagesTestPNGBase64)
	require.NoError(t, err)
	require.Equal(t, "data:image/png;base64,"+openAIImagesTestPNGBase64, canonical)

	for _, value := range []string{
		"https://example.com/reference.png",
		"sub2api-image-ref://imgref_123",
	} {
		unchanged, err := normalizeOpenAIImageReferenceURL(value)
		require.NoError(t, err)
		require.Equal(t, value, unchanged)
	}

	for _, value := range []string{"mailto:user@example.com", "ftp://example.com/reference.png", "javascript:alert(1)", "foo:bar", "not-a-base64-url"} {
		_, err := normalizeOpenAIImageReferenceURL(value)
		require.Error(t, err)
		require.False(t, hasOpenAIImageReferenceScheme(value))
	}
	require.True(t, hasOpenAIImageReferenceScheme("https://example.com/reference.png"))
	require.True(t, hasOpenAIImageReferenceScheme("sub2api-image-ref://imgref_123"))

	for _, value := range []string{"data:image/png;base64,", "data:image/png;base64,%%%%"} {
		_, err := normalizeOpenAIImageReferenceURL(value)
		require.Error(t, err)
	}

	textBase64 := "aGVsbG8="
	_, err = normalizeOpenAIImageReferenceURL(textBase64)
	require.Error(t, err)
}

func TestParseOpenAIResponsesImageTask_NormalizesBareBase64ImageURL(t *testing.T) {
	body := []byte(`{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_image","image_url":"` + openAIImagesTestPNGBase64 + `"},{"type":"input_text","text":"edit"}]}]}`)

	task, err := ParseOpenAIResponsesImageTask(body)
	require.NoError(t, err)
	require.Equal(t, []string{"data:image/png;base64," + openAIImagesTestPNGBase64}, task.InputImageURLs)
	require.Len(t, task.referenceInputs, 1)
	require.Equal(t, task.InputImageURLs[0], task.referenceInputs[0].Value)

	req := task.ToImagesRequest()
	require.Equal(t, task.InputImageURLs, req.InputImageURLs)
	require.Equal(t, task.referenceInputs[0].Value, req.referenceInputs[0].Value)
}

func TestOpenAIImageTaskCloneRevalidatesChangedReferences(t *testing.T) {
	task := &OpenAIImageTask{
		Model:          "gpt-image-2",
		Prompt:         "edit",
		InputImageURLs: []string{"https://example.com/source.png"},
	}
	task.normalize()
	require.NoError(t, normalizeOpenAIImageTaskReferenceValues(task))

	task.InputImageURLs[0] = openAIImagesTestPNGBase64
	cloned := cloneOpenAIImageTask(task)
	require.Equal(t, []string{"data:image/png;base64," + openAIImagesTestPNGBase64}, cloned.InputImageURLs)
	require.Len(t, cloned.referenceInputs, 0)

	task.InputImageURLs[0] = "ftp://example.com/source.png"
	req := task.ToImagesRequest()
	_, err := collectOpenAIReferenceInputs(req)
	require.ErrorContains(t, err, "unsupported image reference scheme")
}

func TestOpenAIImageReferenceNormalizationIsIdempotentAndFormatSafe(t *testing.T) {
	jpeg := encodeOpenAIImageTestJPEG(t, 1, 1)
	webp := encodeOpenAIImageTestWebPVP8X(1, 1)
	for _, tc := range []struct {
		name string
		raw  string
		mime string
	}{
		{name: "jpeg", raw: jpeg, mime: "image/jpeg"},
		{name: "webp", raw: webp, mime: "image/webp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &OpenAIImageTask{InputImageURLs: []string{"  " + tc.raw + "  "}}
			require.NoError(t, normalizeOpenAIImageTaskReferenceValues(task))
			first := task.InputImageURLs[0]
			require.Equal(t, "data:"+tc.mime+";base64,"+tc.raw, first)
			require.NoError(t, normalizeOpenAIImageTaskReferenceValues(task))
			require.Equal(t, first, task.InputImageURLs[0])
		})
	}
}

func TestOpenAIImageReferenceNormalizationErrorDoesNotExposeBase64(t *testing.T) {
	raw := openAIImagesTestPNGBase64 + "invalid"
	task := &OpenAIImageTask{InputImageURLs: []string{raw}}
	err := normalizeOpenAIImageTaskReferenceValues(task)
	require.Error(t, err)
	require.NotContains(t, err.Error(), raw)
	require.ErrorIs(t, normalizeOpenAIImageTaskReferenceValues(task), err)
}

func TestOpenAIImageTaskNativeOptionsRoundTripDeepCopy(t *testing.T) {
	frameCount, frameDurationMS := 3, 120
	parsed := &OpenAIImagesRequest{
		Model: "gpt-image-2.6-sunburst", Prompt: "draw", Complexity: "high",
		FrameCount: &frameCount, FrameDurationMS: &frameDurationMS,
		SVG: &OpenAIImagesSVGOptions{
			Model: "gpt-6-astra",
			Reasoning: &struct {
				Effort string `json:"effort,omitempty"`
			}{Effort: "high"},
		},
		MarkupImageURL: "https://example.com/markup.png",
		MarkupUpload: &OpenAIImagesUpload{
			FieldName: "markup", FileName: "markup.png", ContentType: "image/png",
			Data: []byte("markup"), Width: 64, Height: 32,
		},
	}
	assertNativeOptions := func(req *OpenAIImagesRequest) {
		t.Helper()
		require.Equal(t, "high", req.Complexity)
		require.NotNil(t, req.FrameCount)
		require.Equal(t, 3, *req.FrameCount)
		require.NotNil(t, req.FrameDurationMS)
		require.Equal(t, 120, *req.FrameDurationMS)
		require.NotNil(t, req.SVG)
		require.Equal(t, "gpt-6-astra", req.SVG.Model)
		require.NotNil(t, req.SVG.Reasoning)
		require.Equal(t, "high", req.SVG.Reasoning.Effort)
		require.Equal(t, "https://example.com/markup.png", req.MarkupImageURL)
		require.NotNil(t, req.MarkupUpload)
		require.Equal(t, "markup.png", req.MarkupUpload.FileName)
		require.Equal(t, []byte("markup"), req.MarkupUpload.Data)
		require.Equal(t, 64, req.MarkupUpload.Width)
		require.Equal(t, 32, req.MarkupUpload.Height)
		require.True(t, req.HasNativeOptions)
		require.Equal(t, OpenAIImagesCapabilityNative, req.RequiredCapability)
	}

	task, err := OpenAIImagesRequestToTask(parsed, nil)
	require.NoError(t, err)
	assertNativeOptions(task.ToImagesRequest())
	require.NotSame(t, parsed.FrameCount, task.FrameCount)
	require.NotSame(t, parsed.FrameDurationMS, task.FrameDurationMS)
	require.NotSame(t, parsed.SVG, task.SVG)
	require.NotSame(t, parsed.SVG.Reasoning, task.SVG.Reasoning)
	require.NotSame(t, parsed.MarkupUpload, task.MarkupUpload)
	*parsed.FrameCount, *parsed.FrameDurationMS = 1, 10
	parsed.SVG.Model, parsed.SVG.Reasoning.Effort = "changed", "low"
	parsed.MarkupUpload.Data[0] = 'P'
	assertNativeOptions(task.ToImagesRequest())

	cloned := cloneOpenAIImageTask(task)
	require.NotSame(t, task.FrameCount, cloned.FrameCount)
	require.NotSame(t, task.FrameDurationMS, cloned.FrameDurationMS)
	require.NotSame(t, task.SVG, cloned.SVG)
	require.NotSame(t, task.SVG.Reasoning, cloned.SVG.Reasoning)
	require.NotSame(t, task.MarkupUpload, cloned.MarkupUpload)
	roundTrip := cloned.ToImagesRequest()
	require.NotSame(t, cloned.FrameCount, roundTrip.FrameCount)
	require.NotSame(t, cloned.FrameDurationMS, roundTrip.FrameDurationMS)
	require.NotSame(t, cloned.SVG, roundTrip.SVG)
	require.NotSame(t, cloned.SVG.Reasoning, roundTrip.SVG.Reasoning)
	require.NotSame(t, cloned.MarkupUpload, roundTrip.MarkupUpload)
	*cloned.FrameCount, *cloned.FrameDurationMS = 2, 20
	cloned.SVG.Model, cloned.SVG.Reasoning.Effort = "changed", "medium"
	cloned.MarkupUpload.Data[0] = 'C'
	assertNativeOptions(task.ToImagesRequest())
	assertNativeOptions(roundTrip)
	*roundTrip.FrameCount, *roundTrip.FrameDurationMS = 4, 40
	roundTrip.SVG.Model, roundTrip.SVG.Reasoning.Effort = "round-trip", "low"
	roundTrip.MarkupUpload.Data[0] = 'R'
	require.Equal(t, 2, *cloned.FrameCount)
	require.Equal(t, 20, *cloned.FrameDurationMS)
	require.Equal(t, "changed", cloned.SVG.Model)
	require.Equal(t, "medium", cloned.SVG.Reasoning.Effort)
	require.Equal(t, []byte("Carkup"), cloned.MarkupUpload.Data)
	assertNativeOptions(task.ToImagesRequest())
}

func TestOpenAIImageTaskNativeOptionsCapability(t *testing.T) {
	zero := 0
	for name, task := range map[string]*OpenAIImageTask{
		"complexity":        {Complexity: "high"},
		"frame_count":       {FrameCount: &zero},
		"frame_duration_ms": {FrameDurationMS: &zero},
		"svg":               {SVG: &OpenAIImagesSVGOptions{Model: "gpt-6-astra"}},
		"markup_url":        {MarkupImageURL: "https://example.com/markup.png"},
		"markup_upload":     {MarkupUpload: &OpenAIImagesUpload{Data: []byte("markup")}},
	} {
		t.Run(name, func(t *testing.T) {
			task.Downstream, task.Model, task.Prompt = OpenAIImageProtocolImages, "gpt-image-2.6-sunburst", "draw"
			req := task.ToImagesRequest()
			require.True(t, req.HasNativeOptions)
			require.Equal(t, OpenAIImagesCapabilityNative, req.RequiredCapability)
			task.normalize()
			require.True(t, task.HasNativeOptions)
			account := newOpenAIImagePreuploadBindingBackendAccount(101, 42, true)
			_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
			require.ErrorContains(t, err, "requires basic image capability")
			_, reason := EvaluateOpenAIImageAccount(NewOpenAIImageSchedulingRequirements(task, "", false, nil), account)
			require.Equal(t, "image_backend_parameters", reason)
		})
	}
}

func TestOpenAIImageTaskNativeOptionsNilAndZero(t *testing.T) {
	for _, zeroValues := range []bool{false, true} {
		parsed := &OpenAIImagesRequest{Model: "gpt-image-2.6-flare", Prompt: "draw"}
		if zeroValues {
			zero := 0
			parsed.FrameCount, parsed.FrameDurationMS = &zero, &zero
			parsed.SVG = &OpenAIImagesSVGOptions{Model: "gpt-6-astra"}
		}
		task, err := OpenAIImagesRequestToTask(parsed, nil)
		require.NoError(t, err)
		cloned := cloneOpenAIImageTask(task)
		for _, req := range []*OpenAIImagesRequest{task.ToImagesRequest(), cloned.ToImagesRequest()} {
			require.Nil(t, req.MarkupUpload)
			if zeroValues {
				require.NotNil(t, req.FrameCount)
				require.Zero(t, *req.FrameCount)
				require.NotNil(t, req.FrameDurationMS)
				require.Zero(t, *req.FrameDurationMS)
				require.NotNil(t, req.SVG)
				require.Nil(t, req.SVG.Reasoning)
			} else {
				require.Nil(t, req.FrameCount)
				require.Nil(t, req.FrameDurationMS)
				require.Nil(t, req.SVG)
			}
		}
	}
}

func TestOpenAIImageTaskNativeOptionsMinimalJSONBody(t *testing.T) {
	zero := 0
	parsed := &OpenAIImagesRequest{
		Model: "gpt-image-2.6-flare", Prompt: "draw", Complexity: "high",
		FrameCount: &zero, FrameDurationMS: &zero,
		SVG: &OpenAIImagesSVGOptions{Model: "gpt-6-astra"},
	}
	task, err := OpenAIImagesRequestToTask(parsed, nil)
	require.NoError(t, err)
	body, contentType, err := buildOpenAIImageImagesMinimalJSONBody(cloneOpenAIImageTask(task).ToImagesRequest(), parsed.Model)
	require.NoError(t, err)
	require.Equal(t, "application/json", contentType)
	require.Equal(t, "high", gjson.GetBytes(body, "complexity").String())
	for _, field := range []string{"frame_count", "frame_duration_ms"} {
		require.True(t, gjson.GetBytes(body, field).Exists())
		require.Zero(t, gjson.GetBytes(body, field).Int())
	}
	require.Equal(t, "gpt-6-astra", gjson.GetBytes(body, "svg.model").String())
	for _, markup := range []*OpenAIImagesRequest{
		{Prompt: "draw", MarkupImageURL: "https://example.com/markup.png"},
		{Prompt: "draw", MarkupUpload: &OpenAIImagesUpload{Data: []byte("markup")}},
	} {
		_, _, err := buildOpenAIImageImagesMinimalJSONBody(markup, parsed.Model)
		require.ErrorContains(t, err, "original images request body")
	}
}

func TestOpenAIImagesRequestRequiredCapabilityForModel(t *testing.T) {
	for _, tc := range []struct {
		name  string
		req   *OpenAIImagesRequest
		model string
		want  OpenAIImagesCapability
	}{
		{name: "nil", model: "gpt-image-2", want: OpenAIImagesCapabilityNative},
		{name: "mapped_alias", req: &OpenAIImagesRequest{Model: "image-alias", RequestModel: "image-alias", N: 1}, model: " gpt-image-2.6-flare ", want: OpenAIImagesCapabilityBasic},
		{name: "resolved_request_model", req: &OpenAIImagesRequest{Model: "image-alias", RequestModel: " gpt-image-2.6-sunburst ", N: 1}, want: OpenAIImagesCapabilityBasic},
		{name: "public_model_fallback", req: &OpenAIImagesRequest{Model: "gpt-image-2", N: 1}, want: OpenAIImagesCapabilityBasic},
		{name: "non_gpt_model", req: &OpenAIImagesRequest{Model: "gpt-image-2", RequestModel: "gpt-image-2", N: 1}, model: "dall-e-3", want: OpenAIImagesCapabilityNative},
		{name: "stream", req: &OpenAIImagesRequest{Model: "image-alias", N: 1, Stream: true}, model: "gpt-image-2", want: OpenAIImagesCapabilityNative},
		{name: "multiple_images", req: &OpenAIImagesRequest{Model: "image-alias", N: 2}, model: "gpt-image-2", want: OpenAIImagesCapabilityNative},
		{name: "explicit_size", req: &OpenAIImagesRequest{Model: "image-alias", N: 1, Size: "1024x1024", ExplicitSize: true}, model: "gpt-image-2", want: OpenAIImagesCapabilityNative},
		{name: "native_options", req: &OpenAIImagesRequest{Model: "image-alias", N: 1, HasNativeOptions: true}, model: "gpt-image-2", want: OpenAIImagesCapabilityNative},
		{name: "recompute_stored_capability", req: &OpenAIImagesRequest{Model: "image-alias", N: 1, RequiredCapability: OpenAIImagesCapabilityNative}, model: "gpt-image-2", want: OpenAIImagesCapabilityBasic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.req == nil {
				require.Equal(t, tc.want, tc.req.RequiredCapabilityForModel(tc.model))
				return
			}
			before := *tc.req
			require.Equal(t, tc.want, tc.req.RequiredCapabilityForModel(tc.model))
			require.Equal(t, before, *tc.req)
		})
	}
}
