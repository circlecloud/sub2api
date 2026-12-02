package proxypoolassignment_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type memberRepo struct {
	members []service.ProxyPoolMember
}

type geoErrorAssignmentCache struct {
	service.ProxyPoolAssignmentCache
	err error
}

func (c *geoErrorAssignmentCache) SetMemberGeo(context.Context, int64, int64, service.ProxyPoolMemberGeo, time.Duration) error {
	return c.err
}

func (c *geoErrorAssignmentCache) GetMemberGeos(context.Context, int64, []int64) (map[int64]service.ProxyPoolMemberGeo, error) {
	return nil, c.err
}

func (r *memberRepo) ReplaceMembers(context.Context, int64, []service.ProxyPoolMember) error {
	return nil
}

func (r *memberRepo) ListAvailableMembers(context.Context, int64, time.Time) ([]service.ProxyPoolMember, error) {
	return append([]service.ProxyPoolMember(nil), r.members...), nil
}

func (r *memberRepo) ListMembersByProxyID(context.Context, int64) ([]service.ProxyPoolMember, error) {
	return append([]service.ProxyPoolMember(nil), r.members...), nil
}

func testMembers(count int) []service.ProxyPoolMember {
	members := make([]service.ProxyPoolMember, 0, count)
	for i := 1; i <= count; i++ {
		members = append(members, service.ProxyPoolMember{
			ID:            int64(i),
			ProxyID:       9,
			NormalizedURL: "http://proxy",
			Scheme:        service.ProxyProtocolHTTP,
			Status:        service.ProxyPoolMemberStatusActive,
			Enabled:       true,
			SortOrder:     i,
		})
	}
	return members
}

func newTestResolver(t *testing.T, repo service.ProxyPoolMemberRepository) *service.ProxyResolver {
	t.Helper()
	resolver, _ := newTestResolverWithCache(t, repo)
	return resolver
}

func newTestResolverWithCache(t *testing.T, repo service.ProxyPoolMemberRepository) (*service.ProxyResolver, service.ProxyPoolAssignmentCache) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := repository.NewProxyPoolAssignmentCache(rdb)
	return service.NewProxyResolverWithAssignmentCache(repo, nil, cache), cache
}

func testAccount(id int64, count, concurrency int, shared bool) *service.Account {
	return &service.Account{
		ID:          id,
		Concurrency: 10,
		Extra: map[string]any{
			service.AccountProxyPoolConfigExtraKey: map[string]any{"count": count, "concurrency": concurrency},
		},
		Proxy: &service.Proxy{
			ID:                         9,
			Protocol:                   service.ProxyProtocolPool,
			PoolCandidateEnabled:       false,
			PoolCandidateEnabledSet:    true,
			PoolAllowSharedAccounts:    shared,
			PoolAllowSharedAccountsSet: true,
		},
	}
}

func TestAssignmentRequestLifecycleReleasesCapacity(t *testing.T) {
	resolver, cache := newTestResolverWithCache(t, &memberRepo{members: testMembers(1)})
	t.Cleanup(resolver.Stop)
	account := testAccount(7, 1, 2, false)
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	secondCtx, cancelSecond := context.WithCancel(context.Background())
	defer cancelSecond()
	_, acquired, releaseFirst, err := resolver.PrepareAccountProxyPoolRequest(firstCtx, account)
	require.NoError(t, err)
	require.True(t, acquired)
	_, acquired, releaseSecond, err := resolver.PrepareAccountProxyPoolRequest(secondCtx, account)
	require.NoError(t, err)
	require.True(t, acquired)
	counts, err := cache.GetActiveMemberCounts(context.Background(), 9, 7, []int64{1})
	require.NoError(t, err)
	require.Equal(t, 2, counts[1])
	releaseFirst()
	counts, err = cache.GetActiveMemberCounts(context.Background(), 9, 7, []int64{1})
	require.NoError(t, err)
	require.Equal(t, 1, counts[1])
	cancelSecond()
	require.Eventually(t, func() bool {
		counts, err := cache.GetActiveMemberCounts(context.Background(), 9, 7, []int64{1})
		return err == nil && counts[1] == 0
	}, time.Second, 10*time.Millisecond)
	releaseSecond()
	resolver.ClearAccountProxyPoolAssignment(context.Background(), 7)
	members, err := cache.GetAccountMembers(context.Background(), 9, 7)
	require.NoError(t, err)
	require.Empty(t, members)
}

func TestMissingAccountConfigUsesDefaultAssignment(t *testing.T) {
	resolver := newTestResolver(t, &memberRepo{members: testMembers(2)})
	account := &service.Account{
		ID:          7,
		Concurrency: 10,
		Proxy: &service.Proxy{
			ID:                      9,
			Protocol:                service.ProxyProtocolPool,
			PoolCandidateEnabled:    false,
			PoolCandidateEnabledSet: true,
		},
	}

	summary, err := resolver.EnsureAccountProxyPoolAssignment(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, 1, summary.DesiredCount)
	require.Equal(t, 1, summary.AssignedCount)
	require.Equal(t, "ready", summary.Status)
}

func TestSnapshotReturnsRedisUnavailableError(t *testing.T) {
	resolver := service.NewProxyResolverWithAssignmentCache(
		&memberRepo{members: testMembers(2)},
		nil,
		repository.NewProxyPoolAssignmentCache(nil),
	)

	snapshot, err := resolver.AccountProxyPoolAssignmentSnapshot(context.Background(), testAccount(7, 2, 1, true))
	require.Error(t, err)
	require.Equal(t, "exhausted", snapshot.Status)
}

func TestSnapshotSingleMemberIncludesLatencyAndCachedGeo(t *testing.T) {
	members := testMembers(1)
	members[0].Country = "member-country"
	members[0].Region = "member-region"
	members[0].LatencyMs = proxyPoolInt(0)
	resolver, cache := newTestResolverWithCache(t, &memberRepo{members: members})
	account := testAccount(7, 1, 1, true)

	_, err := resolver.EnsureAccountProxyPoolAssignment(context.Background(), account)
	require.NoError(t, err)
	geoCache, ok := cache.(service.ProxyPoolMemberGeoCache)
	require.True(t, ok)
	require.NoError(t, geoCache.SetMemberGeo(context.Background(), 9, members[0].ID, service.ProxyPoolMemberGeo{
		Country: "cached-country",
		Region:  "",
	}, time.Hour))

	snapshot, err := resolver.AccountProxyPoolAssignmentSnapshot(context.Background(), account)

	require.NoError(t, err)
	require.Len(t, snapshot.ProxyConcurrencySlots, 1)
	slot := snapshot.ProxyConcurrencySlots[0]
	require.Equal(t, "cached-country", slot.Country)
	require.Equal(t, "member-region", slot.Region)
	require.NotNil(t, slot.LatencyMs)
	require.Zero(t, *slot.LatencyMs)
}

func TestSnapshotIgnoresGeoCacheReadFailure(t *testing.T) {
	members := testMembers(1)
	members[0].Country = "member-country"
	members[0].Region = "member-region"
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &geoErrorAssignmentCache{
		ProxyPoolAssignmentCache: repository.NewProxyPoolAssignmentCache(rdb),
		err:                      errors.New("geo cache unavailable"),
	}
	resolver := service.NewProxyResolverWithAssignmentCache(&memberRepo{members: members}, nil, cache)
	account := testAccount(7, 1, 1, true)

	_, err := resolver.EnsureAccountProxyPoolAssignment(context.Background(), account)
	require.NoError(t, err)
	snapshot, err := resolver.AccountProxyPoolAssignmentSnapshot(context.Background(), account)

	require.NoError(t, err)
	require.Len(t, snapshot.ProxyConcurrencySlots, 1)
	require.Equal(t, "member-country", snapshot.ProxyConcurrencySlots[0].Country)
	require.Equal(t, "member-region", snapshot.ProxyConcurrencySlots[0].Region)
}

func TestBalancedCapacityAndRelease(t *testing.T) {
	resolver := newTestResolver(t, &memberRepo{members: testMembers(3)})
	account := testAccount(7, 3, 2, true)
	cancels := make([]context.CancelFunc, 0, 6)

	for i := 0; i < 6; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		cancels = append(cancels, cancel)
		summary, acquired, _, err := resolver.PrepareAccountProxyPoolRequest(ctx, account)
		require.NoError(t, err)
		require.True(t, acquired)
		require.Equal(t, 6, summary.EffectiveConcurrency)
	}

	snapshot, err := resolver.AccountProxyPoolAssignmentSnapshot(context.Background(), account)
	require.NoError(t, err)
	require.Len(t, snapshot.ProxyConcurrencySlots, 3)
	for _, slot := range snapshot.ProxyConcurrencySlots {
		require.Equal(t, 2, slot.CurrentConcurrency)
	}

	blockedCtx, blockedCancel := context.WithCancel(context.Background())
	defer blockedCancel()
	_, acquired, _, err := resolver.PrepareAccountProxyPoolRequest(blockedCtx, account)
	require.NoError(t, err)
	require.False(t, acquired)

	cancels[0]()
	require.Eventually(t, func() bool {
		snapshot, err = resolver.AccountProxyPoolAssignmentSnapshot(context.Background(), account)
		if err != nil {
			return false
		}
		for _, slot := range snapshot.ProxyConcurrencySlots {
			if slot.CurrentConcurrency == 1 {
				return true
			}
		}
		return false
	}, time.Second, 5*time.Millisecond)

	retryCtx, retryCancel := context.WithCancel(context.Background())
	defer retryCancel()
	_, acquired, _, err = resolver.PrepareAccountProxyPoolRequest(retryCtx, account)
	require.NoError(t, err)
	require.True(t, acquired)
	for _, cancel := range cancels[1:] {
		cancel()
	}
}

func TestRequestFixedAndSessionRebalanced(t *testing.T) {
	resolver := newTestResolver(t, &memberRepo{members: testMembers(3)})
	account := testAccount(8, 3, 2, true)

	firstCtx, firstCancel := context.WithCancel(context.Background())
	defer firstCancel()
	resolver.RegisterAccountProxyPoolSession(firstCtx, "session-a")
	first, err := resolver.ResolveAccountProxy(firstCtx, account, "https://example.com")
	require.NoError(t, err)
	fixed, err := resolver.ResolveAccountProxy(firstCtx, account, "https://example.com/next")
	require.NoError(t, err)
	require.Equal(t, first.MemberID, fixed.MemberID)

	otherCtx, otherCancel := context.WithCancel(context.Background())
	defer otherCancel()
	_, acquired, _, err := resolver.PrepareAccountProxyPoolRequest(otherCtx, account)
	require.NoError(t, err)
	require.True(t, acquired)

	sessionCtx, sessionCancel := context.WithCancel(context.Background())
	defer sessionCancel()
	resolver.RegisterAccountProxyPoolSession(sessionCtx, "session-a")
	rebalanced, err := resolver.ResolveAccountProxy(sessionCtx, account, "https://example.com")
	require.NoError(t, err)
	require.NotEqual(t, *first.MemberID, *rebalanced.MemberID)
}

func TestExclusiveOwnersAndUnlimitedConcurrency(t *testing.T) {
	resolver := newTestResolver(t, &memberRepo{members: testMembers(2)})
	first := testAccount(11, 2, 0, false)
	second := testAccount(12, 2, 0, false)

	summary, err := resolver.EnsureAccountProxyPoolAssignment(context.Background(), first)
	require.NoError(t, err)
	require.Equal(t, 2, summary.AssignedCount)
	require.Equal(t, first.Concurrency, summary.EffectiveConcurrency)

	summary, err = resolver.EnsureAccountProxyPoolAssignment(context.Background(), second)
	require.NoError(t, err)
	require.Equal(t, 0, summary.AssignedCount)
	require.Equal(t, "exhausted", summary.Status)
}

func TestAccountProxyPoolConfigNormalizationAndCapacity(t *testing.T) {
	extra, cfg, err := service.NormalizeAccountProxyPoolConfigExtra(
		map[string]any{"keep": "value"},
		&service.AccountProxyPoolConfig{Count: 3, Concurrency: 2},
	)
	require.NoError(t, err)
	require.Equal(t, &service.AccountProxyPoolConfig{Count: 3, Concurrency: 2}, cfg)
	require.Equal(t, "value", extra["keep"])
	parsed, configured := service.AccountProxyPoolConfigFromExtra(extra)
	require.True(t, configured)
	require.Equal(t, service.AccountProxyPoolConfig{Count: 3, Concurrency: 2}, parsed)
	require.Equal(t, 6, service.EffectiveAccountProxyPoolConcurrency(10, 3, 2))
	require.Equal(t, 4, service.EffectiveAccountProxyPoolConcurrency(4, 3, 2))
	require.Equal(t, 10, service.EffectiveAccountProxyPoolConcurrency(10, 3, 0))

	extra, err = service.MergeAccountProxyPoolConfig(extra, &service.AccountProxyPoolConfig{Count: 0})
	require.NoError(t, err)
	_, configured = service.AccountProxyPoolConfigFromExtra(extra)
	require.False(t, configured)
}

func TestAccountProxyPoolConfigRejectsInvalidCombination(t *testing.T) {
	require.Error(t, service.ValidateAccountProxyPoolConfig(&service.AccountProxyPoolConfig{Count: 257, Concurrency: 1}))
	require.Error(t, service.ValidateAccountProxyPoolConfig(&service.AccountProxyPoolConfig{Count: 1, Concurrency: -1}))
	require.Error(t, service.ValidateAccountProxyPoolCombination(
		&service.AccountProxyPoolConfig{Count: 1, Concurrency: 1},
		&service.Proxy{ID: 9, Protocol: service.ProxyProtocolHTTP},
	))
	require.NoError(t, service.ValidateAccountProxyPoolCombination(
		&service.AccountProxyPoolConfig{Count: 1, Concurrency: 1},
		&service.Proxy{ID: 9, Protocol: service.ProxyProtocolPool},
	))
}

func proxyPoolInt(value int) *int { return &value }
