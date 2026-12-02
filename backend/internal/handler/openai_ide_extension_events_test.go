package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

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
