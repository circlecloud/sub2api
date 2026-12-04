package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

// TokenRefresher 定义平台特定的token刷新策略接口
// 通过此接口可以扩展支持不同平台（Anthropic/OpenAI/Gemini）
type TokenRefresher interface {
	// CanRefresh 检查此刷新器是否能处理指定账号
	CanRefresh(account *Account) bool

	// NeedsRefresh 检查账号的token是否需要刷新
	NeedsRefresh(account *Account, refreshWindow time.Duration) bool

	// Refresh 执行token刷新，返回更新后的credentials
	// 注意：返回的map应该保留原有credentials中的所有字段，只更新token相关字段
	Refresh(ctx context.Context, account *Account) (map[string]any, error)
}

// ClaudeTokenRefresher 处理Anthropic/Claude OAuth token刷新
type ClaudeTokenRefresher struct {
	oauthService *OAuthService
}

// NewClaudeTokenRefresher 创建Claude token刷新器
func NewClaudeTokenRefresher(oauthService *OAuthService) *ClaudeTokenRefresher {
	return &ClaudeTokenRefresher{
		oauthService: oauthService,
	}
}

// CacheKey 返回用于分布式锁的缓存键
func (r *ClaudeTokenRefresher) CacheKey(account *Account) string {
	return ClaudeTokenCacheKey(account)
}

// CanRefresh 检查是否能处理此账号
// 处理 anthropic 平台的 oauth 与 setup-token 类型账号。
// 两者的 access_token 均为短期令牌（expires_in=28800，即 8h），到期都需刷新；
// setup-token 之前被排除会导致其 access_token 过期后请求 401。
// 此处与手动刷新入口（account.IsOAuth()）保持一致，实际是否刷新由 NeedsRefresh
// 基于 expires_at 门控，并在分布式锁保护下执行，不会造成过度刷新。
func (r *ClaudeTokenRefresher) CanRefresh(account *Account) bool {
	return account.Platform == PlatformAnthropic && account.IsOAuth()
}

// NeedsRefresh 检查token是否需要刷新
// 基于 expires_at 字段判断是否在刷新窗口内
func (r *ClaudeTokenRefresher) NeedsRefresh(account *Account, refreshWindow time.Duration) bool {
	expiresAt := account.GetCredentialAsTime("expires_at")
	if expiresAt == nil {
		return false
	}
	return time.Until(*expiresAt) < refreshWindow
}

// Refresh 执行token刷新
// 保留原有credentials中的所有字段，只更新token相关字段
func (r *ClaudeTokenRefresher) Refresh(ctx context.Context, account *Account) (map[string]any, error) {
	tokenInfo, err := r.oauthService.RefreshAccountToken(ctx, account)
	if err != nil {
		return nil, err
	}

	newCredentials := BuildClaudeAccountCredentials(tokenInfo)
	newCredentials = MergeCredentials(account.Credentials, newCredentials)

	return newCredentials, nil
}

// OpenAITokenRefresher 处理 OpenAI OAuth token刷新
type OpenAITokenRefresher struct {
	openaiOAuthService *OpenAIOAuthService
	accountRepo        AccountRepository
	proxyResolver      *ProxyResolver
}

// NewOpenAITokenRefresher 创建 OpenAI token刷新器
func NewOpenAITokenRefresher(openaiOAuthService *OpenAIOAuthService, accountRepo AccountRepository, proxyResolvers ...*ProxyResolver) *OpenAITokenRefresher {
	var proxyResolver *ProxyResolver
	if len(proxyResolvers) > 0 {
		proxyResolver = proxyResolvers[0]
	}
	return &OpenAITokenRefresher{
		openaiOAuthService: openaiOAuthService,
		accountRepo:        accountRepo,
		proxyResolver:      proxyResolver,
	}
}

func (r *OpenAITokenRefresher) SetProxyResolver(proxyResolver *ProxyResolver) {
	if r != nil {
		r.proxyResolver = proxyResolver
	}
}

// CacheKey 返回用于分布式锁的缓存键
func (r *OpenAITokenRefresher) CacheKey(account *Account) string {
	return OpenAITokenCacheKey(account)
}

// CanRefresh 检查是否能处理此账号
func (r *OpenAITokenRefresher) CanRefresh(account *Account) bool {
	if account != nil && account.IsOpenAISiwc() {
		status := account.GetCredential("siwc_authorization_status")
		return !account.IsCredentialShadow() && (status == "authorized" || status == "scope_insufficient") &&
			openai.ValidSIWCIssuedClientID(account.GetCredential("client_id")) && account.GetCredential("verified_issuer") == openai.SIWCIssuer &&
			strings.TrimSpace(account.GetCredential("verified_subject")) != "" && strings.TrimSpace(account.GetCredential("refresh_token")) != ""
	}
	return account != nil &&
		!account.IsCredentialShadow() &&
		account.Platform == PlatformOpenAI &&
		(account.Type == AccountTypeOAuth || IsOpenAIWebAccount(account))
}

// NeedsRefresh 检查token是否需要刷新
// expires_at 缺失且处于限流状态时需要刷新，防止限流期间 token 静默过期
func (r *OpenAITokenRefresher) NeedsRefresh(account *Account, refreshWindow time.Duration) bool {
	if account == nil || account.IsOpenAIPersonalAccessToken() {
		return false
	}
	if account.IsOpenAISiwc() {
		if strings.TrimSpace(account.GetCredential("refresh_token")) == "" {
			return false
		}
		expiresAt := account.GetCredentialAsTime("expires_at")
		return strings.TrimSpace(account.GetCredential("access_token")) == "" || expiresAt == nil || time.Until(*expiresAt) < refreshWindow
	}
	if IsOpenAIWebAccount(account) {
		return openAIAccountNeedsRefreshForProvider(account, refreshWindow)
	}
	if strings.TrimSpace(account.GetOpenAIRefreshToken()) == "" {
		return false
	}
	expiresAt := account.GetCredentialAsTime("expires_at")
	if expiresAt == nil {
		return account.IsRateLimited()
	}

	return time.Until(*expiresAt) < refreshWindow
}

// RefreshWebAccountToken shares the lock and credential CAS with background refreshes.
func (s *OpenAIOAuthService) RefreshWebAccountToken(ctx context.Context, account *Account) (*Account, error) {
	if !IsOpenAIWebAccount(account) || account.IsShadow() {
		return nil, infraerrors.BadRequest("OPENAI_WEB_OAUTH_INVALID_ACCOUNT", "account is not an OpenAI Web credential owner")
	}
	if s.siwcRefreshAPI == nil {
		return nil, errors.New("OpenAI Web OAuth refresh coordination is unavailable")
	}
	result, err := s.siwcRefreshAPI.RefreshIfNeeded(ctx, account, manualOpenAIWebRefresher{s}, 0)
	if err != nil {
		return nil, err
	}
	if result.LockHeld {
		return nil, infraerrors.Conflict("OPENAI_WEB_REFRESH_BUSY", "OpenAI Web account refresh is already running")
	}
	if !IsOpenAIWebAccount(result.Account) || result.Account.IsShadow() {
		return nil, infraerrors.Conflict("OPENAI_LOGIN_ACCOUNT_CHANGED", "OpenAI Web account changed while refreshing")
	}
	return result.Account, nil
}

type manualOpenAIWebRefresher struct{ oauth *OpenAIOAuthService }

func (manualOpenAIWebRefresher) CacheKey(account *Account) string {
	return OpenAITokenCacheKey(account)
}
func (manualOpenAIWebRefresher) CanRefresh(account *Account) bool {
	return IsOpenAIWebAccount(account) && !account.IsShadow()
}
func (manualOpenAIWebRefresher) NeedsRefresh(*Account, time.Duration) bool { return true }
func (r manualOpenAIWebRefresher) Refresh(ctx context.Context, account *Account) (map[string]any, error) {
	tokenInfo, err := r.oauth.RefreshAccountToken(ctx, account)
	if err != nil {
		return nil, err
	}
	return buildRefreshedOpenAIWebCredentials(account, tokenInfo), nil
}

func buildRefreshedOpenAIWebCredentials(account *Account, tokenInfo *OpenAITokenInfo) map[string]any {
	credentials := MergeOpenAIWebOAuthTokenCredentials(account, tokenInfo)
	renewOpenAIAuthorizedIdentity(tokenInfo, credentials)
	return credentials
}

// Refresh 执行token刷新
// 保留原有credentials中的所有字段，只更新token相关字段
func (r *OpenAITokenRefresher) Refresh(ctx context.Context, account *Account) (map[string]any, error) {
	if r == nil || r.openaiOAuthService == nil {
		return nil, errors.New("openai oauth service is not configured")
	}
	if account == nil {
		return nil, errors.New("openai account is required")
	}

	if _, err := NormalizeOpenAIOAuthFlow(account.GetCredential("oauth_flow")); err != nil {
		return nil, err
	}
	if account.IsOpenAISiwc() {
		return r.openaiOAuthService.refreshSIWCCredentials(ctx, account)
	}
	targetURL := openai.TokenURL
	if account.IsOpenAIPersonalAccessToken() {
		targetURL = openAICodexPATWhoamiURL
	}
	resolvedProxy, err := ResolveAccountProxy(ctx, r.proxyResolver, account, targetURL)
	if err != nil {
		return nil, fmt.Errorf("resolve openai oauth proxy: %w", err)
	}
	proxyURL := ""
	if resolvedProxy != nil {
		proxyURL = resolvedProxy.URL()
	}

	var tokenInfo *OpenAITokenInfo
	if account.IsOpenAIPersonalAccessToken() {
		// PAT refresh is validation/enrichment, not an OAuth token exchange. It must
		// remain usable when the OAuth client dependency is intentionally absent.
		tokenInfo, err = r.openaiOAuthService.ValidateCodexPersonalAccessToken(ctx, account.GetCredential("access_token"), proxyURL)
	} else {
		refreshToken := openAIRefreshTokenForProvider(account)
		clientID := openAIRefreshClientID(account)
		if IsOpenAIWebAccount(account) && !openai.WebOAuthClientAllowsRefresh(clientID) {
			return nil, OpenAIChatGPTWebOAuthReauthRequiredError()
		}
		tokenInfo, err = r.openaiOAuthService.RefreshTokenWithClientID(ctx, refreshToken, proxyURL, clientID)
		if err == nil {
			bindOpenAIRefreshedIdentity(account, tokenInfo, refreshToken)
		}
	}
	if err != nil {
		if r.proxyResolver != nil {
			var networkErr net.Error
			if errors.As(err, &networkErr) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				r.proxyResolver.ReportTransportFailureForContext(ctx, account, targetURL, err)
			} else {
				r.proxyResolver.ReportResolvedUpstreamError(account, resolvedProxy, targetURL, err)
			}
		}
		return nil, err
	}
	if r.proxyResolver != nil {
		r.proxyResolver.ReportResolvedSuccess(ctx, resolvedProxy)
	}
	if IsOpenAIWebAccount(account) {
		return buildRefreshedOpenAIWebCredentials(account, tokenInfo), nil
	}

	// 使用服务提供的方法构建新凭证，并保留原有字段
	newCredentials := r.openaiOAuthService.BuildAccountCredentials(tokenInfo)
	newCredentials = MergeCredentials(account.Credentials, newCredentials)
	newCredentials = NormalizeOpenAIPersonalAccessTokenCredentials(account, tokenInfo, newCredentials)
	renewOpenAIAuthorizedIdentity(tokenInfo, newCredentials)

	return newCredentials, nil
}
