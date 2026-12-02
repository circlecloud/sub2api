package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSIWCCreateRequiresIndividualAuthorizationOwner(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, token := range []string{"", strings.Repeat("a", 64)} {
		svc := &openAICreateNameService{stubAdminService: newStubAdminService()}
		handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		router := gin.New()
		router.POST("/accounts", handler.Create)
		body, err := json.Marshal(map[string]any{"name": "synthetic", "platform": "openai", "type": "oauth", "credentials": map[string]any{"oauth_flow": "siwc"}, "siwc_draft_token": token})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/accounts", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if token == "" {
			require.Equal(t, http.StatusBadRequest, response.Code)
			require.Nil(t, svc.created)
		} else {
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Equal(t, token, svc.created.SIWCDraftKey)
		}
	}
}

func TestSIWCDataImportRequiresIndividualAuthorization(t *testing.T) {
	router, svc := setupAccountDataRouter()
	payload := map[string]any{"data": DataPayload{Type: dataType, Version: dataVersion, Proxies: []DataProxy{}, Accounts: []DataAccount{{Name: "synthetic", Platform: "openai", Type: "oauth", Credentials: map[string]any{"oauth_flow": "siwc"}}}}, "skip_default_group_bind": true}
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/data", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Empty(t, svc.createdAccounts, "an import without an interactive authorization path must not create a draft")
	require.Contains(t, response.Body.String(), `"account_failed":1`)
}

func TestSIWCBatchCreateKeepsOtherProvidersAndRejectsAuthorizationDrafts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newStubAdminService()
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.POST("/batch", handler.BatchCreate)
	body, err := json.Marshal(map[string]any{"accounts": []CreateAccountRequest{{Name: "SIWC", Platform: "openai", Type: "oauth", Credentials: map[string]any{"oauth_flow": "siwc"}, SIWCDraftKey: strings.Repeat("a", 64)}, {Name: "Other", Platform: "anthropic", Type: "apikey", Credentials: map[string]any{"api_key": "synthetic"}}}})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/batch", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Len(t, svc.createdAccounts, 1)
	require.Equal(t, "anthropic", svc.createdAccounts[0].Platform)
	require.Contains(t, response.Body.String(), `"failed":1`)
	require.Contains(t, response.Body.String(), `"success":1`)
}

type siwcDraftExportAdminService struct{ *stubAdminService }

func (s *siwcDraftExportAdminService) GetAccountsByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	var accounts []*service.Account
	for _, id := range ids {
		for i := range s.accounts {
			if s.accounts[i].ID == id {
				accounts = append(accounts, &s.accounts[i])
			}
		}
	}
	return accounts, nil
}

func TestSIWCDraftExplicitExportExcludesInternalAuthorization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &siwcDraftExportAdminService{newStubAdminService()}
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/accounts/data", handler.ExportData)
	svc.accounts = []service.Account{{ID: 21, Name: "draft", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": "siwc", service.OpenAISiwcCreationDraftKey: "synthetic-private-owner"}}, {ID: 22, Name: "existing", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": "siwc", "siwc_authorization_status": "revoked"}}}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/data?ids=21,22", nil))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.NotContains(t, response.Body.String(), "synthetic-private-owner")
	var exported dataResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &exported))
	require.Len(t, exported.Data.Accounts, 1)
	require.Equal(t, "existing", exported.Data.Accounts[0].Name)
}
