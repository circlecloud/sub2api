package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type openAIInstructionsSettingRepo struct {
	warmPoolSettingRepoStub
	batchCalls int
	batchErr   error
	batchKeys  []string
}

func (r *openAIInstructionsSettingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	r.batchCalls++
	r.batchKeys = append([]string{}, keys...)
	if r.batchErr != nil {
		return nil, r.batchErr
	}
	return r.warmPoolSettingRepoStub.GetMultiple(ctx, keys)
}

func newOpenAIInstructionsSettingService(t *testing.T, raw string) (*SettingService, *openAIInstructionsSettingRepo) {
	t.Helper()
	previous, _ := gatewayForwardingCache.Load().(*cachedGatewayForwardingSettings)
	gatewayForwardingSF.Forget("gateway_forwarding")
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() {
		gatewayForwardingSF.Forget("gateway_forwarding")
		gatewayForwardingCache.Store(previous)
	})
	repo := &openAIInstructionsSettingRepo{warmPoolSettingRepoStub: warmPoolSettingRepoStub{values: map[string]string{}}}
	if raw != "" {
		repo.values[SettingKeyOpenAIResponsesDeveloperPrefixModels] = raw
	}
	return NewSettingService(repo, &config.Config{}), repo
}

func TestOpenAIResponsesDeveloperPrefixSettings_ReadAndCache(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		fail      bool
		want      []string
	}{
		{"missing", "", false, DefaultOpenAIResponsesDeveloperPrefixModels()},
		{"read failure", `[]`, true, DefaultOpenAIResponsesDeveloperPrefixModels()},
		{"invalid", `[1]`, false, DefaultOpenAIResponsesDeveloperPrefixModels()},
		{"null", `null`, false, DefaultOpenAIResponsesDeveloperPrefixModels()},
		{"disabled", `[]`, false, []string{}},
		{"custom normalized", `[" custom ","", "custom", "Custom"]`, false, []string{"custom", "Custom"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, repo := newOpenAIInstructionsSettingService(t, tc.raw)
			if tc.fail {
				repo.batchErr = errors.New("storage unavailable")
			}
			got := svc.GetOpenAIResponsesDeveloperPrefixModels(context.Background())
			require.Equal(t, tc.want, got)
			if len(got) > 0 {
				got[0] = "mutated"
			}
			require.Equal(t, tc.want, svc.GetOpenAIResponsesDeveloperPrefixModels(context.Background()))
			require.Equal(t, 1, repo.batchCalls)
			require.Contains(t, repo.batchKeys, SettingKeyOpenAIResponsesDeveloperPrefixModels)
			require.Contains(t, repo.batchKeys, SettingKeyOpenAITTFTMode)
		})
	}
}

func TestOpenAIResponsesDeveloperPrefixSettings_UpdateRefreshAndOmission(t *testing.T) {
	svc, repo := newOpenAIInstructionsSettingService(t, "")
	ctx := context.Background()
	require.Equal(t, DefaultOpenAIResponsesDeveloperPrefixModels(), svc.GetOpenAIResponsesDeveloperPrefixModels(ctx))
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{`[" custom ", "", "custom", "Custom"]`, []string{"custom", "Custom"}},
		{`[]`, []string{}},
	} {
		settings, err := svc.GetAllSettings(ctx)
		require.NoError(t, err)
		require.NoError(t, svc.UpdateOpenAISettingsWithAdditionalUpdates(ctx, settings, map[string]string{SettingKeyOpenAIResponsesDeveloperPrefixModels: tc.raw}))
		require.Equal(t, tc.want, svc.GetOpenAIResponsesDeveloperPrefixModels(ctx))
		stored := repo.values[SettingKeyOpenAIResponsesDeveloperPrefixModels]
		require.NoError(t, svc.UpdateOpenAISettings(ctx, settings))
		require.Equal(t, stored, repo.values[SettingKeyOpenAIResponsesDeveloperPrefixModels])
		require.Equal(t, tc.want, svc.GetOpenAIResponsesDeveloperPrefixModels(ctx))
		// A general settings update publishes a fresh forwarding snapshot too.
		svc.refreshCachedSettingsWithGatewayInvalidation(settings, false)
		require.Equal(t, tc.want, svc.GetOpenAIResponsesDeveloperPrefixModels(ctx))
	}
	// A snapshot produced before the list was loaded must be reloaded in batch.
	gatewayForwardingCache.Store(&cachedGatewayForwardingSettings{expiresAt: time.Now().Add(time.Minute).UnixNano()})
	require.Equal(t, []string{}, svc.GetOpenAIResponsesDeveloperPrefixModels(ctx))
}

func TestOpenAIResponsesDeveloperPrefixSettings_InvalidUpdatePreservesStorage(t *testing.T) {
	svc, repo := newOpenAIInstructionsSettingService(t, `["custom"]`)
	ctx := context.Background()
	settings, err := svc.GetAllSettings(ctx)
	require.NoError(t, err)
	for _, raw := range []string{`null`, `[1]`, `{}`, `"custom"`} {
		t.Run(raw, func(t *testing.T) {
			err := svc.UpdateOpenAISettingsWithAdditionalUpdates(ctx, settings, map[string]string{SettingKeyOpenAIResponsesDeveloperPrefixModels: raw})
			require.Error(t, err)
			require.Equal(t, `["custom"]`, repo.values[SettingKeyOpenAIResponsesDeveloperPrefixModels])
		})
	}
}

func TestOpenAIResponsesDeveloperPrefixSettings_ExpiredReadFailureUsesDefaults(t *testing.T) {
	svc, repo := newOpenAIInstructionsSettingService(t, `[]`)
	ctx := context.Background()
	require.Equal(t, []string{}, svc.GetOpenAIResponsesDeveloperPrefixModels(ctx))
	repo.batchErr = errors.New("storage unavailable")
	expireGatewayForwardingSettingsCache()
	require.Equal(t, DefaultOpenAIResponsesDeveloperPrefixModels(), svc.GetOpenAIResponsesDeveloperPrefixModels(ctx))
	require.Equal(t, 2, repo.batchCalls)
}

func TestOpenAIResponsesDeveloperPrefixSettings_PlatformBoundary(t *testing.T) {
	for _, platform := range []string{PlatformOpenAI, PlatformAnthropic, PlatformDeepseek, PlatformKimi, PlatformGrok} {
		t.Run(platform, func(t *testing.T) {
			var svc *SettingService
			body := []byte(`{"model":"gpt-6.2-sol","instructions":"rules","input":[]}`)
			wire, err := svc.migrateOpenAIResponsesInstructions(context.Background(), &Account{Platform: platform}, body, "")
			require.NoError(t, err)
			require.Equal(t, platform != PlatformOpenAI, gjson.GetBytes(wire, "instructions").Exists())
		})
	}
}
