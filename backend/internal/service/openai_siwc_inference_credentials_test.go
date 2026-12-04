package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

const siwcRuntimeFixtureParentIDBase = 100000

func siwcInferenceParent(childID int64) *Account {
	parent := siwcTestParent(siwcRuntimeFixtureParentIDBase+childID, "synthetic@example.invalid")
	parent.Status = StatusError
	parent.Credentials["access_token"] = "parent-bearer"
	parent.Credentials["refresh_token"] = "parent-refresh"
	RecordOpenAIAuthorizedIdentity(parent.Credentials, "synthetic@example.invalid")
	return parent
}

func siwcInferenceAccount(id int64) *Account {
	parent := siwcInferenceParent(id)
	identity, err := SIWCShadowParentIdentity(parent)
	if err != nil {
		panic(err)
	}
	return &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		ParentAccountID: &parent.ID, UpstreamProtocol: UpstreamProtocolSIWC, QuotaDimension: QuotaDimensionGlobal, Credentials: map[string]any{
			SIWCShadowParentIdentityCredentialKey: identity,
			"oauth_flow":                          "siwc", "client_id": fmt.Sprintf("synthetic-issued-%d", id), "ext_agent_host_id": "synthetic-host",
			"verified_issuer": openai.SIWCIssuer, "verified_subject": fmt.Sprintf("synthetic-subject-%d", id),
			"siwc_authorization_status": "authorized", "scope": openai.SIWCScopes, "token_type": "Bearer",
			"access_token": fmt.Sprintf("synthetic-access-%d", id), "refresh_token": fmt.Sprintf("synthetic-refresh-%d", id),
			"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "_token_version": int64(1),
		}}
}

func siwcRuntimeTestAccounts(accounts ...*Account) map[int64]*Account {
	rows := make(map[int64]*Account, len(accounts)*2)
	for _, account := range accounts {
		rows[account.ID] = account
		if account.IsSIWCShadow() && *account.ParentAccountID == siwcRuntimeFixtureParentIDBase+account.ID {
			parent := siwcInferenceParent(account.ID)
			rows[parent.ID] = parent
		}
	}
	return rows
}

func TestSIWCInferenceEligibilityAndAdministratorSwitch(t *testing.T) {
	cases := []struct {
		name, key string
		value     any
		reason    string
	}{
		{"authorized", "", nil, ""},
		{"pending", "siwc_authorization_status", "", "OPENAI_SIWC_AUTHORIZATION_REQUIRED"},
		{"unknown", "siwc_authorization_status", "unexpected", "OPENAI_SIWC_AUTHORIZATION_UNKNOWN"},
		{"revoked", "siwc_authorization_status", "revoked", "OPENAI_SIWC_REVOKED"},
		{"reauthorize", "siwc_authorization_status", "reauthorization_required", "OPENAI_SIWC_REAUTHORIZATION_REQUIRED"},
		{"scope state", "siwc_authorization_status", "scope_insufficient", "OPENAI_SIWC_SCOPE_INSUFFICIENT"},
		{"actual scope", "scope", "openid profile email offline_access", "OPENAI_SIWC_SCOPE_INSUFFICIENT"},
		{"issued registration", "client_id", openai.SIWCDynamicClientID, "OPENAI_SIWC_REGISTRATION_INVALID"},
		{"shared client", "client_id", openai.ClientID, "OPENAI_SIWC_REGISTRATION_INVALID"},
		{"issuer", "verified_issuer", "https://unverified.invalid", "OPENAI_SIWC_IDENTITY_UNVERIFIED"},
		{"subject", "verified_subject", "", "OPENAI_SIWC_IDENTITY_UNVERIFIED"},
		{"refreshable", "refresh_token", "", "OPENAI_SIWC_REFRESH_TOKEN_REQUIRED"},
		{"expired refreshable", "expires_at", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			account := siwcInferenceAccount(1)
			if tc.key != "" {
				account.Credentials[tc.key] = tc.value
			}
			err := ValidateOpenAISiwcInferenceAccount(account)
			require.Equal(t, tc.reason, infraerrors.Reason(err))
			require.Equal(t, tc.reason == "", account.IsSchedulable())
			require.False(t, account.UsesOpenAICodexProtocol())
			require.False(t, account.IsCredentialUsableForShadow())
			account.Schedulable = false
			require.False(t, account.IsSchedulable(), "authorization never enables the administrator switch")
		})
	}
}

func TestSIWCImageCapabilityAllowsTextAndRejectsImageRequirements(t *testing.T) {
	for _, provider := range []struct {
		name                  string
		account               *Account
		wantBasic, wantNative bool
	}{
		{name: "SIWC", account: siwcInferenceAccount(1)},
		{name: "OpenAI API key", account: &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, wantBasic: true, wantNative: true},
		{name: "Codex setup token", account: &Account{Platform: PlatformOpenAI, Type: AccountTypeSetupToken}, wantBasic: true, wantNative: true},
	} {
		for _, requirement := range []struct {
			name       string
			capability OpenAIImagesCapability
			want       bool
		}{
			{name: "text without image requirement", capability: "", want: true},
			{name: "basic image", capability: OpenAIImagesCapabilityBasic, want: provider.wantBasic},
			{name: "native image", capability: OpenAIImagesCapabilityNative, want: provider.wantNative},
		} {
			t.Run(provider.name+"/"+requirement.name, func(t *testing.T) {
				require.Equal(t, requirement.want, provider.account.SupportsOpenAIImageCapability(requirement.capability))
			})
		}
	}
}

func TestSIWCCredentialEpochIsolatedAndConfigurationIndependent(t *testing.T) {
	account := siwcInferenceAccount(1)
	epoch := OpenAISiwcCredentialEpoch(account)
	key := OpenAITokenCacheKey(account)
	require.NotEmpty(t, epoch)
	account.Credentials["model_mapping"] = map[string]any{"alias": "visible"}
	account.Schedulable = false
	require.Equal(t, epoch, OpenAISiwcCredentialEpoch(account))
	other := siwcInferenceAccount(2)
	require.NotEqual(t, key, OpenAITokenCacheKey(other))
	account.Credentials["access_token"] = "synthetic-rotated"
	require.NotEqual(t, key, OpenAITokenCacheKey(account))
	account.Credentials["siwc_authorization_status"] = "revoked"
	require.NotEqual(t, epoch, OpenAISiwcCredentialEpoch(account))
}

func TestSIWCTokenProviderAuthoritativeSnapshotsRejectRevocationRotationAndCancel(t *testing.T) {
	account := siwcInferenceAccount(10)
	repo := &siwcTestAccountRepo{accounts: siwcRuntimeTestAccounts(account)}
	provider := NewOpenAITokenProvider(repo, nil, nil)
	snapshot, err := provider.GetSIWCAuthSnapshot(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, "synthetic-access-10", snapshot.AccessToken)
	repo.mu.Lock()
	repo.accounts[10].Credentials["access_token"] = "synthetic-rotated"
	repo.mu.Unlock()
	_, err = provider.RevalidateSIWCAuthSnapshot(context.Background(), snapshot, false)
	require.Equal(t, "OPENAI_SIWC_CREDENTIAL_CHANGED", infraerrors.Reason(err))
	token, err := provider.GetAccessToken(context.Background(), snapshot.Account)
	require.NoError(t, err)
	require.Equal(t, "synthetic-rotated", token)
	repo.mu.Lock()
	repo.accounts[10].Credentials = siwcCredentialsAfterRevocation(repo.accounts[10], "revoked")
	repo.mu.Unlock()
	_, err = provider.GetAccessToken(context.Background(), snapshot.Account)
	require.Equal(t, "OPENAI_SIWC_REVOKED", infraerrors.Reason(err))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = provider.GetAccessToken(ctx, account)
	require.ErrorIs(t, err, context.Canceled)
}

func TestSIWCShadowRequiresMatchingParentIdentityAcrossDispatch(t *testing.T) {
	ctx := context.Background()
	account := siwcInferenceAccount(10)
	repo := &siwcTestAccountRepo{accounts: siwcRuntimeTestAccounts(account)}
	parent := repo.accounts[*account.ParentAccountID]
	provider := NewOpenAITokenProvider(repo, nil, nil)

	// A disabled parent and expired parent token still supply the bound identity.
	parent.Schedulable = false
	parent.Credentials["expires_at"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	lookup := func(int64) *Account { t.Fatal("SIWC has independent scheduling health"); return nil }
	require.True(t, parentHealthyForShadow(account, lookup))
	unknown := *account
	unknown.UpstreamProtocol = "unknown"
	require.False(t, parentHealthyForShadow(&unknown, lookup))
	require.Equal(t, account.ID, openAIAccountResourceID(account))
	require.Equal(t, account.ID, account.ProxyPoolBindingAccountID())
	require.Equal(t, parent.ID, account.ResourceAccountID())
	snapshot, err := provider.GetSIWCAuthSnapshot(ctx, account)
	require.NoError(t, err)
	require.Equal(t, account.GetCredential("access_token"), snapshot.AccessToken)
	_, err = provider.RevalidateSIWCAuthSnapshot(ctx, snapshot, true)
	require.NoError(t, err)

	RecordOpenAIAuthorizedIdentity(parent.Credentials, "changed@example.invalid")
	_, err = provider.RevalidateSIWCAuthSnapshot(ctx, snapshot, true)
	require.Equal(t, "OPENAI_SIWC_PARENT_IDENTITY_MISMATCH", infraerrors.Reason(err))
	delete(repo.accounts, parent.ID)
	_, err = provider.GetSIWCAuthSnapshot(ctx, account)
	require.Equal(t, "OPENAI_SIWC_PARENT_IDENTITY_MISMATCH", infraerrors.Reason(err))
}

func TestSIWCTokenProviderSeparatesRealRateLimitAndHealthCooldown(t *testing.T) {
	account := siwcInferenceAccount(10)
	repo := &siwcTestAccountRepo{accounts: siwcRuntimeTestAccounts(account)}
	provider := NewOpenAITokenProvider(repo, nil, nil)
	snapshot, err := provider.GetSIWCAuthSnapshot(context.Background(), account)
	require.NoError(t, err)
	until := time.Now().Add(time.Minute)
	account.RateLimitResetAt = &until
	_, err = provider.RevalidateSIWCAuthSnapshot(context.Background(), snapshot, true)
	require.Equal(t, "OPENAI_SIWC_ACCOUNT_RATE_LIMITED", infraerrors.Reason(err))
	account.RateLimitResetAt = nil
	account.TempUnschedulableUntil = &until
	_, err = provider.RevalidateSIWCAuthSnapshot(context.Background(), snapshot, true)
	require.Equal(t, "OPENAI_SIWC_ACCOUNT_COOLDOWN", infraerrors.Reason(err))
	account.Schedulable = false
	_, err = provider.RevalidateSIWCAuthSnapshot(context.Background(), snapshot, true)
	require.Equal(t, "OPENAI_SIWC_SCHEDULING_DISABLED", infraerrors.Reason(err))
	_, err = provider.RevalidateSIWCAuthSnapshot(context.Background(), snapshot, false)
	require.NoError(t, err, "explicit account tests can run while business scheduling is disabled")
}

func TestSIWCTokenProviderConcurrentRefreshUsesSingleRotation(t *testing.T) {
	s, repo, client, cache := siwcTestService(t)
	_, input := siwcTestStart(t, s, 10)
	account, err := s.CompleteSIWCAuthorization(context.Background(), input)
	require.NoError(t, err)
	repo.accounts[10].Credentials["expires_at"] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	client.token.AccessToken, client.token.RefreshToken = "synthetic-new-access", "synthetic-new-refresh"
	provider := NewOpenAITokenProvider(repo, cache, s)
	provider.SetRefreshAPI(s.siwcRefreshAPI, NewOpenAITokenRefresher(s, repo))
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			token, err := provider.GetAccessToken(context.Background(), account)
			if err == nil && token != "synthetic-new-access" {
				err = fmt.Errorf("unexpected synthetic token")
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.Equal(t, int32(1), client.refreshCalls.Load())
}

func TestSIWCRefreshCatalogCallbackRunsAfterLocksAndFailurePreservesChoice(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			s, repo, _, _ := siwcTestService(t)
			repo.accounts[10].Schedulable = enabled
			callbacks := 0
			s.siwcRefreshAPI.SetSIWCModelCatalogRefresher(func(ctx context.Context, account *Account) error {
				callbacks++
				// Reentering the same local/distributed lease would deadlock if the
				// callback ran before credential coordination had been released.
				require.NoError(t, s.siwcRefreshAPI.withSIWCLock(ctx, account.ID, func(context.Context) error { return nil }))
				return errors.New("synthetic model discovery failure")
			})
			_, input := siwcTestStart(t, s, 10)
			account, err := s.CompleteSIWCAuthorization(context.Background(), input)
			require.NoError(t, err)
			require.Equal(t, enabled, account.Schedulable)
			require.Equal(t, 1, callbacks)
			account, err = s.RefreshSIWCAccount(context.Background(), 10)
			require.NoError(t, err)
			require.Equal(t, enabled, account.Schedulable)
			require.Equal(t, 2, callbacks)
			account, err = s.RevokeSIWCAccount(context.Background(), 10)
			require.NoError(t, err)
			require.Equal(t, enabled, account.Schedulable)
			require.False(t, account.IsSchedulable())
			require.Equal(t, 2, callbacks)
		})
	}
}

func TestSIWCTokenProviderRefreshFailsClosedWithoutOwnedLock(t *testing.T) {
	account := siwcInferenceAccount(10)
	account.Credentials["expires_at"] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	repo := &siwcTestAccountRepo{accounts: siwcRuntimeTestAccounts(account)}
	provider := NewOpenAITokenProvider(repo, nil, nil)
	_, err := provider.GetAccessToken(context.Background(), account)
	require.Equal(t, "OPENAI_SIWC_REFRESH_NOT_CONFIGURED", infraerrors.Reason(err))
	provider.SetRefreshAPI(NewOAuthRefreshAPI(repo, nil), &forcedSIWCRefresher{OpenAITokenRefresher: NewOpenAITokenRefresher(nil, repo)})
	_, err = provider.GetAccessToken(context.Background(), account)
	require.Equal(t, "OPENAI_SIWC_REFRESH_LOCK_UNAVAILABLE", infraerrors.Reason(err))
}
