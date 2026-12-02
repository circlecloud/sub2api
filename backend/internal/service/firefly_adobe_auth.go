package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/google/uuid"
	"golang.org/x/net/publicsuffix"
	"golang.org/x/sync/singleflight"
)

const (
	FireFlyAuthModeAdobe       = "adobe"
	FireFlyAuthModeAnonymous   = "anonymous"
	fireFlyAdobeIMSURL         = "https://adobeid-na1.services.adobe.com/ims/check/v6/token?jslVersion=v2-v0.54.0-3-g58cfcb7"
	fireFlyAdobeScope          = "AdobeID,firefly_api,openid,pps.read,pps.write,additional_info.projectedProductContext,additional_info.ownerOrg,uds_read,uds_write,ab.manage,read_organizations,additional_info.roles,account_cluster.read,creative_production,tk_platform,tk_platform_sync,profile"
	fireFlyAdobeAuthTimeout    = 15 * time.Second
	fireFlyAdobeRefreshTimeout = 20 * time.Second
	fireFlyAdobeLockTTL        = 30 * time.Second
	fireFlyAdobeSafetyWindow   = 120 * time.Second
)

var (
	ErrFireFlyAdobeInvalidCookie = infraerrors.BadRequest("FIREFLY_COOKIE_INVALID", "invalid IMS Cookie header")
	ErrFireFlyAdobeReauth        = infraerrors.New(http.StatusUnauthorized, "FIREFLY_ADOBE_REAUTH_REQUIRED", "Adobe login must be renewed")
	ErrFireFlyAdobeTemporary     = infraerrors.New(http.StatusServiceUnavailable, "FIREFLY_ADOBE_TEMPORARY", "Adobe authentication temporarily unavailable")
	ErrFireFlyAdobeContract      = infraerrors.New(http.StatusBadGateway, "FIREFLY_ADOBE_CONTRACT", "invalid Adobe authentication response")
	ErrFireFlyAdobeConfiguration = infraerrors.New(http.StatusServiceUnavailable, "FIREFLY_ADOBE_CONFIGURATION", "Adobe authentication is not configured")
	ErrFireFlyAdobeConflict      = infraerrors.New(http.StatusConflict, "FIREFLY_ADOBE_CONFLICT", "account changed; reload and retry")
)

func (a *Account) IsFireFlyAdobe() bool {
	return a != nil && a.Platform == PlatformOpenAI && a.Type == AccountTypeFireFly && a.GetCredential("auth_mode") == FireFlyAuthModeAdobe
}

// NormalizeFireFlyCookie accepts one request Cookie header, never an HTTP message.
func NormalizeFireFlyCookie(raw string) (string, error) {
	if len(raw) > 32<<10 || strings.ContainsAny(raw, "\r\n") {
		return "", ErrFireFlyAdobeInvalidCookie
	}
	raw = strings.TrimSpace(raw)
	if len(raw) >= 7 && strings.EqualFold(raw[:7], "cookie:") {
		raw = strings.TrimSpace(raw[7:])
	}
	if raw == "" {
		return "", ErrFireFlyAdobeInvalidCookie
	}
	seen := make(map[string]bool)
	pairs := make([]string, 0)
	for _, part := range strings.Split(raw, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || name == "" || seen[name] {
			return "", ErrFireFlyAdobeInvalidCookie
		}
		c := &http.Cookie{Name: name, Value: value}
		if c.Valid() != nil {
			return "", ErrFireFlyAdobeInvalidCookie
		}
		seen[name] = true
		pairs = append(pairs, name+"="+value)
	}
	return strings.Join(pairs, "; "), nil
}

// FireFlyAdobeIdentity contains secrets and is internal only; never serialize it in a DTO.
type FireFlyAdobeIdentity struct {
	AccountID   int64
	AccessToken string
	UserID      string
	ExpiresAt   time.Time
}

type FireFlyAdobeCredentialRepository interface {
	UpdateFireFlyCredentialsIfUnchanged(context.Context, int64, map[string]any, *int64, map[string]any) (bool, error)
}

type FireFlyAdobeAccountUpdateRepository interface {
	UpdateFireFlyAccountIfUnchanged(context.Context, *Account, *Account, *[]int64) (bool, error)
}

type FireFlyAdobeAuthService struct {
	accounts   AccountRepository
	resolver   *ProxyResolver
	locks      LeaderLockCache
	invalidate func(int64)
	flights    singleflight.Group
	now        func() time.Time
	exchange   func(context.Context, string, *Proxy) (map[string]any, error)
	newSession func(string, fireFlyBrowserExecutorConfig, http.CookieJar) (fireFlyBrowserSession, error)
}

func NewFireFlyAdobeAuthService(accounts AccountRepository, resolver *ProxyResolver, locks LeaderLockCache) *FireFlyAdobeAuthService {
	s := &FireFlyAdobeAuthService{accounts: accounts, resolver: resolver, locks: locks, now: time.Now}
	s.newSession = newFireFlyBrowserSession
	s.exchange = s.exchangeCookie
	return s
}

// ValidateCookie performs all network work outside account persistence transactions.
func (s *FireFlyAdobeAuthService) ValidateCookie(ctx context.Context, cookie string, proxy *Proxy) (map[string]any, error) {
	normalized, err := NormalizeFireFlyCookie(cookie)
	if err != nil {
		return nil, err
	}
	if s == nil || s.exchange == nil {
		return nil, ErrFireFlyAdobeConfiguration
	}
	ctx, cancel := context.WithTimeout(ctx, fireFlyAdobeAuthTimeout)
	defer cancel()
	return s.exchange(ctx, normalized, proxy)
}

func (s *FireFlyAdobeAuthService) exchangeCookie(ctx context.Context, cookie string, proxy *Proxy) (map[string]any, error) {
	proxyURL, err := ResolveAccountProxyURL(ctx, s.resolver, &Account{Proxy: proxy}, fireFlyAdobeIMSURL)
	if err != nil {
		return nil, ErrFireFlyAdobeConfiguration
	}
	jar, _ := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	endpoint, _ := url.Parse(fireFlyAdobeIMSURL)
	seed := &http.Request{Header: http.Header{"Cookie": []string{cookie}}}
	seeds := seed.Cookies()
	for _, c := range seeds {
		c.Path = "/"
		c.Secure = true
	}
	jar.SetCookies(endpoint, seeds)
	session, err := s.newSession(proxyURL, fireFlyBrowserExecutorConfig{timeout: fireFlyAdobeAuthTimeout, userAgent: resolveFireFlyClientSettings(nil).UserAgent, initialURLs: []string{fireFlyAdobeIMSURL}}, jar)
	if err != nil {
		return nil, ErrFireFlyAdobeConfiguration
	}
	defer session.CloseIdleConnections()
	client := session.HTTPClient()
	// An IMS redirect must not forward the session to any other endpoint.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	form := url.Values{"client_id": {"clio-playground-web"}, "scope": {fireFlyAdobeScope}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fireFlyAdobeIMSURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, ErrFireFlyAdobeConfiguration
	}
	setFireFlyIMSBrowserFormHeaders(req.Header, "same-site", nil)
	req.Header.Set("Origin", "https://firefly.adobe.com")
	req.Header.Set("Referer", "https://firefly.adobe.com/")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrFireFlyAdobeTemporary
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 {
		return nil, ErrFireFlyAdobeReauth
	}
	if resp.StatusCode == 403 || resp.StatusCode == 429 || resp.StatusCode >= 500 {
		return nil, ErrFireFlyAdobeTemporary
	}
	if resp.StatusCode != 200 {
		return nil, ErrFireFlyAdobeContract
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10+1))
	if err != nil || len(body) > 256<<10 {
		return nil, ErrFireFlyAdobeContract
	}
	var payload struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return nil, ErrFireFlyAdobeContract
	}
	if payload.Error == "invalid_credentials" {
		return nil, ErrFireFlyAdobeReauth
	}
	identity, err := fireFlyAdobeTokenIdentity(payload.AccessToken, s.now())
	if err != nil {
		return nil, err
	}
	cookies := jar.Cookies(endpoint)
	rotated := make([]string, 0, len(cookies))
	seen := make(map[string]bool)
	for _, c := range cookies {
		if seen[c.Name] {
			continue
		}
		seen[c.Name] = true
		rotated = append(rotated, c.Name+"="+c.Value)
	}
	normalized, err := NormalizeFireFlyCookie(strings.Join(rotated, "; "))
	if err != nil {
		return nil, ErrFireFlyAdobeReauth
	}
	return map[string]any{"auth_mode": FireFlyAuthModeAdobe, "cookie_header": normalized, "access_token": identity.AccessToken, "adobe_user_id": identity.UserID, "expires_at": strconv.FormatInt(identity.ExpiresAt.Unix(), 10), "auth_status": "valid", "auth_checked_at": s.now().UTC().Format(time.RFC3339)}, nil
}

func fireFlyAdobeTokenIdentity(token string, now time.Time) (*FireFlyAdobeIdentity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, ErrFireFlyAdobeContract
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrFireFlyAdobeContract
	}
	var claims map[string]json.RawMessage
	if json.Unmarshal(data, &claims) != nil {
		return nil, ErrFireFlyAdobeContract
	}
	var expiry int64
	if json.Unmarshal(claims["exp"], &expiry) != nil || expiry <= now.Add(fireFlyAdobeSafetyWindow).Unix() {
		return nil, ErrFireFlyAdobeContract
	}
	userID := ""
	for _, key := range []string{"user_id", "aa_id", "sub"} {
		var value string
		_ = json.Unmarshal(claims[key], &value)
		if strings.Contains(strings.ToLower(value), "@guestid") {
			return nil, ErrFireFlyAdobeReauth
		}
		if userID == "" {
			userID = strings.TrimSpace(value)
		}
	}
	if userID == "" {
		return nil, ErrFireFlyAdobeContract
	}
	return &FireFlyAdobeIdentity{AccessToken: token, UserID: userID, ExpiresAt: time.Unix(expiry, 0)}, nil
}

func (s *FireFlyAdobeAuthService) storedIdentity(a *Account) (*FireFlyAdobeIdentity, error) {
	if !a.IsFireFlyAdobe() {
		return nil, ErrFireFlyAdobeConfiguration
	}
	if a.GetCredential("auth_status") == "needs_reauth" {
		return nil, ErrFireFlyAdobeReauth
	}
	exp, err := strconv.ParseInt(a.GetCredential("expires_at"), 10, 64)
	if err != nil || exp <= s.now().Add(fireFlyAdobeSafetyWindow).Unix() || a.GetCredential("access_token") == "" || a.GetCredential("adobe_user_id") == "" {
		return nil, ErrFireFlyAdobeContract
	}
	return &FireFlyAdobeIdentity{AccountID: a.ID, AccessToken: a.GetCredential("access_token"), UserID: a.GetCredential("adobe_user_id"), ExpiresAt: time.Unix(exp, 0)}, nil
}

// EnsureIdentity detaches shared refresh lifetime from each caller's cancellation.
func (s *FireFlyAdobeAuthService) EnsureIdentity(ctx context.Context, id int64, force bool) (*FireFlyAdobeIdentity, error) {
	if s == nil || s.accounts == nil || id <= 0 {
		return nil, ErrFireFlyAdobeConfiguration
	}
	a, err := s.accounts.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !a.IsFireFlyAdobe() {
		return nil, ErrFireFlyAdobeConfiguration
	}
	if !force {
		if identity, e := s.storedIdentity(a); e == nil {
			return identity, nil
		}
	}
	result := s.flights.DoChan(strconv.FormatInt(id, 10), func() (any, error) {
		refreshCtx, cancel := context.WithTimeout(context.Background(), fireFlyAdobeRefreshTimeout)
		defer cancel()
		return s.refresh(refreshCtx, id, force)
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return nil, r.Err
		}
		identity := *(r.Val.(*FireFlyAdobeIdentity))
		return &identity, nil
	}
}

func (s *FireFlyAdobeAuthService) refresh(ctx context.Context, id int64, force bool) (*FireFlyAdobeIdentity, error) {
	repo, ok := s.accounts.(FireFlyAdobeCredentialRepository)
	if !ok {
		return nil, ErrFireFlyAdobeConfiguration
	}
	a, err := s.accounts.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !a.IsFireFlyAdobe() {
		return nil, ErrFireFlyAdobeConfiguration
	}
	if !force {
		if identity, e := s.storedIdentity(a); e == nil {
			return identity, nil
		}
	}
	key := "firefly:adobe:refresh:" + strconv.FormatInt(id, 10)
	if s.locks != nil {
		owner := uuid.NewString()
		acquired, lockErr := s.locks.TryAcquireLeaderLock(ctx, key, owner, fireFlyAdobeLockTTL)
		if lockErr != nil {
			slog.Warn("firefly_adobe_refresh_lock_unavailable", "account_id", id)
		}
		if lockErr == nil && !acquired {
			ticker := time.NewTicker(time.Duration(150+rand.IntN(100)) * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return nil, ErrFireFlyAdobeTemporary
				case <-ticker.C:
					current, e := s.accounts.GetByID(ctx, id)
					if e != nil {
						return nil, e
					}
					if !reflect.DeepEqual(current.Credentials, a.Credentials) || !sameFireFlyProxy(current.ProxyID, a.ProxyID) {
						return s.storedIdentity(current)
					}
				}
			}
		}
		if acquired {
			defer func() {
				releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = s.locks.ReleaseLeaderLock(releaseCtx, key, owner)
			}()
		}
	}
	// Re-read after acquiring the lock to avoid exchanging a stale identity.
	current, err := s.accounts.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(current.Credentials, a.Credentials) || !sameFireFlyProxy(current.ProxyID, a.ProxyID) {
		return s.storedIdentity(current)
	}
	credentials, authErr := s.ValidateCookie(ctx, a.GetCredential("cookie_header"), a.Proxy)
	if authErr != nil {
		if authErr != ErrFireFlyAdobeReauth {
			return nil, authErr
		}
		credentials = maps.Clone(a.Credentials)
		credentials["auth_status"] = "needs_reauth"
		credentials["auth_checked_at"] = s.now().UTC().Format(time.RFC3339)
	}
	applied, err := repo.UpdateFireFlyCredentialsIfUnchanged(ctx, id, a.Credentials, a.ProxyID, credentials)
	if err != nil {
		return nil, ErrFireFlyAdobeTemporary
	}
	if !applied {
		latest, e := s.accounts.GetByID(ctx, id)
		if e != nil {
			return nil, e
		}
		identity, e := s.storedIdentity(latest)
		if e != nil {
			return nil, ErrFireFlyAdobeConflict
		}
		return identity, nil
	}
	if authErr != nil {
		return nil, authErr
	}
	a.Credentials = credentials
	return s.storedIdentity(a)
}

func sameFireFlyProxy(a, b *int64) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// InvalidateAccount is a lifecycle hook. Authentication deliberately keeps no
// identity/session cache: every call reads the database and owns a fresh jar.
func (s *FireFlyAdobeAuthService) InvalidateAccount(id int64) {
	if s != nil && s.invalidate != nil {
		s.invalidate(id)
	}
}
