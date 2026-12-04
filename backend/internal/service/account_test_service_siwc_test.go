//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Each fixture owns its repository and local HTTP server.
type siwcProbeTestRepo struct {
	AccountRepository
	mu           sync.Mutex
	accounts     map[int64]*Account
	beforeLookup func(context.Context, int64)
	healthWrites atomic.Int32
}

func newSIWCProbeTestRepo(accounts ...*Account) *siwcProbeTestRepo {
	r := &siwcProbeTestRepo{accounts: make(map[int64]*Account)}
	for id, account := range siwcRuntimeTestAccounts(accounts...) {
		r.accounts[id] = intelligenceSnapshotAccount(account)
	}
	return r
}
func (r *siwcProbeTestRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if r.beforeLookup != nil {
		r.beforeLookup(ctx, id)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.accounts[id] == nil {
		return nil, ErrAccountNotFound
	}
	return intelligenceSnapshotAccount(r.accounts[id]), nil
}
func (r *siwcProbeTestRepo) GetByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	accounts := make([]*Account, 0, len(ids))
	for _, id := range ids {
		if account := r.accounts[id]; account != nil {
			accounts = append(accounts, intelligenceSnapshotAccount(account))
		}
	}
	return accounts, nil
}
func (r *siwcProbeTestRepo) mutate(id int64, update func(*Account)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	update(r.accounts[id])
}
func (r *siwcProbeTestRepo) UpdateOpenAISIWCCredentialsIfUnchanged(_ context.Context, id int64, expected map[string]any, proxy *int64, credentials map[string]any) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	account := r.accounts[id]
	if account == nil || !reflect.DeepEqual(account.Credentials, expected) || !reflect.DeepEqual(account.ProxyID, proxy) {
		return false, nil
	}
	account.Credentials = maps.Clone(credentials)
	return true, nil
}
func (r *siwcProbeTestRepo) SetError(context.Context, int64, string) error {
	r.healthWrites.Add(1)
	return nil
}
func (r *siwcProbeTestRepo) SetRateLimited(context.Context, int64, time.Time) error {
	r.healthWrites.Add(1)
	return nil
}
func (r *siwcProbeTestRepo) ClearRateLimit(context.Context, int64) error {
	r.healthWrites.Add(1)
	return nil
}
func (r *siwcProbeTestRepo) SetTempUnschedulable(context.Context, int64, time.Time, string) error {
	r.healthWrites.Add(1)
	return nil
}
func (r *siwcProbeTestRepo) UpdateExtra(context.Context, int64, map[string]any) error {
	r.healthWrites.Add(1)
	return nil
}

type siwcProbeTestRequest struct {
	url    string
	header http.Header
	body   []byte
	budget *proberequest.Budget
}
type siwcProbeTestHTTP struct {
	t        *testing.T
	client   *http.Client
	local    *url.URL
	mu       sync.Mutex
	requests []siwcProbeTestRequest
}

func (u *siwcProbeTestHTTP) Do(request *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	if request.Method != http.MethodPost || request.URL.Path == "/v1/models" {
		u.t.Errorf("unexpected upstream request %s %s", request.Method, request.URL.Path)
		return nil, fmt.Errorf("unexpected upstream request for %s", request.URL.Path)
	}
	var body []byte
	if request.GetBody != nil {
		reader, err := request.GetBody()
		if err != nil {
			return nil, err
		}
		body, err = io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			return nil, err
		}
	}
	u.mu.Lock()
	u.requests = append(u.requests, siwcProbeTestRequest{
		url: request.URL.String(), header: request.Header.Clone(), body: body, budget: proberequest.FromContext(request.Context()),
	})
	u.mu.Unlock()
	wire := request.Clone(request.Context())
	wire.URL.Scheme, wire.URL.Host = u.local.Scheme, u.local.Host
	return proberequest.Client(u.client, request.Context()).Do(wire)
}
func (u *siwcProbeTestHTTP) DoWithTLS(request *http.Request, proxy string, id int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(request, proxy, id, concurrency)
}
func (u *siwcProbeTestHTTP) inferenceRequests() []siwcProbeTestRequest {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.requests)
}
func newSIWCProbeTestService(t *testing.T, repo *siwcProbeTestRepo, handler http.HandlerFunc) (*AccountTestService, *siwcProbeTestHTTP) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	local, err := url.Parse(server.URL)
	require.NoError(t, err)
	upstream := &siwcProbeTestHTTP{t: t, client: server.Client(), local: local}
	provider := &OpenAITokenProvider{accountRepo: repo}
	settings := siwcTestModelSettings("siwc-text")
	gateway := &OpenAIGatewayService{cfg: &config.Config{}, accountRepo: repo, openAITokenProvider: provider, httpUpstream: upstream, settingService: settings}
	return &AccountTestService{cfg: &config.Config{}, accountRepo: repo, openAITokenProvider: provider, openaiGatewayService: gateway, httpUpstream: upstream, settingService: settings}, upstream
}
func siwcProbeTestAccount(id int64) *Account {
	account := siwcInferenceAccount(id)
	account.Schedulable, account.Concurrency = false, 1
	maps.Copy(account.Credentials, map[string]any{
		"client_id": fmt.Sprintf("fixture-siwc-client-%d", id), "ext_agent_host_id": "fixture-host", "verified_subject": fmt.Sprintf("fixture-subject-%d", id),
		"access_token": fmt.Sprintf("fixture-siwc-token-%d", id), "refresh_token": "fixture-refresh",
		"base_url": "https://private.invalid/backend-api/codex", "chatgpt_account_id": "private-account", "user_agent": "codex-private-client", "header_override_enabled": true,
		"header_overrides": map[string]any{"Cookie": "private-cookie", "Originator": "codex", "ChatGPT-Account-Id": "private-account", "Authorization": "Bearer forbidden", "X-Codex-Turn-State": "private-state"},
	})
	return account
}
func siwcProbeTestCompleted(text string) string {
	raw, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp-siwc", "model": "siwc-text", "status": "completed", "output": []any{map[string]any{"id": "msg-siwc", "type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": text}}}}}})
	return "data: " + string(raw) + "\n\n"
}
func runSIWCProbeAccountTest(service *AccountTestService, ctx context.Context, id int64, model, mode string) (string, error) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/account-test", nil).WithContext(ctx)
	c.Request.Header.Set("Cookie", "caller-cookie")
	c.Request.Header.Set("Authorization", "Bearer caller-secret")
	c.Request.Header.Set("X-Client-Request-Id", "trace.safe_1")
	err := service.TestAccountConnection(c, id, model, "a test prompt", mode)
	return recorder.Body.String(), err
}
func assertSIWCProbeWire(t *testing.T, request siwcProbeTestRequest, token, model string) {
	t.Helper()
	require.Equal(t, OpenAISiwcResponsesURL, request.url)
	require.Equal(t, "Bearer "+token, request.header.Get("Authorization"))
	require.Equal(t, "text/event-stream", request.header.Get("Accept"))
	for _, key := range []string{"Cookie", "ChatGPT-Account-Id", "ChatGPT-User-Id", "Originator", "OpenAI-Beta", "Session_Id", "Conversation_Id", "X-Codex-Turn-State"} {
		require.Empty(t, request.header.Values(key), key)
	}
	require.Equal(t, model, gjson.GetBytes(request.body, "model").String())
	require.True(t, gjson.GetBytes(request.body, "stream").Bool())
	require.False(t, gjson.GetBytes(request.body, "store").Bool())
	require.True(t, gjson.GetBytes(request.body, "store").Exists())
	require.True(t, gjson.GetBytes(request.body, "input").IsArray())
	for _, key := range []string{"previous_response_id", "max_output_tokens", "max_tokens", "max_completion_tokens", "temperature", "top_p", "seed", "client_metadata", "session_id", "conversation_id"} {
		require.False(t, gjson.GetBytes(request.body, key).Exists(), key)
	}
}

func TestSIWCAccountTestSingleBatchScheduledPublicProtocol(t *testing.T) {
	a, b := siwcProbeTestAccount(501), siwcProbeTestAccount(502)
	repo := newSIWCProbeTestRepo(a, b)
	var sends atomic.Int32
	service, upstream := newSIWCProbeTestService(t, repo, func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		require.Equal(t, "/v1/responses", r.URL.Path)
		require.Equal(t, "api.openai.com", r.Host)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, siwcProbeTestCompleted("ready"))
	})
	body, err := runSIWCProbeAccountTest(service, t.Context(), a.ID, "", AccountTestModeDefault)
	require.NoError(t, err)
	require.Contains(t, body, `"success":true`)
	// Bulk UI operations invoke the same account endpoint once per selected row.
	for _, account := range []*Account{a, b} {
		body, err = runSIWCProbeAccountTest(service, t.Context(), account.ID, "siwc-text", AccountTestModeDefault)
		require.NoError(t, err)
		require.Contains(t, body, `"success":true`)
	}
	result, err := service.RunTestBackground(t.Context(), b.ID, "")
	require.NoError(t, err)
	require.Equal(t, "success", result.Status)
	require.Equal(t, "ready", result.ResponseText)
	require.EqualValues(t, 4, sends.Load())
	requests := upstream.inferenceRequests()
	require.Len(t, requests, 4)
	for i, request := range requests {
		token := a.GetCredential("access_token")
		if i >= 2 {
			token = b.GetCredential("access_token")
		}
		assertSIWCProbeWire(t, request, token, "siwc-text")
		require.NotNil(t, request.budget)
		require.Equal(t, 1, request.budget.Used())
		require.Equal(t, 1, request.budget.Limit())
	}
	require.Zero(t, repo.healthWrites.Load())
	stored, err := repo.GetByID(t.Context(), a.ID)
	require.NoError(t, err)
	require.False(t, stored.Schedulable)
}

func TestSIWCAccountTestPickerUsesParentPlanAndChildMapping(t *testing.T) {
	a, b := siwcProbeTestAccount(511), siwcProbeTestAccount(512)
	a.Credentials["plan_type"] = "free"
	b.Credentials["plan_type"] = "plus"
	a.Credentials["model_mapping"] = map[string]any{"z-first-alias": "z-first", "a-second": "a-second"}
	b.Credentials["model_mapping"] = map[string]any{"free-alias": "free-model", "paid-alias": "z-first"}
	repo := newSIWCProbeTestRepo(a, b)
	repo.mutate(*a.ParentAccountID, func(parent *Account) { parent.Credentials["plan_type"] = "plus" })
	repo.mutate(*b.ParentAccountID, func(parent *Account) { parent.Credentials["plan_type"] = "free" })
	service, upstream := newSIWCProbeTestService(t, repo, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected inference %s", r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	})
	require.NoError(t, service.settingService.settingRepo.SetMultiple(t.Context(), map[string]string{
		SettingKeyOpenAISIWCPaidModelIDs: `["z-first", "a-second"]`,
		SettingKeyOpenAISIWCFreeModelIDs: `["free-model"]`,
	}))
	models, err := service.FetchOpenAIAccountModels(t.Context(), a)
	require.NoError(t, err)
	require.Equal(t, []string{"z-first-alias", "a-second"}, pickerModelIDs(models))
	require.Equal(t, "z-first-alias", models[0].DisplayName)
	require.Equal(t, "a-second", models[1].DisplayName)
	other, err := service.FetchOpenAIAccountModels(t.Context(), b)
	require.NoError(t, err)
	require.Equal(t, []string{"free-alias"}, pickerModelIDs(other))
	body, err := runSIWCProbeAccountTest(service, t.Context(), b.ID, "paid-alias", AccountTestModeDefault)
	require.Error(t, err)
	require.Contains(t, body, "OPENAI_SIWC_MODEL_NOT_AVAILABLE")
	require.Empty(t, upstream.inferenceRequests())
}

func TestSIWCAccountTestRejectsIneligibleAndUnsupportedModes(t *testing.T) {
	for _, tc := range []struct{ name, field, value, mode, code string }{
		{"pending", "siwc_authorization_status", "pending", AccountTestModeDefault, "AUTHORIZATION_REQUIRED"},
		{"revoked", "siwc_authorization_status", "revoked", AccountTestModeDefault, "REVOKED"},
		{"unknown", "siwc_authorization_status", "unknown", AccountTestModeDefault, "AUTHORIZATION_UNKNOWN"},
		{"scope", "scope", "openid profile", AccountTestModeDefault, "SCOPE_INSUFFICIENT"},
		{"identity", "verified_issuer", "https://untrusted.invalid", AccountTestModeDefault, "IDENTITY_UNVERIFIED"},
		{"compact", "", "", AccountTestModeCompact, "subscription_sharing_unsupported_capability"},
		{"images", "", "", AccountTestModeImage, "subscription_sharing_unsupported_capability"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := siwcProbeTestAccount(521)
			if tc.field != "" {
				account.Credentials[tc.field] = tc.value
			}
			service, upstream := newSIWCProbeTestService(t, newSIWCProbeTestRepo(account), func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("unexpected upstream %s", r.URL.Path)
				w.WriteHeader(500)
			})
			body, err := runSIWCProbeAccountTest(service, t.Context(), account.ID, "siwc-text", tc.mode)
			require.Error(t, err)
			require.Contains(t, body, tc.code)
			require.Empty(t, upstream.inferenceRequests())
		})
	}
}

func TestSIWCAccountTestStrictTextTerminal(t *testing.T) {
	for _, tc := range []struct {
		name, body, contentType string
		success                 bool
	}{
		{"completed", siwcProbeTestCompleted("ready"), "text/event-stream", true},
		{"content type omitted", siwcProbeTestCompleted("ready"), "", true},
		{"done", `data: {"type":"response.done","response":{"status":"completed","output":[]}}` + "\n\n", "text/event-stream", false},
		{"missing status", `data: {"type":"response.completed","response":{"output":[]}}` + "\n\n", "text/event-stream", false},
		{"DONE", "data: [DONE]\n\n", "text/event-stream", false},
		{"EOF", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n", "text/event-stream", false},
		{"empty", siwcProbeTestCompleted("  "), "text/event-stream", false},
		{"tool only", `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","name":"tool","call_id":"c","arguments":"{}"}]}}` + "\n\n", "text/event-stream", false},
		{"failed", `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"subscription_sharing_usage_limit_exceeded","message":"limited"}}}` + "\n\n", "text/event-stream", false},
		{"response error before completed", "data: {\"type\":\"response.error\",\"error\":{\"message\":\"failed\"}}\n\n" + siwcProbeTestCompleted("ready"), "text/event-stream", false},
		{"response cancelled before completed", "data: {\"type\":\"response.cancelled\",\"response\":{\"status\":\"cancelled\"}}\n\n" + siwcProbeTestCompleted("ready"), "text/event-stream", false},
		{"wrong content type", siwcProbeTestCompleted("ready"), "application/json", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := siwcProbeTestAccount(531)
			repo := newSIWCProbeTestRepo(account)
			service, upstream := newSIWCProbeTestService(t, repo, func(w http.ResponseWriter, r *http.Request) {
				if tc.contentType != "" {
					w.Header().Set("Content-Type", tc.contentType)
				} else {
					w.Header()["Content-Type"] = nil
				}
				_, _ = io.WriteString(w, tc.body)
			})
			body, err := runSIWCProbeAccountTest(service, t.Context(), account.ID, "siwc-text", AccountTestModeDefault)
			if tc.success {
				require.NoError(t, err)
				require.Contains(t, body, `"success":true`)
			} else {
				require.Error(t, err)
				require.NotContains(t, body, `"success":true`)
			}
			scheduled, scheduledErr := service.RunTestBackground(t.Context(), account.ID, "siwc-text")
			require.NoError(t, scheduledErr)
			if tc.success {
				require.Equal(t, "success", scheduled.Status)
			} else {
				require.Equal(t, "failed", scheduled.Status)
			}
			require.Len(t, upstream.inferenceRequests(), 2)
			require.Zero(t, repo.healthWrites.Load())
		})
	}
}

func TestSIWCAccountTestRechecksAuthorizationBeforeInference(t *testing.T) {
	account := siwcProbeTestAccount(541)
	repo := newSIWCProbeTestRepo(account)
	var revoked bool
	repo.beforeLookup = func(ctx context.Context, id int64) {
		// The final check runs with the inference budget after request preparation.
		if id == account.ID && proberequest.Enabled(ctx) && !revoked {
			revoked = true
			repo.mutate(id, func(a *Account) { a.Credentials["siwc_authorization_status"] = "revoked" })
		}
	}
	service, upstream := newSIWCProbeTestService(t, repo, func(w http.ResponseWriter, r *http.Request) {
		t.Error("revoked bearer reached inference")
		w.WriteHeader(http.StatusInternalServerError)
	})
	body, err := runSIWCProbeAccountTest(service, t.Context(), account.ID, "siwc-text", AccountTestModeDefault)
	require.True(t, revoked)
	require.Error(t, err)
	require.Contains(t, body, "OPENAI_SIWC_REVOKED")
	require.Empty(t, upstream.inferenceRequests())
}

type siwcProbeOwnedCache struct {
	GeminiTokenCache
	acquired, released atomic.Int32
	onAcquire          func()
}

func (c *siwcProbeOwnedCache) AcquireOwnedRefreshLock(context.Context, string, string, time.Duration) (bool, error) {
	if c.onAcquire != nil {
		c.onAcquire()
	}
	c.acquired.Add(1)
	return true, nil
}
func (c *siwcProbeOwnedCache) ReleaseOwnedRefreshLock(context.Context, string, string) error {
	c.released.Add(1)
	return nil
}
func (*siwcProbeOwnedCache) DeleteAccessToken(context.Context, string) error { return nil }

type siwcProbeRefreshExecutor struct{ calls atomic.Int32 }

func (*siwcProbeRefreshExecutor) CanRefresh(a *Account) bool {
	return a.IsOpenAISiwc() && a.GetCredential("refresh_token") != ""
}
func (*siwcProbeRefreshExecutor) NeedsRefresh(a *Account, window time.Duration) bool {
	expires := a.GetCredentialAsTime("expires_at")
	return expires == nil || !time.Now().Add(window).Before(*expires)
}
func (*siwcProbeRefreshExecutor) CacheKey(a *Account) string {
	return fmt.Sprintf("fixture-siwc:%d", a.ID)
}
func (e *siwcProbeRefreshExecutor) Refresh(_ context.Context, a *Account) (map[string]any, error) {
	e.calls.Add(1)
	credentials := maps.Clone(a.Credentials)
	credentials["access_token"] = "fixture-rotated-token"
	credentials["expires_at"] = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	return credentials, nil
}
func TestSIWCAccountTestRefreshesExpiredCredentialBeforeInference(t *testing.T) {
	account := siwcProbeTestAccount(551)
	account.Credentials["expires_at"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	repo := newSIWCProbeTestRepo(account)
	service, upstream := newSIWCProbeTestService(t, repo, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer fixture-rotated-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, siwcProbeTestCompleted("refreshed"))
	})
	cache := &siwcProbeOwnedCache{}
	executor := &siwcProbeRefreshExecutor{}
	service.openAITokenProvider.refreshAPI = NewOAuthRefreshAPI(repo, cache)
	service.openAITokenProvider.executor = executor
	body, err := runSIWCProbeAccountTest(service, t.Context(), account.ID, "siwc-text", AccountTestModeDefault)
	require.NoError(t, err)
	require.Contains(t, body, `"success":true`)
	require.EqualValues(t, 1, executor.calls.Load())
	require.EqualValues(t, 1, cache.acquired.Load())
	require.EqualValues(t, 1, cache.released.Load())
	require.Len(t, upstream.inferenceRequests(), 1)
	stored, err := repo.GetByID(t.Context(), account.ID)
	require.NoError(t, err)
	require.False(t, stored.Schedulable)
}
