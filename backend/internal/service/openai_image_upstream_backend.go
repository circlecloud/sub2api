package service

import (
	"context"
	"fmt"
	"strings"
)

const openAIImageBackendUpstreamEndpoint = "/backend-api/f/conversation"

func (s *OpenAIGatewayService) ForwardOpenAIImageToBackend(
	ctx context.Context,
	account *Account,
	task *OpenAIImageTask,
	channelMappedModel string,
) (*OpenAIImageResult, error) {
	if account != nil && account.IsBasispointsExcelShadow() {
		return nil, fmt.Errorf("Excel image tasks require the Excel Images protocol")
	}
	if task == nil {
		return nil, fmt.Errorf("openai image task is required")
	}
	if !isOpenAIBackendImageRouteAccount(account) {
		return nil, &UpstreamFailoverError{
			Origin:     GatewayFailureOriginLocal,
			StatusCode: 0,
		}
	}
	if err := ensureOpenAIImagesBackendEnabled(account); err != nil {
		return nil, err
	}
	inputSize := task.imageInputSize()
	preparedTask, err := PrepareOpenAIImageBackendRouteTask(task)
	if err != nil {
		return nil, err
	}

	parsed := preparedTask.ToImagesRequest()
	if parsed == nil {
		return nil, fmt.Errorf("failed to build backend images request")
	}
	parsed.RequiredCapability = OpenAIImagesCapabilityBasic

	notifyOpenAIImageRoute(ctx, openAIImageBackendUpstreamEndpoint, 0)
	backendResult, executionErr := s.executeOpenAIImagesOAuthBackend(ctx, nil, account, parsed, channelMappedModel)
	if backendResult == nil {
		return nil, executionErr
	}
	result, conversionErr := openAIImageResultFromBackendExecution(backendResult)
	if conversionErr != nil {
		return result, conversionErr
	}
	result.ImageInputSize = inputSize
	result.imageInputSizeCaptured = true
	result.ImageInputCount, result.FileInputCount = parsed.InputMediaCounts()
	result.StreamIncomplete = task.Stream && backendResult.Incomplete
	result.StreamCompleted = task.Stream && !backendResult.Incomplete && len(result.Images) > 0
	return result, executionErr
}

func openAIImageResultFromBackendExecution(backendResult *openAIImageBackendExecutionResult) (*OpenAIImageResult, error) {
	if backendResult == nil {
		return nil, fmt.Errorf("backend image upstream returned no result")
	}
	assistantText := strings.TrimSpace(backendResult.AssistantText)
	if backendResult.Evidence == nil && len(backendResult.Items) == 0 && assistantText == "" && backendResult.Usage == (OpenAIUsage{}) {
		return nil, fmt.Errorf("backend image upstream returned no images")
	}

	images := make([]OpenAIImageArtifact, 0, len(backendResult.Items))
	for _, item := range backendResult.Items {
		artifact := OpenAIImageArtifact{
			B64JSON:          strings.TrimSpace(item.B64JSON),
			URL:              strings.TrimSpace(item.URL),
			RevisedPrompt:    strings.TrimSpace(item.RevisedPrompt),
			OutputFormat:     strings.TrimSpace(item.OutputFormat),
			FrameCount:       item.FrameCount,
			FrameDurationsMS: append([]int(nil), item.FrameDurationsMS...),
			outputSize:       item.Size,
		}
		_, _ = fmt.Sscanf(item.Size, "%dx%d", &artifact.Width, &artifact.Height)
		if artifact.OutputFormat != "" {
			artifact.MIMEType = openAIImageOutputMIMEType(artifact.OutputFormat)
		}
		images = append(images, artifact)
	}

	imageCount := backendResult.ImageCount
	if imageCount <= 0 {
		imageCount = len(images)
	}

	result := &OpenAIImageResult{
		Images:                        images,
		AssistantText:                 assistantText,
		AssistantMessageID:            strings.TrimSpace(backendResult.AssistantMessageID),
		RequestID:                     strings.TrimSpace(backendResult.RequestID),
		Usage:                         backendResult.Usage,
		Model:                         strings.TrimSpace(backendResult.Model),
		BillingModel:                  backendResult.BillingModel,
		webBackendTextImage:           backendResult.TextImage,
		UpstreamModel:                 strings.TrimSpace(backendResult.UpstreamModel),
		UpstreamResponseModel:         backendResult.UpstreamResponseModel,
		UpstreamResponseModelConflict: backendResult.UpstreamResponseModelConflict,
		UpstreamProtocol:              OpenAIImageProtocolBackend,
		UpstreamEndpoint:              openAIImageBackendUpstreamEndpoint,
		ResponseHeaders:               cloneHTTPHeader(backendResult.ResponseHeaders),
		Duration:                      backendResult.Duration,
		FirstTokenMs:                  cloneOpenAIImageIntPtr(backendResult.FirstTokenMs),
		FirstByteMs:                   cloneOpenAIImageIntPtr(backendResult.FirstByteMs),
		StreamFirstEventMs:            cloneOpenAIImageIntPtr(backendResult.StreamFirstEventMs),
		ImageCount:                    imageCount,
		ImageInputCount:               backendResult.ImageInputCount,
		FileInputCount:                backendResult.FileInputCount,
		ImageSize:                     strings.TrimSpace(backendResult.ImageSize),
		ImageInputSize:                backendResult.ImageInputSize,
		imageInputSizeCaptured:        true,
		ImageOutputSizes:              append([]string(nil), backendResult.ImageOutputSizes...),
		ReasoningEffort:               cloneOpenAIImageStringPtr(backendResult.ReasoningEffort),
	}
	if backendResult.Evidence != nil {
		usage := backendResult.Usage
		result.measuredImageUsage = &usage
		result.usagePresence = backendResult.Evidence.UsagePresence
	}
	return result, nil
}

func cloneOpenAIImageStringPtr(src *string) *string {
	if src == nil {
		return nil
	}
	value := strings.TrimSpace(*src)
	if value == "" {
		return nil
	}
	return &value
}
