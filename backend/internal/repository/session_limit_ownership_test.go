package repository

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestSessionOwnershipPreservesLegacySessionKey(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer client.Close()
	cache := NewSessionLimitCache(client, 5).(*sessionLimitCache)
	ctx := context.Background()
	// Seed the pre-ownership key literally: changing its format would silently
	// discard existing occupancy during deployment.
	require.Equal(t, "session_limit:account:42", sessionLimitKey(42))
	require.NoError(t, client.ZAdd(ctx, "session_limit:account:42", redis.Z{Score: float64(time.Now().Unix()), Member: "existing"}).Err())
	allowed, token, err := cache.RegisterSessionOwned(ctx, 42, "new", 1, 5*time.Minute)
	require.NoError(t, err)
	require.False(t, allowed)
	require.Empty(t, token)
	allowed, token, err = cache.RegisterSessionOwned(ctx, 42, "existing", 1, 5*time.Minute)
	require.NoError(t, err)
	require.True(t, allowed)
	require.Empty(t, token)
	require.NoError(t, cache.ReleaseSessionOwned(ctx, 42, "existing", token))
	count, err := cache.GetActiveSessionCount(ctx, 42)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

func TestSessionOwnershipScripts(t *testing.T) {
	for _, mode := range []string{"new_failure", "success_then_failure", "concurrent_reuse", "legacy_reuse", "refresh", "expired_generation"} {
		t.Run(mode, func(t *testing.T) {
			mr := miniredis.RunT(t)
			client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
			defer client.Close()
			cache := NewSessionLimitCache(client, 5).(*sessionLimitCache)
			ctx := context.Background()
			allowed, first, err := cache.RegisterSessionOwned(ctx, 42, "S", 1, 5*time.Minute)
			require.NoError(t, err)
			require.True(t, allowed)
			require.NotEmpty(t, first)
			want := 1
			switch mode {
			case "new_failure":
				want = 0
			case "success_then_failure":
				// The successful request retains its token locally (never releases it).
				_, failed, err := cache.RegisterSessionOwned(ctx, 42, "S", 1, 5*time.Minute)
				require.NoError(t, err)
				require.Empty(t, failed)
				require.NoError(t, cache.ReleaseSessionOwned(ctx, 42, "S", failed))
			case "concurrent_reuse":
				var wg sync.WaitGroup
				for i := 0; i < 8; i++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						_, token, err := cache.RegisterSessionOwned(ctx, 42, "S", 1, 5*time.Minute)
						if err != nil {
							t.Error(err)
							return
						}
						if token != "" {
							t.Error("shared registration granted ownership")
						}
						if err := cache.ReleaseSessionOwned(ctx, 42, "S", token); err != nil {
							t.Error(err)
						}
					}()
				}
				wg.Wait()
			case "legacy_reuse":
				_, err := cache.RegisterSession(ctx, 42, "S", 1, 5*time.Minute)
				require.NoError(t, err)
			case "refresh":
				require.NoError(t, cache.RefreshSession(ctx, 42, "S", 5*time.Minute))
			case "expired_generation":
				require.NoError(t, client.ZAdd(ctx, sessionLimitKey(42), redis.Z{Score: 1, Member: "S"}).Err())
				_, next, err := cache.RegisterSessionOwned(ctx, 42, "S", 1, 5*time.Minute)
				require.NoError(t, err)
				require.NotEmpty(t, next)
				require.NotEqual(t, first, next)
			}
			require.NoError(t, cache.ReleaseSessionOwned(ctx, 42, "S", first))
			require.NoError(t, cache.ReleaseSessionOwned(ctx, 42, "S", first))
			count, err := cache.GetActiveSessionCount(ctx, 42)
			require.NoError(t, err)
			require.Equal(t, want, count)
			if want == 0 {
				allowed, err := cache.RegisterSession(ctx, 42, "next", 1, 5*time.Minute)
				require.NoError(t, err)
				require.True(t, allowed, "failed new session must free capacity immediately")
			}
		})
	}
}
