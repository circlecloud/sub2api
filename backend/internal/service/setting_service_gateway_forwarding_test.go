package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type gatewayForwardingSettingRepoStub struct {
	values map[string]string
}

func (s *gatewayForwardingSettingRepoStub) Get(ctx context.Context, key string) (*Setting, error) {
	if value, ok := s.values[key]; ok {
		return &Setting{Key: key, Value: value}, nil
	}
	return nil, nil
}

func (s *gatewayForwardingSettingRepoStub) GetValue(ctx context.Context, key string) (string, error) {
	if value, ok := s.values[key]; ok {
		return value, nil
	}
	return "", nil
}

func (s *gatewayForwardingSettingRepoStub) Set(ctx context.Context, key, value string) error {
	if s.values == nil {
		s.values = map[string]string{}
	}
	s.values[key] = value
	return nil
}

func (s *gatewayForwardingSettingRepoStub) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	result := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := s.values[key]; ok {
			result[key] = value
		}
	}
	return result, nil
}

func (s *gatewayForwardingSettingRepoStub) SetMultiple(ctx context.Context, settings map[string]string) error {
	if s.values == nil {
		s.values = map[string]string{}
	}
	for key, value := range settings {
		s.values[key] = value
	}
	return nil
}

func (s *gatewayForwardingSettingRepoStub) GetAll(ctx context.Context) (map[string]string, error) {
	result := make(map[string]string, len(s.values))
	for key, value := range s.values {
		result[key] = value
	}
	return result, nil
}

func (s *gatewayForwardingSettingRepoStub) Delete(ctx context.Context, key string) error {
	delete(s.values, key)
	return nil
}

func TestSettingService_IsOpenAIStreamRectifierEnabled(t *testing.T) {
	t.Run("默认回退到配置值", func(t *testing.T) {
		gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
		repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
		svc := NewSettingService(repo, &config.Config{Gateway: config.GatewayConfig{OpenAIStreamRectifierEnabled: false}})
		require.False(t, svc.IsOpenAIStreamRectifierEnabled(t.Context()))
	})

	t.Run("数据库设置覆盖配置", func(t *testing.T) {
		gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
		repo := &gatewayForwardingSettingRepoStub{values: map[string]string{SettingKeyEnableOpenAIStreamRectifier: "true"}}
		svc := NewSettingService(repo, &config.Config{Gateway: config.GatewayConfig{OpenAIStreamRectifierEnabled: false}})
		require.True(t, svc.IsOpenAIStreamRectifierEnabled(t.Context()))
	})
}

func TestSettingService_GetAllSettings_LoadsOpenAIStreamRectifierPhaseToggles(t *testing.T) {
	repo := &gatewayForwardingSettingRepoStub{values: map[string]string{
		SettingKeyEnableOpenAIStreamResponseHeaderRectifier: "true",
		SettingKeyEnableOpenAIStreamFirstTokenRectifier:     "true",
	}}
	svc := NewSettingService(repo, &config.Config{})

	settings, err := svc.GetAllSettings(t.Context())
	require.NoError(t, err)
	require.True(t, settings.EnableOpenAIStreamResponseHeaderRectifier)
	require.True(t, settings.EnableOpenAIStreamFirstTokenRectifier)
}

func TestSettingService_OpenAIStreamRectifierUsesConfigFallbacks(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{Gateway: config.GatewayConfig{
		OpenAIStreamRectifierEnabled:               true,
		OpenAIStreamResponseHeaderRectifierEnabled: false,
		OpenAIStreamFirstTokenRectifierEnabled:     true,
		OpenAIStreamRectifierAdaptiveEnabled:       true,
		OpenAIStreamRectifierAdaptive: config.GatewayOpenAIStreamRectifierAdaptiveConfig{
			WindowSeconds: 240,
		},
	}})

	responseHeaderEnabled, firstTokenEnabled := svc.GetOpenAIStreamRectifierPhaseEnabled(t.Context())
	require.True(t, svc.IsOpenAIStreamRectifierEnabled(t.Context()))
	require.False(t, responseHeaderEnabled)
	require.True(t, firstTokenEnabled)
	require.True(t, svc.IsOpenAIStreamRectifierAdaptiveEnabled(t.Context()))
	require.Equal(t, 240, svc.GetOpenAIStreamRectifierAdaptiveSettings(t.Context()).WindowSeconds)
}

func TestSettingService_GetOpenAIStreamRectifierTimeouts(t *testing.T) {
	t.Run("默认回退到配置数组", func(t *testing.T) {
		gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
		repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
		svc := NewSettingService(repo, &config.Config{Gateway: config.GatewayConfig{
			OpenAIStreamResponseHeaderRectifierTimeouts: []int{2, 4},
			OpenAIStreamFirstTokenRectifierTimeouts:     []int{3, 6},
		}})
		header, first := svc.GetOpenAIStreamRectifierTimeouts(t.Context())
		require.Equal(t, []int{2, 4}, header)
		require.Equal(t, []int{3, 6}, first)
	})

	t.Run("数据库设置覆盖配置数组", func(t *testing.T) {
		gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
		repo := &gatewayForwardingSettingRepoStub{values: map[string]string{
			SettingKeyOpenAIStreamResponseHeaderRectifierTimeouts: `[5,8,10]`,
			SettingKeyOpenAIStreamFirstTokenRectifierTimeouts:     `[6,7,9]`,
		}}
		svc := NewSettingService(repo, &config.Config{Gateway: config.GatewayConfig{
			OpenAIStreamResponseHeaderRectifierTimeouts: []int{8, 10, 12},
			OpenAIStreamFirstTokenRectifierTimeouts:     []int{5, 8, 10},
		}})
		header, first := svc.GetOpenAIStreamRectifierTimeouts(t.Context())
		require.Equal(t, []int{5, 8, 10}, header)
		require.Equal(t, []int{6, 7, 9}, first)
	})

	t.Run("数据库数组过滤非正数并排序且空数组回退配置", func(t *testing.T) {
		gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
		repo := &gatewayForwardingSettingRepoStub{values: map[string]string{
			SettingKeyOpenAIStreamResponseHeaderRectifierTimeouts: `[10,0,5,-1]`,
			SettingKeyOpenAIStreamFirstTokenRectifierTimeouts:     `[]`,
		}}
		svc := NewSettingService(repo, &config.Config{Gateway: config.GatewayConfig{
			OpenAIStreamResponseHeaderRectifierTimeouts: []int{2, 4},
			OpenAIStreamFirstTokenRectifierTimeouts:     []int{6, 3},
		}})
		header, first := svc.GetOpenAIStreamRectifierTimeouts(t.Context())
		require.Equal(t, []int{5, 10}, header)
		require.Equal(t, []int{3, 6}, first)
	})
}

func TestSettingService_GetOpenAIStreamRectifierAdaptiveSettings(t *testing.T) {
	t.Run("数据库缺失返回默认值", func(t *testing.T) {
		gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
		repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
		svc := NewSettingService(repo, &config.Config{})

		require.False(t, svc.IsOpenAIStreamRectifierAdaptiveEnabled(t.Context()))
		require.Equal(t, DefaultOpenAIStreamRectifierAdaptiveSettings(), svc.GetOpenAIStreamRectifierAdaptiveSettings(t.Context()))
	})

	t.Run("数据库 JSON 非法或字段非法回退安全默认", func(t *testing.T) {
		gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
		repo := &gatewayForwardingSettingRepoStub{values: map[string]string{
			SettingKeyEnableOpenAIStreamRectifierAdaptive: "true",
			SettingKeyOpenAIStreamRectifierAdaptiveConfig: `{"window_seconds":-1,"response_header_quantile":1.5,"first_token_max_seconds":2}`,
		}}
		svc := NewSettingService(repo, &config.Config{})

		cfg := svc.GetOpenAIStreamRectifierAdaptiveSettings(t.Context())
		require.True(t, svc.IsOpenAIStreamRectifierAdaptiveEnabled(t.Context()))
		require.Equal(t, 120, cfg.WindowSeconds)
		require.Equal(t, 0.90, cfg.ResponseHeaderQuantile)
		require.Equal(t, 45, cfg.FirstTokenMaxSeconds)
	})
}

func TestAppendOpenAISettingsUpdates_PersistsOpenAITabFields(t *testing.T) {
	updates := map[string]string{}
	adaptiveSettings := DefaultOpenAIStreamRectifierAdaptiveSettings()
	adaptiveSettings.WindowSeconds = 240
	settings := &SystemSettings{EnableOpenAIStreamRectifier: false,
		EnableOpenAIStreamResponseHeaderRectifier:   false,
		EnableOpenAIStreamFirstTokenRectifier:       true,
		EnableOpenAIStreamRectifierAdaptive:         true,
		OpenAIStreamRectifierAdaptiveSettings:       adaptiveSettings,
		OpenAIStreamResponseHeaderRectifierTimeouts: []int{11, 13},
		OpenAIStreamFirstTokenRectifierTimeouts:     []int{7, 9},
		OpenAIUsageProbeMethod:                      "WHAM",
		OpenAIStickySessionNoSlotAction:             OpenAIStickySessionNoSlotActionExceedConcurrency,
		OpenAIWarmPoolEnabled:                       true,
		OpenAIWarmPoolBucketTargetSize:              10,
		OpenAIWarmPoolBucketRefillBelow:             3,
		OpenAIWarmPoolBucketSyncFillMin:             1,
		OpenAIWarmPoolBucketEntryTTLSeconds:         30,
		OpenAIWarmPoolBucketRefillCooldownSeconds:   15,
		OpenAIWarmPoolBucketRefillIntervalSeconds:   30,
		OpenAIWarmPoolGlobalTargetSize:              30,
		OpenAIWarmPoolGlobalRefillBelow:             10,
		OpenAIWarmPoolGlobalEntryTTLSeconds:         300,
		OpenAIWarmPoolGlobalRefillCooldownSeconds:   60,
		OpenAIWarmPoolGlobalRefillIntervalSeconds:   300,
		OpenAIWarmPoolNetworkErrorPoolSize:          3,
		OpenAIWarmPoolNetworkErrorEntryTTLSeconds:   120,
		OpenAIWarmPoolProbeMaxCandidates:            24,
		OpenAIWarmPoolProbeConcurrency:              4,
		OpenAIWarmPoolProbeTimeoutSeconds:           15,
		OpenAIWarmPoolProbeFailureCooldownSeconds:   120,
		OpenAIWarmPoolStartupGroupIDs:               []int64{9, 3, 9},
		OpenAIWarmPoolReleaseInactiveStartupGroups:  true,
	}

	require.NoError(t, appendOpenAISettingsUpdates(updates, settings))
	require.Equal(t, "false", updates[SettingKeyEnableOpenAIStreamResponseHeaderRectifier])
	require.Equal(t, "true", updates[SettingKeyEnableOpenAIStreamFirstTokenRectifier])
	require.Equal(t, "true", updates[SettingKeyEnableOpenAIStreamRectifierAdaptive])
	require.JSONEq(t, `{"window_seconds":240,"window_max_samples":300,"min_samples":50,"min_success_samples":20,"response_header_quantile":0.9,"first_token_quantile":0.95,"ewma_alpha":0.25,"response_header_min_seconds":3,"response_header_max_seconds":30,"response_header_hard_max_seconds":120,"first_token_min_seconds":3,"first_token_max_seconds":45,"first_token_hard_max_seconds":180,"max_increase_ratio":0.2,"max_decrease_ratio":0.25,"retry_rate_high_watermark":0.5,"retry_success_increase_threshold":0.6,"retry_success_freeze_threshold":0.3,"upstream_error_rate_gate":0.3,"exhausted_rate_gate":0.2,"decision_ttl_seconds":20,"freeze_min_seconds":180,"freeze_bad_windows":2,"recovery_good_windows":4,"probation_seconds":120,"min_retry_samples_for_gate":20}`, updates[SettingKeyOpenAIStreamRectifierAdaptiveConfig])
	require.Equal(t, "wham", updates[SettingKeyOpenAIUsageProbeMethod])
	require.Equal(t, OpenAIStickySessionNoSlotActionExceedConcurrency, updates[SettingKeyOpenAIStickySessionNoSlotAction])
	require.Equal(t, `[11,13]`, updates[SettingKeyOpenAIStreamResponseHeaderRectifierTimeouts])
	require.Equal(t, `[7,9]`, updates[SettingKeyOpenAIStreamFirstTokenRectifierTimeouts])
	require.Equal(t, "3,9", updates[SettingKeyOpenAIWarmPoolStartupGroupIDs])
	require.Equal(t, "true", updates[SettingKeyOpenAIWarmPoolReleaseInactiveStartupGroups])
}

func TestUpdateOpenAISettings_OnlyPersistsOpenAITabFields(t *testing.T) {
	repo := &gatewayForwardingSettingRepoStub{values: map[string]string{
		SettingKeySMTPHost:                          "smtp.example.com",
		SettingKeyEnableOpenAIStreamRectifier:       "true",
		SettingKeyOpenAIWarmPoolStartupGroupIDs:     "5",
		SettingKeyOpenAIUsageProbeMethod:            "wham",
		SettingKeyOpenAIWarmPoolProbeConcurrency:    "4",
		SettingKeyOpenAIWarmPoolProbeTimeoutSeconds: "15",
	}}
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	openAIWarmPoolSF.Forget("openai_warm_pool")
	openAIWarmPoolCache.Store((*cachedOpenAIWarmPoolSettings)(nil))
	svc := NewSettingService(repo, &config.Config{})
	adaptiveSettings := DefaultOpenAIStreamRectifierAdaptiveSettings()
	adaptiveSettings.WindowSeconds = 240

	err := svc.UpdateOpenAISettings(context.Background(), &SystemSettings{EnableOpenAIStreamRectifier: false,
		EnableOpenAIStreamResponseHeaderRectifier:   false,
		EnableOpenAIStreamFirstTokenRectifier:       true,
		EnableOpenAIStreamRectifierAdaptive:         true,
		OpenAIStreamRectifierAdaptiveSettings:       adaptiveSettings,
		OpenAIStreamResponseHeaderRectifierTimeouts: []int{11, 13},
		OpenAIStreamFirstTokenRectifierTimeouts:     []int{7, 9},
		OpenAIUsageProbeMethod:                      "responses",
		OpenAIStickySessionNoSlotAction:             OpenAIStickySessionNoSlotActionSwitchAccount,
		OpenAIWarmPoolEnabled:                       true,
		OpenAIWarmPoolBucketTargetSize:              10,
		OpenAIWarmPoolBucketRefillBelow:             3,
		OpenAIWarmPoolBucketSyncFillMin:             1,
		OpenAIWarmPoolBucketEntryTTLSeconds:         30,
		OpenAIWarmPoolBucketRefillCooldownSeconds:   15,
		OpenAIWarmPoolBucketRefillIntervalSeconds:   30,
		OpenAIWarmPoolGlobalTargetSize:              30,
		OpenAIWarmPoolGlobalRefillBelow:             10,
		OpenAIWarmPoolGlobalEntryTTLSeconds:         300,
		OpenAIWarmPoolGlobalRefillCooldownSeconds:   60,
		OpenAIWarmPoolGlobalRefillIntervalSeconds:   300,
		OpenAIWarmPoolNetworkErrorPoolSize:          3,
		OpenAIWarmPoolNetworkErrorEntryTTLSeconds:   120,
		OpenAIWarmPoolProbeMaxCandidates:            24,
		OpenAIWarmPoolProbeConcurrency:              6,
		OpenAIWarmPoolProbeTimeoutSeconds:           20,
		OpenAIWarmPoolProbeFailureCooldownSeconds:   180,
		OpenAIWarmPoolStartupGroupIDs:               []int64{9, 3, 9},
		OpenAIWarmPoolReleaseInactiveStartupGroups:  true,
	})
	require.NoError(t, err)
	require.Equal(t, "smtp.example.com", repo.values[SettingKeySMTPHost])
	require.Equal(t, "false", repo.values[SettingKeyEnableOpenAIStreamRectifier])
	require.Equal(t, "false", repo.values[SettingKeyEnableOpenAIStreamResponseHeaderRectifier])
	require.Equal(t, "true", repo.values[SettingKeyEnableOpenAIStreamFirstTokenRectifier])
	require.Equal(t, "true", repo.values[SettingKeyEnableOpenAIStreamRectifierAdaptive])
	require.JSONEq(t, `{"window_seconds":240,"window_max_samples":300,"min_samples":50,"min_success_samples":20,"response_header_quantile":0.9,"first_token_quantile":0.95,"ewma_alpha":0.25,"response_header_min_seconds":3,"response_header_max_seconds":30,"response_header_hard_max_seconds":120,"first_token_min_seconds":3,"first_token_max_seconds":45,"first_token_hard_max_seconds":180,"max_increase_ratio":0.2,"max_decrease_ratio":0.25,"retry_rate_high_watermark":0.5,"retry_success_increase_threshold":0.6,"retry_success_freeze_threshold":0.3,"upstream_error_rate_gate":0.3,"exhausted_rate_gate":0.2,"decision_ttl_seconds":20,"freeze_min_seconds":180,"freeze_bad_windows":2,"recovery_good_windows":4,"probation_seconds":120,"min_retry_samples_for_gate":20}`, repo.values[SettingKeyOpenAIStreamRectifierAdaptiveConfig])
	require.Equal(t, "responses", repo.values[SettingKeyOpenAIUsageProbeMethod])
	require.Equal(t, OpenAIStickySessionNoSlotActionSwitchAccount, repo.values[SettingKeyOpenAIStickySessionNoSlotAction])
	require.Equal(t, "3,9", repo.values[SettingKeyOpenAIWarmPoolStartupGroupIDs])
	require.Equal(t, "true", repo.values[SettingKeyOpenAIWarmPoolReleaseInactiveStartupGroups])
	require.False(t, svc.IsOpenAIStreamRectifierEnabled(context.Background()))
	require.True(t, svc.IsOpenAIStreamRectifierAdaptiveEnabled(context.Background()))
	require.Equal(t, 240, svc.GetOpenAIStreamRectifierAdaptiveSettings(context.Background()).WindowSeconds)
	require.Equal(t, []int64{3, 9}, svc.GetOpenAIWarmPoolSettings(context.Background()).StartupGroupIDs)
}

func TestApplyOpenAISettingsFromMap_LoadsGatewayAndWarmPoolFields(t *testing.T) {
	result := &SystemSettings{}
	settings := map[string]string{
		SettingKeyEnableOpenAIStreamRectifier:                 "false",
		SettingKeyEnableOpenAIStreamResponseHeaderRectifier:   "false",
		SettingKeyEnableOpenAIStreamFirstTokenRectifier:       "true",
		SettingKeyEnableOpenAIStreamRectifierAdaptive:         "true",
		SettingKeyOpenAIStreamRectifierAdaptiveConfig:         `{"window_seconds":240}`,
		SettingKeyOpenAIStreamResponseHeaderRectifierTimeouts: `[11,13]`,
		SettingKeyOpenAIStreamFirstTokenRectifierTimeouts:     `[7,9]`,
		SettingKeyOpenAIUsageProbeMethod:                      "WHAM",
		SettingKeyOpenAIStickySessionNoSlotAction:             OpenAIStickySessionNoSlotActionExceedConcurrency,
		SettingKeyOpenAIWarmPoolEnabled:                       "true",
		SettingKeyOpenAIWarmPoolBucketTargetSize:              "10",
		SettingKeyOpenAIWarmPoolBucketRefillBelow:             "3",
		SettingKeyOpenAIWarmPoolBucketSyncFillMin:             "1",
		SettingKeyOpenAIWarmPoolBucketEntryTTLSeconds:         "30",
		SettingKeyOpenAIWarmPoolBucketRefillCooldownSeconds:   "15",
		SettingKeyOpenAIWarmPoolBucketRefillIntervalSeconds:   "30",
		SettingKeyOpenAIWarmPoolGlobalTargetSize:              "30",
		SettingKeyOpenAIWarmPoolGlobalRefillBelow:             "10",
		SettingKeyOpenAIWarmPoolGlobalEntryTTLSeconds:         "300",
		SettingKeyOpenAIWarmPoolGlobalRefillCooldownSeconds:   "60",
		SettingKeyOpenAIWarmPoolGlobalRefillIntervalSeconds:   "300",
		SettingKeyOpenAIWarmPoolNetworkErrorPoolSize:          "3",
		SettingKeyOpenAIWarmPoolNetworkErrorEntryTTLSeconds:   "120",
		SettingKeyOpenAIWarmPoolProbeMaxCandidates:            "24",
		SettingKeyOpenAIWarmPoolProbeConcurrency:              "4",
		SettingKeyOpenAIWarmPoolProbeTimeoutSeconds:           "15",
		SettingKeyOpenAIWarmPoolProbeFailureCooldownSeconds:   "120",
		SettingKeyOpenAIWarmPoolStartupGroupIDs:               "9,3,9",
		SettingKeyOpenAIWarmPoolReleaseInactiveStartupGroups:  "true",
	}

	applyOpenAISettingsFromMap(result, settings, &config.Config{})
	require.False(t, result.EnableOpenAIStreamRectifier)
	require.False(t, result.EnableOpenAIStreamResponseHeaderRectifier)
	require.True(t, result.EnableOpenAIStreamFirstTokenRectifier)
	require.True(t, result.EnableOpenAIStreamRectifierAdaptive)
	require.Equal(t, 240, result.OpenAIStreamRectifierAdaptiveSettings.WindowSeconds)
	require.Equal(t, []int{11, 13}, result.OpenAIStreamResponseHeaderRectifierTimeouts)
	require.Equal(t, []int{7, 9}, result.OpenAIStreamFirstTokenRectifierTimeouts)
	require.Equal(t, "wham", result.OpenAIUsageProbeMethod)
	require.Equal(t, OpenAIStickySessionNoSlotActionExceedConcurrency, result.OpenAIStickySessionNoSlotAction)
	require.True(t, result.OpenAIWarmPoolEnabled)
	require.Equal(t, []int64{3, 9}, result.OpenAIWarmPoolStartupGroupIDs)
	require.True(t, result.OpenAIWarmPoolReleaseInactiveStartupGroups)
}

func TestSettingService_OpenAILoginImageRequestCooldownDefaultsAndNormalizes(t *testing.T) {
	ctx := context.Background()
	repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})

	require.Equal(t, 60, svc.GetOpenAILoginImageRequestCooldownSeconds(ctx))

	repo.values[SettingKeyOpenAILoginImageRequestCooldownSeconds] = "42"
	require.Equal(t, 42, svc.GetOpenAILoginImageRequestCooldownSeconds(ctx))

	repo.values[SettingKeyOpenAILoginImageRequestCooldownSeconds] = "-1"
	require.Equal(t, 0, svc.GetOpenAILoginImageRequestCooldownSeconds(ctx))

	repo.values[SettingKeyOpenAILoginImageRequestCooldownSeconds] = "7200"
	require.Equal(t, 3600, svc.GetOpenAILoginImageRequestCooldownSeconds(ctx))
}

func TestUpdateOpenAISettings_PersistsLoginImageRequestCooldown(t *testing.T) {
	repo := &gatewayForwardingSettingRepoStub{values: map[string]string{}}
	svc := NewSettingService(repo, &config.Config{})

	err := svc.UpdateOpenAISettings(context.Background(), &SystemSettings{OpenAILoginImageRequestCooldownSeconds: 42})

	require.NoError(t, err)
	require.Equal(t, "42", repo.values[SettingKeyOpenAILoginImageRequestCooldownSeconds])
	require.Equal(t, 42, svc.getGatewayForwardingSettings(context.Background()).openAILoginImageRequestCooldownSeconds)
}
