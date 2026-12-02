package repository

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbaccountgroup "github.com/Wei-Shaw/sub2api/ent/accountgroup"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// UpdateFireFlyCredentialsIfUnchanged commits credentials and outbox together.
func (r *accountRepository) UpdateFireFlyCredentialsIfUnchanged(ctx context.Context, id int64, expected map[string]any, proxyID *int64, credentials map[string]any) (bool, error) {
	if r == nil || r.sql == nil {
		return false, errors.New("account repository SQL executor is not configured")
	}
	oldJSON, err := json.Marshal(normalizeJSONMap(expected))
	if err != nil {
		return false, err
	}
	newJSON, err := json.Marshal(normalizeJSONMap(credentials))
	if err != nil {
		return false, err
	}
	result, err := r.sql.ExecContext(ctx, `WITH updated AS (
 UPDATE accounts AS a SET credentials=$1::jsonb, updated_at=NOW()
 WHERE a.id=$2 AND a.deleted_at IS NULL AND a.platform=$3 AND a.type=$4
 AND a.credentials=$5::jsonb AND a.proxy_id IS NOT DISTINCT FROM $6
 AND a.credentials->>'auth_mode'='adobe' RETURNING a.id)
 INSERT INTO scheduler_outbox(event_type,account_id,group_id,payload)
 SELECT $7,updated.id,NULL,NULL FROM updated`, string(newJSON), id, service.PlatformOpenAI, service.AccountTypeFireFly, string(oldJSON), proxyID, service.SchedulerOutboxEventAccountChanged)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if count > 0 {
		r.syncSchedulerAccountSnapshotDetached(ctx, id)
	}
	return count > 0, nil
}

// UpdateFireFlyAccountIfUnchanged protects the entire admin edit, including groups.
// Network validation has already finished before this transaction starts.
func (r *accountRepository) UpdateFireFlyAccountIfUnchanged(ctx context.Context, expected, updated *service.Account, groups *[]int64) (bool, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	row, err := tx.Client().Account.Query().Where(dbaccount.IDEQ(expected.ID)).ForUpdate().Only(txCtx)
	if err != nil {
		return false, translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}
	if row.DeletedAt != nil || row.Platform != service.PlatformOpenAI || row.Type != service.AccountTypeFireFly || row.Credentials["auth_mode"] != service.FireFlyAuthModeAdobe || !row.UpdatedAt.Equal(expected.UpdatedAt) || !reflect.DeepEqual(row.ProxyID, expected.ProxyID) {
		return false, nil
	}
	oldJSON, err := json.Marshal(normalizeJSONMap(expected.Credentials))
	if err != nil {
		return false, err
	}
	actualJSON, err := json.Marshal(normalizeJSONMap(row.Credentials))
	if err != nil {
		return false, err
	}
	if string(oldJSON) != string(actualJSON) {
		return false, nil
	}
	// Group-only edits do not necessarily touch accounts.updated_at. Lock the
	// binding rows as well so a concurrent group edit cannot pass the snapshot check.
	bindings, err := tx.Client().AccountGroup.Query().Where(dbaccountgroup.AccountIDEQ(expected.ID)).ForUpdate().All(txCtx)
	if err != nil {
		return false, err
	}
	currentIDs := make([]int64, 0, len(bindings))
	for _, binding := range bindings {
		currentIDs = append(currentIDs, binding.GroupID)
	}
	expectedIDs := slices.Clone(expected.GroupIDs)
	slices.Sort(currentIDs)
	slices.Sort(expectedIDs)
	if !slices.Equal(currentIDs, expectedIDs) {
		return false, nil
	}
	if err := r.Update(txCtx, updated); err != nil {
		return false, err
	}
	if groups != nil {
		if err := lockLiveGroups(txCtx, tx.Client(), *groups); err != nil {
			return false, err
		}
		if _, err := tx.Client().AccountGroup.Delete().Where(dbaccountgroup.AccountIDEQ(updated.ID)).Exec(txCtx); err != nil {
			return false, err
		}
		for i, groupID := range *groups {
			if _, err := tx.Client().AccountGroup.Create().SetAccountID(updated.ID).SetGroupID(groupID).SetPriority(i + 1).Save(txCtx); err != nil {
				return false, err
			}
		}
		if err := enqueueSchedulerOutbox(txCtx, tx.Client(), service.SchedulerOutboxEventAccountGroupsChanged, &updated.ID, nil, buildSchedulerGroupPayload(mergeGroupIDs(expected.GroupIDs, *groups))); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	r.syncSchedulerAccountSnapshotDetached(ctx, updated.ID)
	return true, nil
}
