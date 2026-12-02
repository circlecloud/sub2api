package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestGetUserDailyActivityAggregatesTimezoneLocalDays(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	repo := newUserUsageActivityRepositoryWithSQL(db)
	start := time.Date(2026, 8, 1, 4, 0, 0, 0, time.UTC)
	end := time.Date(2026, 8, 3, 4, 0, 0, 0, time.UTC)
	queryPattern := regexp.QuoteMeta("date_trunc('day', ul.created_at AT TIME ZONE $1)") +
		`(?s).*COUNT\(\*\) AS requests.*SUM\(ul\.input_tokens \+ ul\.output_tokens \+ ul\.cache_creation_tokens \+ ul\.cache_read_tokens\).*SUM\(ul\.actual_cost\).*WHERE \(ul\.actual_cost > 0 OR ul\.input_tokens \+ ul\.output_tokens \+ ul\.cache_creation_tokens \+ ul\.cache_read_tokens > 0\) AND ul\.user_id = \$2 AND ul\.created_at >= \$3 AND ul\.created_at < \$4.*ORDER BY`
	mock.ExpectQuery(queryPattern).
		WithArgs("America/New_York", int64(42), start, end).
		WillReturnRows(sqlmock.NewRows([]string{"activity_date", "requests", "total_tokens", "actual_cost"}).
			AddRow("2026-08-01", int64(3), int64(45), 0).
			AddRow("2026-08-02", int64(1), int64(7), 0.2))

	items, err := repo.GetUserDailyActivity(context.Background(), 42, "America/New_York", start, end)
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, "2026-08-01", items[0].Date)
	require.Equal(t, int64(3), items[0].Requests)
	require.Equal(t, int64(45), items[0].TotalTokens)
	require.Zero(t, items[0].ActualCost, "zero-cost usage with successful requests and tokens must remain in activity")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGetUserDailyActivityReturnsEmptySlice(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	repo := newUserUsageActivityRepositoryWithSQL(db)
	start := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	mock.ExpectQuery(`(?s)FROM usage_logs ul.*WHERE \(ul\.actual_cost > 0 OR ul\.input_tokens \+ ul\.output_tokens \+ ul\.cache_creation_tokens \+ ul\.cache_read_tokens > 0\) AND ul\.user_id = \$2 AND ul\.created_at >= \$3 AND ul\.created_at < \$4`).
		WithArgs("UTC", int64(7), start, end).
		WillReturnRows(sqlmock.NewRows([]string{"activity_date", "requests", "total_tokens", "actual_cost"}))

	items, err := repo.GetUserDailyActivity(context.Background(), 7, "UTC", start, end)
	require.NoError(t, err)
	require.NotNil(t, items)
	require.Empty(t, items)
	require.NoError(t, mock.ExpectationsWereMet())
}
