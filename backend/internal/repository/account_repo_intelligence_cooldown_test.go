package repository

import (
	"context"

	"fmt"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestPreserveIntelligenceCooldownExtraAcrossAdminEdits(t *testing.T) {
	current := map[string]any{"model_rate_limits": map[string]any{
		"openai:intelligence:owned": map[string]any{"reason": "original"},
		"gpt-5.4":                   map[string]any{"reason": "manual"},
	}}
	next := map[string]any{"model_rate_limits": map[string]any{
		"openai:intelligence:owned":  map[string]any{"reason": "client-overwrite"},
		"openai:intelligence:forged": map[string]any{"reason": "client-insert"},
		"gpt-5.4":                    map[string]any{"reason": "manual"},
	}, "unrelated": true}
	merged := preserveIntelligenceCooldownExtra(current, next)
	limits := merged["model_rate_limits"].(map[string]any)
	require.Equal(t, map[string]any{"reason": "original"}, limits["openai:intelligence:owned"])
	require.NotContains(t, limits, "openai:intelligence:forged")
	require.Equal(t, map[string]any{"reason": "manual"}, limits["gpt-5.4"])
	require.Equal(t, true, merged["unrelated"])
	missing := preserveIntelligenceCooldownExtra(current, nil)
	require.Contains(t, missing["model_rate_limits"], "openai:intelligence:owned")
}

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

func TestClearModelRateLimitsExceptIntelligenceUsesAtomicDatabaseValue(t *testing.T) {
	for _, affected := range []int64{1, 0} {
		t.Run(fmt.Sprintf("affected_%d", affected), func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
			repo := newAccountRepositoryWithSQL(client, db, nil)
			// Only the account ID is supplied: source filtering must use the
			// current row atomically, never a previously read Extra snapshot.
			mock.ExpectExec(`(?s)UPDATE accounts SET extra = jsonb_set.*jsonb_object_agg\(key, value\).*jsonb_each\(COALESCE\(extra->'model_rate_limits'.*WHERE key LIKE ANY\(\$2::text\[\]\).*WHERE id = \$1 AND deleted_at IS NULL`).
				WithArgs(int64(42), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, affected))
			if affected > 0 {
				mock.ExpectExec(`INSERT INTO scheduler_outbox`).WillReturnResult(sqlmock.NewResult(1, 1))
			}
			err = repo.ClearModelRateLimitsExceptIntelligence(context.Background(), 42)
			if affected == 0 {
				require.ErrorIs(t, err, service.ErrAccountNotFound)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
