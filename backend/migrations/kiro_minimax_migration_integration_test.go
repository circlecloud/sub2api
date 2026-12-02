//go:build integration

package migrations

import (
	"context"
	"database/sql"
	"sort"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestKiroMiniMaxMigrationsPreserveExistingRows(t *testing.T) {
	testcontainers.SkipIfProviderIsNotHealthy(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := tcpostgres.Run(ctx, "postgres:18.1-alpine3.23",
		tcpostgres.WithDatabase("kiro_migration_test"),
		tcpostgres.WithUsername("postgres"), tcpostgres.WithPassword("postgres"),
		tcpostgres.BasicWaitStrategies())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, container.Terminate(context.Background())) })
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	const minimax = "237_add_minimax_platform.sql"
	const opencode = "238_opencode_go_platform.sql"
	chain := []string{minimax, opencode}
	require.True(t, sort.StringsAreSorted(chain))
	t.Run("237_preserves_existing_kiro_and_minimax", func(t *testing.T) {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		_, err = tx.ExecContext(ctx, `
CREATE TEMP TABLE user_platform_quotas (
    id INTEGER PRIMARY KEY, platform TEXT NOT NULL, payload TEXT NOT NULL,
    CONSTRAINT user_platform_quotas_platform_check CHECK (platform <> 'unknown')
) ON COMMIT DROP;
CREATE TEMP TABLE composite_model_routes (
    id INTEGER PRIMARY KEY, target_platform TEXT NOT NULL, payload TEXT NOT NULL,
    CONSTRAINT composite_model_routes_target_platform_check CHECK (target_platform <> 'unknown')
) ON COMMIT DROP;
CREATE TEMP TABLE channel_monitors (provider TEXT NOT NULL) ON COMMIT DROP;
CREATE TEMP TABLE channel_monitor_request_templates (provider TEXT NOT NULL) ON COMMIT DROP;`)
		require.NoError(t, err)
		platforms := []string{"anthropic", "openai", "gemini", "antigravity", "kiro", "grok", "kimi", "zhipu", "deepseek", "minimax"}
		tables := []struct{ name, column string }{
			{"user_platform_quotas", "platform"},
			{"composite_model_routes", "target_platform"},
		}
		for _, table := range tables {
			for id, platform := range platforms {
				_, err := tx.ExecContext(ctx, "INSERT INTO "+table.name+" VALUES ($1, $2, $3)", id, platform, "existing-"+platform)
				require.NoError(t, err)
			}
		}
		content, err := FS.ReadFile(minimax)
		require.NoError(t, err)
		for replay := 0; replay < 2; replay++ {
			_, err = tx.ExecContext(ctx, string(content))
			require.NoError(t, err)
		}
		for _, table := range tables {
			var count int
			require.NoError(t, tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table.name).Scan(&count))
			require.Equal(t, len(platforms), count)
			for id, platform := range platforms {
				var gotPlatform, payload string
				require.NoError(t, tx.QueryRowContext(ctx, "SELECT "+table.column+", payload FROM "+table.name+" WHERE id = $1", id).Scan(&gotPlatform, &payload))
				require.Equal(t, platform, gotPlatform)
				require.Equal(t, "existing-"+platform, payload)
			}
			_, err = tx.ExecContext(ctx, "SAVEPOINT invalid_platform")
			require.NoError(t, err)
			_, err = tx.ExecContext(ctx, "INSERT INTO "+table.name+" VALUES (-1, 'unknown', 'invalid')")
			require.ErrorContains(t, err, "violates check constraint")
			_, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT invalid_platform")
			require.NoError(t, err)
		}
	})
	for _, scenario := range []struct {
		name    string
		applied []string
		rows    []string
	}{
		{"pending_237_with_existing_kiro", nil, []string{"kiro"}},
		{"applied_upstream_237", []string{minimax}, []string{"minimax"}},
		{"applied_upstream_238_with_existing_opencode", []string{minimax, opencode}, []string{"minimax", "opencode_go"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			tx, err := db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			_, err = tx.ExecContext(ctx, `
CREATE TABLE user_platform_quotas (platform TEXT NOT NULL);
CREATE TABLE composite_model_routes (target_platform TEXT NOT NULL);
CREATE TABLE channel_monitors (provider TEXT NOT NULL);
CREATE TABLE channel_monitor_request_templates (provider TEXT NOT NULL);`)
			require.NoError(t, err)
			apply := func(file string) {
				t.Helper()
				content, err := FS.ReadFile(file)
				require.NoError(t, err)
				_, err = tx.ExecContext(ctx, string(content))
				require.NoError(t, err, file)
			}
			applied := make(map[string]bool)
			apply("228_restore_kiro_platform_checks.sql")
			for _, file := range scenario.applied {
				content, err := FS.ReadFile(file)
				require.NoError(t, err)
				// Reconstruct published checks, not the repaired current definitions.
				historical := strings.ReplaceAll(string(content), ", 'kiro'", "")
				_, err = tx.ExecContext(ctx, historical)
				require.NoError(t, err, file)
				applied[file] = true
			}
			insertPlatform := func(platform string) {
				t.Helper()
				for _, table := range []struct{ name, column string }{
					{"user_platform_quotas", "platform"},
					{"composite_model_routes", "target_platform"},
				} {
					_, err := tx.ExecContext(ctx, "INSERT INTO "+table.name+" SELECT $1::text WHERE NOT EXISTS (SELECT 1 FROM "+table.name+" WHERE "+table.column+" = $1)", platform)
					require.NoError(t, err)
				}
			}
			for _, platform := range scenario.rows {
				insertPlatform(platform)
			}
			if applied[opencode] {
				_, err = tx.ExecContext(ctx, `
INSERT INTO channel_monitors VALUES ('opencode_go');
INSERT INTO channel_monitor_request_templates VALUES ('opencode_go');`)
				require.NoError(t, err)
			}
			for _, file := range chain {
				// The runner skips applied migrations after checksum validation.
				if applied[file] {
					continue
				}
				apply(file)
				if file == minimax {
					insertPlatform("minimax")
				}
				if file == opencode {
					// The local 238 must validate existing OpenCode rows as well.
					insertPlatform("opencode_go")
				}
			}
			if applied[opencode] {
				// Applied historical checks remain unchanged until explicitly replayed.
				_, err = tx.ExecContext(ctx, "SAVEPOINT historical_kiro")
				require.NoError(t, err)
				_, err = tx.ExecContext(ctx, "INSERT INTO user_platform_quotas VALUES ('kiro')")
				require.ErrorContains(t, err, "violates check constraint")
				_, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT historical_kiro")
				require.NoError(t, err)
			}
			// Verify explicit replay of the current OpenCode definition.
			apply(opencode)
			for _, platform := range []string{"kiro", "minimax", "opencode_go"} {
				insertPlatform(platform)
			}
			for _, table := range []string{"channel_monitors", "channel_monitor_request_templates"} {
				for _, provider := range []string{"minimax", "opencode_go"} {
					_, err = tx.ExecContext(ctx, "INSERT INTO "+table+" SELECT $1::text WHERE NOT EXISTS (SELECT 1 FROM "+table+" WHERE provider = $1)", provider)
					require.NoError(t, err)
				}
			}
			for _, table := range []struct{ name, column, want string }{
				{"user_platform_quotas", "platform", "kiro,minimax,opencode_go"},
				{"composite_model_routes", "target_platform", "kiro,minimax,opencode_go"},
				{"channel_monitors", "provider", "minimax,opencode_go"},
				{"channel_monitor_request_templates", "provider", "minimax,opencode_go"},
			} {
				var rows string
				require.NoError(t, tx.QueryRowContext(ctx,
					"SELECT string_agg("+table.column+", ',' ORDER BY "+table.column+") FROM "+table.name).Scan(&rows))
				require.Equal(t, table.want, rows)
				_, err = tx.ExecContext(ctx, "SAVEPOINT invalid_platform")
				require.NoError(t, err)
				_, err = tx.ExecContext(ctx, "INSERT INTO "+table.name+" VALUES ('unknown')")
				require.ErrorContains(t, err, "violates check constraint")
				_, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT invalid_platform")
				require.NoError(t, err)
			}
		})
	}
}
