//go:build embed

package web

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

const (
	frontendGateEntryPath          = "/security-check"
	frontendSessionCookieName      = "sub2api_frontend_session"
	frontendSessionCookieVersion   = "v1"
	frontendSessionNonceSize       = 32
	frontendSessionCookieMaxAge    = 400 * 24 * time.Hour
	frontendSecurityFailedText     = "安全验证不通过"
	frontendSessionCookieDelimiter = "."
)

//go:embed frontend_security_check.html
var frontendSecurityCheckHTML []byte

type frontendGate struct {
	securityHTML []byte
	settings     FrontendAccessVerificationSettingsProvider
	captcha      CaptchaVerifier
	signingKey   []byte
}

func newFrontendGate(securityHTML []byte, optional ...any) *frontendGate {
	gate := &frontendGate{securityHTML: securityHTML}
	if len(optional) > 0 {
		gate.settings, _ = optional[0].(FrontendAccessVerificationSettingsProvider)
	}
	if len(optional) > 1 {
		gate.captcha, _ = optional[1].(CaptchaVerifier)
	}
	if len(optional) > 2 {
		if signingKey, ok := optional[2].(string); ok {
			gate.signingKey = []byte(strings.TrimSpace(signingKey))
		}
	}
	return gate
}

func shouldBypassEmbeddedFrontendRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	path := strings.TrimSpace(r.URL.Path)
	return isAdminBackendRequest(path, r.Method, r.Header.Get("Accept")) || shouldBypassEmbeddedFrontend(path)
}

func isAdminBackendRequest(path, method, accept string) bool {
	if path != "/admin" && !strings.HasPrefix(path, "/admin/") {
		return false
	}
	if !strings.EqualFold(method, http.MethodGet) && !strings.EqualFold(method, http.MethodHead) {
		return true
	}
	return accept != "" && !strings.Contains(strings.ToLower(accept), "text/html")
}

func (s *FrontendServer) redirectToFrontendSecurityCheckIfNeeded(c *gin.Context) bool {
	gateSettings := s.getFrontendAccessVerificationSettings(c.Request.Context())
	if !gateSettings.Enabled {
		return false
	}
	if cookieValue, ok := s.validFrontendSessionCookie(c); ok {
		s.writeFrontendSessionCookie(c, cookieValue)
		return false
	}
	returnTo := c.Request.URL.RequestURI()
	c.Redirect(http.StatusFound, frontendGateEntryPath+"?return_to="+url.QueryEscape(returnTo))
	c.Abort()
	return true
}

func (s *FrontendServer) handleFrontendSecurityCheck(c *gin.Context) {
	settings := s.getFrontendAccessVerificationSettings(c.Request.Context())
	if !settings.Enabled {
		c.String(http.StatusNotFound, "404 page not found")
		c.Abort()
		return
	}

	captchaConfig, captchaEnabled := selectFrontendCaptchaConfig(settings)
	if !captchaEnabled {
		captchaConfig = map[string]any{"provider": "fallback"}
	}

	switch c.Request.Method {
	case http.MethodGet:
		s.serveFrontendSecurityCheckPage(c, captchaConfig, "")
	case http.MethodPost:
		s.verifyFrontendSecurityCheck(c, captchaConfig, captchaEnabled)
	default:
		c.Header("Allow", "GET, POST")
		c.String(http.StatusMethodNotAllowed, "method not allowed")
		c.Abort()
	}
}

func (s *FrontendServer) serveFrontendSecurityCheckPage(c *gin.Context, captchaConfig map[string]any, errorMessage string) {
	configJSON, err := json.Marshal(captchaConfig)
	if err != nil {
		c.String(http.StatusInternalServerError, "Failed to render security check")
		c.Abort()
		return
	}
	returnTo, _ := json.Marshal(sanitizeFrontendReturnTo(c.Query("return_to")))
	securityError, _ := json.Marshal(strings.TrimSpace(errorMessage))
	html := bytes.ReplaceAll(s.gate.securityHTML, []byte("__FRONTEND_SECURITY_CAPTCHA_CONFIG_JSON__"), configJSON)
	html = bytes.ReplaceAll(html, []byte("__FRONTEND_SECURITY_RETURN_TO_JSON__"), returnTo)
	html = bytes.ReplaceAll(html, []byte("__FRONTEND_SECURITY_ERROR_JSON__"), securityError)
	html = replaceNoncePlaceholder(html, middleware.GetNonceFromContext(c))
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "text/html; charset=utf-8", html)
	c.Abort()
}

func (s *FrontendServer) verifyFrontendSecurityCheck(c *gin.Context, captchaConfig map[string]any, captchaEnabled bool) {
	if !captchaEnabled {
		if err := s.setFrontendSessionCookie(c); err != nil {
			c.String(http.StatusInternalServerError, "Failed to create security session")
			c.Abort()
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Redirect(http.StatusFound, sanitizeFrontendReturnTo(c.Query("return_to")))
		c.Abort()
		return
	}
	if s.gate == nil || s.gate.captcha == nil {
		s.serveFrontendSecurityCheckPage(c, captchaConfig, frontendSecurityFailedText)
		return
	}

	provider, _ := captchaConfig["provider"].(string)
	token := strings.TrimSpace(c.PostForm("captcha_token"))
	if token == "" {
		token = strings.TrimSpace(c.PostForm("turnstile_token"))
	}
	if token == "" {
		token = strings.TrimSpace(c.PostForm("geetest_token"))
	}
	tencentTicket := strings.TrimSpace(c.PostForm("tencent_captcha_ticket"))
	tencentRandstr := strings.TrimSpace(c.PostForm("tencent_captcha_randstr"))
	if provider == "aliyun" {
		token = strings.TrimSpace(c.PostForm("aliyun_captcha_verify_param"))
	}

	var err error
	if verifier, ok := s.gate.captcha.(CaptchaProofVerifier); ok {
		err = verifier.VerifyCaptchaProof(c.Request.Context(), token, tencentTicket, tencentRandstr, clientIPFromRequest(c))
	} else if provider == "turnstile" || provider == "geetest" {
		err = s.gate.captcha.VerifyCaptcha(c.Request.Context(), token, clientIPFromRequest(c))
	} else {
		err = http.ErrNotSupported
	}
	if err != nil {
		s.serveFrontendSecurityCheckPage(c, captchaConfig, frontendSecurityFailedText)
		return
	}
	if err := s.setFrontendSessionCookie(c); err != nil {
		c.String(http.StatusInternalServerError, "Failed to create security session")
		c.Abort()
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusFound, sanitizeFrontendReturnTo(c.Query("return_to")))
	c.Abort()
}

func (s *FrontendServer) setFrontendSessionCookie(c *gin.Context) error {
	cookieValue, err := s.generateFrontendSessionCookieValue()
	if err != nil {
		return err
	}
	s.writeFrontendSessionCookie(c, cookieValue)
	return nil
}

func (s *FrontendServer) generateFrontendSessionCookieValue() (string, error) {
	if s == nil || s.gate == nil || len(s.gate.signingKey) == 0 {
		return "", errors.New("frontend session signing key is missing")
	}

	rawNonce := make([]byte, frontendSessionNonceSize)
	if _, err := rand.Read(rawNonce); err != nil {
		return "", err
	}
	nonce := base64.RawURLEncoding.EncodeToString(rawNonce)
	payload := frontendSessionCookieVersion + frontendSessionCookieDelimiter + nonce
	signature := signFrontendSessionPayload(payload, s.gate.signingKey)
	return payload + frontendSessionCookieDelimiter + base64.RawURLEncoding.EncodeToString(signature), nil
}

func (s *FrontendServer) validFrontendSessionCookie(c *gin.Context) (string, bool) {
	if s == nil || s.gate == nil || len(s.gate.signingKey) == 0 || c == nil || c.Request == nil {
		return "", false
	}
	cookie, err := c.Request.Cookie(frontendSessionCookieName)
	if err != nil {
		return "", false
	}
	cookieValue := cookie.Value
	if cookieValue == "" || cookieValue != strings.TrimSpace(cookieValue) {
		return "", false
	}
	parts := strings.Split(cookieValue, frontendSessionCookieDelimiter)
	if len(parts) != 3 || parts[0] != frontendSessionCookieVersion {
		return "", false
	}

	rawNonce, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(rawNonce) != frontendSessionNonceSize || base64.RawURLEncoding.EncodeToString(rawNonce) != parts[1] {
		return "", false
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(signature) != sha256.Size || base64.RawURLEncoding.EncodeToString(signature) != parts[2] {
		return "", false
	}

	payload := parts[0] + frontendSessionCookieDelimiter + parts[1]
	expectedSignature := signFrontendSessionPayload(payload, s.gate.signingKey)
	if !hmac.Equal(signature, expectedSignature) {
		return "", false
	}
	return cookieValue, true
}

func signFrontendSessionPayload(payload string, signingKey []byte) []byte {
	mac := hmac.New(sha256.New, signingKey)
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func (s *FrontendServer) writeFrontendSessionCookie(c *gin.Context, value string) {
	expiresAt := time.Now().Add(frontendSessionCookieMaxAge)
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     frontendSessionCookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   int(frontendSessionCookieMaxAge.Seconds()),
		Expires:  expiresAt,
		HttpOnly: true,
		Secure:   isFrontendSecureRequest(c),
		SameSite: http.SameSiteLaxMode,
	})
}

func isFrontendSecureRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	if c.Request.TLS != nil {
		return true
	}
	return strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
}

func (s *FrontendServer) getFrontendAccessVerificationSettings(ctx context.Context) FrontendAccessVerificationSettings {
	if s == nil || s.gate == nil || s.gate.settings == nil {
		return FrontendAccessVerificationSettings{}
	}
	settings := FrontendAccessVerificationSettings{
		Enabled:            s.gate.settings.IsFrontendAccessVerificationEnabled(ctx),
		TurnstileEnabled:   s.gate.settings.IsTurnstileEnabled(ctx),
		TurnstileSiteKey:   s.gate.settings.GetTurnstileSiteKey(ctx),
		TurnstileSecretKey: s.gate.settings.GetTurnstileSecretKey(ctx),
		GeetestEnabled:     s.gate.settings.IsGeetestEnabled(ctx),
		GeetestCaptchaID:   s.gate.settings.GetGeetestCaptchaID(ctx),
		GeetestCaptchaKey:  s.gate.settings.GetGeetestCaptchaKey(ctx),
	}
	if provider, ok := s.gate.settings.(FrontendTencentCaptchaSettingsProvider); ok {
		settings.TencentCaptchaEnabled = provider.IsTencentCaptchaEnabled(ctx)
		settings.TencentCaptchaAppID = provider.GetTencentCaptchaAppID(ctx)
	}
	if provider, ok := s.gate.settings.(FrontendAliyunCaptchaSettingsProvider); ok {
		settings.AliyunCaptchaEnabled = provider.IsAliyunCaptchaEnabled(ctx)
		settings.AliyunCaptchaSceneID = provider.GetAliyunCaptchaSceneID(ctx)
		settings.AliyunCaptchaPrefix = provider.GetAliyunCaptchaPrefix(ctx)
		settings.AliyunCaptchaRegion = provider.GetAliyunCaptchaRegion(ctx)
	}
	return settings
}

func selectFrontendCaptchaConfig(settings FrontendAccessVerificationSettings) (map[string]any, bool) {
	enabledProviders := 0
	for _, enabled := range []bool{
		settings.TurnstileEnabled,
		settings.TencentCaptchaEnabled,
		settings.AliyunCaptchaEnabled,
		settings.GeetestEnabled,
	} {
		if enabled {
			enabledProviders++
		}
	}
	if enabledProviders == 0 {
		return nil, false
	}
	if enabledProviders > 1 {
		return map[string]any{"provider": "unavailable"}, true
	}

	if settings.GeetestEnabled {
		return map[string]any{
			"provider":   "geetest",
			"captcha_id": strings.TrimSpace(settings.GeetestCaptchaID),
		}, true
	}
	if settings.TencentCaptchaEnabled {
		return map[string]any{
			"provider": "tencent",
			"app_id":   strings.TrimSpace(settings.TencentCaptchaAppID),
		}, true
	}
	if settings.AliyunCaptchaEnabled {
		region := strings.TrimSpace(settings.AliyunCaptchaRegion)
		if region != "sgp" {
			region = "cn"
		}
		return map[string]any{
			"provider": "aliyun",
			"scene_id": strings.TrimSpace(settings.AliyunCaptchaSceneID),
			"prefix":   strings.TrimSpace(settings.AliyunCaptchaPrefix),
			"region":   region,
		}, true
	}
	return map[string]any{
		"provider": "turnstile",
		"site_key": strings.TrimSpace(settings.TurnstileSiteKey),
	}, true
}

func sanitizeFrontendReturnTo(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") {
		return "/"
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.IsAbs() || parsed.Host != "" {
		return "/"
	}
	return value
}

func clientIPFromRequest(c *gin.Context) string {
	if c == nil {
		return ""
	}
	return c.ClientIP()
}
