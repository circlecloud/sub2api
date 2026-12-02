package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyurl"
	"github.com/google/uuid"
)

const SettingKeyOpenAISIWCHostID = "openai_siwc_host_id"

// SetSIWCModelCatalogRefresher installs a GET-only callback during startup.
// It runs after SIWC credential coordination locks have been released.
func (api *OAuthRefreshAPI) SetSIWCModelCatalogRefresher(refresh func(context.Context, *Account) error) {
	if api != nil {
		api.siwcModelCatalogMu.Lock()
		defer api.siwcModelCatalogMu.Unlock()
		api.siwcModelCatalogRefresher = refresh
	}
}

func (api *OAuthRefreshAPI) siwcModelCatalogRefresherFunc() func(context.Context, *Account) error {
	if api == nil {
		return nil
	}
	api.siwcModelCatalogMu.RLock()
	defer api.siwcModelCatalogMu.RUnlock()
	return api.siwcModelCatalogRefresher
}

func (api *OAuthRefreshAPI) refreshSIWCModelCatalog(ctx context.Context, account *Account) {
	refresh := api.siwcModelCatalogRefresherFunc()
	if refresh == nil || ctx.Err() != nil || ValidateOpenAISiwcInferenceAccount(account) != nil {
		return
	}
	catalogCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Discovery failure leaves the rotated credential and administrator choice
	// intact. Its old epoch cannot be mistaken for an authorized new catalog.
	_ = refresh(catalogCtx, account)
}

func (s *OpenAIOAuthService) SetSIWCClient(client SIWCOAuthClient) {
	if client != nil {
		s.siwcClient = client
	}
}

// These capabilities keep verified SIWC credentials out of ordinary account editing.
type OpenAISIWCCredentialRepository interface {
	UpdateOpenAISIWCCredentialsIfUnchanged(context.Context, int64, map[string]any, *int64, map[string]any) (bool, error)
}
type settingAtomicInitializer interface {
	GetOrCreateValue(context.Context, string, string) (string, error)
}
type SIWCOAuthClient interface {
	Exchange(context.Context, string, string, string, string, string) (*openai.TokenResponse, error)
	Refresh(context.Context, string, string, string) (*openai.TokenResponse, error)
	VerifyIDToken(context.Context, string, string, string, string) (*openai.SIWCIdentity, error)
	Revoke(context.Context, string, string, string) error
}

func (s *OpenAIOAuthService) SetSIWCDependencies(repo AccountRepository, settings SettingRepository, cache GeminiTokenCache, refreshAPI *OAuthRefreshAPI) {
	s.siwcAccountRepo = repo
	s.siwcSettingRepo = settings
	s.siwcTokenCache = cache
	s.siwcRefreshAPI = refreshAPI
}

func siwcBadRequest(reason, message string) error {
	return infraerrors.BadRequest("OPENAI_SIWC_"+reason, message)
}

func (s *OpenAIOAuthService) siwcAccount(ctx context.Context, id int64) (*Account, error) {
	if s.siwcAccountRepo == nil {
		return nil, infraerrors.New(http.StatusServiceUnavailable, "OPENAI_SIWC_NOT_CONFIGURED", "SIWC account storage is unavailable")
	}
	if id <= 0 {
		return nil, siwcBadRequest("ACCOUNT_REQUIRED", "create and select a SIWC account before authorization")
	}
	account, err := s.siwcAccountRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if account == nil || !account.IsOpenAISiwc() || account.IsCredentialShadow() {
		return nil, siwcBadRequest("ACCOUNT_MISMATCH", "the selected account is not a standalone SIWC account")
	}
	return account, nil
}
func (s *OpenAIOAuthService) rejectSIWCAccountOnLegacyFlow(ctx context.Context, id int64) error {
	if id <= 0 {
		return nil
	}
	if s.siwcAccountRepo == nil {
		return siwcBadRequest("NOT_CONFIGURED", "account authorization storage is unavailable")
	}
	account, err := s.siwcAccountRepo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if account != nil {
		storedFlow, err := NormalizeOpenAIOAuthFlow(account.GetCredential("oauth_flow"))
		if err != nil {
			return err
		}
		if storedFlow == openai.SIWCFlow {
			return siwcBadRequest("FLOW_REQUIRED", "SIWC accounts require oauth_flow=siwc")
		}
	}
	return nil
}
func (s *OpenAIOAuthService) ValidateLegacyOAuthContext(ctx context.Context, flow string, accountID int64, clientID string) error {
	normalizedFlow, flowErr := NormalizeOpenAIOAuthFlow(flow)
	if flowErr != nil {
		return flowErr
	}
	if normalizedFlow != "" && normalizedFlow != "codex" {
		return siwcBadRequest("FLOW_MISMATCH", "unsupported OAuth flow")
	}
	if err := s.rejectSIWCAccountOnLegacyFlow(ctx, accountID); err != nil {
		return err
	}
	if strings.TrimSpace(clientID) == openai.SIWCDynamicClientID {
		return siwcBadRequest("ACCOUNT_REQUIRED", "SIWC requires a bound account")
	}
	switch strings.TrimSpace(clientID) {
	case "", openai.ClientID, openai.WebOAuthClientID, openai.ChatGPTWebOAuthClientID, openai.ExcelWebOAuthClientID:
		return nil
	}
	if s.siwcAccountRepo != nil {
		if reader, ok := s.siwcAccountRepo.(interface {
			HasOtherOpenAISiwcClientID(context.Context, int64, string) (bool, error)
		}); ok {
			exists, err := reader.HasOtherOpenAISiwcClientID(ctx, 0, clientID)
			if err != nil {
				return err
			}
			if exists {
				return siwcBadRequest("FLOW_REQUIRED", "SIWC registration requires a bound SIWC flow")
			}
			return nil
		}
		accounts, err := s.siwcAccountRepo.ListAllWithFilters(ctx, AccountListFilters{Platform: PlatformOpenAI})
		if err != nil {
			return err
		}
		for i := range accounts {
			if accounts[i].IsOpenAISiwc() && accounts[i].GetCredential("client_id") == clientID {
				return siwcBadRequest("FLOW_REQUIRED", "SIWC registration requires a bound SIWC flow")
			}
		}
	}
	return nil
}
func (s *OpenAIOAuthService) siwcHostID(ctx context.Context) (string, error) {
	initializer, ok := s.siwcSettingRepo.(settingAtomicInitializer)
	if !ok {
		return "", siwcBadRequest("NOT_CONFIGURED", "atomic SIWC host settings are unavailable")
	}
	host, err := initializer.GetOrCreateValue(ctx, SettingKeyOpenAISIWCHostID, "urn:uuid:"+uuid.NewString())
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(host, "urn:uuid:") {
		return "", siwcBadRequest("INVALID_HOST", "stored SIWC host ID is invalid")
	}
	if _, err := uuid.Parse(strings.TrimPrefix(host, "urn:uuid:")); err != nil {
		return "", siwcBadRequest("INVALID_HOST", "stored SIWC host ID is invalid")
	}
	return host, nil
}

// resolveSIWCAuthorizationProxyURL fixes one route for the complete authorization attempt.
func (s *OpenAIOAuthService) resolveSIWCAuthorizationProxyURL(ctx context.Context, proxyID *int64) (string, error) {
	if proxyID == nil {
		return "", nil
	}
	if *proxyID <= 0 || s.proxyRepo == nil {
		return "", siwcBadRequest("PROXY_NOT_FOUND", "the selected authorization proxy is unavailable")
	}
	proxy, err := s.proxyRepo.GetByID(ctx, *proxyID)
	if err != nil {
		return "", infraerrors.New(http.StatusServiceUnavailable, "OPENAI_SIWC_PROXY_UNAVAILABLE", "authorization proxy storage is unavailable")
	}
	if proxy == nil {
		return "", siwcBadRequest("PROXY_NOT_FOUND", "the selected authorization proxy is unavailable")
	}
	if !IsValidProxyProtocol(proxy.Protocol) {
		return "", siwcBadRequest("INVALID_PROXY", "unsupported authorization proxy protocol")
	}
	resolved, err := ResolveAccountProxy(ctx, s.proxyResolver, &Account{ProxyID: proxyID, Proxy: proxy}, openai.SIWCTokenURL)
	if err != nil || resolved == nil {
		return "", siwcBadRequest("INVALID_PROXY", "the selected authorization proxy could not be resolved")
	}
	if resolved.IsDirect {
		if proxy.IsDirect() {
			return "", nil
		}
		return "", siwcBadRequest("INVALID_PROXY", "proxy pools require a supported proxy member")
	}
	proxyURL, parsed, err := proxyurl.Parse(resolved.ProxyURL)
	scheme := strings.ToLower(strings.TrimSpace(resolved.Scheme))
	if scheme == ProxyProtocolSOCKS5 {
		scheme = ProxyProtocolSOCKS5H
	}
	if err != nil || parsed == nil || parsed.Hostname() == "" || parsed.Scheme != scheme {
		return "", siwcBadRequest("INVALID_PROXY", "invalid authorization proxy URL")
	}
	return proxyURL, nil
}

type siwcAuthorizationProxyContextKey struct{}
type siwcAuthorizationProxy struct {
	accountID int64
	proxyURL  string
}

func withSIWCAuthorizationProxy(ctx context.Context, accountID int64, proxyURL string) context.Context {
	return context.WithValue(ctx, siwcAuthorizationProxyContextKey{}, siwcAuthorizationProxy{accountID: accountID, proxyURL: proxyURL})
}

func siwcAuthorizationProxyURLFromContext(ctx context.Context, accountID int64) (string, bool) {
	proxy, ok := ctx.Value(siwcAuthorizationProxyContextKey{}).(siwcAuthorizationProxy)
	return proxy.proxyURL, ok && proxy.accountID == accountID
}

func (s *OpenAIOAuthService) generateSIWCAuthURL(ctx context.Context, input OpenAIAuthURLInput) (*OpenAIAuthURLResult, error) {
	account, err := s.siwcAccount(ctx, input.AccountID)
	if err != nil {
		return nil, err
	}
	if input.AdminID <= 0 {
		return nil, siwcBadRequest("ADMIN_REQUIRED", "an authenticated administrator is required")
	}
	if input.RedirectURI != "" && input.RedirectURI != openai.SIWCRedirectURI {
		return nil, siwcBadRequest("REDIRECT_MISMATCH", "SIWC uses the fixed loopback callback URI")
	}
	if input.ClientID != "" && input.ClientID != account.GetCredential("client_id") {
		return nil, siwcBadRequest("CLIENT_MISMATCH", "use this account's registered client_id")
	}
	proxyID := account.ProxyID
	if input.ProxyID != nil {
		proxyID = input.ProxyID
	}
	host := account.GetCredential("ext_agent_host_id")
	if host == "" {
		host, err = s.siwcHostID(ctx)
		if err != nil {
			return nil, err
		}
	}
	clientID := account.GetCredential("client_id")
	if clientID != "" && !openai.ValidSIWCIssuedClientID(clientID) {
		return nil, siwcBadRequest("INVALID_CLIENT", "invalid registered SIWC client_id")
	}
	if clientID != "" {
		if err := ValidateOpenAISiwcClientIDOwnership(ctx, s.siwcAccountRepo, account.ID, clientID); err != nil {
			return nil, err
		}
	}
	state, err := openai.GenerateState()
	if err != nil {
		return nil, err
	}
	nonce, err := openai.GenerateState()
	if err != nil {
		return nil, err
	}
	verifier, err := openai.GenerateCodeVerifier()
	if err != nil {
		return nil, err
	}
	sessionID, err := openai.GenerateSessionID()
	if err != nil {
		return nil, err
	}
	proxyURL, err := s.resolveSIWCAuthorizationProxyURL(ctx, proxyID)
	if err != nil {
		return nil, err
	}
	session := &openai.OAuthSession{OAuthFlow: openai.SIWCFlow, State: state, Nonce: nonce, CodeVerifier: verifier, ClientID: clientID, RedirectURI: openai.SIWCRedirectURI, ProxyURL: proxyURL, Platform: PlatformOpenAI, AccountType: AccountTypeOAuth, AccountID: account.ID, AdminID: input.AdminID, HostID: host, AgentName: openai.SIWCAgentName, CreatedAt: time.Now(), CredentialsSnapshot: shallowCopyMap(account.Credentials), AccountProxyID: cloneInt64Ptr(account.ProxyID)}
	authURL, err := openai.BuildSIWCAuthorizationURL(session, account.GetCredential("id_token"), account.GetCredential("email"))
	if err != nil {
		return nil, err
	}
	s.sessionStore.Set(sessionID, session)
	return &OpenAIAuthURLResult{AuthURL: authURL, SessionID: sessionID, ClientID: clientID, RedirectURI: session.RedirectURI, OAuthFlow: openai.SIWCFlow, AccountID: account.ID, AgentName: session.AgentName, ProxyURL: session.ProxyURL}, nil
}

func sameSIWCCredentials(a, b map[string]any) bool {
	aa, err := json.Marshal(a)
	if err != nil {
		return false
	}
	bb, err := json.Marshal(b)
	return err == nil && string(aa) == string(bb)
}
func (s *OpenAIOAuthService) saveSIWCCredentials(ctx context.Context, account *Account, credentials map[string]any) (*Account, error) {
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	durable, err := persistSIWCCredentials(saveCtx, s.siwcAccountRepo, account, credentials)
	if err != nil {
		return nil, err
	}
	if s.siwcTokenCache != nil {
		if err := s.siwcTokenCache.DeleteAccessToken(saveCtx, OpenAITokenCacheKey(account)); err != nil {
			return nil, infraerrors.New(http.StatusServiceUnavailable, "OPENAI_SIWC_CACHE_INVALIDATION_FAILED", "credentials saved but token cache invalidation failed")
		}
	}
	return durable, nil
}

// persistSIWCCredentials preserves a completed rotation across concurrent configuration edits.
// Any change to registration, tokens, identity, login credentials or revocation state ends the attempt.
func persistSIWCCredentials(ctx context.Context, accounts AccountRepository, attempted *Account, credentials map[string]any) (*Account, error) {
	repo, ok := accounts.(OpenAISIWCCredentialRepository)
	if !ok {
		return nil, siwcBadRequest("NOT_CONFIGURED", "controlled SIWC credential storage is unavailable")
	}
	credentials["oauth_flow"] = openai.SIWCFlow
	version := time.Now().UnixMilli()
	if previous := attempted.GetCredentialAsInt64("_token_version"); version <= previous {
		version = previous + 1
	}
	credentials["_token_version"] = version
	expected := attempted
	replacement := FinalizeOpenAISiwcCreationDraft(attempted, credentials)
	for attempt := 0; attempt < 3; attempt++ {
		applied, err := repo.UpdateOpenAISIWCCredentialsIfUnchanged(ctx, attempted.ID, expected.Credentials, expected.ProxyID, replacement)
		if err != nil {
			return nil, &providerCycleContainmentRefreshError{err: err}
		}
		current, err := accounts.GetByID(ctx, attempted.ID)
		if err != nil || current == nil || !current.IsOpenAISiwc() {
			return nil, &providerCycleContainmentRefreshError{err: errors.New("durable SIWC account is unavailable after credential persistence")}
		}
		if applied {
			return current, nil
		}
		sameProxy := (current.ProxyID == nil && attempted.ProxyID == nil) || (current.ProxyID != nil && attempted.ProxyID != nil && *current.ProxyID == *attempted.ProxyID)
		if !sameProxy || !sameSIWCProtectedCredentials(current.Credentials, attempted.Credentials) {
			return nil, &providerCycleContainmentRefreshError{err: errors.New("SIWC credentials changed during authorization or rotation")}
		}
		expected = current
		for key := range replacement {
			if IsOpenAISiwcConfigurationCredential(key) {
				delete(replacement, key)
			}
		}
		for key, value := range current.Credentials {
			if IsOpenAISiwcConfigurationCredential(key) {
				replacement[key] = value
			}
		}
	}
	return nil, &providerCycleContainmentRefreshError{err: errors.New("SIWC configuration changed repeatedly during credential persistence")}
}
func sameSIWCProtectedCredentials(a, b map[string]any) bool {
	first, second := map[string]any{}, map[string]any{}
	for key, value := range a {
		if !IsOpenAISiwcConfigurationCredential(key) {
			first[key] = value
		}
	}
	for key, value := range b {
		if !IsOpenAISiwcConfigurationCredential(key) {
			second[key] = value
		}
	}
	return sameSIWCCredentials(first, second)
}

func (s *OpenAIOAuthService) CompleteSIWCAuthorization(ctx context.Context, input *OpenAIExchangeCodeInput) (*Account, error) {
	if input == nil {
		return nil, siwcBadRequest("INVALID_SESSION", openai.ErrSIWCInvalidSession.Error())
	}
	session, callback, err := s.sessionStore.ConsumeSIWC(input.SessionID, input.AccountID, input.AdminID, input.CallbackURL, input.CandidateClientIDs)
	if errors.Is(err, openai.ErrSIWCInvalidSession) {
		return nil, siwcBadRequest("INVALID_SESSION", err.Error())
	}
	if err != nil {
		return nil, siwcBadRequest("INVALID_CALLBACK", err.Error())
	}
	if s.siwcRefreshAPI == nil {
		return nil, siwcBadRequest("NOT_CONFIGURED", "SIWC refresh coordination is unavailable")
	}
	var result *Account
	err = s.siwcRefreshAPI.withSIWCLock(ctx, input.AccountID, func(lockCtx context.Context) error {
		account, err := s.siwcAccount(lockCtx, input.AccountID)
		if err != nil {
			return err
		}
		if !sameSIWCCredentials(account.Credentials, session.CredentialsSnapshot) ||
			(account.ProxyID == nil) != (session.AccountProxyID == nil) ||
			(account.ProxyID != nil && *account.ProxyID != *session.AccountProxyID) {
			return siwcBadRequest("ACCOUNT_CHANGED", "account credentials or proxy changed; start a new authorization attempt")
		}
		if err := ValidateOpenAISiwcClientIDOwnership(lockCtx, s.siwcAccountRepo, account.ID, callback.ClientID); err != nil {
			return err
		}
		// Persist the issued registration before exchanging the one-time code.
		if account.GetCredential("client_id") == "" {
			registration := shallowCopyMap(account.Credentials)
			registration["client_id"] = callback.ClientID
			registration["ext_agent_host_id"] = session.HostID
			account, err = s.saveSIWCCredentials(lockCtx, account, registration)
			if err != nil {
				return err
			}
		}
		token, err := s.siwcClient.Exchange(lockCtx, callback.Code, session.CodeVerifier, session.RedirectURI, callback.ClientID, session.ProxyURL)
		if err != nil {
			return err
		}
		identity, err := s.siwcClient.VerifyIDToken(lockCtx, token.IDToken, callback.ClientID, session.Nonce, session.ProxyURL)
		if err != nil {
			return siwcBadRequest("INVALID_IDENTITY", err.Error())
		}
		credentials, err := s.siwcTokenCredentials(account, token, identity, session.HostID, false)
		if err != nil {
			return err
		}
		for key, value := range input.LoginCredentials {
			if !siwcLoginCredentialAllowed(key) {
				return siwcBadRequest("INVALID_LOGIN_CREDENTIAL", "unsupported stored login credential")
			}
			if key == "email" {
				email, ok := value.(string)
				if !ok || !strings.EqualFold(strings.TrimSpace(email), identity.Email) {
					return siwcBadRequest("IDENTITY_MISMATCH", "login email does not match the verified SIWC identity")
				}
				continue
			}
			credentials[key] = value
		}
		if len(input.LoginCredentials) > 0 {
			credentials["authorized_email"] = identity.Email
		}
		result, err = s.saveSIWCCredentials(lockCtx, account, credentials)
		return err
	})
	if err == nil {
		s.siwcRefreshAPI.refreshSIWCModelCatalog(withSIWCAuthorizationProxy(ctx, result.ID, session.ProxyURL), result)
	}
	return result, normalizeSIWCOAuthError(err)
}

func siwcLoginCredentialAllowed(key string) bool {
	switch key {
	case "email", "password", "totp_secret", "login_method":
		return true
	}
	return false
}

func (s *OpenAIOAuthService) siwcTokenCredentials(account *Account, token *openai.TokenResponse, identity *openai.SIWCIdentity, host string, refresh bool) (map[string]any, error) {
	if token == nil || strings.TrimSpace(token.AccessToken) == "" || token.ExpiresIn <= 0 || !strings.EqualFold(token.TokenType, "Bearer") {
		return nil, siwcBadRequest("INVALID_TOKEN_RESPONSE", "invalid SIWC token response")
	}
	credentials := shallowCopyMap(account.Credentials)
	if identity != nil {
		if issuer := account.GetCredential("verified_issuer"); issuer != "" && (issuer != identity.Issuer || account.GetCredential("verified_subject") != identity.Subject) {
			return nil, siwcBadRequest("IDENTITY_MISMATCH", "verified SIWC identity does not match this account")
		}
		credentials["verified_issuer"] = identity.Issuer
		credentials["verified_subject"] = identity.Subject
		credentials["email"] = identity.Email
	} else if account.GetCredential("verified_issuer") != openai.SIWCIssuer || account.GetCredential("verified_subject") == "" {
		return nil, siwcBadRequest("MANUAL_AUTH_REQUIRED", "a verifiable ID token is required; complete manual SIWC authorization")
	}
	if !refresh && strings.TrimSpace(token.Scope) == "" {
		return nil, siwcBadRequest("MANUAL_AUTH_REQUIRED", "actual granted scopes are missing; complete manual SIWC authorization")
	}
	if !refresh && strings.TrimSpace(token.RefreshToken) == "" {
		return nil, siwcBadRequest("INVALID_TOKEN_RESPONSE", "SIWC authorization did not return a refresh token")
	}
	scope := token.Scope
	if scope == "" && refresh {
		scope = account.GetCredential("scope")
	}
	if strings.TrimSpace(scope) == "" {
		return nil, siwcBadRequest("MANUAL_AUTH_REQUIRED", "actual granted scopes are missing; complete manual SIWC authorization")
	}
	scopes := openai.SIWCGrantedScopes(scope)
	credentials["oauth_flow"] = openai.SIWCFlow
	credentials["ext_agent_host_id"] = host
	credentials["access_token"] = token.AccessToken
	if token.RefreshToken != "" {
		credentials["refresh_token"] = token.RefreshToken
	}
	if token.IDToken != "" {
		credentials["id_token"] = token.IDToken
	}
	credentials["expires_at"] = time.Now().Add(time.Duration(token.ExpiresIn) * time.Second).UTC().Format(time.RFC3339)
	credentials["expires_in"] = token.ExpiresIn
	credentials["token_type"] = token.TokenType
	credentials["scope"] = strings.Join(scopes, " ")
	credentials["granted_scopes"] = scopes
	credentials["siwc_authorization_status"] = "authorized"
	if !openai.SIWCHasRequiredScopes(scopes) {
		credentials["siwc_authorization_status"] = "scope_insufficient"
	}
	return credentials, nil
}

type OpenAISIWCRefreshInput struct {
	AccountID                       int64
	RefreshToken, ClientID, IDToken string
	ProxyID                         *int64
}

func (s *OpenAIOAuthService) ImportSIWCRefreshToken(ctx context.Context, input OpenAISIWCRefreshInput) (*Account, error) {
	if s.siwcRefreshAPI == nil {
		return nil, siwcBadRequest("NOT_CONFIGURED", "SIWC refresh coordination is unavailable")
	}
	var result *Account
	var proxyURL string
	err := s.siwcRefreshAPI.withSIWCLock(ctx, input.AccountID, func(lockCtx context.Context) error {
		account, err := s.siwcAccount(lockCtx, input.AccountID)
		if err != nil {
			return err
		}
		clientID := account.GetCredential("client_id")
		if clientID == "" {
			clientID = input.ClientID
		} else if input.ClientID != "" && input.ClientID != clientID {
			return siwcBadRequest("CLIENT_MISMATCH", "refresh token must belong to this account's registration")
		}
		if !openai.ValidSIWCIssuedClientID(clientID) {
			return siwcBadRequest("CLIENT_REQUIRED", "the issued SIWC client_id is required")
		}
		if strings.TrimSpace(input.RefreshToken) == "" {
			return siwcBadRequest("REFRESH_TOKEN_REQUIRED", "refresh_token is required")
		}
		if err := ValidateOpenAISiwcClientIDOwnership(lockCtx, s.siwcAccountRepo, account.ID, clientID); err != nil {
			return err
		}
		host := account.GetCredential("ext_agent_host_id")
		if host == "" {
			host, err = s.siwcHostID(lockCtx)
			if err != nil {
				return err
			}
		}
		proxyID := account.ProxyID
		if input.ProxyID != nil {
			proxyID = input.ProxyID
		}
		proxyURL, err = s.resolveSIWCAuthorizationProxyURL(lockCtx, proxyID)
		if err != nil {
			return err
		}
		token, err := s.siwcClient.Refresh(lockCtx, input.RefreshToken, clientID, proxyURL)
		if err != nil {
			return err
		}
		rawIDToken := token.IDToken
		var identity *openai.SIWCIdentity
		if rawIDToken != "" {
			identity, err = s.siwcClient.VerifyIDToken(lockCtx, rawIDToken, clientID, "", proxyURL)
			if err != nil {
				return siwcBadRequest("INVALID_IDENTITY", err.Error())
			}
		}
		if identity == nil && (input.RefreshToken != account.GetCredential("refresh_token") || account.GetCredential("verified_issuer") != openai.SIWCIssuer || account.GetCredential("verified_subject") == "") {
			return siwcBadRequest("MANUAL_AUTH_REQUIRED", "the refresh response has no verifiable identity; complete manual SIWC authorization")
		}
		if token.IDToken == "" {
			token.IDToken = rawIDToken
		}
		if token.RefreshToken == "" {
			token.RefreshToken = input.RefreshToken
		}
		sameRefresh := input.RefreshToken == account.GetCredential("refresh_token") && account.GetCredential("verified_subject") != ""
		credentials, err := s.siwcTokenCredentials(account, token, identity, host, sameRefresh)
		if err != nil {
			return err
		}
		credentials["client_id"] = clientID
		result, err = s.saveSIWCCredentials(lockCtx, account, credentials)
		return err
	})
	if err == nil {
		s.siwcRefreshAPI.refreshSIWCModelCatalog(withSIWCAuthorizationProxy(ctx, result.ID, proxyURL), result)
	}
	return result, normalizeSIWCOAuthError(err)
}

// refreshSIWCCredentials is called only from the unified, locked refresh API.
func (s *OpenAIOAuthService) refreshSIWCCredentials(ctx context.Context, account *Account) (map[string]any, error) {
	clientID := account.GetCredential("client_id")
	if !openai.ValidSIWCIssuedClientID(clientID) {
		return nil, siwcBadRequest("CLIENT_REQUIRED", "SIWC account has no issued registration")
	}
	if err := ValidateOpenAISiwcClientIDOwnership(ctx, s.siwcAccountRepo, account.ID, clientID); err != nil {
		return nil, err
	}
	if account.GetCredential("verified_subject") == "" || account.GetCredential("verified_issuer") != openai.SIWCIssuer {
		return nil, siwcBadRequest("MANUAL_AUTH_REQUIRED", "complete manual SIWC authorization before refreshing")
	}
	ctx, releaseProxy, err := beginSIWCProxyRequest(ctx, s.proxyResolver, s.proxyRepo, account)
	if err != nil {
		return nil, err
	}
	defer releaseProxy()
	proxyURL, err := resolveSIWCProxyURL(ctx, s.proxyResolver, account, openai.SIWCTokenURL)
	if err != nil {
		return nil, err
	}
	finalization, _ := ctx.Value(siwcRefreshFinalizationContextKey{}).(*siwcRefreshFinalization)
	if finalization == nil {
		finalization = &siwcRefreshFinalization{}
		defer finalization.close()
	}
	if err := finalization.retainProxy(ctx); err != nil {
		return nil, err
	}
	token, err := s.siwcClient.Refresh(ctx, account.GetCredential("refresh_token"), clientID, proxyURL)
	if err != nil {
		return nil, err
	}
	finishCtx := finalization.begin(ctx)
	var identity *openai.SIWCIdentity
	if token.IDToken != "" {
		proxyURL, err = resolveSIWCProxyURL(finishCtx, s.proxyResolver, account, openai.SIWCJWKSURL)
		if err != nil {
			return nil, err
		}
		identity, err = s.siwcClient.VerifyIDToken(finishCtx, token.IDToken, clientID, "", proxyURL)
		if err != nil {
			return nil, siwcBadRequest("INVALID_IDENTITY", err.Error())
		}
	}
	return s.siwcTokenCredentials(account, token, identity, account.GetCredential("ext_agent_host_id"), true)
}

func siwcCredentialsAfterRevocation(account *Account, status string) map[string]any {
	credentials := shallowCopyMap(account.Credentials)
	for _, key := range []string{"access_token", "refresh_token", "id_token", "expires_at", "expires_in", "scope", "granted_scopes", "token_type"} {
		delete(credentials, key)
	}
	credentials["siwc_authorization_status"] = status
	return credentials
}

func (s *OpenAIOAuthService) RefreshSIWCAccount(ctx context.Context, accountID int64) (*Account, error) {
	account, err := s.siwcAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if s.siwcRefreshAPI == nil {
		return nil, siwcBadRequest("NOT_CONFIGURED", "SIWC refresh coordination is unavailable")
	}
	result, err := s.siwcRefreshAPI.RefreshIfNeeded(ctx, account, &forcedSIWCRefresher{OpenAITokenRefresher: NewOpenAITokenRefresher(s, s.siwcAccountRepo)}, 0)
	if err != nil {
		return nil, normalizeSIWCOAuthError(err)
	}
	if result == nil || result.LockHeld {
		return nil, siwcBadRequest("REFRESH_BUSY", "SIWC account refresh is already running")
	}
	return result.Account, nil
}

type forcedSIWCRefresher struct{ *OpenAITokenRefresher }

func (*forcedSIWCRefresher) NeedsRefresh(*Account, time.Duration) bool { return true }

type forcedOAuthRecoveryRefresher struct{ OAuthRefreshExecutor }

func (*forcedOAuthRecoveryRefresher) NeedsRefresh(*Account, time.Duration) bool { return true }

func (s *OpenAIOAuthService) RevokeSIWCAccount(ctx context.Context, accountID int64) (*Account, error) {
	if s.siwcRefreshAPI == nil {
		return nil, siwcBadRequest("NOT_CONFIGURED", "SIWC refresh coordination is unavailable")
	}
	var result *Account
	err := s.siwcRefreshAPI.withSIWCLock(ctx, accountID, func(lockCtx context.Context) error {
		account, err := s.siwcAccount(lockCtx, accountID)
		if err != nil {
			return err
		}
		if account.GetCredential("refresh_token") != "" {
			proxyURL, err := s.ResolveProxyIDURL(lockCtx, account.ProxyID, openai.SIWCTokenURL)
			if err != nil {
				return err
			}
			if err := s.siwcClient.Revoke(lockCtx, account.GetCredential("refresh_token"), account.GetCredential("client_id"), proxyURL); err != nil {
				return err
			}
		}
		result, err = s.saveSIWCCredentials(lockCtx, account, siwcCredentialsAfterRevocation(account, "revoked"))
		return err
	})
	if err == nil {
		s.siwcRefreshAPI.refreshSIWCModelCatalog(ctx, result)
	}
	return result, normalizeSIWCOAuthError(err)
}

func normalizeSIWCOAuthError(err error) error {
	if err == nil {
		return nil
	}
	var oauthErr *openai.SIWCOAuthError
	if errors.As(err, &oauthErr) {
		status := http.StatusBadGateway
		if oauthErr.Status >= 400 && oauthErr.Status < 500 {
			status = http.StatusBadRequest
		}
		return infraerrors.New(status, "OPENAI_SIWC_OAUTH_ERROR", oauthErr.Error())
	}
	return err
}

func siwcTerminalRefreshError(err error) bool {
	var oauthErr *openai.SIWCOAuthError
	return errors.As(err, &oauthErr) && oauthErr.TerminalRefresh()
}

func (api *OAuthRefreshAPI) refreshSIWC(ctx context.Context, account *Account, executor OAuthRefreshExecutor, window time.Duration) (*OAuthRefreshResult, error) {
	proxyCtx, release, err := prepareSIWCExecutorProxyRequest(ctx, executor, account)
	if err != nil {
		return nil, err
	}
	defer release()
	finalization := &siwcRefreshFinalization{}
	defer finalization.close()
	ctx = context.WithValue(proxyCtx, siwcRefreshFinalizationContextKey{}, finalization)
	var result *OAuthRefreshResult
	err = api.withSIWCLock(ctx, account.ID, func(lockCtx context.Context) error {
		fresh, err := api.accountRepo.GetByID(lockCtx, account.ID)
		if err != nil {
			return fmt.Errorf("SIWC refresh account reread failed: %w", err)
		}
		if fresh == nil || !fresh.IsOpenAISiwc() {
			return siwcBadRequest("ACCOUNT_CHANGED", "SIWC account changed before refresh")
		}
		if err := validateSIWCExpectedCredentialEpoch(lockCtx, fresh); err != nil {
			return err
		}
		if !executor.CanRefresh(fresh) {
			return siwcBadRequest("MANUAL_AUTH_REQUIRED", "SIWC refresh requires a registered refresh token")
		}
		if !executor.NeedsRefresh(fresh, window) {
			result = &OAuthRefreshResult{Account: fresh}
			return nil
		}
		credentials, refreshErr := executor.Refresh(lockCtx, fresh)
		if refreshErr != nil && !siwcTerminalRefreshError(refreshErr) {
			return refreshErr
		}
		if refreshErr != nil {
			credentials = siwcCredentialsAfterRevocation(fresh, "reauthorization_required")
		}
		saveCtx := finalization.begin(lockCtx)
		if err := saveCtx.Err(); err != nil {
			return err
		}
		durable, err := persistSIWCCredentials(saveCtx, api.accountRepo, fresh, credentials)
		if err != nil {
			return err
		}
		if err := api.tokenCache.DeleteAccessToken(saveCtx, executor.CacheKey(fresh)); err != nil {
			return err
		}
		result = &OAuthRefreshResult{Refreshed: refreshErr == nil, Account: durable, NewCredentials: credentials}
		return refreshErr
	})
	if err == nil && result != nil && result.Refreshed {
		api.refreshSIWCModelCatalog(ctx, result.Account)
	}
	return result, normalizeSIWCOAuthError(err)
}
