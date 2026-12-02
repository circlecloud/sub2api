package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type kiroScheduleRepo struct {
	AccountRepository
	rateLimitedID int64
	rateResetAt   time.Time
	tempID        int64
	tempUntil     time.Time
	tempReason    string
}

func (r *kiroScheduleRepo) SetRateLimited(_ context.Context, id int64, resetAt time.Time) error {
	r.rateLimitedID = id
	r.rateResetAt = resetAt
	return nil
}

func (r *kiroScheduleRepo) SetTempUnschedulable(_ context.Context, id int64, until time.Time, reason string) error {
	r.tempID = id
	r.tempUntil = until
	r.tempReason = reason
	return nil
}

func TestRateLimitService_HandleKiroUpstreamErrorsFeedScheduling(t *testing.T) {
	t.Run("monthly request quota sets rate limited until next reset", func(t *testing.T) {
		repo := &kiroScheduleRepo{}
		svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
		resetAt := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
		account := &Account{
			ID:          701,
			Platform:    PlatformKiro,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Extra: map[string]any{
				"kiro_credit_resets_at": resetAt.Format(time.RFC3339),
			},
		}

		shouldDisable := svc.HandleUpstreamError(context.Background(), account, http.StatusPaymentRequired, http.Header{}, []byte(`{"reason":"MONTHLY_REQUEST_COUNT","message":"limit reached"}`))

		require.True(t, shouldDisable)
		require.Equal(t, int64(701), repo.rateLimitedID)
		require.WithinDuration(t, resetAt, repo.rateResetAt, time.Second)
		require.Zero(t, repo.tempID)
	})

	t.Run("429 sets account rate limit reset for scheduling", func(t *testing.T) {
		repo := &kiroScheduleRepo{}
		svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
		account := &Account{ID: 702, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true}

		shouldDisable := svc.HandleUpstreamError(context.Background(), account, http.StatusTooManyRequests, http.Header{}, []byte(`{"message":"rate limited"}`))

		require.False(t, shouldDisable)
		require.Equal(t, int64(702), repo.rateLimitedID)
		require.True(t, repo.rateResetAt.After(time.Now()))
	})
}

func TestAccountIsSchedulable_KiroCreditSnapshotDoesNotBlockScheduling(t *testing.T) {
	future := time.Now().Add(30 * time.Minute)

	tests := []struct {
		name    string
		account *Account
	}{
		{
			name: "kiro exhausted credit snapshot stays schedulable",
			account: &Account{
				Platform:    PlatformKiro,
				Status:      StatusActive,
				Schedulable: true,
				Extra: map[string]any{
					"kiro_credit_remaining": 0.0,
					"kiro_credit_resets_at": future.Format(time.RFC3339),
				},
			},
		},
		{
			name: "kiro overage status snapshot stays schedulable",
			account: &Account{
				Platform:    PlatformKiro,
				Status:      StatusActive,
				Schedulable: true,
				Extra: map[string]any{
					"kiro_overage_status":   "ENABLED",
					"kiro_credit_resets_at": future.Format(time.RFC3339),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.True(t, tt.account.IsSchedulable())
		})
	}
}
