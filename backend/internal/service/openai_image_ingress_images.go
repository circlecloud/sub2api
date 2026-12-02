package service

import "fmt"

func OpenAIImagesRequestToTask(parsed *OpenAIImagesRequest, body []byte) (*OpenAIImageTask, error) {
	if parsed == nil {
		return nil, fmt.Errorf("parsed images request is required")
	}

	effectiveBody := body
	if len(effectiveBody) == 0 {
		effectiveBody = parsed.Body
	}

	size := parsed.imageInputSize()
	task := &OpenAIImageTask{
		originalSize:                 &size,
		Downstream:                   OpenAIImageProtocolImages,
		Model:                        parsed.Model,
		RequestModel:                 resolveOpenAIImagesRequestModel(parsed),
		Prompt:                       parsed.Prompt,
		decodedPrompt:                parsed.decodedPrompt,
		hasDecodedPrompt:             parsed.hasDecodedPrompt,
		promptBeforeClaritySuffix:    parsed.promptBeforeClaritySuffix,
		hasPromptBeforeClaritySuffix: parsed.hasPromptBeforeClaritySuffix,
		InputImageURLs:               cloneOpenAIImageStringSlice(parsed.InputImageURLs),
		MaskImageURL:                 parsed.MaskImageURL,
		Uploads:                      cloneOpenAIImagesUploadSlice(parsed.Uploads),
		MaskUpload:                   cloneOpenAIImagesUploadPtr(parsed.MaskUpload),
		referenceInputs:              cloneOpenAIReferenceInputs(parsed.referenceInputs),
		Endpoint:                     parsed.Endpoint,
		ContentType:                  parsed.ContentType,
		Size:                         parsed.Size,
		SizeTier:                     parsed.SizeTier,
		Quality:                      parsed.Quality,
		Complexity:                   parsed.Complexity,
		FrameCount:                   cloneOpenAIImageIntPtr(parsed.FrameCount),
		FrameDurationMS:              cloneOpenAIImageIntPtr(parsed.FrameDurationMS),
		SVG:                          cloneOpenAIImagesSVGOptions(parsed.SVG),
		svgPresent:                   parsed.svgPresent,
		MarkupImageURL:               parsed.MarkupImageURL,
		MarkupUpload:                 cloneOpenAIImagesUploadPtr(parsed.MarkupUpload),
		Background:                   parsed.Background,
		OutputFormat:                 parsed.OutputFormat,
		Moderation:                   parsed.Moderation,
		InputFidelity:                parsed.InputFidelity,
		Style:                        parsed.Style,
		OutputCompression:            cloneOpenAIImageIntPtr(parsed.OutputCompression),
		PartialImages:                cloneOpenAIImageIntPtr(parsed.PartialImages),
		N:                            parsed.N,
		ExplicitN:                    parsed.ExplicitN,
		Stream:                       parsed.Stream,
		ResponseFormat:               parsed.ResponseFormat,
		ExplicitModel:                parsed.ExplicitModel,
		ExplicitSize:                 parsed.ExplicitSize,
		HasMask:                      parsed.HasMask,
		HasNativeOptions:             parsed.HasNativeOptions,
		ImagesCapability:             parsed.RequiredCapability,
		Multipart:                    parsed.Multipart,
		Body:                         cloneOpenAIImageBytes(effectiveBody),
		bodyHash:                     parsed.bodyHash,
		preuploadBinding:             cloneOpenAIImagePreuploadBinding(parsed.preuploadBinding),
		referenceValuesNormalized:    false,
	}
	task.normalize()
	if err := captureOpenAIImageQualityInput(task); err != nil {
		return nil, err
	}
	if err := normalizeOpenAIImageTaskReferenceValues(task); err != nil {
		return nil, err
	}
	return task, nil
}
