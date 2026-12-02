package kiro

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestUsageLimitsResponseCalculatesCreditUsage(t *testing.T) {
	raw := []byte(`{
		"nextDateReset": 1893456000,
		"subscriptionInfo": {"subscriptionTitle": "KIRO PRO+"},
		"usageBreakdownList": [{
			"currentUsageWithPrecision": 12.5,
			"usageLimitWithPrecision": 100,
			"bonuses": [
				{"currentUsage": 2.5, "usageLimit": 10, "status": "ACTIVE"},
				{"currentUsage": 99, "usageLimit": 99, "status": "EXPIRED"}
			],
			"freeTrialInfo": {
				"currentUsageWithPrecision": 1.25,
				"usageLimitWithPrecision": 5,
				"freeTrialStatus": "ACTIVE"
			}
		}]
	}`)

	limits, err := ParseUsageLimits(raw)
	if err != nil {
		t.Fatalf("ParseUsageLimits returned error: %v", err)
	}
	credit := limits.CreditUsage()

	if credit.SubscriptionTitle != "KIRO PRO+" {
		t.Fatalf("subscription = %q", credit.SubscriptionTitle)
	}
	assertFloatEqual(t, credit.Used, 16.25)
	assertFloatEqual(t, credit.Limit, 115)
	assertFloatEqual(t, credit.Remaining, 98.75)
	assertFloatEqual(t, credit.Utilization, 16.25/115*100)
	wantReset := time.Unix(1893456000, 0).UTC()
	if credit.ResetsAt == nil || !credit.ResetsAt.Equal(wantReset) {
		t.Fatalf("resets_at = %v, want %v", credit.ResetsAt, wantReset)
	}
}

func TestUsageLimitsResponseReadsOverageStatusFromAPI(t *testing.T) {
	limits, err := ParseUsageLimits([]byte(`{
		"overageConfiguration": {"overageStatus": "ENABLED"},
		"usageBreakdownList": [{
			"currentUsageWithPrecision": 125,
			"usageLimitWithPrecision": 100
		}]
	}`))
	if err != nil {
		t.Fatalf("ParseUsageLimits returned error: %v", err)
	}

	credit := limits.CreditUsage()

	assertFloatEqual(t, credit.Used, 125)
	assertFloatEqual(t, credit.Limit, 100)
	assertFloatEqual(t, credit.Remaining, -25)
	assertFloatEqual(t, credit.Utilization, 125)
	if credit.OverageStatus != "ENABLED" {
		t.Fatalf("overage_status = %q, want ENABLED", credit.OverageStatus)
	}
	serialized, err := json.Marshal(credit)
	if err != nil {
		t.Fatalf("Marshal credit returned error: %v", err)
	}
	if strings.Contains(string(serialized), "overage_started") {
		t.Fatalf("serialized credit should not expose deprecated overage_started: %s", serialized)
	}
}

func TestUsageLimitsResponseEmptyBreakdownReturnsZeroCreditUsage(t *testing.T) {
	limits, err := ParseUsageLimits([]byte(`{"subscriptionInfo":{"subscriptionTitle":"KIRO FREE"}}`))
	if err != nil {
		t.Fatalf("ParseUsageLimits returned error: %v", err)
	}
	credit := limits.CreditUsage()

	if credit.SubscriptionTitle != "KIRO FREE" {
		t.Fatalf("subscription = %q", credit.SubscriptionTitle)
	}
	assertFloatEqual(t, credit.Used, 0)
	assertFloatEqual(t, credit.Limit, 0)
	assertFloatEqual(t, credit.Remaining, 0)
	assertFloatEqual(t, credit.Utilization, 0)
	if credit.ResetsAt != nil {
		t.Fatalf("resets_at = %v, want nil", credit.ResetsAt)
	}
}

func assertFloatEqual(t *testing.T, got, want float64) {
	t.Helper()
	const epsilon = 1e-9
	if got < want-epsilon || got > want+epsilon {
		t.Fatalf("got %f, want %f", got, want)
	}
}
