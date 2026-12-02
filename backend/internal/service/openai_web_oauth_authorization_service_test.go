package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

func TestOpenAIWebOAuthAuthorizationService_ExchangeCodePreservesWebCredentials(t *testing.T) {
	ctx := context.Background()
	account := &Account{
		ID:       10,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"session": map[string]any{"cookie_header": "a=b"},
		},
	}
	tokenInfo := &OpenAITokenInfo{
		AccessToken:           "access-2",
		RefreshToken:          "refresh-2",
		IDToken:               "id-token-2",
		ClientID:              "client-2",
		ExpiresAt:             time.Now().Add(time.Hour).Unix(),
		Email:                 "web@example.com",
		ChatGPTAccountID:      "chatgpt-account-2",
		ChatGPTUserID:         "chatgpt-user-2",
		OrganizationID:        "organization-2",
		PlanType:              "plus",
		SubscriptionExpiresAt: "2027-01-01T00:00:00Z",
	}
	repo := newFakeOpenAIWebOAuthAuthorizationAccountRepo()
	svc := NewOpenAIWebOAuthAuthorizationService(repo, nil, nil)

	updated, err := svc.applyTokenInfo(ctx, account, tokenInfo)

	require.NoError(t, err)
	require.Equal(t, AccountTypeWeb, updated.Type)
	require.Equal(t, "refresh-2", OpenAIWebRefreshTokenFromAccount(updated))
	require.Equal(t, "a=b", sessionCookieHeader(updated))
	require.Equal(t, "id-token-2", updated.GetCredential("id_token"))
	require.Equal(t, "web@example.com", updated.GetCredential("email"))
	require.Equal(t, "chatgpt-account-2", updated.GetCredential("chatgpt_account_id"))
	require.Equal(t, "chatgpt-user-2", updated.GetCredential("chatgpt_user_id"))
	require.Equal(t, "organization-2", updated.GetCredential("organization_id"))
	require.Equal(t, "plus", updated.GetCredential("chatgpt_plan_type"))
	require.Empty(t, updated.GetCredential("plan_type"))
	require.Equal(t, "2027-01-01T00:00:00Z", updated.GetCredential("subscription_expires_at"))
	require.Equal(t, true, updated.Extra[openAIOAuthWebBackendEnabledExtraKey])
	require.Equal(t, updated, repo.updated)
}

func TestOpenAIWebOAuthAuthorizationService_ExchangeCodeAppliesWithoutReturningTokenToFrontend(t *testing.T) {
	ctx := context.Background()
	repo := newFakeOpenAIWebOAuthAuthorizationAccountRepo()
	repo.account = &Account{
		ID:          12,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Credentials: map[string]any{"session": map[string]any{"cookie_header": "sid=1"}},
	}
	oauth := &fakeOpenAIWebOAuthExchangeService{tokenInfo: &OpenAITokenInfo{
		AccessToken:  "access-web",
		RefreshToken: "refresh-web",
		ClientID:     "client-web",
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
	}}
	cache := &fakeOpenAIWebOAuthAuthorizationTokenCache{}
	svc := NewOpenAIWebOAuthAuthorizationService(repo, oauth, cache)

	updated, err := svc.ExchangeCode(ctx, 12, OpenAIWebOAuthExchangeCodeInput{SessionID: "session-1", Code: "code-1", State: "state-1", ClientID: "client-web"})

	require.NoError(t, err)
	require.Equal(t, AccountTypeWeb, updated.Type)
	require.Equal(t, "refresh-web", OpenAIWebRefreshTokenFromAccount(updated))
	require.Equal(t, "sid=1", sessionCookieHeader(updated))
	require.Equal(t, OpenAIExchangeCodeInput{SessionID: "session-1", Code: "code-1", State: "state-1", ClientID: "client-web"}, oauth.input)
	require.Equal(t, []string{"openai:account:12", "openai:account:12"}, cache.deletedKeys)
}

func TestOpenAIWebOAuthAuthorizationService_AccessOnlyGrantRefreshTokenEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, reason, clientID, newEmail, newRefresh, wantRefresh string
	}{
		{name: "same client", wantRefresh: "synthetic-old-rt"},
		{name: "another client", clientID: openai.WebOAuthClientID},
		{name: "another upstream identity", newEmail: "another@example.invalid"},
		{name: "reused", reason: "Token refresh failed (non-retryable): refresh_token_reused"},
		{name: "revoked", reason: "Token revoked (401): synthetic account authorization revoked"},
		{name: "generic HTTP 401", reason: "Unauthorized (401): upstream returned an error", wantRefresh: "synthetic-old-rt"},
		{name: "generic client failure", reason: "Token refresh failed (non-retryable): invalid_client", wantRefresh: "synthetic-old-rt"},
		{name: "replacement issued", reason: "Token refresh failed (non-retryable): refresh_token_reused", newRefresh: "synthetic-new-rt", wantRefresh: "synthetic-new-rt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clientID := tc.clientID
			if clientID == "" {
				clientID = openai.ExcelWebOAuthClientID
			}
			repo := newFakeOpenAIWebOAuthAuthorizationAccountRepo()
			repo.account = &Account{
				ID: 12, Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusError, ErrorMessage: tc.reason,
				Credentials: map[string]any{
					"email":   "old@example.invalid",
					"session": map[string]any{"refresh_token": "synthetic-old-rt", "client_id": openai.ExcelWebOAuthClientID},
				},
			}
			oauth := &fakeOpenAIWebOAuthExchangeService{tokenInfo: &OpenAITokenInfo{
				AccessToken: "synthetic-new-at", ClientID: clientID, Email: tc.newEmail, RefreshToken: tc.newRefresh,
			}}
			svc := NewOpenAIWebOAuthAuthorizationService(repo, oauth, nil)
			_, err := svc.ExchangeCode(context.Background(), 12, OpenAIWebOAuthExchangeCodeInput{})
			require.NoError(t, err)
			stored := repo.updated
			require.Equal(t, "synthetic-new-at", stored.GetCredential("access_token"))
			require.Equal(t, tc.wantRefresh, OpenAIWebRefreshTokenFromAccount(stored))
			require.Equal(t, clientID, OpenAIWebClientIDFromAccount(stored))
			if tc.wantRefresh == "" {
				require.Empty(t, stored.GetCredential("refresh_token"))
				if session, ok := stored.Credentials["session"].(map[string]any); ok {
					require.NotContains(t, session, "refresh_token")
				}
			}
		})
	}
}

func TestOpenAIWebOAuthAuthorizationService_ExchangeCodeRejectsNonWebAccount(t *testing.T) {
	repo := newFakeOpenAIWebOAuthAuthorizationAccountRepo()
	repo.account = &Account{ID: 13, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	svc := NewOpenAIWebOAuthAuthorizationService(repo, &fakeOpenAIWebOAuthExchangeService{}, nil)

	updated, err := svc.ExchangeCode(context.Background(), 13, OpenAIWebOAuthExchangeCodeInput{SessionID: "s", Code: "c", State: "st"})

	require.Nil(t, updated)
	require.Error(t, err)
}

func TestOpenAIWebOAuthAuthorizationService_ApplyTokenInfoCacheDeleteFailureDoesNotPersist(t *testing.T) {
	ctx := context.Background()
	account := &Account{
		ID:       14,
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"access_token":  "old-access",
			"refresh_token": "old-refresh",
			"login_method":  OpenAILoginMethodEmailOTP,
			"mailbox_id":    int64(10),
			"session":       map[string]any{"cookie_header": "sid=old"},
		},
	}
	tokenInfo := &OpenAITokenInfo{
		AccessToken:  "new-access",
		RefreshToken: "new-refresh",
		ClientID:     "new-client",
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
	}
	repo := newFakeOpenAIWebOAuthAuthorizationAccountRepo()
	cache := &fakeOpenAIWebOAuthAuthorizationTokenCache{err: errors.New("cache unavailable")}
	svc := NewOpenAIWebOAuthAuthorizationService(repo, nil, cache)

	updated, err := svc.applyTokenInfo(ctx, account, tokenInfo)

	require.Nil(t, updated)
	require.Error(t, err)
	require.Nil(t, repo.updated, "account must not be persisted when pre-update token cache cleanup fails")
	require.Equal(t, []string{"openai:account:14"}, cache.deletedKeys)
	require.Equal(t, AccountTypeWeb, account.Type)
	require.Equal(t, "old-refresh", account.GetCredential("refresh_token"))
	require.Equal(t, OpenAILoginMethodEmailOTP, account.GetCredential("login_method"))
}

type fakeOpenAIWebOAuthAuthorizationAccountRepo struct {
	AccountRepository
	account *Account
	updated *Account
}

func newFakeOpenAIWebOAuthAuthorizationAccountRepo() *fakeOpenAIWebOAuthAuthorizationAccountRepo {
	return &fakeOpenAIWebOAuthAuthorizationAccountRepo{}
}

func (r *fakeOpenAIWebOAuthAuthorizationAccountRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if r.account == nil {
		return nil, nil
	}
	if r.account.ID != id {
		return nil, nil
	}
	return cloneOpenAIWebOAuthAuthorizationTestAccount(r.account), nil
}

func (r *fakeOpenAIWebOAuthAuthorizationAccountRepo) Update(ctx context.Context, account *Account) error {
	if account == nil {
		return errors.New("account is nil")
	}
	r.updated = cloneOpenAIWebOAuthAuthorizationTestAccount(account)
	r.account = cloneOpenAIWebOAuthAuthorizationTestAccount(account)
	return nil
}

type fakeOpenAIWebOAuthExchangeService struct {
	input     OpenAIExchangeCodeInput
	tokenInfo *OpenAITokenInfo
	err       error
}

func (s *fakeOpenAIWebOAuthExchangeService) ExchangeCode(ctx context.Context, input *OpenAIExchangeCodeInput) (*OpenAITokenInfo, error) {
	if input != nil {
		s.input = *input
	}
	if s.err != nil {
		return nil, s.err
	}
	return s.tokenInfo, nil
}

type fakeOpenAIWebOAuthAuthorizationTokenCache struct {
	deletedKeys []string
	err         error
}

func (c *fakeOpenAIWebOAuthAuthorizationTokenCache) GetAccessToken(ctx context.Context, cacheKey string) (string, error) {
	return "", nil
}

func (c *fakeOpenAIWebOAuthAuthorizationTokenCache) SetAccessToken(ctx context.Context, cacheKey, accessToken string, ttl time.Duration) error {
	return nil
}

func (c *fakeOpenAIWebOAuthAuthorizationTokenCache) DeleteAccessToken(ctx context.Context, cacheKey string) error {
	c.deletedKeys = append(c.deletedKeys, cacheKey)
	return c.err
}

func (c *fakeOpenAIWebOAuthAuthorizationTokenCache) AcquireRefreshLock(ctx context.Context, cacheKey string, ttl time.Duration) (bool, error) {
	return false, nil
}

func (c *fakeOpenAIWebOAuthAuthorizationTokenCache) ReleaseRefreshLock(ctx context.Context, cacheKey string) error {
	return nil
}

func sessionCookieHeader(account *Account) string {
	credential, err := OpenAIWebSessionCredentialFromAccount(account)
	if err != nil || credential == nil {
		return ""
	}
	return credential.CookieHeader
}

func cloneOpenAIWebOAuthAuthorizationTestAccount(in *Account) *Account {
	if in == nil {
		return nil
	}
	out := *in
	out.Credentials = cloneOpenAIWebCredentials(in.Credentials)
	if in.Extra != nil {
		out.Extra = make(map[string]any, len(in.Extra))
		for k, v := range in.Extra {
			out.Extra[k] = v
		}
	}
	out.GroupIDs = append([]int64(nil), in.GroupIDs...)
	if in.ProxyID != nil {
		id := *in.ProxyID
		out.ProxyID = &id
	}
	return &out
}
