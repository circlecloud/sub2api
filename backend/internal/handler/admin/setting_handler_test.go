package admin

import (

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type settingHandlerRepoStub struct {
	values                      map[string]string
	getMultipleErr              error
	setMultipleErr              error
	setErrByKey                 map[string]error
	getValueErrByKey            map[string]error
	getValueErrAfterSetMultiple map[string]error
	getValueAfterSetMultiple    []string
	setMultipleCalls            int
}

func newSettingHandlerRepoStub(values map[string]string) *settingHandlerRepoStub {
	copied := make(map[string]string, len(values))
	for key, value := range values {
		copied[key] = value
	}
	return &settingHandlerRepoStub{values: copied}
}

func TestSettingHandler_GetSettings_ReturnsOpenAIStreamRectifierFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyEnableOpenAIStreamRectifier:                 "false",
		service.SettingKeyEnableOpenAIStreamResponseHeaderRectifier:   "true",
		service.SettingKeyEnableOpenAIStreamFirstTokenRectifier:       "false",
		service.SettingKeyOpenAIStreamResponseHeaderRectifierTimeouts: `[11,13]`,
		service.SettingKeyOpenAIStreamFirstTokenRectifierTimeouts:     `[7,9]`,
	})
	handler := NewSettingHandler(service.NewSettingService(repo, &config.Config{Gateway: config.GatewayConfig{
		OpenAIStreamRectifierEnabled:                true,
		OpenAIStreamResponseHeaderRectifierEnabled:  false,
		OpenAIStreamFirstTokenRectifierEnabled:      true,
		OpenAIStreamResponseHeaderRectifierTimeouts: []int{8, 10, 12},
		OpenAIStreamFirstTokenRectifierTimeouts:     []int{5, 8, 10},
	}}), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/settings", handler.GetSettings)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)

	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)
	var settings dto.SystemSettings
	require.NoError(t, json.Unmarshal(payloadBytes, &settings))
	require.False(t, settings.EnableOpenAIStreamRectifier)
	require.True(t, settings.EnableOpenAIStreamResponseHeaderRectifier)
	require.False(t, settings.EnableOpenAIStreamFirstTokenRectifier)
	require.Equal(t, []int{11, 13}, settings.OpenAIStreamResponseHeaderRectifierTimeouts)
	require.Equal(t, []int{7, 9}, settings.OpenAIStreamFirstTokenRectifierTimeouts)
}


func TestSettingHandler_UpdateSettings_RoundTripsGeeTestFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	svc := service.NewSettingService(repo, &config.Config{})
	paymentConfigService := service.NewPaymentConfigService(nil, repo, nil)
	handler := NewSettingHandler(svc, nil, nil, nil, paymentConfigService, nil)
	router := gin.New()
	router.PUT("/api/v1/admin/settings", handler.UpdateSettings)

	settings := performUpdateSettingsRequest(t, router, map[string]any{
		"geetest_enabled":         true,
		"geetest_captcha_id":      "gee-captcha-id",
		"geetest_captcha_key":     "gee-captcha-key",
		"geetest_popup_on_submit": true,
	})

	require.True(t, settings.GeetestEnabled)
	require.Equal(t, "gee-captcha-id", settings.GeetestCaptchaID)
	require.True(t, settings.GeetestCaptchaKeyConfigured)
	require.True(t, settings.GeetestPopupOnSubmit)

	require.Equal(t, "true", repo.values[service.SettingKeyGeetestEnabled])
	require.Equal(t, "gee-captcha-id", repo.values[service.SettingKeyGeetestCaptchaID])
	require.Equal(t, "gee-captcha-key", repo.values[service.SettingKeyGeetestCaptchaKey])
	require.Equal(t, "true", repo.values[service.SettingKeyGeetestPopupOnSubmit])
}

func performUpdateSettingsRequest(t *testing.T, router *gin.Engine, payload map[string]any) dto.SystemSettings {
	t.Helper()

	body, err := json.Marshal(payload)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)

	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)

	var settings dto.SystemSettings
	require.NoError(t, json.Unmarshal(payloadBytes, &settings))
	return settings
}

func performUpdateOpenAISettingsRequest(t *testing.T, router *gin.Engine, payload map[string]any) dto.OpenAISettings {
	t.Helper()

	body, err := json.Marshal(payload)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings/openai", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)

	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)

	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)

	var settings dto.OpenAISettings
	require.NoError(t, json.Unmarshal(payloadBytes, &settings))
	return settings
}
