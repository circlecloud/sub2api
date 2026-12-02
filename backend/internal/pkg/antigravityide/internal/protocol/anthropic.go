// Adapted from narrafork-unified-gateway internal/shared/protocol/anthropic.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.

package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime"
	"strings"
)

func (d *Decoder) decodeAnthropic(obj map[string]json.RawMessage) (*CanonicalRequest, error) {
	r := &CanonicalRequest{Protocol: ProtocolAnthropic, Intent: IntentAgent}
	var err error
	if err := requireModel(obj, &r.Model); err != nil {
		return nil, err
	}
	if raw, ok := obj["system"]; ok {
		parts, err := d.decodeAnthropicContent(raw, "system")
		if err != nil {
			return nil, fmt.Errorf("decode Anthropic system: %w", err)
		}
		r.System = parts
	}
	r.Messages, err = d.decodeAnthropicMessages(obj["messages"])
	if err != nil {
		return nil, err
	}
	if raw, ok := obj["tools"]; ok {
		r.Tools, err = d.decodeAnthropicTools(raw)
		if err != nil {
			return nil, err
		}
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

func (d *Decoder) decodeAnthropicMessages(raw json.RawMessage) ([]CanonicalMessage, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("messages is required")
	}
	var msgs []json.RawMessage
	if err := UnmarshalType(raw, &msgs, "messages"); err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, fmt.Errorf("messages must not be empty")
	}
	out := make([]CanonicalMessage, 0, len(msgs))
	toolNames := make(map[string]string)
	for i, rawMsg := range msgs {
		obj, err := DecodeObject(rawMsg)
		if err != nil {
			return nil, fmt.Errorf("message %d: %w", i, err)
		}
		role, ok := StringField(obj, "role")
		if !ok || role == "" {
			return nil, fmt.Errorf("message %d: role is required", i)
		}
		if role != "user" && role != "assistant" && role != "system" {
			return nil, fmt.Errorf("message %d: unsupported role %q", i, role)
		}
		content, ok := obj["content"]
		if !ok {
			return nil, fmt.Errorf("message %d: content is required", i)
		}
		parts, err := d.decodeAnthropicContent(content, fmt.Sprintf("message %d", i))
		if err != nil {
			return nil, err
		}
		// An empty content array is well-formed Anthropic and real clients send it
		// (a turn whose blocks were all filtered, a placeholder assistant turn).
		// It carries no content, so the message is dropped rather than rejected;
		// encoders still refuse a request with nothing replayable at all, which is
		// the condition that actually matters.
		if len(parts) == 0 {
			continue
		}
		for j := range parts {
			if parts[j].ToolCall != nil && parts[j].ToolCall.ID != "" {
				toolNames[parts[j].ToolCall.ID] = parts[j].ToolCall.Name
			}
			if parts[j].ToolResult != nil && parts[j].ToolResult.Name == "" {
				parts[j].ToolResult.Name = toolNames[parts[j].ToolResult.ID]
			}
		}
		if role == "system" {
			out = append(out, CanonicalMessage{Role: "system", Parts: parts})
		} else {
			out = append(out, CanonicalMessage{Role: role, Parts: parts})
		}
	}
	return out, nil
}

func (d *Decoder) decodeAnthropicContent(raw json.RawMessage, where string) ([]CanonicalPart, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, fmt.Errorf("%s content is null", where)
	}
	var text string
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, fmt.Errorf("%s text: %w", where, err)
		}
		return []CanonicalPart{{Kind: PartText, Text: text}}, nil
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, fmt.Errorf("%s content must be string or array: %w", where, err)
	}
	parts := make([]CanonicalPart, 0, len(blocks))
	for i, rawBlock := range blocks {
		// A document whose source is a content array expands to that array's
		// parts, in order. It is handled before the one-part block decoder
		// because it is the only block that can produce more than one part.
		if nested, ok, err := d.decodeAnthropicContentDocument(rawBlock); err != nil {
			return nil, fmt.Errorf("%s block %d: %w", where, i, err)
		} else if ok {
			parts = append(parts, nested...)
			continue
		}
		part, err := d.decodeAnthropicBlock(rawBlock)
		if err != nil {
			return nil, fmt.Errorf("%s block %d: %w", where, i, err)
		}
		// Upstream-only blocks are recognised but carry nothing forwardable, so they
		// are not added to the IR. They must still not fail the request: see
		// IsUpstreamOnlyAnthropicBlock.
		if part.Kind == PartUpstreamOnly {
			continue
		}
		parts = append(parts, part)
	}
	return parts, nil
}

func (d *Decoder) decodeAnthropicBlock(raw json.RawMessage) (CanonicalPart, error) {
	obj, err := DecodeObject(raw)
	if err != nil {
		return CanonicalPart{}, err
	}
	typ, ok := StringField(obj, "type")
	if !ok || typ == "" {
		return CanonicalPart{}, fmt.Errorf("%w: missing type", ErrUnknownContentType)
	}
	switch typ {
	case "text":
		text, ok := StringField(obj, "text")
		if !ok {
			return CanonicalPart{}, fmt.Errorf("text block has non-string text")
		}
		// A replayed answer signature rides the text block it signed. It is kept
		// verbatim and never implies a thought; encoders without the concept
		// simply ignore it.
		sig, _ := StringField(obj, "signature")
		return CanonicalPart{Kind: PartText, Text: text, ThoughtSignature: sig}, nil
	case "thinking":
		thinking, ok := StringField(obj, "thinking")
		if !ok {
			return CanonicalPart{}, fmt.Errorf("%w: thinking block has non-string thinking", ErrInvalidThinkingBlock)
		}
		sig, _ := StringField(obj, "signature")
		return CanonicalPart{Kind: PartThinking, Text: thinking, Thought: true, ThoughtSignature: sig}, nil
	case "tool_use":
		id, idOK := StringField(obj, "id")
		name, nameOK := StringField(obj, "name")
		// Third-party clients replay incomplete tool_use blocks (truncated
		// history, a converted server_tool_use). Rejecting the whole request
		// kills an otherwise valid conversation; drop the unusable call instead.
		if !idOK || id == "" || !nameOK || strings.TrimSpace(name) == "" {
			return CanonicalPart{Kind: PartUpstreamOnly}, nil
		}
		args, argsOK := obj["input"]
		trimmed := bytes.TrimSpace(args)
		if !argsOK || len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			args = json.RawMessage(`{}`)
		} else if err := ValidateJSONValue(args); err != nil {
			return CanonicalPart{}, fmt.Errorf("%w: invalid tool_use input: %v", ErrUnknownToolCall, err)
		}
		sig, _ := StringField(obj, "signature")
		return CanonicalPart{Kind: PartToolCall, ThoughtSignature: sig, ToolCall: &CanonicalToolCall{ID: id, Name: name, Args: CloneRaw(args)}}, nil
	case "tool_result":
		id, ok := StringField(obj, "tool_use_id")
		if !ok || id == "" {
			return CanonicalPart{Kind: PartUpstreamOnly}, nil
		}
		output := obj["content"]
		if len(output) == 0 {
			output = json.RawMessage(`null`)
		}
		if err := ValidateJSONValue(output); err != nil {
			return CanonicalPart{}, fmt.Errorf("tool_result output: %w", err)
		}
		isError, _, err := OptionalBool(obj, "is_error")
		if err != nil {
			return CanonicalPart{}, err
		}
		result := &CanonicalToolResult{ID: id, Output: CloneRaw(output), IsError: isError}
		if bytes.HasPrefix(bytes.TrimSpace(output), []byte("[")) {
			nested, err := d.decodeAnthropicContent(output, "tool_result")
			if err != nil {
				return CanonicalPart{}, err
			}
			result.Parts = nested
		}
		return CanonicalPart{Kind: PartToolResult, ToolResult: result}, nil
	case "document":
		return d.decodeAnthropicDocument(obj)
	case "image", "video", "audio":
		return DecodeBase64MediaSource(PartKind(typ), obj["source"])
	default:
		// Blocks that only ever originate UPSTREAM are accepted and dropped.
		//
		// A client replaying conversation history sends back whatever the previous
		// assistant turn contained, per the Anthropic spec. Rejecting such a block
		// makes an ordinary multi-turn conversation fail on its second request,
		// with the fault appearing to be the client's — while it is in fact
		// returning exactly what it was given.
		//
		// Dropping is the only correct handling, not a shortcut: none of these has
		// any upstream representation. redacted_thinking is reasoning the provider
		// encrypted for itself and we cannot decrypt; server_tool_use and
		// web_search_tool_result describe a tool the PROVIDER ran on its own side,
		// so replaying them as our own function-call history would fabricate a call
		// the model never made here.
		if IsUpstreamOnlyAnthropicBlock(typ) {
			return CanonicalPart{Kind: PartUpstreamOnly}, nil
		}
		return CanonicalPart{}, fmt.Errorf("%w: %q", ErrUnknownContentType, typ)
	}
}

// decodeAnthropicDocument handles a document block whose source is not a
// content array (that form is expanded by decodeAnthropicContentDocument).
//
//   - source.type "text": plain text in source.data, mapped to a text part.
//   - every other source type (base64, and the refused url/file forms) goes
//     through DecodeBase64MediaSource unchanged.
//
// DecodeBase64MediaSource is deliberately not taught the inline forms: it also
// serves the Chat document block, whose protocol has no such source types.
//
// title and context are not injected into the text. Prefixing them would put
// words in the document the client never wrote; they are client-side metadata
// for citations, which this gateway does not produce.
func (d *Decoder) decodeAnthropicDocument(obj map[string]json.RawMessage) (CanonicalPart, error) {
	source, err := DecodeObject(obj["source"])
	if err != nil {
		return CanonicalPart{}, fmt.Errorf("%s source: %w", PartDocument, err)
	}
	if typ, _ := StringField(source, "type"); typ == "text" {
		text, ok := StringField(source, "data")
		if !ok {
			return CanonicalPart{}, fmt.Errorf("document text source requires string data")
		}
		if mediaType, _ := StringField(source, "media_type"); mediaType != "" {
			if parsed, _, err := mime.ParseMediaType(mediaType); err != nil || parsed != "text/plain" {
				return CanonicalPart{}, fmt.Errorf("document text source media_type must be text/plain, got %q", mediaType)
			}
		}
		return CanonicalPart{Kind: PartText, Text: text}, nil
	}
	return DecodeBase64MediaSource(PartDocument, obj["source"])
}

// decodeAnthropicContentDocument expands {type:"document", source:{type:
// "content", content:[...]}} into the decoded parts of that content array.
// ok is false for any other block, which then takes the normal path. The
// nested array is decoded by the same content decoder, so it accepts and
// rejects exactly what a message's own content would (url/file sources stay
// refused). No separator or title is inserted between the parts.
func (d *Decoder) decodeAnthropicContentDocument(raw json.RawMessage) ([]CanonicalPart, bool, error) {
	var block struct {
		Type   string          `json:"type"`
		Source json.RawMessage `json:"source"`
	}
	if json.Unmarshal(raw, &block) != nil || block.Type != "document" || len(block.Source) == 0 {
		return nil, false, nil
	}
	var source map[string]json.RawMessage
	if json.Unmarshal(block.Source, &source) != nil {
		return nil, false, nil
	}
	if typ, _ := StringField(source, "type"); typ != "content" {
		return nil, false, nil
	}
	content, ok := source["content"]
	if !ok {
		return nil, true, fmt.Errorf("document content source requires content")
	}
	parts, err := d.decodeAnthropicContent(content, "document content")
	if err != nil {
		return nil, true, err
	}
	return parts, true, nil
}

// IsUpstreamOnlyAnthropicBlock reports whether a block type is one the provider
// emits and a client may legitimately echo back, but which carries nothing this
// gateway can forward.
//
// The list is exact rather than a prefix/substring test: an unrecognised type must
// keep failing loudly. Silently dropping an unknown block would discard real user
// content — a client that mistypes "txt" would see its message vanish and get an
// answer to a question it did not ask, with no error anywhere.
func IsUpstreamOnlyAnthropicBlock(typ string) bool {
	switch typ {
	case "redacted_thinking",
		"server_tool_use",
		"web_search_tool_result",
		"code_execution_tool_result",
		"bash_code_execution_tool_result",
		"text_editor_code_execution_tool_result",
		"mcp_tool_use",
		"mcp_tool_result",
		"container_upload":
		return true
	default:
		return false
	}
}

func (d *Decoder) decodeAnthropicTools(raw json.RawMessage) ([]CanonicalTool, error) {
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
		name, _ := StringField(obj, "name")
		desc, _ := StringField(obj, "description")
		if customRaw, ok := obj["custom"]; ok {
			custom, err := DecodeObject(customRaw)
			if err != nil {
				return nil, fmt.Errorf("tool %d custom: %w", i, err)
			}
			if name == "" {
				name, _ = StringField(custom, "name")
			}
			if desc == "" {
				desc, _ = StringField(custom, "description")
			}
		}
		web := IsBuiltinWebSearchType(typ)
		if web {
			if err := d.hooks.validateWebSearchOptions(obj); err != nil {
				return nil, fmt.Errorf("tool %d: %w", i, err)
			}
			tools = append(tools, CanonicalTool{Type: typ, Name: name, Description: desc, WebSearch: true})
			continue
		}
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("tool %d: name is required", i)
		}
		var schema map[string]any
		if rawSchema, ok := obj["input_schema"]; ok {
			if err := DecodeMap(rawSchema, &schema, "input_schema"); err != nil {
				return nil, fmt.Errorf("tool %d: %w", i, err)
			}
		} else if customRaw, ok := obj["custom"]; ok {
			custom, _ := DecodeObject(customRaw)
			if rawSchema, ok := custom["input_schema"]; ok {
				if err := DecodeMap(rawSchema, &schema, "custom.input_schema"); err != nil {
					return nil, fmt.Errorf("tool %d: %w", i, err)
				}
			}
		}
		tools = append(tools, CanonicalTool{Type: typ, Name: name, Description: desc, InputSchema: schema})
	}
	return tools, nil
}
