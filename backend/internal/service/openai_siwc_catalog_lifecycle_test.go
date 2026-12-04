package service

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type siwcLifecycleGatewayRepo struct {
	AccountRepository
	calls *atomic.Int32
}

func (r *siwcLifecycleGatewayRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	r.calls.Add(1)
	return r.AccountRepository.GetByID(ctx, id)
}

func wireSIWCLifecycleGateway(t *testing.T, oauth *OpenAIOAuthService, repo AccountRepository, cache GeminiTokenCache) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	upstream := &siwcModelHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		calls.Add(1)
		<-req.Context().Done()
		return nil, req.Context().Err()
	}}
	// Observe gateway-side directory work even if it fails before an HTTP request.
	gatewayRepo := &siwcLifecycleGatewayRepo{AccountRepository: repo, calls: &calls}
	provider := NewOpenAITokenProvider(gatewayRepo, cache, oauth)
	provider.SetRefreshAPI(oauth.siwcRefreshAPI, NewOpenAITokenRefresher(oauth, repo))
	gateway := ProvideOpenAIGatewayService(
		gatewayRepo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		upstream, nil, provider, nil, nil, nil, nil, nil, nil, siwcTestModelSettings("visible"), nil, nil, nil, nil, nil,
		&AccountUsageService{}, &OpenAIQuotaService{}, &AccountTestService{}, nil, nil, nil, nil, nil,
	)
	t.Cleanup(gateway.CloseOpenAIWSPool)
	return &calls
}

func TestSIWCCredentialLifecycleCompletesWithoutModelRequests(t *testing.T) {
	for _, scheduling := range []struct {
		name    string
		enabled bool
	}{{"disabled", false}, {"enabled", true}} {
		t.Run(scheduling.name, func(t *testing.T) {
			oauth, repo, client, cache := siwcTestService(t)
			account := repo.accounts[10]
			account.Schedulable = scheduling.enabled
			account.Credentials["model_mapping"] = map[string]any{"alias": "visible"}
			parentBinding := account.GetCredential(SIWCShadowParentIdentityCredentialKey)
			const legacyKey = "openai_siwc_model_catalog"
			account.Extra = map[string]any{legacyKey: map[string]any{"models": []string{"legacy-model"}}}
			calls := wireSIWCLifecycleGateway(t, oauth, repo, cache)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			assertPersisted := func(status, access, refresh string, writes int) {
				t.Helper()
				fresh, err := repo.GetByID(ctx, account.ID)
				require.NoError(t, err)
				require.Equal(t, status, fresh.GetCredential("siwc_authorization_status"))
				require.Equal(t, access, fresh.GetCredential("access_token"))
				require.Equal(t, refresh, fresh.GetCredential("refresh_token"))
				require.Equal(t, parentBinding, fresh.GetCredential(SIWCShadowParentIdentityCredentialKey))
				require.EqualValues(t, siwcTestParentID, *fresh.ParentAccountID)
				require.Equal(t, map[string]any{"alias": "visible"}, fresh.Credentials["model_mapping"])
				require.Equal(t, map[string]any{legacyKey: map[string]any{"models": []string{"legacy-model"}}}, fresh.Extra)
				require.Equal(t, scheduling.enabled, fresh.Schedulable)
				require.Equal(t, writes, repo.saves)
				require.Equal(t, writes, cache.deletes)
				require.Empty(t, cache.owners)
				require.Zero(t, calls.Load())
				require.NoError(t, ctx.Err())
			}

			_, input := siwcTestStart(t, oauth, account.ID)
			_, err := oauth.CompleteSIWCAuthorization(ctx, input)
			require.NoError(t, err)
			assertPersisted("authorized", "synthetic-access", "synthetic-refresh", 1)

			client.exchangeErr = errors.New("synthetic exchange failed")
			_, input = siwcTestStart(t, oauth, account.ID)
			_, err = oauth.CompleteSIWCAuthorization(ctx, input)
			require.Error(t, err)
			assertPersisted("authorized", "synthetic-access", "synthetic-refresh", 1)

			client.token.AccessToken, client.token.RefreshToken = "synthetic-import-at", "synthetic-import-rt"
			_, err = oauth.ImportSIWCRefreshToken(ctx, OpenAISIWCRefreshInput{AccountID: account.ID, AdminID: 20, RefreshToken: "synthetic-import-grant"})
			require.NoError(t, err)
			assertPersisted("authorized", "synthetic-import-at", "synthetic-import-rt", 2)

			client.token.AccessToken, client.token.RefreshToken = "synthetic-rotated-at", "synthetic-rotated-rt"
			_, err = oauth.RefreshSIWCAccount(ctx, account.ID)
			require.NoError(t, err)
			assertPersisted("authorized", "synthetic-rotated-at", "synthetic-rotated-rt", 3)
			require.EqualValues(t, 2, client.refreshCalls.Load())

			revoked, err := oauth.RevokeSIWCAccount(ctx, account.ID)
			require.NoError(t, err)
			require.False(t, revoked.IsSchedulable())
			assertPersisted("revoked", "", "", 4)
			require.Equal(t, 1, client.revokes)
		})
	}
}

func TestSIWCFirstAuthorizationAndImportCompleteWithoutModelRequests(t *testing.T) {
	for _, flow := range []string{"authorization", "import", "verification failure"} {
		t.Run(flow, func(t *testing.T) {
			oauth, repo, client, cache := siwcTestService(t)
			creator := &siwcFirstAccountCreator{repo: repo}
			oauth.siwcAccountCreator = creator
			calls := wireSIWCLifecycleGateway(t, oauth, repo, cache)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			config := &SIWCCreateShadowInput{ParentAccountID: siwcTestParentID, Name: "synthetic new shadow"}
			const clientID = "app_synthetic_new"
			var account *Account
			var err error
			switch flow {
			case "verification failure":
				client.verifyErr = errors.New("synthetic identity verification failed")
				input := siwcStartFirstAuthorization(t, oauth, 20, config, nil, clientID)
				_, err = oauth.CompleteSIWCAuthorization(ctx, input)
				requireSIWCCallbackReason(t, err, "INVALID_IDENTITY")
				require.Empty(t, creator.writes)
				require.Empty(t, cache.owners)
				require.Zero(t, calls.Load())
				require.NoError(t, ctx.Err())
				return
			case "authorization":
				input := siwcStartFirstAuthorization(t, oauth, 20, config, nil, clientID)
				account, err = oauth.CompleteSIWCAuthorization(ctx, input)
				require.EqualValues(t, 1, client.exchangeCalls.Load())
			case "import":
				account, err = oauth.ImportSIWCRefreshToken(ctx, OpenAISIWCRefreshInput{
					AdminID: 20, CreateShadow: config, ClientID: clientID, RefreshToken: "synthetic-first-import",
				})
				require.EqualValues(t, 1, client.refreshCalls.Load())
			}
			require.NoError(t, err)
			fresh, err := repo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			require.NoError(t, ValidateOpenAISiwcInferenceAccount(fresh))
			require.Equal(t, clientID, fresh.GetCredential("client_id"))
			require.Equal(t, "synthetic-refresh", fresh.GetCredential("refresh_token"))
			require.EqualValues(t, siwcTestParentID, *fresh.ParentAccountID)
			require.Len(t, creator.writes, 1)
			require.Empty(t, cache.owners)
			require.Zero(t, calls.Load())
			require.NoError(t, ctx.Err())
		})
	}
}

func TestSIWCLocalDirectoryPreservesModelMappingAndCompactRestriction(t *testing.T) {
	account := siwcInferenceAccount(1)
	account.Extra = map[string]any{"openai_passthrough": true}
	account.Credentials["model_mapping"] = map[string]any{"public-alias": "gpt-5.5", "codex": "literal-siwc-slug"}
	repo := &siwcTestAccountRepo{accounts: siwcRuntimeTestAccounts(account)}
	settings := siwcTestModelSettings("gpt-5.5", "literal-siwc-slug")
	upstream := &httpUpstreamRecorder{err: errors.New("unexpected SIWC HTTP request")}
	gateway := &OpenAIGatewayService{accountRepo: repo, settingService: settings, httpUpstream: upstream}
	ctx := t.Context()
	accounts, err := projectSIWCModels(ctx, repo, settings, []Account{*account})
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	projected := &accounts[0]
	require.True(t, projected.IsModelSupported("public-alias"))
	require.True(t, supportsOpenAIRequestModel(projected, "public-alias", false))
	require.False(t, isRetiredOpenAISubscriptionModel(projected, "gpt-5.5"))
	require.Equal(t, "gpt-5.5", resolveOpenAIAccountUpstreamModelForRequest(projected, "public-alias", false))
	require.Equal(t, "literal-siwc-slug", resolveOpenAIAccountUpstreamModelForRequest(projected, "codex", false))
	require.Empty(t, resolveOpenAIAccountUpstreamModelForRequest(projected, "public-alias", true))
	billing, target := resolveOpenAIForwardMappedModels(projected, "public-alias", false)
	require.Equal(t, "gpt-5.5", billing)
	require.Equal(t, billing, target)
	response, err := gateway.FetchOpenAIModelsList(ctx, account)
	require.NoError(t, err)
	require.Contains(t, string(response.Body), `"id":"public-alias"`)
	require.Contains(t, string(response.Body), `"id":"codex"`)
	require.Empty(t, upstream.requests)
	supported, known := projected.OpenAICompactSupportKnown()
	require.True(t, known)
	require.False(t, supported)
}

func TestSIWCBackgroundRefreshIgnoresLegacyCatalogState(t *testing.T) {
	oauth, repo, client, cache := siwcTestService(t)
	missing := siwcInferenceAccount(1)
	expired := siwcInferenceAccount(2)
	expired.Schedulable = false
	expired.Extra = map[string]any{"openai_siwc_model_catalog": map[string]any{
		"version": 1, "credential_epoch": OpenAISiwcCredentialEpoch(expired), "models": []string{"legacy-model"},
		"synced_at": time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339),
	}}
	repo.accounts = siwcRuntimeTestAccounts(missing, expired)
	calls := wireSIWCLifecycleGateway(t, oauth, repo, cache)
	background := &TokenRefreshService{accountRepo: repo, refreshAPI: oauth.siwcRefreshAPI}
	refresher := NewOpenAITokenRefresher(oauth, repo)
	state := &tokenRefreshProviderState{service: background, registration: tokenRefreshRegistration{platform: PlatformOpenAI, refresher: refresher, executor: refresher}}
	states := map[string]*tokenRefreshProviderState{PlatformOpenAI: state}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for range 2 {
		stats := background.processCandidatePage(ctx, []Account{*missing, *expired}, states, time.Minute)
		require.Equal(t, tokenRefreshPageStats{total: 2, oauth: 2}, stats)
	}
	fresh, err := repo.GetByID(ctx, expired.ID)
	require.NoError(t, err)
	require.Equal(t, expired.Extra, fresh.Extra)
	require.False(t, fresh.Schedulable)
	require.Zero(t, repo.saves)
	require.Zero(t, client.refreshCalls.Load())
	require.Zero(t, calls.Load())
	require.NoError(t, ctx.Err())
}
