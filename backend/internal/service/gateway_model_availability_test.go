//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
)

func discoverySettingsForTest(t *testing.T, ids ...string) (*SettingService, *kiroTestSettingRepo) {
	t.Helper()
	encoded, err := json.Marshal(ids)
	require.NoError(t, err)
	repo := newKiroTestSettingRepo()
	repo.data[SettingKeyAntigravityModelIDs] = string(encoded)
	return &SettingService{settingRepo: repo}, repo
}

func TestAntigravityCatalogModesGatewayGroupAndGeminiProjection(t *testing.T) {
	for _, mode := range []string{"default", "ide"} {
		t.Run(mode, func(t *testing.T) {
			groupID := int64(81)
			want := []string{"gemini-4-hydrogen-low", "gemini-4-neon-high", "gemini-3.1-flash-image", "claude-sonnet-4-6"}
			settings, _ := discoverySettingsForTest(t, want...)
			account := Account{ID: 1, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Extra: map[string]any{AntigravityRequestModeExtraKey: mode, "mixed_scheduling": true}}
			svc := &GatewayService{settingService: settings, accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {account}}}, modelsListCache: gocache.New(time.Minute, time.Minute)}
			models, err := svc.GetDiscoveryModelsWithError(t.Context(), &groupID, PlatformAntigravity)
			require.NoError(t, err)
			require.ElementsMatch(t, want, models)
			require.ElementsMatch(t, want, svc.GetAvailableModels(t.Context(), &groupID, PlatformAntigravity))
			admin := &adminServiceImpl{settingService: settings, accountRepo: &groupModelsCandidatesAccountRepoStub{accounts: []Account{account}}, groupRepo: &groupModelsCandidatesGroupRepoStub{groups: map[int64]*Group{groupID: {ID: groupID, Platform: PlatformAntigravity}}}}
			models, err = admin.GetGroupModelsListCandidates(t.Context(), groupID, PlatformAntigravity)
			require.NoError(t, err)
			require.ElementsMatch(t, want, models)
			models, err = AntigravityDiscoveryModelIDs(t.Context(), settings, &account, PlatformGemini)
			require.NoError(t, err)
			require.Contains(t, models, "gemini-4-hydrogen-low")
			require.Contains(t, models, "gemini-4-neon-high")
			require.NotContains(t, models, "claude-sonnet-4-6")
			require.Equal(t, mode != "ide", slices.Contains(models, "gemini-3.1-flash-image"))
			ids := []string{"gemini-4-neon-low"}
			_, err = settings.UpdateGoogleSettings(t.Context(), &GoogleSettingsPatch{AntigravityModelIDs: &ids})
			require.NoError(t, err)
			require.Equal(t, ids, svc.GetAvailableModels(t.Context(), &groupID, PlatformAntigravity))
			models, err = admin.GetGroupModelsListCandidates(t.Context(), groupID, PlatformAntigravity)
			require.NoError(t, err)
			require.Equal(t, ids, models)
			claimed, dependent, err := svc.accountModelOwnershipClaims(t.Context(), &account, ids[0])
			require.NoError(t, err)
			require.True(t, claimed)
			require.True(t, dependent)
			claimed, _, err = svc.accountModelOwnershipClaims(t.Context(), &account, want[0])
			require.NoError(t, err)
			require.False(t, claimed)
		})
	}
}

func TestDiscoveryModels_AntigravityDirectoryAndRawCache(t *testing.T) {
	ctx := context.Background()
	groupID := int64(81)
	settings, _ := discoverySettingsForTest(t, "company-visible", "company-claude", "unsupported")
	account := Account{ID: 1, Platform: PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": map[string]any{
		"company-*": "gemini-3-flash", "company-claude": "claude-sonnet-4-6", "hidden-alias": "gemini-3-flash",
	}}}
	svc := &GatewayService{settingService: settings, accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {account}}}, modelsListCache: gocache.New(time.Minute, time.Minute)}
	group := &Group{ID: groupID, Platform: PlatformGemini}
	raw := svc.GetAvailableModels(ctx, &groupID, PlatformGemini)
	require.Contains(t, raw, "hidden-alias")
	require.NotContains(t, raw, "company-*")
	selected := svc.SelectFirstRouteGroupSupportingModel(ctx, []*Group{group}, "hidden-alias")
	require.Same(t, group, selected)
	cachedBefore := svc.modelsListCache.Items()
	models, err := svc.GetDiscoveryModelsWithError(ctx, &groupID, PlatformGemini)
	require.NoError(t, err)
	require.Equal(t, []string{"company-visible", "hidden-alias"}, models)
	ids := []string{"company-next", "unsupported"}
	_, err = settings.UpdateGoogleSettings(ctx, &GoogleSettingsPatch{AntigravityModelIDs: &ids})
	require.NoError(t, err)
	models, err = svc.GetDiscoveryModelsWithError(ctx, &groupID, PlatformGemini)
	require.NoError(t, err)
	require.Equal(t, []string{"company-next", "hidden-alias"}, models)
	require.True(t, svc.IsModelAvailableInGroup(ctx, group, "company-next"))
	require.False(t, svc.IsModelAvailableInGroup(ctx, group, "company-visible"))
	require.Equal(t, cachedBefore, svc.modelsListCache.Items(), "request-local catalogs do not use the static inventory cache")
	require.Equal(t, models, svc.GetAvailableModels(ctx, &groupID, PlatformGemini))
	require.Same(t, selected, svc.SelectFirstRouteGroupSupportingModel(ctx, []*Group{group}, "hidden-alias"))
	require.False(t, svc.IsModelAvailableInGroup(ctx, group, "unsupported"))
}

func TestDiscoveryModels_EmptyAndIndependentNativeSources(t *testing.T) {
	ctx := context.Background()
	groupID := int64(82)
	settings, _ := discoverySettingsForTest(t, "unsupported")
	account := Account{ID: 1, Platform: PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": map[string]any{"hidden": "claude-sonnet-4-6"}}}
	repo := &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {account}}}
	svc := &GatewayService{settingService: settings, accountRepo: repo}
	models, err := svc.GetDiscoveryModelsWithError(ctx, &groupID, PlatformGemini)
	require.NoError(t, err)
	require.NotNil(t, models)
	require.Empty(t, models)
	repo.byGroup[groupID] = append(repo.byGroup[groupID], Account{ID: 2, Platform: PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"hidden": "gemini-3-flash"}}})
	models, err = svc.GetDiscoveryModelsWithError(ctx, &groupID, PlatformGemini)
	require.NoError(t, err)
	require.Equal(t, []string{"hidden"}, models)
	repo.byGroup[groupID] = []Account{account, {ID: 3, Platform: PlatformGemini}}
	models, err = svc.GetDiscoveryModelsWithError(ctx, &groupID, PlatformGemini)
	require.NoError(t, err)
	require.Contains(t, models, "gemini-4-argon", "native defaults survive an empty Antigravity projection")
	delete(repo.byGroup, groupID)
	models, err = svc.GetDiscoveryModelsWithError(ctx, &groupID, PlatformGemini)
	require.NoError(t, err)
	require.Nil(t, models, "no source is distinct from a valid empty source")
}

func TestDiscoveryModels_SettingsReadErrorIsolatesDependentSources(t *testing.T) {
	ctx := context.Background()
	groupID := int64(83)
	settings, repo := discoverySettingsForTest(t, "gemini-3-flash")
	repo.getMultipleErr = errors.New("settings unavailable")
	inherited := Account{ID: 1, Platform: PlatformAntigravity, Status: StatusActive, Schedulable: true, Extra: map[string]any{"mixed_scheduling": true}}
	wildcard := inherited
	wildcard.ID = 2
	wildcard.Credentials = map[string]any{"model_mapping": map[string]any{"gemini-*": "gemini-upstream"}}
	override := inherited
	override.ID = 3
	override.Credentials = map[string]any{"model_mapping": map[string]any{"hydrogen-override": "gemini-upstream"}}
	accounts := &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {inherited}}}
	svc := &GatewayService{settingService: settings, accountRepo: accounts}
	_, err := svc.GetDiscoveryModelsWithError(ctx, &groupID, PlatformAntigravity)
	require.ErrorContains(t, err, "settings unavailable")
	require.Empty(t, svc.GetAvailableModels(ctx, &groupID, PlatformAntigravity))
	_, err = AccountDiscoveryModelDescriptors(ctx, settings, &inherited)
	require.ErrorContains(t, err, "settings unavailable")

	accounts.byGroup[groupID] = []Account{inherited, wildcard, override}
	models, err := svc.GetDiscoveryModelsWithError(ctx, &groupID, PlatformAntigravity)
	require.NoError(t, err)
	require.Equal(t, []string{"hydrogen-override"}, models)
	native := Account{ID: 4, Platform: PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"native-model": "gemini-upstream"}}}
	accounts.byGroup[groupID] = []Account{inherited, wildcard, native}
	models, err = svc.GetDiscoveryModelsWithError(ctx, &groupID, PlatformGemini)
	require.NoError(t, err)
	require.Equal(t, []string{"native-model"}, models)

	compatAccounts := &mockAccountRepoForGemini{accounts: []Account{inherited, wildcard, override}}
	compat := &GeminiMessagesCompatService{accountRepo: compatAccounts}
	models, err = compat.AntigravityGeminiDiscoveryModelIDs(ctx, nil, true, settings)
	require.NoError(t, err)
	require.Equal(t, []string{"hydrogen-override"}, models)
	compatAccounts.accounts = []Account{inherited, wildcard}
	_, err = compat.AntigravityGeminiDiscoveryModelIDs(ctx, nil, true, settings)
	require.ErrorContains(t, err, "settings unavailable")

	adminAccounts := &groupModelsCandidatesAccountRepoStub{accounts: []Account{inherited, wildcard, override}}
	admin := &adminServiceImpl{settingService: settings, accountRepo: adminAccounts, groupRepo: &groupModelsCandidatesGroupRepoStub{groups: map[int64]*Group{groupID: {ID: groupID, Platform: PlatformAntigravity}}}}
	models, err = admin.GetGroupModelsListCandidates(ctx, groupID, PlatformAntigravity)
	require.NoError(t, err)
	require.Equal(t, []string{"hydrogen-override"}, models)
	adminAccounts.accounts = []Account{inherited, wildcard}
	_, err = admin.GetGroupModelsListCandidates(ctx, groupID, PlatformAntigravity)
	require.ErrorContains(t, err, "settings unavailable")
}

func TestAntigravityGeminiDiscoveryModelIDs_SourceAndProtocol(t *testing.T) {
	settings, _ := discoverySettingsForTest(t, "company-visible", "company-claude", "unsupported")
	repo := &mockAccountRepoForGemini{}
	svc := &GeminiMessagesCompatService{accountRepo: repo}
	ctx := context.Background()
	models, err := svc.AntigravityGeminiDiscoveryModelIDs(ctx, nil, true, settings)
	require.NoError(t, err)
	require.Nil(t, models)
	repo.accounts = []Account{{ID: 1, Platform: PlatformAntigravity, Status: StatusActive, Schedulable: true, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": map[string]any{"company-*": "gemini-3-flash", "company-claude": "claude-sonnet-4-6"}}}}
	models, err = svc.AntigravityGeminiDiscoveryModelIDs(ctx, nil, true, settings)
	require.NoError(t, err)
	require.Equal(t, []string{"company-visible"}, models)
	ids := []string{"unsupported"}
	_, err = settings.UpdateGoogleSettings(ctx, &GoogleSettingsPatch{AntigravityModelIDs: &ids})
	require.NoError(t, err)
	models, err = svc.AntigravityGeminiDiscoveryModelIDs(ctx, nil, true, settings)
	require.NoError(t, err)
	require.NotNil(t, models)
	require.Empty(t, models)
	raw, err := svc.AntigravityGeminiModelIDs(ctx, nil, true)
	require.NoError(t, err)
	require.NotContains(t, raw, "company-*")
}

func TestDiscoveryModels_GeminiIDsMatchPathCapability(t *testing.T) {
	ids := []string{"gemini-ok_1.0", "custom/model:preview", "models/gemini-3-flash", "custom:preview", "自定义", strings.Repeat("a", 129)}
	mapping := make(map[string]any, len(ids))
	for _, id := range ids {
		mapping[id] = "gemini-3-flash"
	}
	account := Account{ID: 1, Platform: PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": mapping}}
	settings, _ := discoverySettingsForTest(t, ids...)
	geminiIDs, err := AntigravityDiscoveryModelIDs(context.Background(), settings, &account, PlatformGemini)
	require.NoError(t, err)
	require.Equal(t, []string{"gemini-ok_1.0"}, geminiIDs)
	for _, platform := range []string{PlatformAntigravity, PlatformAnthropic, PlatformOpenAI, ""} {
		models, err := AntigravityDiscoveryModelIDs(context.Background(), settings, &account, platform)
		require.NoError(t, err)
		require.ElementsMatch(t, ids, models, platform)
	}
	groupID := int64(85)
	svc := &GatewayService{settingService: settings, accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {account}}}}
	models, err := svc.GetDiscoveryModelsWithError(context.Background(), &groupID, PlatformGemini)
	require.NoError(t, err)
	require.Equal(t, []string{"gemini-ok_1.0"}, models)
}

func TestDiscoveryModels_GroupPermissionsKeepSourceOwnership(t *testing.T) {
	for _, allowed := range []string{"claude-opus-4-6-thinking", "CLAUDE-OPUS-4-6"} {
		permission := GroupModelAllowlist{Enabled: true, Models: []string{allowed}}
		visible := []string{"claude-opus-4-6"}
		require.Equal(t, []string{allowed}, permission.FilterForListing(visible), "raw permissions retain normalization")
		want := []string{}
		if allowed == "CLAUDE-OPUS-4-6" {
			want = visible
		}
		require.Equal(t, want, FilterDiscoveryGroupModelIDs(permission, visible, nil, visible))
		require.Equal(t, []string{allowed}, FilterDiscoveryGroupModelIDs(permission, visible, visible, visible), "native contribution keeps legacy normalization")
		require.Equal(t, []string{allowed}, FilterDiscoveryGroupModelIDs(permission, append(visible, allowed), []string{allowed}, visible), "explicit concrete aliases remain visible")
	}
	permission := GroupModelAllowlist{Enabled: true, Models: []string{"claude-opus-4-6"}}
	thinking := []string{"claude-opus-4-6-thinking"}
	require.Empty(t, FilterDiscoveryGroupModelIDs(permission, thinking, thinking, nil), "native reverse-thinking listing contract is unchanged")
	require.Equal(t, thinking, FilterDiscoveryGroupModelIDs(permission, thinking, nil, thinking))
	require.Equal(t, thinking, FilterDiscoveryGroupModelIDs(permission, thinking, thinking, thinking), "an AG contribution remains independently visible")
}

func TestDiscoveryModels_CodexPreservesProjectedNames(t *testing.T) {
	const visible = "claude-opus-4-6"
	group := &Group{ModelAllowlist: GroupModelAllowlist{Enabled: true, Models: []string{"CLAUDE-OPUS-4-6"}}}
	require.Equal(t, []string{"CLAUDE-OPUS-4-6"}, FilterCodexModelIDsForGroup([]string{visible}, group))
	require.Equal(t, []string{visible}, FilterCodexDiscoveryModelIDsForGroup([]string{visible, "gpt-image-2", "routing-*", "codex-auto-fast"}, group))
	group.ModelAllowlist.Models = append(group.ModelAllowlist.Models, "codex-auto-fast")
	require.Equal(t, []string{visible, "codex-auto-fast"}, FilterCodexDiscoveryModelIDsForGroup([]string{visible, "codex-auto-fast", "gpt-image-2"}, group))
}

func TestAntigravityCatalogModesIDEGeminiRestrictedChannel(t *testing.T) {
	for _, source := range []string{BillingModelSourceRequested, BillingModelSourceUpstream} {
		t.Run(source, func(t *testing.T) {
			groupID := int64(84)
			allowed := []string{"gemini-4-hydrogen-low", "gemini-4-neon-low"}
			settings, _ := discoverySettingsForTest(t, allowed[0], allowed[1], "gemini-4-hydrogen-high", "gemini-3.1-flash-image", "claude-sonnet-4-6")
			account := Account{ID: 1, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Extra: map[string]any{AntigravityRequestModeExtraKey: "ide", "mixed_scheduling": true}}
			channel := &Channel{ID: 1, Status: StatusActive, GroupIDs: []int64{groupID}, RestrictModels: true, BillingModelSource: source, ModelPricing: []ChannelModelPricing{{Platform: PlatformGemini, Models: allowed}}}
			cache := newEmptyChannelCache()
			cache.loadedAt = time.Now()
			cache.byID[channel.ID] = channel
			cache.channelByGroupID[groupID] = channel
			cache.groupPlatform[groupID] = PlatformGemini
			expandPricingToCache(cache, channel, groupID, PlatformGemini)
			channels := &ChannelService{}
			channels.cache.Store(cache)
			svc := &GatewayService{settingService: settings, channelService: channels, accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {account}}}}
			require.Equal(t, allowed, svc.GetAvailableModels(t.Context(), &groupID, PlatformGemini))
			models, err := svc.GetDiscoveryModelsWithError(t.Context(), &groupID, PlatformGemini)
			require.NoError(t, err)
			require.Equal(t, allowed, models)
		})
	}
}

func TestDiscoveryModels_ChannelRestrictions(t *testing.T) {
	for _, source := range []string{BillingModelSourceRequested, BillingModelSourceUpstream} {
		t.Run(source, func(t *testing.T) {
			groupID := int64(84)
			settings, _ := discoverySettingsForTest(t, "company-visible", "company-blocked")
			accounts := []Account{{ID: 1, Platform: PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": map[string]any{"company-*": "gemini-3-flash", "company-blocked": "gemini-3-pro-high"}}}}
			allowed := "company-visible"
			if source == BillingModelSourceUpstream {
				allowed = "gemini-3-flash"
			}
			channel := &Channel{ID: 1, Status: StatusActive, GroupIDs: []int64{groupID}, RestrictModels: true, BillingModelSource: source, ModelPricing: []ChannelModelPricing{{Platform: PlatformGemini, Models: []string{allowed}}}}
			cache := newEmptyChannelCache()
			cache.loadedAt = time.Now()
			cache.byID[channel.ID] = channel
			cache.channelByGroupID[groupID] = channel
			cache.groupPlatform[groupID] = PlatformGemini
			expandPricingToCache(cache, channel, groupID, PlatformGemini)
			channels := &ChannelService{}
			channels.cache.Store(cache)
			svc := &GatewayService{accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: accounts}}, settingService: settings, channelService: channels}
			models, err := svc.GetDiscoveryModelsWithError(context.Background(), &groupID, PlatformGemini)
			require.NoError(t, err)
			require.Equal(t, []string{"company-visible"}, models)
		})
	}
}

func TestDiscoveryModels_AdminGroupCandidatesRespectAccountProjection(t *testing.T) {
	ctx := context.Background()
	settings, _ := discoverySettingsForTest(t, "company-visible", "unsupported")
	accounts := &groupModelsCandidatesAccountRepoStub{accounts: []Account{{ID: 1, Platform: PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"company-*": "gemini-3-flash", "hidden": "gemini-3-flash"}}}}}
	svc := &adminServiceImpl{settingService: settings, accountRepo: accounts, groupRepo: &groupModelsCandidatesGroupRepoStub{groups: map[int64]*Group{99: {ID: 99, Platform: PlatformAntigravity}}}}
	models, err := svc.GetGroupModelsListCandidates(ctx, 99, PlatformAntigravity)
	require.NoError(t, err)
	require.Equal(t, []string{"company-visible", "hidden"}, models)
	ids := []string{"unsupported"}
	_, err = settings.UpdateGoogleSettings(ctx, &GoogleSettingsPatch{AntigravityModelIDs: &ids})
	require.NoError(t, err)
	models, err = svc.GetGroupModelsListCandidates(ctx, 99, PlatformAntigravity)
	require.NoError(t, err)
	require.Equal(t, []string{"hidden"}, models)
	models, err = svc.GetGroupModelsListCandidates(ctx, 99, PlatformComposite)
	require.NoError(t, err)
	require.Contains(t, models, "gemini-4-argon", "native default contribution remains independent")
	require.NotContains(t, models, "unsupported")
	require.Contains(t, models, "hidden")
}

func TestGetAvailableModels_GeminiAntigravityInventory(t *testing.T) {
	for _, restricted := range []bool{false, true} {
		name := "unrestricted"
		if restricted {
			name = "restricted"
		}
		t.Run(name, func(t *testing.T) {
			groupID := int64(42)
			accounts := []Account{
				{ID: 1, Platform: PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": map[string]any{
					"company-model":      "gemini-3-flash",
					"claude-alias":       "gemini-3-flash",
					"gemini-false-alias": "claude-sonnet-4-5",
					"gemini-blocked":     "claude-sonnet-4-5",
				}}},
				{ID: 2, Platform: PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"native-alias": "native-upstream", "gemini-false-alias": "gemini-3-flash"}}},
				{ID: 3, Platform: PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"disabled-mixed": "gemini-3-flash"}}},
			}
			svc := &GatewayService{accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: accounts}}}
			if restricted {
				channel := &Channel{ID: 1, Status: StatusActive, GroupIDs: []int64{groupID}, RestrictModels: true, BillingModelSource: BillingModelSourceRequested, ModelPricing: []ChannelModelPricing{{Platform: PlatformGemini, Models: []string{"company-model", "claude-alias", "gemini-false-alias", "gemini-empty", "gemini-blocked", "native-alias", "disabled-mixed"}}}}
				cache := newEmptyChannelCache()
				cache.loadedAt = time.Now()
				cache.byID[channel.ID] = channel
				cache.channelByGroupID[groupID] = channel
				cache.groupPlatform[groupID] = PlatformGemini
				expandPricingToCache(cache, channel, groupID, PlatformGemini)
				svc.channelService = &ChannelService{}
				svc.channelService.cache.Store(cache)
			}
			models := svc.GetAvailableModels(context.Background(), &groupID, PlatformGemini)
			require.Contains(t, models, "company-model")
			require.Contains(t, models, "claude-alias")
			require.Contains(t, models, "native-alias")
			require.Contains(t, models, "gemini-false-alias", "native account may independently contribute the same alias")
			require.NotContains(t, models, "gemini-empty")
			require.NotContains(t, models, "gemini-blocked")
			require.NotContains(t, models, "disabled-mixed")
			if restricted {
				require.Len(t, models, 4)
			}
		})
	}
}

func TestGetAvailableModels_GeminiAntigravityDefaultInventory(t *testing.T) {
	groupID := int64(43)
	account := Account{ID: 1, Platform: PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}}
	svc := &GatewayService{accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {account}}}}
	models := svc.GetAvailableModels(context.Background(), &groupID, PlatformGemini)
	require.NotEmpty(t, models)
	require.Contains(t, models, "gemini-3-flash")
	for model, target := range account.GetModelMapping() {
		if isAntigravityGeminiModel(target) {
			require.Contains(t, models, model)
		} else {
			require.NotContains(t, models, model)
		}
	}
	for _, platform := range []string{PlatformAnthropic, PlatformAntigravity, ""} {
		allModels := svc.GetAvailableModels(context.Background(), &groupID, platform)
		require.Len(t, allModels, len(account.GetModelMapping()), platform)
	}
}

func TestAccountModelCanContributeInventory_UsesEffectiveMapping(t *testing.T) {
	account := &Account{Platform: PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{
		"company-*":      "gemini-3-flash",
		"gemini-*":       "claude-sonnet-4-5",
		"gemini-allowed": "gemini-3-flash",
	}}}
	for _, tt := range []struct {
		model string
		want  bool
	}{
		{"company-chat", true},
		{"models/company-chat", true},
		{"gemini-blocked", false},
		{"gemini-allowed", true},
		{"missing-alias", false},
	} {
		t.Run(tt.model, func(t *testing.T) {
			require.Equal(t, tt.want, accountModelCanContributeInventory(account, PlatformGemini, tt.model))
		})
	}
	for _, platform := range []string{PlatformAnthropic, PlatformAntigravity, PlatformOpenAI, PlatformKiro, ""} {
		require.True(t, accountModelCanContributeInventory(account, platform, "gemini-blocked"))
	}
}

func TestAntigravityGeminiModelIDs_UsesMappedTargets(t *testing.T) {
	account := Account{ID: 1, Platform: PlatformAntigravity, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"model_mapping": map[string]any{
		"company-model":      "gemini-3-flash",
		"claude-alias":       "gemini-3-flash",
		"gemini-false-alias": "claude-sonnet-4-5",
	}}}
	svc := &GeminiMessagesCompatService{accountRepo: &mockAccountRepoForGemini{accounts: []Account{account}}}
	models, err := svc.AntigravityGeminiModelIDs(context.Background(), nil, false)
	require.NoError(t, err)
	require.Contains(t, models, "company-model")
	require.Contains(t, models, "claude-alias")
	require.NotContains(t, models, "gemini-3-flash", "only configured request keys contribute")
	require.NotContains(t, models, "gemini-false-alias")
	require.NotContains(t, models, "gemini-empty")
	models, err = svc.AntigravityGeminiModelIDs(context.Background(), nil, true)
	require.NoError(t, err)
	require.Empty(t, models, "mixed scheduling must be explicitly enabled")
	account.Extra = map[string]any{"mixed_scheduling": true}
	svc.accountRepo = &mockAccountRepoForGemini{accounts: []Account{account}}
	models, err = svc.AntigravityGeminiModelIDs(context.Background(), nil, true)
	require.NoError(t, err)
	require.Contains(t, models, "company-model")
}

func TestDiagnoseModelAvailabilityForPlatform_NoModel_AlwaysAvailable(t *testing.T) {
	repo := &mockAccountRepoForPlatform{accounts: nil, accountsByID: map[int64]*Account{}}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "", PlatformOpenAI)

	require.True(t, diag.HasAccountsInPool, "empty model must return HasAccountsInPool=true so caller stays on 503")
	require.True(t, diag.HasModelSupport, "empty model must return HasModelSupport=true so caller stays on 503")
}

func TestDiagnoseModelAvailabilityForPlatform_EmptyPlatform_AlwaysAvailable(t *testing.T) {
	repo := &mockAccountRepoForPlatform{accounts: nil, accountsByID: map[int64]*Account{}}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5", "")

	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport, "empty platform must fall back to {true,true} so caller stays on 503")
}

func TestDiagnoseModelAvailabilityForPlatform_NilReceiver(t *testing.T) {
	var svc *GatewayService

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5", PlatformOpenAI)

	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport)
}

func TestDiagnoseModelAvailabilityForPlatform_NoAccountsInPool(t *testing.T) {
	repo := &mockAccountRepoForPlatform{accounts: nil, accountsByID: map[int64]*Account{}}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5", PlatformOpenAI)

	require.False(t, diag.HasAccountsInPool)
	require.False(t, diag.HasModelSupport, "no accounts means no support; caller stays on 503 (empty-pool branch)")
}

func TestDiagnoseModelAvailabilityForPlatform_ExplicitMappingMatches(t *testing.T) {
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{
				ID:          1,
				Platform:    PlatformOpenAI,
				Status:      StatusActive,
				Schedulable: true,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"gpt-5.1-codex-mini": "gpt-5.1-codex-mini"},
				},
			},
		},
		accountsByID: map[int64]*Account{},
	}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5.1-codex-mini", PlatformOpenAI)

	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport)
}

func TestDiagnoseModelAvailabilityForPlatform_EmptyMappingAllowsAll(t *testing.T) {
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{ID: 1, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true /* no ModelMapping = allow all */},
		},
		accountsByID: map[int64]*Account{},
	}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5.1-codex-mini", PlatformOpenAI)

	require.True(t, diag.HasModelSupport, "empty model_mapping must be treated as 'allow all' (Account.IsModelSupported semantics)")
}

func TestDiagnoseModelAvailabilityForPlatform_WildcardMappingMatches(t *testing.T) {
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{
				ID:          1,
				Platform:    PlatformOpenAI,
				Status:      StatusActive,
				Schedulable: true,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"*": "gpt-5"},
				},
			},
		},
		accountsByID: map[int64]*Account{},
	}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5.1-codex-mini", PlatformOpenAI)

	require.True(t, diag.HasModelSupport, "wildcard mapping must classify the request as 'serviceable'")
}

func TestDiagnoseModelAvailabilityForPlatform_NoMatchingModel_ReturnsNotFoundSignal(t *testing.T) {
	groupID := int64(42)
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{
				ID:          1,
				Platform:    PlatformOpenAI,
				Status:      StatusActive,
				Schedulable: true,
				AccountGroups: []AccountGroup{
					{GroupID: groupID},
				},
				Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5": "gpt-5"}},
			},
			{
				ID:          2,
				Platform:    PlatformOpenAI,
				Status:      StatusActive,
				Schedulable: true,
				AccountGroups: []AccountGroup{
					{GroupID: groupID},
				},
				Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5-mini": "gpt-5-mini"}},
			},
		},
		accountsByID: map[int64]*Account{},
	}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "gpt-5.1-codex-mini", PlatformOpenAI)

	require.True(t, diag.HasAccountsInPool, "group has OpenAI accounts")
	require.False(t, diag.HasModelSupport, "no account mapping admits the requested model — handler should return 404")
}

func TestDiagnoseModelAvailabilityForPlatform_RateLimitedSupportingAccountRemainsConfigured(t *testing.T) {
	groupID := int64(42)
	cooldownUntil := time.Now().Add(time.Hour)
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{
				ID:                     1,
				Platform:               PlatformAnthropic,
				Status:                 StatusActive,
				Schedulable:            true,
				RateLimitResetAt:       &cooldownUntil,
				OverloadUntil:          &cooldownUntil,
				TempUnschedulableUntil: &cooldownUntil,
				AccountGroups:          []AccountGroup{{GroupID: groupID}},
				Credentials: map[string]any{
					"model_mapping": map[string]any{"claude-opus-4-8": "claude-opus-4-8"},
				},
			},
		},
		accountsByID: map[int64]*Account{},
	}
	require.False(t, repo.accounts[0].IsSchedulable(), "test account must be excluded from normal scheduling while cooling down")
	svc := &GatewayService{
		accountRepo:       repo,
		cfg:               testConfig(),
		schedulerSnapshot: &SchedulerSnapshotService{}, // diagnosis must bypass the transient-only snapshot
	}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "claude-opus-4-8", PlatformAnthropic)

	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport, "a configured model remains supported while every matching account is temporarily cooling down")
}

func TestIsOpenAIAccountRequestedModelCompatible_PreservesUnifiedRules(t *testing.T) {
	ctx := context.Background()

	mapped := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"model_mapping":       map[string]any{"claude-opus-4.7": "gpt-5.1"},
			"openai_capabilities": []any{"chat_completions"},
		},
	}
	require.True(t, isOpenAIAccountRequestedModelCompatible(ctx, mapped, "claude-opus-4.7", nil, OpenAIEndpointCapabilityResponses))
	require.False(t, isOpenAIAccountRequestedModelCompatible(ctx, mapped, "claude-sonnet-4.6", nil, OpenAIEndpointCapabilityResponses), "known Claude models require an explicit OpenAI account mapping")
	require.False(t, isOpenAIAccountRequestedModelCompatible(ctx, mapped, "claude-opus-4.7", nil, OpenAIEndpointCapabilityEmbeddings))

	fireFly := &Account{Platform: PlatformOpenAI, Type: AccountTypeFireFly}
	require.True(t, isOpenAIAccountRequestedModelCompatible(ctx, fireFly, "gpt-image-2", nil))
	require.False(t, isOpenAIAccountRequestedModelCompatible(ctx, fireFly, "gpt-5.1", nil, OpenAIEndpointCapabilityResponses))

	kiroFree := &Account{Platform: PlatformKiro, Type: AccountTypeOAuth, Extra: map[string]any{"kiro_subscription_title": "KIRO FREE"}}
	require.False(t, isOpenAIAccountRequestedModelCompatible(ctx, kiroFree, "claude-sonnet-4.6", nil, OpenAIEndpointCapabilityResponses))
}

func TestOpenAIDiagnoseModelAvailabilityForPlatform_RateLimitedSupportingAccountRemainsConfigured(t *testing.T) {
	groupID := int64(43)
	cooldownUntil := time.Now().Add(time.Hour)
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{
				ID:                     2,
				Platform:               PlatformOpenAI,
				Status:                 StatusActive,
				Schedulable:            true,
				RateLimitResetAt:       &cooldownUntil,
				OverloadUntil:          &cooldownUntil,
				TempUnschedulableUntil: &cooldownUntil,
				AccountGroups:          []AccountGroup{{GroupID: groupID}},
				Credentials: map[string]any{
					"model_mapping": map[string]any{"claude-opus-4-8": "claude-opus-4-8"},
				},
			},
		},
		accountsByID: map[int64]*Account{},
	}
	require.False(t, repo.accounts[0].IsSchedulable(), "test account must be excluded from normal scheduling while cooling down")
	svc := &OpenAIGatewayService{
		accountRepo:       repo,
		cfg:               testConfig(),
		schedulerSnapshot: &SchedulerSnapshotService{}, // diagnosis must bypass the transient-only snapshot
	}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "claude-opus-4-8", PlatformOpenAI)

	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport, "OpenAI-compatible diagnosis must keep transiently limited supporting accounts in the configured pool")
}

func TestDiagnoseModelAvailabilityForPlatform_WrongPlatformFiltersOut(t *testing.T) {
	// Group has only Anthropic accounts; user routes to OpenAI gateway.
	// Diagnosis must NOT see Anthropic accounts (listSchedulableAccounts filters
	// by platform), so HasAccountsInPool is false and the caller stays on 503.
	repo := &mockAccountRepoForPlatform{
		accounts: []Account{
			{
				ID:          1,
				Platform:    PlatformAnthropic,
				Status:      StatusActive,
				Schedulable: true,
				Credentials: map[string]any{"model_mapping": map[string]any{"claude-sonnet-4-5": "claude-sonnet-4-5"}},
			},
		},
		accountsByID: map[int64]*Account{},
	}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, "gpt-5", PlatformOpenAI)

	require.False(t, diag.HasAccountsInPool, "OpenAI route must not see Anthropic accounts in pool")
	require.False(t, diag.HasModelSupport)
}

func retryAfterTestAccount(id int64, platform string, groupID int64, cooldown time.Duration) Account {
	acc := Account{
		ID:            id,
		Platform:      platform,
		Status:        StatusActive,
		Schedulable:   true,
		AccountGroups: []AccountGroup{{GroupID: groupID}},
		Credentials: map[string]any{
			"model_mapping": map[string]any{"claude-opus-4-8": "claude-opus-4-8"},
		},
	}
	if cooldown > 0 {
		until := time.Now().Add(cooldown)
		acc.RateLimitResetAt = &until
	}
	return acc
}

func TestDiagnoseModelAvailability_RetryAfterHint(t *testing.T) {
	groupID := int64(44)
	tests := []struct {
		name      string
		cooldowns []time.Duration
		want      func(t *testing.T, seconds int)
	}{
		{
			name:      "mixed pool with runtime-filtered account omits hint",
			cooldowns: []time.Duration{0, 2 * time.Hour},
			want:      func(t *testing.T, s int) { require.Equal(t, 0, s) },
		},
		{
			name:      "all cooling picks earliest",
			cooldowns: []time.Duration{90 * time.Second, 2 * time.Hour},
			want:      func(t *testing.T, s int) { require.InDelta(t, 90, s, 2) },
		},
		{
			name:      "all cooling is capped at the default maximum",
			cooldowns: []time.Duration{2 * time.Hour, 3 * time.Hour},
			want:      func(t *testing.T, s int) { require.Equal(t, DownstreamRetryAfterMaxSeconds(nil), s) },
		},
	}
	for _, tt := range tests {
		t.Run("anthropic/"+tt.name, func(t *testing.T) {
			repo := &mockAccountRepoForPlatform{accountsByID: map[int64]*Account{}}
			for i, c := range tt.cooldowns {
				repo.accounts = append(repo.accounts, retryAfterTestAccount(int64(i+1), PlatformAnthropic, groupID, c))
			}
			svc := &GatewayService{accountRepo: repo, cfg: testConfig(), schedulerSnapshot: &SchedulerSnapshotService{}}
			diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "claude-opus-4-8", PlatformAnthropic)
			require.True(t, diag.HasModelSupport)
			tt.want(t, diag.RetryAfterSeconds)
		})
		t.Run("openai/"+tt.name, func(t *testing.T) {
			repo := &mockAccountRepoForPlatform{accountsByID: map[int64]*Account{}}
			for i, c := range tt.cooldowns {
				repo.accounts = append(repo.accounts, retryAfterTestAccount(int64(i+1), PlatformOpenAI, groupID, c))
			}
			svc := &OpenAIGatewayService{accountRepo: repo, cfg: testConfig(), schedulerSnapshot: &SchedulerSnapshotService{}}
			diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "claude-opus-4-8", PlatformOpenAI)
			require.True(t, diag.HasModelSupport)
			tt.want(t, diag.RetryAfterSeconds)
		})
	}
}

func kiroMappedAccountForModelInventoryTest(id int64) Account {
	return Account{
		ID:       id,
		Platform: PlatformKiro,
		Credentials: map[string]any{"model_mapping": map[string]any{
			"claude-opus-4.6":   "claude-opus-4.6",
			"claude-sonnet-5-5": "claude-sonnet-5.5",
		}},
	}
}

func TestGetAvailableModels_KiroTargetListsKiroMappedModels(t *testing.T) {
	groupID := int64(51)
	kiroAccount := kiroMappedAccountForModelInventoryTest(1)
	svc := &GatewayService{accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {kiroAccount}}}}

	kiroModels := svc.GetAvailableModels(context.Background(), &groupID, PlatformKiro)
	expected := AccountAvailableModelIDs(context.Background(), nil, &kiroAccount)

	require.NotEmpty(t, expected)
	require.Contains(t, kiroModels, "claude-opus-4.6", "dotted Kiro mapping keys must be listed")
	require.ElementsMatch(t, expected, kiroModels)
	require.Empty(t, svc.GetAvailableModels(context.Background(), &groupID, PlatformAnthropic))
	require.Empty(t, svc.GetAvailableModels(context.Background(), &groupID, PlatformOpenAI))
}

func TestGetAvailableModels_AnthropicGroupListsAnthropicModels(t *testing.T) {
	groupID := int64(52)
	kiroAccount := kiroMappedAccountForModelInventoryTest(2)
	accounts := []Account{
		{ID: 1, Platform: PlatformAnthropic, Credentials: map[string]any{"model_mapping": map[string]any{"anthropic-alias": "claude-sonnet-4-5"}}},
		kiroAccount,
	}
	svc := &GatewayService{accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: accounts}}}

	models := svc.GetAvailableModels(context.Background(), &groupID, PlatformAnthropic)
	require.Equal(t, []string{"anthropic-alias"}, models)
}

func TestGetAvailableModels_GeminiGroupExcludesKiroAccounts(t *testing.T) {
	groupID := int64(53)
	accounts := []Account{
		{ID: 1, Platform: PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"gemini-alias": "gemini-3-flash"}}},
		kiroMappedAccountForModelInventoryTest(2),
	}
	svc := &GatewayService{accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: accounts}}}

	models := svc.GetAvailableModels(context.Background(), &groupID, PlatformGemini)
	require.Equal(t, []string{"gemini-alias"}, models)
}

func TestModelListProjectionPlatforms_UsesTargetAccountPools(t *testing.T) {
	require.Equal(t, []string{PlatformAnthropic, PlatformAntigravity}, modelListProjectionPlatforms(PlatformAnthropic))
	require.Equal(t, []string{PlatformGemini, PlatformAntigravity}, modelListProjectionPlatforms(PlatformGemini))
	require.Equal(t, []string{PlatformOpenAI}, modelListProjectionPlatforms(PlatformOpenAI))
	require.Equal(t, []string{PlatformKiro}, modelListProjectionPlatforms(PlatformKiro))
}

func diagnoseRepoForTest(groupID int64, accounts ...Account) *mockAccountRepoForPlatform {
	repo := &mockAccountRepoForPlatform{accountsByID: map[int64]*Account{}}
	for _, account := range accounts {
		account.Status = StatusActive
		account.Schedulable = true
		account.AccountGroups = []AccountGroup{{GroupID: groupID}}
		repo.accounts = append(repo.accounts, account)
	}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	return repo
}

func TestDiagnoseModelAvailabilityForPlatform_AnthropicPoolIsIsolated(t *testing.T) {
	groupID := int64(61)
	svc := &GatewayService{accountRepo: diagnoseRepoForTest(groupID, kiroMappedAccountForModelInventoryTest(1)), cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "claude-opus-4.6", PlatformAnthropic)
	require.False(t, diag.HasAccountsInPool)
	require.False(t, diag.HasModelSupport)
}

func TestDiagnoseModelAvailabilityForPlatform_KiroTargetMatchesModelList(t *testing.T) {
	groupID := int64(62)
	kiroAccount := kiroMappedAccountForModelInventoryTest(1)
	svc := &GatewayService{accountRepo: diagnoseRepoForTest(groupID, kiroAccount), cfg: testConfig()}

	listed := AccountAvailableModelIDs(context.Background(), nil, &kiroAccount)
	require.NotEmpty(t, listed)
	for _, model := range listed {
		require.True(t, svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, model, PlatformKiro).HasModelSupport, model)
	}
	// claude-sonnet-5-5 is a mapping key whose target is outside the Kiro
	// subscription catalog, so it is neither listed nor diagnosed as supported.
	require.NotContains(t, listed, "claude-sonnet-5-5")
	require.False(t, svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "claude-sonnet-5-5", PlatformKiro).HasModelSupport)
}

func TestDiagnoseModelAvailabilityForPlatform_GeminiGroupIgnoresKiro(t *testing.T) {
	groupID := int64(63)
	svc := &GatewayService{accountRepo: diagnoseRepoForTest(groupID, kiroMappedAccountForModelInventoryTest(1)), cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "claude-opus-4.6", PlatformGemini)
	require.False(t, diag.HasAccountsInPool, "Gemini diagnosis must not see Kiro accounts")
	require.False(t, diag.HasModelSupport)
}

func TestGatewaySchedulingKiroConfiguredCatalogModel(t *testing.T) {
	for _, tt := range []struct {
		name      string
		free      bool
		mapping   map[string]any
		requested string
		supported bool
	}{
		{"unmapped", false, nil, "claude-sonnet-5.5", true},
		{"empty mapping", false, map[string]any{}, "claude-sonnet-5.5", true},
		{"free excludes paid", true, nil, "claude-sonnet-5.5", false},
		{"explicit alias", false, map[string]any{"alias": "claude-sonnet-5.5"}, "alias", true},
		{"explicit miss", false, map[string]any{"alias": "claude-sonnet-5.5"}, "claude-sonnet-5.5", false},
		{"explicit invalid target", false, map[string]any{"alias": "missing"}, "alias", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			groupID := int64(51056)
			account := Account{ID: 55002, Platform: PlatformKiro, Type: AccountTypeOAuth, Concurrency: 1, GroupIDs: []int64{groupID}}
			if tt.free {
				account.Extra = map[string]any{"kiro_subscription_title": "KIRO FREE"}
			}
			if tt.mapping != nil {
				account.Credentials = map[string]any{"model_mapping": tt.mapping}
			}
			settings := newKiroTestSettingService(newKiroTestSettingRepo())
			require.NoError(t, settings.UpdateKiroSettings(ctx, &KiroSystemSettings{
				CreditUSDRate: 0.04, DefaultRegion: "us-east-1", FreeModelIDs: []string{"auto"}, PaidModelIDs: []string{"claude-sonnet-5.5"},
			}))
			concurrency, _ := newFakeFlowConcurrencyService()
			svc := &GatewayService{
				accountRepo: diagnoseRepoForTest(groupID, account), cfg: testConfig(), settingService: settings,
				groupRepo: &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: {ID: groupID, Platform: PlatformKiro, Status: StatusActive, Hydrated: true}}},
				cache:     &schedulerTestGatewayCache{}, concurrencyService: concurrency,
				kiroAccountFlowLimiter: testKiroFlowLimiter(newFakeKiroAccountFlowStore(), concurrency, defaultFlowOptions()),
			}
			diag := svc.DiagnoseModelAvailabilityForPlatform(ctx, &groupID, tt.requested, PlatformKiro)
			require.True(t, diag.HasAccountsInPool)
			require.Equal(t, tt.supported, diag.HasModelSupport)
			require.Equal(t, tt.supported, svc.isModelSupportedByAccount(&account, tt.requested))
			if tt.supported {
				require.Contains(t, AccountAvailableModelIDs(ctx, settings, &account), tt.requested)
			}
			selected, err := svc.SelectAccountForModel(ctx, &groupID, "", tt.requested)
			if tt.supported {
				require.NoError(t, err)
				require.Equal(t, account.ID, selected.ID)
			} else {
				require.ErrorIs(t, err, ErrNoAvailableAccounts)
				require.Nil(t, selected)
			}
			selection, err := svc.SelectAccountWithLoadAwareness(ctx, &groupID, "", tt.requested, nil, "", 0)
			if !tt.supported {
				require.ErrorIs(t, err, ErrNoAvailableAccounts)
				require.Nil(t, selection)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, selection)
			require.Equal(t, account.ID, selection.Account.ID)
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
		})
	}
}

func TestDiagnoseModelAvailabilityForPlatform_OpenAIPoolIsIsolated(t *testing.T) {
	groupID := int64(64)
	repo := diagnoseRepoForTest(groupID, kiroMappedAccountForModelInventoryTest(1))
	svc := &GatewayService{accountRepo: repo, cfg: testConfig()}

	diag := svc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "claude-opus-4.6", PlatformOpenAI)
	require.False(t, diag.HasAccountsInPool)
	require.False(t, diag.HasModelSupport)

	openAISvc := &OpenAIGatewayService{accountRepo: repo, cfg: testConfig()}
	diag = openAISvc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "claude-opus-4.6", PlatformOpenAI)
	require.False(t, diag.HasAccountsInPool)
	require.False(t, diag.HasModelSupport)
	diag = openAISvc.DiagnoseModelAvailabilityForPlatform(context.Background(), &groupID, "claude-opus-4.6", PlatformKiro)
	require.True(t, diag.HasAccountsInPool)
	require.True(t, diag.HasModelSupport)
	require.Equal(t, []string{PlatformOpenAI}, openAIModelAvailabilityCandidatePlatforms(PlatformOpenAI))
	require.Equal(t, []string{PlatformKiro}, openAIModelAvailabilityCandidatePlatforms(PlatformKiro))
}
