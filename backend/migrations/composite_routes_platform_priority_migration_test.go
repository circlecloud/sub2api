package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompositeRoutesPlatformPriorityMigration(t *testing.T) {
	content, err := FS.ReadFile("250_composite_routes_platform_priority.sql")
	require.NoError(t, err)

	migration := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, migration, "DROP INDEX IF EXISTS idx_composite_model_routes_unique_active;")
	require.Contains(t, migration, "CREATE UNIQUE INDEX idx_composite_model_routes_unique_active ON composite_model_routes (group_id, endpoint, match_type, public_model, target_platform) WHERE deleted_at IS NULL;")
	require.NotContains(t, migration, "CONCURRENTLY")
	require.NotContains(t, migration, "enabled")
	require.NotContains(t, migration, "DELETE FROM")
	require.NotContains(t, migration, "ALTER TABLE")
}
