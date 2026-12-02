package service

import (
	"context"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type fakeKiroAccountFlowAdmission struct {
	token string
	until time.Time
}

type fakeKiroAccountFlowStore struct {
	mu               sync.Mutex
	queues           map[string][]string
	gates            map[int64]time.Time
	admissions       map[string]fakeKiroAccountFlowAdmission
	now              func() time.Time
	queueLengthHook  func(string)
	queueLengthCalls int
	queueLengthErr   error
	enqueueCalls     int
	positionCalls    int
	positionErr      error
	removeCalls      int
	admissionBlocked chan string
}

func newFakeKiroAccountFlowStore() *fakeKiroAccountFlowStore {
	return &fakeKiroAccountFlowStore{
		queues:     make(map[string][]string),
		gates:      make(map[int64]time.Time),
		admissions: make(map[string]fakeKiroAccountFlowAdmission),
		now:        time.Now,
	}
}

func (s *fakeKiroAccountFlowStore) TryAcquireAdmission(_ context.Context, poolHash, token string, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if admission, ok := s.admissions[poolHash]; ok && now.Before(admission.until) {
		if s.admissionBlocked != nil {
			select {
			case s.admissionBlocked <- poolHash:
			default:
			}
		}
		return false, nil
	}
	s.admissions[poolHash] = fakeKiroAccountFlowAdmission{token: token, until: now.Add(ttl)}
	return true, nil
}

func (s *fakeKiroAccountFlowStore) ReleaseAdmission(_ context.Context, poolHash, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if admission, ok := s.admissions[poolHash]; ok && admission.token == token {
		delete(s.admissions, poolHash)
	}
	return nil
}

func (s *fakeKiroAccountFlowStore) QueueLength(_ context.Context, poolHash string) (int, error) {
	if s.queueLengthHook != nil {
		s.queueLengthHook(poolHash)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queueLengthCalls++
	if s.queueLengthErr != nil {
		return 0, s.queueLengthErr
	}
	return len(s.queues[poolHash]), nil
}

func (s *fakeKiroAccountFlowStore) EnqueueIfNotFull(_ context.Context, poolHash, token string, maxSize int, _ time.Duration) (bool, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enqueueCalls++
	q := s.queues[poolHash]
	if maxSize <= 0 || len(q) >= maxSize {
		return false, len(q), nil
	}
	for _, existing := range q {
		if existing == token {
			return true, len(q), nil
		}
	}
	s.queues[poolHash] = append(q, token)
	return true, len(s.queues[poolHash]), nil
}

func (s *fakeKiroAccountFlowStore) Position(_ context.Context, poolHash, token string) (int, int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.positionCalls++
	q := s.queues[poolHash]
	if s.positionErr != nil {
		return 0, len(q), false, s.positionErr
	}
	for i, existing := range q {
		if existing == token {
			return i, len(q), i == 0, nil
		}
	}
	return 0, len(q), false, ErrKiroAccountFlowTokenNotFound
}

func (s *fakeKiroAccountFlowStore) Remove(_ context.Context, poolHash, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeCalls++
	q := s.queues[poolHash]
	for i, existing := range q {
		if existing == token {
			s.queues[poolHash] = append(q[:i], q[i+1:]...)
			return nil
		}
	}
	return nil
}

func (s *fakeKiroAccountFlowStore) PopHeadIfToken(_ context.Context, poolHash, token string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.queues[poolHash]
	if len(q) == 0 || q[0] != token {
		return false, nil
	}
	s.queues[poolHash] = q[1:]
	return true, nil
}

func (s *fakeKiroAccountFlowStore) TryStartGate(_ context.Context, accountID int64, interval time.Duration) (bool, error) {
	if interval <= 0 {
		return true, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if until, ok := s.gates[accountID]; ok && now.Before(until) {
		return false, nil
	}
	s.gates[accountID] = now.Add(interval)
	return true, nil
}

func (s *fakeKiroAccountFlowStore) queueLength(poolHash string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queues[poolHash])
}

func (s *fakeKiroAccountFlowStore) removeCallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.removeCalls
}

func (s *fakeKiroAccountFlowStore) queueCallCounts() (queueLength, enqueue, position int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queueLengthCalls, s.enqueueCalls, s.positionCalls
}

type fakeFlowConcurrencyCache struct {
	mu       sync.Mutex
	active   map[int64]int
	releases []int64
}

func newFakeFlowConcurrencyService() (*ConcurrencyService, *fakeFlowConcurrencyCache) {
	cache := &fakeFlowConcurrencyCache{active: make(map[int64]int)}
	return NewConcurrencyService(cache), cache
}

func (c *fakeFlowConcurrencyCache) AcquireAccountSlot(_ context.Context, accountID int64, maxConcurrency int, _ string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if maxConcurrency > 0 && c.active[accountID] >= maxConcurrency {
		return false, nil
	}
	c.active[accountID]++
	return true, nil
}

func (c *fakeFlowConcurrencyCache) ReleaseAccountSlot(_ context.Context, accountID int64, _ string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active[accountID] > 0 {
		c.active[accountID]--
	}
	c.releases = append(c.releases, accountID)
	return nil
}

func (c *fakeFlowConcurrencyCache) GetAccountConcurrency(_ context.Context, accountID int64) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active[accountID], nil
}

func (c *fakeFlowConcurrencyCache) GetAccountConcurrencyBatch(_ context.Context, accountIDs []int64) (map[int64]int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[int64]int, len(accountIDs))
	for _, id := range accountIDs {
		out[id] = c.active[id]
	}
	return out, nil
}

func (c *fakeFlowConcurrencyCache) IncrementAccountWaitCount(context.Context, int64, int) (bool, error) {
	return true, nil
}
func (c *fakeFlowConcurrencyCache) DecrementAccountWaitCount(context.Context, int64) error {
	return nil
}
func (c *fakeFlowConcurrencyCache) GetAccountWaitingCount(context.Context, int64) (int, error) {
	return 0, nil
}
func (c *fakeFlowConcurrencyCache) AcquireUserSlot(context.Context, int64, int, string) (bool, error) {
	return true, nil
}
func (c *fakeFlowConcurrencyCache) ReleaseUserSlot(context.Context, int64, string) error { return nil }
func (c *fakeFlowConcurrencyCache) GetUserConcurrency(context.Context, int64) (int, error) {
	return 0, nil
}
func (c *fakeFlowConcurrencyCache) IncrementWaitCount(context.Context, int64, int) (bool, error) {
	return true, nil
}
func (c *fakeFlowConcurrencyCache) DecrementWaitCount(context.Context, int64) error { return nil }
func (c *fakeFlowConcurrencyCache) GetAccountsLoadBatch(context.Context, []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error) {
	return map[int64]*AccountLoadInfo{}, nil
}
func (c *fakeFlowConcurrencyCache) GetUsersLoadBatch(context.Context, []UserWithConcurrency) (map[int64]*UserLoadInfo, error) {
	return map[int64]*UserLoadInfo{}, nil
}
func (c *fakeFlowConcurrencyCache) CleanupExpiredActiveAccountSlots(context.Context) error {
	return nil
}
func (c *fakeFlowConcurrencyCache) CleanupExpiredAccountSlots(context.Context, int64) error {
	return nil
}
func (c *fakeFlowConcurrencyCache) CleanupExpiredAccountSlotKeys(context.Context) error {
	return nil
}
func (c *fakeFlowConcurrencyCache) CleanupStaleProcessSlots(context.Context, string) error {
	return nil
}

func testKiroFlowLimiter(store KiroAccountFlowStore, concurrency *ConcurrencyService, opts KiroAccountFlowLimiterOptions) *KiroAccountFlowLimiter {
	limiter := NewKiroAccountFlowLimiter(store, concurrency)
	limiter.SetOptions(opts)
	return limiter
}

func testKiroAccounts(ids ...int64) []*Account {
	accounts := make([]*Account, 0, len(ids))
	for _, id := range ids {
		accounts = append(accounts, &Account{ID: id, Concurrency: 1})
	}
	return accounts
}

func defaultFlowOptions() KiroAccountFlowLimiterOptions {
	return KiroAccountFlowLimiterOptions{
		AccountRequestInterval: 0,
		AccountQueueTimeout:    200 * time.Millisecond,
		AccountQueueMaxSize:    32,
		PollInterval:           time.Millisecond,
	}
}

func TestKiroAccountFlowLimiter_NoWaitAllowsImmediateAcquire(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	limiter := testKiroFlowLimiter(store, concurrency, defaultFlowOptions())
	accounts := testKiroAccounts(1000)

	result, err := limiter.Acquire(context.Background(), KiroAccountFlowAcquireRequest{
		PoolHash: "pool-no-wait-immediate",
		Accounts: accounts,
		NoWait:   true,
	})

	require.NoError(t, err)
	require.NotNil(t, result)
	queueLengthCalls, enqueueCalls, positionCalls := store.queueCallCounts()
	require.Equal(t, 1, queueLengthCalls)
	require.Zero(t, enqueueCalls)
	require.Zero(t, positionCalls)
	result.Release()
}

func TestKiroAccountFlowLimiter_NoWaitReturnsImmediatelyWhenAccountFull(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, cache := newFakeFlowConcurrencyService()
	accounts := testKiroAccounts(1001)
	cache.active[accounts[0].ID] = accounts[0].Concurrency
	opts := defaultFlowOptions()
	opts.AccountQueueTimeout = time.Second
	limiter := testKiroFlowLimiter(store, concurrency, opts)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	result, err := limiter.Acquire(ctx, KiroAccountFlowAcquireRequest{
		PoolHash: "pool-no-wait-full",
		Accounts: accounts,
		NoWait:   true,
	})

	require.NoError(t, err)
	require.Nil(t, result)
	require.NoError(t, ctx.Err(), "no-wait path must return before its context expires")
	queueLengthCalls, enqueueCalls, positionCalls := store.queueCallCounts()
	require.Equal(t, 1, queueLengthCalls)
	require.Zero(t, enqueueCalls)
	require.Zero(t, positionCalls)
	require.Zero(t, store.queueLength("pool-no-wait-full"))
}

func TestKiroAccountFlowLimiter_DeduplicatesQueueUpdatesWithinAcquire(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	opts := defaultFlowOptions()
	opts.PollInterval = time.Millisecond
	opts.AccountQueueTimeout = time.Second
	limiter := testKiroFlowLimiter(store, concurrency, opts)
	accounts := testKiroAccounts(1001)
	poolHash := "pool-dedupe"

	first := acquireFlow(t, limiter, poolHash, accounts)

	var mu sync.Mutex
	updates := make([]KiroAccountFlowQueueUpdate, 0)
	type acquireResult struct {
		res *KiroAccountFlowAcquireResult
		err error
	}
	done := make(chan acquireResult, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		res, err := limiter.Acquire(ctx, KiroAccountFlowAcquireRequest{
			PoolHash: poolHash,
			Accounts: accounts,
			OnQueueUpdate: func(update KiroAccountFlowQueueUpdate) {
				mu.Lock()
				updates = append(updates, update)
				mu.Unlock()
			},
		})
		done <- acquireResult{res: res, err: err}
	}()

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(updates) == 1
	}, time.Second, time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	snapshot := append([]KiroAccountFlowQueueUpdate(nil), updates...)
	mu.Unlock()
	require.Len(t, snapshot, 1, "unchanged waiting/head/busy states should not emit every poll")
	require.Equal(t, KiroAccountFlowQueueReasonWaiting, snapshot[0].Reason)
	require.Equal(t, 0, snapshot[0].PositionAhead)

	first.Release()
	select {
	case result := <-done:
		require.NoError(t, result.err)
		require.NotNil(t, result.res)
		result.res.Release()
	case <-time.After(time.Second):
		t.Fatal("queued acquire did not complete")
	}

	mu.Lock()
	snapshot = append([]KiroAccountFlowQueueUpdate(nil), updates...)
	mu.Unlock()
	require.Len(t, snapshot, 2)
	require.Equal(t, KiroAccountFlowQueueReasonAcquired, snapshot[1].Reason)
}

func TestKiroAccountFlowLimiter_EmitsWhenQueuePositionChanges(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	opts := defaultFlowOptions()
	opts.PollInterval = time.Millisecond
	opts.AccountQueueTimeout = time.Second
	limiter := testKiroFlowLimiter(store, concurrency, opts)
	accounts := testKiroAccounts(1002)
	poolHash := "pool-position-change"

	first := acquireFlow(t, limiter, poolHash, accounts)

	type acquireResult struct {
		res *KiroAccountFlowAcquireResult
		err error
	}
	secondDone := make(chan acquireResult, 1)
	go func() {
		res, err := limiter.Acquire(context.Background(), KiroAccountFlowAcquireRequest{PoolHash: poolHash, Accounts: accounts})
		secondDone <- acquireResult{res: res, err: err}
	}()
	require.Eventually(t, func() bool { return store.queueLength(poolHash) == 1 }, time.Second, time.Millisecond)

	var mu sync.Mutex
	thirdUpdates := make([]KiroAccountFlowQueueUpdate, 0)
	thirdDone := make(chan acquireResult, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		res, err := limiter.Acquire(ctx, KiroAccountFlowAcquireRequest{
			PoolHash: poolHash,
			Accounts: accounts,
			OnQueueUpdate: func(update KiroAccountFlowQueueUpdate) {
				mu.Lock()
				thirdUpdates = append(thirdUpdates, update)
				mu.Unlock()
			},
		})
		thirdDone <- acquireResult{res: res, err: err}
	}()
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(thirdUpdates) > 0 && thirdUpdates[0].PositionAhead == 1
	}, time.Second, time.Millisecond)

	first.Release()
	var second acquireResult
	select {
	case second = <-secondDone:
		require.NoError(t, second.err)
		require.NotNil(t, second.res)
	case <-time.After(time.Second):
		t.Fatal("second acquire did not complete")
	}

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, update := range thirdUpdates {
			if update.Reason != KiroAccountFlowQueueReasonAcquired && update.PositionAhead == 0 {
				return true
			}
		}
		return false
	}, time.Second, time.Millisecond)

	second.res.Release()
	select {
	case third := <-thirdDone:
		require.NoError(t, third.err)
		require.NotNil(t, third.res)
		third.res.Release()
	case <-time.After(time.Second):
		t.Fatal("third acquire did not complete")
	}
}

func acquireFlow(t *testing.T, limiter *KiroAccountFlowLimiter, poolHash string, accounts []*Account) *KiroAccountFlowAcquireResult {
	t.Helper()
	res, err := limiter.Acquire(context.Background(), KiroAccountFlowAcquireRequest{PoolHash: poolHash, Accounts: accounts})
	require.NoError(t, err)
	require.NotNil(t, res)
	require.NotNil(t, res.Account)
	require.NotNil(t, res.Release)
	return res
}

func TestKiroAccountFlowLimiter_ConcurrentRequestsUseAccountsThenFIFO(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	limiter := testKiroFlowLimiter(store, concurrency, defaultFlowOptions())
	accounts := testKiroAccounts(1, 2, 3)
	poolHash := "pool-fifo"

	first := make([]*KiroAccountFlowAcquireResult, 0, 3)
	for i := 0; i < 3; i++ {
		first = append(first, acquireFlow(t, limiter, poolHash, accounts))
	}
	firstIDs := []int64{first[0].Account.ID, first[1].Account.ID, first[2].Account.ID}
	sort.Slice(firstIDs, func(i, j int) bool { return firstIDs[i] < firstIDs[j] })
	require.Equal(t, []int64{1, 2, 3}, firstIDs)

	const queued = 5
	type got struct {
		idx       int
		accountID int64
		release   func()
		err       error
	}
	gotCh := make(chan got, queued)
	updateErrCh := make(chan KiroAccountFlowQueueUpdate, queued)
	for i := 0; i < queued; i++ {
		i := i
		go func() {
			res, err := limiter.Acquire(context.Background(), KiroAccountFlowAcquireRequest{
				PoolHash: poolHash,
				Accounts: accounts,
				OnQueueUpdate: func(update KiroAccountFlowQueueUpdate) {
					if update.Reason == KiroAccountFlowQueueReasonWaiting && update.QueueLength < 1 {
						select {
						case updateErrCh <- update:
						default:
						}
					}
				},
			})
			if err != nil {
				gotCh <- got{idx: i, err: err}
				return
			}
			gotCh <- got{idx: i, accountID: res.Account.ID, release: res.Release}
		}()
		require.Eventually(t, func() bool { return store.queueLength(poolHash) == i+1 }, time.Second, 5*time.Millisecond)
	}

	for i := 0; i < queued; i++ {
		first[i%len(first)].Release()
		var result got
		select {
		case result = <-gotCh:
		case <-time.After(time.Second):
			t.Fatal("queued request did not acquire after slot release")
		}
		require.NoError(t, result.err)
		require.Equal(t, i, result.idx, "queued requests must leave in FIFO order")
		require.Contains(t, []int64{1, 2, 3}, result.accountID)
		first[i%len(first)] = &KiroAccountFlowAcquireResult{Account: &Account{ID: result.accountID, Concurrency: 1}, Release: result.release}
	}
	for _, res := range first {
		res.Release()
	}
	select {
	case update := <-updateErrCh:
		require.GreaterOrEqual(t, update.QueueLength, 1)
	default:
	}
}

func TestKiroAccountFlowLimiter_AdmissionLockPreventsDirectAcquireBypass(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	opts := defaultFlowOptions()
	opts.PollInterval = 5 * time.Millisecond
	limiter := testKiroFlowLimiter(store, concurrency, opts)
	accounts := testKiroAccounts(4)
	poolHash := "pool-admission"

	first := acquireFlow(t, limiter, poolHash, accounts)
	enteredAdmission := make(chan struct{})
	releaseEarlyAdmission := make(chan struct{})
	blockedByAdmission := make(chan string, 1)
	var once sync.Once
	store.admissionBlocked = blockedByAdmission
	store.queueLengthHook = func(pool string) {
		if pool != poolHash {
			return
		}
		once.Do(func() {
			close(enteredAdmission)
			<-releaseEarlyAdmission
		})
	}

	type result struct {
		res *KiroAccountFlowAcquireResult
		err error
	}
	earlyCh := make(chan result, 1)
	lateCh := make(chan result, 1)
	go func() {
		res, err := limiter.Acquire(context.Background(), KiroAccountFlowAcquireRequest{PoolHash: poolHash, Accounts: accounts})
		earlyCh <- result{res: res, err: err}
	}()

	select {
	case <-enteredAdmission:
	case <-time.After(time.Second):
		t.Fatal("early request did not enter admission section")
	}
	first.Release()

	go func() {
		res, err := limiter.Acquire(context.Background(), KiroAccountFlowAcquireRequest{PoolHash: poolHash, Accounts: accounts})
		lateCh <- result{res: res, err: err}
	}()
	select {
	case blockedPool := <-blockedByAdmission:
		require.Equal(t, poolHash, blockedPool)
	case <-time.After(time.Second):
		t.Fatal("late request did not wait on admission lock")
	}
	close(releaseEarlyAdmission)

	var early result
	select {
	case early = <-earlyCh:
	case <-time.After(time.Second):
		t.Fatal("early request did not acquire after admission release")
	}
	require.NoError(t, early.err)
	require.NotNil(t, early.res)
	require.Equal(t, int64(4), early.res.Account.ID)
	early.res.Release()

	var late result
	select {
	case late = <-lateCh:
	case <-time.After(time.Second):
		t.Fatal("late request did not acquire after early release")
	}
	require.NoError(t, late.err)
	require.NotNil(t, late.res)
	late.res.Release()
}

func TestKiroAccountFlowLimiter_WaitsForIntervalWhenRequestShorterThanInterval(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	opts := defaultFlowOptions()
	opts.AccountRequestInterval = 30 * time.Millisecond
	limiter := testKiroFlowLimiter(store, concurrency, opts)
	accounts := testKiroAccounts(10)
	poolHash := "pool-cooldown-short"

	first := acquireFlow(t, limiter, poolHash, accounts)
	start := time.Now()
	first.Release()
	second := acquireFlow(t, limiter, poolHash, accounts)
	elapsed := time.Since(start)
	defer second.Release()

	require.GreaterOrEqual(t, elapsed, 25*time.Millisecond)
}

func TestKiroAccountFlowLimiter_DoesNotWaitExtraWhenRequestLongerThanInterval(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	now := time.Now()
	store.now = func() time.Time { return now }
	concurrency, _ := newFakeFlowConcurrencyService()
	opts := defaultFlowOptions()
	opts.AccountRequestInterval = 20 * time.Millisecond
	limiter := testKiroFlowLimiter(store, concurrency, opts)
	accounts := testKiroAccounts(11)
	poolHash := "pool-cooldown-long"

	first := acquireFlow(t, limiter, poolHash, accounts)
	now = now.Add(30 * time.Millisecond)
	first.Release()
	start := time.Now()
	second := acquireFlow(t, limiter, poolHash, accounts)
	defer second.Release()

	require.Less(t, time.Since(start), 15*time.Millisecond)
}

func TestKiroAccountFlowLimiter_QueueTooLongFailsImmediately(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	opts := defaultFlowOptions()
	opts.AccountQueueMaxSize = 1
	limiter := testKiroFlowLimiter(store, concurrency, opts)
	accounts := testKiroAccounts(20)
	poolHash := "pool-full"

	first := acquireFlow(t, limiter, poolHash, accounts)
	defer first.Release()

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	started := make(chan error, 1)
	go func() {
		_, err := limiter.Acquire(ctx1, KiroAccountFlowAcquireRequest{PoolHash: poolHash, Accounts: accounts})
		started <- err
	}()
	require.Eventually(t, func() bool { return store.queueLength(poolHash) == 1 }, time.Second, 5*time.Millisecond)

	updateCount := 0
	fullCtx := WithQueueNotifier(context.Background(), func(context.Context, QueueUpdate) {
		updateCount++
	})
	_, err := limiter.Acquire(fullCtx, KiroAccountFlowAcquireRequest{
		PoolHash: poolHash,
		Accounts: accounts,
		OnQueueUpdate: func(KiroAccountFlowQueueUpdate) {
			updateCount++
		},
	})
	require.ErrorIs(t, err, ErrKiroAccountQueueTooLong)
	require.Zero(t, updateCount, "queue-full rejection must not emit intermediate queue events")

	cancel1()
	require.Error(t, <-started)
}

func TestKiroAccountFlowLimiter_ContextQueueNotifierReportsPositionChangesAndClear(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	opts := defaultFlowOptions()
	opts.PollInterval = 5 * time.Millisecond
	limiter := testKiroFlowLimiter(store, concurrency, opts)
	accounts := testKiroAccounts(21)
	poolHash := "pool-notifier-position"

	first := acquireFlow(t, limiter, poolHash, accounts)

	type acquireResult struct {
		res *KiroAccountFlowAcquireResult
		err error
	}
	secondCh := make(chan acquireResult, 1)
	go func() {
		res, err := limiter.Acquire(context.Background(), KiroAccountFlowAcquireRequest{PoolHash: poolHash, Accounts: accounts})
		secondCh <- acquireResult{res: res, err: err}
	}()
	require.Eventually(t, func() bool { return store.queueLength(poolHash) == 1 }, time.Second, 5*time.Millisecond)

	updates := make(chan QueueUpdate, 32)
	thirdCtx := WithQueueNotifier(context.Background(), func(_ context.Context, update QueueUpdate) {
		updates <- update
	})
	thirdCh := make(chan acquireResult, 1)
	go func() {
		res, err := limiter.Acquire(thirdCtx, KiroAccountFlowAcquireRequest{PoolHash: poolHash, Accounts: accounts})
		thirdCh <- acquireResult{res: res, err: err}
	}()

	require.Eventually(t, func() bool {
		return queueUpdatesContainPosition(updates, 1)
	}, time.Second, 5*time.Millisecond, "third queued request should initially report one request ahead")

	first.Release()
	var second acquireResult
	select {
	case second = <-secondCh:
	case <-time.After(time.Second):
		t.Fatal("second queued request did not acquire")
	}
	require.NoError(t, second.err)
	require.NotNil(t, second.res)

	require.Eventually(t, func() bool {
		return queueUpdatesContainPosition(updates, 0)
	}, time.Second, 5*time.Millisecond, "third queued request should report position change to queue head")

	second.res.Release()
	var third acquireResult
	select {
	case third = <-thirdCh:
	case <-time.After(time.Second):
		t.Fatal("third queued request did not acquire")
	}
	require.NoError(t, third.err)
	require.NotNil(t, third.res)
	third.res.Release()

	require.Eventually(t, func() bool {
		return queueUpdatesContainReason(updates, QueueUpdateReasonAcquired)
	}, time.Second, 5*time.Millisecond, "acquired queued request should clear queue message")
}

func queueUpdatesContainPosition(ch <-chan QueueUpdate, positionAhead int) bool {
	for {
		select {
		case update := <-ch:
			if update.PositionAhead == positionAhead {
				return true
			}
		default:
			return false
		}
	}
}

func queueUpdatesContainReason(ch <-chan QueueUpdate, reason string) bool {
	for {
		select {
		case update := <-ch:
			if update.Reason == reason {
				return true
			}
		default:
			return false
		}
	}
}

func TestKiroAccountFlowLimiter_QueueTimeoutFailsAndCleansToken(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	opts := defaultFlowOptions()
	opts.AccountQueueTimeout = 25 * time.Millisecond
	opts.PollInterval = 5 * time.Millisecond
	limiter := testKiroFlowLimiter(store, concurrency, opts)
	accounts := testKiroAccounts(30)
	poolHash := "pool-timeout"

	first := acquireFlow(t, limiter, poolHash, accounts)
	defer first.Release()

	_, err := limiter.Acquire(context.Background(), KiroAccountFlowAcquireRequest{PoolHash: poolHash, Accounts: accounts})
	require.ErrorIs(t, err, ErrKiroAccountQueueTimeout)
	require.Eventually(t, func() bool { return store.queueLength(poolHash) == 0 }, time.Second, 5*time.Millisecond)
}

func TestKiroAccountFlowLimiter_ParentDeadlineIsNotRewrittenAsQueueTimeout(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	opts := defaultFlowOptions()
	opts.AccountQueueTimeout = time.Second
	opts.PollInterval = 5 * time.Millisecond
	limiter := testKiroFlowLimiter(store, concurrency, opts)
	accounts := testKiroAccounts(31)
	poolHash := "pool-parent-timeout"

	first := acquireFlow(t, limiter, poolHash, accounts)
	defer first.Release()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	_, err := limiter.Acquire(ctx, KiroAccountFlowAcquireRequest{PoolHash: poolHash, Accounts: accounts})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.False(t, errors.Is(err, ErrKiroAccountQueueTimeout))
	require.Eventually(t, func() bool { return store.queueLength(poolHash) == 0 }, time.Second, 5*time.Millisecond)
}

func TestKiroAccountFlowLimiter_StorePositionErrorIsReturnedAndCleansToken(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	opts := defaultFlowOptions()
	opts.PollInterval = 5 * time.Millisecond
	limiter := testKiroFlowLimiter(store, concurrency, opts)
	accounts := testKiroAccounts(35)
	poolHash := "pool-position-error"

	first := acquireFlow(t, limiter, poolHash, accounts)
	defer first.Release()

	storeErr := errors.New("redis position unavailable")
	store.positionErr = storeErr
	_, err := limiter.Acquire(context.Background(), KiroAccountFlowAcquireRequest{PoolHash: poolHash, Accounts: accounts})
	require.ErrorIs(t, err, storeErr)
	require.Contains(t, err.Error(), "kiro account flow position failed")
	require.Eventually(t, func() bool { return store.queueLength(poolHash) == 0 }, time.Second, 5*time.Millisecond)
	require.GreaterOrEqual(t, store.removeCallCount(), 1)
}

func TestKiroAccountFlowLimiter_ZeroQueueMaxSizeDisablesQueueing(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	opts := defaultFlowOptions()
	opts.AccountQueueMaxSize = 0
	limiter := testKiroFlowLimiter(store, concurrency, opts)
	accounts := testKiroAccounts(40)
	poolHash := "pool-no-queue"

	first := acquireFlow(t, limiter, poolHash, accounts)
	defer first.Release()

	_, err := limiter.Acquire(context.Background(), KiroAccountFlowAcquireRequest{PoolHash: poolHash, Accounts: accounts})
	require.ErrorIs(t, err, ErrKiroAccountQueueTooLong)
	require.Equal(t, 0, store.queueLength(poolHash))
}

func TestKiroAccountFlowLimiter_PerRequestOptionsOverrideDefaultSnapshot(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	defaultOpts := defaultFlowOptions()
	defaultOpts.AccountQueueMaxSize = 0
	limiter := testKiroFlowLimiter(store, concurrency, defaultOpts)
	accounts := testKiroAccounts(45)
	poolHash := "pool-per-request-options"

	first := acquireFlow(t, limiter, poolHash, accounts)
	defer first.Release()

	requestOpts := defaultFlowOptions()
	requestOpts.AccountQueueMaxSize = 1
	requestOpts.AccountQueueTimeout = 25 * time.Millisecond
	requestOpts.PollInterval = 5 * time.Millisecond
	_, err := limiter.Acquire(context.Background(), KiroAccountFlowAcquireRequest{PoolHash: poolHash, Accounts: accounts, Options: requestOpts})
	require.ErrorIs(t, err, ErrKiroAccountQueueTimeout)
	require.Eventually(t, func() bool { return store.queueLength(poolHash) == 0 }, time.Second, 5*time.Millisecond)
}

func TestKiroAccountFlowLimiter_SetOptionsConcurrentWithAcquireNoRace(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	limiter := testKiroFlowLimiter(store, concurrency, defaultFlowOptions())
	accounts := testKiroAccounts(46)
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-done:
				return
			default:
				opts := defaultFlowOptions()
				opts.AccountQueueMaxSize = 1
				limiter.SetOptions(opts)
			}
		}
	}()

	for i := 0; i < 20; i++ {
		res, err := limiter.Acquire(context.Background(), KiroAccountFlowAcquireRequest{PoolHash: "pool-set-options-race", Accounts: accounts})
		require.NoError(t, err)
		require.NotNil(t, res)
		res.Release()
	}
	close(done)
	<-stopped
}

func TestKiroAccountFlowLimiter_ZeroIntervalOnlyWaitsForConcurrency(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	opts := defaultFlowOptions()
	opts.AccountRequestInterval = 0
	limiter := testKiroFlowLimiter(store, concurrency, opts)
	accounts := testKiroAccounts(50)
	poolHash := "pool-no-interval"

	first := acquireFlow(t, limiter, poolHash, accounts)
	first.Release()
	start := time.Now()
	second := acquireFlow(t, limiter, poolHash, accounts)
	defer second.Release()

	require.Less(t, time.Since(start), 10*time.Millisecond)
}

func TestKiroAccountFlowPoolHashStableBySortedAccountsAndCapabilities(t *testing.T) {
	left := KiroAccountFlowPoolHash([]int64{3, 1, 2}, 99, "claude-sonnet-4", []string{"vision", "tools"})
	right := KiroAccountFlowPoolHash([]int64{2, 3, 1}, 99, "claude-sonnet-4", []string{"tools", "vision"})
	differentModel := KiroAccountFlowPoolHash([]int64{2, 3, 1}, 99, "claude-haiku", []string{"tools", "vision"})

	require.NotEmpty(t, left)
	require.Equal(t, left, right)
	require.NotEqual(t, left, differentModel)
}

func TestKiroAccountFlowLimiter_NoAccounts(t *testing.T) {
	store := newFakeKiroAccountFlowStore()
	concurrency, _ := newFakeFlowConcurrencyService()
	limiter := testKiroFlowLimiter(store, concurrency, defaultFlowOptions())

	_, err := limiter.Acquire(context.Background(), KiroAccountFlowAcquireRequest{PoolHash: "pool-empty"})
	require.True(t, errors.Is(err, ErrKiroAccountFlowNoAccounts))
}
