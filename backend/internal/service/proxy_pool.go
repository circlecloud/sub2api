package service

import (
	"context"
	"errors"
	"hash/fnv"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	PoolStrategyStickyAccount      = "sticky_account"
	PoolStrategyRoundRobin         = "round_robin"
	PoolStrategyRandom             = "random"
	PoolStrategyWeightedRoundRobin = "weighted_round_robin"
	PoolStrategyFailover           = "failover"
	PoolStrategyLatency            = "latency"

	PoolEngineNative = "native"
	PoolEngineGlider = "glider"

	ProxyPoolMemberStatusActive   = "active"
	ProxyPoolMemberStatusInactive = "inactive"
)

const (
	DefaultProxyPoolStrategy                        = PoolStrategyStickyAccount
	DefaultProxyPoolEngine                          = PoolEngineNative
	DefaultProxyPoolFailThreshold                   = 3
	DefaultProxyPoolRecoverySeconds                 = 60
	DefaultProxyPoolAssignmentTTL                   = 2 * time.Hour
	DefaultProxyPoolCandidateEnabled                = true
	DefaultProxyPoolCandidateSize                   = 256
	DefaultProxyPoolCandidateRefillBelow            = 64
	DefaultProxyPoolCandidateEntryTTLSeconds        = 300
	DefaultProxyPoolCandidateProbeIntervalSeconds   = 30
	DefaultProxyPoolCandidateProbeTimeoutSeconds    = 10
	DefaultProxyPoolCandidateProbeConcurrency       = 16
	DefaultProxyPoolCandidateFailureCooldownSeconds = 120
	DefaultProxyPoolCandidateScanBatchSize          = 512
	DefaultProxyPoolHealthCheckURL                  = "https://www.gstatic.com/generate_204"
)

var DefaultProxyPoolSwitchStatusCodes = []int{429}

var (
	ErrNoProxyPoolMembersAvailable = errors.New("no proxy pool members available")
	ErrProxyPoolMemberNotFound     = infraerrors.NotFound("PROXY_POOL_MEMBER_NOT_FOUND", "proxy pool member not found")
)

type ProxyPoolMember struct {
	ID                  int64
	ProxyID             int64
	RawURL              string
	NormalizedURL       string
	Scheme              string
	Name                string
	Status              string
	Enabled             bool
	Weight              int
	Priority            int
	SortOrder           int
	ExitIP              string
	Country             string
	CountryCode         string
	Region              string
	City                string
	GeoCheckedAt        *time.Time
	LatencyMs           *int
	LastError           *string
	LastCheckedAt       *time.Time
	DisabledUntil       *time.Time
	SuccessCount        int64
	FailureCount        int64
	ConsecutiveFailures int
	CreatedAt           time.Time
	UpdatedAt           time.Time
	DeletedAt           *time.Time
}

type ProxyPoolMemberRepository interface {
	ReplaceMembers(ctx context.Context, poolID int64, members []ProxyPoolMember) error
	ListAvailableMembers(ctx context.Context, poolID int64, now time.Time) ([]ProxyPoolMember, error)
	ListMembersByProxyID(ctx context.Context, poolID int64) ([]ProxyPoolMember, error)
}

type ProxyPoolMemberFailureInput struct {
	PoolID          int64
	MemberID        int64
	StatusCode      int
	Threshold       int
	RecoverySeconds int
	Now             time.Time
}

type ProxyPoolMemberFailureResult struct {
	ConsecutiveFailures int
	DisabledUntil       time.Time
}

type ProxyPoolCandidateProbeQuery struct {
	PoolID           int64
	Now              time.Time
	Limit            int
	MemberIDs        []int64
	ExcludeMemberIDs []int64
}

type ProxyPoolPersistedReadyQuery struct {
	PoolID           int64
	Now              time.Time
	Limit            int
	MemberIDs        []int64
	ExcludeMemberIDs []int64
	EntryTTLSeconds  int
}

type ProxyPoolAssignmentCandidateQuery struct {
	ExistingMemberIDs  []int64
	ExcludeMemberIDs   []int64
	Limit              int
	Minimum            int
	AllowOnDemandProbe bool
	ExistingOnly       bool
}

type ProxyPoolMemberProbeSuccessInput struct {
	PoolID    int64
	MemberID  int64
	LatencyMs int
	Now       time.Time
}

type ProxyPoolMemberProbeFailureInput struct {
	PoolID          int64
	MemberID        int64
	Error           string
	CooldownSeconds int
	Now             time.Time
}

type ProxyPoolMemberSuccessInput struct {
	PoolID   int64
	MemberID int64
	Now      time.Time
}

type ProxyPoolMemberFailureRecorder interface {
	RecordProxyPoolMemberFailure(ctx context.Context, input ProxyPoolMemberFailureInput) (ProxyPoolMemberFailureResult, error)
}

type ProxyPoolMemberAdminRepository interface {
	SoftDeleteProxyPoolMember(ctx context.Context, poolID, memberID int64) error
}

type ProxyPoolMemberSuccessRecorder interface {
	RecordProxyPoolMemberSuccess(ctx context.Context, input ProxyPoolMemberSuccessInput) error
}

type ProxyPoolMemberCandidateRepository interface {
	ListPersistedReadyMembers(ctx context.Context, input ProxyPoolPersistedReadyQuery) ([]ProxyPoolMember, error)
	ListCandidateProbeMembers(ctx context.Context, input ProxyPoolCandidateProbeQuery) ([]ProxyPoolMember, error)
	RecordProxyPoolMemberProbeSuccess(ctx context.Context, input ProxyPoolMemberProbeSuccessInput) error
	RecordProxyPoolMemberProbeFailure(ctx context.Context, input ProxyPoolMemberProbeFailureInput) error
}

func ApplyProxyPoolDefaults(p *Proxy) {
	if p == nil || !p.IsPool() {
		return
	}
	if strings.TrimSpace(p.PoolStrategy) == "" {
		p.PoolStrategy = DefaultProxyPoolStrategy
	}
	if strings.TrimSpace(p.PoolEngine) == "" {
		p.PoolEngine = DefaultProxyPoolEngine
	}
	if p.PoolFailThreshold <= 0 {
		p.PoolFailThreshold = DefaultProxyPoolFailThreshold
	}
	if p.PoolRecoverySeconds <= 0 {
		p.PoolRecoverySeconds = DefaultProxyPoolRecoverySeconds
	}
	if p.PoolCandidateSize <= 0 {
		p.PoolCandidateSize = DefaultProxyPoolCandidateSize
	}
	if p.PoolCandidateRefillBelow <= 0 || p.PoolCandidateRefillBelow >= p.PoolCandidateSize {
		p.PoolCandidateRefillBelow = DefaultProxyPoolCandidateRefillBelow
		if p.PoolCandidateRefillBelow >= p.PoolCandidateSize {
			p.PoolCandidateRefillBelow = p.PoolCandidateSize / 4
			if p.PoolCandidateRefillBelow <= 0 {
				p.PoolCandidateRefillBelow = 1
			}
		}
	}
	if p.PoolCandidateEntryTTLSeconds <= 0 {
		p.PoolCandidateEntryTTLSeconds = DefaultProxyPoolCandidateEntryTTLSeconds
	}
	if p.PoolCandidateProbeIntervalSeconds <= 0 {
		p.PoolCandidateProbeIntervalSeconds = p.PoolCheckIntervalSeconds
		if p.PoolCandidateProbeIntervalSeconds <= 0 {
			p.PoolCandidateProbeIntervalSeconds = DefaultProxyPoolCandidateProbeIntervalSeconds
		}
	}
	if p.PoolCandidateProbeTimeoutSeconds <= 0 {
		p.PoolCandidateProbeTimeoutSeconds = DefaultProxyPoolCandidateProbeTimeoutSeconds
	}
	if p.PoolCandidateProbeConcurrency <= 0 {
		p.PoolCandidateProbeConcurrency = DefaultProxyPoolCandidateProbeConcurrency
	}
	if p.PoolCandidateFailureCooldownSeconds <= 0 {
		p.PoolCandidateFailureCooldownSeconds = DefaultProxyPoolCandidateFailureCooldownSeconds
	}
	if p.PoolCandidateScanBatchSize <= 0 {
		p.PoolCandidateScanBatchSize = DefaultProxyPoolCandidateScanBatchSize
	}
	if !p.PoolCandidateEnabledSet {
		p.PoolCandidateEnabled = DefaultProxyPoolCandidateEnabled
	}
	p.PoolSwitchStatusCodes = NormalizeProxyPoolSwitchStatusCodes(p.PoolSwitchStatusCodes)
}

type ProxyPoolSelector struct {
	mu          sync.Mutex
	cursors     map[string]int
	bumps       map[string]int
	assignments map[string]proxyPoolAssignment
	last        map[int64][]proxyPoolLastSelection
	now         func() time.Time
}

type ProxyPoolAssignmentSnapshot struct {
	PoolID    int64
	AccountID int64
	MemberID  int64
	Updated   time.Time
}

type proxyPoolAssignment struct {
	PoolID     int64
	AccountID  int64
	MemberID   int64
	BumpOffset int
	Updated    time.Time
}

type proxyPoolLastSelection struct {
	PoolID   int64
	MemberID int64
	Updated  time.Time
}

func NewProxyPoolSelector() *ProxyPoolSelector {
	return &ProxyPoolSelector{
		cursors:     make(map[string]int),
		bumps:       make(map[string]int),
		assignments: make(map[string]proxyPoolAssignment),
		last:        make(map[int64][]proxyPoolLastSelection),
		now:         time.Now,
	}
}

func (s *ProxyPoolSelector) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *ProxyPoolSelector) SwitchNext(poolID, accountID int64, targetHost string) {
	if s == nil {
		return
	}
	assignmentKey := stickyAccountKey(poolID, accountID)
	exactKey := stickyKey(poolID, accountID, targetHost)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bumps[assignmentBumpKey(poolID, accountID)]++
	s.bumps[exactKey]++
	delete(s.assignments, assignmentKey)
}

func (s *ProxyPoolSelector) RemoveMember(poolID, memberID int64) {
	if s == nil || poolID == 0 || memberID == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, assignment := range s.assignments {
		if assignment.PoolID == poolID && assignment.MemberID == memberID {
			delete(s.assignments, key)
		}
	}
	for accountID, selections := range s.last {
		filtered := selections[:0]
		for _, selection := range selections {
			if selection.PoolID != poolID || selection.MemberID != memberID {
				filtered = append(filtered, selection)
			}
		}
		if len(filtered) == 0 {
			delete(s.last, accountID)
		} else {
			s.last[accountID] = filtered
		}
	}
}

func (s *ProxyPoolSelector) ClearPool(poolID int64) {
	if s == nil || poolID == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, assignment := range s.assignments {
		if assignment.PoolID == poolID {
			delete(s.assignments, key)
		}
	}
	for accountID, selections := range s.last {
		filtered := selections[:0]
		for _, selection := range selections {
			if selection.PoolID != poolID {
				filtered = append(filtered, selection)
			}
		}
		if len(filtered) == 0 {
			delete(s.last, accountID)
		} else {
			s.last[accountID] = filtered
		}
	}
}

func (s *ProxyPoolSelector) AssignmentSnapshot(poolID int64, now time.Time) []ProxyPoolAssignmentSnapshot {
	if s == nil || poolID == 0 {
		return nil
	}
	if now.IsZero() {
		now = s.currentTime()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ProxyPoolAssignmentSnapshot, 0, len(s.assignments))
	for key, assignment := range s.assignments {
		if now.Sub(assignment.Updated) > DefaultProxyPoolAssignmentTTL {
			delete(s.assignments, key)
			continue
		}
		if assignment.PoolID != poolID {
			continue
		}
		out = append(out, ProxyPoolAssignmentSnapshot{PoolID: assignment.PoolID, AccountID: assignment.AccountID, MemberID: assignment.MemberID, Updated: assignment.Updated})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].MemberID == out[j].MemberID {
			return out[i].AccountID < out[j].AccountID
		}
		return out[i].MemberID < out[j].MemberID
	})
	return out
}

func (s *ProxyPoolSelector) Select(strategy string, poolID, accountID int64, targetHost string, members []ProxyPoolMember) (*ProxyPoolMember, error) {
	available := filterAvailableMembers(members, s.currentTime())
	if len(available) == 0 {
		return nil, ErrNoProxyPoolMembersAvailable
	}
	strategy = strings.ToLower(strings.TrimSpace(strategy))
	if strategy == "" {
		strategy = PoolStrategyStickyAccount
	}
	sortMembersStable(available)
	var selected ProxyPoolMember
	switch strategy {
	case PoolStrategyStickyAccount:
		selected = s.selectStickyAccount(poolID, accountID, available)
	case PoolStrategyRoundRobin:
		idx := s.nextCursor(PoolStrategyRoundRobin, poolID, len(available))
		selected = available[idx]
	case PoolStrategyWeightedRoundRobin:
		expanded := expandWeighted(available)
		idx := s.nextCursor(PoolStrategyWeightedRoundRobin, poolID, len(expanded))
		selected = expanded[idx]
	case PoolStrategyRandom:
		selected = available[rand.Intn(len(available))]
	case PoolStrategyFailover:
		sort.SliceStable(available, func(i, j int) bool {
			if available[i].Priority == available[j].Priority {
				return available[i].SortOrder < available[j].SortOrder
			}
			return available[i].Priority < available[j].Priority
		})
		idx := s.deterministicStrategyIndex(poolID, accountID, targetHost, len(available))
		selected = available[idx]
	case PoolStrategyLatency:
		sort.SliceStable(available, func(i, j int) bool {
			li, lj := latencyValue(available[i]), latencyValue(available[j])
			if li == lj {
				return available[i].SortOrder < available[j].SortOrder
			}
			return li < lj
		})
		idx := s.deterministicStrategyIndex(poolID, accountID, targetHost, len(available))
		selected = available[idx]
	default:
		selected = s.selectStickyAccount(poolID, accountID, available)
	}
	s.recordLastSelection(accountID, selected.ProxyID, selected.ID)
	return &selected, nil
}

func (s *ProxyPoolSelector) selectStickyAccount(poolID, accountID int64, available []ProxyPoolMember) ProxyPoolMember {
	if len(available) == 1 || s == nil {
		return available[0]
	}
	now := s.currentTime()
	availableIDs := make(map[int64]ProxyPoolMember, len(available))
	for _, member := range available {
		availableIDs[member.ID] = member
	}
	key := stickyAccountKey(poolID, accountID)
	s.mu.Lock()
	defer s.mu.Unlock()
	bump := s.bumps[assignmentBumpKey(poolID, accountID)]
	s.cleanupAssignmentsLocked(poolID, now, availableIDs)
	ownerCounts := make(map[int64]int, len(available))
	for _, assignment := range s.assignments {
		if assignment.PoolID != poolID {
			continue
		}
		if _, ok := availableIDs[assignment.MemberID]; ok {
			ownerCounts[assignment.MemberID]++
		}
	}
	if assignment, ok := s.assignments[key]; ok && assignment.PoolID == poolID && assignment.BumpOffset == bump {
		if member, exists := availableIDs[assignment.MemberID]; exists && now.Sub(assignment.Updated) <= DefaultProxyPoolAssignmentTTL {
			if ownerCounts[assignment.MemberID] <= 1 || !proxyPoolHasUnassignedMember(available, ownerCounts) {
				assignment.Updated = now
				s.assignments[key] = assignment
				return member
			}
		}
	}
	start := int(hashString(key+":"+proxyPoolFormatInt(int64(bump))) % uint32(len(available)))
	best := available[start]
	bestOwners := ownerCounts[best.ID]
	for i := 0; i < len(available); i++ {
		member := available[(start+i)%len(available)]
		owners := ownerCounts[member.ID]
		if owners == 0 {
			best = member
			bestOwners = owners
			break
		}
		if owners < bestOwners || (owners == bestOwners && member.SortOrder < best.SortOrder) || (owners == bestOwners && member.SortOrder == best.SortOrder && member.ID < best.ID) {
			best = member
			bestOwners = owners
		}
	}
	s.assignments[key] = proxyPoolAssignment{PoolID: poolID, AccountID: accountID, MemberID: best.ID, BumpOffset: bump, Updated: now}
	return best
}

func (s *ProxyPoolSelector) deterministicStrategyIndex(poolID, accountID int64, targetHost string, size int) int {
	if size <= 1 {
		return 0
	}
	return s.bumpOffsetFor(poolID, accountID, targetHost) % size
}

func (s *ProxyPoolSelector) bumpOffsetFor(poolID, accountID int64, targetHost string) int {
	if s == nil {
		return 0
	}
	exactKey := stickyKey(poolID, accountID, targetHost)
	globalKey := stickyKey(poolID, accountID, "")
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(targetHost) == "" || exactKey == globalKey {
		return s.bumps[globalKey]
	}
	return s.bumps[exactKey] + s.bumps[globalKey]
}

func (s *ProxyPoolSelector) nextCursor(strategy string, poolID int64, size int) int {
	if size <= 1 {
		return 0
	}
	key := strategy + ":" + proxyPoolFormatInt(poolID)
	s.mu.Lock()

	defer s.mu.Unlock()
	idx := s.cursors[key] % size
	s.cursors[key] = (idx + 1) % size
	return idx
}

func (s *ProxyPoolSelector) cleanupAssignmentsLocked(poolID int64, now time.Time, availableIDs map[int64]ProxyPoolMember) {
	if s == nil {
		return
	}
	for key, assignment := range s.assignments {
		if now.Sub(assignment.Updated) > DefaultProxyPoolAssignmentTTL {
			delete(s.assignments, key)
			continue
		}
		if assignment.PoolID != poolID {
			continue
		}
		if _, ok := availableIDs[assignment.MemberID]; !ok {
			delete(s.assignments, key)
		}
	}
	for accountID, selections := range s.last {
		selections = unexpiredLastSelections(selections, now)
		if len(selections) == 0 {
			delete(s.last, accountID)
			continue
		}
		s.last[accountID] = selections
	}
}

func (s *ProxyPoolSelector) recordLastSelection(accountID, poolID, memberID int64) {
	if s == nil || accountID == 0 || poolID == 0 || memberID == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.currentTime()
	selections := unexpiredLastSelections(s.last[accountID], now)
	selections = append(selections, proxyPoolLastSelection{PoolID: poolID, MemberID: memberID, Updated: now})
	s.last[accountID] = selections
}

func (s *ProxyPoolSelector) LastSelection(accountID int64) (poolID int64, memberID int64, ok bool) {
	if s == nil || accountID == 0 {
		return 0, 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	selections := unexpiredLastSelections(s.last[accountID], s.currentTime())
	if len(selections) == 0 {
		delete(s.last, accountID)
		return 0, 0, false
	}
	s.last[accountID] = selections
	selection := selections[len(selections)-1]
	return selection.PoolID, selection.MemberID, true
}

func (s *ProxyPoolSelector) ConsumeLastSelection(accountID int64) (poolID int64, memberID int64, ok bool) {
	if s == nil || accountID == 0 {
		return 0, 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	selections := unexpiredLastSelections(s.last[accountID], s.currentTime())
	if len(selections) == 0 {
		delete(s.last, accountID)
		return 0, 0, false
	}
	selection := selections[0]
	selections = selections[1:]
	if len(selections) == 0 {
		delete(s.last, accountID)
	} else {
		s.last[accountID] = selections
	}
	return selection.PoolID, selection.MemberID, true
}

func (s *ProxyPoolSelector) ConsumeLastSelectionForPool(accountID, poolID int64) (memberID int64, ok bool) {
	return s.consumeSelectionForPool(accountID, poolID, false)
}

func (s *ProxyPoolSelector) ConsumeLatestSelectionForPool(accountID, poolID int64) (memberID int64, ok bool) {
	return s.consumeSelectionForPool(accountID, poolID, true)
}

func (s *ProxyPoolSelector) LatestSelectionForPool(accountID, poolID int64) (memberID int64, ok bool) {
	if s == nil || accountID == 0 || poolID == 0 {
		return 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	selections := unexpiredLastSelections(s.last[accountID], s.currentTime())
	if len(selections) == 0 {
		delete(s.last, accountID)
		return 0, false
	}
	s.last[accountID] = selections
	for i := len(selections) - 1; i >= 0; i-- {
		if selections[i].PoolID == poolID {
			return selections[i].MemberID, true
		}
	}
	return 0, false
}

func (s *ProxyPoolSelector) consumeSelectionForPool(accountID, poolID int64, latest bool) (memberID int64, ok bool) {
	if s == nil || accountID == 0 || poolID == 0 {
		return 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	selections := unexpiredLastSelections(s.last[accountID], s.currentTime())
	if len(selections) == 0 {
		delete(s.last, accountID)
		return 0, false
	}
	start, end, step := 0, len(selections), 1
	if latest {
		start, end, step = len(selections)-1, -1, -1
	}
	for i := start; i != end; i += step {
		selection := selections[i]
		if selection.PoolID != poolID {
			continue
		}
		memberID = selection.MemberID
		s.consumeSelectionAtLocked(accountID, selections, i)
		return memberID, true
	}
	s.last[accountID] = selections
	return 0, false
}

func (s *ProxyPoolSelector) ConsumeSelection(accountID, poolID, memberID int64) bool {
	if s == nil || accountID == 0 || poolID == 0 || memberID == 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	selections := unexpiredLastSelections(s.last[accountID], time.Now())
	if len(selections) == 0 {
		delete(s.last, accountID)
		return false
	}
	for i, selection := range selections {
		if selection.PoolID == poolID && selection.MemberID == memberID {
			s.consumeSelectionAtLocked(accountID, selections, i)
			return true
		}
	}
	s.last[accountID] = selections
	return false
}

func (s *ProxyPoolSelector) consumeSelectionAtLocked(accountID int64, selections []proxyPoolLastSelection, index int) {
	selections = append(selections[:index], selections[index+1:]...)
	if len(selections) == 0 {
		delete(s.last, accountID)
		return
	}
	s.last[accountID] = selections
}

func unexpiredLastSelections(selections []proxyPoolLastSelection, now time.Time) []proxyPoolLastSelection {
	if len(selections) == 0 {
		return nil
	}
	out := selections[:0]
	for _, selection := range selections {
		if now.Sub(selection.Updated) <= DefaultProxyPoolAssignmentTTL {
			out = append(out, selection)
		}
	}
	return out
}

func proxyPoolHasUnassignedMember(members []ProxyPoolMember, ownerCounts map[int64]int) bool {
	for _, member := range members {
		if ownerCounts[member.ID] == 0 {
			return true
		}
	}
	return false
}

func filterAvailableMembers(members []ProxyPoolMember, now time.Time) []ProxyPoolMember {
	out := make([]ProxyPoolMember, 0, len(members))
	for _, member := range members {
		if member.DeletedAt != nil || !member.Enabled || member.LastError != nil {
			continue
		}
		if member.Status != "" && member.Status != ProxyPoolMemberStatusActive {
			continue
		}
		if member.DisabledUntil != nil && member.DisabledUntil.After(now) {
			continue
		}
		out = append(out, member)
	}
	return out
}

func sortMembersStable(members []ProxyPoolMember) {
	sort.SliceStable(members, func(i, j int) bool {
		if members[i].SortOrder == members[j].SortOrder {
			return members[i].ID < members[j].ID
		}
		return members[i].SortOrder < members[j].SortOrder
	})
}

func expandWeighted(members []ProxyPoolMember) []ProxyPoolMember {
	out := make([]ProxyPoolMember, 0, len(members))
	for _, member := range members {
		weight := member.Weight
		if weight <= 0 {
			weight = 1
		}
		for i := 0; i < weight; i++ {
			out = append(out, member)
		}
	}
	if len(out) == 0 {
		return members
	}
	return out
}

func stickyKey(poolID, accountID int64, targetHost string) string {
	return stickyAccountKey(poolID, accountID) + ":" + strings.ToLower(strings.TrimSpace(targetHost))
}

func stickyAccountKey(poolID, accountID int64) string {
	return proxyPoolFormatInt(poolID) + ":" + proxyPoolFormatInt(accountID)
}

func assignmentBumpKey(poolID, accountID int64) string {
	return "assignment:" + stickyAccountKey(poolID, accountID)
}

func hashString(s string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return h.Sum32()
}

func latencyValue(member ProxyPoolMember) int {
	if member.LatencyMs == nil || *member.LatencyMs < 0 {
		return int(^uint(0) >> 1)
	}
	return *member.LatencyMs
}

func proxyPoolFormatInt(v int64) string {
	if v == 0 {
		return "0"
	}
	negative := v < 0
	if negative {
		v = -v
	}
	buf := [20]byte{}
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if negative {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
