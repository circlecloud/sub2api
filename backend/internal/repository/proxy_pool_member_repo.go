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
