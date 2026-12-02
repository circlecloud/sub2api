// Adapted from narrafork-unified-gateway internal/antigravity/agcore/image_request_compat.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// normalizeCanonicalRequestForPhysicalModel returns the one wire-planning copy
// used after the final physical model and request intent are known. It never
// mutates the caller's request. Gemini request-level thinking preferences are
// ignored by physical-model policy; image_gen additionally removes generic
// client defaults and unrequested declarations that the standalone executor
// cannot represent.
func normalizeCanonicalRequestForPhysicalModel(request CanonicalRequest, physicalModel string, intent RequestIntent) (CanonicalRequest, RequestIntent, error) {
	if err := validateCanonicalParameters(request); err != nil {
		return CanonicalRequest{}, "", err
	}
	physicalModel = normalizeModelID(physicalModel)
	if intent == "" {
		intent = request.RequestIntent()
	}

	if IsImageModel(physicalModel) {
		switch intent {
		case IntentAgent, IntentImageGen:
			intent = IntentImageGen
		case IntentWebSearch, IntentCheckpoint:
			return CanonicalRequest{}, "", fmt.Errorf("request intent %q conflicts with image-capable physical model %q", intent, physicalModel)
		default:
			return CanonicalRequest{}, "", fmt.Errorf("unsupported request intent %q", intent)
		}
	}

	controlModel := physicalModel
	if intent == IntentWebSearch {
		controlModel = webSearchFallbackModel
	}
	normalized := canonicalRequestForPhysicalModel(request, controlModel)
	normalized.Intent = intent
	if intent != IntentImageGen || !IsImageModel(physicalModel) {
		if err := validateNonImageToolDefaults(normalized); err != nil {
			return CanonicalRequest{}, "", err
		}
		return normalized, intent, nil
	}

	if hasWebSearch(normalized.Tools) {
		return CanonicalRequest{}, "", errors.New("image_gen conflicts with built-in web_search; send image generation and web search as separate requests")
	}
	if err := validateImageToolChoice(normalized.ToolChoice); err != nil {
		return CanonicalRequest{}, "", err
	}
	imageConfig, err := mergedImageConfigForRequest(normalized)
	if err != nil {
		return CanonicalRequest{}, "", err
	}
	normalized.ImageConfig = imageConfig

	normalized.Tools = nil
	normalized.ToolChoice = nil
	normalized.ParallelToolCalls = nil
	normalized.MaxOutputTokens = 0
	normalized.Temperature = nil
	normalized.TopP = nil
	normalized.TopK = nil
	normalized.StopSequences = nil
	normalized.Thinking = nil
	normalized.Reasoning = nil
	return normalized, intent, nil
}

func mergedImageConfigForRequest(request CanonicalRequest) (*GeminiImageConfig, error) {
	var merged *GeminiImageConfig
	if request.ImageConfig != nil {
		copyConfig := *request.ImageConfig
		merged = &copyConfig
	}
	for _, tool := range request.Tools {
		if tool.ImageConfig == nil {
			continue
		}
		if err := validateImageConfig(tool.ImageConfig); err != nil {
			return nil, fmt.Errorf("image tool configuration: %w", err)
		}
		if merged == nil {
			merged = &GeminiImageConfig{}
		}
		if err := mergeImageConfig(merged, tool.ImageConfig); err != nil {
			return nil, fmt.Errorf("image tool configuration: %w", err)
		}
	}
	if err := validateImageConfig(merged); err != nil {
		return nil, err
	}
	return merged, nil
}

func validateNonImageToolDefaults(request CanonicalRequest) error {
	if request.ParallelToolCalls != nil && !*request.ParallelToolCalls {
		return errors.New("parallel_tool_calls=false is not supported by Antigravity")
	}
	if request.ToolChoice != nil && request.ToolChoice.DisableParallelToolUse {
		return errors.New("tool_choice.disable_parallel_tool_use is not supported")
	}
	return nil
}

func validateImageToolChoice(choice *CanonicalToolChoice) error {
	if choice == nil {
		return nil
	}
	if strings.TrimSpace(choice.Name) != "" {
		return fmt.Errorf("image_gen cannot force function execution: named function %q was requested", choice.Name)
	}
	switch strings.ToUpper(strings.TrimSpace(choice.Mode)) {
	case "", "AUTO", "NONE", "VALIDATED":
		return nil
	case "ANY", "REQUIRED":
		return fmt.Errorf("image_gen cannot force function execution with tool_choice %q", choice.Mode)
	default:
		return fmt.Errorf("image_gen does not support tool_choice mode %q", choice.Mode)
	}
}

func validateImageTopLevelParameters(obj map[string]json.RawMessage) error {
	for _, key := range []string{
		"size", "quality", "background", "output_format", "output_compression",
		"partial_images", "moderation", "input_fidelity", "n", "response_format", "style",
	} {
		if _, exists := obj[key]; exists {
			return fmt.Errorf("image parameter %s is not supported here; use aspect_ratio/image_size or the Responses image tool size", key)
		}
	}
	return nil
}
