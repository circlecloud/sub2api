package service

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFireFlyAdobeCreditsParsing(t *testing.T) {
	info, err := parseFireFlyAdobeCredits([]byte(`{"total":{"quota":{"total":10,"used":15,"available":0},"planCap":42,"availableUntil":"2026-09-10T23:59:59.999Z"},"credits":{"z":{"quota":{"available":0}},"a":{"quota":{}}}}`))
	require.NoError(t, err)
	require.EqualValues(t, 0, *info.Available)
	require.Equal(t, float64(150), *info.UsedPercent)
	require.Nil(t, info.PlanCap)
	require.NotNil(t, info.AvailableUntil)
	require.Nil(t, info.ResetsAt)
	require.Equal(t, "a", info.CreditPools[0].Name)
	require.Nil(t, info.CreditPools[0].Available)
	for _, body := range []string{`{}`, `{"total":{"quota":{"total":9007199254740992}}}`, `{"total":{"quota":{"available":-1}}}`, `{"total":{"quota":{"used":1.1}}}`, `{"total":{"quota":{"total":"10"}}}`} {
		_, err := parseFireFlyAdobeCredits([]byte(body))
		require.Error(t, err)
	}
	info, err = parseFireFlyAdobeCredits([]byte(`{"total":{"quota":{},"availableUntil":1780000000,"planCap":"FREE"}}`))
	require.NoError(t, err)
	require.Nil(t, info.Total)
	require.Nil(t, info.AvailableUntil)
	require.Equal(t, "FREE", *info.PlanCap)
}

func TestFireFlyAdobeCreditsCacheAndSafeFailure(t *testing.T) {
	a := adobeTestAccount()
	a.Credentials = adobeTestCredentials()
	a.Status = StatusActive
	repo := &adobeAuthRepo{account: a}
	auth := NewFireFlyAdobeAuthService(repo, nil, nil)
	s := NewFireFlyAdobeCreditsService(auth, nil, nil)
	now := time.Now().UTC()
	s.now = func() time.Time { return now }
	calls := 0
	fail := false
	s.fetch = func(context.Context, *Account, *FireFlyAdobeIdentity) (*FireFlyAdobeUsage, error) {
		calls++
		if fail {
			return nil, errors.New("secret token cookie")
		}
		return parseFireFlyAdobeCredits([]byte(`{"total":{"quota":{"total":100,"used":10,"available":90}}}`))
	}
	require.Nil(t, s.Get(context.Background(), a, false, false).FireFlyAdobe.Available)
	require.Zero(t, calls)
	first := s.Get(context.Background(), a, true, false)
	require.EqualValues(t, 90, *first.FireFlyAdobe.Available)
	require.Equal(t, 1, calls)
	*first.FireFlyAdobe.Available = 0
	require.EqualValues(t, 90, *s.Get(context.Background(), a, true, false).FireFlyAdobe.Available)
	require.Equal(t, 1, calls)
	now = now.Add(3 * time.Minute)
	fail = true
	degraded := s.Get(context.Background(), a, true, false)
	require.EqualValues(t, 90, *degraded.FireFlyAdobe.Available)
	require.True(t, degraded.FireFlyAdobe.Stale)
	require.NotContains(t, degraded.Error, "secret")
	require.Equal(t, 2, calls)
	require.Equal(t, *degraded.UpdatedAt, *first.UpdatedAt)
	_ = s.Get(context.Background(), a, true, false)
	require.Equal(t, 2, calls)
	_ = s.Get(context.Background(), a, true, true)
	require.Equal(t, 3, calls)
	fail = false
	_ = s.Get(context.Background(), a, true, true)
	s.MarkStale(a.ID)
	require.True(t, s.Get(context.Background(), a, false, false).FireFlyAdobe.Stale)
	repo.mu.Lock()
	repo.account.Credentials["cookie_header"] = "ims_sid=replaced"
	repo.mu.Unlock()
	current, _ := repo.GetByID(context.Background(), a.ID)
	require.Nil(t, s.Get(context.Background(), current, false, false).FireFlyAdobe.Total)
}

type deadlineAwareAdobeRepo struct{ *adobeAuthRepo }

func (r *deadlineAwareAdobeRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return r.adobeAuthRepo.GetByID(ctx, id)
}

func TestFireFlyAdobeCreditsSharedTimeoutPreservesSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := adobeTestAccount()
		a.Credentials = adobeTestCredentials()
		repo := &deadlineAwareAdobeRepo{&adobeAuthRepo{account: a}}
		s := NewFireFlyAdobeCreditsService(NewFireFlyAdobeAuthService(repo, nil, nil), nil, nil)
		calls := 0
		s.fetch = func(ctx context.Context, _ *Account, _ *FireFlyAdobeIdentity) (*FireFlyAdobeUsage, error) {
			calls++
			if calls == 1 {
				return parseFireFlyAdobeCredits([]byte(`{"total":{"quota":{"available":90}}}`))
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		first := s.Get(context.Background(), a, true, true)
		started := time.Now()
		failed := s.Get(context.Background(), a, true, true)
		require.Equal(t, 20*time.Second, time.Since(started))
		require.EqualValues(t, 90, *failed.FireFlyAdobe.Available)
		require.Equal(t, first.UpdatedAt, failed.UpdatedAt)
		require.True(t, failed.FireFlyAdobe.Stale)
		require.NotNil(t, failed.FireFlyAdobe.AttemptedAt)
		require.NotEmpty(t, failed.ErrorCode)
		require.EqualValues(t, 90, *s.Get(context.Background(), a, true, false).FireFlyAdobe.Available)
		synctest.Wait()
		require.Equal(t, 2, calls)
	})
}

func TestFireFlyAdobeCreditsInFlightInvalidation(t *testing.T) {
	a := adobeTestAccount()
	a.Credentials = adobeTestCredentials()
	repo := &adobeAuthRepo{account: a}
	auth := NewFireFlyAdobeAuthService(repo, nil, nil)
	s := NewFireFlyAdobeCreditsService(auth, nil, nil)
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan *UsageInfo)
	s.fetch = func(context.Context, *Account, *FireFlyAdobeIdentity) (*FireFlyAdobeUsage, error) {
		close(entered)
		<-release
		return parseFireFlyAdobeCredits([]byte(`{"total":{"quota":{"total":1}}}`))
	}
	go func() { done <- s.Get(context.Background(), a, true, true) }()
	<-entered
	auth.InvalidateAccount(a.ID)
	close(release)
	require.Nil(t, (<-done).FireFlyAdobe.Total)
	require.Nil(t, s.Get(context.Background(), a, false, false).FireFlyAdobe.Total)
}

func TestFireFlyAdobeCreditsWaiterCancellation(t *testing.T) {
	a := adobeTestAccount()
	a.Credentials = adobeTestCredentials()
	repo := &adobeAuthRepo{account: a}
	s := NewFireFlyAdobeCreditsService(NewFireFlyAdobeAuthService(repo, nil, nil), nil, nil)
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	s.fetch = func(ctx context.Context, _ *Account, _ *FireFlyAdobeIdentity) (*FireFlyAdobeUsage, error) {
		calls.Add(1)
		close(entered)
		<-release
		require.NoError(t, ctx.Err())
		return parseFireFlyAdobeCredits([]byte(`{"total":{"quota":{"total":1}}}`))
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan *UsageInfo)
	go func() { done <- s.Get(ctx, a, true, true) }()
	<-entered
	cancel()
	require.Equal(t, "FIREFLY_ADOBE_USAGE_TIMEOUT", (<-done).ErrorCode)
	close(release)
	require.Eventually(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.cache) == 1 }, time.Second, time.Millisecond)
	require.EqualValues(t, 1, *s.Get(context.Background(), a, true, false).FireFlyAdobe.Total)
	require.EqualValues(t, 1, calls.Load())
}

type fireFlyAdobeUsageBatchRepo struct {
	*adobeAuthRepo
	batchCalls int
}

func (r *fireFlyAdobeUsageBatchRepo) GetByIDs(ctx context.Context, ids []int64) ([]*Account, error) {
	r.batchCalls++
	account, err := r.GetByID(ctx, ids[0])
	return []*Account{account}, err
}

func TestFireFlyAdobeUsageSingleBatchAndPassive(t *testing.T) {
	a := adobeTestAccount()
	a.Credentials = adobeTestCredentials()
	a.Status = StatusActive
	repo := &fireFlyAdobeUsageBatchRepo{adobeAuthRepo: &adobeAuthRepo{account: a}}
	credits := NewFireFlyAdobeCreditsService(NewFireFlyAdobeAuthService(repo, nil, nil), nil, nil)
	calls := 0
	credits.fetch = func(context.Context, *Account, *FireFlyAdobeIdentity) (*FireFlyAdobeUsage, error) {
		calls++
		if calls > 1 {
			return nil, ErrFireFlyAdobeTemporary
		}
		return parseFireFlyAdobeCredits([]byte(`{"total":{"quota":{"available":5}}}`))
	}
	service := &AccountUsageService{accountRepo: repo, fireFlyAdobeCredits: credits}
	single, err := service.GetUsage(context.Background(), a.ID)
	require.NoError(t, err)
	require.EqualValues(t, 5, *single.FireFlyAdobe.Available)
	failed, err := service.GetUsage(context.Background(), a.ID, true)
	require.NoError(t, err)
	require.NotEmpty(t, failed.Error)
	require.EqualValues(t, 5, *failed.FireFlyAdobe.Available)
	batch, failures, err := service.GetUsageBatch(context.Background(), []int64{a.ID, a.ID}, false)
	require.NoError(t, err)
	require.Empty(t, failures)
	require.Len(t, batch, 1)
	require.Equal(t, 1, repo.batchCalls)
	require.NotEmpty(t, batch[a.ID].Error)
	require.EqualValues(t, 5, *batch[a.ID].FireFlyAdobe.Available)
	require.Equal(t, 2, calls)
	repo.mu.Lock()
	repo.account.Status = "inactive"
	repo.mu.Unlock()
	_, err = service.GetUsage(context.Background(), a.ID, true)
	require.NoError(t, err)
	_, err = service.GetPassiveUsage(context.Background(), a.ID)
	require.NoError(t, err)
	require.Equal(t, 2, calls)
}

func TestFireFlyAdobeCreditsRequestHeaders(t *testing.T) {
	a := adobeTestAccount()
	a.Credentials = adobeTestCredentials()
	upstream := &httpUpstreamRecorder{responses: []*http.Response{fireFlyImageHTTPResponse(http.StatusOK, `{"total":{"quota":{"available":0}}}`)}}
	withTestFireFlyFreshSessionHTTPUpstream(t, upstream, a)
	s := NewFireFlyAdobeCreditsService(nil, upstream, nil)
	_, err := s.fetchBalance(context.Background(), a, &FireFlyAdobeIdentity{AccessToken: "token", UserID: strings.Repeat("a", 24)})
	require.NoError(t, err)
	require.Len(t, upstream.requests, 1)
	req := upstream.requests[0]
	require.Equal(t, fireFlyAdobeCreditsURL, req.URL.String())
	require.Equal(t, "SunbreakWebUI1", req.Header.Get("X-Api-Key"))
	require.Equal(t, strings.Repeat("A", 24)+"@AdobeID", req.Header.Get("X-Account-Id"))
	require.Empty(t, req.Header.Get("Cookie"))
	require.Empty(t, req.Header.Get("X-Nonce"))
}
