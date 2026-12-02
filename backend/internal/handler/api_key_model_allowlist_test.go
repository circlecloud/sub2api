package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/gemini"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func apiKeyAllowlistForTest(models ...string) *service.APIKey {
	return &service.APIKey{ModelAllowlist: &service.APIKeyModelAllowlist{Enabled: true, Models: models}}
}

func TestFilterAPIKeyModelCatalogExactIntersection(t *testing.T) {
	key := apiKeyAllowlistForTest("public-model", "concrete-1")
	for _, tc := range []struct{ field, id string }{{"data", "id"}, {"models", "slug"}, {"models", "name"}} {
		body := []byte(`{"nextPageToken":"page","` + tc.field + `":[{"` + tc.id + `":"public-model","metadata":true},{"` + tc.id + `":"PUBLIC-MODEL"},{"` + tc.id + `":"public-model-high"},{"` + tc.id + `":"other"},{"` + tc.id + `":"concrete-*","metadata":true}]}`)
		got, err := filterAPIKeyModelCatalog(body, key, tc.field, tc.id)
		require.NoError(t, err)
		require.JSONEq(t, `{"nextPageToken":"page","`+tc.field+`":[{"`+tc.id+`":"public-model","metadata":true},{"`+tc.id+`":"concrete-1","metadata":true}]}`, string(got))
	}
	require.Empty(t, apiKeyListingIDs(key, "models/concrete-*"))
	geminiBody, err := filterAPIKeyModelCatalog([]byte(`{"models":[{"name":"models/concrete-*"}]}`), key, "models", "name")
	require.NoError(t, err)
	require.JSONEq(t, `{"models":[{"name":"models/concrete-1"}]}`, string(geminiBody))
	require.Empty(t, apiKeyListingIDs(key, "unrelated-*"))
	_, err = filterAPIKeyModelCatalog([]byte(`{"data":[{"id":42}]}`), key, "data", "id")
	require.Error(t, err)
	_, err = filterAPIKeyModelCatalog([]byte(`{}`), key, "data", "id")
	require.Error(t, err)
}

func TestAPIKeyModelDiscoveryProtocolPrefixBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, allowed := range []string{"foo", "models/foo"} {
		key := apiKeyAllowlistForTest(allowed)
		key.Group = &service.Group{Platform: service.PlatformGemini}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), key)
		writeModelsListResponse(c, []gin.H{{"id": "foo"}, {"id": "models/foo"}})
		require.Equal(t, http.StatusOK, w.Code)
		require.JSONEq(t, `{"object":"list","data":[{"id":"`+allowed+`"}]}`, w.Body.String())
		for _, tc := range []struct{ field, id string }{{"data", "id"}, {"models", "slug"}} {
			body := []byte(`{"` + tc.field + `":[{"` + tc.id + `":"foo"},{"` + tc.id + `":"models/foo"}]}`)
			got, err := filterAPIKeyModelCatalog(body, key, tc.field, tc.id)
			require.NoError(t, err)
			require.JSONEq(t, `{"`+tc.field+`":[{"`+tc.id+`":"`+allowed+`"}]}`, string(got))
		}
		got, err := filterAPIKeyModelCatalog([]byte(`{"models":[{"name":"models/foo"}]}`), key, "models", "name")
		require.NoError(t, err)
		if allowed == "foo" {
			require.JSONEq(t, `{"models":[{"name":"models/foo"}]}`, string(got))
		} else {
			require.JSONEq(t, `{"models":[]}`, string(got))
		}
		got, err = filterAPIKeyModelCatalog([]byte(`{"models":[{"name":"models/foo"},{"name":"models/models/foo"}]}`), key, "models", "name")
		require.NoError(t, err)
		require.JSONEq(t, `{"models":[{"name":"models/`+allowed+`"}]}`, string(got))
	}
	require.Empty(t, apiKeyListingIDs(apiKeyAllowlistForTest("models/foo"), "foo*"))
	require.Empty(t, apiKeyListingIDs(apiKeyAllowlistForTest("foo"), "models/foo*"))
	require.Equal(t, []string{"models/foo"}, apiKeyListingIDs(apiKeyAllowlistForTest("models/foo"), "models/foo*"))
}

func TestAPIKeyModelDiscoveryWritersAndETag(t *testing.T) {
	gin.SetMode(gin.TestMode)
	key := apiKeyAllowlistForTest("public-model")
	body := []byte(`{"object":"list","data":[{"id":"public-model","custom":true},{"id":"other"}]}`)
	newContext := func(model string) (*httptest.ResponseRecorder, *gin.Context) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), key)
		if model != "" {
			c.Params = gin.Params{{Key: "model", Value: model}}
		}
		return w, c
	}
	w, c := newContext("")
	writeOpenAIModelsResponse(c, &service.OpenAIModelsResponse{Body: body, ETag: "upstream", NotModified: true})
	require.Equal(t, http.StatusOK, w.Code)
	require.JSONEq(t, `{"object":"list","data":[{"id":"public-model","custom":true}]}`, w.Body.String())
	etag := w.Header().Get("ETag")
	require.NotEmpty(t, etag)
	require.NotEqual(t, "upstream", etag)
	w, c = newContext("")
	c.Request.Header.Set("If-None-Match", etag)
	writeOpenAIModelsResponse(c, &service.OpenAIModelsResponse{Body: body})
	require.Equal(t, http.StatusNotModified, w.Code)
	w, c = newContext("other")
	writeOpenAIModelsResponse(c, &service.OpenAIModelsResponse{Body: body})
	require.Equal(t, http.StatusNotFound, w.Code)
	w, c = newContext("public-model")
	writeOpenAIModelsResponse(c, &service.OpenAIModelsResponse{Body: body})
	require.JSONEq(t, `{"id":"public-model","custom":true}`, w.Body.String())

	w, c = newContext("")
	writeOpenAIModelsResponse(c, &service.OpenAIModelsResponse{Body: []byte(`{"models":[{"slug":"public-model","display_name":"Public"},{"slug":"other"}]}`)})
	require.JSONEq(t, `{"models":[{"slug":"public-model","display_name":"Public"}]}`, w.Body.String())

	// User-authenticated preview responses have no API key authority to apply.
	w, c = newContext("")
	c.Keys = nil
	writeModelsListResponse(c, []gin.H{{"id": "public-model"}, {"id": "other"}})
	require.Contains(t, w.Body.String(), "other")
}

func TestGatewayModels_APIKeyIntersectsGroupSource(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(31)
	h := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
		groupID: {{ID: 1, Platform: service.PlatformOpenAI, Credentials: map[string]any{"model_mapping": map[string]any{"public-*": "gpt-5.4", "other": "gpt-5.4"}}}},
	}})
	key := apiKeyAllowlistForTest("public-model", "unsupported")
	key.Group = &service.Group{ID: groupID, Platform: service.PlatformOpenAI, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"public-*"}}}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), key)
	h.Models(c)
	require.Equal(t, http.StatusOK, w.Code)
	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Equal(t, []string{"public-model"}, modelIDsForTest(got.Data))
}

func TestAntigravityModels_APIKeyExactModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/antigravity/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), apiKeyAllowlistForTest("gemini-2.5-flash"))
	(&GatewayHandler{}).AntigravityModels(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"id":"gemini-2.5-flash"`)
	require.NotContains(t, w.Body.String(), `"id":"gemini-2.5-flash-thinking"`)
}

func TestBatchImageModels_APIKeyExactModel(t *testing.T) {
	models := []service.BatchImagePublicModel{{ID: "gpt-image-1"}, {ID: "gpt-image-1-high"}, {ID: "custom-*"}}
	got := filterBatchImageModelsByAPIKey(models, apiKeyAllowlistForTest("gpt-image-1", "custom-image"))
	require.Equal(t, []service.BatchImagePublicModel{{ID: "gpt-image-1"}, {ID: "custom-image"}}, got)
}

func TestOpenAIImages_APIKeyDefaultModelRejectedBeforeUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(9700)
	cache := newOpenAIImageSlotTestConcurrencyCache()
	accounts := []service.Account{newOpenAIImagesPreuploadBackendAccount(9701, groupID, true)}
	h := newOpenAIHandlerForImageSlotTestWithCache(t, accounts, &config.Config{}, nil, nil, cache)
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/images/generations", `{"prompt":"draw a cat"}`)
	key, _ := middleware2.GetAPIKeyFromContext(c)
	key.ModelAllowlist = &service.APIKeyModelAllowlist{Enabled: true, Models: []string{"different-model"}}
	h.Images(c)
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "API key")
	require.Zero(t, atomic.LoadInt32(&cache.releaseAccountCalled))
}

func TestGrokRealtime_APIKeyDefaultModelRejectedBeforeUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	c.Request.Header.Set("Connection", "Upgrade")
	c.Request.Header.Set("Upgrade", "websocket")
	key := apiKeyAllowlistForTest("different-model")
	key.Group = &service.Group{Platform: service.PlatformGrok}
	c.Set(string(middleware2.ContextKeyAPIKey), key)
	(&OpenAIGatewayHandler{}).GrokRealtime(c)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), "grok-voice-latest")
}

func TestAsyncImageHandler_APIKeyRejectsBeforeTaskCreation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, body := range []string{`{"prompt":"cat"}`, `{"model":"gpt-image-1","prompt":"cat"}`} {
		store := &asyncImageMemoryStore{tasks: make(map[string]*service.ImageTaskRecord)}
		tasks := service.NewImageTaskServiceWithUploader(store, nil, time.Hour, time.Minute)
		h := &AsyncImageHandler{tasks: tasks, execute: func(_ string, _ *gin.Context) { t.Error("rejected task executed") }}
		router := gin.New()
		router.Use(func(c *gin.Context) {
			key := apiKeyAllowlistForTest("different-model")
			key.ID, key.UserID = 9, 7
			key.Group = &service.Group{ID: 3, Platform: service.PlatformOpenAI, AllowImageGeneration: true}
			c.Set(string(middleware2.ContextKeyAPIKey), key)
		})
		router.POST("/v1/images/generations/async", h.Submit)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations/async", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		require.Empty(t, store.tasks)
	}
}

func TestGeminiModels_APIKeyPreservesDeclaredPublicIDResourcePrefix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(41)
	for _, tc := range []struct {
		platform string
		mapping  map[string]any
	}{
		{service.PlatformGemini, map[string]any{"models/foo": "gemini-2.5-flash"}},
		{service.PlatformAntigravity, map[string]any{"foo": "gemini-2.5-flash", "models/foo": "gemini-2.5-flash"}},
	} {
		for _, allowed := range []string{"foo", "models/foo"} {
			t.Run(tc.platform+"/"+allowed, func(t *testing.T) {
				repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{
					byGroup: map[int64][]service.Account{groupID: {{
						ID: 2, Platform: tc.platform, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
						Credentials: map[string]any{"model_mapping": tc.mapping}, Extra: map[string]any{"mixed_scheduling": true},
					}}},
				}}
				h := &GatewayHandler{settingService: googleDiscoverySettingsForTest(t, "foo", "models/foo"), geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)}
				key := apiKeyAllowlistForTest(allowed)
				key.GroupID = &groupID
				key.Group = &service.Group{ID: groupID, Platform: service.PlatformGemini}
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodGet, "/v1beta/models", nil)
				c.Set(string(middleware2.ContextKeyAPIKey), key)
				h.GeminiV1BetaListModels(c)
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				var got gemini.ModelsListResponse
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
				_, declared := tc.mapping[allowed]
				if !declared || (tc.platform == service.PlatformAntigravity && !service.IsSafeGeminiModelPathSegment(allowed)) {
					require.Empty(t, got.Models)
					return
				}
				expected := gemini.FallbackModel(allowed)
				expected.Name = "models/" + allowed
				require.Equal(t, []gemini.Model{expected}, got.Models)
			})
		}
	}
}

func TestGeminiModels_APIKeyFiltersFallbackAndSingleModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(41)
	repo := &geminiAllowlistAccountRepoStub{gatewayModelsAccountRepoStub: gatewayModelsAccountRepoStub{
		byGroup: map[int64][]service.Account{groupID: {{ID: 2, Platform: service.PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true}, Status: service.StatusActive, Schedulable: true}}},
	}}
	h := &GatewayHandler{geminiCompatService: service.NewGeminiMessagesCompatService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil)}
	key := apiKeyAllowlistForTest("gemini-2.5-flash")
	key.GroupID = &groupID
	key.Group = &service.Group{ID: groupID, Platform: service.PlatformGemini}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1beta/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), key)
	h.GeminiV1BetaListModels(c)
	require.Equal(t, http.StatusOK, w.Code)
	var got struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Len(t, got.Models, 1)
	require.Equal(t, "models/gemini-2.5-flash", got.Models[0].Name)

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1beta/models/gemini-2.5-pro", nil)
	c.Params = gin.Params{{Key: "model", Value: "gemini-2.5-pro"}}
	c.Set(string(middleware2.ContextKeyAPIKey), key)
	h.GeminiV1BetaGetModel(c)
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestBatchImageSubmit_APIKeyRejectsBeforeTaskCreation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/batches", strings.NewReader(`{"model":"other","items":[]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	key := apiKeyAllowlistForTest("public-model")
	key.ID, key.UserID = 9, 7
	c.Set(string(middleware2.ContextKeyAPIKey), key)
	(&BatchImageHandler{}).Submit(c)
	require.Equal(t, http.StatusNotFound, w.Code)
}
