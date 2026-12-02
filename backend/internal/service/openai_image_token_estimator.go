package service

import (
	"bytes"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"strconv"
	"strings"

	_ "golang.org/x/image/webp"
)

// OpenAIImageTokenEstimate contains usage-only estimates for an image request.
type OpenAIImageTokenEstimate struct {
	PromptTokens      int
	ImageInputTokens  int
	ImageOutputTokens int
}

// applyOpenAIImageTokenUsageFallback fills only missing usage breakdown fields.
// Declared upstream fields, including zero, remain authoritative.
func applyOpenAIImageTokenUsageFallback(task *OpenAIImageTask, result *OpenAIImageResult) {
	if result != nil && result.measuredImageUsage == nil {
		measured := result.Usage
		result.measuredImageUsage = &measured
	}
	if task == nil || result == nil || result.UpstreamProtocol == OpenAIImageProtocolExcel {
		return
	}
	estimate := estimateOpenAIImageTokenUsage(task, result)
	usage := &result.Usage
	if !result.usagePresence.textInput && usage.TextInputTokens == 0 && estimate.PromptTokens > 0 {
		usage.TextInputTokens = estimate.PromptTokens
	}
	if !result.usagePresence.imageInput && usage.ImageInputTokens == 0 && estimate.ImageInputTokens > 0 {
		usage.ImageInputTokens = estimate.ImageInputTokens
	}
	if !result.usagePresence.imageOutput && usage.ImageOutputTokens == 0 && estimate.ImageOutputTokens > 0 {
		usage.ImageOutputTokens = estimate.ImageOutputTokens
	}
	if !result.usagePresence.input && usage.InputTokens == 0 {
		usage.InputTokens = usage.TextInputTokens + usage.ImageInputTokens
	}
	if !result.usagePresence.output && usage.OutputTokens == 0 {
		usage.OutputTokens = usage.TextOutputTokens + usage.ImageOutputTokens
	}
}

func estimateOpenAIImageTokenUsage(task *OpenAIImageTask, result *OpenAIImageResult) OpenAIImageTokenEstimate {
	if task == nil || result == nil || result.UpstreamProtocol == OpenAIImageProtocolExcel {
		return OpenAIImageTokenEstimate{}
	}
	model := strings.TrimSpace(result.UpstreamModel)
	if model == "" {
		model = strings.TrimSpace(task.Model)
	}
	estimate := OpenAIImageTokenEstimate{}
	if prompt := strings.TrimSpace(task.Prompt); prompt != "" {
		if codec, err := openAIInputTokensCodecForModel(model); err == nil {
			estimate.PromptTokens, _ = codec.Count(prompt)
		}
	}
	if result.UpstreamProtocol == OpenAIImageProtocolFireFly {
		estimate.ImageInputTokens = fireFlyImageInputTokens(task)
	} else {
		for _, upload := range task.Uploads {
			if width, height, ok := imageDimensionsForUpload(upload); ok {
				estimate.ImageInputTokens += imageTokensForDimensions(width, height)
			}
		}
		if task.MaskUpload != nil {
			if width, height, ok := imageDimensionsForUpload(*task.MaskUpload); ok {
				estimate.ImageInputTokens += imageTokensForDimensions(width, height)
			}
		}
		for _, ref := range task.referenceInputs {
			if ref.Upload != nil {
				if width, height, ok := imageDimensionsForUpload(*ref.Upload); ok {
					estimate.ImageInputTokens += imageTokensForDimensions(width, height)
				}
			}
		}
	}
	quality := task.Quality
	if result.ReasoningEffort != nil {
		quality = *result.ReasoningEffort
	}
	for _, artifact := range result.Images {
		estimate.ImageOutputTokens += imageTokensForDimensionsQuality(artifact.Width, artifact.Height, quality)
	}
	return estimate
}

func fireFlyImageInputTokens(task *OpenAIImageTask) int {
	if task == nil {
		return 0
	}
	references := collectFireFlyNativeReferenceInputs(task.ToImagesRequest())
	if len(references) == 0 {
		tokens := 0
		for _, cached := range task.fireFlyReferenceBytes {
			if width, height, ok := imageDimensionsFromBytes(cached.Data); ok {
				tokens += imageTokensForDimensions(width, height)
			}
		}
		return tokens
	}

	tokens := 0
	for index, ref := range references {
		if cached, ok := reusableFireFlyReferenceBytes(task, references, index); ok {
			if width, height, valid := imageDimensionsFromBytes(cached.Data); valid {
				tokens += imageTokensForDimensions(width, height)
				continue
			}
		}
		if width, height, ok := imageDimensionsForFireFlyReference(ref); ok {
			tokens += imageTokensForDimensions(width, height)
		}
	}
	return tokens
}

func imageDimensionsForFireFlyReference(ref fireFlyNativeReferenceInput) (int, int, bool) {
	if ref.Upload != nil {
		return imageDimensionsForUpload(*ref.Upload)
	}
	if !isOpenAIImageBase64DataURL(ref.URL) {
		return 0, 0, false
	}
	data, _, err := decodeOpenAIReferenceInputDataURL(ref.URL, true)
	if err != nil {
		return 0, 0, false
	}
	return imageDimensionsFromBytes(data)
}

func imageDimensionsForUpload(upload OpenAIImagesUpload) (int, int, bool) {
	if upload.Width > 0 && upload.Height > 0 {
		return upload.Width, upload.Height, true
	}
	return imageDimensionsFromBytes(upload.Data)
}

func imageTokensForDimensions(width, height int) int {
	return imageTokensForDimensionsQuality(width, height, "auto")
}

func imageTokensForDimensionsQuality(width, height int, quality string) int {
	if width <= 0 || height <= 0 {
		return 0
	}
	patches := int64(math.Ceil(float64(width)/32.0)) * int64(math.Ceil(float64(height)/32.0))
	numerator, denominator := int64(33), int64(32)
	switch strings.ToLower(strings.TrimSpace(quality)) {
	case "low":
		numerator, denominator = 17, 64
	case "high":
		numerator, denominator = 65, 16
	}
	return int((patches*numerator + denominator - 1) / denominator)
}

func imageDimensionsFromBytes(data []byte) (int, int, bool) {
	if len(data) == 0 {
		return 0, 0, false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, false
	}
	return cfg.Width, cfg.Height, true
}

func fireFlyReferenceImageSizes(task *OpenAIImageTask) []string {
	if task == nil {
		return nil
	}
	sizes := make([]string, 0, len(task.fireFlyReferenceBytes))
	for _, cached := range task.fireFlyReferenceBytes {
		if width, height, ok := imageDimensionsFromBytes(cached.Data); ok {
			sizes = append(sizes, formatImageDimensions(width, height))
		}
	}
	if len(sizes) == 0 {
		return nil
	}
	return sizes
}

func fireFlyArtifactImageSizes(images []OpenAIImageArtifact) []string {
	sizes := make([]string, 0, len(images))
	for _, image := range images {
		if image.Width > 0 && image.Height > 0 {
			sizes = append(sizes, formatImageDimensions(image.Width, image.Height))
		}
	}
	if len(sizes) == 0 {
		return nil
	}
	return sizes
}

func formatImageDimensions(width, height int) string {
	return strconv.Itoa(width) + "x" + strconv.Itoa(height)
}
