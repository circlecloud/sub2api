package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRegisterOpenAILoginOAuthRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	adminGroup := r.Group("/api/v1/admin")
	openAIOAuthService := service.NewOpenAIOAuthService(nil, nil)
	defer openAIOAuthService.Stop()
	handlers := &handler.Handlers{Admin: &handler.AdminHandlers{
		OpenAIOAuth: admin.NewOpenAIOAuthHandler(openAIOAuthService, nil, nil),
		OpenAILogin: admin.NewOpenAILoginHandler(
			service.NewOpenAILoginService(nil, nil, nil, nil, nil, nil, nil),
			service.NewOpenAILoginToOAuthService(nil, nil, nil, nil, nil, nil, nil, nil, nil),
			nil,
		),
	}}

	registerOpenAIOAuthRoutes(adminGroup, handlers)

	routes := map[string]bool{}
	for _, route := range r.Routes() {
		routes[route.Method+" "+route.Path] = true
	}

	for _, route := range []string{
		http.MethodPost + " /api/v1/admin/openai/login/sessions/:id/submit-credentials",
		http.MethodPost + " /api/v1/admin/openai/login/sessions/:id/cancel",
		http.MethodPost + " /api/v1/admin/openai/web/sessions/:id/submit-credentials",
		http.MethodPost + " /api/v1/admin/openai/web/sessions/:id/cancel",
		http.MethodPost + " /api/v1/admin/openai/login/create",
		http.MethodPost + " /api/v1/admin/openai/login/create-oauth",
		http.MethodPost + " /api/v1/admin/openai/login/create-oauth/stream",
		http.MethodPost + " /api/v1/admin/openai/login/sessions/:id/select-workspace",
		http.MethodPost + " /api/v1/admin/openai/login/accounts/:id/oauth/exchange-code",
		http.MethodPost + " /api/v1/admin/openai/login/accounts/:id/reauthorize-oauth",
		http.MethodPost + " /api/v1/admin/openai/login/accounts/:id/reauthorize-oauth/stream",
		http.MethodPost + " /api/v1/admin/openai/web/create",
		http.MethodPost + " /api/v1/admin/openai/web/create-oauth",
		http.MethodPost + " /api/v1/admin/openai/web/create-oauth/stream",
		http.MethodPost + " /api/v1/admin/openai/web/sessions/:id/select-workspace",
		http.MethodPost + " /api/v1/admin/openai/web/accounts/:id/oauth/exchange-code",
		http.MethodPost + " /api/v1/admin/openai/web/accounts/:id/reauthorize-oauth",
		http.MethodPost + " /api/v1/admin/openai/web/accounts/:id/reauthorize-oauth/stream",
	} {
		require.True(t, routes[route], "missing route %s", route)
	}
}

type openAIWebReauthorizationExchange struct {
	service.OpenAIOAuthClient
	fail bool
}

func (e openAIWebReauthorizationExchange) ExchangeCode(context.Context, string, string, string, string, string) (*openai.TokenResponse, error) {
	if e.fail {
		return nil, errors.New("synthetic exchange failure")
	}
	return &openai.TokenResponse{AccessToken: "synthetic-excel-access", RefreshToken: "synthetic-excel-refresh", ExpiresIn: 3600}, nil
}

type openAIWebReauthorizationGrant struct{}

func (openAIWebReauthorizationGrant) AuthorizeOAuthFromLoginSession(_ context.Context, input service.OpenAILoginToOAuthAuthorizeInput) (*service.OpenAILoginToOAuthAuthorizeResult, error) {
	return &service.OpenAILoginToOAuthAuthorizeResult{Code: "synthetic-excel-grant", State: input.State}, nil
}

func TestOpenAILoginWebExcelReauthorizeStreamReturnsPersistedState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("exchange_failure_%t", fail), func(t *testing.T) {
			ctx := context.Background()
			accountRepo := newOpenAIWebRouteAccountRepo()
			account := &service.Account{
				Name: "synthetic Web account", Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb,
				Status: service.StatusError, ErrorMessage: "Token revoked (401): synthetic old credential",
				Credentials: map[string]any{"email": "synthetic@example.invalid", "client_id": openai.ExcelWebOAuthClientID,
					"access_token": "synthetic-old-token", "login_method": service.OpenAILoginMethodEmailOTP},
			}
			require.NoError(t, accountRepo.Create(ctx, account))
			oauth := service.NewOpenAIOAuthService(nil, openAIWebReauthorizationExchange{fail: fail})
			defer oauth.Stop()
			grant := service.NewOpenAILoginToOAuthService(accountRepo, nil, nil, nil, oauth, openAIWebReauthorizationGrant{}, nil, nil, nil)
			login := service.ProvideOpenAILoginService(accountRepo, nil, nil, nil, nil, nil, nil, nil, nil, grant)
			r := gin.New()
			registerOpenAIOAuthRoutes(r.Group("/api/v1/admin"), &handler.Handlers{Admin: &handler.AdminHandlers{
				OpenAIOAuth: admin.NewOpenAIOAuthHandler(oauth, nil, nil),
				OpenAILogin: admin.NewOpenAILoginHandler(login, grant, nil),
			}})
			path := fmt.Sprintf("/api/v1/admin/openai/login/accounts/%d/reauthorize/stream", account.ID)
			req := httptest.NewRequest(http.MethodPost, path, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
			stored, err := accountRepo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			if fail {
				require.Contains(t, w.Body.String(), "event: error")
				require.NotContains(t, w.Body.String(), "event: result")
				require.Equal(t, account.Status, stored.Status)
				require.Equal(t, account.ErrorMessage, stored.ErrorMessage)
				return
			}
			require.Contains(t, w.Body.String(), "event: result")
			require.Contains(t, w.Body.String(), `"status":"active"`)
			require.Contains(t, w.Body.String(), `"schedulable":true`)
			require.NotContains(t, w.Body.String(), "synthetic-excel-access")
			require.Equal(t, service.StatusActive, stored.Status)
			require.Empty(t, stored.ErrorMessage)
			require.Equal(t, "synthetic-excel-access", stored.GetCredential("access_token"))
		})
	}
}

func TestOpenAIWebAndLegacyLoginCreateRoutesCreateWebAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	accountRepo := newOpenAIWebRouteAccountRepo()
	loginClient := &openAIWebRouteLoginClient{}
	fetcher := &openAIWebRouteMailFetcher{}
	loginSvc := service.NewOpenAILoginService(
		accountRepo,
		nil,
		&openAIWebRouteMailProviderRepo{},
		newOpenAIWebRouteMailboxRepo(),
		nil,
		fetcher,
		loginClient,
	)
	openAIOAuthService := service.NewOpenAIOAuthService(nil, nil)
	defer openAIOAuthService.Stop()

	r := gin.New()
	adminGroup := r.Group("/api/v1/admin")
	handlers := &handler.Handlers{Admin: &handler.AdminHandlers{
		OpenAIOAuth: admin.NewOpenAIOAuthHandler(openAIOAuthService, nil, nil),
		OpenAILogin: admin.NewOpenAILoginHandler(
			loginSvc,
			service.NewOpenAILoginToOAuthService(nil, nil, nil, nil, nil, nil, nil, nil, nil),
			nil,
		),
	}}
	registerOpenAIOAuthRoutes(adminGroup, handlers)

	for _, tc := range []struct {
		name  string
		path  string
		email string
	}{
		{name: "canonical web", path: "/api/v1/admin/openai/web/create", email: "web@example.com"},
		{name: "legacy login", path: "/api/v1/admin/openai/login/create", email: "login@example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"email":"` + tc.email + `","mail_provider_id":1,"client_id":"` + openai.ChatGPTWebOAuthClientID + `","name":"` + tc.name + ` account"}`)
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			r.ServeHTTP(w, req)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var resp struct {
				Code int `json:"code"`
				Data struct {
					ID   int64  `json:"id"`
					Type string `json:"type"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			require.Equal(t, 0, resp.Code)
			require.NotZero(t, resp.Data.ID)
			require.Equal(t, service.AccountTypeWeb, resp.Data.Type)

			created := accountRepo.createdByID(resp.Data.ID)
			require.NotNil(t, created)
			require.Equal(t, service.AccountTypeWeb, created.Type)
		})
	}

	require.Equal(t, 2, loginClient.submitCalls)
	require.Equal(t, 2, fetcher.calls)
}
