package service

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/imroc/req/v3"
)

const (
	openAIWebBackendSearchModel        = "gpt-5-5"
	openAIWebBackendEditableFileModel  = "gpt-5-5-thinking"
	openAIWebBackendThinkingEffort     = "extended"
	openAIWebBackendConversationKind   = "primary_assistant"
	openAIWebBackendConversationReason = "web_backend"
)

// BuildOpenAIWebTaskModerationBody builds transient legacy moderation input without changing the upstream task payload.
func BuildOpenAIWebTaskModerationBody(prompt string, base64Images []string) ([]byte, error) {
	payload := map[string]any{}
	if prompt = strings.TrimSpace(prompt); prompt != "" {
		payload["prompt"] = prompt
	}
	images := normalizeOpenAIWebBase64Images(base64Images)
	if len(images) > 0 {
		moderationImages := make([]map[string]string, 0, len(images))
		for index, image := range images {
			imageURL, err := openAIWebTaskModerationImageURL(image)
			if err != nil {
				return nil, fmt.Errorf("base64 image %d: %w", index+1, err)
			}
			moderationImages = append(moderationImages, map[string]string{"image_url": imageURL})
		}
		payload["images"] = moderationImages
	}
	if len(payload) == 0 {
		return nil, nil
	}
	return json.Marshal(payload)
}

func openAIWebTaskModerationImageURL(value string) (string, error) {
	value = strings.TrimSpace(value)
	if isOpenAIReferenceDataURL(value) {
		if !isOpenAIImageBase64DataURL(value) {
			return "", errors.New("data URL must contain a base64-encoded image")
		}
		data, _, err := decodeOpenAIReferenceInputDataURL(value, true)
		if err != nil {
			return "", err
		}
		if dataURL := (OpenAIImagesUpload{Data: data}).ModerationDataURL(); dataURL != "" {
			return dataURL, nil
		}
		return "", errors.New("data URL is not an image")
	}
	encoded := normalizeOpenAIImageBase64(value)
	if encoded == "" {
		return "", errors.New("invalid base64 image")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", errors.New("invalid base64 image")
	}
	if err := validateOpenAIReferenceInputSize(len(data)); err != nil {
		return "", err
	}
	if dataURL := (OpenAIImagesUpload{Data: data}).ModerationDataURL(); dataURL != "" {
		return dataURL, nil
	}
	return "", errors.New("base64 payload is not an image")
}

func buildOpenAIWebSearchConversationRequest(prompt string) map[string]any {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		prompt = "Search the web."
	}
	return buildOpenAIWebConversationPayload(openAIWebBackendSearchModel, prompt, nil, nil)
}

func buildOpenAIWebEditableFileConversationRequest(kind EditableFileTaskKind, prompt string, base64Images []string) (map[string]any, error) {
	if !isAllowedEditableFileTaskKind(kind) {
		return nil, fmt.Errorf("unsupported editable file kind: %s", kind)
	}
	filtered := normalizeOpenAIWebBase64Images(base64Images)
	if kind == EditableFileTaskKindPSD && len(filtered) == 0 {
		return nil, errors.New("psd generations require at least one base64 image")
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		prompt = "Generate the requested editable file."
	}
	payload := buildOpenAIWebConversationPayload(openAIWebBackendEditableFileModel, prompt, filtered, map[string]any{
		"thinking_effort": openAIWebBackendThinkingEffort,
	})
	payload["editable_file_kind"] = string(kind)
	if len(filtered) > 0 {
		payload["base64_images"] = filtered
	}
	return payload, nil
}

func buildOpenAIWebConversationPayload(model string, prompt string, base64Images []string, extra map[string]any) map[string]any {
	messageContent := map[string]any{
		"content_type": "text",
		"parts":        []string{prompt},
	}
	if len(base64Images) > 0 {
		messageContent["base64_images"] = base64Images
		messageContent["content_type"] = "multimodal_text"
	}
	payload := map[string]any{
		"action":                   "next",
		"client_prepare_state":     "sent",
		"parent_message_id":        uuid.NewString(),
		"model":                    strings.TrimSpace(model),
		"timezone_offset_min":      openAITimezoneOffsetMinutes(),
		"timezone":                 openAITimezoneName(),
		"conversation_mode":        map[string]any{"kind": openAIWebBackendConversationKind},
		"enable_message_followups": true,
		"supports_buffering":       true,
		"supported_encodings":      []string{"v1"},
		"messages": []any{
			map[string]any{
				"id":      uuid.NewString(),
				"author":  map[string]any{"role": "user"},
				"content": messageContent,
				"metadata": map[string]any{
					"developer_mode_connector_ids": []any{},
					"selected_github_repos":        []any{},
					"selected_all_github_repos":    false,
					"serialization_metadata": map[string]any{
						"custom_symbol_offsets": []any{},
					},
					"system_hints": []string{openAIWebBackendConversationReason},
				},
				"create_time": float64(time.Now().UnixMilli()) / 1000,
			},
		},
	}
	for key, value := range extra {
		if strings.TrimSpace(key) == "" {
			continue
		}
		payload[key] = value
	}
	return payload
}

func normalizeOpenAIWebBase64Images(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		out = append(out, value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func readOpenAIWebConversationStream(resp *req.Response, startTime time.Time, errorBodyReadLimit int64) (string, []openAIImagePointerInfo, OpenAIUsage, *int, openAIImageBackendAssistantReply, error) {
	conversationID, pointers, usage, firstTokenMs, reply, err := readOpenAIImageConversationStream(resp, startTime)
	return conversationID, pointers, usage, firstTokenMs, reply, err
}
