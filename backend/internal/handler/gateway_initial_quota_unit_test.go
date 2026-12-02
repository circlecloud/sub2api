//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const gatewayQuotaGeminiSSE = "data: " + `{"responseId":"quota-response","candidates":[{"content":{"role":"model","parts":[{"text":"quota test content"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":7}}` + "\n\n"

const gatewayQuotaAntigravitySSE = "data: " + `{"response":{"responseId":"quota-response","candidates":[{"content":{"role":"model","parts":[{"text":"quota test content"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":7}}}` + "\n\n"

type gatewayQuotaUpstream struct {
	service.HTTPUpstream
	responses      []*http.Response
	calls          int
	beforeResponse func(int)
}

func (u *gatewayQuotaUpstream) Do(*http.Request, string, int64, int) (*http.Response, error) {
	if u.calls >= len(u.responses) {
		return nil, errors.New("quota test exhausted mock responses")
	}
	response := u.responses[u.calls]
	u.calls++
	if u.beforeResponse != nil {
		u.beforeResponse(u.calls)
	}
	return response, nil
}

func (u *gatewayQuotaUpstream) DoWithTLS(r *http.Request, proxy string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(r, proxy, accountID, concurrency)
}

func gatewayQuotaResponse(contentType, body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{contentType}, "X-Request-Id": []string{"quota-test"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func newGatewayQuotaHandler(t *testing.T, groupPlatform string, account *service.Account, upstream *gatewayQuotaUpstream, usageRepos ...*openAIWSUsageHandlerUsageLogRepoStub) (*GatewayHandler, *service.APIKey) {
	t.Helper()
	cfg := &config.Config{RunMode: config.RunModeSimple}
	group := &service.Group{ID: 9400, Hydrated: true, Platform: groupPlatform, Status: service.StatusActive, RateMultiplier: 1}
	account.ID = 9401
	account.Status = service.StatusActive
	account.Schedulable = true
	account.Concurrency = 1
	account.AccountGroups = []service.AccountGroup{{AccountID: account.ID, GroupID: group.ID}}
	account.GroupIDs = []int64{group.ID}
	snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: []*service.Account{account}}, nil, nil, nil, nil)
	groupRepo := &fakeGroupRepo{group: group}
	usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 16)}
	if len(usageRepos) > 0 {
		usageRepo = usageRepos[0]
	}
	billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	settings := service.NewSettingService(&opsErrorLoggerSettingRepoStub{}, cfg)
	rateLimit := service.NewRateLimitService(nil, nil, cfg, nil, nil)
	gw := service.NewGatewayService(
		nil, groupRepo, usageRepo, &compatStreamUsageBillingRepo{}, nil, nil, nil, nil, cfg,
		snapshot, nil, service.NewBillingService(cfg, nil), rateLimit, nil, nil, upstream,
		&service.DeferredService{}, nil, nil, nil, nil, settings, nil, nil, nil, nil, nil, nil,
	)
	ag := service.NewAntigravityGatewayService(nil, nil, snapshot, service.NewAntigravityTokenProvider(nil, nil, nil), nil, upstream, settings, nil)
	h := &GatewayHandler{
		gatewayService: gw, billingCacheService: billingCache, cfg: cfg, settingService: settings,
		antigravityGatewayService: ag,
		geminiCompatService:       service.NewGeminiMessagesCompatService(nil, groupRepo, nil, snapshot, nil, nil, upstream, ag, cfg, nil),
		concurrencyHelper:         NewConcurrencyHelper(service.NewConcurrencyService(&fakeConcurrencyCache{}), SSEPingFormatClaude, 0),
		maxAccountSwitches:        1, maxAccountSwitchesGemini: 1,
	}
	apiKey := &service.APIKey{
		ID: 9402, UserID: 9403, GroupID: &group.ID, Group: group, Status: service.StatusActive,
		User: &service.User{ID: 9403, Balance: 50, Concurrency: 10},
	}
	return h, apiKey
}

func serveGatewayQuotaHandler(t *testing.T, h *GatewayHandler, key *service.APIKey, endpoint, model, userAgent string, setups ...func(*gin.Context)) (*httptest.ResponseRecorder, *gin.Context) {
	t.Helper()
	body := `{"model":"` + model + `","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hello"}]}`
	path := "/v1/" + endpoint
	if endpoint == "responses" {
		body = `{"model":"` + model + `","stream":true,"input":"hello"}`
	}
	if endpoint == "native" || endpoint == "native_json" || endpoint == "native_antigravity" {
		body = `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`
		path = "/v1beta/models/" + model + ":streamGenerateContent"
		if endpoint != "native_json" {
			path += "?alt=sse"
		}
		if endpoint == "native_antigravity" {
			path = "/antigravity" + path
		}
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	c.Request.Header.Set("User-Agent", userAgent)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, key.Group))
	if endpoint == "native_antigravity" {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.ForcePlatform, service.PlatformAntigravity))
		c.Set(string(middleware.ContextKeyForcePlatform), service.PlatformAntigravity)
	}
	c.Set(string(middleware.ContextKeyAPIKey), key)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID, Concurrency: 10})
	for _, setup := range setups {
		setup(c)
	}
	original := c.Writer
	switch endpoint {
	case "messages":
		h.Messages(c)
	case "responses":
		h.Responses(c)
	case "chat/completions":
		h.ChatCompletions(c)
	default:
		c.Params = gin.Params{{Key: "modelAction", Value: "/" + model + ":streamGenerateContent"}}
		h.GeminiV1BetaModels(c)
	}
	if failedWriter, ok := c.Writer.(*gatewayInitialQuotaFailedWriter); ok {
		require.Same(t, original, failedWriter.ResponseWriter, "failed prefixes retain only the terminal write guard")
	} else {
		require.Same(t, original, c.Writer, "each Forward restores its downstream writer")
	}
	return rec, c
}

func gatewayQuotaAccount(platform string) *service.Account {
	account := &service.Account{Platform: platform, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key"}}
	if platform == service.PlatformAntigravity {
		account.Type = service.AccountTypeOAuth
		account.Credentials = map[string]any{
			"access_token": "test-token", "expires_at": time.Now().Add(time.Hour).Format(time.RFC3339), "project_id": "quota-project",
			"model_mapping": map[string]any{"claude-sonnet-4-5": "claude-sonnet-4-5", "gemini-2.5-flash": "gemini-2.5-flash"},
		}
		account.Extra = map[string]any{"mixed_scheduling": true}
	}
	return account
}

func requireGatewayQuotaBeforeBusiness(t *testing.T, rec *httptest.ResponseRecorder, marker string) {
	t.Helper()
	body := rec.Body.String()
	require.Equal(t, http.StatusOK, rec.Code, body)
	require.Equal(t, 1, strings.Count(body, "event: quotaBalanceEvent\n"), body)
	require.True(t, strings.HasPrefix(body, "event: quotaBalanceEvent\n"), body)
	require.Contains(t, body, `"quotaBalance":"$50.00"`)
	require.Contains(t, body, marker)
}

func TestGatewayMessages_UsageTimingSnapshotBeforeAsyncSubmission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name        string
		platform    string
		partial     bool
		passthrough bool
	}{
		{name: "anthropic", platform: service.PlatformAnthropic},
		{name: "anthropic_partial", platform: service.PlatformAnthropic, partial: true},
		{name: "passthrough", platform: service.PlatformAnthropic, passthrough: true},
		{name: "passthrough_partial", platform: service.PlatformAnthropic, partial: true, passthrough: true},
		{name: "gemini", platform: service.PlatformGemini},
		{name: "antigravity", platform: service.PlatformAntigravity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model, responseBody := "claude-sonnet-4-5", compatStreamUsagePartialStream+compatStreamUsageCompletion
			if tc.partial {
				responseBody = compatStreamUsagePartialStream
			} else if tc.platform == service.PlatformGemini {
				model, responseBody = "gemini-2.5-flash", gatewayQuotaGeminiSSE
			} else if tc.platform == service.PlatformAntigravity {
				responseBody = gatewayQuotaAntigravitySSE
			}
			account := gatewayQuotaAccount(tc.platform)
			if tc.passthrough {
				account.Extra = map[string]any{"anthropic_passthrough": true}
			}
			upstream := &gatewayQuotaUpstream{responses: []*http.Response{gatewayQuotaResponse("text/event-stream", responseBody)}}
			usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 2)}
			h, key := newGatewayQuotaHandler(t, tc.platform, account, upstream, usageRepo)
			pool := service.NewUsageRecordWorkerPoolWithOptions(service.UsageRecordWorkerPoolOptions{WorkerCount: 1, QueueSize: 4, TaskTimeout: time.Minute})
			h.usageRecordWorkerPool = pool
			started, release := make(chan struct{}), make(chan struct{})
			released := false
			t.Cleanup(func() {
				if !released {
					close(release)
				}
				pool.Stop()
			})
			require.Equal(t, service.UsageRecordSubmitModeEnqueued, pool.Submit(func(ctx context.Context) {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
				}
			}))
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("usage worker did not start")
			}
			rec, c := serveGatewayQuotaHandler(t, h, key, "messages", model, "NarraFork/1.0", func(c *gin.Context) {
				c.Set(service.OpsFirstByteLatencyMsKey, int64(0))
				c.Set(service.OpsStreamFirstEventLatencyMsKey, int64(0))
				c.Set(service.OpsGatewayPrepareLatencyMsKey, int64(9999))
				c.Set(service.OpsUpstreamLatencyMsKey, int64(9999))
			})
			require.Equal(t, 1, upstream.calls, rec.Body.String())
			authMs, ok := getContextInt64(c, service.OpsAuthLatencyMsKey)
			require.True(t, ok)
			routingMs, ok := getContextInt64(c, service.OpsRoutingLatencyMsKey)
			require.True(t, ok)
			for _, key := range []string{service.OpsAuthLatencyMsKey, service.OpsRoutingLatencyMsKey, service.OpsFirstByteLatencyMsKey, service.OpsTimeToFirstTokenMsKey, service.OpsStreamFirstEventLatencyMsKey} {
				c.Set(key, int64(9999))
			}
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.RequestedPublicModel, "reused-context-model"))
			close(release)
			released = true
			select {
			case usage := <-usageRepo.created:
				require.Equal(t, model, usage.RequestedModel, "the worker must not read the reused Gin context")
				require.NotNil(t, usage.AuthLatencyMs)
				require.Equal(t, int(authMs), *usage.AuthLatencyMs)
				require.NotNil(t, usage.RoutingLatencyMs)
				require.Equal(t, int(routingMs), *usage.RoutingLatencyMs)
				require.NotNil(t, usage.FirstByteMs)
				require.Less(t, *usage.FirstByteMs, 9999)
				require.NotNil(t, usage.FirstTokenMs)
				require.Less(t, *usage.FirstTokenMs, 9999)
				require.NotNil(t, usage.StreamFirstEventMs)
				require.Less(t, *usage.StreamFirstEventMs, 9999)
				require.Nil(t, usage.GatewayPrepareLatencyMs)
				require.Nil(t, usage.UpstreamLatencyMs)
			case <-time.After(5 * time.Second):
				t.Fatalf("usage was not recorded: %s", rec.Body.String())
			}
		})
	}
}

func TestGatewayMessages_RoutingTimingUsesFirstAttempt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := gatewayQuotaAccount(service.PlatformAnthropic)
	account.Credentials["pool_mode"] = true
	account.Credentials["pool_mode_retry_count"] = 1
	failure := gatewayQuotaResponse("application/json", `{"error":{"message":"temporarily unavailable"}}`)
	failure.StatusCode = http.StatusServiceUnavailable
	upstream := &gatewayQuotaUpstream{responses: []*http.Response{
		failure, gatewayQuotaResponse("text/event-stream", compatStreamUsagePartialStream+compatStreamUsageCompletion),
	}}
	usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 2)}
	h, key := newGatewayQuotaHandler(t, service.PlatformAnthropic, account, upstream, usageRepo)
	var firstRoutingMs int64
	rec, _ := serveGatewayQuotaHandler(t, h, key, "messages", "claude-sonnet-4-5", "NarraFork/1.0", func(c *gin.Context) {
		upstream.beforeResponse = func(attempt int) {
			routingMs, ok := getContextInt64(c, service.OpsRoutingLatencyMsKey)
			require.True(t, ok, "routing must be captured before forwarding")
			if attempt == 1 {
				firstRoutingMs = routingMs
				time.Sleep(5 * time.Millisecond)
			} else {
				require.Equal(t, firstRoutingMs, routingMs, "a retry must not add upstream time to routing")
			}
		}
	})
	require.Equal(t, 2, upstream.calls, rec.Body.String())
	requireGatewayQuotaBeforeBusiness(t, rec, "event: message_stop")
	select {
	case usage := <-usageRepo.created:
		require.NotNil(t, usage.RoutingLatencyMs)
		require.Equal(t, int(firstRoutingMs), *usage.RoutingLatencyMs)
	case <-time.After(5 * time.Second):
		t.Fatal("successful retry usage was not recorded")
	}
}

func TestGatewayInitialQuotaHandlers_CompatibilityPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, platform := range []string{service.PlatformAnthropic, service.PlatformAntigravity, service.PlatformGemini} {
		for _, endpoint := range []string{"messages", "responses", "chat/completions"} {
			if platform == service.PlatformGemini && endpoint == "responses" {
				continue
			}
			t.Run(platform+"/"+endpoint, func(t *testing.T) {
				model := "claude-sonnet-4-5"
				response := gatewayQuotaResponse("text/event-stream", compatStreamUsagePartialStream+compatStreamUsageCompletion)
				if platform == service.PlatformGemini {
					model = "gemini-2.5-flash"
					response = gatewayQuotaResponse("text/event-stream", gatewayQuotaGeminiSSE)
				} else if platform == service.PlatformAntigravity {
					response = gatewayQuotaResponse("text/event-stream", gatewayQuotaAntigravitySSE)
				}
				upstream := &gatewayQuotaUpstream{responses: []*http.Response{response}}
				h, key := newGatewayQuotaHandler(t, platform, gatewayQuotaAccount(platform), upstream)
				rec, _ := serveGatewayQuotaHandler(t, h, key, endpoint, model, "NarraFork/1.0")
				terminal := "event: message_stop"
				if endpoint == "responses" {
					terminal = "event: response.completed"
				} else if endpoint == "chat/completions" {
					terminal = "[DONE]"
				}
				requireGatewayQuotaBeforeBusiness(t, rec, terminal)
				require.Equal(t, 1, upstream.calls)
			})
		}
	}
}

func TestGatewayInitialQuotaHandlers_PassthroughAndBedrock(t *testing.T) {
	for _, bedrock := range []bool{false, true} {
		name := "passthrough"
		if bedrock {
			name = "bedrock"
		}
		t.Run(name, func(t *testing.T) {
			account := gatewayQuotaAccount(service.PlatformAnthropic)
			response := gatewayQuotaResponse("text/event-stream", compatStreamUsagePartialStream+compatStreamUsageCompletion)
			if bedrock {
				account.Type = service.AccountTypeBedrock
				account.Credentials["auth_mode"] = "apikey"
				account.Credentials["region"] = "us-east-1"
				var body bytes.Buffer
				for _, frame := range strings.Split(compatStreamUsagePartialStream+compatStreamUsageCompletion, "\n\n") {
					for _, line := range strings.Split(frame, "\n") {
						if strings.HasPrefix(line, "data: ") {
							payload := `{"bytes":"` + base64.StdEncoding.EncodeToString([]byte(strings.TrimPrefix(line, "data: "))) + `"}`
							body.Write(gatewayHandlerKiroFrame("chunk", payload))
						}
					}
				}
				response = gatewayQuotaResponse("application/vnd.amazon.eventstream", body.String())
			} else {
				account.Extra = map[string]any{"anthropic_passthrough": true}
			}
			upstream := &gatewayQuotaUpstream{responses: []*http.Response{response}}
			h, key := newGatewayQuotaHandler(t, service.PlatformAnthropic, account, upstream)
			rec, _ := serveGatewayQuotaHandler(t, h, key, "messages", "claude-sonnet-4-5", "NarraFork/1.0")
			requireGatewayQuotaBeforeBusiness(t, rec, "event: message_stop")
			require.Equal(t, 1, upstream.calls)
		})
	}
}

func TestGatewayInitialQuotaHandlers_GeminiNativeFormats(t *testing.T) {
	for _, endpoint := range []string{"native", "native_json", "native_antigravity"} {
		t.Run(endpoint, func(t *testing.T) {
			platform := service.PlatformGemini
			response := gatewayQuotaResponse("text/event-stream", gatewayQuotaGeminiSSE)
			if endpoint == "native_json" {
				response = gatewayQuotaResponse("application/json", `[{"candidates":[{"content":{"parts":[{"text":"quota test content"}]}}]}]`)
			} else if endpoint == "native_antigravity" {
				platform = service.PlatformAntigravity
				response = gatewayQuotaResponse("text/event-stream", gatewayQuotaAntigravitySSE)
			}
			upstream := &gatewayQuotaUpstream{responses: []*http.Response{response}}
			h, key := newGatewayQuotaHandler(t, service.PlatformGemini, gatewayQuotaAccount(platform), upstream)
			rec, _ := serveGatewayQuotaHandler(t, h, key, endpoint, "gemini-2.5-flash", "NarraFork/1.0")
			if endpoint == "native_json" {
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				require.NotContains(t, rec.Body.String(), "quotaBalanceEvent")
				require.JSONEq(t, `[{"candidates":[{"content":{"parts":[{"text":"quota test content"}]}}]}]`, rec.Body.String())
			} else {
				requireGatewayQuotaBeforeBusiness(t, rec, "quota test content")
			}
			require.Equal(t, 1, upstream.calls)
		})
	}
}

func TestGatewayInitialQuotaHandlers_MessagesLocalStreams(t *testing.T) {
	for _, platform := range []string{service.PlatformAnthropic, service.PlatformGemini} {
		for _, userAgent := range []string{"NarraFork/1.0", "plain browser"} {
			t.Run(platform+"/"+userAgent, func(t *testing.T) {
				account := gatewayQuotaAccount(platform)
				account.Credentials["intercept_warmup_requests"] = true
				upstream := &gatewayQuotaUpstream{}
				h, key := newGatewayQuotaHandler(t, platform, account, upstream)
				model := "claude-sonnet-4-5"
				if platform == service.PlatformGemini {
					model = "gemini-2.5-flash"
				}
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				body := `{"model":"` + model + `","stream":true,"max_tokens":64,"messages":[{"role":"user","content":[{"type":"text","text":"Warmup"}]}]}`
				c.Request = httptest.NewRequest(http.MethodPost, EndpointMessages, strings.NewReader(body))
				c.Request.Header.Set("User-Agent", userAgent)
				c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, key.Group))
				c.Set(string(middleware.ContextKeyAPIKey), key)
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID, Concurrency: 10})
				original := c.Writer
				h.Messages(c)
				require.Same(t, original, c.Writer)
				require.Zero(t, upstream.calls)
				if userAgent == "NarraFork/1.0" {
					requireGatewayQuotaBeforeBusiness(t, rec, "event: message_stop")
				} else {
					require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
					require.NotContains(t, rec.Body.String(), "quotaBalanceEvent")
					require.Contains(t, rec.Body.String(), "event: message_stop")
				}
			})
		}
	}
}

func TestGatewayInitialQuotaHandlers_RetryVisibility(t *testing.T) {
	for _, endpoint := range []string{"responses", "chat/completions"} {
		for _, partial := range []bool{false, true} {
			name := endpoint + "/before_body"
			if partial {
				name = endpoint + "/after_business"
			}
			t.Run(name, func(t *testing.T) {
				account := gatewayQuotaAccount(service.PlatformAnthropic)
				account.Credentials["pool_mode"] = true
				account.Credentials["pool_mode_retry_count"] = 1
				failure := gatewayQuotaResponse("application/json", `{"error":{"message":"temporarily unavailable"}}`)
				failure.StatusCode = http.StatusServiceUnavailable
				if partial {
					failure = gatewayQuotaResponse("text/event-stream", compatStreamUsagePartialStream+"event: error\ndata: "+`{"type":"error","error":{"type":"overloaded_error","message":"overloaded"}}`+"\n\n")
				}
				upstream := &gatewayQuotaUpstream{responses: []*http.Response{
					failure, gatewayQuotaResponse("text/event-stream", compatStreamUsagePartialStream+compatStreamUsageCompletion),
				}}
				h, key := newGatewayQuotaHandler(t, service.PlatformAnthropic, account, upstream)
				rec, _ := serveGatewayQuotaHandler(t, h, key, endpoint, "claude-sonnet-4-5", "NarraFork/1.0")
				require.Equal(t, 1, strings.Count(rec.Body.String(), "event: quotaBalanceEvent\n"), rec.Body.String())
				if partial {
					require.Equal(t, 1, upstream.calls, "business output must not be replayed")
				} else {
					require.Equal(t, 2, upstream.calls, "an unwritten failure must leave retry admission unchanged")
					terminal := "[DONE]"
					if endpoint == "responses" {
						terminal = "event: response.completed"
					}
					requireGatewayQuotaBeforeBusiness(t, rec, terminal)
				}
			})
		}
	}
}

func TestGatewayInitialQuotaHandlers_BillingGroupRetryUsesCurrentSubscription(t *testing.T) {
	account := gatewayQuotaAccount(service.PlatformAnthropic)
	failure := gatewayQuotaResponse("application/json", `{"error":{"message":"temporarily unavailable"}}`)
	failure.StatusCode = http.StatusServiceUnavailable
	upstream := &gatewayQuotaUpstream{responses: []*http.Response{
		failure, gatewayQuotaResponse("text/event-stream", compatStreamUsagePartialStream+compatStreamUsageCompletion),
	}}
	h, key := newGatewayQuotaHandler(t, service.PlatformAnthropic, account, upstream)
	// Exhaust this group's single attempt immediately. A 503 with an account
	// switch budget otherwise enters the existing same-group capacity backoff.
	h.maxAccountSwitches = 0
	second := key.Group
	first := &service.Group{ID: 9399, Name: "初始请求组", Hydrated: true, Status: service.StatusActive, Platform: service.PlatformAnthropic, SubscriptionType: service.SubscriptionTypeStandard}
	account.AccountGroups = append(account.AccountGroups, service.AccountGroup{AccountID: account.ID, GroupID: first.ID})
	account.GroupIDs = append(account.GroupIDs, first.ID)
	key.Group, key.GroupID = first, &first.ID
	key.GroupRoute = &service.APIKeyGroupRoute{Groups: []*service.Group{first, second}}
	limit := 100.0
	payGroup := &service.Group{ID: 9499, Name: "跨组付款订阅", SubscriptionType: service.SubscriptionTypeSubscription, DailyLimitUSD: &limit}
	window := time.Now().Add(-time.Hour)
	subscription := &service.UserSubscription{ID: 9450, UserID: key.UserID, GroupID: payGroup.ID, Group: payGroup, DailyUsageUSD: 25, DailyWindowStart: &window, ExpiresAt: time.Now().Add(time.Hour)}
	initial := &service.APIKeyGroupSelection{Group: first, SortOrder: 0}
	next := &service.APIKeyGroupSelection{Group: second, Subscription: subscription, SortOrder: 1}
	rec, c := serveGatewayQuotaHandler(t, h, key, "responses", "claude-sonnet-4-5", "NarraFork/1.0", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyBillingGroupSelection), initial)
		c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{initial, next})
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, 2, upstream.calls, "the failed first group must be retried through the next billing candidate")
	currentKey, _ := middleware.GetAPIKeyFromContext(c)
	currentSub, _ := middleware.GetSubscriptionFromContext(c)
	require.Equal(t, second.ID, *currentKey.GroupID)
	require.Same(t, subscription, currentSub)
	require.Equal(t, 1, strings.Count(rec.Body.String(), "event: quotaBalanceEvent\n"))
	require.True(t, strings.HasPrefix(rec.Body.String(), "event: quotaBalanceEvent\n"))
	require.Contains(t, rec.Body.String(), `"quotaBalance":"$75.00"`)
	require.Contains(t, rec.Body.String(), "跨组付款订阅")
	require.Contains(t, rec.Body.String(), "event: response.completed")
}

type gatewayQuotaFailOnceWriter struct {
	gin.ResponseWriter
	calls, limit int
}

func (w *gatewayQuotaFailOnceWriter) Write(data []byte) (int, error) {
	return w.WriteString(string(data))
}
func (w *gatewayQuotaFailOnceWriter) WriteString(data string) (int, error) {
	w.calls++
	if w.calls == 1 {
		n, _ := w.ResponseWriter.WriteString(data[:w.limit])
		return n, io.ErrShortWrite
	}
	return w.ResponseWriter.WriteString(data)
}

func TestGatewayInitialQuotaHandlers_KiroPrefixWriteFailureStopsFallback(t *testing.T) {
	for _, limit := range []int{0, 5} {
		t.Run(strconv.Itoa(limit)+"_bytes", func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
				_, _ = w.Write(gatewayHandlerKiroEventStream(
					gatewayHandlerKiroFrame("assistantResponseEvent", `{"content":"quota test content"}`),
					gatewayHandlerKiroFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":12,"outputTokens":7}}`),
				))
			}))
			defer upstream.Close()
			group := &service.Group{ID: 9400, Hydrated: true, Platform: service.PlatformKiro, Status: service.StatusActive}
			account := service.Account{
				ID: 9401, Platform: service.PlatformKiro, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 1,
				Credentials:   map[string]any{"access_token": "test-token", "expires_at": time.Now().Add(time.Hour).Format(time.RFC3339)},
				AccountGroups: []service.AccountGroup{{AccountID: 9401, GroupID: group.ID}}, GroupIDs: []int64{group.ID},
			}
			h, cleanup := newGatewayHandlerForKiroTest(t, group, account, upstream.URL, &openAIHandlerUsageLogRepoStub{})
			defer cleanup()
			h.settingService = service.NewSettingService(&opsErrorLoggerSettingRepoStub{}, &config.Config{})
			key := &service.APIKey{ID: 9402, UserID: 9403, GroupID: &group.ID, Group: group, User: &service.User{ID: 9403, Balance: 50}}
			var fault *gatewayQuotaFailOnceWriter
			rec, c := serveGatewayQuotaHandler(t, h, key, "messages", "claude-sonnet-4.6", "NarraFork/1.0", func(c *gin.Context) {
				fault = &gatewayQuotaFailOnceWriter{ResponseWriter: c.Writer, limit: limit}
				c.Writer = fault
			})
			require.Equal(t, "event: quotaBalanceEvent\n"[:limit], rec.Body.String())
			require.Equal(t, limit, c.Writer.Size())
			require.Equal(t, 1, fault.calls, "handler fallback must not write after a damaged quota prefix")
			n, err := c.Writer.WriteString("event: error\ndata: {}\n\n")
			require.Zero(t, n)
			require.ErrorIs(t, err, io.ErrShortWrite)
			require.Equal(t, 1, fault.calls)
		})
	}
}

func TestGatewayInitialQuotaHandlers_KiroCompatibilityPaths(t *testing.T) {
	for _, endpoint := range []string{"messages", "responses", "chat/completions"} {
		t.Run(endpoint, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
				_, _ = w.Write(gatewayHandlerKiroEventStream(
					gatewayHandlerKiroFrame("assistantResponseEvent", `{"content":"quota test content"}`),
					gatewayHandlerKiroFrame("meteringEvent", `{"usage":2.5}`),
					gatewayHandlerKiroFrame("messageMetadataEvent", `{"tokenUsage":{"inputTokens":12,"outputTokens":7}}`),
				))
			}))
			defer upstream.Close()
			group := &service.Group{ID: 9400, Hydrated: true, Platform: service.PlatformKiro, Status: service.StatusActive, RateMultiplier: 1}
			account := service.Account{
				ID: 9401, Platform: service.PlatformKiro, Type: service.AccountTypeOAuth,
				Status: service.StatusActive, Schedulable: true, Concurrency: 1,
				Credentials:   map[string]any{"access_token": "test-token", "expires_at": time.Now().Add(time.Hour).Format(time.RFC3339)},
				AccountGroups: []service.AccountGroup{{AccountID: 9401, GroupID: group.ID}}, GroupIDs: []int64{group.ID},
			}
			h, cleanup := newGatewayHandlerForKiroTest(t, group, account, upstream.URL, &openAIHandlerUsageLogRepoStub{})
			defer cleanup()
			h.settingService = service.NewSettingService(&opsErrorLoggerSettingRepoStub{}, &config.Config{})
			key := &service.APIKey{ID: 9402, UserID: 9403, GroupID: &group.ID, Group: group, User: &service.User{ID: 9403, Balance: 50}}
			rec, _ := serveGatewayQuotaHandler(t, h, key, endpoint, "claude-sonnet-4.6", "NarraFork/1.0")
			requireGatewayQuotaBeforeBusiness(t, rec, "quota test content")
		})
	}
}
