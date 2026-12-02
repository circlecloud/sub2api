//go:build unit

package repository

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

var errSchedulerCacheInjectedMGet = errors.New("injected scheduler cache mget failure")

// schedulerCacheMGetFailHook 让写前读取失败，用于覆盖 MGET 失败后的降级写入路径。
type schedulerCacheMGetFailHook struct {
	mu       sync.Mutex
	failures int
}

func (h *schedulerCacheMGetFailHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *schedulerCacheMGetFailHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if strings.EqualFold(cmd.Name(), "mget") {
			h.recordFailure()
			return errSchedulerCacheInjectedMGet
		}
		return next(ctx, cmd)
	}
}

func (h *schedulerCacheMGetFailHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		for _, cmd := range cmds {
			if strings.EqualFold(cmd.Name(), "mget") {
				h.recordFailure()
				return errSchedulerCacheInjectedMGet
			}
		}
		return next(ctx, cmds)
	}
}

func (h *schedulerCacheMGetFailHook) recordFailure() {
	h.mu.Lock()
	h.failures++
	h.mu.Unlock()
}

func (h *schedulerCacheMGetFailHook) failureCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.failures
}

func TestSchedulerCacheWriteAccountIDsSkipsUnchangedPayloads(t *testing.T) {
	ctx := context.Background()
	cache, _, recorder := newSchedulerCacheMemoUnit(t, defaultSchedulerSnapshotWriteChunkSize)
	accounts := []service.Account{
		memoTestAccount(901, "steady"),
		memoTestAccountOn(service.PlatformGemini, 902, "steady-gemini"),
	}

	ids, err := cache.writeAccountIDs(ctx, accounts)
	require.NoError(t, err)
	require.Equal(t, []int64{901, 902}, ids)
	firstAnthropic := memoRevision(t, cache, memoAnthropicRevisionKey)
	firstGemini := memoRevision(t, cache, schedulerAccountMetaRevisionKeyForPlatform(service.PlatformGemini))
	require.NotEmpty(t, firstAnthropic)

	recorder.reset()
	ids, err = cache.writeAccountIDs(ctx, accounts)
	require.NoError(t, err)
	require.Equal(t, []int64{901, 902}, ids, "unchanged accounts are still reported to the caller")
	// 记录器只保留命令名与首个参数：一次 MGET 覆盖整块旧载荷。
	require.Equal(t, []string{
		"mget " + schedulerAccountKey("901"),
		"expire " + schedulerAccountKey("901"),
		"expire " + schedulerAccountMetaKey("901"),
		"expire " + schedulerLastUsedKey("901"),
		"expire " + schedulerAccountKey("902"),
		"expire " + schedulerAccountMetaKey("902"),
		"expire " + schedulerLastUsedKey("902"),
	}, recorder.recorded(), "unchanged accounts only refresh TTLs")
	require.Equal(t, firstAnthropic, memoRevision(t, cache, memoAnthropicRevisionKey),
		"a stable payload must not advance its platform revision")
	require.Equal(t, firstGemini, memoRevision(t, cache, schedulerAccountMetaRevisionKeyForPlatform(service.PlatformGemini)))
	require.Empty(t, memoRevision(t, cache, schedulerAccountMetaRevisionKey), "a stable payload must not advance the global revision")
}

func TestSchedulerCacheWriteAccountIDsRewritesChangedPayloads(t *testing.T) {
	ctx := context.Background()
	cache, _, recorder := newSchedulerCacheMemoUnit(t, defaultSchedulerSnapshotWriteChunkSize)
	accounts := []service.Account{
		memoTestAccount(911, "steady"),
		memoTestAccount(912, "before"),
	}
	_, err := cache.writeAccountIDs(ctx, accounts)
	require.NoError(t, err)
	before := memoRevision(t, cache, memoAnthropicRevisionKey)

	changed := []service.Account{accounts[0], accounts[1]}
	changed[1].Name = "after"
	changed[1].Status = service.StatusDisabled
	changed[1].GroupIDs = []int64{77}
	recorder.reset()
	ids, err := cache.writeAccountIDs(ctx, changed)
	require.NoError(t, err)
	require.Equal(t, []int64{911, 912}, ids)
	require.Equal(t, []string{
		"mget " + schedulerAccountKey("911"),
		"expire " + schedulerAccountKey("911"),
		"expire " + schedulerAccountMetaKey("911"),
		"expire " + schedulerLastUsedKey("911"),
		"set " + schedulerAccountKey("912"),
		"set " + schedulerAccountMetaKey("912"),
		"expire " + schedulerLastUsedKey("912"),
		"set " + memoAnthropicRevisionKey,
	}, recorder.recorded(), "the changed payloads and their revision share the write batch")
	require.NotEqual(t, before, memoRevision(t, cache, memoAnthropicRevisionKey))

	cached, err := cache.GetAccount(ctx, 912)
	require.NoError(t, err)
	require.NotNil(t, cached)
	require.Equal(t, "after", cached.Name)
	require.Equal(t, service.StatusDisabled, cached.Status)
	require.Equal(t, []int64{77}, cached.GroupIDs)

	unchanged, err := cache.GetAccount(ctx, 911)
	require.NoError(t, err)
	require.NotNil(t, unchanged)
	require.Equal(t, "steady", unchanged.Name)
}

func TestSchedulerCacheWriteAccountIDsSkipsUnchangedChunks(t *testing.T) {
	ctx := context.Background()
	cache, _, recorder := newSchedulerCacheMemoUnit(t, 1)
	accounts := []service.Account{
		memoTestAccount(921, "a"),
		memoTestAccount(922, "b"),
		memoTestAccount(923, "c"),
	}
	_, err := cache.writeAccountIDs(ctx, accounts)
	require.NoError(t, err)

	accounts[1].Name = "b2"
	recorder.reset()
	_, err = cache.writeAccountIDs(ctx, accounts)
	require.NoError(t, err)
	require.Equal(t, []string{
		"mget " + schedulerAccountKey("921"),
		"mget " + schedulerAccountKey("922"),
		"mget " + schedulerAccountKey("923"),
		"expire " + schedulerAccountKey("921"),
		"expire " + schedulerAccountMetaKey("921"),
		"expire " + schedulerLastUsedKey("921"),
		"set " + schedulerAccountKey("922"),
		"set " + schedulerAccountMetaKey("922"),
		"expire " + schedulerLastUsedKey("922"),
		"set " + memoAnthropicRevisionKey,
		"expire " + schedulerAccountKey("923"),
		"expire " + schedulerAccountMetaKey("923"),
		"expire " + schedulerLastUsedKey("923"),
	}, recorder.recorded(), "TTL-only chunks leave the revision in the last payload write batch")
	batches := recorder.pipelineBatches()
	require.Len(t, batches, 3)
	require.Equal(t, "set "+memoAnthropicRevisionKey, batches[1][len(batches[1])-1])
}

type schedulerCacheBeforeExpireHook struct {
	key    string
	before func()
}

func (h schedulerCacheBeforeExpireHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h schedulerCacheBeforeExpireHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return next
}

func (h schedulerCacheBeforeExpireHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		for _, cmd := range cmds {
			if cmd.Name() == "expire" && cmd.Args()[1] == h.key {
				h.before()
				break
			}
		}
		return next(ctx, cmds)
	}
}

func TestSchedulerCacheSetSnapshotRejectsPayloadThatExpiredDuringRefresh(t *testing.T) {
	for _, key := range []string{schedulerAccountKey("951"), schedulerAccountMetaKey("951")} {
		t.Run(key, func(t *testing.T) {
			ctx := context.Background()
			cache, mr, _ := newSchedulerCacheMemoUnit(t, 2)
			bucket := memoTestBucket(155)
			accounts := []service.Account{memoTestAccount(951, "steady"), memoTestAccount(952, "before")}
			memoPublish(t, cache, bucket, accounts...)
			activeKey := schedulerBucketKey(schedulerActivePrefix, bucket)
			activeBefore, err := cache.rdb.Get(ctx, activeKey).Result()
			require.NoError(t, err)
			globalBefore := memoRevision(t, cache, schedulerAccountMetaRevisionKey)
			require.True(t, cache.rdb.Expire(ctx, key, time.Second).Val())
			cache.rdb.AddHook(schedulerCacheBeforeExpireHook{key: key, before: func() {
				mr.FastForward(2 * time.Second)
			}})

			accounts[1].Name = "after"
			token, err := cache.CaptureBucketWriteToken(ctx, bucket)
			require.NoError(t, err)
			require.ErrorContains(t, cache.SetSnapshot(ctx, bucket, token, accounts), key)

			activeAfter, err := cache.rdb.Get(ctx, activeKey).Result()
			require.NoError(t, err)
			require.Equal(t, activeBefore, activeAfter)
			require.False(t, mr.Exists(key))
			updated, err := cache.GetAccount(ctx, 952)
			require.NoError(t, err)
			require.NotNil(t, updated)
			require.Equal(t, "after", updated.Name)
			require.Eventually(t, func() bool {
				return memoRevisionValue(cache, schedulerAccountMetaRevisionKey) != globalBefore
			}, 2*time.Second, 5*time.Millisecond)

			require.NoError(t, cache.SetSnapshot(ctx, bucket, token, accounts))
			require.True(t, mr.Exists(key))
			require.Equal(t, []int64{951, 952}, memoIDs(memoRead(t, cache, bucket)))
		})
	}
}

func TestSchedulerCacheWriteAccountIDsPlatformChangeAdvancesGlobalRevision(t *testing.T) {
	ctx := context.Background()
	cache, _, _ := newSchedulerCacheMemoUnit(t, defaultSchedulerSnapshotWriteChunkSize)
	moved := memoTestAccountOn(service.PlatformGemini, 931, "moved")
	_, err := cache.writeAccountIDs(ctx, []service.Account{moved})
	require.NoError(t, err)
	require.NotEmpty(t, memoRevision(t, cache, schedulerAccountMetaRevisionKeyForPlatform(service.PlatformGemini)))
	require.Empty(t, memoRevision(t, cache, schedulerAccountMetaRevisionKey))

	moved.Platform = service.PlatformAnthropic
	moved.Name = "moved-again"
	_, err = cache.writeAccountIDs(ctx, []service.Account{moved})
	require.NoError(t, err)
	require.NotEmpty(t, memoRevision(t, cache, schedulerAccountMetaRevisionKey),
		"a platform change must still advance the global revision")

	cached, err := cache.GetAccount(ctx, 931)
	require.NoError(t, err)
	require.NotNil(t, cached)
	require.Equal(t, service.PlatformAnthropic, cached.Platform)
	require.Equal(t, "moved-again", cached.Name)
}

func TestSchedulerCacheWriteAccountIDsFallsBackWhenPayloadReadFails(t *testing.T) {
	ctx := context.Background()
	cache, mr, recorder := newSchedulerCacheMemoUnit(t, defaultSchedulerSnapshotWriteChunkSize)
	account := memoTestAccount(941, "initial")
	_, err := cache.writeAccountIDs(ctx, []service.Account{account})
	require.NoError(t, err)
	lastUsed := time.Unix(1_700_000_000, 0)
	require.NoError(t, cache.UpdateLastUsed(ctx, map[int64]time.Time{account.ID: lastUsed}))
	mr.FastForward(time.Hour)

	hook := &schedulerCacheMGetFailHook{}
	cache.rdb.AddHook(hook)

	recorder.reset()
	_, err = cache.writeAccountIDs(ctx, []service.Account{account})
	require.NoError(t, err, "a payload read failure must not fail the write")
	require.Positive(t, hook.failureCount())
	require.Equal(t, []string{
		"mget " + schedulerAccountKey("941"),
		"set " + schedulerAccountKey("941"),
		"set " + schedulerAccountMetaKey("941"),
		"expire " + schedulerLastUsedKey("941"),
		"set " + memoAnthropicRevisionKey,
	}, recorder.recorded(), "the fallback rewrites the payloads and refreshes the existing last_used TTL")
	for _, key := range []string{schedulerAccountKey("941"), schedulerAccountMetaKey("941"), schedulerLastUsedKey("941")} {
		ttl, err := cache.rdb.TTL(ctx, key).Result()
		require.NoError(t, err)
		require.Equal(t, schedulerAccountCacheTTL, ttl)
	}
	lastUsedMillis, err := cache.rdb.Get(ctx, schedulerLastUsedKey("941")).Int64()
	require.NoError(t, err)
	require.Equal(t, lastUsed.UnixMilli(), lastUsedMillis)

	account.Platform = service.PlatformGemini
	account.Name = "moved"
	recorder.reset()
	_, err = cache.writeAccountIDs(ctx, []service.Account{account})
	require.NoError(t, err)
	require.NotEmpty(t, memoRevision(t, cache, schedulerAccountMetaRevisionKey),
		"the fallback SET ... GET path still detects platform changes")

	cachedPayload, err := cache.rdb.Get(ctx, schedulerAccountKey("941")).Result()
	require.NoError(t, err)
	cached, err := decodeCachedAccount(cachedPayload)
	require.NoError(t, err)
	require.Equal(t, service.PlatformGemini, cached.Platform)
}
