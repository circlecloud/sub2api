package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

func cloneCredentials(in map[string]any) map[string]any {
	return cloneOpenAIWebCredentials(in)
}

type kiroTokenCacheStub struct {
	tokens          map[string]string
	setTokens       map[string]string
	setTTLs         map[string]time.Duration
	lockResult      bool
	lockErr         error
	getCalls        int
	setCalls        int
	lockCalls       int
	releaseCalls    int
	deleteTokenCall int
}

func newKiroTokenCacheStub() *kiroTokenCacheStub {
	return &kiroTokenCacheStub{
		tokens:     map[string]string{},
		setTokens:  map[string]string{},
		setTTLs:    map[string]time.Duration{},
		lockResult: true,
	}
}

func (c *kiroTokenCacheStub) GetAccessToken(_ context.Context, key string) (string, error) {
	c.getCalls++
	return c.tokens[key], nil
}

func (c *kiroTokenCacheStub) SetAccessToken(_ context.Context, key string, token string, ttl time.Duration) error {
	c.setCalls++
	c.setTokens[key] = token
	c.setTTLs[key] = ttl
	return nil
}

func (c *kiroTokenCacheStub) DeleteAccessToken(context.Context, string) error {
	c.deleteTokenCall++
	return nil
}

func (c *kiroTokenCacheStub) AcquireRefreshLock(context.Context, string, time.Duration) (bool, error) {
	c.lockCalls++
	return c.lockResult, c.lockErr
}

func (c *kiroTokenCacheStub) ReleaseRefreshLock(context.Context, string) error {
	c.releaseCalls++
	return nil
}

type kiroTempUnschedCacheStub struct {
	state *TempUnschedState
	id    int64
}

func (c *kiroTempUnschedCacheStub) SetTempUnsched(_ context.Context, accountID int64, state *TempUnschedState) error {
	c.id = accountID
	c.state = state
	return nil
}

func (c *kiroTempUnschedCacheStub) GetTempUnsched(context.Context, int64) (*TempUnschedState, error) {
	return nil, nil
}

func (c *kiroTempUnschedCacheStub) DeleteTempUnsched(context.Context, int64) error { return nil }

type kiroAccountRepoStub struct {
	account           *Account
	updateCredentials int
	updatedCreds      map[string]any
	tempUnschedCalls  int
	tempUnschedID     int64
	tempUnschedUntil  time.Time
	tempUnschedReason string
	setErrorCalls     int
	setErrorID        int64
	setErrorMessage   string
}

func (r *kiroAccountRepoStub) GetByID(_ context.Context, _ int64) (*Account, error) {
	return r.account, nil
}
func (r *kiroAccountRepoStub) UpdateCredentials(_ context.Context, id int64, credentials map[string]any) error {
	r.updateCredentials++
	if r.account == nil || r.account.ID != id {
		r.account = &Account{ID: id}
	}
	r.updatedCreds = cloneCredentials(credentials)
	r.account.Credentials = cloneCredentials(credentials)
	return nil
}
func (r *kiroAccountRepoStub) Create(context.Context, *Account) error                { return nil }
func (r *kiroAccountRepoStub) ExistsByID(context.Context, int64) (bool, error)       { return true, nil }
func (r *kiroAccountRepoStub) GetByIDs(context.Context, []int64) ([]*Account, error) { return nil, nil }
func (r *kiroAccountRepoStub) GetByCRSAccountID(context.Context, string) (*Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) ListCRSAccountIDs(context.Context) (map[string]int64, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) FindByExtraField(context.Context, string, any) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) Update(context.Context, *Account) error { return nil }
func (r *kiroAccountRepoStub) Delete(context.Context, int64) error    { return nil }
func (r *kiroAccountRepoStub) List(context.Context, pagination.PaginationParams) ([]Account, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *kiroAccountRepoStub) ListWithFilters(context.Context, pagination.PaginationParams, AccountListFilters) ([]Account, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *kiroAccountRepoStub) ListAllWithFilters(context.Context, AccountListFilters) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) ListByGroup(context.Context, int64) ([]Account, error) { return nil, nil }
func (r *kiroAccountRepoStub) ListActive(context.Context) ([]Account, error)         { return nil, nil }
func (r *kiroAccountRepoStub) ListOAuthRefreshCandidates(context.Context) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) ListByPlatform(context.Context, string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) ListShadowsByParent(context.Context, int64) ([]*Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) UpdateLastUsed(context.Context, int64) error { return nil }
func (r *kiroAccountRepoStub) BatchUpdateLastUsed(context.Context, map[int64]time.Time) error {
	return nil
}
func (r *kiroAccountRepoStub) SetError(_ context.Context, id int64, message string) error {
	r.setErrorCalls++
	r.setErrorID = id
	r.setErrorMessage = message
	return nil
}
func (r *kiroAccountRepoStub) ClearError(context.Context, int64) error           { return nil }
func (r *kiroAccountRepoStub) SetSchedulable(context.Context, int64, bool) error { return nil }
func (r *kiroAccountRepoStub) AutoPauseExpiredAccounts(context.Context, time.Time) (int64, error) {
	return 0, nil
}
func (r *kiroAccountRepoStub) BindGroups(context.Context, int64, []int64) error   { return nil }
func (r *kiroAccountRepoStub) ListSchedulable(context.Context) ([]Account, error) { return nil, nil }
func (r *kiroAccountRepoStub) ListSchedulableByGroupID(context.Context, int64) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) ListSchedulableByPlatform(context.Context, string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) ListSchedulableByGroupIDAndPlatform(context.Context, int64, string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) ListSchedulableByPlatforms(context.Context, []string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) ListSchedulableByGroupIDAndPlatforms(context.Context, int64, []string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) ListSchedulableUngroupedByPlatform(context.Context, string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) ListSchedulableUngroupedByPlatforms(context.Context, []string) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) ListModelAvailabilityCandidates(context.Context, *int64, []string, bool) ([]Account, error) {
	return nil, nil
}
func (r *kiroAccountRepoStub) SetRateLimited(context.Context, int64, time.Time) error { return nil }
func (r *kiroAccountRepoStub) SetModelRateLimit(context.Context, int64, string, time.Time, ...string) error {
	return nil
}
func (r *kiroAccountRepoStub) SetOverloaded(context.Context, int64, time.Time) error { return nil }
func (r *kiroAccountRepoStub) SetTempUnschedulable(_ context.Context, id int64, until time.Time, reason string) error {
	r.tempUnschedCalls++
	r.tempUnschedID = id
	r.tempUnschedUntil = until
	r.tempUnschedReason = reason
	return nil
}
func (r *kiroAccountRepoStub) ClearTempUnschedulable(context.Context, int64) error      { return nil }
func (r *kiroAccountRepoStub) ClearRateLimit(context.Context, int64) error              { return nil }
func (r *kiroAccountRepoStub) ClearAntigravityQuotaScopes(context.Context, int64) error { return nil }
func (r *kiroAccountRepoStub) ClearModelRateLimits(context.Context, int64) error {
	return errors.New("unused")
}
func (r *kiroAccountRepoStub) ClearModelRateLimit(_ context.Context, id int64, scope string) error {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return nil
	}
	if r.account == nil || r.account.ID != id {
		return ErrAccountNotFound
	}
	limits, _ := r.account.Extra[modelRateLimitsKey].(map[string]any)
	delete(limits, scope)
	return nil
}
func (r *kiroAccountRepoStub) UpdateSessionWindow(context.Context, int64, *time.Time, *time.Time, string) error {
	return nil
}
func (r *kiroAccountRepoStub) UpdateSessionWindowEnd(context.Context, int64, time.Time) error {
	return nil
}
func (r *kiroAccountRepoStub) UpdateExtra(context.Context, int64, map[string]any) error { return nil }
func (r *kiroAccountRepoStub) BulkUpdate(context.Context, []int64, AccountBulkUpdate) (int64, error) {
	return 0, nil
}
func (r *kiroAccountRepoStub) IncrementQuotaUsed(context.Context, int64, float64) error { return nil }
func (r *kiroAccountRepoStub) ResetQuotaUsedAndClearRateLimitCooldown(context.Context, int64) error {
	return nil
}
func (r *kiroAccountRepoStub) RevertProxyFallback(context.Context, int64) error { return nil }

func TestKiroTokenProvider_GetAccessTokenFromCacheFirst(t *testing.T) {
	cache := newKiroTokenCacheStub()
	cache.tokens["kiro:token:9"] = "cached-access"
	provider := NewKiroTokenProvider(nil, cache)
	account := &Account{
		ID:          9,
		Platform:    PlatformKiro,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "db-access"},
	}

	token, err := provider.GetAccessToken(context.Background(), account)

	require.NoError(t, err)
	require.Equal(t, "cached-access", token)
	require.Equal(t, 0, cache.lockCalls)
}

func TestKiroTokenProvider_GetAccessTokenCachesWithSingleSkew(t *testing.T) {
	cache := newKiroTokenCacheStub()
	provider := NewKiroTokenProvider(nil, cache)
	now := time.Now()
	account := &Account{ID: 12, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
		"access_token": "db-access",
		"expires_at":   strconv.FormatInt(now.Add(time.Hour).Unix(), 10),
	}}

	token, err := provider.GetAccessToken(context.Background(), account)

	require.NoError(t, err)
	require.Equal(t, "db-access", token)
	ttl := cache.setTTLs["kiro:token:12"]
	require.GreaterOrEqual(t, ttl, time.Hour-kiroTokenCacheSkew-2*time.Second)
	require.LessOrEqual(t, ttl, time.Hour-kiroTokenCacheSkew)
}

func TestKiroTokenProvider_GetAccessTokenRefreshesExpiredToken(t *testing.T) {
	oldRefreshToken := kiroTestRefreshToken("provider-expired")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "refresh_token", body["grantType"])
		require.Equal(t, oldRefreshToken, body["refreshToken"])
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accessToken":  "new-access",
			"refreshToken": "new-refresh",
			"expiresIn":    3600,
			"tokenType":    "Bearer",
		})
	}))
	defer server.Close()

	expired := strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10)
	account := &Account{ID: 10, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
		"access_token":  "old-access",
		"refresh_token": oldRefreshToken,
		"client_id":     "client-1",
		"client_secret": "secret-1",
		"region":        "us-east-1",
		"expires_at":    expired,
		"profile_arn":   "arn:profile",
	}}
	repo := &kiroAccountRepoStub{account: account}
	cache := newKiroTokenCacheStub()
	svc := NewKiroOAuthService(server.Client())
	svc.oidcBaseURL = server.URL
	refresher := NewKiroTokenRefresher(svc)
	provider := NewKiroTokenProvider(repo, cache)
	provider.SetRefreshAPI(NewOAuthRefreshAPI(repo, cache), refresher)

	token, err := provider.GetAccessToken(context.Background(), account)

	require.NoError(t, err)
	require.Equal(t, "new-access", token)
	require.Equal(t, 1, repo.updateCredentials)
	require.Equal(t, "new-refresh", repo.updatedCreds["refresh_token"])
	require.Equal(t, "arn:profile", repo.updatedCreds["profile_arn"])
	require.Equal(t, "new-access", cache.setTokens["kiro:token:10"])
	require.Equal(t, 1, cache.releaseCalls)
}

func TestKiroTokenProvider_RefreshInfrastructureMissingWithinRefreshWindowUsesExistingToken(t *testing.T) {
	account := &Account{ID: 13, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
		"access_token": "old-access",
		"expires_at":   strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10),
	}}
	repo := &kiroAccountRepoStub{account: account}
	cache := newKiroTokenCacheStub()
	tempCache := &kiroTempUnschedCacheStub{}
	provider := NewKiroTokenProvider(repo, cache)
	provider.SetTempUnschedCache(tempCache)

	token, err := provider.GetAccessToken(context.Background(), account)

	require.NoError(t, err)
	require.Equal(t, "old-access", token)
	require.Equal(t, 0, repo.tempUnschedCalls)
	require.Nil(t, tempCache.state)
	require.Equal(t, "old-access", cache.setTokens["kiro:token:13"])
}

func TestKiroTokenProvider_RefreshInfrastructureMissingExpiredTokenMarksTempUnschedulable(t *testing.T) {
	account := &Account{ID: 14, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
		"access_token": "old-access",
		"expires_at":   strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10),
	}}
	repo := &kiroAccountRepoStub{account: account}
	cache := newKiroTokenCacheStub()
	tempCache := &kiroTempUnschedCacheStub{}
	provider := NewKiroTokenProvider(repo, cache)
	provider.SetTempUnschedCache(tempCache)

	token, err := provider.GetAccessToken(context.Background(), account)

	require.Error(t, err)
	require.Empty(t, token)
	require.Contains(t, err.Error(), "kiro token expired and refresh api is not configured")
	require.Equal(t, 1, repo.tempUnschedCalls)
	require.Equal(t, int64(14), repo.tempUnschedID)
	require.Contains(t, repo.tempUnschedReason, "token refresh failed on request path")
	require.NotNil(t, tempCache.state)
	require.Empty(t, cache.setTokens["kiro:token:14"])
}

func TestKiroTokenProvider_RefreshInfrastructureMissingMissingExpiresAtMarksTempUnschedulable(t *testing.T) {
	account := &Account{ID: 15, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
		"access_token":  "old-access",
		"client_id":     "client-1",
		"client_secret": "secret-1",
	}}
	repo := &kiroAccountRepoStub{account: account}
	cache := newKiroTokenCacheStub()
	tempCache := &kiroTempUnschedCacheStub{}
	provider := NewKiroTokenProvider(repo, cache)
	provider.SetTempUnschedCache(tempCache)

	token, err := provider.GetAccessToken(context.Background(), account)

	require.Error(t, err)
	require.Empty(t, token)
	require.Contains(t, err.Error(), "kiro token expires_at missing and refresh api is not configured")
	require.Equal(t, 1, repo.tempUnschedCalls)
	require.Equal(t, int64(15), repo.tempUnschedID)
	require.Contains(t, repo.tempUnschedReason, "token refresh failed on request path")
	require.NotNil(t, tempCache.state)
	require.Empty(t, cache.setTokens["kiro:token:15"])
}

func TestKiroTokenProvider_MissingExpiresAtRefreshFailureDoesNotCacheOldToken(t *testing.T) {
	account := &Account{ID: 16, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
		"access_token":  "old-access",
		"client_id":     "client-1",
		"client_secret": "secret-1",
	}}
	repo := &kiroAccountRepoStub{account: account}
	cache := newKiroTokenCacheStub()
	tempCache := &kiroTempUnschedCacheStub{}
	provider := NewKiroTokenProvider(repo, cache)
	provider.SetTempUnschedCache(tempCache)
	provider.SetRefreshAPI(NewOAuthRefreshAPI(repo, cache), NewKiroTokenRefresher(NewKiroOAuthService(http.DefaultClient)))

	token, err := provider.GetAccessToken(context.Background(), account)

	require.Error(t, err)
	require.Empty(t, token)
	require.Contains(t, err.Error(), "no refresh token available")
	require.Equal(t, 1, repo.tempUnschedCalls)
	require.Equal(t, int64(16), repo.tempUnschedID)
	require.NotNil(t, tempCache.state)
	require.Empty(t, cache.setTokens["kiro:token:16"])
}

func TestKiroTokenProvider_InvalidGrantMarksAccountErrorWithoutTempUnsched(t *testing.T) {
	tests := []struct {
		name string
		body map[string]any
	}{
		{name: "error only", body: map[string]any{"error": "invalid_grant"}},
		{name: "description without refresh", body: map[string]any{"error": "invalid_grant", "error_description": "grant rejected"}},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldRefreshToken := kiroTestRefreshToken("provider-invalid-grant-" + tt.name)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(tt.body)
			}))
			defer server.Close()

			accountID := int64(17 + i)
			account := &Account{ID: accountID, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
				"access_token":  "old-access",
				"refresh_token": oldRefreshToken,
				"client_id":     "client-1",
				"client_secret": "secret-1",
				"expires_at":    strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10),
			}}
			repo := &kiroAccountRepoStub{account: account}
			cache := newKiroTokenCacheStub()
			tempCache := &kiroTempUnschedCacheStub{}
			svc := NewKiroOAuthService(server.Client())
			svc.oidcBaseURL = server.URL
			provider := NewKiroTokenProvider(repo, cache)
			provider.SetTempUnschedCache(tempCache)
			provider.SetRefreshAPI(NewOAuthRefreshAPI(repo, cache), NewKiroTokenRefresher(svc))

			token, err := provider.GetAccessToken(context.Background(), account)

			require.Error(t, err)
			require.Empty(t, token)
			require.Equal(t, 1, repo.setErrorCalls)
			require.Equal(t, accountID, repo.setErrorID)
			require.Contains(t, repo.setErrorMessage, "invalid_grant")
			require.Equal(t, 0, repo.tempUnschedCalls)
			require.Nil(t, tempCache.state)
			require.Equal(t, 1, cache.deleteTokenCall)
		})
	}
}

func TestKiroTokenProvider_RefreshFailureMarksTempUnschedulable(t *testing.T) {
	oldRefreshToken := kiroTestRefreshToken("provider-failure")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "temporarily_unavailable"})
	}))
	defer server.Close()

	account := &Account{ID: 11, Platform: PlatformKiro, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
		"access_token":  "old-access",
		"refresh_token": oldRefreshToken,
		"client_id":     "client-1",
		"client_secret": "secret-1",
		"expires_at":    strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10),
	}}
	repo := &kiroAccountRepoStub{account: account}
	cache := newKiroTokenCacheStub()
	tempCache := &kiroTempUnschedCacheStub{}
	svc := NewKiroOAuthService(server.Client())
	svc.oidcBaseURL = server.URL
	provider := NewKiroTokenProvider(repo, cache)
	provider.SetTempUnschedCache(tempCache)
	provider.SetRefreshAPI(NewOAuthRefreshAPI(repo, cache), NewKiroTokenRefresher(svc))

	token, err := provider.GetAccessToken(context.Background(), account)

	require.Error(t, err)
	require.Empty(t, token)
	require.Equal(t, 1, repo.tempUnschedCalls)
	require.Equal(t, int64(11), repo.tempUnschedID)
	require.Contains(t, repo.tempUnschedReason, "token refresh failed on request path")
	require.True(t, repo.tempUnschedUntil.After(time.Now()))
	require.NotNil(t, tempCache.state)
	require.Equal(t, int64(11), tempCache.id)
}
