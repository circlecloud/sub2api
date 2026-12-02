package repository

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestOpenAISessionAdmission(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	cache := &gatewayCache{rdb: client}
	ctx := context.Background()
	admit := func(group int64, hash string, account, expected int64, ttl, renewal int) service.OpenAISessionAdmission {
		result, err := cache.AdmitOpenAISession(ctx, group, hash, account, expected, 15, ttl, renewal)
		require.NoError(t, err)
		return result
	}
	for i := 0; i < 15; i++ {
		require.Equal(t, service.OpenAISessionAdmitted, admit(1, fmt.Sprint(i), 10, 0, 3600, 0))
	}
	require.Equal(t, service.OpenAISessionCapacityFull, admit(2, "extra", 10, 0, 3600, 0))
	require.Equal(t, service.OpenAISessionAdmitted, admit(1, "0", 10, 0, 3600, 0))
	count, err := cache.CountOpenAISessions(ctx, 10)
	require.NoError(t, err)
	require.EqualValues(t, 15, count)
	require.Equal(t, service.OpenAISessionBindingConflict, admit(1, "0", 20, 0, 3600, 0))
	require.Equal(t, service.OpenAISessionAdmitted, admit(1, "0", 20, 10, 3600, 0))
	removed, err := cache.DeleteOpenAISession(ctx, 1, "0", 10)
	require.NoError(t, err)
	require.False(t, removed)
	id, err := cache.GetOpenAISession(ctx, 1, "0")
	require.NoError(t, err)
	require.EqualValues(t, 20, id)
	removed, err = cache.DeleteOpenAISession(ctx, 1, "0", 20)
	require.NoError(t, err)
	require.True(t, removed)
}

func TestOpenAISessionRenewal(t *testing.T) {
	server := miniredis.RunT(t)
	now := time.Now().Truncate(time.Millisecond)
	server.SetTime(now)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	cache := &gatewayCache{rdb: client}
	ctx := context.Background()
	key, index, member := openAISessionKeys(1, "session", 10)
	admit := func(renewal int) {
		result, err := cache.AdmitOpenAISession(ctx, 1, "session", 10, 0, 1, 100, renewal)
		require.NoError(t, err)
		require.Equal(t, service.OpenAISessionAdmitted, result)
	}
	admit(0)
	initial := server.TTL(key)
	require.Equal(t, 100*time.Second, initial)
	server.FastForward(20 * time.Second)
	server.SetTime(now.Add(20 * time.Second))
	admit(0)
	require.Equal(t, 80*time.Second, server.TTL(key))
	admit(10)
	require.Equal(t, 80*time.Second, server.TTL(key))
	admit(120)
	require.Equal(t, 120*time.Second, server.TTL(key))
	admit(120)
	require.Equal(t, 120*time.Second, server.TTL(key))
	score, err := client.ZScore(ctx, index, member).Result()
	require.NoError(t, err)
	require.Equal(t, float64(now.Add(140*time.Second).UnixMilli()), score)
	server.FastForward(121 * time.Second)
	server.SetTime(now.Add(141 * time.Second))
	count, err := cache.CountOpenAISessions(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, count)
	id, err := cache.GetOpenAISession(ctx, 1, "session")
	require.NoError(t, err)
	require.Zero(t, id)
}

func TestOpenAISessionRealRedis(t *testing.T) {
	addr := os.Getenv("OPENAI_SESSION_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set OPENAI_SESSION_TEST_REDIS_ADDR to a dedicated Redis instance")
	}
	client := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()
	require.NoError(t, client.Ping(ctx).Err())
	cache := &gatewayCache{rdb: client}
	group := time.Now().UnixNano()
	var admitted atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			result, err := cache.AdmitOpenAISession(ctx, group, fmt.Sprint(i), group, 0, 15, 10, 0)
			require.NoError(t, err)
			if result == service.OpenAISessionAdmitted {
				admitted.Add(1)
			}
		}(i)
	}
	wg.Wait()
	require.EqualValues(t, 15, admitted.Load())
	var winners atomic.Int64
	for i := int64(1); i <= 20; i++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			result, err := cache.AdmitOpenAISession(ctx, group, "race", id, 0, 1, 10, 0)
			require.NoError(t, err)
			if result == service.OpenAISessionAdmitted {
				winners.Add(1)
			}
		}(group + i)
	}
	wg.Wait()
	require.EqualValues(t, 1, winners.Load())
	id, err := cache.GetOpenAISession(ctx, group, "race")
	require.NoError(t, err)
	removed, err := cache.DeleteOpenAISession(ctx, group, "race", id+100)
	require.NoError(t, err)
	require.False(t, removed)
	removed, err = cache.DeleteOpenAISession(ctx, group, "race", id)
	require.NoError(t, err)
	require.True(t, removed)
	for i := 0; i < 50; i++ {
		_, err = cache.DeleteOpenAISession(ctx, group, fmt.Sprint(i), group)
		require.NoError(t, err)
	}
}

func TestOpenAISessionAtomicCapacity(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	cache := &gatewayCache{rdb: client}
	var admitted, failures atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			result, err := cache.AdmitOpenAISession(context.Background(), 1, fmt.Sprint(i), 10, 0, 15, 3600, 0)
			if err != nil {
				failures.Add(1)
				return
			}
			if result == service.OpenAISessionAdmitted {
				admitted.Add(1)
			}
		}(i)
	}
	wg.Wait()
	require.Zero(t, failures.Load())
	require.EqualValues(t, 15, admitted.Load())
}
