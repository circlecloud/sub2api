package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAccountGetModelMapping_KiroUsesOnlyExplicitMapping(t *testing.T) {
	t.Parallel()
	for _, credentials := range []map[string]any{nil, {}, {"model_mapping": map[string]any{}}} {
		account := &Account{Platform: PlatformKiro, Credentials: credentials}
		require.Empty(t, account.GetModelMapping())
		require.Equal(t, "claude-opus-4.6", account.GetMappedModel("claude-opus-4.6"))
		require.True(t, account.IsModelSupported("claude-sonnet-4.5"))
		require.False(t, account.IsModelSupported("claude-sonnet-4-6"))
		require.False(t, account.IsModelSupported("claude-opus-4-6-thinking"))
		require.False(t, account.IsModelSupported("claude-3-5-sonnet-20241022"))
	}
}

func TestKiroCatalogModel_AdminTestAndUpstreamEnumeration(t *testing.T) {
	ctx := context.Background()
	settings := newKiroTestSettingService(newKiroTestSettingRepo())
	require.NoError(t, settings.UpdateKiroSettings(ctx, &KiroSystemSettings{
		CreditUSDRate: 0.04, DefaultRegion: "us-east-1", FreeModelIDs: []string{"free-model"}, PaidModelIDs: []string{"claude-sonnet-5.5"},
	}))
	account := &Account{Platform: PlatformKiro}
	svc := &AccountTestService{settingService: settings}
	require.Equal(t, "claude-sonnet-5.5", svc.defaultKiroTestModel(ctx, account))
	configured, err := configuredUpstreamModelsForCapabilitySync(ctx, settings, account)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"claude-sonnet-5.5", "free-model"}, configured)
	account.Extra = map[string]any{"kiro_subscription_title": "KIRO FREE"}
	require.Equal(t, "free-model", svc.defaultKiroTestModel(ctx, account))
	configured, err = configuredUpstreamModelsForCapabilitySync(ctx, settings, account)
	require.NoError(t, err)
	require.Equal(t, []string{"free-model"}, configured)
	account.Extra = nil
	account.Credentials = map[string]any{"model_mapping": map[string]any{"custom-alias": "claude-sonnet-5.5", "invalid-alias": "missing"}}
	require.Equal(t, "custom-alias", svc.defaultKiroTestModel(ctx, account))
	configured, err = configuredUpstreamModelsForCapabilitySync(ctx, settings, account)
	require.NoError(t, err)
	require.Equal(t, []string{"claude-sonnet-5.5"}, configured)
	account.Credentials = map[string]any{"model_mapping": map[string]any{"invalid-alias": "missing"}}
	require.Empty(t, svc.defaultKiroTestModel(ctx, account))
	configured, err = configuredUpstreamModelsForCapabilitySync(ctx, settings, account)
	require.NoError(t, err)
	require.Empty(t, configured)
}

func TestResolveKiroMappedModel_DoesNotNormalizeLegacyDashedIDs(t *testing.T) {
	t.Parallel()

	account := &Account{Platform: PlatformKiro}

	require.Equal(t, "claude-sonnet-4-6", resolveKiroMappedModel(account, "claude-sonnet-4-6"))
	require.Equal(t, "claude-opus-4-5", resolveKiroMappedModel(account, "claude-opus-4-5"))
	require.Equal(t, "claude-sonnet-4.6", resolveKiroMappedModel(account, "claude-sonnet-4.6"))
}

func TestAccountGetModelMapping_KiroExplicitMapping(t *testing.T) {
	t.Parallel()

	account := &Account{
		Platform: PlatformKiro,
		Credentials: map[string]any{
			"model_mapping": map[string]any{
				"claude-opus-4.6": "custom-kiro-model",
			},
		},
	}

	mapping := account.GetModelMapping()
	require.Equal(t, map[string]string{"claude-opus-4.6": "custom-kiro-model"}, mapping)
	require.Equal(t, "custom-kiro-model", account.GetMappedModel("claude-opus-4.6"))
}

func TestOpenAIGatewayServiceAcquireKiroOpenAIAccountFlow_UnconfiguredLimiterReturnsError(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		limiter *KiroAccountFlowLimiter
	}{
		{name: "missing_limiter"},
		{name: "missing_dependencies", limiter: NewKiroAccountFlowLimiter(nil, nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &OpenAIGatewayService{kiroAccountFlowLimiter: tc.limiter}
			selection, handled, err := svc.acquireKiroOpenAIAccountFlow(context.Background(), nil, "claude-sonnet-4.6", nil, []*Account{{ID: 1, Platform: PlatformKiro}})

			require.ErrorContains(t, err, "kiro account flow limiter is not configured")
			require.True(t, handled)
			require.Nil(t, selection)
		})
	}
}

func TestOpenAIGatewayServiceAcquireKiroOpenAIAccountFlow_NilSettingServiceUsesDefaults(t *testing.T) {
	t.Parallel()

	concurrency := NewConcurrencyService(schedulerTestConcurrencyCache{})
	svc := &OpenAIGatewayService{
		concurrencyService:     concurrency,
		kiroAccountFlowLimiter: testKiroFlowLimiter(newFakeKiroAccountFlowStore(), concurrency, defaultFlowOptions()),
	}
	selection, handled, err := svc.acquireKiroOpenAIAccountFlow(context.Background(), nil, "claude-sonnet-4.6", nil, []*Account{{ID: 1, Platform: PlatformKiro, Concurrency: 1}})

	require.NoError(t, err)
	require.True(t, handled)
	require.NotNil(t, selection)
	require.True(t, selection.Acquired)
	require.Nil(t, selection.WaitPlan)
	require.NotNil(t, selection.ReleaseFunc)
	selection.ReleaseFunc()
}

func TestKiroAccountFlowPoolHashCanonicalizesAliasesToSameUpstream(t *testing.T) {
	t.Parallel()

	accounts := []*Account{
		{
			ID:       10,
			Platform: PlatformKiro,
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"alias-sonnet-a": "claude-sonnet-4.6",
					"alias-sonnet-b": "claude-sonnet-4.6",
				},
			},
		},
	}
	ids := []int64{10}
	caps := []string{"chat_completions"}

	rawA := KiroAccountFlowPoolHash(ids, 20, "alias-sonnet-a", caps)
	rawB := KiroAccountFlowPoolHash(ids, 20, "alias-sonnet-b", caps)
	require.NotEqual(t, rawA, rawB)

	canonicalA := canonicalKiroAccountFlowPoolModel("alias-sonnet-a", accounts)
	canonicalB := canonicalKiroAccountFlowPoolModel("alias-sonnet-b", accounts)
	require.Equal(t, "claude-sonnet-4.6", canonicalA)
	require.Equal(t, canonicalA, canonicalB)
	require.Equal(t,
		KiroAccountFlowPoolHash(ids, 20, canonicalA, caps),
		KiroAccountFlowPoolHash(ids, 20, canonicalB, caps),
	)
}
