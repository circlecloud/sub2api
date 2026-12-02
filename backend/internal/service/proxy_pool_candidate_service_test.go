package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)


type proxyPoolCandidateProxyRepoStub struct {
	proxies []Proxy
	err     error
	calls   int
}

func (r *proxyPoolCandidateProxyRepoStub) ListActive(ctx context.Context) ([]Proxy, error) {
	r.calls++
	out := append([]Proxy(nil), r.proxies...)
	return out, r.err
}





func (r *proxyPoolCandidateRepoStub) PersistedReadyCallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.persistedReadyCalls
}




func TestProxyPoolCandidateServiceInitializeActivePoolsRefillsEnabledPoolProxies(t *testing.T) {
	now := time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)
	member := ProxyPoolMember{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://startup.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{member}}
	prober := &proxyPoolCandidateProberStub{}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxyRepo := &proxyPoolCandidateProxyRepoStub{proxies: []Proxy{
		{ID: 9, Protocol: ProxyProtocolPool, Status: StatusActive},
		{ID: 10, Protocol: ProxyProtocolPool, Status: StatusActive, PoolCandidateEnabled: false, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300},
		{ID: 11, Protocol: ProxyProtocolHTTP, Status: StatusActive},
	}}

	require.NoError(t, svc.InitializeActivePools(context.Background(), proxyRepo, now))

	require.Equal(t, 1, proxyRepo.calls)
	require.Equal(t, 1, repo.ProbeListCallCount())
	probeQueries := repo.ProbeQueries()
	require.Len(t, probeQueries, 1)
	require.Equal(t, int64(9), probeQueries[0].PoolID)
	require.Equal(t, 1, prober.CallCount())
	state := svc.stateFor(9)
	state.mu.Lock()
	_, ready := state.entries[101]
	lastProxy := state.lastProxy
	entry := state.entries[101]
	entry.ExpiresAt = time.Now().Add(-time.Second)
	state.entries[101] = entry
	state.mu.Unlock()
	require.True(t, ready)
	require.NotNil(t, lastProxy)
	require.True(t, lastProxy.PoolCandidateEnabled)
	require.Equal(t, DefaultProxyPoolCandidateSize, lastProxy.PoolCandidateSize)
	require.Equal(t, DefaultProxyPoolCandidateRefillBelow, lastProxy.PoolCandidateRefillBelow)
	require.Equal(t, DefaultProxyPoolCandidateEntryTTLSeconds, lastProxy.PoolCandidateEntryTTLSeconds)

	svc.maintainPools()

	require.Equal(t, 2, repo.ProbeListCallCount())
	require.Equal(t, 2, prober.CallCount())
	state.mu.Lock()
	maintainedProxy := state.lastProxy
	maintainedEntry := state.entries[101]
	state.mu.Unlock()
	require.NotNil(t, maintainedProxy)
	require.NotSame(t, lastProxy, maintainedProxy)
	require.Equal(t, DefaultProxyPoolCandidateSize, maintainedProxy.PoolCandidateSize)
	require.True(t, maintainedEntry.ExpiresAt.After(time.Now()))
}

func TestProxyPoolCandidateServiceReadyMembersReturnsBeforeBackgroundProbe(t *testing.T) {
	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://slow.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	probeStarted := make(chan struct{})
	prober := &proxyPoolCandidateProberStub{started: probeStarted, block: make(chan struct{})}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300, PoolCandidateProbeTimeoutSeconds: 10, PoolCandidateProbeConcurrency: 1}

	started := time.Now()
	members, err := svc.ReadyMembers(context.Background(), proxy, now)
	elapsed := time.Since(started)

	require.ErrorIs(t, err, ErrNoProxyPoolMembersAvailable)
	require.Empty(t, members)
	require.Less(t, elapsed, 100*time.Millisecond)
	require.Eventually(t, func() bool {
		return repo.PersistedReadyCallCount() >= 1
	}, time.Second, 10*time.Millisecond)
	<-probeStarted
	close(prober.block)
	require.NoError(t, svc.refillPool(context.Background(), proxy, now))
}

func TestProxyPoolCandidateServiceProbeSuccessCachesExitGeoWithoutKeepingItInMemory(t *testing.T) {
	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://geo.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	prober := &proxyPoolCandidateProberStub{exitInfo: &ProxyExitInfo{IP: "203.0.113.9", Country: "Japan", CountryCode: "JP", Region: "Tokyo", City: "Tokyo"}}
	geoCache := &proxyPoolMemberGeoCacheStub{}
	svc := NewProxyPoolCandidateService(repo, prober).WithMemberGeoCache(geoCache)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300, PoolCandidateProbeTimeoutSeconds: 10, PoolCandidateProbeConcurrency: 1}

	require.NoError(t, svc.refillPool(context.Background(), proxy, now))

	require.Equal(t, 1, prober.GeoCallCount())
	require.Len(t, repo.ProbeSuccesses(), 1)
	geoWrites := geoCache.Writes()
	require.Len(t, geoWrites, 1)
	require.Equal(t, "203.0.113.9", geoWrites[0].ExitIP)
	require.Equal(t, "JP", geoWrites[0].CountryCode)
	state := svc.stateFor(9)
	state.mu.Lock()
	entry := state.entries[101]
	state.mu.Unlock()
	require.Empty(t, entry.Member.ExitIP)
	require.Empty(t, entry.Member.CountryCode)
	require.Nil(t, entry.Member.GeoCheckedAt)
}

func TestProxyPoolCandidateServiceStatsReportsWarmPoolState(t *testing.T) {
	now := time.Now().UTC()
	latency := 12
	checkedAt := now.Add(-time.Minute)
	repo := &proxyPoolCandidateRepoStub{persistedReady: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://ready.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, LatencyMs: &latency, LastCheckedAt: &checkedAt}}}
	prober := &proxyPoolCandidateProberStub{}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 4, PoolCandidateRefillBelow: 2, PoolCandidateEntryTTLSeconds: 300, PoolCandidateProbeIntervalSeconds: 40, PoolCandidateProbeTimeoutSeconds: 5, PoolCandidateProbeConcurrency: 3}

	members, err := svc.ReadyMembers(context.Background(), proxy, now)
	require.NoError(t, err)
	require.Len(t, members, 1)
	require.NoError(t, svc.refillPool(context.Background(), proxy, now))
	state := svc.stateFor(proxy.ID)
	state.mu.Lock()
	state.activeProbes = 1
	state.probeFailures[303] = proxyPoolCandidateProbeFailureState{ConsecutiveFailures: 2}
	state.probeFailures[404] = proxyPoolCandidateProbeFailureState{ConsecutiveFailures: 3, QuarantinedUntil: now.Add(time.Hour)}
	state.mu.Unlock()

	stats := svc.Stats(proxy, now)
	require.True(t, stats.Enabled)
	require.Equal(t, 1, stats.ReadyCount)
	require.Equal(t, 1, stats.ProbingCount)
	require.Equal(t, 2, stats.ProbeFailureCount)
	require.Equal(t, 1, stats.QuarantinedCount)
	require.Equal(t, 4, stats.CandidateSize)
	require.Equal(t, 2, stats.RefillBelow)
	require.Equal(t, 300, stats.EntryTTLSeconds)
	require.Equal(t, 40, stats.ProbeIntervalSeconds)
	require.Equal(t, 5, stats.ProbeTimeoutSeconds)
	require.Equal(t, 3, stats.ProbeConcurrency)
}

func TestProxyPoolCandidateServiceHydratesPersistedReadyMembers(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	latency := 12
	checkedAt := now.Add(-time.Minute)
	repo := &proxyPoolCandidateRepoStub{persistedReady: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://a.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, LatencyMs: &latency, LastCheckedAt: &checkedAt}}}
	prober := &proxyPoolCandidateProberStub{}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300}

	members, err := svc.ReadyMembers(context.Background(), proxy, now)
	if err != nil {
		t.Fatalf("ReadyMembers returned error: %v", err)
	}
	if len(members) != 1 || members[0].ID != 101 {
		t.Fatalf("ReadyMembers = %+v, want member 101", members)
	}
	require.NoError(t, svc.refillPool(context.Background(), proxy, now))
	if calls := repo.PersistedReadyCallCount(); calls != 1 {
		t.Fatalf("persisted ready calls = %d, want 1", calls)
	}
	if calls := repo.ProbeListCallCount(); calls != 0 {
		t.Fatalf("probe list calls = %d, want 0", calls)
	}
	if calls := prober.CallCount(); calls != 0 {
		t.Fatalf("prober calls = %d, want 0", calls)
	}
}

func TestProxyPoolCandidateServiceSkipsExpiredAndFailedPersistedMembers(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	latency := 12
	errorText := "timeout"
	expiredCheckedAt := now.Add(-10 * time.Minute)
	freshCheckedAt := now.Add(-time.Minute)
	repo := &proxyPoolCandidateRepoStub{persistedReady: []ProxyPoolMember{
		{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://expired.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, LatencyMs: &latency, LastCheckedAt: &expiredCheckedAt},
		{ID: 102, ProxyID: 9, NormalizedURL: "socks5h://failed.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, LatencyMs: &latency, LastError: &errorText, LastCheckedAt: &freshCheckedAt},
	}}
	prober := &proxyPoolCandidateProberStub{}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 2, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300}

	members, err := svc.ReadyMembers(context.Background(), proxy, now)
	if err != ErrNoProxyPoolMembersAvailable {
		t.Fatalf("ReadyMembers error = %v, want ErrNoProxyPoolMembersAvailable", err)
	}
	if len(members) != 0 {
		t.Fatalf("ReadyMembers = %+v, want empty", members)
	}
	require.NoError(t, svc.refillPool(context.Background(), proxy, now))
	if calls := prober.CallCount(); calls != 0 {
		t.Fatalf("prober calls = %d, want 0", calls)
	}
}

func TestProxyPoolCandidateServiceDropsExpiredReadyMemberWhileRefreshing(t *testing.T) {
	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolCandidateRepoStub{}
	prober := &proxyPoolCandidateProberStub{}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 2, PoolCandidateRefillBelow: 2, PoolCandidateEntryTTLSeconds: 1, PoolCandidateProbeTimeoutSeconds: 10, PoolCandidateProbeConcurrency: 1}
	state := svc.stateFor(proxy.ID)
	state.mu.Lock()
	state.entries[101] = proxyPoolCandidateEntry{Member: ProxyPoolMember{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://stale.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}, VerifiedAt: now.Add(-time.Second), ExpiresAt: now}
	state.mu.Unlock()

	members, err := svc.ReadyMembers(context.Background(), proxy, now)

	require.ErrorIs(t, err, ErrNoProxyPoolMembersAvailable)
	require.Empty(t, members)
	require.GreaterOrEqual(t, repo.PersistedReadyCallCount(), 1)
	state.mu.Lock()
	_, exists := state.entries[101]
	state.mu.Unlock()
	require.False(t, exists)
}

func TestProxyPoolCandidateServiceReprobesExpiredReadyMember(t *testing.T) {
	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://stale.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	prober := &proxyPoolCandidateProberStub{}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 2, PoolCandidateRefillBelow: 2, PoolCandidateEntryTTLSeconds: 60}
	state := svc.stateFor(proxy.ID)
	state.mu.Lock()
	state.entries[101] = proxyPoolCandidateEntry{Member: ProxyPoolMember{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://stale.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}, VerifiedAt: now.Add(-2 * time.Minute), ExpiresAt: now.Add(-time.Minute)}
	state.mu.Unlock()

	require.NoError(t, svc.refillPool(context.Background(), proxy, now))

	require.Equal(t, 1, prober.CallCount())
	state.mu.Lock()
	entry := state.entries[101]
	state.mu.Unlock()
	require.True(t, entry.ExpiresAt.After(now), "successful reprobe should refresh the stale ready member TTL")
}

func TestProxyPoolCandidateServiceDoesNotReprobeHydratedReadyMember(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	latency := 12
	checkedAt := now.Add(-time.Minute)
	repo := &proxyPoolCandidateRepoStub{persistedReady: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://ready.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, LatencyMs: &latency, LastCheckedAt: &checkedAt}}}
	prober := &proxyPoolCandidateProberStub{}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300}

	for i := 0; i < 2; i++ {
		members, err := svc.ReadyMembers(context.Background(), proxy, now)
		if err != nil {
			t.Fatalf("ReadyMembers call %d returned error: %v", i+1, err)
		}
		if len(members) != 1 || members[0].ID != 101 {
			t.Fatalf("ReadyMembers call %d = %+v, want member 101", i+1, members)
		}
	}
	if calls := repo.ProbeListCallCount(); calls != 0 {
		t.Fatalf("probe list calls = %d, want 0", calls)
	}
	if calls := prober.CallCount(); calls != 0 {
		t.Fatalf("prober calls = %d, want 0", calls)
	}
}

func TestProxyPoolCandidateServiceKeepsProbeFailuresInMemoryAndQuarantinesAfterThreeFailures(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://failed.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	prober := &proxyPoolCandidateProberStub{err: errors.New("probe timeout")}
	telemetry := NewProxyPoolTelemetry(10)
	svc := NewProxyPoolCandidateService(repo, prober).WithTelemetry(telemetry)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300, PoolCandidateFailureCooldownSeconds: 30}

	for i := 0; i < 3; i++ {
		err := svc.refillPool(context.Background(), proxy, now)
		require.NoError(t, err)
	}
	probeFailures := repo.ProbeFailures()
	if len(probeFailures) != 3 {
		t.Fatalf("persisted probe failures = %d, want 3", len(probeFailures))
	}
	for _, failure := range probeFailures {
		if failure.MemberID != 101 || failure.Error != "probe timeout" || failure.CooldownSeconds <= 0 {
			t.Fatalf("unexpected persisted probe failure: %+v", failure)
		}
	}
	probeQueries := repo.ProbeQueries()
	if len(probeQueries) < 3 || proxyPoolCandidateTestContainsID(probeQueries[0].ExcludeMemberIDs, 101) || proxyPoolCandidateTestContainsID(probeQueries[1].ExcludeMemberIDs, 101) || proxyPoolCandidateTestContainsID(probeQueries[2].ExcludeMemberIDs, 101) {
		t.Fatalf("member should not be excluded before the third failed probe completes: %+v", probeQueries)
	}

	err := svc.refillPool(context.Background(), proxy, now)
	require.NoError(t, err)
	probeQueries = repo.ProbeQueries()
	if !proxyPoolCandidateTestContainsID(probeQueries[len(probeQueries)-1].ExcludeMemberIDs, 101) {
		t.Fatalf("expected member 101 excluded after three probe failures, queries: %+v", probeQueries)
	}
	state := telemetry.MemberRuntime(9, 101)
	if state.LastEventType != ProxyPoolEventProbeFailure || state.LastDisabledUntil.Before(time.Now().Add(23*time.Hour)) {
		t.Fatalf("probe failure runtime should show 24h quarantine: %+v", state)
	}
}

func TestProxyPoolCandidateServiceProbeSuccessClearsInMemoryProbeFailures(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://flaky.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	prober := &proxyPoolCandidateProberStub{errs: []error{errors.New("probe timeout"), errors.New("probe timeout"), nil, errors.New("probe timeout"), errors.New("probe timeout")}}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 1, PoolCandidateFailureCooldownSeconds: 30}

	for i := 0; i < 5; i++ {
		_ = svc.refillPool(context.Background(), proxy, now.Add(time.Duration(i)*time.Minute))
	}
	probeQueries := repo.ProbeQueries()
	if last := probeQueries[len(probeQueries)-1]; proxyPoolCandidateTestContainsID(last.ExcludeMemberIDs, 101) {
		t.Fatalf("probe success should reset in-memory probe failure count before later failures: %+v", probeQueries)
	}
}


func proxyPoolCandidateTestContainsID(ids []int64, target int64) bool {
	for _, id := range ids {
		if id == target {
			return true
		}
	}
	return false
}

func TestProxyPoolCandidateServiceRecordsProbeFailureRuntimeWithoutEventLog(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://failed.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	prober := &proxyPoolCandidateProberStub{err: errors.New("probe timeout")}
	telemetry := NewProxyPoolTelemetry(10)
	svc := NewProxyPoolCandidateService(repo, prober).WithTelemetry(telemetry)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300, PoolCandidateFailureCooldownSeconds: 30}

	err := svc.refillPool(context.Background(), proxy, now)
	require.NoError(t, err)
	require.Empty(t, telemetry.Logs(9, 1), "probe failures should update warm-pool state, not event logs")
	state := telemetry.MemberRuntime(9, 101)
	if state.LastEventType != ProxyPoolEventProbeFailure || state.LastError != "probe timeout" || state.LastDisabledUntil.IsZero() {
		t.Fatalf("probe failure runtime mismatch: %+v", state)
	}
}
