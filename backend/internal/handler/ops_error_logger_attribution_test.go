package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestClassifyOpsFinalUpstreamRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tt := range []struct {
		name         string
		explicit     any
		events       []*service.OpsUpstreamErrorEvent
		wantProvider bool
	}{
		{name: "explicit 429", explicit: 429, wantProvider: true},
		{name: "explicit int64 529", explicit: int64(529), wantProvider: true},
		{name: "last event 529", events: []*service.OpsUpstreamErrorEvent{{UpstreamStatusCode: 429}, {UpstreamStatusCode: 529}}, wantProvider: true},
		{name: "zero status falls back", explicit: 0, events: []*service.OpsUpstreamErrorEvent{{UpstreamStatusCode: 429}, nil}, wantProvider: true},
		{name: "explicit status wins", explicit: 503, events: []*service.OpsUpstreamErrorEvent{{UpstreamStatusCode: 429}}},
		{name: "explicit rate limit wins", explicit: 429, events: []*service.OpsUpstreamErrorEvent{{UpstreamStatusCode: 503}}, wantProvider: true},
		{name: "final 503", events: []*service.OpsUpstreamErrorEvent{{UpstreamStatusCode: 429}, {UpstreamStatusCode: 503}}},
		{name: "final transport failure", events: []*service.OpsUpstreamErrorEvent{{UpstreamStatusCode: 429}, {UpstreamStatusCode: 0}}},
		{name: "final account auth", events: []*service.OpsUpstreamErrorEvent{{UpstreamStatusCode: 429}, {Stage: string(service.GatewayFailureStageAccountAuth), UpstreamStatusCode: 429}}},
		{name: "local capacity"},
		{name: "empty events", events: []*service.OpsUpstreamErrorEvent{nil}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			markOpsRoutingCapacityLimited(c)
			service.SetOpsOpenAIAccountSelectFailure(c, service.OpenAIAccountScheduleDecision{FailureReason: "channel_model_restricted"}, nil, 2)
			if tt.explicit != nil {
				c.Set(service.OpsUpstreamStatusCodeKey, tt.explicit)
			}
			c.Set(service.OpsUpstreamErrorsKey, tt.events)
			phase, limited, owner, source := classifyOpsErrorLog(c, "api_error", "No available accounts", "", "", 429)
			if tt.wantProvider {
				require.Equal(t, "upstream", phase)
				require.Equal(t, "provider", owner)
				require.Equal(t, "upstream_http", source)
				require.False(t, limited)
			} else {
				require.Equal(t, "routing", phase)
				require.Equal(t, "platform", owner)
				require.Equal(t, "gateway", source)
				require.True(t, limited)
			}
		})
	}
}

func TestClassifyOpsRateLimitKeepsLocalRejections(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tt := range []struct {
		name, message, code, reason string
		upstream                    bool
		wantPhase                   string
	}{
		{name: "quota", message: "api key 额度已用完", code: "API_KEY_QUOTA_EXHAUSTED", wantPhase: "request"},
		{name: "subscription", message: "No active subscription found for this group", code: "SUBSCRIPTION_NOT_FOUND", wantPhase: "request"},
		{name: "concurrency", message: "concurrency limit exceeded", wantPhase: "request"},
		{name: "model rejection", message: "unsupported configured model", reason: service.OpsClientBusinessLimitedReasonLocalModelConfiguration, upstream: true, wantPhase: "routing"},
		{name: "canceled", message: "context canceled", upstream: true, wantPhase: "request"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			if tt.upstream {
				service.SetOpsUpstreamError(c, 429, "provider limit", "")
				markOpsRoutingCapacityLimited(c)
			}
			if tt.reason != "" {
				service.MarkOpsClientBusinessLimited(c, tt.reason)
			}
			phase, limited, owner, source := classifyOpsErrorLog(c, "api_error", tt.message, tt.code, "", 429)
			require.Equal(t, tt.wantPhase, phase)
			require.True(t, limited)
			require.NotEqual(t, "provider", owner)
			require.NotEqual(t, "upstream_http", source)
		})
	}
}

func TestOpsErrorLoggerMiddleware_FinalProviderRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, upstreamStatus := range []int{429, 529} {
		for _, mode := range []string{"json", "sse", "marked_stream"} {
			stream := mode != "json"
			t.Run(fmt.Sprintf("status_%d_%s", upstreamStatus, mode), func(t *testing.T) {
				setupOpsErrorLogTestQueue(t, 4)
				ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
				r := gin.New()
				r.Use(OpsErrorLoggerMiddleware(ops))
				events := []*service.OpsUpstreamErrorEvent{{UpstreamStatusCode: 429, ProxyName: "unknown"}, {UpstreamStatusCode: upstreamStatus, ProxyName: "unknown"}}
				body := fmt.Sprintf(`{"error":{"type":"api_error","message":"No available accounts","status":%d}}`, upstreamStatus)
				wireStatus := http.StatusServiceUnavailable
				if stream {
					wireStatus = http.StatusOK
					body = "event: error\ndata: " + body + "\n\n"
				}
				if mode == "marked_stream" {
					body = ": keepalive\n\n"
				}
				r.POST("/v1/messages", func(c *gin.Context) {
					setOpsRequestContext(c, "test-model", stream)
					markOpsRoutingCapacityLimited(c)
					service.SetOpsUpstreamError(c, upstreamStatus, "provider limit", "")
					c.Set(service.OpsUpstreamErrorsKey, events)
					service.SetOpsOpenAIAccountSelectFailure(c, service.OpenAIAccountScheduleDecision{FailureReason: "channel_model_restricted"}, nil, 2)
					if mode == "marked_stream" {
						service.MarkOpsStreamError(c, "api_error", "No available accounts", upstreamStatus)
					}
					contentType := "application/json"
					if stream {
						contentType = "text/event-stream"
					}
					c.Data(wireStatus, contentType, []byte(body))
				})
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/messages", nil))
				require.Equal(t, wireStatus, rec.Code)
				require.Equal(t, body, rec.Body.String())
				require.Len(t, opsErrorLogQueue, 1, "failover attempts produce one final failure")
				entry := (<-opsErrorLogQueue).entry
				require.Equal(t, "upstream", entry.ErrorPhase)
				require.Equal(t, "provider", entry.ErrorOwner)
				require.Equal(t, "upstream_http", entry.ErrorSource)
				require.False(t, entry.IsBusinessLimited)
				require.Equal(t, upstreamStatus, *entry.UpstreamStatusCode)
				require.NotNil(t, entry.UpstreamErrorsJSON)
				var storedEvents []*service.OpsUpstreamErrorEvent
				require.NoError(t, json.Unmarshal([]byte(*entry.UpstreamErrorsJSON), &storedEvents))
				require.Equal(t, events, storedEvents)
				require.Equal(t, stream, entry.Stream)
			})
		}
	}
}

func TestKeyPrefix(t *testing.T) {
	if got := keyPrefix("sk-3f2a9c7e", 8); got != "sk-3f2a9" {
		t.Errorf("keyPrefix=%q want %q", got, "sk-3f2a9")
	}
	if got := keyPrefix("abc", 8); got != "abc" {
		t.Errorf("short key should be returned as-is, got %q", got)
	}
}
