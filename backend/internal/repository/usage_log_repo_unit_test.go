//go:build unit

package repository

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUsageBillingSourceWhereCondition(t *testing.T) {
	balance, subscription := int8(service.BillingTypeBalance), int8(service.BillingTypeSubscription)
	conditions, args := appendUsageBillingSourceWhereCondition(nil, nil, nil, 0, "")
	require.Empty(t, conditions)
	require.Empty(t, args)
	conditions, args = appendUsageBillingSourceWhereCondition(nil, nil, &balance, 0, "")
	require.Equal(t, []string{"billing_type = $1"}, conditions)
	require.Equal(t, []any{int16(balance)}, args)
	for _, bt := range []*int8{nil, &subscription} {
		conditions, args = appendUsageBillingSourceWhereCondition([]string{"ul.group_id = $1"}, []any{int64(2)}, bt, 41, "ul")
		require.Len(t, conditions, 3)
		require.Contains(t, strings.Join(conditions, " AND "), "ul.billing_type = $2")
		require.Contains(t, conditions[2], "us.id = ul.subscription_id AND us.group_id = $3")
		require.NotContains(t, conditions[2], "deleted_at")
		require.NotContains(t, conditions[2], "expires_at")
		require.NotContains(t, conditions[2], "status")
		require.Equal(t, []any{int64(2), int16(subscription), int64(41)}, args)
	}
}

func TestSafeDateFormat(t *testing.T) {
	tests := []struct {
		name        string
		granularity string
		expected    string
	}{
		// 合法值
		{"hour", "hour", "YYYY-MM-DD HH24:00"},
		{"day", "day", "YYYY-MM-DD"},
		{"week", "week", "IYYY-IW"},
		{"month", "month", "YYYY-MM"},

		// 非法值回退到默认
		{"空字符串", "", "YYYY-MM-DD"},
		{"未知粒度 year", "year", "YYYY-MM-DD"},
		{"未知粒度 minute", "minute", "YYYY-MM-DD"},

		// 恶意字符串
		{"SQL 注入尝试", "'; DROP TABLE users; --", "YYYY-MM-DD"},
		{"带引号", "day'", "YYYY-MM-DD"},
		{"带括号", "day)", "YYYY-MM-DD"},
		{"Unicode", "日", "YYYY-MM-DD"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := safeDateFormat(tc.granularity)
			require.Equal(t, tc.expected, got, "safeDateFormat(%q)", tc.granularity)
		})
	}
}

func TestBuildUsageLogBatchInsertQuery_UsesConflictDoNothing(t *testing.T) {
	log := &service.UsageLog{
		UserID:       1,
		APIKeyID:     2,
		AccountID:    3,
		RequestID:    "req-batch-no-update",
		Model:        "gpt-5",
		InputTokens:  10,
		OutputTokens: 5,
		TotalCost:    1.2,
		ActualCost:   1.2,
		CreatedAt:    time.Now().UTC(),
	}
	prepared := prepareUsageLogInsert(log)

	query, _ := buildUsageLogBatchInsertQuery([]string{usageLogBatchKey(log.RequestID, log.APIKeyID)}, map[string]usageLogInsertPrepared{
		usageLogBatchKey(log.RequestID, log.APIKeyID): prepared,
	})

	require.Contains(t, query, "ON CONFLICT (request_id, api_key_id) DO NOTHING")
	require.NotContains(t, strings.ToUpper(query), "DO UPDATE")
}

func TestPrepareUsageLogInsert_IncludesThinkingTokensAndSelectColumn(t *testing.T) {
	prepared := prepareUsageLogInsert(&service.UsageLog{
		UserID:         1,
		APIKeyID:       2,
		AccountID:      3,
		RequestID:      "req-thinking-tokens",
		Model:          "gpt-5-thinking",
		RequestedModel: "gpt-5-thinking",
		InputTokens:    10,
		OutputTokens:   50,
		ThinkingTokens: 12,
		TotalCost:      1.2,
		ActualCost:     1.2,
		BillingType:    int8(service.BillingTypeBalance),
		RequestType:    service.RequestTypeSync,
		CreatedAt:      time.Now().UTC(),
	})

	require.Contains(t, usageLogSelectColumns, "output_tokens, thinking_tokens, cache_creation_tokens")
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))
	require.Equal(t, 12, prepared.args[usageLogInsertArgIndex(t, "thinking_tokens")])
}

func TestPrepareUsageLogInsert_IncludesInputMediaCounts(t *testing.T) {
	prepared := prepareUsageLogInsert(&service.UsageLog{
		UserID:          1,
		APIKeyID:        2,
		AccountID:       3,
		RequestID:       "req-input-media-counts",
		Model:           "gpt-image-2",
		RequestedModel:  "gpt-image-2",
		ImageCount:      2,
		ImageInputCount: 10,
		FileInputCount:  3,
		TotalCost:       1.2,
		ActualCost:      1.2,
		BillingType:     int8(service.BillingTypeBalance),
		RequestType:     service.RequestTypeSync,
		CreatedAt:       time.Now().UTC(),
	})

	require.Contains(t, usageLogSelectColumns, "image_count, image_input_count, file_input_count")
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))
	require.Equal(t, 10, prepared.args[usageLogInsertArgIndex(t, "image_input_count")])
	require.Equal(t, 3, prepared.args[usageLogInsertArgIndex(t, "file_input_count")])
}

func TestPrepareUsageLogInsert_IncludesAccountStatsCostAndSelectColumn(t *testing.T) {
	accountStatsCost := 1.23
	prepared := prepareUsageLogInsert(&service.UsageLog{
		UserID:           1,
		APIKeyID:         2,
		AccountID:        3,
		RequestID:        "req-account-stats-cost",
		Model:            "gpt-5",
		RequestedModel:   "gpt-5",
		InputTokens:      10,
		OutputTokens:     5,
		TotalCost:        1.2,
		ActualCost:       1.2,
		AccountStatsCost: &accountStatsCost,
		BillingType:      int8(service.BillingTypeBalance),
		RequestType:      service.RequestTypeSync,
		CreatedAt:        time.Now().UTC(),
	})

	require.Contains(t, usageLogSelectColumns, "account_stats_cost")
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))

	got, ok := prepared.args[usageLogInsertArgIndex(t, "account_stats_cost")].(sql.NullFloat64)
	require.True(t, ok)
	require.True(t, got.Valid)
	require.Equal(t, accountStatsCost, got.Float64)
}

func TestPrepareUsageLogInsert_IncludesUpstreamUsageFields(t *testing.T) {
	quantity := 2.5
	unit := "kiro_credit"
	usdPerUnit := 0.04
	source := "metering_event"
	prepared := prepareUsageLogInsert(&service.UsageLog{
		UserID:                  1,
		APIKeyID:                2,
		AccountID:               3,
		RequestID:               "req-upstream-usage",
		Model:                   "claude-sonnet-4-6",
		RequestedModel:          "claude-sonnet-4-6",
		TotalCost:               0.1,
		ActualCost:              0.1,
		UpstreamUsageQuantity:   &quantity,
		UpstreamUsageUnit:       &unit,
		UpstreamUsageUSDPerUnit: &usdPerUnit,
		UpstreamUsageSource:     &source,
		BillingType:             int8(service.BillingTypeBalance),
		RequestType:             service.RequestTypeSync,
		CreatedAt:               time.Now().UTC(),
	})

	require.Contains(t, usageLogSelectColumns, "upstream_usage_quantity")
	require.Contains(t, usageLogSelectColumns, "upstream_usage_unit")
	require.Contains(t, usageLogSelectColumns, "upstream_usage_usd_per_unit")
	require.Contains(t, usageLogSelectColumns, "upstream_usage_source")
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))

	gotQuantity, ok := prepared.args[usageLogInsertArgIndex(t, "upstream_usage_quantity")].(sql.NullFloat64)
	require.True(t, ok)
	require.True(t, gotQuantity.Valid)
	require.Equal(t, quantity, gotQuantity.Float64)
	gotUnit, ok := prepared.args[usageLogInsertArgIndex(t, "upstream_usage_unit")].(sql.NullString)
	require.True(t, ok)
	require.True(t, gotUnit.Valid)
	require.Equal(t, unit, gotUnit.String)
	gotUSDPerUnit, ok := prepared.args[usageLogInsertArgIndex(t, "upstream_usage_usd_per_unit")].(sql.NullFloat64)
	require.True(t, ok)
	require.True(t, gotUSDPerUnit.Valid)
	require.Equal(t, usdPerUnit, gotUSDPerUnit.Float64)
	gotSource, ok := prepared.args[usageLogInsertArgIndex(t, "upstream_usage_source")].(sql.NullString)
	require.True(t, ok)
	require.True(t, gotSource.Valid)
	require.Equal(t, source, gotSource.String)
}

func usageLogInsertArgIndex(t *testing.T, column string) int {
	t.Helper()
	for i, selectedColumn := range strings.Split(usageLogSelectColumns, ",") {
		if strings.TrimSpace(selectedColumn) == column {
			require.Greater(t, i, 0, "usage log insert args omit only the selected id column")
			return i - 1
		}
	}
	require.Failf(t, "usage log column not found", "column %q not found in usageLogSelectColumns", column)
	return -1
}

func TestBuildUsageLogBatchInsertQuery_IncludesLatencyColumns(t *testing.T) {
	authLatency := 11
	routingLatency := 22
	gatewayPrepareLatency := 33
	upstreamLatency := 44
	streamFirstEvent := 55
	log := &service.UsageLog{
		UserID:                  1,
		APIKeyID:                2,
		AccountID:               3,
		RequestID:               "req-batch-latency",
		Model:                   "gpt-5",
		RequestedModel:          "gpt-5",
		InputTokens:             10,
		OutputTokens:            5,
		TotalCost:               1.2,
		ActualCost:              1.2,
		AuthLatencyMs:           &authLatency,
		RoutingLatencyMs:        &routingLatency,
		GatewayPrepareLatencyMs: &gatewayPrepareLatency,
		UpstreamLatencyMs:       &upstreamLatency,
		StreamFirstEventMs:      &streamFirstEvent,
		CreatedAt:               time.Now().UTC(),
	}
	prepared := prepareUsageLogInsert(log)
	batchQuery, args := buildUsageLogBatchInsertQuery([]string{usageLogBatchKey(log.RequestID, log.APIKeyID)}, map[string]usageLogInsertPrepared{
		usageLogBatchKey(log.RequestID, log.APIKeyID): prepared,
	})
	bestEffortQuery, bestEffortArgs := buildUsageLogBestEffortInsertQuery([]usageLogInsertPrepared{prepared})

	require.Contains(t, batchQuery, "account_stats_cost,\n\t\t\tupstream_usage_quantity")
	require.Contains(t, batchQuery, "stream_first_event_ms,\n\t\t\tupstream_request_id,\n\t\t\tcontext_usage_percentage,\n\t\t\tsession_id,\n\t\t\tnative_compaction_v2,\n\t\t\tcache_creation_30m_tokens,\n\t\t\tcache_creation_12h_tokens,\n\t\t\tcreated_at")
	require.Contains(t, bestEffortQuery, "account_stats_cost,\n\t\t\tupstream_usage_quantity")
	require.Contains(t, bestEffortQuery, "stream_first_event_ms,\n\t\t\tupstream_request_id,\n\t\t\tcontext_usage_percentage,\n\t\t\tsession_id,\n\t\t\tnative_compaction_v2,\n\t\t\tcache_creation_30m_tokens,\n\t\t\tcache_creation_12h_tokens,\n\t\t\tcreated_at")
	require.Len(t, args, 1+len(usageLogInsertArgTypes))
	require.Len(t, bestEffortArgs, len(usageLogInsertArgTypes))
}
