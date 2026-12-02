//go:build unit

package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// resetQuotaUserSubRepoStub supports quota reset, quota usage, and subscription extension paths;
// remaining methods inherit userSubRepoNoop (panic).
type resetQuotaUserSubRepoStub struct {
	userSubRepoNoop

	sub *UserSubscription

	resetDailyCalled       bool
	resetWeeklyCalled      bool
	resetMonthlyCalled     bool
	activatePendingCalled  bool
	activatePendingDaily   bool
	activatePendingWeekly  bool
	activatePendingMonth   bool
	resetDailyErr          error
	resetWeeklyErr         error
	resetMonthlyErr        error
	resetUsageWindowsCalls int
	dailyStart             time.Time
	periodicStart          time.Time
	setUsageCalled         bool
	setUsageDaily          float64
	setUsageWeekly         float64
	setUsageMonthly        float64
	setUsageErr            error
	activateWindowsCalled  bool
	activateWindowsDaily   time.Time
	activateWindowsPeriod  time.Time
	activateWindowsErr     error
	activatePendingDailyAt time.Time
	activatePendingPeriod  time.Time
	resetDailySawTx        bool
	resetWeeklySawTx       bool
	resetMonthlySawTx      bool
	getActiveCalled        bool
	forUpdateCalled        bool
	forUpdateSawTx         bool
	forUpdateErr           error
	extendCalled           bool
	updatedNotes           string
}

func (r *resetQuotaUserSubRepoStub) ListActiveByUserID(_ context.Context, userID int64) ([]UserSubscription, error) {
	if r.sub == nil || r.sub.UserID != userID || r.sub.Status != SubscriptionStatusActive || !r.sub.ExpiresAt.After(time.Now()) {
		return nil, nil
	}
	return []UserSubscription{*r.sub}, nil
}

func (r *resetQuotaUserSubRepoStub) GetByID(_ context.Context, id int64) (*UserSubscription, error) {
	if r.sub == nil || r.sub.ID != id {
		return nil, ErrSubscriptionNotFound
	}
	cp := *r.sub
	return &cp, nil
}

func (r *resetQuotaUserSubRepoStub) GetByUserIDAndGroupIDForUpdate(ctx context.Context, userID, groupID int64) (*UserSubscription, error) {
	r.forUpdateCalled = true
	r.forUpdateSawTx = dbent.TxFromContext(ctx) != nil
	if r.forUpdateErr != nil {
		return nil, r.forUpdateErr
	}
	if r.sub == nil || r.sub.UserID != userID || r.sub.GroupID != groupID {
		return nil, ErrSubscriptionNotFound
	}
	cp := *r.sub
	return &cp, nil
}

func (r *resetQuotaUserSubRepoStub) GetActiveByUserIDAndGroupID(_ context.Context, userID, groupID int64) (*UserSubscription, error) {
	r.getActiveCalled = true
	if r.sub == nil || r.sub.UserID != userID || r.sub.GroupID != groupID || r.sub.Status != SubscriptionStatusActive || !r.sub.ExpiresAt.After(time.Now()) {
		return nil, ErrSubscriptionNotFound
	}
	cp := *r.sub
	return &cp, nil
}

func (r *resetQuotaUserSubRepoStub) ExtendExpiry(_ context.Context, id int64, newExpiresAt time.Time) error {
	if r.sub == nil || r.sub.ID != id {
		return ErrSubscriptionNotFound
	}
	r.extendCalled = true
	r.sub.ExpiresAt = newExpiresAt
	return nil
}

func (r *resetQuotaUserSubRepoStub) UpdateNotes(_ context.Context, id int64, notes string) error {
	if r.sub == nil || r.sub.ID != id {
		return ErrSubscriptionNotFound
	}
	r.updatedNotes = notes
	r.sub.Notes = notes
	return nil
}

func (r *resetQuotaUserSubRepoStub) SetUsage(_ context.Context, id int64, dailyUsageUSD, weeklyUsageUSD, monthlyUsageUSD float64) error {
	r.setUsageCalled = true
	r.setUsageDaily = dailyUsageUSD
	r.setUsageWeekly = weeklyUsageUSD
	r.setUsageMonthly = monthlyUsageUSD
	if r.setUsageErr != nil {
		return r.setUsageErr
	}
	if r.sub == nil || r.sub.ID != id {
		return ErrSubscriptionNotFound
	}
	r.sub.DailyUsageUSD = dailyUsageUSD
	r.sub.WeeklyUsageUSD = weeklyUsageUSD
	r.sub.MonthlyUsageUSD = monthlyUsageUSD
	return nil
}

func (r *resetQuotaUserSubRepoStub) ActivateWindows(_ context.Context, id int64, dailyStart, periodicStart time.Time) error {
	r.activateWindowsCalled = true
	r.activateWindowsDaily = dailyStart
	r.activateWindowsPeriod = periodicStart
	if r.activateWindowsErr != nil {
		return r.activateWindowsErr
	}
	if r.sub == nil || r.sub.ID != id {
		return ErrSubscriptionNotFound
	}
	if r.sub.DailyWindowStart != nil || r.sub.WeeklyWindowStart != nil || r.sub.MonthlyWindowStart != nil {
		return nil
	}
	r.sub.DailyWindowStart = &dailyStart
	r.sub.WeeklyWindowStart = &periodicStart
	r.sub.MonthlyWindowStart = &periodicStart
	return nil
}

func (r *resetQuotaUserSubRepoStub) ResetUsageWindows(ctx context.Context, id int64, resetDaily, resetWeekly, resetMonthly bool, dailyStart, periodicStart time.Time) error {
	r.resetUsageWindowsCalls++
	r.resetDailyCalled = r.resetDailyCalled || resetDaily
	r.resetWeeklyCalled = r.resetWeeklyCalled || resetWeekly
	r.resetMonthlyCalled = r.resetMonthlyCalled || resetMonthly
	if resetDaily {
		r.dailyStart = dailyStart
	}
	if resetWeekly || resetMonthly {
		r.periodicStart = periodicStart
	}
	if resetDaily {
		r.resetDailySawTx = dbent.TxFromContext(ctx) != nil
	}
	if resetWeekly {
		r.resetWeeklySawTx = dbent.TxFromContext(ctx) != nil
	}
	if resetMonthly {
		r.resetMonthlySawTx = dbent.TxFromContext(ctx) != nil
	}
	if resetDaily && r.resetDailyErr != nil {
		return r.resetDailyErr
	}
	if resetWeekly && r.resetWeeklyErr != nil {
		return r.resetWeeklyErr
	}
	if resetMonthly && r.resetMonthlyErr != nil {
		return r.resetMonthlyErr
	}
	if r.sub == nil {
		return nil
	}
	if r.sub.ID != id {
		return ErrSubscriptionNotFound
	}
	if resetDaily {
		r.sub.DailyUsageUSD = 0
		r.sub.DailyWindowStart = &dailyStart
	}
	if resetWeekly {
		r.sub.WeeklyUsageUSD = 0
		r.sub.WeeklyWindowStart = &periodicStart
	}
	if resetMonthly {
		r.sub.MonthlyUsageUSD = 0
		r.sub.MonthlyWindowStart = &periodicStart
	}
	return nil
}

func (r *resetQuotaUserSubRepoStub) ResetDailyUsage(ctx context.Context, _ int64, expectedWindowStart *time.Time, windowStart time.Time) error {
	r.resetDailyCalled = true
	r.resetDailySawTx = dbent.TxFromContext(ctx) != nil
	if r.resetDailyErr != nil || r.sub == nil || !sameOptionalTime(r.sub.DailyWindowStart, expectedWindowStart) {
		return r.resetDailyErr
	}
	r.sub.DailyUsageUSD = 0
	if windowStart.IsZero() {
		r.sub.DailyWindowStart = nil
	} else {
		r.sub.DailyWindowStart = &windowStart
	}
	return nil
}

func (r *resetQuotaUserSubRepoStub) ResetWeeklyUsage(ctx context.Context, _ int64, expectedWindowStart *time.Time, windowStart time.Time) error {
	r.resetWeeklyCalled = true
	r.resetWeeklySawTx = dbent.TxFromContext(ctx) != nil
	if r.resetWeeklyErr != nil || r.sub == nil || !sameOptionalTime(r.sub.WeeklyWindowStart, expectedWindowStart) {
		return r.resetWeeklyErr
	}
	r.sub.WeeklyUsageUSD = 0
	if windowStart.IsZero() {
		r.sub.WeeklyWindowStart = nil
	} else {
		r.sub.WeeklyWindowStart = &windowStart
	}
	return nil
}

func (r *resetQuotaUserSubRepoStub) ResetMonthlyUsage(ctx context.Context, _ int64, expectedWindowStart *time.Time, windowStart time.Time) error {
	r.resetMonthlyCalled = true
	r.resetMonthlySawTx = dbent.TxFromContext(ctx) != nil
	if r.resetMonthlyErr != nil || r.sub == nil || !sameOptionalTime(r.sub.MonthlyWindowStart, expectedWindowStart) {
		return r.resetMonthlyErr
	}
	r.sub.MonthlyUsageUSD = 0
	if windowStart.IsZero() {
		r.sub.MonthlyWindowStart = nil
	} else {
		r.sub.MonthlyWindowStart = &windowStart
	}
	return nil
}

func (r *resetQuotaUserSubRepoStub) ActivatePendingWindows(_ context.Context, id int64, start time.Time, daily, weekly, monthly bool) error {
	r.activatePendingCalled = true
	r.activatePendingDaily = r.activatePendingDaily || daily
	r.activatePendingWeekly = r.activatePendingWeekly || weekly
	r.activatePendingMonth = r.activatePendingMonth || monthly
	if daily {
		r.activatePendingDailyAt = start
	}
	if weekly || monthly {
		r.activatePendingPeriod = start
	}
	if r.activateWindowsErr != nil {
		return r.activateWindowsErr
	}
	if r.sub == nil || r.sub.ID != id {
		return ErrSubscriptionNotFound
	}
	if daily && r.sub.DailyWindowStart == nil {
		r.sub.DailyWindowStart = &start
	}
	if weekly && r.sub.WeeklyWindowStart == nil {
		r.sub.WeeklyWindowStart = &start
	}
	if monthly && r.sub.MonthlyWindowStart == nil {
		r.sub.MonthlyWindowStart = &start
	}
	return nil
}

func newResetQuotaSvc(stub *resetQuotaUserSubRepoStub) *SubscriptionService {
	return NewSubscriptionService(groupRepoNoop{}, stub, nil, nil, nil)
}

func TestAdminSetQuotaUsage_UpdatesUsageWithoutMovingExistingWindows(t *testing.T) {
	oldDailyStart := timezone.StartOfDay(time.Now().Add(-25 * time.Hour))
	oldWeeklyStart := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	oldMonthlyStart := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	stub := &resetQuotaUserSubRepoStub{
		sub: &UserSubscription{
			ID:                 31,
			UserID:             10,
			GroupID:            20,
			DailyUsageUSD:      1,
			WeeklyUsageUSD:     2,
			MonthlyUsageUSD:    3,
			DailyWindowStart:   &oldDailyStart,
			WeeklyWindowStart:  &oldWeeklyStart,
			MonthlyWindowStart: &oldMonthlyStart,
		},
	}
	svc := newResetQuotaSvc(stub)

	result, err := svc.AdminSetQuotaUsage(context.Background(), 31, 10.5, 20.25, 30.75)

	require.NoError(t, err)
	require.False(t, stub.activateWindowsCalled)
	require.False(t, stub.activatePendingCalled)
	require.True(t, stub.setUsageCalled)
	require.Equal(t, 10.5, stub.setUsageDaily)
	require.Equal(t, 20.25, stub.setUsageWeekly)
	require.Equal(t, 30.75, stub.setUsageMonthly)
	require.NotNil(t, result)
	require.Equal(t, 10.5, result.DailyUsageUSD)
	require.Equal(t, 20.25, result.WeeklyUsageUSD)
	require.Equal(t, 30.75, result.MonthlyUsageUSD)
	require.Equal(t, oldDailyStart, *result.DailyWindowStart)
	require.Equal(t, oldWeeklyStart, *result.WeeklyWindowStart)
	require.Equal(t, oldMonthlyStart, *result.MonthlyWindowStart)
}

func TestAdminSetQuotaUsage_ActivatesPendingWindowsWithSeparateAnchors(t *testing.T) {
	weeklyStart := time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC)
	setAt := time.Date(2026, 7, 10, 23, 30, 0, 0, time.UTC)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:                 32,
		UserID:             10,
		GroupID:            20,
		DailyWindowStart:   nil,
		WeeklyWindowStart:  &weeklyStart,
		MonthlyWindowStart: nil,
	}}
	svc := newResetQuotaSvc(stub)
	svc.now = func() time.Time { return setAt }

	result, err := svc.AdminSetQuotaUsage(context.Background(), 32, 1, 2, 3)

	require.NoError(t, err)
	require.False(t, stub.activateWindowsCalled)
	require.True(t, stub.activatePendingCalled)
	require.True(t, stub.activatePendingDaily)
	require.False(t, stub.activatePendingWeekly)
	require.True(t, stub.activatePendingMonth)
	require.Equal(t, timezone.StartOfDay(setAt), stub.activatePendingDailyAt)
	require.Equal(t, timezone.StartOfMonth(setAt), stub.activatePendingPeriod)
	require.Equal(t, timezone.StartOfDay(setAt), *result.DailyWindowStart)
	require.Equal(t, weeklyStart, *result.WeeklyWindowStart)
	require.Equal(t, timezone.StartOfMonth(setAt), *result.MonthlyWindowStart)
}

func TestAdminResetQuota_ResetBoth(t *testing.T) {
	stub := &resetQuotaUserSubRepoStub{
		sub: &UserSubscription{ID: 1, UserID: 10, GroupID: 20},
	}
	svc := newResetQuotaSvc(stub)
	resetAt := time.Date(2026, 7, 1, 10, 37, 42, 123, time.UTC)
	svc.now = func() time.Time { return resetAt }

	result, err := svc.AdminResetQuota(context.Background(), 1, true, true, false)

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 2, stub.resetUsageWindowsCalls, "不同日历锚点应分别原子重置")
	require.True(t, stub.resetDailyCalled, "应在原子 ResetUsageWindows 中选择 daily")
	require.True(t, stub.resetWeeklyCalled, "应在原子 ResetUsageWindows 中选择 weekly")
	require.False(t, stub.resetMonthlyCalled, "不应在原子 ResetUsageWindows 中选择 monthly")
	// 日历模式下，日窗口锚定配置时区当天 0 点，周窗口锚定本周一 0 点。
	require.Equal(t, timezone.StartOfDay(resetAt), stub.dailyStart)
	require.Equal(t, timezone.StartOfWeek(resetAt), stub.periodicStart)
	require.NotNil(t, result.DailyWindowStart)
	require.NotNil(t, result.WeeklyWindowStart)
	require.Equal(t, timezone.StartOfDay(resetAt), *result.DailyWindowStart)
	require.Equal(t, timezone.StartOfWeek(resetAt), *result.WeeklyWindowStart)
}

func TestAdminResetQuota_ResetDailyOnly(t *testing.T) {
	weeklyStart := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	monthlyStart := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	stub := &resetQuotaUserSubRepoStub{
		sub: &UserSubscription{
			ID:                 2,
			UserID:             10,
			GroupID:            20,
			DailyUsageUSD:      9,
			WeeklyUsageUSD:     20,
			MonthlyUsageUSD:    30,
			DailyWindowStart:   testPtrTime(time.Now().Add(-1 * time.Hour)),
			WeeklyWindowStart:  &weeklyStart,
			MonthlyWindowStart: &monthlyStart,
		},
	}
	svc := newResetQuotaSvc(stub)
	resetAt := time.Date(2026, 7, 2, 11, 38, 43, 456, time.UTC)
	svc.now = func() time.Time { return resetAt }

	result, err := svc.AdminResetQuota(context.Background(), 2, true, false, false)

	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, stub.resetDailyCalled, "应重置 daily")
	require.False(t, stub.resetWeeklyCalled, "不应重置 weekly")
	require.False(t, stub.resetMonthlyCalled, "不应重置 monthly")
	require.Equal(t, timezone.StartOfDay(resetAt), stub.dailyStart)
	require.True(t, stub.periodicStart.IsZero())
	require.Equal(t, 0.0, result.DailyUsageUSD)
	require.NotNil(t, result.DailyWindowStart)
	require.Equal(t, timezone.StartOfDay(resetAt), *result.DailyWindowStart)
	require.Equal(t, 20.0, result.WeeklyUsageUSD)
	require.Equal(t, weeklyStart, *result.WeeklyWindowStart)
	require.Equal(t, 30.0, result.MonthlyUsageUSD)
	require.Equal(t, monthlyStart, *result.MonthlyWindowStart)
}

func TestAdminResetQuota_ResetWeeklyOnly(t *testing.T) {
	stub := &resetQuotaUserSubRepoStub{
		sub: &UserSubscription{ID: 3, UserID: 10, GroupID: 20},
	}
	svc := newResetQuotaSvc(stub)
	resetAt := time.Date(2026, 7, 3, 12, 39, 44, 789, time.UTC)
	svc.now = func() time.Time { return resetAt }

	result, err := svc.AdminResetQuota(context.Background(), 3, false, true, false)

	require.NoError(t, err)
	require.NotNil(t, result)
	require.False(t, stub.resetDailyCalled, "不应重置 daily")
	require.True(t, stub.resetWeeklyCalled, "应重置 weekly")
	require.False(t, stub.resetMonthlyCalled, "不应重置 monthly")
	require.Equal(t, timezone.StartOfWeek(resetAt), stub.periodicStart)
	require.NotNil(t, result.WeeklyWindowStart)
	require.Equal(t, timezone.StartOfWeek(resetAt), *result.WeeklyWindowStart)
}

func TestAdminResetQuota_AllDimensionsUseDailyAndPeriodicAnchors(t *testing.T) {
	start := time.Now().Add(-time.Hour)
	stub := &resetQuotaUserSubRepoStub{
		sub: &UserSubscription{
			ID:                 33,
			UserID:             10,
			GroupID:            20,
			DailyUsageUSD:      1,
			WeeklyUsageUSD:     2,
			MonthlyUsageUSD:    3,
			DailyWindowStart:   &start,
			WeeklyWindowStart:  &start,
			MonthlyWindowStart: &start,
		},
	}
	svc := newResetQuotaSvc(stub)
	resetAt := time.Date(2026, 7, 4, 13, 40, 45, 123, time.UTC)
	svc.now = func() time.Time { return resetAt }

	result, err := svc.AdminResetQuota(context.Background(), 33, true, true, true)

	require.NoError(t, err)
	require.True(t, stub.resetDailyCalled)
	require.True(t, stub.resetWeeklyCalled)
	require.True(t, stub.resetMonthlyCalled)
	require.Equal(t, timezone.StartOfDay(resetAt), stub.dailyStart)
	require.Equal(t, timezone.StartOfMonth(resetAt), stub.periodicStart)
	require.Equal(t, 0.0, result.DailyUsageUSD)
	require.Equal(t, 0.0, result.WeeklyUsageUSD)
	require.Equal(t, 0.0, result.MonthlyUsageUSD)
	require.NotNil(t, result.DailyWindowStart)
	require.NotNil(t, result.WeeklyWindowStart)
	require.NotNil(t, result.MonthlyWindowStart)
	require.Equal(t, timezone.StartOfDay(resetAt), *result.DailyWindowStart)
	require.Equal(t, timezone.StartOfWeek(resetAt), *result.WeeklyWindowStart)
	require.Equal(t, timezone.StartOfMonth(resetAt), *result.MonthlyWindowStart)
}

func TestAdminResetQuota_BothFalseReturnsError(t *testing.T) {
	stub := &resetQuotaUserSubRepoStub{
		sub: &UserSubscription{ID: 7, UserID: 10, GroupID: 20},
	}
	svc := newResetQuotaSvc(stub)

	_, err := svc.AdminResetQuota(context.Background(), 7, false, false, false)

	require.ErrorIs(t, err, ErrInvalidInput)
	require.False(t, stub.resetDailyCalled)
	require.False(t, stub.resetWeeklyCalled)
	require.False(t, stub.resetMonthlyCalled)
}

func TestAdminResetQuota_SubscriptionNotFound(t *testing.T) {
	stub := &resetQuotaUserSubRepoStub{sub: nil}
	svc := newResetQuotaSvc(stub)

	_, err := svc.AdminResetQuota(context.Background(), 999, true, true, true)

	require.ErrorIs(t, err, ErrSubscriptionNotFound)
	require.False(t, stub.resetDailyCalled)
	require.False(t, stub.resetWeeklyCalled)
	require.False(t, stub.resetMonthlyCalled)
}

func TestAdminResetQuota_ResetDailyUsageError(t *testing.T) {
	dbErr := errors.New("db error")
	stub := &resetQuotaUserSubRepoStub{
		sub:           &UserSubscription{ID: 4, UserID: 10, GroupID: 20},
		resetDailyErr: dbErr,
	}
	svc := newResetQuotaSvc(stub)

	_, err := svc.AdminResetQuota(context.Background(), 4, true, true, false)

	require.ErrorIs(t, err, dbErr)
	require.Equal(t, 1, stub.resetUsageWindowsCalls)
	require.True(t, stub.resetDailyCalled)
	require.False(t, stub.resetWeeklyCalled, "daily 重置失败后不得继续 weekly")
}

func TestAdminResetQuota_ResetWeeklyUsageError(t *testing.T) {
	dbErr := errors.New("db error")
	stub := &resetQuotaUserSubRepoStub{
		sub:            &UserSubscription{ID: 5, UserID: 10, GroupID: 20},
		resetWeeklyErr: dbErr,
	}
	svc := newResetQuotaSvc(stub)

	_, err := svc.AdminResetQuota(context.Background(), 5, false, true, false)

	require.ErrorIs(t, err, dbErr)
	require.Equal(t, 1, stub.resetUsageWindowsCalls)
	require.True(t, stub.resetWeeklyCalled)
}

func TestAdminResetQuota_ResetMonthlyOnly(t *testing.T) {
	stub := &resetQuotaUserSubRepoStub{
		sub: &UserSubscription{ID: 8, UserID: 10, GroupID: 20},
	}
	svc := newResetQuotaSvc(stub)
	resetAt := time.Date(2026, 7, 5, 14, 41, 46, 456, time.UTC)
	svc.now = func() time.Time { return resetAt }

	result, err := svc.AdminResetQuota(context.Background(), 8, false, false, true)

	require.NoError(t, err)
	require.NotNil(t, result)
	require.False(t, stub.resetDailyCalled, "不应重置 daily")
	require.False(t, stub.resetWeeklyCalled, "不应重置 weekly")
	require.True(t, stub.resetMonthlyCalled, "应重置 monthly")
	require.Equal(t, timezone.StartOfMonth(resetAt), stub.periodicStart)
	require.NotNil(t, result.MonthlyWindowStart)
	require.Equal(t, timezone.StartOfMonth(resetAt), *result.MonthlyWindowStart)
}

func TestAdminResetQuota_BeforeStartsAtSameDayPreservesAutomaticBoundary(t *testing.T) {
	startsAt := time.Date(2026, 7, 1, 15, 0, 0, 0, time.UTC)
	resetAt := time.Date(2026, 7, 1, 10, 37, 42, 123, time.UTC)
	stub := &resetQuotaUserSubRepoStub{
		sub: &UserSubscription{
			ID:        10,
			UserID:    10,
			GroupID:   20,
			StartsAt:  startsAt,
			ExpiresAt: startsAt.Add(45 * 24 * time.Hour),
		},
	}
	stub.sub.Group = resetTypeGroup(domain.SubscriptionResetTypeRequest)
	svc := newResetQuotaSvc(stub)
	svc.now = func() time.Time { return resetAt }

	result, err := svc.AdminResetQuota(context.Background(), 10, false, false, true)

	require.NoError(t, err)
	require.Equal(t, resetAt, stub.periodicStart)
	require.Equal(t, resetAt, *result.MonthlyWindowStart)
	boundary, ok := result.automaticWindowStartAt(result.MonthlyWindowStart, 30*24*time.Hour, resetAt.Add(30*24*time.Hour))
	require.True(t, ok)
	require.Equal(t, resetAt.Add(30*24*time.Hour), boundary)
}

func TestAdminResetQuota_ResetMonthlyUsageError(t *testing.T) {
	dbErr := errors.New("db error")
	stub := &resetQuotaUserSubRepoStub{
		sub:             &UserSubscription{ID: 9, UserID: 10, GroupID: 20},
		resetMonthlyErr: dbErr,
	}
	svc := newResetQuotaSvc(stub)

	_, err := svc.AdminResetQuota(context.Background(), 9, false, false, true)

	require.ErrorIs(t, err, dbErr)
	require.Equal(t, 1, stub.resetUsageWindowsCalls)
	require.True(t, stub.resetMonthlyCalled)
}

func TestAdminResetQuota_UsesTransactionWhenEntClientAvailable(t *testing.T) {
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{ID: 14, UserID: 10, GroupID: 20, Group: resetTypeGroup(domain.SubscriptionResetTypeCalendar)}}
	svc := NewSubscriptionService(groupRepoNoop{}, stub, nil, newResetQuotaEntClient(t), nil)
	resetAt := time.Date(2026, 7, 7, 16, 43, 48, 123, time.UTC)
	svc.now = func() time.Time { return resetAt }

	_, err := svc.AdminResetQuota(context.Background(), 14, true, true, true)

	require.NoError(t, err)
	require.Equal(t, timezone.StartOfDay(resetAt), stub.dailyStart)
	require.Equal(t, timezone.StartOfMonth(resetAt), stub.periodicStart)
	require.True(t, stub.resetDailySawTx, "daily reset must run in transaction")
	require.True(t, stub.resetWeeklySawTx, "weekly reset must run in transaction")
	require.True(t, stub.resetMonthlySawTx, "monthly reset must run in transaction")
}

func TestAdminResetQuota_ReturnsRefreshedSub(t *testing.T) {
	stub := &resetQuotaUserSubRepoStub{
		sub: &UserSubscription{
			ID:            6,
			UserID:        10,
			GroupID:       20,
			DailyUsageUSD: 99.9,
		},
	}

	svc := newResetQuotaSvc(stub)
	resetAt := time.Date(2026, 7, 6, 15, 42, 47, 789, time.UTC)
	svc.now = func() time.Time { return resetAt }
	result, err := svc.AdminResetQuota(context.Background(), 6, true, false, false)

	require.NoError(t, err)
	// ResetUsageWindows stub 会将所选维度原子归零；日窗口写入配置时区当天 0 点，
	// 服务应返回第二次 GetByID 的刷新值而非初始的 99.9。
	require.Equal(t, 0.0, result.DailyUsageUSD, "返回的订阅应反映已归零的用量")
	require.Equal(t, timezone.StartOfDay(resetAt), stub.dailyStart)
	require.NotNil(t, result.DailyWindowStart)
	require.Equal(t, timezone.StartOfDay(resetAt), *result.DailyWindowStart)
	require.True(t, stub.resetDailyCalled)
}







func TestUserResetQuotaByPlan_ResetDisabled(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:            11,
		UserID:        101,
		GroupID:       201,
		Status:        SubscriptionStatusActive,
		ExpiresAt:     time.Now().Add(5 * 24 * time.Hour),
		DailyUsageUSD: 10,
	}}
	dailyLimit := 10.0
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{
		ID:               201,
		SubscriptionType: SubscriptionTypeStandard,
		DailyLimitUSD:    &dailyLimit,
	}}, stub, nil, client, nil)
	plan := client.SubscriptionPlan.Create().
		SetGroupID(201).
		SetName("disabled reset").
		SetPrice(1).
		SetValidityDays(1).
		SetValidityUnit("day").
		SetForSale(true).
		SetResetEnabled(false).
		SaveX(ctx)

	_, err := svc.UserResetQuotaByPlan(ctx, 101, 201, plan.ID)

	require.Error(t, err)
	require.Equal(t, "PLAN_RESET_DISABLED", infraerrors.Reason(err))
	require.False(t, stub.extendCalled)
	require.False(t, stub.resetDailyCalled)
}



func TestUserResetQuotaByPlan_WeeklyResetCompensatesWhenRemainingAfterDeductionIsShort(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	previousExpiresAt := time.Now().Add(12*24*time.Hour + 23*time.Hour).Truncate(time.Second)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:             19,
		UserID:         108,
		GroupID:        208,
		Status:         SubscriptionStatusActive,
		ExpiresAt:      previousExpiresAt,
		WeeklyUsageUSD: 80,
	}}
	redeemRepo := &subscriptionConcurrencyRedeemRepoStub{}
	dailyLimit := 10.0
	weeklyLimit := 80.0
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{
		ID:               208,
		Name:             "weekly-reset-compensation",
		SubscriptionType: SubscriptionTypeStandard,
		DailyLimitUSD:    &dailyLimit,
		WeeklyLimitUSD:   &weeklyLimit,
	}}, stub, nil, client, nil, WithSubscriptionConcurrencyDependencies(nil, nil, nil, redeemRepo))
	plan := client.SubscriptionPlan.Create().
		SetGroupID(208).
		SetName("七天重置包").
		SetPrice(1).
		SetValidityDays(7).
		SetValidityUnit("day").
		SetForSale(true).
		SetResetEnabled(true).
		SaveX(ctx)

	result, err := svc.UserResetQuotaByPlan(ctx, 108, 208, plan.ID)

	require.NoError(t, err)
	require.Equal(t, 7, result.DaysConsumed)
	require.WithinDuration(t, time.Now().AddDate(0, 0, 6), result.NewExpiresAt, 2*time.Second)
	require.Len(t, redeemRepo.created, 3)
	require.Equal(t, RedeemTypeSubscriptionDeduct, redeemRepo.created[0].Type)
	require.Equal(t, float64(-7), redeemRepo.created[0].Value)
	require.Equal(t, 7, redeemRepo.created[0].ValidityDays)
	require.Equal(t, RedeemTypeQuotaReset, redeemRepo.created[1].Type)
	require.Equal(t, 80.0, redeemRepo.created[1].Value)
	require.Equal(t, RedeemTypeSubscription, redeemRepo.created[2].Type)
	require.InDelta(t, 1.0/24.0, redeemRepo.created[2].Value, 0.01)

	var compensationNote struct {
		Schema            string    `json:"schema"`
		Event             string    `json:"event"`
		Reason            string    `json:"reason"`
		PlanName          string    `json:"plan_name"`
		GroupID           int64     `json:"group_id"`
		GroupName         string    `json:"group_name"`
		CompensationDays  float64   `json:"compensation_days"`
		Resets            []string  `json:"resets"`
		PreviousExpiresAt time.Time `json:"previous_expires_at"`
		NewExpiresAt      time.Time `json:"new_expires_at"`
	}
	require.NoError(t, json.Unmarshal([]byte(redeemRepo.created[2].Notes), &compensationNote))
	require.Equal(t, "subscription_quota_event/v1", compensationNote.Schema)
	require.Equal(t, "subscription_compensation", compensationNote.Event)
	require.Equal(t, "quota_reset", compensationNote.Reason)
	require.Equal(t, "七天重置包", compensationNote.PlanName)
	require.Equal(t, int64(208), compensationNote.GroupID)
	require.Equal(t, "weekly-reset-compensation", compensationNote.GroupName)
	require.InDelta(t, 1.0/24.0, compensationNote.CompensationDays, 0.01)
	require.Equal(t, []string{"daily", "weekly"}, compensationNote.Resets)
	require.WithinDuration(t, previousExpiresAt.AddDate(0, 0, -7), compensationNote.PreviousExpiresAt, time.Second)
	require.WithinDuration(t, result.NewExpiresAt, compensationNote.NewExpiresAt, time.Second)
}


func TestUserResetQuotaByPlan_ReadsSubscriptionForUpdateInTransaction(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:            13,
		UserID:        103,
		GroupID:       203,
		Status:        SubscriptionStatusActive,
		ExpiresAt:     time.Now().Add(5 * 24 * time.Hour),
		DailyUsageUSD: 10,
	}}
	dailyLimit := 10.0
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{
		ID:               203,
		SubscriptionType: SubscriptionTypeStandard,
		DailyLimitUSD:    &dailyLimit,
	}}, stub, nil, client, nil)
	plan := client.SubscriptionPlan.Create().
		SetGroupID(203).
		SetName("day pass").
		SetPrice(1).
		SetValidityDays(1).
		SetValidityUnit("day").
		SetForSale(true).
		SetResetEnabled(true).
		SaveX(ctx)

	_, err := svc.UserResetQuotaByPlan(ctx, 103, 203, plan.ID)

	require.NoError(t, err)
	require.True(t, stub.forUpdateCalled, "用户重置路径应使用 GetByUserIDAndGroupIDForUpdate 加锁读取订阅")
	require.True(t, stub.forUpdateSawTx, "ForUpdate 读取必须发生在事务上下文内")
	require.False(t, stub.getActiveCalled, "用户重置路径不应使用 GetActiveByUserIDAndGroupID")
}













