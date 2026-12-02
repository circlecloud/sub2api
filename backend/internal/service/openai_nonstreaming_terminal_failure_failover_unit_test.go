//go:build unit

package service

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestGrokNonStreamingSSETerminalAccountEffectsOnce(t *testing.T) {
	cases := []struct {
		name           string
		errorType      string
		errorCode      string
		message        string
		status         int
		proxySwitch    bool
		failedFailover bool
		errorFailover  bool
		failoverStatus int
		updates        int
		limited        int
		unscheduled    int
	}{
		{
			name: "semantic_free_quota", errorType: "invalid_request_error", errorCode: "subscription:free-usage-exhausted",
			message: "You've used all the included free usage. Usage resets over a rolling 24-hour window.",
			updates: 1, unscheduled: 1,
		},
		{
			name: "semantic_rate_limit", errorType: "rate_limit_error", errorCode: "rate_limit_exceeded", message: "limited",
			failedFailover: true, errorFailover: true, failoverStatus: http.StatusTooManyRequests,
			updates: 1, limited: 1,
		},
		{
			name: "explicit_rate_limit", errorType: "rate_limit_error", errorCode: "rate_limit_exceeded", message: "limited",
			status: http.StatusTooManyRequests, failedFailover: true, errorFailover: true, failoverStatus: http.StatusTooManyRequests,
			updates: 1, limited: 1,
		},
		{
			name: "semantic_server_error", errorType: "server_error", errorCode: "server_error", message: "Internal error",
			failedFailover: true, failoverStatus: http.StatusBadGateway,
			updates: 1, unscheduled: 1,
		},
		{
			name: "explicit_server_error", errorType: "server_error", errorCode: "server_error", message: "Internal error",
			status: http.StatusInternalServerError, failedFailover: true, failoverStatus: http.StatusInternalServerError,
			updates: 1, unscheduled: 1,
		},
		{
			name: "proxy_semantic_rate_limit", errorType: "rate_limit_error", errorCode: "rate_limit_exceeded", message: "limited",
			proxySwitch: true, failedFailover: true, errorFailover: true, failoverStatus: http.StatusTooManyRequests,
		},
		{
			name: "proxy_explicit_server_error", errorType: "server_error", errorCode: "server_error", message: "proxy member unavailable",
			status: http.StatusServiceUnavailable, proxySwitch: true, failedFailover: true, failoverStatus: http.StatusServiceUnavailable,
		},
		{
			name: "semantic_cyber_policy", errorType: "invalid_request_error", errorCode: "cyber_policy", message: "flagged for cyber policy",
		},
		{
			name: "explicit_cyber_policy", errorType: "invalid_request_error", errorCode: "cyber_policy", message: "flagged for cyber policy",
			status: http.StatusTooManyRequests,
		},
		{
			name: "semantic_context_window", errorType: "invalid_request_error", errorCode: "rate_limit_exceeded", message: "input exceeds the context window",
		},
		{
			name: "explicit_context_window", errorType: "invalid_request_error", errorCode: "rate_limit_exceeded", message: "input exceeds the context window",
			status: http.StatusTooManyRequests,
		},
	}
	nextAccountID := int64(75500)
	for _, path := range []string{"standard", "passthrough"} {
		for _, eventType := range []string{"response.failed", "error"} {
			for _, tc := range cases {
				for _, committed := range []bool{false, true} {
					commitName := "uncommitted"
					if committed {
						commitName = "committed"
					}
					t.Run(path+"/"+eventType+"/"+tc.name+"/"+commitName, func(t *testing.T) {
						nextAccountID++
						account := &Account{ID: nextAccountID, Platform: PlatformGrok, Type: AccountTypeOAuth}
						if tc.proxySwitch {
							account.Proxy = &Proxy{
								Protocol:              ProxyProtocolPool,
								PoolSwitchOnStatus:    true,
								PoolSwitchStatusCodes: []int{tc.failoverStatus},
							}
						}
						repo := &grokQuotaAccountRepo{}
						svc := &OpenAIGatewayService{cfg: &config.Config{}, accountRepo: repo}
						c, rec := newNonStreamingFailoverContext(t)
						if committed {
							MarkResponseCommitted(c)
						}
						errorPayload := map[string]any{"type": tc.errorType, "code": tc.errorCode, "message": tc.message}
						if tc.status != 0 {
							errorPayload["status_code"] = tc.status
						}
						payload := map[string]any{"type": eventType, "error": errorPayload}
						if eventType == "response.failed" {
							payload = map[string]any{"type": eventType, "response": map[string]any{"error": errorPayload}}
						}
						data, err := json.Marshal(payload)
						require.NoError(t, err)
						body := sseTerminalBody(eventType, string(data))
						resp := newNonStreamingSSEResponse()
						resp.Header.Set("X-Ratelimit-Limit-Requests", "10")
						resp.Header.Set("X-Ratelimit-Remaining-Requests", "9")
						if tc.limited != 0 {
							resp.Header.Set("Retry-After", "45")
						}
						before := time.Now()
						if path == "passthrough" {
							var result *openaiNonStreamingResultPassthrough
							result, err = svc.handlePassthroughSSEToJSON(resp, c, account, body, "grok-4.3", "grok-4.3")
							require.Nil(t, result)
						} else {
							var result *openaiNonStreamingResult
							result, err = svc.handleSSEToJSON(resp, c, account, body, "grok-4.3", "grok-4.3")
							require.Nil(t, result)
						}
						require.Error(t, err)
						wantFailover := tc.failedFailover
						if eventType == "error" {
							wantFailover = tc.errorFailover
						}
						wantFailover = wantFailover && !committed
						var failoverErr *UpstreamFailoverError
						if wantFailover {
							require.ErrorAs(t, err, &failoverErr)
							require.Equal(t, tc.failoverStatus, failoverErr.StatusCode)
							require.False(t, failoverErr.HasPendingOpenAIImageCooldown())
							if tc.proxySwitch {
								require.True(t, failoverErr.RetryableOnSameAccount)
							}
							require.False(t, c.Writer.Written())
							require.Empty(t, rec.Body.String())
						} else {
							require.False(t, errors.As(err, &failoverErr))
							require.Equal(t, http.StatusBadGateway, rec.Code)
						}
						require.Equal(t, tc.updates, repo.updateCalls, "one terminal frame must update the Grok snapshot at most once")
						require.Equal(t, tc.limited, repo.rateLimitedCalls)
						require.Equal(t, tc.unscheduled, repo.tempUnschedCalls)
						if tc.limited != 0 {
							require.WithinDuration(t, before.Add(45*time.Second), repo.lastRateLimitResetAt, time.Second)
						}
						if tc.unscheduled != 0 {
							cooldown := 2 * time.Minute
							if tc.name == "semantic_free_quota" {
								cooldown = grokFreeUsageProbeCooldown
							}
							require.WithinDuration(t, before.Add(cooldown), repo.lastTempUnschedUntil, time.Second)
						}
					})
				}
			}
		}
	}
}
