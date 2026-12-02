package domain

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGroupExtraUsableGroupsPatchRoundTrip(t *testing.T) {
	var base GroupExtra
	require.NoError(t, json.Unmarshal([]byte(`{"future":1,"subscription":{"future_key":2,"usable_group_ids":[4,5,4]}}`), &base))
	require.Equal(t, []int64{4, 5}, base.Subscription.UsableGroupIDs)
	omitted := base.MergeManaged(GroupExtra{Subscription: &GroupSubscriptionExtra{ResetType: SubscriptionResetTypeCalendar}})
	require.Equal(t, []int64{4, 5}, omitted.Subscription.UsableGroupIDs)
	cloned := omitted.Clone()
	cloned.Subscription.UsableGroupIDs[0] = 99
	require.Equal(t, int64(4), omitted.Subscription.UsableGroupIDs[0])
	var patch GroupExtra
	require.NoError(t, json.Unmarshal([]byte(`{"subscription":{"usable_group_ids":[]}}`), &patch))
	cleared := base.MergeManaged(patch)
	require.NotNil(t, cleared.Subscription.UsableGroupIDs)
	require.Empty(t, cleared.Subscription.UsableGroupIDs)
	raw, err := json.Marshal(cleared)
	require.NoError(t, err)
	require.JSONEq(t, `{"future":1,"subscription":{"future_key":2,"usable_group_ids":[]}}`, string(raw))
	var restored GroupExtra
	require.NoError(t, json.Unmarshal(raw, &restored))
	require.NotNil(t, restored.Subscription.UsableGroupIDs)
}

func TestGroupExtraUsableGroupsRejectInvalidValues(t *testing.T) {
	for _, value := range []string{`null`, `{}`, `true`, `"1"`, `[0]`, `[-1]`, `[1.5]`, `["1"]`, `[null]`} {
		t.Run(value, func(t *testing.T) {
			var extra GroupExtra
			require.Error(t, json.Unmarshal([]byte(`{"subscription":{"usable_group_ids":`+value+`}}`), &extra))
		})
	}
	var omitted GroupExtra
	require.NoError(t, json.Unmarshal([]byte(`{"subscription":{}}`), &omitted))
	require.Nil(t, omitted.Subscription.UsableGroupIDs)
}

func TestGroupExtraImageTokenBillingPatchRoundTrip(t *testing.T) {
	var base GroupExtra
	require.NoError(t, json.Unmarshal([]byte(`{"future":1,"subscription":{"future_key":2}}`), &base))
	require.Nil(t, base.ImageTokenBillingEnabled)
	for _, enabled := range []bool{true, false} {
		merged := base.MergeManaged(GroupExtra{ImageTokenBillingEnabled: &enabled})
		require.Equal(t, enabled, *merged.ImageTokenBillingEnabled)
		require.NotSame(t, &enabled, merged.ImageTokenBillingEnabled)
		cloned := merged.Clone()
		require.NotSame(t, merged.ImageTokenBillingEnabled, cloned.ImageTokenBillingEnabled)
		raw, err := json.Marshal(merged)
		require.NoError(t, err)
		var restored GroupExtra
		require.NoError(t, json.Unmarshal(raw, &restored))
		require.Equal(t, enabled, *restored.ImageTokenBillingEnabled)
		require.Contains(t, string(raw), `"future":1`)
		require.Contains(t, string(raw), `"future_key":2`)
		base = restored
		require.Equal(t, enabled, *base.MergeManaged(GroupExtra{}).ImageTokenBillingEnabled)
	}
}

func TestGroupExtraImageTokenBillingRejectsNonBoolean(t *testing.T) {
	for _, value := range []string{`null`, `1`, `"true"`, `{}`, `[]`} {
		var extra GroupExtra
		require.Error(t, json.Unmarshal([]byte(`{"image_token_billing_enabled":`+value+`}`), &extra), value)
	}
}

func TestGroupExtraPreservesUnknownFieldsAndNormalizesDefaults(t *testing.T) {
	var extra GroupExtra
	require.NoError(t, json.Unmarshal([]byte(`{"future":{"enabled":true},"subscription":{"future_key":"keep","concurrency":7}}`), &extra))

	normalized := extra.Normalized(3)
	require.Equal(t, SubscriptionResetTypeRequest, normalized.Subscription.ResetType)
	require.Equal(t, 7, *normalized.Subscription.Concurrency)

	raw, err := json.Marshal(normalized)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Equal(t, true, decoded["future"].(map[string]any)["enabled"])
	require.Equal(t, "keep", decoded["subscription"].(map[string]any)["future_key"])
}

func TestGroupExtraPurchaseResetTypeJSONRoundTrip(t *testing.T) {
	var extra GroupExtra
	require.NoError(t, json.Unmarshal([]byte(`{"subscription":{"reset_type":"purchase","future_key":"keep"}}`), &extra))
	require.Equal(t, SubscriptionResetTypePurchase, extra.Subscription.ResetType)
	require.NoError(t, extra.Validate())

	raw, err := json.Marshal(extra)
	require.NoError(t, err)
	require.JSONEq(t, `{"subscription":{"reset_type":"purchase","future_key":"keep"}}`, string(raw))
}

func TestGroupExtraManagedPatchAndValidation(t *testing.T) {
	concurrency := 9
	multiplier := 0.25
	base := GroupExtra{}
	require.NoError(t, json.Unmarshal([]byte(`{"future":1,"subscription":{"future_key":2,"reset_type":"request","concurrency":3,"actual_cost_multiplier":2}}`), &base))
	patch := GroupExtra{Subscription: &GroupSubscriptionExtra{ResetType: SubscriptionResetTypeCalendar, Concurrency: &concurrency, ActualCostMultiplier: &multiplier}}

	merged := base.MergeManaged(patch)
	require.Equal(t, SubscriptionResetTypeCalendar, merged.Subscription.ResetType)
	require.Equal(t, 9, *merged.Subscription.Concurrency)
	require.Equal(t, 0.25, *merged.Subscription.ActualCostMultiplier)
	raw, err := json.Marshal(merged)
	require.NoError(t, err)
	require.JSONEq(t, `{"future":1,"subscription":{"future_key":2,"reset_type":"calendar","concurrency":9,"actual_cost_multiplier":0.25}}`, string(raw))

	var forwardCompatible GroupExtra
	require.NoError(t, json.Unmarshal([]byte(`{"unknown":true,"subscription":{"future_key":1}}`), &forwardCompatible))
	require.NoError(t, forwardCompatible.ValidateManagedPatch())

	purchase := GroupExtra{Subscription: &GroupSubscriptionExtra{ResetType: SubscriptionResetTypePurchase}}
	require.NoError(t, purchase.ValidateManagedPatch())
	require.Equal(t, SubscriptionResetTypePurchase, purchase.Normalized(0).Subscription.ResetType)

	invalidResetType := GroupExtra{Subscription: &GroupSubscriptionExtra{ResetType: "future_mode"}}
	require.ErrorContains(t, invalidResetType.ValidateManagedPatch(), "request, calendar, or purchase")
	negative := -1
	invalidConcurrency := GroupExtra{Subscription: &GroupSubscriptionExtra{Concurrency: &negative}}
	require.ErrorContains(t, invalidConcurrency.ValidateManagedPatch(), "concurrency")

	for _, invalid := range []float64{-1, math.NaN(), math.Inf(1)} {
		invalidMultiplier := GroupExtra{Subscription: &GroupSubscriptionExtra{ActualCostMultiplier: &invalid}}
		require.ErrorContains(t, invalidMultiplier.ValidateManagedPatch(), "actual_cost_multiplier")
	}
}

func TestGroupExtraActualCostMultiplierExplicitNullClearsValue(t *testing.T) {
	var base GroupExtra
	require.NoError(t, json.Unmarshal([]byte(`{"subscription":{"actual_cost_multiplier":2}}`), &base))
	var patch GroupExtra
	require.NoError(t, json.Unmarshal([]byte(`{"subscription":{"actual_cost_multiplier":null}}`), &patch))

	merged := base.MergeManaged(patch)
	multiplier, configured := merged.SubscriptionActualCostMultiplier()
	require.True(t, configured)
	require.Nil(t, multiplier)

	raw, err := json.Marshal(merged)
	require.NoError(t, err)
	require.JSONEq(t, `{"subscription":{}}`, string(raw))
}
