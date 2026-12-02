package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type proxyPoolSelectionStoreStub struct {
	selections map[int64]map[int64]ProxyPoolSelection
	recordErr  error
	listErr    error
	deleteErr  error
	recorded   []ProxyPoolSelection
	deleted    []proxyPoolMemberKey
}

func (s *proxyPoolSelectionStoreStub) RecordSelection(_ context.Context, selection ProxyPoolSelection) error {
	s.recorded = append(s.recorded, selection)
	return s.recordErr
}

func (s *proxyPoolSelectionStoreStub) ListSelections(_ context.Context, poolID int64) (map[int64]ProxyPoolSelection, error) {
	result := make(map[int64]ProxyPoolSelection)
	for memberID, selection := range s.selections[poolID] {
		result[memberID] = selection
	}
	return result, s.listErr
}

func (s *proxyPoolSelectionStoreStub) DeleteSelection(_ context.Context, poolID, memberID int64) error {
	s.deleted = append(s.deleted, proxyPoolMemberKey{poolID: poolID, memberID: memberID})
	return s.deleteErr
}

func TestProxyResolverSelectionStoreFailureDoesNotAffectSelection(t *testing.T) {
	store := &proxyPoolSelectionStoreStub{recordErr: errors.New("redis unavailable")}
	resolver := NewProxyResolverWithStores(&proxyResolverMemberRepoStub{}, nil, nil, store)
	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)

	resolver.recordProxyPoolSelection(context.Background(), 7, 11, "https://user:secret@example.com/v1?q=secret", "example.com", 101, now)

	state := resolver.telemetry.MemberRuntime(7, 101)
	require.Equal(t, int64(1), state.TotalSelections)
	require.Equal(t, now, state.LastSelectedAt)
	require.Equal(t, "https://example.com", state.LastTargetURL)
	require.Len(t, store.recorded, 1)
	require.Equal(t, "https://example.com", store.recorded[0].LastTargetURL)
}

func TestProxyPoolObservabilityMergesRedisBeforeSortingAndFiltersExpired(t *testing.T) {
	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{
			{ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true},
			{ID: 102, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true},
		},
		total: 2,
	}
	store := &proxyPoolSelectionStoreStub{selections: map[int64]map[int64]ProxyPoolSelection{7: {
		101: {PoolID: 7, MemberID: 101, TotalSelections: 10, LastSelectedAt: now.Add(-time.Minute), LastTargetHost: "redis.example"},
		102: {PoolID: 7, MemberID: 102, TotalSelections: 99, LastSelectedAt: now.Add(-DefaultProxyPoolSelectionTTL - time.Second), LastTargetHost: "expired.example"},
	}}}
	resolver := NewProxyResolver(memberRepo)
	resolver.telemetry.RecordSelection(7, 101, "https://local.example/v1", "local.example", now)
	svc := NewProxyPoolObservabilityService(&proxyPoolObservabilityProxyRepoStub{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: ProxyProtocolPool}}}, memberRepo, resolver)
	svc.selectionStore = store
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, SortBy: "total_selections", SortOrder: "desc"})
	require.NoError(t, err)
	require.Equal(t, []int64{101}, memberRepo.lastQuery.RuntimeSortMemberIDs)
	require.Equal(t, []int64{10}, memberRepo.lastQuery.RuntimeSortValues)
	require.Equal(t, int64(10), page.Data[0].TotalSelections)
	require.Equal(t, now, page.Data[0].LastSelectedAt)
	require.Equal(t, "local.example", page.Data[0].LastTargetHost)
	require.Zero(t, page.Data[1].TotalSelections)
}

func TestProxyPoolObservabilityFallsBackToLocalTelemetryWhenRedisFails(t *testing.T) {
	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{{ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true}},
		total:       1,
	}
	resolver := NewProxyResolver(memberRepo)
	resolver.telemetry.RecordSelection(7, 101, "https://local.example/v1", "local.example", now)
	svc := NewProxyPoolObservabilityService(&proxyPoolObservabilityProxyRepoStub{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: ProxyProtocolPool}}}, memberRepo, resolver)
	svc.selectionStore = &proxyPoolSelectionStoreStub{listErr: errors.New("redis unavailable")}
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, SortBy: "total_selections", SortOrder: "desc"})
	require.NoError(t, err)
	require.Equal(t, []int64{101}, memberRepo.lastQuery.RuntimeSortMemberIDs)
	require.Equal(t, []int64{1}, memberRepo.lastQuery.RuntimeSortValues)
	require.Equal(t, int64(1), page.Data[0].TotalSelections)
	require.Equal(t, "local.example", page.Data[0].LastTargetHost)
}
