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

func newKiroAccountFlowRedisStoreForTest(t *testing.T) (service.KiroAccountFlowStore, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return NewKiroAccountFlowStore(rdb), mr
}

func TestKiroAccountFlowStore_AdmissionLockUsesPoolKeyAndToken(t *testing.T) {
	ctx := context.Background()
	store, mr := newKiroAccountFlowRedisStoreForTest(t)

	ok, err := store.TryAcquireAdmission(ctx, "abc", "owner", 10*time.Second)
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, mr.Exists("lock:kiro:account-flow:admission:abc"))

	ok, err = store.TryAcquireAdmission(ctx, "abc", "contender", 10*time.Second)
	require.NoError(t, err)
	require.False(t, ok)

	require.NoError(t, store.ReleaseAdmission(ctx, "abc", "contender"))
	ok, err = store.TryAcquireAdmission(ctx, "abc", "contender", 10*time.Second)
	require.NoError(t, err)
	require.False(t, ok)

	require.NoError(t, store.ReleaseAdmission(ctx, "abc", "owner"))
	ok, err = store.TryAcquireAdmission(ctx, "abc", "next", 10*time.Second)
	require.NoError(t, err)
	require.True(t, ok)
}

func TestKiroAccountFlowStore_EnqueueIfNotFullUsesBoundedFIFOKey(t *testing.T) {
	ctx := context.Background()
	store, mr := newKiroAccountFlowRedisStoreForTest(t)

	ok, length, err := store.EnqueueIfNotFull(ctx, "abc", "t1", 2, time.Minute)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 1, length)

	ok, length, err = store.EnqueueIfNotFull(ctx, "abc", "t2", 2, time.Minute)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 2, length)

	ok, length, err = store.EnqueueIfNotFull(ctx, "abc", "t3", 2, time.Minute)
	require.NoError(t, err)
	require.False(t, ok)
	require.Equal(t, 2, length)
	items, err := mr.List("queue:kiro:account-flow:abc")
	require.NoError(t, err)
	require.Equal(t, []string{"t1", "t2"}, items)
}

func TestKiroAccountFlowStore_PositionRemoveAndPopHead(t *testing.T) {
	ctx := context.Background()
	store, _ := newKiroAccountFlowRedisStoreForTest(t)

	_, _, err := store.EnqueueIfNotFull(ctx, "fifo", "a", 10, time.Minute)
	require.NoError(t, err)
	_, _, err = store.EnqueueIfNotFull(ctx, "fifo", "b", 10, time.Minute)
	require.NoError(t, err)

	pos, length, atHead, err := store.Position(ctx, "fifo", "b")
	require.NoError(t, err)
	require.Equal(t, 1, pos)
	require.Equal(t, 2, length)
	require.False(t, atHead)

	popped, err := store.PopHeadIfToken(ctx, "fifo", "b")
	require.NoError(t, err)
	require.False(t, popped)

	popped, err = store.PopHeadIfToken(ctx, "fifo", "a")
	require.NoError(t, err)
	require.True(t, popped)

	pos, length, atHead, err = store.Position(ctx, "fifo", "b")
	require.NoError(t, err)
	require.Equal(t, 0, pos)
	require.Equal(t, 1, length)
	require.True(t, atHead)

	require.NoError(t, store.Remove(ctx, "fifo", "b"))
	_, length, _, err = store.Position(ctx, "fifo", "b")
	require.ErrorIs(t, err, service.ErrKiroAccountFlowTokenNotFound)
	require.Equal(t, 0, length)
}

func TestKiroAccountFlowStore_StartGateUsesAccountKeyAndTTL(t *testing.T) {
	ctx := context.Background()
	store, mr := newKiroAccountFlowRedisStoreForTest(t)

	ok, err := store.TryStartGate(ctx, 123, 10*time.Second)
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, mr.Exists("kiro:account-flow:start:123"))

	ok, err = store.TryStartGate(ctx, 123, 10*time.Second)
	require.NoError(t, err)
	require.False(t, ok)

	mr.FastForward(11 * time.Second)
	ok, err = store.TryStartGate(ctx, 123, 10*time.Second)
	require.NoError(t, err)
	require.True(t, ok)
}
