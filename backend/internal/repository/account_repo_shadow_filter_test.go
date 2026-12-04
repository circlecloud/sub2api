package repository

import (
	"context"
	"strconv"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountRepository_ShadowTypeFilterTargets(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)
	group, err := client.Group.Create().SetName("shadow-filter-group").SetPlatform(service.PlatformOpenAI).Save(ctx)
	require.NoError(t, err)
	create := func(name, platform, accountType string, parentID *int64, dimension dbaccount.QuotaDimension, protocol dbaccount.UpstreamProtocol, grouped bool) int64 {
		t.Helper()
		account, err := client.Account.Create().SetName(name).SetPlatform(platform).SetType(accountType).
			SetCredentials(map[string]any{}).SetExtra(map[string]any{}).SetSchedulable(true).
			SetNillableParentAccountID(parentID).SetQuotaDimension(dimension).SetUpstreamProtocol(protocol).Save(ctx)
		require.NoError(t, err)
		if grouped {
			_, err = client.AccountGroup.Create().SetAccountID(account.ID).SetGroupID(group.ID).Save(ctx)
			require.NoError(t, err)
		}
		return account.ID
	}
	parent := create("filter-parent", service.PlatformOpenAI, service.AccountTypeOAuth, nil, dbaccount.QuotaDimensionGlobal, dbaccount.UpstreamProtocolDefault, true)
	spark := create("filter-spark", service.PlatformOpenAI, service.AccountTypeOAuth, &parent, dbaccount.QuotaDimensionSpark, dbaccount.UpstreamProtocolDefault, true)
	excel := create("filter-excel", service.PlatformOpenAI, service.AccountTypeOAuth, &parent, dbaccount.QuotaDimensionGlobal, dbaccount.UpstreamProtocolExcel, true)
	ordinary := create("ordinary", service.PlatformAnthropic, service.AccountTypeAPIKey, nil, dbaccount.QuotaDimensionGlobal, dbaccount.UpstreamProtocolDefault, false)
	parent2 := create("second-parent", service.PlatformOpenAI, service.AccountTypeOAuth, nil, dbaccount.QuotaDimensionGlobal, dbaccount.UpstreamProtocolDefault, false)
	spark2 := create("second-spark", service.PlatformOpenAI, service.AccountTypeOAuth, &parent2, dbaccount.QuotaDimensionSpark, dbaccount.UpstreamProtocolDefault, false)
	excel2 := create("second-excel", service.PlatformOpenAI, service.AccountTypeOAuth, &parent2, dbaccount.QuotaDimensionGlobal, dbaccount.UpstreamProtocolExcel, false)
	deleted := create("deleted-spark", service.PlatformOpenAI, service.AccountTypeOAuth, &parent, dbaccount.QuotaDimensionSpark, dbaccount.UpstreamProtocolDefault, true)
	_, err = client.Account.UpdateOneID(deleted).SetDeletedAt(time.Now()).Save(ctx)
	require.NoError(t, err)
	groupID := strconv.FormatInt(group.ID, 10)

	for _, tc := range []struct {
		name   string
		filter service.AccountListFilters
		ids    []int64
	}{
		{"all accounts", service.AccountListFilters{}, []int64{parent, spark, excel, ordinary, parent2, spark2, excel2}},
		{"normal accounts", service.AccountListFilters{ShadowType: "none"}, []int64{parent, ordinary, parent2}},
		{"all shadows", service.AccountListFilters{ShadowType: "all"}, []int64{spark, excel, spark2, excel2}},
		{"spark shadows", service.AccountListFilters{ShadowType: "spark"}, []int64{spark, spark2}},
		{"excel shadows", service.AccountListFilters{ShadowType: "excel"}, []int64{excel, excel2}},
		{"combined spark", service.AccountListFilters{ShadowType: "spark", Platform: service.PlatformOpenAI, AccountType: service.AccountTypeOAuth, GroupIDs: groupID}, []int64{spark}},
		{"combined excel exact group", service.AccountListFilters{ShadowType: "excel", Platform: service.PlatformOpenAI, AccountType: service.AccountTypeOAuth, GroupIDs: groupID, GroupExact: true}, []int64{excel}},
		{"exclude group", service.AccountListFilters{ShadowType: "all", GroupExcludeIDs: groupID}, []int64{spark2, excel2}},
		{"ungrouped", service.AccountListFilters{ShadowType: "spark", GroupIDs: "ungrouped"}, []int64{spark2}},
		{"ordinary compatibility", service.AccountListFilters{ShadowType: "none", Platform: service.PlatformAnthropic, AccountType: service.AccountTypeAPIKey, GroupIDs: "ungrouped"}, []int64{ordinary}},
		{"search", service.AccountListFilters{ShadowType: "all", Search: "second"}, []int64{spark2, excel2}},
		{"search id", service.AccountListFilters{ShadowType: "excel", Search: "#" + strconv.FormatInt(excel, 10)}, []int64{excel}},
		{"platform mismatch", service.AccountListFilters{ShadowType: "spark", Platform: service.PlatformAnthropic}, []int64{}},
		{"type mismatch", service.AccountListFilters{ShadowType: "excel", AccountType: service.AccountTypeAPIKey}, []int64{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ids := make([]int64, 0)
			for pageNumber := 1; pageNumber <= len(tc.ids)+1; pageNumber++ {
				accounts, page, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: pageNumber, PageSize: 1, SortBy: "id", SortOrder: "asc"}, tc.filter)
				require.NoError(t, err)
				require.Equal(t, int64(len(tc.ids)), page.Total)
				ids = append(ids, accountIDsFromList(accounts)...)
			}
			require.Equal(t, tc.ids, ids)
			all, err := repo.ListAllWithFilters(ctx, tc.filter)
			require.NoError(t, err)
			require.ElementsMatch(t, tc.ids, accountIDsFromList(all))
			preview, err := repo.PreviewBulkUpdateTargets(ctx, tc.filter)
			require.NoError(t, err)
			require.Equal(t, int64(len(tc.ids)), preview.Count)
			identities := make([]*service.Account, 0, len(all))
			for i := range all {
				identities = append(identities, &all[i])
			}
			require.Equal(t, service.SummarizeBulkAccountCapabilities(identities), preview.Capabilities)
			if tc.filter.ShadowType == "excel" && len(tc.ids) > 0 {
				require.True(t, preview.Capabilities.AllExcel)
				require.True(t, preview.Capabilities.CanEditExcelFastBilling)
			}
			if tc.name == "all accounts" {
				require.True(t, preview.Capabilities.HasExcel)
				require.True(t, preview.Capabilities.HasOtherShadow)
				require.False(t, preview.Capabilities.CanEditProxy)
			}
			targets, err := repo.ResolveBulkUpdateTargets(ctx, tc.filter)
			require.NoError(t, err)
			require.Equal(t, tc.ids, accountIDsFromTargets(targets))
			_, directIDs, missingIDs, err := repo.resolveBatchDeleteTargets(ctx, client, service.AccountBatchDeleteTarget{Filters: &tc.filter}, false)
			require.NoError(t, err)
			require.Equal(t, tc.ids, directIDs)
			require.Empty(t, missingIDs)
			deletePreview, err := repo.PreviewBatchDeleteTargets(ctx, service.AccountBatchDeleteTarget{Filters: &tc.filter})
			require.NoError(t, err)
			require.Equal(t, int64(len(tc.ids)), deletePreview.DirectCount)
			// Parent deletion retains the existing linked-shadow cascade. Shadow-only
			// selectors must not add their parents or sibling shadows.
			if tc.filter.ShadowType == "all" || tc.filter.ShadowType == "spark" || tc.filter.ShadowType == "excel" {
				require.ElementsMatch(t, tc.ids, deletePreview.TargetIDs)
			}
			_, err = client.Account.Update().SetSchedulable(true).Save(ctx)
			require.NoError(t, err)
			schedulable := false
			count, err := repo.BulkUpdateByFilter(ctx, tc.filter, service.AccountBulkUpdate{Schedulable: &schedulable})
			require.NoError(t, err)
			require.Equal(t, int64(len(tc.ids)), count)
			updated, err := client.Account.Query().Where(dbaccount.SchedulableEQ(false)).IDs(ctx)
			require.NoError(t, err)
			require.ElementsMatch(t, tc.ids, updated)
		})
	}
}

func TestAccountRepository_ShadowRefreshTokenFilterTargets(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)
	create := func(name, platform, accountType string, parentID *int64, protocol dbaccount.UpstreamProtocol, credentials map[string]any) int64 {
		t.Helper()
		builder := client.Account.Create().SetName(name).SetPlatform(platform).SetType(accountType).
			SetCredentials(credentials).SetExtra(map[string]any{}).SetSchedulable(true).
			SetNillableParentAccountID(parentID).SetUpstreamProtocol(protocol)
		if parentID != nil && protocol == dbaccount.UpstreamProtocolDefault {
			builder.SetQuotaDimension(dbaccount.QuotaDimensionSpark)
		}
		account, err := builder.Save(ctx)
		require.NoError(t, err)
		return account.ID
	}
	token := map[string]any{"refresh_token": "refresh-value"}
	empty := map[string]any{}
	parent := create("owner-token", service.PlatformOpenAI, service.AccountTypeOAuth, nil, dbaccount.UpstreamProtocolDefault, token)
	parentEmpty := create("owner-empty", service.PlatformOpenAI, service.AccountTypeOAuth, nil, dbaccount.UpstreamProtocolDefault, empty)
	parentWeb := create("owner-web", service.PlatformOpenAI, service.AccountTypeWeb, nil, dbaccount.UpstreamProtocolDefault, token)
	parentDeleted := create("owner-deleted", service.PlatformOpenAI, service.AccountTypeOAuth, nil, dbaccount.UpstreamProtocolDefault, token)
	parentWrongPlatform := create("owner-other-platform", service.PlatformAnthropic, service.AccountTypeOAuth, nil, dbaccount.UpstreamProtocolDefault, token)
	parentWrongType := create("owner-api-key", service.PlatformOpenAI, service.AccountTypeAPIKey, nil, dbaccount.UpstreamProtocolDefault, token)
	_, err := client.Account.UpdateOneID(parentDeleted).SetDeletedAt(time.Now()).Save(ctx)
	require.NoError(t, err)
	// Scheduling and inference rate limits do not change credential presence.
	_, err = client.Account.UpdateOneID(parent).SetSchedulable(false).SetStatus(service.StatusDisabled).
		SetRateLimitResetAt(time.Now().Add(time.Hour)).Save(ctx)
	require.NoError(t, err)
	var yes, no []int64
	add := func(name, platform, accountType string, parentID *int64, protocol dbaccount.UpstreamProtocol, credentials map[string]any, present bool) int64 {
		id := create("refresh-target-"+name, platform, accountType, parentID, protocol, credentials)
		if present {
			yes = append(yes, id)
		} else {
			no = append(no, id)
		}
		return id
	}
	excel := add("excel-owner-token", service.PlatformOpenAI, service.AccountTypeOAuth, &parent, dbaccount.UpstreamProtocolExcel, empty, true)
	add("spark-owner-token", service.PlatformOpenAI, service.AccountTypeOAuth, &parent, dbaccount.UpstreamProtocolDefault, empty, true)
	add("excel-residual", service.PlatformOpenAI, service.AccountTypeOAuth, &parentEmpty, dbaccount.UpstreamProtocolExcel, token, false)
	add("spark-residual", service.PlatformOpenAI, service.AccountTypeOAuth, &parentEmpty, dbaccount.UpstreamProtocolDefault, token, false)
	add("excel-web-owner", service.PlatformOpenAI, service.AccountTypeOAuth, &parentWeb, dbaccount.UpstreamProtocolExcel, empty, true)
	add("spark-web-owner", service.PlatformOpenAI, service.AccountTypeOAuth, &parentWeb, dbaccount.UpstreamProtocolDefault, token, false)
	add("deleted-owner", service.PlatformOpenAI, service.AccountTypeOAuth, &parentDeleted, dbaccount.UpstreamProtocolExcel, token, false)
	add("nested-shadow", service.PlatformOpenAI, service.AccountTypeOAuth, &excel, dbaccount.UpstreamProtocolExcel, token, false)
	add("wrong-owner-platform", service.PlatformOpenAI, service.AccountTypeOAuth, &parentWrongPlatform, dbaccount.UpstreamProtocolExcel, token, false)
	add("wrong-owner-type", service.PlatformOpenAI, service.AccountTypeOAuth, &parentWrongType, dbaccount.UpstreamProtocolExcel, token, false)
	add("wrong-child-platform", service.PlatformAnthropic, service.AccountTypeOAuth, &parent, dbaccount.UpstreamProtocolExcel, token, false)
	add("wrong-child-type", service.PlatformOpenAI, service.AccountTypeAPIKey, &parent, dbaccount.UpstreamProtocolExcel, token, false)
	add("web-child", service.PlatformOpenAI, service.AccountTypeWeb, &parent, dbaccount.UpstreamProtocolExcel, token, false)
	excelSpark := add("excel-spark-dimension", service.PlatformOpenAI, service.AccountTypeOAuth, &parent, dbaccount.UpstreamProtocolExcel, token, false)
	_, err = client.Account.UpdateOneID(excelSpark).SetQuotaDimension(dbaccount.QuotaDimensionSpark).Save(ctx)
	require.NoError(t, err)
	defaultGlobal := add("default-global-dimension", service.PlatformOpenAI, service.AccountTypeOAuth, &parent, dbaccount.UpstreamProtocolDefault, token, false)
	_, err = client.Account.UpdateOneID(defaultGlobal).SetQuotaDimension(dbaccount.QuotaDimensionGlobal).Save(ctx)
	require.NoError(t, err)
	add("ordinary-token", service.PlatformAnthropic, service.AccountTypeOAuth, nil, dbaccount.UpstreamProtocolDefault, token, true)
	add("ordinary-empty", service.PlatformOpenAI, service.AccountTypeOAuth, nil, dbaccount.UpstreamProtocolDefault, empty, false)
	add("ordinary-empty-string", service.PlatformOpenAI, service.AccountTypeOAuth, nil, dbaccount.UpstreamProtocolDefault, map[string]any{"refresh_token": ""}, false)
	siwcWithToken := add("siwc-local-token", service.PlatformOpenAI, service.AccountTypeOAuth, &parentEmpty, dbaccount.UpstreamProtocolSiwc,
		map[string]any{"oauth_flow": "\u2002SiWC\t", "refresh_token": "child-refresh"}, true)
	siwcWithoutToken := add("siwc-no-local-token", service.PlatformOpenAI, service.AccountTypeOAuth, &parent, dbaccount.UpstreamProtocolSiwc,
		map[string]any{"oauth_flow": "siwc"}, false)
	siwcNullToken := add("siwc-null-local-token", service.PlatformOpenAI, service.AccountTypeOAuth, &parentWeb, dbaccount.UpstreamProtocolSiwc,
		map[string]any{"oauth_flow": "siwc", "refresh_token": nil}, false)
	add("siwc-missing-flow", service.PlatformOpenAI, service.AccountTypeOAuth, &parent, dbaccount.UpstreamProtocolSiwc, token, false)
	shadows, err := repo.ListAllWithFilters(ctx, service.AccountListFilters{ShadowType: service.UpstreamProtocolSIWC})
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{siwcWithToken, siwcWithoutToken, siwcNullToken}, accountIDsFromList(shadows))
	// This isolated in-memory fixture also covers historical dangling references.
	_, err = client.ExecContext(ctx, "PRAGMA foreign_keys = OFF")
	require.NoError(t, err)
	missingID := int64(999999)
	add("missing-owner", service.PlatformOpenAI, service.AccountTypeOAuth, &missingID, dbaccount.UpstreamProtocolExcel, token, false)
	_, err = client.ExecContext(ctx, "PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	for _, value := range []string{"yes", "true", "1", "no", "false", "0"} {
		t.Run(value, func(t *testing.T) {
			expected := no
			if value == "yes" || value == "true" || value == "1" {
				expected = yes
			}
			filter := service.AccountListFilters{Search: "refresh-target-", HasRefreshToken: value}
			var ids []int64
			for pageNumber := 1; pageNumber <= len(expected)+1; pageNumber++ {
				accounts, page, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: pageNumber, PageSize: 1, SortBy: "id", SortOrder: "asc"}, filter)
				require.NoError(t, err)
				require.Equal(t, int64(len(expected)), page.Total)
				ids = append(ids, accountIDsFromList(accounts)...)
			}
			require.Equal(t, expected, ids)
			all, err := repo.ListAllWithFilters(ctx, filter)
			require.NoError(t, err)
			require.ElementsMatch(t, expected, accountIDsFromList(all))
			preview, err := repo.PreviewBulkUpdateTargets(ctx, filter)
			require.NoError(t, err)
			require.Equal(t, int64(len(expected)), preview.Count)
			targets, err := repo.ResolveBulkUpdateTargets(ctx, filter)
			require.NoError(t, err)
			require.Equal(t, expected, accountIDsFromTargets(targets))
			_, directIDs, missingIDs, err := repo.resolveBatchDeleteTargets(ctx, client, service.AccountBatchDeleteTarget{Filters: &filter}, false)
			require.NoError(t, err)
			require.ElementsMatch(t, expected, directIDs)
			require.Empty(t, missingIDs)
			_, err = client.Account.Update().Where(dbaccount.NameHasPrefix("refresh-target-")).SetSchedulable(true).Save(ctx)
			require.NoError(t, err)
			schedulable := false
			count, err := repo.BulkUpdateByFilter(ctx, filter, service.AccountBulkUpdate{Schedulable: &schedulable})
			require.NoError(t, err)
			require.Equal(t, int64(len(expected)), count)
			updated, err := client.Account.Query().Where(dbaccount.NameHasPrefix("refresh-target-"), dbaccount.SchedulableEQ(false)).IDs(ctx)
			require.NoError(t, err)
			require.ElementsMatch(t, expected, updated)
		})
	}
}

func TestAccountRepository_SIWCPlanAndPrivacyFiltersUseParent(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)
	parent, err := client.Account.Create().SetName("web-parent").SetPlatform(service.PlatformOpenAI).SetType(service.AccountTypeWeb).
		SetCredentials(map[string]any{"chatgpt_plan_type": "plus"}).SetExtra(map[string]any{"privacy_mode": "training_off"}).Save(ctx)
	require.NoError(t, err)
	for _, protocol := range []dbaccount.UpstreamProtocol{dbaccount.UpstreamProtocolExcel, dbaccount.UpstreamProtocolSiwc} {
		credentials := map[string]any{"plan_type": "free"}
		if protocol == dbaccount.UpstreamProtocolSiwc {
			credentials["oauth_flow"] = "SiWC"
		}
		_, err := client.Account.Create().SetName("child-" + string(protocol)).SetPlatform(service.PlatformOpenAI).SetType(service.AccountTypeOAuth).
			SetParentAccountID(parent.ID).SetUpstreamProtocol(protocol).SetCredentials(credentials).SetExtra(map[string]any{"privacy_mode": "training_on"}).Save(ctx)
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		filter service.AccountListFilters
		want   string
	}{
		{service.AccountListFilters{Search: "child-", OpenAIPlanType: "plus"}, "child-siwc"},
		{service.AccountListFilters{Search: "child-", OpenAIPlanType: "free"}, "child-excel"},
		{service.AccountListFilters{Search: "child-", PrivacyMode: "training_off"}, "child-siwc"},
		{service.AccountListFilters{Search: "child-", PrivacyMode: "training_on"}, "child-excel"},
	} {
		rows, err := repo.ListAllWithFilters(ctx, tc.filter)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, tc.want, rows[0].Name)
	}
	_, err = client.Account.UpdateOneID(parent.ID).SetExtra(map[string]any{"privacy_mode": nil}).Save(ctx)
	require.NoError(t, err)
	rows, err := repo.ListAllWithFilters(ctx, service.AccountListFilters{Search: "child-", PrivacyMode: service.AccountPrivacyModeUnsetFilter})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "child-siwc", rows[0].Name)
}

func TestAccountRefreshTokenFilterOwnerSQL(t *testing.T) {
	for _, dialectName := range []string{dialect.Postgres, dialect.SQLite} {
		for _, value := range []string{"yes", "no"} {
			t.Run(dialectName+"/"+value, func(t *testing.T) {
				query, args := accountFilterSQL(t, dialectName, service.AccountListFilters{HasRefreshToken: value})
				require.Contains(t, query, "EXISTS (SELECT")
				require.Contains(t, query, "credential_parent")
				require.Contains(t, query, "deleted_at")
				require.Contains(t, query, "parent_account_id")
				require.NotContains(t, query, "rate_limit_reset_at")
				require.NotContains(t, query, "schedulable")
				require.Contains(t, args, service.AccountTypeWeb)
			})
		}
	}
}

func TestAccountRepository_PreviewLongContextParentAndShadows(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)
	parent, err := client.Account.Create().SetName("long-context-parent").SetPlatform(service.PlatformOpenAI).SetType(service.AccountTypeOAuth).SetCredentials(map[string]any{}).Save(ctx)
	require.NoError(t, err)
	shadow, err := client.Account.Create().SetName("long-context-shadow").SetPlatform(service.PlatformOpenAI).SetType(service.AccountTypeOAuth).SetParentAccountID(parent.ID).SetQuotaDimension(dbaccount.QuotaDimensionSpark).SetCredentials(map[string]any{}).Save(ctx)
	require.NoError(t, err)
	filter := service.AccountBulkFilter{Search: "long-context"}
	for _, quota := range []dbaccount.QuotaDimension{dbaccount.QuotaDimensionSpark, dbaccount.QuotaDimensionGlobal} {
		_, err := client.Account.UpdateOneID(shadow.ID).SetQuotaDimension(quota).Save(ctx)
		require.NoError(t, err)
		preview, err := repo.PreviewBulkUpdateTargets(ctx, filter)
		require.NoError(t, err)
		require.Equal(t, int64(2), preview.Count)
		require.True(t, preview.Capabilities.CanEditLongContext)
		require.True(t, preview.Capabilities.HasOtherShadow)
		require.False(t, preview.Capabilities.HasExcel)
	}
	shadowOnly, err := repo.PreviewBulkUpdateTargets(ctx, service.AccountBulkFilter{ShadowType: "all"})
	require.NoError(t, err)
	require.False(t, shadowOnly.Capabilities.CanEditLongContext)
	_, err = client.Account.UpdateOneID(shadow.ID).SetUpstreamProtocol(dbaccount.UpstreamProtocolExcel).Save(ctx)
	require.NoError(t, err)
	preview, err := repo.PreviewBulkUpdateTargets(ctx, filter)
	require.NoError(t, err)
	require.False(t, preview.Capabilities.CanEditLongContext)
	require.True(t, preview.Capabilities.HasExcel)
}

func TestAccountRepository_ShadowTypeInvalidFilter(t *testing.T) {
	ctx := context.Background()
	client := newSecuritySecretTestClient(t)
	repo := newAccountRepositoryWithSQL(client, nil, nil)
	for _, value := range []string{"unknown", "SPARK", " spark ", " "} {
		filter := service.AccountListFilters{ShadowType: value}
		_, _, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 10}, filter)
		require.Error(t, err)
		_, err = repo.ListAllWithFilters(ctx, filter)
		require.Error(t, err)
		_, err = repo.PreviewBulkUpdateTargets(ctx, filter)
		require.Error(t, err)
		_, err = repo.ResolveBulkUpdateTargets(ctx, filter)
		require.Error(t, err)
		_, err = repo.PreviewBatchDeleteTargets(ctx, service.AccountBatchDeleteTarget{Filters: &filter})
		require.Error(t, err)
		schedulable := false
		_, err = repo.BulkUpdateByFilter(ctx, filter, service.AccountBulkUpdate{Schedulable: &schedulable})
		require.Error(t, err)
	}
}

func TestAccountShadowTypeFilterCanonicalSQL(t *testing.T) {
	for _, dialectName := range []string{dialect.Postgres, dialect.SQLite} {
		for _, value := range []string{"", "none", "all", "spark", "excel"} {
			t.Run(dialectName+"/"+value, func(t *testing.T) {
				query, args := accountFilterSQL(t, dialectName, service.AccountListFilters{ShadowType: value})
				switch value {
				case "":
					require.NotContains(t, query, "parent_account_id")
					require.Empty(t, args)
				case "none":
					require.Contains(t, query, "IS NULL")
				case "all":
					require.Contains(t, query, "IS NOT NULL")
					require.Empty(t, args)
				case "spark":
					require.Contains(t, query, "IS NOT NULL")
					require.Contains(t, query, "quota_dimension")
					require.Contains(t, query, "upstream_protocol")
					require.Equal(t, []any{dbaccount.QuotaDimensionSpark, dbaccount.UpstreamProtocolDefault}, args)
				case "excel":
					require.Contains(t, query, "IS NOT NULL")
					require.NotContains(t, query, "quota_dimension")
					require.Equal(t, []any{dbaccount.UpstreamProtocolExcel}, args)
				}
			})
		}
	}
}
