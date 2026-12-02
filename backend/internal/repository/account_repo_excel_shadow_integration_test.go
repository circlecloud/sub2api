//go:build integration

package repository

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/imroc/req/v3"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

type excelIntegrationFixture struct {
	repo   *accountRepository
	parent *service.Account
	group  *service.Group
	prefix string
}

func newExcelIntegrationFixture(t *testing.T) excelIntegrationFixture {
	t.Helper()
	client := testEntClient(t)
	f := excelIntegrationFixture{repo: newAccountRepositoryWithSQL(client, integrationDB, nil), prefix: fmt.Sprintf("excel-lifecycle-%d", time.Now().UnixNano())}
	f.group = mustCreateGroup(t, client, &service.Group{Name: f.prefix + "-group", Platform: service.PlatformOpenAI, RateMultiplier: 1})
	f.parent = mustCreateAccount(t, client, &service.Account{Name: f.prefix + "-parent", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 5, Priority: 40, Credentials: map[string]any{}, Extra: map[string]any{}})
	require.NoError(t, f.repo.BindGroups(context.Background(), f.parent.ID, []int64{f.group.ID}))
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = integrationDB.ExecContext(ctx, `DELETE FROM scheduler_outbox WHERE account_id IN (SELECT id FROM accounts WHERE name LIKE $1) OR payload @> jsonb_build_object('group_ids', jsonb_build_array($2::bigint))`, f.prefix+"%", f.group.ID)
		_, _ = integrationDB.ExecContext(ctx, `DELETE FROM scheduled_test_plans WHERE account_id IN (SELECT id FROM accounts WHERE name LIKE $1)`, f.prefix+"%")
		_, _ = integrationDB.ExecContext(ctx, `DELETE FROM account_groups WHERE account_id IN (SELECT id FROM accounts WHERE name LIKE $1)`, f.prefix+"%")
		_, _ = integrationDB.ExecContext(ctx, `DELETE FROM accounts WHERE name LIKE $1 AND parent_account_id IS NOT NULL`, f.prefix+"%")
		_, _ = integrationDB.ExecContext(ctx, `DELETE FROM accounts WHERE name LIKE $1`, f.prefix+"%")
		_, _ = integrationDB.ExecContext(ctx, `DELETE FROM groups WHERE id=$1`, f.group.ID)
	})
	return f
}

func (f excelIntegrationFixture) shadow(protocol string) *service.Account {
	quota := service.QuotaDimensionGlobal
	if protocol == service.UpstreamProtocolDefault {
		quota = service.QuotaDimensionSpark
	}
	return &service.Account{Name: f.prefix + "-" + protocol, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, UpstreamProtocol: protocol, QuotaDimension: quota, Credentials: map[string]any{}, Extra: map[string]any{}}
}

func newExcelIntegrationRepository() (*accountRepository, *dbent.Client) {
	// A separate Ent client scopes hooks to one operation; it shares the harness
	// pool and must not close that pool when a test finishes.
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, integrationDB)))
	return newAccountRepositoryWithSQL(client, integrationDB, nil), client
}

func excelIntegrationPause(t *testing.T) (func(context.Context) error, <-chan int, func()) {
	t.Helper()
	entered := make(chan int, 1)
	released := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(released) }) }
	pause := func(ctx context.Context) error {
		tx := dbent.TxFromContext(ctx)
		if tx == nil {
			return fmt.Errorf("pause requires repository transaction")
		}
		rows, err := tx.Client().QueryContext(ctx, "SELECT pg_backend_pid()")
		if err != nil {
			return err
		}
		var pid int
		if !rows.Next() {
			rows.Close()
			return fmt.Errorf("missing backend pid")
		}
		err = rows.Scan(&pid)
		rows.Close()
		if err != nil {
			return err
		}
		entered <- pid
		select {
		case <-released:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return pause, entered, release
}

func waitExcelIntegrationPause(t *testing.T, ctx context.Context, entered <-chan int) int {
	t.Helper()
	select {
	case pid := <-entered:
		return pid
	case <-ctx.Done():
		t.Fatal("transaction never reached pause: ", ctx.Err())
		return 0
	}
}

func requireExcelIntegrationBlockedBy(t *testing.T, ctx context.Context, pid int) {
	t.Helper()
	require.Eventually(t, func() bool {
		var blocked bool
		err := integrationDB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)) AND wait_event_type = 'Lock')`, pid).Scan(&blocked)
		return err == nil && blocked
	}, 10*time.Second, 10*time.Millisecond, "the competing repository operation must actually wait on PostgreSQL locks")
}

func pauseExcelAccountMutation(client *dbent.Client, op ent.Op, after bool, pause func(context.Context) error) {
	client.Account.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			if !m.Op().Is(op) {
				return next.Mutate(ctx, m)
			}
			if !after {
				if err := pause(ctx); err != nil {
					return nil, err
				}
			}
			value, err := next.Mutate(ctx, m)
			if err == nil && after {
				err = pause(ctx)
			}
			return value, err
		})
	})
}

func requireExcelIntegrationNoOrphans(t *testing.T, ctx context.Context, parentID int64) {
	t.Helper()
	var count int
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts child JOIN accounts parent ON parent.id=child.parent_account_id WHERE parent.id=$1 AND child.deleted_at IS NULL AND (parent.deleted_at IS NOT NULL OR parent.platform<>'openai' OR parent.type<>'oauth' OR parent.parent_account_id IS NOT NULL)`, parentID).Scan(&count))
	require.Zero(t, count)
}

func TestExcelShadowIntegrationCoexistAndBatchDelete(t *testing.T) {
	ctx := context.Background()
	f := newExcelIntegrationFixture(t)
	excel, spark := f.shadow(service.UpstreamProtocolExcel), f.shadow(service.UpstreamProtocolDefault)
	groups := []service.AccountGroup{{GroupID: f.group.ID, Priority: 1}}
	for _, shadow := range []*service.Account{spark, excel} {
		require.NoError(t, f.repo.CreateShadowWithAccountGroups(ctx, f.parent.ID, shadow, groups))
		got, err := f.repo.GetByID(ctx, shadow.ID)
		require.NoError(t, err)
		require.Equal(t, shadow.UpstreamProtocol, got.UpstreamProtocol)
		require.Equal(t, shadow.QuotaDimension, got.QuotaDimension)
		require.Equal(t, f.parent.ID, *got.ParentAccountID)
		_, err = integrationDB.ExecContext(ctx, `INSERT INTO scheduled_test_plans (account_id,model_id,cron_expression) VALUES ($1,'gpt-test','0 * * * *')`, shadow.ID)
		require.NoError(t, err)
	}
	all, err := f.repo.ListShadowsByParent(ctx, f.parent.ID)
	require.NoError(t, err)
	require.Len(t, all, 2)
	target := service.AccountBatchDeleteTarget{AccountIDs: []int64{f.parent.ID}}
	preview, err := f.repo.PreviewBatchDeleteTargets(ctx, target)
	require.NoError(t, err)
	require.Equal(t, int64(3), preview.Count)
	require.Equal(t, int64(2), preview.ShadowCount)
	var protocols []string
	for _, a := range preview.Accounts {
		if a.ParentAccountID != nil {
			protocols = append(protocols, a.UpstreamProtocol)
		}
	}
	require.ElementsMatch(t, []string{service.UpstreamProtocolDefault, service.UpstreamProtocolExcel}, protocols)
	result, err := f.repo.DeleteBatchAccounts(ctx, target, preview.TargetHash)
	require.NoError(t, err)
	require.Equal(t, int64(3), result.DeletedCount)
	var deleted, bindings, plans int
	ids := pq.Array([]int64{f.parent.ID, spark.ID, excel.ID})
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE id=ANY($1) AND deleted_at IS NOT NULL`, ids).Scan(&deleted))
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM account_groups WHERE account_id=ANY($1)`, ids).Scan(&bindings))
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled_test_plans WHERE account_id=ANY($1)`, ids).Scan(&plans))
	require.Equal(t, 3, deleted)
	require.Zero(t, bindings)
	require.Zero(t, plans)
	requireExcelIntegrationNoOrphans(t, ctx, f.parent.ID)
}

func TestWebExcelShadowIntegrationSnapshots(t *testing.T) {
	ctx := context.Background()
	f := newExcelIntegrationFixture(t)
	const accessToken = "fixture-web-access-token"
	const workspaceID = "fixture-web-workspace"
	credentials := map[string]any{"session": service.OpenAILoginSessionCredential{
		AccessToken:      accessToken,
		ChatGPTAccountID: workspaceID,
		ExpiresAt:        time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}}
	f.parent.Type = service.AccountTypeWeb
	f.parent.Credentials = credentials
	require.NoError(t, f.repo.Update(ctx, f.parent))
	excel := f.shadow(service.UpstreamProtocolExcel)
	require.NoError(t, f.repo.CreateShadowWithAccountGroups(ctx, f.parent.ID, excel, nil))
	require.NoError(t, f.repo.UpdateExtra(ctx, f.parent.ID, map[string]any{"web_usage": 42, "codex_7d_used_percent": 99, "openai_oauth_codex_7d_used_percent": 99}))

	transport := newInProcessTransport(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "Bearer "+accessToken, r.Header.Get("Authorization"))
		require.Equal(t, workspaceID, r.Header.Get("ChatGPT-Account-ID"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/backend-api/wham/usage":
			_, _ = io.WriteString(w, `{"rate_limit":{"allowed":true,"primary_window":null,"secondary_window":{"used_percent":25,"limit_window_seconds":604800,"reset_after_seconds":518400}},"credits":{"has_credits":true,"balance":"42.75"}}`)
		case "/backend-api/wham/rate-limit-reset-credits":
			_, _ = io.WriteString(w, `{"available_count":0}`)
		default:
			http.NotFound(w, r)
		}
	}, nil)
	quota := service.NewOpenAIQuotaService(f.repo, nil, service.NewOpenAITokenProvider(f.repo, nil, nil), func(string) (*req.Client, error) {
		return newTestReqClient(transport), nil
	})
	usage, err := quota.QueryUsage(ctx, excel.ID)
	require.NoError(t, err)

	// A successful observation cannot be cached if the parent's credentials disappear before the write.
	require.NoError(t, f.repo.UpdateCredentials(ctx, f.parent.ID, nil))
	err = quota.CacheCreditsSnapshot(ctx, excel.ID, usage)
	require.Equal(t, "OPENAI_QUOTA_SHADOW_RESOLVE_FAILED", infraerrors.Reason(err))
	require.ErrorContains(t, err, "excel_parent_credential_unusable")
	parent, err := f.repo.GetByID(ctx, f.parent.ID)
	require.NoError(t, err)
	require.EqualValues(t, 99, parent.Extra["codex_7d_used_percent"])
	require.NotContains(t, parent.Extra, "codex_credits_snapshot")

	require.NoError(t, f.repo.UpdateCredentials(ctx, f.parent.ID, credentials))
	require.NoError(t, quota.CacheCreditsSnapshot(ctx, excel.ID, usage))
	parent, err = f.repo.GetByID(ctx, f.parent.ID)
	require.NoError(t, err)
	require.Equal(t, service.AccountTypeWeb, parent.Type)
	require.EqualValues(t, 42, parent.Extra["web_usage"])
	require.EqualValues(t, 25, parent.Extra["codex_7d_used_percent"])
	require.EqualValues(t, 99, parent.Extra["openai_oauth_codex_7d_used_percent"])
	require.Equal(t, time.Unix(usage.FetchedAt, 0).UTC().Format(time.RFC3339), parent.Extra["codex_usage_complete_at"])
	require.Equal(t, map[string]any{
		"credits":               map[string]any{"has_credits": true, "unlimited": false, "balance": "42.75"},
		"fetched_at":            float64(usage.FetchedAt),
		"observed_at_unix_nano": usage.ObservedAtUnixNano,
	}, parent.Extra["codex_credits_snapshot"])
	child, err := f.repo.GetByID(ctx, excel.ID)
	require.NoError(t, err)
	require.NotContains(t, child.Extra, "codex_7d_used_percent")
	require.NotContains(t, child.Extra, "codex_credits_snapshot")
	for key := range child.Extra {
		require.NotContains(t, key, "openai_oauth_")
	}
	spark := f.shadow(service.UpstreamProtocolDefault)
	err = f.repo.CreateShadowWithAccountGroups(ctx, f.parent.ID, spark, nil)
	require.Equal(t, "SPARK_SHADOW_INVALID_PARENT", infraerrors.Reason(err))
}

func TestExcelShadowIntegrationParentTypeInterleavings(t *testing.T) {
	for _, createFirst := range []bool{true, false} {
		name := "edit_commits_first"
		if createFirst {
			name = "create_commits_first"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			f := newExcelIntegrationFixture(t)
			creator, createClient := newExcelIntegrationRepository()
			editor, editClient := newExcelIntegrationRepository()
			pause, entered, release := excelIntegrationPause(t)
			defer release()
			shadow := f.shadow(service.UpstreamProtocolExcel)
			downgrade := *f.parent
			downgrade.Type = service.AccountTypeAPIKey
			created, edited := make(chan error, 1), make(chan error, 1)
			if createFirst {
				pauseExcelAccountMutation(createClient, ent.OpCreate, false, pause)
				go func() { created <- creator.CreateShadowWithAccountGroups(ctx, f.parent.ID, shadow, nil) }()
				pid := waitExcelIntegrationPause(t, ctx, entered)
				go func() { edited <- editor.Update(ctx, &downgrade) }()
				requireExcelIntegrationBlockedBy(t, ctx, pid)
				release()
				require.NoError(t, <-created)
				require.Equal(t, "SPARK_SHADOW_PARENT_IMMUTABLE_TYPE", infraerrors.Reason(<-edited))
			} else {
				// Pause after the actual parent UPDATE acquired its normal table/row locks,
				// but before the transaction commits, then verify creation really waits.
				pauseExcelAccountMutation(editClient, ent.OpUpdateOne, true, pause)
				go func() { edited <- editor.Update(ctx, &downgrade) }()
				pid := waitExcelIntegrationPause(t, ctx, entered)
				go func() { created <- creator.CreateShadowWithAccountGroups(ctx, f.parent.ID, shadow, nil) }()
				requireExcelIntegrationBlockedBy(t, ctx, pid)
				release()
				require.NoError(t, <-edited)
				require.Equal(t, "EXCEL_SHADOW_INVALID_PARENT", infraerrors.Reason(<-created))
			}
			requireExcelIntegrationNoOrphans(t, ctx, f.parent.ID)
		})
	}
}

func TestExcelShadowIntegrationCreateDeleteInterleavings(t *testing.T) {
	for _, createFirst := range []bool{true, false} {
		name := "delete_commits_first"
		if createFirst {
			name = "create_commits_first"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			f := newExcelIntegrationFixture(t)
			creator, createClient := newExcelIntegrationRepository()
			deleter, deleteClient := newExcelIntegrationRepository()
			target := service.AccountBatchDeleteTarget{AccountIDs: []int64{f.parent.ID}}
			preview, err := f.repo.PreviewBatchDeleteTargets(ctx, target)
			require.NoError(t, err)
			pause, entered, release := excelIntegrationPause(t)
			defer release()
			shadow := f.shadow(service.UpstreamProtocolExcel)
			created, deleted := make(chan error, 1), make(chan error, 1)
			deleteCall := func() { _, err := deleter.DeleteBatchAccounts(ctx, target, preview.TargetHash); deleted <- err }
			if createFirst {
				pauseExcelAccountMutation(createClient, ent.OpCreate, false, pause)
				go func() { created <- creator.CreateShadowWithAccountGroups(ctx, f.parent.ID, shadow, nil) }()
				pid := waitExcelIntegrationPause(t, ctx, entered)
				go deleteCall()
				requireExcelIntegrationBlockedBy(t, ctx, pid)
				release()
				require.NoError(t, <-created)
				require.ErrorIs(t, <-deleted, service.ErrAccountBatchDeleteTargetChanged)
				// A changed target must be re-confirmed, and that confirmation includes Excel.
				fresh, err := f.repo.PreviewBatchDeleteTargets(ctx, target)
				require.NoError(t, err)
				require.Equal(t, int64(2), fresh.Count)
				result, err := f.repo.DeleteBatchAccounts(ctx, target, fresh.TargetHash)
				require.NoError(t, err)
				require.Equal(t, int64(2), result.DeletedCount)
			} else {
				var once sync.Once
				deleteClient.Account.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
					return ent.QuerierFunc(func(ctx context.Context, q ent.Query) (ent.Value, error) {
						value, err := next.Query(ctx, q)
						if err == nil {
							once.Do(func() { err = pause(ctx) })
						}
						return value, err
					})
				}))
				go deleteCall()
				pid := waitExcelIntegrationPause(t, ctx, entered)
				go func() { created <- creator.CreateShadowWithAccountGroups(ctx, f.parent.ID, shadow, nil) }()
				requireExcelIntegrationBlockedBy(t, ctx, pid)
				release()
				require.NoError(t, <-deleted)
				require.ErrorIs(t, <-created, service.ErrAccountNotFound)
			}
			requireExcelIntegrationNoOrphans(t, ctx, f.parent.ID)
		})
	}
}
