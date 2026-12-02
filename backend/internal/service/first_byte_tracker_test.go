package service

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFirstByteTrackerReadTimestamp(t *testing.T) {
	start := time.Now()
	tracker := NewFirstByteTracker(start)
	tracker.MarkAt(start.Add(1900 * time.Microsecond))
	readAt := start.Add(2100 * time.Microsecond)
	tracker.observeSSE([]byte("data: {\"type\":\"response.created\"}\r\n\r\n"), io.EOF, readAt)
	first, stream := tracker.ObservedEventLatencies()
	require.Equal(t, 2, *first)
	require.Equal(t, 0, *stream)
	require.Equal(t, readAt, tracker.eventAt)
	require.Equal(t, 2100*time.Microsecond, tracker.Duration())
}

func TestFirstByteTrackerDurationIncludesOutputAfterEOF(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		finished, output, want time.Duration
		hasOutput              bool
	}{
		{name: "output after preread EOF", finished: 2100 * time.Microsecond, output: 3900 * time.Microsecond, want: 3900 * time.Microsecond, hasOutput: true},
		{name: "output before EOF", finished: 3900 * time.Microsecond, output: 2100 * time.Microsecond, want: 3900 * time.Microsecond, hasOutput: true},
		{name: "EOF without output", finished: 2100 * time.Microsecond, want: 2100 * time.Microsecond},
		{name: "zero measurements", hasOutput: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Unix(100, 0)
			tracker := NewFirstByteTracker(start)
			tracker.MarkAt(start)
			// Observe transport completion before the consumer records output.
			tracker.observeSSE(nil, io.EOF, start.Add(tc.finished))
			if tc.hasOutput {
				tracker.RecordOutputAt(start.Add(tc.output))
				tracker.RecordOutputAt(start.Add(time.Hour))
			}
			forward, image := &ForwardResult{}, &OpenAIImageResult{}
			tracker.applyForwardTiming(forward)
			tracker.applyImageTiming(image)
			require.Equal(t, tc.want, tracker.Duration())
			require.Equal(t, tc.want, forward.Duration)
			require.Equal(t, tc.want, image.Duration)
			require.Zero(t, *forward.FirstByteMs)
			if tc.hasOutput {
				require.Equal(t, int(tc.output.Milliseconds()), *forward.FirstTokenMs)
				require.Equal(t, *forward.FirstTokenMs, *forward.StreamFirstEventMs)
				require.GreaterOrEqual(t, forward.Duration, time.Duration(*forward.FirstTokenMs)*time.Millisecond)
			} else {
				require.Nil(t, forward.FirstTokenMs)
				require.Nil(t, forward.StreamFirstEventMs)
			}
		})
	}
}

func TestFirstByteTrackerSSECompleteBusinessFrames(t *testing.T) {
	for _, payload := range []string{`{"v":{"conversation_id":"conv"}}`, `{"type":"message_start","message":{}}`, `{"response":{"candidates":[]}}`, `{"promptFeedback":{"blockReason":"SAFETY"}}`, `{"type":"response.created"}`, `{"type":"response.completed"}`, `{"type":"error","error":{}}`, `{"type":"image_generation.completed"}`} {
		t.Run(payload, func(t *testing.T) {
			tracker := NewFirstByteTracker(time.Now())
			tracker.Mark()
			tracker.observeSSE([]byte(": ping\n\ndata: [DONE]\n\ndata: {}\n\ndata: invalid\n\ndata: {\"type\":\"ping\"}\n\n"), nil, time.Now())
			first, stream := tracker.ObservedEventLatencies()
			require.Nil(t, first)
			require.Nil(t, stream)
			tracker.observeSSE([]byte("data: "+payload+"\r\n"), nil, time.Now())
			first, _ = tracker.ObservedEventLatencies()
			require.Nil(t, first)
			tracker.observeSSE([]byte("\r\n"), nil, time.Now())
			first, stream = tracker.ObservedEventLatencies()
			require.NotNil(t, first)
			require.NotNil(t, stream)
		})
	}
}

func TestFirstByteTrackerAttemptTimingRawRoundingAndNonStream(t *testing.T) {
	start := time.Now()
	tracker := NewFirstByteTracker(start)
	tracker.MarkAt(start.Add(1900 * time.Microsecond))
	tracker.eventAt = start.Add(1900 * time.Microsecond)
	first, stream := tracker.OutputLatencies()
	require.Nil(t, first, "business metadata must not create TTFT")
	require.Nil(t, stream)
	tracker.RecordOutputAt(start.Add(2100 * time.Microsecond))
	tracker.finishedAt = start.Add(3100 * time.Microsecond)
	result := &ForwardResult{}
	tracker.applyForwardTiming(result)
	require.Equal(t, 1, *result.FirstByteMs)
	require.Equal(t, 2, *result.FirstTokenMs)
	require.Equal(t, 0, *result.StreamFirstEventMs)
	require.Equal(t, 3100*time.Microsecond, result.Duration)
	resp := &http.Response{Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"candidates":[]}`))}
	fresh := trackResponseFirstByte(resp, time.Now())
	_, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	result = &ForwardResult{}
	fresh.applyForwardTiming(result)
	require.NotNil(t, result.FirstByteMs)
	require.Nil(t, result.FirstTokenMs)
	require.Nil(t, result.StreamFirstEventMs)
	require.Less(t, result.Duration, time.Second)
}

func TestFirstByteTrackerIndependentBusinessEventAndOutput(t *testing.T) {
	start := time.Unix(100, 0)
	tracker := NewFirstByteTracker(start)
	tracker.MarkAt(start.Add(1900 * time.Microsecond))
	tracker.observeSSE([]byte("data: {\"type\":\"response.created\"}\n\n"), nil, start.Add(2100*time.Microsecond))
	result := &OpenAIForwardResult{}
	tracker.applyOpenAITiming(result)
	require.Nil(t, result.FirstTokenMs)
	require.Nil(t, result.StreamFirstEventMs)
	tracker.RecordOutputAt(start.Add(10900 * time.Microsecond))
	tracker.RecordOutputAt(start.Add(time.Second))
	tracker.observeSSE([]byte("data: {\"type\":\"response.completed\"}\n\n"), nil, start.Add(time.Second))
	tracker.applyOpenAITiming(result)
	require.Equal(t, 10, *result.FirstTokenMs)
	require.Equal(t, 1, *result.FirstByteMs)
	require.Equal(t, 9, *result.StreamFirstEventMs)
	fresh := NewFirstByteTracker(start)
	fresh.RecordOutputAt(start.Add(time.Millisecond))
	result = &OpenAIForwardResult{}
	fresh.applyOpenAITiming(result)
	require.Equal(t, 1, *result.FirstTokenMs)
	require.Nil(t, result.FirstByteMs)
	require.Nil(t, result.StreamFirstEventMs)
	forward, image := &ForwardResult{}, &OpenAIImageResult{}
	fresh.applyForwardTiming(forward)
	fresh.applyImageTiming(image)
	require.Equal(t, 1, *forward.FirstTokenMs)
	require.Equal(t, 1, *image.FirstTokenMs)
	require.Nil(t, forward.StreamFirstEventMs)
	require.Nil(t, image.StreamFirstEventMs)
}

func TestFirstByteTrackerOutputTimingSnapshots(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		body, event, output   time.Duration
		wantFirst, wantStream int
	}{
		{"body equals metadata", 800 * time.Millisecond, 800 * time.Millisecond, 1200 * time.Millisecond, 1200, 400},
		{"metadata before output", 100 * time.Millisecond, 200 * time.Millisecond, 500 * time.Millisecond, 500, 400},
		{"zero", 0, 0, 0, 0, 0},
		{"rounding carry", 1900 * time.Microsecond, 1900 * time.Microsecond, 2100 * time.Microsecond, 2, 0},
		{"rounding no carry", 1100 * time.Microsecond, 1100 * time.Microsecond, 2200 * time.Microsecond, 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Unix(100, 0)
			tracker := NewFirstByteTracker(start)
			tracker.MarkAt(start.Add(tc.body))
			tracker.observeSSE([]byte("data: {\"type\":\"response.created\"}\n\n"), nil, start.Add(tc.event))
			require.Nil(t, tracker.StreamEventLatency())
			first, stream := tracker.RecordOutputAt(start.Add(tc.output))
			require.Equal(t, tc.wantFirst, *first)
			require.Equal(t, tc.wantStream, *stream)
			tracker.RecordOutputAt(start.Add(time.Hour))
			forward, openai, image := &ForwardResult{}, &OpenAIForwardResult{}, &OpenAIImageResult{}
			tracker.applyForwardTiming(forward)
			tracker.applyOpenAITiming(openai)
			tracker.applyImageTiming(image)
			for _, values := range [][3]*int{{forward.FirstByteMs, forward.FirstTokenMs, forward.StreamFirstEventMs}, {openai.FirstByteMs, openai.FirstTokenMs, openai.StreamFirstEventMs}, {image.FirstByteMs, image.FirstTokenMs, image.StreamFirstEventMs}} {
				require.Equal(t, tc.wantFirst, *values[1])
				require.Equal(t, tc.wantStream, *values[2])
				difference := *values[1] - *values[0] - *values[2]
				require.Contains(t, []int{0, 1}, difference)
			}
		})
	}
}

type firstByteErrReader struct{}

func (firstByteErrReader) Read([]byte) (int, error) { return 0, errors.New("boom") }
func (firstByteErrReader) Close() error             { return nil }

func TestFirstByteTrackerRecordsOnFirstPositiveReadOnly(t *testing.T) {
	tracker := NewFirstByteTracker(time.Now().Add(-25 * time.Millisecond))
	r := tracker.WrapReadCloser(io.NopCloser(strings.NewReader("abc")))
	buf := make([]byte, 1)
	n, err := r.Read(buf)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	first := tracker.Value()
	require.NotNil(t, first)
	require.GreaterOrEqual(t, *first, 20)

	time.Sleep(2 * time.Millisecond)
	_, _ = r.Read(buf)
	require.Equal(t, *first, *tracker.Value())
}

func TestFirstByteTrackerDoesNotRecordEOFOrEmptyError(t *testing.T) {
	tracker := NewFirstByteTracker(time.Now().Add(-10 * time.Millisecond))

	n, err := tracker.WrapReadCloser(io.NopCloser(strings.NewReader(""))).Read(make([]byte, 1))
	require.Equal(t, 0, n)
	require.ErrorIs(t, err, io.EOF)
	require.Nil(t, tracker.Value())

	n, err = tracker.WrapReadCloser(firstByteErrReader{}).Read(make([]byte, 1))
	require.Equal(t, 0, n)
	require.Error(t, err)
	require.Nil(t, tracker.Value())
}

func TestFirstByteTrackerMarkRecordsOnce(t *testing.T) {
	startAt := time.Now().Add(-15 * time.Millisecond)
	tracker := NewFirstByteTracker(startAt)
	tracker.Mark()
	first := tracker.Value()
	firstAt := tracker.At()
	require.NotNil(t, first)
	require.GreaterOrEqual(t, *first, 10)
	require.False(t, firstAt.IsZero())

	tracker.MarkAt(startAt.Add(time.Second))
	require.Equal(t, *first, *tracker.Value())
	require.Equal(t, firstAt, tracker.At())
}

func TestFirstByteTrackerMarkAtPreservesAbsoluteTime(t *testing.T) {
	startAt := time.Unix(100, 0)
	firstByteAt := startAt.Add(37 * time.Millisecond)
	tracker := NewFirstByteTracker(startAt)

	tracker.MarkAt(firstByteAt)

	require.Equal(t, 37, *tracker.Value())
	require.Equal(t, firstByteAt, tracker.At())
}

func TestFirstByteTrackerConcurrentMarkAndReadStayConsistent(t *testing.T) {
	startAt := time.Unix(100, 0)
	tracker := NewFirstByteTracker(startAt)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 1; i <= 32; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tracker.MarkAt(startAt.Add(time.Duration(i) * time.Millisecond))
			_ = tracker.Value()
			_ = tracker.At()
		}()
	}
	close(start)
	wg.Wait()

	firstByteAt := tracker.At()
	firstByteMs := tracker.Value()
	require.False(t, firstByteAt.IsZero())
	require.NotNil(t, firstByteMs)
	require.Equal(t, int(firstByteAt.Sub(startAt).Milliseconds()), *firstByteMs)
}

func TestFirstByteCallbackReadCloserCloseStopsCallbackOnce(t *testing.T) {
	calls := 0
	r := wrapReadCloserOnFirstByte(io.NopCloser(strings.NewReader("abc")), func() {
		calls++
	})

	require.NoError(t, r.Close())
	require.NoError(t, r.Close())
	require.Equal(t, 1, calls)
}

func TestFirstByteCallbackReadCloserReadThenCloseDoesNotDoubleCallback(t *testing.T) {
	calls := 0
	r := wrapReadCloserOnFirstByte(io.NopCloser(strings.NewReader("abc")), func() {
		calls++
	})

	_, err := r.Read(make([]byte, 1))
	require.NoError(t, err)
	require.NoError(t, r.Close())
	require.Equal(t, 1, calls)
}

func TestFirstEventGateStopIsConcurrentSafeAndDisablesTimeoutSelect(t *testing.T) {
	gate := newFirstEventGate(time.Hour)
	defer gate.Stop()

	firstEventCh := gate.C()
	stoppedCh := gate.Stopped()

	const goroutines = 64
	done := make(chan struct{}, goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			gate.Stop()
			done <- struct{}{}
		}()
	}
	gate.Stop()

	for i := 0; i < goroutines; i++ {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("concurrent Stop blocked")
		}
	}

	select {
	case <-firstEventCh:
		t.Fatal("timeout fired after gate stop")
	case <-stoppedCh:
		firstEventCh = nil
		stoppedCh = nil
	case <-time.After(time.Second):
		t.Fatal("stopped channel was not closed")
	}

	select {
	case <-firstEventCh:
		t.Fatal("disabled timeout channel should not be selectable")
	case <-stoppedCh:
		t.Fatal("disabled stopped channel should not be selectable")
	case <-time.After(10 * time.Millisecond):
	}
}
