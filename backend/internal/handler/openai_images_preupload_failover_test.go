package handler

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIImagesPreuploadForcedAccount_ImagesRouteUsesBoundAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := newOpenAIImagesPreuploadMemoryCache()
	seedOpenAIImagesPreuploadReadyFile(t, store, "imgref_images_bound", "user:1", "9302", "file-preuploaded-images")

	var sawBoundToken bool
	var sawOtherToken bool
	var conversationBody []byte
	client, pngBase64 := newOpenAIImagePreuploadBoundBackendClientForHandlerTest(t, func(req *http.Request, body []byte) {
		authz := strings.TrimSpace(req.Header.Get("Authorization"))
		if strings.Contains(authz, "bound-token") {
			sawBoundToken = true
		}
		if strings.Contains(authz, "other-token") {
			sawOtherToken = true
		}
		if req.URL.String() == "https://chatgpt.com/backend-api/f/conversation" {
			conversationBody = append([]byte(nil), body...)
		}
	})
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) { return client, nil })

	groupID := int64(9300)
	accounts := []service.Account{
		newOpenAIImagesPreuploadForcedAccount(9301, groupID, "other-token", 0),
		newOpenAIImagesPreuploadForcedAccount(9302, groupID, "bound-token", 10),
	}
	h := newOpenAIImagesPreuploadHandlerForTest(t, accounts, store, nil)
	body := `{"model":"gpt-image-2","prompt":"edit it","image":"sub2api-image-ref://imgref_images_bound"}`
	w, c := newOpenAIImagesPreuploadForcedContext(groupID, "/openai/v1/images/edits", body)

	h.Images(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.True(t, sawBoundToken, "images route must use the account that owns the imgref")
	require.False(t, sawOtherToken, "images route must not pick another account before binding")
	require.Contains(t, string(conversationBody), "file-service://file-preuploaded-images")
	require.Equal(t, pngBase64, gjson.Get(w.Body.String(), "data.0.b64_json").String())
}

func TestOpenAIImagesPreuploadForcedAccount_ResponsesImageRouteUsesBoundAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := newOpenAIImagesPreuploadMemoryCache()
	seedOpenAIImagesPreuploadReadyFile(t, store, "imgref_responses_bound", "user:1", "9402", "file-preuploaded-responses")

	var sawBoundToken bool
	var sawOtherToken bool
	var conversationBody []byte
	client, pngBase64 := newOpenAIImagePreuploadBoundBackendClientForHandlerTest(t, func(req *http.Request, body []byte) {
		authz := strings.TrimSpace(req.Header.Get("Authorization"))
		if strings.Contains(authz, "bound-token") {
			sawBoundToken = true
		}
		if strings.Contains(authz, "other-token") {
			sawOtherToken = true
		}
		if req.URL.String() == "https://chatgpt.com/backend-api/f/conversation" {
			conversationBody = append([]byte(nil), body...)
		}
	})
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) { return client, nil })

	groupID := int64(9400)
	accounts := []service.Account{
		newOpenAIImagesPreuploadForcedAccount(9401, groupID, "other-token", 0),
		newOpenAIImagesPreuploadForcedAccount(9402, groupID, "bound-token", 10),
	}
	h := newOpenAIImagesPreuploadHandlerForTest(t, accounts, store, nil)
	body := `{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_text","text":"edit it"},{"type":"input_image","image_url":"sub2api-image-ref://imgref_responses_bound"}]}],"stream":false}`
	w, c := newOpenAIImagesPreuploadForcedContext(groupID, "/openai/v1/responses", body)

	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.True(t, sawBoundToken, "responses image route must use the account that owns the imgref")
	require.False(t, sawOtherToken, "responses image route must not pick another account before binding")
	require.Contains(t, string(conversationBody), "file-service://file-preuploaded-responses")
	require.Equal(t, "response", gjson.Get(w.Body.String(), "object").String())
	require.Equal(t, pngBase64, gjson.Get(w.Body.String(), "output.0.result").String())
}

func TestOpenAIImagesPreuploadFailover_BoundImgrefDoesNotSwitchAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := newOpenAIImagesPreuploadMemoryCache()
	seedOpenAIImagesPreuploadReadyFile(t, store, "imgref_failover_bound", "user:1", "9501", "file-preuploaded-failover")

	var sawSuccessToken bool
	client, _ := newOpenAIImagePreuploadBoundBackendClientForHandlerTest(t, func(req *http.Request, _ []byte) {
		authz := strings.TrimSpace(req.Header.Get("Authorization"))
		if strings.Contains(authz, "ok-token") {
			sawSuccessToken = true
		}
	})
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) { return client, nil })

	groupID := int64(9500)
	accounts := []service.Account{
		newOpenAIImagesPreuploadForcedAccount(9501, groupID, "fail-token", 0),
		newOpenAIImagesPreuploadForcedAccount(9502, groupID, "ok-token", 10),
	}
	h := newOpenAIImagesPreuploadHandlerForTest(t, accounts, store, nil)
	body := `{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_text","text":"edit it"},{"type":"input_image","image_url":"sub2api-image-ref://imgref_failover_bound"}]}],"stream":false}`
	w, c := newOpenAIImagesPreuploadForcedContext(groupID, "/openai/v1/responses", body)

	h.Responses(c)

	require.False(t, sawSuccessToken, "bound imgref must not fail over to a different account")
	require.NotEqual(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "rate_limit_error")
}

func TestOpenAIImagesPreuploadFailover_NoImgrefStillSwitchesAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var sawSuccessToken bool
	client, _ := newOpenAIImagePreuploadBoundBackendClientForHandlerTest(t, func(req *http.Request, _ []byte) {
		authz := strings.TrimSpace(req.Header.Get("Authorization"))
		if strings.Contains(authz, "ok-token") {
			sawSuccessToken = true
		}
	})
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) { return client, nil })

	groupID := int64(9600)
	accounts := []service.Account{
		newOpenAIImagesPreuploadForcedAccount(9601, groupID, "fail-token", 0),
		newOpenAIImagesPreuploadForcedAccount(9602, groupID, "ok-token", 10),
	}
	h := newOpenAIImagesPreuploadHandlerForTest(t, accounts, newOpenAIImagesPreuploadMemoryCache(), nil)
	body := `{"model":"gpt-image-2","input":"draw a cat","stream":false}`
	w, c := newOpenAIImagesPreuploadForcedContext(groupID, "/openai/v1/responses", body)

	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.True(t, sawSuccessToken, "requests without imgref should retain ordinary account failover")
	require.Equal(t, "response", gjson.Get(w.Body.String(), "object").String())
}

func newOpenAIImagesPreuploadForcedContext(groupID int64, path string, body string) (*httptest.ResponseRecorder, *gin.Context) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:      101,
		GroupID: &groupID,
		User:    &service.User{ID: 1},
		Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
	return w, c
}

func seedOpenAIImagesPreuploadReadyFile(t *testing.T, store *openAIImagesPreuploadMemoryCache, refID string, owner string, account string, upstreamFileID string) {
	t.Helper()
	store.mu.Lock()
	defer store.mu.Unlock()
	store.files[refID] = service.OpenAIImagePreuploadFile{
		RefID:          refID,
		Owner:          owner,
		Account:        account,
		UpstreamFileID: upstreamFileID,
		Metadata: map[string]any{
			"field_name": "image",
			"filename":   refID + ".png",
			"mime_type":  "image/png",
			"size_bytes": 321,
			"width":      32,
			"height":     24,
		},
		Status:  service.OpenAIImagePreuploadStatusReady,
		Expires: time.Now().Add(time.Hour),
	}
}

func newOpenAIImagesPreuploadForcedAccount(id int64, groupID int64, token string, priority int) service.Account {
	account := newOpenAIImagesPreuploadBackendAccount(id, groupID, true)
	account.Priority = priority
	account.Credentials["access_token"] = token
	return account
}

func newOpenAIImagePreuploadBoundBackendClientForHandlerTest(t *testing.T, observe func(req *http.Request, body []byte)) (*req.Client, string) {
	t.Helper()
	backend, _, pngBase64 := newOpenAIImageScopedBackendSuccessClientForHandlerTest(t)
	client := newOpenAIImageTestReqClientForHandlerTest(t, func(req *http.Request) (*http.Response, error) {
		var body []byte
		if req.Body != nil {
			var err error
			body, err = io.ReadAll(req.Body)
			require.NoError(t, err)
			req.Body = io.NopCloser(bytes.NewReader(body))
		}
		if observe != nil {
			observe(req, body)
		}
		switch req.URL.String() {
		case "https://chatgpt.com/backend-api/sentinel/chat-requirements":
			if strings.Contains(req.Header.Get("Authorization"), "fail-token") {
				return newOpenAIImageTestHTTPResponseForHandlerTest(req, http.StatusTooManyRequests, nil, []byte(`{"detail":"account rate limited"}`)), nil
			}
		case "https://chatgpt.com/backend-api/files":
			t.Fatalf("preuploaded imgref must not be uploaded again: %s", string(body))
			return nil, context.Canceled
		}
		return backend.GetTransport().RoundTrip(req)
	})
	return client, pngBase64
}

func TestOpenAIImagesPreuploadRateLimit_BoundAccountIgnoresCodexReset(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := newOpenAIImagesPreuploadMemoryCache()
	seedOpenAIImagesPreuploadReadyFile(t, store, "imgref_rate_limit", "user:1", "9701", "file-preuploaded-rate-limit")
	client, _ := newOpenAIImagePreuploadBoundBackendClientForHandlerTest(t, nil)
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) { return client, nil })

	groupID := int64(9700)
	account := newOpenAIImagesPreuploadForcedAccount(9701, groupID, "bound-token", 0)
	resetAt := time.Now().Add(time.Hour)
	account.RateLimitResetAt = &resetAt
	h := newOpenAIImagesPreuploadHandlerForTest(t, []service.Account{account}, store, nil)
	body := `{"model":"gpt-image-2","prompt":"edit it","image":"sub2api-image-ref://imgref_rate_limit"}`
	w, c := newOpenAIImagesPreuploadForcedContext(groupID, "/openai/v1/images/edits", body)

	h.Images(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
}

var _ = config.Config{}
