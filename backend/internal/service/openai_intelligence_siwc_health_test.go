//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func siwcIntelligenceSavedHistoryFixture(t *testing.T) (*OpenAIIntelligenceService, *siwcProbeTestRepo, IntelligenceAccountTarget, context.Context, intelligenceRouteLease) {
	t.Helper()
	owner, repo, _, target, _, _ := siwcIntelligenceLifecycleFixture(t)
	prepared, err := owner.prepareSIWCIntelligenceTarget(t.Context(), target)
	require.NoError(t, err)
	lease := intelligenceRouteLease{key: "fixture-siwc-health-lease", owner: "fixture-siwc-health-owner"}
	require.NoError(t, owner.store.client.Set(t.Context(), lease.key, lease.owner, intelligenceRouteLeaseTTL).Err())
	ctx := context.WithValue(t.Context(), intelligenceSourceKey{}, "manual")
	ctx = context.WithValue(ctx, intelligenceRouteLeaseContextKey{}, lease)
	_, saved, reason := owner.executeIntelligence(ctx, prepared, nil, nil)
	require.True(t, saved)
	require.Empty(t, reason)
	stored, err := owner.store.testLMRecord(ctx, prepared.Target)
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Len(t, stored.History, 1)
	return owner, repo, prepared, ctx, lease
}

func TestSIWCIntelligenceOrdinaryCooldownPersistsFailureAndHistory(t *testing.T) {
	for _, stage := range []string{"preflight", "during sampling"} {
		t.Run(stage, func(t *testing.T) {
			owner, repo, target, ctx, _ := siwcIntelligenceSavedHistoryFixture(t)
			cool := func() {
				repo.mutate(target.Account.ID, func(account *Account) {
					until := time.Now().Add(time.Hour)
					account.TempUnschedulableUntil = &until
					account.TempUnschedulableReason = "fixture-health-cooldown"
				})
			}
			var emit IntelligenceEventSink
			if stage == "preflight" {
				cool()
			} else {
				cooled := false
				emit = func(event string, _ any) error {
					if event == "sample" && !cooled {
						cooled = true
						cool()
					}
					return nil
				}
			}
			result, saved, reason := owner.executeIntelligence(ctx, target, nil, emit)
			require.True(t, saved)
			require.Equal(t, "account_unavailable", reason)
			require.NotNil(t, result.LMDetector)
			require.Equal(t, "failed", result.LMDetector.Execution.Status)
			require.Equal(t, "account_unavailable", result.LMDetector.Execution.Reason)
			if stage == "preflight" {
				require.Zero(t, result.LMDetector.Execution.Requests)
				require.Zero(t, result.LMDetector.Analysis.ValidSamples)
				require.False(t, result.LMDetector.Policy.Applied)
			} else {
				require.Equal(t, 1, result.LMDetector.Execution.Requests)
				require.Equal(t, 1, result.LMDetector.Analysis.ValidSamples)
				require.Contains(t, []string{"match", "mismatch"}, result.LMDetector.Comparison.Status)
				require.True(t, result.LMDetector.Policy.Applied, "a completed valid comparison remains usable after a later health stop")
				require.Equal(t, "applied", result.LMDetector.Policy.Reason)
			}
			stored, err := owner.store.testLMRecord(ctx, target.Target)
			require.NoError(t, err)
			require.NotNil(t, stored)
			require.Len(t, stored.History, 2)
			require.Zero(t, repo.healthWrites.Load())
		})
	}
}

func TestSIWCIntelligencePreflightReal429DiscardsAndPreservesHistory(t *testing.T) {
	owner, repo, target, ctx, _ := siwcIntelligenceSavedHistoryFixture(t)
	realLimit := time.Now().Add(time.Hour)
	repo.mutate(target.Account.ID, func(account *Account) { account.RateLimitResetAt = &realLimit })
	result, saved, reason := owner.executeIntelligence(ctx, target, nil, nil)
	require.False(t, saved)
	require.Equal(t, "account_rate_limited", reason)
	require.Equal(t, "discarded", result.LMDetector.Execution.Status)
	require.Zero(t, result.LMDetector.Execution.Requests)
	stored, err := owner.store.testLMRecord(ctx, target.Target)
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Len(t, stored.History, 1)
	current, err := repo.GetByID(ctx, target.Account.ID)
	require.NoError(t, err)
	require.Equal(t, &realLimit, current.RateLimitResetAt)
	require.Zero(t, repo.healthWrites.Load())
}

type siwcLeaseLossAfterGuardClient struct {
	redis.UniversalClient
	lease      string
	checks     int
	afterGuard func()
}

func (c *siwcLeaseLossAfterGuardClient) Exists(ctx context.Context, keys ...string) *redis.IntCmd {
	c.checks++
	if c.checks == 2 {
		if c.afterGuard != nil {
			c.afterGuard()
		}
		_ = c.UniversalClient.Del(ctx, c.lease).Err()
	}
	return c.UniversalClient.Exists(ctx, keys...)
}

func TestSIWCIntelligencePreflightLeaseAnd429KeepFirstTermination(t *testing.T) {
	for _, first := range []string{"lease", "429"} {
		t.Run(first, func(t *testing.T) {
			owner, repo, target, ctx, lease := siwcIntelligenceSavedHistoryFixture(t)
			realLimit := time.Now().Add(time.Hour)
			repo.mutate(target.Account.ID, func(account *Account) { account.RateLimitResetAt = &realLimit })
			task := newIntelligenceTask(target.Account.ID, target.Rule.Model, "manual")
			task.setTarget(target)
			ctx = context.WithValue(ctx, intelligenceTaskKey{}, task)
			if first == "lease" {
				require.NoError(t, owner.store.client.Del(ctx, lease.key).Err())
			} else {
				// First Exists is the preguard cancellation check. Second Exists is
				// finalization, after Finish has established the zero-sample 429.
				owner.store.client = &siwcLeaseLossAfterGuardClient{UniversalClient: owner.store.client, lease: lease.key}
			}
			result, saved, reason := owner.executeIntelligence(ctx, target, nil, nil)
			require.False(t, saved)
			require.Equal(t, "lease_lost", reason)
			require.Zero(t, result.LMDetector.Execution.Requests)
			if first == "lease" {
				require.Equal(t, "failed", result.LMDetector.Execution.Status)
				require.Equal(t, "lease_lost", result.LMDetector.Execution.Reason)
			} else {
				require.Equal(t, "discarded", result.LMDetector.Execution.Status)
				require.Equal(t, "account_rate_limited", result.LMDetector.Execution.Reason)
			}
			stored, err := owner.store.testLMRecord(ctx, target.Target)
			require.NoError(t, err)
			require.NotNil(t, stored)
			require.Len(t, stored.History, 1)
			require.Zero(t, repo.healthWrites.Load())
		})
	}
}
