package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type gatewayModelsAccountRepoStub struct {
	service.AccountRepository

	byGroup map[int64][]service.Account
}

func TestGatewayModelsAnthropicLongContextVariants(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 8880
	for _, test := range []struct {
		name          string
		platform      string
		mapping       map[string]any
		metadata      map[string]service.UpstreamModelMetadata
		allowlist     []string
		routing       map[string][]int64
		otherAccounts []service.Account
		wantVariants  []string
		absent        []string
	}{
		{name: "mapped target and threshold", mapping: map[string]any{"public": "upstream", "short": "short", "max-only": "max-only"},
			metadata:     map[string]service.UpstreamModelMetadata{"upstream": {ContextWindow: 900_000}, "short": {ContextWindow: 899_999}, "max-only": {MaxContextWindow: 1_000_000}, "hidden": {ContextWindow: 1_000_000}},
			wantVariants: []string{"public[1m]"}, absent: []string{"upstream", "upstream[1m]", "hidden", "hidden[1m]", "short[1m]", "max-only[1m]", claude.DefaultModels[0].ID}},
		{name: "wildcard mappings are not concrete variants", mapping: map[string]any{"public*": "upstream"},
			metadata: map[string]service.UpstreamModelMetadata{"upstream": {ContextWindow: 1_000_000}}, absent: []string{"public*[1m]"}},
		{name: "source metadata cannot override mapped target", mapping: map[string]any{"public": "short"},
			metadata: map[string]service.UpstreamModelMetadata{"public": {ContextWindow: 1_000_000}, "short": {ContextWindow: 200_000}}, absent: []string{"public[1m]"}},
		{name: "no duplicate suffix", mapping: map[string]any{"public": "upstream", "public[1m]": "upstream", "other[1M]": "upstream"},
			metadata: map[string]service.UpstreamModelMetadata{"upstream": {ContextWindow: 1_000_000}}, wantVariants: []string{"public[1m]", "other[1M]"}, absent: []string{"public[1m][1m]", "other[1M][1m]"}},
		{name: "allowlist filters variants", mapping: map[string]any{"public": "upstream", "private": "upstream"},
			metadata: map[string]service.UpstreamModelMetadata{"upstream": {ContextWindow: 1_000_000}}, allowlist: []string{"public"}, absent: []string{"public[1m]", "private", "private[1m]"}},
		{name: "allowlist can select variant", mapping: map[string]any{"public": "upstream"},
			metadata: map[string]service.UpstreamModelMetadata{"upstream": {ContextWindow: 1_000_000}}, allowlist: []string{"public[1m]"}, wantVariants: []string{"public[1m]"}, absent: []string{"public"}},
		{name: "routing excludes metadata account", mapping: map[string]any{"public": "upstream"},
			metadata: map[string]service.UpstreamModelMetadata{"upstream": {ContextWindow: 1_000_000}}, routing: map[string][]int64{"public": {2}}, absent: []string{"public[1m]"}},
		{name: "routing includes metadata account", mapping: map[string]any{"public": "upstream"},
			metadata: map[string]service.UpstreamModelMetadata{"upstream": {ContextWindow: 1_000_000}}, routing: map[string][]int64{"pub*": {1}}, wantVariants: []string{"public[1m]"}},
		{name: "non-Anthropic listing", platform: service.PlatformOpenAI, mapping: map[string]any{"public": "upstream"},
			metadata: map[string]service.UpstreamModelMetadata{"upstream": {ContextWindow: 1_000_000}}, absent: []string{"public[1m]"}},
		{name: "unmapped defaults", metadata: map[string]service.UpstreamModelMetadata{claude.DefaultModels[0].ID: {ContextWindow: 1_000_000}, "hidden": {ContextWindow: 1_000_000}},
			wantVariants: []string{claude.DefaultModels[0].ID + "[1m]"}, absent: []string{"hidden", "hidden[1m]"}},
		{name: "other platform account metadata", mapping: map[string]any{"public": "upstream"},
			otherAccounts: []service.Account{{ID: 2, Platform: service.PlatformOpenAI, Extra: map[string]any{service.UpstreamModelMetadataExtraKey: service.UpstreamModelMetadataSnapshot{Models: map[string]service.UpstreamModelMetadata{"upstream": {ContextWindow: 1_000_000}}}}}}, absent: []string{"public[1m]"}},
		{name: "unsupported model metadata", mapping: map[string]any{"public": "upstream"},
			otherAccounts: []service.Account{{ID: 2, Platform: service.PlatformAnthropic, Credentials: map[string]any{"model_mapping": map[string]any{"private": "private"}}, Extra: map[string]any{service.UpstreamModelMetadataExtraKey: service.UpstreamModelMetadataSnapshot{Models: map[string]service.UpstreamModelMetadata{"public": {ContextWindow: 1_000_000}}}}}}, absent: []string{"public[1m]"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			platform := test.platform
			if platform == "" {
				platform = service.PlatformAnthropic
			}
			account := service.Account{ID: 1, Platform: platform, Type: service.AccountTypeOAuth, Credentials: map[string]any{"model_mapping": test.mapping}}
			account.SetUpstreamModelMetadataSnapshot(service.UpstreamModelMetadataSnapshot{Models: test.metadata})
			outsideAccount := service.Account{ID: 3, Platform: service.PlatformAnthropic}
			outsideAccount.SetUpstreamModelMetadataSnapshot(service.UpstreamModelMetadataSnapshot{Models: map[string]service.UpstreamModelMetadata{"upstream": {ContextWindow: 1_000_000}}})
			h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
				groupID: append([]service.Account{account}, test.otherAccounts...), groupID + 1: {outsideAccount},
			}})
			rec := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(rec)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			group := &service.Group{
				ID: groupID, Platform: platform,
				ModelAllowlist:      service.GroupModelAllowlist{Enabled: test.allowlist != nil, Models: test.allowlist},
				ModelRoutingEnabled: test.routing != nil, ModelRouting: test.routing,
			}
			ctx.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group})
			h.Models(ctx)
			require.Equal(t, http.StatusOK, rec.Code)
			var response gatewayModelsResponseForTest
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
			ids := modelIDsForTest(response.Data)
			for _, variant := range test.wantVariants {
				require.Contains(t, ids, variant)
			}
			for _, absent := range test.absent {
				require.NotContains(t, ids, absent)
			}
			require.Len(t, mergeModelIDs(ids, nil), len(ids))
			raw, err := h.localModelIDsForGroup(context.Background(), group, platform, groupModelsRaw)
			require.NoError(t, err)
			for _, variant := range test.wantVariants {
				require.Contains(t, raw, variant)
				detail := requestModelForTest(h, group, variant, "")
				require.Equal(t, http.StatusOK, detail.Code, detail.Body.String())
				var model gatewayModelItemForTest
				require.NoError(t, json.Unmarshal(detail.Body.Bytes(), &model))
				require.Equal(t, variant, model.ID)
			}
			for _, absent := range test.absent {
				require.NotContains(t, raw, absent)
			}
		})
	}
}

func TestGatewayModels_AnthropicLongContextGroupCatalog(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run("mixed="+fmt.Sprint(mixed), func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			group := &f.groups.groups[0]
			group.Platform = service.PlatformAnthropic
			group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"public-a[1m]", "claude-group-catalog-test-thinking"}}
			account := &f.inventory.byGroup[group.ID][0]
			account.Platform = service.PlatformAnthropic
			account.SetUpstreamModelMetadataSnapshot(service.UpstreamModelMetadataSnapshot{Models: map[string]service.UpstreamModelMetadata{
				"private-upstream-a": {ContextWindow: 1_000_000},
			}})
			if mixed {
				f.inventory.byGroup[group.ID] = append(f.inventory.byGroup[group.ID], service.Account{
					ID: 2, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true},
					Credentials: map[string]any{"model_mapping": map[string]any{"claude-group-catalog-test": "claude-opus-4-6"}},
				})
				settings := googleDiscoverySettingsForTest(t, "claude-group-catalog-test")
				f.handler.settingService = settings
				f.handler.gatewayService = newGatewayModelsHandlerForTest(f.inventory, settings).gatewayService
			}
			assertGroupModelsCatalogForTest(t, f, []string{"public-a[1m]"})
		})
	}
}

func TestGatewayModels_AnthropicLongContextChannelRestrictions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const base, variant, upstream = "public-a", "public-a[1m]", "private-upstream-a"
	for _, test := range []struct {
		name            string
		billingSource   string
		priced          []string
		channelTarget   string
		variantUpstream string
		unmapped        bool
		mixedAllowlist  bool
		unrestricted    bool
		wantVariant     bool
	}{
		{name: "unrestricted channel", billingSource: service.BillingModelSourceRequested, priced: []string{base}, unrestricted: true, wantVariant: true},
		{name: "requested base only", billingSource: service.BillingModelSourceRequested, priced: []string{base}},
		{name: "requested exact variant", billingSource: service.BillingModelSourceRequested, priced: []string{base, variant}, wantVariant: true},
		{name: "requested wildcard", billingSource: service.BillingModelSourceRequested, priced: []string{"public-*"}, wantVariant: true},
		{name: "upstream base only", billingSource: service.BillingModelSourceUpstream, priced: []string{upstream}},
		{name: "upstream native variant", billingSource: service.BillingModelSourceUpstream, priced: []string{claude.DefaultModels[0].ID, claude.DefaultModels[0].ID + "[1m]"}, unmapped: true, wantVariant: true},
		{name: "upstream explicit variant", billingSource: service.BillingModelSourceUpstream, priced: []string{upstream, "long-upstream"}, variantUpstream: "long-upstream", wantVariant: true},
		{name: "upstream rejects explicit variant target", billingSource: service.BillingModelSourceUpstream, priced: []string{upstream}, variantUpstream: "long-upstream"},
		{name: "channel mapped variant", billingSource: service.BillingModelSourceChannelMapped, priced: []string{base}, channelTarget: base, wantVariant: true},
		{name: "channel mapped rejects variant target", billingSource: service.BillingModelSourceChannelMapped, priced: []string{base}, channelTarget: "unpriced-model"},
		{name: "mixed allowlist cannot restore rejected variant", billingSource: service.BillingModelSourceRequested, priced: []string{base}, mixedAllowlist: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			group := &f.groups.groups[0]
			group.Platform = service.PlatformAnthropic
			group.Hydrated = true
			base, variant, upstream := base, variant, upstream
			if test.unmapped {
				base = claude.DefaultModels[0].ID
				variant, upstream = base+"[1m]", base
			}
			account := &f.inventory.byGroup[group.ID][0]
			account.Platform = group.Platform
			account.Credentials["model_mapping"] = map[string]any{base: upstream}
			if test.unmapped {
				account.Credentials["model_mapping"] = nil
			}
			if test.variantUpstream != "" {
				account.Credentials["model_mapping"].(map[string]any)[variant] = test.variantUpstream
			}
			account.SetUpstreamModelMetadataSnapshot(service.UpstreamModelMetadataSnapshot{Models: map[string]service.UpstreamModelMetadata{
				upstream: {ContextWindow: 1_000_000},
			}})
			channel := service.Channel{
				ID: 1, Status: service.StatusActive, RestrictModels: !test.unrestricted,
				BillingModelSource: test.billingSource, GroupIDs: []int64{group.ID},
				ModelPricing: []service.ChannelModelPricing{{Platform: group.Platform, Models: test.priced}},
			}
			if test.channelTarget != "" {
				channel.ModelMapping = map[string]map[string]string{group.Platform: {variant: test.channelTarget}}
			}
			channels := service.NewChannelService(&gatewayModelsChannelRepoStub{
				channels: []service.Channel{channel}, groupPlatforms: map[int64]string{group.ID: group.Platform},
			}, nil, nil, nil, nil)
			if test.variantUpstream != "" && !test.wantVariant {
				// A different platform cannot authorize an Anthropic variant through
				// its own upstream mapping.
				f.inventory.byGroup[group.ID] = append(f.inventory.byGroup[group.ID], service.Account{
					ID: 3, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
					Credentials: map[string]any{"model_mapping": map[string]any{variant: upstream}},
				})
			}
			var settings *service.SettingService
			if test.mixedAllowlist {
				group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{variant}}
				f.inventory.byGroup[group.ID] = append(f.inventory.byGroup[group.ID], service.Account{
					ID: 2, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true},
					Credentials: map[string]any{"model_mapping": map[string]any{"claude-channel-test": "claude-opus-4-6"}},
				})
				settings = googleDiscoverySettingsForTest(t, "claude-channel-test")
				f.handler.settingService = settings
			}
			f.handler.gatewayService = newGatewayHandlerModelsTestServiceWithDeps(f.inventory, settings, channels)
			ctx := context.WithValue(context.Background(), ctxkey.Group, group)
			if test.name == "requested base only" {
				require.False(t, channels.IsModelRestricted(ctx, group.ID, base))
				require.True(t, channels.IsModelRestricted(ctx, group.ID, variant))
				selected, err := f.handler.gatewayService.SelectAccountForModel(ctx, &group.ID, "", variant)
				var restriction *service.ChannelModelRestrictionError
				require.ErrorAs(t, err, &restriction)
				require.Nil(t, selected)
				require.Equal(t, variant, restriction.RequestedModel)
				require.Equal(t, variant, restriction.BillingModel)
			}
			wantInventory := []string{base}
			if test.variantUpstream != "" && test.wantVariant {
				wantInventory = append(wantInventory, variant)
			}
			inventory, err := f.handler.gatewayService.GetAvailableModelsWithError(ctx, &group.ID, group.Platform)
			require.NoError(t, err)
			require.ElementsMatch(t, wantInventory, inventory, "raw scheduling inventory")
			discoveryInventory, err := f.handler.gatewayService.GetDiscoveryModelsWithError(ctx, &group.ID, group.Platform)
			require.NoError(t, err)
			require.ElementsMatch(t, wantInventory, discoveryInventory, "discovery account inventory")
			want := []string{base}
			if test.wantVariant {
				want = append(want, variant)
			}
			if test.mixedAllowlist {
				want = []string{}
			}
			for _, mode := range []groupModelsCatalogMode{groupModelsRaw, groupModelsDiscovery} {
				models, err := f.handler.localModelIDsForGroup(ctx, group, group.Platform, mode)
				require.NoError(t, err)
				require.Equal(t, want, models, "catalogue discovery=%v", mode)
			}
			assertGroupModelsCatalogForTest(t, f, want)
			wantStatus := http.StatusNotFound
			if test.wantVariant {
				wantStatus = http.StatusOK
			}
			detail := requestModelForTest(f.handler, group, variant, "")
			require.Equal(t, wantStatus, detail.Code, detail.Body.String())
		})
	}
}

func TestGatewayModels_AnthropicLongContextRestrictedEmptyCatalog(t *testing.T) {
	for _, allowlist := range []bool{false, true} {
		t.Run("allowlist="+fmt.Sprint(allowlist), func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			group := &f.groups.groups[0]
			group.Platform = service.PlatformAnthropic
			group.ModelAllowlist = service.GroupModelAllowlist{Enabled: allowlist, Models: []string{"public-a[1m]", claude.DefaultModels[0].ID + "[1m]"}}
			account := &f.inventory.byGroup[group.ID][0]
			account.Platform = service.PlatformAnthropic
			account.SetUpstreamModelMetadataSnapshot(service.UpstreamModelMetadataSnapshot{Models: map[string]service.UpstreamModelMetadata{
				"private-upstream-a": {ContextWindow: 1_000_000}, claude.DefaultModels[0].ID: {ContextWindow: 1_000_000},
			}})
			channels := service.NewChannelService(&gatewayModelsChannelRepoStub{
				channels: []service.Channel{{
					ID: 1, Status: service.StatusActive, RestrictModels: true,
					BillingModelSource: service.BillingModelSourceRequested, GroupIDs: []int64{group.ID},
					ModelPricing: []service.ChannelModelPricing{{Platform: group.Platform, Models: []string{"not-in-inventory"}}},
				}},
				groupPlatforms: map[int64]string{group.ID: group.Platform},
			}, nil, nil, nil, nil)
			f.handler.gatewayService = newGatewayHandlerModelsTestServiceWithDeps(f.inventory, nil, channels)
			assertGroupModelsCatalogForTest(t, f, []string{})
			raw, err := f.handler.localModelIDsForGroup(context.Background(), group, group.Platform, groupModelsRaw)
			require.NoError(t, err)
			require.Empty(t, raw)
			for _, model := range group.ModelAllowlist.Models {
				detail := requestModelForTest(f.handler, group, model, "")
				require.Equal(t, http.StatusNotFound, detail.Code, detail.Body.String())
			}
		})
	}
}

func TestGatewayModels_AnthropicLongContextRouteGroupsAndKeyAllowlist(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const firstID, secondID, outsideID int64 = 8881, 8882, 8883
	first := &service.Group{ID: firstID, Platform: service.PlatformAnthropic,
		ModelAllowlist:      service.GroupModelAllowlist{Enabled: true, Models: []string{"public[1m]"}},
		ModelRoutingEnabled: true, ModelRouting: map[string][]int64{"pub*": {1}},
	}
	second := &service.Group{ID: secondID, Platform: service.PlatformAnthropic,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"public[1m]", "other"}},
	}
	outside := &service.Group{ID: outsideID, Platform: service.PlatformAnthropic}
	accounts := map[int64][]service.Account{
		firstID:   {{ID: 1, Platform: service.PlatformAnthropic, Credentials: map[string]any{"model_mapping": map[string]any{"public": "upstream"}}}},
		secondID:  {{ID: 2, Platform: service.PlatformAnthropic, Credentials: map[string]any{"model_mapping": map[string]any{"public": "upstream", "other": "upstream"}}}},
		outsideID: {{ID: 3, Platform: service.PlatformAnthropic, Credentials: map[string]any{"model_mapping": map[string]any{"outside": "upstream"}}}},
	}
	for id, groupAccounts := range accounts {
		window := int64(1_000_000)
		if id == secondID {
			window = 200_000
		}
		groupAccounts[0].SetUpstreamModelMetadataSnapshot(service.UpstreamModelMetadataSnapshot{Models: map[string]service.UpstreamModelMetadata{
			"upstream": {ContextWindow: window},
		}})
	}
	repo := &gatewayModelsAccountRepoStub{byGroup: accounts}
	for _, tc := range []struct {
		name          string
		allowed       []string
		restrictFirst bool
		longSecond    bool
		want          []string
	}{
		{name: "authorized groups", want: []string{"public[1m]", "other"}},
		{name: "key selects variant", allowed: []string{"public[1m]"}, want: []string{"public[1m]"}},
		{name: "base-only key", allowed: []string{"public"}, want: []string{}},
		{name: "channel restricts first group", restrictFirst: true, want: []string{"other"}},
		{name: "another authorized group allows variant", restrictFirst: true, longSecond: true, want: []string{"public[1m]", "other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testRepo := repo
			if tc.longSecond {
				account := accounts[secondID][0]
				account.Extra = nil
				account.SetUpstreamModelMetadataSnapshot(service.UpstreamModelMetadataSnapshot{Models: map[string]service.UpstreamModelMetadata{
					"upstream": {ContextWindow: 1_000_000},
				}})
				testRepo = &gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
					firstID: accounts[firstID], secondID: {account}, outsideID: accounts[outsideID],
				}}
			}
			h := newGatewayModelsHandlerForTest(testRepo)
			if tc.restrictFirst {
				channels := service.NewChannelService(&gatewayModelsChannelRepoStub{
					channels: []service.Channel{{
						ID: 1, Status: service.StatusActive, RestrictModels: true,
						BillingModelSource: service.BillingModelSourceRequested, GroupIDs: []int64{firstID},
						ModelPricing: []service.ChannelModelPricing{{Platform: first.Platform, Models: []string{"public"}}},
					}},
					groupPlatforms: map[int64]string{firstID: first.Platform},
				}, nil, nil, nil, nil)
				h.gatewayService = newGatewayHandlerModelsTestServiceWithDeps(testRepo, nil, channels)
			}
			key := &service.APIKey{GroupID: &first.ID, Group: first, GroupRoute: &service.APIKeyGroupRoute{
				GroupIDs: []int64{firstID, secondID, outsideID}, Groups: []*service.Group{first, second, outside},
			}}
			if tc.allowed != nil {
				key.ModelAllowlist = &service.APIKeyModelAllowlist{Enabled: true, Models: tc.allowed}
			}
			request := func(model, etag string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
				c.Request.Header.Set("If-None-Match", etag)
				if model != "" {
					c.Params = gin.Params{{Key: "model", Value: model}}
				}
				c.Set(string(middleware2.ContextKeyAPIKey), key)
				c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: first}, {Group: second}})
				h.Models(c)
				return rec
			}
			rec := request("", "")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, tc.want, ordinaryPinnedModelIDs(t, rec))
			require.Equal(t, service.CodexModelsManifestETag(rec.Body.Bytes()), rec.Header().Get("ETag"))
			require.Equal(t, http.StatusNotModified, request("", rec.Header().Get("ETag")).Code)
			for _, model := range tc.want {
				require.Equal(t, http.StatusOK, request(model, rec.Header().Get("ETag")).Code)
			}
			for _, model := range []string{"public", "other[1m]", "outside[1m]"} {
				require.Equal(t, http.StatusNotFound, request(model, "").Code, model)
			}
			if len(tc.want) == 0 || (tc.restrictFirst && !tc.longSecond) {
				require.Equal(t, http.StatusNotFound, request("public[1m]", "").Code)
			}
		})
	}
}

type gatewayModelsRouteRepoStub struct {
	service.CompositeModelRouteRepository
	routes []service.CompositeModelRoute
	err    error
}

func (s *gatewayModelsRouteRepoStub) ListByGroup(_ context.Context, _ int64, _ bool) ([]service.CompositeModelRoute, error) {
	return s.routes, s.err
}

type gatewayModelsResponseForTest struct {
	Object string                    `json:"object"`
	Data   []gatewayModelItemForTest `json:"data"`
}

type codexModelsResponseForTest struct {
	Models []struct {
		Slug                     string                       `json:"slug"`
		SupportedReasoningLevels []codexReasoningLevelForTest `json:"supported_reasoning_levels"`
		InputModalities          []string                     `json:"input_modalities"`
		ModelMessages            map[string]json.RawMessage   `json:"model_messages"`
		TruncationPolicy         map[string]json.RawMessage   `json:"truncation_policy"`
		AvailabilityNUX          json.RawMessage              `json:"availability_nux"`
		Upgrade                  json.RawMessage              `json:"upgrade"`
	} `json:"models"`
}

type codexReasoningLevelForTest struct {
	Effort string `json:"effort"`
}

type gatewayModelItemForTest struct {
	ID                      string                                `json:"id"`
	Object                  string                                `json:"object"`
	Created                 int64                                 `json:"created"`
	OwnedBy                 string                                `json:"owned_by"`
	CreatedAt               string                                `json:"created_at"`
	SupportsReasoningEffort bool                                  `json:"supportsReasoningEffort"`
	ReasoningEffort         string                                `json:"reasoningEffort"`
	ReasoningEfforts        []gatewayReasoningEffortOptionForTest `json:"reasoningEfforts"`
}

type gatewayReasoningEffortOptionForTest struct {
	Value   string `json:"value"`
	Label   string `json:"label"`
	Default bool   `json:"default"`
}

func (s *gatewayModelsAccountRepoStub) ListSchedulableByGroupID(ctx context.Context, groupID int64) ([]service.Account, error) {
	accounts, ok := s.byGroup[groupID]
	if !ok {
		return nil, nil
	}
	out := make([]service.Account, len(accounts))
	copy(out, accounts)
	return out, nil
}

func (s *gatewayModelsAccountRepoStub) ListByGroup(ctx context.Context, groupID int64) ([]service.Account, error) {
	return s.ListSchedulableByGroupID(ctx, groupID)
}

func (s *gatewayModelsAccountRepoStub) ListModelAvailabilityCandidates(ctx context.Context, groupID *int64, _ []string, _ bool) ([]service.Account, error) {
	if groupID == nil {
		return nil, nil
	}
	return s.ListSchedulableByGroupID(ctx, *groupID)
}

func newGatewayModelsHandlerForTest(repo service.AccountRepository, dependencies ...any) *GatewayHandler {
	var resolver *service.CompositeRouteResolver
	var settings *service.SettingService
	for _, dependency := range dependencies {
		switch value := dependency.(type) {
		case service.CompositeModelRouteRepository:
			resolver = service.NewCompositeRouteResolver(value)
		case *service.SettingService:
			settings = value
		}
	}
	return &GatewayHandler{
		settingService: settings,
		gatewayService: service.NewGatewayService(
			repo,
			nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
			nil, nil, nil, nil, nil, nil, nil, settings, nil, nil, nil, resolver, nil, nil,
		),
	}
}

func newGatewayModelsHandlerWithDirectoryForTest(t *testing.T, aliases []string, repo service.AccountRepository) *GatewayHandler {
	ids := mergeModelIDs(defaultModelIDsForPlatform(service.PlatformAntigravity), aliases)
	return newGatewayModelsHandlerForTest(repo, googleDiscoverySettingsForTest(t, ids...))
}

func googleDiscoverySettingsForTest(t *testing.T, ids ...string) *service.SettingService {
	t.Helper()
	encoded, err := json.Marshal(ids)
	require.NoError(t, err)
	repo := newGatewayModelsSettingRepoStub()
	repo.values[service.SettingKeyAntigravityModelIDs] = string(encoded)
	return service.NewSettingService(repo, nil)
}

type failingDiscoverySettingsRepo struct{ service.SettingRepository }

func (failingDiscoverySettingsRepo) GetMultiple(context.Context, []string) (map[string]string, error) {
	return nil, errors.New("directory unavailable")
}

func TestGatewayModels_DiscoverySettingsErrorsAreSourceScoped(t *testing.T) {
	const groupID int64 = 7813
	settings := service.NewSettingService(failingDiscoverySettingsRepo{}, nil)
	for _, source := range []struct {
		platform  string
		inherited bool
	}{{service.PlatformOpenAI, false}, {service.PlatformAntigravity, false}, {service.PlatformAntigravity, true}} {
		for _, entry := range []string{"models", "codex"} {
			name := source.platform + "/" + entry
			if source.inherited {
				name += "/inherit"
			}
			t.Run(name, func(t *testing.T) {
				var credentials map[string]any
				if !source.inherited {
					credentials = map[string]any{"model_mapping": map[string]any{"native-model": "gemini-3-flash"}}
				}
				h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{groupID: {{ID: 1, Platform: source.platform, Credentials: credentials}}}}, settings)
				c, rec := gatewayModelsContextForDiscoveryTest(&service.Group{ID: groupID, Platform: service.PlatformComposite})
				if entry == "codex" {
					h.CodexModels(c)
				} else {
					h.Models(c)
				}
				if source.inherited {
					require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
				} else {
					require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
					require.Contains(t, rec.Body.String(), "native-model")
				}
			})
		}
	}
}

func TestGatewayModels_DiscoveryPermissionsKeepAntigravityIDsExact(t *testing.T) {
	const groupID int64 = 7814
	const base = "claude-opus-4-6"
	for _, platform := range []string{service.PlatformAntigravity, service.PlatformAnthropic, service.PlatformComposite} {
		for _, tc := range []struct {
			visible, allowed string
			want             []string
		}{
			{base, base + "-thinking", []string{}},
			{base, strings.ToUpper(base), []string{base}},
			{base + "-thinking", base, []string{base + "-thinking"}},
		} {
			t.Run(platform+"/"+tc.visible+"/"+tc.allowed, func(t *testing.T) {
				h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{groupID: {{ID: 1, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}}}}}, googleDiscoverySettingsForTest(t, tc.visible))
				group := &service.Group{ID: groupID, Platform: platform, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{tc.allowed}}}
				for _, entry := range []string{"models", "codex", "direct"} {
					c, rec := gatewayModelsContextForDiscoveryTest(group)
					if entry == "codex" {
						h.CodexModels(c)
						var got codexModelsResponseForTest
						require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
						require.Equal(t, tc.want, codexModelSlugsForTest(got.Models), entry)
					} else {
						if entry == "direct" {
							h.AntigravityModels(c)
						} else {
							h.Models(c)
						}
						var got gatewayModelsResponseForTest
						require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
						require.Equal(t, tc.want, modelIDsForTest(got.Data), entry)
					}
					require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				}
				rec := requestModelForTest(h, group, tc.allowed, "")
				wantDetailStatus := http.StatusOK
				if platform != service.PlatformAnthropic && tc.visible == base+"-thinking" && tc.allowed == base {
					wantDetailStatus = http.StatusNotFound
				}
				require.Equal(t, wantDetailStatus, rec.Code, "effective detail: "+rec.Body.String())
			})
		}
	}
}

func TestGatewayModels_DiscoveryPermissionsPreserveNativeAndExplicitRoutes(t *testing.T) {
	const groupID int64 = 7815
	const visible = "claude-opus-4-6"
	for _, allowed := range []string{visible + "-thinking", strings.ToUpper(visible)} {
		for _, source := range []string{"native", "route"} {
			t.Run(source+"/"+allowed, func(t *testing.T) {
				accounts := []service.Account{{ID: 1, Platform: service.PlatformAntigravity}}
				routes := &gatewayModelsRouteRepoStub{}
				if source == "native" {
					accounts = append(accounts, service.Account{ID: 2, Platform: service.PlatformOpenAI, Credentials: map[string]any{"model_mapping": map[string]any{visible: "upstream-native"}}})
				} else {
					routes.routes = []service.CompositeModelRoute{{PublicModel: allowed, MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformAntigravity, UpstreamModel: visible, Enabled: true}}
				}
				h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{groupID: accounts}}, googleDiscoverySettingsForTest(t, visible), routes)
				group := &service.Group{ID: groupID, Platform: service.PlatformComposite, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{allowed}}}
				c, rec := gatewayModelsContextForDiscoveryTest(group)
				h.Models(c)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var got gatewayModelsResponseForTest
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
				require.Equal(t, []string{allowed}, modelIDsForTest(got.Data))
				c, rec = gatewayModelsContextForDiscoveryTest(group)
				h.CodexModels(c)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var codex codexModelsResponseForTest
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &codex))
				require.Equal(t, []string{allowed}, codexModelSlugsForTest(codex.Models))
			})
		}
	}
}

func TestGatewayModels_DirectAntigravityMergesAuthorizedGroupsAndFinalETag(t *testing.T) {
	first := &service.Group{ID: 7816, Platform: service.PlatformAntigravity, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"model-a"}}}
	second := &service.Group{ID: 7817, Platform: service.PlatformAntigravity, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"model-b"}}}
	foreign := &service.Group{ID: 7818, Platform: service.PlatformAntigravity}
	repo := &gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		first.ID:   {{ID: 1, Platform: service.PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"model-a": "gemini-3-flash", "hidden": "gemini-3-flash"}}}},
		second.ID:  {{ID: 2, Platform: service.PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"model-b": "gemini-3-flash", "hidden": "gemini-3-flash"}}}},
		foreign.ID: {{ID: 3, Platform: service.PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"foreign": "gemini-3-flash"}}}},
	}}
	h := newGatewayModelsHandlerForTest(repo, googleDiscoverySettingsForTest(t, "model-a", "model-b", "hidden", "foreign"))
	key := &service.APIKey{Group: first, GroupID: &first.ID, GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{first, second, foreign}}}
	list := func(preview bool, etag string) *httptest.ResponseRecorder {
		c, rec := gatewayModelsContextForDiscoveryTest(first)
		c.Set(string(middleware2.ContextKeyAPIKey), key)
		if preview {
			c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: first}, {Group: second}})
		}
		c.Request.Header.Set("If-None-Match", etag)
		h.AntigravityModels(c)
		return rec
	}
	all := list(true, "")
	require.Equal(t, http.StatusOK, all.Code)
	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(all.Body.Bytes(), &got))
	require.Equal(t, []string{"model-a", "model-b"}, modelIDsForTest(got.Data))
	require.Equal(t, service.CodexModelsManifestETag(all.Body.Bytes()), all.Header().Get("ETag"))
	require.Equal(t, http.StatusNotModified, list(true, all.Header().Get("ETag")).Code)
	key.ModelAllowlist = &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"model-b"}}
	restricted := list(true, all.Header().Get("ETag"))
	require.Equal(t, http.StatusOK, restricted.Code)
	require.NoError(t, json.Unmarshal(restricted.Body.Bytes(), &got))
	require.Equal(t, []string{"model-b"}, modelIDsForTest(got.Data))
	require.Equal(t, service.CodexModelsManifestETag(restricted.Body.Bytes()), restricted.Header().Get("ETag"))
	require.NotEqual(t, all.Header().Get("ETag"), restricted.Header().Get("ETag"))
	require.JSONEq(t, `{"object":"list","data":[]}`, list(false, "").Body.String())
	require.Same(t, first, key.Group)
	require.Equal(t, first.ID, *key.GroupID)
}

func TestGatewayModels_DiscoveryDirectoryPreservesExplicitModelsAndDetails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 7810
	settings := googleDiscoverySettingsForTest(t, "public-visible", "unsupported")
	accounts := &gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{groupID: {{ID: 1, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{"model_mapping": map[string]any{"public-*": "gemini-3-flash", "hidden": "gemini-3-flash"}}}}}}
	for _, platform := range []string{service.PlatformAntigravity, service.PlatformGemini, service.PlatformAnthropic, service.PlatformComposite} {
		t.Run(platform, func(t *testing.T) {
			h := newGatewayModelsHandlerForTest(accounts, settings)
			group := &service.Group{ID: groupID, Platform: platform, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"public-visible", "hidden", "claude-sonnet-4-6"}}}
			for _, entry := range []string{"models", "codex", "direct"} {
				t.Run(entry, func(t *testing.T) {
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)
					c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
					c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group, GroupID: &group.ID})
					if entry == "codex" {
						h.CodexModels(c)
						var got codexModelsResponseForTest
						require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
						require.Equal(t, []string{"public-visible", "hidden"}, codexModelSlugsForTest(got.Models))
					} else {
						if entry == "direct" {
							h.AntigravityModels(c)
						} else {
							h.Models(c)
						}
						var got gatewayModelsResponseForTest
						require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
						require.Equal(t, []string{"public-visible", "hidden"}, modelIDsForTest(got.Data))
					}
					require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
					require.Equal(t, service.CodexModelsManifestETag(rec.Body.Bytes()), rec.Header().Get("ETag"))
				})
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/models/hidden", nil)
			c.Params = gin.Params{{Key: "model", Value: "hidden"}}
			c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group, GroupID: &group.ID})
			h.Models(c)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var detail gatewayModelItemForTest
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &detail))
			require.Equal(t, "hidden", detail.ID)
		})
	}
}

func TestGatewayModels_DiscoveryEmptyAndFinalETag(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 7811
	settings := googleDiscoverySettingsForTest(t, "public-a", "public-b")
	h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{groupID: {{ID: 1, Platform: service.PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"public-*": "gemini-3-flash"}}}}}}, settings)
	key := &service.APIKey{Group: &service.Group{ID: groupID, Platform: service.PlatformAntigravity}, ModelAllowlist: &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"public-b"}}}
	list := func(etag string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		c.Request.Header.Set("If-None-Match", etag)
		c.Set(string(middleware2.ContextKeyAPIKey), key)
		h.Models(c)
		return rec
	}
	first := list("")
	require.Equal(t, http.StatusOK, first.Code)
	require.NotContains(t, first.Body.String(), "public-a")
	require.Equal(t, service.CodexModelsManifestETag(first.Body.Bytes()), first.Header().Get("ETag"))
	require.Equal(t, http.StatusNotModified, list(first.Header().Get("ETag")).Code)
	ids := []string{"unsupported"}
	_, err := settings.UpdateGoogleSettings(context.Background(), &service.GoogleSettingsPatch{AntigravityModelIDs: &ids})
	require.NoError(t, err)
	second := list(first.Header().Get("ETag"))
	require.Equal(t, http.StatusOK, second.Code)
	require.NotEqual(t, first.Header().Get("ETag"), second.Header().Get("ETag"))
	require.JSONEq(t, `{"object":"list","data":[]}`, second.Body.String())
	key.ModelAllowlist = nil
	for _, entry := range []string{"models", "codex", "direct"} {
		t.Run(entry, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			c.Set(string(middleware2.ContextKeyAPIKey), key)
			if entry == "codex" {
				h.CodexModels(c)
				var got codexModelsResponseForTest
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
				require.NotNil(t, got.Models)
				require.Empty(t, got.Models)
			} else {
				if entry == "direct" {
					h.AntigravityModels(c)
				} else {
					h.Models(c)
				}
				require.JSONEq(t, `{"object":"list","data":[]}`, rec.Body.String())
			}
			require.Equal(t, http.StatusOK, rec.Code)
		})
	}
}

func TestGatewayModels_DiscoveryMergesIndependentSourcesAndCompositeAliases(t *testing.T) {
	const groupID int64 = 7812
	settings := googleDiscoverySettingsForTest(t, "public-visible", "unsupported")
	repo := &gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{groupID: {
		{ID: 1, Platform: service.PlatformAntigravity, Credentials: map[string]any{"model_mapping": map[string]any{"public-*": "gemini-3-flash", "same": "gemini-3-flash", "same-openai": "gemini-3-flash", "hidden": "gemini-3-flash"}}},
		{ID: 2, Platform: service.PlatformGemini, Credentials: map[string]any{"model_mapping": map[string]any{"same": "gemini-3-flash"}}},
		{ID: 3, Platform: service.PlatformOpenAI, Credentials: map[string]any{"model_mapping": map[string]any{"same-openai": "upstream"}}},
	}}}
	routes := &gatewayModelsRouteRepoStub{routes: []service.CompositeModelRoute{{PublicModel: "route-visible", MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformAntigravity, UpstreamModel: "hidden", Enabled: true}}}
	h := newGatewayModelsHandlerForTest(repo, routes, settings)
	c, rec := gatewayModelsContextForDiscoveryTest(&service.Group{ID: groupID, Platform: service.PlatformComposite})
	h.Models(c)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.ElementsMatch(t, []string{"public-visible", "hidden", "same", "same-openai", "route-visible"}, modelIDsForTest(got.Data))
}

func gatewayModelsContextForDiscoveryTest(group *service.Group) (*gin.Context, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group, GroupID: &group.ID})
	return c, rec
}

func TestGatewayCompositeRouteModelsAppearInBothCatalogs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 7784
	accounts := &gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		groupID: {{ID: 1, Platform: service.PlatformOpenAI, Credentials: map[string]any{
			"model_mapping": map[string]any{"mapped-model": "upstream"},
		}}},
	}}
	routes := &gatewayModelsRouteRepoStub{routes: []service.CompositeModelRoute{
		{PublicModel: "route-only", MatchType: service.CompositeRouteMatchExact, Enabled: true},
		{PublicModel: "route-only", MatchType: service.CompositeRouteMatchExact, Enabled: true},
		{PublicModel: "mapped-model", MatchType: service.CompositeRouteMatchExact, Enabled: true},
		{PublicModel: "image-only", MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointImages, Enabled: true},
		{PublicModel: "prefix-", MatchType: service.CompositeRouteMatchPrefix, Enabled: true},
		{PublicModel: "disabled", MatchType: service.CompositeRouteMatchExact, Enabled: false},
	}}
	for _, tc := range []struct {
		name             string
		repo             service.CompositeModelRouteRepository
		allowlist        []string
		want             []string
		wantModelsStatus int
	}{
		{"routes", routes, nil, []string{"mapped-model", "route-only", "image-only"}, http.StatusOK},
		{"allowlist", routes, []string{"route-only", "disabled", "unknown"}, []string{"route-only"}, http.StatusOK},
		{"lookup failure", &gatewayModelsRouteRepoStub{err: errors.New("unavailable")}, nil, []string{"mapped-model"}, http.StatusInternalServerError},
		{"allowlisted lookup failure", &gatewayModelsRouteRepoStub{err: errors.New("unavailable")}, []string{"mapped-model", "unknown"}, []string{"mapped-model"}, http.StatusInternalServerError},
		{"no route repo", nil, nil, []string{"mapped-model"}, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newGatewayModelsHandlerForTest(accounts, tc.repo)
			group := &service.Group{ID: groupID, Platform: service.PlatformComposite}
			if tc.allowlist != nil {
				group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: tc.allowlist}
			}
			for _, endpoint := range []string{"models", "codex"} {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
				c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group})
				if endpoint == "models" {
					h.Models(c)
					require.Equal(t, tc.wantModelsStatus, rec.Code, rec.Body.String())
					if tc.wantModelsStatus != http.StatusOK {
						require.Contains(t, rec.Body.String(), `"type":"api_error"`)
						continue
					}
					var got gatewayModelsResponseForTest
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
					require.Equal(t, tc.want, modelIDsForTest(got.Data))
				} else {
					h.CodexModels(c)
					var got codexModelsResponseForTest
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
					want := tc.want
					if tc.name == "routes" {
						want = []string{"mapped-model", "route-only"}
					}
					require.ElementsMatch(t, want, codexModelSlugsForTest(got.Models))
				}
				require.Equal(t, http.StatusOK, rec.Code)
			}
		})
	}
}

func TestDefaultModelIDsForCompositeIncludesAntigravityAndKiroDefaults(t *testing.T) {
	antigravityIDs := defaultModelIDsForPlatform(service.PlatformAntigravity)
	require.NotEmpty(t, antigravityIDs)
	kiroIDs := defaultModelIDsForPlatform(service.PlatformKiro)
	require.NotEmpty(t, kiroIDs)

	compositeIDs := defaultModelIDsForPlatform(service.PlatformComposite)
	require.Contains(t, compositeIDs, antigravityIDs[0])
	require.Contains(t, compositeIDs, kiroIDs[0])
}

func TestGatewayModels_CompositeAggregatesKiroAccountModels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(21)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformKiro,
						Credentials: map[string]any{
							"model_mapping": map[string]any{"kiro-public": "claude-sonnet-4.6"},
						},
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformComposite},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Contains(t, modelIDsForTest(got.Data), "kiro-public")
}

func TestGatewayModels_AnthropicGroupUsesAnthropicCatalog(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(22)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformKiro,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"kiro-opus-public":   "claude-opus-4.6",
								"kiro-sonnet-public": "claude-sonnet-4.6",
							},
						},
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformAnthropic},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	ids := modelIDsForTest(got.Data)
	require.ElementsMatch(t, claude.DefaultModelIDs(), ids)
	require.NotContains(t, ids, "kiro-opus-public")
	require.NotContains(t, ids, "kiro-sonnet-public")
}

// Scenario: Anthropic defaults contain only Claude while Antigravity keeps its own Gemini models.
func TestDefaultModelIDsForAnthropicExcludeAntigravityGemini(t *testing.T) {
	anthropicIDs := defaultModelIDsForPlatform(service.PlatformAnthropic)
	require.Contains(t, anthropicIDs, "claude-opus-4-6")
	require.NotContains(t, anthropicIDs, "gemini-2.5-flash")

	antigravityIDs := defaultModelIDsForPlatform(service.PlatformAntigravity)
	require.Contains(t, antigravityIDs, "gemini-2.5-flash")
}

// Scenario: non-OpenAI groups return a Codex manifest instead of a standard model list.
func TestGatewayCodexModels_NonOpenAIGroupsUseMappedModels(t *testing.T) {
	tests := []struct {
		name       string
		platform   string
		model      string
		efforts    []string
		modalities []string
	}{
		{
			name:       "Grok",
			platform:   service.PlatformGrok,
			model:      "grok-4.6",
			efforts:    []string{"low", "medium", "high", "xhigh"},
			modalities: []string{"text", "image"},
		},
		{
			name:       "DeepSeek",
			platform:   service.PlatformDeepseek,
			model:      "deepseek-v4-pro",
			efforts:    []string{"low", "high", "max"},
			modalities: []string{"text"},
		},
		{
			name:       "provider-qualified Claude",
			platform:   service.PlatformAnthropic,
			model:      "anthropic/claude-sonnet-4-6",
			efforts:    []string{"low", "medium", "high", "max"},
			modalities: []string{"text"},
		},
	}

	for index, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			groupID := int64(100 + index)
			h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
				byGroup: map[int64][]service.Account{
					groupID: {
						{
							ID:       1,
							Platform: tt.platform,
							Credentials: map[string]any{
								"model_mapping": map[string]any{tt.model: tt.model},
							},
						},
					},
				},
			})

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/models?client_version=0.147.0", nil)
			c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
				Group: &service.Group{ID: groupID, Platform: tt.platform},
			})

			h.CodexModels(c)

			require.Equal(t, http.StatusOK, rec.Code)
			var got codexModelsResponseForTest
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			require.Len(t, got.Models, 1)
			require.Equal(t, tt.model, got.Models[0].Slug)
			require.NotEmpty(t, got.Models[0].ModelMessages)
			require.NotEmpty(t, got.Models[0].TruncationPolicy)
			require.NotNil(t, got.Models[0].AvailabilityNUX)
			require.NotNil(t, got.Models[0].Upgrade)
			require.Equal(t, tt.efforts, codexReasoningEffortsForTest(got.Models[0].SupportedReasoningLevels))
			require.Equal(t, tt.modalities, got.Models[0].InputModalities)
		})
	}
}

// Composite manifests include defaults from unmapped accounts and explicit mappings.
func TestGatewayCodexModels_CompositeUsesCompleteEffectiveModelList(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 120
	group := &service.Group{ID: groupID, Platform: service.PlatformComposite}
	h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
		byGroup: map[int64][]service.Account{
			groupID: {
				{
					ID:          3,
					Platform:    service.PlatformOpenAI,
					Status:      service.StatusActive,
					Schedulable: true,
					Credentials: map[string]any{},
				},
				{
					ID:       1,
					Platform: service.PlatformOpenAI,
					Credentials: map[string]any{
						"model_mapping": map[string]any{"gpt-5.5": "gpt-5.5"},
					},
				},
				{
					ID:       2,
					Platform: service.PlatformGrok,
					Credentials: map[string]any{
						"model_mapping": map[string]any{"grok-4.6": "grok-4.6"},
					},
				},
			},
		},
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/models?client_version=0.147.0", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group})

	h.CodexModels(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var got codexModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	want := service.FilterCodexModelIDsForGroup(openai.DefaultModelIDs(), nil)
	require.ElementsMatch(t, append(want, "grok-4.6"), codexModelSlugsForTest(got.Models))
}

// The full inventory fixture deliberately uses an API key parent; OAuth inventory
// follows the locally added administrator settings contract tested separately below.
func TestGatewayModels_UnmappedOpenAIAPIKeyAccountsSupplementMappedModels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const sparkModel = "gpt-5.3-codex-spark"
	const alias = "team-coder"
	parentID := int64(1)
	accounts := []service.Account{
		{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey},
		{
			ID: 2, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
			ParentAccountID: &parentID, QuotaDimension: "spark",
			Credentials: map[string]any{"model_mapping": map[string]any{sparkModel: sparkModel}},
		},
		{
			ID: 3, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
			Credentials: map[string]any{"model_mapping": map[string]any{alias: "gpt-5.6-sol"}},
		},
	}
	tests := []struct {
		name     string
		accounts []service.Account
		config   service.GroupModelAllowlist
		want     []string
	}{
		{
			name:     "unmapped API key parent and Spark shadow retain defaults and aliases",
			accounts: accounts,
			want:     append(openai.DefaultModelIDs(), alias),
		},
		{
			name:     "unmapped API key account also contributes defaults",
			accounts: append([]service.Account{{ID: 4, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}}, accounts[1:]...),
			want:     append(openai.DefaultModelIDs(), alias),
		},
		{
			name:     "unmapped API key accounts alone retain default response shape",
			accounts: accounts[:1],
			want:     openai.DefaultModelIDs(),
		},
		{
			name:     "custom list can select defaults and aliases",
			accounts: accounts,
			config:   service.GroupModelAllowlist{Enabled: true, Models: []string{alias, "gpt-5.6-sol", sparkModel, "unknown-model"}},
			want:     []string{alias, "gpt-5.6-sol", sparkModel},
		},
		{
			name:     "unavailable custom selection remains empty",
			accounts: accounts,
			config:   service.GroupModelAllowlist{Enabled: true, Models: []string{"unknown-model"}},
			want:     []string{},
		},
		{
			name:     "mapped accounts alone do not gain defaults",
			accounts: accounts[1:],
			want:     []string{sparkModel, alias},
		},
		{
			// A passthrough account with a stale mapping behaves like an unmapped
			// one: it adds the defaults but never its own mapping keys, and it no
			// longer hides the aliases declared on ordinary accounts.
			name: "passthrough account contributes defaults without hiding mapped aliases",
			accounts: append([]service.Account{{
				ID: 5, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
				Credentials: map[string]any{"model_mapping": map[string]any{"stale-model": "stale-model"}},
				Extra:       map[string]any{"openai_passthrough": true},
			}}, accounts[1:]...),
			want: append(openai.DefaultModelIDs(), alias),
		},
		{
			name:     "unmapped accounts from another platform do not add defaults",
			accounts: append([]service.Account{{ID: 4, Platform: service.PlatformAnthropic}}, accounts[1:]...),
			want:     []string{sparkModel, alias},
		},
	}
	for index, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groupID := int64(2800 + index)
			h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
				byGroup: map[int64][]service.Account{groupID: tt.accounts},
			})
			for range 2 {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
				c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
					Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, ModelAllowlist: tt.config},
				})
				h.Models(c)
				require.Equal(t, http.StatusOK, rec.Code)
				var got gatewayModelsResponseForTest
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
				require.Equal(t, "list", got.Object)
				require.ElementsMatch(t, tt.want, modelIDsForTest(got.Data))
				for _, model := range got.Data {
					require.Equal(t, "model", model.Object, model.ID)
					require.Positive(t, model.Created, model.ID)
					require.Equal(t, "openai", model.OwnedBy, model.ID)
					require.Empty(t, model.CreatedAt, model.ID)
				}
				if tt.config.Enabled {
					require.Equal(t, tt.want, modelIDsForTest(got.Data))
				}
			}
		})
	}
	require.Empty(t, accounts[0].GetModelMapping())
	require.True(t, accounts[0].IsModelSupported("gpt-future-model"))
	require.False(t, accounts[1].IsModelSupported("gpt-5.6-sol"))
}

func TestGatewayModels_OpenAIOAuthConfiguredInventory(t *testing.T) {
	gin.SetMode(gin.TestMode)
	freeModels := []string{"oauth-free-a", "oauth-free-b"}
	paidModels := []string{"oauth-paid-a", "oauth-paid-b"}
	configured := &service.OpenAIModelListSettings{FreeModelIDs: freeModels, PaidModelIDs: paidModels}
	defaults, err := (*service.SettingService)(nil).GetOpenAIModelListSettings(context.Background())
	require.NoError(t, err)
	freeAccount := service.Account{
		ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{"plan_type": "free"},
	}
	paidAccount := service.Account{
		ID: 2, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{"plan_type": "plus"},
	}
	aliasAccount := service.Account{
		ID: 3, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Credentials: map[string]any{"model_mapping": map[string]any{"oauth-alias": "gpt-5.6-sol"}},
	}
	apiKeyAccount := service.Account{ID: 4, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}
	tests := []struct {
		name     string
		accounts []service.Account
		settings *service.OpenAIModelListSettings
		config   service.GroupModelAllowlist
		want     []string
	}{
		{
			name:     "free OAuth uses administrator free list",
			accounts: []service.Account{freeAccount},
			settings: configured,
			want:     freeModels,
		},
		{
			name:     "plus OAuth uses administrator paid list",
			accounts: []service.Account{paidAccount},
			settings: configured,
			want:     paidModels,
		},
		{
			name:     "free and paid OAuth inventories coexist with mapped alias",
			accounts: []service.Account{freeAccount, paidAccount, aliasAccount},
			settings: configured,
			want:     []string{"oauth-free-a", "oauth-free-b", "oauth-paid-a", "oauth-paid-b", "oauth-alias"},
		},
		{
			name:     "allowlist selects free paid and alias models in configured order",
			accounts: []service.Account{freeAccount, paidAccount, aliasAccount},
			settings: configured,
			config: service.GroupModelAllowlist{
				Enabled: true,
				Models:  []string{"oauth-free-a", "oauth-paid-a", "oauth-alias", "missing-model"},
			},
			want: []string{"oauth-free-a", "oauth-paid-a", "oauth-alias"},
		},
		{
			name:     "OAuth and unmapped API key inventories coexist",
			accounts: []service.Account{freeAccount, paidAccount, apiKeyAccount},
			settings: configured,
			want:     append(openai.DefaultModelIDs(), "oauth-free-a", "oauth-free-b", "oauth-paid-a", "oauth-paid-b"),
		},
		{
			name:     "overlapping OAuth and API key inventories are deduplicated",
			accounts: []service.Account{freeAccount, apiKeyAccount},
			settings: &service.OpenAIModelListSettings{
				FreeModelIDs: []string{"oauth-free-a", openai.DefaultModelIDs()[0]},
				PaidModelIDs: paidModels,
			},
			want: append(openai.DefaultModelIDs(), "oauth-free-a"),
		},
		{
			name:     "unconfigured free OAuth falls back to free defaults",
			accounts: []service.Account{freeAccount},
			want:     defaults.FreeModelIDs,
		},
		{
			name:     "unconfigured plus OAuth falls back to paid defaults",
			accounts: []service.Account{paidAccount},
			want:     defaults.PaidModelIDs,
		},
	}
	for index, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Each case owns its settings repository, service/cache and group. The
			// second request exercises the same contract on the cached path.
			groupID := int64(2900 + index)
			settingsRepo := newGatewayModelsSettingRepoStub()
			settingSvc := service.NewSettingService(settingsRepo, nil)
			if tt.settings != nil {
				require.NoError(t, settingSvc.UpdateOpenAIModelListSettings(context.Background(), tt.settings))
			}
			h := &GatewayHandler{gatewayService: newGatewayHandlerModelsTestServiceWithSettings(
				&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{groupID: tt.accounts}},
				settingSvc,
			)}
			group := &service.Group{ID: groupID, Platform: service.PlatformOpenAI, ModelAllowlist: tt.config}
			for range 2 {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
				c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{GroupID: &groupID, Group: group})
				h.Models(c)
				require.Equal(t, http.StatusOK, rec.Code)
				var got gatewayModelsResponseForTest
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
				require.Equal(t, "list", got.Object)
				require.ElementsMatch(t, tt.want, modelIDsForTest(got.Data))
				if tt.config.Enabled {
					require.Equal(t, tt.want, modelIDsForTest(got.Data))
				}
				for _, model := range got.Data {
					require.Equal(t, "model", model.Object, model.ID)
					require.Positive(t, model.Created, model.ID)
					require.Equal(t, "openai", model.OwnedBy, model.ID)
					require.Empty(t, model.CreatedAt, model.ID)
				}
			}
		})
	}
}

func TestGatewayCodexModels_GeneratedManifestUsesFinalBodyETag(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 122
	h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
		byGroup: map[int64][]service.Account{
			groupID: {{
				ID:       1,
				Platform: service.PlatformDeepseek,
				Credentials: map[string]any{
					"model_mapping": map[string]any{"deepseek-v4-pro": "deepseek-v4-pro"},
				},
			}},
		},
	})
	group := &service.Group{ID: groupID, Platform: service.PlatformDeepseek}

	first := httptest.NewRecorder()
	firstContext, _ := gin.CreateTestContext(first)
	firstContext.Request = httptest.NewRequest(http.MethodGet, "/models?client_version=0.147.0", nil)
	firstContext.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group})
	h.CodexModels(firstContext)

	require.Equal(t, http.StatusOK, first.Code)
	etag := first.Header().Get("ETag")
	require.NotEmpty(t, etag)
	require.Equal(t, service.CodexModelsManifestETag(first.Body.Bytes()), etag)

	second := httptest.NewRecorder()
	secondContext, _ := gin.CreateTestContext(second)
	secondContext.Request = httptest.NewRequest(http.MethodGet, "/models?client_version=0.147.0", nil)
	// The generated ETag is weak; its strong form must still revalidate.
	require.True(t, strings.HasPrefix(etag, "W/"))
	secondContext.Request.Header.Set("If-None-Match", strings.TrimPrefix(etag, "W/"))
	secondContext.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group})
	h.CodexModels(secondContext)

	require.Equal(t, http.StatusNotModified, second.Code)
	require.Empty(t, second.Body.Bytes())
	require.Equal(t, etag, second.Header().Get("ETag"))
}

// Scenario: group model_allowlist limits the generated Codex manifest.
func TestGatewayCodexModels_CustomModelsListFiltersCompositeManifest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 121
	h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
		byGroup: map[int64][]service.Account{
			groupID: {
				{
					ID:       1,
					Platform: service.PlatformOpenAI,
					Credentials: map[string]any{
						"model_mapping": map[string]any{"gpt-5.5": "gpt-5.5"},
					},
				},
				{
					ID:       2,
					Platform: service.PlatformGrok,
					Credentials: map[string]any{
						"model_mapping": map[string]any{"grok-4.6": "grok-4.6"},
					},
				},
			},
		},
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/models?client_version=0.147.0", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{
			ID:       groupID,
			Platform: service.PlatformComposite,
			ModelAllowlist: service.GroupModelAllowlist{
				Enabled: true,
				Models:  []string{"grok-4.6"},
			},
		},
	})

	h.CodexModels(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var got codexModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, []string{"grok-4.6"}, codexModelSlugsForTest(got.Models))
}

func codexModelSlugsForTest(models []struct {
	Slug                     string                       `json:"slug"`
	SupportedReasoningLevels []codexReasoningLevelForTest `json:"supported_reasoning_levels"`
	InputModalities          []string                     `json:"input_modalities"`
	ModelMessages            map[string]json.RawMessage   `json:"model_messages"`
	TruncationPolicy         map[string]json.RawMessage   `json:"truncation_policy"`
	AvailabilityNUX          json.RawMessage              `json:"availability_nux"`
	Upgrade                  json.RawMessage              `json:"upgrade"`
}) []string {
	slugs := make([]string, 0, len(models))
	for _, model := range models {
		slugs = append(slugs, model.Slug)
	}
	return slugs
}

func codexReasoningEffortsForTest(levels []codexReasoningLevelForTest) []string {
	efforts := make([]string, 0, len(levels))
	for _, level := range levels {
		efforts = append(efforts, level.Effort)
	}
	return efforts
}

func TestGatewayModels_GeminiGroupFallsBackToGeminiModels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(20)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{ID: 1, Platform: service.PlatformGemini},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformGemini},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "list", got.Object)
	require.Contains(t, modelIDsForTest(got.Data), "gemini-3.5-flash")
	require.NotContains(t, modelIDsForTest(got.Data), "claude-sonnet-4-6")
}

func TestGatewayModels_Grok45AdvertisesReasoningEffortForGrokBuild(t *testing.T) {
	assertGrokGatewayReasoningEfforts(t, 4409, "grok-4.5", []gatewayReasoningEffortOptionForTest{
		{Value: "low", Label: "Low"},
		{Value: "medium", Label: "Medium"},
		{Value: "high", Label: "High", Default: true},
	})
}

func TestGatewayModels_Grok46AdvertisesXHighReasoningEffortForGrokBuild(t *testing.T) {
	xhighEfforts := []gatewayReasoningEffortOptionForTest{
		{Value: "low", Label: "Low"},
		{Value: "medium", Label: "Medium"},
		{Value: "high", Label: "High", Default: true},
		{Value: "xhigh", Label: "xHigh"},
	}
	tests := []struct {
		groupID int64
		model   string
	}{
		{groupID: 4410, model: "grok-4.6"},
		{groupID: 4411, model: "grok-4.6-latest"},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			assertGrokGatewayReasoningEfforts(t, tt.groupID, tt.model, xhighEfforts)
		})
	}
}

func assertGrokGatewayReasoningEfforts(t *testing.T, groupID int64, modelID string, want []gatewayReasoningEffortOptionForTest) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformGrok,
						Credentials: map[string]any{
							"model_mapping": map[string]any{modelID: modelID},
						},
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformGrok},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Len(t, got.Data, 1)
	model := got.Data[0]
	require.Equal(t, modelID, model.ID)
	require.True(t, model.SupportsReasoningEffort)
	require.Equal(t, "high", model.ReasoningEffort)
	require.Equal(t, want, model.ReasoningEfforts)
}

func TestGatewayModels_GeminiGroupFiltersMappedModelsByPlatform(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(21)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformAnthropic,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"claude-sonnet-4-6": "claude-sonnet-4-6",
							},
						},
					},
					{
						ID:       2,
						Platform: service.PlatformGemini,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"gemini-2.5-flash": "gemini-2.5-flash",
							},
						},
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformGemini},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, []string{"gemini-2.5-flash"}, modelIDsForTest(got.Data))
}

// Scenario: a Composite group with only Anthropic accounts must not inherit Antigravity Gemini defaults.
func TestGatewayCodexModels_CompositeAnthropicDoesNotAdvertiseAntigravityDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(64)
	h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
		byGroup: map[int64][]service.Account{
			groupID: {{ID: 1, Platform: service.PlatformAnthropic}},
		},
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/models?client_version=0.147.0", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformComposite},
	})

	h.CodexModels(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var got codexModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	slugs := codexModelSlugsForTest(got.Models)
	require.Contains(t, slugs, "claude-opus-4-6")
	require.NotContains(t, slugs, "gemini-2.5-flash")
}

// Scenario: Antigravity retains its own Claude and Gemini defaults inside Composite groups.
func TestGatewayModels_CompositeAntigravityAdvertisesAntigravityDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(65)
	h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
		byGroup: map[int64][]service.Account{
			groupID: {{ID: 1, Platform: service.PlatformAntigravity}},
		},
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformComposite},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	ids := modelIDsForTest(got.Data)
	require.Contains(t, ids, "claude-opus-4-6")
	require.Contains(t, ids, "gemini-2.5-flash")
}

func TestGatewayModels_CustomModelsListDisabledKeepsOriginalModels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(22)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformOpenAI,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"gpt-5.5": "gpt-5.5",
								"gpt-5.4": "gpt-5.4",
							},
						},
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{
			ID:       groupID,
			Platform: service.PlatformOpenAI,
			ModelAllowlist: service.GroupModelAllowlist{
				Enabled: false,
				Models:  []string{"gpt-5.5"},
			},
		},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, []string{"gpt-5.4", "gpt-5.5"}, modelIDsForTest(got.Data))
}

func TestGatewayModels_CustomModelsListFiltersAndOrdersMappedModels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(23)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformOpenAI,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"gpt-5.4":         "gpt-5.4",
								"gpt-5.5":         "gpt-5.5",
								"legacy-gpt-2024": "legacy-gpt-2024",
							},
						},
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{
			ID:       groupID,
			Platform: service.PlatformOpenAI,
			ModelAllowlist: service.GroupModelAllowlist{
				Enabled: true,
				Models:  []string{"gpt-5.5", "missing-model", "gpt-5.4"},
			},
		},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, []string{"gpt-5.5", "gpt-5.4"}, modelIDsForTest(got.Data))
}

func TestGatewayModels_CompositeCustomModelsListFiltersAcrossConcretePlatforms(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(33)
	h := newGatewayModelsHandlerWithDirectoryForTest(t, []string{"ag-custom-model"},
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformOpenAI,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"gpt-5.4": "gpt-5.4",
								"gpt-5.5": "gpt-5.5",
							},
						},
					},
					{
						ID:       2,
						Platform: service.PlatformGemini,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"gemini-2.5-flash": "gemini-2.5-flash",
							},
						},
					},
					{
						ID:       3,
						Platform: service.PlatformAntigravity,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"ag-custom-model": "ag-custom-model",
							},
						},
					},
					{
						ID:       4,
						Platform: service.PlatformKimi,
						Credentials: map[string]any{
							"model_mapping": map[string]any{"kimi-custom": "kimi-upstream"},
						},
					},
					{
						ID:       5,
						Platform: service.PlatformZhipu,
						Credentials: map[string]any{
							"model_mapping": map[string]any{"glm-custom": "glm-upstream"},
						},
					},
					{
						ID:       6,
						Platform: service.PlatformDeepseek,
						Credentials: map[string]any{
							"model_mapping": map[string]any{"deepseek-custom": "deepseek-upstream"},
						},
					},
					{
						ID:       7,
						Platform: service.PlatformMiniMax,
						Credentials: map[string]any{
							"model_mapping": map[string]any{"minimax-custom": "MiniMax-M3"},
						},
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{
			ID:       groupID,
			Platform: service.PlatformComposite,
			ModelAllowlist: service.GroupModelAllowlist{
				Enabled: true,
				Models:  []string{"gemini-2.5-flash", "missing-model", "ag-custom-model", "gpt-5.5", "kimi-custom", "glm-custom", "deepseek-custom", "minimax-custom"},
			},
		},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, []string{"gemini-2.5-flash", "ag-custom-model", "gpt-5.5", "kimi-custom", "glm-custom", "deepseek-custom", "minimax-custom"}, modelIDsForTest(got.Data))
}

func TestGatewayModels_CompositeUnmappedAccountsFallbackToLinkedPlatformsOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(34)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{ID: 1, Platform: service.PlatformOpenAI},
					{ID: 2, Platform: service.PlatformGrok},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformComposite},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))

	ids := modelIDsForTest(got.Data)
	require.Contains(t, ids, "gpt-5.5")
	require.Contains(t, ids, "grok-4.3")
	require.NotContains(t, ids, "claude-sonnet-4-6")
	require.NotContains(t, ids, "gemini-2.5-flash")
}

// CN 供应商没有静态默认模型列表：composite 下无映射的可调度 CN 账号不得把
// defaultModelIDsForPlatform default 分支的 Claude 列表挂到 CN 平台名下。
func TestGatewayModels_CompositeUnmappedCNAccountsContributeNoDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(35)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{ID: 1, Platform: service.PlatformOpenAI},
					{ID: 2, Platform: service.PlatformKimi},
					{ID: 3, Platform: service.PlatformZhipu},
					{ID: 4, Platform: service.PlatformDeepseek},
					{ID: 5, Platform: service.PlatformMiniMax},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformComposite},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))

	ids := modelIDsForTest(got.Data)
	require.Contains(t, ids, "gpt-5.5")
	require.NotContains(t, ids, "claude-sonnet-4-6")
}

// 独立 CN 分组沿用 default 分支的 Claude 默认列表（Claude Code 客户端请求的
// 就是这些模型名并经账号 model_mapping 转换），composite 支持不得改变该回退。
func TestDefaultModelIDsForPlatform_CNProvidersKeepClaudeDefaults(t *testing.T) {
	want := make([]string, 0, len(claude.DefaultModels))
	for _, model := range claude.DefaultModels {
		want = append(want, model.ID)
	}
	for _, platform := range []string{service.PlatformKimi, service.PlatformZhipu, service.PlatformDeepseek, service.PlatformMiniMax} {
		require.Equal(t, want, defaultModelIDsForPlatform(platform), "platform=%s", platform)
	}
}

func TestDefaultCodexModelIDsForPlatform_DeepSeekUsesDeepSeekModels(t *testing.T) {
	require.Equal(t, []string{"deepseek-v4-pro", "deepseek-v4-flash", "deepseek-flash"}, defaultCodexModelIDsForPlatform(service.PlatformDeepseek))
	require.Equal(t, []string{"MiniMax-M3", "MiniMax-M2.7", "MiniMax-M2.5"}, defaultCodexModelIDsForPlatform(service.PlatformMiniMax))
	require.Equal(t, defaultModelIDsForPlatform(service.PlatformAnthropic), defaultCodexModelIDsForPlatform(service.PlatformAnthropic))
}

func TestDefaultModelIDsForPlatform_TypeSafeUsesJev(t *testing.T) {
	require.Equal(t, []string{"jev-latest"}, defaultModelIDsForPlatform(service.PlatformTypeSafe))
}

func TestGatewayCodexModels_DeepSeekWithoutMappingUsesDeepSeekDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 130
	h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
		byGroup: map[int64][]service.Account{
			groupID: {
				{
					ID:          1,
					Platform:    service.PlatformDeepseek,
					Status:      service.StatusActive,
					Schedulable: true,
					Credentials: map[string]any{},
				},
			},
		},
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/models?client_version=0.150.0", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformDeepseek},
	})

	h.CodexModels(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var got codexModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	slugs := make([]string, 0, len(got.Models))
	for _, model := range got.Models {
		slugs = append(slugs, model.Slug)
	}
	require.Contains(t, slugs, "deepseek-v4-pro")
	require.Contains(t, slugs, "deepseek-v4-flash")
	require.NotContains(t, slugs, "claude-sonnet-4-6")
	require.NotContains(t, slugs, "claude-opus-4-6")
}

func TestGatewayCodexModels_OmitsWildcardMappingKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 131
	h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
		byGroup: map[int64][]service.Account{
			groupID: {
				{
					ID:       1,
					Platform: service.PlatformDeepseek,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"foo-*":           "deepseek-v4-pro",
							"deepseek-v4-pro": "deepseek-v4-pro",
						},
					},
				},
			},
		},
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/models?client_version=0.150.0", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformDeepseek},
	})

	h.CodexModels(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var got codexModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	slugs := make([]string, 0, len(got.Models))
	for _, model := range got.Models {
		slugs = append(slugs, model.Slug)
	}
	require.Equal(t, []string{"deepseek-v4-pro"}, slugs)
}

func TestGatewayModels_CustomModelsListKeepsConcreteModelAllowedByWildcardMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(26)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformAnthropic,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"claude-*": "claude-sonnet-4-6",
							},
						},
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{
			ID:       groupID,
			Platform: service.PlatformAnthropic,
			ModelAllowlist: service.GroupModelAllowlist{
				Enabled: true,
				Models:  []string{"claude-sonnet-4-6"},
			},
		},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, []string{"claude-sonnet-4-6"}, modelIDsForTest(got.Data))
}

func TestGatewayModels_AnthropicCustomModelsListIncludesOAuthClaudeAndMappedDeepSeek(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(28)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformAnthropic,
						Type:     service.AccountTypeOAuth,
					},
					{
						ID:       2,
						Platform: service.PlatformAnthropic,
						Type:     service.AccountTypeAPIKey,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"deepseek-v4-pro": "deepseek-v4-pro",
							},
						},
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{
			ID:       groupID,
			Platform: service.PlatformAnthropic,
			ModelAllowlist: service.GroupModelAllowlist{
				Enabled: true,
				Models:  []string{"claude-fable-5", "claude-opus-4-8", "deepseek-v4-pro"},
			},
		},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, []string{"claude-fable-5", "claude-opus-4-8", "deepseek-v4-pro"}, modelIDsForTest(got.Data))
}

func TestGatewayModels_AnthropicCustomModelsListDisabledKeepsMappedModelList(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(29)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformAnthropic,
						Type:     service.AccountTypeOAuth,
					},
					{
						ID:       2,
						Platform: service.PlatformAnthropic,
						Type:     service.AccountTypeAPIKey,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"deepseek-v4-pro": "deepseek-v4-pro",
							},
						},
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{
			ID:       groupID,
			Platform: service.PlatformAnthropic,
			ModelAllowlist: service.GroupModelAllowlist{
				Enabled: false,
				Models:  []string{"claude-fable-5", "deepseek-v4-pro"},
			},
		},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, []string{"deepseek-v4-pro"}, modelIDsForTest(got.Data))
}

func TestGatewayModels_AnthropicCustomModelsListIncludesOAuthClaudeWithoutMappings(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(30)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformAnthropic,
						Type:     service.AccountTypeOAuth,
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{
			ID:       groupID,
			Platform: service.PlatformAnthropic,
			ModelAllowlist: service.GroupModelAllowlist{
				Enabled: true,
				Models:  []string{"claude-opus-4-6-thinking", "claude-sonnet-4-5"},
			},
		},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, []string{"claude-opus-4-6-thinking", "claude-sonnet-4-5"}, modelIDsForTest(got.Data))
}

func TestGatewayModels_CustomModelsListCanReturnEmptyWhenSelectionsUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(24)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformOpenAI,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"gpt-5.4": "gpt-5.4",
							},
						},
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{
			ID:       groupID,
			Platform: service.PlatformOpenAI,
			ModelAllowlist: service.GroupModelAllowlist{
				Enabled: true,
				Models:  []string{"gpt-5.5"},
			},
		},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Empty(t, modelIDsForTest(got.Data))
}

func TestGatewayModels_CustomModelsListFiltersDefaultFallbackModels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(25)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{ID: 1, Platform: service.PlatformOpenAI},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{
			ID:       groupID,
			Platform: service.PlatformOpenAI,
			ModelAllowlist: service.GroupModelAllowlist{
				Enabled: true,
				Models:  []string{"gpt-5.5", "legacy-gpt-2024", "gpt-5.4"},
			},
		},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, []string{"gpt-5.5", "gpt-5.4"}, modelIDsForTest(got.Data))
}

func TestGatewayModels_OpenAICustomModelsListKeepsOpenAIResponseShapeForDefaultFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(27)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{ID: 1, Platform: service.PlatformOpenAI},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{
			ID:       groupID,
			Platform: service.PlatformOpenAI,
			ModelAllowlist: service.GroupModelAllowlist{
				Enabled: true,
				Models:  []string{"gpt-5.5", "gpt-5.4"},
			},
		},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, []string{"gpt-5.5", "gpt-5.4"}, modelIDsForTest(got.Data))
	require.Equal(t, "model", got.Data[0].Object)
	require.NotZero(t, got.Data[0].Created)
	require.Equal(t, "openai", got.Data[0].OwnedBy)
	require.Empty(t, got.Data[0].CreatedAt)
}

func modelIDsForTest(models []gatewayModelItemForTest) []string {
	ids := make([]string, 0, len(models))
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	return ids
}

func TestGatewayModels_AntigravityExplicitMappingAppearsInBothCatalogs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 93
	mapping := map[string]any{
		"gemini-3.8-flash":         "gemini-3.8-flash-high",
		"gemini-3.8-flash-high":    "gemini-3.8-flash-high",
		"claude-opus-4-6-thinking": "claude-opus-4-6-thinking",
		"gemini-pro-agent":         "gemini-pro-agent",
	}
	for _, platform := range []string{service.PlatformAntigravity, service.PlatformComposite, service.PlatformGemini} {
		t.Run(platform, func(t *testing.T) {
			h := newGatewayModelsHandlerWithDirectoryForTest(t, []string{"gemini-pro-agent"}, &gatewayModelsAccountRepoStub{
				byGroup: map[int64][]service.Account{groupID: {{
					ID: 25, Platform: service.PlatformAntigravity,
					Extra:       map[string]any{"mixed_scheduling": true},
					Credentials: map[string]any{"model_mapping": mapping},
				}}},
			})
			want := []string{"gemini-3.8-flash", "gemini-3.8-flash-high", "gemini-pro-agent", "claude-opus-4-6-thinking"}
			if platform == service.PlatformGemini {
				want = want[:3]
			}
			for _, codex := range []bool{false, true} {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
				c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
					Group: &service.Group{ID: groupID, Platform: platform},
				})
				var ids []string
				if codex {
					h.CodexModels(c)
					var got codexModelsResponseForTest
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
					for _, model := range got.Models {
						ids = append(ids, model.Slug)
					}
				} else {
					h.Models(c)
					var got gatewayModelsResponseForTest
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
					ids = modelIDsForTest(got.Data)
				}
				require.Equal(t, http.StatusOK, rec.Code)
				// 显式条目必须同时出现在两种目录；默认透传补齐的条目不锁定。
				require.Subset(t, ids, want, "codex=%t", codex)
				if platform == service.PlatformGemini {
					require.NotContains(t, ids, "claude-opus-4-6-thinking", "codex=%t", codex)
				}
			}
		})
	}
}

// gemini 分组混合调度：组内 antigravity 账号的 gemini-* 映射也应出现在 /v1/models，
// 与路由层（listSchedulableAccountsOnce 的 useMixedScheduling）同源；claude-* 不带入，
// 非混合调度的异平台账号（anthropic）仍被过滤。
func TestGatewayModels_GeminiGroupIncludesAntigravityGeminiMappings(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(22)
	h := newGatewayModelsHandlerWithDirectoryForTest(t, []string{"gemini-synced-custom", "gemini-disabled-only", "gemini-unset-only"},
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformAntigravity,
						Extra:    map[string]any{"mixed_scheduling": true},
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"gemini-3.8-flash-high": "gemini-3.8-flash-high",
								"gemini-synced-custom":  "gemini-3.8-flash-high",
								"gemini-3.8-flash-low":  "gemini-3.8-flash-low",
								"claude-sonnet-4-6":     "claude-sonnet-4-6",
							},
						},
					},
					{ID: 3, Platform: service.PlatformAntigravity,
						Extra:       map[string]any{"mixed_scheduling": false},
						Credentials: map[string]any{"model_mapping": map[string]any{"gemini-disabled-only": "gemini-3.8-flash-high"}}},
					{ID: 4, Platform: service.PlatformAntigravity,
						Credentials: map[string]any{"model_mapping": map[string]any{"gemini-unset-only": "gemini-3.8-flash-high"}}},
					{ID: 5, Platform: service.PlatformGemini,
						Credentials: map[string]any{"model_mapping": map[string]any{"gemini-native-only": "gemini-2.5-pro"}}},
					{
						ID:       2,
						Platform: service.PlatformAnthropic,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"claude-opus-4-6": "claude-opus-4-6",
							},
						},
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformGemini},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	ids := modelIDsForTest(got.Data)
	// 账号显式配置的 gemini-* 映射必须出现（resolveModelMapping 还会补一组 antigravity
	// 默认透传别名，这里只断言显式条目与排除项，不锁定补齐后的完整集合）。
	require.Contains(t, ids, "gemini-3.8-flash-high")
	require.Contains(t, ids, "gemini-synced-custom")
	require.Contains(t, ids, "gemini-3.8-flash-low")
	require.Contains(t, ids, "gemini-native-only")
	require.NotContains(t, ids, "gemini-disabled-only")
	require.NotContains(t, ids, "gemini-unset-only")
	// antigravity 账号的 claude-* 映射与 anthropic 账号的映射都不应出现在 gemini 分组。
	require.NotContains(t, ids, "claude-sonnet-4-6")
	require.NotContains(t, ids, "claude-opus-4-6")
	for _, id := range ids {
		require.True(t, strings.HasPrefix(id, "gemini-"), "unexpected non-gemini model on gemini group: %s", id)
	}
	// 没有回落到 geminicli 静态表。
	require.NotContains(t, ids, "gemini-2.0-flash")
}

// antigravity 账号未配置 model_mapping 时使用 DefaultAntigravityModelMapping：
// gemini 分组应列出其中的 gemini-* 条目，而不是回落到 geminicli 静态表；claude-* 仍不出现。
func TestGatewayModels_GeminiGroupUsesAntigravityDefaultMappingWhenUnset(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(23)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{ID: 1, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Credentials: map[string]any{}},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformGemini},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)

	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	ids := modelIDsForTest(got.Data)
	require.Contains(t, ids, "gemini-3.8-flash-high")
	for _, id := range ids {
		require.True(t, strings.HasPrefix(id, "gemini-"), "unexpected non-gemini model on gemini group: %s", id)
	}
	// geminicli 静态表独有条目不应出现（说明没有回落到默认列表）。
	require.NotContains(t, ids, "gemini-2.0-flash")
}

// Codex 通过 /models?client_version= 走 CodexModels，同样应看到混合调度账号的 gemini-* 映射。
func TestGatewayModels_CodexGeminiGroupListsAntigravityGeminiMappings(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(24)
	h := newGatewayModelsHandlerWithDirectoryForTest(t, []string{"gemini-synced-custom"},
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformAntigravity,
						Extra:    map[string]any{"mixed_scheduling": true},
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"gemini-3.8-flash-high": "gemini-3.8-flash-high",
								"gemini-synced-custom":  "gemini-3.8-flash-high",
								"claude-sonnet-4-6":     "claude-sonnet-4-6",
							},
						},
					},
				},
			},
		},
	)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/models?client_version=0.147.0", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{ID: groupID, Platform: service.PlatformGemini},
	})

	h.CodexModels(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var got codexModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	slugs := codexModelSlugsForTest(got.Models)
	require.Contains(t, slugs, "gemini-3.8-flash-high")
	require.Contains(t, slugs, "gemini-synced-custom")
	require.NotContains(t, slugs, "claude-sonnet-4-6")
	require.NotContains(t, slugs, "gemini-2.0-flash")
	for _, slug := range slugs {
		require.True(t, strings.HasPrefix(slug, "gemini-"), "unexpected non-gemini model on gemini group: %s", slug)
	}
}

func TestGatewayModels_GPT6SolLunaDiscoveryRespectsGroupAndAccountRestrictions(t *testing.T) {
	for _, tc := range []struct {
		name       string
		selected   []string
		restricted bool
		want       []string
	}{
		{"selected and ordered", []string{"gpt-6.1-sol", "gpt-6-luna", "gpt-6-sol"}, false, []string{"gpt-6.1-sol", "gpt-6-luna", "gpt-6-sol"}},
		{"group excludes new models", []string{"gpt-5.6-sol"}, false, []string{"gpt-5.6-sol"}},
		{"account restricts new models", []string{"gpt-6.1-sol", "gpt-6-sol", "gpt-6-luna", "gpt-5.6-sol"}, true, []string{"gpt-5.6-sol"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			groupID := int64(25)
			account := service.Account{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}
			if tc.restricted {
				account.Credentials = map[string]any{"model_mapping": map[string]any{"gpt-5.6-sol": "gpt-5.6-sol"}}
			}
			h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{groupID: {account}}})
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: tc.selected}}})
			h.Models(c)
			require.Equal(t, http.StatusOK, rec.Code)
			var got gatewayModelsResponseForTest
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			require.Equal(t, tc.want, modelIDsForTest(got.Data))
		})
	}
}

// Scenario: jev-latest only works through /v1/systemone, so Composite groups list
// it in /v1/models only when they can serve it, and never in the Codex manifest.
func TestGatewayModels_CompositeTypeSafeListingScope(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(66)
	h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
		byGroup: map[int64][]service.Account{
			groupID: {{ID: 1, Platform: service.PlatformAnthropic}, {ID: 2, Platform: service.PlatformTypeSafe, Type: service.AccountTypeAPIKey}},
		},
	})
	newContext := func(path string) (*gin.Context, *httptest.ResponseRecorder) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, path, nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			Group: &service.Group{ID: groupID, Platform: service.PlatformComposite},
		})
		return c, rec
	}

	c, rec := newContext("/v1/models")
	h.Models(c)
	require.Equal(t, http.StatusOK, rec.Code)
	var models gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &models))
	require.Contains(t, modelIDsForTest(models.Data), "jev-latest")
	require.Contains(t, modelIDsForTest(models.Data), "claude-opus-4-6")

	c, rec = newContext("/models?client_version=0.147.0")
	h.CodexModels(c)
	require.Equal(t, http.StatusOK, rec.Code)
	var manifest codexModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &manifest))
	slugs := codexModelSlugsForTest(manifest.Models)
	require.Contains(t, slugs, "claude-opus-4-6")
	require.NotContains(t, slugs, "jev-latest")
}

func TestDefaultModelIDsForPlatform_CompositeFallbackExcludesTypeSafe(t *testing.T) {
	require.NotContains(t, defaultModelIDsForPlatform(service.PlatformComposite), "jev-latest")
	require.NotContains(t, defaultCodexModelIDsForPlatform(service.PlatformComposite), "jev-latest")
}

func TestGatewayModels_CompositeExactRoutesRespectTypeSafeIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 7784
	routes := &gatewayModelsRouteRepoStub{routes: []service.CompositeModelRoute{
		{PublicModel: "systemone-any-alias", TargetPlatform: service.PlatformTypeSafe, MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointAny, Enabled: true},
		{PublicModel: "systemone-responses-alias", TargetPlatform: service.PlatformTypeSafe, MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointResponses, Enabled: true},
		{PublicModel: "systemone-legacy-alias", TargetPlatform: service.PlatformTypeSafe, MatchType: service.CompositeRouteMatchExact, Enabled: true},
		{PublicModel: "jev-latest", TargetPlatform: service.PlatformTypeSafe, MatchType: service.CompositeRouteMatchExact, Enabled: true},
		{PublicModel: "responses-alias", TargetPlatform: service.PlatformOpenAI, MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointResponses, Enabled: true},
		{PublicModel: "image-alias", TargetPlatform: service.PlatformOpenAI, MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointImages, Enabled: true},
	}}
	h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{}, routes)
	wantModels := make([]string, 0, len(routes.routes))
	for _, route := range routes.routes {
		wantModels = append(wantModels, route.PublicModel)
	}
	for _, allowlisted := range []bool{false, true} {
		name := "unrestricted"
		if allowlisted {
			name = "allowlisted"
		}
		t.Run(name, func(t *testing.T) {
			group := &service.Group{ID: groupID, Platform: service.PlatformComposite}
			if allowlisted {
				group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{
					"systemone-any-alias", "systemone-responses-alias", "systemone-legacy-alias", "jev-latest", "responses-alias", "image-alias",
				}}
			}
			for _, codex := range []bool{false, true} {
				rec := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(rec)
				ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
				ctx.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group})
				if codex {
					h.CodexModels(ctx)
					var manifest codexModelsResponseForTest
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &manifest))
					require.Equal(t, []string{"responses-alias"}, codexModelSlugsForTest(manifest.Models))
				} else {
					h.Models(ctx)
					var models gatewayModelsResponseForTest
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &models))
					require.ElementsMatch(t, wantModels, modelIDsForTest(models.Data))
				}
				require.Equal(t, http.StatusOK, rec.Code)
			}
		})
	}
}

func TestGatewayModels_CompositeCodexFiltersEffectiveResponsesRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 7793
	defaultModel := defaultModelIDsForPlatform(service.PlatformOpenAI)[0]
	for _, scenario := range []struct {
		name     string
		model    string
		accounts []service.Account
		routes   []service.CompositeModelRoute
	}{
		{
			name:  "colliding exact routes",
			model: "shared-alias",
			routes: []service.CompositeModelRoute{
				{PublicModel: "shared-alias", TargetPlatform: service.PlatformOpenAI, MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointAny, Priority: 1, Enabled: true},
				{PublicModel: "shared-alias", TargetPlatform: service.PlatformTypeSafe, MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointResponses, Priority: 100, Enabled: true},
			},
		},
		{
			name:  "account alias exact override",
			model: "account-alias",
			accounts: []service.Account{{ID: 1, Platform: service.PlatformOpenAI, Credentials: map[string]any{
				"model_mapping": map[string]any{"account-alias": "gpt-5"},
			}}},
			routes: []service.CompositeModelRoute{
				{PublicModel: "account-alias", TargetPlatform: service.PlatformTypeSafe, MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointResponses, Enabled: true},
			},
		},
		{
			name:  "account alias prefix override",
			model: "account-alias",
			accounts: []service.Account{{ID: 1, Platform: service.PlatformOpenAI, Credentials: map[string]any{
				"model_mapping": map[string]any{"account-alias": "gpt-5"},
			}}},
			routes: []service.CompositeModelRoute{
				{PublicModel: "account-", TargetPlatform: service.PlatformTypeSafe, MatchType: service.CompositeRouteMatchPrefix, Endpoint: service.CompositeRouteEndpointResponses, Enabled: true},
			},
		},
		{
			name:     "account default override",
			model:    defaultModel,
			accounts: []service.Account{{ID: 1, Platform: service.PlatformOpenAI}},
			routes: []service.CompositeModelRoute{
				{PublicModel: defaultModel, TargetPlatform: service.PlatformTypeSafe, MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointResponses, Enabled: true},
			},
		},
		{
			name:  "fallback default override",
			model: defaultModel,
			routes: []service.CompositeModelRoute{
				{PublicModel: defaultModel, TargetPlatform: service.PlatformTypeSafe, MatchType: service.CompositeRouteMatchPrefix, Endpoint: service.CompositeRouteEndpointResponses, Enabled: true},
			},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			for _, allowlisted := range []bool{false, true} {
				name := "unrestricted"
				if allowlisted {
					name = "allowlisted"
				}
				t.Run(name, func(t *testing.T) {
					routes := append([]service.CompositeModelRoute(nil), scenario.routes...)
					if scenario.name != "fallback default override" {
						routes = append(routes, service.CompositeModelRoute{
							PublicModel: "responses-control", TargetPlatform: service.PlatformOpenAI, MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointResponses, Enabled: true,
						})
					}
					h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
						byGroup: map[int64][]service.Account{groupID: scenario.accounts},
					}, &gatewayModelsRouteRepoStub{routes: routes})
					group := &service.Group{ID: groupID, Platform: service.PlatformComposite}
					if allowlisted {
						group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{scenario.model, "responses-control"}}
					}
					for _, codex := range []bool{false, true} {
						recorder := httptest.NewRecorder()
						ctx, _ := gin.CreateTestContext(recorder)
						ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
						ctx.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group})
						if codex {
							h.CodexModels(ctx)
							var manifest codexModelsResponseForTest
							require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &manifest))
							slugs := codexModelSlugsForTest(manifest.Models)
							require.NotContains(t, slugs, scenario.model)
							if scenario.name != "fallback default override" {
								require.Contains(t, slugs, "responses-control")
							} else if allowlisted {
								require.Empty(t, slugs)
							}
						} else {
							h.Models(ctx)
							var models gatewayModelsResponseForTest
							require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &models))
							require.Contains(t, modelIDsForTest(models.Data), scenario.model)
						}
						require.Equal(t, http.StatusOK, recorder.Code)
					}
				})
			}
		})
	}
}

func TestGatewayModels_CompositeCodexRouteLookupErrorKeepsFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 7793
	model := defaultCodexModelIDsForPlatform(service.PlatformComposite)[0]
	for _, allowlisted := range []bool{false, true} {
		name := "unrestricted"
		if allowlisted {
			name = "allowlisted"
		}
		t.Run(name, func(t *testing.T) {
			h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{}, &gatewayModelsRouteRepoStub{err: errors.New("unavailable")})
			group := &service.Group{ID: groupID, Platform: service.PlatformComposite}
			if allowlisted {
				group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{model}}
			}
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			ctx.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group})
			h.CodexModels(ctx)
			require.Equal(t, http.StatusOK, recorder.Code)
			var manifest codexModelsResponseForTest
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &manifest))
			require.Contains(t, codexModelSlugsForTest(manifest.Models), model)
			if allowlisted {
				require.Len(t, manifest.Models, 1)
			}
		})
	}
}
