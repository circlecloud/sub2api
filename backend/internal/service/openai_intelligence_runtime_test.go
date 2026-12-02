//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type intelligenceRuntimeClient struct {
	redis.UniversalClient
	batches    int
	leaseError bool
}

func (c *intelligenceRuntimeClient) MGet(ctx context.Context, keys ...string) *redis.SliceCmd {
	c.batches++
	return c.UniversalClient.MGet(ctx, keys...)
}
func (c *intelligenceRuntimeClient) SetNX(ctx context.Context, key string, value any, ttl time.Duration) *redis.BoolCmd {
	if c.leaseError {
		return redis.NewBoolResult(false, errors.New("lease unavailable"))
	}
	return c.UniversalClient.SetNX(ctx, key, value, ttl)
}

func TestIntelligenceRuntimeProjectionScopeAndExpiry(t *testing.T) {
	svc, _, target := intelligenceManualFixture(t)
	task := newIntelligenceTask(target.Target.AccountID, target.Rule.Model, "manual")
	task.setTarget(target)
	ctx := context.WithValue(context.Background(), intelligenceTaskKey{}, task)
	_, release, ok := svc.acquireIntelligenceRoute(ctx, target.Target)
	require.True(t, ok)
	defer release()
	task.publish(svc)
	require.NotNil(t, svc.store.lmRunningTask(ctx, target.Target))
	other := target.Target
	other.AccountID++
	require.Nil(t, svc.store.lmRunningTask(ctx, other))
	stale := target.Target
	stale.AccountActivationRevision += "changed"
	require.Nil(t, svc.store.lmRunningTask(ctx, stale))
	alias := target.Target
	alias.RequestModel = "another-alias"
	alias.RuleDigest = "another-rule"
	require.NotNil(t, svc.store.lmRunningTask(ctx, alias))
	status := BuildIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{target.Account})[target.Target.AccountID]
	found := false
	for _, model := range status.Models {
		if model.RequestModel == target.Rule.Model && !model.RequireCompact {
			found = true
			require.True(t, model.Running)
		}
	}
	require.True(t, found)
	raw, err := json.Marshal(status)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "owner")
	require.NotContains(t, string(raw), intelligenceLMPrefix+"lease:")
	require.NoError(t, svc.store.client.PExpire(ctx, intelligenceRouteLeaseKey(target.Target), -time.Second).Err())
	require.Nil(t, svc.store.lmRunningTask(ctx, target.Target))
	status = BuildIntelligenceStatuses(ctx, svc.settings, svc.store, []*Account{target.Account})[target.Target.AccountID]
	for _, model := range status.Models {
		require.False(t, model.Running)
	}
}

func TestIntelligenceRuntimeBusyPreservesHistory(t *testing.T) {
	svc, upstream, target := intelligenceManualFixture(t)
	ctx := context.Background()
	require.NoError(t, svc.ManualTest(ctx, target.Target.AccountID, target.Rule.Model, nil))
	before, err := svc.store.testLMRecord(ctx, target.Target)
	require.NoError(t, err)
	require.NotNil(t, before)
	calls := len(upstream.requests)
	_, release, ok := svc.acquireIntelligenceRoute(ctx, target.Target)
	require.True(t, ok)
	defer release()
	var events []string
	require.NoError(t, svc.ManualTest(ctx, target.Target.AccountID, target.Rule.Model, func(name string, data any) error {
		events = append(events, name)
		raw, err := json.Marshal(data)
		require.NoError(t, err)
		require.JSONEq(t, `{"saved":false,"reason":"busy","status":"busy"}`, string(raw))
		return nil
	}))
	require.Equal(t, []string{"done"}, events)
	require.Len(t, upstream.requests, calls)
	after, err := svc.store.testLMRecord(ctx, target.Target)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestIntelligenceRuntimeLeaseReleasedBeforeCompletion(t *testing.T) {
	svc, _, target := intelligenceManualFixture(t)
	ctx := context.Background()
	require.NoError(t, svc.ManualTest(ctx, target.Target.AccountID, target.Rule.Model, func(name string, _ any) error {
		if name == "result" || name == "done" {
			record, err := svc.store.testLMRecord(ctx, target.Target)
			require.NoError(t, err)
			require.NotNil(t, record)
			require.False(t, record.Running)
		}
		return nil
	}))
}

func TestIntelligenceRuntimeManualCapacityIndependentOfAutomatic(t *testing.T) {
	svc, upstream, target := intelligenceManualFullSamplingFixture(t)
	for id := int64(100); id < 104; id++ {
		other := target.Target
		other.AccountID = id
		release, ok := svc.acquireAutomaticTarget(other, DefaultOpenAIIntelligenceDetectionConfig())
		require.True(t, ok)
		defer release()
	}
	var result IntelligenceManualResult
	require.NoError(t, svc.ManualTest(context.Background(), target.Target.AccountID, target.Rule.Model, func(name string, data any) error {
		if name == "result" {
			result = data.(IntelligenceManualResult)
		}
		return nil
	}))
	require.True(t, result.Saved)
	require.Len(t, upstream.requests, intelligenceSamples)
	require.Len(t, svc.autoRunning, 4)
	record, err := svc.store.testLMRecord(context.Background(), target.Target)
	require.NoError(t, err)
	require.NotNil(t, record)
}

func TestIntelligenceRuntimeLeaseErrorIsNotBusy(t *testing.T) {
	svc, upstream, target := intelligenceManualFixture(t)
	svc.store.client = &intelligenceRuntimeClient{UniversalClient: svc.store.client, leaseError: true}
	var result IntelligenceManualResult
	require.NoError(t, svc.ManualTest(context.Background(), target.Target.AccountID, target.Rule.Model, func(name string, data any) error {
		if name == "result" {
			result = data.(IntelligenceManualResult)
		}
		return nil
	}))
	require.Equal(t, "storage_unavailable", result.Reason)
	require.False(t, result.Saved)
	require.Empty(t, upstream.requests)
	require.Empty(t, svc.running)
}
