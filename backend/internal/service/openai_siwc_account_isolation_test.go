//go:build unit

package service

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

type siwcIsolationRepo struct {
	AccountRepository
	account  *Account
	accounts []Account
	listErr  error
	writes   int
}

func (r *siwcIsolationRepo) Create(_ context.Context, account *Account) error {
	r.writes++
	if account.ID == 0 {
		account.ID = 71
	}
	r.account = account
	return nil
}

func (r *siwcIsolationRepo) GetByID(context.Context, int64) (*Account, error) {
	if r.account == nil {
		return nil, ErrAccountNotFound
	}
	account := *r.account
	account.Credentials = maps.Clone(r.account.Credentials)
	account.Extra = maps.Clone(r.account.Extra)
	return &account, nil
}

func (r *siwcIsolationRepo) GetByIDs(ctx context.Context, ids []int64) ([]*Account, error) {
	account, err := r.GetByID(ctx, ids[0])
	if err != nil {
		return nil, err
	}
	return []*Account{account}, nil
}

func (r *siwcIsolationRepo) ListAllWithFilters(_ context.Context, filters AccountListFilters) ([]Account, error) {
	if filters.Platform != PlatformOpenAI || filters.Status != "" {
		return nil, errors.New("ownership lookup must include all OpenAI account statuses")
	}
	return r.accounts, r.listErr
}

func (r *siwcIsolationRepo) ListShadowsByParent(context.Context, int64) ([]*Account, error) {
	return nil, nil
}

func (r *siwcIsolationRepo) Update(_ context.Context, account *Account) error {
	r.writes++
	r.account = account
	return nil
}

func siwcIsolationAccount() *Account {
	return &Account{
		ID: 71, Name: "SIWC fixture", Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{
			"oauth_flow": "siwc", "client_id": "fixture-issued-client-71",
			"ext_agent_host_id": "fixture-host", "access_token": "fixture-access",
			"refresh_token": "fixture-refresh", "id_token": "fixture-id-token",
			"verified_issuer": "https://auth.example.invalid", "verified_subject": "fixture-subject",
			"scope": "openid profile", "granted_scopes": []string{"openid", "profile"},
			"siwc_authorization_status": "authorized", "email": "fixture@example.invalid",
			"expires_at": "2099-01-01T00:00:00Z", "token_type": "Bearer", "expires_in": 3600,
		},
	}
}

func TestOpenAISiwcFlowAndSchedulingIsolation(t *testing.T) {
	legacy := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"client_id": "fixture-client"}}
	require.False(t, legacy.IsOpenAISiwc(), "client ID alone must not select SIWC")
	require.True(t, legacy.UsesOpenAICodexProtocol())
	require.True(t, legacy.IsOpenAIOAuthLike())
	require.True(t, legacy.IsSchedulableAt(time.Now()))
	require.False(t, (*Account)(nil).IsOpenAISiwc())

	for _, credentials := range []map[string]any{{"oauth_flow": "siwc"}, siwcIsolationAccount().Credentials} {
		account := *legacy
		account.Credentials = credentials
		require.True(t, account.IsOpenAISiwc())
		require.True(t, account.IsOpenAIOAuth(), "OAuth lifecycle must remain available")
		require.False(t, account.UsesOpenAICodexProtocol())
		require.False(t, account.IsOpenAIOAuthLike())
		require.False(t, account.IsSchedulableAt(time.Now()))
		require.False(t, account.IsCredentialUsableForShadow())
		require.False(t, account.IsCredentialUsableForExcel())
		require.False(t, account.IsOpenAIChatGPTSubscription())
		require.False(t, account.CanGetUsage())
		require.False(t, IsOpenAIChatGPTCodexAccount(&account))
		require.Empty(t, account.ResolveOpenAIWebBackendRoute())
		require.False(t, account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityBasic))
		require.False(t, IsOpenAIModelListAccountCandidate(&account, "free"))
	}
	for _, account := range []*Account{
		{Platform: PlatformAnthropic, Type: AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": "siwc"}},
		{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"oauth_flow": "siwc"}},
	} {
		require.False(t, account.IsOpenAISiwc())
	}
}

func TestOpenAISiwcFlowNormalizationAtCRUDEntrypoints(t *testing.T) {
	ctx := context.Background()
	for _, raw := range []string{"siwc", "SIWC", "\tsiwc\t", "\u2009SIWC\u3000"} {
		t.Run(raw, func(t *testing.T) {
			repo := &siwcIsolationRepo{}
			svc := &adminServiceImpl{accountRepo: repo}
			account, err := svc.CreateAccount(ctx, &CreateAccountInput{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": raw}, SkipDefaultGroupBind: true})
			require.NoError(t, err)
			require.Equal(t, "siwc", account.Credentials["oauth_flow"])
			require.False(t, account.Schedulable)
			account.Credentials["oauth_flow"] = raw
			require.True(t, account.IsOpenAISiwc(), "stored whitespace/case variants remain isolated")
		})
	}
	for _, raw := range []string{"ſiwc", "sİwc", "unknown-flow"} {
		t.Run(raw, func(t *testing.T) {
			credentials := map[string]any{"oauth_flow": raw, "client_id": "fixture-issued-client", "access_token": "fixture-forged-token", "verified_subject": "fixture-forged-subject"}
			repo := &siwcIsolationRepo{account: &Account{ID: 71, Platform: PlatformOpenAI, Type: AccountTypeOAuth}}
			admin := &adminServiceImpl{accountRepo: repo}
			_, err := admin.CreateAccount(ctx, &CreateAccountInput{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: maps.Clone(credentials), SkipDefaultGroupBind: true})
			require.Error(t, err)
			_, err = admin.UpdateAccount(ctx, 71, &UpdateAccountInput{Credentials: maps.Clone(credentials)})
			require.Error(t, err)
			accounts := &AccountService{accountRepo: repo}
			_, err = accounts.Create(ctx, CreateAccountRequest{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: maps.Clone(credentials)})
			require.Error(t, err)
			_, err = accounts.Update(ctx, 71, UpdateAccountRequest{Credentials: &credentials})
			require.Error(t, err)
			_, err = admin.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{AccountIDs: []int64{71}, Credentials: maps.Clone(credentials)})
			require.Error(t, err)
			require.Zero(t, repo.writes)
			require.False(t, (&Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: credentials}).IsOpenAISiwc())
		})
	}
	require.NoError(t, validateOpenAISiwcCredentialEdit(nil, PlatformAnthropic, AccountTypeOAuth, map[string]any{"oauth_flow": "provider-specific-flow"}, false))
	flow, err := NormalizeOpenAIOAuthFlow(" CODEX ")
	require.NoError(t, err)
	require.Equal(t, "codex", flow)
	flow, err = NormalizeOpenAIOAuthFlow("")
	require.NoError(t, err)
	require.Empty(t, flow)
}

func TestOpenAISiwcCreateCredentialsAreManaged(t *testing.T) {
	input := &CreateAccountInput{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Name: "draft", Credentials: map[string]any{"oauth_flow": "siwc"}}
	account, err := buildAccountForCreate(input, nil)
	require.NoError(t, err)
	require.False(t, account.Schedulable, "the draft must be paused before persistence")
	require.True(t, account.IsOpenAISiwc())
	require.NotEmpty(t, account.GetCredential("_siwc_creation_draft"), "an unauthenticated create must remain an internal draft")

	for key, value := range siwcIsolationAccount().Credentials {
		if key == "oauth_flow" {
			continue
		}
		t.Run(key, func(t *testing.T) {
			copy := *input
			copy.Credentials = map[string]any{"oauth_flow": "siwc", key: value}
			_, err := buildAccountForCreate(&copy, nil)
			require.Error(t, err, "ordinary create/import cannot establish verified credentials")
		})
	}
	input.Type = AccountTypeAPIKey
	_, err = buildAccountForCreate(input, nil)
	require.Error(t, err)
}

func TestOpenAISiwcOrdinaryEditPreservesManagedFields(t *testing.T) {
	repo := &siwcIsolationRepo{account: siwcIsolationAccount()}
	repo.account.Schedulable = false
	original := maps.Clone(repo.account.Credentials)
	svc := &adminServiceImpl{accountRepo: repo}
	updated, err := svc.UpdateAccount(context.Background(), 71, &UpdateAccountInput{Credentials: map[string]any{"model_mapping": map[string]any{"public-model": "upstream-model"}}})
	require.NoError(t, err)
	require.Equal(t, 1, repo.writes)
	for key, value := range original {
		require.Equal(t, value, updated.Credentials[key], "managed key %s must survive a config edit", key)
	}
	require.True(t, updated.IsOpenAISiwc())
	require.False(t, updated.Schedulable)
}

func TestOpenAISiwcDraftMarkerCannotBePublishedByOrdinaryEdits(t *testing.T) {
	ctx := context.Background()
	repo := &siwcIsolationRepo{account: &Account{ID: 71, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Credentials: map[string]any{"oauth_flow": "siwc", OpenAISiwcCreationDraftKey: "synthetic-owner-hash"}}}
	admin := &adminServiceImpl{accountRepo: repo}
	updated, err := admin.UpdateAccount(ctx, 71, &UpdateAccountInput{Credentials: map[string]any{"model_mapping": map[string]any{"public": "upstream"}}})
	require.NoError(t, err)
	require.Equal(t, "synthetic-owner-hash", updated.GetCredential(OpenAISiwcCreationDraftKey))
	for _, marker := range []any{nil, "", "forged-owner"} {
		before := repo.writes
		credentials := map[string]any{OpenAISiwcCreationDraftKey: marker}
		_, err := admin.UpdateAccount(ctx, 71, &UpdateAccountInput{Credentials: credentials})
		require.Error(t, err)
		_, err = admin.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{AccountIDs: []int64{71}, Credentials: credentials})
		require.Error(t, err)
		require.Equal(t, before, repo.writes)
	}
}

func TestOpenAISiwcOrdinaryEditRejectsCredentialAndFlowChanges(t *testing.T) {
	for _, input := range []*UpdateAccountInput{
		{Credentials: map[string]any{"verified_subject": "another-subject"}},
		{Credentials: map[string]any{"verified_issuer": "https://issuer.example.invalid"}},
		{Credentials: map[string]any{"client_id": "fixture-issued-client-72"}},
		{Credentials: map[string]any{"refresh_token": "another-refresh"}},
		{Credentials: map[string]any{"granted_scopes": []string{"new-scope"}}},
		{Credentials: map[string]any{"siwc_authorization_status": "authorized-forged"}},
		{Credentials: map[string]any{"oauth_flow": ""}},
		{Credentials: map[string]any{"oauth_flow": "codex"}},
		{Type: AccountTypeAPIKey},
		{ReplaceCredentials: true, Credentials: map[string]any{"oauth_flow": "siwc"}},
	} {
		repo := &siwcIsolationRepo{account: siwcIsolationAccount()}
		svc := &adminServiceImpl{accountRepo: repo}
		_, err := svc.UpdateAccount(context.Background(), 71, input)
		require.Error(t, err)
		require.Zero(t, repo.writes)
	}
	legacy := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	require.Error(t, validateOpenAISiwcCredentialEdit(legacy, PlatformOpenAI, AccountTypeOAuth, map[string]any{"oauth_flow": "siwc"}, false))
	require.NoError(t, validateOpenAISiwcCredentialEdit(nil, PlatformOpenAI, AccountTypeOAuth, map[string]any{"access_token": "legacy-fixture-token"}, false))
}

func TestOpenAISiwcAccountServiceCannotBypassAuthorization(t *testing.T) {
	ctx := context.Background()
	_, err := (&AccountService{}).Create(ctx, CreateAccountRequest{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: siwcIsolationAccount().Credentials})
	require.Error(t, err)
	repo := &siwcIsolationRepo{account: siwcIsolationAccount()}
	svc := &AccountService{accountRepo: repo}
	credentials := map[string]any{"client_id": "fixture-other-account-client"}
	_, err = svc.Update(ctx, 71, UpdateAccountRequest{Credentials: &credentials})
	require.Error(t, err)
	require.Zero(t, repo.writes)
	credentials = map[string]any{"model_mapping": map[string]any{"alias": "fixture-model"}}
	updated, err := svc.Update(ctx, 71, UpdateAccountRequest{Credentials: &credentials})
	require.NoError(t, err)
	require.Equal(t, "fixture-issued-client-71", updated.Credentials["client_id"])
	require.True(t, updated.IsOpenAISiwc())
}

func TestOpenAISiwcCannotEnableSchedulingOrUseCodexReauthorization(t *testing.T) {
	repo := &siwcIsolationRepo{account: siwcIsolationAccount()}
	svc := &adminServiceImpl{accountRepo: repo}
	_, err := svc.SetAccountSchedulable(context.Background(), 71, true)
	require.Error(t, err, "unverified identity cannot enable scheduling")
	require.Zero(t, repo.writes)
	markAccountErrorStateCleared(repo.account)
	require.True(t, repo.account.Schedulable, "clearing errors preserves the administrator switch")
	repo.account.Schedulable = false
	markAccountErrorStateCleared(repo.account)
	require.False(t, repo.account.Schedulable)
	require.Error(t, validateLockedReauthorizationAccount(repo.account, PlatformOpenAI, []string{AccountTypeOAuth}))
}

func TestOpenAISiwcBulkCannotEnableScheduling(t *testing.T) {
	for _, filters := range []bool{false, true} {
		repo := &bulkAccountRepoBehaviorStub{
			resolveTargets:   []BulkAccountTargetRef{{ID: 71, Platform: PlatformOpenAI, Type: AccountTypeOAuth}},
			getByIDsAccounts: []*Account{siwcIsolationAccount()},
		}
		svc := &adminServiceImpl{accountRepo: repo}
		enabled := true
		input := &BulkUpdateAccountsInput{AccountIDs: []int64{71}, Schedulable: &enabled}
		if filters {
			input.AccountIDs = nil
			input.Filters = &AccountBulkFilter{Platform: PlatformOpenAI}
		}
		result, err := svc.BulkUpdateAccounts(context.Background(), input)
		require.NoError(t, err)
		require.Equal(t, 1, result.Failed)
		require.Equal(t, []int64{71}, result.FailedIDs)
		require.False(t, repo.bulkUpdateCalled)
		require.False(t, repo.bulkUpdateByFilterCalled)
	}
}

func TestOpenAISiwcBulkCredentialsCannotBypassAuthorization(t *testing.T) {
	repo := &siwcIsolationRepo{account: siwcIsolationAccount()}
	svc := &adminServiceImpl{accountRepo: repo}
	_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{71}, Credentials: map[string]any{"client_id": "fixture-issued-client-72"}})
	require.Error(t, err)
	require.Zero(t, repo.writes)
}

func TestOpenAISiwcDuplicateRequiresIndividualAuthorization(t *testing.T) {
	repo := newDuplicateAccountRepoStub()
	source := siwcIsolationAccount()
	source.Credentials["model_mapping"] = map[string]any{"public-model": "upstream-model"}
	require.NoError(t, repo.Create(context.Background(), source))
	svc := &adminServiceImpl{accountRepo: repo, accountDuplicateRepo: repo}
	duplicate, err := svc.DuplicateAccount(context.Background(), source.ID, "admin:fixture", "")
	require.Error(t, err)
	require.Nil(t, duplicate)
	require.Equal(t, "OPENAI_SIWC_AUTHORIZATION_REQUIRED", infraerrors.Reason(err))
	require.Equal(t, "fixture-issued-client-71", source.Credentials["client_id"])
	require.Equal(t, "fixture-refresh", source.Credentials["refresh_token"])
}

func TestOpenAISiwcClientIDOwnership(t *testing.T) {
	ctx := context.Background()
	repo := &siwcIsolationRepo{accounts: []Account{*siwcIsolationAccount()}}
	require.NoError(t, ValidateOpenAISiwcClientIDOwnership(ctx, repo, 71, "fixture-issued-client-71"))
	require.NoError(t, ValidateOpenAISiwcClientIDOwnership(ctx, repo, 72, "fixture-issued-client-72"))
	require.Error(t, ValidateOpenAISiwcClientIDOwnership(ctx, repo, 72, "fixture-issued-client-71"))
	require.Error(t, ValidateOpenAISiwcClientIDOwnership(ctx, repo, 72, "dynamic_agent_client"))
	require.Error(t, ValidateOpenAISiwcClientIDOwnership(ctx, repo, 72, ""))
	repo.listErr = errors.New("fixture repository failure")
	require.ErrorIs(t, ValidateOpenAISiwcClientIDOwnership(ctx, repo, 72, "fixture-issued-client-72"), repo.listErr)
}

type siwcIsolationOwnerReader struct {
	*siwcIsolationRepo
	owned bool
	err   error
}

func (r *siwcIsolationOwnerReader) HasOtherOpenAIClientID(context.Context, int64, string) (bool, error) {
	return r.owned, r.err
}

func TestOpenAISiwcClientIDOwnershipIncludesInactiveAccounts(t *testing.T) {
	for _, status := range []string{StatusActive, StatusDisabled, StatusError} {
		t.Run(status, func(t *testing.T) {
			owner := siwcIsolationAccount()
			owner.Status = status
			repo := &siwcIsolationRepo{accounts: []Account{*owner}}
			require.Error(t, ValidateOpenAISiwcClientIDOwnership(context.Background(), repo, 72, "fixture-issued-client-71"))
			require.NoError(t, ValidateOpenAISiwcClientIDOwnership(context.Background(), repo, owner.ID, "fixture-issued-client-71"))
		})
	}
}

func TestOpenAISiwcClientIDOwnershipUsesAuthoritativeReader(t *testing.T) {
	ctx := context.Background()
	reader := &siwcIsolationOwnerReader{owned: true}
	require.Error(t, ValidateOpenAISiwcClientIDOwnership(ctx, reader, 72, "fixture-issued-client-71"))
	reader.owned = false
	require.NoError(t, ValidateOpenAISiwcClientIDOwnership(ctx, reader, 72, "fixture-issued-client-71"))
	reader.err = errors.New("fixture owner lookup failure")
	require.ErrorIs(t, ValidateOpenAISiwcClientIDOwnership(ctx, reader, 72, "fixture-issued-client-71"), reader.err)
}

func TestOpenAISiwcCRSImportAndOverwriteAreBlocked(t *testing.T) {
	t.Run("unknown flow", func(t *testing.T) {
		for _, flow := range []string{"ſiwc", "sİwc", "unknown-flow"} {
			repo := newCRSLongContextAccountRepo()
			result := runCRSOpenAILongContextSync(t, repo, crsOpenAILongContextSource{collection: "openaiOAuthAccounts", credentials: map[string]any{"oauth_flow": flow, "access_token": "fixture-forged-token", "verified_subject": "fixture-forged-subject"}})
			require.Equal(t, 1, result.Failed)
			require.Empty(t, repo.accounts)
		}
	})
	t.Run("import", func(t *testing.T) {
		repo := newCRSLongContextAccountRepo()
		result := runCRSOpenAILongContextSync(t, repo, crsOpenAILongContextSource{collection: "openaiOAuthAccounts", credentials: siwcIsolationAccount().Credentials})
		require.Equal(t, 1, result.Failed)
		require.Empty(t, repo.accounts)
	})
	t.Run("overwrite", func(t *testing.T) {
		account := siwcIsolationAccount()
		account.Extra = map[string]any{"crs_account_id": "crs-openai-1"}
		repo := newCRSLongContextAccountRepo(account)
		result := runCRSOpenAILongContextSync(t, repo, crsOpenAILongContextSource{collection: "openaiOAuthAccounts", credentials: map[string]any{"access_token": "fixture-crs-token"}})
		require.Equal(t, 1, result.Failed)
		require.Equal(t, "fixture-access", repo.accounts["crs-openai-1"].Credentials["access_token"])
		require.Equal(t, "SIWC fixture", repo.accounts["crs-openai-1"].Name)
	})
}

func TestOpenAISiwcModelListSearchKeepsCodexCandidates(t *testing.T) {
	siwc := siwcIsolationAccount()
	siwc.Credentials["plan_type"] = "free"
	legacy := openAIModelListServiceAccount(72, "Codex fixture", "codex@example.invalid", StatusActive, AccountTypeOAuth, "free", true)
	admin := &openAIModelListAdminStub{accounts: []Account{*siwc, legacy}}
	fetcher := &openAIModelListFetcherServiceStub{}
	svc := NewOpenAIModelListService(admin, newKiroTestSettingService(newKiroTestSettingRepo()), fetcher)
	items, err := svc.SearchCandidates(context.Background(), "free", "")
	require.NoError(t, err)
	require.Equal(t, []int64{72}, openAIModelListServiceCandidateIDs(items))
	_, err = svc.Sync(context.Background(), "free", siwc.ID)
	require.ErrorIs(t, err, ErrOpenAISiwcInferenceUnavailable)
	require.False(t, fetcher.called)
}

func TestOpenAISiwcPrivateInferenceAndModelsAreBlocked(t *testing.T) {
	ctx := context.Background()
	account := siwcInferenceAccount(71)
	gateway, _, upstream := newSIWCModelGateway(t, account)
	requests := 0
	upstream.do = func(*http.Request, string, int64, int) (*http.Response, error) {
		requests++
		return nil, errors.New("private SIWC requests must be rejected before transport")
	}
	ticket, err := gateway.openAITokenProvider.GetSIWCAuthSnapshot(ctx, account)
	require.NoError(t, err, "the provider and SIWC authorization are usable")
	require.NotEmpty(t, ticket.AccessToken)
	// The private catalog has a separate legacy transport. A cancelled context
	// also prevents network I/O if its explicit isolation guard regresses.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = gateway.FetchCodexModelsManifest(cancelled, account, "", "")
	require.ErrorIs(t, err, ErrOpenAISiwcInferenceUnavailable)
	_, err = gateway.createUpstreamLiveCall(ctx, account, nil, "")
	require.ErrorIs(t, err, ErrOpenAISiwcInferenceUnavailable)
	headers, err := gateway.liveSidebandHeaders(ctx, account, nil)
	require.ErrorIs(t, err, ErrOpenAISiwcInferenceUnavailable)
	require.Nil(t, headers)
	require.Zero(t, requests)
}

func TestOpenAISiwcPublicEntriesRequireAuthoritativeEligibility(t *testing.T) {
	ctx := context.Background()
	account := siwcIsolationAccount()
	gateway, repo, upstream := newSIWCModelGateway(t, account)
	requests := 0
	upstream.do = func(*http.Request, string, int64, int) (*http.Response, error) {
		requests++
		return nil, errors.New("unverified SIWC credentials must not reach transport")
	}
	token, authType, err := gateway.GetAccessToken(ctx, account)
	require.Equal(t, "OPENAI_SIWC_IDENTITY_UNVERIFIED", infraerrors.Reason(err))
	require.Empty(t, token)
	require.Equal(t, "siwc", authType)
	_, err = gateway.FetchOpenAIModelsList(ctx, account)
	require.Equal(t, "OPENAI_SIWC_IDENTITY_UNVERIFIED", infraerrors.Reason(err))
	unconfigured := &OpenAIGatewayService{accountRepo: repo, httpUpstream: upstream}
	_, err = unconfigured.FetchOpenAIModelsList(ctx, account)
	var syncErr *UpstreamModelSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, UpstreamModelSyncErrorConfiguration, syncErr.Kind)
	require.Equal(t, "SIWC model discovery is not configured", syncErr.SafeMessage())

	tester := &AccountTestService{accountRepo: repo, openAITokenProvider: gateway.openAITokenProvider, openaiGatewayService: gateway, httpUpstream: upstream}
	_, err = tester.FetchOpenAIAccountModels(ctx, account)
	require.Equal(t, "OPENAI_SIWC_IDENTITY_UNVERIFIED", infraerrors.Reason(err))
	_, err = tester.FetchUpstreamSupportedModels(ctx, account)
	require.Equal(t, "OPENAI_SIWC_IDENTITY_UNVERIFIED", infraerrors.Reason(err))
	_, err = tester.SyncUpstreamModelCatalog(ctx, account)
	require.Equal(t, "OPENAI_SIWC_IDENTITY_UNVERIFIED", infraerrors.Reason(err))

	recorder := httptest.NewRecorder()
	ginContext, _ := gin.CreateTestContext(recorder)
	ginContext.Request = httptest.NewRequest(http.MethodPost, "/fixture-test", nil)
	err = tester.TestAccountConnection(ginContext, account.ID, "fixture-model", "fixture prompt", "", AccountTestOptions{accountSnapshot: account})
	require.Error(t, err)
	require.Contains(t, recorder.Body.String(), "OPENAI_SIWC_IDENTITY_UNVERIFIED")
	require.Equal(t, "credentials_unavailable", intelligenceCredentialAdmissionReason(IntelligenceAccountTarget{Account: account}))
	require.Zero(t, requests)
}

func TestOpenAISiwcUsagePrivacyReferralAndShadowIsolation(t *testing.T) {
	ctx := context.Background()
	account := siwcIsolationAccount()
	repo := &siwcIsolationRepo{account: account}
	usage := &AccountUsageService{accountRepo: repo}
	info, err := usage.getUsageForAccount(ctx, account, true)
	require.NoError(t, err)
	require.Equal(t, errorCodeUnsupported, info.ErrorCode)
	info, err = usage.getCachedUsageForAccount(ctx, account)
	require.NoError(t, err)
	require.Equal(t, errorCodeUnsupported, info.ErrorCode)
	_, _, err = usage.probeOpenAICodexSnapshotViaWham(ctx, account)
	require.ErrorIs(t, err, ErrOpenAISiwcInferenceUnavailable)
	_, _, err = usage.probeOpenAICodexSnapshotViaResponses(ctx, account)
	require.ErrorIs(t, err, ErrOpenAISiwcInferenceUnavailable)

	factoryCalls := 0
	factory := func(string) (*req.Client, error) {
		factoryCalls++
		return nil, errors.New("private HTTP must not be initialized")
	}
	admin := &adminServiceImpl{accountRepo: repo, privacyClientFactory: factory}
	require.Empty(t, admin.EnsureOpenAIPrivacy(ctx, account))
	require.Empty(t, admin.ForceOpenAIPrivacy(ctx, account))
	quota := &OpenAIQuotaService{accountRepo: repo, privacyClientFactory: factory}
	_, err = quota.QueryUsage(ctx, account.ID)
	require.ErrorIs(t, err, ErrOpenAISiwcInferenceUnavailable)
	_, err = quota.referralAccount(ctx, account.ID, true)
	require.ErrorIs(t, err, ErrOpenAISiwcInferenceUnavailable)
	require.Zero(t, factoryCalls)

	_, err = admin.CreateShadow(ctx, account.ID, ShadowOptions{})
	require.ErrorIs(t, err, ErrOpenAISiwcInferenceUnavailable)
	shadow := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &account.ID}
	_, err = resolveCredentialAccount(ctx, repo, shadow)
	require.ErrorIs(t, err, ErrOpenAISiwcInferenceUnavailable)
	require.ErrorIs(t, guardCRSShadowParentInvariant(ctx, repo, account, PlatformOpenAI, AccountTypeOAuth), ErrOpenAISiwcInferenceUnavailable)
	require.Nil(t, (&CRSSyncService{}).refreshOAuthToken(ctx, account))
}
