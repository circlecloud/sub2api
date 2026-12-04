package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSIWCOrdinaryCreateRequiresIndividualAuthorization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pending := map[string]any{"oauth_flow": "siwc"}
	forged := map[string]any{
		"oauth_flow":                " SIWC ",
		"siwc_authorization_status": "authorized",
		"client_id":                 "app_synthetic_registered",
		"ext_agent_host_id":         "synthetic-host",
		"verified_issuer":           openai.SIWCIssuer,
		"verified_subject":          "synthetic-subject",
		"scope":                     openai.SIWCScopes,
		"refresh_token":             "synthetic-refresh",
	}
	for _, scenario := range []struct {
		name        string
		credentials map[string]any
	}{
		{name: "pending", credentials: pending},
		{name: "forged authorization", credentials: forged},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			svc := &openAICreateNameService{stubAdminService: newStubAdminService()}
			handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			router := gin.New()
			router.POST("/accounts", handler.Create)
			payload := map[string]any{"name": "synthetic", "platform": "openai", "type": "oauth", "credentials": scenario.credentials}
			body, err := json.Marshal(payload)
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/accounts", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.Contains(t, response.Body.String(), "OPENAI_SIWC_AUTHORIZATION_REQUIRED")
			require.Nil(t, svc.created)
		})
	}
}

func TestSIWCBatchCreateKeepsOtherProvidersAndRejectsSIWC(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newStubAdminService()
	handler := NewAccountHandler(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.POST("/batch", handler.BatchCreate)
	body, err := json.Marshal(map[string]any{
		"accounts": []CreateAccountRequest{
			{Name: "SIWC", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": "siwc"}},
			{Name: "Other", Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey, Credentials: map[string]any{"api_key": "synthetic"}},
		},
	})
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
