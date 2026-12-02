package repository

import (
	"context"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestExcelModelProjectionPreservesParentIdentity(t *testing.T) {
	var captured string
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(captureEntQueryMatcher{actual: &captured}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	repo := newAccountRepositoryWithSQL(client, db, nil)
	mock.ExpectQuery("model projection").WillReturnRows(sqlmock.NewRows([]string{"id", "platform", "type", "parent_account_id", "quota_dimension", "upstream_protocol", "credentials"}).AddRow(int64(2), service.PlatformOpenAI, service.AccountTypeOAuth, int64(1), service.QuotaDimensionGlobal, service.UpstreamProtocolExcel, `{}`))
	accounts, err := repo.GetModelProjectionByIDs(context.Background(), []int64{2})
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.True(t, accounts[0].IsBasispointsExcelShadow())
	require.Equal(t, int64(1), *accounts[0].ParentAccountID)
	clause, _, _ := strings.Cut(captured, " FROM ")
	for _, column := range []string{"parent_account_id", "quota_dimension", "upstream_protocol"} {
		require.Contains(t, clause, column)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}
