package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestSettingService_OpenAIWarmPoolConfigDisabledDefault(t *testing.T) {
	repo := &warmPoolSettingRepoStub{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})
	openAIWarmPoolSF.Forget("openai_warm_pool")
	openAIWarmPoolCache.Store((*cachedOpenAIWarmPoolSettings)(nil))
	defer func() {
		openAIWarmPoolSF.Forget("openai_warm_pool")
		openAIWarmPoolCache.Store((*cachedOpenAIWarmPoolSettings)(nil))
	}()

	settings := svc.GetOpenAIWarmPoolSettings(context.Background())
	require.False(t, settings.Enabled)
	require.Equal(t, 10, settings.BucketTargetSize)
}

func TestSettingService_OpenAIStickySessionNoSlotActionConfigAndDBValues(t *testing.T) {
	for _, tt := range []struct {
		name     string
		config   string
		dbValue  string
		expected string
	}{
		{name: "default wait", expected: OpenAIStickySessionNoSlotActionWait},
		{name: "config fallback", config: OpenAIStickySessionNoSlotActionSwitchAccount, expected: OpenAIStickySessionNoSlotActionSwitchAccount},
		{name: "db overrides config", config: OpenAIStickySessionNoSlotActionSwitchAccount, dbValue: OpenAIStickySessionNoSlotActionExceedConcurrency, expected: OpenAIStickySessionNoSlotActionExceedConcurrency},
		{name: "invalid db value becomes wait", config: OpenAIStickySessionNoSlotActionSwitchAccount, dbValue: "invalid_action", expected: OpenAIStickySessionNoSlotActionWait},
	} {
		t.Run(tt.name, func(t *testing.T) {
			values := map[string]string{}
			if tt.dbValue != "" {
				values[SettingKeyOpenAIStickySessionNoSlotAction] = tt.dbValue
			}
			repo := &warmPoolSettingRepoStub{values: values}
			cfg := &config.Config{}
			cfg.Gateway.OpenAIWS.StickySessionNoSlotAction = tt.config
			svc := NewSettingService(repo, cfg)
			gatewayForwardingSF.Forget("gateway_forwarding")
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			t.Cleanup(func() {
				gatewayForwardingSF.Forget("gateway_forwarding")
				gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			})

			require.Equal(t, tt.expected, svc.GetOpenAIStickySessionNoSlotAction(context.Background()))
		})
	}
}

func TestSettingService_OpenAIWarmPoolStartupGroupIDsPersistAndLoad(t *testing.T) {
	repo := &warmPoolSettingRepoStub{values: map[string]string{
		SettingKeyOpenAIWarmPoolStartupGroupIDs:              "5,2,5",
		SettingKeyOpenAIWarmPoolReleaseInactiveStartupGroups: "true",
	}}
	svc := NewSettingService(repo, &config.Config{})
	openAIWarmPoolSF.Forget("openai_warm_pool")
	openAIWarmPoolCache.Store((*cachedOpenAIWarmPoolSettings)(nil))
	defer func() {
		openAIWarmPoolSF.Forget("openai_warm_pool")
		openAIWarmPoolCache.Store((*cachedOpenAIWarmPoolSettings)(nil))
	}()

	initial := svc.GetOpenAIWarmPoolSettings(context.Background())
	require.Equal(t, []int64{2, 5}, initial.StartupGroupIDs)
	require.True(t, initial.ReleaseInactiveStartupGroups)

	err := svc.UpdateOpenAISettings(context.Background(), &SystemSettings{
		OpenAIStickySessionNoSlotAction:            OpenAIStickySessionNoSlotActionExceedConcurrency,
		OpenAIWarmPoolEnabled:                      true,
		OpenAIWarmPoolBucketTargetSize:             10,
		OpenAIWarmPoolBucketRefillBelow:            3,
		OpenAIWarmPoolBucketSyncFillMin:            1,
		OpenAIWarmPoolBucketEntryTTLSeconds:        30,
		OpenAIWarmPoolBucketRefillCooldownSeconds:  15,
		OpenAIWarmPoolBucketRefillIntervalSeconds:  30,
		OpenAIWarmPoolGlobalTargetSize:             30,
		OpenAIWarmPoolGlobalRefillBelow:            10,
		OpenAIWarmPoolGlobalEntryTTLSeconds:        300,
		OpenAIWarmPoolGlobalRefillCooldownSeconds:  60,
		OpenAIWarmPoolGlobalRefillIntervalSeconds:  300,
		OpenAIWarmPoolNetworkErrorPoolSize:         3,
		OpenAIWarmPoolNetworkErrorEntryTTLSeconds:  120,
		OpenAIWarmPoolProbeMaxCandidates:           24,
		OpenAIWarmPoolProbeConcurrency:             4,
		OpenAIWarmPoolProbeTimeoutSeconds:          15,
		OpenAIWarmPoolProbeFailureCooldownSeconds:  120,
		OpenAIWarmPoolStartupGroupIDs:              []int64{9, 3, 9},
		OpenAIWarmPoolReleaseInactiveStartupGroups: true,
	})
	require.NoError(t, err)
	require.Equal(t, OpenAIStickySessionNoSlotActionExceedConcurrency, repo.values[SettingKeyOpenAIStickySessionNoSlotAction])
	require.Equal(t, "3,9", repo.values[SettingKeyOpenAIWarmPoolStartupGroupIDs])
	require.Equal(t, "true", repo.values[SettingKeyOpenAIWarmPoolReleaseInactiveStartupGroups])

	updated := svc.GetOpenAIWarmPoolSettings(context.Background())
	require.Equal(t, OpenAIStickySessionNoSlotActionExceedConcurrency, svc.GetOpenAIStickySessionNoSlotAction(context.Background()))
	require.Equal(t, []int64{3, 9}, updated.StartupGroupIDs)
	require.True(t, updated.ReleaseInactiveStartupGroups)

	updated.StartupGroupIDs[0] = 99
	require.Equal(t, []int64{3, 9}, svc.GetOpenAIWarmPoolSettings(context.Background()).StartupGroupIDs)
}
