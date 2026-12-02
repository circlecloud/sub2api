//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type compositeRPMEligibilityCache struct {
	billingCacheWorkerStub
	balance           float64
	balanceReads      int
	subscription      *SubscriptionCacheData
	subscriptionReads int
	quota             *UserPlatformQuotaCacheEntry
	quotaPlatforms    []string
}

func (s *compositeRPMEligibilityCache) GetUserBalance(context.Context, int64) (float64, error) {
	s.balanceReads++
	return s.balance, nil
}

func (s *compositeRPMEligibilityCache) GetSubscriptionCache(context.Context, int64, int64) (*SubscriptionCacheData, error) {
	s.subscriptionReads++
	return s.subscription, nil
}

func (s *compositeRPMEligibilityCache) GetUserPlatformQuotaCache(_ context.Context, _ int64, platform string) (*UserPlatformQuotaCacheEntry, bool, error) {
	s.quotaPlatforms = append(s.quotaPlatforms, platform)
	return s.quota, s.quota != nil, nil
}

func TestBillingCacheServiceCompositeRPMSameSelectionAndNewSelection(t *testing.T) {
	cache := &compositeRPMEligibilityCache{balance: 10}
	rpm := &userRPMCacheStub{}
	svc := NewBillingCacheService(cache, nil, nil, nil, rpm, nil, &config.Config{})
	t.Cleanup(svc.Stop)
	user := &User{ID: 1, RPMLimit: 100}
	group := &Group{ID: 7, RPMLimit: 100}
	key := &APIKey{ID: 11}
	scope := WithCompositeRequestAdmissionScope(context.Background())
	selection := &APIKeyGroupSelection{Group: group, SortOrder: 2}
	ctx := WithCompositeBillingSelection(scope, selection)

	require.NoError(t, svc.CheckBillingEligibility(ctx, user, key, group, nil, PlatformOpenAI))
	require.NoError(t, svc.CheckBillingEligibility(ctx, user, key, group, nil, PlatformGemini))
	// Refresh may rebuild both pointers while retaining the same route entry.
	refreshed := &APIKeyGroupSelection{Group: &Group{ID: 7, RPMLimit: 100}, SortOrder: 2}
	require.NoError(t, svc.CheckBillingEligibility(WithCompositeBillingSelection(scope, refreshed), user, key, refreshed.Group, nil))
	require.EqualValues(t, 1, atomic.LoadInt32(&rpm.userGroupCalls))
	require.EqualValues(t, 1, atomic.LoadInt32(&rpm.userCalls))
	require.Equal(t, 3, cache.balanceReads)

	otherEntry := &APIKeyGroupSelection{Group: group, SortOrder: 3}
	require.NoError(t, svc.CheckBillingEligibility(WithCompositeBillingSelection(scope, otherEntry), user, key, group, nil))
	otherGroup := &Group{ID: 8, RPMLimit: 100}
	require.NoError(t, svc.CheckBillingEligibility(WithCompositeBillingSelection(scope, &APIKeyGroupSelection{Group: otherGroup, SortOrder: 2}), user, key, otherGroup, nil))
	require.NoError(t, svc.CheckBillingEligibility(ctx, user, key, group, nil))
	require.EqualValues(t, 3, atomic.LoadInt32(&rpm.userGroupCalls))
	require.EqualValues(t, 3, atomic.LoadInt32(&rpm.userCalls))

	newScope := WithCompositeBillingSelection(WithCompositeRequestAdmissionScope(context.Background()), selection)
	require.NoError(t, svc.CheckBillingEligibility(newScope, user, key, group, nil))
	require.EqualValues(t, 4, atomic.LoadInt32(&rpm.userCalls))
}

func TestBillingCacheServiceCompositeRPMWithoutScopeAndUnboundSelection(t *testing.T) {
	rpm := &userRPMCacheStub{}
	svc := newBillingServiceForRPM(t, rpm, nil)
	user := &User{ID: 1, RPMLimit: 100}
	group := &Group{ID: 7, RPMLimit: 100}
	key := &APIKey{ID: 11}
	for i := 0; i < 2; i++ {
		require.NoError(t, svc.checkCompositeSelectionRPM(context.Background(), user, key, group))
	}
	scope := WithCompositeRequestAdmissionScope(context.Background())
	for i := 0; i < 2; i++ {
		require.NoError(t, svc.checkCompositeSelectionRPM(scope, user, key, group))
	}
	require.EqualValues(t, 3, atomic.LoadInt32(&rpm.userCalls))
	// User and API key identity are also part of the request-local admission key.
	require.NoError(t, svc.checkCompositeSelectionRPM(scope, user, &APIKey{ID: 12}, group))
	require.NoError(t, svc.checkCompositeSelectionRPM(scope, &User{ID: 2, RPMLimit: 100}, key, group))
	require.EqualValues(t, 5, atomic.LoadInt32(&rpm.userCalls))
}

func TestBillingCacheServiceCompositeRPMFailureCanRetry(t *testing.T) {
	for _, scenario := range []struct {
		name string
		rpm  *userRPMCacheStub
		want error
	}{
		{name: "group rejection", rpm: &userRPMCacheStub{userGroupCounts: []int{101, 1}}, want: ErrGroupRPMExceeded},
		{name: "user rejection", rpm: &userRPMCacheStub{userCounts: []int{101, 1}}, want: ErrUserRPMExceeded},
		{name: "group cache fail open", rpm: &userRPMCacheStub{userGroupErr: errors.New("redis unavailable")}},
		{name: "user cache fail open", rpm: &userRPMCacheStub{userErr: errors.New("redis unavailable")}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			svc := newBillingServiceForRPM(t, scenario.rpm, nil)
			user := &User{ID: 1, RPMLimit: 100}
			group := &Group{ID: 7, RPMLimit: 100}
			ctx := WithCompositeRequestAdmissionScope(context.Background())
			err := svc.checkCompositeSelectionRPM(ctx, user, nil, group)
			if scenario.want != nil {
				require.ErrorIs(t, err, scenario.want)
			} else {
				require.NoError(t, err)
			}
			scenario.rpm.userGroupErr = nil
			scenario.rpm.userErr = nil
			require.NoError(t, svc.checkCompositeSelectionRPM(ctx, user, nil, group))
			require.NoError(t, svc.checkCompositeSelectionRPM(ctx, user, nil, group))
			require.EqualValues(t, 2, atomic.LoadInt32(&scenario.rpm.userGroupCalls))
		})
	}
}

func TestBillingCacheServiceCompositeRPMOverrideLookupRecoversWithinScope(t *testing.T) {
	cache := &compositeRPMEligibilityCache{balance: 10}
	rpm := &userRPMCacheStub{userGroupCounts: []int{1, 2, 3}}
	override := 1
	repo := &rpmOverrideRepoStub{override: &override, err: errors.New("database unavailable")}
	svc := NewBillingCacheService(cache, nil, nil, nil, rpm, repo, &config.Config{})
	t.Cleanup(svc.Stop)
	user := &User{ID: 1, RPMLimit: 100}
	group := &Group{ID: 7, RPMLimit: 100}
	key := &APIKey{ID: 11}
	ctx := WithCompositeBillingSelection(WithCompositeRequestAdmissionScope(context.Background()), &APIKeyGroupSelection{Group: group, SortOrder: 2})

	// The first attempt retains fail-open and completes the fallback counters,
	// but the unknown override prevents it from becoming a complete admission.
	require.NoError(t, svc.CheckBillingEligibility(ctx, user, key, group, nil, PlatformOpenAI))
	require.EqualValues(t, 1, atomic.LoadInt32(&rpm.userGroupCalls))
	require.EqualValues(t, 1, atomic.LoadInt32(&rpm.userCalls))
	require.Empty(t, compositeRequestAdmissionScopeFromContext(ctx).rpm)

	repo.err = nil
	require.ErrorIs(t, svc.CheckBillingEligibility(ctx, user, key, group, nil, PlatformGemini), ErrGroupRPMExceeded)
	require.ErrorIs(t, svc.CheckBillingEligibility(ctx, user, key, group, nil, PlatformGemini), ErrGroupRPMExceeded)
	require.EqualValues(t, 3, atomic.LoadInt32(&repo.calls))
	require.EqualValues(t, 3, atomic.LoadInt32(&rpm.userGroupCalls))
	require.EqualValues(t, 1, atomic.LoadInt32(&rpm.userCalls))
	require.Empty(t, compositeRequestAdmissionScopeFromContext(ctx).rpm)
}

func TestBillingCacheServiceCompositeRPMConcurrentReentry(t *testing.T) {
	rpm := &userRPMCacheStub{}
	svc := newBillingServiceForRPM(t, rpm, nil)
	user := &User{ID: 1, RPMLimit: 1}
	group := &Group{ID: 7, RPMLimit: 1}
	ctx := WithCompositeBillingSelection(WithCompositeRequestAdmissionScope(context.Background()), &APIKeyGroupSelection{Group: group})
	const callers = 32
	errs := make(chan error, callers)
	var workers sync.WaitGroup
	for i := 0; i < callers; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			errs <- svc.checkCompositeSelectionRPM(ctx, user, nil, group)
		}()
	}
	workers.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, atomic.LoadInt32(&rpm.userGroupCalls))
	require.EqualValues(t, 1, atomic.LoadInt32(&rpm.userCalls))
}

func TestBillingCacheServiceCompositeRPMRechecksBalanceAndPlatformQuota(t *testing.T) {
	limit := 1.0
	now := time.Now()
	cache := &compositeRPMEligibilityCache{balance: 10, quota: &UserPlatformQuotaCacheEntry{
		SchemaVersion: UserPlatformQuotaCacheSchemaV1, DailyLimitUSD: &limit, DailyWindowStart: &now,
	}}
	rpm := &userRPMCacheStub{}
	svc := NewBillingCacheService(cache, nil, nil, nil, rpm, nil, &config.Config{}, &fakeQuotaRepo{})
	t.Cleanup(svc.Stop)
	user := &User{ID: 1, RPMLimit: 100}
	group := &Group{ID: 7, RPMLimit: 100}
	ctx := WithCompositeRequestAdmissionScope(context.Background())
	require.NoError(t, svc.CheckBillingEligibility(ctx, user, nil, group, nil, PlatformOpenAI))
	cache.balance = 0
	require.ErrorIs(t, svc.CheckBillingEligibility(ctx, user, nil, group, nil, PlatformGemini), ErrInsufficientBalance)
	cache.balance = 10
	cache.quota.DailyUsageUSD = limit
	require.ErrorIs(t, svc.CheckBillingEligibility(ctx, user, nil, group, nil, PlatformGemini), ErrUserPlatformDailyQuotaExhausted)
	cache.quota.DailyUsageUSD = 0
	require.NoError(t, svc.CheckBillingEligibility(ctx, user, nil, group, nil, PlatformGemini))
	require.Equal(t, []string{PlatformOpenAI, PlatformGemini, PlatformGemini}, cache.quotaPlatforms)
	require.Equal(t, 4, cache.balanceReads)
	require.EqualValues(t, 1, atomic.LoadInt32(&rpm.userCalls))
}

func TestBillingCacheServiceCompositeRPMRechecksSubscription(t *testing.T) {
	cache := &compositeRPMEligibilityCache{subscription: &SubscriptionCacheData{
		Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour),
	}}
	rpm := &userRPMCacheStub{}
	svc := NewBillingCacheService(cache, nil, nil, nil, rpm, nil, &config.Config{})
	t.Cleanup(svc.Stop)
	user := &User{ID: 1, RPMLimit: 100}
	group := &Group{ID: 7, RPMLimit: 100}
	sub := &UserSubscription{ID: 9, UserID: user.ID, GroupID: group.ID, Group: group}
	ctx := WithCompositeRequestAdmissionScope(context.Background())
	require.NoError(t, svc.CheckBillingEligibility(ctx, user, nil, group, sub))
	cache.subscription.Status = SubscriptionStatusExpired
	require.ErrorIs(t, svc.CheckBillingEligibility(ctx, user, nil, group, sub), ErrInsufficientBalance)
	cache.subscription.Status = SubscriptionStatusActive
	require.NoError(t, svc.CheckBillingEligibility(ctx, user, nil, group, sub))
	require.Equal(t, 3, cache.subscriptionReads)
	require.EqualValues(t, 1, atomic.LoadInt32(&rpm.userCalls))
}

func TestBillingCacheServiceCompositeRPMFundingFailureDoesNotAdmit(t *testing.T) {
	cache := &compositeRPMEligibilityCache{}
	rpm := &userRPMCacheStub{}
	svc := NewBillingCacheService(cache, nil, nil, nil, rpm, nil, &config.Config{})
	t.Cleanup(svc.Stop)
	user := &User{ID: 1, RPMLimit: 100}
	ctx := WithCompositeRequestAdmissionScope(context.Background())
	require.ErrorIs(t, svc.CheckBillingEligibility(ctx, user, nil, nil, nil), ErrInsufficientBalance)
	require.EqualValues(t, 0, atomic.LoadInt32(&rpm.userCalls))
	cache.balance = 10
	require.NoError(t, svc.CheckBillingEligibility(ctx, user, nil, nil, nil))
	require.EqualValues(t, 1, atomic.LoadInt32(&rpm.userCalls))
}
