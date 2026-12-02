package httputil

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type timeoutFlushProbe struct {
	*httptest.ResponseRecorder
	readDeadline, writeDeadline time.Time
	readArmed, writeArmed       bool
	flushCalls                  int
}

func (w *timeoutFlushProbe) SetReadDeadline(deadline time.Time) error {
	w.readDeadline = deadline
	return nil
}

func (w *timeoutFlushProbe) SetWriteDeadline(deadline time.Time) error {
	w.writeDeadline = deadline
	return nil
}

func (w *timeoutFlushProbe) Flush() {
	w.flushCalls++
	w.readArmed = !w.readDeadline.IsZero()
	w.writeArmed = !w.writeDeadline.IsZero()
	w.ResponseRecorder.Flush()
}

type timeoutFlushErrorProbe struct {
	*timeoutFlushProbe
	err error
}

func (w *timeoutFlushErrorProbe) FlushError() error {
	w.timeoutFlushProbe.Flush()
	return w.err
}

func TestTimeoutWritersPreserveObservedFlushResults(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, chain := range []struct {
		name         string
		write, drain bool
	}{
		{name: "write timeout", write: true},
		{name: "body drain", drain: true},
		{name: "body drain and write timeout", write: true, drain: true},
	} {
		for _, result := range []string{"success", "failure", "unobserved"} {
			for _, call := range []string{"observed through gin", "controller", "void"} {
				t.Run(chain.name+"/"+result+"/"+call, func(t *testing.T) {
					probe := &timeoutFlushProbe{ResponseRecorder: httptest.NewRecorder()}
					var writer http.ResponseWriter = probe
					if result != "unobserved" {
						bottom := &timeoutFlushErrorProbe{timeoutFlushProbe: probe}
						if result == "failure" {
							bottom.err = io.ErrClosedPipe
						}
						writer = bottom
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					var writeTimeout *writeTimeoutWriter
					if chain.write {
						writeTimeout = &writeTimeoutWriter{ResponseWriter: writer, timeout: time.Hour, cancel: cancel}
						writer = writeTimeout
					}
					if chain.drain {
						body := &bodyReadTimeout{
							ReadCloser: io.NopCloser(strings.NewReader("unread body")),
							controller: http.NewResponseController(writer),
							timeout:    time.Hour,
						}
						writer = &bodyDrainTimeoutWriter{ResponseWriter: writer, body: body}
					}
					var err error
					switch call {
					case "observed through gin":
						c, _ := gin.CreateTestContext(writer)
						err = FlushResponseWriter(c.Writer)
					case "controller":
						err = http.NewResponseController(writer).Flush()
					default:
						writer.(http.Flusher).Flush()
					}
					switch {
					case call == "void":
					case result == "failure":
						require.ErrorIs(t, err, io.ErrClosedPipe)
					case result == "unobserved" && call == "observed through gin":
						require.ErrorIs(t, err, ErrFlushUnobserved)
					default:
						require.NoError(t, err)
					}
					require.Equal(t, 1, probe.flushCalls)
					require.Equal(t, chain.write, probe.writeArmed)
					require.Equal(t, chain.drain, probe.readArmed)
					require.True(t, probe.writeDeadline.IsZero(), "write deadline was not cleared")
					require.True(t, probe.readDeadline.IsZero(), "drain deadline was not cleared")
					if result == "failure" && chain.write {
						require.ErrorIs(t, ctx.Err(), context.Canceled)
						require.ErrorIs(t, writeTimeout.err, io.ErrClosedPipe)
						_, writeErr := writeTimeout.Write([]byte("must not retry"))
						require.ErrorIs(t, writeErr, io.ErrClosedPipe)
					} else {
						require.NoError(t, ctx.Err())
						if writeTimeout != nil {
							require.NoError(t, writeTimeout.err)
							_, writeErr := writeTimeout.Write([]byte("continue streaming"))
							require.NoError(t, writeErr)
						}
					}
				})
			}
		}
	}
}
