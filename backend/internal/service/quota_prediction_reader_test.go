package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

func TestQuotaPredictionTargetIntervalReaderAllPaths(t *testing.T) {
	ctx := context.Background()
	s, _, fallback, target, sample, now := quotaTargetFixture()
	var intervals [][2]time.Time
	available := true
	target.IntervalReader = func(_ context.Context, id int64, start, end time.Time) (*usagestats.AccountStats, error) {
		require.EqualValues(t, 42, id)
		intervals = append(intervals, [2]time.Time{start, end})
		if !available {
			return nil, nil
		}
		return &usagestats.AccountStats{Requests: 3, Tokens: 30, Cost: 6, StandardCost: 2, UserCost: 1}, nil
	}
	s.ObserveTarget(ctx, target, &sample, now)
	require.Len(t, intervals, 1)
	sample.Percent, sample.SampledAt = 40, now.Add(time.Minute)
	view := s.ObserveTarget(ctx, target, &sample, sample.SampledAt)
	require.Equal(t, "estimate", view.Current.Kind)
	require.EqualValues(t, 8, view.Current.Requests)
	sample.Percent, sample.SampledAt = 100, now.Add(2*time.Minute)
	view = s.ObserveTarget(ctx, target, &sample, sample.SampledAt)
	require.Equal(t, "actual", view.Current.Kind)
	require.EqualValues(t, 3, view.Current.Requests)
	prepared := s.PrepareTargetReset(ctx, target, now.Add(3*time.Minute))
	require.NotNil(t, prepared.ActualStats)
	require.Equal(t, now.Add(3*time.Minute), intervals[len(intervals)-1][1])
	available = false
	prepared = s.PrepareTargetReset(ctx, target, now.Add(4*time.Minute))
	require.Nil(t, prepared.ActualStats, "resource-specific reset preparation cannot retain incomplete actuals")
	available = true
	view = s.ReadTarget(ctx, target, sample.ResetAt.Add(time.Second), false)
	require.Len(t, view.RecentResets, 1)
	require.EqualValues(t, 3, view.RecentResets[0].Snapshot.Requests)
	require.Equal(t, sample.ResetAt, intervals[len(intervals)-1][1])
	calls := len(intervals)
	s.ReadTarget(ctx, target, sample.ResetAt.Add(2*time.Second), true)
	require.Len(t, intervals, calls+1)
	available = false
	view = s.ReadTarget(ctx, target, sample.ResetAt.Add(3*time.Second), true)
	require.True(t, view.RecentResets[0].StatsUnavailable)
	require.Nil(t, view.RecentResets[0].Snapshot)
	require.Zero(t, fallback.calls, "every custom target path must bypass the account-wide reader")
}

func TestQuotaPredictionDefaultReaderCompatibility(t *testing.T) {
	for _, platform := range []string{PlatformOpenAI, PlatformAnthropic} {
		t.Run(platform, func(t *testing.T) {
			s, _, repo, _, sample, now := quotaTargetFixture()
			account := &Account{ID: 42, Platform: platform, CreatedAt: now.Add(-30 * 24 * time.Hour)}
			var target QuotaPredictionTarget
			if platform == PlatformOpenAI {
				target = openAIQuotaPredictionTarget(account)
			} else {
				target = anthropicQuotaPredictionTarget(account, anthropicQuotaSevenDayScope)
			}
			require.Nil(t, target.IntervalReader)
			s.ObserveTarget(context.Background(), target, &sample, now)
			require.Positive(t, repo.calls)
			require.EqualValues(t, account.ID, repo.id)
		})
	}
}
