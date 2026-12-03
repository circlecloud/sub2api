package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func performOrdinaryPinnedModelsRequest(t *testing.T, codex *OpenAIGatewayHandler, group *service.Group, path, etag string) *httptest.ResponseRecorder {
	t.Helper()
	h := &GatewayHandler{openAIGatewayService: codex.gatewayService, maxAccountSwitches: 3}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, path, nil)
	c.Request.Header.Set("If-None-Match", etag)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{GroupID: &group.ID, Group: group})
	h.Models(c)
	return recorder
}

func ordinaryPinnedModelIDs(t *testing.T, recorder *httptest.ResponseRecorder) []string {
	t.Helper()
	var response gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.NotNil(t, response.Data, "an empty catalog must be an array, not null")
	return modelIDsForTest(response.Data)
}

type unavailableDiscoverySchedulerRepo struct {
	codexModelsFailoverAccountRepo
	err error
}

func (r unavailableDiscoverySchedulerRepo) ListSchedulableByPlatform(context.Context, string) ([]service.Account, error) {
	return nil, r.err
}

func TestModelsDiscoveryPreservesPinnedErrorsWhenSchedulerEmpty(t *testing.T) {
	for _, codex := range []bool{false, true} {
		for _, status := range []int{401, 403, 504} {
			account := newPinnedCodexAccount(2, service.StatusActive, true, false)
			repo := unavailableDiscoverySchedulerRepo{codexModelsFailoverAccountRepo: codexModelsFailoverAccountRepo{accounts: []service.Account{account}}}
			upstream := &codexModelsPinnedHTTPUpstream{statuses: map[int64]int{2: status}}
			svc := service.NewOpenAIGatewayService(repo, nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple}, nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, nil, nil, nil, nil)
			h := &OpenAIGatewayHandler{gatewayService: svc}
			group := &service.Group{ID: 84001, Platform: service.PlatformOpenAI, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{2}, FallbackToScheduler: true}}
			var rec *httptest.ResponseRecorder
			if codex {
				rec = performCodexModelsRequestForGroup(t, h, group, "")
			} else {
				rec = performOrdinaryPinnedModelsRequest(t, h, group, "/models", "")
			}
			require.GreaterOrEqual(t, rec.Code, 400, "codex=%v status=%d body=%s", codex, status, rec.Body.String())
			require.Contains(t, rec.Body.String(), "upstream error")
		}
	}
}

func TestModelsDiscoveryPreservesSchedulerStorageErrors(t *testing.T) {
	repo := unavailableDiscoverySchedulerRepo{err: errors.New("discovery repository unavailable")}
	svc := service.NewOpenAIGatewayService(repo, nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple}, nil, nil, nil, nil, nil, &codexModelsPinnedHTTPUpstream{}, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &OpenAIGatewayHandler{gatewayService: svc}
	group := &service.Group{ID: 84002, Platform: service.PlatformOpenAI, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{99}, FallbackToScheduler: true}}
	for _, codex := range []bool{false, true} {
		var rec *httptest.ResponseRecorder
		if codex {
			rec = performCodexModelsRequestForGroup(t, h, group, "")
		} else {
			rec = performOrdinaryPinnedModelsRequest(t, h, group, "/models", "")
		}
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.Contains(t, rec.Body.String(), `"error"`)
		if !codex {
			require.Contains(t, rec.Body.String(), `"type":"upstream_error"`)
		}
	}
}

func TestModelsDiscoveryAggregatesPinnedGroups(t *testing.T) {
	for _, codex := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "codex"}[codex], func(t *testing.T) {
			upstream := &codexModelsPinnedHTTPUpstream{bodies: map[int64]string{
				1: `{"data":[{"id":"shared","display_name":"first"},{"id":"first-only"},{"id":"hidden"}]}`,
				2: `{"data":[{"id":"shared","display_name":"second"},{"id":"second-only"}]}`,
			}}
			if codex {
				upstream.bodies = map[int64]string{
					1: `{"models":[{"slug":"shared","display_name":"first"},{"slug":"first-only"},{"slug":"hidden"}]}`,
					2: `{"models":[{"slug":"shared","display_name":"second"},{"slug":"second-only"}]}`,
				}
			}
			live := newPinnedCodexTestHandler([]service.Account{newPinnedCodexAccount(1, service.StatusActive, true, false), newPinnedCodexAccount(2, service.StatusActive, true, false)}, upstream, 3)
			h := &GatewayHandler{openAIGatewayService: live.gatewayService}
			first := &service.Group{ID: 85001, Platform: service.PlatformOpenAI, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"shared", "first-only"}}, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}}
			second := &service.Group{ID: 85002, Platform: service.PlatformOpenAI, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{2}}}
			candidates := []*service.APIKeyGroupSelection{{Group: first}, {Group: second}, {Group: first}}
			request := func(etag string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodGet, "/models?client_version=0.147.0", nil)
				c.Request.Header.Set("If-None-Match", etag)
				c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: first, GroupID: &first.ID})
				c.Set(string(middleware2.ContextKeyBillingGroupCandidates), candidates)
				if codex {
					h.CodexModels(c)
				} else {
					h.Models(c)
				}
				return rec
			}
			result := request("")
			require.Equal(t, http.StatusOK, result.Code, result.Body.String())
			var ids []string
			if codex {
				ids = codexHandlerManifestSlugs(t, result)
			} else {
				ids = ordinaryPinnedModelIDs(t, result)
			}
			require.Equal(t, []string{"shared", "first-only", "second-only"}, ids)
			require.Contains(t, result.Body.String(), `"display_name":"first"`)
			require.NotContains(t, result.Body.String(), `"display_name":"second"`)
			again := request(result.Header().Get("ETag"))
			require.Equal(t, http.StatusNotModified, again.Code)
			require.Empty(t, again.Body.String())

			candidates = []*service.APIKeyGroupSelection{{Group: first}}
			firstOnly := request("")
			require.Equal(t, http.StatusOK, firstOnly.Code)
			require.NotEmpty(t, firstOnly.Header().Get("ETag"))
			candidates = []*service.APIKeyGroupSelection{{Group: first}, {Group: second}}
			withFirstETag := request(firstOnly.Header().Get("ETag"))
			require.Equal(t, http.StatusOK, withFirstETag.Code, "a single-group ETag must not validate the union")
			require.JSONEq(t, result.Body.String(), withFirstETag.Body.String())
			require.Equal(t, result.Header().Get("ETag"), withFirstETag.Header().Get("ETag"))

			second.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"shared"}}
			changedSecond := request(result.Header().Get("ETag"))
			require.Equal(t, http.StatusOK, changedSecond.Code, "a change to the second group's visible models must invalidate the union")
			require.NotEqual(t, result.Header().Get("ETag"), changedSecond.Header().Get("ETag"))
			if codex {
				require.Equal(t, []string{"shared", "first-only"}, codexHandlerManifestSlugs(t, changedSecond))
			} else {
				require.Equal(t, []string{"shared", "first-only"}, ordinaryPinnedModelIDs(t, changedSecond))
			}

			// Generated provider metadata must be the same alone and next to a live OpenAI group.
			h.gatewayService = newGatewayHandlerModelsTestService(openAIHandlerAccountRepoStub{})
			second.Platform = service.PlatformKiro
			second.CodexModelsManifestConfig.Enabled = false
			second.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"claude-sonnet-4.6"}}
			candidates = []*service.APIKeyGroupSelection{{Group: second}}
			generatedOnly := request("")
			require.Equal(t, http.StatusOK, generatedOnly.Code, generatedOnly.Body.String())
			candidates = []*service.APIKeyGroupSelection{{Group: first}, {Group: second}}
			mixed := request(changedSecond.Header().Get("ETag"))
			require.Equal(t, http.StatusOK, mixed.Code, mixed.Body.String())
			decodeEntries := func(rec *httptest.ResponseRecorder) []map[string]any {
				var envelope struct {
					Data   []map[string]any `json:"data"`
					Models []map[string]any `json:"models"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
				if codex {
					return envelope.Models
				}
				return envelope.Data
			}
			generatedEntries, mixedEntries := decodeEntries(generatedOnly), decodeEntries(mixed)
			require.Len(t, generatedEntries, 1)
			require.Len(t, mixedEntries, 3)
			require.Equal(t, generatedEntries[0], mixedEntries[2])
			require.Equal(t, "first", mixedEntries[0]["display_name"])
		})
	}
}

func TestCodexModelsScheduledChannelPolicy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	group := &service.Group{ID: 86101, Platform: service.PlatformOpenAI}
	account := newPinnedCodexAccount(1, service.StatusActive, true, false)
	upstream := &codexModelsPinnedHTTPUpstream{bodies: map[int64]string{
		1: `{"models":[{"slug":"gpt-5.4","custom":"upstream-metadata"},{"slug":"gpt-5.4-mini"}]}`,
	}}
	channels := service.NewChannelService(&gatewayModelsChannelRepoStub{
		channels: []service.Channel{{
			ID: 1, Status: service.StatusActive, GroupIDs: []int64{group.ID},
			RestrictModels: true, BillingModelSource: service.BillingModelSourceRequested,
			ModelMapping: map[string]map[string]string{service.PlatformOpenAI: {"channel-alias": "gpt-5.4"}},
			ModelPricing: []service.ChannelModelPricing{{Platform: service.PlatformOpenAI, Models: []string{"channel-alias"}}},
		}},
		groupPlatforms: map[int64]string{group.ID: service.PlatformOpenAI},
	}, nil, nil, nil, nil)
	svc := service.NewOpenAIGatewayService(
		codexModelsFailoverAccountRepo{accounts: []service.Account{account}},
		nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple},
		nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, channels,
	)
	h := &OpenAIGatewayHandler{gatewayService: svc}
	first := performCodexModelsRequestForGroup(t, h, group, "")
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	require.Equal(t, []string{"channel-alias"}, codexHandlerManifestSlugs(t, first))
	require.Contains(t, first.Body.String(), `"custom":"upstream-metadata"`)
	require.Equal(t, []int64{1}, upstream.accountIDs())
	etag := first.Header().Get("ETag")
	require.Equal(t, service.CodexModelsManifestETag(first.Body.Bytes()), etag)
	again := performCodexModelsRequestForGroup(t, h, group, etag)
	require.Equal(t, http.StatusNotModified, again.Code)
	require.Empty(t, again.Body.String())
}

func TestCodexModelsFinalETagFollowsKeyAllowlist(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := &codexModelsPinnedHTTPUpstream{bodies: map[int64]string{
		1: `{"models":[{"slug":"alpha"},{"slug":"private"}]}`,
		2: `{"models":[{"slug":"beta"},{"slug":"private"}]}`,
	}}
	live := newPinnedCodexTestHandler([]service.Account{
		newPinnedCodexAccount(1, service.StatusActive, true, false),
		newPinnedCodexAccount(2, service.StatusActive, true, false),
	}, upstream, 3)
	gateway := &GatewayHandler{openAIGatewayService: live.gatewayService}
	first := &service.Group{ID: 86111, Platform: service.PlatformOpenAI,
		CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}}
	second := &service.Group{ID: 86112, Platform: service.PlatformOpenAI,
		CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{2}}}

	for _, tc := range []struct {
		name    string
		groups  []*service.APIKeyGroupSelection
		allowed []string
	}{
		{name: "direct", allowed: []string{"alpha"}},
		{name: "single_preview", groups: []*service.APIKeyGroupSelection{{Group: first}}, allowed: []string{"alpha"}},
		{name: "ordered", groups: []*service.APIKeyGroupSelection{{Group: second}, {Group: first}}, allowed: []string{"beta", "alpha"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := func(keyID int64, allowlist *service.APIKeyModelAllowlist, etag string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodGet, "/v1/models?client_version=0.147.0", nil)
				c.Request.Header.Set("If-None-Match", etag)
				key := &service.APIKey{ID: keyID, Group: first, GroupID: &first.ID, ModelAllowlist: allowlist}
				if len(tc.groups) > 1 {
					key.GroupRoute = &service.APIKeyGroupRoute{GroupIDs: []int64{second.ID, first.ID}}
					key.Group, key.GroupID = second, &second.ID
				}
				c.Set(string(middleware2.ContextKeyAPIKey), key)
				if tc.groups == nil {
					live.CodexModels(c)
				} else {
					c.Set(string(middleware2.ContextKeyBillingGroupCandidates), tc.groups)
					gateway.CodexModels(c)
				}
				return rec
			}
			full := request(1, nil, "")
			require.Equal(t, http.StatusOK, full.Code, full.Body.String())
			allowlist := &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"alpha", "beta"}}
			filtered := request(2, allowlist, full.Header().Get("ETag"))
			require.Equal(t, http.StatusOK, filtered.Code, filtered.Body.String())
			require.Equal(t, tc.allowed, codexHandlerManifestSlugs(t, filtered))
			etag := filtered.Header().Get("ETag")
			require.Equal(t, service.CodexModelsManifestETag(filtered.Body.Bytes()), etag)
			require.NotEqual(t, full.Header().Get("ETag"), etag)
			again := request(2, allowlist, etag)
			require.Equal(t, http.StatusNotModified, again.Code)
			require.Empty(t, again.Body.String())
			require.Equal(t, etag, again.Header().Get("ETag"))
			different := request(3, &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"private"}}, etag)
			require.Equal(t, http.StatusOK, different.Code, different.Body.String())
			require.Equal(t, []string{"private"}, codexHandlerManifestSlugs(t, different))
		})
	}
}

func TestModelsDiscoveryChannelRestrictionsPreserveAuthorizedGroup(t *testing.T) {
	for _, codex := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "codex"}[codex], func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			accounts := []service.Account{
				newPinnedCodexAccount(1, service.StatusActive, true, false),
				newPinnedCodexAccount(2, service.StatusActive, true, false),
			}
			upstream := &codexModelsPinnedHTTPUpstream{bodies: map[int64]string{
				1: `{"data":[{"id":"gpt-5.4","custom":"first-denied"},{"id":"gpt-5.4-mini","custom":"first-denied"}]}`,
				2: `{"data":[{"id":"gpt-5.4-mini","custom":"second-allowed"},{"id":"gpt-5.4","custom":"second-denied"}]}`,
			}}
			if codex {
				upstream.bodies = map[int64]string{
					1: `{"models":[{"slug":"gpt-5.4","custom":"first-denied"},{"slug":"gpt-5.4-mini","custom":"first-denied"}]}`,
					2: `{"models":[{"slug":"gpt-5.4-mini","custom":"second-allowed"},{"slug":"gpt-5.4","custom":"second-denied"}]}`,
				}
			}
			first := &service.Group{ID: 86001, Platform: service.PlatformOpenAI, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}}
			second := &service.Group{ID: 86002, Platform: service.PlatformOpenAI, CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{2}}}
			channels := service.NewChannelService(&gatewayModelsChannelRepoStub{
				channels: []service.Channel{
					{ID: 1, Status: service.StatusActive, GroupIDs: []int64{first.ID}, RestrictModels: true, BillingModelSource: service.BillingModelSourceRequested,
						ModelPricing: []service.ChannelModelPricing{{Platform: service.PlatformOpenAI, Models: []string{"not-in-upstream"}}}},
					{ID: 2, Status: service.StatusActive, GroupIDs: []int64{second.ID}, RestrictModels: true, BillingModelSource: service.BillingModelSourceRequested,
						ModelPricing: []service.ChannelModelPricing{{Platform: service.PlatformOpenAI, Models: []string{"gpt-5.4-mini"}}}},
				},
				groupPlatforms: map[int64]string{first.ID: service.PlatformOpenAI, second.ID: service.PlatformOpenAI},
			}, nil, nil, nil, nil)
			svc := service.NewOpenAIGatewayService(
				codexModelsFailoverAccountRepo{accounts: accounts},
				nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple},
				nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, channels,
			)
			h := &GatewayHandler{openAIGatewayService: svc}
			request := func(groups []*service.Group, allowlist *service.APIKeyModelAllowlist, etag string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodGet, "/v1/models?client_version=0.147.0", nil)
				c.Request.Header.Set("If-None-Match", etag)
				c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: first, GroupID: &first.ID, ModelAllowlist: allowlist})
				candidates := make([]*service.APIKeyGroupSelection, 0, len(groups))
				for _, group := range groups {
					candidates = append(candidates, &service.APIKeyGroupSelection{Group: group})
				}
				c.Set(string(middleware2.ContextKeyBillingGroupCandidates), candidates)
				if codex {
					h.CodexModels(c)
				} else {
					h.Models(c)
				}
				return rec
			}
			modelIDs := func(rec *httptest.ResponseRecorder) []string {
				if codex {
					return codexHandlerManifestSlugs(t, rec)
				}
				return ordinaryPinnedModelIDs(t, rec)
			}
			empty := request([]*service.Group{first}, nil, "")
			require.Equal(t, http.StatusOK, empty.Code, empty.Body.String())
			require.Empty(t, modelIDs(empty), "a channel-restricted empty catalog must not fall back or add priced models")
			groups := []*service.Group{first, second}
			union := request(groups, nil, empty.Header().Get("ETag"))
			require.Equal(t, http.StatusOK, union.Code, union.Body.String())
			require.Equal(t, []string{"gpt-5.4-mini"}, modelIDs(union))
			require.Contains(t, union.Body.String(), `"custom":"second-allowed"`)
			require.NotContains(t, union.Body.String(), "first-denied")
			require.NotContains(t, union.Body.String(), "second-denied")
			require.NotEqual(t, empty.Header().Get("ETag"), union.Header().Get("ETag"))
			again := request(groups, nil, union.Header().Get("ETag"))
			require.Equal(t, http.StatusNotModified, again.Code)
			require.Empty(t, again.Body.String())
			keyAllowlist := &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"gpt-5.4"}}
			keyFiltered := request(groups, keyAllowlist, union.Header().Get("ETag"))
			require.Equal(t, http.StatusOK, keyFiltered.Code, keyFiltered.Body.String())
			require.Empty(t, modelIDs(keyFiltered))
			require.NotEqual(t, union.Header().Get("ETag"), keyFiltered.Header().Get("ETag"))
			require.Equal(t, http.StatusNotModified, request(groups, keyAllowlist, keyFiltered.Header().Get("ETag")).Code)
			require.Equal(t, []int64{1, 2}, upstream.accountIDs(), "group and key projections must share the raw upstream cache")
		})
	}
}

func TestMergeModelDiscoveryResponsesPreservesGroupMetadata(t *testing.T) {
	bodies := [][]byte{
		[]byte(`{"models":[{"slug":"shared","display_name":"first","input_modalities":["text"]},{"slug":"one"}],"version":"v1"}`),
		[]byte(`{"models":[{"slug":"shared","display_name":"second","input_modalities":["text","image"]},{"slug":"two","display_name":"second-only"}]}`),
	}
	response, err := mergeModelDiscoveryResponses(bodies, true, "")
	require.NoError(t, err)
	var body struct {
		Models []struct {
			Slug        string   `json:"slug"`
			DisplayName string   `json:"display_name"`
			Modalities  []string `json:"input_modalities"`
		} `json:"models"`
		Version string `json:"version"`
	}
	require.NoError(t, json.Unmarshal(response.Body, &body))
	require.Equal(t, "v1", body.Version)
	require.Len(t, body.Models, 3)
	require.Equal(t, "shared", body.Models[0].Slug)
	require.Equal(t, "first", body.Models[0].DisplayName)
	require.Equal(t, []string{"text"}, body.Models[0].Modalities)
	require.Equal(t, "one", body.Models[1].Slug)
	require.Equal(t, "two", body.Models[2].Slug)
	require.Equal(t, "second-only", body.Models[2].DisplayName)
	again, err := mergeModelDiscoveryResponses(bodies, true, response.ETag)
	require.NoError(t, err)
	require.True(t, again.NotModified)
	require.Equal(t, response.Body, again.Body)
}

func TestOrdinaryPinnedModelsUsesSelectedAccountsAndFinalETag(t *testing.T) {
	accounts := []service.Account{
		newPinnedCodexAccount(1, service.StatusActive, true, false),
		newPinnedCodexAccount(2, service.StatusActive, true, true),
		newPinnedCodexAccount(3, service.StatusActive, true, false),
	}
	upstream := &codexModelsPinnedHTTPUpstream{bodies: map[int64]string{
		1: `{"data":[{"id":"unselected"}]}`,
		2: `{"data":[{"id":"special-model","owned_by":"first","created":123},{"id":"gpt-image-1"}]}`,
		3: `{"data":[{"id":"special-model","owned_by":"second"},{"id":"text-embedding-3-large"}]}`,
	}}
	h := newPinnedCodexTestHandler(accounts, upstream, 3)
	group := &service.Group{ID: 91, Platform: service.PlatformOpenAI,
		CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{2, 3}}}
	first := performOrdinaryPinnedModelsRequest(t, h, group, "/v1/models", "")
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	require.Equal(t, []string{"special-model", "gpt-image-1", "text-embedding-3-large"}, ordinaryPinnedModelIDs(t, first))
	var response gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &response))
	require.Equal(t, "model", response.Data[0].Object)
	require.Equal(t, "first", response.Data[0].OwnedBy)
	require.EqualValues(t, 123, response.Data[0].Created)
	require.Equal(t, []int64{2, 3}, upstream.accountIDs())
	alias := performOrdinaryPinnedModelsRequest(t, h, group, "/models", first.Header().Get("ETag"))
	require.Equal(t, http.StatusNotModified, alias.Code)
	require.Empty(t, alias.Body.String())
	require.Equal(t, []int64{2, 3}, upstream.accountIDs(), "fresh requests must not hit upstream")

	otherGroup := *group
	otherGroup.ID++
	otherGroup.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"text-embedding-3-large", "special-model"}}
	filtered := performOrdinaryPinnedModelsRequest(t, h, &otherGroup, "/v1/models", first.Header().Get("ETag"))
	require.Equal(t, http.StatusOK, filtered.Code)
	require.Equal(t, []string{"text-embedding-3-large", "special-model"}, ordinaryPinnedModelIDs(t, filtered))
	require.NotEqual(t, first.Header().Get("ETag"), filtered.Header().Get("ETag"))
	again := performOrdinaryPinnedModelsRequest(t, h, group, "/v1/models", "")
	require.Equal(t, first.Body.String(), again.Body.String(), "group filters must not modify account cache")
	require.Equal(t, []int64{2, 3}, upstream.accountIDs())
}

func TestOrdinaryPinnedModelsFailureAndEmptyPolicies(t *testing.T) {
	for _, tc := range []struct {
		name       string
		accountIDs []int64
		bodies     map[int64]string
		statuses   map[int64]int
		fallback   bool
		selected   []string
		wantStatus int
		wantIDs    []string
	}{
		{name: "partial failure", accountIDs: []int64{2, 3}, bodies: map[int64]string{2: `{"data":[{"id":"ok"}]}`}, statuses: map[int64]int{3: 503}, wantStatus: 200, wantIDs: []string{"ok"}},
		{name: "all failed", accountIDs: []int64{2, 3}, statuses: map[int64]int{2: 429, 3: 504}, wantStatus: 502},
		{name: "missing members", accountIDs: []int64{99}, wantStatus: 200, wantIDs: defaultModelIDsForPlatform(service.PlatformOpenAI)},
		{name: "empty config", wantStatus: 200, wantIDs: defaultModelIDsForPlatform(service.PlatformOpenAI)},
		{name: "fallback from missing members", accountIDs: []int64{99}, fallback: true, wantStatus: 200, wantIDs: []string{"from-scheduler"}},
		{name: "fallback from failure", accountIDs: []int64{2}, statuses: map[int64]int{2: 503}, fallback: true, wantStatus: 200, wantIDs: []string{"from-scheduler"}},
		{name: "valid empty", accountIDs: []int64{2}, bodies: map[int64]string{2: `{"data":[]}`}, fallback: true, wantStatus: 200},
		{name: "filtered empty", accountIDs: []int64{2}, bodies: map[int64]string{2: `{"data":[{"id":"ok"}]}`}, selected: []string{"absent"}, fallback: true, wantStatus: 200},
		{name: "invalid envelope", accountIDs: []int64{2}, bodies: map[int64]string{2: `{"error":"denied"}`}, wantStatus: 502},
		{name: "null data", accountIDs: []int64{2}, bodies: map[int64]string{2: `{"data":null}`}, wantStatus: 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accounts := []service.Account{
				newPinnedCodexAccount(1, service.StatusActive, true, false),
				newPinnedCodexAccount(2, service.StatusActive, true, false),
				newPinnedCodexAccount(3, service.StatusActive, true, false),
			}
			bodies := map[int64]string{1: `{"data":[{"id":"from-scheduler"}]}`}
			for id, body := range tc.bodies {
				bodies[id] = body
			}
			upstream := &codexModelsPinnedHTTPUpstream{bodies: bodies, statuses: tc.statuses}
			h := newPinnedCodexTestHandler(accounts, upstream, 3)
			group := &service.Group{ID: 92, Platform: service.PlatformOpenAI,
				ModelAllowlist:            service.GroupModelAllowlist{Enabled: len(tc.selected) > 0, Models: tc.selected},
				CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: tc.accountIDs, FallbackToScheduler: tc.fallback}}
			recorder := performOrdinaryPinnedModelsRequest(t, h, group, "/v1/models", "")
			require.Equal(t, tc.wantStatus, recorder.Code, recorder.Body.String())
			if tc.wantStatus == 200 {
				require.Equal(t, len(tc.wantIDs), len(ordinaryPinnedModelIDs(t, recorder)))
				if len(tc.wantIDs) > 0 {
					require.Equal(t, tc.wantIDs, ordinaryPinnedModelIDs(t, recorder))
				} else {
					require.NotContains(t, upstream.accountIDs(), int64(1), "empty success must not trigger fallback")
				}
			}
		})
	}
}

func TestOrdinaryPinnedModelsSkipsPersistentlyUnavailableAccounts(t *testing.T) {
	accounts := []service.Account{
		newPinnedCodexAccount(1, service.StatusActive, true, true),
		newPinnedCodexAccount(2, service.StatusActive, false, false),
		newPinnedCodexAccount(3, service.StatusDisabled, true, false),
		newPinnedCodexAccount(4, service.StatusActive, true, false),
	}
	expired := time.Now().Add(-time.Hour)
	accounts[3].ExpiresAt = &expired
	accounts[3].AutoPauseOnExpired = true
	overloaded := time.Now().Add(time.Hour)
	accounts[0].OverloadUntil = &overloaded
	accounts[0].TempUnschedulableUntil = &overloaded
	upstream := &codexModelsPinnedHTTPUpstream{bodies: map[int64]string{1: `{"data":[{"id":"available"}]}`}}
	h := newPinnedCodexTestHandler(accounts, upstream, 3)
	group := &service.Group{ID: 93, Platform: service.PlatformOpenAI,
		CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1, 2, 3, 4, 99}}}
	recorder := performOrdinaryPinnedModelsRequest(t, h, group, "/v1/models", "")
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Equal(t, []int64{1}, upstream.accountIDs())
}

func TestPinnedModelsAllowlistExpandsWildcardsForBothRepresentations(t *testing.T) {
	for _, codex := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "codex"}[codex], func(t *testing.T) {
			accounts := []service.Account{newPinnedCodexAccount(1, service.StatusActive, true, false)}
			accounts[0].Credentials["model_mapping"] = map[string]any{
				"public-a": "gpt-5.5", "public-b": "gpt-5.5", "blocked": "gpt-5.5",
			}
			body := `{"data":[{"id":"gpt-5.5","owned_by":"provider"}]}`
			if codex {
				body = `{"models":[{"slug":"gpt-5.5","context_window":424242}]}`
			}
			upstream := &codexModelsPinnedHTTPUpstream{bodies: map[int64]string{1: body}}
			h := newPinnedCodexTestHandler(accounts, upstream, 3)
			group := &service.Group{ID: 95, Platform: service.PlatformOpenAI,
				ModelAllowlist:            service.GroupModelAllowlist{Enabled: true, Models: []string{"public-b", "public-*"}},
				CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}}
			if codex {
				recorder := performPinnedCodexModelsRequest(t, h, group, "")
				require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
				require.Equal(t, []string{"public-b", "public-a"}, codexHandlerManifestSlugs(t, recorder))
				require.Contains(t, recorder.Body.String(), `"context_window":424242`)
			} else {
				recorder := performOrdinaryPinnedModelsRequest(t, h, group, "/v1/models", "")
				require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
				require.Equal(t, []string{"public-b", "public-a"}, ordinaryPinnedModelIDs(t, recorder))
				require.Contains(t, recorder.Body.String(), `"owned_by":"provider"`)
			}
		})
	}
}

func TestOrdinaryGroupModels_FinalKeyETagAndRetrieve(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		for _, grouped := range []bool{false, true} {
			t.Run(map[bool]string{false: "local", true: "discovery"}[enabled]+map[bool]string{false: "/single", true: "/multi"}[grouped], func(t *testing.T) {
				f := newGroupModelsFixtureForTest()
				group := &f.groups.groups[0]
				group.CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: enabled, AccountIDs: []int64{1}}
				f.upstream.bodies[1] = `{"data":[{"id":"private-upstream-a","custom":"first-a"},{"id":"private-upstream-b","owned_by":"provider","created":321,"capabilities":{"vision":true},"custom":"first-b"}]}`
				second := &service.Group{ID: 72, Platform: service.PlatformOpenAI}
				f.inventory.byGroup[second.ID] = []service.Account{{
					ID: 2, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
					Status: service.StatusActive, Schedulable: true, GroupIDs: []int64{second.ID},
					Credentials: map[string]any{"model_mapping": map[string]any{"public-b": "second-b", "public-c": "second-c"}},
				}}
				request := func(allowlist *service.APIKeyModelAllowlist, etag, modelID string) *httptest.ResponseRecorder {
					recorder := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(recorder)
					c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
					c.Request.Header.Set("If-None-Match", etag)
					if modelID != "" {
						c.Params = gin.Params{{Key: "model", Value: modelID}}
					}
					c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group, GroupID: &group.ID, ModelAllowlist: allowlist})
					if grouped {
						c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: group}, {Group: second}, {Group: group}})
					}
					f.handler.Models(c)
					if enabled {
						selected, ok := c.Get(opsAccountIDKey)
						require.True(t, ok)
						require.Equal(t, int64(1), selected)
					}
					return recorder
				}
				unrestricted := request(nil, "", "")
				require.Equal(t, http.StatusOK, unrestricted.Code, unrestricted.Body.String())
				wantFull, wantFiltered := []string{"public-a", "public-b"}, []string{"public-b"}
				if grouped {
					wantFull, wantFiltered = append(wantFull, "public-c"), append(wantFiltered, "public-c")
				}
				require.Equal(t, wantFull, ordinaryPinnedModelIDs(t, unrestricted))
				allowlist := &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"public-c", "public-b"}}
				filtered := request(allowlist, unrestricted.Header().Get("ETag"), "")
				require.Equal(t, http.StatusOK, filtered.Code, filtered.Body.String())
				require.Equal(t, wantFiltered, ordinaryPinnedModelIDs(t, filtered))
				etag := filtered.Header().Get("ETag")
				require.Equal(t, service.CodexModelsManifestETag(filtered.Body.Bytes()), etag)
				require.NotEqual(t, unrestricted.Header().Get("ETag"), etag)
				again := request(allowlist, strings.TrimPrefix(etag, "W/"), "")
				require.Equal(t, http.StatusNotModified, again.Code)
				require.Empty(t, again.Body.String())
				require.Equal(t, etag, again.Header().Get("ETag"))

				var catalog struct {
					Data []json.RawMessage `json:"data"`
				}
				require.NoError(t, json.Unmarshal(filtered.Body.Bytes(), &catalog))
				retrieved := request(allowlist, etag, "public-b")
				require.Equal(t, http.StatusOK, retrieved.Code, retrieved.Body.String())
				require.JSONEq(t, string(catalog.Data[0]), retrieved.Body.String())
				require.Empty(t, retrieved.Header().Get("ETag"))
				require.Equal(t, http.StatusNotFound, request(allowlist, etag, "public-a").Code)
				if enabled {
					require.Contains(t, filtered.Body.String(), `"custom":"first-b"`)
					require.Contains(t, filtered.Body.String(), `"owned_by":"provider"`)
					require.Contains(t, filtered.Body.String(), `"created":321`)
					require.Contains(t, filtered.Body.String(), `"capabilities":{"vision":true}`)
					require.Equal(t, []int64{1}, f.upstream.accountIDs())
				} else {
					require.Empty(t, f.upstream.accountIDs())
				}
			})
		}
	}
}

func TestPinnedModelsMappingFollowsUpstreamDiscoveryForBothRepresentations(t *testing.T) {
	for _, codex := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "codex"}[codex], func(t *testing.T) {
			accounts := []service.Account{
				newPinnedCodexAccount(1, service.StatusActive, true, false),
				newPinnedCodexAccount(2, service.StatusActive, true, false),
			}
			accounts[0].Credentials["model_mapping"] = map[string]any{"unselected-alias": "gpt-5.5"}
			accounts[1].Credentials["model_mapping"] = map[string]any{
				"public-alias": "gpt-5.5", "missing-alias": "missing-upstream", "custom-*": "gpt-5.5",
			}
			body := `{"data":[{"id":"gpt-5.5","owned_by":"provider","created":123},{"id":"unmapped-upstream"}]}`
			if codex {
				body = `{"models":[{"slug":"gpt-5.5","context_window":424242},{"slug":"unmapped-upstream"}]}`
			}
			upstream := &codexModelsPinnedHTTPUpstream{bodies: map[int64]string{2: body}}
			h := newPinnedCodexTestHandler(accounts, upstream, 3)
			group := &service.Group{ID: 94, Platform: service.PlatformOpenAI,
				ModelAllowlist:            service.GroupModelAllowlist{Enabled: true, Models: []string{"custom-concrete", "public-alias", "unselected-alias", "missing-alias"}},
				CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{2}}}
			var recorder *httptest.ResponseRecorder
			if codex {
				recorder = performPinnedCodexModelsRequest(t, h, group, "")
			} else {
				recorder = performOrdinaryPinnedModelsRequest(t, h, group, "/v1/models", "")
			}
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			require.Equal(t, []int64{2}, upstream.accountIDs(), "mappings must not bypass pinned discovery")
			if codex {
				require.Equal(t, []string{"custom-concrete", "public-alias"}, codexHandlerManifestSlugs(t, recorder))
				require.Contains(t, recorder.Body.String(), `"context_window":424242`)
			} else {
				require.Equal(t, []string{"custom-concrete", "public-alias"}, ordinaryPinnedModelIDs(t, recorder))
				require.Contains(t, recorder.Body.String(), `"owned_by":"provider"`)
			}
		})
	}
}
