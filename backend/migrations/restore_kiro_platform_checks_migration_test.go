package migrations

import (
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRestoreKiroPlatformChecksMigration(t *testing.T) {
	content, err := FS.ReadFile("228_restore_kiro_platform_checks.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "DROP CONSTRAINT IF EXISTS user_platform_quotas_platform_check")
	require.Contains(t, sql, "DROP CONSTRAINT IF EXISTS composite_model_routes_target_platform_check")
	require.Contains(t, sql,
		"CHECK (platform IN ('anthropic', 'openai', 'gemini', 'antigravity', 'kiro', 'grok', 'kimi', 'zhipu', 'deepseek'))")
	require.Contains(t, sql,
		"CHECK (target_platform IN ('anthropic', 'openai', 'gemini', 'antigravity', 'kiro', 'grok', 'kimi', 'zhipu', 'deepseek'))")
}

func TestFinalPlatformChecksPreserveKiroMiniMaxAndOpenCode(t *testing.T) {
	const final = "241_add_typesafe_platform.sql"
	files, err := fs.Glob(FS, "*.sql")
	require.NoError(t, err)
	// Match the migration runner's filename order, not an individual historical file.
	sort.Strings(files)
	require.Contains(t, files, final)
	require.Greater(t, final, "238_opencode_go_platform.sql")
	require.NotContains(t, files, "239_restore_kiro_opencode_platform_checks.sql")

	platforms := []string{"anthropic", "openai", "gemini", "antigravity", "kiro", "grok", "kimi", "zhipu", "deepseek", "minimax", "opencode_go"}
	providers := []string{"openai", "anthropic", "gemini", "grok", "antigravity", "kimi", "zhipu", "deepseek", "minimax", "opencode_go"}
	for _, tt := range []struct {
		constraint string
		column     string
		want       []string
		lastFile   string
	}{
		{"user_platform_quotas_platform_check", "platform", append(append([]string{}, platforms...), "typesafe"), final},
		{"composite_model_routes_target_platform_check", "target_platform", append(append([]string{}, platforms...), "typesafe"), final},
		{"channel_monitors_provider_check", "provider", providers, "238_opencode_go_platform.sql"},
		{"channel_monitor_request_templates_provider_check", "provider", providers, "238_opencode_go_platform.sql"},
	} {
		t.Run(tt.constraint, func(t *testing.T) {
			// Track every replacement, so a later migration cannot silently drop a platform.
			pattern := regexp.MustCompile(`(?is)ADD\s+CONSTRAINT\s+` + tt.constraint + `\s+CHECK\s*\(\s*` + tt.column + `\s+IN\s*\(([^)]*)\)\s*\)`)
			var lastFile, lastValues string
			for _, file := range files {
				content, err := FS.ReadFile(file)
				require.NoError(t, err)
				for _, match := range pattern.FindAllStringSubmatch(string(content), -1) {
					lastFile, lastValues = file, match[1]
					if file >= "238_opencode_go_platform.sql" {
						var values []string
						for _, value := range strings.Split(match[1], ",") {
							values = append(values, strings.Trim(strings.TrimSpace(value), "'"))
						}
						want := tt.want
						if file < final && tt.column != "provider" {
							want = platforms
						}
						require.ElementsMatch(t, want, values, file)
					}
				}
			}
			require.Equal(t, tt.lastFile, lastFile)
			var got []string
			for _, value := range strings.Split(lastValues, ",") {
				got = append(got, strings.Trim(strings.TrimSpace(value), "'"))
			}
			require.ElementsMatch(t, tt.want, got)
			content, err := FS.ReadFile(lastFile)
			require.NoError(t, err)
			require.Contains(t, string(content), "DROP CONSTRAINT IF EXISTS "+tt.constraint)
		})
	}
}
