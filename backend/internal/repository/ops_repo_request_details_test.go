package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestOpsRepositoryListRequestDetails_LatencySort(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sort  string
		order string
	}{
		{name: "TTFT", sort: "ttft_desc", order: "first_token_ms DESC NULLS LAST, created_at DESC"},
		{name: "duration", sort: "duration_desc", order: "duration_ms DESC NULLS LAST, created_at DESC"},
		{name: "default", order: "created_at DESC"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newSQLMock(t)
			repo := &opsRepository{db: db}
			start := time.Date(2026, 9, 10, 0, 0, 0, 0, time.UTC)
			end := start.Add(time.Hour)
			filter := &service.OpsRequestDetailFilter{
				StartTime: &start,
				EndTime:   &end,
				Sort:      tc.sort,
				Page:      2,
				PageSize:  10,
			}

			mock.ExpectQuery(`SELECT COUNT\(1\) FROM combined`).
				WithArgs(start, end).
				WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(13))
			rows := sqlmock.NewRows([]string{
				"kind", "created_at", "request_id", "platform", "model", "duration_ms", "first_token_ms",
				"first_byte_ms", "auth_latency_ms", "routing_latency_ms", "gateway_prepare_latency_ms", "upstream_latency_ms", "stream_first_event_ms",
				"status_code", "error_id", "phase", "severity", "message", "user_id", "user_email", "api_key_id", "api_key_name", "account_id", "account_name", "group_id", "group_name", "stream",
			}).
				AddRow("success", start, "req-slow", "openai", "gpt-5.5", 12000, 800, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, 1, "", 2, "", 3, "", 4, "", true).
				AddRow("error", start, "req-zero", "openai", "gpt-5.5", 9000, 0, nil, nil, nil, nil, nil, nil, 502, 5, "upstream", "error", "failed", 1, "", 2, "", 3, "", 4, "", true).
				AddRow("success", start, "req-missing", "openai", "gpt-5.5", 5000, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, 1, "", 2, "", 3, "", 4, "", false)
			mock.ExpectQuery(`(?s)ul\.first_token_ms AS first_token_ms.*o\.time_to_first_token_ms AS first_token_ms.*SELECT.*duration_ms,\s+first_token_ms,.*ORDER BY `+tc.order+`\s+LIMIT \$3 OFFSET \$4`).
				WithArgs(start, end, 10, 10).
				WillReturnRows(rows)

			items, total, err := repo.ListRequestDetails(context.Background(), filter)
			require.NoError(t, err)
			require.EqualValues(t, 13, total)
			require.Len(t, items, 3)
			require.NotNil(t, items[0].FirstTokenMs)
			require.Equal(t, 800, *items[0].FirstTokenMs)
			require.Equal(t, 12000, *items[0].DurationMs)
			require.NotNil(t, items[1].FirstTokenMs)
			require.Zero(t, *items[1].FirstTokenMs)
			require.Nil(t, items[2].FirstTokenMs)
			require.Equal(t, items[0].FirstTokenMs, items[0].TTFTMs)
			require.Equal(t, items[1].FirstTokenMs, items[1].TTFTMs)
			require.Nil(t, items[2].TTFTMs)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestOpsRepository_ListRequestDetails_ReadsDisplayFields(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer db.Close()

	repo := &opsRepository{db: db}
	start := time.Date(2026, 5, 7, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	filter := &service.OpsRequestDetailFilter{
		StartTime: &start,
		EndTime:   &end,
		Page:      1,
		PageSize:  10,
	}

	mock.ExpectQuery(`SELECT COUNT\(1\) FROM combined`).WithArgs(start, end).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))

	rows := sqlmock.NewRows([]string{
		"kind",
		"created_at",
		"request_id",
		"platform",
		"model",
		"duration_ms",
		"first_token_ms",
		"first_byte_ms",
		"auth_latency_ms",
		"routing_latency_ms",
		"gateway_prepare_latency_ms",
		"upstream_latency_ms",
		"stream_first_event_ms",
		"status_code",
		"error_id",
		"phase",
		"severity",
		"message",
		"user_id",
		"user_email",
		"api_key_id",
		"api_key_name",
		"account_id",
		"account_name",
		"group_id",
		"group_name",
		"stream",
	}).AddRow(
		"error",
		start.Add(5*time.Minute),
		"req-1",
		"openai",
		"gpt-5",
		sql.NullInt64{Int64: 1200, Valid: true},
		sql.NullInt64{Int64: 300, Valid: true},
		sql.NullInt64{Int64: 180, Valid: true},
		sql.NullInt64{},
		sql.NullInt64{},
		sql.NullInt64{},
		sql.NullInt64{},
		sql.NullInt64{Int64: 240, Valid: true},
		sql.NullInt64{Int64: 500, Valid: true},
		sql.NullInt64{Int64: 42, Valid: true},
		"upstream",
		"high",
		"boom",
		sql.NullInt64{Int64: 9, Valid: true},
		"user@example.com",
		sql.NullInt64{Int64: 8, Valid: true},
		"key-a",
		sql.NullInt64{Int64: 7, Valid: true},
		"account-a",
		sql.NullInt64{Int64: 6, Valid: true},
		"group-a",
		true,
	)
	mock.ExpectQuery(`(?s)SELECT\s+kind,.*first_token_ms,\s+first_byte_ms,.*stream_first_event_ms.*FROM combined.*ORDER BY created_at DESC.*LIMIT \$3 OFFSET \$4`).WithArgs(start, end, 10, 0).WillReturnRows(rows)

	items, total, err := repo.ListRequestDetails(context.Background(), filter)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	require.Equal(t, "user@example.com", items[0].UserEmail)
	require.Equal(t, "key-a", items[0].APIKeyName)
	require.Equal(t, "account-a", items[0].AccountName)
	require.Equal(t, "group-a", items[0].GroupName)
	require.NotNil(t, items[0].FirstTokenMs)
	require.Equal(t, 300, *items[0].FirstTokenMs)
	require.NotNil(t, items[0].TTFTMs)
	require.Equal(t, 300, *items[0].TTFTMs)
	require.NotNil(t, items[0].FirstByteMs)
	require.Equal(t, 180, *items[0].FirstByteMs)
	require.NotNil(t, items[0].StreamFirstEventMs)
	require.Equal(t, 240, *items[0].StreamFirstEventMs)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsRepository_ListRequestDetails_AllKindUsesDashboardErrorScope(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer db.Close()

	repo := &opsRepository{db: db}
	start := time.Date(2026, 5, 7, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	filter := &service.OpsRequestDetailFilter{
		StartTime: &start,
		EndTime:   &end,
		Kind:      "all",
		Page:      1,
		PageSize:  10,
	}

	const allErrorRowsPattern = `(?s)FROM ops_error_logs o.*AND COALESCE\(o\.status_code, 0\) >= 400\s+AND COALESCE\(o\.is_count_tokens,\s*false\) = false\s+AND COALESCE\(o\.rectifier_retry_count, 0\) = 0\s*\)\s*SELECT COUNT\(1\) FROM combined`

	mock.ExpectQuery(allErrorRowsPattern).
		WithArgs(start, end).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))

	rows := sqlmock.NewRows([]string{
		"kind",
		"created_at",
		"request_id",
		"platform",
		"model",
		"duration_ms",
		"first_token_ms",
		"first_byte_ms",
		"auth_latency_ms",
		"routing_latency_ms",
		"gateway_prepare_latency_ms",
		"upstream_latency_ms",
		"stream_first_event_ms",
		"status_code",
		"error_id",
		"phase",
		"severity",
		"message",
		"user_id",
		"user_email",
		"api_key_id",
		"api_key_name",
		"account_id",
		"account_name",
		"group_id",
		"group_name",
		"stream",
	})
	mock.ExpectQuery(`(?s)FROM ops_error_logs o.*AND COALESCE\(o\.status_code, 0\) >= 400\s+AND COALESCE\(o\.is_count_tokens,\s*false\) = false\s+AND COALESCE\(o\.rectifier_retry_count, 0\) = 0\s*\)\s*SELECT\s+kind,.*FROM combined\s+ORDER BY created_at DESC.*LIMIT \$3 OFFSET \$4`).
		WithArgs(start, end, 10, 0).
		WillReturnRows(rows)

	items, total, err := repo.ListRequestDetails(context.Background(), filter)
	require.NoError(t, err)
	require.Equal(t, int64(0), total)
	require.Empty(t, items)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsRepository_ListRequestDetails_ErrorKindUsesSLAScope(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer db.Close()

	repo := &opsRepository{db: db}
	start := time.Date(2026, 5, 7, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	filter := &service.OpsRequestDetailFilter{
		StartTime: &start,
		EndTime:   &end,
		Kind:      string(service.OpsRequestKindError),
		Page:      1,
		PageSize:  10,
	}

	const slaErrorFilterPattern = `(?s)FROM ops_error_logs o.*AND COALESCE\(o\.status_code, 0\) >= 400\s+AND COALESCE\(o\.is_count_tokens,\s*false\) = false\s+AND COALESCE\(o\.rectifier_retry_count, 0\) = 0\s+AND COALESCE\(o\.is_business_limited,\s*false\) = false\s+AND COALESCE\(NULLIF\(o\.upstream_status_code, 0\),.*jsonb_array_elements.*NULLIF\(o\.status_code, 0\), 0\) NOT IN \(429, 529\)`

	mock.ExpectQuery(slaErrorFilterPattern+`.*SELECT COUNT\(1\) FROM combined WHERE kind = \$3`).
		WithArgs(start, end, string(service.OpsRequestKindError)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))

	rows := sqlmock.NewRows([]string{
		"kind",
		"created_at",
		"request_id",
		"platform",
		"model",
		"duration_ms",
		"first_token_ms",
		"first_byte_ms",
		"auth_latency_ms",
		"routing_latency_ms",
		"gateway_prepare_latency_ms",
		"upstream_latency_ms",
		"stream_first_event_ms",
		"status_code",
		"error_id",
		"phase",
		"severity",
		"message",
		"user_id",
		"user_email",
		"api_key_id",
		"api_key_name",
		"account_id",
		"account_name",
		"group_id",
		"group_name",
		"stream",
	})
	mock.ExpectQuery(slaErrorFilterPattern+`.*SELECT\s+kind,.*FROM combined\s+WHERE kind = \$3.*ORDER BY created_at DESC.*LIMIT \$4 OFFSET \$5`).
		WithArgs(start, end, string(service.OpsRequestKindError), 10, 0).
		WillReturnRows(rows)

	items, total, err := repo.ListRequestDetails(context.Background(), filter)
	require.NoError(t, err)
	require.Equal(t, int64(0), total)
	require.Empty(t, items)
	require.NoError(t, mock.ExpectationsWereMet())
}
