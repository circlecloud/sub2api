package service

import (
	"context"
	"errors"
	"fmt"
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

func (s *ProxyPoolCandidateService) WithMemberGeoCache(cache ProxyPoolMemberGeoCache) *ProxyPoolCandidateService {
	if s == nil {
		return nil
	}
	s.geoCache = cache
	return s
}

func (s *ProxyPoolCandidateService) withObservabilityWriter(writer *proxyPoolMemberObservabilityWriter) *ProxyPoolCandidateService {
	if s == nil {
		return nil
	}
	s.observabilityWriter = writer
	return s
}

func (s *ProxyPoolCandidateService) setConnectivityState(proxy *Proxy, memberID int64, state ProxyPoolMemberConnectivityState) {
	if s == nil || s.observabilityWriter == nil || proxy == nil {
		return
	}
	s.observabilityWriter.enqueueConnectivity(proxy.ID, memberID, state, proxyPoolMemberConnectivityTTL(proxy))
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

type proxyPoolReadyQuery struct {
	limit            int
	excludeMemberIDs []int64
	assignment       bool
}

func (s *ProxyPoolCandidateService) ReadyMembers(ctx context.Context, proxy *Proxy, now time.Time) ([]ProxyPoolMember, error) {
	proxy = proxyPoolCandidateProxySnapshot(proxy)
	limit := 0
	if proxy != nil {
		limit = proxy.PoolCandidateSize
	}
	return s.readyMembers(ctx, proxy, now, proxyPoolReadyQuery{limit: limit})
}

func (s *ProxyPoolCandidateService) AssignmentReadyMembers(ctx context.Context, proxy *Proxy, now time.Time, query ProxyPoolAssignmentCandidateQuery) ([]ProxyPoolMember, error) {
	return s.assignmentReadyMembers(ctx, proxyPoolCandidateProxySnapshot(proxy), now, query)
}

func (s *ProxyPoolCandidateService) assignmentReadyMembers(ctx context.Context, proxy *Proxy, now time.Time, query ProxyPoolAssignmentCandidateQuery) ([]ProxyPoolMember, error) {
	if s == nil || s.repo == nil || s.prober == nil || proxy == nil || !proxy.IsPool() {
		return nil, ErrProxyPoolCandidateDisabled
	}
	if !proxy.PoolCandidateEnabled {
		return nil, ErrProxyPoolCandidateDisabled
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if now.IsZero() {
		now = time.Now()
	}
	ctx, cancel := context.WithTimeout(ctx, proxyPoolAssignmentProbeHardTimeout)
	defer cancel()

	query.ExistingMemberIDs = proxyPoolBoundedMemberIDs(query.ExistingMemberIDs, proxyPoolAssignmentMaxScanMembers)
	query.ExcludeMemberIDs = proxyPoolBoundedMemberIDs(query.ExcludeMemberIDs, proxyPoolAssignmentMaxScanMembers)
	limit := query.Limit
	if limit <= 0 {
		limit = proxy.PoolCandidateScanBatchSize
	}
	if limit <= 0 {
		limit = DefaultProxyPoolCandidateScanBatchSize
	}
	limit = min(limit, proxyPoolAssignmentMaxScanBatchSize)
	minimum := query.Minimum
	if minimum <= 0 || minimum > limit {
		minimum = limit
	}

	state := s.stateFor(proxy.ID)
	state.mu.Lock()
	state.lastProxy = cloneProxy(proxy)
	s.cleanupUnavailableLocked(state, now)
	state.mu.Unlock()

	seen := make(map[int64]struct{}, min(len(query.ExcludeMemberIDs)+limit, proxyPoolAssignmentMaxScanMembers))
	for _, memberID := range query.ExcludeMemberIDs {
		seen[memberID] = struct{}{}
	}
	ready := make([]ProxyPoolMember, 0, limit)
	readyIDs := make(map[int64]struct{}, limit)
	appendReady := func(member ProxyPoolMember, scanned bool) {
		if len(ready) >= limit || member.ID <= 0 || !proxyPoolCandidateBasicHealthy(member, now) {
			return
		}
		if _, exists := readyIDs[member.ID]; exists {
			return
		}
		if _, exists := seen[member.ID]; exists && !scanned {
			return
		}
		state.mu.Lock()
		unavailable := s.assignmentMemberUnavailableLocked(state, member.ID, now)
		state.mu.Unlock()
		if unavailable {
			return
		}
		clearProxyPoolMemberGeo(&member)
		ready = append(ready, member)
		readyIDs[member.ID] = struct{}{}
		seen[member.ID] = struct{}{}
	}
	appendOrdered := func(members []ProxyPoolMember, memberIDs []int64, scanned bool) {
		byID := proxyPoolMembersByID(members)
		for _, memberID := range memberIDs {
			if member, ok := byID[memberID]; ok {
				appendReady(member, scanned)
			}
		}
	}
	partialOrError := func(err error) ([]ProxyPoolMember, error) {
		if len(ready) > 0 {
			return ready, nil
		}
		return nil, err
	}

	// Keep existing bindings first, using exact-ID memory and persistent reads.
	state.mu.Lock()
	existingMemory := make([]ProxyPoolMember, 0, min(len(query.ExistingMemberIDs), minimum))
	for _, memberID := range query.ExistingMemberIDs {
		if len(existingMemory) >= minimum {
			break
		}
		if entry, ok := state.entries[memberID]; ok && entry.ExpiresAt.After(now) && proxyPoolCandidateBasicHealthy(entry.Member, now) && !state.disabledUntil[memberID].After(now) {
			existingMemory = append(existingMemory, entry.Member)
		}
	}
	state.mu.Unlock()
	appendOrdered(existingMemory, query.ExistingMemberIDs, false)

	gap := minimum - len(ready)
	missing := proxyPoolMissingMemberIDs(query.ExistingMemberIDs, seen, gap)
	if gap > 0 && len(missing) > 0 {
		persisted, err := s.repo.ListPersistedReadyMembers(ctx, ProxyPoolPersistedReadyQuery{
			PoolID: proxy.ID, Now: now, Limit: gap, MemberIDs: missing,
			ExcludeMemberIDs: query.ExcludeMemberIDs, EntryTTLSeconds: proxy.PoolCandidateEntryTTLSeconds,
		})
		if err != nil {
			return partialOrError(err)
		}
		persistedReady := persisted[:0]
		for _, member := range persisted {
			if proxyPoolPersistedReadyMember(member, now, proxy.PoolCandidateEntryTTLSeconds) {
				persistedReady = append(persistedReady, member)
			}
		}
		appendOrdered(persistedReady, missing, false)
	}

	gap = minimum - len(ready)
	missing = proxyPoolMissingMemberIDs(query.ExistingMemberIDs, seen, gap)
	if query.AllowOnDemandProbe && gap > 0 && len(missing) > 0 && ctx.Err() == nil {
		members, err := s.repo.ListCandidateProbeMembers(ctx, ProxyPoolCandidateProbeQuery{
			PoolID: proxy.ID, Now: now, Limit: gap, MemberIDs: missing, ExcludeMemberIDs: query.ExcludeMemberIDs,
		})
		if err != nil {
			return partialOrError(err)
		}
		ordered := make([]ProxyPoolMember, 0, len(members))
		membersByID := proxyPoolMembersByID(members)
		for _, memberID := range missing {
			if member, ok := membersByID[memberID]; ok {
				seen[memberID] = struct{}{}
				ordered = append(ordered, member)
			}
		}
		probed, err := s.probeAssignmentCandidates(ctx, proxy, ordered)
		appendOrdered(probed, missing, true)
		if err != nil {
			return partialOrError(err)
		}
	}
	if query.ExistingOnly {
		if len(ready) > 0 {
			return ready, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, ErrNoProxyPoolMembersAvailable
	}

	state.mu.Lock()
	memory := s.assignmentReadyLocked(state, now, seen, limit-len(ready))
	state.mu.Unlock()
	for _, member := range memory {
		appendReady(member, false)
	}
	state.mu.Lock()
	for _, memberID := range s.candidateExcludeLocked(state, now) {
		if len(seen) >= proxyPoolAssignmentMaxScanMembers {
			break
		}
		seen[memberID] = struct{}{}
	}
	state.mu.Unlock()
	if len(ready) < limit && ctx.Err() == nil {
		persisted, err := s.repo.ListPersistedReadyMembers(ctx, ProxyPoolPersistedReadyQuery{
			PoolID: proxy.ID, Now: now, Limit: limit - len(ready), ExcludeMemberIDs: proxyPoolCandidateMemberIDs(seen),
			EntryTTLSeconds: proxy.PoolCandidateEntryTTLSeconds,
		})
		if err != nil {
			return partialOrError(err)
		}
		for _, member := range persisted {
			if proxyPoolPersistedReadyMember(member, now, proxy.PoolCandidateEntryTTLSeconds) {
				appendReady(member, false)
			}
		}
	}

	for batch := 0; query.AllowOnDemandProbe && len(ready) < minimum && ctx.Err() == nil && len(seen) < proxyPoolAssignmentMaxScanMembers && batch < proxyPoolAssignmentMaxScanBatches; batch++ {
		batchLimit := min(minimum-len(ready), proxyPoolAssignmentMaxScanBatchSize)
		batchLimit = min(batchLimit, proxyPoolAssignmentMaxScanMembers-len(seen))
		if batchLimit <= 0 {
			break
		}
		members, err := s.repo.ListCandidateProbeMembers(ctx, ProxyPoolCandidateProbeQuery{
			PoolID: proxy.ID, Now: now, Limit: batchLimit, ExcludeMemberIDs: proxyPoolCandidateMemberIDs(seen),
		})
		if err != nil {
			return partialOrError(err)
		}
		fresh := make([]ProxyPoolMember, 0, min(len(members), batchLimit))
		for _, member := range members {
			if member.ID <= 0 {
				continue
			}
			if _, exists := seen[member.ID]; exists {
				continue
			}
			seen[member.ID] = struct{}{}
			fresh = append(fresh, member)
			if len(fresh) >= batchLimit {
				break
			}
		}
		if len(fresh) == 0 {
			break
		}
		probed, err := s.probeAssignmentCandidates(ctx, proxy, fresh)
		for _, member := range probed {
			appendReady(member, true)
		}
		if err != nil {
			return partialOrError(err)
		}
	}
	if len(ready) > 0 {
		return ready, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, ErrNoProxyPoolMembersAvailable
}

func (s *ProxyPoolCandidateService) readyMembers(ctx context.Context, proxy *Proxy, now time.Time, query proxyPoolReadyQuery) ([]ProxyPoolMember, error) {
	if s == nil || s.repo == nil || proxy == nil || !proxy.IsPool() {
		return nil, ErrProxyPoolCandidateDisabled
	}
	ApplyProxyPoolDefaults(proxy)
	if !proxy.PoolCandidateEnabled {
		return nil, ErrProxyPoolCandidateDisabled
	}
	if now.IsZero() {
		now = time.Now()
	}
	limit := query.limit
	if limit <= 0 {
		if query.assignment {
			limit = proxy.PoolCandidateScanBatchSize
		} else {
			limit = proxy.PoolCandidateSize
		}
	}
	if limit <= 0 {
		limit = DefaultProxyPoolCandidateScanBatchSize
	}
	if query.assignment && limit > proxyPoolAssignmentMaxScanBatchSize {
		limit = proxyPoolAssignmentMaxScanBatchSize
	}

	excluded := make(map[int64]struct{}, len(query.excludeMemberIDs)+limit)
	for _, memberID := range query.excludeMemberIDs {
		if memberID > 0 && len(excluded) < proxyPoolAssignmentMaxScanMembers {
			excluded[memberID] = struct{}{}
		}
	}
	state := s.stateFor(proxy.ID)
	state.mu.Lock()
	state.lastProxy = cloneProxy(proxy)
	s.cleanupUnavailableLocked(state, now)
	ready := s.assignmentReadyLocked(state, now, excluded, limit)
	shouldRefill := s.freshReadyCountLocked(state, now) < proxy.PoolCandidateRefillBelow
	for _, memberID := range s.candidateExcludeLocked(state, now) {
		if len(excluded) >= proxyPoolAssignmentMaxScanMembers {
			break
		}
		excluded[memberID] = struct{}{}
	}
	state.mu.Unlock()

	for _, member := range ready {
		excluded[member.ID] = struct{}{}
	}
	if len(ready) < limit {
		persisted, err := s.repo.ListPersistedReadyMembers(ctx, ProxyPoolPersistedReadyQuery{
			PoolID:           proxy.ID,
			Now:              now,
			Limit:            limit - len(ready),
			ExcludeMemberIDs: proxyPoolCandidateMemberIDs(excluded),
			EntryTTLSeconds:  proxy.PoolCandidateEntryTTLSeconds,
		})
		if err != nil {
			return nil, err
		}
		for _, member := range persisted {
			if len(ready) >= limit {
				break
			}
			if _, skip := excluded[member.ID]; skip || !proxyPoolPersistedReadyMember(member, now, proxy.PoolCandidateEntryTTLSeconds) {
				continue
			}
			clearProxyPoolMemberGeo(&member)
			ready = append(ready, member)
			excluded[member.ID] = struct{}{}
		}
		if !query.assignment && len(persisted) > 0 {
			s.hydratePersistedReady(state, persisted, now, proxy.PoolCandidateEntryTTLSeconds, proxy.PoolCandidateSize)
		}
	}
	if shouldRefill && !query.assignment {
		state.mu.Lock()
		shouldRefill = s.freshReadyCountLocked(state, now) < proxy.PoolCandidateRefillBelow
		state.mu.Unlock()
	}
	if shouldRefill {
		s.refillPoolAsync(proxy)
	}
	if len(ready) == 0 {
		return nil, ErrNoProxyPoolMembersAvailable
	}
	return ready, nil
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

func (s *ProxyPoolCandidateService) ReportMemberSuccess(poolID, memberID int64) {
	if s == nil || poolID == 0 || memberID == 0 {
		return
	}
	state := s.stateFor(poolID)
	state.mu.Lock()
	delete(state.disabledUntil, memberID)
	state.mu.Unlock()
}

func (s *ProxyPoolCandidateService) RemoveMember(poolID, memberID int64) {
	if s == nil || poolID == 0 || memberID == 0 {
		return
	}
	state := s.stateFor(poolID)
	state.mu.Lock()
	state.generations[memberID]++
	state.removed[memberID] = struct{}{}
	delete(state.entries, memberID)
	delete(state.probeFailures, memberID)
	delete(state.disabledUntil, memberID)
	state.mu.Unlock()
}

func (s *ProxyPoolCandidateService) RestoreMember(poolID, memberID int64) {
	if s == nil || poolID == 0 || memberID == 0 {
		return
	}
	state := s.stateFor(poolID)
	state.mu.Lock()
	delete(state.removed, memberID)
	state.mu.Unlock()
}

// ResetPool clears member tombstones only after an explicit pool rebuild/update.
// Bumping the epoch also invalidates probe completions started against the old pool membership.
func (s *ProxyPoolCandidateService) ResetPool(poolID int64) {
	if s == nil || poolID == 0 {
		return
	}
	state := s.stateFor(poolID)
	state.mu.Lock()
	state.epoch++
	state.generations = make(map[int64]uint64)
	state.removed = make(map[int64]struct{})
	state.entries = make(map[int64]proxyPoolCandidateEntry)
	state.probeFailures = make(map[int64]proxyPoolCandidateProbeFailureState)
	state.disabledUntil = make(map[int64]time.Time)
	s.signalProbeChangedLocked(state)
	state.mu.Unlock()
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

func (s *ProxyPoolCandidateService) probeAssignmentCandidates(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) ([]ProxyPoolMember, error) {
	return s.probeCandidates(ctx, proxy, members, false)
}

type proxyPoolCandidateProbeResult struct {
	member ProxyPoolMember
	ready  bool
}

func (s *ProxyPoolCandidateService) probeCandidates(ctx context.Context, proxy *Proxy, members []ProxyPoolMember, waitForGeo bool) ([]ProxyPoolMember, error) {
	proxy = proxyPoolCandidateProxySnapshot(proxy)
	if len(members) == 0 {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if proxy == nil {
		return nil, ErrProxyPoolCandidateDisabled
	}

	unique := make([]ProxyPoolMember, 0, len(members))
	seen := make(map[int64]struct{}, len(members))
	for _, member := range members {
		if member.ID <= 0 {
			continue
		}
		if _, exists := seen[member.ID]; exists {
			continue
		}
		seen[member.ID] = struct{}{}
		unique = append(unique, member)
	}
	type outcome struct {
		result proxyPoolCandidateProbeResult
		err    error
	}
	concurrency := proxy.PoolCandidateProbeConcurrency
	if concurrency <= 0 {
		concurrency = DefaultProxyPoolCandidateProbeConcurrency
	}
	workerCount := min(concurrency, len(unique))
	jobs := make(chan ProxyPoolMember, len(unique))
	for _, member := range unique {
		jobs <- member
	}
	close(jobs)
	outcomes := make(chan outcome, workerCount)
	for range workerCount {
		go func() {
			for member := range jobs {
				if ctx.Err() != nil {
					return
				}
				result, err := s.probeCandidate(ctx, proxy, member)
				if err == nil && result.ready && waitForGeo {
					timeout := time.Duration(proxy.PoolCandidateProbeTimeoutSeconds) * time.Second
					s.probeMemberGeo(ctx, proxy, result.member, timeout, time.Now())
				}
				select {
				case outcomes <- outcome{result: result, err: err}:
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	ready := make([]ProxyPoolMember, 0, len(unique))
	var firstErr error
	collect := func(outcome outcome) {
		if outcome.err != nil {
			if firstErr == nil {
				firstErr = outcome.err
			}
			return
		}
		if !outcome.result.ready {
			return
		}
		ready = append(ready, outcome.result.member)
	}
	for completed := 0; completed < len(unique); completed++ {
		select {
		case outcome := <-outcomes:
			collect(outcome)
		case <-ctx.Done():
			for {
				select {
				case outcome := <-outcomes:
					collect(outcome)
				default:
					return ready, ctx.Err()
				}
			}
		}
	}
	return ready, firstErr
}

func (s *ProxyPoolCandidateService) probeCandidate(ctx context.Context, proxy *Proxy, member ProxyPoolMember) (proxyPoolCandidateProbeResult, error) {
	state := s.stateFor(proxy.ID)
	for {
		now := time.Now()
		state.mu.Lock()
		s.cleanupUnavailableLocked(state, now)
		if entry, ok := state.entries[member.ID]; ok && entry.ExpiresAt.After(now) && proxyPoolCandidateBasicHealthy(entry.Member, now) && !state.disabledUntil[member.ID].After(now) {
			state.mu.Unlock()
			return proxyPoolCandidateProbeResult{member: entry.Member, ready: true}, nil
		}
		generation := state.generations[member.ID]
		epoch := state.epoch
		unavailable := s.assignmentMemberUnavailableLocked(state, member.ID, now) || !proxyPoolCandidateBasicHealthy(member, now)
		state.mu.Unlock()
		if unavailable {
			return proxyPoolCandidateProbeResult{}, nil
		}

		key := fmt.Sprintf("%d/%d/%d/%d", proxy.ID, member.ID, epoch, generation)
		flight := s.probes.DoChan(key, func() (any, error) {
			return s.runCandidateProbe(ctx, proxy, member, epoch, generation)
		})
		select {
		case result := <-flight:
			if result.Err != nil {
				if ctx.Err() != nil {
					return proxyPoolCandidateProbeResult{}, ctx.Err()
				}
				if errors.Is(result.Err, context.Canceled) || errors.Is(result.Err, context.DeadlineExceeded) {
					continue
				}
				return proxyPoolCandidateProbeResult{}, result.Err
			}
			probeResult, _ := result.Val.(proxyPoolCandidateProbeResult)
			return probeResult, nil
		case <-ctx.Done():
			return proxyPoolCandidateProbeResult{}, ctx.Err()
		}
	}
}

func (s *ProxyPoolCandidateService) runCandidateProbe(ctx context.Context, proxy *Proxy, member ProxyPoolMember, epoch, generation uint64) (proxyPoolCandidateProbeResult, error) {
	state := s.stateFor(proxy.ID)
	if err := s.acquireProbeSlot(ctx, state, proxy.PoolCandidateProbeConcurrency); err != nil {
		return proxyPoolCandidateProbeResult{}, err
	}
	state.mu.Lock()
	if state.epoch != epoch || state.generations[member.ID] != generation {
		state.activeProbes--
		s.signalProbeChangedLocked(state)
		state.mu.Unlock()
		return proxyPoolCandidateProbeResult{}, nil
	}
	if _, removed := state.removed[member.ID]; removed {
		state.activeProbes--
		s.signalProbeChangedLocked(state)
		state.mu.Unlock()
		return proxyPoolCandidateProbeResult{}, nil
	}
	now := time.Now()
	if entry, ok := state.entries[member.ID]; ok && entry.ExpiresAt.After(now) && proxyPoolCandidateBasicHealthy(entry.Member, now) && !state.disabledUntil[member.ID].After(now) {
		state.activeProbes--
		s.signalProbeChangedLocked(state)
		state.mu.Unlock()
		return proxyPoolCandidateProbeResult{member: entry.Member, ready: true}, nil
	}
	state.mu.Unlock()
	defer func() {
		state.mu.Lock()
		state.activeProbes--
		s.signalProbeChangedLocked(state)
		state.mu.Unlock()
	}()

	cancelDone := make(chan struct{})
	stopCancellation := context.AfterFunc(ctx, func() {
		state.mu.Lock()
		state.mu.Unlock()
		close(cancelDone)
	})
	timeout := time.Duration(proxy.PoolCandidateProbeTimeoutSeconds) * time.Second
	latencyMs, probeErr := s.prober.Probe(ctx, member, proxy.PoolHealthCheckURL, timeout)
	checkedAt := time.Now()

	state.mu.Lock()
	if !stopCancellation() {
		state.mu.Unlock()
		<-cancelDone
		return proxyPoolCandidateProbeResult{}, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		state.mu.Unlock()
		return proxyPoolCandidateProbeResult{}, err
	}
	_, removed := state.removed[member.ID]
	valid := state.epoch == epoch && state.generations[member.ID] == generation && !removed
	if !valid {
		state.mu.Unlock()
		return proxyPoolCandidateProbeResult{}, nil
	}

	var failure proxyPoolCandidateProbeFailureState
	var disabledUntil time.Time
	if probeErr != nil {
		failure = state.probeFailures[member.ID]
		failure.ConsecutiveFailures++
		if failure.ConsecutiveFailures >= proxyPoolCandidateProbeFailureQuarantineThreshold {
			failure.QuarantinedUntil = checkedAt.Add(proxyPoolCandidateProbeFailureQuarantineDuration)
		}
		disabledUntil = failure.QuarantinedUntil
		if disabledUntil.IsZero() {
			disabledUntil = checkedAt.Add(time.Duration(proxy.PoolCandidateFailureCooldownSeconds) * time.Second)
		}
		if upstreamDisabledUntil := state.disabledUntil[member.ID]; upstreamDisabledUntil.After(disabledUntil) {
			disabledUntil = upstreamDisabledUntil
		}
	} else {
		if state.disabledUntil[member.ID].After(checkedAt) || (member.LastError != nil && *member.LastError == "upstream status 429" && member.DisabledUntil != nil && member.DisabledUntil.After(checkedAt)) {
			state.mu.Unlock()
			return proxyPoolCandidateProbeResult{}, nil
		}
		latency := latencyMs
		member.LatencyMs = &latency
		member.LastCheckedAt = &checkedAt
		member.LastError = nil
		member.DisabledUntil = nil
		clearProxyPoolMemberGeo(&member)
	}
	state.mu.Unlock()

	if probeErr != nil {
		s.persistProbeFailure(proxy.ID, member.ID, probeErr, proxy.PoolCandidateFailureCooldownSeconds, checkedAt)
	} else {
		if err := s.persistProbeSuccess(proxy.ID, member.ID, latencyMs, checkedAt); err != nil {
			slog.Warn("persist proxy pool member probe success failed", "pool_id", proxy.ID, "member_id", member.ID, "error", err)
			return proxyPoolCandidateProbeResult{}, fmt.Errorf("persist proxy pool member probe success: %w", err)
		}
	}

	state.mu.Lock()
	_, removed = state.removed[member.ID]
	valid = state.epoch == epoch && state.generations[member.ID] == generation && !removed
	if !valid {
		state.mu.Unlock()
		return proxyPoolCandidateProbeResult{}, nil
	}
	if probeErr != nil {
		state.probeFailures[member.ID] = failure
		s.setConnectivityState(proxy, member.ID, ProxyPoolMemberConnectivityState{Status: ProxyPoolMemberConnectivityUnreachable, Error: probeErr.Error(), CheckedAt: checkedAt})
		state.mu.Unlock()
		if s.telemetry != nil {
			s.telemetry.RecordRuntimeEvent(ProxyPoolSwitchLogEntry{CreatedAt: checkedAt, PoolID: proxy.ID, EventType: ProxyPoolEventProbeFailure, MemberID: member.ID, Error: probeErr.Error(), DisabledUntil: disabledUntil})
		}
		return proxyPoolCandidateProbeResult{}, nil
	}
	// A concurrent upstream failure may arrive while health persistence runs.
	if state.disabledUntil[member.ID].After(time.Now()) {
		state.mu.Unlock()
		return proxyPoolCandidateProbeResult{}, nil
	}
	delete(state.probeFailures, member.ID)
	state.entries[member.ID] = proxyPoolCandidateEntry{
		Member: member, VerifiedAt: checkedAt, ExpiresAt: checkedAt.Add(time.Duration(proxy.PoolCandidateEntryTTLSeconds) * time.Second), LatencyMs: latencyMs,
	}
	s.setConnectivityState(proxy, member.ID, ProxyPoolMemberConnectivityState{Status: ProxyPoolMemberConnectivityReachable, LatencyMs: latencyMs, CheckedAt: checkedAt})
	state.mu.Unlock()
	return proxyPoolCandidateProbeResult{member: member, ready: true}, nil
}

func (s *ProxyPoolCandidateService) acquireProbeSlot(ctx context.Context, state *proxyPoolCandidateState, concurrency int) error {
	if concurrency <= 0 {
		concurrency = DefaultProxyPoolCandidateProbeConcurrency
	}
	for {
		state.mu.Lock()
		if state.activeProbes < concurrency {
			state.activeProbes++
			state.mu.Unlock()
			return nil
		}
		changed := state.probeChanged
		state.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *ProxyPoolCandidateService) persistProbeSuccess(poolID, memberID int64, latencyMs int, checkedAt time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), proxyPoolCandidatePersistenceTimeout)
	defer cancel()
	return s.repo.RecordProxyPoolMemberProbeSuccess(ctx, ProxyPoolMemberProbeSuccessInput{PoolID: poolID, MemberID: memberID, LatencyMs: latencyMs, Now: checkedAt})
}

func (s *ProxyPoolCandidateService) persistProbeFailure(poolID, memberID int64, probeErr error, cooldownSeconds int, checkedAt time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), proxyPoolCandidatePersistenceTimeout)
	defer cancel()
	_ = s.repo.RecordProxyPoolMemberProbeFailure(ctx, ProxyPoolMemberProbeFailureInput{
		PoolID: poolID, MemberID: memberID, Error: probeErr.Error(), CooldownSeconds: cooldownSeconds, Now: checkedAt,
	})
}

func (s *ProxyPoolCandidateService) probeMemberGeo(ctx context.Context, proxy *Proxy, member ProxyPoolMember, timeout time.Duration, checkedAt time.Time) {
	geoProber, ok := s.prober.(ProxyPoolCandidateExitInfoProber)
	if !ok || s.geoCache == nil || proxy == nil {
		return
	}
	exitInfo, err := geoProber.ProbeExitInfo(ctx, member, timeout)
	if err != nil || exitInfo == nil {
		return
	}
	_ = s.geoCache.SetMemberGeo(ctx, proxy.ID, member.ID, ProxyPoolMemberGeo{
		MemberID: member.ID, ExitIP: exitInfo.IP, Country: exitInfo.Country, CountryCode: exitInfo.CountryCode,
		Region: exitInfo.Region, City: exitInfo.City, GeoCheckedAt: &checkedAt,
	}, DefaultProxyPoolMemberGeoTTL)
}

func (s *ProxyPoolCandidateService) signalProbeChangedLocked(state *proxyPoolCandidateState) {
	if state.probeChanged != nil {
		close(state.probeChanged)
	}
	state.probeChanged = make(chan struct{})
}

func (s *ProxyPoolCandidateService) assignmentMemberUnavailableLocked(state *proxyPoolCandidateState, memberID int64, now time.Time) bool {
	if _, removed := state.removed[memberID]; removed {
		return true
	}
	if state.disabledUntil[memberID].After(now) {
		return true
	}
	failure, failed := state.probeFailures[memberID]
	return failed && failure.QuarantinedUntil.After(now)
}

func proxyPoolMissingMemberIDs(memberIDs []int64, present map[int64]struct{}, limit int) []int64 {
	if limit <= 0 {
		return nil
	}
	out := make([]int64, 0, limit)
	seen := make(map[int64]struct{}, len(memberIDs))
	for _, memberID := range memberIDs {
		if memberID <= 0 {
			continue
		}
		if _, exists := seen[memberID]; exists {
			continue
		}
		seen[memberID] = struct{}{}
		if _, exists := present[memberID]; exists {
			continue
		}
		out = append(out, memberID)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func proxyPoolMembersByID(members []ProxyPoolMember) map[int64]ProxyPoolMember {
	out := make(map[int64]ProxyPoolMember, len(members))
	for _, member := range members {
		if member.ID > 0 {
			out[member.ID] = member
		}
	}
	return out
}

func proxyPoolBoundedMemberIDs(memberIDs []int64, limit int) []int64 {
	if limit <= 0 || len(memberIDs) == 0 {
		return nil
	}
	out := make([]int64, 0, min(len(memberIDs), limit))
	seen := make(map[int64]struct{}, min(len(memberIDs), limit))
	for _, memberID := range memberIDs {
		if memberID <= 0 {
			continue
		}
		if _, exists := seen[memberID]; exists {
			continue
		}
		seen[memberID] = struct{}{}
		out = append(out, memberID)
		if len(out) >= limit {
			break
		}
	}
	return out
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

func (s *ProxyPoolCandidateService) assignmentReadyLocked(state *proxyPoolCandidateState, now time.Time, excluded map[int64]struct{}, limit int) []ProxyPoolMember {
	out := make([]ProxyPoolMember, 0, limit)
	for id, entry := range state.entries {
		if !entry.ExpiresAt.After(now) || !proxyPoolCandidateBasicHealthy(entry.Member, now) || state.disabledUntil[id].After(now) {
			delete(state.entries, id)
			continue
		}
		if _, skip := excluded[id]; skip {
			continue
		}
		out = append(out, entry.Member)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func proxyPoolCandidateMemberIDs(members map[int64]struct{}) []int64 {
	out := make([]int64, 0, len(members))
	for memberID := range members {
		out = append(out, memberID)
	}
	return out
}

func proxyPoolCandidateBasicHealthy(member ProxyPoolMember, now time.Time) bool {
	return member.ID != 0 && member.DeletedAt == nil && member.Enabled && member.Status == ProxyPoolMemberStatusActive &&
		(member.DisabledUntil == nil || !member.DisabledUntil.After(now))
}

func proxyPoolPersistedReadyMember(member ProxyPoolMember, now time.Time, entryTTLSeconds int) bool {
	if !proxyPoolCandidateBasicHealthy(member, now) || member.LastCheckedAt == nil || member.LastError != nil {
		return false
	}
	if entryTTLSeconds <= 0 {
		entryTTLSeconds = DefaultProxyPoolCandidateEntryTTLSeconds
	}
	return member.LastCheckedAt.Add(time.Duration(entryTTLSeconds) * time.Second).After(now)
}

func clearProxyPoolMemberGeo(member *ProxyPoolMember) {
	if member == nil {
		return
	}
	member.ExitIP = ""
	member.Country = ""
	member.CountryCode = ""
	member.Region = ""
	member.City = ""
	member.GeoCheckedAt = nil
}

func proxyPoolCandidateProxySnapshot(proxy *Proxy) *Proxy {
	proxy = cloneProxy(proxy)
	ApplyProxyPoolDefaults(proxy)
	return proxy
}

func cloneProxy(proxy *Proxy) *Proxy {
	if proxy == nil {
		return nil
	}
	out := *proxy
	out.PoolSwitchStatusCodes = append([]int(nil), proxy.PoolSwitchStatusCodes...)
	return &out
}
