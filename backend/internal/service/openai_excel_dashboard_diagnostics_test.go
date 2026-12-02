package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func excelDashboardTestDetail(t *testing.T, handle func(*gin.Context)) (exceldashboard.Detail, *httptest.ResponseRecorder) {
	t.Helper()
	store, err := exceldashboard.Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	router := gin.New()
	router.POST("/v1/responses", store.Middleware(exceldashboard.CaptureText), func(c *gin.Context) {
		exceldashboard.Start(c.Request.Context(), 1, "Excel")
		handle(c)
	})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
	page, err := store.List(context.Background(), false, "", 1, 10)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	detail, err := store.Detail(context.Background(), page.Items[0].ID)
	require.NoError(t, err)
	return detail, response
}

// Serialize closing with the active HTTP read, as the production transport does.
// The HTTP server keeps its response open until this attempt is canceled.
type excelDashboardHTTPBody struct {
	io.ReadCloser
	cancel context.CancelFunc
	mu     sync.Mutex
	once   sync.Once
	closed atomic.Bool
}

func (b *excelDashboardHTTPBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed.Load() {
		return 0, http.ErrBodyReadAfterClose
	}
	return b.ReadCloser.Read(p)
}

func (b *excelDashboardHTTPBody) Close() error {
	var err error
	b.once.Do(func() {
		b.closed.Store(true)
		b.cancel()
		b.mu.Lock()
		defer b.mu.Unlock()
		err = b.ReadCloser.Close()
	})
	return err
}

func TestExcelDashboardHTTPCompletionWithoutEOF(t *testing.T) {
	for _, hidden := range []bool{false, true} {
		t.Run(map[bool]string{false: "stream", true: "hidden_repair_round"}[hidden], func(t *testing.T) {
			wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
			serverEnded := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(serverEnded)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, wire)
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))
			defer upstream.Close()
			detail, output := excelDashboardTestDetail(t, func(c *gin.Context) {
				request := func(parent context.Context, _ []byte) (io.ReadCloser, error) {
					ctx, cancel := context.WithCancel(parent)
					req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstream.URL, nil)
					if err != nil {
						cancel()
						return nil, err
					}
					response, err := exceldashboard.CaptureHTTP(ctx, "repair", req, func() (*http.Response, error) {
						return upstream.Client().Do(req)
					})
					if err != nil {
						cancel()
						return nil, err
					}
					// The transport owns the outer cancellation wrapper, with the
					// capture inside it. Close cancels before the captured Close.
					body := &excelDashboardHTTPBody{ReadCloser: response.Body, cancel: cancel}
					return excelDashboardResponseBody(response, body), nil
				}
				if hidden {
					source, err := excelRequestProtocolRepair(c.Request.Context(), request, nil, time.Minute)
					require.NoError(t, err)
					round, err := excelReadHiddenRound(c.Request.Context(), source, excelHiddenReadOptions{})
					require.NoError(t, err)
					require.True(t, round.validated)
					require.Equal(t, "response.completed", round.Terminal)
				} else {
					source, err := request(c.Request.Context(), nil)
					require.NoError(t, err)
					body := newExcelStreamBodyWithOptions(c.Request.Context(), source, nil, "", time.Minute, false, excelToolOptions{})
					wire, err := io.ReadAll(body)
					require.NoError(t, err)
					require.NoError(t, body.Close())
					_, _ = c.Writer.Write(wire)
					terminal, _, _, err := body.state.snapshot()
					require.NoError(t, err)
					require.Equal(t, "response.completed", terminal)
				}
				select {
				case <-serverEnded:
				case <-time.After(5 * time.Second):
					t.Fatal("terminal response did not close the HTTP source")
				}
			})
			require.Equal(t, http.StatusOK, output.Code)
			require.Len(t, detail.Attempts, 1)
			require.Equal(t, "ended_after_terminal", detail.Attempts[0].Response.State)
			require.False(t, detail.Summary.HasError, "%+v", detail.Errors)
			require.Empty(t, detail.Errors)
		})
	}
}

type excelDashboardTerminalReadError struct {
	*strings.Reader
	err error
}

func (r *excelDashboardTerminalReadError) Read(p []byte) (int, error) {
	n, _ := r.Reader.Read(p)
	return n, r.err
}

func TestExcelDashboardCompletionPreservesObservedReadError(t *testing.T) {
	for _, hidden := range []bool{false, true} {
		for _, readErr := range []error{io.ErrUnexpectedEOF, context.Canceled, errors.Join(context.Canceled, io.ErrUnexpectedEOF)} {
			t.Run(fmt.Sprintf("hidden=%t/%v", hidden, readErr), func(t *testing.T) {
				wire := excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{})})
				detail, _ := excelDashboardTestDetail(t, func(c *gin.Context) {
					req := httptest.NewRequest(http.MethodPost, "http://upstream.test/responses", nil).WithContext(c.Request.Context())
					response, err := exceldashboard.CaptureHTTP(c.Request.Context(), "initial", req, func() (*http.Response, error) {
						return &http.Response{StatusCode: 200, ContentLength: -1, Header: http.Header{}, Body: io.NopCloser(&excelDashboardTerminalReadError{Reader: strings.NewReader(wire), err: readErr})}, nil
					})
					require.NoError(t, err)
					source := excelDashboardResponseBody(response, response.Body)
					if hidden {
						round, err := excelReadHiddenRound(c.Request.Context(), source, excelHiddenReadOptions{})
						require.NoError(t, err)
						require.True(t, round.validated)
					} else {
						body := newExcelStreamBodyWithOptions(c.Request.Context(), source, nil, "", time.Minute, false, excelToolOptions{})
						_, err := io.Copy(io.Discard, body)
						require.NoError(t, err)
						require.NoError(t, body.Close())
					}
				})
				require.Equal(t, readErr != context.Canceled, detail.HasError)
				require.Equal(t, exceldashboard.StateInterrupted, detail.Attempts[0].Response.State)
				found := false
				for _, issue := range detail.Errors {
					if issue.Stage == "upstream_response_read" {
						found = true
						require.Equal(t, 1, issue.Attempt)
						require.Contains(t, issue.Message, readErr.Error())
					}
				}
				require.True(t, found)
			})
		}
	}
}

func TestExcelDashboardRejectsUnvalidatedCompletion(t *testing.T) {
	for _, hidden := range []bool{false, true} {
		for _, terminal := range []string{"response.failed", "response.incomplete", "response.cancelled", "completed_without_usage", "completed_status_mismatch", "completed_string_only", "missing_terminal"} {
			t.Run(fmt.Sprintf("hidden=%t/%s", hidden, terminal), func(t *testing.T) {
				response := excelCompletedResponse([]any{})
				typ := terminal
				switch terminal {
				case "completed_without_usage":
					typ = "response.completed"
					delete(response, "usage")
				case "completed_status_mismatch":
					typ, response["status"] = "response.completed", "failed"
				default:
					response["status"] = strings.TrimPrefix(terminal, "response.")
				}
				wire := excelFrame(t, map[string]any{"type": typ, "response": response})
				if terminal == "completed_string_only" {
					wire = ": response.completed\n\n"
				} else if terminal == "missing_terminal" {
					wire = ""
				}
				detail, _ := excelDashboardTestDetail(t, func(c *gin.Context) {
					req := httptest.NewRequest(http.MethodPost, "http://upstream.test/responses", nil).WithContext(c.Request.Context())
					response, err := exceldashboard.CaptureHTTP(c.Request.Context(), "initial", req, func() (*http.Response, error) {
						return &http.Response{StatusCode: 200, ContentLength: int64(len(wire) + 1), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
					})
					require.NoError(t, err)
					source := excelDashboardResponseBody(response, response.Body)
					if hidden {
						_, err := excelReadHiddenRound(c.Request.Context(), source, excelHiddenReadOptions{})
						require.Error(t, err)
					} else {
						body := newExcelStreamBodyWithOptions(c.Request.Context(), source, nil, "", time.Minute, false, excelToolOptions{})
						_, _ = io.Copy(io.Discard, body)
						require.NoError(t, body.Close())
						_, _, _, err := body.state.snapshot()
						require.Error(t, err)
					}
				})
				require.True(t, detail.HasError)
				require.NotEqual(t, "ended_after_terminal", detail.Attempts[0].Response.State)
			})
		}
	}
}

func TestExcelDashboardToolCatalogSnapshot(t *testing.T) {
	excelDashboardTestDetail(t, func(c *gin.Context) {
		raw := map[string]any{"tools": []any{map[string]any{"type": "function", "name": "script", "parameters": map[string]any{"type": "object", "properties": map[string]any{"code": map[string]any{"type": "string"}, "description": map[string]any{"type": "string"}}}}}}
		prepared, err := prepareExcelTools(raw, ExcelToolProtocolJSONRaw)
		require.NoError(t, err)
		prepared.jsonRawBindings = excelJSONRawBindings(prepared.tools, excelPreparedJSONRawFields(prepared))
		before := excelJSON(t, prepared.tools)
		prompt := excelDashboardToolPrompt(c.Request.Context(), prepared, "catalog fragment", "reminder fragment")
		require.Equal(t, before, excelJSON(t, prepared.tools))
		snapshot := excelJSON(t, prompt)
		prepared.tools[0].(map[string]any)["name"] = "changed"
		binding := prepared.jsonRawBindings["script"]
		if binding.CodeField != nil {
			*binding.CodeField = "changed"
		}
		if len(binding.MetadataFields) > 0 {
			binding.MetadataFields[0] = "changed"
		}
		require.Equal(t, snapshot, excelJSON(t, prompt))
		require.Equal(t, "catalog fragment\n\nreminder fragment", prompt.Prompt)
	})
}

func TestExcelDashboardRepairSendBeforeAttempt(t *testing.T) {
	detail, _ := excelDashboardTestDetail(t, func(c *gin.Context) {
		prepared, body := excelRepairTestPrepared(t)
		original := excelRepairTestRound(t, []any{excelRepairTestCall(t, "original", "same operation", false)}, excelRepairTestUsage(2, 1))
		_, _, _, validation := prepareExcelOutput(original.Output, prepared.catalog, prepared.options)
		req := httptest.NewRequest(http.MethodPost, "http://upstream.test/initial", nil).WithContext(c.Request.Context())
		_, err := exceldashboard.CaptureHTTP(c.Request.Context(), "initial", req, func() (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: http.NoBody}, nil
		})
		require.NoError(t, err)
		prepared.options.dashboard = excelDashboardObserve(req.Context())
		finished := make(chan struct{})
		_, err = excelRepairProtocol(req.Context(), original, validation, excelProtocolRepairConfig{
			PreparedBody: body, Catalog: prepared.catalog, Options: prepared.options,
			ReadOptions: excelHiddenReadOptions{HeaderTimeout: time.Millisecond},
			Request: func(ctx context.Context, _ []byte) (io.ReadCloser, error) {
				defer close(finished)
				<-ctx.Done()
				return nil, ctx.Err()
			},
		})
		require.ErrorContains(t, err, "protocol_repair_request")
		<-finished
	})
	require.Len(t, detail.Attempts, 1)
	found := false
	for _, issue := range detail.Errors {
		if issue.Stage == "repair_send" {
			found = true
			require.Zero(t, issue.Attempt)
		}
	}
	require.True(t, found)
}

func TestExcelDashboardRepairAttemptConcurrentIsolation(t *testing.T) {
	expected := map[string]int{}
	detail, _ := excelDashboardTestDetail(t, func(c *gin.Context) {
		ctx := c.Request.Context()
		type job struct {
			name       string
			cfg        excelProtocolRepairConfig
			original   *excelHiddenRound
			validation error
		}
		type started struct {
			name   string
			number int
		}
		began, release, results := make(chan started, 2), make(chan struct{}), make(chan error, 2)
		var jobs []job
		for _, name := range []string{"alpha", "beta"} {
			prepared, body := excelRepairTestPrepared(t)
			original := excelRepairTestRound(t, []any{excelRepairTestCall(t, name, "same operation", false)}, excelRepairTestUsage(2, 1))
			_, _, _, validation := prepareExcelOutput(original.Output, prepared.catalog, prepared.options)
			require.Error(t, validation)
			req := httptest.NewRequest(http.MethodPost, "http://upstream.test/initial", nil).WithContext(ctx)
			_, err := exceldashboard.CaptureHTTP(ctx, "initial", req, func() (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: http.NoBody}, nil
			})
			require.NoError(t, err)
			prepared.options.dashboard = excelDashboardObserve(req.Context())
			cfg := excelProtocolRepairConfig{PreparedBody: body, Catalog: prepared.catalog, Options: prepared.options}
			cfg.Request = func(sendCtx context.Context, body []byte) (io.ReadCloser, error) {
				req, err := http.NewRequestWithContext(sendCtx, http.MethodPost, "http://upstream.test/repair/"+name, strings.NewReader(string(body)))
				if err != nil {
					return nil, err
				}
				_, err = exceldashboard.CaptureHTTP(sendCtx, "repair", req, func() (*http.Response, error) {
					_, _ = io.Copy(io.Discard, req.Body)
					began <- started{name, exceldashboard.AttemptNumber(req.Context())}
					<-release
					return nil, fmt.Errorf("concurrent repair %s failed", name)
				})
				return nil, err
			}
			jobs = append(jobs, job{name, cfg, original, validation})
		}
		for _, job := range jobs {
			go func() {
				_, err := excelRepairProtocol(ctx, job.original, job.validation, job.cfg)
				results <- err
			}()
		}
		for range jobs {
			value := <-began
			expected[value.name] = value.number
		}
		close(release)
		for range jobs {
			require.ErrorContains(t, <-results, "protocol_repair_request")
		}
	})
	require.NotEqual(t, expected["alpha"], expected["beta"])
	found := 0
	for _, issue := range detail.Errors {
		if issue.Stage != "repair_send" {
			continue
		}
		found++
		for name, number := range expected {
			if strings.Contains(issue.Message, name) {
				require.Equal(t, number, issue.Attempt)
				require.Greater(t, number, 2)
			}
		}
	}
	require.Equal(t, 2, found)
}

type excelDashboardCanceledLike struct{}

func (excelDashboardCanceledLike) Error() string        { return "canceled-like unknown leaf" }
func (excelDashboardCanceledLike) Is(target error) bool { return target == context.Canceled }

type excelDashboardErrorCycle struct{}

func (e *excelDashboardErrorCycle) Error() string { return "cyclic wrapper" }
func (e *excelDashboardErrorCycle) Unwrap() error { return e }

func TestExcelDashboardOnlyCanceled(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"sentinel", context.Canceled, true},
		{"wrapped", fmt.Errorf("settlement: %w", context.Canceled), true},
		{"safe_error", excelSafeError(fmt.Errorf("settlement: %w", context.Canceled)), true},
		{"joined_cancels", errors.Join(context.Canceled, fmt.Errorf("wrapped: %w", context.Canceled)), true},
		{"mixed_read_error", errors.Join(context.Canceled, io.ErrUnexpectedEOF), false},
		{"mixed_deadline", errors.Join(context.Canceled, context.DeadlineExceeded), false},
		{"deadline", context.DeadlineExceeded, false},
		{"same_text", errors.New("context canceled"), false},
		{"custom_is", excelDashboardCanceledLike{}, false},
		{"cycle", &excelDashboardErrorCycle{}, false},
	} {
		t.Run(test.name, func(t *testing.T) { require.Equal(t, test.want, excelDashboardOnlyCanceled(test.err)) })
	}
}

type excelDashboardFaultWriter struct {
	*httptest.ResponseRecorder
	fault  string
	cancel context.CancelFunc
}

func (w *excelDashboardFaultWriter) FlushError() error {
	if w.fault == "flush" || w.fault == "flush_cancel" {
		if w.fault == "flush_cancel" {
			w.cancel()
		}
		return io.ErrClosedPipe
	}
	w.ResponseRecorder.Flush()
	return nil
}

func (w *excelDashboardFaultWriter) Flush() { _ = w.FlushError() }

func (w *excelDashboardFaultWriter) Write(p []byte) (int, error) {
	switch w.fault {
	case "error":
		return 0, io.ErrClosedPipe
	case "short":
		n := len(p) / 2
		_, _ = w.ResponseRecorder.Write(p[:n])
		return n, nil
	default:
		return w.ResponseRecorder.Write(p)
	}
}

func TestExcelDashboardClientCompletionCounterexamples(t *testing.T) {
	for _, mode := range []string{"complete", "safe_cancel", "eof_no_blank", "rewritten_multiline", "failed", "incomplete", "cancelled", "status_mismatch", "write_error", "short_write", "flush_error", "flush_cancel", "unknown_flush", "prior_cancel", "prior_diagnostic", "mixed_join", "deadline_join", "later_write_error"} {
		t.Run(mode, func(t *testing.T) {
			store, err := exceldashboard.Open(t.TempDir())
			require.NoError(t, err)
			defer store.Close()
			response := excelCompletedResponse([]any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": strings.Repeat("completed payload ", 500)}}}})
			terminal := "response.completed"
			if mode == "failed" || mode == "incomplete" || mode == "cancelled" {
				terminal, response["status"] = "response."+mode, mode
			}
			if mode == "status_mismatch" {
				response["status"] = "failed"
			}
			wire := excelFrame(t, map[string]any{"type": terminal, "response": response})
			if mode == "eof_no_blank" {
				wire = strings.TrimSuffix(wire, "\n\n")
			} else if mode == "rewritten_multiline" {
				wire = "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":3,\"output_tokens\":2},\ndata: \"output\":" + string(excelJSON(t, response["output"])) + "}}\n\n"
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			writer := &excelDashboardFaultWriter{ResponseRecorder: httptest.NewRecorder(), cancel: cancel}
			if mode == "flush_error" {
				writer.fault = "flush"
			} else if mode == "flush_cancel" {
				writer.fault = "flush_cancel"
			} else if mode == "write_error" {
				writer.fault = "error"
			} else if mode == "short_write" {
				writer.fault = "short"
			}
			wantCompleted := mode == "complete" || mode == "safe_cancel" || mode == "prior_diagnostic" || mode == "mixed_join" || mode == "deadline_join"
			router := gin.New()
			router.POST("/v1/responses", store.Middleware(exceldashboard.CaptureText), func(c *gin.Context) {
				recordCtx := c.Request.Context()
				exceldashboard.Start(recordCtx, 1, "Excel")
				if mode == "prior_cancel" {
					cancel()
				} else if mode == "prior_diagnostic" {
					recordExcelDashboardError(recordCtx, "prior_failure", fmt.Errorf("prior: %w", context.Canceled))
				}
				gateway := &OpenAIGatewayService{}
				_, _ = gateway.handleStreamingResponse(recordCtx, &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}, c, &Account{ID: 91, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, time.Now(), "gpt-5.6-sol", "gpt-5.6-sol")
				if mode == "later_write_error" {
					require.True(t, exceldashboard.ClientResponseCompleted(recordCtx))
					writer.fault = "error"
					_, _ = c.Writer.Write([]byte("tail"))
				}
				require.Equal(t, wantCompleted, exceldashboard.ClientResponseCompleted(recordCtx))
				cancel()
				var returned error = context.Canceled
				if mode == "mixed_join" {
					returned = errors.Join(context.Canceled, io.ErrUnexpectedEOF)
				} else if mode == "deadline_join" {
					returned = errors.Join(context.Canceled, context.DeadlineExceeded)
				} else if mode == "safe_cancel" {
					returned = excelSafeError(returned)
				}
				excelDashboardRecordForwardError(recordCtx, returned)
			})
			var target http.ResponseWriter = writer
			if mode == "unknown_flush" {
				target = writer.ResponseRecorder
			}
			router.ServeHTTP(target, httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx))
			page, err := store.List(t.Context(), false, "", 1, 10)
			require.NoError(t, err)
			require.Len(t, page.Items, 1)
			detail, err := store.Detail(t.Context(), page.Items[0].ID)
			require.NoError(t, err)
			wantState := exceldashboard.StateInterrupted
			if wantCompleted {
				wantState = exceldashboard.StateComplete
			} else if mode == "write_error" || mode == "short_write" || mode == "later_write_error" {
				wantState = exceldashboard.StateShortWrite
			}
			require.Equal(t, wantState, detail.ClientResponse.State)
			var forwardIssues, priorIssues int
			for _, issue := range detail.Errors {
				if issue.Stage == "responses_forward" {
					forwardIssues++
				}
				if issue.Stage == "prior_failure" {
					priorIssues++
				}
			}
			if !wantCompleted || mode == "mixed_join" || mode == "deadline_join" {
				require.Equal(t, 1, forwardIssues)
			} else {
				require.Zero(t, forwardIssues)
			}
			if mode == "prior_diagnostic" {
				require.Equal(t, 1, priorIssues)
			}
			require.Equal(t, mode == "failed" || mode == "incomplete" || mode == "cancelled", detail.HasError, "%+v", detail.Errors)
		})
	}
}

func TestExcelDashboardFlushFailurePreservesBusinessResult(t *testing.T) {
	var original *OpenAIForwardResult
	var originalBody string
	for _, enabled := range []bool{false, true} {
		response := excelCompletedResponse([]any{map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "accepted payload"}}}})
		response["created_at"] = 1700000000
		wire := excelFrame(t, map[string]any{"type": "response.completed", "response": response})
		transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
			_, _ = io.Copy(io.Discard, req.Body)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, ContentLength: int64(len(wire)), Body: io.NopCloser(strings.NewReader(wire))}, nil
		}}
		gateway := excelPublicTestService(t, transport)
		store, err := exceldashboard.Open(t.TempDir())
		require.NoError(t, err)
		defer store.Close()
		router := gin.New()
		var result *OpenAIForwardResult
		handle := func(c *gin.Context) {
			var forwardErr error
			result, forwardErr = gateway.forwardExcelResponses(c.Request.Context(), c, excelTestAccount(), excelJSON(t, excelRepairIngressRequest("responses", true)), "responses", "")
			require.NoError(t, forwardErr, "flush observation preserves the existing business return")
		}
		if enabled {
			router.POST("/v1/responses", store.Middleware(exceldashboard.CaptureText), handle)
		} else {
			router.POST("/v1/responses", handle)
		}
		writer := &excelDashboardFaultWriter{ResponseRecorder: httptest.NewRecorder(), fault: "flush"}
		router.ServeHTTP(writer, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
		require.NotNil(t, result)
		require.True(t, result.StreamCompleted)
		if !enabled {
			original, originalBody = result, writer.Body.String()
			continue
		}
		require.Equal(t, originalBody, writer.Body.String())
		require.Equal(t, original.Usage, result.Usage)
		require.Equal(t, original.HasExcelBillableUsage(), result.HasExcelBillableUsage())
		require.Equal(t, original.SucceededForScheduling(), result.SucceededForScheduling())
		page, err := store.List(t.Context(), false, "", 1, 10)
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		detail, err := store.Detail(t.Context(), page.Items[0].ID)
		require.NoError(t, err)
		require.Equal(t, exceldashboard.StateInterrupted, detail.ClientResponse.State)
		require.Contains(t, detail.ClientResponse.Error, io.ErrClosedPipe.Error())
		require.False(t, detail.HasError)
		require.Zero(t, detail.ErrorCount)
	}
}

func TestExcelDashboardSchemaEvidence(t *testing.T) {
	schema := map[string]any{"type": "object", "properties": map[string]any{
		"count":  map[string]any{"type": "integer"},
		"nested": map[string]any{"type": "object", "properties": map[string]any{"key/name": map[string]any{"type": "boolean"}}},
	}}
	const arguments = `{ "count": "PRIVATE_COUNT", "nested": { "key/name": 3 } }`
	detail, public := excelDashboardTestDetail(t, func(c *gin.Context) {
		ctx := c.Request.Context()
		compiled, err := prepareExcelToolsObserved(map[string]any{"tools": []any{
			map[string]any{"name": "lookup", "type": "function", "parameters": schema},
		}}, excelDashboardObserve(ctx), ExcelToolProtocolJSON)
		require.NoError(t, err)
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://upstream.test/responses", nil)
		require.NoError(t, err)
		attempt := exceldashboard.BeginAttempt(ctx, "initial", request)
		require.NotNil(t, attempt)
		opts := compiled.options
		opts.dashboard = excelDashboardObserve(request.Context()).responseParse()
		native := map[string]any{"type": "function_call", "id": "fc_test", "call_id": "call_test", "name": "lookup", "status": "completed", "arguments": arguments}
		_, _, err = decodeExcelToolBatch(native, compiled.catalog, opts)
		require.EqualError(t, err, excelToolError("schema_mismatch").Error())
		c.String(http.StatusBadGateway, "%s", err)
	})
	require.NotContains(t, public.Body.String(), "PRIVATE_COUNT")
	require.True(t, detail.HasError)
	fields := map[string]exceldashboard.Diagnostic{}
	for _, issue := range detail.Errors {
		switch issue.Stage {
		case "schema_validate":
			require.Equal(t, exceldashboard.ErrorCategoryResponseParse, issue.Category)
			require.Equal(t, 1, issue.Attempt)
			require.Equal(t, "call_test", issue.CallID)
			require.JSONEq(t, string(excelJSON(t, schema)), string(issue.Schema))
			require.JSONEq(t, arguments, string(issue.Input))
		case "schema_validate_field":
			require.Equal(t, "call_test", issue.CallID)
			require.Empty(t, issue.Input)
			require.Empty(t, issue.Schema)
			fields[issue.Path] = issue
		}
	}
	require.Len(t, fields, 2)
	require.Equal(t, `["integer"]`, string(fields["/count"].Expected))
	require.Equal(t, `"PRIVATE_COUNT"`, string(fields["/count"].Actual))
	require.Equal(t, `["boolean"]`, string(fields["/nested/key~1name"].Expected))
	require.Equal(t, `3`, string(fields["/nested/key~1name"].Actual))
	require.Len(t, detail.Tools, 1)
	var call exceldashboard.Tool
	require.NoError(t, json.Unmarshal(detail.Tools[0], &call))
	require.Equal(t, arguments, call.Raw)
	require.Equal(t, arguments, call.Arguments)
}

func TestExcelDashboardPreservesSchemaCompilerError(t *testing.T) {
	const invalidSchema = `{"type":"private_invalid_type"}`
	detail, public := excelDashboardTestDetail(t, func(c *gin.Context) {
		_, err := prepareExcelToolsObserved(map[string]any{"tools": []any{map[string]any{
			"type": "function", "name": "lookup", "parameters": map[string]any{"type": "private_invalid_type"},
		}}}, excelDashboardObserve(c.Request.Context()))
		require.EqualError(t, err, excelToolError("schema_invalid").Error())
		c.String(http.StatusBadRequest, "%s", err)
	})
	require.NotContains(t, public.Body.String(), "private_invalid_type")
	require.Empty(t, detail.Attempts)
	require.Empty(t, detail.Tools)
	require.NotEmpty(t, detail.Errors)
	first := detail.Errors[0]
	require.Equal(t, "schema_compile", first.Stage)
	require.False(t, detail.HasError)
	require.Zero(t, detail.ErrorCount)
	require.Equal(t, exceldashboard.ErrorCategoryUnknown, first.Category)
	require.Equal(t, "lookup", first.ToolName)
	require.Contains(t, first.Message, "metaschema")
	require.JSONEq(t, invalidSchema, string(first.Schema))
	require.True(t, func() bool {
		for _, issue := range detail.Errors {
			if issue.Path == "/type" && string(issue.Actual) == `"private_invalid_type"` {
				return true
			}
		}
		return false
	}(), "missing original compiler field evidence")
}

func TestExcelDashboardRetainsLocalInputFailure(t *testing.T) {
	transport := &excelTestHTTP{}
	gateway := excelPublicTestService(t, transport)
	detail, public := excelDashboardTestDetail(t, func(c *gin.Context) {
		body := []byte(`{"model":"gpt-5.6-sol","input":123}`)
		_, err := gateway.forwardExcelResponses(c.Request.Context(), c, excelTestAccount(), body, "responses", "")
		require.EqualError(t, err, "Excel input must be a string or array")
	})
	require.Zero(t, transport.calls)
	require.Equal(t, http.StatusBadRequest, public.Code)
	require.Contains(t, public.Body.String(), "Invalid request.")
	require.NotContains(t, public.Body.String(), "Excel input must be a string or array")
	require.Empty(t, detail.Attempts)
	require.Len(t, detail.Errors, 1)
	require.Equal(t, "responses_forward", detail.Errors[0].Stage)
	require.Equal(t, "Excel input must be a string or array", detail.Errors[0].Message)
	require.False(t, detail.HasError)
	require.Zero(t, detail.ErrorCount)
}

func TestExcelDashboardRetainsLocalModelFailure(t *testing.T) {
	transport := &excelTestHTTP{}
	gateway := excelPublicTestService(t, transport)
	const privateError = `Excel model "dashboard-private-model" is not enabled for this account`
	detail, public := excelDashboardTestDetail(t, func(c *gin.Context) {
		body := []byte(`{"model":"dashboard-private-model","input":"hello"}`)
		account := excelTestAccount()
		_, err := gateway.forwardExcelResponses(c.Request.Context(), c, account, body, "responses", "")
		require.EqualError(t, err, privateError)
	})
	require.Zero(t, transport.calls)
	require.Equal(t, http.StatusBadRequest, public.Code)
	require.Contains(t, public.Body.String(), "Invalid request.")
	require.NotContains(t, public.Body.String(), privateError)
	require.Empty(t, detail.Attempts)
	require.Len(t, detail.Errors, 1)
	require.Equal(t, "responses_forward", detail.Errors[0].Stage)
	require.Equal(t, privateError, detail.Errors[0].Message)
	require.False(t, detail.HasError)
	require.Zero(t, detail.ErrorCount)
}

func TestExcelDashboardRepairHistoryRemainsRequestDiagnostic(t *testing.T) {
	detail, _ := excelDashboardTestDetail(t, func(c *gin.Context) {
		prepared, _ := excelRepairTestPrepared(t)
		prepared.options.dashboard = excelDashboardObserve(c.Request.Context()).responseParse()
		body := excelJSON(t, map[string]any{"input": []any{excelRepairTestCall(t, "history_bad_json", "history payload", false)}})
		_, err := excelSummarizeRepairHistory(body, prepared.catalog, prepared.options)
		require.Error(t, err)
	})
	require.NotEmpty(t, detail.Errors)
	require.False(t, detail.HasError)
	require.Zero(t, detail.ErrorCount)
	for _, issue := range detail.Errors {
		require.Equal(t, exceldashboard.ErrorCategoryUnknown, issue.Category)
	}
}

func TestExcelDashboardPreparedPromptRequiresSend(t *testing.T) {
	detail, _ := excelDashboardTestDetail(t, func(c *gin.Context) {
		ctx := c.Request.Context()
		raw := map[string]any{"model": "gpt-5.6-sol", "input": "hello", "tool_choice": "required", "parallel_tool_calls": false,
			"tools": []any{map[string]any{"name": "lookup", "type": "function", "parameters": map[string]any{"type": "object"}}}}
		prepared, err := prepareExcelToolsObserved(raw, excelDashboardObserve(ctx))
		require.NoError(t, err)
		body, err := normalizeExcelResponsesBodyPrepared(ctx, excelTestAccount(), excelJSON(t, raw), nil, false, prepared)
		require.NoError(t, err)
		require.NotEmpty(t, body)
		require.NotNil(t, prepared.dashboardPrompt)
		require.Contains(t, prepared.dashboardPrompt.Prompt, "Available client tools")
		_, err = http.NewRequestWithContext(excelDashboardPendingPrompt(ctx, prepared.dashboardPrompt), http.MethodPost, "http://upstream.test/responses", strings.NewReader(string(body)))
		require.NoError(t, err)
		c.Status(http.StatusBadRequest)
	})
	require.Empty(t, detail.Attempts)
	require.Empty(t, detail.Tools)
}

func TestExcelDashboardRetainsRecoveredJSONRawError(t *testing.T) {
	const metadata = `{"bad" ? "private_metadata"}`
	detail, public := excelDashboardTestDetail(t, func(c *gin.Context) {
		ctx := c.Request.Context()
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://upstream.test/responses", strings.NewReader(`{"input":[]}`))
		require.NoError(t, err)
		attempt := exceldashboard.BeginAttempt(ctx, "initial", request)
		require.NotNil(t, attempt)
		_, err = io.Copy(io.Discard, request.Body)
		require.NoError(t, err)
		require.NoError(t, request.Body.Close())
		attempt.Response(&http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil)
		options := excelToolOptions{Protocol: ExcelToolProtocolJSONRaw, dashboard: excelDashboardObserve(request.Context()).responseParse()}
		outer := excelJSON(t, map[string]any{"summary": excelJSONRawMarkerPrefix + "function/lookup/query", "code": "search", "extended_summary": metadata, "destructive": false, "references": []any{}})
		native := map[string]any{"type": "function_call", "id": "fc_raw", "call_id": "call_raw", "name": "run_officejs", "status": "completed", "arguments": string(outer)}
		calls, _, err := decodeExcelToolBatch(native, excelTestCatalog(map[string]string{"lookup": "function"}), options)
		require.NoError(t, err)
		require.Len(t, calls, 1)
		c.JSON(http.StatusOK, calls[0])
	})
	require.Equal(t, http.StatusOK, public.Code)
	require.NotContains(t, public.Body.String(), "private_metadata")
	require.Contains(t, public.Body.String(), "search")
	require.Len(t, detail.Errors, 1)
	issue := detail.Errors[0]
	require.Equal(t, "json_raw_metadata", issue.Stage)
	require.True(t, detail.HasError)
	require.Equal(t, exceldashboard.ErrorCategoryResponseParse, issue.Category)
	require.Equal(t, 1, issue.Attempt)
	require.Equal(t, "lookup", issue.ToolName)
	require.Equal(t, "call_raw", issue.CallID)
	require.Contains(t, issue.Message, "invalid character")
	require.Greater(t, issue.Offset, int64(0))
	require.JSONEq(t, string(excelJSON(t, metadata)), string(issue.Input))
}

func TestExcelDashboardStreamArgumentSnapshots(t *testing.T) {
	for _, mode := range []string{"empty_added", "empty_final", "invalid_final"} {
		t.Run(mode, func(t *testing.T) {
			arguments := map[string]any{"path": "Sheet1!A1", "description": "read cells"}
			native := excelNativeCall(t, map[string]any{"name": "Read", "arguments": arguments})
			tools := []any{map[string]any{"type": "function", "name": "Read", "parameters": map[string]any{
				"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}, "description": map[string]any{"type": "string"}},
			}}}
			fields := DefaultOpenAIExcelJSONRawFieldsConfig()
			bindings := excelJSONRawBindings(tools, fields)
			text, err := excelEncodeJSONRawToolOuter("Read", "function", arguments, fields, bindings["Read"])
			require.NoError(t, err)
			valid := mode == "empty_added"
			if mode == "empty_final" {
				text = ""
			} else if mode == "invalid_final" {
				text = `{"summary":`
			}
			native["arguments"] = text
			start := cloneExcelObject(native)
			start["arguments"], start["status"] = "", "in_progress"
			wire := excelFrame(t, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": start})
			chunks := min(67, len(text))
			for i := 0; i < chunks; i++ {
				from, to := i*len(text)/chunks, (i+1)*len(text)/chunks
				wire += excelFrame(t, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "item_id": native["id"], "delta": text[from:to]})
			}
			if valid {
				require.Equal(t, 67, chunks)
			}
			wire += excelFixtureProtocolDoneFrames(t, native, 0)
			wire += excelFrame(t, map[string]any{"type": "response.completed", "response": excelCompletedResponse([]any{native})})
			detail, public := excelDashboardTestDetail(t, func(c *gin.Context) {
				request, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, "http://upstream.test/responses", nil)
				require.NoError(t, err)
				response, err := exceldashboard.CaptureHTTP(c.Request.Context(), "initial", request, func() (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}, nil
				})
				require.NoError(t, err)
				source := excelDashboardResponseBody(response, response.Body)
				opts := excelToolOptions{Protocol: ExcelToolProtocolJSONRaw, jsonRawBindings: bindings, dashboard: excelDashboardObserve(request.Context()).responseParse()}
				body := newExcelStreamBodyWithOptions(c.Request.Context(), source, excelTestCatalog(map[string]string{"Read": "function"}), t.Name(), time.Minute, false, opts)
				defer body.Close()
				data, readErr := io.ReadAll(body)
				<-body.done
				terminal, result, _, stateErr := body.state.snapshot()
				body.confirmDelivery(readErr == nil && stateErr == nil)
				if valid {
					require.NoError(t, readErr)
					require.NoError(t, stateErr)
					require.Equal(t, "response.completed", terminal)
					output := result["output"].([]any)
					require.Len(t, output, 1)
					call := output[0].(map[string]any)
					require.Equal(t, "Read", call["name"])
					require.JSONEq(t, string(excelJSON(t, arguments)), call["arguments"].(string))
				} else {
					require.Error(t, stateErr)
					require.NotEqual(t, "response.completed", terminal)
				}
				_, _ = c.Writer.Write(data)
			})
			if valid {
				require.Empty(t, detail.Errors)
				require.False(t, detail.HasError)
				require.Zero(t, detail.ErrorCount)
				require.Equal(t, 1, strings.Count(public.Body.String(), `"type":"response.completed"`))
				found := false
				for _, raw := range detail.Tools {
					var tool exceldashboard.Tool
					require.NoError(t, json.Unmarshal(raw, &tool))
					if tool.CallID == native["call_id"] && tool.Name == "Read" {
						found = true
						require.Equal(t, string(ExcelToolProtocolJSONRaw), tool.Protocol)
						require.Equal(t, text, tool.Raw)
						require.JSONEq(t, string(excelJSON(t, arguments)), tool.Arguments.(string))
					}
				}
				require.True(t, found, "validated Read call must remain in Dashboard tool snapshots")
			} else {
				require.True(t, detail.HasError)
				require.Positive(t, detail.ErrorCount)
				require.NotEmpty(t, detail.Errors)
				found := false
				for _, issue := range detail.Errors {
					found = found || issue.Category == exceldashboard.ErrorCategoryResponseParse
				}
				require.True(t, found)
			}
		})
	}
}
