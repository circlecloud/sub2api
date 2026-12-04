//go:build integration

package migrations

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestAccountSIWCShadowMigrationPostgres(t *testing.T) {
	testcontainers.SkipIfProviderIsNotHealthy(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := tcpostgres.Run(ctx, "postgres:18.1-alpine3.23",
		tcpostgres.WithDatabase("shadow_migration_test"), tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("postgres"), tcpostgres.BasicWaitStrategies())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, container.Terminate(context.Background())) })
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	_, err = db.ExecContext(ctx, `CREATE TABLE accounts (
		id BIGINT PRIMARY KEY, platform TEXT NOT NULL DEFAULT 'openai', type TEXT NOT NULL DEFAULT 'oauth',
		credentials JSONB, deleted_at TIMESTAMPTZ
	)`)
	require.NoError(t, err)
	for _, name := range []string{"154_account_spark_shadow.sql", "242_account_excel_shadow.sql"} {
		migration, err := FS.ReadFile(name)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, string(migration))
		require.NoError(t, err)
	}
	for _, name := range []string{"154a_account_spark_shadow_indexes_notx.sql", "242a_account_excel_shadow_index_notx.sql"} {
		migration, err := FS.ReadFile(name)
		require.NoError(t, err)
		for statement := range strings.SplitSeq(string(migration), ";") {
			if strings.TrimSpace(statement) != "" {
				_, err := db.ExecContext(ctx, statement)
				require.NoError(t, err)
			}
		}
	}
	_, err = db.ExecContext(ctx, `INSERT INTO accounts (id, credentials, deleted_at) VALUES
		(1, NULL, NULL), (2, '{"oauth_flow":" SiWC "}', NULL), (3, '{"oauth_flow":"siwc"}', NOW())`)
	require.NoError(t, err)
	migration, err := FS.ReadFile("253_account_siwc_shadow.sql")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(migration))
	require.NoError(t, err)
	var newConstraints int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM pg_constraint
		WHERE conrelid = 'accounts'::regclass AND conname LIKE 'chk_accounts_siwc_%'`).Scan(&newConstraints))
	require.Zero(t, newConstraints)

	var preserved int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM accounts WHERE
		(id = 2 AND deleted_at IS NULL AND credentials ->> 'oauth_flow' = ' SiWC ')
		OR (id = 3 AND deleted_at IS NOT NULL AND credentials ->> 'oauth_flow' = 'siwc')`).Scan(&preserved))
	require.Equal(t, 2, preserved)

	_, err = db.ExecContext(ctx, `INSERT INTO accounts (id, parent_account_id, quota_dimension, upstream_protocol, credentials) VALUES
		(4, 1, 'spark', 'default', NULL), (5, 1, 'global', 'excel', NULL),
		(6, 1, 'global', 'siwc', '{"oauth_flow":"siwc"}'), (7, 1, 'global', 'siwc', '{"oauth_flow":"siwc"}')`)
	require.NoError(t, err, "SIWC uniqueness is enforced by the repository transaction")
	var protocol string
	var parentID int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT upstream_protocol, parent_account_id FROM accounts WHERE id = 6`).Scan(&protocol, &parentID))
	require.Equal(t, "siwc", protocol)
	require.EqualValues(t, 1, parentID)

	for _, tc := range []struct{ parent, dimension, protocol, constraint string }{
		{"NULL", "'global'", "'siwc'", "chk_accounts_protocol_requires_parent"},
		{"8", "'global'", "'siwc'", "chk_accounts_parent_not_self"},
		{"99", "'global'", "'siwc'", "fk_accounts_parent_account_id"},
		{"1", "'unknown'", "'siwc'", "chk_accounts_quota_dimension"},
		{"1", "'spark'", "'default'", "uq_accounts_spark_shadow_per_parent"},
		{"1", "'global'", "'excel'", "uq_accounts_excel_shadow_per_parent"},
	} {
		_, err := db.ExecContext(ctx, `INSERT INTO accounts (id, parent_account_id, quota_dimension, upstream_protocol) VALUES (8, `+
			tc.parent+`, `+tc.dimension+`, `+tc.protocol+`)`)
		require.ErrorContains(t, err, tc.constraint)
	}
}
