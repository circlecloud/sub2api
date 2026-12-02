//go:build unit

package handler

import (
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGeminiCachedContentsResourceSelectsOwnerGroup(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			repo := &geminiCachedContentHandlerRepoStub{}
			seedGeminiCachedContent(repo, "owned", 7, time.Now().Add(time.Hour))
			h := newGeminiCachedContentHandlerForTest(repo)
			key := geminiCachedContentTestAPIKey(service.PlatformOpenAI)
			key.Group.ID = 10
			key.GroupID = &key.Group.ID
			firstGemini := &service.Group{ID: 20, Platform: service.PlatformGemini, Status: service.StatusActive}
			owner := &service.Group{ID: 42, Platform: service.PlatformGemini, Status: service.StatusActive}
			subscription := &service.UserSubscription{ID: 99, GroupID: owner.ID}
			selection := &service.APIKeyGroupSelection{Group: owner, Subscription: subscription}
			c, rec := newGeminiCachedContentTestContext(method, "/v1beta/cachedContents/owned", key)
			c.Params = gin.Params{{Key: "cacheID", Value: "owned"}}
			c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
				{Group: key.Group}, {Group: firstGemini}, selection,
			})
			selected, _, _, ok := h.geminiCachedContentsPreamble(c, "test")
			require.True(t, ok, rec.Body.String())
			require.Same(t, owner, selected.Group)
			require.Equal(t, owner.ID, *selected.GroupID)
			actual, ok := middleware.GetSubscriptionFromContext(c)
			require.True(t, ok)
			require.Same(t, subscription, actual)
			require.Same(t, owner, c.Request.Context().Value(ctxkey.Group))
			require.Equal(t, int64(10), *key.GroupID)
			if method == http.MethodGet {
				h.GeminiCachedContentsGet(c)
				require.Equal(t, http.StatusOK, rec.Code)
				require.Contains(t, rec.Body.String(), "cachedContents/owned")
			}
		})
	}
}

func TestGeminiCachedContentsOwnedResourceAfterAllowlistChange(t *testing.T) {
	for _, original := range []string{"", "public-flash"} {
		t.Run("original="+original, func(t *testing.T) {
			env := newCachedBillingEnv(t, 500, 900)
			env.seed(time.Now().Add(time.Hour))
			env.repo.records["abc"].ChannelUsage.OriginalModel = original
			env.group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"other-model"}}
			params := gin.Params{{Key: "cacheID", Value: "abc"}}

			rec := env.serve(http.MethodGet, "/v1beta/cachedContents/abc", "", params, env.h.GeminiCachedContentsGet)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "cachedContents/abc")

			rec = env.patch()
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, 1, env.upstream.methodCalls(http.MethodPatch))
			require.Len(t, env.waitForUsage(t, 1), 1)

			rec = env.serve(http.MethodDelete, "/v1beta/cachedContents/abc", "", params, env.h.GeminiCachedContentsDelete)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, 1, env.upstream.methodCalls(http.MethodDelete))
			require.Equal(t, []int64{100}, env.repo.deleted)
		})
	}
}

func TestGeminiCachedContentsResourcePreservesOwnerBoundary(t *testing.T) {
	for _, tc := range []struct {
		name     string
		keyID    int64
		groupID  int64
		platform string
		status   string
		expired  bool
	}{
		{name: "other key", keyID: 8, groupID: 42, platform: service.PlatformGemini, status: service.StatusActive},
		{name: "group not authorized", keyID: 7, groupID: 43, platform: service.PlatformGemini, status: service.StatusActive},
		{name: "inactive group", keyID: 7, groupID: 42, platform: service.PlatformGemini, status: service.StatusDisabled},
		{name: "composite group", keyID: 7, groupID: 42, platform: service.PlatformComposite, status: service.StatusActive},
		{name: "expired", keyID: 7, groupID: 42, platform: service.PlatformGemini, status: service.StatusActive, expired: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &geminiCachedContentHandlerRepoStub{}
			expire := time.Now().Add(time.Hour)
			if tc.expired {
				expire = time.Now().Add(-time.Hour)
			}
			seedGeminiCachedContent(repo, "owned", tc.keyID, expire)
			h := newGeminiCachedContentHandlerForTest(repo)
			key := geminiCachedContentTestAPIKey(service.PlatformGemini)
			for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
				c, rec := newGeminiCachedContentTestContext(method, "/v1beta/cachedContents/owned", key)
				c.Params = gin.Params{{Key: "cacheID", Value: "owned"}}
				c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
					{Group: &service.Group{ID: tc.groupID, Platform: tc.platform, Status: tc.status}},
				})
				_, _, _, ok := h.geminiCachedContentsPreamble(c, "test")
				require.False(t, ok)
				require.Equal(t, http.StatusForbidden, rec.Code)
				require.Contains(t, rec.Body.String(), service.GeminiCachedContentNotFoundMessage)
			}
		})
	}
}
