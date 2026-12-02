package service

import (
	"context"
	"errors"
	"strconv"
	"time"
)

var errKiroOAuthServiceMissing = errors.New("kiro oauth service is nil")

// KiroTokenRefresher implements OAuthRefreshExecutor for Kiro OAuth accounts.
type KiroTokenRefresher struct {
	kiroOAuthService *KiroOAuthService
}

func NewKiroTokenRefresher(kiroOAuthService *KiroOAuthService) *KiroTokenRefresher {
	return &KiroTokenRefresher{kiroOAuthService: kiroOAuthService}
}

func (r *KiroTokenRefresher) CacheKey(account *Account) string {
	return KiroTokenCacheKey(account)
}

func (r *KiroTokenRefresher) CanRefresh(account *Account) bool {
	return account != nil && account.Platform == PlatformKiro && account.Type == AccountTypeOAuth
}

var kiroTokenNow = time.Now

func kiroNeedsTokenRefresh(expiresAt *time.Time, refreshWindow time.Duration) bool {
	if expiresAt == nil {
		return true
	}
	return expiresAt.Sub(kiroTokenNow()) <= refreshWindow
}

func (r *KiroTokenRefresher) NeedsRefresh(account *Account, refreshWindow time.Duration) bool {
	if !r.CanRefresh(account) {
		return false
	}
	return kiroNeedsTokenRefresh(account.GetCredentialAsTime("expires_at"), refreshWindow)
}

func (r *KiroTokenRefresher) Refresh(ctx context.Context, account *Account) (map[string]any, error) {
	if r.kiroOAuthService == nil {
		return nil, errKiroOAuthServiceMissing
	}
	tokenInfo, err := r.kiroOAuthService.RefreshAccountToken(ctx, account)
	if err != nil {
		return nil, err
	}
	newCredentials := r.kiroOAuthService.BuildAccountCredentials(tokenInfo)
	newCredentials = MergeCredentials(account.Credentials, newCredentials)
	return newCredentials, nil
}

func KiroTokenCacheKey(account *Account) string {
	if account == nil {
		return "kiro:token:0"
	}
	return "kiro:token:" + strconv.FormatInt(account.ID, 10)
}
