package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/stretchr/testify/require"
)

func resetTypeGroup(resetType domain.SubscriptionResetType) *Group {
	concurrency := 0
	return &Group{Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{
		ResetType: resetType, Concurrency: &concurrency,
	}}}
}

func TestRequestResetWindowsUseRollingDurations(t *testing.T) {
	anchor := time.Date(2026, 1, 31, 15, 45, 0, 0, time.UTC)
	expires := anchor.Add(90 * 24 * time.Hour)
	sub := &UserSubscription{StartsAt: anchor, ExpiresAt: expires, Group: resetTypeGroup(domain.SubscriptionResetTypeRequest)}

	for _, tc := range []struct {
		name   string
		start  **time.Time
		period time.Duration
		window func(time.Time) (time.Time, bool)
	}{
		{"daily", &sub.DailyWindowStart, 24 * time.Hour, sub.automaticDailyWindowStartAt},
		{"weekly", &sub.WeeklyWindowStart, 7 * 24 * time.Hour, sub.automaticWeeklyWindowStartAt},
		{"monthly", &sub.MonthlyWindowStart, 30 * 24 * time.Hour, sub.automaticMonthlyWindowStartAt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := anchor
			*tc.start = &start
			_, ok := tc.window(anchor.Add(tc.period - time.Second))
			require.False(t, ok)
			got, ok := tc.window(anchor.Add(tc.period))
			require.True(t, ok)
			require.Equal(t, anchor.Add(tc.period), got)
		})
	}
}

func TestCalendarResetWindowsUseConfiguredTimezoneBoundaries(t *testing.T) {
	previousZone := timezone.Name()
	require.NoError(t, timezone.Init("America/New_York"))
	t.Cleanup(func() { _ = timezone.Init(previousZone) })

	loc := timezone.Location()
	now := time.Date(2026, 3, 9, 12, 0, 0, 0, loc)
	daily := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
	weekly := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	monthly := time.Date(2026, 2, 1, 0, 0, 0, 0, loc)
	sub := &UserSubscription{
		StartsAt: now.AddDate(0, -2, 0), ExpiresAt: now.AddDate(0, 2, 0),
		DailyWindowStart: &daily, WeeklyWindowStart: &weekly, MonthlyWindowStart: &monthly,
		Group: resetTypeGroup(domain.SubscriptionResetTypeCalendar),
	}

	gotDaily, ok := sub.automaticDailyWindowStartAt(now)
	require.True(t, ok)
	require.Equal(t, time.Date(2026, 3, 9, 0, 0, 0, 0, loc), gotDaily)
	gotWeekly, ok := sub.automaticWeeklyWindowStartAt(now)
	require.True(t, ok)
	require.Equal(t, time.Date(2026, 3, 9, 0, 0, 0, 0, loc), gotWeekly)
	gotMonthly, ok := sub.automaticMonthlyWindowStartAt(now)
	require.True(t, ok)
	require.Equal(t, time.Date(2026, 3, 1, 0, 0, 0, 0, loc), gotMonthly)

	reset := sub.DailyResetTime()
	require.NotNil(t, reset)
	require.Equal(t, time.Date(2026, 3, 9, 0, 0, 0, 0, loc), *reset)
	require.Equal(t, 23*time.Hour, reset.Sub(daily), "DST 日仍按下一个本地 0 点重置")
}

func TestPurchaseResetWindowsUsePurchaseDayMidnightBoundaries(t *testing.T) {
	previousZone := timezone.Name()
	require.NoError(t, timezone.Init("America/New_York"))
	t.Cleanup(func() { _ = timezone.Init(previousZone) })

	loc := timezone.Location()
	operationAt := time.Date(2026, 3, 8, 12, 0, 0, 0, loc)
	anchor := timezone.StartOfDay(operationAt)
	expiresAt := operationAt.AddDate(0, 0, 120)
	sub := &UserSubscription{
		StartsAt: operationAt, ExpiresAt: expiresAt,
		DailyWindowStart: &anchor, WeeklyWindowStart: &anchor, MonthlyWindowStart: &anchor,
		Group: resetTypeGroup(domain.SubscriptionResetTypePurchase),
	}

	dailyBoundary := anchor.AddDate(0, 0, 1)
	_, ok := sub.automaticDailyWindowStartAt(dailyBoundary.Add(-time.Nanosecond))
	require.False(t, ok)
	gotDaily, ok := sub.automaticDailyWindowStartAt(dailyBoundary)
	require.True(t, ok)
	require.Equal(t, dailyBoundary, gotDaily)
	require.Equal(t, 23*time.Hour, dailyBoundary.Sub(anchor), "DST 切换后仍应在下一个本地 0 点重置")

	weeklyBoundary := anchor.AddDate(0, 0, 7)
	gotWeekly, ok := sub.automaticWeeklyWindowStartAt(weeklyBoundary)
	require.True(t, ok)
	require.Equal(t, weeklyBoundary, gotWeekly)

	monthlyBoundary := anchor.AddDate(0, 0, 30)
	gotMonthly, ok := sub.automaticMonthlyWindowStartAt(monthlyBoundary)
	require.True(t, ok)
	require.Equal(t, monthlyBoundary, gotMonthly)

	require.Equal(t, dailyBoundary, *sub.DailyResetTime())
	require.Equal(t, weeklyBoundary, *sub.WeeklyResetTime())
	require.Equal(t, monthlyBoundary, *sub.MonthlyResetTime())

	gotDaily, ok = sub.automaticDailyWindowStartAt(anchor.AddDate(0, 0, 3).Add(12 * time.Hour))
	require.True(t, ok)
	require.Equal(t, anchor.AddDate(0, 0, 3), gotDaily)
	gotWeekly, ok = sub.automaticWeeklyWindowStartAt(anchor.AddDate(0, 0, 15).Add(12 * time.Hour))
	require.True(t, ok)
	require.Equal(t, anchor.AddDate(0, 0, 14), gotWeekly)
	gotMonthly, ok = sub.automaticMonthlyWindowStartAt(anchor.AddDate(0, 0, 65).Add(12 * time.Hour))
	require.True(t, ok)
	require.Equal(t, anchor.AddDate(0, 0, 60), gotMonthly)
}

func TestCalendarMonthlyResetTimeUsesRealMonthLength(t *testing.T) {
	previousZone := timezone.Name()
	require.NoError(t, timezone.Init("UTC"))
	t.Cleanup(func() { _ = timezone.Init(previousZone) })
	start := time.Date(2028, 2, 1, 0, 0, 0, 0, time.UTC)
	sub := &UserSubscription{MonthlyWindowStart: &start, Group: resetTypeGroup(domain.SubscriptionResetTypeCalendar)}
	require.Equal(t, time.Date(2028, 3, 1, 0, 0, 0, 0, time.UTC), *sub.MonthlyResetTime())
}

type resetModeCall struct {
	daily, weekly, monthly bool
	dailyStart, periodic   time.Time
}

type resetModeUserSubRepo struct {
	userSubRepoNoop
	sub   *UserSubscription
	calls []resetModeCall
}

func (r *resetModeUserSubRepo) GetByID(context.Context, int64) (*UserSubscription, error) {
	return r.sub, nil
}
func (r *resetModeUserSubRepo) ResetUsageWindows(_ context.Context, _ int64, daily, weekly, monthly bool, dailyStart, periodic time.Time) error {
	r.calls = append(r.calls, resetModeCall{daily, weekly, monthly, dailyStart, periodic})
	return nil
}

func TestAdminResetQuotaUsesModeSpecificAnchors(t *testing.T) {
	require.NoError(t, timezone.Init("UTC"))
	resetAt := time.Date(2026, 8, 20, 13, 45, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		resetType domain.SubscriptionResetType
		wantCalls int
	}{
		{"request", domain.SubscriptionResetTypeRequest, 1},
		{"calendar", domain.SubscriptionResetTypeCalendar, 3},
		{"purchase", domain.SubscriptionResetTypePurchase, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &resetModeUserSubRepo{sub: &UserSubscription{ID: 1, UserID: 2, GroupID: 3, Group: resetTypeGroup(tc.resetType)}}
			svc := NewSubscriptionService(groupRepoNoop{}, repo, nil, nil, nil)
			svc.now = func() time.Time { return resetAt }

			_, err := svc.AdminResetQuota(context.Background(), 1, true, true, true)
			require.NoError(t, err)
			require.Len(t, repo.calls, tc.wantCalls)
			switch tc.resetType {
			case domain.SubscriptionResetTypeRequest:
				require.Equal(t, resetAt, repo.calls[0].dailyStart)
				require.Equal(t, resetAt, repo.calls[0].periodic)
			case domain.SubscriptionResetTypeCalendar:
				require.Equal(t, timezone.StartOfDay(resetAt), repo.calls[0].dailyStart)
				require.Equal(t, timezone.StartOfWeek(resetAt), repo.calls[1].periodic)
				require.Equal(t, timezone.StartOfMonth(resetAt), repo.calls[2].periodic)
			case domain.SubscriptionResetTypePurchase:
				require.Equal(t, timezone.StartOfDay(resetAt), repo.calls[0].dailyStart)
				require.Equal(t, timezone.StartOfDay(resetAt), repo.calls[0].periodic)
			}

		})
	}
}

func TestPurchaseResetTypeSurvivesAuthSnapshotRoundTrip(t *testing.T) {
	group := resetTypeGroup(domain.SubscriptionResetTypePurchase)
	snapshot := groupSnapshotFromGroup(group)
	restored := groupFromAuthSnapshot(&snapshot)
	require.Equal(t, domain.SubscriptionResetTypePurchase, restored.SubscriptionResetType())
}

func TestPurchaseSubscriptionCreationAndExpiredRenewalAnchorAtOperationDay(t *testing.T) {
	previousZone := timezone.Name()
	require.NoError(t, timezone.Init("Asia/Shanghai"))
	t.Cleanup(func() { _ = timezone.Init(previousZone) })

	operationAt := time.Date(2026, 8, 20, 18, 45, 0, 0, timezone.Location())
	anchor := timezone.StartOfDay(operationAt)
	group := resetTypeGroup(domain.SubscriptionResetTypePurchase)
	repo := newSubscriptionUserSubRepoStub()
	svc := NewSubscriptionService(groupRepoNoop{}, repo, nil, nil, nil)

	created, err := svc.createSubscription(context.Background(), &AssignSubscriptionInput{
		UserID: 1, GroupID: 2, ValidityDays: 45,
	}, group, operationAt)
	require.NoError(t, err)
	require.Equal(t, anchor, *created.DailyWindowStart)
	require.Equal(t, anchor, *created.WeeklyWindowStart)
	require.Equal(t, anchor, *created.MonthlyWindowStart)

	oldWindowStart := operationAt.AddDate(0, 0, -40)
	repo.seed(&UserSubscription{
		ID: 10, UserID: 3, GroupID: 2, StartsAt: oldWindowStart,
		ExpiresAt: operationAt.Add(-time.Hour), Status: SubscriptionStatusExpired,
		DailyWindowStart: &oldWindowStart, WeeklyWindowStart: &oldWindowStart, MonthlyWindowStart: &oldWindowStart,
		DailyUsageUSD: 1, WeeklyUsageUSD: 2, MonthlyUsageUSD: 3,
	})
	require.NoError(t, svc.updateExistingSubscriptionTerm(context.Background(), 10, group, 30, "renewed", false, operationAt))
	renewed, err := repo.GetByID(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, operationAt, renewed.StartsAt)
	require.Equal(t, anchor, *renewed.DailyWindowStart)
	require.Equal(t, anchor, *renewed.WeeklyWindowStart)
	require.Equal(t, anchor, *renewed.MonthlyWindowStart)
	require.Zero(t, renewed.DailyUsageUSD)
	require.Zero(t, renewed.WeeklyUsageUSD)
	require.Zero(t, renewed.MonthlyUsageUSD)
}

func TestPurchaseUnexpiredRenewalPreservesUsageWindows(t *testing.T) {
	operationAt := time.Date(2026, 8, 20, 18, 45, 0, 0, time.UTC)
	windowStart := operationAt.AddDate(0, 0, -3)
	group := resetTypeGroup(domain.SubscriptionResetTypePurchase)
	repo := newSubscriptionUserSubRepoStub()
	repo.seed(&UserSubscription{
		ID: 11, UserID: 4, GroupID: 2, StartsAt: operationAt.AddDate(0, 0, -10),
		ExpiresAt: operationAt.AddDate(0, 0, 10), Status: SubscriptionStatusActive,
		DailyWindowStart: &windowStart, WeeklyWindowStart: &windowStart, MonthlyWindowStart: &windowStart,
		DailyUsageUSD: 1, WeeklyUsageUSD: 2, MonthlyUsageUSD: 3,
	})
	svc := NewSubscriptionService(groupRepoNoop{}, repo, nil, nil, nil)

	require.NoError(t, svc.updateExistingSubscriptionTerm(context.Background(), 11, group, 30, "", false, operationAt))
	renewed, err := repo.GetByID(context.Background(), 11)
	require.NoError(t, err)
	require.Equal(t, windowStart, *renewed.DailyWindowStart)
	require.Equal(t, windowStart, *renewed.WeeklyWindowStart)
	require.Equal(t, windowStart, *renewed.MonthlyWindowStart)
	require.Equal(t, 1.0, renewed.DailyUsageUSD)
	require.Equal(t, 2.0, renewed.WeeklyUsageUSD)
	require.Equal(t, 3.0, renewed.MonthlyUsageUSD)
}

func TestPurchaseUserResetPathUsesOperationDayAnchor(t *testing.T) {
	previousZone := timezone.Name()
	require.NoError(t, timezone.Init("Asia/Shanghai"))
	t.Cleanup(func() { _ = timezone.Init(previousZone) })

	resetAt := time.Date(2026, 8, 20, 13, 45, 0, 0, timezone.Location())
	repo := &resetModeUserSubRepo{}
	svc := NewSubscriptionService(groupRepoNoop{}, repo, nil, nil, nil)
	group := resetTypeGroup(domain.SubscriptionResetTypePurchase)

	err := svc.resetQuotaWindows(context.Background(), nil, &UserSubscription{ID: 12}, group, 30, resetAt)
	require.NoError(t, err)
	require.Len(t, repo.calls, 1)
	require.True(t, repo.calls[0].daily)
	require.True(t, repo.calls[0].weekly)
	require.True(t, repo.calls[0].monthly)
	require.Equal(t, timezone.StartOfDay(resetAt), repo.calls[0].dailyStart)
	require.Equal(t, timezone.StartOfDay(resetAt), repo.calls[0].periodic)
}

func TestResetTimesNeverExtendPastSubscriptionExpiry(t *testing.T) {
	start := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	expires := start.Add(12 * time.Hour)
	sub := &UserSubscription{
		ExpiresAt: expires, DailyWindowStart: &start, WeeklyWindowStart: &start, MonthlyWindowStart: &start,
		Group: resetTypeGroup(domain.SubscriptionResetTypeRequest),
	}
	require.Equal(t, expires, *sub.DailyResetTime())
	require.Equal(t, expires, *sub.WeeklyResetTime())
	require.Equal(t, expires, *sub.MonthlyResetTime())
}

func TestResetProtectionForOneTimeDailyCardAndExpiry(t *testing.T) {
	start := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	daily := start
	oneDay := &UserSubscription{
		StartsAt: start, ExpiresAt: start.Add(24 * time.Hour), DailyWindowStart: &daily,
		Group: resetTypeGroup(domain.SubscriptionResetTypeCalendar),
	}
	_, ok := oneDay.automaticDailyWindowStartAt(start.Add(25 * time.Hour))
	require.False(t, ok)

	monthly := start
	expiring := &UserSubscription{
		StartsAt: start, ExpiresAt: start.Add(30 * 24 * time.Hour), MonthlyWindowStart: &monthly,
		Group: resetTypeGroup(domain.SubscriptionResetTypeRequest),
	}
	_, ok = expiring.automaticMonthlyWindowStartAt(expiring.ExpiresAt)
	require.False(t, ok, "到期点不得发放最后一个不完整周期额度")

	calendarStart := timezone.StartOfMonth(start)
	calendarExpired := &UserSubscription{
		StartsAt: start, ExpiresAt: start.AddDate(0, 1, 0), MonthlyWindowStart: &calendarStart,
		Group: resetTypeGroup(domain.SubscriptionResetTypeCalendar),
	}
	_, ok = calendarExpired.automaticMonthlyWindowStartAt(calendarExpired.ExpiresAt)
	require.False(t, ok, "calendar 模式到期点也不得再推进窗口")

	purchaseStart := timezone.StartOfDay(start)
	purchaseExpired := &UserSubscription{
		StartsAt: purchaseStart, ExpiresAt: purchaseStart.AddDate(0, 0, 30), MonthlyWindowStart: &purchaseStart,
		Group: resetTypeGroup(domain.SubscriptionResetTypePurchase),
	}
	_, ok = purchaseExpired.automaticMonthlyWindowStartAt(purchaseExpired.ExpiresAt)
	require.False(t, ok, "purchase 模式到期点不得再推进窗口")
	require.Equal(t, purchaseExpired.ExpiresAt, *purchaseExpired.MonthlyResetTime())
}
