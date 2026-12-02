package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
