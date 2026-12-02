//go:build unit

package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAIMessagesExplicitRulePreservesActualResponseBoundary(t *testing.T) {
	for _, mode := range []string{"json", "ide", "content"} {
		t.Run(mode, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			if mode != "json" {
				c.Header("Content-Type", "text/event-stream")
				prefix := "data: partial\n\n"
				if mode == "ide" {
					prefix = "event: quotaBalanceEvent\ndata: {}\n\n"
				}
				written, err := c.Writer.Write([]byte(prefix))
				require.NoError(t, err)
				if mode == "ide" {
					RecordOpenAIIDEStreamEventBytes(c, written)
				}
				c.Writer.Flush()
			}
			bindPassthroughRule(c, PlatformOpenAI, []string{"explicit-rule-boundary"}, http.StatusTeapot)
			payload := "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"status_code\":400,\"message\":\"explicit-rule-boundary\"}}}\n\n"
			err := runCompatExplicitFailureTest(t, &OpenAIGatewayService{}, c, &Account{ID: 97, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, "messages", payload)
			require.Error(t, err)
			require.Contains(t, rec.Body.String(), "explicit-rule-boundary")
			if mode == "json" {
				require.Equal(t, http.StatusTeapot, rec.Code)
				require.Contains(t, rec.Header().Get("Content-Type"), "application/json")
			} else {
				require.Equal(t, http.StatusOK, rec.Code)
				require.Contains(t, rec.Body.String(), "event: error\ndata:")
			}
		})
	}
}

func TestOpenAIExplicitFailurePreservesExhaustedFrameRule(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			svc := &OpenAIGatewayService{}
			account := &Account{ID: 92, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			bindPassthroughRule(c, PlatformOpenAI, []string{"seam-rule-marker"}, http.StatusTeapot)
			payload := []byte(fmt.Sprintf(`{"type":"response.failed","response":{"error":{"status_code":%d,"message":"seam-rule-marker"}}}`, status))
			handled, failover := svc.handleOpenAIExplicitStreamFailure(c, account, payload, "seam-rule-marker", nil, "actual-model", false)
			require.True(t, handled)
			require.NotNil(t, failover)
			require.NotNil(t, failover.StreamFailedFrame)
			require.Equal(t, PlatformOpenAI, failover.StreamFailedFrame.Platform)
			require.Equal(t, payload, failover.StreamFailedFrame.Payload)
			require.Equal(t, "seam-rule-marker", failover.StreamFailedFrame.Message)
			payload[0] = '!'
			require.Equal(t, byte('{'), failover.StreamFailedFrame.Payload[0], "frame evidence must own its bytes")
			code, _, message, matched := ApplyOpenAIStreamFailedFrameRule(c, failover)
			require.True(t, matched)
			require.Equal(t, http.StatusTeapot, code)
			require.Contains(t, message, "seam-rule-marker")
		})
	}
}

func TestOpenAIExplicit429UsesSemanticQuotaHeaders(t *testing.T) {
	for _, model := range []string{"gpt-5.3-codex", "gpt-5.3-codex-spark"} {
		for _, started := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/started=%v", model, started), func(t *testing.T) {
				repo := &oauth429RateLimitRepo{}
				rateLimits := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
				svc := &OpenAIGatewayService{rateLimitService: rateLimits}
				rateLimits.SetAccountRuntimeBlocker(svc)
				account := &Account{ID: 93, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
				headers := http.Header{}
				headers.Set("x-codex-primary-used-percent", "100")
				headers.Set("x-codex-primary-reset-after-seconds", "604800")
				headers.Set("x-codex-primary-window-minutes", "10080")
				headers.Set("x-request-id", "explicit-semantic-429")
				originalHeaders := headers.Clone()
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				payload := []byte(`{"type":"response.failed","response":{"model":"public-alias","error":{"status_code":429,"code":"rate_limit_exceeded","type":"rate_limit_error","message":"quota exhausted"}}}`)
				handled, failover := svc.handleOpenAIExplicitStreamFailure(c, account, payload, "quota exhausted", headers, model, started, knownOpenAIImageIntent(false))
				require.True(t, handled)
				if !started {
					require.NotNil(t, failover)
					require.Equal(t, "explicit-semantic-429", failover.ResponseHeaders.Get("x-request-id"))
				} else {
					require.Nil(t, failover)
				}
				require.Equal(t, originalHeaders, headers, "classification must not mutate outer HTTP headers")
				require.Zero(t, repo.setRateLimitedCalls)
				require.False(t, svc.isOpenAIAccountRuntimeBlocked(account))
				if model == "gpt-5.3-codex-spark" {
					require.Equal(t, 1, repo.setModelRateLimitCalls, "Spark effects must run once")
					require.Equal(t, model, repo.lastModelRateLimitKey)
					require.Greater(t, time.Until(repo.lastModelRateLimitedUntil), 6*24*time.Hour)
				} else {
					require.Zero(t, repo.setModelRateLimitCalls, "HTTP 200 quota snapshots do not describe ordinary-model stream 429s")
				}
			})
		}
	}
}
