//go:build embed

package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testFrontendSessionSigningKey = "test-frontend-session-signing-key-32-bytes-long"

type mockFrontendGateProvider struct {
	settings any
	err      error

	frontendAccessVerificationEnabled bool
	turnstileEnabled                  bool
	turnstileSiteKey                  string
	turnstileSecretKey                string
	geetestEnabled                    bool
	geetestCaptchaID                  string
	geetestCaptchaKey                 string
}

func (m *mockFrontendGateProvider) GetPublicSettingsForInjection(ctx context.Context) (any, error) {
	return m.settings, m.err
}

func (m *mockFrontendGateProvider) IsFrontendAccessVerificationEnabled(ctx context.Context) bool {
	return m.frontendAccessVerificationEnabled
}

func (m *mockFrontendGateProvider) IsTurnstileEnabled(ctx context.Context) bool {
	return m.turnstileEnabled
}

func (m *mockFrontendGateProvider) GetTurnstileSiteKey(ctx context.Context) string {
	return m.turnstileSiteKey
}

func (m *mockFrontendGateProvider) GetTurnstileSecretKey(ctx context.Context) string {
	return m.turnstileSecretKey
}

func (m *mockFrontendGateProvider) IsGeetestEnabled(ctx context.Context) bool {
	return m.geetestEnabled
}

func (m *mockFrontendGateProvider) GetGeetestCaptchaID(ctx context.Context) string {
	return m.geetestCaptchaID
}

func (m *mockFrontendGateProvider) GetGeetestCaptchaKey(ctx context.Context) string {
	return m.geetestCaptchaKey
}

type mockCaptchaVerifier struct {
	err    error
	called int
	token  string
}

func (m *mockCaptchaVerifier) VerifyCaptcha(ctx context.Context, token string, remoteIP string) error {
	m.called++
	m.token = token
	return m.err
}

func TestFrontendGate_Middleware(t *testing.T) {
	t.Run("frontend_gate_disabled_allows_spa_without_session", func(t *testing.T) {
		provider := &mockFrontendGateProvider{settings: map[string]string{"test": "value"}}
		server, err := NewFrontendServer(provider, provider, nil, testFrontendSessionSigningKey)
		require.NoError(t, err)

		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Set(middleware.CSPNonceKey, "test-nonce")
			c.Next()
		})
		router.Use(server.Middleware())

		for _, path := range []string{"/", "/dashboard?tab=usage"} {
			t.Run(path, func(t *testing.T) {
				w := httptest.NewRecorder()
				router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
				assert.Equal(t, http.StatusOK, w.Code)
				assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
			})
		}
	})

	t.Run("frontend_gate_disabled_security_check_returns_404", func(t *testing.T) {
		provider := &mockFrontendGateProvider{settings: map[string]string{"test": "value"}}
		server, err := NewFrontendServer(provider, provider, nil, testFrontendSessionSigningKey)
		require.NoError(t, err)

		router := gin.New()
		router.Use(server.Middleware())

		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/security-check", nil))

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("frontend_gate_enabled_redirects_to_security_check_when_captcha_available", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
			turnstileEnabled:                  true,
			turnstileSiteKey:                  "site-key",
			turnstileSecretKey:                "secret-key",
		}
		server, err := NewFrontendServer(provider, provider, &mockCaptchaVerifier{}, testFrontendSessionSigningKey)
		require.NoError(t, err)

		router := gin.New()
		router.Use(server.Middleware())

		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/dashboard?tab=usage", nil))

		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "/security-check?return_to=%2Fdashboard%3Ftab%3Dusage", w.Header().Get("Location"))
	})

	t.Run("frontend_gate_enabled_redirects_to_fallback_security_check_when_no_captcha_available", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
			turnstileEnabled:                  true,
			turnstileSiteKey:                  "site-key",
		}
		server, err := NewFrontendServer(provider, provider, &mockCaptchaVerifier{}, testFrontendSessionSigningKey)
		require.NoError(t, err)

		router := gin.New()
		router.Use(server.Middleware())

		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/dashboard", nil))

		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "/security-check?return_to=%2Fdashboard", w.Header().Get("Location"))
	})

	t.Run("security_check_returns_embedded_html_when_gate_and_captcha_available", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
			geetestEnabled:                    true,
			geetestCaptchaID:                  "captcha-id",
			geetestCaptchaKey:                 "captcha-key",
		}
		server, err := NewFrontendServer(provider, provider, &mockCaptchaVerifier{}, testFrontendSessionSigningKey)
		require.NoError(t, err)

		router := gin.New()
		router.Use(server.Middleware())

		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/security-check?return_to=/dashboard", nil))

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
		body := w.Body.String()
		assert.Contains(t, body, "frontend-security-check")
		// Keep the grid track tied to the panel rather than captcha/button intrinsic widths.
		assert.Contains(t, body, "form { width: 100%; min-width: 0; display: grid; grid-template-columns: minmax(0, 1fr); gap: 14px; }")
		assert.Contains(t, body, "captcha-id")
		assert.Contains(t, body, "window.__FRONTEND_SECURITY_CAPTCHA_CONFIG__ = {")
		assert.Contains(t, body, `window.__FRONTEND_SECURITY_RETURN_TO__ = "/dashboard";`)
		assert.NotContains(t, body, ".captcha-shell { width: 100%; min-height: 44px; display: flex; align-items: center; justify-content: center; overflow: hidden;")
		assert.NotContains(t, body, "window.{")
	})

	t.Run("security_check_form_disables_submit_after_first_submission", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
		}
		server, err := NewFrontendServer(provider, provider, nil, testFrontendSessionSigningKey)
		require.NoError(t, err)

		router := gin.New()
		router.Use(server.Middleware())

		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/security-check?return_to=/dashboard", nil))

		assert.Equal(t, http.StatusOK, w.Code)
		body := w.Body.String()
		assert.Contains(t, body, "var isSubmitting = false;")
		assert.Contains(t, body, "if (isSubmitting) {")
		assert.Contains(t, body, "event.preventDefault();")
		assert.Contains(t, body, "isSubmitting = true;")
		assert.Contains(t, body, "submitButton.disabled = true;")
		assert.Contains(t, body, "submitButton.textContent = '验证中...';")

		scriptBetween := func(name, start, end string) string {
			t.Helper()
			startIndex := strings.Index(body, start)
			require.NotEqual(t, -1, startIndex, "missing %s start marker", name)
			segment := body[startIndex:]
			endIndex := strings.Index(segment, end)
			require.NotEqual(t, -1, endIndex, "missing %s end marker", name)
			return segment[:endIndex]
		}

		submitAfterProofBlock := scriptBetween("submitAfterProof", "function submitAfterProof() {", "function clearProof() {")
		assert.Contains(t, submitAfterProofBlock, "if (isSubmitting || !hasProof() || submitButton.disabled) return;")
		assert.Contains(t, submitAfterProofBlock, "form.requestSubmit(submitButton);")

		assert.Contains(t, scriptBetween("Turnstile callback", "callback: function (token) {", "'expired-callback':"), "submitAfterProof();")
		assert.Contains(t, scriptBetween("Tencent success", "if (ticket && randstr", "setTencentProof('', '');"), "submitAfterProof();")
		assert.Contains(t, scriptBetween("Aliyun callback", "captchaVerifyCallback: function (captchaVerifyParam) {", "onBizResultCallback:"), "submitAfterProof();")
		assert.Contains(t, scriptBetween("GeeTest success", "captchaObj.onSuccess(function (payload) {", "captchaObj.onError(function () {"), "submitAfterProof();")

		fallbackBlock := scriptBetween("fallback initialization", "if (config.provider === 'fallback') {", "} else if (config.provider === 'geetest'")
		assert.Contains(t, fallbackBlock, "setToken('fallback');")
		assert.NotContains(t, fallbackBlock, "submitAfterProof();")
	})

	t.Run("security_check_serves_fallback_button_when_captcha_unavailable", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
		}
		server, err := NewFrontendServer(provider, provider, nil, testFrontendSessionSigningKey)
		require.NoError(t, err)

		router := gin.New()
		router.Use(server.Middleware())

		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/security-check?return_to=/dashboard", nil))

		assert.Equal(t, http.StatusOK, w.Code)
		body := w.Body.String()
		assert.Contains(t, body, `"provider":"fallback"`)
		assert.Contains(t, body, "完成验证")
	})

	t.Run("security_check_fallback_submit_sets_cookie_and_redirects", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
		}
		server, err := NewFrontendServer(provider, provider, nil, testFrontendSessionSigningKey)
		require.NoError(t, err)

		router := gin.New()
		router.Use(server.Middleware())

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/security-check?return_to=/dashboard", nil)
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "/dashboard", w.Header().Get("Location"))
		require.NotEmpty(t, w.Result().Cookies())
		assert.Equal(t, frontendSessionCookieName, w.Result().Cookies()[0].Name)
	})

	t.Run("security_check_failed_verification_redisplays_retry_page", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
			turnstileEnabled:                  true,
			turnstileSiteKey:                  "site-key",
			turnstileSecretKey:                "secret-key",
		}
		verifier := &mockCaptchaVerifier{err: errors.New("captcha failed")}
		server, err := NewFrontendServer(provider, provider, verifier, testFrontendSessionSigningKey)
		require.NoError(t, err)

		router := gin.New()
		router.Use(server.Middleware())

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/security-check?return_to=/dashboard", strings.NewReader(`captcha_token=bad-token`))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
		assert.Contains(t, w.Body.String(), "frontend-security-check")
		assert.Contains(t, w.Body.String(), frontendSecurityFailedText)
		assert.Empty(t, w.Result().Cookies())
		assert.Equal(t, "bad-token", verifier.token)
	})

	t.Run("security_check_success_sets_cookie_and_redirects_to_safe_return_to", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
			turnstileEnabled:                  true,
			turnstileSiteKey:                  "site-key",
			turnstileSecretKey:                "secret-key",
		}
		verifier := &mockCaptchaVerifier{}
		server, err := NewFrontendServer(provider, provider, verifier, testFrontendSessionSigningKey)
		require.NoError(t, err)

		router := gin.New()
		router.Use(server.Middleware())

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/security-check?return_to=/dashboard?tab=usage", strings.NewReader(`captcha_token=ok-token`))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "/dashboard?tab=usage", w.Header().Get("Location"))
		require.NotEmpty(t, w.Result().Cookies())
		cookie := w.Result().Cookies()[0]
		assert.Equal(t, frontendSessionCookieName, cookie.Name)
		assert.True(t, cookie.HttpOnly)
		assert.False(t, cookie.Secure)
		assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
		assert.Equal(t, "/", cookie.Path)
		assert.Equal(t, int(frontendSessionCookieMaxAge.Seconds()), cookie.MaxAge)
		assert.WithinDuration(t, time.Now().Add(frontendSessionCookieMaxAge), cookie.Expires, 5*time.Second)
		cookieParts := strings.Split(cookie.Value, frontendSessionCookieDelimiter)
		require.Len(t, cookieParts, 3)
		assert.Equal(t, frontendSessionCookieVersion, cookieParts[0])
		assert.Equal(t, "ok-token", verifier.token)
	})

	t.Run("security_check_success_falls_back_for_unsafe_return_to", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
			turnstileEnabled:                  true,
			turnstileSiteKey:                  "site-key",
			turnstileSecretKey:                "secret-key",
		}
		server, err := NewFrontendServer(provider, provider, &mockCaptchaVerifier{}, testFrontendSessionSigningKey)
		require.NoError(t, err)

		router := gin.New()
		router.Use(server.Middleware())

		unsafeReturnToValues := []string{"//evil.test/path", "https://evil.test/path", "http://evil.test/path"}
		for _, value := range unsafeReturnToValues {
			t.Run(value, func(t *testing.T) {
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/security-check?return_to="+value, strings.NewReader(`captcha_token=ok-token`))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				router.ServeHTTP(w, req)

				assert.Equal(t, http.StatusFound, w.Code)
				assert.Equal(t, "/", w.Header().Get("Location"))
			})
		}
	})

	t.Run("serves_index_and_refreshes_signed_cookie_for_spa_routes", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
			turnstileEnabled:                  true,
			turnstileSiteKey:                  "site-key",
			turnstileSecretKey:                "secret-key",
		}

		verifier := &mockCaptchaVerifier{}
		server, err := NewFrontendServer(provider, provider, verifier, testFrontendSessionSigningKey)
		require.NoError(t, err)
		cookieValue, err := server.generateFrontendSessionCookieValue()
		require.NoError(t, err)
		sessionCookie := &http.Cookie{Name: frontendSessionCookieName, Value: cookieValue, Path: "/"}

		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Set(middleware.CSPNonceKey, "test-nonce")
			c.Next()
		})
		router.Use(server.Middleware())

		for _, path := range []string{"/", "/dashboard", "/users/123", "/settings/profile"} {
			t.Run(path, func(t *testing.T) {
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.AddCookie(sessionCookie)
				router.ServeHTTP(w, req)

				assert.Equal(t, http.StatusOK, w.Code)
				assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
				cookies := w.Result().Cookies()
				require.Len(t, cookies, 1)
				assert.Equal(t, cookieValue, cookies[0].Value)
				assert.Equal(t, int(frontendSessionCookieMaxAge.Seconds()), cookies[0].MaxAge)
				assert.WithinDuration(t, time.Now().Add(frontendSessionCookieMaxAge), cookies[0].Expires, 5*time.Second)
			})
		}
		assert.Zero(t, verifier.called)
	})

	t.Run("security_check_sets_secure_cookie_for_https", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
		}
		server, err := NewFrontendServer(provider, provider, nil, testFrontendSessionSigningKey)
		require.NoError(t, err)

		router := gin.New()
		router.Use(server.Middleware())

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/security-check", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusFound, w.Code)
		cookies := w.Result().Cookies()
		require.Len(t, cookies, 1)
		assert.True(t, cookies[0].Secure)
	})

	t.Run("tampered_or_malformed_cookie_is_rejected", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
		}
		server, err := NewFrontendServer(provider, provider, nil, testFrontendSessionSigningKey)
		require.NoError(t, err)
		validValue, err := server.generateFrontendSessionCookieValue()
		require.NoError(t, err)

		parts := strings.Split(validValue, frontendSessionCookieDelimiter)
		require.Len(t, parts, 3)
		tamperedSignature := "A" + parts[2][1:]
		if parts[2][0] == 'A' {
			tamperedSignature = "B" + parts[2][1:]
		}
		invalidValues := []string{
			frontendSessionCookieVersion + frontendSessionCookieDelimiter + parts[1] + frontendSessionCookieDelimiter + tamperedSignature,
			"v2." + parts[1] + frontendSessionCookieDelimiter + parts[2],
			frontendSessionCookieVersion + ".short." + parts[2],
			frontendSessionCookieVersion + frontendSessionCookieDelimiter + parts[1] + ".short",
		}

		router := gin.New()
		router.Use(server.Middleware())
		for _, cookieValue := range invalidValues {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
			req.AddCookie(&http.Cookie{Name: frontendSessionCookieName, Value: cookieValue})
			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusFound, w.Code)
			assert.Equal(t, "/security-check?return_to=%2Fdashboard", w.Header().Get("Location"))
			assert.Empty(t, w.Result().Cookies())
		}
	})

	t.Run("same_signing_key_accepts_cookie_across_frontend_server_instances", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
		}
		firstServer, err := NewFrontendServer(provider, provider, nil, testFrontendSessionSigningKey)
		require.NoError(t, err)
		cookieValue, err := firstServer.generateFrontendSessionCookieValue()
		require.NoError(t, err)

		secondServer, err := NewFrontendServer(provider, provider, nil, testFrontendSessionSigningKey)
		require.NoError(t, err)
		router := gin.New()
		router.Use(secondServer.Middleware())

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
		req.AddCookie(&http.Cookie{Name: frontendSessionCookieName, Value: cookieValue})
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		cookies := w.Result().Cookies()
		require.Len(t, cookies, 1)
		assert.Equal(t, cookieValue, cookies[0].Value)
	})

	t.Run("different_signing_key_rejects_cookie", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
		}
		firstServer, err := NewFrontendServer(provider, provider, nil, testFrontendSessionSigningKey)
		require.NoError(t, err)
		cookieValue, err := firstServer.generateFrontendSessionCookieValue()
		require.NoError(t, err)

		secondServer, err := NewFrontendServer(provider, provider, nil, "different-frontend-session-signing-key-32-bytes")
		require.NoError(t, err)
		router := gin.New()
		router.Use(secondServer.Middleware())

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
		req.AddCookie(&http.Cookie{Name: frontendSessionCookieName, Value: cookieValue})
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusFound, w.Code)
		assert.Empty(t, w.Result().Cookies())
	})

	t.Run("missing_signing_key_neither_issues_nor_accepts_cookie", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
		}
		keyedServer, err := NewFrontendServer(provider, provider, nil, testFrontendSessionSigningKey)
		require.NoError(t, err)
		cookieValue, err := keyedServer.generateFrontendSessionCookieValue()
		require.NoError(t, err)

		serverWithoutKey, err := NewFrontendServer(provider, provider, nil)
		require.NoError(t, err)
		router := gin.New()
		router.Use(serverWithoutKey.Middleware())

		acceptRecorder := httptest.NewRecorder()
		acceptRequest := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
		acceptRequest.AddCookie(&http.Cookie{Name: frontendSessionCookieName, Value: cookieValue})
		router.ServeHTTP(acceptRecorder, acceptRequest)
		assert.Equal(t, http.StatusFound, acceptRecorder.Code)
		assert.Empty(t, acceptRecorder.Result().Cookies())

		issueRecorder := httptest.NewRecorder()
		router.ServeHTTP(issueRecorder, httptest.NewRequest(http.MethodPost, "/security-check", nil))
		assert.Equal(t, http.StatusInternalServerError, issueRecorder.Code)
		assert.Empty(t, issueRecorder.Result().Cookies())
	})

	t.Run("admin_accounts_bypasses_frontend_gate", func(t *testing.T) {
		provider := &mockFrontendGateProvider{
			settings:                          map[string]string{"test": "value"},
			frontendAccessVerificationEnabled: true,
			turnstileEnabled:                  true,
			turnstileSiteKey:                  "site-key",
			turnstileSecretKey:                "secret-key",
		}
		server, err := NewFrontendServer(provider, provider, &mockCaptchaVerifier{}, testFrontendSessionSigningKey)
		require.NoError(t, err)

		router := gin.New()
		router.Use(server.Middleware())
		nextCalled := false
		router.POST("/admin/accounts", func(c *gin.Context) {
			nextCalled = true
			c.String(http.StatusCreated, "created")
		})

		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/admin/accounts", strings.NewReader(`{}`)))

		assert.True(t, nextCalled)
		assert.Equal(t, http.StatusCreated, w.Code)
	})
}
