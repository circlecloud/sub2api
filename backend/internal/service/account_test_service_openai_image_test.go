package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAccountTestOptionsImageUpscaleTextRestore(t *testing.T) {
	for _, value := range []string{"off", "auto", ""} {
		t.Run(value, func(t *testing.T) {
			task := &OpenAIImageTask{}
			err := (AccountTestOptions{ImageUpscaleTextRestore: &value}).ApplyImageUpscaleEncoding(task)
			if value == "" {
				require.ErrorContains(t, err, "image_upscale_text_restore")
			} else {
				require.NoError(t, err)
				require.Equal(t, value, task.imageUpscaleOptions.TextRestore)
			}
		})
	}
}

func TestAccountTestOptionsImageUpscaleOriginal(t *testing.T) {
	for _, tc := range []struct {
		name            string
		opts            AccountTestOptions
		wantOriginal    bool
		wantFormat      string
		wantCompression int
		wantBackground  string
	}{
		{"compatible defaults", AccountTestOptions{}, false, "webp", 90, "auto"},
		{"explicit compatible", AccountTestOptions{ImageUpscaleOriginal: new(false)}, false, "webp", 90, "auto"},
		{"original defaults", AccountTestOptions{ImageUpscaleOriginal: new(true)}, true, "webp", 90, "auto"},
		{"explicit zero", AccountTestOptions{ImageUpscaleOriginal: new(true), ImageUpscaleOutputCompression: new(0)}, true, "webp", 0, "auto"},
		{"png transparency", AccountTestOptions{ImageUpscaleOriginal: new(true), ImageUpscaleOutputFormat: new("png"), ImageUpscaleBackground: new("transparent")}, true, "png", 90, "transparent"},
		{"jpeg opaque", AccountTestOptions{ImageUpscaleOriginal: new(true), ImageUpscaleOutputFormat: new("jpeg"), ImageUpscaleOutputCompression: new(100), ImageUpscaleBackground: new("opaque")}, true, "jpeg", 100, "opaque"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &OpenAIImageTask{imageUpscaleSize: "2k", imageUpscaleQuality: "high"}
			require.NoError(t, tc.opts.ApplyImageUpscaleEncoding(task))
			require.Equal(t, tc.wantOriginal, task.imageUpscaleOriginal)
			require.Equal(t, tc.wantFormat, task.imageUpscaleOptions.OutputFormat)
			require.Equal(t, tc.wantCompression, *task.imageUpscaleOptions.OutputCompression)
			require.Equal(t, tc.wantBackground, task.imageUpscaleOptions.Background)
			require.Equal(t, "2k", task.imageUpscaleSize)
			require.Equal(t, "high", task.imageUpscaleQuality)
		})
	}
}

func TestAccountTestService_OpenAIImageFireFlyUsesNativeRouteWithoutOpenAIAccessToken(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/1/test", nil)

	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","guestId":"ims-guest-1","expires_in":"3600"}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/account-test"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/generated.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `generated-image`),
		fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 1)),
	}}
	repo := newFireFlyTestSettingRepo()
	repo.setValue(SettingKeyFireFlyBaseURL, "https://firefly-native.test")
	repo.setValue(SettingKeyFireFlyGeneratePath, "https://firefly-native.test/v3/custom/generate?mode=async")
	repo.setValue(SettingKeyFireFlyPollAttempts, "1")
	repo.setValue(SettingKeyFireFlyPollIntervalSeconds, "1")
	account := &Account{
		ID:          55,
		Name:        "openai-firefly",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Credentials: map[string]any{fireFlyAnonymousCredentialCountKey: 1},
		Concurrency: 1,
	}
	svc := &AccountTestService{
		httpUpstream:   upstream,
		settingService: newFireFlyTestSettingService(repo),
	}

	err := svc.testOpenAIAccountConnection(c, account, "gpt-image-2", "draw a cat", "")
	require.NoError(t, err)
	require.NotContains(t, rec.Body.String(), "No access token available")
	require.Contains(t, rec.Body.String(), "data:image/jpeg;base64,Z2VuZXJhdGVkLWltYWdl")
	require.Contains(t, rec.Body.String(), `"success":true`)
	require.Len(t, upstream.requests, 5)
	require.Equal(t, defaultFireFlyIMSTokenURL, upstream.requests[0].URL.String())
	require.Equal(t, "/v3/custom/generate", upstream.requests[1].URL.Path)
	require.Contains(t, collectAccountTestImageModeStatusText(parseAccountTestImageModeEvents(t, rec.Body.String())), "上游协议: /v3/custom/generate")
	require.Equal(t, "/v1/feature-auth-profile", upstream.requests[4].URL.Path)
	submitBody := upstream.bodies[1]
	require.Equal(t, "draw a cat", gjson.GetBytes(submitBody, "prompt").String())
	require.Equal(t, int64(1024), gjson.GetBytes(submitBody, "size.width").Int())
	require.Equal(t, int64(1024), gjson.GetBytes(submitBody, "size.height").Int())
	seeds := gjson.GetBytes(submitBody, "seeds").Array()
	require.Len(t, seeds, 1)
	require.Equal(t, int64(190654), seeds[0].Int())
	require.Equal(t, "text2image", gjson.GetBytes(submitBody, "generationMetadata.module").String())
	require.Equal(t, "ff-image-editor", gjson.GetBytes(submitBody, "generationMetadata.submodule").String())
	require.Equal(t, int64(3), gjson.GetBytes(submitBody, "generationSettings.detailLevel").Int())
	expectedNonce := fmt.Sprintf("%x", sha256.Sum256([]byte("ims-guest-1-draw a cat")))
	require.Equal(t, expectedNonce, upstream.requests[1].Header.Get("X-Nonce"))
	require.Equal(t, expectedNonce, upstream.requests[2].Header.Get("X-Nonce"))
	require.Equal(t, "gpt-image", gjson.GetBytes(submitBody, "modelId").String())
	require.Equal(t, "2", gjson.GetBytes(submitBody, "modelVersion").String())
	require.False(t, gjson.GetBytes(submitBody, "modelSpecificPayload.input_fidelity").Exists())
}

func TestAccountTestService_OpenAIImageFireFlyReferenceUsesNativeAuthentication(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		t.Run(string(downstream), func(t *testing.T) {
			upstream := &httpUpstreamRecorder{responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-reference-token","guestId":"ims-guest","expires_in":"3600"}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"id":"reference-blob","mediaType":"image/png"}`),
				fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/reference"}}}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/generated.jpg"}]}`),
				fireFlyImageHTTPResponse(http.StatusOK, `generated-image`),
				fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 1)),
			}}
			settings := newFireFlyTestSettingRepo()
			settings.setValue(SettingKeyFireFlyBaseURL, "https://firefly-native.test")
			settings.setValue(SettingKeyFireFlyPollAttempts, "1")
			account := &Account{ID: 55, Platform: PlatformOpenAI, Type: AccountTypeFireFly, Credentials: map[string]any{fireFlyAnonymousCredentialCountKey: 1}, Concurrency: 1}
			svc := &AccountTestService{httpUpstream: upstream, settingService: newFireFlyTestSettingService(settings)}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)
			image := testFireFlyPNGBytes(t)
			require.NoError(t, svc.testOpenAIAccountConnection(c, account, "gpt-image-2", "edit reference", string(downstream), AccountTestOptions{ImageDataURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(image)}))
			require.Len(t, upstream.requests, 6)
			require.Equal(t, defaultFireFlyIMSTokenURL, upstream.requests[0].URL.String())
			require.Equal(t, "Bearer ims-reference-token", upstream.requests[1].Header.Get("Authorization"))
			require.Equal(t, "Bearer ims-reference-token", upstream.requests[2].Header.Get("Authorization"))
			require.Equal(t, "/v2/3p-images/generate-async", upstream.requests[2].URL.Path)
			require.Contains(t, collectAccountTestImageModeStatusText(parseAccountTestImageModeEvents(t, rec.Body.String())), "上游协议: "+fireFlyEndpointPath(defaultFireFlyGeneratePath))
			require.Contains(t, string(upstream.bodies[1]), string(image))
			require.Equal(t, "reference-blob", gjson.GetBytes(upstream.bodies[2], "referenceBlobs.0.id").String())
			require.Equal(t, "edit reference", gjson.GetBytes(upstream.bodies[2], "prompt").String())
			require.Contains(t, rec.Body.String(), `"success":true`)
		})
	}
}

func TestAccountTestService_OpenAIImageFireFlyResolvesBoundProxyPoolMember(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/1/test", nil)

	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","guestId":"ims-guest-1","expires_in":"3600"}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/account-test-pool"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/generated-pool.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `generated-pool-image`),
		fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 1)),
	}}
	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}})
	repo := newFireFlyTestSettingRepo()
	repo.setValue(SettingKeyFireFlyBaseURL, "https://firefly-native.test")
	repo.setValue(SettingKeyFireFlyPollAttempts, "1")
	repo.setValue(SettingKeyFireFlyPollIntervalSeconds, "1")
	pool := &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount}
	account := &Account{
		ID:          57,
		Name:        "openai-firefly-pool",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Credentials: map[string]any{fireFlyAnonymousCredentialCountKey: 1},
		Concurrency: 1,
		ProxyID:     &pool.ID,
		Proxy:       pool,
	}
	svc := &AccountTestService{
		httpUpstream:   upstream,
		proxyResolver:  resolver,
		settingService: newFireFlyTestSettingService(repo),
	}

	err := svc.testOpenAIAccountConnection(c, account, "gpt-image-2", "draw a pool cat", "")
	require.NoError(t, err)
	require.NotContains(t, rec.Body.String(), ErrNoProxyPoolMembersAvailable.Error())
	require.Contains(t, rec.Body.String(), "data:image/jpeg;base64,Z2VuZXJhdGVkLXBvb2wtaW1hZ2U=")
	require.Contains(t, rec.Body.String(), `"success":true`)
	require.Len(t, upstream.requests, 5)
	require.Equal(t, []string{
		"http://pool-firefly.example:8080",
		"http://pool-firefly.example:8080",
		"http://pool-firefly.example:8080",
		"",
		"http://pool-firefly.example:8080",
	}, upstream.proxyURLs)
}

func TestAccountTestService_OpenAIImageFireFlyRoutesNonGPTImageModelToNativeRoute(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/1/test", nil)

	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","guestId":"ims-guest-1","expires_in":"3600"}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/account-test"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/generated.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `generated-image`),
		fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 1)),
	}}
	repo := newFireFlyTestSettingRepo()
	repo.setValue(SettingKeyFireFlyBaseURL, "https://firefly-native.test")
	repo.setValue(SettingKeyFireFlyPollAttempts, "1")
	repo.setValue(SettingKeyFireFlyPollIntervalSeconds, "1")
	account := &Account{
		ID:          56,
		Name:        "openai-firefly-imagen",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeFireFly,
		Credentials: map[string]any{fireFlyAnonymousCredentialCountKey: 1},
		Concurrency: 1,
	}
	svc := &AccountTestService{
		httpUpstream:   upstream,
		settingService: newFireFlyTestSettingService(repo),
	}

	err := svc.testOpenAIAccountConnection(c, account, "imagen-4", "draw an imagen cat", "")
	require.NoError(t, err)
	require.NotContains(t, rec.Body.String(), "Unsupported account type")
	require.Contains(t, rec.Body.String(), "data:image/jpeg;base64,Z2VuZXJhdGVkLWltYWdl")
	require.Contains(t, rec.Body.String(), `"success":true`)
	require.Len(t, upstream.requests, 5)
	require.Equal(t, "/v2/3p-images/generate-async", upstream.requests[1].URL.Path)
	require.Equal(t, "/v1/feature-auth-profile", upstream.requests[4].URL.Path)
	submitBody := upstream.bodies[1]
	require.Equal(t, "draw an imagen cat", gjson.GetBytes(submitBody, "prompt").String())
	require.Equal(t, "imagen", gjson.GetBytes(submitBody, "modelId").String())
	require.Equal(t, "4.0-generate-preview", gjson.GetBytes(submitBody, "modelVersion").String())
}

func TestAccountTestService_OpenAIImageOAuthHandlesOutputItemDoneFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/1/test", nil)

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
			},
			Body: io.NopCloser(strings.NewReader(
				"data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"ig_123\",\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\",\"revised_prompt\":\"draw a cat\",\"output_format\":\"png\"}}\n\n" +
					"data: {\"type\":\"response.completed\",\"response\":{\"created_at\":1710000006,\"tool_usage\":{\"image_gen\":{\"images\":1}},\"output\":[]}}\n\n" +
					"data: [DONE]\n\n",
			)),
		},
	}
	svc := &AccountTestService{httpUpstream: upstream}
	account := &Account{
		ID:       53,
		Name:     "openai-oauth",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "token-123",
			"plan_type":    "plus",
			"model_mapping": map[string]any{
				"gpt-image-2": "gpt-image-1.5",
			},
		},
	}

	// GPT Image 1.5 tries Images first; an unavailable endpoint falls back to Responses.
	upstream.responses = []*http.Response{
		{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"error":{"message":"Not Found"}}`))},
		upstream.resp,
	}
	err := svc.testOpenAIImageOAuth(c, context.Background(), account, "gpt-image-2", "draw a cat")
	require.NoError(t, err)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "/backend-api/codex/images/generations", upstream.requests[0].URL.Path)
	require.Equal(t, "gpt-image-1.5", gjson.GetBytes(upstream.bodies[0], "model").String())
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, "/backend-api/codex/responses", upstream.lastReq.URL.Path)
	require.Equal(t, "gpt-image-1.5", gjson.GetBytes(upstream.lastBody, "tools.0.model").String())
	require.Equal(t, HTTPUpstreamProfileOpenAI, HTTPUpstreamProfileFromContext(upstream.lastReq.Context()))
	require.Contains(t, rec.Body.String(), "Calling Codex /responses image tool")
	require.Contains(t, rec.Body.String(), "data:image/png;base64,aGVsbG8=")
	require.Contains(t, rec.Body.String(), "\"success\":true")
}

func TestAccountTestService_OpenAIImageAPIKeyUsesConfiguredV1BaseURLWithNilTLSProfileService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/1/test", nil)

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
			},
			Body: io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"aGVsbG8=","revised_prompt":"draw a cat"}]}`)),
		},
	}
	svc := &AccountTestService{
		httpUpstream: upstream,
		cfg:          &config.Config{},
	}
	account := &Account{
		ID:       54,
		Name:     "openai-apikey",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-api-key",
			"base_url": "https://image-upstream.example/v1",
		},
	}

	err := svc.testOpenAIImageAPIKey(c, context.Background(), account, "gpt-image-2", "draw a cat")
	require.NoError(t, err)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, HTTPUpstreamProfileOpenAI, HTTPUpstreamProfileFromContext(upstream.lastReq.Context()))
	require.Equal(t, "https://image-upstream.example/v1/images/generations", upstream.lastReq.URL.String())
	require.Equal(t, "Bearer test-api-key", upstream.lastReq.Header.Get("Authorization"))
	require.Contains(t, rec.Body.String(), "data:image/png;base64,aGVsbG8=")
	require.Contains(t, rec.Body.String(), "\"success\":true")
}

func TestAccountTestService_OpenAIImageAPIKeyOmitsUnsupportedResponseFormat(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, model := range []string{
		"gpt-image-1",
		"gpt-image-1-mini",
		"gpt-image-1.5",
		"gpt-image-2",
		"gpt-image-2-2026-04-21",
		"gpt-image-2.5-flare",
	} {
		t.Run(model, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/1/test", nil)

			upstream := &httpUpstreamRecorder{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"aGVsbG8="}]}`)),
				},
			}
			svc := &AccountTestService{httpUpstream: upstream, cfg: &config.Config{}}
			account := &Account{
				ID: 54, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "test-api-key"},
			}

			err := svc.testOpenAIAccountConnection(c, account, model, "draw a cat", AccountTestModeDefault)

			require.NoError(t, err)
			require.NotNil(t, upstream.lastReq)
			require.Equal(t, "https://api.openai.com/v1/images/generations", upstream.lastReq.URL.String())
			var payload map[string]any
			require.NoError(t, json.Unmarshal(upstream.lastBody, &payload))
			require.Equal(t, model, payload["model"])
			require.Equal(t, "draw a cat", payload["prompt"])
			require.Equal(t, float64(1), payload["n"])
			// GPT Image models always return base64 images and reject this legacy parameter.
			require.NotContains(t, payload, "response_format")
			require.Contains(t, rec.Body.String(), "data:image/png;base64,aGVsbG8=")
			require.Contains(t, rec.Body.String(), `"success":true`)
		})
	}
}
