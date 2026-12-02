package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type userUsageActivityRepository struct {
	sql sqlExecutor
}

func NewUserUsageActivityRepository(sqlDB *sql.DB) service.UserUsageActivityRepository {
	return &userUsageActivityRepository{sql: sqlDB}
}

func newUserUsageActivityRepositoryWithSQL(sqlq sqlExecutor) *userUsageActivityRepository {
	return &userUsageActivityRepository{sql: sqlq}
}

// GetUserDailyActivity aggregates one row per timezone-local natural day for [start, end).
func (r *userUsageActivityRepository) GetUserDailyActivity(ctx context.Context, userID int64, timezoneName string, start, end time.Time) (items []usagestats.UserDailyActivity, err error) {
	filters := usagestats.UsageLogFilters{
		UserID:    userID,
		StartTime: &start,
		EndTime:   &end,
	}
	conditions, args := appendUserUsageAggregateFilters([]string{
		"(ul.actual_cost > 0 OR ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens > 0)",
	}, []any{timezoneName}, filters)
	bucketExpr := "date_trunc('day', ul.created_at AT TIME ZONE $1)"
	query := fmt.Sprintf(`
		SELECT TO_CHAR(%s, 'YYYY-MM-DD') AS activity_date,
			COUNT(*) AS requests,
			COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0) AS total_tokens,
			COALESCE(SUM(ul.actual_cost), 0) AS actual_cost
		FROM usage_logs ul
		%s
		GROUP BY %s
		ORDER BY %s ASC`, bucketExpr, buildWhere(conditions), bucketExpr, bucketExpr)

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			items = nil
		}
	}()

	items = make([]usagestats.UserDailyActivity, 0)
	for rows.Next() {
		var item usagestats.UserDailyActivity
		if err = rows.Scan(&item.Date, &item.Requests, &item.TotalTokens, &item.ActualCost); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
