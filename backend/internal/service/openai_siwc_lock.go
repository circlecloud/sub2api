package service

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/google/uuid"
)

// OwnedOAuthRefreshLockCache releases a distributed lease only while its owner matches.
type OwnedOAuthRefreshLockCache interface {
	AcquireOwnedRefreshLock(context.Context, string, string, time.Duration) (bool, error)
	ReleaseOwnedRefreshLock(context.Context, string, string) error
}

func (api *OAuthRefreshAPI) withSIWCLock(ctx context.Context, accountID int64, operation func(context.Context) error) error {
	if api == nil || api.accountRepo == nil || accountID <= 0 {
		return errors.New("SIWC account coordination is unavailable")
	}
	key := "openai:siwc:lock:" + strconv.FormatInt(accountID, 10)
	return api.withSIWCLease(ctx, key, api.getLocalLock(key), operation)
}

func (api *OAuthRefreshAPI) withSIWCLease(ctx context.Context, key string, local *contextMutex, operation func(context.Context) error) error {
	owned, ok := api.tokenCache.(OwnedOAuthRefreshLockCache)
	if !ok {
		return infraerrors.New(http.StatusServiceUnavailable, "OPENAI_SIWC_REFRESH_LOCK_UNAVAILABLE", "SIWC requires a distributed refresh lock with ownership")
	}
	// Lock waiting and all upstream calls have a bound strictly below the lease.
	waitCtx, cancelWait := context.WithTimeout(ctx, 45*time.Second)
	defer cancelWait()
	if local != nil {
		if err := local.Lock(waitCtx); err != nil {
			return err
		}
		defer local.Unlock()
	}
	owner := uuid.NewString()
	ttl := api.lockTTL
	if ttl < 60*time.Second {
		return infraerrors.New(http.StatusServiceUnavailable, "OPENAI_SIWC_REFRESH_LEASE_INVALID", "SIWC refresh lock lease is too short")
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		acquired, err := owned.AcquireOwnedRefreshLock(waitCtx, key, owner, ttl)
		if err != nil {
			return infraerrors.New(http.StatusServiceUnavailable, "OPENAI_SIWC_REFRESH_LOCK_UNAVAILABLE", "SIWC distributed refresh lock is unavailable")
		}
		if acquired {
			break
		}
		select {
		case <-waitCtx.Done():
			return waitCtx.Err()
		case <-ticker.C:
		}
	}
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = owned.ReleaseOwnedRefreshLock(releaseCtx, key, owner)
	}()
	attemptCtx, cancelAttempt := context.WithTimeout(ctx, ttl-15*time.Second)
	defer cancelAttempt()
	return operation(attemptCtx)
}
