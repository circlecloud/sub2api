package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	handleradmin "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAdminRoutesDoNotRegisterOpenAIPublicLinks(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	v1 := router.Group("/api/v1")

	RegisterAdminRoutes(
		v1,
		&handler.Handlers{
			Admin: &handler.AdminHandlers{
				OpenAIOAuth: handleradmin.NewOpenAIOAuthHandler(nil, nil, nil),
			},
		},
		servermiddleware.AdminAuthMiddleware(func(c *gin.Context) {
			c.Next()
		}),
		nil,
		nil,
		nil,
		servermiddleware.NewPanelRateLimiter(nil, nil),
	)

	registeredPaths := make([]string, 0, len(router.Routes()))
	for _, route := range router.Routes() {
		registeredPaths = append(registeredPaths, route.Path)
		require.Falsef(
			t,
			strings.HasPrefix(route.Path, "/api/v1/admin/openai/public-links"),
			"removed OpenAI admin public-link route is still registered: %s",
			route.Path,
		)
	}
	require.Contains(t, registeredPaths, "/api/v1/admin/openai/generate-auth-url")
	require.Contains(t, registeredPaths, "/api/v1/admin/openai/create-from-oauth")
}

func TestRegisterSettingsRoutesIncludesOpenAIModelListEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	adminGroup := router.Group("/api/v1/admin")

	registerSettingsRoutes(adminGroup, &handler.Handlers{
		Admin: &handler.AdminHandlers{
			Setting: &handleradmin.SettingHandler{},
		},
	}, servermiddleware.StepUpAuthMiddleware(func(c *gin.Context) { c.Next() }))

	routesByMethodPath := make(map[string]struct{}, len(router.Routes()))
	for _, route := range router.Routes() {
		routesByMethodPath[route.Method+" "+route.Path] = struct{}{}
	}
	for _, path := range []string{"openai/model-lists", "openai/excel/model-lists", "openai/siwc/model-lists"} {
		require.Contains(t, routesByMethodPath, "GET /api/v1/admin/settings/"+path+"/accounts")
		require.Contains(t, routesByMethodPath, "POST /api/v1/admin/settings/"+path+"/sync")
	}
}

func TestOpenAIStreamRectifierDiagnosticRoutesRequireAdminAuthAndAudit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handlers := &handler.Handlers{Admin: &handler.AdminHandlers{
		Setting: &handleradmin.SettingHandler{},
	}}

	auditCalls := 0
	adminAuth := servermiddleware.AdminAuthMiddleware(func(c *gin.Context) {
		switch c.GetHeader("Authorization") {
		case "Bearer admin":
			c.Next()
		case "":
			servermiddleware.AbortWithError(c, http.StatusUnauthorized, "UNAUTHORIZED", "Authorization required")
		default:
			servermiddleware.AbortWithError(c, http.StatusForbidden, "FORBIDDEN", "Admin access required")
		}
	})
	auditLog := servermiddleware.AuditLogMiddleware(func(c *gin.Context) {
		auditCalls++
		c.Next()
	})
	RegisterAdminRoutes(router.Group("/api/v1"), handlers, adminAuth, auditLog, nil, nil, servermiddleware.NewPanelRateLimiter(nil, nil))

	for _, path := range []string{
		"/api/v1/admin/settings/openai/stream-rectifier/adaptive-status",
		"/api/v1/admin/settings/openai/stream-rectifier/adaptive-model-statuses",
	} {
		t.Run(path, func(t *testing.T) {
			for _, tc := range []struct {
				name       string
				auth       string
				wantStatus int
			}{
				{name: "unauthenticated", wantStatus: http.StatusUnauthorized},
				{name: "non-admin", auth: "Bearer user", wantStatus: http.StatusForbidden},
			} {
				auditCalls = 0
				recorder := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodGet, path, nil)
				if tc.auth != "" {
					request.Header.Set("Authorization", tc.auth)
				}
				router.ServeHTTP(recorder, request)
				require.Equal(t, tc.wantStatus, recorder.Code)
				require.Zero(t, auditCalls)
			}

			auditCalls = 0
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, path, nil)
			request.Header.Set("Authorization", "Bearer admin")
			router.ServeHTTP(recorder, request)
			require.NotEqual(t, http.StatusUnauthorized, recorder.Code)
			require.NotEqual(t, http.StatusForbidden, recorder.Code)
			require.Equal(t, 1, auditCalls)
		})
	}
}
