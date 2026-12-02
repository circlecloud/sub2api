package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestProxyPoolMemberRepositoryRecordProbeFailurePreservesConcurrentActive429Isolation(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectExec(regexp.QuoteMeta(`
		UPDATE proxy_pool_members
		SET latency_ms = NULL,
		    last_error = CASE
		        WHEN last_error = 'upstream status 429' AND disabled_until > $4 THEN last_error
		        ELSE $3
		    END,
		    last_checked_at = $4,
		    disabled_until = CASE
		        WHEN last_error = 'upstream status 429' AND disabled_until > $4 THEN disabled_until
		        ELSE $4::timestamptz + ($5::text || ' seconds')::interval
		    END
		WHERE id = $1 AND proxy_id = $2 AND deleted_at IS NULL
	`)).WithArgs(int64(101), int64(9), "probe timeout", now, 30).WillReturnResult(sqlmock.NewResult(0, 1))

	err = repo.RecordProxyPoolMemberProbeFailure(context.Background(), service.ProxyPoolMemberProbeFailureInput{PoolID: 9, MemberID: 101, Error: "probe timeout", CooldownSeconds: 30, Now: now})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryRecordProbeSuccessClearsExpired429WithoutResettingConsecutiveFailures(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectExec(regexp.QuoteMeta(`
		UPDATE proxy_pool_members
		SET latency_ms = $3,
		    last_error = CASE
		        WHEN last_error = 'upstream status 429' AND disabled_until > $4 THEN last_error
		        ELSE NULL
		    END,
		    last_checked_at = $4,
		    disabled_until = CASE
		        WHEN last_error = 'upstream status 429' AND disabled_until > $4 THEN disabled_until
		        ELSE NULL
		    END
		WHERE id = $1 AND proxy_id = $2 AND deleted_at IS NULL
	`)).WithArgs(int64(101), int64(9), 23, now).WillReturnResult(sqlmock.NewResult(0, 1))

	err = repo.RecordProxyPoolMemberProbeSuccess(context.Background(), service.ProxyPoolMemberProbeSuccessInput{PoolID: 9, MemberID: 101, LatencyMs: 23, Now: now})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryListPersistedReadyMembersFiltersAndSorts(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	checkedAtFast := now.Add(-time.Minute)
	checkedAtSlow := now.Add(-30 * time.Second)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery(`SELECT id, proxy_id, raw_url.+FROM proxy_pool_members.+latency_ms IS NOT NULL.+last_error IS NULL.+last_checked_at IS NOT NULL.+last_checked_at \+ \(\$4::text \|\| ' seconds'\)::interval > \$3.+id = ANY\(\$5::bigint\[\]\).+NOT \(id = ANY\(\$6::bigint\[\]\)\).+ORDER BY latency_ms ASC NULLS LAST, last_checked_at DESC, sort_order ASC, id ASC.+LIMIT \$7`).
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now, 300, sqlmock.AnyArg(), sqlmock.AnyArg(), 2).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}).
			AddRow(int64(101), int64(9), "socks5h://fast.example:1080", "socks5h://fast.example:1080", "socks5h", "fast", service.ProxyPoolMemberStatusActive, true, 1, 0, 2, 10, nil, checkedAtFast, nil, int64(3), int64(0), 0, now, now, nil).
			AddRow(int64(102), int64(9), "socks5h://slow.example:1080", "socks5h://slow.example:1080", "socks5h", "slow", service.ProxyPoolMemberStatusActive, true, 1, 0, 1, 20, nil, checkedAtSlow, nil, int64(2), int64(0), 0, now, now, nil))

	members, err := repo.ListPersistedReadyMembers(context.Background(), service.ProxyPoolPersistedReadyQuery{PoolID: 9, Now: now, Limit: 2, MemberIDs: []int64{101, 102}, ExcludeMemberIDs: []int64{100}, EntryTTLSeconds: 300})
	require.NoError(t, err)
	require.Len(t, members, 2)
	require.Equal(t, int64(101), members[0].ID)
	require.Equal(t, int64(102), members[1].ID)
	require.NotNil(t, members[0].LatencyMs)
	require.NotNil(t, members[0].LastCheckedAt)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryListCandidateProbeMembersSupportsExactAndExcludeIDs(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery(`SELECT id, proxy_id, raw_url.+FROM proxy_pool_members.+status = \$2.+enabled = true.+disabled_until IS NULL OR disabled_until <= \$3.+id = ANY\(\$4::bigint\[\]\).+NOT \(id = ANY\(\$5::bigint\[\]\)\).+ORDER BY last_checked_at ASC NULLS FIRST, sort_order ASC, id ASC.+LIMIT \$6`).
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now, sqlmock.AnyArg(), sqlmock.AnyArg(), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}).
			AddRow(int64(101), int64(9), "socks5h://probe.example:1080", "socks5h://probe.example:1080", "socks5h", "probe", service.ProxyPoolMemberStatusActive, true, 1, 0, 1, nil, nil, nil, nil, int64(0), int64(0), 0, now, now, nil))

	members, err := repo.ListCandidateProbeMembers(context.Background(), service.ProxyPoolCandidateProbeQuery{
		PoolID: 9, Now: now, Limit: 1, MemberIDs: []int64{101, 102}, ExcludeMemberIDs: []int64{102},
	})

	require.NoError(t, err)
	require.Len(t, members, 1)
	require.Equal(t, int64(101), members[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryRecordMemberFailureReturnsAuthoritativeCooldown(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC)
	disabledUntil := now.Add(120 * time.Second)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery(regexp.QuoteMeta(`
		UPDATE proxy_pool_members
		SET failure_count = failure_count + 1,
		    consecutive_failures = CASE WHEN $7 = 429 THEN consecutive_failures + 1 ELSE 0 END,
		    last_error = $3,
		    last_checked_at = $4,
		    disabled_until = CASE
		        WHEN $7 = 429 AND consecutive_failures + 1 >= $5 THEN GREATEST(
		            $4::timestamptz + INTERVAL '24 hours',
		            $4::timestamptz + ($6::text || ' seconds')::interval
		        )
		        ELSE $4::timestamptz + ($6::text || ' seconds')::interval
		    END
		WHERE id = $1 AND proxy_id = $2 AND deleted_at IS NULL
		RETURNING consecutive_failures, disabled_until
	`)).
		WithArgs(int64(11), int64(9), "upstream status 429", now, 3, 120, 429).
		WillReturnRows(sqlmock.NewRows([]string{"consecutive_failures", "disabled_until"}).AddRow(2, disabledUntil))

	result, err := repo.RecordProxyPoolMemberFailure(context.Background(), service.ProxyPoolMemberFailureInput{PoolID: 9, MemberID: 11, StatusCode: 429, Threshold: 3, RecoverySeconds: 120, Now: now})
	require.NoError(t, err)
	require.Equal(t, 2, result.ConsecutiveFailures)
	require.Equal(t, disabledUntil, result.DisabledUntil)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryRecordMemberFailureKeepsRetryAfterBeyond24HoursAtThreshold(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC)
	recoverySeconds := int((48 * time.Hour) / time.Second)
	disabledUntil := now.Add(48 * time.Hour)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery(regexp.QuoteMeta(`
		UPDATE proxy_pool_members
		SET failure_count = failure_count + 1,
		    consecutive_failures = CASE WHEN $7 = 429 THEN consecutive_failures + 1 ELSE 0 END,
		    last_error = $3,
		    last_checked_at = $4,
		    disabled_until = CASE
		        WHEN $7 = 429 AND consecutive_failures + 1 >= $5 THEN GREATEST(
		            $4::timestamptz + INTERVAL '24 hours',
		            $4::timestamptz + ($6::text || ' seconds')::interval
		        )
		        ELSE $4::timestamptz + ($6::text || ' seconds')::interval
		    END
		WHERE id = $1 AND proxy_id = $2 AND deleted_at IS NULL
		RETURNING consecutive_failures, disabled_until
	`)).
		WithArgs(int64(11), int64(9), "upstream status 429", now, 3, recoverySeconds, 429).
		WillReturnRows(sqlmock.NewRows([]string{"consecutive_failures", "disabled_until"}).AddRow(3, disabledUntil))

	result, err := repo.RecordProxyPoolMemberFailure(context.Background(), service.ProxyPoolMemberFailureInput{
		PoolID: 9, MemberID: 11, StatusCode: 429, Threshold: 3, RecoverySeconds: recoverySeconds, Now: now,
	})
	require.NoError(t, err)
	require.Equal(t, 3, result.ConsecutiveFailures)
	require.Equal(t, disabledUntil, result.DisabledUntil)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryRecordMemberSuccess(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectExec(regexp.QuoteMeta(`
		UPDATE proxy_pool_members
		SET success_count = success_count + 1,
		    consecutive_failures = 0,
		    last_error = NULL,
		    disabled_until = NULL,
		    last_checked_at = $3
		WHERE id = $1 AND proxy_id = $2 AND deleted_at IS NULL
	`)).
		WithArgs(int64(11), int64(9), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err = repo.RecordProxyPoolMemberSuccess(context.Background(), service.ProxyPoolMemberSuccessInput{PoolID: 9, MemberID: 11, Now: time.Now()})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReplaceProxyPoolMembersOnlySoftDeletesMissingMembers(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectExec(regexp.QuoteMeta(`
		UPDATE proxy_pool_members
		SET deleted_at = NOW(), updated_at = GREATEST(clock_timestamp(), updated_at + INTERVAL '1 millisecond')
		WHERE proxy_id = $1
		  AND deleted_at IS NULL
		  AND NOT (normalized_url = ANY($2))
	`)).
		WithArgs(int64(9), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`
			INSERT INTO proxy_pool_members (
				proxy_id, raw_url, normalized_url, scheme, name, status, enabled, weight, priority, sort_order,
				latency_ms, last_error, last_checked_at, disabled_until, success_count, failure_count, consecutive_failures
			)
			VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
			ON CONFLICT (proxy_id, normalized_url) DO UPDATE SET
				raw_url = EXCLUDED.raw_url,
				scheme = EXCLUDED.scheme,
				name = EXCLUDED.name,
				status = EXCLUDED.status,
				enabled = EXCLUDED.enabled,
				weight = EXCLUDED.weight,
				priority = EXCLUDED.priority,
				sort_order = EXCLUDED.sort_order,
				latency_ms = COALESCE(proxy_pool_members.latency_ms, EXCLUDED.latency_ms),
				last_error = proxy_pool_members.last_error,
				last_checked_at = proxy_pool_members.last_checked_at,
				disabled_until = proxy_pool_members.disabled_until,
				deleted_at = NULL,
				updated_at = CASE
					WHEN proxy_pool_members.raw_url IS DISTINCT FROM EXCLUDED.raw_url
					  OR proxy_pool_members.scheme IS DISTINCT FROM EXCLUDED.scheme
					  OR proxy_pool_members.deleted_at IS NOT NULL
					THEN GREATEST(clock_timestamp(), proxy_pool_members.updated_at + INTERVAL '1 millisecond')
					ELSE proxy_pool_members.updated_at
				END
			WHERE proxy_pool_members.raw_url IS DISTINCT FROM EXCLUDED.raw_url
			   OR proxy_pool_members.scheme IS DISTINCT FROM EXCLUDED.scheme
			   OR proxy_pool_members.name IS DISTINCT FROM EXCLUDED.name
			   OR proxy_pool_members.status IS DISTINCT FROM EXCLUDED.status
			   OR proxy_pool_members.enabled IS DISTINCT FROM EXCLUDED.enabled
			   OR proxy_pool_members.weight IS DISTINCT FROM EXCLUDED.weight
			   OR proxy_pool_members.priority IS DISTINCT FROM EXCLUDED.priority
			   OR proxy_pool_members.sort_order IS DISTINCT FROM EXCLUDED.sort_order
			   OR proxy_pool_members.deleted_at IS NOT NULL
		`)).
		WithArgs(int64(9), "socks5h://a.example:1080", "socks5h://a.example:1080", "socks5h", "", service.ProxyPoolMemberStatusActive, true, 1, 0, 0, nil, nil, nil, nil, int64(0), int64(0), 0).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err = replaceProxyPoolMembers(context.Background(), db, int64(9), []service.ProxyPoolMember{{RawURL: "socks5h://a.example:1080", NormalizedURL: "socks5h://a.example:1080", Scheme: "socks5h", Enabled: true}})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryCountMembersByProxyID(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery("SELECT\\s+COUNT\\(\\*\\).+last_error IS NULL.+enabled_count.+status != \\$3 OR enabled = false.+disabled_count.+FROM proxy_pool_members").
		WithArgs(int64(9), now, service.ProxyPoolMemberStatusActive).
		WillReturnRows(sqlmock.NewRows([]string{"total", "enabled_count", "disabled_count"}).AddRow(int64(10), int64(7), int64(3)))

	counts, err := repo.CountMembersByProxyID(context.Background(), 9, now)
	require.NoError(t, err)
	require.Equal(t, service.ProxyPoolMemberCounts{Total: 10, Enabled: 7, Available: 7, Disabled: 3, Inactive: 3}, counts)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryListMembersByProxyIDPageUsesLimitOffset(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\).+FROM proxy_pool_members.+normalized_url ILIKE").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now, "%jp%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
	mock.ExpectQuery("SELECT id, proxy_id, raw_url.+FROM proxy_pool_members.+ORDER BY disabled_until DESC NULLS LAST, id DESC.+LIMIT \\$5 OFFSET \\$6").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now, "%jp%", 50, 50).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}).
			AddRow(int64(11), int64(9), "socks5h://jp.example:1080", "socks5h://jp.example:1080", "socks5h", "jp", service.ProxyPoolMemberStatusActive, true, 1, 0, 0, nil, nil, nil, nil, int64(0), int64(0), 0, now, now, nil))

	members, total, err := repo.ListMembersByProxyIDPage(context.Background(), service.ProxyPoolMemberPageQuery{PoolID: 9, Now: now, Page: 2, PageSize: 50, Status: "available", Search: "jp", SortBy: "disabled_until", SortOrder: "desc"})
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, members, 1)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryEnabledFilterExcludesAwaitingProbe429(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\).+status = \\$2.+enabled = true.+disabled_until IS NULL OR disabled_until <= \\$3.+last_error IS NULL").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery("FROM proxy_pool_members.+status = \\$2.+enabled = true.+disabled_until IS NULL OR disabled_until <= \\$3.+last_error IS NULL.+ORDER BY id ASC.+LIMIT \\$4 OFFSET \\$5").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now, 20, int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}))

	members, total, err := repo.ListMembersByProxyIDPage(context.Background(), service.ProxyPoolMemberPageQuery{PoolID: 9, Now: now, Page: 1, PageSize: 20, Status: service.ProxyPoolObservabilityStatusEnabled})
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, members)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryListMembersByProxyIDPageAllUsesOnlyReferencedArgs(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\).+FROM proxy_pool_members WHERE proxy_id = \\$1 AND deleted_at IS NULL").
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery("FROM proxy_pool_members WHERE proxy_id = \\$1 AND deleted_at IS NULL.+ORDER BY id ASC.+LIMIT \\$2 OFFSET \\$3").
		WithArgs(int64(9), 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}))

	_, _, err = repo.ListMembersByProxyIDPage(context.Background(), service.ProxyPoolMemberPageQuery{PoolID: 9, Now: now, Page: 1, PageSize: 20, Status: "all"})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryListMembersByProxyIDPageRuntimeIDsUseContiguousArgs(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\).+FROM proxy_pool_members.+id = ANY\\(\\$2::bigint\\[\\]\\)").
		WithArgs(int64(9), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
	mock.ExpectQuery("SELECT id, proxy_id, raw_url.+FROM proxy_pool_members.+id = ANY\\(\\$2::bigint\\[\\]\\).+ORDER BY id ASC.+LIMIT \\$3 OFFSET \\$4").
		WithArgs(int64(9), sqlmock.AnyArg(), 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}))

	_, _, err = repo.ListMembersByProxyIDPage(context.Background(), service.ProxyPoolMemberPageQuery{PoolID: 9, Now: now, Page: 1, PageSize: 20, Status: "limited", MemberIDs: []int64{101}})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryListMembersByProxyIDPageFiltersIncludeAndExcludeMemberIDs(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\).+FROM proxy_pool_members.+status = \\$2.+enabled = true.+id = ANY\\(\\$4::bigint\\[\\]\\).+NOT \\(id = ANY\\(\\$5::bigint\\[\\]\\)\\)").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(2)))
	mock.ExpectQuery("SELECT id, proxy_id, raw_url.+FROM proxy_pool_members.+status = \\$2.+enabled = true.+id = ANY\\(\\$4::bigint\\[\\]\\).+NOT \\(id = ANY\\(\\$5::bigint\\[\\]\\)\\).+ORDER BY id ASC.+LIMIT \\$6 OFFSET \\$7").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now, sqlmock.AnyArg(), sqlmock.AnyArg(), 1, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}).
			AddRow(int64(103), int64(9), "socks5h://b.example:1080", "socks5h://b.example:1080", "socks5h", "b", service.ProxyPoolMemberStatusActive, true, 1, 0, 0, nil, nil, nil, nil, int64(0), int64(0), 0, now, now, nil))

	members, total, err := repo.ListMembersByProxyIDPage(context.Background(), service.ProxyPoolMemberPageQuery{PoolID: 9, Now: now, Page: 2, PageSize: 1, Status: "in_use", MemberIDs: []int64{101, 103, 104}, ExcludeMemberIDs: []int64{104}})
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, members, 1)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryListMembersByProxyIDPageSupportsLastCheckedAtSort(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\).+FROM proxy_pool_members").
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery("ORDER BY last_checked_at DESC NULLS LAST, id DESC.+LIMIT \\$2 OFFSET \\$3").
		WithArgs(int64(9), 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}))

	_, _, err = repo.ListMembersByProxyIDPage(context.Background(), service.ProxyPoolMemberPageQuery{PoolID: 9, Now: now, Page: 1, PageSize: 20, Status: "all", SortBy: "last_checked_at", SortOrder: "desc"})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryListMembersByProxyIDPageSupportsLatencyMSSort(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\).+FROM proxy_pool_members").
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery("ORDER BY latency_ms ASC NULLS LAST, id ASC.+LIMIT \\$2 OFFSET \\$3").
		WithArgs(int64(9), 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}))

	_, _, err = repo.ListMembersByProxyIDPage(context.Background(), service.ProxyPoolMemberPageQuery{PoolID: 9, Now: now, Page: 1, PageSize: 20, Status: "all", SortBy: "latency_ms", SortOrder: "asc"})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryListMembersByProxyIDPageSupportsRuntimeSorts(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\).+FROM proxy_pool_members").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery("FROM proxy_pool_members LEFT JOIN unnest\\(\\$4::bigint\\[\\], \\$5::bigint\\[\\]\\) AS runtime_sort\\(member_id, sort_value\\) ON runtime_sort.member_id = id .+ORDER BY runtime_sort.sort_value DESC NULLS LAST, id DESC\\s+LIMIT \\$6 OFFSET \\$7").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now, sqlmock.AnyArg(), sqlmock.AnyArg(), 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}))

	_, _, err = repo.ListMembersByProxyIDPage(context.Background(), service.ProxyPoolMemberPageQuery{PoolID: 9, Now: now, Page: 1, PageSize: 20, Status: "available", SortBy: "total_selections", SortOrder: "desc", RuntimeSortMemberIDs: []int64{101, 102}, RuntimeSortValues: []int64{1, 2}})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryListMembersByProxyIDPageRuntimeSortsNullsLast(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\).+FROM proxy_pool_members").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery("FROM proxy_pool_members LEFT JOIN unnest\\(\\$4::bigint\\[\\], \\$5::bigint\\[\\]\\) AS runtime_sort\\(member_id, sort_value\\) ON runtime_sort.member_id = id .+ORDER BY runtime_sort.sort_value ASC NULLS LAST, id ASC\\s+LIMIT \\$6 OFFSET \\$7").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now, sqlmock.AnyArg(), sqlmock.AnyArg(), 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}))

	_, _, err = repo.ListMembersByProxyIDPage(context.Background(), service.ProxyPoolMemberPageQuery{PoolID: 9, Now: now, Page: 1, PageSize: 20, Status: "available", SortBy: "last_selected_at", SortOrder: "asc", RuntimeSortMemberIDs: []int64{101, 102}, RuntimeSortValues: []int64{1, 2}})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryListMembersByProxyIDPageDisabledIncludesExplicitDisabledOnly(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\).+FROM proxy_pool_members.+status != \\$2 OR enabled = false").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery("FROM proxy_pool_members WHERE proxy_id = \\$1 AND deleted_at IS NULL AND \\(status != \\$2 OR enabled = false\\).+ORDER BY id ASC.+LIMIT \\$3 OFFSET \\$4").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}))

	_, _, err = repo.ListMembersByProxyIDPage(context.Background(), service.ProxyPoolMemberPageQuery{PoolID: 9, Now: now, Page: 1, PageSize: 20, Status: "disabled"})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberRepositoryListMembersByProxyIDPageUnreachableIncludesProbeFailuresAndNonRateLimitCooldown(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\).+FROM proxy_pool_members.+status = \\$2.+enabled = true.+last_error IS NOT NULL.+last_error != 'upstream status 429'.+disabled_until <= \\$3.+disabled_until > \\$3").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery("FROM proxy_pool_members WHERE proxy_id = \\$1 AND deleted_at IS NULL AND status = \\$2 AND enabled = true AND \\(\\(last_error IS NOT NULL AND \\(last_error != 'upstream status 429' OR disabled_until IS NULL OR disabled_until <= \\$3\\)\\) OR \\(disabled_until > \\$3 AND \\(last_error IS NULL OR last_error != 'upstream status 429'\\)\\)\\).+ORDER BY id ASC.+LIMIT \\$4 OFFSET \\$5").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now, 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}))

	_, _, err = repo.ListMembersByProxyIDPage(context.Background(), service.ProxyPoolMemberPageQuery{PoolID: 9, Now: now, Page: 1, PageSize: 20, Status: "unreachable"})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestProxyPoolMemberPageOffsetClampsOverflow(t *testing.T) {
	t.Parallel()

	const maxInt64 = int64(^uint64(0) >> 1)
	maxInt := int(^uint(0) >> 1)
	offset := proxyPoolMemberPageOffset(maxInt, service.MaxProxyPoolObservabilityPageSize)
	require.GreaterOrEqual(t, offset, int64(0))
	if ^uint(0)>>63 == 1 {
		require.Equal(t, maxInt64, offset)
	}
}

func TestProxyPoolMemberRepositoryListMembersByProxyIDPageFallsBackInvalidSort(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	repo := &proxyPoolMemberRepository{db: db}
	mock.ExpectQuery("SELECT COUNT\\(\\*\\).+FROM proxy_pool_members").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery("ORDER BY id ASC.+LIMIT \\$4 OFFSET \\$5").
		WithArgs(int64(9), service.ProxyPoolMemberStatusActive, now, 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "raw_url", "normalized_url", "scheme", "name", "status", "enabled", "weight", "priority", "sort_order", "latency_ms", "last_error", "last_checked_at", "disabled_until", "success_count", "failure_count", "consecutive_failures", "created_at", "updated_at", "deleted_at"}))

	_, _, err = repo.ListMembersByProxyIDPage(context.Background(), service.ProxyPoolMemberPageQuery{PoolID: 9, Now: now, Page: 1, PageSize: 20, Status: "available", SortBy: "evil;drop", SortOrder: "asc"})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
