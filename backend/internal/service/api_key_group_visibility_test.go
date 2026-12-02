//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/stretchr/testify/require"
)

type visibilityUserRepo struct {
	UserRepository
	user *User
	err  error
}

func (r *visibilityUserRepo) GetByID(context.Context, int64) (*User, error) { return r.user, r.err }

type visibilitySubRepo struct {
	UserSubscriptionRepository
	subscriptions []UserSubscription
	err           error
	calls         int
}

func (r *visibilitySubRepo) ListActiveByUserID(_ context.Context, userID int64) ([]UserSubscription, error) {
	r.calls++
	// Match the repository's active-status and expiry predicates.
	active := make([]UserSubscription, 0)
	for _, sub := range r.subscriptions {
		if sub.UserID == userID && sub.IsActive() {
			active = append(active, sub)
		}
	}
	return active, r.err
}

type visibilityGroupRepo struct {
	GroupRepository
	groups []Group
}

func (r *visibilityGroupRepo) ListActive(context.Context) ([]Group, error) { return r.groups, nil }

func TestGetUserGroupVisibilityIncludesActiveSubscriptions(t *testing.T) {
	for _, restricted := range []bool{false, true} {
		t.Run(map[bool]string{false: "unrestricted", true: "restricted"}[restricted], func(t *testing.T) {
			now := time.Now()
			subs := &visibilitySubRepo{subscriptions: []UserSubscription{
				{UserID: 1, GroupID: 42, Status: SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour)},
				{UserID: 1, GroupID: 43, Status: SubscriptionStatusActive, ExpiresAt: now.Add(-time.Hour)},
				{UserID: 1, GroupID: 44, Status: "expired", ExpiresAt: now.Add(time.Hour)},
				{UserID: 2, GroupID: 45, Status: SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour)},
			}}
			svc := &APIKeyService{
				userRepo:    &visibilityUserRepo{user: &User{ID: 1, AllowedGroups: []int64{7}, RestrictPublicGroups: restricted}},
				userSubRepo: subs,
				groupRepo:   &visibilityGroupRepo{groups: []Group{{ID: 42, IsExclusive: true, SubscriptionType: "subscription"}}},
			}
			available, err := svc.GetAvailableGroups(context.Background(), 1)
			require.NoError(t, err)
			require.Len(t, available, 1)
			visible, restrict, err := svc.GetUserGroupVisibility(context.Background(), 1)
			require.NoError(t, err)
			require.Equal(t, restricted, restrict)
			require.Equal(t, map[int64]struct{}{7: {}, 42: {}}, visible)
			require.Contains(t, visible, available[0].ID, "a subscribed group that can be bound must be visible")
		})
	}
}

func TestGetUserGroupVisibilityEmptyAndErrors(t *testing.T) {
	failure := errors.New("repository unavailable")
	for _, tc := range []struct {
		name            string
		userErr, subErr error
	}{
		{name: "empty"}, {name: "user failure", userErr: failure}, {name: "subscription failure", subErr: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subs := &visibilitySubRepo{err: tc.subErr}
			svc := &APIKeyService{userRepo: &visibilityUserRepo{user: &User{ID: 1}, err: tc.userErr}, userSubRepo: subs}
			got, _, err := svc.GetUserGroupVisibility(context.Background(), 1)
			if tc.userErr != nil || tc.subErr != nil {
				require.ErrorIs(t, err, failure)
				require.Nil(t, got, "repository failures must not become anonymous visibility")
			} else {
				require.NoError(t, err)
				require.NotNil(t, got, "an empty logged-in user must not become anonymous")
				require.Empty(t, got)
			}
			if tc.userErr != nil {
				require.Zero(t, subs.calls)
			}
		})
	}
}

func TestIsGroupBindableBySubscriptionScope(t *testing.T) {
	for _, tc := range []struct {
		name             string
		subscriptionType string
		ids              []int64
		want             bool
	}{
		{name: "subscription includes self", subscriptionType: "subscription", ids: []int64{7, 42}, want: true},
		{name: "subscription excludes self", subscriptionType: "subscription", ids: []int64{7}, want: false},
		{name: "standard scope does not restrict binding", subscriptionType: "standard", ids: []int64{7}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group := &Group{
				ID: 42, SubscriptionType: tc.subscriptionType,
				Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: tc.ids}},
			}
			require.Equal(t, tc.want, isGroupBindableBySubscriptionScope(group))
		})
	}
}

func TestAPIKeyService_GetAvailableGroups_SubscriptionScope(t *testing.T) {
	for _, tc := range []struct {
		name         string
		subscription *domain.GroupSubscriptionExtra
		want         bool
	}{
		{name: "scope not configured", want: true},
		{name: "nil usable groups", subscription: &domain.GroupSubscriptionExtra{}, want: true},
		{name: "empty usable groups", subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{}}, want: true},
		{name: "scope excludes self", subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{7}}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subs := &visibilitySubRepo{subscriptions: []UserSubscription{
				{UserID: 1, GroupID: 42, Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour)},
			}}
			svc := &APIKeyService{
				userRepo:    &visibilityUserRepo{user: &User{ID: 1, AllowedGroups: []int64{42}, RestrictPublicGroups: true}},
				userSubRepo: subs,
				groupRepo: &visibilityGroupRepo{groups: []Group{{
					ID: 42, IsExclusive: true, SubscriptionType: "subscription",
					Extra: domain.GroupExtra{Subscription: tc.subscription},
				}}},
			}

			available, err := svc.GetAvailableGroups(context.Background(), 1)
			require.NoError(t, err)
			if tc.want {
				require.Len(t, available, 1)
				require.Equal(t, int64(42), available[0].ID)
			} else {
				require.Empty(t, available)
			}

			visible, _, err := svc.GetUserGroupVisibility(context.Background(), 1)
			require.NoError(t, err)
			require.Contains(t, visible, int64(42))

			subs.subscriptions = nil
			available, err = svc.GetAvailableGroups(context.Background(), 1)
			require.NoError(t, err)
			require.Empty(t, available, "a subscription group still requires an active subscription")
		})
	}
}

func TestAPIKeyService_GroupBinding_StandardAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name                string
		exclusive, restrict bool
		allowedGroups       []int64
		want                bool
	}{
		{name: "public", want: true},
		{name: "restricted public", restrict: true},
		{name: "allowed restricted public", restrict: true, allowedGroups: []int64{7}, want: true},
		{name: "exclusive", exclusive: true},
		{name: "allowed exclusive", exclusive: true, allowedGroups: []int64{7}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group := Group{
				ID: 7, SubscriptionType: "standard", IsExclusive: tc.exclusive,
				Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{42}}},
			}
			user := &User{ID: 1, AllowedGroups: tc.allowedGroups, RestrictPublicGroups: tc.restrict}
			svc := &APIKeyService{
				userRepo:    &visibilityUserRepo{user: user},
				userSubRepo: &visibilitySubRepo{},
				groupRepo:   &visibilityGroupRepo{groups: []Group{group}},
			}

			available, err := svc.GetAvailableGroups(context.Background(), 1)
			require.NoError(t, err)
			require.Equal(t, tc.want, len(available) == 1)
			require.Equal(t, tc.want, svc.canUserBindGroup(context.Background(), user, &group))
		})
	}
}
