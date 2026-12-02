package service

import (
	"fmt"
	"io"
	"sync"
	"time"
)

// kiroStreamIdleTimeout returns the maximum gap allowed between two upstream
// data reads on a Kiro event stream, following gateway.stream_data_interval_timeout
// (seconds, 0 disables). Zero means no idle limit.
func (s *KiroGatewayService) kiroStreamIdleTimeout() time.Duration {
	if s == nil {
		return 0
	}
	if s.streamIdleTimeoutOverride > 0 {
		return s.streamIdleTimeoutOverride
	}
	if s.cfg != nil && s.cfg.Gateway.StreamDataIntervalTimeout > 0 {
		return time.Duration(s.cfg.Gateway.StreamDataIntervalTimeout) * time.Second
	}
	return 0
}

// kiroStreamIdleTimeoutError reports that the upstream stopped sending data on
// an open connection. It is a net.Error with Timeout() == true so Ops
// diagnostics classify it as a timeout.
type kiroStreamIdleTimeoutError struct {
	interval time.Duration
}

func (e *kiroStreamIdleTimeoutError) Error() string {
	return fmt.Sprintf("kiro upstream stream idle timeout after %s", e.interval)
}

func (e *kiroStreamIdleTimeoutError) Timeout() bool   { return true }
func (e *kiroStreamIdleTimeoutError) Temporary() bool { return true }

// kiroIdleTimeoutReadCloser closes the wrapped body once no data has been read
// for interval, unblocking a pending Read; that Read and every later one
// return a kiroStreamIdleTimeoutError. The idle clock starts at construction.
type kiroIdleTimeoutReadCloser struct {
	rc       io.ReadCloser
	interval time.Duration

	mu       sync.Mutex
	timer    *time.Timer
	lastData time.Time
	timedOut bool
	closed   bool
}

// newKiroIdleTimeoutReadCloser wraps rc with an idle limit; interval <= 0
// returns rc unchanged.
func newKiroIdleTimeoutReadCloser(rc io.ReadCloser, interval time.Duration) io.ReadCloser {
	if rc == nil || interval <= 0 {
		return rc
	}
	r := &kiroIdleTimeoutReadCloser{rc: rc, interval: interval, lastData: time.Now()}
	r.timer = time.AfterFunc(interval, r.onTimer)
	return r
}

func (r *kiroIdleTimeoutReadCloser) onTimer() {
	r.mu.Lock()
	if r.closed || r.timedOut {
		r.mu.Unlock()
		return
	}
	if idle := time.Since(r.lastData); idle < r.interval {
		// Data arrived since the timer was armed; wait out the remainder.
		r.timer.Reset(r.interval - idle)
		r.mu.Unlock()
		return
	}
	r.timedOut = true
	r.mu.Unlock()
	_ = r.rc.Close()
}

func (r *kiroIdleTimeoutReadCloser) Read(p []byte) (int, error) {
	r.mu.Lock()
	if r.timedOut {
		r.mu.Unlock()
		return 0, &kiroStreamIdleTimeoutError{interval: r.interval}
	}
	r.mu.Unlock()

	n, err := r.rc.Read(p)

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.timedOut {
		return n, &kiroStreamIdleTimeoutError{interval: r.interval}
	}
	if n > 0 {
		r.lastData = time.Now()
	}
	return n, err
}

func (r *kiroIdleTimeoutReadCloser) Close() error {
	r.mu.Lock()
	r.closed = true
	r.timer.Stop()
	r.mu.Unlock()
	return r.rc.Close()
}
