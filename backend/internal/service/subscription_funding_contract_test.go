package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/dgraph-io/ristretto"
)

type billingCandidateListRepo struct {
	UserSubscriptionRepository
	calls   atomic.Int64
	subs    []UserSubscription
	err     error
	entered chan struct{}
	release chan struct{}
}

func (r *billingCandidateListRepo) ListActiveByUserID(context.Context, int64) ([]UserSubscription, error) {
	call := r.calls.Add(1)
	if call == 1 && r.entered != nil {
		close(r.entered)
		<-r.release
	}
	return r.subs, r.err
}

func TestSubscriptionFundingCandidateCache(t *testing.T) {
	cache, err := ristretto.NewCache(&ristretto.Config{NumCounters: 100, MaxCost: 100, BufferItems: 64})
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	repo := &billingCandidateListRepo{subs: []UserSubscription{{ID: 1, UserID: 2, GroupID: 3, Group: &Group{ID: 3, Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{4}}}}}}}
	svc := &SubscriptionService{userSubRepo: repo, subCacheL1: cache, subCacheTTL: time.Minute}
	ctx := context.Background()
	first, err := svc.ListBillingSubscriptions(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	first[0].Group.Extra.Subscription.UsableGroupIDs[0] = 99
	second, err := svc.ListBillingSubscriptions(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if repo.calls.Load() != 1 || second[0].Group.Extra.Subscription.UsableGroupIDs[0] != 4 {
		t.Fatal("hot cache must avoid SQL and return deep copies")
	}
	svc.InvalidateSubCacheSync(2, 3)
	if _, err := svc.ListBillingSubscriptions(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if repo.calls.Load() != 2 {
		t.Fatal("original-group invalidation must invalidate the user list")
	}
}

func TestSubscriptionFundingCandidateCacheInvalidationDuringFill(t *testing.T) {
	cache, err := ristretto.NewCache(&ristretto.Config{NumCounters: 100, MaxCost: 100, BufferItems: 64})
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	repo := &billingCandidateListRepo{entered: make(chan struct{}), release: make(chan struct{})}
	svc := &SubscriptionService{userSubRepo: repo, subCacheL1: cache, subCacheTTL: time.Minute}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _, _ = svc.ListBillingSubscriptions(context.Background(), 2) }()
	<-repo.entered
	svc.InvalidateSubCacheSync(2, 3)
	close(repo.release)
	wg.Wait()
	if _, err := svc.ListBillingSubscriptions(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	if repo.calls.Load() != 2 {
		t.Fatal("old in-flight fill survived invalidation")
	}
	repo.err = errors.New("database unavailable")
	svc.InvalidateSubCacheSync(2, 3)
	for i := 0; i < 2; i++ {
		if _, err := svc.ListBillingSubscriptions(context.Background(), 2); err == nil {
			t.Fatal("query failure must not become empty qualifications")
		}
	}
	if repo.calls.Load() != 4 {
		t.Fatal("failed reads must not populate the list cache")
	}
}

func TestSubscriptionFundingCandidateCacheSingleflight(t *testing.T) {
	cache, err := ristretto.NewCache(&ristretto.Config{NumCounters: 100, MaxCost: 100, BufferItems: 64})
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	repo := &billingCandidateListRepo{entered: make(chan struct{}), release: make(chan struct{})}
	svc := &SubscriptionService{userSubRepo: repo, subCacheL1: cache, subCacheTTL: time.Minute}
	const count = 32
	var wg sync.WaitGroup
	errors := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.ListBillingSubscriptions(context.Background(), 2)
			errors <- err
		}()
	}
	<-repo.entered
	close(repo.release)
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	if repo.calls.Load() != 1 {
		t.Fatalf("same-user cold reads = %d, want 1", repo.calls.Load())
	}
}

func TestSubscriptionFundingNegativeBalanceWithAuthorizedTarget(t *testing.T) {
	limit := 10.0
	original := &Group{ID: 1, Name: "original", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, DailyLimitUSD: &limit,
		Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{3}}}}
	first := &Group{ID: 2, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	target := &Group{ID: 3, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	now := time.Now()
	sub := UserSubscription{ID: 4, UserID: 5, GroupID: original.ID, Group: original, Status: SubscriptionStatusActive, StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(48 * time.Hour), DailyWindowStart: &now, WeeklyWindowStart: &now, MonthlyWindowStart: &now, DailyUsageUSD: 9}
	repo := &billingCandidateListRepo{subs: []UserSubscription{sub}}
	svc := &SubscriptionService{userSubRepo: repo, now: func() time.Time { return now }}
	user := &User{ID: 5, Balance: -5}
	key := &APIKey{User: user, GroupRoute: &APIKeyGroupRoute{Groups: []*Group{first, target}}}
	selection, err := SelectAPIKeyGroup(context.Background(), key, user, svc, true)
	if err != nil {
		t.Fatal(err)
	}
	if selection.Group.ID != target.ID || selection.Subscription == nil || selection.Subscription.GroupID != original.ID {
		t.Fatal("later target must use original subscription despite negative balance")
	}
	if SubscriptionCoversGroup(&sub, original) {
		t.Fatal("nonempty coverage must not fall back to original")
	}
	target.IsExclusive = true
	if _, err := selectCandidateGroup(context.Background(), user, target, svc, 0, true); !errors.Is(err, ErrGroupNotAllowed) {
		t.Fatalf("target independent access was bypassed: %v", err)
	}
	target.IsExclusive = false
	repo.subs[0].DailyUsageUSD = limit
	if _, err := selectCandidateGroup(context.Background(), user, target, svc, 0, true); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("depleted subscriptions and negative balance must reject: %v", err)
	}
}

func TestSubscriptionFundingIncludesSelf(t *testing.T) {
	for _, tc := range []struct {
		name string
		ids  []int64
	}{
		{"legacy default", nil},
		{"empty default", []int64{}},
		{"self only", []int64{1}},
		{"self and standard", []int64{1, 3}},
	} {
		for _, route := range []string{"legacy single group", "multi group"} {
			t.Run(tc.name+"/"+route, func(t *testing.T) {
				now := time.Now()
				original := &Group{ID: 1, Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription,
					Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: tc.ids}}}
				sub := UserSubscription{ID: 4, UserID: 5, GroupID: original.ID, Group: original, Status: SubscriptionStatusActive, StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(48 * time.Hour), DailyWindowStart: &now, WeeklyWindowStart: &now, MonthlyWindowStart: &now}
				repo := &billingCandidateListRepo{subs: []UserSubscription{sub}}
				svc := &SubscriptionService{userSubRepo: repo, now: func() time.Time { return now }}
				user := &User{ID: 5, Balance: -5}
				key := &APIKey{User: user, Group: original}
				if route == "multi group" {
					unfunded := &Group{ID: 2, Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
					key.GroupRoute = &APIKeyGroupRoute{Groups: []*Group{unfunded, original}}
				}
				selection, err := SelectAPIKeyGroup(context.Background(), key, user, svc, true)
				if err != nil {
					t.Fatal(err)
				}
				if selection.Group.ID != original.ID || selection.Subscription == nil || selection.Subscription.ID != sub.ID || selection.Subscription.GroupID != original.ID {
					t.Fatal("source group must use its own subscription despite negative balance")
				}
				if len(selection.SubscriptionCandidates) != 1 || selection.SubscriptionCandidates[0].ID != sub.ID {
					t.Fatal("source subscription must be admitted as a funding candidate")
				}
			})
		}
	}
}

func TestSubscriptionCoversGroupIncludesSelf(t *testing.T) {
	for _, tc := range []struct {
		name         string
		ids          []int64
		targetID     int64
		targetType   string
		targetStatus string
		sourceStatus string
		want         bool
	}{
		{"empty covers self", []int64{}, 1, SubscriptionTypeSubscription, StatusActive, StatusActive, true},
		{"empty excludes standard", []int64{}, 2, SubscriptionTypeStandard, StatusActive, StatusActive, false},
		{"explicit self", []int64{1}, 1, SubscriptionTypeSubscription, StatusActive, StatusActive, true},
		{"mixed covers self", []int64{1, 2}, 1, SubscriptionTypeSubscription, StatusActive, StatusActive, true},
		{"mixed covers standard", []int64{1, 2}, 2, SubscriptionTypeStandard, StatusActive, StatusActive, true},
		{"standard only excludes self", []int64{2}, 1, SubscriptionTypeSubscription, StatusActive, StatusActive, false},
		{"unlisted standard", []int64{1}, 2, SubscriptionTypeStandard, StatusActive, StatusActive, false},
		{"other subscription", []int64{1, 3}, 3, SubscriptionTypeSubscription, StatusActive, StatusActive, false},
		{"inactive standard", []int64{1, 2}, 2, SubscriptionTypeStandard, "inactive", StatusActive, false},
		{"inactive source", []int64{1}, 1, SubscriptionTypeSubscription, "inactive", "inactive", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &Group{ID: 1, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription, Status: tc.sourceStatus,
				Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: tc.ids}}}
			sub := &UserSubscription{GroupID: source.ID, Group: source}
			target := &Group{ID: tc.targetID, Platform: PlatformOpenAI, SubscriptionType: tc.targetType, Status: tc.targetStatus}
			if got := SubscriptionCoversGroup(sub, target); got != tc.want {
				t.Fatalf("SubscriptionCoversGroup = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSubscriptionFundingFailoverFreezesIdentityAndScope(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	original := &Group{ID: 1, Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{2}}}}
	target := &Group{ID: 2, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	fallback := &Group{ID: 3, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	sub := UserSubscription{ID: 4, UserID: 5, GroupID: original.ID, Group: original, Status: SubscriptionStatusActive, StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(48 * time.Hour), DailyWindowStart: &now, WeeklyWindowStart: &now, MonthlyWindowStart: &now}
	repo := &billingCandidateListRepo{subs: []UserSubscription{sub}}
	svc := &SubscriptionService{userSubRepo: repo, now: func() time.Time { return now }}
	user := &User{ID: 5, Balance: -1}
	initial, err := selectCandidateGroup(ctx, user, target, svc, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	original.Extra.Subscription.UsableGroupIDs = []int64{3}
	newSub := sub
	newSub.ID = 6
	newOriginal := *original
	newOriginal.ID = 7
	newSub.GroupID, newSub.Group = newOriginal.ID, &newOriginal
	repo.subs = append(repo.subs, newSub)
	if _, err := initial.SelectFallbackGroup(ctx, user, fallback); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("mid-request config or subscription added a payer: %v", err)
	}
	refreshed, err := initial.Refresh(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if len(refreshed.SubscriptionCandidates) != 1 || refreshed.SubscriptionCandidates[0].ID != sub.ID {
		t.Fatal("refresh must retain only the original source identity and admitted scope")
	}
}

func TestSubscriptionFundingPreChargeThreshold(t *testing.T) {
	limit := 10.0
	group := &Group{DailyLimitUSD: &limit, WeeklyLimitUSD: &limit, MonthlyLimitUSD: &limit}
	sub := &UserSubscription{DailyUsageUSD: 9, WeeklyUsageUSD: 9, MonthlyUsageUSD: 9}
	if d, w, m := sub.CheckAllLimits(group, 100); !d || !w || !m {
		t.Fatal("an available subscription must accept an entire request")
	}
	sub.DailyUsageUSD = 10
	if sub.CheckDailyLimit(group, 0) {
		t.Fatal("exactly 100 percent must reject the next charge")
	}
	sub.WeeklyUsageUSD, sub.MonthlyUsageUSD = 11, 10
	if sub.CheckWeeklyLimit(group, 0) || sub.CheckMonthlyLimit(group, 0) {
		t.Fatal("all limited dimensions use a strict precharge threshold")
	}
}

func TestSubscriptionFundingFingerprintStableAcrossPayers(t *testing.T) {
	id := int64(11)
	base := UsageBillingCommand{UserID: 1, APIKeyID: 2, AccountID: 3, ActualGroupID: 4, ActualCost: 5, SelectFundingSource: true, Model: "model", InputTokens: 10, APIKeyQuotaCost: 5}
	subscription := base
	subscription.SubscriptionID, subscription.SubscriptionCandidateIDs = &id, []int64{id}
	subscription.SubscriptionCost, subscription.BillingType = 5, BillingTypeSubscription
	balance := base
	balance.BalanceCost = 5
	if len(buildUsageBillingFingerprint(&subscription)) != 64 {
		t.Fatal("fingerprint must fit the existing VARCHAR(64) column")
	}
	if buildUsageBillingFingerprint(&subscription) != buildUsageBillingFingerprint(&balance) {
		t.Fatal("dynamic funding source changed fingerprint")
	}
	balance.ActualCost = 6
	if buildUsageBillingFingerprint(&subscription) == buildUsageBillingFingerprint(&balance) {
		t.Fatal("changed charge must conflict")
	}
	legacy := subscription
	legacy.SelectFundingSource = false
	legacyHash := buildLegacyUsageBillingFingerprint(&legacy)
	found := false
	for _, hash := range legacyUsageBillingFingerprints(&subscription) {
		found = found || hash == legacyHash
	}
	if !found {
		t.Fatal("legacy subscription fingerprint missing")
	}
}

func TestSubscriptionFundingSortExpiryResetAndID(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	limit := 10.0
	group := &Group{DailyLimitUSD: &limit}
	first := now.Add(time.Hour)
	second := now.Add(2 * time.Hour)
	expiry := now.Add(10 * 24 * time.Hour)
	subs := []*UserSubscription{
		{ID: 4, Group: &Group{}, ExpiresAt: expiry},
		{ID: 3, Group: group, DailyWindowStart: &second, ExpiresAt: expiry},
		{ID: 2, Group: group, DailyWindowStart: &first, ExpiresAt: expiry},
		{ID: 1, Group: group, DailyWindowStart: &first, ExpiresAt: expiry},
		{ID: 5, Group: &Group{}, ExpiresAt: expiry.Add(-time.Hour)},
	}
	SortBillingSubscriptions(subs)
	for i, want := range []int64{5, 1, 2, 3, 4} {
		if subs[i].ID != want {
			t.Fatalf("index %d got %d want %d", i, subs[i].ID, want)
		}
	}
}
