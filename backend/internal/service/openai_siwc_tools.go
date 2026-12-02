package service

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// adaptSiwcChatTools retains public custom tools and namespace extensions that
// the ordinary function-only compatibility structs cannot represent.
func adaptSiwcChatTools(original, converted []byte) ([]byte, error) {
	var req map[string]any
	if err := decodeOpenAIJSONUseNumber(converted, &req); err != nil {
		return nil, err
	}
	var inbound map[string]any
	if err := decodeOpenAIJSONUseNumber(original, &inbound); err != nil {
		return nil, err
	}
	if tools, ok := inbound["tools"].([]any); ok {
		definitions := make([]any, 0, len(tools))
		for _, raw := range tools {
			tool, ok := raw.(map[string]any)
			if !ok {
				return nil, siwcParameterError("tools", "tool definitions must be objects")
			}
			typ, _ := tool["type"].(string)
			if typ == "function" || typ == "custom" {
				definition, ok := tool[typ].(map[string]any)
				if !ok {
					return nil, siwcParameterError("tools", "Chat tool requires its typed definition")
				}
				copy := make(map[string]any, len(definition)+1)
				for k, v := range definition {
					copy[k] = v
				}
				copy["type"] = typ
				definitions = append(definitions, copy)
			} else {
				definitions = append(definitions, tool)
			}
		}
		if _, legacy := inbound["functions"]; legacy {
			if tools, ok := req["tools"].([]any); ok {
				for _, raw := range tools {
					tool, _ := raw.(map[string]any)
					found := false
					for _, definition := range definitions {
						d, _ := definition.(map[string]any)
						if d["name"] == tool["name"] {
							found = true
							break
						}
					}
					if !found {
						definitions = append(definitions, raw)
					}
				}
			}
		}
		req["tools"] = definitions
	}
	calls := map[string]map[string]any{}
	messages, _ := inbound["messages"].([]any)
	for _, raw := range messages {
		message, _ := raw.(map[string]any)
		tools, _ := message["tool_calls"].([]any)
		for _, rawCall := range tools {
			call, _ := rawCall.(map[string]any)
			id, _ := call["id"].(string)
			if id != "" {
				calls[id] = call
			}
		}
	}
	input, _ := req["input"].([]any)
	for _, raw := range input {
		item, _ := raw.(map[string]any)
		id, _ := item["call_id"].(string)
		call := calls[id]
		if call == nil {
			continue
		}
		typ, _ := call["type"].(string)
		if item["type"] == "function_call" {
			definition, _ := call[typ].(map[string]any)
			if ns, _ := definition["namespace"].(string); ns != "" {
				item["namespace"] = ns
			}
			if typ == "custom" {
				item["type"] = "custom_tool_call"
				item["name"] = definition["name"]
				item["input"] = definition["input"]
				delete(item, "arguments")
			}
		} else if item["type"] == "function_call_output" && typ == "custom" {
			item["type"] = "custom_tool_call_output"
		}
	}
	if choice, ok := inbound["tool_choice"].(map[string]any); ok {
		typ, _ := choice["type"].(string)
		if definition, ok := choice[typ].(map[string]any); ok && (typ == "function" || typ == "custom") {
			copy := map[string]any{"type": typ, "name": definition["name"]}
			if ns, _ := definition["namespace"].(string); ns != "" {
				copy["namespace"] = ns
			}
			req["tool_choice"] = copy
		}
	}
	return json.Marshal(req)
}

func restoreSiwcChatToolCall(call map[string]any, item *apicompat.ResponsesOutput) {
	if item == nil {
		return
	}
	function, _ := call["function"].(map[string]any)
	if item.Type == "custom_tool_call" {
		custom := map[string]any{}
		if name, ok := function["name"]; ok {
			custom["name"] = name
		}
		if input, ok := function["arguments"]; ok {
			custom["input"] = input
		}
		if item.Namespace != "" {
			custom["namespace"] = item.Namespace
		}
		delete(call, "function")
		call["custom"] = custom
		if _, ok := call["type"]; ok {
			call["type"] = "custom"
		}
	} else if item.Namespace != "" && function != nil {
		function["namespace"] = item.Namespace
	}
}

func siwcChatChunkSSE(chunk apicompat.ChatCompletionsChunk, tools map[int]*apicompat.ResponsesOutput) (string, error) {
	body, err := json.Marshal(chunk)
	if err != nil {
		return "", err
	}
	var value map[string]any
	if err = json.Unmarshal(body, &value); err != nil {
		return "", err
	}
	choices, _ := value["choices"].([]any)
	for _, raw := range choices {
		choice, _ := raw.(map[string]any)
		delta, _ := choice["delta"].(map[string]any)
		calls, _ := delta["tool_calls"].([]any)
		for _, raw := range calls {
			call, _ := raw.(map[string]any)
			idx, _ := call["index"].(float64)
			restoreSiwcChatToolCall(call, tools[int(idx)])
		}
	}
	body, err = json.Marshal(value)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("data: %s\n\n", body), nil
}

type siwcMessagesCustomStream struct {
	pending  map[int]apicompat.ResponsesOutput
	inputs   map[int]string
	finished map[int]bool
}

// Lower buffers free text per custom call until its input is complete, then
// presents a JSON input wrapper to the existing Messages stream converter.
func (s *siwcMessagesCustomStream) Lower(event apicompat.ResponsesStreamEvent) ([]apicompat.ResponsesStreamEvent, error) {
	if s.pending == nil {
		s.pending = map[int]apicompat.ResponsesOutput{}
		s.inputs = map[int]string{}
		s.finished = map[int]bool{}
	}
	emit := func(index int) []apicompat.ResponsesStreamEvent {
		if s.finished[index] {
			return nil
		}
		item, ok := s.pending[index]
		if !ok {
			return nil
		}
		s.finished[index] = true
		encoded, _ := json.Marshal(map[string]string{"input": s.inputs[index]})
		item.Type = "function_call"
		item.Arguments = string(encoded)
		item.Input = ""
		return []apicompat.ResponsesStreamEvent{{Type: "response.output_item.added", OutputIndex: index, Item: &item}, {Type: "response.function_call_arguments.done", OutputIndex: index, Arguments: string(encoded)}, {Type: "response.output_item.done", OutputIndex: index, Item: &item}}
	}
	switch event.Type {
	case "response.output_item.added":
		if event.Item != nil && event.Item.Type == "custom_tool_call" {
			s.pending[event.OutputIndex] = *event.Item
			s.inputs[event.OutputIndex] = event.Item.Input
			return nil, nil
		}
	case "response.custom_tool_call_input.delta":
		if _, ok := s.pending[event.OutputIndex]; !ok {
			return nil, siwcStreamProtocolError("custom tool input has no matching call")
		}
		s.inputs[event.OutputIndex] += event.Delta
		return nil, nil
	case "response.custom_tool_call_input.done":
		if _, ok := s.pending[event.OutputIndex]; !ok {
			return nil, siwcStreamProtocolError("custom tool input has no matching call")
		}
		s.inputs[event.OutputIndex] = event.Input
		return emit(event.OutputIndex), nil
	case "response.output_item.done":
		if event.Item != nil && event.Item.Type == "custom_tool_call" {
			s.pending[event.OutputIndex] = *event.Item
			s.inputs[event.OutputIndex] = event.Item.Input
			return emit(event.OutputIndex), nil
		}
	case "response.completed":
		if event.Response != nil {
			for index, item := range event.Response.Output {
				if item.Type == "custom_tool_call" && !s.finished[index] {
					s.pending[index] = item
					s.inputs[index] = item.Input
				}
			}
		}
		var output []apicompat.ResponsesStreamEvent
		indexes := make([]int, 0, len(s.pending))
		for index := range s.pending {
			indexes = append(indexes, index)
		}
		sort.Ints(indexes)
		for _, index := range indexes {
			output = append(output, emit(index)...)
		}
		return append(output, event), nil
	}
	return []apicompat.ResponsesStreamEvent{event}, nil
}

func siwcMessagesEventSSE(converted apicompat.AnthropicStreamEvent, original *apicompat.ResponsesStreamEvent) (string, error) {
	body, err := json.Marshal(converted)
	if err != nil {
		return "", err
	}
	if converted.Type == "content_block_start" && original.Item != nil && (original.Item.Type == "function_call" || original.Item.Type == "custom_tool_call") {
		body, err = sjson.SetBytes(body, "content_block.id", original.Item.CallID)
		if err != nil {
			return "", err
		}
		if original.Item.Namespace != "" {
			body, err = sjson.SetBytes(body, "content_block.namespace", original.Item.Namespace)
			if err != nil {
				return "", err
			}
		}
	}
	return fmt.Sprintf("event: %s\ndata: %s\n\n", converted.Type, body), nil
}

func restoreSiwcMessagesBufferedTools(body []byte, response *apicompat.ResponsesResponse) ([]byte, error) {
	calls := []apicompat.ResponsesOutput{}
	for _, item := range response.Output {
		if item.Type == "function_call" || item.Type == "custom_tool_call" {
			calls = append(calls, item)
		}
	}
	index := 0
	for i, block := range gjson.GetBytes(body, "content").Array() {
		if block.Get("type").String() != "tool_use" || index >= len(calls) {
			continue
		}
		item := calls[index]
		index++
		var err error
		body, err = sjson.SetBytes(body, fmt.Sprintf("content.%d.id", i), item.CallID)
		if err != nil {
			return nil, err
		}
		if item.Type == "custom_tool_call" {
			body, err = sjson.SetBytes(body, fmt.Sprintf("content.%d.input", i), map[string]string{"input": item.Input})
			if err != nil {
				return nil, err
			}
		}
		if item.Namespace != "" {
			body, err = sjson.SetBytes(body, fmt.Sprintf("content.%d.namespace", i), item.Namespace)
			if err != nil {
				return nil, err
			}
		}
	}
	return body, nil
}

func adaptSiwcMessagesToolHistory(original, converted []byte) ([]byte, error) {
	byID := map[string]string{}
	for _, message := range gjson.GetBytes(original, "messages").Array() {
		for _, block := range message.Get("content").Array() {
			if block.Get("type").String() == "tool_use" {
				byID[block.Get("id").String()] = block.Get("namespace").String()
			}
		}
	}
	for i, item := range gjson.GetBytes(converted, "input").Array() {
		if item.Get("type").String() != "function_call" {
			continue
		}
		if ns := byID[item.Get("call_id").String()]; ns != "" {
			var err error
			converted, err = sjson.SetBytes(converted, fmt.Sprintf("input.%d.namespace", i), ns)
			if err != nil {
				return nil, err
			}
		}
	}
	if ns := gjson.GetBytes(original, "tool_choice.namespace").String(); ns != "" {
		var err error
		converted, err = sjson.SetBytes(converted, "tool_choice.namespace", ns)
		if err != nil {
			return nil, err
		}
	}
	// Keep native custom/namespace definitions instead of the function-only
	// Anthropic converter's projection. Ordinary Messages tools keep its schema.
	tools := gjson.GetBytes(converted, "tools").Array()
	for i, tool := range gjson.GetBytes(original, "tools").Array() {
		typ := tool.Get("type").String()
		if (typ == "custom" || typ == "namespace") && i < len(tools) {
			var err error
			converted, err = sjson.SetRawBytes(converted, fmt.Sprintf("tools.%d", i), []byte(tool.Raw))
			if err != nil {
				return nil, err
			}
		}
	}
	return restoreSiwcMessagesMedia(original, converted)
}

func restoreSiwcMessagesMedia(original, converted []byte) ([]byte, error) {
	var request apicompat.AnthropicRequest
	if err := json.Unmarshal(original, &request); err != nil {
		return nil, err
	}
	all := []json.RawMessage{}
	system := request
	system.Messages = nil
	base, err := apicompat.AnthropicToResponsesWithOptions(&system, apicompat.AnthropicToResponsesOptions{DeferReasoningEffortValidation: true})
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(base.Input, &all); err != nil {
		return nil, err
	}
	appendItem := func(item any) error {
		raw, err := json.Marshal(item)
		if err == nil {
			all = append(all, raw)
		}
		return err
	}
	for _, message := range gjson.GetBytes(original, "messages").Array() {
		role := message.Get("role").String()
		if role == "system" {
			role = "developer"
		}
		content := message.Get("content")
		if content.Type == gjson.String {
			partType := "input_text"
			if role == "assistant" {
				partType = "output_text"
			}
			if err := appendItem(map[string]any{"role": role, "content": []any{map[string]any{"type": partType, "text": content.String()}}}); err != nil {
				return nil, err
			}
			continue
		}
		parts := []any{}
		flush := func() error {
			if len(parts) == 0 {
				return nil
			}
			err := appendItem(map[string]any{"role": role, "content": parts})
			parts = []any{}
			return err
		}
		for _, block := range content.Array() {
			typ := block.Get("type").String()
			switch typ {
			case "text", "image", "document":
				part, err := siwcMessagesContentPart(block)
				if err != nil {
					return nil, err
				}
				if typ == "text" && role == "assistant" {
					part["type"] = "output_text"
				}
				parts = append(parts, part)
			case "tool_use":
				if err := flush(); err != nil {
					return nil, err
				}
				arguments := block.Get("input").Raw
				if arguments == "" {
					arguments = "{}"
				}
				item := map[string]any{"type": "function_call", "call_id": block.Get("id").String(), "name": block.Get("name").String(), "arguments": arguments}
				if ns := block.Get("namespace").String(); ns != "" {
					item["namespace"] = ns
				}
				if err := appendItem(item); err != nil {
					return nil, err
				}
			case "tool_result":
				if err := flush(); err != nil {
					return nil, err
				}
				var output any = ""
				result := block.Get("content")
				if result.Type == gjson.String {
					output = result.String()
				} else if result.IsArray() {
					resultParts := []any{}
					for _, part := range result.Array() {
						mapped, err := siwcMessagesContentPart(part)
						if err != nil {
							return nil, err
						}
						resultParts = append(resultParts, mapped)
					}
					output = resultParts
				} else if result.Exists() && result.Type != gjson.Null {
					return nil, siwcParameterError("messages.content.tool_result", "tool_result content must be text or supported media parts")
				}
				if err := appendItem(map[string]any{"type": "function_call_output", "call_id": block.Get("tool_use_id").String(), "output": output}); err != nil {
					return nil, err
				}
			case "thinking", "redacted_thinking":
				if err := flush(); err != nil {
					return nil, err
				}
				one := request
				one.System = nil
				one.Messages = []apicompat.AnthropicMessage{{Role: role, Content: json.RawMessage("[" + block.Raw + "]")}}
				response, err := apicompat.AnthropicToResponsesWithOptions(&one, apicompat.AnthropicToResponsesOptions{DeferReasoningEffortValidation: true})
				if err != nil {
					return nil, err
				}
				var items []json.RawMessage
				if err = json.Unmarshal(response.Input, &items); err != nil {
					return nil, err
				}
				all = append(all, items...)
			default:
				return nil, siwcParameterError("messages.content.type", "SIWC does not support Messages content type "+typ)
			}
		}
		if err := flush(); err != nil {
			return nil, err
		}
	}
	encoded, err := json.Marshal(all)
	if err != nil {
		return nil, err
	}
	converted, err = sjson.SetRawBytes(converted, "input", encoded)
	if err != nil {
		return nil, err
	}
	return restoreSiwcMessagesCustomHistory(original, converted)
}

func restoreSiwcMessagesCustomHistory(original, converted []byte) ([]byte, error) {
	types := map[string]string{}
	byName := map[string][]string{}
	var collect func(gjson.Result, string) error
	collect = func(tools gjson.Result, ns string) error {
		for _, tool := range tools.Array() {
			typ := tool.Get("type").String()
			if typ == "namespace" {
				if err := collect(tool.Get("tools"), tool.Get("name").String()); err != nil {
					return err
				}
				continue
			}
			if typ == "" || typ == "function" {
				typ = "function"
			}
			if typ != "function" && typ != "custom" {
				continue
			}
			name := tool.Get("name").String()
			key := ns + "\x00" + name
			if _, exists := types[key]; exists {
				return siwcParameterError("tools", "duplicate tool identity")
			}
			types[key] = typ
			byName[name] = append(byName[name], key)
		}
		return nil
	}
	if err := collect(gjson.GetBytes(original, "tools"), ""); err != nil {
		return nil, err
	}
	customByID := map[string]string{}
	for _, message := range gjson.GetBytes(original, "messages").Array() {
		for _, block := range message.Get("content").Array() {
			if block.Get("type").String() != "tool_use" {
				continue
			}
			name := block.Get("name").String()
			ns := block.Get("namespace").String()
			key := ns + "\x00" + name
			if ns == "" && len(byName[name]) > 1 {
				return nil, siwcParameterError("messages.content.name", "tool history requires an unambiguous namespace")
			}
			if types[key] != "custom" {
				continue
			}
			input := block.Get("input")
			raw := ""
			if input.Type == gjson.String {
				raw = input.String()
			} else if input.IsObject() && len(input.Map()) == 1 && input.Get("input").Type == gjson.String {
				raw = input.Get("input").String()
			} else {
				return nil, siwcParameterError("messages.content.input", "custom tool input must preserve its original free text in the input field")
			}
			id := block.Get("id").String()
			if old, exists := customByID[id]; exists && old != raw {
				return nil, siwcParameterError("messages.content.id", "conflicting custom tool call ID")
			}
			customByID[id] = raw
		}
	}
	for i, item := range gjson.GetBytes(converted, "input").Array() {
		raw, custom := customByID[item.Get("call_id").String()]
		if !custom {
			continue
		}
		path := fmt.Sprintf("input.%d", i)
		var err error
		switch item.Get("type").String() {
		case "function_call":
			converted, err = sjson.SetBytes(converted, path+".type", "custom_tool_call")
			if err == nil {
				converted, err = sjson.SetBytes(converted, path+".input", raw)
			}
			if err == nil {
				converted, err = sjson.DeleteBytes(converted, path+".arguments")
			}
		case "function_call_output":
			converted, err = sjson.SetBytes(converted, path+".type", "custom_tool_call_output")
		}
		if err != nil {
			return nil, err
		}
	}
	choice := gjson.GetBytes(converted, "tool_choice")
	if choice.Get("type").String() == "function" {
		name := choice.Get("name").String()
		ns := choice.Get("namespace").String()
		if ns == "" && len(byName[name]) > 1 {
			return nil, siwcParameterError("tool_choice.name", "tool selector requires an unambiguous namespace")
		}
		if types[ns+"\x00"+name] == "custom" {
			var err error
			converted, err = sjson.SetBytes(converted, "tool_choice.type", "custom")
			if err != nil {
				return nil, err
			}
		}
	}
	return converted, nil
}

func siwcMessagesContentPart(block gjson.Result) (map[string]any, error) {
	typ := block.Get("type").String()
	source := block.Get("source")
	if typ == "text" {
		return map[string]any{"type": "input_text", "text": block.Get("text").String()}, nil
	}
	if typ == "image" {
		image := source.Get("url").String()
		switch source.Get("type").String() {
		case "url":
		case "base64":
			media := source.Get("media_type").String()
			if media == "" {
				media = "image/png"
			}
			image = "data:" + media + ";base64," + source.Get("data").String()
		default:
			return nil, siwcParameterError("messages.content.source", "image requires a URL or base64 source")
		}
		return map[string]any{"type": "input_image", "image_url": image}, nil
	}
	if typ != "document" {
		return nil, siwcParameterError("messages.content.type", "unsupported SIWC tool result content type "+typ)
	}
	part := map[string]any{"type": "input_file"}
	name := block.Get("title").String()
	if name == "" {
		name = "document"
		if source.Get("media_type").String() == "application/pdf" {
			name += ".pdf"
		} else if source.Get("type").String() == "text" {
			name += ".txt"
		}
	}
	part["filename"] = name
	switch source.Get("type").String() {
	case "base64":
		media := source.Get("media_type").String()
		if media == "" {
			return nil, siwcParameterError("messages.content.source.media_type", "document media type is required")
		}
		part["file_data"] = "data:" + media + ";base64," + source.Get("data").String()
	case "text":
		part["file_data"] = "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte(source.Get("data").String()))
	case "url":
		part["file_url"] = source.Get("url").String()
	default:
		return nil, siwcParameterError("messages.content.source", "document requires base64, text or URL input")
	}
	return part, nil
}

func restoreSiwcChatBufferedTools(body []byte, response *apicompat.ResponsesResponse) ([]byte, error) {
	byID := map[string]*apicompat.ResponsesOutput{}
	for i := range response.Output {
		item := &response.Output[i]
		if item.Type == "function_call" || item.Type == "custom_tool_call" {
			byID[item.CallID] = item
		}
	}
	var calls []map[string]any
	if err := json.Unmarshal([]byte(gjson.GetBytes(body, "choices.0.message.tool_calls").Raw), &calls); err != nil {
		return body, nil
	}
	for _, call := range calls {
		id, _ := call["id"].(string)
		restoreSiwcChatToolCall(call, byID[id])
	}
	encoded, err := json.Marshal(calls)
	if err != nil {
		return nil, err
	}
	return sjson.SetRawBytes(body, "choices.0.message.tool_calls", encoded)
}
