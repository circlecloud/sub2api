package service

import (
	"context"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type openAILoginSIWCAuthorization interface {
	EnsureSIWCShadowParentIdentity(context.Context, *Account) (*Account, error)
	GenerateAuthURLForContext(context.Context, OpenAIAuthURLInput) (*OpenAIAuthURLResult, error)
	CompleteSIWCAuthorization(context.Context, *OpenAIExchangeCodeInput) (*Account, error)
}

// Login inputs stay in memory until SIWC completion validates the identity and
// saves the inputs with the verified token set.
func (s *OpenAILoginToOAuthService) authorizeSIWCFromLogin(ctx context.Context, input OpenAILoginReauthorizeOAuthInput, createShadow *SIWCCreateShadowInput) (*Account, error) {
	observeOpenAILoginSIWCPhase(ctx, "prepare_login")
	if err := validateSIWCAccountTarget(input.AccountID, input.AdminID, createShadow); err != nil {
		return nil, err
	}
	if owner := openAILoginOwnerID(ctx); adminaccess.RestrictedFromContext(ctx) != nil || (owner != 0 && owner != input.AdminID) {
		return nil, infraerrors.Forbidden("OPENAI_SIWC_ADMIN_REQUIRED", "SIWC authorization requires an administrator")
	}
	if s == nil || s.authClient == nil || s.accountRepo == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, OpenAILoginToOAuthAuthorizationFailedReason, "openai login authorization service is not configured")
	}
	authorization := s.siwcOAuth
	if authorization == nil && s.oauthService != nil {
		authorization = s.oauthService
	}
	if authorization == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, OpenAILoginToOAuthAuthorizationFailedReason, "SIWC authorization service is not configured")
	}
	if _, unattended := openAILoginUnattendedWorkspace(ctx); unattended {
		return nil, openAILoginManualRequired()
	}
	ctx = WithOpenAILoginAccount(WithOpenAILoginOwner(ctx, input.AdminID), input.AccountID)
	var account *Account
	var credentials, submitted *openAILoginCredentials
	var expectedParentIdentity string
	var err error
	var workspaceSelector OpenAIWorkspaceSelectionProvider = s
	if createShadow == nil {
		bound, err := s.accountRepo.GetByID(ctx, input.AccountID)
		if err != nil {
			return nil, err
		}
		if !bound.IsSIWCShadow() || bound.ID != input.AccountID {
			return nil, infraerrors.New(http.StatusBadRequest, OpenAILoginToOAuthInvalidAccountReason, "select a SIWC shadow account")
		}
		observeOpenAILoginSIWCTarget(ctx, *bound.ParentAccountID)
		if _, err := siwcBoundClientID(bound); err != nil {
			return nil, err
		}
		account = bound
		credentials, err = prepareOpenAILoginCredentials(ctx, s.accountRepo, account, input.LoginMethod, input.Email, input.Password, input.TOTPSecret, input.TOTPMode)
		if err != nil {
			return nil, err
		}
		submitted = credentials
	} else {
		prepared, err := s.prepareSIWCShadowCreationLogin(ctx, authorization, input, createShadow.ParentAccountID)
		if err != nil {
			return nil, err
		}
		credentials, submitted = &prepared.credentials, prepared.submitted
		expectedParentIdentity = prepared.parentIdentity
		if prepared.workspace != nil {
			workspaceSelector = prepared.workspace
		}
	}
	if credentials.Email == "" {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_EMAIL_REQUIRED", "email is required")
	}
	proxyID := input.ProxyID
	if input.OAuthProxyID != nil {
		proxyID = input.OAuthProxyID
	}
	providerID, mailboxID := input.MailProviderID, input.MailboxID
	if account != nil {
		if providerID <= 0 {
			providerID = account.GetCredentialAsInt64(openAILoginCredentialMailProviderIDKey)
		}
		if mailboxID <= 0 && !input.IgnoreStoredMailboxID && credentials.Email == normalizeOpenAILoginEmail(account.GetCredential("email")) {
			mailboxID = account.GetCredentialAsInt64(openAILoginCredentialMailboxIDKey)
		}
	}
	if credentials.LoginMethod == OpenAILoginMethodPasswordTOTP {
		providerID, mailboxID = 0, 0
	}
	var provider *MailCodeProvider
	var mailbox *MailCodeMailbox
	mailboxName := openAILoginMailboxNameFromEmail(credentials.Email)
	if providerID > 0 {
		provider, mailbox, err = s.resolveOpenAILoginToOAuthEmailOTPMailbox(ctx, providerID, mailboxID, credentials.Email, input.AccountID)
		if err != nil {
			return nil, err
		}
		mailboxID = mailbox.ID
		if strings.TrimSpace(mailbox.Mailbox) != "" {
			mailboxName = strings.TrimSpace(mailbox.Mailbox)
		}
	}
	emitOpenAILoginServiceFlowPhase(ctx, "siwc", "generate_auth_url", "generate SIWC authorization", nil)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	authURL, err := authorization.GenerateAuthURLForContext(ctx, OpenAIAuthURLInput{
		OAuthFlow: "siwc", AccountID: input.AccountID, CreateShadow: createShadow, AdminID: input.AdminID,
		Platform: PlatformOpenAI, AccountType: AccountTypeOAuth, ProxyID: proxyID, siwcLoginEmail: credentials.Email,
		siwcLoginParentIdentity: expectedParentIdentity,
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if authURL == nil || strings.ToLower(strings.TrimSpace(authURL.OAuthFlow)) != "siwc" || authURL.AccountID != input.AccountID {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthAuthorizationFailedReason, "SIWC authorization session does not match the account")
	}
	var createdPassword string
	observeOpenAILoginSIWCPhase(ctx, "browser_authorization")
	result, err := s.authClient.AuthorizeOAuthFromLoginSession(ctx, OpenAILoginToOAuthAuthorizeInput{
		OAuthFlow: "siwc", AgentName: authURL.AgentName, ClientID: authURL.ClientID,
		AuthURL: authURL.AuthURL, State: extractOAuthStateFromAuthURL(authURL.AuthURL), RedirectURI: authURL.RedirectURI,
		ProxyURL: authURL.ProxyURL, Email: credentials.Email, LoginMethod: credentials.LoginMethod,
		TOTPSecret: credentials.TOTPSecret, TOTPMode: credentials.TOTPMode, TOTPProvider: s,
		MailProviderID: providerID, MailProvider: provider, MailboxID: mailboxID, Mailbox: mailboxName,
		Profile: input.Profile, Password: &OpenAIAccountPasswordInput{Password: credentials.Password},
		CreatedPassword: &createdPassword, WorkspaceSelector: workspaceSelector, ManualOTPProvider: s,
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if result == nil || strings.TrimSpace(result.RedirectURL) == "" {
		return nil, infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthCallbackNotReachedReason, "SIWC authorization did not return a complete callback")
	}
	loginPatch := map[string]any{}
	submitted.apply(loginPatch)
	if createdPassword != "" && (createShadow == nil || submitted.LoginMethod == OpenAILoginMethodEmailOTP) {
		loginPatch["password"] = createdPassword
	}
	emitOpenAILoginServiceFlowPhase(ctx, "siwc", "complete", "complete SIWC authorization", nil)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return authorization.CompleteSIWCAuthorization(ctx, &OpenAIExchangeCodeInput{
		OAuthFlow: "siwc", AccountID: input.AccountID, AdminID: input.AdminID, SessionID: authURL.SessionID,
		CallbackURL: result.RedirectURL, CandidateClientIDs: append([]string(nil), result.CandidateClientIDs...),
		LoginCredentials: loginPatch,
	})
}

// SIWCShadowParentLoginHints reports the verified email and availability of reusable login secrets.
func SIWCShadowParentLoginHints(parent *Account) (email string, hasPassword, hasTOTP bool) {
	email, err := SIWCShadowParentEmail(parent)
	if err != nil {
		return "", false, false
	}
	password, totp := siwcShadowParentLoginSecrets(parent, email)
	return email, password != "", totp != ""
}

func siwcShadowParentLoginSecrets(parent *Account, authorizedEmail string) (password, totp string) {
	// The login-input email can differ from the verified identity after a pending sign-in.
	if storedOpenAILoginEmail(parent.Credentials) != authorizedEmail {
		return "", ""
	}
	storedPassword, _ := storedOpenAILoginField(parent.Credentials, "password")
	password, _ = storedPassword.(string)
	storedTOTP, _ := storedOpenAILoginField(parent.Credentials, "totp_secret")
	totp, _ = storedTOTP.(string)
	return password, totp
}

type siwcShadowCreationLogin struct {
	credentials    openAILoginCredentials
	submitted      *openAILoginCredentials
	parentIdentity string
	workspace      *siwcParentLoginWorkspace
}

func (s *OpenAILoginToOAuthService) prepareSIWCShadowCreationLogin(ctx context.Context, authorization openAILoginSIWCAuthorization, input OpenAILoginReauthorizeOAuthInput, parentID int64) (*siwcShadowCreationLogin, error) {
	parent, binding, err := prepareSIWCParentBinding(ctx, s.accountRepo, parentID, authorization.EnsureSIWCShadowParentIdentity)
	if err != nil {
		return nil, err
	}
	if err := validateSIWCShadowLoginEmail(input.Email, binding.email); err != nil {
		return nil, err
	}
	submitted, err := normalizeOpenAILoginCredentials(input.LoginMethod, binding.email, input.Password, input.TOTPSecret, input.TOTPMode, nil)
	if err != nil {
		return nil, err
	}
	prepared := &siwcShadowCreationLogin{credentials: *submitted, submitted: submitted, parentIdentity: binding.identity}
	if submitted.LoginMethod != OpenAILoginMethodPasswordTOTP {
		return prepared, nil
	}

	parentPassword, parentTOTP := siwcShadowParentLoginSecrets(parent, binding.email)
	if submitted.Password == "" {
		prepared.credentials.Password = parentPassword
	}
	if prepared.credentials.Password == "" {
		supplied, err := WaitForOpenAILoginCredentials(ctx, input.AccountID, []string{"password"})
		if err != nil {
			return nil, err
		}
		if err := validateSIWCShadowLoginEmail(supplied.Email, binding.email); err != nil {
			return nil, err
		}
		if supplied.TOTPSecret == "" {
			supplied.TOTPSecret = submitted.TOTPSecret
		}
		if supplied.TOTPMode == "" {
			supplied.TOTPMode = submitted.TOTPMode
		}
		submitted, err = normalizeOpenAILoginCredentials(submitted.LoginMethod, binding.email, supplied.Password, supplied.TOTPSecret, supplied.TOTPMode, nil)
		if err != nil {
			return nil, err
		}
		if submitted.Password == "" {
			return nil, infraerrors.BadRequest("OPENAI_LOGIN_CREDENTIALS_REQUIRED", "email and password are required")
		}
		prepared.credentials, prepared.submitted = *submitted, submitted
	}
	if submitted.TOTPMode == "auto" && submitted.TOTPSecret == "" {
		prepared.credentials.TOTPSecret = parentTOTP
	}
	if prepared.credentials.Password != submitted.Password || prepared.credentials.TOTPSecret != submitted.TOTPSecret {
		prepared.workspace = &siwcParentLoginWorkspace{
			selector: s, email: binding.email, workspaceID: strings.TrimSpace(parent.GetCredential("chatgpt_account_id")),
		}
	}
	return prepared, nil
}

func validateSIWCShadowLoginEmail(email, authorizedEmail string) error {
	if email = normalizeOpenAILoginEmail(email); email != "" && email != authorizedEmail {
		return siwcBadRequest("IDENTITY_MISMATCH", "the login email does not match the SIWC parent authorization")
	}
	return nil
}

type siwcParentLoginWorkspace struct {
	selector    OpenAIWorkspaceSelectionProvider
	email       string
	workspaceID string
}

func (p *siwcParentLoginWorkspace) WaitForOpenAIWorkspaceSelection(ctx context.Context, options []OpenAIWorkspaceOption) (string, error) {
	allowed := make([]OpenAIWorkspaceOption, 0, len(options))
	for _, option := range options {
		if err := p.ValidateOpenAIWorkspaceSelection(ctx, option.ID); err != nil {
			continue
		}
		if email := normalizeOpenAILoginEmail(option.Email); email != "" && email != p.email {
			continue
		}
		allowed = append(allowed, option)
	}
	if len(allowed) == 0 || (p.workspaceID != "" && len(allowed) != 1) {
		return "", openAILoginManualRequired()
	}
	return p.selector.WaitForOpenAIWorkspaceSelection(ctx, allowed)
}

func (p *siwcParentLoginWorkspace) ValidateOpenAIWorkspaceSelection(_ context.Context, workspaceID string) error {
	if workspaceID == "" || (p.workspaceID != "" && workspaceID != p.workspaceID) {
		return openAILoginManualRequired()
	}
	return nil
}
