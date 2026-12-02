package service

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func BuildOpenAIImageChatCompletionsEgressBody(task *OpenAIImageTask, result *OpenAIImageResult) ([]byte, error) {
	content, err := buildOpenAIImageChatCompletionsMarkdown(task, result)
	if err != nil {
		return nil, err
	}
	model := resolveOpenAIImageChatCompletionsModel(task, result)
	payload := map[string]any{
		"id":      "chatcmpl-" + strings.ReplaceAll(uuid.NewString(), "-", ""),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []map[string]any{{
			"index": 0,
			"message": map[string]any{
				"role":    "assistant",
				"content": content,
			},
			"finish_reason": "stop",
		}},
		"usage": buildOpenAIImageChatCompletionsUsage(result),
	}
	return marshalOpenAIImageJSON(payload)
}

func WriteOpenAIImageChatCompletionsEgress(c *gin.Context, task *OpenAIImageTask, result *OpenAIImageResult) error {
	if c == nil {
		return fmt.Errorf("missing request context")
	}
	if task == nil {
		return fmt.Errorf("openai image task is required")
	}
	if result == nil {
		return fmt.Errorf("openai image result is required")
	}
	if !task.Stream {
		body, err := BuildOpenAIImageChatCompletionsEgressBody(task, result)
		if err != nil {
			return err
		}
		c.Data(http.StatusOK, "application/json; charset=utf-8", body)
		return nil
	}
	return writeOpenAIImageChatCompletionsSSE(c, task, result)
}

func buildOpenAIImageChatCompletionsMarkdown(task *OpenAIImageTask, result *OpenAIImageResult) (string, error) {
	if err := validateOpenAIImageEgressResult(result); err != nil {
		return "", err
	}
	parts := make([]string, 0, len(result.Images))
	for index, artifact := range result.Images {
		url, err := openAIImageChatCompletionsArtifactURL(task, artifact)
		if err != nil {
			return "", fmt.Errorf("image artifact %d %w", index, err)
		}
		parts = append(parts, "![image]("+url+")")
	}
	return strings.Join(parts, "\n\n"), nil
}

func openAIImageChatCompletionsArtifactURL(task *OpenAIImageTask, artifact OpenAIImageArtifact) (string, error) {
	if publicURL := strings.TrimSpace(artifact.PublicURL); isHTTPURL(publicURL) {
		return publicURL, nil
	}
	if url := strings.TrimSpace(artifact.URL); url != "" {
		if isHTTPURL(url) || isOpenAIImageDataURL(url) {
			return url, nil
		}
	}
	if dataURL := strings.TrimSpace(artifact.B64JSON); isOpenAIImageDataURL(dataURL) {
		return dataURL, nil
	}
	b64, err := extractOpenAIImageArtifactBase64(artifact)
	if err != nil {
		return "", err
	}
	return "data:" + resolveOpenAIImageArtifactMIMEType(task, artifact) + ";base64," + b64, nil
}

func resolveOpenAIImageChatCompletionsModel(task *OpenAIImageTask, result *OpenAIImageResult) string {
	if model := resolveOpenAIImageResultModel(result); strings.TrimSpace(model) != "" {
		return strings.TrimSpace(model)
	}
	if task != nil {
		return strings.TrimSpace(task.Model)
	}
	return ""
}

func buildOpenAIImageChatCompletionsUsage(result *OpenAIImageResult) map[string]any {
	usage := OpenAIUsage{}
	if result != nil {
		usage = result.Usage
	}
	completionTokens := usage.OutputTokens
	if completionTokens == 0 && usage.ImageOutputTokens > 0 {
		completionTokens = usage.ImageOutputTokens
	}
	payload := map[string]any{
		"prompt_tokens":     usage.InputTokens,
		"completion_tokens": completionTokens,
		"total_tokens":      usage.InputTokens + completionTokens,
	}
	if details := buildOpenAIImageInputTokenDetails(usage); len(details) > 0 {
		payload["prompt_tokens_details"] = details
	}
	completionDetails := make(map[string]any)
	for name, value := range map[string]int{"image_tokens": usage.ImageOutputTokens, "text_tokens": usage.TextOutputTokens, "reasoning_tokens": usage.ThinkingTokens} {
		if value > 0 {
			completionDetails[name] = value
		}
	}
	if len(completionDetails) > 0 {
		payload["completion_tokens_details"] = completionDetails
	}
	for name, value := range map[string]int{
		"cache_read_input_tokens":         usage.CacheReadInputTokens,
		"image_cache_read_tokens":         usage.ImageCacheReadTokens,
		"cache_creation_input_tokens":     usage.CacheCreationInputTokens,
		"cache_creation_30m_input_tokens": usage.CacheCreation30mInputTokens,
		"cache_creation_12h_input_tokens": usage.CacheCreation12hInputTokens,
	} {
		if value > 0 {
			payload[name] = value
		}
	}
	return payload
}

func writeOpenAIImageChatCompletionsSSE(c *gin.Context, task *OpenAIImageTask, result *OpenAIImageResult) error {
	content, err := buildOpenAIImageChatCompletionsMarkdown(task, result)
	if err != nil {
		return err
	}
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return fmt.Errorf("streaming is not supported by response writer")
	}

	id := "chatcmpl-" + strings.ReplaceAll(uuid.NewString(), "-", "")
	created := time.Now().Unix()
	model := resolveOpenAIImageChatCompletionsModel(task, result)

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	if err := writeOpenAIImageChatCompletionsSSEPayload(c, flusher, map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   model,
		"choices": []map[string]any{{
			"index":         0,
			"delta":         map[string]any{"role": "assistant"},
			"finish_reason": nil,
		}},
	}); err != nil {
		return err
	}
	if err := writeOpenAIImageChatCompletionsSSEPayload(c, flusher, map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   model,
		"choices": []map[string]any{{
			"index":         0,
			"delta":         map[string]any{"content": content},
			"finish_reason": nil,
		}},
	}); err != nil {
		return err
	}
	if err := writeOpenAIImageChatCompletionsSSEPayload(c, flusher, map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   model,
		"choices": []map[string]any{{
			"index":         0,
			"delta":         map[string]any{},
			"finish_reason": "stop",
		}},
	}); err != nil {
		return err
	}
	if task.IncludeUsage {
		if err := writeOpenAIImageChatCompletionsSSEPayload(c, flusher, map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []any{},
			"usage":   buildOpenAIImageChatCompletionsUsage(result),
		}); err != nil {
			return err
		}
	}
	if _, err := c.Writer.Write([]byte("data: [DONE]\n\n")); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func writeOpenAIImageChatCompletionsSSEPayload(c *gin.Context, flusher http.Flusher, payload map[string]any) error {
	data, err := marshalOpenAIImageJSON(payload)
	if err != nil {
		return err
	}
	if _, err := c.Writer.Write([]byte("data: ")); err != nil {
		return err
	}
	if _, err := c.Writer.Write(data); err != nil {
		return err
	}
	if _, err := c.Writer.Write([]byte("\n\n")); err != nil {
		return err
	}
	flusher.Flush()
	if c.Request != nil {
		markFireFlyAttemptStreamEvent(c.Request.Context(), data)
	}
	return nil
}
