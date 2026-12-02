// Adapted from narrafork-unified-gateway internal/antigravity/agcore/unsupported_fields.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide/internal/protocol"
)

// rejectUnsupportedClientFields is the S1–S7/S9 + B6 gate. It only reads obj and
// the already-decoded request; it never mutates either.
func rejectUnsupportedClientFields(obj map[string]json.RawMessage, request *CanonicalRequest) error {
	switch request.Protocol {
	case ProtocolOpenAIChat:
		return rejectUnsupportedChatFields(obj)
	case ProtocolOpenAIResponses:
		return rejectUnsupportedResponsesFields(obj)
	case ProtocolAnthropic:
		return rejectUnsupportedAnthropicFields(obj, request.Tools)
	}
	return nil
}

func rejectUnsupportedChatFields(obj map[string]json.RawMessage) error {

	if raw, ok := presentField(obj, "response_format"); ok {
		typ, err := formatType(raw, "response_format")
		if err != nil {
			return err
		}
		if typ != "text" {
			return structuredOutputError("response_format", typ)
		}
	}

	for _, key := range []string{"presence_penalty", "frequency_penalty", "seed"} {
		if raw, ok := presentField(obj, key); ok {
			value, err := numberField(raw, key)
			if err != nil {
				return err
			}
			if value != 0 {
				return fmt.Errorf("%s is not supported by %s: the upstream request has no field for it, so a non-zero value cannot be honoured; omit it or send 0", key, upstreamName)
			}
		}
	}

	if raw, ok := presentField(obj, "n"); ok {
		n, err := numberField(raw, "n")
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("n=%v is not supported by %s: only one choice is generated per request; omit n or send 1 and issue separate requests for more", n, upstreamName)
		}
	}

	if err := rejectLogprobs(obj); err != nil {
		return err
	}
	if raw, ok := presentField(obj, "top_logprobs"); ok {
		if err := rejectPositiveTopLogprobs(raw); err != nil {
			return err
		}
	}

	if _, ok := presentField(obj, "web_search_options"); ok {
		return fmt.Errorf("web_search_options is not supported by %s: search is only available as a standalone request declaring a web_search tool; remove web_search_options", upstreamName)
	}

	if raw, ok := presentField(obj, "logit_bias"); ok {
		var bias map[string]json.RawMessage
		if err := json.Unmarshal(raw, &bias); err != nil {
			return fmt.Errorf("logit_bias must be an object")
		}
		if len(bias) > 0 {
			return fmt.Errorf("logit_bias is not supported by %s: token-level biasing cannot be expressed upstream; remove logit_bias or send {}", upstreamName)
		}
	}
	if raw, ok := presentField(obj, "modalities"); ok {
		var modalities []string
		if err := json.Unmarshal(raw, &modalities); err != nil {
			return fmt.Errorf("modalities must be an array of strings")
		}
		for _, modality := range modalities {
			if strings.EqualFold(strings.TrimSpace(modality), "audio") {
				return fmt.Errorf("modalities %q is not supported by %s: audio output is not available; request [\"text\"] only", modality, upstreamName)
			}
		}
	}
	if _, ok := presentField(obj, "audio"); ok {
		return fmt.Errorf("audio is not supported by %s: audio output is not available; remove the audio parameters", upstreamName)
	}
	if _, ok := presentField(obj, "prediction"); ok {
		return fmt.Errorf("prediction is not supported by %s: predicted outputs cannot be expressed upstream; remove prediction", upstreamName)
	}
	return nil
}

func rejectUnsupportedResponsesFields(obj map[string]json.RawMessage) error {

	if raw, ok := presentField(obj, "text"); ok {
		text, err := protocol.DecodeObject(raw)
		if err != nil {
			return fmt.Errorf("text must be an object")
		}
		if formatRaw, ok := presentField(text, "format"); ok {
			typ, err := formatType(formatRaw, "text.format")
			if err != nil {
				return err
			}
			if typ != "text" {
				return structuredOutputError("text.format", typ)
			}
		}
	}

	if raw, ok := presentField(obj, "top_logprobs"); ok {
		if err := rejectPositiveTopLogprobs(raw); err != nil {
			return err
		}
	}
	if raw, ok := presentField(obj, "include"); ok {
		var include []string
		if err := json.Unmarshal(raw, &include); err != nil {
			return fmt.Errorf("include must be an array of strings")
		}
		for _, item := range include {
			if strings.TrimSpace(item) == "message.output_text.logprobs" {
				return fmt.Errorf("include %q is not supported by %s: token log probabilities are not returned; remove it from include", item, upstreamName)
			}
		}
	}

	if raw, ok := presentField(obj, "conversation"); ok {
		var id string
		if json.Unmarshal(raw, &id) != nil || strings.TrimSpace(id) != "" {
			return fmt.Errorf("conversation is not supported; send the complete input history")
		}
	}

	if raw, ok := presentField(obj, "background"); ok {
		var background bool
		if err := json.Unmarshal(raw, &background); err != nil {
			return fmt.Errorf("background must be boolean")
		}
		if background {
			return fmt.Errorf("background=true is not supported by %s: responses are not stored for later retrieval; omit background or send false and use stream", upstreamName)
		}
	}
	return nil
}

func rejectUnsupportedAnthropicFields(obj map[string]json.RawMessage, tools []CanonicalTool) error {

	if raw, ok := presentField(obj, "mcp_servers"); ok {
		var servers []json.RawMessage
		if err := json.Unmarshal(raw, &servers); err != nil {
			return fmt.Errorf("mcp_servers must be an array")
		}
		if len(servers) > 0 {
			return fmt.Errorf("mcp_servers is not supported by %s: remote MCP connections are not made upstream; declare the MCP tools as custom tools with input_schema and execute them client-side", upstreamName)
		}
	}

	if raw, ok := presentField(obj, "output_config"); ok {
		if config, err := protocol.DecodeObject(raw); err == nil {
			if formatRaw, ok := presentField(config, "format"); ok {
				typ, err := formatType(formatRaw, "output_config.format")
				if err != nil {
					return err
				}
				if typ != "text" {
					return structuredOutputError("output_config.format", typ)
				}
			}
		}
	}

	for _, tool := range tools {
		if isAnthropicClientDefinedToolType(tool) {
			continue
		}
		return fmt.Errorf("server-defined tool %q (type %q) is not supported by %s; declare it as a custom tool with input_schema", tool.Name, tool.Type, upstreamName)
	}
	return nil
}

// isAnthropicClientDefinedToolType reports whether a decoded Anthropic tool is
// one the client defines itself (or one of the built-ins this channel executes).
func isAnthropicClientDefinedToolType(tool CanonicalTool) bool {
	if tool.WebSearch || isImageGenerationTool(tool) {
		return true
	}
	switch strings.TrimSpace(tool.Type) {
	case "", "custom", "function":
		return true
	}
	return false
}

// claudeOutputConfigEfforts is the vocabulary accepted for output_config.effort.
// It matches the keys of claudeEffortBudgets (gemini_thinking.go); a value it
// does not know would otherwise be decoded and silently ignored.
var claudeOutputConfigEfforts = []string{"minimal", "low", "medium", "high", "xhigh"}

// applyAnthropicOutputConfigEffort is B14: Anthropic output_config.effort was
// preserved for Claude-family physical models but never read by any decoder.
//
// For Gemini the key never reaches here: the shared decoder strips it because
// the tier lives in the model ID. Non-Claude, non-Gemini models (gpt-oss) are
// left untouched — they have no budget table to map onto.
//
// The budget itself is chosen at encode time by claudeEffortThinkingBudget via
// CanonicalThinking.Effort, the same channel reasoning_effort uses (B1). An
// explicit budget_tokens still wins, and thinking.type=disabled stays disabled.
//
// Standalone web_search / image_gen intents are skipped: they refuse every
// generation control (validateIntentBoundary), so turning a previously ignored
// effort into Thinking there would convert working search requests into 400s.
func applyAnthropicOutputConfigEffort(obj map[string]json.RawMessage, request *CanonicalRequest, finalModel string, intent RequestIntent) error {
	if request.Protocol != ProtocolAnthropic || !isClaudeFamilyModel(finalModel) {
		return nil
	}
	if intent == IntentWebSearch || intent == IntentImageGen {
		return nil
	}
	raw, ok := presentField(obj, "output_config")
	if !ok {
		return nil
	}
	config, err := protocol.DecodeObject(raw)
	if err != nil {
		return fmt.Errorf("output_config must be an object")
	}
	effortRaw, ok := presentField(config, "effort")
	if !ok {
		return nil
	}
	var effort string
	if err := json.Unmarshal(effortRaw, &effort); err != nil {
		return fmt.Errorf("output_config.effort must be a string")
	}
	effort = strings.ToLower(strings.TrimSpace(effort))
	if effort == "" {
		return nil
	}
	if effort == "max" {

		effort = "xhigh"
	}
	known := false
	for _, candidate := range claudeOutputConfigEfforts {
		if effort == candidate {
			known = true
			break
		}
	}
	if !known {
		return fmt.Errorf("unsupported output_config.effort %q: %s accepts %s or max", effort, upstreamName, strings.Join(claudeOutputConfigEfforts, ", "))
	}
	if request.Thinking != nil && request.Thinking.Type == "disabled" {
		return nil
	}
	if !isClaudeThinkingModel(finalModel) && !isClaudeThinkingModel(request.Model) {

		return fmt.Errorf("output_config.effort is not supported by %s for model %q: it has no thinking capability; remove output_config.effort", upstreamName, finalModel)
	}
	if request.Thinking == nil {
		request.Thinking = &CanonicalThinking{Type: "enabled", Effort: effort}
		return nil
	}
	request.Thinking.Effort = effort
	return nil
}

func isClaudeFamilyModel(model string) bool {
	if descriptor, ok := ClaudeModelDescriptor(model); ok {
		return strings.EqualFold(descriptor.Family, "claude")
	}
	return strings.HasPrefix(normalizeModelID(model), "claude-")
}

// presentField returns the raw value only when the key exists and is not JSON
// null. Absent and null are both "not set".
func presentField(obj map[string]json.RawMessage, key string) (json.RawMessage, bool) {
	raw, ok := obj[key]
	if !ok {
		return nil, false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false
	}
	return raw, true
}

func formatType(raw json.RawMessage, field string) (string, error) {
	format, err := protocol.DecodeObject(raw)
	if err != nil {
		return "", fmt.Errorf("%s must be an object", field)
	}
	typ, ok := protocol.StringField(format, "type")
	if !ok || strings.TrimSpace(typ) == "" {
		return "", fmt.Errorf("%s.type is required", field)
	}
	return strings.TrimSpace(typ), nil
}

func structuredOutputError(field, typ string) error {
	return fmt.Errorf("%s type %q is not supported by %s: the upstream cannot guarantee structured (JSON/schema) output; remove %s and validate the text response client-side", field, typ, upstreamName, field)
}

func numberField(raw json.RawMessage, field string) (float64, error) {
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, fmt.Errorf("%s must be a number", field)
	}
	return value, nil
}

func rejectLogprobs(obj map[string]json.RawMessage) error {
	raw, ok := presentField(obj, "logprobs")
	if !ok {
		return nil
	}
	var enabled bool
	if err := json.Unmarshal(raw, &enabled); err != nil {
		return fmt.Errorf("logprobs must be boolean")
	}
	if enabled {
		return fmt.Errorf("logprobs=true is not supported by %s: token log probabilities are not returned; omit logprobs or send false", upstreamName)
	}
	return nil
}

func rejectPositiveTopLogprobs(raw json.RawMessage) error {
	n, err := numberField(raw, "top_logprobs")
	if err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("top_logprobs is not supported by %s: token log probabilities are not returned; omit top_logprobs or send 0", upstreamName)
	}
	return nil
}
