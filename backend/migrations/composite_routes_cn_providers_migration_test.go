package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompositeRoutesCNProvidersMigration(t *testing.T) {
	content, err := FS.ReadFile("227_composite_routes_add_cn_providers.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "DROP CONSTRAINT IF EXISTS composite_model_routes_target_platform_check")
	const expectedCheck = "CHECK (target_platform IN ('anthropic', 'openai', 'gemini', 'antigravity', 'kiro', 'grok', 'kimi', 'zhipu', 'deepseek'))"
	require.Contains(t, sql, expectedCheck)
	require.Less(t, strings.Index(sql, "'kiro'"), strings.Index(sql, "'grok'"))
	require.NotContains(t, sql, "'composite'")
}
