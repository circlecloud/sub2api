package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type dataResponse struct {
	Code int         `json:"code"`
	Data dataPayload `json:"data"`
}

type dataPayload struct {
	Type           string        `json:"type"`
	Version        int           `json:"version"`
	Proxies        []dataProxy   `json:"proxies"`
	Accounts       []dataAccount `json:"accounts"`
	SkippedShadows int           `json:"skipped_shadows"`
}

type dataProxy struct {
	ProxyKey string `json:"proxy_key"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	Status   string `json:"status"`
}

type dataAccount struct {
	Name        string         `json:"name"`
	Platform    string         `json:"platform"`
	Type        string         `json:"type"`
	Credentials map[string]any `json:"credentials"`
	Extra       map[string]any `json:"extra"`
	ProxyKey    *string        `json:"proxy_key"`
	Concurrency int            `json:"concurrency"`
	Priority    int            `json:"priority"`
}

func setupAccountDataRouter() (*gin.Engine, *stubAdminService) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	adminSvc := newStubAdminService()

	h := NewAccountHandler(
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

	router.GET("/api/v1/admin/accounts/data", h.ExportData)
	router.POST("/api/v1/admin/accounts/data", h.ImportData)
	return router, adminSvc
}

func TestAccountDataIntelligenceRulesRoundTrip(t *testing.T) {
	router, adminSvc := setupAccountDataRouter()
	config := map[string]any{"mode": "enabled", "activation_revision": "source-server", "rules": []any{map[string]any{"model": "private-model", "mode": "disabled"}}}
	adminSvc.accounts = []service.Account{{ID: 21, Name: "oauth", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{"access_token": "test"}, Extra: map[string]any{service.IntelligenceDetectionConfigExtraKey: config}, Concurrency: 1, Priority: 1, Status: service.StatusActive}}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/data", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var resp dataResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	exported := resp.Data.Accounts[0].Extra[service.IntelligenceDetectionConfigExtraKey].(map[string]any)
	require.NotContains(t, exported, "activation_revision")
	require.Equal(t, "enabled", exported["mode"])
	require.Equal(t, config["rules"], exported["rules"])
	require.Contains(t, config, "activation_revision")
	exported["activation_revision"] = "foreign-server"
	body, err := json.Marshal(map[string]any{"data": resp.Data, "skip_default_group_bind": true})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/data", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	imported := httptest.NewRecorder()
	router.ServeHTTP(imported, req)
	require.Equal(t, http.StatusOK, imported.Code)
	require.Len(t, adminSvc.createdAccounts, 1)
	actual := adminSvc.createdAccounts[0].Extra[service.IntelligenceDetectionConfigExtraKey].(map[string]any)
	require.NotContains(t, actual, "activation_revision")
	require.Equal(t, config["rules"], actual["rules"])
}

func TestAccountDataTextAsImageRoundTrip(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		router, adminSvc := setupAccountDataRouter()
		adminSvc.accounts = []service.Account{{ID: 21, Name: "images", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test"}, Extra: map[string]any{"openai_images_edits_text_as_image": enabled, "unrelated": "keep"}, Concurrency: 1, Priority: 1, Status: service.StatusActive}}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/data", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		var resp dataResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Equal(t, enabled, resp.Data.Accounts[0].Extra["openai_images_edits_text_as_image"])
		body, err := json.Marshal(map[string]any{"data": resp.Data, "skip_default_group_bind": true})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/data", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		imported := httptest.NewRecorder()
		router.ServeHTTP(imported, req)
		require.Equal(t, http.StatusOK, imported.Code)
		require.Len(t, adminSvc.createdAccounts, 1)
		require.Equal(t, enabled, adminSvc.createdAccounts[0].Extra["openai_images_edits_text_as_image"])
		require.Equal(t, "keep", adminSvc.createdAccounts[0].Extra["unrelated"])
	}
}

func TestAccountTextAsImageUpdatePatchBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, body       string
		extraNil, reject bool
	}{
		{"keep extra", `{"type":"apikey","credentials":{"openai_capabilities":["images_generations"]}}`, true, false},
		{"null extra", `{"type":"apikey","credentials":{"openai_capabilities":["images_generations"]},"extra":null}`, true, false},
		{"replace extra", `{"type":"apikey","credentials":{"openai_capabilities":["images_generations"]},"extra":{}}`, false, false},
		{"explicit opt in", `{"type":"apikey","credentials":{"openai_capabilities":["images_generations"]},"extra":{"openai_images_edits_text_as_image":true}}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			stub := newStubAdminService()
			if tc.reject {
				stub.updateAccountErr = infraerrors.BadRequest("OPENAI_IMAGES_EDITS_TEXT_AS_IMAGE_UNSUPPORTED", "openai_images_edits_text_as_image requires Images Edits or native Responses capability")
			}
			h := NewAccountHandler(stub, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			router := gin.New()
			router.PUT("/accounts/:id", h.Update)
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/accounts/1", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)
			require.Equal(t, 1, stub.updateAccountCalls)
			require.Equal(t, tc.extraNil, stub.lastUpdateAccountInput.Extra == nil)
			require.Equal(t, []any{"images_generations"}, stub.lastUpdateAccountInput.Credentials["openai_capabilities"])
			if tc.reject {
				require.Equal(t, http.StatusBadRequest, rec.Code)
				require.Contains(t, rec.Body.String(), "OPENAI_IMAGES_EDITS_TEXT_AS_IMAGE_UNSUPPORTED")
				require.Equal(t, true, stub.lastUpdateAccountInput.Extra["openai_images_edits_text_as_image"])
			} else {
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestAccountDataTextAsImageFinalCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name         string
		capabilities any
		mode         string
		eligible     bool
	}{
		{"edits", []any{"images_edits"}, "force_chat_completions", true},
		{"native", []any{"chat_completions"}, "auto", true},
		{"both", []any{"chat_completions", "images_edits"}, "auto", true},
		{"none", map[string]any{"chat_completions": false, "images_edits": false}, "auto", false},
		{"empty defaults", []any{}, "auto", true},
		{"chat only", []any{"chat_completions"}, "force_chat_completions", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router, adminSvc := setupAccountDataRouter()
			body, err := json.Marshal(map[string]any{"data": map[string]any{
				"type": dataType, "version": dataVersion,
				"proxies": []map[string]any{},
				"accounts": []map[string]any{{"name": "images", "platform": service.PlatformOpenAI, "type": service.AccountTypeAPIKey,
					"credentials": map[string]any{"api_key": "test", "openai_capabilities": tc.capabilities},
					"extra":       map[string]any{"openai_images_edits_text_as_image": true, "openai_responses_mode": tc.mode}, "concurrency": 1, "priority": 1}},
			}, "skip_default_group_bind": true})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/data", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			if tc.eligible {
				require.Len(t, adminSvc.createdAccounts, 1)
				require.Equal(t, tc.capabilities, adminSvc.createdAccounts[0].Credentials["openai_capabilities"])
			} else {
				require.Empty(t, adminSvc.createdAccounts)
				require.Contains(t, rec.Body.String(), "openai_images_edits_text_as_image requires")
			}
		})
	}
}

func TestExportDataIncludesSecrets(t *testing.T) {
	router, adminSvc := setupAccountDataRouter()

	proxyID := int64(11)
	adminSvc.proxies = []service.Proxy{
		{
			ID:       proxyID,
			Name:     "proxy",
			Protocol: "http",
			Host:     "127.0.0.1",
			Port:     8080,
			Username: "user",
			Password: "pass",
			Status:   service.StatusActive,
		},
		{
			ID:       12,
			Name:     "orphan",
			Protocol: "https",
			Host:     "10.0.0.1",
			Port:     443,
			Username: "o",
			Password: "p",
			Status:   service.StatusActive,
		},
	}
	adminSvc.accounts = []service.Account{
		{
			ID:          21,
			Name:        "account",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Credentials: map[string]any{"token": "secret"},
			Extra:       map[string]any{"note": "x"},
			ProxyID:     &proxyID,
			Concurrency: 3,
			Priority:    50,
			Status:      service.StatusDisabled,
		},
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/data", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp dataResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.Empty(t, resp.Data.Type)
	require.Equal(t, 0, resp.Data.Version)
	require.Len(t, resp.Data.Proxies, 1)
	require.Equal(t, "pass", resp.Data.Proxies[0].Password)
	require.Len(t, resp.Data.Accounts, 1)
	require.Equal(t, "secret", resp.Data.Accounts[0].Credentials["token"])
}

func TestExportDataPreservesWebType(t *testing.T) {
	router, adminSvc := setupAccountDataRouter()

	adminSvc.accounts = []service.Account{
		{
			ID:          31,
			Name:        "web-account",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeWeb,
			Credentials: map[string]any{"email": "login@example.com", "session_token": "secret-session"},
			Concurrency: 2,
			Priority:    7,
			Status:      service.StatusActive,
		},
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/data?type=web", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp dataResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.Len(t, resp.Data.Accounts, 1)
	require.Equal(t, service.AccountTypeWeb, resp.Data.Accounts[0].Type)
	require.Equal(t, "login@example.com", resp.Data.Accounts[0].Credentials["email"])
	require.Equal(t, "secret-session", resp.Data.Accounts[0].Credentials["session_token"])
	require.Equal(t, "web", adminSvc.lastListAccounts.filters.AccountType)
}

func TestExportDataNormalizesOpenAIPlanTypeFilter(t *testing.T) {
	router, adminSvc := setupAccountDataRouter()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/data?openai_plan_type=CHATGPTPRO", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "pro", adminSvc.lastListAccounts.filters.OpenAIPlanType)
}

func TestExportDataRejectsInvalidOpenAIPlanTypeFilter(t *testing.T) {
	router, adminSvc := setupAccountDataRouter()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/data?openai_plan_type=enterprise", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, 0, adminSvc.lastListAccounts.calls)
}

func TestExportDataWithoutProxies(t *testing.T) {
	router, adminSvc := setupAccountDataRouter()

	proxyID := int64(11)
	adminSvc.proxies = []service.Proxy{
		{
			ID:       proxyID,
			Name:     "proxy",
			Protocol: "http",
			Host:     "127.0.0.1",
			Port:     8080,
			Username: "user",
			Password: "pass",
			Status:   service.StatusActive,
		},
	}
	adminSvc.accounts = []service.Account{
		{
			ID:          21,
			Name:        "account",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Credentials: map[string]any{"token": "secret"},
			ProxyID:     &proxyID,
			Concurrency: 3,
			Priority:    50,
			Status:      service.StatusDisabled,
		},
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/data?include_proxies=false", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp dataResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.Len(t, resp.Data.Proxies, 0)
	require.Len(t, resp.Data.Accounts, 1)
	require.Nil(t, resp.Data.Accounts[0].ProxyKey)
}

func TestExportDataExcludesShadowsAndInternalIdentity(t *testing.T) {
	router, adminSvc := setupAccountDataRouter()

	parentID := int64(21)
	adminSvc.accounts = []service.Account{
		{
			ID:          parentID,
			Name:        "mother",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Credentials: map[string]any{"access_token": "synthetic-parent-token", service.OpenAIAuthorizedIdentityCredentialKey: "synthetic-parent-proof"},
			Status:      service.StatusActive,
		},
		{
			ID:              22,
			Name:            "mother (Spark)",
			Platform:        service.PlatformOpenAI,
			Type:            service.AccountTypeOAuth,
			Credentials:     map[string]any{},
			ParentAccountID: &parentID,
			QuotaDimension:  service.QuotaDimensionSpark,
			Status:          service.StatusActive,
		},
		{
			ID: 23, Name: "mother (SIWC)", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
			ParentAccountID: &parentID, QuotaDimension: service.QuotaDimensionGlobal, UpstreamProtocol: service.UpstreamProtocolSIWC,
			Credentials: map[string]any{"oauth_flow": "siwc", "refresh_token": "synthetic-siwc-token"},
		},
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/data?include_proxies=false", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp dataResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.Len(t, resp.Data.Accounts, 1, "影子应被排除,仅导出母账号")
	require.Equal(t, "mother", resp.Data.Accounts[0].Name)
	require.Equal(t, 2, resp.Data.SkippedShadows)
	require.Equal(t, "synthetic-parent-token", resp.Data.Accounts[0].Credentials["access_token"])
	require.NotContains(t, resp.Data.Accounts[0].Credentials, service.OpenAIAuthorizedIdentityCredentialKey)
	require.NotContains(t, rec.Body.String(), "synthetic-siwc-token")
}

func TestExportDataPassesAccountFiltersAndSort(t *testing.T) {
	router, adminSvc := setupAccountDataRouter()
	adminSvc.accounts = []service.Account{
		{ID: 1, Name: "acc-1", Status: service.StatusActive},
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/admin/accounts/data?platform=openai&type=oauth&status=active&group=3,1,2&group_exclude=5,4&group_match=exact&privacy_mode=blocked&search=keyword&sort_by=priority&sort_order=desc",
		nil,
	)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	require.Equal(t, 1, adminSvc.lastListAccounts.calls)
	require.Equal(t, "openai", adminSvc.lastListAccounts.filters.Platform)
	require.Equal(t, "oauth", adminSvc.lastListAccounts.filters.AccountType)
	require.Equal(t, "active", adminSvc.lastListAccounts.filters.Status)
	require.Equal(t, "1,2,3", adminSvc.lastListAccounts.filters.GroupIDs)
	require.Equal(t, "4,5", adminSvc.lastListAccounts.filters.GroupExcludeIDs)
	require.True(t, adminSvc.lastListAccounts.filters.GroupExact)
	require.Equal(t, "blocked", adminSvc.lastListAccounts.filters.PrivacyMode)
	require.Equal(t, "keyword", adminSvc.lastListAccounts.filters.Search)
	require.Equal(t, "priority", adminSvc.lastListAccounts.sortBy)
	require.Equal(t, "desc", adminSvc.lastListAccounts.sortOrder)
}

func TestExportDataSelectedIDsOverrideFilters(t *testing.T) {
	router, adminSvc := setupAccountDataRouter()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/admin/accounts/data?ids=1,2&platform=openai&group=3,1,2&group_exclude=5,4&group_match=exact&search=keyword&sort_by=priority&sort_order=desc",
		nil,
	)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp dataResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.Len(t, resp.Data.Accounts, 2)
	require.Equal(t, 0, adminSvc.lastListAccounts.calls)
}

func TestImportDataAcceptsOpenAIWebAndFireFlyAccounts(t *testing.T) {
	router, adminSvc := setupAccountDataRouter()

	dataPayload := map[string]any{
		"data": map[string]any{
			"type":    dataType,
			"version": dataVersion,
			"proxies": []map[string]any{
				{
					"proxy_key": "http|127.0.0.1|8080||",
					"name":      "firefly-proxy",
					"protocol":  "http",
					"host":      "127.0.0.1",
					"port":      8080,
					"status":    "active",
				},
			},
			"accounts": []map[string]any{
				{
					"name":        "openai-web-account",
					"platform":    service.PlatformOpenAI,
					"type":        service.AccountTypeWeb,
					"credentials": map[string]any{"email": "web@example.com", "access_token": "web-token"},
				},
				{
					"name":        "firefly-account",
					"platform":    service.PlatformOpenAI,
					"type":        "firefly",
					"credentials": map[string]any{},
					"proxy_key":   "http|127.0.0.1|8080||",
				},
			},
		},
		"skip_default_group_bind": true,
	}

	body, _ := json.Marshal(dataPayload)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/data", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Code int              `json:"code"`
		Data DataImportResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.Equal(t, 2, resp.Data.AccountCreated)
	require.Equal(t, 0, resp.Data.AccountFailed)
	require.Len(t, adminSvc.createdAccounts, 2)
	require.Equal(t, service.PlatformOpenAI, adminSvc.createdAccounts[0].Platform)
	require.Equal(t, service.AccountTypeWeb, adminSvc.createdAccounts[0].Type)
	require.Equal(t, "web@example.com", adminSvc.createdAccounts[0].Credentials["email"])
	require.Equal(t, "web-token", adminSvc.createdAccounts[0].Credentials["access_token"])
	require.Equal(t, service.PlatformOpenAI, adminSvc.createdAccounts[1].Platform)
	require.Equal(t, "firefly", adminSvc.createdAccounts[1].Type)
	require.Empty(t, adminSvc.createdAccounts[1].Credentials)
	require.NotNil(t, adminSvc.createdAccounts[1].ProxyID)
}

func TestSIWCDataImportRequiresIndividualAuthorization(t *testing.T) {
	router, svc := setupAccountDataRouter()
	payload := map[string]any{
		"data": DataPayload{
			Type:    dataType,
			Version: dataVersion,
			Proxies: []DataProxy{},
			Accounts: []DataAccount{{
				Name:        "synthetic",
				Platform:    service.PlatformOpenAI,
				Type:        service.AccountTypeOAuth,
				Credentials: map[string]any{"oauth_flow": "siwc"},
			}},
		},
		"skip_default_group_bind": true,
	}
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/data", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Empty(t, svc.createdAccounts)
	var resp struct {
		Data DataImportResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &resp))
	require.Equal(t, 1, resp.Data.AccountFailed)
}

func TestAdminAccountContractsRejectUnsupportedType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	unsupportedType := "openai-login"
	for _, request := range []any{&CreateAccountRequest{}, &UpdateAccountRequest{}} {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/admin/accounts", bytes.NewBufferString(`{"name":"fixture","platform":"openai","type":"`+unsupportedType+`","credentials":{"access_token":"fixture"}}`))
		ctx.Request.Header.Set("Content-Type", "application/json")
		require.Error(t, ctx.ShouldBindJSON(request))
	}
	require.Error(t, validateDataAccount(DataAccount{Name: "fixture", Platform: service.PlatformOpenAI, Type: unsupportedType, Credentials: map[string]any{"access_token": "fixture"}}))
	_, err := resolveCodexImportAccountType(CodexSessionImportRequest{Type: unsupportedType})
	require.Error(t, err)
	require.False(t, isOpenAICodexCredentialAccount(&service.Account{Platform: service.PlatformOpenAI, Type: unsupportedType}))
}

func TestImportDataReusesProxyAndSkipsDefaultGroup(t *testing.T) {
	router, adminSvc := setupAccountDataRouter()

	adminSvc.proxies = []service.Proxy{
		{
			ID:       1,
			Name:     "proxy",
			Protocol: "socks5",
			Host:     "1.2.3.4",
			Port:     1080,
			Username: "u",
			Password: "p",
			Status:   service.StatusActive,
		},
	}

	dataPayload := map[string]any{
		"data": map[string]any{
			"type":    dataType,
			"version": dataVersion,
			"proxies": []map[string]any{
				{
					"proxy_key": "socks5|1.2.3.4|1080|u|p",
					"name":      "proxy",
					"protocol":  "socks5",
					"host":      "1.2.3.4",
					"port":      1080,
					"username":  "u",
					"password":  "p",
					"status":    "active",
				},
			},
			"accounts": []map[string]any{
				{
					"name":        "acc",
					"platform":    service.PlatformOpenAI,
					"type":        service.AccountTypeOAuth,
					"credentials": map[string]any{"token": "x"},
					"proxy_key":   "socks5|1.2.3.4|1080|u|p",
					"concurrency": 3,
					"priority":    50,
				},
			},
		},
		"skip_default_group_bind": true,
	}

	body, _ := json.Marshal(dataPayload)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/data", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	require.Len(t, adminSvc.createdProxies, 0)
	require.Len(t, adminSvc.createdAccounts, 1)
	require.True(t, adminSvc.createdAccounts[0].SkipDefaultGroupBind)
}

func TestExportDataExcludesCodexTicketMaterial(t *testing.T) {
	router, adminSvc := setupAccountDataRouter()
	extra := map[string]any{
		"codex_turn_ticket:gpt-6-astra": map[string]any{"state": "private-ticket-blob", "length": 292},
		"codex_harvest_proxy_url":       "http://user:legacy-proxy-secret@proxy.example.com:8080",
		"ordinary":                      "retained",
	}
	adminSvc.accounts = []service.Account{{ID: 21, Name: "account", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{"access_token": "backup-token"}, Extra: extra}}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/data?include_proxies=false", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var resp dataResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Data.Accounts, 1)
	require.Equal(t, map[string]any{"ordinary": "retained"}, resp.Data.Accounts[0].Extra)
	require.Equal(t, "backup-token", resp.Data.Accounts[0].Credentials["access_token"])
	require.NotContains(t, rec.Body.String(), "private-ticket-blob")
	require.NotContains(t, rec.Body.String(), "legacy-proxy-secret")
	require.Contains(t, extra, "codex_turn_ticket:gpt-6-astra")
	require.Contains(t, extra, "codex_harvest_proxy_url")
}
