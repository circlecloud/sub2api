package service

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestExcelRuntimeSelectionRefreshesSharedConfig(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy", true: "advanced"}[advanced], func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
			parent, shadow, _ := excelResourceAccounts()
			gid := int64(91900)
			shadow.GroupIDs = []int64{gid}
			parent.GroupIDs = []int64{gid}
			parent.Schedulable = false
			parent.Concurrency, parent.Priority = 3, 7
			parent.Extra = map[string]any{"openai_long_context_billing_enabled": true}
			shadow.Concurrency, shadow.Priority = 4, -3
			shadow.RateMultiplier, shadow.LoadFactor = floatPtr(9), intPtr(6)
			parent.RateMultiplier, parent.LoadFactor = floatPtr(0.4), intPtr(2)
			// Stale copied quota must not exclude a route whose parent has recovered.
			shadow.Extra = map[string]any{"auto_pause_5h_threshold": 0.9, "codex_usage_updated_at": time.Now().Format(time.RFC3339), "codex_5h_used_percent": 99.0, "codex_5h_reset_at": time.Now().Add(time.Hour).Format(time.RFC3339)}
			repo := &schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *shadow}}
			slots := &excelSharedSlotCache{active: map[int64]int{}}
			svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), cfg: &config.Config{}, cache: &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}, concurrencyService: NewConcurrencyService(slots)}
			if advanced {
				svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
			}
			selectRoute := func() *Account {
				selected, _, err := svc.SelectAccountWithScheduler(context.Background(), &gid, "", "", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false)
				require.NoError(t, err)
				require.NotNil(t, selected)
				require.True(t, selected.Acquired)
				selected.ReleaseFunc()
				return selected.Account
			}
			first := selectRoute()
			require.Equal(t, shadow.Concurrency, first.Concurrency)
			require.Equal(t, shadow.RateMultiplier, first.RateMultiplier)
			require.Equal(t, shadow.LoadFactor, first.LoadFactor)
			require.Equal(t, 0.4, *first.effectiveLedgerRateMultiplier())
			require.Equal(t, shadow.ID, first.SchedulingAccountID())
			require.Equal(t, shadow.Priority, first.Priority)
			repo.accounts[0].Concurrency, repo.accounts[0].Priority = 8, 2
			repo.accounts[0].RateMultiplier, repo.accounts[0].LoadFactor = floatPtr(0.6), intPtr(11)
			repo.accounts[0].Extra["openai_long_context_billing_enabled"] = false
			next := selectRoute()
			require.Equal(t, shadow.Concurrency, next.Concurrency)
			require.Equal(t, shadow.RateMultiplier, next.RateMultiplier)
			require.Equal(t, shadow.LoadFactor, next.LoadFactor)
			require.Equal(t, 0.6, *next.effectiveLedgerRateMultiplier())
			require.Equal(t, shadow.Priority, next.Priority)
			require.Equal(t, false, next.Extra["openai_long_context_billing_enabled"])
			require.NotContains(t, next.Extra, "auto_pause_5h_threshold")
			require.Equal(t, true, first.Extra["openai_long_context_billing_enabled"])
			require.Equal(t, 4, repo.accounts[1].Concurrency)
			require.Equal(t, 99.0, repo.accounts[1].Extra["codex_5h_used_percent"])
			require.NotEmpty(t, slots.limits)
			for _, limit := range slots.limits {
				require.Equal(t, shadow.Concurrency, limit)
			}
			repo.accounts[1].Concurrency, repo.accounts[1].Priority = 5, -7
			repo.accounts[1].RateMultiplier, repo.accounts[1].LoadFactor = floatPtr(8), intPtr(10)
			updated := selectRoute()
			require.Equal(t, 5, updated.Concurrency)
			require.Equal(t, -7, updated.Priority)
			require.Equal(t, 8.0, *updated.RateMultiplier)
			require.Equal(t, 10, *updated.LoadFactor)
			require.Contains(t, slots.limits, 5)
		})
	}
}

func TestExcelRuntimeHydrationDoesNotWriteSourceCache(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	parent.Concurrency = 17
	parent.Extra = map[string]any{"openai_long_context_billing_enabled": true}
	shadow.Extra = map[string]any{"openai_long_context_billing_enabled": false}
	shadow.Concurrency = 99
	cache := &openAISnapshotCacheStub{accountsByID: map[int64]*Account{shadow.ID: shadow}}
	repo := &excelResourceAccountRepo{parent: parent, route: shadow}
	svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), schedulerSnapshot: &SchedulerSnapshotService{cache: cache}}
	req := OpenAIAccountScheduleRequest{Platform: PlatformOpenAI, RequestedModel: "gpt-5.6-sol"}
	got, err := svc.resolveFreshSchedulableOpenAIAccountForScheduleWithError(context.Background(), shadow, req, false)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, shadow.Concurrency, got.Concurrency)
	require.Equal(t, true, got.Extra["openai_long_context_billing_enabled"])
	got.Extra["new"] = "runtime"
	require.Equal(t, 99, cache.accountsByID[shadow.ID].Concurrency)
	require.Equal(t, false, shadow.Extra["openai_long_context_billing_enabled"])
	require.NotContains(t, shadow.Extra, "new")
	require.NotContains(t, parent.Extra, "new")
	require.Empty(t, cache.setBuckets)
	require.Empty(t, repo.extraUpdated)
}

func TestExcelRuntimeLegacySortUsesRoutePriority(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
	parent, shadow, _ := excelResourceAccounts()
	gid := int64(91900)
	parent.Schedulable = false
	shadow.GroupIDs = []int64{gid}
	shadow.Priority = -100
	parent.Priority = 20
	other := *parent
	other.ID = parent.ID + 10
	other.Schedulable = true
	other.Priority = 10
	other.GroupIDs = []int64{gid}
	other.Credentials = map[string]any{"model_mapping": map[string]any{"gpt-5.6-sol": "gpt-5.6-sol"}, "refresh_token": "other-refresh"}
	repo := &schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *shadow, other}}
	svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), cfg: &config.Config{}, cache: &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}}
	selectID := func() int64 {
		got, _, err := svc.SelectAccountWithScheduler(context.Background(), &gid, "", "", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false)
		require.NoError(t, err)
		require.NotNil(t, got)
		if got.ReleaseFunc != nil {
			got.ReleaseFunc()
		}
		return got.Account.ID
	}
	require.Equal(t, shadow.ID, selectID())
	repo.accounts[0].Priority = 1
	require.Equal(t, shadow.ID, selectID())
	repo.accounts[1].Priority = 30
	require.Equal(t, other.ID, selectID())
}

func TestExcelRuntimeSchedulingParentFailureCannotUseOldSnapshot(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	repo := &excelResourceAccountRepo{parent: parent, err: errors.New("offline")}
	svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo)}
	req := OpenAIAccountScheduleRequest{Platform: PlatformOpenAI, RequestedModel: "gpt-5.6-sol"}
	require.Nil(t, svc.resolveFreshSchedulableOpenAIAccountForSchedule(context.Background(), shadow, req, false))
}

func TestExcelRuntimeForwardReadsParentPerRequest(t *testing.T) {
	for _, ingress := range []string{"responses", "chat", "messages"} {
		t.Run(ingress, func(t *testing.T) {
			parent, shadow := excelTestParent(), excelTestAccount()
			parent.Proxy = &Proxy{ID: 77, Protocol: ProxyProtocolHTTP, Host: "proxy.example", Port: 8080}
			parent.ProxyID = &parent.Proxy.ID
			parent.Credentials["user_agent"] = "first-ua"
			parent.Credentials[credKeyHeaderOverrideEnabled] = true
			parent.Credentials[credKeyHeaderOverrides] = map[string]any{"x-parent": "must-not-inherit"}
			shadow.Credentials[credKeyHeaderOverrideEnabled] = true
			shadow.Credentials[credKeyHeaderOverrides] = map[string]any{"x-local": "route"}
			repo := &excelResourceAccountRepo{parent: parent, route: shadow}
			transport := &excelTestHTTP{do: func(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
				require.Equal(t, parent.ID, id)
				require.Equal(t, parent.Concurrency, concurrency)
				require.Equal(t, parent.GetOpenAIUserAgent(), req.Header.Get("User-Agent"))
				require.Equal(t, []string{"route"}, req.Header[resolveWireCasing("x-local")])
				require.NotContains(t, req.Header, resolveWireCasing("x-parent"))
				require.Empty(t, proxy, "Excel without a local proxy is direct independently of its parent")
				return excelTestSSE(t), nil
			}}
			svc := excelPublicTestService(t, transport)
			svc.accountRepo = repo
			raw := excelJSON(t, excelPublicRequest(ingress, false))
			forward := func() {
				c, _ := excelTestContext(string(raw))
				c.Set("api_key", &APIKey{ID: 12, UserID: 11})
				result, err := excelPublicForward(svc, c, shadow, raw, ingress)
				require.NoError(t, err)
				require.True(t, result.StreamCompleted)
			}
			forward()
			parent.Concurrency = 9
			parent.Proxy, parent.ProxyID = nil, nil
			delete(parent.Credentials, "user_agent")
			forward()
			require.Equal(t, 2, transport.calls)
			require.Contains(t, repo.reads, shadow.ID, "sending rechecks the shadow's current ordinary state")
			require.GreaterOrEqual(t, len(repo.reads), 4, "each send resolves current route and credential source")
			require.NotContains(t, shadow.Credentials, "user_agent")
			require.NotContains(t, shadow.Credentials, "access_token")
			require.Nil(t, shadow.Proxy)
			require.Empty(t, repo.extraUpdated)
			repo.err = errors.New("parent offline")
			c, w := excelTestContext(string(raw))
			c.Set("api_key", &APIKey{ID: 12, UserID: 11})
			result, err := excelPublicForward(svc, c, shadow, raw, ingress)
			require.Error(t, err)
			require.Nil(t, result)
			require.Equal(t, http.StatusServiceUnavailable, w.Code)
			require.Equal(t, 2, transport.calls)
		})
	}
}

func TestExcelOrdinarySchedulingSkipsShadowCooldowns(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy", true: "advanced"}[advanced], func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
			parent, shadow, _ := excelResourceAccounts()
			gid := int64(91900)
			parent.Schedulable = false
			shadow.GroupIDs = []int64{gid}
			future := time.Now().Add(time.Hour)
			accounts := []Account{*parent}
			for index := 0; index < 12; index++ {
				candidate := *shadow
				candidate.ID += int64(index)
				candidate.Priority = index
				if index < 10 {
					candidate.RateLimitResetAt = &future
				} else if index == 10 {
					candidate.TempUnschedulableUntil = &future
				}
				accounts = append(accounts, candidate)
			}
			repo := &schedulerTestOpenAIAccountRepo{accounts: accounts}
			slots := &excelSharedSlotCache{active: map[int64]int{}}
			limiter := &RateLimitService{accountRepo: repo}
			if advanced {
				limiter = newOpenAIAdvancedSchedulerRateLimitService("true")
			}
			svc := &OpenAIGatewayService{accountRepo: repo, cfg: &config.Config{}, rateLimitService: limiter,
				cache: &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}, concurrencyService: NewConcurrencyService(slots)}
			selected, decision, err := svc.SelectAccountWithScheduler(context.Background(), &gid, "", "", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false)
			require.NoError(t, err)
			require.NotNil(t, selected)
			require.Equal(t, accounts[12].ID, selected.Account.ID)
			if advanced {
				require.Equal(t, 1, decision.CandidateCount, "cooling and paused shadows must be removed before scoring and Top-K")
				require.Equal(t, 1, decision.TopK)
			}
			if selected.ReleaseFunc != nil {
				selected.ReleaseFunc()
			}
			repo.accounts[12].RateLimitResetAt = &future
			selected, _, err = svc.SelectAccountWithScheduler(context.Background(), &gid, "", "", "gpt-5.6-sol", nil, OpenAIUpstreamTransportAny, false)
			require.Error(t, err)
			require.Nil(t, selected)
		})
	}
}

func TestExcelSelectedShadowDBRecheckRejectsRuntimeChanges(t *testing.T) {
	for _, state := range []string{"rate limit", "temporary pause"} {
		t.Run(state, func(t *testing.T) {
			parent, shadow, _ := excelResourceAccounts()
			gid := int64(91900)
			shadow.GroupIDs = []int64{gid}
			repo := &schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *shadow}}
			svc := &OpenAIGatewayService{accountRepo: repo, cfg: &config.Config{}}
			selected, err := svc.resolveOpenAIExcelSchedulingAccount(context.Background(), shadow)
			require.NoError(t, err)
			future := time.Now().Add(time.Hour)
			if state == "rate limit" {
				repo.accounts[1].RateLimitResetAt = &future
			} else {
				repo.accounts[1].TempUnschedulableUntil = &future
			}
			request := OpenAIAccountScheduleRequest{GroupID: &gid, Platform: PlatformOpenAI, RequestedModel: "gpt-5.6-sol"}
			latest, err := svc.recheckSelectedOpenAIAccountFromDBForScheduleWithError(context.Background(), selected, request, false)
			require.NoError(t, err)
			require.Nil(t, latest, "the authoritative pre-selection check must reject the changed shadow")
			_, err = svc.recheckExcelSelectionForAdmission(context.Background(), selected, selected.Concurrency)
			require.Error(t, err, "queued selections use the same ordinary shadow state")
			_, _, err = svc.resolveExcelForwardAccount(context.Background(), selected)
			require.Error(t, err, "sending cannot reuse the stale healthy projection")
		})
	}
}

func TestExcelForcedImageSchedulingHydratesDefaultModels(t *testing.T) {
	for _, tc := range []struct {
		plan     string
		advanced bool
	}{
		{"free", false},
		{"plus", true},
	} {
		t.Run(tc.plan, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
			parent, shadow, _ := excelResourceAccounts()
			parent.Schedulable = false
			parent.Credentials["plan_type"] = tc.plan
			gid := int64(91900)
			shadow.GroupIDs = []int64{gid}
			shadow.Credentials = map[string]any{}
			defaults := map[string]string{SettingKeyOpenAIExcelFreeModels: `[]`, SettingKeyOpenAIExcelPaidModels: `[]`}
			key := SettingKeyOpenAIExcelPaidModels
			if tc.plan == "free" {
				key = SettingKeyOpenAIExcelFreeModels
			}
			defaults[key] = `["gpt-image-2"]`
			settings := excelRuntimeSettings(t, "[]", "50", "error")
			for settingKey, value := range defaults {
				require.NoError(t, settings.settingRepo.Set(context.Background(), settingKey, value))
			}
			repo := &schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *shadow}}
			slots := &excelSharedSlotCache{active: map[int64]int{}}
			limiter := newExcelTestRateLimiter(t, repo)
			if tc.advanced {
				limiter = newOpenAIAdvancedSchedulerRateLimitService("true")
			}
			svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: limiter, cfg: &config.Config{},
				settingService: settings,
				cache:          &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}, concurrencyService: NewConcurrencyService(slots)}
			ctx := WithOpenAIForcedImageToolTask(WithOpenAIImageGenerationToolMode(WithOpenAIImageGenerationIntent(context.Background()), OpenAIImageGenerationToolForced), excelImageTaskFixture())
			selected, _, err := svc.SelectAccountWithScheduler(ctx, &gid, "", "", "gpt-6-luna", nil, OpenAIUpstreamTransportAny, false)
			require.NoError(t, err)
			require.NotNil(t, selected)
			require.Equal(t, shadow.ID, selected.Account.ID)
			require.True(t, selected.Account.excelParentResolved)
			require.True(t, openAIForcedImageToolExcelPlanValid(ctx, selected.Account))
			_, err = resolveExcelUpstreamModel(selected.Account, "gpt-6-luna")
			require.Error(t, err, "forced-image admission must use the derived image model, not require the original text model")
			selected.ReleaseFunc()
			require.Empty(t, repo.accounts[1].Credentials, "hydration must not persist default model mappings")
			until := time.Now().Add(time.Hour)
			repo.accounts[1].TempUnschedulableUntil = &until
			selected, _, err = svc.SelectAccountWithScheduler(ctx, &gid, "", "", "gpt-6-luna", nil, OpenAIUpstreamTransportAny, false)
			require.Error(t, err)
			require.Nil(t, selected, "default-model routes still use ordinary temporary-state filtering")
			repo.accounts[1].TempUnschedulableUntil = nil
			repo.accounts[1].Credentials = map[string]any{"model_mapping": map[string]any{"gpt-6-luna": "gpt-6-luna"}}
			selected, _, err = svc.SelectAccountWithScheduler(ctx, &gid, "", "", "gpt-6-luna", nil, OpenAIUpstreamTransportAny, false)
			require.Error(t, err)
			require.Nil(t, selected, "an enabled text model cannot bypass the forced image model whitelist")
		})
	}
}

func TestExcelSchedulingChecksEffectiveModelRetirement(t *testing.T) {
	for _, tc := range []struct {
		name      string
		requested string
		mapping   map[string]any
		allowed   bool
	}{
		{"retired default", "gpt-5.5", nil, false},
		{"retired target", "alias", map[string]any{"alias": "gpt-5.5"}, false},
		{"replacement target", "gpt-5.5", map[string]any{"gpt-5.5": "custom-excel-target"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetOpenAIAdvancedSchedulerSettingCacheForTest()
			t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
			parent, shadow, _ := excelResourceAccounts()
			parent.Schedulable = false
			parent.Credentials["plan_type"] = "plus"
			gid := int64(91900)
			shadow.GroupIDs = []int64{gid}
			shadow.Credentials = map[string]any{}
			if tc.mapping != nil {
				shadow.Credentials["model_mapping"] = tc.mapping
			}
			repo := &schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *shadow}}
			settings := excelRuntimeSettings(t, "[]", "50", "error")
			require.NoError(t, settings.settingRepo.Set(context.Background(), SettingKeyOpenAIExcelPaidModels, `["gpt-5.5"]`))
			svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newOpenAIAdvancedSchedulerRateLimitService("true"), cfg: &config.Config{},
				settingService: settings,
				cache:          &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}, concurrencyService: NewConcurrencyService(&excelSharedSlotCache{active: map[int64]int{}})}
			selected, _, err := svc.SelectAccountWithScheduler(context.Background(), &gid, "", "", tc.requested, nil, OpenAIUpstreamTransportAny, false)
			if !tc.allowed {
				require.Error(t, err)
				require.Nil(t, selected)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, selected)
			require.Equal(t, shadow.ID, selected.Account.ID)
			selected.ReleaseFunc()
		})
	}
}
