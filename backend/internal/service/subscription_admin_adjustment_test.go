//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func (r *subscriptionConcurrencySubRepoStub) GetByIDForUpdate(ctx context.Context, id int64) (*UserSubscription, error) {
	return r.GetByID(ctx, id)
}

func TestSubscriptionService_ExtendSubscriptionRecordsAdminDurationAdjustment(t *testing.T) {
	cases := []struct {
		name     string
		days     int
		wantType string
	}{
		{name: "increase", days: 5, wantType: RedeemTypeSubscription},
		{name: "deduct", days: -3, wantType: RedeemTypeSubscriptionDeduct},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expiresAt := time.Now().Add(30 * 24 * time.Hour).Truncate(time.Second)
			subRepo := &subscriptionConcurrencySubRepoStub{subs: []UserSubscription{
				{
					ID:        1,
					UserID:    42,
					GroupID:   10,
					Status:    SubscriptionStatusActive,
					ExpiresAt: expiresAt,
				},
			}}
			redeemRepo := &subscriptionConcurrencyRedeemRepoStub{}
			svc := NewSubscriptionService(nil, subRepo, nil, nil, nil,
				WithSubscriptionConcurrencyDependencies(nil, nil, nil, redeemRepo),
			)

			_, err := svc.ExtendSubscription(context.Background(), 1, tc.days)

			require.NoError(t, err)
			require.Len(t, redeemRepo.created, 1)
			record := redeemRepo.created[0]
			assertAdminDurationAdjustmentRecord(t, record, tc.wantType, float64(tc.days), 42, 10, expiresAt, expiresAt.AddDate(0, 0, tc.days))
		})
	}
}

func TestSubscriptionService_SetSubscriptionExpiryRecordsAdminDurationAdjustment(t *testing.T) {
	expiresAt := time.Now().Add(30 * 24 * time.Hour).Truncate(time.Second)
	newExpiresAt := expiresAt.Add(36 * time.Hour).Truncate(time.Second)
	subRepo := &subscriptionConcurrencySubRepoStub{subs: []UserSubscription{
		{
			ID:        1,
			UserID:    42,
			GroupID:   10,
			Status:    SubscriptionStatusActive,
			ExpiresAt: expiresAt,
		},
	}}
	redeemRepo := &subscriptionConcurrencyRedeemRepoStub{}
	svc := NewSubscriptionService(nil, subRepo, nil, nil, nil,
		WithSubscriptionConcurrencyDependencies(nil, nil, nil, redeemRepo),
	)

	updated, err := svc.SetSubscriptionExpiry(context.Background(), 1, newExpiresAt)

	require.NoError(t, err)
	require.WithinDuration(t, newExpiresAt, updated.ExpiresAt, time.Second)
	require.Equal(t, SubscriptionStatusActive, updated.Status)
	require.Len(t, redeemRepo.created, 1)
	assertAdminDurationAdjustmentRecord(t, redeemRepo.created[0], RedeemTypeSubscription, 1.5, 42, 10, expiresAt, newExpiresAt)
}

func TestSubscriptionService_SetSubscriptionExpiryMarksExpiredWhenPast(t *testing.T) {
	expiresAt := time.Now().Add(30 * 24 * time.Hour).Truncate(time.Second)
	newExpiresAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	subRepo := &subscriptionConcurrencySubRepoStub{subs: []UserSubscription{
		{
			ID:        1,
			UserID:    42,
			GroupID:   10,
			Status:    SubscriptionStatusActive,
			ExpiresAt: expiresAt,
		},
	}}
	svc := NewSubscriptionService(nil, subRepo, nil, nil, nil)

	updated, err := svc.SetSubscriptionExpiry(context.Background(), 1, newExpiresAt)

	require.NoError(t, err)
	require.WithinDuration(t, newExpiresAt, updated.ExpiresAt, time.Second)
	require.Equal(t, SubscriptionStatusExpired, updated.Status)
}

func TestSubscriptionService_SetSubscriptionExpiryKeepsSuspendedStatus(t *testing.T) {
	expiresAt := time.Now().Add(30 * 24 * time.Hour).Truncate(time.Second)
	newExpiresAt := time.Now().Add(45 * 24 * time.Hour).Truncate(time.Second)
	subRepo := &subscriptionConcurrencySubRepoStub{subs: []UserSubscription{
		{
			ID:        1,
			UserID:    42,
			GroupID:   10,
			Status:    SubscriptionStatusSuspended,
			ExpiresAt: expiresAt,
		},
	}}
	svc := NewSubscriptionService(nil, subRepo, nil, nil, nil)

	updated, err := svc.SetSubscriptionExpiry(context.Background(), 1, newExpiresAt)

	require.NoError(t, err)
	require.WithinDuration(t, newExpiresAt, updated.ExpiresAt, time.Second)
	require.Equal(t, SubscriptionStatusSuspended, updated.Status)
}

func assertAdminDurationAdjustmentRecord(t *testing.T, record RedeemCode, wantType string, wantValue float64, wantUserID int64, wantGroupID int64, previousExpiresAt time.Time, newExpiresAt time.Time) {
	t.Helper()

	require.NotEmpty(t, record.Code)
	require.Equal(t, wantType, record.Type)
	require.InDelta(t, wantValue, record.Value, 0.0001)
	require.Equal(t, StatusUsed, record.Status)
	require.NotNil(t, record.UsedBy)
	require.Equal(t, wantUserID, *record.UsedBy)
	require.NotNil(t, record.UsedAt)
	require.NotNil(t, record.GroupID)
	require.Equal(t, wantGroupID, *record.GroupID)
	require.NotContains(t, record.Notes, "管理员调整")

	var note map[string]any
	require.NoError(t, json.Unmarshal([]byte(record.Notes), &note))
	require.Equal(t, "subscription_duration_adjustment/v1", note["schema"])
	require.Equal(t, "admin_adjustment", note["event"])
	require.Equal(t, "admin", note["source"])
	require.InDelta(t, wantValue, note["adjusted_days"], 0.0001)
	require.Equal(t, float64(wantGroupID), note["group_id"])
	require.Equal(t, previousExpiresAt.UTC().Format(time.RFC3339), note["previous_expires_at"])
	require.Equal(t, newExpiresAt.UTC().Format(time.RFC3339), note["new_expires_at"])
	require.NotEmpty(t, note["occurred_at"])
}
