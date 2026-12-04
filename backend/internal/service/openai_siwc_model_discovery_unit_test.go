//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSIWCClientAndOrdinaryDiscoveryHonorChannelModelRestriction(t *testing.T) {
	account := siwcInferenceAccount(1)
	account.Credentials["model_mapping"] = map[string]any{"public-a": "visible-a", "public-b": "visible-b", "forged": "absent-model"}
	gateway, base, _ := newSIWCModelGateway(t, account)
	gateway.settingService = siwcTestModelSettings("visible-a", "visible-b")
	repo := &siwcDiscoveryInventoryRepo{siwcModelRepo: base, byGroup: map[int64][]Account{11: {*account}}}
	group := &Group{ID: 11, Platform: PlatformOpenAI}
	channel := newTestChannelService(makeStandardRepo(Channel{ID: 1, Status: StatusActive, GroupIDs: []int64{11}, RestrictModels: true, BillingModelSource: BillingModelSourceUpstream, ModelPricing: []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"visible-b", "absent-model"}}}}, map[int64]string{11: PlatformOpenAI}))
	gateway.accountRepo, gateway.channelService = repo, channel
	local := &GatewayService{accountRepo: repo, channelService: channel, settingService: gateway.settingService}
	models, err := local.GetDiscoveryModelsWithError(context.Background(), &group.ID, PlatformOpenAI)
	require.NoError(t, err)
	require.Equal(t, []string{"public-b"}, models)
	manifest, err := gateway.FetchSIWCClientModelsManifest(context.Background(), account, group)
	require.NoError(t, err)
	var response struct {
		Models []struct {
			Slug        string `json:"slug"`
			DisplayName string `json:"display_name"`
		} `json:"models"`
	}
	require.NoError(t, json.Unmarshal(manifest.Body, &response))
	require.Len(t, response.Models, 1)
	require.Equal(t, "public-b", response.Models[0].Slug)
	require.Equal(t, "public-b", response.Models[0].DisplayName)
}
