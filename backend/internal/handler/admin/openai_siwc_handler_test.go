package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

type siwcHandlerRepo struct {
	service.AccountRepository
	mu      sync.Mutex
	account *service.Account
}

func (r *siwcHandlerRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id != r.account.ID {
		return nil, service.ErrAccountNotFound
	}
	copy := *r.account
	copy.Credentials = map[string]any{}
	for k, v := range r.account.Credentials {
		copy.Credentials[k] = v
	}
	return &copy, nil
}
func (r *siwcHandlerRepo) ListByPlatform(context.Context, string) ([]service.Account, error) {
	a, err := r.GetByID(context.Background(), 10)
	if err != nil {
		return nil, err
	}
	return []service.Account{*a}, nil
}
func (r *siwcHandlerRepo) UpdateOpenAISIWCCredentialsIfUnchanged(_ context.Context, id int64, expected map[string]any, _ *int64, credentials map[string]any) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id != r.account.ID || !reflect.DeepEqual(expected, r.account.Credentials) {
		return false, nil
	}
	r.account.Credentials = credentials
	r.account.Schedulable = false
	return true, nil
}

func (r *siwcHandlerRepo) ListAllWithFilters(ctx context.Context, _ service.AccountListFilters) ([]service.Account, error) {
	return r.ListByPlatform(ctx, service.PlatformOpenAI)
}

func (r *siwcHandlerRepo) HasOtherOpenAIClientID(ctx context.Context, id int64, clientID string) (bool, error) {
	accounts, err := r.ListByPlatform(ctx, service.PlatformOpenAI)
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

type siwcHandlerSettings struct{ service.SettingRepository }

func (siwcHandlerSettings) GetOrCreateValue(context.Context, string, string) (string, error) {
	return "urn:uuid:00000000-0000-4000-8000-000000000001", nil
}

type siwcHandlerCache struct {
	service.GeminiTokenCache
	owner string
}

func (c *siwcHandlerCache) AcquireOwnedRefreshLock(_ context.Context, _, owner string, _ time.Duration) (bool, error) {
	c.owner = owner
	return true, nil
}
func (c *siwcHandlerCache) ReleaseOwnedRefreshLock(context.Context, string, string) error {
	c.owner = ""
	return nil
}
func (*siwcHandlerCache) DeleteAccessToken(context.Context, string) error { return nil }

type siwcHandlerClient struct {
	refreshes                                int
	exchangeProxy, refreshProxy, verifyProxy string
	refreshIDToken                           bool
}

func (c *siwcHandlerClient) Exchange(_ context.Context, _, _, _, _, proxyURL string) (*openai.TokenResponse, error) {
	c.exchangeProxy = proxyURL
	return &openai.TokenResponse{AccessToken: "synthetic-private-access", RefreshToken: "synthetic-private-refresh", IDToken: "synthetic-private-id", Scope: openai.SIWCScopes, TokenType: "Bearer", ExpiresIn: 3600}, nil
}
func (c *siwcHandlerClient) Refresh(_ context.Context, _, _, proxyURL string) (*openai.TokenResponse, error) {
	c.refreshes++
	c.refreshProxy = proxyURL
	token := &openai.TokenResponse{AccessToken: "synthetic-rotated-access", RefreshToken: "synthetic-rotated-refresh", Scope: openai.SIWCScopes, TokenType: "Bearer", ExpiresIn: 3600}
	if c.refreshIDToken {
		token.IDToken = "synthetic-private-id"
	}
	return token, nil
}
func (c *siwcHandlerClient) VerifyIDToken(_ context.Context, _, _, _, proxyURL string) (*openai.SIWCIdentity, error) {
	c.verifyProxy = proxyURL
	return &openai.SIWCIdentity{RegisteredClaims: jwt.RegisteredClaims{Issuer: openai.SIWCIssuer, Subject: "synthetic-subject"}, Email: "synthetic@example.invalid"}, nil
}
func (*siwcHandlerClient) Revoke(context.Context, string, string, string) error { return nil }
func siwcHandlerFixture(t *testing.T, proxies ...service.ProxyRepository) (*gin.Engine, *service.OpenAIOAuthService, *siwcHandlerRepo, *siwcHandlerClient) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo := &siwcHandlerRepo{account: &service.Account{ID: 10, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Credentials: map[string]any{"oauth_flow": "siwc"}}}
	cache := &siwcHandlerCache{}
	var proxyRepo service.ProxyRepository
	if len(proxies) > 0 {
		proxyRepo = proxies[0]
	}
	oauth := service.NewOpenAIOAuthService(proxyRepo, &openaiOAuthClientHandlerStub{})
	t.Cleanup(oauth.Stop)
	oauth.SetSIWCDependencies(repo, siwcHandlerSettings{}, cache, service.NewOAuthRefreshAPI(repo, cache))
	client := &siwcHandlerClient{}
	oauth.SetSIWCClient(client)
	h := NewOpenAIOAuthHandler(oauth, nil, nil)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 20})
		c.Next()
	})
	router.POST("/generate", h.GenerateAuthURL)
	router.POST("/exchange", h.ExchangeCode)
	router.POST("/refresh-token", h.RefreshToken)
	router.POST("/accounts/:id/revoke", h.RevokeAccount)
	return router, oauth, repo, client
}
func siwcHandlerPost(t *testing.T, router *gin.Engine, path string, value any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(value)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	return response
}

type siwcHandlerProxyRepo struct {
	service.ProxyRepository
	proxies map[int64]*service.Proxy
}

func (r *siwcHandlerProxyRepo) GetByID(_ context.Context, id int64) (*service.Proxy, error) {
	return r.proxies[id], nil
}

func TestSIWCHTTPAuthorizationProxySelection(t *testing.T) {
	for _, flow := range []string{"manual", "refresh import"} {
		for _, tc := range []struct {
			name     string
			selected any
			include  bool
			want     string
		}{
			{"omitted", nil, false, "http://bound-proxy.invalid:8080"},
			{"null", nil, true, "http://bound-proxy.invalid:8080"},
			{"selected", int64(2), true, "http://synthetic-user:synthetic-password@selected-proxy.invalid:8080"},
			{"direct", int64(3), true, ""},
		} {
			t.Run(flow+"/"+tc.name, func(t *testing.T) {
				proxies := &siwcHandlerProxyRepo{proxies: map[int64]*service.Proxy{
					1: {ID: 1, Protocol: service.ProxyProtocolHTTP, Host: "bound-proxy.invalid", Port: 8080},
					2: {ID: 2, Protocol: service.ProxyProtocolHTTP, Host: "selected-proxy.invalid", Port: 8080, Username: "synthetic-user", Password: "synthetic-password"},
					3: {ID: 3, Protocol: service.ProxyProtocolDirect},
				}}
				router, _, repo, client := siwcHandlerFixture(t, proxies)
				boundID := int64(1)
				repo.account.ProxyID = &boundID
				request := map[string]any{"oauth_flow": "siwc", "account_id": 10}
				if tc.include {
					request["proxy_id"] = tc.selected
				}
				if flow == "manual" {
					generated := siwcHandlerPost(t, router, "/generate", request)
					require.Equal(t, http.StatusOK, generated.Code, generated.Body.String())
					require.NotContains(t, generated.Body.String(), "synthetic-password")
					require.NotContains(t, generated.Body.String(), "proxy_url")
					var body struct {
						Data service.OpenAIAuthURLResult `json:"data"`
					}
					require.NoError(t, json.Unmarshal(generated.Body.Bytes(), &body))
					u, err := url.Parse(body.Data.AuthURL)
					require.NoError(t, err)
					callback := openai.SIWCRedirectURI + "?" + url.Values{"code": {"synthetic-code"}, "state": {u.Query().Get("state")}, "client_id": {"app_synthetic_registered"}}.Encode()
					completed := siwcHandlerPost(t, router, "/exchange", map[string]any{"oauth_flow": "siwc", "account_id": 10, "session_id": body.Data.SessionID, "callback_url": callback, "proxy_id": 999})
					require.Equal(t, http.StatusOK, completed.Code, completed.Body.String())
					require.Equal(t, tc.want, client.exchangeProxy)
				} else {
					request["refresh_token"], request["client_id"] = "synthetic-private-refresh", "app_synthetic_registered"
					client.refreshIDToken = true
					imported := siwcHandlerPost(t, router, "/refresh-token", request)
					require.Equal(t, http.StatusOK, imported.Code, imported.Body.String())
					require.NotContains(t, imported.Body.String(), "synthetic-private-refresh")
					require.NotContains(t, imported.Body.String(), "synthetic-password")
					require.Equal(t, tc.want, client.refreshProxy)
				}
				require.Equal(t, tc.want, client.verifyProxy)
				require.Equal(t, boundID, *repo.account.ProxyID)
			})
		}
	}
}

func TestSIWCHTTPCompleteReturnsRedactedBoundAccount(t *testing.T) {
	router, _, _, _ := siwcHandlerFixture(t)
	generated := siwcHandlerPost(t, router, "/generate", map[string]any{"oauth_flow": "siwc", "account_id": 10, "admin_id": 999})
	require.Equal(t, http.StatusOK, generated.Code, generated.Body.String())
	var body struct {
		Data service.OpenAIAuthURLResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(generated.Body.Bytes(), &body))
	u, err := url.Parse(body.Data.AuthURL)
	require.NoError(t, err)
	callback := openai.SIWCRedirectURI + "?" + url.Values{"code": {"synthetic-code"}, "state": {u.Query().Get("state")}, "client_id": {"app_synthetic_registered"}}.Encode()
	complete := siwcHandlerPost(t, router, "/exchange", map[string]any{"oauth_flow": "siwc", "account_id": 10, "session_id": body.Data.SessionID, "callback_url": callback, "admin_id": 999})
	require.Equal(t, http.StatusOK, complete.Code, complete.Body.String())
	require.Contains(t, complete.Body.String(), `"id":10`)
	require.Contains(t, complete.Body.String(), `"siwc_authorization_status":"authorized"`)
	require.Contains(t, complete.Body.String(), `"client_id":"app_synthetic_registered"`)
	for _, secret := range []string{"synthetic-private-access", "synthetic-private-refresh", "synthetic-private-id", "synthetic-code", body.Data.SessionID} {
		require.NotContains(t, complete.Body.String(), secret)
	}
	replay := siwcHandlerPost(t, router, "/exchange", map[string]any{"oauth_flow": "siwc", "account_id": 10, "session_id": body.Data.SessionID, "callback_url": callback})
	require.Equal(t, http.StatusBadRequest, replay.Code)
}
func TestSIWCHTTPOmittedFlowCannotFallBackToCodex(t *testing.T) {
	router, _, _, _ := siwcHandlerFixture(t)
	for _, test := range []struct {
		path string
		body map[string]any
	}{
		{"/generate", map[string]any{"account_id": 10}},
		{"/exchange", map[string]any{"account_id": 10, "session_id": "synthetic", "code": "synthetic-code", "state": "synthetic-state"}},
		{"/refresh-token", map[string]any{"account_id": 10, "refresh_token": "synthetic-private-refresh", "client_id": "app_synthetic_registered"}},
	} {
		response := siwcHandlerPost(t, router, test.path, test.body)
		require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		require.NotContains(t, response.Body.String(), "synthetic-private-refresh")
	}
}
func TestSIWCGenericRefreshRejectsRestrictedAdminKey(t *testing.T) {
	_, oauth, repo, client := siwcHandlerFixture(t)
	handler := &AccountHandler{openaiOAuthService: oauth}
	ctx := adminaccess.WithPrincipal(context.Background(), &adminaccess.Principal{Policy: adminaccess.Policy{Rules: []adminaccess.Rule{{Permissions: []string{"accounts.refresh"}, AllGroups: true, IncludeUngrouped: true, AccountTypes: []string{service.AccountTypeOAuth}, Platforms: []string{service.PlatformOpenAI}}}}})
	_, _, err := handler.refreshSingleAccount(ctx, repo.account)
	require.Equal(t, http.StatusForbidden, infraerrors.Code(err))
	require.Zero(t, client.refreshes)
	handler.adminService = &siwcHandlerAdmin{account: repo.account}
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Request = c.Request.WithContext(ctx); c.Next() })
	router.POST("/accounts/:id/refresh", handler.Refresh)
	response := siwcHandlerPost(t, router, "/accounts/10/refresh", map[string]any{})
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	require.Zero(t, client.refreshes)
}

type siwcHandlerAdmin struct {
	service.AdminService
	account *service.Account
}

func (a *siwcHandlerAdmin) GetAccount(context.Context, int64) (*service.Account, error) {
	return a.account, nil
}
func (a *siwcHandlerAdmin) GetAccountsByIDs(context.Context, []int64) ([]*service.Account, error) {
	return []*service.Account{a.account}, nil
}

func TestSIWCGenericRefreshUsesUnifiedAccountPipeline(t *testing.T) {
	_, oauth, repo, client := siwcHandlerFixture(t)
	repo.account.Credentials = map[string]any{"oauth_flow": "siwc", "client_id": "app_synthetic_registered", "refresh_token": "synthetic-current", "verified_issuer": openai.SIWCIssuer, "verified_subject": "synthetic-subject", "scope": openai.SIWCScopes, "ext_agent_host_id": "urn:uuid:00000000-0000-4000-8000-000000000001", "siwc_authorization_status": "authorized"}
	require.NoError(t, service.ValidateOpenAISiwcInferenceAccount(repo.account))
	handler := &AccountHandler{openaiOAuthService: oauth}
	account, warning, err := handler.refreshSingleAccount(context.Background(), repo.account)
	require.NoError(t, err)
	require.Empty(t, warning)
	require.Equal(t, 1, client.refreshes)
	require.Equal(t, "synthetic-rotated-refresh", account.GetCredential("refresh_token"))
	require.False(t, account.Schedulable)
	handler.adminService = &siwcHandlerAdmin{account: account}
	router := gin.New()
	router.POST("/batch-refresh", handler.BatchRefresh)
	response := siwcHandlerPost(t, router, "/batch-refresh", map[string]any{"account_ids": []int64{10}})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), `"success":1`)
	require.Equal(t, 2, client.refreshes)
}
