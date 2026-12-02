package repository

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestSIWCOwnedRefreshLockCannotDeleteSuccessor(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &geminiTokenCache{rdb: rdb}
	ctx := context.Background()
	acquired, err := cache.AcquireOwnedRefreshLock(ctx, "synthetic-account", "synthetic-owner-a", time.Minute)
	require.NoError(t, err)
	require.True(t, acquired)
	acquired, err = cache.AcquireOwnedRefreshLock(ctx, "synthetic-account", "synthetic-owner-b", time.Minute)
	require.NoError(t, err)
	require.False(t, acquired)
	require.NoError(t, cache.ReleaseOwnedRefreshLock(ctx, "synthetic-account", "synthetic-owner-b"))
	require.True(t, server.Exists(oauthRefreshLockKeyPrefix+"synthetic-account"))
	server.FastForward(time.Minute + time.Second)
	acquired, err = cache.AcquireOwnedRefreshLock(ctx, "synthetic-account", "synthetic-owner-b", time.Minute)
	require.NoError(t, err)
	require.True(t, acquired)
	require.NoError(t, cache.ReleaseOwnedRefreshLock(ctx, "synthetic-account", "synthetic-owner-a"))
	require.True(t, server.Exists(oauthRefreshLockKeyPrefix+"synthetic-account"))
	require.NoError(t, cache.ReleaseOwnedRefreshLock(ctx, "synthetic-account", "synthetic-owner-b"))
	require.False(t, server.Exists(oauthRefreshLockKeyPrefix+"synthetic-account"))
}
