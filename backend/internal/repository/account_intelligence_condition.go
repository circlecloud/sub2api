package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Conditional updates use the existing account/model pause slots. Ownership is
// checked in the UPDATE, so an older task cannot clear or replace a newer limit.
func (r *accountRepository) SetIntelligenceTempUnschedulable(ctx context.Context, id int64, model string, state *service.TempUnschedState, owner string) (bool, error) {
	reason, err := json.Marshal(state)
	if err != nil {
		return false, err
	}
	until := time.Unix(state.UntilUnix, 0).UTC()
	query := `UPDATE accounts SET temp_unschedulable_until=$2, temp_unschedulable_reason=$3, updated_at=NOW()
 WHERE id=$1 AND deleted_at IS NULL AND
 (($4='' AND (temp_unschedulable_until IS NULL OR temp_unschedulable_until<=NOW())) OR
 ($4<>'' AND temp_unschedulable_until>NOW() AND
 CASE WHEN LEFT(LTRIM(COALESCE(temp_unschedulable_reason,'')),1)='{' THEN temp_unschedulable_reason::jsonb ELSE '{}'::jsonb END @> jsonb_build_object('source','lm-detector','task_id',$4::text)))`
	args := []any{id, until, string(reason), owner}
	if model != "" {
		payload, _ := json.Marshal(map[string]string{"rate_limited_at": time.Now().UTC().Format(time.RFC3339), "rate_limit_reset_at": until.Format(time.RFC3339), "reason": string(reason)})
		query = `UPDATE accounts SET extra=jsonb_set(jsonb_set(COALESCE(extra,'{}'::jsonb),'{model_rate_limits}',COALESCE(extra->'model_rate_limits','{}'::jsonb),true),ARRAY['model_rate_limits',$2]::text[],$3::jsonb,true),updated_at=NOW()
 WHERE id=$1 AND deleted_at IS NULL AND
 (($4='' AND (NULLIF(extra->'model_rate_limits'->$2->>'rate_limit_reset_at','')::timestamptz IS NULL OR NULLIF(extra->'model_rate_limits'->$2->>'rate_limit_reset_at','')::timestamptz<=NOW())) OR
 ($4<>'' AND NULLIF(extra->'model_rate_limits'->$2->>'rate_limit_reset_at','')::timestamptz>NOW() AND
 CASE WHEN LEFT(LTRIM(COALESCE(extra->'model_rate_limits'->$2->>'reason','')),1)='{' THEN (extra->'model_rate_limits'->$2->>'reason')::jsonb ELSE '{}'::jsonb END @> jsonb_build_object('source','lm-detector','task_id',$4::text)))`
		args = []any{id, model, string(payload), owner}
	}
	return r.updateIntelligenceConditionState(ctx, id, false, query, args...)
}

func (r *accountRepository) ClearIntelligenceTempUnschedulable(ctx context.Context, id int64, model, taskID string, expectedReason ...string) (bool, error) {
	query := `UPDATE accounts SET temp_unschedulable_until=NULL,temp_unschedulable_reason=NULL,updated_at=NOW()
 WHERE id=$1 AND deleted_at IS NULL AND
 CASE WHEN LEFT(LTRIM(COALESCE(temp_unschedulable_reason,'')),1)='{' THEN temp_unschedulable_reason::jsonb ELSE '{}'::jsonb END @> jsonb_build_object('source','lm-detector','task_id',$2::text)`
	args := []any{id, taskID}
	if model != "" {
		query = `UPDATE accounts SET extra=extra #- ARRAY['model_rate_limits',$2]::text[],updated_at=NOW()
 WHERE id=$1 AND deleted_at IS NULL AND
 CASE WHEN LEFT(LTRIM(COALESCE(extra->'model_rate_limits'->$2->>'reason','')),1)='{' THEN (extra->'model_rate_limits'->$2->>'reason')::jsonb ELSE '{}'::jsonb END @> jsonb_build_object('source','lm-detector','task_id',$3::text)`
		args = []any{id, model, taskID}
	}
	if len(expectedReason) > 0 {
		if model == "" {
			query += " AND temp_unschedulable_reason=$3"
		} else {
			query += " AND extra->'model_rate_limits'->$2->>'reason'=$4"
		}
		args = append(args, expectedReason[0])
	}
	return r.updateIntelligenceConditionState(ctx, id, len(expectedReason) > 0, query, args...)
}

func (r *accountRepository) updateIntelligenceConditionState(ctx context.Context, id int64, confirmSync bool, query string, args ...any) (bool, error) {
	result, err := clientFromContext(ctx, r.client).ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected == 0 {
		return false, err
	}
	if confirmSync {
		return true, r.SyncIntelligenceConditionScheduling(ctx, id)
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue intelligence condition pause failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return true, nil
}

// Recovery confirms both existing scheduling projections before reporting an
// account as restored. The same method repairs a prior partially synced clear.
func (r *accountRepository) SyncIntelligenceConditionScheduling(ctx context.Context, id int64) error {
	outboxErr := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil)
	snapshotErr := r.syncSchedulerAccountSnapshot(ctx, id)
	if err := errors.Join(outboxErr, snapshotErr); err != nil {
		return fmt.Errorf("%w: %v", service.ErrIntelligenceConditionProjection, err)
	}
	return nil
}

func (r *accountRepository) ClearTempUnschedulableExceptIntelligence(ctx context.Context, id int64) error {
	_, err := r.updateIntelligenceConditionState(ctx, id, false, `UPDATE accounts SET temp_unschedulable_until=NULL,temp_unschedulable_reason=NULL,updated_at=NOW()
 WHERE id=$1 AND deleted_at IS NULL AND NOT
 (CASE WHEN LEFT(LTRIM(COALESCE(temp_unschedulable_reason,'')),1)='{' THEN temp_unschedulable_reason::jsonb ELSE '{}'::jsonb END @> '{"source":"lm-detector"}'::jsonb)`, id)
	return err
}
