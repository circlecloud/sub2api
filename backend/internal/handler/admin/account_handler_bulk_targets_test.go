package admin

import (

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
