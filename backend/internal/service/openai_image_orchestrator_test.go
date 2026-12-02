package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestShouldMaterializeOpenAIImageForObjectStorage(t *testing.T) {
	require.True(t, shouldMaterializeOpenAIImageForObjectStorage(OpenAIImageProtocolResponses, &OpenAIImageTask{ResponseFormat: "url"}))
	require.False(t, shouldMaterializeOpenAIImageForObjectStorage(OpenAIImageProtocolResponses, &OpenAIImageTask{ResponseFormat: "b64_json"}))
	require.False(t, shouldMaterializeOpenAIImageForObjectStorage(OpenAIImageProtocolResponses, &OpenAIImageTask{}))
}

func TestOpenAIImageRequestRetryStateConcurrentIsolation(t *testing.T) {
	const (
		requestCount = 16
		workers      = 8
		switchBudget = 17
	)

	contexts := make([]context.Context, requestCount)
	states := make([]*fireFlyImageRequestRetryState, requestCount)
	switches := make([]atomic.Int32, requestCount)
	routeAttempts := make([]atomic.Int32, requestCount)
	var wg sync.WaitGroup
	for requestIndex := 0; requestIndex < requestCount; requestIndex++ {
		ctx := WithOpenAIImageRequestRetryState(context.Background())
		state := fireFlyImageRequestRetryStateFromContext(ctx)
		require.NotNil(t, state)
		state.configureSession429Switches(switchBudget)
		contexts[requestIndex] = ctx
		states[requestIndex] = state
		device := &FireFlyAnonymousDevice{FP: fmt.Sprintf("request-%d", requestIndex), ARP: fmt.Sprintf("arp-%d", requestIndex)}

		for worker := 0; worker < workers; worker++ {
			wg.Add(1)
			go func(index int) {
				defer wg.Done()
				for {
					if _, _, ok := state.consumeSession429Switch(device); !ok {
						break
					}
					switches[index].Add(1)
				}
				for consumeOpenAIImageRouteAttempt(ctx) {
					routeAttempts[index].Add(1)
				}
			}(requestIndex)
		}
	}
	wg.Wait()

	for requestIndex, state := range states {
		require.Equal(t, int32(switchBudget), switches[requestIndex].Load())
		require.Equal(t, int32(fireFlyImageRouteMaxAttempts), routeAttempts[requestIndex].Load())
		remaining, used, freshRequired := state.session429Snapshot()
		require.Zero(t, remaining)
		require.Equal(t, switchBudget, used)
		require.True(t, freshRequired)
		require.Zero(t, openAIImageRouteAttemptsRemaining(contexts[requestIndex]))
	}

	states[0].markFreshSessionBound()
	_, _, firstFreshRequired := states[0].session429Snapshot()
	_, _, secondFreshRequired := states[1].session429Snapshot()
	require.False(t, firstFreshRequired)
	require.True(t, secondFreshRequired, "clearing one request must not affect another request")
	for index := 1; index < len(states); index++ {
		require.NotSame(t, states[0], states[index])
	}
}

func TestOpenAIImageResultToForwardResultPropagatesTiming(t *testing.T) {
	firstTokenMs := 11
	firstByteMs := 7
	streamFirstEventMs := 11

	result := openAIImageResultToForwardResult(&OpenAIImageTask{Stream: true}, &OpenAIImageResult{
		FirstTokenMs:       &firstTokenMs,
		FirstByteMs:        &firstByteMs,
		StreamFirstEventMs: &streamFirstEventMs,
	})

	require.NotNil(t, result)
	require.Equal(t, firstTokenMs, *result.FirstTokenMs)
	require.Equal(t, firstByteMs, *result.FirstByteMs)
	require.Equal(t, streamFirstEventMs, *result.StreamFirstEventMs)
	require.NotSame(t, &firstTokenMs, result.FirstTokenMs)
	require.NotSame(t, &firstByteMs, result.FirstByteMs)
	require.NotSame(t, &streamFirstEventMs, result.StreamFirstEventMs)
}

func TestOpenAIImageResultToForwardResultImageEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name string
		task *OpenAIImageTask
		want bool
	}{
		{"images", &OpenAIImageTask{Downstream: OpenAIImageProtocolImages}, true},
		{"responses", &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses}, false},
		{"chat_completions", &OpenAIImageTask{Downstream: OpenAIImageProtocolChatCompletions}, false},
		{"nil_task", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := openAIImageResultToForwardResult(tc.task, &OpenAIImageResult{
				ImageCount:       1,
				UpstreamEndpoint: openAIImagesGenerationsEndpoint,
			})
			require.NotNil(t, result)
			require.Equal(t, tc.want, result.ImageEndpoint)
		})
	}
}

func TestForwardOpenAIImageByRouteFireFlyTimingPropagatesAcrossEntrypoints(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name       string
		downstream OpenAIImageProtocol
		endpoint   string
		stream     bool
	}{
		{name: "chat", downstream: OpenAIImageProtocolChatCompletions, endpoint: "/v1/chat/completions", stream: true},
		{name: "responses", downstream: OpenAIImageProtocolResponses, endpoint: "/v1/responses", stream: true},
		{name: "images", downstream: OpenAIImageProtocolImages, endpoint: openAIImagesGenerationsEndpoint},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &httpUpstreamRecorder{responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-entry","guestId":"guest-entry","expires_in":3600}`),
				fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/entry"}}}`),
				fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/entry.png"}]}`),
				{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/png"}}, Body: io.NopCloser(strings.NewReader("entry-image"))},
				fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 5)),
			}}
			svc := testFireFlyImageService(upstream, "https://firefly-native.test")
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			ctx := context.Background()
			if tc.downstream == OpenAIImageProtocolResponses {
				ctx = WithOpenAIResponsesImageProgressWriter(ctx, NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2"))
			}
			c.Request = httptest.NewRequest(http.MethodPost, tc.endpoint, bytes.NewReader(nil)).WithContext(ctx)
			task := &OpenAIImageTask{
				Downstream:     tc.downstream,
				Model:          "gpt-image-2",
				Prompt:         "draw a cat",
				Endpoint:       tc.endpoint,
				ResponseFormat: "b64_json",
				Stream:         tc.stream,
				N:              1,
			}

			result, err := svc.ForwardOpenAIImageByRoute(ctx, c, testFireFlyImageAccount(), task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolFireFly, Downstream: tc.downstream}, "")

			require.NoError(t, err)
			require.NotNil(t, result)
			require.NotNil(t, result.FirstByteMs)
			// FireFly's final upstream request is a non-streaming image download,
			// so it has no valid upstream business event (E-R). Do not synthesize
			// FirstTokenMs; verify byte timing and total attempt duration instead.
			require.Nil(t, result.FirstTokenMs)
			require.Nil(t, result.StreamFirstEventMs)
			require.Greater(t, result.Duration, time.Duration(0))
			require.NotEmpty(t, recorder.Body.String())
		})
	}
}

func TestForwardOpenAIImageByRouteFireFlyFailureDoesNotLeakTimingToFallback(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	gin.SetMode(gin.TestMode)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	progressWriter := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
	parentCtx := WithOpenAIResponsesImageProgressWriter(context.Background(), progressWriter)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil)).WithContext(parentCtx)
	fireFlyService := testFireFlyImageService(&httpUpstreamRecorder{
		resp: fireFlyImageHTTPResponse(http.StatusInternalServerError, `{"error":{"message":"firefly unavailable"}}`),
	}, "https://firefly-gateway.test/v1")

	fireFlyResult, err := fireFlyService.ForwardOpenAIImageByRoute(parentCtx, c, testFireFlyImageAccount(), &OpenAIImageTask{
		Downstream: OpenAIImageProtocolResponses,
		Model:      "gpt-image-2",
		Prompt:     "draw a cat",
		Endpoint:   "/v1/responses",
		Stream:     true,
		N:          1,
	}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolFireFly, Downstream: OpenAIImageProtocolResponses}, "")
	require.Error(t, err)
	require.Nil(t, fireFlyResult)
	require.Contains(t, recorder.Body.String(), "event: response.created", "the failed FireFly attempt must have emitted and timed a stream event")
	require.Nil(t, fireFlyAttemptTimingFromContext(parentCtx))
	require.Nil(t, fireFlyAttemptTimingFromContext(c.Request.Context()), "the derived FireFly timing context must be restored after the attempt")

	fallbackBody := []byte(`{"model":"gpt-image-2","prompt":"draw a cat","response_format":"b64_json"}`)
	c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(fallbackBody)).WithContext(parentCtx)
	fallbackService := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"created":1710000000,"data":[{"b64_json":"aGVsbG8="}]}`)),
	}}}
	fallbackResult, err := fallbackService.ForwardOpenAIImageByRoute(parentCtx, c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
		Downstream:     OpenAIImageProtocolImages,
		Model:          "gpt-image-2",
		Prompt:         "draw a cat",
		Endpoint:       openAIImagesGenerationsEndpoint,
		ContentType:    "application/json",
		ResponseFormat: "b64_json",
		Body:           fallbackBody,
		N:              1,
	}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolImages}, "")
	require.NoError(t, err)
	require.NotNil(t, fallbackResult)
	require.NotNil(t, fallbackResult.FirstByteMs, "the fallback may record its own HTTP first byte")
	require.Nil(t, fallbackResult.FirstTokenMs)
	require.Nil(t, fallbackResult.StreamFirstEventMs)
}

func TestMapOpenAIImageByRouteUpstreamError_FireFlyPreSubmissionWriteSafety(t *testing.T) {
	svc := &OpenAIGatewayService{}
	account := testFireFlyImageAccount()

	for _, statusCode := range []int{http.StatusUnauthorized, http.StatusTooManyRequests} {
		t.Run(http.StatusText(statusCode), func(t *testing.T) {
			body := []byte(fmt.Sprintf(`{"error":{"message":"pre-submission status %d"}}`, statusCode))
			mappedErr := svc.mapOpenAIImageByRouteUpstreamError(
				context.Background(),
				nil,
				account,
				OpenAIImageProtocolFireFly,
				"gpt-image-2",
				fireFlyImageUpstreamError(statusCode, http.Header{"Content-Type": []string{"application/json"}}, body),
			)

			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, mappedErr, &failoverErr)
			require.True(t, failoverErr.SafeToFailoverAfterWrite)

			sessionFailoverErr := openAIImageFireFlySessionFailoverError(
				fireFlyImageUpstreamError(statusCode, nil, body),
				"firefly_session_failed",
			)
			failoverErr = nil
			require.ErrorAs(t, sessionFailoverErr, &failoverErr)
			require.True(t, failoverErr.SafeToFailoverAfterWrite)
		})
	}

	acceptedErr := markFireFlyImageSubmissionAcceptedError(context.Background(), fireFlyImageUpstreamError(
		http.StatusTooManyRequests,
		http.Header{"Content-Type": []string{"application/json"}},
		[]byte(`{"error":{"message":"poll status 429"}}`),
	))
	mappedErr := svc.mapOpenAIImageByRouteUpstreamError(context.Background(), nil, account, OpenAIImageProtocolFireFly, "gpt-image-2", acceptedErr)
	var failoverErr *UpstreamFailoverError
	require.False(t, errors.As(mappedErr, &failoverErr), "an accepted FireFly submission must remain terminal")
}

func TestForwardOpenAIImageByRoute(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	gin.SetMode(gin.TestMode)

	t.Run("firefly 5xx failover preserves images upstream diagnostic cause", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusInternalServerError, `{"error":{"type":"api_error","code":"server_error","message":"firefly unavailable"}}`)}
		svc := testFireFlyImageService(upstream, "https://firefly-gateway.test/v1")

		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testFireFlyImageAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
		}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolFireFly, Downstream: OpenAIImageProtocolImages}, "")

		require.Nil(t, result)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusInternalServerError, failoverErr.StatusCode)
		require.Contains(t, string(failoverErr.ResponseBody), "server_error")
		var upstreamErr *OpenAIImagesUpstreamError
		require.ErrorAs(t, err, &upstreamErr)
		require.Equal(t, http.StatusInternalServerError, upstreamErr.StatusCode)
		require.Equal(t, "server_error", upstreamErr.Code)
		require.Equal(t, "firefly unavailable", upstreamErr.Message)
	})

	t.Run("rejects nil inputs and unsupported upstream", func(t *testing.T) {

		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{}}
		account := testOpenAIImageResponsesAPIKeyAccount()
		task := &OpenAIImageTask{
			Model:    "gpt-image-2",
			Prompt:   "draw a cat",
			Endpoint: openAIImagesGenerationsEndpoint,
			N:        1,
		}

		result, err := svc.ForwardOpenAIImageByRoute(nil, c, account, task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolResponses}, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "context")

		result, err = svc.ForwardOpenAIImageByRoute(context.Background(), nil, account, task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolResponses}, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "request context")

		result, err = svc.ForwardOpenAIImageByRoute(context.Background(), c, nil, task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolResponses}, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "account")

		result, err = svc.ForwardOpenAIImageByRoute(context.Background(), c, account, nil, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolResponses}, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "image task is required")

		result, err = svc.ForwardOpenAIImageByRoute(context.Background(), c, account, task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocol("invalid")}, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "unsupported openai image upstream")
	})

	t.Run("backend upstream writes responses egress", func(t *testing.T) {
		client, backendCalls := newOpenAIImageBackendSuccessClient(t, openAIImageBackendTestConversationSSE(false, "conv_backend"))
		withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
			return client, nil
		})

		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		svc := &OpenAIGatewayService{}
		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageBackendAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
		}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolBackend}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.GreaterOrEqual(t, backendCalls.Load(), int32(1))
		require.Equal(t, http.StatusOK, recorder.Code)
		require.Equal(t, "application/json; charset=utf-8", recorder.Header().Get("Content-Type"))
		require.Equal(t, "response", gjson.Get(recorder.Body.String(), "object").String())
		require.Equal(t, openAIImageBackendTestPNGBase64, gjson.Get(recorder.Body.String(), "output.0.result").String())
		require.Equal(t, "/backend-api/f/conversation", result.UpstreamEndpoint)
		require.Equal(t, 1, result.ImageCount)
		require.False(t, result.Stream)
	})

	t.Run("backend upstream auto-confirms clarification in same conversation and returns image", func(t *testing.T) {
		clarification := "为了保证效果，请确认整体风格偏简约高端，还是炫彩营销风格？"
		zone, err := newOpenAIImageBackendTimezone(time.Date(2026, 3, 8, 6, 59, 59, 0, time.UTC), "America/New_York")
		require.NoError(t, err)
		assertDate := func(token, prefix string) {
			raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(token, prefix))
			require.NoError(t, err)
			date := gjson.GetBytes(raw, "1").String()
			if prefix == "gAAAAAB" {
				var payload []any
				require.NoError(t, json.Unmarshal(raw, &payload))
				require.Equal(t, payload[1], date)
			}
			require.Equal(t, zone.Time.In(zone.Location).Format("Mon Jan 02 2006 15:04:05 GMT-0700"), date)
		}
		requirementsCalls := 0
		initCalls := 0
		conversationCalls := 0
		var conversationUserID string
		var followupBody []byte
		client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.String() == openAIChatGPTConversationInitURL {
				initCalls++
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.Equal(t, int64(300), gjson.GetBytes(body, "timezone_offset_min").Int())
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
			}
			if req.URL.String() == openAIChatGPTChatRequirementsURL {
				requirementsCalls++
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				if requirementsCalls == 1 {
					return newOpenAIImageTestHTTPResponse(req, http.StatusForbidden, nil, []byte(`{"error":"token required"}`)), nil
				}
				assertDate(gjson.GetBytes(body, "p").String(), "gAAAAAC")
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":true,"seed":"seed","difficulty":"f"}}`)), nil
			}
			if req.URL.String() == openAIChatGPTConversationPrepareURL || req.URL.String() == openAIChatGPTConversationURL {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				req.Body = io.NopCloser(bytes.NewReader(body))
				require.Equal(t, zone.Name, gjson.GetBytes(body, "timezone").String())
				require.Equal(t, int64(300), gjson.GetBytes(body, "timezone_offset_min").Int())
				assertDate(req.Header.Get("openai-sentinel-proof-token"), "gAAAAAB")
			}
			switch req.URL.String() {
			case openAIChatGPTStartURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
			case openAIChatGPTChatRequirementsURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
			case openAIChatGPTConversationPrepareURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
			case openAIChatGPTConversationURL:
				conversationCalls++
				conversationUserID = openAIImageBackendTestRequestUserID(t, req)
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				if conversationCalls == 1 {
					return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"req_clarify"}}, []byte(fmt.Sprintf(
						"data: {\"conversation_id\":\"conv_clarify\",\"message\":{\"id\":\"msg_clarify\",\"parent_id\":%q,\"author\":{\"role\":\"assistant\"},\"content\":{\"content_type\":\"text\",\"parts\":[%q]}}}\n\ndata: [DONE]\n\n", conversationUserID, clarification,
					))), nil
				}
				followupBody = body
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"req_final_image"}}, openAIImageBackendTestConversationSSE(false, "conv_clarify", conversationUserID)), nil
			case "https://chatgpt.com/backend-api/conversation/conv_clarify":
				if conversationCalls == 1 {
					detail := fmt.Sprintf(`{"id":"conv_clarify","current_node":"msg_clarify","mapping":{%q:{"id":%q,"message":{"id":%q,"author":{"role":"user"},"content":{"content_type":"text","parts":["draw"]}}},"msg_clarify":{"id":"msg_clarify","parent":%q,"message":{"id":"msg_clarify","parent_id":%q,"author":{"role":"assistant"},"content":{"content_type":"text","parts":[%q]}}}}}`, conversationUserID, conversationUserID, conversationUserID, conversationUserID, conversationUserID, clarification)
					return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(detail)), nil
				}
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, openAIImageBackendTestConversationDetail("conv_clarify", conversationUserID)), nil
			case openAIChatGPTFilesURL + "/output-image/download":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"download_url":"https://files.oaiusercontent.com/generated.png"}`)), nil
			case "https://files.oaiusercontent.com/generated.png":
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"image/png"}}, openAIImageBackendTestPNG(t)), nil
			default:
				return nil, fmt.Errorf("unexpected backend request: %s %s", req.Method, req.URL.String())
			}
		})
		withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
			return client, nil
		})

		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))
		writer := NewOpenAIResponsesImageProgressWriter(c, "gpt-image-2")
		ctx := WithOpenAIResponsesImageProgressWriter(context.Background(), writer)
		ctx = context.WithValue(ctx, openAIImageBackendTimezoneContextKey{}, zone)
		c.Request = req.WithContext(ctx)

		svc := &OpenAIGatewayService{}
		account := testOpenAIImageBackendAccount()
		account.Type = AccountTypeWeb
		result, err := svc.ForwardOpenAIImageByRoute(ctx, c, account, &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "制作一张商品详情图",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
			Stream:         true,
		}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolBackend}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, 2, requirementsCalls)
		require.Equal(t, 1, initCalls)
		require.Equal(t, 2, conversationCalls)
		require.Equal(t, "conv_clarify", gjson.GetBytes(followupBody, "conversation_id").String())
		require.Equal(t, "msg_clarify", gjson.GetBytes(followupBody, "parent_message_id").String())
		require.Equal(t, "直接生成图片", gjson.GetBytes(followupBody, "messages.0.content.parts.0").String())
		require.Equal(t, 1, result.ImageCount)
		require.Equal(t, "/backend-api/f/conversation", result.UpstreamEndpoint)
		body := recorder.Body.String()
		require.Contains(t, body, clarification)
		require.Contains(t, body, "直接生成图片")
		require.Contains(t, body, "event: response.output_item.done")
		require.Contains(t, body, openAIImageBackendTestPNGBase64)
		reasoningTokens, err := writer.ReasoningTokenCount()
		require.NoError(t, err)
		require.Positive(t, reasoningTokens)
		require.Zero(t, result.Usage.OutputTokens)
		require.Zero(t, result.Usage.ThinkingTokens)
		for _, event := range parseOpenAIImageTestSSEEvents(body) {
			if event.Name != "response.completed" {
				continue
			}
			require.Equal(t, int64(result.Usage.OutputTokens), gjson.Get(event.Data, "response.usage.output_tokens").Int())
			require.Zero(t, gjson.Get(event.Data, "response.usage.output_tokens_details.reasoning_tokens").Int())
		}
	})

	t.Run("backend upstream completes bounded clarification with no-image failure", func(t *testing.T) {
		firstText := "请确认整体风格偏简约高端，还是炫彩营销风格？"
		secondText := "仍需要更多商品参数才能继续生成。"
		conversationCalls := 0
		client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case openAIChatGPTStartURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
			case openAIChatGPTChatRequirementsURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
			case openAIChatGPTConversationPrepareURL:
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
			case openAIChatGPTConversationURL:
				conversationCalls++
				text := firstText
				messageID := "msg_first"
				if conversationCalls > 1 {
					text = secondText
					messageID = "msg_second"
				}
				return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, []byte(
					"data: {\"conversation_id\":\"conv_still_text\",\"message\":{\"id\":\""+messageID+"\",\"author\":{\"role\":\"assistant\"},\"content\":{\"content_type\":\"text\",\"parts\":[\""+text+"\"]}}}\n\n"+
						"data: [DONE]\n\n",
				)), nil
			default:
				return nil, fmt.Errorf("unexpected backend request: %s %s", req.Method, req.URL.String())
			}
		})
		withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
			return client, nil
		})

		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		svc := &OpenAIGatewayService{}
		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageBackendAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "制作一张商品详情图",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
		}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolBackend}, "")
		var public *OpenAIImagesUpstreamError
		require.ErrorAs(t, err, &public)
		require.NotNil(t, result)
		require.Equal(t, 2, conversationCalls)
		require.Equal(t, "no_image_generated", public.Code)
		require.Equal(t, "failed", gjson.Get(recorder.Body.String(), "status").String())
		require.Empty(t, gjson.Get(recorder.Body.String(), "output").Array())
		require.Zero(t, result.ImageCount)
	})

	t.Run("responses upstream writes images egress", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_responses_route"},
			},
			Body: io.NopCloser(strings.NewReader(`{"id":"resp_123","object":"response","model":"gpt-image-2","usage":{"input_tokens":3,"output_tokens":4,"output_tokens_details":{"image_tokens":1}},"tools":[{"type":"image_generation","size":"1024x1024","output_format":"png"}],"output":[{"type":"image_generation_call","result":"ZGF0YQ==","revised_prompt":"draw a dog","output_format":"png"}]}`)),
		}}

		svc := &OpenAIGatewayService{httpUpstream: upstream}
		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Model:    "gpt-image-2",
			Prompt:   "draw a dog",
			Endpoint: openAIImagesGenerationsEndpoint,
			Size:     "1024x1024",
			N:        1,
		}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolResponses}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, http.StatusOK, recorder.Code)
		require.Equal(t, "application/json; charset=utf-8", recorder.Header().Get("Content-Type"))
		require.Equal(t, "ZGF0YQ==", gjson.Get(recorder.Body.String(), "data.0.b64_json").String())
		require.Equal(t, "/v1/responses", result.UpstreamEndpoint)
		require.False(t, result.Stream)
	})

	t.Run("responses upstream streaming uses downstream protocol egress", func(t *testing.T) {
		newResponsesStream := func() *http.Response {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body: io.NopCloser(strings.NewReader(
					"data:{\"type\":\"response.output_item.done\",\"item\":{\"id\":\"ig_stream\",\"type\":\"image_generation_call\",\"status\":\"completed\",\"result\":\"ZGF0YQ==\",\"output_format\":\"png\"}}\n\n" +
						"data:{\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":2}}}\n\n" +
						"data:[DONE]\n\n",
				)),
			}
		}

		t.Run("responses preserves raw response events", func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))
			svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: newResponsesStream()}}

			result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
				Downstream: OpenAIImageProtocolResponses,
				Model:      "gpt-image-2",
				Prompt:     "draw a streaming cat",
				Endpoint:   "/v1/responses",
				Stream:     true,
				N:          1,
			}, OpenAIImageRoutePlan{
				Upstream:   OpenAIImageProtocolResponses,
				Downstream: OpenAIImageProtocolResponses,
			}, "")
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Contains(t, recorder.Body.String(), "response.output_item.done")
			require.Contains(t, recorder.Body.String(), "response.completed")
			require.Contains(t, recorder.Body.String(), "data: [DONE]")
		})

		for _, test := range []struct {
			name       string
			downstream OpenAIImageProtocol
			path       string
			want       string
		}{
			{name: "images converts through formal egress", downstream: OpenAIImageProtocolImages, path: openAIImagesGenerationsEndpoint, want: "image_generation.completed"},
			{name: "chat converts through formal egress", downstream: OpenAIImageProtocolChatCompletions, path: "/v1/chat/completions", want: "chat.completion.chunk"},
		} {
			t.Run(test.name, func(t *testing.T) {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, test.path, bytes.NewReader(nil))
				svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: newResponsesStream()}}

				result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
					Downstream:     test.downstream,
					Model:          "gpt-image-2",
					Prompt:         "draw a streaming cat",
					Endpoint:       test.path,
					ResponseFormat: "b64_json",
					Stream:         true,
					N:              1,
				}, OpenAIImageRoutePlan{
					Upstream:   OpenAIImageProtocolResponses,
					Downstream: test.downstream,
				}, "")
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Contains(t, recorder.Body.String(), test.want)
				require.NotContains(t, recorder.Body.String(), "response.output_item.done")
				require.NotContains(t, recorder.Body.String(), "response.completed")
				require.Contains(t, recorder.Body.String(), "data: [DONE]")
			})
		}
	})

	t.Run("images upstream proxy pool 429 remains retryable on same account", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		body := &trackingReadCloser{Reader: strings.NewReader(`{"error":{"type":"rate_limit_exceeded","message":"proxy member rate limited"}}`)}
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_images_proxy_pool_429"},
			},
			Body: body,
		}}
		resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
			{ID: 71, ProxyID: 7, NormalizedURL: "socks5://pool.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
		}})
		svc := &OpenAIGatewayService{httpUpstream: upstream, proxyResolver: resolver}
		account := testOpenAIImageImagesAPIKeyAccount(nil)
		account.Proxy = &Proxy{
			ID:                    7,
			Protocol:              ProxyProtocolPool,
			PoolSwitchOnStatus:    true,
			PoolSwitchStatusCodes: []int{http.StatusTooManyRequests},
		}

		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, account, &OpenAIImageTask{
			Downstream: OpenAIImageProtocolImages,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolImages}, "")

		require.Nil(t, result)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
		require.True(t, failoverErr.RetryableOnSameAccount)
		require.Contains(t, string(failoverErr.ResponseBody), "proxy member rate limited")
		var upstreamErr *OpenAIImagesUpstreamError
		require.ErrorAs(t, err, &upstreamErr)
		require.Equal(t, "req_images_proxy_pool_429", upstreamErr.UpstreamRequestID)
		require.Equal(t, "socks5://pool.example:1080", upstream.lastProxyURL)
		require.True(t, body.closed)
		require.False(t, c.Writer.Written())
	})

	t.Run("images upstream writes responses egress", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_images_route"},
			},
			Body: io.NopCloser(strings.NewReader(`{"created":1710000000,"data":[{"b64_json":"aGVsbG8=","revised_prompt":"draw a cat","output_format":"webp"}],"usage":{"input_tokens":11,"output_tokens":22,"output_tokens_details":{"image_tokens":7}}}`)),
		}}

		svc := &OpenAIGatewayService{httpUpstream: upstream}
		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolResponses,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, http.StatusOK, recorder.Code)
		require.Equal(t, "application/json; charset=utf-8", recorder.Header().Get("Content-Type"))
		require.Equal(t, "aGVsbG8=", gjson.Get(recorder.Body.String(), "output.0.result").String())
		require.Equal(t, openAIImagesGenerationsEndpoint, result.UpstreamEndpoint)
		require.False(t, result.Stream)
	})

	t.Run("images upstream remote url to responses url writes response", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_images_url_route"},
			},
			Body: io.NopCloser(strings.NewReader(`{"created":1710000000,"data":[{"url":"https://files.example.com/generated.png","revised_prompt":"draw a cat"}],"usage":{"input_tokens":11,"output_tokens":22,"output_tokens_details":{"image_tokens":7}}}`)),
		}}

		svc := &OpenAIGatewayService{httpUpstream: upstream}
		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "url",
			N:              1,
		}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, "req_images_url_route", result.RequestID)
		require.Equal(t, openAIImagesGenerationsEndpoint, result.UpstreamEndpoint)
		require.Equal(t, 1, result.ImageCount)
		require.Equal(t, OpenAIUsage{InputTokens: 11, OutputTokens: 22, TextInputTokens: 11, TextOutputTokens: 15, ImageOutputTokens: 7}, result.Usage)
		require.Equal(t, "https://files.example.com/generated.png", gjson.Get(recorder.Body.String(), "output.0.url").String())
		require.False(t, gjson.Get(recorder.Body.String(), "output.0.result").Exists())
	})

	t.Run("chat completions materializer runs before egress writes response", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_chat_materialize"},
			},
			Body: io.NopCloser(strings.NewReader(`{"id":"resp_chat","object":"response","model":"gpt-image-2","output":[{"type":"image_generation_call","result":"ZGF0YQ==","output_format":"png"}]}`)),
		}}
		materializer := &openAIChatImageMaterializerStub{publicURL: "https://cdn.example.com/materialized.png"}
		svc := &OpenAIGatewayService{httpUpstream: upstream}
		svc.SetOpenAIChatImageObjectStorageService(materializer.storageService())

		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolChatCompletions,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}, OpenAIImageRoutePlan{
			Upstream:   OpenAIImageProtocolResponses,
			Downstream: OpenAIImageProtocolChatCompletions,
		}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, 1, materializer.calls)
		require.Equal(t, http.StatusOK, recorder.Code)
		require.Contains(t, recorder.Body.String(), "https://cdn.example.com/materialized.png")
	})

	t.Run("images response_format url materializer runs before egress writes response", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_images_url_materialize"},
			},
			Body: io.NopCloser(strings.NewReader(`{"id":"resp_images_url","object":"response","model":"gpt-image-2","output":[{"type":"image_generation_call","result":"ZGF0YQ==","output_format":"png"}]}`)),
		}}
		materializer := &openAIChatImageMaterializerStub{publicURL: "https://cdn.example.com/images-url.png"}
		svc := &OpenAIGatewayService{httpUpstream: upstream}
		svc.SetOpenAIChatImageObjectStorageService(materializer.storageService())

		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "url",
			N:              1,
		}, OpenAIImageRoutePlan{
			Upstream:   OpenAIImageProtocolResponses,
			Downstream: OpenAIImageProtocolImages,
		}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, 1, materializer.calls)
		require.Equal(t, http.StatusOK, recorder.Code)
		require.Equal(t, "https://cdn.example.com/images-url.png", gjson.Get(recorder.Body.String(), "data.0.url").String())
	})

	t.Run("responses response_format url materializer runs before egress writes response", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_responses_url_materialize"},
			},
			Body: io.NopCloser(strings.NewReader(`{"created":1710000000,"data":[{"b64_json":"aGVsbG8=","revised_prompt":"draw a cat","output_format":"png"}],"usage":{"input_tokens":11,"output_tokens":22,"output_tokens_details":{"image_tokens":7}}}`)),
		}}
		materializer := &openAIChatImageMaterializerStub{publicURL: "https://cdn.example.com/responses-url.png"}
		svc := &OpenAIGatewayService{httpUpstream: upstream}
		svc.SetOpenAIChatImageObjectStorageService(materializer.storageService())

		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "url",
			N:              1,
		}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, 1, materializer.calls)
		require.Equal(t, http.StatusOK, recorder.Code)
		require.Equal(t, "https://cdn.example.com/responses-url.png", gjson.Get(recorder.Body.String(), "output.0.url").String())
		require.False(t, gjson.Get(recorder.Body.String(), "output.0.result").Exists())
	})

	t.Run("responses url accepts upstream remote url without base64 error", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_responses_remote_url"},
			},
			Body: io.NopCloser(strings.NewReader(`{"created":1710000000,"data":[{"url":"https://files.example.com/generated.png","revised_prompt":"draw a cat"}],"usage":{"input_tokens":11,"output_tokens":22,"output_tokens_details":{"image_tokens":7}}}`)),
		}}
		svc := &OpenAIGatewayService{httpUpstream: upstream}

		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageImagesAPIKeyAccount(nil), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolResponses,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "url",
			N:              1,
		}, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolResponses}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, "https://files.example.com/generated.png", gjson.Get(recorder.Body.String(), "output.0.url").String())
	})

	t.Run("images b64 response format does not run materializer", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_images_b64_no_materialize"},
			},
			Body: io.NopCloser(strings.NewReader(`{"id":"resp_images_b64","object":"response","model":"gpt-image-2","output":[{"type":"image_generation_call","result":"ZGF0YQ==","output_format":"png"}]}`)),
		}}
		materializer := &openAIChatImageMaterializerStub{}
		svc := &OpenAIGatewayService{httpUpstream: upstream}
		svc.SetOpenAIChatImageObjectStorageService(materializer.storageService())

		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream:     OpenAIImageProtocolImages,
			Model:          "gpt-image-2",
			Prompt:         "draw a cat",
			Endpoint:       openAIImagesGenerationsEndpoint,
			ResponseFormat: "b64_json",
			N:              1,
		}, OpenAIImageRoutePlan{
			Upstream:   OpenAIImageProtocolResponses,
			Downstream: OpenAIImageProtocolImages,
		}, "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Zero(t, materializer.calls)
		require.Equal(t, "ZGF0YQ==", gjson.Get(recorder.Body.String(), "data.0.b64_json").String())
	})

	t.Run("materializer error returns billing result without writing response", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"X-Request-Id": []string{"req_chat_materialize_fail"},
			},
			Body: io.NopCloser(strings.NewReader(`{"id":"resp_chat","object":"response","model":"gpt-image-2","usage":{"input_tokens":3,"output_tokens":4},"output":[{"type":"image_generation_call","result":"ZGF0YQ==","output_format":"png"}]}`)),
		}}
		materializer := &openAIChatImageMaterializerStub{err: fmt.Errorf("materialize failed")}
		svc := &OpenAIGatewayService{httpUpstream: upstream}
		svc.SetOpenAIChatImageObjectStorageService(materializer.storageService())

		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolChatCompletions,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}, OpenAIImageRoutePlan{
			Upstream:   OpenAIImageProtocolResponses,
			Downstream: OpenAIImageProtocolChatCompletions,
		}, "")
		require.ErrorContains(t, err, "materialize failed")
		require.NotNil(t, result)
		require.Equal(t, "req_chat_materialize_fail", result.RequestID)
		require.Equal(t, 1, result.ImageCount)
		require.Equal(t, 1, materializer.calls)
		require.Empty(t, recorder.Body.String())
		require.Empty(t, recorder.Header().Get("Content-Type"))
	})

	t.Run("unsupported downstream backend returns error and does not write body", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(nil))

		upstream := &httpUpstreamRecorder{err: fmt.Errorf("upstream should not be used")}
		svc := &OpenAIGatewayService{httpUpstream: upstream}
		result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageResponsesAPIKeyAccount(), &OpenAIImageTask{
			Downstream: OpenAIImageProtocolBackend,
			Model:      "gpt-image-2",
			Prompt:     "draw a cat",
			Endpoint:   openAIImagesGenerationsEndpoint,
			N:          1,
		}, OpenAIImageRoutePlan{
			Upstream:   OpenAIImageProtocolResponses,
			Downstream: OpenAIImageProtocolBackend,
		}, "")
		require.Nil(t, result)
		require.ErrorContains(t, err, "unsupported openai image downstream")
		require.Empty(t, recorder.Body.String())
		require.Nil(t, upstream.lastReq)
	})
}

type openAIChatImageMaterializerStub struct {
	calls     int
	err       error
	publicURL string
}

func (s *openAIChatImageMaterializerStub) storageService() *OpenAIChatImageObjectStorageService {
	return NewOpenAIChatImageObjectStorageService(
		openAIChatImageMaterializerSettingRepo{},
		nil,
		func(context.Context, *S3CompatibleConfig) (ObjectStore, error) {
			return openAIChatImageMaterializerObjectStore{stub: s}, nil
		},
	)
}

type openAIChatImageMaterializerSettingRepo struct{}

func (openAIChatImageMaterializerSettingRepo) Get(context.Context, string) (*Setting, error) {
	return nil, ErrSettingNotFound
}

func (openAIChatImageMaterializerSettingRepo) GetValue(context.Context, string) (string, error) {
	return `{"enabled":true,"bucket":"chat-images","access_key_id":"AKID","secret_access_key":"SECRET","url_strategy":"presigned_url","presign_ttl_seconds":86400,"upload_timeout_seconds":5}`, nil
}

func (openAIChatImageMaterializerSettingRepo) Set(context.Context, string, string) error {
	return nil
}

func (openAIChatImageMaterializerSettingRepo) GetMultiple(context.Context, []string) (map[string]string, error) {
	return nil, nil
}

func (openAIChatImageMaterializerSettingRepo) SetMultiple(context.Context, map[string]string) error {
	return nil
}

func (openAIChatImageMaterializerSettingRepo) GetAll(context.Context) (map[string]string, error) {
	return nil, nil
}

func (openAIChatImageMaterializerSettingRepo) Delete(context.Context, string) error {
	return nil
}

type openAIChatImageMaterializerObjectStore struct {
	stub *openAIChatImageMaterializerStub
}

func (s openAIChatImageMaterializerObjectStore) Upload(_ context.Context, _ string, body io.Reader, _ string) (int64, error) {
	s.stub.calls++
	data, readErr := io.ReadAll(body)
	if readErr != nil {
		return 0, readErr
	}
	if s.stub.err != nil {
		return 0, s.stub.err
	}
	return int64(len(data)), nil
}

func (s openAIChatImageMaterializerObjectStore) Download(context.Context, string) (io.ReadCloser, error) {
	return nil, fmt.Errorf("unexpected download call")
}

func (s openAIChatImageMaterializerObjectStore) Delete(context.Context, string) error {
	return nil
}

func (s openAIChatImageMaterializerObjectStore) PresignURL(context.Context, string, time.Duration) (string, error) {
	if s.stub.publicURL != "" {
		return s.stub.publicURL, nil
	}
	return "https://cdn.example.com/materialized.png", nil
}

func (s openAIChatImageMaterializerObjectStore) HeadBucket(context.Context) error {
	return nil
}
