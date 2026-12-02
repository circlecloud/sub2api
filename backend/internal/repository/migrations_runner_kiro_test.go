package repository

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

// Git archive preserves the source bytes; no current-file reverse substitutions.
// Each entry identifies the full commit:path and both raw and runner checksums.
//
//go:embed kiro_platform_history_test.json
var kiroPlatformHistoryJSON []byte

type kiroPlatformHistoryFile struct {
	Source   string `json:"source"`
	SHA256   string `json:"sha256"`
	Checksum string `json:"checksum"`
	SQL      string `json:"sql"`
}

func loadKiroPlatformHistory(t *testing.T) map[string]kiroPlatformHistoryFile {
	t.Helper()
	var files map[string]kiroPlatformHistoryFile
	require.NoError(t, json.Unmarshal(kiroPlatformHistoryJSON, &files))
	expected := map[string]string{
		"146_user_platform_quotas_add_kiro.sql":         "49762ef54696eef7df4f9abcce03bff2628dd5e08a245f3525bf57b34268265b",
		"174_user_platform_quotas_restore_kiro.sql":     "bb7a2daacb88f64ab6f28c1f5c61ac48ad22dcaf18aa2b08a0b24fe723cd2a65",
		"191_allow_kiro_composite_target_platform.sql":  "1b16383738dfec24a439a383b3aa6cbaa586310c7e44b316098745307c0f0405",
		"228_restore_kiro_platform_checks.sql":          "a4f14947e27625ae0a97484ab039c18467b6f30691fb6723a0068e7fd6361e0b",
		"157_user_platform_quotas_add_grok.sql":         "5cace8fa32c6174a72721cd9b01f28f4545de1fd7bcd9ca196a4225056ec4fb8",
		"176_channel_monitor_grok_provider.sql":         "75c6ab5b748433e072e227a9070d5c2f22adfe1d333be85445397f784efda308",
		"224_user_platform_quotas_add_cn_providers.sql": "5227db3c1a6a1e2e422a9f9ba9d1f490c708b6c6dd91ce89f3c48115421a3e55",
		"226_channel_monitor_quota_mode.sql":            "c36c6c0ec6cc8727bb986e8cdc645990dcf8dad8f56a8c4647422e24e9dff88d",
		"227_composite_routes_add_cn_providers.sql":     "ff6e3323b4bcb195a4f11bfa9b1b22286e77169f551b5c4294ab3d31828d8ff8",
		"237_add_minimax_platform.sql":                  "f4c73d2dbce114ca7ade1aac51998c3465490f4f3c9b3e868e53590f3fa8601b",
		"238_opencode_go_platform.sql":                  "6f987e251519bd3759e60da44620a5d777494cceb333b6ce394aa0ea536ef5a2",
	}
	require.Len(t, files, len(expected))
	for name, checksum := range expected {
		file, ok := files[name]
		require.True(t, ok, name)
		source := "cdb5cfaf6c8cb08612ef552a4458d8d0b5850184"
		switch name {
		case "146_user_platform_quotas_add_kiro.sql", "174_user_platform_quotas_restore_kiro.sql", "191_allow_kiro_composite_target_platform.sql", "228_restore_kiro_platform_checks.sql":
			source = "3ae973a44ea23f2685569c8d00514427645e24d7"
		}
		require.Equal(t, source+":backend/migrations/"+name, file.Source)
		sum := sha256.Sum256([]byte(file.SQL))
		require.Equal(t, file.SHA256, hex.EncodeToString(sum[:]), name)
		require.Equal(t, checksum, file.Checksum, name)
		require.Equal(t, checksum, migrationChecksum(file.SQL), name)
		if rule, ok := migrationChecksumCompatibilityRules[name]; ok {
			_, known := rule.acceptedDBChecksum[checksum]
			require.True(t, known, "历史夹具必须匹配已发布 checksum: %s", name)
		}
	}
	return files
}

func TestKiroPlatformHistoricalFixtures(t *testing.T) {
	loadKiroPlatformHistory(t)
}

func TestKiroPlatformUpgradeSQL(t *testing.T) {
	history := loadKiroPlatformHistory(t)
	const upstream237 = "237_add_minimax_platform.sql"
	const upstream238 = "238_opencode_go_platform.sql"
	const upstream241 = "241_add_typesafe_platform.sql"
	for _, name := range []string{
		"146_user_platform_quotas_add_kiro.sql",
		"174_user_platform_quotas_restore_kiro.sql",
		"191_allow_kiro_composite_target_platform.sql",
		"228_restore_kiro_platform_checks.sql",
	} {
		for _, scenario := range []struct {
			name       string
			applied    []string
			historical bool
			tamperFile bool
			tamperDB   bool
		}{
			{name: "fresh"},
			{name: "after237", applied: []string{upstream237}},
			{name: "after238", applied: []string{upstream238}},
			{name: "afterBoth", applied: []string{upstream237, upstream238}},
			{name: "after241", applied: []string{upstream241}},
			{name: "historicalAfter241", applied: []string{upstream241}, historical: true},
			{name: "unknownUpstream241", applied: []string{upstream241}, tamperDB: true},
			{name: "knownHistoricalFile", applied: []string{upstream238}, historical: true},
			{name: "unknownFile", applied: []string{upstream238}, tamperFile: true},
			{name: "unknownUpstream237", applied: []string{upstream237}, tamperDB: true},
			{name: "unknownUpstream238", applied: []string{upstream237, upstream238}, tamperDB: true},
		} {
			t.Run(name+"/"+scenario.name, func(t *testing.T) {
				data, err := migrations.FS.ReadFile(name)
				require.NoError(t, err)
				content := strings.TrimSpace(string(data))
				if scenario.historical {
					content = strings.TrimSpace(history[name].SQL)
				}
				if scenario.tamperFile {
					content += "\n-- unexpected edit"
				}
				db, mock, err := sqlmock.New()
				require.NoError(t, err)
				defer db.Close()
				mock.ExpectBegin()
				rows := sqlmock.NewRows([]string{"filename", "checksum"})
				for i, upstream := range scenario.applied {
					checksum := history[upstream].Checksum
					if upstream == upstream241 {
						checksum = "b6559525bf8d0b5d7c617e7415944f0d1fae8c408e9131ace84139795f66dcd2"
					}
					if scenario.tamperDB && i == len(scenario.applied)-1 {
						checksum = "unknown"
					}
					rows.AddRow(upstream, checksum)
				}
				mock.ExpectQuery("SELECT filename, checksum FROM schema_migrations").WillReturnRows(rows).RowsWillBeClosed()
				mock.ExpectRollback()
				tx, err := db.Begin()
				require.NoError(t, err)
				got, err := kiroPlatformUpgradeSQL(context.Background(), tx, name, content, migrationChecksum(content))
				require.NoError(t, tx.Rollback())
				require.NoError(t, mock.ExpectationsWereMet())
				if scenario.tamperFile || scenario.tamperDB {
					require.ErrorContains(t, err, "checksum mismatch")
					require.Empty(t, got)
					return
				}
				require.NoError(t, err)
				if scenario.name == "after241" || scenario.name == "historicalAfter241" {
					require.Contains(t, got, "'typesafe'")
				} else {
					require.NotContains(t, got, "'typesafe'")
				}
				if len(scenario.applied) == 0 || (scenario.historical && scenario.name != "historicalAfter241") {
					require.Equal(t, content, got)
					return
				}
				require.NotEqual(t, content, got)
				for _, platform := range []string{"anthropic", "openai", "gemini", "antigravity", "grok", "kiro", "kimi", "zhipu", "deepseek", "minimax"} {
					checks := 1
					if name == "228_restore_kiro_platform_checks.sql" {
						checks = 2
					}
					require.Equal(t, checks, strings.Count(got, "'"+platform+"'"), platform)
				}
				if scenario.name == "after237" {
					require.NotContains(t, got, "'opencode_go'")
				} else {
					require.Contains(t, got, "'opencode_go'")
				}
				// SQL outside the membership list (including table and constraint names) stays identical.
				for _, platform := range []string{"kimi", "zhipu", "deepseek", "minimax", "opencode_go", "typesafe"} {
					if !strings.Contains(content, "'"+platform+"'") {
						got = strings.ReplaceAll(got, ", '"+platform+"'", "")
					}
				}
				require.Equal(t, content, got)
			})
		}
	}
	t.Run("unrelatedFilenameDoesNotQueryOrAdapt", func(t *testing.T) {
		for _, name := range []string{"146_other.sql", upstream237, upstream238, "238_purge_unlimited_user_platform_quotas.sql"} {
			content := history["146_user_platform_quotas_add_kiro.sql"].SQL
			got, err := kiroPlatformUpgradeSQL(context.Background(), nil, name, content, migrationChecksum(content))
			require.NoError(t, err)
			require.Equal(t, content, got)
		}
	})
}
