package server_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/server/routes"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAIImagesPreuploadRoutesAreRegistered(t *testing.T) {
	router := newOpenAIImagesPreuploadRoutesTestRouter(service.PlatformOpenAI)

	for _, path := range []string{"/v1/images/preuploads", "/images/preuploads"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"gpt-image-2","images":[]}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)

		// The fixture omits the auth subject so the handler returns before using dependencies.
		require.Equalf(t, http.StatusInternalServerError, w.Code, "path=%s body=%s", path, w.Body.String())
		require.JSONEq(t, `{"error":{"type":"api_error","message":"User context not found"}}`, w.Body.String(), "path=%s", path)
	}
}

func TestOpenAIImagesPreuploadRoutesRejectNonOpenAIGroup(t *testing.T) {
	router := newOpenAIImagesPreuploadRoutesTestRouter(service.PlatformAnthropic)

	for _, path := range []string{"/v1/images/preuploads", "/images/preuploads"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"gpt-image-2","images":[]}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)

		require.Equalf(t, http.StatusNotFound, w.Code, "path=%s body=%s", path, w.Body.String())
		require.Contains(t, w.Body.String(), "Images API is not supported")
	}
}

func newOpenAIImagesPreuploadRoutesTestRouter(platform string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	groupID := int64(1)
	routes.RegisterGatewayRoutes(
		router,
		&handler.Handlers{
			Gateway:       &handler.GatewayHandler{},
			OpenAIGateway: &handler.OpenAIGatewayHandler{},
		},
		servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
			c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{
				GroupID: &groupID,
				Group:   &service.Group{Platform: platform},
			})
			c.Next()
		}),
		nil,
		nil,
		nil,
		nil,
		nil,
		&config.Config{Gateway: config.GatewayConfig{MaxBodySize: 1 << 20}},
	)
	return router
}
