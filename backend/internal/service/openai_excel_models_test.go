package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestExcelModelDefaultTierCatalog(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	shadow.Credentials = map[string]any{}
	for _, tc := range []struct {
		plan   string
		models []string
	}{
		{"free", []string{"gpt-5.6-luna", "gpt-6-luna"}},
		{"plus", []string{"gpt-5.6-luna", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-6-astra", "gpt-6-luna", "gpt-6-sol", "gpt-6.1-sol"}},
	} {
		t.Run(tc.plan, func(t *testing.T) {
			parent.Credentials["plan_type"] = tc.plan
			runtime, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
			require.NoError(t, err)
			runtime = hydrateExcelModelDefaults(context.Background(), nil, runtime)
			require.ElementsMatch(t, tc.models, AccountAvailableModelIDs(context.Background(), nil, runtime))
			require.ElementsMatch(t, tc.models, accountAvailableModelDescriptorIDs(AccountModelCandidateDescriptors(context.Background(), nil, runtime)))
			for _, model := range tc.models {
				upstream, err := resolveExcelUpstreamModel(runtime, model)
				require.NoError(t, err)
				require.Equal(t, model, upstream)
			}
			if tc.plan == "free" {
				_, err := resolveExcelUpstreamModel(runtime, "gpt-6.1-sol")
				require.Error(t, err)
			}
			require.Empty(t, runtime.GetModelMapping())
			require.Empty(t, shadow.Credentials)
		})
	}
}

func TestExcelModelDefaultsInheritance(t *testing.T) {
	ctx := context.Background()
	settings := OpenAIExcelSettings{FreeModels: []string{"free-exact"}, PaidModels: []string{"paid-exact"}}
	parent, shadow, _ := excelResourceAccounts()
	shadow.Credentials = map[string]any{"model_mapping": map[string]any{}}
	for _, plan := range []string{"free", "plus", ""} {
		parent.Credentials["plan_type"] = plan
		runtime, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
		require.NoError(t, err)
		runtime = withExcelModelDefaults(runtime, settings)
		want := "paid-exact"
		if plan == "free" {
			want = "free-exact"
		}
		got, err := resolveExcelUpstreamModel(runtime, want)
		require.NoError(t, err)
		require.Equal(t, want, got)
		require.Empty(t, runtime.GetModelMapping())
		require.Empty(t, shadow.GetModelMapping())
		require.Equal(t, []string{want}, accountAvailableModelDescriptorIDs(excelShadowAvailableModelDescriptors(runtime)))
		denied := withExcelModelDefaults(runtime, OpenAIExcelSettings{FreeModels: []string{}, PaidModels: []string{}})
		_, err = resolveExcelUpstreamModel(denied, want)
		require.Error(t, err)
		require.Empty(t, excelShadowAvailableModelDescriptors(denied))
		changed := withExcelModelDefaults(runtime, OpenAIExcelSettings{FreeModels: []string{"new"}, PaidModels: []string{"new"}})
		_, err = resolveExcelUpstreamModel(changed, want)
		require.Error(t, err)
		_, err = resolveExcelUpstreamModel(changed, "new")
		require.NoError(t, err)
	}
	shadow.Credentials["model_mapping"] = map[string]any{"legacy": "exact-upstream"}
	runtime, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	runtime = withExcelModelDefaults(runtime, settings)
	got, err := resolveExcelUpstreamModel(runtime, "legacy")
	require.NoError(t, err)
	require.Equal(t, "exact-upstream", got)
	require.Equal(t, shadow.Credentials["model_mapping"], runtime.Credentials["model_mapping"])
	require.Equal(t, []string{"legacy"}, AccountAvailableModelIDs(ctx, nil, runtime))
}

func TestExcelModelDefaultsSettingsRefreshAndWebPlan(t *testing.T) {
	gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
	t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
	ctx := context.Background()
	svc := NewSettingService(&gatewayForwardingSettingRepoStub{values: map[string]string{}}, &config.Config{})
	settings, err := svc.GetAllSettings(ctx)
	require.NoError(t, err)
	settings.OpenAIExcelFreeModels = []string{"free-model"}
	settings.OpenAIExcelPaidModels = []string{"paid-model"}
	require.NoError(t, svc.UpdateOpenAISettings(ctx, settings))
	parent, shadow, _ := excelResourceAccounts()
	parent.Type = AccountTypeWeb
	parent.Credentials["plan_type"] = "free"
	shadow.Credentials = map[string]any{}
	runtime, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	require.Equal(t, []string{"free-model"}, AccountAvailableModelIDs(ctx, svc, runtime))
	settings.OpenAIExcelFreeModels = []string{"changed"}
	require.NoError(t, svc.UpdateOpenAISettings(ctx, settings))
	require.Equal(t, []string{"changed"}, AccountAvailableModelIDs(ctx, svc, runtime))
	parent.Credentials["plan_type"] = "plus"
	runtime, err = ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	require.Equal(t, []string{"paid-model"}, AccountAvailableModelIDs(ctx, svc, runtime))
	settings.OpenAIExcelPaidModels = []string{}
	require.NoError(t, svc.UpdateOpenAISettings(ctx, settings))
	require.Empty(t, AccountAvailableModelIDs(ctx, svc, runtime))
	require.Empty(t, AccountModelCandidateDescriptors(ctx, svc, runtime))
	runtime = hydrateExcelModelDefaults(ctx, svc, runtime)
	_, err = resolveExcelUpstreamModel(runtime, "paid-model")
	require.Error(t, err)
	require.Empty(t, shadow.Credentials)
}

func TestExcelModelDefaultsMalformedOverrideDenies(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	settings := OpenAIExcelSettings{FreeModels: []string{"default"}, PaidModels: []string{"default"}}
	for _, raw := range []any{map[string]any{"alias": ""}, map[string]any{"alias": 123}, map[string]string{"alias": " "}, "invalid"} {
		shadow.Credentials = map[string]any{"model_mapping": raw}
		runtime, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
		require.NoError(t, err)
		runtime = withExcelModelDefaults(runtime, settings)
		_, err = resolveExcelUpstreamModel(runtime, "default")
		require.Error(t, err)
		require.Empty(t, excelShadowAvailableModelDescriptors(runtime))
	}
	shadow.Credentials = map[string]any{"model_mapping": map[string]any{"alias": "exact", "invalid": 123, "blank": " "}}
	runtime, err := ComposeExcelShadowRuntimeAccount(shadow, parent)
	require.NoError(t, err)
	runtime = withExcelModelDefaults(runtime, settings)
	got, err := resolveExcelUpstreamModel(runtime, "alias")
	require.NoError(t, err)
	require.Equal(t, "exact", got)
	for _, model := range []string{"default", "invalid", "blank"} {
		_, err = resolveExcelUpstreamModel(runtime, model)
		require.Error(t, err)
	}
	require.Equal(t, []string{"alias"}, accountAvailableModelDescriptorIDs(excelShadowAvailableModelDescriptors(runtime)))
}

func TestExcelModelsBypassCodexAliases(t *testing.T) {
	account := excelTestAccount()
	model, err := resolveExcelUpstreamModel(account, "gpt-5.6-sol")
	require.NoError(t, err)
	require.Equal(t, "gpt-5.6-sol", model)
	require.Equal(t, model, normalizeOpenAIModelForUpstream(account, model))
	billing, err := resolveExcelBillingModel(model)
	require.NoError(t, err)
	require.Equal(t, model, billing)
	_, err = resolveExcelUpstreamModel(account, "gpt-5.6")
	require.Error(t, err)
	require.Equal(t, []string{"gpt-5.6-sol"}, AccountAvailableModelIDs(context.Background(), nil, account))
	ordinary := *account
	ordinary.UpstreamProtocol = UpstreamProtocolDefault
	require.NotEqual(t, AccountAvailableModelsSignature(&ordinary), AccountAvailableModelsSignature(account))
}

// The default identity mapping keeps working, since it is just one
// possible operator configuration rather than a built-in allowlist.
func TestExcelModelsDefaultMappingStillAdmitted(t *testing.T) {
	account := excelTestAccount()
	account.Credentials = map[string]any{"model_mapping": defaultExcelShadowModelMapping()}
	for _, id := range excelShadowModelIDs() {
		model, err := resolveExcelUpstreamModel(account, id)
		require.NoError(t, err)
		require.Equal(t, id, model)
	}
	require.ElementsMatch(t, excelShadowModelIDs(), AccountAvailableModelIDs(context.Background(), nil, account))
	require.Len(t, AccountModelCandidateDescriptors(context.Background(), nil, account), len(excelShadowModelIDs()))
}

// model_mapping is the authority: operator-chosen request aliases and upstream
// model IDs are admitted without consulting any product model allowlist.
func TestExcelModelsHonorOperatorModelMapping(t *testing.T) {
	account := excelTestAccount()
	account.Credentials = map[string]any{"model_mapping": map[string]any{
		"my-alias":     "gpt-7-nova",
		"gpt-5.6-sol":  "gpt-5.6-sol",
		"legacy-alias": "gpt-6-astra",
	}}

	model, err := resolveExcelUpstreamModel(account, "my-alias")
	require.NoError(t, err)
	require.Equal(t, "gpt-7-nova", model)
	require.NotContains(t, excelShadowModelIDs(), model)

	billing, err := resolveExcelBillingModel(model)
	require.NoError(t, err)
	require.Equal(t, "gpt-7-nova", billing)

	model, err = resolveExcelUpstreamModel(account, "legacy-alias")
	require.NoError(t, err)
	require.Equal(t, "gpt-6-astra", model)

	// The upstream model ID itself is not a request key, so it stays rejected.
	_, err = resolveExcelUpstreamModel(account, "gpt-7-nova")
	require.Error(t, err)

	require.ElementsMatch(t,
		[]string{"my-alias", "gpt-5.6-sol", "legacy-alias"},
		AccountAvailableModelIDs(context.Background(), nil, account),
	)
	require.Equal(t,
		resolveOpenAIAccountUpstreamModelForRequest(account, "my-alias", false),
		"gpt-7-nova",
	)
}

// Unmapped keys and unhydrated accounts never fall back to arbitrary passthrough.
func TestExcelModelsRejectUnmappedAndEmptyMapping(t *testing.T) {
	account := excelTestAccount()
	account.Credentials = map[string]any{"model_mapping": map[string]any{"my-alias": "gpt-7-nova"}}
	for _, requested := range []string{"", "gpt-5.6-sol", "my-alias-extra", "MY-ALIAS", "alias", "nova"} {
		_, err := resolveExcelUpstreamModel(account, requested)
		require.Errorf(t, err, "requested model %q must not be admitted", requested)
	}

	empty := excelTestAccount()
	empty.Credentials = map[string]any{"model_mapping": map[string]any{}}
	_, err := resolveExcelUpstreamModel(empty, "gpt-5.6-sol")
	require.Error(t, err)
	require.Empty(t, AccountAvailableModelIDs(context.Background(), nil, empty))
	require.Empty(t, AccountModelCandidateDescriptors(context.Background(), nil, empty))

	missing := excelTestAccount()
	missing.Credentials = map[string]any{}
	_, err = resolveExcelUpstreamModel(missing, "gpt-5.6-sol")
	require.Error(t, err)

	blank := excelTestAccount()
	blank.Credentials = map[string]any{"model_mapping": map[string]any{"my-alias": "   "}}
	_, err = resolveExcelUpstreamModel(blank, "my-alias")
	require.Error(t, err)

	_, err = resolveExcelUpstreamModel(nil, "gpt-5.6-sol")
	require.Error(t, err)

	nonShadow := excelTestAccount()
	nonShadow.UpstreamProtocol = UpstreamProtocolDefault
	_, err = resolveExcelUpstreamModel(nonShadow, "gpt-5.6-sol")
	require.Error(t, err)
}
