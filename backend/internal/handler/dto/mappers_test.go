package dto

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUserSubscriptionFromService_ZeroesUsageForInactiveWindows(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	out := UserSubscriptionFromService(&service.UserSubscription{
		ID:                 1,
		UserID:             2,
		GroupID:            3,
		Status:             service.SubscriptionStatusActive,
		StartsAt:           now.Add(-time.Hour),
		ExpiresAt:          now.Add(24 * time.Hour),
		DailyUsageUSD:      4.5,
		WeeklyUsageUSD:     9.5,
		MonthlyUsageUSD:    19.5,
		WeeklyWindowStart:  &now,
		MonthlyWindowStart: nil,
	})

	require.NotNil(t, out)
	require.Zero(t, out.DailyUsageUSD)
	require.Equal(t, 9.5, out.WeeklyUsageUSD)
	require.Zero(t, out.MonthlyUsageUSD)
}

func TestUserSubscriptionFromService_ExposesAuthoritativeResetTimes(t *testing.T) {
	windowStart := time.Date(2026, time.March, 7, 15, 30, 0, 0, time.UTC)
	out := UserSubscriptionFromService(&service.UserSubscription{
		ID:                 1,
		UserID:             2,
		GroupID:            3,
		Status:             service.SubscriptionStatusActive,
		StartsAt:           windowStart.Add(-7 * 24 * time.Hour),
		ExpiresAt:          windowStart.Add(60 * 24 * time.Hour),
		DailyWindowStart:   &windowStart,
		WeeklyWindowStart:  &windowStart,
		MonthlyWindowStart: &windowStart,
	})

	require.NotNil(t, out)
	require.Equal(t, windowStart.Add(24*time.Hour), *out.DailyResetTime)
	require.Equal(t, windowStart.Add(7*24*time.Hour), *out.WeeklyResetTime)
	require.Equal(t, windowStart.Add(30*24*time.Hour), *out.MonthlyResetTime)
}

func TestResetQuotaResultFromService_UsesUserSubscriptionDTOAndKeepsNote(t *testing.T) {
	assignedBy := int64(99)
	assignedAt := time.Now().UTC().Truncate(time.Second)
	previousExpiresAt := assignedAt.Add(24 * time.Hour)
	newExpiresAt := assignedAt.Add(12 * time.Hour)
	result := &service.ResetQuotaResult{
		Subscription: &service.UserSubscription{
			ID:         1,
			UserID:     2,
			GroupID:    3,
			Status:     service.SubscriptionStatusActive,
			AssignedBy: &assignedBy,
			AssignedAt: assignedAt,
			Notes:      "internal note",
		},
		DaysConsumed:      1,
		Resets:            []string{"daily"},
		PreviousExpiresAt: previousExpiresAt,
		NewExpiresAt:      newExpiresAt,
		Note:              "user-visible reset note",
	}

	out := ResetQuotaResultFromService(result)
	payload, err := json.Marshal(out)

	require.NoError(t, err)
	require.NotNil(t, out)
	require.Equal(t, "user-visible reset note", out.Note)
	require.Contains(t, string(payload), "\"note\":\"user-visible reset note\"")
	require.Contains(t, string(payload), "\"subscription\"")
	require.NotContains(t, string(payload), "notes")
	require.NotContains(t, string(payload), "assigned_by")
	require.NotContains(t, string(payload), "assigned_at")
}

func TestRedeemCodeFromService_ExposesSystemConcurrencyNotes(t *testing.T) {
	rc := &service.RedeemCode{
		Type:  service.AdjustmentTypeSystemConcurrency,
		Notes: "system note",
	}

	out := RedeemCodeFromService(rc)

	require.NotNil(t, out)
	require.NotNil(t, out.Notes)
	require.Equal(t, rc.Notes, *out.Notes)
}

func TestRedeemCodeFromService_ExposesQuotaResetNotes(t *testing.T) {
	rc := &service.RedeemCode{
		Type:  service.RedeemTypeQuotaReset,
		Notes: "quota reset note",
	}

	out := RedeemCodeFromService(rc)

	require.NotNil(t, out)
	require.NotNil(t, out.Notes)
	require.Equal(t, rc.Notes, *out.Notes)
}

func TestRedeemCodeFromService_ExposesSubscriptionDeductNotes(t *testing.T) {
	rc := &service.RedeemCode{
		Type:  service.RedeemTypeSubscriptionDeduct,
		Notes: "subscription deduct note",
	}

	out := RedeemCodeFromService(rc)

	require.NotNil(t, out)
	require.NotNil(t, out.Notes)
	require.Equal(t, rc.Notes, *out.Notes)
}

func TestRedeemCodeFromService_ExposesSubscriptionNotes(t *testing.T) {
	rc := &service.RedeemCode{
		Type:  service.RedeemTypeSubscription,
		Notes: "admin subscription duration adjustment",
	}

	out := RedeemCodeFromService(rc)

	require.NotNil(t, out)
	require.NotNil(t, out.Notes)
	require.Equal(t, rc.Notes, *out.Notes)
}

func TestRedeemCodeFromService_DoesNotExposeBalanceNotes(t *testing.T) {
	rc := &service.RedeemCode{
		Type:  service.RedeemTypeBalance,
		Notes: "internal balance note",
	}

	out := RedeemCodeFromService(rc)

	require.NotNil(t, out)
	require.Nil(t, out.Notes)
}
