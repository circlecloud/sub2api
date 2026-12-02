package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOpenAISchedulingRateUsesFreshProbe(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		name   string
		status string
		age    time.Duration
		probe  float64
		want   float64
		known  bool
	}{
		{"fresh snapshot", UpstreamBillingProbeStatusOK, time.Minute, 0.6, 0.6, true},
		{"fresh snapshot survives failed refresh", UpstreamBillingProbeStatusFailed, time.Minute, 0.6, 0.6, true},
		{"expired snapshot", UpstreamBillingProbeStatusOK, 3 * time.Hour, 0.6, 0, false},
		{"future snapshot", UpstreamBillingProbeStatusOK, -time.Hour, 0.6, 0, false},
		{"invalid snapshot", UpstreamBillingProbeStatusOK, time.Minute, -1, 0, false},
		{"zero snapshot", UpstreamBillingProbeStatusOK, time.Minute, 0, 0, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			account := upstreamCostTestAccount(1, tt.status, tt.probe, now.Add(-tt.age), time.Hour)
			account.RateMultiplier = floatPtr(0.3)
			rate, known := openAISchedulingRate(account, now, 0.9)
			require.Equal(t, tt.known, known)
			if known {
				require.Equal(t, tt.want, rate)
			}
		})
	}
	apiKey := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, RateMultiplier: floatPtr(0.3)}
	_, known := openAISchedulingRate(apiKey, now, defaultOpenAIOAuthSchedulingRateMultiplier)
	require.False(t, known, "account billing multiplier is not an upstream price probe")
	oauth := upstreamCostTestOAuthAccount(1)
	oauth.RateMultiplier = floatPtr(0.3)
	for _, override := range []float64{0, 0.7, defaultOpenAIOAuthSchedulingRateMultiplier} {
		rate, known := openAISchedulingRate(oauth, now, override)
		require.True(t, known)
		require.Equal(t, override, rate)
	}
	_, known = openAISchedulingRate(nil, now, defaultOpenAIOAuthSchedulingRateMultiplier)
	require.False(t, known)
}

func TestOpenAISchedulingRateSharedByBothModes(t *testing.T) {
	now := time.Now()
	cheap := upstreamCostTestAccount(1, UpstreamBillingProbeStatusOK, 0.3, now.Add(-time.Minute), time.Hour)
	expensive := upstreamCostTestAccount(2, UpstreamBillingProbeStatusOK, 0.8, now.Add(-time.Minute), time.Hour)
	accounts := []*Account{cheap, expensive}
	order := newOpenAILegacyUpstreamRateOrder(accounts, now, defaultOpenAIOAuthSchedulingRateMultiplier)
	require.True(t, order.enabled)
	require.Negative(t, order.compare(cheap, expensive))
	factors := openAIUpstreamCostFactors(accounts, now, defaultOpenAIOAuthSchedulingRateMultiplier)
	require.Greater(t, factors[cheap.ID], factors[expensive.ID])
	cheap, expensive = upstreamCostTestOAuthAccount(1), upstreamCostTestOAuthAccount(2)
	cheap.RateMultiplier, expensive.RateMultiplier = floatPtr(0.3), floatPtr(0.8)
	accounts = []*Account{cheap, expensive}
	order = newOpenAILegacyUpstreamRateOrder(accounts, now, 0.7)
	require.False(t, order.enabled, "OAuth routes share the configured scheduling rate")
	factors = openAIUpstreamCostFactors(accounts, now, 0.7)
	require.Equal(t, factors[cheap.ID], factors[expensive.ID])
}

func TestOpenAIOAuthSchedulingRateRuntimeDefaultsAndOverrides(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	defer resetOpenAIAdvancedSchedulerSettingCacheForTest()
	for _, tt := range []struct {
		name   string
		values map[string]string
		want   float64
	}{
		{"absent", map[string]string{}, defaultOpenAIOAuthSchedulingRateMultiplier},
		{"cleared", map[string]string{SettingKeyOpenAIOAuthSchedulingRateMultiplier: ""}, defaultOpenAIOAuthSchedulingRateMultiplier},
		{"zero", map[string]string{SettingKeyOpenAIOAuthSchedulingRateMultiplier: "0"}, 0},
		{"override", map[string]string{SettingKeyOpenAIOAuthSchedulingRateMultiplier: "0.7"}, 0.7},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			svc := &OpenAIGatewayService{rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: &openAIAdvancedSchedulerSettingRepoStub{values: tt.values}}}}
			for i := 0; i < 2; i++ {
				require.Equal(t, tt.want, svc.openAIOAuthSchedulingRateMultiplier(context.Background()))
			}
		})
	}
}
