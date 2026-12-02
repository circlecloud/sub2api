package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/stretchr/testify/require"
)

type rpmOverrideRepoForAuthCache struct {
	UserGroupRateRepository
	overrides map[int64]*int
	seen      []int64
}

func (r *rpmOverrideRepoForAuthCache) GetRPMOverrideByUserAndGroup(_ context.Context, _ int64, groupID int64) (*int, error) {
	r.seen = append(r.seen, groupID)
	return r.overrides[groupID], nil
}

func TestAPIKeyService_SnapshotRoundTrip_PreservesGroupRoute(t *testing.T) {
	svc := NewAPIKeyService(nil, nil, nil, nil, nil, nil, &config.Config{})
	legacyGroupID := int64(1)
	routeGroupID := int64(2)
	apiKey := &APIKey{
		ID:      10,
		UserID:  20,
		GroupID: &legacyGroupID,
		Key:     "k-route-cache",
		Status:  StatusActive,
		User: &User{
			ID:          20,
			Status:      StatusActive,
			Role:        RoleUser,
			Balance:     10,
			Concurrency: 2,
		},
		Group: &Group{
			ID:               legacyGroupID,
			Name:             "legacy",
			Platform:         PlatformAnthropic,
			Status:           StatusActive,
			SubscriptionType: SubscriptionTypeStandard,
			RateMultiplier:   1,
		},
		GroupRoute: &APIKeyGroupRoute{
			APIKeyID: 10,
			GroupIDs: []int64{routeGroupID, legacyGroupID},
			Groups: []*Group{
				{ID: routeGroupID, Name: "route", Platform: PlatformAnthropic, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1},
				{ID: legacyGroupID, Name: "legacy", Platform: PlatformAnthropic, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1},
			},
		},
	}

	snapshot := svc.snapshotFromAPIKey(context.Background(), apiKey)
	roundTrip := svc.snapshotToAPIKey(apiKey.Key, snapshot)

	require.NotNil(t, snapshot.GroupRoute)
	require.Equal(t, []int64{routeGroupID, legacyGroupID}, snapshot.GroupRoute.GroupIDs)
	require.NotNil(t, roundTrip.GroupRoute)
	require.Equal(t, []int64{routeGroupID, legacyGroupID}, roundTrip.GroupRoute.GroupIDs)
	require.Len(t, roundTrip.GroupRoute.Groups, 2)
	require.Equal(t, routeGroupID, roundTrip.GroupRoute.Groups[0].ID)
	require.Equal(t, legacyGroupID, roundTrip.GroupRoute.Groups[1].ID)
}

func TestAPIKeyService_SnapshotRoundTrip_PreservesSubscriptionSettingsForPrimaryAndRouteGroups(t *testing.T) {
	primaryGroupID := int64(1)
	routeGroupID := int64(2)
	primaryConcurrency := 7
	routeConcurrency := 11
	svc := &APIKeyService{}
	apiKey := &APIKey{
		ID:                  10,
		UserID:              20,
		GroupID:             &primaryGroupID,
		Key:                 "k-subscription-concurrency",
		RequestLimitsLoaded: true,
		Status:              StatusActive,
		User:                &User{ID: 20, Status: StatusActive, Role: RoleUser, Balance: 10, Concurrency: 2},
		Group: &Group{
			ID:               primaryGroupID,
			Name:             "primary",
			Platform:         PlatformAnthropic,
			Status:           StatusActive,
			SubscriptionType: SubscriptionTypeSubscription,
			Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{
				ResetType: domain.SubscriptionResetTypeCalendar, Concurrency: &primaryConcurrency,
			}},
			SubscriptionConcurrency: 7,
			RateMultiplier:          1,
		},
		GroupRoute: &APIKeyGroupRoute{
			APIKeyID: 10,
			GroupIDs: []int64{routeGroupID, primaryGroupID},
			Groups: []*Group{
				{ID: routeGroupID, Name: "route", Platform: PlatformAnthropic, Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{ResetType: domain.SubscriptionResetTypeRequest, Concurrency: &routeConcurrency}}, SubscriptionConcurrency: 11, RateMultiplier: 1},
				{ID: primaryGroupID, Name: "primary", Platform: PlatformAnthropic, Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{ResetType: domain.SubscriptionResetTypeCalendar, Concurrency: &primaryConcurrency}}, SubscriptionConcurrency: 7, RateMultiplier: 1},
			},
		},
	}

	snapshot := svc.snapshotFromAPIKey(context.Background(), apiKey)
	require.NotNil(t, snapshot)
	require.NotNil(t, snapshot.Group)
	require.NotNil(t, snapshot.GroupRoute)
	require.Len(t, snapshot.GroupRoute.Groups, 2)
	require.Equal(t, 7, snapshot.Group.SubscriptionConcurrency)
	require.Equal(t, domain.SubscriptionResetTypeCalendar, snapshot.Group.SubscriptionResetType)
	require.Equal(t, []int{11, 7}, []int{
		snapshot.GroupRoute.Groups[0].SubscriptionConcurrency,
		snapshot.GroupRoute.Groups[1].SubscriptionConcurrency,
	})

	payload, err := json.Marshal(&APIKeyAuthCacheEntry{Snapshot: snapshot})
	require.NoError(t, err)
	var restored APIKeyAuthCacheEntry
	require.NoError(t, json.Unmarshal(payload, &restored))

	roundTrip, used, err := svc.applyAuthCacheEntry(apiKey.Key, &restored)
	require.NoError(t, err)
	require.True(t, used)
	require.NotNil(t, roundTrip.Group)
	require.Equal(t, 7, roundTrip.Group.SubscriptionConcurrencyValue())
	require.Equal(t, domain.SubscriptionResetTypeCalendar, roundTrip.Group.SubscriptionResetType())
	require.NotNil(t, roundTrip.GroupRoute)
	require.Len(t, roundTrip.GroupRoute.Groups, 2)
	require.Equal(t, 11, roundTrip.GroupRoute.Groups[0].SubscriptionConcurrencyValue())
	require.Equal(t, domain.SubscriptionResetTypeRequest, roundTrip.GroupRoute.Groups[0].SubscriptionResetType())
	require.Equal(t, 7, roundTrip.GroupRoute.Groups[1].SubscriptionConcurrencyValue())
	require.Equal(t, domain.SubscriptionResetTypeCalendar, roundTrip.GroupRoute.Groups[1].SubscriptionResetType())
}

func TestAPIKeyService_SnapshotRoundTrip_RebindsRPMOverrideToSelectedRouteGroup(t *testing.T) {
	primaryGroupID := int64(1)
	selectedGroupID := int64(2)
	primaryOverride := 10
	selectedOverride := 20
	repo := &rpmOverrideRepoForAuthCache{overrides: map[int64]*int{
		primaryGroupID:  &primaryOverride,
		selectedGroupID: &selectedOverride,
	}}
	svc := NewAPIKeyService(nil, nil, nil, nil, repo, nil, &config.Config{})
	apiKey := &APIKey{
		ID:      10,
		UserID:  20,
		GroupID: &primaryGroupID,
		Key:     "k-route-cache-rpm",
		Status:  StatusActive,
		User:    &User{ID: 20, Status: StatusActive, Role: RoleUser, Balance: 10, Concurrency: 2},
		Group:   &Group{ID: primaryGroupID, Name: "primary", Platform: PlatformAnthropic, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1},
		GroupRoute: &APIKeyGroupRoute{
			APIKeyID: 10,
			GroupIDs: []int64{primaryGroupID, selectedGroupID},
			Groups: []*Group{
				{ID: primaryGroupID, Name: "primary", Platform: PlatformAnthropic, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1},
				{ID: selectedGroupID, Name: "selected", Platform: PlatformAnthropic, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1},
			},
		},
	}

	snapshot := svc.snapshotFromAPIKey(context.Background(), apiKey)
	roundTrip := svc.snapshotToAPIKey(apiKey.Key, snapshot)
	selectedCopy := *roundTrip
	selectedUser := *roundTrip.User
	selectedCopy.User = &selectedUser
	selectedCopy.GroupID = &selectedGroupID
	selectedCopy.Group = roundTrip.GroupRoute.Groups[1]
	SetAPIKeyUserGroupRPMOverride(&selectedCopy, selectedGroupID)

	require.Equal(t, []int64{primaryGroupID, primaryGroupID, selectedGroupID}, repo.seen)
	require.NotNil(t, roundTrip.User.UserGroupRPMOverride)
	require.Equal(t, primaryOverride, *roundTrip.User.UserGroupRPMOverride)
	require.NotNil(t, selectedCopy.User.UserGroupRPMOverride)
	require.Equal(t, selectedOverride, *selectedCopy.User.UserGroupRPMOverride)
}
