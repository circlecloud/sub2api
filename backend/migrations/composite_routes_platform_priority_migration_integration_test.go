//go:build integration

package migrations

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestCompositeRoutesPlatformPriorityMigrationPostgres(t *testing.T) {
	testcontainers.SkipIfProviderIsNotHealthy(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	container, err := tcpostgres.Run(ctx, "postgres:18.1-alpine3.23",
		tcpostgres.WithDatabase("sub2api_composite_routes_test"),
		tcpostgres.WithUsername("postgres"), tcpostgres.WithPassword("postgres"),
		tcpostgres.BasicWaitStrategies(),
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, container.Terminate(context.Background())) })
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	_, err = db.ExecContext(ctx, "CREATE TABLE groups (id BIGINT PRIMARY KEY); INSERT INTO groups (id) VALUES (7), (8)")
	require.NoError(t, err)
	original, err := FS.ReadFile("172_composite_model_routes.sql")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(original))
	require.NoError(t, err)

	insert := func(groupID int64, endpoint, matchType, model, platform string, enabled bool) error {
		_, err := db.ExecContext(ctx, `INSERT INTO composite_model_routes
			(group_id, endpoint, match_type, public_model, target_platform, enabled)
			VALUES ($1, $2, $3, $4, $5, $6)`, groupID, endpoint, matchType, model, platform, enabled)
		return err
	}
	require.NoError(t, insert(7, "responses", "exact", "alias", "openai", true))
	require.Error(t, insert(7, "responses", "exact", "alias", "gemini", true))

	migration, err := FS.ReadFile("250_composite_routes_platform_priority.sql")
	require.NoError(t, err)
	applyMigration := func() {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = tx.Rollback() })
		_, err = tx.ExecContext(ctx, string(migration))
		require.NoError(t, err)
		require.NoError(t, tx.Commit())
	}
	applyMigration()

	require.NoError(t, insert(7, "responses", "exact", "alias", "gemini", true))
	assertDuplicate := func(err error) {
		t.Helper()
		var duplicate *pq.Error
		require.ErrorAs(t, err, &duplicate)
		require.Equal(t, pq.ErrorCode("23505"), duplicate.Code)
		require.Equal(t, "idx_composite_model_routes_unique_active", duplicate.Constraint)
	}
	assertDuplicate(insert(7, "responses", "exact", "alias", "openai", true))
	assertDuplicate(insert(7, "responses", "exact", "alias", "openai", false))

	_, err = db.ExecContext(ctx, "UPDATE composite_model_routes SET enabled = false WHERE target_platform = 'openai'")
	require.NoError(t, err)
	assertDuplicate(insert(7, "responses", "exact", "alias", "openai", true))
	_, err = db.ExecContext(ctx, "UPDATE composite_model_routes SET target_platform = 'openai' WHERE target_platform = 'gemini'")
	assertDuplicate(err)
	_, err = db.ExecContext(ctx, "UPDATE composite_model_routes SET deleted_at = NOW() WHERE target_platform = 'openai'")
	require.NoError(t, err)
	require.NoError(t, insert(7, "responses", "exact", "alias", "openai", true))

	require.NoError(t, insert(8, "responses", "exact", "alias", "openai", true))
	require.NoError(t, insert(7, "messages", "exact", "alias", "openai", true))
	require.NoError(t, insert(7, "responses", "prefix", "alias", "openai", true))
	applyMigration()

	var active, deleted int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FILTER (WHERE deleted_at IS NULL),
		COUNT(*) FILTER (WHERE deleted_at IS NOT NULL) FROM composite_model_routes`).Scan(&active, &deleted))
	require.Equal(t, 5, active)
	require.Equal(t, 1, deleted)
}
