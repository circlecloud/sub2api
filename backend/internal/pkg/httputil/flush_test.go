package httputil

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type observedFlushTestWriter struct {
	*httptest.ResponseRecorder
	err          error
	observations int
	standard     int
	void         int
}

func (w *observedFlushTestWriter) FlushObserved() error { w.observations++; return w.err }
func (w *observedFlushTestWriter) FlushError() error    { w.standard++; return nil }
func (w *observedFlushTestWriter) Flush()               { w.void++ }

type opaqueFlushTestWriter struct {
	http.ResponseWriter
	flushes int
	unwraps int
}

func (w *opaqueFlushTestWriter) Flush() { w.flushes++ }
func (w *opaqueFlushTestWriter) Unwrap() http.ResponseWriter {
	w.unwraps++
	return w.ResponseWriter
}

type errorFlushTestWriter struct {
	*httptest.ResponseRecorder
	err     error
	flushes int
}

func (w *errorFlushTestWriter) FlushError() error { w.flushes++; return w.err }

type unsupportedFlushTestWriter struct{}

func (unsupportedFlushTestWriter) Header() http.Header         { return make(http.Header) }
func (unsupportedFlushTestWriter) WriteHeader(int)             {}
func (unsupportedFlushTestWriter) Write(p []byte) (int, error) { return len(p), nil }

func TestFlushResponseWriterObservation(t *testing.T) {
	t.Run("unsupported_stays_unsupported", func(t *testing.T) {
		require.Equal(t, http.ErrNotSupported, FlushResponseWriter(unsupportedFlushTestWriter{}))
	})
	t.Run("observed_before_standard", func(t *testing.T) {
		writer := &observedFlushTestWriter{ResponseRecorder: httptest.NewRecorder(), err: ErrFlushUnobserved}
		require.Equal(t, ErrFlushUnobserved, FlushResponseWriter(writer))
		require.Equal(t, 1, writer.observations)
		require.Zero(t, writer.standard)
		require.Zero(t, writer.void)
		require.NoError(t, http.NewResponseController(writer).Flush())
		require.Equal(t, 1, writer.standard)
		require.Equal(t, 1, writer.observations)
	})
	t.Run("opaque_hook_is_not_unwrapped", func(t *testing.T) {
		inner := &errorFlushTestWriter{ResponseRecorder: httptest.NewRecorder()}
		writer := &opaqueFlushTestWriter{ResponseWriter: inner}
		require.Equal(t, ErrFlushUnobserved, FlushResponseWriter(writer))
		require.Equal(t, 1, writer.flushes)
		require.Zero(t, writer.unwraps)
		require.Zero(t, inner.flushes)
	})
	t.Run("native_gin_commits_header", func(t *testing.T) {
		writer := &errorFlushTestWriter{ResponseRecorder: httptest.NewRecorder(), err: io.ErrClosedPipe}
		c, _ := gin.CreateTestContext(writer)
		c.Writer.WriteHeader(http.StatusAccepted)
		require.Equal(t, io.ErrClosedPipe, FlushResponseWriter(c.Writer))
		require.True(t, c.Writer.Written())
		require.Equal(t, http.StatusAccepted, writer.Code)
		require.Equal(t, 1, writer.flushes)
	})
	t.Run("mixed_error_is_preserved", func(t *testing.T) {
		mixed := errors.Join(ErrFlushUnobserved, io.ErrClosedPipe)
		writer := &observedFlushTestWriter{ResponseRecorder: httptest.NewRecorder(), err: mixed}
		got := FlushResponseWriter(writer)
		require.Equal(t, mixed, got)
		require.NotEqual(t, ErrFlushUnobserved, got)
		require.ErrorIs(t, got, io.ErrClosedPipe)
	})
}
