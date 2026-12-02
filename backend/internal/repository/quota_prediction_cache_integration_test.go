//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestQuotaPredictionCacheIntegration(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := NewQuotaPredictionCache(rdb)
	document := &service.QuotaPredictionDocument{RecentResets: []service.QuotaPredictionReset{{CycleID: "recorded", ResetTime: time.Now().UTC().Truncate(time.Second)}}}
	require.NoError(t, cache.Set(ctx, 17, "codex", document))
	result, err := cache.Get(ctx, 17, "codex")
	require.NoError(t, err)
	require.Equal(t, document, result)
	ttl, err := rdb.TTL(ctx, quotaPredictionKey(17, "codex")).Result()
	require.NoError(t, err)
	assertTTLWithin(t, ttl, quotaPredictionTTL-time.Second, quotaPredictionTTL)
	result, err = cache.Get(ctx, 17, "codex_bengalfox")
	require.NoError(t, err)
	require.Nil(t, result)
	// A read must not renew a shorter remaining TTL.
	require.NoError(t, rdb.Expire(ctx, quotaPredictionKey(17, "codex"), time.Hour).Err())
	_, err = cache.Get(ctx, 17, "codex")
	require.NoError(t, err)
	ttl, err = rdb.TTL(ctx, quotaPredictionKey(17, "codex")).Result()
	require.NoError(t, err)
	require.LessOrEqual(t, ttl, time.Hour)
	require.NoError(t, cache.Set(ctx, 17, "codex", document))
	ttl, err = rdb.TTL(ctx, quotaPredictionKey(17, "codex")).Result()
	require.NoError(t, err)
	assertTTLWithin(t, ttl, quotaPredictionTTL-time.Second, quotaPredictionTTL)
}
