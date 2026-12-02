//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// issue #6171：v0.1.181 起，/v1/images/generations 只要上游"回文字没回图"，账号就被
// 写 30 分钟 openai:image_generation 模型级冷却。该判据是**请求级**的（这个 prompt
// 这一轮模型选择了说话），却被当成**账号级**能力失效；又因为同一个错误被判为
// 可重试（502）并驱动 failover，一次闲聊回复会沿着号池逐个把账号冷却掉。

// countingModelRateLimitRepo 记录 SetModelRateLimit 调用，用于断言"没写账号状态"。
type countingModelRateLimitRepo struct {
	accountRepoStub
	calls  int
	scopes []string
}

func (r *countingModelRateLimitRepo) SetModelRateLimit(_ context.Context, _ int64, scope string, _ time.Time, _ ...string) error {
	r.calls++
	r.scopes = append(r.scopes, scope)
	return nil
}

func newImagesCooldownContext(t *testing.T) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	return c, rec
}

func imagesCooldownAccount() *Account {
	return &Account{ID: 77, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Name: "img-oauth"}
}

func TestOpenAIImagesHTTPErrorCodePresentation(t *testing.T) {
	for _, tc := range []struct {
		name, body, wantCode, trustedCode string
	}{
		{"flat moderation", `{"code":"moderation_blocked","message":"blocked"}`, "moderation_blocked", ""},
		{"numeric flat", `{"code":400,"message":"blocked"}`, "400", ""},
		{"trimmed flat", `{"code":" moderation_blocked ","message":"blocked"}`, "moderation_blocked", ""},
		{"nested wins", `{"error":{"code":"nested","message":"blocked"},"code":"flat"}`, "nested", "nested"},
		{"detail wins", `{"error":{"message":"blocked"},"detail":{"code":"nested"},"code":"flat"}`, "nested", "nested"},
		{"embedded wins", `{"error":{"message":"{\"error\":{\"code\":\"nested\",\"message\":\"blocked\"}}"},"code":"flat"}`, "nested", "nested"},
		{"object omitted", `{"code":{"private":"diagnostic"},"message":"blocked"}`, "", ""},
		{"array omitted", `{"code":["private"],"message":"blocked"}`, "", ""},
		{"boolean omitted", `{"code":true,"message":"blocked"}`, "", ""},
		{"null omitted", `{"code":null,"message":"blocked"}`, "", ""},
		{"flat unavailable is display only", `{"code":"image_generation_unavailable","message":"blocked"}`, "image_generation_unavailable", ""},
		{"flat server error is display only", `{"code":"server_error","message":"blocked"}`, "server_error", ""},
		{"flat revoked is display only", `{"code":"token_revoked","message":"blocked"}`, "token_revoked", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, recorder := newImagesCooldownContext(t)
			upstreamErr := openAIImagesUpstreamErrorFromHTTP(http.StatusBadRequest, http.Header{"X-Request-Id": {"req_http_error"}}, []byte(tc.body))
			require.Equal(t, tc.trustedCode, upstreamErr.Code, "HTTP presentation must not change policy classification")
			require.Equal(t, "req_http_error", upstreamErr.UpstreamRequestID)
			require.True(t, writeOpenAIImagesUpstreamErrorResponse(c, upstreamErr))
			require.Equal(t, http.StatusBadRequest, recorder.Code)
			wantError := `{"error":{"type":"invalid_request_error","message":"blocked"}}`
			if tc.wantCode != "" {
				wantError = fmt.Sprintf(`{"error":{"type":"invalid_request_error","message":"blocked","code":%q}}`, tc.wantCode)
			}
			require.JSONEq(t, wantError, recorder.Body.String())
			streamError := string(buildOpenAIImagesStreamErrorBodyFromUpstream(upstreamErr))
			if tc.wantCode != "" {
				require.Contains(t, streamError, fmt.Sprintf(`"code":%q`, tc.wantCode))
			} else {
				require.NotContains(t, streamError, `"code"`)
			}
			if tc.trustedCode == "" {
				require.NotContains(t, string(openAIImagesUpstreamErrorBody(upstreamErr)), `"code"`, "display-only codes must not be promoted into structured failover bodies")
			}
			require.NotContains(t, recorder.Body.String(), "private")
		})
	}
}

func TestOpenAIImagesHTTPFlatCodeDoesNotCoolAccount(t *testing.T) {
	for _, code := range []string{"image_generation_unavailable", "server_error", "token_revoked"} {
		t.Run(code, func(t *testing.T) {
			body := []byte(fmt.Sprintf(`{"code":%q,"message":"blocked"}`, code))
			upstreamErr := openAIImagesUpstreamErrorFromHTTP(http.StatusBadRequest, nil, body)
			repo := &countingModelRateLimitRepo{}
			svc := &OpenAIGatewayService{accountRepo: repo}
			failover := svc.newOpenAIImagesUpstreamFailoverError(context.Background(), imagesCooldownAccount(), http.StatusBadRequest, nil, body, "gpt-image-2", false, upstreamErr)
			require.NotNil(t, failover)
			require.Zero(t, repo.calls, "display-only top-level code must not write tool cooldown")
			require.False(t, failover.IsCredentialFailure())
			require.False(t, IsOpenAIImagesRetryableUpstreamError(upstreamErr))
			require.Empty(t, extractUpstreamErrorCode(body), "shared account policy must still ignore flat codes")
		})
	}
}

func TestImageRepairStructuredSSECooldown(t *testing.T) {
	for _, message := range []string{"image generation tool is not available for this account", "Image generation temporarily unavailable"} {
		for _, synthesized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/synthesized=%v", message, synthesized), func(t *testing.T) {
				c, _ := newImagesCooldownContext(t)
				repo := &countingModelRateLimitRepo{}
				svc := &OpenAIGatewayService{accountRepo: repo}
				upstreamErr := openAIImagesUpstreamErrorFromSSEPayload([]byte(fmt.Sprintf(`{"type":"response.failed","response":{"error":{"type":"upstream_error","code":"image_generation_unavailable","message":%q}}}`, message)))
				require.NotNil(t, upstreamErr)
				upstreamErr.SynthesizedFromModelText = synthesized
				failover := svc.openAIImagesSSEUpstreamFailoverError(context.Background(), c, imagesCooldownAccount(), &http.Response{StatusCode: 200, Header: http.Header{}}, "https://upstream.example/responses", "gpt-image-2", upstreamErr, true)
				require.NotNil(t, failover)
				require.Equal(t, 502, failover.StatusCode)
				want := 1
				if synthesized {
					want = 0
				}
				require.Equal(t, want, repo.calls)
			})
		}
	}
}

func TestImageRepairResponsesToolUsage(t *testing.T) {
	t.Run("source_presence", func(t *testing.T) {
		usage := OpenAIUsage{InputTokens: 2528, OutputTokens: 141, TextInputTokens: 2528}
		presence := openAIImageUsagePresence{input: true, output: true, textInput: true, imageInput: true, imageOutput: true}
		(&OpenAIGatewayService{}).parseImageUsageSnapshot([]byte(`{"type":"response.completed","response":{"tool_usage":{"image_gen":{"input_tokens":102,"output_tokens":2058,"output_tokens_details":{"image_tokens":2058}}}}}`), &usage, &presence)
		require.Equal(t, 102, usage.InputTokens)
		require.Equal(t, 2058, usage.OutputTokens)
		require.Equal(t, openAIImageUsagePresence{input: true, output: true, imageOutput: true}, presence)
	})
	for _, stream := range []bool{false, true} {
		for _, tool := range []string{
			`{"input_tokens":102,"output_tokens":2058,"input_tokens_details":{"text_tokens":82,"image_tokens":20},"output_tokens_details":{"image_tokens":2058}}`,
			`{"input_tokens":0,"output_tokens":0,"input_tokens_details":{"text_tokens":0,"image_tokens":0},"output_tokens_details":{"image_tokens":0}}`,
			`{"input_tokens":102,"output_tokens":2,"output_tokens_details":{"image_tokens":2058}}`,
		} {
			t.Run(fmt.Sprintf("stream=%v/%s", stream, tool), func(t *testing.T) {
				controller := `{"input_tokens":2528,"output_tokens":141,"input_tokens_details":{"text_tokens":2528,"image_tokens":0},"output_tokens_details":{"image_tokens":0}}`
				body := "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"image_generation_call\",\"result\":\"aGVsbG8=\"}],\"usage\":" + controller + ",\"tool_usage\":{\"image_gen\":" + tool + "}}}\n\n"
				svc := &OpenAIGatewayService{httpUpstream: &httpUpstreamRecorder{resp: codexImageTestResponse(200, body, "text/event-stream")}}
				c, _ := newImagesCooldownContext(t)
				task := &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint, Stream: stream}
				result, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), task, OpenAIImageRoutePlan{Downstream: task.Downstream, Upstream: OpenAIImageProtocolResponses}, "")
				require.NoError(t, err)
				want := []int{102, 2058, 82, 20, 2058}
				if strings.Contains(tool, `"input_tokens":0`) {
					want = []int{0, 0, 0, 0, 0}
				}
				if strings.Contains(tool, `"output_tokens":2,`) {
					want = []int{2528, 141, 2528, 0, 0}
				}
				u := result.Usage
				require.Equal(t, want, []int{u.InputTokens, u.OutputTokens, u.TextInputTokens, u.ImageInputTokens, u.ImageOutputTokens})
			})
		}
	}
}

func TestImageRepairSelfBuiltCapabilityLoss(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprint(fallback), func(t *testing.T) {
			body := `{"error":{"message":"Tool choice 'image_generation' not found in 'tools' parameter.","param":"tool_choice","type":"invalid_request_error"}}`
			responses := []*http.Response{codexImageTestResponse(400, body, "application/json")}
			if fallback {
				responses = append([]*http.Response{codexImageTestResponse(404, `{}`, "application/json")}, responses...)
			}
			transport := &httpUpstreamRecorder{responses: responses}
			repo := &countingModelRateLimitRepo{}
			svc := &OpenAIGatewayService{httpUpstream: transport, accountRepo: repo, rateLimitService: &RateLimitService{accountRepo: repo}}
			c, _ := newImagesCooldownContext(t)
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", Endpoint: openAIImagesGenerationsEndpoint}
			protocol := OpenAIImageProtocolResponses
			if fallback {
				protocol = OpenAIImageProtocolImages
			}
			_, err := svc.ForwardOpenAIImageByRoute(context.Background(), c, testOpenAIImageResponsesOAuthAccount(), task, OpenAIImageRoutePlan{Downstream: task.Downstream, Upstream: protocol}, "")
			require.Error(t, err)
			var failover *UpstreamFailoverError
			require.False(t, errors.As(err, &failover))
			require.Equal(t, 1, repo.calls)
			require.True(t, isOpenAIImagesSelfBuiltRequest(transport.lastReq.Context()))
			require.False(t, isOpenAIImagesSelfBuiltRequest(c.Request.Context()))
			wantRequests := 1
			if fallback {
				wantRequests = 2
			}
			require.Len(t, transport.requests, wantRequests)
		})
	}
	t.Run("passthrough", func(t *testing.T) {
		repo := &countingModelRateLimitRepo{}
		svc := &OpenAIGatewayService{accountRepo: repo, rateLimitService: &RateLimitService{accountRepo: repo}}
		body := []byte(`{"error":{"message":"Tool choice 'image_generation' not found in 'tools' parameter.","param":"tool_choice","type":"invalid_request_error"}}`)
		svc.handleOpenAIAccountUpstreamErrorOutcomeWithImageIntent(context.Background(), imagesCooldownAccount(), 400, http.Header{}, body, knownOpenAIImageIntent(true), true, "gpt-image-2")
		require.Zero(t, repo.calls)
	})
}

type imageRepairReadStartedBody struct {
	io.ReadCloser
	started chan struct{}
	once    sync.Once
}

func (b *imageRepairReadStartedBody) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	return b.ReadCloser.Read(p)
}

func TestImageRepairCancelledSilentNative(t *testing.T) {
	testImageRepairCancelledSilentNative(t, false)
}

func testImageRepairCancelledSilentNative(t *testing.T, realWait bool) {
	t.Helper()
	previousCache, _ := gatewayForwardingCache.Load().(*cachedGatewayForwardingSettings)
	gatewayForwardingCache.Store(&cachedGatewayForwardingSettings{
		openAIImageStreamKeepaliveEnabled:  realWait,
		openAIImageStreamKeepaliveInterval: 1,
		expiresAt:                          time.Now().Add(time.Minute).UnixNano(),
	})
	gatewayForwardingSF.Forget("gateway_forwarding")
	t.Cleanup(func() {
		gatewayForwardingSF.Forget("gateway_forwarding")
		gatewayForwardingCache.Store(previousCache)
	})
	for _, drain := range []bool{false, true} {
		t.Run(fmt.Sprint(drain), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c, recorder := newImagesCooldownContext(t)
			c.Request = c.Request.WithContext(ctx)
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			svc := &OpenAIGatewayService{settingService: NewSettingService(&gatewayForwardingSettingRepoStub{}, &config.Config{}), cfg: &config.Config{Gateway: config.GatewayConfig{ImageStreamDataIntervalTimeout: 2}}}
			readStarted := make(chan struct{})
			response := &http.Response{StatusCode: 200, Header: http.Header{}, Body: reader}
			if !realWait {
				response.Body = &imageRepairReadStartedBody{ReadCloser: reader, started: readStarted}
			} else {
				cancelTimer := time.AfterFunc(50*time.Millisecond, cancel)
				defer cancelTimer.Stop()
			}
			native := &openAIImageNativeAttempt{result: &OpenAIImageResult{}}
			producerDone := make(chan struct{})
			abortProducer := make(chan struct{})
			defer func() {
				close(abortProducer)
				_ = reader.Close()
				_ = writer.Close()
				<-producerDone
			}()
			go func() {
				defer close(producerDone)
				if realWait {
					if !drain {
						return
					}
					timer := time.NewTimer(1200 * time.Millisecond)
					defer timer.Stop()
					select {
					case <-timer.C:
					case <-abortProducer:
						return
					}
				} else {
					select {
					case <-readStarted:
					case <-abortProducer:
						return
					}
					cancel()
					if !drain {
						_ = writer.CloseWithError(io.ErrUnexpectedEOF)
						return
					}
				}
				_, _ = io.WriteString(writer, "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"aGVsbG8=\",\"usage\":{\"input_tokens\":12,\"output_tokens\":34}}\n\n")
				_ = writer.Close()
			}()
			u, _, _, _, err := svc.handleOpenAIImagesStreamingResponse(response, c, time.Now(), &OpenAIImagesRequest{Model: "gpt-image-2"}, testOpenAIImageResponsesOAuthAccount(), native)
			if drain {
				require.NoError(t, err)
				require.Equal(t, 12, u.InputTokens)
				require.Equal(t, 34, u.OutputTokens)
			} else {
				require.Error(t, err)
				if realWait {
					require.ErrorContains(t, err, "image stream incomplete after timeout")
				} else {
					require.ErrorIs(t, err, io.ErrUnexpectedEOF)
				}
			}
			require.Empty(t, recorder.Body.String())
			require.True(t, native.result.ClientDisconnected)
			require.False(t, native.safeToFailover)
			require.False(t, OpenAIImageStreamErrorCommunicated(c))
		})
	}
	connectedCase := "connected_immediate_failure_allows_safe_failover"
	if realWait {
		connectedCase = "connected_heartbeat_allows_safe_failover"
	}
	t.Run(connectedCase, func(t *testing.T) {
		c, recorder := newImagesCooldownContext(t)
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		svc := &OpenAIGatewayService{settingService: NewSettingService(&gatewayForwardingSettingRepoStub{}, &config.Config{}), cfg: &config.Config{Gateway: config.GatewayConfig{ImageStreamDataIntervalTimeout: 2}}}
		native := &openAIImageNativeAttempt{result: &OpenAIImageResult{}}
		producerDone := make(chan struct{})
		defer func() {
			_ = reader.Close()
			_ = writer.Close()
			<-producerDone
		}()
		go func() {
			defer close(producerDone)
			if realWait {
				timer := time.NewTimer(1200 * time.Millisecond)
				defer timer.Stop()
				<-timer.C
			}
			_, _ = io.WriteString(writer, "data: {\"type\":\"error\",\"error\":{\"type\":\"server_error\",\"message\":\"failed\"}}\n\n")
			_ = writer.Close()
		}()
		_, _, _, _, err := svc.handleOpenAIImagesStreamingResponse(&http.Response{StatusCode: 200, Header: http.Header{}, Body: reader}, c, time.Now(), &OpenAIImagesRequest{Model: "gpt-image-2"}, testOpenAIImageResponsesOAuthAccount(), native)
		require.Error(t, err)
		if realWait {
			require.Equal(t, ":\n\n", recorder.Body.String())
		} else {
			require.Empty(t, recorder.Body.String())
		}
		require.True(t, native.safeToFailover)
		require.False(t, native.result.ClientDisconnected)
	})
}

type imageRepairCancelOnFlushWriter struct {
	gin.ResponseWriter
	cancel context.CancelFunc
}

func (w *imageRepairCancelOnFlushWriter) Flush() {
	w.ResponseWriter.Flush()
	w.cancel()
}

func TestImageRepairLegacyImageThenCancelError(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancelled=%v", cancelled), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c, recorder := newImagesCooldownContext(t)
			c.Request = c.Request.WithContext(ctx)
			if cancelled {
				c.Writer = &imageRepairCancelOnFlushWriter{ResponseWriter: c.Writer, cancel: cancel}
			}
			reader, writer := io.Pipe()
			defer reader.Close()
			drained := make(chan error, 1)
			image := "data: {\"type\":\"response.image_generation_call.completed\",\"result\":\"aGVsbG8=\"}\n"
			go func() {
				defer writer.Close()
				_, err := io.WriteString(writer, image+"\n"+
					"data: {\"type\":\"error\",\"error\":{\"type\":\"server_error\",\"message\":\"failed\"},\"usage\":{\"input_tokens\":12,\"output_tokens\":34}}\n\n")
				if err == nil {
					_, err = io.WriteString(writer, "data: [DONE]\n\n")
				}
				drained <- err
			}()
			svc := &OpenAIGatewayService{}
			usage, _, _, _, err := svc.handleOpenAIImagesStreamingResponse(
				&http.Response{StatusCode: 200, Header: http.Header{}, Body: reader},
				c, time.Now(), nil, imagesCooldownAccount())
			require.Error(t, err)
			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover)
			require.NoError(t, <-drained)
			require.Equal(t, 12, usage.InputTokens)
			require.Equal(t, 34, usage.OutputTokens)
			require.Equal(t, !cancelled, OpenAIImageStreamErrorCommunicated(c))
			if cancelled {
				require.Equal(t, image+"\n", recorder.Body.String(), "cancellation must preserve the complete image SSE frame without writing an error or terminal event")
			} else {
				require.Contains(t, recorder.Body.String(), "event: error\n")
			}
		})
	}
}

func TestImageRepairTerminalErrorAPI(t *testing.T) {
	c, _ := newImagesCooldownContext(t)
	var typed *openAIImageStreamUpstreamError
	require.True(t, errors.As(newOpenAIImageStreamUpstreamError("failed"), &typed))
	require.False(t, OpenAIImageStreamErrorCommunicated(c))
	MarkOpenAIImageStreamErrorCommunicated(c)
	require.True(t, OpenAIImageStreamErrorCommunicated(c))
}

func TestShouldCoolOpenAIImagesToolForError(t *testing.T) {
	cases := []struct {
		name string
		err  *OpenAIImagesUpstreamError
		want bool
	}{
		{
			name: "nil_error",
			err:  nil,
			want: false,
		},
		{
			// 网关从模型文字里推断出来的判据：只说明这一轮没出图。
			name: "synthesized_from_model_text",
			err: &OpenAIImagesUpstreamError{
				StatusCode:               http.StatusBadGateway,
				Code:                     "image_generation_unavailable",
				SynthesizedFromModelText: true,
			},
			want: false,
		},
		{
			// 上游自己在 error 帧里点名该状态：这才是账号级证据，保持冷却。
			name: "structured_upstream_error_frame",
			err: &OpenAIImagesUpstreamError{
				StatusCode: http.StatusBadGateway,
				Code:       "image_generation_unavailable",
			},
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, shouldCoolOpenAIImagesToolForError(tc.err))
		})
	}
}

// 主复现：文字兜底判据不得写账号级冷却。
func TestHandleOpenAIImagesOAuthResponseError_TextFallbackDoesNotCoolAccount(t *testing.T) {
	c, _ := newImagesCooldownContext(t)
	repo := &countingModelRateLimitRepo{}
	svc := &OpenAIGatewayService{accountRepo: repo}
	account := imagesCooldownAccount()

	upstreamErr := openAIImagesTextFallbackErrorForText("Here's a polished image prompt for your request.")
	require.NotNil(t, upstreamErr)
	require.Equal(t, "image_generation_unavailable", upstreamErr.Code)

	err := svc.handleOpenAIImagesOAuthResponseError(
		context.Background(), c, account, "gpt-image-2", "https://upstream.example/v1/responses",
		&http.Response{StatusCode: http.StatusOK, Header: http.Header{}},
		OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c), upstreamErr,
	)

	require.Zero(t, repo.calls, "模型闲聊不构成账号级证据，不得写 30 分钟冷却")

	// 换号行为必须原样保留：本 PR 只撤销账号状态写入，不动 failover。
	var failover *UpstreamFailoverError
	require.True(t, errors.As(err, &failover), "仍应触发换号，got %T", err)
}

// 对照不变式：上游 error 帧点名该状态时仍然冷却，否则等于把功能整个废掉。
func TestHandleOpenAIImagesOAuthResponseError_StructuredUnavailableStillCoolsAccount(t *testing.T) {
	c, _ := newImagesCooldownContext(t)
	repo := &countingModelRateLimitRepo{}
	svc := &OpenAIGatewayService{accountRepo: repo}
	account := imagesCooldownAccount()

	upstreamErr := &OpenAIImagesUpstreamError{
		StatusCode: http.StatusBadGateway,
		ErrorType:  "upstream_error",
		Code:       "image_generation_unavailable",
		Message:    "image generation tool is not available for this account",
	}

	_ = svc.handleOpenAIImagesOAuthResponseError(
		context.Background(), c, account, "gpt-image-2", "https://upstream.example/v1/responses",
		&http.Response{StatusCode: http.StatusOK, Header: http.Header{}},
		OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c), upstreamErr,
	)

	require.Equal(t, 1, repo.calls, "结构化上游证据仍须写冷却")
	require.Equal(t, []string{openAIImageGenerationRateLimitKey}, repo.scopes)
}

// 标记必须打在文字兜底的两个入口上，且不影响违规拦截分支的判定。
func TestOpenAIImagesTextFallback_MarksSynthesizedVerdicts(t *testing.T) {
	t.Run("plain_text_reply_is_synthesized", func(t *testing.T) {
		err := openAIImagesTextFallbackErrorForText("Here's a polished image prompt for your request.")
		require.NotNil(t, err)
		require.True(t, err.SynthesizedFromModelText)
		require.Equal(t, "image_generation_unavailable", err.Code)
		require.Equal(t, http.StatusBadGateway, err.StatusCode)
	})

	t.Run("body_entrypoint_is_synthesized", func(t *testing.T) {
		body := []byte("event: response.completed\n" +
			`data: {"type":"response.completed","response":{"id":"r","status":"completed",` +
			`"output":[{"type":"message","content":[{"type":"output_text","text":"I drafted a prompt for you."}]}]}}` +
			"\n\n")
		err := openAIImagesTextFallbackError(body)
		require.NotNil(t, err)
		require.True(t, err.SynthesizedFromModelText)
	})

	t.Run("content_policy_branch_unchanged", func(t *testing.T) {
		err := openAIImagesTextFallbackErrorForText("Blocked by our content policy.")
		require.NotNil(t, err)
		require.Equal(t, "content_policy_violation", err.Code)
		require.Equal(t, http.StatusBadRequest, err.StatusCode)
		// 该分支本来就不走冷却（Code 不匹配），标记与否都不改变行为；
		// 断言它没有被顺手打标，避免语义漂移。
		require.False(t, err.SynthesizedFromModelText)
	})

	t.Run("empty_text_yields_no_error", func(t *testing.T) {
		require.Nil(t, openAIImagesTextFallbackErrorForText("   "))
	})
}

// 级联的前提条件：该错误确实是可重试的，所以会带着"已写冷却"的副作用换号。
// 这条用例把前提钉死，避免以后有人把 502 改成非重试后误以为本修复多余。
func TestOpenAIImagesTextFallback_RemainsRetryableAndThusCascades(t *testing.T) {
	err := openAIImagesTextFallbackErrorForText("Here's a polished image prompt for your request.")
	require.NotNil(t, err)
	require.True(t, IsOpenAIImagesRetryableUpstreamError(err),
		"文字兜底判据是可重试的——正因如此，写账号冷却会沿号池级联")
}
