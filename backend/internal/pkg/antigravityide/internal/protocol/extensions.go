// Adapted from narrafork-unified-gateway internal/shared/protocol/extensions.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.

package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// decodeRequestExtensions applies shared client controls after protocol decoding.
// Unknown optional fields are tolerated, but implemented controls are validated.
func (d *Decoder) decodeRequestExtensions(obj map[string]json.RawMessage, r *CanonicalRequest, finalPhysicalModel string) error {
	if raw, exists := obj["previous_response_id"]; exists && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		previous, ok := StringField(obj, "previous_response_id")
		if !ok || previous != "" {
			return errors.New("previous_response_id is not supported; send the complete input history")
		}
	}
	if raw, exists := obj["metadata"]; exists && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		metadata, err := DecodeObject(raw)
		if err != nil {
			return fmt.Errorf("metadata: %w", err)
		}
		r.Metadata = metadata
	}
	for _, key := range []string{"stop_sequences", "stop"} {
		if raw, exists := obj[key]; exists && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			stops, err := decodeStopSequences(raw, key)
			if err != nil {
				return err
			}
			r.StopSequences = append(r.StopSequences, stops...)
		}
	}
	if raw, exists := obj["tool_choice"]; exists {
		choice, err := decodeCanonicalToolChoice(raw)
		if err != nil {
			return err
		}
		r.ToolChoice = choice
	}
	if raw, exists := obj["parallel_tool_calls"]; exists {
		var allow bool
		if err := json.Unmarshal(raw, &allow); err != nil {
			return errors.New("parallel_tool_calls must be boolean")
		}
		r.ParallelToolCalls = &allow
	}
	if _, exists := obj["max_tool_calls"]; exists {
		return fmt.Errorf("max_tool_calls is not supported by %s", d.hooks.upstreamName())
	}
	if raw, exists := obj["reasoning_effort"]; exists && r.Thinking == nil {
		wrapped, _ := json.Marshal(map[string]json.RawMessage{"effort": raw})
		thinking, err := decodeResponsesReasoning(wrapped)
		if err != nil {
			return err
		}
		r.Thinking = thinking
	}
	config, err := d.DecodeImageConfigExtensions(obj, false)
	if err != nil {
		return err
	}
	r.ImageConfig = config
	for _, tool := range r.Tools {
		if tool.ImageConfig != nil {
			if r.ImageConfig == nil {
				r.ImageConfig = &ImageConfig{}
			}
			if err := MergeImageConfig(r.ImageConfig, tool.ImageConfig); err != nil {
				return err
			}
		}
	}
	if explicit, present, err := decodeExplicitRequestIntent(obj); err != nil {
		return err
	} else if present {
		r.Intent = explicit
	}
	if d.hooks.isImageModel(finalPhysicalModel) && (r.Intent == IntentAgent || r.Intent == IntentImageGen) {
		if err := d.decodeWrappedGenerationDefaults(obj, r); err != nil {
			return err
		}
	}
	return d.ValidateParameters(*r)
}

func decodeStopSequences(raw json.RawMessage, field string) ([]string, error) {
	var stops []string
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte(`"`)) {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, err
		}
		stops = []string{text}
	} else if err := json.Unmarshal(raw, &stops); err != nil {
		return nil, fmt.Errorf("%s must be a string or string array", field)
	}
	for _, stop := range stops {
		if stop == "" {
			return nil, fmt.Errorf("%s must not contain empty strings", field)
		}
	}
	return stops, nil
}

// decodeWrappedGenerationDefaults reads sampling defaults out of a wrapped
// generation_config, refusing any control that is also set at the top level: two
// sources for one value have no defined precedence.
func (d *Decoder) decodeWrappedGenerationDefaults(obj map[string]json.RawMessage, r *CanonicalRequest) error {
	raw, wrapperKey, exists, err := UniqueRawField(obj, "generation_config", "generationConfig")
	if err != nil || !exists {
		return err
	}
	wrapper, err := DecodeObject(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", wrapperKey, err)
	}
	if err := d.ValidateGenerationConfigObjectKeys(wrapper, true); err != nil {
		return fmt.Errorf("%s: %w", wrapperKey, err)
	}

	if raw, key, ok, err := UniqueRawField(wrapper,
		"max_tokens", "maxTokens", "max_completion_tokens", "maxCompletionTokens", "max_output_tokens", "maxOutputTokens"); err != nil {
		return fmt.Errorf("%s: %w", wrapperKey, err)
	} else if ok {
		if HasAnyRawField(obj, "max_tokens", "max_completion_tokens", "max_output_tokens") || r.MaxOutputTokens != 0 {
			return fmt.Errorf("%s.%s conflicts with top-level max output tokens", wrapperKey, key)
		}
		if err := DecodeInt(raw, &r.MaxOutputTokens, wrapperKey+"."+key); err != nil {
			return err
		}
		if r.MaxOutputTokens <= 0 {
			return fmt.Errorf("%s.%s must be positive", wrapperKey, key)
		}
	}
	if raw, key, ok, err := UniqueRawField(wrapper, "temperature"); err != nil {
		return fmt.Errorf("%s: %w", wrapperKey, err)
	} else if ok {
		if _, exists := obj["temperature"]; exists || r.Temperature != nil {
			return fmt.Errorf("%s.%s conflicts with top-level temperature", wrapperKey, key)
		}
		var value float64
		if err := json.Unmarshal(raw, &value); err != nil {
			return fmt.Errorf("%s.%s must be a number: %w", wrapperKey, key, err)
		}
		r.Temperature = &value
	}
	if raw, key, ok, err := UniqueRawField(wrapper, "top_p", "topP"); err != nil {
		return fmt.Errorf("%s: %w", wrapperKey, err)
	} else if ok {
		if _, exists := obj["top_p"]; exists || r.TopP != nil {
			return fmt.Errorf("%s.%s conflicts with top-level top_p", wrapperKey, key)
		}
		var value float64
		if err := json.Unmarshal(raw, &value); err != nil {
			return fmt.Errorf("%s.%s must be a number: %w", wrapperKey, key, err)
		}
		r.TopP = &value
	}
	if raw, key, ok, err := UniqueRawField(wrapper, "top_k", "topK"); err != nil {
		return fmt.Errorf("%s: %w", wrapperKey, err)
	} else if ok {
		if _, exists := obj["top_k"]; exists || r.TopK != nil {
			return fmt.Errorf("%s.%s conflicts with top-level top_k", wrapperKey, key)
		}
		var value int
		if err := DecodeInt(raw, &value, wrapperKey+"."+key); err != nil {
			return err
		}
		r.TopK = &value
	}
	if raw, key, ok, err := UniqueRawField(wrapper, "stop", "stop_sequences", "stopSequences"); err != nil {
		return fmt.Errorf("%s: %w", wrapperKey, err)
	} else if ok {
		if HasAnyRawField(obj, "stop", "stop_sequences") {
			return fmt.Errorf("%s.%s conflicts with top-level stop sequences", wrapperKey, key)
		}
		stops, err := decodeStopSequences(raw, wrapperKey+"."+key)
		if err != nil {
			return err
		}
		r.StopSequences = append(r.StopSequences, stops...)
	}
	return nil
}

func decodeExplicitRequestIntent(obj map[string]json.RawMessage) (RequestIntent, bool, error) {
	var selected RequestIntent
	var selectedKey string
	for _, key := range []string{"request_type", "requestType", "intent"} {
		if _, exists := obj[key]; !exists {
			continue
		}
		value, ok := StringField(obj, key)
		if !ok {
			return "", false, fmt.Errorf("%s must be a string", key)
		}
		intent := RequestIntent(value)
		switch intent {
		case IntentAgent, IntentCheckpoint, IntentImageGen, IntentWebSearch:
		default:
			return "", false, fmt.Errorf("unsupported request intent %q", value)
		}
		if selectedKey != "" && selected != intent {
			return "", false, fmt.Errorf("conflicting request intent fields %s=%q and %s=%q", selectedKey, selected, key, intent)
		}
		selected = intent
		selectedKey = key
	}
	return selected, selectedKey != "", nil
}

func decodeCanonicalToolChoice(raw json.RawMessage) (*CanonicalToolChoice, error) {
	var value string
	if json.Unmarshal(raw, &value) == nil {
		switch value {
		case "auto":
			return &CanonicalToolChoice{Mode: "AUTO"}, nil
		case "none":
			return &CanonicalToolChoice{Mode: "NONE"}, nil
		case "required", "any":
			return &CanonicalToolChoice{Mode: "ANY"}, nil
		default:
			return nil, fmt.Errorf("unsupported tool_choice %q", value)
		}
	}
	obj, err := DecodeObject(raw)
	if err != nil {
		return nil, fmt.Errorf("tool_choice: %w", err)
	}
	disableParallel, _, err := OptionalBool(obj, "disable_parallel_tool_use")
	if err != nil {
		return nil, err
	}
	typ, _ := StringField(obj, "type")
	var choice *CanonicalToolChoice
	switch typ {
	case "auto":
		choice = &CanonicalToolChoice{Mode: "AUTO"}
	case "none":
		choice = &CanonicalToolChoice{Mode: "NONE"}
	case "any", "required":
		choice = &CanonicalToolChoice{Mode: "ANY"}
	case "tool", "function":
		name, _ := StringField(obj, "name")
		if fn, exists := obj["function"]; exists {
			nested, err := DecodeObject(fn)
			if err != nil {
				return nil, err
			}
			name, _ = StringField(nested, "name")
		}
		if name == "" {
			return nil, errors.New("tool_choice function name is required")
		}
		choice = &CanonicalToolChoice{Mode: "ANY", Name: name}
	default:
		return nil, fmt.Errorf("unsupported tool_choice type %q", typ)
	}
	choice.DisableParallelToolUse = disableParallel
	return choice, nil
}

// ValidateParameters checks the sampling ranges shared by all three protocols,
// plus the image config against the upstream's own accepted values.
func (d *Decoder) ValidateParameters(r CanonicalRequest) error {
	return ValidateParameters(r, d.hooks.ValidateImageConfig)
}

// ValidateParameters is the decoder-free form, for a channel that needs the same
// check from code the decoder itself calls into. Routing such a caller through a
// Decoder value would create an initialization cycle (the decoder's own hooks
// reach that code), while duplicating the range checks would let the two copies
// drift. validateImageConfig may be nil, meaning any client value is accepted.
func ValidateParameters(r CanonicalRequest, validateImageConfig func(*ImageConfig) error) error {
	if r.MaxOutputTokens < 0 {
		return errors.New("max output tokens must be positive when supplied")
	}
	if r.Temperature != nil && (*r.Temperature < 0 || *r.Temperature > 2) {
		return errors.New("temperature must be between 0 and 2")
	}
	if r.TopP != nil && (*r.TopP < 0 || *r.TopP > 1) {
		return errors.New("top_p must be between 0 and 1")
	}
	if r.TopK != nil && *r.TopK <= 0 {
		return errors.New("top_k must be positive")
	}
	for _, stop := range r.StopSequences {
		if stop == "" {
			return errors.New("stop sequences must not contain empty strings")
		}
	}
	if validateImageConfig != nil {
		if err := validateImageConfig(r.ImageConfig); err != nil {
			return err
		}
	}
	return nil
}

func requireModel(obj map[string]json.RawMessage, dst *string) error {
	model, ok := StringField(obj, "model")
	if !ok || strings.TrimSpace(model) == "" {
		return fmt.Errorf("model is required")
	}
	*dst = model
	return nil
}

func decodeCommonGenerationFields(obj map[string]json.RawMessage, r *CanonicalRequest, maxKey string) error {
	if raw, ok := obj[maxKey]; ok {
		if err := DecodeInt(raw, &r.MaxOutputTokens, maxKey); err != nil {
			return err
		}
		if r.MaxOutputTokens <= 0 {
			return fmt.Errorf("%s must be positive", maxKey)
		}
	}
	if raw, ok := obj["temperature"]; ok {
		var v float64
		if err := json.Unmarshal(raw, &v); err != nil {
			return fmt.Errorf("temperature must be a number: %w", err)
		}
		r.Temperature = &v
	}
	if raw, ok := obj["top_p"]; ok {
		var v float64
		if err := json.Unmarshal(raw, &v); err != nil {
			return fmt.Errorf("top_p must be a number: %w", err)
		}
		r.TopP = &v
	}
	if raw, ok := obj["top_k"]; ok {
		var v int
		if err := DecodeInt(raw, &v, "top_k"); err != nil {
			return err
		}
		r.TopK = &v
	}
	return nil
}

// decodeThinking reads the Anthropic thinking configuration.
func decodeThinking(raw json.RawMessage) (*CanonicalThinking, error) {
	obj, err := DecodeObject(raw)
	if err != nil {
		return nil, fmt.Errorf("thinking must be an object: %w", err)
	}
	typ, ok := StringField(obj, "type")
	if !ok || (typ != "enabled" && typ != "adaptive" && typ != "disabled") {
		return nil, fmt.Errorf("unsupported thinking type %q", typ)
	}
	result := &CanonicalThinking{Type: typ}
	if budgetRaw, ok := obj["budget_tokens"]; ok {
		if err := DecodeInt(budgetRaw, &result.BudgetTokens, "budget_tokens"); err != nil {
			return nil, err
		}
		if result.BudgetTokens < -1 {
			return nil, fmt.Errorf("budget_tokens must be -1 or non-negative")
		}
		if typ == "disabled" && result.BudgetTokens != 0 {
			return nil, fmt.Errorf("disabled thinking cannot carry a non-zero budget")
		}
	}
	return result, nil
}

// decodeResponsesReasoning maps a Responses reasoning object onto the IR. A
// summary-only preference does not select a thinking tier, so it yields nil.
func decodeResponsesReasoning(raw json.RawMessage) (*CanonicalThinking, error) {
	obj, err := DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	effort, _ := StringField(obj, "effort")
	if effort == "" {
		return nil, nil
	}
	switch effort {
	case "none":
		return &CanonicalThinking{Type: "disabled", Effort: effort}, nil
	case "minimal", "low", "medium", "high", "xhigh":
		return &CanonicalThinking{Type: "enabled", Effort: effort}, nil
	default:
		return nil, fmt.Errorf("unsupported reasoning.effort %q", effort)
	}
}
