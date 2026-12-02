package service

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

// ParseUsageGroupSource distinguishes the default from an explicitly invalid source.
func ParseUsageGroupSource(raw string, present bool) (string, error) {
	if !present {
		return usagestats.GroupSourceRequest, nil
	}
	source := strings.TrimSpace(raw)
	if !usagestats.IsValidGroupSource(source) {
		return "", fmt.Errorf("Invalid group_source, use request or billing")
	}
	return source, nil
}

// ParseUsageGroupDimensionID preserves an explicitly selected ungrouped bucket.
func ParseUsageGroupDimensionID(raw string, present bool) (*int64, error) {
	if !present {
		return nil, nil
	}
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id < 0 {
		return nil, fmt.Errorf("Invalid group_dimension_id, use a non-negative integer")
	}
	return &id, nil
}

// ParseUsageBillingSource retains the legacy billing_type-only filter while
// validating the optional original group of the subscription that paid.
func ParseUsageBillingSource(billingTypeRaw, subscriptionGroupRaw string) (*int8, int64, error) {
	var billingType *int8
	if raw := strings.TrimSpace(billingTypeRaw); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 8)
		if err != nil {
			return nil, 0, fmt.Errorf("Invalid billing_type")
		}
		bt := int8(value)
		billingType = &bt
	}
	var groupID int64
	if raw := strings.TrimSpace(subscriptionGroupRaw); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value <= 0 {
			return nil, 0, fmt.Errorf("Invalid subscription_group_id")
		}
		if billingType != nil && *billingType != BillingTypeSubscription {
			return nil, 0, fmt.Errorf("subscription_group_id requires subscription billing_type")
		}
		groupID = value
		bt := int8(BillingTypeSubscription)
		billingType = &bt
	}
	return billingType, groupID, nil
}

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
