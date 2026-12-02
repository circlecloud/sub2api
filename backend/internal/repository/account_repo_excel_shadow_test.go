package repository

import (
	"context"
	"entgo.io/ent"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestExcelShadowRepositoryQueries(t *testing.T) {
	var actualSQL string
	matcher := sqlmock.QueryMatcherFunc(func(_, actual string) error { actualSQL = actual; return nil })
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	repo := newAccountRepositoryWithSQL(client, db, nil)
	localCredentials := []byte(`{"header_override_enabled":true,"header_overrides":{"x-shadow":"local"},"model_mapping":{"model":"target"}}`)
	rows := sqlmock.NewRows([]string{"id", "parent_account_id", "quota_dimension", "upstream_protocol", "credentials"}).
		AddRow(11, 10, "global", "excel", localCredentials).
		AddRow(12, 10, "spark", "default", localCredentials)
	mock.ExpectQuery("children").WillReturnRows(rows)
	result, err := repo.ListShadowsByParent(context.Background(), 10)
	require.NoError(t, err)
	require.Len(t, result, 2)
	require.True(t, result[0].IsBasispointsExcelShadow())
	require.True(t, result[1].IsSparkShadow())
	for _, account := range result {
		require.Equal(t, true, account.Credentials["header_override_enabled"])
		require.Equal(t, map[string]any{"x-shadow": "local"}, account.Credentials["header_overrides"])
		require.Equal(t, map[string]any{"model": "target"}, account.Credentials["model_mapping"])
	}
	_, where, found := strings.Cut(actualSQL, " WHERE ")
	require.True(t, found)
	require.Contains(t, where, "parent_account_id")
	require.Contains(t, where, "deleted_at")
	require.NotContains(t, where, "quota_dimension")
	require.NotContains(t, where, "upstream_protocol")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestExcelShadowRepositoryCreateProtocol(t *testing.T) {
	var actualSQL string
	matcher := sqlmock.QueryMatcherFunc(func(_, actual string) error { actualSQL = actual; return nil })
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	pid := int64(10)
	account := &service.Account{Name: "excel", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, ParentAccountID: &pid, UpstreamProtocol: service.UpstreamProtocolExcel, QuotaDimension: service.QuotaDimensionGlobal}
	mock.ExpectQuery("create").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11))
	require.NoError(t, createAccountRecord(context.Background(), client, account))
	require.Contains(t, actualSQL, "upstream_protocol")
	require.Equal(t, int64(11), account.ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestExcelShadowCompactCacheRoundTrip(t *testing.T) {
	pid := int64(10)
	payload, err := encodeCompactOpenAIChunk([]service.Account{
		{ID: 11, ParentAccountID: &pid, Platform: service.PlatformOpenAI, QuotaDimension: service.QuotaDimensionGlobal, UpstreamProtocol: service.UpstreamProtocolExcel},
		{ID: 12, ParentAccountID: &pid, Platform: service.PlatformOpenAI, QuotaDimension: service.QuotaDimensionSpark},
	})
	require.NoError(t, err)
	accounts, err := decodeCompactOpenAIChunk(payload)
	require.NoError(t, err)
	require.Len(t, accounts, 2)
	require.True(t, accounts[0].IsBasispointsExcelShadow())
	require.Equal(t, pid, accounts[0].ResourceAccountID())
	require.True(t, accounts[1].IsSparkShadow())
	require.Equal(t, int64(12), accounts[1].ResourceAccountID())
	legacy, err := decodeCompactOpenAIChunk(`[{"id":12,"parent_account_id":10,"quota_dimension":"spark"}]`)
	require.NoError(t, err)
	require.Equal(t, service.UpstreamProtocolDefault, legacy[0].UpstreamProtocolOrDefault())
}

func TestExcelShadowBatchDeleteTargetsIncludeAllKinds(t *testing.T) {
	var queries []string
	matcher := sqlmock.QueryMatcherFunc(func(_, actual string) error { queries = append(queries, actual); return nil })
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	repo := newAccountRepositoryWithSQL(client, db, nil)
	mock.ExpectQuery("parent").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(10))
	mock.ExpectQuery("children").WillReturnRows(sqlmock.NewRows([]string{"id", "parent_account_id", "quota_dimension", "upstream_protocol"}).AddRow(11, 10, "global", "excel").AddRow(12, 10, "spark", "default"))
	accounts, direct, missing, err := repo.resolveBatchDeleteTargets(context.Background(), client, service.AccountBatchDeleteTarget{AccountIDs: []int64{10}}, false)
	require.NoError(t, err)
	require.Len(t, accounts, 3)
	require.Equal(t, []int64{10}, direct)
	require.Empty(t, missing)
	_, where, ok := strings.Cut(queries[1], " WHERE ")
	require.True(t, ok)
	require.Contains(t, where, "parent_account_id")
	require.NotContains(t, where, "quota_dimension")
	require.NotContains(t, where, "upstream_protocol")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestExcelShadowBatchDeletePreview(t *testing.T) {
	pid := int64(10)
	preview := buildAccountBatchDeletePreview([]*dbent.Account{
		{ID: pid, Name: "parent", UpstreamProtocol: dbaccount.UpstreamProtocolDefault},
		{ID: 11, Name: "excel", ParentAccountID: &pid, UpstreamProtocol: dbaccount.UpstreamProtocolExcel},
		{ID: 12, Name: "spark", ParentAccountID: &pid, UpstreamProtocol: dbaccount.UpstreamProtocolDefault},
	}, []int64{pid}, nil)
	require.Equal(t, int64(3), preview.Count)
	require.Equal(t, int64(2), preview.ShadowCount)
	require.Equal(t, service.UpstreamProtocolExcel, preview.Accounts[1].UpstreamProtocol)
	require.True(t, preview.Accounts[1].IsShadow)
}

func TestExcelShadowRepositoryUpdateProtocol(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	repo := newAccountRepositoryWithSQL(client, db, nil)
	rows := sqlmock.NewRows([]string{"identity", "ollama_group", "ollama_proxy", "enabled", "rate_sync", "snapshot", "session", "auto", "ollama_snapshot", "opencode_group", "opencode_auto", "opencode_snapshot", "grok_observed_models", "upstream_model_metadata", "group_sync_enabled", "extra"}).AddRow(true, false, false, nil, nil, nil, nil, nil, nil, false, nil, nil, nil, nil, nil, []byte(`{}`))
	mock.ExpectQuery("SELECT").WillReturnRows(rows)
	credentials := map[string]any{"model_mapping": map[string]any{"model": "target"}, "header_override_enabled": true, "header_overrides": map[string]any{"x-shadow": "local"}}
	called := false
	client.Account.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			m := mutation.(*dbent.AccountMutation)
			protocol, ok := m.UpstreamProtocol()
			require.True(t, ok)
			require.Equal(t, dbaccount.UpstreamProtocolExcel, protocol)
			quota, ok := m.QuotaDimension()
			require.True(t, ok)
			require.Equal(t, dbaccount.QuotaDimensionGlobal, quota)
			stored, ok := m.Credentials()
			require.True(t, ok)
			require.Equal(t, credentials, stored)
			called = true
			return &dbent.Account{ID: 11}, nil
		})
	})
	pid := int64(10)
	_, err = repo.updateLockedAccount(context.Background(), client, &service.Account{ID: 11, Name: "excel", ParentAccountID: &pid, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, UpstreamProtocol: service.UpstreamProtocolExcel, Credentials: credentials}, service.AccountBillingSettingsUpdate{})
	require.NoError(t, err)
	require.True(t, called)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestExcelShadowAtomicCreateRevalidatesLockedParent(t *testing.T) {
	for _, tt := range []struct {
		name, platform, kind, reason string
		parentID                     any
	}{
		{"parent downgraded to api key", service.PlatformOpenAI, service.AccountTypeAPIKey, "EXCEL_SHADOW_INVALID_PARENT", nil},
		{"parent moved platform", service.PlatformAnthropic, service.AccountTypeOAuth, "EXCEL_SHADOW_INVALID_PARENT", nil},
		{"parent became a shadow", service.PlatformOpenAI, service.AccountTypeOAuth, "EXCEL_SHADOW_PARENT_IS_SHADOW", int64(9)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var queries []string
			matcher := sqlmock.QueryMatcherFunc(func(_, actual string) error { queries = append(queries, actual); return nil })
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
			require.NoError(t, err)
			client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
			t.Cleanup(func() { _ = client.Close() })
			repo := newAccountRepositoryWithSQL(client, db, nil)
			mock.ExpectBegin()
			mock.ExpectExec("table lock").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery("locked parent").WillReturnRows(sqlmock.NewRows([]string{"id", "platform", "type", "parent_account_id"}).AddRow(10, tt.platform, tt.kind, tt.parentID))
			mock.ExpectRollback()
			shadow := &service.Account{Name: "excel", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, UpstreamProtocol: service.UpstreamProtocolExcel, QuotaDimension: service.QuotaDimensionGlobal}
			err = repo.CreateShadowWithAccountGroups(context.Background(), 10, shadow, nil)
			require.Equal(t, tt.reason, infraerrors.Reason(err))
			require.Len(t, queries, 2, "no insert can occur after a stale parent preflight")
			require.Contains(t, queries[0], "SHARE ROW EXCLUSIVE")
			require.Contains(t, queries[1], "FOR UPDATE")
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestExcelShadowAtomicCreateStoresIndependentConfiguration(t *testing.T) {
	for _, protocol := range []string{service.UpstreamProtocolExcel, service.UpstreamProtocolDefault} {
		t.Run(protocol, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
			t.Cleanup(func() { _ = client.Close() })
			repo := newAccountRepositoryWithSQL(client, db, nil)
			mock.ExpectBegin()
			mock.ExpectExec("LOCK TABLE").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows([]string{"id", "platform", "type", "concurrency", "priority", "rate_multiplier", "load_factor", "proxy_id", "extra"}).AddRow(10, "openai", "oauth", 27, 37, 2.5, 19, 7, []byte(`{"openai_long_context_billing_enabled":true,"proxy_pool_config":{"count":2,"concurrency":3}}`)))
			mock.ExpectQuery("INSERT INTO \"accounts\"").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11))
			mock.ExpectExec("INSERT INTO scheduler_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectCommit()
			quota := service.QuotaDimensionGlobal
			if protocol == service.UpstreamProtocolDefault {
				quota = service.QuotaDimensionSpark
			}
			shadow := &service.Account{Name: "shadow", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, UpstreamProtocol: protocol, QuotaDimension: quota, Concurrency: 1, Priority: 50, Credentials: map[string]any{"model_mapping": map[string]any{"model": "target"}}}
			checked := false
			client.Account.Use(func(next ent.Mutator) ent.Mutator {
				return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
					m := mutation.(*dbent.AccountMutation)
					concurrency, _ := m.Concurrency()
					priority, _ := m.Priority()
					require.Equal(t, 1, concurrency)
					require.Equal(t, 50, priority)
					extra, _ := m.Extra()
					proxy, hasProxy := m.ProxyID()
					if protocol == service.UpstreamProtocolExcel {
						require.False(t, hasProxy)
						require.Empty(t, extra)
					} else {
						require.True(t, hasProxy)
						require.Equal(t, int64(7), proxy)
						require.Equal(t, true, extra["openai_long_context_billing_enabled"])
						require.Equal(t, map[string]any{"count": 2, "concurrency": 3}, extra[service.AccountProxyPoolConfigExtraKey])
					}
					checked = true
					return next.Mutate(ctx, mutation)
				})
			})
			require.NoError(t, repo.CreateShadowWithAccountGroups(context.Background(), 10, shadow, nil))
			require.True(t, checked)
			require.Nil(t, shadow.RateMultiplier)
			require.Nil(t, shadow.LoadFactor)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestExcelShadowParentDowngradeGuardRunsInsideUpdate(t *testing.T) {
	var queries []string
	matcher := sqlmock.QueryMatcherFunc(func(_, actual string) error { queries = append(queries, actual); return nil })
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	repo := newAccountRepositoryWithSQL(client, db, nil)
	mock.ExpectBegin()
	mock.ExpectQuery("lock parent").WillReturnRows(sqlmock.NewRows([]string{"identity", "ollama_group", "ollama_proxy", "enabled", "rate_sync", "snapshot", "session", "auto", "ollama_snapshot", "opencode_group", "opencode_auto", "opencode_snapshot", "grok_observed_models", "upstream_model_metadata", "group_sync_enabled", "extra"}).AddRow(false, false, false, nil, nil, nil, nil, nil, nil, false, nil, nil, nil, nil, nil, []byte(`{}`)))
	// A live child committed after the admin preflight makes the guarded write affect zero rows.
	mock.ExpectExec("guarded update").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("guarded existence check").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectRollback()
	err = repo.Update(context.Background(), &service.Account{ID: 10, Name: "parent", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive})
	require.Equal(t, "SPARK_SHADOW_PARENT_IMMUTABLE_TYPE", infraerrors.Reason(err), "repository error: %v", err)
	require.Contains(t, queries[0], "FOR NO KEY UPDATE")
	require.Contains(t, queries[1], "UPDATE")
	require.Contains(t, queries[1], "parent_account_id")
	require.Contains(t, queries[1], "deleted_at")
	require.Contains(t, queries[1], "NOT")
	require.NoError(t, mock.ExpectationsWereMet())
}
