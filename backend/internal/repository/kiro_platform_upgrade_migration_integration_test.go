//go:build integration

package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Wei-Shaw/sub2api/migrations"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

// 使用真实 runner 依次建立发布历史、写入存量数据、执行本地待迁移链。
// 仅注入修改四个相关约束的有限文件集，避免无关业务表和数据清理迁移干扰断言。
func TestKiroPlatformUpgradeRunnerOrder(t *testing.T) {
	testcontainers.SkipIfProviderIsNotHealthy(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := tcpostgres.Run(ctx, "postgres:18.1-alpine3.23",
		tcpostgres.WithDatabase("kiro_upgrade_test"),
		tcpostgres.WithUsername("postgres"), tcpostgres.WithPassword("postgres"),
		tcpostgres.BasicWaitStrategies())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, container.Terminate(context.Background())) })
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	localNames := []string{
		"146_user_platform_quotas_add_kiro.sql",
		"174_user_platform_quotas_restore_kiro.sql",
		"191_allow_kiro_composite_target_platform.sql",
		"228_restore_kiro_platform_checks.sql",
	}
	upstreamNames := []string{
		"157_user_platform_quotas_add_grok.sql",
		"176_channel_monitor_grok_provider.sql",
		"224_user_platform_quotas_add_cn_providers.sql",
		"226_channel_monitor_quota_mode.sql",
		"227_composite_routes_add_cn_providers.sql",
		"237_add_minimax_platform.sql",
		"238_opencode_go_platform.sql",
	}
	current := fstest.MapFS{}
	for _, names := range [][]string{localNames, upstreamNames} {
		for _, name := range names {
			content, err := migrations.FS.ReadFile(name)
			require.NoError(t, err)
			current[name] = &fstest.MapFile{Data: content}
		}
	}
	checksumOf := func(content string) string {
		sum := sha256.Sum256([]byte(strings.TrimSpace(content)))
		return hex.EncodeToString(sum[:])
	}
	history := loadKiroPlatformHistory(t)
	historical := func(t *testing.T, name string) *fstest.MapFile {
		t.Helper()
		file, ok := history[name]
		require.True(t, ok, name)
		return &fstest.MapFile{Data: []byte(file.SQL)}
	}

	resetSchema := func(t *testing.T) {
		t.Helper()
		_, err := db.ExecContext(ctx, `
DROP SCHEMA public CASCADE;
CREATE SCHEMA public;
CREATE TABLE user_platform_quotas (platform TEXT NOT NULL);
CREATE TABLE composite_model_routes (target_platform TEXT NOT NULL);
CREATE TABLE channel_monitors (provider TEXT NOT NULL);
CREATE TABLE channel_monitor_request_templates (provider TEXT NOT NULL);
CREATE TABLE channel_monitor_histories (id BIGINT);
CREATE TABLE accounts (id BIGINT PRIMARY KEY);
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT);`)
		require.NoError(t, err)
	}
	tables := []struct{ name, column string }{
		{"user_platform_quotas", "platform"},
		{"composite_model_routes", "target_platform"},
		{"channel_monitors", "provider"},
		{"channel_monitor_request_templates", "provider"},
	}

	t.Run("新库按原始迁移顺序初始化", func(t *testing.T) {
		resetSchema(t)
		require.NoError(t, applyMigrationsFS(ctx, db, current))
		require.NoError(t, applyMigrationsFS(ctx, db, current))
		var count int
		require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&count))
		require.Equal(t, len(current), count)
		for name, file := range current {
			var checksum string
			require.NoError(t, db.QueryRowContext(ctx, "SELECT checksum FROM schema_migrations WHERE filename = $1", name).Scan(&checksum))
			require.Equal(t, checksumOf(string(file.Data)), checksum, name)
		}
		for _, table := range tables {
			for _, platform := range []string{"anthropic", "openai", "gemini", "antigravity", "grok", "kimi", "zhipu", "deepseek", "minimax", "opencode_go"} {
				_, err := db.ExecContext(ctx, "INSERT INTO "+table.name+" ("+table.column+") VALUES ($1)", platform)
				require.NoError(t, err)
			}
			_, err := db.ExecContext(ctx, "INSERT INTO "+table.name+" ("+table.column+") VALUES ('kiro')")
			if table.column == "provider" {
				require.ErrorContains(t, err, "violates check constraint")
			} else {
				require.NoError(t, err)
			}
			_, err = db.ExecContext(ctx, "INSERT INTO "+table.name+" ("+table.column+") VALUES ('unknown')")
			require.ErrorContains(t, err, "violates check constraint")
		}
	})

	t.Run("241保留既有Kiro并增加TypeSafe", func(t *testing.T) {
		resetSchema(t)
		require.NoError(t, applyMigrationsFS(ctx, db, current))
		for _, table := range tables[:2] {
			_, err := db.ExecContext(ctx, "INSERT INTO "+table.name+" ("+table.column+") VALUES ('kiro')")
			require.NoError(t, err)
		}
		const name = "241_add_typesafe_platform.sql"
		content, err := migrations.FS.ReadFile(name)
		require.NoError(t, err)
		upgrade := fstest.MapFS{name: &fstest.MapFile{Data: content}}
		require.NoError(t, applyMigrationsFS(ctx, db, upgrade))
		require.NoError(t, applyMigrationsFS(ctx, db, upgrade))
		for _, table := range tables {
			if table.column != "provider" {
				var count int
				require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table.name+" WHERE "+table.column+" = 'kiro'").Scan(&count))
				require.Equal(t, 1, count)
			}
			for _, platform := range []string{"kiro", "typesafe", "unknown"} {
				_, err := db.ExecContext(ctx, "INSERT INTO "+table.name+" ("+table.column+") VALUES ($1)", platform)
				if table.column == "provider" || platform == "unknown" {
					require.ErrorContains(t, err, "violates check constraint")
				} else {
					require.NoError(t, err)
				}
			}
		}
	})

	// 已应用上游 241 时，补跑任一本地起点均须保留 TypeSafe；241 自身只校验并跳过。
	for _, first := range localNames {
		for _, withData := range []bool{false, true} {
			label := "空表"
			if withData {
				label = "已有TypeSafe"
			}
			t.Run("241已应用/"+first+"/"+label, func(t *testing.T) {
				resetSchema(t)
				upstream := fstest.MapFS{}
				for _, name := range upstreamNames {
					upstream[name] = historical(t, name)
				}
				const name241 = "241_add_typesafe_platform.sql"
				data, err := migrations.FS.ReadFile(name241)
				require.NoError(t, err)
				// 精确还原上游发布版，并验证其 checksum，而非伪造迁移记录。
				original := strings.ReplaceAll(string(data), "'kiro', ", "")
				require.Equal(t, "b6559525bf8d0b5d7c617e7415944f0d1fae8c408e9131ace84139795f66dcd2", checksumOf(original))
				upstream[name241] = &fstest.MapFile{Data: []byte(original)}
				require.NoError(t, applyMigrationsFS(ctx, db, upstream))
				_, err = db.ExecContext(ctx, "CREATE TABLE prior_migrations AS SELECT * FROM schema_migrations")
				require.NoError(t, err)
				if withData {
					for _, table := range tables[:2] {
						_, err := db.ExecContext(ctx, "INSERT INTO "+table.name+" ("+table.column+") VALUES ('typesafe')")
						require.NoError(t, err)
					}
				}
				upgrade := fstest.MapFS{name241: &fstest.MapFile{Data: data}}
				for _, name := range localNames {
					if name >= first {
						upgrade[name] = current[name]
					}
				}
				require.NoError(t, applyMigrationsFS(ctx, db, upgrade))
				require.NoError(t, applyMigrationsFS(ctx, db, upgrade))
				var changed int
				require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (
SELECT * FROM prior_migrations EXCEPT SELECT * FROM schema_migrations
) AS changed`).Scan(&changed))
				require.Zero(t, changed)
				for name, file := range upgrade {
					if name == name241 {
						continue
					}
					var checksum string
					require.NoError(t, db.QueryRowContext(ctx, "SELECT checksum FROM schema_migrations WHERE filename = $1", name).Scan(&checksum))
					require.Equal(t, checksumOf(string(file.Data)), checksum)
				}
				for _, table := range tables {
					if table.column != "provider" {
						var count int
						require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table.name+" WHERE "+table.column+" = 'typesafe'").Scan(&count))
						want := 0
						if withData {
							want = 1
						}
						require.Equal(t, want, count)
						var definition string
						require.NoError(t, db.QueryRowContext(ctx, "SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = $1", table.name+"_"+table.column+"_check").Scan(&definition))
						require.Contains(t, definition, "'kiro'")
						require.Contains(t, definition, "'typesafe'")
					}
					for _, platform := range []string{"anthropic", "openai", "gemini", "antigravity", "grok", "kimi", "zhipu", "deepseek", "minimax", "opencode_go", "kiro", "typesafe", "unknown"} {
						_, err := db.ExecContext(ctx, "INSERT INTO "+table.name+" ("+table.column+") VALUES ($1)", platform)
						if platform == "unknown" || (table.column == "provider" && (platform == "kiro" || platform == "typesafe")) {
							require.ErrorContains(t, err, "violates check constraint")
						} else {
							require.NoError(t, err)
						}
					}
				}
			})
		}
	}

	for _, scenario := range []struct {
		name         string
		localApplied int
		opencode     bool
	}{
		{"上游237已应用_全部本地迁移待执行", 0, false},
		{"上游238已应用_全部本地迁移待执行", 0, true},
		{"上游238已应用_本地174起待执行", 1, true},
		{"上游238已应用_本地191起待执行", 2, true},
		{"上游238已应用_仅本地228待执行", 3, true},
		{"旧本地228已应用_保留历史记录", 4, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			resetSchema(t)
			if scenario.localApplied > 0 {
				legacy := fstest.MapFS{}
				for _, name := range localNames[:scenario.localApplied] {
					legacy[name] = historical(t, name)
				}
				require.NoError(t, applyMigrationsFS(ctx, db, legacy))
			}
			upstream := fstest.MapFS{}
			for _, name := range upstreamNames {
				if name == "238_opencode_go_platform.sql" && !scenario.opencode {
					continue
				}
				upstream[name] = historical(t, name)
			}
			require.NoError(t, applyMigrationsFS(ctx, db, upstream))
			var applied228 bool
			require.NoError(t, db.QueryRowContext(ctx,
				"SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE filename = $1)", localNames[3]).Scan(&applied228))
			require.Equal(t, scenario.localApplied == 4, applied228)
			// 生产表实际使用 filename/checksum/applied_at；保存完整旧记录以确认跳过而非改写。
			_, err = db.ExecContext(ctx, "CREATE TABLE prior_migrations AS SELECT * FROM schema_migrations")
			require.NoError(t, err)
			providers := []string{"anthropic", "openai", "gemini", "antigravity", "grok", "kimi", "zhipu", "deepseek", "minimax"}
			if scenario.opencode {
				providers = append(providers, "opencode_go")
			}
			for _, table := range tables {
				for _, provider := range providers {
					_, err := db.ExecContext(ctx, "INSERT INTO "+table.name+" ("+table.column+") VALUES ($1)", provider)
					require.NoError(t, err)
				}
			}
			// 从最早缺失的本地文件开始，由 runner 自己排序、校验、跳过和事务记账。
			require.NoError(t, applyMigrationsFS(ctx, db, current))
			require.NoError(t, applyMigrationsFS(ctx, db, current))
			var changed, count int
			require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (
SELECT * FROM prior_migrations EXCEPT SELECT * FROM schema_migrations
) AS changed`).Scan(&changed))
			require.Zero(t, changed)
			require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&count))
			require.Equal(t, len(current), count)
			for name, file := range current {
				var checksum string
				require.NoError(t, db.QueryRowContext(ctx, "SELECT checksum FROM schema_migrations WHERE filename = $1", name).Scan(&checksum))
				want := checksumOf(string(file.Data))
				if prior, existed := upstream[name]; existed {
					want = checksumOf(string(prior.Data))
				}
				for _, local := range localNames[:scenario.localApplied] {
					if name == local {
						want = checksumOf(string(historical(t, name).Data))
					}
				}
				require.Equal(t, want, checksum, name)
			}
			for _, table := range tables {
				rows, err := db.QueryContext(ctx, "SELECT "+table.column+" FROM "+table.name)
				require.NoError(t, err)
				var got []string
				for rows.Next() {
					var provider string
					require.NoError(t, rows.Scan(&provider))
					got = append(got, provider)
				}
				require.NoError(t, rows.Err())
				require.NoError(t, rows.Close())
				require.ElementsMatch(t, providers, got, table.name)
				for _, provider := range append(append([]string{}, providers...), "opencode_go") {
					_, err := db.ExecContext(ctx, "INSERT INTO "+table.name+" ("+table.column+") VALUES ($1)", provider)
					require.NoError(t, err)
				}
				_, err = db.ExecContext(ctx, "INSERT INTO "+table.name+" ("+table.column+") VALUES ('kiro')")
				// When every migration was already applied, the runner preserves historical checks.
				if table.column == "provider" || (scenario.localApplied == len(localNames) && scenario.opencode) {
					require.ErrorContains(t, err, "violates check constraint")
				} else {
					require.NoError(t, err)
				}
				_, err = db.ExecContext(ctx, "INSERT INTO "+table.name+" ("+table.column+") VALUES ('unknown')")
				require.ErrorContains(t, err, "violates check constraint")
			}
		})
	}

	// Each failure is exercised against a real, disposable database. Even the
	// unknown upstream checksum comes from executing SQL, never a fabricated record.
	for _, name := range localNames {
		for _, failure := range []string{"unknown_file", "unknown_upstream", "invalid_row", "record_failure"} {
			t.Run(name+"/"+failure, func(t *testing.T) {
				resetSchema(t)
				upstream := fstest.MapFS{}
				for _, upstreamName := range upstreamNames {
					upstream[upstreamName] = historical(t, upstreamName)
				}
				if failure == "unknown_upstream" {
					file := upstream["238_opencode_go_platform.sql"]
					file.Data = append(file.Data, []byte("\n-- unrecognized upstream revision")...)
				}
				require.NoError(t, applyMigrationsFS(ctx, db, upstream))
				for _, table := range tables {
					for _, platform := range []string{"anthropic", "openai", "gemini", "antigravity", "grok", "kimi", "zhipu", "deepseek", "minimax", "opencode_go"} {
						_, err := db.ExecContext(ctx, "INSERT INTO "+table.name+" ("+table.column+") VALUES ($1)", platform)
						require.NoError(t, err)
					}
				}
				if failure == "invalid_row" {
					table := tables[0]
					if name == localNames[2] {
						table = tables[1]
					}
					_, err := db.ExecContext(ctx, "ALTER TABLE "+table.name+" DROP CONSTRAINT "+table.name+"_"+table.column+"_check; INSERT INTO "+table.name+" ("+table.column+") VALUES ('unknown')")
					require.NoError(t, err)
				}
				for _, table := range tables {
					_, err := db.ExecContext(ctx, "CREATE TABLE prior_"+table.name+" AS SELECT * FROM "+table.name)
					require.NoError(t, err)
				}
				_, err := db.ExecContext(ctx, `CREATE TABLE prior_migrations AS SELECT * FROM schema_migrations;
CREATE TABLE prior_platform_checks AS
SELECT conrelid::regclass::text AS table_name, conname, pg_get_constraintdef(oid) AS definition, convalidated
FROM pg_constraint WHERE conname IN ('user_platform_quotas_platform_check',
'composite_model_routes_target_platform_check', 'channel_monitors_provider_check',
'channel_monitor_request_templates_provider_check')`)
				require.NoError(t, err)
				if failure == "record_failure" {
					_, err := db.ExecContext(ctx, `CREATE FUNCTION reject_kiro_record() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'blocked migration record'; END $$;
CREATE TRIGGER reject_kiro_record BEFORE INSERT ON schema_migrations
FOR EACH ROW EXECUTE FUNCTION reject_kiro_record()`)
					require.NoError(t, err)
				}
				data := string(current[name].Data)
				if failure == "unknown_file" {
					data += "\n-- unexpected edit"
				}
				err = applyMigrationsFS(ctx, db, fstest.MapFS{name: &fstest.MapFile{Data: []byte(data)}})
				switch failure {
				case "unknown_file", "unknown_upstream":
					require.ErrorContains(t, err, "checksum mismatch")
				case "invalid_row":
					require.ErrorContains(t, err, "violated by some row")
				case "record_failure":
					require.ErrorContains(t, err, "record migration "+name)
					require.ErrorContains(t, err, "blocked migration record")
				}
				for _, table := range append(append([]struct{ name, column string }{}, tables...), struct{ name, column string }{name: "schema_migrations"}) {
					prior := "prior_" + table.name
					if table.name == "schema_migrations" {
						prior = "prior_migrations"
					}
					var changed int
					require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM ((SELECT * FROM "+prior+" EXCEPT ALL SELECT * FROM "+table.name+") UNION ALL (SELECT * FROM "+table.name+" EXCEPT ALL SELECT * FROM "+prior+")) AS changed").Scan(&changed))
					require.Zero(t, changed, table.name)
				}
				var changed int
				require.NoError(t, db.QueryRowContext(ctx, `WITH current_checks AS (
SELECT conrelid::regclass::text AS table_name, conname, pg_get_constraintdef(oid) AS definition, convalidated
FROM pg_constraint WHERE conname IN ('user_platform_quotas_platform_check',
'composite_model_routes_target_platform_check', 'channel_monitors_provider_check',
'channel_monitor_request_templates_provider_check'))
SELECT COUNT(*) FROM ((SELECT * FROM prior_platform_checks EXCEPT SELECT * FROM current_checks)
UNION ALL (SELECT * FROM current_checks EXCEPT SELECT * FROM prior_platform_checks)) AS changed`).Scan(&changed))
				require.Zero(t, changed, "failed migration must roll back its CHECK changes")
			})
		}
	}
}
