package repository

import (

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func newGroupExtraSQLMock(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db, mock
}

func TestHydrateGroupExtrasUpdatesEveryDuplicateGroupInstance(t *testing.T) {
	db, mock := newGroupExtraSQLMock(t)
	mock.ExpectQuery(`SELECT id, extra, subscription_concurrency FROM groups WHERE id IN`).
		WithArgs(int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "extra", "subscription_concurrency"}).
			AddRow(1, []byte(`{"subscription":{"reset_type":"calendar","concurrency":8}}`), 3))

	first := &service.Group{ID: 1, SubscriptionConcurrency: 3}
	second := &service.Group{ID: 1, SubscriptionConcurrency: 3}
	require.NoError(t, hydrateGroupExtras(context.Background(), db, first, second))
	for _, item := range []*service.Group{first, second} {
		require.Equal(t, domain.SubscriptionResetTypeCalendar, item.SubscriptionResetType())
		require.Equal(t, 8, item.SubscriptionConcurrencyValue())
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHydrateGroupExtrasMissingColumnUsesLegacyDefaults(t *testing.T) {
	db, mock := newGroupExtraSQLMock(t)
	mock.ExpectQuery(`SELECT id, extra, subscription_concurrency FROM groups WHERE id IN`).
		WithArgs(int64(7)).
		WillReturnError(errors.New("SQL logic error: no such column: extra"))

	group := &service.Group{ID: 7, SubscriptionConcurrency: 4}
	require.NoError(t, hydrateGroupExtras(context.Background(), db, group))
	require.Equal(t, domain.SubscriptionResetTypeRequest, group.SubscriptionResetType())
	require.Equal(t, 4, group.SubscriptionConcurrencyValue())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGroupExtraWritesFailClearlyBeforeMigration(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(context.Context, sqlExecutor, *service.Group) error
	}{
		{"create document", writeGroupExtraDocument},
		{"merge managed", mergeGroupManagedExtra},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newGroupExtraSQLMock(t)
			concurrency := 4
			group := &service.Group{ID: 9, Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{
				ResetType: domain.SubscriptionResetTypeRequest, Concurrency: &concurrency,
			}}}
			mock.ExpectExec(`UPDATE groups`).WillReturnError(errors.New("column extra does not exist"))

			err := tc.call(context.Background(), db, group)
			require.Error(t, err)
			require.ErrorContains(t, err, "apply database migrations before starting this version")
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
