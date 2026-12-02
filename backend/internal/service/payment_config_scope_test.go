package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/stretchr/testify/require"
)

type scopeGroupRepo struct {
	GroupRepository
	groups  []*Group
	reads   int
	readErr error
	merge   func(context.Context, int64, []int64) error
}

func (r *scopeGroupRepo) GetByIDs(_ context.Context, ids []int64) ([]*Group, error) {
	r.reads++
	if r.readErr != nil {
		return nil, r.readErr
	}
	out := []*Group{}
	for _, id := range ids {
		for _, g := range r.groups {
			if g.ID == id {
				out = append(out, g)
			}
		}
	}
	return out, nil
}
func (r *scopeGroupRepo) MergeSubscriptionUsableGroups(ctx context.Context, id int64, ids []int64) error {
	return r.merge(ctx, id, ids)
}

type scopeInvalidator struct{ groups []int64 }

func (s *scopeInvalidator) InvalidateGroupSubscriptions(_ context.Context, id int64) {
	s.groups = append(s.groups, id)
}

func TestPlanUsableGroupsRequestPatchSemantics(t *testing.T) {
	for _, payload := range []string{`{}`, `{"usable_group_ids":[]}`, `{"usable_group_ids":[3,4]}`} {
		var create CreatePlanRequest
		var update UpdatePlanRequest
		require.NoError(t, json.Unmarshal([]byte(payload), &create))
		require.NoError(t, json.Unmarshal([]byte(payload), &update))
		require.Equal(t, create.UsableGroupIDs, update.UsableGroupIDs)
		if payload == `{}` {
			require.Nil(t, create.UsableGroupIDs)
		} else {
			require.NotNil(t, create.UsableGroupIDs)
		}
	}
	for _, payload := range []string{`{"usable_group_ids":null}`, `{"usable_group_ids":"1"}`, `{"usable_group_ids":[1.5]}`} {
		var create CreatePlanRequest
		var update UpdatePlanRequest
		require.Error(t, json.Unmarshal([]byte(payload), &create))
		require.Error(t, json.Unmarshal([]byte(payload), &update))
	}
}

func TestValidateSubscriptionUsableGroupsStandardOnly(t *testing.T) {
	repo := &scopeGroupRepo{groups: []*Group{
		{ID: 2, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard},
		{ID: 3, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription},
	}}
	source := &Group{ID: 1, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription}
	ids, err := validateSubscriptionUsableGroups(context.Background(), repo, source, []int64{2, 2})
	require.NoError(t, err)
	require.Equal(t, []int64{2}, ids)
	for _, invalid := range [][]int64{{3}, {4}, {0}, {-1}} {
		_, err := validateSubscriptionUsableGroups(context.Background(), repo, source, invalid)
		require.Error(t, err)
	}
}

func TestValidateSubscriptionUsableGroupsIncludesSelf(t *testing.T) {
	repo := &scopeGroupRepo{groups: []*Group{
		{ID: 1, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription},
		{ID: 2, Platform: PlatformAnthropic, Status: "inactive", SubscriptionType: SubscriptionTypeStandard},
		{ID: 3, Platform: PlatformAnthropic, SubscriptionType: SubscriptionTypeSubscription},
	}}
	cases := []struct {
		name     string
		sourceID int64
		ids      []int64
		want     []int64
		wantErr  bool
	}{
		{"self only after platform change", 1, []int64{1}, []int64{1}, false},
		{"self and inactive standard deduplicated", 1, []int64{1, 2, 1}, []int64{1, 2}, false},
		{"standard only", 1, []int64{2}, []int64{2}, false},
		{"empty restores self default", 1, []int64{}, []int64{}, false},
		{"other subscription", 1, []int64{1, 3}, nil, true},
		{"missing target", 1, []int64{1, 99}, nil, true},
		{"zero target", 1, []int64{1, 0}, nil, true},
		{"negative target", 1, []int64{1, -1}, nil, true},
		{"create cannot predict self", 0, []int64{1}, nil, true},
		{"create cannot use placeholder", 0, []int64{0}, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := &Group{ID: tc.sourceID, Platform: PlatformAnthropic, SubscriptionType: SubscriptionTypeSubscription}
			ids, err := validateSubscriptionUsableGroups(context.Background(), repo, source, tc.ids)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, ids)
		})
	}
}

func TestValidateSubscriptionUsableGroupsSourcePlatform(t *testing.T) {
	repo := &scopeGroupRepo{groups: []*Group{
		{ID: 2, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard},
		{ID: 3, Platform: PlatformAnthropic, SubscriptionType: SubscriptionTypeStandard},
	}}
	cases := []struct {
		name    string
		source  *Group
		ids     []int64
		wantErr bool
	}{
		{"openai same platform", &Group{Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription}, []int64{2}, false},
		{"anthropic same platform", &Group{Platform: PlatformAnthropic, SubscriptionType: SubscriptionTypeSubscription}, []int64{3}, false},
		{"ordinary cross platform", &Group{Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription}, []int64{3}, true},
		{"composite cross platform", &Group{Platform: PlatformComposite, SubscriptionType: SubscriptionTypeSubscription}, []int64{2, 3}, false},
		{"ordinary clear", &Group{Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription}, []int64{}, false},
		{"composite clear", &Group{Platform: PlatformComposite, SubscriptionType: SubscriptionTypeSubscription}, []int64{}, false},
		{"standard source", &Group{Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard}, []int64{2}, true},
		{"standard clear", &Group{Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard}, []int64{}, true},
		{"missing source", nil, []int64{}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ids, err := validateSubscriptionUsableGroups(context.Background(), repo, tc.source, tc.ids)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.ids, ids)
			}
		})
	}
}

func TestHydrateSubscriptionUsableGroupsBatchesAndPreservesUnavailableTargets(t *testing.T) {
	targetRate, legacyRate := 0.25, 1.4
	repo := &scopeGroupRepo{groups: []*Group{{ID: 2, Name: "target", Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: targetRate}}}
	configured := &Group{ID: 1, Name: "source", Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{2, 9}}}}
	legacy := &Group{ID: 3, Name: "legacy", Status: StatusActive, RateMultiplier: legacyRate}
	require.NoError(t, HydrateSubscriptionUsableGroups(context.Background(), repo, configured, legacy))
	require.Equal(t, 1, repo.reads)
	require.Equal(t, []int64{2, 9}, configured.Extra.Subscription.UsableGroupIDs)
	require.Equal(t, []SubscriptionUsableGroup{{ID: 2, Name: "target", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: &targetRate}, {ID: 9, Status: "unavailable"}}, configured.UsableGroups)
	require.Equal(t, []SubscriptionUsableGroup{{ID: 3, Name: "legacy", Status: StatusActive, RateMultiplier: &legacyRate}}, legacy.UsableGroups)
}

func TestHydrateSubscriptionUsableGroupsRatesPreserveZeroAndOmitUnavailable(t *testing.T) {
	repo := &scopeGroupRepo{groups: []*Group{
		{ID: 2, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 0},
		{ID: 3, Status: "inactive", SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 0.5},
		{ID: 4, Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, RateMultiplier: 2},
	}}
	configured := &Group{ID: 1, Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{2, 3, 4, 9}}}}
	require.NoError(t, HydrateSubscriptionUsableGroups(context.Background(), repo, configured))
	require.NotNil(t, configured.UsableGroups[0].RateMultiplier)
	require.Zero(t, *configured.UsableGroups[0].RateMultiplier)
	for _, target := range configured.UsableGroups[1:] {
		require.Nil(t, target.RateMultiplier)
	}
	encoded, err := json.Marshal(configured.UsableGroups)
	require.NoError(t, err)
	var decoded []map[string]any
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	require.Equal(t, float64(0), decoded[0]["rate_multiplier"])
	for _, target := range decoded[1:] {
		require.NotContains(t, target, "rate_multiplier")
	}
}

func TestHydrateSubscriptionUsableGroupsIncludesSelf(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
		rate   float64
	}{
		{"active", StatusActive, 1.5},
		{"active zero rate", StatusActive, 0},
		{"inactive", "inactive", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &Group{ID: 1, Name: "source", Platform: PlatformAnthropic, Status: tc.status, RateMultiplier: tc.rate, SubscriptionType: SubscriptionTypeSubscription,
				Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{2, 1, 3, 99}}}}
			repo := &scopeGroupRepo{groups: []*Group{
				{ID: 1, Name: "stale source", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 9, SubscriptionType: SubscriptionTypeSubscription},
				{ID: 2, Name: "standard", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard},
				{ID: 3, Name: "other subscription", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription},
			}}
			require.NoError(t, HydrateSubscriptionUsableGroups(context.Background(), repo, source))
			require.Equal(t, 1, repo.reads)
			require.Equal(t, []int64{2, 1, 3, 99}, subscriptionUsableGroupIDs(source))
			require.Len(t, source.UsableGroups, 4)
			entry := source.UsableGroups[1]
			require.Equal(t, source.ID, entry.ID)
			require.Equal(t, source.Name, entry.Name)
			require.Equal(t, source.Platform, entry.Platform)
			require.Equal(t, tc.status, entry.Status)
			if tc.status == StatusActive {
				require.NotNil(t, entry.RateMultiplier)
				require.Equal(t, tc.rate, *entry.RateMultiplier)
			} else {
				require.Nil(t, entry.RateMultiplier)
			}
			for _, entry := range source.UsableGroups[2:] {
				require.Equal(t, "unavailable", entry.Status)
				require.Nil(t, entry.RateMultiplier)
			}
			require.Equal(t, int64(2), source.UsableGroups[0].ID)
			require.Equal(t, StatusActive, source.UsableGroups[0].Status)
			require.Equal(t, int64(3), source.UsableGroups[2].ID)
			require.Equal(t, int64(99), source.UsableGroups[3].ID)
		})
	}
}

func TestPlanGroupInfoReadsSharedScopeForAllPlans(t *testing.T) {
	source := &Group{ID: 1, Name: "source", RateMultiplier: 1.4, Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{2}}}}
	target := &Group{ID: 2, Name: "target", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 0.55}
	repo := &scopeGroupRepo{groups: []*Group{source, target}}
	svc := &PaymentConfigService{groupRepo: repo}
	plans := []*dbent.SubscriptionPlan{{ID: 1, GroupID: 1}, {ID: 2, GroupID: 1}}
	info, err := svc.GetGroupInfoMap(context.Background(), plans)
	require.NoError(t, err)
	require.Equal(t, 2, repo.reads)
	require.Equal(t, []int64{2}, info[1].UsableGroupIDs)
	require.Equal(t, "target", info[1].UsableGroups[0].Name)
	require.Equal(t, 0.55, *info[1].UsableGroups[0].RateMultiplier)
	source.Extra.Subscription.UsableGroupIDs = []int64{}
	info, err = svc.GetGroupInfoMap(context.Background(), plans)
	require.NoError(t, err)
	require.Empty(t, info[1].UsableGroupIDs)
	require.Equal(t, "source", info[1].UsableGroups[0].Name)
	require.Equal(t, 1.4, *info[1].UsableGroups[0].RateMultiplier)
}

func TestHydrateSubscriptionUsableGroupsQueryFailureKeepsConfiguredScope(t *testing.T) {
	repo := &scopeGroupRepo{readErr: errors.New("query failed")}
	g := &Group{ID: 1, Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{2}}}}
	require.ErrorIs(t, HydrateSubscriptionUsableGroups(context.Background(), repo, g), repo.readErr)
	require.Equal(t, []int64{2}, g.Extra.Subscription.UsableGroupIDs)
	require.Equal(t, []SubscriptionUsableGroup{{ID: 2, Status: "unavailable"}}, g.UsableGroups)
}

func TestPlanScopeSaveRollsBackAndInvalidatesOnlyAfterCommit(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	source, err := client.Group.Create().SetName("scope-source").SetSubscriptionType(SubscriptionTypeSubscription).Save(ctx)
	require.NoError(t, err)
	target, err := client.Group.Create().SetName("scope-target").SetSubscriptionType(SubscriptionTypeStandard).Save(ctx)
	require.NoError(t, err)
	repo := &scopeGroupRepo{groups: []*Group{{ID: target.ID, Platform: target.Platform, SubscriptionType: SubscriptionTypeStandard}}}
	invalidator := &scopeInvalidator{}
	svc := &PaymentConfigService{entClient: client, groupRepo: repo, subscriptionInvalidator: invalidator}
	mergeFailure := errors.New("scope update failed")
	repo.merge = func(txCtx context.Context, id int64, ids []int64) error {
		tx := dbent.TxFromContext(txCtx)
		require.NotNil(t, tx)
		_, err := tx.Client().Group.UpdateOneID(id).SetDescription("shared scope changed").Save(txCtx)
		require.NoError(t, err)
		return mergeFailure
	}
	req := CreatePlanRequest{GroupID: source.ID, Name: "plan", Price: 10, ValidityDays: 30, ValidityUnit: "day", UsableGroupIDs: []int64{target.ID}}
	_, err = svc.CreatePlan(ctx, req)
	require.ErrorIs(t, err, mergeFailure)
	count, err := client.SubscriptionPlan.Query().Count(ctx)
	require.NoError(t, err)
	require.Zero(t, count)
	stored, err := client.Group.Get(ctx, source.ID)
	require.NoError(t, err)
	require.Empty(t, stored.Description)
	require.Empty(t, invalidator.groups)

	repo.merge = func(txCtx context.Context, id int64, ids []int64) error {
		require.Equal(t, []int64{target.ID}, ids)
		_, err := dbent.TxFromContext(txCtx).Client().Group.UpdateOneID(id).SetDescription("shared scope changed").Save(txCtx)
		return err
	}
	plan, err := svc.CreatePlan(ctx, req)
	require.NoError(t, err)
	require.Equal(t, source.ID, plan.GroupID)
	require.Equal(t, []int64{source.ID}, invalidator.groups)

	repo.merge = func(context.Context, int64, []int64) error { return mergeFailure }
	name := "changed"
	_, err = svc.UpdatePlan(ctx, plan.ID, UpdatePlanRequest{Name: &name, UsableGroupIDs: []int64{target.ID}})
	require.ErrorIs(t, err, mergeFailure)
	storedPlan, err := client.SubscriptionPlan.Get(ctx, plan.ID)
	require.NoError(t, err)
	require.Equal(t, "plan", storedPlan.Name)
	require.Len(t, invalidator.groups, 1)
}

func TestPlanScopeUsesSubscriptionSourcePlatformForCreateAndUpdate(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	source, err := client.Group.Create().SetName("openai-source").SetPlatform(PlatformOpenAI).SetSubscriptionType(SubscriptionTypeSubscription).Save(ctx)
	require.NoError(t, err)
	composite, err := client.Group.Create().SetName("composite-source").SetPlatform(PlatformComposite).SetSubscriptionType(SubscriptionTypeSubscription).Save(ctx)
	require.NoError(t, err)
	openai, err := client.Group.Create().SetName("openai-target").SetPlatform(PlatformOpenAI).SetSubscriptionType(SubscriptionTypeStandard).Save(ctx)
	require.NoError(t, err)
	anthropic, err := client.Group.Create().SetName("anthropic-target").SetPlatform(PlatformAnthropic).SetSubscriptionType(SubscriptionTypeStandard).Save(ctx)
	require.NoError(t, err)
	repo := &scopeGroupRepo{groups: []*Group{
		{ID: openai.ID, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard},
		{ID: anthropic.ID, Platform: PlatformAnthropic, SubscriptionType: SubscriptionTypeStandard},
	}}
	merged := map[int64][]int64{}
	repo.merge = func(txCtx context.Context, id int64, ids []int64) error {
		require.NotNil(t, dbent.TxFromContext(txCtx))
		merged[id] = append([]int64{}, ids...)
		return nil
	}
	subscriptions := &scopeInvalidator{}
	auth := &adminExtraAuthInvalidator{}
	svc := &PaymentConfigService{entClient: client, groupRepo: repo, subscriptionInvalidator: subscriptions, authCacheInvalidator: auth}
	req := CreatePlanRequest{GroupID: source.ID, Name: "plan", Price: 10, ValidityDays: 30, ValidityUnit: "day", UsableGroupIDs: []int64{anthropic.ID}}
	_, err = svc.CreatePlan(ctx, req)
	require.Error(t, err)
	count, err := client.SubscriptionPlan.Query().Count(ctx)
	require.NoError(t, err)
	require.Zero(t, count)
	require.Empty(t, merged)
	require.Empty(t, subscriptions.groups)
	require.Empty(t, auth.groupIDs)

	req.UsableGroupIDs = []int64{openai.ID, openai.ID}
	plan, err := svc.CreatePlan(ctx, req)
	require.NoError(t, err)
	require.Equal(t, []int64{openai.ID}, merged[source.ID])
	require.Equal(t, []int64{source.ID}, subscriptions.groups)
	require.Equal(t, []int64{source.ID}, auth.groupIDs)

	name := "changed"
	_, err = svc.UpdatePlan(ctx, plan.ID, UpdatePlanRequest{Name: &name, UsableGroupIDs: []int64{anthropic.ID}})
	require.Error(t, err)
	stored, err := client.SubscriptionPlan.Get(ctx, plan.ID)
	require.NoError(t, err)
	require.Equal(t, "plan", stored.Name)
	require.Equal(t, []int64{openai.ID}, merged[source.ID])
	require.Len(t, subscriptions.groups, 1)
	require.Len(t, auth.groupIDs, 1)

	_, err = svc.UpdatePlan(ctx, plan.ID, UpdatePlanRequest{Name: &name, UsableGroupIDs: []int64{}})
	require.NoError(t, err)
	require.NotNil(t, merged[source.ID])
	require.Empty(t, merged[source.ID])
	require.Len(t, subscriptions.groups, 2)
	require.Len(t, auth.groupIDs, 2)

	req.GroupID, req.Name, req.UsableGroupIDs = composite.ID, "composite-plan", []int64{openai.ID, anthropic.ID}
	_, err = svc.CreatePlan(ctx, req)
	require.NoError(t, err)
	require.Equal(t, []int64{openai.ID, anthropic.ID}, merged[composite.ID])
	require.Equal(t, []int64{source.ID, source.ID, composite.ID}, subscriptions.groups)
	require.Equal(t, []int64{source.ID, source.ID, composite.ID}, auth.groupIDs)

	repo.groups = nil
	reads := repo.reads
	_, err = svc.UpdatePlan(ctx, plan.ID, UpdatePlanRequest{Name: &name})
	require.NoError(t, err, "unrelated plan edits do not revalidate historical scope targets")
	require.Equal(t, reads, repo.reads)
	require.Len(t, subscriptions.groups, 3)
	require.Len(t, auth.groupIDs, 3)
}
