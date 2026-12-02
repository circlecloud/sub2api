package exceldashboard

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

const (
	liveListLimit       = 100
	liveSubscriberLimit = 64
	livePreviewLimit    = 128 << 10
	liveMetadataLimit   = 1 << 10
	liveStageLimit      = 24
	liveSampleInterval  = 400 * time.Millisecond
	liveHeartbeat       = 15 * time.Second
	liveWriteTimeout    = 5 * time.Second
)

type liveRegistry struct {
	mu          sync.Mutex
	byID        map[string]*list.Element
	ordered     list.List // newest request start first
	stopping    chan struct{}
	closed      bool
	subscribers int
	sequence    atomic.Uint64
}

type liveRequest struct {
	recording *recording
	id        string
	startedAt time.Time
	done      chan struct{}
	saved     bool // read after done is closed
	last      atomic.Pointer[liveSnapshot]

	// Protected by the recording lock.
	retainedPrelude    int64
	errorCount         int
	errorBriefs        errorBriefs
	stages             []string
	upstreamIncomplete bool
}

type liveListing struct {
	Items []Summary `json:"items"`
	Total int       `json:"total"`
}

type liveRecord struct {
	Summary     Summary `json:"summary"`
	ContentType string  `json:"content_type"`
	Text        string  `json:"text"`
	Truncated   bool    `json:"truncated"`
}

type liveEnd struct {
	ID    string `json:"id"`
	Saved bool   `json:"saved"`
}

type livePreview struct {
	contentType string
	encoded     bool
	start       int64
	end         int64
	truncated   bool
}

type liveSnapshot struct {
	summary Summary
	preview livePreview
}

// Call with the recording lock held, after any prelude has been copied to the body file.
func (r *recording) startLive(retainedPrelude int64) {
	live := &liveRequest{
		recording: r, id: r.entry.ID, startedAt: r.entry.StartedAt,
		done: make(chan struct{}), retainedPrelude: retainedPrelude,
	}
	r.live = live
	initial := r.liveSnapshot()
	live.last.Store(&initial)
	registry := &r.store.live
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if registry.closed {
		r.live = nil
		return
	}
	if registry.byID == nil {
		registry.byID = make(map[string]*list.Element)
	}
	for current := registry.ordered.Front(); current != nil; current = current.Next() {
		other := current.Value.(*liveRequest)
		if live.startedAt.After(other.startedAt) || live.startedAt.Equal(other.startedAt) && live.id > other.id {
			registry.byID[live.id] = registry.ordered.InsertBefore(live, current)
			return
		}
	}
	registry.byID[live.id] = registry.ordered.PushBack(live)
}

func (registry *liveRegistry) finish(live *liveRequest, saved bool) {
	if live == nil {
		return
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	registry.ordered.Remove(registry.byID[live.id])
	delete(registry.byID, live.id)
	live.saved = saved
	close(live.done)
}

func (registry *liveRegistry) find(id string) *liveRequest {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if entry := registry.byID[id]; entry != nil {
		return entry.Value.(*liveRequest)
	}
	return nil
}

func (registry *liveRegistry) listing() liveListing {
	registry.mu.Lock()
	total := len(registry.byID)
	entries := make([]*liveRequest, 0, min(total, liveListLimit))
	for current := registry.ordered.Front(); current != nil && len(entries) < liveListLimit; current = current.Next() {
		entries = append(entries, current.Value.(*liveRequest))
	}
	registry.mu.Unlock()

	items := make([]Summary, 0, len(entries))
	for _, entry := range entries {
		items = append(items, entry.snapshot().summary)
	}
	return liveListing{Items: items, Total: total}
}

func (registry *liveRegistry) subscribe() (<-chan struct{}, func(), bool) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if registry.closed || registry.subscribers >= liveSubscriberLimit {
		return nil, nil, false
	}
	if registry.stopping == nil {
		registry.stopping = make(chan struct{})
	}
	registry.subscribers++
	return registry.stopping, func() {
		registry.mu.Lock()
		registry.subscribers--
		registry.mu.Unlock()
	}, true
}

func (registry *liveRegistry) close() {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	registry.closed = true
	if registry.stopping != nil {
		close(registry.stopping)
	}
}

func (live *liveRequest) addDiagnostic(diagnostic Diagnostic) {
	if isBusinessError(diagnostic) {
		live.errorCount++
		live.errorBriefs.addDiagnostic(diagnostic.Category, diagnostic.Stage, diagnostic.Message)
	}
	stage := liveMetadata(diagnostic.Stage)
	if stage != "" && len(live.stages) < liveStageLimit && !slices.Contains(live.stages, stage) {
		live.stages = append(live.stages, stage)
	}
}

func liveMetadata(value string) string {
	return truncateUTF8(value, liveMetadataLimit)
}

func (live *liveRequest) snapshot() *liveSnapshot {
	r := live.recording
	// The recorder may be writing or syncing the body file. Readers can use
	// the last snapshot until the next tick, without blocking either request.
	if r.mu.TryLock() {
		if !r.finished {
			current := r.liveSnapshot()
			live.last.Store(&current)
		}
		r.mu.Unlock()
	}
	return live.last.Load()
}

// liveSnapshot only projects metadata while holding the recording lock. The
// body prefix is loaded separately, and only by a detail subscriber.
func (r *recording) liveSnapshot() liveSnapshot {
	summary := r.entry.Summary
	summary.RequestID = liveMetadata(summary.RequestID)
	summary.Method = liveMetadata(summary.Method)
	summary.Path = liveMetadata(summary.Path)
	summary.AccountName = liveMetadata(summary.AccountName)
	if summary.Model != nil && len(*summary.Model) > liveMetadataLimit {
		model := liveMetadata(*summary.Model)
		summary.Model = &model
	}
	summary.Status = r.liveStatus
	summary.AttemptCount = len(r.attempts)
	summary.ErrorCount = r.live.errorCount
	summary.HasError = summary.ErrorCount > 0
	summary.ErrorSummary = r.live.errorBriefs.summary()
	summary.DiagnosticStages = slices.Clone(r.live.stages)
	if summary.DiagnosticStages == nil {
		summary.DiagnosticStages = []string{}
	}
	summary.ClientRequestSize = liveBodySize(r.clientRequest.meta)
	if !r.clientBodySeen && r.clientReadFailed {
		size := r.clientBytesRead
		summary.ClientRequestSize = &size
	}
	body := r.clientResponse.meta
	summary.ClientResponseSize = liveBodySize(body)
	if count := len(r.attempts); count > 0 {
		last := r.attempts[count-1]
		if last.entry.Status != 0 {
			status := last.entry.Status
			summary.UpstreamStatus = &status
		}
		summary.UpstreamRequestSize = liveBodySize(last.request.meta)
		summary.UpstreamResponseSize = liveBodySize(last.response.meta)
	}
	if !r.live.upstreamIncomplete {
		// An earlier reader can still fail while a retry is in flight. Once an
		// upstream body is known to be incomplete, later retries cannot change that.
		for _, attempt := range r.attempts {
			if liveBodyIncomplete(&attempt.request) || liveBodyIncomplete(&attempt.response) {
				r.live.upstreamIncomplete = true
				break
			}
		}
	}
	state := "normal"
	if r.live.upstreamIncomplete || liveBodyIncomplete(&r.clientRequest) || liveBodyIncomplete(&r.clientResponse) {
		state = "incomplete"
	} else if len(r.entry.Errors) != 0 {
		state = "diagnostic"
	}
	summary.CaptureState = &state
	end := body.StoredSize
	if r.clientResponse.gapErr != nil {
		// A later write can follow the retained prelude in the file despite a
		// missing range on the wire. Preview only the contiguous portion.
		end = min(end, r.live.retainedPrelude)
	}
	start := max(int64(0), end-livePreviewLimit)
	encoding := strings.TrimSpace(body.ContentEncoding)
	return liveSnapshot{summary: summary, preview: livePreview{
		contentType: liveMetadata(body.ContentType), encoded: encoding != "" && !strings.EqualFold(encoding, "identity"),
		start: start, end: end, truncated: start > 0 || body.Size > end || r.clientResponse.gapErr != nil,
	}}
}

func liveBodySize(body Body) *int64 {
	if body.Size != 0 {
		return &body.Size
	}
	return observedBodySize(body)
}

func liveBodyIncomplete(body *bodyCapture) bool {
	return body.writeErr != nil || body.gapErr != nil || bodyInterrupted(body.meta)
}

func (p livePreview) text(root, id string) (string, bool) {
	if p.end == 0 {
		return "", p.truncated
	}
	media, _, _ := mime.ParseMediaType(p.contentType)
	if p.encoded || !(strings.HasPrefix(media, "text/") || media == "application/json" ||
		media == "application/x-ndjson" || strings.HasSuffix(media, "+json")) {
		return "", true
	}
	// The ID comes from this Store's in-flight registry and the filename is fixed.
	file, err := os.Open(filepath.Join(root, "bodies", id, bodyName(ClientResponse, 0)))
	if err != nil {
		return "", true
	}
	defer file.Close()
	readStart := p.start
	if media == "text/event-stream" {
		// Recognize a frame boundary at the window start, including CRLF.
		readStart = max(int64(0), p.start-4)
	}
	buf := make([]byte, p.end-readStart)
	n, err := file.ReadAt(buf, readStart)
	buf = buf[:n]
	if media == "text/event-stream" {
		buf = liveSSEFrames(buf, int(p.start-readStart), readStart == 0)
	}
	text := strings.ToValidUTF8(string(buf), "")
	return text, p.truncated || err != nil || len(text) != len(buf)
}

// liveSSEFrames removes leading and trailing partial events. Each snapshot can
// be parsed on its own even if the window begins in the middle of a data line.
func liveSSEFrames(buf []byte, start int, fromBeginning bool) []byte {
	first, last := -1, -1
	if fromBeginning && start == 0 {
		first = 0
	}
	lineStart := 0
	for i := 0; i < len(buf); i++ {
		if buf[i] != '\n' && buf[i] != '\r' {
			continue
		}
		next := i + 1
		if buf[i] == '\r' && next < len(buf) && buf[next] == '\n' {
			next++
		}
		if i == lineStart && (i > 0 || fromBeginning) && next >= start {
			if first < 0 {
				first = next
			}
			last = next
		}
		lineStart = next
		i = next - 1
	}
	if last <= first {
		return nil
	}
	return buf[first:last]
}

func (s *Store) registerLiveRoutes(group gin.IRouter) {
	group.GET("/live", s.liveListHTTP)
	group.GET("/:id/live", s.liveDetailHTTP)
}

func (s *Store) liveListHTTP(c *gin.Context) {
	stop, release, ok := s.live.subscribe()
	if !ok {
		response.Error(c, http.StatusServiceUnavailable, "Excel live request stream unavailable")
		return
	}
	defer release()
	stream := s.newLiveStream(c)
	if stream == nil {
		return
	}
	var last liveListing
	stream.run(stop, nil, func() error {
		current := s.live.listing()
		if reflect.DeepEqual(last, current) {
			return nil
		}
		last = current
		return stream.event("requests", current)
	}, nil)
}

func (s *Store) liveDetailHTTP(c *gin.Context) {
	stop, release, ok := s.live.subscribe()
	if !ok {
		response.Error(c, http.StatusServiceUnavailable, "Excel live request stream unavailable")
		return
	}
	defer release()
	id := c.Param("id")
	live := s.live.find(id)
	if live == nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), liveWriteTimeout)
		defer cancel()
		saved, err := s.liveArchived(ctx, id)
		if err != nil {
			response.Error(c, http.StatusServiceUnavailable, "could not read Excel request")
			return
		}
		if !saved {
			response.NotFound(c, "Excel request not found")
			return
		}
		if stream := s.newLiveStream(c); stream != nil {
			_ = stream.event("end", liveEnd{ID: id, Saved: true})
		}
		return
	}

	stream := s.newLiveStream(c)
	if stream == nil {
		return
	}
	var last *liveSnapshot
	var data liveRecord
	publish := func() error {
		current := live.snapshot()
		if last == nil || current.preview != last.preview {
			data.Text, data.Truncated = current.preview.text(s.root, id)
			data.ContentType = current.preview.contentType
		} else if reflect.DeepEqual(last.summary, current.summary) {
			return nil
		}
		last = current
		data.Summary = current.summary
		return stream.event("record", data)
	}
	stream.run(stop, live.done, publish, func() error {
		return stream.event("end", liveEnd{ID: id, Saved: live.saved})
	})
}

func (s *Store) liveArchived(ctx context.Context, id string) (bool, error) {
	var saved bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM requests WHERE id = ?)`, id).Scan(&saved)
	return saved, err
}

type liveStream struct {
	ctx        context.Context
	writer     gin.ResponseWriter
	controller *http.ResponseController
	sequence   *atomic.Uint64
	lastWrite  time.Time
}

func (s *Store) newLiveStream(c *gin.Context) *liveStream {
	controller := http.NewResponseController(c.Writer)
	if err := controller.SetWriteDeadline(time.Time{}); err != nil {
		response.Error(c, http.StatusServiceUnavailable, "Excel live request streaming unavailable")
		return nil
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no")
	return &liveStream{ctx: c.Request.Context(), writer: c.Writer, controller: controller, sequence: &s.live.sequence}
}

func (s *liveStream) event(event string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.write(fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", s.sequence.Add(1), event, data))
}

func (s *liveStream) write(frame string) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if err := s.controller.SetWriteDeadline(time.Now().Add(liveWriteTimeout)); err != nil {
		return err
	}
	if _, err := io.WriteString(s.writer, frame); err != nil {
		return err
	}
	if err := httputil.FlushResponseWriter(s.writer); err != nil && !errors.Is(err, httputil.ErrFlushUnobserved) {
		return err
	}
	s.lastWrite = time.Now()
	return s.controller.SetWriteDeadline(time.Time{})
}

func (s *liveStream) run(stop, done <-chan struct{}, publish, finish func() error) {
	if err := publish(); err != nil {
		return
	}
	ticker := time.NewTicker(liveSampleInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-stop:
			return
		case <-done:
			if publish() == nil {
				_ = finish()
			}
			return
		case <-ticker.C:
			if err := publish(); err != nil {
				return
			}
			if time.Since(s.lastWrite) >= liveHeartbeat && s.write(": heartbeat\n\n") != nil {
				return
			}
		}
	}
}
