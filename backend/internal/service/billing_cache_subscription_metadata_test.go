package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	pkgerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type billingCacheSubscriptionRepoStub struct {
	userSubRepoNoop
	sub *UserSubscription
}

func (s *billingCacheSubscriptionRepoStub) GetActiveByUserIDAndGroupID(context.Context, int64, int64) (*UserSubscription, error) {
	if s.sub == nil {
		return nil, ErrSubscriptionNotFound
	}
	cp := *s.sub
	return &cp, nil
}

type fundingDiagnosticCacheStub struct {
	billingCacheWorkerStub
	balance float64
}

func (s *fundingDiagnosticCacheStub) GetUserBalance(context.Context, int64) (float64, error) {
	return s.balance, nil
}

func TestBillingEligibilitySubscriptionFundingUsesLiveDiagnostics(t *testing.T) {
	limit := 10.0
	now := time.Now()
	group := &Group{ID: 2, Name: "Live plan", DailyLimitUSD: &limit, WeeklyLimitUSD: &limit, MonthlyLimitUSD: &limit}
	for _, tc := range []struct {
		name       string
		live       *UserSubscription
		balance    float64
		available  bool
		wantQuota  bool
		wantReason string
	}{
		{"daily exhausted", &UserSubscription{Status: SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour), DailyUsageUSD: limit}, 0, false, true, "日额度已达上限"},
		{"weekly exhausted", &UserSubscription{Status: SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour), WeeklyUsageUSD: limit}, 0, false, true, "周额度已达上限"},
		{"monthly exhausted", &UserSubscription{Status: SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour), MonthlyUsageUSD: limit}, 0, false, true, "月额度已达上限"},
		{"expired snapshot has quota usage", &UserSubscription{Status: SubscriptionStatusActive, ExpiresAt: now.Add(-time.Hour), DailyUsageUSD: limit}, 0, false, false, ""},
		{"invalid snapshot has quota usage", &UserSubscription{Status: SubscriptionStatusExpired, ExpiresAt: now.Add(time.Hour), DailyUsageUSD: limit}, 0, false, false, ""},
		{"missing subscription", nil, 0, false, false, ""},
		{"available subscription negative balance", &UserSubscription{Status: SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour)}, -5, true, false, ""},
		{"exhausted subscription balance fallback", &UserSubscription{Status: SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour), DailyUsageUSD: limit}, 2, false, true, "日额度已达上限"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := &fundingDiagnosticCacheStub{balance: tc.balance}
			svc := NewBillingCacheService(cache, nil, &billingCacheSubscriptionRepoStub{sub: tc.live}, nil, nil, nil, &config.Config{})
			t.Cleanup(svc.Stop)
			user := &User{ID: 1, Balance: tc.balance}
			// Deliberately disagree with the live check in both directions.
			snapshot := &UserSubscription{ID: 3, UserID: user.ID, GroupID: group.ID, Group: group, Status: SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour)}
			if !tc.wantQuota {
				snapshot.DailyUsageUSD = limit
			}
			key := &APIKey{User: user, Group: group, GroupID: &group.ID, BillingSubscriptionCandidates: []*UserSubscription{snapshot}}
			available, err := svc.HasAvailableBillingSubscription(context.Background(), key, snapshot, user.ID)
			require.NoError(t, err)
			require.Equal(t, tc.available, available)

			err = svc.CheckBillingEligibility(context.Background(), user, key, group, snapshot)
			if tc.available || tc.balance > 0 {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrInsufficientBalance)
				require.Equal(t, tc.wantQuota, subscriptionFundingQuotaExhausted(err))
				code, message := ClassifyAPIKeyGroupFailure(err)
				require.Equal(t, GroupFailureCodeInsufficientBalance, code)
				if tc.wantQuota {
					require.Equal(t, "订阅额度已用完", message)
					require.Contains(t, pkgerrors.FromError(err).Metadata["funding_reasons"], tc.wantReason)
				} else {
					require.Equal(t, "账户余额不足", message)
					require.NotContains(t, pkgerrors.FromError(err).Metadata["funding_reasons"], "额度已达上限")
				}
			}

			if tc.live == nil {
				return // Fixed-charge missing-subscription behavior remains service-unavailable.
			}
			reservation, fixedErr := svc.ReserveFixedCharge(context.Background(), user, key, group, snapshot, 0.5)
			if reservation != nil {
				reservation.HandlerDone()
			}
			if tc.available || tc.balance > 0 {
				require.NoError(t, fixedErr)
			} else {
				require.ErrorIs(t, fixedErr, ErrInsufficientBalance)
				require.Equal(t, tc.wantQuota, subscriptionFundingQuotaExhausted(fixedErr))
				if tc.wantQuota {
					require.Contains(t, pkgerrors.FromError(fixedErr).Metadata["funding_reasons"], tc.wantReason)
				}
			}
		})
	}
}

func TestBillingEligibilityMetadataAddsUserAPIKeyAndGroupContext(t *testing.T) {
	err := withBillingEligibilityMetadata(ErrDailyLimitExceeded.WithMetadata(map[string]string{"group_name": "已有分组名"}),
		&User{ID: 23},
		&APIKey{ID: 17, Name: "prod-key", UserID: 23},
		&Group{ID: 42, Name: "专业版分组"},
	)

	require.ErrorIs(t, err, ErrDailyLimitExceeded)
	appErr := pkgerrors.FromError(err)
	require.NotNil(t, appErr)
	require.Equal(t, "17", appErr.Metadata["api_key_id"])
	require.Equal(t, "prod-key", appErr.Metadata["api_key_name"])
	require.Equal(t, "23", appErr.Metadata["user_id"])
	require.Equal(t, "42", appErr.Metadata["group_id"])
	require.Equal(t, "已有分组名", appErr.Metadata["group_name"])
}

func TestBillingCacheServiceCheckSubscriptionEligibilityAddsGroupMetadataForWeeklyAndMonthlyLimits(t *testing.T) {
	limit := 10.0
	tests := []struct {
		name     string
		group    *Group
		sub      *UserSubscription
		wantErr  error
		wantName string
	}{
		{
			name: "weekly",
			group: &Group{
				ID:             2,
				Name:           "Pro",
				WeeklyLimitUSD: &limit,
			},
			sub: &UserSubscription{
				Status:         SubscriptionStatusActive,
				ExpiresAt:      time.Now().Add(time.Hour),
				WeeklyUsageUSD: limit,
			},
			wantErr:  ErrWeeklyLimitExceeded,
			wantName: "Pro",
		},
		{
			name: "monthly",
			group: &Group{
				ID:              3,
				Name:            "Team",
				MonthlyLimitUSD: &limit,
			},
			sub: &UserSubscription{
				Status:          SubscriptionStatusActive,
				ExpiresAt:       time.Now().Add(time.Hour),
				MonthlyUsageUSD: limit,
			},
			wantErr:  ErrMonthlyLimitExceeded,
			wantName: "Team",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewBillingCacheService(nil, nil, &billingCacheSubscriptionRepoStub{sub: tt.sub}, nil, nil, nil, &config.Config{})
			t.Cleanup(svc.Stop)

			err := svc.checkSubscriptionEligibility(context.Background(), 1, tt.group, tt.sub)
			require.ErrorIs(t, err, tt.wantErr)

			appErr := pkgerrors.FromError(err)
			require.NotNil(t, appErr)
			require.Equal(t, tt.wantName, appErr.Metadata["group_name"])
			require.Empty(t, appErr.Metadata["subscription_name"])
		})
	}
}
