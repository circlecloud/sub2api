//go:build unit

package handler

// 槽位终检与生图跳门回归（handler 半程）：
//   - 槽位获取成功后的利润终检：越线账号释放槽位并要求调用方排除重选，
//     不写响应、不绑定粘连；
//   - openAIResponsesRequiredCapability 的请求能力映射覆盖生图与原生远程压缩。

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

type profitCountingConcurrencyCache struct {
	fakeConcurrencyCache
	accountReleases atomic.Int64
}

func (c *profitCountingConcurrencyCache) ReleaseAccountSlot(context.Context, int64, string) error {
	c.accountReleases.Add(1)
	return nil
}

func profitSlotTestAccount(id int64, rate float64) *service.Account {
	now := time.Now()
	return &service.Account{
		ID:             id,
		Platform:       service.PlatformOpenAI,
		Type:           service.AccountTypeAPIKey,
		Status:         service.StatusActive,
		Schedulable:    true,
		Concurrency:    2,
		RateMultiplier: &rate,
		Extra: map[string]any{
			"upstream_billing_probe": map[string]any{
				"status":      service.UpstreamBillingProbeStatusOK,
				"received_at": now.Add(-time.Minute),
				"fresh_until": now.Add(30 * time.Minute),
				"data": map[string]any{
					"billing_scope":            "token",
					"resolved_rate_multiplier": rate,
					"peak_rate_enabled":        false,
				},
			},
		},
	}
}

func profitSlotTestContext(t *testing.T, gw *service.OpenAIGatewayService, groupID int64, suppress bool) context.Context {
	t.Helper()
	group := &service.Group{
		ID:                   groupID,
		Platform:             service.PlatformOpenAI,
		Status:               service.StatusActive,
		Hydrated:             true,
		RateMultiplier:       1.0,
		SubscriptionType:     service.SubscriptionTypeStandard,
		ProfitControlEnabled: true,
		ProfitMinMargin:      0.5,
	}
	base := context.WithValue(context.Background(), ctxkey.Group, group)
	if suppress {
		base = service.WithOpenAIProfitControlSuppressed(base)
	}
	ctx, pricingAt := gw.WithOpenAIRequestPricingContext(base, &groupID)
	require.False(t, pricingAt.IsZero())
	return ctx
}

func TestAcquireResponsesAccountSlotProfitRecheck(t *testing.T) {
	gin.SetMode(gin.TestMode)
	gw := &service.OpenAIGatewayService{}
	groupID := int64(50)

	newHandler := func(cache *profitCountingConcurrencyCache) *OpenAIGatewayHandler {
		return &OpenAIGatewayHandler{
			gatewayService:    gw,
			concurrencyHelper: NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatClaude, 0),
		}
	}
	newSelection := func(account *service.Account) *service.AccountSelectionResult {
		return &service.AccountSelectionResult{
			Account:  account,
			Acquired: false,
			WaitPlan: &service.AccountWaitPlan{AccountID: account.ID, MaxConcurrency: 2, Timeout: time.Second, MaxWaiting: 2},
		}
	}

	t.Run("veto releases slot and requests reschedule without writing response", func(t *testing.T) {
		cache := &profitCountingConcurrencyCache{}
		h := newHandler(cache)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil).WithContext(profitSlotTestContext(t, gw, groupID, false))
		streamStarted := false

		release, result := h.acquireResponsesAccountSlot(c, &groupID, "", newSelection(profitSlotTestAccount(1, 0.8)), false, &streamStarted, zap.NewNop())
		require.Equal(t, openAISlotAcquireProfitVetoed, result)
		require.Nil(t, release)
		require.Zero(t, w.Body.Len(), "利润终检否决不得写出任何响应")
		require.Equal(t, int64(1), cache.accountReleases.Load(), "否决后必须立即释放已获取的槽位")
	})

	t.Run("qualifying account acquires normally", func(t *testing.T) {
		cache := &profitCountingConcurrencyCache{}
		h := newHandler(cache)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil).WithContext(profitSlotTestContext(t, gw, groupID, false))
		streamStarted := false

		release, result := h.acquireResponsesAccountSlot(c, &groupID, "", newSelection(profitSlotTestAccount(2, 0.3)), false, &streamStarted, zap.NewNop())
		require.Equal(t, openAISlotAcquireOK, result)
		require.NotNil(t, release)
		release()
	})

	t.Run("image intent suppression keeps official behavior", func(t *testing.T) {
		cache := &profitCountingConcurrencyCache{}
		h := newHandler(cache)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil).WithContext(profitSlotTestContext(t, gw, groupID, true))
		streamStarted := false

		release, result := h.acquireResponsesAccountSlot(c, &groupID, "", newSelection(profitSlotTestAccount(3, 0.8)), false, &streamStarted, zap.NewNop())
		require.Equal(t, openAISlotAcquireOK, result, "生图意图跳门：过贵账号照常获取（图片边界不装门）")
		require.NotNil(t, release)
		release()
	})
}

func quotaSlotTestAccount(t *testing.T) *service.Account {
	t.Helper()
	return &service.Account{
		ID: 90501, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Status: service.StatusActive, Schedulable: true, Concurrency: 2,
		Credentials: map[string]any{"access_token": t.Name(), "chatgpt_account_id": t.Name()},
		Extra:       map[string]any{service.OpenAIAllowCreditsExtraKey: false},
	}
}

func quotaSlotTestHeaders() http.Header {
	return http.Header{
		"Content-Type":                          {"text/event-stream"},
		"X-Codex-Primary-Used-Percent":          {"100"},
		"X-Codex-Primary-Window-Minutes":        {"300"},
		"X-Codex-Primary-Reset-After-Seconds":   {"300"},
		"X-Codex-Secondary-Used-Percent":        {"10"},
		"X-Codex-Secondary-Window-Minutes":      {"10080"},
		"X-Codex-Secondary-Reset-After-Seconds": {"3600"},
	}
}

func TestAcquireResponsesAccountSlotExplicitAdmissionCheck(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name     string
		enabled  bool
		explicit bool
		paused   bool
		blocked  bool
	}{
		{name: "explicit backend check", enabled: true, explicit: true},
		{name: "explicit check rejects latest pause", enabled: true, explicit: true, paused: true, blocked: true},
		{name: "default check rejects text cooldown", enabled: true, blocked: true},
		{name: "legacy skips explicit check", explicit: true, paused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gw := &service.OpenAIGatewayService{}
			account := newOpenAIImagesPreuploadForcedAccount(29402, 29400, t.Name(), 0)
			resetAt := time.Now().Add(time.Hour)
			account.RateLimitResetAt = &resetAt
			var checks, releases atomic.Int64
			selection := &service.AccountSelectionResult{Account: &account, Acquired: true, ReleaseFunc: func() { releases.Add(1) }}
			require.Nil(t, selection.WaitPlan, "an acquired slot must still execute its explicit terminal check")
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request = c.Request.WithContext(service.WithOpenAIImageGenerationIntent(c.Request.Context()))
			options := openAIAccountSlotAcquireOptions{validateAccountAdmission: tc.enabled}
			if tc.explicit {
				check := gw.AccountSlotAdmissionCheckForModel(c.Request.Context(), &account, "gpt-image-2")
				require.NotNil(t, check)
				options.accountAdmissionCheck = func(latest *service.Account) error {
					checks.Add(1)
					require.Same(t, &account, latest)
					return check(latest)
				}
			}
			if tc.paused {
				account.Schedulable = false
			}
			h := &OpenAIGatewayHandler{gatewayService: gw}
			streamStarted := false
			release, status, err := h.acquireResponsesAccountSlotWithDecisionOptions(c, nil, "", selection, service.OpenAIAccountScheduleDecision{}, false, &streamStarted, zap.NewNop(), options)
			if tc.blocked {
				require.Equal(t, openAIAccountSlotAcquireRetrySelection, status)
				var invalid *service.AccountWaitPlanInvalidError
				require.ErrorAs(t, err, &invalid)
				require.Equal(t, service.AccountWaitPlanInvalidUnschedulable, invalid.Reason)
				require.Nil(t, release)
			} else {
				require.NoError(t, err)
				require.Equal(t, openAIAccountSlotAcquireSucceeded, status)
				require.NotNil(t, release)
				release()
			}
			if tc.enabled && tc.explicit {
				require.Equal(t, int64(1), checks.Load())
			} else {
				require.Zero(t, checks.Load())
			}
			require.Equal(t, int64(1), releases.Load())
			require.False(t, service.OpenAIImagesEndpointFromContext(c.Request.Context()))
			require.False(t, c.Writer.Written())
			require.Zero(t, w.Body.Len())
		})
	}
}

func TestOpenAIChatCompletionsConstrainedImageRetainsTextSlotAdmission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(29400)
	account := newOpenAIImagesPreuploadForcedAccount(29403, groupID, t.Name(), 0)
	account.Credentials["chatgpt_account_id"] = t.TempDir()
	resetAt := time.Now().Add(-time.Hour)
	account.RateLimitResetAt = &resetAt
	backendClient, backendCalls := newOpenAIImageBackendSuccessClientForHandlerTest(t)
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(string) (*req.Client, error) { return backendClient, nil })
	var acquires, injections atomic.Int64
	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(_ context.Context, accountID int64, _ int, _ string) (bool, error) {
			require.Equal(t, account.ID, accountID)
			acquires.Add(1)
			return true, nil
		},
	}
	upstream := &openAIHandlerHTTPUpstreamStub{}
	h := newOpenAIImagesPreuploadHandlerWithConcurrencyForTest(t, []service.Account{account}, newOpenAIImagesPreuploadMemoryCache(), upstream, nil, cache)
	body := `{"model":"gpt-image-2","messages":[{"role":"user","content":"` + strings.Repeat("x", 32001) + `"}],"stream":false}`
	w, c := newOpenAIImagesPreuploadForcedContext(groupID, "/v1/chat/completions", body)
	core, observedLogs := observer.New(zap.DebugLevel)
	requestLog := zap.New(core, zap.Hooks(func(entry zapcore.Entry) error {
		if entry.Message == "openai.chat_completions.image_route.account_selected" {
			// Selection is complete; the latest quota changes before terminal HTTP admission.
			require.Equal(t, int64(1), injections.Add(1))
			require.Equal(t, int64(1), acquires.Load())
			require.Zero(t, atomic.LoadInt32(&cache.releaseAccountCalled))
			resetAt = time.Now().Add(time.Hour)
		}
		return nil
	}))
	c.Request = c.Request.WithContext(logger.IntoContext(c.Request.Context(), requestLog))

	h.ChatCompletions(c)

	require.GreaterOrEqual(t, w.Code, http.StatusBadRequest, w.Body.String())
	require.Equal(t, int64(1), injections.Load())
	require.Equal(t, int64(1), acquires.Load())
	require.Equal(t, int32(1), atomic.LoadInt32(&cache.releaseAccountCalled))
	terminalRejections := observedLogs.FilterMessage("openai.image_slot_admission_invalidated").All()
	require.Len(t, terminalRejections, 1, "the selected account reaches authoritative HTTP image admission")
	require.Equal(t, account.ID, terminalRejections[0].ContextMap()["account_id"])
	require.Contains(t, fmt.Sprint(terminalRejections[0].ContextMap()["error"]), string(service.AccountWaitPlanInvalidUnschedulable))
	require.Zero(t, backendCalls.Load(), "text quota arriving after selection blocks constrained Web Backend forwarding")
	require.Empty(t, upstream.requests)
	require.True(t, service.OpenAIImageGenerationIntentFromContext(c.Request.Context()))
	require.False(t, service.OpenAIImagesEndpointFromContext(c.Request.Context()))
}

func TestAcquireResponsesAccountSlotLegacyRetainsAdmissionSemantics(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, acquired := range []bool{false, true} {
		name := "waiting selection"
		if acquired {
			name = "acquired selection"
		}
		t.Run(name, func(t *testing.T) {
			gw := &service.OpenAIGatewayService{}
			account := quotaSlotTestAccount(t)
			gw.ObserveCodexUsageHeaders(context.Background(), account, quotaSlotTestHeaders())
			cache := &profitCountingConcurrencyCache{}
			h := &OpenAIGatewayHandler{
				gatewayService:    gw,
				concurrencyHelper: NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatClaude, 0),
			}
			var validations atomic.Int64
			selection := &service.AccountSelectionResult{Account: account, Acquired: acquired}
			if acquired {
				selection.ReleaseFunc = func() { cache.accountReleases.Add(1) }
			} else {
				selection.WaitPlan = &service.AccountWaitPlan{
					AccountID: account.ID, MaxConcurrency: 2, Timeout: time.Second, MaxWaiting: 2,
					ValidateAccountForWait: func(context.Context) error {
						validations.Add(1)
						return &service.AccountWaitPlanInvalidError{AccountID: account.ID, Reason: service.AccountWaitPlanInvalidUnschedulable}
					},
				}
			}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			streamStarted := false
			release, result := h.acquireResponsesAccountSlot(c, nil, "", selection, true, &streamStarted, zap.NewNop())
			require.Equal(t, openAISlotAcquireOK, result)
			require.NotNil(t, release)
			require.Zero(t, validations.Load(), "legacy callers retain their existing wait semantics until typed reselection is implemented")
			release()
			require.Equal(t, int64(1), cache.accountReleases.Load())
			require.False(t, c.Writer.Written())
			require.Zero(t, w.Body.Len())
		})
	}
}

func TestOpenAIResponsesRequiredCapabilityForRequest(t *testing.T) {
	require.Equal(t, service.OpenAIEndpointCapabilityResponses, openAIResponsesRequiredCapability(true, service.PlatformOpenAI))
	require.Equal(t, service.OpenAIEndpointCapabilityChatCompletions, openAIResponsesRequiredCapability(false, service.PlatformOpenAI))
	require.Equal(t, service.OpenAIEndpointCapabilityChatCompletions, openAIResponsesRequiredCapability(true, service.PlatformGrok))
	require.Equal(t, service.OpenAIEndpointCapabilityResponses, openAIResponsesRequiredCapabilityForRequest(false, true, service.PlatformOpenAI))
	require.Equal(t, service.OpenAIEndpointCapabilityChatCompletions, openAIResponsesRequiredCapabilityForRequest(false, true, service.PlatformGrok))
}
