package service

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// FirstByteTracker records the latency from an upstream forwarding start time to
// the first observed upstream body/message byte. Empty EOF/error reads are ignored.
type FirstByteTracker struct {
	start      time.Time
	once       sync.Once
	mu         sync.RWMutex
	value      *int
	at         time.Time
	eventAt    time.Time
	outputAt   time.Time
	finishedAt time.Time
	ssePending []byte
	sseData    []byte
}

func NewFirstByteTracker(start time.Time) *FirstByteTracker {
	if start.IsZero() {
		start = time.Now()
	}
	return &FirstByteTracker{start: start}
}

func (t *FirstByteTracker) Mark() {
	t.MarkAt(time.Now())
}

func (t *FirstByteTracker) MarkAt(at time.Time) {
	if t == nil {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	t.once.Do(func() {
		value := int(at.Sub(t.start).Milliseconds())
		t.mu.Lock()
		t.value = &value
		t.at = at
		t.mu.Unlock()
	})
}

func (t *FirstByteTracker) Value() *int {
	if t == nil {
		return nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.value == nil {
		return nil
	}
	value := *t.value
	return &value
}

func isAnthropicBusinessEvent(kind string) bool {
	switch kind {
	case "message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop":
		return true
	}
	return false
}

// EventLatencies rounds each raw interval independently; callers choose E or T.
func (t *FirstByteTracker) EventLatencies(at time.Time) (*int, *int) {
	if t == nil || at.IsZero() {
		return nil, nil
	}
	first := int(at.Sub(t.start).Milliseconds())
	bodyAt := t.At()
	if bodyAt.IsZero() {
		return &first, nil
	}
	stream := int(at.Sub(bodyAt).Milliseconds())
	return &first, &stream
}

func (t *FirstByteTracker) At() time.Time {
	if t == nil {
		return time.Time{}
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.at
}

func (t *FirstByteTracker) WrapReadCloser(rc io.ReadCloser) io.ReadCloser {
	if rc == nil || t == nil {
		return rc
	}
	return &firstByteReadCloser{ReadCloser: rc, tracker: t}
}

func trackResponseFirstByte(resp *http.Response, start time.Time) *FirstByteTracker {
	if resp == nil || resp.Body == nil {
		return nil
	}
	tracker := NewFirstByteTracker(start)
	resp.Body = tracker.WrapReadCloser(resp.Body)
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		resp.Body.(*firstByteReadCloser).sse = true
	}
	return tracker
}

// responseFirstByteTracker retains the raw attempt origin when stream handlers
// receive a response whose body was already instrumented by the request sender.
func streamResponseTiming(resp *http.Response, start time.Time) *FirstByteTracker {
	tracker := responseFirstByteTracker(resp, start)
	if tracked, ok := resp.Body.(*firstByteReadCloser); ok {
		tracked.sse = true
	}
	return tracker
}

func responseFirstByteTracker(resp *http.Response, start time.Time) *FirstByteTracker {
	if resp == nil || resp.Body == nil {
		return nil
	}
	if tracked, ok := resp.Body.(*firstByteReadCloser); ok {
		return tracked.tracker
	}
	return trackResponseFirstByte(resp, start)
}

func wrapReadCloserOnFirstByte(rc io.ReadCloser, onFirstByte func()) io.ReadCloser {
	if rc == nil || onFirstByte == nil {
		return rc
	}
	return &firstByteCallbackReadCloser{ReadCloser: rc, onFirstByte: onFirstByte}
}

type firstEventGate struct {
	timer   *time.Timer
	stopped chan struct{}
	once    sync.Once
}

func newFirstEventGate(timeout time.Duration) *firstEventGate {
	return &firstEventGate{
		timer:   time.NewTimer(timeout),
		stopped: make(chan struct{}),
	}
}

func (g *firstEventGate) C() <-chan time.Time {
	if g == nil || g.timer == nil {
		return nil
	}
	return g.timer.C
}

func (g *firstEventGate) Stopped() <-chan struct{} {
	if g == nil {
		return nil
	}
	return g.stopped
}

func (g *firstEventGate) Stop() {
	if g == nil {
		return
	}
	g.once.Do(func() {
		if g.timer != nil && !g.timer.Stop() {
			select {
			case <-g.timer.C:
			default:
			}
		}
		close(g.stopped)
	})
}

// observeSSE records complete upstream frames, before downstream conversion or writes.
func (t *FirstByteTracker) observeSSE(p []byte, err error, readAt time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err != nil {
		t.finishedAt = readAt
	}
	if !t.eventAt.IsZero() {
		return
	}
	t.ssePending = append(t.ssePending, p...)
	for {
		i := bytes.IndexByte(t.ssePending, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimSuffix(string(t.ssePending[:i]), "\r")
		t.ssePending = t.ssePending[i+1:]
		if line == "" {
			if validUpstreamBusinessData(t.sseData) {
				t.eventAt = readAt
				t.ssePending = nil
				t.sseData = nil
				return
			}
			t.sseData = nil
		} else if strings.HasPrefix(line, "data:") {
			if len(t.sseData) > 0 {
				t.sseData = append(t.sseData, '\n')
			}
			t.sseData = append(t.sseData, strings.TrimPrefix(line[5:], " ")...)
		}
	}
	// Bound malformed/unframed input independently of the consumer's line limit.
	if len(t.ssePending)+len(t.sseData) > 16*1024*1024 {
		t.ssePending = nil
		t.sseData = nil
	}
}

func validUpstreamBusinessData(data []byte) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) != nil || len(obj) == 0 {
		return false
	}
	// ChatGPT backend wraps conversation/message business records in v.
	if nested, ok := obj["v"]; ok && validUpstreamBusinessData(nested) {
		return true
	}
	if nested, ok := obj["response"]; ok {
		var inner map[string]json.RawMessage
		if json.Unmarshal(nested, &inner) == nil && len(inner) > 0 {
			for k, v := range inner {
				obj[k] = v
			}
		}
	}
	var kind string
	_ = json.Unmarshal(obj["type"], &kind)
	if kind == "ping" || kind == "keepalive" {
		return false
	}
	if kind == "error" || isAnthropicBusinessEvent(kind) || strings.HasPrefix(kind, "response.") || strings.HasPrefix(kind, "image_generation.") || strings.HasPrefix(kind, "image_edit.") {
		return true
	}
	for _, key := range []string{"candidates", "promptFeedback", "usageMetadata", "error", "choices", "message", "conversation_id"} {
		if value, ok := obj[key]; ok && string(value) != "null" {
			return true
		}
	}
	return false
}

func (t *FirstByteTracker) ObservedEventLatencies() (*int, *int) {
	if t == nil {
		return nil, nil
	}
	t.mu.RLock()
	at := t.eventAt
	t.mu.RUnlock()
	return t.EventLatencies(at)
}

// StreamEventLatency reports T-B at the original TTFT observation, not the business event E.
func (t *FirstByteTracker) StreamEventLatency() *int {
	_, stream := t.OutputLatencies()
	return stream
}

// RecordOutputAt is called only by the handler's original TTFT predicate.
// It records the first T and returns T-R and T-B from that same timestamp.
// The generic SSE business-event observation E does not complete either metric.
func (t *FirstByteTracker) RecordOutputAt(at time.Time) (*int, *int) {
	if t == nil {
		return nil, nil
	}
	t.mu.Lock()
	if t.outputAt.IsZero() {
		t.outputAt = at
	}
	at = t.outputAt
	t.mu.Unlock()
	return t.EventLatencies(at)
}

func (t *FirstByteTracker) OutputLatencies() (*int, *int) {
	if t == nil {
		return nil, nil
	}
	t.mu.RLock()
	at := t.outputAt
	t.mu.RUnlock()
	return t.EventLatencies(at)
}

func (t *FirstByteTracker) applyForwardTiming(result *ForwardResult) {
	if t == nil || result == nil {
		return
	}
	result.FirstByteMs = t.Value()
	first, stream := t.OutputLatencies()
	if first != nil {
		result.FirstTokenMs = first
	}
	result.StreamFirstEventMs = stream
	result.Duration = t.Duration()
}

func (t *FirstByteTracker) applyOpenAITiming(result *OpenAIForwardResult) {
	if t == nil || result == nil {
		return
	}
	// The stream handler owns the original TTFT event predicate. Body framing
	// must never replace its output timing with a metadata/business event.
	result.FirstByteMs = t.Value()
	first, stream := t.OutputLatencies()
	if first != nil {
		result.FirstTokenMs = first
	}
	result.StreamFirstEventMs = stream
}

func (t *FirstByteTracker) applyImageTiming(result *OpenAIImageResult) {
	if t == nil || result == nil {
		return
	}
	result.FirstByteMs = t.Value()
	first, stream := t.OutputLatencies()
	if first != nil {
		result.FirstTokenMs = first
	}
	result.StreamFirstEventMs = stream
	result.Duration = t.Duration()
}

func (t *FirstByteTracker) Duration() time.Duration {
	if t == nil {
		return 0
	}
	t.mu.RLock()
	end, outputAt := t.finishedAt, t.outputAt
	t.mu.RUnlock()
	if end.IsZero() {
		end = time.Now()
	}
	// Stream consumers may prepare their first output after a scanner has
	// already observed EOF. Keep that same measured endpoint within duration.
	if outputAt.After(end) {
		end = outputAt
	}
	return end.Sub(t.start)
}

type firstByteReadCloser struct {
	io.ReadCloser
	tracker *FirstByteTracker
	sse     bool
}

func (r *firstByteReadCloser) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	readAt := time.Now()
	if n > 0 {
		r.tracker.MarkAt(readAt)
	}
	if r.sse {
		r.tracker.observeSSE(p[:n], err, readAt)
	} else if err != nil {
		r.tracker.mu.Lock()
		r.tracker.finishedAt = readAt
		r.tracker.mu.Unlock()
	}
	return n, err
}

type firstByteCallbackReadCloser struct {
	io.ReadCloser
	once        sync.Once
	onFirstByte func()
}

func (r *firstByteCallbackReadCloser) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if n > 0 {
		r.once.Do(r.onFirstByte)
	}
	return n, err
}

func (r *firstByteCallbackReadCloser) Close() error {
	r.once.Do(r.onFirstByte)
	return r.ReadCloser.Close()
}
