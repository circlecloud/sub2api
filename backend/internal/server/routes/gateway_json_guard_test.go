package routes

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGatewayJSONRouteCoverageMatchesRegistrations(t *testing.T) {
	registered := newGatewayRoutesTestRouter().Routes()
	parameter := regexp.MustCompile(`:[^/]+|\*[^/]+`)
	for _, route := range registered {
		policy, classified := middleware.GatewayJSONRoutePolicy(route.Method, route.Path)
		require.True(t, classified, "register an explicit input contract for %s %s", route.Method, route.Path)
		if policy.Kind == "skip" {
			continue
		}
		t.Run(route.Method+" "+route.Path, func(t *testing.T) {
			called := false
			router := gin.New()
			router.Handle(route.Method, route.Path, middleware.RequestBodyLimit(1<<20), middleware.GatewayJSONBodyGuard(1<<20, 1<<10), middleware.RejectConflictingRequestFields(), func(c *gin.Context) { called = true; c.Status(204) })
			path := parameter.ReplaceAllString(route.Path, "test")
			req := httptest.NewRequest(route.Method, path, strings.NewReader(`{"metadata":{"key":1,"key":1}}`))
			req.Header.Set("Content-Type", "application/octet-stream")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, 400, rec.Code, rec.Body.String())
			require.False(t, called)
			if strings.Contains(route.Path, "/v1beta/") {
				require.Contains(t, rec.Body.String(), "INVALID_ARGUMENT")
			}
			if strings.Contains(route.Path, "/messages") {
				require.Contains(t, rec.Body.String(), `"type":"error"`)
			}
		})
	}
}

func TestGatewayJSONGuardMountedBeforeEveryModelReader(t *testing.T) {
	sourceBytes, err := os.ReadFile("gateway.go")
	require.NoError(t, err)
	source := string(sourceBytes)
	require.Contains(t, source, "jsonBodyGuard := middleware.GatewayJSONBodyGuard(")
	for _, group := range []string{"gateway", "gemini", "antigravityV1", "antigravityV1Beta"} {
		jsonGuard := strings.Index(source, group+".Use(jsonBodyGuard)")
		allowlist := strings.Index(source, group+".Use(groupModelAllowlist)")
		conflict := strings.Index(source, group+".Use(rejectConflictingFields)")
		require.GreaterOrEqual(t, jsonGuard, 0)
		require.Less(t, jsonGuard, allowlist)
		require.Less(t, allowlist, conflict)
	}
	require.Less(t, strings.Index(source, "gemini.Use(jsonBodyGuard)"), strings.Index(source, "gemini.Use(geminiModelsGroupMiddleware"))
	require.Contains(t, source, "r.Handle(method, path, limit, clientRequestID, opsErrorLogger, endpointNorm, gin.HandlerFunc(apiKeyAuth), jsonBodyGuard, groupModelAllowlist, rejectConflictingFields, compositeTarget")
	require.Contains(t, source, "codexDirect.Use(groupBodyLimit, clientRequestID, opsErrorLogger, endpointNorm, gin.HandlerFunc(apiKeyAuth), jsonBodyGuard, groupModelAllowlist, rejectConflictingFields, compositeTarget")
}

func TestGatewayJSONIngressRejectsDuplicateBeforeForwarding(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		for _, contentType := range []string{"", "text/plain", "application/json"} {
			name := contentType
			if enabled {
				name += "/allowlisted"
			}
			t.Run(name, func(t *testing.T) {
				router := newGatewayRoutesTestRouterWithGroup(allowlistGroup(service.PlatformOpenAI, enabled, "gpt-*"))
				for _, path := range []string{"/v1/responses", "/responses", "/responses/compact", "/backend-api/codex/responses", "/v1/chat/completions", "/messages", "/antigravity/v1/messages"} {
					req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"gpt-5","model":"gpt-4.1","messages":[]}`))
					req.Header.Set("Content-Type", contentType)
					rec := httptest.NewRecorder()
					router.ServeHTTP(rec, req)
					require.Equal(t, http.StatusBadRequest, rec.Code, "%s: %s", path, rec.Body.String())
					require.Contains(t, rec.Body.String(), `declares field \"model\" more than once`, path)
				}
			})
		}
	}
}
