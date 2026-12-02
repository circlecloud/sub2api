package service

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type proxyPoolObservabilityProxyRepoStub struct {
	proxies map[int64]*Proxy
}

func (r *proxyPoolObservabilityProxyRepoStub) Create(ctx context.Context, proxy *Proxy) error {
	return nil
}
func (r *proxyPoolObservabilityProxyRepoStub) CreateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return nil
}
func (r *proxyPoolObservabilityProxyRepoStub) GetByID(ctx context.Context, id int64) (*Proxy, error) {
	if proxy, ok := r.proxies[id]; ok {
		copy := *proxy
		return &copy, nil
	}
	return nil, ErrProxyNotFound
}
func (r *proxyPoolObservabilityProxyRepoStub) ListByIDs(ctx context.Context, ids []int64) ([]Proxy, error) {
	return nil, nil
}
func (r *proxyPoolObservabilityProxyRepoStub) Update(ctx context.Context, proxy *Proxy) error {
	return nil
}
func (r *proxyPoolObservabilityProxyRepoStub) UpdateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return nil
}
func (r *proxyPoolObservabilityProxyRepoStub) Delete(ctx context.Context, id int64) error { return nil }
func (r *proxyPoolObservabilityProxyRepoStub) List(ctx context.Context, params pagination.PaginationParams) ([]Proxy, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *proxyPoolObservabilityProxyRepoStub) ListWithFilters(ctx context.Context, params pagination.PaginationParams, protocol, status, search string) ([]Proxy, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *proxyPoolObservabilityProxyRepoStub) ListWithFiltersAndAccountCount(ctx context.Context, params pagination.PaginationParams, protocol, status, search string) ([]ProxyWithAccountCount, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *proxyPoolObservabilityProxyRepoStub) ListActive(ctx context.Context) ([]Proxy, error) {
	return nil, nil
}
func (r *proxyPoolObservabilityProxyRepoStub) ListActiveWithAccountCount(ctx context.Context) ([]ProxyWithAccountCount, error) {
	return nil, nil
}
func (r *proxyPoolObservabilityProxyRepoStub) ExistsByHostPortAuth(ctx context.Context, host string, port int, username, password string) (bool, error) {
	return false, nil
}
func (r *proxyPoolObservabilityProxyRepoStub) CountAccountsByProxyID(ctx context.Context, proxyID int64) (int64, error) {
	return 0, nil
}
func (r *proxyPoolObservabilityProxyRepoStub) ListAccountSummariesByProxyID(ctx context.Context, proxyID int64) ([]ProxyAccountSummary, error) {
	return nil, nil
}
func (r *proxyPoolObservabilityProxyRepoStub) SweepExpiredProxies(ctx context.Context, now time.Time) (int64, error) {
	return 0, nil
}
func (r *proxyPoolObservabilityProxyRepoStub) ListAllForFallback(ctx context.Context) ([]Proxy, error) {
	return nil, nil
}
func (r *proxyPoolObservabilityProxyRepoStub) CountExpired(ctx context.Context) (int64, error) {
	return 0, nil
}
func (r *proxyPoolObservabilityProxyRepoStub) CountExpiringSoon(ctx context.Context, now time.Time) (int64, error) {
	return 0, nil
}

type proxyPoolObservabilityMemberRepoStub struct {
	counts        ProxyPoolMemberCounts
	pageMembers   []ProxyPoolMember
	total         int64
	err           error
	countCalls    int
	pageCalls     int
	fullListCalls int
	queries       []ProxyPoolMemberPageQuery
	lastQuery     ProxyPoolMemberPageQuery
}

func (r *proxyPoolObservabilityMemberRepoStub) ReplaceMembers(ctx context.Context, poolID int64, members []ProxyPoolMember) error {
	return nil
}
func (r *proxyPoolObservabilityMemberRepoStub) ListAvailableMembers(ctx context.Context, poolID int64, now time.Time) ([]ProxyPoolMember, error) {
	return nil, nil
}
func (r *proxyPoolObservabilityMemberRepoStub) ListMembersByProxyID(ctx context.Context, poolID int64) ([]ProxyPoolMember, error) {
	r.fullListCalls++
	return nil, errors.New("full list must not be used by observability")
}
func (r *proxyPoolObservabilityMemberRepoStub) CountMembersByProxyID(ctx context.Context, poolID int64, now time.Time) (ProxyPoolMemberCounts, error) {
	r.countCalls++
	return r.counts, r.err
}

func newProxyPoolObservabilityServiceForTest(memberRepo *proxyPoolObservabilityMemberRepoStub, telemetry *ProxyPoolTelemetry, proxies ...*Proxy) *ProxyPoolObservabilityService {
	proxyMap := make(map[int64]*Proxy, len(proxies))
	for _, proxy := range proxies {
		proxyMap[proxy.ID] = proxy
	}
	resolver := NewProxyResolver(memberRepo)
	resolver.telemetry = telemetry
	return NewProxyPoolObservabilityService(&proxyPoolObservabilityProxyRepoStub{proxies: proxyMap}, memberRepo, resolver)
}

func proxyPoolObservabilityTimePtr(v time.Time) *time.Time { return &v }

func TestProxyPoolObservabilityServiceRejectsNonPoolProxy(t *testing.T) {
	t.Parallel()

	svc := newProxyPoolObservabilityServiceForTest(&proxyPoolObservabilityMemberRepoStub{}, NewProxyPoolTelemetry(10), &Proxy{ID: 1, Protocol: ProxyProtocolHTTP})
	_, err := svc.GetSnapshot(context.Background(), 1)
	require.Error(t, err)
	require.True(t, infraerrors.IsBadRequest(err), "error should map to bad request: %v", err)
}

func TestProxyPoolObservabilityServiceSnapshotIncludesWarmPoolStats(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	latency := 12
	checkedAt := now.Add(-time.Minute)
	memberRepo := &proxyPoolObservabilityMemberRepoStub{counts: ProxyPoolMemberCounts{Total: 1}, pageMembers: []ProxyPoolMember{{ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	resolver := NewProxyResolver(memberRepo)
	candidateRepo := &proxyPoolCandidateRepoStub{persistedReady: []ProxyPoolMember{{ID: 101, ProxyID: 7, NormalizedURL: "socks5h://ready.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, LatencyMs: &latency, LastCheckedAt: &checkedAt}}}
	candidateSvc := NewProxyPoolCandidateService(candidateRepo, &proxyPoolCandidateProberStub{})
	resolver.WithCandidateSource(candidateSvc)
	proxy := &Proxy{ID: 7, Name: "warm", Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 8, PoolCandidateRefillBelow: 3, PoolCandidateEntryTTLSeconds: 300, PoolCandidateProbeIntervalSeconds: 40, PoolCandidateProbeTimeoutSeconds: 5, PoolCandidateProbeConcurrency: 2}
	svc := NewProxyPoolObservabilityService(&proxyPoolObservabilityProxyRepoStub{proxies: map[int64]*Proxy{7: proxy}}, memberRepo, resolver)
	svc.now = func() time.Time { return now }

	hydrationProxy := *proxy
	hydrationProxy.PoolCandidateRefillBelow = 1
	_, err := candidateSvc.ReadyMembers(context.Background(), &hydrationProxy, now)
	require.NoError(t, err)
	snapshot, err := svc.GetSnapshot(context.Background(), 7)
	require.NoError(t, err)

	require.True(t, snapshot.WarmPool.Enabled)
	require.Equal(t, 1, snapshot.WarmPool.ReadyCount)
	require.Equal(t, 8, snapshot.WarmPool.CandidateSize)
	require.Equal(t, 3, snapshot.WarmPool.RefillBelow)
	require.Equal(t, 300, snapshot.WarmPool.EntryTTLSeconds)
	require.Equal(t, 40, snapshot.WarmPool.ProbeIntervalSeconds)
	require.Equal(t, 5, snapshot.WarmPool.ProbeTimeoutSeconds)
	require.Equal(t, 2, snapshot.WarmPool.ProbeConcurrency)
}

func TestProxyPoolObservabilityServiceSnapshotUsesFinalStatusCountsWithoutFullList(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	telemetry := NewProxyPoolTelemetry(10)
	telemetry.BeginUse(7, 101, now)
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now, PoolID: 7, EventType: ProxyPoolEventRateLimitSwitch, FromMemberID: 102, StatusCode: http.StatusTooManyRequests, RetryAfterSeconds: 60, DisabledUntil: now.Add(time.Minute)})
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		counts: ProxyPoolMemberCounts{Total: 10000, Available: 9830, Disabled: 120, Inactive: 50},
		pageMembers: []ProxyPoolMember{
			{ID: 1, ProxyID: 7, Name: "available", Status: ProxyPoolMemberStatusActive, Enabled: true},
			{ID: 101, ProxyID: 7, Name: "runtime-in-use", Status: ProxyPoolMemberStatusActive, Enabled: true},
			{ID: 102, ProxyID: 7, Name: "runtime-limited", Status: ProxyPoolMemberStatusActive, Enabled: true},
			{ID: 201, ProxyID: 7, Name: "disabled", Status: ProxyPoolMemberStatusActive, Enabled: true, DisabledUntil: proxyPoolObservabilityTimePtr(now.Add(time.Minute))},
			{ID: 301, ProxyID: 7, Name: "inactive", Status: ProxyPoolMemberStatusInactive, Enabled: true},
		},
	}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, telemetry, &Proxy{ID: 7, Name: "firefly-pool", Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolEngine: PoolEngineNative})
	svc.now = func() time.Time { return now }

	snapshot, err := svc.GetSnapshot(context.Background(), 7)
	require.NoError(t, err)
	require.Equal(t, int64(10000), snapshot.Summary.MemberCount)
	require.Equal(t, int64(1), snapshot.Summary.EnabledCount)
	require.Equal(t, int64(1), snapshot.Summary.RateLimitedCount)
	require.Equal(t, int64(1), snapshot.Summary.UnreachableCount)
	require.Equal(t, int64(1), snapshot.Summary.InUseCount)
	require.Equal(t, int64(1), snapshot.Summary.DisabledCount)
	require.Equal(t, int64(1), snapshot.Summary.AvailableCount)
	require.Equal(t, int64(1), snapshot.Summary.LimitedCount)
	require.Equal(t, int64(1), snapshot.Summary.InactiveCount)
	require.Equal(t, int64(1), snapshot.Summary.RecentSwitchCount)
	require.Equal(t, 1, memberRepo.countCalls)
	require.Equal(t, 5, memberRepo.pageCalls)
	require.Zero(t, memberRepo.fullListCalls)
	require.Equal(t, ProxyPoolObservabilityStatusRateLimited, memberRepo.queries[0].Status)
	require.Equal(t, []int64{102}, memberRepo.queries[0].RuntimeStatusMemberIDs)
	require.Equal(t, ProxyPoolObservabilityStatusUnreachable, memberRepo.queries[1].Status)
	require.Equal(t, []int64{102}, memberRepo.queries[1].ExcludeMemberIDs)
	require.Equal(t, ProxyPoolObservabilityStatusInUse, memberRepo.queries[2].Status)
	require.Equal(t, []int64{101}, memberRepo.queries[2].MemberIDs)
	require.Equal(t, []int64{101, 102}, memberRepo.queries[3].ExcludeMemberIDs)
}

func TestProxyPoolObservabilityServiceListMembersPaginatesAndMergesRuntime(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	telemetry := NewProxyPoolTelemetry(10)
	telemetry.BeginUse(7, 101, now)
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{{ID: 101, ProxyID: 7, Name: "jp-1", Status: ProxyPoolMemberStatusActive, Enabled: true}},
		total:       10,
	}
	resolver := NewProxyResolver(memberRepo)
	resolver.telemetry = telemetry
	svc := NewProxyPoolObservabilityService(&proxyPoolObservabilityProxyRepoStub{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: ProxyProtocolPool}}}, memberRepo, resolver)
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Page: 1, PageSize: 500, Status: "all", Search: " jp ", SortBy: "disabled_until", SortOrder: "desc"})
	require.NoError(t, err)
	require.Equal(t, int64(10), page.Total)
	require.Equal(t, 1, page.Page)
	require.Equal(t, MaxProxyPoolObservabilityPageSize, page.PageSize)
	require.Len(t, page.Data, 1)
	require.Equal(t, int64(101), page.Data[0].MemberID)
	require.Equal(t, 1, page.Data[0].InUse)
	require.Equal(t, ProxyPoolObservabilityStatusInUse, page.Data[0].ObservabilityStatus)
	require.Empty(t, page.Data[0].ExitIP)
	require.Empty(t, page.Data[0].CountryCode)
	require.Nil(t, page.Data[0].GeoCheckedAt)
	require.Equal(t, "jp", memberRepo.lastQuery.Search)
	require.Equal(t, "disabled_until", memberRepo.lastQuery.SortBy)
	require.Equal(t, "desc", memberRepo.lastQuery.SortOrder)
	require.Zero(t, memberRepo.fullListCalls)
}

func TestProxyPoolObservabilityServiceListMembersAvailableExcludesRuntimePriorityStates(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	telemetry := NewProxyPoolTelemetry(10)
	telemetry.BeginUse(7, 102, now)
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now, PoolID: 7, EventType: ProxyPoolEventRateLimitSwitch, FromMemberID: 103, StatusCode: http.StatusTooManyRequests, RetryAfterSeconds: 60, DisabledUntil: now.Add(time.Minute)})
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{
			{ID: 101, ProxyID: 7, Name: "available", Status: ProxyPoolMemberStatusActive, Enabled: true},
			{ID: 102, ProxyID: 7, Name: "in-use", Status: ProxyPoolMemberStatusActive, Enabled: true},
			{ID: 103, ProxyID: 7, Name: "limited", Status: ProxyPoolMemberStatusActive, Enabled: true},
		},
		total: 3,
	}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, telemetry, &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: "available"})
	require.NoError(t, err)
	require.Equal(t, int64(1), page.Total)
	require.Len(t, page.Data, 1)
	require.Equal(t, int64(101), page.Data[0].MemberID)
	require.Equal(t, "enabled", page.Data[0].ObservabilityStatus)
	require.Equal(t, "enabled", page.Data[0].DisplayStatus)
	require.Equal(t, "enabled", memberRepo.lastQuery.Status)
	require.Equal(t, []int64{102, 103}, memberRepo.lastQuery.ExcludeMemberIDs)
}

func TestProxyPoolObservabilityServiceListMembersUnreachableIncludesCooldownAndExcludesRuntimePriorityStates(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	telemetry := NewProxyPoolTelemetry(10)
	telemetry.BeginUse(7, 102, now)
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now, PoolID: 7, EventType: ProxyPoolEventRateLimitSwitch, FromMemberID: 103, StatusCode: http.StatusTooManyRequests, RetryAfterSeconds: 60, DisabledUntil: now.Add(time.Minute)})
	disabledUntil := now.Add(2 * time.Minute)
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{
			{ID: 101, ProxyID: 7, Name: "disabled", Status: ProxyPoolMemberStatusActive, Enabled: true, DisabledUntil: &disabledUntil},
			{ID: 102, ProxyID: 7, Name: "disabled-in-use", Status: ProxyPoolMemberStatusActive, Enabled: true, DisabledUntil: &disabledUntil},
			{ID: 103, ProxyID: 7, Name: "disabled-limited", Status: ProxyPoolMemberStatusActive, Enabled: true, DisabledUntil: &disabledUntil},
		},
		total: 3,
	}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, telemetry, &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: "unreachable"})
	require.NoError(t, err)
	require.Equal(t, int64(2), page.Total)
	require.Len(t, page.Data, 2)
	require.Equal(t, int64(101), page.Data[0].MemberID)
	require.Equal(t, int64(102), page.Data[1].MemberID)
	require.Equal(t, "unreachable", page.Data[0].ObservabilityStatus)
	require.Equal(t, "unreachable", page.Data[1].DisplayStatus)
	require.Equal(t, []int64{103}, memberRepo.lastQuery.ExcludeMemberIDs)
}

func TestProxyPoolObservabilityServiceDisabledDisplayStatusTakesPriorityOverRuntimeEvents(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	telemetry := NewProxyPoolTelemetry(10)
	telemetry.RecordEvent(ProxyPoolSwitchLogEntry{CreatedAt: now, PoolID: 7, EventType: ProxyPoolEventRateLimitSwitch, MemberID: 101, StatusCode: http.StatusTooManyRequests, DisabledUntil: now.Add(time.Minute)})
	memberRepo := &proxyPoolObservabilityMemberRepoStub{pageMembers: []ProxyPoolMember{{ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: false}}, total: 1}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, telemetry, &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7})
	require.NoError(t, err)
	require.Len(t, page.Data, 1)
	require.Equal(t, ProxyPoolObservabilityStatusDisabled, page.Data[0].DisplayStatus)
	require.Equal(t, "member_disabled", page.Data[0].DisplayStatusReason)

	page, err = svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: ProxyPoolObservabilityStatusDisabled})
	require.NoError(t, err)
	require.Equal(t, int64(1), page.Total)
	require.Len(t, page.Data, 1)
	require.Empty(t, memberRepo.lastQuery.ExcludeMemberIDs)
}

func TestProxyPoolObservabilityServiceListMembersLimitedFiltersRuntimeStateBeforeRepositoryPaging(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	telemetry := NewProxyPoolTelemetry(10)
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now, PoolID: 7, EventType: ProxyPoolEventRateLimitSwitch, FromMemberID: 102, StatusCode: http.StatusTooManyRequests, RetryAfterSeconds: 60, DisabledUntil: now.Add(time.Minute)})
	disabledUntil := now.Add(2 * time.Minute)
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{
			{ID: 101, ProxyID: 7, Name: "disabled-only", Status: ProxyPoolMemberStatusActive, Enabled: true, DisabledUntil: &disabledUntil},
			{ID: 102, ProxyID: 7, Name: "limited", Status: ProxyPoolMemberStatusActive, Enabled: true, DisabledUntil: &disabledUntil},
			{ID: 103, ProxyID: 7, Name: "also-disabled", Status: ProxyPoolMemberStatusActive, Enabled: true, DisabledUntil: &disabledUntil},
		},
		total: 3,
	}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, telemetry, &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: "rate_limited"})
	require.NoError(t, err)
	require.Equal(t, int64(1), page.Total)
	require.Len(t, page.Data, 1)
	require.Equal(t, int64(102), page.Data[0].MemberID)
	require.Equal(t, "rate_limited", page.Data[0].ObservabilityStatus)
	require.Equal(t, "rate_limited", page.Data[0].DisplayStatus)
	require.Equal(t, "rate_limited", page.Data[0].DisplayStatusReason)
	require.Equal(t, "rate_limited", memberRepo.lastQuery.Status)
	require.Equal(t, []int64{102}, memberRepo.lastQuery.RuntimeStatusMemberIDs)
}

func TestProxyPoolObservabilityServiceListMembersInUseTotalAndPagingUseRuntimeSet(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	telemetry := NewProxyPoolTelemetry(10)
	telemetry.BeginUse(7, 101, now)
	telemetry.BeginUse(7, 103, now)
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{
			{ID: 101, ProxyID: 7, Name: "in-use-a", Status: ProxyPoolMemberStatusActive, Enabled: true},
			{ID: 102, ProxyID: 7, Name: "idle", Status: ProxyPoolMemberStatusActive, Enabled: true},
			{ID: 103, ProxyID: 7, Name: "in-use-b", Status: ProxyPoolMemberStatusActive, Enabled: true},
		},
		total: 3,
	}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, telemetry, &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: "in_use", Page: 2, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, int64(2), page.Total)
	require.Len(t, page.Data, 1)
	require.Equal(t, int64(103), page.Data[0].MemberID)
	require.Equal(t, 1, page.Data[0].InUse)
	require.Equal(t, "in_use", page.Data[0].ObservabilityStatus)
	require.Equal(t, []int64{101, 103}, memberRepo.lastQuery.MemberIDs)
}

func TestProxyPoolObservabilityServiceListMembersInUseExcludesLimitedMembers(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	telemetry := NewProxyPoolTelemetry(10)
	telemetry.BeginUse(7, 101, now)
	telemetry.BeginUse(7, 102, now)
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now, PoolID: 7, EventType: ProxyPoolEventRateLimitSwitch, FromMemberID: 102, StatusCode: http.StatusTooManyRequests, RetryAfterSeconds: 60, DisabledUntil: now.Add(time.Minute)})
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{
			{ID: 101, ProxyID: 7, Name: "in-use", Status: ProxyPoolMemberStatusActive, Enabled: true},
			{ID: 102, ProxyID: 7, Name: "limited-and-in-use", Status: ProxyPoolMemberStatusActive, Enabled: true},
		},
		total: 2,
	}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, telemetry, &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: "in_use"})
	require.NoError(t, err)
	require.Equal(t, int64(1), page.Total)
	require.Len(t, page.Data, 1)
	require.Equal(t, int64(101), page.Data[0].MemberID)
	require.Equal(t, "in_use", page.Data[0].ObservabilityStatus)
	require.Equal(t, []int64{101}, memberRepo.lastQuery.MemberIDs)
}

func TestProxyPoolObservabilityServiceListMembersRuntimeEmptySetShortCircuits(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{{ID: 101, ProxyID: 7, Name: "db-row", Status: ProxyPoolMemberStatusActive, Enabled: true}},
		total:       1,
	}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, NewProxyPoolTelemetry(10), &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: "in_use"})
	require.NoError(t, err)
	require.Equal(t, int64(0), page.Total)
	require.Empty(t, page.Data)
	require.Zero(t, memberRepo.pageCalls)
}

func TestProxyPoolObservabilityServiceListMembersLastFailureSortKeepsRepositoryPagination(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	telemetry := NewProxyPoolTelemetry(10)
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now.Add(-time.Hour), PoolID: 7, FromMemberID: 101, StatusCode: http.StatusInternalServerError})
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now.Add(-time.Minute), PoolID: 7, FromMemberID: 102, StatusCode: http.StatusTooManyRequests})
	checkedLate := now
	checkedEarly := now.Add(-24 * time.Hour)
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{
			{ID: 101, ProxyID: 7, Name: "older-runtime-failure", Status: ProxyPoolMemberStatusActive, Enabled: true, LastCheckedAt: &checkedLate},
			{ID: 102, ProxyID: 7, Name: "newer-runtime-failure", Status: ProxyPoolMemberStatusActive, Enabled: true, LastCheckedAt: &checkedEarly},
		},
		total: 2,
	}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, telemetry, &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, SortBy: "last_failure_at", SortOrder: "desc", Page: 1, PageSize: 1})
	require.NoError(t, err)
	require.Equal(t, int64(2), page.Total)
	require.Len(t, page.Data, 1)
	require.Equal(t, int64(101), page.Data[0].MemberID)
	require.Equal(t, "last_failure_at", memberRepo.lastQuery.SortBy)
	require.Zero(t, memberRepo.fullListCalls)
}

func TestProxyPoolObservabilityRuntimeSortValuesSupportsUsageColumns(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)
	runtime := map[int64]ProxyPoolMemberRuntimeState{
		101: {InUse: 2, TotalSelections: 9, LastSelectedAt: now.Add(-time.Minute), LastFailureAt: now.Add(-3 * time.Minute)},
		102: {InUse: 0, TotalSelections: 3, LastSelectedAt: now.Add(-2 * time.Minute)},
	}

	ids, values := proxyPoolObservabilityRuntimeSortValues(runtime, "total_selections")
	require.Equal(t, []int64{101, 102}, ids)
	require.Equal(t, []int64{9, 3}, values)

	ids, values = proxyPoolObservabilityRuntimeSortValues(runtime, "last_selected_at")
	require.Equal(t, []int64{101, 102}, ids)
	require.Equal(t, []int64{now.Add(-time.Minute).UnixNano(), now.Add(-2 * time.Minute).UnixNano()}, values)

	ids, values = proxyPoolObservabilityRuntimeSortValues(runtime, "last_failure_at")
	require.Equal(t, []int64{101, 102}, ids)
	require.Equal(t, []int64{now.Add(-3 * time.Minute).UnixNano(), 0}, values)
}

func TestProxyPoolObservabilityServiceListMembersPassesRuntimeSortValues(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	telemetry := NewProxyPoolTelemetry(10)
	telemetry.BeginUse(7, 102, now)
	telemetry.BeginUse(7, 102, now)
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now.Add(-time.Minute), PoolID: 7, FromMemberID: 101, StatusCode: http.StatusInternalServerError})
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{{ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true}},
		total:       1,
	}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, telemetry, &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.now = func() time.Time { return now }

	_, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, SortBy: "in_use", SortOrder: "desc"})
	require.NoError(t, err)
	require.Equal(t, []int64{101, 102}, memberRepo.lastQuery.RuntimeSortMemberIDs)
	require.Equal(t, []int64{0, 2}, memberRepo.lastQuery.RuntimeSortValues)
	require.Zero(t, memberRepo.fullListCalls)

	_, err = svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, SortBy: "last_failure_at", SortOrder: "desc"})
	require.NoError(t, err)
	require.Equal(t, []int64{101, 102}, memberRepo.lastQuery.RuntimeSortMemberIDs)
	require.Equal(t, []int64{now.Add(-time.Minute).UnixNano(), 0}, memberRepo.lastQuery.RuntimeSortValues)
	require.Zero(t, memberRepo.fullListCalls)
}

func TestProxyPoolObservabilityServiceListMembersMergesAssignmentSnapshotAndLabels(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)
	telemetry := NewProxyPoolTelemetry(10)
	for range 3 {
		telemetry.BeginUse(7, 101, now)
	}
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now.Add(-time.Minute), PoolID: 7, FromMemberID: 101, ToMemberID: 102, StatusCode: http.StatusTooManyRequests})
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now.Add(-2 * time.Minute), PoolID: 7, MemberID: 101, EventType: ProxyPoolEventRateLimitSwitch, StatusCode: http.StatusTooManyRequests, RetryAfterSeconds: 45, DisabledUntil: now.Add(45 * time.Second)})
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now.Add(-3 * time.Minute), PoolID: 7, ToMemberID: 102, StatusCode: http.StatusInternalServerError})
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{
			{ID: 101, ProxyID: 7, Name: "assigned-limited", RawURL: "http://raw.example:8080", NormalizedURL: "http://user:pass@1.2.3.4:8080", Status: ProxyPoolMemberStatusActive, Enabled: true},
			{ID: 102, ProxyID: 7, Name: "idle", RawURL: "1.2.3.4:8080", Status: ProxyPoolMemberStatusActive, Enabled: true},
		},
		total: 2,
	}
	resolver := NewProxyResolver(memberRepo)
	resolver.telemetry = telemetry
	resolver.selector.now = func() time.Time { return now }
	resolver.selector.assignments["7:209"] = proxyPoolAssignment{PoolID: 7, AccountID: 209, MemberID: 101, Updated: now}
	svc := NewProxyPoolObservabilityService(&proxyPoolObservabilityProxyRepoStub{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: ProxyProtocolPool}}}, memberRepo, resolver)
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7})
	require.NoError(t, err)
	require.Len(t, page.Data, 2)
	require.Equal(t, "1.2.3.4", page.Data[0].DisplayAddress)
	require.Equal(t, int64(209), page.Data[0].AssignedAccountID)
	require.Equal(t, "限流(45s)", page.Data[0].StatusLabel)
	require.Equal(t, "使用中(3)", page.Data[0].CurrentStateLabel)
	require.Equal(t, int64(2), page.Data[0].RecentSwitchCount)
	require.Equal(t, "1.2.3.4", page.Data[1].DisplayAddress)
	require.Equal(t, "有效", page.Data[1].StatusLabel)
	require.Equal(t, "空闲", page.Data[1].CurrentStateLabel)
	require.Equal(t, int64(2), page.Data[1].RecentSwitchCount)
}

func TestProxyPoolObservabilityServiceGetMemberDetailFiltersLogsAndClampsLimit(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)
	telemetry := NewProxyPoolTelemetry(10)
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now, PoolID: 7, MemberID: 101, Reason: "member"})
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now.Add(time.Second), PoolID: 7, FromMemberID: 101, Reason: "from"})
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now.Add(2 * time.Second), PoolID: 7, ToMemberID: 101, Reason: "to"})
	telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now.Add(3 * time.Second), PoolID: 7, FromMemberID: 102, Reason: "other"})
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{{ID: 101, ProxyID: 7, RawURL: "socks5://user:pass@proxy.example.com:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}},
		total:       1,
	}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, telemetry, &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.now = func() time.Time { return now }

	detail, err := svc.GetMemberDetail(context.Background(), 7, 101, 999)
	require.NoError(t, err)
	require.Equal(t, int64(101), detail.Member.MemberID)
	require.Equal(t, "proxy.example.com", detail.Member.DisplayAddress)
	require.Equal(t, 500, detail.Logs.Limit)
	require.Len(t, detail.Logs.Items, 3)
	require.Equal(t, []string{"to", "from", "member"}, []string{detail.Logs.Items[0].Reason, detail.Logs.Items[1].Reason, detail.Logs.Items[2].Reason})
}

func TestProxyPoolObservabilityServiceListLogsClampsLimit(t *testing.T) {
	t.Parallel()

	telemetry := NewProxyPoolTelemetry(DefaultProxyPoolSwitchLogCapacity)
	for i := 0; i < 550; i++ {
		telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{PoolID: 7})
	}
	svc := newProxyPoolObservabilityServiceForTest(&proxyPoolObservabilityMemberRepoStub{}, telemetry, &Proxy{ID: 7, Protocol: ProxyProtocolPool})

	page, err := svc.ListLogs(context.Background(), 7, 999)
	require.NoError(t, err)
	require.Equal(t, 500, page.Limit)
	require.Equal(t, 1000, page.Capacity)
	require.Len(t, page.Items, 500)
}
