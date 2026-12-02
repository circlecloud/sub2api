package routes

import (
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRegisterKiroOAuthRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	adminGroup := r.Group("/api/v1/admin")
	handlers := &handler.Handlers{Admin: &handler.AdminHandlers{
		KiroOAuth: admin.NewKiroOAuthHandler(service.NewKiroOAuthService(nil)),
	}}

	registerKiroOAuthRoutes(adminGroup, handlers)

	routes := map[string]bool{}
	for _, route := range r.Routes() {
		routes[route.Method+" "+route.Path] = true
	}

	for _, route := range []string{
		http.MethodPost + " /api/v1/admin/kiro/oauth/device/start",
		http.MethodPost + " /api/v1/admin/kiro/oauth/device/poll",
		http.MethodPost + " /api/v1/admin/kiro/oauth/iam-sso/start",
		http.MethodPost + " /api/v1/admin/kiro/oauth/iam-sso/complete",
		http.MethodPost + " /api/v1/admin/kiro/oauth/refresh-token",
		http.MethodPost + " /api/v1/admin/kiro/oauth/import-token",
	} {
		require.True(t, routes[route], "missing route %s", route)
	}
}
