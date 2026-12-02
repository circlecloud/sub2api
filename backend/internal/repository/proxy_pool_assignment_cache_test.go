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

func newProxyPoolAssignmentTestCache(t *testing.T) (*proxyPoolAssignmentCache, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return &proxyPoolAssignmentCache{rdb: rdb}, mr
}

func TestProxyPoolAssignmentCacheNilRedisReturnsExplicitErrors(t *testing.T) {
	cache := &proxyPoolAssignmentCache{}
	ctx := context.Background()
	_, err := cache.AcquireMember(ctx, 9, 101, "request", "lease", "", []int64{11}, nil, 1, time.Minute)
	require.ErrorIs(t, err, errProxyPoolAssignmentRedisUnavailable)
	require.ErrorIs(t, cache.ReleaseRequest(ctx, 9, 101, "request", "lease", 11), errProxyPoolAssignmentRedisUnavailable)
}

func TestProxyPoolAssignmentCacheOwnerAndBindingUpdatesRemainConditionalAndAtomic(t *testing.T) {
	cache, mr := newProxyPoolAssignmentTestCache(t)
	ctx := context.Background()
	const poolID, accountID, otherAccountID, memberID = int64(7), int64(101), int64(202), int64(11)

	claimed, created, err := cache.ClaimMemberOwner(ctx, poolID, memberID, accountID, time.Hour)
	require.NoError(t, err)
	require.True(t, claimed)
	require.True(t, created)
	claimed, created, err = cache.ClaimMemberOwner(ctx, poolID, memberID, accountID, time.Hour)
	require.NoError(t, err)
	require.True(t, claimed)
	require.False(t, created)
	claimed, created, err = cache.ClaimMemberOwner(ctx, poolID, memberID, otherAccountID, time.Hour)
	require.NoError(t, err)
	require.False(t, claimed)
	require.False(t, created)
	require.Greater(t, mr.TTL(proxyPoolMemberOwnerKey(poolID, memberID)), 50*time.Minute)

	require.NoError(t, cache.SetAccountMembers(ctx, poolID, accountID, []int64{memberID}, time.Hour))
	stored, err := cache.GetAccountMembers(ctx, poolID, accountID)
	require.NoError(t, err)
	require.Equal(t, []int64{memberID}, stored)
	pools, err := cache.ListAccountPools(ctx, accountID)
	require.NoError(t, err)
	require.Equal(t, []int64{poolID}, pools)
	accounts, err := cache.ListPoolAccounts(ctx, poolID)
	require.NoError(t, err)
	require.Equal(t, []int64{accountID}, accounts)

	require.NoError(t, cache.DeleteMemberOwner(ctx, poolID, memberID, otherAccountID))
	owner, err := mr.Get(proxyPoolMemberOwnerKey(poolID, memberID))
	require.NoError(t, err)
	require.Equal(t, "101", owner)
	require.NoError(t, cache.DeleteMemberOwner(ctx, poolID, memberID, accountID))
	require.False(t, mr.Exists(proxyPoolMemberOwnerKey(poolID, memberID)))

	require.NoError(t, cache.DeleteAccountMembers(ctx, poolID, accountID))
	stored, err = cache.GetAccountMembers(ctx, poolID, accountID)
	require.NoError(t, err)
	require.Empty(t, stored)
	pools, err = cache.ListAccountPools(ctx, accountID)
	require.NoError(t, err)
	require.Empty(t, pools)
	accounts, err = cache.ListPoolAccounts(ctx, poolID)
	require.NoError(t, err)
	require.Empty(t, accounts)
}

func TestProxyPoolAssignmentCacheAcquireCoreMatrix(t *testing.T) {
	cache, _ := newProxyPoolAssignmentTestCache(t)
	ctx := context.Background()
	const poolID, accountID = int64(7), int64(101)

	result, err := cache.AcquireMember(ctx, poolID, accountID, "request-a", "lease-a", "session-a", []int64{11, 22}, []int64{11}, 1, time.Minute)
	require.NoError(t, err)
	require.Equal(t, int64(22), result.MemberID)
	require.True(t, result.Created)

	reused, err := cache.AcquireMember(ctx, poolID, accountID, "request-a", "unused", "session-a", []int64{22}, nil, 1, time.Minute)
	require.NoError(t, err)
	require.Equal(t, result.MemberID, reused.MemberID)
	require.Equal(t, result.LeaseToken, reused.LeaseToken)
	require.False(t, reused.Created)

	full, err := cache.AcquireMember(ctx, poolID, accountID, "request-b", "lease-b", "", []int64{22}, nil, 1, time.Minute)
	require.NoError(t, err)
	require.Zero(t, full.MemberID)
	counts, err := cache.GetActiveMemberCounts(ctx, poolID, accountID, []int64{22})
	require.NoError(t, err)
	require.Equal(t, 1, counts[22])
}

func TestProxyPoolAssignmentCacheFailReleaseAndHeartbeat(t *testing.T) {
	cache, mr := newProxyPoolAssignmentTestCache(t)
	ctx := context.Background()
	const poolID, accountID, memberID = int64(9), int64(101), int64(11)
	lease, err := cache.AcquireMember(ctx, poolID, accountID, "request", "lease", "session", []int64{memberID}, nil, 1, time.Minute)
	require.NoError(t, err)

	mr.FastForward(30 * time.Second)
	require.NoError(t, cache.HeartbeatMember(ctx, poolID, accountID, "request", lease.LeaseToken, time.Minute))
	require.Greater(t, mr.TTL(proxyPoolRuntimeSessionKey(poolID, accountID, "session")), 50*time.Second)

	failed, err := cache.FailMember(ctx, poolID, accountID, "request", "stale-lease", memberID, "session", time.Minute)
	require.NoError(t, err)
	require.False(t, failed)
	state, err := cache.GetRequest(ctx, poolID, accountID, "request")
	require.NoError(t, err)
	require.NotNil(t, state)
	counts, err := cache.GetActiveMemberCounts(ctx, poolID, accountID, []int64{memberID})
	require.NoError(t, err)
	require.Equal(t, 1, counts[memberID])

	failed, err = cache.FailMember(ctx, poolID, accountID, "request", lease.LeaseToken, memberID, "session", time.Minute)
	require.NoError(t, err)
	require.True(t, failed)
	state, err = cache.GetRequest(ctx, poolID, accountID, "request")
	require.NoError(t, err)
	require.Nil(t, state)
	tried, err := cache.GetTriedMembers(ctx, poolID, accountID, "request")
	require.NoError(t, err)
	require.Equal(t, []int64{memberID}, tried)

	lease, err = cache.AcquireMember(ctx, poolID, accountID, "request-2", "lease-2", "session-2", []int64{memberID}, nil, 1, time.Minute)
	require.NoError(t, err)
	require.NoError(t, cache.ReleaseRequest(ctx, poolID, accountID, "request-2", lease.LeaseToken, memberID))
	state, err = cache.GetRequest(ctx, poolID, accountID, "request-2")
	require.NoError(t, err)
	require.Nil(t, state)
}

func TestProxyPoolAssignmentCacheTriedRejectsInvalidValues(t *testing.T) {
	cache, _ := newProxyPoolAssignmentTestCache(t)
	ctx := context.Background()
	key := proxyPoolRuntimeTriedKey(7, 101, "request")
	require.NoError(t, cache.rdb.SAdd(ctx, key, "not-an-id").Err())
	_, err := cache.GetTriedMembers(ctx, 7, 101, "request")
	require.Error(t, err)
}

func TestProxyPoolAssignmentCacheClearRuntimeIsAccountScoped(t *testing.T) {
	cache, _ := newProxyPoolAssignmentTestCache(t)
	ctx := context.Background()
	for _, accountID := range []int64{42, 420} {
		lease, err := cache.AcquireMember(ctx, 7, accountID, "request", "lease", "session", []int64{accountID}, nil, 1, time.Minute)
		require.NoError(t, err)
		require.Equal(t, accountID, lease.MemberID)
	}
	require.NoError(t, cache.ClearRuntime(ctx, 7, 42))
	state, err := cache.GetRequest(ctx, 7, 42, "request")
	require.NoError(t, err)
	require.Nil(t, state)
	state, err = cache.GetRequest(ctx, 7, 420, "request")
	require.NoError(t, err)
	require.NotNil(t, state)
}

func TestProxyPoolAssignmentCacheMemberGeoUsesHashAndRequestedIDs(t *testing.T) {
	cache, mr := newProxyPoolAssignmentTestCache(t)
	ctx := context.Background()
	checkedAt := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	require.NoError(t, cache.SetMemberGeo(ctx, 7, 101, service.ProxyPoolMemberGeo{ExitIP: "203.0.113.9", CountryCode: "JP", GeoCheckedAt: &checkedAt}, 0))
	geos, err := cache.GetMemberGeos(ctx, 7, []int64{101, 999, 101})
	require.NoError(t, err)
	require.Len(t, geos, 1)
	require.Equal(t, "203.0.113.9", geos[101].ExitIP)
	require.Greater(t, mr.TTL(proxyPoolMemberGeoKey(7)), 29*24*time.Hour)
}

func TestProxyPoolRuntimeKeyPartsDoNotCollide(t *testing.T) {
	require.NotEqual(t, proxyPoolRuntimeRequestKey(1, 2, "request:a/b"), proxyPoolRuntimeRequestKey(1, 2, "request_a_b"))
	require.NotEqual(t, proxyPoolRuntimeSessionKey(1, 2, "session:a/b"), proxyPoolRuntimeSessionKey(1, 2, "session_a_b"))
}
