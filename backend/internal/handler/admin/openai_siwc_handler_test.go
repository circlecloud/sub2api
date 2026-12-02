package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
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

const siwcHandlerParentID int64 = 1000

type siwcHandlerRepo struct {
	service.AdminAccountRepository
	mu      sync.Mutex
	account *service.Account
	parent  *service.Account
	created *service.Account
}

func (r *siwcHandlerRepo) CreateShadowWithAccountGroups(ctx context.Context, parentID int64, account *service.Account, _ []service.AccountGroup) error {
	parent, err := r.GetByID(ctx, parentID)
	if err != nil {
		return err
	}
	identity, err := service.SIWCShadowParentIdentity(parent)
	if err != nil {
		return err
	}
	if err := service.ValidateSIWCShadowCreatePermit(ctx, account, identity); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	account.ID = 11
	r.created = account
	return nil
}

func (r *siwcHandlerRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	account := r.account
	if id == r.parent.ID {
		account = r.parent
	}
	if id != account.ID {
		return nil, service.ErrAccountNotFound
	}
	copy := *account
	copy.Credentials = map[string]any{}
	for k, v := range account.Credentials {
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
	refreshes, exchanges                     int
	exchangeProxy, refreshProxy, verifyProxy string
	verifiedIDToken                          string
	refreshIDToken                           bool
	exchangeErr, verifyErr                   error
}

func (c *siwcHandlerClient) Exchange(_ context.Context, _, _, _, _, proxyURL string) (*openai.TokenResponse, error) {
	c.exchangeProxy = proxyURL
	c.exchanges++
	if c.exchangeErr != nil {
		return nil, c.exchangeErr
	}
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
func (c *siwcHandlerClient) VerifyIDToken(_ context.Context, idToken, _, _, proxyURL string) (*openai.SIWCIdentity, error) {
	c.verifiedIDToken = idToken
	c.verifyProxy = proxyURL
	if c.verifyErr != nil {
		return nil, c.verifyErr
	}
	return &openai.SIWCIdentity{RegisteredClaims: jwt.RegisteredClaims{Issuer: openai.SIWCIssuer, Subject: "synthetic-subject"}, Email: "synthetic@example.invalid", EmailVerified: true}, nil
}
func (*siwcHandlerClient) Revoke(context.Context, string, string, string) error { return nil }
func siwcHandlerFixture(t *testing.T, proxies ...service.ProxyRepository) (*gin.Engine, *service.OpenAIOAuthService, *siwcHandlerRepo, *siwcHandlerClient) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	account := &service.Account{ID: 10, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Credentials: map[string]any{
		"oauth_flow": openai.SIWCFlow, "client_id": "app_synthetic_registered",
		"ext_agent_host_id": "urn:uuid:00000000-0000-4000-8000-000000000001", "siwc_authorization_status": "revoked",
		"verified_issuer": openai.SIWCIssuer, "verified_subject": "synthetic-subject",
	}}
	parent := &service.Account{ID: siwcHandlerParentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "synthetic-parent-access", "chatgpt_account_id": "synthetic-workspace"}}
	service.RecordOpenAIAuthorizedIdentity(parent.Credentials, "synthetic@example.invalid")
	identity, err := service.SIWCShadowParentIdentity(parent)
	require.NoError(t, err)
	account.ParentAccountID = &parent.ID
	account.UpstreamProtocol = service.UpstreamProtocolSIWC
	account.QuotaDimension = service.QuotaDimensionGlobal
	account.Credentials[service.SIWCShadowParentIdentityCredentialKey] = identity
	repo := &siwcHandlerRepo{account: account, parent: parent}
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

func configureSIWCHTTPAccountCreation(oauth *service.OpenAIOAuthService, repo *siwcHandlerRepo) {
	oauth.SetSIWCAccountCreator(service.NewAdminService(
		nil, nil, nil, repo, nil, nil, nil, nil, nil,
		nil, nil, nil, nil, nil, nil, nil, nil, nil,
		nil, nil, nil, nil, nil, nil, nil, nil, nil,
	))
}

func TestSIWCHTTPCreateAfterAuthorization(t *testing.T) {
	for _, method := range []string{"manual", "refresh token", "automatic", "automatic stream", "parent login", "parent login stream"} {
		t.Run(method, func(t *testing.T) {
			router, oauth, repo, client := siwcHandlerFixture(t)
			var logs *bytes.Buffer
			if method == "automatic" {
				logs = captureSIWCHTTPDiagnostics(t)
				router.Use(middleware.RequestLogger())
			}
			configureSIWCHTTPAccountCreation(oauth, repo)
			request := map[string]any{
				"oauth_flow":    " SIWC ",
				"admin_id":      999,
				"create_shadow": map[string]any{"parent_account_id": siwcHandlerParentID, "name": "Synthetic authorized account", "concurrency": 3},
			}
			var completed *httptest.ResponseRecorder
			fromParent := method == "parent login" || method == "parent login stream"
			if fromParent {
				repo.parent.Type = service.AccountTypeWeb
				repo.parent.Credentials["email"] = "synthetic@example.invalid"
				repo.parent.Credentials["password"] = "synthetic-private-password"
				repo.parent.Credentials["totp_secret"] = "JBSWY3DPEHPK3PXP"
			}
			parentBefore := *repo.parent
			parentBefore.Credentials = make(map[string]any, len(repo.parent.Credentials))
			for key, value := range repo.parent.Credentials {
				parentBefore.Credentials[key] = value
			}
			switch method {
			case "manual":
				generated := siwcHandlerPost(t, router, "/generate", request)
				require.Equal(t, http.StatusOK, generated.Code, generated.Body.String())
				require.Nil(t, repo.created)
				var body struct {
					Data service.OpenAIAuthURLResult `json:"data"`
				}
				require.NoError(t, json.Unmarshal(generated.Body.Bytes(), &body))
				require.Zero(t, body.Data.AccountID)
				callback := siwcHandlerCreationCallback(t, body.Data.AuthURL)
				exchange := map[string]any{"oauth_flow": "siwc", "session_id": body.Data.SessionID, "callback_url": callback + "&error=access_denied"}
				requireSIWCHTTPFailure(t, siwcHandlerPost(t, router, "/exchange", exchange), http.StatusBadRequest, "INVALID_CALLBACK", nil)
				require.Nil(t, repo.created)
				exchange["callback_url"] = callback
				completed = siwcHandlerPost(t, router, "/exchange", exchange)
			case "refresh token":
				client.refreshIDToken = true
				request["rt"] = "synthetic-private-refresh"
				request["client_id"] = "app_synthetic_new"
				completed = siwcHandlerPost(t, router, "/refresh-token", request)
				require.Equal(t, 1, client.refreshes)
			case "automatic", "automatic stream", "parent login", "parent login stream":
				loginClient := siwcHandlerBrowserLogin(func(_ context.Context, input service.OpenAILoginToOAuthAuthorizeInput) (*service.OpenAILoginToOAuthAuthorizeResult, error) {
					require.Nil(t, repo.created)
					require.Equal(t, "siwc", input.OAuthFlow)
					require.Equal(t, "synthetic@example.invalid", input.Email)
					require.Equal(t, "synthetic-private-password", input.Password.Password)
					require.Equal(t, "JBSWY3DPEHPK3PXP", input.TOTPSecret)
					return &service.OpenAILoginToOAuthAuthorizeResult{RedirectURL: siwcHandlerCreationCallback(t, input.AuthURL)}, nil
				})
				loginService := service.NewOpenAILoginToOAuthService(repo, nil, nil, nil, oauth, loginClient, nil, nil, nil)
				login := NewOpenAILoginHandler(nil, loginService, nil)
				router.POST("/create-oauth", login.CreateOAuth)
				router.POST("/create-oauth/stream", login.CreateOAuthStream)
				request["login_method"] = service.OpenAILoginMethodPasswordTOTP
				if !fromParent {
					request["email"] = "synthetic@example.invalid"
					request["password"] = map[string]any{"password": "synthetic-private-password"}
					request["totp_secret"] = "JBSWY3DPEHPK3PXP"
				}
				path := "/create-oauth"
				stream := method == "automatic stream" || method == "parent login stream"
				if stream {
					path += "/stream"
				}
				completed = siwcHandlerPost(t, router, path, request)
				if stream {
					require.Contains(t, completed.Body.String(), "event: result\n")
					require.Contains(t, completed.Body.String(), "event: done\ndata: {\"ok\":true}")
				}
			}
			require.Equal(t, http.StatusOK, completed.Code, completed.Body.String())
			require.Contains(t, completed.Body.String(), `"id":11`)
			require.Contains(t, completed.Body.String(), `"siwc_authorization_status":"authorized"`)
			for _, secret := range []string{"synthetic-private-", "synthetic-rotated-", "JBSWY3DPEHPK3PXP"} {
				require.NotContains(t, completed.Body.String(), secret)
			}
			require.NotNil(t, repo.created)
			require.Equal(t, "Synthetic authorized account", repo.created.Name)
			require.Equal(t, 3, repo.created.Concurrency)
			if method == "automatic" || method == "automatic stream" {
				require.Equal(t, "synthetic-private-password", repo.created.GetCredential("password"))
				require.Equal(t, "JBSWY3DPEHPK3PXP", repo.created.GetCredential("totp_secret"))
			}
			if fromParent {
				require.Equal(t, "synthetic@example.invalid", repo.created.GetCredential("authorized_email"))
				require.NotContains(t, repo.created.Credentials, "password")
				require.NotContains(t, repo.created.Credentials, "totp_secret")
			}
			require.Equal(t, &parentBefore, repo.parent)
			require.Empty(t, repo.account.GetCredential("access_token"))
			if logs != nil {
				diagnostic := requireSIWCHTTPDiagnostic(t, logs)
				require.Equal(t, "create_oauth", diagnostic["operation"])
				require.Equal(t, "completed", diagnostic["outcome"])
				require.EqualValues(t, 11, diagnostic["target_id"])
				require.EqualValues(t, siwcHandlerParentID, diagnostic["parent_id"])
				require.Equal(t, completed.Header().Get("X-Request-ID"), diagnostic["request_id"])
				for _, secret := range []string{"synthetic-private-", "synthetic-code", "synthetic@example.invalid", "synthetic-workspace", "JBSWY3DPEHPK3PXP"} {
					require.NotContains(t, logs.String(), secret)
				}
			}
		})
	}
}

func TestSIWCHTTPRefreshTokenCreationRequiresAuthenticatedAdminAndUpstreamIdentity(t *testing.T) {
	router, oauth, repo, client := siwcHandlerFixture(t)
	configureSIWCHTTPAccountCreation(oauth, repo)
	body := map[string]any{
		"oauth_flow": "siwc", "admin_id": 20, "refresh_token": "synthetic-secret-refresh", "id_token": "synthetic-secret-submitted-id-token",
		"client_id": "app_synthetic_new", "create_shadow": map[string]any{"parent_account_id": siwcHandlerParentID, "name": "Synthetic account"},
	}
	withoutSubject := gin.New()
	withoutSubject.POST("/refresh-token", NewOpenAIOAuthHandler(oauth, nil, nil).RefreshToken)
	requireSIWCHTTPFailure(t, siwcHandlerPost(t, withoutSubject, "/refresh-token", body), http.StatusBadRequest, "ADMIN_REQUIRED", nil)
	require.Zero(t, client.refreshes)

	requireSIWCHTTPFailure(t, siwcHandlerPost(t, router, "/refresh-token", body), http.StatusBadRequest, "MANUAL_AUTH_REQUIRED", nil)
	require.Equal(t, 1, client.refreshes)
	require.Empty(t, client.verifiedIDToken)
	require.Nil(t, repo.created)

	client.refreshIDToken = true
	result := siwcHandlerPost(t, router, "/refresh-token", body)
	require.Equal(t, http.StatusOK, result.Code, result.Body.String())
	require.Equal(t, 2, client.refreshes)
	require.Equal(t, "synthetic-private-id", client.verifiedIDToken)
	require.NotNil(t, repo.created)
	require.Equal(t, client.verifiedIDToken, repo.created.GetCredential("id_token"))
}

func TestSIWCHTTPCreateOAuthStreamCompletionFailure(t *testing.T) {
	logs := captureSIWCHTTPDiagnostics(t)
	router, oauth, repo, client := siwcHandlerFixture(t)
	configureSIWCHTTPAccountCreation(oauth, repo)
	client.exchangeErr = errors.New("synthetic-secret-upstream-proxy")
	browser := siwcHandlerBrowserLogin(func(_ context.Context, input service.OpenAILoginToOAuthAuthorizeInput) (*service.OpenAILoginToOAuthAuthorizeResult, error) {
		return &service.OpenAILoginToOAuthAuthorizeResult{RedirectURL: siwcHandlerCreationCallback(t, input.AuthURL)}, nil
	})
	login := NewOpenAILoginHandler(nil, service.NewOpenAILoginToOAuthService(repo, nil, nil, nil, oauth, browser, nil, nil, nil), nil)
	router.POST("/create-oauth/stream", login.CreateOAuthStream)

	result := siwcHandlerPost(t, router, "/create-oauth/stream", map[string]any{
		"oauth_flow": "siwc", "email": "synthetic@example.invalid", "login_method": service.OpenAILoginMethodPasswordTOTP,
		"password":      map[string]any{"password": "synthetic-secret-password"},
		"totp_secret":   "JBSWY3DPEHPK3PXP",
		"create_shadow": map[string]any{"parent_account_id": siwcHandlerParentID, "name": "Synthetic account"},
	})
	require.Equal(t, http.StatusOK, result.Code)
	require.Contains(t, result.Body.String(), "event: error\n")
	require.Contains(t, result.Body.String(), `"reason":"OPENAI_SIWC_EXCHANGE_UNAVAILABLE"`)
	require.Contains(t, result.Body.String(), "event: done\ndata: {\"ok\":false}")
	for _, absent := range []string{"event: result\n", "synthetic-secret-", "JBSWY3DPEHPK3PXP", "synthetic-code"} {
		require.NotContains(t, result.Body.String(), absent)
	}
	require.Equal(t, 1, client.exchanges)
	require.Nil(t, repo.created)
	diagnostic := requireSIWCHTTPDiagnostic(t, logs)
	require.Equal(t, "failed", diagnostic["outcome"])
	require.Equal(t, "complete", diagnostic["stage"])
	require.Equal(t, "OPENAI_SIWC_EXCHANGE_UNAVAILABLE", diagnostic["reason"])
	require.EqualValues(t, http.StatusOK, diagnostic["http_status"])
	require.EqualValues(t, http.StatusBadGateway, diagnostic["error_status"])
	require.Equal(t, true, diagnostic["done_written"])
	require.Equal(t, false, diagnostic["done_ok"])
}

func TestSIWCHTTPReauthorizeOAuthTerminalDiagnostic(t *testing.T) {
	for _, mode := range []string{"success", "request_cancelled", "done_flush_failed", "json_failure"} {
		t.Run(mode, func(t *testing.T) {
			logs := captureSIWCHTTPDiagnostics(t)
			router, oauth, repo, _ := siwcHandlerFixture(t)
			router.Use(middleware.RequestLogger())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			const privateReason = "OPENAI_SIWC_SYNTHETIC_PRIVATE_REASON"
			browser := siwcHandlerBrowserLogin(func(flowCtx context.Context, input service.OpenAILoginToOAuthAuthorizeInput) (*service.OpenAILoginToOAuthAuthorizeResult, error) {
				service.EmitOpenAILoginFlowEvent(flowCtx, service.OpenAILoginFlowLogEvent{
					Type: "phase", Phase: "workspace_required", SessionID: "synthetic-private-session",
					Message: "synthetic-private-event-message", URL: "https://synthetic-private-event-url.invalid",
					Metadata: map[string]string{"workspace_id": "synthetic-private-workspace"},
				})
				switch mode {
				case "request_cancelled":
					cancel()
					return nil, flowCtx.Err()
				case "json_failure":
					service.EmitOpenAILoginFlowEvent(flowCtx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "SYNTHETIC_PRIVATE_PHASE"})
					return nil, infraerrors.New(http.StatusBadGateway, privateReason, "synthetic-private-message").WithMetadata(map[string]string{
						"upstream_status": "403", "cloudflare_challenge": "true", "upstream_error": "synthetic-private-upstream",
						"upstream_url": "https://synthetic-private-upstream-url.invalid", "cf_ray": "synthetic-private-ray",
					})
				}
				u, err := url.Parse(input.AuthURL)
				require.NoError(t, err)
				query := url.Values{"state": {u.Query().Get("state")}, "code": {"synthetic-code"}, "client_id": {input.ClientID}}
				return &service.OpenAILoginToOAuthAuthorizeResult{RedirectURL: openai.SIWCRedirectURI + "?" + query.Encode()}, nil
			})
			login := NewOpenAILoginHandler(nil, service.NewOpenAILoginToOAuthService(repo, nil, nil, nil, oauth, browser, nil, nil, nil), nil)
			router.POST("/accounts/:id/reauthorize-oauth", login.ReauthorizeOAuth)
			router.POST("/accounts/:id/reauthorize-oauth/stream", login.ReauthorizeOAuthStream)
			path := "/accounts/10/reauthorize-oauth"
			if mode != "json_failure" {
				path += "/stream"
			}
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{"email":"synthetic@example.invalid","login_method":"password_totp","password":{"password":"synthetic-private-password"},"totp_secret":"JBSWY3DPEHPK3PXP"}`)).WithContext(ctx)
			const suppliedID = "00000000-0000-4000-8000-000000000001"
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Request-ID", suppliedID)
			response := httptest.NewRecorder()
			var writer http.ResponseWriter = response
			if mode == "done_flush_failed" {
				writer = &siwcHTTPDoneFailWriter{ResponseRecorder: response}
			}
			router.ServeHTTP(writer, req)
			diagnostic := requireSIWCHTTPDiagnostic(t, logs)
			require.Equal(t, "reauthorize_oauth", diagnostic["operation"])
			require.EqualValues(t, 10, diagnostic["target_id"])
			require.EqualValues(t, siwcHandlerParentID, diagnostic["parent_id"])

			switch mode {
			case "success":
				frames := parseOpenAILoginStreamFrames(t, response.Body.String())
				requireOpenAILoginStreamFrame(t, frames, "result")
				require.Equal(t, true, requireOpenAILoginStreamFrame(t, frames, "done").data["ok"])
				require.Equal(t, "completed", diagnostic["outcome"])
				require.Equal(t, true, diagnostic["done_written"])
			case "request_cancelled":
				require.Equal(t, "cancelled", diagnostic["outcome"])
				require.Equal(t, "cancelled", diagnostic["request_end"])
				require.NotContains(t, response.Body.String(), "event: done")
			case "done_flush_failed":
				requireOpenAILoginStreamFrame(t, parseOpenAILoginStreamFrames(t, response.Body.String()), "result")
				require.Equal(t, "cancelled", diagnostic["outcome"])
				require.Equal(t, "success", diagnostic["result"])
				require.Equal(t, false, diagnostic["done_written"])
				require.Equal(t, true, diagnostic["write_failed"])
			case "json_failure":
				require.Equal(t, http.StatusBadGateway, response.Code)
				require.Contains(t, response.Body.String(), privateReason)
				require.Contains(t, response.Body.String(), "synthetic-private-message")
				require.Equal(t, "workspace_required", diagnostic["stage"])
				require.Equal(t, "failed", diagnostic["outcome"])
				require.EqualValues(t, http.StatusForbidden, diagnostic["upstream_status"])
				require.Equal(t, true, diagnostic["cloudflare_challenge"])
				require.Equal(t, suppliedID, response.Header().Get("X-Request-ID"))
				require.NotContains(t, diagnostic, "request_id")
				require.NotContains(t, diagnostic, "reason")
				for _, secret := range []string{"synthetic-private-", "SYNTHETIC_PRIVATE_", "synthetic@example.invalid", "JBSWY3DPEHPK3PXP"} {
					require.NotContains(t, logs.String(), secret)
				}
			}
		})
	}
}

func TestSIWCOAuthTerminalDiagnosticStageLimit(t *testing.T) {
	logs := captureSIWCHTTPDiagnostics(t)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	diagnostic := newOpenAILoginOAuthDiagnostic("reauthorize_oauth", true, true, 10, siwcHandlerParentID)
	ctx := diagnostic.withObserver(c.Request.Context())
	for range openAILoginOAuthStageLimit {
		service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "workspace_required"})
		service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "workspace_selection"})
	}
	service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: "complete"})
	diagnostic.log(c, openAILoginOAuthResult(nil, nil))

	entry := requireSIWCHTTPDiagnostic(t, logs)
	require.Equal(t, true, entry["stages_truncated"])
	stages, ok := entry["stages"].([]any)
	require.True(t, ok)
	require.Len(t, stages, openAILoginOAuthStageLimit)
	last, ok := stages[len(stages)-1].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "complete", last["stage"])
	require.Equal(t, last["stage"], entry["stage"])
}

type siwcHTTPDoneFailWriter struct {
	*httptest.ResponseRecorder
}

func (w *siwcHTTPDoneFailWriter) FlushError() error {
	if bytes.Contains(w.Body.Bytes(), []byte("event: done\n")) {
		return io.ErrClosedPipe
	}
	w.ResponseRecorder.Flush()
	return nil
}

func captureSIWCHTTPDiagnostics(t *testing.T) *bytes.Buffer {
	t.Helper()
	logs := new(bytes.Buffer)
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return logs
}

func requireSIWCHTTPDiagnostic(t *testing.T, logs *bytes.Buffer) map[string]any {
	t.Helper()
	var entries []map[string]any
	decoder := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	for decoder.More() {
		var entry map[string]any
		require.NoError(t, decoder.Decode(&entry))
		if entry["msg"] == "openai_login.siwc_oauth_terminal" {
			entries = append(entries, entry)
		}
	}
	require.Len(t, entries, 1)
	return entries[0]
}

func TestSIWCHTTPRejectsCreationOnLegacyFlowsAndExistingTargets(t *testing.T) {
	router, oauth, repo, client := siwcHandlerFixture(t)
	login := NewOpenAILoginHandler(nil, service.NewOpenAILoginToOAuthService(nil, nil, nil, nil, oauth, nil, nil, nil, nil), nil)
	router.POST("/create-oauth", login.CreateOAuth)
	router.POST("/create-oauth/stream", login.CreateOAuthStream)
	for _, path := range []string{"/generate", "/refresh-token", "/create-oauth", "/create-oauth/stream"} {
		t.Run(path, func(t *testing.T) {
			for _, tc := range []struct {
				flow      string
				accountID int64
				reason    string
			}{
				{reason: "FLOW_MISMATCH"},
				{flow: "codex", reason: "FLOW_MISMATCH"},
				{flow: "siwc", accountID: 10, reason: "ACCOUNT_MISMATCH"},
			} {
				body := map[string]any{"oauth_flow": tc.flow, "create_shadow": map[string]any{"parent_account_id": siwcHandlerParentID, "name": "Synthetic account"}}
				if tc.accountID != 0 {
					body["account_id"] = tc.accountID
				}
				result := siwcHandlerPost(t, router, path, body)
				if path == "/create-oauth/stream" {
					require.Equal(t, http.StatusOK, result.Code)
					require.Contains(t, result.Body.String(), `"reason":"OPENAI_SIWC_`+tc.reason+`"`)
					require.Contains(t, result.Body.String(), "event: done\ndata: {\"ok\":false}")
					require.NotContains(t, result.Body.String(), "event: result\n")
					continue
				}
				requireSIWCHTTPFailure(t, result, http.StatusBadRequest, tc.reason, nil)
			}
		})
	}
	require.Nil(t, repo.created)
	require.Zero(t, client.exchanges)
	require.Zero(t, client.refreshes)
}

func TestSIWCHTTPRestrictedAdminKeyCannotCreate(t *testing.T) {
	_, oauth, repo, client := siwcHandlerFixture(t)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 20})
		c.Request = c.Request.WithContext(adminaccess.WithPrincipal(c.Request.Context(), &adminaccess.Principal{
			Policy: adminaccess.Policy{GlobalPermissions: []string{"openai.tokens.refresh"}},
		}))
		c.Next()
	})
	oauthHandler := NewOpenAIOAuthHandler(oauth, nil, nil)
	loginHandler := NewOpenAILoginHandler(nil, nil, nil)
	const base = "/api/v1/admin/openai"
	router.POST(base+"/generate-auth-url", oauthHandler.GenerateAuthURL)
	router.POST(base+"/exchange-code", oauthHandler.ExchangeCode)
	router.POST(base+"/refresh-token", oauthHandler.RefreshToken)
	router.POST(base+"/login/create-oauth", loginHandler.CreateOAuth)
	router.POST(base+"/login/create-oauth/stream", loginHandler.CreateOAuthStream)

	for _, path := range []string{"/generate-auth-url", "/exchange-code", "/refresh-token", "/login/create-oauth", "/login/create-oauth/stream"} {
		body := map[string]any{"oauth_flow": "siwc", "create_shadow": map[string]any{"parent_account_id": siwcHandlerParentID, "name": "Synthetic account"}}
		if path == "/exchange-code" {
			delete(body, "create_shadow")
			body["session_id"] = "synthetic-session"
			body["callback_url"] = "synthetic-callback"
		}
		result := siwcHandlerPost(t, router, base+path, body)
		if path == "/login/create-oauth/stream" {
			require.Contains(t, result.Body.String(), `"status":403`)
		} else {
			require.Equal(t, http.StatusForbidden, result.Code, result.Body.String())
		}
	}
	legacy := siwcHandlerPost(t, router, base+"/refresh-token", map[string]any{"rt": "synthetic-legacy-refresh"})
	require.Equal(t, http.StatusOK, legacy.Code, legacy.Body.String())
	require.Contains(t, legacy.Body.String(), "new-access")
	require.Nil(t, repo.created)
	require.Zero(t, client.exchanges)
	require.Zero(t, client.refreshes)
}

func siwcHandlerCreationCallback(t *testing.T, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	require.NoError(t, err)
	return openai.SIWCRedirectURI + "?" + url.Values{"state": {u.Query().Get("state")}, "code": {"synthetic-code"}, "client_id": {"app_synthetic_new"}}.Encode()
}

type siwcHandlerBrowserLogin func(context.Context, service.OpenAILoginToOAuthAuthorizeInput) (*service.OpenAILoginToOAuthAuthorizeResult, error)

func (f siwcHandlerBrowserLogin) AuthorizeOAuthFromLoginSession(ctx context.Context, input service.OpenAILoginToOAuthAuthorizeInput) (*service.OpenAILoginToOAuthAuthorizeResult, error) {
	return f(ctx, input)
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
	ctx := context.Background()
	parentBefore, err := repo.GetByID(ctx, siwcHandlerParentID)
	require.NoError(t, err)
	repo.account.Credentials["refresh_token"] = "synthetic-current"
	repo.account.Credentials["scope"] = openai.SIWCScopes
	repo.account.Credentials["siwc_authorization_status"] = "authorized"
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
	router.POST("/openai/accounts/:id/refresh", NewOpenAIOAuthHandler(oauth, handler.adminService, nil).RefreshAccountToken)
	response := siwcHandlerPost(t, router, "/batch-refresh", map[string]any{"account_ids": []int64{10}})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), `"success":1`)
	require.Equal(t, 2, client.refreshes)

	response = siwcHandlerPost(t, router, "/openai/accounts/10/refresh", map[string]any{})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), `"id":10`)
	require.Equal(t, 3, client.refreshes)
	parentAfter, err := repo.GetByID(ctx, siwcHandlerParentID)
	require.NoError(t, err)
	require.Equal(t, parentBefore.Credentials, parentAfter.Credentials)
}
