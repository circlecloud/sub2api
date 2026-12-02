package repository

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestProxyPoolMemberQualityCacheNilRedisReturnsExplicitErrors(t *testing.T) {
	t.Parallel()

	cache := &proxyPoolMemberQualityCache{}
	ctx := context.Background()
	report := &service.ProxyQualityCheckResult{ProxyID: 7, Score: 80}

	require.ErrorIs(t, cache.SetMemberQuality(ctx, 7, 101, report, time.Minute), errProxyPoolMemberQualityRedisUnavailable)
	_, err := cache.GetMemberQualities(ctx, 7, []int64{101})
	require.ErrorIs(t, err, errProxyPoolMemberQualityRedisUnavailable)
	require.ErrorIs(t, cache.DeleteMemberQuality(ctx, 7, 101), errProxyPoolMemberQualityRedisUnavailable)
}

func TestProxyPoolMemberQualityCacheRoundTripUsesPoolAndMemberScopedKey(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &proxyPoolMemberQualityCache{rdb: rdb}
	ctx := context.Background()
	report := &service.ProxyQualityCheckResult{
		ProxyID: 7, Score: 88, Grade: "B", Summary: "healthy", ExitIP: "203.0.113.8", Country: "United States", CountryCode: "US",
		BaseLatencyMs: 23, PassedCount: 2, WarnCount: 1, CheckedAt: time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC).Unix(),
		Items: []service.ProxyQualityCheckItem{{Target: "base_connectivity", Status: "pass", LatencyMs: 23, Message: "ok"}},
	}

	require.NoError(t, cache.SetMemberQuality(ctx, 7, 101, report, 0))
	require.Equal(t, 30*24*time.Hour, service.DefaultProxyPoolMemberQualityTTL)
	require.Equal(t, 30*24*time.Hour, mr.TTL(proxyPoolMemberQualityKey(7, 101)))
	payload, err := mr.Get(proxyPoolMemberQualityKey(7, 101))
	require.NoError(t, err)
	var stored service.ProxyQualityCheckResult
	require.NoError(t, json.Unmarshal([]byte(payload), &stored))
	require.Equal(t, *report, stored)

	qualities, err := cache.GetMemberQualities(ctx, 7, []int64{101, 101, 0, 999})
	require.NoError(t, err)
	require.Equal(t, map[int64]service.ProxyQualityCheckResult{101: *report}, qualities)
	otherPool, err := cache.GetMemberQualities(ctx, 8, []int64{101})
	require.NoError(t, err)
	require.Empty(t, otherPool)

	require.NoError(t, cache.DeleteMemberQuality(ctx, 7, 101))
	qualities, err = cache.GetMemberQualities(ctx, 7, []int64{101})
	require.NoError(t, err)
	require.Empty(t, qualities)
}

func TestProxyPoolMemberQualityCacheSkipsMalformedEntries(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &proxyPoolMemberQualityCache{rdb: rdb}
	ctx := context.Background()

	require.NoError(t, rdb.Set(ctx, proxyPoolMemberQualityKey(7, 101), "not-json", time.Minute).Err())
	qualities, err := cache.GetMemberQualities(ctx, 7, []int64{101})
	require.NoError(t, err)
	require.Empty(t, qualities)
}
