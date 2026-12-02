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
	"github.com/tidwall/gjson"
)

func TestOpenAIExplicitStreamFailureStatus(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int
	}{
		{"400", 400}, {"403", 403}, {"599", 599}, {"200", 0}, {"600", 0}, {"399", 0}, {"403.5", 0}, {"403.0", 0}, {"4.03e2", 0}, {`"403"`, 0}, {"null", 0}, {"true", 0}, {"{}", 0},
	} {
		t.Run(tc.value, func(t *testing.T) {
			status, ok := openAIExplicitStreamFailureStatus([]byte(fmt.Sprintf(`{"type":"response.failed","response":{"error":{"status_code":%s,"code":null,"message":"usage policy"}}}`, tc.value)))
			require.Equal(t, tc.want, status)
			require.Equal(t, tc.want != 0, ok)
		})
	}
	for _, payload := range []string{
		`{"type":"error","response":{"error":{"status_code":403}}}`,
		`{"type":"response.failed","error":{"status_code":403}}`,
		`{"type":"response.failed","response":{"error":{"status":403}}}`,
		`{"type":"response.failed","response":{"error":{"message":"HTTP 403 usage policy"}}}`,
	} {
		_, ok := openAIExplicitStreamFailureStatus([]byte(payload))
		require.False(t, ok)
	}
}

func TestOpenAIExplicitStreamFailureResponsesEntrypoints(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		for _, started := range []bool{false, true} {
			for _, bare := range []bool{false, true} {
				t.Run(fmt.Sprintf("passthrough=%v/started=%v/bare=%v", passthrough, started, bare), func(t *testing.T) {
					repo := &errorPolicyRepoStub{}
					svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}, rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil)}
					account := &Account{ID: 51, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
						"temp_unschedulable_enabled": true, "temp_unschedulable_rules": []any{map[string]any{"error_code": float64(403), "keywords": []any{"usage policy"}, "duration_minutes": float64(30)}},
					}}
					failed := `{"type":"response.failed","response":{"status":"failed","error":{"status_code":403,"type":"server_error","code":null,"message":"usage policy"}}}`
					stream := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_status\"}}\n\n"
					if started {
						stream += "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\",\"output_index\":0,\"content_index\":0}\n\n"
					}
					if bare {
						stream += "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"invalid_prompt\",\"message\":\"usage policy\"}}\n\n"
					}
					stream += "event: response.failed\ndata: " + failed + "\n\n"
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)
					c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
					resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}
					var err error
					if passthrough {
						_, err = svc.handleStreamingResponsePassthrough(c.Request.Context(), resp, c, account, time.Now(), "client-model", "actual-model")
					} else {
						_, err = svc.handleStreamingResponse(c.Request.Context(), resp, c, account, time.Now(), "client-model", "actual-model")
					}
					require.Error(t, err)
					var failover *UpstreamFailoverError
					if started {
						require.False(t, errors.As(err, &failover))
						require.Equal(t, 200, rec.Code)
						require.Contains(t, rec.Body.String(), `"status_code":403`)
					} else {
						require.ErrorAs(t, err, &failover)
						require.Equal(t, 403, failover.StatusCode)
						require.False(t, c.Writer.Written())
					}
					require.Len(t, repo.modelRateLimitCalls, 1)
					require.Equal(t, "actual-model", repo.modelRateLimitCalls[0].scope)
					require.Zero(t, repo.tempCalls)
					require.Zero(t, repo.setErrCalls)
				})
			}
		}
	}
}

func TestOpenAIExplicitStreamFailure429PairAppliedOnce(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		t.Run(fmt.Sprint(passthrough), func(t *testing.T) {
			repo := &errorPolicyRepoStub{}
			svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}, rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil)}
			account := &Account{ID: 55, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"temp_unschedulable_enabled": true, "temp_unschedulable_rules": []any{map[string]any{"error_code": float64(429), "keywords": []any{"rate limit"}, "duration_minutes": float64(30)}}}}
			stream := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n" +
				"event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"rate_limit_exceeded\",\"message\":\"rate limit\"}}\n\n" +
				"event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"status_code\":429,\"code\":\"rate_limit_exceeded\",\"message\":\"rate limit\"}}}\n\n"
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}
			var err error
			if passthrough {
				_, err = svc.handleStreamingResponsePassthrough(c.Request.Context(), resp, c, account, time.Now(), "client", "actual-model", false)
			} else {
				_, err = svc.handleStreamingResponseWithReasoning(c.Request.Context(), resp, c, account, time.Now(), "client", "actual-model", "", false)
			}
			require.Error(t, err)
			var failover *UpstreamFailoverError
			require.False(t, errors.As(err, &failover))
			require.Len(t, repo.modelRateLimitCalls, 1)
			require.Equal(t, "actual-model", repo.modelRateLimitCalls[0].scope)
			require.Zero(t, repo.tempCalls)
		})
	}
}

func TestOpenAIExplicitStreamFailureLegacyBareError(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(fmt.Sprint(terminal), func(t *testing.T) {
			repo := &errorPolicyRepoStub{}
			svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}, rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil)}
			account := &Account{ID: 52, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
			stream := "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"invalid_prompt\",\"message\":\"usage policy\"}}\n\n"
			if terminal {
				stream += "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"type\":\"server_error\",\"message\":\"usage policy\"}}}\n\n"
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}
			_, err := svc.handleStreamingResponse(c.Request.Context(), resp, c, account, time.Now(), "client-model", "actual-model")
			require.Error(t, err)
			var failover *UpstreamFailoverError
			require.False(t, errors.As(err, &failover))
			require.Contains(t, rec.Body.String(), "usage policy")
			if terminal {
				require.Contains(t, rec.Body.String(), "response.failed")
			} else {
				require.Contains(t, rec.Body.String(), `"type":"error"`)
			}
			require.Empty(t, repo.modelRateLimitCalls)
			require.Zero(t, repo.tempCalls)
			require.Zero(t, repo.setErrCalls)
		})
	}
}

func TestOpenAIExplicitStreamFailureBareEOFPassthroughRule(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(fmt.Sprint(terminal), func(t *testing.T) {
			svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
			account := &Account{ID: 56, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			bindPassthroughRule(c, PlatformOpenAI, []string{"usage policy"}, 418)
			stream := "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"invalid_prompt\",\"message\":\"usage policy\"}}\n\n"
			if terminal {
				stream += "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":\"invalid_prompt\",\"message\":\"usage policy\"}}}\n\n"
			}
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}
			_, err := svc.handleStreamingResponse(c.Request.Context(), resp, c, account, time.Now(), "client", "upstream")
			require.Error(t, err)
			require.Equal(t, 418, rec.Code)
			require.Contains(t, rec.Body.String(), "usage policy")
		})
	}
}

func TestOpenAIExplicitStreamFailureLegacyPairDoesNotPromoteBareError(t *testing.T) {
	for _, status := range []string{"", `,"status_code":200`, `,"status_code":403.5`} {
		t.Run(status, func(t *testing.T) {
			repo := &errorPolicyRepoStub{}
			svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}, rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil)}
			account := &Account{ID: 57, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			stream := "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"invalid_prompt\",\"message\":\"usage policy\"}}\n\n" +
				"event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"error\":{\"type\":\"server_error\",\"message\":\"server exploded\"" + status + "}}}\n\n"
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}
			_, err := svc.handleStreamingResponse(c.Request.Context(), resp, c, account, time.Now(), "client", "upstream")
			require.Error(t, err)
			var failover *UpstreamFailoverError
			require.False(t, errors.As(err, &failover))
			require.Empty(t, repo.modelRateLimitCalls)
			require.Zero(t, repo.tempCalls)
			require.Zero(t, repo.setErrCalls)
		})
	}
}

func TestOpenAIExplicitStreamFailureHTTPProtections(t *testing.T) {
	for _, tc := range []struct {
		name          string
		status        int
		code, message string
		failover      bool
	}{
		{"cyber", 403, "cyber_policy", "blocked by cyber policy", false},
		{"context", 403, "context_length_exceeded", "context window exceeded", false},
		{"capacity", 503, "slow_down", "Our servers are currently overloaded. Please try again later.", true},
		{"401", 401, "invalid_api_key", "invalid API key", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &OpenAIGatewayService{}
			account := &Account{ID: 53, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			payload := []byte(fmt.Sprintf(`{"type":"response.failed","response":{"error":{"status_code":%d,"code":%q,"message":%q}}}`, tc.status, tc.code, tc.message))
			handled, failover := svc.handleOpenAIExplicitStreamFailure(c, account, payload, tc.message, nil, "actual-model", false)
			require.True(t, handled)
			require.Equal(t, tc.failover, failover != nil)
			if failover != nil {
				require.Equal(t, tc.status, failover.StatusCode)
				if tc.name == "capacity" {
					require.True(t, failover.RequestScopedTransient)
					require.True(t, failover.RetryableOnSameAccount)
				}
			}
		})
	}
}

func TestOpenAIExplicitStreamFailureProxyPool(t *testing.T) {
	repo := &errorPolicyRepoStub{}
	svc := &OpenAIGatewayService{rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil)}
	account := &Account{ID: 54, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Proxy: &Proxy{ID: 8, Protocol: ProxyProtocolPool, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{403}}, Credentials: map[string]any{
		"temp_unschedulable_enabled": true, "temp_unschedulable_rules": []any{map[string]any{"error_code": float64(403), "keywords": []any{"usage policy"}, "duration_minutes": float64(30)}},
	}}
	for _, started := range []bool{false, true} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
		handled, failover := svc.handleOpenAIExplicitStreamFailure(c, account, []byte(`{"type":"response.failed","response":{"error":{"status_code":403,"code":null,"type":"server_error","message":"usage policy"}}}`), "usage policy", nil, "actual-model", started)
		require.True(t, handled)
		if started {
			require.Nil(t, failover)
		} else {
			require.NotNil(t, failover)
			require.True(t, failover.RetryableOnSameAccount)
		}
	}
	require.Empty(t, repo.modelRateLimitCalls)
	require.Zero(t, repo.tempCalls)
	require.Zero(t, repo.setErrCalls)
}

func TestOpenAIExplicitStreamFailureHTTPPolicy(t *testing.T) {
	for _, started := range []bool{false, true} {
		for _, customHit := range []bool{false, true} {
			t.Run(fmt.Sprintf("started=%v/custom=%v", started, customHit), func(t *testing.T) {
				repo := &errorPolicyRepoStub{}
				svc := &OpenAIGatewayService{rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil)}
				codes := []any{float64(429)}
				if customHit {
					codes = append(codes, float64(403))
				}
				account := &Account{ID: 51, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
					"custom_error_codes_enabled": true, "custom_error_codes": codes, "temp_unschedulable_enabled": true,
					"temp_unschedulable_rules": []any{map[string]any{"error_code": float64(403), "keywords": []any{"usage policy"}, "duration_minutes": float64(30)}},
				}}
				payload := []byte(`{"type":"response.failed","response":{"error":{"status_code":403,"type":"server_error","code":null,"message":"usage policy","diagnostic":{"provider":"original"}}}}`)
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
				if started {
					c.Writer.WriteHeaderNow()
					MarkResponseCommitted(c)
				}
				handled, failover := svc.handleOpenAIExplicitStreamFailure(c, account, payload, "usage policy", http.Header{}, "actual-upstream-model", started)
				require.True(t, handled)
				if started {
					require.Nil(t, failover)
					require.Equal(t, 200, rec.Code)
				} else {
					require.NotNil(t, failover)
					require.Equal(t, 403, failover.StatusCode)
					require.Equal(t, "original", gjson.GetBytes(failover.ResponseBody, "error.diagnostic.provider").String())
				}
				require.Zero(t, repo.tempCalls)
				require.Zero(t, repo.setErrCalls)
				if customHit {
					require.Len(t, repo.modelRateLimitCalls, 1)
					require.Equal(t, "actual-upstream-model", repo.modelRateLimitCalls[0].scope)
				} else {
					require.Empty(t, repo.modelRateLimitCalls)
				}
				require.False(t, svc.isOpenAIAccountRuntimeBlocked(account))
			})
		}
	}
}
