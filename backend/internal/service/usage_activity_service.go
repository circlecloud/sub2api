package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"golang.org/x/sync/singleflight"
)

const (
	usageActivityDays        = 365
	usageActivityHistoryDays = usageActivityDays - 1
	usageActivityFillTimeout = 30 * time.Second
)

var (
	ErrUsageActivityCacheMiss    = errors.New("usage activity cache miss")
	ErrUsageActivityCacheCorrupt = errors.New("usage activity cache corrupt")
)

type UserUsageActivityRepository interface {
	GetUserDailyActivity(ctx context.Context, userID int64, timezoneName string, start, end time.Time) ([]usagestats.UserDailyActivity, error)
}

type UsageActivityCoverage struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type UsageActivitySnapshot struct {
	Coverage UsageActivityCoverage          `json:"coverage"`
	Items    []usagestats.UserDailyActivity `json:"items"`
}

type UserUsageActivityCache interface {
	GetUsageActivitySnapshot(ctx context.Context, weekStart string, userID int64, timezoneName string) (*UsageActivitySnapshot, error)
	SetUsageActivitySnapshot(ctx context.Context, weekStart string, userID int64, timezoneName string, snapshot *UsageActivitySnapshot) error
}

type UsageActivityResponse struct {
	Items     []usagestats.UserDailyActivity `json:"items"`
	StartDate string                         `json:"start_date"`
	EndDate   string                         `json:"end_date"`
	Timezone  string                         `json:"timezone"`
}

type UsageActivityService struct {
	repo        UserUsageActivityRepository
	cache       UserUsageActivityCache
	clock       func() time.Time
	fillTimeout time.Duration
	fillGroup   singleflight.Group
}

func NewUsageActivityService(repo UserUsageActivityRepository, cache UserUsageActivityCache) *UsageActivityService {
	return &UsageActivityService{
		repo:        repo,
		cache:       cache,
		clock:       time.Now,
		fillTimeout: usageActivityFillTimeout,
	}
}

func (s *UsageActivityService) GetDashboardActivity(ctx context.Context, userID int64, timezoneName string) (*UsageActivityResponse, error) {
	if s == nil || s.repo == nil {
		return nil, fmt.Errorf("usage activity service not ready")
	}
	loc, normalizedTimezone, err := loadUsageActivityLocation(timezoneName)
	if err != nil {
		return nil, err
	}
	now := s.clock().In(loc)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	historyStart := todayStart.AddDate(0, 0, -usageActivityHistoryDays)
	weekStart := localSunday(todayStart).Format(time.DateOnly)

	type todayResult struct {
		items []usagestats.UserDailyActivity
		err   error
	}
	todayCh := make(chan todayResult, 1)
	go func() {
		items, queryErr := s.repo.GetUserDailyActivity(ctx, userID, normalizedTimezone, todayStart, now)
		todayCh <- todayResult{items: items, err: queryErr}
	}()

	history, historyErr := s.getHistory(ctx, weekStart, userID, normalizedTimezone, loc, historyStart, todayStart)
	if historyErr != nil {
		return nil, historyErr
	}
	var today todayResult
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case today = <-todayCh:
	}
	if today.err != nil {
		return nil, today.err
	}

	all := make(map[string]usagestats.UserDailyActivity, usageActivityDays)
	for _, item := range history {
		all[item.Date] = item
	}
	for _, item := range today.items {
		all[item.Date] = item
	}
	items := filledActivityItems(historyStart, todayStart.AddDate(0, 0, 1), all)
	return &UsageActivityResponse{
		Items:     items,
		StartDate: historyStart.Format(time.DateOnly),
		EndDate:   todayStart.Format(time.DateOnly),
		Timezone:  normalizedTimezone,
	}, nil
}

func loadUsageActivityLocation(timezoneName string) (*time.Location, string, error) {
	if timezoneName == "" {
		name := time.Local.String()
		if name == "Local" {
			name = "UTC"
		}
		loc, err := time.LoadLocation(name)
		return loc, name, err
	}
	if timezoneName == "Local" {
		return nil, "", fmt.Errorf("invalid timezone: Local")
	}
	loc, err := time.LoadLocation(timezoneName)
	if err != nil {
		return nil, "", fmt.Errorf("invalid timezone: %w", err)
	}
	return loc, timezoneName, nil
}

func localSunday(day time.Time) time.Time {
	return day.AddDate(0, 0, -int(day.Weekday()))
}

func (s *UsageActivityService) getHistory(ctx context.Context, weekStart string, userID int64, timezoneName string, loc *time.Location, start, end time.Time) ([]usagestats.UserDailyActivity, error) {
	if !end.After(start) {
		return []usagestats.UserDailyActivity{}, nil
	}
	if s.cache == nil {
		return s.queryFilledRange(ctx, userID, timezoneName, start, end)
	}

	snapshot, _ := s.cache.GetUsageActivitySnapshot(ctx, weekStart, userID, timezoneName)
	if items, ok := completeSnapshotRange(snapshot, loc, start, end); ok {
		return items, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	key := fmt.Sprintf("%s:%d:%s:%s:%s", weekStart, userID, timezoneName, start.Format(time.DateOnly), end.Format(time.DateOnly))
	resultCh := s.fillGroup.DoChan(key, func() (any, error) {
		fillCtx, cancel := context.WithTimeout(context.Background(), s.fillTimeout)
		defer cancel()
		return s.fillHistory(fillCtx, weekStart, userID, timezoneName, loc, start, end, snapshot)
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-resultCh:
		if result.Err != nil {
			return nil, result.Err
		}
		return result.Val.([]usagestats.UserDailyActivity), nil
	}
}

func (s *UsageActivityService) fillHistory(ctx context.Context, weekStart string, userID int64, timezoneName string, loc *time.Location, start, end time.Time, snapshot *UsageActivitySnapshot) ([]usagestats.UserDailyActivity, error) {
	items, err := s.queryMissingHistory(ctx, userID, timezoneName, loc, start, end, snapshot)
	if err != nil {
		return nil, err
	}
	newSnapshot := &UsageActivitySnapshot{
		Coverage: UsageActivityCoverage{
			Start: start.Format(time.DateOnly),
			End:   end.Format(time.DateOnly),
		},
		Items: items,
	}
	if err := s.cache.SetUsageActivitySnapshot(ctx, weekStart, userID, timezoneName, newSnapshot); err != nil {
		slog.Warn("usage activity snapshot write failed", "user_id", userID, "timezone", timezoneName, "error", err)
	}
	return items, nil
}

func (s *UsageActivityService) queryMissingHistory(ctx context.Context, userID int64, timezoneName string, loc *time.Location, start, end time.Time, snapshot *UsageActivitySnapshot) ([]usagestats.UserDailyActivity, error) {
	known := snapshotItemMap(snapshot, loc)
	for _, interval := range missingActivityRanges(start, end, known) {
		queried, err := s.queryFilledRange(ctx, userID, timezoneName, interval.start, interval.end)
		if err != nil {
			return nil, err
		}
		for _, item := range queried {
			known[item.Date] = item
		}
	}
	return filledActivityItems(start, end, known), nil
}

func (s *UsageActivityService) queryFilledRange(ctx context.Context, userID int64, timezoneName string, start, end time.Time) ([]usagestats.UserDailyActivity, error) {
	items, err := s.repo.GetUserDailyActivity(ctx, userID, timezoneName, start, end)
	if err != nil {
		return nil, err
	}
	byDate := make(map[string]usagestats.UserDailyActivity, len(items))
	for _, item := range items {
		byDate[item.Date] = item
	}
	return filledActivityItems(start, end, byDate), nil
}

type activityRange struct {
	start time.Time
	end   time.Time
}

func missingActivityRanges(start, end time.Time, known map[string]usagestats.UserDailyActivity) []activityRange {
	var ranges []activityRange
	var open *time.Time
	for day := start; day.Before(end); day = day.AddDate(0, 0, 1) {
		_, exists := known[day.Format(time.DateOnly)]
		if !exists && open == nil {
			copy := day
			open = &copy
		}
		if exists && open != nil {
			ranges = append(ranges, activityRange{start: *open, end: day})
			open = nil
		}
	}
	if open != nil {
		ranges = append(ranges, activityRange{start: *open, end: end})
	}
	return ranges
}

func completeSnapshotRange(snapshot *UsageActivitySnapshot, loc *time.Location, start, end time.Time) ([]usagestats.UserDailyActivity, bool) {
	if snapshot == nil {
		return nil, false
	}
	coveredStart, startErr := time.ParseInLocation(time.DateOnly, snapshot.Coverage.Start, loc)
	coveredEnd, endErr := time.ParseInLocation(time.DateOnly, snapshot.Coverage.End, loc)
	if startErr != nil || endErr != nil || coveredStart.After(start) || coveredEnd.Before(end) {
		return nil, false
	}
	known := snapshotItemMap(snapshot, loc)
	if len(missingActivityRanges(start, end, known)) != 0 {
		return nil, false
	}
	return filledActivityItems(start, end, known), true
}

func snapshotItemMap(snapshot *UsageActivitySnapshot, loc *time.Location) map[string]usagestats.UserDailyActivity {
	known := make(map[string]usagestats.UserDailyActivity)
	if snapshot == nil {
		return known
	}
	for _, item := range snapshot.Items {
		if parsed, err := time.ParseInLocation(time.DateOnly, item.Date, loc); err == nil && parsed.Format(time.DateOnly) == item.Date {
			known[item.Date] = item
		}
	}
	return known
}

func filledActivityItems(start, end time.Time, known map[string]usagestats.UserDailyActivity) []usagestats.UserDailyActivity {
	items := make([]usagestats.UserDailyActivity, 0, usageActivityDays)
	for day := start; day.Before(end); day = day.AddDate(0, 0, 1) {
		date := day.Format(time.DateOnly)
		item, ok := known[date]
		if !ok {
			item = usagestats.UserDailyActivity{Date: date}
		}
		items = append(items, item)
	}
	return items
}
