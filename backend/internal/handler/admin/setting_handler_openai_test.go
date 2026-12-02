package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSettingHandler_OpenAIResponsesDeveloperPrefixModels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
	key := service.SettingKeyOpenAIResponsesDeveloperPrefixModels

	read := func() dto.OpenAISettings {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var envelope struct {
			Data dto.OpenAISettings `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
		return envelope.Data
	}
	t.Run("missing defaults", func(t *testing.T) {
		got := performUpdateOpenAISettingsRequest(t, router, map[string]any{})
		require.NotContains(t, repo.values, key)
		require.Equal(t, service.DefaultOpenAIResponsesDeveloperPrefixModels(), got.OpenAIResponsesDeveloperPrefixModels)
		require.Equal(t, got.OpenAIResponsesDeveloperPrefixModels, read().OpenAIResponsesDeveloperPrefixModels)
	})
	t.Run("normalized exact list", func(t *testing.T) {
		got := performUpdateOpenAISettingsRequest(t, router, map[string]any{key: []string{" custom ", "", "custom", "Custom", "gpt-6.2-sol"}})
		require.Equal(t, []string{"custom", "Custom", "gpt-6.2-sol"}, got.OpenAIResponsesDeveloperPrefixModels)
		require.JSONEq(t, `["custom","Custom","gpt-6.2-sol"]`, repo.values[key])
		require.Equal(t, got.OpenAIResponsesDeveloperPrefixModels, read().OpenAIResponsesDeveloperPrefixModels)
	})
	t.Run("omission preserves", func(t *testing.T) {
		before := repo.values[key]
		got := performUpdateOpenAISettingsRequest(t, router, map[string]any{"openai_usage_probe_method": "responses"})
		require.Equal(t, before, repo.values[key])
		require.Equal(t, []string{"custom", "Custom", "gpt-6.2-sol"}, got.OpenAIResponsesDeveloperPrefixModels)
	})
	t.Run("empty disables", func(t *testing.T) {
		got := performUpdateOpenAISettingsRequest(t, router, map[string]any{key: []string{}})
		require.Equal(t, []string{}, got.OpenAIResponsesDeveloperPrefixModels)
		require.Equal(t, `[]`, repo.values[key])
		require.Equal(t, []string{}, read().OpenAIResponsesDeveloperPrefixModels)
		got = performUpdateOpenAISettingsRequest(t, router, map[string]any{})
		require.Equal(t, []string{}, got.OpenAIResponsesDeveloperPrefixModels)
		require.Equal(t, `[]`, repo.values[key])
	})
	for _, invalid := range []string{`"gpt-6.2-sol"`, `[1]`, `{}`} {
		t.Run("invalid "+invalid, func(t *testing.T) {
			before := repo.setMultipleCalls
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings/openai", strings.NewReader(`{"`+key+`":`+invalid+`}`))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Equal(t, before, repo.setMultipleCalls)
		})
	}
}

func TestApplyAdminOpenAISettingsUpdate_UsesRequestOverridesAndSanitizesWarmPool(t *testing.T) {
	previous := &service.SystemSettings{
		EnableOpenAIStreamRectifier:                 true,
		EnableOpenAIStreamRectifierAdaptive:         false,
		OpenAIStreamRectifierAdaptiveSettings:       service.DefaultOpenAIStreamRectifierAdaptiveSettings(),
		OpenAIStreamResponseHeaderRectifierTimeouts: []int{8, 10, 12},
		OpenAIStreamFirstTokenRectifierTimeouts:     []int{5, 8, 10},
		OpenAIUsageProbeMethod:                      "responses",
		OpenAIImageStreamKeepaliveEnabled:           true,
		OpenAIImageStreamKeepaliveIntervalSeconds:   10,
		OpenAIStickySessionNoSlotAction:             service.OpenAIStickySessionNoSlotActionSwitchAccount,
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
		OpenAIWarmPoolStartupGroupIDs:               []int64{5, 7},
		OpenAIWarmPoolReleaseInactiveStartupGroups:  true,
	}
	requestTimeouts := []int{11, 13}
	requestFirstToken := []int{7, 9}
	responseHeaderEnabled := false
	firstTokenEnabled := true
	probeMethod := "WHAM"
	imageKeepaliveEnabled := false
	imageKeepaliveInterval := 25
	adaptiveEnabled := true
	adaptiveSettings := openAIStreamRectifierAdaptiveSettingsFromService(service.DefaultOpenAIStreamRectifierAdaptiveSettings())
	adaptiveSettings.WindowSeconds = 240
	adaptiveSettings.ResponseHeaderQuantile = 0.8
	warmPoolEnabled := false
	stickySessionNoSlotAction := service.OpenAIStickySessionNoSlotActionExceedConcurrency
	warmPoolBucketTargetSize := 12
	warmPoolBucketRefillBelow := 15
	startupGroups := []int64{9, 3, 9}
	releaseInactiveStartupGroups := false
	settings := &service.SystemSettings{}

	applyAdminOpenAISettingsUpdate(settings, previous, UpdateOpenAISettingsRequest{
		EnableOpenAIStreamRectifier:                 openAISettingsBoolPtr(false),
		EnableOpenAIStreamResponseHeaderRectifier:   &responseHeaderEnabled,
		EnableOpenAIStreamFirstTokenRectifier:       &firstTokenEnabled,
		EnableOpenAIStreamRectifierAdaptive:         &adaptiveEnabled,
		OpenAIStreamRectifierAdaptive:               &adaptiveSettings,
		OpenAIStreamResponseHeaderRectifierTimeouts: &requestTimeouts,
		OpenAIStreamFirstTokenRectifierTimeouts:     &requestFirstToken,
		OpenAIUsageProbeMethod:                      &probeMethod,
		OpenAIImageStreamKeepaliveEnabled:           &imageKeepaliveEnabled,
		OpenAIImageStreamKeepaliveIntervalSeconds:   &imageKeepaliveInterval,
		OpenAIStickySessionNoSlotAction:             &stickySessionNoSlotAction,
		OpenAIWarmPoolEnabled:                       &warmPoolEnabled,
		OpenAIWarmPoolBucketTargetSize:              &warmPoolBucketTargetSize,
		OpenAIWarmPoolBucketRefillBelow:             &warmPoolBucketRefillBelow,
		OpenAIWarmPoolStartupGroupIDs:               &startupGroups,
		OpenAIWarmPoolReleaseInactiveStartupGroups:  &releaseInactiveStartupGroups,
	})

	require.False(t, settings.EnableOpenAIStreamRectifier)
	require.False(t, settings.EnableOpenAIStreamResponseHeaderRectifier)
	require.True(t, settings.EnableOpenAIStreamFirstTokenRectifier)
	require.True(t, settings.EnableOpenAIStreamRectifierAdaptive)
	require.Equal(t, 240, settings.OpenAIStreamRectifierAdaptiveSettings.WindowSeconds)
	require.Equal(t, 0.8, settings.OpenAIStreamRectifierAdaptiveSettings.ResponseHeaderQuantile)
	require.Equal(t, []int{11, 13}, settings.OpenAIStreamResponseHeaderRectifierTimeouts)
	require.Equal(t, []int{7, 9}, settings.OpenAIStreamFirstTokenRectifierTimeouts)
	require.Equal(t, "wham", settings.OpenAIUsageProbeMethod)
	require.False(t, settings.OpenAIImageStreamKeepaliveEnabled)
	require.Equal(t, 25, settings.OpenAIImageStreamKeepaliveIntervalSeconds)
	require.Equal(t, service.OpenAIStickySessionNoSlotActionExceedConcurrency, settings.OpenAIStickySessionNoSlotAction)
	require.False(t, settings.OpenAIWarmPoolEnabled)
	require.Equal(t, 12, settings.OpenAIWarmPoolBucketTargetSize)
	require.Equal(t, 11, settings.OpenAIWarmPoolBucketRefillBelow)
	require.Equal(t, []int64{3, 9}, settings.OpenAIWarmPoolStartupGroupIDs)
	require.False(t, settings.OpenAIWarmPoolReleaseInactiveStartupGroups)
}

func TestApplyAdminOpenAISettingsUpdate_PreservesOmittedStickySessionNoSlotAction(t *testing.T) {
	previous := &service.SystemSettings{
		OpenAIStickySessionNoSlotAction: service.OpenAIStickySessionNoSlotActionSwitchAccount,
	}
	updated := &service.SystemSettings{}

	applyAdminOpenAISettingsUpdate(updated, previous, UpdateOpenAISettingsRequest{})

	require.Equal(t, service.OpenAIStickySessionNoSlotActionSwitchAccount, updated.OpenAIStickySessionNoSlotAction)
}

func TestApplyAdminOpenAISettingsUpdate_NormalizesInvalidStickySessionNoSlotAction(t *testing.T) {
	invalid := "invalid_action"
	updated := &service.SystemSettings{}

	applyAdminOpenAISettingsUpdate(updated, &service.SystemSettings{}, UpdateOpenAISettingsRequest{
		OpenAIStickySessionNoSlotAction: &invalid,
	})

	require.Equal(t, service.OpenAIStickySessionNoSlotActionWait, updated.OpenAIStickySessionNoSlotAction)
}

func TestApplyOpenAISettingsDTO_StartupGroupIDsAlwaysArray(t *testing.T) {
	resp := buildOpenAISettingsDTO(&service.SystemSettings{})
	require.NotNil(t, resp.OpenAIWarmPoolStartupGroupIDs)
	require.Len(t, resp.OpenAIWarmPoolStartupGroupIDs, 0)
	require.Equal(t, service.OpenAIStickySessionNoSlotActionWait, resp.OpenAIStickySessionNoSlotAction)
	require.False(t, resp.OpenAIWarmPoolReleaseInactiveStartupGroups)
}

func TestApplyOpenAISettingsDTO_IncludesImageStreamKeepalive(t *testing.T) {
	resp := buildOpenAISettingsDTO(&service.SystemSettings{
		OpenAIImageStreamKeepaliveEnabled:         true,
		OpenAIImageStreamKeepaliveIntervalSeconds: 15,
	})

	require.True(t, resp.OpenAIImageStreamKeepaliveEnabled)
	require.Equal(t, 15, resp.OpenAIImageStreamKeepaliveIntervalSeconds)
}

func TestApplyOpenAISettingsDTO_DoesNotExposeFireFlyGatewayConfig(t *testing.T) {
	resp := buildOpenAISettingsDTO(&service.SystemSettings{})

	payload, err := json.Marshal(resp)
	require.NoError(t, err)

	for _, forbidden := range []string{
		"firefly",
		"firefly_image_base_url",
		"gateway_firefly_image_base_url",
		"firefly_base_url",
		"firefly_api_key",
	} {
		require.NotContains(t, string(payload), forbidden)
	}
}

func TestSettingHandler_GetOpenAISettings_DoesNotExposeFireFlyGatewayConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewSettingHandler(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	for _, forbidden := range []string{
		"firefly",
		"firefly_image_base_url",
		"gateway_firefly_image_base_url",
		"firefly_base_url",
		"firefly_api_key",
	} {
		require.NotContains(t, body, forbidden)
	}
}

func TestSettingHandler_GetOpenAISettings_ReturnsModelLists(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIFreeModelIDs: `["free-text-a","free-image-a"]`,
		service.SettingKeyOpenAIPaidModelIDs: `["paid-text-a","paid-image-a"]`,
	})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	settings := decodeOpenAISettingsResponse(t, rec.Body.Bytes())
	require.Equal(t, []string{"free-text-a", "free-image-a"}, settings.OpenAIFreeModelIDs)
	require.Equal(t, []string{"paid-text-a", "paid-image-a"}, settings.OpenAIPaidModelIDs)
}

func TestSettingHandler_SIWCModelSettingsRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const codexFree, codexPaid = `[" codex-free "]`, `[" codex-paid "]`
	const excelFree, excelPaid = `[" excel-free "]`, `[" excel-paid "]`
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIFreeModelIDs:    codexFree,
		service.SettingKeyOpenAIPaidModelIDs:    codexPaid,
		service.SettingKeyOpenAIExcelFreeModels: excelFree,
		service.SettingKeyOpenAIExcelPaidModels: excelPaid,
	})
	svc := service.NewSettingService(repo, &config.Config{})
	handler := NewSettingHandler(svc, nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
	router.GET("/api/v1/admin/settings", handler.GetSettings)
	router.PUT("/api/v1/admin/settings", handler.UpdateSettings)

	get := func(path string) []byte {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return rec.Body.Bytes()
	}
	defaults := decodeOpenAISettingsResponse(t, get("/api/v1/admin/settings/openai"))
	require.Equal(t, []string{"gpt-5.6-luna", "gpt-5.6-terra", "gpt-6-luna"}, defaults.OpenAISIWCFreeModelIDs)
	require.Equal(t, []string{
		"gpt-5.6-luna", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-6-astra", "gpt-6-luna",
		"gpt-6-sol", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6.2-astra", "gpt-6.2-sol",
	}, defaults.OpenAISIWCPaidModelIDs)
	require.Zero(t, repo.setMultipleCalls)

	updated := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_siwc_free_model_ids": []string{" z-free ", "", "a-free", "z-free"},
	})
	require.Equal(t, []string{"z-free", "a-free"}, updated.OpenAISIWCFreeModelIDs)
	require.Equal(t, defaults.OpenAISIWCPaidModelIDs, updated.OpenAISIWCPaidModelIDs)
	require.Equal(t, `["z-free","a-free"]`, repo.values[service.SettingKeyOpenAISIWCFreeModelIDs])
	require.NotContains(t, repo.values, service.SettingKeyOpenAISIWCPaidModelIDs)
	require.Equal(t, 1, repo.setMultipleCalls)

	general := performUpdateSettingsRequest(t, router, map[string]any{
		"openai_siwc_paid_model_ids": []string{" z-paid ", "a-paid", "z-paid"},
	})
	require.Equal(t, updated.OpenAISIWCFreeModelIDs, general.OpenAISIWCFreeModelIDs)
	require.Equal(t, []string{"z-paid", "a-paid"}, general.OpenAISIWCPaidModelIDs)
	require.Equal(t, `["z-paid","a-paid"]`, repo.values[service.SettingKeyOpenAISIWCPaidModelIDs])
	require.Equal(t, codexFree, repo.values[service.SettingKeyOpenAIFreeModelIDs])
	require.Equal(t, codexPaid, repo.values[service.SettingKeyOpenAIPaidModelIDs])
	require.Equal(t, excelFree, repo.values[service.SettingKeyOpenAIExcelFreeModels])
	require.Equal(t, excelPaid, repo.values[service.SettingKeyOpenAIExcelPaidModels])

	// Preserve the original storage representation when neither tier is submitted.
	const storedFree, storedPaid = `[" z-free ", "a-free"]`, `[" z-paid ", "a-paid"]`
	repo.values[service.SettingKeyOpenAISIWCFreeModelIDs] = storedFree
	repo.values[service.SettingKeyOpenAISIWCPaidModelIDs] = storedPaid
	oldClient := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_free_model_ids":    []string{"codex-free-new"},
		"openai_excel_paid_models": []string{"excel-paid-new"},
	})
	require.Equal(t, general.OpenAISIWCFreeModelIDs, oldClient.OpenAISIWCFreeModelIDs)
	require.Equal(t, general.OpenAISIWCPaidModelIDs, oldClient.OpenAISIWCPaidModelIDs)
	_ = performUpdateSettingsRequest(t, router, map[string]any{"site_name": "Older client"})
	require.Equal(t, storedFree, repo.values[service.SettingKeyOpenAISIWCFreeModelIDs])
	require.Equal(t, storedPaid, repo.values[service.SettingKeyOpenAISIWCPaidModelIDs])

	readBack := decodeOpenAISettingsResponse(t, get("/api/v1/admin/settings/openai"))
	require.Equal(t, general.OpenAISIWCFreeModelIDs, readBack.OpenAISIWCFreeModelIDs)
	require.Equal(t, general.OpenAISIWCPaidModelIDs, readBack.OpenAISIWCPaidModelIDs)
	require.Equal(t, []string{"codex-free-new"}, readBack.OpenAIFreeModelIDs)
	require.Equal(t, defaults.OpenAIPaidModelIDs, readBack.OpenAIPaidModelIDs)
	require.Equal(t, defaults.OpenAIExcelFreeModels, readBack.OpenAIExcelFreeModels)
	require.Equal(t, []string{"excel-paid-new"}, readBack.OpenAIExcelPaidModels)
	require.Equal(t, readBack.OpenAISIWCFreeModelIDs, svc.SIWCModelIDsForPlan(t.Context(), "free"))
	require.Equal(t, readBack.OpenAISIWCPaidModelIDs, svc.SIWCModelIDsForPlan(t.Context(), "plus"))

	var generalResponse struct {
		Data dto.SystemSettings `json:"data"`
	}
	require.NoError(t, json.Unmarshal(get("/api/v1/admin/settings"), &generalResponse))
	require.Equal(t, readBack.OpenAISIWCFreeModelIDs, generalResponse.Data.OpenAISIWCFreeModelIDs)
	require.Equal(t, readBack.OpenAISIWCPaidModelIDs, generalResponse.Data.OpenAISIWCPaidModelIDs)
}

func TestSettingHandler_SIWCModelSettingsRejectInvalidLists(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAISIWCFreeModelIDs: `["existing"]`,
	})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
	router.PUT("/api/v1/admin/settings", handler.UpdateSettings)

	for _, path := range []string{"/api/v1/admin/settings/openai", "/api/v1/admin/settings"} {
		for _, body := range []string{
			`{"openai_siwc_free_model_ids":[]}`,
			`{"openai_siwc_free_model_ids":["new"],"openai_siwc_paid_model_ids":[" "]}`,
			`{"openai_siwc_free_model_ids":["valid","bad model"]}`,
			`{"openai_siwc_free_model_ids":["new"],"openai_siwc_paid_model_ids":[" gpt-* "]}`,
		} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		}
	}
	require.Zero(t, repo.setMultipleCalls)
	require.Equal(t, `["existing"]`, repo.values[service.SettingKeyOpenAISIWCFreeModelIDs])
	require.NotContains(t, repo.values, service.SettingKeyOpenAISIWCPaidModelIDs)
}

func TestSettingHandler_GetOpenAISettings_ReturnsReadOnlyWebImageCatalog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name   string
		config string
		want   []string
	}{
		{name: "defaults", want: []string{"gpt-image-2", "gpt-image-2.5"}},
		{name: "request aliases", config: `{"default_model":"internal-default","model_mapping":{" portrait ":"driver","portrait":"driver","landscape":"think","image-*":"auto"}}`, want: []string{"landscape", "portrait"}},
		{name: "wildcard only", config: `{"default_model":"internal-default","model_mapping":{"image-*":"driver"}}`, want: []string{"gpt-image-2", "gpt-image-2.5"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newSettingHandlerRepoStub(map[string]string{
				service.SettingKeyOpenAIFreeModelIDs:           `["free-text"]`,
				service.SettingKeyOpenAIPaidModelIDs:           `["paid-text"]`,
				service.SettingKeyOpenAIWebBackendModelMapping: tc.config,
			})
			settingsService := service.NewSettingService(repo, &config.Config{})
			handler := NewSettingHandler(settingsService, nil, nil, nil, nil, nil)
			router := gin.New()
			router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil))
			require.Equal(t, http.StatusOK, rec.Code)
			settings := decodeOpenAISettingsResponse(t, rec.Body.Bytes())
			require.Equal(t, tc.want, settings.OpenAIWebImageModelIDs)
			require.Equal(t, service.AccountAvailableModelIDs(context.Background(), settingsService, &service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb}), settings.OpenAIWebImageModelIDs)
			require.Contains(t, rec.Body.String(), `"openai_web_image_model_ids"`)
			require.Zero(t, repo.setMultipleCalls)
		})
	}
}

func TestSettingHandler_GetOpenAISettings_ReturnsStickySessionNoSlotAction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIStickySessionNoSlotAction: service.OpenAIStickySessionNoSlotActionSwitchAccount,
	})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	settings := decodeOpenAISettingsResponse(t, rec.Body.Bytes())
	require.Equal(t, service.OpenAIStickySessionNoSlotActionSwitchAccount, settings.OpenAIStickySessionNoSlotAction)
}

func TestOpenAISessionSchedulingSystemSettingsDTO(t *testing.T) {
	settings := &service.SystemSettings{OpenAISchedulingMode: "single_first", OpenAIStickySessionCapacityRatio: 2.25, OpenAIStickySessionTTLSeconds: 42, OpenAIStickySessionRenewalSeconds: 0}
	var target dto.SystemSettings
	applyOpenAISettingsToSystemSettingsDTO(&target, settings)
	require.Equal(t, "single_first", target.OpenAISchedulingMode)
	require.Equal(t, 2.25, target.OpenAIStickySessionCapacityRatio)
	require.Equal(t, 42, target.OpenAIStickySessionTTLSeconds)
	require.Zero(t, target.OpenAIStickySessionRenewalSeconds)
	defaults := buildOpenAISettingsDTO(nil)
	require.Equal(t, "default", defaults.OpenAISchedulingMode)
	require.Equal(t, 1.5, defaults.OpenAIStickySessionCapacityRatio)
	require.Equal(t, 3600, defaults.OpenAIStickySessionTTLSeconds)
	require.Equal(t, 3600, defaults.OpenAIStickySessionRenewalSeconds)
}

func TestSettingHandler_SubscriptionPriorityRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	settings := service.NewSettingService(repo, &config.Config{})
	handler := NewSettingHandler(settings, nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)
	initial := performUpdateOpenAISettingsRequest(t, router, map[string]any{"openai_scheduling_mode": "subscription_priority"})
	require.True(t, initial.OpenAISubscriptionPriorityResetEnabled)
	require.True(t, initial.OpenAISubscriptionPriorityExpiryEnabled)
	for _, enabled := range []bool{false, true, false} {
		updated := performUpdateOpenAISettingsRequest(t, router, map[string]any{"openai_subscription_priority_reset_enabled": enabled, "openai_subscription_priority_expiry_enabled": false})
		require.Equal(t, enabled, updated.OpenAISubscriptionPriorityResetEnabled)
		require.False(t, updated.OpenAISubscriptionPriorityExpiryEnabled)
		updated = performUpdateOpenAISettingsRequest(t, router, map[string]any{"openai_usage_probe_method": "wham"})
		require.Equal(t, "subscription_priority", updated.OpenAISchedulingMode)
		require.Equal(t, enabled, updated.OpenAISubscriptionPriorityResetEnabled)
		require.False(t, updated.OpenAISubscriptionPriorityExpiryEnabled)
		runtime := settings.GetOpenAISessionSchedulingSettings(context.Background())
		require.Equal(t, enabled, runtime.SubscriptionPriorityResetEnabled)
		require.False(t, runtime.SubscriptionPriorityExpiryEnabled)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var response struct {
		Data dto.OpenAISettings `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	require.Equal(t, "subscription_priority", response.Data.OpenAISchedulingMode)
	require.False(t, response.Data.OpenAISubscriptionPriorityResetEnabled)
	require.False(t, response.Data.OpenAISubscriptionPriorityExpiryEnabled)
}

func TestSettingHandler_OpenAISessionSchedulingRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)
	updated := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_scheduling_mode": "lru", "openai_sticky_session_capacity_ratio": 2.5,
		"openai_sticky_session_ttl_seconds": 123, "openai_sticky_session_renewal_seconds": 0,
	})
	require.Equal(t, "lru", updated.OpenAISchedulingMode)
	require.Equal(t, 2.5, updated.OpenAIStickySessionCapacityRatio)
	require.Equal(t, 123, updated.OpenAIStickySessionTTLSeconds)
	require.Zero(t, updated.OpenAIStickySessionRenewalSeconds)
	updated = performUpdateOpenAISettingsRequest(t, router, map[string]any{"openai_scheduling_mode": "default"})
	require.Equal(t, "default", updated.OpenAISchedulingMode)
	require.Equal(t, 2.5, updated.OpenAIStickySessionCapacityRatio)
	require.Equal(t, 123, updated.OpenAIStickySessionTTLSeconds)
	require.Zero(t, updated.OpenAIStickySessionRenewalSeconds)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var result struct {
		Data dto.OpenAISettings `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Equal(t, updated.OpenAISchedulingMode, result.Data.OpenAISchedulingMode)
	require.Equal(t, 2.5, result.Data.OpenAIStickySessionCapacityRatio)
	require.Equal(t, 123, result.Data.OpenAIStickySessionTTLSeconds)
	require.Zero(t, result.Data.OpenAIStickySessionRenewalSeconds)
	for _, payload := range []string{
		`{"openai_scheduling_mode":"invalid"}`, `{"openai_sticky_session_capacity_ratio":0}`,
		`{"openai_sticky_session_capacity_ratio":-1}`, `{"openai_sticky_session_ttl_seconds":0}`,
		`{"openai_sticky_session_ttl_seconds":604801}`, `{"openai_sticky_session_ttl_seconds":1.5}`,
		`{"openai_sticky_session_renewal_seconds":-1}`, `{"openai_sticky_session_renewal_seconds":604801}`,
	} {
		t.Run(payload, func(t *testing.T) {
			before := repo.setMultipleCalls
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings/openai", bytes.NewBufferString(payload))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			require.Equal(t, before, repo.setMultipleCalls)
		})
	}
}

func TestSettingHandler_UpdateOpenAISettings_SavesModelListsInUnifiedWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	repo.setErrByKey = map[string]error{
		service.SettingKeyOpenAIFreeModelIDs: errors.New("separate free model list Set should not happen"),
		service.SettingKeyOpenAIPaidModelIDs: errors.New("separate paid model list Set should not happen"),
	}
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_usage_probe_method":  "responses",
		"openai_web_image_model_ids": []string{"ignored-input"},
		"openai_free_model_ids": []string{
			" free-text-a ",
			"free-image-a",
			"free-text-a",
			" ",
		},
		"openai_paid_model_ids": []string{
			"paid-text-a",
			" paid-image-a ",
			"paid-text-a",
		},
	})

	require.Equal(t, []string{"free-text-a", "free-image-a"}, settings.OpenAIFreeModelIDs)
	require.Equal(t, []string{"paid-text-a", "paid-image-a"}, settings.OpenAIPaidModelIDs)
	require.Equal(t, 1, repo.setMultipleCalls, "OpenAI settings PUT should save model lists in the unified write")
	require.Empty(t, settings.OpenAIWebImageModelIDs)
	require.NotContains(t, repo.values, "openai_web_image_model_ids")
	for _, key := range []string{service.SettingKeyOpenAIWebBackendModelMapping, service.SettingKeyOpenAIImageBackendModelMapping, service.SettingKeyOpenAIImageBackendModelMappingConfig} {
		require.NotContains(t, repo.getValueAfterSetMultiple, key)
	}
	require.JSONEq(t, `["free-text-a","free-image-a"]`, repo.values[service.SettingKeyOpenAIFreeModelIDs])
	require.JSONEq(t, `["paid-text-a","paid-image-a"]`, repo.values[service.SettingKeyOpenAIPaidModelIDs])
}

func TestSettingHandler_UpdateOpenAISettings_ModelListsTriggerOnUpdate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	settingSvc := service.NewSettingService(repo, &config.Config{})
	updateCalls := 0
	settingSvc.SetOnUpdateCallback(func() { updateCalls++ })
	handler := NewSettingHandler(settingSvc, nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_usage_probe_method": "responses",
		"openai_free_model_ids":     []string{"free-text-a"},
		"openai_paid_model_ids":     []string{"paid-text-a"},
	})

	require.Equal(t, []string{"free-text-a"}, settings.OpenAIFreeModelIDs)
	require.Equal(t, []string{"paid-text-a"}, settings.OpenAIPaidModelIDs)
	require.Equal(t, 1, updateCalls)
}

func TestSettingHandler_UpdateOpenAISettings_OmittedModelListsPreservesExistingValues(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIFreeModelIDs:              `["free-existing-a","free-existing-b"]`,
		service.SettingKeyOpenAIPaidModelIDs:              `["paid-existing-a","paid-existing-b"]`,
		service.SettingKeyOpenAIStickySessionNoSlotAction: service.OpenAIStickySessionNoSlotActionSwitchAccount,
	})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_usage_probe_method": "responses",
	})

	require.Equal(t, []string{"free-existing-a", "free-existing-b"}, settings.OpenAIFreeModelIDs)
	require.Equal(t, []string{"paid-existing-a", "paid-existing-b"}, settings.OpenAIPaidModelIDs)
	require.Equal(t, service.OpenAIStickySessionNoSlotActionSwitchAccount, settings.OpenAIStickySessionNoSlotAction)
	require.Equal(t, service.OpenAIStickySessionNoSlotActionSwitchAccount, repo.values[service.SettingKeyOpenAIStickySessionNoSlotAction])
	require.JSONEq(t, `["free-existing-a","free-existing-b"]`, repo.values[service.SettingKeyOpenAIFreeModelIDs])
	require.JSONEq(t, `["paid-existing-a","paid-existing-b"]`, repo.values[service.SettingKeyOpenAIPaidModelIDs])
}

func TestSettingHandler_UpdateOpenAISettings_PartialModelListUpdatePreservesOtherList(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name           string
		payload        map[string]any
		wantFree       []string
		wantPaid       []string
		wantStoredFree string
		wantStoredPaid string
	}{
		{
			name: "free only preserves paid",
			payload: map[string]any{
				"openai_usage_probe_method": "responses",
				"openai_free_model_ids":     []string{"free-new-a", " free-new-b ", "free-new-a"},
			},
			wantFree:       []string{"free-new-a", "free-new-b"},
			wantPaid:       []string{"paid-existing-a", "paid-existing-b"},
			wantStoredFree: `["free-new-a","free-new-b"]`,
			wantStoredPaid: `["paid-existing-a","paid-existing-b"]`,
		},
		{
			name: "paid only preserves free",
			payload: map[string]any{
				"openai_usage_probe_method": "responses",
				"openai_paid_model_ids":     []string{"paid-new-a", " paid-new-b ", "paid-new-a"},
			},
			wantFree:       []string{"free-existing-a", "free-existing-b"},
			wantPaid:       []string{"paid-new-a", "paid-new-b"},
			wantStoredFree: `["free-existing-a","free-existing-b"]`,
			wantStoredPaid: `["paid-new-a","paid-new-b"]`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newSettingHandlerRepoStub(map[string]string{
				service.SettingKeyOpenAIFreeModelIDs: `["free-existing-a","free-existing-b"]`,
				service.SettingKeyOpenAIPaidModelIDs: `["paid-existing-a","paid-existing-b"]`,
			})
			handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
			router := gin.New()
			router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

			settings := performUpdateOpenAISettingsRequest(t, router, tc.payload)

			require.Equal(t, tc.wantFree, settings.OpenAIFreeModelIDs)
			require.Equal(t, tc.wantPaid, settings.OpenAIPaidModelIDs)
			require.JSONEq(t, tc.wantStoredFree, repo.values[service.SettingKeyOpenAIFreeModelIDs])
			require.JSONEq(t, tc.wantStoredPaid, repo.values[service.SettingKeyOpenAIPaidModelIDs])
			require.Equal(t, 1, repo.setMultipleCalls)
		})
	}
}

func TestSettingHandler_UpdateOpenAISettings_RejectsExplicitEmptyModelListsWithoutSaving(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name    string
		payload map[string]any
	}{
		{
			name: "empty free list",
			payload: map[string]any{
				"openai_usage_probe_method": "responses",
				"openai_free_model_ids":     []string{},
			},
		},
		{
			name: "empty paid list",
			payload: map[string]any{
				"openai_usage_probe_method": "responses",
				"openai_paid_model_ids":     []string{},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newSettingHandlerRepoStub(map[string]string{
				service.SettingKeyOpenAIFreeModelIDs: `["free-existing-a"]`,
				service.SettingKeyOpenAIPaidModelIDs: `["paid-existing-a"]`,
			})
			handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
			router := gin.New()
			router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

			body, err := json.Marshal(tc.payload)
			require.NoError(t, err)
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings/openai", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Equal(t, 0, repo.setMultipleCalls)
			require.JSONEq(t, `["free-existing-a"]`, repo.values[service.SettingKeyOpenAIFreeModelIDs])
			require.JSONEq(t, `["paid-existing-a"]`, repo.values[service.SettingKeyOpenAIPaidModelIDs])
		})
	}
}

func TestSettingHandler_UpdateOpenAISettings_AuditsAdaptiveRectifierDiff(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyEnableOpenAIStreamRectifierAdaptive: "false",
		service.SettingKeyOpenAIStreamRectifierAdaptiveConfig: `{"window_seconds":120}`,
	})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42, Concurrency: 3})
		c.Set(string(middleware.ContextKeyUserRole), "admin")
		c.Next()
	})
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"enable_openai_stream_rectifier_adaptive": true,
		"openai_stream_rectifier_adaptive": map[string]any{
			"window_seconds": 240,
		},
	})

	require.True(t, settings.EnableOpenAIStreamRectifierAdaptive)
	require.Equal(t, 240, settings.OpenAIStreamRectifierAdaptive.WindowSeconds)
	logged := logs.String()
	require.Contains(t, logged, "settings updated")
	require.Contains(t, logged, "enable_openai_stream_rectifier_adaptive")
	require.Contains(t, logged, "openai_stream_rectifier_adaptive")
}

type stubOpenAIStreamRectifierAdaptiveStatusProvider struct {
	decision service.OpenAIStreamRectifierAdaptiveDecision
}

func (s stubOpenAIStreamRectifierAdaptiveStatusProvider) GetOpenAIStreamRectifierAdaptiveStatus(ctx context.Context, scope service.OpenAIStreamRectifierStatsScope) service.OpenAIStreamRectifierAdaptiveDecision {
	decision := s.decision
	decision.Snapshot.Scope = scope
	return decision
}

func (s stubOpenAIStreamRectifierAdaptiveStatusProvider) ListOpenAIStreamRectifierAdaptiveModelStatuses(ctx context.Context, filter service.OpenAIStreamRectifierModelStatsFilter) (service.OpenAIStreamRectifierAdaptiveModelStatusList, error) {
	decision := s.decision
	if decision.Snapshot.Scope.Model == "" {
		decision.Snapshot.Scope = service.OpenAIStreamRectifierStatsScope{Platform: service.PlatformOpenAI, Model: "gpt-test"}
	}
	return service.OpenAIStreamRectifierAdaptiveModelStatusList{Items: []service.OpenAIStreamRectifierAdaptiveDecision{decision}, Global: decision, Total: 1, UpdatedAt: decision.UpdatedAt}, nil
}

func TestSettingHandler_SetOpenAIGatewayService_HoldsAdaptiveStatusProvider(t *testing.T) {
	provider := stubOpenAIStreamRectifierAdaptiveStatusProvider{decision: service.OpenAIStreamRectifierAdaptiveDecision{Source: "injected"}}
	handler := NewSettingHandler(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{}), nil, nil, nil, nil, nil)

	handler.SetOpenAIGatewayService(provider)

	require.NotNil(t, handler.openAIGatewayService)
	require.Equal(t, "injected", handler.openAIGatewayService.GetOpenAIStreamRectifierAdaptiveStatus(context.Background(), service.OpenAIStreamRectifierStatsScope{}).Source)
}

func TestSettingHandler_GetOpenAIStreamRectifierAdaptiveStatus_ReturnsContractAndDurationMilliseconds(t *testing.T) {
	gin.SetMode(gin.TestMode)
	updatedAt := time.Date(2026, 5, 3, 10, 11, 12, 0, time.UTC)
	handler := NewSettingHandler(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{}), nil, nil, nil, nil, nil)
	handler.SetOpenAIGatewayService(stubOpenAIStreamRectifierAdaptiveStatusProvider{decision: service.OpenAIStreamRectifierAdaptiveDecision{
		Enabled:                         true,
		Applied:                         true,
		Source:                          "adaptive",
		Reason:                          "ok",
		UpdatedAt:                       updatedAt,
		ResponseHeaderEnabled:           true,
		FirstTokenEnabled:               true,
		StaticResponseHeaderTimeouts:    []time.Duration{8 * time.Second, 10 * time.Second},
		StaticFirstTokenTimeouts:        []time.Duration{5 * time.Second},
		SuggestedResponseHeaderTimeouts: []time.Duration{8500 * time.Millisecond, 11 * time.Second},
		SuggestedFirstTokenTimeouts:     []time.Duration{6500 * time.Millisecond},
		EffectiveResponseHeaderTimeouts: []time.Duration{8500 * time.Millisecond, 11 * time.Second},
		EffectiveFirstTokenTimeouts:     []time.Duration{6500 * time.Millisecond},
		Snapshot: service.OpenAIStreamRectifierStatsSnapshot{
			ResponseHeader: service.OpenAIStreamRectifierPhaseMetrics{SampleCount: 10, SuccessCount: 9, P50: 1500 * time.Millisecond, P90: 2500 * time.Millisecond, P95: 2750 * time.Millisecond, Avg: 1750 * time.Millisecond, TimeoutRate: 0.1, RetryRate: 0.2, RetrySuccessRate: 0.5},
			FirstToken:     service.OpenAIStreamRectifierPhaseMetrics{SampleCount: 8, SuccessCount: 8, P50: 2200 * time.Millisecond, P90: 3300 * time.Millisecond, P95: 4400 * time.Millisecond, Avg: 3000 * time.Millisecond, RetryRate: 0.3, RetrySuccessRate: 0.75},
			Request:        service.OpenAIStreamRectifierRequestMetrics{RetryRate: 0.2, RetrySuccessRate: 0.75, ExhaustedRate: 0.01, UpstreamErrorRate: 0.02},
		},
	}})
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", handler.GetOpenAIStreamRectifierAdaptiveStatus)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai/stream-rectifier/adaptive-status?endpoint=/v1/chat/completions&model=gpt-4.1", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(payloadBytes, &payload))

	require.Equal(t, true, payload["enabled"])
	require.Equal(t, true, payload["applied"])
	require.Equal(t, "adaptive", payload["source"])
	require.Equal(t, "ok", payload["reason"])
	require.Equal(t, updatedAt.Format(time.RFC3339), payload["updated_at"])
	require.Equal(t, true, payload["response_header_enabled"])
	require.Equal(t, true, payload["first_token_enabled"])
	require.NotContains(t, payload, "first_byte_enabled")
	require.Equal(t, []any{float64(8000), float64(10000)}, payload["static_response_header_timeouts"])
	require.Equal(t, []any{float64(5000)}, payload["static_first_token_timeouts"])
	require.Equal(t, []any{float64(8500), float64(11000)}, payload["suggested_response_header_timeouts"])
	require.NotContains(t, payload, "suggested_first_byte_timeouts")
	require.NotContains(t, payload, "effective_first_byte_timeouts")
	require.Equal(t, []any{float64(6500)}, payload["effective_first_token_timeouts"])
	responseHeader := payload["response_header"].(map[string]any)
	require.Equal(t, float64(1500), responseHeader["p50_ms"])
	require.Equal(t, float64(2500), responseHeader["p90_ms"])
	require.Equal(t, float64(2750), responseHeader["p95_ms"])
	require.Equal(t, float64(1750), responseHeader["avg_ms"])
	require.Equal(t, 0.2, responseHeader["retry_rate"])
	require.Equal(t, 0.5, responseHeader["retry_success_rate"])
	firstToken := payload["first_token"].(map[string]any)
	require.Equal(t, 0.3, firstToken["retry_rate"])
	require.Equal(t, 0.75, firstToken["retry_success_rate"])
	require.NotContains(t, payload, "first_byte")
	requestMetrics := payload["request"].(map[string]any)
	require.Equal(t, 0.2, requestMetrics["retry_rate"])
}

type capturingOpenAIStreamRectifierAdaptiveStatusProvider struct {
	decision service.OpenAIStreamRectifierAdaptiveDecision
	scope    service.OpenAIStreamRectifierStatsScope
}

func (s *capturingOpenAIStreamRectifierAdaptiveStatusProvider) GetOpenAIStreamRectifierAdaptiveStatus(ctx context.Context, scope service.OpenAIStreamRectifierStatsScope) service.OpenAIStreamRectifierAdaptiveDecision {
	s.scope = scope
	decision := s.decision
	decision.Snapshot.Scope = scope
	return decision
}

func (s *capturingOpenAIStreamRectifierAdaptiveStatusProvider) ListOpenAIStreamRectifierAdaptiveModelStatuses(ctx context.Context, filter service.OpenAIStreamRectifierModelStatsFilter) (service.OpenAIStreamRectifierAdaptiveModelStatusList, error) {
	decision := s.GetOpenAIStreamRectifierAdaptiveStatus(ctx, service.OpenAIStreamRectifierStatsScope{Platform: service.PlatformOpenAI, Model: "gpt-capture"})
	return service.OpenAIStreamRectifierAdaptiveModelStatusList{Items: []service.OpenAIStreamRectifierAdaptiveDecision{decision}, Global: decision, Total: 1, UpdatedAt: decision.UpdatedAt}, nil
}

func TestSettingHandler_GetOpenAIStreamRectifierAdaptiveStatus_DefaultsToGlobalScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	provider := &capturingOpenAIStreamRectifierAdaptiveStatusProvider{decision: service.OpenAIStreamRectifierAdaptiveDecision{Source: "observe", Reason: "disabled_observe_only"}}
	handler := NewSettingHandler(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{}), nil, nil, nil, nil, nil)
	handler.SetOpenAIGatewayService(provider)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", handler.GetOpenAIStreamRectifierAdaptiveStatus)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, service.OpenAIStreamRectifierGlobalStatsScope(), provider.scope)
}

func TestSettingHandler_GetOpenAIStreamRectifierAdaptiveModelStatuses_ReturnsModels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	updatedAt := time.Date(2026, 5, 4, 10, 11, 12, 0, time.UTC)
	provider := &capturingOpenAIStreamRectifierAdaptiveStatusProvider{decision: service.OpenAIStreamRectifierAdaptiveDecision{Enabled: true, Applied: false, Source: "fallback", Reason: "low_retry_success", UpdatedAt: updatedAt}}
	handler := NewSettingHandler(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{}), nil, nil, nil, nil, nil)
	handler.SetOpenAIGatewayService(provider)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai/stream-rectifier/adaptive-model-statuses", handler.GetOpenAIStreamRectifierAdaptiveModelStatuses)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai/stream-rectifier/adaptive-model-statuses?model=gpt-5.5", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var envelope map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	data := envelope["data"].(map[string]any)
	require.Equal(t, float64(1), data["total"])
	items := data["items"].([]any)
	require.Len(t, items, 1)
	item := items[0].(map[string]any)
	require.Equal(t, "gpt-capture", item["model"])
	require.Equal(t, "low_retry_success", item["reason"])
}

func TestSettingHandler_GetOpenAIStreamRectifierAdaptiveStatus_NilGatewayReturnsUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewSettingHandler(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", handler.GetOpenAIStreamRectifierAdaptiveStatus)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)
	var status dto.OpenAIStreamRectifierAdaptiveStatus
	require.NoError(t, json.Unmarshal(payloadBytes, &status))
	require.Equal(t, "unavailable", status.Reason)
	require.Equal(t, "fallback", status.Source)
	require.False(t, status.Applied)
	require.NotNil(t, status.StaticResponseHeaderTimeouts)
	require.NotNil(t, status.ResponseHeader)
}

func TestSettingHandler_GetOpenAIStreamRectifierAdaptiveStatus_ObserveOnlyFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewSettingHandler(service.NewSettingService(newSettingHandlerRepoStub(map[string]string{}), &config.Config{}), nil, nil, nil, nil, nil)
	handler.SetOpenAIGatewayService(stubOpenAIStreamRectifierAdaptiveStatusProvider{decision: service.OpenAIStreamRectifierAdaptiveDecision{
		Enabled:                         true,
		Applied:                         false,
		Source:                          "observe",
		Reason:                          "disabled_observe_only",
		StaticResponseHeaderTimeouts:    []time.Duration{8 * time.Second},
		StaticFirstTokenTimeouts:        []time.Duration{5 * time.Second},
		SuggestedResponseHeaderTimeouts: []time.Duration{9 * time.Second},
		SuggestedFirstTokenTimeouts:     []time.Duration{6 * time.Second},
		EffectiveResponseHeaderTimeouts: []time.Duration{8 * time.Second},
		EffectiveFirstTokenTimeouts:     []time.Duration{5 * time.Second},
	}})
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", handler.GetOpenAIStreamRectifierAdaptiveStatus)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai/stream-rectifier/adaptive-status", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)
	var status dto.OpenAIStreamRectifierAdaptiveStatus
	require.NoError(t, json.Unmarshal(payloadBytes, &status))
	require.True(t, status.Enabled)
	require.False(t, status.Applied)
	require.Equal(t, "observe", status.Source)
	require.Equal(t, "disabled_observe_only", status.Reason)
	require.Equal(t, []int64{9000}, status.SuggestedResponseHeaderTimeouts)
	require.Equal(t, []int64{8000}, status.EffectiveResponseHeaderTimeouts)
}

func TestAppendAdminOpenAIDiff_ReportsOnlyOpenAIChanges(t *testing.T) {
	before := &service.SystemSettings{
		EnableOpenAIStreamRectifier:                 true,
		EnableOpenAIStreamRectifierAdaptive:         false,
		OpenAIStreamRectifierAdaptiveSettings:       service.DefaultOpenAIStreamRectifierAdaptiveSettings(),
		OpenAIStreamResponseHeaderRectifierTimeouts: []int{8, 10, 12},
		OpenAIStreamFirstTokenRectifierTimeouts:     []int{5, 8, 10},
		OpenAIUsageProbeMethod:                      "responses",
		OpenAIStickySessionNoSlotAction:             service.OpenAIStickySessionNoSlotActionWait,
		OpenAIWarmPoolStartupGroupIDs:               []int64{3},
		OpenAIWarmPoolReleaseInactiveStartupGroups:  false,
	}
	afterAdaptive := service.DefaultOpenAIStreamRectifierAdaptiveSettings()
	afterAdaptive.WindowSeconds = 240
	after := &service.SystemSettings{
		EnableOpenAIStreamRectifier:                 false,
		EnableOpenAIStreamRectifierAdaptive:         true,
		OpenAIStreamRectifierAdaptiveSettings:       afterAdaptive,
		OpenAIStreamResponseHeaderRectifierTimeouts: []int{11, 13},
		OpenAIStreamFirstTokenRectifierTimeouts:     []int{5, 8, 10},
		OpenAIUsageProbeMethod:                      "wham",
		OpenAIStickySessionNoSlotAction:             service.OpenAIStickySessionNoSlotActionExceedConcurrency,
		OpenAIWarmPoolStartupGroupIDs:               []int64{3, 9},
		OpenAIWarmPoolReleaseInactiveStartupGroups:  true,
	}

	changed := appendAdminOpenAIDiff(nil, before, after)
	require.Equal(t, []string{
		"enable_openai_stream_rectifier",
		"enable_openai_stream_rectifier_adaptive",
		"openai_stream_rectifier_adaptive",
		"openai_stream_response_header_rectifier_timeouts",
		"openai_usage_probe_method",
		"openai_sticky_session_no_slot_action",
		"openai_warm_pool_startup_group_ids",
		"openai_warm_pool_release_inactive_startup_groups",
	}, changed)
}

func openAISettingsBoolPtr(v bool) *bool {
	return &v
}
