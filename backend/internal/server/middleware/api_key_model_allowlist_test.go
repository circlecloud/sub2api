package middleware

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func restrictedModelKey(group *service.Group, models ...string) *service.APIKey {
	return &service.APIKey{Group: group, ModelAllowlist: &service.APIKeyModelAllowlist{Enabled: true, Models: models}}
}

func TestAPIKeyModelAllowlistProtocolPrefixBoundary(t *testing.T) {
	for _, platform := range []string{service.PlatformOpenAI, service.PlatformGemini} {
		for _, tc := range []struct {
			prefix, method, path, body, allowed string
			status                              int
		}{
			{"/v1", http.MethodPost, "/v1/messages", `{"model":"foo"}`, "foo", http.StatusOK},
			{"/v1", http.MethodPost, "/v1/messages", `{"model":"models/foo"}`, "foo", http.StatusNotFound},
			{"/v1", http.MethodPost, "/v1/messages", `{"model":"models/foo"}`, "models/foo", http.StatusOK},
			{"/v1", http.MethodPost, "/v1/messages", `{"model":"foo"}`, "models/foo", http.StatusNotFound},
			{"/v1beta", http.MethodPost, "/v1beta/models/foo:generateContent", `{}`, "foo", http.StatusOK},
			{"/v1beta", http.MethodPost, "/v1beta/models/foo:generateContent", `{"model":"models/foo"}`, "foo", http.StatusOK},
			{"/v1beta", http.MethodPost, "/v1beta/models/foo:generateContent", `{"model":"models/models/foo"}`, "foo", http.StatusNotFound},
			{"/v1beta", http.MethodPost, "/v1beta/models/foo:generateContent", `{}`, "models/foo", http.StatusNotFound},
			{"/v1beta", http.MethodPost, "/v1beta/models/models/foo:generateContent", `{}`, "foo", http.StatusNotFound},
			{"/v1beta", http.MethodPost, "/v1beta/models/models/foo:generateContent", `{}`, "models/foo", http.StatusOK},
			{"/v1beta", http.MethodPost, "/v1beta/models/models/foo:generateContent", `{"model":"models/models/foo"}`, "models/foo", http.StatusOK},
			{"/v1beta", http.MethodGet, "/v1beta/models/foo", ``, "foo", http.StatusOK},
			{"/v1beta", http.MethodPost, "/v1beta/cachedContents", `{"model":"models/models/foo"}`, "foo", http.StatusNotFound},
			{"/v1beta", http.MethodPost, "/v1beta/cachedContents", `{"model":"models/models/foo"}`, "models/foo", http.StatusOK},
			{"/antigravity/v1beta", http.MethodPost, "/antigravity/v1beta/models/foo:generateContent", `{"model":"models/foo"}`, "foo", http.StatusOK},
		} {
			t.Run(platform+tc.path+tc.allowed+tc.body, func(t *testing.T) {
				key := restrictedModelKey(&service.Group{Platform: platform}, tc.allowed)
				router, calls := newGroupModelAllowlistTestRouter(key, tc.prefix)
				router.POST(tc.prefix+"/cachedContents", func(c *gin.Context) { c.Status(http.StatusOK) })
				w := doJSON(t, router, tc.method, tc.path, tc.body)
				require.Equal(t, tc.status, w.Code, w.Body.String())
				if tc.status == http.StatusNotFound {
					require.Empty(t, *calls)
				}
			})
		}
	}
}

func TestAPIKeyModelAllowlistHTTPExactCandidates(t *testing.T) {
	for _, group := range []*service.Group{nil, {Platform: service.PlatformOpenAI}, {ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"*"}}}} {
		for _, tc := range []struct {
			path, body string
			status     int
		}{
			{"/v1/responses", `{"model":"public-model"}`, http.StatusOK},
			{"/v1/responses", `{"model":"other-model"}`, http.StatusNotFound},
			{"/v1/responses", `{"model":"PUBLIC-MODEL"}`, http.StatusNotFound},
			{"/v1/responses", `{"model":"public-model-high"}`, http.StatusNotFound},
			{"/v1/responses", `{"model":"public-model","model":"other-model"}`, http.StatusNotFound},
			{"/v1/responses", `{"model":"public-model","MODEL":"other-model"}`, http.StatusNotFound},
			{"/v1/responses", `{"model":"public-model","session":{"model":"other-model"}}`, http.StatusNotFound},
			{"/v1/live", `{"session":{"model":"public-model"}}`, http.StatusOK},
			{"/v1/live", `{"session":{"model":"public-model","Model":"other-model"}}`, http.StatusNotFound},
			{"/v1/responses", `{}`, http.StatusNotFound},
			{"/v1/images/edits", `{}`, http.StatusNotFound},
			{"/v1/images/edits", `{"session":{"model":"public-model"},"prompt":"cat"}`, http.StatusNotFound},
			{"/v1/models/models/public-model:generateContent", `{"model":"other-model"}`, http.StatusNotFound},
			{"/v1/models/public-model:generateContent", `{}`, http.StatusOK},
		} {
			t.Run(tc.path+tc.body, func(t *testing.T) {
				router, calls := newGroupModelAllowlistTestRouter(restrictedModelKey(group, "public-model"), "/v1")
				w := doJSON(t, router, http.MethodPost, tc.path, tc.body)
				require.Equal(t, tc.status, w.Code, w.Body.String())
				if tc.status == http.StatusNotFound {
					require.Empty(t, *calls)
				}
			})
		}
	}
}

func TestAPIKeyModelAllowlistMultipartAndQueryCandidates(t *testing.T) {
	key := restrictedModelKey(nil, "public-model")
	router, calls := newGroupModelAllowlistTestRouter(key, "/v1")
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "public-model"))
	require.NoError(t, writer.WriteField("model", "other-model"))
	require.NoError(t, writer.Close())
	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Empty(t, *calls)

	w = doJSON(t, router, http.MethodGet, "/v1/realtime?model=public-model&model=other-model", "")
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Empty(t, *calls)
}

func TestAPIKeyModelAllowlistDefaultAndUnknownGeneration(t *testing.T) {
	gin.SetMode(gin.TestMode)
	key := restrictedModelKey(nil, "public-model")
	for _, tc := range []struct{ route, body string }{
		{"/v1/search", `{"model":"public-model","query":"hello"}`},
		{"/v1/ppt/generations", `{"model":"public-model","prompt":"hello"}`},
		{"/v1/psd/generations", `{"model":"public-model","prompt":"hello"}`},
		{"/v1/tts", `{"model":"public-model","input":"hello"}`},
		{"/v1/stt", `{"model":"public-model"}`},
	} {
		router := gin.New()
		router.Use(func(c *gin.Context) { c.Set(string(ContextKeyAPIKey), key) }, GroupModelAllowlist())
		router.POST(tc.route, func(c *gin.Context) { t.Error("unknown effective model reached generation") })
		w := doJSON(t, router, http.MethodPost, tc.route, tc.body)
		require.Equal(t, http.StatusNotFound, w.Code, tc.route)
	}
	key.ModelAllowlist.Models = append(key.ModelAllowlist.Models, service.DefaultOpenAIImageGenerationModel)
	for _, model := range []string{"public-model", "other-model", ""} {
		router := gin.New()
		router.Use(func(c *gin.Context) { c.Set(string(ContextKeyAPIKey), key) }, GroupModelAllowlist())
		router.POST("/v1/images/generations", func(c *gin.Context) {
			if EnforceAPIKeyModelAllowlist(c, model) {
				c.Status(http.StatusNoContent)
			}
		})
		w := doJSON(t, router, http.MethodPost, "/v1/images/generations", `{}`)
		if model == "public-model" {
			require.Equal(t, http.StatusNoContent, w.Code)
		} else {
			require.Equal(t, http.StatusNotFound, w.Code)
		}
	}
}

func TestAPIKeyModelAllowlistResourcesRetainPermissions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set(string(ContextKeyAPIKey), restrictedModelKey(nil, "public-model")) }, GroupModelAllowlist())
	for _, route := range []string{"/v1/images/tasks/:task_id", "/v1/videos/:request_id", "/v1/live/:call_id"} {
		router.GET(route, func(c *gin.Context) { c.Status(http.StatusNoContent) })
	}
	for _, path := range []string{"/v1/images/tasks/task?model=other-model", "/v1/videos/task", "/v1/live/call?model=other-model"} {
		w := doJSON(t, router, http.MethodGet, path, "")
		require.Equal(t, http.StatusNoContent, w.Code, path)
	}
}

func TestAPIKeyModelAllowlistRejectsBeforeGroupRotation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, denied := range []bool{true, false} {
		first := &service.Group{ID: 1, Status: service.StatusActive, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"different"}}}
		second := &service.Group{ID: 2, Status: service.StatusActive}
		state := service.NewAPIKeyGroupRouteState([]*service.Group{first, second})
		candidates := []*service.APIKeyGroupSelection{{Group: first, SortOrder: 0}, {Group: second, SortOrder: 1}}
		for i, candidate := range candidates {
			state.SetSelectionAt(i, candidate)
		}
		key := restrictedModelKey(first, "public-model")
		key.GroupID = &first.ID
		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Set(string(ContextKeyAPIKey), key)
			c.Set(string(ContextKeyBillingGroupRouteState), state)
			c.Set(string(ContextKeyBillingGroupCandidates), candidates)
			c.Set(string(ContextKeyBillingGroupSelection), candidates[0])
		}, GroupModelAllowlist())
		router.POST("/v1/responses", func(c *gin.Context) {
			require.False(t, denied)
			selected, _ := GetAPIKeyFromContext(c)
			require.Equal(t, second.ID, selected.Group.ID)
			require.Equal(t, key.ModelAllowlist, selected.ModelAllowlist)
			c.Status(http.StatusNoContent)
		})
		model := "public-model"
		if denied {
			model = "other-model"
		}
		w := doJSON(t, router, http.MethodPost, "/v1/responses", `{"model":"`+model+`"}`)
		if denied {
			require.Equal(t, http.StatusNotFound, w.Code)
			require.Empty(t, state.PublicFailures())
			require.Same(t, first, key.Group)
		} else {
			require.Equal(t, http.StatusNoContent, w.Code)
			require.Len(t, state.PublicFailures(), 1)
		}
	}
}
