package repository

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newProxyPoolSelectionStoreTestClient(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return mr, rdb
}

func TestProxyPoolSelectionStoreAtomicCountAndOutOfOrderProtection(t *testing.T) {
	_, rdb := newProxyPoolSelectionStoreTestClient(t)
	store := &proxyPoolSelectionStore{rdb: rdb, ttl: time.Hour, indexTTL: 2 * time.Hour}
	ctx := context.Background()
	newer := time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)
	older := newer.Add(-time.Minute)

	require.NoError(t, store.RecordSelection(ctx, service.ProxyPoolSelection{PoolID: 7, MemberID: 101, LastSelectedAt: newer, LastTargetURL: "https://new.example", LastTargetHost: "new.example"}))
	require.NoError(t, store.RecordSelection(ctx, service.ProxyPoolSelection{PoolID: 7, MemberID: 101, LastSelectedAt: older, LastTargetURL: "https://old.example", LastTargetHost: "old.example"}))

	const concurrentWrites = 32
	var wg sync.WaitGroup
	errs := make(chan error, concurrentWrites)
	for range concurrentWrites {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- store.RecordSelection(ctx, service.ProxyPoolSelection{PoolID: 7, MemberID: 101, LastSelectedAt: older})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	selections, err := store.ListSelections(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, int64(concurrentWrites+2), selections[101].TotalSelections)
	require.Equal(t, newer, selections[101].LastSelectedAt)
	require.Equal(t, "https://new.example", selections[101].LastTargetURL)
	require.Equal(t, "new.example", selections[101].LastTargetHost)
}

func TestProxyPoolSelectionStoreTTLPoolIsolationAndDelete(t *testing.T) {
	mr, rdb := newProxyPoolSelectionStoreTestClient(t)
	store := &proxyPoolSelectionStore{rdb: rdb, ttl: time.Hour, indexTTL: 2 * time.Hour}
	ctx := context.Background()
	now := time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)

	require.NoError(t, store.RecordSelection(ctx, service.ProxyPoolSelection{PoolID: 7, MemberID: 101, LastSelectedAt: now}))
	require.NoError(t, store.RecordSelection(ctx, service.ProxyPoolSelection{PoolID: 7, MemberID: 102, LastSelectedAt: now}))
	require.NoError(t, store.RecordSelection(ctx, service.ProxyPoolSelection{PoolID: 8, MemberID: 101, LastSelectedAt: now}))
	require.Greater(t, mr.TTL(proxyPoolSelectionMemberKey(7, 101)), time.Duration(0))
	require.Greater(t, mr.TTL(proxyPoolSelectionIndexKey(7)), time.Hour)

	require.NoError(t, store.DeleteSelection(ctx, 7, 101))
	pool7, err := store.ListSelections(ctx, 7)
	require.NoError(t, err)
	require.NotContains(t, pool7, int64(101))
	require.Contains(t, pool7, int64(102))
	pool8, err := store.ListSelections(ctx, 8)
	require.NoError(t, err)
	require.Contains(t, pool8, int64(101))

	mr.FastForward(time.Hour + time.Second)
	pool7, err = store.ListSelections(ctx, 7)
	require.NoError(t, err)
	require.Empty(t, pool7)
	members, err := rdb.SMembers(ctx, proxyPoolSelectionIndexKey(7)).Result()
	require.NoError(t, err)
	require.Empty(t, members, "读取过期成员时应顺手清理索引")
}
