package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	openaipkg "github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

func TestOpenAIModelListSettings_DefaultsAreOpenAIOAuthDefaultsAndCopies(t *testing.T) {
	svc := newKiroTestSettingService(newKiroTestSettingRepo())

	settings, err := svc.GetOpenAIModelListSettings(context.Background())
	require.NoError(t, err)
	wantFree := []string{"codex-auto-review", "gpt-5.6-luna", "gpt-5.6-terra", "gpt-6-luna", "gpt-image-2", "gpt-image-2.5", "gpt-reserve"}
	wantPaid := []string{"codex-auto-review", "gpt-5.6-luna", "gpt-5.6-terra", "gpt-5.6-sol", "gpt-6-luna", "gpt-6-sol", "gpt-6-astra", "gpt-6.1-sol", "gpt-image-2", "gpt-image-2.5", "gpt-reserve"}
	require.Equal(t, wantFree, settings.FreeModelIDs)
	require.Equal(t, wantPaid, settings.PaidModelIDs)

	settings.FreeModelIDs[0] = "mutated-free"
	settings.PaidModelIDs[0] = "mutated-paid"

	again, err := svc.GetOpenAIModelListSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, wantFree, again.FreeModelIDs)
	require.Equal(t, wantPaid, again.PaidModelIDs)
}

func TestOpenAIModelListSettings_FallbacksOnInvalidStoredLists(t *testing.T) {
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyOpenAIFreeModelIDs] = `not-json`
	repo.data[SettingKeyOpenAIPaidModelIDs] = `[]`
	svc := newKiroTestSettingService(repo)

	settings, err := svc.GetOpenAIModelListSettings(context.Background())
	require.NoError(t, err)
	wantFree := []string{"codex-auto-review", "gpt-5.6-luna", "gpt-5.6-terra", "gpt-6-luna", "gpt-image-2", "gpt-image-2.5", "gpt-reserve"}
	wantPaid := []string{"codex-auto-review", "gpt-5.6-luna", "gpt-5.6-terra", "gpt-5.6-sol", "gpt-6-luna", "gpt-6-sol", "gpt-6-astra", "gpt-6.1-sol", "gpt-image-2", "gpt-image-2.5", "gpt-reserve"}
	require.Equal(t, wantFree, settings.FreeModelIDs)
	require.Equal(t, wantPaid, settings.PaidModelIDs)
}

func TestOpenAIModelListSettings_ReadFallbackPreservesStoredValues(t *testing.T) {
	for _, raw := range []string{"", "[]", "null", "not-json", `[" ", ""]`} {
		for _, invalidKey := range []string{SettingKeyOpenAIFreeModelIDs, SettingKeyOpenAIPaidModelIDs} {
			t.Run(invalidKey+"/"+raw, func(t *testing.T) {
				repo := newKiroTestSettingRepo()
				repo.data[SettingKeyOpenAIFreeModelIDs] = `[" custom-free ", "custom-free"]`
				repo.data[SettingKeyOpenAIPaidModelIDs] = `["custom-paid"]`
				repo.data[invalidKey] = raw
				before := make(map[string]string, len(repo.data))
				for key, value := range repo.data {
					before[key] = value
				}
				settings, err := newKiroTestSettingService(repo).GetOpenAIModelListSettings(context.Background())
				require.NoError(t, err)
				defaults := defaultOpenAIModelListSettings()
				if invalidKey == SettingKeyOpenAIFreeModelIDs {
					require.Equal(t, defaults.FreeModelIDs, settings.FreeModelIDs)
					require.Equal(t, []string{"custom-paid"}, settings.PaidModelIDs)
				} else {
					require.Equal(t, []string{"custom-free"}, settings.FreeModelIDs)
					require.Equal(t, defaults.PaidModelIDs, settings.PaidModelIDs)
				}
				require.Equal(t, before, repo.data)
			})
		}
	}
}

func TestOpenAIModelListSettings_ReadErrorFallsBackAtAccountLayer(t *testing.T) {
	svc := &SettingService{settingRepo: &openAIModelListErrorRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}}
	settings, err := svc.GetOpenAIModelListSettings(context.Background())
	require.ErrorContains(t, err, "unavailable")
	require.Nil(t, settings)
	for _, plan := range []string{"free", "plus", "unknown"} {
		account := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": plan}}
		want := defaultOpenAIModelListSettings().PaidModelIDs
		if plan == "free" {
			want = defaultOpenAIModelListSettings().FreeModelIDs
		}
		require.Equal(t, want, svc.OpenAIModelIDsForAccount(context.Background(), account))
	}
}

type openAIModelListErrorRepo struct {
	*kiroTestSettingRepo
}

func (r *openAIModelListErrorRepo) GetMultiple(context.Context, []string) (map[string]string, error) {
	return nil, errors.New("unavailable")
}

func TestOpenAIModelListSettings_UpdateNormalizesAndRejectsEmptyLists(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())

	require.NoError(t, svc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{" free-a ", "", "free-a", "free-b"},
		PaidModelIDs: []string{"paid-a", " paid-b ", "paid-a"},
	}))

	settings, err := svc.GetOpenAIModelListSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"free-a", "free-b"}, settings.FreeModelIDs)
	require.Equal(t, []string{"paid-a", "paid-b"}, settings.PaidModelIDs)

	err = svc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{" ", ""},
		PaidModelIDs: []string{"paid"},
	})
	require.ErrorContains(t, err, "free_model_ids")

	err = svc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"free"},
		PaidModelIDs: []string{"", "\t"},
	})
	require.ErrorContains(t, err, "paid_model_ids")
}

func TestOpenAIModelListSettings_ModelIDsForAccountUsesPlanTierAndCopies(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, svc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"free-model"},
		PaidModelIDs: []string{"paid-model"},
	}))

	freeAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": " free "}}
	paidAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "plus"}}
	unknownPlanAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "enterprise-ish"}}
	apiKeyAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

	freeIDs := svc.OpenAIModelIDsForAccount(ctx, freeAccount)
	require.True(t, IsOpenAIModelListFreeTierAccount(freeAccount))
	require.False(t, IsOpenAIModelListPaidTierAccount(freeAccount))
	require.Equal(t, []string{"free-model"}, freeIDs)

	freeIDs[0] = "mutated"
	require.Equal(t, []string{"free-model"}, svc.OpenAIModelIDsForAccount(ctx, freeAccount))

	require.True(t, IsOpenAIModelListPaidTierAccount(paidAccount))
	require.Equal(t, []string{"paid-model"}, svc.OpenAIModelIDsForAccount(ctx, paidAccount))
	require.True(t, IsOpenAIModelListPaidTierAccount(unknownPlanAccount))
	require.Equal(t, []string{"paid-model"}, svc.OpenAIModelIDsForAccount(ctx, unknownPlanAccount))

	require.False(t, IsOpenAIModelListFreeTierAccount(apiKeyAccount))
	require.False(t, IsOpenAIModelListPaidTierAccount(apiKeyAccount))
	require.Equal(t, openaipkg.DefaultModelIDs(), svc.OpenAIModelIDsForAccount(ctx, apiKeyAccount))
}

func TestOpenAIModelListSettings_UpdateInvalidatesGatewayAvailableModelsCache(t *testing.T) {
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeWeb} {
		t.Run(accountType, func(t *testing.T) {
			ctx := context.Background()
			groupID := int64(42)
			accountRepo := &modelsListAccountRepoStub{byGroup: map[int64][]Account{
				groupID: {
					{ID: 1, Platform: PlatformOpenAI, Type: accountType, Credentials: map[string]any{"plan_type": "free", "auth_mode": OpenAIAuthModeAgentIdentity}},
				},
			}}
			settingRepo := newKiroTestSettingRepo()
			settingSvc := newKiroTestSettingService(settingRepo)
			require.NoError(t, settingSvc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
				FreeModelIDs: []string{"free-v1"},
				PaidModelIDs: []string{"paid-v1"},
			}))
			gatewaySvc := NewGatewayService(
				accountRepo,
				nil,
				nil,
				nil,
				nil,
				nil,
				nil,
				nil,
				&config.Config{},
				nil,
				nil,
				nil,
				nil,
				nil,
				nil,
				nil,
				nil,
				nil,
				nil,
				nil,
				nil,
				settingSvc,
				nil,
				nil,
				nil,
				nil,
				nil,
			)

			require.Equal(t, []string{"free-v1"}, gatewaySvc.GetAvailableModels(ctx, &groupID, PlatformOpenAI))
			require.Equal(t, int64(1), accountRepo.listByGroupCalls.Load())

			require.NoError(t, settingSvc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
				FreeModelIDs: []string{"free-v2"},
				PaidModelIDs: []string{"paid-v2"},
			}))

			require.Equal(t, []string{"free-v2"}, gatewaySvc.GetAvailableModels(ctx, &groupID, PlatformOpenAI))
			require.Equal(t, int64(2), accountRepo.listByGroupCalls.Load())
		})
	}
}

func TestOpenAIModelListSettings_NilContextUsesBackgroundAndRequestSnapshot(t *testing.T) {
	repo := &openAIModelListContextCheckingRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
	svc := &SettingService{settingRepo: repo, kiroSettings: newKiroSettingsState()}
	require.NoError(t, svc.UpdateOpenAIModelListSettings(context.Background(), &OpenAIModelListSettings{
		FreeModelIDs: []string{"free-model"},
		PaidModelIDs: []string{"paid-model"},
	}))

	freeAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "free"}}
	paidAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "plus"}}

	require.Equal(t, []string{"free-model"}, svc.OpenAIModelIDsForAccount(nil, freeAccount))
	require.Equal(t, 1, repo.getMultipleCalls)

	provider := svc.openAIModelIDsForAccountRequestSnapshot(nil)
	require.Equal(t, []string{"free-model"}, provider(freeAccount))
	require.Equal(t, []string{"paid-model"}, provider(paidAccount))
	require.Equal(t, 2, repo.getMultipleCalls)
}

func TestSIWCSettingsModelListSelectsAndSyncsBasicAsFree(t *testing.T) {
	ctx := t.Context()
	admin := newSIWCModelListAdminFixture(t)
	_, basic := admin.addAccount(1, " BaSiC ")
	_, free := admin.addAccount(2, "free")
	_, paid := admin.addAccount(3, "plus")
	_, unknown := admin.addAccount(4, "unknown")
	_, unrecorded := admin.addAccount(5, "")
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyOpenAISIWCFreeModelIDs] = `["old-free"]`
	repo.data[SettingKeyOpenAISIWCPaidModelIDs] = `["saved-paid"]`
	settings := newKiroTestSettingService(repo)
	fetcher := siwcModelListFetcherFunc(func(_ context.Context, selected *Account) ([]string, error) {
		require.Equal(t, basic.ID, selected.ID)
		return []string{"synced-free"}, nil
	})
	svc := NewOpenAISIWCModelListService(admin, settings, fetcher)

	candidates, err := svc.SearchCandidates(ctx, "free", "")
	require.NoError(t, err)
	require.Equal(t, []int64{basic.ID, free.ID}, openAIModelListServiceCandidateIDs(candidates))
	candidates, err = svc.SearchCandidates(ctx, "paid", "")
	require.NoError(t, err)
	require.Equal(t, []int64{paid.ID, unknown.ID, unrecorded.ID}, openAIModelListServiceCandidateIDs(candidates))

	_, err = svc.Sync(ctx, "paid", basic.ID)
	require.Equal(t, "SIWC_MODEL_ACCOUNT_TIER", infraerrors.Reason(err))
	synced, err := svc.Sync(ctx, "free", basic.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"synced-free"}, synced)

	readBack := settings.WithSIWCModelListSnapshot(ctx)
	require.Equal(t, []string{"synced-free"}, settings.SIWCModelIDsForPlan(readBack, "basic"))
	require.Equal(t, []string{"synced-free"}, settings.SIWCModelIDsForPlan(readBack, "free"))
	require.Equal(t, []string{"saved-paid"}, settings.SIWCModelIDsForPlan(readBack, "plus"))
}

func TestSIWCModelIDsForPlanDefaultsAndFallback(t *testing.T) {
	wantFree := []string{"gpt-5.6-luna", "gpt-5.6-terra", "gpt-6-luna"}
	wantPaid := []string{
		"gpt-5.6-luna", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-6-astra", "gpt-6-luna",
		"gpt-6-sol", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6.2-astra", "gpt-6.2-sol",
	}
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyOpenAIFreeModelIDs] = `["codex-free"]`
	repo.data[SettingKeyOpenAIExcelPaidModels] = `["excel-paid"]`
	storedSettings := newKiroTestSettingService(repo)
	for _, settings := range []*SettingService{nil, storedSettings} {
		ctx := settings.WithSIWCModelListSnapshot(nil)
		for _, plan := range []string{" FrEe ", " BaSiC "} {
			require.Equal(t, wantFree, settings.SIWCModelIDsForPlan(ctx, plan))
		}
		for _, plan := range []string{"plus", "unknown", ""} {
			require.Equal(t, wantPaid, settings.SIWCModelIDsForPlan(ctx, plan))
		}
	}

	repo.data[SettingKeyOpenAISIWCFreeModelIDs] = `not-json`
	repo.data[SettingKeyOpenAISIWCPaidModelIDs] = `[" "]`
	require.Empty(t, storedSettings.SIWCModelIDsForPlan(nil, "free"))
	require.Empty(t, storedSettings.SIWCModelIDsForPlan(nil, "plus"))
	require.Equal(t, `not-json`, repo.data[SettingKeyOpenAISIWCFreeModelIDs])
	require.Equal(t, `[" "]`, repo.data[SettingKeyOpenAISIWCPaidModelIDs])
}

func TestSIWCModelIDsForPlanClosesTierWithInvalidStoredID(t *testing.T) {
	repo := newKiroTestSettingRepo()
	svc := newKiroTestSettingService(repo)
	repo.data[SettingKeyOpenAISIWCPaidModelIDs] = `[" z-paid ", "a-paid", "z-paid"]`

	for _, raw := range []string{
		`["valid","has space"]`,
		`["valid","gpt-*"]`,
		`["valid","gpt-?"]`,
		`["valid","bad\\path"]`,
		`["valid","bad\u0000id"]`,
	} {
		repo.data[SettingKeyOpenAISIWCFreeModelIDs] = raw
		ctx := svc.WithSIWCModelListSnapshot(t.Context())
		require.Empty(t, svc.SIWCModelIDsForPlan(ctx, "free"), raw)
		require.Equal(t, []string{"z-paid", "a-paid"}, svc.SIWCModelIDsForPlan(ctx, "plus"))
		require.Equal(t, raw, repo.data[SettingKeyOpenAISIWCFreeModelIDs])
	}
}

func TestSIWCModelIDsForPlanDoesNotExpandCatalogOnReadError(t *testing.T) {
	repo := &openAIModelListContextCheckingRepo{
		kiroTestSettingRepo: newKiroTestSettingRepo(),
		getMultipleErr:      errors.New("settings temporarily unavailable"),
	}
	repo.data[SettingKeyOpenAISIWCFreeModelIDs] = `["configured-free"]`
	repo.data[SettingKeyOpenAISIWCPaidModelIDs] = `["configured-paid"]`
	repo.data[SettingKeyOpenAIPaidModelIDs] = `["codex-paid"]`
	svc := &SettingService{settingRepo: repo}
	request := svc.WithSIWCModelListSnapshot(t.Context())
	require.Nil(t, svc.SIWCModelIDsForPlan(request, "free"))

	repo.getMultipleErr = nil
	require.Nil(t, svc.SIWCModelIDsForPlan(request, "plus"))
	require.Equal(t, 1, repo.getMultipleCalls)

	nextRequest := svc.WithSIWCModelListSnapshot(t.Context())
	require.Equal(t, []string{"configured-free"}, svc.SIWCModelIDsForPlan(nextRequest, "free"))
	require.Equal(t, []string{"configured-paid"}, svc.SIWCModelIDsForPlan(nextRequest, "plus"))
	require.Equal(t, 2, repo.getMultipleCalls)
}

func TestSIWCModelIDsForPlanSharesOneCatalogReadPerRequest(t *testing.T) {
	repo := &openAIModelListContextCheckingRepo{kiroTestSettingRepo: newKiroTestSettingRepo()}
	settings := &SettingService{settingRepo: repo}
	repo.data[SettingKeyOpenAISIWCFreeModelIDs] = `["free-v1"]`
	repo.data[SettingKeyOpenAISIWCPaidModelIDs] = `["paid-v1"]`
	ctx := settings.WithSIWCModelListSnapshot(t.Context())

	free := settings.SIWCModelIDsForPlan(ctx, "free")
	require.Equal(t, []string{"free-v1"}, free)
	free[0] = "mutated"
	repo.data[SettingKeyOpenAISIWCFreeModelIDs] = `["free-v2"]`
	repo.data[SettingKeyOpenAISIWCPaidModelIDs] = `["paid-v2"]`
	require.Equal(t, []string{"free-v1"}, settings.SIWCModelIDsForPlan(ctx, "free"))
	require.Equal(t, []string{"paid-v1"}, settings.SIWCModelIDsForPlan(settings.WithSIWCModelListSnapshot(ctx), "plus"))
	require.Equal(t, 1, repo.getMultipleCalls)

	newRequest := settings.WithSIWCModelListSnapshot(t.Context())
	require.Equal(t, []string{"free-v2"}, settings.SIWCModelIDsForPlan(newRequest, "free"))
	require.Equal(t, []string{"paid-v2"}, settings.SIWCModelIDsForPlan(newRequest, "plus"))
	require.Equal(t, 2, repo.getMultipleCalls)
}

func TestGetAvailableModels_OpenAIOAuthPassthroughExplicitMappingWins(t *testing.T) {
	ctx := context.Background()
	groupID := int64(77)
	settingSvc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, settingSvc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"free-default"},
		PaidModelIDs: []string{"paid-default"},
	}))
	accountRepo := &modelsListAccountRepoStub{byGroup: map[int64][]Account{
		groupID: {
			{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
				"plan_type":          "free",
				"openai_passthrough": true,
				"model_mapping":      map[string]any{"explicit-alias": "upstream-model"},
			}},
		},
	}}
	gatewaySvc := newOpenAIModelsListGatewayServiceForTest(accountRepo, settingSvc)

	models := gatewaySvc.GetAvailableModels(ctx, &groupID, PlatformOpenAI)

	require.Equal(t, []string{"explicit-alias"}, models)
}

func TestGetAvailableModels_OpenAIWebExplicitMappingDoesNotMixImageBackendDefaults(t *testing.T) {
	ctx := context.Background()
	groupID := int64(88)
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyOpenAIImageBackendModelMappingConfig] = `{"default_model":"auto","model_mapping":{"gpt-image-1.5":"auto"}}`
	settingSvc := newKiroTestSettingService(repo)
	accountRepo := &modelsListAccountRepoStub{byGroup: map[int64][]Account{
		groupID: {
			{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
				"model_mapping": map[string]any{"login-explicit": "upstream-model"},
			}},
		},
	}}
	gatewaySvc := newOpenAIModelsListGatewayServiceForTest(accountRepo, settingSvc)

	models := gatewaySvc.GetAvailableModels(ctx, &groupID, PlatformOpenAI)

	require.Equal(t, []string{"login-explicit"}, models)
}

func TestGetAvailableModels_OpenAIWebContributesImageAliasesAlongsideOtherAccounts(t *testing.T) {
	ctx := context.Background()
	groupID := int64(89)
	for _, tc := range []struct {
		name       string
		webMapping map[string]any
		want       []string
	}{
		{name: "shared image catalog", want: []string{"api-alias", "paid-text", "portrait"}},
		{name: "explicit web whitelist", webMapping: map[string]any{"web-alias": "internal-driver"}, want: []string{"api-alias", "paid-text", "web-alias"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newKiroTestSettingRepo()
			repo.data[SettingKeyOpenAIWebBackendModelMapping] = `{"default_model":"internal-default","model_mapping":{"portrait":"internal-driver","wildcard-*":"think"}}`
			settings := newKiroTestSettingService(repo)
			require.NoError(t, settings.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{FreeModelIDs: []string{"free-text"}, PaidModelIDs: []string{"paid-text"}}))
			accounts := &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {
				{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"model_mapping": tc.webMapping}, Extra: map[string]any{"openai_passthrough": true}},
				{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
				{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"model_mapping": map[string]any{"api-alias": "upstream-api"}}},
			}}}
			gateway := newOpenAIModelsListGatewayServiceForTest(accounts, settings)
			require.Equal(t, tc.want, gateway.GetAvailableModels(ctx, &groupID, PlatformOpenAI))
		})
	}
}

func TestGetAvailableModels_OpenAIWebAgentIdentityContributesCodexCatalog(t *testing.T) {
	ctx := context.Background()
	groupID := int64(90)
	settings := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, settings.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{FreeModelIDs: []string{"free-text"}, PaidModelIDs: []string{"paid-text"}}))
	accounts := &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {
		{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeWeb},
		{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"auth_mode": OpenAIAuthModeAgentIdentity}},
	}}}
	gateway := newOpenAIModelsListGatewayServiceForTest(accounts, settings)
	require.ElementsMatch(t, []string{"gpt-image-2", "gpt-image-2.5", "paid-text"}, gateway.GetAvailableModels(ctx, &groupID, PlatformOpenAI))
}

func newOpenAIModelsListGatewayServiceForTest(accountRepo AccountRepository, settingSvc *SettingService) *GatewayService {
	return NewGatewayService(
		accountRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		&config.Config{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		settingSvc,
		nil,
		nil,
		nil,
		nil,
		nil,
	)
}

type openAIModelListContextCheckingRepo struct {
	*kiroTestSettingRepo
	getMultipleCalls int
	getMultipleErr   error
}

func (r *openAIModelListContextCheckingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	if ctx == nil {
		panic("nil context passed to OpenAI model list settings repository")
	}
	r.getMultipleCalls++
	if r.getMultipleErr != nil {
		return nil, r.getMultipleErr
	}
	return r.kiroTestSettingRepo.GetMultiple(ctx, keys)
}
