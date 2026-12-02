package repository

import (
)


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
