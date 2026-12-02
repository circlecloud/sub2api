package routes

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCompositeGenerationRoutesCaptureBeforeRewriteAndUseFirstCompatibleCandidate(t *testing.T) {
	for _, path := range []string{"/v1/messages", "/messages", "/v1/chat/completions", "/chat/completions", "/v1/responses", "/responses", "/backend-api/codex/responses"} {
		t.Run(path, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			endpoint := compositeRouteEndpointForPath(path)
			resolver := service.NewCompositeRouteResolver(compositeRouteRepoStub{routes: []service.CompositeModelRoute{
				{ID: 1, GroupID: 1, PublicModel: "public-alias", MatchType: service.CompositeRouteMatchExact, Endpoint: endpoint, TargetPlatform: service.PlatformTypeSafe, UpstreamModel: "jev-native", Priority: 1, Enabled: true},
				{ID: 2, GroupID: 1, PublicModel: "public-alias", MatchType: service.CompositeRouteMatchExact, Endpoint: endpoint, TargetPlatform: service.PlatformAnthropic, UpstreamModel: "claude-compatible", Priority: 2, Enabled: true},
			}})
			router := gin.New()
			router.Use(func(c *gin.Context) {
				group := &service.Group{ID: 1, Platform: service.PlatformComposite, Status: service.StatusActive, Hydrated: true}
				c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{Group: group, GroupID: &group.ID})
				c.Next()
			})
			router.Use(compositeTargetPlatformMiddleware(resolver))
			router.POST(path, func(c *gin.Context) {
				model, captured := handler.CompositePlatformRequestModel(c)
				require.True(t, captured)
				require.Equal(t, "public-alias", model)
				platform, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context())
				require.True(t, ok)
				require.Equal(t, service.PlatformAnthropic, platform)
				wire, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.Equal(t, "claude-compatible", gjson.GetBytes(wire, "model").String())
				c.Status(http.StatusNoContent)
			})
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"public-alias","input":"original"}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusNoContent, w.Code)
		})
	}
}

func TestCompositeGeminiPreselectionKeepsGroupWithLaterCompatibleCandidate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	resolver := service.NewCompositeRouteResolver(compositeRouteRepoStub{routes: []service.CompositeModelRoute{
		{ID: 1, GroupID: 1, PublicModel: "public-alias", MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointGemini, TargetPlatform: service.PlatformOpenAI, UpstreamModel: "gpt-incompatible", Priority: 1, Enabled: true},
		{ID: 2, GroupID: 1, PublicModel: "public-alias", MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointGemini, TargetPlatform: service.PlatformAntigravity, UpstreamModel: "claude-incompatible", Priority: 2, Enabled: true},
		{ID: 3, GroupID: 1, PublicModel: "public-alias", MatchType: service.CompositeRouteMatchExact, Endpoint: service.CompositeRouteEndpointGemini, TargetPlatform: service.PlatformGemini, UpstreamModel: "gemini-compatible", Priority: 3, Enabled: true},
	}})
	router := gin.New()
	router.Use(func(c *gin.Context) {
		first := &service.Group{ID: 1, Platform: service.PlatformComposite, Status: service.StatusActive, Hydrated: true}
		second := &service.Group{ID: 2, Platform: service.PlatformGemini, Status: service.StatusActive, Hydrated: true}
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{Group: first, GroupID: &first.ID})
		c.Set(string(servermiddleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: first}, {Group: second, SortOrder: 1}})
		c.Next()
	})
	router.Use(geminiModelsGroupMiddleware(resolver), compositeGeminiTargetPlatformMiddleware(resolver))
	router.POST("/v1beta/models/*modelAction", func(c *gin.Context) {
		key, _ := servermiddleware.GetAPIKeyFromContext(c)
		require.Equal(t, int64(1), key.Group.ID)
		platform, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context())
		require.True(t, ok)
		require.Equal(t, service.PlatformGemini, platform)
		model, captured := handler.CompositePlatformRequestModel(c)
		require.True(t, captured)
		require.Equal(t, "public-alias", model)
		wire, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		require.JSONEq(t, `{"contents":[{"parts":[{"text":"hello"}]}]}`, string(wire))
		c.Status(http.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/public-alias:generateContent", strings.NewReader(`{"contents":[{"parts":[{"text":"hello"}]}]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code)
}

type compositeGenerationReadErrorReader struct {
	err        error
	beforeRead func()
}

func (r compositeGenerationReadErrorReader) Read([]byte) (int, error) {
	if r.beforeRead != nil {
		r.beforeRead()
	}
	return 0, r.err
}

func TestCompositeGenerationCapturePreservesRequestBodyReadErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, route := range []struct {
		name, pattern, path, platform string
		middleware                    gin.HandlerFunc
	}{
		{"responses", "/v1/responses", "/v1/responses", service.PlatformOpenAI, compositeTargetPlatformMiddleware(nil)},
		{"gemini", "/v1beta/models/*modelAction", "/v1beta/models/public-alias:generateContent", service.PlatformGemini, compositeGeminiTargetPlatformMiddleware(nil)},
	} {
		for _, platform := range []string{route.platform, service.PlatformComposite} {
			for _, tc := range []struct {
				name             string
				budgetLimit      int64
				bodyLimit        int64
				readErr          error
				cancelBeforeRead bool
				cancelDuringRead bool
				wantStatus       int
				wantMessage      string
				wantRetryAfter   string
			}{
				{name: "budget", budgetLimit: 8, wantStatus: http.StatusServiceUnavailable, wantMessage: "Request body buffering capacity is exhausted; retry later", wantRetryAfter: "1"},
				{name: "timeout", readErr: &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}, wantStatus: http.StatusRequestTimeout, wantMessage: "Timed out reading request body"},
				// An HTTP/1 read deadline also cancels the request context. It
				// must still be reported as a timeout, not a client cancellation.
				{name: "timeout_with_cancellation", readErr: &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}, cancelDuringRead: true, wantStatus: http.StatusRequestTimeout, wantMessage: "Timed out reading request body"},
				{name: "cancel_before_read", cancelBeforeRead: true, wantStatus: pkghttputil.StatusClientClosedRequest},
				{name: "cancel_during_read", readErr: io.ErrUnexpectedEOF, cancelDuringRead: true, wantStatus: pkghttputil.StatusClientClosedRequest},
				{name: "max_bytes", bodyLimit: 8, wantStatus: http.StatusRequestEntityTooLarge, wantMessage: "Request body too large, limit is 8B"},
				{name: "truncated", readErr: io.ErrUnexpectedEOF, wantStatus: http.StatusBadRequest, wantMessage: "Failed to read request body"},
			} {
				t.Run(route.name+"/"+platform+"/"+tc.name, func(t *testing.T) {
					bodyLimit := tc.bodyLimit
					if bodyLimit == 0 {
						bodyLimit = 4096
					}
					router := gin.New()
					router.Use(servermiddleware.RequestBodyLimit(bodyLimit, pkghttputil.NewBodyMemoryBudget(tc.budgetLimit)))
					router.Use(func(c *gin.Context) {
						group := &service.Group{ID: 1, Platform: platform, Status: service.StatusActive, Hydrated: true}
						c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{Group: group, GroupID: &group.ID})
						c.Next()
					})
					router.Use(route.middleware)
					called := false
					router.POST(route.pattern, func(c *gin.Context) {
						called = true
						c.Status(http.StatusNoContent)
					})
					const body = `{"model":"public-alias","input":"private-body-marker"}`
					req := httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(body))
					ctx, cancel := context.WithCancel(req.Context())
					defer cancel()
					req = req.WithContext(ctx)
					if tc.cancelBeforeRead {
						cancel()
					}
					if tc.readErr != nil {
						reader := compositeGenerationReadErrorReader{err: tc.readErr}
						if tc.cancelDuringRead {
							reader.beforeRead = cancel
						}
						req.Body = io.NopCloser(io.MultiReader(strings.NewReader(body), reader))
					}
					req.Header.Set("Content-Type", "application/json")
					w := httptest.NewRecorder()
					router.ServeHTTP(w, req)
					require.Equal(t, tc.wantStatus, w.Code)
					require.Equal(t, tc.wantRetryAfter, w.Header().Get("Retry-After"))
					require.False(t, called, "failed capture must stop before the route handler")
					if tc.wantStatus == pkghttputil.StatusClientClosedRequest {
						require.Empty(t, w.Body.String(), "cancelled clients must not receive a response body")
					} else {
						require.Equal(t, tc.wantMessage, gjson.Get(w.Body.String(), "error.message").String())
						if tc.wantStatus == http.StatusServiceUnavailable && route.platform == service.PlatformGemini {
							require.Equal(t, int64(tc.wantStatus), gjson.Get(w.Body.String(), "error.code").Int())
						}
					}
					require.NotContains(t, w.Body.String(), "private-body-marker")
				})
			}
		}
	}
}

func TestCompositeGenerationCaptureExcludesBoundAndNonGenerationEndpoints(t *testing.T) {
	for _, request := range []struct{ method, path string }{
		{http.MethodPost, "/v1/messages/count_tokens"}, {http.MethodPost, "/v1/embeddings"},
		{http.MethodGet, "/v1/responses"}, {http.MethodPost, "/v1/images/generations"},
		{http.MethodPost, "/v1beta/models/gemini-2:countTokens"}, {http.MethodPost, "/v1beta/cachedContents"},
	} {
		t.Run(request.method+request.path, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(request.method, request.path, strings.NewReader(`{"model":"public-alias"}`))
			require.True(t, captureCompositeGenerationRequest(c, compositeRouteEndpointForPath(request.path)))
			_, captured := handler.CompositePlatformRequestModel(c)
			require.False(t, captured)
			require.False(t, service.HasCompositeRequestAdmissionScope(c.Request.Context()))
		})
	}
}
