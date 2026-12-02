package repository

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	handlerdto "github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "modernc.org/sqlite"
)

type accountDisplayCostQueryMatcher struct{}

func (accountDisplayCostQueryMatcher) Match(expected, actual string) error {
	fragments := []string{
		"FROM usage_logs ul",
		"LEFT JOIN groups g ON g.id = ul.group_id AND g.deleted_at IS NULL",
		"LEFT JOIN user_subscriptions display_subscription ON display_subscription.id = ul.subscription_id",
		"LEFT JOIN groups display_group ON display_group.id = COALESCE(display_subscription.group_id, ul.group_id) AND display_group.deleted_at IS NULL",
		"ul.billing_type = 1",
		"jsonb_typeof(display_group.extra #> '{subscription,actual_cost_multiplier}') = 'number'",
		"char_length(display_group.extra #>> '{subscription,actual_cost_multiplier}') <= 100",
		`(display_group.extra #>> '{subscription,actual_cost_multiplier}') ~ '^(0|[1-9][0-9]*)(\.[0-9]+)?$'`,
		"(display_group.extra #>> '{subscription,actual_cost_multiplier}')::numeric",
		"ul.actual_cost",
	}
	if expected == "account group stats" {
		fragments = append(fragments,
			"COALESCE(g.id, 0) AS group_id",
			"COALESCE(g.name, '') AS group_name",
			"COALESCE(SUM(ul.total_cost), 0) AS cost",
			"COALESCE(SUM(COALESCE(ul.account_stats_cost, ul.total_cost) * COALESCE(ul.account_rate_multiplier, 1)), 0) AS account_cost",
			"WHERE ul.account_id = $1 AND ul.created_at >= $2 AND ul.created_at < $3",
			"GROUP BY COALESCE(g.id, 0), COALESCE(g.name, '')",
			"ORDER BY total_tokens DESC",
		)
	}
	for _, fragment := range fragments {
		if !strings.Contains(actual, fragment) {
			return fmt.Errorf("account display-cost query missing %q: %s", fragment, actual)
		}
	}
	return nil
}

func newAccountDisplayCostSQLMock(t *testing.T) (*usageLogRepository, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(accountDisplayCostQueryMatcher{}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return newUsageLogRepositoryWithSQL(nil, db), mock
}

func TestGetAccountGroupStatsUsesSharedDisplayCostSQLAndAccountRange(t *testing.T) {
	start := time.Date(2026, 8, 31, 1, 2, 3, 0, time.UTC)
	end := start.Add(time.Hour)
	repo, mock := newAccountDisplayCostSQLMock(t)
	mock.ExpectQuery("account group stats").
		WithArgs(int64(11), start, end).
		WillReturnRows(sqlmock.NewRows([]string{
			"group_id", "group_name", "requests", "total_tokens", "cost", "actual_cost", "account_cost",
		}).AddRow(int64(7), "shared", int64(3), int64(99), 10.0, 12.5, 8.0))

	groups, err := repo.getAccountGroupStats(context.Background(), 11, start, end)
	require.NoError(t, err)
	require.Equal(t, []usagestats.GroupStat{{
		GroupID:     7,
		GroupName:   "shared",
		Requests:    3,
		TotalTokens: 99,
		Cost:        10,
		ActualCost:  12.5,
		AccountCost: 8,
	}}, groups)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGetAccountUsageStatsKeepsGroupFailureBestEffort(t *testing.T) {
	start := time.Date(2026, 8, 31, 1, 2, 3, 0, time.UTC)
	end := start.Add(time.Hour)
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := newUsageLogRepositoryWithSQL(nil, db)

	mock.ExpectQuery(`TO_CHAR\(ul\.created_at AT TIME ZONE \$4, 'YYYY-MM-DD'\)`).
		WithArgs(int64(11), start, end, resolveUsageStatsTimezone()).
		WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "tokens", "cost", "actual_cost", "user_cost"}))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COALESCE(AVG(duration_ms), 0) as avg_duration_ms FROM usage_logs")).
		WithArgs(int64(11), start, end).
		WillReturnRows(sqlmock.NewRows([]string{"avg_duration_ms"}).AddRow(0.0))
	mock.ExpectQuery(`(?is)SELECT.* as model,.*FROM usage_logs`).
		WithArgs(start, end, int64(11)).
		WillReturnError(fmt.Errorf("model stats unavailable"))
	mock.ExpectQuery(`COALESCE\(g\.id, 0\) AS group_id`).
		WithArgs(int64(11), start, end).
		WillReturnError(fmt.Errorf("group stats unavailable"))
	mock.ExpectQuery(`TRIM\(inbound_endpoint\)`).
		WithArgs(start, end, int64(11)).
		WillReturnError(fmt.Errorf("endpoint stats unavailable"))
	mock.ExpectQuery(`TRIM\(upstream_endpoint\)`).
		WithArgs(start, end, int64(11)).
		WillReturnError(fmt.Errorf("upstream endpoint stats unavailable"))

	resp, err := repo.GetAccountUsageStats(context.Background(), 11, start, end)
	require.NoError(t, err)
	require.NotNil(t, resp.Groups)
	require.Empty(t, resp.Groups)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountStatsEntrypointsUseSharedDisplayCostSQL(t *testing.T) {
	start := time.Date(2026, 8, 31, 1, 2, 3, 0, time.UTC)
	end := start.Add(time.Hour)

	t.Run("today", func(t *testing.T) {
		repo, mock := newAccountDisplayCostSQLMock(t)
		mock.ExpectQuery("account display cost").
			WillReturnRows(sqlmock.NewRows([]string{"requests", "tokens", "cost", "standard_cost", "user_cost"}).
				AddRow(int64(1), int64(2), 3.0, 4.0, 5.0))
		_, err := repo.GetAccountTodayStats(context.Background(), 11)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("window", func(t *testing.T) {
		repo, mock := newAccountDisplayCostSQLMock(t)
		mock.ExpectQuery("account display cost").
			WillReturnRows(sqlmock.NewRows([]string{"requests", "tokens", "cost", "standard_cost", "user_cost"}).
				AddRow(int64(1), int64(2), 3.0, 4.0, 5.0))
		_, err := repo.GetAccountWindowStats(context.Background(), 11, start)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("window batch", func(t *testing.T) {
		repo, mock := newAccountDisplayCostSQLMock(t)
		mock.ExpectQuery("account display cost").
			WillReturnRows(sqlmock.NewRows([]string{"account_id", "requests", "tokens", "cost", "standard_cost", "user_cost"}).
				AddRow(int64(11), int64(1), int64(2), 3.0, 4.0, 5.0))
		stats, err := repo.GetAccountWindowStatsBatch(context.Background(), []int64{11, 12}, start)
		require.NoError(t, err)
		require.Len(t, stats, 2)
		require.NotNil(t, stats[12])
		require.Zero(t, *stats[12])
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("usage history", func(t *testing.T) {
		repo, mock := newAccountDisplayCostSQLMock(t)
		mock.ExpectQuery("account display cost").WillReturnError(fmt.Errorf("stop after validating history query"))
		_, err := repo.GetAccountUsageStats(context.Background(), 11, start, end)
		require.ErrorContains(t, err, "stop after validating history query")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("aggregated", func(t *testing.T) {
		repo, mock := newAccountDisplayCostSQLMock(t)
		mock.ExpectQuery("account display cost").
			WillReturnRows(sqlmock.NewRows([]string{
				"total_requests", "total_input_tokens", "total_output_tokens", "total_cache_tokens",
				"total_cache_creation_tokens", "total_cache_read_tokens", "total_cost", "total_actual_cost", "avg_duration_ms",
			}).AddRow(int64(1), int64(2), int64(3), int64(4), int64(2), int64(2), 5.0, 6.0, 7.0))
		_, err := repo.GetAccountStatsAggregated(context.Background(), 11, start, end)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

type countingGroupExtraExecutor struct {
	*sql.DB
	hydrateQueries int
	hydrateArgs    []any
}

func (e *countingGroupExtraExecutor) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "SELECT id, extra, subscription_concurrency FROM groups") {
		e.hydrateQueries++
		e.hydrateArgs = append([]any(nil), args...)
	}
	return e.DB.QueryContext(ctx, query, args...)
}

func newUsageLogGroupHydrationSQLite(t *testing.T, withExtra bool) (*usageLogRepository, *dbent.Client, *countingGroupExtraExecutor) {
	t.Helper()
	dsn := "file:" + strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()) + "?mode=memory&cache=shared"
	db, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(entsql.OpenDB(dialect.SQLite, db))))
	t.Cleanup(func() { _ = client.Close() })
	if withExtra {
		_, err = db.Exec(`ALTER TABLE groups ADD COLUMN extra TEXT NOT NULL DEFAULT '{}'`)
		require.NoError(t, err)
	}
	executor := &countingGroupExtraExecutor{DB: db}
	return newUsageLogRepositoryWithSQL(client, executor), client, executor
}

func createUsageLogHydrationGroup(t *testing.T, client *dbent.Client, name string) *dbent.Group {
	t.Helper()
	group, err := client.Group.Create().
		SetName(name).
		SetPlatform(service.PlatformAnthropic).
		SetStatus(service.StatusActive).
		SetSubscriptionType(service.SubscriptionTypeSubscription).
		SetRateMultiplier(1).
		SetSubscriptionConcurrency(2).
		Save(context.Background())
	require.NoError(t, err)
	return group
}

func TestUsageLogLoadGroupsHydratesExtrasOnceForAdminDisplayCost(t *testing.T) {
	repo, client, executor := newUsageLogGroupHydrationSQLite(t, true)
	ctx := context.Background()
	first := createUsageLogHydrationGroup(t, client, "display-cost-first")
	second := createUsageLogHydrationGroup(t, client, "display-cost-second")
	_, err := executor.ExecContext(ctx, `UPDATE groups SET extra = $1 WHERE id = $2`, `{"subscription":{"actual_cost_multiplier":1.5}}`, first.ID)
	require.NoError(t, err)
	_, err = executor.ExecContext(ctx, `UPDATE groups SET extra = $1 WHERE id = $2`, `{"subscription":{"actual_cost_multiplier":0}}`, second.ID)
	require.NoError(t, err)

	groups, err := repo.loadGroups(ctx, []int64{first.ID, second.ID})
	require.NoError(t, err)
	require.Equal(t, 1, executor.hydrateQueries)
	require.Len(t, groups, 2)

	adminLog := handlerdto.UsageLogFromServiceAdmin(&service.UsageLog{
		BillingType: service.BillingTypeSubscription,
		Group:       groups[first.ID],
		TotalCost:   2,
		ActualCost:  99,
	})
	require.NotNil(t, adminLog.DisplayActualCost)
	require.InDelta(t, 3, *adminLog.DisplayActualCost, 1e-12)

	zeroLog := handlerdto.UsageLogFromServiceAdmin(&service.UsageLog{
		BillingType: service.BillingTypeSubscription,
		Group:       groups[second.ID],
		TotalCost:   2,
		ActualCost:  99,
	})
	require.NotNil(t, zeroLog.DisplayActualCost)
	require.Zero(t, *zeroLog.DisplayActualCost)
}

func TestUsageLogLoadGroupsPreservesSoftDeleteAndLegacyExtraCompatibility(t *testing.T) {
	t.Run("soft deleted group remains absent", func(t *testing.T) {
		repo, client, _ := newUsageLogGroupHydrationSQLite(t, true)
		ctx := context.Background()
		group := createUsageLogHydrationGroup(t, client, "soft-deleted-display-cost")
		_, err := client.Group.UpdateOneID(group.ID).
			SetDeletedAt(time.Now()).
			Save(mixins.SkipSoftDelete(ctx))
		require.NoError(t, err)

		groups, err := repo.loadGroups(ctx, []int64{group.ID})
		require.NoError(t, err)
		require.Empty(t, groups)
	})

	t.Run("legacy schema without extra uses normalized defaults", func(t *testing.T) {
		repo, client, executor := newUsageLogGroupHydrationSQLite(t, false)
		ctx := context.Background()
		group := createUsageLogHydrationGroup(t, client, "legacy-display-cost")

		groups, err := repo.loadGroups(ctx, []int64{group.ID})
		require.NoError(t, err)
		require.Equal(t, 1, executor.hydrateQueries)
		require.NotNil(t, groups[group.ID])
		require.Nil(t, groups[group.ID].SubscriptionActualCostMultiplier())
		require.Equal(t, 2, groups[group.ID].SubscriptionConcurrencyValue())
	})
}

func createUsageLogHydrationSubscription(t *testing.T, client *dbent.Client, group *dbent.Group, name string) *dbent.UserSubscription {
	t.Helper()
	ctx := context.Background()
	user, err := client.User.Create().SetEmail(name + "@display-cost.test").SetPasswordHash("test-hash").Save(ctx)
	require.NoError(t, err)
	now := time.Now()
	sub, err := client.UserSubscription.Create().SetUserID(user.ID).SetGroupID(group.ID).
		SetStartsAt(now.Add(-time.Hour)).SetExpiresAt(now.Add(time.Hour)).Save(ctx)
	require.NoError(t, err)
	return sub
}

func TestUsageLogLoadSubscriptionsHydratesEveryPayerGroupOnce(t *testing.T) {
	repo, client, executor := newUsageLogGroupHydrationSQLite(t, true)
	ctx := context.Background()
	payer := createUsageLogHydrationGroup(t, client, "shared-payer")
	zeroPayer := createUsageLogHydrationGroup(t, client, "zero-payer")
	_, err := executor.ExecContext(ctx, `UPDATE groups SET extra = $1 WHERE id = $2`, `{"subscription":{"actual_cost_multiplier":0.25}}`, payer.ID)
	require.NoError(t, err)
	_, err = executor.ExecContext(ctx, `UPDATE groups SET extra = $1 WHERE id = $2`, `{"subscription":{"actual_cost_multiplier":0}}`, zeroPayer.ID)
	require.NoError(t, err)
	first := createUsageLogHydrationSubscription(t, client, payer, "shared-payer-first")
	second := createUsageLogHydrationSubscription(t, client, payer, "shared-payer-second")
	zero := createUsageLogHydrationSubscription(t, client, zeroPayer, "zero-payer")
	_, err = client.UserSubscription.UpdateOneID(second.ID).SetDeletedAt(time.Now()).Save(mixins.SkipSoftDelete(ctx))
	require.NoError(t, err)

	subs, err := repo.loadSubscriptions(ctx, []int64{first.ID, second.ID, zero.ID})
	require.NoError(t, err)
	require.Len(t, subs, 3)
	require.Equal(t, 1, executor.hydrateQueries)
	require.ElementsMatch(t, []any{payer.ID, zeroPayer.ID}, executor.hydrateArgs, "shared group IDs must be deduplicated")
	require.NotSame(t, subs[first.ID].Group, subs[second.ID].Group)
	require.Equal(t, service.SubscriptionStatusRevoked, subs[second.ID].Status)
	for _, id := range []int64{first.ID, second.ID, zero.ID} {
		require.NotNil(t, subs[id].Group.SubscriptionActualCostMultiplier())
		mapped := handlerdto.UsageLogFromServiceAdmin(&service.UsageLog{
			BillingType: service.BillingTypeSubscription, SubscriptionID: &id,
			Subscription: subs[id], TotalCost: 2, ActualCost: 99,
		})
		require.NotNil(t, mapped.DisplayActualCost)
		expected := 0.5
		if id == zero.ID {
			expected = 0
		}
		require.InDelta(t, expected, *mapped.DisplayActualCost, 1e-12)
		require.Equal(t, 99.0, mapped.ActualCost)
	}
}

func TestUsageLogLoadSubscriptionsPreservesHistoricalPayerAndExtraCompatibility(t *testing.T) {
	t.Run("soft deleted payer keeps identity without display multiplier", func(t *testing.T) {
		repo, client, executor := newUsageLogGroupHydrationSQLite(t, true)
		ctx := context.Background()
		payer := createUsageLogHydrationGroup(t, client, "deleted-payer")
		request := createUsageLogHydrationGroup(t, client, "active-request")
		_, err := executor.ExecContext(ctx, `UPDATE groups SET extra = $1 WHERE id IN ($2, $3)`, `{"subscription":{"actual_cost_multiplier":9}}`, payer.ID, request.ID)
		require.NoError(t, err)
		sub := createUsageLogHydrationSubscription(t, client, payer, "deleted-payer")
		_, err = client.Group.UpdateOneID(payer.ID).SetDeletedAt(time.Now()).Save(mixins.SkipSoftDelete(ctx))
		require.NoError(t, err)
		requestGroups, err := repo.loadGroups(ctx, []int64{request.ID})
		require.NoError(t, err)
		executor.hydrateQueries = 0

		subs, err := repo.loadSubscriptions(ctx, []int64{sub.ID})
		require.NoError(t, err)
		require.Equal(t, 0, executor.hydrateQueries)
		require.Equal(t, payer.ID, subs[sub.ID].GroupID)
		require.Equal(t, payer.Name, subs[sub.ID].Group.Name)
		require.Nil(t, subs[sub.ID].Group.SubscriptionActualCostMultiplier())
		mapped := handlerdto.UsageLogFromServiceAdmin(&service.UsageLog{
			BillingType: service.BillingTypeSubscription, SubscriptionID: &sub.ID,
			Subscription: subs[sub.ID], Group: requestGroups[request.ID], TotalCost: 2, ActualCost: 99,
		})
		require.Equal(t, payer.Name, mapped.SubscriptionGroupName)
		require.Nil(t, mapped.DisplayActualCost)
		require.Equal(t, 99.0, mapped.ActualCost)
	})

	t.Run("legacy schema without extra uses normalized defaults", func(t *testing.T) {
		repo, client, executor := newUsageLogGroupHydrationSQLite(t, false)
		ctx := context.Background()
		payer := createUsageLogHydrationGroup(t, client, "legacy-payer")
		sub := createUsageLogHydrationSubscription(t, client, payer, "legacy-payer")

		subs, err := repo.loadSubscriptions(ctx, []int64{sub.ID})
		require.NoError(t, err)
		require.Equal(t, 1, executor.hydrateQueries)
		require.Nil(t, subs[sub.ID].Group.SubscriptionActualCostMultiplier())
		require.Equal(t, 2, subs[sub.ID].Group.SubscriptionConcurrencyValue())
	})
}
