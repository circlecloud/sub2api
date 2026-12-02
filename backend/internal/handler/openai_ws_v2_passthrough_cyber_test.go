package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type openAIWSPassthroughHandlerHarness struct {
	handler        *OpenAIGatewayHandler
	clientConn     *coderws.Conn
	handlerDone    <-chan struct{}
	moderationRepo *contentModerationHandlerTestRepo
	gatewayCache   service.GatewayCache
	apiKey         *service.APIKey
}

func newOpenAIWSPassthroughHandlerHarness(t *testing.T, upstreamURL string, settings ...map[string]string) *openAIWSPassthroughHandlerHarness {
	t.Helper()
	return newOpenAIWSPassthroughHandlerHarnessWithMode(t, upstreamURL, service.OpenAIWSIngressModePassthrough, settings...)
}

func newOpenAIWSPassthroughHandlerHarnessWithMode(t *testing.T, upstreamURL string, mode string, settings ...map[string]string) *openAIWSPassthroughHandlerHarness {
	t.Helper()
	return newOpenAIWSPassthroughHandlerHarnessWithOptions(t, upstreamURL, nil, 1, mode, settings...)
}

func newOpenAIWSPassthroughHandlerHarnessWithOps(t *testing.T, upstreamURL string, ops *service.OpsService, modes ...string) *openAIWSPassthroughHandlerHarness {
	t.Helper()
	return newOpenAIWSPassthroughHandlerHarnessWithAccounts(t, upstreamURL, ops, 1, modes...)
}

func newOpenAIWSPassthroughHandlerHarnessWithAccounts(t *testing.T, upstreamURL string, ops *service.OpsService, accountCount int, modes ...string) *openAIWSPassthroughHandlerHarness {
	t.Helper()
	mode := service.OpenAIWSIngressModePassthrough
	if len(modes) > 0 {
		mode = modes[0]
	}
	return newOpenAIWSPassthroughHandlerHarnessWithOptions(t, upstreamURL, ops, accountCount, mode)
}

func newOpenAIWSPassthroughHandlerHarnessWithOptions(t *testing.T, upstreamURL string, ops *service.OpsService, accountCount int, mode string, settings ...map[string]string) *openAIWSPassthroughHandlerHarness {
	t.Helper()
	gatewayCache := testutil.NewRedisGatewayCache(t)

	settingRepo := &contentModerationHandlerSettingRepo{values: map[string]string{
		service.SettingKeyRiskControlEnabled:          "true",
		service.SettingKeyCyberSessionBlockEnabled:    "true",
		service.SettingKeyCyberSessionBlockTTLSeconds: "60",
	}}
	for _, overrides := range settings {
		for key, value := range overrides {
			settingRepo.values[key] = value
		}
	}
	moderationRepo := &contentModerationHandlerTestRepo{}
	moderationSvc := service.NewContentModerationService(settingRepo, moderationRepo, nil, nil, nil, nil, nil, nil)
	settingSvc := service.NewSettingService(settingRepo, nil)

	groupID := int64(4301)
	account := service.Account{
		ID:          9951,
		Name:        "openai-ws-passthrough-cyber",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": upstreamURL},
		Extra: map[string]any{
			"openai_apikey_responses_websockets_v2_enabled": true,
			"openai_apikey_responses_websockets_v2_mode":    mode,
		},
	}
	cfg := &config.Config{}
	cfg.RunMode = config.RunModeSimple
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.IngressInterTurnIdleTimeoutSeconds = 3

	accounts := make([]service.Account, accountCount)
	for i := range accounts {
		accounts[i] = account
		accounts[i].ID += int64(i)
	}
	accountRepo := &openAIWSFailoverHandlerAccountRepoStub{accounts: accounts}
	usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 2)}
	billingCacheSvc := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	gatewaySvc := service.NewOpenAIGatewayService(
		accountRepo, usageRepo, nil, nil, nil, nil, gatewayCache, cfg, nil, nil,
		service.NewBillingService(cfg, nil), nil, billingCacheSvc, nil, &service.DeferredService{},
		nil, nil, nil, nil, nil, settingSvc, nil,
	)
	concurrencyCache := &concurrencyCacheMock{
		acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
	}
	h := &OpenAIGatewayHandler{
		gatewayService:           gatewaySvc,
		billingCacheService:      billingCacheSvc,
		apiKeyService:            &service.APIKeyService{},
		contentModerationService: moderationSvc,
		concurrencyHelper:        NewConcurrencyHelper(service.NewConcurrencyService(concurrencyCache), SSEPingFormatNone, time.Second),
		cfg:                      cfg,
	}

	apiKey := &service.APIKey{
		ID:      1851,
		UserID:  1751,
		Name:    "ws-cyber-key",
		Key:     "sk-handler-cyber-test",
		GroupID: &groupID,
		User:    &service.User{ID: 1751, Status: service.StatusActive},
	}
	handlerDone := make(chan struct{})
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 1})
		c.Next()
		if ops != nil {
			logOpsStreamError(c, ops, c.Writer.Status())
		}
		close(handlerDone)
	})
	router.GET("/openai/v1/responses", func(c *gin.Context) {
		h.ResponsesWebSocket(c)
	})
	handlerServer := httptest.NewServer(router)
	t.Cleanup(handlerServer.Close)

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(handlerServer.URL, "http")+"/openai/v1/responses", nil)
	cancelDial()
	require.NoError(t, err)
	t.Cleanup(func() { _ = clientConn.CloseNow() })

	return &openAIWSPassthroughHandlerHarness{
		handler:        h,
		clientConn:     clientConn,
		handlerDone:    handlerDone,
		moderationRepo: moderationRepo,
		gatewayCache:   gatewayCache,
		apiKey:         apiKey,
	}
}

func TestOpenAIResponsesWebSocketPassthroughFinalFrameAndOps(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, scenario := range []string{"transport", "protocol_then_close", "second_turn", "completed_close", "second_turn_close"} {
		t.Run(scenario, func(t *testing.T) {
			setupOpsErrorLogTestQueue(t, 8)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Request-Id", "req_relay_ops")
				conn, err := coderws.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				defer cancel()
				if _, _, err := conn.Read(ctx); err != nil {
					return
				}
				if scenario == "second_turn" || scenario == "completed_close" || scenario == "second_turn_close" {
					if err := conn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_first"}}`)); err != nil {
						return
					}
					if scenario != "completed_close" {
						if _, _, err := conn.Read(ctx); err != nil {
							return
						}
					}
					if scenario == "second_turn" {
						_ = conn.Write(ctx, coderws.MessageText, []byte(`{"type":"error","request_id":"req_second","error":{"code":"rate_limit_exceeded","message":"second turn original"}}`))
					}
				} else if scenario == "protocol_then_close" {
					_ = conn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.failed","response":{"id":"resp_failed","error":{"code":"bad_argument","message":"original business error"}}}`))
				}
				_ = conn.Close(coderws.StatusInternalError, "transport detail")
			}))
			defer upstream.Close()
			ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			harness := newOpenAIWSPassthroughHandlerHarnessWithOps(t, upstream.URL, ops)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			request := []byte(`{"type":"response.create","model":"gpt-5.1","input":"test"}`)
			require.NoError(t, harness.clientConn.Write(ctx, coderws.MessageText, request))
			failures := 0
			for {
				_, body, err := harness.clientConn.Read(ctx)
				if err != nil {
					want := coderws.StatusInternalError
					if scenario == "second_turn" {
						want = coderws.StatusTryAgainLater
					}
					if scenario == "completed_close" {
						want = coderws.StatusNormalClosure
					}
					require.Equal(t, want, coderws.CloseStatus(err))
					break
				}
				event := gjson.GetBytes(body, "type").String()
				if event == "response.completed" && (scenario == "second_turn" || scenario == "second_turn_close") {
					require.NoError(t, harness.clientConn.Write(ctx, coderws.MessageText, request))
				}
				if event == "error" || event == "response.failed" {
					failures++
					if scenario == "second_turn" {
						require.Equal(t, "req_second", gjson.GetBytes(body, "request_id").String())
					}
				}
			}
			wantFailures := 1
			if scenario == "completed_close" {
				wantFailures = 0
			}
			require.Equal(t, wantFailures, failures, "only unfinished turns may receive a final failure")
			select {
			case <-harness.handlerDone:
			case <-ctx.Done():
				t.Fatal("handler did not finish")
			}
			require.Equal(t, int64(wantFailures), OpsErrorLogQueueLength())
			if wantFailures == 0 {
				return
			}
			job := <-opsErrorLogQueue
			if scenario == "protocol_then_close" {
				require.Equal(t, "original business error", job.entry.ErrorMessage)
			}
			if scenario == "second_turn" {
				require.Equal(t, "second turn original", job.entry.ErrorMessage)
			}
			require.NotNil(t, job.entry.UpstreamErrorDetail)
		})
	}
}

func TestOpenAIResponsesWebSocketAuthFailoverFinalOps(t *testing.T) {
	for _, recover := range []bool{false, true} {
		name := "exhausted"
		if recover {
			name = "recovered"
		}
		t.Run(name, func(t *testing.T) {
			setupOpsErrorLogTestQueue(t, 8)
			var attempts atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempt := attempts.Add(1)
				conn, err := coderws.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				defer cancel()
				if _, _, err := conn.Read(ctx); err != nil {
					return
				}
				if recover && attempt > 1 {
					_ = conn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_recovered"}}`))
					_, _, _ = conn.Read(ctx)
					return
				}
				_ = conn.Write(ctx, coderws.MessageText, []byte(`{"type":"error","error":{"type":"authentication_error","code":"deactivated_workspace","message":"invalid credential"}}`))
				_, _, _ = conn.Read(ctx)
			}))
			defer upstream.Close()
			ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			harness := newOpenAIWSPassthroughHandlerHarnessWithAccounts(t, upstream.URL, ops, 2)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			require.NoError(t, harness.clientConn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.1","input":"test"}`)))
			failures := 0
			for {
				_, body, err := harness.clientConn.Read(ctx)
				if err != nil {
					break
				}
				if gjson.GetBytes(body, "response.error").Exists() || gjson.GetBytes(body, "error").Exists() {
					failures++
					continue
				}
				if gjson.GetBytes(body, "type").String() == "response.completed" {
					require.True(t, recover)
					_ = harness.clientConn.Close(coderws.StatusNormalClosure, "done")
					break
				}
				if gjson.GetBytes(body, "type").String() == "response.failed" {
					failures++
				}
			}
			select {
			case <-harness.handlerDone:
			case <-ctx.Done():
				t.Fatal("handler did not finish")
			}
			require.EqualValues(t, 2, attempts.Load())
			if recover {
				require.Zero(t, failures)
				require.Zero(t, OpsErrorLogQueueLength())
			} else {
				require.Equal(t, 1, failures)
				require.EqualValues(t, 1, OpsErrorLogQueueLength())
				job := <-opsErrorLogQueue
				require.Equal(t, 401, *job.entry.UpstreamStatusCode)
			}
		})
	}
}

func TestOpenAIResponsesWebSocketHandshakeFinalFailureOps(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name   string
		status int
		body   string
		code   string
	}{
		{"empty_403", 403, "", "upstream_error"},
		{"json_401", 401, `{"error":{"code":"invalid_api_key","message":"invalid credential"}}`, "invalid_api_key"},
		{"json_429", 429, `{"error":{"code":"rate_limit_exceeded","message":"please wait"}}`, "rate_limit_exceeded"},
		{"html_502", 502, `<html>Authorization: Bearer private-secret</html>`, ""},
		{"truncated_400", 400, `{"error":{"code":"denied","message":"` + strings.Repeat("x", 2048) + `"}}`, "upstream_websocket_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupOpsErrorLogTestQueue(t, 8)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Request-Id", "req_handshake_ops")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer upstream.Close()
			ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			harness := newOpenAIWSPassthroughHandlerHarnessWithOps(t, upstream.URL, ops)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			require.NoError(t, harness.clientConn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.1","input":"test"}`)))
			failures := 0
			for {
				_, body, err := harness.clientConn.Read(ctx)
				if err != nil {
					require.NotEqual(t, coderws.StatusAbnormalClosure, coderws.CloseStatus(err))
					break
				}
				if gjson.GetBytes(body, "response.error").Exists() {
					failures++
					require.NotContains(t, string(body), "private-secret")
					require.NotContains(t, string(body), "<html>")
					if tc.code != "" {
						require.Equal(t, tc.code, gjson.GetBytes(body, "response.error.code").String())
					}
				}
			}
			require.Equal(t, 1, failures)
			select {
			case <-harness.handlerDone:
			case <-ctx.Done():
				t.Fatal("handler did not finish")
			}
			require.Equal(t, int64(1), OpsErrorLogQueueLength())
			job := <-opsErrorLogQueue
			require.NotNil(t, job.entry.UpstreamStatusCode)
			require.Equal(t, tc.status, *job.entry.UpstreamStatusCode)
			require.NotNil(t, job.entry.UpstreamErrorDetail)
			require.Contains(t, *job.entry.UpstreamErrorDetail, "req_handshake_ops")
			require.NotContains(t, *job.entry.UpstreamErrorDetail, "private-secret")
		})
	}
}

func TestOpenAIResponsesWebSocketStructuredHandshakeFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeCtxPool} {
		for _, tc := range []struct {
			name        string
			status      int
			message     string
			closeStatus coderws.StatusCode
		}{
			{"non_failover", http.StatusBadRequest, "The requested model is unavailable", coderws.StatusPolicyViolation},
			{"failover", http.StatusServiceUnavailable, "The model service is temporarily unavailable", coderws.StatusTryAgainLater},
			{"long_utf8", http.StatusBadRequest, strings.Repeat("模型暂不可用", 20), coderws.StatusPolicyViolation},
			{"transport", 0, "Upstream request failed", coderws.StatusInternalError},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if tc.status == 0 {
						conn, _, err := w.(http.Hijacker).Hijack()
						if err == nil {
							_ = conn.Close()
						}
						return
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "model_unavailable", "message": tc.message}})
				}))
				defer upstream.Close()
				harness := newOpenAIWSPassthroughHandlerHarnessWithMode(t, upstream.URL, mode)
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				require.NoError(t, harness.clientConn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.1","input":"test"}`)))
				terminalCount := 0
				for {
					_, payload, err := harness.clientConn.Read(ctx)
					if err != nil {
						var closeErr coderws.CloseError
						require.ErrorAs(t, err, &closeErr)
						wantStatus := tc.closeStatus
						if mode == service.OpenAIWSIngressModeCtxPool && tc.status == http.StatusBadRequest {
							wantStatus = coderws.StatusInternalError // generic branch preserves its existing status
						}
						require.Equal(t, wantStatus, closeErr.Code)
						require.NotEmpty(t, closeErr.Reason)
						require.True(t, strings.HasPrefix(tc.message, closeErr.Reason))
						require.True(t, utf8.ValidString(closeErr.Reason))
						require.LessOrEqual(t, len(closeErr.Reason), 120)
						break
					}
					if gjson.GetBytes(payload, "response.error").Exists() {
						terminalCount++
						wantCode := "model_unavailable"
						if tc.status == 0 {
							wantCode = "upstream_error"
						}
						require.Equal(t, wantCode, gjson.GetBytes(payload, "response.error.code").String())
						require.Equal(t, tc.message, gjson.GetBytes(payload, "response.error.message").String())
					}
				}
				require.Equal(t, 1, terminalCount, "exactly one terminal error event before close")
			})
		}
	}
}

func TestOpenAIResponsesWebSocketV2PassthroughCyberMarkIsConsumedAfterTurn(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstreamDone := make(chan struct{})
	secondUpstreamFrame := make(chan []byte, 1)
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(upstreamDone)
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		require.NoError(t, err)
		defer func() { _ = conn.CloseNow() }()

		readCtx, cancelRead := context.WithTimeout(r.Context(), 3*time.Second)
		_, _, err = conn.Read(readCtx)
		cancelRead()
		require.NoError(t, err)

		failed := []byte(`{"type":"response.failed","response":{"id":"resp_cyber_handler","model":"gpt-5.1","error":{"code":"cyber_policy","message":"blocked by upstream policy"},"usage":{"input_tokens":11,"output_tokens":3}}}`)
		writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
		err = conn.Write(writeCtx, coderws.MessageText, failed)
		cancelWrite()
		require.NoError(t, err)

		readCtx, cancelRead = context.WithTimeout(r.Context(), 3*time.Second)
		_, second, err := conn.Read(readCtx)
		cancelRead()
		if err != nil {
			return
		}
		secondUpstreamFrame <- append([]byte(nil), second...)

		completed := []byte(`{"type":"response.completed","response":{"id":"resp_cyber_handler_turn_2","model":"gpt-5.1","usage":{"input_tokens":1,"output_tokens":1}}}`)
		writeCtx, cancelWrite = context.WithTimeout(r.Context(), 3*time.Second)
		err = conn.Write(writeCtx, coderws.MessageText, completed)
		cancelWrite()
		require.NoError(t, err)
	}))
	defer upstreamServer.Close()
	harness := newOpenAIWSPassthroughHandlerHarness(t, upstreamServer.URL)

	requestPayload := `{"type":"response.create","model":"gpt-5.1","prompt_cache_key":"cyber-session-1","input":"test"}`
	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err := harness.clientConn.Write(writeCtx, coderws.MessageText, []byte(requestPayload))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, event, err := harness.clientConn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	require.Equal(t, "response.failed", gjson.GetBytes(event, "type").String())

	require.Eventually(t, func() bool {
		logs := harness.moderationRepo.logSnapshot()
		return len(logs) == 1 && logs[0].Action == service.ContentModerationActionCyberPolicy &&
			strings.Contains(logs[0].Error, "upstream_usage=in:11,out:3")
	}, 3*time.Second, 10*time.Millisecond, "handler AfterTurn must call recordCyberPolicyIfMarked and write the risk-control event")

	keyCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	keyCtx.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(requestPayload))
	blockKey := service.CyberSessionExplicitBlockKey(harness.apiKey.ID, keyCtx, []byte(requestPayload))
	require.NotEmpty(t, blockKey)
	store, ok := harness.gatewayCache.(service.CyberSessionBlockStore)
	require.True(t, ok)
	require.Eventually(t, func() bool {
		matched, findErr := store.FindCyberSessionBlocked(context.Background(), []string{blockKey})
		return findErr == nil && matched == blockKey
	}, 3*time.Second, 10*time.Millisecond, "handler AfterTurn must write the cyber session block table")

	writeCtx, cancelWrite = context.WithTimeout(context.Background(), 3*time.Second)
	err = harness.clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.1","prompt_cache_key":"cyber-session-1","input":"follow-up"}`))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead = context.WithTimeout(context.Background(), 3*time.Second)
	_, _, err = harness.clientConn.Read(readCtx)
	cancelRead()
	var closeErr coderws.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusPolicyViolation, closeErr.Code)
	// closeOpenAIClientWS caps close reasons at 120 bytes; passthrough must expose
	// the same client-visible prefix rather than dropping the close frame.
	require.Equal(t, "该会话已被网络安全策略屏蔽，请开启新会话 / This session is blocked by cyber-security policy, please ", closeErr.Reason)
	select {
	case <-harness.handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("websocket handler did not exit")
	}
	select {
	case <-upstreamDone:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream websocket did not exit")
	}
	select {
	case second := <-secondUpstreamFrame:
		t.Fatalf("blocked follow-up reached upstream: %s", second)
	default:
	}
}

func TestOpenAIResponsesWebSocketV2PassthroughNonCyberTurnAllowsFollowup(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstreamDone := make(chan struct{})
	secondUpstreamFrame := make(chan []byte, 1)
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(upstreamDone)
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		require.NoError(t, err)
		defer func() { _ = conn.CloseNow() }()

		readCtx, cancelRead := context.WithTimeout(r.Context(), 3*time.Second)
		_, _, err = conn.Read(readCtx)
		cancelRead()
		require.NoError(t, err)

		firstCompleted := []byte(`{"type":"response.completed","response":{"id":"resp_non_cyber_handler_turn_1","model":"gpt-5.1","usage":{"input_tokens":2,"output_tokens":1}}}`)
		writeCtx, cancelWrite := context.WithTimeout(r.Context(), 3*time.Second)
		err = conn.Write(writeCtx, coderws.MessageText, firstCompleted)
		cancelWrite()
		require.NoError(t, err)

		readCtx, cancelRead = context.WithTimeout(r.Context(), 3*time.Second)
		_, second, err := conn.Read(readCtx)
		cancelRead()
		require.NoError(t, err)
		secondUpstreamFrame <- append([]byte(nil), second...)

		secondCompleted := []byte(`{"type":"response.completed","response":{"id":"resp_non_cyber_handler_turn_2","model":"gpt-5.1","usage":{"input_tokens":3,"output_tokens":1}}}`)
		writeCtx, cancelWrite = context.WithTimeout(r.Context(), 3*time.Second)
		err = conn.Write(writeCtx, coderws.MessageText, secondCompleted)
		cancelWrite()
		require.NoError(t, err)

		readCtx, cancelRead = context.WithTimeout(r.Context(), 3*time.Second)
		_, _, _ = conn.Read(readCtx)
		cancelRead()
	}))
	defer upstreamServer.Close()
	harness := newOpenAIWSPassthroughHandlerHarness(t, upstreamServer.URL)

	firstPayload := `{"type":"response.create","model":"gpt-5.1","prompt_cache_key":"non-cyber-session-1","input":"first"}`
	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	err := harness.clientConn.Write(writeCtx, coderws.MessageText, []byte(firstPayload))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, firstEvent, err := harness.clientConn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	require.Equal(t, "resp_non_cyber_handler_turn_1", gjson.GetBytes(firstEvent, "response.id").String())

	secondPayload := `{"type":"response.create","model":"gpt-5.1","prompt_cache_key":"non-cyber-session-1","input":"follow-up"}`
	writeCtx, cancelWrite = context.WithTimeout(context.Background(), 3*time.Second)
	err = harness.clientConn.Write(writeCtx, coderws.MessageText, []byte(secondPayload))
	cancelWrite()
	require.NoError(t, err)

	readCtx, cancelRead = context.WithTimeout(context.Background(), 3*time.Second)
	_, secondEvent, err := harness.clientConn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	require.Equal(t, "resp_non_cyber_handler_turn_2", gjson.GetBytes(secondEvent, "response.id").String())
	require.Empty(t, harness.moderationRepo.logSnapshot())

	keyCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	keyCtx.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", strings.NewReader(firstPayload))
	blockKey := service.CyberSessionExplicitBlockKey(harness.apiKey.ID, keyCtx, []byte(firstPayload))
	require.NotEmpty(t, blockKey)
	store, ok := harness.gatewayCache.(service.CyberSessionBlockStore)
	require.True(t, ok)
	matched, findErr := store.FindCyberSessionBlocked(context.Background(), []string{blockKey})
	require.NoError(t, findErr)
	require.Empty(t, matched)

	require.NoError(t, harness.clientConn.Close(coderws.StatusNormalClosure, "done"))
	select {
	case <-harness.handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("non-cyber websocket handler did not exit")
	}
	select {
	case <-upstreamDone:
	case <-time.After(3 * time.Second):
		t.Fatal("non-cyber upstream websocket did not exit")
	}
	select {
	case second := <-secondUpstreamFrame:
		require.JSONEq(t, secondPayload, string(second))
	default:
		t.Fatal("non-cyber follow-up did not reach upstream")
	}
}
