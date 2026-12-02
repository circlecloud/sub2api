package repository

import (
	"context"
	"sort"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccountgroup "github.com/Wei-Shaw/sub2api/ent/accountgroup"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type bulkGroupsSchedulerCacheRecorder struct {
	deleteIDs        []int64
	deleteAccountIDs []int64
	deleteBatchCalls int
}

func (s *bulkGroupsSchedulerCacheRecorder) GetSnapshot(context.Context, service.SchedulerBucket) ([]*service.Account, bool, error) {
	return nil, false, nil
}
func (s *bulkGroupsSchedulerCacheRecorder) CaptureBucketWriteToken(_ context.Context, bucket service.SchedulerBucket) (service.SchedulerBucketWriteToken, error) {
	return service.SchedulerBucketWriteToken{Bucket: bucket, Epoch: 1}, nil
}
func (s *bulkGroupsSchedulerCacheRecorder) SetSnapshot(context.Context, service.SchedulerBucket, service.SchedulerBucketWriteToken, []service.Account) error {
	return nil
}
func (s *bulkGroupsSchedulerCacheRecorder) RetireBucket(context.Context, service.SchedulerBucket) error {
	return nil
}
func (s *bulkGroupsSchedulerCacheRecorder) ReopenBucket(_ context.Context, bucket service.SchedulerBucket) (service.SchedulerBucketWriteToken, error) {
	return service.SchedulerBucketWriteToken{Bucket: bucket, Epoch: 1}, nil
}
func (s *bulkGroupsSchedulerCacheRecorder) TryAcquireGroupLifecycleLease(context.Context, int64, time.Duration) (service.SchedulerGroupLifecycleLease, bool, error) {
	return service.SchedulerGroupLifecycleLease{}, true, nil
}
func (s *bulkGroupsSchedulerCacheRecorder) ReleaseGroupLifecycleLease(context.Context, service.SchedulerGroupLifecycleLease) error {
	return nil
}
func (s *bulkGroupsSchedulerCacheRecorder) GetAccount(context.Context, int64) (*service.Account, error) {
	return nil, nil
}
func (s *bulkGroupsSchedulerCacheRecorder) SetAccount(context.Context, *service.Account) error {
	return nil
}
func (s *bulkGroupsSchedulerCacheRecorder) DeleteAccount(_ context.Context, accountID int64) error {
	s.deleteIDs = append(s.deleteIDs, accountID)
	return nil
}
func (s *bulkGroupsSchedulerCacheRecorder) DeleteAccounts(_ context.Context, accountIDs []int64) error {
	s.deleteBatchCalls++
	s.deleteAccountIDs = append(s.deleteAccountIDs, accountIDs...)
	return nil
}
func (s *bulkGroupsSchedulerCacheRecorder) UpdateLastUsed(context.Context, map[int64]time.Time) error {
	return nil
}
func (s *bulkGroupsSchedulerCacheRecorder) TryLockBucket(context.Context, service.SchedulerBucket, time.Duration) (bool, error) {
	return true, nil
}
func (s *bulkGroupsSchedulerCacheRecorder) UnlockBucket(context.Context, service.SchedulerBucket) error {
	return nil
}
func (s *bulkGroupsSchedulerCacheRecorder) ListBuckets(context.Context) ([]service.SchedulerBucket, error) {
	return nil, nil
}
func (s *bulkGroupsSchedulerCacheRecorder) GetOutboxWatermark(context.Context) (int64, error) {
	return 0, nil
}
func (s *bulkGroupsSchedulerCacheRecorder) SetOutboxWatermark(context.Context, int64) error {
	return nil
}

func TestAccountRepository_PreviewAndResolveBulkTargets(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)

	matching, err := client.Account.Create().
		SetName("bulk-target-openai").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)
	_, err = client.Account.Create().
		SetName("bulk-target-anthropic").
		SetPlatform(service.PlatformAnthropic).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)

	filter := service.AccountBulkFilter{
		Platform:    service.PlatformOpenAI,
		AccountType: service.AccountTypeOAuth,
		Search:      "bulk-target",
	}
	preview, err := repo.PreviewBulkUpdateTargets(ctx, filter)
	require.NoError(t, err)
	require.Equal(t, int64(1), preview.Count)
	require.Equal(t, []string{service.PlatformOpenAI}, preview.Platforms)
	require.Equal(t, []string{service.AccountTypeOAuth}, preview.Types)

	resolved, err := repo.ResolveBulkUpdateTargets(ctx, filter)
	require.NoError(t, err)
	require.Equal(t, []service.BulkAccountTargetRef{{ID: matching.ID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, QuotaDimension: service.QuotaDimensionGlobal, UpstreamProtocol: service.UpstreamProtocolDefault}}, resolved)

	idSearch := "#" + itoa(int(matching.ID))
	resolvedByID, err := repo.ResolveBulkUpdateTargets(ctx, service.AccountBulkFilter{Search: idSearch})
	require.NoError(t, err)
	require.Equal(t, []service.BulkAccountTargetRef{{ID: matching.ID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, QuotaDimension: service.QuotaDimensionGlobal, UpstreamProtocol: service.UpstreamProtocolDefault}}, resolvedByID)

	listedByID, page, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 10, SortBy: "id", SortOrder: "asc"}, service.AccountListFilters{Search: idSearch})
	require.NoError(t, err)
	require.Equal(t, int64(1), page.Total)
	require.Len(t, listedByID, 1)
	require.Equal(t, matching.ID, listedByID[0].ID)

	legacyIDSearch := "id:" + itoa(int(matching.ID))
	legacyResolved, err := repo.ResolveBulkUpdateTargets(ctx, service.AccountBulkFilter{Search: legacyIDSearch})
	require.NoError(t, err)
	require.Empty(t, legacyResolved)

	legacyListed, legacyPage, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 10, SortBy: "id", SortOrder: "asc"}, service.AccountListFilters{Search: legacyIDSearch})
	require.NoError(t, err)
	require.Equal(t, int64(0), legacyPage.Total)
	require.Empty(t, legacyListed)
}

func TestAccountRepository_BulkUpdateByFilterUpdatesOnlyMatchingAccounts(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)

	matchingA, err := client.Account.Create().
		SetName("filtered-scheduling-openai-a").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetSchedulable(false).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)
	matchingB, err := client.Account.Create().
		SetName("filtered-scheduling-openai-b").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetSchedulable(false).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)
	nonMatching, err := client.Account.Create().
		SetName("filtered-scheduling-anthropic").
		SetPlatform(service.PlatformAnthropic).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetSchedulable(false).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)

	schedulable := true
	rows, err := repo.BulkUpdateByFilter(ctx, service.AccountBulkFilter{
		Platform: service.PlatformOpenAI,
		Search:   "filtered-scheduling",
	}, service.AccountBulkUpdate{Schedulable: &schedulable})

	require.NoError(t, err)
	require.Equal(t, int64(2), rows)
	gotA, err := client.Account.Get(ctx, matchingA.ID)
	require.NoError(t, err)
	gotB, err := client.Account.Get(ctx, matchingB.ID)
	require.NoError(t, err)
	gotOther, err := client.Account.Get(ctx, nonMatching.ID)
	require.NoError(t, err)
	require.True(t, gotA.Schedulable)
	require.True(t, gotB.Schedulable)
	require.False(t, gotOther.Schedulable)
}

func TestAccountRepository_ListAndBulkTargetsFilterByRefreshToken(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)

	withRefresh, err := client.Account.Create().
		SetName("with-refresh-token").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{"refresh_token": "rt-present"}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)
	withoutRefresh, err := client.Account.Create().
		SetName("without-refresh-token").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)
	blankRefresh, err := client.Account.Create().
		SetName("blank-refresh-token").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{"refresh_token": ""}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)

	withList, page, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 10, SortBy: "id", SortOrder: "asc"}, service.AccountListFilters{HasRefreshToken: "yes"})
	require.NoError(t, err)
	require.Equal(t, int64(1), page.Total)
	require.Equal(t, []int64{withRefresh.ID}, accountIDsFromList(withList))

	withoutList, page, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 10, SortBy: "id", SortOrder: "asc"}, service.AccountListFilters{HasRefreshToken: "no"})
	require.NoError(t, err)
	require.Equal(t, int64(2), page.Total)
	require.Equal(t, []int64{withoutRefresh.ID, blankRefresh.ID}, accountIDsFromList(withoutList))

	resolved, err := repo.ResolveBulkUpdateTargets(ctx, service.AccountBulkFilter{HasRefreshToken: "yes"})
	require.NoError(t, err)
	require.Equal(t, []service.BulkAccountTargetRef{{ID: withRefresh.ID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, QuotaDimension: service.QuotaDimensionGlobal, UpstreamProtocol: service.UpstreamProtocolDefault}}, resolved)
}

func TestAccountRepository_OpenAIPlanTypeFilterUnifiedSemantics(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)

	createAccount := func(name, platform, accountType string, credentials map[string]any, parentID *int64) int64 {
		builder := client.Account.Create().
			SetName(name).
			SetPlatform(platform).
			SetType(accountType).
			SetStatus(service.StatusActive).
			SetSchedulable(false).
			SetCredentials(credentials).
			SetExtra(map[string]any{})
		if parentID != nil {
			builder.SetParentAccountID(*parentID)
		}
		account, err := builder.Save(ctx)
		require.NoError(t, err)
		return account.ID
	}

	freeID := createAccount("plan-free", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": "free"}, nil)
	k12ID := createAccount("plan-k12", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": " K12 "}, nil)
	teamID := createAccount("plan-team", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"chatgpt_plan_type": "TEAM"}, nil)
	plusParentID := createAccount("plan-plus-parent", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": " plus "}, nil)
	plusShadowID := createAccount("plan-plus-shadow", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{}, &plusParentID)
	proLiteID := createAccount("plan-prolite", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": "chatgptprolite"}, nil)
	businessProLiteID := createAccount("plan-business-prolite", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": " SELF_SERVE_BUSINESS_PROLITE "}, nil)
	businessProLiteParentID := createAccount("plan-business-prolite-parent", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": "self_serve_business_prolite"}, nil)
	businessProLiteShadowID := createAccount("plan-business-prolite-shadow", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{}, &businessProLiteParentID)
	proID := createAccount("plan-pro", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"chatgpt_plan_type": "chatgptpro"}, nil)
	businessProID := createAccount("plan-business-pro", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"chatgpt_plan_type": " SELF_SERVE_BUSINESS_PRO "}, nil)
	businessProParentID := createAccount("plan-business-pro-parent", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": "self_serve_business_pro"}, nil)
	businessProShadowID := createAccount("plan-business-pro-shadow", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{}, &businessProParentID)
	manualOverrideID := createAccount("plan-manual-override", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": "free", "chatgpt_plan_type": "pro"}, nil)
	abnormalID := createAccount("plan-abnormal", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": "abnormal"}, nil)
	boolPlanFallbackID := createAccount("plan-bool-fallback", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": true, "chatgpt_plan_type": " pro "}, nil)
	numberPlanFallbackID := createAccount("plan-number-fallback", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": 42, "chatgpt_plan_type": "chatgptpro"}, nil)
	objectPlanFallbackID := createAccount("plan-object-fallback", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": map[string]any{"name": "free"}, "chatgpt_plan_type": "PRO"}, nil)
	arrayPlanFallbackID := createAccount("plan-array-fallback", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": []any{"free"}, "chatgpt_plan_type": " pro "}, nil)
	dirtyChildParentID := createAccount("plan-dirty-child-parent", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": " TEAM "}, nil)
	dirtyTypeChildID := createAccount("plan-dirty-type-child", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": map[string]any{"name": "free"}, "chatgpt_plan_type": []any{"pro"}}, &dirtyChildParentID)
	blankChildID := createAccount("plan-blank-child", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": "   ", "chatgpt_plan_type": "  "}, &dirtyChildParentID)
	invalidParentID := createAccount("plan-invalid-parent", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": true}, nil)
	createAccount("plan-invalid-parent-child", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{}, &invalidParentID)
	k12DetectedParentID := createAccount("plan-k12-detected-parent", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"chatgpt_plan_type": " K12 "}, nil)
	k12DetectedShadowID := createAccount("plan-k12-detected-shadow", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{}, &k12DetectedParentID)
	parentOverrideID := createAccount("plan-parent-override", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": "free", "chatgpt_plan_type": "team"}, nil)
	parentOverrideShadowID := createAccount("plan-parent-override-shadow", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{}, &parentOverrideID)
	dirtyPlanParentID := createAccount("plan-dirty-parent-fallback", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"plan_type": map[string]any{"name": "free"}, "chatgpt_plan_type": "ChatGPTPro"}, nil)
	dirtyPlanParentShadowID := createAccount("plan-dirty-parent-fallback-shadow", service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{}, &dirtyPlanParentID)
	createAccount("plan-non-openai", service.PlatformAnthropic, service.AccountTypeOAuth, map[string]any{"plan_type": "pro"}, nil)
	createAccount("plan-non-oauth", service.PlatformOpenAI, service.AccountTypeAPIKey, map[string]any{"plan_type": "pro"}, nil)

	tests := []struct {
		planType string
		wantIDs  []int64
	}{
		{planType: "free", wantIDs: []int64{freeID, manualOverrideID, parentOverrideID, parentOverrideShadowID}},
		{planType: "k12", wantIDs: []int64{k12ID, k12DetectedParentID, k12DetectedShadowID}},
		{planType: "team", wantIDs: []int64{teamID, dirtyChildParentID, dirtyTypeChildID, blankChildID}},
		{planType: "plus", wantIDs: []int64{plusParentID, plusShadowID}},
		{planType: "prolite", wantIDs: []int64{proLiteID}},
		{planType: "self_serve_business_prolite", wantIDs: []int64{businessProLiteID, businessProLiteParentID, businessProLiteShadowID}},
		{planType: "pro", wantIDs: []int64{proID, boolPlanFallbackID, numberPlanFallbackID, objectPlanFallbackID, arrayPlanFallbackID, dirtyPlanParentID, dirtyPlanParentShadowID}},
		{planType: "self_serve_business_pro", wantIDs: []int64{businessProID, businessProParentID, businessProShadowID}},
		{planType: "abnormal", wantIDs: []int64{abnormalID}},
	}

	for _, tt := range tests {
		t.Run(tt.planType, func(t *testing.T) {
			filter := service.AccountListFilters{OpenAIPlanType: tt.planType}
			accounts, page, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 20, SortBy: "id", SortOrder: "asc"}, filter)
			require.NoError(t, err)
			require.Equal(t, int64(len(tt.wantIDs)), page.Total)
			require.Equal(t, tt.wantIDs, accountIDsFromList(accounts))

			allAccounts, err := repo.ListAllWithFilters(ctx, filter)
			require.NoError(t, err)
			allIDs := accountIDsFromList(allAccounts)
			sort.Slice(allIDs, func(i, j int) bool { return allIDs[i] < allIDs[j] })
			require.Equal(t, tt.wantIDs, allIDs)

			preview, err := repo.PreviewBulkUpdateTargets(ctx, filter)
			require.NoError(t, err)
			require.Equal(t, int64(len(tt.wantIDs)), preview.Count)

			resolved, err := repo.ResolveBulkUpdateTargets(ctx, filter)
			require.NoError(t, err)
			require.Equal(t, tt.wantIDs, accountIDsFromTargets(resolved))
		})
	}

	schedulable := true
	rows, err := repo.BulkUpdateByFilter(ctx, service.AccountBulkFilter{OpenAIPlanType: "pro"}, service.AccountBulkUpdate{Schedulable: &schedulable})
	require.NoError(t, err)
	require.Equal(t, int64(7), rows)
	for _, accountID := range []int64{proID, boolPlanFallbackID, numberPlanFallbackID, objectPlanFallbackID, arrayPlanFallbackID, dirtyPlanParentID, dirtyPlanParentShadowID} {
		updated, err := client.Account.Get(ctx, accountID)
		require.NoError(t, err)
		require.True(t, updated.Schedulable)
	}
	manualOverride, err := client.Account.Get(ctx, manualOverrideID)
	require.NoError(t, err)
	require.False(t, manualOverride.Schedulable, "manual plan_type must prevent chatgpt_plan_type from matching")
}

func TestAccountRepository_BindGroupsBatch(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	cacheRecorder := &bulkGroupsSchedulerCacheRecorder{}
	repo := newAccountRepositoryWithSQL(client, nil, cacheRecorder)

	acc1, err := client.Account.Create().
		SetName("bulk-bind-1").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)
	acc2, err := client.Account.Create().
		SetName("bulk-bind-2").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)
	group1, err := client.Group.Create().SetName("bulk-bind-g1").SetPlatform(service.PlatformOpenAI).Save(ctx)
	require.NoError(t, err)
	group2, err := client.Group.Create().SetName("bulk-bind-g2").SetPlatform(service.PlatformOpenAI).Save(ctx)
	require.NoError(t, err)

	require.NoError(t, repo.BindGroupsBatch(ctx, []int64{acc1.ID, acc2.ID, acc1.ID}, []int64{group1.ID, group2.ID, group1.ID}))
	entries, err := client.AccountGroup.Query().Order(dbaccountgroup.ByAccountID(), dbaccountgroup.ByPriority()).All(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 4)

	byAccount := map[int64][]int64{}
	for _, entry := range entries {
		byAccount[entry.AccountID] = append(byAccount[entry.AccountID], entry.GroupID)
	}
	require.Equal(t, []int64{group1.ID, group2.ID}, byAccount[acc1.ID])
	require.Equal(t, []int64{group1.ID, group2.ID}, byAccount[acc2.ID])
	require.Empty(t, cacheRecorder.deleteIDs)
	require.Equal(t, 1, cacheRecorder.deleteBatchCalls)
	require.ElementsMatch(t, []int64{acc1.ID, acc2.ID}, cacheRecorder.deleteAccountIDs)

	require.NoError(t, repo.BindGroupsBatch(ctx, []int64{acc1.ID}, []int64{group2.ID}))
	entries, err = client.AccountGroup.Query().Order(dbaccountgroup.ByAccountID(), dbaccountgroup.ByPriority()).All(ctx)
	require.NoError(t, err)
	byAccount = map[int64][]int64{}
	for _, entry := range entries {
		byAccount[entry.AccountID] = append(byAccount[entry.AccountID], entry.GroupID)
	}
	for _, ids := range byAccount {
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	}
	require.Equal(t, []int64{group2.ID}, byAccount[acc1.ID])
	require.Equal(t, []int64{group1.ID, group2.ID}, byAccount[acc2.ID])
	require.Empty(t, cacheRecorder.deleteIDs)
	require.Equal(t, 2, cacheRecorder.deleteBatchCalls)
	require.ElementsMatch(t, []int64{acc1.ID, acc2.ID, acc1.ID}, cacheRecorder.deleteAccountIDs)
}

func TestAccountRepository_ListWithFiltersGroupIncludesMultiGroupAccounts(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)

	groupA, err := client.Group.Create().SetName("list-group-a").SetPlatform(service.PlatformOpenAI).Save(ctx)
	require.NoError(t, err)
	groupB, err := client.Group.Create().SetName("list-group-b").SetPlatform(service.PlatformOpenAI).Save(ctx)
	require.NoError(t, err)

	singleGroup, err := client.Account.Create().
		SetName("list-group-single").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)
	multiGroup, err := client.Account.Create().
		SetName("list-group-multi").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)
	otherGroup, err := client.Account.Create().
		SetName("list-group-other").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)

	_, err = client.AccountGroup.Create().SetAccountID(singleGroup.ID).SetGroupID(groupA.ID).SetPriority(1).Save(ctx)
	require.NoError(t, err)
	_, err = client.AccountGroup.Create().SetAccountID(multiGroup.ID).SetGroupID(groupA.ID).SetPriority(1).Save(ctx)
	require.NoError(t, err)
	_, err = client.AccountGroup.Create().SetAccountID(multiGroup.ID).SetGroupID(groupB.ID).SetPriority(2).Save(ctx)
	require.NoError(t, err)
	_, err = client.AccountGroup.Create().SetAccountID(otherGroup.ID).SetGroupID(groupB.ID).SetPriority(1).Save(ctx)
	require.NoError(t, err)

	accounts, page, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 10, SortBy: "id", SortOrder: "asc"}, service.AccountListFilters{
		Platform: service.PlatformOpenAI,
		Search:   "list-group-",
		GroupIDs: itoa(int(groupA.ID)),
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), page.Total)
	require.Equal(t, []int64{singleGroup.ID, multiGroup.ID}, []int64{accounts[0].ID, accounts[1].ID})
	require.ElementsMatch(t, []int64{groupA.ID, groupB.ID}, accounts[1].GroupIDs)
}

func TestAccountRepository_BulkTargetsGroupExactStillRequiresExactSet(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)

	groupA, err := client.Group.Create().SetName("bulk-exact-a").SetPlatform(service.PlatformOpenAI).Save(ctx)
	require.NoError(t, err)
	groupB, err := client.Group.Create().SetName("bulk-exact-b").SetPlatform(service.PlatformOpenAI).Save(ctx)
	require.NoError(t, err)
	singleGroup, err := client.Account.Create().
		SetName("bulk-exact-single").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)
	multiGroup, err := client.Account.Create().
		SetName("bulk-exact-multi").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)
	_, err = client.AccountGroup.Create().SetAccountID(singleGroup.ID).SetGroupID(groupA.ID).SetPriority(1).Save(ctx)
	require.NoError(t, err)
	_, err = client.AccountGroup.Create().SetAccountID(multiGroup.ID).SetGroupID(groupA.ID).SetPriority(1).Save(ctx)
	require.NoError(t, err)
	_, err = client.AccountGroup.Create().SetAccountID(multiGroup.ID).SetGroupID(groupB.ID).SetPriority(2).Save(ctx)
	require.NoError(t, err)

	loose, err := repo.ResolveBulkUpdateTargets(ctx, service.AccountBulkFilter{GroupIDs: itoa(int(groupA.ID))})
	require.NoError(t, err)
	require.ElementsMatch(t, []service.BulkAccountTargetRef{
		{ID: singleGroup.ID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, QuotaDimension: service.QuotaDimensionGlobal, UpstreamProtocol: service.UpstreamProtocolDefault},
		{ID: multiGroup.ID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, QuotaDimension: service.QuotaDimensionGlobal, UpstreamProtocol: service.UpstreamProtocolDefault},
	}, loose)

	exact, err := repo.ResolveBulkUpdateTargets(ctx, service.AccountBulkFilter{GroupIDs: itoa(int(groupA.ID)), GroupExact: true})
	require.NoError(t, err)
	require.Equal(t, []service.BulkAccountTargetRef{{ID: singleGroup.ID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, QuotaDimension: service.QuotaDimensionGlobal, UpstreamProtocol: service.UpstreamProtocolDefault}}, exact)
}

type accountGroupFilterFixture struct {
	groupA    int64
	groupB    int64
	groupC    int64
	onlyA     int64
	onlyB     int64
	onlyC     int64
	bothAB    int64
	ungrouped int64
}

func createAccountGroupFilterFixture(t *testing.T, ctx context.Context, client *dbent.Client) accountGroupFilterFixture {
	t.Helper()
	groupA, err := client.Group.Create().SetName("list-unified-a").SetPlatform(service.PlatformOpenAI).Save(ctx)
	require.NoError(t, err)
	groupB, err := client.Group.Create().SetName("list-unified-b").SetPlatform(service.PlatformOpenAI).Save(ctx)
	require.NoError(t, err)
	groupC, err := client.Group.Create().SetName("list-unified-c").SetPlatform(service.PlatformOpenAI).Save(ctx)
	require.NoError(t, err)

	createAccount := func(name string, groupIDs ...int64) int64 {
		account, createErr := client.Account.Create().
			SetName(name).
			SetPlatform(service.PlatformOpenAI).
			SetType(service.AccountTypeOAuth).
			SetStatus(service.StatusActive).
			SetCredentials(map[string]any{}).
			SetExtra(map[string]any{}).
			Save(ctx)
		require.NoError(t, createErr)
		for index, groupID := range groupIDs {
			_, bindErr := client.AccountGroup.Create().SetAccountID(account.ID).SetGroupID(groupID).SetPriority(index + 1).Save(ctx)
			require.NoError(t, bindErr)
		}
		return account.ID
	}

	return accountGroupFilterFixture{
		groupA:    groupA.ID,
		groupB:    groupB.ID,
		groupC:    groupC.ID,
		onlyA:     createAccount("list-unified-only-a", groupA.ID),
		onlyB:     createAccount("list-unified-only-b", groupB.ID),
		onlyC:     createAccount("list-unified-only-c", groupC.ID),
		bothAB:    createAccount("list-unified-ab", groupA.ID, groupB.ID),
		ungrouped: createAccount("list-unified-ungrouped"),
	}
}

func TestAccountRepository_ListWithFiltersGroupUnifiedSemantics(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)
	fx := createAccountGroupFilterFixture(t, ctx, client)

	tests := []struct {
		name    string
		filter  service.AccountListFilters
		wantIDs []int64
	}{
		{
			name:    "contains multi group",
			filter:  service.AccountListFilters{GroupIDs: itoa(int(fx.groupA)) + "," + itoa(int(fx.groupB))},
			wantIDs: []int64{fx.onlyA, fx.onlyB, fx.bothAB},
		},
		{
			name:    "exact group set",
			filter:  service.AccountListFilters{GroupIDs: itoa(int(fx.groupA)) + "," + itoa(int(fx.groupB)), GroupExact: true},
			wantIDs: []int64{fx.bothAB},
		},
		{
			name:    "exclude only",
			filter:  service.AccountListFilters{GroupExcludeIDs: itoa(int(fx.groupA))},
			wantIDs: []int64{fx.onlyB, fx.onlyC, fx.ungrouped},
		},
		{
			name:    "include and exclude",
			filter:  service.AccountListFilters{GroupIDs: itoa(int(fx.groupA)), GroupExcludeIDs: itoa(int(fx.groupB))},
			wantIDs: []int64{fx.onlyA},
		},
		{
			name:    "ungrouped include",
			filter:  service.AccountListFilters{GroupIDs: "ungrouped"},
			wantIDs: []int64{fx.ungrouped},
		},
		{
			name:    "exclude ungrouped",
			filter:  service.AccountListFilters{GroupExcludeIDs: "ungrouped"},
			wantIDs: []int64{fx.onlyA, fx.onlyB, fx.onlyC, fx.bothAB},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			accounts, page, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 20, SortBy: "id", SortOrder: "asc"}, tt.filter)
			require.NoError(t, err)
			require.Equal(t, int64(len(tt.wantIDs)), page.Total)
			require.Equal(t, tt.wantIDs, accountIDsFromList(accounts))

			resolved, err := repo.ResolveBulkUpdateTargets(ctx, tt.filter)
			require.NoError(t, err)
			require.Equal(t, tt.wantIDs, accountIDsFromTargets(resolved))
		})
	}
}

func accountIDsFromList(accounts []service.Account) []int64 {
	ids := make([]int64, 0, len(accounts))
	for _, account := range accounts {
		ids = append(ids, account.ID)
	}
	return ids
}

func accountIDsFromTargets(targets []service.BulkAccountTargetRef) []int64 {
	ids := make([]int64, 0, len(targets))
	for _, target := range targets {
		ids = append(ids, target.ID)
	}
	return ids
}

func TestAccountRepository_ListOpsRealtimeAccountsProjectsCacheFields(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)

	group, err := client.Group.Create().SetName("ops-projection-group").SetPlatform(service.PlatformOpenAI).Save(ctx)
	require.NoError(t, err)
	expiresAt := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Microsecond)
	account, err := client.Account.Create().
		SetName("ops-projection-account").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetStatus(service.StatusActive).
		SetSchedulable(true).
		SetConcurrency(9).
		SetPriority(7).
		SetAutoPauseOnExpired(true).
		SetExpiresAt(expiresAt).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		Save(ctx)
	require.NoError(t, err)
	_, err = client.AccountGroup.Create().SetAccountID(account.ID).SetGroupID(group.ID).SetPriority(1).Save(ctx)
	require.NoError(t, err)

	accounts, err := repo.ListOpsRealtimeAccounts(ctx, service.PlatformOpenAI, &group.ID)
	require.NoError(t, err)
	require.Len(t, accounts, 1)

	entry := service.BuildOpsRealtimeAccountCacheEntry(&accounts[0])
	require.NotNil(t, entry)
	require.Equal(t, account.ID, entry.AccountID)
	require.Equal(t, service.AccountTypeOAuth, accounts[0].Type)
	require.Equal(t, service.AccountTypeOAuth, entry.Type)
	require.Equal(t, 7, entry.Priority)
	require.True(t, entry.AutoPauseOnExpired)
	require.NotNil(t, entry.ExpiresAt)
	require.WithinDuration(t, expiresAt, *entry.ExpiresAt, time.Second)
	require.Equal(t, []int64{group.ID}, entry.GroupIDs)
}
