//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const compositeHandlersPublicModel = "public-failover-model"

type compositeHandlersConcurrency struct {
	fakeConcurrencyCache
	users, accounts            atomic.Int64
	userAcquires, userReleases atomic.Int64
}

func (c *compositeHandlersConcurrency) AcquireUserSlot(context.Context, int64, int, string) (bool, error) {
	c.users.Add(1)
	c.userAcquires.Add(1)
	return true, nil
}

func (c *compositeHandlersConcurrency) ReleaseUserSlot(context.Context, int64, string) error {
	c.users.Add(-1)
	c.userReleases.Add(1)
	return nil
}

func (c *compositeHandlersConcurrency) AcquireAccountSlot(context.Context, int64, int, string) (bool, error) {
	c.accounts.Add(1)
	return true, nil
}

func (c *compositeHandlersConcurrency) ReleaseAccountSlot(context.Context, int64, string) error {
	c.accounts.Add(-1)
	return nil
}

type compositeHandlersRouteRepo struct {
	service.CompositeModelRouteRepository
	routes []service.CompositeModelRoute
}

func (r *compositeHandlersRouteRepo) ListByGroup(_ context.Context, groupID int64, _ bool) ([]service.CompositeModelRoute, error) {
	var routes []service.CompositeModelRoute
	for _, route := range r.routes {
		if route.GroupID == groupID {
			routes = append(routes, route)
		}
	}
	return routes, nil
}

type compositeHandlersGroupRepo struct {
	*fakeGroupRepo
	groups map[int64]*service.Group
}

func (r *compositeHandlersGroupRepo) GetByID(ctx context.Context, id int64) (*service.Group, error) {
	if group := r.groups[id]; group != nil {
		return group, nil
	}
	return r.fakeGroupRepo.GetByID(ctx, id)
}

func (r *compositeHandlersGroupRepo) GetByIDLite(ctx context.Context, id int64) (*service.Group, error) {
	return r.GetByID(ctx, id)
}

type compositeHandlersFixture struct {
	gateway     *GatewayHandler
	openai      *OpenAIGatewayHandler
	key         *service.APIKey
	resolver    *service.CompositeRouteResolver
	upstream    *openAIHandlerHTTPUpstreamStub
	concurrency *compositeHandlersConcurrency
	usage       *openAIWSUsageHandlerUsageLogRepoStub
	platforms   map[int64]string
	accounts    map[int64]*service.Account
	groups      map[int64]*service.Group
	routes      *compositeHandlersRouteRepo
	stream      bool
	body        string
}

func compositeHandlersModel(platform string) string {
	switch platform {
	case service.PlatformOpenAI:
		return "gpt-5.1"
	case service.PlatformGemini, service.PlatformAntigravity:
		return "gemini-2.5-flash"
	default:
		return "claude-sonnet-4-5"
	}
}

func newCompositeHandlersFixture(t *testing.T, order []string, omitFirst bool, sticky ...*openAIHandlerStickyCacheStub) *compositeHandlersFixture {
	t.Helper()
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	group := &service.Group{ID: 98300, Hydrated: true, Platform: service.PlatformComposite, Status: service.StatusActive, RateMultiplier: 1, AllowMessagesDispatch: true}
	fixture := &compositeHandlersFixture{
		platforms:   make(map[int64]string),
		accounts:    make(map[int64]*service.Account),
		groups:      map[int64]*service.Group{group.ID: group},
		upstream:    &openAIHandlerHTTPUpstreamStub{},
		concurrency: &compositeHandlersConcurrency{},
		usage:       &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 16)},
	}
	var accounts []service.Account
	var snapshots []*service.Account
	var routes []service.CompositeModelRoute
	for i, platform := range order {
		id := int64(98301 + i)
		routes = append(routes, service.CompositeModelRoute{
			ID: id, GroupID: group.ID, Endpoint: service.CompositeRouteEndpointAny,
			PublicModel: compositeHandlersPublicModel, MatchType: service.CompositeRouteMatchExact,
			TargetPlatform: platform, UpstreamModel: compositeHandlersModel(platform), Priority: (i + 1) * 10, Enabled: true,
		})
		if omitFirst && i == 0 {
			continue
		}
		account := service.Account{
			ID: id, Platform: platform, Type: service.AccountTypeAPIKey, Status: service.StatusActive,
			Schedulable: true, Concurrency: 1, GroupIDs: []int64{group.ID},
			AccountGroups: []service.AccountGroup{{AccountID: id, GroupID: group.ID}},
			Credentials:   map[string]any{"api_key": "test-composite", "base_url": "https://upstream.example"},
		}
		if platform == service.PlatformOpenAI {
			account.Extra = map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}
		}
		if platform == service.PlatformAntigravity {
			account.Extra = map[string]any{"mixed_scheduling": true}
			account.Credentials["model_mapping"] = map[string]any{compositeHandlersModel(platform): compositeHandlersModel(platform)}
		}
		accounts = append(accounts, account)
		fixture.platforms[id] = platform
	}
	for i := range accounts {
		snapshots = append(snapshots, &accounts[i])
		fixture.accounts[accounts[i].ID] = &accounts[i]
	}
	fixture.routes = &compositeHandlersRouteRepo{routes: routes}
	fixture.resolver = service.NewCompositeRouteResolver(fixture.routes)
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	concurrency := service.NewConcurrencyService(fixture.concurrency)
	snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: snapshots}, nil, nil, nil, nil)
	groupRepo := &compositeHandlersGroupRepo{fakeGroupRepo: &fakeGroupRepo{group: group}, groups: fixture.groups}
	settings := service.NewSettingService(&opsErrorLoggerSettingRepoStub{}, cfg)
	rateLimit := service.NewRateLimitService(&openAIHandlerAccountRepoStub{accounts: accounts}, nil, cfg, nil, nil)
	var gatewayCache service.GatewayCache
	if len(sticky) > 0 {
		gatewayCache = sticky[0]
	}
	gateway := service.NewGatewayService(
		nil, groupRepo, fixture.usage, &compatStreamUsageBillingRepo{}, nil, nil, nil, gatewayCache, cfg,
		snapshot, concurrency, service.NewBillingService(cfg, nil), rateLimit, billing, nil, fixture.upstream,
		&service.DeferredService{}, nil, nil, nil, nil, settings, nil, nil, nil, fixture.resolver, nil, nil,
	)
	fixture.gateway = &GatewayHandler{
		gatewayService: gateway, billingCacheService: billing, cfg: cfg, settingService: settings,
		concurrencyHelper:   NewConcurrencyHelper(concurrency, SSEPingFormatClaude, 0),
		geminiCompatService: service.NewGeminiMessagesCompatService(nil, groupRepo, nil, snapshot, nil, rateLimit, fixture.upstream, nil, cfg, nil),
		maxAccountSwitches:  0, maxAccountSwitchesGemini: 0,
	}
	fixture.openai = newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, cfg, fixture.upstream, fixture.usage)
	fixture.openai.maxAccountSwitches = 0
	fixture.openai.concurrencyHelper = NewConcurrencyHelper(concurrency, SSEPingFormatComment, 0)
	fixture.key = &service.APIKey{
		ID: 98399, UserID: 1, GroupID: &group.ID, Group: group, Status: service.StatusActive,
		User: &service.User{ID: 1, Balance: 100, Concurrency: 1},
	}
	return fixture
}

func (f *compositeHandlersFixture) addBillingBackup(model string) (*service.Group, func(*gin.Context)) {
	group := &service.Group{ID: f.key.Group.ID + 1, Hydrated: true, Platform: service.PlatformComposite, Status: service.StatusActive, RateMultiplier: 1, AllowMessagesDispatch: true}
	f.groups[group.ID] = group
	f.routes.routes = append(f.routes.routes, service.CompositeModelRoute{
		ID: 98400, GroupID: group.ID, Endpoint: service.CompositeRouteEndpointAny,
		PublicModel: compositeHandlersPublicModel, MatchType: service.CompositeRouteMatchExact,
		TargetPlatform: service.PlatformAnthropic, UpstreamModel: model, Priority: 10, Enabled: true,
	})
	for _, account := range f.accounts {
		if account.Platform == service.PlatformAnthropic {
			account.GroupIDs = append(account.GroupIDs, group.ID)
			account.AccountGroups = append(account.AccountGroups, service.AccountGroup{AccountID: account.ID, GroupID: group.ID})
		}
	}
	f.key.GroupRoute = &service.APIKeyGroupRoute{Groups: []*service.Group{f.key.Group, group}}
	return group, func(c *gin.Context) {
		current, next := &service.APIKeyGroupSelection{Group: f.key.Group}, &service.APIKeyGroupSelection{Group: group}
		state := service.NewAPIKeyGroupRouteState(f.key.GroupRoute.Groups)
		state.SetSelectionAt(0, current)
		state.SetSelectionAt(1, next)
		c.Set(string(middleware.ContextKeyBillingGroupSelection), current)
		c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{current, next})
		c.Set(string(middleware.ContextKeyBillingGroupRouteState), state)
	}
}

func compositeHandlersResponse(req *http.Request, platform string) *http.Response {
	body, _ := io.ReadAll(req.Body)
	req.Body = io.NopCloser(strings.NewReader(string(body)))
	stream := gjson.GetBytes(body, "stream").Bool()
	contentType, payload := "application/json", ""
	switch platform {
	case service.PlatformAnthropic:
		payload = `{"id":"msg_composite_ok","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"composite success"}],"stop_reason":"end_turn","usage":{"input_tokens":12,"output_tokens":7}}`
		if stream {
			contentType, payload = "text/event-stream", strings.ReplaceAll(compatStreamUsagePartialStream+compatStreamUsageCompletion, "partial", "composite success")
		}
	case service.PlatformGemini, service.PlatformAntigravity:
		payload = `{"candidates":[{"content":{"role":"model","parts":[{"text":"composite success"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":7}}`
	default:
		payload = `{"id":"resp_composite_ok","object":"response","model":"gpt-5.1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"composite success"}]}],"usage":{"input_tokens":12,"output_tokens":7}}`
		if strings.Contains(req.URL.Path, "chat/completions") {
			payload = `{"id":"chat_composite_ok","object":"chat.completion","model":"gpt-5.1","choices":[{"index":0,"message":{"role":"assistant","content":"composite success"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":7,"total_tokens":19}}`
		} else if stream {
			contentType = "text/event-stream"
			payload = "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_composite_ok\"}}\n\n" +
				"data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"composite success\"}\n\n" +
				"data: {\"type\":\"response.completed\",\"response\":" + payload + "}\n\n"
		}
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {contentType}, "X-Request-Id": {"req_composite_ok"}}, Body: io.NopCloser(strings.NewReader(payload)), Request: req}
}

func (f *compositeHandlersFixture) serve(t *testing.T, endpoint, extra string, before func(*gin.Context)) (*httptest.ResponseRecorder, []string, []string) {
	t.Helper()
	body := `{"model":"` + compositeHandlersPublicModel + `","stream":false,"max_tokens":64,"messages":[{"role":"user","content":"hello"}]` + extra + `}`
	path := "/v1/" + endpoint
	if endpoint == service.CompositeRouteEndpointChatCompletions {
		path = "/v1/chat/completions"
	}
	if endpoint == service.CompositeRouteEndpointResponses {
		body = `{"model":"` + compositeHandlersPublicModel + `","stream":false,"input":"hello"` + extra + `}`
	} else if endpoint == service.CompositeRouteEndpointGemini {
		path = "/v1beta/models/" + compositeHandlersPublicModel + ":generateContent"
		body = `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]` + extra + `}`
	}
	if f.body != "" {
		body = f.body
	}
	if f.stream {
		body = strings.Replace(body, `"stream":false`, `"stream":true`, 1)
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, f.key.Group))
	if endpoint == service.CompositeRouteEndpointGemini {
		c.Params = gin.Params{{Key: "modelAction", Value: "/" + compositeHandlersPublicModel + ":generateContent"}}
	}
	c.Set(string(middleware.ContextKeyAPIKey), f.key)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: f.key.UserID, Concurrency: 1})
	c.Set(string(middleware.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: f.key.Group})
	c.Set(middleware.BillingGroupCompositeResolverKey, f.resolver)
	c.Set(middleware.BillingGroupCompositeEndpointKey, endpoint)
	if before != nil {
		before(c)
	}
	middleware.CaptureBillingGroupRequestModels(c)
	CaptureCompositePlatformRequest(c, endpoint, compositeHandlersPublicModel, []byte(body))
	var platforms, models []string
	DispatchCompositePlatform(c, f.resolver, func(c *gin.Context) {
		platform := effectiveAPIKeyPlatform(c, f.key)
		platforms = append(platforms, platform)
		model, ok := service.RequestedPublicModelFromContext(c.Request.Context())
		require.True(t, ok)
		require.Equal(t, compositeHandlersPublicModel, model)
		attempt, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		c.Request.Body = io.NopCloser(strings.NewReader(string(attempt)))
		model = gjson.GetBytes(attempt, "model").String()
		if endpoint == service.CompositeRouteEndpointGemini {
			model, _ = service.ResolvedUpstreamModelFromContext(c.Request.Context())
		}
		models = append(models, model)
		require.Zero(t, f.concurrency.users.Load(), "previous handler releases its user slot before redispatch")
		require.Zero(t, f.concurrency.accounts.Load(), "previous handler releases its account slot before redispatch")
		if endpoint == service.CompositeRouteEndpointGemini {
			f.gateway.GeminiV1BetaModels(c)
		} else if platform == service.PlatformOpenAI {
			switch endpoint {
			case service.CompositeRouteEndpointMessages:
				f.openai.Messages(c)
			case service.CompositeRouteEndpointChatCompletions:
				f.openai.ChatCompletions(c)
			default:
				f.openai.Responses(c)
			}
		} else {
			switch endpoint {
			case service.CompositeRouteEndpointMessages:
				f.gateway.Messages(c)
			case service.CompositeRouteEndpointChatCompletions:
				f.gateway.ChatCompletions(c)
			default:
				f.gateway.Responses(c)
			}
		}
	})
	require.Zero(t, f.concurrency.users.Load())
	require.Zero(t, f.concurrency.accounts.Load())
	require.Equal(t, f.concurrency.userAcquires.Load(), f.concurrency.userReleases.Load())
	return rec, platforms, models
}

func TestCompositePlatformFailover_RealTextHandlersBothDirections(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, endpoint := range []string{service.CompositeRouteEndpointMessages, service.CompositeRouteEndpointChatCompletions, service.CompositeRouteEndpointResponses} {
		for _, first := range []string{service.PlatformAnthropic, service.PlatformOpenAI} {
			for _, noAccounts := range []bool{false, true} {
				name := endpoint + "/" + first + "/forward_exhausted"
				if noAccounts {
					name = endpoint + "/" + first + "/no_accounts"
				}
				t.Run(name, func(t *testing.T) {
					second := service.PlatformOpenAI
					if first == service.PlatformOpenAI {
						second = service.PlatformAnthropic
					}
					f := newCompositeHandlersFixture(t, []string{first, second}, noAccounts)
					f.upstream.responder = func(req *http.Request, id int64) (*http.Response, error) {
						if f.platforms[id] == first {
							return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"type":"overloaded_error","message":"current platform exhausted"}}`)), Request: req}, nil
						}
						return compositeHandlersResponse(req, second), nil
					}
					rec, platforms, models := f.serve(t, endpoint, "", nil)
					require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
					require.Contains(t, rec.Body.String(), "composite success")
					require.Equal(t, []string{first, second}, platforms)
					require.Equal(t, []string{compositeHandlersModel(first), compositeHandlersModel(second)}, models)
					require.Equal(t, int64(2), f.concurrency.userAcquires.Load())
					for i, id := range f.upstream.accountIDs {
						require.Equal(t, compositeHandlersModel(f.platforms[id]), gjson.GetBytes(f.upstream.bodies[i], "model").String())
					}
					require.Len(t, f.usage.created, 1, "only the successful upstream contributes usage")
				})
			}
		}
	}
}

func TestCompositePlatformFailover_MessagesExhaustsPlatformsBeforeNextBillingGroup(t *testing.T) {
	for _, first := range []string{service.PlatformAnthropic, service.PlatformGemini} {
		t.Run(first, func(t *testing.T) {
			second := service.PlatformAnthropic
			if first == service.PlatformAnthropic {
				second = service.PlatformGemini
			}
			f := newCompositeHandlersFixture(t, []string{first, second}, false)
			const backupModel = "claude-haiku-4-5"
			backup, configure := f.addBillingBackup(backupModel)
			var upstreamModels []string
			f.upstream.responder = func(req *http.Request, id int64) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				req.Body = io.NopCloser(strings.NewReader(string(body)))
				model := gjson.GetBytes(body, "model").String()
				upstreamModels = append(upstreamModels, model)
				if model == backupModel {
					return compositeHandlersResponse(req, service.PlatformAnthropic), nil
				}
				return &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"type":"api_error","message":"current platform exhausted"}}`)), Request: req}, nil
			}
			var finalContext *gin.Context
			rec, platforms, models := f.serve(t, service.CompositeRouteEndpointMessages, "", func(c *gin.Context) {
				configure(c)
				finalContext = c
			})
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "composite success")
			require.Equal(t, []string{first, second, service.PlatformAnthropic}, platforms)
			require.Equal(t, []string{compositeHandlersModel(first), compositeHandlersModel(second), backupModel}, models)
			require.Len(t, f.upstream.accountIDs, 3)
			require.Equal(t, backupModel, upstreamModels[2])
			selected, ok := middleware.GetAPIKeyFromContext(finalContext)
			require.True(t, ok)
			require.Equal(t, backup.ID, *selected.GroupID)
			require.Len(t, f.usage.created, 1)
		})
	}
}

func TestCompositePlatformFailover_LastCompositeNoWaitPlanRebindsBillingGroup(t *testing.T) {
	// Successful scheduler selections normally carry an acquired slot or a wait
	// plan. Exercise the shared defensive no-plan cause with real group
	// validation, dispatcher rebinding and the next group's Messages handler.
	f := newCompositeHandlersFixture(t, []string{service.PlatformAnthropic}, false)
	const backupModel = "claude-haiku-4-5"
	backup, configure := f.addBillingBackup(backupModel)
	f.upstream.responder = func(req *http.Request, id int64) (*http.Response, error) {
		return compositeHandlersResponse(req, service.PlatformAnthropic), nil
	}
	body := `{"model":"` + compositeHandlersPublicModel + `","max_tokens":64,"messages":[{"role":"user","content":"hello"}]}`
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, f.key.Group))
	c.Set(string(middleware.ContextKeyAPIKey), f.key)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: f.key.UserID, Concurrency: 1})
	c.Set(middleware.BillingGroupCompositeResolverKey, f.resolver)
	c.Set(middleware.BillingGroupCompositeEndpointKey, service.CompositeRouteEndpointMessages)
	configure(c)
	middleware.CaptureBillingGroupRequestModels(c)
	CaptureCompositePlatformRequest(c, service.CompositeRouteEndpointMessages, compositeHandlersPublicModel, []byte(body))
	var groups []int64
	validations := 0
	DispatchCompositePlatform(c, f.resolver, func(c *gin.Context) {
		key, ok := middleware.GetAPIKeyFromContext(c)
		require.True(t, ok)
		groups = append(groups, *key.GroupID)
		if *key.GroupID == f.key.Group.ID {
			require.False(t, tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, false, false, false), "the current group has exhausted its platform candidates")
			cause := accountSlotUnavailableFailoverCause(c, key, false, false)
			require.ErrorIs(t, cause, service.ErrNoAvailableAccounts)
			subscription, _ := middleware.GetSubscriptionFromContext(c)
			recordCurrentBillingGroupAccountFailure(c, cause, false, false)
			require.True(t, tryAdvanceAPIKeyToNextBillingGroupValidated(c, &key, &subscription, cause, false, false, func(next *service.APIKey, sub *service.UserSubscription) error {
				validations++
				return f.gateway.billingCacheService.CheckBillingEligibility(c.Request.Context(), next.User, next, next.Group, sub, service.QuotaPlatform(c.Request.Context(), next))
			}))
			require.True(t, compositePlatformYieldPending(c))
			return
		}
		attempt, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		require.Equal(t, backupModel, gjson.GetBytes(attempt, "model").String())
		c.Request.Body = io.NopCloser(strings.NewReader(string(attempt)))
		f.gateway.Messages(c)
	})
	require.Equal(t, []int64{f.key.Group.ID, backup.ID}, groups)
	require.Equal(t, 1, validations)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "composite success")
	require.Len(t, f.upstream.accountIDs, 1)
	require.Len(t, f.usage.created, 1)
}

func TestAccountSlotUnavailableCauseKeepsUnscopedGroupSemantics(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	for _, platform := range []string{service.PlatformAnthropic, service.PlatformComposite} {
		cause := accountSlotUnavailableFailoverCause(c, &service.APIKey{Group: &service.Group{Platform: platform}}, false, false)
		require.NotErrorIs(t, cause, service.ErrNoAvailableAccounts)
		require.EqualError(t, cause, "account concurrency slot unavailable")
	}
}

func TestCompositePlatformFailover_GatewaySelectionExhaustedAfterAccountRetry(t *testing.T) {
	for _, endpoint := range []string{service.CompositeRouteEndpointMessages, service.CompositeRouteEndpointChatCompletions, service.CompositeRouteEndpointResponses} {
		t.Run(endpoint, func(t *testing.T) {
			f := newCompositeHandlersFixture(t, []string{service.PlatformAnthropic, service.PlatformOpenAI}, false)
			f.gateway.maxAccountSwitches = 1
			f.upstream.responder = func(req *http.Request, id int64) (*http.Response, error) {
				if f.platforms[id] == service.PlatformAnthropic {
					return &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"type":"api_error","message":"account exhausted"}}`)), Request: req}, nil
				}
				return compositeHandlersResponse(req, service.PlatformOpenAI), nil
			}
			rec, platforms, _ := f.serve(t, endpoint, "", nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "composite success")
			require.Equal(t, []string{service.PlatformAnthropic, service.PlatformOpenAI}, platforms)
			require.Equal(t, []int64{98301, 98302}, f.upstream.accountIDs)
		})
	}
}

func TestCompositePlatformFailover_GeminiMessagesBranchYieldsAfterBudget(t *testing.T) {
	f := newCompositeHandlersFixture(t, []string{service.PlatformGemini, service.PlatformOpenAI}, false)
	f.upstream.responder = func(req *http.Request, id int64) (*http.Response, error) {
		if f.platforms[id] == service.PlatformGemini {
			return &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":502,"message":"Gemini capacity exhausted","status":"UNAVAILABLE"}}`)), Request: req}, nil
		}
		return compositeHandlersResponse(req, service.PlatformOpenAI), nil
	}
	rec, platforms, models := f.serve(t, service.CompositeRouteEndpointMessages, "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "composite success")
	require.Equal(t, []string{service.PlatformGemini, service.PlatformOpenAI}, platforms)
	require.Equal(t, []string{"gemini-2.5-flash", "gpt-5.1"}, models)
}

func TestCompositePlatformFailover_RealGatewayRejectsCommittedAndBoundRequests(t *testing.T) {
	for _, endpoint := range []string{service.CompositeRouteEndpointMessages, service.CompositeRouteEndpointChatCompletions, service.CompositeRouteEndpointResponses} {
		for _, protection := range []string{"committed_keepalive", "bound_resource", "canceled"} {
			t.Run(endpoint+"/"+protection, func(t *testing.T) {
				f := newCompositeHandlersFixture(t, []string{service.PlatformAnthropic, service.PlatformOpenAI}, true)
				extra := ""
				if protection == "bound_resource" {
					extra = `,"previous_response_id":"resp_bound"`
				}
				rec, platforms, _ := f.serve(t, endpoint, extra, func(c *gin.Context) {
					if protection == "committed_keepalive" {
						_, err := c.Writer.WriteString(": keepalive\n\n")
						require.NoError(t, err)
					} else if protection == "canceled" {
						ctx, cancel := context.WithCancel(c.Request.Context())
						cancel()
						c.Request = c.Request.WithContext(ctx)
					}
				})
				if protection == "canceled" {
					require.Empty(t, platforms, "canceled body admission must stop before a terminal handler")
					require.Empty(t, rec.Body.String(), "canceled admission does not write a response body")
				} else {
					require.Equal(t, []string{service.PlatformAnthropic}, platforms)
				}
				require.Empty(t, f.upstream.accountIDs)
				if protection == "committed_keepalive" {
					require.Equal(t, 1, strings.Count(rec.Body.String(), ": keepalive"))
				}
			})
		}
	}
}

func TestCompositePlatformFailover_GatewayPartialUsageStopsReplay(t *testing.T) {
	for _, endpoint := range []string{service.CompositeRouteEndpointMessages, service.CompositeRouteEndpointChatCompletions, service.CompositeRouteEndpointResponses} {
		t.Run(endpoint, func(t *testing.T) {
			f := newCompositeHandlersFixture(t, []string{service.PlatformAnthropic, service.PlatformOpenAI}, false)
			f.stream = true
			f.upstream.responder = func(req *http.Request, id int64) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_composite_partial"}}, Body: io.NopCloser(strings.NewReader(compatStreamUsagePartialStream)), Request: req}, nil
			}
			rec, platforms, _ := f.serve(t, endpoint, "", nil)
			require.Equal(t, []string{service.PlatformAnthropic}, platforms)
			require.Equal(t, []int64{98301}, f.upstream.accountIDs)
			require.Contains(t, rec.Body.String(), "partial")
			require.Len(t, f.usage.created, 1, "the observed partial usage is recorded once")
		})
	}
}

func TestCompositePlatformFailover_GeminiNativeNoAccountUsesNextCompatibleCandidate(t *testing.T) {
	f := newCompositeHandlersFixture(t, []string{service.PlatformGemini, service.PlatformAntigravity}, true)
	// The backup must not be eligible for the first platform's existing mixed
	// scheduling, otherwise Gemini already has a usable Antigravity account.
	f.accounts[98302].Extra["mixed_scheduling"] = false
	f.upstream.responder = func(req *http.Request, id int64) (*http.Response, error) {
		return compositeHandlersResponse(req, f.platforms[id]), nil
	}
	rec, platforms, models := f.serve(t, service.CompositeRouteEndpointGemini, "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "composite success")
	require.Equal(t, []string{service.PlatformGemini, service.PlatformAntigravity}, platforms)
	require.Equal(t, []string{"gemini-2.5-flash", "gemini-2.5-flash"}, models)
}

func TestCompositePlatformFailover_GeminiPureThoughtSignatureStopsPlatformReplay(t *testing.T) {
	for _, field := range []string{"thoughtSignature", "thought_signature"} {
		t.Run(field, func(t *testing.T) {
			f := newCompositeHandlersFixture(t, []string{service.PlatformGemini, service.PlatformAntigravity}, true)
			f.accounts[98302].Extra["mixed_scheduling"] = false
			f.body = `{"contents":[{"role":"user","parts":[{"text":"hello","` + field + `":"account-bound-signature"}]}]}`
			rec, platforms, models := f.serve(t, service.CompositeRouteEndpointGemini, "", nil)
			require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
			require.Equal(t, []string{service.PlatformGemini}, platforms)
			require.Equal(t, []string{"gemini-2.5-flash"}, models)
			require.Empty(t, f.upstream.accountIDs)
			require.Empty(t, f.usage.created)
		})
	}
}

func TestCompositePlatformFailover_GeminiPureSignatureKeepsAccountSwitchCleanup(t *testing.T) {
	sticky := &openAIHandlerStickyCacheStub{accountID: 98301}
	f := newCompositeHandlersFixture(t, []string{service.PlatformGemini, service.PlatformGemini, service.PlatformAntigravity}, false, sticky)
	// Two accounts belong to one Gemini candidate; the second route is the
	// separate platform backup, not another copy of the Gemini candidate.
	f.routes.routes = []service.CompositeModelRoute{f.routes.routes[0], f.routes.routes[2]}
	f.accounts[98303].Extra["mixed_scheduling"] = false
	f.gateway.maxAccountSwitchesGemini = 1
	f.body = `{"contents":[{"role":"user","parts":[{"text":"hello","thoughtSignature":"account-bound-signature"}]}]}`
	f.upstream.responder = func(req *http.Request, id int64) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":502,"status":"UNAVAILABLE","message":"Gemini account exhausted"}}`)), Request: req}, nil
	}
	rec, platforms, _ := f.serve(t, service.CompositeRouteEndpointGemini, "", nil)
	require.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
	require.Equal(t, []string{service.PlatformGemini}, platforms)
	require.Equal(t, []int64{98301, 98302}, f.upstream.accountIDs)
	require.Contains(t, string(f.upstream.bodies[0]), "account-bound-signature")
	require.NotContains(t, string(f.upstream.bodies[1]), "account-bound-signature")
	require.Empty(t, f.usage.created)
}

func TestCompositePlatformFailover_GeminiCachedContentKeepsBoundAccountAndSignatures(t *testing.T) {
	upstream := &boundRetryUpstream{failures: 10}
	env := newBoundRetryEnv(t, upstream, http.StatusTooManyRequests)
	nextGroup := &service.Group{ID: env.group.ID + 1, Platform: service.PlatformComposite, Status: service.StatusActive, Hydrated: true}
	env.apiKey.GroupRoute = &service.APIKeyGroupRoute{Groups: []*service.Group{env.group, nextGroup}}
	const model = "gemini-2.5-pro"
	body := `{"cachedContent":"cachedContents/abc","contents":[{"role":"user","parts":[{"text":"hi","thoughtSignature":"bound-signature"}]}]}`
	resolver := service.NewCompositeRouteResolver(&gatewayModelsRouteRepoStub{routes: []service.CompositeModelRoute{
		{ID: 1, GroupID: nextGroup.ID, PublicModel: model, MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointGemini, TargetPlatform: service.PlatformGemini, UpstreamModel: model, Priority: 10, Enabled: true},
		{ID: 2, GroupID: nextGroup.ID, PublicModel: model, MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointGemini, TargetPlatform: service.PlatformAntigravity, UpstreamModel: model, Priority: 20, Enabled: true},
	}})
	visits := 0
	rec := env.serve(http.MethodPost, "/v1beta/models/"+model+":generateContent", body,
		gin.Params{{Key: "modelAction", Value: "/" + model + ":generateContent"}}, func(c *gin.Context) {
			c.Set(middleware.BillingGroupCompositeResolverKey, resolver)
			c.Set(middleware.BillingGroupCompositeEndpointKey, service.CompositeRouteEndpointGemini)
			current := &service.APIKeyGroupSelection{Group: env.group}
			next := &service.APIKeyGroupSelection{Group: nextGroup}
			state := service.NewAPIKeyGroupRouteState(env.apiKey.GroupRoute.Groups)
			state.SetSelectionAt(0, current)
			state.SetSelectionAt(1, next)
			c.Set(string(middleware.ContextKeyBillingGroupSelection), current)
			c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{current, next})
			c.Set(string(middleware.ContextKeyBillingGroupRouteState), state)
			CaptureCompositePlatformRequest(c, service.CompositeRouteEndpointGemini, model, []byte(body))
			DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
				visits++
				env.h.GeminiV1BetaModels(c)
			})
		})
	require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	require.Equal(t, 1, visits, "bound cached content never transfers to another platform")
	bodies := upstream.requestBodies()
	require.Len(t, bodies, 3, "the existing same-account retry budget remains intact")
	for _, attempt := range bodies {
		require.Contains(t, attempt, "cachedContents/up1")
		require.Contains(t, attempt, "bound-signature")
	}
}

func TestCompositeGeminiCatalogUsesFirstCompatibleCapabilities(t *testing.T) {
	for _, firstCompatible := range []string{service.PlatformGemini, service.PlatformAntigravity} {
		t.Run(firstCompatible, func(t *testing.T) {
			second := service.PlatformAntigravity
			if firstCompatible == service.PlatformAntigravity {
				second = service.PlatformGemini
			}
			f := newCompositeHandlersFixture(t, []string{service.PlatformOpenAI, firstCompatible, second}, false)
			c, _ := geminiCandidateModelsContext(f.key, []*service.APIKeyGroupSelection{{Group: f.key.Group}}, "")
			c.Set(middleware.BillingGroupCompositeResolverKey, f.resolver)
			res := &service.UpstreamHTTPResult{StatusCode: http.StatusOK, Headers: make(http.Header), Body: []byte(`{"models":[{"name":"models/gemini-2.5-flash","inputTokenLimit":123,"nativeOnly":true}]}`)}
			require.True(t, filterCompositeGeminiModels(c, f.key, res, []string{"gemini-2.5-flash"}, nil))
			var catalog struct {
				Models []map[string]any `json:"models"`
			}
			require.NoError(t, json.Unmarshal(res.Body, &catalog))
			count := 0
			for _, model := range catalog.Models {
				if model["name"] != "models/"+compositeHandlersPublicModel {
					continue
				}
				count++
				if firstCompatible == service.PlatformGemini {
					require.Equal(t, true, model["nativeOnly"])
					require.Equal(t, float64(123), model["inputTokenLimit"])
				} else {
					require.NotContains(t, model, "nativeOnly")
				}
			}
			require.Equal(t, 1, count)
		})
	}
}

func TestCompositePlatformFailover_GeminiFirstCompatibleGenerationAndCatalog(t *testing.T) {
	f := newCompositeHandlersFixture(t, []string{service.PlatformOpenAI, service.PlatformGemini}, false)
	f.upstream.responder = func(req *http.Request, id int64) (*http.Response, error) {
		return compositeHandlersResponse(req, f.platforms[id]), nil
	}
	rec, platforms, _ := f.serve(t, service.CompositeRouteEndpointGemini, "", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, []string{service.PlatformGemini}, platforms)

	for _, detail := range []bool{false, true} {
		model := ""
		if detail {
			model = compositeHandlersPublicModel
		}
		c, rec := geminiCandidateModelsContext(f.key, []*service.APIKeyGroupSelection{{Group: f.key.Group}}, model)
		c.Set(middleware.BillingGroupCompositeResolverKey, f.resolver)
		c.Request = c.Request.WithContext(service.WithResolvedTargetPlatform(c.Request.Context(), service.PlatformGemini))
		repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
			f.key.Group.ID: {{ID: 1, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "catalog"}}},
		}}}
		upstream := &geminiCandidateModelsUpstream{bodies: map[int64]string{1: `{"models":[{"name":"models/gemini-2.5-flash","inputTokenLimit":123,"custom":{"source":"compatible"}}]}`}, detailBodies: map[int64]string{1: `{"name":"models/gemini-2.5-flash","inputTokenLimit":123,"custom":{"source":"compatible"}}`}}
		h := &GatewayHandler{geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, upstream, nil, &config.Config{}, nil)}
		if detail {
			h.GeminiV1BetaGetModel(c)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.JSONEq(t, `{"name":"models/`+compositeHandlersPublicModel+`","inputTokenLimit":123,"custom":{"source":"compatible"}}`, rec.Body.String())
		} else {
			h.GeminiV1BetaListModels(c)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var catalogue struct {
				Models []map[string]any `json:"models"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &catalogue))
			count := 0
			for _, model := range catalogue.Models {
				if model["name"] == "models/"+compositeHandlersPublicModel {
					count++
					require.Equal(t, float64(123), model["inputTokenLimit"])
				}
			}
			require.Equal(t, 1, count)
		}
	}
}
