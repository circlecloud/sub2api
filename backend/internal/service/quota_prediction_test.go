package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type predictionMemoryCache struct {
	docs           map[string][]byte
	getErr, setErr error
	sets           int
}

func (c *predictionMemoryCache) Get(_ context.Context, id int64, scope string) (*QuotaPredictionDocument, error) {
	if c.getErr != nil {
		return nil, c.getErr
	}
	var doc *QuotaPredictionDocument
	if b := c.docs[fmt.Sprint(id, scope)]; b != nil {
		if err := json.Unmarshal(b, &doc); err != nil {
			return nil, err
		}
	}
	return doc, nil
}
func (c *predictionMemoryCache) Set(_ context.Context, id int64, scope string, doc *QuotaPredictionDocument) error {
	c.sets++
	if c.setErr != nil {
		return c.setErr
	}
	b, err := json.Marshal(doc)
	if c.docs == nil {
		c.docs = map[string][]byte{}
	}
	c.docs[fmt.Sprint(id, scope)] = b
	return err
}

type predictionIntervalStub struct {
	UsageLogRepository
	stats      *usagestats.AccountStats
	err        error
	calls      int
	id         int64
	start, end time.Time
	interval   func(time.Time, time.Time) *usagestats.AccountStats
}

func (r *predictionIntervalStub) GetAccountUsagePredictionInterval(_ context.Context, id int64, start, end time.Time) (*usagestats.AccountStats, error) {
	r.calls++
	r.id = id
	r.start = start
	r.end = end
	if r.interval != nil {
		return r.interval(start, end), r.err
	}
	return r.stats, r.err
}
func predictionFixture() (*QuotaPredictionService, *predictionMemoryCache, *predictionIntervalStub, *Account, time.Time, *UsageProgress) {
	now := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	reset := now.Add(4 * 24 * time.Hour)
	minutes := 10080
	cache := &predictionMemoryCache{}
	repo := &predictionIntervalStub{stats: &usagestats.AccountStats{Requests: 600, Tokens: 6000000, Cost: 60, StandardCost: 30, UserCost: 6}}
	account := &Account{ID: 17, Platform: PlatformOpenAI, Type: AccountTypeOAuth, CreatedAt: now.Add(-90 * 24 * time.Hour)}
	return NewQuotaPredictionService(cache, repo), cache, repo, account, now, &UsageProgress{Utilization: 60, ResetsAt: &reset, WindowMinutes: &minutes}
}

func TestQuotaPredictionResetStability(t *testing.T) {
	for _, relative := range []bool{false, true} {
		for _, jitter := range [][]time.Duration{{0, 5 * time.Minute, -5 * time.Minute}, {0, -5 * time.Minute, 5 * time.Minute}} {
			t.Run(fmt.Sprint(relative, jitter), func(t *testing.T) {
				s, cache, repo, a, now, p := predictionFixture()
				anchor := *p.ResetsAt
				p.Utilization, p.resetAtRelative = 0.2, relative
				for i, offset := range jitter {
					at := now.Add(time.Duration(i) * 10 * time.Minute)
					reset := anchor.Add(offset)
					p.ResetsAt = &reset
					v := s.Observe(context.Background(), a, p, at, at, true)
					require.Empty(t, v.RecentResets)
					if i < 2 {
						require.Nil(t, v.Current)
						require.Zero(t, repo.calls)
					} else {
						require.NotNil(t, v.Current) // No minimum utilization threshold.
					}
					require.Equal(t, anchor, v.CurrentEnd)
				}
				doc, err := cache.Get(context.Background(), a.ID, "codex")
				require.NoError(t, err)
				require.True(t, doc.Current.ResetConfirmed)
				require.Nil(t, doc.Candidate)
			})
		}
	}
}

func TestQuotaPredictionMonthlyResetStability(t *testing.T) {
	for _, percent := range []float64{0.2, 11} {
		t.Run(fmt.Sprint(percent), func(t *testing.T) {
			ctx := context.Background()
			s, cache, repo, a, _, _ := predictionFixture()
			anchor := time.Date(2026, 11, 17, 9, 13, 54, 0, time.UTC)
			now := anchor.Add(-30 * 24 * time.Hour).Add(6 * time.Second)
			p := openAIQuotaLongProgress(&OpenAIRateLimit{SecondaryWindow: &OpenAIRateLimitWindow{
				UsedPercent: percent, LimitWindowSeconds: 30 * 24 * 60 * 60, ResetAt: anchor.Unix(),
			}}, now)
			require.NotNil(t, p)
			require.False(t, p.resetAtRelative)
			repo.stats = &usagestats.AccountStats{}
			s.Observe(ctx, a, p, now, now, false)
			first, err := cache.Get(ctx, a.ID, "codex")
			require.NoError(t, err)
			require.NotNil(t, first.Current)
			require.False(t, first.Current.ResetConfirmed)
			for i, shift := range []time.Duration{time.Second, 0, time.Minute, 2 * time.Minute, 3 * time.Minute, 4 * time.Minute, 5 * time.Minute, -5 * time.Minute, time.Second} {
				at := now.Add(time.Duration(i+1) * time.Minute)
				reset := anchor.Add(shift)
				p.ResetsAt = &reset
				view := s.Observe(ctx, a, p, at, at, false)
				require.Empty(t, view.RecentResets)
				require.Equal(t, first.Current.Start, view.CurrentStart)
				require.Equal(t, anchor, view.CurrentEnd)
				doc, err := cache.Get(ctx, a.ID, "codex")
				require.NoError(t, err)
				require.NotNil(t, doc.Current)
				require.Equal(t, first.Current.CycleID, doc.Current.CycleID)
				require.Equal(t, first.Current.Start, doc.Current.Start)
				require.Equal(t, anchor, doc.Current.ResetAt)
				require.Equal(t, QuotaPredictionObservation{Time: at, Percent: percent}, doc.Current.Latest)
				require.False(t, doc.Current.ResetConfirmed)
				require.Nil(t, doc.Candidate)
			}
		})
	}
}

func TestQuotaPredictionMonthlyBoundaryTransitions(t *testing.T) {
	for _, tc := range []struct {
		name     string
		shift    time.Duration
		minutes  int
		manual   bool
		natural  bool
		archived bool
	}{
		{"positive tolerance boundary", 5 * time.Minute, 43200, false, false, false},
		{"negative tolerance boundary", -5 * time.Minute, 43200, false, false, false},
		{"outside positive tolerance", 301 * time.Second, 43200, false, false, true},
		{"earlier boundary ignored", -301 * time.Second, 43200, false, false, false},
		{"shorter duration", time.Second, 43199, false, false, true},
		{"longer duration", time.Second, 43201, false, false, false},
		{"manual boundary", time.Second, 43200, true, false, true},
		{"next monthly window", 30 * 24 * time.Hour, 43200, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, cache, _, a, now, p := predictionFixture()
			minutes := 43200
			p.WindowMinutes, p.Utilization = &minutes, 11
			s.Observe(ctx, a, p, now, now, true)
			first, err := cache.Get(ctx, a.ID, "codex")
			require.NoError(t, err)
			completedAt := now.Add(2 * time.Second)
			if tc.manual {
				prepared := s.PrepareResetCycle(ctx, a.ID, now.Add(time.Second))
				s.CompleteReset(ctx, a.ID, prepared, completedAt)
			}
			at := now.Add(time.Minute)
			if tc.natural {
				at = first.Current.ResetAt
			}
			reset := first.Current.ResetAt.Add(tc.shift)
			p.ResetsAt, p.WindowMinutes = &reset, &tc.minutes
			for i := 0; i < 2; i++ {
				observedAt := at.Add(time.Duration(i) * time.Minute)
				s.Observe(ctx, a, p, observedAt, observedAt, true)
				doc, err := cache.Get(ctx, a.ID, "codex")
				require.NoError(t, err)
				if !tc.archived {
					require.Empty(t, doc.RecentResets)
					require.Equal(t, first.Current.CycleID, doc.Current.CycleID)
					require.Equal(t, first.Current.Start, doc.Current.Start)
					require.Equal(t, first.Current.ResetAt, doc.Current.ResetAt)
					continue
				}
				require.Len(t, doc.RecentResets, 1)
				require.NotEqual(t, first.Current.CycleID, doc.Current.CycleID)
				require.Equal(t, tc.minutes, doc.Current.WindowMinutes)
				require.Equal(t, first.Current.CycleID, doc.RecentResets[0].CycleID)
				reason := "external"
				if tc.manual {
					reason = "manual"
					require.Equal(t, completedAt, doc.RecentResets[0].ManualResetAt)
				} else if tc.natural {
					reason = "natural"
					require.Equal(t, first.Current.ResetAt, doc.RecentResets[0].EndedAt)
				}
				require.Equal(t, reason, doc.RecentResets[0].EndReason)
			}
		})
	}
}

func TestQuotaPredictionUsageConfirmationThreshold(t *testing.T) {
	for _, percent := range []float64{0, 0.9999, 1, 1.0001, 100} {
		for _, trusted := range []bool{false, true} {
			t.Run(fmt.Sprint(percent, "/trusted=", trusted), func(t *testing.T) {
				ctx := context.Background()
				s, cache, _, a, now, p := predictionFixture()
				p.Utilization = percent
				v := s.Observe(ctx, a, p, now, now, trusted)
				doc, err := cache.Get(ctx, a.ID, "codex")
				require.NoError(t, err)
				require.NotNil(t, doc.Current)
				require.Equal(t, QuotaPredictionObservation{Time: now, Percent: percent}, doc.Current.Latest)
				if trusted {
					require.Equal(t, QuotaPredictionObservation{Time: p.ResetsAt.Add(-7 * 24 * time.Hour)}, doc.Current.Baseline)
				} else {
					require.Equal(t, doc.Current.Latest, doc.Current.Baseline)
				}
				if percent <= 1 {
					require.True(t, doc.Current.PendingStart)
					require.False(t, doc.Current.ResetConfirmed)
					require.Equal(t, 1, doc.Candidate.Samples)
					require.Nil(t, v.Current)
					for i := 1; i <= 2; i++ {
						at := now.Add(time.Duration(i) * 10 * time.Minute)
						s.Observe(ctx, a, p, at, at, trusted)
					}
					doc, err = cache.Get(ctx, a.ID, "codex")
					require.NoError(t, err)
				} else if trusted || percent == 100 {
					require.NotNil(t, v.Current)
				} else {
					require.Nil(t, v.Current, "a confirmed window still needs an interval to estimate usage")
				}
				require.True(t, doc.Current.ResetConfirmed)
				require.False(t, doc.Current.PendingStart)
				require.Nil(t, doc.Candidate)
			})
		}
	}
}

func TestQuotaPredictionUsageConfirmsCandidate(t *testing.T) {
	for _, shift := range []time.Duration{0, 10 * time.Minute} {
		t.Run(shift.String(), func(t *testing.T) {
			ctx := context.Background()
			s, cache, _, a, now, p := predictionFixture()
			p.Utilization = 1
			s.Observe(ctx, a, p, now, now, false)
			at := now.Add(time.Minute)
			reset := p.ResetsAt.Add(shift)
			p.ResetsAt, p.Utilization = &reset, 1.0001
			v := s.Observe(ctx, a, p, at, at, false)
			doc, err := cache.Get(ctx, a.ID, "codex")
			require.NoError(t, err)
			require.True(t, doc.Current.ResetConfirmed)
			require.False(t, doc.Current.PendingStart)
			require.Equal(t, reset, doc.Current.ResetAt)
			require.Equal(t, QuotaPredictionObservation{Time: at, Percent: 1.0001}, doc.Current.Latest)
			if shift == 0 {
				require.Equal(t, QuotaPredictionObservation{Time: now, Percent: 1}, doc.Current.Baseline)
				require.NotNil(t, v.Current)
			} else {
				require.Equal(t, doc.Current.Latest, doc.Current.Baseline)
				require.Nil(t, v.Current)
			}
			require.Empty(t, doc.RecentResets)
		})
	}
}

func TestQuotaPredictionUsageConfirmsEstablishedBoundary(t *testing.T) {
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprint("pending=", pending), func(t *testing.T) {
			ctx := context.Background()
			s, cache, _, a, now, p := predictionFixture()
			p.Utilization = 2
			s.Observe(ctx, a, p, now, now, true)
			next := p.ResetsAt.Add(time.Hour)
			p.ResetsAt = &next
			if pending {
				p.Utilization = 1
				at := now.Add(time.Minute)
				s.Observe(ctx, a, p, at, at, true)
				doc, err := cache.Get(ctx, a.ID, "codex")
				require.NoError(t, err)
				require.Equal(t, 1, doc.Candidate.Samples)
				require.Empty(t, doc.RecentResets)
			}
			p.Utilization = 6
			at := now.Add(2 * time.Minute)
			v := s.Observe(ctx, a, p, at, at, true)
			require.Len(t, v.RecentResets, 1)
			require.Equal(t, next, v.CurrentEnd)
			doc, err := cache.Get(ctx, a.ID, "codex")
			require.NoError(t, err)
			require.True(t, doc.Current.ResetConfirmed)
			require.Nil(t, doc.Candidate)
		})
	}
}

func TestQuotaPredictionUsageConfirmationRejectsInvalidSamples(t *testing.T) {
	for _, kind := range []string{"nan", "infinity", "negative", "stale", "future", "zero time", "duplicate", "out of order", "missing progress", "missing window", "missing reset", "invalid window", "expired reset", "future window"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			s, cache, repo, a, now, p := predictionFixture()
			p.Utilization = 1
			s.Observe(ctx, a, p, now, now, true)
			before := append([]byte(nil), cache.docs[fmt.Sprint(a.ID, "codex")]...)
			p.Utilization = 60
			at, observed := now.Add(time.Minute), now.Add(time.Minute)
			switch kind {
			case "nan":
				p.Utilization = math.NaN()
			case "infinity":
				p.Utilization = math.Inf(1)
			case "negative":
				p.Utilization = -1
			case "stale":
				observed = at.Add(5*time.Minute + time.Nanosecond)
			case "future":
				at = observed.Add(time.Nanosecond)
			case "zero time":
				at = time.Time{}
			case "duplicate":
				at = now
			case "out of order":
				at = now.Add(-time.Minute)
			case "missing progress":
				p = nil
			case "missing window":
				p.WindowMinutes = nil
			case "missing reset":
				p.ResetsAt = nil
			case "invalid window":
				minutes := -1
				p.WindowMinutes = &minutes
			case "expired reset":
				p.ResetsAt = &at
			case "future window":
				reset := at.Add(7*24*time.Hour + time.Nanosecond)
				p.ResetsAt = &reset
			}
			v := s.Observe(ctx, a, p, at, observed, true)
			require.Nil(t, v.Current)
			require.Empty(t, v.RecentResets)
			require.Equal(t, before, cache.docs[fmt.Sprint(a.ID, "codex")])
			require.Zero(t, repo.calls)
		})
	}
}

func TestSampleQuotaResetUsageConfirmationCounts(t *testing.T) {
	_, _, _, _, now, p := predictionFixture()
	doc := &QuotaPredictionDocument{}
	require.True(t, sampleQuotaReset(doc, *p.ResetsAt, now, 6))
	require.Equal(t, 1, doc.Candidate.Samples)
	require.Equal(t, QuotaPredictionObservation{Time: now, Percent: 6}, doc.Candidate.First)
	require.Equal(t, now, doc.Candidate.LastAt)
	doc.Candidate = nil
	require.False(t, sampleQuotaReset(doc, *p.ResetsAt, now, 1))
	require.False(t, sampleQuotaReset(doc, *p.ResetsAt, now, 6))
	require.Equal(t, 1, doc.Candidate.Samples)
	at := now.Add(time.Minute)
	require.True(t, sampleQuotaReset(doc, *p.ResetsAt, at, 6))
	require.Equal(t, 2, doc.Candidate.Samples)
	require.Equal(t, QuotaPredictionObservation{Time: now, Percent: 1}, doc.Candidate.First)
	require.Equal(t, at, doc.Candidate.LastAt)
}

func TestQuotaPredictionDriftingAnchorNeverConfirms(t *testing.T) {
	for _, step := range []time.Duration{time.Minute, 10 * time.Minute} {
		t.Run(step.String(), func(t *testing.T) {
			s, cache, repo, a, now, p := predictionFixture()
			p.Utilization = 1
			for i := 0; i < 80; i++ {
				at := now.Add(time.Duration(i) * step)
				reset := at.Add(7 * 24 * time.Hour)
				p.ResetsAt = &reset
				v := s.Observe(context.Background(), a, p, at, at, true)
				require.Nil(t, v.Current)
				require.Empty(t, v.RecentResets)
			}
			require.Zero(t, repo.calls)
			doc, _ := cache.Get(context.Background(), a.ID, "codex")
			require.True(t, doc.Current.PendingStart)
			require.Empty(t, s.Read(context.Background(), a, *p.ResetsAt, false).RecentResets)
		})
	}
}

func TestQuotaPredictionInsufficientFreshSamples(t *testing.T) {
	for _, offsets := range [][]time.Duration{{0, 30 * time.Minute}, {0, 10 * time.Minute, 19 * time.Minute}, {0, 0, 20 * time.Minute, 20 * time.Minute}} {
		t.Run(fmt.Sprint(offsets), func(t *testing.T) {
			s, _, repo, a, now, p := predictionFixture()
			p.Utilization = 1
			for _, offset := range offsets {
				at := now.Add(offset)
				v := s.Observe(context.Background(), a, p, at, at, true, true)
				require.Nil(t, v.Current)
				require.Empty(t, v.RecentResets)
			}
			require.Zero(t, repo.calls)
		})
	}
}

func TestQuotaPredictionCacheRecollection(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprint("legacy=", legacy), func(t *testing.T) {
			ctx := context.Background()
			s, cache, _, a, now, p := predictionFixture()
			p.Utilization = 1
			require.NotNil(t, confirmedPrediction(s, a, p, now, true).Current)
			if legacy {
				doc, _ := cache.Get(ctx, a.ID, "codex")
				doc.Current.ResetConfirmed = false
				doc.LastSampleAt = time.Time{}
				require.NoError(t, cache.Set(ctx, a.ID, "codex", doc))
			} else {
				cache.docs = nil
			}
			v := s.Read(ctx, a, now, false)
			require.Nil(t, v.Current)
			require.Empty(t, v.RecentResets)
			for i := 1; i <= 3; i++ {
				at := now.Add(time.Duration(i) * 10 * time.Minute)
				v = s.Observe(ctx, a, p, at, at, true)
				if i < 3 {
					require.Nil(t, v.Current)
				} else {
					require.NotNil(t, v.Current)
				}
				require.Empty(t, v.RecentResets)
			}
		})
	}
}

func TestQuotaPredictionExternalQuotaDrop(t *testing.T) {
	for _, tc := range []struct {
		before, after float64
		reset         bool
	}{
		{10, 4, true}, {5, 0, true}, {9, 5, false}, {4, 0, false},
		{9.999, 4.999, true}, {9.99, 4.999, false}, {10, 5, false},
	} {
		t.Run(fmt.Sprint(tc.before, "->", tc.after), func(t *testing.T) {
			ctx := context.Background()
			s, cache, _, a, now, p := predictionFixture()
			p.Utilization = tc.before
			confirmedPrediction(s, a, p, now, true)
			old, _ := cache.Get(ctx, a.ID, "codex")
			at := now.Add(time.Minute)
			p.Utilization = tc.after
			v := s.Observe(ctx, a, p, at, at, true)
			if !tc.reset {
				require.Empty(t, v.RecentResets)
				doc, _ := cache.Get(ctx, a.ID, "codex")
				require.Equal(t, old.Current.CycleID, doc.Current.CycleID)
				return
			}
			require.Len(t, v.RecentResets, 1)
			require.Equal(t, "external", v.RecentResets[0].EndReason)
			require.Equal(t, at, v.RecentResets[0].EndedAt)
			require.Equal(t, tc.before, v.RecentResets[0].MaxUsedPercent)
			require.Equal(t, at, v.CurrentStart)
			require.Nil(t, v.Current)
			doc, _ := cache.Get(ctx, a.ID, "codex")
			newID := doc.Current.CycleID
			require.NotEqual(t, old.Current.CycleID, newID)
			// Replayed high and low cached samples cannot create another reset.
			p.Utilization = tc.before
			s.Observe(ctx, a, p, now, at, true)
			p.Utilization = tc.after
			for i := 0; i < 3; i++ {
				s.Observe(ctx, a, p, at, at, true)
			}
			doc, _ = cache.Get(ctx, a.ID, "codex")
			if tc.after > 1 {
				require.Nil(t, doc.Candidate)
				require.True(t, doc.Current.ResetConfirmed)
			} else {
				require.Equal(t, 1, doc.Candidate.Samples)
			}
			v = confirmedPrediction(s, a, p, at.Add(20*time.Minute), true)
			require.Len(t, v.RecentResets, 1)
			require.Equal(t, at, v.CurrentStart)
			doc, _ = cache.Get(ctx, a.ID, "codex")
			require.Equal(t, newID, doc.Current.CycleID)
			require.True(t, doc.Current.ResetConfirmed)
		})
	}
}

func TestQuotaPredictionExternalResetStartSurvivesCandidateChanges(t *testing.T) {
	for _, shifts := range [][]time.Duration{
		{10 * time.Minute, 10 * time.Minute, 10 * time.Minute},
		{10 * time.Minute, 0, 0, 0},
	} {
		t.Run(fmt.Sprint(shifts), func(t *testing.T) {
			ctx := context.Background()
			s, cache, _, a, now, p := predictionFixture()
			confirmedPrediction(s, a, p, now, true)
			anchor := *p.ResetsAt
			resetTime := now.Add(time.Minute)
			p.Utilization = 0
			v := s.Observe(ctx, a, p, resetTime, resetTime, true)
			require.Len(t, v.RecentResets, 1)
			require.Equal(t, "external", v.RecentResets[0].EndReason)
			require.Equal(t, resetTime, v.CurrentStart)
			endedID := v.RecentResets[0].CycleID
			for i, shift := range shifts {
				at := resetTime.Add(time.Duration(i+1) * 10 * time.Minute)
				reset := anchor.Add(shift)
				p.ResetsAt, p.Utilization = &reset, 1
				v = s.Observe(ctx, a, p, at, at, true)
				require.Len(t, v.RecentResets, 1)
				require.Equal(t, endedID, v.RecentResets[0].CycleID)
				require.Equal(t, resetTime, v.RecentResets[0].EndedAt)
				require.Equal(t, resetTime, v.CurrentStart)
				doc, err := cache.Get(ctx, a.ID, "codex")
				require.NoError(t, err)
				require.False(t, doc.Current.Baseline.Time.Before(resetTime))
				if i < len(shifts)-1 {
					require.Nil(t, v.Current)
					require.True(t, doc.Current.PendingStart)
				} else {
					require.NotNil(t, v.Current)
					require.True(t, doc.Current.ResetConfirmed)
					require.Equal(t, resetTime, v.Current.SampleStart)
				}
			}
		})
	}
}

func TestQuotaPredictionCandidateRespectsManualHistoryBoundary(t *testing.T) {
	ctx := context.Background()
	s, cache, _, a, now, p := predictionFixture()
	confirmedPrediction(s, a, p, now, true)
	oldReset := *p.ResetsAt
	prepared := s.PrepareResetCycle(ctx, a.ID, now.Add(time.Minute))
	s.CompleteReset(ctx, a.ID, prepared, now.Add(2*time.Minute))
	boundary := now.Add(3 * time.Minute)
	reset := boundary.Add(7 * 24 * time.Hour)
	p.ResetsAt, p.Utilization = &reset, 0
	v := s.Observe(ctx, a, p, boundary, boundary, true)
	require.Len(t, v.RecentResets, 1)
	require.Equal(t, "manual", v.RecentResets[0].EndReason)
	// Recollect from a document retaining history but no current observations.
	doc, err := cache.Get(ctx, a.ID, "codex")
	require.NoError(t, err)
	doc.Current = nil
	require.NoError(t, cache.Set(ctx, a.ID, "codex", doc))
	reset = oldReset.Add(10 * time.Minute)
	p.ResetsAt, p.Utilization = &reset, 1
	v = confirmedPrediction(s, a, p, now.Add(30*time.Minute), true)
	require.Len(t, v.RecentResets, 1)
	require.Equal(t, boundary, v.RecentResets[0].EndedAt)
	require.Equal(t, boundary, v.CurrentStart)
	require.NotNil(t, v.Current)
	require.Equal(t, boundary, v.Current.SampleStart)
}

func TestQuotaPredictionEstablishedWindowCandidate(t *testing.T) {
	ctx := context.Background()
	s, cache, _, a, now, p := predictionFixture()
	p.Utilization = 1
	confirmedPrediction(s, a, p, now, true)
	anchor := *p.ResetsAt
	next := now.Add(time.Hour + 7*24*time.Hour)
	p.ResetsAt = &next
	at := now.Add(time.Hour)
	v := s.Observe(ctx, a, p, at, at, true)
	require.Empty(t, v.RecentResets)
	require.Equal(t, anchor, v.CurrentEnd)
	// Returning to the established anchor discards the anomalous sample.
	p.ResetsAt = &anchor
	v = s.Observe(ctx, a, p, at.Add(time.Minute), at.Add(time.Minute), true)
	require.Empty(t, v.RecentResets)
	doc, _ := cache.Get(ctx, a.ID, "codex")
	require.Nil(t, doc.Candidate)
	for i, jitter := range []time.Duration{0, 5 * time.Minute, -5 * time.Minute} {
		tm := at.Add(time.Duration(i+1) * 10 * time.Minute)
		reset := next.Add(jitter)
		p.ResetsAt = &reset
		v = s.Observe(ctx, a, p, tm, tm, true)
		if i < 2 {
			require.Empty(t, v.RecentResets)
		} else {
			require.Len(t, v.RecentResets, 1)
			require.Equal(t, next, v.CurrentEnd)
		}
	}
}

func TestQuotaPredictionOtherPlatformKeepsImmediateObservation(t *testing.T) {
	s, _, _, a, now, p := predictionFixture()
	a.Platform = PlatformAnthropic
	require.NotNil(t, s.Observe(context.Background(), a, p, now, now, true).Current)
}

// confirmedPrediction observes three real samples before exercising established-cycle behavior.
func confirmedPrediction(s *QuotaPredictionService, a *Account, p *UsageProgress, at time.Time, trusted bool) *UsagePrediction {
	ctx := context.Background()
	for _, ago := range []time.Duration{20 * time.Minute, 10 * time.Minute, 0} {
		t := at.Add(-ago)
		s.Observe(ctx, a, p, t, t, trusted)
	}
	return s.Read(ctx, a, at, false)
}

func TestQuotaPredictionIdleBoundaryDrift(t *testing.T) {
	for _, relative := range []bool{false, true} {
		t.Run(fmt.Sprint("relative=", relative), func(t *testing.T) {
			ctx := context.Background()
			s, cache, r, a, now, p := predictionFixture()
			p.Utilization = 0
			p.resetAtRelative = relative
			s.Observe(ctx, a, p, now, now, true)
			reset := *p.ResetsAt
			for i := 1; i <= 5; i++ {
				at := now.Add(time.Duration(i) * 10 * time.Minute)
				shift := time.Duration(i) * 10 * time.Minute
				next := reset.Add(shift)
				p.ResetsAt = &next
				v := s.Observe(ctx, a, p, at, at, true)
				require.Empty(t, v.RecentResets)
				require.Nil(t, v.Current)
				require.Equal(t, next, v.CurrentEnd)
				doc, err := cache.Get(ctx, a.ID, "codex")
				require.NoError(t, err)
				require.Empty(t, doc.RecentResets)
				require.Equal(t, next, doc.Current.ResetAt)
				require.Equal(t, next.Add(-7*24*time.Hour), doc.Current.Start)
				require.Equal(t, at, doc.Current.Latest.Time)
			}
			require.Zero(t, r.calls)
			// The first used cycle is retained; the preceding idle boundary is not.
			at := now.Add(time.Hour)
			next := p.ResetsAt.Add(10 * time.Minute)
			p.ResetsAt, p.Utilization = &next, 20
			require.Empty(t, s.Observe(ctx, a, p, at, at, true).RecentResets)
			confirmedPrediction(s, a, p, at.Add(20*time.Minute), true)
			v := s.Read(ctx, a, next, false)
			require.Len(t, v.RecentResets, 1)
			require.Equal(t, 20.0, v.RecentResets[0].MaxUsedPercent)
		})
	}
}

func TestQuotaPredictionIdleExpiry(t *testing.T) {
	for _, mode := range []string{"read", "missing sample", "next cycle"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			s, cache, r, a, now, p := predictionFixture()
			p.Utilization = 0
			confirmedPrediction(s, a, p, now, true)
			end := *p.ResetsAt
			var v *UsagePrediction
			switch mode {
			case "read":
				v = s.Read(ctx, a, end, false)
			case "missing sample":
				v = s.Observe(ctx, a, nil, time.Time{}, end, false)
			case "next cycle":
				next := end.Add(7 * 24 * time.Hour)
				p.ResetsAt = &next
				v = confirmedPrediction(s, a, p, end.Add(20*time.Minute), true)
			}
			require.Empty(t, v.RecentResets)
			doc, err := cache.Get(ctx, a.ID, "codex")
			require.NoError(t, err)
			require.Empty(t, doc.RecentResets)
			if mode == "next cycle" {
				require.NotNil(t, doc.Current)
				require.Equal(t, end, doc.Current.Start)
			} else {
				require.Nil(t, doc.Current)
			}
			require.Zero(t, r.calls)
		})
	}
}

func TestQuotaPredictionArchiveUsageEvidence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cycle    QuotaPredictionCycle
		archived bool
	}{
		{"empty", QuotaPredictionCycle{}, false},
		{"empty snapshots", QuotaPredictionCycle{Snapshot: &QuotaPredictionSnapshot{}, ActualStats: &QuotaPredictionSnapshot{}}, false},
		{"maximum", QuotaPredictionCycle{MaxUsedPercent: 60}, true},
		{"baseline", QuotaPredictionCycle{Baseline: QuotaPredictionObservation{Percent: 20}}, true},
		{"latest", QuotaPredictionCycle{Latest: QuotaPredictionObservation{Percent: 10}}, true},
		{"prediction", QuotaPredictionCycle{Snapshot: &QuotaPredictionSnapshot{UsedPercent: 60}}, true},
		{"actual percentage", QuotaPredictionCycle{ActualStats: &QuotaPredictionSnapshot{UsedPercent: 60}}, true},
		{"actual requests", QuotaPredictionCycle{ActualStats: &QuotaPredictionSnapshot{WindowStats: WindowStats{Requests: 1}}}, true},
		{"actual tokens", QuotaPredictionCycle{ActualStats: &QuotaPredictionSnapshot{WindowStats: WindowStats{Tokens: 1}}}, true},
		{"actual cost", QuotaPredictionCycle{ActualStats: &QuotaPredictionSnapshot{WindowStats: WindowStats{Cost: 0.1}}}, true},
		{"actual standard cost", QuotaPredictionCycle{ActualStats: &QuotaPredictionSnapshot{WindowStats: WindowStats{StandardCost: 0.1}}}, true},
		{"actual user cost", QuotaPredictionCycle{ActualStats: &QuotaPredictionSnapshot{WindowStats: WindowStats{UserCost: 0.1}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, _, now, p := predictionFixture()
			c := tc.cycle
			c.CycleID, c.Start, c.ResetAt, c.WindowMinutes = "current", p.ResetsAt.Add(-7*24*time.Hour), *p.ResetsAt, *p.WindowMinutes
			// Existing zero-usage history is retained, not retroactively cleaned.
			previous := QuotaPredictionReset{CycleID: "previous", ResetTime: now.Add(-7 * 24 * time.Hour)}
			doc := &QuotaPredictionDocument{Current: &c, RecentResets: []QuotaPredictionReset{previous}}
			archiveQuotaPrediction(doc, now, true)
			require.Nil(t, doc.Current)
			if tc.archived {
				require.Len(t, doc.RecentResets, 2)
				require.Equal(t, c.CycleID, doc.RecentResets[0].CycleID)
				require.Equal(t, "external", doc.RecentResets[0].EndReason)
			} else {
				require.Len(t, doc.RecentResets, 1)
			}
			require.Equal(t, previous, doc.RecentResets[len(doc.RecentResets)-1])
		})
	}
}

func TestQuotaPredictionManualSameWindowRequiresFreshDrop(t *testing.T) {
	for _, kind := range []string{"missing", "unchanged", "partial drop", "before completion"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			s, cache, _, a, now, p := predictionFixture()
			confirmedPrediction(s, a, p, now, true)
			prepared := s.PrepareResetCycle(ctx, a.ID, now.Add(time.Second))
			completedAt := now.Add(2 * time.Second)
			s.CompleteReset(ctx, a.ID, prepared, completedAt)
			at := now.Add(3 * time.Second)
			switch kind {
			case "missing":
				p = nil
			case "partial drop":
				p.Utilization = 10
			case "before completion":
				p.Utilization = 0
				at = now.Add(time.Second)
			}
			view := s.Observe(ctx, a, p, at, now.Add(3*time.Second), true)
			require.Empty(t, view.RecentResets)
			doc, err := cache.Get(ctx, a.ID, "codex")
			require.NoError(t, err)
			require.Equal(t, prepared.CycleID, doc.Current.CycleID)
			require.Equal(t, completedAt, doc.Current.ManualResetAt)
			require.False(t, doc.Current.ManualBoundaryPending)
		})
	}
}

func TestQuotaPredictionManualSameWindowReset(t *testing.T) {
	ctx := context.Background()
	s, cache, repo, a, now, p := predictionFixture()
	confirmedPrediction(s, a, p, now, true)
	before, err := cache.Get(ctx, a.ID, "codex")
	require.NoError(t, err)
	old := before.Current
	completedAt := now.Add(200 * time.Millisecond)
	repo.interval = func(start, end time.Time) *usagestats.AccountStats {
		stats := &usagestats.AccountStats{}
		for _, request := range []struct {
			at   time.Time
			cost float64
		}{{now.Add(-time.Minute), 1}, {completedAt.Add(-time.Nanosecond), 2}, {completedAt, 100}, {completedAt.Add(time.Millisecond), 200}} {
			if !request.at.Before(start) && request.at.Before(end) {
				stats.Requests++
				stats.Tokens += 10
				stats.Cost += request.cost
				stats.StandardCost += request.cost * 2
				stats.UserCost += request.cost * 3
			}
		}
		return stats
	}
	prepared := s.PrepareResetCycle(ctx, a.ID, now.Add(100*time.Millisecond))
	s.CompleteReset(ctx, a.ID, prepared, completedAt)
	p.Utilization = 0
	postAt := now.Add(300 * time.Millisecond)
	view := s.Observe(ctx, a, p, postAt, postAt, true)
	require.Len(t, view.RecentResets, 1)
	h := view.RecentResets[0]
	require.Equal(t, "manual", h.EndReason)
	require.Equal(t, old.CycleID, h.CycleID)
	require.Equal(t, old.Start, h.CycleStart)
	require.Equal(t, completedAt, h.EndedAt)
	require.Equal(t, 60.0, h.MaxUsedPercent)
	require.Equal(t, completedAt, h.Snapshot.SampleEnd)
	require.Equal(t, int64(2), h.Snapshot.Requests)
	require.Equal(t, int64(20), h.Snapshot.Tokens)
	require.Equal(t, 3.0, h.Snapshot.Cost)
	require.Equal(t, 6.0, h.Snapshot.StandardCost)
	require.Equal(t, 9.0, h.Snapshot.UserCost)
	doc, err := cache.Get(ctx, a.ID, "codex")
	require.NoError(t, err)
	require.Equal(t, completedAt, doc.Current.Start)
	require.True(t, doc.Current.ManualBoundaryPending)
	newID := doc.Current.CycleID
	require.NotEqual(t, old.CycleID, newID)

	// Duplicate zeros and old samples delivered late cannot revive old usage.
	s.Observe(ctx, a, p, postAt, postAt.Add(time.Second), true)
	stale := *p
	stale.Utilization = 60
	s.Observe(ctx, a, &stale, now, postAt.Add(time.Second), true)
	s.Observe(ctx, a, p, postAt.Add(time.Second), postAt.Add(time.Second), true)
	doc, err = cache.Get(ctx, a.ID, "codex")
	require.NoError(t, err)
	require.Len(t, doc.RecentResets, 1)
	require.Equal(t, newID, doc.Current.CycleID)
	require.Zero(t, doc.Current.MaxUsedPercent)

	// A delayed provider window update confirms the existing new cycle.
	next := completedAt.Truncate(time.Second).Add(7 * 24 * time.Hour)
	p.ResetsAt = &next
	p.Utilization = 2
	for _, offset := range []time.Duration{time.Minute, 11 * time.Minute, 21 * time.Minute} {
		at := postAt.Add(offset)
		view = s.Observe(ctx, a, p, at, at, true)
		require.Len(t, view.RecentResets, 1)
	}
	doc, err = cache.Get(ctx, a.ID, "codex")
	require.NoError(t, err)
	require.Equal(t, newID, doc.Current.CycleID)
	require.Equal(t, completedAt, doc.Current.Start)
	require.Equal(t, next, doc.Current.ResetAt)
	require.False(t, doc.Current.ManualBoundaryPending)
	require.Equal(t, 2.0, doc.Current.MaxUsedPercent)
	// Even a later observation carrying the old window must not restore it.
	at := postAt.Add(22 * time.Minute)
	s.Observe(ctx, a, &stale, at, at, true)
	doc, err = cache.Get(ctx, a.ID, "codex")
	require.NoError(t, err)
	require.Equal(t, next, doc.Current.ResetAt)
	require.Equal(t, 2.0, doc.Current.MaxUsedPercent)
	require.Len(t, doc.RecentResets, 1)
}

func TestQuotaPredictionUsedCycleReturnsToZero(t *testing.T) {
	for _, natural := range []bool{false, true} {
		t.Run(fmt.Sprint("natural=", natural), func(t *testing.T) {
			ctx := context.Background()
			s, _, r, a, now, p := predictionFixture()
			confirmedPrediction(s, a, p, now, false)
			p.Utilization = 0
			s.Observe(ctx, a, p, now.Add(time.Minute), now.Add(time.Minute), false)
			r.stats = &usagestats.AccountStats{Requests: 7}
			var v *UsagePrediction
			reason := "external"
			if natural {
				v = s.Read(ctx, a, *p.ResetsAt, false)
				// The quota drop already ended the used cycle, before expiry.
			} else {
				at := now.Add(2 * time.Minute)
				next := at.Add(7 * 24 * time.Hour)
				p.ResetsAt = &next
				v = s.Observe(ctx, a, p, at, at, true)
			}
			require.Len(t, v.RecentResets, 1)
			h := v.RecentResets[0]
			require.Equal(t, reason, h.EndReason)
			require.Equal(t, 60.0, h.MaxUsedPercent)
			require.NotNil(t, h.Snapshot)
			require.Equal(t, int64(7), h.Snapshot.Requests)
		})
	}
}

func TestQuotaPredictionIdleManualReset(t *testing.T) {
	for _, mode := range []string{"completed", "not completed", "completion after boundary", "cache loss", "natural expiry"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			s, cache, r, a, now, p := predictionFixture()
			r.stats = &usagestats.AccountStats{}
			p.Utilization = 0
			confirmedPrediction(s, a, p, now, true)
			prepared := s.PrepareResetCycle(ctx, a.ID, now.Add(time.Minute))
			require.NotNil(t, prepared)
			completedAt := now.Add(2 * time.Minute)
			if mode == "cache loss" {
				cache.docs = nil
			}
			if mode != "not completed" && mode != "completion after boundary" {
				s.CompleteReset(ctx, a.ID, prepared, completedAt)
			}
			at := now.Add(3 * time.Minute)
			reason := "manual"
			var v *UsagePrediction
			if mode == "natural expiry" {
				at = *p.ResetsAt
				reason = "natural"
				v = s.Read(ctx, a, at, false)
			} else {
				next := at.Add(7 * 24 * time.Hour)
				p.ResetsAt = &next
				v = s.Observe(ctx, a, p, at, at, true)
			}
			if mode == "completion after boundary" {
				require.Empty(t, v.RecentResets)
				s.CompleteReset(ctx, a.ID, prepared, completedAt)
				// The candidate boundary is applied on the next fresh observation.
				v = s.Observe(ctx, a, p, at.Add(time.Second), at.Add(time.Second), true)
			}
			if mode == "not completed" {
				require.Empty(t, v.RecentResets)
				return
			}
			require.Len(t, v.RecentResets, 1)
			h := v.RecentResets[0]
			require.Equal(t, prepared.CycleID, h.CycleID)
			require.Equal(t, completedAt, h.ManualResetAt)
			require.Equal(t, at, h.EndedAt)
			require.Equal(t, reason, h.EndReason)
			require.NotNil(t, h.Snapshot)
			require.Zero(t, h.Snapshot.Requests)
		})
	}
}

func TestQuotaPredictionHistoryUsesActualInterval(t *testing.T) {
	ctx := context.Background()
	s, _, r, a, now, p := predictionFixture()
	confirmedPrediction(s, a, p, now, true)
	oldEnd := *p.ResetsAt
	nextEnd := oldEnd.Add(7 * 24 * time.Hour)
	p.ResetsAt = &nextEnd
	p.Utilization = 0
	r.stats = &usagestats.AccountStats{}
	v := s.Observe(ctx, a, p, oldEnd, oldEnd, true)
	require.Len(t, v.RecentResets, 1)
	h := v.RecentResets[0]
	require.NotNil(t, h.Snapshot)
	require.Equal(t, "actual", h.Snapshot.Kind)
	require.Zero(t, h.Snapshot.Requests)
	require.Equal(t, oldEnd.Add(-7*24*time.Hour), r.start)
	require.Equal(t, oldEnd, r.end)
	require.Equal(t, "natural", h.EndReason)
	require.Equal(t, 60.0, h.MaxUsedPercent)
}

func TestQuotaPredictionTrustedResetAndActual(t *testing.T) {
	for _, minutes := range []int{10080, 43200} {
		t.Run(fmt.Sprint(minutes), func(t *testing.T) {
			ctx := context.Background()
			s, cache, r, a, now, p := predictionFixture()
			p.WindowMinutes = &minutes
			anchor := *p.ResetsAt
			v := confirmedPrediction(s, a, p, now, true)
			require.Equal(t, int64(1000), v.Current.Requests)
			require.Equal(t, 100.0, v.Current.Cost)
			first, err := cache.Get(ctx, a.ID, "codex")
			require.NoError(t, err)
			writes := cache.sets
			confirmedPrediction(s, a, p, now, true)
			require.Equal(t, 3, r.calls)
			require.Equal(t, writes, cache.sets)
			p.Utilization = 100
			for i, requests := range []int64{980, 2000} {
				at := now.Add(time.Duration(i+1) * time.Hour)
				reset := anchor.Add(time.Duration(i+1) * time.Second)
				p.ResetsAt, r.stats.Requests = &reset, requests
				v = s.Observe(ctx, a, p, at, at, true)
				require.NotNil(t, v.Current)
				require.Equal(t, "actual", v.Current.Kind)
				require.Equal(t, requests, v.Current.Requests)
				require.Equal(t, at, v.Current.SampleEnd)
				require.Empty(t, v.RecentResets)
				doc, err := cache.Get(ctx, a.ID, "codex")
				require.NoError(t, err)
				require.NotNil(t, doc.Current.ActualStats)
				require.Equal(t, first.Current.CycleID, doc.Current.CycleID)
				require.Equal(t, first.Current.Start, doc.Current.Start)
				require.Equal(t, anchor, doc.Current.ResetAt)
			}
		})
	}
}

func TestQuotaPredictionPartialCycle(t *testing.T) {
	ctx := context.Background()
	s, cache, r, a, now, p := predictionFixture()
	p.Utilization = 20
	require.Nil(t, confirmedPrediction(s, a, p, now, false).Current)
	require.Zero(t, r.calls)
	p.Utilization = 60
	r.stats.Requests = 400
	v := s.Observe(ctx, a, p, now.Add(time.Hour), now.Add(time.Hour), false)
	require.Equal(t, int64(1000), v.Current.Requests)
	require.Equal(t, now.Add(-20*time.Minute), r.start)
	require.Equal(t, p.ResetsAt.Add(-7*24*time.Hour), v.CurrentStart)
	first, _ := cache.Get(ctx, a.ID, "codex")
	p.Utilization = 10
	s.Observe(ctx, a, p, now.Add(2*time.Hour), now.Add(2*time.Hour), false)
	doc, _ := cache.Get(ctx, a.ID, "codex")
	require.Equal(t, first.Current.CycleID, doc.Current.CycleID)
	require.Equal(t, first.Current.Start, doc.Current.Start)
	require.Equal(t, 60.0, doc.Current.MaxUsedPercent)
	require.Empty(t, doc.RecentResets)
	p.Utilization = 100
	v = s.Observe(ctx, a, p, now.Add(3*time.Hour), now.Add(3*time.Hour), false)
	require.Equal(t, "actual", v.Current.Kind)
	require.Equal(t, doc.Current.Start, r.start)
}

func TestQuotaPredictionFailuresAndValidation(t *testing.T) {
	ctx := context.Background()
	for _, bad := range []float64{-1, math.NaN(), math.Inf(1)} {
		s, c, r, a, now, p := predictionFixture()
		p.Utilization = bad
		require.Nil(t, confirmedPrediction(s, a, p, now, true).Current)
		require.Zero(t, r.calls)
		require.Zero(t, c.sets)
	}
	for _, stats := range []*usagestats.AccountStats{{}, {Requests: 1, Tokens: -1}, {Requests: 1, Cost: math.Inf(1)}, {Requests: 1, UserCost: -1}} {
		s, _, r, a, now, p := predictionFixture()
		r.stats = stats
		require.Nil(t, confirmedPrediction(s, a, p, now, true).Current)
	}
	s, c, r, a, now, p := predictionFixture()
	confirmedPrediction(s, a, p, now, true)
	r.err = errors.New("sql unavailable")
	p.Utilization = 80
	require.Equal(t, 60.0, s.Observe(ctx, a, p, now.Add(time.Hour), now.Add(time.Hour), true).Current.UsedPercent)
	p.Utilization = 100
	require.Nil(t, s.Observe(ctx, a, p, now.Add(2*time.Hour), now.Add(2*time.Hour), true).Current)
	r.err = nil
	p.Utilization = 60
	c.getErr = errors.New("redis unavailable")
	before := c.sets
	require.Nil(t, confirmedPrediction(s, a, p, now, true).Current)
	require.Equal(t, before, c.sets)
}

func TestQuotaPredictionHistoryRefreshAndUnavailable(t *testing.T) {
	ctx := context.Background()
	s, _, r, a, now, p := predictionFixture()
	confirmedPrediction(s, a, p, now, false) // No prediction snapshot is needed to archive.
	end := *p.ResetsAt
	r.err = errors.New("unavailable")
	v := s.Read(ctx, a, end, false)
	require.Len(t, v.RecentResets, 1)
	require.Nil(t, v.RecentResets[0].Snapshot)
	require.True(t, v.RecentResets[0].StatsUnavailable)
	require.Equal(t, end, v.RecentResets[0].EndedAt)
	r.err = nil
	r.stats = &usagestats.AccountStats{}
	v = s.Read(ctx, a, end.Add(time.Second), false)
	require.False(t, v.RecentResets[0].StatsUnavailable)
	calls := r.calls
	s.Read(ctx, a, end.Add(30*time.Second), false)
	require.Equal(t, calls, r.calls)
	s.Read(ctx, a, end.Add(31*time.Second), false)
	require.Equal(t, calls+1, r.calls)
	s.Read(ctx, a, end.Add(32*time.Second), true)
	require.Equal(t, calls+2, r.calls)
	r.err = errors.New("unavailable")
	v = s.Read(ctx, a, end.Add(time.Minute+2*time.Second), false)
	require.True(t, v.RecentResets[0].StatsStale)
	require.False(t, v.RecentResets[0].StatsUnavailable)
}

func TestQuotaPredictionManualResetMergesFreshDocument(t *testing.T) {
	ctx := context.Background()
	s, cache, r, a, now, p := predictionFixture()
	confirmedPrediction(s, a, p, now, true)
	prepared := s.PrepareResetCycle(ctx, a.ID, now.Add(time.Minute))
	require.NotNil(t, prepared)
	require.Equal(t, now.Add(time.Minute), r.end)
	// Concurrent fresh observations survive completion.
	p.Utilization = 80
	s.Observe(ctx, a, p, now.Add(2*time.Minute), now.Add(2*time.Minute), true)
	s.CompleteReset(ctx, a.ID, prepared, now.Add(3*time.Minute))
	doc, _ := cache.Get(ctx, a.ID, "codex")
	require.Equal(t, 80.0, doc.Current.Latest.Percent)
	require.Empty(t, doc.RecentResets)
	newStart := now.Add(4 * time.Minute)
	newEnd := newStart.Add(7 * 24 * time.Hour)
	p.ResetsAt = &newEnd
	p.Utilization = 0
	v := s.Observe(ctx, a, p, newStart, newStart, true)
	require.Len(t, v.RecentResets, 1)
	require.Equal(t, "manual", v.RecentResets[0].EndReason)
	require.Equal(t, newStart, v.RecentResets[0].EndedAt)
	require.Equal(t, prepared.CycleID, v.RecentResets[0].CycleID)
	require.Equal(t, newStart, r.end)
}

func TestQuotaPredictionLateExternalCorrectionAndLegacyStart(t *testing.T) {
	ctx := context.Background()
	s, cache, r, a, now, p := predictionFixture()
	confirmedPrediction(s, a, p, now, false)
	oldEnd := *p.ResetsAt
	doc, _ := cache.Get(ctx, a.ID, "codex")
	id := doc.Current.CycleID
	doc.Current.Start = time.Time{}
	require.NoError(t, cache.Set(ctx, a.ID, "codex", doc))
	s.Read(ctx, a, oldEnd, false)
	newStart := now.Add(time.Hour)
	newEnd := newStart.Add(7 * 24 * time.Hour)
	p.ResetsAt = &newEnd
	p.Utilization = 0
	r.stats.Requests = 7
	v := confirmedPrediction(s, a, p, oldEnd.Add(21*time.Minute), true)
	require.Len(t, v.RecentResets, 1)
	h := v.RecentResets[0]
	require.Equal(t, id, h.CycleID)
	require.Equal(t, "external", h.EndReason)
	require.Equal(t, newStart, h.EndedAt)
	require.Equal(t, oldEnd.Add(-7*24*time.Hour), h.CycleStart)
	require.Equal(t, int64(7), h.Snapshot.Requests)
	require.Equal(t, newStart, r.end)
}

func TestQuotaPredictionResetSlotsAndScope(t *testing.T) {
	ctx := context.Background()
	s, c, _, a, now, p := predictionFixture()
	confirmedPrediction(s, a, p, now, true)
	for i := 0; i < 12; i++ {
		at := *p.ResetsAt
		next := at.Add(14 * 24 * time.Hour)
		p.ResetsAt = &next
		p.Utilization = 20
		// A multi-cycle gap records the one known used cycle only.
		at = at.Add(7 * 24 * time.Hour)
		confirmedPrediction(s, a, p, at.Add(20*time.Minute), true)
	}
	doc, _ := c.Get(ctx, a.ID, "codex")
	require.Len(t, doc.RecentResets, 10)
	for i := 1; i < len(doc.RecentResets); i++ {
		require.True(t, doc.RecentResets[i-1].EndedAt.After(doc.RecentResets[i].EndedAt))
	}
	a.ParentAccountID = new(int64)
	*a.ParentAccountID = 99
	a.QuotaDimension = QuotaDimensionSpark
	p.Utilization = 20
	require.NotNil(t, s.Observe(ctx, a, p, doc.Current.Start, doc.Current.Start.Add(time.Second), true))
	other, _ := c.Get(ctx, a.ID, "codex_bengalfox")
	require.NotNil(t, other)
	require.Empty(t, other.RecentResets)
}

func TestQuotaPredictionStaleAndInvalidBoundaryWait(t *testing.T) {
	ctx := context.Background()
	s, c, _, a, now, p := predictionFixture()
	confirmedPrediction(s, a, p, now, true)
	first, _ := c.Get(ctx, a.ID, "codex")
	next := now.Add(7 * 24 * time.Hour)
	p.ResetsAt = &next
	s.Observe(ctx, a, p, now.Add(time.Minute), now.Add(time.Hour), true)
	doc, _ := c.Get(ctx, a.ID, "codex")
	require.Equal(t, first.Current.CycleID, doc.Current.CycleID)
	tooFar := now.Add(8 * 24 * time.Hour)
	p.ResetsAt = &tooFar
	s.Observe(ctx, a, p, now.Add(time.Minute), now.Add(time.Minute), true)
	doc, _ = c.Get(ctx, a.ID, "codex")
	require.Equal(t, first.Current.CycleID, doc.Current.CycleID)
}

func TestQuotaPredictionReadBoundsAndBoundaryInvalidation(t *testing.T) {
	ctx := context.Background()
	s, cache, r, a, now, _ := predictionFixture()
	doc := &QuotaPredictionDocument{}
	for i := 0; i < 12; i++ {
		end := now.Add(-time.Duration(i+1) * 7 * 24 * time.Hour)
		start := end.Add(-7 * 24 * time.Hour)
		doc.RecentResets = append(doc.RecentResets, QuotaPredictionReset{CycleID: fmt.Sprint(i), CycleStart: start, EndedAt: end, ResetTime: end, ResetAt: end, WindowMinutes: 10080, EndReason: "natural"})
	}
	require.Len(t, quotaPredictionView(doc, now).RecentResets, 10)
	require.NoError(t, cache.Set(ctx, a.ID, "codex", doc))
	v := s.Read(ctx, a, now, false)
	require.Len(t, v.RecentResets, 10)
	require.Equal(t, 10, r.calls)
	for i, entry := range v.RecentResets {
		require.Equal(t, fmt.Sprint(i), entry.CycleID)
	}
	doc, _ = cache.Get(ctx, a.ID, "codex")
	require.Len(t, doc.RecentResets, 10)
	doc.RecentResets[0].EndedAt = doc.RecentResets[0].EndedAt.Add(-time.Hour)
	require.NoError(t, cache.Set(ctx, a.ID, "codex", doc))
	r.err = errors.New("unavailable")
	v = s.Read(ctx, a, now.Add(time.Second), false)
	require.Equal(t, 11, r.calls)
	require.Nil(t, v.RecentResets[0].Snapshot)
	require.True(t, v.RecentResets[0].StatsUnavailable)
	require.Equal(t, doc.RecentResets[0].EndedAt, v.RecentResets[0].EndedAt)
	r.err = nil
	s.Observe(ctx, a, nil, time.Time{}, now.Add(2*time.Second), false, true)
	require.Equal(t, 21, r.calls) // Explicit refresh queries each retained interval.
}

func TestQuotaPredictionResetPreparationCacheFailure(t *testing.T) {
	ctx := context.Background()
	s, cache, r, a, now, p := predictionFixture()
	confirmedPrediction(s, a, p, now, true)
	cache.setErr = errors.New("unavailable")
	prepared := s.PrepareResetCycle(ctx, a.ID, now.Add(time.Minute))
	require.NotNil(t, prepared)
	require.Equal(t, 4, r.calls)
	cache.setErr = nil
	s.CompleteReset(ctx, a.ID, prepared, now.Add(2*time.Minute))
	doc, _ := cache.Get(ctx, a.ID, "codex")
	require.Equal(t, now.Add(2*time.Minute), doc.Current.ManualResetAt)
	require.Empty(t, doc.RecentResets)
	// An unavailable read neither invents a cycle nor blocks the caller.
	cache.getErr = errors.New("unavailable")
	require.Nil(t, s.PrepareResetCycle(ctx, a.ID, now.Add(3*time.Minute)))
	s.PrepareReset(ctx, a.ID)(now.Add(4 * time.Minute))
}

func TestQuotaPredictionResetResultClassification(t *testing.T) {
	for _, tc := range []struct {
		code    string
		windows int
		want    bool
	}{{"ok", 2, true}, {"success", 2, true}, {"failed", 2, false}, {"ok", 1, false}} {
		require.Equal(t, tc.want, quotaPredictionLongWindowReset(&OpenAIQuotaResetResult{Code: tc.code, WindowsReset: tc.windows}))
	}
	require.False(t, quotaPredictionLongWindowReset(nil))
}

// Concurrent operations must use independent document copies, like the JSON cache.
type predictionConcurrentCache struct {
	mu sync.Mutex
	predictionMemoryCache
}

func (c *predictionConcurrentCache) Get(ctx context.Context, id int64, scope string) (*QuotaPredictionDocument, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.predictionMemoryCache.Get(ctx, id, scope)
}

func (c *predictionConcurrentCache) Set(ctx context.Context, id int64, scope string, doc *QuotaPredictionDocument) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.predictionMemoryCache.Set(ctx, id, scope, doc)
}

type predictionBlockingReader struct {
	UsageLogRepository
	blocked atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (r *predictionBlockingReader) GetAccountUsagePredictionInterval(context.Context, int64, time.Time, time.Time) (*usagestats.AccountStats, error) {
	if r.blocked.CompareAndSwap(false, true) {
		close(r.entered)
		<-r.release
	}
	return &usagestats.AccountStats{Requests: 1}, nil
}

func TestQuotaPredictionConcurrentDocumentUpdates(t *testing.T) {
	for _, operation := range []string{"observe", "read", "prepare", "manual"} {
		t.Run(operation, func(t *testing.T) {
			ctx := context.Background()
			s, _, _, a, now, p := predictionFixture()
			cache := &predictionConcurrentCache{}
			s.cache = cache
			confirmedPrediction(s, a, p, now, true)
			doc, err := cache.Get(ctx, a.ID, "codex")
			require.NoError(t, err)
			old := *doc.Current
			prepared := &QuotaPredictionResetPreparation{CycleID: old.CycleID, Start: old.Start, ResetAt: old.ResetAt, WindowMinutes: old.WindowMinutes, Latest: old.Latest}
			reader := &predictionBlockingReader{entered: make(chan struct{}), release: make(chan struct{})}
			s.reader = reader
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(reader.release) }) }
			defer release()
			firstDone := make(chan struct{})
			go func() {
				defer close(firstDone)
				switch operation {
				case "read":
					s.Read(ctx, a, old.ResetAt, true)
				case "prepare":
					s.PrepareResetCycle(ctx, a.ID, now.Add(time.Minute))
				default:
					s.Observe(ctx, a, p, now.Add(time.Minute), now.Add(time.Minute), true)
				}
			}()
			select {
			case <-reader.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("first operation did not reach interval reader")
			}
			secondDone := make(chan struct{})
			at := now.Add(2 * time.Minute)
			nextEnd := old.ResetAt.Add(7 * 24 * time.Hour)
			next := &UsageProgress{WindowMinutes: p.WindowMinutes, ResetsAt: &nextEnd}
			go func() {
				defer close(secondDone)
				if operation == "manual" {
					s.CompleteReset(ctx, a.ID, prepared, at)
				} else {
					s.Observe(ctx, a, next, old.ResetAt.Add(time.Second), old.ResetAt.Add(time.Second), true)
				}
			}()
			// Updates to the same account/scope must wait for the active reader.
			select {
			case <-secondDone:
				t.Error("same-document update completed while its shard was locked")
			case <-time.After(100 * time.Millisecond):
			}
			release()
			for _, done := range []chan struct{}{firstDone, secondDone} {
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("document update deadlocked")
				}
			}
			doc, err = cache.Get(ctx, a.ID, "codex")
			require.NoError(t, err)
			require.NotNil(t, doc.Current)
			if operation == "manual" {
				require.Equal(t, at, doc.Current.ManualResetAt)
				require.Empty(t, s.pendingResets)
			} else {
				require.Equal(t, nextEnd, doc.Current.ResetAt)
				require.Len(t, doc.RecentResets, 1)
				require.Equal(t, old.CycleID, doc.RecentResets[0].CycleID)
			}
		})
	}
}

func TestQuotaPredictionDifferentDocumentShards(t *testing.T) {
	for _, dimension := range []string{"account", "scope"} {
		t.Run(dimension, func(t *testing.T) {
			ctx := context.Background()
			s, _, _, account, now, progress := predictionFixture()
			cache := &predictionConcurrentCache{}
			s.cache = cache
			s.Observe(ctx, account, progress, now, now, true)
			other := *account
			if dimension == "account" {
				// Deliberately choose a different shard: collisions may serialize.
				for i := 0; i < 1024; i++ {
					other.ID++
					if s.documentLock(other.ID, "codex") != s.documentLock(account.ID, "codex") {
						break
					}
				}
			} else {
				other.ParentAccountID = &account.ID
				other.QuotaDimension = QuotaDimensionSpark
			}
			require.NotSame(t, s.documentLock(account.ID, "codex"), s.documentLock(other.ID, quotaPredictionScope(&other)))
			reader := &predictionBlockingReader{entered: make(chan struct{}), release: make(chan struct{})}
			s.reader = reader
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(reader.release) }) }
			defer release()
			firstDone := make(chan struct{})
			go func() {
				defer close(firstDone)
				s.PrepareResetCycle(ctx, account.ID, now.Add(time.Minute))
			}()
			select {
			case <-reader.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("first operation did not reach interval reader")
			}
			secondDone := make(chan struct{})
			go func() {
				defer close(secondDone)
				s.Observe(ctx, &other, progress, now, now, true)
			}()
			select {
			case <-secondDone:
				// The observation must persist before the blocked DB call resumes.
				doc, err := cache.Get(ctx, other.ID, quotaPredictionScope(&other))
				require.NoError(t, err)
				require.NotNil(t, doc)
				require.NotNil(t, doc.Current)
			case <-time.After(5 * time.Second):
				t.Error("different document shard blocked behind an interval query")
			}
			release()
			for _, done := range []chan struct{}{firstDone, secondDone} {
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("document update deadlocked")
				}
			}
		})
	}
}

func TestQuotaPredictionDelayedSampleCorrectsNaturalArchive(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		lastOffset, sampleOffset, nowOffset time.Duration
		accept                              bool
	}{
		{"fresh_delayed", -3 * time.Minute, -time.Minute, time.Minute, true},
		{"fresh_delayed_low_usage", -3 * time.Minute, -time.Minute, time.Minute, true},
		{"out_of_order", -30 * time.Second, -time.Minute, time.Minute, false},
		{"same_sample_time", -time.Minute, -time.Minute, time.Minute, false},
		{"stale", -3 * time.Minute, -time.Minute, 5 * time.Minute, false},
		{"old_cycle", -3 * time.Minute, -time.Minute, time.Minute, false},
		{"legacy_archive", -3 * time.Minute, -time.Minute, time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, cache, _, a, _, p := predictionFixture()
			end := *p.ResetsAt
			last := end.Add(tc.lastOffset)
			confirmedPrediction(s, a, p, last, true)
			doc, err := cache.Get(ctx, a.ID, "codex")
			require.NoError(t, err)
			cycleID := doc.Current.CycleID
			s.Read(ctx, a, end, false)
			if tc.name == "legacy_archive" {
				doc, err = cache.Get(ctx, a.ID, "codex")
				require.NoError(t, err)
				doc.RecentResets[0].LastObservedAt = time.Time{}
				require.NoError(t, cache.Set(ctx, a.ID, "codex", doc))
			}
			boundary := end.Add(-2 * time.Minute)
			nextEnd := boundary.Add(7 * 24 * time.Hour)
			if tc.name == "old_cycle" {
				nextEnd = end
			}
			p.ResetsAt = &nextEnd
			p.Utilization = 10
			if tc.name == "fresh_delayed_low_usage" {
				p.Utilization = 1
			}
			v := s.Observe(ctx, a, p, end.Add(tc.sampleOffset), end.Add(tc.nowOffset), true)
			require.Len(t, v.RecentResets, 1)
			h := v.RecentResets[0]
			require.Equal(t, cycleID, h.CycleID)
			if tc.accept {
				if p.Utilization <= 1 {
					// Low usage still needs three fresh countdown samples.
					require.Equal(t, "natural", h.EndReason)
					v = confirmedPrediction(s, a, p, end.Add(19*time.Minute), true)
					h = v.RecentResets[0]
				}
				require.Equal(t, boundary, h.EndedAt)
				require.Equal(t, boundary, h.ResetTime)
				require.Equal(t, "external", h.EndReason)
				require.NotNil(t, h.Snapshot)
				require.Equal(t, boundary, h.Snapshot.SampleEnd)
				require.Equal(t, nextEnd, v.CurrentEnd)
				doc, err = cache.Get(ctx, a.ID, "codex")
				require.NoError(t, err)
				require.Equal(t, boundary, doc.RecentResets[0].EndedAt)
				// A replay from before the accepted new-cycle sample cannot
				// move either the current cycle or its corrected history.
				olderEnd := nextEnd.Add(-30 * time.Second)
				p.ResetsAt = &olderEnd
				replay := s.Observe(ctx, a, p, end.Add(-90*time.Second), end.Add(time.Minute), true)
				require.Equal(t, nextEnd, replay.CurrentEnd)
				require.Equal(t, boundary, replay.RecentResets[0].EndedAt)
			} else {
				require.Equal(t, end, h.EndedAt)
				require.Equal(t, "natural", h.EndReason)
				require.True(t, v.CurrentEnd.IsZero())
			}
		})
	}
}
