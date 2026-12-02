package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPrepareResponsesImageTask_MatchesOriginalAliasAndPrefersQuality(t *testing.T) {
	_, c := newOpenAIImagesHandlerTestContext(1, "/v1/responses", "")
	key, _ := middleware2.GetAPIKeyFromContext(c)
	key.Group.Platform = service.PlatformOpenAI
	key.Group.ReasoningEffortMappings = []service.ReasoningEffortMapping{
		{From: "high", To: "medium", Model: "image-alias", MatchType: "exact"},
		{From: "high", To: "deny", Model: "gpt-image-2", MatchType: "exact"},
		{From: "low", To: "deny"},
	}
	h := &OpenAIGatewayHandler{gatewayService: &service.OpenAIGatewayService{}}
	body := []byte(`{"model":"image-alias","input":"draw","quality":"high","reasoning":{"effort":"low"},"tools":[{"type":"image_generation","quality":"low"}]}`)

	task, err := h.prepareResponsesImageTask(c, key, body, "image-alias", service.ChannelMappingResult{Mapped: true, MappedModel: "gpt-image-2"})

	require.NoError(t, err)
	require.NotNil(t, task)
	require.Equal(t, "image-alias", task.ReasoningEffortRequestModel)
	require.Equal(t, "gpt-image-2", task.RequestModel)
	require.Equal(t, "high", valueOfOpenAIImagePolicyTestString(task.RequestedReasoningEffort()))
	require.Equal(t, "medium", task.Quality)
	require.Equal(t, "medium", gjson.GetBytes(task.Body, "tools.0.quality").String())
	require.False(t, gjson.GetBytes(task.Body, "quality").Exists())
	require.False(t, gjson.GetBytes(task.Body, "reasoning.effort").Exists())
}

func TestOpenAIResponses_TextImageToolRetainsTextReasoningPolicy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(1, 1, []any{"chat_completions", "images_generations"})
	account.Extra = map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}
	delete(account.Credentials, "model_mapping")
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": {"application/json"}},
		body:       `{"id":"resp_text_quality","object":"response","model":"gpt-5.4","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":3,"output_tokens":4}}`,
	}
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, upstream, usageRepo)
	w, c := newOpenAIImagesHandlerTestContext(1, "/v1/responses", `{"model":"gpt-5.4","input":"hello","reasoning":{"effort":"high"},"tools":[{"type":"image_generation","quality":"low"}]}`)
	key, _ := middleware2.GetAPIKeyFromContext(c)
	key.Group.Platform = service.PlatformOpenAI
	key.Group.ReasoningEffortMappings = []service.ReasoningEffortMapping{{From: "high", To: "medium"}, {From: "low", To: "deny"}}

	h.Responses(c)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, upstream.requests, 1)
	require.Equal(t, "gpt-5.4", gjson.GetBytes(upstream.lastBody, "model").String())
	require.Equal(t, "medium", gjson.GetBytes(upstream.lastBody, "reasoning.effort").String())
	require.Equal(t, "low", gjson.GetBytes(upstream.lastBody, "tools.0.quality").String())
	require.False(t, gjson.GetBytes(upstream.lastBody, "quality").Exists())
	usage := usageRepo.snapshot()
	require.Equal(t, 1, usage.calls)
	require.Equal(t, "high", valueOfOpenAIImagePolicyTestString(usage.lastLog.RequestedReasoningEffort))
	require.Equal(t, "medium", valueOfOpenAIImagePolicyTestString(usage.lastLog.ReasoningEffort))
	require.False(t, service.OpenAIImagesEndpointFromContext(c.Request.Context()), "a text model with an image tool retains text admission")
}

func TestOpenAIResponsesImage_GIFToolModelChannelMappingUsesImagesUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	palette := color.Palette{color.Black, color.White}
	first := image.NewPaletted(image.Rect(0, 0, 1, 1), palette)
	second := image.NewPaletted(image.Rect(0, 0, 1, 1), palette)
	second.SetColorIndex(0, 0, 1)
	var animation bytes.Buffer
	require.NoError(t, gif.EncodeAll(&animation, &gif.GIF{
		Image: []*image.Paletted{first, second}, Delay: []int{20, 20}, LoopCount: 0,
	}))
	gifBase64 := base64.StdEncoding.EncodeToString(animation.Bytes())

	for _, tc := range []struct{ name, toolModel, upstreamModel string }{
		{name: "image model mapped to custom model", toolModel: "gpt-image-2", upstreamModel: "custom-drawing"},
		{name: "alias mapped to image model", toolModel: "paint", upstreamModel: "gpt-image-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const groupID = int64(29402)
			channelService := service.NewChannelService(openAIHandlerChannelRepoStub{
				channels: []service.Channel{{
					ID: 1, Name: "image channel", Status: service.StatusActive, GroupIDs: []int64{groupID},
					ModelMapping: map[string]map[string]string{service.PlatformOpenAI: {tc.toolModel: tc.upstreamModel}},
				}},
				groupPlatforms: map[int64]string{groupID: service.PlatformOpenAI},
			}, nil, nil, nil, nil)
			account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(294021, groupID, []any{"responses_native", "images_generations"})
			account.Extra = map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}
			delete(account.Credentials, "model_mapping")
			upstream := &openAIHandlerHTTPUpstreamStub{
				statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"application/json"}},
				body: `{"created":1710000000,"data":[{"b64_json":"` + gifBase64 + `","output_format":"gif"}]}`,
			}
			h := newOpenAIHandlerForEndpointCapabilityTestWithOptionalDeps(t, []service.Account{account}, &config.Config{}, upstream, nil, channelService)
			body := `{"model":"gpt-5.4","input":"draw an animated cat","stream":false,"tools":[{"type":"image_generation","model":"` + tc.toolModel + `","output_format":"gif","frame_count":9,"frame_duration_ms":200}]}`
			w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", body)
			key, _ := middleware2.GetAPIKeyFromContext(c)
			key.Group.Platform = service.PlatformOpenAI

			h.Responses(c)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Len(t, upstream.requests, 1)
			require.Equal(t, http.MethodPost, upstream.lastReq.Method)
			require.Equal(t, "/v1/images/generations", upstream.lastReq.URL.Path)
			require.Equal(t, tc.upstreamModel, gjson.GetBytes(upstream.lastBody, "model").String(), string(upstream.lastBody))
			require.Equal(t, "gif", gjson.GetBytes(upstream.lastBody, "output_format").String())
			require.Equal(t, int64(9), gjson.GetBytes(upstream.lastBody, "frame_count").Int())
			require.Equal(t, int64(200), gjson.GetBytes(upstream.lastBody, "frame_duration_ms").Int())
			require.Equal(t, "response", gjson.GetBytes(w.Body.Bytes(), "object").String())
			require.Equal(t, "image_generation_call", gjson.GetBytes(w.Body.Bytes(), "output.0.type").String())
			require.Equal(t, gifBase64, gjson.GetBytes(w.Body.Bytes(), "output.0.result").String())
		})
	}
}

func TestOpenAIImageModel_BackendIgnoresCodexCooldownAfterSlotWait(t *testing.T) {
	gin.SetMode(gin.TestMode)
	type requestMetadataKey struct{}

	for _, tc := range []struct {
		name       string
		path       string
		body       string
		object     string
		resultPath string
	}{
		{
			name:       "responses_preupload_bound",
			path:       "/openai/v1/responses",
			body:       `{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_text","text":"edit it"},{"type":"input_image","image_url":"sub2api-image-ref://imgref_slot_admission"}]}],"stream":false}`,
			object:     "response",
			resultPath: "output.0.result",
		},
		{
			name:       "chat_completions_backend_fallback",
			path:       "/openai/v1/chat/completions",
			body:       `{"model":"gpt-image-2","messages":[{"role":"user","content":"draw a cat"}],"stream":false}`,
			object:     "chat.completion",
			resultPath: "choices.0.message.content",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			groupID := int64(29400)
			account := newOpenAIImagesPreuploadForcedAccount(29401, groupID, "bound-token", 0)
			resetAt := time.Now().Add(time.Hour)
			account.RateLimitResetAt = &resetAt
			store := newOpenAIImagesPreuploadMemoryCache()
			seedOpenAIImagesPreuploadReadyFile(t, store, "imgref_slot_admission", "user:1", "29401", "file-slot-admission")

			var queued atomic.Bool
			var queueEntries, queuedAcquires, conversationCalls atomic.Int32
			cache := &concurrencyCacheMock{
				acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
				acquireAccountSlotFn: func(ctx context.Context, accountID int64, _ int, _ string) (bool, error) {
					require.Equal(t, account.ID, accountID)
					require.Equal(t, tc.name, ctx.Value(requestMetadataKey{}))
					if !queued.Load() {
						return false, nil
					}
					require.False(t, service.OpenAIImagesEndpointFromContext(ctx), "queued acquisition retains the handler's endpoint permissions")
					queuedAcquires.Add(1)
					return true, nil
				},
				incrementAccountWaitCountFn: func(ctx context.Context, accountID int64, _ int) (bool, error) {
					require.Equal(t, account.ID, accountID)
					require.False(t, service.OpenAIImagesEndpointFromContext(ctx), "the wait plan uses the handler's existing endpoint permissions")
					queueEntries.Add(1)
					queued.Store(true)
					return true, nil
				},
			}
			var conversationBody []byte
			client, pngBase64 := newOpenAIImagePreuploadBoundBackendClientForHandlerTest(t, func(request *http.Request, body []byte) {
				if request.URL.String() == "https://chatgpt.com/backend-api/f/conversation" {
					require.Equal(t, "Bearer bound-token", request.Header.Get("Authorization"))
					conversationCalls.Add(1)
					conversationBody = append([]byte(nil), body...)
				}
			})
			withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(string) (*req.Client, error) { return client, nil })
			cfg := &config.Config{}
			cfg.Gateway.Scheduling.FallbackWaitTimeout = time.Second
			cfg.Gateway.Scheduling.FallbackMaxWaiting = 1
			h := newOpenAIImagesPreuploadHandlerWithConcurrencyForTest(t, []service.Account{account}, store, nil, cfg, cache)
			w, c := newOpenAIImagesPreuploadForcedContext(groupID, tc.path, tc.body)
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), requestMetadataKey{}, tc.name))

			if tc.object == "response" {
				h.Responses(c)
			} else {
				h.ChatCompletions(c)
			}

			require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
			require.Equal(t, int32(1), queueEntries.Load(), "the request must exercise account waiting before terminal slot admission")
			require.Equal(t, int32(1), queuedAcquires.Load())
			require.Equal(t, int32(1), atomic.LoadInt32(&cache.releaseAccountCalled))
			require.Equal(t, int32(1), conversationCalls.Load(), "the admitted request must reach the backend exactly once")
			require.Equal(t, tc.object, gjson.Get(w.Body.String(), "object").String())
			require.Contains(t, gjson.Get(w.Body.String(), tc.resultPath).String(), pngBase64)
			if tc.object == "response" {
				require.Contains(t, string(conversationBody), "file-service://file-slot-admission")
			}
			requestCtx := c.Request.Context()
			require.False(t, service.OpenAIImagesEndpointFromContext(requestCtx), "image admission preserves the handler's endpoint permissions")
			require.True(t, service.OpenAIImageGenerationIntentFromContext(requestCtx))
			require.True(t, service.WithOpenAIImageRequestRetryState(requestCtx) == requestCtx)
			require.Equal(t, tc.name, requestCtx.Value(requestMetadataKey{}))
		})
	}
}

func TestOpenAIResponsesImage_EligibilityFallbackRebuildsTaskForChannelTarget(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, target, options, requested, quality string
		first, second                             []service.ReasoningEffortMapping
		text                                      bool
	}{
		{"image to text", "gpt-5.4", `"reasoning":{"effort":"high"},"tools":[{"type":"image_generation","quality":"low"}]`, "high", "medium", []service.ReasoningEffortMapping{{From: "low", To: "high"}}, []service.ReasoningEffortMapping{{From: "high", To: "medium"}, {From: "medium", To: "deny"}, {From: "low", To: "deny"}}, true},
		{"image target changes", "gpt-image-2.5-sunburst", `"reasoning":{"effort":"xhigh"},"tools":[{"type":"image_generation"}]`, "xhigh", "xhigh", []service.ReasoningEffortMapping{{From: "xhigh", To: "high"}}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channelService := service.NewChannelService(openAIHandlerChannelRepoStub{
				channels: []service.Channel{
					{ID: 1, Name: "first image channel", Status: service.StatusActive, GroupIDs: []int64{1}, ModelMapping: map[string]map[string]string{service.PlatformOpenAI: {"image-alias": "gpt-image-2"}}},
					{ID: 2, Name: "fallback channel", Status: service.StatusActive, GroupIDs: []int64{2}, ModelMapping: map[string]map[string]string{service.PlatformOpenAI: {"image-alias": tc.target}}},
				},
				groupPlatforms: map[int64]string{1: service.PlatformOpenAI, 2: service.PlatformOpenAI},
			}, nil, nil, nil, nil)
			account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(2, 2, []any{"chat_completions", "images_generations"})
			account.Extra = map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}
			delete(account.Credentials, "model_mapping")
			upstream := &openAIHandlerHTTPUpstreamStub{statusCode: http.StatusOK, headers: http.Header{"Content-Type": {"application/json"}}}
			if tc.text {
				upstream.body = `{"id":"resp_fallback_text","object":"response","model":"gpt-5.4","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":3,"output_tokens":4}}`
			} else {
				upstream.body = `{"id":"resp_fallback_image","object":"response","model":"gpt-image-2.5-sunburst","output":[{"type":"image_generation_call","result":"aW1hZ2U=","output_format":"png"}],"usage":{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"image_tokens":4}}}`
			}
			cfg := &config.Config{RunMode: config.RunModeStandard}
			usageRepo := &openAIHandlerUsageLogRepoStub{}
			h := newOpenAIHandlerForEndpointCapabilityTestWithOptionalDeps(t, []service.Account{account}, cfg, upstream, usageRepo, channelService)
			configureOpenAIImagePolicyGroupRPM(t, h, cfg, &openAIImagePolicyGroupRPMCache{failGroupID: 1})
			w, c := newOpenAIImagesHandlerTestContext(1, "/v1/responses", `{"model":"image-alias","input":"draw",`+tc.options+`}`)
			key, _ := middleware2.GetAPIKeyFromContext(c)
			first := key.Group
			first.Platform, first.Status, first.RPMLimit = service.PlatformOpenAI, service.StatusActive, 1
			first.ReasoningEffortMappings = tc.first
			second := &service.Group{ID: 2, Platform: service.PlatformOpenAI, Status: service.StatusActive, AllowImageGeneration: true, ReasoningEffortMappings: tc.second}
			c.Set(string(middleware2.ContextKeyBillingGroupSelection), &service.APIKeyGroupSelection{Group: first})
			c.Set(string(middleware2.ContextKeyBillingGroupCandidates), []*service.APIKeyGroupSelection{{Group: first}, {Group: second, SortOrder: 1}})

			h.Responses(c)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Len(t, upstream.requests, 1)
			if tc.text {
				require.Equal(t, tc.target, gjson.GetBytes(upstream.lastBody, "model").String(), string(upstream.lastBody))
				require.Equal(t, "medium", gjson.GetBytes(upstream.lastBody, "reasoning.effort").String())
				require.Equal(t, "low", gjson.GetBytes(upstream.lastBody, "tools.0.quality").String())
				require.Equal(t, "message", gjson.GetBytes(w.Body.Bytes(), "output.0.type").String())
			} else {
				require.Equal(t, "gpt-6-luna", gjson.GetBytes(upstream.lastBody, "model").String())
				require.Equal(t, tc.target, gjson.GetBytes(upstream.lastBody, "tools.0.model").String(), string(upstream.lastBody))
				require.Equal(t, tc.quality, gjson.GetBytes(upstream.lastBody, "tools.0.quality").String())
				require.False(t, gjson.GetBytes(upstream.lastBody, "reasoning.effort").Exists())
			}
			usage := usageRepo.snapshot()
			require.Equal(t, 1, usage.calls)
			require.Equal(t, tc.requested, valueOfOpenAIImagePolicyTestString(usage.lastLog.RequestedReasoningEffort))
			require.Equal(t, tc.quality, valueOfOpenAIImagePolicyTestString(usage.lastLog.ReasoningEffort))
		})
	}
}

func TestMaybeHandleResponsesImageRoute_PreservesPlatformCompactAndNonImageBoundaries(t *testing.T) {
	h := &OpenAIGatewayHandler{gatewayService: &service.OpenAIGatewayService{}}
	newContext := func(path string) *gin.Context {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, path, nil)
		return c
	}

	t.Run("grok platform", func(t *testing.T) {
		apiKey := &service.APIKey{Group: &service.Group{Platform: service.PlatformGrok}}
		handled := h.maybeHandleResponsesImageRoute(
			newContext("/v1/responses"),
			apiKey,
			middleware2.AuthSubject{},
			nil,
			nil,
			"grok-imagine",
			service.OpenAIEndpointCapabilityResponses,
			service.ChannelMappingResult{},
			time.Time{},
			nil,
			nil,
		)
		require.False(t, handled)
	})

	t.Run("kiro platform", func(t *testing.T) {
		apiKey := &service.APIKey{Group: &service.Group{Platform: service.PlatformKiro}}
		handled := h.maybeHandleResponsesImageRoute(
			newContext("/v1/responses"),
			apiKey,
			middleware2.AuthSubject{},
			nil,
			nil,
			"gpt-image-2",
			service.OpenAIEndpointCapabilityResponsesNative,
			service.ChannelMappingResult{MappedModel: "gpt-image-2"},
			time.Time{},
			nil,
			nil,
		)
		require.False(t, handled)
	})

	t.Run("non-image native responses", func(t *testing.T) {
		apiKey := &service.APIKey{Group: &service.Group{Platform: service.PlatformOpenAI}}
		handled := h.maybeHandleResponsesImageRoute(
			newContext("/v1/responses"),
			apiKey,
			middleware2.AuthSubject{},
			nil,
			nil,
			"gpt-5.4",
			service.OpenAIEndpointCapabilityResponsesNative,
			service.ChannelMappingResult{MappedModel: "gpt-5.4"},
			time.Time{},
			nil,
			nil,
		)
		require.False(t, handled)
	})

	t.Run("compact endpoint", func(t *testing.T) {
		apiKey := &service.APIKey{Group: &service.Group{Platform: service.PlatformOpenAI}}
		handled := h.maybeHandleResponsesImageRoute(
			newContext("/v1/responses/compact"),
			apiKey,
			middleware2.AuthSubject{},
			nil,
			nil,
			"gpt-image-2",
			service.OpenAIEndpointCapabilityResponsesCompact,
			service.ChannelMappingResult{MappedModel: "gpt-image-2"},
			time.Time{},
			nil,
			nil,
		)
		require.False(t, handled)
	})
}

func TestMaybeHandleResponsesImageRoute_FallsBackToDefaultAPIKeyImagesCapability(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9930)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_responses_images_fallback"},
		},
		body: `{"created":1710000000,"data":[{"b64_json":"ZmFsbGJhY2s=","revised_prompt":"draw a fallback cat","output_format":"png"}],"usage":{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"image_tokens":1}}}`,
	}
	accounts := []service.Account{
		{
			ID:          993001,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"api_key": "sk-images-default"},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
			},
		},
		{
			ID:          993002,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    10,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				"api_key":             "sk-images-explicit",
				"openai_capabilities": []any{"chat_completions", "images_generations"},
			},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
			},
		},
	}
	cfg := &config.Config{}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, cfg, upstream, usageRepo)
	body := []byte(`{"model":"gpt-image-2","input":"draw a fallback cat","tools":[{"type":"image_generation"}]}`)
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", string(body))
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	require.True(t, ok)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	require.True(t, ok)
	streamStarted := false

	handled := h.maybeHandleResponsesImageRoute(
		c,
		apiKey,
		subject,
		nil,
		body,
		"gpt-image-2",
		service.OpenAIEndpointCapabilityResponsesNative,
		service.ChannelMappingResult{MappedModel: "gpt-image-2"},
		time.Now(),
		&streamStarted,
		nil,
	)

	require.True(t, handled)
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, int64(993001), upstream.lastAccountID)
	require.Equal(t, "/v1/images/generations", upstream.lastReq.URL.Path)
	require.Equal(t, "application/json", upstream.lastReq.Header.Get("Content-Type"))
	require.Equal(t, "gpt-image-2", gjson.GetBytes(upstream.lastBody, "model").String())
	require.Equal(t, "draw a fallback cat", gjson.GetBytes(upstream.lastBody, "prompt").String())
	require.Contains(t, w.Body.String(), "image_generation_call")
	require.Contains(t, w.Body.String(), "ZmFsbGJhY2s=")
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog.UpstreamEndpoint)
	require.Equal(t, "/v1/images/generations", *usageRepo.snapshot().lastLog.UpstreamEndpoint)
}

func TestResponsesImageRouteAccountSupportsPlan_RequiresNativeResponsesCapability(t *testing.T) {
	nativePlan := service.OpenAIImageRoutePlan{
		Upstream:           service.OpenAIImageProtocolResponses,
		EndpointCapability: service.OpenAIEndpointCapabilityResponsesNative,
	}
	imagesPlan := service.OpenAIImageRoutePlan{Upstream: service.OpenAIImageProtocolImages}
	imagesOnly := &service.Account{
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Credentials: map[string]any{
			"openai_capabilities": []any{"images_generations"},
		},
	}

	require.False(t, responsesImageRouteAccountSupportsPlan(nativePlan, imagesOnly))
	require.True(t, responsesImageRouteAccountSupportsPlan(imagesPlan, imagesOnly))
}

func TestSelectResponsesImageRouteCandidateAccount_NativeIncompatibilityDoesNotExcludeImagesFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		groupID   = int64(99303)
		accountID = int64(993031)
	)
	account := newOpenAIResponsesImagesFallbackAPIKeyAccount(accountID, groupID, 0)
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, nil, nil)
	body := []byte(`{"model":"gpt-image-2","input":"draw through fallback","tools":[{"type":"image_generation"}]}`)
	task, err := service.ParseOpenAIResponsesImageTask(body)
	require.NoError(t, err)
	fireFlyConstraint := service.ComputeFireFlyImageConstraintsForTask(task)
	plans, err := service.PlanOpenAIResponsesImageRouteCandidates(service.OpenAIImageRoutePlanInput{
		Task:              task,
		FireFlyConstraint: &fireFlyConstraint,
	})
	require.NoError(t, err)
	require.Len(t, plans, 3)
	require.Equal(t, service.OpenAIImageProtocolExcel, plans[2].Upstream)
	require.Equal(t, service.OpenAIImageProtocolResponses, plans[0].Upstream)
	require.Equal(t, service.OpenAIImageProtocolImages, plans[1].Upstream)

	_, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", string(body))
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	require.True(t, ok)
	routeExcludedAccountIDs := map[service.OpenAIImageProtocol]map[int64]struct{}{
		service.OpenAIImageProtocolResponses: {accountID: {}},
	}

	selection, _, selectedPlan, err := h.selectResponsesImageRouteCandidateAccount(
		c,
		apiKey,
		task,
		plans,
		fireFlyConstraint,
		"",
		routeExcludedAccountIDs,
	)
	require.NoError(t, err)
	require.NotNil(t, selection)
	require.NotNil(t, selection.Account)
	require.Equal(t, accountID, selection.Account.ID)
	require.Equal(t, service.OpenAIImageProtocolImages, selectedPlan.Upstream)
	releaseAcquiredAccountSelection(selection)
}

func TestOpenAIResponsesImage_ImagesOnlyAPIKeyFallbackPreservesAccountModelMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		groupID   = int64(99304)
		accountID = int64(993041)
	)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"application/json"}},
		body:       `{"created":1710000000,"data":[{"b64_json":"bWFwcGVkLWZhbGxiYWNr","output_format":"png"}]}`,
	}
	accounts := []service.Account{{
		ID:          accountID,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":             "sk-images-only-mapped",
			"openai_capabilities": []any{"images_generations"},
			"model_mapping": map[string]any{
				"gpt-image-2": "gpt-image-2-vip",
			},
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, nil)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{"model":"gpt-image-2","input":"draw through mapped fallback","tools":[{"type":"image_generation"}]}`)
	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, []int64{accountID}, upstream.accountIDs)
	require.Len(t, upstream.requests, 1)
	require.Equal(t, "/v1/images/generations", upstream.requests[0].URL.Path)
	require.Equal(t, "gpt-image-2-vip", gjson.GetBytes(upstream.bodies[0], "model").String())
	require.Contains(t, w.Body.String(), "bWFwcGVkLWZhbGxiYWNr")
}

func TestMaybeHandleResponsesImageRoute_GPTImage2EditFallsBackToImagesOnlyAPIKey(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(99305)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"application/json"}},
		body:       `{"created":1710000000,"data":[{"b64_json":"ZWRpdGVk","output_format":"png"}]}`,
	}
	accounts := []service.Account{{
		ID:          993051,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":             "sk-images-edits-only",
			"openai_capabilities": []any{"images_edits"},
			"model_mapping": map[string]any{
				"gpt-image-2": "gpt-image-2-vip",
			},
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, nil)
	body := []byte(`{
		"model":"gpt-image-2",
		"tools":[{"type":"image_generation"}],
		"input":[{"role":"user","content":[
			{"type":"input_text","text":"edit this cat"},
			{"type":"input_image","image_url":"data:image/png;base64,iVBORw0KGgo="}
		]}]
	}`)
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", string(body))

	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, int64(993051), upstream.lastAccountID)
	require.Equal(t, "/v1/images/edits", upstream.lastReq.URL.Path)
	require.Contains(t, upstream.lastReq.Header.Get("Content-Type"), "multipart/form-data")
	require.NoError(t, upstream.lastReq.ParseMultipartForm(1<<20))
	require.Equal(t, "gpt-image-2-vip", upstream.lastReq.FormValue("model"))
	require.Contains(t, w.Body.String(), "ZWRpdGVk")
}

func TestOpenAIResponsesImage_ImagesFallbackEmptyDataFailsOverToNextAPIKey(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		groupID         = int64(9933)
		firstAccountID  = int64(993301)
		secondAccountID = int64(993302)
	)
	upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, accountID int64) (*http.Response, error) {
		header := http.Header{"Content-Type": []string{"application/json"}}
		body := `{"created":1710000000,"data":[]}`
		header.Set("X-Request-Id", "req_empty_first")
		if accountID == secondAccountID {
			header.Set("X-Request-Id", "req_success_second")
			body = `{"created":1710000001,"data":[{"b64_json":"c2Vjb25kLWFjY291bnQ=","output_format":"png"}]}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}}
	accounts := []service.Account{
		newOpenAIResponsesImagesFallbackAPIKeyAccount(firstAccountID, groupID, 0),
		newOpenAIResponsesImagesFallbackAPIKeyAccount(secondAccountID, groupID, 10),
	}
	cfg := &config.Config{}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, cfg, upstream, nil)
	h.maxAccountSwitches = 2

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{"model":"gpt-image-2","input":"draw after empty data","tools":[{"type":"image_generation"}]}`)
	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, []int64{firstAccountID, secondAccountID}, upstream.accountIDs)
	require.Contains(t, w.Body.String(), "c2Vjb25kLWFjY291bnQ=")
	require.Equal(t, "completed", gjson.Get(w.Body.String(), "status").String())
	rawEvents, ok := c.Get(service.OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := rawEvents.([]*service.OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.NotEmpty(t, events)
	require.Equal(t, "req_empty_first", events[0].UpstreamRequestID)
	require.Equal(t, "/v1/images/generations", events[0].UpstreamURL)
}

func TestOpenAIResponsesImage_ImagesFallbackSSEFailureFailsOverBeforeFinalEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		groupID         = int64(9934)
		firstAccountID  = int64(993401)
		secondAccountID = int64(993402)
	)
	upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, accountID int64) (*http.Response, error) {
		header := http.Header{
			"Content-Type": []string{"text/event-stream"},
			"X-Request-Id": []string{"req_sse_first"},
		}
		body := "event: response.failed\n" +
			`data: {"type":"response.failed","response":{"id":"resp_sse_first","status":"failed","error":{"type":"server_error","code":"server_error","message":"temporary image backend failure"}}}` + "\n\n"
		if accountID == secondAccountID {
			header.Set("X-Request-Id", "req_sse_second")
			body = `data: {"type":"image_generation.completed","b64_json":"c3NlLXNlY29uZC1hY2NvdW50","output_format":"png"}` + "\n\n" +
				"data: [DONE]\n\n"
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}}
	accounts := []service.Account{
		newOpenAIResponsesImagesFallbackAPIKeyAccount(firstAccountID, groupID, 0),
		newOpenAIResponsesImagesFallbackAPIKeyAccount(secondAccountID, groupID, 10),
	}
	cfg := &config.Config{}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, cfg, upstream, nil)
	h.maxAccountSwitches = 2

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{"model":"gpt-image-2","input":"draw after sse failure","stream":true,"tools":[{"type":"image_generation"}]}`)
	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, []int64{firstAccountID, secondAccountID}, upstream.accountIDs)
	require.Contains(t, w.Body.String(), "c3NlLXNlY29uZC1hY2NvdW50")
	require.Contains(t, w.Body.String(), "event: response.completed")
	require.NotContains(t, w.Body.String(), "event: response.failed")
}

func newOpenAIResponsesImagesFallbackAPIKeyAccount(id int64, groupID int64, priority int) service.Account {
	return service.Account{
		ID:          id,
		Name:        fmt.Sprintf("images-fallback-%d", id),
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    priority,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":             fmt.Sprintf("sk-images-%d", id),
			"openai_capabilities": []any{"images_generations"},
		},
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}
}

func disabledMaybeHandleResponsesImageRouteSeparatesTextAndImageModelMappings(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name                string
		channelMapping      service.ChannelMappingResult
		accountModelMapping string
		wantUpstreamModel   string
	}{
		{
			name:                "text channel and account mappings keep original image model",
			channelMapping:      service.ChannelMappingResult{Mapped: true, MappedModel: "gpt-5.4-mini"},
			accountModelMapping: "gpt-5.4",
			wantUpstreamModel:   "gpt-image-2",
		},
		{
			name:              "valid image channel mapping is used",
			channelMapping:    service.ChannelMappingResult{Mapped: true, MappedModel: "gpt-image-9"},
			wantUpstreamModel: "gpt-image-9",
		},
		{
			name:                "valid image account mapping is used",
			channelMapping:      service.ChannelMappingResult{},
			accountModelMapping: "gpt-image-8",
			wantUpstreamModel:   "gpt-image-8",
		},
	}

	for index, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			groupID := int64(99310 + index)
			upstream := &openAIHandlerHTTPUpstreamStub{
				statusCode: http.StatusOK,
				headers:    http.Header{"Content-Type": []string{"application/json"}},
				body:       `{"created":1710000000,"data":[{"b64_json":"bWFwcGVk","output_format":"png"}]}`,
			}
			account := newOpenAIResponsesImagesFallbackAPIKeyAccount(int64(993100+index), groupID, 0)
			if tc.accountModelMapping != "" {
				account.Credentials["model_mapping"] = map[string]any{"gpt-image-2": tc.accountModelMapping}
			}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, upstream, nil)
			body := []byte(`{"model":"gpt-image-2","input":"draw with mappings","tools":[{"type":"image_generation"}]}`)
			w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", string(body))
			apiKey, ok := middleware2.GetAPIKeyFromContext(c)
			require.True(t, ok)
			subject, ok := middleware2.GetAuthSubjectFromContext(c)
			require.True(t, ok)

			handled := h.maybeHandleResponsesImageRoute(
				c, apiKey, subject, nil, body, "gpt-image-2",
				service.OpenAIEndpointCapabilityResponsesNative,
				tc.channelMapping, time.Now(), nil, nil,
			)

			require.True(t, handled)
			require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
			require.NotNil(t, upstream.lastReq)
			require.Equal(t, "/v1/images/generations", upstream.lastReq.URL.Path)
			require.Equal(t, tc.wantUpstreamModel, gjson.GetBytes(upstream.lastBody, "model").String())
		})
	}
}

func TestMaybeHandleResponsesImageRoute_TextResponsesWithTextMappingIsNotMisclassified(t *testing.T) {
	h := &OpenAIGatewayHandler{gatewayService: &service.OpenAIGatewayService{}}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	apiKey := &service.APIKey{Group: &service.Group{Platform: service.PlatformOpenAI}}
	body := []byte(`{"model":"gpt-5.4","input":"answer normally","tools":[{"type":"image_generation"}]}`)

	handled := h.maybeHandleResponsesImageRoute(
		c, apiKey, middleware2.AuthSubject{}, nil, body, "gpt-5.4",
		service.OpenAIEndpointCapabilityResponsesNative,
		service.ChannelMappingResult{Mapped: true, MappedModel: "gpt-5.4-mini"},
		time.Now(), nil, nil,
	)

	require.False(t, handled)
}

func TestMaybeHandleResponsesImageRoute_PrefersNativeResponsesBeforeImagesFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9932)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"application/json"}},
		body:       `{"id":"resp_native_first","object":"response","model":"gpt-image-2","usage":{"input_tokens":2,"output_tokens":3,"output_tokens_details":{"image_tokens":1}},"tools":[{"type":"image_generation","output_format":"png"}],"output":[{"type":"image_generation_call","result":"bmF0aXZl","output_format":"png"}]}`,
	}
	accounts := []service.Account{
		{
			ID:          993201,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    100,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				"api_key":             "sk-images-only",
				"openai_capabilities": []any{"images_generations"},
			},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
			},
		},
		{
			ID:          993202,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				"api_key":             "sk-native-and-images",
				"openai_capabilities": []any{"chat_completions", "embeddings", "images_generations"},
			},
		},
	}
	cfg := &config.Config{}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, cfg, upstream, nil)
	body := []byte(`{"model":"gpt-image-2","input":"draw native first","tools":[{"type":"image_generation"}]}`)
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", string(body))
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	require.True(t, ok)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	require.True(t, ok)

	handled := h.maybeHandleResponsesImageRoute(
		c, apiKey, subject, nil, body, "gpt-image-2",
		service.OpenAIEndpointCapabilityResponsesNative,
		service.ChannelMappingResult{MappedModel: "gpt-image-2"},
		time.Now(), nil, nil,
	)

	require.True(t, handled)
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, int64(993202), upstream.lastAccountID)
	require.Equal(t, "/v1/responses", upstream.lastReq.URL.Path)
}

func disabledMaybeHandleResponsesImageRoutePaidOAuthKeepsNativeResponsesRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(99322)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"application/json"}},
		body:       `{"id":"resp_oauth_native","object":"response","model":"gpt-image-2","usage":{"input_tokens":2,"output_tokens":3,"output_tokens_details":{"image_tokens":1}},"tools":[{"type":"image_generation","output_format":"png"}],"output":[{"type":"image_generation_call","result":"b2F1dGgtbmF0aXZl","output_format":"png"}]}`,
	}
	accounts := []service.Account{{
		ID:          993221,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"access_token":       "paid-token",
			"refresh_token":      "paid-refresh-token",
			"plan_type":          "plus",
			"chatgpt_account_id": "acct-paid",
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, nil)
	body := []byte(`{"model":"gpt-image-2","input":"draw with oauth","tools":[{"type":"image_generation"}]}`)
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", string(body))
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	require.True(t, ok)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	require.True(t, ok)

	handled := h.maybeHandleResponsesImageRoute(
		c, apiKey, subject, nil, body, "gpt-image-2",
		service.OpenAIEndpointCapabilityResponsesNative,
		service.ChannelMappingResult{}, time.Now(), nil, nil,
	)

	require.True(t, handled)
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, int64(993221), upstream.lastAccountID)
	require.Contains(t, []string{"/v1/responses", "/backend-api/codex/responses"}, upstream.lastReq.URL.Path)
	require.Contains(t, w.Body.String(), "b2F1dGgtbmF0aXZl")
}

func TestMaybeHandleResponsesImageRoute_NativePoolFailureSwitchesToDistinctImagesOnlyAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		groupID      = int64(99325)
		nativeID     = int64(993251)
		imagesOnlyID = int64(993252)
	)
	upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, accountID int64) (*http.Response, error) {
		status := http.StatusInternalServerError
		body := `{"error":{"type":"server_error","message":"native responses unavailable"}}`
		if accountID == imagesOnlyID {
			status = http.StatusOK
			body = `{"created":1710000000,"data":[{"b64_json":"aW1hZ2VzLW9ubHk=","output_format":"png"}]}`
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}}
	accounts := []service.Account{
		{
			ID:          nativeID,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				"api_key":             "sk-native-only",
				"openai_capabilities": []any{"chat_completions"},
			},
		},
		{
			ID:          imagesOnlyID,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    100,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{
				"api_key":             "sk-images-only",
				"openai_capabilities": []any{"images_generations"},
			},
		},
	}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, nil)
	h.maxAccountSwitches = 2

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{"model":"gpt-image-2","input":"draw after native failure","tools":[{"type":"image_generation"}]}`)
	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, []int64{nativeID, imagesOnlyID}, upstream.accountIDs)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "/v1/responses", upstream.requests[0].URL.Path)
	require.Equal(t, "/v1/images/generations", upstream.requests[1].URL.Path)
	require.Contains(t, w.Body.String(), "aW1hZ2VzLW9ubHk=")
}

func TestOpenAIResponsesImage_CombinedAPIKeyGenerationFailureFallsBackToImagesWithMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		groupID   = int64(99326)
		accountID = int64(993261)
	)
	upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, _ int64) (*http.Response, error) {
		header := http.Header{"Content-Type": []string{"application/json"}}
		if req.URL.Path == "/v1/responses" {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Header:     header,
				Body:       io.NopCloser(strings.NewReader(`{"error":{"type":"server_error","message":"native responses unavailable"}}`)),
				Request:    req,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader(`{"created":1710000000,"data":[{"b64_json":"Y29tYmluZWQtZ2VuZXJhdGlvbg==","output_format":"png"}]}`)),
			Request:    req,
		}, nil
	}}
	account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(accountID, groupID, []any{"chat_completions", "images_generations"})
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, upstream, nil)
	h.maxAccountSwitches = 2

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{"model":"gpt-image-2","input":"draw after native failure","tools":[{"type":"image_generation"}]}`)
	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, []int64{accountID, accountID}, upstream.accountIDs)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "/v1/responses", upstream.requests[0].URL.Path)
	require.Equal(t, "/v1/images/generations", upstream.requests[1].URL.Path)
	require.Equal(t, "gpt-image-2-vip", gjson.GetBytes(upstream.bodies[1], "model").String())
	require.Contains(t, w.Body.String(), "Y29tYmluZWQtZ2VuZXJhdGlvbg==")
}

func TestOpenAIResponsesImage_CombinedAPIKeyEditFailureFallsBackToImagesWithMultipartMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		groupID   = int64(99327)
		accountID = int64(993271)
	)
	upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, _ int64) (*http.Response, error) {
		header := http.Header{"Content-Type": []string{"application/json"}}
		if req.URL.Path == "/v1/responses" {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Header:     header,
				Body:       io.NopCloser(strings.NewReader(`{"error":{"type":"server_error","message":"native responses unavailable"}}`)),
				Request:    req,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader(`{"created":1710000000,"data":[{"b64_json":"Y29tYmluZWQtZWRpdA==","output_format":"png"}]}`)),
			Request:    req,
		}, nil
	}}
	account := newOpenAIResponsesNativeAndImagesAPIKeyAccount(accountID, groupID, []any{"chat_completions", "images_edits"})
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, upstream, nil)
	h.maxAccountSwitches = 2
	body := `{
		"model":"gpt-image-2",
		"tools":[{"type":"image_generation"}],
		"input":[{"role":"user","content":[
			{"type":"input_text","text":"edit after native failure"},
			{"type":"input_image","image_url":"data:image/png;base64,iVBORw0KGgo="}
		]}]
	}`
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", body)
	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, []int64{accountID, accountID}, upstream.accountIDs)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "/v1/responses", upstream.requests[0].URL.Path)
	require.Equal(t, "/v1/images/edits", upstream.requests[1].URL.Path)
	require.Contains(t, upstream.requests[1].Header.Get("Content-Type"), "multipart/form-data")
	require.NoError(t, upstream.requests[1].ParseMultipartForm(1<<20))
	require.Equal(t, "gpt-image-2-vip", upstream.requests[1].FormValue("model"))
	require.Contains(t, w.Body.String(), "Y29tYmluZWQtZWRpdA==")
}

func newOpenAIResponsesNativeAndImagesAPIKeyAccount(id int64, groupID int64, capabilities []any) service.Account {
	return service.Account{
		ID:          id,
		Name:        fmt.Sprintf("responses-and-images-%d", id),
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":             fmt.Sprintf("sk-responses-images-%d", id),
			"openai_capabilities": capabilities,
			"model_mapping": map[string]any{
				"gpt-image-2": "gpt-image-2-vip",
			},
		},
	}
}

func TestMaybeHandleResponsesImageRoute_FallbackAvailableByDefaultWithExplicitCapability(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9931)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"application/json"}},
		body:       `{"created":1710000000,"data":[{"b64_json":"ZGVmYXVsdC1mYWxsYmFjaw==","output_format":"png"}]}`,
	}
	accounts := []service.Account{{
		ID:          993101,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{
			"api_key":             "sk-images-explicit-default",
			"openai_capabilities": []any{"images_generations"},
		},
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, nil)
	body := []byte(`{"model":"gpt-image-2","input":"draw a default fallback cat","tools":[{"type":"image_generation"}]}`)
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", string(body))
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	require.True(t, ok)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	require.True(t, ok)

	handled := h.maybeHandleResponsesImageRoute(
		c, apiKey, subject, nil, body, "gpt-image-2",
		service.OpenAIEndpointCapabilityResponsesNative,
		service.ChannelMappingResult{MappedModel: "gpt-image-2"},
		time.Now(), nil, nil,
	)

	require.True(t, handled)
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, int64(993101), upstream.lastAccountID)
	require.Equal(t, "/v1/images/generations", upstream.lastReq.URL.Path)
	require.Contains(t, w.Body.String(), "ZGVmYXVsdC1mYWxsYmFjaw==")
}

func TestMaybeHandleResponsesImageRoute_ResponsesNativeUsesFireFlyTypedOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9917)
	upstream := newOpenAIHandlerFireFlyNativeSuccessUpstream("firefly-native-tool")
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(991701, groupID)}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, nil, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))
	body := []byte(`{"model":"gpt-image-2","input":"draw a native tool cat","tools":[{"type":"image_generation"}]}`)
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", string(body))
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	require.True(t, ok)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	require.True(t, ok)
	streamStarted := false

	handled := h.maybeHandleResponsesImageRoute(
		c,
		apiKey,
		subject,
		nil,
		body,
		"gpt-image-2",
		service.OpenAIEndpointCapabilityResponsesNative,
		service.ChannelMappingResult{MappedModel: "gpt-image-2"},
		time.Now(),
		&streamStarted,
		nil,
	)

	require.True(t, handled)
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	requireOpenAIHandlerFireFlyRequestPathSequence(t, upstream, []string{
		"adobeid-na1.services.adobe.com/ims/check/v6/token",
		"/v2/3p-images/generate-async",
		"https://poll.firefly.test/result/1",
		"https://cdn.firefly.test/generated.jpg",
	})
}

func TestMaybeHandleResponsesImageRoute_ChannelAliasToImageModelUsesFireFly(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9918)
	upstream := newOpenAIHandlerFireFlyNativeSuccessUpstream("firefly-mapped-alias")
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(991801, groupID)}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, nil, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))
	body := []byte(`{"model":"image-alias","input":"draw through an alias","tools":[{"type":"image_generation"}]}`)
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", string(body))
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	require.True(t, ok)
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	require.True(t, ok)
	streamStarted := false

	handled := h.maybeHandleResponsesImageRoute(
		c,
		apiKey,
		subject,
		nil,
		body,
		"image-alias",
		service.OpenAIEndpointCapabilityResponsesNative,
		service.ChannelMappingResult{Mapped: true, MappedModel: "gpt-image-2"},
		time.Now(),
		&streamStarted,
		nil,
	)

	require.True(t, handled)
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	submitBody := requireOpenAIHandlerFireFlyNativeSubmitBody(t, upstream)
	require.Equal(t, "draw through an alias", gjson.GetBytes(submitBody, "prompt").String())
}

func TestOpenAIResponses_NonImageNativeRequestDoesNotEnterFireFlyImageRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9919)
	upstream := newOpenAIHandlerFireFlyNativeSuccessUpstream("unexpected-firefly-text")
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(991901, groupID)}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, nil, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))
	body := `{"model":"gpt-5.4","input":"answer as text","store":true}`
	requiredCapability, _ := resolveOpenAIResponsesRequiredCapability(false, "gpt-5.4", []byte(body))
	require.Equal(t, service.OpenAIEndpointCapabilityResponsesNative, requiredCapability)
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", body)

	h.Responses(c)

	require.Equal(t, http.StatusNotFound, w.Code, "body=%s", w.Body.String())
	require.Contains(t, w.Body.String(), `Model \"gpt-5.4\" is not supported`)
	require.Empty(t, upstream.requests)
}

func TestOpenAIResponsesImage_FireFlyAccountRoutesGenerationThroughFireFlyAdapter(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9903)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := newOpenAIHandlerFireFlyNativeSuccessUpstream("firefly-resp")
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(990301, groupID)}
	cfg := &config.Config{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, upstream, usageRepo, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	body := `{"model":"gpt-image-2","input":"a firefly response cat","stream":false,"store":true,"tools":[{"type":"image_generation"}]}`
	requiredCapability, _ := resolveOpenAIResponsesRequiredCapability(false, "gpt-image-2", []byte(body))
	require.Equal(t, service.OpenAIEndpointCapabilityResponsesNative, requiredCapability)
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", body)
	configureOpenAIHandlerImageUsagePricing(t, c, 0.12, 0.34)
	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotContains(t, w.Body.String(), "No available OpenAI accounts support native /v1/responses semantics")
	requireOpenAIHandlerFireFlyRequestPathSequence(t, upstream, []string{
		"adobeid-na1.services.adobe.com/ims/check/v6/token",
		"/v2/3p-images/generate-async",
		"https://poll.firefly.test/result/1",
		"https://cdn.firefly.test/generated.jpg",
	})
	submitBody := requireOpenAIHandlerFireFlyNativeSubmitBody(t, upstream)
	require.Equal(t, "a firefly response cat", gjson.GetBytes(submitBody, "prompt").String())
	require.Equal(t, "response", gjson.Get(w.Body.String(), "object").String())
	require.Equal(t, "image_generation_call", gjson.Get(w.Body.String(), "output.0.type").String())
	require.Equal(t, "ZmlyZWZseS1yZXNw", gjson.Get(w.Body.String(), "output.0.result").String())
	usageLog := requireOpenAIHandlerFireFlyImageUsageLog(t, usageRepo, 1, 0, 0, service.ImageBillingSize2K, 0.34)
	require.NotNil(t, usageLog.InboundEndpoint)
	require.Equal(t, EndpointResponses, *usageLog.InboundEndpoint)
	require.NotNil(t, usageLog.UpstreamEndpoint)
	require.Equal(t, "/v2/3p-images/generate-async", *usageLog.UpstreamEndpoint)
}

func TestOpenAIResponsesImage_FireFlySubmit4xxIsTerminalSingleJSONBody(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9914)
	upstream := newOpenAIHandlerFireFlyInvalidSizeUpstream()
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(991401, groupID)}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, &openAIHandlerUsageLogRepoStub{}, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{"model":"gpt-image-2","input":"small firefly image","stream":false,"size":"512x512"}`)
	h.Responses(c)

	require.Equalf(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	require.Truef(t, json.Valid(w.Body.Bytes()), "body must be one valid JSON document, got %s", w.Body.String())
	require.Equal(t, 1, strings.Count(w.Body.String(), openAIHandlerFireFlyInvalidSizeMessage), "upstream error must not be duplicated")
	require.Equal(t, openAIHandlerFireFlyInvalidSizeMessage, gjson.Get(w.Body.String(), "error.message").String())
	require.Equal(t, "invalid_request_error", gjson.Get(w.Body.String(), "error.type").String())
	submitCalls := 0
	for _, req := range upstream.requests {
		if req != nil && req.URL != nil && strings.Contains(req.URL.Path, "/v2/3p-images/generate-async") {
			submitCalls++
		}
	}
	require.Equal(t, 1, submitCalls)
}

func TestOpenAIResponsesImage_FireFlySubmit503RetriesSameAccountThenSwitchesAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(99159)
	firstAccountID := int64(9915901)
	secondAccountID := int64(9915902)
	var submitAccountIDs []int64
	upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, accountID int64) (*http.Response, error) {
		status := http.StatusOK
		contentType := "application/json"
		body := `{"access_token":"ims-token","guestId":"guest","expires_in":3600}`
		if req != nil {
			switch {
			case strings.Contains(req.URL.Path, "/v2/3p-images/generate-async"):
				submitAccountIDs = append(submitAccountIDs, accountID)
				if accountID == firstAccountID {
					status = http.StatusServiceUnavailable
					body = `{"error":{"type":"server_error","code":"service_unavailable","message":"generation temporarily unavailable"}}`
				} else {
					status = http.StatusAccepted
					body = `{"links":{"result":{"href":"https://poll.firefly.test/result/responses-account-failover"}}}`
				}
			case strings.Contains(req.URL.Host, "poll.firefly.test"):
				body = `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.firefly.test/responses-account-failover.jpg"}]}`
			case strings.Contains(req.URL.Host, "cdn.firefly.test"):
				contentType = "image/jpeg"
				body = "firefly-responses-account-failover"
			}
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	}}
	firstAccount := newOpenAIHandlerFireFlyAccount(firstAccountID, groupID)
	firstAccount.Priority = 0
	secondAccount := newOpenAIHandlerFireFlyAccount(secondAccountID, groupID)
	secondAccount.Priority = 10
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(
		t,
		[]service.Account{firstAccount, secondAccount},
		&config.Config{},
		upstream,
		&openAIHandlerUsageLogRepoStub{},
		newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"),
	)
	h.maxAccountSwitches = 2
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{"model":"gpt-image-2","input":"draw after account failover","stream":false}`)

	h.Responses(c)

	require.Equal(t, []int64{firstAccountID, firstAccountID, secondAccountID}, submitAccountIDs)
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "ZmlyZWZseS1yZXNwb25zZXMtYWNjb3VudC1mYWlsb3Zlcg==", gjson.Get(w.Body.String(), "output.0.result").String())
}

func TestOpenAIResponsesImage_FireFlyHTTPFlatErrorCode(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, tc := range []struct {
			name, body, wantCode string
		}{
			{"flat", `{"code":"provider_input_rejected","message":"Invalid input dimensions."}`, "provider_input_rejected"},
			{"numeric", `{"code":400,"message":"Invalid input dimensions."}`, "400"},
			{"nested wins", `{"error":{"code":"nested_input_rejected","message":"Invalid input dimensions."},"code":"provider_input_rejected"}`, "nested_input_rejected"},
			{"object omitted", `{"code":{"private":"diagnostic"},"message":"Invalid input dimensions."}`, ""},
		} {
			t.Run(fmt.Sprintf("stream=%v/%s", stream, tc.name), func(t *testing.T) {
				const groupID int64 = 99160
				upstream := newOpenAIHandlerFireFlyNativeResponderUpstream("unused")
				submitCalls := 0
				upstream.responder = func(req *http.Request, _ int64) (*http.Response, error) {
					status, body := http.StatusOK, `{"access_token":"ims-token","guestId":"guest","expires_in":3600}`
					header := http.Header{"Content-Type": {"application/json"}}
					if req != nil && strings.Contains(req.URL.Path, "/v2/3p-images/generate-async") {
						submitCalls++
						status, body = http.StatusBadRequest, tc.body
						header.Set("X-Request-Id", "req_flat_firefly_error")
					}
					return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
				}
				accounts := []service.Account{newOpenAIHandlerFireFlyAccount(991600, groupID)}
				h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, &openAIHandlerUsageLogRepoStub{}, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))
				body := fmt.Sprintf(`{"model":"gpt-image-2","input":"terminal metadata","stream":%v}`, stream)
				recorder, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", body)
				h.Responses(c)
				require.Equal(t, 1, submitCalls, "client display codes must not add retries or account switches")
				if stream {
					require.Equal(t, http.StatusOK, recorder.Code)
					output := recorder.Body.String()
					require.Equal(t, 1, strings.Count(output, "event: response.failed\n"))
					failedAt := strings.Index(output, "event: response.failed\n")
					require.GreaterOrEqual(t, failedAt, 0)
					_, errorObj := parseResponsesFailedSSE(t, output[failedAt:])
					require.Equal(t, "Invalid input dimensions.", errorObj["message"])
					wantCode := tc.wantCode
					if wantCode == "" {
						wantCode = "invalid_request"
					}
					require.Equal(t, wantCode, errorObj["code"])
				} else {
					require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
					require.Equal(t, "req_flat_firefly_error", recorder.Header().Get("X-Request-Id"))
					require.Equal(t, tc.wantCode, gjson.Get(recorder.Body.String(), "error.code").String())
					require.Equal(t, "Invalid input dimensions.", gjson.Get(recorder.Body.String(), "error.message").String())
				}
				require.NotContains(t, recorder.Body.String(), "private")
			})
		}
	}
}

func TestOpenAIResponsesImage_FireFlySubmitTerminalPreservesHTTPMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name        string
		status      int
		body        string
		message     string
		errorType   string
		submitCalls int
	}{
		{
			name:        "401",
			status:      http.StatusUnauthorized,
			body:        `{"error":{"type":"authentication_error","code":"invalid_token","message":"Oauth token is not valid"}}`,
			message:     "Oauth token is not valid",
			errorType:   "upstream_error",
			submitCalls: 1,
		},
		{
			name:        "429",
			status:      http.StatusTooManyRequests,
			body:        `{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"rate limited on submit"}}`,
			message:     "rate limited on submit",
			errorType:   "rate_limit_error",
			submitCalls: 1,
		},
		{
			name:        "503",
			status:      http.StatusServiceUnavailable,
			body:        `{"error":{"type":"server_error","code":"service_unavailable","message":"generation temporarily unavailable"}}`,
			message:     "HTTP 503: generation temporarily unavailable",
			errorType:   "upstream_error",
			submitCalls: 2,
		},
	}

	for index, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			groupID := int64(99160 + index)
			upstream := newOpenAIHandlerFireFlyNativeResponderUpstream("unused")
			submitCalls := 0
			upstream.responder = func(req *http.Request, accountID int64) (*http.Response, error) {
				status := http.StatusOK
				body := `{"access_token":"ims-token","guestId":"guest","expires_in":3600}`
				header := http.Header{"Content-Type": []string{"application/json"}}
				if req != nil && strings.Contains(req.URL.Path, "/v2/3p-images/generate-async") {
					submitCalls++
					status = tc.status
					body = tc.body
					header.Set("Retry-After", "17")
					header.Set("X-Request-Id", "req-firefly-submit-"+tc.name)
					header.Set("Set-Cookie", "secret=must-not-pass")
					header.Set("Authorization", "Bearer must-not-pass")
				}
				return &http.Response{
					StatusCode: status,
					Header:     header,
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    req,
				}, nil
			}
			accounts := []service.Account{newOpenAIHandlerFireFlyAccount(int64(991600+index), groupID)}
			h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, &openAIHandlerUsageLogRepoStub{}, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))
			w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{"model":"gpt-image-2","input":"terminal metadata","stream":false}`)

			h.Responses(c)

			response := w.Result()
			require.Equal(t, tc.status, response.StatusCode, w.Body.String())
			require.True(t, json.Valid(w.Body.Bytes()), w.Body.String())
			require.Equal(t, tc.message, gjson.Get(w.Body.String(), "error.message").String())
			require.Equal(t, tc.errorType, gjson.Get(w.Body.String(), "error.type").String())
			if tc.status == http.StatusTooManyRequests {
				require.Equal(t, []string{"17"}, response.Header.Values("Retry-After"))
			} else {
				require.NotContains(t, response.Header, "Retry-After")
			}
			require.Equal(t, "req-firefly-submit-"+tc.name, response.Header.Get("X-Request-Id"))
			require.Empty(t, response.Header.Get("Set-Cookie"))
			require.Empty(t, response.Header.Get("Authorization"))
			require.Equal(t, tc.submitCalls, submitCalls)
		})
	}
}

func TestOpenAIResponsesImage_FireFlyTerminalTransportErrorIsSanitized(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			groupID := int64(9915)
			upstream := newOpenAIHandlerFireFlyNativeResponderUpstream("unused")
			submitCalls := 0
			upstream.responder = func(req *http.Request, accountID int64) (*http.Response, error) {
				if req != nil && strings.Contains(req.URL.Path, "/v2/3p-images/generate-async") {
					submitCalls++
					return nil, &url.Error{
						Op:  "Post",
						URL: "https://user:secret@firefly.hidden.test/private/generate?token=secret",
						Err: fmt.Errorf("TLS handshake failed: %w", &net.OpError{
							Op:     "read",
							Net:    "tcp",
							Source: &net.TCPAddr{IP: net.ParseIP("10.0.0.8"), Port: 53002},
							Addr:   &net.TCPAddr{IP: net.ParseIP("203.0.113.10"), Port: 443},
							Err:    syscall.ECONNRESET,
						}),
					}
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"ims-token","guestId":"guest","expires_in":3600}`)),
					Request:    req,
				}, nil
			}
			accounts := []service.Account{newOpenAIHandlerFireFlyAccount(991501, groupID)}
			h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, &openAIHandlerUsageLogRepoStub{}, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))
			body := fmt.Sprintf(`{"model":"gpt-image-2","input":"transport failure","stream":%t}`, stream)
			w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", body)

			h.Responses(c)

			require.Equal(t, 2, submitCalls)
			responseBody := w.Body.String()
			const safeMessage = "upstream request failed: Post: TLS handshake failed: read: connection reset by peer"
			if stream {
				require.Equal(t, http.StatusOK, w.Code)
				require.Equal(t, 1, strings.Count(responseBody, "event: response.failed\n"), responseBody)
				failedIndex := strings.Index(responseBody, "event: response.failed\n")
				require.GreaterOrEqual(t, failedIndex, 0)
				_, errObj := parseResponsesFailedSSE(t, responseBody[failedIndex:])
				require.Equal(t, safeMessage, errObj["message"])
			} else {
				require.Equal(t, http.StatusBadGateway, w.Code, responseBody)
				require.True(t, json.Valid(w.Body.Bytes()))
				require.Equal(t, safeMessage, gjson.Get(responseBody, "error.message").String())
			}
			for _, secret := range []string{"user", "secret", "firefly.hidden.test", "/private/generate", "10.0.0.8", "203.0.113.10", "53002", ":443"} {
				require.NotContains(t, responseBody, secret)
			}
		})
	}
}

func TestOpenAIResponsesImage_UnknownFallbackDoesNotExposeRawError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(9916)
	upstream := &openAIHandlerHTTPUpstreamStub{err: errors.New("internal transport leaked https://user:secret@hidden.example/private?token=secret")}
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(991601, groupID)}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, &openAIHandlerUsageLogRepoStub{}, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{"model":"gpt-image-2","input":"unknown failure","stream":false}`)

	h.Responses(c)

	require.Equal(t, http.StatusBadGateway, w.Code, w.Body.String())
	require.Equal(t, "Upstream service temporarily unavailable", gjson.Get(w.Body.String(), "error.message").String())
	require.NotContains(t, w.Body.String(), "hidden.example")
	require.NotContains(t, w.Body.String(), "secret")
}

func TestOpenAIResponsesImage_FireFlyStreamingSafetyErrorReturnsCleanMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const upstreamMessage = "The generated images appear to be unsafe. Try modifying the prompts or the seeds."
	groupID := int64(9910)
	upstream := newOpenAIHandlerFireFlyNativeResponderUpstream("unused")
	upstream.responder = func(req *http.Request, accountID int64) (*http.Response, error) {
		status := http.StatusOK
		body := `{"access_token":"ims-token","expires_in":3600}`
		if req != nil {
			switch {
			case strings.Contains(req.URL.Path, "/v2/3p-images/generate-async"):
				status = http.StatusAccepted
				body = `{"links":{"result":{"href":"https://poll.firefly.test/result/unsafe"}}}`
			case strings.Contains(req.URL.Host, "poll.firefly.test"):
				body = `{"status":"failed","error_code":"upstream_error","message":"` + upstreamMessage + `"}`
			}
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(991001, groupID)}
	cfg := &config.Config{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, upstream, &openAIHandlerUsageLogRepoStub{}, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{"model":"gpt-image-2","input":"unsafe firefly image","stream":true}`)
	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	body := w.Body.String()
	createdIdx := strings.Index(body, "event: response.created\n")
	failedIdx := strings.Index(body, "event: response.failed\n")
	require.GreaterOrEqual(t, createdIdx, 0, "body=%s", body)
	require.GreaterOrEqual(t, failedIdx, 0, "body=%s", body)
	require.Less(t, createdIdx, failedIdx, "response.created must be sent before response.failed: %s", body)
	_, errObj := parseResponsesFailedSSE(t, body[failedIdx:])
	require.Equal(t, "content_policy_violation", errObj["code"])
	require.Equal(t, upstreamMessage, errObj["message"])
	streamErr, ok := service.GetOpsStreamError(c)
	require.True(t, ok)
	require.Equal(t, "invalid_request_error", streamErr.ErrType)
	require.NotContains(t, w.Body.String(), "openai images upstream error")
	require.NotContains(t, w.Body.String(), "upstream_error: The generated")
}

func TestOpenAIResponsesImage_FireFlyStreamingIMSMissingAccessTokenReturnsSafeSpecificFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		formalIMSURL      = "https://adobeid-na1.services.adobe.com/ims/check/v6/token?jslVersion=v2-handler-regression&full_url_secret=ims-url-secret"
		fingerprintSecret = "fp-handler-ims-secret"
		cookieSecret      = "relay-handler-preflight-secret"
		guestIDSecret     = "guest-handler-ims-secret"
		proxyCredSecret   = "proxy-user:proxy-pass"
		formalBodySecret  = "formal-ims-body-secret"
		preflightSecret   = "preflight-ims-body-secret"
		wantMessage       = "IMS Token 响应缺少 access_token"
	)

	groupID := int64(9921)
	account := newOpenAIHandlerFireFlyAccount(992101, groupID)
	account.Credentials = map[string]any{"anonymous_credential_count": 1}
	upstream := newOpenAIHandlerFireFlyNativeResponderUpstream("unused")
	preflightCalls := 0
	formalMintCalls := 0
	upstream.responder = func(req *http.Request, accountID int64) (*http.Response, error) {
		status := http.StatusOK
		header := http.Header{"Content-Type": []string{"application/json"}}
		body := ""
		if req != nil && req.URL != nil {
			switch req.URL.Hostname() {
			case "idg.adobe.com":
				body = `{"reason_code":0,"request_id":"` + fingerprintSecret + `"}`
			case "cdn123.forter.com":
				body = `{"c":"handler-regression","d":0}`
			case "adobeid-na1.services.adobe.com":
				formBody, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				req.Body = io.NopCloser(strings.NewReader(string(formBody)))
				form, err := url.ParseQuery(string(formBody))
				require.NoError(t, err)
				if req.URL.Query().Get("jslVersion") == "" {
					preflightCalls++
					require.Empty(t, form.Get("fingerprint_request_id"))
					status = http.StatusForbidden
					header.Add("Set-Cookie", "relay="+cookieSecret+"; Domain=.services.adobe.com; Path=/; Secure; HttpOnly")
					body = `{"error":"ignored_preflight_failure","debug":"` + preflightSecret + ` Authorization Cookie https://preflight.example.test/secret"}`
				} else {
					formalMintCalls++
					require.Equal(t, "v2-handler-regression", req.URL.Query().Get("jslVersion"))
					require.Equal(t, fingerprintSecret, form.Get("fingerprint_request_id"))
					require.Contains(t, req.Header.Get("Cookie"), "relay="+cookieSecret)
					body = `{"guestId":"` + guestIDSecret + `","expires_in":3600,"debug":"` + formalBodySecret + ` Authorization Bearer token-secret Cookie relay=` + cookieSecret + ` fingerprint ` + fingerprintSecret + ` proxy http://` + proxyCredSecret + `@proxy.example.test:8080 full ` + formalIMSURL + `"}`
				}
			default:
				t.Fatalf("unexpected FireFly request: %s", req.URL.String())
			}
		}
		return &http.Response{
			StatusCode: status,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}
	withTestFireFlyBrowserHTTPClient(t, upstream)
	settings := newOpenAIHandlerFireFlySettingService("https://firefly.test/v1", map[string]string{
		service.SettingKeyFireFlyIMSTokenURL: formalIMSURL,
	})
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepoAndSettingService(
		t,
		[]service.Account{account},
		&config.Config{},
		upstream,
		&openAIHandlerUsageLogRepoStub{},
		settings,
		service.NewFireFlyAnonymousPool(),
	)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{"model":"gpt-image-2","input":"draw an IMS failure cat","stream":true}`)
	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, 1, preflightCalls)
	require.Equal(t, 1, formalMintCalls)
	requireOpenAIHandlerFireFlyRequestPathSequence(t, upstream, []string{
		"idg.adobe.com/v1/api/bfp_capture",
		"cdn123.forter.com",
		"adobeid-na1.services.adobe.com/ims/check/v6/token?full_url_secret=ims-url-secret",
		"adobeid-na1.services.adobe.com/ims/check/v6/token?jslVersion=v2-handler-regression&full_url_secret=ims-url-secret",
	})

	body := w.Body.String()
	stageMessage := ""
	for _, event := range strings.Split(body, "\n\n") {
		const prefix = "event: response.reasoning_summary_text.delta\ndata: "
		if !strings.HasPrefix(event, prefix) {
			continue
		}
		payload := strings.TrimPrefix(event, prefix)
		delta := gjson.Get(payload, "delta").String()
		if !strings.Contains(delta, wantMessage) {
			continue
		}
		var fields map[string]any
		require.NoError(t, json.Unmarshal([]byte(payload), &fields))
		require.Len(t, fields, 5)
		for _, field := range []string{"type", "item_id", "output_index", "summary_index", "delta"} {
			require.Contains(t, fields, field)
		}
		stageMessage = delta
		break
	}
	require.Contains(t, stageMessage, wantMessage, "reasoning failure delta must carry the safe IMS diagnostic: %s", body)

	failedIdx := strings.Index(body, "event: response.failed\n")
	require.GreaterOrEqual(t, failedIdx, 0, "body=%s", body)
	_, errObj := parseResponsesFailedSSE(t, body[failedIdx:])
	require.Equal(t, wantMessage, errObj["message"])

	for _, secret := range []string{
		formalBodySecret,
		preflightSecret,
		guestIDSecret,
		cookieSecret,
		formalIMSURL,
		fingerprintSecret,
		proxyCredSecret,
	} {
		require.NotContains(t, body, secret)
	}
	lowerBody := strings.ToLower(body)
	for _, sensitiveMarker := range []string{
		"guestid",
		"cookie",
		"authorization",
		"http://",
		"https://",
		"fingerprint",
		"proxy",
	} {
		require.NotContains(t, lowerBody, sensitiveMarker)
	}
}

func TestOpenAIResponsesImage_FireFlyHigherPriorityForCompatibleRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9908)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := newOpenAIHandlerFireFlyNativeSuccessUpstream("firefly-responses-preferred")
	fireFly := newOpenAIHandlerFireFlyAccount(990802, groupID)
	fireFly.Priority = -1
	endpoint := service.Account{
		ID:          990801,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Priority:    0,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"access_token": "paid-token", "refresh_token": "paid-refresh-token", "plan_type": "plus", "chatgpt_account_id": "acct-paid"},
	}
	accounts := []service.Account{fireFly, endpoint}
	cfg := &config.Config{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, upstream, usageRepo, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{"model":"gpt-image-2","input":"a compatible firefly preferred response cat","stream":false,"n":2}`)
	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	submitBody := requireOpenAIHandlerFireFlyNativeSubmitBody(t, upstream)
	require.Equal(t, "a compatible firefly preferred response cat", gjson.GetBytes(submitBody, "prompt").String())
	require.Equal(t, "image_generation_call", gjson.Get(w.Body.String(), "output.0.type").String())
	require.Equal(t, "ZmlyZWZseS1yZXNwb25zZXMtcHJlZmVycmVk", gjson.Get(w.Body.String(), "output.0.result").String())
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.NotNil(t, usageRepo.snapshot().lastLog.UpstreamEndpoint)
	require.Equal(t, "/v2/3p-images/generate-async", *usageRepo.snapshot().lastLog.UpstreamEndpoint)
}

func TestOpenAIResponsesImage_FireFlyAccountRoutesImageReferencesToEdits(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9904)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := newOpenAIHandlerFireFlyNativeEditSuccessUpstream("firefly-resp-edit")
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(990401, groupID)}
	cfg := &config.Config{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, upstream, usageRepo, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{
		"model":"gpt-image-2",
		"input":[{"role":"user","content":[
			{"type":"input_text","text":"edit a firefly response cat"},
			{"type":"input_image","image_url":"https://example.com/ref.png"}
		]}],
		"stream":false
	}`)
	configureOpenAIHandlerImageUsagePricing(t, c, 0.12, 0.34)
	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	requireOpenAIHandlerFireFlyRequestPathSequence(t, upstream, []string{
		"adobeid-na1.services.adobe.com/ims/check/v6/token",
		"https://example.com/ref.png",
		"/v2/storage/image",
		"/v2/3p-images/generate-async",
		"https://poll.firefly.test/result/1",
		"https://cdn.firefly.test/generated.jpg",
	})
	requireOpenAIHandlerFireFlyRemoteReferenceRequest(t, upstream, "https://example.com/ref.png")
	requireOpenAIHandlerFireFlyUploadRequest(t, upstream)
	submitBody := requireOpenAIHandlerFireFlyNativeSubmitBody(t, upstream)
	require.Equal(t, "edit a firefly response cat", gjson.GetBytes(submitBody, "prompt").String())
	require.Equal(t, "blob-ref", gjson.GetBytes(submitBody, "referenceBlobs.0.id").String())
	require.Equal(t, "image_generation_call", gjson.Get(w.Body.String(), "output.0.type").String())
	require.Equal(t, "ZmlyZWZseS1yZXNwLWVkaXQ=", gjson.Get(w.Body.String(), "output.0.result").String())
	usageLog := requireOpenAIHandlerFireFlyImageUsageLog(t, usageRepo, 1, 1, 0, service.ImageBillingSize2K, 0.34)
	require.NotNil(t, usageLog.InboundEndpoint)
	require.Equal(t, EndpointResponses, *usageLog.InboundEndpoint)
	require.NotNil(t, usageLog.UpstreamEndpoint)
	require.Equal(t, "/v2/3p-images/generate-async", *usageLog.UpstreamEndpoint)
}

func TestOpenAIResponsesImage_FireFlyUploadTimeoutFailoverStreamsCompletionOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const groupID, firstAccountID, secondAccountID = int64(9922), int64(992201), int64(992202)
	upstream := newOpenAIHandlerFireFlyNativeResponderUpstream("unused")
	upstream.responder = func(req *http.Request, accountID int64) (*http.Response, error) {
		status, contentType, body := http.StatusOK, "application/json", `{"access_token":"ims-token","expires_in":3600}`
		switch {
		case req == nil:
		case strings.Contains(req.URL.Host, "example.com"):
			contentType, body = "image/jpeg", newOpenAIHandlerFireFlyReferenceJPEG()
		case strings.Contains(req.URL.Path, "/v2/storage/image"):
			if accountID == firstAccountID {
				return nil, context.DeadlineExceeded
			}
			body = `{"id":"blob-failover","mediaType":"image/jpeg"}`
		case strings.Contains(req.URL.Path, "/v2/3p-images/generate-async"):
			status, body = http.StatusAccepted, `{"links":{"result":{"href":"https://poll.firefly.test/result/upload-timeout-failover"}}}`
		case strings.Contains(req.URL.Host, "poll.firefly.test"):
			body = `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.firefly.test/upload-timeout-failover.jpg"}]}`
		case strings.Contains(req.URL.Host, "cdn.firefly.test"):
			contentType, body = "image/jpeg", "firefly-upload-timeout-failover"
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	}
	firstAccount, secondAccount := newOpenAIHandlerFireFlyAccount(firstAccountID, groupID), newOpenAIHandlerFireFlyAccount(secondAccountID, groupID)
	firstAccount.Priority, secondAccount.Priority = 0, 10
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, []service.Account{firstAccount, secondAccount}, &config.Config{}, upstream, usageRepo, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))
	h.maxAccountSwitches = 2
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", `{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_text","text":"edit after reference upload timeouts"},{"type":"input_image","image_url":"https://example.com/ref.png"}]}],"stream":true}`)
	configureOpenAIHandlerImageUsagePricing(t, c, 0.12, 0.34)

	h.Responses(c)

	body := w.Body.String()
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", body)
	switchingDeltas := 0
	for _, event := range strings.Split(body, "\n\n") {
		const prefix = "event: response.reasoning_summary_text.delta\ndata: "
		if !strings.HasPrefix(event, prefix) {
			continue
		}
		payload := strings.TrimPrefix(event, prefix)
		if strings.Contains(gjson.Get(payload, "delta").String(), "正在切换") {
			switchingDeltas++
		}
	}
	require.Equal(t, 1, switchingDeltas)
	require.Equal(t, 1, strings.Count(body, "event: response.completed"))
	require.NotContains(t, body, "event: response.failed")
	uploadAccountIDs := upstream.requestsAccountIDsByPath("/v2/storage/image")
	require.NotEmpty(t, uploadAccountIDs)
	require.Equal(t, firstAccountID, uploadAccountIDs[0])
	require.Equal(t, secondAccountID, uploadAccountIDs[len(uploadAccountIDs)-1])
	require.Equal(t, []int64{secondAccountID}, upstream.requestsAccountIDsByPath("/v2/3p-images/generate-async"))
	require.Equal(t, 1, usageRepo.snapshot().calls)
}

func TestOpenAIResponsesImage_FireFlyAccountRoutesJSONFileAndMultipleImagesThroughFireFly(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9911)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := newOpenAIHandlerFireFlyNativeEditSuccessUpstream("firefly-resp-json-file")
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(991101, groupID)}
	cfg := &config.Config{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, upstream, usageRepo, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	productJSON := `{"商品":"测试夹克","卖点":"` + strings.Repeat("轻薄保暖，适合1688电商平台展示。", 300) + `"}`
	require.Less(t, len([]byte(productJSON)), 30*1024)
	fileData := base64.StdEncoding.EncodeToString([]byte(productJSON))
	body := `{
		"model":"gpt-image-2",
		"stream":true,
		"tool_choice":{"type":"image_generation"},
		"quality":"high",
		"size":"1152x2048",
		"tools":[{"type":"image_generation"}],
		"input":[{"role":"user","content":[
			{"type":"input_file","file_data":"data:application/json;base64,` + fileData + `","filename":"商品信息.json"},
			{"type":"input_image","image_url":"https://example.com/source-1.jpg","detail":"auto"},
			{"type":"input_image","image_url":{"url":"https://example.com/source-2.jpg"},"detail":"auto"},
			{"type":"input_text","text":"生成一张中英文产品介绍图，9:16，适合1688电商平台风格展示，符合电商法，版式分散、信息清晰、文字精简"}
		]}]
	}`
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", body)
	configureOpenAIHandlerImageUsagePricing(t, c, 0.12, 0.34)

	h.Responses(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	requireOpenAIHandlerFireFlyRemoteReferenceRequest(t, upstream, "https://example.com/source-1.jpg")
	requireOpenAIHandlerFireFlyRemoteReferenceRequest(t, upstream, "https://example.com/source-2.jpg")
	submitBody := requireOpenAIHandlerFireFlyNativeSubmitBody(t, upstream)
	require.Equal(t, int64(2), gjson.GetBytes(submitBody, "referenceBlobs.#").Int())
	prompt := gjson.GetBytes(submitBody, "prompt").String()
	require.Contains(t, prompt, "生成一张中英文产品介绍图")
	require.Contains(t, prompt, "附加文件 商品信息.json")
	require.Contains(t, prompt, "测试夹克")
	require.Contains(t, prompt, "1688电商平台")
}

func TestOpenAIResponsesImage_FireFlyRemoteImageHeaderTimeoutReturns502WithoutFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9923)
	firstAccount := newOpenAIHandlerFireFlyAccount(992301, groupID)
	firstAccount.Priority = 0
	secondAccount := newOpenAIHandlerFireFlyAccount(992302, groupID)
	secondAccount.Priority = 10
	accounts := []service.Account{firstAccount, secondAccount}
	timeoutErr := &service.UpstreamResponseHeaderTimeoutError{Timeout: 30 * time.Second, Err: context.DeadlineExceeded}
	imageDownloads := 0
	upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, _ int64) (*http.Response, error) {
		if req != nil && req.URL.String() == "https://example.com/reference.png" {
			imageDownloads++
			return nil, timeoutErr
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"access_token":"ims-token","expires_in":3600}`)),
			Request:    req,
		}, nil
	}}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, nil, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))
	h.maxAccountSwitches = 2
	body := `{
		"model":"gpt-image-2",
		"stream":false,
		"tool_choice":{"type":"image_generation"},
		"tools":[{"type":"image_generation"}],
		"input":[{"role":"user","content":[
			{"type":"input_text","text":"draw from the reference"},
			{"type":"input_image","image_url":"https://example.com/reference.png"}
		]}]
	}`
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/responses", body)

	h.Responses(c)

	require.Equalf(t, http.StatusBadGateway, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "upstream_error", gjson.Get(w.Body.String(), "error.type").String())
	require.Equal(t, "upstream_timeout", gjson.Get(w.Body.String(), "error.code").String())
	require.Equal(t, 1, imageDownloads, "typed timeout must not retry or switch accounts")
	tokenAccountIDs := upstream.requestsAccountIDsByPath("/ims/check/v6/token")
	require.Len(t, tokenAccountIDs, 1, "typed timeout must remain terminal in the Responses handler")
}

func TestResolveResponsesImageRouteNoAvailableAccountMessage_4KNativeImageAccount(t *testing.T) {
	plan := service.OpenAIImageRoutePlan{
		SelectorKind:       service.OpenAIImageAccountSelectorEndpoint,
		ImagesCapability:   service.OpenAIImagesCapabilityNative,
		EndpointCapability: service.OpenAIEndpointCapabilityResponsesNative,
	}
	task := &service.OpenAIImageTask{SizeTier: "4K"}

	got := resolveResponsesImageRouteNoAvailableAccountMessage(plan, task, service.OpenAIAccountScheduleDecision{FailureReason: "all_candidates_filtered"}, service.ErrNoAvailableAccounts)

	require.Contains(t, got, "4K image generation")
	require.Contains(t, got, "paid OpenAI OAuth account")
}

func TestResolveResponsesImageRouteNoAvailableAccountMessage_NativeNon4KDoesNotMention4K(t *testing.T) {
	plan := service.OpenAIImageRoutePlan{
		SelectorKind:       service.OpenAIImageAccountSelectorEndpoint,
		ImagesCapability:   service.OpenAIImagesCapabilityNative,
		EndpointCapability: service.OpenAIEndpointCapabilityResponsesNative,
	}
	task := &service.OpenAIImageTask{Size: "1024x1024"}

	got := resolveResponsesImageRouteNoAvailableAccountMessage(plan, task, service.OpenAIAccountScheduleDecision{FailureReason: service.OpenAISelectionFailureReasonEndpointIncompatible}, service.ErrNoAvailableAccounts)

	require.NotContains(t, got, "4K image generation")
	require.NotContains(t, got, "paid OpenAI OAuth account")
	require.NotContains(t, got, "native /v1/responses semantics")
	require.Equal(t, "No available compatible accounts", got)
}

func TestResolveResponsesImageRouteNoAvailableAccountMessage_AllCandidatesBusy(t *testing.T) {
	plan := service.OpenAIImageRoutePlan{SelectorKind: service.OpenAIImageAccountSelectorImages}
	decision := service.OpenAIAccountScheduleDecision{FailureReason: "all_candidates_busy"}
	err := &service.OpenAIAccountSelectionError{Reason: "all_candidates_busy", Cause: service.ErrNoAvailableAccounts}

	got := resolveResponsesImageRouteNoAvailableAccountMessage(plan, nil, decision, err)

	require.Equal(t, "All compatible image accounts are busy; retry shortly or increase account concurrency.", got)
}

func TestResolveResponsesImageRouteNoAvailableAccountMessage_EndpointCapabilityFallback(t *testing.T) {
	plan := service.OpenAIImageRoutePlan{
		SelectorKind:       service.OpenAIImageAccountSelectorEndpoint,
		EndpointCapability: service.OpenAIEndpointCapabilityResponsesNative,
	}
	decision := service.OpenAIAccountScheduleDecision{FailureReason: service.OpenAISelectionFailureReasonEndpointIncompatible}
	err := &service.OpenAIAccountSelectionError{Reason: service.OpenAISelectionFailureReasonEndpointIncompatible, Cause: service.ErrNoAvailableAccounts}

	got := resolveResponsesImageRouteNoAvailableAccountMessage(plan, nil, decision, err)

	require.Contains(t, got, "native /v1/responses semantics")
}

func TestResolveResponsesImageRouteNoAvailableAccountMessage_ChannelModelRestriction(t *testing.T) {
	plan := service.OpenAIImageRoutePlan{SelectorKind: service.OpenAIImageAccountSelectorImages}
	detail := "当前分组 订阅分组测试(5) 不支持 gpt-image-2 模型"
	decision := service.OpenAIAccountScheduleDecision{
		FailureReason: service.OpenAISelectionFailureReasonChannelModelRestricted,
		FailureDetail: detail,
	}
	err := &service.OpenAIAccountSelectionError{
		Reason: service.OpenAISelectionFailureReasonChannelModelRestricted,
		Detail: detail,
		Cause:  service.NewChannelModelRestrictionError(5, "订阅分组测试", "gpt-image-2", "gpt-image-2"),
	}

	got := resolveResponsesImageRouteNoAvailableAccountMessage(plan, nil, decision, err)

	require.Equal(t, detail, got)
}

func TestResolveResponsesImageRouteNoAvailableAccountMessage_OrdinaryFailureDoesNotTrustEndpointDecision(t *testing.T) {
	plan := service.OpenAIImageRoutePlan{
		SelectorKind:       service.OpenAIImageAccountSelectorEndpoint,
		EndpointCapability: service.OpenAIEndpointCapabilityResponsesNative,
	}
	decision := service.OpenAIAccountScheduleDecision{
		FailureReason: service.OpenAISelectionFailureReasonEndpointIncompatible,
		FailureDetail: "stale snapshot endpoint detail",
	}
	err := &service.OpenAIAccountSelectionError{Reason: "concurrency_backend_error", Cause: errors.New("database unavailable")}

	got := resolveResponsesImageRouteNoAvailableAccountMessage(plan, nil, decision, err)

	require.Equal(t, "No available compatible accounts", got)
	require.NotContains(t, got, "native /v1/responses semantics")
}
