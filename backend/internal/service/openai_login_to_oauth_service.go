package service

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type OpenAILoginToOAuthService struct {
	accountRepo    AccountRepository
	mailboxRepo    MailCodeMailboxRepository
	providerRepo   MailCodeProviderRepository
	proxyRepo      ProxyRepository
	oauthService   *OpenAIOAuthService
	siwcOAuth      openAILoginSIWCAuthorization
	authClient     OpenAILoginToOAuthClient
	tokenCache     OpenAITokenCache
	fetcher        MailCodeFetcher
	loginClient    OpenAILoginClient
	now            func() time.Time
	otpWaitTimeout time.Duration
}

func NewOpenAILoginToOAuthService(
	accountRepo AccountRepository,
	mailboxRepo MailCodeMailboxRepository,
	providerRepo MailCodeProviderRepository,
	proxyRepo ProxyRepository,
	oauthService *OpenAIOAuthService,
	authClient OpenAILoginToOAuthClient,
	tokenCache OpenAITokenCache,
	fetcher MailCodeFetcher,
	loginClient OpenAILoginClient,
) *OpenAILoginToOAuthService {
	return &OpenAILoginToOAuthService{
		accountRepo:    accountRepo,
		mailboxRepo:    mailboxRepo,
		providerRepo:   providerRepo,
		proxyRepo:      proxyRepo,
		oauthService:   oauthService,
		authClient:     authClient,
		tokenCache:     tokenCache,
		fetcher:        fetcher,
		loginClient:    loginClient,
		now:            time.Now,
		otpWaitTimeout: 2 * time.Minute,
	}
}

func openAILoginBrowserSessionCredentialFromAccount(account *Account) (*OpenAILoginSessionCredential, error) {
	credential, err := OpenAIWebSessionCredentialFromAccount(account)
	if err != nil {
		return nil, err
	}
	if account != nil && account.Credentials != nil {
		if raw := account.Credentials[openAILoginCredentialSessionKey]; raw != nil {
			var sessionCredential OpenAILoginSessionCredential
			if err := decodeOpenAILoginSessionCredential(raw, &sessionCredential); err != nil {
				return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_SESSION_CREDENTIAL", "invalid openai login session credential")
			}
			if token := strings.TrimSpace(sessionCredential.AccessToken); token != "" {
				credential.AccessToken = token
			}
		}
	}
	return credential, nil
}

func (s *OpenAILoginToOAuthService) WaitForOpenAIWorkspaceSelection(ctx context.Context, options []OpenAIWorkspaceOption) (string, error) {
	if len(options) == 0 {
		return "", infraerrors.New(http.StatusConflict, OpenAILoginToOAuthWorkspaceSelectionRequiredReason, "workspace selection has no options")
	}
	result, err := waitOpenAILoginInteraction(ctx, "workspace", nil, options, s.otpWaitTimeout)
	if err != nil {
		return "", err
	}
	return result.(string), nil
}
func (s *OpenAILoginToOAuthService) SubmitWorkspaceSelection(sessionID, workspaceID string) error {
	return SubmitOpenAILoginWorkspace(context.Background(), sessionID, "", workspaceID)
}
func (s *OpenAILoginToOAuthService) WaitForOpenAIEmailOTP(ctx context.Context) (string, error) {
	result, err := waitOpenAILoginInteraction(ctx, "email_otp", nil, nil, s.otpWaitTimeout)
	if err != nil {
		return "", err
	}
	return result.(string), nil
}
func (s *OpenAILoginToOAuthService) SubmitManualOTP(sessionID, code string) error {
	return SubmitOpenAILoginOTP(context.Background(), OpenAILoginSubmitOTPInput{SessionID: sessionID, Code: code})
}

func (s *OpenAILoginToOAuthService) Convert(ctx context.Context, input OpenAILoginToOAuthInput) (account *Account, err error) {
	emitOpenAILoginServiceFlowPhase(ctx, "oauth", "load_account", "load openai login account", map[string]string{"account_id": strconv.FormatInt(input.AccountID, 10)})
	defer func() {
		if err != nil {
			emitOpenAILoginServiceFlowError(ctx, "oauth", "error", err)
		}
	}()
	if s == nil || s.accountRepo == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, OpenAILoginToOAuthUpdateFailedReason, "openai login to oauth service is not configured")
	}
	if input.AccountID <= 0 {
		return nil, infraerrors.New(http.StatusBadRequest, OpenAILoginToOAuthInvalidAccountReason, "account is not an OpenAI Login account")
	}
	account, err = s.accountRepo.GetByID(ctx, input.AccountID)
	if err != nil {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthUpdateFailedReason, "failed to load openai login account").WithCause(err)
	}
	if account == nil {
		return nil, infraerrors.New(http.StatusBadRequest, OpenAILoginToOAuthInvalidAccountReason, "account is not an OpenAI Login account")
	}
	if !IsOpenAIWebAccount(account) {
		return nil, infraerrors.New(http.StatusBadRequest, OpenAILoginToOAuthInvalidAccountReason, "account is not an OpenAI Login account")
	}

	ctx = WithOpenAILoginAccount(ctx, account.ID)
	loginCredentials, err := prepareOpenAILoginCredentials(ctx, s.accountRepo, account, input.LoginMethod, input.Email, input.Password, input.TOTPSecret, input.TOTPMode)
	if err != nil {
		return nil, err
	}
	credential, err := openAILoginBrowserSessionCredentialFromAccount(account)
	if loginCredentials.LoginMethod == OpenAILoginMethodPasswordTOTP {
		credential = nil
		err = nil
	}
	if err != nil {
		return nil, err
	}
	if loginCredentials.LoginMethod != OpenAILoginMethodPasswordTOTP && openAILoginSessionCredentialEmpty(credential) {
		return nil, infraerrors.New(http.StatusConflict, OpenAILoginToOAuthSessionMissingReason, "openai login session credential is missing; please reauthorize first")
	}

	providerID := account.GetCredentialAsInt64(openAILoginCredentialMailProviderIDKey)
	mailboxID := account.GetCredentialAsInt64(openAILoginCredentialMailboxIDKey)
	var provider *MailCodeProvider
	mailbox := &MailCodeMailbox{Email: loginCredentials.Email}
	if loginCredentials.LoginMethod != OpenAILoginMethodPasswordTOTP {
		if providerID <= 0 || mailboxID <= 0 {
			return nil, infraerrors.New(http.StatusConflict, OpenAILoginToOAuthOTPMailboxRequiredReason, "openai login account is missing mailbox metadata for oauth conversion")
		}

		provider, err = s.resolveLoginToOAuthMailProvider(ctx, providerID)
		if err != nil {
			return nil, err
		}
		mailbox, err = s.resolveLoginToOAuthMailbox(ctx, providerID, mailboxID, account.ID)
		if err != nil {
			return nil, err
		}
	} else {
		providerID, mailboxID = 0, 0
	}
	email := loginCredentials.Email
	if email == "" {
		email = normalizeOpenAILoginEmail(mailbox.Email)
	}
	if email == "" {
		return nil, infraerrors.New(http.StatusConflict, OpenAILoginToOAuthOTPMailboxRequiredReason, "openai login account is missing mailbox metadata for oauth conversion")
	}
	if provider != nil && MailCodeProviderRequiresCredentials(provider.Type) {
		if err := validateResolvedOpenAILoginMailbox(provider, mailbox, email, account.ID); err != nil {
			return nil, err
		}
		mailbox.Mailbox = normalizeOpenAILoginEmail(mailbox.Email)
	}
	mailboxName := strings.TrimSpace(mailbox.Mailbox)
	if mailboxName == "" {
		mailboxName = openAILoginMailboxNameFromEmail(mailbox.Email)
	}

	proxyID := account.ProxyID
	if input.ProxyID != nil {
		proxyID = input.ProxyID
	}
	proxyURL, err := s.resolveLoginToOAuthProxyURL(ctx, proxyID)
	if err != nil {
		return nil, err
	}
	tokenInfo, err := s.authorizeAndExchangeOAuth(ctx, "oauth", OpenAIAuthURLInput{
		ProxyID: proxyID, Platform: PlatformOpenAI, AccountType: AccountTypeWeb, Mode: "oauth", ClientID: input.ClientID,
	}, OpenAILoginToOAuthAuthorizeInput{
		Credential: credential, ProxyURL: proxyURL, Email: email,
		MailProviderID: providerID, MailProvider: provider, MailboxID: mailboxID, Mailbox: mailboxName,
		Profile: input.Profile, Password: &OpenAIAccountPasswordInput{Password: loginCredentials.Password}, WorkspaceSelector: s,
		LoginMethod: loginCredentials.LoginMethod, TOTPSecret: loginCredentials.TOTPSecret, TOTPMode: loginCredentials.TOTPMode, TOTPProvider: s, ManualOTPProvider: s,
	})
	if err != nil {
		return nil, err
	}
	fallbackEmail := ""
	if provider != nil && MailCodeProviderRequiresCredentials(provider.Type) {
		fallbackEmail = email
	}
	newCredentials := s.buildOpenAIOAuthAccountCredentials(tokenInfo, fallbackEmail)
	newCredentials["authorized_email"] = normalizeOpenAILoginEmail(email)
	recordOpenAIAuthorizedIdentity(newCredentials, tokenInfo.verifiedEmail, tokenInfo.RefreshToken)
	newExtra := migrateOpenAILoginToOAuthExtra(account.Extra, providerID, mailboxID, s.currentTime())

	original := cloneOpenAILoginToOAuthAccount(account)
	updated := cloneOpenAILoginToOAuthAccount(account)
	updated.Type = AccountTypeOAuth
	updated.Credentials = newCredentials
	updated.Extra = newExtra
	updated.ErrorMessage = ""
	updated.RateLimitedAt = nil
	updated.RateLimitResetAt = nil
	updated.OverloadUntil = nil
	updated.TempUnschedulableUntil = nil
	updated.TempUnschedulableReason = ""

	emitOpenAILoginServiceFlowPhase(ctx, "oauth", "update_account", "update openai login account to oauth", map[string]string{"account_id": strconv.FormatInt(account.ID, 10)})
	if err := finalizeOpenAILoginAccount(ctx, s.accountRepo, updated, email); err != nil {
		if infraerrors.IsConflict(err) {
			return nil, err
		}
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthUpdateFailedReason, "failed to update openai login account to oauth").WithCause(err)
	}
	writtenCredentials := cloneOpenAIWebCredentials(updated.Credentials)
	mailboxUnbound := false
	if s.mailboxRepo != nil {
		emitOpenAILoginServiceFlowPhase(ctx, "oauth", "unbind_mailbox", "unbind openai login mailbox", map[string]string{"account_id": strconv.FormatInt(account.ID, 10)})
		if err := s.mailboxRepo.UnbindAccount(ctx, account.ID); err != nil {
			return nil, s.rollbackConvertedAccount(ctx, original, err, "failed to unbind openai login mailbox after oauth conversion", false, writtenCredentials)
		}
		mailboxUnbound = true
	}
	if s.tokenCache != nil {
		emitOpenAILoginServiceFlowPhase(ctx, "oauth", "delete_cache", "delete stale openai token cache", nil)
		if err := s.tokenCache.DeleteAccessToken(ctx, OpenAITokenCacheKey(updated)); err != nil {
			return nil, s.rollbackConvertedAccount(ctx, original, err, "failed to delete stale openai token cache after oauth conversion", mailboxUnbound, writtenCredentials)
		}
	}
	emitOpenAILoginServiceFlowPhase(ctx, "oauth", "success", "converted openai login account to oauth", map[string]string{"account_id": strconv.FormatInt(updated.ID, 10)})
	return updated, nil
}

func (s *OpenAILoginToOAuthService) CreateOAuthFromEmailOTP(ctx context.Context, input OpenAILoginCreateOAuthInput) (account *Account, err error) {
	input.OAuthFlow, err = NormalizeOpenAIOAuthFlow(input.OAuthFlow)
	if err != nil {
		return nil, err
	}
	if input.OAuthFlow == "siwc" {
		return s.authorizeSIWCFromLogin(ctx, OpenAILoginReauthorizeOAuthInput{
			OAuthFlow: input.OAuthFlow, AccountID: input.AccountID, AdminID: input.AdminID,
			LoginMethod: input.LoginMethod, Email: input.Email, Password: input.Password,
			TOTPSecret: input.TOTPSecret, TOTPMode: input.TOTPMode, MailProviderID: input.MailProviderID,
			MailboxID: input.MailboxID, ProxyID: input.ProxyID, OAuthProxyID: input.OAuthProxyID,
			Profile: input.Profile,
		}, input.CreateShadow)
	}
	if input.CreateShadow != nil {
		return nil, siwcBadRequest("FLOW_MISMATCH", "create_shadow requires the SIWC authorization flow")
	}
	emitOpenAILoginServiceFlowPhase(ctx, "oauth_create", "start_login", "start openai login for oauth account", map[string]string{"email": normalizeOpenAILoginEmail(input.Email)})
	defer func() {
		if err != nil {
			emitOpenAILoginServiceFlowError(ctx, "oauth_create", "error", err)
		}
	}()
	if s == nil || s.accountRepo == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, OpenAILoginToOAuthUpdateFailedReason, "openai login to oauth service is not configured")
	}
	ctx = withOpenAICodexOAuthProgress(ctx)
	flowProxyID := input.ProxyID
	if input.OAuthProxyID != nil {
		flowProxyID = input.OAuthProxyID
	}
	loginCredentials, err := prepareOpenAILoginCredentials(ctx, s.accountRepo, nil, input.LoginMethod, input.Email, input.Password, input.TOTPSecret, input.TOTPMode)
	if err != nil {
		return nil, err
	}
	result, err := s.loginAndExchangeOAuthFromEmailOTP(ctx, "oauth_create", loginCredentials.Email, input.MailProviderID, input.MailboxID, flowProxyID, 0, input.Profile, &OpenAIAccountPasswordInput{Password: loginCredentials.Password}, loginCredentials)
	if err != nil {
		return nil, err
	}

	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = result.email
	}
	account = &Account{
		Name:        name,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Credentials: s.buildOpenAIOAuthAccountCredentials(result.tokenInfo, result.email),
		Extra: map[string]any{
			openAIOAuthWebBackendEnabledExtraKey: true,
		},
		ProxyID:            cloneInt64Ptr(input.ProxyID),
		Concurrency:        input.Concurrency,
		Priority:           input.Priority,
		Status:             StatusActive,
		Schedulable:        true,
		AutoPauseOnExpired: true,
	}
	applyOpenAILoginImageSizeTiers(account, input.Extra)
	loginCredentials.apply(account.Credentials)
	if result.createdPassword != "" {
		account.Credentials["password"] = result.createdPassword
	}
	account.Credentials["authorized_email"] = normalizeOpenAILoginEmail(result.email)
	recordOpenAIAuthorizedIdentity(account.Credentials, result.tokenInfo.verifiedEmail, result.tokenInfo.RefreshToken)
	if result.provider != nil && MailCodeProviderRequiresCredentials(result.provider.Type) {
		account.Extra["openai_oauth_mail_provider_id"] = result.providerID
		account.Extra["openai_oauth_mailbox_id"] = result.mailboxID
	}
	if account.Concurrency == 0 {
		account.Concurrency = 1
	}
	existing, err := findOpenAILoginIdentity(ctx, s.accountRepo, account)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		account, err = persistOpenAILoginRetryAccount(ctx, s.accountRepo, s.tokenCache, mergeOpenAIOAuthLoginRetryAccount(existing, account))
		if err != nil {
			return nil, err
		}
	} else {
		emitOpenAICodexOAuthPhase(ctx, "persist_account", "Saving account")
		if err := s.accountRepo.Create(ctx, account); err != nil {
			return nil, fmt.Errorf("create openai oauth account: %w", err)
		}
		if len(input.GroupIDs) > 0 {
			if err := s.accountRepo.BindGroups(ctx, account.ID, input.GroupIDs); err != nil {
				_ = s.accountRepo.Delete(ctx, account.ID)
				return nil, fmt.Errorf("bind groups: %w", err)
			}
			account.GroupIDs = append([]int64(nil), input.GroupIDs...)
		}
	}
	emitOpenAICodexOAuthPhase(ctx, "success", "Codex authorization complete")
	return account, nil
}

func (s *OpenAILoginToOAuthService) ReauthorizeOAuthFromEmailOTP(ctx context.Context, input OpenAILoginReauthorizeOAuthInput) (account *Account, err error) {
	input.OAuthFlow, err = NormalizeOpenAIOAuthFlow(input.OAuthFlow)
	if err != nil {
		return nil, err
	}
	emitOpenAILoginServiceFlowPhase(ctx, "oauth_reauthorize", "load_account", "load openai oauth account", map[string]string{"account_id": strconv.FormatInt(input.AccountID, 10)})
	defer func() {
		if err != nil {
			emitOpenAILoginServiceFlowError(ctx, "oauth_reauthorize", "error", err)
		}
	}()
	if s == nil || s.accountRepo == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, OpenAILoginToOAuthUpdateFailedReason, "openai login to oauth service is not configured")
	}
	if input.AccountID <= 0 {
		return nil, infraerrors.New(http.StatusBadRequest, OpenAILoginToOAuthInvalidAccountReason, "account is not an OpenAI OAuth account")
	}
	account, err = s.accountRepo.GetByID(ctx, input.AccountID)
	if err != nil {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthUpdateFailedReason, "failed to load openai oauth account").WithCause(err)
	}
	if account == nil || account.ID != input.AccountID || account.Platform != PlatformOpenAI || account.Type != AccountTypeOAuth {
		return nil, infraerrors.New(http.StatusBadRequest, OpenAILoginToOAuthInvalidAccountReason, "account is not an OpenAI OAuth account")
	}
	if _, flowErr := NormalizeOpenAIOAuthFlow(account.GetCredential("oauth_flow")); flowErr != nil {
		return nil, flowErr
	}
	if account.IsOpenAISiwc() {
		var parentID int64
		if account.ParentAccountID != nil {
			parentID = *account.ParentAccountID
		}
		observeOpenAILoginSIWCTarget(ctx, parentID)
		if input.OAuthFlow != "" && input.OAuthFlow != "siwc" {
			return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_OAUTH_FLOW_MISMATCH", "authorization flow does not match the account")
		}
		return s.authorizeSIWCFromLogin(ctx, input, nil)
	}
	if account.IsShadow() {
		return nil, infraerrors.New(http.StatusBadRequest, OpenAILoginToOAuthInvalidAccountReason, "reauthorization requires an account with its own OAuth credentials")
	}
	if input.OAuthFlow != "" && input.OAuthFlow != "codex" {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_OAUTH_FLOW_MISMATCH", "authorization flow does not match the account")
	}
	if workspaceID, unattended := openAILoginUnattendedWorkspace(ctx); unattended && (workspaceID == "" || workspaceID != account.GetCredential("chatgpt_account_id")) {
		return nil, openAILoginManualRequired()
	}

	ctx = withOpenAICodexOAuthProgress(WithOpenAILoginAccount(ctx, account.ID))
	loginCredentials, err := prepareOpenAILoginCredentials(ctx, s.accountRepo, account, input.LoginMethod, input.Email, input.Password, input.TOTPSecret, input.TOTPMode)
	if err != nil {
		return nil, err
	}
	email := loginCredentials.Email
	if email == "" {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_TO_OAUTH_EMAIL_REQUIRED", "email is required")
	}
	providerID := input.MailProviderID
	if providerID <= 0 {
		providerID = account.GetCredentialAsInt64(openAILoginCredentialMailProviderIDKey)
	}
	mailboxID := input.MailboxID
	if mailboxID <= 0 && !input.IgnoreStoredMailboxID && email == normalizeOpenAILoginEmail(account.GetCredential("email")) {
		mailboxID = account.GetCredentialAsInt64(openAILoginCredentialMailboxIDKey)
	}
	accountProxyID := account.ProxyID
	if input.ProxyID != nil {
		accountProxyID = cloneInt64Ptr(input.ProxyID)
	}
	flowProxyID := accountProxyID
	if input.OAuthProxyID != nil {
		flowProxyID = input.OAuthProxyID
	}

	password := &OpenAIAccountPasswordInput{Password: loginCredentials.Password}
	if loginCredentials.LoginMethod == OpenAILoginMethodPasswordTOTP {
		providerID, mailboxID = 0, 0
	}
	original := cloneOpenAILoginToOAuthAccount(account)
	result, err := s.loginAndExchangeOAuthFromEmailOTP(ctx, "oauth_reauthorize", email, providerID, mailboxID, flowProxyID, account.ID, input.Profile, password, loginCredentials)
	if err != nil {
		return nil, err
	}
	if workspaceID, unattended := openAILoginUnattendedWorkspace(ctx); unattended && (result.tokenInfo == nil || result.tokenInfo.ChatGPTAccountID != workspaceID) {
		return nil, openAILoginManualRequired()
	}
	if result.tokenInfo == nil || strings.TrimSpace(result.tokenInfo.AccessToken) == "" {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthTokenExchangeFailedReason, "openai oauth exchange returned no access token")
	}
	newCredentials := s.buildOpenAIOAuthAccountCredentials(result.tokenInfo, result.email)
	newCredentials["login_method"] = loginCredentials.LoginMethod
	newCredentials["authorized_email"] = normalizeOpenAILoginEmail(result.email)
	account.Credentials = mergeOpenAIOAuthReauthorizationCredentials(account.Credentials, newCredentials)
	recordOpenAIAuthorizedIdentity(account.Credentials, result.tokenInfo.verifiedEmail, result.tokenInfo.RefreshToken)
	var extra map[string]any
	if result.provider != nil && MailCodeProviderRequiresCredentials(result.provider.Type) {
		extra = map[string]any{
			"openai_oauth_mail_provider_id": result.providerID,
			"openai_oauth_mailbox_id":       result.mailboxID,
		}
	}
	account.ProxyID = cloneInt64Ptr(accountProxyID)
	writer, ok := s.accountRepo.(openAIOAuthReauthorizationRepository)
	if !ok {
		return nil, infraerrors.New(http.StatusInternalServerError, OpenAILoginToOAuthUpdateFailedReason, "atomic OAuth authorization storage is unavailable")
	}
	if s.tokenCache != nil {
		emitOpenAICodexOAuthPhase(ctx, "delete_cache", "Clearing stale token cache")
		if err := s.tokenCache.DeleteAccessToken(ctx, OpenAITokenCacheKey(original)); err != nil {
			return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthUpdateFailedReason, "failed to delete stale openai token cache before oauth reauthorization").WithCause(err)
		}
	}
	emitOpenAICodexOAuthPhase(ctx, "persist_account", "Saving account")
	if err := writer.FinalizeOpenAIOAuthReauthorization(ctx, original, account, result.email, extra); err != nil {
		if infraerrors.IsConflict(err) {
			return nil, err
		}
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthUpdateFailedReason, "failed to update openai oauth account credentials").WithCause(err)
	}
	if s.tokenCache != nil {
		emitOpenAICodexOAuthPhase(ctx, "sync_cache", "Synchronizing token cache")
		if err := s.tokenCache.DeleteAccessToken(ctx, OpenAITokenCacheKey(account)); err != nil {
			slog.Warn("openai_oauth_reauthorization_token_cache_delete_after_update_failed", "account_id", account.ID, "error", err)
		}
	}
	emitOpenAICodexOAuthPhase(ctx, "success", "Codex authorization complete")
	return account, nil
}

// The finalization writer returns the saved account through authorized.
type openAIOAuthReauthorizationRepository interface {
	FinalizeOpenAIOAuthReauthorization(ctx context.Context, previous, authorized *Account, expectedEmail string, extra map[string]any) error
}

type openAILoginToOAuthEmailOTPResult struct {
	createdPassword string
	credential      *OpenAILoginSessionCredential
	tokenInfo       *OpenAITokenInfo
	provider        *MailCodeProvider
	mailbox         *MailCodeMailbox
	email           string
	providerID      int64
	mailboxID       int64
	proxyURL        string
}

func (s *OpenAILoginToOAuthService) loginAndExchangeOAuthFromEmailOTP(ctx context.Context, flow, email string, providerID, mailboxID int64, proxyID *int64, allowedAccountID int64, profile *OpenAIAccountProfileInput, password *OpenAIAccountPasswordInput, loginInputs ...*openAILoginCredentials) (*openAILoginToOAuthEmailOTPResult, error) {
	if s == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, OpenAILoginToOAuthUpdateFailedReason, "openai login to oauth service is not configured")
	}
	if s.oauthService == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, OpenAILoginToOAuthTokenExchangeFailedReason, "openai oauth service is not configured")
	}
	if s.authClient == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, OpenAILoginToOAuthAuthorizationFailedReason, "openai login to oauth client is not configured")
	}

	email = normalizeOpenAILoginEmail(email)
	if email == "" {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_EMAIL_REQUIRED", "email is required")
	}
	var provider *MailCodeProvider
	var mailbox *MailCodeMailbox
	mailboxName := openAILoginMailboxNameFromEmail(email)
	if providerID > 0 {
		var err error
		provider, mailbox, err = s.resolveOpenAILoginToOAuthEmailOTPMailbox(ctx, providerID, mailboxID, email, allowedAccountID)
		if err != nil {
			return nil, err
		}
		mailboxID = mailbox.ID
		mailboxName = strings.TrimSpace(mailbox.Mailbox)
		if mailboxName == "" {
			mailboxName = openAILoginMailboxNameFromEmail(email)
		}
	} else {
		mailboxID = 0
	}
	proxyURL, err := s.resolveLoginToOAuthProxyURL(ctx, proxyID)
	if err != nil {
		return nil, err
	}

	emitOpenAILoginServiceFlowPhase(ctx, flow, "generate_auth_url", "generate openai oauth authorization url", nil)
	authURL, err := s.oauthService.GenerateAuthURLForContext(ctx, OpenAIAuthURLInput{
		ProxyID:     proxyID,
		Platform:    PlatformOpenAI,
		AccountType: AccountTypeOAuth,
	})
	if err != nil {
		return nil, err
	}
	if authURL == nil {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthAuthorizationFailedReason, "failed to generate openai oauth authorization url")
	}
	state := extractOAuthStateFromAuthURL(authURL.AuthURL)
	emitOpenAILoginServiceFlowPhase(ctx, flow, "authorize", "authorize openai oauth directly", nil)
	manualOTPProvider := OpenAIEmailOTPManualProvider(s)
	loginInput := &openAILoginCredentials{LoginMethod: OpenAILoginMethodEmailOTP}
	if len(loginInputs) > 0 && loginInputs[0] != nil {
		loginInput = loginInputs[0]
	}
	var createdPassword string
	authorizeResult, err := s.authClient.AuthorizeOAuthFromLoginSession(ctx, OpenAILoginToOAuthAuthorizeInput{
		CreatedPassword: &createdPassword,
		LoginMethod:     loginInput.LoginMethod, TOTPSecret: loginInput.TOTPSecret, TOTPMode: loginInput.TOTPMode, TOTPProvider: s,
		AuthURL:           authURL.AuthURL,
		State:             state,
		RedirectURI:       authURL.RedirectURI,
		ProxyURL:          proxyURL,
		Email:             email,
		MailProviderID:    providerID,
		MailProvider:      provider,
		MailboxID:         mailboxID,
		Mailbox:           mailboxName,
		Profile:           profile,
		Password:          cloneOpenAIAccountPasswordInput(password),
		WorkspaceSelector: s,
		ManualOTPProvider: manualOTPProvider,
	})

	if err != nil {
		return nil, err
	}
	if authorizeResult == nil || strings.TrimSpace(authorizeResult.Code) == "" {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthCallbackNotReachedReason, "openai oauth callback did not return an authorization code")
	}
	resultState := strings.TrimSpace(authorizeResult.State)
	if resultState == "" {
		resultState = state
	}
	tokenInfo, err := s.oauthService.ExchangeCodeWithSession(ctx, authURL.SessionID, authorizeResult.Code, resultState, proxyURL)
	if err != nil {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthTokenExchangeFailedReason, "failed to exchange openai oauth authorization code").WithCause(err)
	}
	return &openAILoginToOAuthEmailOTPResult{
		createdPassword: createdPassword,
		tokenInfo:       tokenInfo,
		provider:        provider,
		mailbox:         mailbox,
		email:           email,
		providerID:      providerID,
		mailboxID:       mailboxID,
		proxyURL:        proxyURL,
	}, nil
}

// authorizeAndExchangeOAuth keeps the selected client and callback bound to the OAuth session.
func (s *OpenAILoginToOAuthService) authorizeAndExchangeOAuth(ctx context.Context, flow string, authInput OpenAIAuthURLInput, input OpenAILoginToOAuthAuthorizeInput) (*OpenAITokenInfo, error) {
	if s == nil || s.oauthService == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, OpenAILoginToOAuthTokenExchangeFailedReason, "openai oauth service is not configured")
	}
	if s.authClient == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, OpenAILoginToOAuthAuthorizationFailedReason, "openai login to oauth client is not configured")
	}
	emitOpenAILoginServiceFlowPhase(ctx, flow, "generate_auth_url", "generate openai oauth authorization url", nil)
	authURL, err := s.oauthService.GenerateAuthURLForContext(ctx, authInput)
	if err != nil {
		return nil, err
	}
	if authURL == nil {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthAuthorizationFailedReason, "failed to generate openai oauth authorization url")
	}
	input.AuthURL = authURL.AuthURL
	input.State = extractOAuthStateFromAuthURL(authURL.AuthURL)
	input.RedirectURI = authURL.RedirectURI
	message := "authorize openai oauth from login session"
	if input.Credential == nil {
		message = "authorize openai oauth directly"
	}
	emitOpenAILoginServiceFlowPhase(ctx, flow, "authorize", message, nil)
	result, err := s.authClient.AuthorizeOAuthFromLoginSession(ctx, input)
	if err != nil {
		return nil, err
	}
	if result == nil || strings.TrimSpace(result.Code) == "" {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthCallbackNotReachedReason, "openai oauth callback did not return an authorization code")
	}
	state := strings.TrimSpace(result.State)
	if state == "" {
		state = input.State
	}
	emitOpenAILoginServiceFlowPhase(ctx, flow, "exchange_code", "exchange openai oauth authorization code", nil)
	tokenInfo, err := s.oauthService.ExchangeCodeWithSession(ctx, authURL.SessionID, result.Code, state, input.ProxyURL)
	if err != nil {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthTokenExchangeFailedReason, "failed to exchange openai oauth authorization code").WithCause(err)
	}
	return tokenInfo, nil
}

func (s *OpenAILoginToOAuthService) waitOpenAILoginToOAuthEmailOTPWithRetry(ctx context.Context, flow string, provider *MailCodeProvider, mailbox *MailCodeMailbox, since time.Time, challenge *OpenAILoginChallenge, proxyURL string) (*MailCodeOTPResult, error) {
	mailboxName := ""
	if mailbox != nil {
		mailboxName = mailbox.Mailbox
	}
	attemptSince := since
	var lastErr error
	for attempt := 1; attempt <= 2; attempt++ {
		emitOpenAILoginServiceFlowPhase(ctx, flow, "wait_otp", "wait for openai email otp", map[string]string{"mailbox": mailboxName, "attempt": fmt.Sprint(attempt)})
		otpCtx, cancel := context.WithTimeout(ctx, s.otpWaitTimeout)
		otp, err := s.fetcher.WaitForOpenAICode(otpCtx, provider, mailboxName, attemptSince)
		cancel()
		if err == nil && otp != nil && strings.TrimSpace(otp.Code) != "" {
			return otp, nil
		}
		if err != nil {
			if IsTerminalMailCodeError(err) {
				return nil, err
			}
			lastErr = err
		}
		if attempt == 2 {
			break
		}
		resendSince := s.currentTime().Add(-openAILoginEmailOTPSinceLookback)
		emitOpenAILoginServiceFlowPhase(ctx, flow, "resend_otp", "resend openai email otp", map[string]string{"mailbox": mailboxName, "attempt": fmt.Sprint(attempt + 1)})
		if err := s.loginClient.ResendEmailOTP(ctx, challenge, proxyURL); err != nil {
			return nil, err
		}
		attemptSince = resendSince
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, nil
}

func (s *OpenAILoginToOAuthService) resolveOpenAILoginToOAuthEmailOTPMailbox(ctx context.Context, providerID, mailboxID int64, email string, allowedAccountID int64) (*MailCodeProvider, *MailCodeMailbox, error) {
	return resolveOpenAILoginMailBinding(ctx, s.providerRepo, s.mailboxRepo, providerID, mailboxID, email, allowedAccountID)
}

func (s *OpenAILoginToOAuthService) buildOpenAIOAuthAccountCredentials(tokenInfo *OpenAITokenInfo, email string) map[string]any {
	if tokenInfo == nil {
		tokenInfo = &OpenAITokenInfo{}
	}
	credentials := s.oauthService.BuildAccountCredentials(tokenInfo)
	if strings.TrimSpace(tokenInfo.RefreshToken) != "" {
		credentials[OpenAIHasRefreshTokenCredentialKey] = true
	}
	if normalizeOpenAILoginEmail(tokenInfo.Email) == "" {
		if normalizedEmail := normalizeOpenAILoginEmail(email); normalizedEmail != "" {
			credentials["email"] = normalizedEmail
		}
	}
	credentials["_token_version"] = s.currentTime().UnixMilli()
	return credentials
}

func openAILoginToOAuthReauthorizationPassword(input *OpenAIAccountPasswordInput, account *Account) *OpenAIAccountPasswordInput {
	password := cloneOpenAIAccountPasswordInput(input)
	if password != nil && strings.TrimSpace(password.Password) != "" {
		return password
	}
	if account == nil {
		return nil
	}
	storedPassword := strings.TrimSpace(account.GetCredential("password"))
	if storedPassword == "" {
		return nil
	}
	return &OpenAIAccountPasswordInput{Password: storedPassword}
}

func mergeOpenAIOAuthReauthorizationCredentials(oldCredentials, newCredentials map[string]any) map[string]any {
	merged := cloneOpenAILoginToOAuthMap(newCredentials)
	if merged == nil {
		merged = map[string]any{}
	}
	for key, value := range oldCredentials {
		if _, exists := merged[key]; exists || openAIOAuthReauthorizationDropsOldCredential(key) {
			continue
		}
		merged[key] = value
	}
	if !openAILoginMetadataIdentityChanged(oldCredentials, stringCredential(newCredentials, "email"), stringCredential(newCredentials, "chatgpt_account_id"), stringCredential(newCredentials, "chatgpt_user_id")) {
		if manual := stringCredential(oldCredentials, "plan_type"); manual != "" {
			merged["plan_type"] = manual
		}
		metadata := &OpenAILoginSessionCredential{PlanType: stringCredential(newCredentials, "chatgpt_plan_type"), SubscriptionExpiresAt: stringCredential(newCredentials, "subscription_expires_at")}
		preserveOpenAILoginSubscription(metadata, oldCredentials)
		if metadata.PlanType != "" {
			merged["chatgpt_plan_type"] = metadata.PlanType
		}
		if metadata.SubscriptionExpiresAt != "" {
			merged["subscription_expires_at"] = metadata.SubscriptionExpiresAt
		}
	}
	return merged
}

func openAIOAuthReauthorizationDropsOldCredential(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "access_token",
		"refresh_token",
		"id_token",
		"expires_at",
		"client_id",
		"chatgpt_account_id",
		"chatgpt_user_id",
		"organization_id",
		"plan_type",
		"chatgpt_plan_type",
		"subscription_expires_at",
		OpenAIHasRefreshTokenCredentialKey,
		"_token_version",
		"session",
		"cookie_header",
		"cookies",
		"login_method",
		openAILoginCredentialMailProviderIDKey,
		openAILoginCredentialMailboxIDKey,
		"updated_at":
		return true
	default:
		return false
	}
}

func (s *OpenAILoginToOAuthService) rollbackConvertedAccount(ctx context.Context, original *Account, cause error, message string, mailboxUnbound bool, expectedCredentials map[string]any) error {
	if s != nil && s.accountRepo != nil && original != nil {
		var rollbackErr error
		if writer, ok := s.accountRepo.(AccountLoginFinalizationRepository); ok {
			rollbackErr = writer.RestoreAccountPreservingLogin(ctx, original, expectedCredentials)
		} else {
			rollbackErr = updateOpenAILoginAccount(ctx, s.accountRepo, original)
		}
		if rollbackErr != nil {
			return infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthUpdateFailedReason, message).WithCause(cause).WithMetadata(map[string]string{
				"rollback_failed": "true",
				"rollback_error":  rollbackErr.Error(),
			})
		}
	}
	if mailboxUnbound && s != nil && s.mailboxRepo != nil && original != nil {
		providerID := original.GetCredentialAsInt64(openAILoginCredentialMailProviderIDKey)
		mailboxID := original.GetCredentialAsInt64(openAILoginCredentialMailboxIDKey)
		if providerID > 0 && mailboxID > 0 {
			if rebindErr := s.mailboxRepo.BindAccount(ctx, mailboxID, original.ID); rebindErr != nil {
				return infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthUpdateFailedReason, message).WithCause(cause).WithMetadata(map[string]string{
					"mailbox_rebind_failed": "true",
					"mailbox_rebind_error":  rebindErr.Error(),
				})
			}
		}
	}
	return infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthUpdateFailedReason, message).WithCause(cause)
}

func (s *OpenAILoginToOAuthService) resolveLoginToOAuthMailProvider(ctx context.Context, providerID int64) (*MailCodeProvider, error) {
	if s.providerRepo == nil {
		return nil, infraerrors.New(http.StatusConflict, OpenAILoginToOAuthOTPMailboxRequiredReason, "openai login mail provider repository is not configured")
	}
	provider, err := s.providerRepo.GetByID(ctx, providerID)
	if err != nil || provider == nil {
		return nil, infraerrors.New(http.StatusConflict, OpenAILoginToOAuthOTPMailboxRequiredReason, "openai login mail provider is required for oauth conversion")
	}
	if !provider.Enabled {
		return nil, infraerrors.New(http.StatusConflict, OpenAILoginToOAuthOTPMailboxRequiredReason, "openai login mail provider is disabled")
	}
	return provider, nil
}

func (s *OpenAILoginToOAuthService) resolveLoginToOAuthMailbox(ctx context.Context, providerID, mailboxID int64, accountID int64) (*MailCodeMailbox, error) {
	if s.mailboxRepo == nil {
		return nil, infraerrors.New(http.StatusConflict, OpenAILoginToOAuthOTPMailboxRequiredReason, "openai login mailbox repository is not configured")
	}
	mailbox, err := s.mailboxRepo.GetByProviderAndID(ctx, providerID, mailboxID)
	if err != nil || mailbox == nil {
		return nil, infraerrors.New(http.StatusConflict, OpenAILoginToOAuthOTPMailboxRequiredReason, "openai login mailbox is required for oauth conversion")
	}
	if mailbox.BoundAccountID != nil && *mailbox.BoundAccountID != accountID {
		return nil, infraerrors.New(http.StatusConflict, OpenAILoginToOAuthOTPMailboxRequiredReason, "openai login mailbox is bound to another account")
	}
	return mailbox, nil
}

func (s *OpenAILoginToOAuthService) resolveLoginToOAuthProxyURL(ctx context.Context, proxyID *int64) (string, error) {
	if proxyID == nil {
		return "", nil
	}
	if *proxyID <= 0 {
		return "", infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_TO_OAUTH_PROXY_NOT_FOUND", "proxy not found")
	}
	proxyRepo := s.proxyRepo
	if proxyRepo == nil && s.oauthService != nil {
		proxyRepo = s.oauthService.proxyRepo
	}
	if proxyRepo == nil {
		return "", infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_TO_OAUTH_PROXY_NOT_FOUND", "proxy not found")
	}
	proxy, err := proxyRepo.GetByID(ctx, *proxyID)
	if err != nil {
		return "", infraerrors.Newf(http.StatusBadRequest, "OPENAI_LOGIN_TO_OAUTH_PROXY_NOT_FOUND", "proxy not found: %v", err)
	}
	if proxy == nil {
		return "", infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_TO_OAUTH_PROXY_NOT_FOUND", "proxy not found")
	}
	var resolver *ProxyResolver
	if s.oauthService != nil {
		resolver = s.oauthService.proxyResolver
	}
	proxyURL, err := ResolveAccountProxyURL(ctx, resolver, &Account{ProxyID: proxyID, Proxy: proxy}, openAIOAuthTokenEndpoint)
	if err != nil {
		return "", infraerrors.Newf(http.StatusBadRequest, "OPENAI_LOGIN_TO_OAUTH_PROXY_NOT_FOUND", "resolve proxy: %v", err)
	}
	return proxyURL, nil
}

func (s *OpenAILoginToOAuthService) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func openAILoginSessionCredentialEmpty(credential *OpenAILoginSessionCredential) bool {
	if credential == nil {
		return true
	}
	return strings.TrimSpace(credential.AccessToken) == "" && strings.TrimSpace(credential.CookieHeader) == "" && len(credential.Cookies) == 0
}

func migrateOpenAILoginToOAuthExtra(extra map[string]any, providerID, mailboxID int64, now time.Time) map[string]any {
	out := make(map[string]any)
	for _, key := range []string{"openai_passthrough", "codex_cli_only", "model_mapping", "openai_compact_mode"} {
		if value, ok := extra[key]; ok {
			out[key] = value
		}
	}
	if route, ok := extra["openai_images_oauth_route"]; ok {
		out["openai_images_oauth_route"] = route
	}
	if now.IsZero() {
		now = time.Now()
	}
	out["migrated_from"] = AccountTypeWeb
	out["migrated_at"] = now.UTC().Format(time.RFC3339)
	out["previous_mail_provider_id"] = providerID
	out["previous_mailbox_id"] = mailboxID
	out[openAIOAuthWebBackendEnabledExtraKey] = true
	return out
}

func extractOAuthStateFromAuthURL(rawURL string) string {
	parsed, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil || parsed == nil || parsed.URL == nil {
		return ""
	}
	return parsed.URL.Query().Get("state")
}

func cloneOpenAILoginToOAuthAccount(in *Account) *Account {
	if in == nil {
		return nil
	}
	out := *in
	out.Credentials = cloneOpenAILoginToOAuthMap(in.Credentials)
	out.Extra = cloneOpenAILoginToOAuthMap(in.Extra)
	out.GroupIDs = append([]int64(nil), in.GroupIDs...)
	if in.ProxyID != nil {
		id := *in.ProxyID
		out.ProxyID = &id
	}
	return &out
}

func cloneOpenAILoginToOAuthMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}
