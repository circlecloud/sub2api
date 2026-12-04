package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

type siwcTestAccountRepo struct {
	AccountRepository
	mu       sync.Mutex
	accounts map[int64]*Account
	readErr  error
	saves    int
}

func (r *siwcTestAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.readErr != nil {
		return nil, r.readErr
	}
	a := r.accounts[id]
	if a == nil {
		return nil, ErrAccountNotFound
	}
	copy := *a
	copy.Credentials = shallowCopyMap(a.Credentials)
	return &copy, nil
}

func (r *siwcTestAccountRepo) GetByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.readErr != nil {
		return nil, r.readErr
	}
	accounts := make([]*Account, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if _, exists := seen[id]; id <= 0 || exists {
			continue
		}
		seen[id] = struct{}{}
		if account := r.accounts[id]; account != nil {
			copy := *account
			copy.Credentials = shallowCopyMap(account.Credentials)
			accounts = append(accounts, &copy)
		}
	}
	return accounts, nil
}

func (r *siwcTestAccountRepo) ListByPlatform(context.Context, string) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.readErr != nil {
		return nil, r.readErr
	}
	var accounts []Account
	for _, a := range r.accounts {
		copy := *a
		copy.Credentials = shallowCopyMap(a.Credentials)
		accounts = append(accounts, copy)
	}
	return accounts, nil
}
func (r *siwcTestAccountRepo) UpdateOpenAISIWCCredentialsIfUnchanged(_ context.Context, id int64, expected map[string]any, proxyID *int64, credentials map[string]any) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.accounts[id]
	if a == nil || !sameSIWCCredentials(expected, a.Credentials) || (a.ProxyID == nil) != (proxyID == nil) || (a.ProxyID != nil && *a.ProxyID != *proxyID) {
		return false, nil
	}
	for otherID, other := range r.accounts {
		if otherID != id && credentials["client_id"] != "" && credentials["client_id"] == other.Credentials["client_id"] {
			return false, errors.New("client_id already registered")
		}
	}
	a.Credentials = shallowCopyMap(credentials)
	r.saves++
	return true, nil
}

func (r *siwcTestAccountRepo) ListAllWithFilters(ctx context.Context, _ AccountListFilters) ([]Account, error) {
	return r.ListByPlatform(ctx, PlatformOpenAI)
}

func (r *siwcTestAccountRepo) HasOtherOpenAIClientID(ctx context.Context, id int64, clientID string) (bool, error) {
	accounts, err := r.ListByPlatform(ctx, PlatformOpenAI)
	if err != nil {
		return false, err
	}
	for _, account := range accounts {
		if account.ID != id && account.GetCredential("client_id") == clientID {
			return true, nil
		}
	}
	return false, nil
}

type siwcTestSettings struct {
	SettingRepository
	mu    sync.Mutex
	value string
}

func (s *siwcTestSettings) GetOrCreateValue(_ context.Context, _, initial string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value == "" {
		s.value = initial
	}
	return s.value, nil
}

type siwcTestTokenCache struct {
	GeminiTokenCache
	mu      sync.Mutex
	owners  map[string]string
	lockErr error
	deletes int
	tokens  map[string]string
}

func (c *siwcTestTokenCache) AcquireOwnedRefreshLock(_ context.Context, key, owner string, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lockErr != nil {
		return false, c.lockErr
	}
	if c.owners == nil {
		c.owners = map[string]string{}
	}
	if c.owners[key] != "" {
		return false, nil
	}
	c.owners[key] = owner
	return true, nil
}
func (c *siwcTestTokenCache) ReleaseOwnedRefreshLock(_ context.Context, key, owner string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.owners[key] == owner {
		delete(c.owners, key)
	}
	return nil
}
func (c *siwcTestTokenCache) GetAccessToken(_ context.Context, key string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tokens[key], nil
}
func (c *siwcTestTokenCache) SetAccessToken(_ context.Context, key, token string, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tokens == nil {
		c.tokens = make(map[string]string)
	}
	c.tokens[key] = token
	return nil
}
func (c *siwcTestTokenCache) DeleteAccessToken(_ context.Context, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deletes++
	delete(c.tokens, key)
	return nil
}

type siwcTestOAuthClient struct {
	token                                    *openai.TokenResponse
	identity                                 *openai.SIWCIdentity
	exchangeErr, refreshErr, verifyErr       error
	exchangeCalls, refreshCalls              atomic.Int32
	refreshFn                                func(string, string) (*openai.TokenResponse, error)
	nonce, clientID                          string
	exchangeProxy, refreshProxy, verifyProxy string
	revokes                                  int
}

func (c *siwcTestOAuthClient) Exchange(_ context.Context, _, _, _, clientID, proxyURL string) (*openai.TokenResponse, error) {
	c.exchangeCalls.Add(1)
	c.clientID = clientID
	c.exchangeProxy = proxyURL
	if c.exchangeErr != nil {
		return nil, c.exchangeErr
	}
	copy := *c.token
	return &copy, nil
}
func (c *siwcTestOAuthClient) Refresh(_ context.Context, refresh, clientID, proxyURL string) (*openai.TokenResponse, error) {
	c.refreshCalls.Add(1)
	c.refreshProxy = proxyURL
	if c.refreshFn != nil {
		return c.refreshFn(refresh, clientID)
	}
	if c.refreshErr != nil {
		return nil, c.refreshErr
	}
	copy := *c.token
	return &copy, nil
}
func (c *siwcTestOAuthClient) VerifyIDToken(_ context.Context, _, clientID, nonce, proxyURL string) (*openai.SIWCIdentity, error) {
	c.verifyProxy = proxyURL
	c.nonce = nonce
	c.clientID = clientID
	if c.verifyErr != nil {
		return nil, c.verifyErr
	}
	return c.identity, nil
}
func (c *siwcTestOAuthClient) Revoke(context.Context, string, string, string) error {
	c.revokes++
	return nil
}

const siwcTestParentID int64 = 1000

func siwcTestParent(id int64, email string) *Account {
	parent := &Account{ID: id, Name: "Synthetic parent", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive,
		Credentials: map[string]any{"access_token": "synthetic-parent-access", "chatgpt_account_id": "synthetic-workspace"}}
	RecordOpenAIAuthorizedIdentity(parent.Credentials, email)
	return parent
}

func bindSIWCTestShadow(t testing.TB, child, parent *Account) {
	t.Helper()
	identity, err := SIWCShadowParentIdentity(parent)
	require.NoError(t, err)
	child.ParentAccountID = &parent.ID
	child.UpstreamProtocol = UpstreamProtocolSIWC
	child.QuotaDimension = QuotaDimensionGlobal
	child.Credentials[SIWCShadowParentIdentityCredentialKey] = identity
}

func siwcTestService(t *testing.T) (*OpenAIOAuthService, *siwcTestAccountRepo, *siwcTestOAuthClient, *siwcTestTokenCache) {
	t.Helper()
	account := &Account{ID: 10, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Credentials: map[string]any{
		"oauth_flow": openai.SIWCFlow, "client_id": "app_synthetic_registered",
		"ext_agent_host_id": "urn:uuid:00000000-0000-4000-8000-000000000001", "siwc_authorization_status": "revoked",
		"verified_issuer": openai.SIWCIssuer, "verified_subject": "synthetic-subject",
	}}
	parent := siwcTestParent(siwcTestParentID, "synthetic@example.invalid")
	bindSIWCTestShadow(t, account, parent)
	repo := &siwcTestAccountRepo{accounts: map[int64]*Account{account.ID: account, parent.ID: parent}}
	cache := &siwcTestTokenCache{}
	api := NewOAuthRefreshAPI(repo, cache)
	s := NewOpenAIOAuthService(nil, nil)
	s.SetSIWCDependencies(repo, &siwcTestSettings{}, cache, api)
	client := &siwcTestOAuthClient{token: &openai.TokenResponse{AccessToken: "synthetic-access", RefreshToken: "synthetic-refresh", IDToken: "synthetic-id", ExpiresIn: 3600, TokenType: "Bearer", Scope: openai.SIWCScopes}, identity: &openai.SIWCIdentity{RegisteredClaims: jwt.RegisteredClaims{Issuer: openai.SIWCIssuer, Subject: "synthetic-subject"}, Email: "synthetic@example.invalid", EmailVerified: true}}
	s.siwcClient = client
	t.Cleanup(s.Stop)
	return s, repo, client, cache
}
func siwcTestStart(t *testing.T, s *OpenAIOAuthService, accountID int64) (*OpenAIAuthURLResult, *OpenAIExchangeCodeInput) {
	t.Helper()
	return siwcTestStartWithProxy(t, s, accountID, nil)
}

func siwcTestStartWithProxy(t *testing.T, s *OpenAIOAuthService, accountID int64, proxyID *int64) (*OpenAIAuthURLResult, *OpenAIExchangeCodeInput) {
	t.Helper()
	result, err := s.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{OAuthFlow: "siwc", AccountID: accountID, AdminID: 20, ProxyID: proxyID})
	require.NoError(t, err)
	parsed, err := url.Parse(result.AuthURL)
	require.NoError(t, err)
	callback := openai.SIWCRedirectURI + "?" + url.Values{"code": {"synthetic-code"}, "state": {parsed.Query().Get("state")}, "client_id": {"app_synthetic_registered"}}.Encode()
	return result, &OpenAIExchangeCodeInput{OAuthFlow: "siwc", AccountID: accountID, AdminID: 20, SessionID: result.SessionID, CallbackURL: callback, CandidateClientIDs: []string{"app_synthetic_registered"}}
}
func siwcTestProxyID(id int64) *int64 { return &id }

type siwcAuthorizationProxyRepo struct {
	ProxyRepository
	proxies map[int64]*Proxy
	err     error
	reads   int
}

func (r *siwcAuthorizationProxyRepo) GetByID(_ context.Context, id int64) (*Proxy, error) {
	r.reads++
	return r.proxies[id], r.err
}

func TestSIWCAuthorizationProxySelectionAndSessionRoute(t *testing.T) {
	for _, tc := range []struct {
		name            string
		bound, selected *int64
		want            string
	}{
		{"inherit", siwcTestProxyID(int64(1)), nil, "http://bound-proxy.invalid:8080"},
		{"selected", siwcTestProxyID(int64(1)), siwcTestProxyID(int64(2)), "http://synthetic-user:synthetic-password@selected-proxy.invalid:8080"},
		{"direct", siwcTestProxyID(int64(1)), siwcTestProxyID(int64(3)), ""},
		{"bound shadowsocks", siwcTestProxyID(int64(4)), nil, "ss://aes-128-gcm:synthetic-password@shadowsocks.invalid:8388"},
		{"bound socks5", siwcTestProxyID(int64(5)), nil, "socks5h://socks.invalid:1080"},
		{"unbound", nil, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, repo, client, _ := siwcTestService(t)
			repo.accounts[10].ProxyID = tc.bound
			proxies := &siwcAuthorizationProxyRepo{proxies: map[int64]*Proxy{
				1: {ID: 1, Protocol: ProxyProtocolHTTP, Host: "bound-proxy.invalid", Port: 8080},
				2: {ID: 2, Protocol: ProxyProtocolHTTP, Host: "selected-proxy.invalid", Port: 8080, Username: "synthetic-user", Password: "synthetic-password"},
				3: {ID: 3, Protocol: ProxyProtocolDirect},
				4: {ID: 4, Protocol: ProxyProtocolSS, Host: "shadowsocks.invalid", Port: 8388, Username: "aes-128-gcm", Password: "synthetic-password"},
				5: {ID: 5, Protocol: ProxyProtocolSOCKS5, Host: "socks.invalid", Port: 1080},
			}}
			s.proxyRepo = proxies
			generated, input := siwcTestStartWithProxy(t, s, 10, tc.selected)
			session, ok := s.sessionStore.Get(generated.SessionID)
			require.True(t, ok)
			require.Equal(t, tc.want, session.ProxyURL)
			require.Equal(t, tc.bound, session.AccountProxyID)
			require.Equal(t, session.ProxyURL, generated.ProxyURL)
			body, err := json.Marshal(generated)
			require.NoError(t, err)
			require.NotContains(t, string(body), "proxy_url")
			require.NotContains(t, string(body), "synthetic-password")
			proxies.proxies[2].Host = "changed-proxy.invalid"
			input.ProxyID = siwcTestProxyID(int64(999))
			account, err := s.CompleteSIWCAuthorization(context.Background(), input)
			require.NoError(t, err)
			require.Equal(t, tc.want, client.exchangeProxy)
			require.Equal(t, tc.want, client.verifyProxy)
			require.Equal(t, tc.bound, account.ProxyID)
			require.Equal(t, tc.bound, repo.accounts[10].ProxyID)
			wantReads := 1
			if tc.bound == nil && tc.selected == nil {
				wantReads = 0
			}
			require.Equal(t, wantReads, proxies.reads, "code exchange must reuse the session route")
		})
	}
}

func TestSIWCAuthorizationRejectsChangedBoundProxy(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after *int64
	}{
		{"bind", nil, siwcTestProxyID(int64(1))},
		{"clear", siwcTestProxyID(int64(1)), nil},
		{"replace", siwcTestProxyID(int64(1)), siwcTestProxyID(int64(3))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, repo, client, _ := siwcTestService(t)
			repo.accounts[10].ProxyID = tc.before
			s.proxyRepo = &siwcAuthorizationProxyRepo{proxies: map[int64]*Proxy{2: {ID: 2, Protocol: ProxyProtocolDirect}}}
			_, input := siwcTestStartWithProxy(t, s, 10, siwcTestProxyID(int64(2)))
			repo.accounts[10].ProxyID = tc.after
			_, err := s.CompleteSIWCAuthorization(context.Background(), input)
			require.Equal(t, "OPENAI_SIWC_ACCOUNT_CHANGED", infraerrors.Reason(err))
			require.Zero(t, client.exchangeCalls.Load())
			require.Zero(t, repo.saves)
		})
	}
}

func TestSIWCAuthorizationProxyFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		id      int64
		proxy   *Proxy
		repoErr error
		noRepo  bool
	}{
		{name: "zero", id: 0},
		{name: "negative", id: -1},
		{name: "missing", id: 99},
		{name: "storage unavailable", id: 99, noRepo: true},
		{name: "database error", id: 99, repoErr: errors.New("synthetic-private-database-error")},
		{name: "unsupported protocol", id: 99, proxy: &Proxy{ID: 99, Protocol: "ftp", Host: "synthetic.invalid", Port: 8080}},
		{name: "unsupported shadowsocks method", id: 99, proxy: &Proxy{ID: 99, Protocol: ProxyProtocolSS, Host: "synthetic.invalid", Port: 8080, Username: "2022-blake3-aes-128-gcm", Password: "synthetic-password"}},
		{name: "invalid URL", id: 99, proxy: &Proxy{ID: 99, Protocol: ProxyProtocolHTTP, Host: "", Port: 8080}},
		{name: "pool unavailable", id: 99, proxy: &Proxy{ID: 99, Protocol: ProxyProtocolPool}},
	} {
		for _, flow := range []string{"manual", "refresh import"} {
			t.Run(tc.name+"/"+flow, func(t *testing.T) {
				s, repo, client, _ := siwcTestService(t)
				if !tc.noRepo {
					s.proxyRepo = &siwcAuthorizationProxyRepo{proxies: map[int64]*Proxy{tc.id: tc.proxy}, err: tc.repoErr}
				}
				var err error
				if flow == "manual" {
					_, err = s.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{OAuthFlow: "siwc", AccountID: 10, AdminID: 20, ProxyID: &tc.id})
				} else {
					_, err = s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AccountID: 10, AdminID: 20, RefreshToken: "synthetic-import", ClientID: "app_synthetic_registered", ProxyID: &tc.id})
				}
				require.Error(t, err)
				require.NotContains(t, err.Error(), "synthetic-private-database-error")
				require.Zero(t, client.exchangeCalls.Load())
				require.Zero(t, client.refreshCalls.Load())
				require.Zero(t, repo.saves)
			})
		}
	}
}

func TestSIWCAuthorizationResolvesShadowsocksPoolMember(t *testing.T) {
	for _, flow := range []string{"manual", "refresh import"} {
		t.Run(flow, func(t *testing.T) {
			s, repo, client, _ := siwcTestService(t)
			repo.accounts[10].ProxyID = siwcTestProxyID(8)
			s.proxyRepo = &siwcAuthorizationProxyRepo{proxies: map[int64]*Proxy{8: {ID: 8, Protocol: ProxyProtocolPool}}}
			proxyURL := "ss://aes-128-gcm:synthetic-password@shadowsocks.invalid:8388"
			s.proxyResolver = NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{{ID: 81, ProxyID: 8, Scheme: ProxyProtocolSS, NormalizedURL: proxyURL, Enabled: true, Status: StatusActive, Weight: 1}}})
			t.Cleanup(s.proxyResolver.Stop)
			if flow == "manual" {
				generated, input := siwcTestStart(t, s, 10)
				session, ok := s.sessionStore.Get(generated.SessionID)
				require.True(t, ok)
				require.Equal(t, proxyURL, session.ProxyURL)
				_, err := s.CompleteSIWCAuthorization(context.Background(), input)
				require.NoError(t, err)
				require.Equal(t, proxyURL, client.exchangeProxy)
			} else {
				_, err := s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AccountID: 10, AdminID: 20, RefreshToken: "synthetic-import", ClientID: "app_synthetic_registered"})
				require.NoError(t, err)
				require.Equal(t, proxyURL, client.refreshProxy)
			}
			require.Equal(t, proxyURL, client.verifyProxy)
		})
	}
}

func TestSIWCAuthorizationRejectsInvalidPoolMember(t *testing.T) {
	for _, tc := range []struct{ name, scheme, proxyURL string }{
		{"direct member", ProxyProtocolDirect, "direct://"},
		{"direct URL", ProxyProtocolHTTP, "direct://"},
		{"direct scheme", ProxyProtocolDirect, "http://synthetic.invalid:8080"},
		{"mismatched scheme", ProxyProtocolSOCKS5, "http://synthetic.invalid:8080"},
		{"missing scheme", "", "http://synthetic.invalid:8080"},
		{"unsupported scheme", "ftp", "ftp://synthetic.invalid:8080"},
		{"empty URL", ProxyProtocolHTTP, ""},
		{"missing host", ProxyProtocolHTTP, "http://:8080"},
		{"unsupported shadowsocks method", ProxyProtocolSS, "ss://2022-blake3-aes-128-gcm:synthetic-password@shadowsocks.invalid:8388"},
	} {
		for _, flow := range []string{"manual", "refresh import"} {
			t.Run(tc.name+"/"+flow, func(t *testing.T) {
				s, repo, client, _ := siwcTestService(t)
				s.proxyRepo = &siwcAuthorizationProxyRepo{proxies: map[int64]*Proxy{8: {ID: 8, Protocol: ProxyProtocolPool}}}
				s.proxyResolver = NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{{ID: 81, ProxyID: 8, Scheme: tc.scheme, NormalizedURL: tc.proxyURL, Enabled: true, Status: StatusActive, Weight: 1}}})
				t.Cleanup(s.proxyResolver.Stop)
				var err error
				if flow == "manual" {
					_, err = s.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{OAuthFlow: "siwc", AccountID: 10, AdminID: 20, ProxyID: siwcTestProxyID(8)})
				} else {
					_, err = s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AccountID: 10, AdminID: 20, RefreshToken: "synthetic-import", ClientID: "app_synthetic_registered", ProxyID: siwcTestProxyID(8)})
				}
				require.Equal(t, "OPENAI_SIWC_INVALID_PROXY", infraerrors.Reason(err))
				require.Zero(t, client.exchangeCalls.Load())
				require.Zero(t, client.refreshCalls.Load())
				require.Zero(t, repo.saves)
			})
		}
	}
}

func TestSIWCAuthorizationResolverFailureStaysClosed(t *testing.T) {
	for _, flow := range []string{"manual", "refresh import"} {
		t.Run(flow, func(t *testing.T) {
			s, repo, client, _ := siwcTestService(t)
			repo.accounts[10].ProxyID = siwcTestProxyID(8)
			s.proxyRepo = &siwcAuthorizationProxyRepo{proxies: map[int64]*Proxy{8: {ID: 8, Protocol: ProxyProtocolPool}}}
			s.proxyResolver = NewProxyResolver(&proxyResolverMemberRepoStub{err: errors.New("synthetic-private-resolver-error")})
			t.Cleanup(s.proxyResolver.Stop)
			var err error
			if flow == "manual" {
				_, err = s.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{OAuthFlow: "siwc", AccountID: 10, AdminID: 20})
			} else {
				_, err = s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AccountID: 10, AdminID: 20, RefreshToken: "synthetic-import", ClientID: "app_synthetic_registered"})
			}
			require.Equal(t, "OPENAI_SIWC_INVALID_PROXY", infraerrors.Reason(err))
			require.NotContains(t, err.Error(), "synthetic-private-resolver-error")
			require.Zero(t, client.exchangeCalls.Load())
			require.Zero(t, client.refreshCalls.Load())
			require.Zero(t, repo.saves)
		})
	}
}

func TestSIWCRefreshImportUsesAuthorizationProxy(t *testing.T) {
	for _, selected := range []*int64{nil, siwcTestProxyID(int64(2)), siwcTestProxyID(int64(3))} {
		name := "inherit"
		want := "http://bound-proxy.invalid:8080"
		if selected != nil {
			name = fmt.Sprint(*selected)
			want = "http://selected-proxy.invalid:8080"
			if *selected == 3 {
				want = ""
			}
		}
		t.Run(name, func(t *testing.T) {
			s, repo, client, _ := siwcTestService(t)
			repo.accounts[10].ProxyID = siwcTestProxyID(int64(1))
			s.proxyRepo = &siwcAuthorizationProxyRepo{proxies: map[int64]*Proxy{
				1: {ID: 1, Protocol: ProxyProtocolHTTP, Host: "bound-proxy.invalid", Port: 8080},
				2: {ID: 2, Protocol: ProxyProtocolHTTP, Host: "selected-proxy.invalid", Port: 8080},
				3: {ID: 3, Protocol: ProxyProtocolDirect},
			}}
			client.refreshFn = func(refreshToken, clientID string) (*openai.TokenResponse, error) {
				require.Equal(t, "synthetic-import", refreshToken)
				require.Equal(t, "app_synthetic_registered", clientID)
				return client.token, nil
			}
			account, err := s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AccountID: 10, AdminID: 20, RefreshToken: "synthetic-import", ProxyID: selected})
			require.NoError(t, err)
			require.EqualValues(t, 10, account.ID)
			require.Equal(t, "app_synthetic_registered", account.GetCredential("client_id"))
			require.Equal(t, "authorized", account.GetCredential("siwc_authorization_status"))
			require.Equal(t, want, client.refreshProxy)
			require.Equal(t, want, client.verifyProxy)
			require.Equal(t, siwcTestProxyID(int64(1)), account.ProxyID)
			require.Equal(t, siwcTestProxyID(int64(1)), repo.accounts[10].ProxyID)
		})
	}
}

func TestSIWCAuthorizationCatalogUsesTemporaryProxy(t *testing.T) {
	for _, flow := range []string{"manual", "refresh import"} {
		for _, selected := range []int64{2, 3} {
			t.Run(fmt.Sprint(flow, "/", selected), func(t *testing.T) {
				s, repo, _, _ := siwcTestService(t)
				bound := &Proxy{ID: 1, Protocol: ProxyProtocolHTTP, Host: "bound-proxy.invalid", Port: 8080}
				repo.accounts[10].ProxyID, repo.accounts[10].Proxy = siwcTestProxyID(1), bound
				s.proxyRepo = &siwcAuthorizationProxyRepo{proxies: map[int64]*Proxy{
					1: bound,
					2: {ID: 2, Protocol: ProxyProtocolHTTP, Host: "selected-proxy.invalid", Port: 8080},
					3: {ID: 3, Protocol: ProxyProtocolDirect},
				}}
				var routes []string
				catalogRepo := &siwcModelRepo{siwcTestAccountRepo: repo}
				gateway := &OpenAIGatewayService{accountRepo: catalogRepo, openAITokenProvider: NewOpenAITokenProvider(catalogRepo, nil, nil), httpUpstream: &siwcModelHTTP{do: func(_ *http.Request, proxyURL string, _ int64, _ int) (*http.Response, error) {
					routes = append(routes, proxyURL)
					return siwcModelsResponse(`{"models":[{"slug":"synthetic-model","visibility":"list"}]}`), nil
				}}}
				s.siwcRefreshAPI.SetSIWCModelCatalogRefresher(gateway.RefreshSIWCModelCatalogAfterCredentialUpdate)
				var account *Account
				var err error
				if flow == "manual" {
					_, input := siwcTestStartWithProxy(t, s, 10, &selected)
					account, err = s.CompleteSIWCAuthorization(context.Background(), input)
				} else {
					account, err = s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AccountID: 10, RefreshToken: "synthetic-import", ClientID: "app_synthetic_registered", ProxyID: &selected})
				}
				require.NoError(t, err)
				want := "http://selected-proxy.invalid:8080"
				if selected == 3 {
					want = ""
				}
				require.Equal(t, []string{want}, routes, "authorization discovery must reuse the selected route, including direct")
				require.Equal(t, siwcTestProxyID(1), account.ProxyID)
				require.NoError(t, gateway.RefreshSIWCModelCatalogAfterCredentialUpdate(context.Background(), account))
				_, err = gateway.FetchSIWCModelCatalog(context.Background(), account, true)
				require.NoError(t, err)
				require.Equal(t, []string{want, bound.URL(), bound.URL()}, routes, "subsequent background and inference discovery use the bound proxy")
			})
		}
	}
}

func TestSIWCCompleteBindsAccountAndConsumesCallback(t *testing.T) {
	s, repo, client, cache := siwcTestService(t)
	result, input := siwcTestStart(t, s, 10)
	input.LoginCredentials = map[string]any{"email": "synthetic@example.invalid", "password": "synthetic-password", "login_method": "password_totp", "totp_secret": "synthetic-totp"}
	account, err := s.CompleteSIWCAuthorization(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, int64(10), account.ID)
	require.False(t, account.Schedulable)
	require.Equal(t, "app_synthetic_registered", account.GetCredential("client_id"))
	require.Equal(t, "authorized", account.GetCredential("siwc_authorization_status"))
	require.Equal(t, "synthetic-subject", account.GetCredential("verified_subject"))
	require.Equal(t, "synthetic-password", account.GetCredential("password"))
	require.Equal(t, "synthetic@example.invalid", account.GetCredential("authorized_email"))
	require.Equal(t, 1, repo.saves)
	require.Equal(t, 1, cache.deletes)
	parsed, _ := url.Parse(result.AuthURL)
	require.Equal(t, "app_synthetic_registered", parsed.Query().Get("client_id"))
	require.Equal(t, parsed.Query().Get("client_id"), client.clientID)
	require.Equal(t, parsed.Query().Get("nonce"), client.nonce)
	_, err = s.CompleteSIWCAuthorization(context.Background(), input)
	require.Error(t, err)
	require.Equal(t, int32(1), client.exchangeCalls.Load())
}
func TestSIWCFailedExchangePreservesRegistrationAndOldTokens(t *testing.T) {
	s, repo, client, cache := siwcTestService(t)
	_, initial := siwcTestStart(t, s, 10)
	before, err := s.CompleteSIWCAuthorization(context.Background(), initial)
	require.NoError(t, err)

	_, input := siwcTestStart(t, s, 10)
	client.exchangeErr = errors.New("synthetic expired authorization code")
	_, err = s.CompleteSIWCAuthorization(context.Background(), input)
	require.Error(t, err)
	stored, err := repo.GetByID(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, before.Credentials, stored.Credentials)
	require.Equal(t, 1, repo.saves)
	require.Equal(t, 1, cache.deletes)
	result, second := siwcTestStart(t, s, 10)
	parsed, _ := url.Parse(result.AuthURL)
	require.Equal(t, "app_synthetic_registered", parsed.Query().Get("client_id"))
	require.Empty(t, parsed.Query().Get("agent_name_hint"))
	second.CallbackURL = openai.SIWCRedirectURI + "?" + url.Values{"code": {"synthetic-new-code"}, "state": {parsed.Query().Get("state")}}.Encode()
	client.exchangeErr = nil
	_, err = s.CompleteSIWCAuthorization(context.Background(), second)
	require.NoError(t, err)
	before, err = repo.GetByID(context.Background(), 10)
	require.NoError(t, err)
	_, third := siwcTestStart(t, s, 10)
	client.identity.Subject = "other-subject"
	_, err = s.CompleteSIWCAuthorization(context.Background(), third)
	require.ErrorContains(t, err, "identity")
	after, _ := repo.GetByID(context.Background(), 10)
	require.Equal(t, before.Credentials, after.Credentials)
}
func TestSIWCCallbackCrossBindingAndMetadata(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*OpenAIExchangeCodeInput)
	}{
		{"administrator", func(in *OpenAIExchangeCodeInput) { in.AdminID = 21 }},
		{"account", func(in *OpenAIExchangeCodeInput) { in.AccountID = 11 }},
		{"metadata", func(in *OpenAIExchangeCodeInput) { in.CandidateClientIDs = []string{"app_other"} }},
		{"different issued ID", func(in *OpenAIExchangeCodeInput) {
			u, _ := url.Parse(in.CallbackURL)
			q := u.Query()
			q.Set("client_id", "app_different_registration")
			u.RawQuery = q.Encode()
			in.CallbackURL = u.String()
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, repo, client, _ := siwcTestService(t)
			_, input := siwcTestStart(t, s, 10)
			tc.mutate(input)
			_, err := s.CompleteSIWCAuthorization(context.Background(), input)
			require.Error(t, err)
			require.Zero(t, client.exchangeCalls.Load())
			require.Zero(t, repo.saves)
		})
	}
}
func TestSIWCExistingAccountRequiresBoundRegistration(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		value     any
	}{
		{"missing client ID", "client_id", nil},
		{"non-string client ID", "client_id", json.Number("123")},
		{"dynamic placeholder", "client_id", openai.SIWCDynamicClientID},
		{"shared OAuth client", "client_id", openai.ClientID},
		{"missing identity issuer", "verified_issuer", nil},
		{"wrong identity issuer", "verified_issuer", "https://other.invalid"},
		{"blank identity subject", "verified_subject", " "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, repo, client, cache := siwcTestService(t)
			repo.accounts[10].Credentials[tc.key] = tc.value
			repo.accounts[10].Credentials["refresh_token"] = "synthetic-stored-refresh"
			ctx := context.Background()
			const suppliedClientID = "app_synthetic_other"

			_, err := s.GenerateAuthURLForContext(ctx, OpenAIAuthURLInput{OAuthFlow: openai.SIWCFlow, AccountID: 10, AdminID: 20, ClientID: suppliedClientID})
			requireSIWCCallbackReason(t, err, "REGISTRATION_INVALID")
			_, err = s.ImportSIWCRefreshToken(ctx, OpenAISIWCRefreshInput{AccountID: 10, AdminID: 20, RefreshToken: "synthetic-import", ClientID: suppliedClientID})
			requireSIWCCallbackReason(t, err, "REGISTRATION_INVALID")
			_, err = s.RefreshSIWCAccount(ctx, 10)
			requireSIWCCallbackReason(t, err, "REGISTRATION_INVALID")
			_, err = s.RevokeSIWCAccount(ctx, 10)
			requireSIWCCallbackReason(t, err, "REGISTRATION_INVALID")
			require.Zero(t, repo.saves)
			require.Zero(t, cache.deletes)
			require.Zero(t, client.exchangeCalls.Load())
			require.Zero(t, client.refreshCalls.Load())
			require.Zero(t, client.revokes)
		})
	}
}

func TestSIWCLegacyFlowCannotUseBoundSIWCAccount(t *testing.T) {
	s, _, client, _ := siwcTestService(t)
	_, err := s.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{AccountID: 10, AdminID: 20})
	require.Error(t, err)
	_, err = s.ExchangeCode(context.Background(), &OpenAIExchangeCodeInput{AccountID: 10, Code: "synthetic-code", State: "synthetic-state"})
	require.Error(t, err)
	require.Error(t, s.ValidateLegacyOAuthContext(context.Background(), "codex", 10, ""))
	require.Error(t, s.ValidateLegacyOAuthContext(context.Background(), "", 0, "app_synthetic_registered"))
	require.Zero(t, client.exchangeCalls.Load())
}
func TestSIWCLegacyBoundAccountRejectsUnknownStoredFlow(t *testing.T) {
	for _, flow := range []string{"ſiwc", "sİwc", "unknown_flow"} {
		t.Run(flow, func(t *testing.T) {
			s, repo, client, _ := siwcTestService(t)
			repo.accounts[10].Credentials["oauth_flow"] = flow
			require.Error(t, s.ValidateLegacyOAuthContext(context.Background(), "", 10, ""))
			_, err := s.GenerateAuthURLForContext(context.Background(), OpenAIAuthURLInput{AccountID: 10, AdminID: 20})
			require.Error(t, err)
			_, err = s.RefreshAccountToken(context.Background(), repo.accounts[10])
			require.Error(t, err)
			_, err = NewOpenAITokenRefresher(s, repo).Refresh(context.Background(), repo.accounts[10])
			require.Error(t, err)
			require.Zero(t, client.refreshCalls.Load())
			require.Zero(t, client.exchangeCalls.Load())
		})
	}
}

func TestSIWCActualScopesAndIdentityRequiredForImport(t *testing.T) {
	t.Run("unverified refresh cannot succeed", func(t *testing.T) {
		s, repo, client, _ := siwcTestService(t)
		client.token.IDToken = ""
		_, err := s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AccountID: 10, AdminID: 20, RefreshToken: "synthetic-import", ClientID: "app_synthetic_registered"})
		require.ErrorContains(t, err, "verifiable identity")
		account, _ := repo.GetByID(context.Background(), 10)
		require.Empty(t, account.GetCredential("access_token"))
		require.Equal(t, "app_synthetic_registered", account.GetCredential("client_id"))
		require.Zero(t, repo.saves)
	})
	t.Run("different refresh token cannot reuse stored identity", func(t *testing.T) {
		s, repo, client, _ := siwcTestService(t)
		_, input := siwcTestStart(t, s, 10)
		_, err := s.CompleteSIWCAuthorization(context.Background(), input)
		require.NoError(t, err)
		before, _ := repo.GetByID(context.Background(), 10)
		client.token.IDToken = ""
		_, err = s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AccountID: 10, AdminID: 20, RefreshToken: "synthetic-different-refresh", ClientID: "app_synthetic_registered"})
		require.ErrorContains(t, err, "verifiable identity")
		after, _ := repo.GetByID(context.Background(), 10)
		require.Equal(t, before.Credentials, after.Credentials)
	})
	t.Run("missing token scopes cannot succeed", func(t *testing.T) {
		s, repo, client, _ := siwcTestService(t)
		client.token.Scope = ""
		_, err := s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AccountID: 10, AdminID: 20, RefreshToken: "synthetic-import", ClientID: "app_synthetic_registered"})
		require.ErrorContains(t, err, "scopes")
		account, _ := repo.GetByID(context.Background(), 10)
		require.Empty(t, account.GetCredential("access_token"))
	})
	t.Run("insufficient scope preserves verified login", func(t *testing.T) {
		s, repo, client, _ := siwcTestService(t)
		before, err := repo.GetByID(context.Background(), 10)
		require.NoError(t, err)
		client.token.Scope = "openid email"
		_, input := siwcTestStart(t, s, 10)
		account, err := s.CompleteSIWCAuthorization(context.Background(), input)
		requireSIWCCallbackReason(t, err, "SCOPE_INSUFFICIENT")
		require.Nil(t, account)
		account, err = repo.GetByID(context.Background(), 10)
		require.NoError(t, err)
		require.Equal(t, before.Credentials, account.Credentials)

		client.token.Scope = openai.SIWCScopes
		result, recovery := siwcTestStart(t, s, account.ID)
		require.Equal(t, account.GetCredential("client_id"), result.ClientID)
		recovered, err := s.CompleteSIWCAuthorization(context.Background(), recovery)
		require.NoError(t, err)
		require.Equal(t, account.ID, recovered.ID)
		require.Equal(t, account.GetCredential("client_id"), recovered.GetCredential("client_id"))
		require.NoError(t, ValidateOpenAISiwcInferenceAccount(recovered))
	})
	t.Run("two accounts cannot share registration", func(t *testing.T) {
		s, repo, client, _ := siwcTestService(t)
		repo.accounts[11] = &Account{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": "siwc", "client_id": "app_synthetic_registered"}}
		_, err := s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AccountID: 10, AdminID: 20, RefreshToken: "synthetic-import", ClientID: "app_synthetic_registered"})
		require.Error(t, err)
		require.Zero(t, client.refreshCalls.Load())
	})
}
func TestSIWCRefreshSerializesAndRereadsRotatingTokens(t *testing.T) {
	s, repo, client, _ := siwcTestService(t)
	_, input := siwcTestStart(t, s, 10)
	account, err := s.CompleteSIWCAuthorization(context.Background(), input)
	require.NoError(t, err)
	used := []string{}
	var mu sync.Mutex
	client.refreshFn = func(refresh, clientID string) (*openai.TokenResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		require.Equal(t, "app_synthetic_registered", clientID)
		used = append(used, refresh)
		n := len(used)
		return &openai.TokenResponse{AccessToken: fmt.Sprintf("synthetic-access-%d", n), RefreshToken: fmt.Sprintf("synthetic-refresh-%d", n), ExpiresIn: 3600, TokenType: "Bearer"}, nil
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := s.RefreshSIWCAccount(context.Background(), account.ID); errs <- err }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.Equal(t, []string{"synthetic-refresh", "synthetic-refresh-1"}, used)
	durable, _ := repo.GetByID(context.Background(), 10)
	require.Equal(t, "synthetic-refresh-2", durable.GetCredential("refresh_token"))
	require.Equal(t, openai.SIWCScopes, durable.GetCredential("scope"))
}
func TestSIWCBackgroundRefreshIncludesNonSchedulableAuthorizedAccount(t *testing.T) {
	s, repo, client, _ := siwcTestService(t)
	_, input := siwcTestStart(t, s, 10)
	_, err := s.CompleteSIWCAuthorization(context.Background(), input)
	require.NoError(t, err)
	repo.accounts[10].Credentials["expires_at"] = time.Now().Add(-time.Minute).Format(time.RFC3339)
	account, _ := repo.GetByID(context.Background(), 10)
	require.False(t, account.Schedulable)
	refresher := NewOpenAITokenRefresher(s, repo)
	require.True(t, refresher.CanRefresh(account))
	require.True(t, refresher.NeedsRefresh(account, time.Minute))
	withoutRefreshToken := *account
	withoutRefreshToken.ID = 11
	withoutRefreshToken.Credentials = shallowCopyMap(account.Credentials)
	withoutRefreshToken.Credentials["client_id"] = "app_synthetic_other_registration"
	withoutRefreshToken.Credentials["verified_subject"] = "synthetic-other-subject"
	delete(withoutRefreshToken.Credentials, "refresh_token")
	repo.accounts[withoutRefreshToken.ID] = &withoutRefreshToken
	require.False(t, refresher.CanRefresh(&withoutRefreshToken))
	require.False(t, refresher.NeedsRefresh(&withoutRefreshToken, time.Minute))
	client.token.RefreshToken = "synthetic-background-refresh"
	background := &TokenRefreshService{accountRepo: repo, refreshAPI: s.siwcRefreshAPI, refreshPolicy: DefaultBackgroundRefreshPolicy()}
	state := &tokenRefreshProviderState{service: background, registration: tokenRefreshRegistration{platform: PlatformOpenAI, refresher: refresher, executor: refresher}}
	stats := background.processCandidatePage(context.Background(), []Account{*account, withoutRefreshToken}, map[string]*tokenRefreshProviderState{PlatformOpenAI: state}, time.Minute)
	require.Equal(t, 1, stats.needsRefresh)
	require.Equal(t, 1, stats.refreshed)
	require.Zero(t, stats.failed)
	require.Equal(t, int32(1), client.refreshCalls.Load())
	current, _ := repo.GetByID(context.Background(), 10)
	require.Equal(t, "synthetic-background-refresh", current.GetCredential("refresh_token"))
	require.False(t, current.Schedulable)
	require.False(t, refresher.NeedsRefresh(current, time.Minute))
	repo.accounts[10].Credentials["expires_at"] = time.Now().Add(-time.Minute).Format(time.RFC3339)
	current, _ = repo.GetByID(context.Background(), 10)
	client.refreshErr = &openai.SIWCOAuthError{Status: 400, Code: "invalid_grant"}
	stats = background.processCandidatePage(context.Background(), []Account{*current}, map[string]*tokenRefreshProviderState{PlatformOpenAI: state}, time.Minute)
	require.Equal(t, 1, stats.failed)
	current, _ = repo.GetByID(context.Background(), 10)
	require.Equal(t, StatusActive, current.Status)
	require.Equal(t, "reauthorization_required", current.GetCredential("siwc_authorization_status"))
	require.Empty(t, current.GetCredential("refresh_token"))
	require.False(t, current.Schedulable)
}

func TestSIWCRotationPreservesConcurrentConfigurationAndRejectsCredentialChanges(t *testing.T) {
	for _, change := range []string{"configuration", "rotation", "revocation", "proxy"} {
		t.Run(change, func(t *testing.T) {
			s, repo, client, _ := siwcTestService(t)
			_, input := siwcTestStart(t, s, 10)
			_, err := s.CompleteSIWCAuthorization(context.Background(), input)
			require.NoError(t, err)
			client.refreshFn = func(refresh, clientID string) (*openai.TokenResponse, error) {
				repo.mu.Lock()
				defer repo.mu.Unlock()
				switch change {
				case "configuration":
					repo.accounts[10].Credentials["model_mapping"] = map[string]any{"synthetic-model": "synthetic-target"}
				case "rotation":
					repo.accounts[10].Credentials["refresh_token"] = "synthetic-newer-refresh"
				case "revocation":
					repo.accounts[10].Credentials = siwcCredentialsAfterRevocation(repo.accounts[10], "revoked")
				case "proxy":
					proxyID := int64(99)
					repo.accounts[10].ProxyID = &proxyID
				}
				return &openai.TokenResponse{AccessToken: "synthetic-attempt-access", RefreshToken: "synthetic-attempt-refresh", ExpiresIn: 3600, TokenType: "Bearer"}, nil
			}
			_, err = s.RefreshSIWCAccount(context.Background(), 10)
			current, _ := repo.GetByID(context.Background(), 10)
			if change == "configuration" {
				require.NoError(t, err)
				require.Equal(t, "synthetic-attempt-refresh", current.GetCredential("refresh_token"))
				require.Equal(t, map[string]any{"synthetic-model": "synthetic-target"}, current.Credentials["model_mapping"])
			} else {
				require.Error(t, err)
				require.NotEqual(t, "synthetic-attempt-refresh", current.GetCredential("refresh_token"))
				if change == "revocation" {
					require.Empty(t, current.GetCredential("refresh_token"))
					require.Equal(t, "revoked", current.GetCredential("siwc_authorization_status"))
				} else if change == "rotation" {
					require.Equal(t, "synthetic-newer-refresh", current.GetCredential("refresh_token"))
				} else {
					require.Equal(t, "synthetic-refresh", current.GetCredential("refresh_token"))
					require.Equal(t, int64(99), *current.ProxyID)
				}
			}
			require.Equal(t, int32(1), client.refreshCalls.Load())
		})
	}
}

func TestSIWCRefreshFailsClosedAndTerminalErrorRequiresAuthorization(t *testing.T) {
	s, repo, client, cache := siwcTestService(t)
	_, input := siwcTestStart(t, s, 10)
	_, err := s.CompleteSIWCAuthorization(context.Background(), input)
	require.NoError(t, err)
	before, _ := repo.GetByID(context.Background(), 10)
	cache.lockErr = errors.New("synthetic redis failure")
	_, err = s.RefreshSIWCAccount(context.Background(), 10)
	require.ErrorContains(t, err, "lock")
	require.Zero(t, client.refreshCalls.Load())
	cache.lockErr = nil
	repo.readErr = errors.New("synthetic DB failure")
	_, err = s.RefreshSIWCAccount(context.Background(), 10)
	require.Error(t, err)
	require.Zero(t, client.refreshCalls.Load())
	repo.readErr = nil
	client.refreshErr = errors.New("synthetic temporary network failure")
	_, err = s.RefreshSIWCAccount(context.Background(), 10)
	require.Error(t, err)
	after, _ := repo.GetByID(context.Background(), 10)
	require.Equal(t, before.Credentials, after.Credentials)
	client.refreshErr = &openai.SIWCOAuthError{Status: 400, Code: "refresh_token_reused"}
	_, err = s.RefreshSIWCAccount(context.Background(), 10)
	require.Error(t, err)
	after, _ = repo.GetByID(context.Background(), 10)
	require.Equal(t, "reauthorization_required", after.GetCredential("siwc_authorization_status"))
	require.Empty(t, after.GetCredential("refresh_token"))
	require.Equal(t, "app_synthetic_registered", after.GetCredential("client_id"))
	require.Equal(t, "synthetic-subject", after.GetCredential("verified_subject"))

	client.refreshErr = nil
	recovered, err := s.ImportSIWCRefreshToken(context.Background(), OpenAISIWCRefreshInput{AccountID: after.ID, AdminID: 20, RefreshToken: "synthetic-new-refresh"})
	require.NoError(t, err)
	require.Equal(t, after.ID, recovered.ID)
	require.Equal(t, after.GetCredential("client_id"), recovered.GetCredential("client_id"))
	require.NoError(t, ValidateOpenAISiwcInferenceAccount(recovered))
}
func TestSIWCRevokePreservesAccountRegistration(t *testing.T) {
	s, _, client, _ := siwcTestService(t)
	_, input := siwcTestStart(t, s, 10)
	_, err := s.CompleteSIWCAuthorization(context.Background(), input)
	require.NoError(t, err)
	account, err := s.RevokeSIWCAccount(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, client.revokes)
	require.Empty(t, account.GetCredential("access_token"))
	require.Empty(t, account.GetCredential("refresh_token"))
	require.Equal(t, "revoked", account.GetCredential("siwc_authorization_status"))
	require.Equal(t, "app_synthetic_registered", account.GetCredential("client_id"))
	require.NotEmpty(t, account.GetCredential("ext_agent_host_id"))
}
func TestSIWCProviderRejectsRevokedAccount(t *testing.T) {
	_, repo, client, cache := siwcTestService(t)
	provider := NewOpenAITokenProvider(repo, cache, nil)
	account, err := repo.GetByID(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, "revoked", account.GetCredential("siwc_authorization_status"))
	token, err := provider.GetAccessToken(context.Background(), account)
	require.Equal(t, "OPENAI_SIWC_REVOKED", infraerrors.Reason(err))
	require.Empty(t, token)
	authoritative, err := provider.loadAuthoritativeTokenAccount(context.Background(), 10)
	require.ErrorIs(t, err, ErrOpenAISiwcInferenceUnavailable)
	require.Nil(t, authoritative)
	require.Empty(t, cache.tokens)
	require.Empty(t, cache.owners)
	require.Zero(t, cache.deletes)
	require.Zero(t, client.exchangeCalls.Load())
	require.Zero(t, client.refreshCalls.Load())
}
