package exceldashboard

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type contextKey uint8

const (
	recordingKey contextKey = iota
	attemptKey
	pendingToolKey
	attemptObserverKey
	captureKindsKey
)

// CaptureKind identifies a gateway execution path. A mask can allow either path.
type CaptureKind uint8

const (
	CaptureText CaptureKind = 1 << iota
	CaptureImage
)

// WithCaptureKinds attaches the settings snapshot intersected with the route's possible paths.
func WithCaptureKinds(ctx context.Context, kinds CaptureKind) context.Context {
	return context.WithValue(ctx, captureKindsKey, kinds)
}

const maxSSEPrelude = 64 << 10

type recording struct {
	mu             sync.Mutex
	store          *Store
	entry          record
	allowed        CaptureKind
	suppressed     atomic.Bool
	active         bool
	finished       bool
	async          *asyncCapture
	requestContext context.Context
	live           *liveRequest
	liveStatus     int

	clientBody                []byte
	clientBodyType            string
	clientBodyEncoding        string
	clientBodySeen            bool
	clientBodyGap             int64
	clientBodyErr             error
	clientBodyRelease         func()
	clientReadFailed          bool
	clientBytesRead           int64
	clientRequest             bodyCapture
	clientResponse            bodyCapture
	clientWriteSequence       atomic.Uint64
	clientWritesObserved      uint64
	clientLastWrite           uint64
	clientLastWriteUncanceled bool
	clientWriteFailed         bool
	clientFlushUnobserved     bool
	clientResponseCompleted   bool
	attempts                  []*AttemptCapture

	prelude         []byte
	preludeSize     int64
	preludeErr      error
	preludeState    string
	preludeType     string
	preludeEncoding string
}

// Middleware wraps a route with a fixed capture policy.
func (s *Store) Middleware(kinds CaptureKind) gin.HandlerFunc {
	observe := s.Wrap(func(c *gin.Context) { c.Next() })
	return func(c *gin.Context) {
		c.Request = c.Request.WithContext(WithCaptureKinds(c.Request.Context(), kinds))
		observe(c)
	}
}

// Wrap adds capture around next and the handlers it runs through c.Next.
func (s *Store) Wrap(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if s == nil || c.Request == nil || attachedRecording(c.Request.Context()) != nil {
			next(c)
			return
		}
		ctx := c.Request.Context()
		allowed, _ := ctx.Value(captureKindsKey).(CaptureKind)
		if allowed == 0 {
			next(c)
			return
		}
		requestID, _ := ctx.Value(ctxkey.RequestID).(string)
		if requestID == "" {
			requestID = c.Writer.Header().Get("X-Request-ID")
		}
		if requestID == "" {
			requestID, _ = ctx.Value(ctxkey.ClientRequestID).(string)
		}
		r := &recording{
			store: s, allowed: allowed, requestContext: ctx, clientBodyType: c.GetHeader("Content-Type"), clientBodyEncoding: c.GetHeader("Content-Encoding"),
		}
		r.entry.Summary = Summary{RequestID: requestID, StartedAt: time.Now().UTC(), Method: c.Request.Method, Path: c.Request.URL.Path}
		c.Request = c.Request.WithContext(context.WithValue(ctx, recordingKey, r))
		c.Writer = &responseCapture{ResponseWriter: c.Writer, recording: r}
		finished := false
		defer func() {
			r.finish(c.Writer.Status(), c.Writer.Header(), r.requestContext.Err(), finished)
		}()
		next(c)
		finished = true
	}
}

func attachedRecording(ctx context.Context) *recording {
	if ctx == nil {
		return nil
	}
	r, _ := ctx.Value(recordingKey).(*recording)
	return r
}

func fromContext(ctx context.Context) *recording {
	r := attachedRecording(ctx)
	if r != nil && r.suppressed.Load() {
		return nil
	}
	return r
}

// Enabled reports whether middleware has attached an eligible recording to ctx.
func Enabled(ctx context.Context) bool { return fromContext(ctx) != nil }

// Allows reports whether this request's capture snapshot allows the given path.
func Allows(ctx context.Context, kind CaptureKind) bool {
	r := fromContext(ctx)
	return r != nil && r.allowed&kind != 0
}

// Active reports whether the request has been selected for capture.
func Active(ctx context.Context) bool {
	r := fromContext(ctx)
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active && !r.finished
}

// BeginClientResponseCompletion starts observing the writes for a validated
// terminal event. Call finish(true) only after the whole event has been written
// and its buffered output flushed successfully. This proves local writes, not
// delivery to the remote client; arbitrary successful writes are insufficient.
func BeginClientResponseCompletion(ctx context.Context) func(success bool) {
	r := fromContext(ctx)
	if r == nil {
		return func(bool) {}
	}
	r.mu.Lock()
	if !r.active || r.finished {
		r.mu.Unlock()
		return func(bool) {}
	}
	started := r.clientWriteSequence.Load()
	r.mu.Unlock()
	var once sync.Once
	return func(success bool) {
		once.Do(func() {
			if !success {
				return
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if !r.finished && r.clientLastWrite > started &&
				r.clientWritesObserved == r.clientWriteSequence.Load() &&
				r.clientLastWriteUncanceled && !r.clientWriteFailed && !r.clientFlushUnobserved &&
				r.clientResponse.meta.State == StateComplete {
				r.clientResponseCompleted = true
			}
		})
	}
}

// ClientResponseCompleted reports valid local terminal-write evidence. Later
// actual write failures and storage failures keep their diagnostic meaning.
func ClientResponseCompleted(ctx context.Context) bool {
	r := fromContext(ctx)
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.clientResponseCompletionValid()
}

func (r *recording) clientResponseCompletionValid() bool {
	return r.clientResponseCompleted && !r.clientWriteFailed && !r.clientFlushUnobserved &&
		r.clientResponse.meta.State == StateComplete &&
		r.clientResponse.writeErr == nil && r.clientResponse.gapErr == nil
}

// SetRequestMetadata records the validated client's model and protocol stream
// setting, including before an Excel account activates the recording.
func SetRequestMetadata(ctx context.Context, model string, stream *bool) {
	r := fromContext(ctx)
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished {
		return
	}
	if model != "" {
		value := strings.Clone(model)
		r.entry.Model = &value
	}
	if stream != nil {
		value := *stream
		r.entry.Stream = &value
	}
}

// SetClientRequest reuses the original request byte slice already read by the gateway.
func SetClientRequest(ctx context.Context, body []byte, contentType string) {
	SetClientRequestWire(ctx, body, contentType, "")
}

// SetClientRequestWire also preserves the wire content encoding. Keep the supplied bytes immutable.
func SetClientRequestWire(ctx context.Context, body []byte, contentType, contentEncoding string) {
	r := fromContext(ctx)
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished || r.clientBodySeen {
		return
	}
	r.releaseClientBody()
	r.clientBodyType, r.clientBodyEncoding = contentType, contentEncoding
	r.clientBodySeen = true
	// A fresh background context cannot inherit the business reservation. Each
	// cached slice owns its observation charge until it is saved or discarded.
	observation, release := httputil.WithRequestBodyMemoryBudget(context.Background(), r.store.bodyMemory)
	if err := httputil.ReserveRequestBodyMemory(observation, int64(cap(body))); err != nil {
		release()
		r.clientBodyGap = int64(len(body))
		r.clientBodyErr = fmt.Errorf("Excel dashboard observation memory budget exhausted")
	} else {
		r.clientBody = body
		r.clientBodyRelease = release
	}
	if r.active {
		r.saveClientRequest()
	}
}

// SetClientRequestReadFailure records bytes observed when the original byte slice could not be recovered.
func SetClientRequestReadFailure(ctx context.Context, bytesRead int64) {
	r := fromContext(ctx)
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished || r.clientBodySeen {
		return
	}
	r.clientReadFailed = true
	r.clientBytesRead = max(r.clientBytesRead, bytesRead)
}

// Start attributes a text request to the selected Excel account and activates recording.
func Start(ctx context.Context, accountID int64, accountName string) {
	StartKind(ctx, CaptureText, accountID, accountName)
}

// StartKind activates recording for the selected Excel execution path.
func StartKind(ctx context.Context, kind CaptureKind, accountID int64, accountName string) {
	if r := fromContext(ctx); r != nil {
		r.start(kind, attributionExcel, accountID, accountName)
	}
}

// StartPreRoutingFailure activates recording of a candidate request that failed before account selection.
func StartPreRoutingFailure(ctx context.Context, kind CaptureKind) {
	if r := fromContext(ctx); r != nil {
		r.start(kind, attributionPreRouting, 0, "")
	}
}

func (r *recording) start(kind CaptureKind, attribution string, accountID int64, accountName string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished || r.suppressed.Load() {
		return
	}
	if r.allowed&kind == 0 {
		// A mixed ingress reached a disabled path. Release pending evidence and,
		// if a previous account attempt was captured, discard the mixed record.
		r.suppressed.Store(true)
		r.finished = true
		r.releaseClientBody()
		r.prelude = nil
		if r.active {
			r.discard()
		}
		return
	}
	if r.active || !r.store.beginCapture() {
		return
	}
	r.active = true
	r.entry.kind = kind
	r.entry.ID = uuid.NewString()
	if r.entry.RequestID == "" {
		r.entry.RequestID = r.entry.ID
	}
	r.entry.Attribution, r.entry.AccountID, r.entry.AccountName = attribution, accountID, accountName
	r.entry.Attempts = []Attempt{}
	r.entry.Tools = []json.RawMessage{}
	r.entry.Errors = []Diagnostic{}
	r.entry.Files = make(map[string]string)
	r.clientRequest = newBody(ClientRequest, 0, r.clientBodyType, r.clientBodyEncoding)
	r.clientResponse = newBody(ClientResponse, 0, r.preludeType, r.preludeEncoding)
	r.clientResponse.headersSeen = r.preludeSize > 0 || r.preludeState != ""
	if len(r.prelude) != 0 {
		r.clientResponse.write(r, r.prelude)
		r.clientResponse.outcome(StateComplete, nil)
	}
	retainedPrelude := int64(len(r.prelude))
	if gap := r.preludeSize - retainedPrelude; gap > 0 {
		r.clientResponse.meta.Size += gap
		r.clientResponse.gapErr = fmt.Errorf("%d response bytes written before Excel capture started were not retained", gap)
	}
	if r.preludeState != "" {
		r.clientResponse.outcome(r.preludeState, r.preludeErr)
	}
	r.prelude = nil
	if r.clientBodySeen {
		r.saveClientRequest()
	}
	r.startLive(retainedPrelude)
}

// discard closes an active capture after a failover enters a disabled path.
// The recording lock is held and further observation has already been stopped.
func (r *recording) discard() {
	r.store.live.finish(r.live, false)
	r.clientRequest.discard()
	r.clientResponse.discard()
	for _, attempt := range r.attempts {
		attempt.request.discard()
		attempt.response.discard()
	}
	if err := os.RemoveAll(filepath.Join(r.store.root, "bodies", r.entry.ID)); err != nil {
		slog.Warn("discard Excel dashboard recording", "request_id", r.entry.RequestID, "error", err)
	}
	r.live = nil
	r.entry = record{}
	r.attempts = nil
	r.active = false
	r.store.active.Done()
}

func (r *recording) releaseClientBody() {
	r.clientBody = nil
	if r.clientBodyRelease != nil {
		r.clientBodyRelease()
		r.clientBodyRelease = nil
	}
}

func (r *recording) saveClientRequest() {
	defer r.releaseClientBody()
	r.clientRequest.meta.ContentType = r.clientBodyType
	r.clientRequest.meta.ContentEncoding = r.clientBodyEncoding
	if r.clientBodyErr != nil {
		r.clientRequest.meta.Size = r.clientBodyGap
		r.clientRequest.gapErr = r.clientBodyErr
		return
	}
	r.clientRequest.write(r, r.clientBody)
	r.clientRequest.outcome(StateComplete, nil)
}

func (r *recording) finish(status int, header http.Header, contextErr error, returned bool) {
	r.mu.Lock()
	if r.finished {
		r.mu.Unlock()
		return
	}
	if r.async != nil {
		r.async.client = &clientCompletion{status: status, header: header.Clone(), contextErr: contextErr, returned: returned}
		r.mu.Unlock()
		return
	}
	r.finishLocked(status, header, contextErr, returned)
}

// finishLocked seals the recording and releases r.mu before saving the index entry.
func (r *recording) finishLocked(status int, header http.Header, contextErr error, returned bool) {
	if r.finished {
		r.mu.Unlock()
		return
	}
	r.finished = true
	r.prelude = nil
	r.releaseClientBody()
	if !r.active {
		r.mu.Unlock()
		return
	}
	defer r.store.active.Done()
	if !r.clientBodySeen && r.clientReadFailed {
		r.clientRequest.meta.Size = r.clientBytesRead
		r.clientRequest.outcome(StateInterrupted, nil)
	}
	r.clientResponse.setHeaders(header)
	switch {
	case !returned:
		r.clientResponse.outcome(StateInterrupted, fmt.Errorf("gateway handler stopped before returning"))
	case contextErr != nil && !(contextErr == context.Canceled && r.clientResponseCompletionValid()):
		r.clientResponse.outcome(StateInterrupted, contextErr)
	case r.clientResponse.meta.State == StateNotSent:
		r.clientResponse.write(r, nil)
		r.clientResponse.outcome(StateComplete, nil)
	}
	r.entry.ClientRequest = r.clientRequest.finish()
	r.entry.ClientResponse = r.clientResponse.finish()
	for _, attempt := range r.attempts {
		attempt.requestReader.finalize()
		attempt.responseReader.finalize()
		attempt.entry.Request = attempt.request.finish()
		attempt.entry.Response = attempt.response.finish()
		r.entry.Attempts = append(r.entry.Attempts, attempt.entry)
	}
	if r.live != nil {
		r.liveStatus = status
		final := r.liveSnapshot()
		r.live.last.Store(&final)
	}
	r.entry.Status = status
	r.entry.FinishedAt = time.Now().UTC()
	r.entry.ErrorCount = businessErrorCount(r.entry.Errors)
	r.entry.AttemptCount = len(r.entry.Attempts)
	r.entry.HasError = hasBusinessError(r.entry.Detail)

	r.projectSummary()
	entry := r.entry
	r.entry = record{}
	r.attempts = nil
	r.mu.Unlock()
	err := r.store.save(entry)
	saved := err == nil
	if err != nil {
		slog.Warn("save Excel dashboard recording", "request_id", entry.RequestID, "error", err)
		if r.live != nil {
			// Cleanup can fail after the index transaction has committed.
			ctx, cancel := context.WithTimeout(context.Background(), liveWriteTimeout)
			saved, _ = r.store.liveArchived(ctx, entry.ID)
			cancel()
		}
	}
	r.store.live.finish(r.live, saved)
}

func businessErrorCount(diagnostics []Diagnostic) int {
	count := 0
	for _, diagnostic := range diagnostics {
		if isBusinessError(diagnostic) {
			count++
		}
	}
	return count
}

func hasBusinessError(detail Detail) bool {
	for _, attempt := range detail.Attempts {
		if attempt.Status >= http.StatusBadRequest {
			return true
		}
	}
	return businessErrorCount(detail.Errors) > 0
}

func observedBodySize(body Body) *int64 {
	if body.State == "" || body.State == StateNotSent {
		return nil
	}
	size := body.Size
	return &size
}

func (r *recording) projectSummary() {
	r.entry.ClientRequestSize = observedBodySize(r.entry.ClientRequest)
	r.entry.ClientResponseSize = observedBodySize(r.entry.ClientResponse)
	incomplete := bodyInterrupted(r.entry.ClientRequest) || bodyInterrupted(r.entry.ClientResponse)
	for _, attempt := range r.entry.Attempts {
		incomplete = incomplete || bodyInterrupted(attempt.Request) || bodyInterrupted(attempt.Response)
	}
	if n := len(r.entry.Attempts); n > 0 {
		last := r.entry.Attempts[n-1]
		if last.Status != 0 {
			status := last.Status
			r.entry.UpstreamStatus = &status
		}
		r.entry.UpstreamRequestSize = observedBodySize(last.Request)
		r.entry.UpstreamResponseSize = observedBodySize(last.Response)
	}
	state := "normal"
	if incomplete {
		state = "incomplete"
	} else if len(r.entry.Errors) > 0 {
		state = "diagnostic"
	}
	r.entry.CaptureState = &state
	r.entry.DiagnosticStages = []string{}
	seen := make(map[string]bool)
	for _, diagnostic := range r.entry.Errors {
		if diagnostic.Stage != "" && !seen[diagnostic.Stage] {
			r.entry.DiagnosticStages = append(r.entry.DiagnosticStages, diagnostic.Stage)
			seen[diagnostic.Stage] = true
		}
	}
}

func bodyInterrupted(body Body) bool {
	return body.State == StateShortWrite || body.State == StateInterrupted || body.State == StateUnavailable
}

// responseCapture preserves Gin's streaming methods and records only the bytes accepted by its writer.
type responseCapture struct {
	gin.ResponseWriter
	recording *recording
}

func (w *responseCapture) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type clientWriteObservation struct {
	sequence  uint64
	beforeErr error
	afterErr  error
}

func (w *responseCapture) beginWrite() clientWriteObservation {
	return clientWriteObservation{
		sequence:  w.recording.clientWriteSequence.Add(1),
		beforeErr: w.recording.requestContext.Err(),
	}
}

func (w *responseCapture) Write(p []byte) (int, error) {
	if w.recording.suppressed.Load() {
		return w.ResponseWriter.Write(p)
	}
	observation := w.beginWrite()
	n, err := w.ResponseWriter.Write(p)
	// Freeze cancellation at the actual write result, before the recording lock
	// can delay observation until after the client has closed its connection.
	observation.afterErr = w.recording.requestContext.Err()
	w.observe(p, "", n, err, observation)
	return n, err
}

func (w *responseCapture) WriteString(p string) (int, error) {
	if w.recording.suppressed.Load() {
		return w.ResponseWriter.WriteString(p)
	}
	observation := w.beginWrite()
	n, err := w.ResponseWriter.WriteString(p)
	observation.afterErr = w.recording.requestContext.Err()
	w.observe(nil, p, n, err, observation)
	return n, err
}

func (w *responseCapture) Flush() { _ = w.FlushError() }

func (w *responseCapture) FlushError() error {
	err := w.FlushObserved()
	if err == httputil.ErrFlushUnobserved {
		return nil
	}
	return err
}

// FlushObserved preserves each adapter's flush hook and records its result before
// a completion transaction can commit. Unknown results only invalidate capture
// evidence; the public FlushError keeps their original successful behavior.
func (w *responseCapture) FlushObserved() error {
	err := httputil.FlushResponseWriter(w.ResponseWriter)
	if err == nil || w.recording.suppressed.Load() {
		return nil
	}
	r := w.recording
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished || r.suppressed.Load() {
		return err
	}
	if err == httputil.ErrFlushUnobserved {
		// Preserve ordinary Flush behavior without inventing a failure when an
		// adapter cannot report its result. Such output has no completion proof.
		r.clientFlushUnobserved = true
		return err
	}
	r.clientWriteFailed = true
	if r.active {
		r.clientResponse.setHeaders(w.Header())
		r.clientResponse.outcome(StateInterrupted, err)
	} else if r.preludeState == "" {
		r.preludeState, r.preludeErr = StateInterrupted, err
	}
	return err
}

func (w *responseCapture) observe(data []byte, text string, n int, err error, observation clientWriteObservation) {
	r := w.recording
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished || r.suppressed.Load() {
		return
	}
	length := len(data) + len(text)
	r.clientWritesObserved++
	if n != length || err != nil {
		r.clientWriteFailed = true
	}
	if observation.sequence > r.clientLastWrite {
		r.clientLastWrite = observation.sequence
		r.clientLastWriteUncanceled = n == length && n > 0 && err == nil &&
			observation.beforeErr == nil && observation.afterErr == nil
	}
	written := min(max(0, n), length)
	r.liveStatus = w.Status()
	state := StateComplete
	switch {
	case n < length:
		state = StateShortWrite
	case err != nil:
		state = StateInterrupted
	}
	if !r.active {
		if r.preludeSize == 0 && r.preludeState == "" {
			r.preludeType = w.Header().Get("Content-Type")
			r.preludeEncoding = w.Header().Get("Content-Encoding")
		}
		r.preludeSize += int64(written)
		if state == StateShortWrite || (state == StateInterrupted && r.preludeState == "") {
			r.preludeState, r.preludeErr = state, err
		}
		// Account selection can follow queue keepalives or an async acknowledgment.
		mediaType, _, _ := strings.Cut(w.Header().Get("Content-Type"), ";")
		bufferPrelude := strings.EqualFold(strings.TrimSpace(mediaType), "text/event-stream") || (r.async != nil && w.Status() == http.StatusAccepted)
		if available := min(maxSSEPrelude-len(r.prelude), written); available > 0 && bufferPrelude {
			if data != nil {
				r.prelude = append(r.prelude, data[:available]...)
			} else {
				r.prelude = append(r.prelude, text[:available]...)
			}
		}
		return
	}
	body := &r.clientResponse
	body.setHeaders(w.Header())
	if data != nil {
		body.write(r, data[:written])
	} else {
		body.writeString(r, text[:written])
	}
	body.outcome(state, err)
}

func (w *responseCapture) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, writer, err := w.ResponseWriter.Hijack()
	if err == nil {
		w.recording.mu.Lock()
		defer w.recording.mu.Unlock()
		if w.recording.active && !w.recording.finished {
			w.recording.clientResponse.outcome(StateInterrupted, fmt.Errorf("response connection was hijacked"))
		}
	}
	return conn, writer, err
}
