package service

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type proxyPoolCandidateRepoStub struct {
	mu                    sync.Mutex
	persistedReadyCalls   int
	probeListCalls        int
	persistedReady        []ProxyPoolMember
	persistedQueries      []ProxyPoolPersistedReadyQuery
	probeMembers          []ProxyPoolMember
	probeQueries          []ProxyPoolCandidateProbeQuery
	probeListFunc         func(int, ProxyPoolCandidateProbeQuery) ([]ProxyPoolMember, error)
	probeFailures         []ProxyPoolMemberProbeFailureInput
	probeSuccesses        []ProxyPoolMemberProbeSuccessInput
	probeSuccessStarted   chan struct{}
	probeSuccessStartOnce sync.Once
	probeSuccessBlock     <-chan struct{}
	probeSuccessErr       error
	probeFailureStarted   chan struct{}
	probeFailureStartOnce sync.Once
	probeFailureBlock     <-chan struct{}
}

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

func (r *proxyPoolCandidateRepoStub) ListPersistedReadyMembers(ctx context.Context, input ProxyPoolPersistedReadyQuery) ([]ProxyPoolMember, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.persistedReadyCalls++
	input.MemberIDs = append([]int64(nil), input.MemberIDs...)
	input.ExcludeMemberIDs = append([]int64(nil), input.ExcludeMemberIDs...)
	r.persistedQueries = append(r.persistedQueries, input)
	included := proxyPoolCandidateTestIDSet(input.MemberIDs)
	excluded := proxyPoolCandidateTestIDSet(input.ExcludeMemberIDs)
	out := make([]ProxyPoolMember, 0, len(r.persistedReady))
	for _, member := range r.persistedReady {
		if len(included) > 0 {
			if _, ok := included[member.ID]; !ok {
				continue
			}
		}
		if _, skip := excluded[member.ID]; skip {
			continue
		}
		out = append(out, member)
		if input.Limit > 0 && len(out) >= input.Limit {
			break
		}
	}
	return out, nil
}

func (r *proxyPoolCandidateRepoStub) ListCandidateProbeMembers(ctx context.Context, input ProxyPoolCandidateProbeQuery) ([]ProxyPoolMember, error) {
	r.mu.Lock()
	r.probeListCalls++
	call := r.probeListCalls
	input.MemberIDs = append([]int64(nil), input.MemberIDs...)
	input.ExcludeMemberIDs = append([]int64(nil), input.ExcludeMemberIDs...)
	r.probeQueries = append(r.probeQueries, input)
	probeListFunc := r.probeListFunc
	probeMembers := append([]ProxyPoolMember(nil), r.probeMembers...)
	r.mu.Unlock()
	if probeListFunc != nil {
		return probeListFunc(call, input)
	}
	included := proxyPoolCandidateTestIDSet(input.MemberIDs)
	excluded := proxyPoolCandidateTestIDSet(input.ExcludeMemberIDs)
	out := make([]ProxyPoolMember, 0, len(probeMembers))
	for _, member := range probeMembers {
		if len(included) > 0 {
			if _, ok := included[member.ID]; !ok {
				continue
			}
		}
		if _, skip := excluded[member.ID]; skip {
			continue
		}
		out = append(out, member)
		if input.Limit > 0 && len(out) >= input.Limit {
			break
		}
	}
	return out, nil
}

func (r *proxyPoolCandidateRepoStub) RecordProxyPoolMemberProbeSuccess(ctx context.Context, input ProxyPoolMemberProbeSuccessInput) error {
	r.mu.Lock()
	if r.probeSuccessErr != nil {
		err := r.probeSuccessErr
		r.mu.Unlock()
		return err
	}
	started := r.probeSuccessStarted
	block := r.probeSuccessBlock
	if started != nil {
		r.probeSuccessStartOnce.Do(func() { close(started) })
	}
	r.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	r.mu.Lock()
	r.probeSuccesses = append(r.probeSuccesses, input)
	for _, member := range r.probeMembers {
		if member.ID != input.MemberID {
			continue
		}
		latency := input.LatencyMs
		checkedAt := input.Now
		member.LatencyMs = &latency
		member.LastCheckedAt = &checkedAt
		member.LastError = nil
		member.DisabledUntil = nil
		updated := false
		for i := range r.persistedReady {
			if r.persistedReady[i].ID == member.ID {
				r.persistedReady[i] = member
				updated = true
				break
			}
		}
		if !updated {
			r.persistedReady = append(append([]ProxyPoolMember(nil), r.persistedReady...), member)
		}
		break
	}
	r.mu.Unlock()
	return nil
}

func (r *proxyPoolCandidateRepoStub) RecordProxyPoolMemberProbeFailure(ctx context.Context, input ProxyPoolMemberProbeFailureInput) error {
	r.mu.Lock()
	started := r.probeFailureStarted
	block := r.probeFailureBlock
	if started != nil {
		r.probeFailureStartOnce.Do(func() { close(started) })
	}
	r.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	r.mu.Lock()
	r.probeFailures = append(r.probeFailures, input)
	r.mu.Unlock()
	return nil
}

func (r *proxyPoolCandidateRepoStub) PersistedReadyCallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.persistedReadyCalls
}

func (r *proxyPoolCandidateRepoStub) PersistedQueries() []ProxyPoolPersistedReadyQuery {
	r.mu.Lock()
	defer r.mu.Unlock()
	queries := append([]ProxyPoolPersistedReadyQuery(nil), r.persistedQueries...)
	for i := range queries {
		queries[i].MemberIDs = append([]int64(nil), queries[i].MemberIDs...)
		queries[i].ExcludeMemberIDs = append([]int64(nil), queries[i].ExcludeMemberIDs...)
	}
	return queries
}

func (r *proxyPoolCandidateRepoStub) ProbeListCallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.probeListCalls
}

func (r *proxyPoolCandidateRepoStub) ProbeQueries() []ProxyPoolCandidateProbeQuery {
	r.mu.Lock()
	defer r.mu.Unlock()
	queries := append([]ProxyPoolCandidateProbeQuery(nil), r.probeQueries...)
	for i := range queries {
		queries[i].MemberIDs = append([]int64(nil), queries[i].MemberIDs...)
		queries[i].ExcludeMemberIDs = append([]int64(nil), queries[i].ExcludeMemberIDs...)
	}
	return queries
}

func (r *proxyPoolCandidateRepoStub) ProbeFailures() []ProxyPoolMemberProbeFailureInput {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ProxyPoolMemberProbeFailureInput(nil), r.probeFailures...)
}

func (r *proxyPoolCandidateRepoStub) ProbeSuccesses() []ProxyPoolMemberProbeSuccessInput {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ProxyPoolMemberProbeSuccessInput(nil), r.probeSuccesses...)
}

type proxyPoolMemberGeoCacheStub struct {
	mu     sync.Mutex
	writes []ProxyPoolMemberGeo
	err    error
}

func (c *proxyPoolMemberGeoCacheStub) SetMemberGeo(ctx context.Context, poolID, memberID int64, geo ProxyPoolMemberGeo, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	geo.MemberID = memberID
	c.writes = append(c.writes, geo)
	return c.err
}

func (c *proxyPoolMemberGeoCacheStub) GetMemberGeos(ctx context.Context, poolID int64, memberIDs []int64) (map[int64]ProxyPoolMemberGeo, error) {
	return nil, c.err
}

func (c *proxyPoolMemberGeoCacheStub) Writes() []ProxyPoolMemberGeo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]ProxyPoolMemberGeo(nil), c.writes...)
}

type proxyPoolCandidateProberStub struct {
	mu             sync.Mutex
	calls          int
	callsByMember  map[int64]int
	active         int
	maxActive      int
	geoCalls       int
	geoActive      int
	geoMaxActive   int
	err            error
	errs           []error
	errorsByMember map[int64]error
	started        chan struct{}
	startOnce      sync.Once
	block          chan struct{}
	blocksByMember map[int64]<-chan struct{}
	ignoreContext  bool
	geoBlock       <-chan struct{}
	exitInfo       *ProxyExitInfo
	exitInfoError  error
}

func (p *proxyPoolCandidateProberStub) Probe(ctx context.Context, member ProxyPoolMember, healthURL string, timeout time.Duration) (int, error) {
	p.mu.Lock()
	p.calls++
	if p.callsByMember == nil {
		p.callsByMember = make(map[int64]int)
	}
	p.callsByMember[member.ID]++
	p.active++
	if p.active > p.maxActive {
		p.maxActive = p.active
	}
	probeErr := p.errorsByMember[member.ID]
	if probeErr == nil {
		if len(p.errs) > 0 {
			probeErr = p.errs[0]
			p.errs = p.errs[1:]
		} else {
			probeErr = p.err
		}
	}
	memberBlock := p.blocksByMember[member.ID]
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.active--
		p.mu.Unlock()
	}()
	if p.started != nil {
		p.startOnce.Do(func() { close(p.started) })
	}
	var block <-chan struct{} = p.block
	if memberBlock != nil {
		block = memberBlock
	}
	if block != nil {
		if p.ignoreContext {
			<-block
		} else {
			select {
			case <-block:
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		}
	}
	if probeErr != nil {
		return 0, probeErr
	}
	return 1, nil
}

func (p *proxyPoolCandidateProberStub) ProbeExitInfo(ctx context.Context, member ProxyPoolMember, timeout time.Duration) (*ProxyExitInfo, error) {
	p.mu.Lock()
	p.geoCalls++
	p.geoActive++
	if p.geoActive > p.geoMaxActive {
		p.geoMaxActive = p.geoActive
	}
	block := p.geoBlock
	exitInfo := p.exitInfo
	exitInfoError := p.exitInfoError
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.geoActive--
		p.mu.Unlock()
	}()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return exitInfo, exitInfoError
}

func (p *proxyPoolCandidateProberStub) CallCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *proxyPoolCandidateProberStub) CallCountForMember(memberID int64) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.callsByMember[memberID]
}

func (p *proxyPoolCandidateProberStub) Active() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.active
}

func (p *proxyPoolCandidateProberStub) MaxActive() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.maxActive
}

func (p *proxyPoolCandidateProberStub) GeoCallCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.geoCalls
}

func (p *proxyPoolCandidateProberStub) GeoActive() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.geoActive
}

func (p *proxyPoolCandidateProberStub) GeoMaxActive() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.geoMaxActive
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

func TestProxyPoolCandidateServiceRemoveMemberInvalidatesInFlightProbeAndHydration(t *testing.T) {
	for _, tc := range []struct {
		name     string
		probeErr error
	}{
		{name: "success"},
		{name: "failure", probeErr: errors.New("probe timeout")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC)
			member := ProxyPoolMember{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://deleted.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}
			repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{member}}
			started := make(chan struct{})
			block := make(chan struct{})
			prober := &proxyPoolCandidateProberStub{started: started, block: block, err: tc.probeErr}
			svc := NewProxyPoolCandidateService(repo, prober)
			proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300, PoolCandidateFailureCooldownSeconds: 30, PoolCandidateProbeConcurrency: 1}

			done := make(chan error, 1)
			go func() { done <- svc.refillPool(context.Background(), proxy, now) }()
			<-started
			svc.RemoveMember(9, 101)
			close(block)
			require.NoError(t, <-done)

			require.Empty(t, repo.ProbeSuccesses())
			require.Empty(t, repo.ProbeFailures())
			state := svc.stateFor(9)
			state.mu.Lock()
			_, ready := state.entries[101]
			_, removed := state.removed[101]
			excluded := proxyPoolCandidateTestContainsID(svc.candidateExcludeLocked(state, now), 101)
			state.mu.Unlock()
			require.False(t, ready)
			require.True(t, removed)
			require.True(t, excluded)

			latency := 12
			checkedAt := now.Add(-time.Minute)
			member.LatencyMs = &latency
			member.LastCheckedAt = &checkedAt
			svc.hydratePersistedReady(state, []ProxyPoolMember{member}, now, 300, 1)
			state.mu.Lock()
			_, ready = state.entries[101]
			state.mu.Unlock()
			require.False(t, ready, "removed member must not be rehydrated")

			svc.ResetPool(9)
			svc.hydratePersistedReady(state, []ProxyPoolMember{member}, now, 300, 1)
			state.mu.Lock()
			_, ready = state.entries[101]
			_, removed = state.removed[101]
			state.mu.Unlock()
			require.True(t, ready, "explicit pool rebuild must allow a normally recreated member ID")
			require.False(t, removed)
		})
	}
}

func TestProxyPoolCandidateServiceInFlightProbeFailureKeepsLongUpstream429Isolation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC)
	member := ProxyPoolMember{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://limited.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{member}}
	started := make(chan struct{})
	block := make(chan struct{})
	prober := &proxyPoolCandidateProberStub{started: started, block: block, err: errors.New("probe timeout")}
	telemetry := NewProxyPoolTelemetry(10)
	svc := NewProxyPoolCandidateService(repo, prober).WithTelemetry(telemetry)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300, PoolCandidateFailureCooldownSeconds: 30, PoolCandidateProbeConcurrency: 1}
	upstreamDisabledUntil := time.Now().Add(48 * time.Hour)

	done := make(chan error, 1)
	go func() { done <- svc.refillPool(context.Background(), proxy, now) }()
	<-started
	svc.ReportMemberFailure(9, 101, upstreamDisabledUntil)
	close(block)
	require.NoError(t, <-done)

	probeFailures := repo.ProbeFailures()
	require.Len(t, probeFailures, 1)
	require.Equal(t, 30, probeFailures[0].CooldownSeconds)
	runtime := telemetry.MemberRuntime(9, 101)
	require.Equal(t, ProxyPoolEventProbeFailure, runtime.LastEventType)
	require.Equal(t, upstreamDisabledUntil, runtime.LastDisabledUntil)
	state := svc.stateFor(9)
	state.mu.Lock()
	require.Equal(t, upstreamDisabledUntil, state.disabledUntil[101])
	require.True(t, proxyPoolCandidateTestContainsID(svc.candidateExcludeLocked(state, time.Now()), 101))
	state.mu.Unlock()
}

func TestProxyPoolCandidateServiceProbeKeepsPersistedActive429(t *testing.T) {
	lastError := "upstream status 429"
	until := time.Now().Add(time.Hour)
	member := ProxyPoolMember{ID: 101, ProxyID: 9, Status: ProxyPoolMemberStatusActive, Enabled: true, LastError: &lastError, DisabledUntil: &until}
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{member}}
	svc := NewProxyPoolCandidateService(repo, &proxyPoolCandidateProberStub{})
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true}
	ready, err := svc.probeAssignmentCandidates(t.Context(), proxy, []ProxyPoolMember{member})
	require.NoError(t, err)
	require.Empty(t, ready)
	require.Empty(t, repo.ProbeSuccesses())
	require.Empty(t, svc.stateFor(9).entries)
	require.Equal(t, until, *repo.probeMembers[0].DisabledUntil)
}

func TestProxyPoolCandidateServiceHealthPersistenceBeforeReady(t *testing.T) {
	writeErr := errors.New("health write failed")
	lastError := "connection refused"
	member := ProxyPoolMember{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://local.invalid:1080", Status: ProxyPoolMemberStatusActive, Enabled: true, LastError: &lastError}
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{member}, probeSuccessErr: writeErr}
	prober := &proxyPoolCandidateProberStub{}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300, PoolCandidateProbeTimeoutSeconds: 10, PoolCandidateProbeConcurrency: 1}
	ready, err := svc.probeAssignmentCandidates(context.Background(), proxy, []ProxyPoolMember{member})
	require.ErrorIs(t, err, writeErr)
	require.Empty(t, ready)
	require.Empty(t, svc.stateFor(9).entries)
	require.Empty(t, repo.persistedReady)
	repo.probeSuccessErr = nil
	ready, err = svc.probeAssignmentCandidates(context.Background(), proxy, []ProxyPoolMember{member})
	require.NoError(t, err)
	require.Len(t, ready, 1)
	require.Nil(t, ready[0].LastError)
	require.Len(t, repo.persistedReady, 1)
	restarted := NewProxyPoolCandidateService(repo, prober)
	restored, err := restarted.ReadyMembers(context.Background(), proxy, time.Now())
	require.NoError(t, err)
	require.Len(t, restored, 1)
	require.Equal(t, member.ID, restored[0].ID)
	require.Nil(t, restored[0].LastError)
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

func TestProxyPoolCandidateServiceGeoCacheFailureDoesNotPreventReady(t *testing.T) {
	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://geo.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	prober := &proxyPoolCandidateProberStub{exitInfo: &ProxyExitInfo{IP: "203.0.113.9"}}
	svc := NewProxyPoolCandidateService(repo, prober).WithMemberGeoCache(&proxyPoolMemberGeoCacheStub{err: errors.New("redis unavailable")})
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300, PoolCandidateProbeTimeoutSeconds: 10, PoolCandidateProbeConcurrency: 1}

	require.NoError(t, svc.refillPool(context.Background(), proxy, now))
	state := svc.stateFor(9)
	state.mu.Lock()
	entry, ready := state.entries[101]
	state.mu.Unlock()
	require.True(t, ready)
	require.Equal(t, int64(101), entry.Member.ID)
	require.Len(t, repo.ProbeSuccesses(), 1)
}

func TestProxyPoolCandidateServiceProbeWritesConnectivityObservability(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		probeErr   error
		wantStatus string
		wantError  string
		wantReady  bool
	}{
		{name: "reachable", wantStatus: ProxyPoolMemberConnectivityReachable, wantReady: true},
		{name: "unreachable", probeErr: errors.New("dial timeout"), wantStatus: ProxyPoolMemberConnectivityUnreachable, wantError: "dial timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)
			repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://probe.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}}}
			cache := &proxyPoolMemberObservabilityCacheStub{}
			writer := newProxyPoolMemberObservabilityWriter(cache)
			svc := NewProxyPoolCandidateService(repo, &proxyPoolCandidateProberStub{err: tc.probeErr}).withObservabilityWriter(writer)
			t.Cleanup(writer.stop)
			proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300, PoolCandidateFailureCooldownSeconds: 30, PoolCandidateProbeTimeoutSeconds: 10, PoolCandidateProbeConcurrency: 1}

			require.NoError(t, svc.refillPool(context.Background(), proxy, now))
			require.Eventually(t, func() bool { return len(cache.ConnectivityWrites()) == 1 }, time.Second, time.Millisecond)
			writes := cache.ConnectivityWrites()
			require.Equal(t, int64(9), writes[0].poolID)
			require.Equal(t, int64(101), writes[0].memberID)
			require.Equal(t, tc.wantStatus, writes[0].state.Status)
			require.Equal(t, tc.wantError, writes[0].state.Error)
			require.False(t, writes[0].state.CheckedAt.IsZero())
			if tc.wantReady {
				require.Equal(t, 1, writes[0].state.LatencyMs)
			}
			state := svc.stateFor(9)
			state.mu.Lock()
			_, ready := state.entries[101]
			state.mu.Unlock()
			require.Equal(t, tc.wantReady, ready)
		})
	}
}

func TestProxyPoolCandidateServiceObservabilityCacheFailureDoesNotChangeProbeResult(t *testing.T) {
	t.Parallel()

	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://probe.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	cache := &proxyPoolMemberObservabilityCacheStub{setErr: errors.New("redis unavailable")}
	writer := newProxyPoolMemberObservabilityWriter(cache)
	svc := NewProxyPoolCandidateService(repo, &proxyPoolCandidateProberStub{}).withObservabilityWriter(writer)
	t.Cleanup(writer.stop)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300, PoolCandidateProbeTimeoutSeconds: 10, PoolCandidateProbeConcurrency: 1}

	require.NoError(t, svc.refillPool(context.Background(), proxy, time.Now()))
	state := svc.stateFor(9)
	state.mu.Lock()
	_, ready := state.entries[101]
	state.mu.Unlock()
	require.True(t, ready)
	require.Len(t, repo.ProbeSuccesses(), 1)
	require.Eventually(t, func() bool { return len(cache.ConnectivityWrites()) == 1 }, time.Second, time.Millisecond)
}

func TestProxyPoolCandidateServiceObservabilityWriteDoesNotHoldStateLock(t *testing.T) {
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	cache := &proxyPoolMemberObservabilityCacheStub{setStarted: started, setBlock: block}
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://probe.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	writer := newProxyPoolMemberObservabilityWriter(cache)
	svc := NewProxyPoolCandidateService(repo, &proxyPoolCandidateProberStub{}).withObservabilityWriter(writer)
	t.Cleanup(writer.stop)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300, PoolCandidateProbeTimeoutSeconds: 10, PoolCandidateProbeConcurrency: 1}

	refillDone := make(chan error, 1)
	go func() { refillDone <- svc.refillPool(context.Background(), proxy, time.Now()) }()
	<-started

	state := svc.stateFor(9)
	locked := make(chan struct{})
	go func() {
		state.mu.Lock()
		close(locked)
		state.mu.Unlock()
	}()
	select {
	case <-locked:
	case <-time.After(time.Second):
		t.Fatal("connectivity observation held the candidate state lock")
	}

	close(block)
	require.NoError(t, <-refillDone)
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

func TestProxyPoolCandidateServiceAssignmentReadyFiltersUnhealthyMemoryEntries(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	checkedAt := now.Add(-time.Minute)
	deletedAt := now.Add(-time.Hour)
	disabledUntil := now.Add(time.Hour)
	members := []ProxyPoolMember{
		{ID: 101, ProxyID: 9, Status: ProxyPoolMemberStatusActive, Enabled: true, LastCheckedAt: &checkedAt},
		{ID: 102, ProxyID: 9, Status: ProxyPoolMemberStatusActive, Enabled: true, DeletedAt: &deletedAt, LastCheckedAt: &checkedAt},
		{ID: 103, ProxyID: 9, Status: ProxyPoolMemberStatusActive, Enabled: false, LastCheckedAt: &checkedAt},
		{ID: 104, ProxyID: 9, Status: ProxyPoolMemberStatusInactive, Enabled: true, LastCheckedAt: &checkedAt},
		{ID: 105, ProxyID: 9, Status: ProxyPoolMemberStatusActive, Enabled: true, DisabledUntil: &disabledUntil, LastCheckedAt: &checkedAt},
		{ID: 106, ProxyID: 9, Status: ProxyPoolMemberStatusActive, Enabled: true, LastCheckedAt: &checkedAt},
	}
	repo := &proxyPoolCandidateRepoStub{}
	svc := NewProxyPoolCandidateService(repo, &proxyPoolCandidateProberStub{})
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 8, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300}
	state := svc.stateFor(proxy.ID)
	state.mu.Lock()
	for _, member := range members {
		expiresAt := now.Add(time.Minute)
		if member.ID == 106 {
			expiresAt = now
		}
		state.entries[member.ID] = proxyPoolCandidateEntry{Member: member, VerifiedAt: checkedAt, ExpiresAt: expiresAt}
	}
	state.mu.Unlock()

	ready, err := svc.AssignmentReadyMembers(context.Background(), proxy, now, ProxyPoolAssignmentCandidateQuery{Limit: 8})
	require.NoError(t, err)
	require.Len(t, ready, 1)
	require.Equal(t, int64(101), ready[0].ID)
}

func TestProxyPoolCandidateServiceAssignmentExistingOnlyReadsExactAssignedIDs(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	checkedAt := now.Add(-time.Minute)
	latency := 12
	assigned := ProxyPoolMember{
		ID: 205, ProxyID: 9, NormalizedURL: "socks5h://assigned.example:1080", Scheme: ProxyProtocolSOCKS5,
		Status: ProxyPoolMemberStatusActive, Enabled: true, LatencyMs: &latency, LastCheckedAt: &checkedAt,
	}
	unassigned := ProxyPoolMember{
		ID: 101, ProxyID: 9, NormalizedURL: "socks5h://unassigned.example:1080", Scheme: ProxyProtocolSOCKS5,
		Status: ProxyPoolMemberStatusActive, Enabled: true, LatencyMs: &latency, LastCheckedAt: &checkedAt,
	}
	repo := &proxyPoolCandidateRepoStub{persistedReady: []ProxyPoolMember{unassigned, assigned}}
	svc := NewProxyPoolCandidateService(repo, &proxyPoolCandidateProberStub{})
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300}
	state := svc.stateFor(proxy.ID)
	svc.hydratePersistedReady(state, []ProxyPoolMember{unassigned}, now, proxy.PoolCandidateEntryTTLSeconds, proxy.PoolCandidateSize)

	ready, err := svc.AssignmentReadyMembers(context.Background(), proxy, now, ProxyPoolAssignmentCandidateQuery{
		ExistingMemberIDs: []int64{assigned.ID}, Limit: 1, Minimum: 1, ExistingOnly: true,
	})

	require.NoError(t, err)
	require.Equal(t, []int64{assigned.ID}, []int64{ready[0].ID})
	queries := repo.PersistedQueries()
	require.Len(t, queries, 1)
	require.Equal(t, []int64{assigned.ID}, queries[0].MemberIDs)
	require.Equal(t, 1, queries[0].Limit)
	require.Zero(t, repo.ProbeListCallCount())
}

func TestProxyPoolCandidateServiceAssignmentExistingOnlyNeverFallsBackToUnassigned(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	checkedAt := now.Add(-time.Minute)
	latency := 12
	unassigned := ProxyPoolMember{
		ID: 101, ProxyID: 9, NormalizedURL: "socks5h://unassigned.example:1080", Scheme: ProxyProtocolSOCKS5,
		Status: ProxyPoolMemberStatusActive, Enabled: true, LatencyMs: &latency, LastCheckedAt: &checkedAt,
	}
	repo := &proxyPoolCandidateRepoStub{persistedReady: []ProxyPoolMember{unassigned}}
	svc := NewProxyPoolCandidateService(repo, &proxyPoolCandidateProberStub{})
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300}
	state := svc.stateFor(proxy.ID)
	svc.hydratePersistedReady(state, []ProxyPoolMember{unassigned}, now, proxy.PoolCandidateEntryTTLSeconds, proxy.PoolCandidateSize)

	ready, err := svc.AssignmentReadyMembers(context.Background(), proxy, now, ProxyPoolAssignmentCandidateQuery{
		ExistingMemberIDs: []int64{205}, Limit: 1, Minimum: 1, ExistingOnly: true,
	})

	require.ErrorIs(t, err, ErrNoProxyPoolMembersAvailable)
	require.Empty(t, ready)
	queries := repo.PersistedQueries()
	require.Len(t, queries, 1)
	require.Equal(t, []int64{205}, queries[0].MemberIDs)
	require.Zero(t, repo.ProbeListCallCount())
}

func TestProxyPoolCandidateServiceAssignmentReadsPastWarmCapWithExclusions(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	latency := 12
	checkedAt := now.Add(-time.Minute)
	members := make([]ProxyPoolMember, 0, 5)
	for memberID := int64(101); memberID <= 105; memberID++ {
		members = append(members, ProxyPoolMember{
			ID: memberID, ProxyID: 9, NormalizedURL: "socks5h://ready.example:1080", Scheme: ProxyProtocolSOCKS5,
			Status: ProxyPoolMemberStatusActive, Enabled: true, LatencyMs: &latency, LastCheckedAt: &checkedAt,
		})
	}
	repo := &proxyPoolCandidateRepoStub{persistedReady: members}
	svc := NewProxyPoolCandidateService(repo, &proxyPoolCandidateProberStub{})
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 2, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300, PoolCandidateScanBatchSize: 2}
	state := svc.stateFor(proxy.ID)
	svc.hydratePersistedReady(state, members[:2], now, proxy.PoolCandidateEntryTTLSeconds, proxy.PoolCandidateSize)
	svc.ReportMemberFailure(proxy.ID, 104, now.Add(time.Hour))

	ready, err := svc.AssignmentReadyMembers(context.Background(), proxy, now, ProxyPoolAssignmentCandidateQuery{ExcludeMemberIDs: []int64{103}, Limit: 3})
	require.NoError(t, err)
	require.Len(t, ready, 3, "assignment reads must not stop at the warm candidate size")
	require.ElementsMatch(t, []int64{101, 102, 105}, []int64{ready[0].ID, ready[1].ID, ready[2].ID})
	queries := repo.PersistedQueries()
	require.Len(t, queries, 1)
	require.Equal(t, 1, queries[0].Limit)
	for _, excludedID := range []int64{101, 102, 103, 104} {
		require.Contains(t, queries[0].ExcludeMemberIDs, excludedID)
	}
	require.Zero(t, repo.ProbeListCallCount(), "assignment reads must not fall back to unprobed members")
}

func TestProxyPoolCandidateServiceAssignmentCapsRequestedBatch(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)
	checkedAt := now.Add(-time.Minute)
	members := make([]ProxyPoolMember, 0, proxyPoolAssignmentMaxScanBatchSize+100)
	for i := 1; i <= cap(members); i++ {
		members = append(members, ProxyPoolMember{
			ID: int64(i), ProxyID: 9, NormalizedURL: "socks5h://ready.example:1080", Scheme: ProxyProtocolSOCKS5,
			Status: ProxyPoolMemberStatusActive, Enabled: true, LastCheckedAt: &checkedAt,
		})
	}
	repo := &proxyPoolCandidateRepoStub{persistedReady: members}
	svc := NewProxyPoolCandidateService(repo, &proxyPoolCandidateProberStub{})
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 2, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300}

	state := svc.stateFor(proxy.ID)
	state.mu.Lock()
	state.entries[999999] = proxyPoolCandidateEntry{
		Member:     ProxyPoolMember{ID: 999999, ProxyID: proxy.ID, Status: ProxyPoolMemberStatusActive, Enabled: true, LastCheckedAt: &checkedAt},
		VerifiedAt: checkedAt,
		ExpiresAt:  now.Add(time.Minute),
	}
	state.mu.Unlock()

	ready, err := svc.AssignmentReadyMembers(context.Background(), proxy, now, ProxyPoolAssignmentCandidateQuery{ExcludeMemberIDs: []int64{999999}, Limit: len(members)})
	require.NoError(t, err)
	require.Len(t, ready, proxyPoolAssignmentMaxScanBatchSize)
	queries := repo.PersistedQueries()
	require.Len(t, queries, 1)
	require.Equal(t, proxyPoolAssignmentMaxScanBatchSize, queries[0].Limit)
}

func TestProxyPoolCandidateServiceAssignmentProbesOnlyGapPastWarmSize(t *testing.T) {
	now := time.Now().UTC()
	members := proxyPoolCandidateTestMembers(9, 8)
	latency := 7
	checkedAt := now.Add(-time.Minute)
	members[0].LatencyMs = &latency
	members[0].LastCheckedAt = &checkedAt
	repo := &proxyPoolCandidateRepoStub{persistedReady: members[:1], probeMembers: members[1:]}
	prober := &proxyPoolCandidateProberStub{}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxy := &Proxy{
		ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
		PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
		PoolCandidateProbeConcurrency: 3, PoolCandidateScanBatchSize: 1,
	}

	ready, err := svc.AssignmentReadyMembers(context.Background(), proxy, now, ProxyPoolAssignmentCandidateQuery{
		Limit: 8, Minimum: 8, AllowOnDemandProbe: true,
	})

	require.NoError(t, err)
	require.Len(t, ready, 8, "assignment demand must not be capped by candidate_size")
	require.Equal(t, 7, prober.CallCount())
	queries := repo.ProbeQueries()
	require.Len(t, queries, 1)
	require.Equal(t, 7, queries[0].Limit, "only the current assignment gap may be probed")
	require.Empty(t, queries[0].MemberIDs)
}

func TestProxyPoolCandidateServiceAssignmentKeepsPartialAndRejectsFailedTimedOutRemoved(t *testing.T) {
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
	svc := NewProxyPoolCandidateService(repo, prober)
	svc.RemoveMember(9, 4)
	proxy := &Proxy{
		ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
		PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
		PoolCandidateProbeConcurrency: 2, PoolCandidateScanBatchSize: 4,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	ready, err := svc.AssignmentReadyMembers(ctx, proxy, now, ProxyPoolAssignmentCandidateQuery{
		Limit: 4, Minimum: 4, AllowOnDemandProbe: true,
	})

	require.NoError(t, err)
	require.Len(t, ready, 1)
	require.Equal(t, int64(1), ready[0].ID)
	require.Equal(t, 1, prober.CallCountForMember(2))
	require.Equal(t, 1, prober.CallCountForMember(3))
	require.Zero(t, prober.CallCountForMember(4))
	state := svc.stateFor(proxy.ID)
	state.mu.Lock()
	_, failedReady := state.entries[2]
	_, timedOutReady := state.entries[3]
	_, removedReady := state.entries[4]
	state.mu.Unlock()
	require.False(t, failedReady)
	require.False(t, timedOutReady)
	require.False(t, removedReady)
}

func TestProxyPoolCandidateServiceAssignmentCanceledLeaderDoesNotWriteAndWaiterReprobes(t *testing.T) {
	member := proxyPoolCandidateTestMembers(9, 1)[0]
	started := make(chan struct{})
	block := make(chan struct{})
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{member}}
	prober := &proxyPoolCandidateProberStub{started: started, block: block, ignoreContext: true}
	cache := &proxyPoolMemberObservabilityCacheStub{}
	writer := newProxyPoolMemberObservabilityWriter(cache)
	svc := NewProxyPoolCandidateService(repo, prober).withObservabilityWriter(writer)
	t.Cleanup(writer.stop)
	proxy := &Proxy{
		ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
		PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
		PoolCandidateFailureCooldownSeconds: 30, PoolCandidateProbeConcurrency: 1,
	}

	ctx, cancel := context.WithCancel(context.Background())
	leaderDone := make(chan error, 1)
	go func() {
		_, err := svc.probeAssignmentCandidates(ctx, proxy, []ProxyPoolMember{member})
		leaderDone <- err
	}()
	<-started

	type outcome struct {
		members []ProxyPoolMember
		err     error
	}
	waiterStarted := make(chan struct{})
	waiterDone := make(chan outcome, 1)
	go func() {
		close(waiterStarted)
		members, err := svc.probeAssignmentCandidates(context.Background(), proxy, []ProxyPoolMember{member})
		waiterDone <- outcome{members: members, err: err}
	}()
	<-waiterStarted
	time.Sleep(10 * time.Millisecond)
	cancel()
	require.ErrorIs(t, <-leaderDone, context.Canceled)

	state := svc.stateFor(proxy.ID)
	state.mu.Lock()
	_, ready := state.entries[member.ID]
	_, failed := state.probeFailures[member.ID]
	state.mu.Unlock()
	require.False(t, ready)
	require.False(t, failed)
	require.Empty(t, repo.ProbeFailures())
	require.Empty(t, repo.ProbeSuccesses())

	close(block)
	waiter := <-waiterDone
	require.NoError(t, waiter.err)
	require.Equal(t, []int64{member.ID}, []int64{waiter.members[0].ID})
	require.Equal(t, 2, prober.CallCount())
	require.Len(t, repo.ProbeSuccesses(), 1, "canceled leader must not persist its late result")
	require.Eventually(t, func() bool { return len(cache.ConnectivityWrites()) == 1 }, time.Second, time.Millisecond)
}

func TestProxyPoolCandidateServiceAssignmentMemberProbeTimeoutCountsAsFailureWhileParentAlive(t *testing.T) {
	member := proxyPoolCandidateTestMembers(9, 1)[0]
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{member}}
	svc := NewProxyPoolCandidateService(repo, &proxyPoolCandidateProberStub{err: context.DeadlineExceeded})
	proxy := &Proxy{
		ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
		PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
		PoolCandidateFailureCooldownSeconds: 30, PoolCandidateProbeConcurrency: 1,
	}

	ready, err := svc.AssignmentReadyMembers(context.Background(), proxy, time.Now(), ProxyPoolAssignmentCandidateQuery{
		Limit: 1, Minimum: 1, AllowOnDemandProbe: true,
	})

	require.ErrorIs(t, err, ErrNoProxyPoolMembersAvailable)
	require.Empty(t, ready)
	require.Len(t, repo.ProbeFailures(), 1)
	state := svc.stateFor(proxy.ID)
	state.mu.Lock()
	failure := state.probeFailures[member.ID]
	state.mu.Unlock()
	require.Equal(t, 1, failure.ConsecutiveFailures)
}

func TestProxyPoolCandidateServiceRemoveAndResetAfterFinalCommitKeepsConnectivityEnqueue(t *testing.T) {
	for _, reset := range []bool{false, true} {
		name := "remove"
		if reset {
			name = "reset"
		}
		t.Run(name, func(t *testing.T) {
			member := proxyPoolCandidateTestMembers(9, 1)[0]
			persistStarted := make(chan struct{})
			persistBlock := make(chan struct{})
			repo := &proxyPoolCandidateRepoStub{
				probeMembers:        []ProxyPoolMember{member},
				probeFailureStarted: persistStarted,
				probeFailureBlock:   persistBlock,
			}
			writer := &proxyPoolMemberObservabilityWriter{
				cache:  &proxyPoolMemberObservabilityCacheStub{},
				queue:  make(chan proxyPoolMemberObservabilityWrite, 1),
				stopCh: make(chan struct{}),
			}
			telemetry := NewProxyPoolTelemetry(10)
			telemetry.mu.Lock()
			telemetryLocked := true
			defer func() {
				if telemetryLocked {
					telemetry.mu.Unlock()
				}
			}()
			svc := NewProxyPoolCandidateService(repo, &proxyPoolCandidateProberStub{err: errors.New("probe failed")}).WithTelemetry(telemetry).withObservabilityWriter(writer)
			proxy := &Proxy{
				ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
				PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
				PoolCandidateFailureCooldownSeconds: 30, PoolCandidateProbeConcurrency: 1,
			}

			probeDone := make(chan error, 1)
			go func() {
				_, err := svc.probeAssignmentCandidates(context.Background(), proxy, []ProxyPoolMember{member})
				probeDone <- err
			}()
			<-persistStarted
			close(persistBlock)

			state := svc.stateFor(proxy.ID)
			require.Eventually(t, func() bool {
				state.mu.Lock()
				_, committed := state.probeFailures[member.ID]
				state.mu.Unlock()
				return committed
			}, time.Second, time.Millisecond, "probe failure must reach its final memory commit")

			if reset {
				svc.ResetPool(proxy.ID)
			} else {
				svc.RemoveMember(proxy.ID, member.ID)
			}

			require.Len(t, writer.queue, 1, "final memory commit must enqueue connectivity before RemoveMember/ResetPool can linearize")
			write := <-writer.queue
			require.Equal(t, proxyPoolMemberObservabilityWriteConnectivity, write.kind)
			require.Equal(t, proxy.ID, write.poolID)
			require.Equal(t, member.ID, write.memberID)
			require.Equal(t, ProxyPoolMemberConnectivityUnreachable, write.connectivity.Status)

			telemetry.mu.Unlock()
			telemetryLocked = false
			require.NoError(t, <-probeDone)
		})
	}
}

func TestProxyPoolCandidateServiceRemoveAndResetDoNotBlockOnProbePersistenceOrAcceptLateResult(t *testing.T) {
	for _, probeFailure := range []bool{false, true} {
		for _, reset := range []bool{false, true} {
			name := "success_remove"
			if probeFailure {
				name = "failure_remove"
			}
			if reset {
				name = "success_reset"
				if probeFailure {
					name = "failure_reset"
				}
			}
			t.Run(name, func(t *testing.T) {
				member := proxyPoolCandidateTestMembers(9, 1)[0]
				persistStarted := make(chan struct{})
				persistBlock := make(chan struct{})
				repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{member}}
				prober := &proxyPoolCandidateProberStub{}
				if probeFailure {
					prober.err = errors.New("probe failed")
					repo.probeFailureStarted = persistStarted
					repo.probeFailureBlock = persistBlock
				} else {
					repo.probeSuccessStarted = persistStarted
					repo.probeSuccessBlock = persistBlock
				}
				writer := &proxyPoolMemberObservabilityWriter{
					cache:  &proxyPoolMemberObservabilityCacheStub{},
					queue:  make(chan proxyPoolMemberObservabilityWrite, 1),
					stopCh: make(chan struct{}),
				}
				telemetry := NewProxyPoolTelemetry(10)
				svc := NewProxyPoolCandidateService(repo, prober).WithTelemetry(telemetry).withObservabilityWriter(writer)
				proxy := &Proxy{
					ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
					PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
					PoolCandidateFailureCooldownSeconds: 30, PoolCandidateProbeConcurrency: 1,
				}

				probeDone := make(chan error, 1)
				go func() {
					_, err := svc.probeAssignmentCandidates(context.Background(), proxy, []ProxyPoolMember{member})
					probeDone <- err
				}()
				<-persistStarted

				actionDone := make(chan struct{})
				go func() {
					if reset {
						svc.ResetPool(proxy.ID)
					} else {
						svc.RemoveMember(proxy.ID, member.ID)
					}
					close(actionDone)
				}()
				select {
				case <-actionDone:
				case <-time.After(time.Second):
					t.Fatal("probe persistence held the candidate state lock")
				}

				state := svc.stateFor(proxy.ID)
				state.mu.Lock()
				_, ready := state.entries[member.ID]
				_, failed := state.probeFailures[member.ID]
				_, removed := state.removed[member.ID]
				state.mu.Unlock()
				require.False(t, ready)
				require.False(t, failed)
				require.Equal(t, !reset, removed)
				require.Empty(t, writer.queue, "RemoveMember/ResetPool during persistence must prevent connectivity enqueue")
				require.Empty(t, telemetry.MemberRuntime(proxy.ID, member.ID).LastEventType)

				close(persistBlock)
				require.NoError(t, <-probeDone)

				state.mu.Lock()
				_, ready = state.entries[member.ID]
				_, failed = state.probeFailures[member.ID]
				_, removed = state.removed[member.ID]
				state.mu.Unlock()
				require.False(t, ready, "late persistence completion must not refill memory")
				require.False(t, failed, "late persistence completion must not refill failure state")
				require.Equal(t, !reset, removed)
				require.Empty(t, writer.queue, "late persistence completion must not enqueue connectivity")
				require.Empty(t, telemetry.MemberRuntime(proxy.ID, member.ID).LastEventType, "late persistence completion must not emit telemetry")
				if probeFailure {
					require.Len(t, repo.ProbeFailures(), 1)
				} else {
					require.Len(t, repo.ProbeSuccesses(), 1)
				}
			})
		}
	}
}

func TestProxyPoolCandidateServiceAssignmentOnDemandProbeStopsAtBatchBudget(t *testing.T) {
	repo := &proxyPoolCandidateRepoStub{probeListFunc: func(call int, _ ProxyPoolCandidateProbeQuery) ([]ProxyPoolMember, error) {
		member := proxyPoolCandidateTestMembers(9, 1)[0]
		member.ID = int64(call)
		return []ProxyPoolMember{member}, nil
	}}
	prober := &proxyPoolCandidateProberStub{err: errors.New("probe failed")}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxy := &Proxy{
		ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
		PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
		PoolCandidateProbeConcurrency: 1,
	}

	ready, err := svc.AssignmentReadyMembers(context.Background(), proxy, time.Now(), ProxyPoolAssignmentCandidateQuery{
		Limit: 1, Minimum: 1, AllowOnDemandProbe: true,
	})

	require.ErrorIs(t, err, ErrNoProxyPoolMembersAvailable)
	require.Empty(t, ready)
	require.Equal(t, proxyPoolAssignmentMaxScanBatches, repo.ProbeListCallCount())
	require.Equal(t, proxyPoolAssignmentMaxScanBatches, prober.CallCount())
	for _, query := range repo.ProbeQueries() {
		require.LessOrEqual(t, len(query.ExcludeMemberIDs), proxyPoolAssignmentMaxScanMembers)
	}
}

func TestProxyPoolCandidateServiceAssignmentOnDemandProbeStopsOnRepeatedCandidate(t *testing.T) {
	member := proxyPoolCandidateTestMembers(9, 1)[0]
	repo := &proxyPoolCandidateRepoStub{probeListFunc: func(_ int, _ ProxyPoolCandidateProbeQuery) ([]ProxyPoolMember, error) {
		return []ProxyPoolMember{member}, nil
	}}
	prober := &proxyPoolCandidateProberStub{err: errors.New("probe failed")}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxy := &Proxy{
		ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
		PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
		PoolCandidateProbeConcurrency: 1,
	}

	ready, err := svc.AssignmentReadyMembers(context.Background(), proxy, time.Now(), ProxyPoolAssignmentCandidateQuery{
		Limit: 1, Minimum: 1, AllowOnDemandProbe: true,
	})

	require.ErrorIs(t, err, ErrNoProxyPoolMembersAvailable)
	require.Empty(t, ready)
	require.Equal(t, 2, repo.ProbeListCallCount())
	require.Equal(t, 1, prober.CallCount())
}

func TestProxyPoolCandidateServiceAssignmentSkipsGeo(t *testing.T) {
	member := proxyPoolCandidateTestMembers(9, 1)[0]
	prober := &proxyPoolCandidateProberStub{exitInfo: &ProxyExitInfo{IP: "203.0.113.9"}}
	geoCache := &proxyPoolMemberGeoCacheStub{}
	svc := NewProxyPoolCandidateService(&proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{member}}, prober).WithMemberGeoCache(geoCache)
	proxy := &Proxy{
		ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
		PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
		PoolCandidateProbeConcurrency: 1,
	}

	ready, err := svc.AssignmentReadyMembers(context.Background(), proxy, time.Now(), ProxyPoolAssignmentCandidateQuery{
		Limit: 1, Minimum: 1, AllowOnDemandProbe: true,
	})

	require.NoError(t, err)
	require.Len(t, ready, 1)
	require.Zero(t, prober.GeoCallCount())
	require.Empty(t, geoCache.Writes())
}

func TestProxyPoolCandidateServiceAssignmentProbeReturnsCachedEntryImmediately(t *testing.T) {
	member := proxyPoolCandidateTestMembers(9, 1)[0]
	svc := NewProxyPoolCandidateService(&proxyPoolCandidateRepoStub{}, &proxyPoolCandidateProberStub{})
	proxy := &Proxy{
		ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
		PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
		PoolCandidateProbeConcurrency: 1,
	}
	state := svc.stateFor(proxy.ID)
	now := time.Now()
	state.mu.Lock()
	state.entries[member.ID] = proxyPoolCandidateEntry{Member: member, VerifiedAt: now, ExpiresAt: now.Add(time.Minute)}
	state.mu.Unlock()

	type outcome struct {
		members []ProxyPoolMember
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		members, err := svc.probeAssignmentCandidates(context.Background(), proxy, []ProxyPoolMember{member})
		done <- outcome{members: members, err: err}
	}()

	select {
	case result := <-done:
		require.NoError(t, result.err)
		require.Equal(t, []int64{member.ID}, []int64{result.members[0].ID})
	case <-time.After(250 * time.Millisecond):
		t.Fatal("cached assignment probe deadlocked on candidate state mutex")
	}
}

func TestProxyPoolCandidateServiceProbeCandidatesBoundsConcurrentGeoByWorkers(t *testing.T) {
	members := proxyPoolCandidateTestMembers(9, 4)
	geoBlock := make(chan struct{})
	var releaseGeo sync.Once
	release := func() { releaseGeo.Do(func() { close(geoBlock) }) }
	t.Cleanup(release)
	prober := &proxyPoolCandidateProberStub{geoBlock: geoBlock, exitInfo: &ProxyExitInfo{IP: "203.0.113.9"}}
	svc := NewProxyPoolCandidateService(&proxyPoolCandidateRepoStub{}, prober).WithMemberGeoCache(&proxyPoolMemberGeoCacheStub{})
	proxy := &Proxy{
		ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
		PoolCandidateSize: 4, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
		PoolCandidateProbeConcurrency: 2,
	}
	type result struct {
		members []ProxyPoolMember
		err     error
	}
	done := make(chan result, 1)
	go func() {
		ready, err := svc.probeCandidates(context.Background(), proxy, members, true)
		done <- result{members: ready, err: err}
	}()

	require.Eventually(t, func() bool { return prober.GeoActive() == 2 }, time.Second, time.Millisecond)
	require.Equal(t, 2, prober.GeoCallCount(), "blocked geo work must keep later jobs inside the worker bound")
	require.Equal(t, 2, prober.GeoMaxActive(), "geo must run concurrently rather than in the collector")
	release()

	outcome := <-done
	require.NoError(t, outcome.err)
	require.Len(t, outcome.members, len(members))
	require.Equal(t, len(members), prober.GeoCallCount())
	require.LessOrEqual(t, prober.GeoMaxActive(), proxy.PoolCandidateProbeConcurrency)
}

func TestProxyPoolCandidateServiceProbeCandidatesUsesBoundedWorkers(t *testing.T) {
	members := proxyPoolCandidateTestMembers(9, proxyPoolAssignmentMaxScanMembers)
	block := make(chan struct{})
	prober := &proxyPoolCandidateProberStub{block: block}
	svc := NewProxyPoolCandidateService(&proxyPoolCandidateRepoStub{}, prober)
	proxy := &Proxy{
		ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
		PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
		PoolCandidateProbeConcurrency: 4,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	before := runtime.NumGoroutine()
	done := make(chan error, 1)
	go func() {
		_, err := svc.probeAssignmentCandidates(ctx, proxy, members)
		done <- err
	}()

	require.Eventually(t, func() bool { return prober.Active() == proxy.PoolCandidateProbeConcurrency }, time.Second, time.Millisecond)
	require.Less(t, runtime.NumGoroutine()-before, 100, "a bounded batch must not create one goroutine per candidate")
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	require.Eventually(t, func() bool { return prober.Active() == 0 }, time.Second, time.Millisecond)
}

func TestProxyPoolCandidateServiceProbeCandidatesReturnsCompletionOrder(t *testing.T) {
	members := proxyPoolCandidateTestMembers(9, 4)
	first := make(chan struct{})
	second := make(chan struct{})
	third := make(chan struct{})
	prober := &proxyPoolCandidateProberStub{blocksByMember: map[int64]<-chan struct{}{1: first, 2: second, 3: third}}
	svc := NewProxyPoolCandidateService(&proxyPoolCandidateRepoStub{}, prober)
	proxy := &Proxy{
		ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
		PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
		PoolCandidateProbeConcurrency: 2,
	}
	type result struct {
		members []ProxyPoolMember
		err     error
	}
	done := make(chan result, 1)
	go func() {
		ready, err := svc.probeAssignmentCandidates(context.Background(), proxy, members)
		done <- result{members: ready, err: err}
	}()

	require.Eventually(t, func() bool { return prober.Active() == 2 }, time.Second, time.Millisecond)
	close(second)
	require.Eventually(t, func() bool { return prober.CallCountForMember(3) == 1 }, time.Second, time.Millisecond)
	close(third)
	require.Eventually(t, func() bool { return prober.CallCountForMember(4) == 1 }, time.Second, time.Millisecond)
	close(first)
	outcome := <-done
	require.NoError(t, outcome.err)
	require.Equal(t, []int64{2, 3}, []int64{outcome.members[0].ID, outcome.members[1].ID})
	require.ElementsMatch(t, []int64{1, 4}, []int64{outcome.members[2].ID, outcome.members[3].ID})
}

func TestProxyPoolCandidateServiceConcurrentAssignmentProbeSharesWorkAndLimit(t *testing.T) {
	members := proxyPoolCandidateTestMembers(9, 8)
	block := make(chan struct{})
	prober := &proxyPoolCandidateProberStub{block: block}
	svc := NewProxyPoolCandidateService(&proxyPoolCandidateRepoStub{}, prober)
	proxy := &Proxy{
		ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true,
		PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300,
		PoolCandidateProbeConcurrency: 2,
	}
	results := make(chan []ProxyPoolMember, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			ready, err := svc.probeAssignmentCandidates(context.Background(), proxy, members)
			results <- ready
			errs <- err
		}()
	}
	require.Eventually(t, func() bool { return prober.Active() == 2 }, time.Second, time.Millisecond)
	close(block)

	for i := 0; i < 2; i++ {
		select {
		case err := <-errs:
			require.NoError(t, err)
		case <-time.After(time.Second):
			t.Fatal("concurrent shared assignment probe deadlocked")
		}
		select {
		case ready := <-results:
			require.Len(t, ready, 8)
		case <-time.After(time.Second):
			t.Fatal("concurrent shared assignment probe did not return results")
		}
	}
	require.Equal(t, 8, prober.CallCount())
	require.LessOrEqual(t, prober.MaxActive(), 2)
	for _, member := range members {
		require.Equal(t, 1, prober.CallCountForMember(member.ID), "member %d must not be probed twice", member.ID)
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

func TestProxyPoolCandidateServiceBusinessFailureTracksCooldownWithoutIncrementingProbeFailures(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolCandidateRepoStub{probeMembers: []ProxyPoolMember{{ID: 101, ProxyID: 9, NormalizedURL: "socks5h://business.example:1080", Status: ProxyPoolMemberStatusActive, Enabled: true}}}
	prober := &proxyPoolCandidateProberStub{err: errors.New("probe timeout")}
	svc := NewProxyPoolCandidateService(repo, prober)
	proxy := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolCandidateEnabled: true, PoolCandidateEnabledSet: true, PoolCandidateSize: 1, PoolCandidateRefillBelow: 1, PoolCandidateEntryTTLSeconds: 300, PoolCandidateFailureCooldownSeconds: 30}

	svc.ReportMemberFailure(9, 101, now.Add(time.Minute))
	_ = svc.refillPool(context.Background(), proxy, now)
	probeQueries := repo.ProbeQueries()
	if last := probeQueries[len(probeQueries)-1]; !proxyPoolCandidateTestContainsID(last.ExcludeMemberIDs, 101) {
		t.Fatalf("business failure cooldown must exclude the member until disabledUntil: %+v", probeQueries)
	}
	_ = svc.refillPool(context.Background(), proxy, now.Add(2*time.Minute))
	probeQueries = repo.ProbeQueries()
	if last := probeQueries[len(probeQueries)-1]; proxyPoolCandidateTestContainsID(last.ExcludeMemberIDs, 101) {
		t.Fatalf("expired business cooldown must not count toward probe failure quarantine: %+v", probeQueries)
	}
}

func proxyPoolCandidateTestMembers(poolID int64, count int) []ProxyPoolMember {
	members := make([]ProxyPoolMember, 0, count)
	for i := 1; i <= count; i++ {
		members = append(members, ProxyPoolMember{
			ID: int64(i), ProxyID: poolID, NormalizedURL: "socks5h://candidate.example:1080", Scheme: ProxyProtocolSOCKS5,
			Status: ProxyPoolMemberStatusActive, Enabled: true, SortOrder: i,
		})
	}
	return members
}

func proxyPoolCandidateTestIDSet(ids []int64) map[int64]struct{} {
	out := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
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
