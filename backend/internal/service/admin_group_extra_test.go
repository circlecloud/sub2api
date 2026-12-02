package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/stretchr/testify/require"
)

type adminExtraAuthInvalidator struct{ groupIDs []int64 }

func (*adminExtraAuthInvalidator) InvalidateAuthCacheByKey(context.Context, string)   {}
func (*adminExtraAuthInvalidator) InvalidateAuthCacheByUserID(context.Context, int64) {}
func (i *adminExtraAuthInvalidator) InvalidateAuthCacheByGroupID(_ context.Context, groupID int64) {
	i.groupIDs = append(i.groupIDs, groupID)
}


func (r *adminExtraGroupRepo) Create(_ context.Context, group *Group) error {
	r.created = group
	group.ID = 1
	return nil
}
func (*adminScopeInvalidator) RecalculateUserConcurrency(context.Context, int64, ...SubscriptionConcurrencyAdjustmentOption) error {
	return nil
}

func TestAdminGroupExtraCreatePrefersNestedConcurrency(t *testing.T) {
	repo := &adminExtraGroupRepo{}
	svc := &adminServiceImpl{groupRepo: repo}
	concurrency := 7

	group, err := svc.CreateGroup(context.Background(), &CreateGroupInput{
		Name: "calendar", Platform: PlatformAnthropic, RateMultiplier: 1,
		SubscriptionConcurrency: 2,
		Extra: &domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{
			ResetType: domain.SubscriptionResetTypeCalendar, Concurrency: &concurrency,
		}},
	})

	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionResetTypeCalendar, group.SubscriptionResetType())
	require.Equal(t, 7, group.SubscriptionConcurrencyValue())
	require.Equal(t, 7, repo.created.SubscriptionConcurrency)
}

func TestAdminGroupExtraPatchPreservesUnknownAndLegacyAlias(t *testing.T) {
	var extra domain.GroupExtra
	require.NoError(t, json.Unmarshal([]byte(`{"future":true,"subscription":{"future_key":"keep","reset_type":"request","concurrency":4}}`), &extra))
	repo := &adminExtraGroupRepo{group: &Group{
		ID: 1, Name: "existing", Platform: PlatformAnthropic, Status: StatusActive,
		RateMultiplier: 1, Extra: extra, SubscriptionConcurrency: 4,
	}}
	invalidator := &adminExtraAuthInvalidator{}
	svc := &adminServiceImpl{groupRepo: repo, authCacheInvalidator: invalidator}
	legacyConcurrency := 9

	group, err := svc.UpdateGroup(context.Background(), 1, &UpdateGroupInput{
		Extra:                   &domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{ResetType: domain.SubscriptionResetTypeCalendar}},
		SubscriptionConcurrency: &legacyConcurrency,
	})

	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionResetTypeCalendar, group.SubscriptionResetType())
	require.Equal(t, 9, group.SubscriptionConcurrencyValue(), "legacy alias applies when nested concurrency is omitted")
	raw, err := json.Marshal(group.Extra)
	require.NoError(t, err)
	require.JSONEq(t, `{"future":true,"subscription":{"future_key":"keep","reset_type":"calendar","concurrency":9}}`, string(raw))
	require.Equal(t, []int64{1}, invalidator.groupIDs, "extra 写入 auth snapshot，更新后必须失效分组缓存")
}

func TestAdminGroupExtraAcceptsUnknownPatchFieldsWithoutOverwritingStoredUnknowns(t *testing.T) {
	var existing domain.GroupExtra
	require.NoError(t, json.Unmarshal([]byte(`{"server_future":{"version":2},"subscription":{"server_key":"keep","reset_type":"request","concurrency":4}}`), &existing))
	var patch domain.GroupExtra
	require.NoError(t, json.Unmarshal([]byte(`{"stale_client_copy":true,"subscription":{"future_client_key":1,"reset_type":"calendar"}}`), &patch))
	repo := &adminExtraGroupRepo{group: &Group{
		ID: 1, Name: "existing", Platform: PlatformAnthropic, Status: StatusActive, RateMultiplier: 1,
		Extra: existing, SubscriptionConcurrency: 4,
	}}
	svc := &adminServiceImpl{groupRepo: repo}

	updated, err := svc.UpdateGroup(context.Background(), 1, &UpdateGroupInput{Extra: &patch})
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionResetTypeCalendar, updated.SubscriptionResetType())
	raw, err := json.Marshal(updated.Extra)
	require.NoError(t, err)
	require.JSONEq(t, `{"server_future":{"version":2},"subscription":{"server_key":"keep","reset_type":"calendar","concurrency":4}}`, string(raw))
}
