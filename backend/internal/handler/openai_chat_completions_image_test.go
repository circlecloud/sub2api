package handler

import (
	"context"
	"encoding/json"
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

type canceledChatImageResponseWriter struct {
	*httptest.ResponseRecorder
	writeCalls int
}

func (w *canceledChatImageResponseWriter) Write(_ []byte) (int, error) {
	w.writeCalls++
	return 0, context.Canceled
}

func TestOpenAIChatCompletionsImage_ModelRouterBlockLogsAfterClientCancellation(t *testing.T) {
	for _, chatOnly := range []bool{false, true} {
		name := "responses"
		if chatOnly {
			name = "chat_completions"
		}
		t.Run(name, func(t *testing.T) {
			setupOpsErrorLogTestQueue(t, 4)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			blocked := &service.ModelRouterBlockedError{
				RequestModel: "gpt-image-2", ResponseModel: "blocked-model", RequestID: "blocked-request",
			}
			calls := 0
			upstream := &openAIHandlerHTTPUpstreamStub{responder: func(_ *http.Request, _ int64) (*http.Response, error) {
				calls++
				cancel()
				return nil, blocked
			}}
			groupID := int64(2)
			account := service.Account{
				ID: 901, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
				Status: service.StatusActive, Schedulable: true, Concurrency: 1,
				GroupIDs: []int64{groupID}, Credentials: map[string]any{"api_key": "sk-test"},
			}
			if chatOnly {
				account.Extra = map[string]any{
					openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
				}
			}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, upstream, nil)
			pool := newUsageRecordTestPool(t)
			h.usageRecordWorkerPool = pool
			_, auth := newOpenAIImagesHandlerTestContext(groupID, "/v1/chat/completions", "")
			repo := &ingressRejectOpsRepo{}
			router := gin.New()
			router.Use(OpsErrorLoggerMiddleware(service.NewOpsService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)))
			router.POST("/v1/chat/completions", func(c *gin.Context) {
				c.Set(string(middleware2.ContextKeyAPIKey), auth.MustGet(string(middleware2.ContextKeyAPIKey)))
				c.Set(string(middleware2.ContextKeyUser), auth.MustGet(string(middleware2.ContextKeyUser)))
				h.ChatCompletions(c)
				require.ErrorIs(t, c.Request.Context().Err(), context.Canceled)
				require.NotNil(t, service.GetOpenAIModelRouterBlocked(c))
			})
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-image-2","messages":[{"role":"user","content":"draw a cat"}],"stream":false}`)).WithContext(ctx)
			request.Header.Set("Content-Type", "application/json")
			writer := &canceledChatImageResponseWriter{ResponseRecorder: httptest.NewRecorder()}
			router.ServeHTTP(writer, request)

			require.Positive(t, writer.writeCalls, "downstream writes fail after cancellation")
			require.Empty(t, writer.Body.String())
			require.Equal(t, 1, calls)
			require.Zero(t, pool.Stats().SubmittedTasks, "blocked requests must never submit billing")
			require.Equal(t, int64(1), OpsErrorLogQueueLength())
			flushOpsErrorLogBatch([]opsErrorLogJob{<-opsErrorLogQueue})
			require.Equal(t, 1, repo.insertCalls)
			require.Len(t, repo.entries, 1)
			entry := repo.entries[0]
			require.Equal(t, "invalid_response", entry.ErrorType)
			require.Equal(t, http.StatusBadGateway, entry.StatusCode)
			require.Equal(t, blocked.RequestModel, entry.RequestedModel)
			require.Equal(t, blocked.ResponseModel, entry.UpstreamModel)
			require.Contains(t, entry.ErrorBody, `"code":"model_router"`)
		})
	}
}

func TestMaybeHandleChatCompletionsImageRoute_DoesNotOverrideGrok(t *testing.T) {
	h := &OpenAIGatewayHandler{gatewayService: &service.OpenAIGatewayService{}}
	apiKey := &service.APIKey{Group: &service.Group{Platform: service.PlatformGrok}}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	handled := h.maybeHandleChatCompletionsImageRoute(
		c,
		apiKey,
		middleware2.AuthSubject{},
		nil,
		nil,
		"grok-imagine",
		false,
		service.ChannelMappingResult{},
		time.Time{},
		nil,
		nil,
	)

	require.False(t, handled)
}

func TestOpenAIChatCompletionsImage_DoesNotSelectAccountWhenParseFails(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9800)
	var acquireAccountCalled int32
	cache := newOpenAIImageSlotTestConcurrencyCache()
	cache.acquireAccountSlotFn = func(ctx context.Context, accountID int64, maxConcurrency int, requestID string) (bool, error) {
		atomic.AddInt32(&acquireAccountCalled, 1)
		return true, nil
	}
	accounts := []service.Account{newOpenAIImagesPreuploadBackendAccount(9801, groupID, true)}
	h := newOpenAIHandlerForImageSlotTestWithCache(t, accounts, &config.Config{}, nil, nil, cache)
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/chat/completions", `{"model":"gpt-image-2","messages":"not-an-array","stream":false}`)

	h.ChatCompletions(c)

	require.Equal(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	require.Contains(t, w.Body.String(), "messages")
	require.Equal(t, int32(0), atomic.LoadInt32(&acquireAccountCalled))
	require.Equal(t, int32(0), atomic.LoadInt32(&cache.releaseAccountCalled))
}

func TestOpenAIDedicatedImageRoutes_AccountModeration(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		groupID           int64 = 9802
		excludedAccountID int64 = 980201
		ordinaryAccountID int64 = 980202
		responsesBody           = `{"model":"gpt-image-2","input":"draw a blocked-image-keyword","stream":true}`
	)
	for _, tc := range []struct {
		name, path, body string
		run              func(*OpenAIGatewayHandler, *gin.Context)
		failover         bool
		wantStatus       int
	}{
		{
			name:       "chat failover returns JSON",
			path:       "/v1/chat/completions",
			body:       `{"model":"gpt-image-2","messages":[{"role":"user","content":"draw a blocked-image-keyword"}]}`,
			run:        (*OpenAIGatewayHandler).ChatCompletions,
			failover:   true,
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "responses initial rejection returns JSON",
			path:       "/v1/responses",
			body:       responsesBody,
			run:        (*OpenAIGatewayHandler).Responses,
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "responses failover terminates committed stream",
			path:       "/v1/responses",
			body:       responsesBody,
			run:        (*OpenAIGatewayHandler).Responses,
			failover:   true,
			wantStatus: http.StatusOK,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ordinary := newOpenAIResponsesNativeAndImagesAPIKeyAccount(ordinaryAccountID, groupID, []any{"responses_native"})
			ordinary.Priority = 10
			accounts := []service.Account{ordinary}
			if tc.failover {
				excluded := newOpenAIResponsesNativeAndImagesAPIKeyAccount(excludedAccountID, groupID, []any{"responses_native"})
				accounts = append(accounts, excluded)
			}
			upstream := &openAIHandlerHTTPUpstreamStub{
				statusCode: http.StatusServiceUnavailable,
				body:       `{"error":{"type":"server_error","message":"temporary upstream failure"}}`,
			}
			cache := newOpenAIImageSlotTestConcurrencyCache()
			var acquiredSlots atomic.Int32
			cache.acquireAccountSlotFn = func(context.Context, int64, int, string) (bool, error) {
				acquiredSlots.Add(1)
				return true, nil
			}
			h := newOpenAIHandlerForImageSlotTestWithCache(t, accounts, &config.Config{}, upstream, nil, cache)
			t.Cleanup(h.billingCacheService.Stop)
			h.maxAccountSwitches = 2
			h.contentModerationService = service.NewContentModerationService(
				&contentModerationHandlerSettingRepo{values: map[string]string{
					service.SettingKeyRiskControlEnabled:      "true",
					service.SettingKeyContentModerationConfig: `{"enabled":true,"mode":"pre_block","all_groups":true,"excluded_account_ids":[980201],"blocked_keywords":["blocked-image-keyword"]}`,
				}},
				&contentModerationHandlerTestRepo{}, nil, nil, nil, nil, nil, nil,
			)
			w, c := newOpenAIImagesHandlerTestContext(groupID, tc.path, tc.body)
			tc.run(h, c)

			if tc.failover {
				require.NotEmpty(t, upstream.accountIDs, "excluded account must reach upstream")
				for _, accountID := range upstream.accountIDs {
					require.Equal(t, excludedAccountID, accountID, "blocked account must never reach upstream")
				}
			} else {
				require.Empty(t, upstream.accountIDs, "blocked account must never reach upstream")
			}
			require.GreaterOrEqual(t, acquiredSlots.Load(), int32(len(accounts)))
			require.Equal(t, acquiredSlots.Load(), atomic.LoadInt32(&cache.releaseAccountCalled))
			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
			if tc.wantStatus == http.StatusOK {
				require.Equal(t, 1, strings.Count(w.Body.String(), "event: response.failed\n"), w.Body.String())
				require.Contains(t, w.Body.String(), `"code":"content_policy_violation"`)
				return
			}
			require.True(t, json.Valid(w.Body.Bytes()), w.Body.String())
			require.Equal(t, "content_policy_violation", gjson.GetBytes(w.Body.Bytes(), "error.type").String())
		})
	}
}

func TestOpenAIChatCompletionsImage_FireFlyAccountRoutesGenerationThroughFireFlyAdapter(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9905)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := newOpenAIHandlerFireFlyNativeSuccessUpstream("firefly-chat")
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(990501, groupID)}
	cfg := &config.Config{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, upstream, usageRepo, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"a firefly chat cat"}],"stream":false}`)
	configureOpenAIHandlerImageUsagePricing(t, c, 0.12, 0.34)
	h.ChatCompletions(c)

	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	requireOpenAIHandlerFireFlyRequestPathSequence(t, upstream, []string{
		"adobeid-na1.services.adobe.com/ims/check/v6/token",
		"/v2/3p-images/generate-async",
		"https://poll.firefly.test/result/1",
		"https://cdn.firefly.test/generated.jpg",
	})
	submitBody := requireOpenAIHandlerFireFlyNativeSubmitBody(t, upstream)
	require.Equal(t, "a firefly chat cat", gjson.GetBytes(submitBody, "prompt").String())
	require.Equal(t, "chat.completion", gjson.Get(w.Body.String(), "object").String())
	require.Contains(t, gjson.Get(w.Body.String(), "choices.0.message.content").String(), "![image](data:image/jpeg;base64,ZmlyZWZseS1jaGF0)")
	usageLog := requireOpenAIHandlerFireFlyImageUsageLog(t, usageRepo, 1, 0, 0, service.ImageBillingSize2K, 0.34)
	require.NotNil(t, usageLog.InboundEndpoint)
	require.Equal(t, EndpointChatCompletions, *usageLog.InboundEndpoint)
	require.NotNil(t, usageLog.UpstreamEndpoint)
	require.Equal(t, "/v2/3p-images/generate-async", *usageLog.UpstreamEndpoint)
}

func TestOpenAIChatCompletionsImage_FireFlySubmit503RetriesSameAccountThenSwitchesAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9923)
	firstAccountID := int64(992301)
	secondAccountID := int64(992302)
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
					body = `{"links":{"result":{"href":"https://poll.firefly.test/result/chat-account-failover"}}}`
				}
			case strings.Contains(req.URL.Host, "poll.firefly.test"):
				body = `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.firefly.test/chat-account-failover.jpg"}]}`
			case strings.Contains(req.URL.Host, "cdn.firefly.test"):
				contentType = "image/jpeg"
				body = "firefly-chat-account-failover"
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
	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"draw after account failover"}],"stream":false}`)

	h.ChatCompletions(c)

	require.Equal(t, []int64{firstAccountID, firstAccountID, secondAccountID}, submitAccountIDs)
	require.Equalf(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Contains(t, gjson.Get(w.Body.String(), "choices.0.message.content").String(), "ZmlyZWZseS1jaGF0LWFjY291bnQtZmFpbG92ZXI=")
}

func TestOpenAIChatCompletionsImage_FireFlyAcceptedResultHeaderTimeoutReturns502WithoutFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9924)
	firstAccount := newOpenAIHandlerFireFlyAccount(992401, groupID)
	firstAccount.Priority = 0
	secondAccount := newOpenAIHandlerFireFlyAccount(992402, groupID)
	secondAccount.Priority = 10
	accounts := []service.Account{firstAccount, secondAccount}
	timeoutErr := &service.UpstreamResponseHeaderTimeoutError{Timeout: 30 * time.Second, Err: context.DeadlineExceeded}
	submitCalls := 0
	resultDownloads := 0
	upstream := &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, _ int64) (*http.Response, error) {
		status := http.StatusOK
		contentType := "application/json"
		body := `{"access_token":"ims-token","expires_in":3600}`
		if req != nil {
			switch {
			case strings.Contains(req.URL.Path, "/v2/3p-images/generate-async"):
				submitCalls++
				status = http.StatusAccepted
				body = `{"links":{"result":{"href":"https://poll.firefly.test/result/typed-timeout"}}}`
			case strings.Contains(req.URL.Host, "poll.firefly.test"):
				body = `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.firefly.test/typed-timeout.jpg"}]}`
			case strings.Contains(req.URL.Host, "cdn.firefly.test"):
				resultDownloads++
				return nil, timeoutErr
			}
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{contentType}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, nil, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))
	h.maxAccountSwitches = 2

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"draw a timeout cat"}],"stream":false}`)
	h.ChatCompletions(c)

	require.Equalf(t, http.StatusBadGateway, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "upstream_error", gjson.Get(w.Body.String(), "error.type").String())
	require.Equal(t, "upstream_timeout", gjson.Get(w.Body.String(), "error.code").String())
	require.Equal(t, 1, submitCalls, "accepted submission must not fail over")
	require.Equal(t, 1, resultDownloads, "typed timeout must not retry the accepted result download")
	tokenAccountIDs := upstream.requestsAccountIDsByPath("/ims/check/v6/token")
	require.Len(t, tokenAccountIDs, 1, "typed timeout must remain terminal in the Chat handler")
}

func TestOpenAIChatCompletionsImage_FireFlyNonFailoverUpstreamErrorWritesSingleJSONBody(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9916)
	upstream := newOpenAIHandlerFireFlyInvalidSizeUpstream()
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(991601, groupID)}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, &config.Config{}, upstream, &openAIHandlerUsageLogRepoStub{}, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"small firefly image"}],"stream":false,"size":"512x512"}`)
	h.ChatCompletions(c)

	require.Equalf(t, http.StatusBadGateway, w.Code, "body=%s", w.Body.String())
	require.Truef(t, json.Valid(w.Body.Bytes()), "body must be one valid JSON document, got %s", w.Body.String())
	require.Equal(t, 1, strings.Count(w.Body.String(), "Upstream request failed"), "fallback error must not be duplicated")
	require.NotContains(t, w.Body.String(), openAIHandlerFireFlyInvalidSizeMessage)
	require.Equal(t, "Upstream request failed", gjson.Get(w.Body.String(), "error.message").String())
	require.Equal(t, "upstream_error", gjson.Get(w.Body.String(), "error.type").String())
}

func TestOpenAIChatCompletionsImage_FireFlyAccountRoutesImageReferencesToEdits(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(9906)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := newOpenAIHandlerFireFlyNativeEditSuccessUpstream("firefly-chat-edit")
	accounts := []service.Account{newOpenAIHandlerFireFlyAccount(990601, groupID)}
	cfg := &config.Config{}
	h := newOpenAIHandlerForFireFlyEndpointCapabilityTestWithUsageRepoAndSettingService(t, accounts, cfg, upstream, usageRepo, newOpenAIHandlerFireFlySettingService("https://firefly.test/v1"))

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/chat/completions", `{
		"model":"gpt-image-2",
		"messages":[{"role":"user","content":[
			{"type":"text","text":"edit a firefly chat cat"},
			{"type":"image_url","image_url":{"url":"https://example.com/ref.png"}}
		]}],
		"stream":false
	}`)
	configureOpenAIHandlerImageUsagePricing(t, c, 0.12, 0.34)
	h.ChatCompletions(c)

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
	require.Equal(t, "edit a firefly chat cat", gjson.GetBytes(submitBody, "prompt").String())
	require.Equal(t, "blob-ref", gjson.GetBytes(submitBody, "referenceBlobs.0.id").String())
	require.Equal(t, "chat.completion", gjson.Get(w.Body.String(), "object").String())
	require.Contains(t, gjson.Get(w.Body.String(), "choices.0.message.content").String(), "![image](data:image/jpeg;base64,ZmlyZWZseS1jaGF0LWVkaXQ=)")
	usageLog := requireOpenAIHandlerFireFlyImageUsageLog(t, usageRepo, 1, 1, 0, service.ImageBillingSize2K, 0.34)
	require.NotNil(t, usageLog.InboundEndpoint)
	require.Equal(t, EndpointChatCompletions, *usageLog.InboundEndpoint)
	require.NotNil(t, usageLog.UpstreamEndpoint)
	require.Equal(t, "/v2/3p-images/generate-async", *usageLog.UpstreamEndpoint)
}

func TestOpenAIChatCompletions_ImageModelRoutesThroughImagePipeline(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	usageRepo := &openAIHandlerUsageLogRepoStub{}
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Request-Id": []string{"req_chat_image"},
		},
		body: `{"id":"resp_img","object":"response","model":"gpt-image-2-all","usage":{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"image_tokens":1}},"tools":[{"type":"image_generation","output_format":"png"}],"output":[{"type":"image_generation_call","result":"aGVsbG8=","revised_prompt":"draw a cat","output_format":"png"}]}`,
	}
	accounts := []service.Account{{
		ID:          901,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-chat-image"},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, upstream, usageRepo)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/chat/completions", `{
		"model":"gpt-image-2-all",
		"messages":[{"role":"user","content":[
			{"type":"text","text":"参考素材画一只猫"},
			{"type":"image_url","image_url":{"url":"https://example.com/ref.png"}}
		]}],
		"stream":false
	}`)
	h.ChatCompletions(c)

	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotNil(t, upstream.lastReq)
	require.Contains(t, upstream.lastReq.URL.Path, "responses")
	require.Equal(t, "image_generation", gjson.GetBytes(upstream.lastBody, "tools.0.type").String())
	require.Equal(t, "edit", gjson.GetBytes(upstream.lastBody, "tools.0.action").String())
	require.Equal(t, "input_image", gjson.GetBytes(upstream.lastBody, "input.0.content.1.type").String())
	require.Equal(t, "chat.completion", gjson.Get(w.Body.String(), "object").String())
	require.Contains(t, gjson.Get(w.Body.String(), "choices.0.message.content").String(), "![image](data:image/png;base64,aGVsbG8=)")
	require.Equal(t, 1, usageRepo.snapshot().calls)
	require.NotNil(t, usageRepo.snapshot().lastLog)
	require.Equal(t, 1, usageRepo.snapshot().lastLog.ImageCount)
	require.Equal(t, 1, usageRepo.snapshot().lastLog.ImageInputCount)
	require.Equal(t, 0, usageRepo.snapshot().lastLog.FileInputCount)
	require.NotNil(t, usageRepo.snapshot().lastLog.InboundEndpoint)
	require.Equal(t, EndpointChatCompletions, *usageRepo.snapshot().lastLog.InboundEndpoint)
	require.NotNil(t, usageRepo.snapshot().lastLog.UpstreamEndpoint)
	require.Equal(t, EndpointResponses, *usageRepo.snapshot().lastLog.UpstreamEndpoint)
}

func TestResolveOpenAIChatCompletionsImageNoAvailableAccountMessage_ChannelModelRestriction(t *testing.T) {
	decision := service.OpenAIAccountScheduleDecision{
		FailureReason: "channel_model_restricted",
		FailureDetail: "当前分组 订阅分组测试(5) 不支持 gpt-image-2 模型",
	}

	got := resolveOpenAIChatCompletionsImageNoAvailableAccountMessage(decision, service.ErrNoAvailableAccounts)

	require.Equal(t, "当前分组 订阅分组测试(5) 不支持 gpt-image-2 模型", got)
}

func TestOpenAIChatCompletions_ImageModelFallsBackToOpenAILoginBackendAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)

	backendClient, backendCalls, pngBase64 := newOpenAIImageScopedBackendSuccessClientForHandlerTest(t)
	withOpenAIWebBackendAPIClientFactoryForHandlerTest(t, func(proxyURL string) (*req.Client, error) {
		return backendClient, nil
	})

	groupID := int64(2)
	accounts := []service.Account{
		{
			ID:          903,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    0,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "oauth-token", "plan_type": "free"},
			Extra:       map[string]any{"openai_oauth_web_backend_enabled": false},
		},
		{
			ID:          904,
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeWeb,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Priority:    1,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"access_token": "login-token", "session": map[string]any{"access_token": "login-token"}},
		},
	}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, accounts, &config.Config{}, &openAIHandlerHTTPUpstreamStub{}, nil)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"画一只猫"}],"stream":false}`)
	h.ChatCompletions(c)

	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotContains(t, w.Body.String(), "No available compatible accounts")
	require.GreaterOrEqual(t, backendCalls.Load(), int32(1))
	require.Equal(t, "chat.completion", gjson.Get(w.Body.String(), "object").String())
	require.Contains(t, gjson.Get(w.Body.String(), "choices.0.message.content").String(), "![image](data:image/png;base64,"+pngBase64+")")
}

func TestOpenAIChatCompletions_ImageQualityPolicyKeepsAliasRoutingBoundary(t *testing.T) {
	_, c := newOpenAIImagesHandlerTestContext(1, "/v1/chat/completions", "")
	key, _ := middleware2.GetAPIKeyFromContext(c)
	key.Group.Platform = service.PlatformOpenAI
	h := &OpenAIGatewayHandler{gatewayService: &service.OpenAIGatewayService{}}
	body := []byte(`{"model":"image-alias","messages":[{"role":"user","content":"draw"}],"quality":"high","reasoning_effort":"medium"}`)
	task, err := h.prepareChatCompletionsImageTask(c, key, body, "image-alias")
	require.NoError(t, err)
	require.Nil(t, task)
	require.False(t, h.maybeHandleChatCompletionsImageRoute(c, key, middleware2.AuthSubject{}, nil, body, "image-alias", false,
		service.ChannelMappingResult{Mapped: true, MappedModel: "gpt-image-2"}, time.Time{}, nil, nil))
}

func TestOpenAIChatCompletions_DirectImageQualityUsesFinalModelAndRecordsOriginal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct{ name, model, options, requested, quality string }{
		{"mapped medium", "gpt-image-2", `,"quality":"high","reasoning_effort":"low"`, "high", "medium"},
		{"three tier compatibility", "gpt-image-2", `,"reasoning":{"effort":"xhigh"}`, "xhigh", "high"},
		{"extended compatibility", "gpt-image-2.5-sunburst", `,"reasoning":{"effort":"xhigh"}`, "xhigh", "xhigh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &openAIHandlerHTTPUpstreamStub{
				statusCode: http.StatusOK,
				headers:    http.Header{"Content-Type": {"application/json"}},
				body:       `{"id":"chatcmpl_quality","object":"chat.completion","model":"gpt-image-2","choices":[{"index":0,"message":{"role":"assistant","content":"![image](https://files.example.com/generated.png)"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
			}
			account := service.Account{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{1},
				Credentials: map[string]any{"api_key": "sk-chat-quality", "model_mapping": map[string]any{"gpt-image-2": tc.model}},
				Extra:       map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions)},
			}
			usageRepo := &openAIHandlerUsageLogRepoStub{}
			h := newOpenAIHandlerForEndpointCapabilityTestWithUsageRepo(t, []service.Account{account}, &config.Config{}, upstream, usageRepo)
			w, c := newOpenAIImagesHandlerTestContext(1, "/v1/chat/completions", `{"model":"gpt-image-2","messages":[{"role":"user","content":"draw"}]`+tc.options+`}`)
			key, _ := middleware2.GetAPIKeyFromContext(c)
			key.Group.Platform = service.PlatformOpenAI
			key.Group.ReasoningEffortMappings = []service.ReasoningEffortMapping{{From: "high", To: "medium"}, {From: "medium", To: "low"}, {From: "low", To: "deny"}}

			h.ChatCompletions(c)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Len(t, upstream.requests, 1)
			require.Equal(t, "/v1/chat/completions", upstream.lastReq.URL.Path)
			require.Equal(t, tc.model, gjson.GetBytes(upstream.lastBody, "model").String())
			require.Equal(t, tc.quality, gjson.GetBytes(upstream.lastBody, "quality").String())
			require.False(t, gjson.GetBytes(upstream.lastBody, "reasoning_effort").Exists())
			require.False(t, gjson.GetBytes(upstream.lastBody, "reasoning.effort").Exists())
			usage := usageRepo.snapshot()
			require.Equal(t, 1, usage.calls)
			require.Equal(t, tc.requested, valueOfOpenAIImagePolicyTestString(usage.lastLog.RequestedReasoningEffort))
			require.Equal(t, tc.quality, valueOfOpenAIImagePolicyTestString(usage.lastLog.ReasoningEffort))
		})
	}
}

func TestOpenAIChatCompletions_ImageModelKeepsDirectChatUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupID := int64(2)
	upstream := &openAIHandlerHTTPUpstreamStub{
		statusCode: http.StatusOK,
		headers:    http.Header{"Content-Type": []string{"application/json"}},
		body:       `{"id":"chatcmpl_direct","object":"chat.completion","created":1710000000,"model":"gpt-image-2-all","choices":[{"index":0,"message":{"role":"assistant","content":"![image](https://files.example.com/generated.png)"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
	}
	accounts := []service.Account{{
		ID:          902,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		GroupIDs:    []int64{groupID},
		Credentials: map[string]any{"api_key": "sk-chat-image", "base_url": "https://upstream.example.com"},
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}}
	h := newOpenAIHandlerForEndpointCapabilityTestWithUpstream(t, accounts, &config.Config{}, upstream)

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/openai/v1/chat/completions", `{"model":"gpt-image-2-all","messages":[{"role":"user","content":"画一只猫"}],"stream":false}`)
	h.ChatCompletions(c)

	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, "/v1/chat/completions", upstream.lastReq.URL.Path)
	require.Equal(t, "chat.completion", gjson.Get(w.Body.String(), "object").String())
	require.Equal(t, "![image](https://files.example.com/generated.png)", gjson.Get(w.Body.String(), "choices.0.message.content").String())
}
