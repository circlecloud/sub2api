//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAccountModelsChannelRestrictionUsesBillingModelSource(t *testing.T) {
	for _, tc := range []struct {
		source  string
		allowed string
	}{
		{source: BillingModelSourceRequested, allowed: "public-a"},
		{source: BillingModelSourceChannelMapped, allowed: "channel-a"},
		{source: BillingModelSourceUpstream, allowed: "gpt-5.4-mini"},
	} {
		for _, codex := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/codex=%v", tc.source, codex), func(t *testing.T) {
				account := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
				account.Credentials["model_mapping"] = map[string]any{
					"public-a": "gpt-5.4", "public-b": "gpt-5.4-mini",
					"channel-a": "gpt-5.4-mini", "channel-b": "gpt-5.4",
					"absent-alias": "absent-upstream",
				}
				group := &Group{ID: 10, Platform: PlatformOpenAI}
				channelMapping := map[string]string{"public-a": "channel-a", "public-b": "channel-b"}
				if tc.source == BillingModelSourceRequested {
					// Channel mapping sources are authorized even without pricing.
					delete(channelMapping, "public-b")
				}
				s := &OpenAIGatewayService{channelService: newTestChannelService(makeStandardRepo(Channel{
					ID: 1, Status: StatusActive, GroupIDs: []int64{group.ID}, RestrictModels: true,
					BillingModelSource: tc.source,
					ModelPricing:       []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{tc.allowed, "absent-alias"}}},
					ModelMapping:       map[string]map[string]string{PlatformOpenAI: channelMapping},
				}, map[int64]string{group.ID: PlatformOpenAI}))}
				if tc.source == BillingModelSourceRequested {
					require.NoError(t, s.OpenAIRequestChannelRestrictionError(context.Background(), &group.ID, "public-a"))
					require.Error(t, s.OpenAIRequestChannelRestrictionError(context.Background(), &group.ID, "public-b"))
				}
				field, idField := "data", "id"
				if codex {
					field, idField = "models", "slug"
				}
				body := []byte(fmt.Sprintf(`{"inventory_version":"upstream","%s":[{"%s":"public-a","custom":"kept"},{"%s":"public-b","custom":"denied"}]}`, field, idField, idField))
				filtered, err := s.filterAccountModelsByChannelRestriction(context.Background(), body, account, group, codex)
				require.NoError(t, err)
				require.JSONEq(t, fmt.Sprintf(`{"inventory_version":"upstream","%s":[{"%s":"public-a","custom":"kept"}]}`, field, idField), string(filtered))
				require.NotContains(t, string(filtered), "absent-alias", "channel pricing cannot add models absent from upstream")
			})
		}
	}
}

func TestPinnedModelsChannelRestrictionPreservesAllowedAccount(t *testing.T) {
	for _, codex := range []bool{false, true} {
		t.Run(fmt.Sprintf("codex=%v", codex), func(t *testing.T) {
			s := newCodexModelsAPIKeyTestService(&codexModelsHTTPUpstreamStub{do: func(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
				id, metadata := "gpt-5.4", "denied-account"
				if accountID == 2 {
					id, metadata = "gpt-5.4-mini", "allowed-account"
				}
				field, idField := "data", "id"
				if req.URL.Query().Has("client_version") {
					field, idField = "models", "slug"
				}
				return ordinaryModelsUpstreamResponse(fmt.Sprintf(`{"%s":[{"%s":%q,"custom":%q}]}`, field, idField, id, metadata)), nil
			}})
			first := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
			second := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
			first.ID, second.ID = 1, 2
			for i, account := range []*Account{first, second} {
				account.Status, account.Schedulable = StatusActive, true
				account.Credentials["model_mapping"] = map[string]any{"public-model": []string{"gpt-5.4", "gpt-5.4-mini"}[i]}
			}
			group := &Group{ID: 10, Platform: PlatformOpenAI, CodexModelsManifestConfig: GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1, 2}}}
			s.accountRepo = splitCodexModelsAccountRepo{all: map[int64][]Account{group.ID: {*first, *second}}}
			s.channelService = newTestChannelService(makeStandardRepo(Channel{
				ID: 1, Status: StatusActive, GroupIDs: []int64{group.ID}, RestrictModels: true,
				BillingModelSource: BillingModelSourceUpstream,
				ModelPricing:       []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"gpt-5.4-mini"}}},
			}, map[int64]string{group.ID: PlatformOpenAI}))
			var response *OpenAIModelsResponse
			var err error
			if codex {
				response, _, err = s.FetchPinnedCodexModelsManifest(context.Background(), group, CodexCanonicalClientVersion())
			} else {
				response, _, err = s.FetchPinnedOpenAIModelsList(context.Background(), group, 3, "")
			}
			require.NoError(t, err)
			require.Contains(t, string(response.Body), `"custom":"allowed-account"`)
			require.NotContains(t, string(response.Body), "denied-account", "metadata must come from the account allowed by upstream pricing")
			field, idField := "data", "id"
			if codex {
				field, idField = "models", "slug"
			}
			_, entries, err := modelCatalogEntries(response.Body, field)
			require.NoError(t, err)
			require.Len(t, entries, 1)
			require.Contains(t, string(entries[0]), fmt.Sprintf(`"%s":"public-model"`, idField))
			require.Equal(t, codexModelsManifestBodyETag(response.Body), response.ETag)
		})
	}
}

func TestPinnedModelsChannelMappingProjectsActualUpstreamEntry(t *testing.T) {
	for _, codex := range []bool{false, true} {
		for _, tc := range []struct {
			name        string
			entries     []map[string]string
			passthrough bool
			want        []string
		}{
			{name: "actual target only", entries: []map[string]string{{"id": "gpt-5.4-mini", "custom": "actual-target"}}, want: []string{"public-model"}},
			{name: "direct target only", entries: []map[string]string{{"id": "gpt-5.4", "custom": "direct-target"}}, want: []string{}},
			{name: "both targets", entries: []map[string]string{{"id": "gpt-5.4", "custom": "direct-target"}, {"id": "gpt-5.4-mini", "custom": "actual-target"}}, want: []string{"public-model"}},
			{name: "passthrough", entries: []map[string]string{{"id": "channel-model", "custom": "actual-target"}}, passthrough: true, want: []string{"public-model"}},
		} {
			t.Run(fmt.Sprintf("codex=%v/%s", codex, tc.name), func(t *testing.T) {
				field, idField := "data", "id"
				if codex {
					field, idField = "models", "slug"
					for _, entry := range tc.entries {
						entry[idField] = entry["id"]
						delete(entry, "id")
					}
				}
				body, err := json.Marshal(map[string]any{field: tc.entries})
				require.NoError(t, err)
				s := newCodexModelsAPIKeyTestService(&codexModelsHTTPUpstreamStub{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					return ordinaryModelsUpstreamResponse(string(body)), nil
				}})
				account := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
				account.Status, account.Schedulable = StatusActive, true
				account.Credentials["model_mapping"] = map[string]any{"public-model": "gpt-5.4", "channel-*": "gpt-5.4-mini"}
				allowed := "gpt-5.4-mini"
				if tc.passthrough {
					account.Extra = map[string]any{"openai_passthrough": true}
					allowed = "channel-model"
				}
				group := &Group{ID: 10, Platform: PlatformOpenAI,
					CodexModelsManifestConfig: GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{account.ID}},
					ModelAllowlist:            GroupModelAllowlist{Enabled: true, Models: []string{"public-model"}}}
				s.accountRepo = splitCodexModelsAccountRepo{all: map[int64][]Account{group.ID: {*account}}, catalog: map[int64][]Account{group.ID: {*account}}}
				s.channelService = newTestChannelService(makeStandardRepo(Channel{
					ID: 1, Status: StatusActive, GroupIDs: []int64{group.ID}, RestrictModels: true,
					BillingModelSource: BillingModelSourceUpstream,
					ModelPricing:       []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{allowed}}},
					ModelMapping:       map[string]map[string]string{PlatformOpenAI: {"public-model": "channel-model"}},
				}, map[int64]string{group.ID: PlatformOpenAI}))
				var response *OpenAIModelsResponse
				if codex {
					response, _, err = s.FetchPinnedCodexModelsManifest(context.Background(), group, CodexCanonicalClientVersion())
					require.NoError(t, err)
					err = s.MergeGroupConfiguredCodexModels(context.Background(), group, response, "")
				} else {
					response, _, err = s.FetchPinnedOpenAIModelsList(context.Background(), group, 3, "")
				}
				require.NoError(t, err)
				_, entries, err := modelCatalogEntries(response.Body, field)
				require.NoError(t, err)
				ids := make([]string, 0, len(entries))
				for _, raw := range entries {
					var entry map[string]json.RawMessage
					require.NoError(t, json.Unmarshal(raw, &entry))
					var id string
					require.NoError(t, json.Unmarshal(entry[idField], &id))
					ids = append(ids, id)
					require.JSONEq(t, `"actual-target"`, string(entry["custom"]))
				}
				require.Equal(t, tc.want, ids)
				require.NotContains(t, string(response.Body), "direct-target")
				require.Equal(t, codexModelsManifestBodyETag(response.Body), response.ETag)
			})
		}
	}
}

func TestCodexModelsChannelMappingRetirementUsesActualTarget(t *testing.T) {
	for _, tc := range []struct {
		name   string
		direct string
		actual string
		want   int
	}{
		{name: "replacement target", direct: "gpt-5.5", actual: "gpt-5.4", want: 1},
		{name: "retired target", direct: "gpt-5.4", actual: "gpt-5.5", want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newCodexModelsOAuthCacheServer(t, fmt.Sprintf(`{"models":[{"slug":%q,"custom":"actual-target"}]}`, tc.actual))
			account := newCodexModelsTestAccount()
			account.Status, account.Schedulable = StatusActive, true
			account.Credentials["model_mapping"] = map[string]any{"public-model": tc.direct, "channel-model": tc.actual}
			group := &Group{ID: 10, Platform: PlatformOpenAI,
				CodexModelsManifestConfig: GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{account.ID}},
				ModelAllowlist:            GroupModelAllowlist{Enabled: true, Models: []string{"public-model"}}}
			s := &OpenAIGatewayService{accountRepo: splitCodexModelsAccountRepo{
				all: map[int64][]Account{group.ID: {*account}}, schedulable: map[int64][]Account{group.ID: {*account}}, catalog: map[int64][]Account{group.ID: {*account}},
			}, channelService: newTestChannelService(makeStandardRepo(Channel{
				ID: 1, Status: StatusActive, GroupIDs: []int64{group.ID}, RestrictModels: true,
				BillingModelSource: BillingModelSourceUpstream,
				ModelPricing:       []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{tc.actual}}},
				ModelMapping:       map[string]map[string]string{PlatformOpenAI: {"public-model": "channel-model"}},
			}, map[int64]string{group.ID: PlatformOpenAI}))}
			response, _, err := s.FetchPinnedCodexModelsManifest(context.Background(), group, CodexCanonicalClientVersion())
			require.NoError(t, err)
			require.NoError(t, s.MergeGroupConfiguredCodexModels(context.Background(), group, response, ""))
			_, entries, err := modelCatalogEntries(response.Body, "models")
			require.NoError(t, err)
			require.Len(t, entries, tc.want)
			if tc.want > 0 {
				require.Contains(t, string(entries[0]), `"slug":"public-model"`)
				require.Contains(t, string(entries[0]), `"custom":"actual-target"`)
			} else {
				group.CodexModelsManifestConfig.Enabled = false
				require.Contains(t, openAIConfiguredCodexModelIDsForGroup([]Account{*account}, group), "public-model")
				configured := &OpenAIModelsResponse{Body: []byte(`{"models":[]}`)}
				require.NoError(t, s.MergeGroupConfiguredCodexModels(context.Background(), group, configured, ""))
				require.JSONEq(t, `{"models":[]}`, string(configured.Body), "appended configured aliases must still reject the actual retired target")
			}
			require.Equal(t, codexModelsManifestBodyETag(response.Body), response.ETag)
		})
	}
}
