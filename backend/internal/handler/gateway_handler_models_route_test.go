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
