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
	if stub != nil && stub.sub != nil && stub.sub.Group == nil {
		stub.sub.Group = resetTypeGroup(domain.SubscriptionResetTypeCalendar)
	}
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

func TestAdminResetQuota_CreatesQuotaResetRedeemLogWithLargestResetDimensionAmount(t *testing.T) {
	dailyLimit := 10.0
	weeklyLimit := 80.0
	monthlyLimit := 200.0
	group := &Group{
		ID:               20,
		Name:             "桥洞后宫",
		SubscriptionType: SubscriptionTypeStandard,
		DailyLimitUSD:    &dailyLimit,
		WeeklyLimitUSD:   &weeklyLimit,
		MonthlyLimitUSD:  &monthlyLimit,
	}

	testCases := []struct {
		name           string
		resetDaily     bool
		resetWeekly    bool
		resetMonthly   bool
		expectedResets []string
		expectedAmount float64
	}{
		{
			name:           "daily and weekly uses weekly amount",
			resetDaily:     true,
			resetWeekly:    true,
			expectedResets: []string{"daily", "weekly"},
			expectedAmount: 80,
		},
		{
			name:           "daily weekly and monthly uses monthly amount",
			resetDaily:     true,
			resetWeekly:    true,
			resetMonthly:   true,
			expectedResets: []string{"daily", "weekly", "monthly"},
			expectedAmount: 200,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{ID: 1, UserID: 10, GroupID: 20}}
			redeemRepo := &subscriptionConcurrencyRedeemRepoStub{}
			svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: group}, stub, nil, nil, nil, WithSubscriptionConcurrencyDependencies(nil, nil, nil, redeemRepo))
			resetAt := time.Date(2026, 7, 8, 17, 44, 49, 456, time.UTC)
			svc.now = func() time.Time { return resetAt }

			_, err := svc.AdminResetQuota(context.Background(), 1, tc.resetDaily, tc.resetWeekly, tc.resetMonthly)

			require.NoError(t, err)
			require.Equal(t, resetAt, stub.dailyStart)
			require.Equal(t, resetAt, stub.periodicStart)
			require.Len(t, redeemRepo.created, 1)
			require.Equal(t, RedeemTypeQuotaReset, redeemRepo.created[0].Type)
			require.Equal(t, tc.expectedAmount, redeemRepo.created[0].Value)
			require.Equal(t, StatusUsed, redeemRepo.created[0].Status)
			require.NotNil(t, redeemRepo.created[0].UsedBy)
			require.Equal(t, int64(10), *redeemRepo.created[0].UsedBy)
			require.NotNil(t, redeemRepo.created[0].UsedAt)
			require.Equal(t, resetAt, *redeemRepo.created[0].UsedAt)
			require.NotNil(t, redeemRepo.created[0].GroupID)
			require.Equal(t, int64(20), *redeemRepo.created[0].GroupID)

			var note struct {
				Schema        string    `json:"schema"`
				Event         string    `json:"event"`
				Reason        string    `json:"reason"`
				GroupID       int64     `json:"group_id"`
				GroupName     string    `json:"group_name"`
				ResetQuotaUSD float64   `json:"reset_quota_usd"`
				Resets        []string  `json:"resets"`
				OccurredAt    time.Time `json:"occurred_at"`
			}
			require.NoError(t, json.Unmarshal([]byte(redeemRepo.created[0].Notes), &note))
			require.Equal(t, "subscription_quota_event/v1", note.Schema)
			require.Equal(t, "quota_reset", note.Event)
			require.Equal(t, "admin_reset", note.Reason)
			require.Equal(t, int64(20), note.GroupID)
			require.Equal(t, "桥洞后宫", note.GroupName)
			require.Equal(t, tc.expectedResets, note.Resets)
			require.Equal(t, tc.expectedAmount, note.ResetQuotaUSD)
			require.Equal(t, resetAt, note.OccurredAt)
		})
	}
}

func TestGetResetOptions_UsesNinetyFivePercentThresholdForReachedLimits(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:             21,
		UserID:         109,
		GroupID:        209,
		Status:         SubscriptionStatusActive,
		ExpiresAt:      time.Now().Add(20 * 24 * time.Hour),
		DailyUsageUSD:  9.5,
		WeeklyUsageUSD: 18.99,
	}}
	dailyLimit := 10.0
	weeklyLimit := 20.0
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{
		ID:               209,
		SubscriptionType: SubscriptionTypeStandard,
		DailyLimitUSD:    &dailyLimit,
		WeeklyLimitUSD:   &weeklyLimit,
	}}, stub, nil, client, nil)
	client.SubscriptionPlan.Create().
		SetGroupID(209).
		SetName("weekly reset").
		SetPrice(7).
		SetValidityDays(7).
		SetValidityUnit("day").
		SetForSale(true).
		SetResetEnabled(true).
		SaveX(ctx)

	options, err := svc.GetResetOptions(ctx, 109, 209)

	require.NoError(t, err)
	require.Equal(t, []string{"daily"}, options.ReachedLimits)
	require.Len(t, options.Options, 1)
	require.Equal(t, "WASTEFUL_RESET", options.Options[0].Warning)
}

func TestGetResetOptions_UsesResetEnabledAndMarksWasteful(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:             10,
		UserID:         100,
		GroupID:        200,
		Status:         SubscriptionStatusActive,
		ExpiresAt:      time.Now().Add(20 * 24 * time.Hour),
		DailyUsageUSD:  10,
		WeeklyUsageUSD: 3,
	}}
	dailyLimit := 10.0
	weeklyLimit := 20.0
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{
		ID:               200,
		SubscriptionType: SubscriptionTypeStandard,
		DailyLimitUSD:    &dailyLimit,
		WeeklyLimitUSD:   &weeklyLimit,
	}}, stub, nil, client, nil)

	disabled := client.SubscriptionPlan.Create().
		SetGroupID(200).
		SetName("disabled reset").
		SetPrice(1).
		SetValidityDays(1).
		SetValidityUnit("day").
		SetForSale(true).
		SetResetEnabled(false).
		SetSortOrder(1).
		SaveX(ctx)
	enabledButNotForSale := client.SubscriptionPlan.Create().
		SetGroupID(200).
		SetName("weekly reset").
		SetPrice(7).
		SetValidityDays(7).
		SetValidityUnit("day").
		SetForSale(false).
		SetResetEnabled(true).
		SetSortOrder(2).
		SaveX(ctx)
	dailyOnly := client.SubscriptionPlan.Create().
		SetGroupID(200).
		SetName("daily reset").
		SetPrice(1).
		SetValidityDays(1).
		SetValidityUnit("day").
		SetForSale(true).
		SetResetEnabled(true).
		SetSortOrder(3).
		SaveX(ctx)

	options, err := svc.GetResetOptions(ctx, 100, 200)

	require.NoError(t, err)
	require.Equal(t, []string{"daily"}, options.ReachedLimits)
	require.Len(t, options.Options, 2)
	require.Equal(t, enabledButNotForSale.ID, options.Options[0].PlanID)
	require.Equal(t, "WASTEFUL_RESET", options.Options[0].Warning)
	require.Equal(t, 7, options.Options[0].RequiredRemainingDays)
	require.Equal(t, dailyOnly.ID, options.Options[1].PlanID)
	require.Empty(t, options.Options[1].Warning)
	require.Equal(t, 2, options.Options[1].RequiredRemainingDays)
	for _, option := range options.Options {
		require.NotEqual(t, disabled.ID, option.PlanID)
	}
}

func TestGetResetOptions_AvailabilityUsesTwentyFourHourRemainingAfterDeduction(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:            18,
		UserID:        107,
		GroupID:       207,
		Status:        SubscriptionStatusActive,
		ExpiresAt:     time.Now().Add(2*24*time.Hour + 12*time.Hour),
		DailyUsageUSD: 10,
	}}
	dailyLimit := 10.0
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{
		ID:               207,
		SubscriptionType: SubscriptionTypeStandard,
		DailyLimitUSD:    &dailyLimit,
	}}, stub, nil, client, nil)
	client.SubscriptionPlan.Create().
		SetGroupID(207).
		SetName("一天重置包").
		SetPrice(1).
		SetValidityDays(1).
		SetValidityUnit("day").
		SetForSale(true).
		SetResetEnabled(true).
		SaveX(ctx)

	options, err := svc.GetResetOptions(ctx, 107, 207)

	require.NoError(t, err)
	require.Len(t, options.Options, 1)
	require.True(t, options.Options[0].Available)
	require.Equal(t, 2, options.Options[0].RequiredRemainingDays)
}

func TestGetResetOptions_FiltersResetDimensionsToConfiguredLimits(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:              15,
		UserID:          104,
		GroupID:         204,
		Status:          SubscriptionStatusActive,
		ExpiresAt:       time.Now().Add(40 * 24 * time.Hour),
		DailyUsageUSD:   10,
		MonthlyUsageUSD: 50,
	}}
	dailyLimit := 10.0
	monthlyLimit := 50.0
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{
		ID:               204,
		SubscriptionType: SubscriptionTypeStandard,
		DailyLimitUSD:    &dailyLimit,
		MonthlyLimitUSD:  &monthlyLimit,
	}}, stub, nil, client, nil)
	plan := client.SubscriptionPlan.Create().
		SetGroupID(204).
		SetName("monthly reset without weekly limit").
		SetPrice(30).
		SetValidityDays(30).
		SetValidityUnit("day").
		SetForSale(true).
		SetResetEnabled(true).
		SaveX(ctx)

	options, err := svc.GetResetOptions(ctx, 104, 204)

	require.NoError(t, err)
	require.Len(t, options.Options, 1)
	require.Equal(t, plan.ID, options.Options[0].PlanID)
	require.Equal(t, []string{"daily", "monthly"}, options.Options[0].Resets)
}

func TestSubscriptionResetPlanValidityUnitUsesPaymentDaySemantics(t *testing.T) {
	tests := []struct {
		name                  string
		validityDays          int
		validityUnit          string
		expectedDays          int
		expectedRequiredDays  int
		expectedResets        []string
		expectedResetQuotaUSD float64
		dailyUsageUSD         float64
		weeklyUsageUSD        float64
		monthlyUsageUSD       float64
	}{
		{
			name:                  "day",
			validityDays:          1,
			validityUnit:          "day",
			expectedDays:          1,
			expectedRequiredDays:  2,
			expectedResets:        []string{"daily"},
			expectedResetQuotaUSD: 10,
			dailyUsageUSD:         10,
		},
		{
			name:                  "week is seven days",
			validityDays:          1,
			validityUnit:          "week",
			expectedDays:          7,
			expectedRequiredDays:  7,
			expectedResets:        []string{"daily", "weekly"},
			expectedResetQuotaUSD: 70,
			weeklyUsageUSD:        70,
		},
		{
			name:                  "month uses thirty day project definition",
			validityDays:          1,
			validityUnit:          "month",
			expectedDays:          30,
			expectedRequiredDays:  30,
			expectedResets:        []string{"daily", "weekly", "monthly"},
			expectedResetQuotaUSD: 300,
			monthlyUsageUSD:       300,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			client := newResetQuotaEntClient(t)
			now := time.Now().Truncate(time.Second)
			boundaryExpiresAt := now.Add(time.Duration(tc.expectedRequiredDays)*24*time.Hour - 12*time.Hour)
			stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
				ID:              30,
				UserID:          130,
				GroupID:         230,
				Status:          SubscriptionStatusActive,
				ExpiresAt:       boundaryExpiresAt,
				DailyUsageUSD:   tc.dailyUsageUSD,
				WeeklyUsageUSD:  tc.weeklyUsageUSD,
				MonthlyUsageUSD: tc.monthlyUsageUSD,
			}}
			redeemRepo := &subscriptionConcurrencyRedeemRepoStub{}
			dailyLimit := 10.0
			weeklyLimit := 70.0
			monthlyLimit := 300.0
			group := &Group{
				ID:               230,
				Name:             "validity-unit-reset",
				SubscriptionType: SubscriptionTypeStandard,
				DailyLimitUSD:    &dailyLimit,
				WeeklyLimitUSD:   &weeklyLimit,
				MonthlyLimitUSD:  &monthlyLimit,
			}
			svc := NewSubscriptionService(
				&subscriptionGroupRepoStub{group: group},
				stub,
				nil,
				client,
				nil,
				WithSubscriptionConcurrencyDependencies(nil, nil, nil, redeemRepo),
			)
			plan := client.SubscriptionPlan.Create().
				SetGroupID(230).
				SetName(tc.name).
				SetPrice(1).
				SetValidityDays(tc.validityDays).
				SetValidityUnit(tc.validityUnit).
				SetForSale(true).
				SetResetEnabled(true).
				SaveX(ctx)

			boundaryOptions, err := svc.GetResetOptions(ctx, 130, 230)
			require.NoError(t, err)
			require.Len(t, boundaryOptions.Options, 1)
			boundaryOption := boundaryOptions.Options[0]
			require.Equal(t, plan.ID, boundaryOption.PlanID)
			require.Equal(t, tc.expectedDays, boundaryOption.CostDays)
			require.Equal(t, tc.expectedRequiredDays, boundaryOption.RequiredRemainingDays)
			require.Equal(t, tc.expectedResets, boundaryOption.Resets)
			require.False(t, boundaryOption.Available, "边界剩余时长不足时不应允许重置")

			previousExpiresAt := now.Add(120 * 24 * time.Hour)
			stub.sub.ExpiresAt = previousExpiresAt
			availableOptions, err := svc.GetResetOptions(ctx, 130, 230)
			require.NoError(t, err)
			require.Len(t, availableOptions.Options, 1)
			require.True(t, availableOptions.Options[0].Available)
			require.Equal(t, tc.expectedDays, availableOptions.Options[0].CostDays)
			require.Equal(t, tc.expectedResets, availableOptions.Options[0].Resets)

			result, err := svc.UserResetQuotaByPlan(ctx, 130, 230, plan.ID)
			require.NoError(t, err)
			require.Equal(t, tc.expectedDays, result.DaysConsumed)
			require.Equal(t, tc.expectedResets, result.Resets)
			require.Equal(t, previousExpiresAt, result.PreviousExpiresAt)
			require.Equal(t, previousExpiresAt.AddDate(0, 0, -tc.expectedDays), result.NewExpiresAt)
			require.Equal(t, result.NewExpiresAt, stub.sub.ExpiresAt)
			require.Contains(t, result.Note, fmt.Sprintf("消耗%d天", tc.expectedDays))
			require.Equal(t, tc.expectedDays >= 1, stub.resetDailyCalled)
			require.Equal(t, tc.expectedDays >= 7, stub.resetWeeklyCalled)
			require.Equal(t, tc.expectedDays >= 30, stub.resetMonthlyCalled)

			require.Len(t, redeemRepo.created, 2)
			deductionRecord := redeemRepo.created[0]
			require.Equal(t, RedeemTypeSubscriptionDeduct, deductionRecord.Type)
			require.Equal(t, -float64(tc.expectedDays), deductionRecord.Value)
			require.Equal(t, tc.expectedDays, deductionRecord.ValidityDays)
			var deductionNote subscriptionQuotaEventNote
			require.NoError(t, json.Unmarshal([]byte(deductionRecord.Notes), &deductionNote))
			require.Equal(t, tc.expectedDays, deductionNote.DeductedDays)
			require.Equal(t, tc.expectedResets, deductionNote.Resets)
			require.Equal(t, previousExpiresAt.UTC(), deductionNote.PreviousExpiresAt)
			require.Equal(t, result.NewExpiresAt.UTC(), deductionNote.NewExpiresAt)

			resetRecord := redeemRepo.created[1]
			require.Equal(t, RedeemTypeQuotaReset, resetRecord.Type)
			require.Equal(t, tc.expectedResetQuotaUSD, resetRecord.Value)
			require.Equal(t, tc.expectedDays, resetRecord.ValidityDays)
			var resetNote subscriptionQuotaEventNote
			require.NoError(t, json.Unmarshal([]byte(resetRecord.Notes), &resetNote))
			require.Equal(t, tc.expectedDays, resetNote.ConsumedDays)
			require.Equal(t, tc.expectedResetQuotaUSD, resetNote.ResetQuotaUSD)
			require.Equal(t, tc.expectedResets, resetNote.Resets)
			require.Equal(t, previousExpiresAt.UTC(), resetNote.PreviousExpiresAt)
			require.Equal(t, result.NewExpiresAt.UTC(), resetNote.NewExpiresAt)
		})
	}
}

func TestUserResetQuotaByPlan_AllowsResetWhenUsageReachesNinetyFivePercent(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	previousExpiresAt := time.Now().Add(20 * 24 * time.Hour).Truncate(time.Second)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:            22,
		UserID:        110,
		GroupID:       210,
		Status:        SubscriptionStatusActive,
		ExpiresAt:     previousExpiresAt,
		DailyUsageUSD: 9.5,
	}}
	dailyLimit := 10.0
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{
		ID:               210,
		Name:             "threshold-reset",
		SubscriptionType: SubscriptionTypeStandard,
		DailyLimitUSD:    &dailyLimit,
	}}, stub, nil, client, nil)
	plan := client.SubscriptionPlan.Create().
		SetGroupID(210).
		SetName("一天重置包").
		SetPrice(1).
		SetValidityDays(1).
		SetValidityUnit("day").
		SetForSale(true).
		SetResetEnabled(true).
		SaveX(ctx)

	result, err := svc.UserResetQuotaByPlan(ctx, 110, 210, plan.ID)

	require.NoError(t, err)
	require.Equal(t, 1, result.DaysConsumed)
	require.Equal(t, []string{"daily"}, result.Resets)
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

func TestUserResetQuotaByPlan_ReturnsExpiryAndPersistsNotes(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	previousExpiresAt := time.Now().Add(20 * 24 * time.Hour).Truncate(time.Second)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:             12,
		UserID:         102,
		GroupID:        202,
		Status:         SubscriptionStatusActive,
		ExpiresAt:      previousExpiresAt,
		DailyUsageUSD:  10,
		WeeklyUsageUSD: 80,
		Notes:          "existing note",
	}}
	redeemRepo := &subscriptionConcurrencyRedeemRepoStub{}
	dailyLimit := 10.0
	weeklyLimit := 80.0
	monthlyLimit := 200.0
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{
		ID:               202,
		Name:             "桥洞后宫",
		SubscriptionType: SubscriptionTypeStandard,
		DailyLimitUSD:    &dailyLimit,
		WeeklyLimitUSD:   &weeklyLimit,
		MonthlyLimitUSD:  &monthlyLimit,
	}}, stub, nil, client, nil, WithSubscriptionConcurrencyDependencies(nil, nil, nil, redeemRepo))
	plan := client.SubscriptionPlan.Create().
		SetGroupID(202).
		SetName("月卡").
		SetPrice(1).
		SetValidityDays(7).
		SetValidityUnit("day").
		SetForSale(true).
		SetResetEnabled(true).
		SaveX(ctx)

	result, err := svc.UserResetQuotaByPlan(ctx, 102, 202, plan.ID)

	require.NoError(t, err)
	require.Equal(t, previousExpiresAt, result.PreviousExpiresAt)
	require.Equal(t, stub.sub.ExpiresAt, result.NewExpiresAt)
	require.Equal(t, 7, result.DaysConsumed)
	require.Equal(t, []string{"daily", "weekly"}, result.Resets)
	require.Contains(t, result.Note, "月卡")
	require.Contains(t, result.Note, "消耗7天")
	require.Contains(t, result.Note, "daily")
	require.Len(t, redeemRepo.created, 2)
	require.Equal(t, RedeemTypeSubscriptionDeduct, redeemRepo.created[0].Type)
	require.Equal(t, float64(-7), redeemRepo.created[0].Value)
	require.NotNil(t, redeemRepo.created[0].GroupID)
	require.Equal(t, int64(202), *redeemRepo.created[0].GroupID)
	require.Equal(t, 7, redeemRepo.created[0].ValidityDays)

	type quotaResetNoteJSON struct {
		Schema               string    `json:"schema"`
		Event                string    `json:"event"`
		Reason               string    `json:"reason"`
		PlanName             string    `json:"plan_name"`
		GroupID              int64     `json:"group_id"`
		GroupName            string    `json:"group_name"`
		GroupDailyLimitUSD   float64   `json:"group_daily_limit_usd"`
		GroupWeeklyLimitUSD  float64   `json:"group_weekly_limit_usd"`
		GroupMonthlyLimitUSD float64   `json:"group_monthly_limit_usd"`
		ResetQuotaUSD        float64   `json:"reset_quota_usd"`
		ConsumedDays         int       `json:"consumed_days"`
		DeductedDays         int       `json:"deducted_days"`
		Resets               []string  `json:"resets"`
		PreviousExpiresAt    time.Time `json:"previous_expires_at"`
		NewExpiresAt         time.Time `json:"new_expires_at"`
		OccurredAt           time.Time `json:"occurred_at"`
	}

	var deductNote quotaResetNoteJSON
	require.NoError(t, json.Unmarshal([]byte(redeemRepo.created[0].Notes), &deductNote))
	require.Equal(t, "subscription_quota_event/v1", deductNote.Schema)
	require.Equal(t, "subscription_deduct", deductNote.Event)
	require.Equal(t, "quota_reset", deductNote.Reason)
	require.Equal(t, "月卡", deductNote.PlanName)
	require.Equal(t, int64(202), deductNote.GroupID)
	require.Equal(t, "桥洞后宫", deductNote.GroupName)
	require.Equal(t, 10.0, deductNote.GroupDailyLimitUSD)
	require.Equal(t, 80.0, deductNote.GroupWeeklyLimitUSD)
	require.Equal(t, 200.0, deductNote.GroupMonthlyLimitUSD)
	require.Equal(t, 7, deductNote.DeductedDays)
	require.Equal(t, []string{"daily", "weekly"}, deductNote.Resets)
	require.Equal(t, previousExpiresAt.UTC(), deductNote.PreviousExpiresAt.UTC())
	require.Equal(t, result.NewExpiresAt.UTC(), deductNote.NewExpiresAt.UTC())
	require.False(t, deductNote.OccurredAt.IsZero())

	require.Equal(t, RedeemTypeQuotaReset, redeemRepo.created[1].Type)
	require.Equal(t, 80.0, redeemRepo.created[1].Value)
	require.NotNil(t, redeemRepo.created[1].GroupID)
	require.Equal(t, int64(202), *redeemRepo.created[1].GroupID)
	require.Equal(t, 7, redeemRepo.created[1].ValidityDays)

	var resetNote quotaResetNoteJSON
	require.NoError(t, json.Unmarshal([]byte(redeemRepo.created[1].Notes), &resetNote))
	require.Equal(t, "subscription_quota_event/v1", resetNote.Schema)
	require.Equal(t, "quota_reset", resetNote.Event)
	require.Equal(t, "月卡", resetNote.PlanName)
	require.Equal(t, int64(202), resetNote.GroupID)
	require.Equal(t, "桥洞后宫", resetNote.GroupName)
	require.Equal(t, 10.0, resetNote.GroupDailyLimitUSD)
	require.Equal(t, 80.0, resetNote.GroupWeeklyLimitUSD)
	require.Equal(t, 200.0, resetNote.GroupMonthlyLimitUSD)
	require.Equal(t, 80.0, resetNote.ResetQuotaUSD)
	require.Equal(t, 7, resetNote.ConsumedDays)
	require.Equal(t, []string{"daily", "weekly"}, resetNote.Resets)
	require.Equal(t, previousExpiresAt.UTC(), resetNote.PreviousExpiresAt.UTC())
	require.Equal(t, result.NewExpiresAt.UTC(), resetNote.NewExpiresAt.UTC())
	require.False(t, resetNote.OccurredAt.IsZero())
	require.Contains(t, stub.updatedNotes, "existing note")
	require.Contains(t, stub.updatedNotes, result.Note)
	require.Contains(t, stub.updatedNotes, previousExpiresAt.UTC().Format(time.RFC3339))
	require.Contains(t, stub.updatedNotes, result.NewExpiresAt.UTC().Format(time.RFC3339))
}

func TestUserResetQuotaByPlan_ThreeDayResetConsumesPlanDays(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	previousExpiresAt := time.Now().Add(6*24*time.Hour + 10*time.Hour).Truncate(time.Second)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:            16,
		UserID:        105,
		GroupID:       205,
		Status:        SubscriptionStatusActive,
		ExpiresAt:     previousExpiresAt,
		DailyUsageUSD: 10,
	}}
	dailyLimit := 10.0
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{
		ID:               205,
		Name:             "three-day-reset",
		SubscriptionType: SubscriptionTypeStandard,
		DailyLimitUSD:    &dailyLimit,
	}}, stub, nil, client, nil)
	plan := client.SubscriptionPlan.Create().
		SetGroupID(205).
		SetName("三天重置包").
		SetPrice(1).
		SetValidityDays(3).
		SetValidityUnit("day").
		SetForSale(true).
		SetResetEnabled(true).
		SaveX(ctx)

	result, err := svc.UserResetQuotaByPlan(ctx, 105, 205, plan.ID)

	require.NoError(t, err)
	require.Equal(t, 3, result.DaysConsumed)
	require.WithinDuration(t, previousExpiresAt.AddDate(0, 0, -3), result.NewExpiresAt, time.Second)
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

func TestUserResetQuotaByPlan_DailyResetRequiresMoreThanTwentyFourHoursAfterDeduction(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	dailyLimit := 10.0
	group := &Group{
		ID:               206,
		Name:             "daily-reset-boundary",
		SubscriptionType: SubscriptionTypeStandard,
		DailyLimitUSD:    &dailyLimit,
	}
	plan := client.SubscriptionPlan.Create().
		SetGroupID(206).
		SetName("一天重置包").
		SetPrice(1).
		SetValidityDays(1).
		SetValidityUnit("day").
		SetForSale(true).
		SetResetEnabled(true).
		SaveX(ctx)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:            17,
		UserID:        106,
		GroupID:       206,
		Status:        SubscriptionStatusActive,
		ExpiresAt:     time.Now().Add(2*24*time.Hour + 12*time.Hour),
		DailyUsageUSD: 10,
	}}
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: group}, stub, nil, client, nil)

	result, err := svc.UserResetQuotaByPlan(ctx, 106, 206, plan.ID)

	require.NoError(t, err)
	require.Equal(t, 1, result.DaysConsumed)
	require.Greater(t, result.NewExpiresAt.Sub(time.Now()), 24*time.Hour)
}

func TestUserResetQuotaByPlan_ReturnsForUpdateError(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	dbErr := errors.New("db unavailable")
	stub := &resetQuotaUserSubRepoStub{forUpdateErr: dbErr}
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{}}, stub, nil, client, nil)

	_, err := svc.UserResetQuotaByPlan(ctx, 103, 203, 1)

	require.ErrorIs(t, err, dbErr)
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

func TestResetQuotaWindows_WeeklyPlanDeductsMonthlyUsageWithoutMovingMonthlyWindow(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	user := client.User.Create().
		SetEmail("reset-weekly-parent-window@example.com").
		SetPasswordHash("hash").
		SaveX(ctx)
	groupEntity := client.Group.Create().
		SetName("reset-weekly-parent-window").
		SetSubscriptionType(SubscriptionTypeStandard).
		SetDailyLimitUsd(10).
		SetWeeklyLimitUsd(70).
		SetMonthlyLimitUsd(200).
		SaveX(ctx)
	windowStart := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	row := client.UserSubscription.Create().
		SetUserID(user.ID).
		SetGroupID(groupEntity.ID).
		SetStartsAt(windowStart.Add(-24 * time.Hour)).
		SetExpiresAt(windowStart.Add(30 * 24 * time.Hour)).
		SetStatus(SubscriptionStatusActive).
		SetDailyWindowStart(windowStart).
		SetWeeklyWindowStart(windowStart).
		SetMonthlyWindowStart(windowStart).
		SetDailyUsageUsd(10).
		SetWeeklyUsageUsd(70).
		SetMonthlyUsageUsd(200).
		SaveX(ctx)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:                 row.ID,
		DailyWindowStart:   &windowStart,
		WeeklyWindowStart:  &windowStart,
		MonthlyWindowStart: &windowStart,
		DailyUsageUSD:      10,
		WeeklyUsageUSD:     70,
		MonthlyUsageUSD:    200,
	}}
	dailyLimit := 10.0
	weeklyLimit := 70.0
	monthlyLimit := 200.0
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{}}, stub, nil, client, nil)
	sub := &UserSubscription{ID: row.ID, WeeklyUsageUSD: 70, MonthlyUsageUSD: 200}
	group := &Group{DailyLimitUSD: &dailyLimit, WeeklyLimitUSD: &weeklyLimit, MonthlyLimitUSD: &monthlyLimit}

	resetBefore := time.Now()
	err := svc.resetQuotaWindows(ctx, client, sub, group, 7, resetBefore)
	resetAfter := time.Now()

	require.NoError(t, err)
	require.Equal(t, 1, stub.resetUsageWindowsCalls)
	require.True(t, stub.resetDailyCalled)
	require.True(t, stub.resetWeeklyCalled)
	require.False(t, stub.resetMonthlyCalled)
	require.NotNil(t, stub.sub.DailyWindowStart)
	require.NotNil(t, stub.sub.WeeklyWindowStart)
	require.Equal(t, resetBefore, *stub.sub.DailyWindowStart)
	require.False(t, stub.periodicStart.Before(resetBefore))
	require.False(t, stub.periodicStart.After(resetAfter))
	require.Equal(t, stub.periodicStart, *stub.sub.WeeklyWindowStart)
	require.Equal(t, windowStart, *stub.sub.MonthlyWindowStart)
	after := client.UserSubscription.GetX(ctx, row.ID)
	require.Equal(t, 130.0, after.MonthlyUsageUsd)
	require.Equal(t, windowStart, *after.MonthlyWindowStart)
}

func TestResetQuotaWindows_DailyPlanDeductsParentUsageWithoutMovingParentWindows(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	user := client.User.Create().
		SetEmail("reset-daily-parent-window@example.com").
		SetPasswordHash("hash").
		SaveX(ctx)
	groupEntity := client.Group.Create().
		SetName("reset-daily-parent-window").
		SetSubscriptionType(SubscriptionTypeStandard).
		SetDailyLimitUsd(10).
		SetWeeklyLimitUsd(70).
		SetMonthlyLimitUsd(200).
		SaveX(ctx)
	windowStart := time.Date(2026, 1, 3, 4, 5, 6, 0, time.UTC)
	row := client.UserSubscription.Create().
		SetUserID(user.ID).
		SetGroupID(groupEntity.ID).
		SetStartsAt(windowStart.Add(-24 * time.Hour)).
		SetExpiresAt(windowStart.Add(30 * 24 * time.Hour)).
		SetStatus(SubscriptionStatusActive).
		SetDailyWindowStart(windowStart).
		SetWeeklyWindowStart(windowStart).
		SetMonthlyWindowStart(windowStart).
		SetDailyUsageUsd(10).
		SetWeeklyUsageUsd(70).
		SetMonthlyUsageUsd(200).
		SaveX(ctx)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:                 row.ID,
		DailyWindowStart:   &windowStart,
		WeeklyWindowStart:  &windowStart,
		MonthlyWindowStart: &windowStart,
		DailyUsageUSD:      10,
		WeeklyUsageUSD:     70,
		MonthlyUsageUSD:    200,
	}}
	dailyLimit := 10.0
	weeklyLimit := 70.0
	monthlyLimit := 200.0
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{}}, stub, nil, client, nil)
	sub := &UserSubscription{ID: row.ID, WeeklyUsageUSD: 70, MonthlyUsageUSD: 200}
	group := &Group{DailyLimitUSD: &dailyLimit, WeeklyLimitUSD: &weeklyLimit, MonthlyLimitUSD: &monthlyLimit}

	resetBefore := time.Now()
	err := svc.resetQuotaWindows(ctx, client, sub, group, 1, resetBefore)

	require.NoError(t, err)
	require.Equal(t, 1, stub.resetUsageWindowsCalls)
	require.True(t, stub.resetDailyCalled)
	require.False(t, stub.resetWeeklyCalled)
	require.False(t, stub.resetMonthlyCalled)
	require.NotNil(t, stub.sub.DailyWindowStart)
	require.Equal(t, resetBefore, *stub.sub.DailyWindowStart)
	require.Equal(t, windowStart, *stub.sub.WeeklyWindowStart)
	require.Equal(t, windowStart, *stub.sub.MonthlyWindowStart)
	after := client.UserSubscription.GetX(ctx, row.ID)
	require.Equal(t, 60.0, after.WeeklyUsageUsd)
	require.Equal(t, 190.0, after.MonthlyUsageUsd)
	require.Equal(t, windowStart, *after.WeeklyWindowStart)
	require.Equal(t, windowStart, *after.MonthlyWindowStart)
}

func TestResetQuotaWindows_ExternalTxRollbackRollsBackParentWindowDeductions(t *testing.T) {
	ctx := context.Background()
	client := newResetQuotaEntClient(t)
	user := client.User.Create().
		SetEmail("reset-window-rollback@example.com").
		SetPasswordHash("hash").
		SaveX(ctx)
	groupEntity := client.Group.Create().
		SetName("reset-window-rollback").
		SetSubscriptionType(SubscriptionTypeStandard).
		SetDailyLimitUsd(10).
		SetWeeklyLimitUsd(70).
		SetMonthlyLimitUsd(300).
		SaveX(ctx)
	now := time.Now()
	row := client.UserSubscription.Create().
		SetUserID(user.ID).
		SetGroupID(groupEntity.ID).
		SetStartsAt(now.Add(-24 * time.Hour)).
		SetExpiresAt(now.Add(10 * 24 * time.Hour)).
		SetStatus(SubscriptionStatusActive).
		SetDailyUsageUsd(10).
		SetWeeklyUsageUsd(40).
		SetMonthlyUsageUsd(100).
		SaveX(ctx)

	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)
	svc := NewSubscriptionService(&subscriptionGroupRepoStub{group: &Group{}}, &resetQuotaUserSubRepoStub{}, nil, client, nil)
	dailyLimit := 10.0
	weeklyLimit := 70.0
	monthlyLimit := 300.0
	sub := &UserSubscription{ID: row.ID, WeeklyUsageUSD: 40, MonthlyUsageUSD: 100}
	group := &Group{DailyLimitUSD: &dailyLimit, WeeklyLimitUSD: &weeklyLimit, MonthlyLimitUSD: &monthlyLimit}

	err = svc.resetQuotaWindows(txCtx, client, sub, group, 1, now)
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())

	after := client.UserSubscription.GetX(ctx, row.ID)
	require.Equal(t, 40.0, after.WeeklyUsageUsd)
	require.Equal(t, 100.0, after.MonthlyUsageUsd)
}

func TestCheckAndActivateWindow_ActivatesOnlyPendingDimensions(t *testing.T) {
	weeklyStart := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	monthlyStart := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:                 51,
		UserID:             10,
		GroupID:            20,
		DailyWindowStart:   nil,
		WeeklyWindowStart:  &weeklyStart,
		MonthlyWindowStart: &monthlyStart,
	}}
	svc := newResetQuotaSvc(stub)
	activatedAt := time.Date(2026, 7, 9, 18, 45, 50, 789, time.UTC)
	svc.now = func() time.Time { return activatedAt }

	err := svc.CheckAndActivateWindow(context.Background(), stub.sub)

	require.NoError(t, err)
	require.True(t, stub.activatePendingCalled)
	require.True(t, stub.activatePendingDaily)
	require.False(t, stub.activatePendingWeekly)
	require.False(t, stub.activatePendingMonth)
	require.Equal(t, timezone.StartOfDay(activatedAt), stub.activatePendingDailyAt)
	require.NotNil(t, stub.sub.DailyWindowStart)
	require.Equal(t, timezone.StartOfDay(activatedAt), *stub.sub.DailyWindowStart)
	require.Equal(t, weeklyStart, *stub.sub.WeeklyWindowStart)
	require.Equal(t, monthlyStart, *stub.sub.MonthlyWindowStart)
}

func TestValidateAndCheckLimits_AllowsPendingWindowWithStaleUsage(t *testing.T) {
	limit := 10.0
	sub := &UserSubscription{
		Status:           SubscriptionStatusActive,
		ExpiresAt:        time.Now().Add(time.Hour),
		DailyWindowStart: nil,
		DailyUsageUSD:    99,
	}
	group := &Group{DailyLimitUSD: &limit}
	svc := NewSubscriptionService(groupRepoNoop{}, userSubRepoNoop{}, nil, nil, nil)

	needsMaintenance, err := svc.ValidateAndCheckLimits(sub, group)

	require.NoError(t, err)
	require.True(t, needsMaintenance)
	require.Equal(t, 0.0, sub.DailyUsageUSD)
}

func TestCheckAndResetWindows_ExpiredWindowAdvancesFromHistoricalAnchor(t *testing.T) {
	maintenanceAt := time.Date(2026, 5, 21, 14, 35, 12, 0, time.UTC)
	expiredDaily := maintenanceAt.Add(-25 * time.Hour)
	weeklyStart := maintenanceAt.Add(-2 * time.Hour).Truncate(time.Second)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:                52,
		UserID:            10,
		GroupID:           20,
		StartsAt:          maintenanceAt.Add(-48 * time.Hour),
		ExpiresAt:         maintenanceAt.Add(48 * time.Hour),
		DailyUsageUSD:     9,
		WeeklyUsageUSD:    2,
		DailyWindowStart:  &expiredDaily,
		WeeklyWindowStart: &weeklyStart,
	}}
	svc := newResetQuotaSvc(stub)
	svc.now = func() time.Time { return maintenanceAt }

	err := svc.CheckAndResetWindows(context.Background(), stub.sub)

	require.NoError(t, err)
	require.True(t, stub.resetDailyCalled)
	require.Equal(t, 0.0, stub.sub.DailyUsageUSD)
	require.NotNil(t, stub.sub.DailyWindowStart)
	require.Equal(t, timezone.StartOfDay(maintenanceAt), *stub.sub.DailyWindowStart)
	require.False(t, stub.resetWeeklyCalled)
	require.Equal(t, weeklyStart, *stub.sub.WeeklyWindowStart)
}

func TestSelectAPIKeyGroupCandidates_SynchronizesExpiredWindowBeforeReturning(t *testing.T) {
	limit := 1.0
	now := time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC)
	expiredDaily := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	weeklyStart := now.Add(-2 * time.Hour).Truncate(time.Second)
	group := &Group{
		ID:               20,
		Status:           StatusActive,
		SubscriptionType: SubscriptionTypeSubscription,
		DailyLimitUSD:    &limit,
	}
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:                 52,
		UserID:             10,
		GroupID:            group.ID,
		Group:              group,
		Status:             SubscriptionStatusActive,
		StartsAt:           expiredDaily,
		ExpiresAt:          time.Now().Add(48 * time.Hour),
		DailyUsageUSD:      limit + 1,
		WeeklyUsageUSD:     2,
		DailyWindowStart:   &expiredDaily,
		WeeklyWindowStart:  &weeklyStart,
		MonthlyWindowStart: &weeklyStart,
	}}
	svc := NewSubscriptionService(groupRepoNoop{}, stub, nil, nil, nil)
	svc.now = func() time.Time { return now }
	apiKey := &APIKey{Group: group}
	user := &User{ID: stub.sub.UserID, Balance: 1}
	selections, err := SelectAPIKeyGroupCandidates(context.Background(), apiKey, user, svc, false)

	require.NoError(t, err)
	require.Len(t, selections, 1)
	require.True(t, stub.resetDailyCalled)
	require.Equal(t, 0.0, stub.sub.DailyUsageUSD)
	require.NotNil(t, stub.sub.DailyWindowStart)
	require.Equal(t, timezone.StartOfDay(now), *stub.sub.DailyWindowStart)
	require.NotNil(t, selections[0].Subscription.DailyWindowStart)
	require.Equal(t, *stub.sub.DailyWindowStart, *selections[0].Subscription.DailyWindowStart)
	require.Equal(t, 0.0, selections[0].Subscription.DailyUsageUSD)
	require.False(t, stub.resetWeeklyCalled)
	require.Equal(t, weeklyStart, *stub.sub.WeeklyWindowStart)
}

func TestDoWindowMaintenance_QueuedActivationUsesCapturedRequestTime(t *testing.T) {
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:                 53,
		UserID:             10,
		GroupID:            20,
		Group:              resetTypeGroup(domain.SubscriptionResetTypeRequest),
		DailyWindowStart:   nil,
		WeeklyWindowStart:  nil,
		MonthlyWindowStart: nil,
	}}
	svc := newResetQuotaSvc(stub)
	queue := NewSubscriptionMaintenanceQueue(1, 2)
	svc.maintenanceQueue = queue

	blockerStarted := make(chan struct{})
	releaseBlocker := make(chan struct{})
	require.NoError(t, queue.TryEnqueue(func() {
		close(blockerStarted)
		<-releaseBlocker
	}))
	<-blockerStarted

	requestBefore := time.Now()
	svc.DoWindowMaintenance(stub.sub)
	requestAfter := time.Now()

	time.Sleep(50 * time.Millisecond)
	close(releaseBlocker)
	queue.Stop()

	require.True(t, stub.activateWindowsCalled)
	require.False(t, stub.activatePendingCalled)
	require.NotNil(t, stub.sub.DailyWindowStart)
	require.NotNil(t, stub.sub.WeeklyWindowStart)
	require.NotNil(t, stub.sub.MonthlyWindowStart)
	// Request reset activates all windows atomically at the captured request time.
	require.Equal(t, stub.activateWindowsPeriod, stub.activateWindowsDaily)
	require.False(t, stub.activateWindowsPeriod.Before(requestBefore))
	require.False(t, stub.activateWindowsPeriod.After(requestAfter))
	require.Equal(t, stub.activateWindowsDaily, *stub.sub.DailyWindowStart)
	require.Equal(t, stub.activateWindowsPeriod, *stub.sub.WeeklyWindowStart)
	require.Equal(t, stub.activateWindowsPeriod, *stub.sub.MonthlyWindowStart)
}

func TestCheckAndActivateWindow_CalendarUsesSeparateWeeklyMonthlyBoundaries(t *testing.T) {
	activatedAt := time.Date(2026, 8, 20, 13, 45, 0, 0, timezone.Location())
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:      53,
		UserID:  10,
		GroupID: 20,
		Group:   resetTypeGroup(domain.SubscriptionResetTypeCalendar),
	}}
	svc := newResetQuotaSvc(stub)
	svc.now = func() time.Time { return activatedAt }

	require.NoError(t, svc.CheckAndActivateWindow(context.Background(), stub.sub))

	require.False(t, stub.activateWindowsCalled)
	require.True(t, stub.activatePendingCalled)
	require.NotNil(t, stub.sub.DailyWindowStart)
	require.NotNil(t, stub.sub.WeeklyWindowStart)
	require.NotNil(t, stub.sub.MonthlyWindowStart)
	require.Equal(t, timezone.StartOfDay(activatedAt), *stub.sub.DailyWindowStart)
	require.Equal(t, timezone.StartOfWeek(activatedAt), *stub.sub.WeeklyWindowStart)
	require.Equal(t, timezone.StartOfMonth(activatedAt), *stub.sub.MonthlyWindowStart)
	require.NotEqual(t, *stub.sub.WeeklyWindowStart, *stub.sub.MonthlyWindowStart)
}

func TestDoWindowMaintenance_QueuedExpiredWindowAdvancesHistoricalAnchor(t *testing.T) {
	now := time.Now()
	expiredDaily := now.Add(-25 * time.Hour)
	weeklyStart := now.Add(-2 * time.Hour).Truncate(time.Second)
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:                 54,
		UserID:             10,
		GroupID:            20,
		StartsAt:           now.Add(-48 * time.Hour),
		ExpiresAt:          now.Add(48 * time.Hour),
		DailyUsageUSD:      9,
		WeeklyUsageUSD:     2,
		DailyWindowStart:   &expiredDaily,
		WeeklyWindowStart:  &weeklyStart,
		MonthlyWindowStart: &weeklyStart,
	}}
	svc := newResetQuotaSvc(stub)
	queue := NewSubscriptionMaintenanceQueue(1, 2)
	svc.maintenanceQueue = queue

	blockerStarted := make(chan struct{})
	releaseBlocker := make(chan struct{})
	require.NoError(t, queue.TryEnqueue(func() {
		close(blockerStarted)
		<-releaseBlocker
	}))
	<-blockerStarted

	maintenanceBefore := time.Now()
	svc.DoWindowMaintenance(stub.sub)
	maintenanceAfter := time.Now()

	time.Sleep(50 * time.Millisecond)
	close(releaseBlocker)
	queue.Stop()

	require.True(t, stub.resetDailyCalled)
	require.NotNil(t, stub.sub.DailyWindowStart)
	requireCalendarDayBoundaryBetween(t, *stub.sub.DailyWindowStart, maintenanceBefore, maintenanceAfter)
	require.False(t, stub.resetWeeklyCalled)
	require.Equal(t, weeklyStart, *stub.sub.WeeklyWindowStart)
}

func TestCheckAndResetWindows_StaleMaintenanceDoesNotMoveNewerWindow(t *testing.T) {
	oldStart := time.Now().Add(-25 * time.Hour).Truncate(time.Second)
	newerStart := time.Now().Add(-time.Minute).Truncate(time.Second)
	staleSub := &UserSubscription{
		ID:               55,
		UserID:           10,
		GroupID:          20,
		StartsAt:         oldStart.Add(-24 * time.Hour),
		ExpiresAt:        oldStart.Add(72 * time.Hour),
		DailyUsageUSD:    9,
		DailyWindowStart: &oldStart,
	}
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:               55,
		UserID:           10,
		GroupID:          20,
		DailyUsageUSD:    3,
		DailyWindowStart: &newerStart,
	}}
	svc := newResetQuotaSvc(stub)

	err := svc.checkAndResetWindowsAt(context.Background(), staleSub, oldStart.Add(25*time.Hour))

	require.NoError(t, err)
	require.True(t, stub.resetDailyCalled)
	require.Equal(t, 3.0, stub.sub.DailyUsageUSD)
	require.Equal(t, newerStart, *stub.sub.DailyWindowStart)
}

func TestCheckAndActivateWindow_StalePendingMaintenanceDoesNotMoveNewerWindow(t *testing.T) {
	newerStart := time.Now().Add(-time.Minute).Truncate(time.Second)
	staleSub := &UserSubscription{
		ID:                 56,
		UserID:             10,
		GroupID:            20,
		DailyWindowStart:   nil,
		WeeklyWindowStart:  &newerStart,
		MonthlyWindowStart: &newerStart,
	}
	stub := &resetQuotaUserSubRepoStub{sub: &UserSubscription{
		ID:                 56,
		UserID:             10,
		GroupID:            20,
		DailyWindowStart:   &newerStart,
		WeeklyWindowStart:  &newerStart,
		MonthlyWindowStart: &newerStart,
	}}
	svc := newResetQuotaSvc(stub)

	err := svc.checkAndActivateWindowAt(context.Background(), staleSub, newerStart.Add(-time.Hour))

	require.NoError(t, err)
	require.True(t, stub.activatePendingCalled)
	require.Equal(t, newerStart, *stub.sub.DailyWindowStart)
}

func sameOptionalTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func requireCalendarDayBoundaryBetween(t *testing.T, actual, before, after time.Time) {
	t.Helper()
	beforeBoundary := timezone.StartOfDay(before)
	afterBoundary := timezone.StartOfDay(after)
	require.True(t, actual.Equal(beforeBoundary) || actual.Equal(afterBoundary),
		"expected %s to match calendar boundary %s or %s", actual, beforeBoundary, afterBoundary)
}

func testPtrTime(v time.Time) *time.Time {
	return &v
}

func newResetQuotaEntClient(t *testing.T) *dbent.Client {
	t.Helper()
	dbName := fmt.Sprintf("file:%s?mode=memory&cache=shared&_fk=1", strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()))
	db, err := sql.Open("sqlite", dbName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	return client
}
