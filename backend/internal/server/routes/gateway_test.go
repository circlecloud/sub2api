package routes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newGatewayRoutesTestRouter(platform ...string) *gin.Engine {
	return newGatewayRoutesTestRouterWithConfig(&config.Config{
		Gateway: config.GatewayConfig{
			MaxBodySize:     1024 * 1024,
			TextMaxBodySize: 1024 * 1024,
		},
	}, platform...)
}

func newGatewayRoutesTestRouterWithConfig(cfg *config.Config, platform ...string) *gin.Engine {
	groupPlatform := service.PlatformOpenAI
	if len(platform) > 0 && platform[0] != "" {
		groupPlatform = platform[0]
	}
	return newGatewayRoutesTestRouterWithPlatformAndConfig(groupPlatform, cfg)
}

func newGatewayRoutesTestRouterWithPlatform(platform string) *gin.Engine {
	return newGatewayRoutesTestRouterWithPlatformAndConfig(platform, &config.Config{})
}

func newGatewayRoutesTestRouterWithPlatformAndConfig(platform string, cfg *config.Config) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	if cfg == nil {
		cfg = &config.Config{}
	}
	if platform == "" {
		platform = service.PlatformOpenAI
	}

	RegisterGatewayRoutes(
		router,
		newGatewayRoutesTestHandlers(cfg),
		servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
			groupID := int64(1)
			c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{
				ID:      1,
				GroupID: &groupID,
				Group:   &service.Group{ID: groupID, Platform: platform},
				User:    &service.User{ID: 1, Concurrency: 1},
			})
			c.Set(string(servermiddleware.ContextKeyUser), servermiddleware.AuthSubject{UserID: 1, Concurrency: 1})
			c.Next()
		}),
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
	)

	return router
}

func newGatewayRoutesTestHandlers(cfg *config.Config) *handler.Handlers {
	concurrencyService := service.NewConcurrencyService(gatewayRoutesConcurrencyCacheStub{})
	billingCacheService := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg)
	gatewayService := service.NewOpenAIGatewayService(
		gatewayRoutesAccountRepoStub{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		concurrencyService,
		service.NewBillingService(cfg, nil),
		nil,
		billingCacheService,
		nil,
		&service.DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	openAIGateway := handler.NewOpenAIGatewayHandler(gatewayService, nil, concurrencyService, billingCacheService, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
	return &handler.Handlers{
		Gateway:       &handler.GatewayHandler{},
		OpenAIGateway: openAIGateway,
		AsyncImage:    handler.NewAsyncImageHandler(nil, openAIGateway),
		BatchImage:    handler.NewBatchImageHandler(nil, nil, nil),
	}
}

func TestGatewayRoutesKiroMessagesUsesNativeHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	h := newGatewayRoutesTestHandlers(cfg)
	h.OpenAIGateway = nil
	router := gin.New()
	RegisterGatewayRoutes(router, h, servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
		group := &service.Group{ID: 1, Platform: service.PlatformKiro}
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: 1, GroupID: &group.ID, Group: group})
		c.Set(string(servermiddleware.ContextKeyUser), servermiddleware.AuthSubject{UserID: 1, Concurrency: 1})
		c.Next()
	}), nil, nil, nil, nil, nil, cfg)
	for _, path := range []string{"/v1/messages", "/messages"} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Contains(t, rec.Body.String(), "Request body is empty", "Kiro must reach the native Messages parser")
		})
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", nil))
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Contains(t, rec.Body.String(), "Token counting is not supported")
}

func TestGatewayRoutesOpenAIResponsesCompactPathIsRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter()

	for _, path := range []string{
		"/v1/responses/compact",
		"/responses/compact",
		"/backend-api/codex/responses",
		"/backend-api/codex/responses/compact",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"gpt-5"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should hit OpenAI responses handler", path)
	}
}

func TestGatewayRoutesOpenAIAlphaSearchPathsAreRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter()
	registered := make(map[string]bool)
	for _, route := range router.Routes() {
		if route.Method == http.MethodPost {
			registered[route.Path] = true
		}
	}

	for _, path := range []string{
		"/v1/alpha/search",
		"/alpha/search",
		"/backend-api/codex/alpha/search",
	} {
		require.True(t, registered[path], "POST %s should be registered", path)
	}
}

func TestGatewayRoutesAlphaSearchRejectsUnsupportedGroup(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformGrok)
	req := httptest.NewRequest(http.MethodPost, "/v1/alpha/search", strings.NewReader(`{"model":"gpt-5.6-sol"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), "only available for OpenAI and Composite groups")
}

func TestGatewayRoutesAlphaSearchAllowsCompositeGroup(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformComposite)
	req := httptest.NewRequest(http.MethodPost, "/v1/alpha/search", strings.NewReader(`{"model":"gpt-5.6-sol"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	require.NotEqual(t, http.StatusNotFound, w.Code)
	require.NotContains(t, w.Body.String(), "only available for OpenAI and Composite groups")
}

func TestGatewayRoutesOpenAIImagesPathsAreRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter()

	for _, path := range []string{
		"/v1/images/generations",
		"/v1/images/edits",
		"/images/generations",
		"/images/edits",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"gpt-image-2","prompt":"draw a cat"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should hit OpenAI images handler", path)
	}
}

func TestGatewayRoutesAsyncImagesPathsAreRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter()
	registered := make(map[string]bool)
	for _, route := range router.Routes() {
		registered[route.Method+" "+route.Path] = true
	}

	for _, route := range []string{
		"POST /v1/images/generations/async",
		"POST /v1/images/edits/async",
		"GET /v1/images/tasks/:task_id",
		"POST /images/generations/async",
		"POST /images/edits/async",
		"GET /images/tasks/:task_id",
	} {
		require.True(t, registered[route], "%s should be registered", route)
	}
}

func TestGatewayRoutesGrokImagesAndVideosPathsAreRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformGrok)

	for _, path := range []string{
		"/v1/images/generations",
		"/v1/images/edits",
		"/images/generations",
		"/images/edits",
		"/v1/videos/generations",
		"/v1/videos",
		"/videos",
		"/videos/generations",
		"/v1/videos/edits",
		"/videos/edits",
		"/v1/videos/extensions",
		"/videos/extensions",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"grok-imagine","prompt":"draw a cat"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should hit Grok media handler", path)
		require.NotContains(t, w.Body.String(), "not supported for this platform")
	}

	for _, path := range []string{
		"/v1/videos/request-123",
		"/videos/request-123",
		"/v1/videos/generations/request-123",
		"/videos/generations/request-123",
		"/v1/videos/edits/request-123",
		"/videos/edits/request-123",
		"/v1/videos/extensions/request-123",
		"/videos/extensions/request-123",
		"/v1/videos/request-123/content",
		"/videos/request-123/content",
		"/v1/videos/generations/request-123/content",
		"/videos/generations/request-123/content",
		"/v1/videos/edits/request-123/content",
		"/videos/edits/request-123/content",
		"/v1/videos/extensions/request-123/content",
		"/videos/extensions/request-123/content",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should hit Grok video handler", path)
		require.NotContains(t, w.Body.String(), "not supported for this platform")
	}
}

func TestGatewayRoutesGrokCustomVoiceCRUDPathsAreRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformGrok)
	registered := make(map[string]bool)
	for _, route := range router.Routes() {
		registered[route.Method+" "+route.Path] = true
	}
	for _, route := range []string{
		"POST /v1/custom-voices",
		"GET /v1/custom-voices",
		"GET /v1/custom-voices/:voice_id",
		"PATCH /v1/custom-voices/:voice_id",
		"DELETE /v1/custom-voices/:voice_id",
		"GET /v1/custom-voices/:voice_id/audio",
		"POST /custom-voices",
		"GET /custom-voices",
		"GET /custom-voices/:voice_id",
		"PATCH /custom-voices/:voice_id",
		"DELETE /custom-voices/:voice_id",
		"GET /custom-voices/:voice_id/audio",
	} {
		require.True(t, registered[route], "%s should be registered", route)
	}
}

func TestGrokCustomVoiceEndpointUsesRouteTemplateNotRawPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	var got string
	capture := func(c *gin.Context) {
		got = grokCustomVoiceEndpoint(c)
		c.Status(http.StatusOK)
	}
	router.GET("/v1/custom-voices/:voice_id/audio", capture)
	router.GET("/v1/custom-voices/:voice_id", capture)

	for _, tc := range []struct {
		path string
		want string
	}{
		{path: "/v1/custom-voices/voice-123", want: "custom-voices/voice-123"},
		{path: "/v1/custom-voices/voice-123/audio", want: "custom-voices/voice-123/audio"},
		// A voice literally named "audio" matches /:voice_id, not /:voice_id/audio.
		// A raw-path suffix check would turn this profile lookup into an audio download.
		{path: "/v1/custom-voices/audio", want: "custom-voices/audio"},
		{path: "/v1/custom-voices/audio/audio", want: "custom-voices/audio/audio"},
	} {
		got = ""
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, "path=%s", tc.path)
		require.Equal(t, tc.want, got, "path=%s", tc.path)
	}
}

func TestGatewayRoutesCompositeVideoLookupsUseGrokHandler(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformComposite)

	for _, path := range []string{
		"/v1/videos/request-123",
		"/videos/request-123",
		"/v1/videos/request-123/content",
		"/videos/request-123/content",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should hit Grok video lookup handler", path)
		require.NotContains(t, w.Body.String(), "not supported for this platform")
	}
}

func TestGatewayRoutesCompositeMessagesWithGrokModelUsesOpenAIGateway(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformComposite)

	for _, path := range []string{"/v1/messages", "/messages"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"grok-4.3","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)

		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s", path)
		require.NotContains(t, w.Body.String(), "not supported", "path=%s", path)
		require.NotContains(t, w.Body.String(), "OpenAI-compatible endpoint", "path=%s", path)
		require.NotContains(t, w.Body.String(), "composite groups", "path=%s", path)
	}
}

func TestGatewayRoutesCompositeChatCompletionsWithGrokModelUsesOpenAIGateway(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformComposite)

	for _, path := range []string{"/v1/chat/completions", "/chat/completions"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"grok-4.3","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)

		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s", path)
		require.NotContains(t, w.Body.String(), "not supported")
		require.NotContains(t, w.Body.String(), "OpenAI-compatible endpoint")
		require.NotContains(t, w.Body.String(), "composite groups")
	}
}

func TestGatewayRoutesNonGrokVideosAreRejectedAtPlatformGate(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformOpenAI)

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/v1/videos/generations", `{"model":"grok-imagine-video-1.5","prompt":"waves"}`},
		{http.MethodPost, "/v1/videos", `{"model":"grok-imagine-video-1.5","prompt":"waves"}`},
		{http.MethodPost, "/videos", `{"model":"grok-imagine-video-1.5","prompt":"waves"}`},
		{http.MethodPost, "/videos/generations", `{"model":"grok-imagine-video-1.5","prompt":"waves"}`},
		{http.MethodPost, "/v1/videos/edits", `{"model":"grok-imagine-video","prompt":"waves","video":{"url":"https://example.com/in.mp4"}}`},
		{http.MethodPost, "/videos/edits", `{"model":"grok-imagine-video","prompt":"waves","video":{"url":"https://example.com/in.mp4"}}`},
		{http.MethodPost, "/v1/videos/extensions", `{"model":"grok-imagine-video","prompt":"waves","video":{"url":"https://example.com/in.mp4"}}`},
		{http.MethodPost, "/videos/extensions", `{"model":"grok-imagine-video","prompt":"waves","video":{"url":"https://example.com/in.mp4"}}`},
		{http.MethodGet, "/v1/videos/request-123", ""},
		{http.MethodGet, "/videos/request-123", ""},
		{http.MethodGet, "/v1/videos/generations/request-123", ""},
		{http.MethodGet, "/videos/generations/request-123", ""},
		{http.MethodGet, "/v1/videos/edits/request-123", ""},
		{http.MethodGet, "/videos/edits/request-123", ""},
		{http.MethodGet, "/v1/videos/extensions/request-123", ""},
		{http.MethodGet, "/videos/extensions/request-123", ""},
		{http.MethodGet, "/v1/videos/request-123/content", ""},
		{http.MethodGet, "/videos/request-123/content", ""},
		{http.MethodGet, "/v1/videos/generations/request-123/content", ""},
		{http.MethodGet, "/videos/generations/request-123/content", ""},
		{http.MethodGet, "/v1/videos/edits/request-123/content", ""},
		{http.MethodGet, "/videos/edits/request-123/content", ""},
		{http.MethodGet, "/v1/videos/extensions/request-123/content", ""},
		{http.MethodGet, "/videos/extensions/request-123/content", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, "method=%s path=%s", tc.method, tc.path)
		require.Contains(t, w.Body.String(), "Videos API is not supported for this platform")
	}
}

func TestGatewayRoutesCompositeVideoGenerationAllowed(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformComposite)

	req := httptest.NewRequest(http.MethodPost, "/v1/videos/generations", strings.NewReader(`{"model":"grok-imagine-video-1.5","prompt":"waves"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.NotEqual(t, http.StatusNotFound, w.Code)
	require.NotContains(t, w.Body.String(), "not supported")
}

func TestGatewayRoutesCompositeOpenAIOnlyEndpointsRequireOpenAITarget(t *testing.T) {
	router := newGatewayRoutesTestRouterWithPlatformAndConfig(service.PlatformComposite, &config.Config{
		RunMode: config.RunModeSimple,
		Gateway: config.GatewayConfig{
			MaxBodySize:     1024 * 1024,
			TextMaxBodySize: 1024 * 1024,
		},
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"gemini-2.5-pro","input":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code)

	req = httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"text-embedding-3-small","input":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.NotEqual(t, http.StatusNotFound, w.Code)
}

func TestGatewayRoutesGrokAllowsCLICompatibilityEntrypoints(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformGrok)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1/messages"},
		{http.MethodPost, "/v1/chat/completions"},
		{http.MethodPost, "/chat/completions"},
		{http.MethodGet, "/v1/responses"},
		{http.MethodGet, "/responses"},
		{http.MethodGet, "/backend-api/codex/responses"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"model":"grok"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "method=%s path=%s", tc.method, tc.path)
		require.NotContains(t, w.Body.String(), "not supported for Grok groups")
	}

	countTokensRouter := newGatewayRoutesTestRouterWithConfig(&config.Config{
		Gateway: config.GatewayConfig{MaxBodySize: 1024 * 1024},
	}, service.PlatformGrok)
	for _, path := range []string{"/v1/messages/count_tokens", "/messages/count_tokens"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"grok","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		countTokensRouter.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, "path=%s", path)
		var response struct {
			InputTokens int `json:"input_tokens"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response), "path=%s", path)
		require.Positive(t, response.InputTokens, "path=%s", path)
	}

	for _, path := range []string{
		"/v1/responses",
		"/responses",
		"/backend-api/codex/responses",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"grok","input":"hi"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should still reach Responses handler", path)
	}
}

// TestGatewayRoutesResponsesSubpathRejectsNonConformingSubpaths 端到端锁定不变式：
// /responses/*subpath 的子路径会被转发到上游同名端点之后，因此不合规的子路径必须
// 在入口就被拒绝，不得进入调度与转发流程。
func TestGatewayRoutesResponsesSubpathRejectsNonConformingSubpaths(t *testing.T) {
	router := newGatewayRoutesTestRouter()

	for _, path := range []string{
		"/v1/responses/../../x/y",
		"/v1/responses/..%2f..%2fx/y",
		"/v1/responses/%2e%2e/%2e%2e/x",
		"/responses/%2e%2e%2fx",
		"/backend-api/codex/responses/..%2f..%2fx",
		`/v1/responses/..\..\x`,
		"/v1/responses/%3fa=b",
		"/v1/responses/x%23frag",
		"/v1/responses/compact%2f..",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"gpt-5"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, "path=%s must be rejected at the edge", path)
		require.Contains(t, w.Body.String(), "Unsupported responses subpath", "path=%s", path)
	}
}

func TestGatewayRoutesOpenAICountTokensPathIsRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformOpenAI)

	req := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.NotEqual(t, http.StatusNotFound, w.Code)
}

func TestGatewayRoutesOpenAIImagesPathsDoNotRegisterOpenAIPrefix(t *testing.T) {
	router := newGatewayRoutesTestRouter()

	for _, path := range []string{
		"/openai/v1/images/generations",
		"/openai/v1/images/edits",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"gpt-image-2","prompt":"draw a cat"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, "path=%s must remain unregistered", path)
	}
}

func TestGatewayRoutesOpenAIFilesPathIsRegisteredWithoutOpenAIAlias(t *testing.T) {
	router := newGatewayRoutesTestRouter()

	req := httptest.NewRequest(http.MethodPost, "/v1/files", strings.NewReader("--x--\n"))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.NotEqual(t, http.StatusNotFound, w.Code, "/v1/files should hit OpenAI files handler")

	aliasReq := httptest.NewRequest(http.MethodPost, "/openai/v1/files", strings.NewReader("--x--\n"))
	aliasReq.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	aliasW := httptest.NewRecorder()

	router.ServeHTTP(aliasW, aliasReq)
	require.Equal(t, http.StatusNotFound, aliasW.Code, "/openai/v1/files must remain unregistered")
}

func TestGatewayRoutesOpenAIFilesNonOpenAIGroupReturns404(t *testing.T) {
	router := newGatewayRoutesTestRouterWithPlatform(service.PlatformAnthropic)

	req := httptest.NewRequest(http.MethodPost, "/v1/files", strings.NewReader("--x--\n"))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), "Files API is not supported for this platform")
}

func TestGatewayRoutesOpenAIFilesRequestBodyLimitIncludesMultipartOverhead(t *testing.T) {
	// Keep this in sync with service.openAIFileUploadMaxPartSize without exporting
	// the service const: /v1/files allows a 512MB file part plus 1MB multipart overhead.
	require.Equal(t, int64((512<<20)+(1<<20)), openAIFilesRequestBodyLimitBytes)
}

func TestGatewayRoutesOpenAIFilesBypassesGlobalBodyLimit(t *testing.T) {
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Gateway.MaxBodySize = 16
	router := newGatewayRoutesTestRouterWithPlatformAndConfig(service.PlatformOpenAI, cfg)

	body := "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"knowledge.txt\"\r\n\r\nhello files\r\n--x--\r\n"
	req := httptest.NewRequest(http.MethodPost, "/v1/files", strings.NewReader(body))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.Equalf(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	require.Contains(t, w.Body.String(), "purpose")
	require.NotContains(t, w.Body.String(), "Request body too large")
}

func TestGatewayRoutesOpenAIImagesStillUseGlobalBodyLimit(t *testing.T) {
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Gateway.MaxBodySize = 16
	router := newGatewayRoutesTestRouterWithPlatformAndConfig(service.PlatformOpenAI, cfg)

	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","prompt":"draw a cat"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.Equalf(t, http.StatusRequestEntityTooLarge, w.Code, "body=%s", w.Body.String())
	require.Contains(t, w.Body.String(), "Request body too large")
}

func TestGatewayRoutesOpenAIWebTaskPathsAreRegistered(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	router := newGatewayRoutesTestRouter()
	const ownerID = "api_key:1"
	createdTaskCount := 0
	defer waitGatewayRoutesEditableTasksTerminal(t, dataDir, ownerID, &createdTaskCount)

	for _, tc := range []struct {
		method string
		path   string
		body   string
		kind   service.EditableFileTaskKind
	}{
		{method: http.MethodPost, path: "/v1/search", body: `{"query":"latest news"}`},
		{method: http.MethodPost, path: "/v1/ppt/generations", body: `{"prompt":"make a deck"}`, kind: service.EditableFileTaskKindPPT},
		{method: http.MethodPost, path: "/v1/psd/generations", body: `{"prompt":"make a psd","base64_images":["iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="]}`, kind: service.EditableFileTaskKindPSD},
		{method: http.MethodGet, path: "/v1/editable-file-tasks"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should hit OpenAI web task handler", tc.path)
		if tc.kind == "" {
			continue
		}
		if w.Code == http.StatusOK {
			createdTaskCount++
		}
		require.Equalf(t, http.StatusOK, w.Code, "path=%s body=%s", tc.path, w.Body.String())

		var created service.EditableFileTaskPublicView
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
		require.NotEmpty(t, created.ID)
		require.Equal(t, created.ID, created.TaskID)
		require.Equal(t, "editable_file_task", created.Object)
		require.Equal(t, tc.kind, created.Kind)
		require.Equal(t, service.EditableFileTaskStatusQueued, created.Status)
		require.False(t, created.CreatedAt.IsZero())
		require.False(t, created.UpdatedAt.IsZero())
		require.Nil(t, created.Result)
		require.Empty(t, created.Error)

		terminal := waitGatewayRoutesEditableTaskTerminal(t, dataDir, ownerID, created.ID)
		require.Equal(t, created.ID, terminal.ID)
		require.Equal(t, created.ID, terminal.TaskID)
		require.Equal(t, tc.kind, terminal.Kind)
		require.Equal(t, service.EditableFileTaskStatusError, terminal.Status)
		require.Contains(t, terminal.Error, "no available")
		require.Contains(t, terminal.Error, "accounts")
		require.Nil(t, terminal.Result)
	}
}

func waitGatewayRoutesEditableTaskTerminal(t *testing.T, dataDir, ownerID, taskID string) service.EditableFileTask {
	t.Helper()
	var found service.EditableFileTask
	require.Eventually(t, func() bool {
		tasks, missingIDs, err := service.NewEditableFileTaskStore(dataDir).ListByOwner(context.Background(), ownerID, []string{taskID})
		if err != nil || len(missingIDs) != 0 || len(tasks) != 1 {
			return false
		}
		found = tasks[0]
		return found.Status == service.EditableFileTaskStatusSuccess || found.Status == service.EditableFileTaskStatusError
	}, 2*time.Second, 10*time.Millisecond, "editable task %s should reach a terminal status", taskID)
	return found
}

func waitGatewayRoutesEditableTasksTerminal(t *testing.T, dataDir, ownerID string, expectedTaskCount *int) {
	t.Helper()
	require.Eventually(t, func() bool {
		tasks, _, err := service.NewEditableFileTaskStore(dataDir).ListByOwner(context.Background(), ownerID, nil)
		if err != nil || len(tasks) != *expectedTaskCount {
			return false
		}
		for _, task := range tasks {
			if task.Status != service.EditableFileTaskStatusSuccess && task.Status != service.EditableFileTaskStatusError {
				return false
			}
		}
		return true
	}, 2*time.Second, 10*time.Millisecond, "all editable tasks created by the route test should reach terminal statuses")
}

func TestGatewayRoutesEditableFileDownloadIsPublicButRequiresRegisteredArtifact(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)

	artifactDir := filepath.Join(dataDir, "files", "ppt", "task-1")
	require.NoError(t, os.MkdirAll(artifactDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(artifactDir, "answer.txt"), []byte("artifact"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(artifactDir, "debug.txt"), []byte("debug"), 0o644))
	require.NoError(t, service.NewEditableFileTaskStore(dataDir).Upsert(nil, service.EditableFileTask{
		ID:      "task-1",
		OwnerID: "owner-a",
		Kind:    service.EditableFileTaskKindPPT,
		Status:  service.EditableFileTaskStatusSuccess,
		Result:  &service.EditableFileTaskResult{PrimaryURL: "/files/ppt/task-1/answer.txt"},
	}))

	router := newGatewayRoutesTestRouter()

	registered := httptest.NewRequest(http.MethodGet, "/files/ppt/task-1/answer.txt", nil)
	registeredW := httptest.NewRecorder()
	router.ServeHTTP(registeredW, registered)
	require.Equal(t, http.StatusOK, registeredW.Code)
	require.Equal(t, "artifact", strings.TrimSpace(registeredW.Body.String()))

	unregistered := httptest.NewRequest(http.MethodGet, "/files/ppt/task-1/debug.txt", nil)
	unregisteredW := httptest.NewRecorder()
	router.ServeHTTP(unregisteredW, unregistered)
	require.Equal(t, http.StatusNotFound, unregisteredW.Code)
}

func TestGatewayRoutesOpenAIWebTasksRejectKiroOnlyKey(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformKiro)

	for _, tc := range []struct {
		method  string
		path    string
		body    string
		feature string
	}{
		{method: http.MethodPost, path: "/v1/search", body: `{"query":"latest news"}`, feature: "Search API"},
		{method: http.MethodPost, path: "/v1/ppt/generations", body: `{"prompt":"make a deck"}`, feature: "PPT generations API"},
		{method: http.MethodPost, path: "/v1/psd/generations", body: `{"prompt":"make a psd","base64_images":["aW1hZ2U="]}`, feature: "PSD generations API"},
		{method: http.MethodGet, path: "/v1/editable-file-tasks", feature: "Editable file tasks API"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, "path=%s body=%s", tc.path, w.Body.String())
		require.Contains(t, w.Body.String(), tc.feature+" is not supported for this platform")
		require.NotContains(t, w.Body.String(), "Images API")
	}
}

type gatewayRoutesAccountRepoStub struct{}

func (gatewayRoutesAccountRepoStub) Create(context.Context, *service.Account) error { return nil }
func (gatewayRoutesAccountRepoStub) GetByID(context.Context, int64) (*service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) GetByIDs(context.Context, []int64) ([]*service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ExistsByID(context.Context, int64) (bool, error) {
	return false, nil
}
func (gatewayRoutesAccountRepoStub) GetByCRSAccountID(context.Context, string) (*service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ListCRSAccountIDs(context.Context) (map[string]int64, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) FindByExtraField(context.Context, string, any) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) Update(context.Context, *service.Account) error { return nil }
func (gatewayRoutesAccountRepoStub) Delete(context.Context, int64) error            { return nil }
func (gatewayRoutesAccountRepoStub) List(context.Context, pagination.PaginationParams) ([]service.Account, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (gatewayRoutesAccountRepoStub) ListWithFilters(context.Context, pagination.PaginationParams, service.AccountListFilters) ([]service.Account, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (gatewayRoutesAccountRepoStub) ListAllWithFilters(context.Context, service.AccountListFilters) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ListByGroup(context.Context, int64) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ListActive(context.Context) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ListOAuthRefreshCandidates(context.Context) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ListByPlatform(context.Context, string) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) UpdateLastUsed(context.Context, int64) error { return nil }
func (gatewayRoutesAccountRepoStub) BatchUpdateLastUsed(context.Context, map[int64]time.Time) error {
	return nil
}
func (gatewayRoutesAccountRepoStub) SetError(context.Context, int64, string) error     { return nil }
func (gatewayRoutesAccountRepoStub) ClearError(context.Context, int64) error           { return nil }
func (gatewayRoutesAccountRepoStub) SetSchedulable(context.Context, int64, bool) error { return nil }
func (gatewayRoutesAccountRepoStub) AutoPauseExpiredAccounts(context.Context, time.Time) (int64, error) {
	return 0, nil
}
func (gatewayRoutesAccountRepoStub) BindGroups(context.Context, int64, []int64) error { return nil }
func (gatewayRoutesAccountRepoStub) ListSchedulable(context.Context) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ListSchedulableByGroupID(context.Context, int64) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ListSchedulableByPlatform(context.Context, string) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ListSchedulableByGroupIDAndPlatform(context.Context, int64, string) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ListSchedulableByPlatforms(context.Context, []string) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ListSchedulableByGroupIDAndPlatforms(context.Context, int64, []string) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ListSchedulableUngroupedByPlatform(context.Context, string) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ListSchedulableUngroupedByPlatforms(context.Context, []string) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) ListModelAvailabilityCandidates(context.Context, *int64, []string, bool) ([]service.Account, error) {
	return nil, nil
}
func (gatewayRoutesAccountRepoStub) SetRateLimited(context.Context, int64, time.Time) error {
	return nil
}
func (gatewayRoutesAccountRepoStub) SetModelRateLimit(context.Context, int64, string, time.Time, ...string) error {
	return nil
}
func (gatewayRoutesAccountRepoStub) SetOverloaded(context.Context, int64, time.Time) error {
	return nil
}
func (gatewayRoutesAccountRepoStub) SetTempUnschedulable(context.Context, int64, time.Time, string) error {
	return nil
}
func (gatewayRoutesAccountRepoStub) ClearTempUnschedulable(context.Context, int64) error { return nil }
func (gatewayRoutesAccountRepoStub) ClearRateLimit(context.Context, int64) error         { return nil }
func (gatewayRoutesAccountRepoStub) ClearAntigravityQuotaScopes(context.Context, int64) error {
	return nil
}
func (gatewayRoutesAccountRepoStub) ClearModelRateLimits(context.Context, int64) error { return nil }
func (gatewayRoutesAccountRepoStub) ClearModelRateLimit(context.Context, int64, string) error {
	return nil
}
func (gatewayRoutesAccountRepoStub) UpdateSessionWindow(context.Context, int64, *time.Time, *time.Time, string) error {
	return nil
}
func (gatewayRoutesAccountRepoStub) UpdateSessionWindowEnd(context.Context, int64, time.Time) error {
	return nil
}
func (gatewayRoutesAccountRepoStub) UpdateExtra(context.Context, int64, map[string]any) error {
	return nil
}
func (gatewayRoutesAccountRepoStub) BulkUpdate(context.Context, []int64, service.AccountBulkUpdate) (int64, error) {
	return 0, nil
}
func (gatewayRoutesAccountRepoStub) IncrementQuotaUsed(context.Context, int64, float64) error {
	return nil
}
func (gatewayRoutesAccountRepoStub) ResetQuotaUsed(context.Context, int64) error { return nil }
func (gatewayRoutesAccountRepoStub) ResetQuotaUsedAndClearRateLimitCooldown(context.Context, int64) error {
	return nil
}
func (gatewayRoutesAccountRepoStub) RevertProxyFallback(context.Context, int64) error { return nil }
func (gatewayRoutesAccountRepoStub) ListShadowsByParent(context.Context, int64) ([]*service.Account, error) {
	return nil, nil
}

type gatewayRoutesConcurrencyCacheStub struct{}

func (gatewayRoutesConcurrencyCacheStub) AcquireAccountSlot(context.Context, int64, int, string) (bool, error) {
	return true, nil
}
func (gatewayRoutesConcurrencyCacheStub) ReleaseAccountSlot(context.Context, int64, string) error {
	return nil
}
func (gatewayRoutesConcurrencyCacheStub) GetAccountConcurrency(context.Context, int64) (int, error) {
	return 0, nil
}
func (gatewayRoutesConcurrencyCacheStub) GetAccountConcurrencyBatch(context.Context, []int64) (map[int64]int, error) {
	return nil, nil
}
func (gatewayRoutesConcurrencyCacheStub) IncrementAccountWaitCount(context.Context, int64, int) (bool, error) {
	return true, nil
}
func (gatewayRoutesConcurrencyCacheStub) DecrementAccountWaitCount(context.Context, int64) error {
	return nil
}
func (gatewayRoutesConcurrencyCacheStub) GetAccountWaitingCount(context.Context, int64) (int, error) {
	return 0, nil
}
func (gatewayRoutesConcurrencyCacheStub) AcquireUserSlot(context.Context, int64, int, string) (bool, error) {
	return true, nil
}
func (gatewayRoutesConcurrencyCacheStub) ReleaseUserSlot(context.Context, int64, string) error {
	return nil
}
func (gatewayRoutesConcurrencyCacheStub) GetUserConcurrency(context.Context, int64) (int, error) {
	return 0, nil
}
func (gatewayRoutesConcurrencyCacheStub) IncrementWaitCount(context.Context, int64, int) (bool, error) {
	return true, nil
}
func (gatewayRoutesConcurrencyCacheStub) DecrementWaitCount(context.Context, int64) error { return nil }
func (gatewayRoutesConcurrencyCacheStub) GetAccountsLoadBatch(context.Context, []service.AccountWithConcurrency) (map[int64]*service.AccountLoadInfo, error) {
	return nil, nil
}
func (gatewayRoutesConcurrencyCacheStub) GetUsersLoadBatch(context.Context, []service.UserWithConcurrency) (map[int64]*service.UserLoadInfo, error) {
	return nil, nil
}
func (gatewayRoutesConcurrencyCacheStub) CleanupExpiredActiveAccountSlots(context.Context) error {
	return nil
}
func (gatewayRoutesConcurrencyCacheStub) CleanupExpiredAccountSlots(context.Context, int64) error {
	return nil
}
func (gatewayRoutesConcurrencyCacheStub) CleanupExpiredAccountSlotKeys(context.Context) error {
	return nil
}
func (gatewayRoutesConcurrencyCacheStub) CleanupStaleProcessSlots(context.Context, string) error {
	return nil
}
