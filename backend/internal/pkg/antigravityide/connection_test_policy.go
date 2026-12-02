package antigravityide

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ConnectionTestPolicy carries trusted, already prepared connection-test fields.
// It is supplied only as a Go argument, never decoded from client metadata.
// A nil policy preserves ordinary IDE encoding; nil system/tool fields are omitted.
// GenerationConfig is the complete final configuration, not a set of overrides.
type ConnectionTestPolicy struct {
	GenerationConfig  *GeminiGenerationConfig
	SystemInstruction *GeminiContent
	ToolConfig        *GeminiToolConfig
}

// The default test builder omits an empty system role. Keep that prepared shape
// without changing GeminiContent's ordinary IDE serialization.
type connectionTestSystemInstruction struct {
	Role  string       `json:"role,omitempty"`
	Parts []GeminiPart `json:"parts"`
}

func connectionTestSystem(system *GeminiContent) *connectionTestSystemInstruction {
	if system == nil {
		return nil
	}
	return &connectionTestSystemInstruction{Role: system.Role, Parts: system.Parts}
}

func marshalConnectionTestRequest(envelope *V1InternalRequest) ([]byte, error) {
	type testRequest struct {
		GeminiRequest
		SystemInstruction *connectionTestSystemInstruction `json:"systemInstruction,omitempty"`
	}
	return json.Marshal(struct {
		*V1InternalRequest
		Request testRequest `json:"request"`
	}{V1InternalRequest: envelope, Request: testRequest{
		GeminiRequest: envelope.Request, SystemInstruction: connectionTestSystem(envelope.Request.SystemInstruction),
	}})
}

// validateConnectionTestPolicy checks hard limits before selecting the prepared
// configuration instead of ordinary generation planning. Registry defaults are
// not requirements: an unrequested thinking configuration stays absent.
func validateConnectionTestPolicy(policy *ConnectionTestPolicy, model string, intent RequestIntent, descriptor *ModelDescriptor) error {
	if policy == nil {
		return nil
	}
	fail := func(format string, args ...any) error {
		return fmt.Errorf("connection test policy for model %q: %s", model, fmt.Sprintf(format, args...))
	}
	if intent != IntentAgent && intent != IntentImageGen {
		return fail("request intent %q is not supported", intent)
	}
	config := policy.GenerationConfig
	if config == nil {
		return fail("generationConfig is required")
	}
	if config.MaxOutputTokens < 0 || (intent != IntentImageGen && config.MaxOutputTokens == 0) {
		return fail("generationConfig.maxOutputTokens must be positive for text and non-negative for images")
	}
	if descriptor != nil {
		family := strings.ToLower(strings.TrimSpace(descriptor.Family))
		if family != "" && ((isGeminiPhysicalModel(model) && family != "gemini") || (strings.HasPrefix(normalizeModelID(model), "claude-") && family != "claude")) {
			return fail("descriptor family %q conflicts with physical model", descriptor.Family)
		}
	}
	limit, err := requestModelMaxOutputLimit(model, descriptor)
	if err != nil {
		return fail("%s", err)
	}
	if config.MaxOutputTokens > limit {
		return fail("generationConfig.maxOutputTokens %d exceeds model limit %d", config.MaxOutputTokens, limit)
	}
	parameters := CanonicalRequest{Temperature: config.Temperature, TopP: config.TopP, TopK: config.TopK, StopSequences: config.StopSequences, ImageConfig: config.ImageConfig}
	if err := validateCanonicalParameters(parameters); err != nil {
		return fail("generationConfig: %s", err)
	}
	if IsGeminiReasoningModel(model) && (config.Temperature != nil || config.TopP != nil || config.TopK != nil) {
		return fail("sampling controls are not supported by this physical reasoning model")
	}
	if config.CandidateCount < 0 {
		return fail("generationConfig.candidateCount must be non-negative")
	}
	if intent != IntentImageGen && (config.ImageConfig != nil || len(config.ResponseModalities) > 0 || config.CandidateCount != 0) {
		return fail("image generation fields require image_gen intent")
	}
	if intent == IntentImageGen {
		if !IsImageModel(model) {
			return fail("image_gen requires an image model")
		}
		if config.ThinkingConfig != nil {
			return fail("thinking is not supported by the image generation operation")
		}
	}
	if err := validateConnectionTestThinking(config, model, descriptor); err != nil {
		return fail("%s", err)
	}
	if system := policy.SystemInstruction; system != nil {
		for _, part := range system.Parts {
			if part.InlineData != nil || part.FunctionCall != nil || part.FunctionResponse != nil || part.Thought || part.ThoughtSignature != "" || len(part.extraFields) > 0 {
				return fail("systemInstruction supports text only")
			}
		}
	}
	if tool := policy.ToolConfig; tool != nil && tool.FunctionCallingConfig != nil {
		if !validFunctionCallingMode(tool.FunctionCallingConfig.Mode) {
			return fail("toolConfig.functionCallingConfig.mode is invalid")
		}
	}
	if _, err := json.Marshal(policy); err != nil {
		return fail("prepared fields cannot be encoded as JSON")
	}
	return nil
}

func validateConnectionTestThinking(config *GeminiGenerationConfig, model string, descriptor *ModelDescriptor) error {
	thinking := config.ThinkingConfig
	if thinking == nil {
		return nil
	}
	capable := false
	if isGeminiPhysicalModel(model) {
		var err error
		capable, _, err = resolveGeminiThinkingCapability(model, descriptor)
		if err != nil {
			return err
		}
	} else if descriptor != nil {
		capable = descriptor.ThinkingCapable
	} else if known, ok := StaticModelDescriptor(model); ok {
		capable = known.ThinkingCapable
	}
	level := strings.ToUpper(strings.TrimSpace(thinking.ThinkingLevel))
	modelLevel := thinkingLevelForModel(model, descriptor)
	if !capable && modelLevel == "" && (thinking.IncludeThoughts || thinking.ThinkingBudget != 0 || level != "") {
		return fmt.Errorf("thinking is not supported by credential model")
	}
	if level != "" {
		switch level {
		case ThinkingLevelLow, ThinkingLevelMedium, ThinkingLevelHigh, ThinkingLevelXHigh:
		default:
			return fmt.Errorf("thinkingLevel is invalid")
		}
		if thinking.ThinkingBudget != 0 || modelLevel == "" || level != modelLevel {
			return fmt.Errorf("thinkingLevel conflicts with physical model tier or thinkingBudget")
		}
		return nil
	}
	if modelLevel != "" {
		return fmt.Errorf("physical model requires thinkingLevel rather than thinkingBudget")
	}
	if thinking.ThinkingBudget < GeminiDynamicThinkingBudget || thinking.ThinkingBudget > GeminiMaxThinkingBudgetTokens {
		return fmt.Errorf("thinkingBudget is outside the upstream range")
	}
	if thinking.ThinkingBudget > 0 && thinking.ThinkingBudget >= config.MaxOutputTokens {
		return fmt.Errorf("thinkingBudget must be less than maxOutputTokens; the prepared budget will not be expanded")
	}
	return nil
}
