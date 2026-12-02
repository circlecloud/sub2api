package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

// This fixture intentionally has no Account or platform-specific progress.
func quotaTargetFixture() (*QuotaPredictionService, *predictionMemoryCache, *predictionIntervalStub, QuotaPredictionTarget, QuotaPredictionSample, time.Time) {
	now := time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC)
	cache := &predictionMemoryCache{}
	repo := &predictionIntervalStub{stats: &usagestats.AccountStats{Requests: 20, Tokens: 200, Cost: 4, StandardCost: 2, UserCost: 1}}
	target := QuotaPredictionTarget{Key: QuotaPredictionKey{AccountID: 71, Scope: "arbitrary_meter"}, LedgerAccountID: 42, LedgerStartedAt: now.Add(-24 * time.Hour)}
	sample := QuotaPredictionSample{WindowMinutes: 90, Percent: 20, ResetAt: now.Add(time.Hour), SampledAt: now, TrustedStart: true}
	return NewQuotaPredictionService(cache, repo), cache, repo, target, sample, now
}

func TestQuotaPredictionTargetArbitraryWindowLifecycle(t *testing.T) {
	ctx := context.Background()
	s, cache, repo, target, sample, now := quotaTargetFixture()
	zero := sample
	zero.Percent = 0
	view := s.ObserveTarget(ctx, target, &zero, now)
	require.Nil(t, view.Current)
	require.Zero(t, repo.calls)
	sample.SampledAt = now.Add(time.Minute)
	view = s.ObserveTarget(ctx, target, &sample, sample.SampledAt)
	require.NotNil(t, view.Current)
	require.EqualValues(t, 100, view.Current.Requests)
	require.Equal(t, 90, view.Current.WindowMinutes)
	require.EqualValues(t, 42, repo.id)
	calls := repo.calls
	s.ObserveTarget(ctx, target, &sample, sample.SampledAt)
	require.Equal(t, calls, repo.calls)
	sample.Percent, sample.SampledAt = 100, now.Add(2*time.Minute)
	view = s.ObserveTarget(ctx, target, &sample, sample.SampledAt)
	require.Equal(t, "actual", view.Current.Kind)
	view = s.ReadTarget(ctx, target, sample.ResetAt.Add(time.Second), false)
	require.Len(t, view.RecentResets, 1)
	require.Equal(t, "actual", view.RecentResets[0].Snapshot.Kind)
	require.Equal(t, sample.ResetAt.Add(-90*time.Minute), repo.start)
	require.Equal(t, sample.ResetAt, repo.end)
	require.EqualValues(t, 100, view.RecentResets[0].MaxUsedPercent)
	doc, err := cache.Get(ctx, target.Key.AccountID, target.Key.Scope)
	require.NoError(t, err)
	require.Nil(t, doc.Current)
}

func TestQuotaPredictionTargetPoliciesAndPersistedWindow(t *testing.T) {
	ctx := context.Background()
	t.Run("stability uses the stored window policy", func(t *testing.T) {
		s, cache, _, target, sample, now := quotaTargetFixture()
		s.ObserveTarget(ctx, target, &sample, now)
		var policies []int
		target.PolicyForWindow = func(minutes int) QuotaPredictionPolicy {
			policies = append(policies, minutes)
			p := QuotaPredictionPolicy{MaxSampleAge: 5 * time.Minute}
			if minutes == 90 {
				p.Confirmation = &QuotaPredictionConfirmation{ImmediatePercentAbove: 25, MinimumSamples: 3, MinimumSpan: 20 * time.Minute, RequireCountdown: true}
			}
			return p
		}
		s.ReadTarget(ctx, target, now, false)
		require.Contains(t, policies, 90)
		doc, err := cache.Get(ctx, target.Key.AccountID, target.Key.Scope)
		require.NoError(t, err)
		require.Nil(t, doc.Current) // The unverified legacy cycle is recollected.
		for i := 0; i < 3; i++ {
			sample.SampledAt = now.Add(time.Second + time.Duration(i)*10*time.Minute)
			view := s.ObserveTarget(ctx, target, &sample, sample.SampledAt)
			if i < 2 {
				require.Nil(t, view.Current)
			} else {
				require.NotNil(t, view.Current)
			}
		}
	})
	t.Run("drop evidence does not require candidate confirmation", func(t *testing.T) {
		s, _, repo, target, sample, now := quotaTargetFixture()
		target.PolicyForWindow = func(int) QuotaPredictionPolicy {
			return QuotaPredictionPolicy{MaxSampleAge: 5 * time.Minute, ResetDrop: &QuotaPredictionDrop{MinimumDrop: 5, BelowPercent: 5}}
		}
		s.ObserveTarget(ctx, target, &sample, now)
		oldSample := sample
		sample.Percent, sample.SampledAt = 0, now.Add(time.Minute)
		view := s.ObserveTarget(ctx, target, &sample, sample.SampledAt)
		require.Len(t, view.RecentResets, 1)
		require.Equal(t, sample.SampledAt, view.CurrentStart)
		require.Equal(t, "external", view.RecentResets[0].EndReason)
		calls := repo.calls
		for _, replay := range []QuotaPredictionSample{sample, oldSample} {
			view = s.ObserveTarget(ctx, target, &replay, sample.SampledAt)
			require.Len(t, view.RecentResets, 1)
			require.Equal(t, sample.SampledAt, view.CurrentStart)
		}
		require.Equal(t, calls, repo.calls)
	})
}

func TestQuotaPredictionTargetResetIsolationAndUnavailableStats(t *testing.T) {
	ctx := context.Background()
	s, cache, repo, first, sample, now := quotaTargetFixture()
	first.PolicyForWindow = func(int) QuotaPredictionPolicy {
		return QuotaPredictionPolicy{MaxSampleAge: 5 * time.Minute, ResetDrop: &QuotaPredictionDrop{MinimumDrop: 5, BelowPercent: 5}}
	}
	second := first
	second.Key.Scope = "independent_meter"
	s.ObserveTarget(ctx, first, &sample, now)
	s.ObserveTarget(ctx, second, &sample, now)
	prepared := s.PrepareTargetReset(ctx, first, now.Add(time.Second))
	s.CompleteTargetReset(ctx, second, prepared, now.Add(2*time.Second))
	view := s.ReadTarget(ctx, second, now.Add(2*time.Second), false)
	require.False(t, view.currentResetPending)
	cache.getErr = errors.New("cache temporarily unavailable")
	at := now.Add(3 * time.Second)
	s.CompleteTargetReset(ctx, first, prepared, at)
	cache.getErr = nil
	view = s.ReadTarget(ctx, first, at, false)
	require.True(t, view.currentResetPending)
	require.Empty(t, view.RecentResets)
	// A stale pre-reset zero cannot confirm the marker.
	stale := sample
	stale.Percent = 0
	s.ObserveTarget(ctx, first, &stale, at)
	repo.err = errors.New("ledger unavailable")
	sample.Percent, sample.SampledAt = 0, now.Add(time.Minute)
	view = s.ObserveTarget(ctx, first, &sample, sample.SampledAt)
	require.Len(t, view.RecentResets, 1)
	require.Equal(t, at, view.CurrentStart)
	require.Equal(t, at, view.RecentResets[0].EndedAt)
	require.True(t, view.RecentResets[0].StatsUnavailable)
	require.Nil(t, view.RecentResets[0].Snapshot)
	view = s.ReadTarget(ctx, second, sample.SampledAt, false)
	require.Empty(t, view.RecentResets)
	require.False(t, view.currentResetPending)
}
