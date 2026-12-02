package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type quotaFlushResultWriter struct {
	*httptest.ResponseRecorder
	err     error
	flushes int
}

func (w *quotaFlushResultWriter) FlushError() error { w.flushes++; return w.err }
func (w *quotaFlushResultWriter) Flush()            { _ = w.FlushError() }

func TestGatewayInitialQuotaFlushObservation(t *testing.T) {
	for _, flushErr := range []error{nil, httputil.ErrFlushUnobserved, io.ErrClosedPipe, errors.Join(httputil.ErrFlushUnobserved, io.ErrClosedPipe)} {
		for _, mode := range []string{"observed", "standard", "void"} {
			t.Run(fmt.Sprintf("%s/%v", mode, flushErr), func(t *testing.T) {
				base := &quotaFlushResultWriter{ResponseRecorder: httptest.NewRecorder(), err: flushErr}
				c, _ := gin.CreateTestContext(base)
				writer := &gatewayInitialQuotaWriter{ResponseWriter: c.Writer}
				var err error
				switch mode {
				case "observed":
					err = httputil.FlushResponseWriter(writer)
				case "standard":
					err = http.NewResponseController(writer).Flush()
				default:
					writer.Flush()
				}
				want := flushErr
				if mode == "void" || mode == "standard" && flushErr == httputil.ErrFlushUnobserved {
					want = nil
				}
				require.Equal(t, want, err)
				require.Equal(t, 1, base.flushes)
				require.True(t, c.Writer.Written())
				require.Empty(t, base.Body.String(), "flush does not inject quota ahead of the first write")
			})
		}
	}
}

func TestOpenAIIDEExtensionEvents_SkipWhenNotAllowed(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name  string
		write func(c *gin.Context, streamStarted *bool) bool
	}{
		{
			name: "queue_message",
			write: func(c *gin.Context, streamStarted *bool) bool {
				return writeOpenAIStreamQueueMessageEvent(c, streamStarted, "排队中")
			},
		},
		{
			name: "quota_balance",
			write: func(c *gin.Context, streamStarted *bool) bool {
				return writeOpenAIQuotaBalanceEvent(c, streamStarted, &service.APIKey{User: &service.User{Balance: 50}}, nil)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
			streamStarted := false

			written := tc.write(c, &streamStarted)

			require.False(t, written)
			require.False(t, streamStarted)
			require.Empty(t, w.Body.String())
		})
	}
}

func TestOpenAIIDEExtensionEvents_ContextIsFailClosed(t *testing.T) {
	require.False(t, openAIIDEExtensionEventsAllowed(context.Background()))
	require.False(t, openAIIDEExtensionEventsAllowed(detachedOpenAIIDEExtensionEventsContext(context.Background())))
}

func TestWriteOpenAIWSQueueMessageEvent_SkipsWhenIDEExtensionEventsNotAllowed(t *testing.T) {
	require.NoError(t, writeOpenAIWSQueueMessageEvent(context.Background(), nil, "排队中"))
}

func TestOpenAIKiroQueueNotifierStream_WritesForNarraForkUserAgent(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/openai/v1/responses", nil)
	c.Request.Header.Set("User-Agent", "NarraFork/1.0")
	h := &OpenAIGatewayHandler{gatewayService: newOpenAIIDEExtensionGatewayServiceForTest()}
	bindOpenAIIDEExtensionEventAllowance(c, h)

	streamStarted := false
	bindOpenAIStreamQueueNotifier(c, &streamStarted)
	service.NotifyQueueUpdate(c.Request.Context(), service.QueueUpdate{PositionAhead: 2, QueueLength: 3, Reason: service.QueueUpdateReasonWaiting})
	service.NotifyQueueUpdate(c.Request.Context(), service.QueueUpdate{PositionAhead: 0, QueueLength: 0, Reason: service.QueueUpdateReasonAcquired})

	body := w.Body.String()
	require.True(t, streamStarted)
	require.Contains(t, body, "event: queueEvent")
	require.Contains(t, body, `"queueMessage":"排队中 前面剩余 2 个请求...."`)
	require.Contains(t, body, `"queueMessage":""`)
}

func TestOpenAIKiroQueueNotifierStream_SkipsForPlainUserAgent(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/openai/v1/responses", nil)
	c.Request.Header.Set("User-Agent", "plain browser")
	h := &OpenAIGatewayHandler{gatewayService: newOpenAIIDEExtensionGatewayServiceForTest()}
	bindOpenAIIDEExtensionEventAllowance(c, h)

	streamStarted := false
	bindOpenAIStreamQueueNotifier(c, &streamStarted)
	service.NotifyQueueUpdate(c.Request.Context(), service.QueueUpdate{PositionAhead: 1, QueueLength: 2, Reason: service.QueueUpdateReasonWaiting})

	require.False(t, streamStarted)
	require.NotContains(t, w.Body.String(), "queueEvent")
}

func TestOpenAIWSAccountQueueInvalidationClearsQueueEvent(t *testing.T) {
	var validateCalls atomic.Int32
	cache := &concurrencyCacheMock{
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) {
			return false, nil
		},
	}
	h := &OpenAIGatewayHandler{
		concurrencyHelper: NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Millisecond),
	}
	accountID := int64(88001)
	serverErrCh := make(chan error, 1)
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, nil)
		if err != nil {
			serverErrCh <- err
			return
		}
		defer func() { _ = conn.CloseNow() }()

		ctx := withOpenAIIDEExtensionEventsAllowed(r.Context(), true)
		_, err = h.acquireOpenAIWSAccountSlotWithQueue(ctx, conn, &service.AccountWaitPlan{
			AccountID:      accountID,
			MaxConcurrency: 1,
			MaxWaiting:     2,
			Timeout:        time.Second,
			ValidateAccountForWait: func(context.Context) error {
				if validateCalls.Add(1) >= 2 {
					return &service.AccountWaitPlanInvalidError{
						AccountID: accountID,
						Reason:    service.AccountWaitPlanInvalidNotFound,
						Err:       service.ErrAccountNotFound,
					}
				}
				return nil
			},
		})
		serverErrCh <- err
	}))
	defer wsServer.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
	clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(wsServer.URL, "http"), nil)
	cancelDial()
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	readCtx, cancelRead := context.WithTimeout(context.Background(), 3*time.Second)
	_, queuedEvent, err := clientConn.Read(readCtx)
	require.NoError(t, err)
	_, clearedEvent, err := clientConn.Read(readCtx)
	cancelRead()
	require.NoError(t, err)
	require.Equal(t, "queueEvent", gjson.GetBytes(queuedEvent, "type").String())
	require.NotEmpty(t, gjson.GetBytes(queuedEvent, "queueMessage").String())
	require.Equal(t, "queueEvent", gjson.GetBytes(clearedEvent, "type").String())
	require.Empty(t, gjson.GetBytes(clearedEvent, "queueMessage").String())

	select {
	case acquireErr := <-serverErrCh:
		require.True(t, service.IsAccountWaitPlanInvalid(acquireErr))
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for account wait-plan invalidation")
	}
	require.Zero(t, atomic.LoadInt32(&cache.accountWaitCount), "invalidated queue entry must release its wait counter")
}

func newGatewayInitialQuotaContext(w http.ResponseWriter) *gin.Context {
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)
	c.Request.Header.Set("User-Agent", "NarraFork/1.0")
	bindIDEExtensionEventAllowance(c, service.NewSettingService(nil, &config.Config{}))
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{User: &service.User{ID: 42, Balance: 50}})
	return c
}

func TestGatewayInitialQuotaWriter_Gates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, userAgent, contentType string
		stream, wantQuota            bool
		status                       int
	}{
		{"sse", "NarraFork/1.0", "text/event-stream", true, true, 200},
		{"sse_parameters", "NarraFork/1.0", "text/event-stream; charset=utf-8", true, true, 200},
		{"ua_rejected", "plain browser", "text/event-stream", true, false, 200},
		{"non_stream", "NarraFork/1.0", "text/event-stream", false, false, 200},
		{"json", "NarraFork/1.0", "application/json", true, false, 200},
		{"missing_content_type", "NarraFork/1.0", "", true, false, 200},
		{"error", "NarraFork/1.0", "text/event-stream", true, false, 502},
		{"redirect", "NarraFork/1.0", "text/event-stream", true, false, 307},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c := newGatewayInitialQuotaContext(rec)
			c.Request.Header.Set("User-Agent", tc.userAgent)
			bindIDEExtensionEventAllowance(c, service.NewSettingService(nil, &config.Config{}))
			original := c.Writer
			restore := wrapGatewayStreamInitialEvents(c, tc.stream, nil)
			c.Writer.Header().Set("Content-Type", tc.contentType)
			c.Writer.WriteHeader(tc.status)
			const business = "data: business\n\n"
			n, err := c.Writer.Write([]byte(business))
			require.NoError(t, err)
			require.Equal(t, len(business), n)
			require.Equal(t, tc.status, c.Writer.Status())
			require.Equal(t, rec.Body.Len(), c.Writer.Size())
			require.True(t, c.Writer.Written())
			require.Equal(t, tc.wantQuota, strings.HasPrefix(rec.Body.String(), "event: quotaBalanceEvent\n"))
			require.True(t, strings.HasSuffix(rec.Body.String(), business))
			restore()
			require.Same(t, original, c.Writer)
		})
	}
}

func TestGatewayInitialQuotaWriter_LazyWithoutPrefixFlush(t *testing.T) {
	rec := httptest.NewRecorder()
	c := newGatewayInitialQuotaContext(rec)
	restore := wrapGatewayStreamInitialEvents(c, true, nil)
	defer restore()
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.WriteHeader(http.StatusOK)
	require.False(t, c.Writer.Written())
	require.Equal(t, -1, c.Writer.Size())
	require.Empty(t, rec.Body.String())
	c.Writer.WriteHeaderNow()
	c.Writer.Flush()
	_, err := c.Writer.Write(nil)
	require.NoError(t, err)
	_, err = c.Writer.WriteString("")
	require.NoError(t, err)
	require.Empty(t, rec.Body.String())
	require.Zero(t, gatewayStreamInitialQuotaBytes(c))
	rec.Flushed = false
	const business = "data: business\n\n"
	n, err := c.Writer.WriteString(business)
	require.NoError(t, err)
	require.Equal(t, len(business), n)
	require.False(t, rec.Flushed, "the prefix must use the business writer's flush timing")
	require.Equal(t, rec.Body.Len(), c.Writer.Size())
	require.Equal(t, rec.Body.Len()-len(business), gatewayStreamInitialQuotaBytes(c))
}

type gatewayQuotaUsageStatsStub struct{ calls int }

func (s *gatewayQuotaUsageStatsStub) GetUserActualCostSummary(context.Context, int64, time.Time, time.Time, time.Time, time.Time) (*service.UserActualCostSummary, error) {
	s.calls++
	return &service.UserActualCostSummary{TodayActualCost: 2, WeeklyActualCost: 3, MonthlyActualCost: 4}, nil
}

func TestGatewayInitialQuotaWriter_CurrentBillingAndOncePerStream(t *testing.T) {
	for _, crossGroup := range []bool{false, true} {
		t.Run(fmt.Sprintf("subscription/cross_group_%t", crossGroup), func(t *testing.T) {
			rec := httptest.NewRecorder()
			c := newGatewayInitialQuotaContext(rec)
			original := c.Writer
			restore := wrapGatewayStreamInitialEvents(c, true, nil)
			// An attempt which did not write leaves the real retry snapshot untouched.
			restore()
			require.Same(t, original, c.Writer)
			require.Equal(t, -1, c.Writer.Size())
			limit := 100.0
			group := &service.Group{ID: 9, Name: "付款订阅", SubscriptionType: service.SubscriptionTypeSubscription, DailyLimitUSD: &limit}
			requestGroup := group
			if crossGroup {
				requestGroup = &service.Group{ID: 8, Name: "请求按量组"}
			}
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{Group: requestGroup, User: &service.User{Balance: 999}})
			windowStart := time.Now().Add(-time.Hour)
			c.Set(string(middleware.ContextKeySubscription), &service.UserSubscription{Group: group, DailyWindowStart: &windowStart, DailyUsageUSD: 25, ExpiresAt: time.Now().Add(time.Hour)})
			restore = wrapGatewayStreamInitialEvents(c, true, nil)
			c.Writer.Header().Set("Content-Type", "text/event-stream")
			_, err := c.Writer.WriteString("data: first\n\n")
			require.NoError(t, err)
			quotaBytes := gatewayStreamInitialQuotaBytes(c)
			_, err = c.Writer.Write([]byte("data: second\n\n"))
			require.NoError(t, err)
			restore()
			require.Same(t, original, c.Writer)
			require.Equal(t, 1, strings.Count(rec.Body.String(), "event: quotaBalanceEvent"))
			require.Contains(t, rec.Body.String(), `"quotaBalance":"$75.00"`)
			require.Contains(t, rec.Body.String(), "付款订阅")
			require.Equal(t, quotaBytes, gatewayStreamInitialQuotaBytes(c))
			require.Equal(t, rec.Body.Len(), original.Size())
		})
	}
	t.Run("balance_details", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c := newGatewayInitialQuotaContext(rec)
		stats := &gatewayQuotaUsageStatsStub{}
		restore := wrapGatewayStreamInitialEvents(c, true, stats)
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		_, err := c.Writer.WriteString("data: business\n\n")
		require.NoError(t, err)
		restore()
		require.Equal(t, 1, stats.calls)
		require.Contains(t, rec.Body.String(), `"quotaBalance":"$50.00"`)
		require.Contains(t, rec.Body.String(), `"detailedQuotaBalance":"今日消费 $2.00\n本周消费 $3.00\n本月消费 $4.00"`)
	})
	t.Run("existing_openai_marker", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c := newGatewayInitialQuotaContext(rec)
		c.Set(openAIQuotaBalanceEventWrittenKey, true)
		restore := wrapGatewayStreamInitialEvents(c, true, nil)
		defer restore()
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		_, err := c.Writer.WriteString("data: business\n\n")
		require.NoError(t, err)
		require.Equal(t, "data: business\n\n", rec.Body.String())
	})
	t.Run("missing_payload", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c := newGatewayInitialQuotaContext(rec)
		c.Set(string(middleware.ContextKeyAPIKey), (*service.APIKey)(nil))
		restore := wrapGatewayStreamInitialEvents(c, true, nil)
		defer restore()
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		_, err := c.Writer.WriteString("data: business\n\n")
		require.NoError(t, err)
		require.Equal(t, "data: business\n\n", rec.Body.String())
	})
}

type gatewayQuotaFaultRecorder struct {
	*httptest.ResponseRecorder
	calls, failCall, limit int
	err                    error
}

func (w *gatewayQuotaFaultRecorder) Write(data []byte) (int, error) {
	return w.WriteString(string(data))
}

func (w *gatewayQuotaFaultRecorder) WriteString(data string) (int, error) {
	w.calls++
	if w.calls == w.failCall {
		n, _ := w.ResponseRecorder.WriteString(data[:w.limit])
		return n, w.err
	}
	return w.ResponseRecorder.WriteString(data)
}

func TestGatewayInitialQuotaWriter_ShortWritesAndFailures(t *testing.T) {
	broken := errors.New("connection closed")
	for _, tc := range []struct {
		name            string
		useString       bool
		failCall, limit int
		err, wantErr    error
	}{
		{"prefix_short", false, 1, 5, nil, io.ErrShortWrite},
		{"prefix_failed", false, 1, 0, broken, broken},
		{"prefix_partial_failure", false, 1, 5, broken, broken},
		{"prefix_short_string", true, 1, 5, nil, io.ErrShortWrite},
		{"business_short", false, 2, 5, nil, io.ErrShortWrite},
		{"business_failed", false, 2, 0, broken, broken},
		{"business_short_string", true, 2, 5, nil, io.ErrShortWrite},
		{"business_failed_string", true, 2, 0, broken, broken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &gatewayQuotaFaultRecorder{ResponseRecorder: httptest.NewRecorder(), failCall: tc.failCall, limit: tc.limit, err: tc.err}
			c := newGatewayInitialQuotaContext(rec)
			restore := wrapGatewayStreamInitialEvents(c, true, nil)
			c.Writer.Header().Set("Content-Type", "text/event-stream")
			const business = "data: business\n\n"
			var n int
			var err error
			if tc.useString {
				n, err = c.Writer.WriteString(business)
			} else {
				n, err = c.Writer.Write([]byte(business))
			}
			require.ErrorIs(t, err, tc.wantErr)
			restore()
			if tc.failCall == 1 {
				require.Zero(t, n, "prefix bytes do not count as business bytes")
				require.Equal(t, tc.limit, gatewayStreamInitialQuotaBytes(c))
				n, err = c.Writer.Write([]byte(business))
				require.Zero(t, n)
				require.ErrorIs(t, err, tc.wantErr)
				n, err = c.Writer.WriteString(business)
				require.Zero(t, n)
				require.ErrorIs(t, err, tc.wantErr)
				require.Equal(t, 1, rec.calls, "a damaged prefix must block fallback output")
			} else {
				require.Equal(t, tc.limit, n)
			}
			require.Equal(t, rec.Body.Len(), c.Writer.Size())
		})
	}
}

type gatewayQuotaConversionWriter struct{ gin.ResponseWriter }

func (w *gatewayQuotaConversionWriter) WriteString(data string) (int, error) {
	_, err := w.ResponseWriter.WriteString(strings.ToUpper(data))
	return len(data), err
}

func TestGatewayInitialQuotaWriter_NestedConversion(t *testing.T) {
	rec := httptest.NewRecorder()
	c := newGatewayInitialQuotaContext(rec)
	restore := wrapGatewayStreamInitialEvents(c, true, nil)
	defer restore()
	quotaWriter := c.Writer
	require.Same(t, quotaWriter.(*gatewayInitialQuotaWriter).ResponseWriter, quotaWriter.(*gatewayInitialQuotaWriter).Unwrap())
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	converter := &gatewayQuotaConversionWriter{ResponseWriter: quotaWriter}
	_, err := converter.WriteString("data: converted\n\n")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(rec.Body.String(), "event: quotaBalanceEvent\n"))
	require.Contains(t, rec.Body.String(), "DATA: CONVERTED\n\n")
	require.Equal(t, 1, strings.Count(rec.Body.String(), "event: quotaBalanceEvent"))
	require.Equal(t, rec.Body.Len(), quotaWriter.Size())
}

func TestGatewayInitialQuotaWriter_HeartbeatFallbackAndAttemptRestoration(t *testing.T) {
	rec := httptest.NewRecorder()
	c := newGatewayInitialQuotaContext(rec)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	original := c.Writer
	// Queue output happens outside the attempt wrapper.
	n, err := c.Writer.WriteString(":\n\n")
	require.NoError(t, err)
	recordGatewayStreamHeartbeat(c, n)
	require.NotContains(t, rec.Body.String(), "quotaBalanceEvent")
	restore := wrapGatewayStreamInitialEvents(c, true, nil)
	n, err = c.Writer.WriteString(":\n\n")
	require.NoError(t, err)
	recordGatewayStreamHeartbeat(c, n)
	restore()
	require.Same(t, original, c.Writer)
	require.True(t, gatewayStreamHasOnlyHeartbeats(c))
	require.False(t, gatewayForwardErrorAlreadyCommunicated(c, original.Size(), errors.New("upstream failed")))
	require.True(t, (&GatewayHandler{}).ensureForwardErrorResponse(c, true))
	require.Contains(t, rec.Body.String(), "event: response.failed\n")
	require.False(t, gatewayStreamHasOnlyHeartbeats(c))
	require.Equal(t, 1, strings.Count(rec.Body.String(), "event: quotaBalanceEvent"))
}

type gatewayQuotaBlockingUsageStatsProvider struct {
	started chan context.Context
	result  chan error
}

func (p *gatewayQuotaBlockingUsageStatsProvider) GetUserActualCostSummary(ctx context.Context, _ int64, _, _, _, _ time.Time) (*service.UserActualCostSummary, error) {
	p.started <- ctx
	<-ctx.Done()
	p.result <- ctx.Err()
	return nil, ctx.Err()
}

func TestGatewayInitialQuotaWriter_UsageDetailsBoundedByRequest(t *testing.T) {
	for _, cancelRequest := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel_%t", cancelRequest), func(t *testing.T) {
			rec := httptest.NewRecorder()
			c := newGatewayInitialQuotaContext(rec)
			ctx, cancel := context.WithCancel(c.Request.Context())
			defer cancel()
			c.Request = c.Request.WithContext(ctx)
			stats := &gatewayQuotaBlockingUsageStatsProvider{started: make(chan context.Context, 1), result: make(chan error, 1)}
			restore := wrapGatewayStreamInitialEvents(c, true, stats)
			defer restore()
			c.Writer.Header().Set("Content-Type", "text/event-stream")
			writer := c.Writer
			done := make(chan error, 1)
			go func() {
				_, err := writer.WriteString("data: business\n\n")
				done <- err
			}()
			var lookupCtx context.Context
			select {
			case lookupCtx = <-stats.started:
			case <-time.After(2 * time.Second):
				t.Fatal("usage lookup did not start")
			}
			deadline, ok := lookupCtx.Deadline()
			require.True(t, ok)
			require.LessOrEqual(t, time.Until(deadline), gatewayInitialQuotaUsageStatsTimeout)
			wantErr := context.DeadlineExceeded
			if cancelRequest {
				wantErr = context.Canceled
				cancel()
			}
			select {
			case err := <-done:
				require.NoError(t, err, "missing detail must not prevent the quota and business frames")
			case <-time.After(gatewayInitialQuotaUsageStatsTimeout + 2*time.Second):
				t.Fatal("stream remained blocked on optional usage detail")
			}
			require.ErrorIs(t, <-stats.result, wantErr)
			writer.Flush()
			require.Equal(t, http.StatusOK, writer.Status())
			require.Equal(t, rec.Body.Len(), writer.Size())
			require.Equal(t, "event: quotaBalanceEvent\ndata: {\"quotaBalance\":\"$50.00\"}\n\ndata: business\n\n", rec.Body.String())
		})
	}
}

func newOpenAIIDEExtensionGatewayServiceForTest() *service.OpenAIGatewayService {
	return service.NewOpenAIGatewayService(
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		&config.Config{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		service.NewSettingService(nil, &config.Config{}),
	)
}
