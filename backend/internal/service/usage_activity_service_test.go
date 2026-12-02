package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type activityRepoCall struct {
	userID   int64
	timezone string
	start    time.Time
	end      time.Time
}

type activityRepoStub struct {
	mu            sync.Mutex
	calls         []activityRepoCall
	active        int
	maxActive     int
	delay         time.Duration
	started       chan activityRepoCall
	release       chan struct{}
	resultForCall func(activityRepoCall) ([]usagestats.UserDailyActivity, error)
}

func (s *activityRepoStub) GetUserDailyActivity(ctx context.Context, userID int64, timezoneName string, start, end time.Time) ([]usagestats.UserDailyActivity, error) {
	call := activityRepoCall{userID: userID, timezone: timezoneName, start: start, end: end}
	s.mu.Lock()
	s.calls = append(s.calls, call)
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active--
		s.mu.Unlock()
	}()
	if s.started != nil {
		select {
		case s.started <- call:
		default:
		}
	}
	if s.delay > 0 {
		timer := time.NewTimer(s.delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	if s.release != nil && start.Before(end) && start.Hour() == 0 && end.Hour() == 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.release:
		}
	}
	if s.resultForCall != nil {
		return s.resultForCall(call)
	}
	return nil, nil
}

func (s *activityRepoStub) snapshotCalls() ([]activityRepoCall, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]activityRepoCall(nil), s.calls...), s.maxActive
}

type activityCacheStub struct {
	mu                sync.Mutex
	snapshot          *UsageActivitySnapshot
	snapshotWeekStart string
	getErr            error
	setErr            error
	getCalls          int
	setCalls          int
	getWeekStarts     []string
	setWeekStarts     []string
	setContextErr     error
	setNotify         chan struct{}
}

func (s *activityCacheStub) GetUsageActivitySnapshot(_ context.Context, weekStart string, _ int64, _ string) (*UsageActivitySnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getCalls++
	s.getWeekStarts = append(s.getWeekStarts, weekStart)
	if s.getErr != nil {
		return nil, s.getErr
	}
	if s.snapshot == nil || (s.snapshotWeekStart != "" && s.snapshotWeekStart != weekStart) {
		return nil, ErrUsageActivityCacheMiss
	}
	return cloneActivitySnapshot(s.snapshot), nil
}

func (s *activityCacheStub) SetUsageActivitySnapshot(ctx context.Context, weekStart string, _ int64, _ string, snapshot *UsageActivitySnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setCalls++
	s.setWeekStarts = append(s.setWeekStarts, weekStart)
	s.setContextErr = ctx.Err()
	if s.setErr != nil {
		return s.setErr
	}
	s.snapshot = cloneActivitySnapshot(snapshot)
	s.snapshotWeekStart = weekStart
	if s.setNotify != nil {
		select {
		case s.setNotify <- struct{}{}:
		default:
		}
	}
	return nil
}

func cloneActivitySnapshot(snapshot *UsageActivitySnapshot) *UsageActivitySnapshot {
	if snapshot == nil {
		return nil
	}
	clone := *snapshot
	clone.Items = append([]usagestats.UserDailyActivity(nil), snapshot.Items...)
	return &clone
}

func fixedActivityNow() time.Time {
	loc, _ := time.LoadLocation("America/New_York")
	return time.Date(2026, 9, 3, 15, 30, 0, 0, loc)
}

func historicalSnapshot(t *testing.T, now time.Time, timezoneName string) *UsageActivitySnapshot {
	t.Helper()
	loc, err := time.LoadLocation(timezoneName)
	require.NoError(t, err)
	today := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), 0, 0, 0, 0, loc)
	start := today.AddDate(0, 0, -usageActivityHistoryDays)
	return &UsageActivitySnapshot{
		Coverage: UsageActivityCoverage{Start: start.Format(time.DateOnly), End: today.Format(time.DateOnly)},
		Items:    filledActivityItems(start, today, nil),
	}
}

func TestUsageActivityServiceCacheMissQueriesHistoryAndTodayInParallel(t *testing.T) {
	now := fixedActivityNow()
	repo := &activityRepoStub{delay: 40 * time.Millisecond, resultForCall: func(call activityRepoCall) ([]usagestats.UserDailyActivity, error) {
		return []usagestats.UserDailyActivity{{Date: call.start.Format(time.DateOnly), Requests: 1}}, nil
	}}
	cache := &activityCacheStub{}
	svc := NewUsageActivityService(repo, cache)
	svc.clock = func() time.Time { return now }

	got, err := svc.GetDashboardActivity(context.Background(), 42, "America/New_York")
	require.NoError(t, err)
	require.Len(t, got.Items, 365)
	require.Equal(t, "2025-09-04", got.StartDate)
	require.Equal(t, "2026-09-03", got.EndDate)
	calls, maxActive := repo.snapshotCalls()
	require.Len(t, calls, 2)
	require.Equal(t, 2, maxActive)
	require.Equal(t, 1, cache.getCalls)
	require.Equal(t, []string{"2026-08-30"}, cache.getWeekStarts)
	require.Equal(t, 1, cache.setCalls)
	require.Equal(t, "2026-08-30", cache.setWeekStarts[0])
	require.Len(t, cache.snapshot.Items, 364)
}

func TestUsageActivityServiceCacheHitOnlyQueriesToday(t *testing.T) {
	now := fixedActivityNow()
	cache := &activityCacheStub{snapshot: historicalSnapshot(t, now, "America/New_York")}
	repo := &activityRepoStub{resultForCall: func(call activityRepoCall) ([]usagestats.UserDailyActivity, error) {
		return []usagestats.UserDailyActivity{{Date: call.start.Format(time.DateOnly), Requests: 3}}, nil
	}}
	svc := NewUsageActivityService(repo, cache)
	svc.clock = func() time.Time { return now }

	got, err := svc.GetDashboardActivity(context.Background(), 7, "America/New_York")
	require.NoError(t, err)
	calls, _ := repo.snapshotCalls()
	require.Len(t, calls, 1)
	require.Equal(t, "2026-09-03", calls[0].start.Format(time.DateOnly))
	require.Equal(t, int64(3), got.Items[364].Requests)
	require.Equal(t, 1, cache.getCalls)
	require.Equal(t, []string{"2026-08-30"}, cache.getWeekStarts)
	require.Zero(t, cache.setCalls)
}

func TestUsageActivityServiceSameWeekCrossDayOnlyBackfillsClosedDay(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	todayStart := time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC)
	previousToday := todayStart.AddDate(0, 0, -1)
	previousStart := previousToday.AddDate(0, 0, -usageActivityHistoryDays)
	cache := &activityCacheStub{snapshot: &UsageActivitySnapshot{
		Coverage: UsageActivityCoverage{Start: previousStart.Format(time.DateOnly), End: previousToday.Format(time.DateOnly)},
		Items:    filledActivityItems(previousStart, previousToday, nil),
	}}
	repo := &activityRepoStub{}
	svc := NewUsageActivityService(repo, cache)
	svc.clock = func() time.Time { return now }

	_, err := svc.GetDashboardActivity(context.Background(), 8, "UTC")
	require.NoError(t, err)
	calls, _ := repo.snapshotCalls()
	require.Len(t, calls, 2)
	require.Contains(t, calls, activityRepoCall{userID: 8, timezone: "UTC", start: previousToday, end: todayStart})
	require.Equal(t, 1, cache.getCalls)
	require.Equal(t, []string{"2026-08-30"}, cache.getWeekStarts)
	require.Equal(t, "2026-08-30", cache.setWeekStarts[0])
	require.Equal(t, "2025-09-04", cache.snapshot.Coverage.Start)
	require.Equal(t, "2026-09-03", cache.snapshot.Coverage.End)
	require.Len(t, cache.snapshot.Items, 364)
}

func TestUsageActivityServiceNewWeekUsesNewKeyAndRebuilds(t *testing.T) {
	now := time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC)
	cache := &activityCacheStub{
		snapshot:          historicalSnapshot(t, now.AddDate(0, 0, -1), "UTC"),
		snapshotWeekStart: "2026-08-30",
	}
	repo := &activityRepoStub{}
	svc := NewUsageActivityService(repo, cache)
	svc.clock = func() time.Time { return now }

	_, err := svc.GetDashboardActivity(context.Background(), 9, "UTC")
	require.NoError(t, err)
	require.Equal(t, 1, cache.getCalls)
	require.Equal(t, []string{"2026-09-06"}, cache.getWeekStarts)
	require.Equal(t, "2026-09-06", cache.snapshotWeekStart)
	require.Equal(t, []string{"2026-09-06"}, cache.setWeekStarts)
	calls, _ := repo.snapshotCalls()
	require.Len(t, calls, 2)
}

func TestUsageActivityServiceRedisFailureFallsBackToDatabase(t *testing.T) {
	now := fixedActivityNow()
	cache := &activityCacheStub{getErr: errors.New("redis unavailable")}
	repo := &activityRepoStub{}
	svc := NewUsageActivityService(repo, cache)
	svc.clock = func() time.Time { return now }

	got, err := svc.GetDashboardActivity(context.Background(), 10, "America/New_York")
	require.NoError(t, err)
	require.Len(t, got.Items, 365)
	require.Equal(t, 1, cache.getCalls)
	require.Equal(t, []string{"2026-08-30"}, cache.getWeekStarts)
	require.Equal(t, 1, cache.setCalls)
	calls, _ := repo.snapshotCalls()
	require.Len(t, calls, 2)
}

func TestUsageActivityServiceCacheWriteFailureDoesNotAffectResponse(t *testing.T) {
	now := fixedActivityNow()
	cache := &activityCacheStub{setErr: errors.New("write failed")}
	repo := &activityRepoStub{}
	svc := NewUsageActivityService(repo, cache)
	svc.clock = func() time.Time { return now }

	got, err := svc.GetDashboardActivity(context.Background(), 10, "America/New_York")
	require.NoError(t, err)
	require.Len(t, got.Items, 365)
	require.Equal(t, 1, cache.setCalls)
}

func TestUsageActivityServiceUsesNaturalDaysAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	now := time.Date(2026, 3, 8, 12, 0, 0, 0, loc)
	repo := &activityRepoStub{}
	svc := NewUsageActivityService(repo, nil)
	svc.clock = func() time.Time { return now }

	got, err := svc.GetDashboardActivity(context.Background(), 11, "America/New_York")
	require.NoError(t, err)
	require.Len(t, got.Items, 365)
	calls, _ := repo.snapshotCalls()
	require.Len(t, calls, 2)
	var today activityRepoCall
	for _, call := range calls {
		if call.start.Format(time.DateOnly) == "2026-03-08" {
			today = call
		}
	}
	require.Equal(t, time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC), today.start.UTC())
	require.Equal(t, time.Date(2026, 3, 8, 16, 0, 0, 0, time.UTC), today.end.UTC())
}

func TestUsageActivityServiceSingleflightUsesIndependentFillContext(t *testing.T) {
	now := fixedActivityNow()
	repo := &activityRepoStub{started: make(chan activityRepoCall, 4), release: make(chan struct{})}
	cache := &activityCacheStub{}
	svc := NewUsageActivityService(repo, cache)
	svc.clock = func() time.Time { return now }
	svc.fillTimeout = time.Second

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderResult := make(chan error, 1)
	go func() {
		_, err := svc.GetDashboardActivity(leaderCtx, 12, "America/New_York")
		leaderResult <- err
	}()
	for {
		call := <-repo.started
		if call.start.Format(time.DateOnly) != "2026-09-03" {
			break
		}
	}

	waiterResult := make(chan error, 1)
	go func() {
		_, err := svc.GetDashboardActivity(context.Background(), 12, "America/New_York")
		waiterResult <- err
	}()
	cancelLeader()
	require.ErrorIs(t, <-leaderResult, context.Canceled)
	close(repo.release)
	require.NoError(t, <-waiterResult)

	calls, _ := repo.snapshotCalls()
	historyCalls := 0
	for _, call := range calls {
		if call.start.Format(time.DateOnly) != "2026-09-03" {
			historyCalls++
		}
	}
	require.Equal(t, 1, historyCalls)
	require.Equal(t, 2, cache.getCalls)
	require.Equal(t, []string{"2026-08-30", "2026-08-30"}, cache.getWeekStarts)
	require.Equal(t, 1, cache.setCalls)
	require.NoError(t, cache.setContextErr)
}

func TestUsageActivityServiceFillTimeoutIsEnforced(t *testing.T) {
	now := fixedActivityNow()
	repo := &activityRepoStub{release: make(chan struct{})}
	svc := NewUsageActivityService(repo, &activityCacheStub{})
	svc.clock = func() time.Time { return now }
	svc.fillTimeout = 15 * time.Millisecond

	_, err := svc.GetDashboardActivity(context.Background(), 13, "America/New_York")
	require.ErrorIs(t, err, context.DeadlineExceeded)
}
