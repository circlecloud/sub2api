package service

import "strings"

func optionalTrimmedStringPtr(raw string) *string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func optionalStringValue(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

// coalesceRequestedReasoningEffort prefers the client-requested value and falls
// back to the effective/forwarded effort for historical or unmapped rows.
func coalesceRequestedReasoningEffort(requested, forwarded *string) *string {
	if trimmed := optionalStringValue(requested); trimmed != "" {
		return &trimmed
	}
	if trimmed := optionalStringValue(forwarded); trimmed != "" {
		return &trimmed
	}
	return nil
}

func optionalUpstreamUsageQuantity(metric *UpstreamUsageMetric) *float64 {
	if metric == nil {
		return nil
	}
	value := metric.Quantity
	return &value
}

func optionalUpstreamUsageUnit(metric *UpstreamUsageMetric) *string {
	if metric == nil {
		return nil
	}
	return optionalTrimmedStringPtr(metric.Unit)
}

func optionalUpstreamUsageUSDPerUnit(metric *UpstreamUsageMetric) *float64 {
	if metric == nil {
		return nil
	}
	value := metric.USDPerUnit
	return &value
}

func optionalUpstreamUsageSource(metric *UpstreamUsageMetric) *string {
	if metric == nil {
		return nil
	}
	return optionalTrimmedStringPtr(metric.Source)
}

func forwardResultBillingModel(requestedModel, upstreamModel string) string {
	if trimmed := strings.TrimSpace(requestedModel); trimmed != "" {
		return trimmed
	}
	return strings.TrimSpace(upstreamModel)
}

func resolveChannelUsageBillingModel(fields ChannelUsageFields, requestedModel, upstreamModel, explicitBillingModel string) string {
	requestedModel = strings.TrimSpace(requestedModel)
	upstreamModel = strings.TrimSpace(upstreamModel)
	explicitBillingModel = strings.TrimSpace(explicitBillingModel)
	originalModel := strings.TrimSpace(fields.OriginalModel)
	channelMappedModel := strings.TrimSpace(fields.ChannelMappedModel)

	switch fields.BillingModelSource {
	case BillingModelSourceRequested:
		if originalModel != "" {
			return originalModel
		}
		return forwardResultBillingModel(requestedModel, upstreamModel)
	case BillingModelSourceUpstream:
		if upstreamModel != "" {
			return upstreamModel
		}
		if explicitBillingModel != "" {
			return explicitBillingModel
		}
		return forwardResultBillingModel(requestedModel, upstreamModel)
	case BillingModelSourceChannelMapped:
		if channelMappedModel != "" && (originalModel == "" || channelMappedModel != originalModel) {
			return channelMappedModel
		}
	}

	if explicitBillingModel != "" {
		return explicitBillingModel
	}
	return forwardResultBillingModel(requestedModel, upstreamModel)
}

func optionalInt64Ptr(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}
