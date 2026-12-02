package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
)

const openAIImageBackendSVGMaxTextBytes = 1 << 20

type openAIImageBackendDownloadBudgetContextKey struct{}
type openAIImageBackendDownloaderContextKey struct{}
type openAIImageBackendDownloadProgressContextKey struct{}

func openAIImageBackendDownloader(ctx context.Context) *openAIWebSandboxDownloader {
	downloader, _ := ctx.Value(openAIImageBackendDownloaderContextKey{}).(*openAIWebSandboxDownloader)
	return downloader
}

type openAIImageBackendConversationScope struct {
	UserMessageID string
}

func openAIImageBackendDownloadBudget(ctx context.Context) *openAIWebSandboxBudget {
	budget, _ := ctx.Value(openAIImageBackendDownloadBudgetContextKey{}).(*openAIWebSandboxBudget)
	return budget
}

type openAIImageBackendBoundedReadCloser struct {
	io.Reader
	io.Closer
}

func mergeOpenAIImageBackendOutputItems(items []openAIImageOutputItem, next openAIImageOutputItem) []openAIImageOutputItem {
	key := func(item openAIImageOutputItem) string {
		if item.B64JSON != "" {
			return item.B64JSON
		}
		if comma := strings.IndexByte(item.URL, ','); strings.HasPrefix(item.URL, "data:") && comma >= 0 {
			return item.URL[comma+1:]
		}
		return item.URL
	}
	for _, item := range items {
		if key(item) == key(next) {
			return items
		}
	}
	return append(items, next)
}

func openAIImageBackendFormatPrompt(parsed *OpenAIImagesRequest, prompt string) string {
	if parsed == nil {
		return prompt
	}
	switch strings.ToLower(strings.TrimSpace(parsed.OutputFormat)) {
	case "gif":
		prompt += "\n\nGenerate a real animated GIF file with at least two distinct frames. Return the original downloadable animated GIF, not a static image, sprite sheet, video, or a renamed PNG. You may use tools to create and export the GIF in this conversation."
		if parsed.FrameCount != nil {
			prompt += fmt.Sprintf(" Desired frame_count=%d.", *parsed.FrameCount)
		}
		if parsed.FrameDurationMS != nil {
			prompt += fmt.Sprintf(" Desired frame_duration_ms=%d milliseconds.", *parsed.FrameDurationMS)
		}
	case "svg":
		prompt += "\n\nReturn exactly one complete static, editable SVG XML document, with no explanation. Use only vector paths, geometry, text, and local gradients. Do not use image generation, scripts, animation, external resources, embedded bitmaps, image, foreignObject, DTD, entities, style or CSS."
		if size := parsed.imageInputSize(); openAIImageSizeIsExplicit(size) && strings.Contains(strings.ToLower(size), "x") {
			prompt += " Set the root width/height and viewBox consistently to " + size + "."
		}
	}
	return prompt
}

func prepareOpenAIImageBackendSVGConversationPayload(payload map[string]any, parsed *OpenAIImagesRequest) {
	delete(payload, "system_hints")
	for _, raw := range asOpenAIImageBackendMessages(payload["messages"]) {
		if message, ok := raw.(map[string]any); ok {
			if metadata, ok := message["metadata"].(map[string]any); ok {
				delete(metadata, "system_hints")
			}
		}
	}
	// Native svg.reasoning belongs to the image author API; ordinary text
	// reasoning fields retain their existing WebBackend meaning.
	if effort := openAIImageBackendTextReasoningEffort(parsed); effort != "" {
		payload["thinking_effort"] = effort
	}
}

func openAIImageBackendTextReasoningEffort(parsed *OpenAIImagesRequest) string {
	if parsed == nil || !gjson.ValidBytes(parsed.Body) {
		return ""
	}
	effort := gjson.GetBytes(parsed.Body, "reasoning.effort")
	if !effort.Exists() {
		effort = gjson.GetBytes(parsed.Body, "reasoning_effort")
	}
	if effort.Type != gjson.String {
		return ""
	}
	return strings.TrimSpace(effort.String())
}

func asOpenAIImageBackendMessages(value any) []any {
	messages, _ := value.([]any)
	return messages
}

func observeOpenAIImageBackendResponseModel(observer *upstreamResponseModelObserver, raw []byte) {
	for _, key := range []string{"message", "v.message"} {
		message := gjson.GetBytes(raw, key)
		if message.Get("author.role").String() != "assistant" {
			continue
		}
		channel := strings.TrimSpace(message.Get("channel").String())
		if channel != "" && channel != "final" {
			continue
		}
		model := firstNonEmptyString(message.Get("metadata.model_slug").String(), message.Get("model").String())
		observer.Observe(model, message.Get("end_turn").Bool())
	}
}

func openAIImageBackendUserMessageID(payload map[string]any) string {
	for _, raw := range asOpenAIImageBackendMessages(payload["messages"]) {
		message, _ := raw.(map[string]any)
		author, _ := message["author"].(map[string]any)
		if author["role"] == "user" {
			id, _ := message["id"].(string)
			return id
		}
	}
	return ""
}

func newOpenAIImageBackendBytesItem(data []byte, mimeType, format, size, prompt, responseFormat string) openAIImageOutputItem {
	item := openAIImageOutputItem{OutputFormat: format, Size: size, RevisedPrompt: prompt}
	encoded := base64.StdEncoding.EncodeToString(data)
	if strings.EqualFold(strings.TrimSpace(responseFormat), "url") {
		item.URL = "data:" + mimeType + ";base64," + encoded
	} else {
		item.B64JSON = encoded
	}
	return item
}

func validateOpenAIImageBackendGIFItems(ctx context.Context, items []openAIImageOutputItem, responseFormat string, verifiedSource ...bool) ([]openAIImageOutputItem, error) {
	verified := make([]openAIImageOutputItem, 0, len(items))
	var firstErr error
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return verified, err
		}
		if len(verifiedSource) > 0 && verifiedSource[0] {
			// Only this attempt's shared strict validator may supply metadata.
			if item.OutputFormat == "gif" && item.FrameCount >= 2 && len(item.FrameDurationsMS) == item.FrameCount {
				verified = append(verified, item)
			} else if firstErr == nil {
				firstErr = fmt.Errorf("WebBackend did not return a valid animated GIF")
			}
			continue
		}
		encoded := item.B64JSON
		if encoded == "" {
			if comma := strings.IndexByte(item.URL, ','); strings.HasPrefix(item.URL, "data:") && comma >= 0 {
				encoded = item.URL[comma+1:]
			}
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err == nil {
			var info openAIImageGIFInfo
			info, err = validateOpenAIImageGIF(ctx, data)
			if err == nil {
				verifiedItem := newOpenAIImageBackendBytesItem(data, "image/gif", "gif", fmt.Sprintf("%dx%d", info.Width, info.Height), item.RevisedPrompt, responseFormat)
				verifiedItem.FrameCount = info.FrameCount
				verifiedItem.FrameDurationsMS = append([]int(nil), info.FrameDurationsMS...)
				verified = append(verified, verifiedItem)
			}
		}
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("WebBackend did not return a valid animated GIF")
		}
	}
	return verified, firstErr
}

func openAIImageBackendFormatError(format string) error {
	return &OpenAIImagesUpstreamError{StatusCode: http.StatusBadGateway, ErrorType: "upstream_error",
		Code: "invalid_image_format", Message: "Image generation returned an invalid " + strings.ToUpper(format) + " result",
		UpstreamEndpoint: openAIImageBackendUpstreamEndpoint}
}

func buildOpenAIImageBackendSVGItem(text string, parsed *OpenAIImagesRequest) (openAIImageOutputItem, error) {
	if len(text) > openAIImageBackendSVGMaxTextBytes {
		return openAIImageOutputItem{}, fmt.Errorf("SVG output exceeds the text byte budget")
	}
	document, err := extractOpenAIImageSVGDocument(text)
	if err != nil {
		return openAIImageOutputItem{}, fmt.Errorf("WebBackend SVG extract: %w", err)
	}
	info, err := validateOpenAIImageSVG(document, parsed.imageInputSize())
	if err != nil {
		return openAIImageOutputItem{}, fmt.Errorf("WebBackend SVG validate: %w", err)
	}
	return newOpenAIImageBackendBytesItem(info.Bytes, "image/svg+xml", "svg", fmt.Sprintf("%dx%d", info.Width, info.Height), parsed.Prompt, parsed.ResponseFormat), nil
}
