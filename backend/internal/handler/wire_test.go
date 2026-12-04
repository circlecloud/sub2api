package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubOpenAIStreamRectifierAdaptiveStatusProvider struct {
	decision service.OpenAIStreamRectifierAdaptiveDecision
}

func (s stubOpenAIStreamRectifierAdaptiveStatusProvider) GetOpenAIStreamRectifierAdaptiveStatus(ctx context.Context, scope service.OpenAIStreamRectifierStatsScope) service.OpenAIStreamRectifierAdaptiveDecision {
	decision := s.decision
	decision.Snapshot.Scope = scope
	return decision
}

func (s stubOpenAIStreamRectifierAdaptiveStatusProvider) ListOpenAIStreamRectifierAdaptiveModelStatuses(ctx context.Context, filter service.OpenAIStreamRectifierModelStatsFilter) (service.OpenAIStreamRectifierAdaptiveModelStatusList, error) {
	decision := s.decision
	if decision.Snapshot.Scope.Model == "" {
		decision.Snapshot.Scope = service.OpenAIStreamRectifierStatsScope{Platform: service.PlatformOpenAI, Model: "gpt-test"}
	}
	return service.OpenAIStreamRectifierAdaptiveModelStatusList{Items: []service.OpenAIStreamRectifierAdaptiveDecision{decision}, Global: decision, Total: 1, UpdatedAt: decision.UpdatedAt}, nil
}

type wireOpenAIModelListAdminStub struct {
	accounts []service.Account
}

func (s *wireOpenAIModelListAdminStub) ListAccounts(ctx context.Context, page, pageSize int, filters service.AccountListFilters, sortBy, sortOrder string) ([]service.Account, int64, error) {
	out := make([]service.Account, 0, len(s.accounts))
	for _, account := range s.accounts {
		if filters.Platform != "" && account.Platform != filters.Platform {
			continue
		}
		if filters.AccountType != "" && account.Type != filters.AccountType {
			continue
		}
		if filters.Status != "" && account.Status != filters.Status {
			continue
		}
		out = append(out, account)
	}
	return out, int64(len(out)), nil
}

func (s *wireOpenAIModelListAdminStub) GetAccount(ctx context.Context, id int64) (*service.Account, error) {
	for i := range s.accounts {
		if s.accounts[i].ID == id {
			account := s.accounts[i]
			return &account, nil
		}
	}
	return nil, nil
}

func (s *wireOpenAIModelListAdminStub) GetAccountsByIDs(ctx context.Context, ids []int64) ([]*service.Account, error) {
	accounts := make([]*service.Account, 0, len(ids))
	for _, id := range ids {
		account, err := s.GetAccount(ctx, id)
		if err != nil {
			return nil, err
		}
		if account != nil {
			accounts = append(accounts, account)
		}
	}
	return accounts, nil
}

type wireGoogleTokenProviderStub struct{}

func (wireGoogleTokenProviderStub) GetAccessToken(context.Context, *service.Account) (string, error) {
	return "token", nil
}

func TestProvideAdminSettingHandlerInjectsOpenAIModelListService(t *testing.T) {
	adminSvc := &wireOpenAIModelListAdminStub{accounts: []service.Account{{
		ID:       11,
		Name:     "Free OAuth",
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeOAuth,
		Status:   service.StatusActive,
		Credentials: map[string]any{
			"access_token": "token",
			"plan_type":    "free",
			"email":        "free@example.com",
		},
	}}}
	modelListSvc := service.NewOpenAIModelListService(adminSvc, service.NewSettingService(nil, &config.Config{}), nil)
	settingHandler := ProvideAdminSettingHandler(
		service.NewSettingService(nil, &config.Config{}),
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
		modelListSvc,
		nil,
		nil,
		service.NewOpenAIExcelModelListService(adminSvc, service.NewSettingService(nil, &config.Config{}), nil),
		service.NewOpenAISIWCModelListService(adminSvc, nil, nil),
		nil,
		service.NewGoogleModelListService(adminSvc, nil, nil, nil, nil),
		service.NewGoogleQuotaBucketService(adminSvc, wireGoogleTokenProviderStub{}, nil),
	)

	require.NotNil(t, settingHandler)
	router := gin.New()
	router.GET("/model-list-accounts", settingHandler.SearchOpenAIModelListAccounts)
	router.GET("/excel-model-list-accounts", settingHandler.SearchOpenAIExcelModelListAccounts)
	router.GET("/siwc-model-list-accounts", settingHandler.SearchOpenAISIWCModelListAccounts)
	router.GET("/google-model-list-accounts", settingHandler.SearchGoogleModelListAccounts)
	router.POST("/google-quota-buckets", settingHandler.FetchGoogleQuotaBuckets)
	googleRec := httptest.NewRecorder()
	router.ServeHTTP(googleRec, httptest.NewRequest(http.MethodGet, "/google-model-list-accounts", nil))
	require.Equal(t, http.StatusOK, googleRec.Code, googleRec.Body.String())
	quotaRec := httptest.NewRecorder()
	quotaRequest := httptest.NewRequest(http.MethodPost, "/google-quota-buckets", strings.NewReader(`{"account_id":11}`))
	quotaRequest.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(quotaRec, quotaRequest)
	require.Equal(t, http.StatusBadRequest, quotaRec.Code)
	require.Contains(t, quotaRec.Body.String(), "INVALID_GOOGLE_QUOTA_BUCKET_ACCOUNT")
	excelRec := httptest.NewRecorder()
	router.ServeHTTP(excelRec, httptest.NewRequest(http.MethodGet, "/excel-model-list-accounts?tier=free", nil))
	require.Equal(t, http.StatusOK, excelRec.Code)
	siwcRec := httptest.NewRecorder()
	router.ServeHTTP(siwcRec, httptest.NewRequest(http.MethodGet, "/siwc-model-list-accounts?tier=free", nil))
	require.Equal(t, http.StatusOK, siwcRec.Code, siwcRec.Body.String())

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/model-list-accounts?tier=free", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
}

func TestProvideAdminSettingHandlerWithOpenAIStreamRectifierAdaptiveStatusProviderInjectsProvider(t *testing.T) {
	provider := stubOpenAIStreamRectifierAdaptiveStatusProvider{decision: service.OpenAIStreamRectifierAdaptiveDecision{Source: "provider-test"}}
	settingHandler := ProvideAdminSettingHandlerWithOpenAIStreamRectifierAdaptiveStatusProvider(
		service.NewSettingService(nil, &config.Config{}),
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
		provider,
		nil,
		nil,
		nil,
	)

	require.NotNil(t, settingHandler)
	router := gin.New()
	router.GET("/adaptive-status", settingHandler.GetOpenAIStreamRectifierAdaptiveStatus)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/adaptive-status", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp response.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	payloadBytes, err := json.Marshal(resp.Data)
	require.NoError(t, err)
	var status dto.OpenAIStreamRectifierAdaptiveStatus
	require.NoError(t, json.Unmarshal(payloadBytes, &status))
	require.Equal(t, "provider-test", status.Source)
}
