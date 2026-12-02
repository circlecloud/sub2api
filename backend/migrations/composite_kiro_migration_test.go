package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAllowKiroCompositeTargetPlatformMigration(t *testing.T) {
	content, err := FS.ReadFile("191_allow_kiro_composite_target_platform.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "DROP CONSTRAINT IF EXISTS composite_model_routes_target_platform_check")
	require.Contains(t, sql, "ADD CONSTRAINT composite_model_routes_target_platform_check")
	require.Contains(t, sql, "CHECK (target_platform IN ('anthropic', 'openai', 'gemini', 'antigravity', 'grok', 'kiro'))")
}
