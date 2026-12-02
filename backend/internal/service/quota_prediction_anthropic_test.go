package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type anthropicWindowStatsRepo struct {
	predictionIntervalStub
	starts      []time.Time
	windowStats func(time.Time) *usagestats.AccountStats
}

func (r *anthropicWindowStatsRepo) GetAccountWindowStats(_ context.Context, _ int64, start time.Time) (*usagestats.AccountStats, error) {
	r.starts = append(r.starts, start)
	if r.windowStats != nil {
		return r.windowStats(start), nil
	}
	requests := int64(50)
	if time.Since(start) > 24*time.Hour {
		requests = 700
	}
	return &usagestats.AccountStats{Requests: requests, Tokens: requests * 100, Cost: float64(requests) / 10, StandardCost: float64(requests) / 20, UserCost: float64(requests) / 100}, nil
}

type anthropicSamplingRepo struct {
	sessionWindowSyncRepo
	rateLimitCalls int
	rateLimitReset time.Time
}

func (r *anthropicSamplingRepo) SetRateLimited(_ context.Context, _ int64, reset time.Time) error {
	r.rateLimitCalls++
	r.rateLimitReset = reset
	return nil
}
func (r *anthropicSamplingRepo) UpdateSessionWindow(context.Context, int64, *time.Time, *time.Time, string) error {
	return nil
}

func TestClaudeQuotaPredictionUsageSamplingAndWindowCache(t *testing.T) {
	ctx := context.Background()
	t.Run("active passive and cached reads retain independent windows", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Second)
		at := now.Add(-2 * time.Minute)
		reset5, reset7 := now.Add(4*time.Hour), now.Add(6*24*time.Hour)
		var response ClaudeUsageResponse
		require.NoError(t, json.Unmarshal([]byte(fmt.Sprintf(`{"five_hour":{"utilization":20,"resets_at":%q},"seven_day":{"utilization":40,"resets_at":%q},"seven_day_sonnet":{"utilization":10,"resets_at":%q}}`, reset5.Format(time.RFC3339), reset7.Format(time.RFC3339), reset7.Format(time.RFC3339))), &response))
		response.sampledAt = at
		repo := &anthropicWindowStatsRepo{predictionIntervalStub: predictionIntervalStub{stats: &usagestats.AccountStats{Requests: 20, Tokens: 200, Cost: 2, StandardCost: 1, UserCost: 0.5}}}
		accounts := &sessionWindowSyncRepo{}
		cache := NewUsageCache()
		predictions := &predictionMemoryCache{}
		service := &AccountUsageService{cache: cache, accountRepo: accounts, usageLogRepo: repo, quotaPredictionService: NewQuotaPredictionService(predictions, repo)}
		account := &Account{ID: 201, Platform: PlatformAnthropic, Type: AccountTypeOAuth, CreatedAt: now.Add(-30 * 24 * time.Hour), Extra: map[string]any{}}
		cache.apiCache.Store(account.ID, &apiUsageCache{response: &response, timestamp: at})
		active, err := service.getUsageForAccount(ctx, account, false)
		require.NoError(t, err)
		require.EqualValues(t, 50, active.FiveHour.WindowStats.Requests)
		require.EqualValues(t, 700, active.SevenDay.WindowStats.Requests)
		require.Equal(t, 300, *active.FiveHour.WindowMinutes)
		require.Equal(t, 10080, *active.SevenDay.WindowMinutes)
		require.NotNil(t, active.SevenDay.Prediction.Current)
		require.Nil(t, active.SevenDaySonnet.WindowStats)
		require.Nil(t, active.SevenDaySonnet.Prediction)
		require.Equal(t, reset5.Add(-5*time.Hour), repo.starts[0])
		require.Equal(t, reset7.Add(-7*24*time.Hour), repo.starts[1])
		for key, value := range accounts.extraUpdates[0] {
			account.Extra[key] = value
		}
		passive, err := service.getPassiveUsageForAccount(ctx, account)
		require.NoError(t, err)
		require.Equal(t, at, *passive.FiveHour.UtilizationSampledAt)
		require.Equal(t, at, *passive.SevenDay.UtilizationSampledAt)
		require.Equal(t, active.SevenDay.WindowStats, passive.SevenDay.WindowStats)
		cached, err := service.getCachedUsageForAccount(ctx, account)
		require.NoError(t, err)
		require.Equal(t, at, *cached.SevenDay.UtilizationSampledAt)
		require.Equal(t, at, *cached.UpdatedAt)
		require.Len(t, repo.starts, 2)
		// A changed 5h boundary invalidates only that window's cached interval.
		newReset := now.Add(5*time.Hour - time.Second)
		active.FiveHour = &UsageProgress{Utilization: 21, ResetsAt: &newReset}
		markAnthropicActiveSample(active.FiveHour, 300, true, now)
		service.addAnthropicWindowUsage(ctx, account, active, now)
		require.Len(t, repo.starts, 3)
		require.Equal(t, newReset.Add(-5*time.Hour), repo.starts[2])
		// Missing percentages are not zero-valued samples; a real zero is paired.
		var partial ClaudeUsageResponse
		require.NoError(t, json.Unmarshal([]byte(fmt.Sprintf(`{"five_hour":{"resets_at":%q},"seven_day":{"utilization":0,"resets_at":%q}}`, newReset.Format(time.RFC3339), reset7.Format(time.RFC3339))), &partial))
		partial.sampledAt = now
		missing := service.buildUsageInfo(&partial, &now)
		require.Nil(t, missing.FiveHour.UtilizationSampledAt)
		require.NotNil(t, missing.SevenDay.UtilizationSampledAt)
		service.syncActiveToPassive(ctx, account, missing)
		require.Nil(t, accounts.extraUpdates[len(accounts.extraUpdates)-1][anthropicSampleExtraKey("5h")])
	})
	t.Run("shared exhaustion samples before the upstream error limit return", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Second)
		reset5, reset7 := now.Add(2*time.Hour), now.Add(4*24*time.Hour)
		accounts := &anthropicSamplingRepo{}
		rate := &RateLimitService{accountRepo: accounts}
		account := &Account{ID: 203, Platform: PlatformAnthropic, Type: AccountTypeOAuth, CreatedAt: now.Add(-30 * 24 * time.Hour), Extra: map[string]any{}}
		headers := http.Header{}
		headers.Set("anthropic-ratelimit-unified-5h-status", "allowed")
		headers.Set("anthropic-ratelimit-unified-5h-utilization", "0.5")
		headers.Set("anthropic-ratelimit-unified-5h-reset", fmt.Sprint(reset5.Unix()))
		headers.Set("anthropic-ratelimit-unified-7d-status", "rejected")
		headers.Set("anthropic-ratelimit-unified-7d-utilization", "1")
		headers.Set("anthropic-ratelimit-unified-7d-reset", fmt.Sprint(reset7.Unix()))
		require.False(t, rate.HandleUpstreamError(ctx, account, http.StatusTooManyRequests, headers, []byte(`{"error":{"type":"rate_limit_error"}}`)))
		require.Equal(t, 1, accounts.rateLimitCalls)
		require.True(t, reset7.Equal(accounts.rateLimitReset))
		require.Len(t, accounts.extraUpdates, 1, "one response must produce one usage snapshot write")
		for key, value := range accounts.extraUpdates[0] {
			account.Extra[key] = value
		}
		info := &UsageInfo{}
		applyAnthropicPassiveSamples(info, account.Extra, time.Now())
		require.NotNil(t, info.FiveHour.UtilizationSampledAt)
		require.NotNil(t, info.SevenDay.UtilizationSampledAt)
		require.EqualValues(t, 50, info.FiveHour.Utilization)
		require.EqualValues(t, 100, info.SevenDay.Utilization)
		require.True(t, reset5.Equal(*info.FiveHour.ResetsAt))
		require.True(t, reset7.Equal(*info.SevenDay.ResetsAt))
		cache := &predictionMemoryCache{}
		logs := &anthropicWindowStatsRepo{predictionIntervalStub: predictionIntervalStub{stats: &usagestats.AccountStats{Requests: 10}}}
		engine := NewQuotaPredictionService(cache, logs)
		service := &AccountUsageService{usageLogRepo: logs, quotaPredictionService: engine}
		service.addAnthropicWindowUsage(ctx, account, info, time.Now())
		require.EqualValues(t, 50, info.FiveHour.WindowStats.Requests)
		require.Equal(t, reset5.Add(-5*time.Hour), logs.starts[0])
		doc, err := cache.Get(ctx, account.ID, anthropicQuotaSevenDayScope)
		require.NoError(t, err)
		require.NotNil(t, doc.Current)
		require.Equal(t, 10080, doc.Current.WindowMinutes)
		require.Equal(t, info.SevenDay.Utilization, doc.Current.Latest.Percent)
		require.True(t, info.SevenDay.ResetsAt.Equal(doc.Current.ResetAt))
		require.True(t, info.SevenDay.UtilizationSampledAt.Equal(doc.Current.Latest.Time))
	})
	t.Run("weekly-only success and 429 headers require complete tuples", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Second)
		accounts := &anthropicSamplingRepo{}
		rate := &RateLimitService{accountRepo: accounts}
		account := &Account{ID: 202, Platform: PlatformAnthropic, Type: AccountTypeOAuth, CreatedAt: now.Add(-30 * 24 * time.Hour), Extra: map[string]any{}}
		headers := http.Header{}
		headers.Set("anthropic-ratelimit-unified-7d-utilization", "0")
		headers.Set("anthropic-ratelimit-unified-7d-reset", fmt.Sprint(now.Add(6*24*time.Hour).Unix()))
		rate.UpdateSessionWindow(ctx, account, headers)
		require.Len(t, accounts.extraUpdates, 1)
		for key, value := range accounts.extraUpdates[0] {
			account.Extra[key] = value
		}
		info := &UsageInfo{}
		applyAnthropicPassiveSamples(info, account.Extra, time.Now())
		require.NotNil(t, info.SevenDay.UtilizationSampledAt)
		require.Zero(t, info.SevenDay.Utilization)
		original := *info.SevenDay.UtilizationSampledAt
		// A reset-only response clears the tuple, rather than pairing with old 0%.
		headers.Del("anthropic-ratelimit-unified-7d-utilization")
		rate.UpdateSessionWindow(ctx, account, headers)
		for key, value := range accounts.extraUpdates[1] {
			account.Extra[key] = value
		}
		info = &UsageInfo{SevenDay: buildPassiveUsageWindow(account.Extra, "passive_usage_7d_utilization", "passive_usage_7d_reset")}
		applyAnthropicPassiveSamples(info, account.Extra, time.Now())
		require.Nil(t, info.SevenDay.UtilizationSampledAt)
		headers.Set("anthropic-ratelimit-unified-7d-utilization", "0.6")
		headers.Set("anthropic-ratelimit-unified-7d-status", "rejected")
		require.False(t, rate.HandleUpstreamError(ctx, account, http.StatusTooManyRequests, headers, nil))
		last := accounts.extraUpdates[len(accounts.extraUpdates)-1]
		require.NotNil(t, last[anthropicSampleExtraKey("7d")])
		for key, value := range last {
			account.Extra[key] = value
		}
		info = &UsageInfo{}
		applyAnthropicPassiveSamples(info, account.Extra, time.Now())
		require.EqualValues(t, 60, info.SevenDay.Utilization)
		// An expired tuple retains its original timestamp but cannot seed a cycle.
		tuple := account.Extra[anthropicSampleExtraKey("7d")].(map[string]any)
		staleAt := original.Add(-6 * time.Minute)
		tuple["sampled_at"] = staleAt.Format(time.RFC3339Nano)
		info = &UsageInfo{}
		applyAnthropicPassiveSamples(info, account.Extra, time.Now())
		require.Equal(t, staleAt, *info.SevenDay.UtilizationSampledAt)
		cache := &predictionMemoryCache{}
		engine := NewQuotaPredictionService(cache, nil)
		view := engine.ObserveTarget(ctx, anthropicQuotaPredictionTarget(account, anthropicQuotaSevenDayScope), anthropicQuotaSample(info.SevenDay, 10080), time.Now())
		require.Nil(t, view.Current)
		doc, err := cache.Get(ctx, account.ID, anthropicQuotaSevenDayScope)
		require.NoError(t, err)
		require.Nil(t, doc)
		account.SessionWindowEnd = info.SevenDay.ResetsAt
		account.SessionWindowStatus = "allowed_warning"
		account.Extra = nil
		info = (&AccountUsageService{}).estimateSetupTokenUsage(account)
		require.EqualValues(t, 80, info.FiveHour.Utilization)
		require.Nil(t, info.FiveHour.UtilizationSampledAt)
	})
}

func TestClaudeQuotaPredictionResetWindowSelection(t *testing.T) {
	for _, tc := range []struct{ name, claim, scope string }{
		{"seven day", `{"result":"reset","cleared":["seven_day"]}`, anthropicQuotaSevenDayScope},
		{"unlisted", `{"result":"reset","cleared":[]}`, ""},
		{"unknown", "network-error", ""},
		{"failed", `{"result":"not_limited","cleared":["five_hour","seven_day"]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Second)
			fake := &redeemFake{claim: tc.claim}
			service, _, _ := newRedeemService(t, fake)
			at := now.Add(time.Minute + 250*time.Millisecond)
			service.now = func() time.Time { return at }
			cache := &predictionMemoryCache{}
			repo := &predictionIntervalStub{stats: &usagestats.AccountStats{Requests: 10, Tokens: 100, Cost: 1}}
			engine := NewQuotaPredictionService(cache, repo)
			service.quotaPredictionService = engine
			account := &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeOAuth, CreatedAt: now.Add(-30 * 24 * time.Hour)}
			target := anthropicQuotaPredictionTarget(account, anthropicQuotaSevenDayScope)
			initial := &QuotaPredictionSample{WindowMinutes: 10080, Percent: 60, ResetAt: now.Add(84 * time.Hour), SampledAt: now, TrustedStart: true}
			engine.ObserveTarget(ctx, target, initial, now)
			_, err := service.Redeem(ctx, 1, "quota-window-operation")
			require.NoError(t, err)
			doc, err := cache.Get(ctx, account.ID, anthropicQuotaSevenDayScope)
			require.NoError(t, err)
			require.Empty(t, doc.RecentResets) // Success remains a marker, not a boundary.
			if tc.scope == anthropicQuotaSevenDayScope {
				require.Equal(t, at, doc.Current.ManualResetAt)
			} else {
				require.True(t, doc.Current.ManualResetAt.IsZero())
			}
			if tc.scope == anthropicQuotaSevenDayScope {
				// Replaying a confirmation retains the original manual reset marker.
				manualResetAt := at
				at = at.Add(time.Second)
				_, err = service.Redeem(ctx, 1, "quota-window-operation")
				require.NoError(t, err)
				doc, err := cache.Get(ctx, account.ID, tc.scope)
				require.NoError(t, err)
				require.Equal(t, manualResetAt, doc.Current.ManualResetAt)
				reset := doc.Current.ResetAt
				observedAt := at.Add(time.Minute)
				sample := &QuotaPredictionSample{WindowMinutes: doc.Current.WindowMinutes, Percent: 0, ResetAt: reset, SampledAt: observedAt, TrustedStart: true}
				view := engine.ObserveTarget(ctx, anthropicQuotaPredictionTarget(account, tc.scope), sample, observedAt)
				require.Len(t, view.RecentResets, 1)
				require.Equal(t, "manual", view.RecentResets[0].EndReason)
				require.Equal(t, manualResetAt, view.CurrentStart)
				require.Equal(t, view.CurrentStart, view.RecentResets[0].EndedAt)
				// Header reset timestamps lose subsecond precision. Publishing that
				// boundary must retain the witnessed start without another archive.
				published := view.CurrentStart.Truncate(time.Second).Add(time.Duration(sample.WindowMinutes) * time.Minute)
				sample.ResetAt, sample.SampledAt = published, observedAt.Add(time.Minute)
				view = engine.ObserveTarget(ctx, anthropicQuotaPredictionTarget(account, tc.scope), sample, sample.SampledAt)
				require.Len(t, view.RecentResets, 1)
				require.Equal(t, manualResetAt, view.CurrentStart)
				require.Equal(t, published, view.CurrentEnd)
				statsRepo := &anthropicWindowStatsRepo{}
				usageService := &AccountUsageService{cache: NewUsageCache(), usageLogRepo: statsRepo, quotaPredictionService: engine}
				drifted := published.Add(-520942 * time.Microsecond)
				info := &UsageInfo{SevenDay: &UsageProgress{Utilization: 1, ResetsAt: &drifted}}
				readAt := sample.SampledAt.Add(time.Minute)
				markAnthropicActiveSample(info.SevenDay, 10080, true, readAt)
				usageService.addAnthropicWindowUsage(ctx, account, info, readAt)
				require.Equal(t, published, *info.SevenDay.ResetsAt)
				require.Equal(t, manualResetAt, info.SevenDay.Prediction.CurrentStart)
				require.Equal(t, []time.Time{manualResetAt}, statsRepo.starts)
				require.Len(t, info.SevenDay.Prediction.RecentResets, 1)
			}
		})
	}
}

func TestClaudeQuotaPredictionWindowCostVisibility(t *testing.T) {
	t.Run("invalid boundaries do not expose cached costs", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Second)
		reset := now.Add(24 * time.Hour)
		repo := &anthropicWindowStatsRepo{predictionIntervalStub: predictionIntervalStub{stats: &usagestats.AccountStats{Requests: 20, Cost: 2}}}
		engine := NewQuotaPredictionService(&predictionMemoryCache{}, repo)
		service := &AccountUsageService{cache: NewUsageCache(), usageLogRepo: repo, quotaPredictionService: engine}
		account := &Account{ID: 206, Platform: PlatformAnthropic, Type: AccountTypeOAuth, CreatedAt: now.Add(-30 * 24 * time.Hour)}
		info := &UsageInfo{SevenDay: &UsageProgress{Utilization: 40, ResetsAt: &reset}}
		markAnthropicActiveSample(info.SevenDay, 10080, true, now)
		service.addAnthropicWindowUsage(t.Context(), account, info, now)
		cost := info.SevenDay.WindowStats
		require.NotNil(t, cost)
		require.NotNil(t, info.SevenDay.Prediction.Current)
		intervalCalls := repo.calls
		expired, futureStart := now.Add(-time.Second), now.Add(8*24*time.Hour)
		for _, boundary := range []struct {
			reset   *time.Time
			trusted bool
		}{
			{nil, false}, {&expired, true}, {&futureStart, true}, {&reset, false},
		} {
			info.SevenDay = &UsageProgress{ResetsAt: boundary.reset, resetTrusted: boundary.trusted, WindowStats: cost}
			service.addAnthropicWindowUsage(t.Context(), account, info, now)
			require.Nil(t, info.SevenDay.WindowStats)
			require.Nil(t, info.SevenDay.Prediction)
			require.Len(t, repo.starts, 1)
			require.Equal(t, intervalCalls, repo.calls)
		}
		info.SevenDay = &UsageProgress{Utilization: 40, ResetsAt: &reset}
		markAnthropicActiveSample(info.SevenDay, 10080, true, now)
		service.addAnthropicWindowUsage(t.Context(), account, info, now)
		require.Same(t, cost, info.SevenDay.WindowStats)
		require.NotNil(t, info.SevenDay.Prediction.Current)
		require.Len(t, repo.starts, 1)
	})
	t.Run("pending reset hides costs until its boundary is witnessed", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Second)
		reset := now.Add(24 * time.Hour)
		cache := &predictionMemoryCache{}
		repo := &anthropicWindowStatsRepo{predictionIntervalStub: predictionIntervalStub{stats: &usagestats.AccountStats{Requests: 20, Cost: 2}}}
		engine := NewQuotaPredictionService(cache, repo)
		service := &AccountUsageService{cache: NewUsageCache(), usageLogRepo: repo, quotaPredictionService: engine}
		account := &Account{ID: 207, Platform: PlatformAnthropic, Type: AccountTypeOAuth, CreatedAt: now.Add(-30 * 24 * time.Hour)}
		target := anthropicQuotaPredictionTarget(account, anthropicQuotaSevenDayScope)
		info := &UsageInfo{SevenDay: &UsageProgress{Utilization: 60, ResetsAt: &reset}}
		markAnthropicActiveSample(info.SevenDay, 10080, true, now)
		service.addAnthropicWindowUsage(t.Context(), account, info, now)
		require.NotNil(t, info.SevenDay.WindowStats)
		completedAt := now.Add(time.Minute)
		prepared := engine.PrepareTargetReset(t.Context(), target, completedAt)
		engine.CompleteTargetReset(t.Context(), target, prepared, completedAt)
		readAt := completedAt.Add(time.Second)
		markAnthropicActiveSample(info.SevenDay, 10080, true, readAt)
		service.addAnthropicWindowUsage(t.Context(), account, info, readAt)
		require.Nil(t, info.SevenDay.WindowStats)
		require.Nil(t, info.SevenDay.Prediction)
		require.Len(t, repo.starts, 1)
		doc, err := cache.Get(t.Context(), account.ID, anthropicQuotaSevenDayScope)
		require.NoError(t, err)
		require.Equal(t, completedAt, doc.Current.ManualResetAt)

		readAt = completedAt.Add(time.Minute)
		info.SevenDay.Utilization = 0
		markAnthropicActiveSample(info.SevenDay, 10080, true, readAt)
		service.addAnthropicWindowUsage(t.Context(), account, info, readAt)
		require.Equal(t, []time.Time{reset.Add(-7 * 24 * time.Hour), completedAt}, repo.starts)
		require.NotNil(t, info.SevenDay.WindowStats)
		require.Len(t, info.SevenDay.Prediction.RecentResets, 1)
		require.Equal(t, "manual", info.SevenDay.Prediction.RecentResets[0].EndReason)
		require.Equal(t, "actual", info.SevenDay.Prediction.RecentResets[0].Snapshot.Kind)
		require.EqualValues(t, 20, info.SevenDay.Prediction.RecentResets[0].Snapshot.Requests)
	})
	t.Run("history still refreshes without a current window", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Second)
		reset := now.Add(time.Minute)
		repo := &anthropicWindowStatsRepo{predictionIntervalStub: predictionIntervalStub{stats: &usagestats.AccountStats{Requests: 20, Cost: 2}}}
		engine := NewQuotaPredictionService(&predictionMemoryCache{}, repo)
		service := &AccountUsageService{cache: NewUsageCache(), usageLogRepo: repo, quotaPredictionService: engine}
		account := &Account{ID: 208, Platform: PlatformAnthropic, Type: AccountTypeOAuth, CreatedAt: now.Add(-30 * 24 * time.Hour)}
		info := &UsageInfo{SevenDay: &UsageProgress{Utilization: 40, ResetsAt: &reset}}
		markAnthropicActiveSample(info.SevenDay, 10080, true, now)
		service.addAnthropicWindowUsage(t.Context(), account, info, now)
		intervalCalls := repo.calls
		info = &UsageInfo{}
		service.addAnthropicWindowUsage(t.Context(), account, info, reset.Add(time.Second))
		require.Nil(t, info.SevenDay.WindowStats)
		require.Len(t, repo.starts, 1)
		require.Greater(t, repo.calls, intervalCalls)
		require.Len(t, info.SevenDay.Prediction.RecentResets, 1)
		require.Nil(t, info.SevenDay.Prediction.Current)
		require.Equal(t, "natural", info.SevenDay.Prediction.RecentResets[0].EndReason)
		require.Equal(t, "actual", info.SevenDay.Prediction.RecentResets[0].Snapshot.Kind)
		require.Equal(t, reset, info.SevenDay.Prediction.RecentResets[0].Snapshot.SampleEnd)
	})
}

func TestClaudeQuotaPredictionWeeklyResetPrecision(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 5, 1, 39, 8, 875501835, time.UTC)
	reset := time.Date(2026, 11, 11, 7, 0, 0, 0, time.UTC)
	start := reset.Add(-7 * 24 * time.Hour)
	for _, offset := range []time.Duration{-5 * time.Second, 5 * time.Second, 5*time.Second + time.Nanosecond} {
		t.Run(offset.String(), func(t *testing.T) {
			repo := &anthropicWindowStatsRepo{
				predictionIntervalStub: predictionIntervalStub{stats: &usagestats.AccountStats{Requests: 55}},
				windowStats: func(from time.Time) *usagestats.AccountStats {
					requests := int64(55)
					if from.After(start.Add(100 * time.Millisecond)) {
						requests--
					}
					return &usagestats.AccountStats{Requests: requests}
				},
			}
			engine := NewQuotaPredictionService(&predictionMemoryCache{}, repo)
			service := &AccountUsageService{cache: NewUsageCache(), usageLogRepo: repo, quotaPredictionService: engine}
			account := &Account{ID: 205, CreatedAt: start.Add(-30 * 24 * time.Hour)}
			info := &UsageInfo{SevenDay: &UsageProgress{Utilization: 4, ResetsAt: &reset}}
			markAnthropicActiveSample(info.SevenDay, 10080, true, now.Add(-time.Second))
			service.addAnthropicWindowUsage(ctx, account, info, now.Add(-time.Second))
			rawReset := reset.Add(offset)
			info.SevenDay = &UsageProgress{Utilization: 5, ResetsAt: &rawReset}
			markAnthropicActiveSample(info.SevenDay, 10080, true, now)
			service.addAnthropicWindowUsage(ctx, account, info, now)
			expectedReset, expectedStart, requests := reset, start, int64(55)
			starts := []time.Time{start}
			if offset > 5*time.Second {
				expectedReset, expectedStart, requests = rawReset, rawReset.Add(-7*24*time.Hour), 54
				starts = append(starts, expectedStart)
				require.Len(t, info.SevenDay.Prediction.RecentResets, 1)
				require.Equal(t, "external", info.SevenDay.Prediction.RecentResets[0].EndReason)
			} else {
				require.Empty(t, info.SevenDay.Prediction.RecentResets)
			}
			require.Equal(t, expectedReset, *info.SevenDay.ResetsAt)
			require.Equal(t, int(expectedReset.Sub(now).Seconds()), info.SevenDay.RemainingSeconds)
			require.NotNil(t, info.SevenDay.Prediction.Current)
			require.Equal(t, expectedReset, info.SevenDay.Prediction.CurrentEnd)
			require.Equal(t, expectedStart, info.SevenDay.Prediction.CurrentStart)
			require.Equal(t, requests, info.SevenDay.WindowStats.Requests)
			require.Equal(t, starts, repo.starts)
			entry, ok := service.cache.windowStatsCache.Load(account.ID)
			require.True(t, ok)
			window := entry.(*windowStatsCache).windows[anthropicQuotaSevenDayScope]
			require.Equal(t, expectedReset, window.resetAt)
			require.Equal(t, expectedStart, window.start)
		})
	}
}
