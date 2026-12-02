package service

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const DefaultProxyPoolSwitchLogCapacity = 1000
const MaxProxyPoolSwitchLogQueryLimit = 500

const (
	DefaultProxyPoolSwitchLogQueryLimit = 100
	maxProxyPoolSwitchLogTargetURL      = 512
	maxProxyPoolSwitchLogHeaderValue    = 256
)

const (
	ProxyPoolEventRateLimitSwitch = "rate_limit_switch"
	ProxyPoolEventStatusSwitch    = "status_switch"
	ProxyPoolEventNetworkSwitch   = "network_switch"
	ProxyPoolEventProbeFailure    = "probe_failure"
	ProxyPoolEventMemberDisabled  = "member_disabled"
)

type ProxyPoolTelemetry struct {
	mu       sync.Mutex
	capacity int
	nextSeq  uint64
	runtime  map[int64]map[int64]ProxyPoolMemberRuntimeState
	logs     []ProxyPoolSwitchLogEntry
	start    int
	count    int
	pending  map[string]uint64
}

type ProxyPoolMemberRuntimeState struct {
	InUse                 int       `json:"in_use"`
	TotalSelections       int64     `json:"total_selections"`
	LastSelectedAt        time.Time `json:"last_selected_at,omitempty"`
	LastFailureAt         time.Time `json:"last_failure_at,omitempty"`
	LastStatusCode        int       `json:"last_status_code,omitempty"`
	LastTargetURL         string    `json:"last_target_url,omitempty"`
	LastTargetHost        string    `json:"last_target_host,omitempty"`
	LastEventType         string    `json:"last_event_type,omitempty"`
	LastError             string    `json:"last_error,omitempty"`
	LastRetryAfterRaw     string    `json:"last_retry_after_raw,omitempty"`
	LastRetryAfterSeconds int       `json:"last_retry_after_seconds,omitempty"`
	LastDisabledUntil     time.Time `json:"last_disabled_until,omitempty"`
}

type ProxyPoolSwitchLogEntry struct {
	Seq               uint64            `json:"seq"`
	CreatedAt         time.Time         `json:"created_at"`
	PoolID            int64             `json:"pool_id"`
	AccountID         int64             `json:"account_id,omitempty"`
	EventType         string            `json:"event_type,omitempty"`
	MemberID          int64             `json:"member_id,omitempty"`
	TargetURL         string            `json:"target_url,omitempty"`
	TargetHost        string            `json:"target_host,omitempty"`
	FromMemberID      int64             `json:"from_member_id,omitempty"`
	ToMemberID        int64             `json:"to_member_id,omitempty"`
	StatusCode        int               `json:"status_code,omitempty"`
	Reason            string            `json:"reason,omitempty"`
	Error             string            `json:"error,omitempty"`
	LatencyMs         int               `json:"latency_ms,omitempty"`
	RetryAfterRaw     string            `json:"retry_after_raw,omitempty"`
	RetryAfterSeconds int               `json:"retry_after_seconds,omitempty"`
	DisabledUntil     time.Time         `json:"disabled_until,omitempty"`
	ResponseHeaders   map[string]string `json:"response_headers,omitempty"`
}

func NewProxyPoolTelemetry(capacity int) *ProxyPoolTelemetry {
	if capacity <= 0 {
		capacity = DefaultProxyPoolSwitchLogCapacity
	}
	return &ProxyPoolTelemetry{
		capacity: capacity,
		runtime:  make(map[int64]map[int64]ProxyPoolMemberRuntimeState),
		logs:     make([]ProxyPoolSwitchLogEntry, capacity),
		pending:  make(map[string]uint64),
	}
}

func (t *ProxyPoolTelemetry) BeginUse(poolID, memberID int64, now time.Time) {
	if t == nil || poolID == 0 || memberID == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.memberRuntimeLocked(poolID, memberID)
	state.InUse++
	t.setMemberRuntimeLocked(poolID, memberID, state)
}

func (t *ProxyPoolTelemetry) EndUse(poolID, memberID int64) {
	if t == nil || poolID == 0 || memberID == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.memberRuntimeLocked(poolID, memberID)
	if state.InUse > 0 {
		state.InUse--
	}
	t.setMemberRuntimeLocked(poolID, memberID, state)
}

func (t *ProxyPoolTelemetry) RecordSelection(poolID, memberID int64, targetURL, targetHost string, now time.Time) {
	if t == nil || poolID == 0 || memberID == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.memberRuntimeLocked(poolID, memberID)
	if !state.LastSelectedAt.IsZero() && now.Sub(state.LastSelectedAt) >= DefaultProxyPoolSelectionTTL {
		state.TotalSelections = 0
	}
	state.TotalSelections++
	if state.LastSelectedAt.IsZero() || now.After(state.LastSelectedAt) {
		state.LastSelectedAt = now
		state.LastTargetURL = safeProxyPoolTargetURL(targetURL)
		state.LastTargetHost = strings.TrimSpace(targetHost)
	}
	t.setMemberRuntimeLocked(poolID, memberID, state)
}

func (t *ProxyPoolTelemetry) MarkPendingSwitch(poolID, accountID int64, targetHost string, seq uint64) {
	if t == nil || poolID == 0 || accountID == 0 || targetHost == "" || seq == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pending == nil {
		t.pending = make(map[string]uint64)
	}
	t.pending[proxyPoolPendingSwitchKey(poolID, accountID, targetHost)] = seq
}

func (t *ProxyPoolTelemetry) CompletePendingSwitch(poolID, accountID int64, targetHost string, toMemberID int64) (ProxyPoolSwitchLogEntry, bool) {
	if t == nil || poolID == 0 || accountID == 0 || targetHost == "" || toMemberID == 0 {
		return ProxyPoolSwitchLogEntry{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	seq, ok := t.pending[proxyPoolPendingSwitchKey(poolID, accountID, targetHost)]
	if !ok || seq == 0 {
		return ProxyPoolSwitchLogEntry{}, false
	}
	for i := 0; i < t.count; i++ {
		idx := (t.start + i) % t.capacity
		if t.logs[idx].Seq == seq {
			t.logs[idx].ToMemberID = toMemberID
			entry := t.logs[idx]
			delete(t.pending, proxyPoolPendingSwitchKey(poolID, accountID, targetHost))
			return entry, true
		}
	}
	delete(t.pending, proxyPoolPendingSwitchKey(poolID, accountID, targetHost))
	return ProxyPoolSwitchLogEntry{}, false
}

func (t *ProxyPoolTelemetry) RecordSwitch(entry ProxyPoolSwitchLogEntry) ProxyPoolSwitchLogEntry {
	return t.RecordEvent(entry)
}

func (t *ProxyPoolTelemetry) RecordEvent(entry ProxyPoolSwitchLogEntry) ProxyPoolSwitchLogEntry {
	if t == nil {
		return sanitizeProxyPoolSwitchLogEntry(entry)
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	entry = sanitizeProxyPoolSwitchLogEntry(entry)
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now()
	}
	t.nextSeq++
	entry.Seq = t.nextSeq
	t.recordMemberRuntimeLocked(entry)

	if t.capacity > 0 {
		if t.count < t.capacity {
			idx := (t.start + t.count) % t.capacity
			t.logs[idx] = entry
			t.count++
		} else {
			t.logs[t.start] = entry
			t.start = (t.start + 1) % t.capacity
		}
	}
	return entry
}

func (t *ProxyPoolTelemetry) RecordRuntimeEvent(entry ProxyPoolSwitchLogEntry) ProxyPoolSwitchLogEntry {
	entry = sanitizeProxyPoolSwitchLogEntry(entry)
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now()
	}
	if t == nil {
		return entry
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.recordMemberRuntimeLocked(entry)
	return entry
}

func (t *ProxyPoolTelemetry) ClearMemberFailure(poolID, memberID int64) {
	if t == nil || poolID == 0 || memberID == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.memberRuntimeLocked(poolID, memberID)
	state.LastFailureAt = time.Time{}
	state.LastStatusCode = 0
	state.LastEventType = ""
	state.LastError = ""
	state.LastRetryAfterRaw = ""
	state.LastRetryAfterSeconds = 0
	state.LastDisabledUntil = time.Time{}
	t.setMemberRuntimeLocked(poolID, memberID, state)
}

func (t *ProxyPoolTelemetry) RemoveMember(poolID, memberID int64) {
	if t == nil || poolID == 0 || memberID == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	members := t.runtime[poolID]
	if members == nil {
		return
	}
	delete(members, memberID)
	if len(members) == 0 {
		delete(t.runtime, poolID)
	}
}

func (t *ProxyPoolTelemetry) MemberRuntime(poolID, memberID int64) ProxyPoolMemberRuntimeState {
	if t == nil || poolID == 0 || memberID == 0 {
		return ProxyPoolMemberRuntimeState{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.memberRuntimeLocked(poolID, memberID)
}

func (t *ProxyPoolTelemetry) RuntimeSnapshot() map[int64]map[int64]ProxyPoolMemberRuntimeState {
	out := make(map[int64]map[int64]ProxyPoolMemberRuntimeState)
	if t == nil {
		return out
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for poolID, members := range t.runtime {
		memberOut := make(map[int64]ProxyPoolMemberRuntimeState, len(members))
		for memberID, state := range members {
			memberOut[memberID] = state
		}
		out[poolID] = memberOut
	}
	return out
}

func (t *ProxyPoolTelemetry) Logs(poolID int64, limit int) []ProxyPoolSwitchLogEntry {
	if t == nil {
		return nil
	}
	if limit <= 0 {
		limit = DefaultProxyPoolSwitchLogQueryLimit
	}
	if limit > MaxProxyPoolSwitchLogQueryLimit {
		limit = MaxProxyPoolSwitchLogQueryLimit
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]ProxyPoolSwitchLogEntry, 0, minInt(limit, t.count))
	for i := 0; i < t.count && len(out) < limit; i++ {
		idx := (t.start + t.count - 1 - i + t.capacity) % t.capacity
		entry := cloneProxyPoolSwitchLogEntry(t.logs[idx])
		if poolID != 0 && entry.PoolID != poolID {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func filterProxyPoolRetryHeaders(header http.Header) map[string]string {
	if len(header) == 0 {
		return nil
	}
	allowed := []string{
		"Retry-After",
		"RateLimit-Reset",
		"RateLimit-Remaining",
		"RateLimit-Limit",
		"X-RateLimit-Reset",
		"X-RateLimit-Remaining",
		"X-RateLimit-Limit",
	}
	out := make(map[string]string)
	for _, key := range allowed {
		value := strings.TrimSpace(header.Get(key))
		if value == "" {
			for headerKey, values := range header {
				if !strings.EqualFold(headerKey, key) || len(values) == 0 {
					continue
				}
				value = strings.TrimSpace(values[0])
				break
			}
		}
		if value == "" {
			continue
		}
		out[key] = truncateString(value, maxProxyPoolSwitchLogHeaderValue)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (t *ProxyPoolTelemetry) recordMemberRuntimeLocked(entry ProxyPoolSwitchLogEntry) {
	if entry.PoolID == 0 {
		return
	}
	memberID := entry.MemberID
	if memberID == 0 {
		memberID = entry.FromMemberID
	}
	if memberID == 0 {
		return
	}
	state := t.memberRuntimeLocked(entry.PoolID, memberID)
	state.LastFailureAt = entry.CreatedAt
	state.LastStatusCode = entry.StatusCode
	state.LastTargetURL = entry.TargetURL
	state.LastTargetHost = entry.TargetHost
	state.LastEventType = entry.EventType
	state.LastError = entry.Error
	state.LastRetryAfterRaw = entry.RetryAfterRaw
	state.LastRetryAfterSeconds = entry.RetryAfterSeconds
	state.LastDisabledUntil = entry.DisabledUntil
	t.setMemberRuntimeLocked(entry.PoolID, memberID, state)
}

func (t *ProxyPoolTelemetry) memberRuntimeLocked(poolID, memberID int64) ProxyPoolMemberRuntimeState {
	if t.runtime == nil {
		t.runtime = make(map[int64]map[int64]ProxyPoolMemberRuntimeState)
	}
	members := t.runtime[poolID]
	if members == nil {
		return ProxyPoolMemberRuntimeState{}
	}
	return members[memberID]
}

func (t *ProxyPoolTelemetry) setMemberRuntimeLocked(poolID, memberID int64, state ProxyPoolMemberRuntimeState) {
	if t.runtime == nil {
		t.runtime = make(map[int64]map[int64]ProxyPoolMemberRuntimeState)
	}
	members := t.runtime[poolID]
	if members == nil {
		members = make(map[int64]ProxyPoolMemberRuntimeState)
		t.runtime[poolID] = members
	}
	members[memberID] = state
}

func safeProxyPoolTargetURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	return truncateString((&url.URL{Scheme: strings.ToLower(parsed.Scheme), Host: parsed.Host}).String(), maxProxyPoolSwitchLogTargetURL)
}

func sanitizeProxyPoolSwitchLogEntry(entry ProxyPoolSwitchLogEntry) ProxyPoolSwitchLogEntry {
	entry.TargetURL = safeProxyPoolTargetURL(entry.TargetURL)
	entry.TargetHost = truncateString(strings.TrimSpace(entry.TargetHost), maxProxyPoolSwitchLogHeaderValue)
	entry.EventType = truncateString(strings.TrimSpace(entry.EventType), maxProxyPoolSwitchLogHeaderValue)
	entry.Error = truncateString(strings.TrimSpace(entry.Error), maxProxyPoolSwitchLogTargetURL)
	entry.RetryAfterRaw = truncateString(entry.RetryAfterRaw, maxProxyPoolSwitchLogHeaderValue)
	entry.ResponseHeaders = sanitizeProxyPoolSwitchLogHeaders(entry.ResponseHeaders)
	return entry
}

func sanitizeProxyPoolSwitchLogHeaders(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	allowed := map[string]string{
		strings.ToLower("Retry-After"):           "Retry-After",
		strings.ToLower("RateLimit-Reset"):       "RateLimit-Reset",
		strings.ToLower("RateLimit-Remaining"):   "RateLimit-Remaining",
		strings.ToLower("RateLimit-Limit"):       "RateLimit-Limit",
		strings.ToLower("X-RateLimit-Reset"):     "X-RateLimit-Reset",
		strings.ToLower("X-RateLimit-Remaining"): "X-RateLimit-Remaining",
		strings.ToLower("X-RateLimit-Limit"):     "X-RateLimit-Limit",
	}
	out := make(map[string]string)
	for key, value := range headers {
		canonical, ok := allowed[strings.ToLower(strings.TrimSpace(key))]
		if !ok {
			continue
		}
		out[canonical] = truncateString(strings.TrimSpace(value), maxProxyPoolSwitchLogHeaderValue)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func proxyPoolPendingSwitchKey(poolID, accountID int64, targetHost string) string {
	return fmt.Sprintf("%d:%d:%s", poolID, accountID, strings.ToLower(strings.TrimSpace(targetHost)))
}

func cloneProxyPoolSwitchLogEntry(entry ProxyPoolSwitchLogEntry) ProxyPoolSwitchLogEntry {
	if len(entry.ResponseHeaders) == 0 {
		return entry
	}
	cloned := make(map[string]string, len(entry.ResponseHeaders))
	for key, value := range entry.ResponseHeaders {
		cloned[key] = value
	}
	entry.ResponseHeaders = cloned
	return entry
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
