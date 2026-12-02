package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
)

type openAIIDEExtensionEventsAllowedContextKey struct{}

const openAIIDEExtensionEventsAllowedGinKey = "openai_ide_extension_events_allowed"

func withOpenAIIDEExtensionEventsAllowed(ctx context.Context, allowed bool) context.Context {
	return context.WithValue(ctx, openAIIDEExtensionEventsAllowedContextKey{}, allowed)
}

func openAIIDEExtensionEventsAllowed(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	allowed, _ := ctx.Value(openAIIDEExtensionEventsAllowedContextKey{}).(bool)
	return allowed
}

func detachedOpenAIIDEExtensionEventsContext(parent context.Context) context.Context {
	return withOpenAIIDEExtensionEventsAllowed(context.Background(), openAIIDEExtensionEventsAllowed(parent))
}

func setOpenAIIDEExtensionEventsAllowed(c *gin.Context, allowed bool) {
	if c == nil {
		return
	}
	c.Set(openAIIDEExtensionEventsAllowedGinKey, allowed)
	if c.Request != nil {
		c.Request = c.Request.WithContext(withOpenAIIDEExtensionEventsAllowed(c.Request.Context(), allowed))
	}
}

func openAIIDEExtensionEventsAllowedForGin(c *gin.Context) bool {
	if c == nil {
		return false
	}
	if value, ok := c.Get(openAIIDEExtensionEventsAllowedGinKey); ok {
		allowed, _ := value.(bool)
		return allowed
	}
	if c.Request == nil {
		return false
	}
	return openAIIDEExtensionEventsAllowed(c.Request.Context())
}

func bindOpenAIIDEExtensionEventAllowance(c *gin.Context, h *OpenAIGatewayHandler) {
	if c == nil || c.Request == nil || h == nil || h.gatewayService == nil {
		setOpenAIIDEExtensionEventsAllowed(c, false)
		return
	}
	bindIDEExtensionEventAllowance(c, h.gatewayService)
}

type ideExtensionEventAllowance interface {
	ShouldSendIDEExtensionEvents(context.Context, string) bool
}

func bindIDEExtensionEventAllowance(c *gin.Context, settings ideExtensionEventAllowance) {
	allowed := c != nil && c.Request != nil && settings != nil &&
		settings.ShouldSendIDEExtensionEvents(c.Request.Context(), strings.TrimSpace(c.GetHeader("User-Agent")))
	setOpenAIIDEExtensionEventsAllowed(c, allowed)
}

func (h *GatewayHandler) bindIDEExtensionEventAllowance(c *gin.Context) {
	if h != nil && h.settingService != nil {
		bindIDEExtensionEventAllowance(c, h.settingService)
	} else if h != nil && h.openAIGatewayService != nil {
		bindIDEExtensionEventAllowance(c, h.openAIGatewayService)
	} else {
		setOpenAIIDEExtensionEventsAllowed(c, false)
	}
}

const gatewayInitialQuotaStateKey = "gateway_initial_quota_state"

// Optional usage detail must not delay a stream beyond a short metadata lookup.
const gatewayInitialQuotaUsageStatsTimeout = 500 * time.Millisecond

type gatewayQuotaRequestUsageStatsProvider struct {
	context.Context
	provider openAIQuotaBalanceUsageStatsProvider
}

func (p gatewayQuotaRequestUsageStatsProvider) GetUserActualCostSummary(_ context.Context, userID int64, dayStart, weekStart, monthStart, endTime time.Time) (*service.UserActualCostSummary, error) {
	ctx, cancel := context.WithTimeout(p.Context, gatewayInitialQuotaUsageStatsTimeout)
	defer cancel()
	return p.provider.GetUserActualCostSummary(ctx, userID, dayStart, weekStart, monthStart, endTime)
}

// After a partial prefix, restoration still removes the injector, but leaves a
// terminal write guard so handler fallbacks cannot append to the damaged frame.
type gatewayInitialQuotaFailedWriter struct {
	gin.ResponseWriter
	err error
}

func (w *gatewayInitialQuotaFailedWriter) Write([]byte) (int, error)       { return 0, w.err }
func (w *gatewayInitialQuotaFailedWriter) WriteString(string) (int, error) { return 0, w.err }
func (w *gatewayInitialQuotaFailedWriter) Unwrap() http.ResponseWriter     { return w.ResponseWriter }

// The state belongs to the request, not an account attempt. In particular, a
// partial prefix must never be retried or followed by another SSE frame.
type gatewayInitialQuotaState struct {
	writtenBytes int
	writeErr     error
}

type gatewayInitialQuotaWriter struct {
	gin.ResponseWriter
	context            *gin.Context
	state              *gatewayInitialQuotaState
	usageStatsProvider openAIQuotaBalanceUsageStatsProvider
}

func (h *GatewayHandler) wrapGatewayStreamInitialEvents(c *gin.Context, stream bool) func() {
	var provider openAIQuotaBalanceUsageStatsProvider
	if h != nil {
		provider = h.usageService
	}
	return wrapGatewayStreamInitialEvents(c, stream, provider)
}

// Install only around a Forward (or local mock stream), after queue admission.
// The captured writer is downstream of any protocol conversion in Forward.
func wrapGatewayStreamInitialEvents(c *gin.Context, stream bool, provider openAIQuotaBalanceUsageStatsProvider) func() {
	if c == nil || c.Writer == nil || !stream || !openAIIDEExtensionEventsAllowedForGin(c) {
		return func() {}
	}
	value, _ := c.Get(gatewayInitialQuotaStateKey)
	state, _ := value.(*gatewayInitialQuotaState)
	if state == nil {
		state = &gatewayInitialQuotaState{}
		c.Set(gatewayInitialQuotaStateKey, state)
	}
	original := c.Writer
	c.Writer = &gatewayInitialQuotaWriter{
		ResponseWriter: original, context: c, state: state,
		usageStatsProvider: provider,
	}
	return func() {
		if err := state.writeErr; err != nil {
			c.Writer = &gatewayInitialQuotaFailedWriter{ResponseWriter: original, err: err}
		} else {
			c.Writer = original
		}
	}
}

func gatewayStreamInitialQuotaBytes(c *gin.Context) int {
	value, _ := c.Get(gatewayInitialQuotaStateKey)
	state, _ := value.(*gatewayInitialQuotaState)
	if state == nil {
		return 0
	}
	return state.writtenBytes
}

func (w *gatewayInitialQuotaWriter) writeInitialQuota() error {
	if w.state.writeErr != nil {
		return w.state.writeErr
	}
	if written, _ := w.context.Get(openAIQuotaBalanceEventWrittenKey); written == true {
		return nil
	}
	status := w.ResponseWriter.Status()
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil
	}
	mediaType, _, err := mime.ParseMediaType(w.Header().Get("Content-Type"))
	if err != nil || mediaType != "text/event-stream" {
		return nil
	}
	apiKey, _ := middleware.GetAPIKeyFromContext(w.context)
	subscription, _ := middleware.GetSubscriptionFromContext(w.context)
	provider := firstOpenAIQuotaBalanceUsageStatsProvider([]openAIQuotaBalanceUsageStatsProvider{w.usageStatsProvider})
	if provider != nil {
		ctx := context.Background()
		if w.context.Request != nil {
			ctx = w.context.Request.Context()
		}
		provider = gatewayQuotaRequestUsageStatsProvider{Context: ctx, provider: provider}
	}
	payload, ok := buildOpenAIQuotaBalancePayload(apiKey, subscription, provider)
	if !ok {
		return nil
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	prefix := "event: quotaBalanceEvent\ndata: " + string(data) + "\n\n"
	w.context.Set(openAIQuotaBalanceEventWrittenKey, true)
	n, err := w.ResponseWriter.WriteString(prefix)
	w.state.writtenBytes += n
	if err == nil && n != len(prefix) {
		err = io.ErrShortWrite
	}
	if err == nil {
		service.RecordOpenAIIDEStreamEventBytes(w.context, n)
	}
	w.state.writeErr = err
	return err
}

func (w *gatewayInitialQuotaWriter) Write(data []byte) (int, error) {
	if len(data) > 0 {
		if err := w.writeInitialQuota(); err != nil {
			return 0, err
		}
	}
	n, err := w.ResponseWriter.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	return n, err
}

func (w *gatewayInitialQuotaWriter) WriteString(data string) (int, error) {
	if len(data) > 0 {
		if err := w.writeInitialQuota(); err != nil {
			return 0, err
		}
	}
	n, err := w.ResponseWriter.WriteString(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	return n, err
}

func (w *gatewayInitialQuotaWriter) FlushObserved() error {
	return httputil.FlushResponseWriter(w.ResponseWriter)
}

func (w *gatewayInitialQuotaWriter) FlushError() error {
	err := w.FlushObserved()
	if err == httputil.ErrFlushUnobserved {
		return nil
	}
	return err
}

func (w *gatewayInitialQuotaWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func bindOpenAIStreamQueueNotifier(c *gin.Context, streamStarted *bool) {
	if c == nil || c.Request == nil {
		return
	}
	ctx := service.WithQueueNotifier(c.Request.Context(), func(_ context.Context, update service.QueueUpdate) {
		writeOpenAIStreamQueueMessageEvent(c, streamStarted, openAIKiroQueueMessage(update))
	})
	c.Request = c.Request.WithContext(ctx)
}

func bindOpenAIWSQueueNotifier(ctx context.Context, conn *websocket.Conn) context.Context {
	return service.WithQueueNotifier(ctx, func(notifyCtx context.Context, update service.QueueUpdate) {
		_ = writeOpenAIWSQueueMessageEvent(notifyCtx, conn, openAIKiroQueueMessage(update))
	})
}

func openAIKiroQueueMessage(update service.QueueUpdate) string {
	if strings.TrimSpace(update.Reason) == service.QueueUpdateReasonAcquired {
		return ""
	}
	positionAhead := update.PositionAhead
	if positionAhead < 0 {
		positionAhead = 0
	}
	return fmt.Sprintf("排队中 前面剩余 %d 个请求....", positionAhead)
}
