//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestRateLimitService_HandleUpstreamError_KiroMonthlyRequestLimitRateLimited(t *testing.T) {
	repo := &kiroScheduleRepo{}
	service := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	account := &Account{ID: 901, Platform: PlatformKiro, Type: AccountTypeOAuth}

	shouldDisable := service.HandleUpstreamError(
		context.Background(),
		account,
		http.StatusPaymentRequired,
		http.Header{},
		[]byte(`{"message":"You have reached the limit.","reason":"MONTHLY_REQUEST_COUNT"}`),
	)

	require.True(t, shouldDisable)
	require.Equal(t, int64(901), repo.rateLimitedID)
	require.True(t, repo.rateResetAt.After(time.Now()))
	require.Zero(t, repo.tempID)
}
