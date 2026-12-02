package repository

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

type proxyPoolMemberRepository struct {
	db *sql.DB
}

func NewProxyPoolMemberRepository(_ *dbent.Client, sqlDB *sql.DB) service.ProxyPoolMemberRepository {
	return &proxyPoolMemberRepository{db: sqlDB}
}

func (r *proxyPoolMemberRepository) ReplaceMembers(ctx context.Context, poolID int64, members []service.ProxyPoolMember) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := replaceProxyPoolMembers(ctx, tx, poolID, members); err != nil {
		return err
	}
	return tx.Commit()
}

func replaceProxyPoolMembers(ctx context.Context, exec sqlExecutor, poolID int64, members []service.ProxyPoolMember) error {
	normalizedURLs := make([]string, 0, len(members))
	for i := range members {
		if members[i].NormalizedURL != "" {
			normalizedURLs = append(normalizedURLs, members[i].NormalizedURL)
		}
	}
	if len(normalizedURLs) == 0 {
		if _, err := exec.ExecContext(ctx, `
			UPDATE proxy_pool_members
			SET deleted_at = NOW(), updated_at = GREATEST(clock_timestamp(), updated_at + INTERVAL '1 millisecond')
			WHERE proxy_id = $1 AND deleted_at IS NULL
		`, poolID); err != nil {
			return err
		}
	} else if _, err := exec.ExecContext(ctx, `
		UPDATE proxy_pool_members
		SET deleted_at = NOW(), updated_at = GREATEST(clock_timestamp(), updated_at + INTERVAL '1 millisecond')
		WHERE proxy_id = $1
		  AND deleted_at IS NULL
		  AND NOT (normalized_url = ANY($2))
	`, poolID, pq.Array(normalizedURLs)); err != nil {
		return err
	}

	for i := range members {
		member := members[i]
		member.ProxyID = poolID
		if member.Status == "" {
			member.Status = service.ProxyPoolMemberStatusActive
		}
		if member.Weight <= 0 {
			member.Weight = 1
		}
		if _, err := exec.ExecContext(ctx, `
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
		`,
			member.ProxyID,
			member.RawURL,
			member.NormalizedURL,
			member.Scheme,
			member.Name,
			member.Status,
			member.Enabled,
			member.Weight,
			member.Priority,
			member.SortOrder,
			intPtrValue(member.LatencyMs),
			stringPtrValue(member.LastError),
			timePtrValue(member.LastCheckedAt),
			timePtrValue(member.DisabledUntil),
			member.SuccessCount,
			member.FailureCount,
			member.ConsecutiveFailures,
		); err != nil {
			return err
		}
	}

	return nil
}

func (r *proxyPoolMemberRepository) SoftDeleteProxyPoolMember(ctx context.Context, poolID, memberID int64) error {
	result, err := r.db.ExecContext(ctx, `
		UPDATE proxy_pool_members
		SET deleted_at = NOW(), updated_at = GREATEST(clock_timestamp(), updated_at + INTERVAL '1 millisecond')
		WHERE id = $1 AND proxy_id = $2 AND deleted_at IS NULL
	`, memberID, poolID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrProxyPoolMemberNotFound
	}
	return nil
}

// Health observations use last_checked_at; updated_at is the member identity
// version. Availability and display edits preserve it for live State credentials.
func (r *proxyPoolMemberRepository) RecordProxyPoolMemberFailure(ctx context.Context, input service.ProxyPoolMemberFailureInput) (service.ProxyPoolMemberFailureResult, error) {
	recoverySeconds := input.RecoverySeconds
	if recoverySeconds <= 0 {
		recoverySeconds = service.DefaultProxyPoolRecoverySeconds
	}
	threshold := input.Threshold
	if threshold <= 0 {
		threshold = service.DefaultProxyPoolFailThreshold
	}
	now := input.Now
	if now.IsZero() {
		now = time.Now()
	}
	var result service.ProxyPoolMemberFailureResult
	err := r.db.QueryRowContext(ctx, `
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
	`, input.MemberID, input.PoolID, "upstream status "+strconv.Itoa(input.StatusCode), now, threshold, recoverySeconds, input.StatusCode).Scan(&result.ConsecutiveFailures, &result.DisabledUntil)
	return result, err
}

func (r *proxyPoolMemberRepository) RecordProxyPoolMemberSuccess(ctx context.Context, input service.ProxyPoolMemberSuccessInput) error {
	now := input.Now
	if now.IsZero() {
		now = time.Now()
	}
	_, err := r.db.ExecContext(ctx, `
		UPDATE proxy_pool_members
		SET success_count = success_count + 1,
		    consecutive_failures = 0,
		    last_error = NULL,
		    disabled_until = NULL,
		    last_checked_at = $3
		WHERE id = $1 AND proxy_id = $2 AND deleted_at IS NULL
	`, input.MemberID, input.PoolID, now)
	return err
}

func (r *proxyPoolMemberRepository) ListPersistedReadyMembers(ctx context.Context, input service.ProxyPoolPersistedReadyQuery) ([]service.ProxyPoolMember, error) {
	now := input.Now
	if now.IsZero() {
		now = time.Now()
	}
	limit := input.Limit
	if limit <= 0 {
		limit = service.DefaultProxyPoolCandidateScanBatchSize
	}
	entryTTLSeconds := input.EntryTTLSeconds
	if entryTTLSeconds <= 0 {
		entryTTLSeconds = service.DefaultProxyPoolCandidateEntryTTLSeconds
	}
	memberIDs := input.MemberIDs
	if memberIDs == nil {
		memberIDs = []int64{}
	}
	excludeMemberIDs := input.ExcludeMemberIDs
	if excludeMemberIDs == nil {
		excludeMemberIDs = []int64{}
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, proxy_id, raw_url, normalized_url, scheme, name, status, enabled, weight, priority, sort_order,
		       latency_ms, last_error, last_checked_at, disabled_until, success_count, failure_count, consecutive_failures,
		       created_at, updated_at, deleted_at
		FROM proxy_pool_members
		WHERE proxy_id = $1
		  AND deleted_at IS NULL
		  AND status = $2
		  AND enabled = true
		  AND (disabled_until IS NULL OR disabled_until <= $3)
		  AND latency_ms IS NOT NULL
		  AND last_error IS NULL
		  AND last_checked_at IS NOT NULL
		  AND last_checked_at + ($4::text || ' seconds')::interval > $3
		  AND (cardinality($5::bigint[]) = 0 OR id = ANY($5::bigint[]))
		  AND (cardinality($6::bigint[]) = 0 OR NOT (id = ANY($6::bigint[])))
		ORDER BY latency_ms ASC NULLS LAST, last_checked_at DESC, sort_order ASC, id ASC
		LIMIT $7
	`, input.PoolID, service.ProxyPoolMemberStatusActive, now, entryTTLSeconds, pq.Array(memberIDs), pq.Array(excludeMemberIDs), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanProxyPoolMembers(rows)
}

func (r *proxyPoolMemberRepository) ListCandidateProbeMembers(ctx context.Context, input service.ProxyPoolCandidateProbeQuery) ([]service.ProxyPoolMember, error) {
	now := input.Now
	if now.IsZero() {
		now = time.Now()
	}
	limit := input.Limit
	if limit <= 0 {
		limit = service.DefaultProxyPoolCandidateScanBatchSize
	}
	memberIDs := input.MemberIDs
	if memberIDs == nil {
		memberIDs = []int64{}
	}
	excludeMemberIDs := input.ExcludeMemberIDs
	if excludeMemberIDs == nil {
		excludeMemberIDs = []int64{}
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, proxy_id, raw_url, normalized_url, scheme, name, status, enabled, weight, priority, sort_order,
		       latency_ms, last_error, last_checked_at, disabled_until, success_count, failure_count, consecutive_failures,
		       created_at, updated_at, deleted_at
		FROM proxy_pool_members
		WHERE proxy_id = $1
		  AND deleted_at IS NULL
		  AND status = $2
		  AND enabled = true
		  AND (disabled_until IS NULL OR disabled_until <= $3)
		  AND (cardinality($4::bigint[]) = 0 OR id = ANY($4::bigint[]))
		  AND (cardinality($5::bigint[]) = 0 OR NOT (id = ANY($5::bigint[])))
		ORDER BY last_checked_at ASC NULLS FIRST, sort_order ASC, id ASC
		LIMIT $6
	`, input.PoolID, service.ProxyPoolMemberStatusActive, now, pq.Array(memberIDs), pq.Array(excludeMemberIDs), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanProxyPoolMembers(rows)
}

func (r *proxyPoolMemberRepository) RecordProxyPoolMemberProbeSuccess(ctx context.Context, input service.ProxyPoolMemberProbeSuccessInput) error {
	now := input.Now
	if now.IsZero() {
		now = time.Now()
	}
	_, err := r.db.ExecContext(ctx, `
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
	`, input.MemberID, input.PoolID, input.LatencyMs, now)
	return err
}

func (r *proxyPoolMemberRepository) RecordProxyPoolMemberProbeFailure(ctx context.Context, input service.ProxyPoolMemberProbeFailureInput) error {
	cooldownSeconds := input.CooldownSeconds
	if cooldownSeconds <= 0 {
		cooldownSeconds = service.DefaultProxyPoolCandidateFailureCooldownSeconds
	}
	now := input.Now
	if now.IsZero() {
		now = time.Now()
	}
	_, err := r.db.ExecContext(ctx, `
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
	`, input.MemberID, input.PoolID, truncateProxyPoolError(input.Error), now, cooldownSeconds)
	return err
}

func (r *proxyPoolMemberRepository) ListAvailableMembers(ctx context.Context, poolID int64, now time.Time) ([]service.ProxyPoolMember, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, proxy_id, raw_url, normalized_url, scheme, name, status, enabled, weight, priority, sort_order,
		       latency_ms, last_error, last_checked_at, disabled_until, success_count, failure_count, consecutive_failures,
		       created_at, updated_at, deleted_at
		FROM proxy_pool_members
		WHERE proxy_id = $1
		  AND deleted_at IS NULL
		  AND status = $2
		  AND enabled = true
		  AND (disabled_until IS NULL OR disabled_until <= $3)
		  AND last_error IS NULL
		ORDER BY sort_order ASC, id ASC
	`, poolID, service.ProxyPoolMemberStatusActive, now)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanProxyPoolMembers(rows)
}

func (r *proxyPoolMemberRepository) ListMembersByProxyID(ctx context.Context, poolID int64) ([]service.ProxyPoolMember, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, proxy_id, raw_url, normalized_url, scheme, name, status, enabled, weight, priority, sort_order,
		       latency_ms, last_error, last_checked_at, disabled_until, success_count, failure_count, consecutive_failures,
		       created_at, updated_at, deleted_at
		FROM proxy_pool_members
		WHERE proxy_id = $1 AND deleted_at IS NULL
		ORDER BY sort_order ASC, id ASC
	`, poolID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanProxyPoolMembers(rows)
}

func (r *proxyPoolMemberRepository) CountMembersByProxyID(ctx context.Context, poolID int64, now time.Time) (service.ProxyPoolMemberCounts, error) {
	if now.IsZero() {
		now = time.Now()
	}
	var counts service.ProxyPoolMemberCounts
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*) AS total,
		       COUNT(*) FILTER (WHERE status = $3 AND enabled = true AND (disabled_until IS NULL OR disabled_until <= $2) AND last_error IS NULL) AS enabled_count,
		       COUNT(*) FILTER (WHERE status != $3 OR enabled = false) AS disabled_count
		FROM proxy_pool_members
		WHERE proxy_id = $1 AND deleted_at IS NULL
	`, poolID, now, service.ProxyPoolMemberStatusActive).Scan(&counts.Total, &counts.Enabled, &counts.Disabled)
	counts.Available = counts.Enabled
	counts.Inactive = counts.Disabled

	return counts, err
}

func (r *proxyPoolMemberRepository) ListMembersByProxyIDPage(ctx context.Context, input service.ProxyPoolMemberPageQuery) ([]service.ProxyPoolMember, int64, error) {
	now := input.Now
	if now.IsZero() {
		now = time.Now()
	}
	page := input.Page
	if page <= 0 {
		page = 1
	}
	pageSize := input.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	offset := proxyPoolMemberPageOffset(page, pageSize)
	whereSQL, args := proxyPoolMemberPageWhereSQL(input.PoolID, now, input.Status, input.Search, input.MemberIDs, input.ExcludeMemberIDs, input.RuntimeStatusMemberIDs)
	var total int64
	countSQL := "SELECT COUNT(*) FROM proxy_pool_members " + whereSQL
	if err := r.db.QueryRowContext(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	runtimeSortSQL, runtimeSortArgs := proxyPoolMemberRuntimeSortSQL(input, len(args)+1)
	orderSQL := proxyPoolMemberPageOrderSQL(input.SortBy, input.SortOrder, runtimeSortSQL != "")
	queryArgs := append([]any(nil), args...)
	queryArgs = append(queryArgs, runtimeSortArgs...)
	queryArgs = append(queryArgs, pageSize, offset)
	limitSQL := `
		LIMIT $` + strconv.Itoa(len(args)+len(runtimeSortArgs)+1) + ` OFFSET $` + strconv.Itoa(len(args)+len(runtimeSortArgs)+2)
	query := `
		SELECT id, proxy_id, raw_url, normalized_url, scheme, name, status, enabled, weight, priority, sort_order,
		       latency_ms, last_error, last_checked_at, disabled_until, success_count, failure_count, consecutive_failures,
		       created_at, updated_at, deleted_at
		FROM proxy_pool_members ` + runtimeSortSQL + whereSQL + ` ` + orderSQL + limitSQL
	rows, err := r.db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	members, err := scanProxyPoolMembers(rows)
	if err != nil {
		return nil, 0, err
	}
	return members, total, nil
}

func proxyPoolMemberPageOffset(page, pageSize int) int64 {
	if page <= 1 || pageSize <= 0 {
		return 0
	}
	const maxInt64 = int64(^uint64(0) >> 1)
	pageIndex := int64(page - 1)
	size := int64(pageSize)
	if pageIndex > maxInt64/size {
		return maxInt64
	}
	return pageIndex * size
}

func proxyPoolMemberPageWhereSQL(poolID int64, now time.Time, status, search string, memberIDs, excludeMemberIDs, runtimeStatusMemberIDs []int64) (string, []any) {
	args := []any{poolID}
	clauses := []string{"proxy_id = $1", "deleted_at IS NULL"}
	addArg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	activeStatusArg := func() string {
		return addArg(service.ProxyPoolMemberStatusActive)
	}
	nowArg := func() string {
		return addArg(now)
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case service.ProxyPoolObservabilityStatusEnabled, "available":
		activeIdx := activeStatusArg()
		nowIdx := nowArg()
		clauses = append(clauses,
			"status = "+activeIdx,
			"enabled = true",
			"(disabled_until IS NULL OR disabled_until <= "+nowIdx+")",
			"last_error IS NULL",
		)

	case service.ProxyPoolObservabilityStatusRateLimited:
		activeIdx := activeStatusArg()
		nowIdx := nowArg()
		persisted := "(disabled_until > " + nowIdx + " AND last_error = 'upstream status 429')"
		if len(runtimeStatusMemberIDs) > 0 {
			runtimeIdx := addArg(pq.Array(runtimeStatusMemberIDs))
			persisted = "(" + persisted + " OR id = ANY(" + runtimeIdx + "::bigint[]))"
		}
		clauses = append(clauses, "status = "+activeIdx, "enabled = true", persisted)
	case service.ProxyPoolObservabilityStatusUnreachable:
		activeIdx := activeStatusArg()
		nowIdx := nowArg()
		persisted := "((last_error IS NOT NULL AND (last_error != 'upstream status 429' OR disabled_until IS NULL OR disabled_until <= " + nowIdx + ")) OR (disabled_until > " + nowIdx + " AND (last_error IS NULL OR last_error != 'upstream status 429')))"
		if len(runtimeStatusMemberIDs) > 0 {
			runtimeIdx := addArg(pq.Array(runtimeStatusMemberIDs))
			persisted = "(" + persisted + " OR id = ANY(" + runtimeIdx + "::bigint[]))"
		}
		clauses = append(clauses, "status = "+activeIdx, "enabled = true", persisted)
	case service.ProxyPoolObservabilityStatusInUse:
		activeIdx := activeStatusArg()
		nowIdx := nowArg()
		clauses = append(clauses,
			"status = "+activeIdx,
			"enabled = true",
			"(disabled_until IS NULL OR disabled_until <= "+nowIdx+")",
			"last_error IS NULL",
		)
	case service.ProxyPoolObservabilityStatusDisabled:
		activeIdx := activeStatusArg()
		clauses = append(clauses, "(status != "+activeIdx+" OR enabled = false)")
	}
	if len(memberIDs) > 0 {
		idx := addArg(pq.Array(memberIDs))
		clauses = append(clauses, "id = ANY("+idx+"::bigint[])")
	}
	if len(excludeMemberIDs) > 0 {
		idx := addArg(pq.Array(excludeMemberIDs))
		clauses = append(clauses, "NOT (id = ANY("+idx+"::bigint[]))")
	}
	search = strings.TrimSpace(search)
	if search != "" {
		idx := addArg("%" + search + "%")
		clauses = append(clauses, "(id::text ILIKE "+idx+" OR name ILIKE "+idx+" OR normalized_url ILIKE "+idx+")")
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

func proxyPoolMemberRuntimeSortSQL(input service.ProxyPoolMemberPageQuery, startArg int) (string, []any) {
	sortBy := strings.ToLower(strings.TrimSpace(input.SortBy))
	switch sortBy {
	case "in_use", "total_selections", "last_selected_at", "last_failure_at":
	default:
		return "", nil
	}
	memberIDs := input.RuntimeSortMemberIDs
	values := input.RuntimeSortValues
	if len(memberIDs) != len(values) {
		memberIDs = nil
		values = nil
	}
	return "LEFT JOIN unnest($" + strconv.Itoa(startArg) + "::bigint[], $" + strconv.Itoa(startArg+1) + "::bigint[]) AS runtime_sort(member_id, sort_value) ON runtime_sort.member_id = id ", []any{pq.Array(memberIDs), pq.Array(values)}
}

func proxyPoolMemberPageOrderSQL(sortBy, sortOrder string, hasRuntimeSort bool) string {
	column := "id"
	nulls := ""
	switch strings.ToLower(strings.TrimSpace(sortBy)) {
	case "member_id", "id", "":
		column = "id"
	case "disabled_until":
		column = "disabled_until"
		nulls = " NULLS LAST"
	case "failure_count":
		column = "failure_count"
	case "last_checked_at":
		column = "last_checked_at"
		nulls = " NULLS LAST"
	case "latency_ms":
		column = "latency_ms"
		nulls = " NULLS LAST"
	case "in_use", "total_selections", "last_selected_at", "last_failure_at":
		if hasRuntimeSort {
			column = "runtime_sort.sort_value"
			nulls = " NULLS LAST"
		}
	}
	direction := "ASC"
	if strings.EqualFold(strings.TrimSpace(sortOrder), "desc") {
		direction = "DESC"
	}
	if column == "id" {
		return "ORDER BY id " + direction
	}
	return "ORDER BY " + column + " " + direction + nulls + ", id " + direction
}

func scanProxyPoolMembers(rows *sql.Rows) ([]service.ProxyPoolMember, error) {
	out := make([]service.ProxyPoolMember, 0)
	for rows.Next() {
		var (
			member        service.ProxyPoolMember
			name          sql.NullString
			latencyMs     sql.NullInt64
			lastError     sql.NullString
			lastCheckedAt sql.NullTime
			disabledUntil sql.NullTime
			deletedAt     sql.NullTime
		)
		if err := rows.Scan(
			&member.ID,
			&member.ProxyID,
			&member.RawURL,
			&member.NormalizedURL,
			&member.Scheme,
			&name,
			&member.Status,
			&member.Enabled,
			&member.Weight,
			&member.Priority,
			&member.SortOrder,
			&latencyMs,
			&lastError,
			&lastCheckedAt,
			&disabledUntil,
			&member.SuccessCount,
			&member.FailureCount,
			&member.ConsecutiveFailures,
			&member.CreatedAt,
			&member.UpdatedAt,
			&deletedAt,
		); err != nil {
			return nil, err
		}
		if name.Valid {
			member.Name = name.String
		}
		if latencyMs.Valid {
			v := int(latencyMs.Int64)
			member.LatencyMs = &v
		}
		if lastError.Valid {
			v := lastError.String
			member.LastError = &v
		}
		if lastCheckedAt.Valid {
			v := lastCheckedAt.Time
			member.LastCheckedAt = &v
		}
		if disabledUntil.Valid {
			v := disabledUntil.Time
			member.DisabledUntil = &v
		}
		if deletedAt.Valid {
			v := deletedAt.Time
			member.DeletedAt = &v
		}
		out = append(out, member)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func intPtrValue(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

func stringPtrValue(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

func timePtrValue(v *time.Time) any {
	if v == nil {
		return nil
	}
	return *v
}

func truncateProxyPoolError(msg string) string {
	if len(msg) <= 255 {
		return msg
	}
	return msg[:255]
}

var _ service.ProxyPoolMemberRepository = (*proxyPoolMemberRepository)(nil)
var _ service.ProxyPoolMemberCandidateRepository = (*proxyPoolMemberRepository)(nil)
var _ service.ProxyPoolMemberObservabilityRepository = (*proxyPoolMemberRepository)(nil)
