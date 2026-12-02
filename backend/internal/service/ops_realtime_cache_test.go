package service

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type stubOpsRealtimeListAccountCall struct {
	platformFilter string
	groupIDFilter  *int64
}

type stubOpsRealtimeCache struct {
	mu                    sync.RWMutex
	ready                 bool
	accounts              map[int64]*OpsRealtimeAccountCacheEntry
	warmStates            map[int64]*OpsRealtimeWarmAccountState
	warmBucketMetas       map[int64]*OpsRealtimeWarmBucketMeta
	warmBucketMembers     map[int64][]string
	warmGlobal            *OpsRealtimeWarmGlobalState
	warmOverview          *OpsOpenAIWarmPoolStats
	warmOverviewReads     []*OpsOpenAIWarmPoolStats
	listAccountCalls      []stubOpsRealtimeListAccountCall
	setWarmOverviewCalls  int
	getWarmOverviewCalls  int
	deleteWarmOverviewOps int
	deleteWarmOverviewErr error
	clearWarmStateCall    int

	getWarmBucketMemberCalls    int
	getWarmBucketMemberBatchOps int
}

type stubOpsRealtimeCacheSnapshot struct {
	ready                       bool
	accounts                    map[int64]*OpsRealtimeAccountCacheEntry
	warmStates                  map[int64]*OpsRealtimeWarmAccountState
	warmBucketMetas             map[int64]*OpsRealtimeWarmBucketMeta
	warmBucketMembers           map[int64][]string
	warmGlobal                  *OpsRealtimeWarmGlobalState
	warmOverview                *OpsOpenAIWarmPoolStats
	listAccountCalls            []stubOpsRealtimeListAccountCall
	setWarmOverviewCalls        int
	getWarmOverviewCalls        int
	deleteWarmOverviewOps       int
	clearWarmStateCall          int
	getWarmBucketMemberCalls    int
	getWarmBucketMemberBatchOps int
}

func cloneStubTimePtr(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func cloneStubIntPtr(value *int) *int {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func cloneStubOpsRealtimeAccountEntry(entry *OpsRealtimeAccountCacheEntry) *OpsRealtimeAccountCacheEntry {
	if entry == nil {
		return nil
	}
	cloned := *entry
	cloned.ExpiresAt = cloneStubTimePtr(entry.ExpiresAt)
	cloned.RateLimitResetAt = cloneStubTimePtr(entry.RateLimitResetAt)
	cloned.OverloadUntil = cloneStubTimePtr(entry.OverloadUntil)
	cloned.TempUnschedulableUntil = cloneStubTimePtr(entry.TempUnschedulableUntil)
	cloned.GroupIDs = append([]int64(nil), entry.GroupIDs...)
	cloned.Groups = make([]*OpsRealtimeGroupRef, len(entry.Groups))
	for i, group := range entry.Groups {
		if group == nil {
			continue
		}
		groupClone := *group
		cloned.Groups[i] = &groupClone
	}
	return &cloned
}

func cloneStubOpsRealtimeAccounts(entries map[int64]*OpsRealtimeAccountCacheEntry) map[int64]*OpsRealtimeAccountCacheEntry {
	if entries == nil {
		return nil
	}
	cloned := make(map[int64]*OpsRealtimeAccountCacheEntry, len(entries))
	for accountID, entry := range entries {
		cloned[accountID] = cloneStubOpsRealtimeAccountEntry(entry)
	}
	return cloned
}

func cloneStubOpsRealtimeWarmState(state *OpsRealtimeWarmAccountState) *OpsRealtimeWarmAccountState {
	if state == nil {
		return nil
	}
	cloned := *state
	cloned.VerifiedAt = cloneStubTimePtr(state.VerifiedAt)
	cloned.ExpiresAt = cloneStubTimePtr(state.ExpiresAt)
	cloned.FailUntil = cloneStubTimePtr(state.FailUntil)
	cloned.NetworkErrorAt = cloneStubTimePtr(state.NetworkErrorAt)
	cloned.NetworkErrorUntil = cloneStubTimePtr(state.NetworkErrorUntil)
	return &cloned
}

func cloneStubOpsRealtimeWarmStates(states map[int64]*OpsRealtimeWarmAccountState) map[int64]*OpsRealtimeWarmAccountState {
	if states == nil {
		return nil
	}
	cloned := make(map[int64]*OpsRealtimeWarmAccountState, len(states))
	for accountID, state := range states {
		cloned[accountID] = cloneStubOpsRealtimeWarmState(state)
	}
	return cloned
}

func cloneStubOpsRealtimeWarmBucketMeta(meta *OpsRealtimeWarmBucketMeta) *OpsRealtimeWarmBucketMeta {
	if meta == nil {
		return nil
	}
	cloned := *meta
	cloned.LastAccessAt = cloneStubTimePtr(meta.LastAccessAt)
	cloned.LastRefillAt = cloneStubTimePtr(meta.LastRefillAt)
	return &cloned
}

func cloneStubOpsRealtimeWarmBucketMetas(metas map[int64]*OpsRealtimeWarmBucketMeta) map[int64]*OpsRealtimeWarmBucketMeta {
	if metas == nil {
		return nil
	}
	cloned := make(map[int64]*OpsRealtimeWarmBucketMeta, len(metas))
	for groupID, meta := range metas {
		cloned[groupID] = cloneStubOpsRealtimeWarmBucketMeta(meta)
	}
	return cloned
}

func cloneStubOpsRealtimeWarmBucketMembers(members map[int64][]string) map[int64][]string {
	if members == nil {
		return nil
	}
	cloned := make(map[int64][]string, len(members))
	for groupID, tokens := range members {
		cloned[groupID] = append([]string(nil), tokens...)
	}
	return cloned
}

func cloneStubOpsRealtimeWarmGlobal(state *OpsRealtimeWarmGlobalState) *OpsRealtimeWarmGlobalState {
	if state == nil {
		return nil
	}
	cloned := *state
	cloned.LastBucketMaintenanceAt = cloneStubTimePtr(state.LastBucketMaintenanceAt)
	cloned.LastGlobalMaintenanceAt = cloneStubTimePtr(state.LastGlobalMaintenanceAt)
	return &cloned
}

func cloneStubOpsOpenAIWarmPoolStats(stats *OpsOpenAIWarmPoolStats) *OpsOpenAIWarmPoolStats {
	if stats == nil {
		return nil
	}
	cloned := *stats
	cloned.Timestamp = cloneStubTimePtr(stats.Timestamp)
	if stats.Summary != nil {
		summary := *stats.Summary
		summary.LastBucketMaintenanceAt = cloneStubTimePtr(stats.Summary.LastBucketMaintenanceAt)
		summary.LastGlobalMaintenanceAt = cloneStubTimePtr(stats.Summary.LastGlobalMaintenanceAt)
		cloned.Summary = &summary
	}
	cloned.Buckets = make([]*OpsOpenAIWarmPoolBucket, len(stats.Buckets))
	for i, bucket := range stats.Buckets {
		if bucket == nil {
			continue
		}
		bucketClone := *bucket
		bucketClone.SortOrder = cloneStubIntPtr(bucket.SortOrder)
		bucketClone.LastAccessAt = cloneStubTimePtr(bucket.LastAccessAt)
		bucketClone.LastRefillAt = cloneStubTimePtr(bucket.LastRefillAt)
		cloned.Buckets[i] = &bucketClone
	}
	cloned.Accounts = make([]*OpsOpenAIWarmPoolAccount, len(stats.Accounts))
	for i, account := range stats.Accounts {
		if account == nil {
			continue
		}
		accountClone := *account
		accountClone.VerifiedAt = cloneStubTimePtr(account.VerifiedAt)
		accountClone.ExpiresAt = cloneStubTimePtr(account.ExpiresAt)
		accountClone.FailUntil = cloneStubTimePtr(account.FailUntil)
		accountClone.NetworkErrorAt = cloneStubTimePtr(account.NetworkErrorAt)
		accountClone.NetworkErrorUntil = cloneStubTimePtr(account.NetworkErrorUntil)
		accountClone.Groups = make([]*OpsOpenAIWarmPoolBucketRef, len(account.Groups))
		for groupIndex, group := range account.Groups {
			if group == nil {
				continue
			}
			groupClone := *group
			groupClone.SortOrder = cloneStubIntPtr(group.SortOrder)
			accountClone.Groups[groupIndex] = &groupClone
		}
		cloned.Accounts[i] = &accountClone
	}
	cloned.GlobalCoverages = make([]*OpsOpenAIWarmPoolGroupCoverage, len(stats.GlobalCoverages))
	for i, coverage := range stats.GlobalCoverages {
		if coverage == nil {
			continue
		}
		coverageClone := *coverage
		coverageClone.SortOrder = cloneStubIntPtr(coverage.SortOrder)
		cloned.GlobalCoverages[i] = &coverageClone
	}
	if stats.NetworkErrorPool != nil {
		networkErrorPool := *stats.NetworkErrorPool
		networkErrorPool.OldestEnteredAt = cloneStubTimePtr(stats.NetworkErrorPool.OldestEnteredAt)
		cloned.NetworkErrorPool = &networkErrorPool
	}
	return &cloned
}

func cloneStubOpsRealtimeListAccountCalls(calls []stubOpsRealtimeListAccountCall) []stubOpsRealtimeListAccountCall {
	cloned := make([]stubOpsRealtimeListAccountCall, len(calls))
	for i, call := range calls {
		cloned[i] = call
		if call.groupIDFilter != nil {
			groupID := *call.groupIDFilter
			cloned[i].groupIDFilter = &groupID
		}
	}
	return cloned
}

func (s *stubOpsRealtimeCache) snapshot() stubOpsRealtimeCacheSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return stubOpsRealtimeCacheSnapshot{
		ready:                       s.ready,
		accounts:                    cloneStubOpsRealtimeAccounts(s.accounts),
		warmStates:                  cloneStubOpsRealtimeWarmStates(s.warmStates),
		warmBucketMetas:             cloneStubOpsRealtimeWarmBucketMetas(s.warmBucketMetas),
		warmBucketMembers:           cloneStubOpsRealtimeWarmBucketMembers(s.warmBucketMembers),
		warmGlobal:                  cloneStubOpsRealtimeWarmGlobal(s.warmGlobal),
		warmOverview:                cloneStubOpsOpenAIWarmPoolStats(s.warmOverview),
		listAccountCalls:            cloneStubOpsRealtimeListAccountCalls(s.listAccountCalls),
		setWarmOverviewCalls:        s.setWarmOverviewCalls,
		getWarmOverviewCalls:        s.getWarmOverviewCalls,
		deleteWarmOverviewOps:       s.deleteWarmOverviewOps,
		clearWarmStateCall:          s.clearWarmStateCall,
		getWarmBucketMemberCalls:    s.getWarmBucketMemberCalls,
		getWarmBucketMemberBatchOps: s.getWarmBucketMemberBatchOps,
	}
}

func (s *stubOpsRealtimeCache) replaceAccountsForTest(accounts map[int64]*OpsRealtimeAccountCacheEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accounts = cloneStubOpsRealtimeAccounts(accounts)
}

func (s *stubOpsRealtimeCache) resetListAccountCallsForTest() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listAccountCalls = nil
}

func (s *stubOpsRealtimeCache) warmBucketMirrorForTest(groupID int64) (bool, []string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, metaExists := s.warmBucketMetas[groupID]
	return metaExists, append([]string(nil), s.warmBucketMembers[groupID]...)
}

func (s *stubOpsRealtimeCache) IsAccountIndexReady(ctx context.Context) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ready, nil
}
func (s *stubOpsRealtimeCache) ReplaceAccounts(ctx context.Context, accounts []*OpsRealtimeAccountCacheEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accounts = make(map[int64]*OpsRealtimeAccountCacheEntry, len(accounts))
	for _, account := range accounts {
		if account == nil || account.AccountID <= 0 {
			continue
		}
		s.accounts[account.AccountID] = cloneStubOpsRealtimeAccountEntry(account)
	}
	s.ready = true
	return nil
}
func (s *stubOpsRealtimeCache) UpsertAccount(ctx context.Context, account *OpsRealtimeAccountCacheEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.accounts == nil {
		s.accounts = map[int64]*OpsRealtimeAccountCacheEntry{}
	}
	if account != nil && account.AccountID > 0 {
		s.accounts[account.AccountID] = cloneStubOpsRealtimeAccountEntry(account)
	}
	return nil
}
func (s *stubOpsRealtimeCache) DeleteAccount(ctx context.Context, accountID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.accounts, accountID)
	return nil
}
func (s *stubOpsRealtimeCache) ListAccountIDs(ctx context.Context, platformFilter string, groupIDFilter *int64) ([]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var groupFilterCopy *int64
	if groupIDFilter != nil {
		copied := *groupIDFilter
		groupFilterCopy = &copied
	}
	s.listAccountCalls = append(s.listAccountCalls, stubOpsRealtimeListAccountCall{platformFilter: platformFilter, groupIDFilter: groupFilterCopy})
	ids := make([]int64, 0, len(s.accounts))
	for accountID, entry := range s.accounts {
		if entry == nil {
			continue
		}
		if platformFilter != "" && entry.Platform != platformFilter {
			continue
		}
		if groupIDFilter != nil && *groupIDFilter > 0 && !opsRealtimeEntryHasGroup(entry, *groupIDFilter) {
			continue
		}
		ids = append(ids, accountID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, nil
}
func (s *stubOpsRealtimeCache) GetAccounts(ctx context.Context, accountIDs []int64) (map[int64]*OpsRealtimeAccountCacheEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make(map[int64]*OpsRealtimeAccountCacheEntry, len(accountIDs))
	for _, accountID := range accountIDs {
		if entry := s.accounts[accountID]; entry != nil {
			result[accountID] = cloneStubOpsRealtimeAccountEntry(entry)
		}
	}
	return result, nil
}
func (s *stubOpsRealtimeCache) SetWarmAccountState(ctx context.Context, state *OpsRealtimeWarmAccountState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.warmStates == nil {
		s.warmStates = map[int64]*OpsRealtimeWarmAccountState{}
	}
	if state != nil && state.AccountID > 0 {
		s.warmStates[state.AccountID] = cloneStubOpsRealtimeWarmState(state)
	}
	return nil
}
func (s *stubOpsRealtimeCache) DeleteWarmAccountState(ctx context.Context, accountID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.warmStates, accountID)
	return nil
}
func (s *stubOpsRealtimeCache) GetWarmAccountStates(ctx context.Context, accountIDs []int64) (map[int64]*OpsRealtimeWarmAccountState, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(accountIDs) == 0 {
		return cloneStubOpsRealtimeWarmStates(s.warmStates), nil
	}
	result := make(map[int64]*OpsRealtimeWarmAccountState, len(accountIDs))
	for _, accountID := range accountIDs {
		if state := s.warmStates[accountID]; state != nil {
			result[accountID] = cloneStubOpsRealtimeWarmState(state)
		}
	}
	return result, nil
}
func (s *stubOpsRealtimeCache) ClearWarmPoolState(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearWarmStateCall++
	s.warmStates = map[int64]*OpsRealtimeWarmAccountState{}
	s.warmBucketMetas = map[int64]*OpsRealtimeWarmBucketMeta{}
	s.warmBucketMembers = map[int64][]string{}
	s.warmGlobal = nil
	s.warmOverview = nil
	return nil
}
func (s *stubOpsRealtimeCache) TouchWarmBucketAccess(ctx context.Context, groupID int64, at time.Time) error {
	return nil
}
func (s *stubOpsRealtimeCache) TouchWarmBucketRefill(ctx context.Context, groupID int64, at time.Time) error {
	return nil
}
func (s *stubOpsRealtimeCache) IncrementWarmBucketTake(ctx context.Context, groupID int64, delta int64) error {
	return nil
}
func (s *stubOpsRealtimeCache) TouchWarmBucketMember(ctx context.Context, groupID int64, memberToken string, touchedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.warmBucketMembers == nil {
		s.warmBucketMembers = map[int64][]string{}
	}
	members := append([]string(nil), s.warmBucketMembers[groupID]...)
	for _, item := range members {
		if item == memberToken {
			s.warmBucketMembers[groupID] = members
			return nil
		}
	}
	members = append(members, memberToken)
	s.warmBucketMembers[groupID] = members
	return nil
}
func (s *stubOpsRealtimeCache) RemoveWarmBucketMember(ctx context.Context, groupID int64, memberToken string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	members := s.warmBucketMembers[groupID]
	filtered := members[:0]
	for _, item := range members {
		if item == memberToken {
			continue
		}
		filtered = append(filtered, item)
	}
	s.warmBucketMembers[groupID] = append([]string(nil), filtered...)
	return nil
}
func (s *stubOpsRealtimeCache) RemoveWarmBucketAccount(ctx context.Context, groupID, accountID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	members := s.warmBucketMembers[groupID]
	filtered := members[:0]
	suffix := ":" + strconv.FormatInt(accountID, 10)
	for _, item := range members {
		if strings.HasSuffix(item, suffix) {
			continue
		}
		filtered = append(filtered, item)
	}
	s.warmBucketMembers[groupID] = append([]string(nil), filtered...)
	return nil
}
func (s *stubOpsRealtimeCache) RemoveWarmBucket(ctx context.Context, groupID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.warmBucketMetas, groupID)
	delete(s.warmBucketMembers, groupID)
	return nil
}
func (s *stubOpsRealtimeCache) ListWarmBucketGroupIDs(ctx context.Context) ([]int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]int64, 0, len(s.warmBucketMetas))
	for groupID := range s.warmBucketMetas {
		ids = append(ids, groupID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, nil
}
func (s *stubOpsRealtimeCache) GetWarmBucketMetas(ctx context.Context, groupIDs []int64) (map[int64]*OpsRealtimeWarmBucketMeta, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(groupIDs) == 0 {
		return cloneStubOpsRealtimeWarmBucketMetas(s.warmBucketMetas), nil
	}
	result := make(map[int64]*OpsRealtimeWarmBucketMeta, len(groupIDs))
	for _, groupID := range groupIDs {
		if meta := s.warmBucketMetas[groupID]; meta != nil {
			result[groupID] = cloneStubOpsRealtimeWarmBucketMeta(meta)
		}
	}
	return result, nil
}
func (s *stubOpsRealtimeCache) GetWarmBucketMemberTokens(ctx context.Context, groupID int64, minTouchedAt time.Time) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getWarmBucketMemberCalls++
	return append([]string(nil), s.warmBucketMembers[groupID]...), nil
}
func (s *stubOpsRealtimeCache) GetWarmBucketMemberTokensByGroups(ctx context.Context, groupIDs []int64, minTouchedAt time.Time) (map[int64][]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getWarmBucketMemberBatchOps++
	result := make(map[int64][]string, len(groupIDs))
	for _, groupID := range groupIDs {
		result[groupID] = append([]string(nil), s.warmBucketMembers[groupID]...)
	}
	return result, nil
}
func (s *stubOpsRealtimeCache) IncrementWarmGlobalTake(ctx context.Context, delta int64) error {
	return nil
}
func (s *stubOpsRealtimeCache) TouchWarmLastBucketMaintenance(ctx context.Context, at time.Time) error {
	return nil
}
func (s *stubOpsRealtimeCache) TouchWarmLastGlobalMaintenance(ctx context.Context, at time.Time) error {
	return nil
}
func (s *stubOpsRealtimeCache) GetWarmGlobalState(ctx context.Context) (*OpsRealtimeWarmGlobalState, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.warmGlobal == nil {
		return nil, false, nil
	}
	return cloneStubOpsRealtimeWarmGlobal(s.warmGlobal), true, nil
}
func (s *stubOpsRealtimeCache) GetWarmPoolOverviewSnapshot(ctx context.Context) (*OpsOpenAIWarmPoolStats, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getWarmOverviewCalls++
	if len(s.warmOverviewReads) > 0 {
		overview := s.warmOverviewReads[0]
		s.warmOverviewReads = s.warmOverviewReads[1:]
		if overview == nil {
			return nil, false, nil
		}
		return cloneStubOpsOpenAIWarmPoolStats(overview), true, nil
	}
	if s.warmOverview == nil {
		return nil, false, nil
	}
	return cloneStubOpsOpenAIWarmPoolStats(s.warmOverview), true, nil
}
func (s *stubOpsRealtimeCache) SetWarmPoolOverviewSnapshot(ctx context.Context, stats *OpsOpenAIWarmPoolStats, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setWarmOverviewCalls++
	s.warmOverview = cloneStubOpsOpenAIWarmPoolStats(stats)
	return nil
}
func (s *stubOpsRealtimeCache) DeleteWarmPoolOverviewSnapshot(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleteWarmOverviewOps++
	if s.deleteWarmOverviewErr != nil {
		return s.deleteWarmOverviewErr
	}
	s.warmOverview = nil
	return nil
}
func (s *stubOpsRealtimeCache) TryAcquireReconcileLeaderLock(ctx context.Context, owner string, ttl time.Duration) (func(), bool, error) {
	return func() {}, true, nil
}

func TestOpsServiceRealtimeCache_DrivesConcurrencyAndAvailability(t *testing.T) {
	ctx := context.Background()
	group := &Group{ID: 7001, Name: "openai-group", Platform: PlatformOpenAI}
	cache := &stubOpsRealtimeCache{
		ready: true,
		accounts: map[int64]*OpsRealtimeAccountCacheEntry{
			1001: BuildOpsRealtimeAccountCacheEntry(&Account{ID: 1001, Name: "cached-openai", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 3, Groups: []*Group{group}, GroupIDs: []int64{group.ID}}),
		},
	}
	svc := ProvideOpsService(
		&opsRepoMock{},
		nil,
		&config.Config{Ops: config.OpsConfig{Enabled: true}},
		stubOpenAIAccountRepo{},
		nil,
		NewConcurrencyService(stubConcurrencyCache{loadMap: map[int64]*AccountLoadInfo{1001: {AccountID: 1001, CurrentConcurrency: 2, WaitingCount: 1}}}),
		nil,
		nil,
		nil,
		nil,
		cache,
		nil,
	)

	_, _, accountStats, _, err := svc.GetConcurrencyStatsWithOptions(ctx, PlatformOpenAI, &group.ID, opsRealtimeScopeAccount)
	require.NoError(t, err)
	require.Contains(t, accountStats, int64(1001))
	require.Equal(t, int64(2), accountStats[1001].CurrentInUse)
	require.Equal(t, int64(1), accountStats[1001].WaitingInQueue)
	require.Equal(t, "cached-openai", accountStats[1001].AccountName)

	_, _, availabilityStats, _, err := svc.GetAccountAvailabilityStatsWithOptions(ctx, PlatformOpenAI, &group.ID, opsRealtimeScopeAccount)
	require.NoError(t, err)
	require.Contains(t, availabilityStats, int64(1001))
	require.True(t, availabilityStats[1001].IsAvailable)
	require.Equal(t, group.Name, availabilityStats[1001].GroupName)
}

func TestOpsRealtimeAccountCacheEntry_PreservesAccountTypeAcrossJSONRoundTrip(t *testing.T) {
	entry := BuildOpsRealtimeAccountCacheEntry(&Account{
		ID:          80001,
		Name:        "cached-oauth",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
	})
	require.NotNil(t, entry)

	payload, err := json.Marshal(entry)
	require.NoError(t, err)
	require.Contains(t, string(payload), `"type":"oauth"`)

	var restored OpsRealtimeAccountCacheEntry
	require.NoError(t, json.Unmarshal(payload, &restored))
	require.Equal(t, AccountTypeOAuth, restored.Type)
	require.Equal(t, AccountTypeOAuth, restored.ToAccount().Type)
	require.True(t, isWarmPoolEligibleAccount(restored.ToAccount()))
}

func TestStubOpsRealtimeCache_ReturnsDetachedCopies(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	cache := &stubOpsRealtimeCache{
		accounts: map[int64]*OpsRealtimeAccountCacheEntry{
			1: {AccountID: 1, GroupIDs: []int64{7}, Groups: []*OpsRealtimeGroupRef{{GroupID: 7, GroupName: "group"}}, ExpiresAt: &now},
		},
		warmStates: map[int64]*OpsRealtimeWarmAccountState{
			1: {AccountID: 1, State: "ready", ExpiresAt: &now},
		},
		warmBucketMetas: map[int64]*OpsRealtimeWarmBucketMeta{
			7: {GroupID: 7, LastAccessAt: &now},
		},
		warmBucketMembers: map[int64][]string{7: {"instance:1"}},
		warmGlobal:        &OpsRealtimeWarmGlobalState{TakeCount: 1, LastGlobalMaintenanceAt: &now},
		warmOverview: &OpsOpenAIWarmPoolStats{
			Summary: &OpsOpenAIWarmPoolSummary{TrackedAccountCount: 1},
			Buckets: []*OpsOpenAIWarmPoolBucket{{GroupID: 7}},
		},
	}

	accounts, err := cache.GetAccounts(ctx, []int64{1})
	require.NoError(t, err)
	accounts[1].GroupIDs[0] = 99
	accounts[1].Groups[0].GroupName = "changed"
	states, err := cache.GetWarmAccountStates(ctx, []int64{1})
	require.NoError(t, err)
	states[1].State = "failed"
	metas, err := cache.GetWarmBucketMetas(ctx, []int64{7})
	require.NoError(t, err)
	metas[7].GroupID = 99
	members, err := cache.GetWarmBucketMemberTokens(ctx, 7, time.Time{})
	require.NoError(t, err)
	members[0] = "changed"
	global, ok, err := cache.GetWarmGlobalState(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	global.TakeCount = 99
	overview, ok, err := cache.GetWarmPoolOverviewSnapshot(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	overview.Summary.TrackedAccountCount = 99
	overview.Buckets[0].GroupID = 99

	snapshot := cache.snapshot()
	require.Equal(t, int64(7), snapshot.accounts[1].GroupIDs[0])
	require.Equal(t, "group", snapshot.accounts[1].Groups[0].GroupName)
	require.Equal(t, "ready", snapshot.warmStates[1].State)
	require.Equal(t, int64(7), snapshot.warmBucketMetas[7].GroupID)
	require.Equal(t, []string{"instance:1"}, snapshot.warmBucketMembers[7])
	require.Equal(t, int64(1), snapshot.warmGlobal.TakeCount)
	require.Equal(t, 1, snapshot.warmOverview.Summary.TrackedAccountCount)
	require.Equal(t, int64(7), snapshot.warmOverview.Buckets[0].GroupID)
}

func TestOpsServiceGetOpenAIWarmPoolStats_UsesRealtimeMirrorCache(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	group := &Group{ID: 8101, Name: "warm-group", Platform: PlatformOpenAI}
	account := &Account{ID: 81001, Name: "warm-openai", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 2, Priority: 1, Groups: []*Group{group}, GroupIDs: []int64{group.ID}}
	kiro := &Account{ID: 81002, Name: "warm-kiro", Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 2, Priority: 2, Groups: []*Group{group}, GroupIDs: []int64{group.ID}}
	cache := &stubOpsRealtimeCache{
		ready: true,
		accounts: map[int64]*OpsRealtimeAccountCacheEntry{
			account.ID: BuildOpsRealtimeAccountCacheEntry(account),
			kiro.ID:    BuildOpsRealtimeAccountCacheEntry(kiro),
		},
		warmStates: map[int64]*OpsRealtimeWarmAccountState{
			account.ID: {
				AccountID:  account.ID,
				State:      "ready",
				VerifiedAt: cloneTimePtr(&now),
				ExpiresAt:  cloneTimePtr(warmTestTimePtr(now.Add(5 * time.Minute))),
				UpdatedAt:  now,
			},
			kiro.ID: {
				AccountID:  kiro.ID,
				State:      "ready",
				VerifiedAt: cloneTimePtr(&now),
				ExpiresAt:  cloneTimePtr(warmTestTimePtr(now.Add(5 * time.Minute))),
				UpdatedAt:  now,
			},
		},
		warmBucketMetas: map[int64]*OpsRealtimeWarmBucketMeta{
			group.ID: {GroupID: group.ID, LastAccessAt: cloneTimePtr(&now), LastRefillAt: cloneTimePtr(&now), TakeCount: 4},
		},
		warmBucketMembers: map[int64][]string{
			group.ID: {warmBucketMemberToken("instance-a", account.ID), warmBucketMemberToken("instance-b", kiro.ID)},
		},
		warmGlobal: &OpsRealtimeWarmGlobalState{TakeCount: 4, LastBucketMaintenanceAt: cloneTimePtr(&now), LastGlobalMaintenanceAt: cloneTimePtr(&now)},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	gatewaySvc := &OpenAIGatewayService{cfg: cfg}
	gatewaySvc.openaiWarmPool = newOpenAIAccountWarmPoolService(gatewaySvc)
	svc := ProvideOpsService(&opsRepoMock{}, nil, cfg, stubOpenAIAccountRepo{}, nil, nil, nil, gatewaySvc, nil, nil, cache, nil)

	stats, err := svc.GetOpenAIWarmPoolStatsWithOptions(ctx, &group.ID, true, "ready", false)
	require.NoError(t, err)
	require.NotNil(t, stats)
	require.True(t, stats.Enabled)
	require.True(t, stats.WarmPoolEnabled)
	require.NotNil(t, stats.Summary)
	require.Equal(t, int64(4), stats.Summary.TakeCount)
	require.Equal(t, 1, stats.Summary.GlobalReadyAccountCount)
	require.Len(t, stats.Buckets, 1)
	require.Equal(t, 1, stats.Buckets[0].WarmPoolEligibleAccounts)
	require.Equal(t, 1, stats.Buckets[0].BucketReadyAccounts)
	require.Equal(t, group.Name, stats.Buckets[0].GroupName)
	require.Len(t, stats.Accounts, 1)
	require.Equal(t, account.ID, stats.Accounts[0].AccountID)
	require.Equal(t, PlatformOpenAI, stats.Accounts[0].Platform)
	for _, row := range stats.Accounts {
		require.Equal(t, "ready", row.State)
	}
}

func TestOpsServiceGetOpenAIWarmPoolStats_RealtimeOverviewMissUsesReadyStateFallbackWithoutDBScan(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	account := Account{
		ID:          81021,
		Name:        "ready-without-active-bucket",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
	}
	cache := &stubOpsRealtimeCache{
		ready: true,
		accounts: map[int64]*OpsRealtimeAccountCacheEntry{
			account.ID: BuildOpsRealtimeAccountCacheEntry(&account),
		},
		warmStates: map[int64]*OpsRealtimeWarmAccountState{
			account.ID: {
				AccountID:  account.ID,
				State:      "ready",
				VerifiedAt: &now,
				ExpiresAt:  warmTestTimePtr(now.Add(5 * time.Minute)),
				UpdatedAt:  now,
			},
		},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	repo := &countingOpsRealtimeAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{account}}}
	gatewaySvc := &OpenAIGatewayService{cfg: cfg, accountRepo: repo, opsRealtimeCache: cache}
	gatewaySvc.openaiWarmPool = newOpenAIAccountWarmPoolService(gatewaySvc)
	gatewaySvc.openaiWarmPool.startupBootstrapDone.Store(true)
	defer gatewaySvc.openaiWarmPool.Stop()
	svc := ProvideOpsService(&opsRepoMock{}, nil, cfg, repo, nil, nil, nil, gatewaySvc, nil, nil, cache, nil)

	stats, err := svc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, false, "", false)

	require.NoError(t, err)
	require.NotNil(t, stats)
	require.NotNil(t, stats.Summary)
	require.Equal(t, 1, stats.Summary.GlobalReadyAccountCount)
	require.Equal(t, 1, stats.Summary.TrackedAccountCount)
	require.Empty(t, stats.Buckets)
	require.Zero(t, repo.opsRealtimeCalls.Load(), "realtime overview snapshot miss rebuild 不应扫描账号仓储")
	require.Zero(t, repo.schedulableCalls.Load(), "realtime overview snapshot miss rebuild 不应扫描可调度账号仓储")
	cacheSnapshot := cache.snapshot()
	require.Equal(t, 1, cacheSnapshot.setWarmOverviewCalls)
	require.NotNil(t, cacheSnapshot.warmOverview)
}

func TestOverlayOpenAIWarmPoolStatsRuntimeState_StableSortsNilBucketsLast(t *testing.T) {
	cfg := newOpenAIWarmPoolTestConfig()
	gatewaySvc := &OpenAIGatewayService{cfg: cfg}
	pool := newOpenAIAccountWarmPoolService(gatewaySvc)
	defer pool.Stop()
	stats := &OpsOpenAIWarmPoolStats{
		Summary: &OpsOpenAIWarmPoolSummary{},
		Buckets: []*OpsOpenAIWarmPoolBucket{
			nil,
			{GroupID: 7, TakeCount: 1},
			nil,
			{GroupID: 7, TakeCount: 2},
		},
	}

	var overlaid *OpsOpenAIWarmPoolStats
	require.NotPanics(t, func() {
		overlaid = overlayOpenAIWarmPoolStatsRuntimeState(pool, stats)
	})

	require.NotNil(t, overlaid)
	require.Len(t, overlaid.Buckets, 4)
	require.NotNil(t, overlaid.Buckets[0])
	require.NotNil(t, overlaid.Buckets[1])
	require.Equal(t, int64(1), overlaid.Buckets[0].TakeCount)
	require.Equal(t, int64(2), overlaid.Buckets[1].TakeCount)
	require.Nil(t, overlaid.Buckets[2])
	require.Nil(t, overlaid.Buckets[3])
}

func TestOpsServiceGetOpenAIWarmPoolStats_RealtimeMirrorEmptyAccountLoadFiltersStaleWarmState(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	groupID := int64(8103)
	cache := &stubOpsRealtimeCache{
		ready:    true,
		accounts: map[int64]*OpsRealtimeAccountCacheEntry{},
		warmStates: map[int64]*OpsRealtimeWarmAccountState{
			810301: {AccountID: 810301, State: "ready", VerifiedAt: &now, ExpiresAt: warmTestTimePtr(now.Add(5 * time.Minute)), UpdatedAt: now},
			810302: {AccountID: 810302, State: "network_error", NetworkErrorAt: &now, NetworkErrorUntil: warmTestTimePtr(now.Add(5 * time.Minute)), UpdatedAt: now},
		},
		warmBucketMetas: map[int64]*OpsRealtimeWarmBucketMeta{
			groupID: {GroupID: groupID, LastAccessAt: &now},
		},
		warmBucketMembers: map[int64][]string{
			groupID: {warmBucketMemberToken("stale-instance", 810301)},
		},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	gatewaySvc := &OpenAIGatewayService{cfg: cfg}
	gatewaySvc.openaiWarmPool = newOpenAIAccountWarmPoolService(gatewaySvc)
	defer gatewaySvc.openaiWarmPool.Stop()
	svc := ProvideOpsService(&opsRepoMock{}, nil, cfg, stubOpenAIAccountRepo{}, nil, nil, nil, gatewaySvc, nil, nil, cache, nil)

	stats, err := svc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, false, "", false)

	require.NoError(t, err)
	require.NotNil(t, stats)
	require.NotNil(t, stats.Summary)
	require.Zero(t, stats.Summary.TrackedAccountCount)
	require.Zero(t, stats.Summary.GlobalReadyAccountCount)
	require.Zero(t, stats.Summary.NetworkErrorPoolCount)
	require.Len(t, stats.Buckets, 1)
	require.Zero(t, stats.Buckets[0].BucketReadyAccounts)
	require.NotNil(t, stats.NetworkErrorPool)
	require.Zero(t, stats.NetworkErrorPool.Count)
}

func TestOpsServiceGetOpenAIWarmPoolStats_RealtimeMirrorUsesGlobalReadyCoverageBeyondBucketMembers(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	group := &Group{ID: 8111, Name: "warm-group", Platform: PlatformOpenAI}
	accounts := map[int64]*OpsRealtimeAccountCacheEntry{}
	warmStates := map[int64]*OpsRealtimeWarmAccountState{}
	for idx, accountID := range []int64{81101, 81102, 81103} {
		account := &Account{ID: accountID, Name: "warm-openai-" + strconv.Itoa(idx+1), Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 2, Priority: idx, Groups: []*Group{group}, GroupIDs: []int64{group.ID}}
		accounts[account.ID] = BuildOpsRealtimeAccountCacheEntry(account)
		warmStates[account.ID] = &OpsRealtimeWarmAccountState{
			AccountID:  account.ID,
			State:      "ready",
			VerifiedAt: cloneTimePtr(&now),
			ExpiresAt:  cloneTimePtr(warmTestTimePtr(now.Add(5 * time.Minute))),
			UpdatedAt:  now,
		}
	}
	cache := &stubOpsRealtimeCache{
		ready:      true,
		accounts:   accounts,
		warmStates: warmStates,
		warmBucketMetas: map[int64]*OpsRealtimeWarmBucketMeta{
			group.ID: {GroupID: group.ID, LastAccessAt: cloneTimePtr(&now), LastRefillAt: cloneTimePtr(&now), TakeCount: 2},
		},
		warmBucketMembers: map[int64][]string{
			group.ID: {warmBucketMemberToken("instance-a", 81101)},
		},
		warmGlobal: &OpsRealtimeWarmGlobalState{TakeCount: 2, LastBucketMaintenanceAt: cloneTimePtr(&now), LastGlobalMaintenanceAt: cloneTimePtr(&now)},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	cfg.Gateway.OpenAIWS.AccountWarmPool.BucketTargetSize = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.BucketRefillBelow = 1
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalTargetSize = 3
	cfg.Gateway.OpenAIWS.AccountWarmPool.GlobalRefillBelow = 1
	gatewaySvc := &OpenAIGatewayService{cfg: cfg}
	gatewaySvc.openaiWarmPool = newOpenAIAccountWarmPoolService(gatewaySvc)
	svc := ProvideOpsService(&opsRepoMock{}, nil, cfg, stubOpenAIAccountRepo{}, nil, nil, nil, gatewaySvc, nil, nil, cache, nil)

	stats, err := svc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, false, "", false)
	require.NoError(t, err)
	require.NotNil(t, stats)
	require.NotNil(t, stats.Summary)
	require.Equal(t, 3, stats.Summary.GlobalReadyAccountCount)
	require.Len(t, stats.GlobalCoverages, 1)
	require.Equal(t, 3, stats.GlobalCoverages[0].CoverageCount)
	require.Len(t, stats.Buckets, 1)
	require.Equal(t, 1, stats.Buckets[0].BucketReadyAccounts)
}

func TestOpsServiceGetOpenAIWarmPoolStats_RealtimeSnapshotPreservesRuntimeAccessAndTakeCounters(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	stale := now.Add(-time.Minute)
	group := &Group{ID: 8120, Name: "warm-group", Platform: PlatformOpenAI}
	account := &Account{ID: 81200, Name: "warm-openai", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 2, Priority: 1, Groups: []*Group{group}, GroupIDs: []int64{group.ID}}
	cache := &stubOpsRealtimeCache{
		ready: true,
		accounts: map[int64]*OpsRealtimeAccountCacheEntry{
			account.ID: BuildOpsRealtimeAccountCacheEntry(account),
		},
		warmStates: map[int64]*OpsRealtimeWarmAccountState{
			account.ID: {
				AccountID:  account.ID,
				State:      "ready",
				VerifiedAt: cloneTimePtr(&now),
				ExpiresAt:  cloneTimePtr(warmTestTimePtr(now.Add(5 * time.Minute))),
				UpdatedAt:  now,
			},
		},
		warmBucketMetas: map[int64]*OpsRealtimeWarmBucketMeta{
			group.ID: {GroupID: group.ID, LastRefillAt: cloneTimePtr(&stale)},
		},
		warmBucketMembers: map[int64][]string{
			group.ID: {warmBucketMemberToken("instance-a", account.ID)},
		},
		warmGlobal: &OpsRealtimeWarmGlobalState{},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	gatewaySvc := &OpenAIGatewayService{cfg: cfg}
	gatewaySvc.openaiWarmPool = newOpenAIAccountWarmPoolService(gatewaySvc)
	pool := gatewaySvc.getOpenAIWarmPool()
	bucket := pool.bucketState(group.ID)
	bucket.lastAccess.Store(now.UnixNano())
	bucket.takeCount.Store(3)
	pool.totalTakeCount.Store(3)
	svc := ProvideOpsService(&opsRepoMock{}, nil, cfg, stubOpenAIAccountRepo{}, nil, nil, nil, gatewaySvc, nil, nil, cache, nil)

	stats, err := svc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, false, "", false)
	require.NoError(t, err)
	require.NotNil(t, stats)
	require.NotNil(t, stats.Summary)
	require.Equal(t, int64(3), stats.Summary.TakeCount)
	require.Len(t, stats.Buckets, 1)
	require.Equal(t, int64(3), stats.Buckets[0].TakeCount)
	require.NotNil(t, stats.Buckets[0].LastAccessAt)
	require.WithinDuration(t, now, *stats.Buckets[0].LastAccessAt, time.Second)
}

func TestOpsServiceGetOpenAIWarmPoolStats_CachedRealtimeOverviewPreservesRuntimeAccessAndTakeCounters(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	group := &Group{ID: 81201, Name: "warm-group", Platform: PlatformOpenAI}
	cache := &stubOpsRealtimeCache{
		ready: true,
		warmOverview: &OpsOpenAIWarmPoolStats{
			Enabled:         true,
			WarmPoolEnabled: true,
			ReaderReady:     false,
			Bootstrapping:   false,
			Summary:         &OpsOpenAIWarmPoolSummary{},
			Buckets: []*OpsOpenAIWarmPoolBucket{{
				GroupID:           group.ID,
				GroupName:         group.Name,
				BucketTargetSize:  2,
				BucketRefillBelow: 1,
			}},
			Accounts:        []*OpsOpenAIWarmPoolAccount{},
			GlobalCoverages: []*OpsOpenAIWarmPoolGroupCoverage{},
		},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	gatewaySvc := &OpenAIGatewayService{cfg: cfg}
	gatewaySvc.openaiWarmPool = newOpenAIAccountWarmPoolService(gatewaySvc)
	pool := gatewaySvc.getOpenAIWarmPool()
	bucket := pool.bucketState(group.ID)
	bucket.lastAccess.Store(now.UnixNano())
	bucket.takeCount.Store(2)
	pool.totalTakeCount.Store(2)
	svc := ProvideOpsService(&opsRepoMock{}, nil, cfg, stubOpenAIAccountRepo{}, nil, nil, nil, gatewaySvc, nil, nil, cache, nil)

	stats, err := svc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, false, "", false)
	require.NoError(t, err)
	require.NotNil(t, stats)
	require.NotNil(t, stats.Summary)
	require.Equal(t, int64(2), stats.Summary.TakeCount)
	require.Len(t, stats.Buckets, 1)
	require.Equal(t, int64(2), stats.Buckets[0].TakeCount)
	require.NotNil(t, stats.Buckets[0].LastAccessAt)
	require.WithinDuration(t, now, *stats.Buckets[0].LastAccessAt, time.Second)
}

func TestOpsServiceGetOpenAIWarmPoolStats_CachesRealtimeOverviewSnapshotInRedis(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	group := &Group{ID: 8121, Name: "warm-group", Platform: PlatformOpenAI}
	account := &Account{ID: 81201, Name: "warm-openai", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 2, Priority: 1, Groups: []*Group{group}, GroupIDs: []int64{group.ID}}
	cache := &stubOpsRealtimeCache{
		ready: true,
		accounts: map[int64]*OpsRealtimeAccountCacheEntry{
			account.ID: BuildOpsRealtimeAccountCacheEntry(account),
		},
		warmStates: map[int64]*OpsRealtimeWarmAccountState{
			account.ID: {
				AccountID:  account.ID,
				State:      "ready",
				VerifiedAt: cloneTimePtr(&now),
				ExpiresAt:  cloneTimePtr(warmTestTimePtr(now.Add(5 * time.Minute))),
				UpdatedAt:  now,
			},
		},
		warmBucketMetas: map[int64]*OpsRealtimeWarmBucketMeta{
			group.ID: {GroupID: group.ID, LastAccessAt: cloneTimePtr(&now), LastRefillAt: cloneTimePtr(&now), TakeCount: 1},
		},
		warmBucketMembers: map[int64][]string{
			group.ID: {warmBucketMemberToken("instance-a", account.ID)},
		},
		warmGlobal: &OpsRealtimeWarmGlobalState{TakeCount: 1, LastBucketMaintenanceAt: cloneTimePtr(&now), LastGlobalMaintenanceAt: cloneTimePtr(&now)},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	gatewaySvc := &OpenAIGatewayService{cfg: cfg}
	gatewaySvc.openaiWarmPool = newOpenAIAccountWarmPoolService(gatewaySvc)
	svc := ProvideOpsService(&opsRepoMock{}, nil, cfg, stubOpenAIAccountRepo{}, nil, nil, nil, gatewaySvc, nil, nil, cache, nil)

	stats, err := svc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, false, "", false)
	require.NoError(t, err)
	require.NotNil(t, stats)
	require.NotNil(t, stats.Summary)
	cacheSnapshot := cache.snapshot()
	require.Equal(t, 1, cacheSnapshot.setWarmOverviewCalls)
	require.Len(t, cacheSnapshot.listAccountCalls, 1)
	require.Equal(t, PlatformOpenAI, cacheSnapshot.listAccountCalls[0].platformFilter)

	cache.replaceAccountsForTest(map[int64]*OpsRealtimeAccountCacheEntry{})
	cache.resetListAccountCallsForTest()
	stats, err = svc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, false, "", false)
	require.NoError(t, err)
	require.NotNil(t, stats)
	require.NotNil(t, stats.Summary)
	cacheSnapshot = cache.snapshot()
	require.Empty(t, cacheSnapshot.listAccountCalls, "命中 Redis 预聚合概览快照后不应再重新扫描账号索引")
}

func TestOpsServiceGetOpenAIWarmPoolStats_OverviewSingleflightRecheckRejectsReaderReadyMismatch(t *testing.T) {
	ctx := context.Background()
	cache := &stubOpsRealtimeCache{
		ready:    true,
		accounts: map[int64]*OpsRealtimeAccountCacheEntry{},
		warmOverviewReads: []*OpsOpenAIWarmPoolStats{
			nil,
			{
				ReaderReady:   false,
				Bootstrapping: false,
				Summary:       &OpsOpenAIWarmPoolSummary{TrackedAccountCount: 99},
				Buckets:       []*OpsOpenAIWarmPoolBucket{},
				Accounts:      []*OpsOpenAIWarmPoolAccount{},
			},
		},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	gatewaySvc := &OpenAIGatewayService{cfg: cfg}
	gatewaySvc.openaiWarmPool = newOpenAIAccountWarmPoolService(gatewaySvc)
	gatewaySvc.openaiWarmPool.startupBootstrapDone.Store(true)
	defer gatewaySvc.openaiWarmPool.Stop()
	svc := ProvideOpsService(&opsRepoMock{}, nil, cfg, stubOpenAIAccountRepo{}, nil, nil, nil, gatewaySvc, nil, nil, cache, nil)
	base := &OpsOpenAIWarmPoolStats{
		Enabled:         true,
		WarmPoolEnabled: true,
		ReaderReady:     true,
		Bootstrapping:   false,
	}

	stats, hit, err := svc.getOrBuildOpenAIWarmPoolOverviewSnapshot(ctx, gatewaySvc.openaiWarmPool, base, false)

	require.NoError(t, err)
	require.True(t, hit)
	require.NotNil(t, stats)
	require.Equal(t, base.ReaderReady, stats.ReaderReady)
	require.Equal(t, base.Bootstrapping, stats.Bootstrapping)
	require.NotNil(t, stats.Summary)
	require.Zero(t, stats.Summary.TrackedAccountCount, "singleflight 二次读取不得复用 ReaderReady 已过期的 overview")
	cacheSnapshot := cache.snapshot()
	require.Equal(t, 2, cacheSnapshot.getWarmOverviewCalls)
	require.Equal(t, 1, cacheSnapshot.setWarmOverviewCalls)
	require.NotNil(t, cacheSnapshot.warmOverview)
	require.Equal(t, base.ReaderReady, cacheSnapshot.warmOverview.ReaderReady)
}

func TestOpsServiceGetOpenAIWarmPoolStats_OverviewRebuildBypassesSharedRealtimeAccountsCache(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	group := &Group{ID: 8123, Name: "warm-group", Platform: PlatformOpenAI}
	staleOAuth := Account{
		ID:          81231,
		Name:        "stale-oauth",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Groups:      []*Group{group},
		GroupIDs:    []int64{group.ID},
	}
	freshAPIKey := staleOAuth
	freshAPIKey.Name = "fresh-api-key"
	freshAPIKey.Type = AccountTypeAPIKey
	cache := &stubOpsRealtimeCache{
		ready: true,
		accounts: map[int64]*OpsRealtimeAccountCacheEntry{
			staleOAuth.ID: BuildOpsRealtimeAccountCacheEntry(&staleOAuth),
		},
		warmStates: map[int64]*OpsRealtimeWarmAccountState{
			staleOAuth.ID: {
				AccountID:  staleOAuth.ID,
				State:      "ready",
				VerifiedAt: &now,
				ExpiresAt:  warmTestTimePtr(now.Add(5 * time.Minute)),
				UpdatedAt:  now,
			},
		},
		warmBucketMetas: map[int64]*OpsRealtimeWarmBucketMeta{
			group.ID: {GroupID: group.ID, LastAccessAt: &now, LastRefillAt: &now},
		},
		warmBucketMembers: map[int64][]string{
			group.ID: {warmBucketMemberToken("instance-a", staleOAuth.ID)},
		},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	repo := &countingOpsRealtimeAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{staleOAuth}}}
	gatewaySvc := &OpenAIGatewayService{cfg: cfg, accountRepo: repo, opsRealtimeCache: cache}
	gatewaySvc.openaiWarmPool = newOpenAIAccountWarmPoolService(gatewaySvc)
	gatewaySvc.openaiWarmPool.startupBootstrapDone.Store(true)
	defer gatewaySvc.openaiWarmPool.Stop()
	svc := ProvideOpsService(&opsRepoMock{}, nil, cfg, repo, nil, nil, nil, gatewaySvc, nil, nil, cache, nil)

	primed, hit, err := svc.listOpenAICompatibleAccountsForOpsFromRealtimeCache(ctx, nil)
	require.NoError(t, err)
	require.True(t, hit)
	require.Len(t, primed, 1)
	require.Equal(t, AccountTypeOAuth, primed[0].Type)
	cachedOpenAI, cached := svc.getCachedRealtimeAccounts(buildOpsRealtimeAccountsCacheKey(PlatformOpenAI, nil))
	require.True(t, cached)
	require.Len(t, cachedOpenAI, 1)
	require.Equal(t, AccountTypeOAuth, cachedOpenAI[0].Type)
	cache.replaceAccountsForTest(map[int64]*OpsRealtimeAccountCacheEntry{
		freshAPIKey.ID: BuildOpsRealtimeAccountCacheEntry(&freshAPIKey),
	})
	cache.resetListAccountCallsForTest()
	base := &OpsOpenAIWarmPoolStats{
		Enabled:         true,
		WarmPoolEnabled: true,
		ReaderReady:     true,
		Bootstrapping:   false,
	}

	stats, hit, err := svc.getOrBuildOpenAIWarmPoolOverviewSnapshot(ctx, gatewaySvc.openaiWarmPool, base, false)

	require.NoError(t, err)
	require.True(t, hit)
	require.NotNil(t, stats)
	require.NotNil(t, stats.Summary)
	require.Zero(t, stats.Summary.TrackedAccountCount)
	require.Zero(t, stats.Summary.GlobalReadyAccountCount)
	require.Len(t, stats.Buckets, 1)
	require.Equal(t, 1, stats.Buckets[0].SchedulableAccounts)
	require.Zero(t, stats.Buckets[0].WarmPoolEligibleAccounts)
	require.Zero(t, stats.Buckets[0].BucketReadyAccounts)
	require.Zero(t, repo.opsRealtimeCalls.Load(), "overview rebuild 不应扫描账号仓储")
	require.Zero(t, repo.schedulableCalls.Load(), "overview rebuild 不应扫描可调度账号仓储")
	cacheSnapshot := cache.snapshot()
	require.Equal(t, 1, cacheSnapshot.setWarmOverviewCalls)
	require.Len(t, cacheSnapshot.listAccountCalls, 1)
	require.Equal(t, PlatformOpenAI, cacheSnapshot.listAccountCalls[0].platformFilter)
	require.NotNil(t, cacheSnapshot.warmOverview)
	require.Zero(t, cacheSnapshot.warmOverview.Summary.TrackedAccountCount)
	require.Zero(t, cacheSnapshot.warmOverview.Summary.GlobalReadyAccountCount)
	require.Zero(t, cacheSnapshot.warmOverview.Buckets[0].WarmPoolEligibleAccounts)
	require.Zero(t, cacheSnapshot.warmOverview.Buckets[0].BucketReadyAccounts)
}

func TestOpsServiceGetOpenAIWarmPoolStats_OverviewBuildBatchesWarmBucketMemberReads(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	groupA := &Group{ID: 8125, Name: "group-a", Platform: PlatformOpenAI}
	groupB := &Group{ID: 8126, Name: "group-b", Platform: PlatformOpenAI}
	cache := &stubOpsRealtimeCache{
		ready: true,
		accounts: map[int64]*OpsRealtimeAccountCacheEntry{
			81251: BuildOpsRealtimeAccountCacheEntry(&Account{ID: 81251, Name: "a-1", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Groups: []*Group{groupA}, GroupIDs: []int64{groupA.ID}}),
			81261: BuildOpsRealtimeAccountCacheEntry(&Account{ID: 81261, Name: "b-1", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Groups: []*Group{groupB}, GroupIDs: []int64{groupB.ID}}),
		},
		warmStates: map[int64]*OpsRealtimeWarmAccountState{
			81251: {AccountID: 81251, State: "ready", VerifiedAt: cloneTimePtr(&now), ExpiresAt: cloneTimePtr(warmTestTimePtr(now.Add(5 * time.Minute))), UpdatedAt: now},
			81261: {AccountID: 81261, State: "ready", VerifiedAt: cloneTimePtr(&now), ExpiresAt: cloneTimePtr(warmTestTimePtr(now.Add(5 * time.Minute))), UpdatedAt: now},
		},
		warmBucketMetas: map[int64]*OpsRealtimeWarmBucketMeta{
			groupA.ID: {GroupID: groupA.ID, LastAccessAt: cloneTimePtr(&now), LastRefillAt: cloneTimePtr(&now), TakeCount: 1},
			groupB.ID: {GroupID: groupB.ID, LastAccessAt: cloneTimePtr(&now), LastRefillAt: cloneTimePtr(&now), TakeCount: 1},
		},
		warmBucketMembers: map[int64][]string{
			groupA.ID: {warmBucketMemberToken("instance-a", 81251)},
			groupB.ID: {warmBucketMemberToken("instance-b", 81261)},
		},
		warmGlobal: &OpsRealtimeWarmGlobalState{TakeCount: 2, LastBucketMaintenanceAt: cloneTimePtr(&now), LastGlobalMaintenanceAt: cloneTimePtr(&now)},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	gatewaySvc := &OpenAIGatewayService{cfg: cfg}
	gatewaySvc.openaiWarmPool = newOpenAIAccountWarmPoolService(gatewaySvc)
	svc := ProvideOpsService(&opsRepoMock{}, nil, cfg, stubOpenAIAccountRepo{}, nil, nil, nil, gatewaySvc, nil, nil, cache, nil)

	stats, err := svc.GetOpenAIWarmPoolStatsWithOptions(ctx, nil, false, "", false)
	require.NoError(t, err)
	require.NotNil(t, stats)
	require.Len(t, stats.Buckets, 2)
	cacheSnapshot := cache.snapshot()
	require.Equal(t, 1, cacheSnapshot.getWarmBucketMemberBatchOps)
	require.Zero(t, cacheSnapshot.getWarmBucketMemberCalls)
}

func TestOpsServiceGetOpenAIWarmPoolStats_GroupOverviewUsesSnapshotWithoutFullScan(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	groupA := &Group{ID: 8131, Name: "group-a", Platform: PlatformOpenAI}
	groupB := &Group{ID: 8132, Name: "group-b", Platform: PlatformOpenAI}
	cache := &stubOpsRealtimeCache{
		ready: true,
		accounts: map[int64]*OpsRealtimeAccountCacheEntry{
			81301: BuildOpsRealtimeAccountCacheEntry(&Account{ID: 81301, Name: "a-1", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Groups: []*Group{groupA}, GroupIDs: []int64{groupA.ID}}),
			81302: BuildOpsRealtimeAccountCacheEntry(&Account{ID: 81302, Name: "b-1", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Groups: []*Group{groupB}, GroupIDs: []int64{groupB.ID}}),
		},
		warmOverview: &OpsOpenAIWarmPoolStats{
			Enabled:         true,
			WarmPoolEnabled: true,
			ReaderReady:     true,
			Timestamp:       cloneTimePtr(&now),
			Summary:         &OpsOpenAIWarmPoolSummary{ActiveGroupCount: 2, GlobalReadyAccountCount: 2},
			Buckets: []*OpsOpenAIWarmPoolBucket{
				{GroupID: groupA.ID, GroupName: groupA.Name, BucketReadyAccounts: 1, BucketTargetSize: 2, BucketRefillBelow: 1},
				{GroupID: groupB.ID, GroupName: groupB.Name, BucketReadyAccounts: 1, BucketTargetSize: 2, BucketRefillBelow: 1},
			},
			GlobalCoverages: []*OpsOpenAIWarmPoolGroupCoverage{
				{GroupID: groupA.ID, GroupName: groupA.Name, CoverageCount: 2, TargetSize: 2, RefillBelow: 1},
				{GroupID: groupB.ID, GroupName: groupB.Name, CoverageCount: 2, TargetSize: 2, RefillBelow: 1},
			},
			NetworkErrorPool: &OpsOpenAIWarmPoolNetworkErrorPool{Capacity: 3},
		},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	gatewaySvc := &OpenAIGatewayService{cfg: cfg}
	gatewaySvc.openaiWarmPool = newOpenAIAccountWarmPoolService(gatewaySvc)
	gatewaySvc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	waitForStartupBootstrapToSettle(t, gatewaySvc.getOpenAIWarmPool())
	svc := ProvideOpsService(&opsRepoMock{}, nil, cfg, stubOpenAIAccountRepo{}, nil, nil, nil, gatewaySvc, nil, nil, cache, nil)

	stats, err := svc.GetOpenAIWarmPoolStatsWithOptions(ctx, &groupA.ID, false, "", false)
	require.NoError(t, err)
	require.NotNil(t, stats)
	require.Len(t, stats.Buckets, 1)
	require.Equal(t, groupA.ID, stats.Buckets[0].GroupID)
	require.Empty(t, cache.snapshot().listAccountCalls, "分组概览命中 Redis 概览快照后不应再执行全量或分组账号扫描")
}

func TestOpsServiceGetOpenAIWarmPoolStats_GroupAccountsUseGroupScopedRealtimeScan(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	groupA := &Group{ID: 8141, Name: "group-a", Platform: PlatformOpenAI}
	groupB := &Group{ID: 8142, Name: "group-b", Platform: PlatformOpenAI}
	cache := &stubOpsRealtimeCache{
		ready: true,
		accounts: map[int64]*OpsRealtimeAccountCacheEntry{
			81401: BuildOpsRealtimeAccountCacheEntry(&Account{ID: 81401, Name: "a-1", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Groups: []*Group{groupA}, GroupIDs: []int64{groupA.ID}}),
			81402: BuildOpsRealtimeAccountCacheEntry(&Account{ID: 81402, Name: "b-1", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Groups: []*Group{groupB}, GroupIDs: []int64{groupB.ID}}),
		},
		warmStates: map[int64]*OpsRealtimeWarmAccountState{
			81401: {AccountID: 81401, State: "ready", VerifiedAt: cloneTimePtr(&now), ExpiresAt: cloneTimePtr(warmTestTimePtr(now.Add(5 * time.Minute))), UpdatedAt: now},
			81402: {AccountID: 81402, State: "ready", VerifiedAt: cloneTimePtr(&now), ExpiresAt: cloneTimePtr(warmTestTimePtr(now.Add(5 * time.Minute))), UpdatedAt: now},
		},
		warmOverview: &OpsOpenAIWarmPoolStats{
			Enabled:         true,
			WarmPoolEnabled: true,
			ReaderReady:     true,
			Timestamp:       cloneTimePtr(&now),
			Summary:         &OpsOpenAIWarmPoolSummary{ActiveGroupCount: 2, GlobalReadyAccountCount: 2},
			Buckets: []*OpsOpenAIWarmPoolBucket{
				{GroupID: groupA.ID, GroupName: groupA.Name, BucketReadyAccounts: 1, BucketTargetSize: 2, BucketRefillBelow: 1},
				{GroupID: groupB.ID, GroupName: groupB.Name, BucketReadyAccounts: 1, BucketTargetSize: 2, BucketRefillBelow: 1},
			},
			GlobalCoverages: []*OpsOpenAIWarmPoolGroupCoverage{
				{GroupID: groupA.ID, GroupName: groupA.Name, CoverageCount: 2, TargetSize: 2, RefillBelow: 1},
				{GroupID: groupB.ID, GroupName: groupB.Name, CoverageCount: 2, TargetSize: 2, RefillBelow: 1},
			},
			NetworkErrorPool: &OpsOpenAIWarmPoolNetworkErrorPool{Capacity: 3},
		},
	}
	cfg := newOpenAIWarmPoolTestConfig()
	cfg.Ops.Enabled = true
	gatewaySvc := &OpenAIGatewayService{cfg: cfg}
	gatewaySvc.openaiWarmPool = newOpenAIAccountWarmPoolService(gatewaySvc)
	gatewaySvc.SetOpenAIWarmPoolUsageReader(&openAIWarmPoolUsageReaderStub{})
	waitForStartupBootstrapToSettle(t, gatewaySvc.getOpenAIWarmPool())
	svc := ProvideOpsService(&opsRepoMock{}, nil, cfg, stubOpenAIAccountRepo{}, nil, nil, nil, gatewaySvc, nil, nil, cache, nil)

	stats, err := svc.GetOpenAIWarmPoolStatsWithOptions(ctx, &groupA.ID, true, "ready", false)
	require.NoError(t, err)
	require.NotNil(t, stats)
	require.Len(t, stats.Accounts, 1)
	require.Equal(t, int64(81401), stats.Accounts[0].AccountID)
	cacheSnapshot := cache.snapshot()
	require.Len(t, cacheSnapshot.listAccountCalls, 1)
	require.Empty(t, cacheSnapshot.listAccountCalls[0].platformFilter)
	require.NotNil(t, cacheSnapshot.listAccountCalls[0].groupIDFilter)
	require.Equal(t, groupA.ID, *cacheSnapshot.listAccountCalls[0].groupIDFilter)
}

func TestProvideSchedulerSnapshotService_WiresOpsRealtimeCacheOnStartup(t *testing.T) {
	cfg := &config.Config{}
	repo := &countingOpsRealtimeAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{ID: 83001, Name: "openai-live", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true}}}}
	cache := &stubOpsRealtimeCache{
		warmStates: map[int64]*OpsRealtimeWarmAccountState{
			83001: {AccountID: 83001, State: "ready", UpdatedAt: time.Now().UTC()},
		},
		warmBucketMetas: map[int64]*OpsRealtimeWarmBucketMeta{
			5: {GroupID: 5, LastAccessAt: warmTestTimePtr(time.Now().UTC())},
		},
		warmBucketMembers: map[int64][]string{
			5: {warmBucketMemberToken("instance-a", 83001)},
		},
		warmGlobal: &OpsRealtimeWarmGlobalState{TakeCount: 1},
	}

	svc := ProvideSchedulerSnapshotService(nil, nil, repo, nil, cfg, cache, nil)
	require.NotNil(t, svc)
	defer svc.Stop()

	cacheSnapshot := cache.snapshot()
	require.Equal(t, 1, cacheSnapshot.clearWarmStateCall)
	require.Empty(t, cacheSnapshot.warmStates)
	require.Empty(t, cacheSnapshot.warmBucketMetas)
	require.Empty(t, cacheSnapshot.warmBucketMembers)
	require.Nil(t, cacheSnapshot.warmGlobal)
	require.True(t, cacheSnapshot.ready)
	require.Contains(t, cacheSnapshot.accounts, int64(83001))
	require.Equal(t, int32(1), repo.opsRealtimeCalls.Load())
}

func TestOpsRealtimeProjectorRebuildAll_CleansStaleWarmMirror(t *testing.T) {
	ctx := context.Background()
	group := &Group{ID: 8201, Name: "warm-group", Platform: PlatformOpenAI}
	cache := &stubOpsRealtimeCache{
		warmStates: map[int64]*OpsRealtimeWarmAccountState{
			82001: {AccountID: 82001, State: "ready", UpdatedAt: time.Now().UTC()},
			82002: {AccountID: 82002, State: "ready", UpdatedAt: time.Now().UTC()},
			82003: {AccountID: 82003, State: "ready", UpdatedAt: time.Now().UTC()},
		},
		warmBucketMetas: map[int64]*OpsRealtimeWarmBucketMeta{
			group.ID: {GroupID: group.ID},
		},
		warmBucketMembers: map[int64][]string{
			group.ID: {
				warmBucketMemberToken("instance-a", 82001),
				warmBucketMemberToken("instance-b", 82002),
				warmBucketMemberToken("instance-c", 82003),
			},
		},
	}
	repo := &countingOpsRealtimeAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{
		{ID: 82001, Name: "openai-live", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Groups: []*Group{group}},
		{ID: 82003, Name: "kiro-live", Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Groups: []*Group{group}},
	}}}
	projector := NewOpsRealtimeProjector(cache, repo)

	require.NoError(t, projector.RebuildAll(ctx))
	cacheSnapshot := cache.snapshot()
	require.Contains(t, cacheSnapshot.accounts, int64(82001))
	require.Contains(t, cacheSnapshot.accounts, int64(82003))
	require.Contains(t, cacheSnapshot.warmStates, int64(82001), "OpenAI OAuth 的 warm state 应保留")
	require.NotContains(t, cacheSnapshot.warmStates, int64(82003), "Kiro 账号保留普通镜像，不进入 OpenAI 暖池")
	require.NotContains(t, cacheSnapshot.warmStates, int64(82002), "全量 reconcile 后应清理已删除或已不再 eligible 的 warm state")
	require.Equal(t, []string{warmBucketMemberToken("instance-a", 82001)}, cacheSnapshot.warmBucketMembers[group.ID])
}

func TestOpsRealtimeProjectorGroupChanged_InvalidatesWarmPoolOverviewWithoutAccountUpsert(t *testing.T) {
	ctx := context.Background()
	groupID := int64(8205)
	cache := &stubOpsRealtimeCache{
		accounts: map[int64]*OpsRealtimeAccountCacheEntry{},
		warmOverview: &OpsOpenAIWarmPoolStats{
			Buckets: []*OpsOpenAIWarmPoolBucket{{GroupID: groupID, GroupName: "stale group name"}},
		},
	}
	repo := &countingOpsRealtimeAccountRepo{}
	projector := NewOpsRealtimeProjector(cache, repo)

	err := projector.HandleSchedulerOutboxEvent(ctx, SchedulerOutboxEvent{
		EventType: SchedulerOutboxEventGroupChanged,
		GroupID:   &groupID,
	})

	require.NoError(t, err)
	cacheSnapshot := cache.snapshot()
	require.Nil(t, cacheSnapshot.warmOverview)
	require.Equal(t, 1, cacheSnapshot.deleteWarmOverviewOps)
	require.Empty(t, cacheSnapshot.accounts, "无账号变化的 group event 不需要账号 upsert 也必须清除 overview")
}

func TestOpsRealtimeProjectorGroupChanged_ReturnsOverviewInvalidationError(t *testing.T) {
	ctx := context.Background()
	groupID := int64(8206)
	invalidationErr := errors.New("delete warm overview failed")
	cache := &stubOpsRealtimeCache{
		accounts:              map[int64]*OpsRealtimeAccountCacheEntry{},
		warmOverview:          &OpsOpenAIWarmPoolStats{Buckets: []*OpsOpenAIWarmPoolBucket{{GroupID: groupID}}},
		deleteWarmOverviewErr: invalidationErr,
	}
	projector := NewOpsRealtimeProjector(cache, &countingOpsRealtimeAccountRepo{})

	err := projector.HandleSchedulerOutboxEvent(ctx, SchedulerOutboxEvent{
		EventType: SchedulerOutboxEventGroupChanged,
		GroupID:   &groupID,
	})

	require.ErrorIs(t, err, invalidationErr)
	cacheSnapshot := cache.snapshot()
	require.Equal(t, 1, cacheSnapshot.deleteWarmOverviewOps)
	require.NotNil(t, cacheSnapshot.warmOverview, "失效失败必须保留错误供 outbox 重试")
}

func warmTestTimePtr(t time.Time) *time.Time { return &t }
