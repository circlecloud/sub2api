//go:build unit

package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

func openAICompositeTextRequest(endpoint string, stream bool) (string, string, func(*OpenAIGatewayHandler, *gin.Context)) {
	switch endpoint {
	case service.CompositeRouteEndpointMessages:
		return "/v1/messages", fmt.Sprintf(`{"model":"public-model","messages":[{"role":"user","content":"hello"}],"max_tokens":16,"stream":%t}`, stream), (*OpenAIGatewayHandler).Messages
	case service.CompositeRouteEndpointChatCompletions:
		return "/v1/chat/completions", fmt.Sprintf(`{"model":"public-model","messages":[{"role":"user","content":"hello"}],"stream":%t}`, stream), (*OpenAIGatewayHandler).ChatCompletions
	default:
		return "/v1/responses", fmt.Sprintf(`{"model":"public-model","input":"hello","stream":%t}`, stream), (*OpenAIGatewayHandler).Responses
	}
}

func openAICompositeFailureContext(t *testing.T, endpoint, path, body, firstPlatform string) (*gin.Context, *httptest.ResponseRecorder, *service.CompositeRouteResolver) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	group := &service.Group{ID: 901, Platform: service.PlatformComposite, Status: service.StatusActive, Hydrated: true, RateMultiplier: 1, AllowMessagesDispatch: true}
	key := &service.APIKey{ID: 902, GroupID: &group.ID, Group: group, User: &service.User{ID: 903, Balance: 100, Status: service.StatusActive}}
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, group))
	c.Set(string(middleware.ContextKeyAPIKey), key)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.User.ID, Concurrency: 1})
	c.Set(string(middleware.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: group})
	secondPlatform := service.PlatformAnthropic
	if firstPlatform == service.PlatformGrok {
		secondPlatform = service.PlatformOpenAI
	}
	firstModel := "gpt-5.4"
	if firstPlatform == service.PlatformGrok {
		firstModel = "grok-4.5"
	}
	resolver := service.NewCompositeRouteResolver(&compositeWSRouteRepo{routes: []service.CompositeModelRoute{
		{ID: 1, GroupID: group.ID, PublicModel: "public-model", MatchType: service.CompositeRouteMatchExact, Endpoint: endpoint, TargetPlatform: firstPlatform, UpstreamModel: firstModel, Priority: 10, Enabled: true},
		{ID: 2, GroupID: group.ID, PublicModel: "public-model", MatchType: service.CompositeRouteMatchExact, Endpoint: endpoint, TargetPlatform: secondPlatform, UpstreamModel: "backup-model", Priority: 20, Enabled: true},
	}})
	c.Set(middleware.BillingGroupCompositeResolverKey, resolver)
	c.Set(middleware.BillingGroupCompositeEndpointKey, endpoint)
	CaptureCompositePlatformRequest(c, endpoint, "public-model", []byte(body))
	return c, w, resolver
}

func newOpenAICompositeFailureHandler(t *testing.T, endpoint string, accountCount, budget int) (*OpenAIGatewayHandler, *concurrencyCacheMock, *openAIHandlerHTTPUpstreamStub, *openAIHandlerUsageLogRepoStub) {
	t.Helper()
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Gateway.OpenAIWS.LBTopK = 1
	cfg.Gateway.OpenAIWS.SchedulerScoreWeights.Priority = 1
	accounts := make([]service.Account, 0, accountCount)
	mode := openai_compat.ResponsesSupportModeForceResponses
	if endpoint == service.CompositeRouteEndpointChatCompletions {
		mode = openai_compat.ResponsesSupportModeForceChatCompletions
	}
	for i := range accountCount {
		accounts = append(accounts, service.Account{
			ID: int64(i + 1), Name: "primary", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
			Status: service.StatusActive, Schedulable: true, Concurrency: 1, Priority: i + 1, GroupIDs: []int64{901},
			Credentials: map[string]any{"api_key": "sk-test"},
			Extra:       map[string]any{openai_compat.ExtraKeyResponsesMode: string(mode)},
		})
	}
	slots := &concurrencyCacheMock{
		acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
	}
	concurrency := service.NewConcurrencyService(slots)
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	t.Cleanup(billing.Stop)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusServiceUnavailable,
		headers:    http.Header{"Content-Type": []string{"application/json"}},
		body:       `{"error":{"type":"server_error","message":"primary unavailable"}}`,
	}
	usage := &openAIHandlerUsageLogRepoStub{}
	gateway := service.NewOpenAIGatewayService(openAIHandlerAccountRepoStub{accounts: accounts}, usage, nil, nil, nil, nil, nil, cfg, nil, concurrency, service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, nil, nil, nil, nil)
	h := NewOpenAIGatewayHandler(gateway, nil, concurrency, billing, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
	h.maxAccountSwitches = budget
	return h, slots, upstream, usage
}

// The backup terminal deliberately stops after the handoff. These assertions
// exercise the real OpenAI handler, scheduler and upstream failure exits; the
// cross-family successful generation fixtures live in the shared handler tests.
func TestOpenAITextCompositeFailureHandoff(t *testing.T) {
	for _, endpoint := range []string{service.CompositeRouteEndpointResponses, service.CompositeRouteEndpointMessages, service.CompositeRouteEndpointChatCompletions} {
		for _, tc := range []struct {
			name     string
			accounts int
			budget   int
			stream   bool
			calls    int
		}{
			{name: "first_selection_empty"},
			{name: "first_selection_stream_queue_cleanup", stream: true},
			{name: "forward_switch_budget", accounts: 1, calls: 1},
			{name: "selection_exhausted_after_account_retry", accounts: 2, budget: 2, calls: 2},
		} {
			t.Run(endpoint+"/"+tc.name, func(t *testing.T) {
				h, slots, upstream, usage := newOpenAICompositeFailureHandler(t, endpoint, tc.accounts, tc.budget)
				path, body, run := openAICompositeTextRequest(endpoint, tc.stream)
				c, w, resolver := openAICompositeFailureContext(t, endpoint, path, body, service.PlatformOpenAI)
				visits := 0
				DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
					visits++
					if effectiveAPIKeyPlatformForContext(c) == service.PlatformOpenAI {
						if tc.stream {
							service.IncrementOpsRectifierRetryCount(c)
						}
						run(h, c)
						return
					}
					require.False(t, c.Writer.Written(), "handoff must leave the response uncommitted")
					require.Equal(t, int32(1), atomic.LoadInt32(&slots.releaseUserCalled))
					require.Equal(t, int32(tc.calls), atomic.LoadInt32(&slots.releaseAccountCalled))
					backupBody, err := io.ReadAll(c.Request.Body)
					require.NoError(t, err)
					require.Equal(t, "backup-model", gjson.GetBytes(backupBody, "model").String())
					c.JSON(http.StatusOK, gin.H{"handoff": true})
				})
				require.Equal(t, 2, visits, w.Body.String())
				require.Equal(t, tc.calls, len(upstream.accountIDs), w.Body.String())
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				require.NotContains(t, w.Body.String(), "queue_message")
				require.Zero(t, usage.snapshot().calls)
			})
		}
	}
}

func TestOpenAITextCompositeLegacyRetryHandoff(t *testing.T) {
	for _, endpoint := range []string{service.CompositeRouteEndpointResponses, service.CompositeRouteEndpointMessages, service.CompositeRouteEndpointChatCompletions} {
		t.Run(endpoint, func(t *testing.T) {
			h, slots, upstream, _ := newOpenAICompositeFailureHandler(t, endpoint, 1, 0)
			// The transport mock returns the legacy typed retry used by existing
			// adapters. The real service keeps its empty Origin when classifying
			// the transport failure, so it remains ineligible for billing-group retry.
			upstream.err = &service.UpstreamFailoverError{StatusCode: http.StatusServiceUnavailable}
			path, body, run := openAICompositeTextRequest(endpoint, false)
			c, w, resolver := openAICompositeFailureContext(t, endpoint, path, body, service.PlatformOpenAI)
			visits := 0
			DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
				visits++
				if effectiveAPIKeyPlatformForContext(c) == service.PlatformOpenAI {
					run(h, c)
					state := compositePlatformState(c)
					require.NotNil(t, state.pending)
					var failure *service.UpstreamFailoverError
					require.ErrorAs(t, state.pending.cause, &failure)
					require.Empty(t, failure.Origin)
					require.True(t, failure.ShouldRetryNextAccount())
					require.False(t, failure.ShouldRetryNextBillingGroup())
					return
				}
				require.False(t, c.Writer.Written())
				require.Equal(t, int32(1), atomic.LoadInt32(&slots.releaseUserCalled))
				require.Equal(t, int32(1), atomic.LoadInt32(&slots.releaseAccountCalled))
				c.JSON(http.StatusOK, gin.H{"handoff": true})
			})
			require.Equal(t, 2, visits, w.Body.String())
			require.Len(t, upstream.accountIDs, 1)
			require.Equal(t, http.StatusOK, w.Code)
		})
	}
}

func TestOpenAITextCompositeOAuth429Handoff(t *testing.T) {
	for _, endpoint := range []string{service.CompositeRouteEndpointResponses, service.CompositeRouteEndpointMessages, service.CompositeRouteEndpointChatCompletions} {
		t.Run(endpoint, func(t *testing.T) {
			h, _, upstream, _, cleanup := newGrokCredentialFailoverHandler(t, "all_429")
			defer cleanup()
			path, body, run := openAICompositeTextRequest(endpoint, false)
			c, w, resolver := openAICompositeFailureContext(t, endpoint, path, body, service.PlatformGrok)
			visits := 0
			DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
				visits++
				if effectiveAPIKeyPlatformForContext(c) == service.PlatformGrok {
					run(h, c)
					return
				}
				require.False(t, c.Writer.Written())
				c.JSON(http.StatusOK, gin.H{"handoff": true})
			})
			require.Equal(t, 2, visits, w.Body.String())
			require.Equal(t, []int64{801, 802}, upstream.accountHits(), "OAuth 429 must stop local retries before handing off")
		})
	}
}

func TestOpenAITextCompositeReplayBoundaries(t *testing.T) {
	for _, endpoint := range []string{service.CompositeRouteEndpointResponses, service.CompositeRouteEndpointMessages, service.CompositeRouteEndpointChatCompletions} {
		for _, boundary := range []string{"written_keepalive", "canceled", "nonretryable_upstream", "partial_output"} {
			t.Run(endpoint+"/"+boundary, func(t *testing.T) {
				h, _, upstream, _ := newOpenAICompositeFailureHandler(t, endpoint, 1, 0)
				path, body, run := openAICompositeTextRequest(endpoint, boundary == "partial_output")
				c, w, resolver := openAICompositeFailureContext(t, endpoint, path, body, service.PlatformOpenAI)
				switch boundary {
				case "written_keepalive":
					_, err := io.WriteString(c.Writer, ":\n\n")
					require.NoError(t, err)
					c.Writer.Flush()
				case "canceled":
					ctx, cancel := context.WithCancel(c.Request.Context())
					c.Request = c.Request.WithContext(ctx)
					cancel()
				case "nonretryable_upstream":
					upstream.statusCode = http.StatusBadRequest
					upstream.body = `{"error":{"type":"invalid_request_error","message":"invalid input"}}`
				case "partial_output":
					upstream.statusCode = http.StatusOK
					upstream.headers.Set("Content-Type", "text/event-stream")
					if endpoint == service.CompositeRouteEndpointChatCompletions {
						upstream.body = "data: {\"id\":\"chatcmpl_partial\",\"object\":\"chat.completion.chunk\",\"model\":\"gpt-5.4\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n"
					} else {
						upstream.body = "data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_partial\",\"output_index\":0,\"content_index\":0,\"delta\":\"partial\"}\n\n"
					}
				}
				visits := 0
				DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
					visits++
					require.Equal(t, service.PlatformOpenAI, effectiveAPIKeyPlatformForContext(c))
					run(h, c)
				})
				if boundary == "canceled" {
					require.Zero(t, visits, "canceled JSON admission must not enter a terminal handler")
					require.Equal(t, 499, c.Writer.Status())
					require.Empty(t, w.Body.String())
					require.Empty(t, upstream.accountIDs)
				} else {
					require.Equal(t, 1, visits, w.Body.String())
				}
				require.False(t, compositePlatformYieldPending(c))
				require.LessOrEqual(t, len(upstream.accountIDs), 1)
			})
		}
	}
}

func TestOpenAIResponsesCompositeContinuationRemainsBound(t *testing.T) {
	endpoint := service.CompositeRouteEndpointResponses
	h, _, upstream, _ := newOpenAICompositeFailureHandler(t, endpoint, 1, 0)
	body := `{"model":"public-model","input":"hello","previous_response_id":"resp_fixed","stream":false}`
	c, w, resolver := openAICompositeFailureContext(t, endpoint, "/v1/responses", body, service.PlatformOpenAI)
	require.NoError(t, h.gatewayService.BindOpenAIHTTPResponseOwner(context.Background(), 901, "resp_fixed", 903, 902))
	visits := 0
	DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
		visits++
		h.Responses(c)
	})
	require.Equal(t, 1, visits, w.Body.String())
	require.False(t, compositePlatformYieldPending(c))
	require.Len(t, upstream.accountIDs, 1)
	require.Equal(t, "resp_fixed", gjson.GetBytes(upstream.lastBody, "previous_response_id").String())
}

func TestOpenAIAccountSlotExhaustionCause(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		capacity bool
	}{
		{name: "no_accounts", err: service.ErrNoAvailableAccounts, capacity: true},
		{name: "missing_account", err: &service.AccountWaitPlanInvalidError{Reason: service.AccountWaitPlanInvalidNotFound}, capacity: true},
		{name: "account_timeout", err: &ConcurrencyError{SlotType: "account", IsTimeout: true}, capacity: true},
		{name: "account_queue_full", err: &WaitQueueFullError{Scope: "account"}, capacity: true},
		{name: "user_timeout", err: &ConcurrencyError{SlotType: "user", IsTimeout: true}},
		{name: "session_backend", err: fmt.Errorf("%w: redis unavailable", service.ErrOpenAISessionAdmission)},
		{name: "internal", err: errors.New("no available accounts")},
		{name: "canceled", err: context.Canceled},
		{name: "deadline", err: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cause := openAIAccountSlotExhaustionCause(tc.err)
			require.Equal(t, tc.capacity, errors.Is(cause, service.ErrNoAvailableAccounts))
			if !tc.capacity {
				require.ErrorIs(t, cause, tc.err)
			}
		})
	}
}

func TestOpenAIAccountSlotWithoutScopeWritesTerminal(t *testing.T) {
	h, _, _, _ := newOpenAICompositeFailureHandler(t, service.CompositeRouteEndpointResponses, 0, 0)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	started := false
	release, status, err := h.acquireResponsesAccountSlotWithDecision(c, nil, "", nil, service.OpenAIAccountScheduleDecision{}, false, &started, zap.NewNop())
	require.Nil(t, release)
	require.Equal(t, openAIAccountSlotAcquireFailed, status)
	require.ErrorIs(t, err, service.ErrNoAvailableAccounts)
	require.True(t, c.Writer.Written())
	require.Equal(t, http.StatusServiceUnavailable, c.Writer.Status())
	require.False(t, compositePlatformYieldPending(c))
}

func TestOpenAIAccountSlotNoWaitPlanRetainsTypedCapacity(t *testing.T) {
	h, _, _, _ := newOpenAICompositeFailureHandler(t, service.CompositeRouteEndpointResponses, 1, 0)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	started := false
	selection := &service.AccountSelectionResult{Account: &service.Account{ID: 1, Platform: service.PlatformOpenAI}}
	release, status, err := h.acquireResponsesAccountSlotWithDecision(c, nil, "", selection, service.OpenAIAccountScheduleDecision{}, false, &started, zap.NewNop())
	require.Nil(t, release)
	require.Equal(t, openAIAccountSlotAcquireRetrySelection, status)
	require.ErrorIs(t, err, service.ErrNoAvailableAccounts)
	require.False(t, c.Writer.Written())
}

func TestOpenAIAccountSlotCompositeQueueCapacityHandoff(t *testing.T) {
	h, slots, _, _ := newOpenAICompositeFailureHandler(t, service.CompositeRouteEndpointResponses, 1, 0)
	slots.incrementAccountWaitCountFn = func(context.Context, int64, int) (bool, error) { return false, nil }
	path, body, _ := openAICompositeTextRequest(service.CompositeRouteEndpointResponses, false)
	c, w, resolver := openAICompositeFailureContext(t, service.CompositeRouteEndpointResponses, path, body, service.PlatformOpenAI)
	visits := 0
	DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
		visits++
		if effectiveAPIKeyPlatformForContext(c) != service.PlatformOpenAI {
			require.False(t, c.Writer.Written())
			c.JSON(http.StatusOK, gin.H{"handoff": true})
			return
		}
		started := false
		selection := &service.AccountSelectionResult{
			Account:  &service.Account{ID: 1, Platform: service.PlatformOpenAI},
			WaitPlan: &service.AccountWaitPlan{AccountID: 1, MaxConcurrency: 1, MaxWaiting: 1, Timeout: time.Second},
		}
		release, status, err := h.acquireResponsesAccountSlotWithDecision(c, nil, "", selection, service.OpenAIAccountScheduleDecision{}, false, &started, zap.NewNop())
		require.Nil(t, release)
		require.Equal(t, openAIAccountSlotAcquireFailed, status)
		var queueErr *WaitQueueFullError
		require.ErrorAs(t, err, &queueErr)
		require.True(t, compositePlatformYieldPending(c))
	})
	require.Equal(t, 2, visits, w.Body.String())
}

func TestOpenAIAccountSlotCompositeEmptySelectionHandoff(t *testing.T) {
	h, _, _, _ := newOpenAICompositeFailureHandler(t, service.CompositeRouteEndpointResponses, 0, 0)
	path, body, _ := openAICompositeTextRequest(service.CompositeRouteEndpointResponses, false)
	c, w, resolver := openAICompositeFailureContext(t, service.CompositeRouteEndpointResponses, path, body, service.PlatformOpenAI)
	visits := 0
	releases := 0
	DispatchCompositePlatform(c, resolver, func(c *gin.Context) {
		visits++
		if effectiveAPIKeyPlatformForContext(c) != service.PlatformOpenAI {
			require.Equal(t, 1, releases)
			require.False(t, c.Writer.Written())
			c.JSON(http.StatusOK, gin.H{"handoff": true})
			return
		}
		started := false
		selection := &service.AccountSelectionResult{Acquired: true, ReleaseFunc: func() { releases++ }}
		release, status, err := h.acquireResponsesAccountSlotWithDecision(c, nil, "", selection, service.OpenAIAccountScheduleDecision{}, false, &started, zap.NewNop())
		require.Nil(t, release)
		require.Equal(t, openAIAccountSlotAcquireFailed, status)
		require.ErrorIs(t, err, service.ErrNoAvailableAccounts)
		require.True(t, compositePlatformYieldPending(c))
	})
	require.Equal(t, 2, visits, w.Body.String())
}
