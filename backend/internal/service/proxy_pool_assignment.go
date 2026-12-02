package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/google/uuid"
)

const (
	DefaultProxyPoolAccountAssignmentTTL = 24 * time.Hour
	DefaultProxyPoolRuntimeTTL           = 30 * time.Minute
	DefaultProxyPoolMemberGeoTTL         = 30 * 24 * time.Hour

	proxyPoolAssignmentMutexShardCount  = 256
	proxyPoolAssignmentMaxScanBatchSize = 1024
	proxyPoolAssignmentMaxScanMembers   = 8192
	proxyPoolAssignmentMaxScanBatches   = 16
)

var (
	ErrProxyPoolAssignedMembersExhausted = infraerrors.New(503, "PROXY_POOL_ASSIGNED_MEMBERS_EXHAUSTED", "assigned proxy pool members are exhausted")
	ErrProxyPoolAssignmentInvalidID      = errors.New("proxy pool assignment requires positive pool and account IDs")
	proxyPoolAssignmentMutexShards       [proxyPoolAssignmentMutexShardCount]sync.Mutex
)

type ProxyPoolRequestState struct {
	PoolID     int64
	AccountID  int64
	MemberID   int64
	SessionKey string
	LeaseToken string
	ExpiresAt  time.Time
}

type ProxyPoolAcquireResult struct {
	MemberID   int64
	LeaseToken string
	Created    bool
}

type ProxyPoolMemberGeo struct {
	MemberID     int64      `json:"member_id"`
	ExitIP       string     `json:"exit_ip,omitempty"`
	Country      string     `json:"country,omitempty"`
	CountryCode  string     `json:"country_code,omitempty"`
	Region       string     `json:"region,omitempty"`
	City         string     `json:"city,omitempty"`
	GeoCheckedAt *time.Time `json:"geo_checked_at,omitempty"`
}

type ProxyPoolMemberGeoCache interface {
	SetMemberGeo(context.Context, int64, int64, ProxyPoolMemberGeo, time.Duration) error
	GetMemberGeos(context.Context, int64, []int64) (map[int64]ProxyPoolMemberGeo, error)
}

type ProxyPoolAssignmentCache interface {
	GetAccountMembers(context.Context, int64, int64) ([]int64, error)
	ListAccountPools(context.Context, int64) ([]int64, error)
	ListPoolAccounts(context.Context, int64) ([]int64, error)
	ClaimMemberOwner(context.Context, int64, int64, int64, time.Duration) (claimed, created bool, err error)
	DeleteMemberOwner(context.Context, int64, int64, int64) error
	SetAccountMembers(context.Context, int64, int64, []int64, time.Duration) error
	DeleteAccountMembers(context.Context, int64, int64) error
	AcquireMember(context.Context, int64, int64, string, string, string, []int64, []int64, int, time.Duration) (ProxyPoolAcquireResult, error)
	FailMember(context.Context, int64, int64, string, string, int64, string, time.Duration) (bool, error)

	ReleaseRequest(context.Context, int64, int64, string, string, int64) error
	HeartbeatMember(context.Context, int64, int64, string, string, time.Duration) error
	GetRequest(context.Context, int64, int64, string) (*ProxyPoolRequestState, error)
	GetTriedMembers(context.Context, int64, int64, string) ([]int64, error)
	SetPendingSession(context.Context, string, string, time.Duration) error
	GetPendingSession(context.Context, string) (string, error)
	GetActiveMemberCounts(context.Context, int64, int64, []int64) (map[int64]int, error)
	ClearRuntime(context.Context, int64, int64) error
}

type ProxyPoolConcurrencySlot struct {
	MemberID           int64  `json:"member_id"`
	CurrentConcurrency int    `json:"current_concurrency"`
	MaxConcurrency     int    `json:"max_concurrency"`
	Address            string `json:"address,omitempty"`
	Protocol           string `json:"protocol,omitempty"`
	Country            string `json:"country,omitempty"`
	Region             string `json:"region,omitempty"`
	LatencyMs          *int   `json:"latency_ms,omitempty"`
	HealthStatus       string `json:"health_status,omitempty"`
}

type ProxyPoolAssignmentSummary struct {
	DesiredCount          int                        `json:"desired_count"`
	AssignedCount         int                        `json:"assigned_count"`
	AvailableCount        int                        `json:"available_count"`
	EffectiveConcurrency  int                        `json:"effective_concurrency"`
	Status                string                     `json:"status"`
	ProxyConcurrencySlots []ProxyPoolConcurrencySlot `json:"proxy_concurrency_slots,omitempty"`
}

// ProxyPoolAssignmentScope separates routing bindings while retaining shared
// member ownership and per-account member concurrency accounting.
type ProxyPoolAssignmentScope string

const (
	ProxyPoolAssignmentOriginal ProxyPoolAssignmentScope = "original"
)

type proxyPoolAssignmentScopeContextKey struct{}

func WithProxyPoolAssignmentScope(ctx context.Context, scope ProxyPoolAssignmentScope) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, proxyPoolAssignmentScopeContextKey{}, scope)
}

func ProxyPoolAssignmentScopeFromContext(ctx context.Context) ProxyPoolAssignmentScope {
	return ProxyPoolAssignmentOriginal
}

type proxyPoolRequestDoneContextKey struct{}
type proxyPoolNoLeaseContextKey struct{}
type proxyPoolPreferredURLsContextKey struct{}

type proxyPoolRequestLeaseKey struct {
	scope      ProxyPoolAssignmentScope
	poolID     int64
	accountID  int64
	requestID  string
	leaseToken string
	memberID   int64
}

type proxyPoolRequestLease struct {
	released       chan struct{}
	holds          int
	releasePending bool
}

type ProxyPoolAssignmentService struct {
	requestLeases sync.Map // proxyPoolRequestLeaseKey -> *proxyPoolRequestLease; shared release ownership
	members       ProxyPoolMemberRepository
	candidates    ProxyPoolCandidateSource
	cache         ProxyPoolAssignmentCache
	geoCache      ProxyPoolMemberGeoCache
	assignmentTTL time.Duration
	runtimeTTL    time.Duration
	now           func() time.Time
}

func NewProxyPoolAssignmentService(members ProxyPoolMemberRepository, cache ProxyPoolAssignmentCache) *ProxyPoolAssignmentService {
	return &ProxyPoolAssignmentService{
		members:       members,
		cache:         cache,
		assignmentTTL: DefaultProxyPoolAccountAssignmentTTL,
		runtimeTTL:    DefaultProxyPoolRuntimeTTL,
		now:           time.Now,
	}
}

func (s *ProxyPoolAssignmentService) WithCandidateSource(source ProxyPoolCandidateSource) *ProxyPoolAssignmentService {
	if s == nil {
		return nil
	}
	s.candidates = source
	return s
}

func (s *ProxyPoolAssignmentService) WithMemberGeoCache(cache ProxyPoolMemberGeoCache) *ProxyPoolAssignmentService {
	if s == nil {
		return nil
	}
	s.geoCache = cache
	return s
}

func withProxyPoolRequestDone(ctx context.Context, done <-chan struct{}) context.Context {
	if ctx == nil || done == nil {
		return ctx
	}
	return context.WithValue(ctx, proxyPoolRequestDoneContextKey{}, done)
}

func proxyPoolRequestDone(ctx context.Context) <-chan struct{} {
	if ctx == nil {
		return nil
	}
	if done, ok := ctx.Value(proxyPoolRequestDoneContextKey{}).(<-chan struct{}); ok && done != nil {
		return done
	}
	return ctx.Done()
}

func withProxyPoolPreferredURLs(ctx context.Context, proxyURLs []string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	preferred := make([]string, 0, len(proxyURLs))
	seen := make(map[string]struct{}, len(proxyURLs))
	for _, proxyURL := range proxyURLs {
		proxyURL = strings.TrimSpace(proxyURL)
		if proxyURL == "" {
			continue
		}
		if _, ok := seen[proxyURL]; ok {
			continue
		}
		seen[proxyURL] = struct{}{}
		preferred = append(preferred, proxyURL)
	}
	if len(preferred) == 0 {
		return ctx
	}
	return context.WithValue(ctx, proxyPoolPreferredURLsContextKey{}, preferred)
}

func proxyPoolPreferredURLs(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	preferred, _ := ctx.Value(proxyPoolPreferredURLsContextKey{}).([]string)
	return preferred
}

func proxyPoolRequestID(ctx context.Context) string {
	if ctx != nil {
		if value, ok := ctx.Value(ctxkey.RequestID).(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	if done := proxyPoolRequestDone(ctx); done != nil {
		return fmt.Sprintf("proxy-pool:%p", done)
	}
	return ""
}

func (s *ProxyPoolAssignmentService) RegisterSessionKey(ctx context.Context, sessionKey string) {
	if s == nil || s.cache == nil {
		return
	}
	sessionKey = proxyPoolSessionKey(sessionKey)
	requestID := proxyPoolRequestID(ctx)
	if requestID == "" || sessionKey == "" {
		return
	}
	// The pending session is intentionally request-scoped until the account is
	// known. AcquireMember moves it into the account-scoped runtime key.
	_ = s.cache.SetPendingSession(ctx, requestID, sessionKey, s.runtimeTTL)
}

func (s *ProxyPoolAssignmentService) EnsureAccountMembers(ctx context.Context, account *Account) ([]ProxyPoolMember, ProxyPoolAssignmentSummary, error) {
	if account == nil {
		return nil, ProxyPoolAssignmentSummary{}, nil
	}
	cfg, handled := account.EffectiveProxyPoolConfig()
	if !handled {
		return nil, ProxyPoolAssignmentSummary{}, nil
	}
	summary := ProxyPoolAssignmentSummary{DesiredCount: cfg.Count, Status: "exhausted"}
	if s == nil || s.members == nil || s.cache == nil {
		return nil, summary, ErrProxyPoolAssignedMembersExhausted
	}
	ApplyProxyPoolDefaults(account.Proxy)
	bindingAccountID := account.ProxyPoolBindingAccountID()
	if account.Proxy.ID <= 0 || bindingAccountID <= 0 {
		return nil, summary, ErrProxyPoolAssignmentInvalidID
	}
	unlock := proxyPoolAssignmentLock(account.Proxy.ID, bindingAccountID)
	defer unlock()
	return s.ensureAccountMembersLocked(ctx, account, nil)
}

func (s *ProxyPoolAssignmentService) ensureAccountMembersLocked(ctx context.Context, account *Account, excludeIDs []int64) ([]ProxyPoolMember, ProxyPoolAssignmentSummary, error) {
	excludeIDs = proxyPoolBoundedMemberIDs(excludeIDs, proxyPoolAssignmentMaxScanMembers)
	cfg, _ := account.EffectiveProxyPoolConfig()
	summary := ProxyPoolAssignmentSummary{DesiredCount: cfg.Count, Status: "exhausted"}
	poolID := account.Proxy.ID
	accountID := account.ProxyPoolBindingAccountID()
	if ctx == nil {
		ctx = context.Background()
	}

	queryCtx := ctx
	writeCtx := ctx
	if account.Proxy.PoolCandidateEnabled {
		hardDeadline := time.Now().Add(proxyPoolAssignmentProbeHardTimeout)
		var writeCancel, queryCancel context.CancelFunc
		writeCtx, writeCancel = context.WithDeadline(context.WithoutCancel(ctx), hardDeadline)
		queryDeadline := hardDeadline.Add(-time.Second)
		if callerDeadline, ok := ctx.Deadline(); ok && callerDeadline.Before(queryDeadline) {
			queryDeadline = callerDeadline
		}
		queryCtx, queryCancel = context.WithDeadline(ctx, queryDeadline)
		defer writeCancel()
		defer queryCancel()
	}
	storedIDs, err := s.cache.GetAccountMembers(queryCtx, poolID, accountID)
	if err != nil {
		return nil, summary, err
	}

	scanned := make(map[int64]struct{}, min(len(excludeIDs)+cfg.Count, proxyPoolAssignmentMaxScanMembers))
	for _, memberID := range excludeIDs {
		scanned[memberID] = struct{}{}
	}
	selected := make([]ProxyPoolMember, 0, cfg.Count)
	selectedIDs := make(map[int64]struct{}, cfg.Count)
	createdOwners := make(map[int64]struct{}, cfg.Count)
	committed := false
	defer func() {
		if committed || len(createdOwners) == 0 {
			return
		}
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		for memberID := range createdOwners {
			_ = s.cache.DeleteMemberOwner(rollbackCtx, poolID, memberID, accountID)
		}
	}()

	claim := func(member ProxyPoolMember) error {
		if len(selected) >= cfg.Count || member.ID <= 0 {
			return nil
		}
		if _, skip := scanned[member.ID]; skip {
			return nil
		}
		scanned[member.ID] = struct{}{}
		if _, exists := selectedIDs[member.ID]; exists {
			return nil
		}
		if !account.Proxy.PoolAllowsSharedAccounts() {
			claimed, created, err := s.cache.ClaimMemberOwner(writeCtx, poolID, member.ID, accountID, s.assignmentTTL)
			if err != nil {
				return err
			}
			if !claimed {
				return nil
			}
			if created {
				createdOwners[member.ID] = struct{}{}
			}
		}
		selected = append(selected, member)
		selectedIDs[member.ID] = struct{}{}
		return nil
	}
	consume := func(batch []ProxyPoolMember, existingOrder []int64) error {
		if len(existingOrder) > 0 {
			byID := proxyPoolMembersByID(batch)
			for _, memberID := range existingOrder {
				if member, ok := byID[memberID]; ok {
					if err := claim(member); err != nil {
						return err
					}
				}
			}
			return nil
		}
		sortMembersStable(batch)
		if len(batch) == 0 {
			return nil
		}
		start := int(hashString(stickyAccountKey(poolID, accountID)) % uint32(len(batch)))
		for offset := 0; offset < len(batch) && len(selected) < cfg.Count; offset++ {
			if err := claim(batch[(start+offset)%len(batch)]); err != nil {
				return err
			}
		}
		return nil
	}

	available, err := s.assignmentCandidates(queryCtx, account.Proxy, s.currentTime(), ProxyPoolAssignmentCandidateQuery{
		ExistingMemberIDs: storedIDs, ExcludeMemberIDs: excludeIDs, Limit: proxyPoolAssignmentMaxScanBatchSize,
		Minimum: cfg.Count, AllowOnDemandProbe: account.Proxy.PoolCandidateEnabled,
	})
	if err != nil && !errors.Is(err, ErrNoProxyPoolMembersAvailable) {
		return nil, summary, err
	}
	if err := consume(available, storedIDs); err != nil {
		return nil, summary, err
	}
	if err := consume(available, nil); err != nil {
		return nil, summary, err
	}

	batchCount := 1
	fillGap := func() error {
		for len(selected) < cfg.Count && len(scanned) < proxyPoolAssignmentMaxScanMembers && batchCount < proxyPoolAssignmentMaxScanBatches {
			batchCount++
			limit := min(proxyPoolAssignmentMaxScanBatchSize, proxyPoolAssignmentMaxScanMembers-len(scanned))
			batch, err := s.assignmentCandidates(queryCtx, account.Proxy, s.currentTime(), ProxyPoolAssignmentCandidateQuery{
				ExcludeMemberIDs: proxyPoolAssignmentIDs(scanned), Limit: limit, Minimum: cfg.Count - len(selected),
				AllowOnDemandProbe: account.Proxy.PoolCandidateEnabled,
			})
			if errors.Is(err, ErrNoProxyPoolMembersAvailable) {
				return nil
			}
			if err != nil {
				if len(selected) > 0 && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
					return nil
				}
				return err
			}
			before := len(scanned)
			if err := consume(batch, nil); err != nil {
				return err
			}
			if len(scanned) == before {
				return nil
			}
		}
		return nil
	}
	if err := fillGap(); err != nil {
		return nil, summary, err
	}

	if account.Proxy.PoolCandidateEnabled && len(selected) > 0 {
		selectedMemberIDs := make([]int64, 0, len(selected))
		for _, member := range selected {
			selectedMemberIDs = append(selectedMemberIDs, member.ID)
		}
		healthy, err := s.assignmentCandidates(writeCtx, account.Proxy, s.currentTime(), ProxyPoolAssignmentCandidateQuery{
			ExistingMemberIDs: selectedMemberIDs, Limit: len(selectedMemberIDs), Minimum: len(selectedMemberIDs), ExistingOnly: true,
		})
		if err != nil && !errors.Is(err, ErrNoProxyPoolMembersAvailable) {
			return nil, summary, err
		}
		healthyByID := proxyPoolMembersByID(healthy)
		kept := selected[:0]
		for _, member := range selected {
			fresh, ok := healthyByID[member.ID]
			if ok {
				kept = append(kept, fresh)
				continue
			}
			delete(selectedIDs, member.ID)
			scanned[member.ID] = struct{}{}
			if _, created := createdOwners[member.ID]; created {
				if err := s.cache.DeleteMemberOwner(writeCtx, poolID, member.ID, accountID); err != nil {
					return nil, summary, err
				}
				delete(createdOwners, member.ID)
			}
		}
		selected = kept
		if err := fillGap(); err != nil {
			return nil, summary, err
		}
	}

	newIDs := make([]int64, 0, len(selected))
	for _, member := range selected {
		newIDs = append(newIDs, member.ID)
	}
	summary = proxyPoolAssignmentSummary(cfg, account.Concurrency, len(selected))
	slots, err := s.slotSnapshots(writeCtx, account, newIDs, cfg.Concurrency, selected)
	if err != nil {
		return nil, summary, err
	}
	summary.ProxyConcurrencySlots = slots
	if len(newIDs) == 0 {
		err = s.cache.DeleteAccountMembers(writeCtx, poolID, accountID)
	} else {
		err = s.cache.SetAccountMembers(writeCtx, poolID, accountID, newIDs, s.assignmentTTL)
	}
	if err != nil {
		return nil, summary, err
	}
	committed = true

	for _, oldID := range storedIDs {
		if _, kept := selectedIDs[oldID]; kept {
			continue
		}
		if err := s.cache.DeleteMemberOwner(writeCtx, poolID, oldID, accountID); err != nil {
			return selected, summary, err
		}
	}
	return selected, summary, nil
}

func (s *ProxyPoolAssignmentService) assignmentCandidates(ctx context.Context, proxy *Proxy, now time.Time, query ProxyPoolAssignmentCandidateQuery) ([]ProxyPoolMember, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return s.assignmentCandidateBatch(ctx, proxyPoolCandidateProxySnapshot(proxy), now, query)
}

func (s *ProxyPoolAssignmentService) assignmentCandidateBatch(ctx context.Context, proxy *Proxy, now time.Time, query ProxyPoolAssignmentCandidateQuery) ([]ProxyPoolMember, error) {
	if proxy == nil {
		return nil, ErrProxyPoolCandidateDisabled
	}
	if proxy.PoolCandidateEnabled {
		if s.candidates == nil {
			return nil, ErrProxyPoolCandidateDisabled
		}
		source, ok := s.candidates.(ProxyPoolAssignmentCandidateSource)
		if !ok {
			return nil, ErrProxyPoolCandidateDisabled
		}
		return source.AssignmentReadyMembers(ctx, proxy, now, query)
	}
	members, err := s.members.ListAvailableMembers(ctx, proxy.ID, now)
	if err != nil {
		return nil, err
	}
	members = filterAvailableMembers(members, now)
	excluded := make(map[int64]struct{}, len(query.ExcludeMemberIDs))
	for _, id := range query.ExcludeMemberIDs {
		excluded[id] = struct{}{}
	}
	out := make([]ProxyPoolMember, 0, len(members))
	appendMember := func(member ProxyPoolMember) bool {
		if _, skip := excluded[member.ID]; skip {
			return false
		}
		out = append(out, member)
		excluded[member.ID] = struct{}{}
		return query.Limit > 0 && len(out) >= query.Limit
	}
	if query.ExistingOnly {
		membersByID := proxyPoolMembersByID(members)
		for _, memberID := range query.ExistingMemberIDs {
			if member, ok := membersByID[memberID]; ok && appendMember(member) {
				break
			}
		}
	} else {
		for _, member := range members {
			if appendMember(member) {
				break
			}
		}
	}
	if len(out) == 0 {
		return nil, ErrNoProxyPoolMembersAvailable
	}
	return out, nil
}

func (s *ProxyPoolAssignmentService) AssignedProxyURLs(ctx context.Context, account *Account) ([]string, error) {
	if account == nil {
		return nil, nil
	}
	_, handled := account.EffectiveProxyPoolConfig()
	if !handled {
		return nil, nil
	}
	if s == nil || s.members == nil || s.cache == nil {
		return nil, ErrProxyPoolAssignedMembersExhausted
	}
	ApplyProxyPoolDefaults(account.Proxy)
	poolID := account.Proxy.ID
	accountID := account.ProxyPoolBindingAccountID()
	if poolID <= 0 || accountID <= 0 {
		return nil, ErrProxyPoolAssignmentInvalidID
	}
	assignedIDs, err := s.cache.GetAccountMembers(ctx, poolID, accountID)
	if err != nil || len(assignedIDs) == 0 {
		return nil, err
	}
	now := s.currentTime()
	var members []ProxyPoolMember
	if account.Proxy.PoolCandidateEnabled {
		members, err = s.assignmentCandidates(ctx, account.Proxy, now, ProxyPoolAssignmentCandidateQuery{
			ExistingMemberIDs: assignedIDs,
			Limit:             len(assignedIDs),
			Minimum:           len(assignedIDs),
			ExistingOnly:      true,
		})
		if errors.Is(err, ErrNoProxyPoolMembersAvailable) {
			return nil, nil
		}
	} else {
		members, err = s.members.ListMembersByProxyID(ctx, poolID)
	}
	if err != nil {
		return nil, err
	}
	members = filterAvailableMembers(members, now)
	membersByID := make(map[int64]ProxyPoolMember, len(members))
	for _, member := range members {
		membersByID[member.ID] = member
	}
	proxyURLs := make([]string, 0, len(assignedIDs))
	seen := make(map[string]struct{}, len(assignedIDs))
	for _, memberID := range assignedIDs {
		member, ok := membersByID[memberID]
		if !ok {
			continue
		}
		proxyURL := strings.TrimSpace(member.NormalizedURL)
		if proxyURL == "" {
			continue
		}
		if _, ok := seen[proxyURL]; ok {
			continue
		}
		seen[proxyURL] = struct{}{}
		proxyURLs = append(proxyURLs, proxyURL)
	}
	return proxyURLs, nil
}

func (s *ProxyPoolAssignmentService) Snapshot(ctx context.Context, account *Account) (ProxyPoolAssignmentSummary, error) {
	cfg, handled := account.EffectiveProxyPoolConfig()
	if !handled {
		return ProxyPoolAssignmentSummary{}, nil
	}
	if s == nil || s.cache == nil {
		return ProxyPoolAssignmentSummary{DesiredCount: cfg.Count, Status: "exhausted"}, ErrProxyPoolAssignedMembersExhausted
	}
	summary := ProxyPoolAssignmentSummary{DesiredCount: cfg.Count, Status: "exhausted"}
	bindingAccountID := account.ProxyPoolBindingAccountID()
	memberIDs, err := s.cache.GetAccountMembers(ctx, account.Proxy.ID, bindingAccountID)
	if err != nil {
		return summary, err
	}
	summary.AssignedCount = len(memberIDs)
	summary.AvailableCount = len(memberIDs)
	summary.EffectiveConcurrency = EffectiveAccountProxyPoolConcurrency(account.Concurrency, len(memberIDs), cfg.Concurrency)
	if len(memberIDs) >= cfg.Count {
		summary.Status = "ready"
	} else if len(memberIDs) > 0 {
		summary.Status = "degraded"
	}
	if len(memberIDs) > 0 {
		var members []ProxyPoolMember
		if s.members != nil {
			members, err = s.members.ListMembersByProxyID(ctx, account.Proxy.ID)
			if err != nil {
				return summary, err
			}
		}
		summary.ProxyConcurrencySlots, err = s.slotSnapshots(ctx, account, memberIDs, cfg.Concurrency, members)
		if err != nil {
			return summary, err
		}
	}
	return summary, nil
}

func (s *ProxyPoolAssignmentService) AcquireRequestMember(ctx context.Context, account *Account) (resultMember *ProxyPoolMember, resultLease string, resultSummary ProxyPoolAssignmentSummary, handled bool, resultErr error) {
	if account == nil {
		return nil, "", ProxyPoolAssignmentSummary{}, false, nil
	}
	cfg, handled := account.EffectiveProxyPoolConfig()
	if !handled {
		return nil, "", ProxyPoolAssignmentSummary{}, false, nil
	}
	summary := ProxyPoolAssignmentSummary{DesiredCount: cfg.Count, Status: "exhausted"}
	if s == nil || s.members == nil || s.cache == nil {
		return nil, "", summary, true, ErrProxyPoolAssignedMembersExhausted
	}
	ApplyProxyPoolDefaults(account.Proxy)
	poolID := account.Proxy.ID
	accountID := account.ProxyPoolBindingAccountID()
	if poolID <= 0 || accountID <= 0 {
		return nil, "", summary, true, ErrProxyPoolAssignmentInvalidID
	}
	unlock := proxyPoolAssignmentLock(poolID, accountID)
	defer func() {
		defer unlock()
		if resultErr == nil && resultMember != nil && resultLease != "" {
			key := proxyPoolRequestLeaseKey{ProxyPoolAssignmentScopeFromContext(ctx), poolID, accountID, proxyPoolRequestID(ctx), resultLease, resultMember.ID}
			lease := &proxyPoolRequestLease{released: make(chan struct{})}
			if _, loaded := s.requestLeases.LoadOrStore(key, lease); !loaded {
				s.ensureWatcher(proxyPoolRequestDone(ctx), key, lease.released)
			}
		}
	}()
	requestID := proxyPoolRequestID(ctx)
	if requestID == "" {
		members, current, ensureErr := s.ensureAccountMembersLocked(ctx, account, nil)
		if ensureErr != nil && !errors.Is(ensureErr, ErrProxyPoolAssignedMembersExhausted) {
			return nil, "", current, true, ensureErr
		}
		if len(members) == 0 {
			return nil, "", current, true, ErrProxyPoolAssignedMembersExhausted
		}
		return &members[0], "", current, true, nil
	}

	existing, err := s.cache.GetRequest(ctx, poolID, accountID, requestID)
	if err != nil {
		return nil, "", summary, true, err
	}
	if existing != nil && existing.MemberID > 0 && existing.LeaseToken != "" {
		bound, err := s.cache.GetAccountMembers(ctx, poolID, accountID)
		if err != nil {
			return nil, "", summary, true, err
		}
		available, availableErr := s.assignmentCandidates(ctx, account.Proxy, s.currentTime(), ProxyPoolAssignmentCandidateQuery{
			ExistingMemberIDs:  []int64{existing.MemberID},
			Limit:              1,
			Minimum:            1,
			AllowOnDemandProbe: account.Proxy.PoolCandidateEnabled,
			ExistingOnly:       true,
		})
		if availableErr != nil && !errors.Is(availableErr, ErrNoProxyPoolMembersAvailable) {
			return nil, "", summary, true, availableErr
		}
		member := proxyPoolAssignmentMember(available, existing.MemberID)
		if member != nil && proxyPoolAssignmentContains(bound, existing.MemberID) {
			if !account.Proxy.PoolAllowsSharedAccounts() {
				claimed, _, claimErr := s.cache.ClaimMemberOwner(ctx, poolID, existing.MemberID, accountID, s.assignmentTTL)
				if claimErr != nil {
					return nil, "", summary, true, claimErr
				}
				if !claimed {
					member = nil
				}
			}
		}
		if member != nil {
			result, acquireErr := s.cache.AcquireMember(ctx, poolID, accountID, requestID, uuid.NewString(), existing.SessionKey, []int64{existing.MemberID}, nil, cfg.Concurrency, s.runtimeTTL)
			if acquireErr != nil {
				return nil, "", summary, true, acquireErr
			}
			if result.MemberID == existing.MemberID && result.LeaseToken != "" {
				summary = proxyPoolAssignmentSummary(cfg, account.Concurrency, len(bound))
				return member, result.LeaseToken, summary, true, nil
			}
		}
		_, failErr := s.cache.FailMember(ctx, poolID, accountID, requestID, existing.LeaseToken, existing.MemberID, existing.SessionKey, s.runtimeTTL)
		if failErr != nil {
			return nil, "", summary, true, failErr
		}
	}

	tried, err := s.cache.GetTriedMembers(ctx, poolID, accountID, requestID)
	if err != nil {
		return nil, "", summary, true, err
	}
	members, summary, ensureErr := s.ensureAccountMembersLocked(ctx, account, tried)
	if ensureErr != nil && !errors.Is(ensureErr, ErrProxyPoolAssignedMembersExhausted) {
		return nil, "", summary, true, ensureErr
	}
	if len(members) == 0 {
		return nil, "", summary, true, ErrProxyPoolAssignedMembersExhausted
	}
	sessionKey, err := s.cache.GetPendingSession(ctx, requestID)
	if err != nil {
		return nil, "", summary, true, err
	}
	memberIDs := make([]int64, 0, len(members))
	for _, member := range members {
		memberIDs = append(memberIDs, member.ID)
	}
	acquire := func(candidateIDs []int64) (ProxyPoolAcquireResult, error) {
		return s.cache.AcquireMember(ctx, poolID, accountID, requestID, uuid.NewString(), sessionKey, candidateIDs, tried, cfg.Concurrency, s.runtimeTTL)
	}
	var result ProxyPoolAcquireResult
	if sessionKey == "" {
		if preferredIDs := proxyPoolPreferredMemberIDs(members, proxyPoolPreferredURLs(ctx)); len(preferredIDs) > 0 {
			result, err = acquire(preferredIDs)
			if err != nil {
				return nil, "", summary, true, err
			}
		}
	}
	if result.MemberID <= 0 || result.LeaseToken == "" {
		result, err = acquire(memberIDs)
	}
	if err != nil {
		return nil, "", summary, true, err
	}
	member := proxyPoolAssignmentMember(members, result.MemberID)
	if member == nil || result.LeaseToken == "" {
		return nil, "", summary, true, ErrProxyPoolAssignedMembersExhausted
	}
	return member, result.LeaseToken, summary, true, nil
}

func proxyPoolAssignmentLock(poolID, accountID int64) func() {
	key := uint64(poolID)*11400714819323198485 ^ uint64(accountID)
	mu := &proxyPoolAssignmentMutexShards[key%proxyPoolAssignmentMutexShardCount]
	mu.Lock()
	return mu.Unlock
}

func proxyPoolAssignmentSummary(cfg AccountProxyPoolConfig, accountConcurrency, assigned int) ProxyPoolAssignmentSummary {
	summary := ProxyPoolAssignmentSummary{DesiredCount: cfg.Count, AssignedCount: assigned, AvailableCount: assigned, EffectiveConcurrency: EffectiveAccountProxyPoolConcurrency(accountConcurrency, assigned, cfg.Concurrency), Status: "ready"}
	if assigned == 0 {
		summary.Status = "exhausted"
	} else if assigned < cfg.Count {
		summary.Status = "degraded"
	}
	return summary
}

func proxyPoolAssignmentIDs(set map[int64]struct{}) []int64 {
	ids := make([]int64, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	return ids
}

func proxyPoolAssignmentContains(ids []int64, target int64) bool {
	for _, id := range ids {
		if id == target {
			return true
		}
	}
	return false
}

func proxyPoolAssignmentMember(members []ProxyPoolMember, id int64) *ProxyPoolMember {
	for i := range members {
		if members[i].ID == id {
			return &members[i]
		}
	}
	return nil
}

func proxyPoolPreferredMemberIDs(members []ProxyPoolMember, preferredURLs []string) []int64 {
	if len(members) == 0 || len(preferredURLs) == 0 {
		return nil
	}
	preferred := make(map[string]struct{}, len(preferredURLs))
	for _, proxyURL := range preferredURLs {
		proxyURL = strings.TrimSpace(proxyURL)
		if proxyURL != "" {
			preferred[proxyURL] = struct{}{}
		}
	}
	memberIDs := make([]int64, 0, len(members))
	for _, member := range members {
		if _, ok := preferred[strings.TrimSpace(member.NormalizedURL)]; ok {
			memberIDs = append(memberIDs, member.ID)
		}
	}
	return memberIDs
}

func (s *ProxyPoolAssignmentService) MarkRequestMemberFailedByID(ctx context.Context, requestID, leaseToken string, account *Account, memberID int64) {
	if s == nil || s.cache == nil || account == nil || account.Proxy == nil || memberID == 0 || strings.TrimSpace(requestID) == "" || strings.TrimSpace(leaseToken) == "" {
		return
	}
	requestID = strings.TrimSpace(requestID)
	poolID := account.Proxy.ID
	bindingAccountID := account.ProxyPoolBindingAccountID()
	if poolID <= 0 || bindingAccountID <= 0 {
		return
	}
	unlock := proxyPoolAssignmentLock(poolID, bindingAccountID)
	defer unlock()
	ctx = WithProxyPoolAssignmentScope(context.Background(), ProxyPoolAssignmentScopeFromContext(ctx))
	state, err := s.cache.GetRequest(ctx, poolID, bindingAccountID, requestID)
	if err != nil || state == nil || state.MemberID != memberID || state.LeaseToken != leaseToken {
		return
	}
	_, _ = s.cache.FailMember(ctx, poolID, bindingAccountID, requestID, leaseToken, memberID, state.SessionKey, s.runtimeTTL)
}

func (s *ProxyPoolAssignmentService) ReleaseRequestForAccount(ctx context.Context, poolID, accountID int64, leaseToken string, memberID int64) {
	if s == nil || s.cache == nil || poolID == 0 || accountID == 0 || strings.TrimSpace(leaseToken) == "" || memberID == 0 {
		return
	}
	requestID := proxyPoolRequestID(ctx)
	if requestID == "" {
		return
	}
	s.releaseRequestLease(ctx, proxyPoolRequestLeaseKey{ProxyPoolAssignmentScopeFromContext(ctx), poolID, accountID, requestID, leaseToken, memberID})
}

func (s *ProxyPoolAssignmentService) releaseRequestLease(ctx context.Context, key proxyPoolRequestLeaseKey) {
	ctx = WithProxyPoolAssignmentScope(ctx, key.scope)
	// Explicit turn cleanup and cancellation must share one lease owner, not
	// merely rely on Redis making repeated release commands harmless.
	unlock := proxyPoolAssignmentLock(key.poolID, key.accountID)
	defer unlock()
	if value, loaded := s.requestLeases.Load(key); loaded {
		lease := value.(*proxyPoolRequestLease)
		if lease.holds > 0 {
			lease.releasePending = true
			return
		}
		s.requestLeases.Delete(key)
		defer close(lease.released)
		_ = s.cache.ReleaseRequest(context.WithoutCancel(ctx), key.poolID, key.accountID, key.requestID, key.leaseToken, key.memberID)
	}
}

// A returned refresh token may require bounded identity verification and CAS
// persistence after cancellation. Keep the existing lease owned until that work ends.
func (s *ProxyPoolAssignmentService) retainRequestLease(ctx context.Context, key proxyPoolRequestLeaseKey) (func(), error) {
	unlock := proxyPoolAssignmentLock(key.poolID, key.accountID)
	value, loaded := s.requestLeases.Load(key)
	if !loaded {
		unlock()
		return nil, siwcProxyChanged()
	}
	lease := value.(*proxyPoolRequestLease)
	lease.holds++
	unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			unlock := proxyPoolAssignmentLock(key.poolID, key.accountID)
			lease.holds--
			pending := lease.holds == 0 && lease.releasePending
			unlock()
			if pending {
				s.releaseRequestLease(ctx, key)
			}
		})
	}, nil
}

// ClearAccount follows ordinary assignment indexes. Owners held only by legacy
// State assignments expire with their existing TTL (24 hours by default).
func (s *ProxyPoolAssignmentService) ClearAccount(ctx context.Context, accountID int64) {
	if s == nil || s.cache == nil || accountID <= 0 {
		return
	}
	pools, _ := s.cache.ListAccountPools(ctx, accountID)
	for _, poolID := range pools {
		s.clearAccountPool(ctx, poolID, accountID)
	}
}

func (s *ProxyPoolAssignmentService) ClearPool(ctx context.Context, poolID int64) {
	if s == nil || s.cache == nil || poolID <= 0 {
		return
	}
	accounts, _ := s.cache.ListPoolAccounts(ctx, poolID)
	for _, accountID := range accounts {
		s.clearAccountPool(ctx, poolID, accountID)
	}
}

func (s *ProxyPoolAssignmentService) clearAccountPool(ctx context.Context, poolID, accountID int64) {
	if poolID <= 0 || accountID <= 0 {
		return
	}
	unlock := proxyPoolAssignmentLock(poolID, accountID)
	defer unlock()
	memberIDs, err := s.cache.GetAccountMembers(ctx, poolID, accountID)
	if err != nil {
		return
	}
	if err := s.cache.ClearRuntime(ctx, poolID, accountID); err != nil {
		return
	}
	if err := s.cache.DeleteAccountMembers(ctx, poolID, accountID); err != nil {
		return
	}
	for _, memberID := range memberIDs {
		_ = s.cache.DeleteMemberOwner(ctx, poolID, memberID, accountID)
	}
}

func (s *ProxyPoolAssignmentService) slotSnapshots(ctx context.Context, account *Account, memberIDs []int64, maxConcurrency int, members []ProxyPoolMember) ([]ProxyPoolConcurrencySlot, error) {
	if len(memberIDs) == 0 {
		return nil, nil
	}
	poolID := account.Proxy.ID
	counts, err := s.cache.GetActiveMemberCounts(ctx, poolID, account.ProxyPoolBindingAccountID(), memberIDs)
	if err != nil {
		return nil, err
	}
	memberByID := make(map[int64]ProxyPoolMember, len(members))
	for _, member := range members {
		memberByID[member.ID] = member
	}
	var geos map[int64]ProxyPoolMemberGeo
	if s.geoCache != nil {
		geos, _ = s.geoCache.GetMemberGeos(ctx, poolID, memberIDs)
	}
	out := make([]ProxyPoolConcurrencySlot, 0, len(memberIDs))
	for _, memberID := range memberIDs {
		current := -1
		if counts != nil {
			current = counts[memberID]
		}
		slot := ProxyPoolConcurrencySlot{MemberID: memberID, CurrentConcurrency: current, MaxConcurrency: maxConcurrency, HealthStatus: "unknown"}
		if member, ok := memberByID[memberID]; ok {
			slot.Address = maskProxyPoolAddress(member.NormalizedURL)
			slot.Protocol = member.Scheme
			slot.Country = member.Country
			slot.Region = member.Region
			slot.LatencyMs = member.LatencyMs
			slot.HealthStatus = proxyPoolMemberHealthStatus(member, s.currentTime())
		}
		if geo, ok := geos[memberID]; ok {
			if country := strings.TrimSpace(geo.Country); country != "" {
				slot.Country = country
			}
			if region := strings.TrimSpace(geo.Region); region != "" {
				slot.Region = region
			}
		}
		out = append(out, slot)
	}
	return out, nil
}

func proxyPoolMemberHealthStatus(member ProxyPoolMember, now time.Time) string {
	if member.DeletedAt != nil || !member.Enabled || member.Status == ProxyPoolMemberStatusInactive {
		return "disabled"
	}
	if member.DisabledUntil != nil && member.DisabledUntil.After(now) {
		return "cooldown"
	}
	if member.Status == ProxyPoolMemberStatusActive {
		return "healthy"
	}
	return strings.TrimSpace(member.Status)
}

func maskProxyPoolAddress(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if parsed, err := parseProxyURL(raw); err == nil && parsed != nil {
		return parsed.Scheme + "://" + parsed.Host
	}
	return raw
}

// ensureWatcher maintains the normal lease lifecycle for long-running requests (for example SSE):
// heartbeat while active, then release on completion. It does not compensate failures.
func (s *ProxyPoolAssignmentService) ensureWatcher(done <-chan struct{}, key proxyPoolRequestLeaseKey, released <-chan struct{}) {
	if s == nil || s.cache == nil || done == nil {
		return
	}
	interval := s.runtimeTTL / 3
	if interval <= 0 {
		interval = time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer func() {
			ticker.Stop()
			s.releaseRequestLease(context.Background(), key)
		}()
		for {
			select {
			case <-done:
				return
			case <-released:
				return
			case <-ticker.C:
				_ = s.cache.HeartbeatMember(WithProxyPoolAssignmentScope(context.Background(), key.scope), key.poolID, key.accountID, key.requestID, key.leaseToken, s.runtimeTTL)
			}
		}
	}()
}

func (s *ProxyPoolAssignmentService) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func accountProxyPoolAcquireFunc(resolver *ProxyResolver, account *Account, preferredURLSets ...[]string) func(context.Context) (bool, func(), error) {
	if account == nil {
		return nil
	}
	_, handled := account.EffectiveProxyPoolConfig()
	if resolver == nil || resolver.assignment == nil || resolver.assignment.cache == nil || !handled {
		return nil
	}
	return func(ctx context.Context) (bool, func(), error) {
		if ctx == nil {
			ctx = context.Background()
		}
		if len(preferredURLSets) > 0 {
			ctx = withProxyPoolPreferredURLs(ctx, preferredURLSets[0])
		}
		leaseCtx := ctx
		var leaseCancel context.CancelFunc
		if proxyPoolRequestDone(leaseCtx) == nil {
			leaseCtx, leaseCancel = context.WithCancel(leaseCtx)
		}
		_, acquired, releaseProxy, err := resolver.PrepareAccountProxyPoolRequest(leaseCtx, account)
		if err != nil || !acquired {
			if leaseCancel != nil {
				leaseCancel()
			}
			return acquired, releaseProxy, err
		}
		if leaseCancel == nil {
			return true, releaseProxy, nil
		}
		return true, combineProxyPoolRelease(releaseProxy, leaseCancel), nil
	}
}

func combineProxyPoolRelease(accountRelease, proxyRelease func()) func() {
	if accountRelease == nil && proxyRelease == nil {
		return nil
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if proxyRelease != nil {
				proxyRelease()
			}
			if accountRelease != nil {
				accountRelease()
			}
		})
	}
}

func proxyPoolWaitConcurrency(account *Account, cfg AccountProxyPoolConfig, summary ProxyPoolAssignmentSummary) int {
	if summary.EffectiveConcurrency > 0 {
		return summary.EffectiveConcurrency
	}
	if account == nil {
		return 1
	}
	anticipated := EffectiveAccountProxyPoolConcurrency(account.Concurrency, cfg.Count, cfg.Concurrency)
	if anticipated > 0 {
		return anticipated
	}
	return account.Concurrency
}

func prepareAccountSelectionProxyPool(ctx context.Context, resolver *ProxyResolver, account *Account, acquired bool, release func(), waitPlan *AccountWaitPlan, defaultTimeout time.Duration, defaultMaxWaiting int, allowWait ...bool) (bool, func(), *AccountWaitPlan, error) {
	waitAllowed := true
	if len(allowWait) > 0 {
		waitAllowed = allowWait[0]
	}
	if account == nil {
		return acquired, release, waitPlan, nil
	}
	cfg, handled := account.EffectiveProxyPoolConfig()
	proxyAcquire := accountProxyPoolAcquireFunc(resolver, account, proxyPoolPreferredURLs(ctx))
	if proxyAcquire == nil || !handled {
		return acquired, release, waitPlan, nil
	}
	var summary ProxyPoolAssignmentSummary
	var proxyAcquired bool
	var proxyRelease func()
	var err error
	if acquired {
		summary, proxyAcquired, proxyRelease, err = resolver.PrepareAccountProxyPoolRequest(ctx, account)
	} else {
		summary, err = resolver.EnsureAccountProxyPoolAssignment(ctx, account)
	}
	if err != nil {
		if acquired && release != nil {
			release()
		}
		return false, nil, nil, err
	}
	if waitPlan == nil {
		waitPlan = &AccountWaitPlan{AccountID: account.SchedulingAccountID(), Timeout: defaultTimeout, MaxWaiting: defaultMaxWaiting}
	}
	waitPlan.MaxConcurrency = proxyPoolWaitConcurrency(account, cfg, summary)
	if waitPlan.Timeout <= 0 {
		waitPlan.Timeout = defaultTimeout
	}
	if waitPlan.MaxWaiting <= 0 {
		waitPlan.MaxWaiting = defaultMaxWaiting
	}
	waitPlan.AcquireProxySlot = proxyAcquire
	if acquired && !proxyAcquired {
		if release != nil {
			release()
		}
		if !waitAllowed {
			return false, nil, nil, ErrProxyPoolAssignedMembersExhausted
		}
		waitPlan.Scope = "proxy_ip"
		return false, nil, waitPlan, nil
	}
	if !acquired && (summary.EffectiveConcurrency <= 0 || cfg.Concurrency > 0 && summary.EffectiveConcurrency < account.Concurrency) {
		waitPlan.Scope = "proxy_ip"
	}
	if acquired {
		return true, combineProxyPoolRelease(release, proxyRelease), nil, nil
	}
	return false, nil, waitPlan, nil
}

// parseProxyURL is kept small and local to avoid exposing URL parsing details in DTOs.
func parseProxyURL(raw string) (*proxyURL, error) { return newProxyURL(raw) }

type proxyURL struct{ Scheme, Host string }

func newProxyURL(raw string) (*proxyURL, error) {
	i := strings.Index(raw, "://")
	if i <= 0 {
		return nil, errors.New("invalid proxy url")
	}
	rest := raw[i+3:]
	if j := strings.IndexAny(rest, "/?#"); j >= 0 {
		rest = rest[:j]
	}
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		rest = rest[at+1:]
	}
	if rest == "" {
		return nil, errors.New("invalid proxy host")
	}
	return &proxyURL{Scheme: strings.ToLower(raw[:i]), Host: rest}, nil
}
