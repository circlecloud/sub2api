//go:build unit

package service

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAIExplicitImage429UpgradesIntentBeforeHeaderSelection(t *testing.T) {
	for _, intent := range []string{"unknown", "known_false_hint", "known_false_override"} {
		for _, afterOutput := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/after_output=%v", intent, afterOutput), func(t *testing.T) {
				repo := &oauth429RateLimitRepo{}
				svc := &OpenAIGatewayService{rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil)}
				account := newOpenAIImageCooldownProxyAccount(99)
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
				var override []openAIImageIntentBoundary
				if intent == "known_false_hint" {
					SetOpenAIImageIntentHint(c, false)
				} else if intent == "known_false_override" {
					SetOpenAIImageIntentHint(c, true)
					override = []openAIImageIntentBoundary{knownOpenAIImageIntent(false)}
				}
				headers := http.Header{"Retry-After": []string{"7"}}
				headers.Set("x-codex-primary-used-percent", "100")
				headers.Set("x-codex-primary-reset-after-seconds", "604800")
				headers.Set("x-codex-primary-window-minutes", "10080")
				headers.Set("x-request-id", "explicit-image-intent")
				originalHeaders := headers.Clone()
				payload := []byte(`{"type":"response.failed","response":{"error":{"status_code":429,"code":"rate_limit_exceeded","message":"Rate limit reached for gpt-image. Please try again in 1s."}}}`)
				before := time.Now()
				handled, failover := svc.handleOpenAIExplicitStreamFailure(c, account, payload, "Rate limit reached for gpt-image", headers, "gpt-image-2", afterOutput, override...)
				require.True(t, handled)
				if afterOutput {
					require.Nil(t, failover, "output must not replay")
				} else {
					require.NotNil(t, failover)
					require.Equal(t, originalHeaders, failover.ResponseHeaders)
					require.Equal(t, intent == "unknown", failover.HasPendingOpenAIImageCooldown())
					failover.FinalizePendingOpenAIImageCooldown(c.Request.Context())
					failover.FinalizePendingOpenAIImageCooldown(c.Request.Context())
				}
				if intent == "unknown" {
					require.Equal(t, 1, repo.setModelRateLimitCalls)
					require.Equal(t, openAIImageGenerationRateLimitKey, repo.lastModelRateLimitKey)
					require.WithinDuration(t, before.Add(7*time.Second), repo.lastModelRateLimitedUntil, time.Second)
				} else {
					require.Zero(t, repo.setModelRateLimitCalls, "known false must not acquire image cooldown semantics")
				}
				require.Zero(t, repo.setRateLimitedCalls, "HTTP 200 global quota must stay isolated")
				require.Equal(t, originalHeaders, headers)
			})
		}
	}
}

func TestOpenAIImageStream429KeepsRetryAfterWithoutGlobalQuota(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		for _, afterOutput := range []bool{false, true} {
			t.Run(fmt.Sprintf("explicit=%v/after_output=%v", explicit, afterOutput), func(t *testing.T) {
				repo := &oauth429RateLimitRepo{}
				svc := &OpenAIGatewayService{rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil)}
				account := newOpenAIImageCooldownProxyAccount(98)
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				headers := http.Header{"Retry-After": []string{"7"}}
				headers.Set("x-codex-primary-used-percent", "100")
				headers.Set("x-codex-primary-reset-after-seconds", "604800")
				headers.Set("x-codex-primary-window-minutes", "10080")
				payload := []byte(`{"type":"response.failed","response":{"error":{"status_code":429,"code":"rate_limit_exceeded","message":"Rate limit reached for gpt-image. Please try again in 1s."}}}`)
				accountHeaders := openAIStream429AccountHeaders(account, "gpt-image-2", headers, payload, knownOpenAIImageIntent(true))
				require.Equal(t, http.Header{"Retry-After": []string{"7"}}, accountHeaders)
				accountHeaders["Retry-After"][0] = "30"
				require.Equal(t, "7", headers.Get("Retry-After"), "image delay evidence must own its header bytes")
				before := time.Now()
				var failover *UpstreamFailoverError
				if explicit {
					handled, result := svc.handleOpenAIExplicitStreamFailure(c, account, payload, "Rate limit reached for gpt-image", headers, "gpt-image-2", afterOutput, knownOpenAIImageIntent(true))
					require.True(t, handled)
					failover = result
				} else if afterOutput {
					require.True(t, svc.finalizeOpenAIStream429AccountEffectAfterOutput(c, account, headers, payload, "Rate limit reached for gpt-image", knownOpenAIImageIntent(true), "gpt-image-2"))
				} else {
					failover = svc.newOpenAIStreamFailoverErrorWithModelAndImageIntent(c, account, false, "image-delay", payload, "Rate limit reached for gpt-image", "gpt-image-2", knownOpenAIImageIntent(true), headers)
				}
				if failover != nil {
					failover.FinalizePendingOpenAIImageCooldown(c.Request.Context())
					failover.FinalizePendingOpenAIImageCooldown(c.Request.Context())
				}
				require.Equal(t, 1, repo.setModelRateLimitCalls)
				require.WithinDuration(t, before.Add(7*time.Second), repo.lastModelRateLimitedUntil, time.Second)
				require.Zero(t, repo.setRateLimitedCalls)
			})
		}
	}
}

func TestOpenAIImageIntentStream429UsesActualModelAndSemanticHeaders(t *testing.T) {
	for _, path := range []string{"constructor", "responses", "passthrough", "chat", "raw_chat"} {
		for _, model := range []string{"gpt-5.3-codex", "gpt-5.3-codex-spark"} {
			t.Run(fmt.Sprintf("%s/%s", path, model), func(t *testing.T) {
				repo := &oauth429RateLimitRepo{}
				rateLimits := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
				svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}, rateLimitService: rateLimits}
				rateLimits.SetAccountRuntimeBlocker(svc)
				account := &Account{ID: 94, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
				headers := http.Header{"Content-Type": []string{"text/event-stream"}}
				headers.Set("x-codex-primary-used-percent", "100")
				headers.Set("x-codex-primary-reset-after-seconds", "604800")
				headers.Set("x-codex-primary-window-minutes", "10080")
				headers.Set("x-request-id", "image-semantic-429")
				originalHeaders := headers.Clone()
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				payload := []byte(`{"type":"response.failed","response":{"model":"public-alias","status":"failed","error":{"code":"rate_limit_exceeded","type":"rate_limit_error","message":"quota exhausted"}}}`)
				if path == "constructor" {
					failover := svc.newOpenAIStreamFailoverErrorWithModelAndImageIntent(c, account, false, "image-semantic-429", payload, "quota exhausted", model, knownOpenAIImageIntent(false), headers)
					require.NotNil(t, failover)
					require.Equal(t, "image-semantic-429", failover.ResponseHeaders.Get("x-request-id"))
				} else {
					stream := "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_quota\"}}\n\n" +
						"data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello-quota\",\"output_index\":0,\"content_index\":0}\n\n"
					if path == "raw_chat" {
						stream = "data: {\"id\":\"chat_quota\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello-quota\"}}]}\n\n"
					}
					stream += "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"rate_limit_exceeded\",\"message\":\"quota exhausted\"}}\n\n"
					stream += "event: response.failed\ndata: " + string(payload) + "\n\n"
					resp := &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(strings.NewReader(stream))}
					var forwardErr error
					switch path {
					case "responses":
						_, forwardErr = svc.handleStreamingResponseWithReasoning(c.Request.Context(), resp, c, account, time.Now(), "client-model", model, "", false)
					case "passthrough":
						_, forwardErr = svc.handleStreamingResponsePassthrough(c.Request.Context(), resp, c, account, time.Now(), "client-model", model, false)
					case "chat":
						_, forwardErr = svc.handleChatStreamingResponse(c.Request.Context(), resp, c, account, "client-model", model, model, time.Now(), 0, false)
					case "raw_chat":
						_, forwardErr = svc.streamRawChatCompletions(c.Request.Context(), c, resp, account, "client-model", model, model, nil, nil, time.Now(), 0, knownOpenAIImageIntent(false))
					}
					require.Error(t, forwardErr)
					var failover *UpstreamFailoverError
					require.False(t, errors.As(forwardErr, &failover), "quota errors after content must not replay")
				}
				require.Equal(t, originalHeaders, headers)
				require.Zero(t, repo.setRateLimitedCalls, "outer HTTP 200 headers must not create a global block")
				require.False(t, svc.isOpenAIAccountRuntimeBlocked(account))
				if model == "gpt-5.3-codex-spark" {
					require.Equal(t, 1, repo.setModelRateLimitCalls, "paired error/failed frames must apply Spark quota once")
					require.Equal(t, model, repo.lastModelRateLimitKey)
					require.Greater(t, time.Until(repo.lastModelRateLimitedUntil), 6*24*time.Hour)
				} else {
					require.Zero(t, repo.setModelRateLimitCalls)
				}
			})
		}
	}
}

func TestOpenAIImageStream429DiscardsOuterQuotaSnapshot(t *testing.T) {
	for _, afterOutput := range []bool{false, true} {
		t.Run(fmt.Sprint(afterOutput), func(t *testing.T) {
			repo := &oauth429RateLimitRepo{}
			svc := &OpenAIGatewayService{rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil)}
			account := &Account{ID: 96, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			headers := http.Header{}
			headers.Set("x-codex-primary-used-percent", "100")
			headers.Set("x-codex-primary-reset-after-seconds", "604800")
			headers.Set("x-codex-primary-window-minutes", "10080")
			payload := []byte(`{"type":"response.failed","response":{"error":{"code":"rate_limit_exceeded","message":"Rate limit reached for gpt-image"}}}`)
			before := time.Now()
			if afterOutput {
				require.True(t, svc.finalizeOpenAIStream429AccountEffectAfterOutput(c, account, headers, payload, "Rate limit reached for gpt-image", knownOpenAIImageIntent(true), "gpt-image-2"))
			} else {
				failover := svc.newOpenAIStreamFailoverErrorWithModelAndImageIntent(c, account, false, "image-429", payload, "Rate limit reached for gpt-image", "gpt-image-2", knownOpenAIImageIntent(true), headers)
				failover.FinalizePendingOpenAIImageCooldown(c.Request.Context())
				failover.FinalizePendingOpenAIImageCooldown(c.Request.Context())
			}
			require.Equal(t, 1, repo.setModelRateLimitCalls)
			require.Equal(t, openAIImageGenerationRateLimitKey, repo.lastModelRateLimitKey)
			require.WithinDuration(t, before.Add(openAIImageRateLimitDefaultCooldown), repo.lastModelRateLimitedUntil, time.Second)
			require.Zero(t, repo.setRateLimitedCalls)
			require.Equal(t, "604800", headers.Get("x-codex-primary-reset-after-seconds"))
		})
	}
}
