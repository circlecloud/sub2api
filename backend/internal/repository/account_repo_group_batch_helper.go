package repository

import (
	"context"
	"errors"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccountgroup "github.com/Wei-Shaw/sub2api/ent/accountgroup"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *accountRepository) loadAccountGroupIDsByAccountIDs(ctx context.Context, accountIDs []int64) ([]int64, error) {
	if r == nil {
		return nil, errors.New("account repository is unavailable")
	}
	return loadAccountGroupIDsByAccountIDsWithClient(ctx, clientFromContext(ctx, r.client), accountIDs)
}

func loadAccountGroupIDsByAccountIDsWithClient(ctx context.Context, client *dbent.Client, accountIDs []int64) ([]int64, error) {
	if client == nil {
		return nil, errors.New("account repository is unavailable")
	}
	accountIDs = normalizePositiveInt64s(accountIDs)
	if len(accountIDs) == 0 {
		return nil, nil
	}

	groupIDs := make([]int64, 0)
	for _, chunk := range chunkPositiveInt64s(accountIDs, accountRepoIDBatchChunkSize) {
		entries, err := client.AccountGroup.Query().
			Where(dbaccountgroup.AccountIDIn(chunk...)).
			Order(dbaccountgroup.ByAccountID(), dbaccountgroup.ByPriority()).
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			groupIDs = append(groupIDs, entry.GroupID)
		}
	}
	return service.NormalizePositiveInt64IDs(groupIDs), nil
}
