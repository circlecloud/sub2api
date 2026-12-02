package kiro

// KiroPayload is the request body accepted by Kiro assistant streaming APIs.
type KiroPayload struct {
	ConversationState struct {
		ChatTriggerType string               `json:"chatTriggerType"`
		ConversationID  string               `json:"conversationId"`
		CurrentMessage  KiroCurrentMessage   `json:"currentMessage"`
		History         []KiroHistoryMessage `json:"history,omitempty"`
	} `json:"conversationState"`
	ProfileArn      string           `json:"profileArn,omitempty"`
	InferenceConfig *InferenceConfig `json:"inferenceConfig,omitempty"`
	// AdditionalModelRequestFields carries model-specific knobs such as
	// reasoning effort; see BuildEffortFields for the injected shape.
	AdditionalModelRequestFields map[string]any `json:"additionalModelRequestFields,omitempty"`
}

type KiroCurrentMessage struct {
	UserInputMessage KiroUserInputMessage `json:"userInputMessage"`
}

type KiroUserInputMessage struct {
	Content                 string                   `json:"content"`
	ModelID                 string                   `json:"modelId,omitempty"`
	Origin                  string                   `json:"origin"`
	Images                  []KiroImage              `json:"images,omitempty"`
	UserInputMessageContext *UserInputMessageContext `json:"userInputMessageContext,omitempty"`
}

type UserInputMessageContext struct {
	Tools       []KiroToolWrapper `json:"tools,omitempty"`
	ToolResults []KiroToolResult  `json:"toolResults,omitempty"`
}

type KiroToolWrapper struct {
	ToolSpecification KiroToolSpecification `json:"toolSpecification"`
}

type KiroToolSpecification struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	InputSchema InputSchema `json:"inputSchema"`
}

type InputSchema struct {
	JSON any `json:"json"`
}

type KiroToolResult struct {
	ToolUseID string              `json:"toolUseId"`
	Content   []KiroResultContent `json:"content"`
	Status    string              `json:"status"`
}

type KiroResultContent struct {
	Text string `json:"text"`
}

type KiroImage struct {
	Format string          `json:"format"`
	Source KiroImageSource `json:"source"`
}

type KiroImageSource struct {
	Bytes string `json:"bytes"`
}

type KiroHistoryMessage struct {
	UserInputMessage         *KiroUserInputMessage         `json:"userInputMessage,omitempty"`
	AssistantResponseMessage *KiroAssistantResponseMessage `json:"assistantResponseMessage,omitempty"`
}

type KiroAssistantResponseMessage struct {
	Content string `json:"content"`
	// ReasoningContent is snake_case on the wire, unlike the surrounding
	// camelCase fields; Kiro ignores the camelCase spelling.
	ReasoningContent *KiroReasoningContent `json:"reasoning_content,omitempty"`
	ToolUses         []KiroToolUse         `json:"toolUses,omitempty"`
}

// KiroReasoningContent replays a previous assistant turn's thinking. Multiple
// thinking blocks of one turn are joined into a single ReasoningText.
type KiroReasoningContent struct {
	ReasoningText   *KiroReasoningText `json:"reasoningText,omitempty"`
	RedactedContent string             `json:"redactedContent,omitempty"`
}

// KiroReasoningText is the visible thinking text plus its verification
// signature, which must be echoed back verbatim.
type KiroReasoningText struct {
	Text      string `json:"text"`
	Signature string `json:"signature,omitempty"`
}

type KiroToolUse struct {
	ToolUseID string         `json:"toolUseId"`
	Name      string         `json:"name"`
	Input     map[string]any `json:"input"`
}

type InferenceConfig struct {
	MaxTokens   int     `json:"maxTokens,omitempty"`
	Temperature float64 `json:"temperature,omitempty"`
	TopP        float64 `json:"topP,omitempty"`
}
