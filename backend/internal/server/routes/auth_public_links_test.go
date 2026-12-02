package routes

import (
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	handleradmin "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAuthRoutesDoNotRegisterOpenAIPublicLinks(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	v1 := router.Group("/api/v1")

	RegisterAuthRoutes(
		v1,
		&handler.Handlers{
			Auth:    &handler.AuthHandler{},
			Setting: &handler.SettingHandler{},
			Admin: &handler.AdminHandlers{
				OpenAIOAuth: handleradmin.NewOpenAIOAuthHandler(nil, nil, nil),
			},
		},
		servermiddleware.JWTAuthMiddleware(func(c *gin.Context) {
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
			strings.HasPrefix(route.Path, "/api/v1/openai/public-links/"),
			"removed OpenAI public-link route is still registered: %s",
			route.Path,
		)
	}
	require.Contains(t, registeredPaths, "/api/v1/auth/login")
}
