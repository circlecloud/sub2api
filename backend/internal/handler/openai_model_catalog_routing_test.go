//go:build unit

package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	catalogFreeGroupID   int64 = 98101
	catalogPaidGroupID   int64 = 98102
	catalogFreeAccountID int64 = 98111
	catalogPaidAccountID int64 = 98112
)

type openAIModelCatalogSettingRepo struct {
	*contentModerationHandlerSettingRepo
	err error
}

func (r openAIModelCatalogSettingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.contentModerationHandlerSettingRepo.GetMultiple(ctx, keys)
}

type openAIModelCatalogRoutingCase struct {
	model            string
	paidModels       []string
	paidFirst        bool
	onlyFree         bool
	paidBusy         bool
	paidOverloaded   bool
	settingError     bool
	channelAlias     bool
	freeForwardModel string
	freeRateLimited  bool
	stickyCache      service.GatewayCache
}

type openAIModelCatalogRoutingFixture struct {
	handler        *OpenAIGatewayHandler
	context        *gin.Context
	response       *httptest.ResponseRecorder
	state          *service.APIKeyGroupRouteState
	upstream       *openAIHandlerHTTPUpstreamStub
	usage          *openAIHandlerUsageLogRepoStub
	billing        *openAIHandlerUsageBillingRepoStub
	usageCreated   chan *service.UsageLog
	billingApplied chan *service.UsageBillingCommand
	acquired       []int64
}

func newOpenAIModelCatalogRoutingFixture(t *testing.T, endpoint string, tc openAIModelCatalogRoutingCase) *openAIModelCatalogRoutingFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	cfg.Gateway.Scheduling.LoadBatchEnabled = false
	if endpoint == "responses_ws" {
		cfg.Gateway.OpenAIWS.Enabled = true
		cfg.Gateway.OpenAIWS.OAuthEnabled = true
		cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
		cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
		cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
		cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	}
	paidModels := tc.paidModels
	if paidModels == nil {
		paidModels = []string{"gpt-6.1-sol", "gpt-6-sol"}
	}
	values, _, err := service.PrepareOpenAIModelListSettingsUpdates(&service.OpenAIModelListSettings{FreeModelIDs: []string{"gpt-5.6-terra"}, PaidModelIDs: paidModels})
	require.NoError(t, err)
	settingRepo := openAIModelCatalogSettingRepo{contentModerationHandlerSettingRepo: &contentModerationHandlerSettingRepo{values: values}}
	if tc.settingError {
		settingRepo.err = errors.New("offline settings unavailable")
	}
	settings := service.NewSettingService(settingRepo, cfg)
	freeGroup := &service.Group{ID: catalogFreeGroupID, Name: "alpha", Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, RateMultiplier: 1}
	paidGroup := &service.Group{ID: catalogPaidGroupID, Name: "beta", Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, RateMultiplier: 2}
	groups := []*service.Group{freeGroup, paidGroup}
	if tc.paidFirst {
		groups[0], groups[1] = groups[1], groups[0]
	}
	if tc.onlyFree {
		groups = []*service.Group{freeGroup}
	}
	accounts := []service.Account{
		{ID: catalogFreeAccountID, Name: "entry-account", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
			Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{catalogFreeGroupID},
			Credentials: map[string]any{"access_token": "offline-free-token", "plan_type": "free"}},
		{ID: catalogPaidAccountID, Name: "premium-account", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
			Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{catalogPaidGroupID},
			Credentials: map[string]any{"access_token": "offline-paid-token", "plan_type": "plus"}},
	}
	if endpoint == "responses_ws" {
		for i := range accounts {
			accounts[i].Extra = map[string]any{"openai_oauth_responses_websockets_v2_mode": service.OpenAIWSIngressModeHTTPBridge}
		}
	}
	if tc.paidOverloaded {
		until := time.Now().Add(time.Hour)
		accounts[1].OverloadUntil = &until
	}
	if tc.freeRateLimited {
		until := time.Now().Add(time.Hour)
		accounts[0].RateLimitResetAt = &until
	}
	for _, account := range accounts {
		require.Empty(t, account.GetModelMapping())
	}
	for _, group := range groups {
		require.False(t, group.ModelAllowlist.Enabled)
	}
	responseModel := tc.model
	if tc.channelAlias {
		responseModel = "gpt-6-sol"
	}
	f := &openAIModelCatalogRoutingFixture{
		upstream: &openAIHandlerHTTPUpstreamStub{
			statusCode: http.StatusOK,
			headers:    http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_catalog_routing"}},
			body:       fmt.Sprintf("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_catalog\",\"model\":%q,\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"catalog ok\"}]}],\"usage\":{\"input_tokens\":100,\"output_tokens\":10,\"total_tokens\":110}}}\n\ndata: [DONE]\n\n", responseModel),
		},
		usageCreated:   make(chan *service.UsageLog, 4),
		billingApplied: make(chan *service.UsageBillingCommand, 4),
	}
	f.usage = &openAIHandlerUsageLogRepoStub{created: f.usageCreated}
	f.billing = &openAIHandlerUsageBillingRepoStub{applied: f.billingApplied}
	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(_ context.Context, accountID int64, _ int, _ string) (bool, error) {
			f.acquired = append(f.acquired, accountID)
			return !(tc.paidBusy && accountID == catalogPaidAccountID), nil
		},
		incrementAccountWaitCountFn: func(context.Context, int64, int) (bool, error) { return false, nil },
	}
	concurrency := service.NewConcurrencyService(cache)
	user := &service.User{ID: 1, Balance: 100, Concurrency: 1, Status: service.StatusActive}
	userRepo := openAIHandlerUserRepoStub{user: user}
	billing := service.NewBillingCacheService(nil, userRepo, nil, nil, nil, nil, cfg)
	t.Cleanup(billing.Stop)
	var channel *service.ChannelService
	if tc.channelAlias {
		freeForwardModel := tc.freeForwardModel
		if freeForwardModel == "" {
			freeForwardModel = "gpt-6.1-sol"
		}
		channel = service.NewChannelService(openAIHandlerChannelRepoStub{
			channels: []service.Channel{
				{ID: 98121, Name: "entry-channel", Status: service.StatusActive, GroupIDs: []int64{catalogFreeGroupID}, ModelMapping: map[string]map[string]string{service.PlatformOpenAI: {tc.model: freeForwardModel}}},
				{ID: 98122, Name: "premium-channel", Status: service.StatusActive, GroupIDs: []int64{catalogPaidGroupID}, ModelMapping: map[string]map[string]string{service.PlatformOpenAI: {tc.model: "gpt-6-sol"}}},
			},
			groupPlatforms: map[int64]string{catalogFreeGroupID: service.PlatformOpenAI, catalogPaidGroupID: service.PlatformOpenAI},
		}, nil, nil, nil, nil)
	}
	gateway := service.NewOpenAIGatewayService(
		openAIHandlerAccountRepoStub{accounts: accounts}, f.usage, f.billing, userRepo, nil, nil, tc.stickyCache, cfg,
		nil, concurrency, service.NewBillingService(cfg, nil), nil, billing, f.upstream, &service.DeferredService{}, nil, nil, nil, channel, settings,
	)
	f.handler = NewOpenAIGatewayHandler(gateway, nil, concurrency, billing, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
	f.handler.maxAccountSwitches = 0
	path := "/v1/responses"
	body := fmt.Sprintf(`{"model":%q,"input":"hello","stream":false}`, tc.model)
	if endpoint == "chat_completions" {
		path = "/v1/chat/completions"
		body = fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}],"stream":false}`, tc.model)
	}
	f.response = httptest.NewRecorder()
	f.context, _ = gin.CreateTestContext(f.response)
	f.context.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	f.context.Request.Header.Set("Content-Type", "application/json")
	f.context.Request = f.context.Request.WithContext(context.WithValue(f.context.Request.Context(), ctxkey.Group, groups[0]))
	key := &service.APIKey{ID: 98100, UserID: user.ID, GroupID: &groups[0].ID, Group: groups[0], User: user, Status: service.StatusActive}
	f.context.Set(string(middleware.ContextKeyAPIKey), key)
	f.context.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: user.ID, Concurrency: 1})
	f.state = service.NewAPIKeyGroupRouteState(groups)
	candidates := make([]*service.APIKeyGroupSelection, len(groups))
	for i, group := range groups {
		candidates[i] = &service.APIKeyGroupSelection{Group: group, SortOrder: i}
		f.state.SetSelectionAt(i, candidates[i])
	}
	f.context.Set(string(middleware.ContextKeyBillingGroupSelection), candidates[0])
	f.context.Set(string(middleware.ContextKeyBillingGroupCandidates), candidates)
	f.context.Set(string(middleware.ContextKeyBillingGroupRouteState), f.state)
	_, captured := middleware.CaptureBillingGroupRequestModels(f.context)
	require.True(t, captured)
	return f
}

func (f *openAIModelCatalogRoutingFixture) run(endpoint string) {
	if endpoint == "chat_completions" {
		f.handler.ChatCompletions(f.context)
	} else {
		f.handler.Responses(f.context)
	}
}

func TestOpenAITextModelCatalogRoutesAndBillsCompatibleOAuthGroup(t *testing.T) {
	for _, endpoint := range []string{"responses", "chat_completions"} {
		for _, tc := range []struct {
			name          string
			input         openAIModelCatalogRoutingCase
			wantAccount   int64
			wantGroup     int64
			wantForward   string
			wantFailures  int
			responsesOnly bool
		}{
			{name: "paid_model_skips_earlier_free", input: openAIModelCatalogRoutingCase{model: "gpt-6.1-sol"}, wantAccount: catalogPaidAccountID, wantGroup: catalogPaidGroupID, wantFailures: 1},
			{name: "free_exclusive_model_after_paid", input: openAIModelCatalogRoutingCase{model: "gpt-5.6-terra", paidFirst: true}, wantAccount: catalogFreeAccountID, wantGroup: catalogFreeGroupID, wantFailures: 1},
			{name: "shared_model_keeps_free_first", input: openAIModelCatalogRoutingCase{model: "gpt-5.6-terra", paidModels: []string{"gpt-5.6-terra", "gpt-6.1-sol"}}, wantAccount: catalogFreeAccountID, wantGroup: catalogFreeGroupID, responsesOnly: true},
			{name: "shared_model_keeps_paid_first", input: openAIModelCatalogRoutingCase{model: "gpt-5.6-terra", paidModels: []string{"gpt-5.6-terra", "gpt-6.1-sol"}, paidFirst: true}, wantAccount: catalogPaidAccountID, wantGroup: catalogPaidGroupID},
			{name: "unknown_model_keeps_compatibility", input: openAIModelCatalogRoutingCase{model: "gpt-future-private"}, wantAccount: catalogFreeAccountID, wantGroup: catalogFreeGroupID},
			{name: "settings_failure_keeps_compatibility", input: openAIModelCatalogRoutingCase{model: "gpt-6.1-sol", settingError: true}, wantAccount: catalogFreeAccountID, wantGroup: catalogFreeGroupID},
			{name: "channel_alias_rebound_for_selected_group", input: openAIModelCatalogRoutingCase{model: "public-tier-model", channelAlias: true}, wantAccount: catalogPaidAccountID, wantGroup: catalogPaidGroupID, wantForward: "gpt-6-sol", wantFailures: 1},
		} {
			if tc.responsesOnly && endpoint != "responses" {
				continue
			}
			t.Run(endpoint+"/"+tc.name, func(t *testing.T) {
				f := newOpenAIModelCatalogRoutingFixture(t, endpoint, tc.input)
				f.run(endpoint)
				require.Equal(t, http.StatusOK, f.response.Code, "body=%s acquired=%v upstream=%v error=%s detail=%s", f.response.Body.String(), f.acquired, f.upstream.accountIDs, f.context.GetString(service.OpsUpstreamErrorMessageKey), f.context.GetString(service.OpsUpstreamErrorDetailKey))
				require.Contains(t, f.response.Body.String(), "catalog ok")
				require.Equal(t, []int64{tc.wantAccount}, f.upstream.accountIDs, "only the compatible account may reach upstream")
				require.Equal(t, []int64{tc.wantAccount}, f.acquired, "incompatible accounts must be filtered before acquiring a slot")
				wantForward := tc.wantForward
				if wantForward == "" {
					wantForward = tc.input.model
				}
				require.Equal(t, wantForward, gjson.GetBytes(f.upstream.lastBody, "model").String())
				key, ok := middleware.GetAPIKeyFromContext(f.context)
				require.True(t, ok)
				require.Equal(t, tc.wantGroup, *key.GroupID)
				selected, ok := middleware.GetBillingGroupSelectionFromContext(f.context)
				require.True(t, ok)
				require.Equal(t, tc.wantGroup, selected.Group.ID)
				group, ok := f.context.Request.Context().Value(ctxkey.Group).(*service.Group)
				require.True(t, ok)
				require.Equal(t, tc.wantGroup, group.ID)
				require.Len(t, f.state.PublicFailures(), tc.wantFailures)
				if tc.wantFailures > 0 {
					require.Equal(t, service.GroupFailureCodeRequestNotSupported, f.state.PublicFailures()[0].Code)
					require.Equal(t, "不支持当前模型", f.state.PublicFailures()[0].Message)
				}
				log := awaitOpenAIHandlerUsageLog(t, f.usageCreated)
				command := awaitOpenAIHandlerBillingCommand(t, f.billingApplied)
				require.Equal(t, 1, f.usage.snapshot().calls)
				require.Equal(t, 1, f.billing.calls)
				require.Empty(t, f.usageCreated)
				require.Empty(t, f.billingApplied)
				require.Equal(t, tc.wantAccount, log.AccountID)
				require.NotNil(t, log.GroupID)
				require.Equal(t, tc.wantGroup, *log.GroupID)
				require.Equal(t, selected.Group.RateMultiplier, log.RateMultiplier)
				require.Equal(t, tc.wantAccount, command.AccountID)
				require.Equal(t, tc.wantGroup, command.ActualGroupID)
				require.Equal(t, log.RequestID, command.RequestID)
				if tc.input.model == "gpt-6.1-sol" && !tc.input.settingError {
					require.Positive(t, command.ActualCost)
				}
				publicModel, captured := middleware.GetBillingGroupRequestModel(f.context)
				require.True(t, captured)
				require.Equal(t, tc.input.model, publicModel)
			})
		}
	}
}

func TestOpenAITextModelCatalogDistinguishesUnsupportedFromBusyGroup(t *testing.T) {
	for _, endpoint := range []string{"responses", "chat_completions"} {
		for _, tc := range []struct {
			name         string
			input        openAIModelCatalogRoutingCase
			singleGroup  bool
			wantFailures int
			wantStatus   int
		}{
			{name: "single_incompatible_group", input: openAIModelCatalogRoutingCase{model: "gpt-6.1-sol", onlyFree: true}, singleGroup: true, wantStatus: http.StatusNotFound},
			{name: "incompatible_route_state", input: openAIModelCatalogRoutingCase{model: "gpt-6.1-sol", onlyFree: true}, wantFailures: 1, wantStatus: http.StatusNotFound},
			{name: "compatible_group_temporarily_overloaded", input: openAIModelCatalogRoutingCase{model: "gpt-6.1-sol", paidOverloaded: true}, wantFailures: 2, wantStatus: http.StatusServiceUnavailable},
			{name: "compatible_group_slot_and_queue_full", input: openAIModelCatalogRoutingCase{model: "gpt-6.1-sol", paidBusy: true}, wantFailures: 2, wantStatus: http.StatusTooManyRequests},
		} {
			t.Run(endpoint+"/"+tc.name, func(t *testing.T) {
				f := newOpenAIModelCatalogRoutingFixture(t, endpoint, tc.input)
				if tc.singleGroup {
					delete(f.context.Keys, string(middleware.ContextKeyBillingGroupRouteState))
					delete(f.context.Keys, string(middleware.ContextKeyBillingGroupCandidates))
				}
				f.run(endpoint)
				require.Empty(t, f.upstream.accountIDs)
				require.NotContains(t, f.acquired, catalogFreeAccountID)
				require.Zero(t, f.usage.snapshot().calls)
				require.Zero(t, f.billing.calls)
				require.Empty(t, f.usageCreated)
				require.Empty(t, f.billingApplied)
				failures := f.state.PublicFailures()
				require.Len(t, failures, tc.wantFailures, f.response.Body.String())
				require.Equal(t, tc.wantStatus, f.response.Code, f.response.Body.String())
				if tc.singleGroup {
					require.Empty(t, f.acquired)
					require.Contains(t, f.response.Body.String(), "model_not_found")
					return
				}
				require.Equal(t, service.GroupFailureCodeRequestNotSupported, failures[0].Code)
				require.Equal(t, "不支持当前模型", failures[0].Message)
				if tc.input.onlyFree {
					require.Empty(t, f.acquired)
					require.Contains(t, f.response.Body.String(), "model_not_found")
				} else {
					require.NotContains(t, f.response.Body.String(), "model_not_found")
					if tc.input.paidBusy {
						require.Equal(t, service.GroupFailureCodeServiceUnavailable, failures[1].Code)
						require.Contains(t, f.acquired, catalogPaidAccountID)
						require.Contains(t, f.response.Body.String(), "gateway_queue_full")
					} else {
						require.Equal(t, service.GroupFailureCodeNoAvailableAccounts, failures[1].Code)
						require.Empty(t, f.acquired)
					}
				}
			})
		}
	}
}

func TestOpenAIChatCompletionsModelCatalogDiagnosesChannelForwardModel(t *testing.T) {
	for _, tc := range []struct {
		name       string
		input      openAIModelCatalogRoutingCase
		wantStatus int
		wantType   string
	}{
		{
			name:       "public_alias_targets_paid_only_model",
			input:      openAIModelCatalogRoutingCase{model: "public-tier-model", onlyFree: true, channelAlias: true},
			wantStatus: http.StatusNotFound,
			wantType:   "model_not_found",
		},
		{
			name:       "paid_model_name_targets_rate_limited_free_model",
			input:      openAIModelCatalogRoutingCase{model: "gpt-6.1-sol", onlyFree: true, channelAlias: true, freeForwardModel: "gpt-5.6-terra", freeRateLimited: true},
			wantStatus: http.StatusServiceUnavailable,
			wantType:   "api_error",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOpenAIModelCatalogRoutingFixture(t, "chat_completions", tc.input)
			delete(f.context.Keys, string(middleware.ContextKeyBillingGroupRouteState))
			delete(f.context.Keys, string(middleware.ContextKeyBillingGroupCandidates))
			f.run("chat_completions")
			require.Equal(t, tc.wantStatus, f.response.Code, f.response.Body.String())
			require.Equal(t, tc.wantType, gjson.Get(f.response.Body.String(), "error.type").String())
			if tc.wantStatus == http.StatusNotFound {
				require.Contains(t, gjson.Get(f.response.Body.String(), "error.message").String(), tc.input.model)
				require.NotContains(t, f.response.Body.String(), "gpt-6.1-sol", "diagnostics must display the public request model")
			}
			require.Empty(t, f.acquired)
			require.Empty(t, f.upstream.accountIDs)
			require.Zero(t, f.usage.snapshot().calls)
			require.Zero(t, f.billing.calls)
		})
	}
}

type openAIModelCatalogResponseCache struct {
	*openAIHandlerStickyCacheStub
	mu       sync.Mutex
	bindings map[string]int64
}

func (s *openAIModelCatalogResponseCache) GetSessionAccountID(_ context.Context, groupID int64, key string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bindings[fmt.Sprintf("%d/%s", groupID, key)], nil
}

func (s *openAIModelCatalogResponseCache) SetSessionAccountID(_ context.Context, groupID int64, key string, accountID int64, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bindings[fmt.Sprintf("%d/%s", groupID, key)] = accountID
	return nil
}

func (s *openAIModelCatalogResponseCache) DeleteSessionAccountID(_ context.Context, groupID int64, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.bindings, fmt.Sprintf("%d/%s", groupID, key))
	return nil
}

func TestOpenAIResponsesWebSocketModelCatalogKeepsUnreconstructableContinuationInBoundGroup(t *testing.T) {
	cache := &openAIModelCatalogResponseCache{openAIHandlerStickyCacheStub: &openAIHandlerStickyCacheStub{}, bindings: map[string]int64{}}
	store := service.NewOpenAIWSStateStore(cache)
	require.NoError(t, store.BindResponseAccount(context.Background(), catalogFreeGroupID, "resp_free_bound", catalogFreeAccountID, time.Hour))
	f := newOpenAIModelCatalogRoutingFixture(t, "responses_ws", openAIModelCatalogRoutingCase{model: "gpt-6.1-sol", stickyCache: cache})
	done := make(chan struct{})
	router := gin.New()
	router.GET("/v1/responses", func(c *gin.Context) {
		for key, value := range f.context.Keys {
			c.Set(key, value)
		}
		f.handler.ResponsesWebSocket(c)
		close(done)
	})
	server := httptest.NewServer(router)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", nil)
	require.NoError(t, err)
	defer conn.CloseNow()
	require.NoError(t, conn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-6.1-sol","previous_response_id":"resp_free_bound","input":[{"type":"function_call_output","call_id":"call_unreconstructable","output":"result"}]}`)))
	_, event, err := conn.Read(ctx)
	require.NoError(t, err)
	_ = conn.CloseNow()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("websocket handler did not finish")
	}
	require.Empty(t, f.acquired, "bound continuation must not acquire plus: upstream=%v body=%s event=%s", f.upstream.accountIDs, f.upstream.lastBody, event)
	require.Empty(t, f.upstream.accountIDs)
	require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())
	require.True(t, gjson.GetBytes(event, "response.error").Exists(), string(event))
	require.NotNil(t, f.state.Statuses[0].Failure)
	require.Equal(t, service.GroupFailureCodeRequestNotSupported, f.state.Statuses[0].Failure.Code)
	require.Nil(t, f.state.Statuses[1].Failure)
	require.False(t, f.state.SelectionProcessed(f.state.Statuses[1].Selection))
	require.Zero(t, f.usage.snapshot().calls)
	require.Zero(t, f.billing.calls)
}
