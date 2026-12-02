package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupAccountBulkTargetsRouter(adminSvc *stubAdminService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	accountHandler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router.POST("/api/v1/admin/accounts/bulk-update", accountHandler.BulkUpdate)
	router.POST("/api/v1/admin/accounts/bulk-update/preview", accountHandler.PreviewBulkUpdateTargets)
	router.POST("/api/v1/admin/accounts/bulk-update/resolve", accountHandler.ResolveBulkUpdateTargets)
	return router
}

func TestAccountHandlerPreviewBulkUpdateTargets(t *testing.T) {
	adminSvc := newStubAdminService()
	adminSvc.bulkPreviewResult = &service.BulkAccountTargetPreview{
		Count:        2,
		Platforms:    []string{service.PlatformOpenAI},
		Types:        []string{service.AccountTypeOAuth},
		Capabilities: &service.BulkAccountTargetCapabilities{IdentityComplete: true, AllExcel: true, HasExcel: true, CanEditProxy: true, CanEditExcelFastBilling: true, CanEditTempUnschedulable: true},
	}
	router := setupAccountBulkTargetsRouter(adminSvc)

	body, _ := json.Marshal(map[string]any{
		"platform":             "openai",
		"type":                 "oauth",
		"status":               "active",
		"openai_plan_type":     " CHATGPTPROLITE ",
		"group":                "13,12",
		"group_exclude":        "99,4",
		"group_match":          "exact",
		"search":               "bulk-target",
		"privacy_mode":         "blocked",
		"has_refresh_token":    "yes",
		"last_used_filter":     "range",
		"last_used_start_date": "2026-04-01",
		"last_used_end_date":   "2026-04-02",
		"timezone":             "UTC",
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update/preview", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp service.BulkAccountTargetPreview
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, int64(2), resp.Count)
	require.Equal(t, adminSvc.bulkPreviewResult.Capabilities, resp.Capabilities)
	require.Equal(t, service.PlatformOpenAI, adminSvc.lastBulkPreview.Platform)
	require.Equal(t, service.AccountTypeOAuth, adminSvc.lastBulkPreview.AccountType)
	require.Equal(t, service.StatusActive, adminSvc.lastBulkPreview.Status)
	require.Equal(t, "prolite", adminSvc.lastBulkPreview.OpenAIPlanType)
	require.Equal(t, "12,13", adminSvc.lastBulkPreview.GroupIDs)
	require.Equal(t, "4,99", adminSvc.lastBulkPreview.GroupExcludeIDs)
	require.True(t, adminSvc.lastBulkPreview.GroupExact)
	require.Equal(t, "bulk-target", adminSvc.lastBulkPreview.Search)
	require.Equal(t, "blocked", adminSvc.lastBulkPreview.PrivacyMode)
	require.Equal(t, "yes", adminSvc.lastBulkPreview.HasRefreshToken)
	require.Equal(t, "range", adminSvc.lastBulkPreview.LastUsedFilter)
	require.NotNil(t, adminSvc.lastBulkPreview.LastUsedStart)
	require.NotNil(t, adminSvc.lastBulkPreview.LastUsedEnd)
}

func TestAccountHandlerResolveBulkUpdateTargets(t *testing.T) {
	adminSvc := newStubAdminService()
	adminSvc.bulkResolveResult = []service.BulkAccountTargetRef{
		{ID: 7, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth},
		{ID: 11, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth},
	}
	router := setupAccountBulkTargetsRouter(adminSvc)

	body, _ := json.Marshal(map[string]any{
		"filters": map[string]any{
			"platform":          "openai",
			"type":              "oauth",
			"openai_plan_type":  "chatgptpro",
			"group":             "12",
			"has_refresh_token": "no",
		},
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update/resolve", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Items []service.BulkAccountTargetRef `json:"items"`
		Total int                            `json:"total"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 2, resp.Total)
	require.Equal(t, adminSvc.bulkResolveResult, resp.Items)
	require.Equal(t, service.PlatformOpenAI, adminSvc.lastBulkResolve.Platform)
	require.Equal(t, "pro", adminSvc.lastBulkResolve.OpenAIPlanType)
	require.Equal(t, "12", adminSvc.lastBulkResolve.GroupIDs)
	require.Equal(t, "no", adminSvc.lastBulkResolve.HasRefreshToken)
}

func TestAccountHandlerBulkTargetsOpenAIPlanTypeCompatibility(t *testing.T) {
	for _, endpoint := range []string{"preview", "resolve"} {
		for _, tc := range []struct {
			name string
			body string
			want string
		}{
			{"legacy nonempty", `{"openai_plan_type":" pro "}`, "pro"},
			{"nested", `{"filters":{"openai_plan_type":" CHATGPTPROLITE "}}`, "prolite"},
			{"nested precedence", `{"openai_plan_type":"free","filters":{"openai_plan_type":"self_serve_business_pro"}}`, "self_serve_business_pro"},
			{"empty nested precedence", `{"openai_plan_type":"pro","filters":{}}`, ""},
		} {
			t.Run(endpoint+"/"+tc.name, func(t *testing.T) {
				adminSvc := newStubAdminService()
				router := setupAccountBulkTargetsRouter(adminSvc)
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update/"+endpoint, bytes.NewBufferString(tc.body))
				req.Header.Set("Content-Type", "application/json")
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code)
				filter := adminSvc.lastBulkPreview
				if endpoint == "resolve" {
					filter = adminSvc.lastBulkResolve
				}
				require.NotNil(t, filter)
				require.Equal(t, &service.AccountBulkFilter{OpenAIPlanType: tc.want}, filter)
			})
		}
	}
}

func TestAccountHandlerBulkTargetsRejectInvalidOpenAIPlanType(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupAccountBulkTargetsRouter(adminSvc)

	body, _ := json.Marshal(map[string]any{
		"openai_plan_type": "enterprise",
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update/preview", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Nil(t, adminSvc.lastBulkPreview)
}

func TestAccountHandlerBulkUpdateRejectsBothIDsAndFilters(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupAccountBulkTargetsRouter(adminSvc)

	body, _ := json.Marshal(map[string]any{
		"account_ids": []int64{1},
		"filters": map[string]any{
			"platform": "openai",
		},
		"schedulable": true,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Nil(t, adminSvc.lastBulkUpdateInput)
}

func TestAccountHandlerBulkUpdateConvertsFilterTargetFields(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupAccountBulkTargetsRouter(adminSvc)

	body, _ := json.Marshal(map[string]any{
		"filters": map[string]any{
			"platform":             "openai",
			"type":                 "oauth",
			"openai_plan_type":     "k12",
			"group":                "12",
			"group_exclude":        "99,4",
			"group_match":          "exact",
			"search":               "bulk-target",
			"privacy_mode":         "blocked",
			"has_refresh_token":    "no",
			"last_used_filter":     "unused",
			"last_used_start_date": "2026-04-01",
			"last_used_end_date":   "2026-04-02",
			"timezone":             "UTC",
		},
		"schedulable": true,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, service.PlatformOpenAI, adminSvc.lastBulkResolve.Platform)
	require.Equal(t, service.AccountTypeOAuth, adminSvc.lastBulkResolve.AccountType)
	require.Equal(t, "k12", adminSvc.lastBulkResolve.OpenAIPlanType)
	require.NotNil(t, adminSvc.lastBulkUpdateInput)
	require.Empty(t, adminSvc.lastBulkUpdateInput.AccountIDs)
	require.Equal(t, "k12", adminSvc.lastBulkUpdateInput.Filters.OpenAIPlanType)
	require.Equal(t, "12", adminSvc.lastBulkResolve.GroupIDs)
	require.Equal(t, "4,99", adminSvc.lastBulkResolve.GroupExcludeIDs)
	require.True(t, adminSvc.lastBulkResolve.GroupExact)
	require.Equal(t, "bulk-target", adminSvc.lastBulkResolve.Search)
	require.Equal(t, "blocked", adminSvc.lastBulkResolve.PrivacyMode)
	require.Equal(t, "no", adminSvc.lastBulkResolve.HasRefreshToken)
	require.Equal(t, "unused", adminSvc.lastBulkResolve.LastUsedFilter)
}

func TestAccountHandlerBulkUpdatePassesFireFlyAnonymousCredentialCount(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupAccountBulkTargetsRouter(adminSvc)

	body, _ := json.Marshal(map[string]any{
		"account_ids": []int64{1, 2},
		"credentials": map[string]any{
			"anonymous_credential_count": 24,
		},
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, adminSvc.lastBulkUpdateInput)
	require.Equal(t, []int64{1, 2}, adminSvc.lastBulkUpdateInput.AccountIDs)
	require.Equal(t, float64(24), adminSvc.lastBulkUpdateInput.Credentials["anonymous_credential_count"])
}

func TestAccountHandlerBulkUpdateParsesExpiresAtNumberAndAutoPause(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupAccountBulkTargetsRouter(adminSvc)

	expiresAt := int64(1893456240)
	body, _ := json.Marshal(map[string]any{
		"account_ids":           []int64{1, 2},
		"expires_at":            expiresAt,
		"auto_pause_on_expired": true,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, adminSvc.lastBulkUpdateInput)
	require.NotNil(t, adminSvc.lastBulkUpdateInput.ExpiresAt)
	require.NotNil(t, adminSvc.lastBulkUpdateInput.ExpiresAt.Value)
	require.Equal(t, expiresAt, *adminSvc.lastBulkUpdateInput.ExpiresAt.Value)
	require.NotNil(t, adminSvc.lastBulkUpdateInput.AutoPauseOnExpired)
	require.True(t, *adminSvc.lastBulkUpdateInput.AutoPauseOnExpired)
}

func TestAccountHandlerBulkUpdateParsesExpiresAtNullAsClear(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupAccountBulkTargetsRouter(adminSvc)

	body := []byte(`{"account_ids":[1],"expires_at":null}`)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, adminSvc.lastBulkUpdateInput)
	require.NotNil(t, adminSvc.lastBulkUpdateInput.ExpiresAt)
	require.Nil(t, adminSvc.lastBulkUpdateInput.ExpiresAt.Value)
}

func TestAccountHandlerBulkUpdateLeavesExpiryAndAutoPauseNilWhenAbsent(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupAccountBulkTargetsRouter(adminSvc)

	body, _ := json.Marshal(map[string]any{
		"account_ids": []int64{1},
		"schedulable": true,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, adminSvc.lastBulkUpdateInput)
	require.Nil(t, adminSvc.lastBulkUpdateInput.ExpiresAt)
	require.Nil(t, adminSvc.lastBulkUpdateInput.AutoPauseOnExpired)
}

func TestAccountHandlerBulkUpdateUngroupedClearsExcludeAndExactAliases(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupAccountBulkTargetsRouter(adminSvc)

	body, _ := json.Marshal(map[string]any{
		"filters": map[string]any{
			"group":         "ungrouped",
			"group_exclude": "99,4",
			"group_exact":   true,
			"exact":         true,
		},
		"schedulable": true,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, adminSvc.lastBulkUpdateInput)
	require.NotNil(t, adminSvc.lastBulkUpdateInput.Filters)
	require.Equal(t, "ungrouped", adminSvc.lastBulkUpdateInput.Filters.GroupIDs)
	require.Empty(t, adminSvc.lastBulkUpdateInput.Filters.GroupExcludeIDs)
	require.False(t, adminSvc.lastBulkUpdateInput.Filters.GroupExact)
}

func TestAccountHandlerBulkUpdateRejectsInvalidGroupFilter(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupAccountBulkTargetsRouter(adminSvc)

	body, _ := json.Marshal(map[string]any{
		"filters": map[string]any{
			"group": "12,nope",
		},
		"schedulable": true,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/bulk-update", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Nil(t, adminSvc.lastBulkUpdateInput)
}
