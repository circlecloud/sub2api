package repository

import (
	"context"
	"database/sql/driver"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

func TestGetUserUsageSummaryGroupingModesAndInvariantTotal(t *testing.T) {
	for _, source := range []struct {
		name       string
		expression string
		join       string
		groupID    int64
	}{
		{name: usagestats.GroupSourceRequest, expression: "COALESCE(ul.group_id, 0)", groupID: 7},
		{
			name:       usagestats.GroupSourceBilling,
			expression: "CASE WHEN ul.billing_type = 1 THEN COALESCE(payer_subscription.group_id, ul.group_id, 0) ELSE COALESCE(ul.group_id, 0) END",
			join:       "LEFT JOIN user_subscriptions payer_subscription ON payer_subscription.id = ul.subscription_id",
			groupID:    9,
		},
	} {
		for _, groupByKey := range []bool{false, true} {
			t.Run(source.name+"/"+map[bool]string{false: "group_model", true: "group_key_model"}[groupByKey], func(t *testing.T) {
				db, mock := newSQLMock(t)
				repo := &usageLogRepository{sql: db}
				start := time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC)
				end := time.Date(2026, 3, 9, 4, 0, 0, 0, time.UTC)
				filters := usagestats.UsageLogFilters{UserID: 42, APIKeyID: 88, GroupID: 7, GroupIDSet: true, GroupSource: source.name, StartTime: &start, EndTime: &end, ModelFilterSource: usagestats.ModelSourceRequested}

				columns := []string{"bucket", "group_id", "group_name", "model", "requests", "total_tokens", "actual_cost"}
				values := []driver.Value{"2026-03-08 01:00", source.groupID, "historical group", "gpt-5", int64(2), int64(30), 1.25}
				apiKeySelect, apiKeyGroup := "", ""
				if groupByKey {
					columns = []string{"bucket", "group_id", "group_name", "api_key_id", "api_key_name", "model", "requests", "total_tokens", "actual_cost"}
					values = []driver.Value{"2026-03-08 01:00", source.groupID, "historical group", int64(88), "key name", "gpt-5", int64(2), int64(30), 1.25}
					apiKeySelect = ", ul.api_key_id, COALESCE(ak.name, '')"
					apiKeyGroup = ", ul.api_key_id, ak.name"
				}
				bucketExpr := "date_trunc('hour', ul.created_at AT TIME ZONE $1)"
				modelExpr := "COALESCE(NULLIF(TRIM(ul.requested_model), ''), ul.model)"
				expectedQuery := fmt.Sprintf(`SELECT TO_CHAR(%s, 'YYYY-MM-DD HH24:00') AS bucket,
					%s, COALESCE(dimension_group.name, '')%s, %s AS model,
					COUNT(*),
					COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0),
					COALESCE(SUM(ul.actual_cost), 0)
					FROM usage_logs ul %s
					LEFT JOIN groups dimension_group ON dimension_group.id = %s
					LEFT JOIN api_keys ak ON ak.id = ul.api_key_id
					WHERE ul.user_id = $2 AND ul.api_key_id = $3 AND ul.group_id = $4 AND ul.created_at >= $5 AND ul.created_at < $6
					GROUP BY %s, %s, dimension_group.name%s, %s
					ORDER BY %s ASC, %s ASC%s, %s ASC LIMIT $7`, bucketExpr, source.expression, apiKeySelect, modelExpr, source.join, source.expression, bucketExpr, source.expression, apiKeyGroup, modelExpr, bucketExpr, source.expression, apiKeyGroup, modelExpr)
				mock.ExpectQuery("^"+regexp.QuoteMeta(expectedQuery)+"$").
					WithArgs("America/New_York", int64(42), int64(88), int64(7), start, end, userUsageSummaryRowLimitForTest()).
					WillReturnRows(sqlmock.NewRows(columns).AddRow(values...))
				expectedTotal := `SELECT COUNT(*),
					COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0),
					COALESCE(SUM(ul.actual_cost), 0)
					FROM usage_logs ul WHERE ul.user_id = $1 AND ul.api_key_id = $2 AND ul.group_id = $3 AND ul.created_at >= $4 AND ul.created_at < $5`
				mock.ExpectQuery("^"+regexp.QuoteMeta(expectedTotal)+"$").
					WithArgs(int64(42), int64(88), int64(7), start, end).
					WillReturnRows(sqlmock.NewRows([]string{"requests", "total_tokens", "actual_cost"}).AddRow(20, 300, 12.5))

				rows, total, truncated, err := repo.GetUserUsageSummary(context.Background(), "America/New_York", "hour", groupByKey, filters, 10)
				require.NoError(t, err)
				require.False(t, truncated)
				require.Len(t, rows, 1)
				require.Equal(t, source.groupID, rows[0].GroupID)
				require.Equal(t, "historical group", rows[0].GroupName)
				require.Equal(t, "gpt-5", rows[0].Model)
				require.Equal(t, 1.25, rows[0].ActualCost)
				require.Equal(t, usagestats.UserUsageAggregate{Requests: 20, TotalTokens: 300, ActualCost: 12.5}, *total)
				if groupByKey {
					require.Equal(t, int64(88), *rows[0].APIKeyID)
				} else {
					require.Nil(t, rows[0].APIKeyID)
				}
				require.NoError(t, mock.ExpectationsWereMet())
			})
		}
	}
}

func TestGetUserUsageSummaryUngroupedRowsAndTruncatedTotal(t *testing.T) {
	for _, source := range []string{usagestats.GroupSourceRequest, usagestats.GroupSourceBilling} {
		t.Run(source, func(t *testing.T) {
			db, mock := newSQLMock(t)
			repo := &usageLogRepository{sql: db}
			filters := usagestats.UsageLogFilters{UserID: 42, GroupIDSet: true, GroupSource: source}
			mock.ExpectQuery(`(?s)SELECT TO_CHAR\(date_trunc\('day', ul\.created_at AT TIME ZONE \$1\), 'YYYY-MM-DD'\).*WHERE ul\.user_id = \$2 AND \(ul\.group_id IS NULL OR ul\.group_id = 0\).*LIMIT \$3`).
				WithArgs("UTC", int64(42), 2).
				WillReturnRows(sqlmock.NewRows([]string{"bucket", "group_id", "group_name", "model", "requests", "total_tokens", "actual_cost"}).
					AddRow("2026-03-08", 0, "", "gpt-5", 2, 30, 1.25).
					AddRow("2026-03-09", 0, "", "gpt-5", 3, 40, 2.5))
			mock.ExpectQuery(`(?s)^SELECT COUNT\(\*\),.*FROM usage_logs ul\s+WHERE ul\.user_id = \$1 AND \(ul\.group_id IS NULL OR ul\.group_id = 0\)$`).
				WithArgs(int64(42)).
				WillReturnRows(sqlmock.NewRows([]string{"requests", "total_tokens", "actual_cost"}).AddRow(5, 70, 3.75))

			rows, total, truncated, err := repo.GetUserUsageSummary(context.Background(), "UTC", "day", false, filters, 1)
			require.NoError(t, err)
			require.True(t, truncated)
			require.Len(t, rows, 1)
			require.Zero(t, rows[0].GroupID)
			require.Empty(t, rows[0].GroupName)
			require.Equal(t, usagestats.UserUsageAggregate{Requests: 5, TotalTokens: 70, ActualCost: 3.75}, *total)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestGetUserUsageAPIKeyBreakdownUsesActualGroupAndUserFilters(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	filters := usagestats.UsageLogFilters{UserID: 42, GroupID: 7, StartTime: &start, EndTime: &end}

	mock.ExpectQuery(`(?s)SELECT COALESCE\(ul\.group_id, 0\).*COALESCE\(SUM\(ul\.total_cost\), 0\).*GROUP BY COALESCE\(ul\.group_id, 0\), dimension_group\.name, ul\.api_key_id, ak\.name\s+ORDER BY COALESCE\(ul\.group_id, 0\) ASC, COALESCE\(SUM\(ul\.actual_cost\), 0\) DESC, ul\.api_key_id ASC`).
		WithArgs(int64(42), int64(7), start, end, 11).
		WillReturnRows(sqlmock.NewRows([]string{"group_id", "group_name", "api_key_id", "api_key_name", "requests", "total_tokens", "cost", "actual_cost"}).
			AddRow(7, "actual group", 88, "key", 3, 40, 4.75, 2.5))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*)")).
		WithArgs(int64(42), int64(7), start, end).
		WillReturnRows(sqlmock.NewRows([]string{"requests", "total_tokens", "actual_cost"}).AddRow(3, 40, 2.5))

	rows, total, truncated, err := repo.GetUserUsageAPIKeyBreakdown(context.Background(), filters, 10)
	require.NoError(t, err)
	require.False(t, truncated)
	require.Equal(t, int64(7), rows[0].GroupID)
	require.Equal(t, int64(88), rows[0].APIKeyID)
	require.Equal(t, 4.75, rows[0].Cost)
	require.Equal(t, int64(3), total.Requests)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGetUserUsageAPIKeyBreakdownFiltersUngroupedUsage(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	filters := usagestats.UsageLogFilters{UserID: 42, GroupID: 0, GroupIDSet: true}

	mock.ExpectQuery(`(?s)WHERE ul\.user_id = \$1 AND \(ul\.group_id IS NULL OR ul\.group_id = 0\).*GROUP BY COALESCE\(ul\.group_id, 0\), dimension_group\.name, ul\.api_key_id, ak\.name`).
		WithArgs(int64(42), 11).
		WillReturnRows(sqlmock.NewRows([]string{"group_id", "group_name", "api_key_id", "api_key_name", "requests", "total_tokens", "cost", "actual_cost"}).
			AddRow(0, "", 88, "ungrouped key", 3, 40, 4.75, 2.5))
	mock.ExpectQuery(`(?s)SELECT COUNT\(\*\).*WHERE ul\.user_id = \$1 AND \(ul\.group_id IS NULL OR ul\.group_id = 0\)`).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"requests", "total_tokens", "actual_cost"}).AddRow(3, 40, 2.5))

	rows, total, truncated, err := repo.GetUserUsageAPIKeyBreakdown(context.Background(), filters, 10)
	require.NoError(t, err)
	require.False(t, truncated)
	require.Equal(t, int64(0), rows[0].GroupID)
	require.Equal(t, int64(88), rows[0].APIKeyID)
	require.Equal(t, 4.75, rows[0].Cost)
	require.Equal(t, int64(3), total.Requests)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAppendUserUsageAggregateFiltersDistinguishesMissingGroupFromExplicitZero(t *testing.T) {
	conditions, args := appendUserUsageAggregateFilters(nil, nil, usagestats.UsageLogFilters{UserID: 42})
	require.Equal(t, []string{"ul.user_id = $1"}, conditions)
	require.Equal(t, []any{int64(42)}, args)

	conditions, args = appendUserUsageAggregateFilters(nil, nil, usagestats.UsageLogFilters{UserID: 42, GroupIDSet: true})
	require.Equal(t, []string{"ul.user_id = $1", "(ul.group_id IS NULL OR ul.group_id = 0)"}, conditions)
	require.Equal(t, []any{int64(42)}, args)
}

func TestGetUserUsageAPIKeyBreakdownGroupDimensionPreservesFiltersAndTotal(t *testing.T) {
	for _, source := range []string{usagestats.GroupSourceRequest, usagestats.GroupSourceBilling} {
		for _, selected := range []int64{0, 9} {
			db, mock := newSQLMock(t)
			repo := &usageLogRepository{sql: db}
			expr, join := resolveGroupDimensionSQL(source)
			where := "WHERE ul.user_id = $1 AND ul.api_key_id = $2 AND ul.group_id = $3 AND ul.billing_type = $4 AND EXISTS (SELECT 1 FROM user_subscriptions AS us WHERE us.id = ul.subscription_id AND us.group_id = $5) AND " + expr + " = $6"
			pattern := `(?s)` + regexp.QuoteMeta("SELECT "+expr+", COALESCE(dimension_group.name, '')") + `.*` + regexp.QuoteMeta(join) + `\s*` + regexp.QuoteMeta("LEFT JOIN groups dimension_group ON dimension_group.id = "+expr) + `.*` + regexp.QuoteMeta(where) + `.*` + regexp.QuoteMeta("GROUP BY "+expr+", dimension_group.name, ul.api_key_id, ak.name")
			mock.ExpectQuery(pattern).WithArgs(int64(42), int64(8), int64(7), int16(1), int64(9), selected, 11).WillReturnRows(sqlmock.NewRows([]string{"group_id", "group_name", "api_key_id", "api_key_name", "requests", "total_tokens", "cost", "actual_cost"}).AddRow(selected, "", 8, "owned key", 3, 40, 4.75, 2.5))
			mock.ExpectQuery(`(?s)`+regexp.QuoteMeta("SELECT COUNT(*)")+`.*`+regexp.QuoteMeta("FROM usage_logs ul "+join+" "+where)).WithArgs(int64(42), int64(8), int64(7), int16(1), int64(9), selected).WillReturnRows(sqlmock.NewRows([]string{"requests", "total_tokens", "actual_cost"}).AddRow(3, 40, 2.5))
			rows, total, truncated, err := repo.GetUserUsageAPIKeyBreakdown(context.Background(), usagestats.UsageLogFilters{UserID: 42, APIKeyID: 8, GroupID: 7, SubscriptionGroupID: 9, GroupSource: source, GroupDimensionID: &selected}, 10)
			require.NoError(t, err)
			require.False(t, truncated)
			require.Equal(t, selected, rows[0].GroupID)
			require.Equal(t, int64(8), rows[0].APIKeyID)
			require.Equal(t, total.Requests, rows[0].Requests)
			require.Equal(t, total.TotalTokens, rows[0].TotalTokens)
			require.Equal(t, total.ActualCost, rows[0].ActualCost)
			require.NoError(t, mock.ExpectationsWereMet())
		}
	}
}

func userUsageSummaryRowLimitForTest() int { return 11 }
