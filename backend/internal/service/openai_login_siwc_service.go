package service

import (
	"context"
	"net/http"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type openAILoginSIWCAuthorization interface {
	GenerateAuthURLForContext(context.Context, OpenAIAuthURLInput) (*OpenAIAuthURLResult, error)
	CompleteSIWCAuthorization(context.Context, *OpenAIExchangeCodeInput) (*Account, error)
}

// Login inputs stay in memory until the common SIWC completion validates identity
// and atomically saves them alongside the new token set on the bound account.
func (s *OpenAILoginToOAuthService) authorizeSIWCFromLogin(ctx context.Context, input OpenAILoginReauthorizeOAuthInput) (*Account, error) {
	if s == nil || s.accountRepo == nil || s.authClient == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, OpenAILoginToOAuthAuthorizationFailedReason, "openai login authorization service is not configured")
	}
	authorization := s.siwcOAuth
	if authorization == nil && s.oauthService != nil {
		authorization = s.oauthService
	}
	if authorization == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, OpenAILoginToOAuthAuthorizationFailedReason, "SIWC authorization service is not configured")
	}
	if input.AccountID <= 0 {
		return nil, infraerrors.New(http.StatusBadRequest, OpenAILoginToOAuthInvalidAccountReason, "SIWC authorization requires an existing account")
	}
	account, err := s.accountRepo.GetByID(ctx, input.AccountID)
	if err != nil {
		return nil, err
	}
	if account == nil || !account.IsOpenAISiwc() {
		return nil, infraerrors.New(http.StatusBadRequest, OpenAILoginToOAuthInvalidAccountReason, "account is not an OpenAI SIWC account")
	}
	if _, unattended := openAILoginUnattendedWorkspace(ctx); unattended {
		// SIWC does not yet have a verified workspace identity suitable for unattended selection.
		return nil, openAILoginManualRequired()
	}
	ctx = WithOpenAILoginAccount(ctx, account.ID)
	credentials, err := prepareOpenAILoginCredentials(ctx, s.accountRepo, account, input.LoginMethod, input.Email, input.Password, input.TOTPSecret, input.TOTPMode)
	if err != nil {
		return nil, err
	}
	if credentials.Email == "" {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_EMAIL_REQUIRED", "email is required")
	}
	proxyID := input.ProxyID
	if input.OAuthProxyID != nil {
		proxyID = input.OAuthProxyID
	}
	providerID, mailboxID := input.MailProviderID, input.MailboxID
	if providerID <= 0 {
		providerID = account.GetCredentialAsInt64(openAILoginCredentialMailProviderIDKey)
	}
	if mailboxID <= 0 && !input.IgnoreStoredMailboxID && credentials.Email == normalizeOpenAILoginEmail(account.GetCredential("email")) {
		mailboxID = account.GetCredentialAsInt64(openAILoginCredentialMailboxIDKey)
	}
	if credentials.LoginMethod == OpenAILoginMethodPasswordTOTP {
		providerID, mailboxID = 0, 0
	}
	var provider *MailCodeProvider
	var mailbox *MailCodeMailbox
	mailboxName := openAILoginMailboxNameFromEmail(credentials.Email)
	if providerID > 0 {
		provider, mailbox, err = s.resolveOpenAILoginToOAuthEmailOTPMailbox(ctx, providerID, mailboxID, credentials.Email, account.ID)
		if err != nil {
			return nil, err
		}
		mailboxID = mailbox.ID
		if strings.TrimSpace(mailbox.Mailbox) != "" {
			mailboxName = strings.TrimSpace(mailbox.Mailbox)
		}
	}
	emitOpenAILoginServiceFlowPhase(ctx, "siwc", "generate_auth_url", "generate SIWC authorization", nil)
	authURL, err := authorization.GenerateAuthURLForContext(ctx, OpenAIAuthURLInput{OAuthFlow: "siwc", AccountID: account.ID, AdminID: input.AdminID, Platform: PlatformOpenAI, AccountType: AccountTypeOAuth, ProxyID: proxyID})
	if err != nil {
		return nil, err
	}
	if authURL == nil || strings.ToLower(strings.TrimSpace(authURL.OAuthFlow)) != "siwc" || authURL.AccountID != account.ID {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthAuthorizationFailedReason, "SIWC authorization session does not match the account")
	}
	var createdPassword string
	result, err := s.authClient.AuthorizeOAuthFromLoginSession(ctx, OpenAILoginToOAuthAuthorizeInput{
		OAuthFlow: "siwc", AgentName: authURL.AgentName, ClientID: authURL.ClientID,
		AuthURL: authURL.AuthURL, State: extractOAuthStateFromAuthURL(authURL.AuthURL), RedirectURI: authURL.RedirectURI,
		ProxyURL: authURL.ProxyURL, Email: credentials.Email, LoginMethod: credentials.LoginMethod,
		TOTPSecret: credentials.TOTPSecret, TOTPMode: credentials.TOTPMode, TOTPProvider: s,
		MailProviderID: providerID, MailProvider: provider, MailboxID: mailboxID, Mailbox: mailboxName,
		Profile: input.Profile, Password: &OpenAIAccountPasswordInput{Password: credentials.Password},
		CreatedPassword: &createdPassword, WorkspaceSelector: s, ManualOTPProvider: s,
	})
	if err != nil {
		return nil, err
	}
	if result == nil || strings.TrimSpace(result.RedirectURL) == "" {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthCallbackNotReachedReason, "SIWC authorization did not return a complete callback")
	}
	loginPatch := map[string]any{}
	credentials.apply(loginPatch)
	if createdPassword != "" {
		loginPatch["password"] = createdPassword
	}
	emitOpenAILoginServiceFlowPhase(ctx, "siwc", "complete", "complete SIWC authorization", nil)
	return authorization.CompleteSIWCAuthorization(ctx, &OpenAIExchangeCodeInput{
		OAuthFlow: "siwc", AccountID: account.ID, AdminID: input.AdminID, SessionID: authURL.SessionID,
		CallbackURL: result.RedirectURL, CandidateClientIDs: append([]string(nil), result.CandidateClientIDs...),
		LoginCredentials: loginPatch,
	})
}
