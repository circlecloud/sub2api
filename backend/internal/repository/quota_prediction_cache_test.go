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

func TestQuotaPredictionCache(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := NewQuotaPredictionCache(rdb)
	ctx := context.Background()
	doc, err := cache.Get(ctx, 12, "codex")
	require.NoError(t, err)
	require.Nil(t, doc)
	now := time.Now().UTC().Truncate(time.Second)
	value := &service.QuotaPredictionDocument{RecentResets: []service.QuotaPredictionReset{{CycleID: "old", CycleStart: now.Add(-7 * 24 * time.Hour), ResetAt: now.Add(time.Hour), EndedAt: now, EndReason: "manual", WindowMinutes: 10080, MaxUsedPercent: 60, ManualResetAt: now.Add(-time.Minute), ResetTime: now}}}
	require.Equal(t, "quota:prediction:v1:12:codex", quotaPredictionKey(12, "codex"))
	require.Equal(t, 120*24*time.Hour, quotaPredictionTTL)
	require.NoError(t, cache.Set(ctx, 12, "codex", value))
	require.Equal(t, quotaPredictionTTL, mr.TTL(quotaPredictionKey(12, "codex")))
	mr.FastForward(time.Hour)
	doc, err = cache.Get(ctx, 12, "codex")
	require.NoError(t, err)
	require.Equal(t, value, doc)
	require.Equal(t, quotaPredictionTTL-time.Hour, mr.TTL(quotaPredictionKey(12, "codex")))
	doc, err = cache.Get(ctx, 12, "codex_bengalfox")
	require.NoError(t, err)
	require.Nil(t, doc)
	doc, err = cache.Get(ctx, 13, "codex")
	require.NoError(t, err)
	require.Nil(t, doc)
	require.NoError(t, cache.Set(ctx, 12, "codex", value))
	require.Equal(t, quotaPredictionTTL, mr.TTL(quotaPredictionKey(12, "codex")))
	require.NoError(t, mr.Set(quotaPredictionKey(12, "codex"), "{invalid"))
	doc, err = cache.Get(ctx, 12, "codex")
	require.NoError(t, err)
	require.Nil(t, doc)
	require.NoError(t, cache.Set(ctx, 12, "codex", value))
	mr.FastForward(quotaPredictionTTL)
	doc, err = cache.Get(ctx, 12, "codex")
	require.NoError(t, err)
	require.Nil(t, doc)
	mr.SetError("ERR unavailable")
	_, err = cache.Get(ctx, 12, "codex")
	require.Error(t, err)
	require.Error(t, cache.Set(ctx, 12, "codex", value))
}
