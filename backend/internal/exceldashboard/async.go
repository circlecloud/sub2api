package exceldashboard

import (
	"context"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
)

// asyncCapture is accessed under the recording's mutex. A completion snapshot
// lets either the HTTP handler or the detached execution finish first.
type asyncCapture struct {
	client *clientCompletion
}

type clientCompletion struct {
	status     int
	header     http.Header
	contextErr error
	returned   bool
}

// DetachAsyncBodyMemory transfers only the execution body to the detached
// business reservation. Cached wire bytes already own an independent observation
// reservation, released when the recording saves or discards them.
func DetachAsyncBodyMemory(ctx context.Context, body []byte) (context.Context, func(), error) {
	return httputil.DetachRequestBodyMemory(ctx, int64(cap(body)))
}

// RetainAsync keeps the HTTP recording open until the detached execution releases
// it. It does not activate recording or change the lifetime of either context.
func RetainAsync(ctx context.Context) func() {
	r := fromContext(ctx)
	if r == nil {
		return func() {}
	}
	r.mu.Lock()
	if r.finished || r.async != nil || r.allowed&CaptureImage == 0 {
		r.mu.Unlock()
		return func() {}
	}
	hold := &asyncCapture{}
	r.async = hold
	r.mu.Unlock()

	return func() {
		r.mu.Lock()
		if r.async != hold {
			r.mu.Unlock()
			return
		}
		r.async = nil
		if client := hold.client; client != nil {
			hold.client = nil
			r.finishLocked(client.status, client.header, client.contextErr, client.returned)
			return
		}
		r.mu.Unlock()
	}
}
