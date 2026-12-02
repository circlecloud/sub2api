package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type intelligenceConditionSchedulerCache struct {
	service.SchedulerCache
	err    error
	writes int
}

func (c *intelligenceConditionSchedulerCache) SetAccount(context.Context, *service.Account) error {
	c.writes++
	return c.err
}

func TestIntelligenceConditionPauseOwnershipSQLProjectionFailures(t *testing.T) {
	for _, model := range []string{"", "gpt-5.5"} {
		for _, kind := range []string{"outbox", "snapshot_read", "snapshot_write"} {
			t.Run("scope="+model+"/"+kind, func(t *testing.T) {
				db, mock, err := sqlmock.New()
				require.NoError(t, err)
				t.Cleanup(func() { _ = db.Close() })
				client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
				cache := &intelligenceConditionSchedulerCache{}
				repo := newAccountRepositoryWithSQL(client, db, cache)
				mock.ExpectExec(`UPDATE accounts SET`).WillReturnResult(sqlmock.NewResult(0, 1))
				if kind == "outbox" {
					mock.ExpectExec(`INSERT INTO scheduler_outbox`).WillReturnError(errors.New("outbox unavailable"))
				} else {
					mock.ExpectExec(`INSERT INTO scheduler_outbox`).WillReturnResult(sqlmock.NewResult(1, 1))
				}
				if kind == "snapshot_read" {
					mock.ExpectQuery(`(?s)SELECT .* FROM "accounts"`).WillReturnError(errors.New("snapshot read unavailable"))
				} else {
					mock.ExpectQuery(`(?s)SELECT .* FROM "accounts"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(91)))
					mock.ExpectQuery(`(?s)account_groups`).WillReturnRows(sqlmock.NewRows([]string{"account_id", "group_id", "priority", "created_at"}))
					if kind == "snapshot_write" {
						cache.err = errors.New("snapshot write unavailable")
					}
				}
				cleared, err := repo.ClearIntelligenceTempUnschedulable(context.Background(), 91, model, "old-owner", "original-reason")
				require.True(t, cleared, "the PG clear committed before projection synchronization")
				require.ErrorIs(t, err, service.ErrIntelligenceConditionProjection)
				// The existing projection synchronizer can repair a committed clear.
				cache.err = nil
				mock.ExpectExec(`INSERT INTO scheduler_outbox`).WillReturnResult(sqlmock.NewResult(1, 1))
				mock.ExpectQuery(`(?s)SELECT .* FROM "accounts"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(91)))
				mock.ExpectQuery(`(?s)account_groups`).WillReturnRows(sqlmock.NewRows([]string{"account_id", "group_id", "priority", "created_at"}))
				require.NoError(t, repo.SyncIntelligenceConditionScheduling(context.Background(), 91))
				require.Positive(t, cache.writes)
				require.NoError(t, mock.ExpectationsWereMet())
			})
		}
	}
}

func TestIntelligenceConditionPauseOwnershipSQL(t *testing.T) {
	for _, model := range []string{"", "gpt-5.5"} {
		t.Run("scope="+model, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
			repo := newAccountRepositoryWithSQL(client, db, nil)
			state := &service.TempUnschedState{Source: service.IntelligenceConditionSource, TaskID: "current-task", Phase: "pending", UntilUnix: time.Now().Add(time.Minute).Unix()}
			// A fresh pause must not overwrite a live external limit; confirmation must
			// atomically retain the source and task owner supplied to this UPDATE.
			for _, owner := range []string{"", "current-task"} {
				var affected int64
				if owner != "" {
					affected = 1
				}
				mock.ExpectExec(`(?s)UPDATE accounts SET.*WHERE id=\$1 AND deleted_at IS NULL AND.*NOW\(\).*jsonb_build_object\('source','lm-detector','task_id',\$4::text\)`).WithArgs(int64(91), sqlmock.AnyArg(), sqlmock.AnyArg(), owner).WillReturnResult(sqlmock.NewResult(0, affected))
				if owner != "" {
					mock.ExpectExec(`INSERT INTO scheduler_outbox`).WillReturnResult(sqlmock.NewResult(1, 1))
				}
				updated, err := repo.SetIntelligenceTempUnschedulable(context.Background(), 91, model, state, owner)
				require.NoError(t, err)
				require.Equal(t, owner != "", updated)
			}
			args := []interface{}{int64(91), "current-task"}
			if model != "" {
				args = []interface{}{int64(91), model, "current-task"}
			}
			expectation := mock.ExpectExec(`(?s)UPDATE accounts SET.*WHERE id=\$1 AND deleted_at IS NULL AND.*jsonb_build_object\('source','lm-detector','task_id',\$[23]::text\)`)
			if model == "" {
				expectation.WithArgs(args[0], args[1])
			} else {
				expectation.WithArgs(args[0], args[1], args[2])
			}
			expectation.WillReturnResult(sqlmock.NewResult(0, 0))
			cleared, err := repo.ClearIntelligenceTempUnschedulable(context.Background(), 91, model, "current-task")
			require.NoError(t, err)
			require.False(t, cleared)
			// Manual recovery also compares the full original reason, including the
			// scope and sampled route, before clearing that original task's slot.
			expectedReason := `{"source":"lm-detector","task_id":"current-task","scope":"` + state.Scope + `","sample_model":"gpt-5.5"}`
			if model == "" {
				mock.ExpectExec(`(?s)UPDATE accounts SET.*jsonb_build_object\('source','lm-detector','task_id',\$2::text\) AND temp_unschedulable_reason=\$3`).WithArgs(int64(91), "current-task", expectedReason).WillReturnResult(sqlmock.NewResult(0, 1))
			} else {
				mock.ExpectExec(`(?s)UPDATE accounts SET.*jsonb_build_object\('source','lm-detector','task_id',\$3::text\) AND extra->'model_rate_limits'->\$2->>'reason'=\$4`).WithArgs(int64(91), model, "current-task", expectedReason).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			mock.ExpectExec(`INSERT INTO scheduler_outbox`).WillReturnResult(sqlmock.NewResult(1, 1))
			cleared, err = repo.ClearIntelligenceTempUnschedulable(context.Background(), 91, model, "current-task", expectedReason)
			require.NoError(t, err)
			require.True(t, cleared)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
