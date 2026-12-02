package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestProxyPoolMemberObservabilityCacheNilRedisReturnsExplicitErrors(t *testing.T) {
	t.Parallel()

	cache := &proxyPoolMemberObservabilityCache{}
	ctx := context.Background()

	_, err := cache.GetMemberConnectivityStates(ctx, 7, []int64{101})
	require.ErrorIs(t, err, errProxyPoolMemberObservabilityRedisUnavailable)
	_, err = cache.GetMemberUpstreamStates(ctx, 7, []int64{101})
	require.ErrorIs(t, err, errProxyPoolMemberObservabilityRedisUnavailable)
	require.ErrorIs(t, cache.SetMemberConnectivityState(ctx, 7, 101, service.ProxyPoolMemberConnectivityState{}, time.Minute), errProxyPoolMemberObservabilityRedisUnavailable)
	require.ErrorIs(t, cache.SetMemberUpstreamState(ctx, 7, 101, service.ProxyPoolMemberUpstreamState{}, time.Minute), errProxyPoolMemberObservabilityRedisUnavailable)
	require.ErrorIs(t, cache.DeleteMemberStates(ctx, 7, 101), errProxyPoolMemberObservabilityRedisUnavailable)
}

func TestProxyPoolMemberObservabilityCacheRoundTripUsesSeparateJSONKeys(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &proxyPoolMemberObservabilityCache{rdb: rdb}
	ctx := context.Background()
	now := time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)
	disabledUntil := now.Add(2 * time.Minute)
	connectivity := service.ProxyPoolMemberConnectivityState{Status: service.ProxyPoolMemberConnectivityReachable, LatencyMs: 23, CheckedAt: now}
	upstream := service.ProxyPoolMemberUpstreamState{Status: service.ProxyPoolMemberUpstreamRateLimited, StatusCode: 429, Error: "upstream status 429", ObservedAt: now, DisabledUntil: &disabledUntil, RetryAfterSeconds: 120}

	require.NoError(t, cache.SetMemberConnectivityState(ctx, 7, 101, connectivity, 3*time.Minute))
	require.NoError(t, cache.SetMemberUpstreamState(ctx, 7, 101, upstream, 7*time.Minute))
	require.Equal(t, 3*time.Minute, mr.TTL(proxyPoolMemberConnectivityKey(7, 101)))
	require.Equal(t, 7*time.Minute, mr.TTL(proxyPoolMemberUpstreamKey(7, 101)))

	connectivityStates, err := cache.GetMemberConnectivityStates(ctx, 7, []int64{101, 101, 0, 999})
	require.NoError(t, err)
	require.Equal(t, map[int64]service.ProxyPoolMemberConnectivityState{101: connectivity}, connectivityStates)
	upstreamStates, err := cache.GetMemberUpstreamStates(ctx, 7, []int64{101, 101, -1, 999})
	require.NoError(t, err)
	require.Equal(t, map[int64]service.ProxyPoolMemberUpstreamState{101: upstream}, upstreamStates)

	require.NoError(t, cache.DeleteMemberStates(ctx, 7, 101))
	require.False(t, mr.Exists(proxyPoolMemberConnectivityKey(7, 101)))
	require.False(t, mr.Exists(proxyPoolMemberUpstreamKey(7, 101)))
}

func TestProxyPoolMemberObservabilityCacheExpiredEntriesDegradeToMissing(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &proxyPoolMemberObservabilityCache{rdb: rdb}
	ctx := context.Background()

	require.NoError(t, cache.SetMemberConnectivityState(ctx, 7, 101, service.ProxyPoolMemberConnectivityState{Status: service.ProxyPoolMemberConnectivityReachable}, time.Second))
	require.NoError(t, cache.SetMemberUpstreamState(ctx, 7, 101, service.ProxyPoolMemberUpstreamState{Status: service.ProxyPoolMemberUpstreamRateLimited, StatusCode: 429}, time.Second))
	mr.FastForward(time.Second)

	connectivity, err := cache.GetMemberConnectivityStates(ctx, 7, []int64{101})
	require.NoError(t, err)
	require.Empty(t, connectivity)
	upstream, err := cache.GetMemberUpstreamStates(ctx, 7, []int64{101})
	require.NoError(t, err)
	require.Empty(t, upstream)
}

func TestProxyPoolMemberObservabilityCacheUsesDefaultTTLs(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &proxyPoolMemberObservabilityCache{rdb: rdb}
	ctx := context.Background()

	require.NoError(t, cache.SetMemberConnectivityState(ctx, 7, 101, service.ProxyPoolMemberConnectivityState{Status: service.ProxyPoolMemberConnectivityReachable}, 0))
	require.NoError(t, cache.SetMemberUpstreamState(ctx, 7, 101, service.ProxyPoolMemberUpstreamState{Status: service.ProxyPoolMemberUpstreamOK}, -time.Second))
	require.Equal(t, service.DefaultProxyPoolMemberConnectivityTTL, mr.TTL(proxyPoolMemberConnectivityKey(7, 101)))
	require.Equal(t, service.DefaultProxyPoolMemberUpstreamTTL, mr.TTL(proxyPoolMemberUpstreamKey(7, 101)))
}

func TestProxyPoolMemberObservabilityCacheRedisErrorsAreReturned(t *testing.T) {
	t.Parallel()

	rdb := redis.NewClient(&redis.Options{
		Addr:         "127.0.0.1:0",
		DialTimeout:  10 * time.Millisecond,
		ReadTimeout:  10 * time.Millisecond,
		WriteTimeout: 10 * time.Millisecond,
		MaxRetries:   0,
	})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &proxyPoolMemberObservabilityCache{rdb: rdb}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	_, err := cache.GetMemberConnectivityStates(ctx, 7, []int64{101})
	require.Error(t, err)
	_, err = cache.GetMemberUpstreamStates(ctx, 7, []int64{101})
	require.Error(t, err)
	require.Error(t, cache.SetMemberConnectivityState(ctx, 7, 101, service.ProxyPoolMemberConnectivityState{}, time.Minute))
	require.Error(t, cache.SetMemberUpstreamState(ctx, 7, 101, service.ProxyPoolMemberUpstreamState{}, time.Minute))
	require.Error(t, cache.DeletePoolMemberStates(ctx, 7, []int64{101}))
}

func TestProxyPoolMemberObservabilityCacheSkipsMissingAndMalformedEntries(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &proxyPoolMemberObservabilityCache{rdb: rdb}
	ctx := context.Background()

	require.NoError(t, rdb.Set(ctx, proxyPoolMemberConnectivityKey(7, 101), "not-json", time.Minute).Err())
	require.NoError(t, rdb.Set(ctx, proxyPoolMemberUpstreamKey(7, 101), "not-json", time.Minute).Err())
	connectivity, err := cache.GetMemberConnectivityStates(ctx, 7, []int64{101, 999})
	require.NoError(t, err)
	require.Empty(t, connectivity)
	upstream, err := cache.GetMemberUpstreamStates(ctx, 7, []int64{101, 999})
	require.NoError(t, err)
	require.Empty(t, upstream)
}

func TestProxyPoolMemberObservabilityCacheDeletesPoolMemberKeysWithoutScan(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &proxyPoolMemberObservabilityCache{rdb: rdb}
	ctx := context.Background()

	for _, memberID := range []int64{101, 102, 103} {
		require.NoError(t, cache.SetMemberConnectivityState(ctx, 7, memberID, service.ProxyPoolMemberConnectivityState{Status: service.ProxyPoolMemberConnectivityReachable}, time.Minute))
		require.NoError(t, cache.SetMemberUpstreamState(ctx, 7, memberID, service.ProxyPoolMemberUpstreamState{Status: service.ProxyPoolMemberUpstreamOK}, time.Minute))
	}
	require.NoError(t, cache.DeletePoolMemberStates(ctx, 7, []int64{101, 102, 102, 0}))
	for _, memberID := range []int64{101, 102} {
		require.False(t, mr.Exists(proxyPoolMemberConnectivityKey(7, memberID)))
		require.False(t, mr.Exists(proxyPoolMemberUpstreamKey(7, memberID)))
	}
	require.True(t, mr.Exists(proxyPoolMemberConnectivityKey(7, 103)))
	require.True(t, mr.Exists(proxyPoolMemberUpstreamKey(7, 103)))
}
