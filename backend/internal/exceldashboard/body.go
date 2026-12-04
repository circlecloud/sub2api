package exceldashboard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
)

// bodyCapture is accessed under its recording's mutex. Files open lazily and stay open for streaming.
type bodyCapture struct {
	name        string
	meta        Body
	file        *os.File
	writeErr    error
	gapErr      error
	headersSeen bool
}

func newBody(kind string, attempt int, contentType, contentEncoding string) bodyCapture {
	return bodyCapture{
		name: bodyName(kind, attempt),
		meta: Body{State: StateNotSent, ContentType: contentType, ContentEncoding: contentEncoding},
	}
}

func (b *bodyCapture) setHeaders(header http.Header) {
	if b.headersSeen {
		return
	}
	b.headersSeen = true
	b.meta.ContentType = header.Get("Content-Type")
	b.meta.ContentEncoding = header.Get("Content-Encoding")
}

func (b *bodyCapture) open(r *recording) bool {
	if b.writeErr != nil {
		return false
	}
	if b.file != nil {
		return true
	}
	path := filepath.Join("bodies", r.entry.ID, b.name)
	full := filepath.Join(r.store.root, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		b.writeErr = err
		return false
	}
	file, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		b.writeErr = err
		return false
	}
	b.file = file
	r.entry.Files[b.name] = path
	return true
}

func (b *bodyCapture) write(r *recording, p []byte) {
	b.meta.Size += int64(len(p))
	if !b.open(r) || len(p) == 0 {
		return
	}
	n, err := b.file.Write(p)
	b.meta.StoredSize += int64(n)
	b.writeErr = err
}

func (b *bodyCapture) writeString(r *recording, p string) {
	b.meta.Size += int64(len(p))
	if !b.open(r) || len(p) == 0 {
		return
	}
	n, err := b.file.WriteString(p)
	b.meta.StoredSize += int64(n)
	b.writeErr = err
}

func (b *bodyCapture) outcome(state string, err error) {
	if b.meta.State != StateShortWrite && (b.meta.State != StateInterrupted || state == StateShortWrite) {
		b.meta.State = state
	}
	if err != nil && b.meta.Error == "" {
		b.meta.Error = err.Error()
	}
}

func (b *bodyCapture) complete(r *recording) {
	b.open(r)
	b.outcome(StateComplete, nil)
}

func (b *bodyCapture) finish() Body {
	if b.file != nil {
		b.writeErr = errors.Join(b.writeErr, b.file.Sync(), b.file.Close())
		b.file = nil
	}
	if failure := errors.Join(b.writeErr, b.gapErr); failure != nil {
		b.meta.State = StateUnavailable
		if b.meta.Error != "" {
			b.meta.Error += "\n"
		}
		b.meta.Error += failure.Error()
	}
	return b.meta
}

func (b *bodyCapture) discard() {
	if b.file != nil {
		_ = b.file.Close()
		b.file = nil
	}
}

// readCapture forwards the reader contract unchanged, recording bytes made visible at this boundary.
type readCapture struct {
	io.ReadCloser
	attempt         *AttemptCapture
	body            *bodyCapture
	stage           string
	expected        int64
	started         bool
	reads           uint64
	closeReadsUntil uint64
	closeActive     bool
	// Low bits hold the close phase (0 before, 1 active, 2 ended); each
	// observed Read result adds four. This atomic event is the result's
	// observation boundary, before contending for the recording mutex.
	closeEvents atomic.Uint64
}

func (c *readCapture) Read(p []byte) (int, error) {
	r := c.attempt.recording
	r.mu.Lock()
	c.reads++
	read := c.reads
	r.mu.Unlock()
	n, err := c.ReadCloser.Read(p)
	closePhase := c.closeEvents.Add(4) & 3
	requestEnded := r.requestContext != nil && r.requestContext.Err() != nil
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished {
		return n, err
	}
	if n > 0 {
		c.started = true
		c.body.write(r, p[:n])
	}
	switch {
	case errors.Is(err, io.EOF):
		if c.expected >= 0 && c.body.meta.Size < c.expected {
			c.fail(io.ErrUnexpectedEOF, !requestEnded)
		} else {
			c.body.complete(r)
		}
	case err != nil:
		if (closePhase == 1 || (closePhase == 2 && read <= c.closeReadsUntil)) && c.normalCloseCancellation(err) {
			if c.body.meta.State != StateComplete {
				c.body.outcome(StateEndedAfterTerminal, nil)
			}
		} else {
			c.fail(err, !requestEnded)
		}
	}
	return n, err
}

func (c *readCapture) Close() error {
	r := c.attempt.recording
	if c.stage == "upstream_response_read" {
		end := c.attempt.beginResponseClose()
		defer end()
	}
	err := c.ReadCloser.Close()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished {
		return err
	}
	if err != nil && !(c.closeActive && c.normalCloseCancellation(err)) {
		c.fail(err, false)
	} else {
		c.finalize()
	}
	return err
}

func (c *readCapture) normalCloseCancellation(err error) bool {
	r := c.attempt.recording
	return c.stage == "upstream_response_read" && c.attempt.terminal && c.attempt.closing &&
		errors.Is(err, context.Canceled) && (r.requestContext == nil || r.requestContext.Err() == nil)
}

func (c *readCapture) fail(err error, upstreamRead bool) {
	c.body.outcome(StateInterrupted, err)
	category := ErrorCategoryUnknown
	if upstreamRead && c.stage == "upstream_response_read" && hasUpstreamFailure(err) {
		category = ErrorCategoryUpstream
	}
	c.attempt.recording.addError(Error{Attempt: c.attempt.entry.Number, Stage: c.stage, Category: category, Err: err})
}

// finalize covers readers closed before EOF, including readers left open by a caller.
func (c *readCapture) finalize() {
	if c == nil || c.body.meta.State != StateNotSent {
		return
	}
	if c.stage == "upstream_response_read" && c.attempt.recording.requestContext != nil && c.attempt.recording.requestContext.Err() != nil {
		c.body.outcome(StateInterrupted, c.attempt.recording.requestContext.Err())
	} else if c.stage == "upstream_response_read" && c.attempt.terminal && c.attempt.closing {
		c.body.outcome(StateEndedAfterTerminal, nil)
	} else if c.stage != "upstream_response_read" && c.expected >= 0 && c.body.meta.Size == c.expected {
		c.body.complete(c.attempt.recording)
	} else if c.started || c.stage == "upstream_response_read" {
		c.body.outcome(StateInterrupted, fmt.Errorf("body closed before reaching EOF"))
	}
}
