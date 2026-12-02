package service

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"
)

type fireFlyAttemptTimingContextKey struct{}
type fireFlyRequestTimingContextKey struct{}

// The result belongs to the final image HTTP attempt (poll or artifact download),
// not session acquisition, submission progress, or post-result quota refresh.
type fireFlyAttemptTiming struct {
	startedAt time.Time
	stream    bool
	tracker   *FirstByteTracker
	finished  bool
	mu        sync.RWMutex
}

func newFireFlyAttemptTiming(startedAt time.Time, stream bool) *fireFlyAttemptTiming {
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	return &fireFlyAttemptTiming{startedAt: startedAt, stream: stream}
}

func withFireFlyAttemptTiming(ctx context.Context, timing *fireFlyAttemptTiming) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if timing == nil {
		return ctx
	}
	return context.WithValue(ctx, fireFlyAttemptTimingContextKey{}, timing)
}

func ensureFireFlyAttemptTiming(ctx context.Context, stream bool) (context.Context, *fireFlyAttemptTiming) {
	if timing := fireFlyAttemptTimingFromContext(ctx); timing != nil {
		return ctx, timing
	}
	timing := newFireFlyAttemptTiming(time.Now(), stream)
	return withFireFlyAttemptTiming(ctx, timing), timing
}

func fireFlyAttemptTimingFromContext(ctx context.Context) *fireFlyAttemptTiming {
	if ctx == nil {
		return nil
	}
	timing, _ := ctx.Value(fireFlyAttemptTimingContextKey{}).(*fireFlyAttemptTiming)
	return timing
}

func beginFireFlyHTTPRequest(req *http.Request) *http.Request {
	timing := fireFlyAttemptTimingFromContext(req.Context())
	if timing == nil {
		return req
	}
	tracker := NewFirstByteTracker(time.Now())
	timing.mu.Lock()
	if !timing.finished {
		timing.tracker = tracker
		timing.startedAt = tracker.start
	}
	timing.mu.Unlock()
	return req.WithContext(context.WithValue(req.Context(), fireFlyRequestTimingContextKey{}, tracker))
}

func wrapFireFlyAttemptResponseBody(ctx context.Context, resp *http.Response) *http.Response {
	if resp == nil || resp.Body == nil || ctx == nil {
		return resp
	}
	tracker, _ := ctx.Value(fireFlyRequestTimingContextKey{}).(*FirstByteTracker)
	if tracker != nil {
		resp.Body = tracker.WrapReadCloser(resp.Body)
		// Only actual upstream SSE can have E; downstream progress is synthetic.
		if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
			resp.Body.(*firstByteReadCloser).sse = true
		}
	}
	return resp
}

func resetFireFlyAttemptTiming(ctx context.Context) {
	timing := fireFlyAttemptTimingFromContext(ctx)
	if timing == nil {
		return
	}
	timing.mu.Lock()
	defer timing.mu.Unlock()
	timing.startedAt = time.Now()
	timing.tracker = nil
	timing.finished = false
}

func finishFireFlyAttemptTiming(ctx context.Context) {
	if timing := fireFlyAttemptTimingFromContext(ctx); timing != nil {
		timing.mu.Lock()
		timing.finished = true
		timing.mu.Unlock()
	}
}

// These callbacks describe local orchestration/output, never upstream bytes/events.
func markFireFlyAttemptSessionSuccess(context.Context)      {}
func markFireFlyAttemptSubmissionAccepted(context.Context)  {}
func markFireFlyAttemptStreamEvent(context.Context, []byte) {}
func markFireFlyAttemptArtifact(context.Context)            {}

func fireFlyMeaningfulSSEData(data []byte) bool {
	trimmed := strings.TrimSpace(string(data))
	return trimmed != "" && trimmed != "[DONE]" && !strings.HasPrefix(trimmed, ":") &&
		!strings.EqualFold(strings.TrimSpace(gjson.GetBytes(data, "type").String()), "response.created")
}

func applyFireFlyAttemptTimingToImageResult(result *OpenAIImageResult, timing *fireFlyAttemptTiming) {
	if result == nil || timing == nil {
		return
	}
	timing.mu.RLock()
	tracker := timing.tracker
	timing.mu.RUnlock()
	tracker.applyImageTiming(result)
}

func applyFireFlyAttemptTimingToForwardResult(result *OpenAIForwardResult, timing *fireFlyAttemptTiming) {
	if result == nil || timing == nil {
		return
	}
	timing.mu.RLock()
	tracker := timing.tracker
	timing.mu.RUnlock()
	tracker.applyOpenAITiming(result)
}
