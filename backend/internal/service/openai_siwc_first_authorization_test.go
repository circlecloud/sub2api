package service

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

type siwcParentAccessVerifier struct {
	openAIOAuthIdentityVerifier
	verify func(raw, clientID, proxyURL string) (*openai.OAuthAccessIdentity, error)
}

func (v siwcParentAccessVerifier) VerifyOAuthAccessToken(_ context.Context, raw, clientID, proxyURL string) (*openai.OAuthAccessIdentity, error) {
	return v.verify(raw, clientID, proxyURL)
}

type siwcParentBootstrapRepo struct {
	*siwcTestAccountRepo
	beforeCAS      func(*Account)
	attempts       int
	registeredSIWC bool
}

func (r *siwcParentBootstrapRepo) HasOtherOpenAISiwcClientID(context.Context, int64, string) (bool, error) {
	return r.registeredSIWC, nil
}

func (r *siwcParentBootstrapRepo) InitializeSIWCShadowParentIdentity(_ context.Context, expected *Account, email, marker string) (bool, error) {
	r.attempts++
	current := r.accounts[expected.ID]
	if r.beforeCAS != nil {
		r.beforeCAS(current)
	}
	if current.GetCredential(OpenAIAuthorizedIdentityCredentialKey) != expected.GetCredential(OpenAIAuthorizedIdentityCredentialKey) ||
		openAIIdentityCredentialDigest(current.Credentials, email) != marker {
		return false, nil
	}
	current.Credentials[openAIAuthorizedEmailCredentialKey] = email
	current.Credentials[OpenAIAuthorizedIdentityCredentialKey] = marker
	return true, nil
}

func TestSIWCLegacyParentBootstrapExplicitCreation(t *testing.T) {
	const email = "synthetic@example.invalid"
	for _, flow := range []string{"manual", "refresh", "password", "email_otp"} {
		t.Run(flow, func(t *testing.T) {
			ctx := context.Background()
			s, base, client, _ := siwcTestService(t)
			creator := &siwcFirstAccountCreator{}
			s.siwcAccountCreator = creator
			parent := base.accounts[siwcTestParentID]
			parent.Type = AccountTypeWeb
			parent.Credentials = map[string]any{
				"email":            "pending@example.invalid",
				"session":          map[string]any{"access_token": "synthetic-parent-access", "refresh_token": "synthetic-parent-refresh", "chatgpt_account_id": "synthetic-workspace"},
				"authorized_email": email,
			}
			repo := &siwcParentBootstrapRepo{siwcTestAccountRepo: base}
			s.siwcAccountRepo = repo
			verifications := 0
			s.identityVerifier = siwcParentAccessVerifier{verify: func(raw, clientID, proxyURL string) (*openai.OAuthAccessIdentity, error) {
				verifications++
				require.Equal(t, "synthetic-parent-access", raw)
				require.Equal(t, openai.WebOAuthClientID, clientID)
				require.Empty(t, proxyURL)
				return &openai.OAuthAccessIdentity{Email: email, ChatGPTAccountID: "synthetic-workspace"}, nil
			}}
			config := &SIWCCreateShadowInput{ParentAccountID: parent.ID, Name: "synthetic child"}
			switch flow {
			case "manual":
				callback := siwcStartFirstAuthorization(t, s, 20, config, nil, "app_synthetic_manual")
				_, err := s.CompleteSIWCAuthorization(ctx, callback)
				require.NoError(t, err)
			case "refresh":
				_, err := s.ImportSIWCRefreshToken(ctx, OpenAISIWCRefreshInput{AdminID: 20, CreateShadow: config, ClientID: "app_synthetic_import", RefreshToken: "synthetic-child-refresh"})
				require.NoError(t, err)
			default:
				login := &OpenAILoginToOAuthService{accountRepo: repo}
				method := OpenAILoginMethodEmailOTP
				if flow == "password" {
					method = OpenAILoginMethodPasswordTOTP
				}
				prepared, err := login.prepareSIWCShadowCreationLogin(ctx, s, OpenAILoginReauthorizeOAuthInput{LoginMethod: method, Password: &OpenAIAccountPasswordInput{Password: "synthetic-child-password"}}, config.ParentAccountID)
				require.NoError(t, err)
				require.Equal(t, email, prepared.credentials.Email)
				_, err = s.GenerateAuthURLForContext(ctx, OpenAIAuthURLInput{OAuthFlow: openai.SIWCFlow, AdminID: 20, CreateShadow: config, siwcLoginEmail: email, siwcLoginParentIdentity: prepared.parentIdentity})
				require.NoError(t, err)
			}
			require.Equal(t, 1, repo.attempts)
			require.Equal(t, 1, verifications)
			require.Equal(t, email, openAITrustedAuthorizedEmail(parent))
			require.Empty(t, recordedOpenAIRefreshToken(parent, "synthetic-parent-refresh"))
			require.Equal(t, "pending@example.invalid", parent.GetCredential("email"))
			require.Equal(t, "synthetic-parent-refresh", OpenAIWebRefreshTokenFromAccount(parent))
			if flow == "manual" || flow == "refresh" {
				require.Len(t, creator.writes, 1)
				require.Equal(t, email, creator.writes[0].GetCredential("authorized_email"))
				require.NotEqual(t, parent.Credentials["session"].(map[string]any)["access_token"], creator.writes[0].GetOpenAIAccessToken())
			} else {
				require.Zero(t, client.exchangeCalls.Load())
			}
			prepared, err := s.EnsureSIWCShadowParentIdentity(ctx, parent)
			require.NoError(t, err)
			require.Same(t, parent, prepared)
			require.Equal(t, 1, verifications)
		})
	}
}

func TestSIWCLegacyParentBootstrapRejectsUnprovenOrChangedCredentials(t *testing.T) {
	const email = "synthetic@example.invalid"
	for _, tc := range []struct {
		name, reason   string
		credentials    map[string]any
		verifyErr      error
		beforeCAS      func(*Account)
		restricted     bool
		registeredSIWC bool
		verifyCalls    int
	}{
		{name: "missing access token", credentials: map[string]any{"access_token": ""}, reason: "SIWC_SHADOW_PARENT_IDENTITY_REQUIRED"},
		{name: "expired access token", verifyErr: errors.New("synthetic expired token"), verifyCalls: 1, reason: "SIWC_SHADOW_PARENT_IDENTITY_REQUIRED"},
		{name: "keys unavailable", verifyErr: openai.ErrOAuthAccessTokenKeysUnavailable, verifyCalls: 1, reason: "OPENAI_SIWC_PARENT_VERIFICATION_UNAVAILABLE"},
		{name: "email conflict", credentials: map[string]any{"authorized_email": "other@example.invalid"}, verifyCalls: 1, reason: "SIWC_SHADOW_PARENT_IDENTITY_MISMATCH"},
		{name: "workspace conflict", credentials: map[string]any{"chatgpt_account_id": "other-workspace"}, verifyCalls: 1, reason: "SIWC_SHADOW_PARENT_IDENTITY_MISMATCH"},
		{name: "nested user conflict", credentials: map[string]any{"session": map[string]any{"chatgpt_user_id": "other-user"}}, verifyCalls: 1, reason: "SIWC_SHADOW_PARENT_IDENTITY_MISMATCH"},
		{name: "invalid client", credentials: map[string]any{"client_id": openai.SIWCDynamicClientID}, reason: "SIWC_SHADOW_INVALID_PARENT"},
		{name: "issued SIWC client", credentials: map[string]any{"client_id": "synthetic-registered-siwc-client"}, registeredSIWC: true, reason: "SIWC_SHADOW_INVALID_PARENT"},
		{name: "restricted administrator", restricted: true, reason: "OPENAI_SIWC_ADMIN_REQUIRED"},
		{name: "invalid marker without authorized email", credentials: map[string]any{OpenAIAuthorizedIdentityCredentialKey: "existing-proof"}, reason: "SIWC_SHADOW_PARENT_IDENTITY_REQUIRED"},
		{name: "stale proof for another email", credentials: map[string]any{OpenAIAuthorizedIdentityCredentialKey: "existing-proof", "authorized_email": "other@example.invalid"}, verifyCalls: 1, reason: "SIWC_SHADOW_PARENT_IDENTITY_MISMATCH"},
		{name: "stale proof for the same email", credentials: map[string]any{OpenAIAuthorizedIdentityCredentialKey: "existing-proof", "authorized_email": email}, verifyCalls: 1},
		{name: "custom legacy client", credentials: map[string]any{"client_id": "synthetic-custom-web-client"}, verifyCalls: 1},
		{name: "credential rotated before compare and swap", verifyCalls: 1, reason: "OPENAI_SIWC_PARENT_CHANGED", beforeCAS: func(current *Account) {
			current.Credentials["access_token"] = "synthetic-rotated-access"
		}},
		{name: "duplicate click", verifyCalls: 1, beforeCAS: func(current *Account) {
			RecordOpenAIAuthorizedIdentity(current.Credentials, email)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.restricted {
				ctx = adminaccess.WithPrincipal(ctx, &adminaccess.Principal{})
			}
			s, base, _, _ := siwcTestService(t)
			parent := base.accounts[siwcTestParentID]
			parent.Credentials = map[string]any{"access_token": "synthetic-parent-access", "id_token": testOpenAIAuthorizedIdentityJWT(t, email, openai.ClientID)}
			maps.Copy(parent.Credentials, tc.credentials)
			repo := &siwcParentBootstrapRepo{siwcTestAccountRepo: base, beforeCAS: tc.beforeCAS, registeredSIWC: tc.registeredSIWC}
			s.siwcAccountRepo = repo
			expectedClient := firstNonEmpty(parent.GetCredential("client_id"), openai.ClientID)
			calls := 0
			s.identityVerifier = siwcParentAccessVerifier{verify: func(raw, clientID, _ string) (*openai.OAuthAccessIdentity, error) {
				calls++
				require.Equal(t, "synthetic-parent-access", raw)
				require.Equal(t, expectedClient, clientID)
				return &openai.OAuthAccessIdentity{Email: email, ChatGPTAccountID: "synthetic-workspace", ChatGPTUserID: "synthetic-user"}, tc.verifyErr
			}}
			snapshot, err := repo.GetByID(ctx, parent.ID)
			require.NoError(t, err)
			_, _, err = readSIWCParentBinding(ctx, repo, parent.ID)
			require.Error(t, err)
			require.Zero(t, calls)
			result, err := s.EnsureSIWCShadowParentIdentity(ctx, snapshot)
			require.Equal(t, tc.verifyCalls, calls)
			if tc.reason == "" {
				require.NoError(t, err)
				require.Equal(t, email, openAITrustedAuthorizedEmail(result))
				return
			}
			require.Equal(t, tc.reason, infraerrors.Reason(err))
			require.Nil(t, result)
			require.Equal(t, snapshot.GetCredential(OpenAIAuthorizedIdentityCredentialKey), parent.GetCredential(OpenAIAuthorizedIdentityCredentialKey))
		})
	}
}

type siwcFirstAccountCreator struct {
	repo    *siwcTestAccountRepo
	mu      sync.Mutex
	configs []*SIWCCreateShadowInput
	writes  []*Account
}

func (c *siwcFirstAccountCreator) createVerifiedSIWCShadow(_ context.Context, config *SIWCCreateShadowInput, binding siwcParentBinding, credentials map[string]any) (*Account, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	account := &Account{ID: int64(100 + len(c.writes)), Name: config.Name, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ProxyID: config.ProxyID, Credentials: credentials,
		ParentAccountID: &binding.id, UpstreamProtocol: UpstreamProtocolSIWC, QuotaDimension: QuotaDimensionGlobal}
	if c.repo != nil {
		c.repo.mu.Lock()
		defer c.repo.mu.Unlock()
		for _, previous := range c.repo.accounts {
			if previous.GetCredential("client_id") == account.GetCredential("client_id") {
				return nil, siwcBadRequest("CLIENT_ID_IN_USE", "this client ID belongs to another account")
			}
		}
		c.repo.accounts[account.ID] = account
	}
	c.configs = append(c.configs, config)
	c.writes = append(c.writes, account)
	return account, nil
}

func siwcStartFirstAuthorization(t *testing.T, s *OpenAIOAuthService, adminID int64, config *SIWCCreateShadowInput, proxyID *int64, clientID string) *OpenAIExchangeCodeInput {
	t.Helper()
	start, err := s.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{OAuthFlow: openai.SIWCFlow, AdminID: adminID, CreateShadow: config, ProxyID: proxyID})
	require.NoError(t, err)
	require.Zero(t, start.AccountID)
	authorize, err := url.Parse(start.AuthURL)
	require.NoError(t, err)
	require.Equal(t, openai.SIWCDynamicClientID, authorize.Query().Get("client_id"))
	query := url.Values{"state": {authorize.Query().Get("state")}, "code": {"synthetic-code"}, "client_id": {clientID}}
	return &OpenAIExchangeCodeInput{OAuthFlow: openai.SIWCFlow, AdminID: adminID, SessionID: start.SessionID, CallbackURL: openai.SIWCRedirectURI + "?" + query.Encode()}
}

func TestSIWCFirstAuthorizationUsesFrozenAccountSettings(t *testing.T) {
	s, repo, client, _ := siwcTestService(t)
	creator := &siwcFirstAccountCreator{}
	s.siwcAccountCreator = creator
	s.proxyRepo = &siwcAuthorizationProxyRepo{proxies: map[int64]*Proxy{
		2: {ID: 2, Protocol: ProxyProtocolHTTP, Host: "authorization.invalid", Port: 8080},
	}}
	config := &SIWCCreateShadowInput{ParentAccountID: siwcTestParentID, Name: "original account", GroupIDs: []int64{7}, ProxyID: siwcTestProxyID(3), ProxyPoolConfig: &AccountProxyPoolConfig{Count: 1}}
	input := siwcStartFirstAuthorization(t, s, 20, config, siwcTestProxyID(2), "app_synthetic_new")
	config.Name = "changed name"
	config.GroupIDs[0] = 8
	*config.ProxyID = 4
	config.ProxyPoolConfig.Count = 2
	require.Empty(t, creator.writes)
	require.Zero(t, repo.saves)

	wrong := *input
	wrong.AdminID = 21
	_, err := s.CompleteSIWCAuthorization(context.Background(), &wrong)
	requireSIWCCallbackReason(t, err, "INVALID_SESSION")
	wrong = *input
	wrong.AccountID = 10
	_, err = s.CompleteSIWCAuthorization(context.Background(), &wrong)
	requireSIWCCallbackReason(t, err, "INVALID_SESSION")
	require.Zero(t, client.exchangeCalls.Load())
	input.LoginCredentials = map[string]any{"email": "SYNTHETIC@example.invalid", "password": "synthetic-password"}
	account, err := s.CompleteSIWCAuthorization(context.Background(), input)
	require.NoError(t, err)
	require.NoError(t, ValidateOpenAISiwcInferenceAccount(account))
	require.Equal(t, "original account", account.Name)
	require.Equal(t, []int64{7}, creator.configs[0].GroupIDs)
	require.EqualValues(t, 1, creator.configs[0].ProxyPoolConfig.Count)
	require.EqualValues(t, 3, *account.ProxyID)
	require.Equal(t, "http://authorization.invalid:8080", client.exchangeProxy)
	require.Equal(t, client.exchangeProxy, client.verifyProxy)
	require.Equal(t, "synthetic@example.invalid", account.GetCredential("authorized_email"))
	_, err = s.CompleteSIWCAuthorization(context.Background(), input)
	requireSIWCCallbackReason(t, err, "INVALID_SESSION")
	require.Len(t, creator.writes, 1)
	require.Zero(t, repo.saves)
}

type siwcParallelFirstClient struct {
	SIWCOAuthClient
	token    *openai.TokenResponse
	identity *openai.SIWCIdentity
	entered  chan string
	release  chan struct{}
}

func (c *siwcParallelFirstClient) Exchange(ctx context.Context, _, _, _, clientID, _ string) (*openai.TokenResponse, error) {
	c.entered <- clientID
	select {
	case <-c.release:
		return c.token, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestSIWCFirstAuthorizationsCanExchangeConcurrently(t *testing.T) {
	s, repo, base, _ := siwcTestService(t)
	creator := &siwcFirstAccountCreator{}
	s.siwcAccountCreator = creator
	client := &siwcParallelFirstClient{
		SIWCOAuthClient: s.siwcClient,
		token:           base.token,
		identity:        base.identity,
		entered:         make(chan string, 2),
		release:         make(chan struct{}),
	}
	s.siwcClient = client
	first := siwcStartFirstAuthorization(t, s, 20, &SIWCCreateShadowInput{ParentAccountID: siwcTestParentID, Name: "first"}, nil, "app_first")
	second := siwcStartFirstAuthorization(t, s, 21, &SIWCCreateShadowInput{ParentAccountID: siwcTestParentID, Name: "second"}, nil, "app_second")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	results := make(chan error, 2)
	for _, input := range []*OpenAIExchangeCodeInput{first, second} {
		go func() {
			_, err := s.CompleteSIWCAuthorization(ctx, input)
			results <- err
		}()
	}
	entered := make([]string, 0, 2)
	for range 2 {
		select {
		case clientID := <-client.entered:
			entered = append(entered, clientID)
		case <-ctx.Done():
			t.Fatal("both independent sessions must reach exchange concurrently")
		}
	}
	require.ElementsMatch(t, []string{"app_first", "app_second"}, entered)
	// Release and wait for both writes after observing concurrent exchanges.
	close(client.release)
	for range 2 {
		require.NoError(t, <-results)
	}
	require.Len(t, creator.writes, 2)
	require.Zero(t, repo.saves)
}

func (c *siwcParallelFirstClient) VerifyIDToken(context.Context, string, string, string, string) (*openai.SIWCIdentity, error) {
	return c.identity, nil
}

type siwcFirstImportLeaseCache struct {
	*siwcTestTokenCache
	attempted chan bool
}

func (c *siwcFirstImportLeaseCache) AcquireOwnedRefreshLock(ctx context.Context, key, owner string, ttl time.Duration) (bool, error) {
	acquired, err := c.siwcTestTokenCache.AcquireOwnedRefreshLock(ctx, key, owner, ttl)
	select {
	case c.attempted <- acquired:
	default:
	}
	return acquired, err
}

func TestSIWCFirstRefreshImportsRotateSameRegistrationOnce(t *testing.T) {
	s, repo, client, cache := siwcTestService(t)
	creator := &siwcFirstAccountCreator{repo: repo}
	s.siwcAccountCreator = creator
	lease := &siwcFirstImportLeaseCache{siwcTestTokenCache: cache, attempted: make(chan bool, 8)}
	s.SetSIWCDependencies(repo, s.siwcSettingRepo, lease, NewOAuthRefreshAPI(repo, lease))
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client.refreshFn = func(_, _ string) (*openai.TokenResponse, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return client.token, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	input := OpenAISIWCRefreshInput{AdminID: 20, CreateShadow: &SIWCCreateShadowInput{ParentAccountID: siwcTestParentID, Name: "first"}, RefreshToken: "synthetic-import", ClientID: "app_first"}
	results := make(chan error, 2)
	go func() {
		_, err := s.ImportSIWCRefreshToken(ctx, input)
		results <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first import did not reach the provider")
	}
	second := input
	second.AdminID = 21
	go func() {
		_, err := s.ImportSIWCRefreshToken(ctx, second)
		results <- err
	}()
	waiting := false
	for !waiting {
		select {
		case acquired := <-lease.attempted:
			waiting = !acquired
		case <-entered:
			t.Fatal("both imports attempted a refresh for the same registration")
		case <-ctx.Done():
			t.Fatal("second import did not attempt to acquire the registration lease")
		}
	}
	close(release)
	firstErr, secondErr := <-results, <-results
	if firstErr != nil {
		firstErr, secondErr = secondErr, firstErr
	}
	require.NoError(t, firstErr)
	requireSIWCCallbackReason(t, secondErr, "CLIENT_ID_IN_USE")
	require.EqualValues(t, 1, client.refreshCalls.Load())
	require.Len(t, creator.writes, 1)
}

type siwcFirstCancelClient struct {
	SIWCOAuthClient
	cancel context.CancelFunc
}

func (c *siwcFirstCancelClient) VerifyIDToken(ctx context.Context, token, clientID, nonce, proxyURL string) (*openai.SIWCIdentity, error) {
	identity, err := c.SIWCOAuthClient.VerifyIDToken(ctx, token, clientID, nonce, proxyURL)
	c.cancel()
	return identity, err
}

func TestSIWCFirstAuthorizationFailureDoesNotCreateAccount(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		prepare      func(*siwcTestOAuthClient, *OpenAIExchangeCodeInput)
	}{
		{"exchange", "EXCHANGE_UNAVAILABLE", func(client *siwcTestOAuthClient, _ *OpenAIExchangeCodeInput) {
			client.exchangeErr = errors.New("exchange failed")
		}},
		{"verification", "INVALID_IDENTITY", func(client *siwcTestOAuthClient, _ *OpenAIExchangeCodeInput) {
			client.verifyErr = errors.New("verification failed")
		}},
		{"issuer", "INVALID_IDENTITY", func(client *siwcTestOAuthClient, _ *OpenAIExchangeCodeInput) {
			client.identity.Issuer = "https://untrusted.invalid"
		}},
		{"unverified email", "INVALID_IDENTITY", func(client *siwcTestOAuthClient, _ *OpenAIExchangeCodeInput) {
			client.identity.EmailVerified = false
		}},
		{"wrong parent email", "IDENTITY_MISMATCH", func(client *siwcTestOAuthClient, _ *OpenAIExchangeCodeInput) {
			client.identity.Email = "different-parent@example.invalid"
		}},
		{"scope", "SCOPE_INSUFFICIENT", func(client *siwcTestOAuthClient, _ *OpenAIExchangeCodeInput) { client.token.Scope = "openid email" }},
		{"token", "INVALID_TOKEN_RESPONSE", func(client *siwcTestOAuthClient, _ *OpenAIExchangeCodeInput) { client.token.RefreshToken = "" }},
		{"login identity", "IDENTITY_MISMATCH", func(_ *siwcTestOAuthClient, in *OpenAIExchangeCodeInput) {
			in.LoginCredentials = map[string]any{"email": "other@example.invalid", "password": "synthetic-password"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, repo, client, _ := siwcTestService(t)
			creator := &siwcFirstAccountCreator{}
			s.siwcAccountCreator = creator
			input := siwcStartFirstAuthorization(t, s, 20, &SIWCCreateShadowInput{ParentAccountID: siwcTestParentID, Name: "first"}, nil, "app_first")
			tc.prepare(client, input)
			_, err := s.CompleteSIWCAuthorization(context.Background(), input)
			requireSIWCCallbackReason(t, err, tc.reason)
			_, err = s.CompleteSIWCAuthorization(context.Background(), input)
			requireSIWCCallbackReason(t, err, "INVALID_SESSION")
			require.EqualValues(t, 1, client.exchangeCalls.Load())
			require.Empty(t, creator.writes)
			require.Zero(t, repo.saves)
		})
	}
}

func TestSIWCFirstAuthorizationAndImportHonorCancellationBeforeWrite(t *testing.T) {
	for _, importRefresh := range []bool{false, true} {
		s, repo, _, _ := siwcTestService(t)
		creator := &siwcFirstAccountCreator{}
		s.siwcAccountCreator = creator
		ctx, cancel := context.WithCancel(context.Background())
		s.siwcClient = &siwcFirstCancelClient{SIWCOAuthClient: s.siwcClient, cancel: cancel}
		config := &SIWCCreateShadowInput{ParentAccountID: siwcTestParentID, Name: "first"}
		var err error
		if importRefresh {
			_, err = s.ImportSIWCRefreshToken(ctx, OpenAISIWCRefreshInput{AdminID: 20, CreateShadow: config, RefreshToken: "synthetic-import", ClientID: "app_first"})
		} else {
			input := siwcStartFirstAuthorization(t, s, 20, config, nil, "app_first")
			_, err = s.CompleteSIWCAuthorization(ctx, input)
		}
		cancel()
		require.ErrorIs(t, err, context.Canceled)
		require.Empty(t, creator.writes)
		require.Zero(t, repo.saves)
	}
}

func TestSIWCFirstRefreshImportRequiresUpstreamIdentityAndScope(t *testing.T) {
	s, repo, client, _ := siwcTestService(t)
	creator := &siwcFirstAccountCreator{}
	s.siwcAccountCreator = creator
	input := OpenAISIWCRefreshInput{AdminID: 20, CreateShadow: &SIWCCreateShadowInput{ParentAccountID: siwcTestParentID, Name: "imported"}, RefreshToken: "synthetic-import", ClientID: "app_first"}
	client.token.IDToken = ""
	account, err := s.ImportSIWCRefreshToken(context.Background(), input)
	requireSIWCCallbackReason(t, err, "MANUAL_AUTH_REQUIRED")
	require.Nil(t, account)
	require.Empty(t, creator.writes)
	require.Zero(t, repo.saves)
	client.token.IDToken = "synthetic-upstream-id-token"
	client.token.Scope = ""
	_, err = s.ImportSIWCRefreshToken(context.Background(), input)
	requireSIWCCallbackReason(t, err, "SCOPE_INSUFFICIENT")
	require.Empty(t, creator.writes)
	client.token.Scope = openai.SIWCScopes
	client.token.RefreshToken = ""
	account, err = s.ImportSIWCRefreshToken(context.Background(), input)
	require.NoError(t, err)
	require.NoError(t, ValidateOpenAISiwcInferenceAccount(account))
	require.Equal(t, "synthetic-upstream-id-token", account.GetCredential("id_token"))
	require.Equal(t, input.RefreshToken, account.GetCredential("refresh_token"))
	require.Empty(t, client.nonce)
	require.Len(t, creator.writes, 1)
	require.Zero(t, repo.saves)
}

func TestSIWCFirstAuthorizationRejectsAmbiguousAccountTarget(t *testing.T) {
	s, _, client, _ := siwcTestService(t)
	config := &SIWCCreateShadowInput{ParentAccountID: siwcTestParentID, Name: "first"}
	_, err := s.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{OAuthFlow: openai.SIWCFlow, AdminID: 20, AccountID: 10, CreateShadow: config})
	requireSIWCCallbackReason(t, err, "ACCOUNT_MISMATCH")
	_, err = s.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{OAuthFlow: openai.SIWCFlow, CreateShadow: config})
	requireSIWCCallbackReason(t, err, "ADMIN_REQUIRED")
	_, err = s.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{OAuthFlow: openai.SIWCFlow, AdminID: 20})
	requireSIWCCallbackReason(t, err, "ACCOUNT_REQUIRED")
	_, err = s.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{OAuthFlow: "codex", AdminID: 20, CreateShadow: config})
	requireSIWCCallbackReason(t, err, "FLOW_MISMATCH")
	_, err = s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AdminID: 20, AccountID: 10, CreateShadow: config})
	requireSIWCCallbackReason(t, err, "ACCOUNT_MISMATCH")
	_, err = s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{CreateShadow: config})
	requireSIWCCallbackReason(t, err, "ADMIN_REQUIRED")
	_, err = s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AdminID: 20})
	requireSIWCCallbackReason(t, err, "ACCOUNT_REQUIRED")
	require.Zero(t, client.refreshCalls.Load())
}
