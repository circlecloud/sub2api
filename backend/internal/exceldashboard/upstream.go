package exceldashboard

import (
	"context"
	"fmt"
	"net/http"
)

// AttemptCapture owns the evidence for a single invocation of the upstream HTTP boundary.
type AttemptCapture struct {
	recording      *recording
	entry          Attempt
	httpRequest    *http.Request
	request        bodyCapture
	response       bodyCapture
	requestReader  *readCapture
	responseReader *readCapture
	responded      bool
	terminal       bool
	closing        bool
}

// MarkResponseCompleted records a validated terminal event for this send attempt.
// The body is still incomplete until EOF; only cancellation caused by its later
// active Close is eligible for normal terminal-event completion.
func MarkResponseCompleted(ctx context.Context, attempt int) {
	r := fromContext(ctx)
	if r == nil || attempt <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active || r.finished || attempt > len(r.attempts) {
		return
	}
	a := r.attempts[attempt-1]
	if !a.closing {
		a.terminal = true
	}
}

// BeginResponseClose opens the active-close window around existing cancellation
// and Close operations. Callers must invoke the returned function after Close;
// nested wrappers share the outer window without extending it.
func BeginResponseClose(ctx context.Context, attempt int) func() {
	r := fromContext(ctx)
	if r == nil || attempt <= 0 {
		return func() {}
	}
	r.mu.Lock()
	if attempt > len(r.attempts) || r.finished {
		r.mu.Unlock()
		return func() {}
	}
	a := r.attempts[attempt-1]
	r.mu.Unlock()
	return a.beginResponseClose()
}

func (a *AttemptCapture) beginResponseClose() func() {
	r := a.recording
	r.mu.Lock()
	if r.finished || !a.terminal || a.closing || (a.httpRequest != nil && a.httpRequest.Context().Err() != nil) {
		r.mu.Unlock()
		return func() {}
	}
	a.closing = true
	c := a.responseReader
	if c != nil {
		c.closeActive = true
		c.closeReadsUntil = c.reads
		c.closeEvents.Add(1)
	}
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if c != nil && c.closeActive {
			// A read already in progress may deliver its result after Close.
			c.closeReadsUntil = c.reads
			c.closeActive = false
			c.closeEvents.Add(1)
		}
	}
}

// BeginAttempt wraps the actual request reader and gives the outgoing request a scoped attempt number.
func BeginAttempt(ctx context.Context, kind string, req *http.Request) *AttemptCapture {
	if req == nil {
		return nil
	}
	r := fromContext(ctx)
	if r == nil {
		r = fromContext(req.Context())
	}
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active || r.finished {
		return nil
	}
	number := len(r.attempts) + 1
	a := &AttemptCapture{
		recording: r, httpRequest: req,
		entry:    Attempt{Number: number, Kind: kind, Method: req.Method},
		request:  newBody(UpstreamRequest, number, req.Header.Get("Content-Type"), req.Header.Get("Content-Encoding")),
		response: newBody(UpstreamResponse, number, "", ""),
	}
	if req.URL != nil {
		a.entry.URL = req.URL.String()
	}
	r.attempts = append(r.attempts, a)
	if pending, ok := req.Context().Value(pendingToolKey).(Tool); ok {
		pending.Attempt = number
		r.addTool(pending)
	} else if ctx != nil {
		if pending, ok := ctx.Value(pendingToolKey).(Tool); ok {
			pending.Attempt = number
			r.addTool(pending)
		}
	}
	*req = *req.WithContext(a.context(req.Context()))
	if req.Body != nil && req.Body != http.NoBody {
		expected := req.ContentLength
		if expected == 0 {
			expected = -1 // http.Request uses zero for an unknown length when Body is set.
		}
		a.requestReader = &readCapture{ReadCloser: req.Body, attempt: a, body: &a.request, stage: "upstream_request_read", expected: expected}
		req.Body = a.requestReader
	}
	return a
}

func (a *AttemptCapture) context(ctx context.Context) context.Context {
	if fromContext(ctx) != a.recording {
		ctx = context.WithValue(ctx, recordingKey, a.recording)
	}
	return context.WithValue(ctx, attemptKey, a.entry.Number)
}

// Number returns zero when there is no active attempt.
func (a *AttemptCapture) Number() int {
	if a == nil {
		return 0
	}
	return a.entry.Number
}

// Response wraps the upstream response reader before any compatibility conversion consumes it.
func (a *AttemptCapture) Response(resp *http.Response, err error) {
	if a == nil {
		return
	}
	r := a.recording
	requestEnded := r.requestContext != nil && r.requestContext.Err() != nil
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished || a.responded {
		return
	}
	a.responded = true
	if err != nil {
		a.entry.Error = err.Error()
		category := ErrorCategoryUnknown
		if !requestEnded && hasUpstreamFailure(err) {
			category = ErrorCategoryUpstream
		}
		r.addError(Error{Attempt: a.entry.Number, Stage: "upstream_transport", Category: category, Err: err})
	}
	if resp == nil {
		return
	}
	if resp.Request == nil {
		resp.Request = a.httpRequest
	} else if AttemptNumber(resp.Request.Context()) != a.entry.Number || fromContext(resp.Request.Context()) != r {
		resp.Request = resp.Request.WithContext(a.context(resp.Request.Context()))
	}
	a.entry.Status = resp.StatusCode
	if resp.StatusCode >= http.StatusBadRequest {
		if r.live != nil {
			r.live.errorBriefs.observeStatus(a.entry.Number, resp.StatusCode)
		}
		status := resp.Status
		if status == "" {
			status = fmt.Sprintf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
		}
		r.addError(Error{Attempt: a.entry.Number, Stage: "upstream_status", Category: ErrorCategoryUpstream, Err: fmt.Errorf("upstream HTTP status %s", status)})
	}
	if a.requestReader == nil {
		a.request.complete(r)
	}
	a.response.setHeaders(resp.Header)
	if resp.Body == nil || resp.Body == http.NoBody {
		a.response.complete(r)
		return
	}
	a.responseReader = &readCapture{ReadCloser: resp.Body, attempt: a, body: &a.response,
		stage: "upstream_response_read", expected: resp.ContentLength}
	resp.Body = a.responseReader
}

// CaptureHTTP records one send call without changing its return values or eager-reading body bytes.
func CaptureHTTP(ctx context.Context, kind string, req *http.Request, send func() (*http.Response, error)) (*http.Response, error) {
	attempt := BeginAttempt(ctx, kind, req)
	if attempt != nil {
		observe, _ := req.Context().Value(attemptObserverKey).(func(int))
		if observe == nil && ctx != nil {
			observe, _ = ctx.Value(attemptObserverKey).(func(int))
		}
		if observe != nil {
			observe(attempt.Number())
		}
	}
	resp, err := send()
	attempt.Response(resp, err)
	return resp, err
}

// WithAttemptObserver binds a new send invocation to its allocated attempt before
// entering the transport. Until BeginAttempt, its number is zero even if the
// parent belongs to an earlier send. Recording and pending tools stay inherited.
// The callback runs synchronously outside recording locks.
func WithAttemptObserver(ctx context.Context, observe func(int)) context.Context {
	ctx = context.WithValue(ctx, attemptKey, 0)
	return context.WithValue(ctx, attemptObserverKey, observe)
}

// AttemptNumber returns the number associated with a particular outgoing request or response.
func AttemptNumber(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	number, _ := ctx.Value(attemptKey).(int)
	return number
}

// LatestAttempt returns the latest number started by the request recorder.
func LatestAttempt(ctx context.Context) int {
	r := fromContext(ctx)
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.attempts)
}
