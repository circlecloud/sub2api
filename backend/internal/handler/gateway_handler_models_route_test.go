package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func (r openAIHandlerAccountRepoStub) ListSchedulableByGroupID(ctx context.Context, groupID int64) ([]service.Account, error) {
	accounts, err := r.ListByGroup(ctx, groupID)
	if err != nil {
		return nil, err
	}
	out := make([]service.Account, 0, len(accounts))
	for _, account := range accounts {
		if account.IsSchedulable() {
			out = append(out, account)
		}
	}
	return out, nil
}

func newGatewayHandlerModelsTestService(accountRepo service.AccountRepository) *service.GatewayService {
	return newGatewayHandlerModelsTestServiceWithSettings(accountRepo, nil)
}

func newGatewayHandlerModelsTestServiceWithSettings(accountRepo service.AccountRepository, settingService *service.SettingService) *service.GatewayService {
	return newGatewayHandlerModelsTestServiceWithDeps(accountRepo, settingService, nil)
}

func newGatewayHandlerModelsTestServiceWithDeps(accountRepo service.AccountRepository, settingService *service.SettingService, channelService *service.ChannelService) *service.GatewayService {
	return service.NewGatewayService(
		accountRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		&config.Config{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		settingService,
		nil,
		channelService,
		nil,
		nil,
		nil,
	)
}

type gatewayModelsSettingRepoStub struct {
	values map[string]string
}

func newGatewayModelsSettingRepoStub() *gatewayModelsSettingRepoStub {
	return &gatewayModelsSettingRepoStub{values: map[string]string{}}
}

func (r *gatewayModelsSettingRepoStub) Get(ctx context.Context, key string) (*service.Setting, error) {
	value, ok := r.values[key]
	if !ok {
		return nil, service.ErrSettingNotFound
	}
	return &service.Setting{Key: key, Value: value}, nil
}

func (r *gatewayModelsSettingRepoStub) GetValue(ctx context.Context, key string) (string, error) {
	value, ok := r.values[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return value, nil
}

func (r *gatewayModelsSettingRepoStub) Set(ctx context.Context, key, value string) error {
	r.values[key] = value
	return nil
}

func (r *gatewayModelsSettingRepoStub) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := r.values[key]; ok {
			out[key] = value
		}
	}
	return out, nil
}

func (r *gatewayModelsSettingRepoStub) SetMultiple(ctx context.Context, settings map[string]string) error {
	for key, value := range settings {
		r.values[key] = value
	}
	return nil
}

func (r *gatewayModelsSettingRepoStub) GetAll(ctx context.Context) (map[string]string, error) {
	out := make(map[string]string, len(r.values))
	for key, value := range r.values {
		out[key] = value
	}
	return out, nil
}

func (r *gatewayModelsSettingRepoStub) Delete(ctx context.Context, key string) error {
	delete(r.values, key)
	return nil
}

type gatewayModelsChannelRepoStub struct {
	service.ChannelRepository
	channels       []service.Channel
	groupPlatforms map[int64]string
}

func (r *gatewayModelsChannelRepoStub) ListAll(ctx context.Context) ([]service.Channel, error) {
	out := make([]service.Channel, len(r.channels))
	copy(out, r.channels)
	return out, nil
}

func (r *gatewayModelsChannelRepoStub) GetGroupPlatforms(ctx context.Context, groupIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(groupIDs))
	for _, id := range groupIDs {
		if platform, ok := r.groupPlatforms[id]; ok {
			out[id] = platform
		}
	}
	return out, nil
}

func TestGatewayHandlerModels_GroupCatalogPreservesForcedPlatform(t *testing.T) {
	for _, grouped := range []bool{false, true} {
		t.Run(map[bool]string{false: "single", true: "grouped"}[grouped], func(t *testing.T) {
			f := newGroupModelsFixtureForTest()
			group := &f.groups.groups[0]
			group.CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
			group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"claude-sonnet-4.6"}}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{Group: group, GroupID: &group.ID})
			c.Set(string(middleware.ContextKeyForcePlatform), service.PlatformKiro)
			if grouped {
				c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: group}})
			}
			f.handler.Models(c)
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			require.Equal(t, []string{"claude-sonnet-4.6"}, ordinaryPinnedModelIDs(t, recorder))
			require.Contains(t, recorder.Body.String(), `"owned_by":"kiro"`)
			require.Empty(t, f.upstream.accountIDs())
		})
	}
}

func TestGatewayHandlerModels_GroupCatalogPreservesGrokCapabilities(t *testing.T) {
	f := newGroupModelsFixtureForTest()
	group := &f.groups.groups[0]
	group.Platform = service.PlatformGrok
	group.CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
	f.inventory.byGroup[group.ID][0].Platform = service.PlatformGrok
	f.inventory.byGroup[group.ID][0].Credentials["model_mapping"] = map[string]any{"grok-4.6": "grok-4.6"}
	catalog := assertGroupModelsCatalogForTest(t, f, []string{"grok-4.6"})
	var body gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(catalog.Body.Bytes(), &body))
	require.Len(t, body.Data, 1)
	require.Equal(t, "xai", body.Data[0].OwnedBy)
	require.True(t, body.Data[0].SupportsReasoningEffort)
	require.Equal(t, "high", body.Data[0].ReasoningEffort)
	require.Equal(t, []gatewayReasoningEffortOptionForTest{
		{Value: "low", Label: "Low"},
		{Value: "medium", Label: "Medium"},
		{Value: "high", Label: "High", Default: true},
		{Value: "xhigh", Label: "xHigh"},
	}, body.Data[0].ReasoningEfforts)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{Group: group, GroupID: &group.ID})
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: group}})
	f.handler.Models(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.JSONEq(t, catalog.Body.String(), recorder.Body.String())
	require.Equal(t, catalog.Header().Get("ETag"), recorder.Header().Get("ETag"))
	require.Empty(t, f.upstream.accountIDs())
}

func TestGatewayHandlerModels_KiroSingleGroupFallsBackToKiroDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(71000)
	kiroGroup := &service.Group{ID: groupID, Platform: service.PlatformKiro, Status: service.StatusActive}
	h := &GatewayHandler{gatewayService: newGatewayHandlerModelsTestService(openAIHandlerAccountRepoStub{})}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/models", nil)
	apiKey := &service.APIKey{ID: 1, GroupID: &groupID, Group: kiroGroup}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Object string `json:"object"`
		Data   []struct {
			ID          string `json:"id"`
			Object      string `json:"object"`
			Created     int64  `json:"created"`
			OwnedBy     string `json:"owned_by"`
			Type        string `json:"type"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "list", resp.Object)
	ids := make([]string, 0, len(resp.Data))
	for _, model := range resp.Data {
		ids = append(ids, model.ID)
		if model.ID == "claude-opus-4.7" {
			require.Equal(t, "model", model.Object)
			require.NotZero(t, model.Created)
			require.Equal(t, "kiro", model.OwnedBy)
			require.Equal(t, "model", model.Type)
			require.Equal(t, "claude-opus-4.7", model.DisplayName)
		}
	}
	require.Contains(t, ids, "claude-opus-4.7")
	require.Contains(t, ids, "claude-sonnet-4.6")
	require.NotContains(t, ids, "claude-opus-4-7-thinking")
}

func TestGatewayHandlerModels_ChannelRestrictedGroupIntersectsAccountInventory(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(71009)
	kiroGroup := &service.Group{ID: groupID, Platform: service.PlatformKiro, Status: service.StatusActive}
	channelSvc := service.NewChannelService(&gatewayModelsChannelRepoStub{
		channels: []service.Channel{
			{
				ID:                 9001,
				Name:               "restricted-channel",
				Status:             service.StatusActive,
				RestrictModels:     true,
				BillingModelSource: service.BillingModelSourceRequested,
				GroupIDs:           []int64{groupID},
				ModelPricing: []service.ChannelModelPricing{
					{Platform: service.PlatformKiro, Models: []string{"claude-opus-4.7", "claude-sonnet-4.6"}},
				},
			},
		},
		groupPlatforms: map[int64]string{groupID: service.PlatformKiro},
	}, nil, nil, nil, nil)
	accountRepo := openAIHandlerAccountRepoStub{accounts: []service.Account{
		{
			ID:          109,
			Platform:    service.PlatformKiro,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				"api_key": "kiro-test-key",
				"model_mapping": map[string]any{
					"claude-sonnet-4.6": "claude-sonnet-4.6",
					"claude-haiku-4.5":  "claude-haiku-4.5",
				},
			},
		},
	}}
	h := &GatewayHandler{gatewayService: newGatewayHandlerModelsTestServiceWithDeps(accountRepo, nil, channelSvc)}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/models", nil)
	apiKey := &service.APIKey{ID: 1, GroupID: &groupID, Group: kiroGroup}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	ids := make([]string, 0, len(resp.Data))
	for _, model := range resp.Data {
		ids = append(ids, model.ID)
	}
	require.Equal(t, []string{"claude-sonnet-4.6"}, ids)
}

func TestGatewayHandlerModels_ChannelRestrictedGroupDoesNotFallBackWithoutAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(71019)
	kiroGroup := &service.Group{ID: groupID, Platform: service.PlatformKiro, Status: service.StatusActive}
	channelSvc := service.NewChannelService(&gatewayModelsChannelRepoStub{
		channels: []service.Channel{
			{
				ID:                 9019,
				Name:               "restricted-empty-channel",
				Status:             service.StatusActive,
				RestrictModels:     true,
				BillingModelSource: service.BillingModelSourceRequested,
				GroupIDs:           []int64{groupID},
				ModelPricing: []service.ChannelModelPricing{
					{Platform: service.PlatformKiro, Models: []string{"channel-model-a"}},
				},
			},
		},
		groupPlatforms: map[int64]string{groupID: service.PlatformKiro},
	}, nil, nil, nil, nil)
	h := &GatewayHandler{gatewayService: newGatewayHandlerModelsTestServiceWithDeps(openAIHandlerAccountRepoStub{}, nil, channelSvc)}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/models", nil)
	apiKey := &service.APIKey{ID: 1, GroupID: &groupID, Group: kiroGroup}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Empty(t, resp.Data)
}

func TestGatewayHandlerModels_KiroUsesUpdatedConfiguredPaidModels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	ctx := context.Background()
	settingsRepo := newGatewayModelsSettingRepoStub()
	settingSvc := service.NewSettingService(settingsRepo, nil)
	writeKiroModels := func(paid []string) {
		require.NoError(t, settingSvc.UpdateKiroSettings(ctx, &service.KiroSystemSettings{
			CreditUSDRate:        0.04,
			DefaultRegion:        "us-east-1",
			FreeModelIDs:         []string{"free-config-model"},
			PaidModelIDs:         paid,
			DefaultContextWindow: 200000,
			ModelContextWindows:  map[string]int{},
		}))
	}
	writeKiroModels([]string{"paid-old-model"})

	groupID := int64(71010)
	kiroGroup := &service.Group{ID: groupID, Platform: service.PlatformKiro, Status: service.StatusActive}
	accountRepo := openAIHandlerAccountRepoStub{accounts: []service.Account{
		{
			ID:          101,
			Platform:    service.PlatformKiro,
			Status:      service.StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{groupID},
			Extra:       map[string]any{"kiro_subscription_title": "KIRO POWER"},
		},
	}}
	h := &GatewayHandler{gatewayService: newGatewayHandlerModelsTestServiceWithSettings(accountRepo, settingSvc)}

	requestModelIDs := func() []string {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/models", nil)
		apiKey := &service.APIKey{ID: 1, GroupID: &groupID, Group: kiroGroup}
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)

		h.Models(c)

		require.Equal(t, http.StatusOK, rec.Code)
		var resp struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		ids := make([]string, 0, len(resp.Data))
		for _, model := range resp.Data {
			ids = append(ids, model.ID)
		}
		return ids
	}

	require.Equal(t, []string{"paid-old-model", "free-config-model"}, requestModelIDs())

	writeKiroModels([]string{"paid-new-model"})

	require.Equal(t, []string{"paid-new-model", "free-config-model"}, requestModelIDs())
}

func TestGatewayHandlerModels_MergesBillingCandidateModelsWhenSelectedKeyRouteGroupsAreMissing(t *testing.T) {
	gin.SetMode(gin.TestMode)

	kiroGroupID := int64(71011)
	openAIGroupID := int64(71012)
	kiroGroup := &service.Group{ID: kiroGroupID, Platform: service.PlatformKiro, Status: service.StatusActive}
	openAIGroup := &service.Group{ID: openAIGroupID, Platform: service.PlatformOpenAI, Status: service.StatusActive}
	accountRepo := openAIHandlerAccountRepoStub{accounts: []service.Account{
		{
			ID:          11,
			Platform:    service.PlatformKiro,
			Status:      service.StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{kiroGroupID},
			Credentials: map[string]any{
				"model_mapping": map[string]any{"claude-opus-4.7": "claude-opus-4.7"},
			},
		},
		{
			ID:          12,
			Platform:    service.PlatformOpenAI,
			Status:      service.StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{openAIGroupID},
			Credentials: map[string]any{
				"model_mapping": map[string]any{"gpt-5.5": "gpt-5.5"},
			},
		},
	}}
	h := &GatewayHandler{gatewayService: newGatewayHandlerModelsTestService(accountRepo)}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/models", nil)
	apiKey := &service.APIKey{
		ID:      1,
		GroupID: &kiroGroupID,
		Group:   kiroGroup,
		GroupRoute: &service.APIKeyGroupRoute{
			GroupIDs: []int64{kiroGroupID, openAIGroupID},
			// This mirrors auth middleware after billing selection: selected API key copies
			// GroupRoute metadata, but not necessarily the full route Groups slice.
		},
	}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
		{Group: kiroGroup, SortOrder: 0},
		{Group: openAIGroup, SortOrder: 1},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	ids := make([]string, 0, len(resp.Data))
	for _, model := range resp.Data {
		ids = append(ids, model.ID)
	}
	require.Equal(t, []string{"claude-opus-4.7", "gpt-5.5"}, ids)
}

func TestGatewayHandlerModels_MergesBillingCandidateOpenAILoginImageDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)

	kiroGroupID := int64(71021)
	openAIGroupID := int64(71022)
	kiroGroup := &service.Group{ID: kiroGroupID, Platform: service.PlatformKiro, Status: service.StatusActive}
	openAIGroup := &service.Group{ID: openAIGroupID, Platform: service.PlatformOpenAI, Status: service.StatusActive}
	accountRepo := openAIHandlerAccountRepoStub{accounts: []service.Account{
		{
			ID:          21,
			Platform:    service.PlatformKiro,
			Status:      service.StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{kiroGroupID},
			Credentials: map[string]any{
				"model_mapping": map[string]any{"claude-opus-4.7": "claude-opus-4.7"},
			},
		},
		{
			ID:          22,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeWeb,
			Status:      service.StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{openAIGroupID},
		},
	}}
	h := &GatewayHandler{gatewayService: newGatewayHandlerModelsTestService(accountRepo)}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/models", nil)
	apiKey := &service.APIKey{ID: 1, GroupID: &kiroGroupID, Group: kiroGroup}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
		{Group: kiroGroup, SortOrder: 0},
		{Group: openAIGroup, SortOrder: 1},
	})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	ids := make([]string, 0, len(resp.Data))
	for _, model := range resp.Data {
		ids = append(ids, model.ID)
	}
	require.Contains(t, ids, "claude-opus-4.7")
	require.Contains(t, ids, "gpt-image-2")
	require.NotContains(t, ids, "gpt-5.5")
}

type failingModelInventoryRepo struct{ openAIHandlerAccountRepoStub }

func (failingModelInventoryRepo) ListSchedulableByGroupID(context.Context, int64) ([]service.Account, error) {
	return nil, errors.New("inventory storage unavailable")
}

func TestGatewayModelsPropagatesInventoryErrors(t *testing.T) {
	group := &service.Group{ID: 86001, Platform: service.PlatformOpenAI}
	for _, grouped := range []bool{false, true} {
		for _, codex := range []bool{false, true} {
			h := &GatewayHandler{gatewayService: newGatewayHandlerModelsTestService(failingModelInventoryRepo{})}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/models", nil)
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{Group: group, GroupID: &group.ID})
			if grouped {
				c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: group}})
			}
			if codex {
				h.CodexModels(c)
			} else {
				h.Models(c)
			}
			require.Equal(t, http.StatusInternalServerError, rec.Code, "grouped=%v codex=%v", grouped, codex)
		}
	}
}

func TestGatewayHandlerCodexModels_AuthorizedGroups(t *testing.T) {
	gin.SetMode(gin.TestMode)
	first := &service.Group{ID: 82001, Platform: service.PlatformOpenAI, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"gpt-5.4"}}}
	second := &service.Group{ID: 82002, Platform: service.PlatformKiro, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"claude-sonnet-4.6"}}}
	h := &GatewayHandler{gatewayService: newGatewayHandlerModelsTestService(openAIHandlerAccountRepoStub{})}
	for _, tc := range []struct {
		name       string
		authorized bool
		groups     []*service.APIKeyGroupSelection
		want       []string
	}{
		{"two groups", true, []*service.APIKeyGroupSelection{{Group: first}, {Group: second}, {Group: first}}, []string{"gpt-5.4", "claude-sonnet-4.6"}},
		{"only second authorized", true, []*service.APIKeyGroupSelection{{Group: second}}, []string{"claude-sonnet-4.6"}},
		{"empty candidates", true, []*service.APIKeyGroupSelection{}, []string{}},
		{"missing preview", false, nil, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := func(etag string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodGet, "/models?client_version=0.147.0", nil)
				c.Request.Header.Set("If-None-Match", etag)
				c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{Group: first, GroupID: &first.ID, GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{first, second}}})
				if tc.authorized {
					c.Set(string(middleware.ContextKeyBillingGroupCandidates), tc.groups)
				}
				h.CodexModels(c)
				return rec
			}
			firstResponse := request("")
			require.Equal(t, http.StatusOK, firstResponse.Code, firstResponse.Body.String())
			require.Equal(t, tc.want, codexHandlerManifestSlugs(t, firstResponse))
			require.NotEmpty(t, firstResponse.Header().Get("ETag"))
			again := request(firstResponse.Header().Get("ETag"))
			require.Equal(t, http.StatusNotModified, again.Code)
			require.Empty(t, again.Body.String())
		})
	}
}

func TestGatewayHandlerModels_AuthorizedGroupFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	first := &service.Group{ID: 81001, Platform: service.PlatformOpenAI, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"gpt-5.4"}}}
	second := &service.Group{ID: 81002, Platform: service.PlatformKiro, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"claude-sonnet-4.6"}}}
	for _, tc := range []struct {
		name       string
		candidates []*service.APIKeyGroupSelection
		want       []string
	}{
		{"per group defaults and allowlists", []*service.APIKeyGroupSelection{{Group: first}, {Group: second}, {Group: first}}, []string{"gpt-5.4", "claude-sonnet-4.6"}},
		{"only second authorized", []*service.APIKeyGroupSelection{{Group: second}}, []string{"claude-sonnet-4.6"}},
		{"empty authorized candidates", []*service.APIKeyGroupSelection{}, []string{}},
		{"invalid authorized candidates", []*service.APIKeyGroupSelection{nil, {}}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &GatewayHandler{gatewayService: newGatewayHandlerModelsTestService(openAIHandlerAccountRepoStub{})}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{Group: first, GroupID: &first.ID, GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{first, second}}})
			c.Set(string(middleware.ContextKeyBillingGroupCandidates), tc.candidates)
			h.Models(c)
			require.Equal(t, http.StatusOK, rec.Code)
			var body struct {
				Data []struct {
					ID string `json:"id"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			ids := make([]string, 0, len(body.Data))
			for _, model := range body.Data {
				ids = append(ids, model.ID)
			}
			require.Equal(t, tc.want, ids)
		})
	}
}

func TestGatewayHandlerModels_MergesRouteGroupModels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	kiroGroupID := int64(71001)
	openAIGroupID := int64(71002)
	kiroGroup := &service.Group{ID: kiroGroupID, Platform: service.PlatformKiro, Status: service.StatusActive}
	openAIGroup := &service.Group{ID: openAIGroupID, Platform: service.PlatformOpenAI, Status: service.StatusActive}
	accountRepo := openAIHandlerAccountRepoStub{accounts: []service.Account{
		{
			ID:          1,
			Platform:    service.PlatformKiro,
			Status:      service.StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{kiroGroupID},
			Credentials: map[string]any{
				"model_mapping": map[string]any{"claude-sonnet-4.6": "claude-sonnet-4.6"},
			},
		},
		{
			ID:          2,
			Platform:    service.PlatformOpenAI,
			Status:      service.StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{openAIGroupID},
			Credentials: map[string]any{
				"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4"},
			},
		},
	}}
	h := &GatewayHandler{gatewayService: newGatewayHandlerModelsTestService(accountRepo)}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/models", nil)
	apiKey := &service.APIKey{
		ID:      1,
		GroupID: &kiroGroupID,
		Group:   kiroGroup,
		GroupRoute: &service.APIKeyGroupRoute{
			GroupIDs: []int64{kiroGroupID, openAIGroupID},
			Groups:   []*service.Group{kiroGroup, openAIGroup},
		},
	}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: kiroGroup}, {Group: openAIGroup}})

	h.Models(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Object string `json:"object"`
		Data   []struct {
			ID          string `json:"id"`
			Object      string `json:"object"`
			Created     int64  `json:"created"`
			OwnedBy     string `json:"owned_by"`
			Type        string `json:"type"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "list", resp.Object)
	ids := make([]string, 0, len(resp.Data))
	for _, model := range resp.Data {
		ids = append(ids, model.ID)
		require.Equal(t, "model", model.Object)
		require.NotZero(t, model.Created)
		require.NotEmpty(t, model.OwnedBy)
		require.Equal(t, "model", model.Type)
		require.NotEmpty(t, model.DisplayName)
	}
	require.Equal(t, []string{"claude-sonnet-4.6", "gpt-5.4"}, ids)
}
