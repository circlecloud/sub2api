package repository

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newUsageActivityCacheTest(t *testing.T) (*UsageActivityCache, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { require.NoError(t, rdb.Close()) })
	return NewUsageActivityCache(rdb), mr
}

func TestUsageActivityCacheSnapshotRoundTripUsesWeeklyKeyAndFixedTTL(t *testing.T) {
	cache, mr := newUsageActivityCacheTest(t)
	ctx := context.Background()
	snapshot := &service.UsageActivitySnapshot{
		Coverage: service.UsageActivityCoverage{Start: "2025-09-04", End: "2026-09-03"},
		Items: []usagestats.UserDailyActivity{
			{Date: "2025-09-04"},
			{Date: "2025-09-05", Requests: 2, TotalTokens: 9, ActualCost: 0.4},
		},
	}

	require.NoError(t, cache.SetUsageActivitySnapshot(ctx, "2026-08-30", 42, "America/New_York", snapshot))
	key := cache.snapshotKey("2026-08-30", 42, "America/New_York")
	require.Equal(t, "usage:activity:v2:2026-08-30:42:America/New_York", key)
	require.NotEqual(t, key, cache.snapshotKey("2026-09-06", 42, "America/New_York"))
	require.Equal(t, usageActivitySnapshotTTL, mr.TTL(key))

	got, err := cache.GetUsageActivitySnapshot(ctx, "2026-08-30", 42, "America/New_York")
	require.NoError(t, err)
	require.Equal(t, snapshot, got)

	payload, err := mr.Get(key)
	require.NoError(t, err)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(payload), &raw))
	require.Contains(t, raw, "coverage")
	require.Contains(t, raw, "items")
	var items []json.RawMessage
	require.NoError(t, json.Unmarshal(raw["items"], &items))
	require.JSONEq(t, `{"date":"2025-09-04","requests":0,"total_tokens":0,"actual_cost":0}`, string(items[0]))
}

func TestUsageActivityCacheMissCorruptionAndRedisError(t *testing.T) {
	cache, mr := newUsageActivityCacheTest(t)
	ctx := context.Background()
	_, err := cache.GetUsageActivitySnapshot(ctx, "2026-08-30", 9, "UTC")
	require.ErrorIs(t, err, service.ErrUsageActivityCacheMiss)

	mr.Set(cache.snapshotKey("2026-08-30", 9, "UTC"), `{broken`)
	_, err = cache.GetUsageActivitySnapshot(ctx, "2026-08-30", 9, "UTC")
	require.ErrorIs(t, err, service.ErrUsageActivityCacheCorrupt)

	mr.Close()
	_, err = cache.GetUsageActivitySnapshot(ctx, "2026-08-30", 9, "UTC")
	require.Error(t, err)
	require.NotErrorIs(t, err, service.ErrUsageActivityCacheMiss)
}
