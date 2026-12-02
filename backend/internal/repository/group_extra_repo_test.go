package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"testing"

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

func TestHydrateGroupExtrasBatchNormalizesAndFallsBackToShadowColumn(t *testing.T) {
	db, mock := newGroupExtraSQLMock(t)
	mock.ExpectQuery(`SELECT id, extra, subscription_concurrency FROM groups WHERE id IN`).
		WithArgs(int64(1), int64(2)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "extra", "subscription_concurrency"}).
			AddRow(1, []byte(`{"image_token_billing_enabled":true,"subscription":{"reset_type":"calendar","concurrency":8,"future":true,"usable_group_ids":[7,8]}}`), 3).
			AddRow(2, []byte(`{"future_top":"keep"}`), 5))

	groups := []*service.Group{{ID: 1, SubscriptionConcurrency: 3}, {ID: 2, SubscriptionConcurrency: 5}}
	require.NoError(t, hydrateGroupExtras(context.Background(), db, groups...))
	require.Equal(t, domain.SubscriptionResetTypeCalendar, groups[0].SubscriptionResetType())
	require.Equal(t, 8, groups[0].SubscriptionConcurrencyValue())
	require.True(t, groups[0].IsImageTokenBillingEnabled())
	require.Equal(t, []int64{7, 8}, groups[0].Extra.Subscription.UsableGroupIDs)
	require.False(t, groups[1].IsImageTokenBillingEnabled())
	require.Equal(t, domain.SubscriptionResetTypeRequest, groups[1].SubscriptionResetType())
	require.Equal(t, 5, groups[1].SubscriptionConcurrencyValue())

	raw, err := json.Marshal(groups[1].Extra)
	require.NoError(t, err)
	require.JSONEq(t, `{"future_top":"keep","subscription":{"reset_type":"request","concurrency":5}}`, string(raw))
	require.NoError(t, mock.ExpectationsWereMet())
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

func TestMergeGroupUsableIDsPreservesManagedAndUnknownKeys(t *testing.T) {
	for _, tc := range []struct {
		ids  []int64
		want string
	}{
		{[]int64{9, 10, 9}, "[9,10]"}, {[]int64{}, "[]"},
	} {
		db, mock := newGroupExtraSQLMock(t)
		mock.ExpectExec(`UPDATE groups SET extra = jsonb_set\([\s\S]*extra->'subscription'[\s\S]*jsonb_build_object\('usable_group_ids', \$2::jsonb\)[\s\S]*WHERE id = \$1 AND deleted_at IS NULL`).
			WithArgs(int64(3), tc.want).WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, mergeGroupUsableIDs(context.Background(), db, 3, tc.ids))
		require.NoError(t, mock.ExpectationsWereMet())
	}
	db, mock := newGroupExtraSQLMock(t)
	require.NoError(t, mergeGroupUsableIDs(context.Background(), db, 3, nil))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMergeGroupManagedExtraWritesUsableGroupPatch(t *testing.T) {
	db, mock := newGroupExtraSQLMock(t)
	g := &service.Group{ID: 3, Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{5}}}}
	mock.ExpectExec(`UPDATE groups`).WithArgs(int64(3), "request", 0, false, nil, nil).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE groups SET extra`).WithArgs(int64(3), "[5]").WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, mergeGroupManagedExtra(context.Background(), db, g))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMergeGroupManagedExtraImageTokenBillingArguments(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		db, mock := newGroupExtraSQLMock(t)
		group := &service.Group{ID: 12, Extra: domain.GroupExtra{ImageTokenBillingEnabled: &enabled}}
		mock.ExpectExec(`UPDATE groups[\s\S]*CASE WHEN \$6::boolean IS NULL[\s\S]*jsonb_build_object\('image_token_billing_enabled', \$6::boolean\)`).
			WithArgs(int64(12), "request", 0, false, nil, enabled).
			WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, mergeGroupManagedExtra(context.Background(), db, group))
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestMergeGroupManagedExtraPassesActualCostMultiplierArguments(t *testing.T) {
	const mergeManagedExtraSQL = `
		UPDATE groups
		SET extra = jsonb_set(
			COALESCE(extra, '{}'::jsonb),
			'{subscription}',
			CASE
				WHEN $4::boolean THEN
					(CASE WHEN jsonb_typeof(extra->'subscription') = 'object' THEN extra->'subscription' ELSE '{}'::jsonb END)
					|| jsonb_build_object(
						'reset_type', $2::text,
						'concurrency', $3::integer,
						'actual_cost_multiplier', $5::double precision
					)
				ELSE
					(
						(CASE WHEN jsonb_typeof(extra->'subscription') = 'object' THEN extra->'subscription' ELSE '{}'::jsonb END)
						|| jsonb_build_object('reset_type', $2::text, 'concurrency', $3::integer)
					) - 'actual_cost_multiplier'
			END,
			true
		) || CASE WHEN $6::boolean IS NULL THEN '{}'::jsonb
			ELSE jsonb_build_object('image_token_billing_enabled', $6::boolean) END,
			subscription_concurrency = $3
		WHERE id = $1
	`

	multiplier := 1.75
	concurrency := 11
	withMultiplier := &service.Group{ID: 9, Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{
		ResetType:            domain.SubscriptionResetTypeCalendar,
		Concurrency:          &concurrency,
		ActualCostMultiplier: &multiplier,
	}}}

	withoutMultiplierConcurrency := 7
	withoutMultiplier := &service.Group{ID: 10, Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{
		ResetType:   domain.SubscriptionResetTypePurchase,
		Concurrency: &withoutMultiplierConcurrency,
	}}}

	var explicitClearExtra domain.GroupExtra
	require.NoError(t, json.Unmarshal([]byte(`{
		"future_top":"keep",
		"subscription":{
			"reset_type":"request",
			"concurrency":5,
			"actual_cost_multiplier":null,
			"future_subscription":true
		}
	}`), &explicitClearExtra))
	explicitClear := &service.Group{ID: 11, Extra: explicitClearExtra}

	cases := []struct {
		name                string
		group               *service.Group
		expectedResetType   string
		expectedConcurrency int
		writeMultiplier     bool
		expectedMultiplier  any
	}{
		{
			name:                "configured multiplier writes marker and value",
			group:               withMultiplier,
			expectedResetType:   "calendar",
			expectedConcurrency: 11,
			writeMultiplier:     true,
			expectedMultiplier:  1.75,
		},
		{
			name:                "missing multiplier writes deletion marker and nil",
			group:               withoutMultiplier,
			expectedResetType:   "purchase",
			expectedConcurrency: 7,
			writeMultiplier:     false,
			expectedMultiplier:  nil,
		},
		{
			name:                "explicit clear writes deletion marker and nil",
			group:               explicitClear,
			expectedResetType:   "request",
			expectedConcurrency: 5,
			writeMultiplier:     false,
			expectedMultiplier:  nil,
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			db, mock := newGroupExtraSQLMock(t)
			mock.ExpectExec(regexp.QuoteMeta(mergeManagedExtraSQL)).
				WithArgs(
					tt.group.ID,
					tt.expectedResetType,
					tt.expectedConcurrency,
					tt.writeMultiplier,
					tt.expectedMultiplier,
					nil,
				).
				WillReturnResult(sqlmock.NewResult(0, 1))

			require.NoError(t, mergeGroupManagedExtra(context.Background(), db, tt.group))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}

	raw, err := json.Marshal(explicitClear.Extra)
	require.NoError(t, err)
	require.JSONEq(t, `{
		"future_top":"keep",
		"subscription":{
			"reset_type":"request",
			"concurrency":5,
			"future_subscription":true
		}
	}`, string(raw))
}
