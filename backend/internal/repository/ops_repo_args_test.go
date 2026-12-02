//go:build unit

package repository

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestOpsInsertErrorLogArgsPreservesExplicitZeroUpstreamStatus(t *testing.T) {
	zero := 0
	args := opsInsertErrorLogArgs(&service.OpsInsertErrorLogInput{UpstreamStatusCode: &zero})

	require.Len(t, args, 42)
	encoded, ok := args[27].(sql.NullInt64)
	require.True(t, ok)
	require.True(t, encoded.Valid)
	require.Zero(t, encoded.Int64)
}

func TestOpsInsertErrorLogSQLAndArgsMatchFinalSafeContract(t *testing.T) {
	expectedColumns := []string{
		"request_id",
		"client_request_id",
		"user_id",
		"api_key_id",
		"account_id",
		"group_id",
		"client_ip",
		"platform",
		"model",
		"request_path",
		"stream",
		"inbound_endpoint",
		"upstream_endpoint",
		"requested_model",
		"upstream_model",
		"request_type",
		"user_agent",
		"error_phase",
		"error_type",
		"severity",
		"status_code",
		"is_business_limited",
		"is_count_tokens",
		"error_message",
		"error_body",
		"error_source",
		"error_owner",
		"upstream_status_code",
		"upstream_error_message",
		"upstream_error_detail",
		"upstream_errors",
		"rectifier_retry_count",
		"auth_latency_ms",
		"routing_latency_ms",
		"gateway_prepare_latency_ms",
		"upstream_latency_ms",
		"response_latency_ms",
		"time_to_first_token_ms",
		"first_byte_latency_ms",
		"stream_first_event_latency_ms",
		"created_at",
		"api_key_prefix",
	}
	expectedPlaceholders := make([]string, len(expectedColumns))
	for i := range expectedPlaceholders {
		expectedPlaceholders[i] = fmt.Sprintf("$%d", i+1)
	}

	require.Equal(t, expectedColumns, opsCommaSeparatedSection(t, insertOpsErrorLogSQL, "INSERT INTO ops_error_logs (", ") VALUES ("))
	require.Equal(t, expectedPlaceholders, opsCommaSeparatedSection(t, insertOpsErrorLogSQL, ") VALUES (", ")"))

	requestType := int16(3)
	upstreamStatus := 0
	upstreamErrors := `[{"upstream_status_code":503}]`
	authLatency := int64(11)
	routingLatency := int64(12)
	gatewayPrepareLatency := int64(13)
	upstreamLatency := int64(14)
	responseLatency := int64(15)
	ttft := int64(16)
	firstByteLatency := int64(17)
	streamFirstEventLatency := int64(18)
	createdAt := time.Date(2026, time.July, 19, 12, 0, 0, 0, time.UTC)
	args := opsInsertErrorLogArgs(&service.OpsInsertErrorLogInput{
		InboundEndpoint:          "/v1/responses",
		UpstreamEndpoint:         "/v1/responses",
		RequestedModel:           "requested-model",
		UpstreamModel:            "upstream-model",
		RequestType:              &requestType,
		UserAgent:                "contract-test",
		UpstreamStatusCode:       &upstreamStatus,
		UpstreamErrorsJSON:       &upstreamErrors,
		RectifierRetryCount:      2,
		AuthLatencyMs:            &authLatency,
		RoutingLatencyMs:         &routingLatency,
		GatewayPrepareLatencyMs:  &gatewayPrepareLatency,
		UpstreamLatencyMs:        &upstreamLatency,
		ResponseLatencyMs:        &responseLatency,
		TimeToFirstTokenMs:       &ttft,
		FirstByteLatencyMs:       &firstByteLatency,
		StreamFirstEventLatencyMs: &streamFirstEventLatency,
		CreatedAt:                createdAt,
		APIKeyPrefix:             "sk-safe1",
	})

	require.Len(t, args, len(expectedColumns))
	require.Equal(t, sql.NullString{String: "/v1/responses", Valid: true}, args[11])
	require.Equal(t, sql.NullString{String: "/v1/responses", Valid: true}, args[12])
	require.Equal(t, sql.NullString{String: "requested-model", Valid: true}, args[13])
	require.Equal(t, sql.NullString{String: "upstream-model", Valid: true}, args[14])
	require.Equal(t, sql.NullInt64{Int64: 3, Valid: true}, args[15])
	require.Equal(t, sql.NullString{String: "contract-test", Valid: true}, args[16])
	require.Equal(t, sql.NullInt64{Int64: 0, Valid: true}, args[27])
	require.Equal(t, sql.NullString{String: upstreamErrors, Valid: true}, args[30])
	require.EqualValues(t, 2, args[31])
	require.Equal(t, sql.NullInt64{Int64: authLatency, Valid: true}, args[32])
	require.Equal(t, sql.NullInt64{Int64: routingLatency, Valid: true}, args[33])
	require.Equal(t, sql.NullInt64{Int64: gatewayPrepareLatency, Valid: true}, args[34])
	require.Equal(t, sql.NullInt64{Int64: upstreamLatency, Valid: true}, args[35])
	require.Equal(t, sql.NullInt64{Int64: responseLatency, Valid: true}, args[36])
	require.Equal(t, sql.NullInt64{Int64: ttft, Valid: true}, args[37])
	require.Equal(t, sql.NullInt64{Int64: firstByteLatency, Valid: true}, args[38])
	require.Equal(t, sql.NullInt64{Int64: streamFirstEventLatency, Valid: true}, args[39])
	require.Equal(t, createdAt, args[40])
	require.Equal(t, sql.NullString{String: "sk-safe1", Valid: true}, args[41])
}

func opsCommaSeparatedSection(t *testing.T, value, start, end string) []string {
	t.Helper()
	startIndex := strings.Index(value, start)
	require.NotEqual(t, -1, startIndex)
	startIndex += len(start)
	endOffset := strings.Index(value[startIndex:], end)
	require.NotEqual(t, -1, endOffset)

	rawItems := strings.Split(value[startIndex:startIndex+endOffset], ",")
	items := make([]string, 0, len(rawItems))
	for _, rawItem := range rawItems {
		if item := strings.TrimSpace(rawItem); item != "" {
			items = append(items, item)
		}
	}
	return items
}

func TestOpsNullableIntPointerDistinguishesNilZeroAndStatus(t *testing.T) {
	missing := opsNullableIntPointer(nil).(sql.NullInt64)
	require.False(t, missing.Valid)

	zeroValue := 0
	zero := opsNullableIntPointer(&zeroValue).(sql.NullInt64)
	require.True(t, zero.Valid)
	require.Zero(t, zero.Int64)

	statusValue := 503
	status := opsNullableIntPointer(&statusValue).(sql.NullInt64)
	require.True(t, status.Valid)
	require.EqualValues(t, 503, status.Int64)
}
