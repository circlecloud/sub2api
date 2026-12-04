package admin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"
)

// OpenAIOAuthHandler handles OpenAI OAuth-related operations
type OpenAIOAuthHandler struct {
	openaiOAuthService    *service.OpenAIOAuthService
	adminService          service.AdminService
	quotaService          openAIQuotaService
	referralService       openAIReferralService
	rateLimitService      openAIAccountStateRecoverer
	tokenCacheInvalidator service.TokenCacheInvalidator
	resolveProxyIDURL     func(context.Context, *int64, string) (string, error)
	validateCodexPAT      func(context.Context, string, string) (*service.OpenAITokenInfo, error)
}

type openAIQuotaService interface {
	QueryUsage(ctx context.Context, accountID int64) (*service.OpenAIQuotaUsage, error)
	CacheResetCreditsSnapshot(ctx context.Context, accountID int64, credits *service.OpenAIRateLimitResetCredits) error
	CachePostResetSnapshot(ctx context.Context, accountID int64, usage *service.OpenAIQuotaUsage) error
	ResetCredit(ctx context.Context, accountID int64) (*service.OpenAIQuotaResetResult, error)
}

type openAIAccountStateRecoverer interface {
	RecoverAccountState(ctx context.Context, accountID int64, options service.AccountRecoveryOptions) (*service.SuccessfulTestRecoveryResult, error)
}

// openAIQuotaResetPostProcessTimeout bounds the work performed AFTER the
// (non-refundable) reset credit has already been consumed upstream. The whole
// request must stay comfortably inside the panel HTTP client timeout, otherwise
// the browser aborts a mutation that already succeeded and the operator retries
// it — spending a second credit.
const openAIQuotaResetPostProcessTimeout = 8 * time.Second

type openAIQuotaResetResponse struct {
	service.OpenAIQuotaResetResult
	Quota                 *service.OpenAIQuotaUsage `json:"quota,omitempty"`
	Account               *dto.Account              `json:"account,omitempty"`
	CacheRefreshed        bool                      `json:"cache_refreshed"`
	AccountStateRecovered bool                      `json:"account_state_recovered"`
	WarningCode           string                    `json:"warning_code,omitempty"`
}

// openAIQuotaRefreshResponse is the reset-credit-persisting variant of the quota
// query. The usage payload is embedded so the shape stays identical to the plain
// query; cache_persisted reports whether the snapshot write succeeded, because a
// failed display-cache write must never discard a successful upstream read.
type openAIQuotaRefreshResponse struct {
	service.OpenAIQuotaUsage
	CachePersisted        bool `json:"cache_persisted"`
	CreditsCachePersisted bool `json:"credits_cache_persisted"`
}

// openAIQuotaResetPostProcessContext detaches the post-reset bookkeeping from the
// client connection. The credit is already spent at that point, so account-state
// recovery must complete even if the operator closes the tab (mirrors
// systemUpdateContext, added for the same reason in #4504).
func openAIQuotaResetPostProcessContext(ctx context.Context) (context.Context, context.CancelFunc) {
	base := context.Background()
	if ctx != nil {
		base = context.WithoutCancel(ctx)
	}
	return context.WithTimeout(base, openAIQuotaResetPostProcessTimeout)
}

func oauthPlatformFromPath(c *gin.Context) string {
	return service.PlatformOpenAI
}

func bindOptionalOpenAIOAuthJSON(c *gin.Context, req any) error {
	if err := c.ShouldBindJSON(req); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	return nil
}

// NewOpenAIOAuthHandler creates a new OpenAI OAuth handler. The optional
// rate-limit service keeps legacy three-argument call sites compatible while
// enabling detached account recovery after reset-credit consumption.
func NewOpenAIOAuthHandler(
	openaiOAuthService *service.OpenAIOAuthService,
	adminService service.AdminService,
	quotaService *service.OpenAIQuotaService,
	rateLimitServices ...*service.RateLimitService,
) *OpenAIOAuthHandler {
	return NewOpenAIOAuthHandlerWithTokenCache(
		openaiOAuthService,
		adminService,
		quotaService,
		nil,
		rateLimitServices...,
	)
}

func NewOpenAIOAuthHandlerWithTokenCache(
	openaiOAuthService *service.OpenAIOAuthService,
	adminService service.AdminService,
	quotaService *service.OpenAIQuotaService,
	tokenCacheInvalidator service.TokenCacheInvalidator,
	rateLimitServices ...*service.RateLimitService,
) *OpenAIOAuthHandler {
	h := &OpenAIOAuthHandler{
		openaiOAuthService:    openaiOAuthService,
		adminService:          adminService,
		tokenCacheInvalidator: tokenCacheInvalidator,
	}
	// Assign through explicit nil checks: storing a nil *Service in an interface
	// field yields a non-nil interface, which would silently defeat the
	// `== nil` capability guards below and panic instead of returning 400.
	if quotaService != nil {
		h.quotaService = quotaService
		h.referralService = quotaService
	}
	if len(rateLimitServices) > 0 && rateLimitServices[0] != nil {
		h.rateLimitService = rateLimitServices[0]
	}
	if openaiOAuthService != nil {
		h.resolveProxyIDURL = openaiOAuthService.ResolveProxyIDURL
		h.validateCodexPAT = openaiOAuthService.ValidateCodexPersonalAccessToken
	}
	return h
}

// OpenAIGenerateAuthURLRequest represents the request for generating OpenAI auth URL
type OpenAIGenerateAuthURLRequest struct {
	ProxyID      *int64                         `json:"proxy_id"`
	RedirectURI  string                         `json:"redirect_uri"`
	AccountType  string                         `json:"account_type,omitempty"`
	Mode         string                         `json:"mode,omitempty"`
	Platform     string                         `json:"platform,omitempty"`
	ClientID     string                         `json:"client_id,omitempty"`
	OAuthFlow    string                         `json:"oauth_flow,omitempty"`
	AccountID    int64                          `json:"account_id,omitempty"`
	CreateShadow *service.SIWCCreateShadowInput `json:"create_shadow,omitempty"`
}

// GenerateAuthURL generates OpenAI OAuth authorization URL
// POST /api/v1/admin/openai/generate-auth-url
func (h *OpenAIOAuthHandler) GenerateAuthURL(c *gin.Context) {
	var req OpenAIGenerateAuthURLRequest
	if err := bindOptionalOpenAIOAuthJSON(c, &req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	flow, _ := service.NormalizeOpenAIOAuthFlow(req.OAuthFlow)
	if (req.CreateShadow != nil || flow == openai.SIWCFlow) && adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		response.Error(c, http.StatusForbidden, "SIWC authorization requires an administrator")
		return
	}

	platform := strings.TrimSpace(req.Platform)
	if platform == "" {
		platform = oauthPlatformFromPath(c)
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	result, err := h.openaiOAuthService.GenerateAuthURLForContext(
		c.Request.Context(),
		service.OpenAIAuthURLInput{
			ProxyID:      req.ProxyID,
			RedirectURI:  req.RedirectURI,
			Platform:     platform,
			AccountType:  req.AccountType,
			Mode:         req.Mode,
			ClientID:     req.ClientID,
			OAuthFlow:    req.OAuthFlow,
			AccountID:    req.AccountID,
			CreateShadow: req.CreateShadow,
			AdminID:      subject.UserID,
		},
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, result)
}

// OpenAIExchangeCodeRequest represents the request for exchanging OpenAI auth code
type OpenAIExchangeCodeRequest struct {
	SessionID   string `json:"session_id" binding:"required"`
	Code        string `json:"code"`
	State       string `json:"state"`
	RedirectURI string `json:"redirect_uri"`
	ProxyID     *int64 `json:"proxy_id"`
	ClientID    string `json:"client_id,omitempty"`
	OAuthFlow   string `json:"oauth_flow,omitempty"`
	AccountID   int64  `json:"account_id,omitempty"`
	CallbackURL string `json:"callback_url,omitempty"`
}

// ExchangeCode exchanges OpenAI authorization code for tokens
// POST /api/v1/admin/openai/exchange-code
func (h *OpenAIOAuthHandler) ExchangeCode(c *gin.Context) {
	var req OpenAIExchangeCodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		var fields validator.ValidationErrors
		flow, flowErr := service.NormalizeOpenAIOAuthFlow(req.OAuthFlow)
		// Only SIWC's missing-session validation reaches its structured session error.
		if flowErr != nil || flow != openai.SIWCFlow || !errors.As(err, &fields) || len(fields) != 1 || fields[0].StructField() != "SessionID" || fields[0].Tag() != "required" {
			response.BadRequest(c, "Invalid request")
			return
		}
	}
	flow, flowErr := service.NormalizeOpenAIOAuthFlow(req.OAuthFlow)
	if flowErr != nil {
		response.ErrorFrom(c, flowErr)
		return
	}
	if flow == openai.SIWCFlow {
		if adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
			response.Error(c, http.StatusForbidden, "SIWC authorization requires an administrator")
			return
		}
		subject, _ := middleware.GetAuthSubjectFromContext(c)
		account, err := h.openaiOAuthService.CompleteSIWCAuthorization(c.Request.Context(), &service.OpenAIExchangeCodeInput{
			OAuthFlow: openai.SIWCFlow, SessionID: req.SessionID, AccountID: req.AccountID,
			AdminID: subject.UserID, CallbackURL: req.CallbackURL,
		})
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		response.Success(c, dto.AccountFromService(account))
		return
	}
	if req.Code == "" || req.State == "" {
		response.BadRequest(c, "code and state are required")
		return
	}
	tokenInfo, err := h.openaiOAuthService.ExchangeCode(c.Request.Context(), &service.OpenAIExchangeCodeInput{
		OAuthFlow:   req.OAuthFlow,
		AccountID:   req.AccountID,
		SessionID:   req.SessionID,
		Code:        req.Code,
		State:       req.State,
		RedirectURI: req.RedirectURI,
		ProxyID:     req.ProxyID,
		ClientID:    req.ClientID,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	h.openaiOAuthService.RememberAuthorizedIdentity(c.Request.Context(), tokenInfo)
	response.Success(c, tokenInfo)
}

// OpenAIRefreshTokenRequest represents the request for refreshing OpenAI token
type OpenAIRefreshTokenRequest struct {
	RefreshToken string                         `json:"refresh_token"`
	RT           string                         `json:"rt"`
	ClientID     string                         `json:"client_id"`
	ProxyID      *int64                         `json:"proxy_id"`
	OAuthFlow    string                         `json:"oauth_flow,omitempty"`
	AccountID    int64                          `json:"account_id,omitempty"`
	CreateShadow *service.SIWCCreateShadowInput `json:"create_shadow,omitempty"`
}

type OpenAICodexPATCreateRequest struct {
	AccountID               *int64                          `json:"account_id"`
	AccessToken             string                          `json:"access_token" binding:"required"`
	Name                    string                          `json:"name"`
	Notes                   *string                         `json:"notes"`
	GroupIDs                []int64                         `json:"group_ids"`
	ProxyID                 *int64                          `json:"proxy_id"`
	ProxyPoolConfig         *service.AccountProxyPoolConfig `json:"proxy_pool_config"`
	Concurrency             *int                            `json:"concurrency"`
	Priority                *int                            `json:"priority"`
	RateMultiplier          *float64                        `json:"rate_multiplier"`
	LoadFactor              *int                            `json:"load_factor"`
	ExpiresAt               *int64                          `json:"expires_at"`
	AutoPauseOnExpired      *bool                           `json:"auto_pause_on_expired"`
	CredentialExtras        map[string]any                  `json:"credential_extras"`
	Extra                   map[string]any                  `json:"extra"`
	SkipDefaultGroupBind    *bool                           `json:"skip_default_group_bind"`
	ConfirmMixedChannelRisk *bool                           `json:"confirm_mixed_channel_risk"`
}

// RefreshToken refreshes an OpenAI OAuth token
// POST /api/v1/admin/openai/refresh-token
func (h *OpenAIOAuthHandler) RefreshToken(c *gin.Context) {
	scoped := adminaccess.RestrictedFromContext(c.Request.Context()) != nil
	if scoped && !adminaccess.RouteAllowed(adminaccess.RestrictedFromContext(c.Request.Context()).Policy, c.Request.Method, c.FullPath()) {
		response.Error(c, 403, "调用方令牌刷新未授权")
		return
	}
	var req OpenAIRefreshTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	refreshToken := strings.TrimSpace(req.RefreshToken)
	flow, flowErr := service.NormalizeOpenAIOAuthFlow(req.OAuthFlow)
	if flowErr != nil {
		response.ErrorFrom(c, flowErr)
		return
	}
	if flow == openai.SIWCFlow {
		if scoped {
			response.Error(c, http.StatusForbidden, "SIWC authorization requires an administrator")
			return
		}
		if refreshToken == "" {
			refreshToken = strings.TrimSpace(req.RT)
		}
		subject, _ := middleware.GetAuthSubjectFromContext(c)
		account, err := h.openaiOAuthService.ImportSIWCRefreshToken(c.Request.Context(), service.OpenAISIWCRefreshInput{
			AccountID: req.AccountID, AdminID: subject.UserID, CreateShadow: req.CreateShadow,
			RefreshToken: refreshToken, ClientID: req.ClientID, ProxyID: req.ProxyID,
		})
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		response.Success(c, dto.AccountFromService(account))
		return
	}
	if req.CreateShadow != nil {
		response.ErrorFrom(c, infraerrors.BadRequest("OPENAI_SIWC_FLOW_MISMATCH", "create_shadow requires the SIWC authorization flow"))
		return
	}
	if err := h.openaiOAuthService.ValidateLegacyOAuthContext(c.Request.Context(), req.OAuthFlow, req.AccountID, req.ClientID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if refreshToken == "" {
		refreshToken = strings.TrimSpace(req.RT)
	}
	if refreshToken == "" {
		response.BadRequest(c, "refresh_token is required")
		return
	}

	if scoped && req.ProxyID != nil {
		proxy, err := h.adminService.GetProxy(c.Request.Context(), *req.ProxyID)
		if err != nil || proxy == nil || !proxy.IsActive() || proxy.IsExpired(time.Now()) {
			response.BadRequest(c, "代理不可用")
			return
		}
	}
	proxyURL, err := h.openaiOAuthService.ResolveProxyIDURL(c.Request.Context(), req.ProxyID, "https://auth.openai.com/oauth/token")
	if err != nil {
		if scoped {
			response.BadRequest(c, "代理不可用")
			return
		}
		response.ErrorFrom(c, err)
		return
	}

	// 未指定 client_id 时，根据请求路径平台自动设置默认值，避免 repository 层盲猜
	clientID := strings.TrimSpace(req.ClientID)
	if clientID == "" {
		platform := oauthPlatformFromPath(c)
		clientID, _ = openai.OAuthClientConfigByPlatform(platform)
	}
	if strings.TrimSpace(clientID) == openai.ChatGPTWebOAuthClientID {
		response.ErrorFrom(c, service.OpenAIChatGPTWebOAuthReauthRequiredError())
		return
	}

	tokenInfo, err := h.openaiOAuthService.RefreshTokenWithClientID(c.Request.Context(), refreshToken, proxyURL, clientID)
	if err != nil {
		if scoped {
			response.Error(c, 502, "调用方令牌刷新失败")
			return
		}
		response.ErrorFrom(c, err)
		return
	}

	h.openaiOAuthService.RememberAuthorizedIdentity(c.Request.Context(), tokenInfo)
	response.Success(c, tokenInfo)
}

// RefreshAccountToken refreshes token for a specific OpenAI account
// POST /api/v1/admin/openai/accounts/:id/refresh
func (h *OpenAIOAuthHandler) RefreshAccountToken(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid account ID")
		return
	}

	// Get account
	account, err := h.adminService.GetAccount(c.Request.Context(), accountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	platform := oauthPlatformFromPath(c)
	if account.Platform != platform {
		response.BadRequest(c, "Account platform does not match OAuth endpoint")
		return
	}

	if account.IsOpenAISiwc() {
		if adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
			response.ErrorFrom(c, infraerrors.Forbidden("OPENAI_SIWC_ADMIN_REQUIRED", "SIWC credential refresh requires an administrator"))
			return
		}
		updatedAccount, err := h.openaiOAuthService.RefreshSIWCAccount(c.Request.Context(), account.ID)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		response.Success(c, dto.AccountFromService(updatedAccount))
		return
	}

	responseAccount := account
	if account.IsBasispointsExcelShadow() {
		account, err = excelCredentialOwner(c.Request.Context(), h.adminService, account)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		accountID = account.ID
	}
	// Only refresh OAuth-based accounts
	if !account.IsOAuth() && !service.IsOpenAIWebAccount(account) {
		response.BadRequest(c, "Cannot refresh non-OAuth account credentials")
		return
	}

	// spark 影子账号凭据透传母账号、自身恒空,刷新无意义;在调用上游前早拒,避免先打上游
	// 再被凭据写守卫拦下的无谓副作用(外审第6轮)。
	if account.IsShadow() {
		response.BadRequest(c, "Cannot refresh spark shadow account; its credentials are managed by the parent account")
		return
	}

	if service.IsOpenAIWebAccount(account) {
		updated, err := h.openaiOAuthService.RefreshWebAccountToken(c.Request.Context(), account)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		if responseAccount.IsBasispointsExcelShadow() {
			updated = responseAccount
		}
		response.Success(c, dto.AccountFromService(updated))
		return
	}

	// Use OpenAI OAuth service to refresh token
	tokenInfo, err := h.openaiOAuthService.RefreshAccountToken(c.Request.Context(), account)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// Build new credentials from token info
	newCredentials := h.openaiOAuthService.BuildAccountCredentials(tokenInfo)

	// Preserve non-token settings from existing credentials
	for k, v := range account.Credentials {
		if _, exists := newCredentials[k]; !exists {
			newCredentials[k] = v
		}
	}
	newCredentials = service.NormalizeOpenAIPersonalAccessTokenCredentials(account, tokenInfo, newCredentials)

	ctx := service.WithOpenAIOAuthAuthorizedIdentity(c.Request.Context(), tokenInfo, newCredentials)
	updatedAccount, err := h.adminService.UpdateAccount(ctx, accountID, &service.UpdateAccountInput{
		Credentials: newCredentials,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	if responseAccount.IsBasispointsExcelShadow() {
		updatedAccount = responseAccount
	}
	response.Success(c, dto.AccountFromService(updatedAccount))
}

func (h *OpenAIOAuthHandler) RevokeAccount(c *gin.Context) {
	if adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		response.ErrorFrom(c, infraerrors.Forbidden("OPENAI_SIWC_ADMIN_REQUIRED", "SIWC credential revocation requires an administrator"))
		return
	}
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	account, err := h.openaiOAuthService.RevokeSIWCAccount(c.Request.Context(), accountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.AccountFromService(account))
}

func (h *OpenAIOAuthHandler) CreateAccountFromOAuth(c *gin.Context) {
	var req struct {
		SessionID       string                          `json:"session_id" binding:"required"`
		Code            string                          `json:"code" binding:"required"`
		State           string                          `json:"state" binding:"required"`
		RedirectURI     string                          `json:"redirect_uri"`
		ProxyID         *int64                          `json:"proxy_id"`
		ProxyPoolConfig *service.AccountProxyPoolConfig `json:"proxy_pool_config"`
		Name            string                          `json:"name"`
		Concurrency     int                             `json:"concurrency"`
		Priority        int                             `json:"priority"`
		GroupIDs        []int64                         `json:"group_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	// Exchange code for tokens
	tokenInfo, err := h.openaiOAuthService.ExchangeCode(c.Request.Context(), &service.OpenAIExchangeCodeInput{
		SessionID:   req.SessionID,
		Code:        req.Code,
		State:       req.State,
		RedirectURI: req.RedirectURI,
		ProxyID:     req.ProxyID,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// Build credentials from token info
	credentials := h.openaiOAuthService.BuildAccountCredentials(tokenInfo)

	platform := oauthPlatformFromPath(c)

	// Use email as default name if not provided
	name := req.Name
	if platform == service.PlatformOpenAI && strings.TrimSpace(name) == "" {
		name = strings.TrimSpace(tokenInfo.Email)
	}
	if name == "" && tokenInfo.Email != "" {
		name = tokenInfo.Email
	}
	if name == "" {
		name = "OpenAI OAuth Account"
	}

	// Create account
	ctx := service.WithOpenAIOAuthAuthorizedIdentity(c.Request.Context(), tokenInfo, credentials)
	account, err := h.adminService.CreateAccount(ctx, &service.CreateAccountInput{
		Name:            name,
		Platform:        platform,
		Type:            "oauth",
		Credentials:     credentials,
		Extra:           nil,
		ProxyID:         req.ProxyID,
		ProxyPoolConfig: req.ProxyPoolConfig,
		Concurrency:     req.Concurrency,
		Priority:        req.Priority,
		GroupIDs:        req.GroupIDs,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, dto.AccountFromService(account))
}

// CreateAccountFromCodexPAT creates an OpenAI OAuth account from a Codex at-* personal access token.
// POST /api/v1/admin/openai/create-from-codex-pat
func (h *OpenAIOAuthHandler) CreateAccountFromCodexPAT(c *gin.Context) {
	var req OpenAICodexPATCreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if err := service.ValidateOpenAILongContextBillingExtra(service.PlatformOpenAI, req.Extra); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if req.Concurrency != nil && *req.Concurrency < 0 {
		response.BadRequest(c, "concurrency must be >= 0")
		return
	}
	if req.Priority != nil && *req.Priority < 0 {
		response.BadRequest(c, "priority must be >= 0")
		return
	}
	if req.RateMultiplier != nil && *req.RateMultiplier < 0 {
		response.BadRequest(c, "rate_multiplier must be >= 0")
		return
	}
	if req.LoadFactor != nil && *req.LoadFactor > 10000 {
		response.BadRequest(c, "load_factor must be <= 10000")
		return
	}

	var (
		existing *service.Account
		err      error
	)
	if req.AccountID != nil {
		existing, err = h.adminService.GetAccount(c.Request.Context(), *req.AccountID)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		if !isOpenAICodexCredentialAccount(existing) {
			response.BadRequest(c, "account_id must reference an OpenAI oauth or web account")
			return
		}
	}

	if h.resolveProxyIDURL == nil || h.validateCodexPAT == nil {
		response.InternalError(c, "OpenAI OAuth service is not configured")
		return
	}
	proxyURL, err := h.resolveProxyIDURL(c.Request.Context(), req.ProxyID, "https://chatgpt.com/backend-api/accounts/check")
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	tokenInfo, err := h.validateCodexPAT(c.Request.Context(), req.AccessToken, proxyURL)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	credentials := mergeCodexImportMap(
		h.openaiOAuthService.BuildAccountCredentials(tokenInfo),
		sanitizeCodexImportCredentialExtras(req.CredentialExtras),
	)
	extra := mergeCodexImportMap(req.Extra, map[string]any{
		"import_source":       "codex_personal_access_token",
		"auth_provider":       "codex_personal_access_token",
		"imported_at":         time.Now().UTC().Format(time.RFC3339),
		"access_token_sha256": codexTokenFingerprint(req.AccessToken),
	})

	if existing != nil {
		updated, updateErr := h.adminService.UpdateAccountAndClearError(c.Request.Context(), existing.ID, &service.UpdateAccountInput{
			Credentials:          credentials,
			Extra:                extra,
			ProxyID:              req.ProxyID,
			ProxyPoolConfig:      req.ProxyPoolConfig,
			RequiredPlatform:     service.PlatformOpenAI,
			AllowedCurrentTypes:  []string{service.AccountTypeOAuth, service.AccountTypeWeb},
			OpenAICredentialMode: service.OpenAICredentialModePAT,
		})
		if updateErr != nil {
			response.ErrorFrom(c, updateErr)
			return
		}
		invalidateTokenAfterCommit(c.Request.Context(), h.tokenCacheInvalidator, updated)
		response.Success(c, dto.AccountFromService(updated))
		return
	}

	concurrency := 3
	if req.Concurrency != nil {
		concurrency = *req.Concurrency
	}
	priority := 50
	if req.Priority != nil {
		priority = *req.Priority
	}
	skipDefaultGroupBind := false
	if req.SkipDefaultGroupBind != nil {
		skipDefaultGroupBind = *req.SkipDefaultGroupBind
	}

	account, err := h.adminService.CreateAccount(c.Request.Context(), &service.CreateAccountInput{
		Name:                  buildOpenAICodexPATAccountName(req.Name, tokenInfo),
		Notes:                 req.Notes,
		Platform:              service.PlatformOpenAI,
		Type:                  service.AccountTypeOAuth,
		Credentials:           credentials,
		Extra:                 extra,
		ProxyID:               req.ProxyID,
		ProxyPoolConfig:       req.ProxyPoolConfig,
		Concurrency:           concurrency,
		Priority:              priority,
		RateMultiplier:        req.RateMultiplier,
		LoadFactor:            req.LoadFactor,
		GroupIDs:              req.GroupIDs,
		ExpiresAt:             req.ExpiresAt,
		AutoPauseOnExpired:    req.AutoPauseOnExpired,
		SkipDefaultGroupBind:  skipDefaultGroupBind,
		SkipMixedChannelCheck: req.ConfirmMixedChannelRisk != nil && *req.ConfirmMixedChannelRisk,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, dto.AccountFromService(account))
}

func buildOpenAICodexPATAccountName(name string, tokenInfo *service.OpenAITokenInfo) string {
	name = strings.TrimSpace(name)
	if name != "" {
		return name
	}
	if tokenInfo != nil {
		for _, candidate := range []string{tokenInfo.Email, tokenInfo.ChatGPTAccountID, tokenInfo.ChatGPTUserID} {
			if candidate = strings.TrimSpace(candidate); candidate != "" {
				return candidate
			}
		}
	}
	return "Codex PAT Account"
}

// QueryQuota queries the rate-limit / quota usage for an OpenAI account.
// GET /api/v1/admin/openai/accounts/:id/quota
func (h *OpenAIOAuthHandler) QueryQuota(c *gin.Context) {
	if adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		h.scopedOpenAIQuota(c, false)
		return
	}
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	if h.quotaService == nil {
		response.BadRequest(c, "openai quota service is not enabled")
		return
	}

	usage, err := h.quotaService.QueryUsage(c.Request.Context(), accountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	service.NotifyOpenAIAutoResetCredit(accountID)
	response.Success(c, usage)
}

// RefreshQuota queries the rate-limit / quota usage AND persists the reset-credit
// snapshot so the card can be rehydrated without an upstream round-trip.
// POST /api/v1/admin/openai/accounts/:id/quota/refresh
//
// It is a POST (not a GET with a side-effect flag) because it writes account
// state: the audit middleware only records mutating verbs, so a persisting GET
// would mutate the database without an audit trail.
func (h *OpenAIOAuthHandler) RefreshQuota(c *gin.Context) {
	if adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		h.scopedOpenAIQuota(c, true)
		return
	}
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	if h.quotaService == nil {
		response.BadRequest(c, "openai quota service is not enabled")
		return
	}

	if !bindSIWCUsageSource(c, h.adminService, accountID, func(source *dto.OpenAIUsageSource) bool { return source.CanQueryQuota }) {
		return
	}
	usage, err := h.quotaService.QueryUsage(c.Request.Context(), accountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if usage == nil {
		response.Error(c, http.StatusInternalServerError, "openai quota query returned an empty result")
		return
	}
	if _, fromShadow := c.GetQuery("siwc_shadow_id"); !fromShadow {
		service.NotifyOpenAIAutoResetCredit(accountID)
	}

	refreshResponse := openAIQuotaRefreshResponse{OpenAIQuotaUsage: *usage}
	// Keep points independent of reset-credit expiration detail availability.
	// The service resolves the shared quota owner using the requested account ID.
	if cache, ok := h.quotaService.(interface {
		CacheCreditsSnapshot(context.Context, int64, *service.OpenAIQuotaUsage) error
	}); ok {
		if err := cache.CacheCreditsSnapshot(c.Request.Context(), accountID, usage); err != nil {
			slog.Warn("openai_quota_credits_cache_persist_failed", "account_id", accountID, "error", err)
		} else {
			refreshResponse.CreditsCachePersisted = true
		}
	}
	cacheErr := h.cacheQuotaRefreshResetCredits(c.Request.Context(), accountID, usage)
	// Snapshot failures are partial success: never discard a valid upstream read.
	if cacheErr != nil {
		slog.Warn("openai_quota_reset_credit_cache_persist_failed", "account_id", accountID, "error", cacheErr)
	} else {
		refreshResponse.CachePersisted = true
	}
	response.Success(c, refreshResponse)
}

// CreateShadowRequest is the request body for CreateShadow.
type CreateShadowRequest struct {
	ShadowType      string                          `json:"shadow_type"`
	Name            string                          `json:"name"`
	Priority        int                             `json:"priority"`
	Concurrency     int                             `json:"concurrency"`
	GroupIDs        []int64                         `json:"group_ids"`
	ProxyID         *int64                          `json:"proxy_id"`
	ProxyPoolConfig *service.AccountProxyPoolConfig `json:"proxy_pool_config"`
}

// CreateShadow creates a Spark or Excel shadow for an OpenAI OAuth parent account.
// POST /api/v1/admin/accounts/:id/shadow
func (h *OpenAIOAuthHandler) CreateShadow(c *gin.Context) {
	parentID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid account ID")
		return
	}

	var req CreateShadowRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	shadow, err := h.adminService.CreateShadow(c.Request.Context(), parentID, service.ShadowOptions{
		ShadowType:      req.ShadowType,
		Name:            req.Name,
		Priority:        req.Priority,
		Concurrency:     req.Concurrency,
		GroupIDs:        req.GroupIDs,
		ProxyID:         req.ProxyID,
		ProxyPoolConfig: req.ProxyPoolConfig,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, dto.AccountFromServiceShallow(shadow))
}

// ResetQuota consumes one rate-limit reset credit for an OpenAI account.
// POST /api/v1/admin/openai/accounts/:id/reset-quota
func (h *OpenAIOAuthHandler) ResetQuota(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	if !h.scopedOpenAIAllowed(c, accountID, "openai.quota.reset", false) ||
		!bindSIWCUsageSource(c, h.adminService, accountID, func(source *dto.OpenAIUsageSource) bool { return source.CanResetQuota }) {
		return
	}
	if h.quotaService == nil {
		response.BadRequest(c, "openai quota service is not enabled")
		return
	}
	if adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		c.Request = c.Request.WithContext(service.WithScopedAdminAccountOperation(c.Request.Context(), "openai.quota.reset"))
	}
	result, err := h.quotaService.ResetCredit(c.Request.Context(), accountID)
	if err != nil {
		scopedOpenAIError(c, err)
		return
	}
	if result == nil {
		response.Error(c, http.StatusInternalServerError, "openai quota reset returned an empty result")
		return
	}

	resetResponse := openAIQuotaResetResponse{OpenAIQuotaResetResult: *result}
	postCtx, cancelPost := openAIQuotaResetPostProcessContext(c.Request.Context())
	defer cancelPost()

	postResult := service.RunOpenAIQuotaResetPostProcess(
		postCtx,
		accountID,
		h.quotaService,
		h.rateLimitService,
		h.adminService.GetAccount,
	)
	resetResponse.Quota = postResult.Quota
	resetResponse.CacheRefreshed = postResult.CacheRefreshed
	resetResponse.AccountStateRecovered = postResult.AccountStateRecovered
	resetResponse.WarningCode = postResult.WarningCode
	if _, fromShadow := c.GetQuery("siwc_shadow_id"); !fromShadow && postResult.Account != nil {
		account := postResult.Account
		if account.IsBasispointsExcelShadow() {
			parent, projectionErr := excelCredentialOwner(postCtx, h.adminService, account)
			if projectionErr == nil {
				account, projectionErr = service.ComposeExcelShadowRuntimeAccount(account, parent)
			}
			if projectionErr != nil {
				// The credit is already spent. Keep the successful reset response,
				// but never present the shadow's stored Extra as refreshed resources.
				account = nil
				if resetResponse.WarningCode == "" {
					resetResponse.WarningCode = service.OpenAIQuotaResetWarningAccountRefreshFailed
				}
			}
		}
		if account != nil {
			resetResponse.Account = dto.AccountFromService(account)
		}
	}
	if adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		if h.scopedOpenAIHasPermission(c, accountID, "openai.quota.read", true) {
			resetResponse.Quota = h.scopedQuotaDTO(c, accountID, resetResponse.Quota)
		} else {
			resetResponse.Quota = nil
		}
		resetResponse.Account = nil
	}
	response.Success(c, resetResponse)
}
