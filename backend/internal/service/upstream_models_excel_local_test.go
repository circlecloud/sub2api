package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

type excelLocalModelCatalogRepo struct {
	AccountRepository
	parent    *Account
	err       error
	parentIDs []int64
	updates   int
}

func (r *excelLocalModelCatalogRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.parentIDs = append(r.parentIDs, id)
	return r.parent, r.err
}

func (r *excelLocalModelCatalogRepo) UpdateExtra(context.Context, int64, map[string]any) error {
	r.updates++
	return nil
}

func TestExcelLocalModelCatalogContractLocalOnly(t *testing.T) {
	server, oauthCalls := newCodexModelsOAuthCacheServer(t, `{"models":[{"slug":"upstream-only"}]}`)
	for _, entrypoint := range []string{"picker"} {
		t.Run(entrypoint, func(t *testing.T) {
			for _, tc := range []struct {
				name       string
				plan       string
				mapping    any
				freeModels string
				paidModels string
				mutate     func(*Account, *excelLocalModelCatalogRepo)
				want       []string
			}{
				{name: "free parent overrides shadow paid plan", plan: "free", want: []string{"free-only"}},
				{name: "paid parent", plan: "plus", want: []string{"paid-only"}},
				{name: "unknown parent plan uses paid", plan: "future-plan", want: []string{"paid-only"}},
				{name: "missing parent plan uses paid", want: []string{"paid-only"}},
				{name: "empty mapping inherits", plan: "free", mapping: map[string]any{}, want: []string{"free-only"}},
				{name: "explicit empty free defaults", plan: "free", freeModels: `[]`},
				{name: "explicit empty paid defaults", plan: "plus", paidModels: `[]`},
				{name: "valid mapping exposes alias only", plan: "free", mapping: map[string]any{"local-alias": "upstream-target"}, want: []string{"local-alias"}},
				{name: "mixed mapping retains valid entry", plan: "free", mapping: map[string]any{"local-alias": "upstream-target", "blank": " ", "invalid": 123}, want: []string{"local-alias"}},
				{name: "blank mapping does not inherit", plan: "free", mapping: map[string]any{"invalid": " "}},
				{name: "numeric mapping does not inherit", plan: "free", mapping: map[string]any{"invalid": 123}},
				{name: "string mapping does not inherit", plan: "free", mapping: "invalid"},
				{name: "typed blank mapping does not inherit", plan: "free", mapping: map[string]string{"invalid": " "}},
				{name: "missing parent closes defaults", plan: "free", mutate: func(_ *Account, r *excelLocalModelCatalogRepo) { r.parent = nil }},
				{name: "missing parent closes explicit mapping", mapping: map[string]any{"local-alias": "upstream-target"}, mutate: func(_ *Account, r *excelLocalModelCatalogRepo) { r.parent = nil }},
				{name: "parent load failure closes defaults", mutate: func(_ *Account, r *excelLocalModelCatalogRepo) { r.err = errors.New("parent unavailable") }},
				{name: "invalid parent type closes defaults", mutate: func(_ *Account, r *excelLocalModelCatalogRepo) { r.parent.Type = AccountTypeAPIKey }},
				{name: "wrong parent identity closes defaults", mutate: func(_ *Account, r *excelLocalModelCatalogRepo) { r.parent.ID++ }},
				{name: "web free parent", plan: "free", mutate: func(_ *Account, r *excelLocalModelCatalogRepo) { r.parent.Type = AccountTypeWeb }, want: []string{"free-only"}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
					t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
					parent, account, _ := excelResourceAccounts()
					parentID := parent.ID
					account.ParentAccountID = &parentID
					parent.Credentials["plan_type"] = tc.plan
					account.Credentials = map[string]any{"base_url": server.URL, "access_token": "local-token", "plan_type": "plus"}
					if tc.mapping != nil {
						account.Credentials["model_mapping"] = tc.mapping
					}
					repo := &excelLocalModelCatalogRepo{parent: parent}
					if tc.mutate != nil {
						tc.mutate(account, repo)
					}
					free, paid := tc.freeModels, tc.paidModels
					if free == "" {
						free = `["free-only"]`
					}
					if paid == "" {
						paid = `["paid-only"]`
					}
					settings := &SettingService{settingRepo: &gatewayForwardingSettingRepoStub{values: map[string]string{
						"openai_excel_free_models": free, "openai_excel_paid_models": paid,
					}}}
					var requests []string
					upstream := &codexModelsHTTPUpstreamStub{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						requests = append(requests, req.URL.String())
						return ordinaryModelsUpstreamResponse(`{"data":[{"id":"upstream-only"}]}`), nil
					}}
					svc := &AccountTestService{accountRepo: repo, settingService: settings, cfg: upstreamModelSyncTestConfig(), httpUpstream: upstream, openaiGatewayService: newCodexModelsAPIKeyTestService(upstream)}
					before, err := json.Marshal(account)
					require.NoError(t, err)
					t.Cleanup(func() {
						require.Empty(t, requests, "Excel must bypass upstream HTTP and models.dev discovery")
						require.Zero(t, oauthCalls.Load(), "Excel must bypass OAuth discovery")
						require.Zero(t, repo.updates, "local inventory must not persist inherited defaults or metadata")
					})
					var ids []string
					models, err := svc.FetchOpenAIAccountModels(context.Background(), account)
					require.NoError(t, err)
					require.NotNil(t, models)
					ids = make([]string, 0, len(models))
					for _, model := range models {
						ids = append(ids, model.ID)
					}
					require.NotNil(t, ids, "empty local catalog must remain an explicit empty list")
					require.ElementsMatch(t, tc.want, ids)
					require.Equal(t, []int64{*account.ParentAccountID}, repo.parentIDs)
					after, err := json.Marshal(account)
					require.NoError(t, err)
					require.JSONEq(t, string(before), string(after), "persisted shadow must remain unchanged")
				})
			}
		})
	}
}

func TestExcelLocalModelCatalogContractOrdinaryAccountDiscovery(t *testing.T) {
	for _, entrypoint := range []string{"sync", "picker"} {
		t.Run(entrypoint, func(t *testing.T) {
			var requests []string
			upstream := &codexModelsHTTPUpstreamStub{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				requests = append(requests, req.URL.String())
				if req.URL.String() == modelsDevRegistryURL {
					return ordinaryModelsUpstreamResponse(`{}`), nil
				}
				return ordinaryModelsUpstreamResponse(`{"data":[{"id":"upstream-only","display_name":"Upstream Model"}]}`), nil
			}}
			account := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
			svc := &AccountTestService{httpUpstream: upstream, cfg: upstreamModelSyncTestConfig(), openaiGatewayService: newCodexModelsAPIKeyTestService(upstream)}
			if entrypoint == "sync" {
				catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
				require.NoError(t, err)
				require.Equal(t, []string{"upstream-only"}, catalog.Models)
				require.Equal(t, []string{"https://models.example/v1/models", modelsDevRegistryURL}, requests)
			} else {
				models, err := svc.FetchOpenAIAccountModels(context.Background(), account)
				require.NoError(t, err)
				require.Len(t, models, 1)
				require.Equal(t, "upstream-only", models[0].ID)
				require.Equal(t, "Upstream Model", models[0].DisplayName)
				require.Equal(t, []string{"https://models.example/v1/models"}, requests)
			}
		})
	}
}
