package service

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

const openAIOAuthTokenEndpoint = "https://auth.openai.com/oauth/token"

// OpenAIOAuthService handles OpenAI OAuth authentication flows
type OpenAIOAuthService struct {
	sessionStore         *openai.SessionStore
	proxyRepo            ProxyRepository
	proxyResolver        *ProxyResolver
	oauthClient          OpenAIOAuthClient
	identityVerifier     openAIOAuthIdentityVerifier
	identityGrantCache   GeminiTokenCache
	privacyClientFactory PrivacyClientFactory // 用于调用 chatgpt.com/backend-api（ImpersonateChrome）
	siwcClient           SIWCOAuthClient
	siwcAccountCreator   siwcAccountCreator
	siwcAccountRepo      AccountRepository
	siwcSettingRepo      SettingRepository
	siwcTokenCache       GeminiTokenCache
	siwcRefreshAPI       *OAuthRefreshAPI
}

// NewOpenAIOAuthService creates a new OpenAI OAuth service
func NewOpenAIOAuthService(proxyRepo ProxyRepository, oauthClient OpenAIOAuthClient) *OpenAIOAuthService {
	verifier := openai.NewSIWCClient()
	return &OpenAIOAuthService{
		sessionStore:     openai.NewSessionStore(),
		proxyRepo:        proxyRepo,
		oauthClient:      oauthClient,
		identityVerifier: verifier,
		siwcClient:       verifier,
	}
}

// SetPrivacyClientFactory 注入 ImpersonateChrome 客户端工厂，
// 用于调用 chatgpt.com/backend-api 获取账号信息（plan_type 等）。
func (s *OpenAIOAuthService) SetPrivacyClientFactory(factory PrivacyClientFactory) {
	s.privacyClientFactory = factory
}

func (s *OpenAIOAuthService) SetProxyResolver(resolver *ProxyResolver) {
	s.proxyResolver = resolver
}

func (s *OpenAIOAuthService) ResolveProxyIDURL(ctx context.Context, proxyID *int64, targetURL string) (string, error) {
	if proxyID == nil || s == nil || s.proxyRepo == nil {
		return "", nil
	}
	proxy, err := s.proxyRepo.GetByID(ctx, *proxyID)
	if err != nil || proxy == nil {
		return "", err
	}
	return ResolveAccountProxyURL(ctx, s.proxyResolver, &Account{ProxyID: proxyID, Proxy: proxy}, targetURL)
}

// FetchDefaultChatGPTAccountID performs only the best-effort account identity query.
func (s *OpenAIOAuthService) FetchDefaultChatGPTAccountID(ctx context.Context, accessToken string, account *Account) string {
	if info := s.FetchChatGPTAccountInfo(ctx, accessToken, "", account); info != nil {
		return strings.TrimSpace(info.AccountID)
	}
	return ""
}

// FetchChatGPTAccountInfo queries account metadata without privacy or subscription changes.
// A known accountID must match; otherwise only the default or unique explicit account is selected.
// An unresolved selected proxy skips the query rather than falling back to direct access.
func (s *OpenAIOAuthService) FetchChatGPTAccountInfo(ctx context.Context, accessToken, accountID string, account *Account) *ChatGPTAccountInfo {
	if account.IsOpenAISiwc() {
		return nil
	}
	if s == nil || s.privacyClientFactory == nil || strings.TrimSpace(accessToken) == "" {
		return nil
	}
	route := Account{}
	if account != nil {
		route = *account
	}
	if route.ProxyID != nil {
		if s.proxyRepo == nil {
			return nil
		}
		proxy, err := s.proxyRepo.GetByID(ctx, *route.ProxyID)
		if err != nil || proxy == nil {
			return nil
		}
		route.Proxy = proxy
	}
	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, &route, chatGPTAccountsCheckURL)
	if err != nil {
		return nil
	}
	return fetchChatGPTAccountInfoWithSelection(ctx, s.privacyClientFactory, accessToken, proxyURL, strings.TrimSpace(accountID), true)
}

// OpenAIAuthURLResult contains the authorization URL and session info
type OpenAIAuthURLResult struct {
	AuthURL     string `json:"auth_url"`
	SessionID   string `json:"session_id"`
	ClientID    string `json:"client_id,omitempty"`
	RedirectURI string `json:"redirect_uri,omitempty"`
	OAuthFlow   string `json:"oauth_flow,omitempty"`
	AccountID   int64  `json:"account_id,omitempty"`
	AgentName   string `json:"agent_name,omitempty"`
	ProxyURL    string `json:"-"`
}

type OpenAIAuthURLInput struct {
	ProxyID                 *int64
	RedirectURI             string
	Platform                string
	AccountType             string
	Mode                    string
	ClientID                string
	OAuthFlow               string
	AccountID               int64
	AdminID                 int64
	CreateShadow            *SIWCCreateShadowInput
	siwcLoginEmail          string
	siwcLoginParentIdentity string
}

// GenerateAuthURL generates an OpenAI OAuth authorization URL
func (s *OpenAIOAuthService) GenerateAuthURL(ctx context.Context, proxyID *int64, redirectURI, platform string) (*OpenAIAuthURLResult, error) {
	return s.GenerateAuthURLForContext(ctx, OpenAIAuthURLInput{ProxyID: proxyID, RedirectURI: redirectURI, Platform: platform})
}

// GenerateAuthURLForContext generates an OpenAI OAuth authorization URL with account context.
func (s *OpenAIOAuthService) GenerateAuthURLForContext(ctx context.Context, input OpenAIAuthURLInput) (*OpenAIAuthURLResult, error) {
	flow, flowErr := NormalizeOpenAIOAuthFlow(input.OAuthFlow)
	if flowErr != nil {
		return nil, flowErr
	}
	input.OAuthFlow = flow
	if flow == openai.SIWCFlow {
		return s.generateSIWCAuthURL(ctx, input)
	}
	if input.CreateShadow != nil {
		return nil, siwcBadRequest("FLOW_MISMATCH", "SIWC account creation requires oauth_flow=siwc")
	}
	if err := s.ValidateLegacyOAuthContext(ctx, input.OAuthFlow, input.AccountID, input.ClientID); err != nil {
		return nil, err
	}
	// Generate PKCE values
	state, err := openai.GenerateState()
	if err != nil {
		return nil, infraerrors.Newf(http.StatusInternalServerError, "OPENAI_OAUTH_STATE_FAILED", "failed to generate state: %v", err)
	}

	codeVerifier, err := openai.GenerateCodeVerifier()
	if err != nil {
		return nil, infraerrors.Newf(http.StatusInternalServerError, "OPENAI_OAUTH_VERIFIER_FAILED", "failed to generate code verifier: %v", err)
	}

	codeChallenge := openai.GenerateCodeChallenge(codeVerifier)

	// Generate session ID
	sessionID, err := openai.GenerateSessionID()

	if err != nil {
		return nil, infraerrors.Newf(http.StatusInternalServerError, "OPENAI_OAUTH_SESSION_FAILED", "failed to generate session ID: %v", err)
	}

	// Resolve the proxy member used by the later token exchange.
	proxyURL, err := s.ResolveProxyIDURL(ctx, input.ProxyID, openAIOAuthTokenEndpoint)
	if err != nil {
		return nil, infraerrors.Newf(http.StatusBadRequest, "OPENAI_OAUTH_PROXY_NOT_FOUND", "proxy not found: %v", err)
	}

	normalizedPlatform := normalizeOpenAIOAuthPlatform(input.Platform)
	accountType := strings.TrimSpace(input.AccountType)
	mode := strings.TrimSpace(input.Mode)

	clientID, _ := openai.OAuthClientConfigByContextAndClientID(normalizedPlatform, accountType, mode, input.ClientID)
	if clientID == openai.ExcelWebOAuthClientID {
		state = "bps." + state + ".PC"
	}
	// Use default redirect URI for the selected OAuth context if not specified.
	redirectURI := input.RedirectURI
	if redirectURI == "" {
		redirectURI = openai.DefaultRedirectURIByContextAndClientID(normalizedPlatform, accountType, mode, clientID)
	}

	// Store session
	session := &openai.OAuthSession{
		State:        state,
		CodeVerifier: codeVerifier,
		ClientID:     clientID,
		RedirectURI:  redirectURI,
		ProxyURL:     proxyURL,
		AccountType:  accountType,
		Mode:         mode,
		Platform:     normalizedPlatform,
		CreatedAt:    time.Now(),
	}

	s.sessionStore.Set(sessionID, session)

	// Build authorization URL
	authURL, err := openai.BuildAuthorizationURLForContext(openai.AuthorizationURLContext{
		Platform:      normalizedPlatform,
		AccountType:   accountType,
		Mode:          mode,
		ClientID:      clientID,
		State:         state,
		CodeChallenge: codeChallenge,
		RedirectURI:   redirectURI,
	})
	if err != nil {
		return nil, infraerrors.Newf(http.StatusInternalServerError, "OPENAI_OAUTH_AUTH_URL_FAILED", "failed to build authorization URL: %v", err)
	}

	return &OpenAIAuthURLResult{
		AuthURL:     authURL,
		SessionID:   sessionID,
		ClientID:    clientID,
		RedirectURI: redirectURI,
	}, nil
}

// OpenAIExchangeCodeInput represents the input for code exchange
type OpenAIExchangeCodeInput struct {
	SessionID          string
	Code               string
	State              string
	RedirectURI        string
	ProxyID            *int64
	ClientID           string
	OAuthFlow          string
	CallbackURL        string
	AccountID          int64
	AdminID            int64
	CandidateClientIDs []string
	LoginCredentials   map[string]any `json:"-"`
}

// OpenAITokenInfo represents the token information for OpenAI
type OpenAITokenInfo struct {
	AccessToken           string `json:"access_token"`
	RefreshToken          string `json:"refresh_token"`
	IDToken               string `json:"id_token,omitempty"`
	ExpiresIn             int64  `json:"expires_in"`
	ExpiresAt             int64  `json:"expires_at"`
	ClientID              string `json:"client_id,omitempty"`
	AuthMode              string `json:"auth_mode,omitempty"`
	Email                 string `json:"email,omitempty"`
	ChatGPTAccountID      string `json:"chatgpt_account_id,omitempty"`
	ChatGPTUserID         string `json:"chatgpt_user_id,omitempty"`
	ChatGPTAccountFedRAMP bool   `json:"chatgpt_account_is_fedramp,omitempty"`
	OrganizationID        string `json:"organization_id,omitempty"`
	PlanType              string `json:"plan_type,omitempty"`
	SubscriptionExpiresAt string `json:"subscription_expires_at,omitempty"`
	PrivacyMode           string `json:"privacy_mode,omitempty"`
	verifiedEmail         string
	verifiedRefreshToken  string
}

// ExchangeCodeWithSession exchanges an authorization code using a stored OAuth session.
func (s *OpenAIOAuthService) ExchangeCodeWithSession(ctx context.Context, sessionID string, code string, state string, proxyURL string) (*OpenAITokenInfo, error) {
	return s.exchangeCodeWithProxyOverride(ctx, &OpenAIExchangeCodeInput{SessionID: sessionID, Code: code, State: state}, proxyURL, false)
}

// ExchangeCode exchanges authorization code for tokens
func (s *OpenAIOAuthService) ExchangeCode(ctx context.Context, input *OpenAIExchangeCodeInput) (*OpenAITokenInfo, error) {
	return s.exchangeCodeWithProxyOverride(ctx, input, "", true)
}

func (s *OpenAIOAuthService) exchangeCodeWithProxyOverride(ctx context.Context, input *OpenAIExchangeCodeInput, proxyURLOverride string, allowInputProxyID bool) (*OpenAITokenInfo, error) {
	if input == nil {
		return nil, infraerrors.BadRequest("OPENAI_OAUTH_INPUT_REQUIRED", "OAuth exchange input is required")
	}
	if err := s.ValidateLegacyOAuthContext(ctx, input.OAuthFlow, input.AccountID, input.ClientID); err != nil {
		return nil, err
	}
	// Get session
	session, ok := s.sessionStore.Get(input.SessionID)
	if !ok {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_OAUTH_SESSION_NOT_FOUND", "session not found or expired")
	}
	if session.OAuthFlow == openai.SIWCFlow || input.OAuthFlow == openai.SIWCFlow {
		return nil, infraerrors.BadRequest("OPENAI_SIWC_BOUND_ACCOUNT_REQUIRED", "complete SIWC authorization through its bound account")
	}
	if input.State == "" {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_OAUTH_STATE_REQUIRED", "oauth state is required")
	}
	if subtle.ConstantTimeCompare([]byte(input.State), []byte(session.State)) != 1 {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_OAUTH_INVALID_STATE", "invalid oauth state")
	}

	// Bind the token exchange to the callback used by the authorization request.
	redirectURI := session.RedirectURI
	if requested := strings.TrimSpace(input.RedirectURI); requested != "" && requested != redirectURI {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_OAUTH_REDIRECT_URI_MISMATCH", "oauth redirect_uri does not match the authorization session")
	}

	// Get proxy URL: prefer explicit override/input.ProxyID, fallback to session.ProxyURL.
	proxyURL := session.ProxyURL
	if strings.TrimSpace(proxyURLOverride) != "" {
		proxyURL = strings.TrimSpace(proxyURLOverride)
	} else if allowInputProxyID && input.ProxyID != nil {
		resolvedProxyURL, err := s.ResolveProxyIDURL(ctx, input.ProxyID, openAIOAuthTokenEndpoint)
		if err != nil {
			return nil, infraerrors.Newf(http.StatusBadRequest, "OPENAI_OAUTH_PROXY_NOT_FOUND", "proxy not found: %v", err)
		}
		proxyURL = resolvedProxyURL
	}

	clientID := strings.TrimSpace(session.ClientID)
	if clientID == "" {
		clientID = openai.ClientID
	}
	if requested := strings.TrimSpace(input.ClientID); requested != "" && requested != clientID {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_OAUTH_CLIENT_MISMATCH", "oauth client_id does not match the authorization session")
	}

	// Exchange code for token
	emitOpenAICodexOAuthPhase(ctx, "exchange_code", "Exchanging authorization code")
	tokenResp, err := s.oauthClient.ExchangeCode(ctx, input.Code, session.CodeVerifier, redirectURI, proxyURL, clientID)
	if err != nil {
		return nil, err
	}

	emitOpenAICodexOAuthPhase(ctx, "verify_identity", "Verifying authorization identity")
	// Parse ID token to get user info
	var userInfo *openai.UserInfo
	if tokenResp.IDToken != "" {
		claims, parseErr := openai.ParseIDToken(tokenResp.IDToken)
		if parseErr != nil {
			slog.Warn("openai_oauth_id_token_parse_failed", "error", parseErr)
		} else {
			userInfo = claims.GetUserInfo()
		}
	}

	// Delete session after successful exchange
	s.sessionStore.Delete(input.SessionID)

	tokenInfo := &OpenAITokenInfo{
		AccessToken:  tokenResp.AccessToken,
		RefreshToken: tokenResp.RefreshToken,
		IDToken:      tokenResp.IDToken,
		ExpiresIn:    int64(tokenResp.ExpiresIn),
		ExpiresAt:    time.Now().Unix() + int64(tokenResp.ExpiresIn),
		ClientID:     clientID,
	}

	if userInfo != nil {
		tokenInfo.Email = userInfo.Email
		tokenInfo.ChatGPTAccountID = userInfo.ChatGPTAccountID
		tokenInfo.ChatGPTUserID = userInfo.ChatGPTUserID
		tokenInfo.OrganizationID = userInfo.OrganizationID
		tokenInfo.PlanType = userInfo.PlanType
		tokenInfo.SubscriptionExpiresAt = userInfo.SubscriptionExpiresAt
	}

	s.verifyAuthorizedEmail(ctx, tokenInfo, clientID, proxyURL)
	s.enrichTokenInfo(ctx, tokenInfo, proxyURL)

	return tokenInfo, nil
}

// RefreshToken refreshes an OpenAI OAuth token
func (s *OpenAIOAuthService) RefreshToken(ctx context.Context, refreshToken string, proxyURL string) (*OpenAITokenInfo, error) {
	return s.RefreshTokenWithClientID(ctx, refreshToken, proxyURL, "")
}

// RefreshTokenWithClientID refreshes an OpenAI OAuth token with optional client_id.
func (s *OpenAIOAuthService) RefreshTokenWithClientID(ctx context.Context, refreshToken string, proxyURL string, clientID string) (*OpenAITokenInfo, error) {
	if err := s.ValidateLegacyOAuthContext(ctx, "", 0, clientID); err != nil {
		return nil, err
	}
	tokenResp, err := s.oauthClient.RefreshTokenWithClientID(ctx, refreshToken, proxyURL, clientID)
	if err != nil {
		return nil, normalizeOpenAIRefreshError(err)
	}
	if err := validateOpenAIRefreshedAccessTokenClient(tokenResp.AccessToken, clientID); err != nil {
		return nil, err
	}

	// Parse ID token to get user info
	var userInfo *openai.UserInfo
	if tokenResp.IDToken != "" {
		claims, parseErr := openai.ParseIDToken(tokenResp.IDToken)
		if parseErr != nil {
			slog.Warn("openai_oauth_id_token_parse_failed", "error", parseErr)
		} else {
			userInfo = claims.GetUserInfo()
		}
	}

	tokenInfo := &OpenAITokenInfo{
		AccessToken:  tokenResp.AccessToken,
		RefreshToken: tokenResp.RefreshToken,
		IDToken:      tokenResp.IDToken,
		ExpiresIn:    int64(tokenResp.ExpiresIn),
		ExpiresAt:    time.Now().Unix() + int64(tokenResp.ExpiresIn),
	}
	if trimmed := strings.TrimSpace(clientID); trimmed != "" {
		tokenInfo.ClientID = trimmed
	}

	if userInfo != nil {
		tokenInfo.Email = userInfo.Email
		tokenInfo.ChatGPTAccountID = userInfo.ChatGPTAccountID
		tokenInfo.ChatGPTUserID = userInfo.ChatGPTUserID
		tokenInfo.OrganizationID = userInfo.OrganizationID
		tokenInfo.PlanType = userInfo.PlanType
		tokenInfo.SubscriptionExpiresAt = userInfo.SubscriptionExpiresAt
	}

	identityClientID := strings.TrimSpace(clientID)
	if identityClientID == "" {
		identityClientID = openai.ClientID
	}
	s.verifyAuthorizedEmail(ctx, tokenInfo, identityClientID, proxyURL)
	s.enrichTokenInfo(ctx, tokenInfo, proxyURL)

	return tokenInfo, nil
}

// validateOpenAIRefreshedAccessTokenClient checks routing metadata, not JWT authenticity.
// Opaque tokens and tokens without client metadata retain their existing behavior.
func validateOpenAIRefreshedAccessTokenClient(token, expectedClient string) error {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return nil
	}
	var claims struct {
		ClientID string `json:"client_id"`
	}
	if json.Unmarshal(payload, &claims) != nil || strings.TrimSpace(claims.ClientID) == "" {
		return nil
	}
	expectedClient = strings.TrimSpace(expectedClient)
	if expectedClient == "" {
		expectedClient = openai.ClientID
	}
	if strings.TrimSpace(claims.ClientID) != expectedClient {
		return infraerrors.BadRequest("OPENAI_OAUTH_CLIENT_MISMATCH", "返回的 access_token 客户端与所选 OAuth client 不一致，请使用匹配的客户端重新授权")
	}
	return nil
}

// fillOpenAITokenMetadata fills fields only from the same identity and subscription.
func fillOpenAITokenMetadata(tokenInfo *OpenAITokenInfo, info *openai.UserInfo) {
	if info == nil ||
		(tokenInfo.ChatGPTAccountID != "" && info.ChatGPTAccountID != "" && tokenInfo.ChatGPTAccountID != info.ChatGPTAccountID) ||
		(tokenInfo.ChatGPTUserID != "" && info.ChatGPTUserID != "" && tokenInfo.ChatGPTUserID != info.ChatGPTUserID) ||
		(tokenInfo.Email != "" && info.Email != "" && !strings.EqualFold(tokenInfo.Email, info.Email)) {
		return
	}
	if tokenInfo.PlanType == "" || info.PlanType == "" || tokenInfo.PlanType == info.PlanType {
		setStringIfEmpty(&tokenInfo.SubscriptionExpiresAt, info.SubscriptionExpiresAt)
	}
	setStringIfEmpty(&tokenInfo.PlanType, info.PlanType)
	setStringIfEmpty(&tokenInfo.Email, info.Email)
	setStringIfEmpty(&tokenInfo.ChatGPTAccountID, info.ChatGPTAccountID)
	setStringIfEmpty(&tokenInfo.ChatGPTUserID, info.ChatGPTUserID)
	setStringIfEmpty(&tokenInfo.OrganizationID, info.OrganizationID)
}

// enrichTokenInfo 通过 ChatGPT backend-api 补全 tokenInfo 并设置隐私（best-effort）。
// 从 accounts/check 获取最新 plan_type、subscription_expires_at、email，
// 然后尝试关闭训练数据共享。适用于所有获取/刷新 token 的路径。
func (s *OpenAIOAuthService) enrichTokenInfo(ctx context.Context, tokenInfo *OpenAITokenInfo, proxyURL string) {
	// Existing structured fields, ID-token claims, then access-token claims.
	// Decoding upstream metadata is not JWT authentication; exp is token validity only.
	if claims, err := openai.ParseIDToken(tokenInfo.IDToken); err == nil && claims != nil {
		fillOpenAITokenMetadata(tokenInfo, claims.GetUserInfo())
	}
	if claims, err := openai.DecodeIDToken(tokenInfo.AccessToken); err == nil && claims != nil {
		fillOpenAITokenMetadata(tokenInfo, claims.GetUserInfo())
	}
	if tokenInfo.ClientID == openai.ExcelWebOAuthClientID {
		// Excel tokens authorize BPS, not ChatGPT backend-api.
		return
	}
	if tokenInfo.AccessToken == "" || s.privacyClientFactory == nil {
		return
	}

	// 从 access_token JWT 中提取 orgID（poid），用于匹配正确的账号
	orgID := tokenInfo.OrganizationID
	if orgID == "" {
		if atClaims, err := openai.DecodeIDToken(tokenInfo.AccessToken); err == nil && atClaims.OpenAIAuth != nil {
			orgID = atClaims.OpenAIAuth.POID
		}
	}
	// accounts/check 命中的记录不属于个人账号时，必须改用个人订阅端点拿到期时间，
	// 否则会把 workspace 权益的 expires_at 当成个人订阅到期日展示。
	forcePersonalSubscriptionLookup := false
	fillPlatformAccountID := tokenInfo.ClientID == openai.WebOAuthClientID && strings.TrimSpace(tokenInfo.ChatGPTAccountID) == ""
	var accountInfo *ChatGPTAccountInfo
	emitOpenAICodexOAuthPhase(ctx, "check_account", "Checking account details")
	if fillPlatformAccountID {
		accountInfo = fetchChatGPTDefaultAccountInfo(ctx, s.privacyClientFactory, tokenInfo.AccessToken, proxyURL)
	} else {
		accountInfo = fetchChatGPTAccountInfo(ctx, s.privacyClientFactory, tokenInfo.AccessToken, proxyURL, orgID)
	}
	if info := accountInfo; info != nil {
		if fillPlatformAccountID {
			tokenInfo.ChatGPTAccountID = info.AccountID
		}
		// chatgpt_plan_type from the grant is the canonical personal-plan value.
		// accounts/check is a multi-account/workspace endpoint; inactive team or
		// business workspaces can otherwise overwrite Pro/Free with internal
		// workspace billing plan names such as self_serve_business_usage_based.
		appliedAccountInfoPlanType := shouldApplyChatGPTAccountInfoPlanType(tokenInfo.PlanType, info.PlanType)
		if appliedAccountInfoPlanType {
			tokenInfo.PlanType = info.PlanType
		}
		// plan_type 与 subscription_expires_at 必须描述同一份订阅。套餐取自
		// accounts/check 时，到期时间跟着取同一条记录；套餐保留了 JWT 里的个人值时，
		// 只有该记录确实就是个人账号才能用它的 entitlement.expires_at——poid 指向的
		// 默认 Personal workspace 与 chatgpt_account_id 可以是两个不同的标识，
		// 混用会显示成「个人 Pro + workspace 到期时间」。
		if tokenInfo.SubscriptionExpiresAt == "" && info.SubscriptionExpiresAt != "" {
			if appliedAccountInfoPlanType || (chatGPTAccountInfoBelongsToTokenAccount(tokenInfo, info) && (info.PlanType == "" || tokenInfo.PlanType == info.PlanType)) {
				tokenInfo.SubscriptionExpiresAt = info.SubscriptionExpiresAt
			} else {
				forcePersonalSubscriptionLookup = true
			}
		}
		if tokenInfo.Email == "" && info.Email != "" {
			tokenInfo.Email = info.Email
		}
	}
	if forcePersonalSubscriptionLookup || strings.TrimSpace(tokenInfo.SubscriptionExpiresAt) == "" {
		accountID := resolveChatGPTSubscriptionAccountID(tokenInfo, orgID)
		if fillPlatformAccountID {
			// Missing Platform identity must not fall back to an organization or
			// an unrelated account when default-account selection was inconclusive.
			accountID = tokenInfo.ChatGPTAccountID
		}
		if strings.TrimSpace(accountID) != "" {
			emitOpenAICodexOAuthPhase(ctx, "check_subscription", "Checking subscription expiration")
		}
		if expiresAt := fetchChatGPTSubscriptionExpiresAt(ctx, s.privacyClientFactory, tokenInfo.AccessToken, proxyURL, accountID); expiresAt != "" {
			tokenInfo.SubscriptionExpiresAt = expiresAt
		}
	}

	// 尝试设置隐私（关闭训练数据共享），best-effort
	emitOpenAICodexOAuthPhase(ctx, "set_privacy", "Setting account privacy")
	tokenInfo.PrivacyMode = disableOpenAITraining(ctx, s.privacyClientFactory, tokenInfo.AccessToken, proxyURL)
}

func shouldApplyChatGPTAccountInfoPlanType(current, candidate string) bool {
	return strings.TrimSpace(candidate) != "" && strings.TrimSpace(current) == ""
}

// chatGPTAccountInfoBelongsToTokenAccount 判断 accounts/check 命中的那条记录是不是
// token 自己的个人 ChatGPT 账号。两侧任一缺 ID 时无法区分，返回 true 保持既有行为。
func chatGPTAccountInfoBelongsToTokenAccount(tokenInfo *OpenAITokenInfo, info *ChatGPTAccountInfo) bool {
	personalID := strings.TrimSpace(tokenInfo.ChatGPTAccountID)
	sourceID := strings.TrimSpace(info.AccountID)
	if personalID == "" || sourceID == "" {
		return true
	}
	return strings.EqualFold(personalID, sourceID)
}

func resolveChatGPTSubscriptionAccountID(tokenInfo *OpenAITokenInfo, orgID string) string {
	for _, candidate := range []string{
		tokenInfo.ChatGPTAccountID,
		tokenInfo.OrganizationID,
		orgID,
	} {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// RefreshAccountToken refreshes token for an OpenAI OAuth account
func isOpenAIRefreshTokenReusedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "refresh_token_reused") ||
		strings.Contains(msg, "already been used to generate a new access token")
}

func isOpenAIAccountDeactivatedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "account_deactivated") ||
		strings.Contains(msg, "account disabled by upstream")
}

func OpenAIChatGPTWebOAuthReauthRequiredError() error {
	return infraerrors.BadRequest(
		"OPENAI_OAUTH_REAUTH_REQUIRED",
		"chatgpt web oauth client does not support refresh-token renewal; please re-authorize this account with email OTP",
	)
}

func normalizeOpenAIRefreshError(err error) error {
	if isOpenAIRefreshTokenReusedError(err) {
		return infraerrors.BadRequest(
			"OPENAI_OAUTH_REAUTH_REQUIRED",
			"openai refresh token is no longer usable; please sign in again to re-authorize this account",
		).WithCause(err)
	}
	if isOpenAIAccountDeactivatedError(err) {
		return infraerrors.BadRequest(
			"OPENAI_OAUTH_REAUTH_REQUIRED",
			"openai account has been deactivated; please sign in again to re-authorize this account",
		).WithCause(err)
	}
	return err
}

func (s *OpenAIOAuthService) RefreshAccountToken(ctx context.Context, account *Account) (*OpenAITokenInfo, error) {
	if account != nil {
		if _, err := NormalizeOpenAIOAuthFlow(account.GetCredential("oauth_flow")); err != nil {
			return nil, err
		}
	}
	if account.IsOpenAISiwc() {
		return nil, infraerrors.BadRequest("OPENAI_SIWC_BOUND_ACCOUNT_REQUIRED", "use the unified SIWC account refresh")
	}
	if account.Platform != PlatformOpenAI {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_OAUTH_INVALID_ACCOUNT", "account is not an OpenAI account")
	}
	if !account.IsOpenAIOAuth() {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_OAUTH_INVALID_ACCOUNT_TYPE", "account is not an OAuth account")
	}

	proxyAccount := account
	if account.ProxyID != nil && account.Proxy == nil && s.proxyRepo != nil {
		proxy, proxyErr := s.proxyRepo.GetByID(ctx, *account.ProxyID)
		if proxyErr != nil {
			return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_OAUTH_PROXY_NOT_AVAILABLE", "load proxy: %v", proxyErr)
		}
		if proxy != nil {
			accountCopy := *account
			accountCopy.Proxy = proxy
			proxyAccount = &accountCopy
		}
	}
	proxyURL, proxyErr := ResolveAccountProxyURL(ctx, s.proxyResolver, proxyAccount, openAIOAuthTokenEndpoint)
	if proxyErr != nil {
		return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_OAUTH_PROXY_NOT_AVAILABLE", "resolve proxy: %v", proxyErr)
	}

	accessToken := account.GetCredential("access_token")
	if account.IsOpenAIPersonalAccessToken() {
		if accessToken == "" {
			return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_CODEX_PAT_REQUIRED", "access token is required")
		}
		return s.ValidateCodexPersonalAccessToken(ctx, accessToken, proxyURL)
	}

	refreshToken := openAIRefreshTokenForProvider(account)
	clientID := openAIRefreshClientID(account)
	if strings.TrimSpace(clientID) == openai.ChatGPTWebOAuthClientID {
		return nil, OpenAIChatGPTWebOAuthReauthRequiredError()
	}
	if refreshToken == "" {
		if IsOpenAIWebAccount(account) {
			return nil, infraerrors.BadRequest("OPENAI_OAUTH_REAUTH_REQUIRED", "OpenAI Web account has no refresh token for its OAuth client; please re-authorize this account")
		}
		return nil, OpenAIChatGPTWebOAuthReauthRequiredError()
	}
	tokenInfo, err := s.RefreshTokenWithClientID(ctx, refreshToken, proxyURL, clientID)
	if err == nil {
		bindOpenAIRefreshedIdentity(account, tokenInfo, refreshToken)
	}
	return tokenInfo, err
}

// BuildAccountCredentials builds credentials map from token info
func (s *OpenAIOAuthService) BuildAccountCredentials(tokenInfo *OpenAITokenInfo) map[string]any {
	creds := map[string]any{
		"access_token": tokenInfo.AccessToken,
	}
	if tokenInfo.ExpiresAt > 0 {
		creds["expires_at"] = time.Unix(tokenInfo.ExpiresAt, 0).Format(time.RFC3339)
	}
	// 仅在刷新响应返回了新的 refresh_token 时才更新，防止用空值覆盖已有令牌
	if strings.TrimSpace(tokenInfo.RefreshToken) != "" {
		creds["refresh_token"] = tokenInfo.RefreshToken
	}

	if tokenInfo.IDToken != "" {
		creds["id_token"] = tokenInfo.IDToken
	}
	if tokenInfo.Email != "" {
		creds["email"] = tokenInfo.Email
	}
	if tokenInfo.ChatGPTAccountID != "" {
		creds["chatgpt_account_id"] = tokenInfo.ChatGPTAccountID
	}
	if tokenInfo.ChatGPTUserID != "" {
		creds["chatgpt_user_id"] = tokenInfo.ChatGPTUserID
	}
	if tokenInfo.OrganizationID != "" {
		creds["organization_id"] = tokenInfo.OrganizationID
	}
	if tokenInfo.PlanType != "" {
		creds["chatgpt_plan_type"] = tokenInfo.PlanType
	}
	if tokenInfo.SubscriptionExpiresAt != "" {
		creds["subscription_expires_at"] = tokenInfo.SubscriptionExpiresAt
	}
	if strings.TrimSpace(tokenInfo.ClientID) != "" {
		creds["client_id"] = strings.TrimSpace(tokenInfo.ClientID)
	}
	if tokenInfo.AuthMode == OpenAIAuthModePersonalAccessToken {
		creds[openAIAuthModeCredentialKey] = OpenAIAuthModePersonalAccessToken
		creds[openAIAuthModeLegacyCredentialKey] = "personal_access_token"
		creds["token_type"] = "Bearer"
		creds["chatgpt_account_is_fedramp"] = tokenInfo.ChatGPTAccountFedRAMP
	} else if tokenInfo.ChatGPTAccountFedRAMP {
		creds["chatgpt_account_is_fedramp"] = true
	}

	return NormalizeOpenAIPersonalAccessTokenCredentials(nil, tokenInfo, creds)
}

// Stop stops the session store cleanup goroutine
func (s *OpenAIOAuthService) Stop() {
	s.sessionStore.Stop()
}

func normalizeOpenAIOAuthPlatform(platform string) string {
	return openai.OAuthPlatformOpenAI
}
