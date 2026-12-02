package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	adminhandler "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestLMDetectorBankRoutesRequireAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handlers := &handler.Handlers{Admin: &handler.AdminHandlers{Account: &adminhandler.AccountHandler{}, OpenAIOAuth: &adminhandler.OpenAIOAuthHandler{}, LMDetectorBank: adminhandler.NewLMDetectorBankHandler(nil)}}
	auth := servermiddleware.AdminAuthMiddleware(func(c *gin.Context) {
		if c.GetHeader("Authorization") == "" {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.AbortWithStatus(http.StatusForbidden)
	})
	audit := servermiddleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() })
	stepUp := servermiddleware.StepUpAuthMiddleware(func(c *gin.Context) { c.Next() })
	RegisterAdminRoutes(router.Group("/api/v1"), handlers, auth, audit, stepUp, nil, nil)
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/openai/intelligence/bank"},
		{http.MethodPost, "/api/v1/admin/openai/intelligence/bank"},
		{http.MethodPost, "/api/v1/admin/openai/intelligence/bank/import"},
		{http.MethodPost, "/api/v1/admin/accounts/91/intelligence/test"},
		{http.MethodGet, "/api/v1/admin/accounts/91/intelligence/tasks/00000000-0000-0000-0000-000000000001/events"},
		{http.MethodPost, "/api/v1/admin/accounts/91/intelligence/tasks/00000000-0000-0000-0000-000000000001/cancel"},
	} {
		for _, token := range []string{"", "Bearer user"} {
			req := httptest.NewRequest(route.method, route.path, nil)
			req.Header.Set("Authorization", token)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			expected := http.StatusUnauthorized
			if token != "" {
				expected = http.StatusForbidden
			}
			require.Equal(t, expected, w.Code, route.path)
		}
	}
}
