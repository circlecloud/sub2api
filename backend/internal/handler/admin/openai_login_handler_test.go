package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAILoginHandler_CreateImageSizeTiers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, route := range []string{"create", "create/stream", "create-oauth", "create-oauth/stream", "complete"} {
		t.Run(route, func(t *testing.T) {
			repo := &openAILoginImageSizeHandlerAccountRepo{}
			loginSvc := service.NewOpenAILoginService(repo, nil, nil, nil, nil, nil, &openAILoginImageSizeHandlerPasswordClient{})
			oauthSvc := service.NewOpenAIOAuthService(nil, &openAIWebOAuthHandlerClientStub{token: &openai.TokenResponse{AccessToken: "fixture-access", ExpiresIn: 3600}})
			defer oauthSvc.Stop()
			convertSvc := service.NewOpenAILoginToOAuthService(repo, nil, nil, nil, oauthSvc, &openAILoginImageSizeHandlerOAuthClient{}, nil, nil, nil)
			h := NewOpenAILoginHandler(loginSvc, convertSvc, nil)
			router := gin.New()
			router.POST("/create", h.Create)
			router.POST("/create/stream", h.CreateStream)
			router.POST("/create-oauth", h.CreateOAuth)
			router.POST("/create-oauth/stream", h.CreateOAuthStream)
			router.POST("/complete", h.Complete)

			for _, tier := range []string{"1K", "4K"} {
				payload := map[string]any{
					"client_id": openai.ChatGPTWebOAuthClientID, "email": "person@example.com", "login_method": service.OpenAILoginMethodPasswordTOTP,
					"password": map[string]any{"password": "fixture-password"}, "totp_secret": "JBSWY3DPEHPK3PXP",
					"extra": map[string]any{service.AccountExtraOpenAIImageSizeTiers: []string{tier}},
				}
				if route == "complete" {
					start, err := loginSvc.Start(context.Background(), service.OpenAILoginStartInput{
						ClientID: openai.ChatGPTWebOAuthClientID, Email: "person@example.com", LoginMethod: service.OpenAILoginMethodPasswordTOTP,
						Password: &service.OpenAIAccountPasswordInput{Password: "fixture-password"}, TOTPSecret: "JBSWY3DPEHPK3PXP",
					})
					require.NoError(t, err)
					payload["login_session_id"] = start.LoginSessionID
				}
				body, err := json.Marshal(payload)
				require.NoError(t, err)
				request := httptest.NewRequest(http.MethodPost, "/"+route, bytes.NewReader(body))
				request.Header.Set("Content-Type", "application/json")
				response := httptest.NewRecorder()
				router.ServeHTTP(response, request)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Equal(t, []string{tier}, repo.accounts[len(repo.accounts)-1].OpenAIImageSizeTiers(), response.Body.String())
			}
			require.Len(t, repo.accounts, 2)
			require.Equal(t, []string{"1K"}, repo.accounts[0].OpenAIImageSizeTiers())
			require.Equal(t, []string{"4K"}, repo.accounts[1].OpenAIImageSizeTiers())
		})
	}
}

type openAILoginImageSizeHandlerAccountRepo struct {
	service.AccountRepository
	accounts []*service.Account
}

func (r *openAILoginImageSizeHandlerAccountRepo) Create(_ context.Context, account *service.Account) error {
	account.ID = int64(len(r.accounts) + 1)
	r.accounts = append(r.accounts, account)
	return nil
}

type openAILoginImageSizeHandlerPasswordClient struct {
	service.OpenAILoginClient
}

func (c *openAILoginImageSizeHandlerPasswordClient) LoginWithPassword(context.Context, service.OpenAIPasswordLoginInput) (*service.OpenAILoginSessionCredential, error) {
	return &service.OpenAILoginSessionCredential{AccessToken: "fixture-access"}, nil
}

type openAILoginImageSizeHandlerOAuthClient struct{}

func (c *openAILoginImageSizeHandlerOAuthClient) AuthorizeOAuthFromLoginSession(_ context.Context, input service.OpenAILoginToOAuthAuthorizeInput) (*service.OpenAILoginToOAuthAuthorizeResult, error) {
	return &service.OpenAILoginToOAuthAuthorizeResult{Code: "fixture-code", State: input.State}, nil
}

func TestOpenAIWebOAuthExchangeCodeHandler_AppliesTokenAndDoesNotReturnRefreshToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newOpenAIWebOAuthHandlerAccountRepo(&service.Account{
		ID:       88,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeWeb,
		Credentials: map[string]any{
			"password":      "password-handler-secret",
			"session":       map[string]any{"cookie_header": "session-handler-secret"},
			"cookie_header": "cookie-header-handler-secret",
			"cookies":       []any{"cookies-handler-secret"},
		},
	})
	client := &openAIWebOAuthHandlerClientStub{token: &openai.TokenResponse{
		AccessToken:  "access-handler",
		RefreshToken: "refresh-handler",
		ExpiresIn:    3600,
	}}
	oauthSvc := service.NewOpenAIOAuthService(nil, client)
	defer oauthSvc.Stop()
	authURL, err := oauthSvc.GenerateAuthURLForContext(context.Background(), service.OpenAIAuthURLInput{
		AccountType: service.AccountTypeWeb,
		Mode:        "oauth",
		ClientID:    openai.ChatGPTWebOAuthClientID,
	})
	require.NoError(t, err)
	state := extractOpenAIWebOAuthHandlerState(t, authURL.AuthURL)
	applySvc := service.NewOpenAIWebOAuthAuthorizationService(repo, oauthSvc, &openAIWebOAuthHandlerTokenCacheStub{})
	h := NewOpenAILoginHandler(nil, nil, applySvc)
	r := gin.New()
	r.POST("/accounts/:id/oauth/exchange-code", h.ExchangeWebOAuthCode)

	w := httptest.NewRecorder()
	body := `{"session_id":"` + authURL.SessionID + `","code":"code-handler","state":"` + state + `","client_id":"` + openai.ChatGPTWebOAuthClientID + `"}`
	req := httptest.NewRequest(http.MethodPost, "/accounts/88/oauth/exchange-code", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	data, ok := resp.Data.(map[string]any)
	require.True(t, ok)
	require.Equal(t, service.AccountTypeWeb, data["type"])
	credentials, ok := data["credentials"].(map[string]any)
	require.True(t, ok)
	require.NotContains(t, credentials, "refresh_token")
	require.NotContains(t, credentials, "access_token")
	require.NotContains(t, credentials, "password")
	require.NotContains(t, credentials, "session")
	require.NotContains(t, credentials, "cookie_header")
	require.NotContains(t, credentials, "cookies")
	require.NotContains(t, w.Body.String(), "refresh-handler")
	require.NotContains(t, w.Body.String(), "access-handler")
	require.NotContains(t, w.Body.String(), "password-handler-secret")
	require.NotContains(t, w.Body.String(), "session-handler-secret")
	require.NotContains(t, w.Body.String(), "cookie-header-handler-secret")
	require.NotContains(t, w.Body.String(), "cookies-handler-secret")

	stored := repo.account
	require.Equal(t, service.AccountTypeWeb, stored.Type)
	require.Equal(t, "password-handler-secret", stored.GetCredential("password"))
	require.Equal(t, map[string]any{"cookie_header": "session-handler-secret", "refresh_token": "refresh-handler", "client_id": openai.ChatGPTWebOAuthClientID}, stored.Credentials["session"])
	require.Equal(t, "refresh-handler", service.OpenAIWebRefreshTokenFromAccount(stored))
	require.Equal(t, openai.ChatGPTWebOAuthClientID, client.lastClientID)
	require.Equal(t, openai.ChatGPTWebOAuthClientID, service.OpenAIWebClientIDFromAccount(stored))
}

func TestOpenAIWebOAuthExchangeCodeHandler_RejectsMissingRequiredFields(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{name: "missing session_id", body: `{"code":"c","state":"st"}`, want: "SessionID"},
		{name: "missing code", body: `{"session_id":"s","state":"st"}`, want: "Code"},
		{name: "missing state", body: `{"session_id":"s","code":"c"}`, want: "State"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			h := NewOpenAILoginHandler(nil, nil, service.NewOpenAIWebOAuthAuthorizationService(nil, nil, nil))
			r := gin.New()
			r.POST("/accounts/:id/oauth/exchange-code", h.ExchangeWebOAuthCode)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/accounts/88/oauth/exchange-code", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			require.Equal(t, http.StatusBadRequest, w.Code)
			var resp response.Response
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			require.Contains(t, resp.Message, "Invalid request")
			require.Contains(t, resp.Message, tc.want)
		})
	}
}

func TestOpenAIWebOAuthExchangeCodeHandler_RejectsInvalidAccountID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewOpenAILoginHandler(nil, nil, service.NewOpenAIWebOAuthAuthorizationService(nil, nil, nil))
	r := gin.New()
	r.POST("/accounts/:id/oauth/exchange-code", h.ExchangeWebOAuthCode)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/accounts/bad/oauth/exchange-code", bytes.NewBufferString(`{"session_id":"s","code":"c","state":"st"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
}

type openAIWebOAuthHandlerAccountRepo struct {
	service.AccountRepository
	account *service.Account
}

func newOpenAIWebOAuthHandlerAccountRepo(account *service.Account) *openAIWebOAuthHandlerAccountRepo {
	return &openAIWebOAuthHandlerAccountRepo{account: cloneOpenAIWebOAuthHandlerAccount(account)}
}

func (r *openAIWebOAuthHandlerAccountRepo) GetByID(ctx context.Context, id int64) (*service.Account, error) {
	if r.account == nil || r.account.ID != id {
		return nil, nil
	}
	return cloneOpenAIWebOAuthHandlerAccount(r.account), nil
}

func (r *openAIWebOAuthHandlerAccountRepo) ListAllWithFilters(context.Context, service.AccountListFilters) ([]service.Account, error) {
	return nil, nil
}

func (r *openAIWebOAuthHandlerAccountRepo) Update(ctx context.Context, account *service.Account) error {
	r.account = cloneOpenAIWebOAuthHandlerAccount(account)
	return nil
}

func (r *openAIWebOAuthHandlerAccountRepo) UpdateOpenAIOAuthCredentialsIfUnchanged(_ context.Context, id int64, expectedType string, expected map[string]any, proxyID *int64, credentials map[string]any) (bool, error) {
	if r.account == nil || r.account.ID != id || r.account.Type != expectedType ||
		!reflect.DeepEqual(r.account.ProxyID, proxyID) || !reflect.DeepEqual(r.account.Credentials, expected) {
		return false, nil
	}
	r.account.Credentials = credentials
	return true, nil
}

type openAIWebOAuthHandlerClientStub struct {
	token        *openai.TokenResponse
	lastClientID string
}

func (s *openAIWebOAuthHandlerClientStub) ExchangeCode(ctx context.Context, code, codeVerifier, redirectURI, proxyURL, clientID string) (*openai.TokenResponse, error) {
	s.lastClientID = clientID
	return s.token, nil
}

func (s *openAIWebOAuthHandlerClientStub) RefreshToken(ctx context.Context, refreshToken, proxyURL string) (*openai.TokenResponse, error) {
	return nil, nil
}

func (s *openAIWebOAuthHandlerClientStub) RefreshTokenWithClientID(ctx context.Context, refreshToken, proxyURL string, clientID string) (*openai.TokenResponse, error) {
	return nil, nil
}

type openAIWebOAuthHandlerTokenCacheStub struct{}

func (s *openAIWebOAuthHandlerTokenCacheStub) GetAccessToken(ctx context.Context, cacheKey string) (string, error) {
	return "", nil
}

func (s *openAIWebOAuthHandlerTokenCacheStub) SetAccessToken(ctx context.Context, cacheKey, accessToken string, ttl time.Duration) error {
	return nil
}

func (s *openAIWebOAuthHandlerTokenCacheStub) DeleteAccessToken(ctx context.Context, cacheKey string) error {
	return nil
}

func (s *openAIWebOAuthHandlerTokenCacheStub) AcquireRefreshLock(ctx context.Context, cacheKey string, ttl time.Duration) (bool, error) {
	return false, nil
}

func (s *openAIWebOAuthHandlerTokenCacheStub) ReleaseRefreshLock(ctx context.Context, cacheKey string) error {
	return nil
}

func extractOpenAIWebOAuthHandlerState(t *testing.T, rawURL string) string {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	require.NoError(t, err)
	return parsed.Query().Get("state")
}

func cloneOpenAIWebOAuthHandlerAccount(in *service.Account) *service.Account {
	if in == nil {
		return nil
	}
	out := *in
	if in.Credentials != nil {
		out.Credentials = make(map[string]any, len(in.Credentials))
		for k, v := range in.Credentials {
			out.Credentials[k] = v
		}
	}
	if in.Extra != nil {
		out.Extra = make(map[string]any, len(in.Extra))
		for k, v := range in.Extra {
			out.Extra[k] = v
		}
	}
	return &out
}
