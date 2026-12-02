// Adapted from narrafork-unified-gateway internal/shared/protocol/openai_responses.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.

package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func (d *Decoder) decodeOpenAIResponses(obj map[string]json.RawMessage) (*CanonicalRequest, error) {
	r := &CanonicalRequest{Protocol: ProtocolOpenAIResponses, Intent: IntentAgent}
	if err := requireModel(obj, &r.Model); err != nil {
		return nil, err
	}
	var err error
	if raw, ok := obj["instructions"]; ok {
		r.System, err = d.decodeResponsesInstructions(raw)
		if err != nil {
			return nil, err
		}
	}
	r.Messages, err = d.decodeResponsesInput(obj["input"])
	if err != nil {
		return nil, err
	}
	if raw, ok := obj["tools"]; ok {
		r.Tools, err = d.decodeResponsesTools(raw)
		if err != nil {
			return nil, err
		}
	}
	if raw, ok := obj["reasoning"]; ok {
		r.Thinking, err = decodeResponsesReasoning(raw)
		if err != nil {
			return nil, err
		}
		r.Reasoning = CloneRaw(raw)
	}
	if err := decodeCommonGenerationFields(obj, r, "max_output_tokens"); err != nil {
		return nil, err
	}
	if stream, ok, err := OptionalBool(obj, "stream"); err != nil {
		return nil, err
	} else if ok {
		r.Stream = stream
	}
	if HasWebSearch(r.Tools) {
		r.Intent = IntentWebSearch
	}
	// The image tool is a protocol-level declaration, so it selects image
	// generation regardless of upstream; the model check is upstream policy.
	if d.hooks.isImageModel(r.Model) || HasImageGenerationTool(r.Tools) {
		r.Intent = IntentImageGen
	}
	return r, nil
}

func (d *Decoder) decodeResponsesInstructions(raw json.RawMessage) ([]CanonicalPart, error) {
	return d.decodeOpenAIContent(raw, "instructions", true, false)
}

func (d *Decoder) decodeResponsesInput(raw json.RawMessage) ([]CanonicalMessage, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("input is required")
	}
	raw = bytes.TrimSpace(raw)
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, fmt.Errorf("input: %w", err)
		}
		return []CanonicalMessage{{Role: "user", Parts: []CanonicalPart{{Kind: PartText, Text: text}}}}, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("input must be string or array: %w", err)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("input must not be empty")
	}
	messages := make([]CanonicalMessage, 0, len(items))
	for i, rawItem := range items {
		obj, err := DecodeObject(rawItem)
		if err != nil {
			return nil, fmt.Errorf("input item %d: %w", i, err)
		}
		typ, ok := StringField(obj, "type")
		if !ok || typ == "" {
			if _, hasRole := obj["role"]; hasRole {
				typ = "message" // Standard Responses easy-input message omits type.
			} else {
				return nil, fmt.Errorf("input item %d: %w: missing type", i, ErrUnknownContentType)
			}
		}
		switch typ {
		case "reasoning":
			// A channel may recognise its own signature carrier in
			// encrypted_content (Hooks.DecodeReplayCipher). With the zero Hooks
			// nothing is recognised and this case is unchanged.
			var signature string
			var target ReplayCipherTarget
			carried := false
			if cipher, isString := StringField(obj, "encrypted_content"); isString {
				signature, target, carried = d.hooks.decodeReplayCipher(cipher)
				carried = carried && signature != "" && (target == ReplayCipherThought || target == ReplayCipherText)
			}
			parts, err := d.decodeResponsesReasoningItem(obj, rawItem, carried)
			if err != nil {
				return nil, fmt.Errorf("input item %d: %w", i, err)
			}
			if carried && target == ReplayCipherText {
				// The answer signature rides the last text part of the same
				// assistant turn, which precedes this carrier item.
				attachReplayTextSignature(messages, signature)
				if len(parts) > 0 {
					messages = append(messages, CanonicalMessage{Role: "assistant", Parts: parts})
				}
				continue
			}
			if carried && target == ReplayCipherThought {
				if len(parts) == 0 {
					// A signature-only thought part, replayed as upstream minted it.
					parts = []CanonicalPart{{Kind: PartThinking, Thought: true, Reasoning: CloneRaw(rawItem)}}
				}
				parts[len(parts)-1].ThoughtSignature = signature
			}
			messages = append(messages, CanonicalMessage{Role: "assistant", Parts: parts})
		case "message":
			role, ok := StringField(obj, "role")
			if !ok || role == "" {
				return nil, fmt.Errorf("input item %d: message role is required", i)
			}
			if role == "developer" {
				role = "system"
			}
			if role != "user" && role != "assistant" && role != "system" {
				return nil, fmt.Errorf("input item %d: unsupported message role %q", i, role)
			}
			parts, err := d.decodeOpenAIContent(obj["content"], fmt.Sprintf("input item %d", i), true, role == "assistant")
			if err != nil {
				return nil, err
			}
			if len(parts) == 0 {
				return nil, fmt.Errorf("input item %d: message has no content", i)
			}
			messages = append(messages, CanonicalMessage{Role: role, Parts: parts})
		case "input_text", "output_text":
			text, ok := StringField(obj, "text")
			if !ok {
				return nil, fmt.Errorf("input item %d: non-string text", i)
			}
			role := "user"
			if typ == "output_text" {
				role = "assistant"
			}
			messages = append(messages, CanonicalMessage{Role: role, Parts: []CanonicalPart{{Kind: PartText, Text: text}}})
		case "input_image", "image_url", "input_audio", "input_video", "video_url", "input_file", "image", "video", "audio", "document":
			wrapped := append([]byte("["), rawItem...)
			wrapped = append(wrapped, ']')
			parts, err := d.decodeOpenAIContent(wrapped, fmt.Sprintf("input item %d", i), true, false)
			if err != nil {
				return nil, err
			}
			messages = append(messages, CanonicalMessage{Role: "user", Parts: parts})
		case "function_call":
			call, err := decodeResponsesFunctionCall(obj, i)
			if err != nil {
				return nil, err
			}
			messages = append(messages, CanonicalMessage{Role: "assistant", Parts: []CanonicalPart{call}})
		case "function_call_output":
			result, err := d.decodeResponsesFunctionOutput(obj, i)
			if err != nil {
				return nil, err
			}
			messages = append(messages, CanonicalMessage{Role: "tool", Parts: []CanonicalPart{result}})
		case "image_generation_call", "web_search_call":
			// Hosted-tool items the upstream produced and the client echoes back.
			// Accepted and dropped, like the Anthropic upstream-only blocks: our
			// generated image carries no signature to replay as model output, and a
			// search call ran on the provider side, so replaying either as our own
			// history would fabricate a turn. To edit a generated image the client
			// sends it again as input_image. (Same PartUpstreamOnly semantics; the
			// item is simply not added to the IR.)
			continue
		default:
			return nil, fmt.Errorf("input item %d: %w: %q", i, ErrUnknownContentType, typ)
		}
	}
	return messages, nil
}

func decodeResponsesFunctionCall(obj map[string]json.RawMessage, index int) (CanonicalPart, error) {
	callID, _ := StringField(obj, "call_id")
	itemID, _ := StringField(obj, "id")
	id := callID
	if id == "" {
		id = itemID
	}
	name, ok := StringField(obj, "name")
	args, argsOK := obj["arguments"]
	if id == "" || !ok || name == "" || !argsOK {
		return CanonicalPart{}, fmt.Errorf("input item %d: %w: function_call requires id, name and arguments", index, ErrUnknownToolCall)
	}
	var argsText string
	if err := json.Unmarshal(args, &argsText); err != nil {
		return CanonicalPart{}, fmt.Errorf("input item %d: %w: arguments must be a JSON string", index, ErrUnknownToolCall)
	}
	if err := ValidateJSONValue([]byte(argsText)); err != nil {
		return CanonicalPart{}, fmt.Errorf("input item %d: %w: invalid arguments: %v", index, ErrUnknownToolCall, err)
	}
	// Provider-specific signature is emitted on Responses function_call items,
	// independently from their item ID and call ID. Keep it for multi-turn replay.
	var signature string
	if raw, present := obj["signature"]; present {
		if err := UnmarshalType(raw, &signature, "function_call signature"); err != nil {
			return CanonicalPart{}, err
		}
	}
	return CanonicalPart{Kind: PartToolCall, ThoughtSignature: signature, ToolCall: &CanonicalToolCall{ID: id, CallID: callID, ItemID: itemID, Name: name, Args: []byte(argsText)}}, nil
}

func (d *Decoder) decodeResponsesFunctionOutput(obj map[string]json.RawMessage, index int) (CanonicalPart, error) {
	id, ok := StringField(obj, "call_id")
	if !ok || id == "" {
		return CanonicalPart{}, fmt.Errorf("input item %d: %w: function_call_output requires call_id", index, ErrUnknownToolCall)
	}
	output, ok := obj["output"]
	if !ok {
		return CanonicalPart{}, fmt.Errorf("input item %d: function_call_output requires output", index)
	}
	if err := ValidateJSONValue(output); err != nil {
		return CanonicalPart{}, fmt.Errorf("input item %d output: %w", index, err)
	}
	result := &CanonicalToolResult{ID: id, Output: CloneRaw(output)}
	if bytes.HasPrefix(bytes.TrimSpace(output), []byte("[")) {
		parts, err := d.decodeOpenAIContent(output, fmt.Sprintf("input item %d function output", index), true, false)
		if err != nil {
			return CanonicalPart{}, err
		}
		result.Parts = parts
	}
	return CanonicalPart{Kind: PartToolResult, ToolResult: result}, nil
}

func (d *Decoder) decodeResponsesTools(raw json.RawMessage) ([]CanonicalTool, error) {
	var items []json.RawMessage
	if err := UnmarshalType(raw, &items, "tools"); err != nil {
		return nil, err
	}
	tools := make([]CanonicalTool, 0, len(items))
	for i, rawTool := range items {
		obj, err := DecodeObject(rawTool)
		if err != nil {
			return nil, fmt.Errorf("tool %d: %w", i, err)
		}
		typ, _ := StringField(obj, "type")
		if typ == "web_search_preview" || typ == "web_search" {
			if err := d.hooks.validateWebSearchOptions(obj); err != nil {
				return nil, fmt.Errorf("tool %d: %w", i, err)
			}
			tools = append(tools, CanonicalTool{Type: typ, Name: typ, WebSearch: true})
			continue
		}
		if typ == "image_generation" || typ == "image_generation_preview" {
			imageConfig, err := d.DecodeImageConfigExtensions(obj, true)
			if err != nil {
				return nil, fmt.Errorf("tool %d: %w", i, err)
			}
			tools = append(tools, CanonicalTool{Type: typ, Name: typ, ImageConfig: imageConfig})
			continue
		}
		if typ != "function" {
			return nil, fmt.Errorf("%w: Responses tool type %q", ErrUnknownToolCall, typ)
		}
		// Responses uses a flat function tool. Accept the nested Chat shape too
		// during migration, but never silently drop a malformed declaration.
		name, _ := StringField(obj, "name")
		desc, _ := StringField(obj, "description")
		parameters := obj["parameters"]
		if nestedRaw, ok := obj["function"]; ok {
			nested, err := DecodeObject(nestedRaw)
			if err != nil {
				return nil, fmt.Errorf("tool %d function: %w", i, err)
			}
			if name == "" {
				name, _ = StringField(nested, "name")
			}
			if desc == "" {
				desc, _ = StringField(nested, "description")
			}
			if len(parameters) == 0 {
				parameters = nested["parameters"]
			}
		}
		if strings.TrimSpace(name) == "" || len(parameters) == 0 {
			return nil, fmt.Errorf("tool %d: function name and parameters are required", i)
		}
		var schema map[string]any
		if err := DecodeMap(parameters, &schema, "parameters"); err != nil {
			return nil, fmt.Errorf("tool %d: %w", i, err)
		}
		tools = append(tools, CanonicalTool{Type: typ, Name: name, Description: desc, InputSchema: schema})
	}
	return tools, nil
}

// decodeResponsesReasoningItem requires readable reasoning. An encrypted-only
// reasoning item cannot be replayed to an upstream that did not produce it, and
// dropping it silently would change the conversation.
//
// allowEmpty is true only when the channel recognised encrypted_content as its
// own signature carrier (Hooks.DecodeReplayCipher): such an item replays a
// signature the upstream minted, so it is replayable even without readable text.
func (d *Decoder) decodeResponsesReasoningItem(obj map[string]json.RawMessage, raw json.RawMessage, allowEmpty bool) ([]CanonicalPart, error) {
	var parts []CanonicalPart
	for _, key := range []string{"summary", "content"} {
		if value, exists := obj[key]; exists {
			var blocks []json.RawMessage
			if err := json.Unmarshal(value, &blocks); err != nil {
				return nil, fmt.Errorf("reasoning.%s must be an array", key)
			}
			for _, block := range blocks {
				item, err := DecodeObject(block)
				if err != nil {
					return nil, err
				}
				typ, _ := StringField(item, "type")
				text, ok := StringField(item, "text")
				if !ok || (typ != "summary_text" && typ != "reasoning_text" && typ != "text") {
					return nil, errors.New("unsupported reasoning content")
				}
				parts = append(parts, CanonicalPart{Kind: PartThinking, Text: text, Thought: true, Reasoning: CloneRaw(raw)})
			}
		}
	}
	if len(parts) == 0 && !allowEmpty {
		return nil, fmt.Errorf("Responses reasoning input requires readable summary/content; encrypted-only history cannot be replayed to %s", d.hooks.upstreamName())
	}
	return parts, nil
}

// attachReplayTextSignature puts an answer signature back on the last text part
// of the most recent assistant turn (the consecutive assistant messages at the
// end of messages). An existing signature is never overwritten. When the turn
// has no text part the signature is ignored: it has nothing to sign, and
// inventing a text part would put words in the model's mouth.
func attachReplayTextSignature(messages []CanonicalMessage, signature string) {
	for m := len(messages) - 1; m >= 0 && messages[m].Role == "assistant"; m-- {
		parts := messages[m].Parts
		for p := len(parts) - 1; p >= 0; p-- {
			if parts[p].Kind == PartText {
				if parts[p].ThoughtSignature == "" {
					parts[p].ThoughtSignature = signature
				}
				return
			}
		}
	}
}
