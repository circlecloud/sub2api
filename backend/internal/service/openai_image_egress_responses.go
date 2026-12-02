package service

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
)

func BuildOpenAIImageResponsesEgressBody(result *OpenAIImageResult, taskOpt ...*OpenAIImageTask) ([]byte, error) {
	var task *OpenAIImageTask
	if len(taskOpt) > 0 {
		task = taskOpt[0]
	}
	if result != nil && len(result.Images) == 0 && strings.TrimSpace(result.AssistantText) != "" {
		if result.BillableFailure || result.UpstreamProtocol == OpenAIImageProtocolBackend {
			return buildOpenAIResponsesNoImageFailedBody(result.ResponseID, resolveOpenAIImageResultModel(result), result.AssistantText, result.Usage)
		}
		return buildOpenAIResponsesAssistantTextResponseBody(resolveOpenAIImageResultModel(result), result.AssistantText, result.AssistantMessageID, result.Usage)
	}
	items, err := buildOpenAIImageResponsesOutputItems(result, task)
	if err != nil {
		return nil, err
	}
	body, err := buildOpenAIResponsesImageResponseBody(resolveOpenAIImageResultModel(result), items, result.Usage)
	if err == nil && result.UpstreamProtocol == OpenAIImageProtocolBackend {
		body, err = sjson.SetBytes(body, "usage", buildOpenAIResponsesImageUsagePayload(result.Usage, 0))
	}
	if err == nil && task != nil && task.imagePostProcessor != nil {
		body = task.imagePostProcessor.preview.rewriteFinalBody(body)
	}
	return body, err
}

func WriteOpenAIImageResponsesEgress(c *gin.Context, task *OpenAIImageTask, result *OpenAIImageResult) error {
	if c == nil {
		return fmt.Errorf("missing request context")
	}
	if task == nil {
		return fmt.Errorf("openai image task is required")
	}
	if result == nil {
		return fmt.Errorf("openai image result is required")
	}

	if task.Stream {
		progressWriter := OpenAIResponsesImageProgressWriterFromContext(openAIResponsesImageRequestContext(c))
		if len(result.Images) > 0 && progressWriter != nil {
			if err := progressWriter.EmitSuccess(); err != nil {
				return err
			}
		}
		// Excel settles measured upstream usage; local progress is presentation,
		// not additional model output to charge to the caller.
		if progressWriter != nil && result.UpstreamProtocol != OpenAIImageProtocolExcel && result.UpstreamProtocol != OpenAIImageProtocolBackend {
			if err := progressWriter.ApplyReasoningUsage(&result.Usage); err != nil {
				return err
			}
		}
		if len(result.Images) == 0 && (result.BillableFailure || result.UpstreamProtocol == OpenAIImageProtocolBackend) {
			failureText := strings.TrimSpace(result.AssistantText)
			if failureText == "" {
				failureText = "openai image result contains no images"
			}
			body, err := buildOpenAIResponsesNoImageFailedBody(result.ResponseID, resolveOpenAIImageResultModel(result), failureText, result.Usage)
			if err != nil {
				return err
			}
			return writeOpenAIResponsesImageSSE(c, body)
		}
		if len(result.Images) == 0 && strings.TrimSpace(result.AssistantText) != "" {
			body, err := BuildOpenAIImageResponsesEgressBody(result, task)
			if err != nil {
				return err
			}
			return writeOpenAIResponsesImageSSE(c, body)
		}
		if result.UpstreamProtocol == OpenAIImageProtocolExcel || result.UpstreamProtocol == OpenAIImageProtocolBackend || (task.imagePostProcessor != nil && task.imagePostProcessor.preview != nil) {
			body, err := BuildOpenAIImageResponsesEgressBody(result, task)
			if err != nil {
				return err
			}
			return writeOpenAIResponsesImageSSE(c, body)
		}
		items, err := buildOpenAIImageResponsesOutputItems(result, task)
		if err != nil {
			return err
		}
		return writeOpenAIResponsesImageItemsSSE(c, resolveOpenAIImageResultModel(result), items, result.Usage)
	}

	body, err := BuildOpenAIImageResponsesEgressBody(result, task)
	if err != nil {
		return err
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
	return nil
}

func buildOpenAIImageResponsesOutputItems(result *OpenAIImageResult, task *OpenAIImageTask) ([]openAIImageOutputItem, error) {
	if err := validateOpenAIImageEgressResult(result); err != nil {
		return nil, err
	}
	responseFormat := normalizeOpenAIImageResponseFormat(task)
	items := make([]openAIImageOutputItem, 0, len(result.Images))
	for index, artifact := range result.Images {
		item := openAIImageOutputItem{
			RevisedPrompt:    strings.TrimSpace(artifact.RevisedPrompt),
			OutputFormat:     resolveOpenAIImageArtifactOutputFormat(task, artifact),
			ResponseFormat:   responseFormat,
			FrameCount:       artifact.FrameCount,
			FrameDurationsMS: append([]int(nil), artifact.FrameDurationsMS...),
		}
		if responseFormat == "url" {
			url, err := extractOpenAIImageArtifactURL(task, artifact)
			if err != nil {
				return nil, fmt.Errorf("image artifact %d %w", index, err)
			}
			item.URL = url
		} else {
			b64, err := extractOpenAIImageArtifactBase64(artifact)
			if err != nil {
				return nil, fmt.Errorf("image artifact %d %w", index, err)
			}
			item.B64JSON = b64
		}
		items = append(items, item)
	}
	return items, nil
}

func normalizeOpenAIImageResponseFormat(task *OpenAIImageTask) string {
	if task == nil {
		return "b64_json"
	}
	responseFormat := strings.ToLower(strings.TrimSpace(task.ResponseFormat))
	if responseFormat == "" {
		return "b64_json"
	}
	return responseFormat
}

func extractOpenAIImageArtifactURL(task *OpenAIImageTask, artifact OpenAIImageArtifact) (string, error) {
	if url := strings.TrimSpace(artifact.PublicURL); isHTTPURL(url) {
		return url, nil
	}
	if url := strings.TrimSpace(artifact.URL); isHTTPURL(url) {
		return url, nil
	}
	b64, err := extractOpenAIImageArtifactBase64(artifact)
	if err != nil {
		return "", fmt.Errorf("is missing URL payload")
	}
	return "data:" + resolveOpenAIImageArtifactMIMEType(task, artifact) + ";base64," + b64, nil
}

func validateOpenAIImageEgressResult(result *OpenAIImageResult) error {
	if result == nil {
		return fmt.Errorf("openai image result is required")
	}
	if len(result.Images) == 0 {
		return fmt.Errorf("openai image result contains no images")
	}
	return nil
}

func resolveOpenAIImageResultModel(result *OpenAIImageResult) string {
	if result == nil {
		return ""
	}
	if model := strings.TrimSpace(result.Model); model != "" {
		return model
	}
	return strings.TrimSpace(result.UpstreamModel)
}

func extractOpenAIImageArtifactBase64(artifact OpenAIImageArtifact) (string, error) {
	if b64 := normalizeOpenAIImageArtifactBase64Payload(artifact.B64JSON); b64 != "" {
		return b64, nil
	}
	if b64 := normalizeOpenAIImageArtifactBase64Payload(artifact.URL); b64 != "" {
		return b64, nil
	}
	return "", fmt.Errorf("is missing base64 payload")
}

func normalizeOpenAIImageArtifactBase64Payload(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if isOpenAIImageBase64DataURL(trimmed) {
		return strings.TrimSpace(stripOpenAIImageDataURLBase64Payload(trimmed))
	}
	if isOpenAIImageDataURL(trimmed) || isOpenAIImageRemoteURL(trimmed) {
		return ""
	}
	return trimmed
}

func isOpenAIImageRemoteURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return false
	}
	if parsed.Scheme == "" {
		return false
	}
	return parsed.Host != "" || strings.Contains(trimmed, "://")
}

func isOpenAIImageBase64DataURL(value string) bool {
	trimmed := strings.TrimSpace(value)
	if !isOpenAIImageDataURL(trimmed) {
		return false
	}
	comma := strings.Index(trimmed, ",")
	if comma < 0 {
		return false
	}
	return strings.Contains(strings.ToLower(trimmed[:comma]), ";base64")
}

func openAIImageDataURLMIMEType(value string) string {
	trimmed := strings.TrimSpace(value)
	if !isOpenAIImageDataURL(trimmed) {
		return ""
	}
	colon := strings.Index(trimmed, ":")
	if colon < 0 || colon+1 >= len(trimmed) {
		return ""
	}
	rest := trimmed[colon+1:]
	separator := strings.Index(rest, ";")
	if separator <= 0 {
		return ""
	}
	return strings.TrimSpace(rest[:separator])
}

func normalizeOpenAIImageOutputFormat(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.Contains(value, "/") {
		return openAIImageOutputFormatFromMimeType(value)
	}
	return strings.ToLower(value)
}

func resolveOpenAIImageArtifactOutputFormat(task *OpenAIImageTask, artifact OpenAIImageArtifact) string {
	if outputFormat := normalizeOpenAIImageOutputFormat(artifact.OutputFormat); outputFormat != "" {
		return outputFormat
	}
	if mimeType := strings.TrimSpace(artifact.MIMEType); mimeType != "" {
		return openAIImageOutputFormatFromMimeType(mimeType)
	}
	if mimeType := openAIImageDataURLMIMEType(artifact.URL); mimeType != "" {
		return openAIImageOutputFormatFromMimeType(mimeType)
	}
	if mimeType := openAIImageDataURLMIMEType(artifact.B64JSON); mimeType != "" {
		return openAIImageOutputFormatFromMimeType(mimeType)
	}
	if task != nil {
		return normalizeOpenAIImageOutputFormat(task.OutputFormat)
	}
	return ""
}

func resolveOpenAIImageArtifactMIMEType(task *OpenAIImageTask, artifact OpenAIImageArtifact) string {
	if outputFormat := resolveOpenAIImageArtifactOutputFormat(task, artifact); outputFormat != "" {
		return openAIImageOutputMIMEType(outputFormat)
	}
	if mimeType := strings.TrimSpace(artifact.MIMEType); mimeType != "" {
		return mimeType
	}
	if mimeType := openAIImageDataURLMIMEType(artifact.URL); mimeType != "" {
		return mimeType
	}
	if mimeType := openAIImageDataURLMIMEType(artifact.B64JSON); mimeType != "" {
		return mimeType
	}
	return openAIImageOutputMIMEType("")
}
