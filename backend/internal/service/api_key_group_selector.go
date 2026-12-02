package service

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var (
	ErrGroupRequired           = infraerrors.BadRequest("GROUP_REQUIRED", "group is required")
	ErrNoAvailableBillingGroup = infraerrors.Forbidden("NO_AVAILABLE_BILLING_GROUP", "no available billing group")
)


// SelectAPIKeyGroup chooses the first billing-eligible group for an API key.
//
// Multi-group routes are evaluated in their configured order. If the API key has
// no route, the legacy single apiKey.Group path is used.
//
// preview=true performs the same in-memory availability checks used by the
// middleware, but does not schedule subscription window maintenance.
func SelectAPIKeyGroup(ctx context.Context, apiKey *APIKey, user *User, subscriptionService *SubscriptionService, preview bool) (*APIKeyGroupSelection, error) {
	candidates, err := SelectAPIKeyGroupCandidates(ctx, apiKey, user, subscriptionService, preview)
	if err != nil {
		return nil, err
	}
	return candidates[0], nil
}

func SelectAPIKeyGroupCandidates(ctx context.Context, apiKey *APIKey, user *User, subscriptionService *SubscriptionService, preview bool) ([]*APIKeyGroupSelection, error) {
	candidates, _, err := SelectAPIKeyGroupCandidatesDetailed(ctx, apiKey, user, subscriptionService, preview)
	return candidates, err
}

func SelectAPIKeyGroupCandidatesDetailed(ctx context.Context, apiKey *APIKey, user *User, subscriptionService *SubscriptionService, preview bool) ([]*APIKeyGroupSelection, *APIKeyGroupRouteState, error) {
	if apiKey == nil {
		return nil, nil, ErrGroupRequired
	}
	if user == nil {
		user = apiKey.User
	}

	groups, legacySingleGroup := apiKeyGroupsInBillingOrder(apiKey)
	if len(groups) == 0 {
		return nil, nil, ErrGroupRequired
	}

	var state *APIKeyGroupRouteState
	if !legacySingleGroup {
		state = NewAPIKeyGroupRouteState(groups)
	}
	var lastErr error
	selections := make([]*APIKeyGroupSelection, 0, len(groups))
	for sortOrder, group := range groups {
		if group == nil {
			continue
		}
		if !legacySingleGroup {
			if !group.IsActive() {
				state.RecordFailure(sortOrder, GroupFailurePhaseSelector, GroupFailureCodeDisabled, "", nil)
				continue
			}
			if !group.IsSubscriptionType() && (user == nil || !user.CanBindGroup(group.ID, group.IsExclusive)) {
				state.RecordFailure(sortOrder, GroupFailurePhaseSelector, GroupFailureCodeNotAllowed, "", nil)
				continue
			}
		}

		selection, err := selectCandidateGroup(ctx, user, group, subscriptionService, sortOrder, preview)
		if err == nil {
			selections = append(selections, selection)
			if state != nil {
				state.SetSelectionAt(sortOrder, selection)
			}
			if legacySingleGroup {
				return selections, nil, nil
			}
			continue
		}
		if legacySingleGroup {
			return nil, nil, err
		}
		state.RecordFailureFromError(sortOrder, GroupFailurePhaseSelector, err)
		if !IsAPIKeyGroupRequestCompatibilityError(err) {
			lastErr = err
		}
	}

	if len(selections) > 0 {
		return selections, state, nil
	}
	if lastErr != nil {
		return nil, state, lastErr
	}
	return nil, state, ErrNoAvailableBillingGroup
}

func SelectAPIKeyAvailableGroup(ctx context.Context, apiKey *APIKey, user *User) (*APIKeyGroupSelection, error) {
	candidates, err := SelectAPIKeyAvailableGroupCandidates(ctx, apiKey, user)
	if err != nil {
		return nil, err
	}
	return candidates[0], nil
}

func SelectAPIKeyAvailableGroupCandidates(ctx context.Context, apiKey *APIKey, user *User) ([]*APIKeyGroupSelection, error) {
	candidates, _, err := SelectAPIKeyAvailableGroupCandidatesDetailed(ctx, apiKey, user)
	return candidates, err
}

func SelectAPIKeyAvailableGroupCandidatesDetailed(_ context.Context, apiKey *APIKey, user *User) ([]*APIKeyGroupSelection, *APIKeyGroupRouteState, error) {
	if apiKey == nil {
		return nil, nil, ErrGroupRequired
	}
	if user == nil {
		user = apiKey.User
	}
	groups, legacySingleGroup := apiKeyGroupsInBillingOrder(apiKey)
	if len(groups) == 0 {
		return nil, nil, ErrGroupRequired
	}
	var state *APIKeyGroupRouteState
	if !legacySingleGroup {
		state = NewAPIKeyGroupRouteState(groups)
	}
	selections := make([]*APIKeyGroupSelection, 0, len(groups))
	for sortOrder, group := range groups {
		if group == nil {
			continue
		}
		if !group.IsActive() {
			if state != nil {
				state.RecordFailure(sortOrder, GroupFailurePhaseSelector, GroupFailureCodeDisabled, "", nil)
			}
			continue
		}
		if !group.IsSubscriptionType() && (user == nil || !user.CanBindGroup(group.ID, group.IsExclusive)) {
			if state != nil {
				state.RecordFailure(sortOrder, GroupFailurePhaseSelector, GroupFailureCodeNotAllowed, "", nil)
			}
			continue
		}
		selection := &APIKeyGroupSelection{Group: group, SortOrder: sortOrder}
		selections = append(selections, selection)
		if state != nil {
			state.SetSelectionAt(sortOrder, selection)
		}
	}
	if len(selections) == 0 {
		return nil, state, ErrNoAvailableBillingGroup
	}
	return selections, state, nil
}

func isSelectableAPIKeyRouteGroup(user *User, group *Group) bool {
	if group == nil {
		return false
	}
	if !group.IsActive() {
		return false
	}
	if group.IsSubscriptionType() {
		return true
	}
	if user == nil {
		return false
	}
	return user.CanBindGroup(group.ID, group.IsExclusive)
}

func apiKeyGroupsInBillingOrder(apiKey *APIKey) ([]*Group, bool) {
	if apiKey == nil {
		return nil, false
	}
	if apiKey.GroupRoute != nil && len(apiKey.GroupRoute.Groups) > 0 {
		return apiKey.GroupRoute.Groups, false
	}
	if apiKey.Group != nil {
		return []*Group{apiKey.Group}, true
	}
	return nil, false
}



func IsSubscriptionLimitError(err error) bool {
	return errors.Is(err, ErrDailyLimitExceeded) ||
		errors.Is(err, ErrWeeklyLimitExceeded) ||
		errors.Is(err, ErrMonthlyLimitExceeded)
}

func withSubscriptionGroupMetadata(err error, group *Group) error {
	if group == nil {
		return err
	}
	var appErr *infraerrors.ApplicationError
	if !errors.As(err, &appErr) {
		return err
	}
	metadata := make(map[string]string, len(appErr.Metadata)+3)
	for k, v := range appErr.Metadata {
		metadata[k] = v
	}
	metadata["group_id"] = strconv.FormatInt(group.ID, 10)
	if name := strings.TrimSpace(group.Name); name != "" {
		metadata["group_name"] = name
	}
	return appErr.WithMetadata(metadata)
}

func withSubscriptionStatusMetadata(err error, sub *UserSubscription, group *Group) error {
	var appErr *infraerrors.ApplicationError
	if !errors.As(err, &appErr) {
		return err
	}
	metadata := make(map[string]string, len(appErr.Metadata)+6)
	for k, v := range appErr.Metadata {
		metadata[k] = v
	}
	if group != nil {
		metadata["group_id"] = strconv.FormatInt(group.ID, 10)
		if name := strings.TrimSpace(group.Name); name != "" {
			metadata["group_name"] = name
			metadata["subscription_name"] = name
		}
	}
	if sub != nil {
		metadata["subscription_id"] = strconv.FormatInt(sub.ID, 10)
		if metadata["group_id"] == "" && sub.GroupID > 0 {
			metadata["group_id"] = strconv.FormatInt(sub.GroupID, 10)
		}
		if metadata["subscription_name"] == "" && sub.Group != nil {
			if name := strings.TrimSpace(sub.Group.Name); name != "" {
				metadata["subscription_name"] = name
				metadata["group_name"] = name
			}
		}
		if !sub.ExpiresAt.IsZero() {
			metadata["expired_at"] = sub.ExpiresAt.UTC().Format(time.RFC3339)
		}
	}
	return appErr.WithMetadata(metadata)
}
