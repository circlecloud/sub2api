//go:build unit

package handler

// 槽位终检与 SSE 准入回归：
//   - 槽位获取成功后的利润终检与主 Codex OAuth 准入：释放槽位并要求重选，
//     不提交下游响应，复用完整选号配置与普通账号状态；
//   - 连续 SSE 请求在新耗尽观测后阻止账号再次出站；
//   - openAIResponsesRequiredCapability 的请求能力映射覆盖生图与原生远程压缩。

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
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

func TestAcquireResponsesAccountSlotQuotaRecheckRejectsAcquiredSelection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, endpoint := range []string{"responses", "chat/completions"} {
		for _, tc := range []struct {
			name    string
			change  func(*service.Account)
			blocked bool
		}{
			{name: "exhaustion after selection", blocked: true},
			{name: "credits enabled", change: func(a *service.Account) { a.Extra[service.OpenAIAllowCreditsExtraKey] = true }},
			{name: "credits enabled with upstream rate limit", blocked: true, change: func(a *service.Account) {
				a.Extra[service.OpenAIAllowCreditsExtraKey] = true
				until := time.Now().Add(time.Hour)
				a.RateLimitResetAt = &until
			}},
			{name: "credits enabled with manual pause", blocked: true, change: func(a *service.Account) {
				a.Extra[service.OpenAIAllowCreditsExtraKey] = true
				a.Schedulable = false
			}},
			{name: "credits enabled with overload", blocked: true, change: func(a *service.Account) {
				a.Extra[service.OpenAIAllowCreditsExtraKey] = true
				until := time.Now().Add(time.Hour)
				a.OverloadUntil = &until
			}},
			{name: "web partition", change: func(a *service.Account) { a.Type = service.AccountTypeWeb }},
			{name: "excel partition", change: func(a *service.Account) { a.UpstreamProtocol = service.UpstreamProtocolExcel }},
			{name: "spark partition", change: func(a *service.Account) { a.QuotaDimension = service.QuotaDimensionSpark }},
		} {
			t.Run(endpoint+"/"+tc.name, func(t *testing.T) {
				gw := &service.OpenAIGatewayService{}
				account := quotaSlotTestAccount(t)
				selection := &service.AccountSelectionResult{Account: account, Acquired: true}
				if tc.name == "exhaustion after selection" {
					until := time.Now().Add(time.Hour)
					account.RateLimitResetAt = &until
				}
				if tc.change != nil {
					tc.change(account)
				}
				var accountReleases, proxyReleases atomic.Int64
				plan := &service.AccountWaitPlan{AcquireProxySlot: func(context.Context) (bool, func(), error) {
					return true, func() { proxyReleases.Add(1) }, nil
				}}
				combinedRelease, acquired, err := plan.CompleteAcquire(context.Background(), func() { accountReleases.Add(1) })
				require.NoError(t, err)
				require.True(t, acquired)
				selection.ReleaseFunc = combinedRelease
				h := &OpenAIGatewayHandler{gatewayService: gw}
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/"+endpoint, nil)
				streamStarted := false
				release, status, err := h.acquireResponsesAccountSlotWithDecision(c, nil, "", selection, service.OpenAIAccountScheduleDecision{}, true, &streamStarted, zap.NewNop())
				if tc.blocked {
					require.Equal(t, openAIAccountSlotAcquireRetrySelection, status)
					var invalid *service.AccountWaitPlanInvalidError
					require.ErrorAs(t, err, &invalid)
					require.Equal(t, service.AccountWaitPlanInvalidUnschedulable, invalid.Reason)
					require.Equal(t, account.ID, invalid.AccountID)
					require.Nil(t, release)
				} else {
					require.NoError(t, err)
					require.Equal(t, openAIAccountSlotAcquireSucceeded, status)
					require.NotNil(t, release)
					require.Zero(t, accountReleases.Load())
					release()
				}
				require.False(t, streamStarted)
				require.False(t, c.Writer.Written(), "slot admission must not commit a downstream response")
				require.Zero(t, w.Body.Len())
				require.Equal(t, int64(1), accountReleases.Load())
				require.Equal(t, int64(1), proxyReleases.Load())
			})
		}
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

func TestAcquireResponsesAccountSlotQuotaRecheckUsesSelectedState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name          string
		allow         bool
		tokenFallback bool
		unsupported   bool
		configure     func(*service.Account)
	}{
		{name: "selected credits disabled"},
		{name: "selected credits enabled", allow: true},
		{name: "token identity selected credits disabled", tokenFallback: true},
		{name: "token identity selected credits enabled", allow: true, tokenFallback: true},
		{name: "API key keeps existing admission", unsupported: true, configure: func(a *service.Account) { a.Type = service.AccountTypeAPIKey }},
		{name: "Web keeps existing admission", unsupported: true, configure: func(a *service.Account) { a.Type = service.AccountTypeWeb }},
		{name: "Excel keeps existing admission", unsupported: true, configure: func(a *service.Account) { a.UpstreamProtocol = service.UpstreamProtocolExcel }},
		{name: "Spark keeps existing admission", unsupported: true, configure: func(a *service.Account) { a.QuotaDimension = service.QuotaDimensionSpark }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			allow := tc.allow
			selected := quotaSlotTestAccount(t)
			if tc.configure != nil {
				tc.configure(selected)
			}
			if tc.tokenFallback {
				delete(selected.Credentials, "chatgpt_account_id")
			}
			selected.Extra[service.OpenAIAllowCreditsExtraKey] = allow
			selected.GroupIDs = []int64{71}
			selected.Proxy = &service.Proxy{ID: 17}
			selected.Extra["retained_selection_metadata"] = "selected"
			if !allow && !tc.unsupported {
				resetAt := time.Now().Add(time.Hour)
				selected.RateLimitResetAt = &resetAt
			}
			var reads, releases atomic.Int64
			repo := openAIHandlerAccountRepoStub{getWaitPlanAccountFn: func(_ context.Context, id int64) (*service.Account, error) {
				reads.Add(1)
				require.Equal(t, selected.ID, id)
				return selected, nil
			}}
			gw := service.NewOpenAIGatewayService(repo, nil, nil, nil, nil, nil, nil, &config.Config{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			h := &OpenAIGatewayHandler{gatewayService: gw}
			selection := &service.AccountSelectionResult{Account: selected, Acquired: true, ReleaseFunc: func() { releases.Add(1) }}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			streamStarted := false
			release, status, err := h.acquireResponsesAccountSlotWithDecision(c, nil, "", selection, service.OpenAIAccountScheduleDecision{}, true, &streamStarted, zap.NewNop())
			if allow || tc.unsupported {
				require.NoError(t, err)
				require.Equal(t, openAIAccountSlotAcquireSucceeded, status)
				require.NotNil(t, release)
				require.Zero(t, releases.Load())
				release()
			} else {
				require.Equal(t, openAIAccountSlotAcquireRetrySelection, status)
				var invalid *service.AccountWaitPlanInvalidError
				require.ErrorAs(t, err, &invalid)
				require.Equal(t, service.AccountWaitPlanInvalidUnschedulable, invalid.Reason)
				require.Nil(t, release)
			}
			require.Zero(t, reads.Load(), "slot admission reuses the selected account")
			require.Equal(t, int64(1), releases.Load())
			require.Same(t, selected, selection.Account, "slot admission retains the complete selected routing configuration")
			require.Equal(t, int64(17), selection.Account.Proxy.ID)
			require.Equal(t, []int64{71}, selection.Account.GroupIDs)
			require.Equal(t, "selected", selection.Account.Extra["retained_selection_metadata"])
			require.False(t, c.Writer.Written())
			require.Zero(t, w.Body.Len())
		})
	}
}

type quotaSlotSequentialRepo struct {
	openAIHandlerAccountRepoStub
	mu             sync.Mutex
	snapshotWrites chan float64
}

func (r *quotaSlotSequentialRepo) snapshot() openAIHandlerAccountRepoStub {
	r.mu.Lock()
	defer r.mu.Unlock()
	accounts := append([]service.Account(nil), r.accounts...)
	for i := range accounts {
		accounts[i].Extra = maps.Clone(accounts[i].Extra)
		accounts[i].Credentials = maps.Clone(accounts[i].Credentials)
	}
	return openAIHandlerAccountRepoStub{accounts: accounts}
}

func (r *quotaSlotSequentialRepo) GetByID(ctx context.Context, id int64) (*service.Account, error) {
	return r.snapshot().GetByID(ctx, id)
}

func (r *quotaSlotSequentialRepo) GetWaitPlanAccount(ctx context.Context, id int64) (*service.Account, error) {
	return r.GetByID(ctx, id)
}

func (r *quotaSlotSequentialRepo) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]service.Account, error) {
	return r.snapshot().ListSchedulableByGroupIDAndPlatform(ctx, groupID, platform)
}

func (r *quotaSlotSequentialRepo) ListSchedulableByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	return r.snapshot().ListSchedulableByPlatform(ctx, platform)
}

func (r *quotaSlotSequentialRepo) ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	return r.snapshot().ListSchedulableUngroupedByPlatform(ctx, platform)
}

func (r *quotaSlotSequentialRepo) UpdateExtra(ctx context.Context, id int64, updates map[string]any) error {
	r.mu.Lock()
	err := r.openAIHandlerAccountRepoStub.UpdateExtra(ctx, id, updates)
	r.mu.Unlock()
	if used, ok := updates["codex_primary_used_percent"].(float64); err == nil && ok && r.snapshotWrites != nil {
		select {
		case r.snapshotWrites <- used:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

func (r *quotaSlotSequentialRepo) waitForSnapshot(t *testing.T, used float64) {
	t.Helper()
	// Match the production snapshot writer's budget; the channel, not elapsed time,
	// establishes that the real Extra update has completed before the next request.
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case actual := <-r.snapshotWrites:
		require.Equal(t, used, actual)
	case <-timer.C:
		t.Fatal("Codex usage snapshot was not persisted")
	}
}

func (r *quotaSlotSequentialRepo) SetRateLimited(_ context.Context, id int64, resetAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			now := time.Now()
			r.accounts[i].RateLimitedAt, r.accounts[i].RateLimitResetAt = &now, &resetAt
			r.accounts[i].UpdatedAt = now
		}
	}
	return nil
}

func TestOpenAIResponsesSSEQuotaRecheckAfterNewExhaustion(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(9050)
	account := quotaSlotTestAccount(t)
	account.GroupIDs = []int64{groupID}
	account.Extra[service.OpenAIAllowCreditsExtraKey] = true
	account.Extra["codex_credits_scope"] = fmt.Sprintf("%d:%s", account.ID, account.GetChatGPTAccountID())
	account.Extra["codex_credits_snapshot"] = map[string]any{"credits": map[string]any{"has_credits": true}, "fetched_at": time.Now().Unix()}
	repo := &quotaSlotSequentialRepo{
		openAIHandlerAccountRepoStub: openAIHandlerAccountRepoStub{accounts: []service.Account{*account}},
		snapshotWrites:               make(chan float64, 2),
	}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	slots := &concurrencyCacheMock{
		acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
	}
	concurrency := service.NewConcurrencyService(slots)
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK, headers: quotaSlotTestHeaders(),
		body: "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_quota_switch\",\"object\":\"response\",\"model\":\"gpt-5.4\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n",
	}
	// The new exhaustion belongs to the second accepted request, not its predecessor.
	healthyHeaders := quotaSlotTestHeaders()
	healthyHeaders.Set("X-Codex-Primary-Used-Percent", "10")
	upstream.responses = []openAIHandlerHTTPUpstreamStub{{
		statusCode: http.StatusOK, headers: healthyHeaders, body: upstream.body,
	}}
	gateway := service.NewOpenAIGatewayService(repo, nil, nil, nil, nil, nil, nil, cfg, nil, concurrency, service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, nil, nil, nil, nil)
	h := NewOpenAIGatewayHandler(gateway, nil, concurrency, billing, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
	request := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(`{"model":"gpt-5.4","input":"hi","stream":true}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 905, GroupID: &groupID, User: &service.User{ID: 1}})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		h.Responses(c)
		return w
	}
	first := request()
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	require.Contains(t, first.Header().Get("Content-Type"), "text/event-stream")
	require.Contains(t, first.Body.String(), "response.completed")
	require.Equal(t, []int64{account.ID}, upstream.accountIDs)
	repo.waitForSnapshot(t, 10)
	require.NoError(t, repo.UpdateExtra(context.Background(), account.ID, map[string]any{service.OpenAIAllowCreditsExtraKey: false}))
	latest, err := repo.GetByID(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, false, latest.Extra[service.OpenAIAllowCreditsExtraKey])
	require.Equal(t, float64(10), latest.Extra["codex_primary_used_percent"])
	require.Nil(t, latest.RateLimitResetAt, "changing credits permission does not replay the cached snapshot")
	second := request()
	require.Equal(t, http.StatusOK, second.Code, second.Body.String())
	require.Contains(t, second.Body.String(), "response.completed", "the accepted response completes before its new exhausted observation blocks later requests")
	repo.waitForSnapshot(t, 100)
	latest, err = repo.GetByID(context.Background(), account.ID)
	require.NoError(t, err)
	require.NotNil(t, latest.RateLimitResetAt, "the new exhausted observation arms ordinary account admission")
	third := request()
	require.GreaterOrEqual(t, third.Code, http.StatusBadRequest, third.Body.String())
	require.Equal(t, []int64{account.ID, account.ID}, upstream.accountIDs, "the request after the new exhausted observation must not reach upstream")
}

func TestOpenAIResponsesRequiredCapabilityForRequest(t *testing.T) {
	require.Equal(t, service.OpenAIEndpointCapabilityResponses, openAIResponsesRequiredCapability(true, service.PlatformOpenAI))
	require.Equal(t, service.OpenAIEndpointCapabilityChatCompletions, openAIResponsesRequiredCapability(false, service.PlatformOpenAI))
	require.Equal(t, service.OpenAIEndpointCapabilityChatCompletions, openAIResponsesRequiredCapability(true, service.PlatformGrok))
	require.Equal(t, service.OpenAIEndpointCapabilityResponses, openAIResponsesRequiredCapabilityForRequest(false, true, service.PlatformOpenAI))
	require.Equal(t, service.OpenAIEndpointCapabilityChatCompletions, openAIResponsesRequiredCapabilityForRequest(false, true, service.PlatformGrok))
}
