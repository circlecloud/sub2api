package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type openAIChatImageStorageTestEncryptor struct{}

func (e *openAIChatImageStorageTestEncryptor) Encrypt(plaintext string) (string, error) {
	return "ENC:" + plaintext, nil
}

func (e *openAIChatImageStorageTestEncryptor) Decrypt(ciphertext string) (string, error) {
	if strings.HasPrefix(ciphertext, "ENC:") {
		return strings.TrimPrefix(ciphertext, "ENC:"), nil
	}
	return ciphertext, fmt.Errorf("not encrypted")
}

type openAIChatImageStorageTestStore struct {
	headCalls     int
	uploadCalls   int
	presignCalls  int
	deleteCalls   int
	uploadedKey   string
	deletedKey    string
	presignKey    string
	presignExpiry time.Duration
	headErr       error
	uploadErr     error
	presignErr    error
	deleteErr     error
}

func (s *openAIChatImageStorageTestStore) Upload(_ context.Context, key string, body io.Reader, _ string) (int64, error) {
	s.uploadCalls++
	s.uploadedKey = key
	_, _ = io.ReadAll(body)
	if s.uploadErr != nil {
		return 0, s.uploadErr
	}
	return 2, nil
}

func (s *openAIChatImageStorageTestStore) Download(_ context.Context, _ string) (io.ReadCloser, error) {
	return nil, fmt.Errorf("unexpected download call")
}

func (s *openAIChatImageStorageTestStore) Delete(_ context.Context, key string) error {
	s.deleteCalls++
	s.deletedKey = key
	return s.deleteErr
}

func (s *openAIChatImageStorageTestStore) PresignURL(_ context.Context, key string, expiry time.Duration) (string, error) {
	s.presignCalls++
	s.presignKey = key
	s.presignExpiry = expiry
	if s.presignErr != nil {
		return "", s.presignErr
	}
	return "https://example.com/" + key, nil
}

func (s *openAIChatImageStorageTestStore) HeadBucket(_ context.Context) error {
	s.headCalls++
	return s.headErr
}

type openAIChatImageStorageTestFactory struct {
	store service.ObjectStore
	err   error
}

func (f *openAIChatImageStorageTestFactory) Build(_ context.Context, _ *service.S3CompatibleConfig) (service.ObjectStore, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.store, nil
}

func newOpenAIChatImageObjectStorageServiceForHandlerTest(repo *settingHandlerRepoStub, store service.ObjectStore) *service.OpenAIChatImageObjectStorageService {
	factory := &openAIChatImageStorageTestFactory{store: store}
	return service.NewOpenAIChatImageObjectStorageService(repo, &openAIChatImageStorageTestEncryptor{}, factory.Build)
}

func TestSettingHandler_GetSettings_IncludesOpenAIChatImageObjectStorage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	settingSvc := service.NewSettingService(repo, &config.Config{})
	storageSvc := newOpenAIChatImageObjectStorageServiceForHandlerTest(repo, &openAIChatImageStorageTestStore{})
	proxyID := int64(7)
	_, err := storageSvc.UpdateConfig(context.Background(), service.OpenAIChatImageObjectStorageConfig{
		Enabled:              true,
		Endpoint:             "https://s3.example.com",
		Region:               "auto",
		Bucket:               "chat-images",
		AccessKeyID:          "AKID",
		SecretAccessKey:      "handler-secret",
		Prefix:               "chat-images",
		ProxyID:              &proxyID,
		ForcePathStyle:       false,
		URLStrategy:          "public_url",
		PublicBaseURL:        "https://cdn.example.com",
		PresignTTLSeconds:    3600,
		UploadTimeoutSeconds: 15,
		MaxBytes:             4096,
		MirrorRemoteURL:      false,
		FallbackToDataURL:    true,
	})
	require.NoError(t, err)

	handler := NewSettingHandlerWithOpenAIChatImageObjectStorage(settingSvc, nil, nil, nil, nil, nil, nil, storageSvc)
	router := gin.New()
	router.GET("/api/v1/admin/settings", handler.GetSettings)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)

	var settings dto.SystemSettings
	require.NoError(t, json.Unmarshal(payloadBytes, &settings))
	require.True(t, settings.OpenAIChatImageObjectStorage.Enabled)
	require.Equal(t, "chat-images", settings.OpenAIChatImageObjectStorage.Bucket)
	require.Empty(t, settings.OpenAIChatImageObjectStorage.SecretAccessKey)
	require.True(t, settings.OpenAIChatImageObjectStorage.SecretAccessKeyConfigured)
	require.NotNil(t, settings.OpenAIChatImageObjectStorage.ProxyID)
	require.EqualValues(t, 7, *settings.OpenAIChatImageObjectStorage.ProxyID)
	require.False(t, settings.OpenAIChatImageObjectStorage.ForcePathStyle)
	require.Equal(t, "public_url", settings.OpenAIChatImageObjectStorage.URLStrategy)
	require.False(t, settings.OpenAIChatImageObjectStorage.MirrorRemoteURL)
	require.True(t, settings.OpenAIChatImageObjectStorage.FallbackToDataURL)
	require.Contains(t, rec.Body.String(), `"proxy_id":7`)
}

func TestSettingHandler_UpdateOpenAISettings_SavesOpenAIChatImageObjectStorageInUnifiedWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	repo.setErrByKey = map[string]error{
		service.SettingKeyOpenAIChatImageObjectStorageConfig: errors.New("separate object storage Set should not happen"),
	}
	settingSvc := service.NewSettingService(repo, &config.Config{})
	storageSvc := newOpenAIChatImageObjectStorageServiceForHandlerTest(repo, &openAIChatImageStorageTestStore{})
	handler := NewSettingHandlerWithOpenAIChatImageObjectStorage(settingSvc, nil, nil, nil, nil, nil, nil, storageSvc)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	settings := performUpdateOpenAISettingsRequest(t, router, map[string]any{
		"openai_usage_probe_method": "responses",
		"openai_chat_image_object_storage": map[string]any{
			"enabled":                true,
			"endpoint":               "https://s3.example.com",
			"region":                 "auto",
			"bucket":                 "chat-images",
			"access_key_id":          "AKID",
			"secret_access_key":      "handler-secret",
			"prefix":                 "chat-prefix",
			"force_path_style":       false,
			"url_strategy":           "public_url",
			"public_base_url":        "https://cdn.example.com",
			"presign_ttl_seconds":    7200,
			"upload_timeout_seconds": 20,
			"max_bytes":              2048,
			"mirror_remote_url":      false,
			"fallback_to_data_url":   true,
		},
	})

	require.Equal(t, "responses", settings.OpenAIUsageProbeMethod)
	require.True(t, settings.OpenAIChatImageObjectStorage.Enabled)
	require.Equal(t, "chat-images", settings.OpenAIChatImageObjectStorage.Bucket)
	require.Empty(t, settings.OpenAIChatImageObjectStorage.SecretAccessKey)
	require.True(t, settings.OpenAIChatImageObjectStorage.SecretAccessKeyConfigured)

	raw := repo.values[service.SettingKeyOpenAIChatImageObjectStorageConfig]
	var stored service.OpenAIChatImageObjectStorageConfig
	require.NoError(t, json.Unmarshal([]byte(raw), &stored))
	require.Equal(t, "ENC:handler-secret", stored.SecretAccessKey)
}

func TestSettingHandler_UpdateOpenAISettings_SavesOpenAIChatImageObjectStorage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	settingSvc := service.NewSettingService(repo, &config.Config{})
	storageSvc := newOpenAIChatImageObjectStorageServiceForHandlerTest(repo, &openAIChatImageStorageTestStore{})
	handler := NewSettingHandlerWithOpenAIChatImageObjectStorage(settingSvc, nil, nil, nil, nil, nil, nil, storageSvc)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	body, err := json.Marshal(map[string]any{
		"openai_usage_probe_method": "responses",
		"openai_chat_image_object_storage": map[string]any{
			"enabled":                true,
			"endpoint":               "https://s3.example.com",
			"region":                 "auto",
			"bucket":                 "chat-images",
			"access_key_id":          "AKID",
			"secret_access_key":      "handler-secret",
			"prefix":                 "chat-prefix",
			"proxy_id":               9,
			"force_path_style":       false,
			"url_strategy":           "public_url",
			"public_base_url":        "https://cdn.example.com",
			"presign_ttl_seconds":    7200,
			"upload_timeout_seconds": 20,
			"max_bytes":              2048,
			"mirror_remote_url":      false,
			"fallback_to_data_url":   true,
		},
	})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings/openai", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)

	var settings dto.OpenAISettings
	require.NoError(t, json.Unmarshal(payloadBytes, &settings))
	require.Equal(t, "responses", settings.OpenAIUsageProbeMethod)
	require.True(t, settings.OpenAIChatImageObjectStorage.Enabled)
	require.Equal(t, "chat-images", settings.OpenAIChatImageObjectStorage.Bucket)
	require.Empty(t, settings.OpenAIChatImageObjectStorage.SecretAccessKey)
	require.True(t, settings.OpenAIChatImageObjectStorage.SecretAccessKeyConfigured)
	require.NotNil(t, settings.OpenAIChatImageObjectStorage.ProxyID)
	require.EqualValues(t, 9, *settings.OpenAIChatImageObjectStorage.ProxyID)
	require.False(t, settings.OpenAIChatImageObjectStorage.ForcePathStyle)
	require.False(t, settings.OpenAIChatImageObjectStorage.MirrorRemoteURL)
	require.Contains(t, rec.Body.String(), `"proxy_id":9`)

	raw := repo.values[service.SettingKeyOpenAIChatImageObjectStorageConfig]
	require.Contains(t, raw, `"proxy_id":9`)
	require.NotContains(t, raw, "proxy_url")
	var stored service.OpenAIChatImageObjectStorageConfig
	require.NoError(t, json.Unmarshal([]byte(raw), &stored))
	require.Equal(t, "ENC:handler-secret", stored.SecretAccessKey)
	require.NotNil(t, stored.ProxyID)
	require.EqualValues(t, 9, *stored.ProxyID)
	require.Equal(t, "responses", repo.values[service.SettingKeyOpenAIUsageProbeMethod])
}

func TestSettingHandler_UpdateOpenAISettings_RejectsInvalidOpenAIChatImageObjectStorageBeforeSavingOpenAISettings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIUsageProbeMethod: "wham",
	})
	settingSvc := service.NewSettingService(repo, &config.Config{})
	storageSvc := newOpenAIChatImageObjectStorageServiceForHandlerTest(repo, &openAIChatImageStorageTestStore{})
	handler := NewSettingHandlerWithOpenAIChatImageObjectStorage(settingSvc, nil, nil, nil, nil, nil, nil, storageSvc)
	router := gin.New()
	router.PUT("/api/v1/admin/settings/openai", handler.UpdateOpenAISettings)

	body, err := json.Marshal(map[string]any{
		"openai_usage_probe_method": "responses",
		"openai_chat_image_object_storage": map[string]any{
			"enabled":           true,
			"bucket":            "chat-images",
			"access_key_id":     "AKID",
			"secret_access_key": "handler-secret",
			"url_strategy":      "public_url",
		},
	})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings/openai", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Equal(t, "wham", repo.values[service.SettingKeyOpenAIUsageProbeMethod])
	_, exists := repo.values[service.SettingKeyOpenAIChatImageObjectStorageConfig]
	require.False(t, exists)
}

func TestSettingHandler_TestOpenAIChatImageObjectStorage_Success(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	store := &openAIChatImageStorageTestStore{}
	settingSvc := service.NewSettingService(repo, &config.Config{})
	storageSvc := newOpenAIChatImageObjectStorageServiceForHandlerTest(repo, store)
	_, err := storageSvc.UpdateConfig(context.Background(), service.OpenAIChatImageObjectStorageConfig{
		Bucket:          "stored-bucket",
		AccessKeyID:     "stored-akid",
		SecretAccessKey: "stored-secret",
	})
	require.NoError(t, err)

	handler := NewSettingHandlerWithOpenAIChatImageObjectStorage(settingSvc, nil, nil, nil, nil, nil, nil, storageSvc)
	router := gin.New()
	router.POST("/api/v1/admin/settings/openai/chat-image-object-storage/test", handler.TestOpenAIChatImageObjectStorage)

	body, err := json.Marshal(map[string]any{
		"bucket":        "request-bucket",
		"access_key_id": "request-akid",
		"prefix":        "chat-prefix",
		"url_strategy":  "presigned_url",
	})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/settings/openai/chat-image-object-storage/test", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	dataBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)
	var data map[string]any
	require.NoError(t, json.Unmarshal(dataBytes, &data))
	require.Equal(t, true, data["ok"])
	require.Equal(t, "connection successful", data["message"])
	require.Equal(t, 1, store.headCalls)
	require.Equal(t, 1, store.uploadCalls)
	require.Equal(t, 1, store.presignCalls)
	require.Equal(t, 1, store.deleteCalls)
	require.True(t, strings.HasPrefix(store.uploadedKey, "chat-prefix/_healthcheck/"))
}

func TestSettingHandler_TestOpenAIChatImageObjectStorage_Failure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{})
	store := &openAIChatImageStorageTestStore{headErr: fmt.Errorf("bucket unavailable")}
	settingSvc := service.NewSettingService(repo, &config.Config{})
	storageSvc := newOpenAIChatImageObjectStorageServiceForHandlerTest(repo, store)
	handler := NewSettingHandlerWithOpenAIChatImageObjectStorage(settingSvc, nil, nil, nil, nil, nil, nil, storageSvc)
	router := gin.New()
	router.POST("/api/v1/admin/settings/openai/chat-image-object-storage/test", handler.TestOpenAIChatImageObjectStorage)

	body, err := json.Marshal(map[string]any{
		"bucket":            "request-bucket",
		"access_key_id":     "request-akid",
		"secret_access_key": "request-secret",
	})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/settings/openai/chat-image-object-storage/test", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	dataBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)
	var data map[string]any
	require.NoError(t, json.Unmarshal(dataBytes, &data))
	require.Equal(t, false, data["ok"])
	require.Contains(t, data["message"], "bucket unavailable")
	require.Equal(t, 1, store.headCalls)
	require.Equal(t, 0, store.uploadCalls)
}
