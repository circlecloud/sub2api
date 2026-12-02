package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	openAITokenRefreshSkew    = 3 * time.Minute
	openAITokenCacheSkew      = 5 * time.Minute
	openAILockInitialWait     = 20 * time.Millisecond
	openAILockMaxWait         = 120 * time.Millisecond
	openAILockMaxAttempts     = 5
	openAILockJitterRatio     = 0.2
	openAILockWarnThresholdMs = 250
)

// OpenAITokenRuntimeMetrics is a snapshot of refresh and lock contention metrics.
type OpenAITokenRuntimeMetrics struct {
	RefreshRequests    int64
	RefreshSuccess     int64
	RefreshFailure     int64
	LockAcquireFailure int64
	LockContention     int64
	LockWaitSamples    int64
	LockWaitTotalMs    int64
	LockWaitHit        int64
	LockWaitMiss       int64
	LastObservedUnixMs int64
}

type openAITokenRuntimeMetricsStore struct {
	refreshRequests    atomic.Int64
	refreshSuccess     atomic.Int64
	refreshFailure     atomic.Int64
	lockAcquireFailure atomic.Int64
	lockContention     atomic.Int64
	lockWaitSamples    atomic.Int64
	lockWaitTotalMs    atomic.Int64
	lockWaitHit        atomic.Int64
	lockWaitMiss       atomic.Int64
	lastObservedUnixMs atomic.Int64
}

func isRedisNilCacheMiss(err error) bool {
	if err == nil {
		return false
	}
	return strings.TrimSpace(err.Error()) == "redis: nil"
}

func (m *openAITokenRuntimeMetricsStore) snapshot() OpenAITokenRuntimeMetrics {
	if m == nil {
		return OpenAITokenRuntimeMetrics{}
	}
	return OpenAITokenRuntimeMetrics{
		RefreshRequests:    m.refreshRequests.Load(),
		RefreshSuccess:     m.refreshSuccess.Load(),
		RefreshFailure:     m.refreshFailure.Load(),
		LockAcquireFailure: m.lockAcquireFailure.Load(),
		LockContention:     m.lockContention.Load(),
		LockWaitSamples:    m.lockWaitSamples.Load(),
		LockWaitTotalMs:    m.lockWaitTotalMs.Load(),
		LockWaitHit:        m.lockWaitHit.Load(),
		LockWaitMiss:       m.lockWaitMiss.Load(),
		LastObservedUnixMs: m.lastObservedUnixMs.Load(),
	}
}

func (m *openAITokenRuntimeMetricsStore) touchNow() {
	if m == nil {
		return
	}
	m.lastObservedUnixMs.Store(time.Now().UnixMilli())
}

// OpenAITokenCache token cache interface.
type OpenAITokenCache = GeminiTokenCache

type openAITokenCredentialStateReader interface {
	GetTokenCredentialState(context.Context, int64) (*Account, error)
}

// OpenAITokenProvider manages access_token for OpenAI OAuth accounts.
type OpenAITokenProvider struct {
	accountRepo        AccountRepository
	tokenCache         OpenAITokenCache
	openAIOAuthService *OpenAIOAuthService
	runtimeBlocker     AccountRuntimeBlocker
	metrics            *openAITokenRuntimeMetricsStore
	refreshAPI         *OAuthRefreshAPI
	executor           OAuthRefreshExecutor
	refreshPolicy      ProviderRefreshPolicy
}

func NewOpenAITokenProvider(
	accountRepo AccountRepository,
	tokenCache OpenAITokenCache,
	openAIOAuthService *OpenAIOAuthService,
) *OpenAITokenProvider {
	return &OpenAITokenProvider{
		accountRepo:        accountRepo,
		tokenCache:         tokenCache,
		openAIOAuthService: openAIOAuthService,
		metrics:            &openAITokenRuntimeMetricsStore{},
		refreshPolicy:      OpenAIProviderRefreshPolicy(),
	}
}

// SetRefreshAPI injects unified OAuth refresh API and executor.
func (p *OpenAITokenProvider) SetRefreshAPI(api *OAuthRefreshAPI, executor OAuthRefreshExecutor) {
	p.refreshAPI = api
	p.executor = executor
}

// SetRefreshPolicy injects caller-side refresh policy.
func (p *OpenAITokenProvider) SetRefreshPolicy(policy ProviderRefreshPolicy) {
	p.refreshPolicy = policy
}

func (p *OpenAITokenProvider) SetAccountRuntimeBlocker(blocker AccountRuntimeBlocker) {
	p.runtimeBlocker = blocker
}

func (p *OpenAITokenProvider) SnapshotRuntimeMetrics() OpenAITokenRuntimeMetrics {
	if p == nil {
		return OpenAITokenRuntimeMetrics{}
	}
	p.ensureMetrics()
	return p.metrics.snapshot()
}

func (p *OpenAITokenProvider) ensureMetrics() {
	if p != nil && p.metrics == nil {
		p.metrics = &openAITokenRuntimeMetricsStore{}
	}
}

// GetAccessToken returns a valid access_token.
func (p *OpenAITokenProvider) GetAccessToken(ctx context.Context, account *Account) (string, error) {
	p.ensureMetrics()
	if account == nil {
		return "", errors.New("account is nil")
	}
	if _, err := NormalizeOpenAIOAuthFlow(account.GetCredential("oauth_flow")); err != nil {
		return "", err
	}
	if account.IsOpenAISiwc() {
		snapshot, err := p.GetSIWCAuthSnapshot(ctx, account)
		if err != nil {
			return "", err
		}
		return snapshot.AccessToken, nil
	}
	if account.Platform != PlatformOpenAI || (account.Type != AccountTypeOAuth && !IsOpenAIWebAccount(account)) {
		return "", errors.New("not an openai oauth account")
	}
	cacheKey := OpenAITokenCacheKey(account)

	// 1) Try cache first. Every hit is confirmed against the authoritative
	// credential row before it can be returned. This is intentionally fail-closed:
	// a stale scheduler/account snapshot plus a failed Redis invalidation must not
	// resurrect a rotated PAT/OAuth token.
	if p.tokenCache != nil {
		token, err := p.tokenCache.GetAccessToken(ctx, cacheKey)
		cachedToken := strings.TrimSpace(token)
		switch {
		case err == nil && cachedToken != "":
			latestAccount, valid, verifyErr := p.validateCachedToken(ctx, account, cacheKey, cachedToken)
			if verifyErr != nil {
				return "", verifyErr
			}
			account = latestAccount
			if valid {
				slog.Debug("openai_token_cache_hit", "account_id", account.ID)
				return cachedToken, nil
			}
		case err != nil:
			if !isRedisNilCacheMiss(err) {
				slog.Warn("openai_token_cache_get_failed", "account_id", account.ID, "error", err)
			}

		case err == nil:
			slog.Debug("openai_token_cache_miss", "account_id", account.ID)
		}
	}

	// 2) Refresh if needed (pre-expiry skew).
	expiresAt := openAIExpiresAtForProvider(account)
	needsRefresh := !account.IsOpenAIPersonalAccessToken() && openAIAccountNeedsRefreshForProvider(account, openAITokenRefreshSkew)
	if needsRefresh && strings.TrimSpace(openAIRefreshTokenForProvider(account)) == "" {
		if expiresAt != nil && !time.Now().Before(*expiresAt) {
			const reason = "openai access_token expired and refresh_token is missing"
			// 永久故障：缺失 refresh_token 时账号无法自愈，必须立即从调度池剔除，
			// 否则会被反复选中、每次都在 token 阶段直接返回错误，对用户呈现持续 502。
			p.disableAccountMissingRefreshToken(account, reason)
			return "", errors.New(reason)
		}
		needsRefresh = false
	}
	refreshFailed := false

	if needsRefresh && p.refreshAPI != nil && p.executor != nil {
		p.metrics.refreshRequests.Add(1)
		p.metrics.touchNow()

		result, err := p.refreshAPI.RefreshIfNeeded(ctx, account, p.executor, openAITokenRefreshSkew)
		if err != nil {
			if p.refreshPolicy.OnRefreshError == ProviderRefreshErrorReturn {
				return "", err
			}
			slog.Warn("openai_token_refresh_failed", "account_id", account.ID, "error", err)
			p.metrics.refreshFailure.Add(1)
			refreshFailed = true
		} else if result.LockHeld {
			if p.refreshPolicy.OnLockHeld == ProviderLockHeldWaitForCache {
				p.metrics.lockContention.Add(1)
				p.metrics.touchNow()
				token, waitErr := p.waitForTokenAfterLockRace(ctx, cacheKey)
				if waitErr != nil {
					return "", waitErr
				}
				if strings.TrimSpace(token) != "" {
					latestAccount, valid, verifyErr := p.validateCachedToken(ctx, account, cacheKey, token)
					if verifyErr != nil {
						return "", verifyErr
					}
					account = latestAccount
					expiresAt = openAIExpiresAtForProvider(account)
					if valid {
						slog.Debug("openai_token_cache_hit_after_wait", "account_id", account.ID)
						return strings.TrimSpace(token), nil
					}
				}
			}
		} else if result.Refreshed {
			p.metrics.refreshSuccess.Add(1)
			account = result.Account
			expiresAt = openAIExpiresAtForProvider(account)
		} else {
			account = result.Account
			expiresAt = openAIExpiresAtForProvider(account)
		}
	} else if needsRefresh && p.tokenCache != nil {
		// Backward-compatible test path when refreshAPI is not injected.
		p.metrics.refreshRequests.Add(1)
		p.metrics.touchNow()
		locked, lockErr := p.tokenCache.AcquireRefreshLock(ctx, cacheKey, 30*time.Second)
		if lockErr == nil && locked {
			defer func() { _ = p.tokenCache.ReleaseRefreshLock(ctx, cacheKey) }()
		} else if lockErr != nil {
			p.metrics.lockAcquireFailure.Add(1)
			p.metrics.touchNow()
			slog.Warn("openai_token_lock_failed", "account_id", account.ID, "error", lockErr)
		} else {
			p.metrics.lockContention.Add(1)
			p.metrics.touchNow()
			token, waitErr := p.waitForTokenAfterLockRace(ctx, cacheKey)
			if waitErr != nil {
				return "", waitErr
			}
			if strings.TrimSpace(token) != "" {
				latestAccount, valid, verifyErr := p.validateCachedToken(ctx, account, cacheKey, token)
				if verifyErr != nil {
					return "", verifyErr
				}
				account = latestAccount
				expiresAt = openAIExpiresAtForProvider(account)
				if valid {
					slog.Debug("openai_token_cache_hit_after_wait", "account_id", account.ID)
					return strings.TrimSpace(token), nil
				}
			}
		}
	}

	if account.IsOpenAISiwc() {
		return "", ErrOpenAISiwcInferenceUnavailable
	}
	accessToken := openAIAccessTokenForProvider(account)
	if strings.TrimSpace(accessToken) == "" {
		return "", errors.New("access_token not found in credentials")
	}

	// 3) Confirm the snapshot once more before populating the cache. Cache misses
	// already paid this read in the previous implementation; the lightweight
	// credential-state query avoids loading groups/proxies on the hot path.
	if p.tokenCache != nil {
		if p.accountRepo != nil {
			latestAccount, err := p.loadAuthoritativeTokenAccount(ctx, account.ID)
			if err != nil {
				return "", fmt.Errorf("verify openai token version before cache write: %w", err)
			}
			if openAITokenCredentialSnapshotStale(account, latestAccount) {
				slog.Debug("openai_token_version_stale_use_latest", "account_id", account.ID)
				account = latestAccount
				accessToken = openAIAccessTokenForProvider(account)
				expiresAt = openAIExpiresAtForProvider(account)
				if strings.TrimSpace(accessToken) == "" {
					return "", errors.New("access_token not found after version check")
				}
			}
		}

		ttl := 30 * time.Minute
		if refreshFailed {
			if p.refreshPolicy.FailureTTL > 0 {
				ttl = p.refreshPolicy.FailureTTL
			} else {
				ttl = time.Minute
			}
			slog.Debug("openai_token_cache_short_ttl", "account_id", account.ID, "reason", "refresh_failed")
		} else if expiresAt != nil {
			until := time.Until(*expiresAt)
			switch {
			case until > openAITokenCacheSkew:
				ttl = until - openAITokenCacheSkew
			case until > 0:
				ttl = until
			default:
				ttl = time.Minute
			}
		}
		if err := p.tokenCache.SetAccessToken(ctx, cacheKey, accessToken, ttl); err != nil {
			slog.Warn("openai_token_cache_set_failed", "account_id", account.ID, "error", err)
		}
	}

	return accessToken, nil
}

// disableAccountMissingRefreshToken 在请求路径上发现 OpenAI OAuth 账号
// 凭证已过期且 refresh_token 缺失时，将账号标记为 error 状态。
// 这是一种永久性故障：仅靠后续请求或 TokenRefreshService 不会自愈
// （NeedsRefresh 也会因 refresh_token 为空直接跳过），
// 必须主动剔除以避免账号被持续选中导致用户端反复 502。
// 使用 background context 是因为请求 context 可能很快结束。
func (p *OpenAITokenProvider) disableAccountMissingRefreshToken(account *Account, reason string) {
	if p == nil || p.accountRepo == nil || account == nil {
		return
	}
	if p.runtimeBlocker != nil {
		p.runtimeBlocker.BlockAccountScheduling(account, time.Time{}, "missing_refresh_token")
	}
	bgCtx := context.Background()
	if err := p.accountRepo.SetError(bgCtx, account.ID, reason); err != nil {
		slog.Warn("openai_token_provider.set_error_failed",
			"account_id", account.ID,
			"error", err,
		)
		return
	}
	if p.tokenCache != nil {
		cacheKey := OpenAITokenCacheKey(account)

		if err := p.tokenCache.DeleteAccessToken(bgCtx, cacheKey); err != nil {
			slog.Warn("openai_token_provider.cache_delete_failed",
				"account_id", account.ID,
				"error", err,
			)
		}
	}
	slog.Warn("openai_token_provider.account_disabled_missing_refresh_token",
		"account_id", account.ID,
		"reason", reason,
	)
}

func openAIRefreshTokenForProvider(account *Account) string {
	if IsOpenAIWebAccount(account) {
		return OpenAIWebRefreshTokenFromAccount(account)
	}
	if account == nil {
		return ""
	}
	return account.GetOpenAIRefreshToken()
}

func openAIAccountNeedsRefreshForProvider(account *Account, refreshWindow time.Duration) bool {
	if account == nil {
		return false
	}
	if IsOpenAIWebAccount(account) {
		if strings.TrimSpace(OpenAIWebRefreshTokenFromAccount(account)) == "" {
			return false
		}
		expiresAt := openAIExpiresAtForProvider(account)
		return expiresAt == nil || time.Until(*expiresAt) <= refreshWindow
	}
	expiresAt := account.GetCredentialAsTime("expires_at")
	return expiresAt == nil || time.Until(*expiresAt) <= refreshWindow
}

func openAIExpiresAtForProvider(account *Account) *time.Time {
	if IsOpenAIWebAccount(account) {
		raw := strings.TrimSpace(OpenAIWebExpiresAtFromAccount(account))
		if raw == "" {
			return nil
		}
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			return &t
		}
		if ts, err := strconv.ParseInt(raw, 10, 64); err == nil {
			t := time.Unix(ts, 0)
			return &t
		}
		return nil
	}
	if account == nil {
		return nil
	}
	return account.GetCredentialAsTime("expires_at")
}

func openAIAccessTokenForProvider(account *Account) string {
	if IsOpenAIWebAccount(account) {
		token, err := OpenAIWebAccessTokenFromAccount(account)
		if err == nil {
			return token
		}
		return ""
	}
	if account == nil {
		return ""
	}
	return account.GetCredential("access_token")
}

func (p *OpenAITokenProvider) loadAuthoritativeTokenAccount(ctx context.Context, accountID int64) (*Account, error) {
	if p == nil || p.accountRepo == nil {
		return nil, errors.New("account repository is not configured")
	}
	var (
		account *Account
		err     error
	)
	if reader, ok := p.accountRepo.(openAITokenCredentialStateReader); ok {
		account, err = reader.GetTokenCredentialState(ctx, accountID)
	} else {
		account, err = p.accountRepo.GetByID(ctx, accountID)
	}
	if err != nil {
		return nil, err
	}
	if account == nil {
		return nil, ErrAccountNotFound
	}
	if _, err := NormalizeOpenAIOAuthFlow(account.GetCredential("oauth_flow")); err != nil {
		return nil, err
	}
	if account.IsOpenAISiwc() {
		return nil, ErrOpenAISiwcInferenceUnavailable
	}
	if account.Platform != PlatformOpenAI || (account.Type != AccountTypeOAuth && !IsOpenAIWebAccount(account)) {
		return nil, errors.New("authoritative account is no longer an openai oauth account")
	}
	return account, nil
}

func openAITokenCredentialSnapshotStale(snapshot, authoritative *Account) bool {
	if snapshot == nil || authoritative == nil {
		return true
	}
	if snapshot.GetCredentialAsInt64("_token_version") != authoritative.GetCredentialAsInt64("_token_version") {
		return true
	}
	return strings.TrimSpace(openAIAccessTokenForProvider(snapshot)) != strings.TrimSpace(openAIAccessTokenForProvider(authoritative))
}

func (p *OpenAITokenProvider) validateCachedToken(ctx context.Context, snapshot *Account, cacheKey, cachedToken string) (*Account, bool, error) {
	authoritative, err := p.loadAuthoritativeTokenAccount(ctx, snapshot.ID)
	if err != nil {
		return nil, false, fmt.Errorf("verify openai token cache hit: %w", err)
	}
	authoritativeToken := strings.TrimSpace(openAIAccessTokenForProvider(authoritative))
	if authoritativeToken == "" {
		// Some runtime projections intentionally omit the bearer token and rely on
		// Redis as the token store. Only accept that shape when both snapshots omit
		// the token and their version matches; an account edit that removes or
		// rotates credentials advances _token_version and still invalidates the hit.
		if strings.TrimSpace(openAIAccessTokenForProvider(snapshot)) == "" &&
			snapshot.GetCredentialAsInt64("_token_version") == authoritative.GetCredentialAsInt64("_token_version") {
			return authoritative, true, nil
		}
		return nil, false, errors.New("authoritative openai access_token is missing")
	}
	if !openAITokenCredentialSnapshotStale(snapshot, authoritative) && strings.TrimSpace(cachedToken) == authoritativeToken {
		return authoritative, true, nil
	}

	slog.Warn("openai_token_cache_credential_mismatch", "account_id", snapshot.ID)
	if deleteErr := p.tokenCache.DeleteAccessToken(ctx, cacheKey); deleteErr != nil {
		slog.Warn("openai_token_cache_delete_mismatch_failed", "account_id", snapshot.ID, "error", deleteErr)
	}
	return authoritative, false, nil
}

func (p *OpenAITokenProvider) waitForTokenAfterLockRace(ctx context.Context, cacheKey string) (string, error) {
	wait := openAILockInitialWait
	totalWaitMs := int64(0)
	for i := 0; i < openAILockMaxAttempts; i++ {
		actualWait := jitterLockWait(wait)
		timer := time.NewTimer(actualWait)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return "", ctx.Err()
		case <-timer.C:
		}

		waitMs := actualWait.Milliseconds()
		if waitMs < 0 {
			waitMs = 0
		}
		totalWaitMs += waitMs
		p.metrics.lockWaitSamples.Add(1)
		p.metrics.lockWaitTotalMs.Add(waitMs)
		p.metrics.touchNow()

		token, err := p.tokenCache.GetAccessToken(ctx, cacheKey)
		if err == nil && strings.TrimSpace(token) != "" {
			p.metrics.lockWaitHit.Add(1)
			if totalWaitMs >= openAILockWarnThresholdMs {
				slog.Warn("openai_token_lock_wait_high", "wait_ms", totalWaitMs, "attempts", i+1)
			}
			return token, nil
		}

		if wait < openAILockMaxWait {
			wait *= 2
			if wait > openAILockMaxWait {
				wait = openAILockMaxWait
			}
		}
	}

	p.metrics.lockWaitMiss.Add(1)
	if totalWaitMs >= openAILockWarnThresholdMs {
		slog.Warn("openai_token_lock_wait_high", "wait_ms", totalWaitMs, "attempts", openAILockMaxAttempts)
	}
	return "", nil
}

func jitterLockWait(base time.Duration) time.Duration {
	if base <= 0 {
		return 0
	}
	minFactor := 1 - openAILockJitterRatio
	maxFactor := 1 + openAILockJitterRatio
	factor := minFactor + rand.Float64()*(maxFactor-minFactor)
	return time.Duration(float64(base) * factor)
}
