package repository

import (
	"context"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

func (r *usageLogRepository) GetUserUsageSummary(ctx context.Context, timezoneName, granularity string, groupByAPIKey bool, filters usagestats.UsageLogFilters, limit int) (rowsOut []usagestats.UserUsageSummaryRow, total *usagestats.UserUsageAggregate, truncated bool, err error) {
	bucketExpr := "date_trunc('day', ul.created_at AT TIME ZONE $1)"
	bucketFormat := "YYYY-MM-DD"
	if granularity == "hour" {
		bucketExpr = "date_trunc('hour', ul.created_at AT TIME ZONE $1)"
		bucketFormat = "YYYY-MM-DD HH24:00"
	}
	modelExpr := resolveModelDimensionExpressionWithAlias(usagestats.ModelSourceRequested, "ul")
	groupExpr, groupJoin := resolveGroupDimensionSQL(filters.GroupSource)
	apiKeySelect := ""
	apiKeyGroup := ""
	if groupByAPIKey {
		apiKeySelect = ", ul.api_key_id, COALESCE(ak.name, '')"
		apiKeyGroup = ", ul.api_key_id, ak.name"
	}

	args := []any{timezoneName}
	where, args := appendUserUsageAggregateFilters(nil, args, filters)
	query := fmt.Sprintf(`
		SELECT TO_CHAR(%s, '%s') AS bucket,
			%s, COALESCE(dimension_group.name, '')%s,
			%s AS model,
			COUNT(*),
			COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0),
			COALESCE(SUM(ul.actual_cost), 0)
		FROM usage_logs ul
		%s
		LEFT JOIN groups dimension_group ON dimension_group.id = %s
		LEFT JOIN api_keys ak ON ak.id = ul.api_key_id
		%s
		GROUP BY %s, %s, dimension_group.name%s, %s
		ORDER BY %s ASC, %s ASC%s, %s ASC
		LIMIT $%d`, bucketExpr, bucketFormat, groupExpr, apiKeySelect, modelExpr, groupJoin, groupExpr, buildWhere(where), bucketExpr, groupExpr, apiKeyGroup, modelExpr, bucketExpr, groupExpr, apiKeyGroup, modelExpr, len(args)+1)
	args = append(args, limit+1)

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, false, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			rowsOut = nil
			total = nil
		}
	}()

	rowsOut = make([]usagestats.UserUsageSummaryRow, 0)
	for rows.Next() {
		var row usagestats.UserUsageSummaryRow
		if groupByAPIKey {
			var apiKeyID int64
			var apiKeyName string
			if err = rows.Scan(&row.Bucket, &row.GroupID, &row.GroupName, &apiKeyID, &apiKeyName, &row.Model, &row.Requests, &row.TotalTokens, &row.ActualCost); err != nil {
				return nil, nil, false, err
			}
			row.APIKeyID = &apiKeyID
			row.APIKeyName = &apiKeyName
		} else if err = rows.Scan(&row.Bucket, &row.GroupID, &row.GroupName, &row.Model, &row.Requests, &row.TotalTokens, &row.ActualCost); err != nil {
			return nil, nil, false, err
		}
		rowsOut = append(rowsOut, row)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, false, err
	}
	if len(rowsOut) > limit {
		rowsOut = rowsOut[:limit]
		truncated = true
	}

	total, err = r.getUserUsageAggregateTotal(ctx, filters)
	if err != nil {
		return nil, nil, false, err
	}
	return rowsOut, total, truncated, nil
}

func (r *usageLogRepository) GetUserUsageAPIKeyBreakdown(ctx context.Context, filters usagestats.UsageLogFilters, limit int) (rowsOut []usagestats.UserUsageAPIKeyRow, total *usagestats.UserUsageAggregate, truncated bool, err error) {
	where, args := appendUserUsageAggregateFilters(nil, nil, filters)
	where, args = appendGroupDimensionWhereCondition(where, args, filters.GroupSource, filters.GroupDimensionID)
	groupExpr, groupJoin := resolveGroupDimensionSQL(filters.GroupSource)
	query := fmt.Sprintf(`
		SELECT %s, COALESCE(dimension_group.name, ''), ul.api_key_id, COALESCE(ak.name, ''),
			COUNT(*),
			COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0),
			COALESCE(SUM(ul.total_cost), 0),
			COALESCE(SUM(ul.actual_cost), 0)
		FROM usage_logs ul
		%s
		LEFT JOIN groups dimension_group ON dimension_group.id = %s
		LEFT JOIN api_keys ak ON ak.id = ul.api_key_id
		%s
		GROUP BY %s, dimension_group.name, ul.api_key_id, ak.name
		ORDER BY %s ASC, COALESCE(SUM(ul.actual_cost), 0) DESC, ul.api_key_id ASC
		LIMIT $%d`, groupExpr, groupJoin, groupExpr, buildWhere(where), groupExpr, groupExpr, len(args)+1)
	args = append(args, limit+1)

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, false, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			rowsOut = nil
			total = nil
		}
	}()
	rowsOut = make([]usagestats.UserUsageAPIKeyRow, 0)
	for rows.Next() {
		var row usagestats.UserUsageAPIKeyRow
		if err = rows.Scan(&row.GroupID, &row.GroupName, &row.APIKeyID, &row.APIKeyName, &row.Requests, &row.TotalTokens, &row.Cost, &row.ActualCost); err != nil {
			return nil, nil, false, err
		}
		rowsOut = append(rowsOut, row)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, false, err
	}
	if len(rowsOut) > limit {
		rowsOut = rowsOut[:limit]
		truncated = true
	}
	total, err = r.getUserUsageAggregateTotal(ctx, filters)
	if err != nil {
		return nil, nil, false, err
	}
	return rowsOut, total, truncated, nil
}

func (r *usageLogRepository) getUserUsageAggregateTotal(ctx context.Context, filters usagestats.UsageLogFilters) (*usagestats.UserUsageAggregate, error) {
	where, args := appendUserUsageAggregateFilters(nil, nil, filters)
	where, args = appendGroupDimensionWhereCondition(where, args, filters.GroupSource, filters.GroupDimensionID)
	groupJoin := ""
	if filters.GroupDimensionID != nil {
		_, groupJoin = resolveGroupDimensionSQL(filters.GroupSource)
	}
	query := fmt.Sprintf(`SELECT COUNT(*),
		COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0),
		COALESCE(SUM(ul.actual_cost), 0)
		FROM usage_logs ul %s %s`, groupJoin, buildWhere(where))
	total := &usagestats.UserUsageAggregate{}
	if err := scanSingleRow(ctx, r.sql, query, args, &total.Requests, &total.TotalTokens, &total.ActualCost); err != nil {
		return nil, err
	}
	return total, nil
}

func appendUserUsageAggregateFilters(conditions []string, args []any, filters usagestats.UsageLogFilters) ([]string, []any) {
	add := func(condition string, value any) {
		conditions = append(conditions, fmt.Sprintf(condition, len(args)+1))
		args = append(args, value)
	}
	if filters.UserID > 0 {
		add("ul.user_id = $%d", filters.UserID)
	}
	if filters.APIKeyID > 0 {
		add("ul.api_key_id = $%d", filters.APIKeyID)
	}
	if filters.AccountID > 0 {
		add("ul.account_id = $%d", filters.AccountID)
	}
	if filters.GroupIDSet && filters.GroupID == 0 {
		conditions = append(conditions, "(ul.group_id IS NULL OR ul.group_id = 0)")
	} else if filters.GroupID > 0 {
		add("ul.group_id = $%d", filters.GroupID)
	}
	if requestID := strings.TrimSpace(filters.RequestID); requestID != "" {
		add("ul.request_id = $%d", requestID)
	}
	if strings.TrimSpace(filters.Model) != "" {
		add(resolveModelDimensionExpressionWithAlias(filters.ModelFilterSource, "ul")+" = $%d", filters.Model)
	}
	if filters.RequestType != nil {
		condition, values := buildRequestTypeFilterConditionWithAlias(len(args)+1, *filters.RequestType, "ul")
		conditions = append(conditions, condition)
		args = append(args, values...)
	} else if filters.Stream != nil {
		add("ul.stream = $%d", *filters.Stream)
	}
	conditions, args = appendUsageBillingSourceWhereCondition(conditions, args, filters.BillingType, filters.SubscriptionGroupID, "ul")
	conditions, args = appendUsageLogBillingModeWhereConditionWithAlias(conditions, args, filters.BillingMode, "ul")
	if filters.UpstreamModelMismatch != nil {
		conditions = append(conditions, upstreamModelMismatchCondition("ul.upstream_model_mismatch", *filters.UpstreamModelMismatch))
	}
	if filters.StartTime != nil {
		add("ul.created_at >= $%d", *filters.StartTime)
	}
	if filters.EndTime != nil {
		add("ul.created_at < $%d", *filters.EndTime)
	}
	return conditions, args
}
