package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

type AntigravityIDETokenRefresher struct{ oauth *AntigravityIDEOAuthService }

func (r *AntigravityIDETokenRefresher) CacheKey(a *Account) string {
	return AntigravityTokenCacheKey(a)
}
func (r *AntigravityIDETokenRefresher) CanRefresh(a *Account) bool { return a.UsesAntigravityIDE() }
func (r *AntigravityIDETokenRefresher) NeedsRefresh(a *Account, window time.Duration) bool {
	if !r.CanRefresh(a) {
		return false
	}
	if accountNeedsAntigravityForceTokenRefresh(a) {
		return true
	}
	expires := a.GetCredentialAsTime("expires_at")
	return expires == nil || time.Until(*expires) <= window
}
func (r *AntigravityIDETokenRefresher) Refresh(ctx context.Context, a *Account) (map[string]any, error) {
	if !r.CanRefresh(a) {
		return nil, errors.New("account no longer uses IDE request mode")
	}
	token, err := r.oauth.RefreshAccountToken(ctx, a)
	if err != nil {
		return nil, err
	}
	return MergeCredentials(a.Credentials, r.oauth.BuildAccountCredentials(token)), nil
}

// AntigravityModeTokenRefresher is the single platform registration for both modes.
type AntigravityModeTokenRefresher struct {
	legacy *AntigravityTokenRefresher
	ide    *AntigravityIDETokenRefresher
}

func NewAntigravityModeTokenRefresher(legacy *AntigravityOAuthService, ide *AntigravityIDEOAuthService) *AntigravityModeTokenRefresher {
	return &AntigravityModeTokenRefresher{legacy: NewAntigravityTokenRefresher(legacy), ide: &AntigravityIDETokenRefresher{oauth: ide}}
}
func (r *AntigravityModeTokenRefresher) CacheKey(a *Account) string { return r.legacy.CacheKey(a) }
func (r *AntigravityModeTokenRefresher) CanRefresh(a *Account) bool { return r.legacy.CanRefresh(a) }
func (r *AntigravityModeTokenRefresher) NeedsRefresh(a *Account, window time.Duration) bool {
	if a.UsesAntigravityIDE() {
		return r.ide.NeedsRefresh(a, antigravityRefreshWindow)
	}
	return r.legacy.NeedsRefresh(a, window)
}
func (r *AntigravityModeTokenRefresher) Refresh(ctx context.Context, a *Account) (map[string]any, error) {
	if a.UsesAntigravityIDE() {
		if r.ide.oauth == nil {
			return nil, errors.New("IDE OAuth service is not configured")
		}
		return r.ide.Refresh(ctx, a)
	}
	return r.legacy.Refresh(ctx, a)
}

type AntigravityIDETokenProvider struct {
	modelsMu    sync.Mutex
	models      map[int64]antigravityIDEModelCacheEntry
	accountRepo AccountRepository
	tokenCache  AntigravityTokenCache
	oauth       *AntigravityIDEOAuthService
	refreshAPI  *OAuthRefreshAPI
	executor    *AntigravityIDETokenRefresher
}

func NewAntigravityIDETokenProvider(repo AccountRepository, cache AntigravityTokenCache, oauth *AntigravityIDEOAuthService, api *OAuthRefreshAPI) *AntigravityIDETokenProvider {
	return &AntigravityIDETokenProvider{accountRepo: repo, tokenCache: cache, oauth: oauth, refreshAPI: api, executor: &AntigravityIDETokenRefresher{oauth: oauth}}
}
func (p *AntigravityIDETokenProvider) GetAccessToken(ctx context.Context, a *Account) (string, error) {
	if !a.UsesAntigravityIDE() {
		return "", errors.New("account does not use IDE request mode")
	}
	if p.tokenCache != nil {
		if token, err := p.tokenCache.GetAccessToken(ctx, AntigravityTokenCacheKey(a)); err == nil && strings.TrimSpace(token) != "" {
			return token, nil
		}
	}
	expires := a.GetCredentialAsTime("expires_at")
	if expires == nil || time.Until(*expires) <= antigravityTokenRefreshSkew {
		latest, err := p.refreshAccount(ctx, a, false)
		if err != nil {
			return "", err
		}
		*a = *latest
	}
	token := strings.TrimSpace(a.GetCredential("access_token"))
	if token == "" {
		return "", errors.New("IDE access_token is missing")
	}
	if p.tokenCache != nil {
		ttl := 30 * time.Minute
		if expires := a.GetCredentialAsTime("expires_at"); expires != nil {
			ttl = time.Until(*expires) - antigravityTokenCacheSkew
			if ttl <= 0 {
				ttl = time.Minute
			}
		}
		_ = p.tokenCache.SetAccessToken(ctx, AntigravityTokenCacheKey(a), token, ttl)
	}
	return token, nil
}

type forcedAntigravityIDERefresh struct {
	*AntigravityIDETokenRefresher
	previousToken string
}

func (r forcedAntigravityIDERefresh) NeedsRefresh(a *Account, _ time.Duration) bool {
	return r.CanRefresh(a) && a.GetCredential("access_token") == r.previousToken
}

func (p *AntigravityIDETokenProvider) refreshAccount(ctx context.Context, a *Account, force bool) (*Account, error) {
	if !a.UsesAntigravityIDE() {
		return nil, errors.New("account does not use IDE request mode")
	}
	if p.refreshAPI == nil {
		return nil, errors.New("IDE OAuth refresh API is not configured")
	}
	refreshCtx, cancel := context.WithTimeout(ctx, antigravityRequestRefreshTimeout)
	defer cancel()
	var executor OAuthRefreshExecutor = p.executor
	if force {
		executor = forcedAntigravityIDERefresh{AntigravityIDETokenRefresher: p.executor, previousToken: a.GetCredential("access_token")}
	}
	result, err := p.refreshAPI.RefreshIfNeeded(withOAuthRefreshRequestPath(refreshCtx), a, executor, antigravityTokenRefreshSkew)
	if err != nil {
		return nil, err
	}
	if result == nil || result.LockHeld || result.Account == nil {
		return nil, errors.New("IDE OAuth refresh is already in progress")
	}
	if !result.Account.UsesAntigravityIDE() {
		return nil, errors.New("account request mode changed during IDE refresh")
	}
	if result.Refreshed && p.tokenCache != nil {
		_ = p.tokenCache.DeleteAccessToken(ctx, AntigravityTokenCacheKey(result.Account))
	}
	return result.Account, nil
}

type antigravityIDEManualRefreshKey struct{}

func isAntigravityIDEManualRefresh(ctx context.Context, account *Account) bool {
	return account.UsesAntigravityIDE() && ctx.Value(antigravityIDEManualRefreshKey{}) == true
}

func (p *AntigravityIDETokenProvider) RefreshAccount(ctx context.Context, a *Account) (*Account, error) {
	return p.refreshAccount(context.WithValue(ctx, antigravityIDEManualRefreshKey{}, true), a, true)
}
func (p *AntigravityIDETokenProvider) ForceRefreshAccessToken(ctx context.Context, a *Account) (string, error) {
	latest, err := p.refreshAccount(ctx, a, true)
	if err != nil {
		return "", err
	}
	*a = *latest
	return strings.TrimSpace(a.GetCredential("access_token")), nil
}
func (p *AntigravityIDETokenProvider) GetProjectID(ctx context.Context, a *Account) (string, error) {
	if !a.UsesAntigravityIDE() {
		return "", errors.New("account does not use IDE request mode")
	}
	if project := antigravityIDEConfiguredProjectID(a); project != "" {
		return project, nil
	}
	token, err := p.GetAccessToken(ctx, a)
	if err != nil {
		return "", err
	}
	if project := antigravityIDEConfiguredProjectID(a); project != "" {
		return project, nil
	}
	if p.refreshAPI != nil {
		executor := antigravityIDEProjectRefresher{AntigravityIDETokenRefresher: p.executor}
		result, err := p.refreshAPI.RefreshIfNeeded(withOAuthRefreshRequestPath(ctx), a, executor, 0)
		if err != nil {
			return "", err
		}
		if result == nil || result.LockHeld || result.Account == nil {
			return "", errors.New("IDE project discovery is already in progress")
		}
		if !result.Account.UsesAntigravityIDE() {
			return "", errors.New("account request mode changed during IDE project discovery")
		}
		*a = *result.Account
		if project := antigravityIDEConfiguredProjectID(a); project != "" {
			return project, nil
		}
		return "", errors.New("IDE project_id is missing")
	}
	project, err := p.oauth.FillProjectID(ctx, a, token)
	if err != nil {
		return "", err
	}
	if project == "" {
		return "", errors.New("IDE project_id is missing")
	}
	// Request-local completion must not overwrite a concurrent token rotation.
	// A later locked OAuth refresh persists project discovery with its credentials.
	a.Credentials = MergeCredentials(a.Credentials, map[string]any{"project_id": project})
	return project, nil
}

type antigravityIDEProjectRefresher struct{ *AntigravityIDETokenRefresher }

func (r antigravityIDEProjectRefresher) NeedsRefresh(account *Account, _ time.Duration) bool {
	return r.CanRefresh(account) && antigravityIDEConfiguredProjectID(account) == ""
}
func (r antigravityIDEProjectRefresher) Refresh(ctx context.Context, account *Account) (map[string]any, error) {
	project, err := r.oauth.FillProjectID(ctx, account, account.GetCredential("access_token"))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(project) == "" {
		return nil, errors.New("IDE project_id is missing")
	}
	return MergeCredentials(account.Credentials, map[string]any{"project_id": project}), nil
}

// AntigravityModeTokenProvider preserves the old provider for default-mode management calls.
type AntigravityModeTokenProvider struct {
	legacy *AntigravityTokenProvider
	ide    *AntigravityIDETokenProvider
}

func (p *AntigravityModeTokenProvider) GetAccessToken(ctx context.Context, a *Account) (string, error) {
	if a.UsesAntigravityIDE() {
		return p.ide.GetAccessToken(ctx, a)
	}
	return p.legacy.GetAccessToken(ctx, a)
}
