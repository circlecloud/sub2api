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
