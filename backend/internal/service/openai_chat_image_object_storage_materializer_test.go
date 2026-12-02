//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOpenAIChatImageObjectStorageService_MaterializeChatImages(t *testing.T) {
	t.Run("skips when config is disabled", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)

		result := &OpenAIImageResult{Images: []OpenAIImageArtifact{{
			B64JSON:      "aGVsbG8=",
			OutputFormat: "png",
		}}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{Model: "gpt-image-2"}, result)
		require.NoError(t, err)
		require.Empty(t, result.Images[0].PublicURL)
		require.Zero(t, store.uploadCalls)
		require.Nil(t, factory.lastCfg)
	})

	t.Run("uploads bare base64 artifact and builds public url", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
			Enabled:              true,
			Bucket:               "chat-images",
			AccessKeyID:          "AKID",
			SecretAccessKey:      "SECRET",
			Prefix:               "chat-images",
			URLStrategy:          "public_url",
			PublicBaseURL:        "https://cdn.example.com/root/",
			UploadTimeoutSeconds: 5,
		})

		result := &OpenAIImageResult{RequestID: "req_materialize", Images: []OpenAIImageArtifact{{
			B64JSON:      "aGVsbG8=",
			OutputFormat: "webp",
		}}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{OutputFormat: "webp"}, result)
		require.NoError(t, err)
		require.Equal(t, "hello", store.uploadedBody)
		require.Equal(t, "image/webp", store.uploadedContentType)
		require.Regexp(t, regexp.MustCompile(`^chat-images/\d{4}/\d{2}/\d{2}/req_materialize/0\.webp$`), store.uploadedKey)
		require.Equal(t, "https://cdn.example.com/root/"+store.uploadedKey, result.Images[0].PublicURL)
		require.Zero(t, store.presignCalls)
	})

	t.Run("uploads to bucket root when prefix is empty", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
			Enabled:              true,
			Bucket:               "chat-images",
			AccessKeyID:          "AKID",
			SecretAccessKey:      "SECRET",
			Prefix:               "",
			URLStrategy:          "public_url",
			PublicBaseURL:        "https://cdn.example.com",
			UploadTimeoutSeconds: 5,
		})

		result := &OpenAIImageResult{RequestID: "req_root", Images: []OpenAIImageArtifact{{
			B64JSON:      "aGVsbG8=",
			OutputFormat: "png",
		}}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{OutputFormat: "png"}, result)
		require.NoError(t, err)
		require.Regexp(t, regexp.MustCompile(`^\d{4}/\d{2}/\d{2}/req_root/0\.png$`), store.uploadedKey)
		require.NotContains(t, store.uploadedKey, "openai-images/")
		require.Equal(t, "https://cdn.example.com/"+store.uploadedKey, result.Images[0].PublicURL)
	})

	t.Run("builds public url from external origin using endpoint path style", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
			Enabled:              true,
			Bucket:               "chat-images",
			AccessKeyID:          "AKID",
			SecretAccessKey:      "SECRET",
			Prefix:               "openai-images",
			ForcePathStyle:       true,
			URLStrategy:          "public_url",
			PublicBaseURL:        "https://oss.c5mc.cn",
			UploadTimeoutSeconds: 5,
		})

		result := &OpenAIImageResult{RequestID: "req_public_origin", Images: []OpenAIImageArtifact{{
			B64JSON:      "aGVsbG8=",
			OutputFormat: "png",
		}}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{OutputFormat: "png"}, result)
		require.NoError(t, err)
		require.Regexp(t, regexp.MustCompile(`^openai-images/\d{4}/\d{2}/\d{2}/req_public_origin/0\.png$`), store.uploadedKey)
		require.Equal(t, "https://oss.c5mc.cn/chat-images/"+store.uploadedKey, result.Images[0].PublicURL)
	})

	t.Run("resolves stored proxy id before creating object store", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		proxyRepo := &openAIChatImageProxyRepoStub{proxies: map[int64]*Proxy{
			17: {ID: 17, Protocol: "socks5", Host: "127.0.0.1", Port: 1080},
		}}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		svc.SetProxyRepository(proxyRepo)
		saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
			Enabled:         true,
			Bucket:          "chat-images",
			AccessKeyID:     "AKID",
			SecretAccessKey: "SECRET",
			ProxyID:         int64PtrForOpenAIChatImageObjectStorageTest(17),
			Prefix:          "chat-images",
			URLStrategy:     "public_url",
			PublicBaseURL:   "https://cdn.example.com",
		})

		result := &OpenAIImageResult{RequestID: "req_proxy", Images: []OpenAIImageArtifact{{
			B64JSON:      "aGVsbG8=",
			OutputFormat: "png",
		}}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{OutputFormat: "png"}, result)
		require.NoError(t, err)
		require.Equal(t, []int64{17}, proxyRepo.getCalls)
		require.NotNil(t, factory.lastCfg)
		require.NotNil(t, factory.lastCfg.ProxyID)
		require.EqualValues(t, 17, *factory.lastCfg.ProxyID)
		require.Equal(t, "socks5://127.0.0.1:1080", factory.lastCfg.ProxyURL)
		require.Equal(t, "https://cdn.example.com/"+store.uploadedKey, result.Images[0].PublicURL)
	})

	t.Run("uploads data url artifact and writes public url", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
			Enabled:         true,
			Bucket:          "chat-images",
			AccessKeyID:     "AKID",
			SecretAccessKey: "SECRET",
			Prefix:          "chat-images",
			URLStrategy:     "public_url",
			PublicBaseURL:   "https://cdn.example.com",
		})

		result := &OpenAIImageResult{RequestID: "req_data_url", Images: []OpenAIImageArtifact{{
			URL: "data:image/jpeg;base64,ZGF0YQ==",
		}}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{}, result)
		require.NoError(t, err)
		require.Equal(t, "data", store.uploadedBody)
		require.Equal(t, "image/jpeg", store.uploadedContentType)
		require.Regexp(t, regexp.MustCompile(`^chat-images/\d{4}/\d{2}/\d{2}/req_data_url/0\.jpg$`), store.uploadedKey)
		require.Equal(t, "https://cdn.example.com/"+store.uploadedKey, result.Images[0].PublicURL)
	})

	t.Run("uploads gif artifact and keeps gif extension", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
			Enabled:         true,
			Bucket:          "chat-images",
			AccessKeyID:     "AKID",
			SecretAccessKey: "SECRET",
			Prefix:          "chat-images",
			URLStrategy:     "public_url",
			PublicBaseURL:   "https://cdn.example.com",
		})

		result := &OpenAIImageResult{RequestID: "req_gif", Images: []OpenAIImageArtifact{{
			URL: "data:image/gif;base64,R0lGODlhAQABAIAAAAUEBA==",
		}}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{}, result)
		require.NoError(t, err)
		require.Equal(t, "image/gif", store.uploadedContentType)
		require.Regexp(t, regexp.MustCompile(`^chat-images/\d{4}/\d{2}/\d{2}/req_gif/0\.gif$`), store.uploadedKey)
	})

	t.Run("remote url with mirror disabled reuses remote url", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
			Enabled:           true,
			MirrorRemoteURL:   false,
			FallbackToDataURL: true,
		})

		result := &OpenAIImageResult{Images: []OpenAIImageArtifact{{
			URL: "https://files.example.com/generated.png",
		}}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{}, result)
		require.NoError(t, err)
		require.Equal(t, "https://files.example.com/generated.png", result.Images[0].PublicURL)
		require.Zero(t, store.uploadCalls)
		require.Nil(t, factory.lastCfg)
	})

	t.Run("remote url with mirror enabled downloads uploads and writes public url", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
			Enabled:              true,
			Bucket:               "chat-images",
			AccessKeyID:          "AKID",
			SecretAccessKey:      "SECRET",
			Prefix:               "chat-images",
			URLStrategy:          "public_url",
			PublicBaseURL:        "https://cdn.example.com",
			MirrorRemoteURL:      true,
			UploadTimeoutSeconds: 5,
		})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("pngdata"))
		}))
		defer server.Close()
		withTestOpenAIChatImageRemoteURLTargetValidator(t, func(context.Context, *url.URL) error {
			return nil
		})
		withTestOpenAIChatImageRemoteHTTPClientFactory(t, func(time.Duration) *http.Client {
			client := server.Client()
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			return client
		})

		result := &OpenAIImageResult{RequestID: "req_remote_mirror", Images: []OpenAIImageArtifact{{
			URL: server.URL + "/generated.png",
		}}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{}, result)
		require.NoError(t, err)
		require.Equal(t, 1, store.uploadCalls)
		require.Equal(t, "pngdata", store.uploadedBody)
		require.Equal(t, "image/png", store.uploadedContentType)
		require.Regexp(t, regexp.MustCompile(`^chat-images/\d{4}/\d{2}/\d{2}/req_remote_mirror/0\.png$`), store.uploadedKey)
		require.Equal(t, "https://cdn.example.com/"+store.uploadedKey, result.Images[0].PublicURL)
	})

	t.Run("presigned url strategy uses object store presign", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
			Enabled:              true,
			Bucket:               "chat-images",
			AccessKeyID:          "AKID",
			SecretAccessKey:      "SECRET",
			Prefix:               "chat-images",
			URLStrategy:          "presigned_url",
			PresignTTLSeconds:    321,
			UploadTimeoutSeconds: 5,
		})

		result := &OpenAIImageResult{RequestID: "req_presign", Images: []OpenAIImageArtifact{{
			B64JSON:      "aGVsbG8=",
			OutputFormat: "png",
		}}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{OutputFormat: "png"}, result)
		require.NoError(t, err)
		require.Equal(t, 1, store.uploadCalls)
		require.Equal(t, 1, store.presignCalls)
		require.Equal(t, store.uploadedKey, store.presignKey)
		require.Equal(t, 321*time.Second, store.presignExpiry)
		require.Equal(t, "https://example.com/"+store.uploadedKey, result.Images[0].PublicURL)
	})

	t.Run("presign failure deletes uploaded object and falls back when enabled", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{presignErr: fmt.Errorf("presign failed")}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
			Enabled:           true,
			Bucket:            "chat-images",
			AccessKeyID:       "AKID",
			SecretAccessKey:   "SECRET",
			Prefix:            "chat-images",
			URLStrategy:       "presigned_url",
			FallbackToDataURL: true,
		})

		result := &OpenAIImageResult{RequestID: "req_presign_cleanup", Images: []OpenAIImageArtifact{{
			B64JSON:      "aGVsbG8=",
			OutputFormat: "png",
		}}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{OutputFormat: "png"}, result)
		require.NoError(t, err)
		require.Equal(t, 1, store.uploadCalls)
		require.Equal(t, 1, store.presignCalls)
		require.Equal(t, 1, store.deleteCalls)
		require.Equal(t, store.uploadedKey, store.deletedKey)
		require.Empty(t, result.Images[0].PublicURL)
	})

	t.Run("invalid public base url does not upload", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		seedOpenAIChatImageObjectStorageConfig(t, repo, OpenAIChatImageObjectStorageConfig{
			Enabled:         true,
			Bucket:          "chat-images",
			AccessKeyID:     "AKID",
			SecretAccessKey: "ENC:SECRET",
			Prefix:          "chat-images",
			URLStrategy:     "public_url",
			PublicBaseURL:   "ftp://cdn.example.com",
		})

		result := &OpenAIImageResult{Images: []OpenAIImageArtifact{{
			B64JSON:      "aGVsbG8=",
			OutputFormat: "png",
		}}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{OutputFormat: "png"}, result)
		require.ErrorContains(t, err, "public_base_url")
		require.Zero(t, store.uploadCalls)
	})

	t.Run("upload failure honors fallback mode", func(t *testing.T) {
		t.Run("fallback true keeps original data url behavior", func(t *testing.T) {
			repo := newMockSettingRepo()
			store := &openAIChatImageObjectStoreSpy{uploadErr: fmt.Errorf("upload failed")}
			factory := &openAIChatImageObjectStoreFactorySpy{store: store}
			svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
			saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
				Enabled:           true,
				Bucket:            "chat-images",
				AccessKeyID:       "AKID",
				SecretAccessKey:   "SECRET",
				URLStrategy:       "public_url",
				PublicBaseURL:     "https://cdn.example.com",
				FallbackToDataURL: true,
			})

			result := &OpenAIImageResult{Images: []OpenAIImageArtifact{{
				B64JSON:      "aGVsbG8=",
				OutputFormat: "png",
			}}}
			err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{OutputFormat: "png"}, result)
			require.NoError(t, err)
			require.Empty(t, result.Images[0].PublicURL)
			require.Equal(t, 1, store.uploadCalls)
		})

		t.Run("fallback false returns error", func(t *testing.T) {
			repo := newMockSettingRepo()
			store := &openAIChatImageObjectStoreSpy{uploadErr: fmt.Errorf("upload failed")}
			factory := &openAIChatImageObjectStoreFactorySpy{store: store}
			svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
			saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
				Enabled:         true,
				Bucket:          "chat-images",
				AccessKeyID:     "AKID",
				SecretAccessKey: "SECRET",
				URLStrategy:     "public_url",
				PublicBaseURL:   "https://cdn.example.com",
			})

			result := &OpenAIImageResult{Images: []OpenAIImageArtifact{{
				B64JSON:      "aGVsbG8=",
				OutputFormat: "png",
			}}}
			err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{OutputFormat: "png"}, result)
			require.ErrorContains(t, err, "upload failed")
			require.Empty(t, result.Images[0].PublicURL)
		})
	})

	t.Run("upload cancellation honors fallback mode", func(t *testing.T) {
		testOpenAIChatImageObjectStorageUploadTermination(t, false)
	})

	t.Run("rolls back earlier uploads when a later image fails", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		store.uploadFn = func(_ context.Context, _ string, _ io.Reader, _ string) (int64, error) {
			if store.uploadCalls >= 2 {
				return 0, fmt.Errorf("upload failed")
			}
			return int64(len(store.uploadedBody)), nil
		}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
			Enabled:         true,
			Bucket:          "chat-images",
			AccessKeyID:     "AKID",
			SecretAccessKey: "SECRET",
			Prefix:          "chat-images",
			URLStrategy:     "public_url",
			PublicBaseURL:   "https://cdn.example.com/base",
		})

		result := &OpenAIImageResult{RequestID: "req_rollback", Images: []OpenAIImageArtifact{
			{B64JSON: "aGVsbG8=", OutputFormat: "png"},
			{B64JSON: "d29ybGQ=", OutputFormat: "png"},
		}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{OutputFormat: "png"}, result)
		require.ErrorContains(t, err, "upload failed")
		require.Len(t, store.uploadedKeys, 2)
		require.Equal(t, []string{store.uploadedKeys[0]}, store.deletedKeys)
		require.Empty(t, result.Images[0].PublicURL)
		require.Empty(t, result.Images[1].PublicURL)
	})

	t.Run("returns error when max bytes is exceeded", func(t *testing.T) {
		repo := newMockSettingRepo()
		store := &openAIChatImageObjectStoreSpy{}
		factory := &openAIChatImageObjectStoreFactorySpy{store: store}
		svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
		saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
			Enabled:         true,
			Bucket:          "chat-images",
			AccessKeyID:     "AKID",
			SecretAccessKey: "SECRET",
			URLStrategy:     "public_url",
			PublicBaseURL:   "https://cdn.example.com",
			MaxBytes:        4,
		})

		result := &OpenAIImageResult{Images: []OpenAIImageArtifact{{
			B64JSON:      "aGVsbG8=",
			OutputFormat: "png",
		}}}
		err := svc.MaterializeChatImages(context.Background(), &OpenAIImageTask{OutputFormat: "png"}, result)
		require.ErrorContains(t, err, "max_bytes")
		require.Zero(t, store.uploadCalls)
	})
}

func testOpenAIChatImageObjectStorageUploadTermination(t *testing.T, timeout bool) {
	t.Helper()
	for _, fallback := range []bool{false, true} {
		name := "fallback false returns cancellation error"
		if timeout {
			name = "fallback false returns timeout error"
		}
		if fallback {
			name = "fallback true keeps original data url behavior"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var uploadContext context.Context
			store := &openAIChatImageObjectStoreSpy{uploadFn: func(uploadCtx context.Context, _ string, _ io.Reader, _ string) (int64, error) {
				uploadContext = uploadCtx
				if !timeout {
					cancel()
				}
				<-uploadCtx.Done()
				return 0, uploadCtx.Err()
			}}
			repo := newMockSettingRepo()
			factory := &openAIChatImageObjectStoreFactorySpy{store: store}
			svc := newTestOpenAIChatImageObjectStorageService(repo, factory)
			saveTestOpenAIChatImageObjectStorageConfig(t, svc, OpenAIChatImageObjectStorageConfig{
				Enabled:              true,
				Bucket:               "chat-images",
				AccessKeyID:          "AKID",
				SecretAccessKey:      "SECRET",
				URLStrategy:          "public_url",
				PublicBaseURL:        "https://cdn.example.com",
				UploadTimeoutSeconds: 1,
				FallbackToDataURL:    fallback,
			})
			result := &OpenAIImageResult{Images: []OpenAIImageArtifact{{B64JSON: "aGVsbG8=", OutputFormat: "png"}}}
			err := svc.MaterializeChatImages(ctx, &OpenAIImageTask{OutputFormat: "png"}, result)
			wantErr := context.Canceled
			if timeout {
				wantErr = context.DeadlineExceeded
				require.NoError(t, ctx.Err())
			} else {
				require.ErrorIs(t, ctx.Err(), context.Canceled)
			}
			require.NotNil(t, uploadContext)
			require.ErrorIs(t, uploadContext.Err(), wantErr)
			if fallback {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, wantErr)
				if timeout {
					require.ErrorContains(t, err, "context deadline exceeded")
				}
			}
			require.Equal(t, 1, store.uploadCalls)
			require.Empty(t, result.Images[0].PublicURL)
			require.Equal(t, "aGVsbG8=", result.Images[0].B64JSON)
		})
	}
}

func TestOpenAIChatImageObjectStorageMaterializeRejectsUnsafeRemoteHosts(t *testing.T) {
	for _, rawURL := range []string{
		"http://127.0.0.1/image.png",
		"http://localhost/image.png",
	} {
		t.Run(rawURL, func(t *testing.T) {
			_, _, err := downloadOpenAIChatImageRemoteURL(context.Background(), rawURL, 1024)
			require.Error(t, err)
			require.ErrorContains(t, err, "disallowed")
		})
	}
}

func TestOpenAIChatImageObjectStorageMaterializeRejectsRedirectChainsBeyondLimit(t *testing.T) {
	withTestOpenAIChatImageRemoteURLTargetValidator(t, func(ctx context.Context, target *url.URL) error {
		if target.Host == "public.example" {
			return nil
		}
		return validateOpenAIChatImageRemoteURLTarget(ctx, target)
	})
	withTestOpenAIChatImageRemoteHTTPClientFactory(t, func(time.Duration) *http.Client {
		return &http.Client{
			Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				location := req.URL.String() + "/next"
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{location}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    req,
				}, nil
			}),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	})

	_, _, err := downloadOpenAIChatImageRemoteURL(context.Background(), "https://public.example/root", 1024)
	require.ErrorContains(t, err, "too many redirects")
}

func TestOpenAIChatImageObjectStorageMaterializeRejectsRedirectsToPrivateTargets(t *testing.T) {
	withTestOpenAIChatImageRemoteURLTargetValidator(t, func(ctx context.Context, target *url.URL) error {
		if target.Host == "public.example" {
			return nil
		}
		return validateOpenAIChatImageRemoteURLTarget(ctx, target)
	})
	withTestOpenAIChatImageRemoteHTTPClientFactory(t, func(time.Duration) *http.Client {
		return &http.Client{
			Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() == "https://public.example/start" {
					return &http.Response{
						StatusCode: http.StatusFound,
						Header:     http.Header{"Location": []string{"http://127.0.0.1/private.png"}},
						Body:       io.NopCloser(strings.NewReader("")),
						Request:    req,
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"image/png"}},
					Body:       io.NopCloser(strings.NewReader("pngdata")),
					Request:    req,
				}, nil
			}),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	})

	_, _, err := downloadOpenAIChatImageRemoteURL(context.Background(), "https://public.example/start", 1024)
	require.ErrorContains(t, err, "disallowed")
}

func TestOpenAIChatImageObjectStorageMaterializeBlocksCGNATDialTargets(t *testing.T) {
	_, err := openAIChatImageSafeDialContext(context.Background(), "tcp", "100.64.0.1:443")
	require.Error(t, err)
	require.ErrorContains(t, err, "blocked by SSRF policy")
}

func TestOpenAIChatImageObjectStorageMaterializeNormalizesDotOnlyKeySegment(t *testing.T) {
	segment := normalizeOpenAIChatImageObjectStorageKeySegment("..")
	require.NotEmpty(t, segment)
	require.NotEqual(t, ".", segment)
	require.NotEqual(t, "..", segment)
}

func saveTestOpenAIChatImageObjectStorageConfig(t *testing.T, svc *OpenAIChatImageObjectStorageService, cfg OpenAIChatImageObjectStorageConfig) {
	t.Helper()
	_, err := svc.UpdateConfig(context.Background(), cfg)
	require.NoError(t, err)
}

func seedOpenAIChatImageObjectStorageConfig(t *testing.T, repo *mockSettingRepo, cfg OpenAIChatImageObjectStorageConfig) {
	t.Helper()
	data, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, repo.Set(context.Background(), SettingKeyOpenAIChatImageObjectStorageConfig, string(data)))
}

type roundTripperFunc func(req *http.Request) (*http.Response, error)

func (fn roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func withTestOpenAIChatImageRemoteURLTargetValidator(t *testing.T, validator func(context.Context, *url.URL) error) {
	t.Helper()
	previous := openAIChatImageRemoteURLTargetValidator
	openAIChatImageRemoteURLTargetValidator = validator
	t.Cleanup(func() {
		openAIChatImageRemoteURLTargetValidator = previous
	})
}

func withTestOpenAIChatImageRemoteHTTPClientFactory(t *testing.T, factory func(time.Duration) *http.Client) {
	t.Helper()
	previous := openAIChatImageRemoteHTTPClientFactory
	openAIChatImageRemoteHTTPClientFactory = factory
	t.Cleanup(func() {
		openAIChatImageRemoteHTTPClientFactory = previous
	})
}
