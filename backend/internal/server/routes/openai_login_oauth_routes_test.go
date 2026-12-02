package routes

import (
	"bytes"
	"encoding/json"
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
