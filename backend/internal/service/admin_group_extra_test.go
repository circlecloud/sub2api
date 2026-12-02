package service

import (
	"context"
	"encoding/json"
	"errors"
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

type adminExtraGroupRepo struct {
	groupRepoNoop
	group            *Group
	groups           map[int64]*Group
	created          *Group
	updated          *Group
	updates          []Group
	targets          []*Group
	targetReads      int
	writtenUsableIDs []int64
	beforeUpdate     func(*Group)
	updateErr        error
}

func (r *adminExtraGroupRepo) Create(_ context.Context, group *Group) error {
	r.created = group
	group.ID = 1
	return nil
}
func (r *adminExtraGroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	if r.groups != nil {
		if group := r.groups[id]; group != nil {
			return group, nil
		}
		return nil, ErrGroupNotFound
	}
	return r.group, nil
}
func (r *adminExtraGroupRepo) Update(_ context.Context, group *Group) error {
	if r.beforeUpdate != nil {
		r.beforeUpdate(group)
	}
	r.updated = group
	snapshot := *group
	snapshot.Extra = group.Extra.Clone()
	r.updates = append(r.updates, snapshot)
	r.writtenUsableIDs = nil
	if group.Extra.Subscription != nil && group.Extra.Subscription.UsableGroupIDs != nil {
		r.writtenUsableIDs = append([]int64{}, group.Extra.Subscription.UsableGroupIDs...)
	}
	return r.updateErr
}
func (r *adminExtraGroupRepo) GetByIDs(_ context.Context, ids []int64) ([]*Group, error) {
	r.targetReads++
	out := []*Group{}
	for _, id := range ids {
		for _, g := range r.targets {
			if g.ID == id {
				out = append(out, g)
			}
		}
	}
	return out, nil
}

type adminScopeInvalidator struct{ groups []int64 }

func (*adminScopeInvalidator) RecalculateUserConcurrency(context.Context, int64, ...SubscriptionConcurrencyAdjustmentOption) error {
	return nil
}
func (i *adminScopeInvalidator) InvalidateGroupSubscriptions(_ context.Context, id int64) {
	i.groups = append(i.groups, id)
}

func TestAdminGroupUsableGroupsPatchValidationAndInvalidation(t *testing.T) {
	repo := &adminExtraGroupRepo{group: &Group{ID: 1, Name: "original", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1, SubscriptionType: SubscriptionTypeSubscription,
		Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{99}}}},
		targets: []*Group{{ID: 2, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard}, {ID: 3, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription}},
	}
	invalidator := &adminScopeInvalidator{}
	svc := &adminServiceImpl{groupRepo: repo, subscriptionConcurrencyRecalculator: invalidator}
	updated, err := svc.UpdateGroup(context.Background(), 1, &UpdateGroupInput{})
	require.NoError(t, err, "unrelated edits preserve unavailable historical IDs")
	require.Equal(t, []int64{99}, updated.Extra.Subscription.UsableGroupIDs)
	require.Nil(t, repo.writtenUsableIDs, "omitted scope must not overwrite a concurrent plan save")
	for _, ids := range [][]int64{{3}, {99}} {
		_, err = svc.UpdateGroup(context.Background(), 1, &UpdateGroupInput{Extra: &domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: ids}}})
		require.Error(t, err)
	}
	updated, err = svc.UpdateGroup(context.Background(), 1, &UpdateGroupInput{Extra: &domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{2, 2}}}})
	require.NoError(t, err)
	require.Equal(t, []int64{2}, updated.Extra.Subscription.UsableGroupIDs)
	require.Equal(t, []int64{2}, repo.writtenUsableIDs)
	updated, err = svc.UpdateGroup(context.Background(), 1, &UpdateGroupInput{Extra: &domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{}}}})
	require.NoError(t, err)
	require.NotNil(t, updated.Extra.Subscription.UsableGroupIDs)
	require.Empty(t, updated.Extra.Subscription.UsableGroupIDs)
	require.NotNil(t, repo.writtenUsableIDs)
	require.Equal(t, []int64{1, 1, 1}, invalidator.groups)
}

func TestAdminGroupExtraImageTokenBillingCreateAndPatch(t *testing.T) {
	enabled := true
	repo := &adminExtraGroupRepo{}
	invalidator := &adminExtraAuthInvalidator{}
	svc := &adminServiceImpl{groupRepo: repo, authCacheInvalidator: invalidator}
	created, err := svc.CreateGroup(context.Background(), &CreateGroupInput{
		Name: "images", Platform: PlatformOpenAI, RateMultiplier: 1,
		Extra: &domain.GroupExtra{ImageTokenBillingEnabled: &enabled},
	})
	require.NoError(t, err)
	require.True(t, created.IsImageTokenBillingEnabled())
	require.NotSame(t, &enabled, created.Extra.ImageTokenBillingEnabled)
	repo.group = created
	updated, err := svc.UpdateGroup(context.Background(), created.ID, &UpdateGroupInput{Extra: &domain.GroupExtra{}})
	require.NoError(t, err)
	require.True(t, updated.IsImageTokenBillingEnabled())
	disabled := false
	updated, err = svc.UpdateGroup(context.Background(), created.ID, &UpdateGroupInput{Extra: &domain.GroupExtra{ImageTokenBillingEnabled: &disabled}})
	require.NoError(t, err)
	require.False(t, updated.IsImageTokenBillingEnabled())
	require.Contains(t, invalidator.groupIDs, created.ID)
	var absent *Group
	require.False(t, absent.IsImageTokenBillingEnabled())
	require.False(t, (&Group{}).IsImageTokenBillingEnabled())
}

func TestCloneGroupForDuplicatePreservesImageTokenBilling(t *testing.T) {
	enabled := true
	source := &Group{Extra: domain.GroupExtra{ImageTokenBillingEnabled: &enabled}}
	cloned := cloneGroupForDuplicate(source, "images-copy")
	require.True(t, cloned.IsImageTokenBillingEnabled())
	require.NotSame(t, source.Extra.ImageTokenBillingEnabled, cloned.Extra.ImageTokenBillingEnabled)
	*cloned.Extra.ImageTokenBillingEnabled = false
	require.True(t, source.IsImageTokenBillingEnabled())
}

func TestAPIKeyAuthSnapshotUsableGroupsRoundTripAndIsolation(t *testing.T) {
	g := &Group{ID: 1, Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{2, 3}}}}
	snapshot := groupSnapshotFromGroup(g)
	g.Extra.Subscription.UsableGroupIDs[0] = 99
	require.Equal(t, []int64{2, 3}, snapshot.SubscriptionUsableGroupIDs)
	raw, err := json.Marshal(snapshot)
	require.NoError(t, err)
	var restored APIKeyAuthGroupSnapshot
	require.NoError(t, json.Unmarshal(raw, &restored))
	result := groupFromAuthSnapshot(&restored)
	require.Equal(t, []int64{2, 3}, result.Extra.Subscription.UsableGroupIDs)
	result.Extra.Subscription.UsableGroupIDs[0] = 88
	require.Equal(t, []int64{2, 3}, restored.SubscriptionUsableGroupIDs)
	svc := &APIKeyService{}
	_, ok, err := svc.applyAuthCacheEntry("old-scope", &APIKeyAuthCacheEntry{Snapshot: &APIKeyAuthSnapshot{Version: 29}})
	require.NoError(t, err)
	require.False(t, ok)
}

func TestAPIKeyAuthSnapshotImageTokenBillingRoundTrip(t *testing.T) {
	svc := &APIKeyService{}
	for _, enabled := range []bool{true, false} {
		apiKey := profitAuthTestAPIKey()
		apiKey.Group.Extra.ImageTokenBillingEnabled = &enabled
		apiKey.GroupRoute = &APIKeyGroupRoute{GroupIDs: []int64{apiKey.Group.ID}, Groups: []*Group{apiKey.Group}}
		snapshot := svc.snapshotFromAPIKey(context.Background(), apiKey)
		raw, err := json.Marshal(snapshot)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"image_token_billing_enabled":`)
		var restored APIKeyAuthSnapshot
		require.NoError(t, json.Unmarshal(raw, &restored))
		result := svc.snapshotToAPIKey(apiKey.Key, &restored)
		require.Equal(t, enabled, result.Group.IsImageTokenBillingEnabled())
		require.Len(t, result.GroupRoute.Groups, 1)
		require.Equal(t, enabled, result.GroupRoute.Groups[0].IsImageTokenBillingEnabled())
	}
	_, ok, err := svc.applyAuthCacheEntry("old-image-config", &APIKeyAuthCacheEntry{Snapshot: &APIKeyAuthSnapshot{Version: 28}})
	require.NoError(t, err)
	require.False(t, ok)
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

func TestAdminGroupUsableGroupsValidateSourceAndPlatform(t *testing.T) {
	cases := []struct {
		name             string
		platform         string
		subscriptionType string
		ids              []int64
		wantErr          bool
	}{
		{"self only", PlatformOpenAI, SubscriptionTypeSubscription, []int64{1}, false},
		{"self and standard", PlatformOpenAI, SubscriptionTypeSubscription, []int64{1, 2}, false},
		{"self and other subscription", PlatformOpenAI, SubscriptionTypeSubscription, []int64{1, 4}, true},
		{"same platform", PlatformOpenAI, SubscriptionTypeSubscription, []int64{2}, false},
		{"different platform", PlatformOpenAI, SubscriptionTypeSubscription, []int64{3}, true},
		{"composite platforms", PlatformComposite, SubscriptionTypeSubscription, []int64{2, 3}, false},
		{"subscription target", PlatformComposite, SubscriptionTypeSubscription, []int64{4}, true},
		{"standard source", PlatformOpenAI, SubscriptionTypeStandard, []int64{2}, true},
		{"standard source clearing", PlatformOpenAI, SubscriptionTypeStandard, []int64{}, true},
	}
	for _, tc := range cases {
		for _, operation := range []string{"create", "update"} {
			t.Run(tc.name+"/"+operation, func(t *testing.T) {
				repo := &adminExtraGroupRepo{
					group: &Group{ID: 1, Name: "source", Platform: tc.platform, SubscriptionType: tc.subscriptionType, Status: StatusActive, RateMultiplier: 1},
					targets: []*Group{
						{ID: 1, Platform: tc.platform, SubscriptionType: SubscriptionTypeSubscription},
						{ID: 2, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard},
						{ID: 3, Platform: PlatformAnthropic, SubscriptionType: SubscriptionTypeStandard},
						{ID: 4, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription},
					},
				}
				svc := &adminServiceImpl{groupRepo: repo}
				extra := &domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: tc.ids}}
				var err error
				if operation == "create" {
					_, err = svc.CreateGroup(context.Background(), &CreateGroupInput{Name: "source", Platform: tc.platform, SubscriptionType: tc.subscriptionType, RateMultiplier: 1, Extra: extra})
				} else {
					_, err = svc.UpdateGroup(context.Background(), 1, &UpdateGroupInput{Extra: extra})
				}
				wantErr := tc.wantErr
				if operation == "create" {
					for _, id := range tc.ids {
						if id == 1 {
							wantErr = true
						}
					}
				}
				if wantErr {
					require.Error(t, err)
					require.Nil(t, repo.created)
					require.Empty(t, repo.updates)
				} else {
					require.NoError(t, err)
				}
			})
		}
	}
}

func TestAdminGroupPlatformChangeValidatesRetainedUsableGroups(t *testing.T) {
	cases := []struct {
		name       string
		from       string
		to         string
		ids        []int64
		clear      bool
		toStandard bool
		wantErr    bool
	}{
		{"narrow incompatible scope", PlatformComposite, PlatformOpenAI, []int64{2, 3}, false, false, true},
		{"narrow compatible scope", PlatformComposite, PlatformOpenAI, []int64{2}, false, false, false},
		{"change ordinary platform", PlatformOpenAI, PlatformAnthropic, []int64{2}, false, false, true},
		{"retain self across ordinary platform change", PlatformOpenAI, PlatformAnthropic, []int64{1}, false, false, false},
		{"retain self while narrowing", PlatformComposite, PlatformOpenAI, []int64{1, 2}, false, false, false},
		{"expand to composite", PlatformOpenAI, PlatformComposite, []int64{2, 3}, false, false, false},
		{"changed platform unavailable target", PlatformComposite, PlatformOpenAI, []int64{99}, false, false, true},
		{"unchanged platform unavailable target", PlatformOpenAI, PlatformOpenAI, []int64{99}, false, false, false},
		{"clear while narrowing", PlatformComposite, PlatformOpenAI, []int64{2, 3}, true, false, false},
		{"standard conversion retains scope", PlatformComposite, PlatformOpenAI, []int64{99}, false, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &adminExtraGroupRepo{
				group: &Group{ID: 1, Name: "source", Platform: tc.from, SubscriptionType: SubscriptionTypeSubscription, Status: StatusActive, RateMultiplier: 1,
					Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: tc.ids}}},
				targets: []*Group{
					{ID: 1, Platform: tc.from, SubscriptionType: SubscriptionTypeSubscription},
					{ID: 2, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard},
					{ID: 3, Platform: PlatformAnthropic, SubscriptionType: SubscriptionTypeStandard},
				},
			}
			input := &UpdateGroupInput{Platform: tc.to}
			if tc.clear {
				input.Extra = &domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{}}}
			}
			if tc.toStandard {
				input.SubscriptionType = SubscriptionTypeStandard
			}
			svc := &adminServiceImpl{groupRepo: repo}
			updated, err := svc.UpdateGroup(context.Background(), 1, input)
			if tc.wantErr {
				require.Error(t, err)
				require.Empty(t, repo.updates)
				return
			}
			require.NoError(t, err)
			if tc.clear {
				require.NotNil(t, repo.writtenUsableIDs)
				require.Empty(t, repo.writtenUsableIDs)
			} else {
				require.Nil(t, repo.writtenUsableIDs)
				require.Equal(t, tc.ids, updated.Extra.Subscription.UsableGroupIDs)
			}
			if tc.from == tc.to || tc.toStandard {
				require.Zero(t, repo.targetReads)
			}
		})
	}
}

func TestAdminBulkUsableGroupsRequireExplicitArray(t *testing.T) {
	for _, payload := range []string{`{}`, `{"usable_group_ids":null}`, `{"usable_group_ids":[0]}`, `{"usable_group_ids":[-1]}`} {
		t.Run(payload, func(t *testing.T) {
			var patch BulkUpdateGroupPatch
			require.NoError(t, json.Unmarshal([]byte(payload), &patch))
			repo := &adminExtraGroupRepo{}
			svc := &adminServiceImpl{groupRepo: repo}
			_, err := svc.BulkUpdateGroups(context.Background(), &BulkUpdateGroupsInput{GroupIDs: []int64{1}, FieldMask: []string{"usable_group_ids"}, Patch: patch})
			require.Error(t, err)
			require.Empty(t, repo.updates)
			require.Zero(t, repo.targetReads)
		})
	}
	for _, payload := range []string{`{"usable_group_ids":"1"}`, `{"usable_group_ids":[1.5]}`} {
		var patch BulkUpdateGroupPatch
		require.Error(t, json.Unmarshal([]byte(payload), &patch))
	}
}

func TestAdminBulkUsableGroupsReplaceAndClearPreserveExtra(t *testing.T) {
	for _, tc := range []struct {
		name string
		ids  []int64
	}{{"replace", []int64{2, 2}}, {"clear", []int64{}}} {
		t.Run(tc.name, func(t *testing.T) {
			ids := tc.ids
			var extra domain.GroupExtra
			require.NoError(t, json.Unmarshal([]byte(`{"future":{"keep":true},"image_token_billing_enabled":true,"subscription":{"future_key":"keep","reset_type":"calendar","concurrency":4,"actual_cost_multiplier":1.5,"usable_group_ids":[99]}}`), &extra))
			repo := &adminExtraGroupRepo{groups: map[int64]*Group{
				1: {ID: 1, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription, Extra: extra},
				3: {ID: 3, Platform: PlatformComposite, SubscriptionType: SubscriptionTypeSubscription, Extra: extra},
			}, targets: []*Group{{ID: 2, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard}}}
			subscriptions := &adminScopeInvalidator{}
			auth := &adminExtraAuthInvalidator{}
			svc := &adminServiceImpl{groupRepo: repo, subscriptionConcurrencyRecalculator: subscriptions, authCacheInvalidator: auth}
			result, err := svc.BulkUpdateGroups(context.Background(), &BulkUpdateGroupsInput{
				GroupIDs: []int64{1, 3}, FieldMask: []string{"usable_group_ids"}, Patch: BulkUpdateGroupPatch{UsableGroupIDs: ids},
			})
			require.NoError(t, err)
			require.Equal(t, 2, result.Success)
			require.Zero(t, result.Failed)
			require.Equal(t, []int64{1, 3}, subscriptions.groups)
			require.Equal(t, []int64{1, 3}, auth.groupIDs)
			require.Len(t, repo.updates, 2)
			expectedIDs, err := domain.NormalizeUsableGroupIDs(ids)
			require.NoError(t, err)
			for _, updated := range repo.updates {
				require.NotNil(t, updated.Extra.Subscription.UsableGroupIDs)
				require.Equal(t, expectedIDs, updated.Extra.Subscription.UsableGroupIDs)
				expected := extra.Clone()
				expected.Subscription.UsableGroupIDs = expectedIDs
				want, err := json.Marshal(expected)
				require.NoError(t, err)
				got, err := json.Marshal(updated.Extra)
				require.NoError(t, err)
				require.JSONEq(t, string(want), string(got))
			}
			require.Equal(t, []int64{99}, extra.Subscription.UsableGroupIDs)
			require.NotSame(t, repo.groups[1].Extra.Subscription, repo.updated.Extra.Subscription)
			if len(expectedIDs) > 0 {
				repo.updated.Extra.Subscription.UsableGroupIDs[0] = 100
				require.Equal(t, expectedIDs, repo.updates[0].Extra.Subscription.UsableGroupIDs)
				require.Equal(t, int64(2), ids[0])
			}
		})
	}
}

func TestAdminBulkUsableGroupsReportPerSourceValidation(t *testing.T) {
	cases := []struct {
		name       string
		ids        []int64
		successIDs []int64
		failedIDs  []int64
	}{
		{"self composite source", []int64{1}, []int64{1}, []int64{2, 3, 4, 404}},
		{"self ordinary source", []int64{2}, []int64{2}, []int64{1, 3, 4, 404}},
		{"self and standard", []int64{1, 10}, []int64{1}, []int64{2, 3, 4, 404}},
		{"two subscription sources", []int64{1, 2}, []int64{}, []int64{1, 2, 3, 4, 404}},
		{"platform intersection", []int64{10}, []int64{1, 2}, []int64{3, 4, 404}},
		{"clear heterogeneous platforms", []int64{}, []int64{1, 2, 3}, []int64{4, 404}},
		{"subscription target", []int64{11}, []int64{}, []int64{1, 2, 3, 4, 404}},
		{"missing target", []int64{99}, []int64{}, []int64{1, 2, 3, 4, 404}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &adminExtraGroupRepo{groups: map[int64]*Group{
				1: {ID: 1, Platform: PlatformComposite, SubscriptionType: SubscriptionTypeSubscription},
				2: {ID: 2, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription},
				3: {ID: 3, Platform: PlatformAnthropic, SubscriptionType: SubscriptionTypeSubscription},
				4: {ID: 4, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard},
			}, targets: []*Group{
				{ID: 1, Platform: PlatformComposite, SubscriptionType: SubscriptionTypeSubscription},
				{ID: 2, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription},
				{ID: 3, Platform: PlatformAnthropic, SubscriptionType: SubscriptionTypeSubscription},
				{ID: 10, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard},
				{ID: 11, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription},
			}}
			subscriptions := &adminScopeInvalidator{}
			auth := &adminExtraAuthInvalidator{}
			svc := &adminServiceImpl{groupRepo: repo, subscriptionConcurrencyRecalculator: subscriptions, authCacheInvalidator: auth}
			result, err := svc.BulkUpdateGroups(context.Background(), &BulkUpdateGroupsInput{
				GroupIDs: []int64{1, 2, 3, 4, 404}, FieldMask: []string{"usable_group_ids"}, Patch: BulkUpdateGroupPatch{UsableGroupIDs: tc.ids},
			})
			require.NoError(t, err)
			require.Equal(t, len(tc.successIDs), result.Success)
			require.Equal(t, len(tc.failedIDs), result.Failed)
			require.Equal(t, tc.successIDs, result.SuccessIDs)
			require.Equal(t, tc.failedIDs, result.FailedIDs)
			require.Len(t, subscriptions.groups, len(tc.successIDs))
			require.Len(t, auth.groupIDs, len(tc.successIDs))
			for i, id := range tc.successIDs {
				require.Equal(t, id, subscriptions.groups[i])
				require.Equal(t, id, auth.groupIDs[i])
			}
			for _, entry := range result.Results {
				if !entry.Success {
					require.NotEmpty(t, entry.Error)
				}
			}
		})
	}
}

func TestAdminBulkUnmaskedScopePreservesConcurrentPlanSave(t *testing.T) {
	concurrency := 4
	source := &Group{ID: 1, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription,
		Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{Concurrency: &concurrency, UsableGroupIDs: []int64{99}}}}
	repo := &adminExtraGroupRepo{group: source}
	repo.beforeUpdate = func(updated *Group) {
		require.Nil(t, updated.Extra.Subscription.UsableGroupIDs)
		require.NotSame(t, source.Extra.Subscription, updated.Extra.Subscription)
		source.Extra.Subscription.UsableGroupIDs = []int64{2}
	}
	subscriptions := &adminScopeInvalidator{}
	svc := &adminServiceImpl{groupRepo: repo, subscriptionConcurrencyRecalculator: subscriptions}
	nextConcurrency := 9
	result, err := svc.BulkUpdateGroups(context.Background(), &BulkUpdateGroupsInput{
		GroupIDs: []int64{1}, FieldMask: []string{"status", "subscription_concurrency"},
		Patch: BulkUpdateGroupPatch{Status: "inactive", SubscriptionConcurrency: &nextConcurrency, UsableGroupIDs: []int64{-1}},
	})
	require.NoError(t, err)
	require.Equal(t, 1, result.Success)
	require.Zero(t, repo.targetReads, "unmasked scope must not be validated")
	require.Nil(t, repo.writtenUsableIDs, "unmasked scope must not overwrite the latest plan scope")
	require.Equal(t, []int64{2}, source.Extra.Subscription.UsableGroupIDs)
	require.Equal(t, 4, source.SubscriptionConcurrencyValue(), "batch mutation must not change the read snapshot")
	require.Equal(t, 9, repo.updated.SubscriptionConcurrencyValue())
	require.Equal(t, []int64{1}, subscriptions.groups)
}

func TestAdminBulkUsableGroupsFailedUpdateKeepsSourceAndCaches(t *testing.T) {
	concurrency := 4
	source := &Group{ID: 1, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription,
		Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{Concurrency: &concurrency, UsableGroupIDs: []int64{99}}}}
	repo := &adminExtraGroupRepo{group: source, updateErr: errors.New("write failed"), targets: []*Group{{ID: 2, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard}}}
	subscriptions := &adminScopeInvalidator{}
	auth := &adminExtraAuthInvalidator{}
	svc := &adminServiceImpl{groupRepo: repo, subscriptionConcurrencyRecalculator: subscriptions, authCacheInvalidator: auth}
	nextConcurrency := 9
	result, err := svc.BulkUpdateGroups(context.Background(), &BulkUpdateGroupsInput{
		GroupIDs: []int64{1}, FieldMask: []string{"subscription_concurrency", "usable_group_ids"},
		Patch: BulkUpdateGroupPatch{SubscriptionConcurrency: &nextConcurrency, UsableGroupIDs: []int64{2}},
	})
	require.NoError(t, err)
	require.Zero(t, result.Success)
	require.Equal(t, []int64{1}, result.FailedIDs)
	require.Contains(t, result.Results[0].Error, "write failed")
	require.Equal(t, []int64{99}, source.Extra.Subscription.UsableGroupIDs)
	require.Equal(t, 4, source.SubscriptionConcurrencyValue())
	require.Empty(t, subscriptions.groups)
	require.Empty(t, auth.groupIDs)
}
