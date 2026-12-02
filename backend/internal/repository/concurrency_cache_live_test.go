package repository

import (
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestLiveLeaseReplacesRegularSlotsAndCountsTowardLimits(t *testing.T) {
	redisServer := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	regular := NewConcurrencyCache(client, 15, 900)
	live, ok := regular.(service.LiveConcurrencyCache)
	require.True(t, ok)
	ctx := context.Background()

	accountAcquired, err := regular.AcquireAccountSlot(ctx, 10, 1, "regular-account")
	require.NoError(t, err)
	require.True(t, accountAcquired)
	userAcquired, err := regular.AcquireUserSlot(ctx, 20, 1, "regular-user")
	require.NoError(t, err)
	require.True(t, userAcquired)

	acquired, err := live.AcquireLiveLease(ctx, 10, 1, 20, 1, 30, "live-lease", true)
	require.NoError(t, err)
	require.True(t, acquired)
	require.NoError(t, regular.ReleaseAccountSlot(ctx, 10, "regular-account"))
	require.NoError(t, regular.ReleaseUserSlot(ctx, 20, "regular-user"))

	accountCount, err := regular.GetAccountConcurrency(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, accountCount)
	userCount, err := regular.GetUserConcurrency(ctx, 20)
	require.NoError(t, err)
	require.Equal(t, 1, userCount)
	accountAcquired, err = regular.AcquireAccountSlot(ctx, 10, 1, "ordinary-blocked")
	require.NoError(t, err)
	require.False(t, accountAcquired)

	refreshed, err := live.RefreshLiveLease(ctx, 10, 20, 30, "live-lease")
	require.NoError(t, err)
	require.True(t, refreshed)
	require.NoError(t, live.ReleaseLiveLease(ctx, 10, 20, 30, "live-lease"))
	accountAcquired, err = regular.AcquireAccountSlot(ctx, 10, 1, "ordinary-allowed")
	require.NoError(t, err)
	require.True(t, accountAcquired)
}

func TestLiveLeaseExpiresWithoutRefresh(t *testing.T) {
	redisServer := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	regular := NewConcurrencyCache(client, 15, 900)
	live, ok := regular.(service.LiveConcurrencyCache)
	require.True(t, ok)
	ctx := context.Background()

	acquired, err := live.AcquireLiveLease(ctx, 10, 1, 20, 1, 30, "expired-live", false)
	require.NoError(t, err)
	require.True(t, acquired)

	redisServer.FastForward(61 * time.Second)
	acquired, err = regular.AcquireAccountSlot(ctx, 10, 1, "ordinary-after-expiry")
	require.NoError(t, err)
	require.True(t, acquired)
	refreshed, err := live.RefreshLiveLease(ctx, 10, 20, 30, "expired-live")
	require.NoError(t, err)
	require.False(t, refreshed)
}

func keyGenerationCachesForTest(t *testing.T) (*miniredis.Miniredis, *concurrencyCache, *concurrencyCache) {
	t.Helper()
	server := miniredis.RunT(t)
	server.SetTime(time.Unix(6000, 0))
	clients := []*redis.Client{
		redis.NewClient(&redis.Options{Addr: server.Addr()}),
		redis.NewClient(&redis.Options{Addr: server.Addr()}),
	}
	for _, client := range clients {
		t.Cleanup(func() { _ = client.Close() })
	}
	return server, NewConcurrencyCache(clients[0], 15, 900).(*concurrencyCache), NewConcurrencyCache(clients[1], 15, 900).(*concurrencyCache)
}

func TestKeyGenerationCache_SharedInstancesAtomicCapAndIsolation(t *testing.T) {
	_, first, second := keyGenerationCachesForTest(t)
	instances := []*service.ConcurrencyService{service.NewConcurrencyService(first), service.NewConcurrencyService(second)}
	type outcome struct {
		lease *service.KeyGenerationLease
		err   error
	}
	results := make(chan outcome, 40)
	start := make(chan struct{})
	for i := 0; i < cap(results); i++ {
		go func(svc *service.ConcurrencyService) {
			<-start
			lease, err := svc.AcquireKeyGeneration(context.Background(), 100, 4, 40, service.NewKeyGenerationRPMState())
			results <- outcome{lease, err}
		}(instances[i%len(instances)])
	}
	close(start)
	var leases []*service.KeyGenerationLease
	for i := 0; i < cap(results); i++ {
		result := <-results
		if result.err != nil {
			require.ErrorIs(t, result.err, service.ErrKeyConcurrencyLimit)
		} else {
			leases = append(leases, result.lease)
		}
	}
	require.Len(t, leases, 4)
	require.EqualValues(t, 4, first.rdb.ZCard(context.Background(), keyGenerationSlotKey(100)).Val())
	require.Equal(t, "4", first.rdb.HGet(context.Background(), keyGenerationRPMKey(100), "count").Val())
	other, err := instances[1].AcquireKeyGeneration(context.Background(), 101, 1, 1, service.NewKeyGenerationRPMState())
	require.NoError(t, err)
	other.Release()
	for _, lease := range leases {
		lease.Release()
	}
	require.Zero(t, first.rdb.ZCard(context.Background(), keyGenerationSlotKey(100)).Val())
}

func TestKeyGenerationCache_ZeroTracksAndTighteningIncludesExistingSlots(t *testing.T) {
	_, first, second := keyGenerationCachesForTest(t)
	ctx := context.Background()
	for _, slotID := range []string{"zero-first", "zero-second"} {
		ok, err := first.AcquireKeyGenerationSlot(ctx, 110, 0, slotID)
		require.NoError(t, err)
		require.True(t, ok)
	}
	ok, err := second.AcquireKeyGenerationSlot(ctx, 110, 1, "limited-third")
	require.NoError(t, err)
	require.False(t, ok)
	// An existing stable slot remains idempotent even after lowering the cap.
	ok, err = second.AcquireKeyGenerationSlot(ctx, 110, 1, "zero-first")
	require.NoError(t, err)
	require.True(t, ok)
	require.EqualValues(t, 2, first.rdb.ZCard(ctx, keyGenerationSlotKey(110)).Val())
	require.NoError(t, first.ReleaseKeyGenerationSlot(ctx, 110, "zero-first"))
	ok, err = second.AcquireKeyGenerationSlot(ctx, 110, 1, "limited-third")
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, first.ReleaseKeyGenerationSlot(ctx, 110, "zero-second"))
	ok, err = second.AcquireKeyGenerationSlot(ctx, 110, 1, "limited-third")
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = first.AcquireKeyGenerationSlot(ctx, 110, 2, "raised-cap")
	require.NoError(t, err)
	require.True(t, ok)
}

func TestKeyGenerationCache_GenerationAndLegacyStatsAreIndependent(t *testing.T) {
	_, cache, _ := keyGenerationCachesForTest(t)
	ctx := context.Background()
	require.NoError(t, cache.TrackAPIKeySlot(ctx, 120, "file-stats"))
	ok, err := cache.AcquireKeyGenerationSlot(ctx, 120, 1, "generation")
	require.NoError(t, err)
	require.True(t, ok, "non-generation stats must not consume generation capacity")
	stats, err := cache.GetAPIKeyConcurrencyBatch(ctx, []int64{120})
	require.NoError(t, err)
	require.Equal(t, 1, stats[120], "admission slots must not be added to legacy stats")
	require.Zero(t, cache.rdb.Exists(ctx, keyGenerationRPMKey(120)).Val(), "stats and slots do not charge RPM themselves")
	require.NoError(t, cache.ReleaseKeyGenerationSlot(ctx, 120, "generation"))
	stats, err = cache.GetAPIKeyConcurrencyBatch(ctx, []int64{120})
	require.NoError(t, err)
	require.Equal(t, 1, stats[120])
}

func TestKeyGenerationCache_RefreshKeepsLongSlotAliveAndNeverRecreatesMissingMember(t *testing.T) {
	server, cache, peer := keyGenerationCachesForTest(t)
	ctx := context.Background()
	now := time.Unix(6000, 0)
	ok, err := cache.AcquireKeyGenerationSlot(ctx, 130, 0, "long-generation")
	require.NoError(t, err)
	require.True(t, ok)
	for i := 0; i < 4; i++ {
		now = now.Add(40 * time.Second)
		server.SetTime(now)
		server.FastForward(40 * time.Second)
		ok, err = cache.RefreshKeyGenerationSlot(ctx, 130, "long-generation")
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, service.KeyGenerationLeaseTTL, server.TTL(keyGenerationSlotKey(130)))
	}
	ok, err = peer.AcquireKeyGenerationSlot(ctx, 130, 1, "blocked-peer")
	require.NoError(t, err)
	require.False(t, ok, "long generation remains counted beyond its original TTL")
	require.NoError(t, cache.ReleaseKeyGenerationSlot(ctx, 130, "long-generation"))
	ok, err = cache.RefreshKeyGenerationSlot(ctx, 130, "long-generation")
	require.NoError(t, err)
	require.False(t, ok)
	ok, err = peer.AcquireKeyGenerationSlot(ctx, 130, 1, "new-peer")
	require.NoError(t, err)
	require.True(t, ok)
	now = now.Add(service.KeyGenerationLeaseTTL + time.Second)
	server.SetTime(now)
	server.FastForward(service.KeyGenerationLeaseTTL + time.Second)
	ok, err = peer.RefreshKeyGenerationSlot(ctx, 130, "new-peer")
	require.NoError(t, err)
	require.False(t, ok, "expired ownership cannot be restored by refresh")
}

func TestKeyGenerationCache_ReapsExpiredMemberWithoutRemovingLivePeer(t *testing.T) {
	server, cache, _ := keyGenerationCachesForTest(t)
	ctx := context.Background()
	ok, err := cache.AcquireKeyGenerationSlot(ctx, 140, 0, "crashed")
	require.NoError(t, err)
	require.True(t, ok)
	server.SetTime(time.Unix(6040, 0))
	server.FastForward(40 * time.Second)
	ok, err = cache.AcquireKeyGenerationSlot(ctx, 140, 0, "live-peer")
	require.NoError(t, err)
	require.True(t, ok)
	server.SetTime(time.Unix(6080, 0))
	server.FastForward(40 * time.Second)
	ok, err = cache.AcquireKeyGenerationSlot(ctx, 140, 1, "new-generation")
	require.NoError(t, err)
	require.False(t, ok)
	require.ErrorIs(t, cache.rdb.ZScore(ctx, keyGenerationSlotKey(140), "crashed").Err(), redis.Nil)
	require.NoError(t, cache.rdb.ZScore(ctx, keyGenerationSlotKey(140), "live-peer").Err())
}

func TestKeyGenerationCache_RPMFixedMinuteBoundariesAndZeroTracking(t *testing.T) {
	server, cache, peer := keyGenerationCachesForTest(t)
	ctx := context.Background()
	server.SetTime(time.Unix(6058, 0))
	for _, remaining := range []int{1, 0} {
		result, err := cache.AdmitKeyGenerationRPM(ctx, 150, 2)
		require.NoError(t, err)
		require.True(t, result.Allowed)
		require.Equal(t, remaining, result.Remaining)
		require.Equal(t, 2*time.Second, result.RetryAfter)
	}
	for i := 0; i < 3; i++ {
		result, err := peer.AdmitKeyGenerationRPM(ctx, 150, 2)
		require.NoError(t, err)
		require.False(t, result.Allowed)
		require.Zero(t, result.Remaining)
	}
	require.Equal(t, "2", cache.rdb.HGet(ctx, keyGenerationRPMKey(150), "count").Val())
	server.SetTime(time.Unix(6059, 0))
	result, err := cache.AdmitKeyGenerationRPM(ctx, 150, 2)
	require.NoError(t, err)
	require.False(t, result.Allowed)
	require.Equal(t, time.Second, result.RetryAfter)
	server.SetTime(time.Unix(6060, 0))
	result, err = peer.AdmitKeyGenerationRPM(ctx, 150, 2)
	require.NoError(t, err)
	require.True(t, result.Allowed)
	require.Equal(t, 1, result.Remaining)
	require.Equal(t, 60*time.Second, result.RetryAfter)
	require.Equal(t, "1", cache.rdb.HGet(ctx, keyGenerationRPMKey(150), "count").Val())
	require.Equal(t, 120*time.Second, server.TTL(keyGenerationRPMKey(150)))

	for i := 0; i < 2; i++ {
		result, err = cache.AdmitKeyGenerationRPM(ctx, 151, 0)
		require.NoError(t, err)
		require.True(t, result.Allowed)
		require.Equal(t, -1, result.Remaining)
	}
	result, err = peer.AdmitKeyGenerationRPM(ctx, 151, 2)
	require.NoError(t, err)
	require.False(t, result.Allowed, "tightening RPM includes admissions made at zero limit")
	require.Equal(t, "2", cache.rdb.HGet(ctx, keyGenerationRPMKey(151), "count").Val())
	require.Len(t, server.Keys(), 2, "each key owns one fixed Redis RPM key")
}

func TestKeyGenerationCache_RPMAtomicCompetitionAcrossInstances(t *testing.T) {
	_, first, second := keyGenerationCachesForTest(t)
	caches := []*concurrencyCache{first, second}
	type outcome struct {
		result service.KeyRPMResult
		err    error
	}
	results := make(chan outcome, 48)
	start := make(chan struct{})
	for i := 0; i < cap(results); i++ {
		go func(cache *concurrencyCache) {
			<-start
			result, err := cache.AdmitKeyGenerationRPM(context.Background(), 160, 5)
			results <- outcome{result, err}
		}(caches[i%len(caches)])
	}
	close(start)
	allowed := 0
	for i := 0; i < cap(results); i++ {
		result := <-results
		require.NoError(t, result.err)
		if result.result.Allowed {
			allowed++
		}
	}
	require.Equal(t, 5, allowed)
	require.Equal(t, "5", first.rdb.HGet(context.Background(), keyGenerationRPMKey(160), "count").Val())
	result, err := first.AdmitKeyGenerationRPM(context.Background(), 161, 1)
	require.NoError(t, err)
	require.True(t, result.Allowed)
}

type keyGenerationLostReplyConn struct {
	net.Conn
	armed *atomic.Bool
}

func (c *keyGenerationLostReplyConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err == nil && c.armed.CompareAndSwap(true, false) {
		return 0, io.EOF
	}
	return n, err
}

func TestKeyGenerationCache_RPMUnknownReplyDisablesRedisClientRetry(t *testing.T) {
	server := miniredis.RunT(t)
	server.SetTime(time.Unix(6000, 0))
	var armed atomic.Bool
	client := redis.NewClient(&redis.Options{
		Addr: server.Addr(), Protocol: 2, DisableIdentity: true,
		MaxRetries: 3, MinRetryBackoff: -1, MaxRetryBackoff: -1,
		Dialer: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return &keyGenerationLostReplyConn{Conn: conn, armed: &armed}, nil
		},
	})
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, client.Ping(context.Background()).Err())
	cache := NewConcurrencyCache(client, 15, 900).(*concurrencyCache)
	armed.Store(true)
	_, err := cache.AdmitKeyGenerationRPM(context.Background(), 170, 10)
	require.Error(t, err, "a lost reply must remain unknown instead of retrying increment")
	require.False(t, armed.Load())
	require.Equal(t, "1", client.HGet(context.Background(), keyGenerationRPMKey(170), "count").Val())
}

func TestKeyGenerationCache_MissingRedisFailsClosedOnlyForConfiguredLimits(t *testing.T) {
	svc := service.NewConcurrencyService(NewConcurrencyCache(nil, 15, 900))
	for _, limits := range [][2]int{{1, 0}, {0, 1}} {
		lease, err := svc.AcquireKeyGeneration(context.Background(), 180, limits[0], limits[1], service.NewKeyGenerationRPMState())
		require.Nil(t, lease)
		require.ErrorIs(t, err, service.ErrKeyAdmissionUnavailable)
	}
	lease, err := svc.AcquireKeyGeneration(context.Background(), 180, 0, 0, service.NewKeyGenerationRPMState())
	require.NoError(t, err)
	lease.Release()
}
