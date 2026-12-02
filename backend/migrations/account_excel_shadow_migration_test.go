package migrations

import (
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestAccountExcelShadowMigration(t *testing.T) {
	raw, err := FS.ReadFile("242_account_excel_shadow.sql")
	require.NoError(t, err)
	sql := strings.Join(strings.Fields(string(raw)), " ")
	for _, fragment := range []string{
		"ADD COLUMN IF NOT EXISTS upstream_protocol VARCHAR(32) NOT NULL DEFAULT 'default'",
		"CHECK (upstream_protocol IN ('default', 'excel')) NOT VALID",
		"CHECK (upstream_protocol = 'default' OR parent_account_id IS NOT NULL) NOT VALID",
		"DROP CONSTRAINT IF EXISTS chk_accounts_parent_dimension",
		"parent_account_id IS NULL AND quota_dimension = 'global' AND upstream_protocol = 'default'",
		"parent_account_id IS NOT NULL AND quota_dimension <> 'global' AND upstream_protocol = 'default'",
		"parent_account_id IS NOT NULL AND quota_dimension = 'global' AND upstream_protocol = 'excel'",
		"VALIDATE CONSTRAINT chk_accounts_upstream_protocol",
		"VALIDATE CONSTRAINT chk_accounts_protocol_requires_parent",
		"VALIDATE CONSTRAINT chk_accounts_parent_dimension",
	} {
		require.Contains(t, sql, fragment)
	}
	require.Equal(t, 1, strings.Count(sql, "ADD COLUMN"))
	for _, fragment := range []string{"CREATE TABLE", "FUNCTION", "TRIGGER", "UPDATE accounts", "extra", "scheduler_outbox"} {
		require.NotContains(t, sql, fragment, "migration only defines shadow identity")
	}
	require.NotContains(t, sql, "DROP CONSTRAINT IF EXISTS chk_accounts_parent_not_self")
	require.NotContains(t, sql, "DROP CONSTRAINT IF EXISTS fk_accounts_parent_account_id")
}

func TestAccountExcelShadowUniqueIndexMigration(t *testing.T) {
	raw, err := FS.ReadFile("242a_account_excel_shadow_index_notx.sql")
	require.NoError(t, err)
	sql := strings.Join(strings.Fields(string(raw)), " ")
	require.Contains(t, sql, "CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_accounts_excel_shadow_per_parent")
	require.Contains(t, sql, "ON accounts (parent_account_id) WHERE parent_account_id IS NOT NULL AND upstream_protocol = 'excel' AND deleted_at IS NULL")
	require.NotContains(t, sql, "DROP INDEX")
	spark, err := FS.ReadFile("154a_account_spark_shadow_indexes_notx.sql")
	require.NoError(t, err)
	require.Contains(t, string(spark), "uq_accounts_spark_shadow_per_parent")
}
