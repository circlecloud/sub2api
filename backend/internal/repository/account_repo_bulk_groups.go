package repository

import (
	"context"
	"errors"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccountgroup "github.com/Wei-Shaw/sub2api/ent/accountgroup"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const accountRepoGroupCreateBulkChunkSize = 1000

func (r *accountRepository) BindGroupsBatch(ctx context.Context, accountIDs []int64, groupIDs []int64) error {
	accountIDs = normalizePositiveInt64s(accountIDs)
	if len(accountIDs) == 0 {
		return nil
	}
	groupIDs = normalizePositiveInt64s(groupIDs)

	existingGroupIDs, err := r.loadAccountGroupIDsByAccountIDs(ctx, accountIDs)
	if err != nil {
		return err
	}

	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}

	var txClient *dbent.Client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	} else {
		txClient = r.client
	}

	for _, chunk := range chunkPositiveInt64s(accountIDs, accountRepoIDBatchChunkSize) {
		if _, err := txClient.AccountGroup.Delete().Where(dbaccountgroup.AccountIDIn(chunk...)).Exec(ctx); err != nil {
			return err
		}
	}

	if len(groupIDs) > 0 {
		builders := make([]*dbent.AccountGroupCreate, 0, accountRepoGroupCreateBulkChunkSize)
		flush := func() error {
			if len(builders) == 0 {
				return nil
			}
			_, err := txClient.AccountGroup.CreateBulk(builders...).Save(ctx)
			builders = builders[:0]
			return err
		}

		for _, accountID := range accountIDs {
			for i, groupID := range groupIDs {
				builders = append(builders, txClient.AccountGroup.Create().
					SetAccountID(accountID).
					SetGroupID(groupID).
					SetPriority(i+1),
				)
				if len(builders) >= accountRepoGroupCreateBulkChunkSize {
					if err := flush(); err != nil {
						return err
					}
				}
			}
		}
		if err := flush(); err != nil {
			return err
		}
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}

	payload := map[string]any{"account_ids": accountIDs}
	if mergedGroupIDs := mergeGroupIDs(existingGroupIDs, groupIDs); len(mergedGroupIDs) > 0 {
		payload["group_ids"] = mergedGroupIDs
	}
	r.deleteSchedulerAccountSnapshots(ctx, accountIDs)
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountBulkChanged, nil, nil, payload); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue batch bind groups failed: accounts=%d err=%v", len(accountIDs), err)
	}
	return nil
}
