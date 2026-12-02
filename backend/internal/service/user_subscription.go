package service

import (
	"sort"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
)

const subscriptionDayDuration = 24 * time.Hour

type UserSubscription struct {
	ID      int64
	UserID  int64
	GroupID int64

	StartsAt  time.Time
	ExpiresAt time.Time
	Status    string

	DailyWindowStart   *time.Time
	WeeklyWindowStart  *time.Time
	MonthlyWindowStart *time.Time

	DailyUsageUSD   float64
	WeeklyUsageUSD  float64
	MonthlyUsageUSD float64

	AssignedBy *int64
	AssignedAt time.Time
	Notes      string

	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt *time.Time

	User           *User
	Group          *Group
	AssignedByUser *User
}

func (s *UserSubscription) IsActive() bool {
	return s.Status == SubscriptionStatusActive && time.Now().Before(s.ExpiresAt)
}

func (s *UserSubscription) IsExpired() bool {
	return time.Now().After(s.ExpiresAt)
}

func (s *UserSubscription) DaysRemaining() int {
	return s.daysRemainingAt(time.Now())
}

func (s *UserSubscription) daysRemainingAt(now time.Time) int {
	remaining := s.ExpiresAt.Sub(now)
	if remaining <= 0 {
		return 0
	}

	days := int(remaining / subscriptionDayDuration)
	if remaining%subscriptionDayDuration != 0 {
		days++
	}
	return days
}

func (s *UserSubscription) IsWindowActivated() bool {
	return s.DailyWindowStart != nil || s.WeeklyWindowStart != nil || s.MonthlyWindowStart != nil
}

func (s *UserSubscription) EffectiveDailyUsageUSD() float64 {
	if s == nil || s.DailyWindowStart == nil {
		return 0
	}
	return s.DailyUsageUSD
}

func (s *UserSubscription) EffectiveWeeklyUsageUSD() float64 {
	if s == nil || s.WeeklyWindowStart == nil {
		return 0
	}
	return s.WeeklyUsageUSD
}

func (s *UserSubscription) EffectiveMonthlyUsageUSD() float64 {
	if s == nil || s.MonthlyWindowStart == nil {
		return 0
	}
	return s.MonthlyUsageUSD
}

func (s *UserSubscription) HasOneTimeDailyQuota() bool {
	if s == nil || s.StartsAt.IsZero() || s.ExpiresAt.IsZero() {
		return false
	}
	return !s.ExpiresAt.After(s.StartsAt.AddDate(0, 0, 1))
}

func (s *UserSubscription) NeedsDailyReset() bool {
	return s.NeedsDailyResetAt(time.Now())
}

func (s *UserSubscription) NeedsDailyResetAt(now time.Time) bool {
	_, ok := s.automaticDailyWindowStartAt(now)
	return ok
}

func (s *UserSubscription) NeedsWeeklyReset() bool { return s.NeedsWeeklyResetAt(time.Now()) }
func (s *UserSubscription) NeedsWeeklyResetAt(now time.Time) bool {
	_, ok := s.automaticWeeklyWindowStartAt(now)
	return ok
}
func (s *UserSubscription) NeedsMonthlyReset() bool { return s.NeedsMonthlyResetAt(time.Now()) }
func (s *UserSubscription) NeedsMonthlyResetAt(now time.Time) bool {
	_, ok := s.automaticMonthlyWindowStartAt(now)
	return ok
}

func (s *UserSubscription) resetType() domain.SubscriptionResetType {
	if s != nil && s.Group != nil {
		return s.Group.SubscriptionResetType()
	}
	return domain.SubscriptionResetTypeRequest
}

func (s *UserSubscription) canAutomaticallyResetDailyAt(now time.Time) bool {
	_, ok := s.automaticDailyWindowStartAt(now)
	return ok
}

func (s *UserSubscription) automaticDailyWindowStartAt(now time.Time) (time.Time, bool) {
	if s.DailyWindowStart == nil || s.HasOneTimeDailyQuota() {
		return time.Time{}, false
	}
	switch s.resetType() {
	case domain.SubscriptionResetTypeCalendar:
		return s.calendarWindowStartAt(s.DailyWindowStart, timezone.StartOfDay(now), now)
	case domain.SubscriptionResetTypePurchase:
		return s.purchaseWindowStartAt(s.DailyWindowStart, 1, now)
	default:
		return s.automaticWindowStartAt(s.DailyWindowStart, 24*time.Hour, now)
	}
}

func (s *UserSubscription) automaticWeeklyWindowStartAt(now time.Time) (time.Time, bool) {
	switch s.resetType() {
	case domain.SubscriptionResetTypeCalendar:
		return s.calendarWindowStartAt(s.WeeklyWindowStart, timezone.StartOfWeek(now), now)
	case domain.SubscriptionResetTypePurchase:
		return s.purchaseWindowStartAt(s.WeeklyWindowStart, 7, now)
	default:
		return s.automaticWindowStartAt(s.WeeklyWindowStart, 7*24*time.Hour, now)
	}
}

func (s *UserSubscription) automaticMonthlyWindowStartAt(now time.Time) (time.Time, bool) {
	switch s.resetType() {
	case domain.SubscriptionResetTypeCalendar:
		return s.calendarWindowStartAt(s.MonthlyWindowStart, timezone.StartOfMonth(now), now)
	case domain.SubscriptionResetTypePurchase:
		return s.purchaseWindowStartAt(s.MonthlyWindowStart, 30, now)
	default:
		return s.automaticWindowStartAt(s.MonthlyWindowStart, 30*24*time.Hour, now)
	}
}

func (s *UserSubscription) canAutomaticallyResetWeeklyAt(now time.Time) bool {
	_, ok := s.automaticWeeklyWindowStartAt(now)
	return ok
}
func (s *UserSubscription) canAutomaticallyResetMonthlyAt(now time.Time) bool {
	_, ok := s.automaticMonthlyWindowStartAt(now)
	return ok
}

func (s *UserSubscription) calendarWindowStartAt(previous *time.Time, current, now time.Time) (time.Time, bool) {
	if previous == nil || !now.Before(s.ExpiresAt) || !current.After(*previous) || !current.Before(s.ExpiresAt) {
		return time.Time{}, false
	}
	return current, true
}

// purchaseWindowStartAt advances purchase-anchored windows by local calendar
// days so every boundary remains at 00:00 in the configured timezone, including
// across daylight-saving transitions.
func (s *UserSubscription) purchaseWindowStartAt(previous *time.Time, periodDays int, now time.Time) (time.Time, bool) {
	if previous == nil || periodDays <= 0 || !now.Before(s.ExpiresAt) {
		return time.Time{}, false
	}
	anchor := timezone.StartOfDay(*previous)
	next := anchor.AddDate(0, 0, periodDays)
	if now.Before(next) || !next.Before(s.ExpiresAt) {
		return time.Time{}, false
	}

	loc := timezone.Location()
	localAnchor := anchor.In(loc)
	localNow := now.In(loc)
	anchorDate := time.Date(localAnchor.Year(), localAnchor.Month(), localAnchor.Day(), 0, 0, 0, 0, time.UTC)
	nowDate := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.UTC)
	periods := int(nowDate.Sub(anchorDate)/(24*time.Hour)) / periodDays
	candidate := anchor.AddDate(0, 0, periods*periodDays)
	if candidate.After(now) {
		candidate = anchor.AddDate(0, 0, (periods-1)*periodDays)
	}
	if !candidate.After(*previous) || !candidate.Before(s.ExpiresAt) {
		return time.Time{}, false
	}
	return candidate, true
}

// windowResetAnchor 返回 request 模式周/月窗口实际推进所依据的锚点。
// 早期订阅把首个窗口初始化在开通日零点；只有这个初始值是无歧义的，之后出现的
// 零点锚点可能来自手动重置，必须保持权威。
// 自动推进（automaticWindowStartAt）与对外展示的重置时间（WeeklyResetTime/
// MonthlyResetTime）必须共用这一修正，否则仪表盘显示的重置时间会早于窗口实际
// 滚动的时间。
func (s *UserSubscription) windowResetAnchor(previous time.Time) time.Time {
	legacyAnchor := startOfDay(s.StartsAt)
	if legacyAnchor.Before(s.StartsAt) && previous.Equal(legacyAnchor) {
		return s.StartsAt
	}
	return previous
}

// automaticWindowStartAt advances request-anchored rolling windows without
// crossing subscription expiry, so a final partial period cannot grant quota.
func (s *UserSubscription) automaticWindowStartAt(previous *time.Time, period time.Duration, now time.Time) (time.Time, bool) {
	if previous == nil || !now.Before(s.ExpiresAt) {
		return time.Time{}, false
	}
	anchor := s.windowResetAnchor(*previous)
	next := anchor.Add(period)
	if now.Before(next) || !next.Before(s.ExpiresAt) {
		return time.Time{}, false
	}
	periods := now.Sub(anchor) / period
	lastPeriodBeforeExpiry := (s.ExpiresAt.Sub(anchor) - 1) / period
	if periods > lastPeriodBeforeExpiry {
		periods = lastPeriodBeforeExpiry
	}
	return anchor.Add(periods * period), true
}

func (s *UserSubscription) cappedResetTime(t time.Time) *time.Time {
	if !s.ExpiresAt.IsZero() && s.ExpiresAt.Before(t) {
		t = s.ExpiresAt
	}
	return &t
}

func (s *UserSubscription) DailyResetTime() *time.Time {
	if s.DailyWindowStart == nil {
		return nil
	}
	if s.HasOneTimeDailyQuota() {
		t := s.ExpiresAt
		return &t
	}
	var t time.Time
	switch s.resetType() {
	case domain.SubscriptionResetTypeCalendar, domain.SubscriptionResetTypePurchase:
		t = timezone.StartOfDay(*s.DailyWindowStart).AddDate(0, 0, 1)
	default:
		t = s.DailyWindowStart.Add(24 * time.Hour)
	}
	return s.cappedResetTime(t)
}

func (s *UserSubscription) WeeklyResetTime() *time.Time {
	if s.WeeklyWindowStart == nil {
		return nil
	}
	var t time.Time
	switch s.resetType() {
	case domain.SubscriptionResetTypeCalendar:
		t = timezone.StartOfWeek(*s.WeeklyWindowStart).AddDate(0, 0, 7)
	case domain.SubscriptionResetTypePurchase:
		t = timezone.StartOfDay(*s.WeeklyWindowStart).AddDate(0, 0, 7)
	default:
		t = s.windowResetAnchor(*s.WeeklyWindowStart).Add(7 * 24 * time.Hour)
	}
	return s.cappedResetTime(t)
}

func (s *UserSubscription) MonthlyResetTime() *time.Time {
	if s.MonthlyWindowStart == nil {
		return nil
	}
	var t time.Time
	switch s.resetType() {
	case domain.SubscriptionResetTypeCalendar:
		t = timezone.StartOfMonth(*s.MonthlyWindowStart).AddDate(0, 1, 0)
	case domain.SubscriptionResetTypePurchase:
		t = timezone.StartOfDay(*s.MonthlyWindowStart).AddDate(0, 0, 30)
	default:
		t = s.windowResetAnchor(*s.MonthlyWindowStart).Add(30 * 24 * time.Hour)
	}
	return s.cappedResetTime(t)
}

func (s *UserSubscription) CheckDailyLimit(group *Group, additionalCost float64) bool {
	if !group.HasDailyLimit() {
		return true
	}
	return s.DailyUsageUSD < *group.DailyLimitUSD
}

func (s *UserSubscription) CheckWeeklyLimit(group *Group, additionalCost float64) bool {
	if !group.HasWeeklyLimit() {
		return true
	}
	return s.WeeklyUsageUSD < *group.WeeklyLimitUSD
}

func (s *UserSubscription) CheckMonthlyLimit(group *Group, additionalCost float64) bool {
	if !group.HasMonthlyLimit() {
		return true
	}
	return s.MonthlyUsageUSD < *group.MonthlyLimitUSD
}

// PrepareBillingWindows applies the same original-group reset rules in memory.
// Settlement persists these fields while holding the subscription row lock.
func (s *UserSubscription) PrepareBillingWindows(now time.Time) {
	if s == nil {
		return
	}
	daily, weekly, monthly := subscriptionWindowStarts(s.Group, now)
	if s.DailyWindowStart == nil {
		s.DailyWindowStart, s.DailyUsageUSD = &daily, 0
	} else if next, ok := s.automaticDailyWindowStartAt(now); ok {
		s.DailyWindowStart, s.DailyUsageUSD = &next, 0
	}
	if s.WeeklyWindowStart == nil {
		s.WeeklyWindowStart, s.WeeklyUsageUSD = &weekly, 0
	} else if next, ok := s.automaticWeeklyWindowStartAt(now); ok {
		s.WeeklyWindowStart, s.WeeklyUsageUSD = &next, 0
	}
	if s.MonthlyWindowStart == nil {
		s.MonthlyWindowStart, s.MonthlyUsageUSD = &monthly, 0
	} else if next, ok := s.automaticMonthlyWindowStartAt(now); ok {
		s.MonthlyWindowStart, s.MonthlyUsageUSD = &next, 0
	}
}

// NextBillingReset returns the next enabled quota reset, not the last reset.
func (s *UserSubscription) NextBillingReset() *time.Time {
	if s == nil || s.Group == nil {
		return nil
	}
	var next *time.Time
	for _, period := range []struct {
		enabled bool
		reset   *time.Time
	}{
		{s.Group.HasDailyLimit(), s.DailyResetTime()},
		{s.Group.HasWeeklyLimit(), s.WeeklyResetTime()},
		{s.Group.HasMonthlyLimit(), s.MonthlyResetTime()},
	} {
		if period.enabled && period.reset != nil && (next == nil || period.reset.Before(*next)) {
			next = period.reset
		}
	}
	return next
}

func SortBillingSubscriptions(subs []*UserSubscription) {
	sort.SliceStable(subs, func(i, j int) bool {
		a, b := subs[i], subs[j]
		if !a.ExpiresAt.Equal(b.ExpiresAt) {
			return a.ExpiresAt.Before(b.ExpiresAt)
		}
		ar, br := a.NextBillingReset(), b.NextBillingReset()
		if ar == nil && br != nil {
			return false
		}
		if ar != nil && br == nil {
			return true
		}
		if ar != nil && br != nil && !ar.Equal(*br) {
			return ar.Before(*br)
		}
		return a.ID < b.ID
	})
}

func (s *UserSubscription) CheckAllLimits(group *Group, additionalCost float64) (daily, weekly, monthly bool) {
	daily = s.CheckDailyLimit(group, additionalCost)
	weekly = s.CheckWeeklyLimit(group, additionalCost)
	monthly = s.CheckMonthlyLimit(group, additionalCost)
	return
}
