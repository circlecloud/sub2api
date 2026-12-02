package repository

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
)

type captureEntQueryMatcher struct {
	actual *string
}

func (m captureEntQueryMatcher) Match(_, actual string) error {
	if m.actual == nil {
		return fmt.Errorf("query capture target is nil")
	}
	*m.actual = actual
	return nil
}

func TestListSchedulableAccountLoadsUsesSingleProjectionQuery(t *testing.T) {
	var capturedSQL string
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(captureEntQueryMatcher{actual: &capturedSQL}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	driver := entsql.OpenDB(dialect.Postgres, db)
	client := dbent.NewClient(dbent.Driver(driver))
	t.Cleanup(func() { _ = client.Close() })
	repo := newAccountRepositoryWithSQL(client, db, nil)

	mock.ExpectQuery("schedulable account load projection").
		WillReturnRows(sqlmock.NewRows([]string{"id", "concurrency", "load_factor"}).
			AddRow(int64(11), 3, nil).
			AddRow(int64(12), 2, 7))

	loads, err := repo.ListSchedulableAccountLoads(context.Background())
	require.NoError(t, err)
	require.Len(t, loads, 2)
	require.Equal(t, int64(11), loads[0].ID)
	require.Equal(t, 3, loads[0].MaxConcurrency)
	require.Equal(t, int64(12), loads[1].ID)
	require.Equal(t, 7, loads[1].MaxConcurrency)
	require.NoError(t, mock.ExpectationsWereMet(), "projection path must execute exactly one query")

	normalized := normalizeSQLWhitespace(capturedSQL)
	selectClause, _, found := strings.Cut(normalized, " FROM ")
	require.True(t, found, "unexpected projection SQL: %s", normalized)
	require.Equal(t, 2, strings.Count(selectClause, ","), "projection must select exactly three columns: %s", selectClause)
	require.Contains(t, selectClause, `"id"`)
	require.Contains(t, selectClause, `"concurrency"`)
	require.Contains(t, selectClause, `"load_factor"`)
	require.NotContains(t, selectClause, "credentials")
	require.NotContains(t, selectClause, "extra")
	require.NotContains(t, selectClause, "proxy_id")
	require.NotContains(t, normalized, "account_groups")
	require.NotContains(t, normalized, "proxies")
	for _, predicateColumn := range []string{
		"status",
		"schedulable",
		"temp_unschedulable_until",
		"expires_at",
		"auto_pause_on_expired",
		"overload_until",
		"rate_limit_reset_at",
		"deleted_at",
	} {
		require.Contains(t, normalized, predicateColumn)
	}
	_, orderClause, hasOrder := strings.Cut(normalized, " ORDER BY ")
	require.True(t, hasOrder, "projection query must preserve schedulable account order: %s", normalized)
	require.Contains(t, orderClause, `"priority" ASC`)
}

func TestGetWaitPlanAccountPreservesCodexRouteIdentity(t *testing.T) {
	parentID := int64(90)
	for _, tc := range []struct {
		name      string
		parent    *int64
		dimension string
		protocol  string
		supported bool
	}{
		{name: "main OAuth", dimension: service.QuotaDimensionGlobal, protocol: service.UpstreamProtocolDefault, supported: true},
		{name: "shadow", parent: &parentID, dimension: service.QuotaDimensionGlobal, protocol: service.UpstreamProtocolDefault},
		{name: "Spark dimension", dimension: service.QuotaDimensionSpark, protocol: service.UpstreamProtocolDefault},
		{name: "Excel protocol", dimension: service.QuotaDimensionGlobal, protocol: service.UpstreamProtocolExcel},
		{name: "Spark shadow", parent: &parentID, dimension: service.QuotaDimensionSpark, protocol: service.UpstreamProtocolDefault},
		{name: "Excel shadow", parent: &parentID, dimension: service.QuotaDimensionGlobal, protocol: service.UpstreamProtocolExcel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var capturedSQL string
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(captureEntQueryMatcher{actual: &capturedSQL}))
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
			t.Cleanup(func() { _ = client.Close() })
			repo := newAccountRepositoryWithSQL(client, db, nil)
			mock.ExpectQuery("wait plan route identity projection").
				WithArgs(int64(91)).
				WillReturnRows(sqlmock.NewRows([]string{
					"id", "platform", "type", "parent_account_id", "quota_dimension", "upstream_protocol", "credentials", "extra", "status", "schedulable",
				}).AddRow(int64(91), service.PlatformOpenAI, service.AccountTypeOAuth, tc.parent, tc.dimension, tc.protocol,
					[]byte(`{"access_token":"token","chatgpt_account_id":"workspace"}`), []byte(`{"openai_allow_credits":false}`), service.StatusActive, true))

			account, err := repo.GetWaitPlanAccount(context.Background(), 91)
			require.NoError(t, err)
			require.Equal(t, tc.parent, account.ParentAccountID)
			require.Equal(t, tc.dimension, account.QuotaDimension)
			require.Equal(t, tc.protocol, account.UpstreamProtocol)
			require.Equal(t, "workspace", account.GetChatGPTAccountID())
			require.Equal(t, tc.supported, service.SupportsOpenAICodexCredits(account))
			require.NoError(t, mock.ExpectationsWereMet())

			selectClause, _, found := strings.Cut(normalizeSQLWhitespace(capturedSQL), " FROM ")
			require.True(t, found, "unexpected wait-plan SQL: %s", capturedSQL)
			for _, column := range []string{"parent_account_id", "quota_dimension", "upstream_protocol"} {
				require.Contains(t, selectClause, `"`+column+`"`, "route identity must be loaded by the production query")
			}
		})
	}
}

func TestGetWaitPlanAccountUsesAuthoritativeLightweightProjection(t *testing.T) {
	var capturedSQL string
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(captureEntQueryMatcher{actual: &capturedSQL}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	driver := entsql.OpenDB(dialect.Postgres, db)
	client := dbent.NewClient(dbent.Driver(driver))
	t.Cleanup(func() { _ = client.Close() })
	repo := newAccountRepositoryWithSQL(client, db, nil)

	expiresAt := time.Now().Add(time.Hour)
	rateLimitResetAt := time.Now().Add(2 * time.Hour)
	tempUnschedulableUntil := time.Now().Add(3 * time.Hour)
	mock.ExpectQuery("wait plan account projection").
		WithArgs(int64(91)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id",
			"platform",
			"type",
			"credentials",
			"extra",
			"status",
			"expires_at",
			"auto_pause_on_expired",
			"schedulable",
			"rate_limit_reset_at",
			"overload_until",
			"temp_unschedulable_until",
		}).AddRow(
			int64(91),
			service.PlatformOpenAI,
			service.AccountTypeAPIKey,
			[]byte(`{"api_key":"secret"}`),
			[]byte(`{"quota_limit":12,"quota_used":12}`),
			service.StatusActive,
			expiresAt,
			true,
			true,
			rateLimitResetAt,
			nil,
			tempUnschedulableUntil,
		))

	account, err := repo.GetWaitPlanAccount(context.Background(), 91)
	require.NoError(t, err)
	require.Equal(t, int64(91), account.ID)
	require.Equal(t, service.PlatformOpenAI, account.Platform)
	require.Equal(t, service.AccountTypeAPIKey, account.Type)
	require.Equal(t, service.StatusActive, account.Status)
	require.True(t, account.Schedulable)
	require.Equal(t, expiresAt, *account.ExpiresAt)
	require.Equal(t, rateLimitResetAt, *account.RateLimitResetAt)
	require.Equal(t, tempUnschedulableUntil, *account.TempUnschedulableUntil)
	require.Equal(t, "secret", account.Credentials["api_key"])
	require.True(t, account.IsQuotaExceeded(), "selected extra fields must preserve quota-based invalidation")
	require.NoError(t, mock.ExpectationsWereMet())

	normalized := normalizeSQLWhitespace(capturedSQL)
	selectClause, _, found := strings.Cut(normalized, " FROM ")
	require.True(t, found, "unexpected wait-plan SQL: %s", normalized)
	for _, selectedColumn := range []string{
		"id",
		"platform",
		"type",
		"credentials",
		"extra",
		"status",
		"expires_at",
		"auto_pause_on_expired",
		"schedulable",
		"rate_limit_reset_at",
		"overload_until",
		"temp_unschedulable_until",
	} {
		require.Contains(t, selectClause, `"`+selectedColumn+`"`)
	}
	for _, omittedColumn := range []string{"name", "notes", "proxy_id", "concurrency", "priority", "load_factor"} {
		require.NotContains(t, selectClause, `"`+omittedColumn+`"`)
	}
	require.Contains(t, normalized, "deleted_at")
	require.NotContains(t, normalized, "account_groups")
	require.NotContains(t, normalized, "proxies")
}
