//go:build integration

package migrations

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestGroupExtraMigrationPostgresPreservesExistingDataAndIsIdempotent(t *testing.T) {
	testcontainers.SkipIfProviderIsNotHealthy(t)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	container, err := tcpostgres.Run(
		ctx,
		"postgres:18.1-alpine3.23",
		tcpostgres.WithDatabase("sub2api_migration_test"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("postgres"),
		tcpostgres.BasicWaitStrategies(),
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, container.Terminate(context.Background())) })

	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, db.PingContext(ctx))

	_, err = db.ExecContext(ctx, `
		CREATE TABLE groups (
			id BIGINT PRIMARY KEY,
			subscription_concurrency INTEGER NOT NULL,
			extra JSONB NOT NULL DEFAULT '{}'::jsonb
		);
		INSERT INTO groups (id, subscription_concurrency, extra) VALUES
			(1, 3, '{"top_unknown":{"enabled":true},"subscription":{"reset_type":"calendar","concurrency":9,"future":"keep"}}'),
			(2, 4, '{"top_unknown":[1,2],"subscription":"legacy-value"}'),
			(3, 5, '{"another_unknown":"keep","subscription":{"future":"keep"}}'),
			(4, 6, '{"subscription":null}'),
			(5, 7, '{"subscription":["legacy",{"nested":true}]}');
	`)
	require.NoError(t, err)

	migration, err := FS.ReadFile("229_group_extra.sql")
	require.NoError(t, err)
	require.NoError(t, execGroupExtraMigration(ctx, db, migration))

	first := loadGroupExtras(t, ctx, db)
	require.JSONEq(t, `{"top_unknown":{"enabled":true},"subscription":{"reset_type":"calendar","concurrency":9,"future":"keep"}}`, first[1])
	require.JSONEq(t, `{"top_unknown":[1,2],"subscription":{"_legacy_value":"legacy-value","reset_type":"request","concurrency":4}}`, first[2])
	require.JSONEq(t, `{"another_unknown":"keep","subscription":{"future":"keep","reset_type":"request","concurrency":5}}`, first[3])
	require.JSONEq(t, `{"subscription":{"_legacy_value":null,"reset_type":"request","concurrency":6}}`, first[4])
	require.JSONEq(t, `{"subscription":{"_legacy_value":["legacy",{"nested":true}],"reset_type":"request","concurrency":7}}`, first[5])

	require.NoError(t, execGroupExtraMigration(ctx, db, migration))
	require.Equal(t, first, loadGroupExtras(t, ctx, db))
}

func execGroupExtraMigration(ctx context.Context, db *sql.DB, migration []byte) error {
	_, err := db.ExecContext(ctx, string(migration))
	return err
}

func loadGroupExtras(t *testing.T, ctx context.Context, db *sql.DB) map[int64]string {
	t.Helper()
	rows, err := db.QueryContext(ctx, `SELECT id, extra::text FROM groups ORDER BY id`)
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()

	out := make(map[int64]string)
	for rows.Next() {
		var id int64
		var extra string
		require.NoError(t, rows.Scan(&id, &extra))
		out[id] = extra
	}
	require.NoError(t, rows.Err())
	return out
}
