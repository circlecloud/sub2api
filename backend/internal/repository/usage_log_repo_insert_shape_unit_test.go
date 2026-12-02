//go:build unit

package repository

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

var (
	usageLogStaticInsertShapeRe = regexp.MustCompile(`(?s)INSERT INTO usage_logs \((.*?)\) VALUES \((.*?)\)`)
	usageLogPlaceholderRe       = regexp.MustCompile(`\$(\d+)`)
)

// newSQLCapturingMock 返回把实际下发 SQL 记录到 captured 的 sqlmock；语句一律视为匹配，
// 参数仍由 WithArgs 校验。
func newSQLCapturingMock(t *testing.T, captured *[]string) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	matcher := sqlmock.QueryMatcherFunc(func(_, actualSQL string) error {
		*captured = append(*captured, actualSQL)
		return nil
	})
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db, mock
}

// requireStaticInsertMatchesArgTypes 断言手写的 INSERT：列清单长度与 VALUES 占位符数量
// 都等于 usageLogInsertArgTypes，且占位符恰为 $1..$N 各出现一次。
func requireStaticInsertMatchesArgTypes(t *testing.T, query string) {
	t.Helper()
	m := usageLogStaticInsertShapeRe.FindStringSubmatch(query)
	require.Len(t, m, 3, "unrecognised INSERT shape:\n%s", query)

	require.Equal(t, expectedUsageLogInsertColumns(), splitUsageLogColumns(m[1]))
	want := len(usageLogInsertArgTypes)
	columns := 0
	for _, col := range strings.Split(m[1], ",") {
		if strings.TrimSpace(col) != "" {
			columns++
		}
	}
	require.Equal(t, want, columns, "INSERT column list must match usageLogInsertArgTypes")

	seen := make(map[int]struct{}, want)
	for pos, ph := range usageLogPlaceholderRe.FindAllStringSubmatch(m[2], -1) {
		n, err := strconv.Atoi(ph[1])
		require.NoError(t, err)
		require.Equal(t, pos+1, n, "placeholder order must match column order")
		_, dup := seen[n]
		require.False(t, dup, "duplicate placeholder $%d", n)
		seen[n] = struct{}{}
	}
	require.Len(t, seen, want, "VALUES placeholder count must match usageLogInsertArgTypes")
	for i := 1; i <= want; i++ {
		_, ok := seen[i]
		require.True(t, ok, "missing placeholder $%d", i)
	}
}

// TestUsageLogStaticInsertShape_PlaceholdersMatchArgTypes 覆盖两条不经占位符生成器、
// 直接手写 $1..$N 的 INSERT 路径，防止加列后漏补占位符只在集成测试才暴露。
func TestUsageLogStaticInsertShape_PlaceholdersMatchArgTypes(t *testing.T) {
	upstreamRequestID := "20260902080329-oneapi"
	log := &service.UsageLog{
		UserID:            1,
		APIKeyID:          2,
		AccountID:         3,
		RequestID:         "client:insert-shape",
		UpstreamRequestID: &upstreamRequestID,
		Model:             "claude-3",
		InputTokens:       10,
		CreatedAt:         time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC),
	}
	prepared := prepareUsageLogInsert(log)
	args := anySliceToDriverValues(prepared.args)

	t.Run("createSingle", func(t *testing.T) {
		var captured []string
		db, mock := newSQLCapturingMock(t, &captured)
		repo := &usageLogRepository{sql: db}

		mock.ExpectQuery("INSERT INTO usage_logs").
			WithArgs(args...).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(1), log.CreatedAt))

		inserted, err := repo.Create(context.Background(), log)
		require.NoError(t, err)
		require.True(t, inserted)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, captured, 1)
		requireStaticInsertMatchesArgTypes(t, captured[0])
	})

	t.Run("execUsageLogInsertNoResult", func(t *testing.T) {
		var captured []string
		db, mock := newSQLCapturingMock(t, &captured)

		mock.ExpectExec("INSERT INTO usage_logs").
			WithArgs(args...).
			WillReturnResult(sqlmock.NewResult(0, 1))

		require.NoError(t, execUsageLogInsertNoResult(context.Background(), db, prepared))
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, captured, 1)
		requireStaticInsertMatchesArgTypes(t, captured[0])
	})
}

func TestCreateBillingResult_RepairsOnlyZeroCostConflict(t *testing.T) {
	for _, failUpdate := range []bool{false, true} {
		t.Run(strconv.FormatBool(failUpdate), func(t *testing.T) {
			var captured []string
			db, mock := newSQLCapturingMock(t, &captured)
			repo := &usageLogRepository{sql: db}
			now := time.Now().UTC()
			log := &service.UsageLog{UserID: 1, APIKeyID: 2, AccountID: 3, RequestID: "billing-result", Model: "model", BillingType: service.BillingTypeBalance, ActualCost: 4, CreatedAt: now}
			mock.ExpectQuery("INSERT INTO usage_logs").WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}))
			mock.ExpectQuery("SELECT id, created_at").WithArgs(log.RequestID, log.APIKeyID).
				WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(10), now))
			update := mock.ExpectExec("UPDATE usage_logs").WithArgs(int16(service.BillingTypeBalance), nil, float64(4), log.RequestID, log.APIKeyID, log.UserID)
			updateErr := errors.New("billing result update failed")
			if failUpdate {
				update.WillReturnError(updateErr)
			} else {
				update.WillReturnResult(sqlmock.NewResult(0, 1))
			}
			err := repo.CreateBillingResult(context.Background(), log)
			if failUpdate {
				require.ErrorIs(t, err, updateErr)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
			require.Len(t, captured, 3)
			require.Contains(t, captured[0], "ON CONFLICT (request_id, api_key_id) DO NOTHING")
			require.Contains(t, captured[2], "SET billing_type = $1, subscription_id = $2, actual_cost = $3")
			require.Contains(t, captured[2], "request_id = $4 AND api_key_id = $5 AND user_id = $6 AND actual_cost = 0")
		})
	}
}

// TestPrepareUsageLogInsert_UpstreamRequestIDArgWiring 把 upstream_request_id 钉在
// context_usage_percentage 和 session_id 之前；缺失时落 NULL 而不是空串。
func TestPrepareUsageLogInsert_UpstreamRequestIDArgWiring(t *testing.T) {
	upstreamRequestID := "req_upstream_123"
	prepared := prepareUsageLogInsert(&service.UsageLog{
		UserID:            1,
		APIKeyID:          2,
		RequestID:         "client:wiring",
		Model:             "gpt-5",
		UpstreamRequestID: &upstreamRequestID,
		CreatedAt:         time.Now().UTC(),
	})
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))

	idx := usageLogInsertArgIndex(t, "upstream_request_id")
	arg, ok := prepared.args[idx].(sql.NullString)
	require.True(t, ok, "upstream_request_id arg should be sql.NullString, got %T", prepared.args[idx])
	require.True(t, arg.Valid)
	require.Equal(t, upstreamRequestID, arg.String)
	require.Equal(t, "text", usageLogInsertArgTypes[idx])

	absent := prepareUsageLogInsert(&service.UsageLog{UserID: 1, APIKeyID: 2, RequestID: "client:absent", Model: "gpt-5", CreatedAt: time.Now().UTC()})
	nullArg, ok := absent.args[idx].(sql.NullString)
	require.True(t, ok)
	require.False(t, nullArg.Valid, "absent upstream request id must be NULL")

	require.Contains(t, usageLogSelectColumns, "upstream_request_id")
}

// 独立列契约，不从生产 SQL 或参数表生成，避免遗漏字段时自证通过。
func expectedUsageLogInsertColumns() []string {
	return strings.Fields(`user_id api_key_id account_id request_id model requested_model
		upstream_model upstream_response_model upstream_model_mismatch group_id subscription_id
		input_tokens output_tokens thinking_tokens cache_creation_tokens cache_read_tokens
		cache_creation_5m_tokens cache_creation_1h_tokens text_input_tokens image_input_tokens
		text_output_tokens image_output_tokens image_output_cost image_input_cost input_cost
		output_cost cache_creation_cost cache_read_cost total_cost actual_cost rate_multiplier
		account_rate_multiplier billing_type request_type stream openai_ws_mode duration_ms
		first_token_ms first_byte_ms user_agent ip_address image_count image_input_count
		file_input_count image_size image_input_size image_output_size image_size_source
		image_size_breakdown video_count video_resolution video_duration_seconds service_tier
		reasoning_effort requested_reasoning_effort inbound_endpoint upstream_endpoint
		cache_ttl_overridden long_context_billing_applied channel_id model_mapping_chain
		billing_tier billing_mode account_stats_cost upstream_usage_quantity upstream_usage_unit
		upstream_usage_usd_per_unit upstream_usage_source auth_latency_ms routing_latency_ms
		gateway_prepare_latency_ms upstream_latency_ms stream_first_event_ms upstream_request_id
		context_usage_percentage session_id native_compaction_v2 cache_creation_30m_tokens cache_creation_12h_tokens created_at`)
}

func splitUsageLogColumns(columns string) []string {
	return strings.Fields(strings.ReplaceAll(columns, ",", " "))
}

func TestUsageLogBatchInsertShape_ColumnsTypesAndOffsets(t *testing.T) {
	id := "upstream:batch"
	logs := []*service.UsageLog{
		{UserID: 1, APIKeyID: 2, Model: "gpt-5", RequestID: "first", UpstreamRequestID: &id},
		{UserID: 3, APIKeyID: 4, Model: "gpt-5", RequestID: "second"},
	}
	prepared := []usageLogInsertPrepared{prepareUsageLogInsert(logs[0]), prepareUsageLogInsert(logs[1])}
	keys := []string{usageLogBatchKey(logs[0].RequestID, logs[0].APIKeyID), usageLogBatchKey(logs[1].RequestID, logs[1].APIKeyID)}
	batchSQL, batchArgs := buildUsageLogBatchInsertQuery(keys, map[string]usageLogInsertPrepared{keys[0]: prepared[0], keys[1]: prepared[1]})
	bestSQL, bestArgs := buildUsageLogBestEffortInsertQuery(prepared)
	for _, tc := range []struct {
		name   string
		query  string
		args   []any
		prefix int
	}{
		{"batch", batchSQL, batchArgs, 1},
		{"best_effort", bestSQL, bestArgs, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := expectedUsageLogInsertColumns()
			input := regexp.MustCompile(`(?s)WITH input\s*\((.*?)\) AS \(VALUES (.*?)\n\s*\)`).FindStringSubmatch(tc.query)
			require.Len(t, input, 3)
			inputColumns := splitUsageLogColumns(input[1])
			if tc.prefix == 1 {
				require.Equal(t, "input_idx", inputColumns[0])
				inputColumns = inputColumns[1:]
			}
			require.Equal(t, want, inputColumns)
			insert := regexp.MustCompile(`(?s)INSERT INTO usage_logs \((.*?)\)\s*SELECT\s+(.*?)\s+FROM input`).FindStringSubmatch(tc.query)
			require.Len(t, insert, 3)
			require.Equal(t, want, splitUsageLogColumns(insert[1]))
			require.Equal(t, want, splitUsageLogColumns(insert[2]))
			stride := len(want) + tc.prefix
			require.Len(t, tc.args, 2*stride)
			placeholders := regexp.MustCompile(`\$(\d+)(?:::(\w+))?`).FindAllStringSubmatch(input[2], -1)
			require.Len(t, placeholders, 2*stride)
			for row := range prepared {
				offset := row * stride
				if tc.prefix == 1 {
					require.Equal(t, row, tc.args[offset])
				}
				require.Equal(t, prepared[row].args, tc.args[offset+tc.prefix:offset+stride])
				for col := range want {
					pos := offset + tc.prefix + col
					require.Equal(t, usageLogInsertArgTypes[col], placeholders[pos][2])
				}
			}
			for pos, placeholder := range placeholders {
				require.Equal(t, strconv.Itoa(pos+1), placeholder[1])
			}
		})
	}
}

func TestUsageLogInsertAndScan_UpstreamRequestIDWithTelemetry(t *testing.T) {
	id, empty, session := "upstream:telemetry", "", "session:telemetry"
	quantity, price, contextPercentage := 2.5, 0.04, 73.5
	unit, source := "credit", "metering"
	auth, routing, gateway, upstream, firstEvent := 11, 22, 33, 44, 55
	for _, tc := range []struct {
		name string
		id   *string
	}{
		{"present", &id}, {"nil", nil}, {"empty", &empty},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := &service.UsageLog{
				UserID: 1, APIKeyID: 2, AccountID: 3, Model: "gpt-5", RequestID: "client:telemetry",
				UpstreamRequestID: tc.id, SessionID: &session, NativeCompactionV2: true,
				UpstreamUsageQuantity: &quantity, UpstreamUsageUnit: &unit,
				UpstreamUsageUSDPerUnit: &price, UpstreamUsageSource: &source,
				AuthLatencyMs: &auth, RoutingLatencyMs: &routing, GatewayPrepareLatencyMs: &gateway,
				UpstreamLatencyMs: &upstream, StreamFirstEventMs: &firstEvent,
				ContextUsagePercentage: &contextPercentage,
				CreatedAt:              time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC),
			}
			prepared := prepareUsageLogInsert(log)
			wantID := sql.NullString{}
			if tc.id != nil && *tc.id != "" {
				wantID = sql.NullString{String: *tc.id, Valid: true}
			}
			wantTail := []any{
				sql.NullFloat64{Float64: quantity, Valid: true}, sql.NullString{String: unit, Valid: true},
				sql.NullFloat64{Float64: price, Valid: true}, sql.NullString{String: source, Valid: true},
				sql.NullInt64{Int64: 11, Valid: true}, sql.NullInt64{Int64: 22, Valid: true},
				sql.NullInt64{Int64: 33, Valid: true}, sql.NullInt64{Int64: 44, Valid: true},
				sql.NullInt64{Int64: 55, Valid: true}, wantID,
				sql.NullFloat64{Float64: contextPercentage, Valid: true},
				sql.NullString{String: session, Valid: true}, true, log.CacheCreation30mTokens, log.CacheCreation12hTokens, log.CreatedAt,
			}
			require.Equal(t, wantTail, prepared.args[len(prepared.args)-len(wantTail):])
			require.Equal(t, []string{"numeric", "text", "numeric", "text", "integer", "integer", "integer", "integer", "integer", "text", "numeric", "text", "boolean", "integer", "integer", "timestamptz"}, usageLogInsertArgTypes[len(usageLogInsertArgTypes)-len(wantTail):])

			// 通过真实 database/sql Scan 验证 NULL 转换与回填；独立尾部数据防止读写共同串位。
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			columns := append([]string{"id"}, expectedUsageLogInsertColumns()...)
			values := anySliceToDriverValues(append([]any{int64(9)}, prepared.args...))
			copy(values[len(values)-len(wantTail):], anySliceToDriverValues(wantTail))
			mock.ExpectQuery(regexp.QuoteMeta("SELECT " + usageLogSelectColumns + " FROM usage_logs WHERE id = $1")).WithArgs(int64(9)).WillReturnRows(sqlmock.NewRows(columns).AddRow(values...))
			repo := &usageLogRepository{sql: db}
			got, err := repo.GetByID(context.Background(), 9)
			require.NoError(t, err)
			if wantID.Valid {
				require.Equal(t, &id, got.UpstreamRequestID)
			} else {
				require.Nil(t, got.UpstreamRequestID)
			}
			require.Equal(t, log.UpstreamUsageQuantity, got.UpstreamUsageQuantity)
			require.Equal(t, log.UpstreamUsageUnit, got.UpstreamUsageUnit)
			require.Equal(t, log.UpstreamUsageUSDPerUnit, got.UpstreamUsageUSDPerUnit)
			require.Equal(t, log.UpstreamUsageSource, got.UpstreamUsageSource)
			require.Equal(t, log.AuthLatencyMs, got.AuthLatencyMs)
			require.Equal(t, log.RoutingLatencyMs, got.RoutingLatencyMs)
			require.Equal(t, log.GatewayPrepareLatencyMs, got.GatewayPrepareLatencyMs)
			require.Equal(t, log.UpstreamLatencyMs, got.UpstreamLatencyMs)
			require.Equal(t, log.StreamFirstEventMs, got.StreamFirstEventMs)
			require.Equal(t, log.ContextUsagePercentage, got.ContextUsagePercentage)
			require.Equal(t, log.SessionID, got.SessionID)
			require.True(t, got.NativeCompactionV2)
			require.Equal(t, log.CreatedAt, got.CreatedAt)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
