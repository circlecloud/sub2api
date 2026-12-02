// Adapted from narrafork-unified-gateway internal/shared/protocol/openai_chat.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.

package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

func (d *Decoder) decodeOpenAIChat(obj map[string]json.RawMessage) (*CanonicalRequest, error) {
	r := &CanonicalRequest{Protocol: ProtocolOpenAIChat, Intent: IntentAgent}
	if err := requireModel(obj, &r.Model); err != nil {
		return nil, err
	}
	var err error
	r.Messages, r.System, err = d.decodeOpenAIChatMessages(obj["messages"])
	if err != nil {
		return nil, err
	}
	if raw, ok := obj["tools"]; ok {
		r.Tools, err = d.decodeOpenAITools(raw)
		if err != nil {
			return nil, err
		}
	}
	if err := decodeLegacyOpenAIFunctions(obj, r); err != nil {
		return nil, err
	}
	if raw, ok := obj["thinking"]; ok {
		r.Thinking, err = decodeThinking(raw)
		if err != nil {
			return nil, err
		}
	}
	if err := decodeCommonGenerationFields(obj, r, "max_tokens"); err != nil {
		return nil, err
	}
	if maxRaw, ok := obj["max_completion_tokens"]; ok {
		if r.MaxOutputTokens != 0 {
			return nil, fmt.Errorf("max_tokens and max_completion_tokens cannot both be set")
		}
		if err := DecodeInt(maxRaw, &r.MaxOutputTokens, "max_completion_tokens"); err != nil {
			return nil, err
		}
		if r.MaxOutputTokens <= 0 {
			return nil, errors.New("max_completion_tokens must be positive")
		}
	}
	if stream, ok, err := OptionalBool(obj, "stream"); err != nil {
		return nil, err
	} else if ok {
		r.Stream = stream
	}
	if d.hooks.isImageModel(r.Model) {
		r.Intent = IntentImageGen
	} else if HasWebSearch(r.Tools) {
		r.Intent = IntentWebSearch
	}
	return r, nil
}

func (d *Decoder) decodeOpenAIChatMessages(raw json.RawMessage) ([]CanonicalMessage, []CanonicalPart, error) {
	if len(raw) == 0 {
		return nil, nil, fmt.Errorf("messages is required")
	}
	var items []json.RawMessage
	if err := UnmarshalType(raw, &items, "messages"); err != nil {
		return nil, nil, err
	}
	if len(items) == 0 {
		return nil, nil, fmt.Errorf("messages must not be empty")
	}
	messages := make([]CanonicalMessage, 0, len(items))
	var system []CanonicalPart
	// seenConversation turns true at the first non-system message. Only system
	// messages before it form the opening system prompt; see
	// Hooks.PreserveChatSystemPosition for the ones after it.
	seenConversation := false
	// pendingLegacy is the most recent legacy assistant function_call still
	// waiting for its role:"function" result (see decodeLegacyFunctionCall).
	var pendingLegacy *CanonicalToolCall
	for i, rawMsg := range items {
		obj, err := DecodeObject(rawMsg)
		if err != nil {
			return nil, nil, fmt.Errorf("message %d: %w", i, err)
		}
		role, ok := StringField(obj, "role")
		if !ok || role == "" {
			return nil, nil, fmt.Errorf("message %d: role is required", i)
		}
		if role != "system" && role != "developer" && role != "user" && role != "assistant" && role != "tool" && role != "function" {
			return nil, nil, fmt.Errorf("message %d: unsupported role %q", i, role)
		}
		if role != "system" && role != "developer" {
			seenConversation = true
		}
		if role == "tool" || role == "function" {
			part, err := d.decodeOpenAIToolResult(obj, i)
			if err != nil {
				return nil, nil, err
			}
			// A legacy function result carries no call id, only the function name.
			// It answers the legacy call immediately before it; pairing by name as
			// well keeps a result for some other function from being attached to it.
			if role == "function" && part.ToolResult != nil && part.ToolResult.ID == "" {
				if pendingLegacy != nil && pendingLegacy.Name == part.ToolResult.Name {
					part.ToolResult.ID = pendingLegacy.ID
				}
				pendingLegacy = nil
			}
			messages = append(messages, CanonicalMessage{Role: "tool", Parts: []CanonicalPart{part}})
			continue
		}
		// Any other message ends the window in which a legacy result may answer
		// the pending call: a result that arrives later is an orphan and is left
		// id-less, so ValidateToolHistory drops it like any other orphan.
		pendingLegacy = nil
		parts, err := d.decodeOpenAIContent(obj["content"], fmt.Sprintf("message %d", i), false, role == "assistant")
		if err != nil {
			return nil, nil, err
		}

		if reasoning, present := obj["reasoning_content"]; present && !bytes.Equal(bytes.TrimSpace(reasoning), []byte("null")) {
			var text string
			if role != "assistant" || json.Unmarshal(reasoning, &text) != nil {
				return nil, nil, fmt.Errorf("message %d: reasoning_content must be assistant text", i)
			}
			if text != "" {
				parts = append([]CanonicalPart{{Kind: PartThinking, Text: text, Thought: true}}, parts...)
			}
		}
		if role == "assistant" && d.hooks.ReadChatMessageSignature {
			if parts, err = applyChatMessageSignatures(obj, parts, i); err != nil {
				return nil, nil, err
			}
		}
		if callsRaw, ok := obj["tool_calls"]; ok {
			calls, err := decodeOpenAIToolCalls(callsRaw, i)
			if err != nil {
				return nil, nil, err
			}
			parts = append(parts, calls...)
		}
		// Legacy assistant function_call. Read only on an assistant message that
		// has no modern tool_calls: those inputs were already accepted before
		// (with the field ignored) and keep decoding byte-for-byte as they did.
		if callRaw, ok := obj["function_call"]; ok && role == "assistant" && !bytes.Equal(bytes.TrimSpace(callRaw), []byte("null")) {
			if _, modern := obj["tool_calls"]; !modern {
				call, err := decodeLegacyFunctionCall(callRaw, i)
				if err != nil {
					return nil, nil, err
				}
				parts = append(parts, call)
				pendingLegacy = call.ToolCall
			}
		}
		// A refused assistant turn is sent back with content:null and the text in
		// the message-level refusal field. It is what the model said, so it is
		// replayed as text; dropping it would rewrite the history. Only consulted
		// when the assistant message has nothing else — exactly the case that used
		// to fail with "no representable parts" — so no input that decoded before
		// changes. Other roles never read the field.
		if len(parts) == 0 && role == "assistant" {
			if refusal := openAIMessageRefusal(obj); refusal != "" {
				parts = append(parts, CanonicalPart{Kind: PartText, Text: refusal})
			}
		}
		if len(parts) == 0 {
			return nil, nil, fmt.Errorf("message %d: content has no representable parts", i)
		}
		switch {
		case (role == "system" || role == "developer") && seenConversation && d.hooks.PreserveChatSystemPosition:
			// Same shape the Responses decoder produces for an in-input
			// system/developer item; the channel decides how to place it.
			messages = append(messages, CanonicalMessage{Role: "system", Parts: parts})
		case role == "system" || role == "developer":
			system = append(system, parts...)
		default:
			messages = append(messages, CanonicalMessage{Role: role, Parts: parts})
		}
	}
	return messages, system, nil
}

// applyChatMessageSignatures implements Hooks.ReadChatMessageSignature on one
// assistant message. Only called when the hook is on.
//
// `signature` rides the LAST text part: the upstream signs a turn on its final
// answer text. `reasoning_signature` rides the thinking part decoded from
// reasoning_content; when that text was empty a signature-only thinking part is
// created, because the upstream does emit signature-only thought parts. Neither
// value overwrites a signature a part already has. A `signature` on a message
// without text is ignored: inventing a text part to hold it would put words in
// the model's mouth. Null or absent fields are ignored; a non-string is refused.
func applyChatMessageSignatures(obj map[string]json.RawMessage, parts []CanonicalPart, index int) ([]CanonicalPart, error) {
	read := func(key string) (string, error) {
		raw, present := obj[key]
		if !present || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return "", nil
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", fmt.Errorf("message %d: %s must be a string", index, key)
		}
		return value, nil
	}
	if sig, err := read("reasoning_signature"); err != nil {
		return nil, err
	} else if sig != "" {
		attached := false
		for p := range parts {
			if parts[p].Kind == PartThinking {
				if parts[p].ThoughtSignature == "" {
					parts[p].ThoughtSignature = sig
				}
				attached = true
				break
			}
		}
		if !attached {
			parts = append([]CanonicalPart{{Kind: PartThinking, Thought: true, ThoughtSignature: sig}}, parts...)
		}
	}
	if sig, err := read("signature"); err != nil {
		return nil, err
	} else if sig != "" {
		for p := len(parts) - 1; p >= 0; p-- {
			if parts[p].Kind == PartText {
				if parts[p].ThoughtSignature == "" {
					parts[p].ThoughtSignature = sig
				}
				break
			}
		}
	}
	return parts, nil
}

// openAIMessageRefusal returns the assistant message-level refusal text, or ""
// when it is absent, null or not a string (the non-string case is ignored as it
// always was).
func openAIMessageRefusal(obj map[string]json.RawMessage) string {
	refusal, _ := StringField(obj, "refusal")
	return refusal
}

// legacyFunctionCallID is the synthetic call id for a legacy assistant
// function_call. Legacy calls have no id of their own; the id only has to be
// stable within one request so the following role:"function" result can be
// paired with it, and deriving it from the message index makes it so.
func legacyFunctionCallID(messageIndex int) string {
	return fmt.Sprintf("legacy_fn_%d", messageIndex)
}

// decodeLegacyFunctionCall maps the pre-tools assistant function_call
// ({name, arguments}) onto an ordinary tool call.
//
// The legacy protocol allows at most one call per assistant message and
// requires its result to follow as a role:"function" message naming the same
// function, so pairing is unambiguous; that is why this is mapped rather than
// refused.
func decodeLegacyFunctionCall(raw json.RawMessage, messageIndex int) (CanonicalPart, error) {
	fn, err := DecodeObject(raw)
	if err != nil {
		return CanonicalPart{}, fmt.Errorf("message %d function_call: %w", messageIndex, err)
	}
	name, nameOK := StringField(fn, "name")
	args, argsOK := fn["arguments"]
	if !nameOK || strings.TrimSpace(name) == "" || !argsOK {
		return CanonicalPart{}, fmt.Errorf("%w: message %d function_call requires name and arguments", ErrUnknownToolCall, messageIndex)
	}
	var argsText string
	if err := json.Unmarshal(args, &argsText); err != nil {
		return CanonicalPart{}, fmt.Errorf("%w: message %d function_call arguments must be a JSON string: %v", ErrUnknownToolCall, messageIndex, err)
	}
	if err := ValidateJSONValue([]byte(argsText)); err != nil {
		return CanonicalPart{}, fmt.Errorf("%w: message %d invalid function_call arguments: %v", ErrUnknownToolCall, messageIndex, err)
	}
	return CanonicalPart{Kind: PartToolCall, ToolCall: &CanonicalToolCall{ID: legacyFunctionCallID(messageIndex), Name: name, Args: []byte(argsText)}}, nil
}

// decodeLegacyOpenAIFunctions maps the pre-tools top-level `functions` and
// `function_call` onto tools and tool_choice.
//
// When the modern counterpart (tools / tool_choice) is also present the legacy
// field is left unread, as it always was: such bodies were accepted before and
// must decode unchanged.
func decodeLegacyOpenAIFunctions(obj map[string]json.RawMessage, r *CanonicalRequest) error {
	_, hasTools := obj["tools"]
	legacyFunctions := false
	if raw, ok := obj["functions"]; ok && !hasTools && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		legacyFunctions = true
		var items []json.RawMessage
		if err := UnmarshalType(raw, &items, "functions"); err != nil {
			return err
		}
		for i, rawFn := range items {
			fn, err := DecodeObject(rawFn)
			if err != nil {
				return fmt.Errorf("function %d: %w", i, err)
			}
			name, ok := StringField(fn, "name")
			if !ok || strings.TrimSpace(name) == "" {
				return fmt.Errorf("function %d: name is required", i)
			}
			var schema map[string]any
			if rawSchema, ok := fn["parameters"]; ok {
				if err := DecodeMap(rawSchema, &schema, "parameters"); err != nil {
					return fmt.Errorf("function %d: %w", i, err)
				}
			}
			desc, _ := StringField(fn, "description")
			r.Tools = append(r.Tools, CanonicalTool{Type: "function", Name: name, Description: desc, InputSchema: schema})
		}
	}
	// The top-level function_call is read only together with mapped legacy
	// functions. Alone it selects nothing (there is no function to call), and
	// reading it would turn a body that was accepted before — e.g. a stray
	// function_call:"auto" — into a "tool_choice requires declarations" error.
	_, hasToolChoice := obj["tool_choice"]
	if raw, ok := obj["function_call"]; ok && legacyFunctions && !hasToolChoice && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		var value string
		if json.Unmarshal(raw, &value) == nil {
			switch value {
			case "auto":
				r.ToolChoice = &CanonicalToolChoice{Mode: "AUTO"}
			case "none":
				r.ToolChoice = &CanonicalToolChoice{Mode: "NONE"}
			default:
				return fmt.Errorf("unsupported function_call %q", value)
			}
			return nil
		}
		choice, err := DecodeObject(raw)
		if err != nil {
			return fmt.Errorf("function_call: %w", err)
		}
		name, _ := StringField(choice, "name")
		if strings.TrimSpace(name) == "" {
			return errors.New("function_call name is required")
		}
		r.ToolChoice = &CanonicalToolChoice{Mode: "ANY", Name: name}
	}
	return nil
}

// decodeOpenAIContent decodes both the Chat and the Responses content shapes. The
// responses flag is retained on the signature because the two protocols share this
// block vocabulary; it currently selects no different behaviour.
//
// assistant enables the refusal block, which only the model can have produced:
// replaying it is replaying what the model said. Anywhere else a refusal block
// stays an unknown content type.
func (d *Decoder) decodeOpenAIContent(raw json.RawMessage, where string, responses bool, assistant bool) ([]CanonicalPart, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	raw = bytes.TrimSpace(raw)
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, fmt.Errorf("%s content: %w", where, err)
		}
		return []CanonicalPart{{Kind: PartText, Text: text}}, nil
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, fmt.Errorf("%s content must be string or array: %w", where, err)
	}
	parts := make([]CanonicalPart, 0, len(blocks))
	for i, rawBlock := range blocks {
		obj, err := DecodeObject(rawBlock)
		if err != nil {
			return nil, fmt.Errorf("%s content block %d: %w", where, i, err)
		}
		typ, _ := StringField(obj, "type")
		switch typ {
		case "text", "input_text", "output_text":
			text, ok := StringField(obj, "text")
			if !ok {
				return nil, fmt.Errorf("%s content block %d: non-string text", where, i)
			}
			parts = append(parts, CanonicalPart{Kind: PartText, Text: text})
		case "refusal":
			if !assistant {
				return nil, fmt.Errorf("%s content block %d: %w: %q is only valid in assistant output", where, i, ErrUnknownContentType, typ)
			}
			text, ok := StringField(obj, "refusal")
			if !ok {
				return nil, fmt.Errorf("%s content block %d: refusal block requires string refusal", where, i)
			}
			parts = append(parts, CanonicalPart{Kind: PartText, Text: text})
		case "image", "video", "audio", "document":
			part, err := DecodeBase64MediaSource(PartKind(typ), obj["source"])
			if err != nil {
				return nil, fmt.Errorf("%s content block %d: %w", where, i, err)
			}
			parts = append(parts, part)
		case "input_audio":
			audio, err := DecodeObject(obj["input_audio"])
			if err != nil {
				return nil, err
			}
			format, _ := StringField(audio, "format")
			mimeType := map[string]string{"wav": "audio/wav", "mp3": "audio/mpeg", "flac": "audio/flac", "ogg": "audio/ogg"}[format]
			data, _ := StringField(audio, "data")
			part, err := InlineMediaPart(PartAudio, mimeType, data)
			if err != nil {
				return nil, fmt.Errorf("%s input_audio: %w", where, err)
			}
			parts = append(parts, part)
		case "input_file", "file":
			file := obj
			if typ == "file" {
				file, err = DecodeObject(obj["file"])
				if err != nil {
					return nil, err
				}
			}
			data, _ := StringField(file, "file_data")
			mediaType, _ := StringField(file, "mime_type")
			if strings.HasPrefix(data, "data:") {
				mediaType, data = ParseDataURI(data)
			}
			part, err := InlineMediaPart(PartDocument, mediaType, data)
			if err != nil {
				return nil, fmt.Errorf("%s input_file requires base64 file_data with MIME: %w", where, err)
			}
			parts = append(parts, part)
		case "video_url", "input_video":
			videoRaw := obj["video_url"]
			if len(videoRaw) == 0 {
				videoRaw = obj["url"]
			}
			media, err := decodeOpenAIImage(videoRaw)
			if err != nil {
				return nil, err
			}
			if err := ValidateInlineMedia(PartVideo, media); err != nil {
				return nil, err
			}
			parts = append(parts, CanonicalPart{Kind: PartVideo, Media: media})
		case "image_url", "input_image":
			var imageRaw json.RawMessage
			if typ == "image_url" {
				imageRaw = obj["image_url"]
			} else {
				imageRaw = obj["image_url"]
				if len(imageRaw) == 0 {
					imageRaw = obj["source"]
				}
			}
			image, err := decodeOpenAIImage(imageRaw)
			if err != nil {
				return nil, fmt.Errorf("%s content block %d: %w", where, i, err)
			}
			// A remote URL decodes cleanly but has no wire representation: encoders
			// only emit inline data, so such a part would become empty and surface as
			// "part 0 is empty" — an error that names neither the image nor the
			// reason. Reject it here, where the cause is still known. This gateway
			// never fetches client-supplied URLs on its own.
			if image.Data == "" {
				return nil, fmt.Errorf("%s content block %d: %w", where, i,
					errors.New("image requires inline base64 data; remote URLs are not fetched"))
			}
			if err := ValidateInlineMedia(PartImage, image); err != nil {
				return nil, fmt.Errorf("%s content block %d: %w", where, i, err)
			}
			parts = append(parts, CanonicalPart{Kind: PartImage, Image: image})
		default:
			return nil, fmt.Errorf("%s content block %d: %w: %q", where, i, ErrUnknownContentType, typ)
		}
	}
	return parts, nil
}

func decodeOpenAIImage(raw json.RawMessage) (*CanonicalImage, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("image_url/source is required")
	}
	raw = bytes.TrimSpace(raw)
	var uri string
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &uri); err != nil {
			return nil, err
		}
	} else {
		obj, err := DecodeObject(raw)
		if err != nil {
			return nil, err
		}
		if sourceType, _ := StringField(obj, "type"); sourceType == "base64" {
			mediaType, _ := StringField(obj, "media_type")
			data, _ := StringField(obj, "data")
			return &CanonicalImage{MediaType: mediaType, Data: data}, nil
		}
		uri, _ = StringField(obj, "url")
	}
	if uri == "" {
		return nil, fmt.Errorf("image URL is empty")
	}
	if strings.HasPrefix(uri, "data:") {
		mime, data := ParseDataURI(uri)
		if data == "" {
			return nil, fmt.Errorf("invalid data image URL")
		}
		if err := ValidateBase64(data); err != nil {
			return nil, err
		}
		return &CanonicalImage{MediaType: mime, Data: data}, nil
	}
	if _, err := url.ParseRequestURI(uri); err != nil {
		return nil, fmt.Errorf("invalid image URL: %w", err)
	}
	return &CanonicalImage{URL: uri}, nil
}

func decodeOpenAIToolCalls(raw json.RawMessage, messageIndex int) ([]CanonicalPart, error) {
	var items []json.RawMessage
	if err := UnmarshalType(raw, &items, "tool_calls"); err != nil {
		return nil, err
	}
	parts := make([]CanonicalPart, 0, len(items))
	for i, rawCall := range items {
		obj, err := DecodeObject(rawCall)
		if err != nil {
			return nil, fmt.Errorf("message %d tool_call %d: %w", messageIndex, i, err)
		}
		typ, typOK := StringField(obj, "type")
		if typOK && typ != "function" {
			return nil, fmt.Errorf("%w: OpenAI tool call type %q", ErrUnknownToolCall, typ)
		}
		id, idOK := StringField(obj, "id")
		fnRaw, ok := obj["function"]
		if !idOK || id == "" || !ok {
			return nil, fmt.Errorf("%w: function tool call requires id and function", ErrUnknownToolCall)
		}
		fn, err := DecodeObject(fnRaw)
		if err != nil {
			return nil, fmt.Errorf("%w: function: %v", ErrUnknownToolCall, err)
		}
		name, nameOK := StringField(fn, "name")
		args, argsOK := fn["arguments"]
		if !nameOK || name == "" || !argsOK {
			return nil, fmt.Errorf("%w: function tool call requires name and arguments", ErrUnknownToolCall)
		}
		var argsText string
		if err := json.Unmarshal(args, &argsText); err != nil {
			return nil, fmt.Errorf("%w: arguments must be a JSON string: %v", ErrUnknownToolCall, err)
		}
		if err := ValidateJSONValue([]byte(argsText)); err != nil {
			return nil, fmt.Errorf("%w: invalid function arguments: %v", ErrUnknownToolCall, err)
		}
		var signature string
		if raw, present := obj["signature"]; present {
			if err := UnmarshalType(raw, &signature, "tool_call signature"); err != nil {
				return nil, err
			}
		}
		parts = append(parts, CanonicalPart{Kind: PartToolCall, ThoughtSignature: signature, ToolCall: &CanonicalToolCall{ID: id, Name: name, Args: []byte(argsText)}})
	}
	return parts, nil
}

func (d *Decoder) decodeOpenAIToolResult(obj map[string]json.RawMessage, messageIndex int) (CanonicalPart, error) {
	id, ok := StringField(obj, "tool_call_id")
	if !ok || id == "" {
		// Legacy function messages have no call id; retain their name and output.
		if name, legacy := StringField(obj, "name"); legacy {
			output := obj["content"]
			if len(output) == 0 {
				return CanonicalPart{}, fmt.Errorf("message %d: function output is required", messageIndex)
			}
			if err := ValidateJSONValue(output); err != nil {
				return CanonicalPart{}, err
			}
			result := &CanonicalToolResult{Name: name, Output: CloneRaw(output)}
			if bytes.HasPrefix(bytes.TrimSpace(output), []byte("[")) {
				parts, err := d.decodeOpenAIContent(output, fmt.Sprintf("message %d function output", messageIndex), false, false)
				if err != nil {
					return CanonicalPart{}, err
				}
				result.Parts = parts
			}
			return CanonicalPart{Kind: PartToolResult, ToolResult: result}, nil
		}
		return CanonicalPart{}, fmt.Errorf("message %d: tool_call_id is required", messageIndex)
	}
	output := obj["content"]
	if len(output) == 0 {
		return CanonicalPart{}, fmt.Errorf("message %d: tool content is required", messageIndex)
	}
	if err := ValidateJSONValue(output); err != nil {
		return CanonicalPart{}, fmt.Errorf("message %d tool output: %w", messageIndex, err)
	}
	result := &CanonicalToolResult{ID: id, Output: CloneRaw(output)}
	if bytes.HasPrefix(bytes.TrimSpace(output), []byte("[")) {
		parts, err := d.decodeOpenAIContent(output, fmt.Sprintf("message %d tool output", messageIndex), false, false)
		if err != nil {
			return CanonicalPart{}, err
		}
		result.Parts = parts
	}
	return CanonicalPart{Kind: PartToolResult, ToolResult: result}, nil
}

func (d *Decoder) decodeOpenAITools(raw json.RawMessage) ([]CanonicalTool, error) {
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
			return nil, fmt.Errorf("%w: OpenAI tool type %q", ErrUnknownToolCall, typ)
		}
		fnRaw, ok := obj["function"]
		if !ok {
			return nil, fmt.Errorf("tool %d: function is required", i)
		}
		fn, err := DecodeObject(fnRaw)
		if err != nil {
			return nil, err
		}
		name, ok := StringField(fn, "name")
		if !ok || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("tool %d: function name is required", i)
		}
		var schema map[string]any
		if rawSchema, ok := fn["parameters"]; ok {
			if err := DecodeMap(rawSchema, &schema, "parameters"); err != nil {
				return nil, err
			}
		}
		desc, _ := StringField(fn, "description")
		tools = append(tools, CanonicalTool{Type: typ, Name: name, Description: desc, InputSchema: schema})
	}
	return tools, nil
}
