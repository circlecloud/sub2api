package service

import (
	"context"
	"encoding/json"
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
func (r *proxyPoolObservabilityMemberRepoStub) ListMembersByProxyIDPage(ctx context.Context, input ProxyPoolMemberPageQuery) ([]ProxyPoolMember, int64, error) {
	r.pageCalls++
	r.lastQuery = input
	r.queries = append(r.queries, input)
	allowed := make(map[int64]struct{}, len(input.MemberIDs))
	for _, id := range input.MemberIDs {
		allowed[id] = struct{}{}
	}
	excluded := make(map[int64]struct{}, len(input.ExcludeMemberIDs))
	for _, id := range input.ExcludeMemberIDs {
		excluded[id] = struct{}{}
	}
	runtimeStatus := make(map[int64]struct{}, len(input.RuntimeStatusMemberIDs))
	for _, id := range input.RuntimeStatusMemberIDs {
		runtimeStatus[id] = struct{}{}
	}
	members := make([]ProxyPoolMember, 0, len(r.pageMembers))
	for _, member := range r.pageMembers {
		if member.ProxyID != input.PoolID || member.DeletedAt != nil {
			continue
		}
		if len(allowed) > 0 {
			if _, ok := allowed[member.ID]; !ok {
				continue
			}
		}
		if _, ok := excluded[member.ID]; ok {
			continue
		}
		active := member.Status == ProxyPoolMemberStatusActive && member.Enabled
		persistedRateLimited := active && member.DisabledUntil != nil && member.DisabledUntil.After(input.Now) && member.LastError != nil && *member.LastError == "upstream status 429"
		persistedUnreachable := active && !persistedRateLimited && (member.LastError != nil || member.DisabledUntil != nil && member.DisabledUntil.After(input.Now))
		_, runtimeMatch := runtimeStatus[member.ID]
		matches := input.Status == "" || input.Status == ProxyPoolObservabilityStatusAll
		switch input.Status {
		case ProxyPoolObservabilityStatusEnabled:
			matches = active && !persistedRateLimited && !persistedUnreachable
		case ProxyPoolObservabilityStatusDisabled:
			matches = !active
		case ProxyPoolObservabilityStatusRateLimited:
			matches = runtimeMatch || persistedRateLimited
		case ProxyPoolObservabilityStatusUnreachable:
			matches = runtimeMatch || persistedUnreachable
		case ProxyPoolObservabilityStatusInUse:
			matches = len(allowed) > 0
		}
		if matches {
			members = append(members, member)
		}
	}
	total := r.total
	if input.Status != "" && input.Status != ProxyPoolObservabilityStatusAll || len(input.MemberIDs) > 0 || len(input.ExcludeMemberIDs) > 0 || len(input.RuntimeStatusMemberIDs) > 0 {
		total = int64(len(members))
	}
	start := (input.Page - 1) * input.PageSize
	if start >= len(members) {
		members = []ProxyPoolMember{}
	} else {
		end := start + input.PageSize
		if end > len(members) {
			end = len(members)
		}
		members = members[start:end]
	}
	return members, total, r.err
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

type proxyPoolObservabilityGeoCacheStub struct {
	geos               map[int64]ProxyPoolMemberGeo
	err                error
	requestedMemberIDs []int64
	setPoolID          int64
	setMemberID        int64
	setGeo             ProxyPoolMemberGeo
	setTTL             time.Duration
}

func (c *proxyPoolObservabilityGeoCacheStub) SetMemberGeo(ctx context.Context, poolID, memberID int64, geo ProxyPoolMemberGeo, ttl time.Duration) error {
	c.setPoolID = poolID
	c.setMemberID = memberID
	c.setGeo = geo
	c.setTTL = ttl
	return c.err
}
func (c *proxyPoolObservabilityGeoCacheStub) GetMemberGeos(ctx context.Context, poolID int64, memberIDs []int64) (map[int64]ProxyPoolMemberGeo, error) {
	c.requestedMemberIDs = append([]int64(nil), memberIDs...)
	return c.geos, c.err
}

type proxyPoolObservabilityProberStub struct {
	exitInfo *ProxyExitInfo
	latency  int64
	err      error
	urls     []string
}

func (p *proxyPoolObservabilityProberStub) ProbeProxy(ctx context.Context, proxyURL string) (*ProxyExitInfo, int64, error) {
	p.urls = append(p.urls, proxyURL)
	return p.exitInfo, p.latency, p.err
}

type proxyPoolObservabilityQualityCacheStub struct {
	qualities       map[int64]ProxyQualityCheckResult
	getErr          error
	setErr          error
	deleteErr       error
	setPoolID       int64
	setMemberID     int64
	setReport       *ProxyQualityCheckResult
	setTTL          time.Duration
	deletedPoolID   int64
	deletedMemberID int64
}

func (c *proxyPoolObservabilityQualityCacheStub) SetMemberQuality(ctx context.Context, poolID, memberID int64, report *ProxyQualityCheckResult, ttl time.Duration) error {
	c.setPoolID = poolID
	c.setMemberID = memberID
	c.setTTL = ttl
	if report != nil {
		copy := *report
		copy.Items = append([]ProxyQualityCheckItem(nil), report.Items...)
		c.setReport = &copy
	}
	return c.setErr
}

func (c *proxyPoolObservabilityQualityCacheStub) GetMemberQualities(ctx context.Context, poolID int64, memberIDs []int64) (map[int64]ProxyQualityCheckResult, error) {
	return c.qualities, c.getErr
}

func (c *proxyPoolObservabilityQualityCacheStub) DeleteMemberQuality(ctx context.Context, poolID, memberID int64) error {
	c.deletedPoolID = poolID
	c.deletedMemberID = memberID
	return c.deleteErr
}

type proxyPoolObservabilityAdminMemberRepoStub struct {
	*proxyPoolObservabilityMemberRepoStub
	softDeleteErr error
	deletedPoolID int64
	deletedMember int64
	probeSuccess  []ProxyPoolMemberProbeSuccessInput
	probeFailure  []ProxyPoolMemberProbeFailureInput
}

func (r *proxyPoolObservabilityAdminMemberRepoStub) SoftDeleteProxyPoolMember(ctx context.Context, poolID, memberID int64) error {
	r.deletedPoolID = poolID
	r.deletedMember = memberID
	return r.softDeleteErr
}

func (r *proxyPoolObservabilityAdminMemberRepoStub) ListPersistedReadyMembers(ctx context.Context, input ProxyPoolPersistedReadyQuery) ([]ProxyPoolMember, error) {
	return nil, nil
}

func (r *proxyPoolObservabilityAdminMemberRepoStub) ListCandidateProbeMembers(ctx context.Context, input ProxyPoolCandidateProbeQuery) ([]ProxyPoolMember, error) {
	return nil, nil
}

func (r *proxyPoolObservabilityAdminMemberRepoStub) RecordProxyPoolMemberProbeSuccess(ctx context.Context, input ProxyPoolMemberProbeSuccessInput) error {
	r.probeSuccess = append(r.probeSuccess, input)
	return nil
}

func (r *proxyPoolObservabilityAdminMemberRepoStub) RecordProxyPoolMemberProbeFailure(ctx context.Context, input ProxyPoolMemberProbeFailureInput) error {
	r.probeFailure = append(r.probeFailure, input)
	return nil
}

type proxyPoolObservabilityCandidateSourceStub struct {
	removedPoolID   int64
	removedMemberID int64
}

func (s *proxyPoolObservabilityCandidateSourceStub) ReadyMembers(ctx context.Context, proxy *Proxy, now time.Time) ([]ProxyPoolMember, error) {
	return nil, nil
}
func (s *proxyPoolObservabilityCandidateSourceStub) ReportMemberFailure(poolID, memberID int64, disabledUntil time.Time) {
}
func (s *proxyPoolObservabilityCandidateSourceStub) ReportMemberSuccess(poolID, memberID int64) {}
func (s *proxyPoolObservabilityCandidateSourceStub) RemoveMember(poolID, memberID int64) {
	s.removedPoolID = poolID
	s.removedMemberID = memberID
}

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

func TestProxyPoolObservabilityServiceGetMemberGeosValidatesPoolMembershipBeforeCacheRead(t *testing.T) {
	t.Parallel()

	checkedAt := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	deletedAt := checkedAt.Add(-time.Hour)
	memberRepo := &proxyPoolObservabilityMemberRepoStub{pageMembers: []ProxyPoolMember{
		{ID: 102, ProxyID: 7},
		{ID: 103, ProxyID: 8},
		{ID: 104, ProxyID: 7, DeletedAt: &deletedAt},
	}}
	resolver := NewProxyResolver(memberRepo)
	geoCache := &proxyPoolObservabilityGeoCacheStub{geos: map[int64]ProxyPoolMemberGeo{
		102: {MemberID: 102, ExitIP: "198.51.100.2", CountryCode: "US"},
		103: {MemberID: 103, ExitIP: "203.0.113.3", CountryCode: "JP", GeoCheckedAt: &checkedAt},
		104: {MemberID: 104, ExitIP: "203.0.113.4", CountryCode: "DE"},
		999: {MemberID: 999, ExitIP: "203.0.113.9", CountryCode: "GB"},
	}}
	resolver.memberGeoCache = geoCache
	svc := NewProxyPoolObservabilityService(&proxyPoolObservabilityProxyRepoStub{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: ProxyProtocolPool}}}, memberRepo, resolver)

	geos, err := svc.GetMemberGeos(context.Background(), 7, []int64{103, 102, 999, 104, 102})
	require.NoError(t, err)
	require.Equal(t, []ProxyPoolMemberGeo{{MemberID: 102, ExitIP: "198.51.100.2", CountryCode: "US"}}, geos)
	require.Equal(t, []int64{102}, geoCache.requestedMemberIDs)
	require.Equal(t, []int64{103, 102, 999, 104}, memberRepo.lastQuery.MemberIDs)
	require.Equal(t, 4, memberRepo.lastQuery.PageSize)
	require.Zero(t, memberRepo.fullListCalls)
}

func TestProxyPoolObservabilityServiceGetMemberGeosDegradesCacheErrorsToEmpty(t *testing.T) {
	t.Parallel()

	memberRepo := &proxyPoolObservabilityMemberRepoStub{pageMembers: []ProxyPoolMember{{ID: 101, ProxyID: 7}}}
	resolver := NewProxyResolver(memberRepo)
	resolver.memberGeoCache = &proxyPoolObservabilityGeoCacheStub{err: errors.New("redis unavailable")}
	svc := NewProxyPoolObservabilityService(&proxyPoolObservabilityProxyRepoStub{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: ProxyProtocolPool}}}, memberRepo, resolver)

	geos, err := svc.GetMemberGeos(context.Background(), 7, []int64{101})
	require.NoError(t, err)
	require.Empty(t, geos)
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

func TestProxyPoolObservabilityServiceListMembersInUseIntersectsCallerMemberIDs(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC)
	telemetry := NewProxyPoolTelemetry(10)
	telemetry.BeginUse(7, 101, now)
	telemetry.BeginUse(7, 103, now)
	memberRepo := &proxyPoolObservabilityMemberRepoStub{pageMembers: []ProxyPoolMember{
		{ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 103, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, telemetry, &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: "in_use", MemberIDs: []int64{102, 103, 103}})
	require.NoError(t, err)
	require.Equal(t, int64(1), page.Total)
	require.Len(t, page.Data, 1)
	require.Equal(t, int64(103), page.Data[0].MemberID)
	require.Equal(t, []int64{103}, memberRepo.lastQuery.MemberIDs)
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

func TestProxyPoolObservabilityServiceRateLimitedMemberKeepsConnectivityLatencySuccessful(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC)
	disabledUntil := now.Add(time.Minute)
	legacyError := "probe failed after HTTP 429 response"
	legacyLatency := 999
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{{
			ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true,
			DisabledUntil: &disabledUntil, LastError: &legacyError, LatencyMs: &legacyLatency,
		}},
		total: 1,
	}
	cache := &proxyPoolMemberObservabilityCacheStub{
		connectivity: map[int64]ProxyPoolMemberConnectivityState{101: {
			Status: ProxyPoolMemberConnectivityReachable, LatencyMs: 20, CheckedAt: now.Add(-time.Second),
		}},
		upstream: map[int64]ProxyPoolMemberUpstreamState{101: {
			Status: ProxyPoolMemberUpstreamRateLimited, StatusCode: http.StatusTooManyRequests,
			Error: "quota exhausted", ObservedAt: now, DisabledUntil: &disabledUntil, RetryAfterSeconds: 60,
		}},
	}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, NewProxyPoolTelemetry(10), &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.memberObservabilityCache = cache
	svc.now = func() time.Time { return now }

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: ProxyPoolObservabilityStatusAll})
	require.NoError(t, err)
	require.Len(t, page.Data, 1)
	member := page.Data[0]
	require.Equal(t, ProxyPoolObservabilityStatusRateLimited, member.ObservabilityStatus)
	require.Equal(t, "rate_limited", member.DisplayStatusReason)
	require.Equal(t, ProxyPoolMemberConnectivityReachable, member.ConnectivityStatus)
	require.Equal(t, ProxyPoolMemberUpstreamRateLimited, member.UpstreamStatus)
	require.Equal(t, http.StatusTooManyRequests, member.UpstreamStatusCode)
	require.NotNil(t, member.LastError)
	require.Equal(t, "quota exhausted", *member.LastError)
	require.Equal(t, "success", member.LatencyStatus)
	require.Equal(t, "Proxy is accessible", member.LatencyMessage)
	require.NotNil(t, member.LatencyMs)
	require.Equal(t, 20, *member.LatencyMs)
}

func TestProxyPoolObservabilityCacheOnly429DoesNotOverrideSchedulingDisplayStatus(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)
	member := ProxyPoolMember{ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true}
	item := proxyPoolObservabilityMemberFromService(member, ProxyPoolMemberRuntimeState{}, now, proxyPoolMemberCachedObservability{
		hasUpstream: true,
		upstream: ProxyPoolMemberUpstreamState{
			Status: ProxyPoolMemberUpstreamRateLimited, StatusCode: http.StatusTooManyRequests, ObservedAt: now,
		},
	})

	require.Equal(t, ProxyPoolObservabilityStatusEnabled, item.DisplayStatus)
	require.Empty(t, item.DisplayStatusReason)
	require.Equal(t, ProxyPoolMemberUpstreamRateLimited, item.UpstreamStatus)
	require.Equal(t, http.StatusTooManyRequests, item.UpstreamStatusCode)
	require.Nil(t, item.DisabledUntil)
}

func TestProxyPoolObservabilityCacheOnly429FiltersAndSummaryFollowSchedulingState(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		counts:      ProxyPoolMemberCounts{Total: 1},
		pageMembers: []ProxyPoolMember{{ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true}},
		total:       1,
	}
	cache := &proxyPoolMemberObservabilityCacheStub{upstream: map[int64]ProxyPoolMemberUpstreamState{101: {
		Status: ProxyPoolMemberUpstreamRateLimited, StatusCode: http.StatusTooManyRequests, Error: "upstream status 429", ObservedAt: now,
	}}}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, NewProxyPoolTelemetry(10), &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.memberObservabilityCache = cache
	svc.now = func() time.Time { return now }

	enabled, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: ProxyPoolObservabilityStatusEnabled})
	require.NoError(t, err)
	require.Equal(t, int64(1), enabled.Total)
	require.Len(t, enabled.Data, 1)
	require.Equal(t, ProxyPoolObservabilityStatusEnabled, enabled.Data[0].DisplayStatus)
	require.Equal(t, ProxyPoolMemberUpstreamRateLimited, enabled.Data[0].UpstreamStatus)
	require.Equal(t, http.StatusTooManyRequests, enabled.Data[0].UpstreamStatusCode)

	limited, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: ProxyPoolObservabilityStatusRateLimited})
	require.NoError(t, err)
	require.Zero(t, limited.Total)
	require.Empty(t, limited.Data)

	snapshot, err := svc.GetSnapshot(context.Background(), 7)
	require.NoError(t, err)
	require.Equal(t, int64(1), snapshot.Summary.EnabledCount)
	require.Zero(t, snapshot.Summary.RateLimitedCount)
}

func TestProxyPoolObservabilityMemberLatencyUsesOnlyConnectivityState(t *testing.T) {
	t.Parallel()

	legacyError := "upstream status 429 timeout"
	legacyLatency := 999
	base := ProxyPoolMember{
		ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true,
		LastError: &legacyError, LatencyMs: &legacyLatency,
	}
	now := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC)

	missing := proxyPoolObservabilityMemberFromService(base, ProxyPoolMemberRuntimeState{}, now)
	require.Empty(t, missing.LatencyStatus)
	require.Empty(t, missing.LatencyMessage)
	require.Nil(t, missing.LatencyMs)

	reachable := proxyPoolObservabilityMemberFromService(base, ProxyPoolMemberRuntimeState{}, now, proxyPoolMemberCachedObservability{
		hasConnectivity: true,
		connectivity: ProxyPoolMemberConnectivityState{
			Status: ProxyPoolMemberConnectivityReachable, LatencyMs: 20, CheckedAt: now,
		},
	})
	require.Equal(t, "success", reachable.LatencyStatus)
	require.Equal(t, "Proxy is accessible", reachable.LatencyMessage)
	require.NotNil(t, reachable.LatencyMs)
	require.Equal(t, 20, *reachable.LatencyMs)

	unreachable := proxyPoolObservabilityMemberFromService(base, ProxyPoolMemberRuntimeState{}, now, proxyPoolMemberCachedObservability{
		hasConnectivity: true,
		connectivity: ProxyPoolMemberConnectivityState{
			Status: ProxyPoolMemberConnectivityUnreachable, Error: "probe failed after HTTP 429 response", CheckedAt: now,
		},
	})
	require.Equal(t, "failed", unreachable.LatencyStatus)
	require.Equal(t, "probe failed after HTTP 429 response", unreachable.LatencyMessage)
	require.Nil(t, unreachable.LatencyMs)
}

func TestProxyPoolObservabilityServiceCacheReadErrorsDegradeToNoLatencyData(t *testing.T) {
	t.Parallel()

	legacyError := "upstream status 503"
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		pageMembers: []ProxyPoolMember{{ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true, LastError: &legacyError}},
		total:       1,
	}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, NewProxyPoolTelemetry(10), &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.memberObservabilityCache = &proxyPoolMemberObservabilityCacheStub{getErr: errors.New("redis unavailable")}

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: ProxyPoolObservabilityStatusAll})
	require.NoError(t, err)
	require.Len(t, page.Data, 1)
	require.Nil(t, page.Data[0].LatencyMs)
	require.Empty(t, page.Data[0].LatencyStatus)
	require.Empty(t, page.Data[0].ConnectivityStatus)
	require.Empty(t, page.Data[0].UpstreamStatus)
}

func TestProxyPoolObservabilityServiceExpired429AwaitsProbeInListsAndSummary(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC)
	disabledUntil := now.Add(-time.Minute)
	lastError := "upstream status 429"
	latency := 20
	memberRepo := &proxyPoolObservabilityMemberRepoStub{
		counts: ProxyPoolMemberCounts{Total: 1},
		pageMembers: []ProxyPoolMember{{
			ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true,
			DisabledUntil: &disabledUntil, LastError: &lastError, LatencyMs: &latency,
		}},
	}
	svc := newProxyPoolObservabilityServiceForTest(memberRepo, NewProxyPoolTelemetry(10), &Proxy{ID: 7, Protocol: ProxyProtocolPool})
	svc.now = func() time.Time { return now }

	all, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: "all"})
	require.NoError(t, err)
	require.Len(t, all.Data, 1)
	require.Equal(t, ProxyPoolObservabilityStatusUnreachable, all.Data[0].ObservabilityStatus)
	require.Equal(t, "awaiting_probe", all.Data[0].DisplayStatusReason)
	require.Empty(t, all.Data[0].LatencyStatus)
	require.Empty(t, all.Data[0].LatencyMessage)
	require.Nil(t, all.Data[0].LatencyMs)

	for _, status := range []string{ProxyPoolObservabilityStatusEnabled, ProxyPoolObservabilityStatusRateLimited} {
		page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: status})
		require.NoError(t, err)
		require.Empty(t, page.Data)
		require.Zero(t, page.Total)
	}
	unreachable, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7, Status: ProxyPoolObservabilityStatusUnreachable})
	require.NoError(t, err)
	require.Len(t, unreachable.Data, 1)
	require.Equal(t, int64(1), unreachable.Total)

	snapshot, err := svc.GetSnapshot(context.Background(), 7)
	require.NoError(t, err)
	require.Zero(t, snapshot.Summary.EnabledCount)
	require.Zero(t, snapshot.Summary.RateLimitedCount)
	require.Equal(t, int64(1), snapshot.Summary.UnreachableCount)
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

func TestProxyPoolObservabilityServiceTestMemberWritesConnectivityWithoutChangingSchedulingState(t *testing.T) {
	t.Parallel()

	disabledUntil := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	lastError := "upstream status 429"
	baseRepo := &proxyPoolObservabilityMemberRepoStub{pageMembers: []ProxyPoolMember{{
		ID: 101, ProxyID: 7, NormalizedURL: "socks5h://proxy.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true,
		DisabledUntil: &disabledUntil, LastError: &lastError, ConsecutiveFailures: 3,
	}}}
	memberRepo := &proxyPoolObservabilityAdminMemberRepoStub{proxyPoolObservabilityMemberRepoStub: baseRepo}
	cache := &proxyPoolMemberObservabilityCacheStub{}
	resolver := NewProxyResolverWithObservabilityCache(baseRepo, nil, nil, cache)
	geoCache := &proxyPoolObservabilityGeoCacheStub{}
	resolver.memberGeoCache = geoCache
	candidate := &proxyPoolObservabilityCandidateSourceStub{}
	resolver.WithCandidateSource(candidate)
	prober := &proxyPoolObservabilityProberStub{exitInfo: &ProxyExitInfo{IP: "203.0.113.8", City: "Seattle", Region: "Washington", Country: "United States", CountryCode: "US"}, latency: 23}
	svc := newProxyPoolObservabilityService(&proxyPoolObservabilityProxyRepoStub{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: ProxyProtocolPool}}}, memberRepo, resolver, prober, nil, cache)
	t.Cleanup(resolver.Stop)

	result, err := svc.TestMember(context.Background(), 7, 101)
	require.NoError(t, err)
	require.True(t, result.Success)
	require.Equal(t, int64(23), result.LatencyMs)
	require.Equal(t, "203.0.113.8", result.IPAddress)
	require.Equal(t, []string{"socks5h://proxy.example:1080"}, prober.urls)
	require.Empty(t, memberRepo.probeSuccess)
	require.Empty(t, memberRepo.probeFailure)
	require.Zero(t, geoCache.setPoolID)
	require.Zero(t, candidate.removedPoolID)
	require.Equal(t, disabledUntil, *baseRepo.pageMembers[0].DisabledUntil)
	require.Equal(t, 3, baseRepo.pageMembers[0].ConsecutiveFailures)
	require.Eventually(t, func() bool { return len(cache.ConnectivityWrites()) == 1 }, time.Second, time.Millisecond)
	writes := cache.ConnectivityWrites()
	require.Equal(t, ProxyPoolMemberConnectivityReachable, writes[0].state.Status)
	require.Equal(t, 23, writes[0].state.LatencyMs)
}

func TestProxyPoolObservabilityServiceTestMemberFailureDoesNotPersistOrChangeResolverState(t *testing.T) {
	t.Parallel()

	disabledUntil := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	lastError := "upstream status 429"
	baseRepo := &proxyPoolObservabilityMemberRepoStub{pageMembers: []ProxyPoolMember{{
		ID: 101, ProxyID: 7, NormalizedURL: "socks5h://proxy.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true,
		DisabledUntil: &disabledUntil, LastError: &lastError, ConsecutiveFailures: 3,
	}}}
	memberRepo := &proxyPoolObservabilityAdminMemberRepoStub{proxyPoolObservabilityMemberRepoStub: baseRepo}
	cache := &proxyPoolMemberObservabilityCacheStub{setErr: errors.New("redis unavailable")}
	resolver := NewProxyResolverWithObservabilityCache(baseRepo, nil, nil, cache)
	resolver.telemetry.RecordEvent(ProxyPoolSwitchLogEntry{CreatedAt: time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC), PoolID: 7, MemberID: 101, EventType: ProxyPoolEventRateLimitSwitch, StatusCode: http.StatusTooManyRequests, DisabledUntil: disabledUntil})
	before := resolver.telemetry.MemberRuntime(7, 101)
	prober := &proxyPoolObservabilityProberStub{latency: 17, err: errors.New("dial timeout")}
	svc := newProxyPoolObservabilityService(&proxyPoolObservabilityProxyRepoStub{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: ProxyProtocolPool}}}, memberRepo, resolver, prober, nil, cache)
	t.Cleanup(resolver.Stop)

	result, err := svc.TestMember(context.Background(), 7, 101)
	require.NoError(t, err)
	require.False(t, result.Success)
	require.Equal(t, "dial timeout", result.Message)
	require.Empty(t, memberRepo.probeSuccess)
	require.Empty(t, memberRepo.probeFailure)
	require.Equal(t, before, resolver.telemetry.MemberRuntime(7, 101))
	require.Equal(t, disabledUntil, *baseRepo.pageMembers[0].DisabledUntil)
	require.Equal(t, 3, baseRepo.pageMembers[0].ConsecutiveFailures)
	require.Eventually(t, func() bool { return len(cache.ConnectivityWrites()) == 1 }, time.Second, time.Millisecond)
	writes := cache.ConnectivityWrites()
	require.Equal(t, ProxyPoolMemberConnectivityUnreachable, writes[0].state.Status)
	require.Equal(t, "dial timeout", writes[0].state.Error)
}

func TestProxyPoolObservabilityServiceCheckMemberQualityCachesCompleteFailureReportBestEffort(t *testing.T) {
	t.Parallel()

	const (
		proxyUsername = "quality-user"
		proxyPassword = "quality-secret"
		proxyURL      = "http://quality-user:quality-secret@proxy.example:8080"
	)
	baseRepo := &proxyPoolObservabilityMemberRepoStub{pageMembers: []ProxyPoolMember{{ID: 101, ProxyID: 7, NormalizedURL: proxyURL, Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	probeErr := errors.New("proxy connect failed for " + proxyURL + ": dial timeout")
	prober := &proxyPoolObservabilityProberStub{latency: 17, err: probeErr}
	qualityCache := &proxyPoolObservabilityQualityCacheStub{setErr: errors.New("redis unavailable")}
	observabilityCache := &proxyPoolMemberObservabilityCacheStub{}
	resolver := NewProxyResolverWithObservabilityCache(baseRepo, nil, nil, observabilityCache)
	svc := newProxyPoolObservabilityService(&proxyPoolObservabilityProxyRepoStub{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: ProxyProtocolPool}}}, baseRepo, resolver, prober, qualityCache, observabilityCache)
	t.Cleanup(resolver.Stop)

	result, err := svc.CheckMemberQuality(context.Background(), 7, 101)
	require.NoError(t, err)
	require.Equal(t, int64(7), result.ProxyID)
	require.Equal(t, 1, result.FailedCount)
	require.Len(t, result.Items, 1)
	require.Equal(t, "base_connectivity", result.Items[0].Target)
	require.Equal(t, "fail", result.Items[0].Status)
	require.Equal(t, int64(17), result.Items[0].LatencyMs)
	require.Equal(t, "代理出口连通检测失败", result.Items[0].Message)
	require.Equal(t, []string{proxyURL}, prober.urls)
	require.Equal(t, int64(7), qualityCache.setPoolID)
	require.Equal(t, int64(101), qualityCache.setMemberID)
	require.Equal(t, 30*24*time.Hour, DefaultProxyPoolMemberQualityTTL)
	require.Equal(t, 30*24*time.Hour, qualityCache.setTTL)
	require.Equal(t, result, qualityCache.setReport)
	require.Eventually(t, func() bool { return len(observabilityCache.ConnectivityWrites()) == 1 }, time.Second, time.Millisecond)
	writes := observabilityCache.ConnectivityWrites()
	require.Equal(t, ProxyPoolMemberConnectivityUnreachable, writes[0].state.Status)
	require.Equal(t, "代理出口连通检测失败", writes[0].state.Error)
	for _, report := range []any{result, qualityCache.setReport, writes[0].state} {
		payload, err := json.Marshal(report)
		require.NoError(t, err)
		for _, sensitive := range []string{proxyUsername, proxyPassword, proxyURL, probeErr.Error()} {
			require.NotContains(t, string(payload), sensitive)
		}
	}
}

func TestProxyPoolObservabilityServiceListMembersMergesCachedQualityAndIgnoresCacheErrors(t *testing.T) {
	t.Parallel()

	baseRepo := &proxyPoolObservabilityMemberRepoStub{pageMembers: []ProxyPoolMember{{ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true}}, total: 1}
	resolver := NewProxyResolver(baseRepo)
	quality := ProxyQualityCheckResult{ProxyID: 7, Score: 88, Grade: "B", Summary: "healthy", PassedCount: 1, CheckedAt: 1770000000}
	qualityCache := &proxyPoolObservabilityQualityCacheStub{qualities: map[int64]ProxyQualityCheckResult{101: quality}}
	svc := newProxyPoolObservabilityService(&proxyPoolObservabilityProxyRepoStub{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: ProxyProtocolPool}}}, baseRepo, resolver, nil, qualityCache)

	page, err := svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7})
	require.NoError(t, err)
	require.Len(t, page.Data, 1)
	require.Equal(t, "healthy", page.Data[0].QualityStatus)
	require.Equal(t, 88, *page.Data[0].QualityScore)
	require.Equal(t, "B", page.Data[0].QualityGrade)
	require.Equal(t, int64(1770000000), *page.Data[0].QualityChecked)

	qualityCache.getErr = errors.New("redis unavailable")
	page, err = svc.ListMembers(context.Background(), ProxyPoolObservabilityMemberQuery{PoolID: 7})
	require.NoError(t, err)
	require.Len(t, page.Data, 1)
	require.Nil(t, page.Data[0].QualityScore)
}

func TestProxyPoolObservabilityServiceDeleteMemberCleansRuntimeCachesAndRetainsTelemetry(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC)
	baseRepo := &proxyPoolObservabilityMemberRepoStub{pageMembers: []ProxyPoolMember{{ID: 101, ProxyID: 7, NormalizedURL: "http://proxy.example:8080", Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	memberRepo := &proxyPoolObservabilityAdminMemberRepoStub{proxyPoolObservabilityMemberRepoStub: baseRepo}
	observabilityCache := &proxyPoolMemberObservabilityCacheStub{deleteErr: errors.New("redis unavailable")}
	resolver := NewProxyResolverWithObservabilityCache(baseRepo, nil, nil, observabilityCache)
	resolver.cache[7] = proxyPoolAvailableCacheEntry{members: []ProxyPoolMember{{ID: 101, ProxyID: 7}}, loadedAt: now}
	resolver.selector.assignments[stickyAccountKey(7, 55)] = proxyPoolAssignment{PoolID: 7, AccountID: 55, MemberID: 101, Updated: now}
	candidate := &proxyPoolObservabilityCandidateSourceStub{}
	resolver.WithCandidateSource(candidate)
	resolver.telemetry.RecordSwitch(ProxyPoolSwitchLogEntry{CreatedAt: now, PoolID: 7, MemberID: 101, EventType: ProxyPoolEventProbeFailure})
	qualityCache := &proxyPoolObservabilityQualityCacheStub{deleteErr: errors.New("redis unavailable")}
	svc := newProxyPoolObservabilityService(&proxyPoolObservabilityProxyRepoStub{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: ProxyProtocolPool}}}, memberRepo, resolver, nil, qualityCache, observabilityCache)

	err := svc.DeleteMember(context.Background(), 7, 101)
	require.NoError(t, err)
	resolver.Stop()
	require.Equal(t, int64(7), memberRepo.deletedPoolID)
	require.Equal(t, int64(101), memberRepo.deletedMember)
	_, cached := resolver.cache[7]
	require.False(t, cached)
	require.Empty(t, resolver.selector.assignments)
	require.Equal(t, int64(7), candidate.removedPoolID)
	require.Equal(t, int64(101), candidate.removedMemberID)
	require.Equal(t, int64(7), qualityCache.deletedPoolID)
	require.Equal(t, int64(101), qualityCache.deletedMemberID)
	require.Equal(t, []proxyPoolMemberObservabilityDelete{{poolID: 7, memberIDs: []int64{101}}}, observabilityCache.Deletes())
	require.Len(t, resolver.telemetry.Logs(7, 10), 1)
}

func TestProxyPoolObservabilityStatusSwitchIsUnreachableNotRateLimited(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC)
	state := ProxyPoolMemberRuntimeState{LastEventType: ProxyPoolEventStatusSwitch, LastStatusCode: http.StatusBadGateway, LastDisabledUntil: now.Add(time.Minute)}
	member := ProxyPoolMember{ID: 101, ProxyID: 7, Status: ProxyPoolMemberStatusActive, Enabled: true}

	status, reason := proxyPoolObservabilityMemberDisplayStatus(member, state, now)
	require.Equal(t, ProxyPoolObservabilityStatusUnreachable, status)
	require.Equal(t, "network_or_probe_failure", reason)
	require.False(t, proxyPoolRuntimeStateRateLimited(state, now))
	require.True(t, proxyPoolRuntimeStateUnreachable(state, now))
}
