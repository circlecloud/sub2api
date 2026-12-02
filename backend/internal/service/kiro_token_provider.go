package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

const (
	kiroTokenRefreshSkew       = 3 * time.Minute
	kiroTokenCacheSkew         = 5 * time.Minute
	kiroRequestRefreshTimeout  = 8 * time.Second
	kiroDefaultTokenCacheTTL   = 30 * time.Minute
	kiroExpiredTokenCacheFloor = time.Minute
)

type KiroTokenCache = GeminiTokenCache

// KiroTokenProvider returns valid Kiro OAuth access tokens for request paths.
type KiroTokenProvider struct {
	accountRepo      AccountRepository
	tokenCache       KiroTokenCache
	refreshAPI       *OAuthRefreshAPI
	executor         OAuthRefreshExecutor
	refreshPolicy    ProviderRefreshPolicy
	tempUnschedCache TempUnschedCache
}

func NewKiroTokenProvider(accountRepo AccountRepository, tokenCache KiroTokenCache) *KiroTokenProvider {
	return &KiroTokenProvider{
		accountRepo:   accountRepo,
		tokenCache:    tokenCache,
		refreshPolicy: KiroProviderRefreshPolicy(),
	}
}

func KiroProviderRefreshPolicy() ProviderRefreshPolicy {
	return ProviderRefreshPolicy{
		OnRefreshError: ProviderRefreshErrorReturn,
		OnLockHeld:     ProviderLockHeldUseExistingToken,
		FailureTTL:     0,
	}
}

func (p *KiroTokenProvider) SetRefreshAPI(api *OAuthRefreshAPI, executor OAuthRefreshExecutor) {
	p.refreshAPI = api
	p.executor = executor
}

func (p *KiroTokenProvider) SetRefreshPolicy(policy ProviderRefreshPolicy) {
	p.refreshPolicy = policy
}

func (p *KiroTokenProvider) SetTempUnschedCache(cache TempUnschedCache) {
	p.tempUnschedCache = cache
}

func (p *KiroTokenProvider) GetAccessToken(ctx context.Context, account *Account) (string, error) {
	if account == nil {
		return "", errors.New("account is nil")
	}
	if account.Platform != PlatformKiro {
		return "", errors.New("not a kiro account")
	}
	if account.Type != AccountTypeOAuth {
		return "", errors.New("not a kiro oauth account")
	}

	cacheKey := KiroTokenCacheKey(account)
	if p.tokenCache != nil {
		if token, err := p.tokenCache.GetAccessToken(ctx, cacheKey); err == nil && strings.TrimSpace(token) != "" {
			return token, nil
		}
	}

	expiresAt := account.GetCredentialAsTime("expires_at")
	if kiroNeedsTokenRefresh(expiresAt, kiroTokenRefreshSkew) {
		if p.refreshAPI == nil || p.executor == nil {
			if expiresAt != nil && kiroTokenNow().Before(*expiresAt) {
				slog.Debug("kiro_token_refresh_infra_missing_use_existing", "account_id", account.ID)
			} else {
				err := errors.New("kiro token expired and refresh api is not configured")
				if expiresAt == nil {
					err = errors.New("kiro token expires_at missing and refresh api is not configured")
				}
				p.markTempUnschedulable(account, err)
				return "", err
			}
		} else {
			refreshCtx, cancel := context.WithTimeout(ctx, kiroRequestRefreshTimeout)
			defer cancel()
			result, err := p.refreshAPI.RefreshIfNeeded(withOAuthRefreshRequestPath(refreshCtx), account, p.executor, kiroTokenRefreshSkew)
			if err != nil {
				p.markTempUnschedulable(account, err)
				if p.refreshPolicy.OnRefreshError == ProviderRefreshErrorReturn {
					return "", err
				}
			} else if result.LockHeld {
				if p.refreshPolicy.OnLockHeld == ProviderLockHeldWaitForCache && p.tokenCache != nil {
					if token, cacheErr := p.tokenCache.GetAccessToken(ctx, cacheKey); cacheErr == nil && strings.TrimSpace(token) != "" {
						return token, nil
					}
				}
				slog.Debug("kiro_token_lock_held_use_old", "account_id", account.ID)
			} else if result.Account != nil {
				account = result.Account
				expiresAt = account.GetCredentialAsTime("expires_at")
			}
		}
	}

	accessToken := strings.TrimSpace(account.GetCredential("access_token"))
	if accessToken == "" {
		return "", errors.New("access_token not found in credentials")
	}

	if p.tokenCache != nil {
		latestAccount, isStale := CheckTokenVersion(ctx, account, p.accountRepo)
		if isStale && latestAccount != nil {
			slog.Debug("kiro_token_version_stale_use_latest", "account_id", account.ID)
			accessToken = strings.TrimSpace(latestAccount.GetCredential("access_token"))
			if accessToken == "" {
				return "", errors.New("access_token not found after version check")
			}
			expiresAt = latestAccount.GetCredentialAsTime("expires_at")
		}
		ttl := kiroTokenCacheTTL(expiresAt)
		_ = p.tokenCache.SetAccessToken(ctx, cacheKey, accessToken, ttl)
	}

	return accessToken, nil
}

func isKiroInvalidRefreshTokenError(err error) bool {
	if err == nil {
		return false
	}
	var invalid *KiroInvalidRefreshTokenError
	if errors.As(err, &invalid) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "invalid_grant")
}

func kiroTokenCacheTTL(expiresAt *time.Time) time.Duration {
	if expiresAt == nil {
		return kiroDefaultTokenCacheTTL
	}
	until := time.Until(*expiresAt)
	switch {
	case until > kiroTokenCacheSkew:
		return until - kiroTokenCacheSkew
	case until > 0:
		return until
	default:
		return kiroExpiredTokenCacheFloor
	}
}

func (p *KiroTokenProvider) markTempUnschedulable(account *Account, refreshErr error) {
	if p.accountRepo == nil || account == nil || refreshErr == nil {
		return
	}
	bgCtx := context.Background()
	if isKiroInvalidRefreshTokenError(refreshErr) {
		reason := fmt.Sprintf("kiro refresh token invalid on request path: %v", refreshErr)
		if p.tokenCache != nil {
			_ = p.tokenCache.DeleteAccessToken(bgCtx, KiroTokenCacheKey(account))
		}
		if err := p.accountRepo.SetError(bgCtx, account.ID, reason); err != nil {
			slog.Warn("kiro_token_provider.set_error_failed",
				"account_id", account.ID,
				"error", err,
			)
		}
		return
	}
	now := time.Now()
	until := now.Add(tokenRefreshTempUnschedDuration)
	reason := fmt.Sprintf("token refresh failed on request path: %v", refreshErr)
	if err := p.accountRepo.SetTempUnschedulable(bgCtx, account.ID, until, reason); err != nil {
		slog.Warn("kiro_token_provider.set_temp_unschedulable_failed",
			"account_id", account.ID,
			"error", err,
		)
		return
	}
	slog.Warn("kiro_token_provider.temp_unschedulable_set",
		"account_id", account.ID,
		"until", until.Format(time.RFC3339),
		"reason", reason,
	)
	if p.tempUnschedCache != nil {
		state := &TempUnschedState{
			UntilUnix:       until.Unix(),
			TriggeredAtUnix: now.Unix(),
			ErrorMessage:    reason,
		}
		if err := p.tempUnschedCache.SetTempUnsched(bgCtx, account.ID, state); err != nil {
			slog.Warn("kiro_token_provider.temp_unsched_cache_set_failed",
				"account_id", account.ID,
				"error", err,
			)
		}
	}
}
