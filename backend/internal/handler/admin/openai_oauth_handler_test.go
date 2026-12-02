package admin

import (

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

type tokenCacheInvalidatorRecorder struct {
	calls       int
	accounts    []*service.Account
	contextErrs []error
	err         error
}

type openaiOAuthClientHandlerStub struct {
	refreshCalls   int
	usedClientID   string
	exchangeCalls  int
	exchangeToken  *openai.TokenResponse
	lastExchangeID string
}

func (s *openaiOAuthClientHandlerStub) ExchangeCode(ctx context.Context, code, codeVerifier, redirectURI, proxyURL, clientID string) (*openai.TokenResponse, error) {
	s.exchangeCalls++
	s.lastExchangeID = clientID
	if s.exchangeToken != nil {
		return s.exchangeToken, nil
	}
	return nil, errors.New("not implemented")
}

func (s *openaiOAuthClientHandlerStub) RefreshToken(ctx context.Context, refreshToken, proxyURL string) (*openai.TokenResponse, error) {
	return nil, errors.New("not implemented")
}

func (s *openaiOAuthClientHandlerStub) RefreshTokenWithClientID(ctx context.Context, refreshToken, proxyURL string, clientID string) (*openai.TokenResponse, error) {
	s.refreshCalls++
	s.usedClientID = clientID
	return &openai.TokenResponse{AccessToken: "new-access", ExpiresIn: 3600}, nil
}

func TestOpenAIOAuthHandler_RefreshTokenRejectsChatGPTWebOAuthClient(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := &openaiOAuthClientHandlerStub{}
	svc := service.NewOpenAIOAuthService(nil, client)
	defer svc.Stop()
	h := NewOpenAIOAuthHandler(svc, &stubAdminService{}, nil)

	r := gin.New()
	r.POST("/admin/openai/refresh-token", h.RefreshToken)
	body := bytes.NewBufferString(`{"refresh_token":"chatgpt-refresh","client_id":"` + openai.ChatGPTWebOAuthClientID + `"}`)
	req := httptest.NewRequest(http.MethodPost, "/admin/openai/refresh-token", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, "OPENAI_OAUTH_REAUTH_REQUIRED", resp.Reason)
	require.Zero(t, client.refreshCalls, "chatgpt web oauth client must not use refresh-token renewal")
}

func TestOpenAIOAuthHandler_RefreshTokenAllowsPlatformWebOAuthClient(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := &openaiOAuthClientHandlerStub{}
	svc := service.NewOpenAIOAuthService(nil, client)
	defer svc.Stop()
	h := NewOpenAIOAuthHandler(svc, &stubAdminService{}, nil)

	r := gin.New()
	r.POST("/admin/openai/refresh-token", h.RefreshToken)
	body := bytes.NewBufferString(`{"refresh_token":"platform-refresh","client_id":"` + openai.WebOAuthClientID + `"}`)
	req := httptest.NewRequest(http.MethodPost, "/admin/openai/refresh-token", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, 1, client.refreshCalls)
	require.Equal(t, openai.WebOAuthClientID, client.usedClientID)
}

func TestOpenAIOAuthHandler_GenerateAuthURLMalformedJSONReturnsBadRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := service.NewOpenAIOAuthService(nil, &openaiOAuthClientHandlerStub{})
	defer svc.Stop()
	h := NewOpenAIOAuthHandler(svc, nil, nil)

	r := gin.New()
	r.POST("/admin/openai/generate-auth-url", h.GenerateAuthURL)

	req := httptest.NewRequest(http.MethodPost, "/admin/openai/generate-auth-url", bytes.NewBufferString(`{"account_type":`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Contains(t, resp.Message, "Invalid request")
}

func TestOpenAIOAuthHandler_GenerateAuthURLEmptyBodyUsesDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := service.NewOpenAIOAuthService(nil, &openaiOAuthClientHandlerStub{})
	defer svc.Stop()
	h := NewOpenAIOAuthHandler(svc, nil, nil)

	r := gin.New()
	r.POST("/admin/openai/generate-auth-url", h.GenerateAuthURL)

	req := httptest.NewRequest(http.MethodPost, "/admin/openai/generate-auth-url", http.NoBody)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	data, ok := resp.Data.(map[string]any)
	require.True(t, ok)
	authURL, ok := data["auth_url"].(string)
	require.True(t, ok)
	parsed, err := url.Parse(authURL)
	require.NoError(t, err)
	require.Equal(t, openai.ClientID, parsed.Query().Get("client_id"))
}

func TestOpenAIOAuthGenerateAuthURLForWebAcceptsChatGPTClientID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := service.NewOpenAIOAuthService(nil, &openaiOAuthClientHandlerStub{})
	defer svc.Stop()
	h := NewOpenAIOAuthHandler(svc, nil, nil)

	r := gin.New()
	r.POST("/admin/openai/generate-auth-url", h.GenerateAuthURL)

	body := bytes.NewBufferString(`{"account_type":"web","mode":"oauth","platform":"openai","client_id":"` + openai.ChatGPTWebOAuthClientID + `"}`)
	req := httptest.NewRequest(http.MethodPost, "/admin/openai/generate-auth-url", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	data, ok := resp.Data.(map[string]any)
	require.True(t, ok)
	authURL, ok := data["auth_url"].(string)
	require.True(t, ok)

	parsed, err := url.Parse(authURL)
	require.NoError(t, err)
	q := parsed.Query()
	require.Equal(t, openai.ChatGPTWebOAuthClientID, q.Get("client_id"))
	require.Equal(t, openai.ChatGPTWebOAuthRedirectURI, q.Get("redirect_uri"))
	require.Equal(t, openai.ChatGPTWebOAuthRedirectURI, data["redirect_uri"])
	require.Equal(t, openai.ChatGPTWebOAuthClientID, data["client_id"])
}

func TestOpenAIOAuthHandler_ExchangeCodeRejectsClientIDMismatch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := &openaiOAuthClientHandlerStub{exchangeToken: &openai.TokenResponse{AccessToken: "access", RefreshToken: "refresh", ExpiresIn: 3600}}
	svc := service.NewOpenAIOAuthService(nil, client)
	defer svc.Stop()
	h := NewOpenAIOAuthHandler(svc, nil, nil)

	authURL, err := svc.GenerateAuthURLForContext(context.Background(), service.OpenAIAuthURLInput{
		Platform:    service.PlatformOpenAI,
		AccountType: service.AccountTypeWeb,
		Mode:        "oauth",
		ClientID:    openai.WebOAuthClientID,
	})
	require.NoError(t, err)
	state := extractOpenAIOAuthHandlerState(t, authURL.AuthURL)

	r := gin.New()
	r.POST("/admin/openai/exchange-code", h.ExchangeCode)

	body := bytes.NewBufferString(`{"session_id":"` + authURL.SessionID + `","code":"auth-code","state":"` + state + `","client_id":"` + openai.ChatGPTWebOAuthClientID + `"}`)
	req := httptest.NewRequest(http.MethodPost, "/admin/openai/exchange-code", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, "OPENAI_OAUTH_CLIENT_MISMATCH", resp.Reason)
	require.Zero(t, client.exchangeCalls)
}

func extractOpenAIOAuthHandlerState(t *testing.T, rawURL string) string {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	require.NoError(t, err)
	return parsed.Query().Get("state")
}

func TestOpenAIOAuthHandler_GenerateAuthURL_WebOAuthUsesPlatformOAuthAndSkipsCodexFlow(t *testing.T) {
	for _, tc := range []struct {
		name        string
		accountType string
	}{
		{name: "canonical web", accountType: "web"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			svc := service.NewOpenAIOAuthService(nil, &openaiOAuthClientHandlerStub{})
			defer svc.Stop()
			h := NewOpenAIOAuthHandler(svc, nil, nil)

			r := gin.New()
			r.POST("/admin/openai/web/generate-auth-url", h.GenerateAuthURL)

			body := bytes.NewBufferString(`{"account_type":"` + tc.accountType + `","mode":"oauth","platform":"openai"}`)
			req := httptest.NewRequest(http.MethodPost, "/admin/openai/web/generate-auth-url", body)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			require.Equal(t, http.StatusOK, w.Code)
			var resp response.Response
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			data, ok := resp.Data.(map[string]any)
			require.True(t, ok)
			authURL, ok := data["auth_url"].(string)
			require.True(t, ok)

			parsed, err := url.Parse(authURL)
			require.NoError(t, err)
			q := parsed.Query()
			require.Equal(t, openai.WebOAuthClientID, q.Get("client_id"))
			require.Equal(t, openai.WebOAuthRedirectURI, q.Get("redirect_uri"))
			require.Empty(t, q.Get("codex_cli_simplified_flow"))
			require.Contains(t, q.Get("scope"), "offline_access")
		})
	}
}
