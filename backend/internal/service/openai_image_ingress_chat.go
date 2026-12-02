package service

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

type openAIChatImagePromptPart struct {
	Role string
	Text string
}

func ParseOpenAIChatCompletionsImageTask(body []byte) (*OpenAIImageTask, error) {
	if len(body) == 0 {
		return nil, fmt.Errorf("request body is empty")
	}
	if !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("failed to parse request body")
	}

	modelResult := gjson.GetBytes(body, "model")
	if !modelResult.Exists() || modelResult.Type != gjson.String || strings.TrimSpace(modelResult.String()) == "" {
		return nil, fmt.Errorf("model is required")
	}
	model := strings.TrimSpace(modelResult.String())
	if !IsOpenAIImageGenerationModel(model) && !IsOpenAIWebBackendSVGRequest(body) {
		return nil, fmt.Errorf("chat completions image route requires an image model, got %q", model)
	}
	if gjson.GetBytes(body, "markup").Exists() {
		return nil, fmt.Errorf("markup requires a native Images request")
	}
	if mask := gjson.GetBytes(body, "mask"); mask.Exists() {
		if mask.Type == gjson.String && strings.TrimSpace(mask.String()) == "" {
			return nil, fmt.Errorf("mask must not be empty")
		}
		if mask.IsObject() {
			imageURL := mask.Get("image_url")
			if !imageURL.Exists() {
				return nil, fmt.Errorf("mask must contain image_url")
			}
			if imageURL.Type == gjson.String && strings.TrimSpace(imageURL.String()) == "" {
				return nil, fmt.Errorf("mask.image_url must not be empty")
			}
		}
		return nil, fmt.Errorf("chat completions image route does not support mask")
	}

	prompt, imageURLs, err := extractOpenAIChatCompletionsImageInput(body)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("prompt is required")
	}
	task := &OpenAIImageTask{
		Downstream:     OpenAIImageProtocolChatCompletions,
		Model:          model,
		ExplicitModel:  true,
		Prompt:         strings.TrimSpace(prompt),
		InputImageURLs: imageURLs,
		Endpoint:       openAIImagesGenerationsEndpoint,
		ContentType:    "application/json",
		N:              1,
		Body:           cloneOpenAIImageBytes(body),
	}
	if len(imageURLs) > 0 {
		task.Endpoint = openAIImagesEditsEndpoint
	}
	if stream := gjson.GetBytes(body, "stream"); stream.Exists() {
		if stream.Type != gjson.True && stream.Type != gjson.False {
			return nil, fmt.Errorf("invalid stream field type")
		}
		task.Stream = stream.Bool()
	}
	if includeUsage := gjson.GetBytes(body, "stream_options.include_usage"); includeUsage.Exists() {
		if includeUsage.Type != gjson.True && includeUsage.Type != gjson.False {
			return nil, fmt.Errorf("invalid stream_options.include_usage field type")
		}
		task.IncludeUsage = includeUsage.Bool()
	}
	if n := gjson.GetBytes(body, "n"); n.Exists() {
		if n.Type != gjson.Number {
			return nil, fmt.Errorf("invalid n field type")
		}
		task.N = int(n.Int())
		if task.N <= 0 {
			return nil, fmt.Errorf("n must be greater than 0")
		}
	}
	if size := gjson.GetBytes(body, "size"); size.Exists() {
		if size.Type != gjson.String {
			return nil, fmt.Errorf("invalid size field type")
		}
		task.Size = strings.TrimSpace(size.String())
		task.ExplicitSize = task.Size != ""
	}
	if err := parseOpenAIChatCompletionsImageOptions(body, task); err != nil {
		return nil, err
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

func extractOpenAIChatCompletionsImageInput(body []byte) (string, []string, error) {
	messages := gjson.GetBytes(body, "messages")
	if !messages.Exists() {
		return "", nil, fmt.Errorf("messages is required")
	}
	if !messages.IsArray() {
		return "", nil, fmt.Errorf("messages must be an array")
	}

	parts := make([]openAIChatImagePromptPart, 0)
	imageURLs := make([]string, 0)
	for _, message := range messages.Array() {
		if !message.IsObject() {
			return "", nil, fmt.Errorf("messages items must be objects")
		}
		role := strings.TrimSpace(message.Get("role").String())
		if role == "" {
			role = "user"
		}
		content := message.Get("content")
		if !content.Exists() {
			continue
		}
		texts, urls, err := extractOpenAIChatCompletionsImageMessageContent(content)
		if err != nil {
			return "", nil, err
		}
		for _, text := range texts {
			if trimmed := strings.TrimSpace(text); trimmed != "" {
				parts = append(parts, openAIChatImagePromptPart{Role: role, Text: trimmed})
			}
		}
		imageURLs = append(imageURLs, urls...)
	}

	return buildOpenAIChatCompletionsImagePrompt(parts), imageURLs, nil
}

func extractOpenAIChatCompletionsImageMessageContent(content gjson.Result) ([]string, []string, error) {
	if content.Type == gjson.String {
		return []string{strings.TrimSpace(content.String())}, nil, nil
	}
	if !content.IsArray() {
		return nil, nil, fmt.Errorf("message content must be a string or array")
	}

	texts := make([]string, 0)
	imageURLs := make([]string, 0)
	for _, item := range content.Array() {
		if !item.IsObject() {
			return nil, nil, fmt.Errorf("message content items must be objects")
		}
		typ := strings.TrimSpace(item.Get("type").String())
		switch typ {
		case "text", "input_text":
			text := item.Get("text")
			if !text.Exists() {
				return nil, nil, fmt.Errorf("text content text is required")
			}
			if text.Type != gjson.String {
				return nil, nil, fmt.Errorf("text content text must be a string")
			}
			if trimmed := strings.TrimSpace(text.String()); trimmed != "" {
				texts = append(texts, trimmed)
			}
		case "image_url":
			imageURL, err := extractOpenAIChatCompletionsImageURL(item.Get("image_url"))
			if err != nil {
				return nil, nil, err
			}
			if imageURL != "" {
				imageURLs = append(imageURLs, imageURL)
			}
		}
	}
	return texts, imageURLs, nil
}

func extractOpenAIChatCompletionsImageURL(value gjson.Result) (string, error) {
	if !value.Exists() {
		return "", fmt.Errorf("image_url must be a string or object with url")
	}
	if value.Type == gjson.String {
		trimmed := strings.TrimSpace(value.String())
		if trimmed == "" {
			return "", fmt.Errorf("image_url must not be empty")
		}
		return trimmed, nil
	}
	if !value.IsObject() {
		return "", fmt.Errorf("image_url must be a string or object with url")
	}
	url := value.Get("url")
	if !url.Exists() || url.Type != gjson.String {
		return "", fmt.Errorf("image_url must be a string or object with url")
	}
	trimmed := strings.TrimSpace(url.String())
	if trimmed == "" {
		return "", fmt.Errorf("image_url.url must not be empty")
	}
	return trimmed, nil
}

func buildOpenAIChatCompletionsImagePrompt(parts []openAIChatImagePromptPart) string {
	nonEmpty := make([]openAIChatImagePromptPart, 0, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part.Text) != "" {
			nonEmpty = append(nonEmpty, openAIChatImagePromptPart{Role: strings.TrimSpace(part.Role), Text: strings.TrimSpace(part.Text)})
		}
	}
	if len(nonEmpty) == 0 {
		return ""
	}
	if len(nonEmpty) == 1 && strings.EqualFold(nonEmpty[0].Role, "user") {
		return nonEmpty[0].Text
	}
	lines := make([]string, 0, len(nonEmpty))
	for _, part := range nonEmpty {
		role := part.Role
		if role == "" {
			role = "user"
		}
		lines = append(lines, role+": "+part.Text)
	}
	return strings.Join(lines, "\n")
}

func parseOpenAIChatCompletionsImageOptions(body []byte, task *OpenAIImageTask) error {
	if task == nil {
		return fmt.Errorf("openai image task is required")
	}
	for _, field := range []struct {
		path string
		dest *string
	}{
		{path: "response_format", dest: &task.ResponseFormat},
		{path: "quality", dest: &task.Quality},
		{path: "complexity", dest: &task.Complexity},
		{path: "background", dest: &task.Background},
		{path: "output_format", dest: &task.OutputFormat},
		{path: "moderation", dest: &task.Moderation},
		{path: "input_fidelity", dest: &task.InputFidelity},
		{path: "style", dest: &task.Style},
	} {
		value := gjson.GetBytes(body, field.path)
		if !value.Exists() {
			continue
		}
		if value.Type != gjson.String {
			return fmt.Errorf("invalid %s field type", field.path)
		}
		*field.dest = strings.TrimSpace(value.String())
	}
	if outputCompression := gjson.GetBytes(body, "output_compression"); outputCompression.Exists() {
		if outputCompression.Type != gjson.Number {
			return fmt.Errorf("invalid output_compression field type")
		}
		v := int(outputCompression.Int())
		task.OutputCompression = &v
	}
	if partialImages := gjson.GetBytes(body, "partial_images"); partialImages.Exists() {
		if partialImages.Type != gjson.Number {
			return fmt.Errorf("invalid partial_images field type")
		}
		v := int(partialImages.Int())
		task.PartialImages = &v
	}
	for _, field := range []struct {
		name string
		dest any
	}{
		{"frame_count", &task.FrameCount},
		{"frame_duration_ms", &task.FrameDurationMS},
		{"svg", &task.SVG},
	} {
		if value := gjson.GetBytes(body, field.name); value.Exists() {
			if field.name == "svg" {
				task.svgPresent = true
			}
			if err := json.Unmarshal([]byte(value.Raw), field.dest); err != nil {
				return fmt.Errorf("invalid %s field: %w", field.name, err)
			}
		}
	}
	task.HasNativeOptions = hasOpenAINativeImageOptions(func(path string) bool {
		return gjson.GetBytes(body, path).Exists()
	})
	return nil
}
