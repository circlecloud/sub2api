package repository

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestQuotaPredictionIntervalSQL(t *testing.T) {
	matcher := sqlmock.QueryMatcherFunc(func(expected, actual string) error {
		if err := (accountDisplayCostQueryMatcher{}).Match(expected, actual); err != nil {
			return err
		}
		for _, part := range []string{"ul.account_id = $1 AND ul.created_at >= $2 AND ul.created_at < $3", "ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens", "COALESCE(ul.account_stats_cost, ul.total_cost) * COALESCE(ul.account_rate_multiplier, 1)", "SUM(ul.total_cost)"} {
			if !strings.Contains(actual, part) {
				return fmt.Errorf("missing %s", part)
			}
		}
		return nil
	})
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	defer db.Close()
	repo := newUsageLogRepositoryWithSQL(nil, db)
	ctx := context.Background()
	start := time.Date(2026, 9, 1, 0, 0, 0, 123, time.UTC)
	end := start.Add(time.Hour + time.Second)
	mock.ExpectQuery("interval").WithArgs(int64(17), start, end).WillReturnRows(sqlmock.NewRows([]string{"requests", "tokens", "cost", "standard_cost", "user_cost"}).AddRow(400, 40000, 40, 20, 4))
	stats, err := repo.GetAccountUsagePredictionInterval(ctx, 17, start, end)
	require.NoError(t, err)
	require.Equal(t, int64(400), stats.Requests)
	require.Equal(t, int64(40000), stats.Tokens)
	require.Equal(t, 40.0, stats.Cost)
	require.Equal(t, 20.0, stats.StandardCost)
	require.Equal(t, 4.0, stats.UserCost)
	// Empty completed intervals are actual zero usage, not missing aggregates.
	mock.ExpectQuery("interval").WithArgs(int64(17), start, end).WillReturnRows(sqlmock.NewRows([]string{"requests", "tokens", "cost", "standard_cost", "user_cost"}).AddRow(0, 0, 0, 0, 0))
	empty, err := repo.GetAccountUsagePredictionInterval(ctx, 17, start, end)
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Zero(t, empty.Requests)
	mock.ExpectQuery("interval").WithArgs(int64(17), start, end).WillReturnError(fmt.Errorf("database unavailable"))
	missing, err := repo.GetAccountUsagePredictionInterval(ctx, 17, start, end)
	require.Error(t, err)
	require.Nil(t, missing)
	_, err = repo.GetAccountUsagePredictionInterval(ctx, 17, start, start)
	require.Error(t, err)
	_, err = repo.GetAccountUsagePredictionInterval(ctx, 17, end, start)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
