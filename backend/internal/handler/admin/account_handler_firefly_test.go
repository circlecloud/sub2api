package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupFireFlyAccountRouter() (*gin.Engine, *stubAdminService) {
	gin.SetMode(gin.TestMode)
	adminSvc := newStubAdminService()
	handler := NewAccountHandler(
		adminSvc,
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
		nil,
	)

	router := gin.New()
	router.POST("/api/v1/admin/accounts", handler.Create)
	router.PUT("/api/v1/admin/accounts/:id", handler.Update)
	return router, adminSvc
}

func TestShouldScheduleOpenAIResponsesProbeRespectsResponsesMode(t *testing.T) {
	base := service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}

	auto := base
	auto.Extra = map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeAuto)}
	require.True(t, shouldScheduleOpenAIResponsesProbe(&auto))

	unconfigured := base
	require.True(t, shouldScheduleOpenAIResponsesProbe(&unconfigured))

	forceResponses := base
	forceResponses.Extra = map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}
	require.False(t, shouldScheduleOpenAIResponsesProbe(&forceResponses))

	forceChatCompletions := base
	forceChatCompletions.Extra = map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions)}
	require.False(t, shouldScheduleOpenAIResponsesProbe(&forceChatCompletions))
}

func TestAccountHandlerCreateFireFlyAccountDefaultsAnonymousCredentialsAndAllowsDirect(t *testing.T) {
	router, adminSvc := setupFireFlyAccountRouter()

	body := map[string]any{
		"platform":    service.PlatformOpenAI,
		"type":        "firefly",
		"name":        "FireFly Direct",
		"credentials": map[string]any{},
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, adminSvc.createdAccounts, 1)
	created := adminSvc.createdAccounts[0]
	require.Equal(t, service.PlatformOpenAI, created.Platform)
	require.Equal(t, "firefly", created.Type)
	require.Equal(t, map[string]any{"anonymous_credential_count": int64(8)}, created.Credentials)
	require.Nil(t, created.ProxyID)

	var resp struct {
		Code int `json:"code"`
		Data struct {
			Type        string         `json:"type"`
			Credentials map[string]any `json:"credentials"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.Equal(t, "firefly", resp.Data.Type)
	require.Equal(t, float64(8), resp.Data.Credentials["anonymous_credential_count"])
}

func TestAccountHandlerCreateFireFlyAccountAllowsStringAnonymousCountAndOptionalProxy(t *testing.T) {
	router, adminSvc := setupFireFlyAccountRouter()
	proxyID := adminSvc.proxies[0].ID

	body := map[string]any{
		"platform": service.PlatformOpenAI,
		"type":     "firefly",
		"name":     "FireFly Proxy",
		"credentials": map[string]any{
			"anonymous_credential_count": "16",
		},
		"proxy_id": proxyID,
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, adminSvc.createdAccounts, 1)
	created := adminSvc.createdAccounts[0]
	require.Equal(t, map[string]any{"anonymous_credential_count": int64(16)}, created.Credentials)
	require.NotNil(t, created.ProxyID)
	require.Equal(t, proxyID, *created.ProxyID)
}

func TestAccountHandlerCreateFireFlyAccountRejectsInvalidCredentials(t *testing.T) {
	tests := []struct {
		name        string
		credentials map[string]any
	}{
		{name: "below_min", credentials: map[string]any{"anonymous_credential_count": 0}},
		{name: "above_max", credentials: map[string]any{"anonymous_credential_count": 129}},
		{name: "fraction", credentials: map[string]any{"anonymous_credential_count": 1.5}},
		{name: "bad_string", credentials: map[string]any{"anonymous_credential_count": "eight"}},
		{name: "unsupported_api_key", credentials: map[string]any{"anonymous_credential_count": 8, "api_key": "unsupported"}},
		{name: "unsupported_refresh_token", credentials: map[string]any{"refresh_token": "unsupported"}},
		{name: "unsupported_access_token", credentials: map[string]any{"access_token": "unsupported"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			router, _ := setupFireFlyAccountRouter()
			body := map[string]any{
				"platform":    service.PlatformOpenAI,
				"type":        "firefly",
				"name":        "FireFly Invalid",
				"credentials": tt.credentials,
			}
			raw, err := json.Marshal(body)
			require.NoError(t, err)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusBadRequest, rec.Code)
			var resp struct {
				Reason string `json:"reason"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			require.Equal(t, "FIREFLY_CREDENTIALS_INVALID", resp.Reason)
		})
	}
}

func TestAccountHandlerUpdateFireFlyAdobePreservesPartialCredentials(t *testing.T) {
	for _, credentials := range []map[string]any{{}, {"auth_mode": "adobe"}, {"cookie_header": "sid=replacement"}} {
		router, adminSvc := setupFireFlyAccountRouter()
		adminSvc.accounts = []service.Account{{ID: 42, Platform: service.PlatformOpenAI, Type: service.AccountTypeFireFly, Credentials: map[string]any{"auth_mode": "adobe"}}}
		raw, err := json.Marshal(map[string]any{"type": "firefly", "credentials": credentials})
		require.NoError(t, err)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/42", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Len(t, adminSvc.updatedAccounts, 1)
		require.Equal(t, credentials, adminSvc.updatedAccounts[0].Credentials)
	}
}

func TestAccountHandlerUpdateFireFlyAccountValidatesCredentials(t *testing.T) {
	router, adminSvc := setupFireFlyAccountRouter()

	body := map[string]any{
		"type": "firefly",
		"credentials": map[string]any{
			"anonymous_credential_count": "32",
		},
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/42", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, adminSvc.updatedAccounts, 1)
	require.Equal(t, int64(42), adminSvc.updatedAccountIDs[0])
	require.Equal(t, map[string]any{"anonymous_credential_count": int64(32)}, adminSvc.updatedAccounts[0].Credentials)
}

func TestAccountHandlerUpdateAcceptsOpenAIWebAccountTypes(t *testing.T) {
	for _, accountType := range []string{service.AccountTypeWeb} {
		t.Run(accountType, func(t *testing.T) {
			router, adminSvc := setupFireFlyAccountRouter()
			body := map[string]any{
				"name": "OpenAI Login",
				"type": accountType,
				"credentials": map[string]any{
					"email": "login@example.com",
				},
			}
			raw, err := json.Marshal(body)
			require.NoError(t, err)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/42", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code)
			require.Len(t, adminSvc.updatedAccounts, 1)
			require.Equal(t, int64(42), adminSvc.updatedAccountIDs[0])
			require.Equal(t, accountType, adminSvc.updatedAccounts[0].Type)
			require.Equal(t, "login@example.com", adminSvc.updatedAccounts[0].Credentials["email"])
		})
	}
}

func TestAccountHandlerUpdateFireFlyAccountDefaultsEmptyCredentials(t *testing.T) {
	router, adminSvc := setupFireFlyAccountRouter()
	body := map[string]any{
		"type":        "firefly",
		"credentials": map[string]any{},
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/42", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, adminSvc.updatedAccounts, 1)
	require.Equal(t, map[string]any{"anonymous_credential_count": int64(8)}, adminSvc.updatedAccounts[0].Credentials)
}

func TestAccountHandlerUpdateExistingFireFlyAccountRejectsInvalidCredentialsWhenTypeOmitted(t *testing.T) {
	router, adminSvc := setupFireFlyAccountRouter()
	adminSvc.accounts = []service.Account{{
		ID:       42,
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeFireFly,
	}}
	body := map[string]any{
		"credentials": map[string]any{
			"api_key": "unsupported",
		},
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/42", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Empty(t, adminSvc.updatedAccounts)
	var resp struct {
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "FIREFLY_CREDENTIALS_INVALID", resp.Reason)
}

func TestAccountHandlerUpdateFireFlyAccountRejectsInvalidCredentials(t *testing.T) {
	router, _ := setupFireFlyAccountRouter()
	body := map[string]any{
		"type": "firefly",
		"credentials": map[string]any{
			"anonymous_credential_count": 8,
			"api_key":                    "unsupported",
		},
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/42", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	var resp struct {
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "FIREFLY_CREDENTIALS_INVALID", resp.Reason)
}
