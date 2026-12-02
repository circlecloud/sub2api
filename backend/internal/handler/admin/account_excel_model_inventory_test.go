package admin

import (
	"context"
	"encoding/json"
	"io"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type excelCatalogAdmin struct {
	*batchAvailableModelsAdminService
	accounts map[int64]*service.Account
	reads    map[int64]int
}

func (s *excelCatalogAdmin) GetAccount(_ context.Context, id int64) (*service.Account, error) {
	s.reads[id]++
	if a := s.accounts[id]; a != nil {
		return a, nil
	}
	return nil, service.ErrAccountNotFound
}

type excelCatalogSettings struct {
	service.SettingRepository
	values map[string]string
}

func (s *excelCatalogSettings) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	return s.values, nil
}

type excelDiscoveryHandlerRepo struct {
	service.AccountRepository
	parent *service.Account
}

func (r *excelDiscoveryHandlerRepo) GetByID(context.Context, int64) (*service.Account, error) {
	return r.parent, nil
}

type excelDiscoveryHandlerHTTP struct {
	service.HTTPUpstream
	t     *testing.T
	calls int
	body  string
}

func (u *excelDiscoveryHandlerHTTP) Do(req *http.Request, proxy string, id int64, _ int) (*http.Response, error) {
	u.calls++
	require.Equal(u.t, "GET", req.Method)
	require.Equal(u.t, "https://bps.openai.com/basispoints/api/responses/access?include_models=true", req.URL.String())
	require.Equal(u.t, "Bearer parent-token", req.Header.Get("Authorization"))
	require.Equal(u.t, int64(1), id)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(u.body))}, nil
}

func TestAccountHandlerExcelExplicitSyncUsesBPS(t *testing.T) {
	parentID := int64(1)
	parent := &service.Account{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb, Status: "inactive", Credentials: map[string]any{"client_id": openai.ExcelWebOAuthClientID, "access_token": "parent-token", "chatgpt_account_id": "account"}}
	shadow := &service.Account{ID: 11, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, ParentAccountID: &parentID, UpstreamProtocol: service.UpstreamProtocolExcel}
	admin := &excelCatalogAdmin{batchAvailableModelsAdminService: &batchAvailableModelsAdminService{stubAdminService: newStubAdminService()}, accounts: map[int64]*service.Account{1: parent, 11: shadow}, reads: map[int64]int{}}
	upstream := &excelDiscoveryHandlerHTTP{t: t, body: `{"allowed":true,"model_catalog":{"models":[{"id":"bps-live-model"}]}}`}
	tests := service.NewAccountTestService(&excelDiscoveryHandlerRepo{parent: parent}, nil, nil, nil, nil, upstream)
	h := NewAccountHandler(admin, nil, nil, nil, nil, nil, nil, nil, tests, nil, nil, nil, nil, nil)
	router := gin.New()
	router.POST("/accounts/:id/models/sync-upstream", h.SyncUpstreamModels)
	for _, tc := range []struct {
		body     string
		status   int
		contains string
	}{
		{`{"allowed":true,"model_catalog":{"models":[{"id":"bps-live-model"}]}}`, 200, "bps-live-model"},
		{`{"allowed":true,"model_catalog":{"models":[]}}`, 200, `"models":[]`},
		{`{"allowed":false}`, 502, "denied"},
	} {
		upstream.body = tc.body
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/accounts/11/models/sync-upstream", nil))
		require.Equal(t, tc.status, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), tc.contains)
	}
	require.Equal(t, 3, upstream.calls)
	require.Nil(t, shadow.Credentials)
}

func TestAccountHandlerExcelLocalModelInventory(t *testing.T) {
	gin.SetMode(gin.TestMode)
	freeID, paidID := int64(1), int64(2)
	shadow := func(id int64, parent *int64) *service.Account {
		return &service.Account{ID: id, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, ParentAccountID: parent, UpstreamProtocol: service.UpstreamProtocolExcel}
	}
	svc := &excelCatalogAdmin{batchAvailableModelsAdminService: &batchAvailableModelsAdminService{stubAdminService: newStubAdminService()}, accounts: map[int64]*service.Account{
		1:  {ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{"plan_type": "free"}},
		2:  {ID: 2, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{"plan_type": "plus"}},
		11: shadow(11, &freeID), 12: shadow(12, &paidID), 13: shadow(13, &freeID),
	}, reads: map[int64]int{}}
	svc.projectionAccounts = []*service.Account{svc.accounts[11], svc.accounts[12], svc.accounts[13]}
	h := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetSettingService(service.NewSettingService(&excelCatalogSettings{values: map[string]string{service.SettingKeyOpenAIExcelFreeModels: `["free-only","common"]`, service.SettingKeyOpenAIExcelPaidModels: `["paid-only","common"]`}}, nil))
	router := gin.New()
	router.GET("/accounts/:id/models", h.GetAvailableModels)
	router.POST("/accounts/:id/sync", h.SyncUpstreamModels)
	router.POST("/batch", h.GetBatchAvailableModels)
	for _, path := range []string{"/accounts/11/models", "/accounts/11/models?refresh=true"} {
		method := http.MethodGet
		if strings.HasSuffix(path, "sync") {
			method = http.MethodPost
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		require.Equal(t, 200, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "free-only")
		require.NotContains(t, rec.Body.String(), "paid-only")
	}
	svc.reads = map[int64]int{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/batch", strings.NewReader(`{"account_ids":[11,12,13]}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var result struct {
		Data batchAvailableModelsResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
	require.Equal(t, 2, result.Data.SignatureCount)
	require.Len(t, result.Data.Models, 1)
	require.Equal(t, "common", result.Data.Models[0].ID)
	require.Equal(t, 1, svc.reads[1])
	require.Equal(t, 1, svc.reads[2])
	require.Nil(t, svc.accounts[11].Credentials)
	delete(svc.accounts, freeID)
	for _, path := range []string{"/accounts/11/models?refresh=true"} {
		method := http.MethodGet
		if strings.HasSuffix(path, "sync") {
			method = http.MethodPost
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		require.Equal(t, 200, rec.Code)
		require.NotContains(t, rec.Body.String(), "free-only")
		require.NotContains(t, rec.Body.String(), "gpt-")
	}
}
