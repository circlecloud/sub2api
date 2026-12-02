package service

import (
	"context"
	"net"
	"net/url"
	"sort"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	DefaultProxyPoolObservabilityPageSize = 50
	MaxProxyPoolObservabilityPageSize     = 200
	DefaultProxyPoolMemberQualityTTL      = 30 * 24 * time.Hour
)

const (
	ProxyPoolObservabilityStatusAll         = "all"
	ProxyPoolObservabilityStatusEnabled     = "enabled"
	ProxyPoolObservabilityStatusRateLimited = "rate_limited"
	ProxyPoolObservabilityStatusUnreachable = "unreachable"
	ProxyPoolObservabilityStatusDisabled    = "disabled"
	ProxyPoolObservabilityStatusInUse       = "in_use"
	ProxyPoolObservabilityStatusAvailable   = ProxyPoolObservabilityStatusEnabled
	ProxyPoolObservabilityStatusLimited     = ProxyPoolObservabilityStatusRateLimited
	ProxyPoolObservabilityStatusInactive    = ProxyPoolObservabilityStatusDisabled
)

type ProxyPoolMemberCounts struct {
	Total     int64
	Enabled   int64
	Disabled  int64
	Available int64
	Inactive  int64
}


type ProxyPoolMemberObservabilityRepository interface {
	CountMembersByProxyID(ctx context.Context, poolID int64, now time.Time) (ProxyPoolMemberCounts, error)
	ListMembersByProxyIDPage(ctx context.Context, input ProxyPoolMemberPageQuery) ([]ProxyPoolMember, int64, error)
}


type ProxyPoolObservabilitySnapshot struct {
	GeneratedAt time.Time                      `json:"generated_at"`
	Pool        ProxyPoolObservabilityPoolInfo `json:"pool"`
	Summary     ProxyPoolObservabilitySummary  `json:"summary"`
	WarmPool    ProxyPoolCandidateStats        `json:"warm_pool"`
	RecentLogs  []ProxyPoolSwitchLogEntry      `json:"recent_logs"`
}

type ProxyPoolObservabilityPoolInfo struct {
	PoolID   int64  `json:"pool_id"`
	PoolName string `json:"pool_name"`
	Strategy string `json:"strategy"`
	Engine   string `json:"engine"`
}

type ProxyPoolObservabilitySummary struct {
	MemberCount       int64 `json:"member_count"`
	EnabledCount      int64 `json:"enabled_count"`
	RateLimitedCount  int64 `json:"rate_limited_count"`
	UnreachableCount  int64 `json:"unreachable_count"`
	DisabledCount     int64 `json:"disabled_count"`
	InUseCount        int64 `json:"in_use_count"`
	RecentSwitchCount int64 `json:"recent_switch_count"`
	AvailableCount    int64 `json:"available_count,omitempty"`
	LimitedCount      int64 `json:"limited_count,omitempty"`
	InactiveCount     int64 `json:"inactive_count,omitempty"`
}

type ProxyPoolObservabilityMember struct {
	MemberID              int64      `json:"member_id"`
	ProxyID               int64      `json:"proxy_id"`
	Name                  string     `json:"name,omitempty"`
	RawURL                string     `json:"raw_url,omitempty"`
	NormalizedURL         string     `json:"normalized_url,omitempty"`
	DisplayAddress        string     `json:"display_address,omitempty"`
	Scheme                string     `json:"scheme,omitempty"`
	MemberStatus          string     `json:"member_status"`
	Enabled               bool       `json:"enabled"`
	Weight                int        `json:"weight"`
	Priority              int        `json:"priority"`
	SortOrder             int        `json:"sort_order"`
	ExitIP                string     `json:"exit_ip,omitempty"`
	Country               string     `json:"country,omitempty"`
	CountryCode           string     `json:"country_code,omitempty"`
	Region                string     `json:"region,omitempty"`
	City                  string     `json:"city,omitempty"`
	GeoCheckedAt          *time.Time `json:"geo_checked_at,omitempty"`
	LatencyMs             *int       `json:"latency_ms,omitempty"`
	LatencyStatus         string     `json:"latency_status,omitempty"`
	LatencyMessage        string     `json:"latency_message,omitempty"`
	ConnectivityStatus    string     `json:"connectivity_status,omitempty"`
	UpstreamStatus        string     `json:"upstream_status,omitempty"`
	UpstreamStatusCode    int        `json:"upstream_status_code,omitempty"`
	QualityStatus         string     `json:"quality_status,omitempty"`
	QualityScore          *int       `json:"quality_score,omitempty"`
	QualityGrade          string     `json:"quality_grade,omitempty"`
	QualitySummary        string     `json:"quality_summary,omitempty"`
	QualityChecked        *int64     `json:"quality_checked,omitempty"`
	LastError             *string    `json:"last_error,omitempty"`
	LastCheckedAt         *time.Time `json:"last_checked_at,omitempty"`
	DisabledUntil         *time.Time `json:"disabled_until,omitempty"`
	SuccessCount          int64      `json:"success_count"`
	FailureCount          int64      `json:"failure_count"`
	ConsecutiveFailures   int        `json:"consecutive_failures"`
	ObservabilityStatus   string     `json:"status"`
	AssignedAccountID     int64      `json:"assigned_account_id,omitempty"`
	StatusLabel           string     `json:"status_label,omitempty"`
	CurrentStateLabel     string     `json:"current_state_label,omitempty"`
	RecentSwitchCount     int64      `json:"recent_switch_count,omitempty"`
	DisplayStatus         string     `json:"display_status"`
	DisplayStatusReason   string     `json:"display_status_reason,omitempty"`
	InUse                 int        `json:"in_use"`
	TotalSelections       int64      `json:"total_selections"`
	LastSelectedAt        time.Time  `json:"last_selected_at,omitempty"`
	LastFailureAt         time.Time  `json:"last_failure_at,omitempty"`
	LastStatusCode        int        `json:"last_status_code,omitempty"`
	LastTargetURL         string     `json:"last_target_url,omitempty"`
	LastTargetHost        string     `json:"last_target_host,omitempty"`
	LastRetryAfterRaw     string     `json:"last_retry_after_raw,omitempty"`
	LastRetryAfterSeconds int        `json:"last_retry_after_seconds,omitempty"`
	LastDisabledUntil     time.Time  `json:"last_disabled_until,omitempty"`
}

type ProxyPoolObservabilityMemberQuery struct {
	PoolID    int64
	Page      int
	PageSize  int
	Status    string
	Search    string
	SortBy    string
	SortOrder string
	MemberIDs []int64
}

type ProxyPoolObservabilityMemberPage struct {
	Data     []ProxyPoolObservabilityMember `json:"data"`
	Total    int64                          `json:"total"`
	Page     int                            `json:"page"`
	PageSize int                            `json:"page_size"`
}

type ProxyPoolObservabilityLogPage struct {
	Items    []ProxyPoolSwitchLogEntry `json:"items"`
	Capacity int                       `json:"capacity"`
	Limit    int                       `json:"limit"`
}



func (s *ProxyPoolObservabilityService) GetSnapshot(ctx context.Context, poolID int64) (*ProxyPoolObservabilitySnapshot, error) {
	proxy, err := s.requirePoolProxy(ctx, poolID)
	if err != nil {
		return nil, err
	}
	if s.observabilityRepo == nil {
		return nil, infraerrors.InternalServer("PROXY_POOL_OBSERVABILITY_REPOSITORY_UNAVAILABLE", "proxy pool observability repository unavailable")
	}
	now := s.currentTime()
	counts, err := s.observabilityRepo.CountMembersByProxyID(ctx, poolID, now)
	if err != nil {
		return nil, err
	}
	telemetry := s.telemetry()
	logs := telemetry.Logs(poolID, DefaultProxyPoolSwitchLogQueryLimit)
	runtime := s.runtimeSnapshot(ctx, poolID)
	priorityIDs := proxyPoolObservabilityRuntimePriorityMemberIDs(runtime, now)
	rateLimitedCount, err := s.countMembersPage(ctx, ProxyPoolMemberPageQuery{PoolID: poolID, Now: now, Page: 1, PageSize: 1, Status: ProxyPoolObservabilityStatusRateLimited, RuntimeStatusMemberIDs: proxyPoolObservabilityRuntimeStatusMemberIDs(runtime, ProxyPoolObservabilityStatusRateLimited, now)})
	if err != nil {
		return nil, err
	}
	unreachableCount, err := s.countMembersPage(ctx, ProxyPoolMemberPageQuery{PoolID: poolID, Now: now, Page: 1, PageSize: 1, Status: ProxyPoolObservabilityStatusUnreachable, RuntimeStatusMemberIDs: proxyPoolObservabilityRuntimeStatusMemberIDs(runtime, ProxyPoolObservabilityStatusUnreachable, now), ExcludeMemberIDs: proxyPoolObservabilityRuntimeNonUnreachablePriorityMemberIDs(runtime, now)})
	if err != nil {
		return nil, err
	}
	inUseCount, err := s.countMembersPage(ctx, ProxyPoolMemberPageQuery{PoolID: poolID, Now: now, Page: 1, PageSize: 1, Status: ProxyPoolObservabilityStatusInUse, MemberIDs: proxyPoolObservabilityRuntimeStatusMemberIDs(runtime, ProxyPoolObservabilityStatusInUse, now)})
	if err != nil {
		return nil, err
	}
	enabledCount, err := s.countMembersPage(ctx, ProxyPoolMemberPageQuery{PoolID: poolID, Now: now, Page: 1, PageSize: 1, Status: ProxyPoolObservabilityStatusEnabled, ExcludeMemberIDs: priorityIDs})
	if err != nil {
		return nil, err
	}
	disabledCount, err := s.countMembersPage(ctx, ProxyPoolMemberPageQuery{PoolID: poolID, Now: now, Page: 1, PageSize: 1, Status: ProxyPoolObservabilityStatusDisabled})
	if err != nil {
		return nil, err
	}
	return &ProxyPoolObservabilitySnapshot{
		GeneratedAt: now,
		Pool:        ProxyPoolObservabilityPoolInfo{PoolID: proxy.ID, PoolName: proxy.Name, Strategy: proxy.PoolStrategy, Engine: proxy.PoolEngine},
		Summary:     ProxyPoolObservabilitySummary{MemberCount: counts.Total, EnabledCount: enabledCount, RateLimitedCount: rateLimitedCount, UnreachableCount: unreachableCount, DisabledCount: disabledCount, InUseCount: inUseCount, RecentSwitchCount: int64(len(logs)), AvailableCount: enabledCount, LimitedCount: rateLimitedCount, InactiveCount: disabledCount},
		WarmPool:    s.warmPoolStats(proxy, now),
		RecentLogs:  logs,
	}, nil
}

func (s *ProxyPoolObservabilityService) warmPoolStats(proxy *Proxy, now time.Time) ProxyPoolCandidateStats {
	if proxy == nil {
		return ProxyPoolCandidateStats{}
	}
	if s != nil && s.resolver != nil && s.resolver.candidates != nil {
		if source, ok := s.resolver.candidates.(ProxyPoolCandidateStatsSource); ok {
			return source.Stats(proxy, now)
		}
	}
	proxy = cloneProxy(proxy)
	ApplyProxyPoolDefaults(proxy)
	return ProxyPoolCandidateStats{Enabled: proxy.PoolCandidateEnabled, CandidateSize: proxy.PoolCandidateSize, RefillBelow: proxy.PoolCandidateRefillBelow, EntryTTLSeconds: proxy.PoolCandidateEntryTTLSeconds, ProbeIntervalSeconds: proxy.PoolCandidateProbeIntervalSeconds, ProbeTimeoutSeconds: proxy.PoolCandidateProbeTimeoutSeconds, ProbeConcurrency: proxy.PoolCandidateProbeConcurrency}
}

func (s *ProxyPoolObservabilityService) countMembersPage(ctx context.Context, query ProxyPoolMemberPageQuery) (int64, error) {
	if len(query.MemberIDs) == 0 && query.Status == ProxyPoolObservabilityStatusInUse {
		return 0, nil
	}
	_, total, err := s.observabilityRepo.ListMembersByProxyIDPage(ctx, query)
	return total, err
}


func (s *ProxyPoolObservabilityService) GetMemberDetail(ctx context.Context, poolID, memberID int64, limit int) (*ProxyPoolObservabilityMemberDetail, error) {
	if memberID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_PROXY_POOL_MEMBER_ID", "invalid proxy pool member id")
	}
	page, err := s.ListMembers(ctx, ProxyPoolObservabilityMemberQuery{PoolID: poolID, Page: 1, PageSize: 1, Status: ProxyPoolObservabilityStatusAll, MemberIDs: []int64{memberID}})
	if err != nil {
		return nil, err
	}
	if len(page.Data) == 0 {
		return nil, ErrProxyPoolMemberNotFound
	}
	if limit <= 0 {
		limit = DefaultProxyPoolSwitchLogQueryLimit
	}
	if limit > MaxProxyPoolSwitchLogQueryLimit {
		limit = MaxProxyPoolSwitchLogQueryLimit
	}
	logs := proxyPoolObservabilityFilterMemberLogs(s.telemetry().Logs(poolID, MaxProxyPoolSwitchLogQueryLimit), memberID, limit)
	detail := &ProxyPoolObservabilityMemberDetail{Member: page.Data[0], Logs: ProxyPoolObservabilityLogPage{Items: logs, Capacity: s.telemetry().capacity, Limit: limit}}
	if s.memberQualityCache != nil {
		if qualities, cacheErr := s.memberQualityCache.GetMemberQualities(ctx, poolID, []int64{memberID}); cacheErr == nil {
			if quality, ok := qualities[memberID]; ok {
				detail.Quality = &quality
			}
		}
	}
	return detail, nil
}

func (s *ProxyPoolObservabilityService) ListLogs(ctx context.Context, poolID int64, limit int) (*ProxyPoolObservabilityLogPage, error) {
	if _, err := s.requirePoolProxy(ctx, poolID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = DefaultProxyPoolSwitchLogQueryLimit
	}
	if limit > MaxProxyPoolSwitchLogQueryLimit {
		limit = MaxProxyPoolSwitchLogQueryLimit
	}
	telemetry := s.telemetry()
	return &ProxyPoolObservabilityLogPage{Items: telemetry.Logs(poolID, limit), Capacity: telemetry.capacity, Limit: limit}, nil
}

func (s *ProxyPoolObservabilityService) requirePoolProxy(ctx context.Context, poolID int64) (*Proxy, error) {
	if poolID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_PROXY_ID", "invalid proxy id")
	}
	if s == nil || s.proxyRepo == nil {
		return nil, infraerrors.InternalServer("PROXY_REPOSITORY_UNAVAILABLE", "proxy repository unavailable")
	}
	proxy, err := s.proxyRepo.GetByID(ctx, poolID)
	if err != nil {
		return nil, err
	}
	if proxy == nil || !proxy.IsPool() {
		return nil, infraerrors.BadRequest("PROXY_NOT_POOL", "proxy is not a pool proxy")
	}
	ApplyProxyPoolDefaults(proxy)
	return proxy, nil
}

func (s *ProxyPoolObservabilityService) telemetry() *ProxyPoolTelemetry {
	if s != nil && s.resolver != nil && s.resolver.Telemetry() != nil {
		return s.resolver.Telemetry()
	}
	return NewProxyPoolTelemetry(DefaultProxyPoolSwitchLogCapacity)
}

func (s *ProxyPoolObservabilityService) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func normalizeProxyPoolObservabilityPage(page int) int {
	if page <= 0 {
		return 1
	}
	return page
}

func normalizeProxyPoolObservabilityPageSize(pageSize int) int {
	if pageSize <= 0 {
		return DefaultProxyPoolObservabilityPageSize
	}
	if pageSize > MaxProxyPoolObservabilityPageSize {
		return MaxProxyPoolObservabilityPageSize
	}
	return pageSize
}

func normalizeProxyPoolObservabilityStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "available":
		return ProxyPoolObservabilityStatusEnabled
	case "limited":
		return ProxyPoolObservabilityStatusRateLimited
	case "inactive":
		return ProxyPoolObservabilityStatusDisabled
	case ProxyPoolObservabilityStatusEnabled, ProxyPoolObservabilityStatusRateLimited, ProxyPoolObservabilityStatusUnreachable, ProxyPoolObservabilityStatusInUse, ProxyPoolObservabilityStatusDisabled:
		return strings.ToLower(strings.TrimSpace(status))
	default:
		return ProxyPoolObservabilityStatusAll
	}
}

func proxyPoolObservabilityRuntimeStatusMemberIDs(runtime map[int64]ProxyPoolMemberRuntimeState, status string, now time.Time) []int64 {
	ids := make([]int64, 0, len(runtime))
	for memberID, state := range runtime {
		switch status {
		case ProxyPoolObservabilityStatusRateLimited:
			if proxyPoolRuntimeStateRateLimited(state, now) {
				ids = append(ids, memberID)
			}
		case ProxyPoolObservabilityStatusUnreachable:
			if proxyPoolRuntimeStateUnreachable(state, now) {
				ids = append(ids, memberID)
			}
		case ProxyPoolObservabilityStatusInUse:
			if !proxyPoolRuntimeStateRateLimited(state, now) && !proxyPoolRuntimeStateUnreachable(state, now) && state.InUse > 0 {
				ids = append(ids, memberID)
			}
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func proxyPoolObservabilityRuntimePriorityMemberIDs(runtime map[int64]ProxyPoolMemberRuntimeState, now time.Time) []int64 {
	ids := make([]int64, 0, len(runtime))
	for memberID, state := range runtime {
		if proxyPoolRuntimeStateRateLimited(state, now) || proxyPoolRuntimeStateUnreachable(state, now) || state.InUse > 0 {
			ids = append(ids, memberID)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func proxyPoolObservabilityRuntimeNonUnreachablePriorityMemberIDs(runtime map[int64]ProxyPoolMemberRuntimeState, now time.Time) []int64 {
	ids := make([]int64, 0, len(runtime))
	for memberID, state := range runtime {
		if proxyPoolRuntimeStateRateLimited(state, now) {
			ids = append(ids, memberID)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func proxyPoolObservabilityRuntimeSortValues(runtime map[int64]ProxyPoolMemberRuntimeState, sortBy string) ([]int64, []int64) {
	switch sortBy {
	case "in_use", "total_selections", "last_selected_at", "last_failure_at":
	default:
		return nil, nil
	}
	ids := make([]int64, 0, len(runtime))
	for memberID := range runtime {
		ids = append(ids, memberID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	values := make([]int64, 0, len(ids))
	for _, memberID := range ids {
		state := runtime[memberID]
		var value int64
		switch sortBy {
		case "in_use":
			value = int64(state.InUse)
		case "total_selections":
			value = state.TotalSelections
		case "last_selected_at":
			if !state.LastSelectedAt.IsZero() {
				value = state.LastSelectedAt.UnixNano()
			}
		case "last_failure_at":
			if !state.LastFailureAt.IsZero() {
				value = state.LastFailureAt.UnixNano()
			}
		}
		values = append(values, value)
	}
	return ids, values
}


func (s *ProxyPoolObservabilityService) assignmentSnapshot(poolID int64, now time.Time) map[int64]int64 {
	out := make(map[int64]int64)
	if s == nil || s.resolver == nil || s.resolver.selector == nil {
		return out
	}
	for _, assignment := range s.resolver.selector.AssignmentSnapshot(poolID, now) {
		if _, exists := out[assignment.MemberID]; !exists {
			out[assignment.MemberID] = assignment.AccountID
		}
	}
	return out
}

func proxyPoolObservabilityApplyRuntimeEnhancements(item *ProxyPoolObservabilityMember, assignedAccountID int64, recentSwitchCount int64) {
	if item == nil {
		return
	}
	item.AssignedAccountID = assignedAccountID
	item.RecentSwitchCount = recentSwitchCount
	if assignedAccountID != 0 && item.ObservabilityStatus != ProxyPoolObservabilityStatusDisabled && item.ObservabilityStatus != ProxyPoolObservabilityStatusRateLimited && item.ObservabilityStatus != ProxyPoolObservabilityStatusUnreachable {
		item.StatusLabel = "已分配(#" + proxyPoolFormatInt(assignedAccountID) + ")"
	}
}

func proxyPoolObservabilityDisplayAddress(member ProxyPoolMember) string {
	for _, raw := range []string{member.NormalizedURL, member.RawURL} {
		if host := proxyPoolObservabilityHost(raw); host != "" {
			return host
		}
	}
	return ""
}

func proxyPoolObservabilityHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parseRaw := raw
	if !strings.Contains(parseRaw, "://") {
		parseRaw = "proxy://" + parseRaw
	}
	if u, err := url.Parse(parseRaw); err == nil {
		if host := strings.TrimSpace(u.Hostname()); host != "" {
			return strings.Trim(host, "[]")
		}
	}
	host := raw
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[at+1:]
	}
	if splitHost, _, err := net.SplitHostPort(host); err == nil {
		return strings.Trim(splitHost, "[]")
	}
	if idx := strings.LastIndex(host, ":"); idx > 0 && strings.Count(host, ":") == 1 {
		host = host[:idx]
	}
	return strings.Trim(host, "[]")
}

func proxyPoolObservabilityStatusLabel(status string, member ProxyPoolMember, state ProxyPoolMemberRuntimeState, now time.Time, upstream ProxyPoolMemberUpstreamState, hasUpstream bool) string {
	switch status {
	case ProxyPoolObservabilityStatusDisabled:
		return "禁用"
	case ProxyPoolObservabilityStatusRateLimited:
		seconds := 0
		if hasUpstream {
			seconds = upstream.RetryAfterSeconds
			if seconds <= 0 && upstream.DisabledUntil != nil && upstream.DisabledUntil.After(now) {
				seconds = int(upstream.DisabledUntil.Sub(now).Round(time.Second) / time.Second)
			}
		}
		if seconds <= 0 {
			seconds = state.LastRetryAfterSeconds
		}
		if seconds <= 0 && member.DisabledUntil != nil && member.DisabledUntil.After(now) {
			seconds = int(member.DisabledUntil.Sub(now).Round(time.Second) / time.Second)
		}
		if seconds > 0 {
			return "限流(" + proxyPoolFormatInt(int64(seconds)) + "s)"
		}
		return "限流"
	case ProxyPoolObservabilityStatusUnreachable:
		return "不可达"
	case ProxyPoolObservabilityStatusInUse, ProxyPoolObservabilityStatusEnabled:
		return "有效"
	default:
		return "有效"
	}
}

func proxyPoolObservabilityCurrentStateLabel(state ProxyPoolMemberRuntimeState) string {
	if state.InUse > 0 {
		return "使用中(" + proxyPoolFormatInt(int64(state.InUse)) + ")"
	}
	return "空闲"
}

func proxyPoolObservabilityRecentSwitchCounts(logs []ProxyPoolSwitchLogEntry) map[int64]int64 {
	counts := make(map[int64]int64)
	for _, log := range logs {
		seen := make(map[int64]struct{}, 3)
		for _, memberID := range []int64{log.MemberID, log.FromMemberID, log.ToMemberID} {
			if memberID == 0 {
				continue
			}
			if _, ok := seen[memberID]; ok {
				continue
			}
			seen[memberID] = struct{}{}
			counts[memberID]++
		}
	}
	return counts
}

func proxyPoolObservabilityFilterMemberLogs(logs []ProxyPoolSwitchLogEntry, memberID int64, limit int) []ProxyPoolSwitchLogEntry {
	out := make([]ProxyPoolSwitchLogEntry, 0, minInt(limit, len(logs)))
	for _, log := range logs {
		if log.MemberID != memberID && log.FromMemberID != memberID && log.ToMemberID != memberID {
			continue
		}
		out = append(out, log)
		if len(out) >= limit {
			break
		}
	}
	return out
}


func proxyPoolRuntimeStateRateLimited(state ProxyPoolMemberRuntimeState, now time.Time) bool {
	return state.LastEventType == ProxyPoolEventRateLimitSwitch && !state.LastDisabledUntil.IsZero() && state.LastDisabledUntil.After(now)
}

func proxyPoolRuntimeStateUnreachable(state ProxyPoolMemberRuntimeState, now time.Time) bool {
	return (state.LastEventType == ProxyPoolEventStatusSwitch || state.LastEventType == ProxyPoolEventNetworkSwitch || state.LastEventType == ProxyPoolEventProbeFailure) && !state.LastDisabledUntil.IsZero() && state.LastDisabledUntil.After(now)
}
