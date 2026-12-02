package handler

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const chatImageSlotForcedBody = `{"model":"gpt-5.4","messages":[{"role":"user","content":"draw a cat"}],"tools":[{"type":"image_generation"}],"tool_choice":{"type":"image_generation"},"stream":false}`

func newChatImageSlotTestHandler(t *testing.T, upstream *openAIHandlerHTTPUpstreamStub) (*OpenAIGatewayHandler, *imageConcurrencyLimiter, int64) {
	t.Helper()
	const groupID int64 = 77310
	account := service.Account{
		ID: 77311, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID},
		Extra:       map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions)},
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://upstream.test"},
	}
	cfg := &config.Config{}
	cfg.Gateway.ImageConcurrency.Enabled = true
	cfg.Gateway.ImageConcurrency.MaxConcurrentRequests = 1
	cfg.Gateway.ImageConcurrency.OverflowMode = config.ImageConcurrencyOverflowModeReject
	h := newOpenAIHandlerForEndpointCapabilityTestWithOptionalDeps(t, []service.Account{account}, cfg, upstream, nil)
	limiter := &imageConcurrencyLimiter{}
	h.imageLimiter = limiter
	return h, limiter, groupID
}

func chatImageSlotOKResponder(t *testing.T, onRequest func()) *openAIHandlerHTTPUpstreamStub {
	return &openAIHandlerHTTPUpstreamStub{responder: func(req *http.Request, _ int64) (*http.Response, error) {
		_, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		if onRequest != nil {
			onRequest()
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"id":"chat-test","object":"chat.completion","model":"gpt-5.4","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)), Request: req}, nil
	}}
}

func imageLimiterActive(l *imageConcurrencyLimiter) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.active
}

func TestOpenAIChatCompletions_ForcedImageToolHoldsImageSlotAndReleases(t *testing.T) {
	gin.SetMode(gin.TestMode)
	activeDuringForward := -1
	var limiter *imageConcurrencyLimiter
	upstream := chatImageSlotOKResponder(t, func() { activeDuringForward = imageLimiterActive(limiter) })
	h, l, groupID := newChatImageSlotTestHandler(t, upstream)
	limiter = l

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/chat/completions", chatImageSlotForcedBody)
	h.ChatCompletions(c)

	require.NotEmpty(t, upstream.requests, "body=%s", w.Body.String())
	require.Equal(t, 1, activeDuringForward, "forced image tool must hold the image slot while forwarding")
	require.Equal(t, 0, imageLimiterActive(limiter), "image slot must be released when the request ends")
	release, acquired := limiter.TryAcquire(true, 1)
	require.True(t, acquired)
	release()
}

func TestOpenAIChatCompletions_ForcedImageToolRejectedWhenImageSlotFull(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := chatImageSlotOKResponder(t, nil)
	h, limiter, groupID := newChatImageSlotTestHandler(t, upstream)
	held, acquired := limiter.Acquire(context.Background(), true, 1, false, 0, 0)
	require.True(t, acquired)
	defer held()

	w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/chat/completions", chatImageSlotForcedBody)
	h.ChatCompletions(c)

	require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
	require.Equal(t, "rate_limit_error", gjson.GetBytes(w.Body.Bytes(), "error.type").String())
	require.Contains(t, w.Body.String(), "Image generation concurrency limit exceeded")
	require.Empty(t, upstream.requests, "rejected request must not reach upstream")
	require.Equal(t, 1, imageLimiterActive(limiter), "rejection must not release the slot held by another request")
}

func TestOpenAIChatCompletions_NonForcedRequestsSkipImageSlot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct{ name, body string }{
		{"text_only", `{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}],"stream":false}`},
		{"optional_image_tool", `{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}],"tools":[{"type":"image_generation"}],"stream":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := chatImageSlotOKResponder(t, nil)
			h, limiter, groupID := newChatImageSlotTestHandler(t, upstream)
			held, acquired := limiter.Acquire(context.Background(), true, 1, false, 0, 0)
			require.True(t, acquired)
			defer held()

			w, c := newOpenAIImagesHandlerTestContext(groupID, "/v1/chat/completions", tc.body)
			h.ChatCompletions(c)

			require.NotEqual(t, http.StatusTooManyRequests, w.Code, w.Body.String())
			require.NotContains(t, w.Body.String(), "Image generation concurrency limit exceeded")
			require.NotEmpty(t, upstream.requests, "body=%s", w.Body.String())
		})
	}
}
