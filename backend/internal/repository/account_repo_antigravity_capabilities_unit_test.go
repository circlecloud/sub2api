//go:build unit

package repository

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// Exercise the real UpdateExtra -> fresh GetByID -> full sched:acc path with
// sqlmock and miniredis, not a hand-copied JSON round trip or external services.
func TestUpdateExtraAntigravityCapabilitiesFullSchedulerRoundTrip(t *testing.T) {
	ctx := context.Background()
	cache, mr := newSchedulerCacheUnitWithRedis(t)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	repo := newAccountRepositoryWithSQL(client, db, cache)
	const id int64 = 27
	const source = "https://daily.example.test"
	original := &service.Account{ID: id, Platform: service.PlatformAntigravity, Type: service.AccountTypeOAuth, Extra: map[string]any{"unrelated": "keep"}}
	require.NoError(t, cache.SetAccount(ctx, original))
	capabilities := service.AntigravityModelCapabilitiesSnapshot{SourceBaseURL: source, SyncedAt: "2026-11-13T00:00:00Z", Models: map[string]service.AntigravityModelCapability{}}
	for name, budget := range map[string]int64{"gemini-zero": 0, "gemini-dynamic": -1} {
		supports, limit, value := true, int64(16384), budget
		capabilities.Models[name] = service.AntigravityModelCapability{SupportsThinking: &supports, ThinkingBudget: &value, MaxOutputTokens: &limit}
	}
	capabilities.Models["gemini-missing"] = service.AntigravityModelCapability{}
	updates := map[string]any{service.AntigravityModelCapabilitiesExtraKey: capabilities}
	payload, err := json.Marshal(updates)
	require.NoError(t, err)
	merged := map[string]any{"unrelated": "keep", service.AntigravityModelCapabilitiesExtraKey: capabilities}
	freshExtra, err := json.Marshal(merged)
	require.NoError(t, err)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE accounts SET extra = COALESCE(extra, '{}'::jsonb) || $1::jsonb, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL")).
		WithArgs(string(payload), id).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox")).
		WithArgs(service.SchedulerOutboxEventAccountChanged, id, nil, nil, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	now := time.Now()
	mock.ExpectQuery(`(?s)SELECT .* FROM "accounts" WHERE .*`).WithArgs(id).
		WillReturnRows(sqlmock.NewRows(dbaccount.Columns).AddRow(
			id, now, now, nil, "ag-capabilities", nil, service.PlatformAntigravity, service.AccountTypeOAuth,
			[]byte(`{"access_token":"mock-token","project_id":"mock-project"}`), freshExtra, nil, nil, 1, nil, 1, 1.0,
			service.StatusActive, nil, nil, nil, false, true, nil, nil, nil, nil, nil, nil,
			nil, nil, nil, service.QuotaDimensionGlobal, service.UpstreamProtocolDefault,
		))
	mock.ExpectQuery(`(?s)account_groups`).WillReturnRows(sqlmock.NewRows([]string{"account_id", "group_id", "priority", "created_at"}))

	require.NoError(t, repo.UpdateExtra(ctx, id, updates))
	require.NoError(t, mock.ExpectationsWereMet())
	require.True(t, mr.Exists("sched:acc:27"))
	got, err := cache.GetAccount(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, service.PlatformAntigravity, got.Platform)
	require.Equal(t, "keep", got.Extra["unrelated"])
	require.Equal(t, "mock-token", got.GetCredential("access_token"), "full account cache, not the filtered bucket metadata")
	require.Equal(t, &capabilities, got.GetAntigravityModelCapabilitiesSnapshot())
	zero, ok := got.GetAntigravityModelCapability("gemini-zero", source)
	require.True(t, ok)
	require.NotNil(t, zero.ThinkingBudget)
	require.Zero(t, *zero.ThinkingBudget)
	dynamic, ok := got.GetAntigravityModelCapability("gemini-dynamic", source)
	require.True(t, ok)
	require.Equal(t, int64(-1), *dynamic.ThinkingBudget)
	missing, ok := got.GetAntigravityModelCapability("gemini-missing", source)
	require.True(t, ok)
	require.Nil(t, missing.ThinkingBudget)
	_, ok = got.GetAntigravityModelCapability("gemini-zero", "https://production.example.test")
	require.False(t, ok)
}
