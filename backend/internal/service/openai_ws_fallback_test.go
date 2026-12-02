package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAIWSConnectionLimitIsRetryableFailover(t *testing.T) {
	reason, ok := classifyOpenAIWSErrorEventFromRaw("websocket_connection_limit_reached", "", "")
	require.True(t, ok)
	require.Equal(t, "ws_connection_limit_reached", reason)
	require.Equal(t, http.StatusTooManyRequests, openAIWSErrorHTTPStatusFromRaw("websocket_connection_limit_reached", ""))
}

func TestClassifyOpenAIWSAcquireError(t *testing.T) {
	t.Run("dial_426_upgrade_required", func(t *testing.T) {
		err := &openAIWSDialError{StatusCode: 426, Err: errors.New("upgrade required")}
		require.Equal(t, "upgrade_required", classifyOpenAIWSAcquireError(err))
	})

	t.Run("queue_full", func(t *testing.T) {
		require.Equal(t, "conn_queue_full", classifyOpenAIWSAcquireError(errOpenAIWSConnQueueFull))
	})

	t.Run("preferred_conn_unavailable", func(t *testing.T) {
		require.Equal(t, "preferred_conn_unavailable", classifyOpenAIWSAcquireError(errOpenAIWSPreferredConnUnavailable))
	})

	t.Run("acquire_timeout", func(t *testing.T) {
		require.Equal(t, "acquire_timeout", classifyOpenAIWSAcquireError(context.DeadlineExceeded))
	})

	t.Run("auth_failed_401", func(t *testing.T) {
		err := &openAIWSDialError{StatusCode: 401, Err: errors.New("unauthorized")}
		require.Equal(t, "auth_failed", classifyOpenAIWSAcquireError(err))
	})

	t.Run("upstream_rate_limited", func(t *testing.T) {
		err := &openAIWSDialError{StatusCode: 429, Err: errors.New("rate limited")}
		require.Equal(t, "upstream_rate_limited", classifyOpenAIWSAcquireError(err))
	})

	t.Run("upstream_5xx", func(t *testing.T) {
		err := &openAIWSDialError{StatusCode: 502, Err: errors.New("bad gateway")}
		require.Equal(t, "upstream_5xx", classifyOpenAIWSAcquireError(err))
	})

	t.Run("dial_failed_other_status", func(t *testing.T) {
		err := &openAIWSDialError{StatusCode: 418, Err: errors.New("teapot")}
		require.Equal(t, "dial_failed", classifyOpenAIWSAcquireError(err))
	})

	t.Run("other", func(t *testing.T) {
		require.Equal(t, "acquire_conn", classifyOpenAIWSAcquireError(errors.New("x")))
	})

	t.Run("nil", func(t *testing.T) {
		require.Equal(t, "acquire_conn", classifyOpenAIWSAcquireError(nil))
	})
}

func TestIsOpenAIWSTransportFailure(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "upstream tcp dial failure",
			err:  &openAIWSDialError{StatusCode: 0, Err: errors.New("dial tcp 10.0.0.1:443: connect: connection refused")},
			want: true,
		},
		{
			name: "upstream read failure",
			err:  wrapOpenAIWSIngressTurnError("read_upstream", errors.New("read tcp: connection reset by peer"), false),
			want: true,
		},
		{
			name: "wrapped client close transport failure",
			err:  NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "upstream websocket connect timeout", errors.New("dial tcp 10.0.0.1:443: connect: connection refused")),
			want: true,
		},
		{
			name: "wrapped upstream connect deadline",
			err:  NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "upstream websocket connect timeout", context.DeadlineExceeded),
			want: true,
		},
		{
			name: "wrapped upstream read deadline",
			err:  NewOpenAIWSClientCloseError(coderws.StatusGoingAway, "upstream websocket read timeout; please reconnect", context.DeadlineExceeded),
			want: true,
		},
		{
			name: "dial deadline",
			err:  &openAIWSDialError{StatusCode: 0, Err: context.DeadlineExceeded},
			want: true,
		},
		{
			name: "preflight ping deadline",
			err:  errors.Join(errOpenAIWSPreflightPingTimeout, context.DeadlineExceeded),
			want: true,
		},
		{
			name: "preflight ping timeout wrapped in client close",
			err: NewOpenAIWSClientCloseError(
				coderws.StatusPolicyViolation,
				"upstream continuation connection is unavailable; please restart the conversation",
				errors.Join(errOpenAIWSPreflightPingTimeout, context.DeadlineExceeded),
			),
			want: true,
		},
		{
			name: "proxy pool failover marker",
			err:  &UpstreamFailoverError{ProxyPoolTransportFailure: true},
			want: true,
		},
		{
			name: "invalid client input",
			err:  NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "invalid websocket request payload", errors.New("invalid json")),
			want: false,
		},
		{
			name: "strategy policy failure",
			err:  NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "model switch requires reconnect", errors.New("unsupported model switch")),
			want: false,
		},
		{
			name: "client idle timeout",
			err:  wrapOpenAIWSIngressTurnError("idle_timeout", NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "client websocket idle timeout", context.DeadlineExceeded), false),
			want: false,
		},
		{
			name: "plain acquire deadline",
			err:  context.DeadlineExceeded,
			want: false,
		},
		{
			name: "acquire busy deadline close",
			err:  NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "upstream websocket is busy, please retry later", context.DeadlineExceeded),
			want: false,
		},
		{
			name: "handshake 400",
			err:  &openAIWSDialError{StatusCode: http.StatusBadRequest, Err: errors.New("bad handshake")},
			want: false,
		},
		{
			name: "handshake 401",
			err:  &openAIWSDialError{StatusCode: http.StatusUnauthorized, Err: errors.New("bad handshake")},
			want: false,
		},
		{
			name: "handshake 403",
			err:  &openAIWSDialError{StatusCode: http.StatusForbidden, Err: errors.New("bad handshake")},
			want: false,
		},
		{
			name: "lease lost",
			err:  NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "websocket ingress capacity lease lost; please reconnect", ErrOpenAIWSIngressLeaseLost),
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, IsOpenAIWSTransportFailure(tt.err))
		})
	}
}

func TestOpenAIWSResponseBody(t *testing.T) {
	failoverBody := []byte(`{"error":{"message":"failover body"}}`)
	got := OpenAIWSResponseBody(fmt.Errorf("outer: %w", &UpstreamFailoverError{ResponseBody: failoverBody}))
	require.Equal(t, failoverBody, got)
	got[0] = 'x'
	require.Equal(t, byte('{'), failoverBody[0], "diagnostic accessor must return an isolated copy")

	dialBody := []byte(`{"error":{"message":"handshake rejected"}}`)
	dialErr := &openAIWSDialError{StatusCode: http.StatusForbidden, ResponseBody: dialBody, Err: errors.New("bad handshake")}
	wrappedClose := NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "upstream websocket authentication failed", dialErr)
	require.Equal(t, dialBody, OpenAIWSResponseBody(wrappedClose))
	require.Nil(t, OpenAIWSResponseBody(errors.New("no response body")))
}

func TestOpenAIWSClientUpstreamError(t *testing.T) {
	for _, tc := range []struct {
		name, body, code, message string
	}{
		{"structured", `{"error":{"code":"invalid_model","message":"Model unavailable"}}`, "invalid_model", "Model unavailable"},
		{"nested", `{"type":"response.failed","response":{"error":{"code":"invalid_model","message":"Model unavailable"}}}`, "invalid_model", "Model unavailable"},
		{"capacity", `{"type":"error","error":{"code":"server_is_overloaded","message":"At capacity"}}`, "server_error", "At capacity"},
		{"network_diagnostics", `{"error":{"code":"upstream_error","message":"proxyconnect tcp 10.0.0.1:3128: connection refused"}}`, "upstream_error", ""},
		{"html", `<html>proxy password=secret</html>`, "", ""},
		{"unstructured", `{"message":"proxy password=secret"}`, "", ""},
		{"wrong_types", `{"error":{"code":123,"message":{"password":"secret"}}}`, "", ""},
		{"secrets", `{"error":{"code":"invalid_model","message":"See https://user:secret@proxy.test/path sk-secret"}}`, "invalid_model", "See [redacted] [redacted]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cause := &openAIWSHandshakeError{Body: []byte(tc.body), Err: errors.New("private transport diagnostics")}
			s := &OpenAIGatewayService{}
			mapped := s.mapOpenAIWSPassthroughDialError(cause, http.StatusBadRequest, nil)
			for _, err := range []error{
				fmt.Errorf("outer: %w", mapped),
				wrapOpenAIWSIngressTurnError("read_upstream", mapped, false),
				&UpstreamFailoverError{StatusCode: http.StatusBadGateway, ResponseBody: []byte(tc.body)},
			} {
				code, message := OpenAIWSClientUpstreamError(err)
				require.Equal(t, tc.code, code)
				require.Equal(t, tc.message, message)
			}
		})
	}
	_, safeMessage := OpenAIWSClientUpstreamError(&UpstreamFailoverError{ResponseBody: []byte(`{"error":{"message":"Authorization: Bearer private-token password=private-pass api_key=private-key"}}`)})
	for _, secret := range []string{"private-token", "private-pass", "private-key"} {
		require.NotContains(t, safeMessage, secret)
	}
	code, message := OpenAIWSClientUpstreamError(fmt.Errorf("dial socks5://user:secret@proxy.test: %w", io.EOF))
	require.Empty(t, code)
	require.Empty(t, message)
}

func TestClassifyOpenAIWSDialError(t *testing.T) {
	t.Run("handshake_not_finished", func(t *testing.T) {
		err := &openAIWSDialError{
			StatusCode: http.StatusBadGateway,
			Err:        errors.New("WebSocket protocol error: Handshake not finished"),
		}
		require.Equal(t, "handshake_not_finished", classifyOpenAIWSDialError(err))
	})

	t.Run("context_deadline", func(t *testing.T) {
		err := &openAIWSDialError{
			StatusCode: 0,
			Err:        context.DeadlineExceeded,
		}
		require.Equal(t, "ctx_deadline_exceeded", classifyOpenAIWSDialError(err))
	})
}

func TestSummarizeOpenAIWSDialError(t *testing.T) {
	err := &openAIWSDialError{
		StatusCode: http.StatusBadGateway,
		ResponseHeaders: http.Header{
			"Server":       []string{"cloudflare"},
			"Via":          []string{"1.1 example"},
			"Cf-Ray":       []string{"abcd1234"},
			"X-Request-Id": []string{"req_123"},
		},
		Err: errors.New("WebSocket protocol error: Handshake not finished"),
	}

	status, class, closeStatus, closeReason, server, via, cfRay, reqID := summarizeOpenAIWSDialError(err)
	require.Equal(t, http.StatusBadGateway, status)
	require.Equal(t, "handshake_not_finished", class)
	require.Equal(t, "-", closeStatus)
	require.Equal(t, "-", closeReason)
	require.Equal(t, "cloudflare", server)
	require.Equal(t, "1.1 example", via)
	require.Equal(t, "abcd1234", cfRay)
	require.Equal(t, "req_123", reqID)
}

func TestClassifyOpenAIWSErrorEvent(t *testing.T) {
	reason, recoverable := classifyOpenAIWSErrorEvent([]byte(`{"type":"error","error":{"code":"upgrade_required","message":"Upgrade required"}}`))
	require.Equal(t, "upgrade_required", reason)
	require.True(t, recoverable)

	reason, recoverable = classifyOpenAIWSErrorEvent([]byte(`{"type":"error","error":{"code":"previous_response_not_found","message":"not found"}}`))
	require.Equal(t, "previous_response_not_found", reason)
	require.True(t, recoverable)

	reason, recoverable = classifyOpenAIWSErrorEvent([]byte(`{"type":"error","error":{"type":"billing_hard_limit_reached","code":"payment_required","message":"billing hard limit reached"}}`))
	require.Equal(t, "billing_limited", reason)
	require.True(t, recoverable)
}

func TestClassifyOpenAIWSReconnectReason(t *testing.T) {
	reason, retryable := classifyOpenAIWSReconnectReason(wrapOpenAIWSFallback("policy_violation", errors.New("policy")))
	require.Equal(t, "policy_violation", reason)
	require.False(t, retryable)

	reason, retryable = classifyOpenAIWSReconnectReason(wrapOpenAIWSFallback("read_event", errors.New("io")))
	require.Equal(t, "read_event", reason)
	require.True(t, retryable)
}

func TestOpenAIWSErrorHTTPStatus(t *testing.T) {
	require.Equal(t, http.StatusBadRequest, openAIWSErrorHTTPStatus([]byte(`{"type":"error","error":{"type":"invalid_request_error","code":"invalid_request","message":"invalid input"}}`)))
	require.Equal(t, http.StatusUnauthorized, openAIWSErrorHTTPStatus([]byte(`{"type":"error","error":{"type":"authentication_error","code":"invalid_api_key","message":"auth failed"}}`)))
	require.Equal(t, http.StatusPaymentRequired, openAIWSErrorHTTPStatus([]byte(`{"type":"error","error":{"type":"billing_hard_limit_reached","code":"payment_required","message":"billing hard limit reached"}}`)))
	require.Equal(t, http.StatusForbidden, openAIWSErrorHTTPStatus([]byte(`{"type":"error","error":{"type":"permission_error","code":"forbidden","message":"forbidden"}}`)))
	require.Equal(t, http.StatusTooManyRequests, openAIWSErrorHTTPStatus([]byte(`{"type":"error","error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"rate limited"}}`)))
	require.Equal(t, http.StatusBadGateway, openAIWSErrorHTTPStatus([]byte(`{"type":"error","error":{"type":"server_error","code":"server_error","message":"server"}}`)))
}

func TestResolveOpenAIWSFallbackErrorResponse(t *testing.T) {
	t.Run("previous_response_not_found", func(t *testing.T) {
		statusCode, errType, clientMessage, upstreamMessage, ok := resolveOpenAIWSFallbackErrorResponse(
			wrapOpenAIWSFallback("previous_response_not_found", errors.New("previous response not found")),
		)
		require.True(t, ok)
		require.Equal(t, http.StatusBadRequest, statusCode)
		require.Equal(t, "invalid_request_error", errType)
		require.Equal(t, "previous response not found", clientMessage)
		require.Equal(t, "previous response not found", upstreamMessage)
	})

	t.Run("auth_failed_uses_dial_status", func(t *testing.T) {
		statusCode, errType, clientMessage, upstreamMessage, ok := resolveOpenAIWSFallbackErrorResponse(
			wrapOpenAIWSFallback("auth_failed", &openAIWSDialError{
				StatusCode: http.StatusForbidden,
				Err:        errors.New("forbidden"),
			}),
		)
		require.True(t, ok)
		require.Equal(t, http.StatusForbidden, statusCode)
		require.Equal(t, "upstream_error", errType)
		require.Equal(t, "forbidden", clientMessage)
		require.Equal(t, "forbidden", upstreamMessage)
	})

	t.Run("non_fallback_error_not_resolved", func(t *testing.T) {
		_, _, _, _, ok := resolveOpenAIWSFallbackErrorResponse(errors.New("plain error"))
		require.False(t, ok)
	})
}

func TestWriteOpenAIWSFallbackErrorResponseMarksDefaultClientRouteUnknown(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	svc := &OpenAIGatewayService{}
	account := &Account{ID: 42, Name: "default-client", Platform: PlatformOpenAI}

	written := svc.writeOpenAIWSFallbackErrorResponse(
		c,
		account,
		wrapOpenAIWSFallback("auth_failed", errors.New("unauthorized")),
	)
	require.True(t, written)

	raw, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := raw.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.Nil(t, events[0].ProxyID)
	require.Equal(t, opsProxyNameUnknown, events[0].ProxyName)
}

func TestWriteOpenAIWSFallbackErrorResponseKeepsManagedProxy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	svc := &OpenAIGatewayService{}
	proxyID := int64(10060)
	account := &Account{ID: 42, Name: "proxied", Platform: PlatformOpenAI, ProxyID: &proxyID, Proxy: &Proxy{ID: proxyID, Name: "ws-proxy"}}

	require.True(t, svc.writeOpenAIWSFallbackErrorResponse(c, account, wrapOpenAIWSFallback("auth_failed", errors.New("unauthorized"))))

	raw, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := raw.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.NotNil(t, events[0].ProxyID)
	require.Equal(t, proxyID, *events[0].ProxyID)
	require.Equal(t, "ws-proxy", events[0].ProxyName)
}

func TestOpsUpstreamWSProxyAttributionNeverReportsDirect(t *testing.T) {
	proxyID := int64(7)
	id, name := opsUpstreamWSProxyAttribution(nil)
	require.Nil(t, id)
	require.Equal(t, opsProxyNameUnknown, name)

	id, name = opsUpstreamWSProxyAttribution(&Account{})
	require.Nil(t, id)
	require.Equal(t, opsProxyNameUnknown, name, "no managed proxy => http.DefaultClient => unknown, never direct")

	id, name = opsUpstreamWSProxyAttribution(&Account{ProxyID: &proxyID, Proxy: &Proxy{ID: proxyID, Name: "ws-proxy"}})
	require.NotNil(t, id)
	require.Equal(t, proxyID, *id)
	require.Equal(t, "ws-proxy", name)
}

func TestOpenAIWSFallbackCooling(t *testing.T) {
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	svc.cfg.Gateway.OpenAIWS.FallbackCooldownSeconds = 1

	require.False(t, svc.isOpenAIWSFallbackCooling(1))
	svc.markOpenAIWSFallbackCooling(1, "upgrade_required")
	require.True(t, svc.isOpenAIWSFallbackCooling(1))

	svc.clearOpenAIWSFallbackCooling(1)
	require.False(t, svc.isOpenAIWSFallbackCooling(1))

	svc.markOpenAIWSFallbackCooling(2, "x")
	require.True(t, svc.isOpenAIWSFallbackCooling(2))
	svc.openaiWSFallbackUntil.Store(int64(2), time.Now().Add(-time.Millisecond))
	require.False(t, svc.isOpenAIWSFallbackCooling(2))
	_, exists := svc.openaiWSFallbackUntil.Load(int64(2))
	require.False(t, exists, "expired fallback marker must be removed")
}

func TestOpenAIWSRetryBackoff(t *testing.T) {
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	svc.cfg.Gateway.OpenAIWS.RetryBackoffInitialMS = 100
	svc.cfg.Gateway.OpenAIWS.RetryBackoffMaxMS = 400
	svc.cfg.Gateway.OpenAIWS.RetryJitterRatio = 0

	require.Equal(t, time.Duration(100)*time.Millisecond, svc.openAIWSRetryBackoff(1))
	require.Equal(t, time.Duration(200)*time.Millisecond, svc.openAIWSRetryBackoff(2))
	require.Equal(t, time.Duration(400)*time.Millisecond, svc.openAIWSRetryBackoff(3))
	require.Equal(t, time.Duration(400)*time.Millisecond, svc.openAIWSRetryBackoff(4))
}

func TestOpenAIWSRetryTotalBudget(t *testing.T) {
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	svc.cfg.Gateway.OpenAIWS.RetryTotalBudgetMS = 1200
	require.Equal(t, 1200*time.Millisecond, svc.openAIWSRetryTotalBudget())

	svc.cfg.Gateway.OpenAIWS.RetryTotalBudgetMS = 0
	require.Equal(t, time.Duration(0), svc.openAIWSRetryTotalBudget())
}

func TestClassifyOpenAIWSReadFallbackReason(t *testing.T) {
	require.Equal(t, "policy_violation", classifyOpenAIWSReadFallbackReason(coderws.CloseError{Code: coderws.StatusPolicyViolation}))
	require.Equal(t, "message_too_big", classifyOpenAIWSReadFallbackReason(coderws.CloseError{Code: coderws.StatusMessageTooBig}))
	require.Equal(t, "read_event", classifyOpenAIWSReadFallbackReason(errors.New("io")))
}

func TestOpenAIWSStoreDisabledConnMode(t *testing.T) {
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	svc.cfg.Gateway.OpenAIWS.StoreDisabledForceNewConn = true
	require.Equal(t, openAIWSStoreDisabledConnModeStrict, svc.openAIWSStoreDisabledConnMode())

	svc.cfg.Gateway.OpenAIWS.StoreDisabledConnMode = "adaptive"
	require.Equal(t, openAIWSStoreDisabledConnModeAdaptive, svc.openAIWSStoreDisabledConnMode())

	svc.cfg.Gateway.OpenAIWS.StoreDisabledConnMode = ""
	svc.cfg.Gateway.OpenAIWS.StoreDisabledForceNewConn = false
	require.Equal(t, openAIWSStoreDisabledConnModeOff, svc.openAIWSStoreDisabledConnMode())
}

func TestShouldForceNewConnOnStoreDisabled(t *testing.T) {
	require.True(t, shouldForceNewConnOnStoreDisabled(openAIWSStoreDisabledConnModeStrict, ""))
	require.False(t, shouldForceNewConnOnStoreDisabled(openAIWSStoreDisabledConnModeOff, "policy_violation"))

	require.True(t, shouldForceNewConnOnStoreDisabled(openAIWSStoreDisabledConnModeAdaptive, "policy_violation"))
	require.True(t, shouldForceNewConnOnStoreDisabled(openAIWSStoreDisabledConnModeAdaptive, "prewarm_message_too_big"))
	require.False(t, shouldForceNewConnOnStoreDisabled(openAIWSStoreDisabledConnModeAdaptive, "read_event"))
}

func TestOpenAIWSRetryMetricsSnapshot(t *testing.T) {
	svc := &OpenAIGatewayService{}
	svc.recordOpenAIWSRetryAttempt(150 * time.Millisecond)
	svc.recordOpenAIWSRetryAttempt(0)
	svc.recordOpenAIWSRetryExhausted()
	svc.recordOpenAIWSNonRetryableFastFallback()

	snapshot := svc.SnapshotOpenAIWSRetryMetrics()
	require.Equal(t, int64(2), snapshot.RetryAttemptsTotal)
	require.Equal(t, int64(150), snapshot.RetryBackoffMsTotal)
	require.Equal(t, int64(1), snapshot.RetryExhaustedTotal)
	require.Equal(t, int64(1), snapshot.NonRetryableFastFallbackTotal)
}

func TestShouldLogOpenAIWSPayloadSchema(t *testing.T) {
	svc := &OpenAIGatewayService{cfg: &config.Config{}}

	svc.cfg.Gateway.OpenAIWS.PayloadLogSampleRate = 0
	require.True(t, svc.shouldLogOpenAIWSPayloadSchema(1), "首次尝试应始终记录 payload_schema")
	require.False(t, svc.shouldLogOpenAIWSPayloadSchema(2))

	svc.cfg.Gateway.OpenAIWS.PayloadLogSampleRate = 1
	require.True(t, svc.shouldLogOpenAIWSPayloadSchema(2))
}
