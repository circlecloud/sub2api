package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type opsFlushResultWriter struct {
	*httptest.ResponseRecorder
	flushErr    error
	flushCalls  int
	beforeFlush func()
}

func (w *opsFlushResultWriter) FlushError() error {
	w.flushCalls++
	if w.beforeFlush != nil {
		w.beforeFlush()
	}
	w.ResponseRecorder.Flush()
	return w.flushErr
}

func (w *opsFlushResultWriter) Flush() { _ = w.FlushError() }

type opsUnobservedFlushWriter struct {
	*httptest.ResponseRecorder
	flushCalls int
}

func (w *opsUnobservedFlushWriter) Flush() {
	w.flushCalls++
	w.ResponseRecorder.Flush()
}

func TestOpsCaptureWriterDashboardFlushCompletion(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, chain := range []struct {
		name                 string
		timing, write, drain bool
	}{
		{name: "gin"},
		{name: "timing", timing: true},
		{name: "write timeout", write: true},
		{name: "body drain", drain: true},
		{name: "production middleware", timing: true, write: true, drain: true},
	} {
		for _, outcome := range []struct {
			name          string
			flushErr      error
			cancelOnFlush bool
			unobserved    bool
		}{
			{name: "successful flush then cancellation"},
			{name: "failed flush then cancellation", flushErr: io.ErrClosedPipe},
			{name: "failed flush cancels entry context", flushErr: io.ErrClosedPipe, cancelOnFlush: true},
			{name: "unobserved flush then cancellation", unobserved: true},
		} {
			t.Run(chain.name+"/"+outcome.name, func(t *testing.T) {
				store, err := exceldashboard.Open(t.TempDir())
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, store.Close()) })
				parent, cancel := context.WithCancel(t.Context())
				defer cancel()
				bottom := &opsFlushResultWriter{ResponseRecorder: httptest.NewRecorder(), flushErr: outcome.flushErr}
				if outcome.cancelOnFlush {
					bottom.beforeFlush = cancel
				}
				unknown := &opsUnobservedFlushWriter{ResponseRecorder: bottom.ResponseRecorder}
				var writer http.ResponseWriter = bottom
				if outcome.unobserved {
					writer = unknown
				}

				engine := gin.New()
				if chain.timing {
					engine.Use(middleware.ServerTiming(true))
				}
				engine.Use(OpsErrorLoggerMiddleware(nil), store.Middleware(exceldashboard.CaptureText))
				const terminal = "data: {\"type\":\"response.completed\"}\n\n"
				var boundCtx context.Context
				engine.POST("/v1/responses", func(c *gin.Context) {
					c.Set(string(middleware.ContextKeyUserRole), "admin")
					ctx := c.Request.Context()
					boundCtx = ctx
					exceldashboard.Start(ctx, 21, "Excel")
					exceldashboard.SetClientRequest(ctx, nil, "application/json")
					c.Header("Content-Type", "text/event-stream")
					finish := exceldashboard.BeginClientResponseCompletion(ctx)
					n, err := c.Writer.Write([]byte(terminal))
					require.NoError(t, err)
					require.Equal(t, len(terminal), n)
					flushErr := httputil.FlushResponseWriter(c.Writer)
					if outcome.unobserved {
						require.ErrorIs(t, flushErr, httputil.ErrFlushUnobserved)
						require.NoError(t, ctx.Err(), "unobservable flush must not cancel the request")
					} else {
						require.ErrorIs(t, flushErr, outcome.flushErr)
					}
					// An optimistic caller cannot grant completion after failed or
					// unobservable flushing, even when every byte was written.
					finish(true)
					require.Equal(t, outcome.flushErr == nil && !outcome.unobserved, exceldashboard.ClientResponseCompleted(ctx))
					cancel()
					require.ErrorIs(t, parent.Err(), context.Canceled)
				})

				var handler http.Handler = engine
				if chain.drain {
					handler = httputil.WithBodyReadTimeout(handler, time.Hour)
				}
				if chain.write {
					handler = httputil.WithWriteTimeout(handler, time.Hour)
				}
				request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader("{}")).WithContext(parent)
				request.Header.Set(servertiming.AdminUIHeader, "1")
				handler.ServeHTTP(writer, request)
				if outcome.unobserved {
					require.Equal(t, 1, unknown.flushCalls)
					require.Zero(t, bottom.flushCalls)
				} else {
					require.Equal(t, 1, bottom.flushCalls)
				}
				require.Equal(t, terminal, bottom.Body.String())
				if chain.timing {
					require.NotEmpty(t, bottom.Result().Header.Get(servertiming.HeaderName))
				}
				page, err := store.List(t.Context(), false, "", 1, 10)
				require.NoError(t, err)
				require.Len(t, page.Items, 1)
				detail, err := store.Detail(t.Context(), page.Items[0].ID)
				require.NoError(t, err)
				errorsPage, err := store.List(t.Context(), true, "", 1, 10)
				require.NoError(t, err)
				require.Empty(t, errorsPage.Items)
				if outcome.flushErr == nil && !outcome.unobserved {
					require.Equal(t, exceldashboard.StateComplete, detail.ClientResponse.State)
					require.False(t, detail.HasError)
					require.Empty(t, detail.Errors)
					return
				}
				require.False(t, exceldashboard.ClientResponseCompleted(boundCtx))
				require.Equal(t, exceldashboard.StateInterrupted, detail.ClientResponse.State)
				require.False(t, detail.HasError)
				require.Equal(t, "incomplete", *detail.CaptureState)
				require.Empty(t, detail.Errors)
				if outcome.unobserved {
					require.Equal(t, context.Canceled.Error(), detail.ClientResponse.Error)
				} else {
					require.Equal(t, io.ErrClosedPipe.Error(), detail.ClientResponse.Error)
				}
			})
		}
	}
}

func TestOpsCaptureWriterFlushReleaseLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, mode := range []string{"observed", "controller", "void"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pool := &deterministicOpsCaptureWriterStatePool{}
				started, resume := make(chan struct{}), make(chan struct{})
				bottom := &opsFlushResultWriter{
					ResponseRecorder: httptest.NewRecorder(),
					flushErr:         io.ErrClosedPipe,
					beforeFlush: func() {
						close(started)
						<-resume
					},
				}
				c, _ := gin.CreateTestContext(bottom)
				writer := acquireOpsCaptureWriterFromPool(pool, c.Writer)
				flushed := make(chan error, 1)
				go func() {
					switch mode {
					case "observed":
						flushed <- writer.FlushObserved()
					case "controller":
						flushed <- http.NewResponseController(writer).Flush()
					default:
						writer.Flush()
						flushed <- nil
					}
				}()
				<-started
				require.True(t, writer.state.mu.TryLock(), "state mutex remained locked across delegated flush")
				writer.state.mu.Unlock()
				released := make(chan struct{})
				go func() {
					releaseOpsCaptureWriter(writer)
					close(released)
				}()
				synctest.Wait()
				select {
				case <-released:
					t.Fatal("lease returned to pool while delegated flush was active")
				default:
				}
				require.Empty(t, pool.states)
				close(resume)
				synctest.Wait()
				if mode == "void" {
					require.NoError(t, <-flushed)
				} else {
					require.ErrorIs(t, <-flushed, io.ErrClosedPipe)
				}
				<-released
				require.Len(t, pool.states, 1)
				require.Equal(t, 1, bottom.flushCalls)
				// A released handle cannot flush the old or next pooled request.
				require.ErrorIs(t, writer.FlushObserved(), httputil.ErrFlushUnobserved)
				require.NoError(t, writer.FlushError())
				writer.Flush()
				require.Equal(t, 1, bottom.flushCalls)
			})
		})
	}
}
