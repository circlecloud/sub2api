package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

type adminAccountProxyPoolRepo struct {
	AccountRepository
	accounts          map[int64]*Account
	nextID            int64
	getByIDsCalls     int
	getByIDsErr       error
	getByIDsErrAtCall int
	bulkUpdateCall    int
}

func cloneAdminAccountProxyPoolAccount(account *Account) *Account {
	if account == nil {
		return nil
	}
	cloned := *account
	cloned.Credentials = maps.Clone(account.Credentials)
	cloned.Extra = maps.Clone(account.Extra)
	if account.ProxyID != nil {
		proxyID := *account.ProxyID
		cloned.ProxyID = &proxyID
	}
	if account.ParentAccountID != nil {
		parentID := *account.ParentAccountID
		cloned.ParentAccountID = &parentID
	}
	if account.Proxy != nil {
		proxy := *account.Proxy
		cloned.Proxy = &proxy
	}
	return &cloned
}

func (r *adminAccountProxyPoolRepo) Create(_ context.Context, account *Account) error {
	if r.nextID == 0 {
		r.nextID = 100
	}
	r.nextID++
	account.ID = r.nextID
	r.accounts[account.ID] = cloneAdminAccountProxyPoolAccount(account)
	return nil
}

func (r *adminAccountProxyPoolRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	account := r.accounts[id]
	if account == nil {
		return nil, ErrAccountNotFound
	}
	return cloneAdminAccountProxyPoolAccount(account), nil
}

func (r *adminAccountProxyPoolRepo) GetByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	r.getByIDsCalls++
	if r.getByIDsErr != nil && (r.getByIDsErrAtCall == 0 || r.getByIDsCalls == r.getByIDsErrAtCall) {
		return nil, r.getByIDsErr
	}
	accounts := make([]*Account, 0, len(ids))
	for _, id := range ids {
		if account := r.accounts[id]; account != nil {
			accounts = append(accounts, cloneAdminAccountProxyPoolAccount(account))
		}
	}
	return accounts, nil
}

func (r *adminAccountProxyPoolRepo) Update(_ context.Context, account *Account) error {
	r.accounts[account.ID] = cloneAdminAccountProxyPoolAccount(account)
	return nil
}

func (r *adminAccountProxyPoolRepo) UpdateWithAccountBillingSettings(_ context.Context, account *Account, _ AccountBillingSettingsUpdate) error {
	return r.Update(context.Background(), account)
}

func (r *adminAccountProxyPoolRepo) BulkUpdate(_ context.Context, ids []int64, updates AccountBulkUpdate) (int64, error) {
	r.bulkUpdateCall++
	for _, id := range ids {
		account := r.accounts[id]
		if account == nil {
			continue
		}
		if updates.ProxyID != nil {
			if *updates.ProxyID == 0 {
				account.ProxyID = nil
				account.Proxy = nil
			} else {
				proxyID := *updates.ProxyID
				account.ProxyID = &proxyID
			}
		}
		if updates.Extra != nil {
			if account.Extra == nil {
				account.Extra = make(map[string]any)
			}
			for key, value := range updates.Extra {
				if value == nil {
					delete(account.Extra, key)
					continue
				}
				account.Extra[key] = value
			}
		}
	}
	return int64(len(ids)), nil
}

func (r *adminAccountProxyPoolRepo) BindGroups(context.Context, int64, []int64) error { return nil }

func (r *adminAccountProxyPoolRepo) ListShadowsByParent(_ context.Context, parentID int64) ([]*Account, error) {
	var shadows []*Account
	for _, account := range r.accounts {
		if account.ParentAccountID != nil && *account.ParentAccountID == parentID {
			shadows = append(shadows, cloneAdminAccountProxyPoolAccount(account))
		}
	}
	return shadows, nil
}

type adminAccountProxyPoolProxyRepo struct {
	ProxyRepository
	proxies map[int64]*Proxy
}

func (r *adminAccountProxyPoolProxyRepo) GetByID(_ context.Context, id int64) (*Proxy, error) {
	proxy := r.proxies[id]
	if proxy == nil {
		return nil, errors.New("proxy not found")
	}
	cloned := *proxy
	return &cloned, nil
}

type adminAccountProxyPoolMemberRepo struct {
	members   []ProxyPoolMember
	err       error
	listCalls int
}

type adminAccountProxyPoolCache struct {
	mu              sync.Mutex
	members         map[[2]int64][]int64
	owners          map[[2]int64]int64
	requests        map[string]ProxyPoolRequestState
	tried           map[string]map[int64]struct{}
	active          map[[3]int64]int
	pending         map[string]string
	acquireCalls    [][]int64
	getMembersCalls int
	setMembersCalls int
	claimCalls      int
	claimErr        error
	claimErrAtCall  int
	getMembersErr   error
	setErr          error
	deleteOwnerErr  error
	getTriedErr     error
}

func newAdminAccountProxyPoolCache() *adminAccountProxyPoolCache {
	return &adminAccountProxyPoolCache{
		members:  make(map[[2]int64][]int64),
		owners:   make(map[[2]int64]int64),
		requests: make(map[string]ProxyPoolRequestState),
		tried:    make(map[string]map[int64]struct{}),
		active:   make(map[[3]int64]int),
		pending:  make(map[string]string),
	}
}

func (c *adminAccountProxyPoolCache) GetAccountMembers(_ context.Context, poolID, accountID int64) ([]int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.getMembersCalls++
	if c.getMembersErr != nil {
		return nil, c.getMembersErr
	}
	return append([]int64(nil), c.members[[2]int64{poolID, accountID}]...), nil
}

func (c *adminAccountProxyPoolCache) ListAccountPools(_ context.Context, accountID int64) ([]int64, error) {
	pools := make([]int64, 0)
	for key := range c.members {
		if key[1] == accountID {
			pools = append(pools, key[0])
		}
	}
	return pools, nil
}

func (c *adminAccountProxyPoolCache) GetActiveMemberCounts(_ context.Context, _, _ int64, memberIDs []int64) (map[int64]int, error) {
	counts := make(map[int64]int, len(memberIDs))
	for _, memberID := range memberIDs {
		counts[memberID] = 0
	}
	return counts, nil
}

func (c *adminAccountProxyPoolCache) ListPoolAccounts(_ context.Context, poolID int64) ([]int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var accounts []int64
	for key := range c.members {
		if key[0] == poolID {
			accounts = append(accounts, key[1])
		}
	}
	return accounts, nil
}

func (c *adminAccountProxyPoolCache) ClaimMemberOwner(_ context.Context, poolID, memberID, accountID int64, _ time.Duration) (bool, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.claimCalls++
	if c.claimErr != nil && (c.claimErrAtCall == 0 || c.claimCalls == c.claimErrAtCall) {
		return false, false, c.claimErr
	}
	key := [2]int64{poolID, memberID}
	owner := c.owners[key]
	if owner != 0 && owner != accountID {
		return false, false, nil
	}
	c.owners[key] = accountID
	return true, owner == 0, nil
}

func (c *adminAccountProxyPoolCache) DeleteMemberOwner(_ context.Context, poolID, memberID, accountID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.deleteOwnerErr != nil {
		return c.deleteOwnerErr
	}
	key := [2]int64{poolID, memberID}
	if c.owners[key] == accountID {
		delete(c.owners, key)
	}
	return nil
}

func (c *adminAccountProxyPoolCache) SetAccountMembers(_ context.Context, poolID, accountID int64, memberIDs []int64, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setMembersCalls++
	if c.setErr != nil {
		return c.setErr
	}
	c.members[[2]int64{poolID, accountID}] = append([]int64(nil), memberIDs...)
	return nil
}

func (c *adminAccountProxyPoolCache) DeleteAccountMembers(_ context.Context, poolID, accountID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.members, [2]int64{poolID, accountID})
	return nil
}

func adminAccountProxyPoolRequestKey(poolID, accountID int64, requestID string) string {
	return fmt.Sprintf("%d:%d:%s", poolID, accountID, requestID)
}

func (c *adminAccountProxyPoolCache) AcquireMember(_ context.Context, poolID, accountID int64, requestID, leaseToken, sessionKey string, memberIDs, tried []int64, maxConcurrency int, _ time.Duration) (ProxyPoolAcquireResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acquireCalls = append(c.acquireCalls, append([]int64(nil), memberIDs...))
	key := adminAccountProxyPoolRequestKey(poolID, accountID, requestID)
	if existing, ok := c.requests[key]; ok {
		for _, id := range memberIDs {
			if id == existing.MemberID {
				return ProxyPoolAcquireResult{MemberID: id, LeaseToken: existing.LeaseToken}, nil
			}
		}
		if c.active[[3]int64{poolID, accountID, existing.MemberID}] > 0 {
			c.active[[3]int64{poolID, accountID, existing.MemberID}]--
		}
		if c.tried[key] == nil {
			c.tried[key] = make(map[int64]struct{})
		}
		c.tried[key][existing.MemberID] = struct{}{}
		delete(c.requests, key)
	}
	if c.tried[key] == nil {
		c.tried[key] = make(map[int64]struct{})
	}
	for _, id := range tried {
		c.tried[key][id] = struct{}{}
	}
	for _, id := range memberIDs {
		if _, skip := c.tried[key][id]; skip {
			continue
		}
		activeKey := [3]int64{poolID, accountID, id}
		if maxConcurrency > 0 && c.active[activeKey] >= maxConcurrency {
			continue
		}
		c.active[activeKey]++
		c.tried[key][id] = struct{}{}
		c.requests[key] = ProxyPoolRequestState{PoolID: poolID, AccountID: accountID, MemberID: id, SessionKey: sessionKey, LeaseToken: leaseToken}
		return ProxyPoolAcquireResult{MemberID: id, LeaseToken: leaseToken, Created: true}, nil
	}
	return ProxyPoolAcquireResult{}, nil
}

func (c *countingProxyPoolAssignmentCache) AcquireMember(ctx context.Context, poolID, accountID int64, requestID, leaseToken, sessionKey string, memberIDs, tried []int64, maxConcurrency int, ttl time.Duration) (ProxyPoolAcquireResult, error) {
	c.acquireCalls.Add(1)
	return c.adminAccountProxyPoolCache.AcquireMember(ctx, poolID, accountID, requestID, leaseToken, sessionKey, memberIDs, tried, maxConcurrency, ttl)
}

func (c *adminAccountProxyPoolCache) GetRequest(_ context.Context, poolID, accountID int64, requestID string) (*ProxyPoolRequestState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state, ok := c.requests[adminAccountProxyPoolRequestKey(poolID, accountID, requestID)]
	if !ok {
		return nil, nil
	}
	return &state, nil
}

func (c *adminAccountProxyPoolCache) GetTriedMembers(_ context.Context, poolID, accountID int64, requestID string) ([]int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.getTriedErr != nil {
		return nil, c.getTriedErr
	}
	var ids []int64
	for id := range c.tried[adminAccountProxyPoolRequestKey(poolID, accountID, requestID)] {
		ids = append(ids, id)
	}
	return ids, nil
}

func (c *adminAccountProxyPoolCache) FailMember(_ context.Context, poolID, accountID int64, requestID, leaseToken string, memberID int64, _ string, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := adminAccountProxyPoolRequestKey(poolID, accountID, requestID)
	state, ok := c.requests[key]
	if !ok || state.LeaseToken != leaseToken || state.MemberID != memberID {
		return false, nil
	}
	if c.active[[3]int64{poolID, accountID, memberID}] > 0 {
		c.active[[3]int64{poolID, accountID, memberID}]--
	}
	delete(c.requests, key)
	return true, nil
}

func (c *adminAccountProxyPoolCache) GetPendingSession(_ context.Context, requestID string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pending[requestID], nil
}

func (c *adminAccountProxyPoolCache) SetPendingSession(_ context.Context, requestID, sessionKey string, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending[requestID] = sessionKey
	return nil
}

func (c *adminAccountProxyPoolCache) ReleaseRequest(_ context.Context, poolID, accountID int64, requestID, leaseToken string, memberID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := adminAccountProxyPoolRequestKey(poolID, accountID, requestID)
	state, ok := c.requests[key]
	if !ok || state.LeaseToken != leaseToken || state.MemberID != memberID {
		return nil
	}
	if c.active[[3]int64{poolID, accountID, memberID}] > 0 {
		c.active[[3]int64{poolID, accountID, memberID}]--
	}
	delete(c.requests, key)
	delete(c.tried, key)
	return nil
}

func (*adminAccountProxyPoolCache) HeartbeatMember(context.Context, int64, int64, string, string, time.Duration) error {
	return nil
}

func (c *adminAccountProxyPoolCache) accountMembers(poolID, accountID int64) []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]int64(nil), c.members[[2]int64{poolID, accountID}]...)
}

func (c *adminAccountProxyPoolCache) getAccountMembersCallCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.getMembersCalls
}

func (c *adminAccountProxyPoolCache) setOwner(poolID, memberID, accountID int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.owners[[2]int64{poolID, memberID}] = accountID
}

func (c *adminAccountProxyPoolCache) owner(poolID, memberID int64) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.owners[[2]int64{poolID, memberID}]
}

func (c *adminAccountProxyPoolCache) activeCount(poolID, accountID, memberID int64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active[[3]int64{poolID, accountID, memberID}]
}

func (*adminAccountProxyPoolCache) ClearRuntime(context.Context, int64, int64) error { return nil }

type adminAccountProxyPoolGeoCache struct {
	mu                 sync.Mutex
	geos               map[int64]ProxyPoolMemberGeo
	err                error
	requestedPoolID    int64
	requestedMemberIDs []int64
}

func (c *adminAccountProxyPoolGeoCache) SetMemberGeo(_ context.Context, poolID, memberID int64, geo ProxyPoolMemberGeo, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.geos == nil {
		c.geos = make(map[int64]ProxyPoolMemberGeo)
	}
	geo.MemberID = memberID
	c.geos[memberID] = geo
	c.requestedPoolID = poolID
	return c.err
}

func (c *adminAccountProxyPoolGeoCache) GetMemberGeos(_ context.Context, poolID int64, memberIDs []int64) (map[int64]ProxyPoolMemberGeo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requestedPoolID = poolID
	c.requestedMemberIDs = append([]int64(nil), memberIDs...)
	geos := make(map[int64]ProxyPoolMemberGeo, len(c.geos))
	for memberID, geo := range c.geos {
		geos[memberID] = geo
	}
	return geos, c.err
}

type adminAccountProxyPoolGeoAssignmentCache struct {
	*adminAccountProxyPoolCache
	*adminAccountProxyPoolGeoCache
}

type contextAwareAdminAccountProxyPoolCache struct {
	*adminAccountProxyPoolCache
}

type invalidatingAdminAccountProxyPoolCache struct {
	*adminAccountProxyPoolCache
	onFirstClaim sync.Once
	invalidate   func(int64)
}

func (c *invalidatingAdminAccountProxyPoolCache) ClaimMemberOwner(ctx context.Context, poolID, memberID, accountID int64, ttl time.Duration) (bool, bool, error) {
	claimed, created, err := c.adminAccountProxyPoolCache.ClaimMemberOwner(ctx, poolID, memberID, accountID, ttl)
	if err == nil && claimed && c.invalidate != nil {
		c.onFirstClaim.Do(func() { c.invalidate(memberID) })
	}
	return claimed, created, err
}

func (c *contextAwareAdminAccountProxyPoolCache) GetRequest(ctx context.Context, poolID, accountID int64, requestID string) (*ProxyPoolRequestState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.adminAccountProxyPoolCache.GetRequest(ctx, poolID, accountID, requestID)
}

func (*adminAccountProxyPoolMemberRepo) ReplaceMembers(context.Context, int64, []ProxyPoolMember) error {
	return nil
}

func (r *adminAccountProxyPoolMemberRepo) ListAvailableMembers(context.Context, int64, time.Time) ([]ProxyPoolMember, error) {
	r.listCalls++
	if r.err != nil {
		return nil, r.err
	}
	return append([]ProxyPoolMember(nil), r.members...), nil
}

func (r *adminAccountProxyPoolMemberRepo) ListMembersByProxyID(context.Context, int64) ([]ProxyPoolMember, error) {
	if r.err != nil {
		return nil, r.err
	}
	return append([]ProxyPoolMember(nil), r.members...), nil
}

type adminAccountProxyPoolCandidateMemberRepo struct {
	*adminAccountProxyPoolMemberRepo
}

func (*adminAccountProxyPoolCandidateMemberRepo) ListPersistedReadyMembers(context.Context, ProxyPoolPersistedReadyQuery) ([]ProxyPoolMember, error) {
	return nil, nil
}

func (*adminAccountProxyPoolCandidateMemberRepo) ListCandidateProbeMembers(context.Context, ProxyPoolCandidateProbeQuery) ([]ProxyPoolMember, error) {
	return nil, nil
}

func (*adminAccountProxyPoolCandidateMemberRepo) RecordProxyPoolMemberProbeSuccess(context.Context, ProxyPoolMemberProbeSuccessInput) error {
	return nil
}

func (*adminAccountProxyPoolCandidateMemberRepo) RecordProxyPoolMemberProbeFailure(context.Context, ProxyPoolMemberProbeFailureInput) error {
	return nil
}

func newAdminAccountProxyPoolResolver(t *testing.T, memberRepo ProxyPoolMemberRepository) *ProxyResolver {
	t.Helper()
	return NewProxyResolverWithAssignmentCache(memberRepo, nil, newAdminAccountProxyPoolCache())
}

type adminAccountProxyPoolCandidateSource struct {
	ready       []ProxyPoolMember
	err         error
	errAtCall   int
	calls       int
	minimumOnly bool
	queries     []ProxyPoolAssignmentCandidateQuery
}

func (s *adminAccountProxyPoolCandidateSource) ReadyMembers(context.Context, *Proxy, time.Time) ([]ProxyPoolMember, error) {
	if s.err != nil {
		return nil, s.err
	}
	return append([]ProxyPoolMember(nil), s.ready...), nil
}

func (s *adminAccountProxyPoolCandidateSource) AssignmentReadyMembers(_ context.Context, _ *Proxy, _ time.Time, query ProxyPoolAssignmentCandidateQuery) ([]ProxyPoolMember, error) {
	s.calls++
	query.ExistingMemberIDs = append([]int64(nil), query.ExistingMemberIDs...)
	query.ExcludeMemberIDs = append([]int64(nil), query.ExcludeMemberIDs...)
	s.queries = append(s.queries, query)
	if s.err != nil && (s.errAtCall == 0 || s.calls == s.errAtCall) {
		return nil, s.err
	}
	excluded := make(map[int64]struct{}, len(query.ExcludeMemberIDs))
	for _, id := range query.ExcludeMemberIDs {
		excluded[id] = struct{}{}
	}
	byID := proxyPoolMembersByID(s.ready)
	limit := query.Limit
	if s.minimumOnly && query.Minimum > 0 && (limit <= 0 || query.Minimum < limit) {
		limit = query.Minimum
	}
	out := make([]ProxyPoolMember, 0, len(s.ready))
	selected := make(map[int64]struct{}, len(s.ready))
	appendMember := func(member ProxyPoolMember) bool {
		if _, skip := excluded[member.ID]; skip {
			return false
		}
		if _, exists := selected[member.ID]; exists {
			return false
		}
		out = append(out, member)
		selected[member.ID] = struct{}{}
		return limit > 0 && len(out) >= limit
	}
	for _, memberID := range query.ExistingMemberIDs {
		if member, ok := byID[memberID]; ok && appendMember(member) {
			return out, nil
		}
	}
	if query.ExistingOnly {
		if len(out) == 0 {
			return nil, ErrNoProxyPoolMembersAvailable
		}
		return out, nil
	}
	for _, member := range s.ready {
		if appendMember(member) {
			break
		}
	}
	if len(out) == 0 {
		return nil, ErrNoProxyPoolMembersAvailable
	}
	return out, nil
}

func (*adminAccountProxyPoolCandidateSource) ReportMemberFailure(int64, int64, time.Time) {}
func (*adminAccountProxyPoolCandidateSource) ReportMemberSuccess(int64, int64)            {}

func TestProxyPoolAssignmentMutationsUseAccountShardMutex(t *testing.T) {
	const poolID, accountID = int64(9), int64(42)

	for _, test := range []struct {
		name  string
		setup func(*adminAccountProxyPoolCache)
		run   func(*ProxyPoolAssignmentService, *adminAccountProxyPoolCache, *Account)
	}{
		{
			name: "ensure account members",
			run: func(assignment *ProxyPoolAssignmentService, _ *adminAccountProxyPoolCache, account *Account) {
				_, _, _ = assignment.EnsureAccountMembers(context.Background(), account)
			},
		},
		{
			name: "acquire request member",
			run: func(assignment *ProxyPoolAssignmentService, _ *adminAccountProxyPoolCache, account *Account) {
				ctx := context.WithValue(context.Background(), ctxkey.RequestID, "serialized-acquire")
				_, _, _, _, _ = assignment.AcquireRequestMember(ctx, account)
			},
		},
		{
			name: "mark request member failed",
			setup: func(cache *adminAccountProxyPoolCache) {
				_, _ = cache.AcquireMember(context.Background(), poolID, accountID, "serialized-failure", "lease", "", []int64{1}, nil, 1, time.Minute)
			},
			run: func(assignment *ProxyPoolAssignmentService, _ *adminAccountProxyPoolCache, account *Account) {
				assignment.MarkRequestMemberFailedByID(context.Background(), "serialized-failure", "lease", account, 1)
			},
		},
		{
			name: "clear account pool",
			setup: func(cache *adminAccountProxyPoolCache) {
				cache.members[[2]int64{poolID, accountID}] = []int64{1}
			},
			run: func(assignment *ProxyPoolAssignmentService, _ *adminAccountProxyPoolCache, _ *Account) {
				assignment.clearAccountPool(context.Background(), poolID, accountID)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			cache := newAdminAccountProxyPoolCache()
			if test.setup != nil {
				test.setup(cache)
			}
			assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(poolID, 1)}, cache)
			account := adminAccountProxyPoolAccount(accountID, poolID, 1)
			unlock := proxyPoolAssignmentLock(poolID, accountID)
			started := make(chan struct{})
			done := make(chan struct{})
			go func() {
				close(started)
				test.run(assignment, cache, account)
				close(done)
			}()
			<-started
			select {
			case <-done:
				unlock()
				t.Fatal("assignment mutation bypassed its account shard mutex")
			case <-time.After(25 * time.Millisecond):
			}
			unlock()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("assignment mutation did not resume after shard mutex release")
			}
		})
	}
}

func TestProxyPoolAssignmentFailureWaitsForShardAndIgnoresCallerCancellation(t *testing.T) {
	const poolID, accountID, memberID = int64(9), int64(42), int64(1)
	baseCache := newAdminAccountProxyPoolCache()
	cache := &contextAwareAdminAccountProxyPoolCache{adminAccountProxyPoolCache: baseCache}
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(poolID, 1)}, cache)
	account := adminAccountProxyPoolAccount(accountID, poolID, 1)
	lease, err := baseCache.AcquireMember(context.Background(), poolID, accountID, "contended-failure", "lease", "session", []int64{memberID}, nil, 1, time.Minute)
	require.NoError(t, err)

	unlock := proxyPoolAssignmentLock(poolID, accountID)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		assignment.MarkRequestMemberFailedByID(ctx, "contended-failure", lease.LeaseToken, account, memberID)
		close(done)
	}()
	select {
	case <-done:
		unlock()
		t.Fatal("failure marking must wait for the contended account shard")
	case <-time.After(25 * time.Millisecond):
	}
	unlock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("failure marking did not complete after shard release")
	}

	state, err := baseCache.GetRequest(context.Background(), poolID, accountID, "contended-failure")
	require.NoError(t, err)
	require.Nil(t, state)
	require.Zero(t, baseCache.activeCount(poolID, accountID, memberID))
}

func TestProxyPoolAssignmentUsesReadyMembersOnlyInCandidateMode(t *testing.T) {
	t.Parallel()

	weak := adminAccountProxyPoolMembers(9, 1)[0]
	weak.ID = 1
	ready := weak
	ready.ID = 2
	ready.NormalizedURL = "socks5h://ready.example:1080"
	ready.RawURL = ready.NormalizedURL
	cache := newAdminAccountProxyPoolCache()
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: []ProxyPoolMember{weak}}, cache).
		WithCandidateSource(&adminAccountProxyPoolCandidateSource{ready: []ProxyPoolMember{ready}})
	account := adminAccountProxyPoolAccount(42, 9, 1)
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true

	members, _, err := assignment.EnsureAccountMembers(context.Background(), account)
	require.NoError(t, err)
	require.Len(t, members, 1)
	require.Equal(t, int64(2), members[0].ID)
}

func TestProxyPoolAssignmentCandidateInitialReadyFillsEightInOneEnsure(t *testing.T) {
	now := time.Now().UTC()
	members := proxyPoolCandidateTestMembers(9, 8)
	latency := 5
	checkedAt := now.Add(-time.Minute)
	members[0].LatencyMs = &latency
	members[0].LastCheckedAt = &checkedAt
	repo := &proxyPoolCandidateRepoStub{persistedReady: members[:1], probeMembers: members[1:]}
	prober := &proxyPoolCandidateProberStub{}
	candidates := NewProxyPoolCandidateService(repo, prober)
	cache := newAdminAccountProxyPoolCache()
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache).WithCandidateSource(candidates)
	assignment.now = func() time.Time { return now }
	account := adminAccountProxyPoolAccount(42, 9, 8)
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true
	account.Proxy.PoolCandidateSize = 1
	account.Proxy.PoolCandidateRefillBelow = 1
	account.Proxy.PoolCandidateEntryTTLSeconds = 300
	account.Proxy.PoolCandidateProbeConcurrency = 3
	account.Proxy.PoolCandidateScanBatchSize = 1

	assigned, summary, err := assignment.EnsureAccountMembers(context.Background(), account)

	require.NoError(t, err)
	require.Len(t, assigned, 8)
	require.Equal(t, "ready", summary.Status)
	require.Equal(t, 7, prober.CallCount())
	require.Equal(t, 1, cache.setMembersCalls, "one Ensure must persist the final assignment once")
	queries := repo.ProbeQueries()
	require.Len(t, queries, 1)
	require.Equal(t, 7, queries[0].Limit)
}

func TestProxyPoolAssignmentCandidateExpandOneToEightKeepsOldBinding(t *testing.T) {
	now := time.Now().UTC()
	members := proxyPoolCandidateTestMembers(9, 8)
	latency := 5
	checkedAt := now.Add(-time.Minute)
	members[0].LatencyMs = &latency
	members[0].LastCheckedAt = &checkedAt
	repo := &proxyPoolCandidateRepoStub{persistedReady: members[:1], probeMembers: members[1:]}
	prober := &proxyPoolCandidateProberStub{}
	candidates := NewProxyPoolCandidateService(repo, prober)
	cache := newAdminAccountProxyPoolCache()
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache).WithCandidateSource(candidates)
	assignment.now = func() time.Time { return now }
	account := adminAccountProxyPoolAccount(42, 9, 1)
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true
	account.Proxy.PoolCandidateSize = 1
	account.Proxy.PoolCandidateRefillBelow = 1
	account.Proxy.PoolCandidateEntryTTLSeconds = 300
	account.Proxy.PoolCandidateProbeConcurrency = 3

	initial, _, err := assignment.EnsureAccountMembers(context.Background(), account)
	require.NoError(t, err)
	require.Len(t, initial, 1)
	oldID := initial[0].ID
	account.Extra[AccountProxyPoolConfigExtraKey] = map[string]any{"count": 8, "concurrency": 1}
	account.Concurrency = 8

	expanded, summary, err := assignment.EnsureAccountMembers(context.Background(), account)

	require.NoError(t, err)
	require.Len(t, expanded, 8)
	require.Equal(t, "ready", summary.Status)
	require.Contains(t, cache.accountMembers(9, 42), oldID)
	require.Equal(t, 7, prober.CallCount())
}

func TestProxyPoolAssignmentCandidateReadsBoundMemberOutsideWindowAndRechecksExpired(t *testing.T) {
	now := time.Now().UTC()
	for _, test := range []struct {
		name          string
		checkedAt     time.Time
		wantProbeCall int
	}{
		{name: "fresh outside ordinary window", checkedAt: now.Add(-time.Minute)},
		{name: "expired binding is rechecked", checkedAt: now.Add(-10 * time.Minute), wantProbeCall: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			members := proxyPoolCandidateTestMembers(9, proxyPoolAssignmentMaxScanBatchSize+1)
			for i := range members {
				members[i].ID = int64(i + 1)
				latency := 5
				checkedAt := now.Add(-time.Minute)
				members[i].LatencyMs = &latency
				members[i].LastCheckedAt = &checkedAt
			}
			bound := &members[len(members)-1]
			bound.LastCheckedAt = &test.checkedAt
			repo := &proxyPoolCandidateRepoStub{persistedReady: members, probeMembers: []ProxyPoolMember{*bound}}
			prober := &proxyPoolCandidateProberStub{}
			candidates := NewProxyPoolCandidateService(repo, prober)
			cache := newAdminAccountProxyPoolCache()
			cache.members[[2]int64{9, 42}] = []int64{bound.ID}
			assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache).WithCandidateSource(candidates)
			assignment.now = func() time.Time { return now }
			account := adminAccountProxyPoolAccount(42, 9, 1)
			account.Proxy.PoolCandidateEnabled = true
			account.Proxy.PoolCandidateEnabledSet = true
			account.Proxy.PoolCandidateSize = 1
			account.Proxy.PoolCandidateRefillBelow = 1
			account.Proxy.PoolCandidateEntryTTLSeconds = 300

			assigned, _, err := assignment.EnsureAccountMembers(context.Background(), account)

			require.NoError(t, err)
			require.Len(t, assigned, 1)
			require.Equal(t, bound.ID, assigned[0].ID)
			require.Equal(t, []int64{bound.ID}, cache.accountMembers(9, 42))
			require.Equal(t, test.wantProbeCall, prober.CallCount())
			queries := repo.PersistedQueries()
			require.NotEmpty(t, queries)
			require.Equal(t, []int64{bound.ID}, queries[0].MemberIDs, "bound IDs must use an exact repository read")
		})
	}
}

func TestProxyPoolAssignmentCandidateFailedExpiredBindingIsReplaced(t *testing.T) {
	now := time.Now().UTC()
	members := proxyPoolCandidateTestMembers(9, 2)
	latency := 5
	expiredCheckedAt := now.Add(-10 * time.Minute)
	members[0].LatencyMs = &latency
	members[0].LastCheckedAt = &expiredCheckedAt
	repo := &proxyPoolCandidateRepoStub{probeMembers: members}
	prober := &proxyPoolCandidateProberStub{errorsByMember: map[int64]error{1: errors.New("old binding unreachable")}}
	candidates := NewProxyPoolCandidateService(repo, prober)
	cache := newAdminAccountProxyPoolCache()
	cache.members[[2]int64{9, 42}] = []int64{1}
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache).WithCandidateSource(candidates)
	assignment.now = func() time.Time { return now }
	account := adminAccountProxyPoolAccount(42, 9, 1)
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true
	account.Proxy.PoolCandidateSize = 1
	account.Proxy.PoolCandidateRefillBelow = 1
	account.Proxy.PoolCandidateEntryTTLSeconds = 300

	assigned, _, err := assignment.EnsureAccountMembers(context.Background(), account)

	require.NoError(t, err)
	require.Len(t, assigned, 1)
	require.Equal(t, int64(2), assigned[0].ID)
	require.Equal(t, []int64{2}, cache.accountMembers(9, 42))
	require.Equal(t, 1, prober.CallCountForMember(1))
	require.Equal(t, 1, prober.CallCountForMember(2))
}

func TestProxyPoolAssignmentCandidateInvalidatedAfterReadIsReplacedBeforeBinding(t *testing.T) {
	now := time.Now().UTC()
	members := proxyPoolCandidateTestMembers(9, 2)
	latency := 5
	checkedAt := now.Add(-time.Minute)
	for i := range members {
		members[i].LatencyMs = &latency
		members[i].LastCheckedAt = &checkedAt
	}
	repo := &proxyPoolCandidateRepoStub{persistedReady: members, probeMembers: members}
	prober := &proxyPoolCandidateProberStub{}
	candidates := NewProxyPoolCandidateService(repo, prober)
	baseCache := newAdminAccountProxyPoolCache()
	var invalidatedID int64
	cache := &invalidatingAdminAccountProxyPoolCache{
		adminAccountProxyPoolCache: baseCache,
		invalidate: func(memberID int64) {
			invalidatedID = memberID
			candidates.RemoveMember(9, memberID)
		},
	}
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache).WithCandidateSource(candidates)
	assignment.now = func() time.Time { return now }
	account := adminAccountProxyPoolAccount(42, 9, 1)
	account.Proxy.PoolAllowSharedAccounts = false
	account.Proxy.PoolAllowSharedAccountsSet = true
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true
	account.Proxy.PoolCandidateSize = 2
	account.Proxy.PoolCandidateRefillBelow = 1
	account.Proxy.PoolCandidateEntryTTLSeconds = 300

	assigned, summary, err := assignment.EnsureAccountMembers(context.Background(), account)

	require.NoError(t, err)
	require.Len(t, assigned, 1)
	require.NotZero(t, invalidatedID)
	require.NotEqual(t, invalidatedID, assigned[0].ID)
	require.Equal(t, []int64{assigned[0].ID}, baseCache.accountMembers(9, 42))
	require.Zero(t, baseCache.owner(9, invalidatedID), "invalidated candidate owner must be released")
	require.Equal(t, int64(42), baseCache.owner(9, assigned[0].ID))
	require.Equal(t, "ready", summary.Status)
	require.Zero(t, prober.CallCount(), "replacement must remain precisely health-checked, not returned unprobed")
}

func TestProxyPoolAssignmentCandidateTimeoutPersistsPartialSelection(t *testing.T) {
	now := time.Now().UTC()
	members := proxyPoolCandidateTestMembers(9, 4)
	latency := 5
	checkedAt := now.Add(-time.Minute)
	members[0].LatencyMs = &latency
	members[0].LastCheckedAt = &checkedAt
	never := make(chan struct{})
	repo := &proxyPoolCandidateRepoStub{persistedReady: members[:1], probeMembers: members[1:]}
	prober := &proxyPoolCandidateProberStub{
		errorsByMember: map[int64]error{2: errors.New("probe failed")},
		blocksByMember: map[int64]<-chan struct{}{3: never},
	}
	candidates := NewProxyPoolCandidateService(repo, prober)
	candidates.RemoveMember(9, 4)
	cache := newAdminAccountProxyPoolCache()
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache).WithCandidateSource(candidates)
	assignment.now = func() time.Time { return now }
	account := adminAccountProxyPoolAccount(42, 9, 4)
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true
	account.Proxy.PoolCandidateSize = 1
	account.Proxy.PoolCandidateRefillBelow = 1
	account.Proxy.PoolCandidateEntryTTLSeconds = 300
	account.Proxy.PoolCandidateProbeConcurrency = 2
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	assigned, summary, err := assignment.EnsureAccountMembers(ctx, account)

	require.NoError(t, err)
	require.Len(t, assigned, 1)
	require.Equal(t, int64(1), assigned[0].ID)
	require.Equal(t, "degraded", summary.Status)
	require.Equal(t, []int64{1}, cache.accountMembers(9, 42))
	require.Equal(t, 1, cache.setMembersCalls)
}

func TestProxyPoolAssignmentOwnerConflictScansForwardAndKeepsCount(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 4)
	cache := newAdminAccountProxyPoolCache()
	cache.setOwner(9, 1, 1001)
	cache.setOwner(9, 2, 1002)
	candidates := &adminAccountProxyPoolCandidateSource{ready: members, minimumOnly: true}
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache).WithCandidateSource(candidates)
	account := adminAccountProxyPoolAccount(42, 9, 2)
	account.Proxy.PoolAllowSharedAccounts = false
	account.Proxy.PoolAllowSharedAccountsSet = true
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true

	assigned, summary, err := assignment.EnsureAccountMembers(context.Background(), account)
	require.NoError(t, err)
	require.Len(t, assigned, 2)
	require.ElementsMatch(t, []int64{3, 4}, []int64{assigned[0].ID, assigned[1].ID})
	require.Equal(t, "ready", summary.Status)
	require.Len(t, cache.accountMembers(9, 42), 2)
	require.Equal(t, 3, candidates.calls, "owner conflicts require one refill plus the final exact recheck")
	require.ElementsMatch(t, []int64{1, 2}, candidates.queries[1].ExcludeMemberIDs)
	require.True(t, candidates.queries[2].ExistingOnly)
}

func TestProxyPoolAssignmentRollsBackCreatedOwnerOnBindingWriteFailure(t *testing.T) {
	writeErr := errors.New("binding write failed")
	cache := newAdminAccountProxyPoolCache()
	cache.setErr = writeErr
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(9, 1)}, cache)
	account := adminAccountProxyPoolAccount(42, 9, 1)
	account.Proxy.PoolAllowSharedAccounts = false
	account.Proxy.PoolAllowSharedAccountsSet = true

	assigned, _, err := assignment.EnsureAccountMembers(context.Background(), account)
	require.ErrorIs(t, err, writeErr)
	require.Empty(t, assigned)
	require.Zero(t, cache.owner(9, 1))
}

func TestProxyPoolAssignmentRollsBackCreatedOwnerOnLaterClaimFailure(t *testing.T) {
	claimErr := errors.New("second owner claim failed")
	cache := newAdminAccountProxyPoolCache()
	cache.claimErr = claimErr
	cache.claimErrAtCall = 2
	members := adminAccountProxyPoolMembers(9, 2)
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache)
	account := adminAccountProxyPoolAccount(42, 9, 2)
	account.Proxy.PoolAllowSharedAccounts = false
	account.Proxy.PoolAllowSharedAccountsSet = true

	assigned, _, err := assignment.EnsureAccountMembers(context.Background(), account)

	require.ErrorIs(t, err, claimErr)
	require.Empty(t, assigned)
	require.Zero(t, cache.owner(9, members[0].ID))
	require.Zero(t, cache.owner(9, members[1].ID))
	require.Empty(t, cache.accountMembers(9, 42))
}

func TestProxyPoolAssignmentRollsBackCreatedOwnerOnLaterCandidateError(t *testing.T) {
	candidateErr := errors.New("later candidate read failed")
	members := adminAccountProxyPoolMembers(9, 1)
	cache := newAdminAccountProxyPoolCache()
	candidates := &adminAccountProxyPoolCandidateSource{ready: members, err: candidateErr, errAtCall: 2, minimumOnly: true}
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache).WithCandidateSource(candidates)
	account := adminAccountProxyPoolAccount(42, 9, 2)
	account.Proxy.PoolAllowSharedAccounts = false
	account.Proxy.PoolAllowSharedAccountsSet = true
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true

	assigned, _, err := assignment.EnsureAccountMembers(context.Background(), account)

	require.ErrorIs(t, err, candidateErr)
	require.Empty(t, assigned)
	require.Equal(t, 2, candidates.calls)
	require.Zero(t, cache.owner(9, members[0].ID))
	require.Empty(t, cache.accountMembers(9, 42))
}

func TestProxyPoolAssignmentOldOwnerCleanupErrorKeepsCommittedNewOwner(t *testing.T) {
	cleanupErr := errors.New("old owner cleanup failed")
	members := adminAccountProxyPoolMembers(9, 2)
	cache := newAdminAccountProxyPoolCache()
	cache.members[[2]int64{9, 42}] = []int64{members[0].ID}
	cache.setOwner(9, members[0].ID, 42)
	cache.deleteOwnerErr = cleanupErr
	candidates := &adminAccountProxyPoolCandidateSource{ready: []ProxyPoolMember{members[1]}}
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache).WithCandidateSource(candidates)
	account := adminAccountProxyPoolAccount(42, 9, 1)
	account.Proxy.PoolAllowSharedAccounts = false
	account.Proxy.PoolAllowSharedAccountsSet = true
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true

	assigned, summary, err := assignment.EnsureAccountMembers(context.Background(), account)

	require.ErrorIs(t, err, cleanupErr)
	require.Equal(t, []int64{members[1].ID}, cache.accountMembers(9, 42))
	require.Equal(t, int64(42), cache.owner(9, members[1].ID), "committed new owner must not be rolled back")
	require.Equal(t, []int64{members[1].ID}, []int64{assigned[0].ID})
	require.Equal(t, "ready", summary.Status)
}

func TestProxyPoolAssignmentReusesLeaseAndDoesNotExpandWhenConcurrencyFull(t *testing.T) {
	cache := newAdminAccountProxyPoolCache()
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(9, 2)}, cache)
	account := adminAccountProxyPoolAccount(42, 9, 1)
	firstCtx := context.WithValue(context.Background(), ctxkey.RequestID, "request-one")
	first, firstLease, _, handled, err := assignment.AcquireRequestMember(firstCtx, account)
	require.NoError(t, err)
	require.True(t, handled)
	require.NotNil(t, first)

	reused, reusedLease, _, _, err := assignment.AcquireRequestMember(firstCtx, account)
	require.NoError(t, err)
	require.Equal(t, first.ID, reused.ID)
	require.Equal(t, firstLease, reusedLease)
	require.Equal(t, 1, cache.activeCount(9, 42, first.ID))

	secondCtx := context.WithValue(context.Background(), ctxkey.RequestID, "request-two")
	second, _, _, handled, err := assignment.AcquireRequestMember(secondCtx, account)
	require.True(t, handled)
	require.Nil(t, second)
	require.ErrorIs(t, err, ErrProxyPoolAssignedMembersExhausted)
	require.Equal(t, []int64{first.ID}, cache.accountMembers(9, 42))
}

func TestProxyPoolAssignmentPrefersHotAssignedMemberWithoutSession(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 2)
	members[0].NormalizedURL = "http://cold.example:8080"
	members[1].NormalizedURL = "http://hot.example:8080"
	cache := newAdminAccountProxyPoolCache()
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache)
	account := adminAccountProxyPoolAccount(42, 9, 2)
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "hot-request")
	ctx = withProxyPoolPreferredURLs(ctx, []string{members[1].NormalizedURL})

	member, _, _, handled, err := assignment.AcquireRequestMember(ctx, account)

	require.NoError(t, err)
	require.True(t, handled)
	require.NotNil(t, member)
	require.Equal(t, members[1].ID, member.ID)
	require.Equal(t, [][]int64{{members[1].ID}}, cache.acquireCalls)
}

func TestProxyPoolAssignmentFallsBackWhenHotAssignedMemberIsFull(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 2)
	members[0].NormalizedURL = "http://fallback.example:8080"
	members[1].NormalizedURL = "http://hot-full.example:8080"
	cache := newAdminAccountProxyPoolCache()
	cache.active[[3]int64{9, 42, members[1].ID}] = 1
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache)
	account := adminAccountProxyPoolAccount(42, 9, 2)
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "hot-full-request")
	ctx = withProxyPoolPreferredURLs(ctx, []string{members[1].NormalizedURL})

	member, _, _, handled, err := assignment.AcquireRequestMember(ctx, account)

	require.NoError(t, err)
	require.True(t, handled)
	require.NotNil(t, member)
	require.Equal(t, members[0].ID, member.ID)
	require.Equal(t, [][]int64{{members[1].ID}, {members[0].ID, members[1].ID}}, cache.acquireCalls)
}

func TestProxyPoolAssignmentFallsBackAfterHotAssignedMemberFailure(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 2)
	members[0].NormalizedURL = "http://fallback-after-failure.example:8080"
	members[1].NormalizedURL = "http://hot-failed.example:8080"
	cache := newAdminAccountProxyPoolCache()
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache)
	account := adminAccountProxyPoolAccount(42, 9, 2)
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "hot-failed-request")
	ctx = withProxyPoolPreferredURLs(ctx, []string{members[1].NormalizedURL})

	hot, hotLease, _, handled, err := assignment.AcquireRequestMember(ctx, account)
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, members[1].ID, hot.ID)
	assignment.MarkRequestMemberFailedByID(ctx, "hot-failed-request", hotLease, account, hot.ID)

	fallback, _, _, handled, err := assignment.AcquireRequestMember(ctx, account)

	require.NoError(t, err)
	require.True(t, handled)
	require.NotNil(t, fallback)
	require.Equal(t, members[0].ID, fallback.ID)
}

func TestProxyPoolAssignmentExistingLeaseIgnoresChangedHotHint(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 2)
	members[0].NormalizedURL = "http://new-hot.example:8080"
	members[1].NormalizedURL = "http://leased.example:8080"
	cache := newAdminAccountProxyPoolCache()
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache)
	account := adminAccountProxyPoolAccount(42, 9, 2)
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "lease-hot-request")
	ctx = withProxyPoolPreferredURLs(ctx, []string{members[1].NormalizedURL})

	leased, leaseToken, _, handled, err := assignment.AcquireRequestMember(ctx, account)
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, members[1].ID, leased.ID)
	ctx = withProxyPoolPreferredURLs(ctx, []string{members[0].NormalizedURL})

	reused, reusedLease, _, handled, err := assignment.AcquireRequestMember(ctx, account)

	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, leased.ID, reused.ID)
	require.Equal(t, leaseToken, reusedLease)
}

func TestProxyPoolAssignmentExplicitSessionIgnoresHotHint(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 2)
	members[0].NormalizedURL = "http://session-first.example:8080"
	members[1].NormalizedURL = "http://hot-session.example:8080"
	cache := newAdminAccountProxyPoolCache()
	cache.pending["session-request"] = "explicit-session"
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache)
	account := adminAccountProxyPoolAccount(42, 9, 2)
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "session-request")
	ctx = withProxyPoolPreferredURLs(ctx, []string{members[1].NormalizedURL})

	member, _, _, handled, err := assignment.AcquireRequestMember(ctx, account)

	require.NoError(t, err)
	require.True(t, handled)
	require.NotNil(t, member)
	require.Equal(t, members[0].ID, member.ID)
	require.Equal(t, [][]int64{{members[0].ID, members[1].ID}}, cache.acquireCalls)
}

func TestProxyPoolAssignmentWithoutHotHintUsesSingleFullAcquire(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 2)
	cache := newAdminAccountProxyPoolCache()
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache)
	account := adminAccountProxyPoolAccount(42, 9, 2)
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "no-hot-request")

	member, _, _, handled, err := assignment.AcquireRequestMember(ctx, account)

	require.NoError(t, err)
	require.True(t, handled)
	require.NotNil(t, member)
	require.Equal(t, [][]int64{{members[0].ID, members[1].ID}}, cache.acquireCalls)
}

func TestProxyPoolAssignmentTriedReadErrorStopsSelection(t *testing.T) {
	cache := newAdminAccountProxyPoolCache()
	cache.getTriedErr = errors.New("tried read failed")
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(9, 2)}, cache)
	account := adminAccountProxyPoolAccount(42, 9, 1)
	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "request")

	member, _, _, handled, err := assignment.AcquireRequestMember(ctx, account)
	require.True(t, handled)
	require.Nil(t, member)
	require.ErrorContains(t, err, "tried read failed")
}

func TestProxyPoolAssignmentCandidateEmptyDoesNotUseLegacyMembers(t *testing.T) {
	t.Parallel()

	for name, candidate := range map[string]*adminAccountProxyPoolCandidateSource{
		"empty result":     {ready: nil},
		"no members error": {err: ErrNoProxyPoolMembersAvailable},
	} {
		t.Run(name, func(t *testing.T) {
			repo := &adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(9, 1)}
			assignment := NewProxyPoolAssignmentService(repo, newAdminAccountProxyPoolCache()).
				WithCandidateSource(candidate)
			account := adminAccountProxyPoolAccount(42, 9, 1)
			account.Proxy.PoolCandidateEnabled = true
			account.Proxy.PoolCandidateEnabledSet = true

			members, summary, err := assignment.EnsureAccountMembers(context.Background(), account)
			require.NoError(t, err)
			require.Empty(t, members)
			require.Equal(t, 1, summary.DesiredCount)
			require.Zero(t, summary.AssignedCount)
			require.Zero(t, summary.AvailableCount)
			require.Equal(t, "exhausted", summary.Status)
			require.Zero(t, repo.listCalls)

			_, _, _, acquired, acquireErr := assignment.AcquireRequestMember(context.Background(), account)
			require.True(t, acquired)
			require.ErrorIs(t, acquireErr, ErrProxyPoolAssignedMembersExhausted)
		})
	}
}

func TestProxyPoolAssignmentCandidateDisabledUsesLegacyMembers(t *testing.T) {
	t.Parallel()

	repo := &adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(9, 1)}
	assignment := NewProxyPoolAssignmentService(repo, newAdminAccountProxyPoolCache()).
		WithCandidateSource(&adminAccountProxyPoolCandidateSource{ready: nil})
	account := adminAccountProxyPoolAccount(42, 9, 1)
	account.Proxy.PoolCandidateEnabled = false
	account.Proxy.PoolCandidateEnabledSet = true

	members, summary, err := assignment.EnsureAccountMembers(context.Background(), account)
	require.NoError(t, err)
	require.Len(t, members, 1)
	require.Equal(t, 1, summary.AssignedCount)
	require.Equal(t, "ready", summary.Status)
	require.Equal(t, 1, repo.listCalls)
}

func TestProxyPoolAssignmentCandidateEnabledWithoutSourceReturnsError(t *testing.T) {
	t.Parallel()

	repo := &adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(9, 1)}
	cache := newAdminAccountProxyPoolCache()
	assignment := NewProxyPoolAssignmentService(repo, cache)
	account := adminAccountProxyPoolAccount(42, 9, 1)
	account.Proxy.PoolCandidateEnabled = true
	account.Proxy.PoolCandidateEnabledSet = true

	members, summary, err := assignment.EnsureAccountMembers(context.Background(), account)
	require.ErrorIs(t, err, ErrProxyPoolCandidateDisabled)
	require.Empty(t, members)
	require.Zero(t, summary.AssignedCount)
	require.Zero(t, repo.listCalls)
	require.Empty(t, cache.accountMembers(9, 42))
}

func TestProxyPoolAssignmentSnapshotSingleMemberPreservesOptionalLatency(t *testing.T) {
	for _, test := range []struct {
		name           string
		latency        *int
		wantJSONField  bool
		wantJSONNumber string
	}{
		{name: "nil latency", latency: nil},
		{name: "zero latency", latency: adminAccountProxyPoolInt(0), wantJSONField: true, wantJSONNumber: `"latency_ms":0`},
	} {
		t.Run(test.name, func(t *testing.T) {
			members := adminAccountProxyPoolMembers(9, 1)
			members[0].LatencyMs = test.latency
			cache := newAdminAccountProxyPoolCache()
			cache.members[[2]int64{9, 42}] = []int64{members[0].ID}
			assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache)

			snapshot, err := assignment.Snapshot(context.Background(), adminAccountProxyPoolAccount(42, 9, 1))

			require.NoError(t, err)
			require.Len(t, snapshot.ProxyConcurrencySlots, 1)
			require.Equal(t, test.latency, snapshot.ProxyConcurrencySlots[0].LatencyMs)
			payload, err := json.Marshal(snapshot.ProxyConcurrencySlots[0])
			require.NoError(t, err)
			if test.wantJSONField {
				require.Contains(t, string(payload), test.wantJSONNumber)
			} else {
				require.NotContains(t, string(payload), `"latency_ms"`)
			}
		})
	}
}

func TestProxyPoolAssignmentSnapshotMergesCachedGeoByNonEmptyField(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 2)
	members[0].Country = "member-country-1"
	members[0].Region = "member-region-1"
	members[1].Country = "member-country-2"
	members[1].Region = "member-region-2"
	cache := newAdminAccountProxyPoolCache()
	cache.members[[2]int64{9, 42}] = []int64{members[0].ID, members[1].ID}
	geoCache := &adminAccountProxyPoolGeoCache{geos: map[int64]ProxyPoolMemberGeo{
		members[0].ID: {Country: "geo-country-1", Region: "  "},
		members[1].ID: {Country: "", Region: "geo-region-2"},
	}}
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache).WithMemberGeoCache(geoCache)

	snapshot, err := assignment.Snapshot(context.Background(), adminAccountProxyPoolAccount(42, 9, 2))

	require.NoError(t, err)
	require.Len(t, snapshot.ProxyConcurrencySlots, 2)
	require.Equal(t, "geo-country-1", snapshot.ProxyConcurrencySlots[0].Country)
	require.Equal(t, "member-region-1", snapshot.ProxyConcurrencySlots[0].Region)
	require.Equal(t, "member-country-2", snapshot.ProxyConcurrencySlots[1].Country)
	require.Equal(t, "geo-region-2", snapshot.ProxyConcurrencySlots[1].Region)
	require.Equal(t, int64(9), geoCache.requestedPoolID)
	require.Equal(t, []int64{members[0].ID, members[1].ID}, geoCache.requestedMemberIDs)
}

func TestProxyPoolAssignmentSnapshotIgnoresGeoCacheReadError(t *testing.T) {
	members := adminAccountProxyPoolMembers(9, 1)
	members[0].Country = "member-country"
	members[0].Region = "member-region"
	cache := newAdminAccountProxyPoolCache()
	cache.members[[2]int64{9, 42}] = []int64{members[0].ID}
	assignment := NewProxyPoolAssignmentService(&adminAccountProxyPoolMemberRepo{members: members}, cache).
		WithMemberGeoCache(&adminAccountProxyPoolGeoCache{err: errors.New("geo cache unavailable")})

	snapshot, err := assignment.Snapshot(context.Background(), adminAccountProxyPoolAccount(42, 9, 1))

	require.NoError(t, err)
	require.Len(t, snapshot.ProxyConcurrencySlots, 1)
	require.Equal(t, "member-country", snapshot.ProxyConcurrencySlots[0].Country)
	require.Equal(t, "member-region", snapshot.ProxyConcurrencySlots[0].Region)
}

func TestProxyResolverSynchronizesMemberGeoCacheInjection(t *testing.T) {
	initialGeoCache := &adminAccountProxyPoolGeoCache{}
	assignmentCache := &adminAccountProxyPoolGeoAssignmentCache{
		adminAccountProxyPoolCache:    newAdminAccountProxyPoolCache(),
		adminAccountProxyPoolGeoCache: initialGeoCache,
	}
	memberRepo := &adminAccountProxyPoolCandidateMemberRepo{
		adminAccountProxyPoolMemberRepo: &adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(9, 1)},
	}
	resolver := NewProxyResolverWithAssignmentCache(memberRepo, nil, assignmentCache)
	t.Cleanup(resolver.Stop)

	require.Same(t, assignmentCache, resolver.memberGeoCache)
	require.Same(t, assignmentCache, resolver.assignment.geoCache)
	require.NotNil(t, resolver.ownedCandidate)
	require.Same(t, assignmentCache, resolver.ownedCandidate.geoCache)

	replacementGeoCache := &adminAccountProxyPoolGeoCache{}
	require.Same(t, resolver, resolver.WithMemberGeoCache(replacementGeoCache))
	require.Same(t, replacementGeoCache, resolver.memberGeoCache)
	require.Same(t, replacementGeoCache, resolver.assignment.geoCache)
	require.Same(t, replacementGeoCache, resolver.ownedCandidate.geoCache)
}

func adminAccountProxyPoolMembers(proxyID int64, count int) []ProxyPoolMember {
	members := make([]ProxyPoolMember, 0, count)
	for i := 1; i <= count; i++ {
		members = append(members, ProxyPoolMember{
			ID:            int64(i),
			ProxyID:       proxyID,
			NormalizedURL: "http://proxy.example",
			Scheme:        ProxyProtocolHTTP,
			Status:        ProxyPoolMemberStatusActive,
			Enabled:       true,
			SortOrder:     i,
		})
	}
	return members
}

func adminAccountProxyPoolAccount(id, proxyID int64, count int) *Account {
	return &Account{
		ID:          id,
		Name:        "proxy-pool-account",
		Platform:    PlatformAnthropic,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "secret"},
		Extra: map[string]any{
			AccountProxyPoolConfigExtraKey: map[string]any{"count": count, "concurrency": 1},
		},
		ProxyID: &proxyID,
		Proxy: &Proxy{
			ID:                         proxyID,
			Protocol:                   ProxyProtocolPool,
			PoolCandidateEnabled:       false,
			PoolCandidateEnabledSet:    true,
			PoolAllowSharedAccounts:    true,
			PoolAllowSharedAccountsSet: true,
		},
		Concurrency: count,
		Status:      StatusActive,
		Schedulable: true,
	}
}

func requireAdminAccountProxyPoolSnapshotSlots(t *testing.T, resolver *ProxyResolver, account *Account, count int) {
	t.Helper()
	snapshot, err := resolver.AccountProxyPoolAssignmentSnapshot(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, count, snapshot.AssignedCount)
	require.Len(t, snapshot.ProxyConcurrencySlots, count)
}

func TestCreateAccountEnsuresProxyPoolAssignmentBeforeFirstSnapshot(t *testing.T) {
	const proxyID int64 = 9
	repo := &adminAccountProxyPoolRepo{accounts: make(map[int64]*Account)}
	proxyRepo := &adminAccountProxyPoolProxyRepo{proxies: map[int64]*Proxy{
		proxyID: {ID: proxyID, Protocol: ProxyProtocolPool, PoolCandidateEnabledSet: true, PoolAllowSharedAccounts: true, PoolAllowSharedAccountsSet: true},
	}}
	resolver := newAdminAccountProxyPoolResolver(t, &adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(proxyID, 3)})
	svc := &adminServiceImpl{accountRepo: repo, proxyRepo: proxyRepo, proxyResolver: resolver}

	created, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
		Name:                 "created",
		Platform:             PlatformAnthropic,
		Type:                 AccountTypeAPIKey,
		Credentials:          map[string]any{"api_key": "secret"},
		ProxyID:              adminAccountProxyPoolInt64(proxyID),
		ProxyPoolConfig:      &AccountProxyPoolConfig{Count: 3, Concurrency: 1},
		Concurrency:          3,
		SkipDefaultGroupBind: true,
	})
	require.NoError(t, err)
	require.NotNil(t, created.Proxy)
	require.Equal(t, proxyID, created.Proxy.ID)
	requireAdminAccountProxyPoolSnapshotSlots(t, resolver, created, 3)
}

func TestUpdateAccountClearsOldBindingAndEnsuresReloadedAssignment(t *testing.T) {
	const (
		accountID  int64 = 41
		oldProxyID int64 = 8
		newProxyID int64 = 9
	)
	repo := &adminAccountProxyPoolRepo{accounts: map[int64]*Account{
		accountID: adminAccountProxyPoolAccount(accountID, oldProxyID, 2),
	}}
	proxyRepo := &adminAccountProxyPoolProxyRepo{proxies: map[int64]*Proxy{
		oldProxyID: {ID: oldProxyID, Protocol: ProxyProtocolPool, PoolCandidateEnabledSet: true, PoolAllowSharedAccounts: true, PoolAllowSharedAccountsSet: true},
		newProxyID: {ID: newProxyID, Protocol: ProxyProtocolPool, PoolCandidateEnabledSet: true, PoolAllowSharedAccounts: true, PoolAllowSharedAccountsSet: true},
	}}
	memberRepo := &adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(newProxyID, 3)}
	resolver := newAdminAccountProxyPoolResolver(t, memberRepo)
	svc := &adminServiceImpl{accountRepo: repo, proxyRepo: proxyRepo, proxyResolver: resolver}

	memberRepo.members = adminAccountProxyPoolMembers(oldProxyID, 2)
	_, err := resolver.EnsureAccountProxyPoolAssignment(context.Background(), repo.accounts[accountID])
	require.NoError(t, err)
	memberRepo.members = adminAccountProxyPoolMembers(newProxyID, 3)

	updated, err := svc.UpdateAccount(context.Background(), accountID, &UpdateAccountInput{
		ProxyID:         adminAccountProxyPoolInt64(newProxyID),
		ProxyPoolConfig: &AccountProxyPoolConfig{Count: 3, Concurrency: 1},
	})
	require.NoError(t, err)
	require.Equal(t, newProxyID, updated.Proxy.ID)
	requireAdminAccountProxyPoolSnapshotSlots(t, resolver, updated, 3)

	oldAccount := adminAccountProxyPoolAccount(accountID, oldProxyID, 2)
	oldSnapshot, err := resolver.AccountProxyPoolAssignmentSnapshot(context.Background(), oldAccount)
	require.NoError(t, err)
	require.Zero(t, oldSnapshot.AssignedCount)
}

func TestUpdateAccountAssignmentIsSharedByShadowBinding(t *testing.T) {
	const (
		parentID int64 = 45
		shadowID int64 = 46
		proxyID  int64 = 9
	)
	parent := adminAccountProxyPoolAccount(parentID, proxyID, 1)
	shadow := adminAccountProxyPoolAccount(shadowID, proxyID, 1)
	shadow.ParentAccountID = adminAccountProxyPoolInt64(parentID)
	shadow.QuotaDimension = QuotaDimensionSpark
	repo := &adminAccountProxyPoolRepo{accounts: map[int64]*Account{parentID: parent, shadowID: shadow}}
	proxyRepo := &adminAccountProxyPoolProxyRepo{proxies: map[int64]*Proxy{proxyID: parent.Proxy}}
	resolver := newAdminAccountProxyPoolResolver(t, &adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(proxyID, 3)})
	svc := &adminServiceImpl{accountRepo: repo, proxyRepo: proxyRepo, proxyResolver: resolver}

	updated, err := svc.UpdateAccount(context.Background(), parentID, &UpdateAccountInput{
		ProxyPoolConfig: &AccountProxyPoolConfig{Count: 3, Concurrency: 1},
	})
	require.NoError(t, err)
	requireAdminAccountProxyPoolSnapshotSlots(t, resolver, updated, 3)

	updatedShadow, err := repo.GetByID(context.Background(), shadowID)
	require.NoError(t, err)
	require.Equal(t, parentID, updatedShadow.ProxyPoolBindingAccountID())
	requireAdminAccountProxyPoolSnapshotSlots(t, resolver, updatedShadow, 3)
}

func TestBulkUpdateAccountsReloadsFullAccountsAndEnsuresAssignments(t *testing.T) {
	const proxyID int64 = 9
	first := adminAccountProxyPoolAccount(51, proxyID, 1)
	second := adminAccountProxyPoolAccount(52, proxyID, 1)
	repo := &adminAccountProxyPoolRepo{accounts: map[int64]*Account{first.ID: first, second.ID: second}}
	proxyRepo := &adminAccountProxyPoolProxyRepo{proxies: map[int64]*Proxy{proxyID: first.Proxy}}
	resolver := newAdminAccountProxyPoolResolver(t, &adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(proxyID, 3)})
	svc := &adminServiceImpl{accountRepo: repo, proxyRepo: proxyRepo, proxyResolver: resolver}

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs:      []int64{first.ID, second.ID},
		ProxyPoolConfig: &AccountProxyPoolConfig{Count: 3, Concurrency: 1},
	})
	require.NoError(t, err)
	require.Equal(t, 2, result.Success)
	require.Equal(t, 2, repo.getByIDsCalls, "bulk update must reload full accounts after writing")
	for _, accountID := range []int64{first.ID, second.ID} {
		account, err := repo.GetByID(context.Background(), accountID)
		require.NoError(t, err)
		requireAdminAccountProxyPoolSnapshotSlots(t, resolver, account, 3)
	}
}

func TestProxyPoolEnsureFailureDoesNotRollbackSavedConfiguration(t *testing.T) {
	const proxyID int64 = 9
	repo := &adminAccountProxyPoolRepo{accounts: make(map[int64]*Account)}
	proxyRepo := &adminAccountProxyPoolProxyRepo{proxies: map[int64]*Proxy{
		proxyID: {ID: proxyID, Protocol: ProxyProtocolPool, PoolCandidateEnabledSet: true, PoolAllowSharedAccounts: true, PoolAllowSharedAccountsSet: true},
	}}
	resolver := newAdminAccountProxyPoolResolver(t, &adminAccountProxyPoolMemberRepo{err: errors.New("assignment unavailable")})
	svc := &adminServiceImpl{accountRepo: repo, proxyRepo: proxyRepo, proxyResolver: resolver}

	created, err := svc.CreateAccount(context.Background(), &CreateAccountInput{
		Name:                 "best-effort",
		Platform:             PlatformAnthropic,
		Type:                 AccountTypeAPIKey,
		Credentials:          map[string]any{"api_key": "secret"},
		ProxyID:              adminAccountProxyPoolInt64(proxyID),
		ProxyPoolConfig:      &AccountProxyPoolConfig{Count: 2, Concurrency: 1},
		Concurrency:          2,
		SkipDefaultGroupBind: true,
	})
	require.NoError(t, err)
	persisted, err := repo.GetByID(context.Background(), created.ID)
	require.NoError(t, err)
	cfg, configured := persisted.GetProxyPoolConfig()
	require.True(t, configured)
	require.Equal(t, AccountProxyPoolConfig{Count: 2, Concurrency: 1}, cfg)
}

func TestBulkUpdateEnsureReloadFailureDoesNotRollbackSavedConfiguration(t *testing.T) {
	const proxyID int64 = 9
	account := adminAccountProxyPoolAccount(61, proxyID, 1)
	repo := &adminAccountProxyPoolRepo{accounts: map[int64]*Account{account.ID: account}}
	proxyRepo := &adminAccountProxyPoolProxyRepo{proxies: map[int64]*Proxy{proxyID: account.Proxy}}
	resolver := newAdminAccountProxyPoolResolver(t, &adminAccountProxyPoolMemberRepo{members: adminAccountProxyPoolMembers(proxyID, 3)})
	svc := &adminServiceImpl{accountRepo: repo, proxyRepo: proxyRepo, proxyResolver: resolver}

	repo.getByIDsErr = errors.New("reload failed")
	repo.getByIDsErrAtCall = 2
	_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs:      []int64{account.ID},
		ProxyPoolConfig: &AccountProxyPoolConfig{Count: 3, Concurrency: 1},
	})
	require.NoError(t, err)
	persisted, err := repo.GetByID(context.Background(), account.ID)
	require.NoError(t, err)
	cfg, configured := persisted.GetProxyPoolConfig()
	require.True(t, configured)
	require.Equal(t, AccountProxyPoolConfig{Count: 3, Concurrency: 1}, cfg)
}

func adminAccountProxyPoolInt(value int) *int       { return &value }
func adminAccountProxyPoolInt64(value int64) *int64 { return &value }
