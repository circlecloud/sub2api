package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSettingHandler_UpdateOpenAISettings_BackendTimezone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, key := range []string{"openai_web_backend_config", "openai_image_backend_config"} {
		t.Run(key, func(t *testing.T) {
			repo := newSettingHandlerRepoStub(map[string]string{
				service.SettingKeyOpenAIWebBackendConfig: `{"timezone":"Asia/Tokyo","prompt_max_length":2048,"poll_timeout_seconds":420,"poll_min_interval_seconds":12}`,
			})
			handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
			router := gin.New()
			router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)
			for _, invalid := range []string{"Local", " Local ", "Mars/Olympus", "+08:00"} {
				before := repo.values[service.SettingKeyOpenAIWebBackendConfig]
				body, err := json.Marshal(map[string]any{key: map[string]any{"timezone": invalid}})
				require.NoError(t, err)
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings/openai", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
				require.Zero(t, repo.setMultipleCalls)
				require.Equal(t, before, repo.values[service.SettingKeyOpenAIWebBackendConfig])
			}
			settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{key: map[string]any{"poll_timeout_seconds": 240}})
			require.Equal(t, "Asia/Tokyo", settings.OpenAIWebBackendConfig.Timezone)
			settings = performUpdateOpenAISettingsRequest(t, router, map[string]any{key: map[string]any{"timezone": " Europe/Paris "}})
			require.Equal(t, "Europe/Paris", settings.OpenAIWebBackendConfig.Timezone)
			require.Equal(t, 240, settings.OpenAIWebBackendConfig.PollTimeoutSeconds)
			require.Equal(t, 2048, settings.OpenAIWebBackendConfig.PromptMaxLength)
			require.Equal(t, 12, settings.OpenAIWebBackendConfig.PollMinIntervalSeconds)
			require.Equal(t, settings.OpenAIWebBackendConfig, settings.OpenAIImageBackendConfig)
			settings = performUpdateOpenAISettingsRequest(t, router, map[string]any{key: map[string]any{"timezone": "  "}})
			require.Equal(t, "America/New_York", settings.OpenAIWebBackendConfig.Timezone)
		})
	}
}

func TestSettingHandler_GetOpenAISettings_ReturnsDedicatedOpenAISettings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIUsageProbeMethod:       "wham",
		service.SettingKeyOpenAIWebBackendConfig:       `{"prompt_max_length":2048,"poll_timeout_seconds":45,"poll_min_interval_seconds":3}`,
		service.SettingKeyOpenAIWebBackendModelMapping: `{"default_model":"gpt-4.1-mini","model_mapping":{"gpt-image-*":"auto","gpt-image-2":"gpt-5.4"}}`,
	})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	settings := decodeOpenAISettingsResponse(t, rec.Body.Bytes())
	require.Equal(t, "wham", settings.OpenAIUsageProbeMethod)
	require.Equal(t, dto.OpenAIImageResponsesModelMappingSettings{
		DefaultModel: "",
		ModelMapping: map[string]string{},
	}, settings.OpenAIImageResponsesModelMapping)
	wantMapping := dto.OpenAIImageBackendModelMappingSettings{
		DefaultModel: "gpt-4.1-mini",
		ModelMapping: map[string]string{
			"gpt-image-*": "auto",
			"gpt-image-2": "gpt-5.4",
		},
	}
	require.Equal(t, wantMapping, settings.OpenAIWebBackendModelMapping)
	require.Equal(t, wantMapping, settings.OpenAIImageBackendModelMapping)
	wantConfig := dto.OpenAIImageBackendConfigSettings{
		Timezone:               "America/New_York",
		PromptMaxLength:        2048,
		PollTimeoutSeconds:     45,
		PollMinIntervalSeconds: 3,
	}
	require.Equal(t, wantConfig, settings.OpenAIWebBackendConfig)
	require.Equal(t, wantConfig, settings.OpenAIImageBackendConfig)
}

func TestSettingHandler_GetOpenAISettings_FallsBackToLegacyOpenAIImageBackendFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIUsageProbeMethod:               "wham",
		service.SettingKeyOpenAIImageBackendConfig:             `{"prompt_max_length":1536,"poll_timeout_seconds":90,"poll_min_interval_seconds":5}`,
		service.SettingKeyOpenAIImageBackendModelMappingConfig: `{"default_model":"legacy-default","model_mapping":{"gpt-image-2":"legacy-target"}}`,
	})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	settings := decodeOpenAISettingsResponse(t, rec.Body.Bytes())
	wantMapping := dto.OpenAIImageBackendModelMappingSettings{
		DefaultModel: "legacy-default",
		ModelMapping: map[string]string{"gpt-image-2": "legacy-target"},
	}
	require.Equal(t, wantMapping, settings.OpenAIWebBackendModelMapping)
	require.Equal(t, wantMapping, settings.OpenAIImageBackendModelMapping)
	wantConfig := dto.OpenAIImageBackendConfigSettings{
		Timezone:               "America/New_York",
		PromptMaxLength:        1536,
		PollTimeoutSeconds:     90,
		PollMinIntervalSeconds: 5,
	}
	require.Equal(t, wantConfig, settings.OpenAIWebBackendConfig)
	require.Equal(t, wantConfig, settings.OpenAIImageBackendConfig)
}

func TestSettingHandler_GetOpenAISettings_FallsBackToDefaultOpenAIImageBackendConfigOnMalformedJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIUsageProbeMethod:   "wham",
		service.SettingKeyOpenAIImageBackendConfig: "{malformed",
	})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	settings := decodeOpenAISettingsResponse(t, rec.Body.Bytes())
	require.Equal(t, "wham", settings.OpenAIUsageProbeMethod)
	require.Equal(t, dto.OpenAIImageBackendConfigSettings{
		Timezone:               "America/New_York",
		PromptMaxLength:        1024,
		PollTimeoutSeconds:     300,
		PollMinIntervalSeconds: 10,
	}, settings.OpenAIImageBackendConfig)
}

func TestSettingHandler_UpdateOpenAISettings_OmittedOpenAIImageBackendModelMappingDoesNotReadAfterSave(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIImageBackendModelMappingConfig: `{"default_model":"gpt-4.1-mini","model_mapping":{"gpt-image-2":"gpt-5.4"}}`,
	})
	repo.getValueErrAfterSetMultiple = map[string]error{
		service.SettingKeyOpenAIImageBackendModelMappingConfig: errors.New("mapping read after save should not happen"),
	}
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_usage_probe_method": "responses",
	})

	require.Equal(t, "responses", settings.OpenAIUsageProbeMethod)
	require.Equal(t, dto.OpenAIImageBackendModelMappingSettings{
		DefaultModel: "gpt-4.1-mini",
		ModelMapping: map[string]string{"gpt-image-2": "gpt-5.4"},
	}, settings.OpenAIImageBackendModelMapping)
}

func TestSettingHandler_UpdateOpenAISettings_SavesOpenAIImageBackendModelMappingInUnifiedWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	repo.setErrByKey = map[string]error{
		service.SettingKeyOpenAIWebBackendModelMapping:         errors.New("separate mapping Set should not happen"),
		service.SettingKeyOpenAIImageBackendModelMapping:       errors.New("legacy mapping Set should not happen"),
		service.SettingKeyOpenAIImageBackendModelMappingConfig: errors.New("legacy mapping config Set should not happen"),
	}
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_usage_probe_method": "responses",
		"openai_image_backend_model_mapping": map[string]any{
			"default_model": "gpt-4.1-mini",
			"model_mapping": map[string]any{
				"gpt-image-2": "gpt-5.4",
			},
		},
	})

	require.Equal(t, "responses", settings.OpenAIUsageProbeMethod)
	require.Equal(t, dto.OpenAIImageBackendModelMappingSettings{
		DefaultModel: "gpt-4.1-mini",
		ModelMapping: map[string]string{"gpt-image-2": "gpt-5.4"},
	}, settings.OpenAIImageBackendModelMapping)
	require.Equal(t, `{"default_model":"gpt-4.1-mini","model_mapping":{"gpt-image-2":"gpt-5.4"}}`, repo.values[service.SettingKeyOpenAIWebBackendModelMapping])
	require.NotContains(t, repo.values, service.SettingKeyOpenAIImageBackendModelMapping)
	require.NotContains(t, repo.values, service.SettingKeyOpenAIImageBackendModelMappingConfig)
}

func TestSettingHandler_UpdateOpenAISettings_PreservesResponsesModelInheritance(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	settingsService := service.NewSettingService(repo, &config.Config{})
	handler := NewSettingHandler(settingsService, nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	for _, defaultModel := range []string{"", "gpt-5.4-mini"} {
		settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{
			"openai_image_responses_model_mapping": map[string]any{
				"default_model": defaultModel,
				"model_mapping": map[string]string{"gpt-image-2": " "},
			},
		})
		require.Equal(t, defaultModel, settings.OpenAIImageResponsesModelMapping.DefaultModel)
		require.Empty(t, settings.OpenAIImageResponsesModelMapping.ModelMapping["gpt-image-2"])
		var stored service.OpenAIImageResponsesModelMappingConfig
		require.NoError(t, json.Unmarshal([]byte(repo.values[service.SettingKeyOpenAIImageResponsesModelMappingConfig]), &stored))
		require.Equal(t, defaultModel, stored.DefaultModel)
		require.Empty(t, stored.ModelMapping["gpt-image-2"])
		model, err := settingsService.ResolveOpenAIImageResponsesMainModel(context.Background(), "unmapped")
		require.NoError(t, err)
		want := defaultModel
		if want == "" {
			want = "gpt-6-luna"
		}
		require.Equal(t, want, model)
		model, err = settingsService.ResolveOpenAIImageResponsesMainModel(context.Background(), "gpt-image-2")
		require.NoError(t, err)
		require.Equal(t, "gpt-6-luna", model)
	}
}

func TestSettingHandler_UpdateOpenAISettings_SavesOpenAIImageBackendConfigInUnifiedWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeySiteName: "Existing Site",
	})
	repo.setErrByKey = map[string]error{
		service.SettingKeyOpenAIWebBackendConfig:   errors.New("separate backend config Set should not happen"),
		service.SettingKeyOpenAIImageBackendConfig: errors.New("legacy backend config Set should not happen"),
	}
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_usage_probe_method": "responses",
		"openai_image_backend_config": map[string]any{
			"prompt_max_length":         2048,
			"poll_timeout_seconds":      1,
			"poll_min_interval_seconds": 99,
		},
	})

	require.Equal(t, "responses", settings.OpenAIUsageProbeMethod)
	wantConfig := dto.OpenAIImageBackendConfigSettings{
		Timezone:               "America/New_York",
		PromptMaxLength:        2048,
		PollTimeoutSeconds:     30,
		PollMinIntervalSeconds: 29,
	}
	require.Equal(t, wantConfig, settings.OpenAIWebBackendConfig)
	require.Equal(t, wantConfig, settings.OpenAIImageBackendConfig)
	require.Equal(t, 1, repo.setMultipleCalls, "OpenAI settings PUT should save backend config in the unified write")
	require.JSONEq(t, `{"timezone":"America/New_York","prompt_max_length":2048,"poll_timeout_seconds":30,"poll_min_interval_seconds":29}`, repo.values[service.SettingKeyOpenAIWebBackendConfig])
	require.NotContains(t, repo.values, service.SettingKeyOpenAIImageBackendConfig)
	require.Equal(t, "Existing Site", repo.values[service.SettingKeySiteName])
}

func TestSettingHandler_UpdateOpenAISettings_MergesPartialOpenAIImageBackendConfigWithExistingConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeySiteName:               "Existing Site",
		service.SettingKeyOpenAIWebBackendConfig: `{"prompt_max_length":2048,"poll_timeout_seconds":420,"poll_min_interval_seconds":12}`,
	})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_usage_probe_method": "responses",
		"openai_image_backend_config": map[string]any{
			"poll_min_interval_seconds": 5,
		},
	})

	require.Equal(t, "responses", settings.OpenAIUsageProbeMethod)
	require.Equal(t, dto.OpenAIImageBackendConfigSettings{
		Timezone:               "America/New_York",
		PromptMaxLength:        2048,
		PollTimeoutSeconds:     420,
		PollMinIntervalSeconds: 5,
	}, settings.OpenAIImageBackendConfig)
	require.JSONEq(t, `{"timezone":"America/New_York","prompt_max_length":2048,"poll_timeout_seconds":420,"poll_min_interval_seconds":5}`, repo.values[service.SettingKeyOpenAIWebBackendConfig])
	require.Equal(t, "Existing Site", repo.values[service.SettingKeySiteName])
}

func TestSettingHandler_UpdateOpenAISettings_OmittingOpenAIImageBackendConfigPreservesExistingConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeySiteName:                 "Existing Site",
		service.SettingKeyOpenAIImageBackendConfig: `{"prompt_max_length":1536,"poll_timeout_seconds":90,"poll_min_interval_seconds":5}`,
	})
	repo.getValueErrAfterSetMultiple = map[string]error{
		service.SettingKeyOpenAIImageBackendConfig: errors.New("backend config read after save should not happen"),
	}
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_usage_probe_method": "responses",
	})

	require.Equal(t, "responses", settings.OpenAIUsageProbeMethod)
	require.Equal(t, dto.OpenAIImageBackendConfigSettings{
		Timezone:               "America/New_York",
		PromptMaxLength:        1536,
		PollTimeoutSeconds:     90,
		PollMinIntervalSeconds: 5,
	}, settings.OpenAIImageBackendConfig)
	require.JSONEq(t, `{"prompt_max_length":1536,"poll_timeout_seconds":90,"poll_min_interval_seconds":5}`, repo.values[service.SettingKeyOpenAIImageBackendConfig])
	require.NotContains(t, repo.values, service.SettingKeyOpenAIWebBackendConfig)
	require.Equal(t, "Existing Site", repo.values[service.SettingKeySiteName])
	repo.getValueErrAfterSetMultiple = nil

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	fetched := decodeOpenAISettingsResponse(t, rec.Body.Bytes())
	require.Equal(t, settings.OpenAIImageBackendConfig, fetched.OpenAIImageBackendConfig)
}

func TestSettingHandler_UpdateOpenAISettings_RoundTripsOpenAIImageBackendModelMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_usage_probe_method": "responses",
		"openai_image_backend_model_mapping": map[string]any{
			"default_model": "  gpt-4.1-mini  ",
			"model_mapping": map[string]any{
				" gpt-image-2 ":   " gpt-5.4 ",
				" gpt-image-* ":   " auto ",
				"   ":             "ignored",
				"gpt-image-empty": "   ",
			},
		},
	})

	require.Equal(t, "responses", settings.OpenAIUsageProbeMethod)
	require.Equal(t, "gpt-4.1-mini", settings.OpenAIImageBackendModelMapping.DefaultModel)
	require.Equal(t, map[string]string{
		"gpt-image-2":     "gpt-5.4",
		"gpt-image-*":     "auto",
		"gpt-image-empty": "auto",
	}, settings.OpenAIImageBackendModelMapping.ModelMapping)

	stored := repo.values[service.SettingKeyOpenAIWebBackendModelMapping]
	var storedCfg service.OpenAIImageBackendModelMappingConfig
	require.NoError(t, json.Unmarshal([]byte(stored), &storedCfg))
	require.Equal(t, settings.OpenAIImageBackendModelMapping.DefaultModel, storedCfg.DefaultModel)
	require.Equal(t, settings.OpenAIImageBackendModelMapping.ModelMapping, storedCfg.ModelMapping)
	require.NotContains(t, repo.values, service.SettingKeyOpenAIImageBackendModelMapping)
	require.NotContains(t, repo.values, service.SettingKeyOpenAIImageBackendModelMappingConfig)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	fetched := decodeOpenAISettingsResponse(t, rec.Body.Bytes())
	require.Equal(t, settings.OpenAIImageBackendModelMapping, fetched.OpenAIImageBackendModelMapping)
}

func TestSettingHandler_UpdateOpenAISettings_OmittingOpenAIImageBackendModelMappingPreservesExistingConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIImageBackendModelMappingConfig: `{"default_model":"gpt-4.1-mini","model_mapping":{"gpt-image-2":"gpt-5.4"}}`,
	})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings/openai", handler.GetOpenAISettings)
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_usage_probe_method": "responses",
	})

	require.Equal(t, "responses", settings.OpenAIUsageProbeMethod)
	require.Equal(t, dto.OpenAIImageBackendModelMappingSettings{
		DefaultModel: "gpt-4.1-mini",
		ModelMapping: map[string]string{"gpt-image-2": "gpt-5.4"},
	}, settings.OpenAIImageBackendModelMapping)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	fetched := decodeOpenAISettingsResponse(t, rec.Body.Bytes())
	require.Equal(t, settings.OpenAIImageBackendModelMapping, fetched.OpenAIImageBackendModelMapping)
}

func decodeOpenAISettingsResponse(t *testing.T, body []byte) dto.OpenAISettings {
	t.Helper()

	var resp response.Response
	require.NoError(t, json.Unmarshal(body, &resp))
	require.Equal(t, 0, resp.Code)

	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)

	var settings dto.OpenAISettings
	require.NoError(t, json.Unmarshal(payloadBytes, &settings))
	return settings
}
