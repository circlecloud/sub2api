package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSettingHandlerOpenAIModelListAccounts_UsesServiceAndReturnsCandidates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	modelListSvc := &openAIModelListServiceStub{candidates: []service.OpenAIModelListAccountCandidate{
		{ID: 1, Name: "Free One", Email: "one@example.com", PlanType: "free", Type: service.AccountTypeOAuth, Status: service.StatusActive},
	}}
	h := &SettingHandler{}
	h.SetOpenAIModelListService(modelListSvc)
	r := openAIModelListTestRouter(h)

	items := performOpenAIModelListAccountSearch(t, r, "free", "one")

	require.Equal(t, []int64{1}, openAIModelListAccountIDs(items))
	require.Equal(t, "free", modelListSvc.searchTier)
	require.Equal(t, "one", modelListSvc.searchQuery)
}

func TestSettingHandlerOpenAIModelListAccounts_RejectsInvalidTierBeforeService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	modelListSvc := &openAIModelListServiceStub{}
	h := &SettingHandler{}
	h.SetOpenAIModelListService(modelListSvc)
	r := openAIModelListTestRouter(h)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings/openai/model-lists/accounts?tier=bad", nil)
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.False(t, modelListSvc.searchCalled)
}

func TestSettingHandlerOpenAIModelListSync_UsesServiceAndReturnsOpenAISettingsDTO(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newSettingHandlerRepoStub(map[string]string{
		service.SettingKeyOpenAIFreeModelIDs: `["free-existing"]`,
		service.SettingKeyOpenAIPaidModelIDs: `["paid-existing"]`,
	})
	modelListSvc := &openAIModelListServiceStub{syncSettings: &service.OpenAIModelListSettings{
		FreeModelIDs: []string{"free-new"},
		PaidModelIDs: []string{"paid-existing"},
	}}
	h := &SettingHandler{settingService: service.NewSettingService(repo, &config.Config{})}
	h.SetOpenAIModelListService(modelListSvc)
	r := openAIModelListTestRouter(h)

	settings := performOpenAIModelListSync(t, r, "free", 51, http.StatusOK)

	require.Equal(t, "free", modelListSvc.syncTier)
	require.Equal(t, int64(51), modelListSvc.syncAccountID)
	require.Equal(t, []string{"free-new"}, settings.OpenAIFreeModelIDs)
	require.Equal(t, []string{"paid-existing"}, settings.OpenAIPaidModelIDs)
}

func TestSettingHandlerOpenAIModelListSync_RejectsInvalidRequestBeforeService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	modelListSvc := &openAIModelListServiceStub{}
	h := &SettingHandler{settingService: service.NewSettingService(newSettingHandlerRepoStub(nil), &config.Config{})}
	h.SetOpenAIModelListService(modelListSvc)
	r := openAIModelListTestRouter(h)

	_ = performOpenAIModelListSync(t, r, "free", 0, http.StatusBadRequest)

	require.False(t, modelListSvc.syncCalled)
}

func TestSettingHandlerOpenAIModelListSync_ServiceErrorPassesThrough(t *testing.T) {
	gin.SetMode(gin.TestMode)
	modelListSvc := &openAIModelListServiceStub{syncErr: errors.New("boom")}
	h := &SettingHandler{settingService: service.NewSettingService(newSettingHandlerRepoStub(nil), &config.Config{})}
	h.SetOpenAIModelListService(modelListSvc)
	r := openAIModelListTestRouter(h)

	_ = performOpenAIModelListSync(t, r, "paid", 61, http.StatusInternalServerError)

	require.True(t, modelListSvc.syncCalled)
}

type openAIModelListAccountCandidateDTO struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	PlanType string `json:"plan_type"`
	Type     string `json:"type"`
	Status   string `json:"status"`
}

type openAIModelListServiceStub struct {
	candidates   []service.OpenAIModelListAccountCandidate
	searchErr    error
	syncSettings *service.OpenAIModelListSettings
	syncErr      error

	searchCalled  bool
	searchTier    string
	searchQuery   string
	syncCalled    bool
	syncTier      string
	syncAccountID int64
}

func (s *openAIModelListServiceStub) SearchCandidates(_ context.Context, tier, q string) ([]service.OpenAIModelListAccountCandidate, error) {
	s.searchCalled = true
	s.searchTier = tier
	s.searchQuery = q
	if s.searchErr != nil {
		return nil, s.searchErr
	}
	return append([]service.OpenAIModelListAccountCandidate(nil), s.candidates...), nil
}

func (s *openAIModelListServiceStub) Sync(_ context.Context, tier string, accountID int64) (*service.OpenAIModelListSettings, error) {
	s.syncCalled = true
	s.syncTier = tier
	s.syncAccountID = accountID
	if s.syncErr != nil {
		return nil, s.syncErr
	}
	return s.syncSettings, nil
}

func openAIModelListTestRouter(h *SettingHandler) *gin.Engine {
	r := gin.New()
	r.GET("/api/v1/admin/settings/openai/model-lists/accounts", h.SearchOpenAIModelListAccounts)
	r.POST("/api/v1/admin/settings/openai/model-lists/sync", h.SyncOpenAIModelList)
	return r
}

func performOpenAIModelListAccountSearch(t *testing.T, router *gin.Engine, tier, q string) []openAIModelListAccountCandidateDTO {
	t.Helper()
	path := "/api/v1/admin/settings/openai/model-lists/accounts?tier=" + tier
	if q != "" {
		path += "&q=" + q
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)
	var items []openAIModelListAccountCandidateDTO
	require.NoError(t, json.Unmarshal(payloadBytes, &items))
	return items
}

func performOpenAIModelListSync(t *testing.T, router *gin.Engine, tier string, accountID int64, wantStatus int) dto.OpenAISettings {
	t.Helper()
	body, err := json.Marshal(map[string]any{"tier": tier, "account_id": accountID})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/settings/openai/model-lists/sync", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, wantStatus, rec.Code)
	if wantStatus != http.StatusOK {
		return dto.OpenAISettings{}
	}
	return decodeOpenAISettingsResponse(t, rec.Body.Bytes())
}

func openAIModelListAccountIDs(items []openAIModelListAccountCandidateDTO) []int64 {
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}
