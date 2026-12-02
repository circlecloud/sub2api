package repository

import (
	"context"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestModelRateLimitPersistenceAndRecoverySQL(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	repo := newAccountRepositoryWithSQL(client, db, nil)
	mock.ExpectExec(`(?s)UPDATE accounts SET.*CASE WHEN.*rate_limit_reset_at.*THEN.*rate_limit_reset_at`).
		WithArgs("gpt-5.4", sqlmock.AnyArg(), int64(42), false, service.OpenAIModelRouterBlockCooldownReason).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO scheduler_outbox`).WillReturnResult(sqlmock.NewResult(1, 1))
	require.NoError(t, repo.SetModelRateLimit(context.Background(), 42, "gpt-5.4", time.Now().Add(time.Hour), "model_rate_limit"))
	mock.ExpectExec(`(?s)UPDATE accounts SET extra = COALESCE.*- 'model_rate_limits'.*updated_at`).
		WithArgs(int64(42)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO scheduler_outbox`).WillReturnResult(sqlmock.NewResult(1, 1))
	require.NoError(t, repo.ClearModelRateLimits(context.Background(), 42))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestExcelTextScopeNotPreservedAcrossAdminEdits(t *testing.T) {
	current := map[string]any{"model_rate_limits": map[string]any{service.OpenAIExcelTextRateLimitKey: map[string]any{"reason": "excel_text_rate_limit"}}}
	merged := preserveIntelligenceCooldownExtra(current, nil)
	require.Empty(t, merged)
}
