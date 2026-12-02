package service

import (
	"context"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

// QuotaPredictionCache is an advisory, last-writer-wins JSON cache.
type QuotaPredictionCache interface {
	Get(ctx context.Context, accountID int64, scope string) (*QuotaPredictionDocument, error)
	Set(ctx context.Context, accountID int64, scope string, document *QuotaPredictionDocument) error
}

type accountUsageIntervalReader interface {
	GetAccountUsagePredictionInterval(context.Context, int64, time.Time, time.Time) (*usagestats.AccountStats, error)
}

type QuotaPredictionObservation struct {
	Time    time.Time `json:"time"`
	Percent float64   `json:"percent"`
}

type QuotaPredictionSnapshot struct {
	WindowMinutes int       `json:"window_minutes"`
	Kind          string    `json:"kind"`
	SampleStart   time.Time `json:"sample_start"`
	SampleEnd     time.Time `json:"sample_end"`
	UsedPercent   float64   `json:"used_percent"`
	WindowStats
}

const quotaPredictionHistoryLimit = 10

// QuotaPredictionKey identifies one independent quota resource, not its log ledger.
type QuotaPredictionKey struct {
	AccountID int64
	Scope     string
}

// QuotaPredictionTarget separates cache identity from the actual usage ledger.
// PolicyForWindow is also used when reading a previously persisted window.
type QuotaPredictionTarget struct {
	Key             QuotaPredictionKey
	LedgerAccountID int64
	LedgerStartedAt time.Time
	PolicyForWindow func(int) QuotaPredictionPolicy
	// IntervalReader overrides the account ledger for a resource-specific interval.
	// Leaving it nil preserves the default account statistics for existing platforms.
	IntervalReader func(context.Context, int64, time.Time, time.Time) (*usagestats.AccountStats, error)
}

// QuotaPredictionSample must describe one real, paired provider observation.
type QuotaPredictionSample struct {
	WindowMinutes int
	Percent       float64
	ResetAt       time.Time
	SampledAt     time.Time
	TrustedStart  bool
	// ResetTolerance expresses precision lost by a relative reset timestamp.
	ResetTolerance time.Duration
}

type QuotaPredictionConfirmation struct {
	ImmediatePercentAbove float64
	MinimumSamples        int
	MinimumSpan           time.Duration
	RequireCountdown      bool
}

type QuotaPredictionDrop struct {
	MinimumDrop  float64
	BelowPercent float64
	// A changed absolute boundary can be more precise than a witnessed drop.
	RequireMatchingReset bool
}

// QuotaPredictionPolicy contains behavioral rules only; no platform identity.
// Confirmation and ResetDrop are deliberately independent.
type QuotaPredictionPolicy struct {
	// UnlimitedSampleAge skips only the age limit, not observation validity checks.
	UnlimitedSampleAge        bool
	MaxSampleAge              time.Duration
	ResetTolerance            time.Duration
	EstablishedResetTolerance time.Duration
	// Precision allowed when adopting a provider boundary after a witnessed reset.
	BoundaryTolerance time.Duration
	// Prefer a completed reset marker when a later provider boundary confirms it.
	UseResetCompletionTime bool
	Confirmation           *QuotaPredictionConfirmation
	ResetDrop              *QuotaPredictionDrop
}

func (t QuotaPredictionTarget) policy(minutes int) QuotaPredictionPolicy {
	if t.PolicyForWindow != nil {
		return t.PolicyForWindow(minutes)
	}
	return QuotaPredictionPolicy{MaxSampleAge: 5 * time.Minute}
}

func (t QuotaPredictionTarget) valid() bool {
	return t.Key.AccountID > 0 && t.Key.Scope != "" && t.LedgerAccountID > 0
}

func quotaWindowDuration(minutes int) (time.Duration, bool) {
	if minutes <= 0 || uint64(minutes) > uint64(math.MaxInt64/int64(time.Minute)) {
		return 0, false
	}
	return time.Duration(minutes) * time.Minute, true
}

// QuotaPredictionCandidate keeps a fixed reset anchor across fresh samples.
// It is advisory state: losing it simply starts sampling again.
type QuotaPredictionCandidate struct {
	ResetAt time.Time                  `json:"reset_at"`
	First   QuotaPredictionObservation `json:"first"`
	LastAt  time.Time                  `json:"last_at"`
	Samples int                        `json:"samples"`
}

type QuotaPredictionCycle struct {
	PendingStart   bool                       `json:"pending_start,omitempty"`
	ResetConfirmed bool                       `json:"reset_confirmed,omitempty"`
	Start          time.Time                  `json:"start"`
	MaxUsedPercent float64                    `json:"max_used_percent"`
	ActualStats    *QuotaPredictionSnapshot   `json:"actual_stats"`
	StatsUpdatedAt time.Time                  `json:"stats_updated_at"`
	ManualResetAt  time.Time                  `json:"manual_reset_at,omitempty"`
	CycleID        string                     `json:"cycle_id"`
	WindowMinutes  int                        `json:"window_minutes"`
	ResetAt        time.Time                  `json:"reset_at"`
	Baseline       QuotaPredictionObservation `json:"baseline"`
	Latest         QuotaPredictionObservation `json:"latest"`
	Complete       bool                       `json:"complete"`
	Snapshot       *QuotaPredictionSnapshot   `json:"snapshot"`

	// A witnessed manual reset starts a cycle before the provider moves its
	// window boundary. Its first confirmed boundary update belongs to this cycle.
	ManualBoundaryPending bool `json:"manual_boundary_pending,omitempty"`
}

type QuotaPredictionReset struct {
	CycleStart       time.Time                `json:"cycle_start"`
	LastObservedAt   time.Time                `json:"last_observed_at,omitempty"`
	ResetAt          time.Time                `json:"reset_at"`
	EndedAt          time.Time                `json:"ended_at"`
	EndReason        string                   `json:"end_reason"`
	MaxUsedPercent   float64                  `json:"max_used_percent"`
	ActualStats      *QuotaPredictionSnapshot `json:"actual_stats"`
	StatsUpdatedAt   time.Time                `json:"stats_updated_at"`
	ManualResetAt    time.Time                `json:"manual_reset_at,omitempty"`
	StatsUnavailable bool                     `json:"stats_unavailable"`
	StatsStale       bool                     `json:"stats_stale"`
	CycleID          string                   `json:"cycle_id"`
	ResetTime        time.Time                `json:"reset_time"`
	StartKnown       bool                     `json:"start_known,omitempty"`
	WindowMinutes    int                      `json:"window_minutes"`
	UsedPercent      float64                  `json:"used_percent"`
	Snapshot         *QuotaPredictionSnapshot `json:"snapshot"`
}

type QuotaPredictionDocument struct {
	Candidate    *QuotaPredictionCandidate `json:"candidate,omitempty"`
	LastSampleAt time.Time                 `json:"last_sample_at,omitempty"`
	Current      *QuotaPredictionCycle     `json:"current"`
	RecentResets []QuotaPredictionReset    `json:"recent_resets"`
}

type QuotaPredictionService struct {
	cache  QuotaPredictionCache
	reader accountUsageIntervalReader
	// Serialize each account/scope's document updates with bounded lock storage.
	// Acquire the document shard before resetMu; load/save only acquire resetMu.
	documentMu    [128]sync.Mutex
	resetMu       sync.Mutex
	pendingResets map[QuotaPredictionKey]QuotaPredictionResetPreparation
}

func NewQuotaPredictionService(cache QuotaPredictionCache, repo UsageLogRepository) *QuotaPredictionService {
	reader, _ := repo.(accountUsageIntervalReader)
	return &QuotaPredictionService{cache: cache, reader: reader}
}

func (s *QuotaPredictionService) documentLock(accountID int64, scope string) *sync.Mutex {
	h := fnv.New64a()
	var id [8]byte
	for i := range id {
		id[i] = byte(uint64(accountID) >> (8 * i))
	}
	_, _ = h.Write(id[:])
	_, _ = h.Write([]byte(scope))
	return &s.documentMu[h.Sum64()%uint64(len(s.documentMu))]
}

func (s *QuotaPredictionService) load(ctx context.Context, id int64, scope string) (*QuotaPredictionDocument, bool) {
	if s == nil || s.cache == nil {
		return &QuotaPredictionDocument{}, false
	}
	doc, err := s.cache.Get(ctx, id, scope)
	if err != nil {
		slog.Debug("quota_prediction_read_failed", "account_id", id, "error", err)
		return &QuotaPredictionDocument{}, false
	}
	if doc == nil {
		doc = &QuotaPredictionDocument{}
	}
	s.resetMu.Lock()
	if p, exists := s.pendingResets[QuotaPredictionKey{AccountID: id, Scope: scope}]; exists {
		mergeQuotaResetPreparation(doc, &p, p.ManualResetAt)
	}
	s.resetMu.Unlock()
	return doc, true
}

func (s *QuotaPredictionService) save(ctx context.Context, id int64, scope string, doc *QuotaPredictionDocument) {
	if s.cache != nil {
		if err := s.cache.Set(ctx, id, scope, doc); err != nil {
			slog.Debug("quota_prediction_write_failed", "account_id", id, "error", err)
		} else {
			s.resetMu.Lock()
			key := QuotaPredictionKey{AccountID: id, Scope: scope}
			if p, ok := s.pendingResets[key]; ok {
				persisted := doc.Current != nil && doc.Current.CycleID == p.CycleID && doc.Current.ManualResetAt.Equal(p.ManualResetAt)
				for _, r := range doc.RecentResets {
					if r.CycleID == p.CycleID && r.ManualResetAt.Equal(p.ManualResetAt) {
						persisted = true
					}
				}
				if persisted {
					delete(s.pendingResets, key)
				}
			}
			s.resetMu.Unlock()
		}
	}
}

func quotaResetMatches(previous, next time.Time, tolerance time.Duration) bool {
	return previous.Equal(next) || (tolerance > 0 && next.Sub(previous) >= -tolerance && next.Sub(previous) <= tolerance)
}

func discardUnconfirmedLegacyCycle(doc *QuotaPredictionDocument, target QuotaPredictionTarget) bool {
	c := doc.Current
	if c != nil && target.policy(c.WindowMinutes).Confirmation != nil && !c.ResetConfirmed && !c.PendingStart && c.ManualResetAt.IsZero() {
		// Old cache entries contain no stability evidence. Recollect rather than
		// deriving predictions or history from an unverified reset timestamp.
		doc.Current = nil
		doc.Candidate = nil
		return true
	}
	return false
}

func sampleQuotaCandidate(doc *QuotaPredictionDocument, resetAt, sampledAt time.Time, percent float64, tolerance time.Duration, rule *QuotaPredictionConfirmation) bool {
	if rule == nil {
		return true
	}
	candidate := doc.Candidate
	if candidate == nil || !quotaResetMatches(candidate.ResetAt, resetAt, tolerance) {
		doc.Candidate = &QuotaPredictionCandidate{ResetAt: resetAt, First: QuotaPredictionObservation{Time: sampledAt, Percent: percent}, LastAt: sampledAt, Samples: 1}
		return percent > rule.ImmediatePercentAbove
	}
	if !sampledAt.After(candidate.LastAt) {
		return false
	}
	candidate.LastAt = sampledAt
	candidate.Samples++
	return percent > rule.ImmediatePercentAbove || (candidate.Samples >= rule.MinimumSamples && sampledAt.Sub(candidate.First.Time) >= rule.MinimumSpan && (!rule.RequireCountdown || resetAt.Sub(sampledAt) < candidate.ResetAt.Sub(candidate.First.Time)))
}

func validQuotaPercent(p float64) bool {
	return !math.IsNaN(p) && !math.IsInf(p, 0) && p >= 0
}

func validQuotaSnapshot(s *QuotaPredictionSnapshot) bool {
	if s == nil {
		return false
	}
	if _, valid := quotaWindowDuration(s.WindowMinutes); !valid || !s.SampleStart.Before(s.SampleEnd) || !validQuotaPercent(s.UsedPercent) {
		return false
	}
	stats := usagestats.AccountStats{Requests: s.Requests, Tokens: s.Tokens, Cost: s.Cost, StandardCost: s.StandardCost, UserCost: s.UserCost}
	if s.Kind == "actual" {
		return validQuotaActualStats(stats)
	}
	return s.Kind == "estimate" && s.UsedPercent > 0 && validUsagePredictionStats(stats)
}

func validQuotaActualStats(stats usagestats.AccountStats) bool {
	if stats.Requests < 0 {
		return false
	}
	// Reuse finite, nonnegative token/cost validation without prediction's
	// positive-request requirement: empty actual intervals are valid.
	stats.Requests = 1
	return validUsagePredictionStats(stats)
}

func quotaPredictionView(doc *QuotaPredictionDocument, now time.Time) *UsagePrediction {
	out := &UsagePrediction{RecentResets: []QuotaPredictionReset{}}
	if c := doc.Current; c != nil {
		out.CurrentStart, out.CurrentEnd = quotaCycleStart(c), c.ResetAt
		out.currentResetPending = !c.ManualResetAt.IsZero()
		if !c.PendingStart && c.ManualResetAt.IsZero() && now.Before(c.ResetAt) && validQuotaSnapshot(c.Snapshot) {
			out.Current = c.Snapshot
		}
	}
	for i, r := range doc.RecentResets {
		if i == quotaPredictionHistoryLimit {
			break
		}
		r.StatsUnavailable = !validQuotaSnapshot(r.Snapshot) || r.Snapshot.Kind != "actual"
		if r.StatsUnavailable {
			r.Snapshot = nil
		}
		r.StatsStale = r.StatsUnavailable || r.StatsUpdatedAt.IsZero() || now.Sub(r.StatsUpdatedAt) >= 30*time.Second
		out.RecentResets = append(out.RecentResets, r)
	}
	return out
}

func quotaPredictionCycleHasUsage(c *QuotaPredictionCycle) bool {
	if c.MaxUsedPercent > 0 || c.Baseline.Percent > 0 || c.Latest.Percent > 0 {
		return true
	}
	for _, snapshot := range []*QuotaPredictionSnapshot{c.Snapshot, c.ActualStats} {
		if snapshot != nil && (snapshot.UsedPercent > 0 || snapshot.Requests > 0 || snapshot.Tokens > 0 || snapshot.Cost > 0 || snapshot.StandardCost > 0 || snapshot.UserCost > 0) {
			return true
		}
	}
	return false
}

func archiveQuotaPrediction(doc *QuotaPredictionDocument, resetTime time.Time, startKnown bool) {
	c := doc.Current
	if c == nil {
		return
	}
	// Idle reset timestamps can drift without ending a used cycle. Retire the
	// current boundary without adding history, but preserve explicit resets
	// and any earlier usage even when the latest percentage has returned to zero.
	if c.ManualResetAt.IsZero() && (c.PendingStart || !quotaPredictionCycleHasUsage(c)) {
		doc.Current = nil
		return
	}
	for _, r := range doc.RecentResets {
		if r.CycleID == c.CycleID {
			doc.Current = nil
			return
		}
	}
	used := c.Latest.Percent
	if c.Snapshot != nil {
		used = c.Snapshot.UsedPercent
	}
	reason := "natural"
	if resetTime.Before(c.ResetAt) {
		reason = "external"
		if !c.ManualResetAt.IsZero() {
			reason = "manual"
		}
	}
	doc.RecentResets = append(doc.RecentResets, QuotaPredictionReset{CycleID: c.CycleID, CycleStart: quotaCycleStart(c), LastObservedAt: c.Latest.Time, ResetAt: c.ResetAt, EndedAt: resetTime, EndReason: reason, MaxUsedPercent: math.Max(c.MaxUsedPercent, used), ManualResetAt: c.ManualResetAt, ResetTime: resetTime, StartKnown: startKnown, WindowMinutes: c.WindowMinutes, UsedPercent: used})
	sort.SliceStable(doc.RecentResets, func(i, j int) bool { return doc.RecentResets[i].ResetTime.After(doc.RecentResets[j].ResetTime) })
	if len(doc.RecentResets) > quotaPredictionHistoryLimit {
		doc.RecentResets = doc.RecentResets[:quotaPredictionHistoryLimit]
	}
	doc.Current = nil
}

func quotaCycleStart(c *QuotaPredictionCycle) time.Time {
	if !c.Start.IsZero() {
		return c.Start
	}
	if duration, valid := quotaWindowDuration(c.WindowMinutes); valid && !c.ResetAt.IsZero() {
		return c.ResetAt.Add(-duration)
	}
	return time.Time{}
}

func (s *QuotaPredictionService) readInterval(ctx context.Context, target QuotaPredictionTarget, start, end time.Time) (*usagestats.AccountStats, error) {
	if target.IntervalReader != nil {
		return target.IntervalReader(ctx, target.LedgerAccountID, start, end)
	}
	if s.reader == nil {
		return nil, nil
	}
	return s.reader.GetAccountUsagePredictionInterval(ctx, target.LedgerAccountID, start, end)
}

func (s *QuotaPredictionService) actual(ctx context.Context, target QuotaPredictionTarget, start, end time.Time, minutes int, used float64) *QuotaPredictionSnapshot {
	_, valid := quotaWindowDuration(minutes)
	if !valid || start.IsZero() || !start.Before(end) {
		return nil
	}
	stats, err := s.readInterval(ctx, target, start, end)
	if err != nil || stats == nil || !validQuotaActualStats(*stats) {
		return nil
	}
	return &QuotaPredictionSnapshot{WindowMinutes: minutes, Kind: "actual", SampleStart: start, SampleEnd: end, UsedPercent: used, WindowStats: *windowStatsFromAccountStats(stats)}
}

func (s *QuotaPredictionService) refreshHistory(ctx context.Context, target QuotaPredictionTarget, doc *QuotaPredictionDocument, now time.Time, force bool) bool {
	changed := false
	if len(doc.RecentResets) > quotaPredictionHistoryLimit {
		doc.RecentResets = doc.RecentResets[:quotaPredictionHistoryLimit]
		changed = true
	}
	for i := range doc.RecentResets {
		r := &doc.RecentResets[i]
		if r.EndedAt.IsZero() {
			r.EndedAt = r.ResetTime
			changed = true
		}
		if duration, valid := quotaWindowDuration(r.WindowMinutes); valid && r.CycleStart.IsZero() && !r.ResetAt.IsZero() {
			r.CycleStart = r.ResetAt.Add(-duration)
			changed = true
		}
		valid := validQuotaSnapshot(r.Snapshot) && r.Snapshot.Kind == "actual" && r.Snapshot.SampleStart.Equal(r.CycleStart) && r.Snapshot.SampleEnd.Equal(r.EndedAt)
		if !valid {
			r.Snapshot = nil
			r.ActualStats = nil
		}
		if force || !valid || r.StatsUpdatedAt.IsZero() || now.Sub(r.StatsUpdatedAt) >= 30*time.Second {
			snapshot := s.actual(ctx, target, r.CycleStart, r.EndedAt, r.WindowMinutes, r.MaxUsedPercent)
			if snapshot != nil {
				r.Snapshot = snapshot
				r.ActualStats = snapshot
				r.StatsUpdatedAt = now
			} else if target.IntervalReader != nil {
				// A resource-specific reader may reject incomplete attribution. Do
				// not keep an earlier partial aggregate as authoritative actuals.
				r.Snapshot, r.ActualStats = nil, nil
				r.StatsUpdatedAt = time.Time{}
			}
			changed = true
		}
	}
	return changed
}

// ReadTarget refreshes bounded actual history without manufacturing observations.
func (s *QuotaPredictionService) ReadTarget(ctx context.Context, target QuotaPredictionTarget, now time.Time, force bool) *UsagePrediction {
	if s == nil || !target.valid() {
		return quotaPredictionView(&QuotaPredictionDocument{}, now)
	}
	id, scope := target.Key.AccountID, target.Key.Scope
	mu := s.documentLock(id, scope)
	mu.Lock()
	defer mu.Unlock()
	doc, ok := s.load(ctx, id, scope)
	changed := discardUnconfirmedLegacyCycle(doc, target)
	if c := doc.Current; c != nil && !now.Before(c.ResetAt) {
		archiveQuotaPrediction(doc, c.ResetAt, true)
		changed = true
	}
	if s.refreshHistory(ctx, target, doc, now, force) {
		changed = true
	}
	if changed && ok {
		s.save(ctx, id, scope, doc)
	}
	return quotaPredictionView(doc, now)
}

// ObserveTarget consumes only a normalized, real window-specific observation.
// Missing or stale samples read existing state and never create a cycle.
func (s *QuotaPredictionService) ObserveTarget(ctx context.Context, target QuotaPredictionTarget, sample *QuotaPredictionSample, now time.Time, forceRefresh ...bool) *UsagePrediction {
	if s == nil || !target.valid() {
		return quotaPredictionView(&QuotaPredictionDocument{}, now)
	}
	id, scope := target.Key.AccountID, target.Key.Scope
	mu := s.documentLock(id, scope)
	mu.Lock()
	defer mu.Unlock()
	doc, writable := s.load(ctx, id, scope)
	dirty := discardUnconfirmedLegacyCycle(doc, target)
	finish := func() *UsagePrediction {
		if s.refreshHistory(ctx, target, doc, now, len(forceRefresh) > 0 && forceRefresh[0]) {
			dirty = true
		}
		if writable && dirty {
			s.save(ctx, id, scope, doc)
		}
		return quotaPredictionView(doc, now)
	}
	var duration time.Duration
	var valid bool
	var policy QuotaPredictionPolicy
	if sample != nil {
		duration, valid = quotaWindowDuration(sample.WindowMinutes)
		policy = target.policy(sample.WindowMinutes)
	}
	if sample == nil || !valid || sample.SampledAt.IsZero() || sample.SampledAt.After(now) || (!policy.UnlimitedSampleAge && (policy.MaxSampleAge <= 0 || now.Sub(sample.SampledAt) > policy.MaxSampleAge)) || !sample.SampledAt.Before(sample.ResetAt) || sample.ResetAt.Add(-duration).After(sample.SampledAt) || !validQuotaPercent(sample.Percent) {
		if c := doc.Current; c != nil && !now.Before(c.ResetAt) {
			archiveQuotaPrediction(doc, c.ResetAt, true)
			dirty = true
		}
		return finish()
	}
	resetAt, percent, sampledAt := sample.ResetAt, sample.Percent, sample.SampledAt
	minutes := sample.WindowMinutes
	newStart := resetAt.Add(-duration)
	confirmReset := policy.Confirmation != nil
	tolerance := policy.ResetTolerance
	if sample.ResetTolerance > tolerance {
		tolerance = sample.ResetTolerance
	}
	if c := doc.Current; c != nil && c.WindowMinutes == minutes && !c.PendingStart && c.ManualResetAt.IsZero() && !c.ManualBoundaryPending && policy.EstablishedResetTolerance > tolerance {
		tolerance = policy.EstablishedResetTolerance
	}
	boundaryTolerance := tolerance
	if policy.BoundaryTolerance > boundaryTolerance {
		boundaryTolerance = policy.BoundaryTolerance
	}
	confirmedInitial := false
	if confirmReset {
		if doc.Current == nil && len(doc.RecentResets) > 0 {
			r := doc.RecentResets[0]
			if quotaResetMatches(r.ResetAt, resetAt, tolerance) || (!sampledAt.After(r.ResetTime) && (r.EndReason != "natural" || r.LastObservedAt.IsZero() || !sampledAt.After(r.LastObservedAt))) {
				return finish()
			}
		}
	}
	if !sampledAt.After(doc.LastSampleAt) {
		return finish()
	}
	if c := doc.Current; c != nil {
		if !sampledAt.After(c.Latest.Time) || (!c.ManualResetAt.IsZero() && sampledAt.Before(c.ManualResetAt)) {
			return finish()
		}
	}
	doc.LastSampleAt = sampledAt
	dirty = true
	c := doc.Current
	drop := policy.ResetDrop != nil && c != nil && !c.PendingStart && c.WindowMinutes == minutes && c.Latest.Percent-percent >= policy.ResetDrop.MinimumDrop && percent < policy.ResetDrop.BelowPercent && (!policy.ResetDrop.RequireMatchingReset || quotaResetMatches(c.ResetAt, resetAt, tolerance))
	// Success alone is not a boundary. A fresh window-specific drop proves the
	// pending reset took effect; only then use its completion marker to split
	// actual usage into [old start, reset) and [reset, next end).
	if c != nil && !c.ManualResetAt.IsZero() && !sampledAt.Before(c.ManualResetAt) &&
		quotaResetMatches(c.ResetAt, resetAt, tolerance) && drop {
		start := c.ManualResetAt
		archiveQuotaPrediction(doc, start, true)
		doc.Candidate = nil
		c = &QuotaPredictionCycle{
			CycleID: fmt.Sprintf("%d:%d:%d", minutes, resetAt.UnixNano(), start.UnixNano()),
			Start:   start, ResetAt: resetAt, WindowMinutes: minutes,
			Baseline: QuotaPredictionObservation{Time: sampledAt, Percent: percent},
			Complete: percent == 0, ResetConfirmed: true, ManualBoundaryPending: true,
		}
		doc.Current = c
		drop = false
	}
	// A substantial drop to nearly empty is independent evidence of a reset,
	// even if the provider has not updated its reset timestamp yet.
	archivedByCurrentSample := false
	if c != nil && c.ManualResetAt.IsZero() && drop {
		cycleID := c.CycleID
		alreadyNewest := len(doc.RecentResets) > 0 && doc.RecentResets[0].CycleID == cycleID
		archiveQuotaPrediction(doc, sampledAt, true)
		archivedByCurrentSample = !alreadyNewest && len(doc.RecentResets) > 0 && doc.RecentResets[0].CycleID == cycleID && doc.RecentResets[0].ResetTime.Equal(sampledAt)
		doc.Candidate = nil
		c = nil
		newStart = sampledAt
	}
	if confirmReset {
		manual := c != nil && !c.ManualResetAt.IsZero()
		matches := c != nil && c.WindowMinutes == minutes && quotaResetMatches(c.ResetAt, resetAt, tolerance)
		if !manual && (c == nil || c.PendingStart || !matches) {
			// Promote according to the configured threshold or independent
			// sample-count, span and countdown evidence.
			confirmed := sampleQuotaCandidate(doc, resetAt, sampledAt, percent, tolerance, policy.Confirmation)
			candidate := doc.Candidate
			if c == nil || c.PendingStart {
				start := candidate.ResetAt.Add(-duration)
				if newStart.Equal(sampledAt) {
					start = newStart
				}
				// A confirmed external/manual reset is a lower bound, even when
				// an unconfirmed provider timestamp changes its candidate anchor.
				// Natural expiry remains provisional for delayed correction below.
				if len(doc.RecentResets) > 0 {
					r := doc.RecentResets[0]
					if (r.EndReason == "external" || r.EndReason == "manual") && start.Before(r.EndedAt) {
						start = r.EndedAt
					}
				}
				if c == nil || !c.ResetAt.Equal(candidate.ResetAt) || c.Start.Before(start) {
					baseline := candidate.First
					complete := percent == 0 && !target.LedgerStartedAt.IsZero() && !target.LedgerStartedAt.After(sampledAt)
					if sample.TrustedStart && !target.LedgerStartedAt.IsZero() && !target.LedgerStartedAt.After(start) {
						baseline = QuotaPredictionObservation{Time: start}
						complete = true
					}
					c = &QuotaPredictionCycle{CycleID: fmt.Sprintf("%d:%d:%d", minutes, candidate.ResetAt.UnixNano(), start.UnixNano()), Start: start, WindowMinutes: minutes, ResetAt: candidate.ResetAt, Baseline: baseline, Complete: complete, PendingStart: true}
					doc.Current = c
				}
				c.MaxUsedPercent = math.Max(c.MaxUsedPercent, percent)
				if !confirmed {
					c.Latest = QuotaPredictionObservation{Time: sampledAt, Percent: percent}
					return finish()
				}
				c.PendingStart, c.ResetConfirmed = false, true
				confirmedInitial = true
			} else if !confirmed {
				return finish()
			}
			resetAt = candidate.ResetAt
			newStart = resetAt.Add(-duration)
		}
		doc.Candidate = nil
	}
	correctNaturalArchive := false
	if len(doc.RecentResets) > 0 {
		r := &doc.RecentResets[0]
		correctNaturalArchive = (doc.Current == nil || confirmedInitial) && r.EndReason == "natural" &&
			newStart.After(r.CycleStart) && newStart.Before(r.EndedAt) &&
			!quotaResetMatches(r.ResetAt, resetAt, tolerance)
		if !sampledAt.After(r.ResetTime) && !archivedByCurrentSample {
			// The sample which just archived a drop may also start its new cycle;
			// persisted archive watermarks still reject older/repeated samples.
			// Natural expiry is provisional, not an observation watermark. A
			// fresh delayed sample may correct it, but must follow the last
			// accepted observation. Legacy archives lack that evidence.
			if !correctNaturalArchive || r.LastObservedAt.IsZero() || !sampledAt.After(r.LastObservedAt) {
				return finish()
			}
		}
	}
	if c := doc.Current; c != nil {
		c.Start = quotaCycleStart(c)
		c.MaxUsedPercent = math.Max(c.MaxUsedPercent, c.Latest.Percent)
		if !sampledAt.After(c.Latest.Time) {
			return finish()
		}
		if c.WindowMinutes == minutes && quotaResetMatches(c.ResetAt, resetAt, tolerance) {
			resetAt = c.ResetAt
			newStart = c.Start
		}
		if c.ManualBoundaryPending && c.WindowMinutes == minutes && !c.ResetAt.Equal(resetAt) &&
			!newStart.Before(c.Start.Add(-boundaryTolerance)) && newStart.Before(c.ResetAt) && sampledAt.Before(c.ResetAt) {
			// The provider has now published the reset window. Keep the witnessed
			// start and accumulated usage rather than ending this cycle twice.
			c.ResetAt = resetAt
			c.ManualBoundaryPending = false
			newStart = c.Start
		}
		if c.WindowMinutes != minutes || !c.ResetAt.Equal(resetAt) {
			if !newStart.After(c.Start) {
				return finish()
			}
			end := newStart
			if !newStart.Before(c.ResetAt) {
				end = c.ResetAt
			}
			if policy.UseResetCompletionTime && !c.ManualResetAt.IsZero() && !newStart.Before(c.ManualResetAt.Add(-boundaryTolerance)) && c.ManualResetAt.Before(c.ResetAt) {
				end = c.ManualResetAt
				newStart = end
			}
			archiveQuotaPrediction(doc, end, true)
		} else if percent < c.Latest.Percent {
			// Pairing restarts independently of the actual cycle boundary.
			c.Baseline = QuotaPredictionObservation{Time: sampledAt, Percent: percent}
			c.Complete = percent == 0
			c.Snapshot = nil
		}
	}
	// A provisional natural archive can receive a delayed, more precise boundary.
	if (doc.Current == nil || correctNaturalArchive) && len(doc.RecentResets) > 0 {
		r := &doc.RecentResets[0]
		if correctNaturalArchive {
			r.EndedAt = newStart
			r.ResetTime = newStart
			r.EndReason = "external"
			if !r.ManualResetAt.IsZero() {
				r.EndReason = "manual"
			}
			r.Snapshot = nil
			r.ActualStats = nil
			r.StatsUpdatedAt = time.Time{}
		} else if newStart.Before(r.EndedAt) {
			return finish()
		}
	}
	if doc.Current == nil {
		baseline := QuotaPredictionObservation{Time: sampledAt, Percent: percent}
		complete := percent == 0 && !target.LedgerStartedAt.IsZero() && !target.LedgerStartedAt.After(sampledAt)
		start := newStart
		if sample.TrustedStart && !target.LedgerStartedAt.IsZero() && !target.LedgerStartedAt.After(start) && !sampledAt.Before(start) {
			baseline = QuotaPredictionObservation{Time: start}
			complete = true
		}
		doc.Current = &QuotaPredictionCycle{CycleID: fmt.Sprintf("%d:%d:%d", minutes, resetAt.UnixNano(), start.UnixNano()), Start: start, WindowMinutes: minutes, ResetAt: resetAt, Baseline: baseline, Complete: complete, ResetConfirmed: confirmReset}
	}
	dirty = true
	c = doc.Current
	c.Latest = QuotaPredictionObservation{Time: sampledAt, Percent: percent}
	c.MaxUsedPercent = math.Max(c.MaxUsedPercent, percent)
	if percent >= 100 {
		c.Snapshot = s.actual(ctx, target, quotaCycleStart(c), sampledAt, minutes, percent)
		if c.Snapshot != nil {
			c.ActualStats = c.Snapshot
			c.StatsUpdatedAt = now
		}
		return finish()
	}
	if percent == 0 {
		c.Snapshot = nil
	}
	delta := percent - c.Baseline.Percent
	if delta > 0 && sampledAt.After(c.Baseline.Time) {
		stats, err := s.readInterval(ctx, target, c.Baseline.Time, sampledAt)
		if err == nil && stats != nil && validUsagePredictionStats(*stats) {
			snapshot := &QuotaPredictionSnapshot{WindowMinutes: minutes, Kind: "estimate", SampleStart: c.Baseline.Time, SampleEnd: sampledAt, UsedPercent: percent, WindowStats: *windowStatsFromAccountStats(stats)}
			factor := 100 / delta
			requests, tokens := float64(stats.Requests)*factor, float64(stats.Tokens)*factor
			if requests >= float64(math.MaxInt64) || tokens >= float64(math.MaxInt64) {
				return finish()
			}
			snapshot.Requests = int64(math.Round(requests))
			snapshot.Tokens = int64(math.Round(tokens))
			snapshot.Cost *= factor
			snapshot.StandardCost *= factor
			snapshot.UserCost *= factor
			if validQuotaSnapshot(snapshot) {
				c.Snapshot = snapshot
			}
		}
	}
	return finish()
}

// QuotaPredictionResetPreparation retains only old-cycle metadata, never a document.
type QuotaPredictionResetPreparation struct {
	Key                                           QuotaPredictionKey
	CycleID                                       string
	Start, ResetAt, StatsUpdatedAt, ManualResetAt time.Time
	WindowMinutes                                 int
	MaxUsedPercent                                float64
	Latest                                        QuotaPredictionObservation
	ActualStats                                   *QuotaPredictionSnapshot
}

func mergeQuotaResetPreparation(doc *QuotaPredictionDocument, p *QuotaPredictionResetPreparation, at time.Time) {
	for i := range doc.RecentResets {
		r := &doc.RecentResets[i]
		if r.CycleID == p.CycleID {
			r.ManualResetAt = at
			if r.EndReason == "external" {
				r.EndReason = "manual"
			}
			return
		}
	}
	if c := doc.Current; c != nil && c.CycleID != p.CycleID && !p.Start.IsZero() && quotaCycleStart(c).After(p.Start) {
		// A fresh cycle can already exist after an advisory-cache loss. Recover
		// only the ended cycle; the newer current document remains authoritative.
		end := quotaCycleStart(c)
		if end.After(p.ResetAt) {
			end = p.ResetAt
		}
		old := &QuotaPredictionCycle{CycleID: p.CycleID, Start: p.Start, ResetAt: p.ResetAt, WindowMinutes: p.WindowMinutes, Latest: p.Latest, MaxUsedPercent: p.MaxUsedPercent, ManualResetAt: at}
		history := &QuotaPredictionDocument{Current: old, RecentResets: doc.RecentResets}
		archiveQuotaPrediction(history, end, true)
		doc.RecentResets = history.RecentResets
		return
	}
	if doc.Current == nil && (len(doc.RecentResets) == 0 || doc.RecentResets[0].ResetTime.Before(p.Start)) {
		doc.Current = &QuotaPredictionCycle{CycleID: p.CycleID, Start: p.Start, ResetAt: p.ResetAt, WindowMinutes: p.WindowMinutes, Latest: p.Latest, MaxUsedPercent: p.MaxUsedPercent}
	}
	if c := doc.Current; c != nil && c.CycleID == p.CycleID {
		c.ManualResetAt = at
		c.Snapshot = nil
		if c.StatsUpdatedAt.Before(p.StatsUpdatedAt) {
			c.ActualStats = p.ActualStats
			c.StatsUpdatedAt = p.StatsUpdatedAt
		}
	}
}

// PrepareTargetReset synchronously captures actual usage before upstream mutation.
func (s *QuotaPredictionService) PrepareTargetReset(ctx context.Context, target QuotaPredictionTarget, now time.Time, fallback ...*QuotaPredictionCycle) *QuotaPredictionResetPreparation {
	if s == nil || !target.valid() {
		return nil
	}
	id, scope := target.Key.AccountID, target.Key.Scope
	mu := s.documentLock(id, scope)
	mu.Lock()
	defer mu.Unlock()
	doc, ok := s.load(ctx, id, scope)
	if doc.Current == nil && len(fallback) > 0 && fallback[0] != nil && len(doc.RecentResets) == 0 {
		doc.Current = fallback[0]
	}
	if doc.Current == nil || doc.Current.PendingStart {
		return nil
	}
	c := doc.Current
	end := now
	if end.After(c.ResetAt) {
		end = c.ResetAt
	}
	if actual := s.actual(ctx, target, quotaCycleStart(c), end, c.WindowMinutes, c.MaxUsedPercent); actual != nil {
		c.ActualStats = actual
		c.StatsUpdatedAt = now
	} else if target.IntervalReader != nil {
		c.ActualStats = nil
		c.StatsUpdatedAt = time.Time{}
	}
	if ok {
		s.save(ctx, id, scope, doc)
	}
	return &QuotaPredictionResetPreparation{Key: target.Key, CycleID: c.CycleID, Start: quotaCycleStart(c), ResetAt: c.ResetAt, WindowMinutes: c.WindowMinutes, Latest: c.Latest, MaxUsedPercent: c.MaxUsedPercent, ActualStats: c.ActualStats, StatsUpdatedAt: c.StatsUpdatedAt}
}

// CompleteTargetReset merges a marker; a later real sample confirms the boundary.
func (s *QuotaPredictionService) CompleteTargetReset(ctx context.Context, target QuotaPredictionTarget, prepared *QuotaPredictionResetPreparation, at time.Time) {
	if s == nil || !target.valid() || prepared == nil || prepared.Key != target.Key || at.IsZero() {
		return
	}
	id, scope := target.Key.AccountID, target.Key.Scope
	mu := s.documentLock(id, scope)
	mu.Lock()
	defer mu.Unlock()
	s.resetMu.Lock()
	if s.pendingResets == nil {
		s.pendingResets = make(map[QuotaPredictionKey]QuotaPredictionResetPreparation)
	}
	pending := *prepared
	pending.ManualResetAt = at
	s.pendingResets[target.Key] = pending
	s.resetMu.Unlock()
	doc, ok := s.load(ctx, id, scope)
	if ok {
		s.save(ctx, id, scope, doc)
	}
}
