// Adapted from narrafork-unified-gateway internal/antigravity/agcore/gemini_thinking.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"errors"
	"fmt"
	"strings"
)

// ErrGeminiModelCapability marks an invalid provider-side Gemini capability.
// Callers should treat it as an unavailable model/credential (503), not as a
// malformed client request (400).
var ErrGeminiModelCapability = errors.New("invalid Gemini model capability")

// fixedGeminiPhysicalTierBudgets lists physical tier IDs whose numeric
// thinkingBudget is an immutable protocol fact. It is empty today: the 3.8
// Flash tiers moved to thinkingLevel (AGCAP-20261102-B, see
// geminiModelDescriptors) and every remaining tiered family is a level model.
// Do not infer a tier from an arbitrary -low/-medium/-high suffix.
var fixedGeminiPhysicalTierBudgets = map[string]int{}

// thinkingLevelForModel returns the captured thinkingLevel for a level model
// (gemini-4-argon-*, gemini-3.8-flash-*, claude-*-5-5-*). The shipped descriptor wins over a live
// one for the same reason fixed budget tiers do: the level is the tier in the
// model ID, a protocol fact a registry refresh must not rewrite. A live
// descriptor may still supply a level for an ID this build does not know.
func thinkingLevelForModel(physicalModel string, descriptor *ModelDescriptor) string {
	if static, ok := StaticModelDescriptor(normalizeModelID(physicalModel)); ok && static.ThinkingLevel != "" {
		return static.ThinkingLevel
	}
	if descriptor != nil {
		return strings.ToUpper(strings.TrimSpace(descriptor.ThinkingLevel))
	}
	return ""
}

type geminiGenerationPlan struct {
	maxOutputTokens int
	thinkingConfig  *GeminiThinkingConfig
}

func isGeminiPhysicalModel(model string) bool {
	return strings.HasPrefix(normalizeModelID(model), "gemini-")
}

func fixedGeminiPhysicalTierBudget(model string) (int, bool) {
	budget, ok := fixedGeminiPhysicalTierBudgets[normalizeModelID(model)]
	return budget, ok
}

func requestModelMaxOutputLimit(physicalModel string, descriptor *ModelDescriptor) (int, error) {
	if descriptor != nil {
		if descriptor.MaxOutputTokens < 0 {
			if isGeminiPhysicalModel(physicalModel) {
				return 0, fmt.Errorf("%w: physical model %q has negative max output limit %d", ErrGeminiModelCapability, physicalModel, descriptor.MaxOutputTokens)
			}
			return 0, errors.New("credential model max output tokens must not be negative")
		}
		if descriptor.MaxOutputTokens > 0 {
			return descriptor.MaxOutputTokens, nil
		}
	}
	limit := maxOutputTokensLimit(physicalModel)
	if limit <= 0 {
		if isGeminiPhysicalModel(physicalModel) {
			return 0, fmt.Errorf("%w: physical model %q has no positive max output limit", ErrGeminiModelCapability, physicalModel)
		}
		return 0, fmt.Errorf("physical model %q has no positive max output limit", physicalModel)
	}
	return limit, nil
}

// resolveGeminiThinkingCapability returns only confirmed capability facts. The
// named physical Flash tiers above are immutable protocol choices; a live
// descriptor may refine their output limit and enum, but cannot turn thinking
// off or change low/medium/high into a different budget. Other Gemini models use
// a live descriptor when present, then explicit shipped registry facts. Unknown
// Gemini IDs do not inherit a guessed family-wide tier.
func resolveGeminiThinkingCapability(physicalModel string, descriptor *ModelDescriptor) (capable bool, budget int, err error) {
	physicalModel = normalizeModelID(physicalModel)
	if !isGeminiPhysicalModel(physicalModel) {
		return false, 0, nil
	}

	if fixedBudget, fixed := fixedGeminiPhysicalTierBudget(physicalModel); fixed {
		capable, budget = true, fixedBudget
	} else if descriptor != nil {
		if family := strings.ToLower(strings.TrimSpace(descriptor.Family)); family != "" && family != "gemini" {
			return false, 0, fmt.Errorf("%w: physical model %q has descriptor family %q", ErrGeminiModelCapability, physicalModel, descriptor.Family)
		}
		capable, budget = descriptor.ThinkingCapable, descriptor.ThinkingBudget
	} else if static, ok := GeminiModelDescriptor(physicalModel); ok {
		capable, budget = static.ThinkingCapable, static.ThinkingBudget
	} else if registeredBudget, ok := geminiRegistryThinkingBudget(physicalModel); ok {
		capable, budget = true, registeredBudget
	}

	if !capable {
		return false, 0, nil
	}
	if budget < GeminiDynamicThinkingBudget || budget > GeminiMaxThinkingBudgetTokens {
		return false, 0, fmt.Errorf("%w: physical model %q has thinking budget %d outside [-1,%d]", ErrGeminiModelCapability, physicalModel, budget, GeminiMaxThinkingBudgetTokens)
	}
	return true, budget, nil
}

const minPositiveBudgetAnswerHeadroom = 8192

func planGeminiGenerationWithExact(physicalModel string, requestedMax int, descriptor *ModelDescriptor, preserveExactMax bool) (geminiGenerationPlan, error) {
	limit, err := requestModelMaxOutputLimit(physicalModel, descriptor)
	if err != nil {
		return geminiGenerationPlan{}, err
	}
	if requestedMax < 0 {
		return geminiGenerationPlan{}, errors.New("max output tokens must be positive when supplied")
	}

	if requestedMax > limit {
		requestedMax = limit
	}

	if level := thinkingLevelForModel(physicalModel, descriptor); level != "" {
		effectiveMax := limit
		if preserveExactMax && requestedMax > 0 {
			effectiveMax = requestedMax
		}
		return geminiGenerationPlan{maxOutputTokens: effectiveMax, thinkingConfig: &GeminiThinkingConfig{IncludeThoughts: true, ThinkingLevel: level}}, nil
	}

	capable, budget, err := resolveGeminiThinkingCapability(physicalModel, descriptor)
	if err != nil {
		return geminiGenerationPlan{}, err
	}
	if capable && budget > 0 && limit <= budget {
		return geminiGenerationPlan{}, fmt.Errorf("%w: physical model %q max output limit %d must exceed fixed thinking budget %d", ErrGeminiModelCapability, physicalModel, limit, budget)
	}

	effectiveMax := requestedMax
	if effectiveMax == 0 {
		effectiveMax = limit
	} else if capable && budget == GeminiDynamicThinkingBudget {
		if !preserveExactMax {
			effectiveMax = limit
		}
	} else if capable && budget > 0 {
		if !preserveExactMax {
			headroom := requestedMax
			if headroom < minPositiveBudgetAnswerHeadroom {
				headroom = minPositiveBudgetAnswerHeadroom
			}
			effectiveMax = budget + headroom
			if effectiveMax > limit {
				effectiveMax = limit
			}
		} else if requestedMax <= budget {
			effectiveMax = requestedMax + budget
			if effectiveMax > limit {
				effectiveMax = limit
			}
		}
	}

	plan := geminiGenerationPlan{maxOutputTokens: effectiveMax}
	if capable {
		plan.thinkingConfig = &GeminiThinkingConfig{IncludeThoughts: true, ThinkingBudget: budget}
	}
	return plan, nil
}

func validateNonGeminiThinkingControl(thinking *CanonicalThinking) error {
	if thinking == nil {
		return nil
	}
	switch thinking.Type {
	case "", "enabled", "adaptive", "disabled":
	default:
		return fmt.Errorf("unsupported thinking type %q", thinking.Type)
	}
	if thinking.BudgetTokens < GeminiDynamicThinkingBudget {
		return errors.New("thinking budget must be -1 or non-negative")
	}
	if thinking.Type == "disabled" && thinking.BudgetTokens != 0 {
		return errors.New("disabled thinking cannot carry a non-zero budget")
	}
	return nil
}

func buildCanonicalAgentGenerationConfig(request CanonicalRequest, physicalModel string, descriptor *ModelDescriptor) (*GeminiGenerationConfig, error) {
	physicalModel = normalizeModelID(physicalModel)
	preserveExact := HasPreserveExactMaxOutput(request)
	if isGeminiPhysicalModel(physicalModel) {
		plan, err := planGeminiGenerationWithExact(physicalModel, request.MaxOutputTokens, descriptor, preserveExact)
		if err != nil {
			return nil, err
		}
		config := &GeminiGenerationConfig{
			MaxOutputTokens: plan.maxOutputTokens,
			ThinkingConfig:  plan.thinkingConfig,
		}
		if len(request.StopSequences) > 0 {
			config.StopSequences = append([]string(nil), request.StopSequences...)
		}
		if IsGeminiReasoningModel(physicalModel) && (request.Temperature != nil || request.TopP != nil || request.TopK != nil) {
			return nil, errors.New("sampling controls are not supported by this physical reasoning model")
		}
		if !IsGeminiReasoningModel(physicalModel) {
			config.Temperature = request.Temperature
			config.TopP = request.TopP
			config.TopK = request.TopK
		}
		return config, nil
	}

	if err := validateNonGeminiThinkingControl(request.Thinking); err != nil {
		return nil, err
	}
	limit, err := requestModelMaxOutputLimit(physicalModel, descriptor)
	if err != nil {
		return nil, err
	}
	maxOutput := request.MaxOutputTokens
	if maxOutput == 0 {
		maxOutput = limit
	}
	if maxOutput > limit {
		maxOutput = limit
	}
	config := &GeminiGenerationConfig{MaxOutputTokens: maxOutput}
	if len(request.StopSequences) > 0 {
		config.StopSequences = append([]string(nil), request.StopSequences...)
	}

	family := ""
	if descriptor != nil {
		family = strings.ToLower(strings.TrimSpace(descriptor.Family))
	}
	if family == "" {
		switch {
		case strings.HasPrefix(physicalModel, "claude-"):
			family = "claude"
		case strings.HasPrefix(physicalModel, "gemini-"):
			family = "gemini"
		}
	}
	if family == "claude" {
		thinkingCapable := isClaudeThinkingModel(request.Model) || isClaudeThinkingModel(physicalModel)
		defaultBudget := claudeDefaultThinkingBudgetTokens
		adaptiveHigh := isAntigravityOpusHighTierModel(request.Model) || isAntigravityOpusHighTierModel(physicalModel)
		if descriptor != nil {
			thinkingCapable = descriptor.ThinkingCapable
			adaptiveHigh = adaptiveHigh || descriptor.AdaptiveHigh
			if descriptor.ThinkingBudget != 0 {
				defaultBudget = descriptor.ThinkingBudget
			}
		}
		thinkingRequested := request.Thinking != nil && (request.Thinking.Type != "" || request.Thinking.BudgetTokens != 0 || request.Thinking.Effort != "")
		if level := thinkingLevelForModel(physicalModel, descriptor); level != "" {

			if request.Thinking == nil || request.Thinking.Type != "disabled" {
				if !preserveExact && config.MaxOutputTokens < limit {
					config.MaxOutputTokens = limit
				}
				config.ThinkingConfig = &GeminiThinkingConfig{IncludeThoughts: true, ThinkingLevel: level}
			}
		} else if !thinkingCapable {
			if thinkingRequested && request.Thinking.Type != "disabled" {
				return nil, errors.New("thinking is not supported by credential model")
			}
		} else if request.Thinking == nil || request.Thinking.Type != "disabled" {
			budget := defaultBudget
			if request.Thinking != nil {
				switch {
				case request.Thinking.BudgetTokens > 0 || request.Thinking.BudgetTokens == GeminiDynamicThinkingBudget:
					budget = request.Thinking.BudgetTokens
				case request.Thinking.Effort != "":

					if effortBudget, ok := claudeEffortThinkingBudget(request.Thinking.Effort, maxOutput, defaultBudget); ok {
						budget = effortBudget
					}
				case request.Thinking.Type == "adaptive" && adaptiveHigh:
					budget = ClaudeAdaptiveHighThinkingBudgetTokens
				}
			}
			if descriptor == nil && budget > GeminiMaxThinkingBudgetTokens {
				budget = GeminiMaxThinkingBudgetTokens
			}
			if descriptor != nil && (budget < GeminiDynamicThinkingBudget || budget > GeminiMaxThinkingBudgetTokens) {
				return nil, errors.New("credential thinking budget is outside the upstream range")
			}
			if budget >= maxOutput {
				return nil, errors.New("thinking budget must be less than max output tokens")
			}
			config.ThinkingConfig = &GeminiThinkingConfig{IncludeThoughts: true, ThinkingBudget: budget}
		}
	} else if request.Thinking != nil && request.Thinking.Type != "disabled" {
		return nil, fmt.Errorf("physical model %q does not declare thinking capability", physicalModel)
	}

	if !IsGeminiReasoningModel(physicalModel) {
		config.Temperature = request.Temperature
		config.TopP = request.TopP
		config.TopK = request.TopK
	}
	return config, nil
}

// claudeEffortBudgets maps a named effort onto a Claude-family thinking budget.
//
// Claude on this upstream is budget-only (no tier in the model ID), so the only
// way to honour an OpenAI-style effort is to pick a budget. The values are the
// inverse of the buckets the kiro and grok channels already use to turn a
// budget into an effort (<4096 low, <16384 medium, otherwise high; see
// reasoningEffortForThinking in internal/kiro and reasoningEffort in
// internal/grok/gkcore), so one request gets the same depth on every channel:
// each value here buckets back to its own name there. minimal is Anthropic's
// minimum budget; high reuses the adaptive-high budget this file already sends;
// xhigh stays well under the 64000 Claude output cap.
//
// An explicit budget_tokens always wins over effort; "none" never reaches here
// (the decoder turns it into type=disabled).
var claudeEffortBudgets = map[string]int{
	"minimal": 1024,
	"low":     2048,
	"medium":  8192,
	"high":    ClaudeAdaptiveHighThinkingBudgetTokens,
	"xhigh":   32768,
}

// claudeEffortThinkingBudget returns the budget for effort. Because the budget
// is our choice rather than the client's, a tier that does not fit under the
// client's max output is stepped down to the largest tier that does, never
// below fallback — so a small max_tokens with effort=high is served exactly as
// it was before effort was honoured instead of turning into a new 400. ok is
// false for an effort name this table does not know.
func claudeEffortThinkingBudget(effort string, maxOutput, fallback int) (int, bool) {
	budget, ok := claudeEffortBudgets[strings.ToLower(strings.TrimSpace(effort))]
	if !ok {
		return 0, false
	}
	if budget < maxOutput {
		return budget, true
	}
	best := fallback
	for _, candidate := range claudeEffortBudgets {
		if candidate < maxOutput && candidate > best && candidate < budget {
			best = candidate
		}
	}
	return best, true
}
