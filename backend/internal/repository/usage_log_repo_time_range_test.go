package repository

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestUsageTrendExactTimeRangeBypassesPreaggregation(t *testing.T) {
	for _, granularity := range []string{"day", "hour"} {
		for _, displayCost := range []bool{false, true} {
			name := granularity + "/stored-cost"
			if displayCost {
				name = granularity + "/display-cost"
			}
			t.Run(name, func(t *testing.T) {
				var queries []string
				matcher := sqlmock.QueryMatcherFunc(func(expected, actual string) error {
					queries = append(queries, actual)
					return sqlmock.QueryMatcherRegexp.Match(expected, actual)
				})
				db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
				require.NoError(t, err)
				t.Cleanup(func() { _ = db.Close() })
				repo := newUsageLogRepositoryWithSQL(nil, db)
				start := time.Date(2026, 3, 8, 10, 15, 30, 0, time.UTC)
				end := time.Date(2026, 3, 8, 10, 45, 15, 0, time.UTC)
				mock.ExpectQuery(`WHERE created_at >= \$1 AND created_at < \$2`).
					WithArgs(start, end).
					WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost"}).
						AddRow("2026-03-08", 2, 10, 20, 0, 0, 30, 1.0, 0.5))
				trend, err := repo.GetUsageTrendWithUsageFilters(context.Background(), start, end, granularity, usagestats.UsageLogFilters{
					ExactTimeRange: true, AdminDisplayCost: displayCost,
				})
				require.NoError(t, err)
				require.Len(t, trend, 1)
				require.Equal(t, int64(2), trend[0].Requests)
				require.Len(t, queries, 1, "no aggregate query may be attempted, including one that falls back after an error")
				require.NotContains(t, queries[0], "usage_dashboard_")
				require.Equal(t, displayCost, strings.Contains(queries[0], "AS admin_display_cost"))
				require.NoError(t, mock.ExpectationsWereMet())
			})
		}
	}
}

func TestUsageTrendDateRangeKeepsPreaggregation(t *testing.T) {
	for _, granularity := range []string{"day", "hour"} {
		t.Run(granularity, func(t *testing.T) {
			db, mock := newSQLMock(t)
			repo := newUsageLogRepositoryWithSQL(nil, db)
			start := time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC)
			end := start.AddDate(0, 0, 1)
			table := "usage_dashboard_daily"
			if granularity == "hour" {
				table = "usage_dashboard_hourly"
			}
			mock.ExpectQuery("FROM "+table).WithArgs(start, end).
				WillReturnRows(sqlmock.NewRows([]string{"date", "requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost"}).
					AddRow("2026-03-08", 2, 10, 20, 0, 0, 30, 1.0, 0.5))
			trend, err := repo.GetUsageTrendWithUsageFilters(context.Background(), start, end, granularity, usagestats.UsageLogFilters{})
			require.NoError(t, err)
			require.Len(t, trend, 1)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestUsageStatsExactTimeRangeExcludesEndBoundary(t *testing.T) {
	// An isolated in-memory database exercises the real >= start AND < end predicates.
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE usage_logs (
		user_id INTEGER, created_at DATETIME, input_tokens INTEGER, output_tokens INTEGER,
		cache_creation_tokens INTEGER, cache_read_tokens INTEGER,
		total_cost REAL, actual_cost REAL, duration_ms INTEGER
	)`)
	require.NoError(t, err)
	start := time.Date(2026, 3, 8, 10, 15, 30, 0, time.UTC)
	end := time.Date(2026, 3, 8, 10, 45, 15, 0, time.UTC)
	for _, createdAt := range []time.Time{start.Add(-time.Nanosecond), start, end.Add(-time.Nanosecond), end} {
		_, err = db.Exec(`INSERT INTO usage_logs VALUES (7, ?, 1, 2, 0, 0, 1, 0.5, 10)`, createdAt)
		require.NoError(t, err)
	}
	repo := newUsageLogRepositoryWithSQL(nil, db)
	stats, err := repo.GetUserStatsAggregated(context.Background(), 7, start, end)
	require.NoError(t, err)
	require.Equal(t, int64(2), stats.TotalRequests)
	require.Equal(t, int64(6), stats.TotalTokens)
	require.InDelta(t, 1, stats.TotalActualCost, 1e-9)
}
