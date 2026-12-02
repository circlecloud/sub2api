package service

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func testPNGBytes(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func TestImageTokenUsageFallbackUsesAdapterQuality(t *testing.T) {
	for _, sentQuality := range []string{"low", "medium", "high", "auto"} {
		t.Run(sentQuality, func(t *testing.T) {
			task := &OpenAIImageTask{Model: "gpt-image-2", Quality: "max"}
			result := &OpenAIImageResult{UpstreamProtocol: OpenAIImageProtocolImages, ReasoningEffort: optionalTrimmedStringPtr(sentQuality), Images: []OpenAIImageArtifact{{Width: 1024, Height: 1024}}}
			applyOpenAIImageTokenUsageFallback(task, result)
			require.Equal(t, imageTokensForDimensionsQuality(1024, 1024, sentQuality), result.Usage.ImageOutputTokens)
			require.Equal(t, result.Usage.ImageOutputTokens, result.Usage.OutputTokens)
			require.Equal(t, "max", task.Quality)
		})
	}
}

func TestImageUsagePresenceEstimator(t *testing.T) {
	task := &OpenAIImageTask{Model: "gpt-image-2", Prompt: "draw a cat", Uploads: []OpenAIImagesUpload{{Width: 64, Height: 64}}, MaskUpload: &OpenAIImagesUpload{Width: 64, Height: 64}}
	for _, tc := range []struct {
		name, body                       string
		imageIn, imageOut, input, output int
	}{
		{"explicit_zero", `{"usage":{"input_tokens":0,"output_tokens":0,"input_tokens_details":{"text_tokens":0,"image_tokens":0},"output_tokens_details":{"image_tokens":0}}}`, 0, 0, 0, 0},
		{"declared_totals", `{"usage":{"input_tokens":0,"output_tokens":0}}`, 10, 10, 0, 0},
		{"missing_fields", `{"usage":{}}`, 10, 10, -1, 10},
		{"native_output_fallback", `{"usage":{"output_tokens":9}}`, 10, 9, -1, 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage, ok := codexDirectImagesUsage([]byte(tc.body))
			require.True(t, ok)
			result := &OpenAIImageResult{Usage: usage, usagePresence: imageUsagePresence(openAIImageUsageValue([]byte(tc.body))), Images: []OpenAIImageArtifact{{Width: 96, Height: 96}}}
			before := result.usagePresence
			applyOpenAIImageTokenUsageFallback(task, result)
			require.Equal(t, before, result.usagePresence, "estimates must not mark upstream declarations")
			require.Equal(t, tc.imageIn, result.Usage.ImageInputTokens)
			require.Equal(t, tc.imageOut, result.Usage.ImageOutputTokens)
			if tc.input >= 0 {
				require.Equal(t, tc.input, result.Usage.InputTokens)
			} else {
				require.Greater(t, result.Usage.InputTokens, 10)
			}
			require.Equal(t, tc.output, result.Usage.OutputTokens)
		})
	}
}

func TestEstimateOpenAIImageTokenUsageUsesPromptAndFireFlyBytes(t *testing.T) {
	input := testPNGBytes(t, 64, 96)
	output := testPNGBytes(t, 65, 65)
	task := &OpenAIImageTask{
		Model:  "gpt-image-1",
		Prompt: "draw a red fox",
		fireFlyReferenceBytes: []fireFlyReferenceBytesCache{{
			Key:  "input",
			Data: input,
		}},
	}
	outputWidth, outputHeight, ok := imageDimensionsFromBytes(output)
	require.True(t, ok)
	result := &OpenAIImageResult{
		UpstreamModel:    "gpt-image-1",
		UpstreamProtocol: OpenAIImageProtocolFireFly,
		Images:           []OpenAIImageArtifact{{Width: outputWidth, Height: outputHeight}},
	}

	estimate := estimateOpenAIImageTokenUsage(task, result)
	codec, err := openAIInputTokensCodecForModel(task.Model)
	require.NoError(t, err)
	promptTokens, err := codec.Count(task.Prompt)
	require.NoError(t, err)
	require.Equal(t, promptTokens, estimate.PromptTokens)
	require.Equal(t, 7, estimate.ImageInputTokens)
	require.Equal(t, 10, estimate.ImageOutputTokens)

	applyOpenAIImageTokenUsageFallback(task, result)
	require.Equal(t, promptTokens, result.Usage.TextInputTokens)
	require.Equal(t, promptTokens+7, result.Usage.InputTokens)
	require.Equal(t, 10, result.Usage.ImageOutputTokens)
	require.Equal(t, 10, result.Usage.OutputTokens)
}

func TestApplyOpenAIImageTokenUsageFallbackPreservesNonZeroUpstreamUsage(t *testing.T) {
	task := &OpenAIImageTask{Model: "gpt-image-1", Prompt: "hello"}
	result := &OpenAIImageResult{
		Usage: OpenAIUsage{
			InputTokens:       111,
			TextInputTokens:   101,
			ImageInputTokens:  10,
			OutputTokens:      222,
			ImageOutputTokens: 200,
		},
	}
	applyOpenAIImageTokenUsageFallback(task, result)
	require.Equal(t, 111, result.Usage.InputTokens)
	require.Equal(t, 101, result.Usage.TextInputTokens)
	require.Equal(t, 10, result.Usage.ImageInputTokens)
	require.Equal(t, 222, result.Usage.OutputTokens)
	require.Equal(t, 200, result.Usage.ImageOutputTokens)
}

func TestApplyOpenAIImageTokenUsageFallbackKeepsAggregatePrecedence(t *testing.T) {
	task := &OpenAIImageTask{
		Model:  "gpt-image-1",
		Prompt: "hello",
		fireFlyReferenceBytes: []fireFlyReferenceBytesCache{{
			Key:  "input",
			Data: testPNGBytes(t, 64, 64),
		}},
	}
	result := &OpenAIImageResult{
		Usage:            OpenAIUsage{InputTokens: 500, OutputTokens: 600},
		UpstreamProtocol: OpenAIImageProtocolFireFly,
		Images:           []OpenAIImageArtifact{{Width: 96, Height: 96}},
	}
	applyOpenAIImageTokenUsageFallback(task, result)
	require.Equal(t, 500, result.Usage.InputTokens)
	require.Equal(t, 600, result.Usage.OutputTokens)
	require.Positive(t, result.Usage.TextInputTokens)
	require.Equal(t, 5, result.Usage.ImageInputTokens)
	require.Equal(t, 10, result.Usage.ImageOutputTokens)
}

func TestFireFlyImageSizesPropagateToForwardResult(t *testing.T) {
	task := &OpenAIImageTask{Model: "gpt-image-1", fireFlyReferenceBytes: []fireFlyReferenceBytesCache{{
		Key:  "input",
		Data: testPNGBytes(t, 128, 64),
	}}}
	result := &OpenAIImageResult{
		Images:          []OpenAIImageArtifact{{Width: 256, Height: 128}},
		ImageInputSize:  "1024x1024",
		ImageOutputSize: "256x128",
		ImageOutputSizes: []string{
			"256x128",
		},
	}
	result.ImageTokenInputSizes = fireFlyReferenceImageSizes(task)
	result.ImageTokenOutputSizes = fireFlyArtifactImageSizes(result.Images)
	forward := openAIImageResultToForwardResult(task, result)
	require.Equal(t, "1024x1024", forward.ImageInputSize)
	require.Equal(t, "256x128", forward.ImageOutputSize)
	require.Equal(t, []string{"256x128"}, forward.ImageOutputSizes)
	require.Equal(t, []string{"128x64"}, forward.ImageTokenInputSizes)
	require.Equal(t, []string{"256x128"}, forward.ImageTokenOutputSizes)
}

func TestImageTokensForDimensionsQuality(t *testing.T) {
	tests := []struct {
		quality string
		want    int
	}{
		{quality: "low", want: 1},
		{quality: "auto", want: 2},
		{quality: "high", want: 5},
		{quality: "medium", want: 2},
		{quality: "", want: 2},
		{quality: "unknown", want: 2},
	}
	for _, tc := range tests {
		t.Run(tc.quality, func(t *testing.T) {
			require.Equal(t, tc.want, imageTokensForDimensionsQuality(32, 32, tc.quality))
		})
	}
}

func TestEstimateOpenAIImageTokenUsageInputUsesAutoAndSumsImages(t *testing.T) {
	task := &OpenAIImageTask{
		Model:   "gpt-image-1-mini",
		Quality: "high",
		Uploads: []OpenAIImagesUpload{{Data: testPNGBytes(t, 32, 32)}, {Data: testPNGBytes(t, 64, 32)}},
	}
	result := &OpenAIImageResult{Images: []OpenAIImageArtifact{{Width: 32, Height: 32}, {Width: 64, Height: 32}}}
	estimate := estimateOpenAIImageTokenUsage(task, result)
	require.Equal(t, 2+3, estimate.ImageInputTokens)
	require.Equal(t, 5+9, estimate.ImageOutputTokens)
}

func TestApplyOpenAIImageTokenUsageFallbackPreservesUpstreamImageTokens(t *testing.T) {
	task := &OpenAIImageTask{Quality: "high", Uploads: []OpenAIImagesUpload{{Data: testPNGBytes(t, 32, 32)}}}
	result := &OpenAIImageResult{
		Usage:  OpenAIUsage{ImageInputTokens: 41, ImageOutputTokens: 43},
		Images: []OpenAIImageArtifact{{Width: 32, Height: 32}},
	}
	applyOpenAIImageTokenUsageFallback(task, result)
	require.Equal(t, 41, result.Usage.ImageInputTokens)
	require.Equal(t, 43, result.Usage.ImageOutputTokens)
}

func TestEstimateOpenAIImageTokenUsageFireFlyCountsCanonicalReferenceBytesOnce(t *testing.T) {
	first := testPNGBytes(t, 64, 64)
	second := testPNGBytes(t, 32, 32)
	firstUpload := OpenAIImagesUpload{FieldName: "image", Data: first}
	secondUpload := OpenAIImagesUpload{FieldName: "image[]", Data: second}
	task := &OpenAIImageTask{
		Uploads: []OpenAIImagesUpload{firstUpload, secondUpload},
		referenceInputs: []openAIReferenceInput{
			{FieldName: "image", Upload: &firstUpload},
			{FieldName: "image[]", Upload: &secondUpload},
		},
	}
	references := collectFireFlyNativeReferenceInputs(task.ToImagesRequest())
	require.Len(t, references, 2)
	for index, data := range [][]byte{first, second} {
		cacheFireFlyReferenceBytes(task, references, index, fireFlyNativeReferenceBytes{Data: data, ContentType: "image/png"})
	}
	result := &OpenAIImageResult{UpstreamProtocol: OpenAIImageProtocolFireFly}

	estimate := estimateOpenAIImageTokenUsage(task, result)
	require.Equal(t, 5+2, estimate.ImageInputTokens)
}

func TestEstimateOpenAIImageTokenUsageFireFlyBlobCacheFallsBackToCanonicalUpload(t *testing.T) {
	input := testPNGBytes(t, 64, 96)
	upload := OpenAIImagesUpload{FieldName: "image", ContentType: "image/png", Data: input}
	task := &OpenAIImageTask{
		Uploads: []OpenAIImagesUpload{upload},
		referenceInputs: []openAIReferenceInput{
			{FieldName: "image", Upload: &upload},
		},
	}
	references := collectFireFlyNativeReferenceInputs(task.ToImagesRequest())
	cacheFireFlyReferenceBlobPrefix(task, references, []FireFlyReferenceBlob{{ID: "blob-cached", Usage: "subject"}})
	require.Len(t, reusableFireFlyReferenceBlobs(task, references), 1)
	require.Empty(t, task.fireFlyReferenceBytes)

	result := &OpenAIImageResult{UpstreamProtocol: OpenAIImageProtocolFireFly}
	estimate := estimateOpenAIImageTokenUsage(task, result)
	require.Equal(t, 7, estimate.ImageInputTokens)

	(&OpenAIGatewayService{}).cacheAvailableFireFlyReferenceBytes(context.Background(), nil, task, references, nil)
	require.Len(t, task.fireFlyReferenceBytes, 1)
	estimate = estimateOpenAIImageTokenUsage(task, result)
	require.Equal(t, 7, estimate.ImageInputTokens)
}

func TestEstimateOpenAIImageTokenUsageNonFireFlyKeepsUploadReferenceAndMaskCounts(t *testing.T) {
	upload := OpenAIImagesUpload{Data: testPNGBytes(t, 32, 32)}
	mask := OpenAIImagesUpload{Data: testPNGBytes(t, 32, 64)}
	reference := OpenAIImagesUpload{Data: testPNGBytes(t, 64, 32)}
	task := &OpenAIImageTask{
		Uploads:    []OpenAIImagesUpload{upload},
		MaskUpload: &mask,
		referenceInputs: []openAIReferenceInput{
			{Upload: &reference},
		},
		fireFlyReferenceBytes: []fireFlyReferenceBytesCache{{
			Key:  "stale-firefly-cache",
			Data: testPNGBytes(t, 128, 128),
		}},
	}
	result := &OpenAIImageResult{UpstreamProtocol: OpenAIImageProtocolImages}

	estimate := estimateOpenAIImageTokenUsage(task, result)
	require.Equal(t, 2+3+3, estimate.ImageInputTokens)
}

func TestOpenAIImageBillingIgnoresEstimatedUsage(t *testing.T) {
	price := 0.07
	apiKey := &APIKey{Group: &Group{ImagePrice1K: &price}}
	gateway := &GatewayService{billingService: &BillingService{}}
	result := &ForwardResult{ImageCount: 2, ImageSize: "1K"}
	withoutUsage := gateway.calculateRecordUsageCost(context.Background(), result, apiKey, nil, "gpt-image-1", 1, 1, time.Time{})

	result.Usage = ClaudeUsage{InputTokens: 1030, OutputTokens: 1024, ImageOutputTokens: 1024}
	withUsage := gateway.calculateRecordUsageCost(context.Background(), result, apiKey, nil, "gpt-image-1", 1, 1, time.Time{})
	require.Equal(t, withoutUsage.TotalCost, withUsage.TotalCost)
	require.Equal(t, withoutUsage.ActualCost, withUsage.ActualCost)
	require.Equal(t, string(BillingModeImage), withUsage.BillingMode)
}
