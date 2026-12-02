//go:build unit

package service

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// stubConcurrencyCacheForTest 用于并发服务单元测试的缓存桩
type stubConcurrencyCacheForTest struct {
	acquireResult        bool
	acquireErr           error
	releaseErr           error
	concurrency          int
	concurrencyErr       error
	waitAllowed          bool
	waitErr              error
	waitCount            int
	waitCountErr         error
	loadBatch            map[int64]*AccountLoadInfo
	loadMap              map[int64]*AccountLoadInfo
	loadBatchErr         error
	usersLoadBatch       map[int64]*UserLoadInfo
	usersLoadErr         error
	skipDefaultLoad      bool
	cleanupErr           error
	cleanupActiveErr     error
	cleanupActiveCalls   chan struct{}
	apiKeyTrackErr       error
	apiKeyReleaseErr     error
	apiKeyConcurrency    map[int64]int
	apiKeyConcurrencyErr error

	accountLoadCalls     atomic.Int32
	accountFastLoadCalls atomic.Int32
	userLoadCalls        atomic.Int32
	userFastLoadCalls    atomic.Int32

	// 记录调用
	releasedAccountIDs       []int64
	releasedRequestIDs       []string
	loadBatchCalls           atomic.Int64
	trackedAPIKeyIDs         []int64
	trackedAPIKeyRequestIDs  []string
	releasedAPIKeyIDs        []int64
	releasedAPIKeyRequestIDs []string
}

type ingressLeaseCacheForTest struct {
	stubConcurrencyCacheForTest
	acquireIngressResult bool
	acquireIngressErr    error
	acquireIngressFn     func(context.Context, int64, int, string) (bool, error)
	refreshIngressResult bool
	refreshIngressErr    error
	refreshIngressFn     func(context.Context, int64, string) (bool, error)
	releaseIngressErr    error
	releaseIngressFn     func(context.Context, int64, string) error
	acquireIngressCalls  int
	refreshIngressCalls  int
	releaseIngressCalls  int
}

func (c *ingressLeaseCacheForTest) AcquireOpenAIWSIngressLease(ctx context.Context, apiKeyID int64, maxConnections int, leaseID string) (bool, error) {
	c.acquireIngressCalls++
	if c.acquireIngressFn != nil {
		return c.acquireIngressFn(ctx, apiKeyID, maxConnections, leaseID)
	}
	return c.acquireIngressResult, c.acquireIngressErr
}

func (c *ingressLeaseCacheForTest) RefreshOpenAIWSIngressLease(ctx context.Context, apiKeyID int64, leaseID string) (bool, error) {
	c.refreshIngressCalls++
	if c.refreshIngressFn != nil {
		return c.refreshIngressFn(ctx, apiKeyID, leaseID)
	}
	return c.refreshIngressResult, c.refreshIngressErr
}

func (c *ingressLeaseCacheForTest) ReleaseOpenAIWSIngressLease(ctx context.Context, apiKeyID int64, leaseID string) error {
	c.releaseIngressCalls++
	if c.releaseIngressFn != nil {
		return c.releaseIngressFn(ctx, apiKeyID, leaseID)
	}
	return c.releaseIngressErr
}

var _ ConcurrencyCache = (*stubConcurrencyCacheForTest)(nil)
var _ OpenAIWSIngressLeaseCache = (*ingressLeaseCacheForTest)(nil)

func (c *stubConcurrencyCacheForTest) AcquireAccountSlot(_ context.Context, _ int64, _ int, _ string) (bool, error) {
	return c.acquireResult, c.acquireErr
}
func (c *stubConcurrencyCacheForTest) ReleaseAccountSlot(_ context.Context, accountID int64, requestID string) error {
	c.releasedAccountIDs = append(c.releasedAccountIDs, accountID)
	c.releasedRequestIDs = append(c.releasedRequestIDs, requestID)
	return c.releaseErr
}
func (c *stubConcurrencyCacheForTest) GetAccountConcurrency(_ context.Context, _ int64) (int, error) {
	return c.concurrency, c.concurrencyErr
}
func (c *stubConcurrencyCacheForTest) GetAccountConcurrencyBatch(_ context.Context, accountIDs []int64) (map[int64]int, error) {
	result := make(map[int64]int, len(accountIDs))
	for _, accountID := range accountIDs {
		if c.concurrencyErr != nil {
			return nil, c.concurrencyErr
		}
		result[accountID] = c.concurrency
	}
	return result, nil
}
func (c *stubConcurrencyCacheForTest) IncrementAccountWaitCount(_ context.Context, _ int64, _ int) (bool, error) {
	return c.waitAllowed, c.waitErr
}
func (c *stubConcurrencyCacheForTest) DecrementAccountWaitCount(_ context.Context, _ int64) error {
	return nil
}
func (c *stubConcurrencyCacheForTest) GetAccountWaitingCount(_ context.Context, _ int64) (int, error) {
	return c.waitCount, c.waitCountErr
}
func (c *stubConcurrencyCacheForTest) AcquireUserSlot(_ context.Context, _ int64, _ int, _ string) (bool, error) {
	return c.acquireResult, c.acquireErr
}
func (c *stubConcurrencyCacheForTest) ReleaseUserSlot(_ context.Context, _ int64, _ string) error {
	return c.releaseErr
}
func (c *stubConcurrencyCacheForTest) GetUserConcurrency(_ context.Context, _ int64) (int, error) {
	return c.concurrency, c.concurrencyErr
}
func (c *stubConcurrencyCacheForTest) TrackAPIKeySlot(_ context.Context, apiKeyID int64, requestID string) error {
	c.trackedAPIKeyIDs = append(c.trackedAPIKeyIDs, apiKeyID)
	c.trackedAPIKeyRequestIDs = append(c.trackedAPIKeyRequestIDs, requestID)
	return c.apiKeyTrackErr
}
func (c *stubConcurrencyCacheForTest) ReleaseAPIKeySlot(_ context.Context, apiKeyID int64, requestID string) error {
	c.releasedAPIKeyIDs = append(c.releasedAPIKeyIDs, apiKeyID)
	c.releasedAPIKeyRequestIDs = append(c.releasedAPIKeyRequestIDs, requestID)
	return c.apiKeyReleaseErr
}
func (c *stubConcurrencyCacheForTest) GetAPIKeyConcurrencyBatch(_ context.Context, apiKeyIDs []int64) (map[int64]int, error) {
	if c.apiKeyConcurrencyErr != nil {
		return nil, c.apiKeyConcurrencyErr
	}
	result := make(map[int64]int, len(apiKeyIDs))
	for _, apiKeyID := range apiKeyIDs {
		result[apiKeyID] = c.apiKeyConcurrency[apiKeyID]
	}
	return result, nil
}
func (c *stubConcurrencyCacheForTest) GetUserWaitingCount(_ context.Context, _ int64) (int, error) {
	return c.waitCount, c.waitCountErr
}
func (c *stubConcurrencyCacheForTest) IncrementWaitCount(_ context.Context, _ int64, _ int) (bool, error) {
	return c.waitAllowed, c.waitErr
}
func (c *stubConcurrencyCacheForTest) DecrementWaitCount(_ context.Context, _ int64) error {
	return nil
}
func (c *stubConcurrencyCacheForTest) buildAccountLoadBatch(accounts []AccountWithConcurrency) map[int64]*AccountLoadInfo {
	source := c.loadBatch
	if source == nil {
		source = c.loadMap
	}
	if c.skipDefaultLoad && source != nil {
		result := make(map[int64]*AccountLoadInfo, len(accounts))
		for _, acc := range accounts {
			if load, ok := source[acc.ID]; ok {
				result[acc.ID] = load
			}
		}
		return result
	}
	result := make(map[int64]*AccountLoadInfo, len(accounts))
	for _, acc := range accounts {
		if source != nil {
			if load, ok := source[acc.ID]; ok {
				result[acc.ID] = load
				continue
			}
		}
		result[acc.ID] = &AccountLoadInfo{AccountID: acc.ID, LoadRate: 0}
	}
	return result
}

func (c *stubConcurrencyCacheForTest) buildUserLoadBatch(users []UserWithConcurrency) map[int64]*UserLoadInfo {
	if c.skipDefaultLoad && c.usersLoadBatch != nil {
		result := make(map[int64]*UserLoadInfo, len(users))
		for _, user := range users {
			if load, ok := c.usersLoadBatch[user.ID]; ok {
				result[user.ID] = load
			}
		}
		return result
	}
	result := make(map[int64]*UserLoadInfo, len(users))
	for _, user := range users {
		if c.usersLoadBatch != nil {
			if load, ok := c.usersLoadBatch[user.ID]; ok {
				result[user.ID] = load
				continue
			}
		}
		result[user.ID] = &UserLoadInfo{UserID: user.ID, LoadRate: 0}
	}
	return result
}

func (c *stubConcurrencyCacheForTest) GetAccountsLoadBatch(_ context.Context, accounts []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error) {
	c.accountLoadCalls.Add(1)
	if c.loadBatchErr != nil {
		return nil, c.loadBatchErr
	}
	return c.buildAccountLoadBatch(accounts), nil
}

func (c *stubConcurrencyCacheForTest) GetAccountsLoadBatchFast(_ context.Context, accounts []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error) {
	c.accountFastLoadCalls.Add(1)
	if c.loadBatchErr != nil {
		return nil, c.loadBatchErr
	}
	return c.buildAccountLoadBatch(accounts), nil
}

func (c *stubConcurrencyCacheForTest) GetUsersLoadBatch(_ context.Context, users []UserWithConcurrency) (map[int64]*UserLoadInfo, error) {
	c.userLoadCalls.Add(1)
	if c.usersLoadErr != nil {
		return nil, c.usersLoadErr
	}
	return c.buildUserLoadBatch(users), nil
}

func (c *stubConcurrencyCacheForTest) GetUsersLoadBatchFast(_ context.Context, users []UserWithConcurrency) (map[int64]*UserLoadInfo, error) {
	c.userFastLoadCalls.Add(1)
	if c.usersLoadErr != nil {
		return nil, c.usersLoadErr
	}
	return c.buildUserLoadBatch(users), nil
}

func (c *stubConcurrencyCacheForTest) CleanupExpiredAccountSlots(_ context.Context, _ int64) error {
	return c.cleanupErr
}

func (c *stubConcurrencyCacheForTest) CleanupExpiredActiveAccountSlots(_ context.Context) error {
	if c.cleanupActiveCalls != nil {
		select {
		case c.cleanupActiveCalls <- struct{}{}:
		default:
		}
	}
	if c.cleanupActiveErr != nil {
		return c.cleanupActiveErr
	}
	return c.cleanupErr
}

func (c *stubConcurrencyCacheForTest) CleanupExpiredAccountSlotKeys(_ context.Context) error {
	return c.cleanupErr
}

func (c *stubConcurrencyCacheForTest) CleanupStaleProcessSlots(_ context.Context, _ string) error {
	return c.cleanupErr
}

type trackingConcurrencyCache struct {
	stubConcurrencyCacheForTest
	cleanupPrefix string
}

func (c *trackingConcurrencyCache) CleanupStaleProcessSlots(_ context.Context, prefix string) error {
	c.cleanupPrefix = prefix
	return c.cleanupErr
}

type trackingSlotCleanupAccountRepo struct {
	stubOpenAIAccountRepo
	listSchedulableCalls chan struct{}
}

func (r *trackingSlotCleanupAccountRepo) ListSchedulable(context.Context) ([]Account, error) {
	if r.listSchedulableCalls != nil {
		select {
		case r.listSchedulableCalls <- struct{}{}:
		default:
		}
	}
	return nil, nil
}

type legacyCountingLoadCache struct {
	stubConcurrencyCache
	accountLoadCalls atomic.Int32
	userLoadCalls    atomic.Int32
}

func (c *legacyCountingLoadCache) GetAccountsLoadBatch(ctx context.Context, accounts []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error) {
	c.accountLoadCalls.Add(1)
	return c.stubConcurrencyCache.GetAccountsLoadBatch(ctx, accounts)
}

func (c *legacyCountingLoadCache) GetUsersLoadBatch(ctx context.Context, users []UserWithConcurrency) (map[int64]*UserLoadInfo, error) {
	c.userLoadCalls.Add(1)
	return c.stubConcurrencyCache.GetUsersLoadBatch(ctx, users)
}

func TestCleanupStaleProcessSlots_NilCache(t *testing.T) {
	svc := &ConcurrencyService{cache: nil}
	require.NoError(t, svc.CleanupStaleProcessSlots(context.Background()))
}

func TestCleanupStaleProcessSlots_DelegatesPrefix(t *testing.T) {
	cache := &trackingConcurrencyCache{}
	svc := NewConcurrencyService(cache)
	require.NoError(t, svc.CleanupStaleProcessSlots(context.Background()))
	require.Equal(t, RequestIDPrefix(), cache.cleanupPrefix)
}

func TestStartSlotCleanupWorker_UsesCacheCleanupWithoutListingAccounts(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{cleanupActiveCalls: make(chan struct{}, 1)}
	repo := &trackingSlotCleanupAccountRepo{listSchedulableCalls: make(chan struct{}, 1)}
	svc := NewConcurrencyService(cache)

	svc.StartSlotCleanupWorker(repo, time.Hour)

	select {
	case <-cache.cleanupActiveCalls:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("expected CleanupExpiredActiveAccountSlots to be called")
	}

	time.Sleep(20 * time.Millisecond)
	select {
	case <-repo.listSchedulableCalls:
		t.Fatal("ListSchedulable should not be called by slot cleanup worker")
	default:
	}
}

func TestStartSlotCleanupWorker_DoesNotStartWhenIntervalNonPositive(t *testing.T) {
	for _, interval := range []time.Duration{0, -time.Second} {
		t.Run(interval.String(), func(t *testing.T) {
			cache := &stubConcurrencyCacheForTest{cleanupActiveCalls: make(chan struct{}, 1)}
			repo := &trackingSlotCleanupAccountRepo{listSchedulableCalls: make(chan struct{}, 1)}
			svc := NewConcurrencyService(cache)

			svc.StartSlotCleanupWorker(repo, interval)

			select {
			case <-cache.cleanupActiveCalls:
				t.Fatalf("worker should not start when interval=%s", interval)
			case <-time.After(50 * time.Millisecond):
			}

			select {
			case <-repo.listSchedulableCalls:
				t.Fatalf("ListSchedulable should not be called when interval=%s", interval)
			default:
			}
		})
	}
}

func TestAcquireAccountSlot_Success(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{acquireResult: true}
	svc := NewConcurrencyService(cache)

	result, err := svc.AcquireAccountSlot(context.Background(), 1, 5)
	require.NoError(t, err)
	require.True(t, result.Acquired)
	require.NotNil(t, result.ReleaseFunc)
}

func TestAcquireAccountSlot_Failure(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{acquireResult: false}
	svc := NewConcurrencyService(cache)

	result, err := svc.AcquireAccountSlot(context.Background(), 1, 5)
	require.NoError(t, err)
	require.False(t, result.Acquired)
	require.Nil(t, result.ReleaseFunc)
}

func TestAcquireAccountSlot_UnlimitedConcurrency(t *testing.T) {
	svc := NewConcurrencyService(&stubConcurrencyCacheForTest{})

	for _, maxConcurrency := range []int{0, -1} {
		result, err := svc.AcquireAccountSlot(context.Background(), 1, maxConcurrency)
		require.NoError(t, err)
		require.True(t, result.Acquired, "maxConcurrency=%d 应无限制通过", maxConcurrency)
		require.NotNil(t, result.ReleaseFunc, "ReleaseFunc 应为 no-op 函数")
	}
}

func TestAcquireAccountSlot_CacheError(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{acquireErr: errors.New("redis down")}
	svc := NewConcurrencyService(cache)

	result, err := svc.AcquireAccountSlot(context.Background(), 1, 5)
	require.Error(t, err)
	require.Nil(t, result)
}

func TestAcquireAccountSlot_ReleaseDecrements(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{acquireResult: true}
	svc := NewConcurrencyService(cache)

	result, err := svc.AcquireAccountSlot(context.Background(), 42, 5)
	require.NoError(t, err)
	require.True(t, result.Acquired)

	// 调用 ReleaseFunc 应释放槽位
	result.ReleaseFunc()

	require.Len(t, cache.releasedAccountIDs, 1)
	require.Equal(t, int64(42), cache.releasedAccountIDs[0])
	require.Len(t, cache.releasedRequestIDs, 1)
	require.NotEmpty(t, cache.releasedRequestIDs[0], "requestID 不应为空")
}

func TestAcquireUserSlot_IndependentFromAccount(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{acquireResult: true}
	svc := NewConcurrencyService(cache)

	// 用户槽位获取应独立于账户槽位
	result, err := svc.AcquireUserSlot(context.Background(), 100, 3)
	require.NoError(t, err)
	require.True(t, result.Acquired)
	require.NotNil(t, result.ReleaseFunc)
}

func TestAcquireUserSlot_UnlimitedConcurrency(t *testing.T) {
	svc := NewConcurrencyService(&stubConcurrencyCacheForTest{})

	result, err := svc.AcquireUserSlot(context.Background(), 1, 0)
	require.NoError(t, err)
	require.True(t, result.Acquired)
}

func TestTrackAPIKeySlot_ReleaseDecrements(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{}
	svc := NewConcurrencyService(cache)

	release := svc.TrackAPIKeySlot(context.Background(), 88)
	require.NotNil(t, release)
	require.Equal(t, []int64{88}, cache.trackedAPIKeyIDs)
	require.Len(t, cache.trackedAPIKeyRequestIDs, 1)
	require.NotEmpty(t, cache.trackedAPIKeyRequestIDs[0])

	release()

	require.Equal(t, []int64{88}, cache.releasedAPIKeyIDs)
	require.Equal(t, cache.trackedAPIKeyRequestIDs, cache.releasedAPIKeyRequestIDs)
}

func TestTrackAPIKeySlot_FailOpen(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{apiKeyTrackErr: errors.New("redis down")}
	svc := NewConcurrencyService(cache)

	release := svc.TrackAPIKeySlot(context.Background(), 88)
	require.NotNil(t, release)
	require.Equal(t, []int64{88}, cache.trackedAPIKeyIDs)

	require.NotPanics(t, release)
	require.Empty(t, cache.releasedAPIKeyIDs)
}

func TestGetAPIKeyConcurrencyBatch_Fallbacks(t *testing.T) {
	t.Run("nil cache returns zeroes", func(t *testing.T) {
		svc := &ConcurrencyService{cache: nil}

		counts, err := svc.GetAPIKeyConcurrencyBatch(context.Background(), []int64{1, 2})
		require.NoError(t, err)
		require.Equal(t, map[int64]int{1: 0, 2: 0}, counts)
	})

	t.Run("redis error returns zeroes", func(t *testing.T) {
		cache := &stubConcurrencyCacheForTest{apiKeyConcurrencyErr: errors.New("redis down")}
		svc := NewConcurrencyService(cache)

		counts, err := svc.GetAPIKeyConcurrencyBatch(context.Background(), []int64{1, 2})
		require.NoError(t, err)
		require.Equal(t, map[int64]int{1: 0, 2: 0}, counts)
	})

	t.Run("success returns counts", func(t *testing.T) {
		cache := &stubConcurrencyCacheForTest{apiKeyConcurrency: map[int64]int{1: 3, 2: 0}}
		svc := NewConcurrencyService(cache)

		counts, err := svc.GetAPIKeyConcurrencyBatch(context.Background(), []int64{1, 2})
		require.NoError(t, err)
		require.Equal(t, map[int64]int{1: 3, 2: 0}, counts)
	})
}

func TestAcquireOpenAIWSIngressLease(t *testing.T) {
	t.Run("zero value release is safe", func(t *testing.T) {
		var lease OpenAIWSIngressLease
		require.NotPanics(t, lease.Release)
	})

	t.Run("disabled", func(t *testing.T) {
		cache := &ingressLeaseCacheForTest{}
		lease, acquired, err := NewConcurrencyService(cache).AcquireOpenAIWSIngressLease(nil, 1, 0)
		require.NoError(t, err)
		require.True(t, acquired)
		require.Nil(t, lease)
		require.Zero(t, cache.acquireIngressCalls)
	})

	t.Run("unsupported cache fails closed", func(t *testing.T) {
		lease, acquired, err := NewConcurrencyService(&stubConcurrencyCacheForTest{}).AcquireOpenAIWSIngressLease(context.Background(), 1, 1)
		require.Error(t, err)
		require.False(t, acquired)
		require.Nil(t, lease)
	})

	t.Run("capacity rejected", func(t *testing.T) {
		cache := &ingressLeaseCacheForTest{acquireIngressResult: false}
		lease, acquired, err := NewConcurrencyService(cache).AcquireOpenAIWSIngressLease(context.Background(), 1, 1)
		require.NoError(t, err)
		require.False(t, acquired)
		require.Nil(t, lease)
	})

	t.Run("release returns capacity", func(t *testing.T) {
		cache := &ingressLeaseCacheForTest{acquireIngressResult: true, refreshIngressResult: true}
		lease, acquired, err := NewConcurrencyService(cache).AcquireOpenAIWSIngressLease(nil, 1, 1)
		require.NoError(t, err)
		require.True(t, acquired)
		require.NotNil(t, lease)
		lease.Release()
		lease.Release()
		require.Equal(t, 1, cache.releaseIngressCalls)
	})
}

func TestOpenAIWSIngressLeaseRefreshLoss(t *testing.T) {
	t.Run("missing lease is lost immediately", func(t *testing.T) {
		cache := &ingressLeaseCacheForTest{refreshIngressResult: false}
		lease := &OpenAIWSIngressLease{cache: cache, apiKeyID: 1, leaseID: "missing"}
		_, lost := lease.refresh(time.Now())
		require.True(t, lost)
		require.Equal(t, 1, cache.refreshIngressCalls)
	})

	t.Run("persistent redis errors lose lease after ttl", func(t *testing.T) {
		cache := &ingressLeaseCacheForTest{refreshIngressErr: errors.New("redis unavailable")}
		lease := &OpenAIWSIngressLease{cache: cache, apiKeyID: 1, leaseID: "unconfirmed"}
		_, lost := lease.refresh(time.Now().Add(-openAIWSIngressLeaseTTL))
		require.True(t, lost)
		require.Equal(t, 1, cache.refreshIngressCalls)
	})
}

func TestOpenAIWSIngressLeaseReleaseWaitsForInFlightRefresh(t *testing.T) {
	refreshStarted := make(chan struct{})
	allowRefresh := make(chan struct{})
	cache := &ingressLeaseCacheForTest{
		refreshIngressFn: func(context.Context, int64, string) (bool, error) {
			close(refreshStarted)
			<-allowRefresh
			return true, nil
		},
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	lease := &OpenAIWSIngressLease{
		ctx:         ctx,
		cancel:      cancel,
		cache:       cache,
		apiKeyID:    1,
		leaseID:     "in-flight-refresh",
		stopCh:      make(chan struct{}),
		refreshDone: make(chan struct{}),
	}
	go func() {
		defer close(lease.refreshDone)
		_, _ = lease.refresh(time.Now())
	}()
	<-refreshStarted

	released := make(chan struct{})
	go func() {
		lease.Release()
		close(released)
	}()

	select {
	case <-released:
		t.Fatal("release returned before the in-flight refresh completed")
	case <-time.After(20 * time.Millisecond):
	}
	require.Zero(t, cache.releaseIngressCalls)

	close(allowRefresh)
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("release did not complete after the refresh returned")
	}
	require.Equal(t, 1, cache.releaseIngressCalls)
}

func TestGenerateRequestID_UsesStablePrefixAndMonotonicCounter(t *testing.T) {
	id1 := generateRequestID()
	id2 := generateRequestID()
	require.NotEmpty(t, id1)
	require.NotEmpty(t, id2)

	p1 := strings.Split(id1, "-")
	p2 := strings.Split(id2, "-")
	require.Len(t, p1, 2)
	require.Len(t, p2, 2)
	require.Equal(t, p1[0], p2[0], "同一进程前缀应保持一致")

	n1, err := strconv.ParseUint(p1[1], 36, 64)
	require.NoError(t, err)
	n2, err := strconv.ParseUint(p2[1], 36, 64)
	require.NoError(t, err)
	require.Equal(t, n1+1, n2, "计数器应单调递增")
}

func TestGetAccountsLoadBatch_ReturnsCorrectData(t *testing.T) {
	expected := map[int64]*AccountLoadInfo{
		1: &AccountLoadInfo{AccountID: 1, CurrentConcurrency: 3, WaitingCount: 0, LoadRate: 60},
		2: &AccountLoadInfo{AccountID: 2, CurrentConcurrency: 5, WaitingCount: 2, LoadRate: 100},
	}
	cache := &stubConcurrencyCacheForTest{loadBatch: expected}
	svc := NewConcurrencyService(cache)

	accounts := []AccountWithConcurrency{
		{ID: 1, MaxConcurrency: 5},
		{ID: 2, MaxConcurrency: 5},
	}
	result, err := svc.GetAccountsLoadBatch(context.Background(), accounts)
	require.NoError(t, err)
	require.Equal(t, expected, result)
}

func TestGetAccountsLoadBatch_NilCache(t *testing.T) {
	svc := &ConcurrencyService{cache: nil}

	result, err := svc.GetAccountsLoadBatch(context.Background(), nil)
	require.NoError(t, err)
	require.Empty(t, result)
}

func TestGetAccountsLoadBatch_UsesShortTTLCache(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{
		loadBatch: map[int64]*AccountLoadInfo{
			1: {AccountID: 1, CurrentConcurrency: 1, LoadRate: 20},
		},
	}
	svc := NewConcurrencyService(cache)
	svc.SetAccountLoadBatchCacheTTL(time.Second)

	accounts := []AccountWithConcurrency{{ID: 1, MaxConcurrency: 5}}
	first, err := svc.GetAccountsLoadBatch(context.Background(), accounts)
	require.NoError(t, err)
	require.Equal(t, 1, first[int64(1)].CurrentConcurrency)

	cache.loadBatch[1] = &AccountLoadInfo{AccountID: 1, CurrentConcurrency: 4, LoadRate: 80}
	second, err := svc.GetAccountsLoadBatch(context.Background(), accounts)
	require.NoError(t, err)
	require.Equal(t, 1, second[int64(1)].CurrentConcurrency)
	require.Equal(t, int32(1), cache.accountLoadCalls.Load())
}

func TestGetAccountsLoadBatchFresh_BypassesShortTTLCache(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{
		loadBatch: map[int64]*AccountLoadInfo{
			1: {AccountID: 1, CurrentConcurrency: 1, LoadRate: 20},
		},
	}
	svc := NewConcurrencyService(cache)
	svc.SetAccountLoadBatchCacheTTL(time.Second)

	accounts := []AccountWithConcurrency{{ID: 1, MaxConcurrency: 5}}
	_, err := svc.GetAccountsLoadBatch(context.Background(), accounts)
	require.NoError(t, err)

	cache.loadBatch[1] = &AccountLoadInfo{AccountID: 1, CurrentConcurrency: 4, LoadRate: 80}
	fresh, err := svc.GetAccountsLoadBatchFresh(context.Background(), accounts)
	require.NoError(t, err)
	require.Equal(t, 4, fresh[int64(1)].CurrentConcurrency)
	require.Equal(t, int32(2), cache.accountLoadCalls.Load())
}

func TestIncrementWaitCount_Success(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{waitAllowed: true}
	svc := NewConcurrencyService(cache)

	allowed, err := svc.IncrementWaitCount(context.Background(), 1, 25)
	require.NoError(t, err)
	require.True(t, allowed)
}

func TestIncrementWaitCount_QueueFull(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{waitAllowed: false}
	svc := NewConcurrencyService(cache)

	allowed, err := svc.IncrementWaitCount(context.Background(), 1, 25)
	require.NoError(t, err)
	require.False(t, allowed)
}

func TestIncrementWaitCount_FailOpen(t *testing.T) {
	// Redis 错误时应 fail-open（允许请求通过）
	cache := &stubConcurrencyCacheForTest{waitErr: errors.New("redis timeout")}
	svc := NewConcurrencyService(cache)

	allowed, err := svc.IncrementWaitCount(context.Background(), 1, 25)
	require.NoError(t, err, "Redis 错误不应传播")
	require.True(t, allowed, "Redis 错误时应 fail-open")
}

func TestIncrementWaitCount_NilCache(t *testing.T) {
	svc := &ConcurrencyService{cache: nil}

	allowed, err := svc.IncrementWaitCount(context.Background(), 1, 25)
	require.NoError(t, err)
	require.True(t, allowed, "nil cache 应 fail-open")
}

func TestCalculateMaxWait(t *testing.T) {
	tests := []struct {
		concurrency int
		expected    int
	}{
		{10, 10},
		{5, 5},
		{1, 1},
		{0, 1},
		{-1, 1},
	}
	for _, tt := range tests {
		result := CalculateMaxWait(tt.concurrency)
		require.Equal(t, tt.expected, result, "CalculateMaxWait(%d)", tt.concurrency)
	}
}

func TestGetAccountWaitingCount(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{waitCount: 5}
	svc := NewConcurrencyService(cache)

	count, err := svc.GetAccountWaitingCount(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, 5, count)
}

func TestGetAccountWaitingCount_NilCache(t *testing.T) {
	svc := &ConcurrencyService{cache: nil}

	count, err := svc.GetAccountWaitingCount(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, 0, count)
}

func TestGetUserWaitingCount(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{waitCount: 3}
	svc := NewConcurrencyService(cache)

	count, err := svc.GetUserWaitingCount(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, 3, count)
}

func TestGetUserWaitingCount_NilCache(t *testing.T) {
	svc := &ConcurrencyService{cache: nil}

	count, err := svc.GetUserWaitingCount(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, 0, count)
}

func TestGetAccountsLoadBatchFast_PrefersFastPathAndFallsBack(t *testing.T) {
	t.Run("fast path", func(t *testing.T) {
		cache := &stubConcurrencyCacheForTest{loadMap: map[int64]*AccountLoadInfo{1: &AccountLoadInfo{AccountID: 1, CurrentConcurrency: 2, WaitingCount: 1}}, skipDefaultLoad: true}
		svc := NewConcurrencyService(cache)

		result, err := svc.GetAccountsLoadBatchFast(context.Background(), []AccountWithConcurrency{{ID: 1, MaxConcurrency: 5}})
		require.NoError(t, err)
		require.Equal(t, 2, result[1].CurrentConcurrency)
		require.Equal(t, 1, result[1].WaitingCount)
		require.EqualValues(t, 1, cache.accountFastLoadCalls.Load())
		require.EqualValues(t, 0, cache.accountLoadCalls.Load())
	})

	t.Run("fallback", func(t *testing.T) {
		cache := &legacyCountingLoadCache{stubConcurrencyCache: stubConcurrencyCache{loadMap: map[int64]*AccountLoadInfo{1: &AccountLoadInfo{AccountID: 1, CurrentConcurrency: 2, WaitingCount: 1}}, skipDefaultLoad: true}}
		svc := NewConcurrencyService(cache)

		result, err := svc.GetAccountsLoadBatchFast(context.Background(), []AccountWithConcurrency{{ID: 1, MaxConcurrency: 5}})
		require.NoError(t, err)
		require.Equal(t, 2, result[1].CurrentConcurrency)
		require.Equal(t, 1, result[1].WaitingCount)
		require.EqualValues(t, 1, cache.accountLoadCalls.Load())
	})
}

func TestGetUsersLoadBatchFast_PrefersFastPathAndFallsBack(t *testing.T) {
	t.Run("fast path", func(t *testing.T) {
		cache := &stubConcurrencyCacheForTest{usersLoadBatch: map[int64]*UserLoadInfo{1: &UserLoadInfo{UserID: 1, CurrentConcurrency: 3, WaitingCount: 2}}, skipDefaultLoad: true}
		svc := NewConcurrencyService(cache)

		result, err := svc.GetUsersLoadBatchFast(context.Background(), []UserWithConcurrency{{ID: 1, MaxConcurrency: 5}})
		require.NoError(t, err)
		require.Equal(t, 3, result[1].CurrentConcurrency)
		require.Equal(t, 2, result[1].WaitingCount)
		require.EqualValues(t, 1, cache.userFastLoadCalls.Load())
		require.EqualValues(t, 0, cache.userLoadCalls.Load())
	})

	t.Run("fallback", func(t *testing.T) {
		cache := &legacyCountingLoadCache{stubConcurrencyCache: stubConcurrencyCache{usersLoadBatch: map[int64]*UserLoadInfo{1: &UserLoadInfo{UserID: 1, CurrentConcurrency: 3, WaitingCount: 2}}, skipDefaultLoad: true}}
		svc := NewConcurrencyService(cache)

		result, err := svc.GetUsersLoadBatchFast(context.Background(), []UserWithConcurrency{{ID: 1, MaxConcurrency: 5}})
		require.NoError(t, err)
		require.Equal(t, 3, result[1].CurrentConcurrency)
		require.Equal(t, 2, result[1].WaitingCount)
		require.EqualValues(t, 1, cache.userLoadCalls.Load())
	})
}

func TestGetAccountConcurrencyBatch(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{concurrency: 3}
	svc := NewConcurrencyService(cache)

	result, err := svc.GetAccountConcurrencyBatch(context.Background(), []int64{1, 2, 3})
	require.NoError(t, err)
	require.Len(t, result, 3)
	for _, id := range []int64{1, 2, 3} {
		require.Equal(t, 3, result[id])
	}
}

func TestIncrementAccountWaitCount_FailOpen(t *testing.T) {
	cache := &stubConcurrencyCacheForTest{waitErr: errors.New("redis error")}
	svc := NewConcurrencyService(cache)

	allowed, err := svc.IncrementAccountWaitCount(context.Background(), 1, 10)
	require.NoError(t, err, "Redis 错误不应传播")
	require.True(t, allowed, "Redis 错误时应 fail-open")
}

func TestIncrementAccountWaitCount_NilCache(t *testing.T) {
	svc := &ConcurrencyService{cache: nil}

	allowed, err := svc.IncrementAccountWaitCount(context.Background(), 1, 10)
	require.NoError(t, err)
	require.True(t, allowed)
}

type keyGenerationCacheForTest struct {
	stubConcurrencyCacheForTest
	mu           sync.Mutex
	slots        map[int64]map[string]bool
	rpm          map[int64]int
	acquireCalls atomic.Int64
	releaseCalls atomic.Int64
	refreshCalls atomic.Int64
	rpmCalls     atomic.Int64
	acquireFn    func(context.Context, int64, int, string) (bool, error)
	releaseFn    func(context.Context, int64, string) error
	refreshFn    func(context.Context, int64, string) (bool, error)
	rpmFn        func(context.Context, int64, int) (KeyRPMResult, error)
}

func (c *keyGenerationCacheForTest) AcquireKeyGenerationSlot(ctx context.Context, id int64, limit int, slotID string) (bool, error) {
	c.acquireCalls.Add(1)
	if c.acquireFn != nil {
		return c.acquireFn(ctx, id, limit, slotID)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.slots == nil {
		c.slots = make(map[int64]map[string]bool)
	}
	if c.slots[id] == nil {
		c.slots[id] = make(map[string]bool)
	}
	if limit > 0 && len(c.slots[id]) >= limit && !c.slots[id][slotID] {
		return false, nil
	}
	c.slots[id][slotID] = true
	return true, nil
}

func (c *keyGenerationCacheForTest) RefreshKeyGenerationSlot(ctx context.Context, id int64, slotID string) (bool, error) {
	c.refreshCalls.Add(1)
	if c.refreshFn != nil {
		return c.refreshFn(ctx, id, slotID)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.slots[id][slotID], nil
}

func (c *keyGenerationCacheForTest) ReleaseKeyGenerationSlot(ctx context.Context, id int64, slotID string) error {
	c.releaseCalls.Add(1)
	if c.releaseFn != nil {
		return c.releaseFn(ctx, id, slotID)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.slots[id], slotID)
	return nil
}

func (c *keyGenerationCacheForTest) AdmitKeyGenerationRPM(ctx context.Context, id int64, limit int) (KeyRPMResult, error) {
	c.rpmCalls.Add(1)
	if c.rpmFn != nil {
		return c.rpmFn(ctx, id, limit)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rpm == nil {
		c.rpm = make(map[int64]int)
	}
	if limit > 0 && c.rpm[id] >= limit {
		return KeyRPMResult{Remaining: 0, RetryAfter: 17 * time.Second}, nil
	}
	c.rpm[id]++
	remaining := -1
	if limit > 0 {
		remaining = limit - c.rpm[id]
	}
	return KeyRPMResult{Allowed: true, Remaining: remaining}, nil
}

func (c *keyGenerationCacheForTest) slotCount(id int64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.slots[id])
}

func TestKeyGenerationAdmission_MissingDependencyAndZeroCompatibility(t *testing.T) {
	for _, svc := range []*ConcurrencyService{nil, NewConcurrencyService(nil), NewConcurrencyService(&stubConcurrencyCacheForTest{})} {
		lease, err := svc.AcquireKeyGeneration(context.Background(), 1, 0, 0, NewKeyGenerationRPMState())
		require.NoError(t, err)
		require.NotNil(t, lease)
		lease.Release()
		require.ErrorIs(t, lease.Context().Err(), context.Canceled)
		for _, limits := range [][2]int{{1, 0}, {0, 1}, {1, 1}} {
			lease, err = svc.AcquireKeyGeneration(context.Background(), 1, limits[0], limits[1], NewKeyGenerationRPMState())
			require.Nil(t, lease)
			require.ErrorIs(t, err, ErrKeyAdmissionUnavailable)
		}
	}
	svc := NewConcurrencyService(&keyGenerationCacheForTest{})
	_, err := svc.AcquireKeyGeneration(context.Background(), 1, 1, 1, nil)
	require.ErrorIs(t, err, ErrKeyAdmissionUnavailable)
	for _, limits := range [][2]int{{-1, 0}, {0, -1}, {2147483648, 0}, {0, 2147483648}} {
		_, err = svc.AcquireKeyGeneration(context.Background(), 1, limits[0], limits[1], NewKeyGenerationRPMState())
		require.ErrorIs(t, err, ErrKeyAdmissionUnavailable)
	}
}

func TestKeyGenerationAdmission_SharedInstancesSlotBeforeRPM(t *testing.T) {
	cache := &keyGenerationCacheForTest{}
	instances := []*ConcurrencyService{NewConcurrencyService(cache), NewConcurrencyService(cache)}
	type outcome struct {
		lease *KeyGenerationLease
		err   error
	}
	results := make(chan outcome, 32)
	start := make(chan struct{})
	for i := 0; i < cap(results); i++ {
		go func(svc *ConcurrencyService) {
			<-start
			lease, err := svc.AcquireKeyGeneration(context.Background(), 11, 3, 100, NewKeyGenerationRPMState())
			results <- outcome{lease, err}
		}(instances[i%len(instances)])
	}
	close(start)
	var leases []*KeyGenerationLease
	for i := 0; i < cap(results); i++ {
		result := <-results
		if result.err != nil {
			require.ErrorIs(t, result.err, ErrKeyConcurrencyLimit)
		} else {
			leases = append(leases, result.lease)
		}
	}
	require.Len(t, leases, 3)
	require.EqualValues(t, 3, cache.rpmCalls.Load(), "concurrency rejections must not consume RPM")
	other, err := instances[1].AcquireKeyGeneration(context.Background(), 12, 1, 1, NewKeyGenerationRPMState())
	require.NoError(t, err)
	other.Release()
	for _, lease := range leases {
		lease.Release()
	}
	require.Zero(t, cache.slotCount(11))
	require.Zero(t, cache.slotCount(12))
}

func TestKeyGenerationAdmission_RPMStateSurvivesAttemptRelease(t *testing.T) {
	cache := &keyGenerationCacheForTest{}
	svc := NewConcurrencyService(cache)
	state := NewKeyGenerationRPMState()
	seen := make(map[string]bool)
	for i := 0; i < 3; i++ {
		lease, err := svc.AcquireKeyGeneration(context.Background(), 21, 1, 1, state)
		require.NoError(t, err)
		require.False(t, seen[lease.slotID], "each attempt owns a distinct slot")
		seen[lease.slotID] = true
		lease.Release()
	}
	require.EqualValues(t, 1, cache.rpmCalls.Load())
	_, err := svc.AcquireKeyGeneration(context.Background(), 21, 1, 1, NewKeyGenerationRPMState())
	require.ErrorIs(t, err, ErrKeyRPMLimit)
	var admissionErr *KeyAdmissionError
	require.ErrorAs(t, err, &admissionErr)
	require.Zero(t, admissionErr.Remaining)
	require.Equal(t, 17*time.Second, admissionErr.RetryAfter)
	require.Zero(t, cache.slotCount(21), "RPM rejection rolls back its new attempt slot")
	_, err = svc.AcquireKeyGeneration(context.Background(), 22, 1, 1, state)
	require.ErrorIs(t, err, ErrKeyAdmissionUnavailable, "logical state cannot be shared by keys")
	require.Zero(t, cache.slotCount(22))
}

func TestKeyGenerationAdmission_RPMUnknownOutcomeIsTerminalForState(t *testing.T) {
	cache := &keyGenerationCacheForTest{rpmFn: func(context.Context, int64, int) (KeyRPMResult, error) {
		return KeyRPMResult{}, context.DeadlineExceeded
	}}
	svc := NewConcurrencyService(cache)
	state := NewKeyGenerationRPMState()
	for i := 0; i < 2; i++ {
		lease, err := svc.AcquireKeyGeneration(context.Background(), 31, 2, 2, state)
		require.Nil(t, lease)
		require.ErrorIs(t, err, ErrKeyAdmissionUnavailable)
		require.Zero(t, cache.slotCount(31))
	}
	require.EqualValues(t, 1, cache.rpmCalls.Load(), "unknown outcome must not trigger another increment")
	require.EqualValues(t, 2, cache.releaseCalls.Load())

	// Fail-open at zero must not turn an unknown result into a successful RPM
	// state if a subsequent attempt receives a constrained configuration.
	zeroState := NewKeyGenerationRPMState()
	lease, err := svc.AcquireKeyGeneration(context.Background(), 32, 0, 0, zeroState)
	require.NoError(t, err)
	lease.Release()
	_, err = svc.AcquireKeyGeneration(context.Background(), 32, 1, 1, zeroState)
	require.ErrorIs(t, err, ErrKeyAdmissionUnavailable)
	require.EqualValues(t, 2, cache.rpmCalls.Load())
}

func TestKeyGenerationAdmission_UnknownSlotOutcomeUsesIndependentCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var acquiredID, releasedID string
	cache := &keyGenerationCacheForTest{
		acquireFn: func(_ context.Context, _ int64, _ int, slotID string) (bool, error) {
			acquiredID = slotID
			cancel()
			return false, context.DeadlineExceeded
		},
		releaseFn: func(cleanupCtx context.Context, _ int64, slotID string) error {
			require.NoError(t, cleanupCtx.Err())
			_, hasDeadline := cleanupCtx.Deadline()
			require.True(t, hasDeadline)
			releasedID = slotID
			return nil
		},
	}
	lease, err := NewConcurrencyService(cache).AcquireKeyGeneration(ctx, 41, 1, 0, NewKeyGenerationRPMState())
	require.Nil(t, lease)
	require.ErrorIs(t, err, context.Canceled)
	require.NotEmpty(t, acquiredID)
	require.Equal(t, acquiredID, releasedID)
	require.EqualValues(t, 1, cache.releaseCalls.Load())
	require.Zero(t, cache.rpmCalls.Load())
}

func TestKeyGenerationAdmission_ParentCancellationKeepsCancellationClassification(t *testing.T) {
	for _, stage := range []string{"after-slot", "during-rpm", "rpm-success"} {
		for _, strict := range []bool{true, false} {
			t.Run(stage+"/strict="+strconv.FormatBool(strict), func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				entered, unblock := make(chan struct{}), make(chan struct{})
				cache := &keyGenerationCacheForTest{}
				var acquiredID, releasedID string
				if stage == "after-slot" {
					cache.acquireFn = func(commandCtx context.Context, _ int64, _ int, slotID string) (bool, error) {
						acquiredID = slotID
						close(entered)
						<-commandCtx.Done()
						return true, nil
					}
					cache.releaseFn = func(_ context.Context, _ int64, slotID string) error {
						releasedID = slotID
						return nil
					}
				} else {
					cache.rpmFn = func(commandCtx context.Context, _ int64, _ int) (KeyRPMResult, error) {
						close(entered)
						if stage == "during-rpm" {
							<-commandCtx.Done()
							return KeyRPMResult{}, commandCtx.Err()
						}
						<-unblock
						return KeyRPMResult{Allowed: true}, nil
					}
				}
				type outcome struct {
					lease *KeyGenerationLease
					err   error
				}
				done := make(chan outcome, 1)
				limit := 0
				if strict {
					limit = 1
				}
				go func() {
					lease, err := NewConcurrencyService(cache).AcquireKeyGeneration(ctx, 42, limit, limit, NewKeyGenerationRPMState())
					done <- outcome{lease, err}
				}()
				<-entered
				cancel()
				close(unblock)
				select {
				case result := <-done:
					require.Nil(t, result.lease)
					require.ErrorIs(t, result.err, context.Canceled)
					require.NotErrorIs(t, result.err, ErrKeyAdmissionUnavailable)
				case <-time.After(time.Second):
					t.Fatal("parent cancellation did not stop generation admission")
				}
				require.EqualValues(t, 1, cache.releaseCalls.Load())
				require.Zero(t, cache.slotCount(42))
				if stage == "after-slot" {
					require.NotEmpty(t, acquiredID)
					require.Equal(t, acquiredID, releasedID)
					require.Zero(t, cache.rpmCalls.Load())
				} else {
					require.EqualValues(t, 1, cache.rpmCalls.Load())
				}
			})
		}
	}
}

func TestKeyGenerationRPMState_ConcurrentWaitRespectsCancellation(t *testing.T) {
	entered, unblock := make(chan struct{}), make(chan struct{})
	cache := &keyGenerationCacheForTest{rpmFn: func(context.Context, int64, int) (KeyRPMResult, error) {
		close(entered)
		<-unblock
		return KeyRPMResult{Allowed: true}, nil
	}}
	state := NewKeyGenerationRPMState()
	firstDone := make(chan error, 1)
	go func() {
		_, err := state.admit(context.Background(), cache, 51, 2)
		firstDone <- err
	}()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	secondDone := make(chan error, 1)
	go func() {
		_, err := state.admit(ctx, cache, 51, 2)
		secondDone <- err
	}()
	cancel()
	select {
	case err := <-secondDone:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("RPM state waiter ignored cancellation")
	}
	close(unblock)
	require.NoError(t, <-firstDone)
	require.EqualValues(t, 1, cache.rpmCalls.Load())
}

func TestKeyGenerationAdmission_ConcurrentStateChargesOnce(t *testing.T) {
	cache := &keyGenerationCacheForTest{}
	svc := NewConcurrencyService(cache)
	state := NewKeyGenerationRPMState()
	type outcome struct {
		lease *KeyGenerationLease
		err   error
	}
	results := make(chan outcome, 16)
	for i := 0; i < cap(results); i++ {
		go func() {
			lease, err := svc.AcquireKeyGeneration(context.Background(), 52, 0, 1, state)
			results <- outcome{lease, err}
		}()
	}
	var leases []*KeyGenerationLease
	for i := 0; i < cap(results); i++ {
		result := <-results
		require.NoError(t, result.err)
		leases = append(leases, result.lease)
	}
	require.EqualValues(t, 1, cache.rpmCalls.Load())
	require.Equal(t, cap(results), cache.slotCount(52), "each live attempt owns an independent slot at unlimited concurrency")
	for _, lease := range leases {
		lease.Release()
	}
	require.Zero(t, cache.slotCount(52))
}

func testKeyGenerationLease(parent context.Context, cache KeyGenerationAdmissionCache, strict bool, confirmedAt time.Time, ticks <-chan time.Time) *KeyGenerationLease {
	ctx, cancel := context.WithCancelCause(parent)
	lease := &KeyGenerationLease{ctx: ctx, cancel: cancel, cache: cache, apiKeyID: 61, slotID: "controlled-slot", strict: strict, confirmedAt: confirmedAt, refreshDone: make(chan struct{})}
	go lease.maintain(ticks)
	context.AfterFunc(ctx, lease.Release)
	return lease
}

func TestKeyGenerationLease_OwnershipLossCancelsRealContext(t *testing.T) {
	for _, strict := range []bool{true, false} {
		t.Run(strconv.FormatBool(strict), func(t *testing.T) {
			refreshed := make(chan struct{})
			cache := &keyGenerationCacheForTest{refreshFn: func(context.Context, int64, string) (bool, error) {
				close(refreshed)
				return false, nil
			}}
			ticks := make(chan time.Time, 1)
			lease := testKeyGenerationLease(context.Background(), cache, strict, time.Now(), ticks)
			ticks <- time.Now()
			<-refreshed
			if strict {
				select {
				case <-lease.Context().Done():
					require.ErrorIs(t, context.Cause(lease.Context()), ErrKeyAdmissionUnavailable)
				case <-time.After(time.Second):
					t.Fatal("lost generation slot did not cancel execution context")
				}
			} else {
				require.NoError(t, lease.Context().Err())
			}
			lease.Release()
			require.EqualValues(t, 1, cache.refreshCalls.Load())
			require.EqualValues(t, 1, cache.releaseCalls.Load())
		})
	}
}

func TestKeyGenerationLease_RenewalDeadlineCancelsBeforeExpiry(t *testing.T) {
	cache := &keyGenerationCacheForTest{}
	lease := testKeyGenerationLease(context.Background(), cache, true, time.Now().Add(-KeyGenerationLeaseTTL), nil)
	select {
	case <-lease.Context().Done():
		require.ErrorIs(t, context.Cause(lease.Context()), ErrKeyAdmissionUnavailable)
	case <-time.After(time.Second):
		t.Fatal("unconfirmed lease outlived its renewal deadline")
	}
	lease.Release()
	require.EqualValues(t, 1, cache.releaseCalls.Load())
}

func TestKeyGenerationLease_CancelReleaseAndRefreshRace(t *testing.T) {
	entered, unblock := make(chan struct{}), make(chan struct{})
	cache := &keyGenerationCacheForTest{refreshFn: func(context.Context, int64, string) (bool, error) {
		close(entered)
		<-unblock
		return true, nil
	}}
	parent, cancel := context.WithCancel(context.Background())
	ticks := make(chan time.Time, 2)
	lease := testKeyGenerationLease(parent, cache, true, time.Now(), ticks)
	ticks <- time.Now()
	<-entered
	var wait sync.WaitGroup
	for i := 0; i < 16; i++ {
		wait.Add(1)
		go func() { defer wait.Done(); lease.Release() }()
	}
	cancel()
	<-lease.Context().Done()
	require.Zero(t, cache.releaseCalls.Load(), "cleanup must join an in-flight refresh")
	close(unblock)
	wait.Wait()
	require.EqualValues(t, 1, cache.releaseCalls.Load())
	select {
	case <-lease.refreshDone:
	default:
		t.Fatal("heartbeat remained alive after release")
	}
	ticks <- time.Now()
	require.EqualValues(t, 1, cache.refreshCalls.Load())
}
