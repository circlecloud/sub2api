package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type simpleModeRateLimitLoaderStub struct {
	data  *APIKeyRateLimitData
	err   error
	calls int
}

func (s *simpleModeRateLimitLoaderStub) GetRateLimitData(context.Context, int64) (*APIKeyRateLimitData, error) {
	s.calls++
	return s.data, s.err
}

func TestCheckBillingEligibilitySimpleModeKeyRateLimitsAreOptInAndDBAuthoritative(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name      string
		enabled   bool
		data      *APIKeyRateLimitData
		loaderErr error
		wantErr   error
	}{
		{
			name:    "disabled preserves simple mode bypass",
			enabled: false,
			data:    &APIKeyRateLimitData{Usage5h: 100},
		},
		{
			name:    "enabled allows below all windows",
			enabled: true,
			data:    &APIKeyRateLimitData{Usage5h: 9, Usage1d: 19, Usage7d: 29, Window5hStart: &now, Window1dStart: &now, Window7dStart: &now},
		},
		{
			name:    "enabled rejects 5h",
			enabled: true,
			data:    &APIKeyRateLimitData{Usage5h: 10, Window5hStart: &now},
			wantErr: ErrAPIKeyRateLimit5hExceeded,
		},
		{
			name:    "enabled rejects 1d",
			enabled: true,
			data:    &APIKeyRateLimitData{Usage1d: 20, Window1dStart: &now},
			wantErr: ErrAPIKeyRateLimit1dExceeded,
		},
		{
			name:    "enabled rejects 7d",
			enabled: true,
			data:    &APIKeyRateLimitData{Usage7d: 30, Window7dStart: &now},
			wantErr: ErrAPIKeyRateLimit7dExceeded,
		},
		{
			name:    "expired window resets for eligibility",
			enabled: true,
			data:    &APIKeyRateLimitData{Usage5h: 10, Window5hStart: simplePtrTime(now.Add(-RateLimitWindow5h - time.Minute))},
		},
		{
			name:    "missing database result fails closed",
			enabled: true,
			wantErr: ErrBillingServiceUnavailable,
		},
		{
			name:      "database failure fails closed",
			enabled:   true,
			loaderErr: errors.New("database unavailable"),
			wantErr:   ErrBillingServiceUnavailable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{
				RunMode:                       config.RunModeSimple,
				SimpleModeKeyRateLimitEnabled: tt.enabled,
			}
			loader := &simpleModeRateLimitLoaderStub{data: tt.data, err: tt.loaderErr}
			svc := &BillingCacheService{cfg: cfg, apiKeyRateLimitLoader: loader}
			key := &APIKey{ID: 42, RateLimit5h: 10, RateLimit1d: 20, RateLimit7d: 30}

			err := svc.CheckBillingEligibility(context.Background(), &User{ID: 7, Balance: 0}, key, nil, nil, "")
			if tt.enabled {
				require.Equal(t, 1, loader.calls)
			} else {
				require.Zero(t, loader.calls)
			}
			if tt.wantErr == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

type simpleModeStaleRateLimitCache struct {
	BillingCache
	reads int
}

func (s *simpleModeStaleRateLimitCache) GetAPIKeyRateLimit(context.Context, int64) (*APIKeyRateLimitCacheData, error) {
	s.reads++
	return &APIKeyRateLimitCacheData{}, nil
}

func TestCheckBillingEligibilitySimpleModeIgnoresCacheAndRequiresLoader(t *testing.T) {
	now := time.Now()
	cache := &simpleModeStaleRateLimitCache{}
	svc := &BillingCacheService{
		cfg:   &config.Config{RunMode: config.RunModeSimple, SimpleModeKeyRateLimitEnabled: true},
		cache: cache,
		apiKeyRateLimitLoader: &simpleModeRateLimitLoaderStub{data: &APIKeyRateLimitData{
			Usage5h: 10, Window5hStart: &now, Window1dStart: &now, Window7dStart: &now,
		}},
	}
	key := &APIKey{ID: 42, RateLimit5h: 10}
	require.ErrorIs(t, svc.CheckBillingEligibility(context.Background(), nil, key, nil, nil), ErrAPIKeyRateLimit5hExceeded)
	require.Zero(t, cache.reads)
	svc.apiKeyRateLimitLoader = nil
	require.ErrorIs(t, svc.CheckBillingEligibility(context.Background(), nil, key, nil, nil), ErrBillingServiceUnavailable)
	require.NoError(t, svc.CheckBillingEligibility(context.Background(), nil, nil, nil, nil))
	require.NoError(t, svc.CheckBillingEligibility(context.Background(), nil, &APIKey{ID: 42}, nil, nil))
	svc.cfg.SimpleModeKeyRateLimitEnabled = false
	require.NoError(t, svc.CheckBillingEligibility(context.Background(), nil, key, nil, nil))
}

func simplePtrTime(t time.Time) *time.Time {
	return &t
}
