package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	kiroDefaultRegion          = "us-east-1"
	kiroBuilderIDStartURL      = "https://view.awsapps.com/start"
	kiroDeviceCodeGrantType    = "urn:ietf:params:oauth:grant-type:device_code"
	kiroRefreshTokenGrantType  = "refresh_token"
	kiroDefaultDeviceInterval  = 5
	kiroDefaultDeviceExpiresIn = 600
	kiroDefaultIAMSSOExpiresIn = 600
	kiroDefaultIAMSSORedirect  = "http://127.0.0.1/oauth/callback"
	kiroDefaultVersion         = "0.11.107"
	kiroDefaultSystemVersion   = "linux#unknown"
	kiroDefaultNodeVersion     = "22.22.0"
)

var kiroBuilderIDScopes = []string{
	"codewhisperer:completions",
	"codewhisperer:analysis",
	"codewhisperer:conversations",
	"codewhisperer:transformations",
	"codewhisperer:taskassist",
}

// KiroOAuthService handles AWS Builder ID OIDC token flows used by Kiro.
type KiroOAuthService struct {
	httpClient       *http.Client
	directHTTPClient *http.Client
	proxyRepo        ProxyRepository
	proxyResolver    *ProxyResolver
	oidcBaseURL      string // test override; production uses https://oidc.<region>.amazonaws.com
	socialBaseURL    string // test override; production uses https://prod.<region>.auth.desktop.kiro.dev
	sessions         sync.Map
	iamSSOSessions   sync.Map
}

// NewKiroOAuthService keeps Kiro authorization account-scoped. Unlike the
// single-user reference CLIs, sub2api does not auto-create a highest-priority
// KIRO_API_KEY account from process environment: account ownership, groups,
// priority, and credential lifecycle are explicit admin-managed state.
func NewKiroOAuthService(client *http.Client) *KiroOAuthService {
	if client == nil {
		client = http.DefaultClient
	}
	return &KiroOAuthService{httpClient: client, directHTTPClient: http.DefaultClient}
}

func NewKiroOAuthServiceWithProxyRepository(client *http.Client, proxyRepo ProxyRepository, args ...any) *KiroOAuthService {
	svc := NewKiroOAuthService(client)
	svc.proxyRepo = proxyRepo
	for _, arg := range args {
		if resolver, ok := arg.(*ProxyResolver); ok {
			svc.proxyResolver = resolver
		}
	}
	return svc
}

func (s *KiroOAuthService) SetProxyRepository(proxyRepo ProxyRepository) {
	if s != nil {
		s.proxyRepo = proxyRepo
	}
}

func (s *KiroOAuthService) SetSocialBaseURLForTest(baseURL string) {
	if s != nil {
		s.socialBaseURL = baseURL
	}
}

// KiroTokenInfo is the normalized token shape stored in account credentials.
type KiroTokenInfo struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token,omitempty"`
	ExpiresIn    int64  `json:"expires_in,omitempty"`
	ExpiresAt    int64  `json:"expires_at,omitempty"`
	TokenType    string `json:"token_type,omitempty"`
	Scope        string `json:"scope,omitempty"`
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	Region       string `json:"region,omitempty"`
	AuthRegion   string `json:"auth_region,omitempty"`
	APIRegion    string `json:"api_region,omitempty"`
	AuthMethod   string `json:"auth_method,omitempty"`
	ProfileARN   string `json:"profile_arn,omitempty"`
	MachineID    string `json:"machine_id,omitempty"`
	Email        string `json:"email,omitempty"`
	Password     string `json:"password,omitempty"`
}

type KiroInvalidRefreshTokenError struct {
	Message string
}

func (e *KiroInvalidRefreshTokenError) Error() string {
	if e == nil || e.Message == "" {
		return "kiro refresh token invalid"
	}
	return e.Message
}

type KiroRefreshTokenInput struct {
	RefreshToken  string
	ClientID      string
	ClientSecret  string
	Region        string
	AuthRegion    string
	APIRegion     string
	AuthMethod    string
	ProfileARN    string
	MachineID     string
	KiroVersion   string
	SystemVersion string
	NodeVersion   string
	ProxyID       *int64
	ProxyURL      string
}

type KiroDeviceFlowSession struct {
	ID                      string    `json:"id"`
	ClientID                string    `json:"client_id"`
	ClientSecret            string    `json:"client_secret"`
	DeviceCode              string    `json:"device_code"`
	UserCode                string    `json:"user_code"`
	VerificationURI         string    `json:"verification_uri"`
	VerificationURIComplete string    `json:"verification_uri_complete,omitempty"`
	Interval                int       `json:"interval"`
	ExpiresAt               time.Time `json:"expires_at"`
	Region                  string    `json:"region"`
	ProxyURL                string    `json:"-"`
}

type KiroDeviceFlowPollResult struct {
	Status    string         `json:"status"`
	Interval  int            `json:"interval,omitempty"`
	TokenInfo *KiroTokenInfo `json:"token_info,omitempty"`
}

type KiroIAMSSOLoginInput struct {
	Region      string
	StartURL    string
	RedirectURI string
	ProxyID     *int64
	ProxyURL    string
}

type KiroIAMSSOLoginSession struct {
	ID           string    `json:"id"`
	ClientID     string    `json:"client_id"`
	ClientSecret string    `json:"client_secret"`
	CodeVerifier string    `json:"code_verifier"`
	State        string    `json:"state"`
	Region       string    `json:"region"`
	StartURL     string    `json:"start_url"`
	RedirectURI  string    `json:"redirect_uri"`
	ProxyURL     string    `json:"-"`
	ExpiresAt    time.Time `json:"expires_at"`
}

type KiroIAMSSOLoginStartResult struct {
	SessionID    string `json:"session_id"`
	AuthorizeURL string `json:"authorize_url"`
	ExpiresIn    int64  `json:"expires_in"`
	Region       string `json:"region"`
}

// ImportTokenJSON accepts pasted Kiro token JSON, credentials.json arrays, and
// exported account JSON payloads, then normalizes the selected Kiro credential
// into database-backed account credentials. It intentionally does not read local
// cache files or write back to the source credentials file: sub2api runs as a
// server-side multi-account manager, so the browser cannot safely access a
// user's local Kiro cache and the durable target is the account database. The
// x-amz-sso_authn / associate_token SSO-token shortcut from desktop tools is
// also intentionally not exposed here because it depends on a local AWS portal
// browser session token; the browser-safe server flow is IAM SSO Code+PKCE.
func (s *KiroOAuthService) ImportTokenJSON(args ...any) (*KiroTokenInfo, error) {
	ctx := context.Background()
	tokenJSON := ""
	for _, arg := range args {
		switch v := arg.(type) {
		case context.Context:
			if v != nil {
				ctx = v
			}
		case string:
			tokenJSON = v
		}
	}
	trimmedTokenJSON := strings.TrimSpace(tokenJSON)
	if compactPayload, ok, err := parseKiroCompactSocialAccountLine(trimmedTokenJSON); ok || err != nil {
		if err != nil {
			return nil, err
		}
		tokenInfo := normalizeKiroTokenInfo(compactPayload, KiroTokenInfo{})
		if err := validateKiroCompactSocialTokenInfo(tokenInfo); err != nil {
			return nil, err
		}
		return tokenInfo, nil
	}
	decoder := json.NewDecoder(strings.NewReader(trimmedTokenJSON))
	decoder.UseNumber()
	var raw any
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("parse kiro token_json failed: %w", err)
	}
	payload, err := selectKiroCredentialPayload(raw)
	if err != nil {
		return nil, err
	}
	tokenInfo := normalizeKiroTokenInfo(payload, KiroTokenInfo{})
	if strings.TrimSpace(tokenInfo.AccessToken) == "" && strings.TrimSpace(tokenInfo.RefreshToken) != "" {
		refreshed, err := s.RefreshToken(ctx, KiroRefreshTokenInput{
			RefreshToken: tokenInfo.RefreshToken,
			Region:       tokenInfo.Region,
			AuthRegion:   tokenInfo.AuthRegion,
			APIRegion:    tokenInfo.APIRegion,
			AuthMethod:   firstNonEmpty(tokenInfo.AuthMethod, "social"),
			ProfileARN:   tokenInfo.ProfileARN,
			MachineID:    tokenInfo.MachineID,
			ClientID:     tokenInfo.ClientID,
			ClientSecret: tokenInfo.ClientSecret,
		})
		if err != nil {
			return nil, err
		}
		if tokenInfo.Email != "" {
			refreshed.Email = tokenInfo.Email
		}
		return refreshed, nil
	}
	if err := validateKiroTokenInfo(tokenInfo, "kiro token_json"); err != nil {
		return nil, err
	}
	return tokenInfo, nil
}

func (s *KiroOAuthService) StartBuilderIDDeviceFlow(ctx context.Context, region string, proxyIDs ...*int64) (*KiroDeviceFlowSession, error) {
	s.CleanupExpiredSessions()
	region = normalizeKiroRegion(region)
	var proxyID *int64
	if len(proxyIDs) > 0 {
		proxyID = proxyIDs[0]
	}
	proxyURL, err := s.resolveKiroProxyURL(ctx, proxyID, "")
	if err != nil {
		return nil, err
	}

	registerPayload := map[string]any{
		"clientName": "Kiro",
		"clientType": "public",
		"scopes":     kiroBuilderIDScopes,
		"grantTypes": []string{kiroDeviceCodeGrantType, kiroRefreshTokenGrantType},
		"issuerUrl":  kiroBuilderIDStartURL,
	}
	var registerResp map[string]any
	if err := s.postJSONWithProxyURL(ctx, region, "/client/register", proxyURL, registerPayload, &registerResp); err != nil {
		return nil, fmt.Errorf("register kiro builder id client failed: %w", err)
	}
	clientID := firstString(registerResp, "clientId", "client_id")
	clientSecret := firstString(registerResp, "clientSecret", "client_secret")
	if clientID == "" || clientSecret == "" {
		return nil, fmt.Errorf("register kiro builder id client returned incomplete credentials")
	}

	devicePayload := map[string]any{
		"clientId":     clientID,
		"clientSecret": clientSecret,
		"startUrl":     kiroBuilderIDStartURL,
	}
	var deviceResp map[string]any
	if err := s.postJSONWithProxyURL(ctx, region, "/device_authorization", proxyURL, devicePayload, &deviceResp); err != nil {
		return nil, fmt.Errorf("start kiro builder id device authorization failed: %w", err)
	}

	interval := int(firstInt64(deviceResp, "interval"))
	if interval <= 0 {
		interval = kiroDefaultDeviceInterval
	}
	expiresIn := firstInt64(deviceResp, "expiresIn", "expires_in")
	if expiresIn <= 0 {
		expiresIn = kiroDefaultDeviceExpiresIn
	}
	verificationURI := firstString(deviceResp, "verificationUri", "verification_uri")
	verificationURIComplete := firstString(deviceResp, "verificationUriComplete", "verification_uri_complete")
	if verificationURI == "" {
		verificationURI = verificationURIComplete
	}
	if verificationURIComplete == "" {
		verificationURIComplete = verificationURI
	}

	session := KiroDeviceFlowSession{
		ID:                      newKiroSessionID(),
		ClientID:                clientID,
		ClientSecret:            clientSecret,
		DeviceCode:              firstString(deviceResp, "deviceCode", "device_code"),
		UserCode:                firstString(deviceResp, "userCode", "user_code"),
		VerificationURI:         verificationURI,
		VerificationURIComplete: verificationURIComplete,
		Interval:                interval,
		ExpiresAt:               time.Now().Add(time.Duration(expiresIn) * time.Second),
		Region:                  region,
		ProxyURL:                proxyURL,
	}
	if session.DeviceCode == "" || session.UserCode == "" || session.VerificationURI == "" {
		return nil, fmt.Errorf("kiro builder id device authorization returned incomplete session")
	}
	s.sessions.Store(session.ID, session)
	return &session, nil
}

func (s *KiroOAuthService) PollBuilderIDDeviceFlow(ctx context.Context, sessionID string) (*KiroDeviceFlowPollResult, error) {
	s.CleanupExpiredSessions()
	session, ok, err := s.loadDeviceFlowSession(sessionID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("kiro builder id session not found or expired")
	}

	payload := map[string]any{
		"clientId":     session.ClientID,
		"clientSecret": session.ClientSecret,
		"grantType":    kiroDeviceCodeGrantType,
		"deviceCode":   session.DeviceCode,
	}
	var tokenResp map[string]any
	statusCode, body, err := s.postJSONRawWithProxyURL(ctx, session.Region, "/token", session.ProxyURL, payload, &tokenResp)
	if err != nil {
		return nil, fmt.Errorf("poll kiro builder id token failed: %w", err)
	}
	if statusCode == http.StatusOK {
		tokenInfo := normalizeKiroTokenInfo(tokenResp, KiroTokenInfo{
			ClientID:     session.ClientID,
			ClientSecret: session.ClientSecret,
			Region:       session.Region,
		})
		if err := validateKiroTokenInfo(tokenInfo, "kiro builder id token response"); err != nil {
			return nil, err
		}
		s.sessions.Delete(sessionID)
		return &KiroDeviceFlowPollResult{Status: "completed", TokenInfo: tokenInfo}, nil
	}
	if statusCode == http.StatusBadRequest {
		errCode := firstString(body, "error", "errorCode")
		switch errCode {
		case "authorization_pending":
			return &KiroDeviceFlowPollResult{Status: "pending", Interval: session.Interval}, nil
		case "slow_down":
			updated := session
			updated.Interval += 5
			s.sessions.Store(sessionID, updated)
			return &KiroDeviceFlowPollResult{Status: "slow_down", Interval: updated.Interval}, nil
		case "expired_token":
			s.sessions.Delete(sessionID)
			return nil, fmt.Errorf("kiro builder id device code expired")
		case "access_denied":
			s.sessions.Delete(sessionID)
			return nil, fmt.Errorf("kiro builder id authorization denied")
		default:
			return nil, fmt.Errorf("kiro builder id authorization error: %s", errCode)
		}
	}
	return nil, fmt.Errorf("poll kiro builder id token unexpected status %d", statusCode)
}

func (s *KiroOAuthService) StartIAMSSOLogin(ctx context.Context, input KiroIAMSSOLoginInput) (*KiroIAMSSOLoginStartResult, error) {
	s.CleanupExpiredSessions()
	region := normalizeKiroRegion(input.Region)
	startURL := strings.TrimSpace(input.StartURL)
	if startURL == "" {
		startURL = kiroBuilderIDStartURL
	}
	redirectURI := strings.TrimSpace(input.RedirectURI)
	if redirectURI == "" {
		redirectURI = kiroDefaultIAMSSORedirect
	}
	proxyURL, err := s.resolveKiroProxyURL(ctx, input.ProxyID, input.ProxyURL)
	if err != nil {
		return nil, err
	}

	registerPayload := map[string]any{
		"clientName":   "Kiro",
		"clientType":   "public",
		"scopes":       kiroBuilderIDScopes,
		"grantTypes":   []string{"authorization_code", kiroRefreshTokenGrantType},
		"redirectUris": []string{redirectURI},
		"issuerUrl":    startURL,
	}
	var registerResp map[string]any
	if err := s.postJSONWithProxyURL(ctx, region, "/client/register", proxyURL, registerPayload, &registerResp); err != nil {
		return nil, fmt.Errorf("register kiro iam sso client failed: %w", err)
	}
	clientID := firstString(registerResp, "clientId", "client_id")
	clientSecret := firstString(registerResp, "clientSecret", "client_secret")
	if clientID == "" || clientSecret == "" {
		return nil, fmt.Errorf("register kiro iam sso client returned incomplete credentials")
	}

	codeVerifier := newKiroPKCEVerifier()
	state := newKiroSessionID()
	authorizeParams := url.Values{}
	authorizeParams.Set("response_type", "code")
	authorizeParams.Set("client_id", clientID)
	authorizeParams.Set("redirect_uri", redirectURI)
	authorizeParams.Set("scopes", strings.Join(kiroBuilderIDScopes, ","))
	authorizeParams.Set("state", state)
	authorizeParams.Set("code_challenge", kiroPKCEChallenge(codeVerifier))
	authorizeParams.Set("code_challenge_method", "S256")
	authorizeURL := strings.TrimRight(s.oidcBase(region), "/") + "/authorize?" + authorizeParams.Encode()

	sessionID := newKiroSessionID()
	s.iamSSOSessions.Store(sessionID, KiroIAMSSOLoginSession{
		ID:           sessionID,
		ClientID:     clientID,
		ClientSecret: clientSecret,
		CodeVerifier: codeVerifier,
		State:        state,
		Region:       region,
		StartURL:     startURL,
		RedirectURI:  redirectURI,
		ProxyURL:     proxyURL,
		ExpiresAt:    time.Now().Add(time.Duration(kiroDefaultIAMSSOExpiresIn) * time.Second),
	})

	return &KiroIAMSSOLoginStartResult{
		SessionID:    sessionID,
		AuthorizeURL: authorizeURL,
		ExpiresIn:    kiroDefaultIAMSSOExpiresIn,
		Region:       region,
	}, nil
}

func (s *KiroOAuthService) CompleteIAMSSOLogin(ctx context.Context, sessionID, callbackURL string) (*KiroTokenInfo, error) {
	session, ok, err := s.loadIAMSSOSession(sessionID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("kiro iam sso session not found or expired")
	}
	parsed, err := url.Parse(strings.TrimSpace(callbackURL))
	if err != nil {
		return nil, fmt.Errorf("invalid kiro iam sso callback url: %w", err)
	}
	query := parsed.Query()
	if authErr := query.Get("error"); authErr != "" {
		return nil, fmt.Errorf("kiro iam sso authorization failed: %s", authErr)
	}
	if query.Get("state") != session.State {
		return nil, fmt.Errorf("kiro iam sso state mismatch")
	}
	code := strings.TrimSpace(query.Get("code"))
	if code == "" {
		return nil, fmt.Errorf("kiro iam sso missing authorization code")
	}

	payload := map[string]any{
		"clientId":     session.ClientID,
		"clientSecret": session.ClientSecret,
		"grantType":    "authorization_code",
		"redirectUri":  session.RedirectURI,
		"code":         code,
		"codeVerifier": session.CodeVerifier,
	}
	var tokenResp map[string]any
	if err := s.postKiroOIDCTokenJSON(ctx, session.Region, "/token", payload, &tokenResp, KiroRefreshTokenInput{Region: session.Region, AuthRegion: session.Region, ProxyURL: session.ProxyURL}); err != nil {
		return nil, fmt.Errorf("complete kiro iam sso token exchange failed: %w", err)
	}
	tokenInfo := normalizeKiroTokenInfo(tokenResp, KiroTokenInfo{
		ClientID:     session.ClientID,
		ClientSecret: session.ClientSecret,
		Region:       session.Region,
		AuthRegion:   session.Region,
		APIRegion:    session.Region,
		AuthMethod:   "idc",
	})
	if err := validateKiroTokenInfo(tokenInfo, "kiro iam sso token response"); err != nil {
		return nil, err
	}
	s.iamSSOSessions.Delete(sessionID)
	return tokenInfo, nil
}

func (s *KiroOAuthService) CleanupExpiredSessions() int {
	return s.cleanupExpiredSessions(time.Now())
}

func (s *KiroOAuthService) cleanupExpiredSessions(now time.Time) int {
	removed := 0
	s.sessions.Range(func(key, raw any) bool {
		session, ok := kiroDeviceFlowSessionFromRaw(raw)
		if !ok || session.ExpiresAt.IsZero() || !session.ExpiresAt.After(now) {
			s.sessions.Delete(key)
			removed++
		}
		return true
	})
	s.iamSSOSessions.Range(func(key, raw any) bool {
		session, ok := kiroIAMSSOSessionFromRaw(raw)
		if !ok || session.ExpiresAt.IsZero() || !session.ExpiresAt.After(now) {
			s.iamSSOSessions.Delete(key)
			removed++
		}
		return true
	})
	return removed
}

func (s *KiroOAuthService) loadDeviceFlowSession(sessionID string) (KiroDeviceFlowSession, bool, error) {
	raw, ok := s.sessions.Load(sessionID)
	if !ok {
		return KiroDeviceFlowSession{}, false, nil
	}
	session, ok := kiroDeviceFlowSessionFromRaw(raw)
	if !ok {
		s.sessions.Delete(sessionID)
		return KiroDeviceFlowSession{}, false, fmt.Errorf("kiro builder id session invalid")
	}
	if session.ExpiresAt.IsZero() || !session.ExpiresAt.After(time.Now()) {
		s.sessions.Delete(sessionID)
		return KiroDeviceFlowSession{}, false, fmt.Errorf("kiro builder id authorization expired")
	}
	return session, true, nil
}

func kiroDeviceFlowSessionFromRaw(raw any) (KiroDeviceFlowSession, bool) {
	switch session := raw.(type) {
	case KiroDeviceFlowSession:
		return session, true
	case *KiroDeviceFlowSession:
		if session == nil {
			return KiroDeviceFlowSession{}, false
		}
		return *session, true
	default:
		return KiroDeviceFlowSession{}, false
	}
}

func (s *KiroOAuthService) loadIAMSSOSession(sessionID string) (KiroIAMSSOLoginSession, bool, error) {
	raw, ok := s.iamSSOSessions.Load(sessionID)
	if !ok {
		return KiroIAMSSOLoginSession{}, false, nil
	}
	session, ok := kiroIAMSSOSessionFromRaw(raw)
	if !ok {
		s.iamSSOSessions.Delete(sessionID)
		return KiroIAMSSOLoginSession{}, false, fmt.Errorf("kiro iam sso session invalid")
	}
	if session.ExpiresAt.IsZero() || !session.ExpiresAt.After(time.Now()) {
		s.iamSSOSessions.Delete(sessionID)
		return KiroIAMSSOLoginSession{}, false, fmt.Errorf("kiro iam sso session expired")
	}
	return session, true, nil
}

func kiroIAMSSOSessionFromRaw(raw any) (KiroIAMSSOLoginSession, bool) {
	switch session := raw.(type) {
	case KiroIAMSSOLoginSession:
		return session, true
	case *KiroIAMSSOLoginSession:
		if session == nil {
			return KiroIAMSSOLoginSession{}, false
		}
		return *session, true
	default:
		return KiroIAMSSOLoginSession{}, false
	}
}

func newKiroPKCEVerifier() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return newKiroSessionID()
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

func kiroPKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func parseKiroCompactSocialAccountLine(content string) (map[string]any, bool, error) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || kiroLooksLikeJSON(trimmed) || !strings.Contains(trimmed, "----") {
		return nil, false, nil
	}
	parts := strings.Split(trimmed, "----")
	if len(parts) != 4 {
		return nil, true, fmt.Errorf("kiro compact social account format must be email----password----access_token----refresh_token")
	}
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return map[string]any{
		"email":         parts[0],
		"password":      parts[1],
		"access_token":  parts[2],
		"refresh_token": parts[3],
		"auth_method":   "social",
	}, true, nil
}

func kiroLooksLikeJSON(content string) bool {
	if content == "" {
		return false
	}
	return content[0] == '{' || content[0] == '['
}

func selectKiroCredentialPayload(raw any) (map[string]any, error) {
	if payload, ok := raw.(map[string]any); ok {
		if nested, ok := firstKiroCredentialPayload(payload, "credentials", "accounts", "items", "data"); ok {
			return nested, nil
		}
		return payload, nil
	}
	if list, ok := raw.([]any); ok {
		if nested, ok := firstKiroCredentialFromList(list); ok {
			return nested, nil
		}
	}
	return nil, fmt.Errorf("kiro token_json missing credentials")
}

func firstKiroCredentialPayload(payload map[string]any, keys ...string) (map[string]any, bool) {
	for _, key := range keys {
		raw, ok := payload[key]
		if !ok || raw == nil {
			continue
		}
		if nested, ok := raw.(map[string]any); ok {
			if creds, ok := nested["credentials"].(map[string]any); ok {
				return creds, true
			}
			return nested, true
		}
		if list, ok := raw.([]any); ok {
			if nested, ok := firstKiroCredentialFromList(list); ok {
				return nested, true
			}
		}
	}
	return nil, false
}

func firstKiroCredentialFromList(list []any) (map[string]any, bool) {
	var firstCandidate map[string]any
	for _, item := range list {
		payload, ok := item.(map[string]any)
		if !ok {
			continue
		}
		candidate := payload
		if creds, ok := payload["credentials"].(map[string]any); ok {
			candidate = creds
		}
		if firstCandidate == nil {
			firstCandidate = candidate
		}
		if strings.EqualFold(firstString(payload, "platform"), "kiro") || looksLikeKiroTokenPayload(candidate) {
			return candidate, true
		}
	}
	return firstCandidate, firstCandidate != nil
}

func looksLikeKiroTokenPayload(payload map[string]any) bool {
	if payload == nil {
		return false
	}
	return firstString(
		payload,
		"access_token", "accessToken",
		"refresh_token", "refreshToken",
		"auth_method", "authMethod",
		"client_id", "clientId",
		"profile_arn", "profileArn",
		"machine_id", "machineId",
	) != ""
}

func validateKiroTokenInfo(tokenInfo *KiroTokenInfo, source string) error {
	if tokenInfo == nil {
		return fmt.Errorf("%s missing token info", source)
	}
	if strings.TrimSpace(tokenInfo.AccessToken) == "" {
		return fmt.Errorf("%s missing access_token", source)
	}
	if tokenInfo.ExpiresAt <= 0 {
		return fmt.Errorf("%s missing expiry", source)
	}
	return nil
}

func validateKiroCompactSocialTokenInfo(tokenInfo *KiroTokenInfo) error {
	if tokenInfo == nil {
		return fmt.Errorf("kiro compact social account missing token info")
	}
	if strings.TrimSpace(tokenInfo.Email) == "" {
		return fmt.Errorf("kiro compact social account missing email")
	}
	if strings.TrimSpace(tokenInfo.Password) == "" {
		return fmt.Errorf("kiro compact social account missing password")
	}
	if strings.TrimSpace(tokenInfo.AccessToken) == "" {
		return fmt.Errorf("kiro compact social account missing access_token")
	}
	if strings.TrimSpace(tokenInfo.RefreshToken) == "" {
		return fmt.Errorf("kiro compact social account missing refresh_token")
	}
	return nil
}

func validateKiroRefreshToken(refreshToken string) error {
	trimmed := strings.TrimSpace(refreshToken)
	if trimmed == "" {
		return fmt.Errorf("no refresh token available")
	}
	if len(trimmed) < 100 || strings.Contains(trimmed, "...") {
		return fmt.Errorf("kiro refresh token appears truncated")
	}
	return nil
}

func (s *KiroOAuthService) RefreshToken(ctx context.Context, input KiroRefreshTokenInput) (*KiroTokenInfo, error) {
	input.Region = normalizeKiroRegion(input.Region)
	if strings.TrimSpace(input.AuthRegion) == "" {
		input.AuthRegion = input.Region
	}
	if strings.TrimSpace(input.APIRegion) == "" {
		input.APIRegion = input.Region
	}
	input.RefreshToken = strings.TrimSpace(input.RefreshToken)
	proxyURL, err := s.resolveKiroProxyURL(ctx, input.ProxyID, input.ProxyURL)
	if err != nil {
		return nil, err
	}
	input.ProxyURL = proxyURL
	if err := validateKiroRefreshToken(input.RefreshToken); err != nil {
		return nil, err
	}
	explicitMachineID := normalizeKiroMachineID(input.MachineID)
	input.MachineID = normalizeOrDeriveKiroOAuthMachineID(input.MachineID, input.RefreshToken)
	authMethod := canonicalKiroAuthMethod(input.AuthMethod)
	if authMethod == "" {
		if strings.TrimSpace(input.ClientID) != "" || strings.TrimSpace(input.ClientSecret) != "" {
			authMethod = "idc"
		} else {
			authMethod = "social"
		}
	}
	input.AuthMethod = authMethod
	if authMethod == "social" {
		return s.refreshSocialToken(ctx, input, explicitMachineID)
	}
	return s.refreshIDCToken(ctx, input, explicitMachineID)
}

func (s *KiroOAuthService) refreshIDCToken(ctx context.Context, input KiroRefreshTokenInput, explicitMachineID string) (*KiroTokenInfo, error) {
	if strings.TrimSpace(input.ClientID) == "" {
		return nil, fmt.Errorf("kiro refresh missing client_id")
	}
	if strings.TrimSpace(input.ClientSecret) == "" {
		return nil, fmt.Errorf("kiro refresh missing client_secret")
	}

	payload := map[string]any{
		"clientId":     input.ClientID,
		"clientSecret": input.ClientSecret,
		"grantType":    kiroRefreshTokenGrantType,
		"refreshToken": input.RefreshToken,
	}
	var tokenResp map[string]any
	if err := s.postKiroOIDCTokenJSON(ctx, input.AuthRegion, "/token", payload, &tokenResp, input); err != nil {
		return nil, fmt.Errorf("refresh kiro token failed: %w", err)
	}
	tokenInfo := normalizeKiroTokenInfo(tokenResp, KiroTokenInfo{
		RefreshToken: input.RefreshToken,
		ClientID:     input.ClientID,
		ClientSecret: input.ClientSecret,
		Region:       input.Region,
		AuthRegion:   input.AuthRegion,
		APIRegion:    input.APIRegion,
		AuthMethod:   input.AuthMethod,
		ProfileARN:   input.ProfileARN,
		MachineID:    explicitMachineID,
	})
	if err := validateKiroTokenInfo(tokenInfo, "kiro refresh token response"); err != nil {
		return nil, err
	}
	return tokenInfo, nil
}

func (s *KiroOAuthService) refreshSocialToken(ctx context.Context, input KiroRefreshTokenInput, explicitMachineID string) (*KiroTokenInfo, error) {
	payload := map[string]any{"refreshToken": input.RefreshToken}
	var tokenResp map[string]any
	if err := s.postSocialJSON(ctx, input.AuthRegion, "/refreshToken", payload, &tokenResp, input); err != nil {
		return nil, fmt.Errorf("refresh kiro social token failed: %w", err)
	}
	tokenInfo := normalizeKiroTokenInfo(tokenResp, KiroTokenInfo{
		RefreshToken: input.RefreshToken,
		Region:       input.Region,
		AuthRegion:   input.AuthRegion,
		APIRegion:    input.APIRegion,
		AuthMethod:   input.AuthMethod,
		ProfileARN:   input.ProfileARN,
		MachineID:    explicitMachineID,
	})
	if err := validateKiroTokenInfo(tokenInfo, "kiro social refresh token response"); err != nil {
		return nil, err
	}
	return tokenInfo, nil
}

func (s *KiroOAuthService) RefreshAccountToken(ctx context.Context, account *Account) (*KiroTokenInfo, error) {
	if account == nil {
		return nil, fmt.Errorf("account is nil")
	}
	proxyURL, err := s.resolveKiroAccountProxyURL(ctx, account)
	if err != nil {
		return nil, err
	}
	return s.RefreshToken(ctx, KiroRefreshTokenInput{
		RefreshToken:  account.GetCredential("refresh_token"),
		ClientID:      account.GetCredential("client_id"),
		ClientSecret:  account.GetCredential("client_secret"),
		Region:        account.GetCredential("region"),
		AuthRegion:    account.GetCredential("auth_region"),
		APIRegion:     account.GetCredential("api_region"),
		AuthMethod:    account.GetCredential("auth_method"),
		ProfileARN:    account.GetCredential("profile_arn"),
		MachineID:     account.GetCredential("machine_id"),
		KiroVersion:   account.GetCredential("kiro_version"),
		SystemVersion: account.GetCredential("system_version"),
		NodeVersion:   account.GetCredential("node_version"),
		ProxyID:       account.ProxyID,
		ProxyURL:      proxyURL,
	})
}

func (s *KiroOAuthService) BuildAccountCredentials(tokenInfo *KiroTokenInfo) map[string]any {
	if tokenInfo == nil {
		return map[string]any{}
	}
	creds := map[string]any{
		"access_token": tokenInfo.AccessToken,
	}
	if tokenInfo.ExpiresAt > 0 {
		creds["expires_at"] = strconv.FormatInt(tokenInfo.ExpiresAt, 10)
	}
	if tokenInfo.RefreshToken != "" {
		creds["refresh_token"] = tokenInfo.RefreshToken
	}
	if tokenInfo.ExpiresIn > 0 {
		creds["expires_in"] = tokenInfo.ExpiresIn
	}
	if tokenInfo.TokenType != "" {
		creds["token_type"] = tokenInfo.TokenType
	}
	if tokenInfo.Scope != "" {
		creds["scope"] = tokenInfo.Scope
	}
	if tokenInfo.ClientID != "" {
		creds["client_id"] = tokenInfo.ClientID
	}
	if tokenInfo.ClientSecret != "" {
		creds["client_secret"] = tokenInfo.ClientSecret
	}
	if tokenInfo.Region != "" {
		creds["region"] = tokenInfo.Region
	}
	if tokenInfo.AuthRegion != "" {
		creds["auth_region"] = tokenInfo.AuthRegion
	}
	if tokenInfo.APIRegion != "" {
		creds["api_region"] = tokenInfo.APIRegion
	}
	if tokenInfo.AuthMethod != "" {
		creds["auth_method"] = tokenInfo.AuthMethod
	}
	if tokenInfo.ProfileARN != "" {
		creds["profile_arn"] = tokenInfo.ProfileARN
	}
	if tokenInfo.MachineID != "" {
		creds["machine_id"] = tokenInfo.MachineID
	}
	if tokenInfo.Email != "" {
		creds["email"] = tokenInfo.Email
	}
	if tokenInfo.Password != "" {
		creds["password"] = tokenInfo.Password
	}
	return creds
}

func (s *KiroOAuthService) postJSON(ctx context.Context, region, path string, payload any, out any) error {
	return s.postJSONWithProxyURL(ctx, region, path, "", payload, out)
}

func (s *KiroOAuthService) postJSONWithProxyURL(ctx context.Context, region, path, proxyURL string, payload any, out any) error {
	statusCode, errBody, err := s.postJSONRawWithProxyURL(ctx, region, path, proxyURL, payload, out)
	return handleKiroJSONStatus(statusCode, errBody, err)
}

func (s *KiroOAuthService) postKiroOIDCTokenJSON(ctx context.Context, region, path string, payload any, out any, input KiroRefreshTokenInput) error {
	statusCode, errBody, err := s.postJSONRawWithRequest(ctx, region, path, payload, out, input.ProxyURL, func(req *http.Request) {
		setKiroOIDCRefreshHeaders(req, region, input)
	})
	return handleKiroJSONStatus(statusCode, errBody, err)
}

func handleKiroJSONStatus(statusCode int, errBody map[string]any, err error) error {
	if err != nil {
		return err
	}
	if statusCode < 200 || statusCode >= 300 {
		if isKiroInvalidRefreshTokenResponse(statusCode, errBody) {
			return &KiroInvalidRefreshTokenError{Message: "kiro refresh token invalid: invalid_grant"}
		}
		if message := kiroUpstreamErrorMessage(errBody); message != "" {
			return fmt.Errorf("%s: http %d", message, statusCode)
		}
		return fmt.Errorf("http %d", statusCode)
	}
	return nil
}

func (s *KiroOAuthService) postJSONRaw(ctx context.Context, region, path string, payload any, out any) (int, map[string]any, error) {
	return s.postJSONRawWithRequest(ctx, region, path, payload, out, "", nil)
}

func (s *KiroOAuthService) postJSONRawWithProxyURL(ctx context.Context, region, path, proxyURL string, payload any, out any) (int, map[string]any, error) {
	return s.postJSONRawWithRequest(ctx, region, path, payload, out, proxyURL, nil)
}

func (s *KiroOAuthService) postJSONRawWithRequest(ctx context.Context, region, path string, payload any, out any, proxyURL string, customize func(*http.Request)) (int, map[string]any, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	url := strings.TrimRight(s.oidcBase(region), "/") + path
	configure := func(req *http.Request) {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		if customize != nil {
			customize(req)
		}
	}

	resp, err := s.doWithDirectFallback(ctx, url, body, proxyURL, configure)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()

	respBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return resp.StatusCode, nil, readErr
	}
	decoder := json.NewDecoder(bytes.NewReader(respBytes))
	decoder.UseNumber()
	decoded := map[string]any{}
	if len(respBytes) > 0 {
		if err := decoder.Decode(&decoded); err != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp.StatusCode, nil, fmt.Errorf("decode kiro oidc response failed: %w", err)
		}
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && out != nil {
		b, _ := json.Marshal(decoded)
		if err := json.Unmarshal(b, out); err != nil {
			return resp.StatusCode, decoded, err
		}
	}
	return resp.StatusCode, decoded, nil
}

func (s *KiroOAuthService) doWithDirectFallback(ctx context.Context, url string, body []byte, proxyURL string, configure func(*http.Request)) (*http.Response, error) {
	primaryClient, err := s.httpClientForProxyURL(proxyURL)
	if err != nil {
		return nil, err
	}
	primaryReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if configure != nil {
		configure(primaryReq)
	}
	resp, err := primaryClient.Do(primaryReq)
	if err == nil || !isKiroRefreshTransportError(err) || strings.TrimSpace(proxyURL) != "" || s.directHTTPClient == nil || s.directHTTPClient == primaryClient {
		return resp, err
	}

	directReq, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if reqErr != nil {
		return nil, reqErr
	}
	if configure != nil {
		configure(directReq)
	}
	return s.directHTTPClient.Do(directReq)
}

func (s *KiroOAuthService) httpClientForProxyURL(proxyURL string) (*http.Client, error) {
	trimmed := strings.TrimSpace(proxyURL)
	if trimmed == "" {
		return s.httpClient, nil
	}
	if strings.EqualFold(trimmed, "direct") {
		if s.directHTTPClient != nil {
			return s.directHTTPClient, nil
		}
		return http.DefaultClient, nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid kiro proxy url")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(parsed)
	return &http.Client{Transport: transport}, nil
}

func (s *KiroOAuthService) resolveKiroProxyURL(ctx context.Context, proxyID *int64, proxyURL string) (string, error) {
	if trimmed := strings.TrimSpace(proxyURL); trimmed != "" {
		return trimmed, nil
	}
	if proxyID == nil || *proxyID <= 0 {
		return "", nil
	}
	if s == nil || s.proxyRepo == nil {
		return "", fmt.Errorf("kiro proxy repository is not configured")
	}
	proxy, err := s.proxyRepo.GetByID(ctx, *proxyID)
	if err != nil {
		return "", fmt.Errorf("resolve kiro proxy: %w", err)
	}
	if proxy == nil {
		return "", fmt.Errorf("kiro proxy not found")
	}
	resolvedURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, &Account{ProxyID: proxyID, Proxy: proxy}, "")
	if err != nil {
		return "", fmt.Errorf("resolve kiro proxy pool: %w", err)
	}
	return resolvedURL, nil
}

func (s *KiroOAuthService) resolveKiroAccountProxyURL(ctx context.Context, account *Account) (string, error) {
	if account == nil {
		return "", nil
	}
	return ResolveAccountProxyURL(ctx, s.proxyResolver, account, "")
}

func isKiroRefreshTransportError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return isKiroRefreshTransportError(urlErr.Err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}
	var syscallErr *os.SyscallError
	if errors.As(err, &syscallErr) {
		return true
	}
	return errors.Is(err, io.ErrUnexpectedEOF)
}

func setKiroOIDCRefreshHeaders(req *http.Request, region string, input KiroRefreshTokenInput) {
	systemVersion := firstNonEmpty(input.SystemVersion, kiroDefaultSystemVersion)
	nodeVersion := firstNonEmpty(input.NodeVersion, kiroDefaultNodeVersion)
	req.Header.Set("x-amz-user-agent", "aws-sdk-js/3.980.0 KiroIDE")
	req.Header.Set(
		"user-agent",
		fmt.Sprintf("aws-sdk-js/3.980.0 ua/2.1 os/%s lang/js md/nodejs#%s api/sso-oidc#3.980.0 m/E KiroIDE", systemVersion, nodeVersion),
	)
	req.Header.Set("host", fmt.Sprintf("oidc.%s.amazonaws.com", normalizeKiroRegion(region)))
	req.Header.Set("amz-sdk-invocation-id", newKiroSessionID())
	req.Header.Set("amz-sdk-request", "attempt=1; max=4")
	req.Header.Set("Connection", "close")
}

func (s *KiroOAuthService) postSocialJSON(ctx context.Context, region, path string, payload any, out any, input KiroRefreshTokenInput) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	url := strings.TrimRight(s.socialBase(region), "/") + path
	host := strings.TrimPrefix(strings.TrimRight(s.socialBase(region), "/"), "https://")
	host = strings.TrimPrefix(host, "http://")
	configure := func(req *http.Request) {
		req.Header.Set("Accept", "application/json, text/plain, */*")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", fmt.Sprintf("KiroIDE-%s-%s", firstNonEmpty(input.KiroVersion, kiroDefaultVersion), firstNonEmpty(input.MachineID, "0000000000000000000000000000000000000000000000000000000000000000")))
		req.Header.Set("Accept-Encoding", "gzip, compress, deflate, br")
		req.Header.Set("host", host)
		req.Header.Set("Connection", "close")
	}

	resp, err := s.doWithDirectFallback(ctx, url, body, input.ProxyURL, configure)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return readErr
	}
	decoder := json.NewDecoder(bytes.NewReader(respBytes))
	decoder.UseNumber()
	decoded := map[string]any{}
	if len(respBytes) > 0 {
		if err := decoder.Decode(&decoded); err != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return fmt.Errorf("decode kiro social refresh response failed: %w", err)
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if isKiroInvalidRefreshTokenResponse(resp.StatusCode, decoded) {
			return &KiroInvalidRefreshTokenError{Message: "kiro social refresh token invalid: invalid_grant"}
		}
		if message := kiroUpstreamErrorMessage(decoded); message != "" {
			return fmt.Errorf("%s: http %d", message, resp.StatusCode)
		}
		return fmt.Errorf("http %d", resp.StatusCode)
	}
	if out != nil {
		b, _ := json.Marshal(decoded)
		if err := json.Unmarshal(b, out); err != nil {
			return err
		}
	}
	return nil
}

func (s *KiroOAuthService) oidcBase(region string) string {
	if strings.TrimSpace(s.oidcBaseURL) != "" {
		return s.oidcBaseURL
	}
	return fmt.Sprintf("https://oidc.%s.amazonaws.com", normalizeKiroRegion(region))
}

func (s *KiroOAuthService) socialBase(region string) string {
	if strings.TrimSpace(s.socialBaseURL) != "" {
		return s.socialBaseURL
	}
	return fmt.Sprintf("https://prod.%s.auth.desktop.kiro.dev", normalizeKiroRegion(region))
}

func canonicalKiroAuthMethod(method string) string {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "builder-id", "builder_id", "builderid", "builder id", "iam", "iam-sso", "iam_sso", "idc", "enterprise":
		return "idc"
	case "social", "github", "google", "google-oauth", "google_oauth":
		return "social"
	case "api_key", "apikey", "api-key":
		return "api_key"
	default:
		return strings.TrimSpace(method)
	}
}

func isKiroInvalidRefreshTokenResponse(statusCode int, payload map[string]any) bool {
	if statusCode != http.StatusBadRequest || payload == nil {
		return false
	}
	code := firstString(payload, "error", "errorCode")
	if strings.EqualFold(code, "invalid_grant") {
		return true
	}
	return strings.Contains(strings.ToLower(kiroPayloadText(payload)), "invalid_grant")
}

func kiroPayloadText(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	case map[string]any:
		parts := make([]string, 0, len(v))
		for key, item := range v {
			parts = append(parts, key, kiroPayloadText(item))
		}
		return strings.Join(parts, " ")
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			parts = append(parts, kiroPayloadText(item))
		}
		return strings.Join(parts, " ")
	default:
		return fmt.Sprint(v)
	}
}

func kiroUpstreamErrorMessage(payload map[string]any) string {
	return firstString(payload,
		"message",
		"error_description",
		"errorDescription",
		"error_message",
		"errorMessage",
		"detail",
		"error",
		"errorCode",
	)
}

func normalizeKiroTokenInfo(payload map[string]any, defaults KiroTokenInfo) *KiroTokenInfo {
	now := time.Now().Unix()
	info := defaults
	if v := firstString(payload, "access_token", "accessToken"); v != "" {
		info.AccessToken = v
	}
	if v := firstString(payload, "refresh_token", "refreshToken"); v != "" {
		info.RefreshToken = v
	}
	if v := firstString(payload, "client_id", "clientId"); v != "" {
		info.ClientID = v
	}
	if v := firstString(payload, "client_secret", "clientSecret"); v != "" {
		info.ClientSecret = v
	}
	if v := firstString(payload, "token_type", "tokenType"); v != "" {
		info.TokenType = v
	}
	if v := firstString(payload, "scope"); v != "" {
		info.Scope = v
	}
	if v := firstString(payload, "region"); v != "" {
		info.Region = v
	}
	if v := firstString(payload, "auth_region", "authRegion"); v != "" {
		info.AuthRegion = v
	}
	if v := firstString(payload, "api_region", "apiRegion"); v != "" {
		info.APIRegion = v
	}
	if v := firstString(payload, "auth_method", "authMethod"); v != "" {
		info.AuthMethod = canonicalKiroAuthMethod(v)
	}
	if v := firstString(payload, "profile_arn", "profileArn"); v != "" {
		info.ProfileARN = v
	}
	if v := firstString(payload, "machine_id", "machineId"); v != "" {
		info.MachineID = normalizeKiroMachineID(v)
	}
	if v := firstString(payload, "email"); v != "" {
		info.Email = v
	}
	if v := firstString(payload, "password"); v != "" {
		info.Password = v
	}
	info.MachineID = normalizeOrDeriveKiroOAuthMachineID(info.MachineID, info.RefreshToken)
	if info.Region == "" {
		info.Region = kiroDefaultRegion
	}
	if info.AuthRegion == "" {
		info.AuthRegion = info.Region
	}
	if info.APIRegion == "" {
		info.APIRegion = info.Region
	}
	info.ExpiresIn = firstInt64(payload, "expires_in", "expiresIn")
	info.ExpiresAt = firstKiroExpiryUnix(payload, "expires_at", "expiresAt")
	if info.ExpiresAt <= 0 && info.ExpiresIn > 0 {
		info.ExpiresAt = now + info.ExpiresIn
	}
	if info.ExpiresIn <= 0 && info.ExpiresAt > now {
		info.ExpiresIn = info.ExpiresAt - now
	}
	if info.TokenType == "" && info.AccessToken != "" {
		info.TokenType = "Bearer"
	}
	return &info
}

func normalizeKiroRegion(region string) string {
	region = strings.TrimSpace(region)
	if region == "" {
		return kiroDefaultRegion
	}
	return region
}

func firstString(payload map[string]any, keys ...string) string {
	for _, key := range keys {
		v, ok := payload[key]
		if !ok || v == nil {
			continue
		}
		switch val := v.(type) {
		case string:
			if strings.TrimSpace(val) != "" {
				return strings.TrimSpace(val)
			}
		case json.Number:
			return val.String()
		case float64:
			return strconv.FormatInt(int64(val), 10)
		case int64:
			return strconv.FormatInt(val, 10)
		case int:
			return strconv.Itoa(val)
		}
	}
	return ""
}

func firstInt64(payload map[string]any, keys ...string) int64 {
	for _, key := range keys {
		v, ok := payload[key]
		if !ok || v == nil {
			continue
		}
		if value, ok := kiroInt64FromValue(v); ok {
			return value
		}
	}
	return 0
}

func firstKiroExpiryUnix(payload map[string]any, keys ...string) int64 {
	for _, key := range keys {
		v, ok := payload[key]
		if !ok || v == nil {
			continue
		}
		if value, ok := kiroInt64FromValue(v); ok {
			return value
		}
		if text, ok := v.(string); ok {
			trimmed := strings.TrimSpace(text)
			if trimmed == "" {
				continue
			}
			if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
				return parsed.Unix()
			}
			if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
				return parsed.Unix()
			}
		}
	}
	return 0
}

func kiroInt64FromValue(v any) (int64, bool) {
	switch val := v.(type) {
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return i, true
		}
		if f, err := strconv.ParseFloat(val.String(), 64); err == nil {
			return int64(f), true
		}
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64); err == nil {
			return i, true
		}
	case float64:
		return int64(val), true
	case int64:
		return val, true
	case int:
		return int64(val), true
	}
	return 0, false
}

func newKiroSessionID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(buf)
}
