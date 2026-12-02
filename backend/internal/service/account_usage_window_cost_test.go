package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type windowCostRepo struct {
	usageBatchLogRepoStub
	starts     []time.Time
	accountIDs []int64
	failStart  time.Time
}

func (r *windowCostRepo) GetAccountWindowStats(_ context.Context, accountID int64, start time.Time) (*usagestats.AccountStats, error) {
	r.starts = append(r.starts, start)
	r.accountIDs = append(r.accountIDs, accountID)
	if start.Equal(r.failStart) {
		return nil, errors.New("test query failure")
	}
	return &usagestats.AccountStats{Requests: 1, Tokens: 100, Cost: float64(len(r.starts)), UserCost: 99}, nil
}

func TestAccountUsageService_ClaudeWindowCosts(t *testing.T) {
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeSetupToken} {
		t.Run(accountType, func(t *testing.T) {
			now := time.Now().UTC().Truncate(time.Second)
			fiveReset, weeklyReset := now.Add(time.Hour), now.Add(48*time.Hour)
			account := Account{ID: 8510, Platform: PlatformAnthropic, Type: accountType,
				SessionWindowEnd: &fiveReset,
				Extra: map[string]any{
					"session_window_utilization":   0.25,
					"passive_usage_7d_utilization": 0.4,
					"passive_usage_7d_reset":       weeklyReset.Unix(),
				},
			}
			repo := &windowCostRepo{}
			svc := &AccountUsageService{accountRepo: &stubOpenAIAccountRepo{accounts: []Account{account}}, usageLogRepo: repo, cache: NewUsageCache()}
			usage, err := svc.GetPassiveUsage(t.Context(), account.ID)
			require.NoError(t, err)
			require.Len(t, repo.starts, 2)
			require.True(t, fiveReset.Add(-5*time.Hour).Equal(repo.starts[0]))
			require.True(t, weeklyReset.Add(-7*24*time.Hour).Equal(repo.starts[1]))
			require.Equal(t, 1.0, usage.FiveHour.WindowStats.Cost)
			require.Equal(t, 2.0, usage.SevenDay.WindowStats.Cost)

			// Cached costs remain separated, and a changed reset invalidates the weekly entry.
			svc.addWindowStats(t.Context(), &account, usage)
			require.Len(t, repo.starts, 2)
			nextReset := weeklyReset.Add(time.Hour)
			usage.SevenDay.ResetsAt = &nextReset
			svc.addWindowStats(t.Context(), &account, usage)
			require.Len(t, repo.starts, 3)
			require.True(t, nextReset.Add(-7*24*time.Hour).Equal(repo.starts[2]))
			require.Equal(t, 1.0, usage.FiveHour.WindowStats.Cost)
			require.Equal(t, 3.0, usage.SevenDay.WindowStats.Cost)
			entries := 0
			svc.cache.windowStatsCache.Range(func(_, _ any) bool { entries++; return true })
			require.Equal(t, 1, entries)
			cached, ok := svc.cache.windowStatsCache.Load(account.ID)
			require.True(t, ok)
			windows := cached.(*windowStatsCache).windows
			require.Len(t, windows, 2)
			five, weekly := windows[anthropicQuotaFiveHourScope], windows[anthropicQuotaSevenDayScope]
			require.Same(t, usage.FiveHour.WindowStats, five.stats)
			require.Same(t, usage.SevenDay.WindowStats, weekly.stats)
			require.Equal(t, fiveReset.Add(-5*time.Hour), five.start)
			require.Equal(t, nextReset.Add(-7*24*time.Hour), weekly.start)
			require.Equal(t, fiveReset, five.resetAt)
			require.Equal(t, nextReset, weekly.resetAt)
			require.False(t, five.rolling)
			require.False(t, weekly.rolling)
			require.False(t, five.timestamp.IsZero())
			require.False(t, weekly.timestamp.IsZero())
		})
	}
}

func TestAccountUsageService_ClaudeWindowCostsMissingOrExpired(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, minutes := range []int{300, 10080} {
		duration := time.Duration(minutes) * time.Minute
		expired, futureStart, valid := now.Add(-time.Hour), now.Add(duration+time.Second), now.Add(time.Hour)
		for _, tc := range []struct {
			name    string
			reset   *time.Time
			trusted bool
		}{
			{"missing", nil, false},
			{"expired", &expired, true},
			{"at_reset", &now, true},
			{"future_start", &futureStart, true},
			{"untrusted", &valid, false},
		} {
			t.Run(duration.String()+"/"+tc.name, func(t *testing.T) {
				repo := &windowCostRepo{}
				svc := &AccountUsageService{usageLogRepo: repo, cache: NewUsageCache()}
				progress := &UsageProgress{ResetsAt: tc.reset, resetTrusted: tc.trusted, WindowStats: &WindowStats{Cost: 99}}
				usage := &UsageInfo{SevenDay: progress}
				if minutes == 300 {
					usage.FiveHour, usage.SevenDay = progress, nil
				}
				svc.addAnthropicWindowUsage(t.Context(), &Account{ID: 8511, Platform: PlatformAnthropic, Type: AccountTypeSetupToken}, usage, now)
				require.Empty(t, repo.starts)
				require.Nil(t, progress.WindowStats)
			})
		}
	}
}

func TestAccountUsageService_ClaudeWindowCostsIndependentFailure(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	fiveReset, weeklyReset := now.Add(time.Hour), now.Add(48*time.Hour)
	repo := &windowCostRepo{failStart: fiveReset.Add(-5 * time.Hour)}
	svc := &AccountUsageService{usageLogRepo: repo, cache: NewUsageCache()}
	usage := &UsageInfo{
		FiveHour:       &UsageProgress{ResetsAt: &fiveReset, resetTrusted: true},
		SevenDay:       &UsageProgress{ResetsAt: &weeklyReset, resetTrusted: true},
		SevenDaySonnet: &UsageProgress{ResetsAt: &weeklyReset},
		SevenDayFable:  &UsageProgress{ResetsAt: &weeklyReset},
	}
	account := &Account{ID: 8512, Platform: PlatformAnthropic, Type: AccountTypeOAuth}
	svc.addWindowStats(t.Context(), account, usage)
	require.Equal(t, []time.Time{fiveReset.Add(-5 * time.Hour), weeklyReset.Add(-7 * 24 * time.Hour)}, repo.starts)
	require.Nil(t, usage.FiveHour.WindowStats)
	require.NotNil(t, usage.SevenDay.WindowStats)
	require.Equal(t, 2.0, usage.SevenDay.WindowStats.Cost)
	require.Nil(t, usage.SevenDaySonnet.WindowStats)
	require.Nil(t, usage.SevenDayFable.WindowStats)

	// Only the failed scope retries; the weekly cost stays independently cached.
	repo.failStart = time.Time{}
	svc.addWindowStats(t.Context(), account, usage)
	require.Len(t, repo.starts, 3)
	require.Equal(t, fiveReset.Add(-5*time.Hour), repo.starts[2])
	require.Equal(t, 3.0, usage.FiveHour.WindowStats.Cost)
	require.Equal(t, 2.0, usage.SevenDay.WindowStats.Cost)
}

func TestAccountUsageService_ClaudeWindowCostsAccountIsolation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	fiveReset, weeklyReset := now.Add(time.Hour), now.Add(48*time.Hour)
	repo := &windowCostRepo{}
	svc := &AccountUsageService{usageLogRepo: repo, cache: NewUsageCache()}
	for _, id := range []int64{8513, 8514, 8513, 8514} {
		usage := &UsageInfo{
			FiveHour: &UsageProgress{ResetsAt: &fiveReset, resetTrusted: true},
			SevenDay: &UsageProgress{ResetsAt: &weeklyReset, resetTrusted: true},
		}
		svc.addAnthropicWindowUsage(t.Context(), &Account{ID: id, Platform: PlatformAnthropic, Type: AccountTypeOAuth}, usage, now)
		fiveCost := 1.0
		if id == 8514 {
			fiveCost = 3
		}
		require.Equal(t, fiveCost, usage.FiveHour.WindowStats.Cost)
		require.Equal(t, fiveCost+1, usage.SevenDay.WindowStats.Cost)
		cached, ok := svc.cache.windowStatsCache.Load(id)
		require.True(t, ok)
		require.Len(t, cached.(*windowStatsCache).windows, 2)
	}
	require.Equal(t, []int64{8513, 8513, 8514, 8514}, repo.accountIDs)
	require.Equal(t, []time.Time{
		fiveReset.Add(-5 * time.Hour), weeklyReset.Add(-7 * 24 * time.Hour),
		fiveReset.Add(-5 * time.Hour), weeklyReset.Add(-7 * 24 * time.Hour),
	}, repo.starts)
}
