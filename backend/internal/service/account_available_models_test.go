package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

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

func accountAvailableModelDescriptorIDs(items []AvailableModelDescriptor) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}
