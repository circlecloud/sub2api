package kiro

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

type AnthropicRequest struct {
	Model         string             `json:"model"`
	OriginalModel string             `json:"-"`
	System        json.RawMessage    `json:"system,omitempty"`
	Messages      []AnthropicMessage `json:"messages"`
	MaxTokens     int                `json:"max_tokens,omitempty"`
	Temperature   *float64           `json:"temperature,omitempty"`
	TopP          *float64           `json:"top_p,omitempty"`
	Tools         []AnthropicTool    `json:"tools,omitempty"`

	// Reasoning controls. RequestedEffort picks the effective effort.
	Thinking        *AnthropicThinking     `json:"thinking,omitempty"`
	OutputConfig    *AnthropicEffortConfig `json:"output_config,omitempty"`
	Reasoning       *AnthropicEffortConfig `json:"reasoning,omitempty"`
	ReasoningEffort string                 `json:"reasoning_effort,omitempty"`
}

type AnthropicMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type AnthropicContentBlock struct {
	Type      string                `json:"type"`
	Text      string                `json:"text,omitempty"`
	ID        string                `json:"id,omitempty"`
	Name      string                `json:"name,omitempty"`
	Input     json.RawMessage       `json:"input,omitempty"`
	ToolUseID string                `json:"tool_use_id,omitempty"`
	Content   json.RawMessage       `json:"content,omitempty"`
	Source    *AnthropicImageSource `json:"source,omitempty"`
	IsError   bool                  `json:"is_error,omitempty"`
	Thinking  string                `json:"thinking,omitempty"`
	Signature string                `json:"signature,omitempty"`
	Data      string                `json:"data,omitempty"`
}

type AnthropicImageSource struct {
	Type      string `json:"type,omitempty"`
	MediaType string `json:"media_type,omitempty"`
	Data      string `json:"data,omitempty"`
}

type AnthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

// TranslateOptions controls how images are forwarded to Kiro. Kiro tool results
// carry text only, so images nested in a tool_result are always moved out of it.
//
// The zero value keeps user-sent images and current-turn tool result images on
// their messages and replaces each history tool result image with
// kiroOmittedToolResultImageText. No image is resized.
type TranslateOptions struct {
	// KeepHistoryImages also keeps history tool result images on the user
	// message that carries the tool result.
	KeepHistoryImages bool
	// DownscaleManyImages proportionally downscales images whose width or
	// height exceeds kiroMaxImageDimension when the payload carries more than
	// kiroManyImagesThreshold images. It only applies with KeepHistoryImages.
	DownscaleManyImages bool
}

// kiroOmittedToolResultImageText replaces one history tool result image.
const kiroOmittedToolResultImageText = "[Image omitted from tool result]"

// kiroManyImagesThreshold is the image count above which Kiro enforces
// kiroMaxImageDimension ("many-image requests").
const kiroManyImagesThreshold = 20

// TranslateAnthropicRequest translates with default options.
func TranslateAnthropicRequest(req AnthropicRequest, mappedModel string) (*KiroPayload, error) {
	return TranslateAnthropicRequestWithOptions(req, mappedModel, TranslateOptions{})
}

// TranslateAnthropicRequestWithOptions translates an Anthropic request using opts.
func TranslateAnthropicRequestWithOptions(req AnthropicRequest, mappedModel string, opts TranslateOptions) (*KiroPayload, error) {
	if mappedModel == "" {
		mappedModel = req.Model
	}

	systemPrompt, err := extractAnthropicSystem(req.System)
	if err != nil {
		return nil, err
	}

	history := make([]KiroHistoryMessage, 0, len(req.Messages))
	var current *KiroUserInputMessage
	lastUserIndex := -1
	for i, msg := range req.Messages {
		if strings.ToLower(strings.TrimSpace(msg.Role)) == "user" {
			lastUserIndex = i
		}
	}

	for i, msg := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		if role == "system" {
			text, err := textFromAnthropicContent(msg.Content)
			if err != nil {
				return nil, fmt.Errorf("parse system message: %w", err)
			}
			if text != "" {
				systemPrompt = joinNonEmpty(systemPrompt, text, "\n")
			}
			continue
		}

		switch role {
		case "user":
			content, images, toolResults, err := extractAnthropicUserContent(msg.Content, i == lastUserIndex || opts.KeepHistoryImages)
			if err != nil {
				return nil, fmt.Errorf("parse user message %d: %w", i, err)
			}
			userMsg := KiroUserInputMessage{
				Content: content,
				ModelID: mappedModel,
				Origin:  DefaultEndpoints()[0].Origin,
				Images:  images,
			}
			if len(toolResults) > 0 {
				userMsg.UserInputMessageContext = &UserInputMessageContext{ToolResults: toolResults}
			}

			if i == lastUserIndex {
				current = &userMsg
			} else {
				history = append(history, KiroHistoryMessage{UserInputMessage: &userMsg})
			}
		case "assistant":
			content, reasoning, toolUses, err := extractAnthropicAssistantContent(msg.Content)
			if err != nil {
				return nil, fmt.Errorf("parse assistant message %d: %w", i, err)
			}
			history = append(history, KiroHistoryMessage{AssistantResponseMessage: &KiroAssistantResponseMessage{
				Content:          content,
				ReasoningContent: reasoning,
				ToolUses:         toolUses,
			}})
		default:
			return nil, fmt.Errorf("unsupported anthropic role %q", msg.Role)
		}
	}

	if current == nil {
		return nil, fmt.Errorf("anthropic request must include a user message")
	}

	if systemPrompt != "" {
		current.Content = systemPrompt + "\n\n" + current.Content
	}
	tools, err := convertAnthropicTools(req.Tools)
	if err != nil {
		return nil, err
	}
	if len(tools) > 0 {
		if current.UserInputMessageContext == nil {
			current.UserInputMessageContext = &UserInputMessageContext{}
		}
		current.UserInputMessageContext.Tools = tools
	}
	history = mergeAdjacentKiroHistory(history)
	history = cleanKiroToolPairing(history, current)
	if opts.KeepHistoryImages && opts.DownscaleManyImages {
		downscaleManyKiroImages(history, current)
	}

	payload := &KiroPayload{}
	payload.ConversationState.ChatTriggerType = "MANUAL"
	payload.ConversationState.ConversationID = stableKiroConversationID(req, mappedModel)
	payload.ConversationState.CurrentMessage.UserInputMessage = *current
	if len(history) > 0 {
		payload.ConversationState.History = history
	}
	if req.MaxTokens > 0 || req.Temperature != nil || req.TopP != nil {
		payload.InferenceConfig = &InferenceConfig{MaxTokens: req.MaxTokens}
		if req.Temperature != nil {
			payload.InferenceConfig.Temperature = *req.Temperature
		}
		if req.TopP != nil {
			payload.InferenceConfig.TopP = *req.TopP
		}
	}
	payload.AdditionalModelRequestFields = BuildEffortFields(req.RequestedEffort())

	return payload, nil
}

func mergeAdjacentKiroHistory(history []KiroHistoryMessage) []KiroHistoryMessage {
	if len(history) < 2 {
		return history
	}
	merged := make([]KiroHistoryMessage, 0, len(history))
	for _, item := range history {
		if len(merged) == 0 {
			merged = append(merged, item)
			continue
		}
		last := &merged[len(merged)-1]
		if last.UserInputMessage != nil && item.UserInputMessage != nil {
			mergeKiroUserInputMessage(last.UserInputMessage, item.UserInputMessage)
			continue
		}
		if last.AssistantResponseMessage != nil && item.AssistantResponseMessage != nil {
			mergeKiroAssistantResponseMessage(last.AssistantResponseMessage, item.AssistantResponseMessage)
			continue
		}
		merged = append(merged, item)
	}
	return merged
}

func mergeKiroUserInputMessage(dst, src *KiroUserInputMessage) {
	if dst == nil || src == nil {
		return
	}
	dst.Content = joinNonEmpty(dst.Content, src.Content, "\n\n")
	dst.Images = append(dst.Images, src.Images...)
	if src.UserInputMessageContext == nil {
		return
	}
	if dst.UserInputMessageContext == nil {
		dst.UserInputMessageContext = &UserInputMessageContext{}
	}
	dst.UserInputMessageContext.Tools = append(dst.UserInputMessageContext.Tools, src.UserInputMessageContext.Tools...)
	dst.UserInputMessageContext.ToolResults = append(dst.UserInputMessageContext.ToolResults, src.UserInputMessageContext.ToolResults...)
}

func mergeKiroAssistantResponseMessage(dst, src *KiroAssistantResponseMessage) {
	if dst == nil || src == nil {
		return
	}
	dst.Content = joinNonEmpty(dst.Content, src.Content, "\n\n")
	dst.ReasoningContent = mergeKiroReasoningContent(dst.ReasoningContent, src.ReasoningContent)
	dst.ToolUses = append(dst.ToolUses, src.ToolUses...)
}

// mergeKiroReasoningContent joins reasoning of two merged assistant turns,
// keeping the last non-empty signature and the first redacted payload.
func mergeKiroReasoningContent(dst, src *KiroReasoningContent) *KiroReasoningContent {
	if src == nil {
		return dst
	}
	if dst == nil {
		return src
	}
	if src.ReasoningText != nil {
		if dst.ReasoningText == nil {
			dst.ReasoningText = src.ReasoningText
		} else {
			dst.ReasoningText.Text = joinNonEmpty(dst.ReasoningText.Text, src.ReasoningText.Text, "\n")
			if src.ReasoningText.Signature != "" {
				dst.ReasoningText.Signature = src.ReasoningText.Signature
			}
		}
	}
	if dst.RedactedContent == "" {
		dst.RedactedContent = src.RedactedContent
	}
	return dst
}

func cleanKiroToolPairing(history []KiroHistoryMessage, current *KiroUserInputMessage) []KiroHistoryMessage {
	toolUseIDs := map[string]bool{}
	for _, item := range history {
		if item.AssistantResponseMessage == nil {
			continue
		}
		for _, toolUse := range item.AssistantResponseMessage.ToolUses {
			if toolUse.ToolUseID != "" {
				toolUseIDs[toolUse.ToolUseID] = true
			}
		}
	}

	matchedToolUseIDs := map[string]bool{}
	for _, item := range history {
		collectMatchedKiroToolResults(item.UserInputMessage, toolUseIDs, matchedToolUseIDs)
	}
	collectMatchedKiroToolResults(current, toolUseIDs, matchedToolUseIDs)

	cleaned := make([]KiroHistoryMessage, 0, len(history))
	for _, item := range history {
		if item.UserInputMessage != nil {
			user := *item.UserInputMessage
			filterKiroToolResults(&user, matchedToolUseIDs)
			if kiroUserInputMessageIsEmpty(&user) {
				continue
			}
			cleaned = append(cleaned, KiroHistoryMessage{UserInputMessage: &user})
			continue
		}
		if item.AssistantResponseMessage != nil {
			assistant := *item.AssistantResponseMessage
			assistant.ToolUses = filterKiroToolUses(assistant.ToolUses, matchedToolUseIDs)
			if strings.TrimSpace(assistant.Content) == "" && len(assistant.ToolUses) == 0 {
				continue
			}
			cleaned = append(cleaned, KiroHistoryMessage{AssistantResponseMessage: &assistant})
		}
	}
	filterKiroToolResults(current, matchedToolUseIDs)
	return cleaned
}

func collectMatchedKiroToolResults(user *KiroUserInputMessage, toolUseIDs map[string]bool, matched map[string]bool) {
	if user == nil || user.UserInputMessageContext == nil {
		return
	}
	for _, result := range user.UserInputMessageContext.ToolResults {
		if toolUseIDs[result.ToolUseID] {
			matched[result.ToolUseID] = true
		}
	}
}

func filterKiroToolResults(user *KiroUserInputMessage, matchedToolUseIDs map[string]bool) {
	if user == nil || user.UserInputMessageContext == nil || len(user.UserInputMessageContext.ToolResults) == 0 {
		return
	}
	filtered := user.UserInputMessageContext.ToolResults[:0]
	for _, result := range user.UserInputMessageContext.ToolResults {
		if matchedToolUseIDs[result.ToolUseID] {
			filtered = append(filtered, result)
		}
	}
	user.UserInputMessageContext.ToolResults = filtered
	if len(user.UserInputMessageContext.Tools) == 0 && len(user.UserInputMessageContext.ToolResults) == 0 {
		user.UserInputMessageContext = nil
	}
}

func filterKiroToolUses(toolUses []KiroToolUse, matchedToolUseIDs map[string]bool) []KiroToolUse {
	if len(toolUses) == 0 {
		return nil
	}
	filtered := toolUses[:0]
	for _, toolUse := range toolUses {
		if matchedToolUseIDs[toolUse.ToolUseID] {
			filtered = append(filtered, toolUse)
		}
	}
	return filtered
}

func kiroUserInputMessageIsEmpty(user *KiroUserInputMessage) bool {
	if user == nil {
		return true
	}
	return strings.TrimSpace(user.Content) == "" && len(user.Images) == 0 && user.UserInputMessageContext == nil
}

func stableKiroConversationID(req AnthropicRequest, mappedModel string) string {
	anchor := struct {
		Model    string             `json:"model"`
		System   json.RawMessage    `json:"system,omitempty"`
		Messages []AnthropicMessage `json:"messages"`
		Tools    []AnthropicTool    `json:"tools,omitempty"`
	}{
		Model:    mappedModel,
		System:   req.System,
		Messages: req.Messages,
		Tools:    req.Tools,
	}
	data, err := json.Marshal(anchor)
	if err != nil {
		return uuid.NewString()
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, data).String()
}

func extractAnthropicSystem(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	return textFromAnthropicContent(raw)
}

func textFromAnthropicContent(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, nil
	}
	blocks, err := decodeAnthropicBlocks(raw)
	if err != nil {
		return "", err
	}
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.Type == "text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, ""), nil
}

// extractAnthropicUserContent returns the text, images and tool results of a
// user message. Images nested in a tool_result join the message images when
// keepToolResultImages is set; otherwise each one becomes a
// kiroOmittedToolResultImageText line appended to the text.
func extractAnthropicUserContent(raw json.RawMessage, keepToolResultImages bool) (string, []KiroImage, []KiroToolResult, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil, nil, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, nil, nil, nil
	}

	blocks, err := decodeAnthropicBlocks(raw)
	if err != nil {
		return "", nil, nil, err
	}
	var text strings.Builder
	images := make([]KiroImage, 0)
	toolResults := make([]KiroToolResult, 0)
	omitted := make([]string, 0)
	for _, block := range blocks {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "image":
			if image, ok := kiroImageFromSource(block.Source); ok {
				images = append(images, image)
			}
		case "tool_result":
			resultText, resultImages, err := extractToolResultContent(block.Content)
			if err != nil {
				return "", nil, nil, err
			}
			status := "success"
			if block.IsError {
				status = "error"
			}
			toolResults = append(toolResults, KiroToolResult{
				ToolUseID: block.ToolUseID,
				// Kiro rejects a tool result without a content entry, even an empty one.
				Content: []KiroResultContent{{Text: resultText}},
				Status:  status,
			})
			for _, image := range resultImages {
				if keepToolResultImages {
					images = append(images, image)
				} else {
					omitted = append(omitted, kiroOmittedToolResultImageText)
				}
			}
		}
	}
	return joinNonEmpty(text.String(), strings.Join(omitted, "\n"), "\n"), images, toolResults, nil
}

// kiroImageFromSource maps an Anthropic image source onto a Kiro image. The
// bytes are forwarded unchanged.
func kiroImageFromSource(source *AnthropicImageSource) (KiroImage, bool) {
	if source == nil || source.Data == "" {
		return KiroImage{}, false
	}
	return KiroImage{Format: kiroImageFormat(source.MediaType), Source: KiroImageSource{Bytes: source.Data}}, true
}

// kiroImageFormat normalizes a media type into one of Kiro's accepted formats.
// Unknown or empty types fall back to png instead of dropping the image.
func kiroImageFormat(mediaType string) string {
	switch strings.TrimPrefix(strings.ToLower(strings.TrimSpace(mediaType)), "image/") {
	case "jpeg", "jpg":
		return "jpeg"
	case "gif":
		return "gif"
	case "webp":
		return "webp"
	default:
		return "png"
	}
}

// downscaleManyKiroImages limits every image to kiroMaxImageDimension when the
// final payload carries more than kiroManyImagesThreshold images. It runs after
// history merging and tool pairing cleanup so the count matches what Kiro sees.
func downscaleManyKiroImages(history []KiroHistoryMessage, current *KiroUserInputMessage) {
	users := make([]*KiroUserInputMessage, 0, len(history)+1)
	for _, item := range history {
		if item.UserInputMessage != nil {
			users = append(users, item.UserInputMessage)
		}
	}
	if current != nil {
		users = append(users, current)
	}
	total := 0
	for _, user := range users {
		total += len(user.Images)
	}
	if total <= kiroManyImagesThreshold {
		return
	}
	for _, user := range users {
		for i := range user.Images {
			image := &user.Images[i]
			image.Format, image.Source.Bytes = limitKiroImageDimensions(image.Format, image.Source.Bytes)
		}
	}
}

// extractAnthropicAssistantContent returns the visible text, the thinking to
// replay as reasoning_content, and tool uses. Multiple thinking blocks are
// joined with newlines and the last non-empty signature wins, because the
// signature covers the turn's thinking as a whole.
func extractAnthropicAssistantContent(raw json.RawMessage) (string, *KiroReasoningContent, []KiroToolUse, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil, nil, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, nil, nil, nil
	}

	blocks, err := decodeAnthropicBlocks(raw)
	if err != nil {
		return "", nil, nil, err
	}
	var text strings.Builder
	thinkingTexts := make([]string, 0)
	signature := ""
	redacted := ""
	toolUses := make([]KiroToolUse, 0)
	for _, block := range blocks {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "thinking":
			if block.Thinking != "" {
				thinkingTexts = append(thinkingTexts, block.Thinking)
			}
			if block.Signature != "" {
				signature = block.Signature
			}
		case "redacted_thinking":
			if block.Data != "" && redacted == "" {
				redacted = block.Data
			}
		case "tool_use":
			input, err := rawObjectToMap(block.Input)
			if err != nil {
				return "", nil, nil, err
			}
			toolUses = append(toolUses, KiroToolUse{ToolUseID: block.ID, Name: block.Name, Input: input})
		}
	}
	var reasoning *KiroReasoningContent
	if len(thinkingTexts) > 0 || redacted != "" {
		reasoning = &KiroReasoningContent{RedactedContent: redacted}
		if len(thinkingTexts) > 0 {
			reasoning.ReasoningText = &KiroReasoningText{Text: strings.Join(thinkingTexts, "\n"), Signature: signature}
		}
	}
	return text.String(), reasoning, toolUses, nil
}

func decodeAnthropicBlocks(raw json.RawMessage) ([]AnthropicContentBlock, error) {
	var blocks []AnthropicContentBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, err
	}
	return blocks, nil
}

// extractToolResultContent returns the text and images of tool_result.content,
// which is a string or an array of text/image blocks. Array texts are joined
// with newlines.
func extractToolResultContent(raw json.RawMessage) (string, []KiroImage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, nil, nil
	}
	blocks, err := decodeAnthropicBlocks(raw)
	if err == nil {
		parts := make([]string, 0, len(blocks))
		var images []KiroImage
		for _, block := range blocks {
			switch block.Type {
			case "text":
				if block.Text != "" {
					parts = append(parts, block.Text)
				}
			case "image":
				if image, ok := kiroImageFromSource(block.Source); ok {
					images = append(images, image)
				}
			}
		}
		return strings.Join(parts, "\n"), images, nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return "", nil, err
	}
	return compact.String(), nil, nil
}

func convertAnthropicTools(tools []AnthropicTool) ([]KiroToolWrapper, error) {
	if len(tools) == 0 {
		return nil, nil
	}
	result := make([]KiroToolWrapper, 0, len(tools))
	for _, tool := range tools {
		schema, err := rawToAny(tool.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("parse tool %q input schema: %w", tool.Name, err)
		}
		result = append(result, KiroToolWrapper{ToolSpecification: KiroToolSpecification{
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: InputSchema{JSON: schema},
		}})
	}
	return result, nil
}

func rawObjectToMap(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, nil
	}
	var input map[string]any
	if err := json.Unmarshal(raw, &input); err == nil {
		if input == nil {
			input = map[string]any{}
		}
		return input, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil && s != "" {
		if err := json.Unmarshal([]byte(s), &input); err != nil {
			return nil, err
		}
		if input == nil {
			input = map[string]any{}
		}
		return input, nil
	}
	return nil, fmt.Errorf("expected JSON object")
}

func rawToAny(raw json.RawMessage) (any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	return v, nil
}

func joinNonEmpty(a, b, sep string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + sep + b
}

// FoldToolResultTrailingImages moves image blocks that follow a tool_result in
// a text-free user message into that tool_result's content, so they follow
// the tool result image rules. It is meant for requests converted from the
// OpenAI-compatible endpoints only.
//
// Those clients cannot place images in a tool output and send them as a
// separate image-only user message right after it; the Responses to Anthropic
// conversion merges that message into the user message carrying the
// tool_result. A message qualifies only when it has no non-blank text block,
// and only images after a tool_result move (into the closest preceding one).
// Messages with user text, and images before the first tool_result, keep their
// images as user images.
func FoldToolResultTrailingImages(req *AnthropicRequest) {
	if req == nil {
		return
	}
	for i := range req.Messages {
		msg := &req.Messages[i]
		if strings.ToLower(strings.TrimSpace(msg.Role)) != "user" {
			continue
		}
		var blocks []AnthropicContentBlock
		if err := json.Unmarshal(msg.Content, &blocks); err != nil {
			continue
		}
		if folded, ok := foldTrailingToolResultImages(blocks); ok {
			if content, err := json.Marshal(folded); err == nil {
				msg.Content = content
			}
		}
	}
}

func foldTrailingToolResultImages(blocks []AnthropicContentBlock) ([]AnthropicContentBlock, bool) {
	for _, block := range blocks {
		if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
			return nil, false
		}
	}
	out := make([]AnthropicContentBlock, 0, len(blocks))
	trailing := map[int][]AnthropicContentBlock{}
	lastResult := -1
	for _, block := range blocks {
		switch {
		case block.Type == "tool_result":
			out = append(out, block)
			lastResult = len(out) - 1
		case block.Type == "image" && lastResult >= 0:
			trailing[lastResult] = append(trailing[lastResult], block)
		default:
			out = append(out, block)
		}
	}
	if len(trailing) == 0 {
		return nil, false
	}
	for index, images := range trailing {
		content, err := toolResultContentWithImages(out[index].Content, images)
		if err != nil {
			return nil, false
		}
		out[index].Content = content
	}
	return out, true
}

// toolResultContentWithImages appends images to a tool_result content that is
// a string or a block array.
func toolResultContentWithImages(raw json.RawMessage, images []AnthropicContentBlock) (json.RawMessage, error) {
	var blocks []AnthropicContentBlock
	if len(raw) > 0 && string(raw) != "null" {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			if s != "" {
				blocks = append(blocks, AnthropicContentBlock{Type: "text", Text: s})
			}
		} else if err := json.Unmarshal(raw, &blocks); err != nil {
			return nil, err
		}
	}
	blocks = append(blocks, images...)
	return json.Marshal(blocks)
}
