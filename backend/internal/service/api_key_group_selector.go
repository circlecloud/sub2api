package service

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var (
	ErrGroupRequired           = infraerrors.BadRequest("GROUP_REQUIRED", "group is required")
	ErrNoAvailableBillingGroup = infraerrors.Forbidden("NO_AVAILABLE_BILLING_GROUP", "no available billing group")
)

type APIKeyGroupSelection struct {
	Group                  *Group
	Subscription           *UserSubscription
	SubscriptionCandidates []*UserSubscription
	subscriptionService    *SubscriptionService
	qualificationSnapshot  []subscriptionFundingScope
	SortOrder              int
}

// subscriptionFundingScope freezes identity and single-level applicability only;
// mutable windows, usage and payer selection are never duplicated into it.
type subscriptionFundingScope struct {
	ID             int64
	GroupID        int64
	UsableGroupIDs []int64
}

// Refresh re-admits a failover group with its own current funding candidates.
func (s *APIKeyGroupSelection) Refresh(ctx context.Context, user *User) (*APIKeyGroupSelection, error) {
	if s == nil {
		return nil, ErrGroupRequired
	}
	if s.subscriptionService == nil {
		return s, nil
	}
	return selectCandidateGroup(ctx, user, s.Group, s.subscriptionService, s.SortOrder, false, s.qualificationSnapshot)
}

// SelectFallbackGroup reuses admission dependencies for an explicitly configured
// fallback while independently checking its target permissions and funding scope.
func (s *APIKeyGroupSelection) SelectFallbackGroup(ctx context.Context, user *User, group *Group) (*APIKeyGroupSelection, error) {
	var subscriptions *SubscriptionService
	if s != nil {
		subscriptions = s.subscriptionService
		return selectCandidateGroup(ctx, user, group, subscriptions, 0, false, s.qualificationSnapshot)
	}
	return selectCandidateGroup(ctx, user, group, subscriptions, 0, false)
}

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

func selectCandidateGroup(ctx context.Context, user *User, group *Group, subscriptionService *SubscriptionService, sortOrder int, preview bool, frozenScopes ...[]subscriptionFundingScope) (*APIKeyGroupSelection, error) {
	if group == nil || !group.IsActive() {
		return nil, ErrNoAvailableBillingGroup
	}
	if user == nil {
		return nil, ErrInsufficientBalance
	}
	if !group.IsSubscriptionType() && !user.CanBindGroup(group.ID, group.IsExclusive) {
		return nil, ErrGroupNotAllowed
	}
	selection := &APIKeyGroupSelection{Group: group, SortOrder: sortOrder, SubscriptionCandidates: make([]*UserSubscription, 0), subscriptionService: subscriptionService, qualificationSnapshot: make([]subscriptionFundingScope, 0)}
	var fundingFailures []subscriptionFundingFailure
	var allowed map[int64]subscriptionFundingScope
	if len(frozenScopes) > 0 {
		allowed = make(map[int64]subscriptionFundingScope, len(frozenScopes[0]))
		for _, scope := range frozenScopes[0] {
			allowed[scope.ID] = scope
		}
		selection.qualificationSnapshot = frozenScopes[0]
	}
	if subscriptionService != nil {
		subs, err := subscriptionService.ListBillingSubscriptions(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		now := subscriptionService.currentTime()
		for i := range subs {
			sub := &subs[i]
			if sub.UserID != user.ID || sub.Status != SubscriptionStatusActive || now.Before(sub.StartsAt) || !sub.ExpiresAt.After(now) || sub.Group == nil || !sub.Group.IsActive() || !sub.Group.IsSubscriptionType() {
				continue
			}
			if allowed != nil {
				scope, ok := allowed[sub.ID]
				if !ok || scope.GroupID != sub.GroupID {
					continue
				}
				if sub.Group.Extra.Subscription == nil {
					sub.Group.Extra.Subscription = &domain.GroupSubscriptionExtra{}
				}
				sub.Group.Extra.Subscription.UsableGroupIDs = append([]int64(nil), scope.UsableGroupIDs...)
			} else {
				var ids []int64
				if sub.Group.Extra.Subscription != nil {
					ids = append([]int64(nil), sub.Group.Extra.Subscription.UsableGroupIDs...)
				}
				selection.qualificationSnapshot = append(selection.qualificationSnapshot, subscriptionFundingScope{ID: sub.ID, GroupID: sub.GroupID, UsableGroupIDs: ids})
			}
			if !SubscriptionCoversGroup(sub, group) {
				continue
			}
			needsMaintenance, _ := subscriptionService.validateAndCheckLimitsAt(sub, sub.Group, now)
			if needsMaintenance && !preview {
				originalGroup := sub.Group
				if err := subscriptionService.EnsureWindowMaintenance(ctx, sub, now); err != nil {
					return nil, err
				}
				sub.Group = originalGroup
			}
			sub.PrepareBillingWindows(now)
			selection.SubscriptionCandidates = append(selection.SubscriptionCandidates, sub)
		}
		SortBillingSubscriptions(selection.SubscriptionCandidates)
		for _, sub := range selection.SubscriptionCandidates {
			var err error
			if subscriptionService.billingCacheService != nil && !preview {
				data, loadErr := subscriptionService.billingCacheService.GetSubscriptionStatus(ctx, user.ID, sub.GroupID)
				if loadErr != nil {
					if errors.Is(loadErr, ErrSubscriptionNotFound) {
						sub.Status = SubscriptionStatusExpired
						continue
					}
					return nil, ErrBillingServiceUnavailable.WithCause(loadErr)
				}
				sub.DailyUsageUSD, sub.WeeklyUsageUSD, sub.MonthlyUsageUSD = data.DailyUsage, data.WeeklyUsage, data.MonthlyUsage
				sub.Status, sub.ExpiresAt = data.Status, data.ExpiresAt
				if sub.Status != SubscriptionStatusActive {
					err = ErrSubscriptionInvalid
				} else {
					_, err = subscriptionService.validateAndCheckLimitsAt(sub, sub.Group, now)
				}
			} else {
				_, err = subscriptionService.validateAndCheckLimitsAt(sub, sub.Group, now)
			}
			if err == nil {
				selection.Subscription = sub
				break
			}
			if !IsSubscriptionLimitError(err) && !errors.Is(err, ErrSubscriptionExpired) && !errors.Is(err, ErrSubscriptionInvalid) {
				return nil, err
			}
			fundingFailures = append(fundingFailures, subscriptionFundingFailure{group: sub.Group, cause: err})
		}
	}
	validCandidates := make([]*UserSubscription, 0, len(selection.SubscriptionCandidates))
	for _, sub := range selection.SubscriptionCandidates {
		if sub.Status == SubscriptionStatusActive && sub.ExpiresAt.After(subscriptionService.currentTime()) {
			validCandidates = append(validCandidates, sub)
		}
	}
	selection.SubscriptionCandidates = validCandidates
	// An original subscription group keeps its own subscription authorization.
	if group.IsSubscriptionType() && len(selection.SubscriptionCandidates) == 0 {
		// Preserve the original group's renewal/status diagnostics. A historical
		// subscription never grants scope when its current configuration excludes it.
		if subscriptionService != nil {
			historical, err := subscriptionService.userSubRepo.GetByUserIDAndGroupID(ctx, user.ID, group.ID)
			if err != nil && !errors.Is(err, ErrSubscriptionNotFound) {
				return nil, err
			}
			if historical != nil && historical.UserID == user.ID && historical.GroupID == group.ID {
				if _, err := subscriptionService.validateAndCheckLimitsAt(historical, group, subscriptionService.currentTime()); err != nil && !IsSubscriptionLimitError(err) {
					return nil, withSubscriptionStatusMetadata(err, historical, group)
				}
			}
		}
		return nil, ErrSubscriptionNotFound
	}
	if selection.Subscription == nil && user.Balance <= 0 {
		return nil, insufficientSubscriptionFunding(fundingFailures, user.Balance)
	}
	return selection, nil
}

// SubscriptionCoversGroup does not grant access to the target group.
func SubscriptionCoversGroup(sub *UserSubscription, target *Group) bool {
	if sub == nil || sub.Group == nil || target == nil || !sub.Group.IsActive() || !sub.Group.IsSubscriptionType() {
		return false
	}
	var ids []int64
	if sub.Group.Extra.Subscription != nil {
		ids = sub.Group.Extra.Subscription.UsableGroupIDs
	}
	if len(ids) == 0 {
		return sub.GroupID == target.ID
	}
	for _, id := range ids {
		if id == target.ID {
			return sub.GroupID == target.ID || (target.SubscriptionType == SubscriptionTypeStandard && target.IsActive())
		}
	}
	return false
}

const subscriptionQuotaExhaustedMetadataKey = "subscription_quota_exhausted"

// Keep the actual eligibility result: admitted subscription snapshots may have
// stale usage when the billing cache or in-flight reservations reject funding.
type subscriptionFundingFailure struct {
	group *Group
	cause error
}

func insufficientSubscriptionFunding(failures []subscriptionFundingFailure, balance float64) error {
	reasons := make([]string, 0, len(failures)+1)
	englishReasons := make([]string, 0, len(failures)+1)
	quotaExhausted := false
	for _, failure := range failures {
		if failure.group == nil {
			continue
		}
		var dimension, englishDimension string
		switch {
		case errors.Is(failure.cause, ErrDailyLimitExceeded):
			dimension, englishDimension = "日额度已达上限", "daily quota reached"
		case errors.Is(failure.cause, ErrWeeklyLimitExceeded):
			dimension, englishDimension = "周额度已达上限", "weekly quota reached"
		case errors.Is(failure.cause, ErrMonthlyLimitExceeded):
			dimension, englishDimension = "月额度已达上限", "monthly quota reached"
		default:
			continue
		}
		quotaExhausted = true
		reasons = append(reasons, "订阅 "+failure.group.Name+"："+dimension)
		englishReasons = append(englishReasons, "Subscription "+failure.group.Name+": "+englishDimension)
	}
	balanceReason, englishBalanceReason := "账户余额不足", "Account balance insufficient"
	if balance < 0 {
		debt := strconv.FormatFloat(-balance, 'f', -1, 64)
		balanceReason += "（欠费 " + debt + " USD）"
		englishBalanceReason += " (debt " + debt + " USD)"
	}
	reasons = append(reasons, balanceReason)
	englishReasons = append(englishReasons, englishBalanceReason)
	metadata := map[string]string{"funding_reasons": strings.Join(reasons, "; "), "funding_reasons_en": strings.Join(englishReasons, "; "), "balance": strconv.FormatFloat(balance, 'f', -1, 64), "funding_message": "余额不足，请充值或等待订阅额度重置"}
	if quotaExhausted {
		metadata[subscriptionQuotaExhaustedMetadataKey] = "true"
	}
	return ErrInsufficientBalance.WithMetadata(metadata)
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
