package service

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type selectorUserSubRepo struct {
	userSubRepoNoop
	subs map[int64]*UserSubscription
}

func (r *selectorUserSubRepo) ListActiveByUserID(_ context.Context, userID int64) ([]UserSubscription, error) {
	var subs []UserSubscription
	for _, sub := range r.subs {
		if sub != nil && sub.UserID == userID && sub.Status == SubscriptionStatusActive {
			subs = append(subs, *sub)
		}
	}
	return subs, nil
}

func (r *selectorUserSubRepo) GetByUserIDAndGroupID(ctx context.Context, userID, groupID int64) (*UserSubscription, error) {
	return r.GetActiveByUserIDAndGroupID(ctx, userID, groupID)
}

func (r *selectorUserSubRepo) GetByID(_ context.Context, id int64) (*UserSubscription, error) {
	for _, sub := range r.subs {
		if sub != nil && sub.ID == id {
			clone := *sub
			return &clone, nil
		}
	}
	return nil, ErrSubscriptionNotFound
}

func (r *selectorUserSubRepo) GetActiveByUserIDAndGroupID(_ context.Context, userID, groupID int64) (*UserSubscription, error) {
	sub := r.subs[groupID]
	if sub == nil || sub.UserID != userID {
		return nil, ErrSubscriptionNotFound
	}
	clone := *sub
	return &clone, nil
}

func (r *selectorUserSubRepo) ActivatePendingWindows(_ context.Context, id int64, start time.Time, daily, weekly, monthly bool) error {
	for _, sub := range r.subs {
		if sub == nil || sub.ID != id {
			continue
		}
		if daily && sub.DailyWindowStart == nil {
			sub.DailyWindowStart = &start
		}
		if weekly && sub.WeeklyWindowStart == nil {
			sub.WeeklyWindowStart = &start
		}
		if monthly && sub.MonthlyWindowStart == nil {
			sub.MonthlyWindowStart = &start
		}
		return nil
	}
	return ErrSubscriptionNotFound
}

func (r *selectorUserSubRepo) UpdateStatus(context.Context, int64, string) error { return nil }
func (r *selectorUserSubRepo) ActivateWindows(context.Context, int64, time.Time, time.Time) error {
	return nil
}
func (r *selectorUserSubRepo) ResetDailyUsage(context.Context, int64, *time.Time, time.Time) error {
	return nil
}
func (r *selectorUserSubRepo) ResetWeeklyUsage(context.Context, int64, *time.Time, time.Time) error {
	return nil
}
func (r *selectorUserSubRepo) ResetMonthlyUsage(context.Context, int64, *time.Time, time.Time) error {
	return nil
}
func (r *selectorUserSubRepo) IncrementUsage(context.Context, int64, float64) error { return nil }
func (r *selectorUserSubRepo) ListActiveUserIDsByGroupID(context.Context, int64) ([]int64, error) {
	return nil, nil
}
func (r *selectorUserSubRepo) BatchUpdateExpiredStatus(context.Context) ([]ExpiredSubscriptionRef, error) {
	return nil, nil
}
func (r *selectorUserSubRepo) ListByGroupID(context.Context, int64, pagination.PaginationParams) ([]UserSubscription, *pagination.PaginationResult, error) {
	return nil, nil, nil
}

func TestSelectAPIKeyGroupUsesLegacySingleGroup(t *testing.T) {
	group := &Group{ID: 1, Name: "standard", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	user := &User{ID: 10, Balance: 1}
	apiKey := &APIKey{ID: 100, User: user, Group: group}
	apiKey.GroupID = &group.ID

	selection, err := SelectAPIKeyGroup(context.Background(), apiKey, user, nil, false)
	require.NoError(t, err)
	require.Equal(t, group, selection.Group)
	require.Nil(t, selection.Subscription)
	require.Equal(t, 0, selection.SortOrder)
}

func TestSelectAPIKeyGroupRouteFallsThroughByOrder(t *testing.T) {
	standard := &Group{ID: 1, Name: "standard", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	subGroup := &Group{ID: 2, Name: "sub", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription}
	user := &User{ID: 10, Balance: 0}
	apiKey := &APIKey{
		ID:         100,
		User:       user,
		GroupRoute: &APIKeyGroupRoute{Groups: []*Group{standard, subGroup}},
	}
	activeSub := &UserSubscription{
		ID:        20,
		UserID:    user.ID,
		GroupID:   subGroup.ID,
		Group:     subGroup,
		Status:    SubscriptionStatusActive,
		ExpiresAt: time.Now().Add(time.Hour),
	}
	subscriptionService := NewSubscriptionService(nil, &selectorUserSubRepo{subs: map[int64]*UserSubscription{subGroup.ID: activeSub}}, nil, nil, &configForSelector)

	selection, err := SelectAPIKeyGroup(context.Background(), apiKey, user, subscriptionService, false)
	require.NoError(t, err)
	require.Equal(t, subGroup, selection.Group)
	require.NotNil(t, selection.Subscription)
	require.Equal(t, activeSub.ID, selection.Subscription.ID)
	require.Equal(t, 1, selection.SortOrder)
}

func TestSelectAPIKeyGroupCandidatesIncludesAllBillingEligibleGroups(t *testing.T) {
	limit := 1.0
	first := &Group{ID: 1, Name: "first", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, DailyLimitUSD: &limit}
	limited := &Group{ID: 2, Name: "limited", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, DailyLimitUSD: &limit}
	second := &Group{ID: 3, Name: "second", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, DailyLimitUSD: &limit}
	user := &User{ID: 10, Balance: 0}
	apiKey := &APIKey{ID: 100, User: user, GroupRoute: &APIKeyGroupRoute{Groups: []*Group{first, limited, second}}}
	now := time.Now()
	repo := &selectorUserSubRepo{subs: map[int64]*UserSubscription{
		first.ID: {
			ID:               21,
			UserID:           user.ID,
			GroupID:          first.ID,
			Group:            first,
			Status:           SubscriptionStatusActive,
			ExpiresAt:        now.Add(time.Hour),
			DailyWindowStart: &now,
			DailyUsageUSD:    0,
		},
		limited.ID: {
			ID:               22,
			UserID:           user.ID,
			GroupID:          limited.ID,
			Group:            limited,
			Status:           SubscriptionStatusActive,
			ExpiresAt:        now.Add(time.Hour),
			DailyWindowStart: &now,
			DailyUsageUSD:    2,
		},
		second.ID: {
			ID:               23,
			UserID:           user.ID,
			GroupID:          second.ID,
			Group:            second,
			Status:           SubscriptionStatusActive,
			ExpiresAt:        now.Add(time.Hour),
			DailyWindowStart: &now,
			DailyUsageUSD:    0,
		},
	}}
	subscriptionService := NewSubscriptionService(nil, repo, nil, nil, &configForSelector)

	selections, err := SelectAPIKeyGroupCandidates(context.Background(), apiKey, user, subscriptionService, true)

	require.NoError(t, err)
	require.Len(t, selections, 2)
	require.Equal(t, first.ID, selections[0].Group.ID)
	require.Equal(t, 0, selections[0].SortOrder)
	require.Equal(t, second.ID, selections[1].Group.ID)
	require.Equal(t, 2, selections[1].SortOrder)
}

func TestSelectAPIKeyGroupRouteRejectsWhenAllUnavailable(t *testing.T) {
	limit := 1.0
	standard := &Group{ID: 1, Name: "standard", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	subGroup := &Group{ID: 2, Name: "sub", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, DailyLimitUSD: &limit}
	user := &User{ID: 10, Balance: 0}
	apiKey := &APIKey{ID: 100, User: user, GroupRoute: &APIKeyGroupRoute{Groups: []*Group{standard, subGroup}}}
	now := time.Now()
	activeSub := &UserSubscription{
		ID:               20,
		UserID:           user.ID,
		GroupID:          subGroup.ID,
		Group:            subGroup,
		Status:           SubscriptionStatusActive,
		ExpiresAt:        now.Add(time.Hour),
		DailyWindowStart: &now,
		DailyUsageUSD:    2,
	}
	subscriptionService := NewSubscriptionService(nil, &selectorUserSubRepo{subs: map[int64]*UserSubscription{subGroup.ID: activeSub}}, nil, nil, &configForSelector)

	selection, err := SelectAPIKeyGroup(context.Background(), apiKey, user, subscriptionService, false)
	require.Nil(t, selection)
	require.ErrorIs(t, err, ErrInsufficientBalance)
}

func TestSelectAPIKeyGroupPreviewDoesNotRunWindowMaintenance(t *testing.T) {
	limit := 1.0
	subGroup := &Group{ID: 2, Name: "sub", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, DailyLimitUSD: &limit}
	user := &User{ID: 10, Balance: 0}
	apiKey := &APIKey{ID: 100, User: user, GroupRoute: &APIKeyGroupRoute{Groups: []*Group{subGroup}}}
	past := time.Now().Add(-48 * time.Hour)
	activeSub := &UserSubscription{
		ID:               20,
		UserID:           user.ID,
		GroupID:          subGroup.ID,
		Group:            subGroup,
		Status:           SubscriptionStatusActive,
		ExpiresAt:        time.Now().Add(time.Hour),
		DailyWindowStart: &past,
		DailyUsageUSD:    2,
	}
	repo := &selectorUserSubRepo{subs: map[int64]*UserSubscription{subGroup.ID: activeSub}}
	subscriptionService := NewSubscriptionService(nil, repo, nil, nil, &configForSelector)

	selection, err := SelectAPIKeyGroup(context.Background(), apiKey, user, subscriptionService, true)
	require.NoError(t, err)
	require.Equal(t, subGroup, selection.Group)
	require.Equal(t, 0.0, selection.Subscription.DailyUsageUSD)
	require.Equal(t, 2.0, activeSub.DailyUsageUSD, "preview must not mutate repo/cache object")
}

func TestSelectAPIKeyGroupRequiresGroup(t *testing.T) {
	selection, err := SelectAPIKeyGroup(context.Background(), &APIKey{}, &User{ID: 1, Balance: 1}, nil, false)
	require.Nil(t, selection)
	require.ErrorIs(t, err, ErrGroupRequired)
}

func TestSelectAPIKeyAvailableGroupCandidatesUsesRoutingAvailabilityOnly(t *testing.T) {
	subscription := &Group{ID: 1, Name: "subscription", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription}
	standard := &Group{ID: 2, Name: "standard", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	user := &User{ID: 10, Balance: 0}
	apiKey := &APIKey{ID: 100, User: user, GroupRoute: &APIKeyGroupRoute{Groups: []*Group{subscription, standard}}}

	selections, err := SelectAPIKeyAvailableGroupCandidates(context.Background(), apiKey, user)

	require.NoError(t, err)
	require.Len(t, selections, 2)
	require.Equal(t, subscription.ID, selections[0].Group.ID)
	require.Nil(t, selections[0].Subscription)
	require.Equal(t, standard.ID, selections[1].Group.ID)
	require.Nil(t, selections[1].Subscription)
}

func TestSelectAPIKeyGroupRouteSkipsDisabledPrimary(t *testing.T) {
	primary := &Group{ID: 1, Name: "primary", Status: StatusDisabled, SubscriptionType: SubscriptionTypeStandard}
	backup := &Group{ID: 2, Name: "backup", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	user := &User{ID: 10, Balance: 1}
	apiKey := &APIKey{ID: 100, User: user, Group: primary, GroupRoute: &APIKeyGroupRoute{Groups: []*Group{primary, backup}}}
	apiKey.GroupID = &primary.ID

	selection, err := SelectAPIKeyGroup(context.Background(), apiKey, user, nil, false)

	require.NoError(t, err)
	require.Equal(t, backup.ID, selection.Group.ID)
	require.Equal(t, 1, selection.SortOrder)
}

func TestSelectAPIKeyGroupRouteSkipsDeletedPrimary(t *testing.T) {
	primary := &Group{ID: 1, Name: "primary", Status: "deleted", SubscriptionType: SubscriptionTypeStandard}
	backup := &Group{ID: 2, Name: "backup", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	user := &User{ID: 10, Balance: 1}
	apiKey := &APIKey{ID: 100, User: user, Group: primary, GroupRoute: &APIKeyGroupRoute{Groups: []*Group{primary, backup}}}
	apiKey.GroupID = &primary.ID

	selection, err := SelectAPIKeyGroup(context.Background(), apiKey, user, nil, false)

	require.NoError(t, err)
	require.Equal(t, backup.ID, selection.Group.ID)
	require.Equal(t, 1, selection.SortOrder)
}

func TestSelectAPIKeyGroupCandidatesSkipsDisabledBackupAndPreservesSortOrder(t *testing.T) {
	first := &Group{ID: 1, Name: "first", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	disabled := &Group{ID: 2, Name: "disabled", Status: StatusDisabled, SubscriptionType: SubscriptionTypeStandard}
	third := &Group{ID: 3, Name: "third", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	user := &User{ID: 10, Balance: 1}
	apiKey := &APIKey{ID: 100, User: user, GroupRoute: &APIKeyGroupRoute{Groups: []*Group{first, disabled, third}}}

	selections, err := SelectAPIKeyGroupCandidates(context.Background(), apiKey, user, nil, false)

	require.NoError(t, err)
	require.Len(t, selections, 2)
	require.Equal(t, first.ID, selections[0].Group.ID)
	require.Equal(t, 0, selections[0].SortOrder)
	require.Equal(t, third.ID, selections[1].Group.ID)
	require.Equal(t, 2, selections[1].SortOrder)
}

func TestSelectAPIKeyGroupRouteReturnsNoAvailableWhenAllGroupsDisabled(t *testing.T) {
	first := &Group{ID: 1, Name: "first", Status: StatusDisabled, SubscriptionType: SubscriptionTypeStandard}
	second := &Group{ID: 2, Name: "second", Status: StatusDisabled, SubscriptionType: SubscriptionTypeStandard}
	user := &User{ID: 10, Balance: 1}
	apiKey := &APIKey{ID: 100, User: user, GroupRoute: &APIKeyGroupRoute{Groups: []*Group{first, second}}}

	selection, err := SelectAPIKeyGroup(context.Background(), apiKey, user, nil, false)

	require.Nil(t, selection)
	require.ErrorIs(t, err, ErrNoAvailableBillingGroup)
}

func TestSelectAPIKeyGroupRouteSkipsExclusiveGroupWhenUserNoLongerAllowed(t *testing.T) {
	exclusive := &Group{ID: 1, Name: "exclusive", Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard}
	backup := &Group{ID: 2, Name: "backup", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	user := &User{ID: 10, Balance: 1, AllowedGroups: []int64{backup.ID}}
	apiKey := &APIKey{ID: 100, User: user, GroupRoute: &APIKeyGroupRoute{Groups: []*Group{exclusive, backup}}}

	selection, err := SelectAPIKeyGroup(context.Background(), apiKey, user, nil, false)

	require.NoError(t, err)
	require.Equal(t, backup.ID, selection.Group.ID)
	require.Equal(t, 1, selection.SortOrder)
}

func TestSelectAPIKeyGroupCandidatesDetailedPreservesOrderedFailuresAndDeduplicatesBalance(t *testing.T) {
	payg := &Group{ID: 3, Name: "按量计费", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	coveredPayg := &Group{ID: 4, Name: "备用按量", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	disabled := &Group{ID: 6, Name: "停用分组", Status: StatusDisabled, SubscriptionType: SubscriptionTypeStandard}
	notAllowed := &Group{ID: 7, Name: "专属分组", Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard}
	subGroup := &Group{ID: 5, Name: "不限额订阅", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription}
	user := &User{ID: 10, Balance: 0}
	apiKey := &APIKey{ID: 100, User: user, GroupRoute: &APIKeyGroupRoute{Groups: []*Group{payg, coveredPayg, disabled, notAllowed, subGroup}}}
	activeSub := &UserSubscription{ID: 20, UserID: user.ID, GroupID: subGroup.ID, Group: subGroup, Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour)}
	subscriptionService := NewSubscriptionService(nil, &selectorUserSubRepo{subs: map[int64]*UserSubscription{subGroup.ID: activeSub}}, nil, nil, &configForSelector)

	candidates, state, err := SelectAPIKeyGroupCandidatesDetailed(context.Background(), apiKey, user, subscriptionService, true)

	require.NoError(t, err)
	require.Len(t, candidates, 1)
	require.Equal(t, subGroup.ID, candidates[0].Group.ID)
	require.NotNil(t, state)
	require.Len(t, state.Statuses, 5)
	require.Equal(t, []int64{payg.ID, coveredPayg.ID, disabled.ID, notAllowed.ID, subGroup.ID}, []int64{
		state.Statuses[0].Group.ID,
		state.Statuses[1].Group.ID,
		state.Statuses[2].Group.ID,
		state.Statuses[3].Group.ID,
		state.Statuses[4].Group.ID,
	})
	require.True(t, state.Statuses[1].BalanceCovered)
	failures := state.Failures()
	require.Len(t, failures, 3)
	require.Equal(t, []string{GroupFailureCodeInsufficientBalance, GroupFailureCodeDisabled, GroupFailureCodeNotAllowed}, []string{failures[0].Code, failures[1].Code, failures[2].Code})
	require.Equal(t, []int64{payg.ID, disabled.ID, notAllowed.ID}, []int64{failures[0].GroupID, failures[1].GroupID, failures[2].GroupID})
}

func TestSelectAPIKeyAvailableGroupCandidatesDetailedSimpleModeKeepsZeroBalanceGroups(t *testing.T) {
	first := &Group{ID: 1, Name: "first", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	second := &Group{ID: 2, Name: "second", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	user := &User{ID: 10, Balance: 0}
	apiKey := &APIKey{ID: 100, User: user, GroupRoute: &APIKeyGroupRoute{Groups: []*Group{first, second}}}

	candidates, state, err := SelectAPIKeyAvailableGroupCandidatesDetailed(context.Background(), apiKey, user)

	require.NoError(t, err)
	require.Len(t, candidates, 2)
	require.Empty(t, state.Failures())
	require.False(t, state.Complete())
}

func TestAPIKeyGroupRouteStateSummaryAndStatus(t *testing.T) {
	first := &Group{ID: 5, Name: "分组名称", Status: StatusActive}
	second := &Group{ID: 3, Name: "按量计费", Status: StatusActive}
	state := NewAPIKeyGroupRouteState([]*Group{first, second})
	state.RecordFailure(0, GroupFailurePhaseHandler, GroupFailureCodeNoAvailableAccounts, "database detail must not leak", errors.New("database detail must not leak"))
	state.RecordFailure(1, GroupFailurePhaseSelector, GroupFailureCodeInsufficientBalance, "raw balance detail", ErrInsufficientBalance)

	require.True(t, state.Complete())
	require.Equal(t, http.StatusServiceUnavailable, state.HTTPStatus())
	require.Equal(t, "当前请求无可用分组: 分组 分组名称(#5) 无可用账号, 分组 按量计费(#3) 账户余额不足", state.Summary())
	failures := state.Failures()
	require.Equal(t, "无可用账号", failures[0].Message)
	require.NotContains(t, state.Summary(), "database")
}

func TestAPIKeyGroupRouteStateSelectionIdentityHandlesDuplicateSortOrderAndGroupID(t *testing.T) {
	first := &Group{ID: 7, Name: "first", Status: StatusActive}
	second := &Group{ID: 7, Name: "second", Status: StatusActive}
	state := NewAPIKeyGroupRouteState([]*Group{first, second})
	firstSelection := &APIKeyGroupSelection{Group: first, SortOrder: 3}
	secondSelection := &APIKeyGroupSelection{Group: &Group{ID: 7, Name: "second clone", Status: StatusActive}, SortOrder: 3}
	state.SetSelectionAt(0, firstSelection)
	state.SetSelectionAt(1, secondSelection)

	require.True(t, state.RecordSelectionFailure(secondSelection, GroupFailurePhaseHandler, GroupFailureCodeNoAvailableAccounts, "", ErrNoAvailableAccounts))
	require.Nil(t, state.Statuses[0].Failure)
	require.NotNil(t, state.Statuses[1].Failure)
	require.Equal(t, "second clone", state.Statuses[1].Group.Name)
}

func TestAPIKeyGroupRouteStateSetSelectionUsesStableEntryIdentity(t *testing.T) {
	first := &Group{ID: 11, Name: "first", Status: StatusActive}
	second := &Group{ID: 12, Name: "second", Status: StatusActive}
	third := &Group{ID: 13, Name: "third", Status: StatusActive}
	state := NewAPIKeyGroupRouteState([]*Group{first, second, third})
	selection := &APIKeyGroupSelection{Group: third, SortOrder: 0}

	state.SetSelection(selection)
	require.True(t, state.RecordSelectionFailure(selection, GroupFailurePhaseHandler, GroupFailureCodeNoAvailableAccounts, "", ErrNoAvailableAccounts))

	require.Nil(t, state.Statuses[0].Failure, "external SortOrder must not be treated as the route entry index")
	require.Nil(t, state.Statuses[1].Failure)
	require.NotNil(t, state.Statuses[2].Failure)
	require.Equal(t, third.ID, state.Statuses[2].Failure.GroupID)
}

func TestAPIKeyGroupRouteStateSetSelectionRejectsAmbiguousDuplicateEntry(t *testing.T) {
	duplicate := &Group{ID: 21, Name: "duplicate", Status: StatusActive}
	state := NewAPIKeyGroupRouteState([]*Group{duplicate, duplicate})
	selection := &APIKeyGroupSelection{Group: duplicate, SortOrder: 9}

	state.SetSelection(selection)

	require.False(t, state.RecordSelectionFailure(selection, GroupFailurePhaseHandler, GroupFailureCodeNoAvailableAccounts, "", ErrNoAvailableAccounts))
	require.Empty(t, state.Failures())
}

func TestSelectAPIKeyAvailableGroupCandidatesDetailedPreservesDuplicateGroupEntries(t *testing.T) {
	first := &Group{ID: 7, Name: "first", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	second := &Group{ID: 7, Name: "second", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard}
	user := &User{ID: 10, Balance: 100}
	apiKey := &APIKey{ID: 100, User: user, GroupRoute: &APIKeyGroupRoute{Groups: []*Group{first, second}}}

	candidates, state, err := SelectAPIKeyAvailableGroupCandidatesDetailed(context.Background(), apiKey, user)

	require.NoError(t, err)
	require.Len(t, candidates, 2)
	require.Same(t, first, candidates[0].Group)
	require.Same(t, second, candidates[1].Group)
	require.Len(t, state.Statuses, 2)
	require.Same(t, first, state.Statuses[0].Group)
	require.Same(t, second, state.Statuses[1].Group)
}

func TestAPIKeyGroupRouteStatePureBillingAndPermissionFailuresUseForbidden(t *testing.T) {
	first := &Group{ID: 1, Status: StatusActive}
	second := &Group{ID: 2, Status: StatusActive}
	state := NewAPIKeyGroupRouteState([]*Group{first, second})
	state.RecordFailure(0, GroupFailurePhaseSelector, GroupFailureCodeInsufficientBalance, "", ErrInsufficientBalance)
	state.RecordFailure(1, GroupFailurePhaseSelector, GroupFailureCodeNotAllowed, "", nil)

	require.True(t, state.Complete())
	require.Equal(t, http.StatusForbidden, state.HTTPStatus())
}

func TestAPIKeyGroupRouteStateDoesNotTreatCancellationAsGroupFailure(t *testing.T) {
	first := &Group{ID: 1, Status: StatusActive}
	second := &Group{ID: 2, Status: StatusActive}
	state := NewAPIKeyGroupRouteState([]*Group{first, second})

	require.False(t, state.RecordFailureFromError(0, GroupFailurePhaseSelector, context.Canceled))
	state.RecordFailure(1, GroupFailurePhaseSelector, GroupFailureCodeInsufficientBalance, "", ErrInsufficientBalance)
	require.False(t, state.Complete())
	require.Len(t, state.Failures(), 1)
}

func TestAPIKeyGroupRouteStatePublishesCompatibilityWithOriginalClassification(t *testing.T) {
	first := &Group{ID: 1, Name: "openai", Status: StatusActive}
	second := &Group{ID: 2, Name: "gemini", Status: StatusActive}
	state := NewAPIKeyGroupRouteState([]*Group{first, second})
	firstSelection := &APIKeyGroupSelection{Group: first, SortOrder: 0}
	secondSelection := &APIKeyGroupSelection{Group: second, SortOrder: 1}
	state.SetSelectionAt(0, firstSelection)
	state.SetSelectionAt(1, secondSelection)

	for _, err := range []error{
		ErrGroupRequestNotSupported,
		&OpenAIAccountSelectionError{Reason: OpenAISelectionFailureReasonEndpointIncompatible},
		&OpenAIAccountSelectionError{Reason: OpenAISelectionFailureReasonModelUnsupported},
		&OpenAIAccountSelectionError{Reason: OpenAISelectionFailureReasonChannelModelRestricted},
		NewChannelModelRestrictionError(first.ID, first.Name, "gpt-test", "gpt-test"),
	} {
		require.True(t, IsAPIKeyGroupRequestCompatibilityError(err), "error=%T", err)
	}
	require.True(t, state.RecordSelectionFailureFromError(firstSelection, GroupFailurePhaseHandler, ErrGroupModelNotSupported))
	require.True(t, state.RecordSelectionFailure(secondSelection, GroupFailurePhaseHandler, GroupFailureCodeNoAvailableAccounts, "", ErrNoAvailableAccounts))

	require.True(t, state.Complete())
	require.True(t, state.Statuses[0].Skipped)
	require.Len(t, state.Failures(), 1)
	require.Equal(t, int64(2), state.Failures()[0].GroupID)
	require.Len(t, state.PublicFailures(), 2)
	require.Equal(t, "不支持当前模型", state.PublicFailures()[0].Message)
	require.Contains(t, state.Summary(), "分组 openai(#1) 不支持当前模型")
}

func TestAPIKeyGroupRouteStateAllRequestCompatibilitySkippedUsesGenericSummary(t *testing.T) {
	first := &Group{ID: 1, Status: StatusActive}
	second := &Group{ID: 2, Status: StatusActive}
	state := NewAPIKeyGroupRouteState([]*Group{first, second})
	state.SetSelectionAt(0, &APIKeyGroupSelection{Group: first, SortOrder: 0})
	state.SetSelectionAt(1, &APIKeyGroupSelection{Group: second, SortOrder: 1})

	require.True(t, state.SkipFailure(0))
	require.True(t, state.SkipFailure(1))
	require.True(t, state.Complete())
	require.Empty(t, state.Failures())
	require.Equal(t, "当前请求无可用分组", state.Summary())
}

func TestAPIKeyGroupRoutePublicFailuresRetainActualReasonsAndOrder(t *testing.T) {
	groups := []*Group{{ID: 101, Name: "Pro"}, {ID: 27, Name: "Luna专用分组"}, {ID: 19, Name: "特价Plus"}, {ID: 21, Name: "福利分组(随时暴毙)"}, {ID: 4, Name: "Plus"}}
	state := NewAPIKeyGroupRouteState(groups)
	state.RecordFailureFromError(0, GroupFailurePhaseHandler, ErrNoAvailableAccounts)
	state.RecordFailureFromError(1, GroupFailurePhaseHandler, NewChannelModelRestrictionError(27, groups[1].Name, "gpt-6.1-sol", "mapped-model"))
	for i := 2; i < len(groups); i++ {
		state.RecordFailure(i, GroupFailurePhaseSelector, GroupFailureCodeDisabled, "", nil)
	}
	require.True(t, state.Complete())
	require.Equal(t, "模型 gpt-6.1-sol 无可用分组: 分组 Pro(#101) 无可用账号, 分组 Luna专用分组(#27) 不支持当前模型", state.SummaryForModel("gpt-6.1-sol"))
	require.Len(t, state.PublicFailures(), 2)
	require.Equal(t, GroupFailureCodeNoAvailableAccounts, state.PublicFailures()[0].Code)
	require.Equal(t, GroupFailureCodeRequestNotSupported, state.PublicFailures()[1].Code)
	require.Len(t, state.Diagnostics(), 5)
	require.Equal(t, http.StatusServiceUnavailable, state.HTTPStatus())
}

func TestAPIKeyGroupRouteCompatibilityPreservesHTTPAndFundingSemantics(t *testing.T) {
	for _, first := range []string{"", GroupFailureCodeDisabled, GroupFailureCodeUsageLimitExceeded, GroupFailureCodeInsufficientBalance, GroupFailureCodeNoAvailableAccounts} {
		t.Run(first, func(t *testing.T) {
			groups := []*Group{{ID: 1, Name: "first"}, {ID: 2, Name: "Composite实际名称"}}
			oldState, state := NewAPIKeyGroupRouteState(groups), NewAPIKeyGroupRouteState(groups)
			for _, route := range []*APIKeyGroupRouteState{oldState, state} {
				if first == "" {
					route.SkipFailure(0)
				} else {
					route.RecordFailure(0, GroupFailurePhaseHandler, first, "", nil)
				}
			}
			oldState.SkipFailure(1)
			state.RecordFailureFromError(1, GroupFailurePhaseHandler, ErrGroupEndpointNotSupported)
			require.Equal(t, oldState.HTTPStatus(), state.HTTPStatus())
			oldType, oldCode := oldState.ErrorClassification()
			typ, code := state.ErrorClassification()
			require.Equal(t, oldType, typ)
			require.Equal(t, oldCode, code)
			require.Contains(t, state.SummaryForModel("public-alias"), "分组 Composite实际名称(#2) 不支持当前接口")
		})
	}
}

func TestAPIKeyGroupRouteAllDisabledHasEmptyPublicList(t *testing.T) {
	state := NewAPIKeyGroupRouteState([]*Group{{ID: 19, Name: "特价Plus"}, {ID: 21, Name: "福利"}})
	for i := range state.Statuses {
		state.RecordFailure(i, GroupFailurePhaseSelector, GroupFailureCodeDisabled, "", nil)
	}
	require.True(t, state.Complete())
	require.Equal(t, http.StatusForbidden, state.HTTPStatus())
	require.Equal(t, "模型 gpt-6.1-sol 无可用分组", state.SummaryForModel("gpt-6.1-sol"))
	require.Equal(t, "当前请求无可用分组", state.Summary())
	require.NotNil(t, state.PublicFailures())
	require.Empty(t, state.PublicFailures())
	require.Len(t, state.Diagnostics(), 2)
}

func TestAPIKeyGroupRouteSelectionReasonDistinguishesWrappedNoAccounts(t *testing.T) {
	for _, tc := range []struct{ reason, wantCode, wantMessage string }{
		{"no_available_accounts", GroupFailureCodeNoAvailableAccounts, "无可用账号"},
		{OpenAISelectionFailureReasonModelUnsupported, GroupFailureCodeRequestNotSupported, "不支持当前模型"},
		{OpenAISelectionFailureReasonEndpointIncompatible, GroupFailureCodeRequestNotSupported, "不支持当前接口"},
		{OpenAISelectionFailureReasonImageCapabilityMismatch, GroupFailureCodeRequestNotSupported, "不支持当前图片能力"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			state := NewAPIKeyGroupRouteState([]*Group{{ID: 1}})
			state.RecordFailureFromError(0, GroupFailurePhaseHandler, &OpenAIAccountSelectionError{Reason: tc.reason, Cause: ErrNoAvailableAccounts})
			require.Equal(t, tc.wantCode, state.PublicFailures()[0].Code)
			require.Equal(t, tc.wantMessage, state.PublicFailures()[0].Message)
		})
	}
}

func TestAPIKeyGroupRouteStateEmptyNameAndAllLimitStatus(t *testing.T) {
	first := &Group{ID: 5, Status: StatusActive}
	second := &Group{ID: 3, Status: StatusActive}
	state := NewAPIKeyGroupRouteState([]*Group{first, second})
	state.RecordFailure(0, GroupFailurePhaseSelector, GroupFailureCodeUsageLimitExceeded, "", ErrDailyLimitExceeded)
	state.RecordFailure(1, GroupFailurePhaseSelector, GroupFailureCodeUsageLimitExceeded, "", ErrMonthlyLimitExceeded)

	require.Equal(t, http.StatusTooManyRequests, state.HTTPStatus())
	require.Equal(t, "当前请求无可用分组: 分组 #5 订阅额度已用完, 分组 #3 订阅额度已用完", state.Summary())
}

func TestSelectAPIKeyGroupRouteSubscriptionExhaustionWithDisabledGroups(t *testing.T) {
	now := time.Now()
	limit := 10.0
	primary := &Group{ID: 5, Name: "NarraFork", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, DailyLimitUSD: &limit}
	groups := []*Group{primary,
		{ID: 21, Name: "福利分组(随时暴毙)", Status: StatusDisabled},
		{ID: 4, Name: "Plus", Status: StatusDisabled},
		{ID: 19, Name: "特价 Plus", Status: StatusDisabled},
	}
	user := &User{ID: 7, Balance: 0}
	sub := &UserSubscription{ID: 8, UserID: user.ID, GroupID: primary.ID, Group: primary, Status: SubscriptionStatusActive,
		StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour), DailyWindowStart: &now, DailyUsageUSD: limit}
	svc := NewSubscriptionService(nil, &selectorUserSubRepo{subs: map[int64]*UserSubscription{primary.ID: sub}}, nil, nil, &configForSelector)
	key := &APIKey{User: user, GroupRoute: &APIKeyGroupRoute{Groups: groups}}

	selections, state, err := SelectAPIKeyGroupCandidatesDetailed(context.Background(), key, user, svc, true)
	require.ErrorIs(t, err, ErrInsufficientBalance)
	require.Empty(t, selections)
	require.True(t, state.Complete())
	require.Equal(t, "当前请求无可用分组: 分组 NarraFork(#5) 订阅额度已用完", state.Summary())
	require.Equal(t, GroupFailureCodeInsufficientBalance, state.Failures()[0].Code)
	require.Equal(t, http.StatusForbidden, state.HTTPStatus())
	errorType, code := state.ErrorClassification()
	require.Equal(t, "subscription_error", errorType)
	require.Equal(t, GroupFailureCodeUsageLimitExceeded, code)
}

func TestAPIKeyGroupRouteStateFundingClassification(t *testing.T) {
	quotaErr := insufficientSubscriptionFunding([]subscriptionFundingFailure{{group: &Group{Name: "plan"}, cause: ErrDailyLimitExceeded}}, 0)
	for _, tc := range []struct {
		name      string
		first     error
		second    string
		wantType  string
		wantCode  string
		wantFirst string
	}{
		{"subscription and disabled", quotaErr, GroupFailureCodeDisabled, "subscription_error", GroupFailureCodeUsageLimitExceeded, "订阅额度已用完"},
		{"balance and disabled", ErrInsufficientBalance, GroupFailureCodeDisabled, "billing_error", GroupFailureCodeInsufficientBalance, "账户余额不足"},
		{"subscription and balance", quotaErr, GroupFailureCodeInsufficientBalance, "subscription_error", GroupFailureCodeUsageLimitExceeded, "订阅额度已用完"},
		{"all subscriptions exhausted", quotaErr, GroupFailureCodeUsageLimitExceeded, "subscription_error", GroupFailureCodeUsageLimitExceeded, "订阅额度已用完"},
		{"quota and unavailable accounts", quotaErr, GroupFailureCodeNoAvailableAccounts, "api_error", "api_error", "订阅额度已用完"},
		{"quota and service failure", quotaErr, GroupFailureCodeServiceUnavailable, "api_error", "api_error", "订阅额度已用完"},
		{"quota and request unsupported", quotaErr, GroupFailureCodeRequestNotSupported, "api_error", "api_error", "订阅额度已用完"},
		{"quota and permission denied", quotaErr, GroupFailureCodeNotAllowed, "api_error", "api_error", "订阅额度已用完"},
		{"quota and expired subscription", quotaErr, GroupFailureCodeSubscriptionExpired, "api_error", "api_error", "订阅额度已用完"},
		{"expired and disabled", ErrSubscriptionExpired, GroupFailureCodeDisabled, "api_error", "api_error", "订阅已过期"},
		{"untrusted funding message", ErrInsufficientBalance.WithMetadata(map[string]string{"funding_reasons": "订阅额度已用完; secret upstream details"}), GroupFailureCodeDisabled, "billing_error", GroupFailureCodeInsufficientBalance, "账户余额不足"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := NewAPIKeyGroupRouteState([]*Group{{ID: 1}, {ID: 2}})
			state.RecordFailureFromError(0, GroupFailurePhaseSelector, tc.first)
			state.RecordFailure(1, GroupFailurePhaseHandler, tc.second, "secret upstream details", nil)
			require.Equal(t, tc.wantFirst, state.Failures()[0].Message)
			require.NotContains(t, state.Summary(), "secret upstream details")
			errorType, code := state.ErrorClassification()
			require.Equal(t, tc.wantType, errorType)
			require.Equal(t, tc.wantCode, code)
			if tc.wantType != "api_error" {
				require.Equal(t, http.StatusForbidden, state.HTTPStatus())
			}
		})
	}

	state := NewAPIKeyGroupRouteState([]*Group{{ID: 1}, {ID: 2}})
	state.RecordFailure(0, GroupFailurePhaseSelector, GroupFailureCodeDisabled, "", nil)
	state.RecordFailure(1, GroupFailurePhaseSelector, GroupFailureCodeDisabled, "", nil)
	errorType, code := state.ErrorClassification()
	require.Equal(t, "api_error", errorType)
	require.Equal(t, "api_error", code)
	state.SetSelectionAt(1, &APIKeyGroupSelection{Group: &Group{ID: 2}})
	errorType, _ = state.ErrorClassification()
	require.Equal(t, "api_error", errorType)
}

var configForSelector = config.Config{}
