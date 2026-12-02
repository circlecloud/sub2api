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
