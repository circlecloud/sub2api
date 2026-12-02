package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

type siwcLoginAccountRepository struct {
	AccountRepository
	account *Account
	writes  int
}

func (r *siwcLoginAccountRepository) GetByID(_ context.Context, id int64) (*Account, error) {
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
			original := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: false, Credentials: map[string]any{"oauth_flow": "siwc", "client_id": "synthetic-issued-client", "email": "synthetic@example.test", "password": "synthetic-old-password", "refresh_token": "synthetic-old-refresh"}}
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
			require.Zero(t, repo.writes)
			require.False(t, account.Schedulable)
		})
	}
}

func TestOpenAILoginSIWCFailuresPreserveLoginCredentials(t *testing.T) {
	for _, stage := range []string{"login", "completion", "missing_callback"} {
		t.Run(stage, func(t *testing.T) {
			original := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Schedulable: false, Credentials: map[string]any{"oauth_flow": "siwc", "email": "synthetic@example.test", "password": "synthetic-old-password", "totp_secret": "JBSWY3DPEHPK3PXP", "refresh_token": "synthetic-old-refresh"}}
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
				original := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": tc.storedFlow, "email": "synthetic@example.test"}}
				repo := &siwcLoginAccountRepository{account: original}
				authorization := &siwcLoginAuthorizationMock{result: original}
				client := &fakeOpenAILoginToOAuthClient{result: serviceOpenAILoginToOAuthAuthorizeResultShim{RedirectURL: "http://127.0.0.1:1455/auth/callback?code=synthetic-code&state=synthetic-state"}}
				svc := &OpenAILoginToOAuthService{accountRepo: repo, authClient: client, siwcOAuth: authorization}
				var account *Account
				var err error
				if entrypoint == "create" {
					account, err = svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{OAuthFlow: tc.flow, AccountID: 42})
				} else {
					account, err = svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{OAuthFlow: tc.flow, AccountID: 42})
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

func TestOpenAILoginSIWCRequiresBoundAccount(t *testing.T) {
	for _, flow := range []string{"siwc", "unsupported"} {
		svc := &OpenAILoginToOAuthService{accountRepo: &siwcLoginAccountRepository{}, authClient: &fakeOpenAILoginToOAuthClient{}, siwcOAuth: &siwcLoginAuthorizationMock{}}
		_, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{OAuthFlow: flow})
		require.Error(t, err)
	}
	var input OpenAILoginCreateOAuthInput
	require.NoError(t, json.Unmarshal([]byte(`{"oauth_flow":"siwc","account_id":42,"admin_id":999}`), &input))
	require.Equal(t, int64(42), input.AccountID)
	require.Zero(t, input.AdminID, "administrator identity must come from the authenticated handler")
}
