package openai

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

// OpenAI OAuth Constants (from CRS project - Codex CLI client)
const (
	// OAuth Client ID for OpenAI (Codex CLI official)
	ClientID = "app_EMoamEEZ73f0CkXaXp7hrann"

	// WebOAuthClientID is the OpenAI Platform web OAuth client.
	WebOAuthClientID = "app_2SKx67EdpoN0G6j64rFvigXD"

	// ChatGPTWebOAuthClientID is the ChatGPT web OAuth client used by chatgpt.com.
	ChatGPTWebOAuthClientID = "app_X8zY6vW2pQ9tR3dE7nK1jL5gH"

	// ExcelWebOAuthClientID is the Excel Platform OAuth client.
	ExcelWebOAuthClientID     = "app_fnr0pYvVwwFDocDumLG3H2Bp"
	ExcelWebOAuthAuthorizeURL = "https://auth.openai.com/api/accounts/authorize"
	ExcelWebOAuthTokenURL     = "https://auth.openai.com/oauth/token?unified=true"
	ExcelWebOAuthRedirectURI  = "https://bps.openai.com/basispoints/extension/360590d7-f8f9-4d88-bf75-0edfe0a4b9f3/auth/callback"
	ExcelWebOAuthScopes       = "openid offline_access email profile organization.read"

	// WebOAuthRedirectURI is the OpenAI Platform web OAuth callback.
	WebOAuthRedirectURI = "https://platform.openai.com/auth/callback"

	// ChatGPTWebOAuthRedirectURI is the ChatGPT web OAuth callback.
	ChatGPTWebOAuthRedirectURI = "https://chatgpt.com/api/auth/callback/openai"

	// OAuth endpoints
	AuthorizeURL = "https://auth.openai.com/oauth/authorize"
	TokenURL     = "https://auth.openai.com/oauth/token"

	// Default redirect URI (can be customized)
	DefaultRedirectURI = "http://localhost:1455/auth/callback"

	// Scopes
	DefaultScopes = "openid profile email offline_access"
	// RefreshScopes - scope for token refresh (without offline_access, aligned with CRS project)
	RefreshScopes = "openid profile email"

	// Session TTL
	SessionTTL = 30 * time.Minute
)

const (
	// OAuthPlatformOpenAI uses OpenAI Codex-compatible OAuth client.
	OAuthPlatformOpenAI = "openai"
)

// OAuthSession stores OAuth flow state for OpenAI
type OAuthSession struct {
	State               string          `json:"state"`
	CodeVerifier        string          `json:"code_verifier"`
	ClientID            string          `json:"client_id,omitempty"`
	ProxyURL            string          `json:"proxy_url,omitempty"`
	RedirectURI         string          `json:"redirect_uri"`
	AccountType         string          `json:"account_type,omitempty"`
	Mode                string          `json:"mode,omitempty"`
	Platform            string          `json:"platform,omitempty"`
	CreatedAt           time.Time       `json:"created_at"`
	OAuthFlow           string          `json:"oauth_flow,omitempty"`
	Nonce               string          `json:"-"`
	AccountID           int64           `json:"account_id,omitempty"`
	AdminID             int64           `json:"-"`
	HostID              string          `json:"-"`
	AgentName           string          `json:"-"`
	CandidateClientIDs  []string        `json:"-"`
	CredentialsSnapshot map[string]any  `json:"-"`
	AccountProxyID      *int64          `json:"-"`
	SIWCCreateShadow    json.RawMessage `json:"-"`
	SIWCParentID        int64           `json:"-"`
	SIWCParentIdentity  string          `json:"-"`
	SIWCParentEmail     string          `json:"-"`
}

// SessionStore manages OAuth sessions in memory
type SessionStore struct {
	mu       sync.RWMutex
	sessions map[string]*OAuthSession
	stopOnce sync.Once
	stopCh   chan struct{}
}

// NewSessionStore creates a new session store
func NewSessionStore() *SessionStore {
	store := &SessionStore{
		sessions: make(map[string]*OAuthSession),
		stopCh:   make(chan struct{}),
	}
	// Start cleanup goroutine
	go store.cleanup()
	return store
}

// Set stores a session
func (s *SessionStore) Set(sessionID string, session *OAuthSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session.OAuthFlow == SIWCFlow {
		if session.AccountID > 0 && len(session.SIWCCreateShadow) == 0 {
			for id, previous := range s.sessions {
				if previous.OAuthFlow == SIWCFlow && previous.AccountID == session.AccountID && len(previous.SIWCCreateShadow) == 0 {
					delete(s.sessions, id)
				}
			}
		}
		s.sessions[sessionID] = cloneSIWCSession(session)
		return
	}
	copy := *session
	copy.CandidateClientIDs = append([]string(nil), session.CandidateClientIDs...)
	s.sessions[sessionID] = &copy
}

// Get retrieves a session
func (s *SessionStore) Get(sessionID string) (*OAuthSession, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	session, ok := s.sessions[sessionID]
	if !ok {
		return nil, false
	}
	// Check if expired
	if sessionExpired(session) {
		return nil, false
	}
	if session.OAuthFlow == SIWCFlow {
		return cloneSIWCSession(session), true
	}
	return session, true
}

// Delete removes a session
func (s *SessionStore) Delete(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, sessionID)
}

// Stop stops the cleanup goroutine
func (s *SessionStore) Stop() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
}

// cleanup removes expired sessions periodically
func (s *SessionStore) cleanup() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			s.mu.Lock()
			for id, session := range s.sessions {
				if sessionExpired(session) {
					delete(s.sessions, id)
				}
			}
			s.mu.Unlock()
		}
	}
}

// GenerateRandomBytes generates cryptographically secure random bytes
func GenerateRandomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := rand.Read(b)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// GenerateState generates a random state string for OAuth
func GenerateState() (string, error) {
	bytes, err := GenerateRandomBytes(32)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

// GenerateSessionID generates a unique session ID
func GenerateSessionID() (string, error) {
	bytes, err := GenerateRandomBytes(16)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

// GenerateCodeVerifier generates a PKCE code verifier (64 bytes -> hex for OpenAI)
// OpenAI uses hex encoding instead of base64url
func GenerateCodeVerifier() (string, error) {
	bytes, err := GenerateRandomBytes(64)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

// GenerateCodeChallenge generates a PKCE code challenge using S256 method
// Uses base64url encoding as per RFC 7636
func GenerateCodeChallenge(verifier string) string {
	hash := sha256.Sum256([]byte(verifier))
	return base64URLEncode(hash[:])
}

// base64URLEncode encodes bytes to base64url without padding
func base64URLEncode(data []byte) string {
	encoded := base64.URLEncoding.EncodeToString(data)
	// Remove padding
	return strings.TrimRight(encoded, "=")
}

// BuildAuthorizationURL builds the OpenAI OAuth authorization URL
func BuildAuthorizationURL(state, codeChallenge, redirectURI string) string {
	return BuildAuthorizationURLForPlatform(state, codeChallenge, redirectURI, OAuthPlatformOpenAI)
}

// BuildAuthorizationURLForPlatform builds authorization URL by platform.
func BuildAuthorizationURLForPlatform(state, codeChallenge, redirectURI, platform string) string {
	authURL, err := BuildAuthorizationURLForContext(AuthorizationURLContext{
		Platform:      platform,
		State:         state,
		CodeChallenge: codeChallenge,
		RedirectURI:   redirectURI,
	})
	if err != nil {
		return ""
	}
	return authURL
}

// AuthorizationURLContext contains authorization URL routing context.
type AuthorizationURLContext struct {
	Platform      string
	AccountType   string
	Mode          string
	ClientID      string
	State         string
	CodeChallenge string
	RedirectURI   string
}

// BuildAuthorizationURLForContext builds authorization URL by platform/account type context.
func BuildAuthorizationURLForContext(ctx AuthorizationURLContext) (string, error) {
	redirectURI := ctx.RedirectURI
	if redirectURI == "" {
		redirectURI = DefaultRedirectURIByContextAndClientID(ctx.Platform, ctx.AccountType, ctx.Mode, ctx.ClientID)
	}

	clientID, codexFlow := OAuthClientConfigByContextAndClientID(ctx.Platform, ctx.AccountType, ctx.Mode, ctx.ClientID)

	params := url.Values{}
	params.Set("response_type", "code")
	params.Set("client_id", clientID)
	params.Set("redirect_uri", redirectURI)
	params.Set("scope", DefaultScopes)
	params.Set("state", ctx.State)
	params.Set("code_challenge", ctx.CodeChallenge)
	params.Set("code_challenge_method", "S256")
	if clientID == ExcelWebOAuthClientID {
		params.Set("scope", ExcelWebOAuthScopes)
		params.Set("audience", "https://api.openai.com/v1")
		params.Set("platform", "PC")
		return fmt.Sprintf("%s?%s", ExcelWebOAuthAuthorizeURL, params.Encode()), nil
	}

	// OpenAI specific parameters
	params.Set("id_token_add_organizations", "true")
	if codexFlow {
		params.Set("codex_cli_simplified_flow", "true")
	}

	return fmt.Sprintf("%s?%s", AuthorizeURL, params.Encode()), nil
}

// OAuthClientConfigByPlatform returns oauth client_id and whether codex simplified flow should be enabled.
func OAuthClientConfigByPlatform(platform string) (clientID string, codexFlow bool) {
	return OAuthClientConfigByContext(platform, "", "")
}

// NormalizeWebOAuthClientID normalizes supported web OAuth client IDs.
func NormalizeWebOAuthClientID(clientID string) string {
	switch strings.TrimSpace(clientID) {
	case ExcelWebOAuthClientID:
		return ExcelWebOAuthClientID
	case ChatGPTWebOAuthClientID:
		return ChatGPTWebOAuthClientID
	case WebOAuthClientID, "":
		return WebOAuthClientID
	default:
		return WebOAuthClientID
	}
}

// OAuthClientConfigByContext returns oauth client_id and whether codex simplified flow should be enabled.
func OAuthClientConfigByContext(platform, accountType, mode string) (clientID string, codexFlow bool) {
	return OAuthClientConfigByContextAndClientID(platform, accountType, mode, "")
}

// OAuthClientConfigByContextAndClientID returns oauth client_id and whether codex simplified flow should be enabled.
func OAuthClientConfigByContextAndClientID(platform, accountType, mode, clientID string) (string, bool) {
	if isOpenAIWebOAuthAccountType(accountType) {
		return NormalizeWebOAuthClientID(clientID), false
	}
	return ClientID, true
}

// DefaultRedirectURIByContext returns the default redirect URI for an OAuth context.
func DefaultRedirectURIByContext(platform, accountType, mode string) string {
	return DefaultRedirectURIByContextAndClientID(platform, accountType, mode, "")
}

// DefaultRedirectURIByContextAndClientID returns the default redirect URI for an OAuth context and client ID.
func DefaultRedirectURIByContextAndClientID(platform, accountType, mode, clientID string) string {
	if isOpenAIWebOAuthAccountType(accountType) {
		switch NormalizeWebOAuthClientID(clientID) {
		case ExcelWebOAuthClientID:
			return ExcelWebOAuthRedirectURI
		case ChatGPTWebOAuthClientID:
			return ChatGPTWebOAuthRedirectURI
		}
		return WebOAuthRedirectURI
	}
	return DefaultRedirectURI
}

// WebOAuthClientAllowsRefresh reports whether a web OAuth client supports refresh-token refresh.
func WebOAuthClientAllowsRefresh(clientID string) bool {
	normalized := NormalizeWebOAuthClientID(clientID)
	return normalized == WebOAuthClientID || normalized == ExcelWebOAuthClientID
}

func isOpenAIWebOAuthAccountType(accountType string) bool {
	switch strings.ToLower(strings.TrimSpace(accountType)) {
	case "web":
		return true
	default:
		return false
	}
}

// TokenRequest represents the token exchange request body
type TokenRequest struct {
	GrantType    string `json:"grant_type"`
	ClientID     string `json:"client_id"`
	Code         string `json:"code"`
	RedirectURI  string `json:"redirect_uri"`
	CodeVerifier string `json:"code_verifier"`
}

// TokenResponse represents the token response from OpenAI OAuth
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	IDToken      string `json:"id_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token,omitempty"`
	Scope        string `json:"scope,omitempty"`
}

// RefreshTokenRequest represents the refresh token request
type RefreshTokenRequest struct {
	GrantType    string `json:"grant_type"`
	RefreshToken string `json:"refresh_token"`
	ClientID     string `json:"client_id"`
	Scope        string `json:"scope"`
}

// IDTokenClaims represents the claims from OpenAI ID Token
type IDTokenClaims struct {
	// Standard claims
	Sub           string   `json:"sub"`
	Email         string   `json:"email"`
	EmailVerified bool     `json:"email_verified"`
	Iss           string   `json:"iss"`
	Aud           []string `json:"aud"` // OpenAI returns aud as an array
	Exp           int64    `json:"exp"`
	Iat           int64    `json:"iat"`

	// OpenAI specific claims (nested under https://api.openai.com/auth)
	OpenAIAuth    *OpenAIAuthClaims `json:"https://api.openai.com/auth,omitempty"`
	OpenAIProfile *struct {
		Email string `json:"email"`
	} `json:"https://api.openai.com/profile,omitempty"`
}

// OpenAIAuthClaims represents the OpenAI specific auth claims
type OpenAIAuthClaims struct {
	ChatGPTAccountID               string              `json:"chatgpt_account_id"`
	ChatGPTUserID                  string              `json:"chatgpt_user_id"`
	ChatGPTPlanType                string              `json:"chatgpt_plan_type"`
	ChatGPTSubscriptionActiveUntil string              `json:"chatgpt_subscription_active_until"`
	UserID                         string              `json:"user_id"`
	POID                           string              `json:"poid"` // organization ID in access_token JWT
	Organizations                  []OrganizationClaim `json:"organizations"`
}

// OrganizationClaim represents an organization in the ID Token
type OrganizationClaim struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Title     string `json:"title"`
	IsDefault bool   `json:"is_default"`
}

// BuildTokenRequest creates a token exchange request for OpenAI
func BuildTokenRequest(code, codeVerifier, redirectURI string) *TokenRequest {
	if redirectURI == "" {
		redirectURI = DefaultRedirectURI
	}
	return &TokenRequest{
		GrantType:    "authorization_code",
		ClientID:     ClientID,
		Code:         code,
		RedirectURI:  redirectURI,
		CodeVerifier: codeVerifier,
	}
}

// BuildRefreshTokenRequest creates a refresh token request for OpenAI
func BuildRefreshTokenRequest(refreshToken string) *RefreshTokenRequest {
	return &RefreshTokenRequest{
		GrantType:    "refresh_token",
		RefreshToken: refreshToken,
		ClientID:     ClientID,
		Scope:        RefreshScopes,
	}
}

// ToFormData converts TokenRequest to URL-encoded form data
func (r *TokenRequest) ToFormData() string {
	params := url.Values{}
	params.Set("grant_type", r.GrantType)
	params.Set("client_id", r.ClientID)
	params.Set("code", r.Code)
	params.Set("redirect_uri", r.RedirectURI)
	params.Set("code_verifier", r.CodeVerifier)
	return params.Encode()
}

// ToFormData converts RefreshTokenRequest to URL-encoded form data
func (r *RefreshTokenRequest) ToFormData() string {
	params := url.Values{}
	params.Set("grant_type", r.GrantType)
	params.Set("client_id", r.ClientID)
	params.Set("refresh_token", r.RefreshToken)
	params.Set("scope", r.Scope)
	return params.Encode()
}

// DecodeIDToken decodes the ID Token JWT payload without validating expiration.
// Use this for best-effort extraction (e.g., during data import) where the token may be expired.
func DecodeIDToken(idToken string) (*IDTokenClaims, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("invalid JWT format: expected 3 parts, got %d", len(parts))
	}

	// Decode payload (second part)
	payload := parts[1]
	// Add padding if necessary
	switch len(payload) % 4 {
	case 2:
		payload += "=="
	case 3:
		payload += "="
	}

	decoded, err := base64.URLEncoding.DecodeString(payload)
	if err != nil {
		// Try standard encoding
		decoded, err = base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return nil, fmt.Errorf("failed to decode JWT payload: %w", err)
		}
	}

	var claims IDTokenClaims
	if err := json.Unmarshal(decoded, &claims); err != nil {
		return nil, fmt.Errorf("failed to parse JWT claims: %w", err)
	}

	return &claims, nil
}

// ParseIDToken parses the ID Token JWT and extracts claims.
// 注意：当前仅解码 payload 并校验 exp，未验证 JWT 签名。
// 生产环境如需用 ID Token 做授权决策，应通过 OpenAI 的 JWKS 端点验证签名：
//
//	https://auth.openai.com/.well-known/jwks.json
func ParseIDToken(idToken string) (*IDTokenClaims, error) {
	claims, err := DecodeIDToken(idToken)
	if err != nil {
		return nil, err
	}

	// 校验 ID Token 是否已过期（允许 2 分钟时钟偏差，防止因服务器时钟略有差异误判刚颁发的令牌）
	const clockSkewTolerance = 120 // 秒
	now := time.Now().Unix()
	if claims.Exp > 0 && now > claims.Exp+clockSkewTolerance {
		return nil, fmt.Errorf("id_token has expired (exp: %d, now: %d, skew_tolerance: %ds)", claims.Exp, now, clockSkewTolerance)
	}

	return claims, nil
}

// UserInfo represents user information extracted from ID Token claims.
type UserInfo struct {
	Email                 string
	ChatGPTAccountID      string
	ChatGPTUserID         string
	PlanType              string
	SubscriptionExpiresAt string
	UserID                string
	OrganizationID        string
	Organizations         []OrganizationClaim
}

// GetUserInfo extracts user info from ID Token claims
func (c *IDTokenClaims) GetUserInfo() *UserInfo {
	info := &UserInfo{
		Email: c.Email,
	}

	if strings.TrimSpace(info.Email) == "" && c.OpenAIProfile != nil {
		info.Email = c.OpenAIProfile.Email
	}

	if c.OpenAIAuth != nil {
		info.ChatGPTAccountID = c.OpenAIAuth.ChatGPTAccountID
		info.ChatGPTUserID = c.OpenAIAuth.ChatGPTUserID
		info.PlanType = c.OpenAIAuth.ChatGPTPlanType
		info.SubscriptionExpiresAt = c.OpenAIAuth.ChatGPTSubscriptionActiveUntil
		info.UserID = c.OpenAIAuth.UserID
		info.Organizations = c.OpenAIAuth.Organizations

		// Get default organization ID
		for _, org := range c.OpenAIAuth.Organizations {
			if org.IsDefault {
				info.OrganizationID = org.ID
				break
			}
		}
		// If no default, use first org
		if info.OrganizationID == "" && len(c.OpenAIAuth.Organizations) > 0 {
			info.OrganizationID = c.OpenAIAuth.Organizations[0].ID
		}
	}

	return info
}
