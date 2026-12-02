package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

func (s *OpenAIGatewayService) ForwardResponsesImageBackendRoute(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	parsed *OpenAIImagesRequest,
	channelMappedModel string,
) (*OpenAIForwardResult, error) {
	if !isOpenAIWebBackendRouteAccount(account) {
		return nil, fmt.Errorf("responses image backend route requires a backend-routed openai oauth image account")
	}
	if err := ensureOpenAIWebBackendEnabled(account); err != nil {
		return nil, err
	}
	execResult, err := s.executeOpenAIWebBackend(ctx, c, account, parsed, channelMappedModel)
	if err != nil {
		return execResult.toForwardResult(parsed != nil && parsed.Stream), writeOpenAIImageBackendExecutionFailure(c, parsed, execResult, OpenAIImageProtocolResponses, err)
	}
	imageResult, err := openAIImageResultFromBackendExecution(execResult)
	if err != nil {
		return execResult.toForwardResult(parsed != nil && parsed.Stream), err
	}
	task, err := OpenAIImagesRequestToTask(parsed, nil)
	if err != nil {
		return execResult.toForwardResult(parsed != nil && parsed.Stream), err
	}
	task.Downstream = OpenAIImageProtocolResponses
	err = WriteOpenAIImageResponsesEgress(c, task, imageResult)
	return execResult.toForwardResult(parsed != nil && parsed.Stream), err
}

func writeOpenAIResponsesImageSSE(c *gin.Context, responseBody []byte) error {
	if c == nil {
		return fmt.Errorf("missing request context")
	}
	if strings.EqualFold(strings.TrimSpace(gjson.GetBytes(responseBody, "status").String()), "failed") {
		return writeOpenAIResponsesImageSSEFailed(c, responseBody)
	}
	progressWriter := OpenAIResponsesImageProgressWriterFromContext(openAIResponsesImageRequestContext(c))
	if progressWriter != nil {
		if err := progressWriter.EmitSuccess(); err != nil {
			return err
		}
		var err error
		responseBody, err = progressWriter.RewriteResponseBody(responseBody)
		if err != nil {
			return err
		}
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	startedImageItemID := ""
	if progressWriter != nil {
		startedImageItemID = progressWriter.StartedImageItemID()
		if err := progressWriter.EnsureCreated(); err != nil {
			return err
		}
		if err := progressWriter.CloseReasoning(); err != nil {
			return err
		}
	} else {
		created := map[string]any{
			"id":         strings.TrimSpace(gjson.GetBytes(responseBody, "id").String()),
			"object":     "response",
			"created_at": gjson.GetBytes(responseBody, "created_at").Int(),
			"model":      strings.TrimSpace(gjson.GetBytes(responseBody, "model").String()),
			"status":     "in_progress",
			"output":     []any{},
		}
		if err := writeOpenAIResponsesImageSSEEvent(c, "response.created", map[string]any{
			"type":     "response.created",
			"response": created,
		}); err != nil {
			return err
		}
	}
	for index, item := range gjson.GetBytes(responseBody, "output").Array() {
		if item.Get("type").String() == "reasoning" {
			continue
		}
		if strings.TrimSpace(item.Get("id").String()) != startedImageItemID {
			if err := writeOpenAIResponsesImageSSEEvent(c, "response.output_item.added", map[string]any{
				"type":         "response.output_item.added",
				"output_index": index,
				"item":         json.RawMessage(buildOpenAIResponsesImageAddedItemRaw(item.Raw)),
			}); err != nil {
				return err
			}
		}
		if err := writeOpenAIResponsesImageSSEEvent(c, "response.output_item.done", map[string]any{
			"type":         "response.output_item.done",
			"output_index": index,
			"item":         json.RawMessage(item.Raw),
		}); err != nil {
			return err
		}
	}
	completedResponse, err := buildOpenAIResponsesImageCompletedEnvelope(responseBody)
	if err != nil {
		return err
	}
	return writeOpenAIResponsesImageSSECompleted(c, completedResponse)
}

func writeOpenAIResponsesImageItemsSSE(c *gin.Context, model string, items []openAIImageOutputItem, usage OpenAIUsage) error {
	if c == nil {
		return fmt.Errorf("missing request context")
	}
	if len(items) == 0 {
		return fmt.Errorf("openai image result contains no images")
	}
	progressWriter := OpenAIResponsesImageProgressWriterFromContext(openAIResponsesImageRequestContext(c))
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	responseID := "resp_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	createdAt := time.Now().Unix()
	startedImageItemID := ""
	if progressWriter != nil {
		responseID = progressWriter.ResponseID()
		createdAt = progressWriter.CreatedAt()
		startedImageItemID = progressWriter.StartedImageItemID()
		if err := progressWriter.EnsureCreated(); err != nil {
			return err
		}
		if err := progressWriter.CloseReasoning(); err != nil {
			return err
		}
	} else {
		created := buildOpenAIResponsesImageLifecycleEnvelope(responseID, createdAt, model, "in_progress", OpenAIUsage{})
		if err := writeOpenAIResponsesImageSSEEvent(c, "response.created", map[string]any{
			"type":     "response.created",
			"response": created,
		}); err != nil {
			return err
		}
	}

	for index, item := range items {
		outputIndex := index
		if progressWriter != nil {
			outputIndex++
		}
		itemID := "ig_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		if outputIndex == 1 && startedImageItemID != "" {
			itemID = startedImageItemID
		}
		if itemID != startedImageItemID {
			if err := writeOpenAIResponsesImageSSEEvent(c, "response.output_item.added", map[string]any{
				"type":         "response.output_item.added",
				"output_index": outputIndex,
				"item":         buildOpenAIResponsesImageStreamItem(itemID, item, "in_progress", false),
			}); err != nil {
				return err
			}
		}
		if err := writeOpenAIResponsesImageSSEEvent(c, "response.output_item.done", map[string]any{
			"type":         "response.output_item.done",
			"output_index": outputIndex,
			"item":         buildOpenAIResponsesImageStreamItem(itemID, item, "completed", true),
		}); err != nil {
			return err
		}
	}
	completedResponse := buildOpenAIResponsesImageLifecycleEnvelope(responseID, createdAt, model, "completed", OpenAIUsage{})
	completedResponse["usage"] = buildOpenAIResponsesImageUsagePayload(usage, len(items))
	return writeOpenAIResponsesImageSSECompleted(c, completedResponse)
}

func openAIResponsesImageRequestContext(c *gin.Context) context.Context {
	if c == nil || c.Request == nil {
		return nil
	}
	return c.Request.Context()
}

func buildOpenAIResponsesImageAddedItemRaw(doneItemRaw string) []byte {
	var item map[string]any
	if err := json.Unmarshal([]byte(doneItemRaw), &item); err != nil {
		return []byte(doneItemRaw)
	}
	item["status"] = "in_progress"
	if item["type"] == "image_generation_call" {
		item["result"] = ""
	} else {
		delete(item, "result")
	}
	encoded, err := json.Marshal(item)
	if err != nil {
		return []byte(doneItemRaw)
	}
	return encoded
}

func buildOpenAIResponsesImageCompletedEnvelope(responseBody []byte) (json.RawMessage, error) {
	if !gjson.ValidBytes(responseBody) {
		return nil, fmt.Errorf("responses image body is not valid json")
	}
	return json.RawMessage(responseBody), nil
}

func buildOpenAIResponsesImageLifecycleEnvelope(responseID string, createdAt int64, model string, status string, usage OpenAIUsage) map[string]any {
	response := map[string]any{
		"id":         strings.TrimSpace(responseID),
		"object":     "response",
		"created_at": createdAt,
		"model":      strings.TrimSpace(model),
		"status":     strings.TrimSpace(status),
		"output":     []any{},
	}
	if response["status"] == "" {
		response["status"] = "completed"
	}
	if usage != (OpenAIUsage{}) {
		response["usage"] = buildOpenAIResponsesImageUsagePayload(usage, 0)
	}
	return response
}

func buildOpenAIResponsesImageUsagePayload(usage OpenAIUsage, fallbackImageTokens int) map[string]any {
	imageTokens := usage.ImageOutputTokens
	if imageTokens == 0 {
		imageTokens = fallbackImageTokens
	}
	payload := map[string]any{
		"input_tokens":  usage.InputTokens,
		"output_tokens": usage.OutputTokens,
		"total_tokens":  usage.InputTokens + usage.OutputTokens,
		"output_tokens_details": map[string]any{
			"image_tokens":     imageTokens,
			"reasoning_tokens": usage.ThinkingTokens,
		},
	}
	if details := buildOpenAIImageInputTokenDetails(usage); len(details) > 0 {
		payload["input_tokens_details"] = details
	}
	if usage.TextOutputTokens > 0 {
		payload["output_tokens_details"].(map[string]any)["text_tokens"] = usage.TextOutputTokens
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

func buildOpenAIImageInputTokenDetails(usage OpenAIUsage) map[string]any {
	details := make(map[string]any)
	for name, value := range map[string]int{"text_tokens": usage.TextInputTokens, "image_tokens": usage.ImageInputTokens, "cached_tokens": usage.CacheReadInputTokens} {
		if value > 0 {
			details[name] = value
		}
	}
	if usage.ImageCacheReadTokens > 0 {
		details["cached_tokens_details"] = map[string]any{"image_tokens": usage.ImageCacheReadTokens}
	}
	return details
}

func buildOpenAIResponsesImageStreamItem(itemID string, item openAIImageOutputItem, status string, includeResult bool) map[string]any {
	output := map[string]any{
		"id":     strings.TrimSpace(itemID),
		"type":   "image_generation_call",
		"status": strings.TrimSpace(status),
	}
	if output["status"] == "" {
		output["status"] = "completed"
	}
	if strings.EqualFold(strings.TrimSpace(item.ResponseFormat), "url") {
		if includeResult {
			if url := strings.TrimSpace(item.URL); url != "" {
				output["url"] = url
			}
		}
	} else if includeResult {
		result := strings.TrimSpace(item.B64JSON)
		if result == "" {
			result = stripOpenAIImageDataURLBase64Payload(item.URL)
		}
		if result != "" {
			output["result"] = result
		}
	} else {
		output["result"] = ""
	}
	if revisedPrompt := strings.TrimSpace(item.RevisedPrompt); revisedPrompt != "" {
		output["revised_prompt"] = revisedPrompt
	}
	if outputFormat := strings.TrimSpace(item.OutputFormat); outputFormat != "" {
		output["output_format"] = outputFormat
	}
	if includeResult && item.FrameCount > 0 {
		output["frame_count"] = item.FrameCount
		output["frame_durations_ms"] = append([]int(nil), item.FrameDurationsMS...)
	}
	return output
}

func writeOpenAIResponsesImageSSEFailed(c *gin.Context, responseBody []byte) error {
	if c == nil {
		return fmt.Errorf("missing request context")
	}
	progressWriter := OpenAIResponsesImageProgressWriterFromContext(openAIResponsesImageRequestContext(c))
	if progressWriter != nil {
		if err := progressWriter.EnsureCreated(); err != nil {
			return err
		}
		if err := progressWriter.CloseReasoning(); err != nil {
			return err
		}
		var err error
		responseBody, err = progressWriter.RewriteResponseBody(responseBody)
		if err != nil {
			return err
		}
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	if !c.Writer.Written() {
		c.Status(http.StatusOK)
	}
	if progressWriter == nil {
		created := map[string]any{
			"id":         strings.TrimSpace(gjson.GetBytes(responseBody, "id").String()),
			"object":     "response",
			"created_at": gjson.GetBytes(responseBody, "created_at").Int(),
			"model":      strings.TrimSpace(gjson.GetBytes(responseBody, "model").String()),
			"status":     "in_progress",
			"output":     []any{},
		}
		if err := writeOpenAIResponsesImageSSEEvent(c, "response.created", map[string]any{
			"type":     "response.created",
			"response": created,
		}); err != nil {
			return err
		}
	}
	if err := writeOpenAIResponsesImageSSEEvent(c, "response.failed", map[string]any{
		"type":     "response.failed",
		"response": json.RawMessage(responseBody),
	}); err != nil {
		return err
	}
	if _, err := c.Writer.Write([]byte("data: [DONE]\n\n")); err != nil {
		return err
	}
	c.Writer.Flush()
	return nil
}

func writeOpenAIResponsesImageSSECompleted(c *gin.Context, completedResponse any) error {
	if err := writeOpenAIResponsesImageSSEEvent(c, "response.completed", map[string]any{
		"type":     "response.completed",
		"response": completedResponse,
	}); err != nil {
		return err
	}
	if _, err := c.Writer.Write([]byte("data: [DONE]\n\n")); err != nil {
		return err
	}
	c.Writer.Flush()
	return nil
}

func writeOpenAIResponsesImageSSEEvent(c *gin.Context, event string, payload map[string]any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := c.Writer.Write([]byte("event: " + event + "\n")); err != nil {
		return err
	}
	if _, err := c.Writer.Write([]byte("data: ")); err != nil {
		return err
	}
	if _, err := c.Writer.Write(data); err != nil {
		return err
	}
	if _, err = c.Writer.Write([]byte("\n\n")); err != nil {
		return err
	}
	c.Writer.Flush()
	if c.Request != nil {
		markFireFlyAttemptStreamEvent(c.Request.Context(), data)
	}
	return nil
}

func buildOpenAIResponsesImageResponseBody(model string, items []openAIImageOutputItem, usage OpenAIUsage) ([]byte, error) {
	outputs := make([]map[string]any, 0, len(items))
	for _, item := range items {
		output := map[string]any{
			"id":     "ig_" + strings.ReplaceAll(uuid.NewString(), "-", ""),
			"type":   "image_generation_call",
			"status": "completed",
		}
		if strings.EqualFold(strings.TrimSpace(item.ResponseFormat), "url") {
			if url := strings.TrimSpace(item.URL); url != "" {
				output["url"] = url
			}
		} else {
			result := strings.TrimSpace(item.B64JSON)
			if result == "" {
				result = stripOpenAIImageDataURLBase64Payload(item.URL)
			}
			if result != "" {
				output["result"] = result
			}
		}
		if revisedPrompt := strings.TrimSpace(item.RevisedPrompt); revisedPrompt != "" {
			output["revised_prompt"] = revisedPrompt
		}
		if outputFormat := strings.TrimSpace(item.OutputFormat); outputFormat != "" {
			output["output_format"] = outputFormat
		}
		outputs = append(outputs, output)
	}

	payload := map[string]any{
		"id":         "resp_" + strings.ReplaceAll(uuid.NewString(), "-", ""),
		"object":     "response",
		"created_at": time.Now().Unix(),
		"model":      strings.TrimSpace(model),
		"status":     "completed",
		"output":     outputs,
		"usage":      buildOpenAIResponsesImageUsagePayload(usage, len(items)),
	}
	return json.Marshal(payload)
}

func buildOpenAIResponsesNoImageFailedBody(responseID string, model string, text string, usage OpenAIUsage) ([]byte, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("assistant response text is required")
	}
	responseID = strings.TrimSpace(responseID)
	if responseID == "" {
		responseID = "resp_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	payload := map[string]any{
		"id":         responseID,
		"object":     "response",
		"created_at": time.Now().Unix(),
		"model":      strings.TrimSpace(model),
		"status":     "failed",
		"output":     []any{},
		"error": map[string]any{
			"type":    "server_error",
			"code":    "no_image_generated",
			"message": text,
		},
		"usage": buildOpenAIResponsesImageUsagePayload(usage, 0),
	}
	return json.Marshal(payload)
}

func buildOpenAIResponsesAssistantTextResponseBody(model string, text string, messageID string, usage OpenAIUsage) ([]byte, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("assistant response text is required")
	}
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		messageID = "msg_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	payload := map[string]any{
		"id":         "resp_" + strings.ReplaceAll(uuid.NewString(), "-", ""),
		"object":     "response",
		"created_at": time.Now().Unix(),
		"model":      strings.TrimSpace(model),
		"status":     "completed",
		"output": []map[string]any{{
			"id":     messageID,
			"type":   "message",
			"status": "completed",
			"role":   "assistant",
			"content": []map[string]any{{
				"type":        "output_text",
				"text":        text,
				"annotations": []any{},
			}},
		}},
		"usage": map[string]any{
			"input_tokens":  usage.InputTokens,
			"output_tokens": usage.OutputTokens,
			"total_tokens":  usage.InputTokens + usage.OutputTokens,
		},
	}
	return json.Marshal(payload)
}

func stripOpenAIImageDataURLBase64Payload(value string) string {
	trimmed := strings.TrimSpace(value)
	if comma := strings.Index(trimmed, ","); comma >= 0 && strings.Contains(strings.ToLower(trimmed[:comma]), ";base64") {
		return strings.TrimSpace(trimmed[comma+1:])
	}
	return trimmed
}

func ParseOpenAIResponsesImageRequest(body []byte) (*OpenAIImagesRequest, error) {
	task, err := ParseOpenAIResponsesImageTask(body)
	if err != nil {
		return nil, err
	}
	req := task.ToImagesRequest()
	if req == nil {
		return nil, fmt.Errorf("failed to build images request")
	}
	// 兼容旧行为：Responses 图片 wrapper 历史上始终标记为 basic，
	// 新的 canonical task 保留更细粒度字段，供后续路由层直接使用。
	req.RequiredCapability = OpenAIImagesCapabilityBasic
	return req, nil
}

func extractOpenAIResponsesImageInput(body []byte) (string, []string, []openAIReferenceInput, error) {
	input := gjson.GetBytes(body, "input")
	if !input.Exists() {
		return "", nil, nil, fmt.Errorf("prompt or input text is required")
	}
	if input.Type == gjson.String {
		return strings.TrimSpace(input.String()), nil, nil, nil
	}
	if !input.IsArray() {
		return "", nil, nil, fmt.Errorf("invalid input field type")
	}

	items := input.Array()
	if len(items) == 0 {
		return "", nil, nil, fmt.Errorf("prompt or input text is required")
	}

	// 找到最后一个 user message 的索引
	lastUserIdx := -1
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Get("role").String() == "user" {
			lastUserIdx = i
			break
		}
	}

	// 从最后一个 user message 往前最多 3 条中提取 image_generation_call 的 result 作为参考图
	historyImages := make([]string, 0)
	if lastUserIdx > 0 {
		start := lastUserIdx - 3
		if start < 0 {
			start = 0
		}
		for i := lastUserIdx - 1; i >= start; i-- {
			typ := strings.TrimSpace(items[i].Get("type").String())
			if typ == "image_generation_call" {
				if result := strings.TrimSpace(items[i].Get("result").String()); result != "" {
					historyImages = append(historyImages, result)
				}
				break
			}
		}
	}

	// 解析最后一个 user message 的全部内容（text、image、file 等）
	texts := make([]string, 0)
	images := make([]string, 0, len(historyImages))
	referenceInputs := make([]openAIReferenceInput, 0, len(historyImages))
	for _, image := range historyImages {
		appendOpenAIResponsesImageReference(&images, &referenceInputs, image)
	}

	if lastUserIdx >= 0 {
		lastUser := items[lastUserIdx]
		if content := lastUser.Get("content"); content.Exists() {
			if err := appendOpenAIResponsesImageMessageContent(content, &texts, &images, &referenceInputs); err != nil {
				return "", nil, nil, err
			}
		}
	} else {
		// 没有 user message，fallback 到原始逻辑：解析所有 items
		for _, item := range items {
			if !item.IsObject() {
				return "", nil, nil, fmt.Errorf("input array items must be objects")
			}
			if content := item.Get("content"); content.Exists() {
				if err := appendOpenAIResponsesImageMessageContent(content, &texts, &images, &referenceInputs); err != nil {
					return "", nil, nil, err
				}
				continue
			}
			if err := appendOpenAIResponsesImageInputObject(item, &texts, &images, &referenceInputs); err != nil {
				return "", nil, nil, err
			}
		}
	}

	return strings.TrimSpace(strings.Join(texts, "\n")), images, referenceInputs, nil
}

func appendOpenAIResponsesImageMessageContent(value gjson.Result, texts *[]string, images *[]string, referenceInputs *[]openAIReferenceInput) error {
	if value.Type == gjson.String {
		if text := strings.TrimSpace(value.String()); text != "" {
			*texts = append(*texts, text)
		}
		return nil
	}
	if !value.IsArray() {
		return fmt.Errorf("input content must be a string or array")
	}
	for _, item := range value.Array() {
		if !item.IsObject() {
			return fmt.Errorf("input content items must be objects")
		}
		if err := appendOpenAIResponsesImageInputObject(item, texts, images, referenceInputs); err != nil {
			return err
		}
	}
	return nil
}

func appendOpenAIResponsesImageReference(images *[]string, referenceInputs *[]openAIReferenceInput, raw string) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return
	}
	if refID, ok := parseOpenAIImagePreuploadRefFromString(value); ok {
		for _, input := range *referenceInputs {
			if classifyOpenAIImagesMultipartReferenceField(input.FieldName) == "image" && strings.TrimSpace(input.RefID) == refID {
				return
			}
		}
		*referenceInputs = append(*referenceInputs, openAIReferenceInput{FieldName: "image", RefID: refID})
		return
	}
	for _, input := range *referenceInputs {
		if classifyOpenAIImagesMultipartReferenceField(input.FieldName) == "image" && strings.TrimSpace(input.Value) == value && strings.TrimSpace(input.RefID) == "" && input.Upload == nil {
			return
		}
	}
	*images = append(*images, value)
	*referenceInputs = append(*referenceInputs, openAIReferenceInput{FieldName: "image", Value: value})
}

func appendOpenAIResponsesImageInputObject(value gjson.Result, texts *[]string, images *[]string, referenceInputs *[]openAIReferenceInput) error {
	if !value.IsObject() {
		return fmt.Errorf("input content items must be objects")
	}

	typ := strings.TrimSpace(value.Get("type").String())
	switch typ {
	case "input_text":
		text := value.Get("text")
		if !text.Exists() {
			return fmt.Errorf("input_text text is required")
		}
		if text.Type != gjson.String {
			return fmt.Errorf("input_text text must be a string")
		}
		if trimmed := strings.TrimSpace(text.String()); trimmed != "" {
			*texts = append(*texts, trimmed)
		}
	case "input_image":
		imageURL, refID, err := extractOpenAIResponsesImageURL(value.Get("image_url"))
		if err != nil {
			return err
		}
		if imageURL != "" {
			appendOpenAIResponsesImageReference(images, referenceInputs, imageURL)
		}
		if refID != "" {
			appendOpenAIResponsesImageReference(images, referenceInputs, openAIImagePreuploadRefScheme+refID)
		}
	case "input_file":
		fileURL, refID, err := extractOpenAIResponsesFileInput(value)
		if err != nil {
			return err
		}
		fileName, err := extractOpenAIResponsesInputFileName(value)
		if err != nil {
			return err
		}
		if fileURL != "" {
			*referenceInputs = append(*referenceInputs, openAIReferenceInput{FieldName: "file", Value: fileURL, FileName: fileName})
		}
		if refID != "" {
			*referenceInputs = append(*referenceInputs, openAIReferenceInput{FieldName: "file", RefID: refID, FileName: fileName})
		}
	case "image_generation_call":
		if result := strings.TrimSpace(value.Get("result").String()); result != "" {
			appendOpenAIResponsesImageReference(images, referenceInputs, result)
		}
	}
	return nil
}

func extractOpenAIResponsesImageURL(value gjson.Result) (string, string, error) {
	if !value.Exists() {
		return "", "", fmt.Errorf("input_image image_url must be a string or object with url")
	}
	if value.Type == gjson.String {
		trimmed := strings.TrimSpace(value.String())
		if trimmed == "" {
			return "", "", fmt.Errorf("input_image image_url must not be empty")
		}
		if refID, ok := parseOpenAIImagePreuploadRefFromString(trimmed); ok {
			return "", refID, nil
		}
		return trimmed, "", nil
	}
	if !value.IsObject() {
		return "", "", fmt.Errorf("input_image image_url must be a string or object with url")
	}
	if fileID := value.Get("file_id"); fileID.Exists() {
		if fileID.Type != gjson.String {
			return "", "", fmt.Errorf("input_image file_id must be a string")
		}
		refID, err := parseOpenAIImagePreuploadRefFromFileID(fileID.String())
		if err != nil {
			return "", "", fmt.Errorf("input_image file_id is not supported: %w", err)
		}
		return "", refID, nil
	}
	url := value.Get("url")
	if !url.Exists() {
		return "", "", fmt.Errorf("input_image image_url must be a string or object with url")
	}
	if url.Type != gjson.String {
		return "", "", fmt.Errorf("input_image image_url must be a string or object with url")
	}
	trimmed := strings.TrimSpace(url.String())
	if trimmed == "" {
		return "", "", fmt.Errorf("input_image image_url.url must not be empty")
	}
	if refID, ok := parseOpenAIImagePreuploadRefFromString(trimmed); ok {
		return "", refID, nil
	}
	return trimmed, "", nil
}

func extractOpenAIResponsesInputFileName(value gjson.Result) (string, error) {
	filename := value.Get("filename")
	if !filename.Exists() {
		return "", nil
	}
	if filename.Type != gjson.String {
		return "", fmt.Errorf("input_file filename must be a string")
	}
	return strings.TrimSpace(filename.String()), nil
}

func extractOpenAIResponsesFileInput(value gjson.Result) (string, string, error) {
	// Support: {"type":"input_file","file_data":"data:text/plain;base64,..."}
	if fileData := value.Get("file_data"); fileData.Exists() && fileData.Type == gjson.String {
		trimmed := strings.TrimSpace(fileData.String())
		if trimmed != "" {
			return trimmed, "", nil
		}
	}
	// Support: {"type":"input_file","file_id":"sub2api-image-ref://imgref_xxx"} or {"type":"input_file","file_id":"imgref_xxx"}
	if fileID := value.Get("file_id"); fileID.Exists() && fileID.Type == gjson.String {
		trimmed := strings.TrimSpace(fileID.String())
		if refID, ok := parseOpenAIImagePreuploadRefFromString(trimmed); ok {
			return "", refID, nil
		}
		refID, err := parseOpenAIImagePreuploadRefFromFileID(trimmed)
		if err != nil {
			return "", "", fmt.Errorf("input_file file_id is not supported: %w", err)
		}
		return "", refID, nil
	}
	// Support: {"type":"input_file","file_url":"https://..."}
	if fileURL := value.Get("file_url"); fileURL.Exists() && fileURL.Type == gjson.String {
		trimmed := strings.TrimSpace(fileURL.String())
		if trimmed != "" {
			return trimmed, "", nil
		}
	}
	return "", "", nil
}
