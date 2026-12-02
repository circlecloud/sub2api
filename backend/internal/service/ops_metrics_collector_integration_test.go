//go:build integration

package service

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"testing"
	"time"

	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestOpsMetricsCollectorQueryErrorCountsPostgres(t *testing.T) {
	ctx := context.Background()
	if err := exec.CommandContext(ctx, "docker", "info").Run(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("Docker required for integration tests: %v", err)
		}
		t.Skip("Docker required for integration tests")
	}
	image := os.Getenv("SUB2API_TEST_POSTGRES_IMAGE")
	if image == "" {
		image = "postgres:18.1-alpine3.23"
	}
	pg, err := tcpostgres.Run(ctx, image, tcpostgres.WithDatabase("collector_test"),
		tcpostgres.WithUsername("postgres"), tcpostgres.WithPassword("postgres"), tcpostgres.BasicWaitStrategies())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pg.Terminate(context.Background())) })
	dsn, err := pg.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	// Use only a disposable container and a session-local table.
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(ctx, `CREATE TEMP TABLE ops_error_logs (
		created_at timestamptz, status_code integer, upstream_status_code integer,
		upstream_errors jsonb, error_owner text, is_business_limited boolean,
		is_count_tokens boolean, rectifier_retry_count integer
	)`)
	require.NoError(t, err)
	collector := &OpsMetricsCollector{db: db}
	start := time.Date(2026, 5, 26, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	// Counters: total, business-limited, SLA, upstream-other, upstream-429, upstream-529.
	for _, tc := range []struct {
		name                  string
		status, upstream      any
		events                any
		owner                 string
		business, countTokens bool
		rectifier             any
		offset                time.Duration
		want                  [6]int64
	}{
		{name: "explicit 429 precedes final 503", status: 502, upstream: 429, events: `[{"status_code":503}]`, want: [6]int64{1, 0, 1, 0, 1, 0}},
		{name: "explicit 503 precedes final 429", status: 429, upstream: 503, events: `[{"status_code":429}]`, want: [6]int64{1, 0, 1, 1, 0, 0}},
		{name: "zero upstream uses final 429", status: 502, upstream: 0, events: `[{"status_code":503},{"upstream_status_code":429}]`, want: [6]int64{1, 0, 1, 0, 1, 0}},
		{name: "null upstream uses final 529", status: 502, events: `[{"status_code":429},{"status_code":529}]`, want: [6]int64{1, 0, 1, 0, 0, 1}},
		{name: "early 429 final 503", status: 502, events: `[{"status_code":429},{"status_code":503}]`, want: [6]int64{1, 0, 1, 1, 0, 0}},
		{name: "early 429 final missing status", status: 502, events: `[{"status_code":429},{}]`, want: [6]int64{1, 0, 1, 1, 0, 0}},
		{name: "empty events uses client", status: 429, upstream: 0, events: `[]`, want: [6]int64{1, 0, 1, 0, 1, 0}},
		{name: "json null events uses client", status: 529, events: `null`, want: [6]int64{1, 0, 1, 0, 0, 1}},
		{name: "sql null events uses client", status: 429, want: [6]int64{1, 0, 1, 0, 1, 0}},
		{name: "empty final status uses client", status: 529, events: `[{"status_code":""}]`, want: [6]int64{1, 0, 1, 0, 0, 1}},
		{name: "recovered upstream does not enter SLA", status: 200, upstream: 429, want: [6]int64{0, 0, 0, 0, 1, 0}},
		{name: "local owner excluded upstream", status: 429, upstream: 429, owner: "platform", want: [6]int64{1, 0, 1, 0, 0, 0}},
		{name: "business limited excluded upstream and SLA", status: 429, upstream: 429, business: true, want: [6]int64{1, 1, 0, 0, 0, 0}},
		{name: "count tokens excluded", status: 502, upstream: 429, countTokens: true},
		{name: "rectifier excluded", status: 502, upstream: 429, rectifier: 1},
		{name: "zero rectifier included", status: 502, upstream: 429, rectifier: 0, want: [6]int64{1, 0, 1, 0, 1, 0}},
		{name: "before window excluded", status: 502, upstream: 429, offset: -time.Nanosecond * 1000},
		{name: "end window excluded", status: 502, upstream: 429, offset: time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := db.ExecContext(ctx, "TRUNCATE ops_error_logs")
			require.NoError(t, err)
			owner := tc.owner
			if owner == "" {
				owner = "provider"
			}
			_, err = db.ExecContext(ctx, `INSERT INTO ops_error_logs VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
				start.Add(tc.offset), tc.status, tc.upstream, tc.events, owner, tc.business, tc.countTokens, tc.rectifier)
			require.NoError(t, err)
			a, b, c, d, e, f, err := collector.queryErrorCounts(ctx, start, end)
			require.NoError(t, err)
			require.Equal(t, tc.want, [6]int64{a, b, c, d, e, f})
		})
	}
}
