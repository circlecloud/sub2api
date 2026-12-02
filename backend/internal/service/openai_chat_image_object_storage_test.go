//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type openAIChatImageObjectStoreSpy struct {
	headCalls           int
	uploadCalls         int
	presignCalls        int
	deleteCalls         int
	uploadedKey         string
	uploadedKeys        []string
	uploadedBody        string
	uploadedContentType string
	deletedKey          string
	deletedKeys         []string
	presignKey          string
	presignExpiry       time.Duration
	headErr             error
	uploadErr           error
	presignErr          error
	deleteErr           error
	uploadFn            func(ctx context.Context, key string, body io.Reader, contentType string) (int64, error)
}

func (s *openAIChatImageObjectStoreSpy) Upload(ctx context.Context, key string, body io.Reader, contentType string) (int64, error) {
	s.uploadCalls++
	s.uploadedKey = key
	s.uploadedKeys = append(s.uploadedKeys, key)
	s.uploadedContentType = contentType
	data, err := io.ReadAll(body)
	if err != nil {
		return 0, err
	}
	s.uploadedBody = string(data)
	if s.uploadFn != nil {
		return s.uploadFn(ctx, key, strings.NewReader(s.uploadedBody), contentType)
	}
	if s.uploadErr != nil {
		return 0, s.uploadErr
	}
	return int64(len(data)), nil
}

func (s *openAIChatImageObjectStoreSpy) Download(_ context.Context, _ string) (io.ReadCloser, error) {
	return nil, fmt.Errorf("unexpected download call")
}

func (s *openAIChatImageObjectStoreSpy) Delete(_ context.Context, key string) error {
	s.deleteCalls++
	s.deletedKey = key
	s.deletedKeys = append(s.deletedKeys, key)
	return s.deleteErr
}

func (s *openAIChatImageObjectStoreSpy) PresignURL(_ context.Context, key string, expiry time.Duration) (string, error) {
	s.presignCalls++
	s.presignKey = key
	s.presignExpiry = expiry
	if s.presignErr != nil {
		return "", s.presignErr
	}
	return "https://example.com/" + key, nil
}

func (s *openAIChatImageObjectStoreSpy) HeadBucket(_ context.Context) error {
	s.headCalls++
	return s.headErr
}

type openAIChatImageObjectStoreFactorySpy struct {
	store   ObjectStore
	err     error
	lastCfg *S3CompatibleConfig
}

func (f *openAIChatImageObjectStoreFactorySpy) Build(_ context.Context, cfg *S3CompatibleConfig) (ObjectStore, error) {
	if cfg != nil {
		cloned := *cfg
		f.lastCfg = &cloned
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.store, nil
}

func newTestOpenAIChatImageObjectStorageService(repo *mockSettingRepo, factory *openAIChatImageObjectStoreFactorySpy) *OpenAIChatImageObjectStorageService {
	return NewOpenAIChatImageObjectStorageService(repo, &plainEncryptor{}, factory.Build)
}

type openAIChatImageProxyRepoStub struct {
	proxies    map[int64]*Proxy
	getCalls   []int64
	getByIDErr error
}

var _ ProxyRepository = (*openAIChatImageProxyRepoStub)(nil)

func (r *openAIChatImageProxyRepoStub) Create(context.Context, *Proxy) error {
	return fmt.Errorf("unexpected Create call")
}

func (r *openAIChatImageProxyRepoStub) GetByID(_ context.Context, id int64) (*Proxy, error) {
	r.getCalls = append(r.getCalls, id)
	if r.getByIDErr != nil {
		return nil, r.getByIDErr
	}
	if proxy, ok := r.proxies[id]; ok && proxy != nil {
		cloned := *proxy
		return &cloned, nil
	}
	return nil, ErrProxyNotFound
}

func (r *openAIChatImageProxyRepoStub) ListByIDs(context.Context, []int64) ([]Proxy, error) {
	return nil, fmt.Errorf("unexpected ListByIDs call")
}

func (r *openAIChatImageProxyRepoStub) Update(context.Context, *Proxy) error {
	return fmt.Errorf("unexpected Update call")
}

func (r *openAIChatImageProxyRepoStub) Delete(context.Context, int64) error {
	return fmt.Errorf("unexpected Delete call")
}

func (r *openAIChatImageProxyRepoStub) List(context.Context, pagination.PaginationParams) ([]Proxy, *pagination.PaginationResult, error) {
	return nil, nil, fmt.Errorf("unexpected List call")
}

func (r *openAIChatImageProxyRepoStub) ListWithFilters(context.Context, pagination.PaginationParams, string, string, string) ([]Proxy, *pagination.PaginationResult, error) {
	return nil, nil, fmt.Errorf("unexpected ListWithFilters call")
}

func (r *openAIChatImageProxyRepoStub) ListWithFiltersAndAccountCount(context.Context, pagination.PaginationParams, string, string, string) ([]ProxyWithAccountCount, *pagination.PaginationResult, error) {
	return nil, nil, fmt.Errorf("unexpected ListWithFiltersAndAccountCount call")
}

func (r *openAIChatImageProxyRepoStub) ListActive(context.Context) ([]Proxy, error) {
	return nil, fmt.Errorf("unexpected ListActive call")
}

func (r *openAIChatImageProxyRepoStub) ListActiveWithAccountCount(context.Context) ([]ProxyWithAccountCount, error) {
	return nil, fmt.Errorf("unexpected ListActiveWithAccountCount call")
}

func (r *openAIChatImageProxyRepoStub) ExistsByHostPortAuth(context.Context, string, int, string, string) (bool, error) {
	return false, fmt.Errorf("unexpected ExistsByHostPortAuth call")
}

func (r *openAIChatImageProxyRepoStub) CountAccountsByProxyID(context.Context, int64) (int64, error) {
	return 0, fmt.Errorf("unexpected CountAccountsByProxyID call")
}

func (r *openAIChatImageProxyRepoStub) ListAccountSummariesByProxyID(context.Context, int64) ([]ProxyAccountSummary, error) {
	return nil, fmt.Errorf("unexpected ListAccountSummariesByProxyID call")
}

func (r *openAIChatImageProxyRepoStub) SweepExpiredProxies(context.Context, time.Time) (int64, error) {
	return 0, fmt.Errorf("unexpected SweepExpiredProxies call")
}

func (r *openAIChatImageProxyRepoStub) ListAllForFallback(context.Context) ([]Proxy, error) {
	return nil, fmt.Errorf("unexpected ListAllForFallback call")
}

func (r *openAIChatImageProxyRepoStub) CountExpired(context.Context) (int64, error) {
	return 0, fmt.Errorf("unexpected CountExpired call")
}

func (r *openAIChatImageProxyRepoStub) CountExpiringSoon(context.Context, time.Time) (int64, error) {
	return 0, fmt.Errorf("unexpected CountExpiringSoon call")
}

func int64PtrForOpenAIChatImageObjectStorageTest(v int64) *int64 {
	return &v
}

func TestOpenAIChatImageObjectStorageService_GetConfigDefaults(t *testing.T) {
	repo := newMockSettingRepo()
	svc := newTestOpenAIChatImageObjectStorageService(repo, &openAIChatImageObjectStoreFactorySpy{})

	cfg, err := svc.GetConfig(context.Background())
	require.NoError(t, err)
	require.False(t, cfg.Enabled)
	require.Empty(t, cfg.Endpoint)
	require.Equal(t, "us-east-1", cfg.Region)
	require.Empty(t, cfg.Bucket)
	require.Empty(t, cfg.AccessKeyID)
	require.Empty(t, cfg.SecretAccessKey)
	require.False(t, cfg.SecretAccessKeyConfigured)
	require.Equal(t, "openai-images", cfg.Prefix)
	require.True(t, cfg.ForcePathStyle)
	require.Equal(t, "presigned_url", cfg.URLStrategy)
	require.Equal(t, 86400, cfg.PresignTTLSeconds)
	require.Equal(t, 30, cfg.UploadTimeoutSeconds)
	require.EqualValues(t, 20971520, cfg.MaxBytes)
	require.True(t, cfg.MirrorRemoteURL)
	require.False(t, cfg.FallbackToDataURL)
}

func TestOpenAIChatImageObjectStorageService_UpdateConfigEncryptsAndMasksSecret(t *testing.T) {
	repo := newMockSettingRepo()
	svc := newTestOpenAIChatImageObjectStorageService(repo, &openAIChatImageObjectStoreFactorySpy{})
	proxyID := int64(42)

	updated, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
		Enabled:              true,
		Endpoint:             "https://s3.example.com",
		Region:               "auto",
		Bucket:               "chat-images",
		AccessKeyID:          "AKID",
		SecretAccessKey:      "super-secret",
		Prefix:               "custom-prefix",
		ProxyID:              &proxyID,
		ProxyURL:             "http://should-not-persist.example.com:8080",
		ForcePathStyle:       false,
		URLStrategy:          "public_url",
		PublicBaseURL:        "https://cdn.example.com",
		PresignTTLSeconds:    3600,
		UploadTimeoutSeconds: 12,
		MaxBytes:             1024,
		MirrorRemoteURL:      false,
		FallbackToDataURL:    true,
	})
	require.NoError(t, err)
	require.Empty(t, updated.SecretAccessKey)
	require.True(t, updated.SecretAccessKeyConfigured)
	require.NotNil(t, updated.ProxyID)
	require.EqualValues(t, 42, *updated.ProxyID)
	require.Empty(t, updated.ProxyURL)
	require.False(t, updated.ForcePathStyle)
	require.False(t, updated.MirrorRemoteURL)

	raw, err := repo.GetValue(context.Background(), SettingKeyOpenAIChatImageObjectStorageConfig)
	require.NoError(t, err)
	require.Contains(t, raw, `"proxy_id":42`)
	require.NotContains(t, raw, "proxy_url")
	var stored OpenAIChatImageObjectStorageConfig
	require.NoError(t, json.Unmarshal([]byte(raw), &stored))
	require.Equal(t, "ENC:super-secret", stored.SecretAccessKey)
	require.True(t, stored.SecretAccessKeyConfigured)
	require.NotNil(t, stored.ProxyID)
	require.EqualValues(t, 42, *stored.ProxyID)
	require.Empty(t, stored.ProxyURL)

	loaded, err := svc.GetConfig(context.Background())
	require.NoError(t, err)
	require.Empty(t, loaded.SecretAccessKey)
	require.True(t, loaded.SecretAccessKeyConfigured)
	require.NotNil(t, loaded.ProxyID)
	require.EqualValues(t, 42, *loaded.ProxyID)
	require.Empty(t, loaded.ProxyURL)
	require.False(t, loaded.ForcePathStyle)
	require.False(t, loaded.MirrorRemoteURL)
	require.Equal(t, "public_url", loaded.URLStrategy)
	require.Equal(t, "https://cdn.example.com", loaded.PublicBaseURL)
}

func TestOpenAIChatImageObjectStorageService_UpdateConfigAllowsEmptyPrefix(t *testing.T) {
	repo := newMockSettingRepo()
	svc := newTestOpenAIChatImageObjectStorageService(repo, &openAIChatImageObjectStoreFactorySpy{})

	updated, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
		Enabled:         true,
		Bucket:          "chat-images",
		AccessKeyID:     "AKID",
		SecretAccessKey: "super-secret",
		Prefix:          "",
	})
	require.NoError(t, err)
	require.Empty(t, updated.Prefix)

	raw, err := repo.GetValue(context.Background(), SettingKeyOpenAIChatImageObjectStorageConfig)
	require.NoError(t, err)
	var stored OpenAIChatImageObjectStorageConfig
	require.NoError(t, json.Unmarshal([]byte(raw), &stored))
	require.Empty(t, stored.Prefix)

	loaded, err := svc.GetConfig(context.Background())
	require.NoError(t, err)
	require.Empty(t, loaded.Prefix)
}

func TestOpenAIChatImageObjectStorageService_MaterializeConfigRejectsInvalidPublicBaseURL(t *testing.T) {
	repo := newMockSettingRepo()
	svc := newTestOpenAIChatImageObjectStorageService(repo, &openAIChatImageObjectStoreFactorySpy{})

	_, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
		Enabled:         true,
		Bucket:          "chat-images",
		AccessKeyID:     "AKID",
		SecretAccessKey: "super-secret",
		URLStrategy:     "public_url",
		PublicBaseURL:   "ftp://cdn.example.com",
	})
	require.ErrorContains(t, err, "public_base_url")
}

func TestOpenAIChatImageObjectStorageService_UpdateConfigRejectsInvalidURLStrategy(t *testing.T) {
	repo := newMockSettingRepo()
	svc := newTestOpenAIChatImageObjectStorageService(repo, &openAIChatImageObjectStoreFactorySpy{})

	_, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
		Enabled:         true,
		Bucket:          "chat-images",
		AccessKeyID:     "AKID",
		SecretAccessKey: "super-secret",
		URLStrategy:     "signed_public_url",
	})
	require.ErrorContains(t, err, "url_strategy")
	raw, getErr := repo.GetValue(context.Background(), SettingKeyOpenAIChatImageObjectStorageConfig)
	require.NoError(t, getErr)
	require.Empty(t, raw)
}

func TestOpenAIChatImageObjectStorageService_MaterializeConfigRejectsPublicBaseURLQueryOrFragment(t *testing.T) {
	for _, rawURL := range []string{
		"https://cdn.example.com/base?token=1",
		"https://cdn.example.com/base#fragment",
	} {
		t.Run(rawURL, func(t *testing.T) {
			repo := newMockSettingRepo()
			svc := newTestOpenAIChatImageObjectStorageService(repo, &openAIChatImageObjectStoreFactorySpy{})

			_, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
				Enabled:         true,
				Bucket:          "chat-images",
				AccessKeyID:     "AKID",
				SecretAccessKey: "super-secret",
				URLStrategy:     "public_url",
				PublicBaseURL:   rawURL,
			})
			require.ErrorContains(t, err, "public_base_url")
		})
	}
}

func TestOpenAIChatImageObjectStorageService_UpdateConfigEmptySecretPreservesStoredValue(t *testing.T) {
	repo := newMockSettingRepo()
	svc := newTestOpenAIChatImageObjectStorageService(repo, &openAIChatImageObjectStoreFactorySpy{})

	_, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
		Bucket:          "chat-images",
		AccessKeyID:     "AKID",
		SecretAccessKey: "first-secret",
	})
	require.NoError(t, err)

	rawBefore, err := repo.GetValue(context.Background(), SettingKeyOpenAIChatImageObjectStorageConfig)
	require.NoError(t, err)
	var before OpenAIChatImageObjectStorageConfig
	require.NoError(t, json.Unmarshal([]byte(rawBefore), &before))

	updated, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
		Enabled:           true,
		Bucket:            "chat-images",
		AccessKeyID:       "AKID",
		Prefix:            "next-prefix",
		SecretAccessKey:   "",
		MirrorRemoteURL:   true,
		ForcePathStyle:    true,
		FallbackToDataURL: false,
	})
	require.NoError(t, err)
	require.Empty(t, updated.SecretAccessKey)
	require.True(t, updated.SecretAccessKeyConfigured)

	rawAfter, err := repo.GetValue(context.Background(), SettingKeyOpenAIChatImageObjectStorageConfig)
	require.NoError(t, err)
	var after OpenAIChatImageObjectStorageConfig
	require.NoError(t, json.Unmarshal([]byte(rawAfter), &after))
	require.Equal(t, before.SecretAccessKey, after.SecretAccessKey)

	loaded, err := svc.GetConfig(context.Background())
	require.NoError(t, err)
	require.True(t, loaded.SecretAccessKeyConfigured)
	require.Equal(t, "next-prefix", loaded.Prefix)
}

func TestOpenAIChatImageObjectStorageService_UpdateConfigProxyIDCompatibility(t *testing.T) {
	t.Run("omitted proxy id preserves stored value", func(t *testing.T) {
		repo := newMockSettingRepo()
		svc := newTestOpenAIChatImageObjectStorageService(repo, &openAIChatImageObjectStoreFactorySpy{})

		_, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
			Bucket:          "chat-images",
			AccessKeyID:     "AKID",
			SecretAccessKey: "first-secret",
			ProxyID:         int64PtrForOpenAIChatImageObjectStorageTest(7),
		})
		require.NoError(t, err)

		updated, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
			Enabled:         true,
			Bucket:          "chat-images",
			AccessKeyID:     "AKID",
			Prefix:          "next-prefix",
			SecretAccessKey: "",
		})
		require.NoError(t, err)
		require.NotNil(t, updated.ProxyID)
		require.EqualValues(t, 7, *updated.ProxyID)

		raw, err := repo.GetValue(context.Background(), SettingKeyOpenAIChatImageObjectStorageConfig)
		require.NoError(t, err)
		require.Contains(t, raw, `"proxy_id":7`)

		loaded, err := svc.GetConfig(context.Background())
		require.NoError(t, err)
		require.NotNil(t, loaded.ProxyID)
		require.EqualValues(t, 7, *loaded.ProxyID)
	})

	t.Run("explicit non-positive proxy id clears stored value", func(t *testing.T) {
		repo := newMockSettingRepo()
		svc := newTestOpenAIChatImageObjectStorageService(repo, &openAIChatImageObjectStoreFactorySpy{})

		_, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
			Bucket:          "chat-images",
			AccessKeyID:     "AKID",
			SecretAccessKey: "first-secret",
			ProxyID:         int64PtrForOpenAIChatImageObjectStorageTest(9),
		})
		require.NoError(t, err)

		updated, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
			Bucket:          "chat-images",
			AccessKeyID:     "AKID",
			ProxyID:         int64PtrForOpenAIChatImageObjectStorageTest(0),
			MirrorRemoteURL: true,
		})
		require.NoError(t, err)
		require.Nil(t, updated.ProxyID)

		raw, err := repo.GetValue(context.Background(), SettingKeyOpenAIChatImageObjectStorageConfig)
		require.NoError(t, err)
		require.NotContains(t, raw, "proxy_id")

		loaded, err := svc.GetConfig(context.Background())
		require.NoError(t, err)
		require.Nil(t, loaded.ProxyID)
	})

	for _, dirty := range []int64{0, -1} {
		t.Run(fmt.Sprintf("historical dirty proxy id %d reads as nil", dirty), func(t *testing.T) {
			repo := newMockSettingRepo()
			seedOpenAIChatImageObjectStorageConfig(t, repo, OpenAIChatImageObjectStorageConfig{
				Bucket:          "chat-images",
				AccessKeyID:     "AKID",
				SecretAccessKey: "ENC:legacy-secret",
				ProxyID:         int64PtrForOpenAIChatImageObjectStorageTest(dirty),
			})
			svc := newTestOpenAIChatImageObjectStorageService(repo, &openAIChatImageObjectStoreFactorySpy{})

			loaded, err := svc.GetConfig(context.Background())
			require.NoError(t, err)
			require.Nil(t, loaded.ProxyID)
		})
	}
}

func TestOpenAIChatImageObjectStorageService_ValidateConfigForUpdateHonorsRequiredFieldsAndStoredSecret(t *testing.T) {
	repo := newMockSettingRepo()
	svc := newTestOpenAIChatImageObjectStorageService(repo, &openAIChatImageObjectStoreFactorySpy{})

	err := svc.ValidateConfigForUpdate(context.Background(), OpenAIChatImageObjectStorageConfig{
		Enabled:       true,
		Bucket:        "chat-images",
		AccessKeyID:   "AKID",
		URLStrategy:   "presigned_url",
		PublicBaseURL: "",
	})
	require.ErrorContains(t, err, "secret_access_key")

	_, err = svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
		Bucket:          "chat-images",
		AccessKeyID:     "AKID",
		SecretAccessKey: "saved-secret",
	})
	require.NoError(t, err)

	err = svc.ValidateConfigForUpdate(context.Background(), OpenAIChatImageObjectStorageConfig{
		Enabled:       true,
		Bucket:        "chat-images",
		AccessKeyID:   "AKID",
		URLStrategy:   "presigned_url",
		PublicBaseURL: "",
	})
	require.NoError(t, err)
}

func TestOpenAIChatImageObjectStorageService_TestConnectionRejectsInvalidURLStrategy(t *testing.T) {
	repo := newMockSettingRepo()
	store := &openAIChatImageObjectStoreSpy{}
	factory := &openAIChatImageObjectStoreFactorySpy{store: store}
	svc := newTestOpenAIChatImageObjectStorageService(repo, factory)

	err := svc.TestConnection(context.Background(), OpenAIChatImageObjectStorageConfig{
		Bucket:          "request-bucket",
		AccessKeyID:     "REQUEST-AKID",
		SecretAccessKey: "request-secret",
		URLStrategy:     "signed_public_url",
	})
	require.ErrorContains(t, err, "url_strategy")
	require.Zero(t, store.headCalls)
	require.Zero(t, store.uploadCalls)
	require.Nil(t, factory.lastCfg)
}

func TestOpenAIChatImageObjectStorageService_TestConnectionUsesSavedSecretAndPerformsOperations(t *testing.T) {
	repo := newMockSettingRepo()
	store := &openAIChatImageObjectStoreSpy{}
	factory := &openAIChatImageObjectStoreFactorySpy{store: store}
	svc := newTestOpenAIChatImageObjectStorageService(repo, factory)

	_, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
		Bucket:          "stored-bucket",
		AccessKeyID:     "STORED-AKID",
		SecretAccessKey: "saved-secret",
	})
	require.NoError(t, err)

	err = svc.TestConnection(context.Background(), OpenAIChatImageObjectStorageConfig{
		Endpoint:       "https://override.example.com",
		Bucket:         "request-bucket",
		AccessKeyID:    "REQUEST-AKID",
		Prefix:         "chat-images",
		URLStrategy:    "presigned_url",
		ForcePathStyle: false,
	})
	require.NoError(t, err)

	require.NotNil(t, factory.lastCfg)
	require.Equal(t, "https://override.example.com", factory.lastCfg.Endpoint)
	require.Equal(t, "us-east-1", factory.lastCfg.Region)
	require.Equal(t, "request-bucket", factory.lastCfg.Bucket)
	require.Equal(t, "REQUEST-AKID", factory.lastCfg.AccessKeyID)
	require.Equal(t, "saved-secret", factory.lastCfg.SecretAccessKey)
	require.False(t, factory.lastCfg.ForcePathStyle)

	require.Equal(t, 1, store.headCalls)
	require.Equal(t, 1, store.uploadCalls)
	require.Equal(t, 1, store.presignCalls)
	require.Equal(t, 1, store.deleteCalls)
	require.Equal(t, store.uploadedKey, store.presignKey)
	require.Equal(t, store.uploadedKey, store.deletedKey)
	require.True(t, strings.HasPrefix(store.uploadedKey, "chat-images/_healthcheck/"))
	require.Equal(t, 24*time.Hour, store.presignExpiry)
	require.Contains(t, store.uploadedContentType, "text/plain")
	require.Contains(t, store.uploadedBody, "healthcheck")
}

func TestOpenAIChatImageObjectStorageService_TestConnectionUsesBucketRootWhenPrefixIsEmpty(t *testing.T) {
	repo := newMockSettingRepo()
	store := &openAIChatImageObjectStoreSpy{}
	factory := &openAIChatImageObjectStoreFactorySpy{store: store}
	svc := newTestOpenAIChatImageObjectStorageService(repo, factory)

	err := svc.TestConnection(context.Background(), OpenAIChatImageObjectStorageConfig{
		Bucket:          "request-bucket",
		AccessKeyID:     "REQUEST-AKID",
		SecretAccessKey: "request-secret",
		Prefix:          "",
		URLStrategy:     "presigned_url",
	})
	require.NoError(t, err)
	require.Equal(t, 1, store.uploadCalls)
	require.True(t, strings.HasPrefix(store.uploadedKey, "_healthcheck/"))
	require.NotContains(t, store.uploadedKey, "openai-images/")
	require.Equal(t, store.uploadedKey, store.presignKey)
	require.Equal(t, store.uploadedKey, store.deletedKey)
}

func TestOpenAIChatImageObjectStorageService_TestConnectionResolvesProxyID(t *testing.T) {
	t.Run("request omits proxy id and falls back to stored proxy", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		proxyRepo := &openAIChatImageProxyRepoStub{proxies: map[int64]*Proxy{
			11: {ID: 11, Protocol: "http", Host: "proxy.example.com", Port: 8080, Username: "demo", Password: "secret"},
		}}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		svc.SetProxyRepository(proxyRepo)

		_, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
			Bucket:          "stored-bucket",
			AccessKeyID:     "STORED-AKID",
			SecretAccessKey: "saved-secret",
			ProxyID:         int64PtrForOpenAIChatImageObjectStorageTest(11),
		})
		require.NoError(t, err)

		err = svc.TestConnection(context.Background(), OpenAIChatImageObjectStorageConfig{
			Bucket:      "request-bucket",
			AccessKeyID: "REQUEST-AKID",
			URLStrategy: "presigned_url",
			Prefix:      "chat-images",
		})
		require.NoError(t, err)
		require.Equal(t, []int64{11}, proxyRepo.getCalls)
		require.NotNil(t, factory.lastCfg)
		require.NotNil(t, factory.lastCfg.ProxyID)
		require.EqualValues(t, 11, *factory.lastCfg.ProxyID)
		require.Equal(t, "http://demo:secret@proxy.example.com:8080", factory.lastCfg.ProxyURL)
		require.Equal(t, "saved-secret", factory.lastCfg.SecretAccessKey)
	})

	t.Run("explicit zero disables stored proxy", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		proxyRepo := &openAIChatImageProxyRepoStub{proxies: map[int64]*Proxy{
			11: {ID: 11, Protocol: "http", Host: "proxy.example.com", Port: 8080},
		}}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		svc.SetProxyRepository(proxyRepo)

		_, err := svc.UpdateConfig(context.Background(), OpenAIChatImageObjectStorageConfig{
			Bucket:          "stored-bucket",
			AccessKeyID:     "STORED-AKID",
			SecretAccessKey: "saved-secret",
			ProxyID:         int64PtrForOpenAIChatImageObjectStorageTest(11),
		})
		require.NoError(t, err)

		err = svc.TestConnection(context.Background(), OpenAIChatImageObjectStorageConfig{
			Bucket:      "request-bucket",
			AccessKeyID: "REQUEST-AKID",
			ProxyID:     int64PtrForOpenAIChatImageObjectStorageTest(0),
		})
		require.NoError(t, err)
		require.Empty(t, proxyRepo.getCalls)
		require.NotNil(t, factory.lastCfg)
		require.Nil(t, factory.lastCfg.ProxyID)
		require.Empty(t, factory.lastCfg.ProxyURL)
	})
}

func TestOpenAIChatImageObjectStorageService_TestConnectionSkipsStoredConfigLookupWhenRequestIsComplete(t *testing.T) {
	t.Run("explicit cleared proxy ignores corrupt stored config", func(t *testing.T) {
		repo := newMockSettingRepo()
		repo.data[SettingKeyOpenAIChatImageObjectStorageConfig] = "{invalid-json"
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)

		err := svc.TestConnection(context.Background(), OpenAIChatImageObjectStorageConfig{
			Bucket:          "request-bucket",
			AccessKeyID:     "REQUEST-AKID",
			SecretAccessKey: "request-secret",
			ProxyID:         int64PtrForOpenAIChatImageObjectStorageTest(0),
			Prefix:          "chat-images",
			URLStrategy:     "presigned_url",
		})
		require.NoError(t, err)
		require.Zero(t, repo.getValueCalls)
		require.NotNil(t, factory.lastCfg)
		require.Nil(t, factory.lastCfg.ProxyID)
		require.Empty(t, factory.lastCfg.ProxyURL)
	})

	t.Run("explicit proxy ignores stored config read errors", func(t *testing.T) {
		repo := newMockSettingRepo()
		repo.getValueErr = fmt.Errorf("settings backend unavailable")
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		proxyRepo := &openAIChatImageProxyRepoStub{proxies: map[int64]*Proxy{
			23: {ID: 23, Protocol: "http", Host: "proxy.example.com", Port: 8080},
		}}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		svc.SetProxyRepository(proxyRepo)

		err := svc.TestConnection(context.Background(), OpenAIChatImageObjectStorageConfig{
			Bucket:          "request-bucket",
			AccessKeyID:     "REQUEST-AKID",
			SecretAccessKey: "request-secret",
			ProxyID:         int64PtrForOpenAIChatImageObjectStorageTest(23),
			Prefix:          "chat-images",
			URLStrategy:     "presigned_url",
		})
		require.NoError(t, err)
		require.Zero(t, repo.getValueCalls)
		require.Equal(t, []int64{23}, proxyRepo.getCalls)
		require.NotNil(t, factory.lastCfg)
		require.NotNil(t, factory.lastCfg.ProxyID)
		require.EqualValues(t, 23, *factory.lastCfg.ProxyID)
		require.Equal(t, "http://proxy.example.com:8080", factory.lastCfg.ProxyURL)
	})
}

func TestOpenAIChatImageObjectStorageService_TestConnectionDeletesHealthcheckObjectWhenPresignFails(t *testing.T) {
	repo := newMockSettingRepo()
	store := &openAIChatImageObjectStoreSpy{presignErr: fmt.Errorf("presign failed")}
	factory := &openAIChatImageObjectStoreFactorySpy{store: store}
	svc := newTestOpenAIChatImageObjectStorageService(repo, factory)

	err := svc.TestConnection(context.Background(), OpenAIChatImageObjectStorageConfig{
		Bucket:          "request-bucket",
		AccessKeyID:     "REQUEST-AKID",
		SecretAccessKey: "request-secret",
		Prefix:          "chat-images",
		URLStrategy:     "presigned_url",
	})
	require.EqualError(t, err, "presign failed")
	require.Equal(t, 1, store.uploadCalls)
	require.Equal(t, 1, store.presignCalls)
	require.Equal(t, 1, store.deleteCalls)
	require.Equal(t, store.uploadedKey, store.deletedKey)
}

func TestOpenAIChatImageObjectStorageService_TestConnectionReturnsDeleteErrorWhenNoEarlierError(t *testing.T) {
	repo := newMockSettingRepo()
	store := &openAIChatImageObjectStoreSpy{deleteErr: fmt.Errorf("delete failed")}
	factory := &openAIChatImageObjectStoreFactorySpy{store: store}
	svc := newTestOpenAIChatImageObjectStorageService(repo, factory)

	err := svc.TestConnection(context.Background(), OpenAIChatImageObjectStorageConfig{
		Bucket:          "request-bucket",
		AccessKeyID:     "REQUEST-AKID",
		SecretAccessKey: "request-secret",
		Prefix:          "chat-images",
	})
	require.EqualError(t, err, "delete failed")
	require.Equal(t, 1, store.uploadCalls)
	require.Equal(t, 1, store.deleteCalls)
}
