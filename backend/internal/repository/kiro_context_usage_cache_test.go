package repository

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestGatewayCacheKiroContextTokens(t *testing.T) {
	mr := miniredis.RunT(t)
	cache := &gatewayCache{rdb: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	ctx := context.Background()
	const key = "kiro:ctx_usage:7:sess-1"

	// 未命中不是错误。
	value, ok, err := cache.GetKiroContextUsage(ctx, key)
	require.NoError(t, err)
	require.False(t, ok)
	require.Empty(t, value)

	// 写入后原样读回，有效期为传入的 TTL。
	require.NoError(t, cache.SetKiroContextUsage(ctx, key, "100005:800", 24*time.Hour))
	raw, err := mr.Get(key)
	require.NoError(t, err)
	require.Equal(t, "100005:800", raw)
	value, ok, err = cache.GetKiroContextUsage(ctx, key)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "100005:800", value)
	require.Equal(t, 24*time.Hour, mr.TTL(key))

	// 重复写入覆盖取值并把有效期续回 24h。
	mr.FastForward(20 * time.Hour)
	require.Equal(t, 4*time.Hour, mr.TTL(key))
	require.NoError(t, cache.SetKiroContextUsage(ctx, key, "150000:0", 24*time.Hour))
	value, ok, err = cache.GetKiroContextUsage(ctx, key)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "150000:0", value)
	require.Equal(t, 24*time.Hour, mr.TTL(key))

	// 未注入 Redis 时安全返回错误，不 panic。
	_, _, err = (&gatewayCache{}).GetKiroContextUsage(ctx, key)
	require.Error(t, err)
	require.Error(t, (&gatewayCache{}).SetKiroContextUsage(ctx, key, "1:0", time.Hour))
}
