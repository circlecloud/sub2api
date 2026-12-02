package admin

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSettingHandlerKiroSettings_GetAndUpdate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newKiroHandlerSettingRepo()
	svc := service.NewSettingService(repo, nil)
	h := &SettingHandler{settingService: svc}
	r := gin.New()
	r.GET("/kiro", h.GetKiroSettings)
	r.PUT("/kiro", h.UpdateKiroSettings)

	put := httptest.NewRequest(http.MethodPut, "/kiro", bytes.NewBufferString(`{"credit_usd_rate":0.08,"default_region":"eu-west-1","default_profile_arn":"arn:aws:codewhisperer:eu-west-1:123456789012:profile/test","free_model_ids":[" free-a ","free-a","free-b"],"paid_model_ids":["paid-a"],"default_context_window":1000000,"account_request_interval_seconds":12,"account_queue_timeout_seconds":45,"account_queue_max_size":250,"model_context_windows":{"gpt-5.4":1000000,"claude-sonnet-4.6":200000},"keep_history_images_enabled":true,"many_image_downscale_enabled":false}`))
	put.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	r.ServeHTTP(putRec, put)
	require.Equal(t, http.StatusOK, putRec.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"credit_usd_rate":0.08,"default_region":"eu-west-1","default_profile_arn":"arn:aws:codewhisperer:eu-west-1:123456789012:profile/test","free_model_ids":["free-a","free-b"],"paid_model_ids":["paid-a"],"default_context_window":1000000,"account_request_interval_seconds":12,"account_queue_timeout_seconds":45,"account_queue_max_size":250,"model_context_windows":{"gpt-5.4":1000000,"claude-sonnet-4.6":200000},"keep_history_images_enabled":true,"many_image_downscale_enabled":false}}`, putRec.Body.String())

	get := httptest.NewRequest(http.MethodGet, "/kiro", nil)
	getRec := httptest.NewRecorder()
	r.ServeHTTP(getRec, get)
	require.Equal(t, http.StatusOK, getRec.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"credit_usd_rate":0.08,"default_region":"eu-west-1","default_profile_arn":"arn:aws:codewhisperer:eu-west-1:123456789012:profile/test","free_model_ids":["free-a","free-b"],"paid_model_ids":["paid-a"],"default_context_window":1000000,"account_request_interval_seconds":12,"account_queue_timeout_seconds":45,"account_queue_max_size":250,"model_context_windows":{"gpt-5.4":1000000,"claude-sonnet-4.6":200000},"keep_history_images_enabled":true,"many_image_downscale_enabled":false}}`, getRec.Body.String())

	patch := httptest.NewRequest(http.MethodPut, "/kiro", bytes.NewBufferString(`{"account_queue_timeout_seconds":60}`))
	patch.Header.Set("Content-Type", "application/json")
	patchRec := httptest.NewRecorder()
	r.ServeHTTP(patchRec, patch)
	require.Equal(t, http.StatusOK, patchRec.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"credit_usd_rate":0.08,"default_region":"eu-west-1","default_profile_arn":"arn:aws:codewhisperer:eu-west-1:123456789012:profile/test","free_model_ids":["free-a","free-b"],"paid_model_ids":["paid-a"],"default_context_window":1000000,"account_request_interval_seconds":12,"account_queue_timeout_seconds":60,"account_queue_max_size":250,"model_context_windows":{"gpt-5.4":1000000,"claude-sonnet-4.6":200000},"keep_history_images_enabled":true,"many_image_downscale_enabled":false}}`, patchRec.Body.String())
}

func TestSettingHandlerKiroModelListSyncSuccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newKiroHandlerSettingRepo()
	svc := service.NewSettingService(repo, nil)
	adminSvc := newStubAdminService()
	adminSvc.accounts = []service.Account{{ID: 91, Platform: service.PlatformKiro, Type: service.AccountTypeOAuth, Extra: map[string]any{"kiro_subscription_title": "KIRO FREE"}}}
	live := &kiroHandlerLiveModelService{models: []kiro.Model{{ID: " model-a "}, {ID: "model-a"}, {ID: "model-b"}}}
	h := &SettingHandler{settingService: svc}
	h.SetKiroModelSyncDeps(adminSvc, live)
	r := gin.New()
	r.POST("/kiro/model-lists/sync", h.SyncKiroModelList)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/kiro/model-lists/sync", bytes.NewBufferString(`{"tier":"free","account_id":91}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	settings, err := svc.GetKiroSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{"model-a", "model-b"}, settings.FreeModelIDs)
	require.NotEmpty(t, settings.PaidModelIDs)
}

func TestSettingHandlerKiroModelListSyncTierMismatch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newKiroHandlerSettingRepo()
	svc := service.NewSettingService(repo, nil)
	adminSvc := newStubAdminService()
	adminSvc.accounts = []service.Account{{ID: 92, Platform: service.PlatformKiro, Type: service.AccountTypeOAuth, Extra: map[string]any{"kiro_subscription_title": "KIRO POWER"}}}
	h := &SettingHandler{settingService: svc}
	h.SetKiroModelSyncDeps(adminSvc, &kiroHandlerLiveModelService{models: []kiro.Model{{ID: "paid-model"}}})
	r := gin.New()
	r.POST("/kiro/model-lists/sync", h.SyncKiroModelList)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/kiro/model-lists/sync", bytes.NewBufferString(`{"tier":"free","account_id":92}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	settings, err := svc.GetKiroSettings(context.Background())
	require.NoError(t, err)
	require.NotEqual(t, []string{"paid-model"}, settings.FreeModelIDs)
}

func TestSettingHandlerKiroModelListSyncEmptyModelsDoesNotSave(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newKiroHandlerSettingRepo()
	svc := service.NewSettingService(repo, nil)
	adminSvc := newStubAdminService()
	adminSvc.accounts = []service.Account{{ID: 93, Platform: service.PlatformKiro, Type: service.AccountTypeOAuth, Extra: map[string]any{"kiro_subscription_title": "KIRO FREE"}}}
	h := &SettingHandler{settingService: svc}
	h.SetKiroModelSyncDeps(adminSvc, &kiroHandlerLiveModelService{models: []kiro.Model{{ID: " "}}})
	r := gin.New()
	r.POST("/kiro/model-lists/sync", h.SyncKiroModelList)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/kiro/model-lists/sync", bytes.NewBufferString(`{"tier":"free","account_id":93}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	_, ok := repo.values[service.SettingKeyKiroFreeModelIDs]
	require.False(t, ok)
}

func TestSettingHandlerKiroSettings_InvalidDefaultContextWindowReturnsBadRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newKiroHandlerSettingRepo()
	svc := service.NewSettingService(repo, nil)
	h := &SettingHandler{settingService: svc}
	r := gin.New()
	r.PUT("/kiro", h.UpdateKiroSettings)

	req := httptest.NewRequest(http.MethodPut, "/kiro", bytes.NewBufferString(`{"default_context_window":0}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "default_context_window")
}

func TestSettingHandlerKiroSettings_InvalidRateReturnsBadRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newKiroHandlerSettingRepo()
	svc := service.NewSettingService(repo, nil)
	h := &SettingHandler{settingService: svc}
	r := gin.New()
	r.PUT("/kiro", h.UpdateKiroSettings)

	req := httptest.NewRequest(http.MethodPut, "/kiro", bytes.NewBufferString(`{"credit_usd_rate":0}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "credit_usd_rate")
}

func TestSettingHandlerKiroSettings_InvalidQueueSettingsReturnBadRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name string
		body string
		want string
	}{
		{"request_interval_negative", `{"account_request_interval_seconds":-1}`, "account_request_interval_seconds"},
		{"request_interval_too_large", `{"account_request_interval_seconds":86401}`, "account_request_interval_seconds"},
		{"queue_timeout_zero", `{"account_queue_timeout_seconds":0}`, "account_queue_timeout_seconds"},
		{"queue_timeout_too_large", `{"account_queue_timeout_seconds":3601}`, "account_queue_timeout_seconds"},
		{"queue_max_size_negative", `{"account_queue_max_size":-1}`, "account_queue_max_size"},
		{"queue_max_size_too_large", `{"account_queue_max_size":10001}`, "account_queue_max_size"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newKiroHandlerSettingRepo()
			svc := service.NewSettingService(repo, nil)
			h := &SettingHandler{settingService: svc}
			r := gin.New()
			r.PUT("/kiro", h.UpdateKiroSettings)

			req := httptest.NewRequest(http.MethodPut, "/kiro", bytes.NewBufferString(tt.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Contains(t, rec.Body.String(), tt.want)
		})
	}
}

type kiroHandlerLiveModelService struct {
	models []kiro.Model
	err    error
}

func (s *kiroHandlerLiveModelService) FetchAvailableModelsForAccount(ctx context.Context, account *service.Account) ([]kiro.Model, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.models, nil
}

type kiroHandlerSettingRepo struct {
	values          map[string]string
	lastSetMultiple map[string]string
}

func newKiroHandlerSettingRepo() *kiroHandlerSettingRepo {
	return &kiroHandlerSettingRepo{values: map[string]string{}}
}

func (r *kiroHandlerSettingRepo) Get(ctx context.Context, key string) (*service.Setting, error) {
	if v, ok := r.values[key]; ok {
		return &service.Setting{Key: key, Value: v}, nil
	}
	return nil, service.ErrSettingNotFound
}

func (r *kiroHandlerSettingRepo) GetValue(ctx context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *kiroHandlerSettingRepo) Set(ctx context.Context, key, value string) error {
	r.values[key] = value
	return nil
}

func (r *kiroHandlerSettingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	out := map[string]string{}
	for _, key := range keys {
		if v, ok := r.values[key]; ok {
			out[key] = v
		}
	}
	return out, nil
}

func (r *kiroHandlerSettingRepo) SetMultiple(ctx context.Context, values map[string]string) error {
	r.lastSetMultiple = map[string]string{}
	for key, value := range values {
		r.values[key] = value
		r.lastSetMultiple[key] = value
	}
	return nil
}

func (r *kiroHandlerSettingRepo) GetAll(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	for key, value := range r.values {
		out[key] = value
	}
	return out, nil
}

func (r *kiroHandlerSettingRepo) Delete(ctx context.Context, key string) error {
	delete(r.values, key)
	return nil
}
