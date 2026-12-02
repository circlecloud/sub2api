package service

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
)

func applyKiroResponsesStateContextMetadata(state *apicompat.AnthropicEventToResponsesState, resolution KiroContextWindowResolution, percentage *float64) {
	if state == nil || percentage == nil {
		return
	}
	state.ContextWindow = resolution.Window
	state.ContextUsagePercentage = cloneFloat64Ptr(percentage)
	state.ContextUsageEstimated = true
	state.ContextWindowModel = resolution.Model
	state.ContextWindowSource = resolution.Source
}

func applyKiroResponsesUsageContextMetadata(usage *apicompat.ResponsesUsage, resolution KiroContextWindowResolution, percentage *float64) {
	if usage == nil || percentage == nil {
		return
	}
	usage.ContextWindow = resolution.Window
	usage.ContextUsagePercentage = cloneFloat64Ptr(percentage)
	usage.ContextUsageEstimated = true
	usage.ContextWindowModel = resolution.Model
	usage.ContextWindowSource = resolution.Source
}

func applyKiroResponsesStateCreditCost(state *apicompat.AnthropicEventToResponsesState, creditCost *float64) {
	if state == nil || creditCost == nil {
		return
	}
	state.CreditCost = *creditCost
}

func applyKiroResponsesUsageCreditCost(usage *apicompat.ResponsesUsage, creditCost *float64) {
	if usage == nil || creditCost == nil {
		return
	}
	usage.CreditCost = *creditCost
}

func applyKiroResponsesStateReasoningTokens(state *apicompat.AnthropicEventToResponsesState, reasoningTokens int) {
	if state == nil || reasoningTokens <= 0 {
		return
	}
	state.ReasoningTokens = reasoningTokens
}

func applyKiroResponsesUsageReasoningTokens(usage *apicompat.ResponsesUsage, reasoningTokens int) {
	if usage == nil || reasoningTokens <= 0 {
		return
	}
	if usage.OutputTokensDetails == nil {
		usage.OutputTokensDetails = &apicompat.ResponsesOutputTokensDetails{}
	}
	usage.OutputTokensDetails.ReasoningTokens = reasoningTokens
}

func lastKiroContextUsagePercentage(events []kiro.KiroEvent) *float64 {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].ContextUsagePercentage != nil {
			return cloneFloat64Ptr(events[i].ContextUsagePercentage)
		}
	}
	return nil
}

func cloneFloat64Ptr(value *float64) *float64 {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}
