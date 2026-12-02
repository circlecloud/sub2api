package apicompat

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

// ResponsesRequestRequiresNativeResponsesUpstream reports whether a Responses
// request depends on semantics that cannot be faithfully served through the
// API-key chat-completions upstream compatibility path.
func ResponsesRequestRequiresNativeResponsesUpstream(req *ResponsesRequest) bool {
	return len(ResponsesRequestNativeResponsesReasons(req)) > 0
}

// ResponsesRequestNativeResponsesReasonsFromBody performs the same native
// semantics detection directly against raw request JSON so callers can decide
// account capability before choosing an upstream account.
func ResponsesRequestNativeResponsesReasonsFromBody(body []byte) []string {
	if len(body) == 0 {
		return nil
	}

	reasons := make([]string, 0, 6)
	if previousResponseID := strings.TrimSpace(gjson.GetBytes(body, "previous_response_id").String()); previousResponseID != "" {
		reasons = append(reasons, "previous_response_id")
	}
	if store := gjson.GetBytes(body, "store"); store.Exists() && store.Type == gjson.True {
		reasons = append(reasons, "store")
	}
	if include := gjson.GetBytes(body, "include"); include.Exists() && include.IsArray() && len(include.Array()) > 0 {
		reasons = append(reasons, "include")
	}
	if reasoningSummary := strings.TrimSpace(gjson.GetBytes(body, "reasoning.summary").String()); reasoningSummary != "" {
		reasons = append(reasons, "reasoning.summary")
	}
	if tools := gjson.GetBytes(body, "tools"); tools.Exists() && tools.IsArray() {
		for _, tool := range tools.Array() {
			if strings.TrimSpace(tool.Get("type").String()) != "function" {
				reasons = append(reasons, "tools")
				break
			}
		}
	}
	if input := strings.TrimSpace(gjson.GetBytes(body, "input").Raw); input != "" && input != "null" && responsesInputRequiresNativeResponses(json.RawMessage(input)) {
		reasons = append(reasons, "input")
	}
	return reasons
}

// ResponsesRequestChatUpstreamUnsupportedMessage formats the stable client error
// for requests that require native Responses semantics.
func ResponsesRequestChatUpstreamUnsupportedMessage(reasons []string) string {
	if len(reasons) == 0 {
		return ""
	}
	return fmt.Sprintf(
		"chat_completions upstream compatibility mode only supports stateless /v1/responses requests; unsupported features: %s",
		strings.Join(reasons, ", "),
	)
}

// NormalizeResponsesRequestForChatCompletionsCompat removes Responses/Codex-native
// decorations that chat-completions compatibility mode can safely discard while
// preserving every tool type supported by the Responses↔Chat fallback bridge.
func NormalizeResponsesRequestForChatCompletionsCompat(req *ResponsesRequest) {
	normalizeResponsesRequestForStatelessChatCompat(req, false, func(tool ResponsesTool) bool {
		switch strings.TrimSpace(tool.Type) {
		case "function", "custom", "tool_search", "namespace":
			return true
		default:
			return false
		}
	})
}

// NormalizeResponsesRequestForKiroCompat removes Responses/Codex-native request
// decorations that do not have a Kiro protocol equivalent while preserving the
// portable chat/tool semantics that ResponsesToAnthropicRequest can convert.
func NormalizeResponsesRequestForKiroCompat(req *ResponsesRequest) {
	normalizeResponsesRequestForStatelessChatCompat(req, true, func(tool ResponsesTool) bool {
		return strings.TrimSpace(tool.Type) == "function"
	})
}

func normalizeResponsesRequestForStatelessChatCompat(req *ResponsesRequest, dropNativeInput bool, keepTool func(ResponsesTool) bool) {
	if req == nil {
		return
	}
	req.Include = nil
	if req.Reasoning != nil {
		req.Reasoning.Summary = ""
		if strings.TrimSpace(req.Reasoning.Effort) == "" {
			req.Reasoning = nil
		}
	}
	if len(req.Tools) > 0 {
		filtered := req.Tools[:0]
		for _, tool := range req.Tools {
			if keepTool != nil && keepTool(tool) {
				filtered = append(filtered, tool)
			}
		}
		req.Tools = filtered
	}
	if dropNativeInput {
		req.Input = normalizeResponsesInputForKiroCompat(req.Input)
	}
}

// ResponsesRequestInputOnlyKiroCompatSoftNativeItemsFromBody reports whether the
// raw Responses input only uses native item types that Kiro compat can safely
// drop before converting to Anthropic/Kiro. It intentionally does not relax the
// global native Responses detector; callers use it only for the Kiro-only bypass.
func ResponsesRequestInputOnlyKiroCompatSoftNativeItemsFromBody(body []byte) bool {
	if len(body) == 0 {
		return true
	}
	input := strings.TrimSpace(gjson.GetBytes(body, "input").Raw)
	if input == "" || input == "null" {
		return true
	}
	return responsesInputOnlyKiroCompatSoftNativeItems(json.RawMessage(input))
}

// ResponsesRequestInputOnlyChatCompletionsCompatItemsFromBody reports whether
// every native-looking input item can either be converted by the Responses↔Chat
// bridge or safely discarded as a Responses-only decoration.
func ResponsesRequestInputOnlyChatCompletionsCompatItemsFromBody(body []byte) bool {
	if len(body) == 0 {
		return true
	}
	input := strings.TrimSpace(gjson.GetBytes(body, "input").Raw)
	if input == "" || input == "null" {
		return true
	}
	return responsesInputOnlyChatCompletionsCompatItems(json.RawMessage(input))
}

func normalizeResponsesInputForKiroCompat(inputRaw json.RawMessage) json.RawMessage {
	if len(inputRaw) == 0 {
		return inputRaw
	}
	var inputStr string
	if err := json.Unmarshal(inputRaw, &inputStr); err == nil {
		return inputRaw
	}
	// Keep each surviving item's original JSON: re-marshaling ResponsesInputItem
	// would flatten an array-form function_call_output.output into a string.
	var rawItems []json.RawMessage
	if err := json.Unmarshal(inputRaw, &rawItems); err != nil {
		return inputRaw
	}
	filtered := make([]json.RawMessage, 0, len(rawItems))
	for _, raw := range rawItems {
		var item ResponsesInputItem
		if err := json.Unmarshal(raw, &item); err != nil {
			return inputRaw
		}
		if responsesInputItemIsKiroCompatDroppableNativeDecoration(item) {
			continue
		}
		filtered = append(filtered, raw)
	}
	if len(filtered) == len(rawItems) {
		return inputRaw
	}
	out, err := json.Marshal(filtered)
	if err != nil {
		return inputRaw
	}
	return out
}

func responsesInputOnlyKiroCompatSoftNativeItems(inputRaw json.RawMessage) bool {
	if len(inputRaw) == 0 {
		return true
	}
	var inputStr string
	if err := json.Unmarshal(inputRaw, &inputStr); err == nil {
		return true
	}
	var items []ResponsesInputItem
	if err := json.Unmarshal(inputRaw, &items); err != nil {
		return false
	}
	for _, item := range items {
		if responsesInputItemIsKiroCompatDroppableNativeDecoration(item) {
			continue
		}
		if responsesInputItemRequiresNativeResponses(item) {
			return false
		}
	}
	return true
}

func responsesInputOnlyChatCompletionsCompatItems(inputRaw json.RawMessage) bool {
	if len(inputRaw) == 0 {
		return true
	}
	var inputStr string
	if err := json.Unmarshal(inputRaw, &inputStr); err == nil {
		return true
	}
	var items []ResponsesInputItem
	if err := json.Unmarshal(inputRaw, &items); err != nil {
		return false
	}
	for _, item := range items {
		if responsesInputItemIsKiroCompatDroppableNativeDecoration(item) {
			continue
		}
		switch strings.TrimSpace(item.Type) {
		case "additional_tools", "custom_tool_call", "custom_tool_call_output", "tool_search_call", "tool_search_output":
			continue
		}
		if responsesInputItemRequiresNativeResponses(item) {
			return false
		}
	}
	return true
}

func responsesInputItemIsKiroCompatDroppableNativeDecoration(item ResponsesInputItem) bool {
	switch strings.TrimSpace(item.Type) {
	case "reasoning", "web_search_call", "image_generation_call":
		return true
	default:
		return false
	}
}

// ResponsesRequestNativeResponsesReasons returns the request features that
// require a native Responses-capable upstream.
func ResponsesRequestNativeResponsesReasons(req *ResponsesRequest) []string {
	if req == nil {
		return nil
	}

	reasons := make([]string, 0, 6)
	if strings.TrimSpace(req.PreviousResponseID) != "" {
		reasons = append(reasons, "previous_response_id")
	}
	if req.Store != nil && *req.Store {
		reasons = append(reasons, "store")
	}
	if len(req.Include) > 0 {
		reasons = append(reasons, "include")
	}
	if req.Reasoning != nil && strings.TrimSpace(req.Reasoning.Summary) != "" {
		reasons = append(reasons, "reasoning.summary")
	}
	if responsesToolsRequireNativeResponses(req.Tools) {
		reasons = append(reasons, "tools")
	}
	if responsesInputRequiresNativeResponses(req.Input) {
		reasons = append(reasons, "input")
	}
	return reasons
}

func responsesToolsRequireNativeResponses(tools []ResponsesTool) bool {
	for _, tool := range tools {
		if strings.TrimSpace(tool.Type) != "function" {
			return true
		}
	}
	return false
}

func responsesInputRequiresNativeResponses(inputRaw json.RawMessage) bool {
	if len(inputRaw) == 0 {
		return false
	}

	var inputStr string
	if err := json.Unmarshal(inputRaw, &inputStr); err == nil {
		return false
	}

	var items []ResponsesInputItem
	if err := json.Unmarshal(inputRaw, &items); err != nil {
		return false
	}
	for _, item := range items {
		if responsesInputItemRequiresNativeResponses(item) {
			return true
		}
	}
	return false
}

func responsesInputItemRequiresNativeResponses(item ResponsesInputItem) bool {
	switch strings.TrimSpace(item.Type) {
	case "", "message":
		return responsesContentRequiresNativeResponses(item.Content)
	case "function_call", "function_call_output":
		return false
	default:
		return true
	}
}

func responsesContentRequiresNativeResponses(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}

	var contentStr string
	if err := json.Unmarshal(raw, &contentStr); err == nil {
		return false
	}

	var parts []ResponsesContentPart
	if err := json.Unmarshal(raw, &parts); err != nil {
		return false
	}
	for _, part := range parts {
		switch strings.TrimSpace(part.Type) {
		case "input_text", "output_text", "text", "input_image":
			continue
		default:
			return true
		}
	}
	return false
}
