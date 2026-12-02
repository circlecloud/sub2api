//go:build unit

package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestResolveGroupDimensionSQL(t *testing.T) {
	requestExpr, requestJoin := resolveGroupDimensionSQL("")
	require.Equal(t, "COALESCE(ul.group_id, 0)", requestExpr)
	require.Empty(t, requestJoin)
	expr, join := resolveGroupDimensionSQL(usagestats.GroupSourceBilling)
	require.Equal(t, "CASE WHEN ul.billing_type = 1 THEN COALESCE(payer_subscription.group_id, ul.group_id, 0) ELSE COALESCE(ul.group_id, 0) END", expr)
	require.Equal(t, "LEFT JOIN user_subscriptions payer_subscription ON payer_subscription.id = ul.subscription_id", join)
	fallback, fallbackJoin := resolveGroupDimensionSQL("billing OR 1=1")
	require.Equal(t, requestExpr, fallback)
	require.Empty(t, fallbackJoin)
}

func TestGetGroupStatsUsesHistoricalGroupDimension(t *testing.T) {
	for _, source := range []string{"", usagestats.GroupSourceRequest, usagestats.GroupSourceBilling} {
		for _, admin := range []bool{false, true} {
			t.Run(source+map[bool]string{false: "/user", true: "/admin"}[admin], func(t *testing.T) {
				db, mock := newSQLMock(t)
				repo := &usageLogRepository{sql: db}
				start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
				end := start.Add(24 * time.Hour)
				expr, join := resolveGroupDimensionSQL(source)
				cost := "ul.actual_cost"
				if admin {
					cost = accountStatsDisplayCostSQL
				}
				pattern := `(?s)` + regexp.QuoteMeta(expr+" as group_id") + `.*` + regexp.QuoteMeta("COALESCE(dimension_group.name, '') as group_name") + `.*` + regexp.QuoteMeta("COALESCE(SUM("+cost+"), 0) as actual_cost") + `.*` + regexp.QuoteMeta(accountStatsDisplayCostJoinSQL) + `\s*` + regexp.QuoteMeta(join) + `\s*` + regexp.QuoteMeta("LEFT JOIN groups dimension_group ON dimension_group.id = "+expr) + `\s*` + regexp.QuoteMeta("WHERE ul.created_at >= $1 AND ul.created_at < $2 AND ul.user_id = $3 AND ul.group_id = $4 GROUP BY "+expr+", dimension_group.name ORDER BY total_tokens DESC")
				mock.ExpectQuery(pattern).WithArgs(start, end, int64(42), int64(7)).WillReturnRows(sqlmock.NewRows([]string{"group_id", "group_name", "requests", "total_tokens", "cost", "actual_cost", "account_cost"}).AddRow(9, "historical payer", 2, 30, 4, 3, 2))
				rows, err := repo.GetGroupStatsWithUsageFilters(context.Background(), start, end, UsageLogFilters{UserID: 42, GroupID: 7, GroupSource: source, AdminDisplayCost: admin})
				require.NoError(t, err)
				require.Len(t, rows, 1)
				require.Equal(t, int64(2), rows[0].Requests)
				require.NoError(t, mock.ExpectationsWereMet())
			})
		}
	}
}

func TestGetUserBreakdownStatsGroupDimensionPreservesFilters(t *testing.T) {
	for _, source := range []string{usagestats.GroupSourceRequest, usagestats.GroupSourceBilling} {
		for _, selected := range []int64{0, 9} {
			db, mock := newSQLMock(t)
			repo := &usageLogRepository{sql: db}
			start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
			end := start.Add(24 * time.Hour)
			expr, join := resolveGroupDimensionSQL(source)
			pattern := `(?s)` + regexp.QuoteMeta("LEFT JOIN users u ON u.id = ul.user_id") + `\s*` + regexp.QuoteMeta(join) + `\s*` + regexp.QuoteMeta("WHERE ul.created_at >= $1 AND ul.created_at < $2 AND ul.group_id = $3 AND ul.user_id = $4 AND ul.billing_type = $5 AND EXISTS (SELECT 1 FROM user_subscriptions AS us WHERE us.id = ul.subscription_id AND us.group_id = $6) AND "+expr+" = $7")
			mock.ExpectQuery(pattern).WithArgs(start, end, int64(7), int64(42), int16(1), int64(9), selected).WillReturnRows(sqlmock.NewRows([]string{"user_id", "email", "requests", "input_tokens", "output_tokens", "cache_tokens", "total_tokens", "cost", "actual_cost", "account_cost"}))
			_, err := repo.GetUserBreakdownStats(context.Background(), start, end, usagestats.UserBreakdownDimension{UserID: 42, GroupID: 7, SubscriptionGroupID: 9, GroupSource: source, GroupDimensionID: &selected}, 100)
			require.NoError(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
		}
	}
}

func TestGetUserBreakdownStatsGroupMismatchAndRequestTypePriority(t *testing.T) {
	trueValue, falseValue := true, false
	requestType := int16(service.RequestTypeStream)
	for _, mismatch := range []*bool{nil, &trueValue, &falseValue} {
		for _, explicitRequestType := range []bool{false, true} {
			db, mock := newSQLMock(t)
			repo := &usageLogRepository{sql: db}
			start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
			end := start.Add(24 * time.Hour)
			selected := int64(9)
			dim := usagestats.UserBreakdownDimension{
				AdminDisplayCost: true, GroupSource: usagestats.GroupSourceBilling, GroupDimensionID: &selected,
				GroupID: 7, UserID: 42, APIKeyID: 8, SubscriptionGroupID: 9,
				Model: "selected-model", ModelType: usagestats.ModelSourceRequested,
				UpstreamModelMismatch: mismatch, Stream: &trueValue,
			}
			requestCondition := "ul.stream = $7"
			var requestArg any = true
			if explicitRequestType {
				dim.RequestType = &requestType
				dim.Stream = &falseValue
				requestCondition = "(ul.request_type = $7 OR (ul.request_type = 0 AND ul.stream = TRUE AND ul.openai_ws_mode = FALSE))"
				requestArg = requestType
			}
			where := "WHERE ul.created_at >= $1 AND ul.created_at < $2 AND ul.group_id = $3 AND " + resolveModelDimensionExpressionWithAlias(usagestats.ModelSourceRequested, "ul") + " = $4 AND ul.user_id = $5 AND ul.api_key_id = $6 AND " + requestCondition + " AND ul.billing_type = $8 AND EXISTS (SELECT 1 FROM user_subscriptions AS us WHERE us.id = ul.subscription_id AND us.group_id = $9)"
			if mismatch != nil {
				if *mismatch {
					where += " AND ul.upstream_model_mismatch IS TRUE"
				} else {
					where += " AND ul.upstream_model_mismatch IS FALSE"
				}
			}
			expr, _ := resolveGroupDimensionSQL(dim.GroupSource)
			where += " AND " + expr + " = $10 GROUP BY ul.user_id, u.email"
			pattern := `(?s)` + regexp.QuoteMeta("COALESCE(SUM("+accountStatsDisplayCostSQL+"), 0) as actual_cost") + `.*` + regexp.QuoteMeta(accountStatsDisplayCostJoinSQL) + `.*` + regexp.QuoteMeta(where)
			mock.ExpectQuery(pattern).WithArgs(start, end, int64(7), "selected-model", int64(42), int64(8), requestArg, int16(1), int64(9), selected).
				WillReturnRows(sqlmock.NewRows([]string{"user_id", "email", "requests", "input_tokens", "output_tokens", "cache_tokens", "total_tokens", "cost", "actual_cost", "account_cost"}))
			_, err := repo.GetUserBreakdownStats(context.Background(), start, end, dim, 100)
			require.NoError(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
		}
	}
}

func TestGetUserBreakdownStatsMismatchKeepsUngroupedRequestFilter(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	selected, mismatch := int64(9), false
	expr, _ := resolveGroupDimensionSQL(usagestats.GroupSourceBilling)
	where := "WHERE ul.created_at >= $1 AND ul.created_at < $2 AND (ul.group_id IS NULL OR ul.group_id = 0) AND ul.user_id = $3 AND ul.upstream_model_mismatch IS FALSE AND " + expr + " = $4"
	mock.ExpectQuery(regexp.QuoteMeta(where)).WithArgs(start, end, int64(42), selected).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "email", "requests", "input_tokens", "output_tokens", "cache_tokens", "total_tokens", "cost", "actual_cost", "account_cost"}))
	_, err := repo.GetUserBreakdownStats(context.Background(), start, end, usagestats.UserBreakdownDimension{
		UserID: 42, GroupIDSet: true, GroupSource: usagestats.GroupSourceBilling,
		GroupDimensionID: &selected, UpstreamModelMismatch: &mismatch,
	}, 100)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGetUserBreakdownStatsCostScope(t *testing.T) {
	for _, scope := range []string{"", "account"} {
		for _, sortBy := range []string{"", "actual_cost", "requests", "invalid"} {
			t.Run(scope+"/"+sortBy, func(t *testing.T) {
				db, mock := newSQLMock(t)
				repo := &usageLogRepository{sql: db}
				start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
				end := start.AddDate(0, 0, 1)
				costExpr := "ul.actual_cost"
				join := ""
				if scope == "account" {
					costExpr = accountStatsDisplayCostSQL
					join = accountStatsDisplayCostJoinSQL
				}
				order := "actual_cost"
				if sortBy == "requests" {
					order = sortBy
				}
				pattern := `(?s)` + regexp.QuoteMeta("COALESCE(SUM("+costExpr+"), 0) as actual_cost") + `.*` + regexp.QuoteMeta("LEFT JOIN users u ON u.id = ul.user_id") + `\s*` + regexp.QuoteMeta(join) + `\s*` + regexp.QuoteMeta("WHERE ul.created_at >= $1 AND ul.created_at < $2 AND ul.group_id = $3 AND "+resolveModelDimensionExpressionWithAlias("requested", "ul")+" = $4 AND ul.account_id = $5") + `.*` + regexp.QuoteMeta("ORDER BY "+order+" DESC LIMIT 50")
				mock.ExpectQuery(pattern).WithArgs(start, end, int64(42), "test-model", int64(12)).WillReturnRows(sqlmock.NewRows([]string{"user_id", "email", "requests", "input_tokens", "output_tokens", "cache_tokens", "total_tokens", "cost", "actual_cost", "account_cost"}))
				_, err := repo.GetUserBreakdownStats(context.Background(), start, end, usagestats.UserBreakdownDimension{CostScope: scope, AccountID: 12, GroupID: 42, Model: "test-model", SortBy: sortBy}, 50)
				require.NoError(t, err)
				require.NoError(t, mock.ExpectationsWereMet())
			})
		}
	}
}

func TestResolveEndpointColumn(t *testing.T) {
	tests := []struct {
		endpointType string
		want         string
	}{
		{"inbound", "ul.inbound_endpoint"},
		{"upstream", "ul.upstream_endpoint"},
		{"path", "ul.inbound_endpoint || ' -> ' || ul.upstream_endpoint"},
		{"", "ul.inbound_endpoint"},        // default
		{"unknown", "ul.inbound_endpoint"}, // fallback
	}

	for _, tc := range tests {
		t.Run(tc.endpointType, func(t *testing.T) {
			got := resolveEndpointColumn(tc.endpointType)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestResolveModelDimensionExpression(t *testing.T) {
	tests := []struct {
		modelType string
		want      string
	}{
		{usagestats.ModelSourceRequested, "COALESCE(NULLIF(TRIM(requested_model), ''), model)"},
		{usagestats.ModelSourceUpstream, "COALESCE(NULLIF(TRIM(upstream_model), ''), model)"},
		{usagestats.ModelSourceMapping, "(COALESCE(NULLIF(TRIM(requested_model), ''), model) || ' -> ' || COALESCE(NULLIF(TRIM(upstream_model), ''), model))"},
		{"", "COALESCE(NULLIF(TRIM(requested_model), ''), model)"},
		{"invalid", "COALESCE(NULLIF(TRIM(requested_model), ''), model)"},
	}

	for _, tc := range tests {
		t.Run(tc.modelType, func(t *testing.T) {
			got := resolveModelDimensionExpression(tc.modelType)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestGetUserBreakdownStatsRequestTypeIncludesLegacyFallback(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	requestType := int16(service.RequestTypeStream)

	legacyFilter := `(ul.request_type = $3 OR (ul.request_type = 0 AND ul.stream = TRUE AND ul.openai_ws_mode = FALSE))`
	mock.ExpectQuery(regexp.QuoteMeta(legacyFilter)).
		WithArgs(start, end, requestType).
		WillReturnRows(sqlmock.NewRows([]string{
			"user_id", "email", "requests", "input_tokens", "output_tokens",
			"cache_tokens", "total_tokens", "cost", "actual_cost", "account_cost",
		}))

	rows, err := repo.GetUserBreakdownStats(context.Background(), start, end, usagestats.UserBreakdownDimension{
		RequestType: &requestType,
	}, 0)

	require.NoError(t, err)
	require.Empty(t, rows)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGetUserBreakdownStatsFiltersNativeCompactionV2(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	nativeCompactionV2 := true

	mock.ExpectQuery(regexp.QuoteMeta("AND ul.native_compaction_v2 = $3")).
		WithArgs(start, end, true).
		WillReturnRows(sqlmock.NewRows([]string{
			"user_id", "email", "requests", "input_tokens", "output_tokens",
			"cache_tokens", "total_tokens", "cost", "actual_cost", "account_cost",
		}))

	rows, err := repo.GetUserBreakdownStats(context.Background(), start, end, usagestats.UserBreakdownDimension{
		NativeCompactionV2: &nativeCompactionV2,
	}, 0)

	require.NoError(t, err)
	require.Empty(t, rows)
	require.NoError(t, mock.ExpectationsWereMet())
}
