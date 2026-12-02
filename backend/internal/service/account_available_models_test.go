package service

import (
	"context"
	"errors"
	"sync"
	"testing"

	openaipkg "github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAccountModelCandidateDescriptors_OpenAIOAuthIgnoresWhitelist(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, svc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"free-model"},
		PaidModelIDs: []string{"gpt-6-astra", "paid-model"},
	}))
	for _, plan := range []string{"free", "team", "self_serve_business_prolite", "self_serve_business_pro", "prolite", "unknown"} {
		t.Run(plan, func(t *testing.T) {
			account := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{
				"plan_type":     plan,
				"model_mapping": map[string]any{"old-model": "old-model"},
			}}
			// Warm the mapping cache and verify that fetching candidates does not alter it.
			require.Equal(t, []string{"old-model"}, AccountAvailableModelIDs(ctx, svc, account))
			want := []string{"gpt-6-astra", "paid-model"}
			if plan == "free" {
				want = []string{"free-model"}
			}
			require.Equal(t, want, accountAvailableModelDescriptorIDs(AccountModelCandidateDescriptors(ctx, svc, account)))
			require.Equal(t, []string{"old-model"}, AccountAvailableModelIDs(ctx, svc, account))
			require.Equal(t, map[string]any{"old-model": "old-model"}, account.Credentials["model_mapping"])
		})
	}
}

func TestAccountAvailableModels_OpenAIWebConfiguredCatalog(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, svc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"free-model"},
		PaidModelIDs: []string{"paid-model"},
	}))
	for _, plan := range []string{"free", "plus", "unknown", ""} {
		t.Run(plan, func(t *testing.T) {
			account := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"plan_type": plan}}
			want := []string{"gpt-image-2", "gpt-image-2.5"}
			require.Equal(t, want, svc.OpenAIModelIDsForAccount(ctx, account))
			require.Equal(t, want, AccountAvailableModelIDs(ctx, svc, account))
			gateway := &GatewayService{settingService: svc}
			require.True(t, gateway.isModelSupportedByAccountWithContext(ctx, account, want[0]))
			require.True(t, gateway.isModelSupportedByAccount(account, want[0]))
			require.False(t, gateway.isModelSupportedByAccountWithContext(ctx, account, "unconfigured-model"))
			require.False(t, gateway.isModelSupportedByAccount(account, "unconfigured-model"))
			require.NotContains(t, AccountAvailableModelsSignature(account), "openai_model_list_tier=")
			require.True(t, isOpenAIBackendOnlyWebAccount(account))
			account.Credentials["model_mapping"] = map[string]any{"public-alias": "upstream-model"}
			require.True(t, gateway.isModelSupportedByAccountWithContext(ctx, account, "public-alias"))
			require.False(t, gateway.isModelSupportedByAccountWithContext(ctx, account, want[0]))
			require.Equal(t, []string{"public-alias"}, AccountAvailableModelIDs(ctx, svc, account))
			require.Equal(t, want, accountAvailableModelDescriptorIDs(AccountModelCandidateDescriptors(ctx, svc, account)))
			require.Equal(t, []string{"public-alias"}, AccountAvailableModelIDs(ctx, svc, account))
		})
	}
	require.Equal(t, []string{"gpt-image-2", "gpt-image-2.5"}, AccountAvailableModelIDs(ctx, nil, &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb}))
}

func TestAccountAvailableModels_OpenAIWebImageAliasesAndAgentIdentityCatalog(t *testing.T) {
	ctx := context.Background()
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyOpenAIWebBackendModelMapping] = `{"default_model":"internal-default","model_mapping":{" portrait ":"internal-driver","portrait":"internal-driver","landscape":"think","ignored-*":"auto"," ":"hidden"}}`
	svc := newKiroTestSettingService(repo)
	require.NoError(t, svc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"free-text"}, PaidModelIDs: []string{"paid-text"},
	}))
	web := &Account{ID: 15750, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"client_id": openaipkg.ExcelWebOAuthClientID}}
	want := []string{"landscape", "portrait"}
	require.Equal(t, want, OpenAIImageBackendModelIDsForModelsList(ctx, svc))
	require.Equal(t, want, svc.OpenAIModelIDsForAccount(ctx, web))
	require.Equal(t, want, AccountAvailableModelIDs(ctx, svc, web))
	require.Equal(t, want, accountAvailableModelDescriptorIDs(AccountModelCandidateDescriptors(ctx, svc, web)))

	web.Extra = map[string]any{"openai_passthrough": true}
	web.Credentials["model_mapping"] = map[string]any{"explicit-image": "internal-upstream"}
	require.Equal(t, []string{"explicit-image"}, AccountAvailableModelIDs(ctx, svc, web))
	require.Equal(t, want, accountAvailableModelDescriptorIDs(AccountModelCandidateDescriptors(ctx, svc, web)))
	require.Equal(t, map[string]any{"explicit-image": "internal-upstream"}, web.Credentials["model_mapping"])

	agent := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"auth_mode": " AGENTIDENTITY "}}
	require.Equal(t, []string{"paid-text"}, AccountAvailableModelIDs(ctx, svc, agent))
	require.Equal(t, []string{"paid-text"}, accountAvailableModelDescriptorIDs(AccountModelCandidateDescriptors(ctx, svc, agent)))
	agent.Credentials["plan_type"] = "free"
	require.Equal(t, []string{"free-text"}, svc.OpenAIModelIDsForAccount(ctx, agent))
	require.NotEqual(t, AccountAvailableModelsSignature(web), AccountAvailableModelsSignature(agent))
	require.Contains(t, AccountAvailableModelsSignature(web), "openai_backend_only_web=true")
	require.Contains(t, AccountAvailableModelsSignature(agent), "openai_backend_only_web=false")
}

func TestAccountModelCandidateDescriptors_OtherAccountKindsKeepRestrictions(t *testing.T) {
	for _, account := range []*Account{
		{Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		{Platform: PlatformGemini, Type: AccountTypeAPIKey},
		nil,
	} {
		if account != nil {
			account.Credentials = map[string]any{"model_mapping": map[string]any{"only-model": "only-model"}}
		}
		require.Equal(t, AccountAvailableModelDescriptors(context.Background(), nil, account), AccountModelCandidateDescriptors(context.Background(), nil, account))
	}
}

func TestAccountAvailableModelDescriptors_OpenAIOAuthUsesConfiguredFreeModelIDs(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, svc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"free-text-a", "gpt-5.4-mini"},
		PaidModelIDs: []string{"paid-text-a"},
	}))
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "free"}}

	got := accountAvailableModelDescriptorIDs(AccountAvailableModelDescriptors(ctx, svc, account))

	require.Equal(t, []string{"free-text-a", "gpt-5.4-mini"}, got)
}

func TestAccountAvailableModelDescriptors_OpenAIOAuthUsesConfiguredPaidModelIDsForPaidAndUnknownPlans(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, svc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"free-text-a"},
		PaidModelIDs: []string{"paid-text-a", "gpt-5.4"},
	}))

	for _, tc := range []struct {
		name     string
		planType string
	}{
		{name: "paid", planType: "plus"},
		{name: "unknown", planType: "enterprise-ish"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": tc.planType}}

			got := accountAvailableModelDescriptorIDs(AccountAvailableModelDescriptors(ctx, svc, account))

			require.Equal(t, []string{"paid-text-a", "gpt-5.4"}, got)
		})
	}
}

func TestAccountAvailableModelDescriptors_OpenAIDefaultCatalogByTier(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	defaults := defaultOpenAIModelListSettings()
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeWeb} {
		for _, plan := range []string{"free", "plus", "unknown", ""} {
			t.Run(accountType+"/"+plan, func(t *testing.T) {
				account := &Account{Platform: PlatformOpenAI, Type: accountType, Credentials: map[string]any{"plan_type": plan}}
				want := defaults.PaidModelIDs
				if plan == "free" {
					want = defaults.FreeModelIDs
				}
				if accountType == AccountTypeWeb {
					want = []string{"gpt-image-2", "gpt-image-2.5"}
				}
				require.Equal(t, want, AccountAvailableModelIDs(ctx, svc, account))
				require.Equal(t, want, accountAvailableModelDescriptorIDs(AccountModelCandidateDescriptors(ctx, svc, account)))
			})
		}
	}
}

func TestAccountAvailableModelDescriptors_SetupTokenUsesDefaultPaidCatalog(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, svc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"custom-free"}, PaidModelIDs: []string{"custom-paid"},
	}))
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeSetupToken, Credentials: map[string]any{"plan_type": "free"}}
	require.False(t, IsOpenAIModelListAccount(account))
	want := defaultOpenAIModelListSettings().PaidModelIDs
	got := svc.OpenAIModelIDsForAccount(ctx, account)
	require.Equal(t, want, got)
	got[0] = "mutated"
	require.Equal(t, want, AccountAvailableModelIDs(ctx, svc, account))
}

func TestOpenAIImageBackendModelIDsForModelsList_DefaultsAndMappingRestrictions(t *testing.T) {
	ctx := context.Background()
	want := []string{"gpt-image-2", "gpt-image-2.5"}
	require.Equal(t, want, OpenAIImageBackendModelIDsForModelsList(ctx, nil))
	for _, mapping := range []string{`{}`, `{"gpt-image-*":"auto"}`, `{"custom-image":"auto","gpt-image-*":"auto"}`} {
		repo := newKiroTestSettingRepo()
		repo.data[SettingKeyOpenAIImageBackendModelMappingConfig] = `{"default_model":"auto","model_mapping":` + mapping + `}`
		svc := newKiroTestSettingService(repo)
		got := OpenAIImageBackendModelIDsForModelsList(ctx, svc)
		if mapping == `{"custom-image":"auto","gpt-image-*":"auto"}` {
			require.Equal(t, []string{"custom-image"}, got)
		} else {
			require.Equal(t, want, got)
		}
	}
	items := availableModelDescriptorsFromOpenAIModelIDs([]string{"gpt-image-2.5", "gpt-reserve"})
	require.Equal(t, genericAvailableModelDescriptor("gpt-image-2.5"), items[0])
	require.Equal(t, genericAvailableModelDescriptor("gpt-reserve"), items[1])
}

func TestAccountAvailableModelDescriptors_OpenAIAPIKeyKeepsDefaultModels(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, svc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"free-text-a"},
		PaidModelIDs: []string{"paid-text-a"},
	}))
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

	got := accountAvailableModelDescriptorIDs(AccountAvailableModelDescriptors(ctx, svc, account))

	require.Equal(t, openaipkg.DefaultModelIDs(), got)
}

func TestAccountAvailableModelDescriptors_OpenAIOAuthPassthroughExplicitMappingWins(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, svc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"free-default"},
		PaidModelIDs: []string{"paid-default"},
	}))
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{
		"plan_type":          "free",
		"openai_passthrough": true,
		"model_mapping":      map[string]any{"explicit-alias": "upstream-model"},
	}}

	got := accountAvailableModelDescriptorIDs(AccountAvailableModelDescriptors(ctx, svc, account))

	require.Equal(t, []string{"explicit-alias"}, got)
}

func TestAccountAvailableModelDescriptors_OpenAIWebExplicitMappingDoesNotMixImageBackendDefaults(t *testing.T) {
	ctx := context.Background()
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyOpenAIImageBackendModelMappingConfig] = `{"default_model":"auto","model_mapping":{"gpt-image-1.5":"auto"}}`
	svc := newKiroTestSettingService(repo)
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
		"model_mapping": map[string]any{"login-explicit": "upstream-model"},
	}}

	got := accountAvailableModelDescriptorIDs(AccountAvailableModelDescriptors(ctx, svc, account))

	require.Equal(t, []string{"login-explicit"}, got)
}

func TestAccountAvailableModelDescriptors_OpenAIImageBackendKeepsAPIKeyDefaultMetadata(t *testing.T) {
	ctx := context.Background()
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyOpenAIImageBackendModelMappingConfig] = `{"default_model":"auto","model_mapping":{"gpt-image-1.5":"auto"}}`
	svc := newKiroTestSettingService(repo)
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb}

	items := AccountAvailableModelDescriptors(ctx, svc, account)

	require.Len(t, items, 1)
	require.Equal(t, AvailableModelDescriptor{ID: "gpt-image-1.5", Type: "model", DisplayName: "GPT Image 1.5"}, items[0])
}

func TestAccountAvailableModelDescriptors_OpenAIImageBackendDoesNotUseFreePaidModelLists(t *testing.T) {
	ctx := context.Background()
	svc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, svc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"gpt-image-1.5"},
		PaidModelIDs: []string{"gpt-image-1"},
	}))
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb}

	got := accountAvailableModelDescriptorIDs(AccountAvailableModelDescriptors(ctx, svc, account))

	require.Equal(t, []string{"gpt-image-2", "gpt-image-2.5"}, got)
}

func TestAccountAvailableModelDescriptors_FireFlyUsesConfiguredModelIDs(t *testing.T) {
	ctx := context.Background()
	repo := newFireFlyTestSettingRepo()
	repo.setValue(SettingKeyOpenAIImageBackendModelMappingConfig, `{"default_model":"auto","model_mapping":{"gpt-image-1":"auto"}}`)
	repo.setValue(SettingKeyFireFlyModelIDs, `["gpt-image-2","gpt-image-1.5"]`)
	svc := newFireFlyTestSettingService(repo)
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeFireFly}

	got := accountAvailableModelDescriptorIDs(AccountAvailableModelDescriptors(ctx, svc, account))

	require.Equal(t, []string{"gpt-image-2", "gpt-image-1.5"}, got)
	require.NotContains(t, got, "gpt-image-1")
	require.NotContains(t, got, "gpt-4o")
	require.NotContains(t, got, "gpt-4.1")
	require.NotContains(t, got, "gpt-5.4")
}

func TestFireFlyModelIDsForModelsListUsesDownstreamModelIDsFromMappings(t *testing.T) {
	ctx := context.Background()
	svc := newFireFlyTestSettingService(newFireFlyTestSettingRepo())
	settings := defaultFireFlySettings()
	settings.ModelMappings = []FireFlyModelMapping{
		{ModelID: "gpt-image-2", UpstreamModelID: "gpt-image", UpstreamModelVersion: "2"},
		{ModelID: "custom-down", UpstreamModelID: "custom-up", UpstreamModelVersion: "v1"},
	}
	require.NoError(t, svc.UpdateFireFlySettings(ctx, settings))

	got := FireFlyModelIDsForModelsList(ctx, svc)

	require.Equal(t, []string{"gpt-image-2", "custom-down"}, got)
	require.NotContains(t, got, "gpt-image")
	require.NotContains(t, got, "custom-up")
}

func TestGatewayServiceFireFlySupportsConfiguredModelsOnly(t *testing.T) {
	ctx := context.Background()
	repo := newFireFlyTestSettingRepo()
	repo.setValue(SettingKeyFireFlyModelIDs, `["gpt-image-2","gpt-image-1.5"]`)
	gatewaySvc := &GatewayService{settingService: newFireFlyTestSettingService(repo)}
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeFireFly}

	require.False(t, gatewaySvc.isModelSupportedByAccountWithContext(ctx, account, "gpt-4o"))
	require.False(t, gatewaySvc.isModelSupportedByAccountWithContext(ctx, account, "gpt-5.4"))
	require.False(t, gatewaySvc.isModelSupportedByAccountWithContext(ctx, account, "gpt-image-1"))
	require.True(t, gatewaySvc.isModelSupportedByAccountWithContext(ctx, account, "gpt-image-1.5"))
	require.True(t, gatewaySvc.isModelSupportedByAccountWithContext(ctx, account, "gpt-image-2"))
}

func TestGatewayServiceOpenAIOAuthModelSupportUsesConfiguredTierListsWhenNoMapping(t *testing.T) {
	ctx := context.Background()
	settingSvc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, settingSvc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"free-only-model"},
		PaidModelIDs: []string{"paid-only-model"},
	}))
	gatewaySvc := &GatewayService{settingService: settingSvc}

	freeAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "free"}}
	paidAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": "plus"}}

	require.True(t, gatewaySvc.isModelSupportedByAccountWithContext(ctx, freeAccount, "free-only-model"))
	require.False(t, gatewaySvc.isModelSupportedByAccountWithContext(ctx, freeAccount, "paid-only-model"))
	require.True(t, gatewaySvc.isModelSupportedByAccountWithContext(ctx, paidAccount, "paid-only-model"))
	require.False(t, gatewaySvc.isModelSupportedByAccountWithContext(ctx, paidAccount, "free-only-model"))
}

func TestGatewayServiceOpenAIOAuthExplicitMappingWinsOverConfiguredTierList(t *testing.T) {
	ctx := context.Background()
	settingSvc := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, settingSvc.UpdateOpenAIModelListSettings(ctx, &OpenAIModelListSettings{
		FreeModelIDs: []string{"free-default"},
		PaidModelIDs: []string{"paid-default"},
	}))
	gatewaySvc := &GatewayService{settingService: settingSvc}
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{
		"plan_type":     "free",
		"model_mapping": map[string]any{"explicit-model": "upstream-model"},
	}}

	require.True(t, gatewaySvc.isModelSupportedByAccountWithContext(ctx, account, "explicit-model"))
	require.False(t, gatewaySvc.isModelSupportedByAccountWithContext(ctx, account, "free-default"))
}

func TestAccountAvailableModelsSignature_FireFlyUsesGlobalCatalogSignature(t *testing.T) {
	accountA := &Account{Platform: PlatformOpenAI, Type: AccountTypeFireFly, Credentials: map[string]any{
		"model_mapping": map[string]any{"account-local-a": "upstream-a"},
	}}
	accountB := &Account{Platform: PlatformOpenAI, Type: AccountTypeFireFly, Credentials: map[string]any{
		"model_mapping": map[string]any{"account-local-b": "upstream-b"},
	}}

	signatureA := AccountAvailableModelsSignature(accountA)
	signatureB := AccountAvailableModelsSignature(accountB)

	require.Equal(t, PlatformOpenAI+"|firefly", signatureA)
	require.Equal(t, signatureA, signatureB)
}

func TestFireFlyGlobalModelCatalogIgnoresAccountLocalMappingDuringEligibilityCheck(t *testing.T) {
	account := &Account{
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"model_mapping": map[string]any{"account-local": "upstream-local"},
		},
	}
	req := OpenAIAccountScheduleRequest{
		Platform:                PlatformOpenAI,
		RequestedModel:          "global-firefly-model",
		RequiredImageCapability: OpenAIImagesCapabilityNative,
	}

	require.True(t, isOpenAIAccountEligibleForScheduleRequest(account, req, false))
}

func TestOpenAIAccountEligibilityCombinesEndpointAndImageCapabilities(t *testing.T) {
	req := OpenAIAccountScheduleRequest{
		Platform:                               PlatformOpenAI,
		RequestedModel:                         "gpt-image-2",
		RequiredImageCapability:                OpenAIImagesCapabilityBasic,
		RequiredAPIKeyImagesEndpointCapability: OpenAIEndpointCapabilityImagesGenerations,
	}
	legacyDefault := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}
	explicit := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: []any{"images_generations"},
	}}
	disabled := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
		openAIEndpointCapabilitiesCredentialKey: []any{"images_edits"},
	}}
	oauth := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
		"plan_type":                             "plus",
		openAIEndpointCapabilitiesCredentialKey: []any{"images_edits"},
	}}

	scheduler := &defaultOpenAIAccountScheduler{}
	for _, account := range []*Account{legacyDefault, explicit, oauth} {
		compatible, reason := scheduler.isAccountRequestCompatibleReason(context.Background(), account, req)
		require.True(t, compatible)
		require.Empty(t, reason)
	}
	compatible, reason := scheduler.isAccountRequestCompatibleReason(context.Background(), disabled, req)
	require.False(t, compatible)
	require.Equal(t, OpenAISelectionFailureReasonEndpointIncompatible, reason)
}

func TestAccountAvailableModelsSignature_WebSeparatesBackendAndAgentIdentity(t *testing.T) {
	web := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"plan_type": "free"}}
	freeSignature := AccountAvailableModelsSignature(web)
	web.Credentials["plan_type"] = "plus"
	require.Equal(t, freeSignature, AccountAvailableModelsSignature(web))
	web.Credentials["auth_mode"] = OpenAIAuthModeAgentIdentity
	require.NotEqual(t, freeSignature, AccountAvailableModelsSignature(web))
	require.Contains(t, AccountAvailableModelsSignature(web), "openai_model_list_tier=paid")
}

func TestAccountAvailableModelsSignature_OpenAIOAuthSeparatesModelListTierAndKeepsMapping(t *testing.T) {
	freeAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{
		"plan_type":     "free",
		"model_mapping": map[string]any{"alias-model": "upstream-model"},
	}}
	paidAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{
		"plan_type":     "plus",
		"model_mapping": map[string]any{"alias-model": "upstream-model"},
	}}

	freeSignature := AccountAvailableModelsSignature(freeAccount)
	paidSignature := AccountAvailableModelsSignature(paidAccount)

	require.NotEqual(t, freeSignature, paidSignature)
	require.Contains(t, freeSignature, "openai_model_list_tier=free")
	require.Contains(t, paidSignature, "openai_model_list_tier=paid")
	require.Contains(t, freeSignature, "mapping=alias-model=upstream-model")
	require.Contains(t, paidSignature, "mapping=alias-model=upstream-model")
}

func TestAccountAvailableModels_AntigravityTierInheritance(t *testing.T) {
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyAntigravityModelIDs] = `["public-model","claude-opus-4-6"]`
	repo.data[SettingKeyAntigravityFreeModelIDs] = `["hydrogen-free"]`
	repo.data[SettingKeyAntigravityPaidModelIDs] = `["hydrogen-paid"]`
	settings := newKiroTestSettingService(repo)
	ctx := WithAntigravityModelRequestSnapshot(context.Background())
	gateway := &GatewayService{settingService: settings}
	for _, tc := range []struct{ plan, model string }{
		{"Free", "hydrogen-free"}, {"Pro", "hydrogen-paid"}, {"Ultra", "hydrogen-paid"}, {"free-tier", "hydrogen-free"}, {"g1-pro-tier", "hydrogen-paid"}, {"unknown", "public-model"}, {"", "public-model"},
	} {
		t.Run(tc.plan, func(t *testing.T) {
			account := &Account{Platform: PlatformAntigravity, Credentials: map[string]any{"plan_type": tc.plan, "model_mapping": map[string]any{}}}
			ids, err := AntigravityDiscoveryModelIDs(ctx, settings, account, PlatformAntigravity)
			require.NoError(t, err)
			require.Contains(t, ids, tc.model)
			require.True(t, gateway.isModelSupportedByAccountWithContext(ctx, account, tc.model))
			projected, err := hydrateAntigravityModelDefaults(ctx, settings, account)
			require.NoError(t, err)
			require.Equal(t, tc.model, mapAntigravityModel(projected, tc.model))
			require.Nil(t, account.antigravityResolvedModelMapping)
			require.Empty(t, account.Credentials["model_mapping"])
			if tc.model == "public-model" {
				require.Equal(t, "claude-opus-4-6-thinking", mapAntigravityModel(projected, "claude-opus-4-6"))
			}
			account.Credentials["model_mapping"] = map[string]any{"saved-alias": "upstream-model"}
			account.PrepareSharedSnapshot()
			candidates, err := AntigravityModelCandidateDescriptors(ctx, settings, account)
			require.NoError(t, err)
			require.ElementsMatch(t, ids, accountAvailableModelDescriptorIDs(candidates))
			require.Equal(t, map[string]any{"saved-alias": "upstream-model"}, account.Credentials["model_mapping"])
			require.Nil(t, account.antigravityResolvedModelMapping)
			effective, err := AccountDiscoveryModelDescriptors(ctx, settings, account)
			require.NoError(t, err)
			require.Equal(t, []string{"saved-alias"}, accountAvailableModelDescriptorIDs(effective))
		})
	}
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())

	// A fresh request observes an authoritative empty tier; null restores inheritance.
	repo.data[SettingKeyAntigravityFreeModelIDs] = `[]`
	free := &Account{Platform: PlatformAntigravity, Credentials: map[string]any{"plan_type": "Free"}}
	ids, err := AntigravityDiscoveryModelIDs(context.Background(), settings, free, PlatformAntigravity)
	require.NoError(t, err)
	require.Empty(t, ids)
	require.False(t, gateway.isModelSupportedByAccountWithContext(context.Background(), free, "public-model"))
	candidates, err := AntigravityModelCandidateDescriptors(context.Background(), settings, free)
	require.NoError(t, err)
	require.Empty(t, candidates)
	repo.data[SettingKeyAntigravityFreeModelIDs] = `null`
	ids, err = AntigravityDiscoveryModelIDs(context.Background(), settings, free, PlatformAntigravity)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"public-model", "claude-opus-4-6"}, ids)
	candidates, err = AntigravityModelCandidateDescriptors(context.Background(), settings, free)
	require.NoError(t, err)
	require.ElementsMatch(t, ids, accountAvailableModelDescriptorIDs(candidates))
	abnormal := &Account{Platform: PlatformAntigravity, Credentials: map[string]any{"plan_type": "Pro"}, Extra: map[string]any{"subscription_status": antigravitySubscriptionAbnormal}}
	candidates, err = AntigravityModelCandidateDescriptors(context.Background(), settings, abnormal)
	require.NoError(t, err)
	require.ElementsMatch(t, ids, accountAvailableModelDescriptorIDs(candidates))
}

func TestAccountAvailableModels_AntigravityExplicitOverrideAndInvalidMapping(t *testing.T) {
	repo := newKiroTestSettingRepo()
	repo.getMultipleErr = errors.New("settings unavailable")
	settings := newKiroTestSettingService(repo)
	account := &Account{Platform: PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"hydrogen-new": "hydrogen-new", "alias": "gemini-new"}}}
	account.PrepareSharedSnapshot()
	ids, err := AntigravityDiscoveryModelIDs(context.Background(), settings, account, PlatformAntigravity)
	require.NoError(t, err)
	require.Equal(t, []string{"alias", "hydrogen-new"}, ids)
	require.Equal(t, "gemini-new", mapAntigravityModel(account, "alias"))
	require.Empty(t, mapAntigravityModel(account, "gemini-3-flash"))
	require.True(t, (&GatewayService{settingService: settings}).isModelSupportedByAccountWithContext(context.Background(), account, "hydrogen-new"))
	require.Zero(t, repo.getMultipleCalls.Load())
	for _, raw := range []any{"broken", map[string]any{"invalid": 1}, map[string]any{"invalid": ""}, map[string]string{"bad key": "model"}} {
		invalid := &Account{Platform: PlatformAntigravity, Credentials: map[string]any{"model_mapping": raw}}
		_, err := AntigravityDiscoveryModelIDs(context.Background(), settings, invalid, PlatformAntigravity)
		require.Error(t, err)
		require.Empty(t, invalid.GetModelMapping())
		require.False(t, invalid.IsModelSupported("gemini-3-flash"))
	}
	require.Zero(t, repo.getMultipleCalls.Load())
	// Candidates always read the inherited directory, even with a concrete override.
	items, err := AntigravityModelCandidateDescriptors(context.Background(), settings, account)
	require.ErrorIs(t, err, repo.getMultipleErr)
	require.Nil(t, items)
	require.Equal(t, int64(1), repo.getMultipleCalls.Load())
}

func TestAccountAvailableModels_AntigravityWildcardAndSignature(t *testing.T) {
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyAntigravityModelIDs] = `["gemini-new","gemini-private","claude-blocked"]`
	settings := newKiroTestSettingService(repo)
	account := &Account{Platform: PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"gemini-*": "gemini-upstream", "hydrogen-new": "gemini-hydrogen", "claude-alias": "claude-opus-4-6"}}}
	ids, err := AntigravityDiscoveryModelIDs(context.Background(), settings, account, PlatformGemini)
	require.NoError(t, err)
	require.Equal(t, []string{"gemini-new", "gemini-private", "hydrogen-new"}, ids)
	repo.getMultipleErr = errors.New("settings unavailable")
	ids, err = AntigravityDiscoveryModelIDs(context.Background(), settings, account, PlatformGemini)
	require.NoError(t, err)
	require.Equal(t, []string{"hydrogen-new"}, ids)
	wildcardOnly := &Account{Platform: PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"gemini-*": "gemini-upstream"}}}
	_, err = AntigravityDiscoveryModelIDs(context.Background(), settings, wildcardOnly, PlatformGemini)
	require.ErrorContains(t, err, "settings unavailable")
	free := &Account{Platform: PlatformAntigravity, Credentials: map[string]any{"plan_type": "Free"}}
	paid := &Account{Platform: PlatformAntigravity, Credentials: map[string]any{"plan_type": "Pro"}}
	require.NotEqual(t, AccountAvailableModelsSignature(free), AccountAvailableModelsSignature(paid))
	inherited := AccountAvailableModelsSignature(free)
	free.Credentials["model_mapping"] = map[string]any{}
	require.Equal(t, inherited, AccountAvailableModelsSignature(free))
	free.Credentials["model_mapping"] = map[string]any{"hydrogen-free": "hydrogen-free"}
	require.NotEqual(t, inherited, AccountAvailableModelsSignature(free))
}

func TestAntigravityCatalogModesUseConfiguredDirectory(t *testing.T) {
	for _, tc := range []struct {
		name, plan, free, paid string
		mapping                any
		want                   []string
	}{
		{name: "shared", want: []string{"gemini-4-hydrogen-low", "gemini-4-neon-high"}},
		{name: "free", plan: "Free", free: `["gemini-4-hydrogen-high"]`, want: []string{"gemini-4-hydrogen-high"}},
		{name: "paid", plan: "Pro", paid: `["gemini-4-neon-low"]`, want: []string{"gemini-4-neon-low"}},
		{name: "null-inherits", plan: "Free", free: `null`, want: []string{"gemini-4-hydrogen-low", "gemini-4-neon-high"}},
		{name: "empty-clears", plan: "Pro", paid: `[]`, want: []string{}},
		{name: "empty-mapping-inherits", mapping: map[string]any{}, want: []string{"gemini-4-hydrogen-low", "gemini-4-neon-high"}},
		{name: "null-mapping-inherits", mapping: nil, want: []string{"gemini-4-hydrogen-low", "gemini-4-neon-high"}},
		{name: "explicit-alias", mapping: map[string]any{"public": "gemini-4-hydrogen-high"}, want: []string{"public"}},
		{name: "wildcards", mapping: map[string]any{"gemini-4-*": "gemini-4-hydrogen-low", "public": "gemini-4-neon-high"}, want: []string{"gemini-4-hydrogen-low", "gemini-4-neon-high", "public"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newKiroTestSettingRepo()
			repo.data[SettingKeyAntigravityModelIDs] = `["gemini-4-hydrogen-low","gemini-4-neon-high"]`
			if tc.free != "" {
				repo.data[SettingKeyAntigravityFreeModelIDs] = tc.free
			}
			if tc.paid != "" {
				repo.data[SettingKeyAntigravityPaidModelIDs] = tc.paid
			}
			settings := newKiroTestSettingService(repo)
			ctx := WithAntigravityModelRequestSnapshot(t.Context())
			var baseline, candidates []AvailableModelDescriptor
			for _, mode := range []string{"default", "ide"} {
				account := &Account{ID: 1, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Credentials: map[string]any{"plan_type": tc.plan, "model_mapping": tc.mapping}, Extra: map[string]any{AntigravityRequestModeExtraKey: mode}}
				items, err := AccountDiscoveryModelDescriptors(ctx, settings, account)
				require.NoError(t, err)
				require.ElementsMatch(t, tc.want, accountAvailableModelDescriptorIDs(items))
				refreshed, err := AntigravityModelCandidateDescriptors(ctx, settings, account)
				require.NoError(t, err)
				if mode == "default" {
					baseline, candidates = items, refreshed
				} else {
					require.Equal(t, baseline, items)
					require.Equal(t, candidates, refreshed)
				}
				require.ElementsMatch(t, tc.want, intelligenceSupportedModels(ctx, settings, account))
				for _, id := range tc.want {
					claimed, dependent, err := (&GatewayService{settingService: settings}).accountModelOwnershipClaims(ctx, account, id)
					require.NoError(t, err)
					mapping, explicit, err := antigravityExplicitModelMapping(account)
					require.NoError(t, err)
					require.Equal(t, !explicit, dependent)
					_, exact := mapping[id]
					require.Equal(t, !explicit || exact, claimed, mode+"/"+id)
				}
				claimed, _, err := (&GatewayService{settingService: settings}).accountModelOwnershipClaims(ctx, account, "gemini-4-*")
				require.NoError(t, err)
				require.False(t, claimed)
				require.Nil(t, account.antigravityResolvedModelMapping)
				require.Equal(t, tc.mapping, account.Credentials["model_mapping"])
			}
		})
	}
	for _, mode := range []string{"default", "ide"} {
		account := &Account{Platform: PlatformAntigravity, Type: AccountTypeOAuth, Extra: map[string]any{AntigravityRequestModeExtraKey: mode}}
		items, err := AccountDiscoveryModelDescriptors(t.Context(), nil, account)
		require.NoError(t, err)
		for _, id := range accountAvailableModelDescriptorIDs(items) {
			require.NotContains(t, id, "hydrogen")
			require.NotContains(t, id, "neon")
		}
	}
}

func TestAntigravityCatalogModesSnapshotConcurrent(t *testing.T) {
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyAntigravityModelIDs] = `["gemini-4-hydrogen-low"]`
	settings := newKiroTestSettingService(repo)
	ctx := WithAntigravityModelRequestSnapshot(t.Context())
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			mode := "default"
			if i%2 == 0 {
				mode = "ide"
			}
			account := &Account{Platform: PlatformAntigravity, Type: AccountTypeOAuth, Extra: map[string]any{AntigravityRequestModeExtraKey: mode}}
			items, err := AccountDiscoveryModelDescriptors(ctx, settings, account)
			if !assert.NoError(t, err) {
				return
			}
			assert.Equal(t, []string{"gemini-4-hydrogen-low"}, accountAvailableModelDescriptorIDs(items))
			assert.Nil(t, account.antigravityResolvedModelMapping)
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, repo.getMultipleCalls.Load())
	ids := []string{"gemini-4-neon-high"}
	_, err := settings.UpdateGoogleSettings(t.Context(), &GoogleSettingsPatch{AntigravityModelIDs: &ids})
	require.NoError(t, err)
	account := &Account{Platform: PlatformAntigravity, Type: AccountTypeOAuth, Extra: map[string]any{AntigravityRequestModeExtraKey: "ide"}}
	old, err := AccountDiscoveryModelDescriptors(ctx, settings, account)
	require.NoError(t, err)
	require.Equal(t, []string{"gemini-4-hydrogen-low"}, accountAvailableModelDescriptorIDs(old))
	fresh, err := AccountDiscoveryModelDescriptors(t.Context(), settings, account)
	require.NoError(t, err)
	require.Equal(t, ids, accountAvailableModelDescriptorIDs(fresh))
	claimed, dependent, err := (&GatewayService{settingService: settings}).accountModelOwnershipClaims(t.Context(), account, ids[0])
	require.NoError(t, err)
	require.True(t, claimed)
	require.True(t, dependent)
}

func TestAntigravityCatalogModesConfigurationFailures(t *testing.T) {
	for _, mode := range []string{"default", "ide"} {
		t.Run(mode, func(t *testing.T) {
			repo := newKiroTestSettingRepo()
			repo.getMultipleErr = errors.New("catalog unavailable")
			settings := newKiroTestSettingService(repo)
			account := &Account{ID: 1, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Credentials: map[string]any{}, Extra: map[string]any{AntigravityRequestModeExtraKey: mode}}
			_, err := AccountDiscoveryModelDescriptors(t.Context(), settings, account)
			require.ErrorContains(t, err, "catalog unavailable")
			_, _, err = (&GatewayService{settingService: settings}).accountModelOwnershipClaims(t.Context(), account, "gemini-4-hydrogen-low")
			require.ErrorContains(t, err, "catalog unavailable")
			account.Credentials["model_mapping"] = map[string]any{"public": "gemini-4-hydrogen-low"}
			items, err := AccountDiscoveryModelDescriptors(t.Context(), settings, account)
			require.NoError(t, err)
			require.Equal(t, []string{"public"}, accountAvailableModelDescriptorIDs(items))
			_, err = AntigravityModelCandidateDescriptors(t.Context(), settings, account)
			require.ErrorContains(t, err, "catalog unavailable")
			for _, raw := range []any{"broken", map[string]any{"public": 1}, map[string]any{"public": ""}, map[string]any{"bad key": "gemini-4-hydrogen-low"}} {
				account.Credentials["model_mapping"] = raw
				_, err := AccountDiscoveryModelDescriptors(t.Context(), settings, account)
				require.Error(t, err)
				_, _, err = (&GatewayService{settingService: settings}).accountModelOwnershipClaims(t.Context(), account, "public")
				require.Error(t, err)
			}
		})
	}
}

func accountAvailableModelDescriptorIDs(items []AvailableModelDescriptor) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}
