package routes

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestApplyRouteGroupSelectionModelInventoryHintPreservesCandidateOrder(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groups := []*service.Group{
		{ID: 11, Name: "free", Platform: service.PlatformOpenAI, Status: service.StatusActive},
		{ID: 27, Name: "plus", Platform: service.PlatformOpenAI, Status: service.StatusActive},
	}
	state := service.NewAPIKeyGroupRouteState(groups)
	candidates := []*service.APIKeyGroupSelection{{Group: groups[0]}, {Group: groups[1], SortOrder: 1}}
	originalCandidates := append([]*service.APIKeyGroupSelection(nil), candidates...)
	for i, candidate := range candidates {
		require.False(t, candidate.Group.ModelAllowlist.Enabled)
		state.SetSelectionAt(i, candidate)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-6.1-sol"}`))
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{Group: groups[0], GroupID: &groups[0].ID})
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), candidates)
	c.Set(string(middleware.ContextKeyBillingGroupRouteState), state)
	c.Set(string(middleware.ContextKeyBillingGroupSelection), candidates[0])
	_, captured := middleware.CaptureBillingGroupRequestModels(c)
	require.True(t, captured)

	applyRouteGroupSelection(c, candidates[1])

	selected, ok := middleware.GetBillingGroupSelectionFromContext(c)
	require.True(t, ok)
	require.Same(t, originalCandidates[0], selected)
	selectedKey, ok := middleware.GetAPIKeyFromContext(c)
	require.True(t, ok)
	require.Equal(t, groups[0].ID, *selectedKey.GroupID)
	remaining, ok := middleware.GetBillingGroupCandidatesFromContext(c)
	require.True(t, ok)
	require.Equal(t, originalCandidates, remaining)
	require.Empty(t, state.PublicFailures(), "inventory must not diagnose account compatibility")
	require.False(t, state.SelectionProcessed(selected))
}



func TestPreferRouteGroupForRequestModel_SelectsOpenAIForOpenAIModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"model":"gpt-5.4","messages":[]}`)))

	kiroGroup := &service.Group{ID: 11, Platform: service.PlatformKiro, Status: service.StatusActive, Hydrated: true}
	openAIGroup := &service.Group{ID: 12, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true}
	kiroSubscription := &service.UserSubscription{ID: 111, GroupID: kiroGroup.ID}
	openAISubscription := &service.UserSubscription{ID: 112, GroupID: openAIGroup.ID}
	apiKey := &service.APIKey{ID: 1, GroupID: &kiroGroup.ID, Group: kiroGroup, User: &service.User{ID: 7}}
	kiroSelection := &service.APIKeyGroupSelection{Group: kiroGroup, Subscription: kiroSubscription, SortOrder: 0}
	openAISelection := &service.APIKeyGroupSelection{Group: openAIGroup, Subscription: openAISubscription, SortOrder: 1}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyBillingGroupSelection), kiroSelection)
	c.Set(string(middleware.ContextKeySubscription), kiroSubscription)
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{kiroSelection, openAISelection})

	preferRouteGroupForRequestModel(c, nil)

	selected, ok := middleware.GetAPIKeyFromContext(c)
	require.True(t, ok)
	require.NotNil(t, selected.GroupID)
	require.Equal(t, openAIGroup.ID, *selected.GroupID)
	require.Equal(t, service.PlatformOpenAI, selected.Group.Platform)
	billingSelection, ok := middleware.GetBillingGroupSelectionFromContext(c)
	require.True(t, ok)
	require.Same(t, openAISelection, billingSelection)
	subscription, ok := middleware.GetSubscriptionFromContext(c)
	require.True(t, ok)
	require.Same(t, openAISubscription, subscription)
	groupFromContext, ok := c.Request.Context().Value(ctxkey.Group).(*service.Group)
	require.True(t, ok)
	require.Equal(t, openAIGroup.ID, groupFromContext.ID)
	restored := make([]byte, c.Request.ContentLength)
	_, err := c.Request.Body.Read(restored)
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"gpt-5.4","messages":[]}`, string(restored))
}

func TestPreferRouteGroupForRequestModel_KeepsKiroForClaudeModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	body := []byte(`{"model":"claude-sonnet-4-6","messages":[]}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

	kiroGroup := &service.Group{ID: 21, Platform: service.PlatformKiro, Status: service.StatusActive, Hydrated: true}
	openAIGroup := &service.Group{ID: 22, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true}
	apiKey := &service.APIKey{ID: 2, GroupID: &kiroGroup.ID, Group: kiroGroup, User: &service.User{ID: 8}}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{
		{Group: kiroGroup, SortOrder: 0},
		{Group: openAIGroup, SortOrder: 1},
	})

	preferRouteGroupForRequestModel(c, nil)

	selected, ok := middleware.GetAPIKeyFromContext(c)
	require.True(t, ok)
	require.NotNil(t, selected.GroupID)
	require.Equal(t, kiroGroup.ID, *selected.GroupID)
	restored := make([]byte, len(body))
	_, err := c.Request.Body.Read(restored)
	require.NoError(t, err)
	require.Equal(t, body, restored)
}

func TestSameRouteDispatchFamilyKiroMessagesUsesNativeFamily(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	kiro := &service.Group{Platform: service.PlatformKiro}
	anthropic := &service.Group{Platform: service.PlatformAnthropic}
	openAI := &service.Group{Platform: service.PlatformOpenAI}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	require.True(t, sameRouteDispatchFamily(c, kiro, anthropic))
	require.False(t, sameRouteDispatchFamily(c, kiro, openAI))
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	require.True(t, sameRouteDispatchFamily(c, kiro, openAI))
}

func TestPreferRouteGroupForRequestModel_DoesNotDefaultNonImageRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	body := []byte(`{"messages":[]}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	kiroGroup := &service.Group{ID: 23, Platform: service.PlatformKiro, Status: service.StatusActive, Hydrated: true}
	openAIGroup := &service.Group{ID: 24, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true}
	apiKey := &service.APIKey{ID: 3, GroupID: &kiroGroup.ID, Group: kiroGroup, User: &service.User{ID: 9}}
	kiroSelection := &service.APIKeyGroupSelection{Group: kiroGroup, SortOrder: 0}
	openAISelection := &service.APIKeyGroupSelection{Group: openAIGroup, SortOrder: 1}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyBillingGroupSelection), kiroSelection)
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{kiroSelection, openAISelection})

	preferRouteGroupForRequestModel(c, nil)

	selected, ok := middleware.GetAPIKeyFromContext(c)
	require.True(t, ok)
	require.Same(t, apiKey, selected)
	restored, err := io.ReadAll(c.Request.Body)
	require.NoError(t, err)
	require.Equal(t, body, restored)
}

func TestExtractOpenAILiveRequestModel_ReadsSessionModel(t *testing.T) {
	var multipartBody bytes.Buffer
	multipartWriter := multipart.NewWriter(&multipartBody)
	require.NoError(t, multipartWriter.WriteField("sdp", "v=0\r\n"))
	require.NoError(t, multipartWriter.WriteField("session", `{"model":"gpt-live-multipart","instructions":"hello"}`))
	require.NoError(t, multipartWriter.Close())

	testCases := []struct {
		name        string
		contentType string
		body        []byte
		want        string
	}{
		{
			name:        "json",
			contentType: "application/json",
			body:        []byte(`{"sdp":"v=0\\r\\n","session":{"model":"gpt-live-json"}}`),
			want:        "gpt-live-json",
		},
		{
			name:        "multipart",
			contentType: multipartWriter.FormDataContentType(),
			body:        multipartBody.Bytes(),
			want:        "gpt-live-multipart",
		},
		{
			name:        "multipart_json_preamble",
			contentType: multipartWriter.FormDataContentType(),
			body:        append([]byte("{\"session\":{\"model\":\"preamble-model\"}}\r\n"), multipartBody.Bytes()...),
			want:        "gpt-live-multipart",
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			model, err := extractOpenAILiveRequestModel(testCase.contentType, testCase.body)
			require.NoError(t, err)
			require.Equal(t, testCase.want, model)
		})
	}
}

func TestGatewayRoutesLiveWrappersPreserveCreateGroupForAliases(t *testing.T) {
	const (
		callID         = "call_123"
		requestedModel = "gpt-live-route"
	)
	testCases := []struct {
		method string
		path   string
		body   string
		create bool
	}{
		{method: http.MethodPost, path: "/v1/live", body: `{"sdp":"v=0\\r\\n","session":{"model":"gpt-live-route"}}`, create: true},
		{method: http.MethodGet, path: "/v1/live/" + callID},
		{method: http.MethodPost, path: "/backend-api/codex/realtime/calls", body: `{"sdp":"v=0\\r\\n","session":{"model":"gpt-live-route"}}`, create: true},
		{method: http.MethodGet, path: "/backend-api/codex/" + callID},
	}

	for _, testCase := range testCases {
		t.Run(testCase.method+" "+testCase.path, func(t *testing.T) {
			kiroGroup := &service.Group{ID: 27, Platform: service.PlatformKiro, Status: service.StatusActive, Hydrated: true, AllowLive: true}
			disabledOpenAILiveGroup := &service.Group{ID: 28, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, AllowLive: false}
			firstOpenAILiveGroup := &service.Group{ID: 29, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, AllowLive: true}
			selectedOpenAILiveGroup := &service.Group{ID: 30, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, AllowLive: true}
			kiroSelection := &service.APIKeyGroupSelection{Group: kiroGroup, SortOrder: 0}
			disabledOpenAISelection := &service.APIKeyGroupSelection{Group: disabledOpenAILiveGroup, SortOrder: 1}
			firstOpenAISelection := &service.APIKeyGroupSelection{Group: firstOpenAILiveGroup, SortOrder: 2}
			selectedSubscription := &service.UserSubscription{ID: 301, GroupID: selectedOpenAILiveGroup.ID}
			selectedOpenAISelection := &service.APIKeyGroupSelection{Group: selectedOpenAILiveGroup, Subscription: selectedSubscription, SortOrder: 3}
			candidates := []*service.APIKeyGroupSelection{kiroSelection, disabledOpenAISelection, firstOpenAISelection, selectedOpenAISelection}
			accountsByGroup := map[int64][]service.Account{
				disabledOpenAILiveGroup.ID: {
					{
						ID:          2801,
						Platform:    service.PlatformOpenAI,
						Type:        service.AccountTypeAPIKey,
						Status:      service.StatusActive,
						Schedulable: true,
						Credentials: map[string]any{"model_mapping": map[string]any{requestedModel: requestedModel}},
					},
				},
				firstOpenAILiveGroup.ID: {
					{
						ID:          2901,
						Platform:    service.PlatformOpenAI,
						Type:        service.AccountTypeAPIKey,
						Status:      service.StatusActive,
						Schedulable: true,
						Credentials: map[string]any{"model_mapping": map[string]any{"gpt-live-other": "gpt-live-other"}},
					},
				},
				selectedOpenAILiveGroup.ID: {
					{
						ID:          3001,
						Platform:    service.PlatformOpenAI,
						Type:        service.AccountTypeAPIKey,
						Status:      service.StatusActive,
						Schedulable: true,
						Credentials: map[string]any{"model_mapping": map[string]any{requestedModel: requestedModel}},
					},
				},
			}
			record := &service.LiveCallRecord{
				CallID:     callID,
				APIKeyID:   200,
				UserID:     100,
				GroupID:    selectedOpenAILiveGroup.ID,
				Controller: service.LiveControllerPending,
			}
			router, capture := newGatewayLiveRouteSelectionTestRouter(t, candidates, accountsByGroup, record)

			req := httptest.NewRequest(testCase.method, testCase.path, strings.NewReader(testCase.body))
			if testCase.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)

			require.NotNil(t, capture.apiKey)
			require.NotNil(t, capture.apiKey.GroupID)
			require.Equal(t, selectedOpenAILiveGroup.ID, *capture.apiKey.GroupID)
			require.NotEqual(t, disabledOpenAILiveGroup.ID, *capture.apiKey.GroupID)
			require.NotEqual(t, firstOpenAILiveGroup.ID, *capture.apiKey.GroupID)
			require.Same(t, selectedOpenAISelection, capture.selection)
			require.Same(t, selectedSubscription, capture.subscription)
			require.NotNil(t, capture.group)
			require.Equal(t, selectedOpenAILiveGroup.ID, capture.group.ID)
			if testCase.create {
				require.Equal(t, http.StatusServiceUnavailable, response.Code)
				require.Contains(t, response.Body.String(), "Billing service unavailable")
			} else {
				require.NotEqual(t, http.StatusForbidden, response.Code, response.Body.String())
				require.NotEqual(t, http.StatusNotFound, response.Code, response.Body.String())
			}
		})
	}
}

func TestGatewayRoutesLiveSidebandRejectsStoredGroupOutsideAPIKeyCandidates(t *testing.T) {
	allowedGroup := &service.Group{ID: 35, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, AllowLive: true}
	allowedSelection := &service.APIKeyGroupSelection{Group: allowedGroup, SortOrder: 0}
	record := &service.LiveCallRecord{
		CallID:     "call_outside_candidates",
		APIKeyID:   200,
		UserID:     100,
		GroupID:    36,
		Controller: service.LiveControllerPending,
	}
	router, capture := newGatewayLiveRouteSelectionTestRouter(
		t,
		[]*service.APIKeyGroupSelection{allowedSelection},
		nil,
		record,
	)

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/live/"+record.CallID, nil))

	require.Equal(t, http.StatusForbidden, response.Code)
	require.Contains(t, response.Body.String(), "Live call belongs to another identity")
	require.NotNil(t, capture.apiKey)
	require.Equal(t, allowedGroup.ID, *capture.apiKey.GroupID)
	require.Same(t, allowedSelection, capture.selection)
}

func TestPreferRouteGroupForOpenAIImagesRequest_FormatsAliasesAndBodyRestoration(t *testing.T) {
	var gzipBody bytes.Buffer
	gzipWriter := gzip.NewWriter(&gzipBody)
	require.NoError(t, func() error {
		_, err := gzipWriter.Write([]byte(`{"prompt":"draw a compressed cat"}`))
		return err
	}())
	require.NoError(t, gzipWriter.Close())

	var multipartBody bytes.Buffer
	multipartWriter := multipart.NewWriter(&multipartBody)
	require.NoError(t, multipartWriter.WriteField("model", "gpt-image-2"))
	require.NoError(t, multipartWriter.WriteField("prompt", "draw a multipart cat"))
	require.NoError(t, multipartWriter.Close())

	formats := []struct {
		name            string
		wireBody        []byte
		contentType     string
		contentEncoding string
	}{
		{name: "omitted-model-json", wireBody: []byte(`{"prompt":"draw a cat"}`), contentType: "application/json"},
		{name: "empty-model-json", wireBody: []byte(`{"model":"  ","prompt":"draw a cat"}`), contentType: "application/json"},
		{name: "gzip-json", wireBody: gzipBody.Bytes(), contentType: "application/json; charset=utf-8", contentEncoding: "gzip"},
		{name: "multipart-model", wireBody: multipartBody.Bytes(), contentType: multipartWriter.FormDataContentType()},
	}
	paths := []string{
		"/v1/images/generations",
		"/v1/images/edits",
		"/images/generations",
		"/images/edits",
		"/v1/images/generations/async",
		"/v1/images/edits/async",
		"/images/generations/async",
		"/images/edits/async",
	}

	for _, path := range paths {
		for _, format := range formats {
			t.Run(path+"/"+format.name, func(t *testing.T) {
				gin.SetMode(gin.TestMode)
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(format.wireBody))
				c.Request.Header.Set("Content-Type", format.contentType)
				if format.contentEncoding != "" {
					c.Request.Header.Set("Content-Encoding", format.contentEncoding)
				}
				originalContentLength := c.Request.ContentLength

				kiroGroup := &service.Group{ID: 25, Platform: service.PlatformKiro, Status: service.StatusActive, Hydrated: true, AllowImageGeneration: true}
				openAIGroup := &service.Group{ID: 26, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, AllowImageGeneration: true}
				kiroSelection := &service.APIKeyGroupSelection{Group: kiroGroup, SortOrder: 0}
				openAISelection := &service.APIKeyGroupSelection{Group: openAIGroup, SortOrder: 1}
				apiKey := &service.APIKey{ID: 4, GroupID: &kiroGroup.ID, Group: kiroGroup, User: &service.User{ID: 10}}
				c.Set(string(middleware.ContextKeyAPIKey), apiKey)
				c.Set(string(middleware.ContextKeyBillingGroupSelection), kiroSelection)
				c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{kiroSelection, openAISelection})

				preferRouteGroupForOpenAIImagesRequest(c, nil)

				selected, ok := middleware.GetAPIKeyFromContext(c)
				require.True(t, ok)
				require.Equal(t, openAIGroup.ID, *selected.GroupID)
				selection, ok := middleware.GetBillingGroupSelectionFromContext(c)
				require.True(t, ok)
				require.Same(t, openAISelection, selection)
				require.Equal(t, format.contentType, c.Request.Header.Get("Content-Type"))
				require.Equal(t, format.contentEncoding, c.Request.Header.Get("Content-Encoding"))
				require.Equal(t, originalContentLength, c.Request.ContentLength)
				restored, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.Equal(t, format.wireBody, restored)
			})
		}
	}
}

func TestPreferRouteGroupForGemini_SelectsGeminiAfterOpenAI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:generateContent", strings.NewReader(`{"contents":[]}`))

	openAIGroup := &service.Group{ID: 61, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true}
	geminiGroup := &service.Group{ID: 62, Platform: service.PlatformGemini, Status: service.StatusActive, Hydrated: true}
	openAISelection := &service.APIKeyGroupSelection{Group: openAIGroup, SortOrder: 0}
	geminiSelection := &service.APIKeyGroupSelection{Group: geminiGroup, SortOrder: 1}
	apiKey := &service.APIKey{ID: 6, GroupID: &openAIGroup.ID, Group: openAIGroup, User: &service.User{ID: 12}}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyBillingGroupSelection), openAISelection)
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{openAISelection, geminiSelection})

	preferRouteGroupForGemini(c, nil)

	selected, ok := middleware.GetAPIKeyFromContext(c)
	require.True(t, ok)
	require.Equal(t, geminiGroup.ID, *selected.GroupID)
	require.Equal(t, service.PlatformGemini, selected.Group.Platform)
	selection, ok := middleware.GetBillingGroupSelectionFromContext(c)
	require.True(t, ok)
	require.Same(t, geminiSelection, selection)
}

func TestPreferRouteGroupForPlatform_KeepsKiroWhenNoOpenAICandidate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/search", strings.NewReader(`{"query":"news"}`))

	kiroGroup := &service.Group{ID: 31, Platform: service.PlatformKiro, Status: service.StatusActive, Hydrated: true}
	kiroSubscription := &service.UserSubscription{ID: 311, GroupID: kiroGroup.ID}
	kiroSelection := &service.APIKeyGroupSelection{Group: kiroGroup, Subscription: kiroSubscription, SortOrder: 0}
	apiKey := &service.APIKey{ID: 3, GroupID: &kiroGroup.ID, Group: kiroGroup, User: &service.User{ID: 9}}
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyBillingGroupSelection), kiroSelection)
	c.Set(string(middleware.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{kiroSelection})
	c.Set(string(middleware.ContextKeySubscription), kiroSubscription)

	preferRouteGroupForPlatform(c, service.PlatformOpenAI)

	selected, ok := middleware.GetAPIKeyFromContext(c)
	require.True(t, ok)
	require.Same(t, apiKey, selected)
	selection, ok := middleware.GetBillingGroupSelectionFromContext(c)
	require.True(t, ok)
	require.Same(t, kiroSelection, selection)
	subscription, ok := middleware.GetSubscriptionFromContext(c)
	require.True(t, ok)
	require.Same(t, kiroSubscription, subscription)
}

func TestGatewayRoutesOpenAIWebTasksSelectOpenAIAfterKiro(t *testing.T) {
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{method: http.MethodPost, path: "/v1/search", body: `{"query":"latest news"}`},
		{method: http.MethodPost, path: "/v1/ppt/generations", body: `{"prompt":"make a deck"}`},
		{method: http.MethodPost, path: "/v1/psd/generations", body: `{"prompt":"make a psd","base64_images":["aW1hZ2U="]}`},
		{method: http.MethodGet, path: "/v1/editable-file-tasks"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			kiroGroup := &service.Group{ID: 41, Platform: service.PlatformKiro, Status: service.StatusActive, Hydrated: true}
			openAIGroup := &service.Group{ID: 42, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true}
			openAISubscription := &service.UserSubscription{ID: 421, GroupID: openAIGroup.ID}
			kiroSelection := &service.APIKeyGroupSelection{Group: kiroGroup, SortOrder: 0}
			openAISelection := &service.APIKeyGroupSelection{Group: openAIGroup, Subscription: openAISubscription, SortOrder: 1}
			router, capture := newGatewayRouteSelectionTestRouter(t, []*service.APIKeyGroupSelection{kiroSelection, openAISelection}, false)

			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s body=%s", tc.path, w.Body.String())
			require.NotContains(t, w.Body.String(), "not supported for this platform")
			require.NotNil(t, capture.apiKey)
			require.Equal(t, openAIGroup.ID, *capture.apiKey.GroupID)
			require.Same(t, openAISelection, capture.selection)
			require.Same(t, openAISubscription, capture.subscription)
			require.NotNil(t, capture.group)
			require.Equal(t, openAIGroup.ID, capture.group.ID)
		})
	}
}

func TestGatewayRoutesSyncImagesSelectDefaultModelForAliases(t *testing.T) {
	body := `{"prompt":"draw a cat"}`
	for _, path := range []string{
		"/v1/images/generations",
		"/v1/images/edits",
		"/images/generations",
		"/images/edits",
	} {
		t.Run(path, func(t *testing.T) {
			kiroGroup := &service.Group{ID: 49, Platform: service.PlatformKiro, Status: service.StatusActive, Hydrated: true, AllowImageGeneration: true}
			openAIGroup := &service.Group{ID: 50, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, AllowImageGeneration: true}
			openAISubscription := &service.UserSubscription{ID: 501, GroupID: openAIGroup.ID}
			kiroSelection := &service.APIKeyGroupSelection{Group: kiroGroup, SortOrder: 0}
			openAISelection := &service.APIKeyGroupSelection{Group: openAIGroup, Subscription: openAISubscription, SortOrder: 1}
			router, capture := newGatewayRouteSelectionTestRouter(t, []*service.APIKeyGroupSelection{kiroSelection, openAISelection}, false)

			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			require.NotContains(t, w.Body.String(), "Images API is not supported for this platform")
			require.NotNil(t, capture.apiKey)
			require.Equal(t, openAIGroup.ID, *capture.apiKey.GroupID)
			require.Same(t, openAISelection, capture.selection)
			require.Same(t, openAISubscription, capture.subscription)
			require.NotNil(t, capture.group)
			require.Equal(t, openAIGroup.ID, capture.group.ID)
		})
	}
}

func TestGatewayRoutesNoV1ImagesPreserveBodyLimitBeforeRouteSelection(t *testing.T) {
	kiroGroup := &service.Group{ID: 53, Platform: service.PlatformKiro, Status: service.StatusActive, Hydrated: true, AllowImageGeneration: true}
	openAIGroup := &service.Group{ID: 54, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, AllowImageGeneration: true}
	kiroSelection := &service.APIKeyGroupSelection{Group: kiroGroup, SortOrder: 0}
	openAISelection := &service.APIKeyGroupSelection{Group: openAIGroup, SortOrder: 1}
	router, capture := newGatewayRouteSelectionTestRouterWithMaxBodySize(t, []*service.APIKeyGroupSelection{kiroSelection, openAISelection}, false, 8)

	req := httptest.NewRequest(http.MethodPost, "/images/generations", strings.NewReader(`{"prompt":"body exceeds limit"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusRequestEntityTooLarge, w.Code, w.Body.String())
	require.NotNil(t, capture.apiKey)
	require.Equal(t, kiroGroup.ID, *capture.apiKey.GroupID, "oversized input must stop before model-based group selection")
	require.Same(t, kiroSelection, capture.selection)
}

func TestGatewayRoutesAsyncImagesSelectDefaultModelAndRestoreBodyForAliases(t *testing.T) {
	body := `{"prompt":"draw a cat"}`
	for _, path := range []string{
		"/v1/images/generations/async",
		"/v1/images/edits/async",
		"/images/generations/async",
		"/images/edits/async",
	} {
		t.Run(path, func(t *testing.T) {
			kiroGroup := &service.Group{ID: 51, Platform: service.PlatformKiro, Status: service.StatusActive, Hydrated: true, AllowImageGeneration: true}
			openAIGroup := &service.Group{ID: 52, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, AllowImageGeneration: true}
			openAISubscription := &service.UserSubscription{ID: 521, GroupID: openAIGroup.ID}
			kiroSelection := &service.APIKeyGroupSelection{Group: kiroGroup, SortOrder: 0}
			openAISelection := &service.APIKeyGroupSelection{Group: openAIGroup, Subscription: openAISubscription, SortOrder: 1}
			router, capture := newGatewayRouteSelectionTestRouter(t, []*service.APIKeyGroupSelection{kiroSelection, openAISelection}, true)

			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			require.Equal(t, http.StatusNotFound, w.Code)
			require.Contains(t, w.Body.String(), "async image tasks are not enabled")
			require.Equal(t, body, string(capture.body))
			require.NotNil(t, capture.apiKey)
			require.Equal(t, openAIGroup.ID, *capture.apiKey.GroupID)
			require.Same(t, openAISelection, capture.selection)
			require.Same(t, openAISubscription, capture.subscription)
			require.NotNil(t, capture.group)
			require.Equal(t, openAIGroup.ID, capture.group.ID)
		})
	}
}

type gatewayRouteSelectionCapture struct {
	apiKey       *service.APIKey
	selection    *service.APIKeyGroupSelection
	subscription *service.UserSubscription
	group        *service.Group
	body         []byte
}

func newGatewayRouteSelectionTestRouter(t *testing.T, candidates []*service.APIKeyGroupSelection, captureBody bool) (*gin.Engine, *gatewayRouteSelectionCapture) {
	t.Helper()
	return newGatewayRouteSelectionTestRouterWithMaxBodySize(t, candidates, captureBody, 1<<20)
}

func newGatewayRouteSelectionTestRouterWithMaxBodySize(t *testing.T, candidates []*service.APIKeyGroupSelection, captureBody bool, maxBodySize int64) (*gin.Engine, *gatewayRouteSelectionCapture) {
	t.Helper()
	t.Setenv("DATA_DIR", t.TempDir())
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	cfg.Gateway.MaxBodySize = maxBodySize
	cfg.Gateway.TextMaxBodySize = maxBodySize
	router := gin.New()
	capture := &gatewayRouteSelectionCapture{}
	RegisterGatewayRoutes(
		router,
		newGatewayRoutesTestHandlers(cfg),
		middleware.APIKeyAuthMiddleware(func(c *gin.Context) {
			selection := candidates[0]
			user := &service.User{ID: 100, Status: service.StatusActive, Balance: 10, Concurrency: 1}
			apiKey := &service.APIKey{ID: 200, UserID: user.ID, Status: service.StatusActive, User: user, GroupID: &selection.Group.ID, Group: selection.Group}
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: user.ID, Concurrency: user.Concurrency})
			c.Set(string(middleware.ContextKeyBillingGroupCandidates), candidates)
			middleware.ApplyAPIKeyBillingGroupSelection(c, apiKey, selection)
			c.Next()

			capture.apiKey, _ = middleware.GetAPIKeyFromContext(c)
			capture.selection, _ = middleware.GetBillingGroupSelectionFromContext(c)
			capture.subscription, _ = middleware.GetSubscriptionFromContext(c)
			capture.group, _ = c.Request.Context().Value(ctxkey.Group).(*service.Group)
			if captureBody && c.Request.Body != nil {
				capture.body, _ = io.ReadAll(c.Request.Body)
			}
		}),
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
	)
	return router, capture
}

type gatewayLiveRouteSelectionStore struct {
	service.GatewayCache
	record *service.LiveCallRecord
}

func (s *gatewayLiveRouteSelectionStore) SaveLiveCall(_ context.Context, record *service.LiveCallRecord, _ time.Duration) error {
	if record == nil {
		s.record = nil
		return nil
	}
	copy := *record
	s.record = &copy
	return nil
}

func (s *gatewayLiveRouteSelectionStore) GetLiveCall(context.Context, string) (*service.LiveCallRecord, error) {
	if s.record == nil {
		return nil, service.ErrLiveCallNotFound
	}
	copy := *s.record
	return &copy, nil
}

func (s *gatewayLiveRouteSelectionStore) ClaimLiveController(_ context.Context, _ string, controller, owner string) (bool, error) {
	if s.record == nil || s.record.Controller == service.LiveControllerClosed {
		return false, nil
	}
	s.record.Controller = controller
	s.record.ControllerOwner = owner
	return true, nil
}

func (s *gatewayLiveRouteSelectionStore) ReleaseLiveController(_ context.Context, _ string, owner string) (bool, error) {
	if s.record == nil || s.record.ControllerOwner != owner {
		return false, nil
	}
	s.record.Controller = service.LiveControllerPending
	s.record.ControllerOwner = ""
	return true, nil
}

func (s *gatewayLiveRouteSelectionStore) GetLiveController(context.Context, string) (string, error) {
	if s.record == nil {
		return "", service.ErrLiveCallNotFound
	}
	return s.record.Controller, nil
}

func (s *gatewayLiveRouteSelectionStore) MarkLiveCallClosed(context.Context, string, time.Duration) (bool, error) {
	if s.record == nil || s.record.Controller == service.LiveControllerClosed {
		return false, nil
	}
	s.record.Controller = service.LiveControllerClosed
	s.record.ControllerOwner = ""
	return true, nil
}

type gatewayLiveRouteSelectionAccountRepo struct {
	gatewayRoutesAccountRepoStub
	accountsByGroup map[int64][]service.Account
}

func (r gatewayLiveRouteSelectionAccountRepo) ListSchedulableByGroupID(_ context.Context, groupID int64) ([]service.Account, error) {
	return append([]service.Account(nil), r.accountsByGroup[groupID]...), nil
}

func newGatewayLiveRouteSelectionTestRouter(
	t *testing.T,
	candidates []*service.APIKeyGroupSelection,
	accountsByGroup map[int64][]service.Account,
	record *service.LiveCallRecord,
) (*gin.Engine, *gatewayRouteSelectionCapture) {
	t.Helper()
	t.Setenv("DATA_DIR", t.TempDir())
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	cfg.Gateway.MaxBodySize = 1 << 20
	cfg.Gateway.TextMaxBodySize = 1 << 20
	accountRepo := gatewayLiveRouteSelectionAccountRepo{accountsByGroup: accountsByGroup}
	modelGatewayService := service.NewGatewayService(
		accountRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)
	gatewayHandler := handler.NewGatewayHandler(
		modelGatewayService,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
		nil,
	)
	liveStore := &gatewayLiveRouteSelectionStore{record: record}
	openAIGatewayService := service.NewOpenAIGatewayService(
		accountRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
		liveStore,
		cfg,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)
	openAIGatewayHandler := handler.NewOpenAIGatewayHandler(openAIGatewayService)
	handlers := &handler.Handlers{
		Gateway:       gatewayHandler,
		OpenAIGateway: openAIGatewayHandler,
		AsyncImage:    handler.NewAsyncImageHandler(nil, openAIGatewayHandler),
		BatchImage:    handler.NewBatchImageHandler(nil, nil, nil),
	}

	router := gin.New()
	capture := &gatewayRouteSelectionCapture{}
	RegisterGatewayRoutes(
		router,
		handlers,
		middleware.APIKeyAuthMiddleware(func(c *gin.Context) {
			selection := candidates[0]
			user := &service.User{ID: 100, Status: service.StatusActive, Balance: 10, Concurrency: 1}
			apiKey := &service.APIKey{
				ID:      200,
				UserID:  user.ID,
				Status:  service.StatusActive,
				User:    user,
				GroupID: &selection.Group.ID,
				Group:   selection.Group,
			}
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: user.ID, Concurrency: user.Concurrency})
			c.Set(string(middleware.ContextKeyBillingGroupCandidates), candidates)
			middleware.ApplyAPIKeyBillingGroupSelection(c, apiKey, selection)
			c.Next()

			capture.apiKey, _ = middleware.GetAPIKeyFromContext(c)
			capture.selection, _ = middleware.GetBillingGroupSelectionFromContext(c)
			capture.subscription, _ = middleware.GetSubscriptionFromContext(c)
			capture.group, _ = c.Request.Context().Value(ctxkey.Group).(*service.Group)
		}),
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
	)
	return router, capture
}
