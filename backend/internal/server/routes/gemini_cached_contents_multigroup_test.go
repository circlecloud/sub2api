package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type cachedContentsRouteRepo struct {
	service.GeminiCachedContentRepository
	record *service.GeminiCachedContent
}

func (r *cachedContentsRouteRepo) GetForOwner(_ context.Context, keyID int64, publicID string) (*service.GeminiCachedContent, error) {
	if r.record.APIKeyID != keyID || r.record.PublicID != publicID {
		return nil, service.ErrGeminiCachedContentNotFound
	}
	return r.record, nil
}

// 认证仅注入已验证的候选，其后执行生产选组、白名单和分组合成中间件。
func newCachedContentsMiddlewareRouter(t *testing.T, h *handler.GatewayHandler, candidates []*service.APIKeyGroupSelection, method, path string, expected *service.Group, endpoint gin.HandlerFunc) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/v1beta")
	group.Use(middleware.RequestBodyLimit(1 << 20))
	group.Use(func(c *gin.Context) {
		first := candidates[0]
		key := &service.APIKey{ID: 7, UserID: 3, Group: first.Group, GroupID: &first.Group.ID}
		c.Set(string(middleware.ContextKeyAPIKey), key)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 3})
		c.Set(string(middleware.ContextKeyBillingGroupCandidates), candidates)
		c.Next()
		require.Same(t, first.Group, key.Group)
	})
	group.Use(middleware.GatewayJSONBodyGuard(1<<20, 1<<20))
	group.Use(geminiModelsGroupMiddleware(nil))
	group.Use(geminiCachedContentsGroupMiddleware(h))
	group.Use(middleware.GroupModelAllowlist())
	group.Use(middleware.RejectConflictingRequestFields())
	group.Use(compositeGeminiTargetPlatformMiddleware(nil))
	group.Use(middleware.RequireGroupAssignment(nil, middleware.GoogleErrorWriter))
	group.Handle(method, path, func(c *gin.Context) {
		key, ok := middleware.GetAPIKeyFromContext(c)
		require.True(t, ok)
		require.Same(t, expected, key.Group)
		endpoint(c)
	})
	return router
}

func TestGeminiCachedContentsRouteSelectionBeforeAllowlist(t *testing.T) {
	source, err := os.ReadFile("gateway.go")
	require.NoError(t, err)
	require.Contains(t, string(source), "gemini.Use(middleware.APIKeyAuthWithSubscriptionGoogle(apiKeyService, subscriptionService, cfg))\n\tgemini.Use(jsonBodyGuard)\n\tgemini.Use(geminiModelsGroupMiddleware(compositeResolver))\n\tgemini.Use(geminiCachedContentsGroupMiddleware(h.Gateway))\n\tgemini.Use(groupModelAllowlist)\n\tgemini.Use(rejectConflictingFields)\n\tgemini.Use(compositeGeminiTarget)")
}

func TestGeminiJSONRejectsBeforeNativeGroupSelection(t *testing.T) {
	for _, tc := range []struct{ method, path, url string }{
		{http.MethodPost, "/models/*modelAction", "/v1beta/models/gemini-test:generateContent"},
		{http.MethodPost, "/cachedContents", "/v1beta/cachedContents"},
		{http.MethodPatch, "/cachedContents/:cacheID", "/v1beta/cachedContents/cache-one"},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			first := &service.Group{ID: 1, Platform: service.PlatformOpenAI, Status: service.StatusActive}
			native := &service.Group{ID: 2, Platform: service.PlatformGemini, Status: service.StatusActive}
			called := false
			router := newCachedContentsMiddlewareRouter(t, nil, []*service.APIKeyGroupSelection{{Group: first}, {Group: native}}, tc.method, tc.path, first, func(c *gin.Context) { called = true; c.Status(204) })
			req := httptest.NewRequest(tc.method, tc.url, strings.NewReader(`{"metadata":{"key":1,"key":2},`))
			req.Header.Set("Content-Type", "text/plain")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, 400, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "INVALID_ARGUMENT")
			require.False(t, called)
		})
	}
}

func TestGeminiCachedContentsRouteSelectedGroupAllowlist(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		for _, method := range []string{http.MethodPost, http.MethodGet} {
			name := method + "/blocked"
			if allowed {
				name = method + "/allowed"
			}
			t.Run(name, func(t *testing.T) {
				first := &service.Group{ID: 1, Platform: service.PlatformOpenAI, Status: service.StatusActive}
				gemini := &service.Group{ID: 4, Platform: service.PlatformGemini, Status: service.StatusActive}
				first.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"gemini-3.8-flash"}}
				gemini.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"other-model"}}
				if allowed {
					first.ModelAllowlist, gemini.ModelAllowlist = gemini.ModelAllowlist, first.ModelAllowlist
				}
				subscription := &service.UserSubscription{ID: 44, GroupID: gemini.ID}
				candidates := []*service.APIKeyGroupSelection{
					{Group: first},
					{Group: &service.Group{ID: 2, Platform: service.PlatformComposite, Status: service.StatusActive}},
					{Group: &service.Group{ID: 3, Platform: service.PlatformGemini, Status: service.StatusDisabled}},
					{Group: gemini, Subscription: subscription},
				}
				called := false
				router := newCachedContentsMiddlewareRouter(t, nil, candidates, method, "/cachedContents", gemini, func(c *gin.Context) {
					called = true
					actual, ok := middleware.GetSubscriptionFromContext(c)
					require.True(t, ok)
					require.Same(t, subscription, actual)
					c.Status(http.StatusNoContent)
				})
				req := httptest.NewRequest(method, "/v1beta/cachedContents?model=gemini-3.8-flash", strings.NewReader(`{"model":"models/gemini-3.8-flash"}`))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, allowed, called)
				if allowed {
					require.Equal(t, http.StatusNoContent, rec.Code)
				} else {
					require.Equal(t, http.StatusNotFound, rec.Code)
					require.Contains(t, rec.Body.String(), "not available for this group")
				}
			})
		}
	}
}

func TestGeminiCachedContentsRouteOwnedResourceAfterAllowlistChange(t *testing.T) {
	for _, tc := range []struct {
		name, original, allowed string
	}{
		{"public alias retained", "public-flash", "public-flash"},
		{"public alias removed", "public-flash", "gemini-3.8-flash"},
		{"all cached models removed", "public-flash", "other-model"},
		{"legacy model removed", "", "other-model"},
	} {
		for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
			t.Run(tc.name+"/"+method, func(t *testing.T) {
				first := &service.Group{ID: 1, Platform: service.PlatformOpenAI, Status: service.StatusActive}
				owner := &service.Group{ID: 42, Platform: service.PlatformGemini, Status: service.StatusActive,
					ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{tc.allowed}}}
				repo := &cachedContentsRouteRepo{record: &service.GeminiCachedContent{
					PublicID: "owned", APIKeyID: 7, GroupID: 42, Model: "gemini-3.8-flash", ExpireTime: time.Now().Add(time.Hour),
					ChannelUsage: service.ChannelUsageFields{OriginalModel: tc.original},
				}}
				svc := service.NewGeminiCachedContentService(repo, nil, nil)
				h := handler.ProvideGatewayHandler(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, svc, nil)
				router := newCachedContentsMiddlewareRouter(t, h, []*service.APIKeyGroupSelection{
					{Group: first}, {Group: owner},
				}, method, "/cachedContents/:cacheID", owner, func(c *gin.Context) {
					if method == http.MethodGet {
						h.GeminiCachedContentsGet(c)
					} else {
						c.Status(http.StatusOK)
					}
				})
				req := httptest.NewRequest(method, "/v1beta/cachedContents/owned", strings.NewReader(`{"ttl":"60s"}`))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			})
		}
	}
}

func TestGeminiCachedContentsRouteOwnerGroupAfterAllowlistChange(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
			name := method + "/model removed"
			if allowed {
				name = method + "/model retained"
			}
			t.Run(name, func(t *testing.T) {
				first := &service.Group{ID: 1, Platform: service.PlatformOpenAI, Status: service.StatusActive}
				other := &service.Group{ID: 2, Platform: service.PlatformGemini, Status: service.StatusActive}
				owner := &service.Group{ID: 42, Platform: service.PlatformGemini, Status: service.StatusActive}
				first.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"gemini-3.8-flash"}}
				owner.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"other-model"}}
				if allowed {
					first.ModelAllowlist, owner.ModelAllowlist = owner.ModelAllowlist, first.ModelAllowlist
				}
				other.ModelAllowlist = first.ModelAllowlist
				repo := &cachedContentsRouteRepo{record: &service.GeminiCachedContent{
					PublicID: "owned", APIKeyID: 7, GroupID: 42, Model: "gemini-3.8-flash", ExpireTime: time.Now().Add(time.Hour),
				}}
				svc := service.NewGeminiCachedContentService(repo, nil, nil)
				h := handler.ProvideGatewayHandler(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, svc, nil)
				called := false
				router := newCachedContentsMiddlewareRouter(t, h, []*service.APIKeyGroupSelection{
					{Group: first}, {Group: other}, {Group: owner},
				}, method, "/cachedContents/:cacheID", owner, func(c *gin.Context) {
					called = true
					if method == http.MethodGet {
						h.GeminiCachedContentsGet(c)
					} else {
						c.Status(http.StatusOK)
					}
				})
				// 既有资源按归属访问；白名单收紧后仍可读取、修改 TTL 和删除。
				req := httptest.NewRequest(method, "/v1beta/cachedContents/owned", strings.NewReader(`{"ttl":"60s"}`))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.True(t, called)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			})
		}
	}
}
