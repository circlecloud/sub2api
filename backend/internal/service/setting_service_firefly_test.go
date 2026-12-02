package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFireFlySettings_DefaultValues(t *testing.T) {
	svc := newFireFlyTestSettingService(newFireFlyTestSettingRepo())

	settings, err := svc.GetFireFlySettings(context.Background())

	require.NoError(t, err)
	require.Equal(t, "https://firefly-3p.ff.adobe.io", settings.BaseURL)
	require.Equal(t, "https://adobeid-na1.services.adobe.com/ims/check/v6/token?jslVersion=v2-v0.54.0-3-g58cfcb7", settings.IMSTokenURL)
	require.Equal(t, "clio-playground-web", settings.ClientID)
	require.Equal(t, "https://firefly.adobe.com", settings.Origin)
	require.Equal(t, "https://firefly.adobe.com/", settings.Referer)
	require.Equal(t, "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36", settings.UserAgent)
	require.Equal(t, defaultFireFlyTokenScope, settings.TokenScope)
	require.Equal(t, "https://bks.adobe.io/v1/feature-auth-profile?include-feature-cost=true&include-effective-quota-balance=true", settings.FeatureAuthProfileURL)
	require.Equal(t, "https://ims-na1.adobelogin.com/ims/validate_token/v1?jslVersion=v2-v0.54.0-3-g58cfcb7", settings.IMSValidateTokenURL)
	require.Equal(t, "/v2/3p-images/generate-async", settings.GeneratePath)
	require.Equal(t, "/v2/storage/image", settings.UploadImagePath)
	require.Equal(t, 30, settings.PollAttempts)
	require.Equal(t, 4, settings.PollIntervalSeconds)
	require.Equal(t, 45, settings.DeviceTTLSeconds)
	require.Equal(t, "gpt-image-2", settings.DefaultModelID)
	require.Empty(t, settings.DefaultModelVersion)
	require.Equal(t, FireFlySessionPoolModeAccount, settings.SessionPoolMode)
	require.False(t, settings.SessionWarmPoolEnabled)
	require.Zero(t, settings.SessionWarmPoolTargetReady)
	require.Zero(t, settings.SessionWarmPoolLowWatermark)
	require.Equal(t, 1, settings.SessionWarmPoolPerProxyTarget)
	require.Equal(t, 1, settings.SessionWarmPoolRefillBatchSize)
	require.Equal(t, 30, settings.SessionWarmPoolRefillIntervalSeconds)
	require.Equal(t, 60, settings.SessionWarmPoolProxyCooldownSeconds)
	require.Equal(t, 0, settings.Session429Switches)
	require.Equal(t, 5, settings.ReferenceDownloadRetries)
	require.Equal(t, 5, settings.ResultDownloadRetries)
	require.Equal(t, []FireFlyModelMapping{
		{ModelID: "gpt-image-2", UpstreamModelID: "gpt-image", UpstreamModelVersion: "2"},
		{ModelID: "gpt-image-1.5", UpstreamModelID: "gpt-image", UpstreamModelVersion: "1.5"},
		{ModelID: "gpt-image-1", UpstreamModelID: "gpt-image", UpstreamModelVersion: "1"},
		{ModelID: "imagen-4", UpstreamModelID: "imagen", UpstreamModelVersion: "4.0-generate-preview"},
		{ModelID: "imagen-3", UpstreamModelID: "imagen", UpstreamModelVersion: "3.0-generate-002"},
		{ModelID: "gemini-flash-3", UpstreamModelID: "gemini-flash", UpstreamModelVersion: "nano-banana-3"},
		{ModelID: "gemini-flash-1", UpstreamModelID: "gemini-flash", UpstreamModelVersion: "nano-banana"},
		{ModelID: "flux-pro", UpstreamModelID: "fluxPro", UpstreamModelVersion: "1.1"},
		{ModelID: "flux-ultra", UpstreamModelID: "fluxUltra", UpstreamModelVersion: "1.1"},
		{ModelID: "flux-pro-2", UpstreamModelID: "flux", UpstreamModelVersion: "fluxPro-2"},
		{ModelID: "flux-kontext-pro", UpstreamModelID: "flux", UpstreamModelVersion: "fluxKontextPro"},
		{ModelID: "flux-kontext-max", UpstreamModelID: "flux", UpstreamModelVersion: "fluxKontextMax"},
		{ModelID: "runway", UpstreamModelID: "runway-gen4-image", UpstreamModelVersion: ""},
	}, settings.ModelMappings)
}

func TestFireFlySettings_RoundTripTrimsValues(t *testing.T) {
	repo := newFireFlyTestSettingRepo()
	svc := newFireFlyTestSettingService(repo)
	ctx := context.Background()

	err := svc.UpdateFireFlySettings(ctx, &FireFlySettings{
		BaseURL:                              " http://firefly.local ",
		IMSTokenURL:                          " https://ims.local/token?jslVersion=custom&other=1 ",
		ClientID:                             " custom-client ",
		Origin:                               " https://origin.local ",
		Referer:                              " https://referer.local/app/ ",
		UserAgent:                            " custom-agent ",
		TokenScope:                           " scope-a,scope-b ",
		FeatureAuthProfileURL:                " https://bks.local/profile?quota=1 ",
		IMSValidateTokenURL:                  " https://ims.local/validate?version=1 ",
		GeneratePath:                         " https://generate.local/v2/custom/generate?mode=async ",
		UploadImagePath:                      " /v2/custom/upload ",
		PollAttempts:                         12,
		PollIntervalSeconds:                  5,
		DeviceTTLSeconds:                     60,
		DefaultModelID:                       " custom-model ",
		DefaultModelVersion:                  " 3 ",
		SessionPoolMode:                      " global_proxy ",
		SessionWarmPoolEnabled:               true,
		SessionWarmPoolTargetReady:           20,
		SessionWarmPoolLowWatermark:          8,
		SessionWarmPoolPerProxyTarget:        3,
		SessionWarmPoolRefillBatchSize:       5,
		SessionWarmPoolRefillIntervalSeconds: 12,
		SessionWarmPoolProxyCooldownSeconds:  90,
		Session429Switches:                   4,
		ReferenceDownloadRetries:             3,
		ResultDownloadRetries:                7,
		ModelMappings: []FireFlyModelMapping{
			{ModelID: " custom-model ", UpstreamModelID: " upstream-custom ", UpstreamModelVersion: " 3 "},
			{ModelID: " gpt-image-2 ", UpstreamModelID: " gpt-image ", UpstreamModelVersion: " 2 "},
			{ModelID: "imagen-4", UpstreamModelID: " imagen ", UpstreamModelVersion: " 4.0-generate-preview "},
			{ModelID: "gpt-image-2", UpstreamModelID: "ignored", UpstreamModelVersion: "ignored"},
		},
	})
	require.NoError(t, err)

	settings, err := svc.GetFireFlySettings(ctx)
	require.NoError(t, err)
	require.Equal(t, "http://firefly.local", settings.BaseURL)
	require.Equal(t, "https://ims.local/token?jslVersion=custom&other=1", settings.IMSTokenURL)
	require.Equal(t, "custom-client", settings.ClientID)
	require.Equal(t, "https://origin.local", settings.Origin)
	require.Equal(t, "https://referer.local/app/", settings.Referer)
	require.Equal(t, "custom-agent", settings.UserAgent)
	require.Equal(t, "scope-a,scope-b", settings.TokenScope)
	require.Equal(t, "https://bks.local/profile?quota=1", settings.FeatureAuthProfileURL)
	require.Equal(t, "https://ims.local/validate?version=1", settings.IMSValidateTokenURL)
	require.Equal(t, "https://generate.local/v2/custom/generate?mode=async", settings.GeneratePath)
	require.Equal(t, "/v2/custom/upload", settings.UploadImagePath)
	require.Equal(t, 12, settings.PollAttempts)
	require.Equal(t, 5, settings.PollIntervalSeconds)
	require.Equal(t, 60, settings.DeviceTTLSeconds)
	require.Equal(t, "custom-model", settings.DefaultModelID)
	require.Equal(t, "3", settings.DefaultModelVersion)
	require.Equal(t, FireFlySessionPoolModeGlobalProxy, settings.SessionPoolMode)
	require.True(t, settings.SessionWarmPoolEnabled)
	require.Equal(t, 20, settings.SessionWarmPoolTargetReady)
	require.Equal(t, 8, settings.SessionWarmPoolLowWatermark)
	require.Equal(t, 3, settings.SessionWarmPoolPerProxyTarget)
	require.Equal(t, 5, settings.SessionWarmPoolRefillBatchSize)
	require.Equal(t, 12, settings.SessionWarmPoolRefillIntervalSeconds)
	require.Equal(t, 90, settings.SessionWarmPoolProxyCooldownSeconds)
	require.Equal(t, 4, settings.Session429Switches)
	require.Equal(t, 3, settings.ReferenceDownloadRetries)
	require.Equal(t, 7, settings.ResultDownloadRetries)
	require.Equal(t, "4", repo.storedValue(SettingKeyFireFly429SessionSwitches))
	require.Equal(t, "3", repo.storedValue(SettingKeyFireFlyReferenceDownloadRetries))
	require.Equal(t, "7", repo.storedValue(SettingKeyFireFlyResultDownloadRetries))
	require.Equal(t, []FireFlyModelMapping{
		{ModelID: "custom-model", UpstreamModelID: "upstream-custom", UpstreamModelVersion: "3"},
		{ModelID: "gpt-image-2", UpstreamModelID: "gpt-image", UpstreamModelVersion: "2"},
		{ModelID: "imagen-4", UpstreamModelID: "imagen", UpstreamModelVersion: "4.0-generate-preview"},
	}, settings.ModelMappings)
	require.JSONEq(t, `[
		{"model_id":"custom-model","upstream_model_id":"upstream-custom","upstream_model_version":"3"},
		{"model_id":"gpt-image-2","upstream_model_id":"gpt-image","upstream_model_version":"2"},
		{"model_id":"imagen-4","upstream_model_id":"imagen","upstream_model_version":"4.0-generate-preview"}
	]`, repo.storedValue(SettingKeyFireFlyModelMappings))
	require.NotContains(t, repo.snapshot(), SettingKeyFireFlyModelIDs)
}

func TestFireFlySettings_UpdateInvalidatesGatewayAvailableModelsCache(t *testing.T) {
	ctx := context.Background()
	groupID := int64(93007)
	accountRepo := &modelsListAccountRepoStub{byGroup: map[int64][]Account{
		groupID: {
			{
				ID:          930071,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeFireFly,
				Status:      StatusActive,
				Schedulable: true,
			},
		},
	}}
	settingSvc := newFireFlyTestSettingService(newFireFlyTestSettingRepo())
	initial := defaultFireFlySettings()
	initial.DefaultModelID = "firefly-v1"
	initial.ModelMappings = []FireFlyModelMapping{{ModelID: "firefly-v1", UpstreamModelID: "upstream-v1"}}
	require.NoError(t, settingSvc.UpdateFireFlySettings(ctx, initial))
	gatewaySvc := newOpenAIModelsListGatewayServiceForTest(accountRepo, settingSvc)

	require.Equal(t, []string{"firefly-v1"}, gatewaySvc.GetAvailableModels(ctx, &groupID, PlatformOpenAI))
	require.Equal(t, int64(1), accountRepo.listByGroupCalls.Load())

	updated := defaultFireFlySettings()
	updated.DefaultModelID = "firefly-v2"
	updated.ModelMappings = []FireFlyModelMapping{{ModelID: "firefly-v2", UpstreamModelID: "upstream-v2"}}
	require.NoError(t, settingSvc.UpdateFireFlySettings(ctx, updated))

	require.Equal(t, []string{"firefly-v2"}, gatewaySvc.GetAvailableModels(ctx, &groupID, PlatformOpenAI))
	require.Equal(t, int64(2), accountRepo.listByGroupCalls.Load())
}

func TestFireFlySettings_LegacyModelIDsMigratesToMappings(t *testing.T) {
	repo := newFireFlyTestSettingRepo()
	repo.setValue(SettingKeyFireFlyModelIDs, `[" gpt-image-2 ","gpt-image-1.5","gpt-image-1","custom-x","gpt-image-2"]`)
	svc := newFireFlyTestSettingService(repo)

	settings, err := svc.GetFireFlySettings(context.Background())

	require.NoError(t, err)
	require.Equal(t, []FireFlyModelMapping{
		{ModelID: "gpt-image-2", UpstreamModelID: "gpt-image", UpstreamModelVersion: "2"},
		{ModelID: "gpt-image-1.5", UpstreamModelID: "gpt-image", UpstreamModelVersion: "1.5"},
		{ModelID: "gpt-image-1", UpstreamModelID: "gpt-image", UpstreamModelVersion: "1"},
		{ModelID: "custom-x", UpstreamModelID: "custom-x", UpstreamModelVersion: ""},
	}, settings.ModelMappings)
}

func TestFireFlySettings_LegacyModelIDsUpdateWritesCanonicalMappings(t *testing.T) {
	repo := newFireFlyTestSettingRepo()
	svc := newFireFlyTestSettingService(repo)
	ctx := context.Background()
	wantMappings := []FireFlyModelMapping{
		{ModelID: "custom-image", UpstreamModelID: "custom-upstream", UpstreamModelVersion: "v1"},
		{ModelID: "gpt-image-2", UpstreamModelID: "gpt-image", UpstreamModelVersion: "2"},
	}

	err := svc.UpdateFireFlySettingsFields(ctx, &FireFlySettings{
		BaseURL:                  "https://firefly.example.com",
		IMSTokenURL:              "https://ims.example.com/token",
		ClientID:                 defaultFireFlyClientID,
		Origin:                   defaultFireFlyOrigin,
		Referer:                  defaultFireFlyReferer,
		UserAgent:                defaultFireFlyUserAgent,
		TokenScope:               defaultFireFlyTokenScope,
		FeatureAuthProfileURL:    defaultFireFlyFeatureAuthProfileURL,
		IMSValidateTokenURL:      defaultFireFlyIMSValidateTokenURL,
		GeneratePath:             "/v2/generate",
		UploadImagePath:          "/v2/upload",
		PollAttempts:             30,
		PollIntervalSeconds:      4,
		DeviceTTLSeconds:         45,
		Session429Switches:       0,
		ReferenceDownloadRetries: 5,
		ResultDownloadRetries:    5,
		DefaultModelID:           "gpt-image-2",
		DefaultModelVersion:      "",
		ModelMappings:            wantMappings,
	}, []string{SettingKeyFireFlyModelIDs})
	require.NoError(t, err)

	require.JSONEq(t, `[
		{"model_id":"custom-image","upstream_model_id":"custom-upstream","upstream_model_version":"v1"},
		{"model_id":"gpt-image-2","upstream_model_id":"gpt-image","upstream_model_version":"2"}
	]`, repo.storedValue(SettingKeyFireFlyModelMappings))
	require.NotContains(t, repo.snapshot(), SettingKeyFireFlyModelIDs)

	settings, err := svc.GetFireFlySettings(ctx)
	require.NoError(t, err)
	require.Equal(t, wantMappings, settings.ModelMappings)
}

func TestFireFlySettings_UpdateFieldsPersistsRetrySettingsPartially(t *testing.T) {
	repo := newFireFlyTestSettingRepo()
	svc := newFireFlyTestSettingService(repo)
	ctx := context.Background()

	settings, err := svc.GetFireFlySettings(ctx)
	require.NoError(t, err)
	settings.Session429Switches = 10
	settings.ReferenceDownloadRetries = 1
	settings.ResultDownloadRetries = 10

	err = svc.UpdateFireFlySettingsFields(ctx, settings, []string{
		SettingKeyFireFly429SessionSwitches,
		SettingKeyFireFlyReferenceDownloadRetries,
		SettingKeyFireFlyResultDownloadRetries,
	})

	require.NoError(t, err)
	require.Equal(t, "10", repo.storedValue(SettingKeyFireFly429SessionSwitches))
	require.Equal(t, "1", repo.storedValue(SettingKeyFireFlyReferenceDownloadRetries))
	require.Equal(t, "10", repo.storedValue(SettingKeyFireFlyResultDownloadRetries))
	require.NotContains(t, repo.snapshot(), SettingKeyFireFlyBaseURL)
}

func TestFireFlySettings_OriginAllowsHTTPSSchemeHostAndPortOnly(t *testing.T) {
	for _, origin := range []string{
		"http://origin.example.test",
		"https://origin.example.test",
		"https://origin.example.test:8443",
	} {
		t.Run(origin, func(t *testing.T) {
			require.NoError(t, validateFireFlyOrigin("firefly_origin", origin))
		})
	}

	require.NoError(t, validateFireFlyHTTPURL("firefly_referer", "https://referer.example.test/editor/path?source=firefly"))
}

func TestFireFlySettings_ValidationRejectsInvalidValues(t *testing.T) {
	svc := newFireFlyTestSettingService(newFireFlyTestSettingRepo())
	ctx := context.Background()
	base := func() *FireFlySettings {
		return &FireFlySettings{
			BaseURL:                              "https://firefly.example.com",
			IMSTokenURL:                          "https://ims.example.com/token",
			ClientID:                             defaultFireFlyClientID,
			Origin:                               defaultFireFlyOrigin,
			Referer:                              defaultFireFlyReferer,
			UserAgent:                            defaultFireFlyUserAgent,
			TokenScope:                           defaultFireFlyTokenScope,
			FeatureAuthProfileURL:                defaultFireFlyFeatureAuthProfileURL,
			IMSValidateTokenURL:                  defaultFireFlyIMSValidateTokenURL,
			GeneratePath:                         "/v2/generate",
			UploadImagePath:                      "/v2/upload",
			PollAttempts:                         30,
			PollIntervalSeconds:                  4,
			DeviceTTLSeconds:                     45,
			DefaultModelID:                       "gpt-image-2",
			DefaultModelVersion:                  "",
			SessionPoolMode:                      FireFlySessionPoolModeAccount,
			SessionWarmPoolTargetReady:           0,
			SessionWarmPoolLowWatermark:          0,
			SessionWarmPoolPerProxyTarget:        1,
			SessionWarmPoolRefillBatchSize:       1,
			SessionWarmPoolRefillIntervalSeconds: 30,
			SessionWarmPoolProxyCooldownSeconds:  60,
			Session429Switches:                   0,
			ReferenceDownloadRetries:             5,
			ResultDownloadRetries:                5,
			ModelMappings: []FireFlyModelMapping{
				{ModelID: "gpt-image-2", UpstreamModelID: "gpt-image", UpstreamModelVersion: "2"},
				{ModelID: "imagen-4", UpstreamModelID: "imagen", UpstreamModelVersion: "4.0-generate-preview"},
			},
		}
	}

	tests := []struct {
		name   string
		mutate func(*FireFlySettings)
		want   string
	}{
		{"base_url_scheme", func(s *FireFlySettings) { s.BaseURL = "ftp://firefly.example.com" }, "base_url"},
		{"ims_token_url_scheme", func(s *FireFlySettings) { s.IMSTokenURL = "ftp://ims.example.com/token" }, "ims_token_url"},
		{"client_id_empty", func(s *FireFlySettings) { s.ClientID = " " }, "client_id"},
		{"origin_scheme", func(s *FireFlySettings) { s.Origin = "ftp://origin.example.com" }, "origin"},
		{"origin_userinfo", func(s *FireFlySettings) { s.Origin = "https://user:pass@origin.example.com" }, "origin"},
		{"origin_path", func(s *FireFlySettings) { s.Origin = "https://origin.example.com/app" }, "origin"},
		{"origin_trailing_slash", func(s *FireFlySettings) { s.Origin = "https://origin.example.com/" }, "origin"},
		{"origin_query", func(s *FireFlySettings) { s.Origin = "https://origin.example.com?source=firefly" }, "origin"},
		{"origin_fragment", func(s *FireFlySettings) { s.Origin = "https://origin.example.com#editor" }, "origin"},
		{"referer_scheme", func(s *FireFlySettings) { s.Referer = "mailto:test@example.com" }, "referer"},
		{"user_agent_empty", func(s *FireFlySettings) { s.UserAgent = " " }, "user_agent"},
		{"token_scope_empty", func(s *FireFlySettings) { s.TokenScope = " " }, "token_scope"},
		{"feature_auth_url_scheme", func(s *FireFlySettings) { s.FeatureAuthProfileURL = "ftp://bks.example.com/profile" }, "feature_auth_profile_url"},
		{"ims_validate_url_scheme", func(s *FireFlySettings) { s.IMSValidateTokenURL = "ftp://ims.example.com/validate" }, "ims_validate_token_url"},
		{"generate_path_slash", func(s *FireFlySettings) { s.GeneratePath = "v2/generate" }, "generate_path"},
		{"generate_url_scheme", func(s *FireFlySettings) { s.GeneratePath = "ftp://firefly.example.com/generate" }, "generate_path"},
		{"upload_path_slash", func(s *FireFlySettings) { s.UploadImagePath = "v2/upload" }, "upload_image_path"},
		{"upload_network_path", func(s *FireFlySettings) { s.UploadImagePath = "//other.example.com/upload" }, "upload_image_path"},
		{"poll_attempts_low", func(s *FireFlySettings) { s.PollAttempts = 0 }, "poll_attempts"},
		{"poll_attempts_high", func(s *FireFlySettings) { s.PollAttempts = 121 }, "poll_attempts"},
		{"poll_interval_low", func(s *FireFlySettings) { s.PollIntervalSeconds = 0 }, "poll_interval_seconds"},
		{"poll_interval_high", func(s *FireFlySettings) { s.PollIntervalSeconds = 31 }, "poll_interval_seconds"},
		{"device_ttl_low", func(s *FireFlySettings) { s.DeviceTTLSeconds = 9 }, "device_ttl_seconds"},
		{"device_ttl_high", func(s *FireFlySettings) { s.DeviceTTLSeconds = 301 }, "device_ttl_seconds"},
		{"session_pool_mode_invalid", func(s *FireFlySettings) { s.SessionPoolMode = "proxy" }, "session_pool_mode"},
		{"warm_pool_target_ready_low", func(s *FireFlySettings) { s.SessionWarmPoolTargetReady = -1 }, "warm_pool_target_ready"},
		{"warm_pool_target_ready_high", func(s *FireFlySettings) { s.SessionWarmPoolTargetReady = 1001 }, "warm_pool_target_ready"},
		{"warm_pool_low_watermark_low", func(s *FireFlySettings) { s.SessionWarmPoolLowWatermark = -1 }, "warm_pool_low_watermark"},
		{"warm_pool_low_watermark_high", func(s *FireFlySettings) { s.SessionWarmPoolLowWatermark = 1001 }, "warm_pool_low_watermark"},
		{"warm_pool_low_watermark_above_target", func(s *FireFlySettings) { s.SessionWarmPoolTargetReady = 10; s.SessionWarmPoolLowWatermark = 11 }, "warm_pool_low_watermark"},
		{"warm_pool_per_proxy_target_low", func(s *FireFlySettings) { s.SessionWarmPoolPerProxyTarget = 0 }, "warm_pool_per_proxy_target"},
		{"warm_pool_per_proxy_target_high", func(s *FireFlySettings) { s.SessionWarmPoolPerProxyTarget = 21 }, "warm_pool_per_proxy_target"},
		{"warm_pool_refill_batch_size_low", func(s *FireFlySettings) { s.SessionWarmPoolRefillBatchSize = 0 }, "warm_pool_refill_batch_size"},
		{"warm_pool_refill_batch_size_high", func(s *FireFlySettings) { s.SessionWarmPoolRefillBatchSize = 65 }, "warm_pool_refill_batch_size"},
		{"warm_pool_refill_interval_low", func(s *FireFlySettings) { s.SessionWarmPoolRefillIntervalSeconds = 0 }, "warm_pool_refill_interval_seconds"},
		{"warm_pool_refill_interval_high", func(s *FireFlySettings) { s.SessionWarmPoolRefillIntervalSeconds = 61 }, "warm_pool_refill_interval_seconds"},
		{"warm_pool_proxy_cooldown_low", func(s *FireFlySettings) { s.SessionWarmPoolProxyCooldownSeconds = 0 }, "warm_pool_proxy_cooldown_seconds"},
		{"warm_pool_proxy_cooldown_high", func(s *FireFlySettings) { s.SessionWarmPoolProxyCooldownSeconds = 601 }, "warm_pool_proxy_cooldown_seconds"},
		{"session_429_switches_low", func(s *FireFlySettings) { s.Session429Switches = -1 }, "429_session_switches"},
		{"session_429_switches_high", func(s *FireFlySettings) { s.Session429Switches = 11 }, "429_session_switches"},
		{"reference_download_retries_low", func(s *FireFlySettings) { s.ReferenceDownloadRetries = 0 }, "reference_download_retries"},
		{"reference_download_retries_high", func(s *FireFlySettings) { s.ReferenceDownloadRetries = 11 }, "reference_download_retries"},
		{"result_download_retries_low", func(s *FireFlySettings) { s.ResultDownloadRetries = 0 }, "result_download_retries"},
		{"result_download_retries_high", func(s *FireFlySettings) { s.ResultDownloadRetries = 11 }, "result_download_retries"},
		{"model_id_empty", func(s *FireFlySettings) { s.DefaultModelID = " " }, "default_model_id"},
		{"model_mappings_empty", func(s *FireFlySettings) {
			s.ModelMappings = []FireFlyModelMapping{{ModelID: " ", UpstreamModelID: "gpt-image"}}
		}, "firefly_model_mappings"},
		{"mapping_model_id_empty", func(s *FireFlySettings) { s.ModelMappings[0].ModelID = " " }, "firefly_model_mappings"},
		{"mapping_upstream_model_id_empty", func(s *FireFlySettings) { s.ModelMappings[0].UpstreamModelID = " " }, "firefly_model_mappings"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings := base()
			tt.mutate(settings)
			err := svc.UpdateFireFlySettings(ctx, settings)
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestFireFlySettings_PartialWarmPoolUpdateWritesOnlyProvidedKeys(t *testing.T) {
	repo := newFireFlyTestSettingRepo()
	svc := newFireFlyTestSettingService(repo)
	ctx := context.Background()

	settings := defaultFireFlySettings()
	settings.SessionWarmPoolEnabled = true
	settings.SessionWarmPoolTargetReady = 15

	err := svc.UpdateFireFlySettingsFields(ctx, settings, []string{
		SettingKeyFireFlySessionWarmPoolEnabled,
		SettingKeyFireFlySessionWarmPoolTargetReady,
	})

	require.NoError(t, err)
	require.Equal(t, map[string]string{
		SettingKeyFireFlySessionWarmPoolEnabled:     "true",
		SettingKeyFireFlySessionWarmPoolTargetReady: "15",
	}, repo.snapshot())
}

func TestFireFlySettings_PartialIdentityUpdateWritesOnlyProvidedKeys(t *testing.T) {
	repo := newFireFlyTestSettingRepo()
	svc := newFireFlyTestSettingService(repo)
	settings := defaultFireFlySettings()
	settings.ClientID = " custom-client "
	settings.GeneratePath = " https://generate.example.test/v2/generate?mode=async "

	err := svc.UpdateFireFlySettingsFields(context.Background(), settings, []string{
		SettingKeyFireFlyClientID,
		SettingKeyFireFlyGeneratePath,
	})

	require.NoError(t, err)
	require.Equal(t, map[string]string{
		SettingKeyFireFlyClientID:     "custom-client",
		SettingKeyFireFlyGeneratePath: "https://generate.example.test/v2/generate?mode=async",
	}, repo.snapshot())
}

func TestResolveFireFlyEndpointURLCompatibility(t *testing.T) {
	tests := []struct {
		name     string
		baseURL  string
		endpoint string
		want     string
	}{
		{
			name:     "relative path preserves base path and endpoint query",
			baseURL:  "https://firefly.example.test/root/?base=ignored",
			endpoint: "/v2/generate?mode=async",
			want:     "https://firefly.example.test/root/v2/generate?mode=async",
		},
		{
			name:     "relative path without query clears base query",
			baseURL:  "https://firefly.example.test/root?base=ignored",
			endpoint: "/v2/generate",
			want:     "https://firefly.example.test/root/v2/generate",
		},
		{
			name:     "absolute URL bypasses base URL",
			baseURL:  "https://firefly.example.test/root",
			endpoint: "https://generate.example.test/v3/generate?mode=async",
			want:     "https://generate.example.test/v3/generate?mode=async",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolveFireFlyEndpointURL(tt.baseURL, tt.endpoint)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestFireFlySettings_ParseWarmPoolSettingsFromMap(t *testing.T) {
	repo := newFireFlyTestSettingRepo()
	repo.setValue(SettingKeyFireFlySessionPoolMode, " global_proxy ")
	repo.setValue(SettingKeyFireFlySessionWarmPoolEnabled, "true")
	repo.setValue(SettingKeyFireFlySessionWarmPoolTargetReady, "25")
	repo.setValue(SettingKeyFireFlySessionWarmPoolLowWatermark, "10")
	repo.setValue(SettingKeyFireFlySessionWarmPoolPerProxyTarget, "4")
	repo.setValue(SettingKeyFireFlySessionWarmPoolRefillBatchSize, "7")
	repo.setValue(SettingKeyFireFlySessionWarmPoolRefillIntervalSeconds, "13")
	repo.setValue(SettingKeyFireFlySessionWarmPoolProxyCooldownSeconds, "120")
	repo.setValue(SettingKeyFireFly429SessionSwitches, "6")
	repo.setValue(SettingKeyFireFlyReferenceDownloadRetries, "2")
	repo.setValue(SettingKeyFireFlyResultDownloadRetries, "9")
	svc := newFireFlyTestSettingService(repo)

	settings, err := svc.GetFireFlySettings(context.Background())

	require.NoError(t, err)
	require.Equal(t, FireFlySessionPoolModeGlobalProxy, settings.SessionPoolMode)
	require.True(t, settings.SessionWarmPoolEnabled)
	require.Equal(t, 25, settings.SessionWarmPoolTargetReady)
	require.Equal(t, 10, settings.SessionWarmPoolLowWatermark)
	require.Equal(t, 4, settings.SessionWarmPoolPerProxyTarget)
	require.Equal(t, 7, settings.SessionWarmPoolRefillBatchSize)
	require.Equal(t, 13, settings.SessionWarmPoolRefillIntervalSeconds)
	require.Equal(t, 120, settings.SessionWarmPoolProxyCooldownSeconds)
	require.Equal(t, 6, settings.Session429Switches)
	require.Equal(t, 2, settings.ReferenceDownloadRetries)
	require.Equal(t, 9, settings.ResultDownloadRetries)
}

func TestFireFlySettings_DefaultModelIsSinglePublicModelString(t *testing.T) {
	svc := newFireFlyTestSettingService(newFireFlyTestSettingRepo())
	ctx := context.Background()

	err := svc.UpdateFireFlySettings(ctx, &FireFlySettings{
		BaseURL:                  "https://firefly.example.com",
		IMSTokenURL:              "https://ims.example.com/token",
		ClientID:                 defaultFireFlyClientID,
		Origin:                   defaultFireFlyOrigin,
		Referer:                  defaultFireFlyReferer,
		UserAgent:                defaultFireFlyUserAgent,
		TokenScope:               defaultFireFlyTokenScope,
		FeatureAuthProfileURL:    defaultFireFlyFeatureAuthProfileURL,
		IMSValidateTokenURL:      defaultFireFlyIMSValidateTokenURL,
		GeneratePath:             "/v2/generate",
		UploadImagePath:          "/v2/upload",
		PollAttempts:             1,
		PollIntervalSeconds:      1,
		DeviceTTLSeconds:         10,
		Session429Switches:       0,
		ReferenceDownloadRetries: 5,
		ResultDownloadRetries:    5,
		DefaultModelID:           " gpt-image-2 ",
		DefaultModelVersion:      " ",
		ModelMappings: []FireFlyModelMapping{
			{ModelID: "gpt-image-2", UpstreamModelID: "gpt-image", UpstreamModelVersion: "2"},
			{ModelID: "imagen-4", UpstreamModelID: "imagen", UpstreamModelVersion: "4.0-generate-preview"},
		},
	})

	require.NoError(t, err)
	settings, err := svc.GetFireFlySettings(ctx)
	require.NoError(t, err)
	require.Equal(t, "gpt-image-2", settings.DefaultModelID)
	require.Empty(t, settings.DefaultModelVersion)
}

func TestFireFlySettings_ConcurrentColdStartUsesSingleLoad(t *testing.T) {
	repo := newFireFlyTestSettingRepoWithValues(map[string]string{
		SettingKeyFireFlyBaseURL: "https://cold-start.example.test",
	})
	started := make(chan int64, 1)
	unblock := make(chan struct{})
	repo.setGetBehavior(unblock, started)
	svc := NewSettingService(repo, nil)

	const readers = 32
	results := make([]*FireFlySettings, readers)
	errs := make([]error, readers)
	start := make(chan struct{})
	var ready sync.WaitGroup
	var done sync.WaitGroup
	ready.Add(readers)
	done.Add(readers)
	for i := range readers {
		go func(index int) {
			defer done.Done()
			ready.Done()
			<-start
			results[index], errs[index] = svc.GetFireFlySettings(context.Background())
		}(i)
	}
	ready.Wait()
	close(start)
	require.Equal(t, int64(1), waitForFireFlyGetStart(t, started))
	close(unblock)
	done.Wait()

	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
	for i := range readers {
		require.NoError(t, errs[i])
		require.Equal(t, "https://cold-start.example.test", results[i].BaseURL)
	}
}

func TestFireFlySettings_NilContextLoadsAndCaches(t *testing.T) {
	repo := newFireFlyTestSettingRepoWithValues(map[string]string{
		SettingKeyFireFlyBaseURL: "https://nil-context.example.test",
	})
	svc := NewSettingService(repo, nil)

	settings, err := svc.GetFireFlySettings(nil)
	require.NoError(t, err)
	require.Equal(t, "https://nil-context.example.test", settings.BaseURL)

	cached, err := svc.GetFireFlySettings(nil)
	require.NoError(t, err)
	require.Equal(t, "https://nil-context.example.test", cached.BaseURL)
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
}

func TestFireFlySettings_CacheHitAndReturnedValuesAreIsolated(t *testing.T) {
	repo := newFireFlyTestSettingRepoWithValues(map[string]string{
		SettingKeyFireFlyBaseURL: "https://cached.example.test",
	})
	svc := NewSettingService(repo, nil)

	first, err := svc.GetFireFlySettings(context.Background())
	require.NoError(t, err)
	first.BaseURL = "https://mutated.example.test"
	first.ModelMappings[0].ModelID = "mutated-model"
	first.ModelMappings = append(first.ModelMappings, FireFlyModelMapping{ModelID: "extra"})

	second, err := svc.GetFireFlySettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, "https://cached.example.test", second.BaseURL)
	require.Equal(t, defaultFireFlyModelMappings, second.ModelMappings)
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
}

func TestFireFlySettings_CacheIsSharedAcrossModelListReads(t *testing.T) {
	repo := newFireFlyTestSettingRepoWithValues(map[string]string{
		SettingKeyFireFlyModelMappings: `[{"model_id":"shared-model","upstream_model_id":"shared-upstream","upstream_model_version":"v1"}]`,
	})
	svc := NewSettingService(repo, nil)

	for range 12 {
		require.Equal(t, []string{"shared-model"}, FireFlyModelIDsForModelsList(context.Background(), svc))
	}
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
}

func TestFireFlySettings_SuccessfulPartialSavePublishesCompleteSnapshot(t *testing.T) {
	repo := newFireFlyTestSettingRepoWithValues(map[string]string{
		SettingKeyFireFlyBaseURL:  "https://before-save.example.test",
		SettingKeyFireFlyClientID: "before-client",
	})
	svc := NewSettingService(repo, nil)
	ctx := context.Background()

	settings, err := svc.GetFireFlySettings(ctx)
	require.NoError(t, err)
	settings.ClientID = " after-client "
	require.NoError(t, svc.UpdateFireFlySettingsFields(ctx, settings, []string{SettingKeyFireFlyClientID}))
	settings.ClientID = "mutated-after-save"
	settings.ModelMappings[0].ModelID = "mutated-after-save"

	cached, err := svc.GetFireFlySettings(ctx)
	require.NoError(t, err)
	require.Equal(t, "https://before-save.example.test", cached.BaseURL)
	require.Equal(t, "after-client", cached.ClientID)
	require.Equal(t, defaultFireFlyModelMappings, cached.ModelMappings)
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
	require.Equal(t, int64(1), repo.setMultipleCalls.Load())
}

func TestFireFlySettings_FailedSaveDoesNotPolluteCache(t *testing.T) {
	repo := newFireFlyTestSettingRepoWithValues(map[string]string{
		SettingKeyFireFlyClientID: "persisted-client",
	})
	svc := NewSettingService(repo, nil)
	ctx := context.Background()

	settings, err := svc.GetFireFlySettings(ctx)
	require.NoError(t, err)
	repo.setSetError(errors.New("database unavailable"))
	settings.ClientID = "unpersisted-client"
	err = svc.UpdateFireFlySettingsFields(ctx, settings, []string{SettingKeyFireFlyClientID})
	require.ErrorContains(t, err, "persist firefly settings")

	cached, err := svc.GetFireFlySettings(ctx)
	require.NoError(t, err)
	require.Equal(t, "persisted-client", cached.ClientID)
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
}

func TestFireFlySettings_OldLoadCannotOverwriteSuccessfulSave(t *testing.T) {
	repo := newFireFlyTestSettingRepoWithValues(nil)
	started := make(chan int64, 1)
	unblock := make(chan struct{})
	repo.setGetBehavior(nil, started)
	repo.setGetBlockForCall(1, unblock)
	svc := NewSettingService(repo, nil)

	loaded := make(chan *FireFlySettings, 1)
	loadErr := make(chan error, 1)
	go func() {
		settings, err := svc.GetFireFlySettings(context.Background())
		loaded <- settings
		loadErr <- err
	}()
	require.Equal(t, int64(1), waitForFireFlyGetStart(t, started))

	saved := defaultFireFlySettings()
	saved.BaseURL = "https://saved-during-load.example.test"
	require.NoError(t, svc.UpdateFireFlySettings(context.Background(), saved))

	// New callers must observe the writer's published snapshot while the old
	// cold load is still blocked.
	postSave, err := svc.GetFireFlySettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, "https://saved-during-load.example.test", postSave.BaseURL)
	close(unblock)

	require.NoError(t, <-loadErr)
	settings := <-loaded
	require.Equal(t, "https://saved-during-load.example.test", settings.BaseURL)

	cached, err := svc.GetFireFlySettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, "https://saved-during-load.example.test", cached.BaseURL)
	require.Equal(t, int64(2), repo.getMultipleCalls.Load())
}

func TestFireFlySettings_ConcurrentPartialWritersPublishInDatabaseOrder(t *testing.T) {
	repo := newFireFlyTestSettingRepoWithValues(map[string]string{
		SettingKeyFireFlyBaseURL:  "https://initial.example.test",
		SettingKeyFireFlyClientID: "initial-client",
	})
	svc := NewSettingService(repo, nil)
	initial, err := svc.GetFireFlySettings(context.Background())
	require.NoError(t, err)

	first := cloneFireFlySettings(initial)
	first.ClientID = "first-client"
	second := cloneFireFlySettings(initial)
	second.BaseURL = "https://second.example.test"

	firstSetApplied := make(chan int64, 1)
	unblockFirstSet := make(chan struct{})
	repo.setSetBlockForCall(1, unblockFirstSet, firstSetApplied)

	firstDone := make(chan error, 1)
	go func() {
		firstDone <- svc.UpdateFireFlySettingsFields(context.Background(), first, []string{SettingKeyFireFlyClientID})
	}()
	require.Equal(t, int64(1), waitForFireFlySetApplied(t, firstSetApplied))

	// SetMultiple has changed the repository but has not returned yet. The FireFly
	// writer lock must still cover this point through complete snapshot publication.
	if svc.fireFlySettingsWriteMu.TryLock() {
		svc.fireFlySettingsWriteMu.Unlock()
		close(unblockFirstSet)
		require.FailNow(t, "FireFly writer lock was released before publication")
	}

	secondStarted := make(chan struct{})
	secondDone := make(chan error, 1)
	go func() {
		close(secondStarted)
		secondDone <- svc.UpdateFireFlySettingsFields(context.Background(), second, []string{SettingKeyFireFlyBaseURL})
	}()
	<-secondStarted
	close(unblockFirstSet)

	require.NoError(t, <-firstDone)
	require.NoError(t, <-secondDone)
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
	require.Equal(t, int64(2), repo.setMultipleCalls.Load())

	cached, err := svc.GetFireFlySettings(context.Background())
	require.NoError(t, err)
	persisted := repo.fireFlySettingsSnapshot()
	require.Equal(t, persisted, cached)
	require.Equal(t, "https://second.example.test", persisted.BaseURL)
	require.Equal(t, "first-client", persisted.ClientID)
}

func TestFireFlySettings_ConcurrentReadsAndSaves(t *testing.T) {
	repo := newFireFlyTestSettingRepoWithValues(nil)
	svc := NewSettingService(repo, nil)
	_, err := svc.GetFireFlySettings(context.Background())
	require.NoError(t, err)

	const readers = 12
	const writers = 4
	const iterations = 40
	start := make(chan struct{})
	errCh := make(chan error, readers+writers)
	var done sync.WaitGroup
	done.Add(readers + writers)
	for range readers {
		go func() {
			defer done.Done()
			<-start
			for range iterations {
				settings, getErr := svc.GetFireFlySettings(context.Background())
				if getErr != nil {
					errCh <- getErr
					return
				}
				if settings == nil || settings.BaseURL == "" || len(settings.ModelMappings) == 0 {
					errCh <- errors.New("read incomplete firefly settings snapshot")
					return
				}
			}
		}()
	}
	for writer := range writers {
		go func(index int) {
			defer done.Done()
			<-start
			for iteration := range iterations {
				settings := defaultFireFlySettings()
				if (index+iteration)%2 == 0 {
					settings.BaseURL = "https://concurrent-a.example.test"
				} else {
					settings.BaseURL = "https://concurrent-b.example.test"
				}
				if updateErr := svc.UpdateFireFlySettings(context.Background(), settings); updateErr != nil {
					errCh <- updateErr
					return
				}
			}
		}(writer)
	}
	close(start)
	done.Wait()
	close(errCh)
	for concurrentErr := range errCh {
		require.NoError(t, concurrentErr)
	}

	cached, err := svc.GetFireFlySettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, repo.fireFlySettingsSnapshot(), cached)
}

type fireFlyTestSettingRepo struct {
	mu sync.RWMutex

	values       map[string]string
	setErr       error
	getBlock     <-chan struct{}
	getBlockCall int64
	getStarted   chan<- int64
	setBlock     <-chan struct{}
	setBlockCall int64
	setApplied   chan<- int64

	getMultipleCalls atomic.Int64
	setMultipleCalls atomic.Int64
}

func newFireFlyTestSettingRepo() *fireFlyTestSettingRepo {
	return newFireFlyTestSettingRepoWithValues(nil)
}

func newFireFlyTestSettingRepoWithValues(values map[string]string) *fireFlyTestSettingRepo {
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return &fireFlyTestSettingRepo{values: cloned}
}

func newFireFlyTestSettingService(repo SettingRepository) *SettingService {
	return NewSettingService(repo, nil)
}

func (r *fireFlyTestSettingRepo) setValue(key, value string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values[key] = value
}

func (r *fireFlyTestSettingRepo) storedValue(key string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.values[key]
}

func (r *fireFlyTestSettingRepo) snapshot() map[string]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	values := make(map[string]string, len(r.values))
	for key, value := range r.values {
		values[key] = value
	}
	return values
}

func (r *fireFlyTestSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	value, err := r.GetValue(context.Background(), key)
	if err != nil {
		return nil, err
	}
	return &Setting{Key: key, Value: value}, nil
}

func (r *fireFlyTestSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	value, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return value, nil
}

func (r *fireFlyTestSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.setErr != nil {
		return r.setErr
	}
	r.values[key] = value
	return nil
}

func (r *fireFlyTestSettingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	call := r.getMultipleCalls.Add(1)
	r.mu.RLock()
	values := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := r.values[key]; ok {
			values[key] = value
		}
	}
	getBlock := r.getBlock
	getBlockCall := r.getBlockCall
	getStarted := r.getStarted
	r.mu.RUnlock()

	if getStarted != nil {
		getStarted <- call
	}
	if getBlock != nil && (getBlockCall == 0 || getBlockCall == call) {
		if ctx == nil {
			ctx = context.Background()
		}
		select {
		case <-getBlock:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return values, nil
}

func (r *fireFlyTestSettingRepo) SetMultiple(ctx context.Context, settings map[string]string) error {
	call := r.setMultipleCalls.Add(1)
	r.mu.Lock()
	if r.setErr != nil {
		err := r.setErr
		r.mu.Unlock()
		return err
	}
	for key, value := range settings {
		r.values[key] = value
	}
	setBlock := r.setBlock
	setBlockCall := r.setBlockCall
	setApplied := r.setApplied
	r.mu.Unlock()

	if setApplied != nil {
		setApplied <- call
	}
	if setBlock != nil && (setBlockCall == 0 || setBlockCall == call) {
		if ctx == nil {
			ctx = context.Background()
		}
		select {
		case <-setBlock:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (r *fireFlyTestSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	values := make(map[string]string, len(r.values))
	for key, value := range r.values {
		values[key] = value
	}
	return values, nil
}

func (r *fireFlyTestSettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.values, key)
	return nil
}

func (r *fireFlyTestSettingRepo) setGetBehavior(block <-chan struct{}, started chan<- int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.getBlock = block
	r.getBlockCall = 0
	r.getStarted = started
}

func (r *fireFlyTestSettingRepo) setGetBlockForCall(call int64, block <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.getBlock = block
	r.getBlockCall = call
}

func (r *fireFlyTestSettingRepo) setSetBlockForCall(call int64, block <-chan struct{}, applied chan<- int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setBlock = block
	r.setBlockCall = call
	r.setApplied = applied
}

func (r *fireFlyTestSettingRepo) setSetError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setErr = err
}

func (r *fireFlyTestSettingRepo) fireFlySettingsSnapshot() *FireFlySettings {
	r.mu.RLock()
	values := make(map[string]string, len(r.values))
	for key, value := range r.values {
		values[key] = value
	}
	r.mu.RUnlock()

	settings := defaultFireFlySettings()
	applyFireFlySettingsFromMap(settings, values)
	return normalizeFireFlySettings(settings)
}

func waitForFireFlyGetStart(t *testing.T, started <-chan int64) int64 {
	t.Helper()
	select {
	case call := <-started:
		return call
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for FireFly settings repository load")
		return 0
	}
}

func waitForFireFlySetApplied(t *testing.T, applied <-chan int64) int64 {
	t.Helper()
	select {
	case call := <-applied:
		return call
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for FireFly settings repository write")
		return 0
	}
}
