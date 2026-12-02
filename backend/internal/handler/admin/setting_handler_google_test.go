package admin

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSettingHandlerGoogleSettings_DefaultsAndNormalizedUpdate(t *testing.T) {
	repo := newSettingHandlerRepoStub(nil)
	svc := service.NewSettingService(repo, &config.Config{})
	router := googleSettingsTestRouter(&SettingHandler{settingService: svc})
	defaults := performGoogleSettingsRequest(t, router, http.MethodGet, "", http.StatusOK)
	require.NotEmpty(t, defaults.AntigravityModelIDs)
	require.NotNil(t, defaults.AntigravityHiddenQuotaWindows)

	settings := performGoogleSettingsRequest(t, router, http.MethodPut, `{
		"antigravity_model_ids":[" custom-id ","", "custom-id", "future-id"],
		"antigravity_quota_tag_prefixes":[{"group_key":" Gemini ","window":" 5H ","tag_prefix":" G "}],
		"antigravity_quota_bucket_catalog":[{"group_key":" Gemini ","window":" 5H ","group_name":"Gemini Models","group_description":"Shared quota\nAcross models","bucket_ids":[" GEMINI-5H "]}],
		"antigravity_hidden_quota_windows":[
			{"group_key":" Gemini ","window":" 5H "},
			{"group_key":"gemini","window":"5h"},
			{"group_key":"Future/Argon-A","window":"Unknown-14D"}
		]
	}`, http.StatusOK)
	require.Equal(t, []string{"custom-id", "future-id"}, settings.AntigravityModelIDs)
	require.Equal(t, []service.AntigravityHiddenQuotaWindow{
		{GroupKey: "gemini", Window: "5h"},
		{GroupKey: "future/argon-a", Window: "unknown-14d"},
	}, settings.AntigravityHiddenQuotaWindows)
	require.Equal(t, []service.AntigravityQuotaTagPrefix{{GroupKey: "gemini", Window: "5h", TagPrefix: "G"}}, settings.AntigravityQuotaTagPrefixes)
	require.Equal(t, []service.AntigravityQuotaBucketCatalogEntry{{GroupKey: "gemini", Window: "5h", GroupName: "Gemini Models", GroupDescription: "Shared quota\nAcross models", BucketIDs: []string{"gemini-5h"}}}, settings.AntigravityQuotaBucketCatalog)
	require.Equal(t, settings, performGoogleSettingsRequest(t, router, http.MethodGet, "", http.StatusOK))
}

func TestSettingHandlerGoogleSettings_PartialUpdatesAndClear(t *testing.T) {
	repo := &googleSettingsHandlerWriteRepo{settingHandlerRepoStub: newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyAntigravityModelIDs:           `["existing"]`,
		service.SettingKeyAntigravityHiddenQuotaWindows: `[{"group_key":"future","window":"custom"}]`,
	})}
	svc := service.NewSettingService(repo, &config.Config{})
	router := googleSettingsTestRouter(&SettingHandler{settingService: svc})
	settings := performGoogleSettingsRequest(t, router, http.MethodPut, `{"antigravity_model_ids":["new"]}`, http.StatusOK)
	require.Equal(t, []string{"new"}, settings.AntigravityModelIDs)
	require.Equal(t, []service.AntigravityHiddenQuotaWindow{{GroupKey: "future", Window: "custom"}}, settings.AntigravityHiddenQuotaWindows)
	require.Equal(t, map[string]string{service.SettingKeyAntigravityModelIDs: `["new"]`}, repo.writes[0])

	settings = performGoogleSettingsRequest(t, router, http.MethodPut, `{"antigravity_hidden_quota_windows":[]}`, http.StatusOK)
	require.Equal(t, []string{"new"}, settings.AntigravityModelIDs)
	require.Equal(t, []service.AntigravityHiddenQuotaWindow{}, settings.AntigravityHiddenQuotaWindows)
	require.Equal(t, map[string]string{service.SettingKeyAntigravityHiddenQuotaWindows: `[]`}, repo.writes[1])

	settings = performGoogleSettingsRequest(t, router, http.MethodPut, `{}`, http.StatusOK)
	require.Equal(t, []string{"new"}, settings.AntigravityModelIDs)
	require.Empty(t, settings.AntigravityHiddenQuotaWindows)
	require.Len(t, repo.writes, 2)
}

func TestSettingHandlerGoogleSettings_TierInheritanceAndExplicitEmpty(t *testing.T) {
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyAntigravityModelIDs:     `["public"]`,
		service.SettingKeyAntigravityPaidModelIDs: `["paid"]`,
	})
	router := googleSettingsTestRouter(&SettingHandler{settingService: service.NewSettingService(repo, nil)})
	settings := performGoogleSettingsRequest(t, router, http.MethodPut, `{"antigravity_free_model_ids":[]}`, http.StatusOK)
	require.NotNil(t, settings.AntigravityFreeModelIDs)
	require.Equal(t, []string{}, *settings.AntigravityFreeModelIDs)
	require.Equal(t, []string{"paid"}, *settings.AntigravityPaidModelIDs)
	settings = performGoogleSettingsRequest(t, router, http.MethodPut, `{"antigravity_free_model_ids":null}`, http.StatusOK)
	require.Nil(t, settings.AntigravityFreeModelIDs)
	require.Equal(t, []string{"public"}, settings.AntigravityModelIDs)
	require.Equal(t, []string{"paid"}, *settings.AntigravityPaidModelIDs)
}

func TestSettingHandlerGoogleSettings_InvalidPayloadDoesNotWriteOrNotify(t *testing.T) {
	for _, body := range []string{
		`null`, `[]`, `{"antigravity_model_ids":null}`, `{"antigravity_hidden_quota_windows":null}`,
		`{"antigravity_free_model_ids":[null]}`, `{"antigravity_paid_model_ids":["bad*"]}`, `{"antigravity_free_model_ids":{}}`,
		`{"antigravity_free_model_catalog":{}}`, `{"antigravity_free_model_source":"all","antigravity_free_model_ids":[]}`,
		`{"antigravity_quota_tag_prefixes":[{"group_key":"gemini","window":"7d","tag_prefix":"1234567890123"}]}`,
		`{"antigravity_quota_tag_prefixes":[{"group_key":"gemini","window":"7d","tag_prefix":"bad\nname"}]}`,
		`{"antigravity_quota_tag_prefixes":[{"group_key":"gemini","window":"7d","tag_prefix":"bad\ufeffname"}]}`,
		`{"antigravity_quota_tag_prefixes":[{"group_key":"gemini","window":"7d","tag_prefix":"bad\u2028name"}]}`,
		`{"antigravity_quota_bucket_catalog":null}`,
		`{"antigravity_quota_bucket_catalog":[{"group_key":"gemini","window":"7d","bucket_ids":["claude-7d"]}]}`,
		`{"antigravity_quota_bucket_catalog":[{"group_key":"gemini","window":"7d","group_description":"bad\u0000text","bucket_ids":["gemini-7d"]}]}`,
		`{"antigravity_model_ids":[]}`, `{"antigravity_model_ids":[" "]}`,
		`{"antigravity_model_ids":["gemini-*"]}`, `{"antigravity_model_ids":["bad model"]}`,
		`{"antigravity_model_ids":["\tcontrol"]}`, `{"antigravity_model_ids":["valid",null]}`,
		`{"antigravity_hidden_quota_windows":[null]}`,
		`{"antigravity_hidden_quota_windows":[{"group_key":"","window":"5h"}]}`,
		`{"antigravity_hidden_quota_windows":[{"group_key":"gemini","window":"\u0000"}]}`,
		`{"antigravity_model_ids":["valid"],"antigravity_hidden_quota_windows":[{"group_key":"gemini","window":""}]}`,
		`{"antigravity_model_ids":{}}`, `{"antigravity_hidden_quota_windows":"gemini"}`, `{`,
	} {
		t.Run(body, func(t *testing.T) {
			repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyAntigravityModelIDs: `["existing"]`})
			svc := service.NewSettingService(repo, &config.Config{})
			calls := 0
			svc.SetOnUpdateCallback(func() { calls++ })
			router := googleSettingsTestRouter(&SettingHandler{settingService: svc})
			performGoogleSettingsRequest(t, router, http.MethodPut, body, http.StatusBadRequest)
			require.Zero(t, repo.setMultipleCalls)
			require.Equal(t, `["existing"]`, repo.values[service.SettingKeyAntigravityModelIDs])
			require.Zero(t, calls)
		})
	}
}

func TestSettingHandlerGoogleSettings_RepositoryErrorsReturnFailure(t *testing.T) {
	for _, tc := range []struct{ name, method, body string }{
		{"get read failure", http.MethodGet, ""},
		{"put read failure", http.MethodPut, `{"antigravity_model_ids":["new"]}`},
		{"put save failure", http.MethodPut, `{"antigravity_model_ids":["new"]}`},
		{"put no-op read failure", http.MethodPut, `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyAntigravityModelIDs: `["existing"]`})
			if tc.name == "put save failure" {
				repo.setMultipleErr = errors.New("save failed")
			} else {
				repo.getMultipleErr = errors.New("read failed")
			}
			svc := service.NewSettingService(repo, &config.Config{})
			calls := 0
			svc.SetOnUpdateCallback(func() { calls++ })
			router := googleSettingsTestRouter(&SettingHandler{settingService: svc})
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(tc.method, "/api/v1/admin/settings/google", strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(recorder, request)
			require.Equal(t, http.StatusInternalServerError, recorder.Code, recorder.Body.String())
			var envelope struct {
				Code    int                     `json:"code"`
				Reason  string                  `json:"reason"`
				Message string                  `json:"message"`
				Data    *service.GoogleSettings `json:"data"`
			}
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
			require.Equal(t, http.StatusInternalServerError, envelope.Code)
			require.Nil(t, envelope.Data)
			if tc.name == "put read failure" {
				require.Equal(t, "GOOGLE_SETTINGS_COMMITTED_READ_FAILED", envelope.Reason)
				require.Equal(t, "设置已保存，但读取结果失败", envelope.Message)
				require.Equal(t, `["new"]`, repo.values[service.SettingKeyAntigravityModelIDs])
				require.Equal(t, 1, repo.setMultipleCalls)
				require.Equal(t, 1, calls)
			} else {
				require.NotEqual(t, "GOOGLE_SETTINGS_COMMITTED_READ_FAILED", envelope.Reason)
				require.Equal(t, "internal error", envelope.Message)
				require.Equal(t, `["existing"]`, repo.values[service.SettingKeyAntigravityModelIDs])
				require.Zero(t, calls)
			}
		})
	}
}

func TestSettingHandlerGoogleSettings_NotifyAfterSuccessfulSave(t *testing.T) {
	repo := newSettingHandlerRepoStub(nil)
	svc := service.NewSettingService(repo, &config.Config{})
	calls := 0
	svc.SetOnUpdateCallback(func() {
		calls++
		require.Equal(t, `["new"]`, repo.values[service.SettingKeyAntigravityModelIDs])
	})
	router := googleSettingsTestRouter(&SettingHandler{settingService: svc})
	performGoogleSettingsRequest(t, router, http.MethodPut, `{"antigravity_model_ids":["new"]}`, http.StatusOK)
	require.Equal(t, 1, calls)
}

func TestSettingHandlerGoogleSettings_UnconfiguredReturnsFailure(t *testing.T) {
	router := googleSettingsTestRouter(&SettingHandler{})
	performGoogleSettingsRequest(t, router, http.MethodGet, "", http.StatusInternalServerError)
	performGoogleSettingsRequest(t, router, http.MethodPut, `{}`, http.StatusInternalServerError)
}

func googleSettingsTestRouter(h *SettingHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/v1/admin/settings/google", h.GetGoogleSettings)
	router.PUT("/api/v1/admin/settings/google", h.UpdateGoogleSettings)
	return router
}

func performGoogleSettingsRequest(t *testing.T, router *gin.Engine, method, body string, wantStatus int) service.GoogleSettings {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(method, "/api/v1/admin/settings/google", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)
	require.Equal(t, wantStatus, recorder.Code, recorder.Body.String())
	var envelope struct {
		Code int                     `json:"code"`
		Data *service.GoogleSettings `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	if wantStatus != http.StatusOK {
		require.Nil(t, envelope.Data)
		return service.GoogleSettings{}
	}
	require.Zero(t, envelope.Code)
	require.NotNil(t, envelope.Data)
	return *envelope.Data
}

type googleSettingsHandlerWriteRepo struct {
	*settingHandlerRepoStub
	writes []map[string]string
}

func (r *settingHandlerRepoStub) UpdateGoogleModelSettings(ctx context.Context, _ []string, mutate func(map[string]string) (map[string]string, error)) error {
	updates, err := mutate(maps.Clone(r.values))
	if err != nil {
		return err
	}
	return r.SetMultiple(ctx, updates)
}

func (r *googleSettingsHandlerWriteRepo) UpdateGoogleModelSettings(ctx context.Context, _ []string, mutate func(map[string]string) (map[string]string, error)) error {
	updates, err := mutate(maps.Clone(r.values))
	if err != nil {
		return err
	}
	return r.SetMultiple(ctx, updates)
}

func (r *googleSettingsHandlerWriteRepo) SetMultiple(ctx context.Context, updates map[string]string) error {
	r.writes = append(r.writes, updates)
	return r.settingHandlerRepoStub.SetMultiple(ctx, updates)
}
