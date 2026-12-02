package service

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

var ErrProxyPoolCandidateDisabled = errors.New("proxy pool candidate disabled")

const (
	proxyPoolCandidateProbeFailureQuarantineThreshold = 3
	proxyPoolCandidateProbeFailureQuarantineDuration  = 24 * time.Hour
	proxyPoolCandidatePersistenceTimeout              = 100 * time.Millisecond
	proxyPoolAssignmentProbeHardTimeout               = 15 * time.Second
)

type ProxyPoolCandidateService struct {
	repo                ProxyPoolMemberCandidateRepository
	prober              ProxyPoolCandidateProber
	geoCache            ProxyPoolMemberGeoCache
	observabilityWriter *proxyPoolMemberObservabilityWriter
	telemetry           *ProxyPoolTelemetry

	mu     sync.Mutex
	pools  map[int64]*proxyPoolCandidateState
	refill singleflight.Group
	probes singleflight.Group

	workerOnce sync.Once
	stopOnce   sync.Once
	stopCh     chan struct{}
}

type ProxyPoolActiveProxyRepository interface {
	ListActive(ctx context.Context) ([]Proxy, error)
}

type proxyPoolCandidateStats struct {
	Enabled              bool      `json:"enabled"`
	ReadyCount           int       `json:"ready_count"`
	ProbingCount         int       `json:"probing_count"`
	ProbeFailureCount    int       `json:"probe_failure_count"`
	QuarantinedCount     int       `json:"quarantined_count"`
	CandidateSize        int       `json:"candidate_size"`
	RefillBelow          int       `json:"refill_below"`
	EntryTTLSeconds      int       `json:"entry_ttl_seconds"`
	ProbeIntervalSeconds int       `json:"probe_interval_seconds"`
	ProbeTimeoutSeconds  int       `json:"probe_timeout_seconds"`
	ProbeConcurrency     int       `json:"probe_concurrency"`
	LastRefillAt         time.Time `json:"last_refill_at,omitempty"`
}

type ProxyPoolCandidateStats = proxyPoolCandidateStats

type proxyPoolCandidateState struct {
	mu            sync.Mutex
	epoch         uint64
	generations   map[int64]uint64
	removed       map[int64]struct{}
	entries       map[int64]proxyPoolCandidateEntry
	activeProbes  int
	probeFailures map[int64]proxyPoolCandidateProbeFailureState
	disabledUntil map[int64]time.Time
	probeChanged  chan struct{}
	lastProxy     *Proxy
	lastRefillAt  time.Time
}

type proxyPoolCandidateProbeFailureState struct {
	ConsecutiveFailures int
	QuarantinedUntil    time.Time
}

type proxyPoolCandidateEntry struct {
	Member     ProxyPoolMember
	VerifiedAt time.Time
	ExpiresAt  time.Time
	LatencyMs  int
}

func NewProxyPoolCandidateService(repo ProxyPoolMemberCandidateRepository, prober ProxyPoolCandidateProber) *ProxyPoolCandidateService {
	if prober == nil {
		prober = HTTPProxyPoolCandidateProber{}
	}
	return &ProxyPoolCandidateService{repo: repo, prober: prober, pools: make(map[int64]*proxyPoolCandidateState), stopCh: make(chan struct{})}
}

func (s *ProxyPoolCandidateService) WithTelemetry(telemetry *ProxyPoolTelemetry) *ProxyPoolCandidateService {
	if s == nil {
		return nil
	}
	s.telemetry = telemetry
	return s
}

func (s *ProxyPoolCandidateService) Start() {
	if s == nil {
		return
	}
	s.workerOnce.Do(func() {
		go s.runWorker()
	})
}

func (s *ProxyPoolCandidateService) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() { close(s.stopCh) })
}

func (s *ProxyPoolCandidateService) InitializeActivePools(ctx context.Context, proxyRepo ProxyPoolActiveProxyRepository, now time.Time) error {
	if s == nil || proxyRepo == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	proxies, err := proxyRepo.ListActive(ctx)
	if err != nil {
		return err
	}
	poolCount := 0
	enabledCount := 0
	for i := range proxies {
		proxy := proxies[i]
		if !proxy.IsPool() {
			continue
		}
		poolCount++
		ApplyProxyPoolDefaults(&proxy)
		if !proxy.PoolCandidateEnabled {
			continue
		}
		enabledCount++
		if err := s.refillPool(ctx, &proxy, now); err != nil && !errors.Is(err, ErrProxyPoolCandidateDisabled) {
			return err
		}
	}
	slog.Info("proxy pool warm pool startup initialization completed", "active_pools", poolCount, "enabled_pools", enabledCount)
	return nil
}



func (s *ProxyPoolCandidateService) Stats(proxy *Proxy, now time.Time) ProxyPoolCandidateStats {
	stats := ProxyPoolCandidateStats{}
	if proxy == nil || !proxy.IsPool() {
		return stats
	}
	proxy = cloneProxy(proxy)
	ApplyProxyPoolDefaults(proxy)
	stats.Enabled = proxy.PoolCandidateEnabled
	stats.CandidateSize = proxy.PoolCandidateSize
	stats.RefillBelow = proxy.PoolCandidateRefillBelow
	stats.EntryTTLSeconds = proxy.PoolCandidateEntryTTLSeconds
	stats.ProbeIntervalSeconds = proxy.PoolCandidateProbeIntervalSeconds
	stats.ProbeTimeoutSeconds = proxy.PoolCandidateProbeTimeoutSeconds
	stats.ProbeConcurrency = proxy.PoolCandidateProbeConcurrency
	if s == nil || !stats.Enabled {
		return stats
	}
	if now.IsZero() {
		now = time.Now()
	}
	state := s.stateFor(proxy.ID)
	state.mu.Lock()
	defer state.mu.Unlock()
	s.cleanupUnavailableLocked(state, now)
	stats.ReadyCount = len(s.readyLocked(state, now))
	stats.ProbingCount = state.activeProbes
	stats.ProbeFailureCount = len(state.probeFailures)
	for _, failure := range state.probeFailures {
		if failure.QuarantinedUntil.After(now) {
			stats.QuarantinedCount++
		}
	}
	stats.LastRefillAt = state.lastRefillAt
	return stats
}

func (s *ProxyPoolCandidateService) refillPoolAsync(proxy *Proxy) {
	if s == nil || proxy == nil {
		return
	}
	proxy = cloneProxy(proxy)
	now := time.Now()
	key := proxyPoolFormatInt(proxy.ID)
	_ = s.refill.DoChan(key, func() (any, error) {
		return nil, s.refillPoolOnce(context.Background(), proxy, now)
	})
}

func (s *ProxyPoolCandidateService) ReportMemberFailure(poolID, memberID int64, disabledUntil time.Time) {
	if s == nil || poolID == 0 || memberID == 0 {
		return
	}
	state := s.stateFor(poolID)
	state.mu.Lock()
	defer state.mu.Unlock()
	delete(state.entries, memberID)
	if state.disabledUntil == nil {
		state.disabledUntil = make(map[int64]time.Time)
	}
	state.disabledUntil[memberID] = disabledUntil
}



func (s *ProxyPoolCandidateService) refillPool(ctx context.Context, proxy *Proxy, now time.Time) error {
	proxy = proxyPoolCandidateProxySnapshot(proxy)
	if s == nil || s.repo == nil || s.prober == nil || proxy == nil {
		return ErrProxyPoolCandidateDisabled
	}
	ApplyProxyPoolDefaults(proxy)
	if !proxy.PoolCandidateEnabled {
		return ErrProxyPoolCandidateDisabled
	}
	key := proxyPoolFormatInt(proxy.ID)
	_, err, _ := s.refill.Do(key, func() (any, error) {
		return nil, s.refillPoolOnce(ctx, proxy, now)
	})
	return err
}

func (s *ProxyPoolCandidateService) refillPoolOnce(ctx context.Context, proxy *Proxy, now time.Time) error {
	if now.IsZero() {
		now = time.Now()
	}
	state := s.stateFor(proxy.ID)
	state.mu.Lock()
	state.lastProxy = cloneProxy(proxy)
	state.lastRefillAt = now
	s.cleanupUnavailableLocked(state, now)
	readyCount := s.freshReadyCountLocked(state, now)
	if readyCount >= proxy.PoolCandidateSize {
		state.mu.Unlock()
		return nil
	}
	exclude := s.candidateExcludeLocked(state, now)
	needed := proxy.PoolCandidateSize - readyCount
	limit := proxy.PoolCandidateScanBatchSize
	if limit <= 0 || limit < needed {
		limit = needed
	}
	state.mu.Unlock()

	persistedReady, err := s.repo.ListPersistedReadyMembers(ctx, ProxyPoolPersistedReadyQuery{
		PoolID:           proxy.ID,
		Now:              now,
		Limit:            limit,
		ExcludeMemberIDs: exclude,
		EntryTTLSeconds:  proxy.PoolCandidateEntryTTLSeconds,
	})
	if err != nil {
		return err
	}
	if len(persistedReady) > 0 {
		s.hydratePersistedReady(state, persistedReady, now, proxy.PoolCandidateEntryTTLSeconds, proxy.PoolCandidateSize)
	}

	state.mu.Lock()
	s.cleanupUnavailableLocked(state, now)
	readyCount = s.freshReadyCountLocked(state, now)
	if readyCount >= proxy.PoolCandidateSize {
		state.mu.Unlock()
		return nil
	}
	exclude = s.candidateExcludeLocked(state, now)
	needed = proxy.PoolCandidateSize - readyCount
	limit = proxy.PoolCandidateScanBatchSize
	if limit <= 0 || limit < needed {
		limit = needed
	}
	state.mu.Unlock()

	candidates, err := s.repo.ListCandidateProbeMembers(ctx, ProxyPoolCandidateProbeQuery{PoolID: proxy.ID, Now: now, Limit: limit, ExcludeMemberIDs: exclude})
	if err != nil {
		return err
	}
	if len(candidates) == 0 {
		return nil
	}
	if len(candidates) > needed {
		candidates = candidates[:needed]
	}
	_, err = s.probeCandidates(ctx, proxy, candidates, true)
	return err
}

func (s *ProxyPoolCandidateService) runWorker() {
	ticker := time.NewTicker(time.Duration(DefaultProxyPoolCandidateProbeIntervalSeconds) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.maintainPools()
		case <-s.stopCh:
			return
		}
	}
}

func (s *ProxyPoolCandidateService) maintainPools() {
	if s == nil {
		return
	}
	now := time.Now()
	s.mu.Lock()
	states := make([]*proxyPoolCandidateState, 0, len(s.pools))
	for _, state := range s.pools {
		states = append(states, state)
	}
	s.mu.Unlock()
	for _, state := range states {
		state.mu.Lock()
		proxy := cloneProxy(state.lastProxy)
		state.mu.Unlock()
		if proxy == nil {
			continue
		}
		_ = s.refillPool(context.Background(), proxy, now)
	}
}

func (s *ProxyPoolCandidateService) stateFor(poolID int64) *proxyPoolCandidateState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pools == nil {
		s.pools = make(map[int64]*proxyPoolCandidateState)
	}
	state, ok := s.pools[poolID]
	if !ok {
		state = &proxyPoolCandidateState{
			generations:   make(map[int64]uint64),
			removed:       make(map[int64]struct{}),
			entries:       make(map[int64]proxyPoolCandidateEntry),
			probeFailures: make(map[int64]proxyPoolCandidateProbeFailureState),
			disabledUntil: make(map[int64]time.Time),
			probeChanged:  make(chan struct{}),
		}
		s.pools[poolID] = state
	}
	return state
}

func (s *ProxyPoolCandidateService) candidateExcludeLocked(state *proxyPoolCandidateState, now time.Time) []int64 {
	exclude := make([]int64, 0, len(state.removed)+len(state.entries)+len(state.probeFailures)+len(state.disabledUntil))
	for id := range state.removed {
		exclude = append(exclude, id)
	}
	for id, entry := range state.entries {
		if entry.ExpiresAt.After(now) {
			exclude = append(exclude, id)
		}
	}
	for id, failure := range state.probeFailures {
		if failure.QuarantinedUntil.IsZero() || !failure.QuarantinedUntil.After(now) {
			if !failure.QuarantinedUntil.IsZero() {
				delete(state.probeFailures, id)
			}
			continue
		}
		exclude = append(exclude, id)
	}
	for id, disabledUntil := range state.disabledUntil {
		if disabledUntil.After(now) {
			exclude = append(exclude, id)
		} else {
			delete(state.disabledUntil, id)
		}
	}
	return exclude
}

func (s *ProxyPoolCandidateService) hydratePersistedReady(state *proxyPoolCandidateState, members []ProxyPoolMember, now time.Time, entryTTLSeconds int, maxSize int) {
	if entryTTLSeconds <= 0 {
		entryTTLSeconds = DefaultProxyPoolCandidateEntryTTLSeconds
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	for _, member := range members {
		if _, removed := state.removed[member.ID]; removed {
			continue
		}
		if member.LastCheckedAt == nil || member.LastError != nil {
			continue
		}
		if disabledUntil, disabled := state.disabledUntil[member.ID]; disabled && disabledUntil.After(now) {
			continue
		}
		expiresAt := member.LastCheckedAt.Add(time.Duration(entryTTLSeconds) * time.Second)
		if !expiresAt.After(now) {
			continue
		}
		if _, exists := state.entries[member.ID]; exists {
			continue
		}
		if maxSize > 0 && len(s.readyLocked(state, now)) >= maxSize {
			return
		}
		latencyMs := 0
		if member.LatencyMs != nil {
			latencyMs = *member.LatencyMs
		}
		clearProxyPoolMemberGeo(&member)
		state.entries[member.ID] = proxyPoolCandidateEntry{Member: member, VerifiedAt: *member.LastCheckedAt, ExpiresAt: expiresAt, LatencyMs: latencyMs}
	}
}

func (s *ProxyPoolCandidateService) cleanupUnavailableLocked(state *proxyPoolCandidateState, now time.Time) {
	for id, entry := range state.entries {
		disabledUntil := state.disabledUntil[id]
		if !proxyPoolCandidateBasicHealthy(entry.Member, now) || disabledUntil.After(now) {
			delete(state.entries, id)
		}
	}
	for id, failure := range state.probeFailures {
		if !failure.QuarantinedUntil.IsZero() && !failure.QuarantinedUntil.After(now) {
			delete(state.probeFailures, id)
		}
	}
	for id, disabledUntil := range state.disabledUntil {
		if !disabledUntil.After(now) {
			delete(state.disabledUntil, id)
		}
	}
}

func (s *ProxyPoolCandidateService) freshReadyCountLocked(state *proxyPoolCandidateState, now time.Time) int {
	count := 0
	for id, entry := range state.entries {
		if entry.ExpiresAt.After(now) && proxyPoolCandidateBasicHealthy(entry.Member, now) && !state.disabledUntil[id].After(now) {
			count++
		}
	}
	return count
}

func (s *ProxyPoolCandidateService) readyLocked(state *proxyPoolCandidateState, now time.Time) []ProxyPoolMember {
	out := make([]ProxyPoolMember, 0, len(state.entries))
	for id, entry := range state.entries {
		if !entry.ExpiresAt.After(now) || !proxyPoolCandidateBasicHealthy(entry.Member, now) || state.disabledUntil[id].After(now) {
			delete(state.entries, id)
			continue
		}
		out = append(out, entry.Member)
	}
	return out
}

func cloneProxy(proxy *Proxy) *Proxy {
	if proxy == nil {
		return nil
	}
	out := *proxy
	out.PoolSwitchStatusCodes = append([]int(nil), proxy.PoolSwitchStatusCodes...)
	return &out
}
