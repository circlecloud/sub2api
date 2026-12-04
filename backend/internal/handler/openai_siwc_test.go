package handler

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type siwcHandlerAccountRepo struct {
	*openAIHandlerAccountRepoStub
	mu        sync.Mutex
	revisions map[int64]int64
}

func (r *siwcHandlerAccountRepo) GetByID(ctx context.Context, id int64) (*service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.openAIHandlerAccountRepoStub.GetByID(ctx, id)
}
func (r *siwcHandlerAccountRepo) BeginOpenAISiwcModelCatalogRefresh(_ context.Context, id int64, epoch string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.accounts {
		a := &r.accounts[i]
		if a.ID == id && service.OpenAISiwcCredentialEpoch(a) == epoch {
			r.revisions[id]++
			a.Extra = maps.Clone(a.Extra)
			a.Extra[service.OpenAISiwcModelCatalogRevisionExtraKey] = r.revisions[id]
			return r.revisions[id], nil
		}
	}
	return 0, nil
}
func (r *siwcHandlerAccountRepo) UpdateOpenAISiwcModelCatalogIfUnchanged(_ context.Context, id int64, epoch string, snapshot service.OpenAISiwcModelCatalogSnapshot) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.accounts {
		a := &r.accounts[i]
		if a.ID == id && service.OpenAISiwcCredentialEpoch(a) == epoch && r.revisions[id] == snapshot.RefreshRevision {
			a.Extra = maps.Clone(a.Extra)
			a.Extra[service.OpenAISiwcModelCatalogExtraKey] = snapshot
			return true, nil
		}
	}
	return false, nil
}

type siwcHandlerWireRequest struct {
	account int64
	url     string
	headers http.Header
	body    []byte
}
type siwcHandlerUpstream struct {
	mu        sync.Mutex
	requests  []siwcHandlerWireRequest
	status    int
	errorBody string
}

func (u *siwcHandlerUpstream) Do(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}
	u.mu.Lock()
	u.requests = append(u.requests, siwcHandlerWireRequest{id, req.URL.String(), req.Header.Clone(), body})
	u.mu.Unlock()
	if req.URL.String() == service.OpenAISiwcModelsURL {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"models":[{"slug":"siwc-model","visibility":"list"}]}`))}, nil
	}
	return &http.Response{StatusCode: u.status, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"synthetic-upstream-request"}}, Body: io.NopCloser(strings.NewReader(u.errorBody))}, nil
}
func (u *siwcHandlerUpstream) DoWithTLS(req *http.Request, proxy string, id int64, limit int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, id, limit)
}

func siwcHandlerParentAccount(childID int64) service.Account {
	credentials := map[string]any{"access_token": "parent-bearer", "refresh_token": "parent-refresh", "plan_type": "free"}
	service.RecordOpenAIAuthorizedIdentity(credentials, "siwc-handler-parent@example.invalid")
	return service.Account{ID: 100000 + childID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusError, Credentials: credentials}
}

func siwcHandlerAccount(id int64, priority int) service.Account {
	parent := siwcHandlerParentAccount(id)
	identity, err := service.SIWCShadowParentIdentity(&parent)
	if err != nil {
		panic(err)
	}
	a := service.Account{ID: id, Name: fmt.Sprintf("siwc-%d", id), Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 2, Priority: priority, GroupIDs: []int64{1},
		ParentAccountID: &parent.ID, QuotaDimension: service.QuotaDimensionGlobal, UpstreamProtocol: service.UpstreamProtocolSIWC,
		Credentials: map[string]any{service.SIWCShadowParentIdentityCredentialKey: identity, "oauth_flow": "siwc", "client_id": fmt.Sprintf("offline_client_%d", id), "ext_agent_host_id": "urn:uuid:offline-host", "verified_issuer": openai.SIWCIssuer, "verified_subject": "offline-subject", "scope": openai.SIWCScopes, "siwc_authorization_status": "authorized", "access_token": "synthetic-siwc-at", "refresh_token": "synthetic-siwc-rt", "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "model_mapping": map[string]any{"public-model": "siwc-model"}}, Extra: map[string]any{}}
	return a
}

func newSIWCHandler(t *testing.T, upstream *siwcHandlerUpstream) (*OpenAIGatewayHandler, *concurrencyCacheMock) {
	t.Helper()
	first, last := siwcHandlerAccount(1, 1), siwcHandlerAccount(4, 4)
	api := service.Account{ID: 2, Name: "api-key", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, Priority: 2, GroupIDs: []int64{1}, Credentials: map[string]any{"api_key": "synthetic-api-key", "model_mapping": map[string]any{"public-model": "siwc-model"}}}
	codex := service.Account{ID: 3, Name: "codex", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 1, Priority: 3, GroupIDs: []int64{1}, Credentials: map[string]any{"access_token": "synthetic-codex-at", "refresh_token": "synthetic-codex-rt", "model_mapping": map[string]any{"public-model": "siwc-model"}}}
	repo := &siwcHandlerAccountRepo{openAIHandlerAccountRepoStub: &openAIHandlerAccountRepoStub{accounts: []service.Account{first, api, codex, last}}, revisions: map[int64]int64{}}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	slots := &concurrencyCacheMock{acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil }, acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil }}
	concurrency := service.NewConcurrencyService(slots)
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	t.Cleanup(billing.Stop)
	gateway := service.NewOpenAIGatewayService(repo, nil, nil, nil, nil, nil, nil, cfg, nil, concurrency, service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, service.NewOpenAITokenProvider(repo, nil, nil), nil, nil, nil)
	h := NewOpenAIGatewayHandler(gateway, concurrency, billing, &service.APIKeyService{}, cfg)
	h.maxAccountSwitches = 4
	return h, slots
}

func TestOpenAISiwcHTTPHandlersKeepBillingProtocol(t *testing.T) {
	for _, endpoint := range []string{"responses", "chat", "messages"} {
		for _, failure := range []struct {
			name     string
			status   int
			code     string
			attempts int
		}{
			{"scope", 403, "chatpass_v2_scope_not_authorized", 1},
			{"capability", 400, "subscription_sharing_unsupported_capability", 1},
			{"quota", 429, "subscription_sharing_usage_limit_exceeded", 1},
			{"transient", 503, "subscription_sharing_usage_unavailable", 4},
		} {
			t.Run(endpoint+"/"+failure.name, func(t *testing.T) {
				upstream := &siwcHandlerUpstream{status: failure.status, errorBody: fmt.Sprintf(`{"error":{"type":"upstream_error","code":%q,"param":"model","message":"synthetic rejection"}}`, failure.code)}
				h, slots := newSIWCHandler(t, upstream)
				c, w, key := newBillingGroupFailoverTestContext(t)
				key.Status, key.User.Status = service.StatusActive, service.StatusActive
				key.UserID = key.User.ID
				key.Group.AllowMessagesDispatch = true
				path, body := "/v1/responses", `{"model":"public-model","input":[{"role":"system","content":"be helpful"},{"role":"user","content":"hello"}],"stream":false}`
				if endpoint == "chat" {
					path, body = "/v1/chat/completions", `{"model":"public-model","messages":[{"role":"system","content":"be helpful"},{"role":"user","content":"hello"}],"stream":false,"max_tokens":16}`
				}
				if endpoint == "messages" {
					path, body = "/v1/messages", `{"model":"public-model","messages":[{"role":"user","content":"hello"}],"stream":false,"max_tokens":16}`
				}
				c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				c.Request.Header = http.Header{"Content-Type": {"application/json"}, "Authorization": {"Bearer client-key"}, "Cookie": {"client-cookie"}, "ChatGPT-Account-Id": {"private-account"}, "Originator": {"codex_cli_rs"}, "X-Codex-Turn-State": {"private-turn"}, "X-Client-Request-Id": {"trace-public"}}
				switch endpoint {
				case "chat":
					h.ChatCompletions(c)
				case "messages":
					h.Messages(c)
				default:
					h.Responses(c)
				}
				require.True(t, service.OpenAISiwcRequestSelected(c))
				require.Equal(t, int64(1), key.Group.ID)
				upstream.mu.Lock()
				requests := append([]siwcHandlerWireRequest(nil), upstream.requests...)
				upstream.mu.Unlock()
				counts := map[int64]int{}
				inferences := 0
				for _, req := range requests {
					require.Contains(t, []string{service.OpenAISiwcModelsURL, service.OpenAISiwcResponsesURL}, req.url)
					require.Contains(t, []int64{1, 4}, req.account, "candidate escaped the SIWC billing protocol")
					if req.url != service.OpenAISiwcResponsesURL {
						continue
					}
					inferences++
					counts[req.account]++
					require.Equal(t, "Bearer synthetic-siwc-at", req.headers.Get("Authorization"))
					require.Equal(t, "trace-public", req.headers.Get("X-Client-Request-Id"))
					for _, name := range []string{"Cookie", "ChatGPT-Account-Id", "Originator", "X-Codex-Turn-State", "OpenAI-Beta"} {
						require.Empty(t, req.headers.Get(name))
					}
					require.Equal(t, "siwc-model", gjson.GetBytes(req.body, "model").String())
					require.True(t, gjson.GetBytes(req.body, "stream").Bool())
					require.False(t, gjson.GetBytes(req.body, "store").Bool())
					require.True(t, gjson.GetBytes(req.body, "input").IsArray())
					require.False(t, gjson.GetBytes(req.body, "max_tokens").Exists())
				}
				require.Equal(t, failure.attempts, inferences)
				for _, count := range counts {
					require.LessOrEqual(t, count, 2, "same-account retry exceeds the SIWC limit")
				}
				require.Equal(t, failure.status, w.Code)
				require.Equal(t, failure.code, gjson.GetBytes(w.Body.Bytes(), "error.code").String())
				require.Equal(t, "upstream_error", gjson.GetBytes(w.Body.Bytes(), "error.type").String())
				if failure.status == 503 {
					require.Equal(t, "synthetic-upstream-request", gjson.GetBytes(w.Body.Bytes(), "error.request_id").String())
				}
				require.Equal(t, "model", gjson.GetBytes(w.Body.Bytes(), "error.param").String())
				require.Equal(t, "synthetic rejection", gjson.GetBytes(w.Body.Bytes(), "error.message").String())
				require.Equal(t, "synthetic-upstream-request", w.Header().Get("x-request-id"))
				selected, _ := middleware2.GetBillingGroupSelectionFromContext(c)
				require.Equal(t, int64(1), selected.Group.ID)
				require.EqualValues(t, 1, atomic.LoadInt32(&slots.releaseUserCalled))
				require.GreaterOrEqual(t, atomic.LoadInt32(&slots.releaseAccountCalled), int32(inferences))
			})
		}
	}
}

func TestOpenAISiwcCandidateIsolationReleasesExcludedSelection(t *testing.T) {
	c, _, _ := newBillingGroupFailoverTestContext(t)
	first := siwcHandlerAccount(1, 1)
	excluded := map[int64]struct{}{}
	require.True(t, admitOpenAISiwcCandidate(c, &service.AccountSelectionResult{Account: &first}, service.OpenAISiwcResponsesRequest, nil, excluded))
	var released int
	candidate := &service.Account{ID: 2, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}
	selection := &service.AccountSelectionResult{Account: candidate, Acquired: true, ReleaseFunc: func() { released++ }}
	require.False(t, admitOpenAISiwcCandidate(c, selection, service.OpenAISiwcResponsesRequest, nil, excluded))
	require.Equal(t, 1, released)
	require.Contains(t, excluded, int64(2))
	copied := c.Copy()
	copied.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), struct{}{}, true))
	require.False(t, service.OpenAISiwcFailoverAllowed(copied, candidate))
	require.True(t, service.OpenAISiwcFailoverAllowed(copied, &first))
}

func TestOpenAISiwcFailoverRejectsQualificationAndFundingChanges(t *testing.T) {
	for _, mode := range []service.OpenAISiwcRequestMode{service.OpenAISiwcResponsesRequest, service.OpenAISiwcChatRequest, service.OpenAISiwcMessagesRequest, service.OpenAISiwcWebSocketRequest} {
		t.Run(string(mode), func(t *testing.T) {
			c, _, key := newBillingGroupFailoverTestContext(t)
			service.MarkOpenAISiwcRequest(c, mode, nil)
			var validated bool
			require.False(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, nil, billingGroupTestUpstreamFailure(), false, false, func(*service.APIKey, *service.UserSubscription) error { validated = true; return nil }))
			require.False(t, validated)
			require.Equal(t, int64(1), key.Group.ID)
			require.False(t, tryYieldCompositePlatform(c, billingGroupTestUpstreamFailure(), false, false, false))
			for _, code := range []string{"OPENAI_SIWC_SCOPE_INSUFFICIENT", "OPENAI_SIWC_REFRESH_NOT_CONFIGURED", "OPENAI_SIWC_ACCOUNT_COOLDOWN"} {
				require.False(t, openAISiwcFailureMayRetry(c, &service.UpstreamFailoverError{StatusCode: 503, Cause: &service.OpenAISiwcProtocolError{StatusCode: 503, Code: code, Retryable: true}}))
			}
			require.True(t, openAISiwcFailureMayRetry(c, &service.UpstreamFailoverError{StatusCode: 503, Cause: &service.OpenAISiwcProtocolError{StatusCode: 503, Code: "subscription_sharing_usage_unavailable", Retryable: true}}))
		})
	}
}

func TestOpenAISiwcWSTurnKeyAdmissionRechecksState(t *testing.T) {
	repo := newWSGroupPricingAPIKeyRepoStub(1)
	keyService := newWSGroupPricingAPIKeyService(repo)
	key, err := keyService.GetByKey(context.Background(), wsGroupPricingKey)
	require.NoError(t, err)
	_, err = revalidateOpenAISiwcWSKey(context.Background(), keyService, key)
	require.NoError(t, err)
	require.NoError(t, repo.adminUpdate(keyService, func(key *service.APIKey, _ *service.Group) { key.Status = service.StatusAPIKeyDisabled }))
	_, err = revalidateOpenAISiwcWSKey(context.Background(), keyService, key)
	require.Error(t, err)
	require.NoError(t, repo.adminUpdate(keyService, func(key *service.APIKey, _ *service.Group) {
		key.Status = service.StatusAPIKeyActive
		key.User.Status = service.StatusDisabled
	}))
	_, err = revalidateOpenAISiwcWSKey(context.Background(), keyService, key)
	require.Error(t, err)
	require.NoError(t, repo.adminUpdate(keyService, func(key *service.APIKey, group *service.Group) {
		key.User.Status = service.StatusActive
		group.Status = service.StatusDisabled
	}))
	_, err = revalidateOpenAISiwcWSKey(context.Background(), keyService, key)
	require.Error(t, err)
}

func TestOpenAISiwcFailoverExhaustedPreservesPublicErrorContract(t *testing.T) {
	for _, endpoint := range []string{"responses", "chat", "messages"} {
		for _, streamStarted := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/committed=%t", endpoint, streamStarted), func(t *testing.T) {
				c, w, _ := newBillingGroupFailoverTestContext(t)
				path := "/v1/responses"
				mode := service.OpenAISiwcResponsesRequest
				if endpoint == "chat" {
					path = "/v1/chat/completions"
					mode = service.OpenAISiwcChatRequest
				} else if endpoint == "messages" {
					path = "/v1/messages"
					mode = service.OpenAISiwcMessagesRequest
				}
				c.Request = httptest.NewRequest(http.MethodPost, path, nil)
				service.MarkOpenAISiwcRequest(c, mode, nil)
				if streamStarted {
					c.Header("Content-Type", "text/event-stream")
					_, _ = c.Writer.WriteString(": keepalive\n\n")
					c.Writer.Flush()
				}
				failure := &service.UpstreamFailoverError{Origin: service.GatewayFailureOriginUpstream, StatusCode: 503, ResponseHeaders: http.Header{"X-Request-Id": {"req_siwc_final"}, "Retry-After": {"2"}}, Cause: &service.OpenAISiwcProtocolError{StatusCode: 503, Type: "upstream_error", Code: "subscription_sharing_usage_unavailable", Param: "model", RequestID: "req_siwc_final", Message: "SIWC temporarily unavailable", Retryable: true}}
				h := &OpenAIGatewayHandler{}
				if endpoint == "messages" {
					h.handleAnthropicFailoverExhausted(c, failure, true)
				} else {
					h.handleFailoverExhausted(c, failure, true)
				}
				if !streamStarted {
					require.Equal(t, 503, w.Code)
					require.Equal(t, "req_siwc_final", w.Header().Get("x-request-id"))
					require.Empty(t, w.Header().Get("Retry-After"))
					require.Equal(t, "subscription_sharing_usage_unavailable", gjson.GetBytes(w.Body.Bytes(), "error.code").String())
					require.Equal(t, "model", gjson.GetBytes(w.Body.Bytes(), "error.param").String())
				} else {
					require.Equal(t, 200, w.Code)
					require.Contains(t, w.Body.String(), "subscription_sharing_usage_unavailable")
					require.Contains(t, w.Body.String(), `"param":"model"`)
					require.Contains(t, w.Body.String(), "req_siwc_final")
					if endpoint == "responses" {
						require.Contains(t, w.Body.String(), "event: response.failed")
						require.NotContains(t, w.Body.String(), "response.completed")
					}
				}
			})
		}
	}
	t.Run("upstream_429_applies_retry_after_cap", func(t *testing.T) {
		c, w, _ := newBillingGroupFailoverTestContext(t)
		service.MarkOpenAISiwcRequest(c, service.OpenAISiwcResponsesRequest, nil)
		failure := &service.UpstreamFailoverError{
			Origin:          service.GatewayFailureOriginUpstream,
			StatusCode:      http.StatusTooManyRequests,
			ResponseHeaders: http.Header{"Retry-After": {"30"}},
			Cause: &service.OpenAISiwcProtocolError{
				StatusCode: http.StatusTooManyRequests,
				Type:       "rate_limit_error",
				Code:       "rate_limit_exceeded",
				Message:    "SIWC rate limit exceeded",
			},
		}
		h := &OpenAIGatewayHandler{cfg: &config.Config{}}
		h.cfg.Gateway.RetryAfterMaxSeconds = 7
		h.handleFailoverExhausted(c, failure, false)
		require.Equal(t, http.StatusTooManyRequests, w.Code)
		require.Equal(t, "7", w.Result().Header.Get("Retry-After"))
		require.Equal(t, "rate_limit_exceeded", gjson.GetBytes(w.Body.Bytes(), "error.code").String())
	})
	for _, messages := range []bool{false, true} {
		t.Run(fmt.Sprintf("ordinary_provider/messages=%t", messages), func(t *testing.T) {
			c, w, _ := newBillingGroupFailoverTestContext(t)
			failure := &service.UpstreamFailoverError{Origin: service.GatewayFailureOriginUpstream, StatusCode: 503, ResponseBody: []byte(`{"error":{"message":"ordinary provider unavailable"}}`)}
			h := &OpenAIGatewayHandler{}
			if messages {
				h.handleAnthropicFailoverExhausted(c, failure, false)
			} else {
				h.handleFailoverExhausted(c, failure, false)
			}
			require.Equal(t, 502, w.Code)
		})
	}
}

func TestOpenAISiwcTokenCountRoutesUseLocalEstimate(t *testing.T) {
	for _, protocol := range []string{"responses", "messages"} {
		for _, kind := range []string{"siwc", "codex", "api_key"} {
			t.Run(protocol+"/"+kind, func(t *testing.T) {
				account := siwcHandlerAccount(2201, 1)
				account.Credentials["model_mapping"] = map[string]any{"gpt-4o-mini": "gpt-4o-mini"}
				account.Extra[service.OpenAISiwcModelCatalogExtraKey] = service.OpenAISiwcModelCatalogSnapshot{Version: 1, CredentialEpoch: service.OpenAISiwcCredentialEpoch(&account), SyncedAt: time.Now().UTC().Format(time.RFC3339), Models: []string{"gpt-4o-mini"}}
				if kind != "siwc" {
					account.ParentAccountID = nil
					account.UpstreamProtocol = service.UpstreamProtocolDefault
				}
				if kind == "codex" {
					account.Credentials = map[string]any{"access_token": "synthetic-codex-at", "refresh_token": "synthetic-codex-rt", "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "model_mapping": map[string]any{"gpt-4o-mini": "gpt-4o-mini"}}
					account.Extra = nil
				} else if kind == "api_key" {
					account.Type = service.AccountTypeAPIKey
					account.Credentials = map[string]any{"api_key": "synthetic-api-key", "model_mapping": map[string]any{"gpt-4o-mini": "gpt-4o-mini"}}
					account.Extra = nil
				}
				require.True(t, account.IsSchedulable())
				require.True(t, account.IsModelSupported("gpt-4o-mini"))
				repo := &siwcHandlerAccountRepo{openAIHandlerAccountRepoStub: &openAIHandlerAccountRepoStub{accounts: []service.Account{account}}, revisions: map[int64]int64{}}
				provider := service.NewOpenAITokenProvider(repo, nil, nil)
				if kind == "siwc" {
					require.NoError(t, service.ValidateOpenAISiwcInferenceAccount(&account))
					ticket, err := provider.GetSIWCAuthSnapshot(context.Background(), &account)
					require.NoError(t, err)
					require.Equal(t, "synthetic-siwc-at", ticket.AccessToken)
				}
				upstream := &openAIHandlerHTTPUpstreamStub{statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"application/json"}}, body: `{"object":"response.input_tokens","input_tokens":73}`}
				cfg := &config.Config{}
				user := &service.User{ID: 2203, Status: service.StatusActive, Balance: 100, Concurrency: 1}
				userRepo := openAIHandlerUserRepoStub{user: user}
				slots := &concurrencyCacheMock{acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil }, acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil }}
				concurrency := service.NewConcurrencyService(slots)
				billing := service.NewBillingCacheService(nil, userRepo, nil, nil, nil, nil, cfg)
				t.Cleanup(billing.Stop)
				usage := &openAIHandlerUsageLogRepoStub{}
				settlement := &openAIHandlerUsageBillingRepoStub{}
				gateway := service.NewOpenAIGatewayService(repo, usage, settlement, userRepo, nil, nil, nil, cfg, nil, concurrency, service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, provider, nil, nil, nil)
				h := NewOpenAIGatewayHandler(gateway, concurrency, billing, &service.APIKeyService{}, cfg)
				group := &service.Group{ID: 1, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, RateMultiplier: 1, AllowMessagesDispatch: true}
				key := &service.APIKey{ID: 2202, UserID: 2203, Status: service.StatusActive, GroupID: &group.ID, Group: group, User: user}
				path, body := "/v1/responses/input_tokens", `{"model":"gpt-4o-mini","input":"Count this local sentence."}`
				if protocol == "messages" {
					path, body = "/v1/messages/count_tokens", `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Count this local sentence."}],"max_tokens":16}`
				}
				var selected int64
				router := gin.New()
				router.Use(func(c *gin.Context) {
					c.Set(string(middleware2.ContextKeyAPIKey), key)
					c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: key.User.ID, Concurrency: 1})
					c.Next()
				})
				router.POST(path, func(c *gin.Context) {
					if protocol == "messages" {
						h.CountTokens(c)
					} else {
						h.ResponsesInputTokens(c)
					}
					selected = c.GetInt64(opsAccountIDKey)
				})
				request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				request.Header.Set("Content-Type", "application/json")
				response := httptest.NewRecorder()
				router.ServeHTTP(response, request)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Equal(t, account.ID, selected, "the route must select the eligible account before counting")
				require.Greater(t, gjson.GetBytes(response.Body.Bytes(), "input_tokens").Int(), int64(0))
				if protocol == "responses" {
					require.Equal(t, "response.input_tokens", gjson.GetBytes(response.Body.Bytes(), "object").String())
				}
				if kind == "siwc" {
					require.Equal(t, "local-estimate", response.Header().Get("X-Sub2api-Token-Count-Source"))
					require.Empty(t, upstream.requests, "SIWC token counting must not invoke any HTTP transport, including model discovery")
				} else {
					require.Empty(t, response.Header().Get("X-Sub2api-Token-Count-Source"))
					require.Equal(t, int64(73), gjson.GetBytes(response.Body.Bytes(), "input_tokens").Int())
					require.Len(t, upstream.requests, 1)
					require.Equal(t, "https://api.openai.com/v1/responses/input_tokens", upstream.requests[0].URL.String())
				}
				require.Zero(t, usage.snapshot().calls, "token count requests must not create inference usage")
				require.Zero(t, settlement.calls, "local token estimates must not be charged")
				require.Equal(t, float64(100), user.Balance)
				require.Zero(t, key.QuotaUsed)
			})
		}
	}
}

func TestRestoreOpenAISiwcInputKeepsToolHistory(t *testing.T) {
	original := []byte(`{"model":"public","input":[{"type":"function_call_output","namespace":"agent","name":"browser_info","output":"original context"}]}`)
	normalized, changed := normalizeCodexUntrustedContext(original)
	require.True(t, changed)
	restored := restoreOpenAISiwcInput(normalized, original)
	require.JSONEq(t, gjson.GetBytes(original, "input").Raw, gjson.GetBytes(restored, "input").Raw)
}
