package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const (
	defaultOpenAIOAuthRecoveryWorkerCount      = 2
	defaultOpenAIOAuthRecoveryQueueSize        = 128
	defaultOpenAIOAuthRecoveryTaskTimeout      = 2 * time.Minute
	defaultOpenAIOAuthRecoveryTempDuration     = 10 * time.Minute
	defaultOpenAIOAuthRecoveryLockRetryBackoff = 200 * time.Millisecond
)

type openAIOAuthRecoveryTask struct {
	accountID int64
	trigger   string
}

type OpenAIOAuthRecoveryQueue struct {
	accountRepo      AccountRepository
	refreshAPI       *OAuthRefreshAPI
	refresher        OAuthRefreshExecutor
	reauthorizer     OpenAIOAuthEmailReauthorizer
	cacheInvalidator TokenCacheInvalidator
	schedulerCache   SchedulerCache
	tempUnschedCache TempUnschedCache
	runtimeBlocker   AccountRuntimeBlocker

	rootCtx    context.Context
	rootCancel context.CancelFunc
	queue      chan openAIOAuthRecoveryTask
	wg         sync.WaitGroup
	stop       sync.Once
	mu         sync.RWMutex
	closed     bool
	queued     sync.Map

	now              func() time.Time
	taskTimeout      time.Duration
	tempDuration     time.Duration
	lockRetryBackoff time.Duration
}

func NewOpenAIOAuthRecoveryQueue(
	accountRepo AccountRepository,
	refreshAPI *OAuthRefreshAPI,
	refresher OAuthRefreshExecutor,
	reauthorizer OpenAIOAuthEmailReauthorizer,
	cacheInvalidator TokenCacheInvalidator,
	schedulerCache SchedulerCache,
	tempUnschedCache TempUnschedCache,
	runtimeBlocker AccountRuntimeBlocker,
	workerCount int,
	queueSize int,
) *OpenAIOAuthRecoveryQueue {
	if workerCount <= 0 {
		workerCount = defaultOpenAIOAuthRecoveryWorkerCount
	}
	if queueSize <= 0 {
		queueSize = defaultOpenAIOAuthRecoveryQueueSize
	}

	rootCtx, rootCancel := context.WithCancel(context.Background())
	q := &OpenAIOAuthRecoveryQueue{
		accountRepo:      accountRepo,
		refreshAPI:       refreshAPI,
		refresher:        refresher,
		reauthorizer:     reauthorizer,
		cacheInvalidator: cacheInvalidator,
		schedulerCache:   schedulerCache,
		tempUnschedCache: tempUnschedCache,
		runtimeBlocker:   runtimeBlocker,
		rootCtx:          rootCtx,
		rootCancel:       rootCancel,
		queue:            make(chan openAIOAuthRecoveryTask, queueSize),
		now:              time.Now,
		taskTimeout:      defaultOpenAIOAuthRecoveryTaskTimeout,
		tempDuration:     defaultOpenAIOAuthRecoveryTempDuration,
		lockRetryBackoff: defaultOpenAIOAuthRecoveryLockRetryBackoff,
	}

	q.wg.Add(workerCount)
	for i := 0; i < workerCount; i++ {
		go q.worker(i)
	}
	return q
}

func (q *OpenAIOAuthRecoveryQueue) SetAccountRuntimeBlocker(blocker AccountRuntimeBlocker) {
	if q == nil {
		return
	}
	q.runtimeBlocker = blocker
}

func (q *OpenAIOAuthRecoveryQueue) TryEnqueueOpenAIOAuthRecovery(accountID int64, trigger string) error {
	if q == nil {
		return fmt.Errorf("openai oauth recovery queue is nil")
	}
	if accountID <= 0 {
		return fmt.Errorf("openai oauth recovery account id is invalid")
	}

	q.mu.RLock()
	defer q.mu.RUnlock()
	if q.closed {
		return fmt.Errorf("openai oauth recovery queue stopped")
	}

	if _, loaded := q.queued.LoadOrStore(accountID, struct{}{}); loaded {
		return nil
	}
	enqueued := false
	defer func() {
		if !enqueued {
			q.queued.Delete(accountID)
		}
	}()

	select {
	case q.queue <- openAIOAuthRecoveryTask{accountID: accountID, trigger: strings.TrimSpace(trigger)}:
		enqueued = true
		return nil
	default:
		return fmt.Errorf("openai oauth recovery queue full")
	}
}

func (q *OpenAIOAuthRecoveryQueue) Stop() {
	if q == nil {
		return
	}
	q.stop.Do(func() {
		q.mu.Lock()
		q.closed = true
		if q.rootCancel != nil {
			q.rootCancel()
		}
		ch := q.queue
		if ch != nil {
			close(ch)
		}
		q.mu.Unlock()
		if ch != nil {
			q.wg.Wait()
		}
	})
}

func (q *OpenAIOAuthRecoveryQueue) worker(workerID int) {
	defer q.wg.Done()
	for task := range q.queue {
		q.runTask(workerID, task)
	}
}

func (q *OpenAIOAuthRecoveryQueue) runTask(workerID int, task openAIOAuthRecoveryTask) {
	defer q.queued.Delete(task.accountID)
	defer func() {
		if r := recover(); r != nil {
			slog.Error("openai_oauth_recovery_worker_panic", "worker_id", workerID, "account_id", task.accountID, "panic", r)
		}
	}()

	timeout := q.taskTimeout
	if timeout <= 0 {
		timeout = defaultOpenAIOAuthRecoveryTaskTimeout
	}
	baseCtx := q.rootCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, timeout)
	defer cancel()

	if err := q.process(ctx, task); err != nil {
		slog.Warn("openai_oauth_recovery_task_failed", "account_id", task.accountID, "trigger", task.trigger, "error", err)
	}
}

func (q *OpenAIOAuthRecoveryQueue) process(ctx context.Context, task openAIOAuthRecoveryTask) error {
	if q.accountRepo == nil {
		return fmt.Errorf("account repository is nil")
	}

	account, err := q.accountRepo.GetByID(ctx, task.accountID)
	if err != nil {
		return err
	}
	if account == nil {
		return nil
	}
	if account.Platform != PlatformOpenAI || account.Type != AccountTypeOAuth {
		return nil
	}

	if account.IsOpenAISiwc() {
		if q.refreshAPI == nil || q.refresher == nil {
			return errors.New("SIWC recovery requires the unified refresh API")
		}
		_, err := q.refreshAPI.RefreshIfNeeded(ctx, account, &forcedOAuthRecoveryRefresher{OAuthRefreshExecutor: q.refresher}, 0)
		return err
	}
	tempUntil := q.recoveryTempUntil()
	reason := openAIOAuthRecoveryQueueReason(task.trigger)
	if err := q.accountRepo.SetTempUnschedulable(ctx, account.ID, tempUntil, reason); err != nil {
		return err
	}
	if q.runtimeBlocker != nil {
		q.runtimeBlocker.BlockAccountScheduling(account, tempUntil, reason)
	}
	if q.cacheInvalidator != nil {
		_ = q.cacheInvalidator.InvalidateToken(ctx, account)
	}

	var refreshErr error
	if strings.TrimSpace(account.GetOpenAIRefreshToken()) != "" {
		for {
			result, err := q.forceRefreshWithRefreshAPI(ctx, account)
			if err == nil {
				if result != nil && result.LockHeld {
					if err := q.waitForRefreshLockRetry(ctx); err != nil {
						return err
					}
					continue
				}
				latest := account
				if result != nil && result.Account != nil {
					latest = result.Account
				}
				return q.finishSuccess(ctx, latest)
			}
			refreshErr = err
			if !isOpenAIRefreshTokenUnusableForRecovery(refreshErr) {
				return nil
			}
			break
		}
	} else {
		refreshErr = errors.New("no refresh token available")
	}

	input, ok := openAIOAuthRecoveryInputFromAccount(account)
	if !ok {
		if account.GetCredential("login_method") == OpenAILoginMethodPasswordTOTP {
			detail := formatOpenAIOAuthRecoveryFailure(refreshErr, openAILoginManualRequired())
			return q.accountRepo.SetError(ctx, account.ID, appendOpenAIOAuthRecoveryErrorDetail(account.ErrorMessage, detail))
		}
		return nil
	}
	input.MailboxID = 0

	if q.reauthorizer == nil {
		return nil
	}

	reauthCtx := withOpenAILoginUnattended(ctx, account.GetCredential("chatgpt_account_id"))
	reauthorized, reauthErr := q.reauthorizer.ReauthorizeOAuthFromEmailOTP(reauthCtx, input)
	if reauthErr == nil {
		if reauthorized != nil {
			// The reauthorization transaction already recovered matching database state.
			q.publishRecoveryState(ctx, reauthorized, true)
		}
		return nil
	}

	if isOpenAIOAuthManualChallengeError(reauthErr) {
		detail := formatOpenAIOAuthRecoveryFailure(refreshErr, reauthErr)
		message := appendOpenAIOAuthRecoveryErrorDetail(account.ErrorMessage, detail)
		return q.accountRepo.SetError(ctx, account.ID, message)
	}

	return nil
}

func (q *OpenAIOAuthRecoveryQueue) recoveryTempUntil() time.Time {
	now := time.Now
	if q != nil && q.now != nil {
		now = q.now
	}
	duration := defaultOpenAIOAuthRecoveryTempDuration
	if q != nil && q.tempDuration > 0 {
		duration = q.tempDuration
	}
	return now().Add(duration)
}

func openAIOAuthRecoveryQueueReason(trigger string) string {
	trigger = strings.TrimSpace(trigger)
	if trigger == "" {
		return "openai_oauth_recovery"
	}
	return "openai_oauth_recovery:" + trigger
}

func (q *OpenAIOAuthRecoveryQueue) waitForRefreshLockRetry(ctx context.Context) error {
	backoff := defaultOpenAIOAuthRecoveryLockRetryBackoff
	if q != nil && q.lockRetryBackoff > 0 {
		backoff = q.lockRetryBackoff
	}
	timer := time.NewTimer(backoff)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (q *OpenAIOAuthRecoveryQueue) forceRefreshWithRefreshAPI(ctx context.Context, account *Account) (*OAuthRefreshResult, error) {
	if q == nil || q.refreshAPI == nil {
		return nil, fmt.Errorf("oauth refresh api unavailable")
	}
	if q.refresher == nil {
		return nil, fmt.Errorf("oauth refresh executor unavailable")
	}
	if account == nil {
		return nil, fmt.Errorf("account is nil")
	}

	if account.IsOpenAISiwc() {
		return q.refreshAPI.RefreshIfNeeded(ctx, account, &forcedOAuthRecoveryRefresher{OAuthRefreshExecutor: q.refresher}, 0)
	}
	api := q.refreshAPI
	if api.accountRepo == nil {
		return nil, fmt.Errorf("oauth refresh api account repository unavailable")
	}
	cacheKey := q.refresher.CacheKey(account)
	localMu := api.getLocalLock(cacheKey)
	if err := localMu.Lock(ctx); err != nil {
		return nil, fmt.Errorf("oauth recovery local lock: %w", err)
	}
	defer localMu.Unlock()

	lockAcquired := false
	if api.tokenCache != nil {
		acquired, lockErr := api.tokenCache.AcquireRefreshLock(ctx, cacheKey, api.lockTTL)
		if lockErr != nil {
			slog.Warn("openai_oauth_recovery_refresh_lock_failed_degraded", "account_id", account.ID, "cache_key", cacheKey, "error", lockErr)
		} else if !acquired {
			return &OAuthRefreshResult{LockHeld: true}, nil
		} else {
			lockAcquired = true
			defer func() { _ = api.tokenCache.ReleaseRefreshLock(ctx, cacheKey) }()
		}
	}

	freshAccount, err := api.accountRepo.GetByID(ctx, account.ID)
	if err != nil {
		slog.Warn("openai_oauth_recovery_refresh_db_reread_failed", "account_id", account.ID, "error", err)
		freshAccount = account
	} else if freshAccount == nil {
		freshAccount = account
	}
	if strings.TrimSpace(freshAccount.GetOpenAIRefreshToken()) == "" {
		return nil, errors.New("no refresh token available")
	}

	newCredentials, refreshErr := q.refresher.Refresh(ctx, freshAccount)
	if refreshErr != nil {
		if isInvalidGrantError(refreshErr) {
			if recoveredAccount, recovered := api.tryRecoverFromRefreshRace(ctx, freshAccount); recovered {
				return &OAuthRefreshResult{Account: recoveredAccount}, nil
			}
		}
		return nil, refreshErr
	}

	if newCredentials != nil {
		newCredentials["_token_version"] = q.recoveryNowUnixMilli()
		if updateErr := persistAccountCredentials(ctx, api.accountRepo, freshAccount, newCredentials); updateErr != nil {
			return nil, fmt.Errorf("oauth recovery refresh succeeded but DB update failed: %w", updateErr)
		}
	}
	_ = lockAcquired

	return &OAuthRefreshResult{
		Refreshed:      true,
		NewCredentials: newCredentials,
		Account:        freshAccount,
	}, nil
}

func (q *OpenAIOAuthRecoveryQueue) recoveryNowUnixMilli() int64 {
	if q != nil && q.now != nil {
		return q.now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (q *OpenAIOAuthRecoveryQueue) finishSuccess(ctx context.Context, account *Account) error {
	if q == nil || q.accountRepo == nil || account == nil {
		return nil
	}
	accountID := account.ID
	if err := q.accountRepo.ClearTempUnschedulable(ctx, accountID); err != nil {
		return err
	}
	if account.Status == StatusError || strings.TrimSpace(account.ErrorMessage) != "" {
		if err := q.accountRepo.ClearError(ctx, accountID); err != nil {
			slog.Warn("openai_oauth_recovery_clear_error_failed", "account_id", accountID, "error", err)
		}
	}

	q.publishRecoveryState(ctx, account, false)
	return nil
}

func (q *OpenAIOAuthRecoveryQueue) publishRecoveryState(ctx context.Context, account *Account, preserveSchedulingBlocks bool) {
	accountID := account.ID
	latest := account
	reloaded, err := q.accountRepo.GetByID(ctx, accountID)
	hasReloaded := err == nil && reloaded != nil
	if hasReloaded {
		latest = reloaded
	}

	if q.cacheInvalidator != nil {
		_ = q.cacheInvalidator.InvalidateToken(ctx, latest)
	}
	if !preserveSchedulingBlocks || (hasReloaded && latest.IsSchedulable()) {
		if q.tempUnschedCache != nil {
			if err := q.tempUnschedCache.DeleteTempUnsched(ctx, accountID); err != nil {
				slog.Warn("openai_oauth_recovery_temp_cache_delete_failed", "account_id", accountID, "error", err)
			}
		}
		if q.runtimeBlocker != nil {
			q.runtimeBlocker.ClearAccountSchedulingBlock(accountID)
		}
	}
	if q.schedulerCache != nil && (!preserveSchedulingBlocks || hasReloaded) {
		if err := q.schedulerCache.SetAccount(ctx, latest); err != nil {
			slog.Warn("openai_oauth_recovery_scheduler_cache_set_failed", "account_id", accountID, "error", err)
		}
	}
}
