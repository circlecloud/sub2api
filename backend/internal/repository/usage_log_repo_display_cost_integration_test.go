//go:build integration

package repository

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountStatsDisplayCostSemanticsAndHistory(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()
	repo := newUsageLogRepositoryWithSQL(client, tx)

	user := mustCreateUser(t, client, &service.User{Email: "account-display-cost@test.com"})
	apiKey := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-account-display-cost", Name: "display-cost"})
	account := mustCreateAccount(t, client, &service.Account{Name: "account-display-cost"})

	createGroup := func(name, extra string) *service.Group {
		group := mustCreateGroup(t, client, &service.Group{
			Name:             name,
			SubscriptionType: service.SubscriptionTypeSubscription,
			RateMultiplier:   1,
		})
		if extra != "" {
			_, err := tx.ExecContext(ctx, `UPDATE groups SET extra = $1::jsonb WHERE id = $2`, extra, group.ID)
			require.NoError(t, err)
		}
		return group
	}

	normal := createGroup("display-cost-normal", `{"subscription":{"actual_cost_multiplier":1.5}}`)
	zero := createGroup("display-cost-zero", `{"subscription":{"actual_cost_multiplier":0}}`)
	missingMultiplier := createGroup("display-cost-missing", `{"subscription":{"reset_type":"request"}}`)
	stringMultiplier := createGroup("display-cost-string", `{"subscription":{"actual_cost_multiplier":"1.5"}}`)
	negativeMultiplier := createGroup("display-cost-negative", `{"subscription":{"actual_cost_multiplier":-1}}`)
	hugeMultiplier := createGroup("display-cost-huge", `{"subscription":{"actual_cost_multiplier":`+strings.Repeat("9", 101)+`}}`)
	deletedGroup := createGroup("display-cost-deleted", `{"subscription":{"actual_cost_multiplier":9}}`)
	subscriptionIDs := make(map[int64]*int64)
	for _, group := range []*service.Group{normal, zero, missingMultiplier, stringMultiplier, negativeMultiplier, hugeMultiplier, deletedGroup} {
		sub := mustCreateSubscription(t, client, &service.UserSubscription{UserID: user.ID, GroupID: group.ID})
		subscriptionIDs[group.ID] = &sub.ID
	}

	deletedAt := time.Now()
	_, err := client.Group.UpdateOneID(deletedGroup.ID).
		SetDeletedAt(deletedAt).
		Save(mixins.SkipSoftDelete(ctx))
	require.NoError(t, err)

	subscriptionID := *subscriptionIDs[normal.ID]
	now := time.Now().UTC()
	accountStatsCost := 1.0
	accountRateMultiplier := 2.0
	missingGroupID := deletedGroup.ID + 1_000_000
	cases := []struct {
		name           string
		billingType    int8
		groupID        *int64
		subscriptionID *int64
		totalCost      float64
		actualCost     float64
		orphanGroupID  *int64
	}{
		{"subscription multiplier", service.BillingTypeSubscription, &normal.ID, &subscriptionID, 2, 10, nil},
		{"zero multiplier", service.BillingTypeSubscription, &zero.ID, subscriptionIDs[zero.ID], 4, 11, nil},
		{"balance ignores multiplier", service.BillingTypeBalance, &normal.ID, nil, 6, 12, nil},
		{"subscription without subscription id", service.BillingTypeSubscription, &normal.ID, nil, 8, 13, nil},
		{"subscription without group", service.BillingTypeSubscription, nil, nil, 10, 14, nil},
		{"soft deleted group", service.BillingTypeSubscription, &deletedGroup.ID, subscriptionIDs[deletedGroup.ID], 12, 15, nil},
		{"missing multiplier", service.BillingTypeSubscription, &missingMultiplier.ID, subscriptionIDs[missingMultiplier.ID], 14, 16, nil},
		{"non number multiplier", service.BillingTypeSubscription, &stringMultiplier.ID, subscriptionIDs[stringMultiplier.ID], 16, 17, nil},
		{"negative multiplier", service.BillingTypeSubscription, &negativeMultiplier.ID, subscriptionIDs[negativeMultiplier.ID], 18, 18, nil},
		{"oversized multiplier", service.BillingTypeSubscription, &hugeMultiplier.ID, subscriptionIDs[hugeMultiplier.ID], 20, 19, nil},
		{"missing group", service.BillingTypeSubscription, nil, nil, 22, 20, &missingGroupID},
	}
	for i, tc := range cases {
		requestID := fmt.Sprintf("account-display-cost-%02d", i)
		log := &service.UsageLog{
			UserID:                user.ID,
			APIKeyID:              apiKey.ID,
			AccountID:             account.ID,
			RequestID:             requestID,
			Model:                 "claude-display-cost",
			GroupID:               tc.groupID,
			SubscriptionID:        tc.subscriptionID,
			InputTokens:           i + 1,
			TotalCost:             tc.totalCost,
			ActualCost:            tc.actualCost,
			AccountStatsCost:      &accountStatsCost,
			AccountRateMultiplier: &accountRateMultiplier,
			BillingType:           tc.billingType,
			CreatedAt:             now,
		}
		created, createErr := repo.Create(ctx, log)
		require.NoError(t, createErr, tc.name)
		require.True(t, created, tc.name)
		if tc.orphanGroupID != nil {
			_, createErr = tx.ExecContext(ctx, `SET LOCAL session_replication_role = replica`)
			require.NoError(t, createErr, tc.name)
			_, createErr = tx.ExecContext(ctx, `UPDATE usage_logs SET group_id = $1 WHERE request_id = $2`, *tc.orphanGroupID, requestID)
			require.NoError(t, createErr, tc.name)
			_, createErr = tx.ExecContext(ctx, `SET LOCAL session_replication_role = origin`)
			require.NoError(t, createErr, tc.name)
		}
	}

	assertAllEntrypoints := func(expectedUserCost, expectedNormalGroupUserCost float64) {
		t.Helper()
		start := now.Add(-time.Hour)
		end := now.Add(time.Hour)

		today, statsErr := repo.GetAccountTodayStats(ctx, account.ID)
		require.NoError(t, statsErr)
		require.InDelta(t, expectedUserCost, today.UserCost, 1e-9)
		require.InDelta(t, 22, today.Cost, 1e-9)
		require.InDelta(t, 132, today.StandardCost, 1e-9)

		window, statsErr := repo.GetAccountWindowStats(ctx, account.ID, start)
		require.NoError(t, statsErr)
		require.InDelta(t, expectedUserCost, window.UserCost, 1e-9)
		require.InDelta(t, today.Cost, window.Cost, 1e-9)
		require.InDelta(t, today.StandardCost, window.StandardCost, 1e-9)

		batch, statsErr := repo.GetAccountWindowStatsBatch(ctx, []int64{account.ID}, start)
		require.NoError(t, statsErr)
		require.InDelta(t, expectedUserCost, batch[account.ID].UserCost, 1e-9)
		require.InDelta(t, today.Cost, batch[account.ID].Cost, 1e-9)
		require.InDelta(t, today.StandardCost, batch[account.ID].StandardCost, 1e-9)

		aggregated, statsErr := repo.GetAccountStatsAggregated(ctx, account.ID, start, end)
		require.NoError(t, statsErr)
		require.InDelta(t, expectedUserCost, aggregated.TotalActualCost, 1e-9)
		require.InDelta(t, 132, aggregated.TotalCost, 1e-9)
		require.Equal(t, int64(len(cases)), aggregated.TotalRequests)

		usage, statsErr := repo.GetAccountUsageStats(ctx, account.ID, start, end)
		require.NoError(t, statsErr)
		require.Len(t, usage.History, 1)
		require.InDelta(t, expectedUserCost, usage.History[0].UserCost, 1e-9)
		require.InDelta(t, 22, usage.History[0].ActualCost, 1e-9)
		require.InDelta(t, 132, usage.History[0].Cost, 1e-9)
		require.InDelta(t, expectedUserCost, usage.Summary.TotalUserCost, 1e-9)
		require.InDelta(t, 22, usage.Summary.TotalCost, 1e-9)
		require.InDelta(t, 132, usage.Summary.TotalStandardCost, 1e-9)
		require.Len(t, usage.Groups, 7)
		require.Equal(t, int64(0), usage.Groups[0].GroupID)
		require.Empty(t, usage.Groups[0].GroupName)
		require.Equal(t, int64(3), usage.Groups[0].Requests)
		require.Equal(t, int64(22), usage.Groups[0].TotalTokens)
		require.InDelta(t, 44, usage.Groups[0].Cost, 1e-9)
		require.InDelta(t, 49, usage.Groups[0].ActualCost, 1e-9)
		require.InDelta(t, 6, usage.Groups[0].AccountCost, 1e-9)

		groupsByID := make(map[int64]usagestats.GroupStat, len(usage.Groups))
		for _, group := range usage.Groups {
			groupsByID[group.GroupID] = group
		}
		normalStat := groupsByID[normal.ID]
		require.Equal(t, int64(3), normalStat.Requests)
		require.Equal(t, int64(8), normalStat.TotalTokens)
		require.InDelta(t, 16, normalStat.Cost, 1e-9)
		require.InDelta(t, expectedNormalGroupUserCost, normalStat.ActualCost, 1e-9)
		require.InDelta(t, 6, normalStat.AccountCost, 1e-9)
		require.Zero(t, groupsByID[zero.ID].ActualCost)
		require.InDelta(t, 16, groupsByID[missingMultiplier.ID].ActualCost, 1e-9)
		require.InDelta(t, 17, groupsByID[stringMultiplier.ID].ActualCost, 1e-9)
		require.InDelta(t, 18, groupsByID[negativeMultiplier.ID].ActualCost, 1e-9)
		require.InDelta(t, 19, groupsByID[hugeMultiplier.ID].ActualCost, 1e-9)
		require.NotContains(t, groupsByID, deletedGroup.ID)
		require.NotContains(t, groupsByID, missingGroupID)
	}

	assertAllEntrypoints(146, 27)

	_, err = tx.ExecContext(ctx, `UPDATE groups SET extra = $1::jsonb WHERE id = $2`, `{"subscription":{"actual_cost_multiplier":2}}`, normal.ID)
	require.NoError(t, err)
	assertAllEntrypoints(151, 32)
}

func TestAccountUsageStatsApplicationTimezone(t *testing.T) {
	// These tests mutate the application timezone and must not run in parallel.
	originalTimezone := timezone.Name()
	t.Cleanup(func() { require.NoError(t, timezone.Init(originalTimezone)) })
	require.NoError(t, timezone.Init("Asia/Shanghai"))
	ctx := context.Background()
	tx := testEntTx(t)
	_, err := tx.ExecContext(ctx, `SET LOCAL TIME ZONE 'UTC'`)
	require.NoError(t, err)
	client := tx.Client()
	repo := newUsageLogRepositoryWithSQL(client, tx)
	user := mustCreateUser(t, client, &service.User{Email: "timezone-display@test.com"})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-timezone-display", Name: "timezone"})
	account := mustCreateAccount(t, client, &service.Account{Name: "timezone-display"})
	group := mustCreateGroup(t, client, &service.Group{Name: "timezone-zero", RateMultiplier: 1})
	_, err = tx.ExecContext(ctx, `UPDATE groups SET extra = '{"subscription":{"actual_cost_multiplier":0}}'::jsonb WHERE id = $1`, group.ID)
	require.NoError(t, err)
	today := timezone.Today()
	start, end := today.AddDate(0, 0, -1), today.AddDate(0, 0, 1)
	// Include range boundaries and both sides of the application midnight.
	for i, at := range []time.Time{start.Add(-time.Second), today.Add(-time.Second), today, today.Add(time.Second), end} {
		accountCost, rate := 2.0, 2.0
		created, createErr := repo.Create(ctx, &service.UsageLog{
			UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, GroupID: &group.ID,
			RequestID: fmt.Sprintf("timezone-display-%d", i), Model: "timezone-model",
			InputTokens: 5, OutputTokens: 3, TotalCost: 10, ActualCost: 8,
			AccountStatsCost: &accountCost, AccountRateMultiplier: &rate,
			BillingType: service.BillingTypeSubscription, CreatedAt: at,
		})
		require.NoError(t, createErr)
		require.True(t, created)
	}
	stats, err := repo.GetAccountUsageStats(ctx, account.ID, start, end)
	require.NoError(t, err)
	require.Len(t, stats.History, 2)
	for i, wantRequests := range []int64{1, 2} {
		history := stats.History[i]
		require.Equal(t, start.AddDate(0, 0, i).Format("2006-01-02"), history.Date)
		require.Equal(t, wantRequests, history.Requests)
		require.Equal(t, wantRequests*8, history.Tokens)
		require.InDelta(t, float64(wantRequests)*10, history.Cost, 1e-9)
		require.InDelta(t, float64(wantRequests)*4, history.ActualCost, 1e-9)
		require.Zero(t, history.UserCost)
	}
	require.NotNil(t, stats.Summary.Today)
	require.Equal(t, today.Format("2006-01-02"), stats.Summary.Today.Date)
	require.Equal(t, int64(2), stats.Summary.Today.Requests)
	require.Equal(t, int64(16), stats.Summary.Today.Tokens)
	require.InDelta(t, 8, stats.Summary.Today.Cost, 1e-9)
	require.Zero(t, stats.Summary.Today.UserCost)
	require.Equal(t, int64(3), stats.Summary.TotalRequests)
	require.Zero(t, stats.Summary.TotalUserCost)
	aggregated, err := repo.GetAccountStatsAggregated(ctx, account.ID, today, end)
	require.NoError(t, err)
	require.Equal(t, int64(2), aggregated.TotalRequests)
	require.Zero(t, aggregated.TotalActualCost)
}

func TestGroupStatsWithFiltersDisplayCost(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()
	repo := newUsageLogRepositoryWithSQL(client, tx)
	user := mustCreateUser(t, client, &service.User{Email: "group-display-cost@test.com"})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-group-display-cost", Name: "group-display"})
	account := mustCreateAccount(t, client, &service.Account{Name: "group-display-cost"})
	start := time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	cases := []struct {
		name        string
		extra       string
		billingType int8
		wantCost    float64
	}{
		{"zero", `{"subscription":{"actual_cost_multiplier":0}}`, service.BillingTypeSubscription, 0},
		{"nonzero", `{"subscription":{"actual_cost_multiplier":0.3}}`, service.BillingTypeSubscription, 3},
		{"missing", `{}`, service.BillingTypeSubscription, 8},
		{"string", `{"subscription":{"actual_cost_multiplier":"0"}}`, service.BillingTypeSubscription, 8},
		{"negative", `{"subscription":{"actual_cost_multiplier":-1}}`, service.BillingTypeSubscription, 8},
		{"oversized", `{"subscription":{"actual_cost_multiplier":` + strings.Repeat("9", 101) + `}}`, service.BillingTypeSubscription, 8},
		{"balance zero", `{"subscription":{"actual_cost_multiplier":0}}`, service.BillingTypeBalance, 8},
		{"balance nonzero", `{"subscription":{"actual_cost_multiplier":0.3}}`, service.BillingTypeBalance, 8},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			group := mustCreateGroup(t, client, &service.Group{Name: "group-display-" + tc.name, RateMultiplier: 1})
			_, err := tx.ExecContext(ctx, `UPDATE groups SET extra = $1::jsonb WHERE id = $2`, tc.extra, group.ID)
			require.NoError(t, err)
			accountStatsCost, rate := 2.0, 2.0
			for j, createdAt := range []time.Time{start, end} {
				created, err := repo.Create(ctx, &service.UsageLog{
					UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, GroupID: &group.ID,
					RequestID: fmt.Sprintf("group-display-%d-%d", i, j), Model: "group-display-model",
					InputTokens: 5, OutputTokens: 3, TotalCost: 10, ActualCost: 8,
					AccountStatsCost: &accountStatsCost, AccountRateMultiplier: &rate,
					BillingType: tc.billingType, CreatedAt: createdAt,
				})
				require.NoError(t, err)
				require.True(t, created)
			}
			stats, err := repo.GetGroupStatsWithFilters(ctx, start, end, user.ID, key.ID, account.ID, group.ID, nil, nil, &tc.billingType)
			require.NoError(t, err)
			require.Len(t, stats, 1)
			require.Equal(t, group.ID, stats[0].GroupID)
			require.Equal(t, group.Name, stats[0].GroupName)
			require.Equal(t, int64(1), stats[0].Requests) // Inclusive start, exclusive end.
			require.Equal(t, int64(8), stats[0].TotalTokens)
			require.InDelta(t, 8, stats[0].ActualCost, 1e-9) // Legacy/default queries remain raw.
			require.InDelta(t, 10, stats[0].Cost, 1e-9)
			require.InDelta(t, 4, stats[0].AccountCost, 1e-9)

			checkUsagePage := func(want float64) {
				for _, admin := range []bool{false, true} {
					filters := usagestats.UsageLogFilters{AdminDisplayCost: admin, UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, GroupID: group.ID, StartTime: &start, EndTime: &end}
					expected := 8.0
					if admin {
						expected = want
					}
					groups, err := repo.GetGroupStatsWithUsageFilters(ctx, start, end, filters)
					require.NoError(t, err)
					require.Len(t, groups, 1)
					require.InDelta(t, expected, groups[0].ActualCost, 1e-9)
					// API-key drilldown must use the same pricing as the parent group.
					parentFilters := filters
					parentFilters.APIKeyID = 0
					parentGroups, err := repo.GetGroupStatsWithUsageFilters(ctx, start, end, parentFilters)
					require.NoError(t, err)
					require.Equal(t, groups, parentGroups)
					cards, err := repo.GetStatsWithFilters(ctx, filters)
					require.NoError(t, err)
					require.Equal(t, int64(1), cards.TotalRequests)
					require.InDelta(t, expected, cards.TotalActualCost, 1e-9)
					require.InDelta(t, 10, cards.TotalCost, 1e-9)
					require.InDelta(t, 4, *cards.TotalAccountCost, 1e-9)
					for _, endpoints := range [][]usagestats.EndpointStat{cards.Endpoints, cards.UpstreamEndpoints, cards.EndpointPaths} {
						require.Len(t, endpoints, 1)
						require.InDelta(t, expected, endpoints[0].ActualCost, 1e-9)
					}
					ranking, err := repo.GetUserBreakdownStats(ctx, start, end, usagestats.UserBreakdownDimension{AdminDisplayCost: admin, GroupID: group.ID}, 10)
					require.NoError(t, err)
					require.Len(t, ranking, 1)
					require.InDelta(t, expected, ranking[0].ActualCost, 1e-9)
					trend, err := repo.GetUsageTrendWithUsageFilters(ctx, start, end, "day", filters)
					require.NoError(t, err)
					require.Len(t, trend, 1)
					require.InDelta(t, expected, trend[0].ActualCost, 1e-9)
					for _, source := range []string{"requested", "upstream", "mapping"} {
						models, err := repo.GetModelStatsWithUsageFiltersBySource(ctx, start, end, filters, source)
						require.NoError(t, err)
						require.Len(t, models, 1)
						require.InDelta(t, expected, models[0].ActualCost, 1e-9)
						require.InDelta(t, 4, models[0].AccountCost, 1e-9)
					}
				}
			}
			checkUsagePage(tc.wantCost)
			_, err = tx.ExecContext(ctx, `UPDATE groups SET deleted_at = NOW() WHERE id = $1`, group.ID)
			checkUsagePage(8)
			require.NoError(t, err)
			stats, err = repo.GetGroupStatsWithFilters(ctx, start, end, user.ID, key.ID, account.ID, group.ID, nil, nil, &tc.billingType)
			require.NoError(t, err)
			require.Len(t, stats, 1)
			require.Equal(t, group.ID, stats[0].GroupID) // Preserve the historical log's group ID.
			require.Equal(t, group.Name, stats[0].GroupName)
			require.Equal(t, int64(1), stats[0].Requests)
			require.Equal(t, int64(8), stats[0].TotalTokens)
			require.InDelta(t, 8, stats[0].ActualCost, 1e-9)
			require.InDelta(t, 10, stats[0].Cost, 1e-9)
			require.InDelta(t, 4, stats[0].AccountCost, 1e-9)
		})
	}
}

func TestUserBreakdownAccountDisplayCost(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()
	repo := newUsageLogRepositoryWithSQL(client, tx)
	group := mustCreateGroup(t, client, &service.Group{Name: "breakdown-display", RateMultiplier: 1})
	_, err := tx.ExecContext(ctx, `UPDATE groups SET extra = '{"subscription":{"actual_cost_multiplier":0.3}}'::jsonb WHERE id = $1`, group.ID)
	require.NoError(t, err)
	account := mustCreateAccount(t, client, &service.Account{Name: "breakdown-current"})
	otherAccount := mustCreateAccount(t, client, &service.Account{Name: "breakdown-other"})
	start := time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	var userIDs []int64
	for i, accountID := range []int64{account.ID, account.ID, otherAccount.ID} {
		user := mustCreateUser(t, client, &service.User{Email: fmt.Sprintf("breakdown-display-%d@test.com", i)})
		userIDs = append(userIDs, user.ID)
		key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: fmt.Sprintf("sk-breakdown-display-%d", i), Name: "breakdown"})
		billingType := service.BillingTypeSubscription
		actualCost := 8.0
		if i == 1 {
			billingType = service.BillingTypeBalance
			actualCost = 5
		}
		accountStatsCost, rate := 2.0, 2.0
		for j, createdAt := range []time.Time{start, end} {
			created, createErr := repo.Create(ctx, &service.UsageLog{UserID: user.ID, APIKeyID: key.ID, AccountID: accountID, GroupID: &group.ID, RequestID: fmt.Sprintf("breakdown-display-%d-%d", i, j), Model: "breakdown-model", TotalCost: 10, ActualCost: actualCost, AccountStatsCost: &accountStatsCost, AccountRateMultiplier: &rate, BillingType: billingType, CreatedAt: createdAt})
			require.NoError(t, createErr)
			require.True(t, created)
		}
	}
	dim := usagestats.UserBreakdownDimension{AccountID: account.ID, GroupID: group.ID, Model: "breakdown-model", CostScope: "account"}
	users, err := repo.GetUserBreakdownStats(ctx, start, end, dim, 50)
	require.NoError(t, err)
	require.Len(t, users, 2)
	require.Equal(t, userIDs[1], users[0].UserID) // Display cost sorting differs from logged cost.
	require.Equal(t, userIDs[0], users[1].UserID)
	require.InDelta(t, 5, users[0].ActualCost, 1e-9)
	require.InDelta(t, 3, users[1].ActualCost, 1e-9)
	for _, user := range users {
		require.Equal(t, int64(1), user.Requests) // Inclusive start, exclusive end.
		require.InDelta(t, 10, user.Cost, 1e-9)
		require.InDelta(t, 4, user.AccountCost, 1e-9)
	}
	usage, err := repo.GetAccountUsageStats(ctx, account.ID, start, end)
	require.NoError(t, err)
	require.Len(t, usage.Groups, 1)
	require.InDelta(t, usage.Groups[0].ActualCost, users[0].ActualCost+users[1].ActualCost, 1e-9)
	dim.CostScope = ""
	logged, err := repo.GetUserBreakdownStats(ctx, start, end, dim, 50)
	require.NoError(t, err)
	require.Len(t, logged, 2)
	require.Equal(t, userIDs[0], logged[0].UserID)
	require.InDelta(t, 8, logged[0].ActualCost, 1e-9)
	require.InDelta(t, 5, logged[1].ActualCost, 1e-9)
}
