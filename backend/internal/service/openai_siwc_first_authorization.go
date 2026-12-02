package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

var errSIWCParentChanged = siwcBadRequest("PARENT_CHANGED", "the SIWC parent authorization changed; start a new authorization attempt")

type siwcParentBinding struct {
	id       int64
	identity string
	email    string
}

func loadSIWCParent(ctx context.Context, repo AccountRepository, parentID int64) (*Account, error) {
	if repo == nil {
		return nil, siwcBadRequest("NOT_CONFIGURED", "SIWC account storage is unavailable")
	}
	parent, err := repo.GetByID(ctx, parentID)
	if err != nil {
		return nil, err
	}
	if parent == nil || parent.ID != parentID {
		return nil, ErrAccountNotFound
	}
	return parent, nil
}

func siwcParentBindingFromAccount(parent *Account) (siwcParentBinding, error) {
	identity, err := SIWCShadowParentIdentity(parent)
	if err != nil {
		return siwcParentBinding{}, err
	}
	return siwcParentBinding{id: parent.ID, identity: identity, email: openAITrustedAuthorizedEmail(parent)}, nil
}

func readSIWCParentBinding(ctx context.Context, repo AccountRepository, parentID int64) (*Account, siwcParentBinding, error) {
	parent, err := loadSIWCParent(ctx, repo, parentID)
	if err != nil {
		return nil, siwcParentBinding{}, err
	}
	binding, err := siwcParentBindingFromAccount(parent)
	if err != nil {
		return nil, siwcParentBinding{}, err
	}
	return parent, binding, nil
}

var (
	errSIWCParentAdminRequired           = infraerrors.Forbidden("OPENAI_SIWC_ADMIN_REQUIRED", "SIWC authorization requires an administrator")
	errSIWCParentVerificationUnavailable = infraerrors.New(http.StatusServiceUnavailable, "OPENAI_SIWC_PARENT_VERIFICATION_UNAVAILABLE", "SIWC parent verification is temporarily unavailable. Try again.")
)

func prepareSIWCParentBinding(ctx context.Context, repo AccountRepository, parentID int64, ensure func(context.Context, *Account) (*Account, error)) (*Account, siwcParentBinding, error) {
	if adminaccess.RestrictedFromContext(ctx) != nil {
		return nil, siwcParentBinding{}, errSIWCParentAdminRequired
	}
	parent, err := loadSIWCParent(ctx, repo, parentID)
	if err != nil {
		return nil, siwcParentBinding{}, err
	}
	parent, err = ensure(ctx, parent)
	if err != nil {
		return nil, siwcParentBinding{}, err
	}
	binding, err := siwcParentBindingFromAccount(parent)
	if err != nil {
		return nil, siwcParentBinding{}, err
	}
	return parent, binding, nil
}

type openAIOAuthAccessIdentityVerifier interface {
	VerifyOAuthAccessToken(ctx context.Context, raw, clientID, proxyURL string) (*openai.OAuthAccessIdentity, error)
}

type siwcParentIdentityRepository interface {
	InitializeSIWCShadowParentIdentity(ctx context.Context, expected *Account, email, marker string) (bool, error)
}

// EnsureSIWCShadowParentIdentity verifies the selected legacy parent at the start of explicit SIWC creation.
func (s *OpenAIOAuthService) EnsureSIWCShadowParentIdentity(ctx context.Context, parent *Account) (*Account, error) {
	if adminaccess.RestrictedFromContext(ctx) != nil {
		return nil, errSIWCParentAdminRequired
	}
	if err := ValidateSIWCShadowParent(parent); err == nil {
		return parent, nil
	} else if err != errSIWCParentIdentityRequired {
		return nil, err
	}
	if marker := parent.Credentials[OpenAIAuthorizedIdentityCredentialKey]; marker != nil {
		stored, ok := marker.(string)
		if !ok || (stored != "" && normalizeOpenAILoginEmail(stringCredential(parent.Credentials, openAIAuthorizedEmailCredentialKey)) == "") {
			return nil, errSIWCParentIdentityRequired
		}
	}
	token, clientID, err := siwcLegacyParentAccessCredentials(parent)
	if err != nil {
		return nil, err
	}
	persistence, ok := s.siwcAccountRepo.(siwcParentIdentityRepository)
	verifier, verifiesAccess := s.identityVerifier.(openAIOAuthAccessIdentityVerifier)
	if !ok || !verifiesAccess {
		return nil, errSIWCParentVerificationUnavailable
	}
	if err := validateSIWCLegacyParentClient(ctx, s.siwcAccountRepo, parent.ID, clientID); err != nil {
		return nil, err
	}
	verifyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	proxyURL, err := s.siwcParentVerificationProxy(verifyCtx, parent)
	if err != nil {
		return nil, errSIWCParentVerificationUnavailable
	}
	identity, err := verifier.VerifyOAuthAccessToken(verifyCtx, token, clientID, proxyURL)
	if errors.Is(err, openai.ErrOAuthAccessTokenKeysUnavailable) {
		return nil, errSIWCParentVerificationUnavailable
	}
	if err != nil || identity == nil {
		return nil, errSIWCParentIdentityRequired
	}
	email := normalizeOpenAILoginEmail(identity.Email)
	if !siwcLegacyParentIdentityMatches(parent.Credentials, email, identity) {
		return nil, errSIWCParentIdentityMismatch
	}
	credentials := maps.Clone(parent.Credentials)
	// This verifies the access token only. An existing refresh token has no verified continuity.
	recordOpenAIAuthorizedIdentity(credentials, email, "")
	marker := stringCredential(credentials, OpenAIAuthorizedIdentityCredentialKey)
	if marker == "" {
		return nil, errSIWCParentIdentityRequired
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	saved, err := persistence.InitializeSIWCShadowParentIdentity(ctx, parent, email, marker)
	if err != nil {
		return nil, errSIWCParentVerificationUnavailable
	}
	current, err := loadSIWCParent(ctx, s.siwcAccountRepo, parent.ID)
	if errors.Is(err, ErrAccountNotFound) {
		return nil, errSIWCParentChanged
	}
	if err != nil {
		return nil, errSIWCParentVerificationUnavailable
	}
	// A concurrent click can install the same proof. A different credential snapshot
	// or a subsequent reauthorization requires a new attempt.
	if !saved && current.GetCredential(OpenAIAuthorizedIdentityCredentialKey) != marker {
		return nil, errSIWCParentChanged
	}
	if current.Type != parent.Type || openAITrustedAuthorizedEmail(current) != email ||
		openAIIdentityCredentialDigest(current.Credentials, email) != marker || ValidateSIWCShadowParent(current) != nil {
		return nil, errSIWCParentChanged
	}
	return current, nil
}

func siwcLegacyParentAccessCredentials(parent *Account) (token, clientID string, err error) {
	if IsOpenAIWebAccount(parent) {
		token, err = OpenAIWebAccessTokenFromAccount(parent)
		clientID = OpenAIWebClientIDFromAccount(parent)
	} else {
		token = strings.TrimSpace(parent.GetOpenAIAccessToken())
		clientID = strings.TrimSpace(parent.GetCredential("client_id"))
		if clientID == "" {
			clientID = openai.ClientID
		}
	}
	if err != nil || token == "" || clientID == "" {
		return "", "", errSIWCParentIdentityRequired
	}
	return token, clientID, nil
}

func validateSIWCLegacyParentClient(ctx context.Context, repo AccountRepository, parentID int64, clientID string) error {
	switch clientID {
	case openai.ClientID, openai.WebOAuthClientID, openai.ChatGPTWebOAuthClientID:
		return nil
	case openai.ExcelWebOAuthClientID, openai.SIWCDynamicClientID:
		return errSIWCInvalidParent
	}
	reader, ok := repo.(interface {
		HasOtherOpenAISiwcClientID(context.Context, int64, string) (bool, error)
	})
	if !ok {
		return errSIWCParentVerificationUnavailable
	}
	registered, err := reader.HasOtherOpenAISiwcClientID(ctx, parentID, clientID)
	if err != nil {
		return errSIWCParentVerificationUnavailable
	}
	if registered {
		return errSIWCInvalidParent
	}
	return nil
}

func siwcLegacyParentIdentityMatches(credentials map[string]any, email string, identity *openai.OAuthAccessIdentity) bool {
	if !openAIAuthorizedEmailClaimsMatch(credentials, email) {
		return false
	}
	session, _ := credentials["session"].(map[string]any)
	for _, fields := range [...]map[string]any{credentials, session} {
		for key, verified := range map[string]string{
			openAIAuthorizedEmailCredentialKey: email,
			"chatgpt_account_id":               identity.ChatGPTAccountID,
			"chatgpt_user_id":                  identity.ChatGPTUserID,
		} {
			if fields[key] == nil {
				continue
			}
			stored, ok := fields[key].(string)
			stored = strings.TrimSpace(stored)
			if key == openAIAuthorizedEmailCredentialKey {
				stored = normalizeOpenAILoginEmail(stored)
			}
			if !ok || (stored != "" && stored != verified) {
				return false
			}
		}
	}
	return true
}

func (s *OpenAIOAuthService) siwcParentVerificationProxy(ctx context.Context, parent *Account) (string, error) {
	if parent.ProxyID != nil && parent.Proxy == nil {
		if s.proxyRepo == nil {
			return "", errSIWCParentVerificationUnavailable
		}
		proxy, err := s.proxyRepo.GetByID(ctx, *parent.ProxyID)
		if err != nil || proxy == nil {
			return "", errSIWCParentVerificationUnavailable
		}
		route := *parent
		route.Proxy = proxy
		parent = &route
	}
	return ResolveAccountProxyURL(ctx, s.proxyResolver, parent, openai.SIWCJWKSURL)
}

// SIWCParentCredentialSnapshot returns the values the repository must compare
// before merging a verified legacy parent identity into the stored credentials.
func SIWCParentCredentialSnapshot(credentials map[string]any) (top, session map[string]any) {
	storedSession, _ := credentials["session"].(map[string]any)
	top = make(map[string]any, len(openAIIdentityCredentialKeys)+5)
	session = make(map[string]any, len(openAIIdentityCredentialKeys)+1)
	for _, key := range openAIIdentityCredentialKeys {
		top[key], session[key] = credentials[key], storedSession[key]
	}
	for _, key := range [...]string{"oauth_flow", openAIAuthModeCredentialKey, openAIAuthModeLegacyCredentialKey, openAIAuthorizedEmailCredentialKey, OpenAIAuthorizedIdentityCredentialKey} {
		top[key] = credentials[key]
	}
	session[openAIAuthorizedEmailCredentialKey] = storedSession[openAIAuthorizedEmailCredentialKey]
	return top, session
}

func validateSIWCAccountTarget(accountID, adminID int64, config *SIWCCreateShadowInput) error {
	if adminID <= 0 {
		return siwcBadRequest("ADMIN_REQUIRED", "an authenticated administrator is required")
	}
	if config != nil {
		if accountID != 0 {
			return siwcBadRequest("ACCOUNT_MISMATCH", "select an existing SIWC shadow or supply settings for a new shadow")
		}
		return config.validate()
	}
	if accountID <= 0 {
		return siwcBadRequest("ACCOUNT_REQUIRED", "select an existing SIWC shadow or supply settings for a new shadow")
	}
	return nil
}

func (s *OpenAIOAuthService) validateSIWCSessionParent(ctx context.Context, session *openai.OAuthSession, parentID int64) (siwcParentBinding, error) {
	if parentID <= 0 || session.SIWCParentID != parentID || session.SIWCParentIdentity == "" || session.SIWCParentEmail == "" {
		return siwcParentBinding{}, errSIWCParentChanged
	}
	_, current, err := readSIWCParentBinding(ctx, s.siwcAccountRepo, parentID)
	if err != nil {
		return siwcParentBinding{}, err
	}
	if current.identity != session.SIWCParentIdentity || current.email != session.SIWCParentEmail {
		return siwcParentBinding{}, errSIWCParentChanged
	}
	return current, nil
}

func (s *OpenAIOAuthService) completeSIWCCreation(ctx context.Context, session *openai.OAuthSession, callback *openai.SIWCCallback, loginCredentials map[string]any) (*Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var config *SIWCCreateShadowInput
	if err := json.Unmarshal(session.SIWCCreateShadow, &config); err != nil || config == nil {
		return nil, siwcBadRequest("INVALID_CREATE_CONFIG", "SIWC shadow settings could not be read")
	}
	binding, err := s.validateSIWCSessionParent(ctx, session, config.ParentAccountID)
	if err != nil {
		return nil, err
	}
	return s.createSIWCShadowWithRegistration(ctx, config, binding, callback.ClientID, func(attemptCtx context.Context) (map[string]any, error) {
		return s.exchangeSIWCAuthorization(attemptCtx, nil, binding, session, callback, loginCredentials)
	})
}

func (s *OpenAIOAuthService) withSIWCRegistrationLease(ctx context.Context, clientID string, operation func(context.Context) error) error {
	if s.siwcRefreshAPI == nil || s.siwcAccountRepo == nil {
		return siwcBadRequest("NOT_CONFIGURED", "SIWC registration coordination is unavailable")
	}
	key := fmt.Sprintf("openai:siwc:registration-lock:%x", sha256.Sum256([]byte(clientID)))
	// Issued client IDs may be short-lived. The distributed lease expires without a process-local entry.
	return s.siwcRefreshAPI.withSIWCLease(ctx, key, nil, func(attemptCtx context.Context) error {
		if err := attemptCtx.Err(); err != nil {
			return err
		}
		return operation(attemptCtx)
	})
}

func (s *OpenAIOAuthService) createSIWCShadowWithRegistration(ctx context.Context, config *SIWCCreateShadowInput, binding siwcParentBinding, clientID string, authorize func(context.Context) (map[string]any, error)) (*Account, error) {
	var account *Account
	err := s.withSIWCRegistrationLease(ctx, clientID, func(attemptCtx context.Context) error {
		if err := s.validateSIWCAuthorizationClientOwnership(attemptCtx, 0, clientID); err != nil {
			return err
		}
		credentials, err := authorize(attemptCtx)
		if err != nil {
			return err
		}
		if err := attemptCtx.Err(); err != nil {
			return err
		}
		account, err = s.createVerifiedSIWCShadow(attemptCtx, config, binding, credentials)
		return err
	})
	if err != nil {
		return nil, err
	}
	return account, nil
}

func (s *OpenAIOAuthService) validateSIWCAuthorizationClientOwnership(ctx context.Context, accountID int64, clientID string) error {
	err := ValidateOpenAISiwcClientIDOwnership(ctx, s.siwcAccountRepo, accountID, clientID)
	if err == nil {
		return nil
	}
	if infraerrors.Reason(err) == "OPENAI_SIWC_CLIENT_ID_IN_USE" {
		return siwcBadRequest("CLIENT_ID_IN_USE", "this client ID belongs to another account")
	}
	return infraerrors.New(http.StatusServiceUnavailable, "OPENAI_SIWC_ACCOUNT_READ_FAILED", "SIWC registration ownership could not be checked")
}

func (s *OpenAIOAuthService) exchangeSIWCAuthorization(ctx context.Context, account *Account, binding siwcParentBinding, session *openai.OAuthSession, callback *openai.SIWCCallback, loginCredentials map[string]any) (map[string]any, error) {
	token, err := s.siwcClient.Exchange(ctx, callback.Code, session.CodeVerifier, session.RedirectURI, callback.ClientID, session.ProxyURL)
	if err != nil {
		return nil, siwcAuthorizationExchangeError(err)
	}
	return s.validateSIWCExplicitGrant(ctx, account, binding, token, callback.ClientID, session.Nonce, session.HostID, session.ProxyURL, "", loginCredentials)
}

func (s *OpenAIOAuthService) createSIWCFromRefreshToken(ctx context.Context, input OpenAISIWCRefreshInput) (*Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !openai.ValidSIWCIssuedClientID(input.ClientID) {
		return nil, siwcBadRequest("CLIENT_REQUIRED", "the issued SIWC client_id is required")
	}
	if strings.TrimSpace(input.RefreshToken) == "" {
		return nil, siwcBadRequest("REFRESH_TOKEN_REQUIRED", "refresh_token is required")
	}
	config := input.CreateShadow
	_, binding, err := prepareSIWCParentBinding(ctx, s.siwcAccountRepo, config.ParentAccountID, s.EnsureSIWCShadowParentIdentity)
	if err != nil {
		return nil, err
	}
	proxyID := input.ProxyID
	if proxyID == nil {
		proxyID = config.ProxyID
	}
	proxyURL, err := s.resolveSIWCAuthorizationProxyURL(ctx, proxyID)
	if err != nil {
		return nil, err
	}
	return s.createSIWCShadowWithRegistration(ctx, config, binding, input.ClientID, func(attemptCtx context.Context) (map[string]any, error) {
		credentials, err := s.fetchSIWCImportedCredentials(attemptCtx, nil, binding, input.RefreshToken, input.ClientID, "", proxyURL)
		if err != nil {
			return nil, normalizeSIWCOAuthError(err)
		}
		if err := attemptCtx.Err(); err != nil {
			return nil, err
		}
		host, err := s.siwcHostID(attemptCtx)
		if err != nil {
			return nil, err
		}
		credentials["ext_agent_host_id"] = host
		return credentials, nil
	})
}

func (s *OpenAIOAuthService) fetchSIWCImportedCredentials(ctx context.Context, account *Account, binding siwcParentBinding, refreshToken, clientID, host, proxyURL string) (map[string]any, error) {
	token, err := s.siwcClient.Refresh(ctx, refreshToken, clientID, proxyURL)
	if err != nil {
		return nil, err
	}
	return s.validateSIWCExplicitGrant(ctx, account, binding, token, clientID, "", host, proxyURL, refreshToken, nil)
}

func (s *OpenAIOAuthService) validateSIWCExplicitGrant(ctx context.Context, account *Account, binding siwcParentBinding, token *openai.TokenResponse, clientID, nonce, host, proxyURL, importedRefresh string, loginCredentials map[string]any) (map[string]any, error) {
	if token == nil {
		return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_SIWC_INVALID_TOKEN_RESPONSE", "SIWC token response is missing")
	}
	if strings.TrimSpace(token.IDToken) == "" {
		if importedRefresh != "" {
			return nil, siwcBadRequest("MANUAL_AUTH_REQUIRED", "the refresh response has no verifiable identity; complete manual SIWC authorization")
		}
		return nil, siwcBadRequest("INVALID_IDENTITY", "SIWC ID token verification failed")
	}
	identity, err := s.siwcClient.VerifyIDToken(ctx, token.IDToken, clientID, nonce, proxyURL)
	if err != nil || identity == nil || identity.Issuer != openai.SIWCIssuer || strings.TrimSpace(identity.Subject) == "" {
		return nil, siwcBadRequest("INVALID_IDENTITY", "SIWC ID token verification failed")
	}
	email := normalizeOpenAILoginEmail(identity.Email)
	if !identity.EmailVerified || email == "" {
		return nil, siwcBadRequest("INVALID_IDENTITY", "SIWC ID token must contain a verified email")
	}
	if binding.id <= 0 || binding.identity == "" || email != binding.email {
		return nil, siwcBadRequest("IDENTITY_MISMATCH", "the verified SIWC email does not match the parent authorization")
	}
	if !openai.SIWCHasRequiredScopes(openai.SIWCGrantedScopes(token.Scope)) {
		return nil, siwcBadRequest("SCOPE_INSUFFICIENT", "SIWC authorization does not include the required scopes")
	}
	if account == nil {
		account = &Account{}
	} else if account.GetCredential(SIWCShadowParentIdentityCredentialKey) != binding.identity {
		// Only a verified grant for the current parent can replace the old sign-in binding.
		copy := *account
		copy.Credentials = shallowCopyMap(account.Credentials)
		for _, key := range []string{"verified_issuer", "verified_subject", "authorized_email", "email", "password", "totp_secret", "login_method"} {
			delete(copy.Credentials, key)
		}
		account = &copy
	}
	if token.RefreshToken == "" && importedRefresh != "" {
		copy := *token
		copy.RefreshToken = importedRefresh
		token = &copy
	}
	credentials, err := s.siwcTokenCredentials(account, token, identity, host, false)
	if err != nil {
		switch infraerrors.Reason(err) {
		case "OPENAI_SIWC_INVALID_TOKEN_RESPONSE", "OPENAI_SIWC_MANUAL_AUTH_REQUIRED":
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_SIWC_INVALID_TOKEN_RESPONSE", "SIWC token response is incomplete or invalid")
		default:
			return nil, err
		}
	}
	if len(loginCredentials) > 0 {
		loginEmail, ok := loginCredentials["email"].(string)
		if !ok || normalizeOpenAILoginEmail(loginEmail) != email {
			return nil, siwcBadRequest("IDENTITY_MISMATCH", "login email does not match the verified SIWC identity")
		}
		for key, value := range loginCredentials {
			if !siwcLoginCredentialAllowed(key) {
				return nil, siwcBadRequest("INVALID_LOGIN_CREDENTIAL", "unsupported stored login credential")
			}
			if key != "email" {
				credentials[key] = value
			}
		}
	}
	credentials["client_id"] = clientID
	credentials["email"] = email
	credentials["authorized_email"] = email
	credentials[SIWCShadowParentIdentityCredentialKey] = binding.identity
	return credentials, nil
}

type siwcReauthorizationKey struct{}

type siwcReauthorizationPermit struct {
	childID int64
	binding siwcParentBinding
}

// ValidateSIWCShadowReauthorizationPermit authorizes replacing a prior parent binding.
func ValidateSIWCShadowReauthorizationPermit(ctx context.Context, childID, parentID int64, parentIdentity string) error {
	permit, ok := ctx.Value(siwcReauthorizationKey{}).(siwcReauthorizationPermit)
	if !ok || permit.childID != childID || permit.binding.id != parentID || parentIdentity == "" || permit.binding.identity != parentIdentity {
		return errSIWCParentChanged
	}
	return nil
}

func (s *OpenAIOAuthService) saveExplicitSIWCAuthorization(ctx context.Context, account *Account, binding siwcParentBinding, credentials map[string]any) (*Account, error) {
	permit := siwcReauthorizationPermit{childID: account.ID, binding: binding}
	return s.saveSIWCCredentials(context.WithValue(ctx, siwcReauthorizationKey{}, permit), account, credentials)
}
