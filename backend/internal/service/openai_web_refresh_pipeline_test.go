package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type openAIWebRefreshPipelineTokenCache struct {
	mu           sync.Mutex
	tokens       map[string]string
	lockAcquired bool
}

func newOpenAIWebRefreshPipelineTokenCache() *openAIWebRefreshPipelineTokenCache {
	return &openAIWebRefreshPipelineTokenCache{
		tokens:       make(map[string]string),
		lockAcquired: true,
	}
}

func (c *openAIWebRefreshPipelineTokenCache) GetAccessToken(ctx context.Context, cacheKey string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tokens[cacheKey], nil
}

func (c *openAIWebRefreshPipelineTokenCache) SetAccessToken(ctx context.Context, cacheKey string, token string, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tokens[cacheKey] = token
	return nil
}

func (c *openAIWebRefreshPipelineTokenCache) DeleteAccessToken(ctx context.Context, cacheKey string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.tokens, cacheKey)
	return nil
}

func (c *openAIWebRefreshPipelineTokenCache) AcquireRefreshLock(ctx context.Context, cacheKey string, ttl time.Duration) (bool, error) {
	return c.lockAcquired, nil
}

func (c *openAIWebRefreshPipelineTokenCache) ReleaseRefreshLock(ctx context.Context, cacheKey string) error {
	return nil
}

type openAIWebRefreshPipelineAccountRepo struct {
	account *Account
}

func (r *openAIWebRefreshPipelineAccountRepo) Create(ctx context.Context, account *Account) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if r.account != nil && r.account.ID == id {
		return r.account, nil
	}
	return nil, errors.New("account not found")
}
func (r *openAIWebRefreshPipelineAccountRepo) GetByIDs(ctx context.Context, ids []int64) ([]*Account, error) {
	var result []*Account
	for _, id := range ids {
		if r.account != nil && r.account.ID == id {
			result = append(result, r.account)
		}
	}
	return result, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ExistsByID(ctx context.Context, id int64) (bool, error) {
	return r.account != nil && r.account.ID == id, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) GetByCRSAccountID(ctx context.Context, crsAccountID string) (*Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListCRSAccountIDs(ctx context.Context) (map[string]int64, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) FindByExtraField(ctx context.Context, key string, value any) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) Update(ctx context.Context, account *Account) error {
	r.account = account
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) Delete(ctx context.Context, id int64) error { return nil }
func (r *openAIWebRefreshPipelineAccountRepo) List(ctx context.Context, params pagination.PaginationParams) ([]Account, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters AccountListFilters) ([]Account, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListAllWithFilters(ctx context.Context, filters AccountListFilters) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListByGroup(ctx context.Context, groupID int64) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListActive(ctx context.Context) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListOAuthRefreshCandidates(ctx context.Context) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListByPlatform(ctx context.Context, platform string) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) UpdateLastUsed(ctx context.Context, id int64) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) BatchUpdateLastUsed(ctx context.Context, updates map[int64]time.Time) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) SetError(ctx context.Context, id int64, errorMsg string) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ClearError(ctx context.Context, id int64) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) SetSchedulable(ctx context.Context, id int64, schedulable bool) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) AutoPauseExpiredAccounts(ctx context.Context, now time.Time) (int64, error) {
	return 0, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) BindGroups(ctx context.Context, accountID int64, groupIDs []int64) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListSchedulable(ctx context.Context) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListSchedulableByGroupID(ctx context.Context, groupID int64) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListSchedulableByPlatform(ctx context.Context, platform string) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListSchedulableByPlatforms(ctx context.Context, platforms []string) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListSchedulableByGroupIDAndPlatforms(ctx context.Context, groupID int64, platforms []string) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListSchedulableUngroupedByPlatforms(ctx context.Context, platforms []string) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListModelAvailabilityCandidates(ctx context.Context, groupID *int64, platforms []string, includeGrouped bool) ([]Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) SetRateLimited(ctx context.Context, id int64, resetAt time.Time) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) SetModelRateLimit(ctx context.Context, id int64, scope string, resetAt time.Time, reason ...string) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) SetOverloaded(ctx context.Context, id int64, until time.Time) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) SetTempUnschedulable(ctx context.Context, id int64, until time.Time, reason string) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ClearTempUnschedulable(ctx context.Context, id int64) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ClearRateLimit(ctx context.Context, id int64) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ClearAntigravityQuotaScopes(ctx context.Context, id int64) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ClearModelRateLimits(ctx context.Context, id int64) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ClearModelRateLimit(_ context.Context, id int64, scope string) error {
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
func (r *openAIWebRefreshPipelineAccountRepo) UpdateSessionWindow(ctx context.Context, id int64, start, end *time.Time, status string) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) UpdateSessionWindowEnd(ctx context.Context, id int64, end time.Time) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) UpdateExtra(ctx context.Context, id int64, updates map[string]any) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) BulkUpdate(ctx context.Context, ids []int64, updates AccountBulkUpdate) (int64, error) {
	return 0, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) IncrementQuotaUsed(ctx context.Context, id int64, amount float64) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ResetQuotaUsed(ctx context.Context, id int64) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ResetQuotaUsedAndClearRateLimitCooldown(ctx context.Context, id int64) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) RevertProxyFallback(ctx context.Context, accountID int64) error {
	return nil
}
func (r *openAIWebRefreshPipelineAccountRepo) ListShadowsByParent(ctx context.Context, parentID int64) ([]*Account, error) {
	return nil, nil
}
func (r *openAIWebRefreshPipelineAccountRepo) UpdateCredentials(ctx context.Context, id int64, credentials map[string]any) error {
	if r.account == nil {
		r.account = &Account{ID: id, Platform: PlatformOpenAI}
	}
	r.account.Credentials = cloneCredentials(credentials)
	return nil
}

func (r *openAIWebRefreshPipelineAccountRepo) UpdateOpenAIOAuthCredentialsIfUnchanged(ctx context.Context, id int64, expectedType string, expected map[string]any, proxyID *int64, credentials map[string]any) (bool, error) {
	if r.account == nil || r.account.ID != id || r.account.Type != expectedType ||
		!reflect.DeepEqual(r.account.ProxyID, proxyID) || !reflect.DeepEqual(r.account.Credentials, expected) {
		return false, nil
	}
	return true, r.UpdateCredentials(ctx, id, credentials)
}

type openAIWebRefreshPipelineExecutor struct {
	called               bool
	refreshedCredentials map[string]any
}

func (e *openAIWebRefreshPipelineExecutor) CacheKey(account *Account) string {
	return OpenAITokenCacheKey(account)
}

func (e *openAIWebRefreshPipelineExecutor) CanRefresh(account *Account) bool {
	return IsOpenAIWebAccount(account)
}

func (e *openAIWebRefreshPipelineExecutor) NeedsRefresh(account *Account, refreshWindow time.Duration) bool {
	return openAIAccountNeedsRefreshForProvider(account, refreshWindow)
}

func (e *openAIWebRefreshPipelineExecutor) Refresh(ctx context.Context, account *Account) (map[string]any, error) {
	e.called = true
	return cloneCredentials(e.refreshedCredentials), nil
}

func openAIWebRefreshPipelineAccount(credentials map[string]any) *Account {
	return &Account{
		ID:          3001,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: credentials,
	}
}

func TestOpenAIWebRefreshPipelineClearModelRateLimit(t *testing.T) {
	limits := map[string]any{"model-a": "limit-a", "model-b": "limit-b"}
	account := &Account{ID: 3001, Extra: map[string]any{modelRateLimitsKey: limits, "other": "value"}}
	repo := &openAIWebRefreshPipelineAccountRepo{account: account}
	ctx := context.Background()

	require.NoError(t, repo.ClearModelRateLimit(ctx, 999, " \t "))
	require.ErrorIs(t, repo.ClearModelRateLimit(ctx, 999, "model-a"), ErrAccountNotFound)
	require.Len(t, limits, 2)
	require.NoError(t, repo.ClearModelRateLimit(ctx, account.ID, " model-a "))
	require.Equal(t, map[string]any{"model-b": "limit-b"}, account.Extra[modelRateLimitsKey])
	require.Equal(t, "value", account.Extra["other"])
	require.NoError(t, repo.ClearModelRateLimit(ctx, account.ID, "model-a"))
	require.Equal(t, map[string]any{"model-b": "limit-b"}, account.Extra[modelRateLimitsKey])

	account.Extra = nil
	require.NoError(t, repo.ClearModelRateLimit(ctx, account.ID, "model-b"))
	repo.account = nil
	require.ErrorIs(t, repo.ClearModelRateLimit(ctx, account.ID, "model-b"), ErrAccountNotFound)
}

func TestOpenAITokenProviderRefreshesOpenAIWebAccountWithRefreshToken(t *testing.T) {
	tests := []struct {
		name      string
		expiresAt any
		session   map[string]any
	}{
		{name: "expired", expiresAt: time.Now().Add(-time.Minute).Format(time.RFC3339)},
		{name: "missing"},
		{name: "invalid", expiresAt: "not-a-time"},
		{name: "invalid session expires_at", session: map[string]any{"expires_at": "not-a-time"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			cache := newOpenAIWebRefreshPipelineTokenCache()
			credentials := map[string]any{
				"access_token":  "old-access",
				"refresh_token": "refresh-1",
				"client_id":     "client-1",
			}
			if tt.expiresAt != nil {
				credentials["expires_at"] = tt.expiresAt
			}
			if tt.session != nil {
				credentials["session"] = tt.session
			}
			account := openAIWebRefreshPipelineAccount(credentials)
			staleSnapshot := snapshotOAuthRefreshAccount(account)
			repo := &openAIWebRefreshPipelineAccountRepo{account: account}
			executor := &openAIWebRefreshPipelineExecutor{
				refreshedCredentials: map[string]any{
					"access_token":  "new-access",
					"refresh_token": "refresh-1",
					"client_id":     "client-1",
					"expires_at":    time.Now().Add(time.Hour).Format(time.RFC3339),
				},
			}
			refreshAPI := NewOAuthRefreshAPI(repo, cache)
			provider := NewOpenAITokenProvider(repo, cache, nil)
			provider.SetRefreshAPI(refreshAPI, executor)

			token, err := provider.GetAccessToken(ctx, account)

			require.NoError(t, err)
			require.Equal(t, "new-access", token)
			require.True(t, executor.called)

			// A concurrent cache writer can still publish the previous access token.
			require.NoError(t, cache.SetAccessToken(ctx, OpenAITokenCacheKey(staleSnapshot), "old-access", time.Hour))
			executor.called = false
			token, err = provider.GetAccessToken(ctx, staleSnapshot)
			require.NoError(t, err)
			require.Equal(t, "new-access", token)
			require.False(t, executor.called)
		})
	}
}

func TestOpenAITokenRefresher_CanRefreshWeb(t *testing.T) {
	refresher := &OpenAITokenRefresher{}

	require.True(t, refresher.CanRefresh(&Account{Platform: PlatformOpenAI, Type: AccountTypeWeb}))
	require.False(t, refresher.CanRefresh(&Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}))
}

func TestOpenAITokenRefresher_NeedsRefreshWeb(t *testing.T) {
	refresher := &OpenAITokenRefresher{}
	refreshWindow := 3 * time.Minute

	tests := []struct {
		name        string
		credentials map[string]any
		want        bool
	}{
		{
			name: "no refresh token",
			credentials: map[string]any{
				"access_token": "access-token",
				"expires_at":   time.Now().Add(-time.Minute).Format(time.RFC3339),
			},
			want: false,
		},
		{
			name: "expired with refresh token",
			credentials: map[string]any{
				"access_token":  "access-token",
				"refresh_token": "refresh-token",
				"expires_at":    time.Now().Add(-time.Minute).Format(time.RFC3339),
			},
			want: true,
		},
		{
			name: "within refresh window with refresh token",
			credentials: map[string]any{
				"access_token":  "access-token",
				"refresh_token": "refresh-token",
				"expires_at":    time.Now().Add(time.Minute).Format(time.RFC3339),
			},
			want: true,
		},
		{
			name: "outside refresh window with refresh token",
			credentials: map[string]any{
				"access_token":  "access-token",
				"refresh_token": "refresh-token",
				"expires_at":    time.Now().Add(time.Hour).Format(time.RFC3339),
			},
			want: false,
		},
		{
			name: "missing expires_at with refresh token",
			credentials: map[string]any{
				"access_token":  "access-token",
				"refresh_token": "refresh-token",
			},
			want: true,
		},
		{
			name: "invalid expires_at with refresh token",
			credentials: map[string]any{
				"access_token":  "access-token",
				"refresh_token": "refresh-token",
				"expires_at":    "not-a-time",
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			account := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: tt.credentials}
			require.Equal(t, tt.want, refresher.NeedsRefresh(account, refreshWindow))
		})
	}
}

type openAIWebRefreshPipelineOAuthClient struct {
	accessToken  string
	refreshToken string
	expiresIn    int
	usedRefresh  string
	usedClientID string
}

func (c *openAIWebRefreshPipelineOAuthClient) ExchangeCode(ctx context.Context, code, codeVerifier, redirectURI, proxyURL, clientID string) (*openai.TokenResponse, error) {
	return nil, nil
}

func (c *openAIWebRefreshPipelineOAuthClient) RefreshToken(ctx context.Context, refreshToken, proxyURL string) (*openai.TokenResponse, error) {
	return c.RefreshTokenWithClientID(ctx, refreshToken, proxyURL, "")
}

func (c *openAIWebRefreshPipelineOAuthClient) RefreshTokenWithClientID(ctx context.Context, refreshToken, proxyURL string, clientID string) (*openai.TokenResponse, error) {
	c.usedRefresh = refreshToken
	c.usedClientID = clientID
	return &openai.TokenResponse{
		AccessToken:  c.accessToken,
		RefreshToken: c.refreshToken,
		ExpiresIn:    int64(c.expiresIn),
	}, nil
}

func TestOpenAITokenRefresherRejectsChatGPTWebOAuthClient(t *testing.T) {
	client := &openAIWebRefreshPipelineOAuthClient{}
	oauthService := NewOpenAIOAuthService(nil, client)
	refresher := NewOpenAITokenRefresher(oauthService, nil)
	account := &Account{
		ID:       44,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"access_token":  "old-access",
			"refresh_token": "chatgpt-refresh",
			"client_id":     openai.ChatGPTWebOAuthClientID,
		},
	}

	credentials, err := refresher.Refresh(context.Background(), account)

	require.Nil(t, credentials)
	require.Error(t, err)
	require.Contains(t, err.Error(), "OPENAI_OAUTH_REAUTH_REQUIRED")
	require.Empty(t, client.usedRefresh, "chatgpt web oauth client must not use refresh-token renewal")
}

func TestOpenAITokenRefresher_RefreshWebPlatformOAuthClientAllowsRefresh(t *testing.T) {
	client := &openAIWebRefreshPipelineOAuthClient{
		accessToken: "new-access",
		expiresIn:   3600,
	}
	oauthService := NewOpenAIOAuthService(nil, client)
	refresher := NewOpenAITokenRefresher(oauthService, nil)
	account := &Account{
		ID:       45,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"access_token":  "old-access",
			"refresh_token": "platform-refresh",
			"client_id":     openai.WebOAuthClientID,
		},
	}

	credentials, err := refresher.Refresh(context.Background(), account)

	require.NoError(t, err)
	require.Equal(t, "new-access", credentials["access_token"])
	require.Equal(t, "platform-refresh", client.usedRefresh)
	require.Equal(t, openai.WebOAuthClientID, client.usedClientID)
}

func TestOpenAITokenRefresher_RefreshWebMergesOAuthCredentials(t *testing.T) {
	client := &openAIWebRefreshPipelineOAuthClient{
		accessToken: "new-access",
		expiresIn:   3600,
	}
	oauthService := NewOpenAIOAuthService(nil, client)
	refresher := NewOpenAITokenRefresher(oauthService, nil)
	account := &Account{
		ID:       42,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"access_token":  "old-access",
			"refresh_token": "old-refresh",
			"client_id":     "client-1",
			"custom":        "keep-me",
		},
	}

	credentials, err := refresher.Refresh(context.Background(), account)

	require.NoError(t, err)
	require.Equal(t, "new-access", credentials["access_token"])
	require.Equal(t, "old-refresh", credentials["refresh_token"], "empty refresh response must not overwrite old refresh_token")
	require.Equal(t, "client-1", credentials["client_id"])
	require.Equal(t, "keep-me", credentials["custom"])
	require.Equal(t, "old-refresh", client.usedRefresh)
	require.Equal(t, "client-1", client.usedClientID)
}

func TestOpenAITokenRefresher_RefreshWebDefaultsMissingClientIDToPlatformOAuthClient(t *testing.T) {
	client := &openAIWebRefreshPipelineOAuthClient{
		accessToken: "new-access",
		expiresIn:   3600,
	}
	oauthService := NewOpenAIOAuthService(nil, client)
	refresher := NewOpenAITokenRefresher(oauthService, nil)
	account := &Account{
		ID:       43,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"access_token":  "old-access",
			"refresh_token": "old-refresh",
		},
	}

	credentials, err := refresher.Refresh(context.Background(), account)

	require.NoError(t, err)
	require.Equal(t, "old-refresh", client.usedRefresh)
	require.Equal(t, openai.WebOAuthClientID, client.usedClientID)
	require.Equal(t, openai.WebOAuthClientID, credentials["client_id"])
}
