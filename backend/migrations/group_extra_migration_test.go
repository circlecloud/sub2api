package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGroupExtraMigration(t *testing.T) {
	content, err := FS.ReadFile("229_group_extra.sql")
	require.NoError(t, err)
	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS extra JSONB NOT NULL DEFAULT '{}'::jsonb")
	require.Contains(t, sql, "jsonb_build_object('_legacy_value', extra->'subscription')")
	require.Contains(t, sql, "jsonb_typeof(extra->'subscription') = 'object'")
	require.Contains(t, sql, "jsonb_build_object('concurrency', subscription_concurrency)")
	require.Contains(t, sql, "jsonb_build_object('reset_type', 'request')")
	require.NotContains(t, sql, "CREATE TRIGGER")
	require.NotContains(t, sql, "auth_cache_invalidation_outbox")
}
