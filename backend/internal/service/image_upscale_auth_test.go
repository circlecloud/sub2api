//go:build unit

package service

import (
	"context"
	"encoding/json"
	"image"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestImageUpscaleAuthenticationCandidateAndPersistence(t *testing.T) {
	var calls atomic.Int32
	tokens := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/candidate/v1/auth/verify", r.URL.Path)
		require.Equal(t, "no-cache, no-store", r.Header.Get("Cache-Control"))
		require.Equal(t, "no-cache", r.Header.Get("Pragma"))
		tokens <- r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"valid":true,"detail":"ignored"}`))
	}))
	defer server.Close()
	svc, repo := newUpscaleFixture(t, "http://old.invalid")
	for _, tc := range []struct {
		key, expected string
		timeout       int
	}{
		{"", "test-only-key", 10}, {"new-test-key", "new-test-key", 1200}, {"", "new-test-key", 390},
	} {
		out, err := svc.Update(context.Background(), ImageUpscaleSettings{ServiceURL: server.URL + "/candidate/", APIKey: tc.key, TimeoutSeconds: tc.timeout, EnabledGroupIDs: []int64{7, 7}})
		require.NoError(t, err)
		require.Equal(t, "Bearer "+tc.expected, <-tokens)
		require.Empty(t, out.APIKey)
		require.True(t, out.APIKeyConfigured)
		require.Equal(t, tc.timeout, out.TimeoutSeconds)
		require.Equal(t, []int64{7}, out.EnabledGroupIDs)
		var persisted ImageUpscaleSettings
		require.NoError(t, json.Unmarshal([]byte(repo.values[settingKeyImageUpscale]), &persisted))
		require.Equal(t, "enc:"+tc.expected, persisted.APIKey)
		require.Equal(t, server.URL+"/candidate", persisted.ServiceURL)
	}
	require.EqualValues(t, 3, calls.Load(), "every save verifies without cached authentication")
}

func TestImageUpscaleAuthenticationFailuresAreAtomic(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       int
		body, reason string
	}{
		{"unauthorized", 401, `secret-url-token`, "IMAGE_UPSCALE_AUTH_FAILED"},
		{"forbidden", 403, `secret-url-token`, "IMAGE_UPSCALE_AUTH_FAILED"},
		{"missing", 404, `secret-url-token`, "IMAGE_UPSCALE_AUTH_UNAVAILABLE"},
		{"method", 405, `secret-url-token`, "IMAGE_UPSCALE_AUTH_UNAVAILABLE"},
		{"server", 503, `secret-url-token`, "IMAGE_UPSCALE_AUTH_STATUS"},
		{"created", 201, `{"valid":true}`, "IMAGE_UPSCALE_AUTH_STATUS"},
		{"false", 200, `{"valid":false}`, "IMAGE_UPSCALE_AUTH_FAILED"},
		{"absent", 200, `{}`, "IMAGE_UPSCALE_AUTH_FAILED"},
		{"null", 200, `null`, "IMAGE_UPSCALE_AUTH_FAILED"},
		{"case", 200, `{"Valid":true}`, "IMAGE_UPSCALE_AUTH_FAILED"},
		{"string", 200, `{"valid":"true"}`, "IMAGE_UPSCALE_AUTH_RESPONSE"},
		{"malformed", 200, `{"valid":true`, "IMAGE_UPSCALE_AUTH_RESPONSE"},
		{"trailing", 200, `{"valid":true}{}`, "IMAGE_UPSCALE_AUTH_RESPONSE"},
		{"oversize", 200, `{"valid":true,"padding":"` + strings.Repeat("a", 64<<10) + `"}`, "IMAGE_UPSCALE_AUTH_RESPONSE"},
		{"redirect", 307, `{"valid":true}`, "IMAGE_UPSCALE_AUTH_STATUS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			var redirected atomic.Int32
			destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1) }))
			defer destination.Close()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				require.Equal(t, "/v1/auth/verify", r.URL.Path)
				w.Header().Set("Location", destination.URL)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			svc, repo := newUpscaleFixture(t, "http://old.invalid")
			before := repo.values[settingKeyImageUpscale]
			for _, key := range []string{"candidate-secret", ""} {
				_, err := svc.Update(context.Background(), ImageUpscaleSettings{ServiceURL: server.URL, APIKey: key, TimeoutSeconds: 1200})
				require.Error(t, err)
				require.Equal(t, tc.reason, infraerrors.Reason(err))
				require.NotContains(t, err.Error(), "secret-url-token")
				require.NotContains(t, err.Error(), "candidate-secret")
				require.NotContains(t, err.Error(), server.URL)
				require.Equal(t, before, repo.values[settingKeyImageUpscale])
			}
			require.EqualValues(t, 2, calls.Load())
			require.Zero(t, redirected.Load())
		})
	}
}

func TestImageUpscaleAuthenticationTimeoutAndNetwork(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	svc, repo := newUpscaleFixture(t, "http://old.invalid")
	before := repo.values[settingKeyImageUpscale]
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := svc.Update(ctx, ImageUpscaleSettings{ServiceURL: server.URL, APIKey: "candidate-secret", TimeoutSeconds: 1200})
	require.Equal(t, "IMAGE_UPSCALE_AUTH_TIMEOUT", infraerrors.Reason(err))
	require.Equal(t, before, repo.values[settingKeyImageUpscale])
	server.Close()
	_, err = svc.Update(context.Background(), ImageUpscaleSettings{ServiceURL: server.URL, APIKey: "candidate-secret", TimeoutSeconds: 1200})
	require.Equal(t, "IMAGE_UPSCALE_AUTH_NETWORK", infraerrors.Reason(err))
	require.Equal(t, before, repo.values[settingKeyImageUpscale])
}

func TestImageUpscaleLegacyTimeoutCompatibility(t *testing.T) {
	output := upscaleWebP(t, 8, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/readyz":
			_, _ = w.Write([]byte(`{"ready":true}`))
		case "/v1/upscale":
			w.Header().Set("Content-Type", "image/webp")
			_, _ = w.Write(output)
		default:
			t.Errorf("unexpected authentication or other request: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	svc, repo := newUpscaleFixture(t, server.URL)
	for _, seconds := range []int{1, 9, 10, 390, 1200} {
		raw, err := json.Marshal(ImageUpscaleSettings{ServiceURL: server.URL, APIKey: "enc:test-only-key", TimeoutSeconds: seconds})
		require.NoError(t, err)
		repo.values[settingKeyImageUpscale] = string(raw)
		loaded, err := svc.load(context.Background())
		require.NoError(t, err)
		require.Equal(t, max(10, seconds), loaded.TimeoutSeconds)
		got, err := svc.Get(context.Background())
		require.NoError(t, err)
		require.Equal(t, max(10, seconds), got.TimeoutSeconds)
		for _, check := range []string{"healthz", "readyz"} {
			_, err = svc.Health(context.Background(), check)
			require.NoError(t, err)
		}
		_, err = svc.Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 4, 4)), 8, 8)
		require.NoError(t, err)
		require.Equal(t, string(raw), repo.values[settingKeyImageUpscale], "read normalization must not rewrite storage")
	}
	for _, seconds := range []int{-1, 0, 1201} {
		raw, err := json.Marshal(ImageUpscaleSettings{ServiceURL: server.URL, APIKey: "enc:test-only-key", TimeoutSeconds: seconds})
		require.NoError(t, err)
		repo.values[settingKeyImageUpscale] = string(raw)
		_, err = svc.credentials(context.Background())
		require.Equal(t, "IMAGE_UPSCALE_INVALID_TIMEOUT", infraerrors.Reason(err))
	}
}

func TestImageUpscaleAuthenticationTLSAndSlowBody(t *testing.T) {
	t.Run("TLS", func(t *testing.T) {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("untrusted TLS server must not receive credentials")
		}))
		defer server.Close()
		svc, repo := newUpscaleFixture(t, "http://old.invalid")
		before := repo.values[settingKeyImageUpscale]
		_, err := svc.Update(context.Background(), ImageUpscaleSettings{ServiceURL: server.URL, APIKey: "candidate-secret", TimeoutSeconds: 1200})
		require.Equal(t, "IMAGE_UPSCALE_AUTH_NETWORK", infraerrors.Reason(err))
		require.Equal(t, before, repo.values[settingKeyImageUpscale])
	})
	t.Run("slow body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"valid":`))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}))
		defer server.Close()
		svc, repo := newUpscaleFixture(t, "http://old.invalid")
		before := repo.values[settingKeyImageUpscale]
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		_, err := svc.Update(ctx, ImageUpscaleSettings{ServiceURL: server.URL, APIKey: "candidate-secret", TimeoutSeconds: 1200})
		require.Equal(t, "IMAGE_UPSCALE_AUTH_TIMEOUT", infraerrors.Reason(err))
		require.Equal(t, before, repo.values[settingKeyImageUpscale])
	})
}

func TestImageUpscaleAuthenticationInitialAndTimeoutBounds(t *testing.T) {
	repo := newStubSettingRepo()
	svc := NewImageUpscaleService(repo, nil, reversibleEncryptor{}, &config.Config{Totp: config.TotpConfig{EncryptionKeyConfigured: true}})
	got, err := svc.Get(context.Background())
	require.NoError(t, err)
	require.Equal(t, 390, got.TimeoutSeconds)
	_, err = svc.Update(context.Background(), *got)
	require.NoError(t, err)
	before := repo.values[settingKeyImageUpscale]
	for _, seconds := range []int{9, 1201} {
		_, err = svc.Update(context.Background(), ImageUpscaleSettings{ServiceURL: "http://unused.invalid", APIKey: "test", TimeoutSeconds: seconds})
		require.Equal(t, "IMAGE_UPSCALE_INVALID_TIMEOUT", infraerrors.Reason(err))
		require.Equal(t, before, repo.values[settingKeyImageUpscale])
	}
	_, err = svc.Update(context.Background(), ImageUpscaleSettings{ServiceURL: "http://unused.invalid", TimeoutSeconds: 390})
	require.Equal(t, "IMAGE_UPSCALE_AUTH_REQUIRED", infraerrors.Reason(err))
	require.Equal(t, before, repo.values[settingKeyImageUpscale])
}
