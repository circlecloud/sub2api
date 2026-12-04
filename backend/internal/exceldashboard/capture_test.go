package exceldashboard

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestExcelDashboardCaptureKinds(t *testing.T) {
	store, root := openTestStore(t)
	var allowed CaptureKind
	gateway := gin.New()
	gateway.POST("/responses/:kind", store.Wrap(func(c *gin.Context) {
		ctx := c.Request.Context()
		kind := CaptureText
		if c.Param("kind") == "image" {
			kind = CaptureImage
		}
		body := []byte(`{"input":"private"}`)
		SetClientRequest(ctx, body, "application/json")
		StartKind(ctx, kind, 42, "excel")
		if c.Param("kind") == "switch-to-image" {
			StartKind(ctx, CaptureImage, 42, "excel")
			kind = CaptureImage
		}
		wantEnabled := allowed&kind != 0
		require.Equal(t, wantEnabled, Active(ctx))
		require.Equal(t, wantEnabled, store.live.listing().Total == 1)
		if !wantEnabled {
			if r := attachedRecording(ctx); r != nil {
				require.Nil(t, r.clientBody)
				require.Nil(t, r.clientBodyRelease)
			}
		}
		RecordError(ctx, Error{Stage: "test", Err: errors.New("private diagnostic")})
		c.String(http.StatusOK, "gateway result")
	}))

	total := 0
	for _, allowed = range []CaptureKind{0, CaptureText, CaptureImage, CaptureText | CaptureImage} {
		for _, tc := range []struct {
			path string
			kind CaptureKind
		}{
			{"text", CaptureText}, {"image", CaptureImage},
		} {
			req := httptest.NewRequest(http.MethodPost, "/responses/"+tc.path, nil)
			req = req.WithContext(WithCaptureKinds(req.Context(), allowed))
			w := httptest.NewRecorder()
			gateway.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, "gateway result", w.Body.String())
			if allowed&tc.kind != 0 {
				total++
			}
			page, err := store.List(t.Context(), false, "", 1, 100)
			require.NoError(t, err)
			require.Equal(t, total, page.Total)
		}
	}

	allowed = CaptureText
	req := httptest.NewRequest(http.MethodPost, "/responses/switch-to-image", nil)
	gateway.ServeHTTP(httptest.NewRecorder(), req.WithContext(WithCaptureKinds(req.Context(), allowed)))
	page, err := store.List(t.Context(), false, "", 1, 100)
	require.NoError(t, err)
	require.Equal(t, total, page.Total)
	dirs, err := os.ReadDir(filepath.Join(root, "excel-dashboard", "bodies"))
	require.NoError(t, err)
	require.Len(t, dirs, total)
}

func TestStreamingPreservesGatewaysWireBytes(t *testing.T) {
	store, _ := openTestStore(t)
	const clientRequest = "{\n  \"model\": \"excel\"\n}\n"
	const upstreamRequest = "{ \"model\": \"origin\" }\n"
	const upstreamFirst = "data: upstream\r\n\r\n"
	const upstreamLast = ": upstream heartbeat\r\n\r\n"
	const prelude = ": waiting\n\n"
	const adaptedFirst = "event: adapted\ndata: upstream\n\n"
	wireRequest := make(chan string, 1)
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		wireRequest <- string(body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamFirst)
		w.(http.Flusher).Flush()
		<-gate
		_, _ = io.WriteString(w, upstreamLast)
	}))
	defer upstream.Close()
	gateway := gin.New()
	gateway.Use(store.Middleware(CaptureText | CaptureImage))
	gateway.POST("/responses", func(c *gin.Context) {
		ctx := c.Request.Context()
		body, _ := io.ReadAll(c.Request.Body)
		SetClientRequest(ctx, body, c.ContentType())
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.WriteString(prelude)
		c.Writer.Flush()
		Start(ctx, 42, "shadow")
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, upstream.URL, strings.NewReader(upstreamRequest))
		req.Header.Set("Content-Type", "application/json")
		resp, err := CaptureHTTP(ctx, "initial", req, func() (*http.Response, error) {
			return upstream.Client().Do(req)
		})
		if err != nil {
			c.Error(err)
			return
		}
		defer resp.Body.Close()
		reader := bufio.NewReader(resp.Body)
		event := make([]byte, len(upstreamFirst))
		if _, err := io.ReadFull(reader, event); err != nil {
			c.Error(err)
			return
		}
		_, _ = c.Writer.Write([]byte(adaptedFirst))
		c.Writer.Flush()
		_, _ = io.Copy(c.Writer, reader)
	})
	server := httptest.NewServer(gateway)
	defer server.Close()
	defer release()
	client := server.Client()
	client.Timeout = 5 * time.Second
	response, err := client.Post(server.URL+"/responses", "application/json", strings.NewReader(clientRequest))
	require.NoError(t, err)
	defer response.Body.Close()
	first := make([]byte, len(prelude)+len(adaptedFirst))
	_, err = io.ReadFull(response.Body, first)
	require.NoError(t, err, "the first SSE events should arrive while the upstream is still open")
	require.Equal(t, prelude+adaptedFirst, string(first))
	release()
	last, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, upstreamLast, string(last))
	require.Equal(t, upstreamRequest, <-wireRequest)

	detail := lastDetail(t, store)
	require.Equal(t, "shadow", detail.AccountName)
	require.Equal(t, http.StatusOK, detail.Status)
	require.False(t, detail.HasError)
	require.Len(t, detail.Attempts, 1)
	require.Equal(t, StateComplete, assertBody(t, store, detail.ID, ClientRequest, 0, clientRequest).State)
	require.Equal(t, StateComplete, assertBody(t, store, detail.ID, UpstreamRequest, 1, upstreamRequest).State)
	require.Equal(t, StateComplete, assertBody(t, store, detail.ID, UpstreamResponse, 1, upstreamFirst+upstreamLast).State)
	require.Equal(t, StateComplete, assertBody(t, store, detail.ID, ClientResponse, 0, prelude+adaptedFirst+upstreamLast).State)
}

type upstreamCloseFailure struct {
	io.ReadCloser
	closeErr error
}

func (b upstreamCloseFailure) Close() error {
	_ = b.ReadCloser.Close()
	return b.closeErr
}

func TestBusinessErrorsAreIndependentOfCaptureCompleteness(t *testing.T) {
	for _, tc := range []struct {
		name, stage                           string
		category                              ErrorCategory
		clientStatus, upstreamStatus          int
		readErr, transportErr, closeErr       error
		truncated, closeEarly, storageFailure bool
		wantError, wantIncomplete             bool
	}{
		{name: "client HTTP error", clientStatus: 400},
		{name: "request schema diagnostic", stage: "tool_choice"},
		{name: "unknown upstream-looking diagnostic", stage: "stream_upstream_terminal"},
		{name: "local recording diagnostic", stage: "record_tool_diagnostic"},
		{name: "storage failure only", storageFailure: true, wantIncomplete: true},
		{name: "upstream HTTP400", upstreamStatus: 400, wantError: true},
		{name: "upstream HTTP200 response.failed", upstreamStatus: 200, stage: "stream_upstream_terminal", category: ErrorCategoryUpstream, wantError: true},
		{name: "upstream HTTP200 response.incomplete", upstreamStatus: 200, stage: "stream_upstream_terminal", category: ErrorCategoryUpstream, wantError: true},
		{name: "tool output schema failure", stage: "tool_choice", category: ErrorCategoryResponseParse, wantError: true},
		{name: "tool output JSON failure", stage: "direct_arguments_json", category: ErrorCategoryResponseParse, wantError: true},
		{name: "upstream truncated response", upstreamStatus: 200, truncated: true, wantError: true, wantIncomplete: true},
		{name: "read unexpected EOF", upstreamStatus: 200, readErr: io.ErrUnexpectedEOF, wantError: true, wantIncomplete: true},
		{name: "read canceled", upstreamStatus: 200, readErr: context.Canceled, wantIncomplete: true},
		{name: "read deadline", upstreamStatus: 200, readErr: context.DeadlineExceeded, wantIncomplete: true},
		{name: "read after local close", upstreamStatus: 200, readErr: http.ErrBodyReadAfterClose, wantIncomplete: true},
		{name: "local Close failure", upstreamStatus: 200, closeErr: errors.New("close failed"), wantIncomplete: true},
		{name: "truncation survives Close failure", upstreamStatus: 200, truncated: true, closeErr: errors.New("close failed"), wantError: true, wantIncomplete: true},
		{name: "read canceled and real truncation", upstreamStatus: 200, readErr: errors.Join(context.Canceled, io.ErrUnexpectedEOF), wantError: true, wantIncomplete: true},
		{name: "caller stopped reading", upstreamStatus: 200, closeEarly: true, wantIncomplete: true},
		{name: "transport canceled", transportErr: context.Canceled},
		{name: "transport failure", transportErr: errors.New("upstream connection reset"), wantError: true},
		{name: "upstream failure and storage failure", upstreamStatus: 400, storageFailure: true, wantError: true, wantIncomplete: true},
		{name: "truncation and storage failure", upstreamStatus: 200, truncated: true, storageFailure: true, wantError: true, wantIncomplete: true},
		{name: "parse failure and storage failure", stage: "direct_arguments_json", category: ErrorCategoryResponseParse, storageFailure: true, wantError: true, wantIncomplete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := openTestStore(t)
			if tc.storageFailure {
				bodyDir := filepath.Join(store.root, "bodies")
				require.NoError(t, os.Remove(bodyDir))
				require.NoError(t, os.WriteFile(bodyDir, nil, 0o600))
			}
			engine := gin.New()
			engine.Use(store.Middleware(CaptureText | CaptureImage))
			engine.POST("/responses", func(c *gin.Context) {
				ctx := c.Request.Context()
				Start(ctx, 1, "excel")
				SetClientRequest(ctx, nil, "application/json")
				if tc.stage != "" {
					RecordError(ctx, Error{Stage: tc.stage, Category: tc.category, Err: errors.New("source diagnostic")})
				}
				if tc.upstreamStatus != 0 || tc.transportErr != nil {
					req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.invalid", nil)
					require.NoError(t, err)
					resp, _ := CaptureHTTP(ctx, "initial", req, func() (*http.Response, error) {
						if tc.transportErr != nil {
							return nil, tc.transportErr
						}
						var body io.ReadCloser = io.NopCloser(strings.NewReader("observed"))
						expected := int64(len("observed"))
						if tc.truncated {
							expected = 100
						}
						if tc.readErr != nil {
							body = &closeCanceledBody{first: []byte("observed"), firstErr: tc.readErr, started: make(chan struct{}), closed: make(chan struct{})}
							expected = -1
						}
						if tc.closeErr != nil {
							body = upstreamCloseFailure{ReadCloser: body, closeErr: tc.closeErr}
						}
						return &http.Response{StatusCode: tc.upstreamStatus, ContentLength: expected, Body: body}, nil
					})
					if resp != nil {
						if !tc.closeEarly {
							_, _ = io.ReadAll(resp.Body)
						}
						_ = resp.Body.Close()
					}
				}
				if tc.clientStatus != 0 {
					c.Status(tc.clientStatus)
				}
				_, _ = c.Writer.WriteString("client result")
			})
			engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses", nil))
			detail := lastDetail(t, store)
			require.Equal(t, tc.wantError, detail.HasError)
			require.Equal(t, tc.wantError, detail.ErrorCount > 0)
			require.Equal(t, tc.wantIncomplete, *detail.CaptureState == "incomplete")
			if tc.stage != "" || tc.readErr != nil || tc.transportErr != nil {
				require.NotEmpty(t, detail.Errors, "all source diagnostics remain visible")
			}
			if tc.readErr != nil {
				require.Contains(t, detail.Attempts[0].Response.Error, tc.readErr.Error())
			}
			page, err := store.List(t.Context(), true, "", 1, 20)
			require.NoError(t, err)
			if tc.wantError {
				require.Len(t, page.Items, 1)
			} else {
				require.Empty(t, page.Items)
			}
		})
	}
}

func TestFailuresSurviveSuccessfulRepair(t *testing.T) {
	store, _ := openTestStore(t)
	engine := gin.New()
	engine.Use(store.Middleware(CaptureText | CaptureImage))
	engine.POST("/responses", func(c *gin.Context) {
		ctx := c.Request.Context()
		SetClientRequest(ctx, nil, "application/json")
		Start(ctx, 5, "excel")
		call := func(callCtx context.Context, kind string, resp *http.Response, sendErr error) *http.Response {
			req, err := http.NewRequestWithContext(callCtx, http.MethodPost, "http://test.invalid/responses", nil)
			require.NoError(t, err)
			recorded, actual := CaptureHTTP(ctx, kind, req, func() (*http.Response, error) { return resp, sendErr })
			require.Equal(t, sendErr, actual)
			if recorded != nil {
				require.Equal(t, LatestAttempt(ctx), AttemptNumber(recorded.Request.Context()))
			}
			return recorded
		}
		transportErr := errors.New("dial error")
		call(ctx, "initial", nil, fmt.Errorf("upstream wrapper: %w", transportErr))
		first := call(WithPendingTool(ctx, Tool{Prompt: "initial prompt", Protocol: "json"}), "retry", &http.Response{
			StatusCode:    http.StatusBadGateway,
			Body:          io.NopCloser(strings.NewReader("incomplete raw")),
			ContentLength: 100,
		}, nil)
		_, _ = io.ReadAll(first.Body)
		_ = first.Body.Close()
		var value struct{ Count int }
		badJSON := []byte(`{"Count":"wrong"}`)
		err := json.Unmarshal(badJSON, &value)
		RecordError(first.Request.Context(), Error{Stage: "tool_schema", Category: ErrorCategoryResponseParse, Err: fmt.Errorf("tool call failed: %w", err),
			Input: badJSON, ToolName: "calculate", CallID: "first-call", Schema: json.RawMessage(`{"type":"integer"}`)})
		RecordTool(first.Request.Context(), Tool{Name: "calculate", CallID: "first-call", Raw: badJSON})
		call(ctx, "repair", &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil)
		_, _ = c.Writer.WriteString("repaired")
	})
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/responses", nil))
	require.Equal(t, http.StatusOK, response.Code)
	detail := lastDetail(t, store)
	require.True(t, detail.HasError)
	require.Len(t, detail.Attempts, 3)
	require.Equal(t, StateNotSent, detail.Attempts[0].Request.State)
	require.Equal(t, StateNotSent, detail.Attempts[0].Response.State)
	require.Equal(t, "upstream wrapper: dial error", detail.Attempts[0].Error)
	require.Equal(t, http.StatusBadGateway, detail.Attempts[1].Status)
	require.Equal(t, StateInterrupted, assertBody(t, store, detail.ID, UpstreamResponse, 2, "incomplete raw").State)
	require.Equal(t, StateComplete, assertBody(t, store, detail.ID, UpstreamResponse, 3, "").State)
	require.Equal(t, StateComplete, assertBody(t, store, detail.ID, UpstreamRequest, 3, "").State)
	require.Equal(t, StateComplete, assertBody(t, store, detail.ID, ClientRequest, 0, "").State)
	require.Equal(t, 4, detail.ErrorCount)
	require.Equal(t, []string{"upstream wrapper: dial error", "dial error"}, detail.Errors[0].Chain)
	require.Equal(t, "upstream_status", detail.Errors[1].Stage)
	require.Equal(t, "upstream_response_read", detail.Errors[2].Stage)
	last := detail.Errors[3]
	require.Equal(t, 2, last.Attempt)
	require.Equal(t, "first-call", last.CallID)
	require.Equal(t, "Count", last.Path)
	require.Positive(t, last.Offset)
	require.JSONEq(t, `"int"`, string(last.Expected))
	require.JSONEq(t, `"string"`, string(last.Actual))
	require.JSONEq(t, `"{\"Count\":\"wrong\"}"`, string(last.Input))
	require.JSONEq(t, `{"type":"integer"}`, string(last.Schema))
	require.Len(t, detail.Tools, 2)
	require.Contains(t, string(detail.Tools[0]), `"prompt":"initial prompt"`)
	require.Contains(t, string(detail.Tools[1]), `"call_id":"first-call"`)
}

func TestUnselectedAndPreRoutingFailures(t *testing.T) {
	store, _ := openTestStore(t)
	engine := gin.New()
	engine.Use(store.Middleware(CaptureText | CaptureImage))
	engine.POST("/responses", func(c *gin.Context) {
		ctx := c.Request.Context()
		require.True(t, Enabled(ctx))
		require.False(t, Active(ctx))
		if c.Query("candidate") != "yes" {
			SetClientRequest(ctx, []byte("unused"), "application/json")
			_, _ = c.Writer.WriteString("other provider")
			return
		}
		SetClientRequestReadFailure(ctx, 123)
		StartPreRoutingFailure(ctx, CaptureText)
		RecordError(ctx, Error{Stage: "ingress", Err: io.ErrUnexpectedEOF})
		c.Status(http.StatusBadRequest)
	})
	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses", nil))
	page, err := store.List(context.Background(), false, "", 1, 20)
	require.NoError(t, err)
	require.Empty(t, page.Items)
	entries, err := os.ReadDir(filepath.Join(store.root, "bodies"))
	require.NoError(t, err)
	require.Empty(t, entries)
	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses?candidate=yes", nil))
	detail := lastDetail(t, store)
	require.Equal(t, attributionPreRouting, detail.Attribution)
	require.Empty(t, detail.Attempts)
	require.False(t, detail.HasError)
	require.Equal(t, StateInterrupted, detail.ClientRequest.State)
	require.EqualValues(t, 123, detail.ClientRequest.Size)
	require.EqualValues(t, 0, detail.ClientRequest.StoredSize)
	_, _, err = store.OpenBody(context.Background(), detail.ID, ClientRequest, 0)
	require.ErrorIs(t, err, ErrNotFound)
	require.Equal(t, StateComplete, assertBody(t, store, detail.ID, ClientResponse, 0, "").State)
}

type shortWriter struct{ *httptest.ResponseRecorder }

func (w shortWriter) Write(p []byte) (int, error) {
	n, _ := w.ResponseRecorder.Write(p[:2])
	return n, io.ErrShortWrite
}

func TestShortClientWriteKeepsAcceptedBytes(t *testing.T) {
	store, _ := openTestStore(t)
	engine := gin.New()
	engine.Use(store.Middleware(CaptureText | CaptureImage))
	engine.POST("/responses", func(c *gin.Context) {
		Start(c.Request.Context(), 1, "excel")
		n, err := c.Writer.Write([]byte("partially written"))
		require.ErrorIs(t, err, io.ErrShortWrite)
		require.Equal(t, 2, n)
	})
	writer := shortWriter{httptest.NewRecorder()}
	engine.ServeHTTP(writer, httptest.NewRequest(http.MethodPost, "/responses", nil))
	detail := lastDetail(t, store)
	require.False(t, detail.HasError)
	meta := assertBody(t, store, detail.ID, ClientResponse, 0, "pa")
	require.Equal(t, StateShortWrite, meta.State)
	require.EqualValues(t, 2, meta.Size)
}

type fullWriteError struct{ *httptest.ResponseRecorder }

func (w fullWriteError) Write(p []byte) (int, error) {
	n, _ := w.ResponseRecorder.Write(p)
	return n, errors.New("downstream write failed")
}

// TestClientResponseHTTPDisconnectBeforeHandlerReturn fixes the transport timing
// independently of any protocol-aware completion API: the client closes after
// receiving the selected frame, and the handler cannot return until its real
// incoming context has canceled. A successful Write alone cannot prove terminal
// protocol completion to the recorder.
func TestClientResponseHTTPDisconnectBeforeHandlerReturn(t *testing.T) {
	const completed = "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n"
	const delta = "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n"
	for _, tc := range []struct {
		name, frame               string
		cancelRequest             bool
		verified, markAfterCancel bool
	}{
		{name: "unmarked terminal then close body", frame: completed},
		{name: "unmarked terminal then cancel original request", frame: completed, cancelRequest: true},
		{name: "verified terminal then close body", frame: completed, verified: true},
		{name: "verified terminal then cancel original request", frame: completed, cancelRequest: true, verified: true},
		{name: "verified writes committed after request cancellation", frame: completed, cancelRequest: true, verified: true, markAfterCancel: true},
		{name: "cancel before terminal", frame: delta, cancelRequest: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := openTestStore(t)
			testCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			allowReturn := make(chan struct{})
			releaseHandler := sync.OnceFunc(func() { close(allowReturn) })
			handlerDone := make(chan struct{})
			type observed struct {
				n                    int
				writeErr, contextErr error
				stateBeforeFinish    string
				completed            bool
			}
			observations := make(chan observed, 1)
			engine := gin.New()
			engine.Use(store.Middleware(CaptureText | CaptureImage))
			engine.POST("/responses", func(c *gin.Context) {
				ctx := c.Request.Context()
				Start(ctx, 1, "excel")
				SetClientRequest(ctx, nil, "application/json")
				c.Header("Content-Type", "text/event-stream")
				finish := func(bool) {}
				if tc.verified {
					finish = BeginClientResponseCompletion(ctx)
				}
				defer finish(false)
				n, err := c.Writer.WriteString(tc.frame)
				c.Writer.Flush()
				if !tc.markAfterCancel {
					finish(n == len(tc.frame) && err == nil)
				}
				select {
				case <-ctx.Done():
				case <-testCtx.Done():
				}
				if tc.markAfterCancel {
					finish(n == len(tc.frame) && err == nil)
				}
				r := fromContext(ctx)
				r.mu.Lock()
				before := r.clientResponse.meta.State
				r.mu.Unlock()
				observations <- observed{n: n, writeErr: err, contextErr: ctx.Err(), stateBeforeFinish: before, completed: ClientResponseCompleted(ctx)}
				select {
				case <-allowReturn:
				case <-testCtx.Done():
				}
			})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(handlerDone)
				engine.ServeHTTP(w, r)
			}))
			defer server.Close()
			defer releaseHandler()
			requestCtx, cancelRequest := context.WithCancel(testCtx)
			defer cancelRequest()
			req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, server.URL+"/responses", nil)
			require.NoError(t, err)
			response, err := server.Client().Do(req)
			require.NoError(t, err)
			defer response.Body.Close()
			received := make([]byte, len(tc.frame))
			_, err = io.ReadFull(response.Body, received)
			require.NoError(t, err)
			require.Equal(t, tc.frame, string(received))
			require.Equal(t, http.StatusOK, response.StatusCode)
			if tc.cancelRequest {
				cancelRequest()
			} else {
				require.NoError(t, response.Body.Close())
			}
			select {
			case actual := <-observations:
				require.NoError(t, actual.writeErr)
				require.Equal(t, len(tc.frame), actual.n)
				require.ErrorIs(t, actual.contextErr, context.Canceled)
				require.Equal(t, StateComplete, actual.stateBeforeFinish, "all selected bytes were captured before handler return")
				require.Equal(t, tc.verified, actual.completed)
			case <-testCtx.Done():
				t.Fatal("server did not observe the real incoming request cancellation")
			}
			page, err := store.List(t.Context(), false, "", 1, 20)
			require.NoError(t, err)
			require.Empty(t, page.Items, "handler must still be in its controlled cleanup phase")
			releaseHandler()
			select {
			case <-handlerDone:
			case <-testCtx.Done():
				t.Fatal("handler did not return after releasing cleanup")
			}
			detail := lastDetail(t, store)
			require.Equal(t, http.StatusOK, detail.Status)
			if tc.verified {
				require.Equal(t, StateComplete, detail.ClientResponse.State)
				require.Empty(t, detail.ClientResponse.Error)
				require.False(t, detail.HasError)
				require.Equal(t, "normal", *detail.CaptureState)
			} else {
				require.Equal(t, StateInterrupted, detail.ClientResponse.State)
				require.Equal(t, "context canceled", detail.ClientResponse.Error)
				require.False(t, detail.HasError)
				require.Equal(t, "incomplete", *detail.CaptureState)
			}
			require.Equal(t, int64(len(tc.frame)), detail.ClientResponse.Size)
			require.Equal(t, detail.ClientResponse.Size, detail.ClientResponse.StoredSize)
			assertBody(t, store, detail.ID, ClientResponse, 0, tc.frame)
		})
	}
}

type clientCompletionActionWriter struct {
	*httptest.ResponseRecorder
	action func([]byte) (int, error)
}

func (w clientCompletionActionWriter) Write(p []byte) (int, error)       { return w.action(p) }
func (w clientCompletionActionWriter) WriteString(p string) (int, error) { return w.Write([]byte(p)) }

type clientFlushResultWriter struct {
	*httptest.ResponseRecorder
	failure          error
	onFlush          func()
	flushes, headers int
}

func (w *clientFlushResultWriter) WriteHeader(status int) {
	w.headers++
	w.ResponseRecorder.WriteHeader(status)
}

func (w *clientFlushResultWriter) FlushError() error {
	w.flushes++
	if w.onFlush != nil {
		w.onFlush()
	}
	if w.failure != nil {
		return w.failure
	}
	w.ResponseRecorder.Flush()
	return nil
}

func (w *clientFlushResultWriter) Flush() { _ = w.FlushError() }

// unknownClientFlushWriter deliberately embeds Gin and exposes Unwrap, while
// retaining its own Flush behavior. Capture must execute that behavior once and
// cannot infer a successful error-aware flush through this unknown adapter.
type unknownClientFlushWriter struct {
	gin.ResponseWriter
	flushes int
}

func (w *unknownClientFlushWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *unknownClientFlushWriter) Flush() {
	w.flushes++
	w.ResponseWriter.Flush()
}

func TestClientResponseCompletionPreservesFlushFailures(t *testing.T) {
	for _, tc := range []struct {
		name, sentinel                                                                        string
		failFlush, cancelOnFlush, lateFailure, unknownWrapper, controller, observed, noCancel bool
	}{
		{name: "flush failure", failFlush: true},
		{name: "flush failure cancels incoming request", failFlush: true, cancelOnFlush: true},
		{name: "flush controller returns actual error", failFlush: true, controller: true},
		{name: "wrapped sentinel remains an error", failFlush: true, controller: true, noCancel: true, sentinel: "wrapped"},
		{name: "mixed sentinel preserves real flush failure", failFlush: true, controller: true, noCancel: true, sentinel: "mixed"},
		{name: "failure after completion invalidates evidence", lateFailure: true, cancelOnFlush: true},
		{name: "normal flush then client closes"},
		{name: "unknown Gin adapter preserves Flush", unknownWrapper: true},
		{name: "unknown Gin adapter creates no failure", unknownWrapper: true, controller: true, noCancel: true},
		{name: "unknown observation crosses capture", unknownWrapper: true, observed: true, noCancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := openTestStore(t)
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			failure := errors.New("actual downstream flush failure")
			switch tc.sentinel {
			case "wrapped":
				failure = fmt.Errorf("wrapped observation result: %w", httputil.ErrFlushUnobserved)
			case "mixed":
				failure = errors.Join(httputil.ErrFlushUnobserved, io.ErrClosedPipe)
			}
			writer := &clientFlushResultWriter{ResponseRecorder: httptest.NewRecorder()}
			if tc.failFlush {
				writer.failure = failure
			}
			if tc.cancelOnFlush {
				writer.onFlush = func() {
					if writer.failure != nil {
						cancel()
					}
				}
			}
			engine := gin.New()
			var unknown *unknownClientFlushWriter
			if tc.unknownWrapper {
				engine.Use(func(c *gin.Context) {
					unknown = &unknownClientFlushWriter{ResponseWriter: c.Writer}
					c.Writer = unknown
					c.Next()
				})
			}
			engine.Use(store.Middleware(CaptureText | CaptureImage))
			engine.POST("/responses", func(c *gin.Context) {
				ctx := c.Request.Context()
				Start(ctx, 1, "excel")
				SetClientRequest(ctx, nil, "application/json")
				c.Status(http.StatusCreated)
				finish := BeginClientResponseCompletion(ctx)
				n, err := c.Writer.WriteString("data: terminal\n\n")
				require.NoError(t, err)
				require.Equal(t, len("data: terminal\n\n"), n)
				if tc.observed {
					require.Same(t, httputil.ErrFlushUnobserved, httputil.FlushResponseWriter(c.Writer))
				} else if tc.controller {
					flushErr := http.NewResponseController(c.Writer).Flush()
					if tc.unknownWrapper {
						require.NoError(t, flushErr, "standard FlushError preserves the adapter's original result")
					} else {
						require.Same(t, failure, flushErr)
					}
				} else {
					c.Writer.Flush()
				}
				finish(true)
				if tc.lateFailure {
					// First flush occurred before cancellation: allow valid evidence,
					// then make the next real flush fail without another Write.
					require.True(t, ClientResponseCompleted(ctx))
					writer.failure = failure
					c.Writer.Flush()
				}
				wantEvidence := !tc.failFlush && !tc.lateFailure && !tc.unknownWrapper
				require.Equal(t, wantEvidence, ClientResponseCompleted(ctx))
				if tc.noCancel {
					require.NoError(t, ctx.Err(), "an unobserved flush cannot create a cancellation")
				} else {
					cancel()
				}
			})
			engine.ServeHTTP(writer, httptest.NewRequest(http.MethodPost, "/responses", nil).WithContext(parent))
			detail := lastDetail(t, store)
			require.Equal(t, http.StatusCreated, writer.Code)
			require.Equal(t, 1, writer.headers, "Gin must commit its selected header exactly once")
			wantFlushes := 1
			if tc.lateFailure {
				wantFlushes = 2
			}
			require.Equal(t, wantFlushes, writer.flushes)
			if tc.unknownWrapper {
				require.Equal(t, 1, unknown.flushes, "capture must not bypass a custom Gin adapter's Flush")
			}
			if tc.failFlush || tc.lateFailure {
				require.Equal(t, StateInterrupted, detail.ClientResponse.State)
				require.Equal(t, failure.Error(), detail.ClientResponse.Error)
				require.False(t, detail.HasError)
			} else if tc.unknownWrapper && !tc.noCancel {
				require.Equal(t, StateInterrupted, detail.ClientResponse.State)
				require.Equal(t, context.Canceled.Error(), detail.ClientResponse.Error)
			} else {
				require.Equal(t, StateComplete, detail.ClientResponse.State)
				require.Empty(t, detail.ClientResponse.Error)
				require.False(t, detail.HasError)
			}
		})
	}
}

func TestClientResponseCompletionRequiresSuccessfulTerminalWrites(t *testing.T) {
	for _, tc := range []struct {
		name         string
		wantEvidence bool
		state        string
	}{
		{name: "full terminal then cancellation", wantEvidence: true, state: StateComplete},
		{name: "cancellation before transaction commit", wantEvidence: true, state: StateComplete},
		{name: "no writes after transaction began", state: StateInterrupted},
		{name: "empty write", state: StateInterrupted},
		{name: "aborted transaction", state: StateInterrupted},
		{name: "cancellation before actual write", state: StateInterrupted},
		{name: "cancellation during actual write", state: StateInterrupted},
		{name: "earlier write failure", state: StateInterrupted},
		{name: "terminal write failure", state: StateInterrupted},
		{name: "terminal short write", state: StateShortWrite},
		{name: "later write failure", state: StateInterrupted},
		{name: "handler panic after terminal", wantEvidence: true, state: StateInterrupted},
		{name: "deadline after terminal", wantEvidence: true, state: StateInterrupted},
		{name: "storage failure after terminal", wantEvidence: true, state: StateUnavailable},
		{name: "earlier diagnostic retained", wantEvidence: true, state: StateComplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := openTestStore(t)
			engine := gin.New()
			engine.Use(store.Middleware(CaptureText | CaptureImage))
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			var boundCtx context.Context
			writes := 0
			recorder := httptest.NewRecorder()
			writer := clientCompletionActionWriter{ResponseRecorder: recorder, action: func(p []byte) (int, error) {
				writes++
				if tc.name == "cancellation during actual write" {
					cancel()
				}
				if (tc.name == "earlier write failure" && writes == 1) ||
					(tc.name == "terminal write failure" && writes == 2) ||
					(tc.name == "later write failure" && writes == 3) {
					n, _ := recorder.Write(p)
					return n, errors.New("actual downstream write failure")
				}
				if tc.name == "terminal short write" && writes == 2 {
					n, _ := recorder.Write(p[:1])
					return n, io.ErrShortWrite
				}
				return recorder.Write(p)
			}}
			engine.POST("/responses", func(c *gin.Context) {
				ctx := c.Request.Context()
				boundCtx = ctx
				Start(ctx, 1, "excel")
				SetClientRequest(ctx, nil, "application/json")
				_, _ = c.Writer.WriteString("previous event\n\n")
				if tc.name == "earlier diagnostic retained" {
					RecordError(ctx, Error{Stage: "earlier", Err: errors.New("earlier parse failed")})
				}
				finish := BeginClientResponseCompletion(ctx)
				if tc.name == "cancellation before actual write" {
					cancel()
				}
				switch tc.name {
				case "no writes after transaction began":
				case "empty write":
					_, _ = c.Writer.Write(nil)
				default:
					_, _ = c.Writer.Write([]byte("data: terminal\n\n"))
				}
				if tc.name == "cancellation before transaction commit" {
					cancel()
				}
				if tc.name == "aborted transaction" {
					finish(false)
				}
				finish(true)
				finish(true)
				finish(false)
				if tc.name == "later write failure" {
					require.True(t, ClientResponseCompleted(ctx))
					_, _ = c.Writer.Write([]byte("trailing data"))
				}
				require.Equal(t, tc.wantEvidence, ClientResponseCompleted(ctx))
				if tc.name == "storage failure after terminal" {
					r := fromContext(ctx)
					r.mu.Lock()
					require.NoError(t, r.clientResponse.file.Close())
					r.mu.Unlock()
				}
				cancel()
				if tc.name == "handler panic after terminal" {
					panic("handler stopped after terminal")
				}
				if tc.name == "deadline after terminal" {
					// Exercise the completion snapshot's deadline branch directly;
					// context.CancelFunc itself always reports context.Canceled.
					fromContext(ctx).finish(http.StatusOK, c.Writer.Header(), context.DeadlineExceeded, true)
				}
			})
			run := func() {
				engine.ServeHTTP(writer, httptest.NewRequest(http.MethodPost, "/responses", nil).WithContext(parent))
			}
			if tc.name == "handler panic after terminal" {
				require.Panics(t, run)
			} else {
				run()
			}
			detail := lastDetail(t, store)
			require.Equal(t, tc.state, detail.ClientResponse.State)
			if tc.state != StateComplete {
				require.False(t, detail.HasError)
				require.Equal(t, "incomplete", *detail.CaptureState)
				require.False(t, ClientResponseCompleted(boundCtx))
			} else if tc.name == "earlier diagnostic retained" {
				require.False(t, detail.HasError)
				require.Equal(t, "diagnostic", *detail.CaptureState)
				require.Len(t, detail.Errors, 1)
				require.Equal(t, "earlier", detail.Errors[0].Stage)
			} else {
				require.False(t, detail.HasError)
				require.Equal(t, "normal", *detail.CaptureState)
			}
		})
	}
}

type terminalWriteObservationContext struct {
	context.Context
	calls    atomic.Uint32
	observed chan struct{}
	resume   chan struct{}
}

func (c *terminalWriteObservationContext) Err() error {
	err := c.Context.Err()
	if c.calls.Add(1) == 2 {
		// The actual post-write Err observation has happened. Delay its return
		// while the request is canceled and the recording mutex is contended.
		close(c.observed)
		<-c.resume
	}
	return err
}

func TestClientResponseCompletionFreezesWriteResultBeforeRecordingLock(t *testing.T) {
	store, _ := openTestStore(t)
	engine := gin.New()
	engine.Use(store.Middleware(CaptureText | CaptureImage))
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	observedCtx := &terminalWriteObservationContext{Context: parent, observed: make(chan struct{}), resume: make(chan struct{})}
	engine.POST("/responses", func(c *gin.Context) {
		ctx := c.Request.Context()
		Start(ctx, 1, "excel")
		SetClientRequest(ctx, nil, "application/json")
		finish := BeginClientResponseCompletion(ctx)
		result := make(chan error, 1)
		go func() { _, err := c.Writer.WriteString("data: terminal\n\n"); result <- err }()
		<-observedCtx.observed
		r := fromContext(ctx)
		r.mu.Lock()
		cancel()
		close(observedCtx.resume)
		r.mu.Unlock()
		require.NoError(t, <-result)
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		finish(true)
		require.True(t, ClientResponseCompleted(ctx))
	})
	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses", nil).WithContext(observedCtx))
	detail := lastDetail(t, store)
	require.Equal(t, StateComplete, detail.ClientResponse.State)
	require.False(t, detail.HasError)
}

func TestClientResponseCompletionNoopBeforeActivation(t *testing.T) {
	BeginClientResponseCompletion(nil)(true)
	require.False(t, ClientResponseCompleted(nil))
	BeginClientResponseCompletion(context.Background())(true)
	require.False(t, ClientResponseCompleted(context.Background()))
	store, _ := openTestStore(t)
	engine := gin.New()
	engine.Use(store.Middleware(CaptureText | CaptureImage))
	var boundCtx context.Context
	engine.POST("/responses", func(c *gin.Context) {
		ctx := c.Request.Context()
		boundCtx = ctx
		finish := BeginClientResponseCompletion(ctx)
		Start(ctx, 1, "excel")
		_, _ = c.Writer.WriteString("data: terminal\n\n")
		finish(true)
		require.False(t, ClientResponseCompleted(ctx))
	})
	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses", nil))
	BeginClientResponseCompletion(boundCtx)(true)
	require.False(t, ClientResponseCompleted(boundCtx))
}

func TestClientResponseCompletionUsesOriginalRequestContext(t *testing.T) {
	for _, async := range []bool{false, true} {
		for _, tc := range []struct {
			name, state, failure string
			parentCancel, panic  bool
		}{
			{name: "internal child canceled", state: StateComplete},
			{name: "real parent canceled", state: StateInterrupted, parentCancel: true, failure: "context canceled"},
			{name: "writer error", state: StateInterrupted, failure: "downstream write failed"},
			{name: "short write", state: StateShortWrite, failure: "short write"},
			{name: "handler stopped", state: StateInterrupted, panic: true, failure: "gateway handler stopped before returning"},
		} {
			name := tc.name + "/sync"
			if async {
				name = tc.name + "/async"
			}
			t.Run(name, func(t *testing.T) {
				store, _ := openTestStore(t)
				engine := gin.New()
				engine.Use(store.Middleware(CaptureText | CaptureImage))
				parent, cancelParent := context.WithCancel(t.Context())
				defer cancelParent()
				var releaseTask func()
				// Keep a failed assertion from leaving an asynchronous recording
				// open while the Store cleanup waits for active requests.
				defer func() {
					if releaseTask != nil {
						releaseTask()
					}
				}()
				engine.POST("/responses", func(c *gin.Context) {
					ctx := c.Request.Context()
					Start(ctx, 1, "excel")
					SetClientRequest(ctx, nil, "application/json")
					if async {
						releaseTask = RetainAsync(context.WithoutCancel(ctx))
						c.Status(http.StatusAccepted)
					}
					child, cancelChild := context.WithCancel(ctx)
					c.Request = c.Request.WithContext(child)
					n, err := c.Writer.Write([]byte("response"))
					switch tc.name {
					case "writer error":
						require.Equal(t, len("response"), n)
						require.EqualError(t, err, tc.failure)
					case "short write":
						require.Equal(t, 2, n)
						require.ErrorIs(t, err, io.ErrShortWrite)
					default:
						require.NoError(t, err)
					}
					cancelChild()
					require.ErrorIs(t, c.Request.Context().Err(), context.Canceled)
					if tc.parentCancel {
						cancelParent()
					}
					if tc.panic {
						panic("handler stopped")
					}
				})
				var writer http.ResponseWriter = httptest.NewRecorder()
				if tc.name == "writer error" {
					writer = fullWriteError{httptest.NewRecorder()}
				} else if tc.name == "short write" {
					writer = shortWriter{httptest.NewRecorder()}
				}
				run := func() {
					engine.ServeHTTP(writer, httptest.NewRequest(http.MethodPost, "/responses", nil).WithContext(parent))
				}
				if tc.panic {
					require.Panics(t, run)
				} else {
					run()
				}
				if async {
					page, err := store.List(t.Context(), false, "", 1, 20)
					require.NoError(t, err)
					require.Empty(t, page.Items, "recording stays open for detached execution")
					// HTTP completion has already snapshotted the real ingress
					// context. Its later cancellation must not alter that snapshot.
					cancelParent()
					releaseTask()
					releaseTask()
				}
				detail := lastDetail(t, store)
				require.Equal(t, tc.state, detail.ClientResponse.State)
				require.False(t, detail.HasError)
				if tc.state == StateComplete {
					require.Empty(t, detail.ClientResponse.Error)
					require.Equal(t, "normal", *detail.CaptureState)
				} else {
					require.Contains(t, detail.ClientResponse.Error, tc.failure)
					require.Equal(t, "incomplete", *detail.CaptureState)
				}
				wantBody := "response"
				if tc.name == "short write" {
					wantBody = "re"
				}
				assertBody(t, store, detail.ID, ClientResponse, 0, wantBody)
				if async {
					require.Equal(t, http.StatusAccepted, detail.Status)
				} else {
					require.Equal(t, http.StatusOK, detail.Status)
				}
			})
		}
	}
}

func TestBodyStorageFailureDoesNotStopForwarding(t *testing.T) {
	store, _ := openTestStore(t)
	bodyDir := filepath.Join(store.root, "bodies")
	require.NoError(t, os.Remove(bodyDir))
	require.NoError(t, os.WriteFile(bodyDir, nil, 0o600))
	engine := gin.New()
	engine.Use(store.Middleware(CaptureText | CaptureImage))
	engine.POST("/responses", func(c *gin.Context) {
		Start(c.Request.Context(), 1, "excel")
		_, err := c.Writer.WriteString("forwarded")
		require.NoError(t, err)
	})
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/responses", nil))
	require.Equal(t, "forwarded", response.Body.String())
	detail := lastDetail(t, store)
	require.Equal(t, StateUnavailable, detail.ClientResponse.State)
	require.EqualValues(t, 9, detail.ClientResponse.Size)
	require.Zero(t, detail.ClientResponse.StoredSize)
	require.NotEmpty(t, detail.ClientResponse.Error)
	require.False(t, detail.HasError)
	require.Equal(t, "incomplete", *detail.CaptureState)
	page, err := store.List(t.Context(), true, detail.RequestID, 1, 20)
	require.NoError(t, err)
	require.Empty(t, page.Items)
}

// closeCanceledBody models a transport read blocked until its active Close
// cancels it. Its channel barriers keep Close/read ordering deterministic.
type closeCanceledBody struct {
	first    []byte
	firstErr error
	started  chan struct{}
	closed   chan struct{}
	once     sync.Once
}

func (b *closeCanceledBody) Read(p []byte) (int, error) {
	if b.first != nil {
		n := copy(p, b.first)
		b.first = nil
		return n, b.firstErr
	}
	b.once.Do(func() { close(b.started) })
	<-b.closed
	return 0, context.Canceled
}

func (b *closeCanceledBody) Close() error {
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
	return nil
}

func TestCompletedResponseClosePreservesErrorPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name                                    string
		mark, originalCancel, cancelBeforeClose bool
		firstErr                                error
		length                                  int64
		state                                   string
	}{
		{name: "active close after terminal", mark: true, length: -1, state: StateEndedAfterTerminal},
		{name: "missing terminal", length: -1, state: StateInterrupted},
		{name: "original request canceled after terminal", mark: true, originalCancel: true, length: -1, state: StateInterrupted},
		{name: "attempt canceled before active close", mark: true, cancelBeforeClose: true, length: -1, state: StateInterrupted},
		{name: "same read bytes and cancellation", mark: true, firstErr: context.Canceled, length: -1, state: StateInterrupted},
		{name: "same read bytes and truncation", mark: true, firstErr: io.ErrUnexpectedEOF, length: -1, state: StateInterrupted},
		{name: "confirmed short body", mark: true, firstErr: io.EOF, length: 4096, state: StateInterrupted},
		{name: "actual complete EOF", mark: true, firstErr: io.EOF, length: -1, state: StateComplete},
		{name: "length observed without EOF", mark: true, length: int64(len("data: terminal\n\n")), state: StateEndedAfterTerminal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := openTestStore(t)
			engine := gin.New()
			engine.Use(store.Middleware(CaptureText | CaptureImage))
			original, cancel := context.WithCancel(t.Context())
			defer cancel()
			engine.POST("/responses", func(c *gin.Context) {
				ctx := c.Request.Context()
				Start(ctx, 1, "excel")
				SetClientRequest(ctx, nil, "application/json")
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.invalid", nil)
				require.NoError(t, err)
				body := &closeCanceledBody{first: []byte("data: terminal\n\n"), firstErr: tc.firstErr, started: make(chan struct{}), closed: make(chan struct{})}
				resp, err := CaptureHTTP(ctx, "initial", req, func() (*http.Response, error) {
					return &http.Response{StatusCode: 200, ContentLength: tc.length, Body: body}, nil
				})
				require.NoError(t, err)
				buffer := make([]byte, 128)
				n, readErr := resp.Body.Read(buffer)
				require.Equal(t, len("data: terminal\n\n"), n)
				require.Equal(t, tc.firstErr, readErr)
				var readDone chan error
				if tc.firstErr == nil {
					readDone = make(chan error, 1)
					go func() { _, err := resp.Body.Read(buffer); readDone <- err }()
					<-body.started
				}
				if tc.mark {
					MarkResponseCompleted(ctx, AttemptNumber(resp.Request.Context()))
				}
				if tc.originalCancel {
					cancel()
				}
				if tc.cancelBeforeClose {
					require.NoError(t, body.Close())
					require.ErrorIs(t, <-readDone, context.Canceled)
					readDone = nil
				}
				require.NoError(t, resp.Body.Close())
				if readDone != nil {
					require.ErrorIs(t, <-readDone, context.Canceled)
				}
				_, _ = c.Writer.WriteString("done")
			})
			engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses", nil).WithContext(original))
			detail := lastDetail(t, store)
			require.Equal(t, tc.state, detail.Attempts[0].Response.State)
			require.Equal(t, errors.Is(tc.firstErr, io.ErrUnexpectedEOF) || (tc.firstErr == io.EOF && tc.length > 0), detail.HasError)
			if tc.state != StateInterrupted {
				require.Empty(t, detail.Errors)
				require.Equal(t, "normal", *detail.CaptureState)
			} else {
				require.Equal(t, "incomplete", *detail.CaptureState)
			}
		})
	}
}

type orderedReadBody struct {
	firstStarted chan struct{}
	firstRelease chan struct{}
	calls        atomic.Int64
	firstData    []byte
	firstErr     error
}

func (b *orderedReadBody) Read(p []byte) (int, error) {
	if b.calls.Add(1) == 1 {
		close(b.firstStarted)
		<-b.firstRelease
		return copy(p, b.firstData), b.firstErr
	}
	return 0, io.EOF
}

func (b *orderedReadBody) Close() error { return nil }

func TestConcurrentResponseReadObservationPrecedesCloseWindow(t *testing.T) {
	for _, tc := range []struct {
		name     string
		eofFirst bool
	}{
		{"observed EOF wins over delayed canceled read", true},
		{"observed data and error survive recording lock contention", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := openTestStore(t)
			engine := gin.New()
			engine.Use(store.Middleware(CaptureText | CaptureImage))
			engine.POST("/responses", func(c *gin.Context) {
				ctx := c.Request.Context()
				Start(ctx, 1, "excel")
				SetClientRequest(ctx, nil, "application/json")
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.invalid", nil)
				require.NoError(t, err)
				body := &orderedReadBody{firstStarted: make(chan struct{}), firstRelease: make(chan struct{}), firstErr: context.Canceled}
				if !tc.eofFirst {
					body.firstData = []byte("terminal")
				}
				resp, err := CaptureHTTP(ctx, "initial", req, func() (*http.Response, error) {
					return &http.Response{StatusCode: 200, ContentLength: -1, Body: body}, nil
				})
				require.NoError(t, err)
				reader := resp.Body.(*readCapture)
				done := make(chan error, 1)
				go func() { _, err := reader.Read(make([]byte, 32)); done <- err }()
				<-body.firstStarted
				if tc.eofFirst {
					_, err := reader.Read(make([]byte, 32))
					require.ErrorIs(t, err, io.EOF)
					MarkResponseCompleted(ctx, 1)
					end := BeginResponseClose(ctx, 1)
					close(body.firstRelease)
					require.ErrorIs(t, <-done, context.Canceled)
					require.NoError(t, reader.Close())
					end()
				} else {
					r := fromContext(ctx)
					r.mu.Lock()
					close(body.firstRelease)
					deadline := time.Now().Add(5 * time.Second)
					for reader.closeEvents.Load() < 4 && time.Now().Before(deadline) {
						runtime.Gosched()
					}
					observed := reader.closeEvents.Load() >= 4
					// Install the same marked-close state while retaining r.mu so
					// the already-observed read cannot finalize before this boundary.
					reader.attempt.terminal = true
					reader.attempt.closing = true
					reader.closeActive = true
					reader.closeReadsUntil = reader.reads
					reader.closeEvents.Add(1)
					r.mu.Unlock()
					require.True(t, observed, "read result must be observed before opening the close window")
					require.ErrorIs(t, <-done, context.Canceled)
					require.NoError(t, reader.Close())
				}
			})
			engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses", nil))
			detail := lastDetail(t, store)
			if tc.eofFirst {
				require.Equal(t, StateComplete, detail.Attempts[0].Response.State)
				require.False(t, detail.HasError)
			} else {
				require.Equal(t, StateInterrupted, detail.Attempts[0].Response.State)
				require.Equal(t, int64(len("terminal")), detail.Attempts[0].Response.Size)
				require.False(t, detail.HasError)
				require.Len(t, detail.Errors, 1)
			}
		})
	}
}

func TestCompleteHTTPErrorResponseKeepsCaptureStateNormal(t *testing.T) {
	store, _ := openTestStore(t)
	engine := gin.New()
	engine.Use(store.Middleware(CaptureText | CaptureImage))
	engine.POST("/responses", func(c *gin.Context) {
		ctx := c.Request.Context()
		SetClientRequest(ctx, nil, "application/json")
		Start(ctx, 1, "excel")
		c.Data(http.StatusBadRequest, "application/json", []byte(`{"error":"invalid model"}`))
	})
	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses", nil))
	detail := lastDetail(t, store)
	require.False(t, detail.HasError)
	require.Equal(t, "normal", *detail.CaptureState)
	require.Empty(t, detail.Errors)
	require.Empty(t, detail.DiagnosticStages)
}

func TestTerminalAndObserverBindingsStayWithinConcurrentRequestsAndAttempts(t *testing.T) {
	store, _ := openTestStore(t)
	engine := gin.New()
	engine.Use(store.Middleware(CaptureText | CaptureImage))
	const requests = 8
	engine.POST("/responses", func(c *gin.Context) {
		ctx := c.Request.Context()
		Start(ctx, 1, "excel")
		SetClientRequest(ctx, nil, "application/json")
		var responses []*http.Response
		for i := 1; i <= 2; i++ {
			bound := 0
			callCtx := WithAttemptObserver(ctx, func(number int) { bound = number })
			req, err := http.NewRequestWithContext(callCtx, http.MethodPost, "http://example.invalid", nil)
			require.NoError(t, err)
			body := &closeCanceledBody{first: []byte("terminal"), started: make(chan struct{}), closed: make(chan struct{})}
			resp, err := CaptureHTTP(callCtx, "attempt", req, func() (*http.Response, error) {
				require.Equal(t, i, bound)
				return &http.Response{StatusCode: 200, ContentLength: -1, Body: body}, nil
			})
			require.NoError(t, err)
			responses = append(responses, resp)
			_, err = resp.Body.Read(make([]byte, 32))
			require.NoError(t, err)
		}
		// Marking an older attempt after a newer Begin must not affect that
		// newer attempt, even when each response carries its own context.
		MarkResponseCompleted(responses[0].Request.Context(), 1)
		for _, resp := range responses {
			require.NoError(t, resp.Body.Close())
		}
	})
	var group sync.WaitGroup
	for range requests {
		group.Add(1)
		go func() {
			defer group.Done()
			engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses", nil))
		}()
	}
	group.Wait()
	page, err := store.List(t.Context(), false, "", 1, 20)
	require.NoError(t, err)
	require.Len(t, page.Items, requests)
	for _, summary := range page.Items {
		detail, err := store.Detail(t.Context(), summary.ID)
		require.NoError(t, err)
		require.Len(t, detail.Attempts, 2)
		require.Equal(t, StateEndedAfterTerminal, detail.Attempts[0].Response.State)
		require.Equal(t, StateInterrupted, detail.Attempts[1].Response.State)
		require.False(t, detail.HasError)
	}
}

func TestNestedResponseCloseWindowDoesNotExtendToNewReads(t *testing.T) {
	store, _ := openTestStore(t)
	engine := gin.New()
	engine.Use(store.Middleware(CaptureText | CaptureImage))
	engine.POST("/responses", func(c *gin.Context) {
		ctx := c.Request.Context()
		Start(ctx, 1, "excel")
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.invalid", nil)
		require.NoError(t, err)
		body := &closeCanceledBody{started: make(chan struct{}), closed: make(chan struct{})}
		resp, err := CaptureHTTP(ctx, "initial", req, func() (*http.Response, error) {
			return &http.Response{StatusCode: 200, ContentLength: -1, Body: body}, nil
		})
		require.NoError(t, err)
		number := AttemptNumber(resp.Request.Context())
		MarkResponseCompleted(ctx, number)
		end := BeginResponseClose(ctx, number)
		nested := BeginResponseClose(ctx, number)
		nested()
		require.True(t, fromContext(ctx).attempts[0].responseReader.closeActive)
		// Cancellation can occur before inner Close, as it does for transport and
		// repair wrappers. Reads started in this same outer window are eligible.
		require.NoError(t, body.Close())
		_, err = resp.Body.Read(make([]byte, 8))
		require.ErrorIs(t, err, context.Canceled)
		require.NoError(t, resp.Body.Close())
		end()
		end()
		// Later Close and nested wrappers cannot reopen the window.
		BeginResponseClose(ctx, number)()
		_, err = resp.Body.Read(make([]byte, 8))
		require.ErrorIs(t, err, context.Canceled)
	})
	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses", nil))
	detail := lastDetail(t, store)
	require.Equal(t, StateInterrupted, detail.Attempts[0].Response.State)
	require.Len(t, detail.Errors, 1)
	require.Equal(t, "upstream_response_read", detail.Errors[0].Stage)
}

func TestBodyStorageFinalizationFailuresAreIndexed(t *testing.T) {
	for _, stage := range []string{"write", "sync_close"} {
		t.Run(stage, func(t *testing.T) {
			store, _ := openTestStore(t)
			engine := gin.New()
			engine.Use(store.Middleware(CaptureText | CaptureImage))
			engine.POST("/responses", func(c *gin.Context) {
				ctx := c.Request.Context()
				Start(ctx, 1, "excel")
				SetClientRequest(ctx, nil, "application/json")
				_, _ = c.Writer.WriteString("first")
				r := fromContext(ctx)
				r.mu.Lock()
				require.NoError(t, r.clientResponse.file.Close())
				r.mu.Unlock()
				if stage == "write" {
					_, _ = c.Writer.WriteString("second")
				}
			})
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/responses", nil))
			require.Equal(t, http.StatusOK, response.Code)
			detail := lastDetail(t, store)
			require.Equal(t, StateUnavailable, detail.ClientResponse.State)
			require.NotEmpty(t, detail.ClientResponse.Error)
			require.False(t, detail.HasError)
			require.Equal(t, "incomplete", *detail.CaptureState)
			page, err := store.List(t.Context(), true, "", 1, 20)
			require.NoError(t, err)
			require.Empty(t, page.Items)
		})
	}
}

func TestSummaryProjectsOneFinalSendAttemptAndCaptureState(t *testing.T) {
	for _, finalKind := range []string{"failed_send", "successful_retry", "incomplete_response"} {
		t.Run(finalKind, func(t *testing.T) {
			store, _ := openTestStore(t)
			engine := gin.New()
			engine.Use(store.Middleware(CaptureText | CaptureImage))
			engine.POST("/responses", func(c *gin.Context) {
				ctx := c.Request.Context()
				stream := false
				SetRequestMetadata(ctx, "client-model", &stream)
				stream = true // metadata is an immutable value snapshot.
				Start(ctx, 1, "excel")
				SetClientRequest(ctx, nil, "application/json")
				firstReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.invalid", strings.NewReader("first"))
				require.NoError(t, err)
				first, err := CaptureHTTP(ctx, "initial", firstReq, func() (*http.Response, error) {
					_, err := io.Copy(io.Discard, firstReq.Body)
					return &http.Response{StatusCode: 200, ContentLength: 5, Body: io.NopCloser(strings.NewReader("first"))}, err
				})
				require.NoError(t, err)
				_, err = io.Copy(io.Discard, first.Body)
				require.NoError(t, err)
				require.NoError(t, first.Body.Close())
				RecordError(ctx, Error{Attempt: 1, Stage: "tool_decode", Category: ErrorCategoryResponseParse, Err: errors.New("first failure")})
				RecordError(ctx, Error{Attempt: 1, Stage: "tool_decode", Category: ErrorCategoryResponseParse, Err: errors.New("second failure")})
				RecordError(ctx, Error{Attempt: 1, Stage: "repair", Err: errors.New("repair requested")})
				lastReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.invalid", nil)
				require.NoError(t, err)
				last, _ := CaptureHTTP(ctx, "repair", lastReq, func() (*http.Response, error) {
					if finalKind == "failed_send" {
						return nil, errors.New("last dial failed")
					}
					if finalKind == "incomplete_response" {
						return &http.Response{StatusCode: 201, ContentLength: 30, Body: io.NopCloser(strings.NewReader("partial"))}, nil
					}
					return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
				})
				if last != nil {
					_, _ = io.Copy(io.Discard, last.Body)
					_ = last.Body.Close()
				}
				_, _ = c.Writer.WriteString("ok")
			})
			engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses", nil))
			detail := lastDetail(t, store)
			require.Equal(t, "client-model", *detail.Model)
			require.False(t, *detail.Stream)
			require.Equal(t, int64(0), *detail.ClientRequestSize)
			require.Equal(t, int64(2), *detail.ClientResponseSize)
			require.Equal(t, []string{"tool_decode", "repair"}, detail.DiagnosticStages[:2])
			require.Equal(t, 2, detail.AttemptCount)
			require.True(t, detail.HasError)
			if finalKind == "failed_send" {
				require.Nil(t, detail.UpstreamStatus)
				require.Nil(t, detail.UpstreamRequestSize)
				require.Nil(t, detail.UpstreamResponseSize)
				require.Equal(t, "diagnostic", *detail.CaptureState)
			} else if finalKind == "successful_retry" {
				require.Equal(t, 204, *detail.UpstreamStatus)
				require.Equal(t, int64(0), *detail.UpstreamRequestSize)
				require.Equal(t, int64(0), *detail.UpstreamResponseSize)
				require.Equal(t, "diagnostic", *detail.CaptureState)
			} else {
				require.Equal(t, 201, *detail.UpstreamStatus)
				require.Equal(t, int64(7), *detail.UpstreamResponseSize)
				require.Equal(t, "incomplete", *detail.CaptureState)
			}
			page, err := store.List(t.Context(), false, "", 1, 20)
			require.NoError(t, err)
			require.Equal(t, detail.Summary, page.Items[0])
		})
	}
}

func TestAttemptObserverRunsBeforeSendOutsideRecordingLock(t *testing.T) {
	store, _ := openTestStore(t)
	engine := gin.New()
	engine.Use(store.Middleware(CaptureText | CaptureImage))
	engine.POST("/responses", func(c *gin.Context) {
		ctx := c.Request.Context()
		Start(ctx, 1, "excel")
		var numbers []int
		for i := 1; i <= 2; i++ {
			bound := 0
			observed := WithAttemptObserver(ctx, func(number int) {
				require.True(t, Active(ctx), "observer can reenter recording APIs")
				bound = number
				numbers = append(numbers, number)
			})
			req, err := http.NewRequestWithContext(observed, http.MethodPost, "http://example.invalid", nil)
			require.NoError(t, err)
			failure := errors.New("transport failure")
			resp, err := CaptureHTTP(observed, "repair", req.Clone(observed), func() (*http.Response, error) {
				require.Equal(t, i, bound)
				return nil, failure
			})
			require.Nil(t, resp)
			require.Same(t, failure, err)
		}
		require.Equal(t, []int{1, 2}, numbers)
	})
	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses", nil))
	require.Len(t, lastDetail(t, store).Attempts, 2)
}

func TestAttemptObserverStartsWithZeroAndPreservesSendContext(t *testing.T) {
	store, _ := openTestStore(t)
	engine := gin.New()
	engine.Use(store.Middleware(CaptureText | CaptureImage))
	engine.POST("/responses", func(c *gin.Context) {
		ctx := c.Request.Context()
		Start(ctx, 1, "excel")
		previous, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.invalid", nil)
		require.NoError(t, err)
		CaptureHTTP(ctx, "initial", previous, func() (*http.Response, error) {
			return nil, errors.New("previous send failed")
		})
		previousCtx := previous.Context()
		require.Equal(t, 1, AttemptNumber(previousCtx))
		pending := WithPendingTool(previousCtx, Tool{Prompt: "new send tools"})
		observerCalled := false
		observed := WithAttemptObserver(pending, func(number int) {
			observerCalled = true
			require.Equal(t, 2, number)
		})
		require.Equal(t, 0, AttemptNumber(observed))
		require.Equal(t, 1, AttemptNumber(previousCtx))
		require.Equal(t, fromContext(previousCtx), fromContext(observed))
		RecordError(observed, Error{Stage: "repair_send", Err: context.DeadlineExceeded})
		require.False(t, observerCalled, "a send that has not begun has no attempt")
		next, err := http.NewRequestWithContext(observed, http.MethodPost, "http://example.invalid", nil)
		require.NoError(t, err)
		CaptureHTTP(observed, "repair", next, func() (*http.Response, error) {
			require.Equal(t, 2, AttemptNumber(next.Context()))
			return nil, errors.New("new send failed")
		})
		require.True(t, observerCalled)
	})
	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/responses", nil))
	detail := lastDetail(t, store)
	require.Len(t, detail.Errors, 3)
	require.Zero(t, detail.Errors[1].Attempt)
	require.Equal(t, "repair_send", detail.Errors[1].Stage)
	require.Equal(t, 2, detail.Errors[2].Attempt)
	require.Len(t, detail.Tools, 1)
	require.Contains(t, string(detail.Tools[0]), `"attempt":2`)
	require.Contains(t, string(detail.Tools[0]), `"prompt":"new send tools"`)
}

func TestSSEPreludeOverflowReportsMissingBytes(t *testing.T) {
	store, _ := openTestStore(t)
	engine := gin.New()
	engine.Use(store.Middleware(CaptureText | CaptureImage))
	prelude := ": " + strings.Repeat("a", maxSSEPrelude) + "\n\n"
	const event = "data: done\n\n"
	engine.POST("/responses", func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.WriteString(prelude)
		Start(c.Request.Context(), 1, "excel")
		_, _ = c.Writer.WriteString(event)
	})
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/responses", nil))
	require.Equal(t, prelude+event, response.Body.String())
	detail := lastDetail(t, store)
	meta := assertBody(t, store, detail.ID, ClientResponse, 0, prelude[:maxSSEPrelude]+event)
	require.Equal(t, StateUnavailable, meta.State)
	require.EqualValues(t, len(prelude)+len(event), meta.Size)
	require.Contains(t, meta.Error, "4 response bytes")
}
