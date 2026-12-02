//go:build unit

package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestOpsRepository_GetErrorLogByID_ReadsExtendedLatencyFields(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer db.Close()

	repo := &opsRepository{db: db}
	now := time.Now().UTC()

	rows := sqlmock.NewRows([]string{
		"id",
		"created_at",
		"error_phase",
		"error_type",
		"error_owner",
		"error_source",
		"severity",
		"status_code",
		"platform",
		"model",
		"resolved",
		"resolved_at",
		"resolved_by_user_id",
		"client_request_id",
		"request_id",
		"error_message",
		"error_body",
		"upstream_status_code",
		"upstream_error_message",
		"upstream_error_detail",
		"upstream_errors",
		"is_business_limited",
		"user_id",
		"user_email",
		"api_key_id",
		"account_id",
		"account_name",
		"group_id",
		"group_name",
		"client_ip",
		"request_path",
		"stream",
		"inbound_endpoint",
		"upstream_endpoint",
		"requested_model",
		"upstream_model",
		"request_type",
		"user_agent",
		"rectifier_retry_count",
		"auth_latency_ms",
		"routing_latency_ms",
		"gateway_prepare_latency_ms",
		"upstream_latency_ms",
		"response_latency_ms",
		"time_to_first_token_ms",
		"first_byte_latency_ms",
		"stream_first_event_latency_ms",
		"api_key_prefix",
		"detail_api_key_name",
		"detail_api_key_deleted_at",
	}).AddRow(
		int64(1),
		now,
		"auth",
		"api_error",
		"upstream",
		"openai",
		"high",
		int64(401),
		"openai",
		"gpt-5",
		false,
		sql.NullTime{},
		sql.NullInt64{},
		"client-req",
		"req-1",
		"boom",
		"body",
		sql.NullInt64{Int64: 401, Valid: true},
		"unauthorized",
		"detail",
		"[]",
		false,
		sql.NullInt64{Int64: 9, Valid: true},
		"user@example.com",
		sql.NullInt64{Int64: 8, Valid: true},
		sql.NullInt64{Int64: 7, Valid: true},
		"account-a",
		sql.NullInt64{Int64: 6, Valid: true},
		"group-a",
		sql.NullString{String: "127.0.0.1", Valid: true},
		"/v1/chat/completions",
		true,
		"/inbound",
		"/upstream",
		"gpt-5",
		"gpt-5-upstream",
		sql.NullInt64{Int64: 2, Valid: true},
		"ua",
		sql.NullInt64{Int64: 4, Valid: true},
		sql.NullInt64{Int64: 11, Valid: true},
		sql.NullInt64{Int64: 22, Valid: true},
		sql.NullInt64{Int64: 33, Valid: true},
		sql.NullInt64{Int64: 44, Valid: true},
		sql.NullInt64{Int64: 55, Valid: true},
		sql.NullInt64{Int64: 66, Valid: true},
		sql.NullInt64{Int64: 67, Valid: true},
		sql.NullInt64{Int64: 77, Valid: true},
		"sk-active",
		"key-a",
		sql.NullTime{},
	)

	mock.ExpectQuery("SELECT").WithArgs(int64(1)).WillReturnRows(rows)

	out, err := repo.GetErrorLogByID(context.Background(), 1)
	require.NoError(t, err)
	require.NotNil(t, out.GatewayPrepareLatencyMs)
	require.Equal(t, int64(33), *out.GatewayPrepareLatencyMs)
	require.NotNil(t, out.FirstByteLatencyMs)
	require.Equal(t, int64(67), *out.FirstByteLatencyMs)
	require.NotNil(t, out.StreamFirstEventLatencyMs)
	require.Equal(t, int64(77), *out.StreamFirstEventLatencyMs)
	require.Equal(t, "user@example.com", out.UserEmail)
	require.Equal(t, "key-a", out.APIKeyName)
	require.Equal(t, "group-a", out.GroupName)
	require.EqualValues(t, 4, out.RectifierRetryCount)
	require.NoError(t, mock.ExpectationsWereMet())
}
