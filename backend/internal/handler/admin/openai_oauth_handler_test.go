package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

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

func (r *tokenCacheInvalidatorRecorder) InvalidateToken(ctx context.Context, account *service.Account) error {
	r.calls++
	r.accounts = append(r.accounts, account)
	r.contextErrs = append(r.contextErrs, ctx.Err())
	return r.err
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

func TestOpenAIOAuthHandlerRefreshExcelReturnsShadow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	parentID := int64(1)
	admin := &excelOAuthAdminStub{stubAdminService: newStubAdminService(), accounts: map[int64]*service.Account{
		1: {ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb, Credentials: map[string]any{"refresh_token": "parent-refresh", "client_id": "supported-client", "model_mapping": map[string]any{"parent": "target"}}},
		2: {ID: 2, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, ParentAccountID: &parentID, UpstreamProtocol: service.UpstreamProtocolExcel, Credentials: map[string]any{"model_mapping": map[string]any{"shadow": "route"}}},
	}}
	client := &openaiOAuthClientHandlerStub{}
	svc := service.NewOpenAIOAuthService(nil, client)
	defer svc.Stop()
	svc.SetPrivacyClientFactory(func(string) (*req.Client, error) { return nil, errors.New("enrichment unavailable in test") })
	handler := NewOpenAIOAuthHandler(svc, admin, nil)
	router := gin.New()
	router.POST("/admin/openai/accounts/:id/refresh", handler.RefreshAccountToken)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/admin/openai/accounts/2/refresh", nil))
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Equal(t, 1, client.refreshCalls)
	require.Equal(t, int64(1), admin.writtenID)
	require.Equal(t, "new-access", admin.updatedAccounts[0].Credentials["access_token"])
	require.Equal(t, admin.accounts[1].Credentials["model_mapping"], admin.updatedAccounts[0].Credentials["model_mapping"])
	require.Equal(t, service.AccountTypeWeb, admin.accounts[1].Type)
	var body struct {
		Data struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Equal(t, int64(2), body.Data.ID)
	require.Equal(t, service.AccountTypeOAuth, body.Data.Type)
	require.NotContains(t, admin.accounts[2].Credentials, "access_token")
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

func TestOpenAIOAuthHandler_CreateAccountFromCodexPATUpdatesAccountAndInvalidatesCache(t *testing.T) {
	gin.SetMode(gin.TestMode)
	accountID := int64(42)
	proxyID := int64(9)
	adminSvc := &stubAdminService{getAccountResult: &service.Account{
		ID:       accountID,
		Name:     "existing-openai",
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Status:   service.StatusError,
		Credentials: map[string]any{
			"access_token":  "old-token",
			"refresh_token": "old-refresh",
			"model_mapping": map[string]any{"alias": "gpt-5"},
		},
		Extra: map[string]any{"operator_note": "preserve"},
	}}
	requestCtx, cancelRequest := context.WithCancel(context.Background())
	adminSvc.afterUpdateCommit = cancelRequest
	oauthSvc := service.NewOpenAIOAuthService(nil, &openaiOAuthClientHandlerStub{})
	defer oauthSvc.Stop()
	invalidator := &tokenCacheInvalidatorRecorder{}
	h := NewOpenAIOAuthHandlerWithTokenCache(oauthSvc, adminSvc, nil, invalidator)
	h.resolveProxyIDURL = func(_ context.Context, gotProxyID *int64, _ string) (string, error) {
		require.NotNil(t, gotProxyID)
		require.Equal(t, proxyID, *gotProxyID)
		return "http://proxy.example", nil
	}
	h.validateCodexPAT = func(_ context.Context, token, proxyURL string) (*service.OpenAITokenInfo, error) {
		require.Equal(t, "at-new-token", token)
		require.Equal(t, "http://proxy.example", proxyURL)
		return &service.OpenAITokenInfo{
			AccessToken:      token,
			AuthMode:         service.OpenAIAuthModePersonalAccessToken,
			Email:            "pat@example.com",
			ChatGPTUserID:    "user-1",
			ChatGPTAccountID: "acct-1",
			PlanType:         "plus",
		}, nil
	}

	r := gin.New()
	r.POST("/admin/openai/create-from-codex-pat", h.CreateAccountFromCodexPAT)
	body := bytes.NewBufferString(`{"account_id":42,"access_token":"at-new-token","proxy_id":9}`)
	req := httptest.NewRequest(http.MethodPost, "/admin/openai/create-from-codex-pat", body).WithContext(requestCtx)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.ErrorIs(t, requestCtx.Err(), context.Canceled)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Empty(t, adminSvc.createdAccounts)
	require.Equal(t, 1, adminSvc.updateAccountAndClearErrorCalls)
	require.Len(t, adminSvc.updatedAccounts, 1)
	input := adminSvc.updatedAccounts[0]
	require.Equal(t, "at-new-token", input.Credentials["access_token"])
	require.Equal(t, service.OpenAIAuthModePersonalAccessToken, input.Credentials["auth_mode"])
	require.NotContains(t, input.Credentials, "refresh_token", "handler must pass a credential delta for transaction-time merging")
	require.Equal(t, service.PlatformOpenAI, input.RequiredPlatform)
	require.NotNil(t, input.ProxyID)
	require.Equal(t, proxyID, *input.ProxyID)
	require.ElementsMatch(t, []string{service.AccountTypeOAuth, service.AccountTypeWeb}, input.AllowedCurrentTypes)
	require.Equal(t, service.OpenAICredentialModePAT, input.OpenAICredentialMode)
	require.Equal(t, 1, invalidator.calls)
	require.Equal(t, accountID, invalidator.accounts[0].ID)
	require.NoError(t, invalidator.contextErrs[0])
}

func TestInvalidateTokenAfterCommitIgnoresCanceledRequestContextAndLogsFailure(t *testing.T) {
	requestCtx, cancel := context.WithCancel(context.Background())
	cancel()
	invalidator := &tokenCacheInvalidatorRecorder{err: errors.New("redis delete failed")}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)

	invalidateTokenAfterCommit(requestCtx, invalidator, &service.Account{ID: 88, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth})

	require.Equal(t, 1, invalidator.calls)
	require.NoError(t, invalidator.contextErrs[0], "cache invalidation must not inherit request cancellation")
	require.Contains(t, logs.String(), "account_token_cache_invalidate_failed")
	require.Contains(t, logs.String(), "redis delete failed")
}

func TestOpenAIOAuthHandler_CreateAccountFromCodexPATRejectsWrongAccountBeforeUpstreamCall(t *testing.T) {
	gin.SetMode(gin.TestMode)
	adminSvc := &stubAdminService{getAccountResult: &service.Account{
		ID:       42,
		Platform: service.PlatformAnthropic,
		Type:     service.AccountTypeAPIKey,
	}}
	// A nil OAuth service is intentional: invalid directed accounts must be rejected
	// before proxy resolution or token validation can call an upstream dependency.
	h := NewOpenAIOAuthHandler(nil, adminSvc, nil)

	r := gin.New()
	r.POST("/admin/openai/create-from-codex-pat", h.CreateAccountFromCodexPAT)
	body := bytes.NewBufferString(`{"account_id":42,"name":"wrong account","access_token":"pat-token"}`)
	req := httptest.NewRequest(http.MethodPost, "/admin/openai/create-from-codex-pat", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Contains(t, resp.Message, "account_id must reference an OpenAI")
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
