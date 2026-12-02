// Adapted from narrafork-unified-gateway internal/shared/protocol/decode.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.

package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
)

// DecodeClientRequest auto-detects and strictly decodes Anthropic Messages,
// OpenAI Chat Completions, or OpenAI Responses input.
func (d *Decoder) DecodeClientRequest(body []byte) (*CanonicalRequest, error) {
	obj, err := DecodeObject(body)
	if err != nil {
		return nil, err
	}
	protocol, err := DetectClientProtocol(obj)
	if err != nil {
		return nil, err
	}
	return d.DecodeClientRequestAs(protocol, body)
}

// DecodeClientRequestAs is the explicit variant for HTTP routes that already know
// their endpoint. With no physical-model hint, the body's own model is used to
// decide whether request-level thinking controls must be stripped.
func (d *Decoder) DecodeClientRequestAs(protocol ClientProtocol, body []byte) (*CanonicalRequest, error) {
	return d.DecodeClientRequestAsForModel(protocol, body, "")
}

// DecodeClientRequestAsForModel decodes one client protocol using the final
// upstream physical model as a semantic hint.
//
// An upstream may carry its thinking tier in the physical model ID, in which case
// top-level client controls are removed before any protocol-specific parser can
// reject disabled, malformed or unknown values (Hooks.StripRequestThinkingControls).
// The removal is deliberately shallow: historical reasoning/thought blocks and
// their signatures inside messages/input remain byte-for-byte available to the
// normal history decoders.
func (d *Decoder) DecodeClientRequestAsForModel(protocol ClientProtocol, body []byte, physicalModel string) (*CanonicalRequest, error) {
	obj, err := DecodeObject(body)
	if err != nil {
		return nil, err
	}
	if d.hooks.StripRequestThinkingControls != nil {
		modelForControls := strings.TrimSpace(physicalModel)
		if modelForControls == "" {
			modelForControls, _ = StringField(obj, "model")
		}
		if d.hooks.StripRequestThinkingControls(modelForControls) {
			obj = withoutRequestThinkingControls(obj)
		}
	}

	var request *CanonicalRequest
	switch NormalizeProtocol(protocol) {
	case ProtocolAnthropic:
		request, err = d.decodeAnthropic(obj)
	case ProtocolOpenAIChat:
		request, err = d.decodeOpenAIChat(obj)
	case ProtocolOpenAIResponses:
		request, err = d.decodeOpenAIResponses(obj)
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedClientProtocol, protocol)
	}
	if err != nil {
		return nil, err
	}
	finalModel := d.hooks.resolvePhysicalModel(request.Model, physicalModel)
	if err := d.decodeRequestExtensions(obj, request, finalModel); err != nil {
		return nil, err
	}
	if err := ValidateToolHistory(request); err != nil {
		return nil, err
	}
	if d.hooks.Finalize != nil {
		if err := d.hooks.Finalize(obj, request, finalModel); err != nil {
			return nil, err
		}
	}
	return request, nil
}

// DecodeAnthropicRequest decodes an Anthropic Messages body.
func (d *Decoder) DecodeAnthropicRequest(body []byte) (*CanonicalRequest, error) {
	return d.DecodeClientRequestAs(ProtocolAnthropic, body)
}

// DecodeOpenAIChatRequest decodes an OpenAI Chat Completions body.
func (d *Decoder) DecodeOpenAIChatRequest(body []byte) (*CanonicalRequest, error) {
	return d.DecodeClientRequestAs(ProtocolOpenAIChat, body)
}

// DecodeOpenAIResponsesRequest decodes an OpenAI Responses body.
func (d *Decoder) DecodeOpenAIResponsesRequest(body []byte) (*CanonicalRequest, error) {
	return d.DecodeClientRequestAs(ProtocolOpenAIResponses, body)
}

func withoutRequestThinkingControls(obj map[string]json.RawMessage) map[string]json.RawMessage {
	clean := make(map[string]json.RawMessage, len(obj))
	for key, value := range obj {
		switch key {
		case "thinking", "reasoning", "reasoning_effort":
			continue
		case "output_config":
			if stripped, keep := withoutOutputConfigThinkingControls(value); keep {
				clean[key] = stripped
			}
		default:
			clean[key] = value
		}
	}
	return clean
}

func withoutOutputConfigThinkingControls(raw json.RawMessage) (json.RawMessage, bool) {
	var outputConfig map[string]json.RawMessage
	if json.Unmarshal(raw, &outputConfig) != nil || outputConfig == nil {
		// The current protocol decoders do not interpret output_config as a whole.
		// Preserve a malformed/non-object value so this exception does not silently
		// discard a future non-thinking field or change normal validation.
		return raw, true
	}
	for _, key := range []string{"effort", "reasoning_effort", "thinking", "budget_tokens", "thinking_budget"} {
		delete(outputConfig, key)
	}
	if len(outputConfig) == 0 {
		return nil, false
	}
	stripped, err := json.Marshal(outputConfig)
	if err != nil {
		return raw, true
	}
	return stripped, true
}

// NormalizeProtocol maps the spellings routes use onto the canonical constants,
// returning "" for a value that identifies no supported protocol.
func NormalizeProtocol(protocol ClientProtocol) ClientProtocol {
	switch strings.ToLower(strings.TrimSpace(string(protocol))) {
	case "anthropic", "claude", "messages":
		return ProtocolAnthropic
	case "openai_chat", "openai-chat", "chat", "chat_completions", "completions":
		return ProtocolOpenAIChat
	case "openai_responses", "openai-responses", "responses":
		return ProtocolOpenAIResponses
	default:
		return ""
	}
}

// DetectClientProtocol infers the wire protocol from the decoded top-level object.
func DetectClientProtocol(obj map[string]json.RawMessage) (ClientProtocol, error) {
	_, hasMessages := obj["messages"]
	_, hasInput := obj["input"]
	_, hasInstructions := obj["instructions"]
	if hasMessages && (hasInput || hasInstructions) {
		return "", fmt.Errorf("%w: messages conflicts with input/instructions", ErrUnsupportedClientProtocol)
	}
	if hasInput || hasInstructions {
		return ProtocolOpenAIResponses, nil
	}
	if !hasMessages {
		return "", fmt.Errorf("%w: expected messages or input", ErrUnsupportedClientProtocol)
	}
	// Anthropic-only top-level fields. A minimal Anthropic body is still decodable
	// through DecodeAnthropicRequest; auto-detection defaults to the OpenAI shape
	// because both protocols permit model+messages.
	for _, key := range []string{"anthropic_version", "thinking", "system"} {
		if _, ok := obj[key]; ok {
			return ProtocolAnthropic, nil
		}
	}
	if rawTools, ok := obj["tools"]; ok && looksLikeAnthropicTools(rawTools) {
		return ProtocolAnthropic, nil
	}
	return ProtocolOpenAIChat, nil
}

func looksLikeAnthropicTools(raw json.RawMessage) bool {
	var tools []json.RawMessage
	if json.Unmarshal(raw, &tools) != nil {
		return false
	}
	for _, rawTool := range tools {
		var obj map[string]json.RawMessage
		if json.Unmarshal(rawTool, &obj) != nil {
			continue
		}
		if _, ok := obj["input_schema"]; ok {
			return true
		}
		if typ, ok := StringField(obj, "type"); ok && typ == "custom" {
			return true
		}
	}
	return false
}
