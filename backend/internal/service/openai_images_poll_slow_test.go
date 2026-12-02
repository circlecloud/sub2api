//go:build slow

package service

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

func TestSlowOpenAIGatewayServiceForwardOpenAIImagesOAuthBackend_LoginPoll429RetriesWithoutRateLimit(t *testing.T) {
	testOpenAIImagesOAuthBackendLoginPoll429(t, true)
}

func TestSlowOpenAIGatewayServiceForwardOpenAIImagesOAuthBackend_Poll429FailureSkipsGenericRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"gpt-image-2","prompt":"draw a cat"}`)
	httpReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httpReq

	repo := &openAIImageLoginPollRateLimitRepoStub{}
	svc := &OpenAIGatewayService{
		accountRepo:      repo,
		rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil),
		settingService:   NewSettingService(newOpenAIImageBackendConfigRepoStub(map[string]string{SettingKeyOpenAIImageBackendConfig: `{"prompt_max_length":1024,"poll_timeout_seconds":30,"poll_min_interval_seconds":1}`}), &config.Config{}),
	}
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)

	var pollCalls atomic.Int32
	client := newOpenAIImageTestReqClient(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case "https://chatgpt.com/backend-api/conversation/init":
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{}`)), nil
		case openAIChatGPTConversationPrepareURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, nil, []byte(`{"conduit_token":"conduit-token"}`)), nil
		case openAIChatGPTConversationURL:
			return newOpenAIImageTestHTTPResponse(req, http.StatusOK, http.Header{"Content-Type": []string{"text/event-stream"}}, []byte("data: {\"v\":{\"conversation_id\":\"conv_poll_429_fail\"}}\n\n"+"data: [DONE]\n\n")), nil
		case "https://chatgpt.com/backend-api/conversation/conv_poll_429_fail":
			pollCalls.Add(1)
			return newOpenAIImageTestHTTPResponse(req, http.StatusTooManyRequests, http.Header{"Retry-After": []string{"0"}, "X-Request-Id": []string{"req-poll-429-fail"}}, []byte(`{"detail":"conversation document not ready"}`)), nil
		default:
			t.Fatalf("unexpected backend request: %s %s", req.Method, req.URL.String())
			return nil, fmt.Errorf("unexpected request")
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) { return client, nil })

	account := &Account{
		ID:          105,
		Name:        "web-poll-429-fail",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Credentials: map[string]any{"access_token": "token-123"},
		Extra:       map[string]any{"openai_device_id": "device-123", "openai_session_id": "session-123"},
	}

	_, err = svc.forwardOpenAIImagesOAuthBackend(context.Background(), c, account, parsed, "")
	require.Error(t, err)
	require.GreaterOrEqual(t, pollCalls.Load(), int32(1))
	require.Equal(t, int32(0), repo.rateLimitCalls.Load())
	// Only the request-start login image cooldown is written; poll 429 adds no generic limits.
	require.Equal(t, int32(1), repo.modelRateLimitCalls.Load())
	require.Equal(t, int32(0), repo.sessionWindowCalls.Load())
}
