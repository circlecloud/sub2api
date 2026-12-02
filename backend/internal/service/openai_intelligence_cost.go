package service

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

// Usage snapshots belong to one request, never additive SSE deltas. Only a
// complete terminal snapshot can establish the full cost of that request.
func (r *intelligenceResponse) consumeUsage(event gjson.Result) {
	if tier := event.Get("response.service_tier"); tier.Type == gjson.String {
		r.serviceTier = tier.String()
	}
	switch event.Get("type").String() {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.error", "error":
	default:
		return
	}
	value := event.Get("response.usage")
	if !value.Exists() {
		value = event.Get("usage")
	}
	r.usageComplete = false
	if value.Get("input_tokens").Int() < 0 || value.Get("output_tokens").Int() < 0 || value.Get("total_tokens").Int() < 0 {
		r.failure = "invalid_usage"
	}
	if !value.IsObject() || !value.Get("input_tokens").Exists() || !value.Get("output_tokens").Exists() || !intelligenceUsageCountersValid(value) {
		return
	}
	usage, ok := openAIUsageFromGJSON(value)
	if !ok || usage.CacheReadInputTokens > usage.InputTokens || usage.CacheCreationInputTokens > usage.InputTokens-usage.CacheReadInputTokens {
		return
	}
	if err := validateExcelImageUsage(value); err != nil {
		return
	}
	r.costUsage = usage
	r.usage = IntelligenceUsage{InputTokens: int64(usage.InputTokens), OutputTokens: int64(usage.OutputTokens), TotalTokens: value.Get("total_tokens").Int()}
	r.usageComplete = true
}

func intelligenceUsageCountersValid(value gjson.Result) bool {
	valid := true
	value.ForEach(func(key, counter gjson.Result) bool {
		if strings.HasSuffix(key.String(), "tokens") {
			n, err := strconv.ParseInt(counter.Raw, 10, 64)
			valid = counter.Type == gjson.Number && err == nil && n >= 0 && uint64(n) <= uint64(^uint(0)>>1)
		} else if counter.IsObject() {
			valid = intelligenceUsageCountersValid(counter)
		}
		return valid
	})
	return valid
}

// Reuse the catalog and pure calculator: no user/group context, account rate,
// balance mutation or usage ledger is involved. TotalCost precedes multipliers.
func (s *AccountTestService) intelligenceSampleCost(ctx context.Context, account, credential *Account, request []byte, observed *intelligenceResponse) *float64 {
	if s == nil || s.openaiGatewayService == nil || s.openaiGatewayService.billingService == nil || !observed.usageComplete {
		return nil
	}
	billing := s.openaiGatewayService.billingService
	upstreamModel := gjson.GetBytes(request, "model").String()
	model := upstreamModel
	if account.IsBasispointsExcelShadow() {
		var err error
		model, err = resolveExcelBillingModel(model)
		if err != nil {
			return nil
		}
	}
	if !billing.HasIdentifiedTokenPricing(model) {
		return nil
	}
	usage := observed.costUsage
	tokens := UsageTokens{
		InputTokens:            max(usage.InputTokens-usage.CacheReadInputTokens-usage.CacheCreationInputTokens, 0),
		OutputTokens:           usage.OutputTokens,
		CacheReadTokens:        usage.CacheReadInputTokens,
		CacheCreationTokens:    usage.CacheCreationInputTokens,
		CacheCreation30mTokens: usage.CacheCreation30mInputTokens,
		CacheCreation12hTokens: usage.CacheCreation12hInputTokens,
		ImageInputTokens:       max(usage.ImageInputTokens-usage.ImageCacheReadTokens, 0),
		ImageCacheReadTokens:   usage.ImageCacheReadTokens,
		ImageOutputTokens:      usage.ImageOutputTokens,
	}
	tier := ResolveOpenAIServiceTierBilling(credential, gjson.GetBytes(request, "service_tier").String(), observed.serviceTier).Billing
	cost, err := s.openaiGatewayService.calculateOpenAIRecordUsageTokenCost(ctx, &APIKey{}, model, 1, time.Time{}, tokens, tier, gjson.GetBytes(request, "reasoning.effort").String(), openAILongContextBillingGate(credential))
	if err != nil || cost == nil || cost.TotalCost < 0 || math.IsNaN(cost.TotalCost) || math.IsInf(cost.TotalCost, 0) {
		return nil
	}
	return &cost.TotalCost
}
