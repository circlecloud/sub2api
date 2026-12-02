package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

type siwcLoginAccountRepository struct {
	AccountRepository
	account *Account
	reads   []int64
	writes  int
}

func (r *siwcLoginAccountRepository) GetByID(_ context.Context, id int64) (*Account, error) {
	r.reads = append(r.reads, id)
	if r.account == nil || r.account.ID != id {
		return nil, nil
	}
	return cloneOpenAILoginToOAuthAccount(r.account), nil
}
func (r *siwcLoginAccountRepository) UpdateLoginCredentials(context.Context, int64, map[string]any) error {
	r.writes++
	return errors.New("login fields must be saved by SIWC completion")
}
func (r *siwcLoginAccountRepository) Update(context.Context, *Account) error {
	r.writes++
	return errors.New("account must be saved by SIWC completion")
}
func (r *siwcLoginAccountRepository) Create(context.Context, *Account) error {
	r.writes++
	return errors.New("authorization must reuse the bound account")
}

type siwcLoginAuthorizationMock struct {
	generateInput OpenAIAuthURLInput
	completion    *OpenAIExchangeCodeInput
	result        *Account
	completionErr error
	calls         int
}

func (m *siwcLoginAuthorizationMock) EnsureSIWCShadowParentIdentity(_ context.Context, parent *Account) (*Account, error) {
	return parent, ValidateSIWCShadowParent(parent)
}

func (m *siwcLoginAuthorizationMock) GenerateAuthURLForContext(_ context.Context, input OpenAIAuthURLInput) (*OpenAIAuthURLResult, error) {
	m.generateInput = input
	return &OpenAIAuthURLResult{OAuthFlow: "siwc", AccountID: input.AccountID, AgentName: "Synthetic App", ClientID: "synthetic-issued-client", SessionID: "synthetic-oauth-session", AuthURL: "https://auth.openai.com/api/accounts/authorize?state=synthetic-state", RedirectURI: "http://127.0.0.1:1455/auth/callback"}, nil
}
func (m *siwcLoginAuthorizationMock) CompleteSIWCAuthorization(_ context.Context, input *OpenAIExchangeCodeInput) (*Account, error) {
	m.calls++
	m.completion = input
	return m.result, m.completionErr
}

func TestOpenAILoginSIWCUsesBoundAccountAndCommonCompletion(t *testing.T) {
	for _, method := range []string{OpenAILoginMethodEmailOTP, OpenAILoginMethodPasswordTOTP} {
		t.Run(method, func(t *testing.T) {
			original := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: false, Credentials: map[string]any{"oauth_flow": "siwc", "client_id": "synthetic-issued-client", "verified_issuer": openai.SIWCIssuer, "verified_subject": "synthetic-subject", "email": "synthetic@example.test", "password": "synthetic-old-password", "refresh_token": "synthetic-old-refresh"}}
			bindSIWCTestShadow(t, original, siwcTestParent(siwcTestParentID, "synthetic@example.test"))
			repo := &siwcLoginAccountRepository{account: original}
			completed := cloneOpenAILoginToOAuthAccount(original)
			completed.Credentials["refresh_token"] = "synthetic-rotated-refresh"
			authorization := &siwcLoginAuthorizationMock{result: completed}
			authClient := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
				require.Equal(t, "siwc", input.OAuthFlow)
				require.Equal(t, "Synthetic App", input.AgentName)
				require.Equal(t, "synthetic-issued-client", input.ClientID)
				require.Equal(t, "synthetic-new-password", input.Password.Password)
				require.Equal(t, "synthetic-old-password", repo.account.GetCredential("password"))
				return &OpenAILoginToOAuthAuthorizeResult{RedirectURL: "http://127.0.0.1:1455/auth/callback?code=synthetic-code&state=synthetic-state", CandidateClientIDs: []string{"synthetic-issued-client"}}, nil
			}}
			svc := &OpenAILoginToOAuthService{accountRepo: repo, authClient: authClient, siwcOAuth: authorization}
			account, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{OAuthFlow: "siwc", AccountID: 42, AdminID: 7, LoginMethod: method, Email: "synthetic@example.test", Password: &OpenAIAccountPasswordInput{Password: "synthetic-new-password"}, TOTPSecret: "JBSWY3DPEHPK3PXP"})
			require.NoError(t, err)
			require.Same(t, completed, account)
			require.Equal(t, int64(42), authorization.generateInput.AccountID)
			require.Equal(t, int64(7), authorization.generateInput.AdminID)
			require.Equal(t, "siwc", authorization.generateInput.OAuthFlow)
			require.Equal(t, "synthetic-oauth-session", authorization.completion.SessionID)
			require.Equal(t, int64(42), authorization.completion.AccountID)
			require.Equal(t, int64(7), authorization.completion.AdminID)
			require.Equal(t, []string{"synthetic-issued-client"}, authorization.completion.CandidateClientIDs)
			require.Equal(t, map[string]any{"email": "synthetic@example.test", "password": "synthetic-new-password", "totp_secret": "JBSWY3DPEHPK3PXP", "login_method": method}, authorization.completion.LoginCredentials)
			require.Equal(t, []int64{original.ID}, repo.reads)
			require.Zero(t, repo.writes)
			require.False(t, account.Schedulable)
		})
	}
}

func TestOpenAILoginSIWCFailuresPreserveLoginCredentials(t *testing.T) {
	for _, stage := range []string{"login", "completion", "missing_callback"} {
		t.Run(stage, func(t *testing.T) {
			original := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Schedulable: false, Credentials: map[string]any{"oauth_flow": "siwc", "client_id": "synthetic-issued-client", "verified_issuer": openai.SIWCIssuer, "verified_subject": "synthetic-subject", "email": "synthetic@example.test", "password": "synthetic-old-password", "totp_secret": "JBSWY3DPEHPK3PXP", "refresh_token": "synthetic-old-refresh"}}
			bindSIWCTestShadow(t, original, siwcTestParent(siwcTestParentID, "synthetic@example.test"))
			snapshot := cloneOpenAILoginToOAuthMap(original.Credentials)
			repo := &siwcLoginAccountRepository{account: original}
			authorization := &siwcLoginAuthorizationMock{}
			if stage == "completion" {
				authorization.completionErr = errors.New("synthetic identity validation failure")
			}
			client := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
				if stage == "login" {
					return nil, errors.New("synthetic MFA challenge")
				}
				if stage == "missing_callback" {
					return &OpenAILoginToOAuthAuthorizeResult{Code: "synthetic-code"}, nil
				}
				return &OpenAILoginToOAuthAuthorizeResult{RedirectURL: "http://127.0.0.1:1455/auth/callback?code=synthetic-code&state=synthetic-state"}, nil
			}}
			svc := &OpenAILoginToOAuthService{accountRepo: repo, authClient: client, siwcOAuth: authorization}
			account, err := svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{AccountID: 42, AdminID: 7, Email: "synthetic@example.test", Password: &OpenAIAccountPasswordInput{Password: "synthetic-new-password"}, TOTPSecret: "MFRGGZDFMZTWQ2LK"})
			require.Error(t, err)
			require.Nil(t, account)
			require.Equal(t, snapshot, repo.account.Credentials)
			require.Zero(t, repo.writes)
			if stage != "completion" {
				require.Zero(t, authorization.calls)
			}
		})
	}
}

func TestOpenAILoginSIWCSelectsOneAuthorizationProxy(t *testing.T) {
	for _, method := range []string{OpenAILoginMethodEmailOTP, OpenAILoginMethodPasswordTOTP} {
		for _, tc := range []struct {
			name                  string
			proxyID, oauthProxyID *int64
			want                  string
		}{
			{"inherit", nil, nil, "http://bound-proxy.invalid:8080"},
			{"proxy", siwcTestProxyID(2), nil, "http://selected-proxy.invalid:8080"},
			{"oauth priority", siwcTestProxyID(2), siwcTestProxyID(3), "http://oauth-proxy.invalid:8080"},
			{"direct", nil, siwcTestProxyID(4), ""},
			{"pool", nil, siwcTestProxyID(5), "http://first-member.invalid:8080"},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				oauth, repo, siwcClient, _ := siwcTestService(t)
				repo.accounts[10].ProxyID = siwcTestProxyID(1)
				repo.accounts[10].Credentials["email"] = "synthetic@example.invalid"
				proxies := &siwcAuthorizationProxyRepo{proxies: map[int64]*Proxy{
					1: {ID: 1, Protocol: ProxyProtocolHTTP, Host: "bound-proxy.invalid", Port: 8080},
					2: {ID: 2, Protocol: ProxyProtocolHTTP, Host: "selected-proxy.invalid", Port: 8080},
					3: {ID: 3, Protocol: ProxyProtocolHTTP, Host: "oauth-proxy.invalid", Port: 8080},
					4: {ID: 4, Protocol: ProxyProtocolDirect},
					5: {ID: 5, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin},
				}}
				oauth.proxyRepo = proxies
				members := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
					{ID: 51, ProxyID: 5, Scheme: ProxyProtocolHTTP, NormalizedURL: "http://first-member.invalid:8080", Enabled: true, Status: StatusActive, Weight: 1},
					{ID: 52, ProxyID: 5, Scheme: ProxyProtocolHTTP, NormalizedURL: "http://second-member.invalid:8080", Enabled: true, Status: StatusActive, Weight: 1},
				}}
				oauth.proxyResolver = NewProxyResolver(members)
				t.Cleanup(oauth.proxyResolver.Stop)
				client := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
					require.Equal(t, tc.want, input.ProxyURL)
					u, err := url.Parse(input.AuthURL)
					require.NoError(t, err)
					callback := openai.SIWCRedirectURI + "?" + url.Values{"code": {"synthetic-code"}, "state": {u.Query().Get("state")}, "client_id": {"app_synthetic_registered"}}.Encode()
					return &OpenAILoginToOAuthAuthorizeResult{RedirectURL: callback, CandidateClientIDs: []string{"app_synthetic_registered"}}, nil
				}}
				svc := &OpenAILoginToOAuthService{accountRepo: repo, authClient: client, oauthService: oauth, proxyRepo: proxies}
				account, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{OAuthFlow: "siwc", AccountID: 10, AdminID: 20, LoginMethod: method, Email: "synthetic@example.invalid", Password: &OpenAIAccountPasswordInput{Password: "synthetic-password"}, TOTPSecret: "JBSWY3DPEHPK3PXP", ProxyID: tc.proxyID, OAuthProxyID: tc.oauthProxyID})
				require.NoError(t, err)
				require.Equal(t, tc.want, siwcClient.exchangeProxy)
				require.Equal(t, tc.want, siwcClient.verifyProxy)
				require.Equal(t, 1, proxies.reads, "the proxy pool must be resolved once for login and exchange")
				require.Equal(t, siwcTestProxyID(1), account.ProxyID)
				require.Equal(t, siwcTestProxyID(1), repo.accounts[10].ProxyID)
			})
		}
	}
}

type siwcLoginProxyChangingRepo struct {
	*siwcTestAccountRepo
	reads int
}

func (r *siwcLoginProxyChangingRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	account, err := r.siwcTestAccountRepo.GetByID(ctx, id)
	r.reads++
	if err == nil && r.reads == 1 {
		r.mu.Lock()
		r.accounts[id].ProxyID = siwcTestProxyID(2)
		r.mu.Unlock()
	}
	return account, err
}

func TestOpenAILoginSIWCInheritsProxyAtSessionCreation(t *testing.T) {
	for _, method := range []string{OpenAILoginMethodEmailOTP, OpenAILoginMethodPasswordTOTP} {
		for _, explicit := range []bool{false, true} {
			name := "inherit latest"
			if explicit {
				name = "explicit selection"
			}
			t.Run(method+"/"+name, func(t *testing.T) {
				oauth, originalRepo, siwcClient, _ := siwcTestService(t)
				originalRepo.accounts[10].ProxyID = siwcTestProxyID(1)
				originalRepo.accounts[10].Credentials["email"] = "synthetic@example.invalid"
				repo := &siwcLoginProxyChangingRepo{siwcTestAccountRepo: originalRepo}
				oauth.siwcAccountRepo = repo
				oauth.proxyRepo = &siwcAuthorizationProxyRepo{proxies: map[int64]*Proxy{
					1: {ID: 1, Protocol: ProxyProtocolHTTP, Host: "old-proxy.invalid", Port: 8080},
					2: {ID: 2, Protocol: ProxyProtocolHTTP, Host: "latest-proxy.invalid", Port: 8080},
				}}
				want := "http://latest-proxy.invalid:8080"
				var selected *int64
				if explicit {
					selected, want = siwcTestProxyID(1), "http://old-proxy.invalid:8080"
				}
				client := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
					require.Equal(t, want, input.ProxyURL)
					u, err := url.Parse(input.AuthURL)
					require.NoError(t, err)
					callback := openai.SIWCRedirectURI + "?" + url.Values{"code": {"synthetic-code"}, "state": {u.Query().Get("state")}, "client_id": {"app_synthetic_registered"}}.Encode()
					return &OpenAILoginToOAuthAuthorizeResult{RedirectURL: callback, CandidateClientIDs: []string{"app_synthetic_registered"}}, nil
				}}
				svc := &OpenAILoginToOAuthService{accountRepo: repo, authClient: client, oauthService: oauth}
				account, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{OAuthFlow: "siwc", AccountID: 10, AdminID: 20, LoginMethod: method, Email: "synthetic@example.invalid", Password: &OpenAIAccountPasswordInput{Password: "synthetic-password"}, TOTPSecret: "JBSWY3DPEHPK3PXP", OAuthProxyID: selected})
				require.NoError(t, err)
				require.Equal(t, want, siwcClient.exchangeProxy)
				require.Equal(t, want, siwcClient.verifyProxy)
				require.Equal(t, siwcTestProxyID(2), account.ProxyID)
			})
		}
	}
}

func TestOpenAILoginSIWCInvalidProxyFailsBeforeBrowserLogin(t *testing.T) {
	oauth, repo, _, _ := siwcTestService(t)
	repo.accounts[10].Credentials["email"] = "synthetic@example.invalid"
	oauth.proxyRepo = &siwcAuthorizationProxyRepo{}
	client := &fakeOpenAILoginToOAuthClient{}
	svc := &OpenAILoginToOAuthService{accountRepo: repo, authClient: client, oauthService: oauth}
	_, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{OAuthFlow: "siwc", AccountID: 10, AdminID: 20, OAuthProxyID: siwcTestProxyID(99)})
	require.Error(t, err)
	require.Zero(t, client.calls)
	require.Zero(t, repo.saves)
}

func TestOpenAILoginSIWCRejectsUnboundRegistrationBeforeBrowserLogin(t *testing.T) {
	account := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{
		"oauth_flow": openai.SIWCFlow, "client_id": "synthetic-issued-client",
	}}
	bindSIWCTestShadow(t, account, siwcTestParent(siwcTestParentID, "synthetic@example.test"))
	repo := &siwcLoginAccountRepository{account: account}
	client := &fakeOpenAILoginToOAuthClient{}
	authorization := &siwcLoginAuthorizationMock{}
	svc := &OpenAILoginToOAuthService{accountRepo: repo, authClient: client, siwcOAuth: authorization}

	_, err := svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{AccountID: account.ID, AdminID: 7})
	requireSIWCCallbackReason(t, err, "REGISTRATION_INVALID")
	require.Zero(t, client.calls)
	require.Zero(t, authorization.generateInput.AccountID)
	require.Zero(t, authorization.calls)
	require.Zero(t, repo.writes)
}

func TestOpenAILoginSIWCFlowNormalization(t *testing.T) {
	for _, entrypoint := range []string{"create", "reauthorize"} {
		for _, tc := range []struct {
			flow       string
			storedFlow string
			valid      bool
		}{{"siwc", "siwc", true}, {"SIWC", "siwc", true}, {"\u00a0 SIWC\u2003", "siwc", true}, {"ſiwc", "siwc", false}, {"siwc-other", "siwc", false}, {"", "ſiwc", false}, {"", "other", false}, {"", "\u00a0 SIWC\u2003", true}} {
			if entrypoint == "create" && tc.flow == "" {
				continue
			}
			t.Run(entrypoint+"/request="+tc.flow+"/stored="+tc.storedFlow, func(t *testing.T) {
				original := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": tc.storedFlow, "client_id": "synthetic-issued-client", "verified_issuer": openai.SIWCIssuer, "verified_subject": "synthetic-subject", "email": "synthetic@example.test"}}
				bindSIWCTestShadow(t, original, siwcTestParent(siwcTestParentID, "synthetic@example.test"))
				repo := &siwcLoginAccountRepository{account: original}
				authorization := &siwcLoginAuthorizationMock{result: original}
				client := &fakeOpenAILoginToOAuthClient{result: serviceOpenAILoginToOAuthAuthorizeResultShim{RedirectURL: "http://127.0.0.1:1455/auth/callback?code=synthetic-code&state=synthetic-state"}}
				svc := &OpenAILoginToOAuthService{accountRepo: repo, authClient: client, siwcOAuth: authorization}
				var account *Account
				var err error
				if entrypoint == "create" {
					account, err = svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{OAuthFlow: tc.flow, AccountID: 42, AdminID: 7})
				} else {
					account, err = svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{OAuthFlow: tc.flow, AccountID: 42, AdminID: 7})
				}
				if tc.valid {
					require.NoError(t, err)
					require.Same(t, original, account)
					require.Equal(t, "siwc", authorization.generateInput.OAuthFlow)
					require.Equal(t, "siwc", client.last.OAuthFlow)
					require.Equal(t, 1, authorization.calls)
				} else {
					require.Error(t, err)
					require.Contains(t, err.Error(), "OPENAI_OAUTH_FLOW_INVALID")
					require.Nil(t, account)
					require.Zero(t, client.calls)
					require.Zero(t, authorization.calls)
				}
				require.Zero(t, repo.writes)
			})
		}
	}
}

func TestOpenAILoginSIWCValidatesCreationTarget(t *testing.T) {
	create := &SIWCCreateShadowInput{ParentAccountID: siwcTestParentID, Name: "Synthetic new account"}
	for _, input := range []OpenAILoginCreateOAuthInput{
		{OAuthFlow: "siwc"},
		{OAuthFlow: "siwc", AccountID: 42, CreateShadow: create},
		{OAuthFlow: "codex", CreateShadow: create},
		{CreateShadow: create},
		{OAuthFlow: "unsupported", CreateShadow: create},
	} {
		client := &fakeOpenAILoginToOAuthClient{}
		authorization := &siwcLoginAuthorizationMock{}
		svc := &OpenAILoginToOAuthService{accountRepo: &siwcLoginAccountRepository{}, authClient: client, siwcOAuth: authorization}
		account, err := svc.CreateOAuthFromEmailOTP(context.Background(), input)
		require.Error(t, err)
		require.Nil(t, account)
		require.Zero(t, client.calls)
		require.Zero(t, authorization.generateInput)
	}
	var input OpenAILoginCreateOAuthInput
	require.NoError(t, json.Unmarshal([]byte(`{"oauth_flow":"siwc","create_shadow":{"parent_account_id":1000,"name":"Synthetic new account"},"admin_id":999}`), &input))
	require.Equal(t, create, input.CreateShadow)
	require.Zero(t, input.AdminID, "administrator identity must come from the authenticated handler")
}

func TestOpenAILoginSIWCCreatesThroughCommonCompletion(t *testing.T) {
	for _, method := range []string{OpenAILoginMethodEmailOTP, OpenAILoginMethodPasswordTOTP} {
		t.Run(method, func(t *testing.T) {
			create := &SIWCCreateShadowInput{ParentAccountID: siwcTestParentID, Name: "Synthetic new account"}
			completed := &Account{ID: 43, Name: create.Name}
			authorization := &siwcLoginAuthorizationMock{result: completed}
			ctx := WithOpenAILoginFlowLogger(WithOpenAILoginOwner(context.Background(), 7), OpenAILoginFlowLoggerFunc(func(ctx context.Context, event OpenAILoginFlowLogEvent) {
				switch event.Phase {
				case "otp_required":
					require.Zero(t, event.AccountID)
					require.NoError(t, SubmitOpenAILoginOTP(ctx, OpenAILoginSubmitOTPInput{
						SessionID: event.SessionID, ChallengeID: event.ChallengeID, Code: "123456", VerificationType: event.VerificationType,
					}))
				case "workspace_required":
					require.Zero(t, event.AccountID)
					require.NoError(t, SubmitOpenAILoginWorkspace(ctx, event.SessionID, event.ChallengeID, "synthetic-team"))
				}
			}))
			client := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
				require.Zero(t, authorization.calls)
				require.Equal(t, method, input.LoginMethod)
				require.Equal(t, "synthetic@example.test", input.Email)
				require.NotNil(t, input.WorkspaceSelector)
				var code string
				var err error
				if method == OpenAILoginMethodPasswordTOTP {
					require.Equal(t, "synthetic-password", input.Password.Password)
					require.Equal(t, "manual", input.TOTPMode)
					code, err = input.TOTPProvider.WaitForOpenAITOTP(ctx)
				} else {
					require.Empty(t, input.Password.Password)
					code, err = input.ManualOTPProvider.WaitForOpenAIEmailOTP(ctx)
					*input.CreatedPassword = "synthetic-generated-password"
				}
				require.NoError(t, err)
				require.Equal(t, "123456", code)
				workspace, err := input.WorkspaceSelector.WaitForOpenAIWorkspaceSelection(ctx, []OpenAIWorkspaceOption{{ID: "synthetic-personal"}, {ID: "synthetic-team"}})
				require.NoError(t, err)
				require.Equal(t, "synthetic-team", workspace)
				return &OpenAILoginToOAuthAuthorizeResult{RedirectURL: "http://127.0.0.1:1455/auth/callback?code=synthetic-code&state=synthetic-state"}, nil
			}}
			parent := siwcTestParent(siwcTestParentID, "synthetic@example.test")
			repo := &siwcLoginAccountRepository{account: parent}
			svc := &OpenAILoginToOAuthService{accountRepo: repo, authClient: client, siwcOAuth: authorization}
			input := OpenAILoginCreateOAuthInput{OAuthFlow: "siwc", CreateShadow: create, AdminID: 7, LoginMethod: method, Email: "Synthetic@Example.Test"}
			if method == OpenAILoginMethodPasswordTOTP {
				input.TOTPMode = "manual"
				input.Password = &OpenAIAccountPasswordInput{Password: "synthetic-password"}
			}
			account, err := svc.CreateOAuthFromEmailOTP(ctx, input)
			require.NoError(t, err)
			require.Same(t, completed, account)
			require.Equal(t, 1, authorization.calls)
			require.Same(t, create, authorization.generateInput.CreateShadow)
			require.Zero(t, authorization.generateInput.AccountID)
			require.Zero(t, authorization.completion.AccountID)
			require.Equal(t, int64(7), authorization.generateInput.AdminID)
			require.Equal(t, int64(7), authorization.completion.AdminID)
			require.Equal(t, "synthetic-oauth-session", authorization.completion.SessionID)
			require.Equal(t, "synthetic@example.test", authorization.completion.LoginCredentials["email"])
			wantPassword := "synthetic-password"
			if method == OpenAILoginMethodEmailOTP {
				wantPassword = "synthetic-generated-password"
			}
			require.Equal(t, wantPassword, authorization.completion.LoginCredentials["password"])
			require.Equal(t, []int64{siwcTestParentID}, repo.reads)
			require.Zero(t, repo.writes)
		})
	}
}

func TestOpenAILoginSIWCDoesNotCompleteCreationOnLoginFailureOrCancellation(t *testing.T) {
	for _, stage := range []string{"login failure", "missing callback", "cancel after callback"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			authorization := &siwcLoginAuthorizationMock{}
			client := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
				switch stage {
				case "login failure":
					return nil, errors.New("synthetic login failure")
				case "missing callback":
					return &OpenAILoginToOAuthAuthorizeResult{}, nil
				default:
					cancel()
					return &OpenAILoginToOAuthAuthorizeResult{RedirectURL: "http://127.0.0.1:1455/auth/callback?code=synthetic-code&state=synthetic-state"}, nil
				}
			}}
			parent := siwcTestParent(siwcTestParentID, "synthetic@example.test")
			parent.Credentials["email"] = "synthetic@example.test"
			parent.Credentials["password"] = "synthetic-parent-password"
			parent.Credentials["totp_secret"] = "JBSWY3DPEHPK3PXP"
			snapshot := cloneOpenAILoginToOAuthMap(parent.Credentials)
			repo := &siwcLoginAccountRepository{account: parent}
			svc := &OpenAILoginToOAuthService{accountRepo: repo, authClient: client, siwcOAuth: authorization}
			account, err := svc.CreateOAuthFromEmailOTP(ctx, OpenAILoginCreateOAuthInput{
				OAuthFlow: "siwc", CreateShadow: &SIWCCreateShadowInput{ParentAccountID: siwcTestParentID, Name: "Synthetic new account"}, AdminID: 7, LoginMethod: OpenAILoginMethodPasswordTOTP,
			})
			require.Error(t, err)
			if stage == "cancel after callback" {
				require.ErrorIs(t, err, context.Canceled)
			}
			require.Nil(t, account)
			require.Equal(t, 1, client.calls)
			require.Zero(t, authorization.calls)
			require.Equal(t, snapshot, parent.Credentials)
			require.Zero(t, repo.writes)
		})
	}
}

func TestOpenAILoginSIWCCreationBorrowsOnlyMatchingPasswordAndTOTP(t *testing.T) {
	const (
		email      = "synthetic@example.test"
		password   = "synthetic-parent-password"
		seed       = "JBSWY3DPEHPK3PXP"
		manualPass = "synthetic-submitted-password"
		manualSeed = "MFRGGZDFMZTWQ2LK"
	)
	for _, tc := range []struct {
		name, parentType, parentEmail, parentPassword, parentSeed string
		method, submittedPassword, submittedSeed, totpMode        string
		prompt, wantPassword, wantSeed                            string
		borrowed, unknownWorkspace                                bool
		stored                                                    map[string]any
		hints                                                     [2]bool
	}{
		{name: "OAuth parent only", parentEmail: email, parentPassword: password, parentSeed: seed, wantPassword: password, wantSeed: seed, borrowed: true},
		{name: "Web parent only", parentType: AccountTypeWeb, parentEmail: " SYNTHETIC@example.test ", parentPassword: password, parentSeed: seed, wantPassword: password, wantSeed: seed, borrowed: true},
		{name: "parent password and manual second factor", parentEmail: email, parentPassword: password, parentSeed: seed, totpMode: "manual", wantPassword: password, borrowed: true},
		{name: "parent password only", parentEmail: email, parentPassword: password, wantPassword: password, borrowed: true},
		{name: "parent seed and prompted password", parentEmail: email, parentSeed: seed, prompt: manualPass, wantPassword: manualPass, wantSeed: seed, borrowed: true},
		{name: "parent password and submitted seed", parentEmail: email, parentPassword: password, parentSeed: seed, submittedSeed: manualSeed, wantPassword: password, wantSeed: manualSeed, borrowed: true},
		{name: "submitted credentials override both secrets", parentEmail: email, parentPassword: password, parentSeed: seed, submittedPassword: manualPass, submittedSeed: manualSeed, wantPassword: manualPass, wantSeed: manualSeed},
		{name: "unbound stored email requires password prompt", parentPassword: password, parentSeed: seed, prompt: manualPass, wantPassword: manualPass},
		{name: "pending parent login email requires password prompt", parentEmail: "pending@example.test", parentPassword: password, parentSeed: seed, prompt: manualPass, wantPassword: manualPass},
		{name: "email OTP preserves the selected login path", parentEmail: email, parentPassword: password, parentSeed: seed, method: OpenAILoginMethodEmailOTP},
		{name: "unknown parent workspace keeps human selection", parentEmail: email, parentPassword: password, parentSeed: seed, wantPassword: password, wantSeed: seed, borrowed: true, unknownWorkspace: true},
		{
			name: "legacy session login inputs", parentType: AccountTypeWeb,
			stored: map[string]any{"session": map[string]any{"email": email, "password": "  synthetic-parent-password  ", "totp_secret": seed}},
			hints:  [2]bool{true, true}, wantPassword: "  synthetic-parent-password  ", wantSeed: seed, borrowed: true,
		},
		{
			name: "canonical email with historical secrets", parentType: AccountTypeWeb,
			stored: map[string]any{"email": email, "session": map[string]any{"password": " ", "totp_secret": seed}},
			hints:  [2]bool{true, true}, wantPassword: " ", wantSeed: seed, borrowed: true,
		},
		{
			name: "conflicting nested email still permits a canonical password", parentType: AccountTypeWeb,
			stored: map[string]any{"email": email, "password": password, "session": map[string]any{"email": "other@example.test", "password": "nested-password", "totp_secret": seed}},
			hints:  [2]bool{true, false}, wantPassword: password, borrowed: true,
		},
		{
			name: "conflicting nested email blocks both nested secrets", parentType: AccountTypeWeb,
			stored: map[string]any{"email": email, "session": map[string]any{"email": "other@example.test", "password": password, "totp_secret": seed}},
			prompt: manualPass, wantPassword: manualPass,
		},
		{
			name: "explicit empty secrets block legacy fallback", parentType: AccountTypeWeb,
			stored: map[string]any{"email": email, "password": "", "totp_secret": "", "session": map[string]any{"email": email, "password": password, "totp_secret": seed}},
			prompt: manualPass, wantPassword: manualPass,
		},
		{
			name: "explicit empty email blocks legacy fallback", parentType: AccountTypeWeb,
			stored: map[string]any{"email": "", "session": map[string]any{"email": email, "password": password, "totp_secret": seed}},
			prompt: manualPass, wantPassword: manualPass,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := siwcTestParent(siwcTestParentID, email)
			if tc.parentType != "" {
				parent.Type = tc.parentType
			}
			wantHints := tc.hints
			if tc.stored != nil {
				for key, value := range tc.stored {
					parent.Credentials[key] = value
				}
			} else {
				parent.Credentials["email"] = tc.parentEmail
				parent.Credentials["password"] = tc.parentPassword
				parent.Credentials["totp_secret"] = tc.parentSeed
				if normalizeOpenAILoginEmail(tc.parentEmail) == email {
					wantHints = [2]bool{tc.parentPassword != "", tc.parentSeed != ""}
				}
			}
			if tc.unknownWorkspace {
				delete(parent.Credentials, "chatgpt_account_id")
			}
			RecordOpenAIAuthorizedIdentity(parent.Credentials, email)
			hintEmail, hasPassword, hasTOTP := SIWCShadowParentLoginHints(parent)
			require.Equal(t, email, hintEmail)
			require.Equal(t, wantHints, [2]bool{hasPassword, hasTOTP})
			snapshot := cloneOpenAILoginToOAuthMap(parent.Credentials)
			repo := &siwcLoginAccountRepository{account: parent}
			wantMethod := tc.method
			if wantMethod == "" {
				wantMethod = OpenAILoginMethodPasswordTOTP
			}
			wantMode := tc.totpMode
			if wantMode == "" {
				wantMode = "auto"
			}
			wantWorkspace := "synthetic-workspace"
			if tc.unknownWorkspace {
				wantWorkspace = "other-workspace"
			}
			prompted, selectedWorkspace := false, false
			ctx := WithOpenAILoginFlowLogger(WithOpenAILoginOwner(context.Background(), 7), OpenAILoginFlowLoggerFunc(func(ctx context.Context, event OpenAILoginFlowLogEvent) {
				switch event.Phase {
				case "credentials_required":
					prompted = true
					require.NotEmpty(t, tc.prompt)
					require.Zero(t, event.AccountID)
					require.Equal(t, []string{"password"}, event.RequiredFields)
					require.NoError(t, SubmitOpenAILoginCredentials(ctx, OpenAILoginSubmitCredentialsInput{
						SessionID: event.SessionID, ChallengeID: event.ChallengeID, Password: &OpenAIAccountPasswordInput{Password: tc.prompt},
					}))
				case "workspace_required":
					selectedWorkspace = true
					if tc.unknownWorkspace {
						require.Len(t, event.Workspaces, 2)
					} else {
						require.Equal(t, []OpenAIWorkspaceOption{{ID: wantWorkspace, Email: email}}, event.Workspaces)
					}
					require.NoError(t, SubmitOpenAILoginWorkspace(ctx, event.SessionID, event.ChallengeID, wantWorkspace))
				}
			}))
			authorization := &siwcLoginAuthorizationMock{result: &Account{ID: 43}}
			client := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
				require.Equal(t, email, input.Email)
				require.Equal(t, wantMethod, input.LoginMethod)
				require.Equal(t, wantMode, input.TOTPMode)
				require.Equal(t, tc.wantPassword, input.Password.Password)
				require.Equal(t, tc.wantSeed, input.TOTPSecret)
				require.NotNil(t, input.ManualOTPProvider)
				require.NotNil(t, input.TOTPProvider)
				if tc.borrowed {
					workspace := input.WorkspaceSelector.(OpenAIWorkspaceSelectionValidator)
					require.NoError(t, workspace.ValidateOpenAIWorkspaceSelection(ctx, wantWorkspace))
					if !tc.unknownWorkspace {
						require.Equal(t, OpenAILoginManualRequiredReason, infraerrors.Reason(workspace.ValidateOpenAIWorkspaceSelection(ctx, "other-workspace")))
					}
					options := []OpenAIWorkspaceOption{{ID: "other-workspace"}, {ID: "synthetic-workspace", Email: email}}
					selected, err := input.WorkspaceSelector.WaitForOpenAIWorkspaceSelection(ctx, options)
					require.NoError(t, err)
					require.Equal(t, wantWorkspace, selected)
					options[0].Email, options[1].Email = "other@example.test", "other@example.test"
					_, err = input.WorkspaceSelector.WaitForOpenAIWorkspaceSelection(ctx, options)
					require.Equal(t, OpenAILoginManualRequiredReason, infraerrors.Reason(err))
				}
				return &OpenAILoginToOAuthAuthorizeResult{RedirectURL: openai.SIWCRedirectURI}, nil
			}}
			svc := &OpenAILoginToOAuthService{accountRepo: repo, authClient: client, siwcOAuth: authorization}
			account, err := svc.CreateOAuthFromEmailOTP(ctx, OpenAILoginCreateOAuthInput{
				OAuthFlow: "siwc", AdminID: 7, CreateShadow: &SIWCCreateShadowInput{ParentAccountID: parent.ID}, LoginMethod: wantMethod,
				Password: &OpenAIAccountPasswordInput{Password: tc.submittedPassword}, TOTPSecret: tc.submittedSeed, TOTPMode: tc.totpMode,
			})
			require.NoError(t, err)
			require.Same(t, authorization.result, account)
			require.Equal(t, tc.prompt != "", prompted)
			require.Equal(t, tc.borrowed, selectedWorkspace)
			require.Equal(t, email, authorization.generateInput.siwcLoginEmail)
			require.NotEmpty(t, authorization.generateInput.siwcLoginParentIdentity)
			patch := map[string]any{"email": email, "login_method": wantMethod}
			if tc.submittedPassword != "" {
				patch["password"] = tc.submittedPassword
			}
			if tc.prompt != "" {
				patch["password"] = tc.prompt
			}
			if tc.submittedSeed != "" {
				patch["totp_secret"] = tc.submittedSeed
			}
			require.Equal(t, patch, authorization.completion.LoginCredentials)
			require.Equal(t, []int64{parent.ID}, repo.reads)
			require.Equal(t, snapshot, parent.Credentials)
			require.Zero(t, repo.writes)
		})
	}
}

func TestOpenAILoginSIWCCreationRejectsUnboundIdentityBeforeBrowserLogin(t *testing.T) {
	for _, name := range []string{"form email", "interactive email", "restricted administrator", "wrong owner", "wrong parent type"} {
		t.Run(name, func(t *testing.T) {
			parent := siwcTestParent(siwcTestParentID, "synthetic@example.test")
			parent.Credentials["email"] = "synthetic@example.test"
			parent.Credentials["password"] = "synthetic-parent-password"
			parent.Credentials["totp_secret"] = "JBSWY3DPEHPK3PXP"
			ctx := context.Background()
			req := OpenAILoginCreateOAuthInput{OAuthFlow: "siwc", AdminID: 7, CreateShadow: &SIWCCreateShadowInput{ParentAccountID: parent.ID}, LoginMethod: OpenAILoginMethodPasswordTOTP}
			wantReason := "OPENAI_SIWC_IDENTITY_MISMATCH"
			switch name {
			case "form email":
				req.Email = "other@example.test"
			case "interactive email":
				delete(parent.Credentials, "password")
				ctx = WithOpenAILoginFlowLogger(ctx, OpenAILoginFlowLoggerFunc(func(ctx context.Context, event OpenAILoginFlowLogEvent) {
					require.Equal(t, "credentials_required", event.Phase)
					require.NoError(t, SubmitOpenAILoginCredentials(ctx, OpenAILoginSubmitCredentialsInput{
						SessionID: event.SessionID, ChallengeID: event.ChallengeID, Email: "other@example.test", Password: &OpenAIAccountPasswordInput{Password: "synthetic-submitted-password"},
					}))
				}))
			case "restricted administrator":
				ctx = adminaccess.WithPrincipal(ctx, &adminaccess.Principal{CreatorID: 7})
				wantReason = "OPENAI_SIWC_ADMIN_REQUIRED"
			case "wrong owner":
				ctx = WithOpenAILoginOwner(ctx, 8)
				wantReason = "OPENAI_SIWC_ADMIN_REQUIRED"
			case "wrong parent type":
				parent.Type = AccountTypeAPIKey
				wantReason = "SIWC_SHADOW_INVALID_PARENT"
			}
			repo := &siwcLoginAccountRepository{account: parent}
			client := &fakeOpenAILoginToOAuthClient{}
			authorization := &siwcLoginAuthorizationMock{}
			svc := &OpenAILoginToOAuthService{accountRepo: repo, authClient: client, siwcOAuth: authorization}
			account, err := svc.CreateOAuthFromEmailOTP(ctx, req)
			require.Equal(t, wantReason, infraerrors.Reason(err))
			require.Nil(t, account)
			require.Zero(t, client.calls)
			require.Zero(t, authorization.calls)
			require.Zero(t, authorization.generateInput)
			require.Zero(t, repo.writes)
			if wantReason == "OPENAI_SIWC_ADMIN_REQUIRED" {
				require.Empty(t, repo.reads)
			}
		})
	}
}

func TestOpenAILoginSIWCCreationRejectsParentWorkspaceChangeBeforeBrowserLogin(t *testing.T) {
	oauth, oauthRepo, _, _ := siwcTestService(t)
	parent := cloneOpenAILoginToOAuthAccount(oauthRepo.accounts[siwcTestParentID])
	parent.Credentials["email"] = "synthetic@example.invalid"
	parent.Credentials["password"] = "synthetic-parent-password"
	currentParent := oauthRepo.accounts[siwcTestParentID]
	currentParent.Credentials["chatgpt_account_id"] = "changed-workspace"
	RecordOpenAIAuthorizedIdentity(currentParent.Credentials, "synthetic@example.invalid")
	client := &fakeOpenAILoginToOAuthClient{}
	repo := &siwcLoginAccountRepository{account: parent}
	svc := &OpenAILoginToOAuthService{accountRepo: repo, authClient: client, oauthService: oauth}
	_, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{
		OAuthFlow: "siwc", AdminID: 7, LoginMethod: OpenAILoginMethodPasswordTOTP, CreateShadow: &SIWCCreateShadowInput{ParentAccountID: parent.ID},
	})
	require.ErrorIs(t, err, errSIWCParentChanged)
	require.Zero(t, client.calls)
	require.Zero(t, repo.writes)
}
