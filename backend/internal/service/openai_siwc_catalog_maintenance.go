package service

import (
	"context"
	"log/slog"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type siwcCatalogRetryState struct {
	epoch       string
	attempt     int
	nextAttempt time.Time
}

// Catalog maintenance shares the existing bounded OAuth account scan and worker
// pool, but does not require or manufacture an access-token refresh.
func (s *TokenRefreshService) needsSIWCModelCatalogMaintenance(account *Account) bool {
	return s != nil && s.refreshAPI != nil && s.refreshAPI.siwcModelCatalogRefresherFunc() != nil && account != nil && account.IsOpenAISiwc() && account.IsActive() && ValidateOpenAISiwcInferenceAccount(account) == nil && openAISiwcModelCatalogSnapshot(account) == nil
}

func (s *TokenRefreshService) maintainSIWCModelCatalog(ctx context.Context, account *Account, state *tokenRefreshProviderState) {
	if !s.needsSIWCModelCatalogMaintenance(account) || ctx.Err() != nil {
		return
	}
	refresh := s.refreshAPI.siwcModelCatalogRefresherFunc()
	if refresh == nil {
		return
	}
	epoch := OpenAISiwcCredentialEpoch(account)
	now := time.Now()
	s.siwcCatalogRetryMu.Lock()
	if s.siwcCatalogRetries == nil {
		s.siwcCatalogRetries = make(map[int64]siwcCatalogRetryState)
	}
	retry := s.siwcCatalogRetries[account.ID]
	if retry.epoch == epoch && now.Before(retry.nextAttempt) {
		s.siwcCatalogRetryMu.Unlock()
		return
	}
	if retry.epoch != epoch {
		retry = siwcCatalogRetryState{epoch: epoch}
	}
	if len(s.siwcCatalogRetries) >= 4096 {
		for id := range s.siwcCatalogRetries {
			delete(s.siwcCatalogRetries, id)
			break
		}
	}
	retry.attempt++
	retry.nextAttempt = now.Add(30 * time.Second)
	s.siwcCatalogRetries[account.ID] = retry
	s.siwcCatalogRetryMu.Unlock()

	attemptCtx, cancel := context.WithTimeout(ctx, min(s.attemptTimeout(), 30*time.Second))
	defer cancel()
	release, err := state.acquire(attemptCtx)
	if err == nil {
		defer release()
		var releaseRate func()
		releaseRate, err = state.acquireRate(attemptCtx)
		if err == nil {
			defer releaseRate()
			err = refresh(attemptCtx, account)
		}
	}
	s.siwcCatalogRetryMu.Lock()
	if err == nil {
		delete(s.siwcCatalogRetries, account.ID)
	} else {
		backoff := time.Minute * time.Duration(1<<min(retry.attempt-1, 4))
		retry.nextAttempt = time.Now().Add(backoff)
		s.siwcCatalogRetries[account.ID] = retry
	}
	s.siwcCatalogRetryMu.Unlock()
	if err != nil && ctx.Err() == nil {
		reason := infraerrors.Reason(err)
		if reason == "" {
			reason = "catalog_request_failed"
		}
		slog.Warn("siwc_model_catalog_maintenance_failed", "account_id", account.ID, "reason", reason)
	}
}
