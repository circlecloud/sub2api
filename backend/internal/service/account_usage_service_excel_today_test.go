package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type excelTodayAccountRepo struct {
	AccountRepository
	accounts   map[int64]*Account
	err        error
	nilMissing bool
	batchIDs   []int64
}

func (r *excelTodayAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if r.err != nil {
		return nil, r.err
	}
	if account := r.accounts[id]; account != nil {
		return account, nil
	}
	if r.nilMissing {
		return nil, nil
	}
	return nil, ErrAccountNotFound
}

func (r *excelTodayAccountRepo) GetByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	r.batchIDs = append([]int64(nil), ids...)
	if r.err != nil {
		return nil, r.err
	}
	rows := []*Account{nil} // Repositories and legacy stubs may return nil rows.
	for _, id := range ids {
		if account := r.accounts[id]; account != nil {
			rows = append(rows, account)
		}
	}
	return rows, nil
}

type excelTodayLogRepo struct {
	UsageLogRepository
	mu        sync.Mutex
	stats     map[int64]*usagestats.AccountStats
	singleIDs []int64
	err       error
}

func (r *excelTodayLogRepo) GetAccountTodayStats(_ context.Context, id int64) (*usagestats.AccountStats, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.singleIDs = append(r.singleIDs, id)
	return r.stats[id], r.err
}

func (r *excelTodayLogRepo) GetAccountWindowStats(ctx context.Context, id int64, _ time.Time) (*usagestats.AccountStats, error) {
	return r.GetAccountTodayStats(ctx, id)
}

type excelTodayBatchLogRepo struct {
	*excelTodayLogRepo
	batchIDs []int64
	batchErr error
}

func (r *excelTodayBatchLogRepo) GetAccountWindowStatsBatch(_ context.Context, ids []int64, _ time.Time) (map[int64]*usagestats.AccountStats, error) {
	r.batchIDs = append([]int64(nil), ids...)
	return r.stats, r.batchErr
}

func excelTodayRows() map[int64]*Account {
	parentID := int64(841)
	return map[int64]*Account{
		841: {ID: 841},
		842: {ID: 842, ParentAccountID: &parentID, UpstreamProtocol: UpstreamProtocolExcel},
		843: {ID: 843, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionSpark},
		844: {ID: 844},
	}
}

func TestAccountUsageServiceExcelToday_BatchLedgerMapping(t *testing.T) {
	for _, mode := range []string{"batch", "batch_failure", "single_fallback"} {
		t.Run(mode, func(t *testing.T) {
			accounts := &excelTodayAccountRepo{accounts: excelTodayRows()}
			logs := &excelTodayLogRepo{stats: map[int64]*usagestats.AccountStats{
				841: {Requests: 7, Tokens: 100, Cost: 2, StandardCost: 3, UserCost: 4},
				842: {Requests: 99}, // A stale child ledger must not override its parent's.
				843: {Requests: 2},
				844: {Requests: 3},
				845: {Requests: 4}, // Missing account still has historical usage.
			}}
			batch := &excelTodayBatchLogRepo{excelTodayLogRepo: logs}
			svc := &AccountUsageService{accountRepo: accounts, usageLogRepo: batch}
			if mode == "batch_failure" {
				batch.batchErr = errors.New("batch unavailable")
			}
			if mode == "single_fallback" {
				svc.usageLogRepo = logs
			}
			got, err := svc.GetTodayStatsBatch(context.Background(), []int64{842, 841, 842, 843, 844, 845, 846, 0, -1})
			require.NoError(t, err)
			require.Len(t, got, 6)
			require.Equal(t, []int64{842, 841, 843, 844, 845, 846}, accounts.batchIDs)
			require.Equal(t, windowStatsFromAccountStats(logs.stats[841]), got[841])
			require.Equal(t, got[841], got[842])
			require.NotSame(t, got[841], got[842])
			for _, id := range []int64{843, 844, 845, 846} {
				require.Equal(t, windowStatsFromAccountStats(logs.stats[id]), got[id])
			}
			if mode != "single_fallback" {
				require.Equal(t, []int64{841, 843, 844, 845, 846}, batch.batchIDs)
			}
			if mode == "batch" {
				require.Empty(t, logs.singleIDs)
			} else {
				require.ElementsMatch(t, []int64{841, 843, 844, 845, 846}, logs.singleIDs)
			}

			// The mapping comes from the child, not from a parent present in the page/repository.
			delete(accounts.accounts, 841)
			logs.singleIDs = nil
			got, err = svc.GetTodayStatsBatch(context.Background(), []int64{842})
			require.NoError(t, err)
			require.Equal(t, map[int64]*WindowStats{842: windowStatsFromAccountStats(logs.stats[841])}, got)
			if mode != "single_fallback" {
				require.Equal(t, []int64{841}, batch.batchIDs)
			}
			if mode != "batch" {
				require.Equal(t, []int64{841}, logs.singleIDs)
			}
		})
	}
}

func TestAccountUsageServiceExcelToday_SingleLedgerMapping(t *testing.T) {
	accounts := &excelTodayAccountRepo{accounts: excelTodayRows()}
	logs := &excelTodayLogRepo{stats: map[int64]*usagestats.AccountStats{841: {Requests: 7}, 843: {Requests: 2}, 844: {Requests: 3}, 845: {Requests: 4}}}
	svc := &AccountUsageService{accountRepo: accounts, usageLogRepo: logs}
	for _, tc := range []struct{ row, ledger int64 }{{841, 841}, {842, 841}, {843, 843}, {844, 844}, {845, 845}, {846, 846}} {
		got, err := svc.GetTodayStats(context.Background(), tc.row)
		require.NoError(t, err)
		require.Equal(t, windowStatsFromAccountStats(logs.stats[tc.ledger]), got)
		require.Equal(t, tc.ledger, logs.singleIDs[len(logs.singleIDs)-1])
	}
	accounts.nilMissing = true
	got, err := svc.GetTodayStats(context.Background(), 845)
	require.NoError(t, err)
	require.Equal(t, int64(4), got.Requests)
	delete(accounts.accounts, 841)
	got, err = svc.GetTodayStats(context.Background(), 842)
	require.NoError(t, err)
	require.Equal(t, int64(7), got.Requests)
}

func TestAccountUsageServiceExcelToday_Boundaries(t *testing.T) {
	ctx := context.Background()
	logs := &excelTodayLogRepo{stats: map[int64]*usagestats.AccountStats{841: {Requests: 7}}}
	svc := &AccountUsageService{usageLogRepo: logs}
	got, err := svc.GetTodayStats(ctx, 841)
	require.NoError(t, err)
	require.Equal(t, int64(7), got.Requests)
	batch, err := svc.GetTodayStatsBatch(ctx, []int64{841, 841, 0})
	require.NoError(t, err)
	require.Equal(t, map[int64]*WindowStats{841: got}, batch)

	failure := errors.New("repository unavailable")
	svc.accountRepo = &excelTodayAccountRepo{err: failure}
	logs.singleIDs = nil
	_, err = svc.GetTodayStats(ctx, 841)
	require.ErrorIs(t, err, failure)
	_, err = svc.GetTodayStatsBatch(ctx, []int64{841})
	require.ErrorIs(t, err, failure)
	require.Empty(t, logs.singleIDs, "unknown mapping must not silently read another ledger")
	batch, err = svc.GetTodayStatsBatch(ctx, []int64{0, -1})
	require.NoError(t, err)
	require.Empty(t, batch)

	invalidParentID := int64(0)
	svc.accountRepo = &excelTodayAccountRepo{accounts: map[int64]*Account{841: {ID: 841, ParentAccountID: &invalidParentID, UpstreamProtocol: UpstreamProtocolExcel}}}
	got, err = svc.GetTodayStats(ctx, 841)
	require.NoError(t, err)
	require.Equal(t, int64(7), got.Requests)
	batch, err = svc.GetTodayStatsBatch(ctx, []int64{841})
	require.NoError(t, err)
	require.Equal(t, got, batch[841])

	logs.err = failure
	_, err = svc.GetTodayStats(ctx, 841)
	require.ErrorIs(t, err, failure)
	batch, err = svc.GetTodayStatsBatch(ctx, []int64{841})
	require.NoError(t, err)
	require.Equal(t, &WindowStats{}, batch[841], "batch preserves its zero-stat degradation on ledger read failures")
}
