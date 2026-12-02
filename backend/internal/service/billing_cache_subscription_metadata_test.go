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
