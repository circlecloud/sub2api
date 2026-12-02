package kiro

import (
	"encoding/json"
	"math"
	"time"
)

type UsageLimitsResponse struct {
	NextDateReset        *float64              `json:"nextDateReset,omitempty"`
	SubscriptionInfo     *SubscriptionInfo     `json:"subscriptionInfo,omitempty"`
	OverageConfiguration *OverageConfiguration `json:"overageConfiguration,omitempty"`
	UsageBreakdownList   []UsageBreakdown      `json:"usageBreakdownList,omitempty"`
}

type SubscriptionInfo struct {
	SubscriptionTitle string `json:"subscriptionTitle,omitempty"`
}

type OverageConfiguration struct {
	OverageStatus string `json:"overageStatus,omitempty"`
}

type UsageBreakdown struct {
	CurrentUsage              int64          `json:"currentUsage,omitempty"`
	CurrentUsageWithPrecision float64        `json:"currentUsageWithPrecision,omitempty"`
	Bonuses                   []UsageBonus   `json:"bonuses,omitempty"`
	FreeTrialInfo             *FreeTrialInfo `json:"freeTrialInfo,omitempty"`
	NextDateReset             *float64       `json:"nextDateReset,omitempty"`
	UsageLimit                int64          `json:"usageLimit,omitempty"`
	UsageLimitWithPrecision   float64        `json:"usageLimitWithPrecision,omitempty"`
}

type UsageBonus struct {
	CurrentUsage float64 `json:"currentUsage,omitempty"`
	UsageLimit   float64 `json:"usageLimit,omitempty"`
	Status       string  `json:"status,omitempty"`
}

type FreeTrialInfo struct {
	CurrentUsage              int64    `json:"currentUsage,omitempty"`
	CurrentUsageWithPrecision float64  `json:"currentUsageWithPrecision,omitempty"`
	FreeTrialExpiry           *float64 `json:"freeTrialExpiry,omitempty"`
	FreeTrialStatus           string   `json:"freeTrialStatus,omitempty"`
	UsageLimit                int64    `json:"usageLimit,omitempty"`
	UsageLimitWithPrecision   float64  `json:"usageLimitWithPrecision,omitempty"`
}

type KiroCreditUsage struct {
	Used              float64    `json:"used"`
	Limit             float64    `json:"limit"`
	Remaining         float64    `json:"remaining"`
	Utilization       float64    `json:"utilization"`
	ResetsAt          *time.Time `json:"resets_at,omitempty"`
	SubscriptionTitle string     `json:"subscription_title,omitempty"`
	OverageStatus     string     `json:"overage_status,omitempty"`
}

func ParseUsageLimits(body []byte) (*UsageLimitsResponse, error) {
	var limits UsageLimitsResponse
	if err := json.Unmarshal(body, &limits); err != nil {
		return nil, err
	}
	return &limits, nil
}

func (r *UsageLimitsResponse) CreditUsage() KiroCreditUsage {
	if r == nil {
		return KiroCreditUsage{}
	}
	used := r.currentUsage()
	limit := r.usageLimit()
	remaining := limit - used
	utilization := 0.0
	if limit > 0 {
		utilization = used / limit * 100
	}
	return KiroCreditUsage{
		Used:              used,
		Limit:             limit,
		Remaining:         remaining,
		Utilization:       utilization,
		ResetsAt:          r.resetTime(),
		SubscriptionTitle: r.subscriptionTitle(),
		OverageStatus:     r.overageStatus(),
	}
}

func (r *UsageLimitsResponse) subscriptionTitle() string {
	if r == nil || r.SubscriptionInfo == nil {
		return ""
	}
	return r.SubscriptionInfo.SubscriptionTitle
}

func (r *UsageLimitsResponse) overageStatus() string {
	if r == nil || r.OverageConfiguration == nil {
		return ""
	}
	return r.OverageConfiguration.OverageStatus
}

func (r *UsageLimitsResponse) primaryBreakdown() *UsageBreakdown {
	if r == nil || len(r.UsageBreakdownList) == 0 {
		return nil
	}
	return &r.UsageBreakdownList[0]
}

func (r *UsageLimitsResponse) usageLimit() float64 {
	breakdown := r.primaryBreakdown()
	if breakdown == nil {
		return 0
	}
	total := nonZeroFloat(breakdown.UsageLimitWithPrecision, float64(breakdown.UsageLimit))
	if trial := breakdown.FreeTrialInfo; trial != nil && trial.isActive() {
		total += nonZeroFloat(trial.UsageLimitWithPrecision, float64(trial.UsageLimit))
	}
	for _, bonus := range breakdown.Bonuses {
		if bonus.isActive() {
			total += bonus.UsageLimit
		}
	}
	return total
}

func (r *UsageLimitsResponse) currentUsage() float64 {
	breakdown := r.primaryBreakdown()
	if breakdown == nil {
		return 0
	}
	total := nonZeroFloat(breakdown.CurrentUsageWithPrecision, float64(breakdown.CurrentUsage))
	if trial := breakdown.FreeTrialInfo; trial != nil && trial.isActive() {
		total += nonZeroFloat(trial.CurrentUsageWithPrecision, float64(trial.CurrentUsage))
	}
	for _, bonus := range breakdown.Bonuses {
		if bonus.isActive() {
			total += bonus.CurrentUsage
		}
	}
	return total
}

func (r *UsageLimitsResponse) resetTime() *time.Time {
	if r == nil {
		return nil
	}
	if t := unixSecondsToTime(r.NextDateReset); t != nil {
		return t
	}
	if breakdown := r.primaryBreakdown(); breakdown != nil {
		return unixSecondsToTime(breakdown.NextDateReset)
	}
	return nil
}

func (b UsageBonus) isActive() bool {
	return b.Status == "ACTIVE"
}

func (f FreeTrialInfo) isActive() bool {
	return f.FreeTrialStatus == "ACTIVE"
}

func nonZeroFloat(primary, fallback float64) float64 {
	if primary != 0 {
		return primary
	}
	return fallback
}

func unixSecondsToTime(value *float64) *time.Time {
	if value == nil || *value <= 0 || math.IsNaN(*value) || math.IsInf(*value, 0) {
		return nil
	}
	sec, frac := math.Modf(*value)
	nsec := int64(frac * float64(time.Second))
	t := time.Unix(int64(sec), nsec).UTC()
	return &t
}
