package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

var (
	ErrKiroAccountQueueTooLong      = errors.New("kiro account queue too long")
	ErrKiroAccountQueueTimeout      = errors.New("kiro account queue timeout")
	ErrKiroAccountFlowNoAccounts    = errors.New("kiro account flow no accounts")
	ErrKiroAccountFlowTokenNotFound = errors.New("kiro account flow token not found")
)

// KiroAccountQueueTooLongClientMessage is the stable client-facing message for Kiro queue rejections.
const KiroAccountQueueTooLongClientMessage = "当前请求队列过长 无法处理该请求"

// IsKiroAccountQueueLimitError reports whether err is a Kiro queue capacity or wait-time rejection.
func IsKiroAccountQueueLimitError(err error) bool {
	return errors.Is(err, ErrKiroAccountQueueTooLong) || errors.Is(err, ErrKiroAccountQueueTimeout)
}

const (
	KiroAccountFlowQueueReasonWaiting  = QueueUpdateReasonWaiting
	KiroAccountFlowQueueReasonHead     = QueueUpdateReasonHead
	KiroAccountFlowQueueReasonGate     = QueueUpdateReasonGate
	KiroAccountFlowQueueReasonBusy     = QueueUpdateReasonBusy
	KiroAccountFlowQueueReasonAcquired = QueueUpdateReasonAcquired
)

const (
	defaultKiroAccountFlowPollInterval   = 200 * time.Millisecond
	defaultKiroAccountFlowQueueTTL       = 5 * time.Minute
	defaultKiroAccountFlowAdmissionTTL   = 5 * time.Second
	defaultKiroAccountFlowAdmissionRetry = 5 * time.Millisecond
)

// KiroAccountFlowStore 是 Kiro 账号流控的持久化队列与启动间隔门控接口。
type KiroAccountFlowStore interface {
	TryAcquireAdmission(ctx context.Context, poolHash, token string, ttl time.Duration) (bool, error)
	ReleaseAdmission(ctx context.Context, poolHash, token string) error
	QueueLength(ctx context.Context, poolHash string) (int, error)
	EnqueueIfNotFull(ctx context.Context, poolHash, token string, maxSize int, ttl time.Duration) (bool, int, error)
	Position(ctx context.Context, poolHash, token string) (positionAhead int, queueLength int, atHead bool, err error)
	Remove(ctx context.Context, poolHash, token string) error
	PopHeadIfToken(ctx context.Context, poolHash, token string) (bool, error)
	TryStartGate(ctx context.Context, accountID int64, interval time.Duration) (bool, error)
}

type KiroAccountFlowLimiterOptions struct {
	AccountRequestInterval time.Duration
	AccountQueueTimeout    time.Duration
	AccountQueueMaxSize    int
	PollInterval           time.Duration
}

type KiroAccountFlowAcquireRequest struct {
	PoolHash      string
	Accounts      []*Account
	Options       KiroAccountFlowLimiterOptions
	OnQueueUpdate func(KiroAccountFlowQueueUpdate)
	NoWait        bool
}

type KiroAccountFlowQueueUpdate struct {
	PositionAhead int
	QueueLength   int
	Reason        string
}

type KiroAccountFlowAcquireResult struct {
	Account *Account
	Release func()
}

type KiroAccountFlowLimiter struct {
	store       KiroAccountFlowStore
	concurrency *ConcurrencyService
	optionsMu   sync.RWMutex
	options     KiroAccountFlowLimiterOptions
}

func NewKiroAccountFlowLimiter(store KiroAccountFlowStore, concurrency *ConcurrencyService) *KiroAccountFlowLimiter {
	l := &KiroAccountFlowLimiter{store: store, concurrency: concurrency}
	l.SetOptions(KiroAccountFlowLimiterOptions{})
	return l
}

func (l *KiroAccountFlowLimiter) SetOptions(opts KiroAccountFlowLimiterOptions) {
	if l == nil {
		return
	}
	opts = normalizeKiroAccountFlowLimiterOptions(opts)
	l.optionsMu.Lock()
	l.options = opts
	l.optionsMu.Unlock()
}

func (l *KiroAccountFlowLimiter) snapshotOptions() KiroAccountFlowLimiterOptions {
	if l == nil {
		return normalizeKiroAccountFlowLimiterOptions(KiroAccountFlowLimiterOptions{})
	}
	l.optionsMu.RLock()
	opts := l.options
	l.optionsMu.RUnlock()
	return normalizeKiroAccountFlowLimiterOptions(opts)
}

func (l *KiroAccountFlowLimiter) acquireOptions(reqOpts KiroAccountFlowLimiterOptions) KiroAccountFlowLimiterOptions {
	if reqOpts != (KiroAccountFlowLimiterOptions{}) {
		return normalizeKiroAccountFlowLimiterOptions(reqOpts)
	}
	return l.snapshotOptions()
}

func normalizeKiroAccountFlowLimiterOptions(opts KiroAccountFlowLimiterOptions) KiroAccountFlowLimiterOptions {
	if opts.PollInterval <= 0 {
		opts.PollInterval = defaultKiroAccountFlowPollInterval
	}
	if opts.AccountQueueTimeout < 0 {
		opts.AccountQueueTimeout = 0
	}
	return opts
}

func (l *KiroAccountFlowLimiter) Acquire(ctx context.Context, req KiroAccountFlowAcquireRequest) (*KiroAccountFlowAcquireResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if l == nil || l.store == nil || l.concurrency == nil {
		return nil, errors.New("kiro account flow limiter is not configured")
	}
	opts := l.acquireOptions(req.Options)
	accounts := compactKiroFlowAccounts(req.Accounts)
	if len(accounts) == 0 {
		return nil, ErrKiroAccountFlowNoAccounts
	}
	poolHash := strings.TrimSpace(req.PoolHash)
	if poolHash == "" {
		ids := make([]int64, 0, len(accounts))
		for _, account := range accounts {
			ids = append(ids, account.ID)
		}
		poolHash = KiroAccountFlowPoolHash(ids, 0, "", nil)
	}

	token, err := newKiroAccountFlowToken()
	if err != nil {
		return nil, err
	}
	if req.NoWait {
		admitted, err := l.store.TryAcquireAdmission(ctx, poolHash, token, defaultKiroAccountFlowAdmissionTTL)
		if err != nil {
			l.logFlowEvent("kiro account flow admission failed", "store_error", poolHash, 0, -1, -1, opts, err)
			return nil, fmt.Errorf("kiro account flow admission failed pool_hash=%s: %w", poolHash, err)
		}
		if !admitted {
			return nil, nil
		}
	} else if err := l.acquireAdmission(ctx, poolHash, token); err != nil {
		l.logFlowEvent("kiro account flow admission failed", "store_error", poolHash, 0, -1, -1, opts, err)
		return nil, fmt.Errorf("kiro account flow admission failed pool_hash=%s: %w", poolHash, err)
	}
	admissionReleased := false
	releaseAdmission := func() {
		if admissionReleased {
			return
		}
		admissionReleased = true
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cleanupCancel()
		_ = l.store.ReleaseAdmission(cleanupCtx, poolHash, token)
	}
	defer releaseAdmission()

	queueLen, err := l.store.QueueLength(ctx, poolHash)
	if err != nil {
		l.logFlowEvent("kiro account flow queue length failed", "store_error", poolHash, 0, -1, -1, opts, err)
		return nil, fmt.Errorf("kiro account flow queue length failed pool_hash=%s: %w", poolHash, err)
	}
	if queueLen == 0 {
		if res, ok, err := l.tryAcquireAny(ctx, accounts, opts); err != nil {
			return nil, err
		} else if ok {
			releaseAdmission()
			return res, nil
		}
	}
	if req.NoWait {
		return nil, nil
	}

	enqueued, queueLengthAfterEnqueue, err := l.store.EnqueueIfNotFull(ctx, poolHash, token, opts.AccountQueueMaxSize, kiroAccountFlowQueueTTL(opts))
	if err != nil {
		l.logFlowEvent("kiro account flow enqueue failed", "store_error", poolHash, 0, -1, queueLengthAfterEnqueue, opts, err)
		return nil, fmt.Errorf("kiro account flow enqueue failed pool_hash=%s: %w", poolHash, err)
	}
	if !enqueued {
		l.logFlowEvent("kiro account flow queue full", "queue_full", poolHash, 0, -1, queueLengthAfterEnqueue, opts, nil)
		return nil, ErrKiroAccountQueueTooLong
	}
	emittedQueueUpdate := false
	clearQueueUpdateEmitted := false
	hasLastQueueMessageState := false
	lastQueueMessagePositionAhead := 0
	emitQueueUpdate := func(update KiroAccountFlowQueueUpdate) {
		if strings.TrimSpace(update.Reason) == KiroAccountFlowQueueReasonAcquired {
			if clearQueueUpdateEmitted {
				return
			}
			clearQueueUpdateEmitted = true
		} else {
			positionAhead := update.PositionAhead
			if positionAhead < 0 {
				positionAhead = 0
			}
			if hasLastQueueMessageState && lastQueueMessagePositionAhead == positionAhead {
				return
			}
			hasLastQueueMessageState = true
			lastQueueMessagePositionAhead = positionAhead
		}
		emittedQueueUpdate = true
		l.emit(ctx, req.OnQueueUpdate, update)
	}
	positionAheadAfterEnqueue := queueLengthAfterEnqueue - 1
	if positionAheadAfterEnqueue < 0 {
		positionAheadAfterEnqueue = 0
	}
	emitQueueUpdate(KiroAccountFlowQueueUpdate{PositionAhead: positionAheadAfterEnqueue, QueueLength: queueLengthAfterEnqueue, Reason: KiroAccountFlowQueueReasonWaiting})
	releaseAdmission()

	waitCtx := ctx
	cancel := func() {}
	if opts.AccountQueueTimeout > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, opts.AccountQueueTimeout)
	}
	defer cancel()

	removeOnExit := true
	defer func() {
		if removeOnExit {
			// 任何等待队列后的错误/取消/超时退出都必须清理本次 token，避免后续请求被僵尸队列项阻塞。
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cleanupCancel()
			if err := l.store.Remove(cleanupCtx, poolHash, token); err != nil {
				l.logFlowEvent("kiro account flow token cleanup failed", "cleanup_failed", poolHash, 0, -1, -1, opts, err)
			}
		}
	}()

	poll := opts.PollInterval
	if poll <= 0 {
		poll = defaultKiroAccountFlowPollInterval
	}
	loggedCooldownWait := make(map[int64]bool)
	for {
		positionAhead, queueLength, atHead, err := l.store.Position(waitCtx, poolHash, token)
		if err != nil {
			if errors.Is(err, ErrKiroAccountFlowTokenNotFound) {
				l.logFlowEvent("kiro account flow queue timeout", "queue_timeout", poolHash, 0, positionAhead, queueLength, opts, err)
				return nil, ErrKiroAccountQueueTimeout
			}
			if waitCtx.Err() != nil {
				waitErr := l.waitError(ctx, waitCtx.Err())
				l.logFlowWaitError(poolHash, positionAhead, queueLength, opts, waitErr)
				return nil, waitErr
			}
			l.logFlowEvent("kiro account flow position failed", "store_error", poolHash, 0, positionAhead, queueLength, opts, err)
			return nil, fmt.Errorf("kiro account flow position failed pool_hash=%s: %w", poolHash, err)
		}
		if !atHead {
			emitQueueUpdate(KiroAccountFlowQueueUpdate{PositionAhead: positionAhead, QueueLength: queueLength, Reason: KiroAccountFlowQueueReasonWaiting})
			if err := sleepKiroAccountFlow(waitCtx, poll); err != nil {
				waitErr := l.waitError(ctx, err)
				l.logFlowWaitError(poolHash, positionAhead, queueLength, opts, waitErr)
				return nil, waitErr
			}
			continue
		}

		emitQueueUpdate(KiroAccountFlowQueueUpdate{PositionAhead: 0, QueueLength: queueLength, Reason: KiroAccountFlowQueueReasonHead})
		res, acquired, blockedByGate, err := l.tryAcquireAnyDetailed(waitCtx, poolHash, accounts, opts, queueLength, loggedCooldownWait)
		if err != nil {
			return nil, err
		}
		if acquired {
			popped, err := l.store.PopHeadIfToken(waitCtx, poolHash, token)
			if err != nil {
				res.Release()
				l.logFlowEvent("kiro account flow pop head failed", "store_error", poolHash, res.Account.ID, 0, queueLength, opts, err)
				return nil, fmt.Errorf("kiro account flow pop head failed pool_hash=%s account_id=%d: %w", poolHash, res.Account.ID, err)
			}
			if popped {
				removeOnExit = false
				if emittedQueueUpdate {
					emitQueueUpdate(KiroAccountFlowQueueUpdate{PositionAhead: 0, QueueLength: 0, Reason: KiroAccountFlowQueueReasonAcquired})
				}
				return res, nil
			}
			res.Release()
		} else if blockedByGate {
			emitQueueUpdate(KiroAccountFlowQueueUpdate{PositionAhead: 0, QueueLength: queueLength, Reason: KiroAccountFlowQueueReasonGate})
		} else {
			emitQueueUpdate(KiroAccountFlowQueueUpdate{PositionAhead: 0, QueueLength: queueLength, Reason: KiroAccountFlowQueueReasonBusy})
		}

		if err := sleepKiroAccountFlow(waitCtx, poll); err != nil {
			waitErr := l.waitError(ctx, err)
			l.logFlowWaitError(poolHash, 0, queueLength, opts, waitErr)
			return nil, waitErr
		}
	}
}

func (l *KiroAccountFlowLimiter) acquireAdmission(ctx context.Context, poolHash, token string) error {
	for {
		ok, err := l.store.TryAcquireAdmission(ctx, poolHash, token, defaultKiroAccountFlowAdmissionTTL)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		if err := sleepKiroAccountFlow(ctx, defaultKiroAccountFlowAdmissionRetry); err != nil {
			return err
		}
	}
}

func (l *KiroAccountFlowLimiter) tryAcquireAny(ctx context.Context, accounts []*Account, opts KiroAccountFlowLimiterOptions) (*KiroAccountFlowAcquireResult, bool, error) {
	res, acquired, _, err := l.tryAcquireAnyDetailed(ctx, "", accounts, opts, 0, nil)
	return res, acquired, err
}

func (l *KiroAccountFlowLimiter) tryAcquireAnyDetailed(ctx context.Context, poolHash string, accounts []*Account, opts KiroAccountFlowLimiterOptions, queueLength int, loggedCooldownWait map[int64]bool) (*KiroAccountFlowAcquireResult, bool, bool, error) {
	blockedByGate := false
	for _, account := range accounts {
		if account == nil {
			continue
		}
		result, err := l.concurrency.AcquireAccountSlot(ctx, account.ID, account.Concurrency)
		if err != nil {
			l.logFlowEvent("kiro account flow concurrency acquire failed", "concurrency_error", poolHash, account.ID, 0, queueLength, opts, err)
			return nil, false, false, fmt.Errorf("kiro account flow concurrency acquire failed pool_hash=%s account_id=%d: %w", poolHash, account.ID, err)
		}
		if result == nil || !result.Acquired {
			continue
		}
		gateOK, err := l.store.TryStartGate(ctx, account.ID, opts.AccountRequestInterval)
		if err != nil {
			if result.ReleaseFunc != nil {
				result.ReleaseFunc()
			}
			l.logFlowEvent("kiro account flow start gate failed", "store_error", poolHash, account.ID, 0, queueLength, opts, err)
			return nil, false, false, fmt.Errorf("kiro account flow start gate failed pool_hash=%s account_id=%d: %w", poolHash, account.ID, err)
		}
		if !gateOK {
			blockedByGate = true
			if result.ReleaseFunc != nil {
				result.ReleaseFunc()
			}
			if loggedCooldownWait == nil || !loggedCooldownWait[account.ID] {
				l.logFlowEvent("kiro account flow cooldown wait", "cooldown_wait", poolHash, account.ID, 0, queueLength, opts, nil)
				if loggedCooldownWait != nil {
					loggedCooldownWait[account.ID] = true
				}
			}
			continue
		}
		release := result.ReleaseFunc
		if release == nil {
			release = func() {}
		}
		return &KiroAccountFlowAcquireResult{Account: account, Release: release}, true, blockedByGate, nil
	}
	return nil, false, blockedByGate, nil
}

func kiroAccountFlowQueueTTL(opts KiroAccountFlowLimiterOptions) time.Duration {
	ttl := defaultKiroAccountFlowQueueTTL
	if opts.AccountQueueTimeout > 0 && opts.AccountQueueTimeout*2 > ttl {
		ttl = opts.AccountQueueTimeout * 2
	}
	if opts.AccountRequestInterval > 0 && opts.AccountRequestInterval*2 > ttl {
		ttl = opts.AccountRequestInterval * 2
	}
	return ttl
}

func (l *KiroAccountFlowLimiter) waitError(parent context.Context, err error) error {
	if parent != nil {
		if parentErr := parent.Err(); parentErr != nil {
			return parentErr
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrKiroAccountQueueTimeout
	}
	return err
}

func (l *KiroAccountFlowLimiter) logFlowWaitError(poolHash string, positionAhead, queueLength int, opts KiroAccountFlowLimiterOptions, err error) {
	reason := "context_canceled"
	message := "kiro account flow context canceled"
	switch {
	case errors.Is(err, ErrKiroAccountQueueTimeout):
		reason = "queue_timeout"
		message = "kiro account flow queue timeout"
	case errors.Is(err, context.DeadlineExceeded):
		reason = "request_timeout"
		message = "kiro account flow request deadline exceeded"
	}
	l.logFlowEvent(message, reason, poolHash, 0, positionAhead, queueLength, opts, err)
}

func (l *KiroAccountFlowLimiter) logFlowEvent(message, reason, poolHash string, accountID int64, positionAhead, queueLength int, opts KiroAccountFlowLimiterOptions, err error) {
	fields := []zap.Field{
		zap.String("reason", reason),
		zap.String("kiro_flow_queue_key", poolHash),
		zap.String("pool_hash", poolHash),
		zap.Int("position_ahead", positionAhead),
		zap.Int("queue_length", queueLength),
		zap.Int("queue_max_size", opts.AccountQueueMaxSize),
		zap.Float64("queue_timeout_seconds", opts.AccountQueueTimeout.Seconds()),
		zap.Int64("account_id", accountID),
		zap.Int64("cooldown_ms", opts.AccountRequestInterval.Milliseconds()),
		zap.Float64("interval_seconds", opts.AccountRequestInterval.Seconds()),
	}
	if err != nil {
		fields = append(fields, zap.Error(err))
	}
	logger.L().Warn(message, fields...)
}

func (l *KiroAccountFlowLimiter) emit(ctx context.Context, callback func(KiroAccountFlowQueueUpdate), update KiroAccountFlowQueueUpdate) {
	if callback != nil {
		callback(update)
	}
	NotifyQueueUpdate(ctx, QueueUpdate{
		PositionAhead: update.PositionAhead,
		QueueLength:   update.QueueLength,
		Reason:        update.Reason,
	})
}

func sleepKiroAccountFlow(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		d = defaultKiroAccountFlowPollInterval
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func compactKiroFlowAccounts(accounts []*Account) []*Account {
	out := make([]*Account, 0, len(accounts))
	seen := make(map[int64]struct{}, len(accounts))
	for _, account := range accounts {
		if account == nil {
			continue
		}
		if _, ok := seen[account.ID]; ok {
			continue
		}
		seen[account.ID] = struct{}{}
		out = append(out, account)
	}
	return out
}

func newKiroAccountFlowToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// KiroAccountFlowPoolHash 生成同类 Kiro 请求共享的 FIFO 队列哈希。
// 账号集合与能力集合会排序，保证相同候选集合、group、模型/能力维度得到稳定 key。
func KiroAccountFlowPoolHash(accountIDs []int64, groupID int64, model string, capabilities []string) string {
	ids := append([]int64(nil), accountIDs...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	caps := append([]string(nil), capabilities...)
	for i := range caps {
		caps[i] = strings.TrimSpace(caps[i])
	}
	sort.Strings(caps)

	var b strings.Builder
	b.WriteString("group=")
	b.WriteString(strconv.FormatInt(groupID, 10))
	b.WriteString("|model=")
	b.WriteString(strings.TrimSpace(model))
	b.WriteString("|accounts=")
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(id, 10))
	}
	b.WriteString("|caps=")
	for i, cap := range caps {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(cap)
	}

	sum := sha256.Sum256([]byte(b.String()))
	return fmt.Sprintf("%x", sum[:16])
}
