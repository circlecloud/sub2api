package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/repository"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestImageUpscaleSettingsHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var verifyStatus atomic.Int32
	verifyStatus.Store(http.StatusOK)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer local-test-secret", r.Header.Get("Authorization"))
		if r.URL.Path == "/v1/auth/verify" {
			require.Equal(t, http.MethodGet, r.Method)
			w.WriteHeader(int(verifyStatus.Load()))
			_, _ = w.Write([]byte(`{"valid":true}`))
			return
		}
		require.Equal(t, "/readyz", r.URL.Path)
		_, _ = w.Write([]byte(`{"ready":true,"secret":"local-test-secret"}`))
	}))
	defer server.Close()
	repo := newSettingHandlerRepoStub(map[string]string{})
	cfg := &config.Config{Totp: config.TotpConfig{EncryptionKeyConfigured: true, EncryptionKey: strings.Repeat("42", 32)}}
	encryptor, err := repository.NewAESEncryptor(cfg)
	require.NoError(t, err)
	svc := service.NewImageUpscaleService(repo, nil, encryptor, cfg)
	handler := &SettingHandler{}
	handler.SetImageUpscaleService(svc)
	router := gin.New()
	router.GET("/settings/image-upscale", handler.GetImageUpscaleSettings)
	router.PUT("/settings/image-upscale", handler.UpdateImageUpscaleSettings)
	router.POST("/settings/image-upscale/health", handler.CheckImageUpscaleHealth)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		return rec
	}
	rec := request("GET", "/settings/image-upscale", "")
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), `"timeout_seconds":390`)
	rec = request("PUT", "/settings/image-upscale", `{"service_url":"`+server.URL+`","api_key":"local-test-secret","timeout_seconds":1200,"enabled_group_ids":[]}`)
	require.Equal(t, 200, rec.Code)
	require.NotContains(t, rec.Body.String(), "local-test-secret")
	stored, err := json.Marshal(repo.values)
	require.NoError(t, err)
	require.NotContains(t, string(stored), "local-test-secret")
	require.Contains(t, rec.Body.String(), `"api_key_configured":true`)
	rec = request("GET", "/settings/image-upscale", "")
	require.Equal(t, 200, rec.Code)
	require.NotContains(t, rec.Body.String(), "local-test-secret")
	rec = request("PUT", "/settings/image-upscale", `{"service_url":"`+server.URL+`","api_key":"","timeout_seconds":10,"enabled_group_ids":[]}`)
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), `"api_key_configured":true`)
	for _, body := range []string{`{"service_url":"file:///x","timeout_seconds":390}`, `{"service_url":"http://localhost","timeout_seconds":9}`, `{"service_url":"http://localhost","timeout_seconds":1201}`, `{"service_url":"http://localhost","timeout_seconds":390,"enabled_group_ids":[-1]}`} {
		rec = request("PUT", "/settings/image-upscale", body)
		require.Equal(t, 400, rec.Code)
	}
	rec = request("POST", "/settings/image-upscale/health", `{"check":"bad"}`)
	require.Equal(t, 400, rec.Code)
	for _, status := range []int{401, 404, 405, 503} {
		verifyStatus.Store(int32(status))
		before, err := json.Marshal(repo.values)
		require.NoError(t, err)
		rec = request("PUT", "/settings/image-upscale", `{"service_url":"`+server.URL+`","timeout_seconds":390}`)
		require.Equal(t, 400, rec.Code)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		require.NotContains(t, rec.Body.String(), "local-test-secret")
		if status == 404 || status == 405 {
			require.Contains(t, rec.Body.String(), "IMAGE_UPSCALE_AUTH_UNAVAILABLE")
			require.Contains(t, rec.Body.String(), "deploy GET /v1/auth/verify")
		}
		after, err := json.Marshal(repo.values)
		require.NoError(t, err)
		require.Equal(t, string(before), string(after))
	}
	rec = request("POST", "/settings/image-upscale/health", `{"check":"readyz"}`)
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), `"ready":true`)
	require.NotContains(t, rec.Body.String(), "local-test-secret")
}

func TestImageSettingsStorageOnlySavePreservesOpenAI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{service.SettingKeyOpenAIUsageProbeMethod: "responses"})
	settings := service.NewSettingService(repo, &config.Config{})
	storage := newOpenAIChatImageObjectStorageServiceForHandlerTest(repo, &openAIChatImageStorageTestStore{})
	handler := NewSettingHandlerWithOpenAIChatImageObjectStorage(settings, nil, nil, nil, nil, nil, nil, storage)
	router := gin.New()
	router.GET("/openai", handler.GetOpenAISettings)
	router.PUT("/openai", handler.UpdateOpenAISettings)
	get := func() map[string]any {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", "/openai", nil))
		require.Equal(t, 200, rec.Code)
		var envelope struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
		delete(envelope.Data, "openai_chat_image_object_storage")
		return envelope.Data
	}
	// Persist the existing OpenAI configuration, including its generated policy revision.
	initial := httptest.NewRecorder()
	initialReq := httptest.NewRequest("PUT", "/openai", bytes.NewBufferString(`{}`))
	initialReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(initial, initialReq)
	require.Equal(t, 200, initial.Code, initial.Body.String())
	before := get()
	body := `{"openai_chat_image_object_storage":{"enabled":false,"endpoint":"https://storage.example.com","bucket":"images","prefix":"custom-prefix","url_strategy":"presigned_url","presign_ttl_seconds":3600,"upload_timeout_seconds":30,"max_bytes":10485760,"fallback_to_data_url":true}}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/openai", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Equal(t, before, get())
	saved, err := storage.GetConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, "custom-prefix", saved.Prefix)
}
