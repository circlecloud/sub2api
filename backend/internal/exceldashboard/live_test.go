package exceldashboard

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const liveTestURL = "/admin/excel-dashboard"

type liveTestConnection struct {
	response *http.Response
	scanner  *bufio.Scanner
}

func liveTestRouter(store *Store) *gin.Engine {
	engine := gin.New()
	admin := engine.Group("/admin", func(c *gin.Context) {
		if c.GetHeader("Authorization") != "test-admin" {
			c.AbortWithStatus(http.StatusUnauthorized)
		}
	})
	store.RegisterAdminRoutes(admin)
	return engine
}

func liveTestRequest(ctx context.Context, server *httptest.Server, path string, after uint64) *http.Request {
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
	request.Header.Set("Authorization", "test-admin")
	if after != 0 {
		request.Header.Set("Last-Event-ID", strconv.FormatUint(after, 10))
	}
	return request
}

func liveTestDial(t *testing.T, server *httptest.Server, path string, after uint64, status int) *liveTestConnection {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	t.Cleanup(cancel)
	res, err := server.Client().Do(liveTestRequest(ctx, server, path, after))
	require.NoError(t, err)
	t.Cleanup(func() { _ = res.Body.Close() })
	require.Equal(t, status, res.StatusCode)
	scanner := bufio.NewScanner(res.Body)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	if status == http.StatusOK {
		require.Equal(t, "text/event-stream", res.Header.Get("Content-Type"))
		require.Equal(t, "no-store", res.Header.Get("Cache-Control"))
		require.Equal(t, "no", res.Header.Get("X-Accel-Buffering"))
	}
	return &liveTestConnection{response: res, scanner: scanner}
}

func (c *liveTestConnection) next(t *testing.T, event string, value any) uint64 {
	t.Helper()
	var name, data string
	var id uint64
	for c.scanner.Scan() {
		line := c.scanner.Text()
		switch {
		case strings.HasPrefix(line, "id: "):
			var err error
			id, err = strconv.ParseUint(strings.TrimPrefix(line, "id: "), 10, 64)
			require.NoError(t, err)
		case strings.HasPrefix(line, "event: "):
			name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		case line == "" && name != "":
			require.Equal(t, event, name)
			require.NotZero(t, id)
			require.NoError(t, json.Unmarshal([]byte(data), value))
			return id
		}
	}
	t.Fatalf("SSE closed before event %q: %v", event, c.scanner.Err())
	return 0
}

func liveTestGate(t *testing.T, gate <-chan struct{}) {
	t.Helper()
	select {
	case <-gate:
	case <-time.After(5 * time.Second):
		t.Fatal("capture did not reach the expected step")
	}
}

func liveTestWait(ctx context.Context, gate <-chan struct{}) bool {
	select {
	case <-gate:
		return true
	case <-ctx.Done():
		return false
	}
}

func liveTestGet(t *testing.T, server *httptest.Server, path string) <-chan error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	t.Cleanup(cancel)
	result := make(chan error, 1)
	go func() {
		res, err := server.Client().Do(liveTestRequest(ctx, server, path, 0))
		if err == nil {
			_, err = io.Copy(io.Discard, res.Body)
			_ = res.Body.Close()
		}
		result <- err
	}()
	return result
}

func TestLiveHTTPStreamsWhileExcelUpstreamWaits(t *testing.T) {
	store, _ := openTestStore(t)
	const first = "data: first Excel fragment\n\n"
	const other = "data: other Excel request\n\n"
	allowUpstreamEnd := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, first)
		_ = http.NewResponseController(w).Flush()
		if liveTestWait(r.Context(), allowUpstreamEnd) {
			_, _ = io.WriteString(w, "data: final Excel fragment\n\n")
		}
	}))
	t.Cleanup(upstream.Close)
	engine := liveTestRouter(store)
	started := make(chan struct{})
	beginAttempt := make(chan struct{})
	firstWritten := make(chan struct{})
	secondAttempt := make(chan struct{})
	attemptUpdated := make(chan struct{})
	otherStarted := make(chan struct{})
	otherFinish := make(chan struct{})
	engine.GET("/gateway", store.Middleware(CaptureText), func(c *gin.Context) {
		ctx := c.Request.Context()
		stream := true
		SetRequestMetadata(ctx, "excel-model", &stream)
		SetClientRequest(ctx, []byte("request secret"), "application/json")
		Start(ctx, 31, "Excel")
		close(started)
		if !liveTestWait(ctx, beginAttempt) {
			return
		}
		request, _ := http.NewRequestWithContext(ctx, http.MethodPost, upstream.URL, strings.NewReader("upstream body"))
		res, err := CaptureHTTP(ctx, "initial", request, func() (*http.Response, error) { return upstream.Client().Do(request) })
		if err != nil {
			c.Status(http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		buf := make([]byte, len(first))
		if _, err := io.ReadFull(res.Body, buf); err != nil {
			c.Status(http.StatusBadGateway)
			return
		}
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.Write(buf)
		c.Writer.Flush()
		close(firstWritten)
		if !liveTestWait(ctx, secondAttempt) {
			return
		}
		retry, _ := http.NewRequestWithContext(ctx, http.MethodGet, upstream.URL, nil)
		BeginAttempt(ctx, "retry", retry).Response(&http.Response{StatusCode: http.StatusTooManyRequests}, nil)
		close(attemptUpdated)
		_, _ = io.Copy(c.Writer, res.Body)
	})
	engine.GET("/other", store.Middleware(CaptureText), func(c *gin.Context) {
		Start(c.Request.Context(), 32, "Other Excel")
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.WriteString(other)
		c.Writer.Flush()
		close(otherStarted)
		liveTestWait(c.Request.Context(), otherFinish)
	})
	server := httptest.NewServer(engine)
	t.Cleanup(server.Close)
	list := liveTestDial(t, server, liveTestURL+"/live", 0, http.StatusOK)
	var listing liveListing
	initialEvent := list.next(t, "requests", &listing)
	require.Equal(t, liveListing{Items: []Summary{}}, listing)

	gateway := liveTestGet(t, server, "/gateway")
	liveTestGate(t, started)
	require.Greater(t, list.next(t, "requests", &listing), initialEvent)
	require.Equal(t, 1, listing.Total)
	before := listing.Items[0]
	require.NotNil(t, before.ClientRequestSize)
	require.EqualValues(t, len("request secret"), *before.ClientRequestSize)
	require.Zero(t, before.AttemptCount)
	detailPath := liveTestURL + "/" + before.ID + "/live"
	detail := liveTestDial(t, server, detailPath, 0, http.StatusOK)
	var record liveRecord
	detail.next(t, "record", &record)
	require.Empty(t, record.Text)
	require.Equal(t, before.ID, record.Summary.ID)

	otherGateway := liveTestGet(t, server, "/other")
	liveTestGate(t, otherStarted)
	list.next(t, "requests", &listing)
	require.Equal(t, 2, listing.Total)
	require.Equal(t, "/other", listing.Items[0].Path)
	require.Equal(t, before.ID, listing.Items[1].ID)

	close(beginAttempt)
	liveTestGate(t, firstWritten)
	var firstEvent uint64
	for record.Text != first {
		firstEvent = detail.next(t, "record", &record)
		require.NotContains(t, record.Text, other)
		require.NotContains(t, record.Text, "request secret")
	}
	require.Equal(t, 1, record.Summary.AttemptCount)
	require.EqualValues(t, len(first), *record.Summary.UpstreamResponseSize)
	require.EqualValues(t, len(first), *record.Summary.ClientResponseSize)
	require.EqualValues(t, len("upstream body"), *record.Summary.UpstreamRequestSize)
	require.False(t, record.Truncated)
	select {
	case <-gateway:
		t.Fatal("gateway had finished before the realtime preview")
	default:
	}

	resumed := liveTestDial(t, server, detailPath, firstEvent, http.StatusOK)
	var resumedRecord liveRecord
	require.Greater(t, resumed.next(t, "record", &resumedRecord), firstEvent)
	require.Equal(t, record, resumedRecord)
	require.NoError(t, resumed.response.Body.Close())

	close(secondAttempt)
	liveTestGate(t, attemptUpdated)
	detail.next(t, "record", &record)
	require.Equal(t, first, record.Text)
	require.Equal(t, 2, record.Summary.AttemptCount)
	require.Equal(t, 1, record.Summary.ErrorCount)
	require.Equal(t, http.StatusTooManyRequests, *record.Summary.UpstreamStatus)
	require.True(t, record.Summary.HasError)
	require.Equal(t, []ErrorBrief{{Source: "upstream", Message: "HTTP 429"}}, record.Summary.ErrorSummary)

	func() {
		// Delay the index commit after the response body is already readable.
		store.mu.Lock()
		defer store.mu.Unlock()
		close(allowUpstreamEnd)
		detail.next(t, "record", &record)
		require.Contains(t, record.Text, "final Excel fragment")
		require.NotNil(t, store.live.find(before.ID))
	}()
	require.NoError(t, <-gateway)
	var end liveEnd
	detail.next(t, "end", &end)
	require.Equal(t, liveEnd{ID: before.ID, Saved: true}, end)
	require.False(t, detail.scanner.Scan())
	require.NoError(t, detail.scanner.Err())
	history, err := store.Detail(context.Background(), before.ID)
	require.NoError(t, err)
	require.True(t, history.HasError)
	require.Equal(t, record.Summary.ErrorSummary, history.ErrorSummary)

	archived := liveTestDial(t, server, detailPath, firstEvent, http.StatusOK)
	archived.next(t, "end", &end)
	require.Equal(t, liveEnd{ID: before.ID, Saved: true}, end)
	liveTestDial(t, server, liveTestURL+"/missing/live", 0, http.StatusNotFound)
	for listing.Total != 1 {
		list.next(t, "requests", &listing)
	}
	require.Equal(t, "/other", listing.Items[0].Path)
	close(otherFinish)
	require.NoError(t, <-otherGateway)
	list.next(t, "requests", &listing)
	require.Empty(t, listing.Items)
	require.Zero(t, listing.Total)

	for _, path := range []string{liveTestURL + "/live", detailPath} {
		res, err := server.Client().Get(server.URL + path)
		require.NoError(t, err)
		require.Equal(t, http.StatusUnauthorized, res.StatusCode)
		_ = res.Body.Close()
	}
}

func TestLiveListingProjectsIncompleteEarlierAttempt(t *testing.T) {
	const firstRequest = "original request"
	const firstResponse = "original response"
	for _, test := range []struct {
		name              string
		requestTruncated  bool
		responseTruncated bool
		responseClosed    bool
		storageFailed     bool
		retryRequest      string
		retryResponse     string
		stages            []string
		category          ErrorCategory
		businessErrors    int
		firstBodyState    string
	}{
		{name: "response closed during retry", responseClosed: true, stages: []string{}, firstBodyState: StateInterrupted},
		{
			name: "response truncated", responseTruncated: true, retryRequest: "retry request", retryResponse: "retry result",
			stages: []string{"upstream_response_read"}, category: ErrorCategoryUpstream, businessErrors: 1, firstBodyState: StateInterrupted,
		},
		{
			name: "request truncated", requestTruncated: true,
			stages: []string{"upstream_request_read"}, category: ErrorCategoryUnknown, firstBodyState: StateInterrupted,
		},
		{name: "capture storage failed", storageFailed: true, stages: []string{}, firstBodyState: StateUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, _ := openTestStore(t)
			engine := liveTestRouter(store)
			var live Summary
			engine.POST("/gateway", store.Middleware(CaptureText), func(c *gin.Context) {
				ctx := c.Request.Context()
				Start(ctx, 1, "Excel")
				SetClientRequest(ctx, nil, "application/json")
				request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.invalid", strings.NewReader(firstRequest))
				require.NoError(t, err)
				if test.requestTruncated {
					request.ContentLength++
				}
				first := BeginAttempt(ctx, "initial", request)
				_, err = io.Copy(io.Discard, request.Body)
				require.NoError(t, err)
				require.NoError(t, request.Body.Close())
				if test.storageFailed {
					dir := filepath.Join(store.root, "bodies", fromContext(ctx).entry.ID, bodyName(UpstreamResponse, 1))
					require.NoError(t, os.MkdirAll(dir, 0o700))
				}
				response := &http.Response{
					StatusCode: http.StatusOK, ContentLength: int64(len(firstResponse)), Body: io.NopCloser(strings.NewReader(firstResponse)),
				}
				if test.responseTruncated {
					response.ContentLength++
				}
				first.Response(response, nil)
				if test.responseClosed {
					_, err = io.ReadFull(response.Body, make([]byte, 1))
				} else {
					_, err = io.Copy(io.Discard, response.Body)
				}
				require.NoError(t, err)
				if !test.responseClosed {
					require.NoError(t, response.Body.Close())
					require.Equal(t, "incomplete", *store.live.listing().Items[0].CaptureState)
				}

				retry, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.invalid", strings.NewReader(test.retryRequest))
				require.NoError(t, err)
				last := BeginAttempt(ctx, "retry", retry)
				pending := store.live.listing().Items[0]
				require.Nil(t, pending.UpstreamStatus)
				require.Nil(t, pending.UpstreamRequestSize)
				require.Nil(t, pending.UpstreamResponseSize)
				if test.responseClosed {
					require.Equal(t, "normal", *pending.CaptureState)
					require.NoError(t, response.Body.Close())
				}
				_, err = io.Copy(io.Discard, retry.Body)
				require.NoError(t, err)
				require.NoError(t, retry.Body.Close())
				result := &http.Response{
					StatusCode: http.StatusCreated, ContentLength: int64(len(test.retryResponse)), Body: io.NopCloser(strings.NewReader(test.retryResponse)),
				}
				last.Response(result, nil)
				_, err = io.Copy(io.Discard, result.Body)
				require.NoError(t, err)
				require.NoError(t, result.Body.Close())
				_, err = c.Writer.WriteString("ok")
				require.NoError(t, err)
				live = store.live.listing().Items[0]
			})
			engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/gateway", nil))

			history := lastDetail(t, store)
			first := history.Attempts[0].Response
			if test.requestTruncated {
				first = history.Attempts[0].Request
			}
			require.Equal(t, test.firstBodyState, first.State)
			require.Equal(t, "incomplete", *history.CaptureState)
			require.Equal(t, http.StatusCreated, *history.UpstreamStatus)
			require.EqualValues(t, len(test.retryRequest), *history.UpstreamRequestSize)
			require.EqualValues(t, len(test.retryResponse), *history.UpstreamResponseSize)
			require.EqualValues(t, 0, *history.ClientRequestSize)
			require.EqualValues(t, 2, *history.ClientResponseSize)
			require.Equal(t, test.stages, history.DiagnosticStages)
			require.Equal(t, test.businessErrors, history.ErrorCount)
			require.Equal(t, test.businessErrors > 0, history.HasError)
			require.Len(t, history.Errors, len(test.stages))
			if test.responseTruncated {
				require.Equal(t, []ErrorBrief{{Source: "upstream", Message: "unexpected EOF"}}, history.ErrorSummary)
			} else {
				require.Nil(t, history.ErrorSummary)
			}
			if len(test.stages) > 0 {
				require.Equal(t, test.category, history.Errors[0].Category)
			}
			page, err := store.List(t.Context(), false, "", 1, 20)
			require.NoError(t, err)
			require.Equal(t, history.Summary, page.Items[0])
			archived := history.Summary
			archived.FinishedAt = time.Time{}
			require.Equal(t, archived, live)
		})
	}
}

func TestErrorBriefBoundsAndSanitizesMessage(t *testing.T) {
	message := errorBriefMessage("解析失败 " + strings.Repeat("错", errorBriefLimit))
	require.True(t, utf8.ValidString(message))
	require.LessOrEqual(t, len(message), errorBriefLimit)
	require.True(t, strings.HasPrefix(message, "解析失败 "))
	require.Empty(t, errorBriefMessage(`{"raw":"do not include this"}`))
	require.Empty(t, errorBriefMessage(`["do not include this"]`))
	require.Equal(t, "invalid character '{'", errorBriefMessage("invalid character '{'"))
	require.Equal(t, "unexpected EOF", errorBriefMessage("context canceled\nunexpected EOF\nother reason"))
	require.Empty(t, errorBriefMessage("read response: body closed before reaching EOF"))
	require.Empty(t, errorBriefMessage("read response: context deadline exceeded"))
	message = errorBriefMessage(`read failed api_key='keep both secret words'`)
	require.NotContains(t, message, "secret words")
	require.Contains(t, message, "read failed")
}

func TestLiveErrorSummaryMatchesArchive(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{name: "local parse with HTTP 200", status: http.StatusOK},
		{name: "local and upstream with HTTP 400", status: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, dir := openTestStore(t)
			engine := liveTestRouter(store)
			var live Summary
			engine.POST("/gateway", store.Middleware(CaptureText), func(c *gin.Context) {
				ctx := c.Request.Context()
				Start(ctx, 1, "Excel")
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.invalid", nil)
				require.NoError(t, err)
				attempt := BeginAttempt(ctx, "initial", req)
				resp := &http.Response{
					StatusCode: tc.status, Status: "untrusted reason phrase",
					Body: io.NopCloser(strings.NewReader("response bytes")), ContentLength: 14,
				}
				attempt.Response(resp, nil)
				_, err = io.ReadFull(resp.Body, make([]byte, 1))
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
				RecordError(ctx, Error{Stage: "excel_forward", Err: context.Canceled})
				before := store.live.listing().Items[0]
				if tc.status == http.StatusBadRequest {
					require.Equal(t, []ErrorBrief{{Source: "upstream", Message: "HTTP 400"}}, before.ErrorSummary)
				} else {
					require.Nil(t, before.ErrorSummary)
					require.False(t, before.HasError)
				}
				RecordError(ctx, Error{
					Stage: "stream_inner_json", Category: ErrorCategoryResponseParse,
					Err:   errors.New("invalid tool arguments Authorization: Bearer bearer-secret {\"text\":\"payload-secret\"}"),
					Input: map[string]any{"input-sentinel": "internal data"},
				})
				RecordError(ctx, Error{Stage: "stream_inner_json", Category: ErrorCategoryResponseParse, Err: errors.New("duplicate parse detail")})
				if tc.status == http.StatusBadRequest {
					RecordError(ctx, Error{Stage: "stream_upstream_error", Category: ErrorCategoryUpstream, Err: errors.New("deployment unavailable")})
					require.Equal(t, "HTTP 400", before.ErrorSummary[0].Message)
				}
				_, err = c.Writer.WriteString("ok")
				require.NoError(t, err)
				live = store.live.listing().Items[0]
			})
			result := httptest.NewRecorder()
			engine.ServeHTTP(result, httptest.NewRequest(http.MethodPost, "/gateway", nil))
			require.Equal(t, http.StatusOK, result.Code)
			require.True(t, live.HasError)
			require.Equal(t, "incomplete", *live.CaptureState)
			want := []ErrorBrief{{Source: "local", Message: "invalid tool arguments Authorization: ***"}}
			if tc.status == http.StatusBadRequest {
				want = append(want, ErrorBrief{Source: "upstream", Message: "deployment unavailable"})
			}
			require.Equal(t, want, live.ErrorSummary)
			wire, err := json.Marshal(live)
			require.NoError(t, err)
			for _, private := range []string{"bearer-secret", "payload-secret", "input-sentinel", "duplicate parse detail", "untrusted reason phrase", `"chain"`} {
				require.NotContains(t, string(wire), private)
			}
			checkArchive := func(index *Store) {
				t.Helper()
				detail, err := index.Detail(t.Context(), live.ID)
				require.NoError(t, err)
				page, err := index.List(t.Context(), true, live.ID, 1, 20)
				require.NoError(t, err)
				require.Len(t, page.Items, 1)
				require.Equal(t, detail.Summary, page.Items[0])
				require.Equal(t, live.ErrorCount, detail.ErrorCount)
				require.Equal(t, want, detail.ErrorSummary)
			}
			checkArchive(store)
			require.NoError(t, store.Close())
			reopened, err := Open(dir)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, reopened.Close()) })
			checkArchive(reopened)
		})
	}
}

func TestLiveHTTPPreviewLimitsAndUnavailableBodies(t *testing.T) {
	const firstEvent = "event: response.output_text.delta\r\ndata: {\"delta\":\"first\"}\r\n\r\n"
	const newEvent = "event: response.output_text.delta\r\ndata: {\"delta\":\"latest\"}\r\n\r\n"
	const gapEvent = "data: before the gap\n\n"
	for _, test := range []struct {
		name        string
		contentType string
		encoding    string
		prelude     string
		payload     string
		more        string
		want        string
		wantAfter   string
		unavailable bool
	}{
		{
			name: "UTF-8 boundary", contentType: "text/plain",
			payload: "zz界" + strings.Repeat("a", livePreviewLimit-4) + "xyz", more: "more",
			want: strings.Repeat("a", livePreviewLimit-4) + "xyz", wantAfter: strings.Repeat("a", livePreviewLimit-7) + "xyzmore",
		},
		{
			name: "latest complete SSE event in an oversized stream", contentType: "text/event-stream",
			payload: "data: " + strings.Repeat("a", livePreviewLimit) + "\r\n\r\n" + firstEvent + "event: response.output_",
			more:    "text.delta\r\ndata: {\"delta\":\"latest\"}\r\n\r\n" + "data: partial at end",
			want:    firstEvent, wantAfter: firstEvent + newEvent,
		},
		{
			name: "prelude gap", contentType: "text/event-stream",
			prelude: gapEvent + "data: " + strings.Repeat("b", maxSSEPrelude), payload: "\n\ndata: after the gap\n\n", more: "more",
			want: gapEvent, wantAfter: gapEvent,
		},
		{name: "compressed", contentType: "application/json", encoding: "br", payload: "opaque", more: "more"},
		{name: "binary", contentType: "image/png", payload: "opaque", more: "more"},
		{name: "missing body", contentType: "text/plain", payload: "not persisted", more: "more", unavailable: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, _ := openTestStore(t)
			engine := liveTestRouter(store)
			written := make(chan struct{})
			update := make(chan struct{})
			finish := make(chan struct{})
			engine.GET("/gateway", store.Middleware(CaptureText), func(c *gin.Context) {
				c.Header("Content-Type", test.contentType)
				if test.encoding != "" {
					c.Header("Content-Encoding", test.encoding)
				}
				if test.prelude != "" {
					_, _ = c.Writer.WriteString(test.prelude)
				}
				ctx := c.Request.Context()
				Start(ctx, 1, "Excel")
				if test.unavailable {
					id := fromContext(ctx).entry.ID
					dir := filepath.Join(store.root, "bodies", id)
					_ = os.MkdirAll(filepath.Join(dir, bodyName(ClientResponse, 0)), 0o700)
				}
				_, _ = c.Writer.WriteString(test.payload)
				c.Writer.Flush()
				close(written)
				if liveTestWait(ctx, update) {
					_, _ = c.Writer.WriteString(test.more)
					c.Writer.Flush()
				}
				liveTestWait(ctx, finish)
			})
			server := httptest.NewServer(engine)
			t.Cleanup(server.Close)
			gateway := liveTestGet(t, server, "/gateway")
			liveTestGate(t, written)
			row := store.live.listing().Items[0]
			detail := liveTestDial(t, server, liveTestURL+"/"+row.ID+"/live", 0, http.StatusOK)
			var record liveRecord
			detail.next(t, "record", &record)
			require.Equal(t, test.contentType, record.ContentType)
			require.Equal(t, test.want, record.Text)
			require.True(t, utf8.ValidString(record.Text))
			require.True(t, record.Truncated)
			size := len(test.prelude) + len(test.payload)
			require.EqualValues(t, size, *record.Summary.ClientResponseSize)
			close(update)
			detail.next(t, "record", &record)
			require.Equal(t, test.wantAfter, record.Text)
			require.True(t, record.Truncated)
			require.EqualValues(t, size+len(test.more), *record.Summary.ClientResponseSize)
			close(finish)
			require.NoError(t, <-gateway)
		})
	}
}

func TestLiveSSEFramesRetainsFramesAtWindowBoundary(t *testing.T) {
	for _, separator := range []string{"\n", "\r\n", "\r"} {
		const clipped = "data: before the retained window"
		keep := "data: retained" + separator + separator
		spacer := separator + separator
		buf := []byte(clipped + spacer + keep + "data: still being written" + separator)
		start := len(clipped) + len(spacer)
		readStart := start - 4
		require.Equal(t, keep, string(liveSSEFrames(buf[readStart:], start-readStart, false)))
	}
}

type liveBlockedWriter struct {
	gin.ResponseWriter
	ctx      context.Context
	blocked  chan<- time.Time
	deadline time.Time
}

func (w *liveBlockedWriter) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return nil
}

func (w *liveBlockedWriter) WriteString(string) (int, error) {
	w.blocked <- w.deadline
	<-w.ctx.Done()
	return 0, w.ctx.Err()
}

func TestLiveHTTPSlowSubscriberAndStoreShutdown(t *testing.T) {
	store, _ := openTestStore(t)
	engine := gin.New()
	blocked := make(chan time.Time, 1)
	engine.Use(func(c *gin.Context) {
		if c.Query("slow") == "1" {
			c.Writer = &liveBlockedWriter{ResponseWriter: c.Writer, ctx: c.Request.Context(), blocked: blocked}
		}
	})
	store.RegisterAdminRoutes(engine.Group("/admin"))
	started := make(chan struct{})
	finish := make(chan struct{})
	engine.GET("/gateway", store.Middleware(CaptureText), func(c *gin.Context) {
		Start(c.Request.Context(), 2, "Excel")
		close(started)
		liveTestWait(c.Request.Context(), finish)
		c.String(http.StatusOK, "saved")
	})
	server := httptest.NewServer(engine)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	slow := make(chan error, 1)
	go func() {
		res, err := server.Client().Do(liveTestRequest(ctx, server, liveTestURL+"/live?slow=1", 0))
		if res != nil {
			_ = res.Body.Close()
		}
		slow <- err
	}()
	select {
	case deadline := <-blocked:
		require.WithinDuration(t, time.Now().Add(liveWriteTimeout), deadline, time.Second)
	case <-time.After(5 * time.Second):
		t.Fatal("slow subscriber didn't enter the write")
	}
	gateway := liveTestGet(t, server, "/gateway")
	liveTestGate(t, started)
	list := liveTestDial(t, server, liveTestURL+"/live", 0, http.StatusOK)
	var listing liveListing
	list.next(t, "requests", &listing)
	require.Equal(t, 1, listing.Total)

	closing, stop := context.WithCancel(context.Background())
	stop()
	require.ErrorIs(t, store.CloseContext(closing), context.Canceled)
	require.False(t, list.scanner.Scan())
	require.NoError(t, list.scanner.Err())
	liveTestDial(t, server, liveTestURL+"/live", 0, http.StatusServiceUnavailable)
	close(finish)
	require.NoError(t, <-gateway)
	require.NoError(t, store.Close())
	cancel()
	require.ErrorIs(t, <-slow, context.Canceled)
	require.Eventually(t, func() bool {
		store.live.mu.Lock()
		defer store.live.mu.Unlock()
		return store.live.subscribers == 0 && len(store.live.byID) == 0
	}, time.Second, time.Millisecond)
}

func TestLiveHTTPRemovesUnsavedRecord(t *testing.T) {
	store, _ := openTestStore(t)
	_, err := store.db.Exec(`CREATE TRIGGER refuse_request BEFORE INSERT ON requests
		BEGIN SELECT RAISE(FAIL, 'test save failure'); END`)
	require.NoError(t, err)
	engine := liveTestRouter(store)
	started := make(chan struct{})
	finish := make(chan struct{})
	engine.GET("/gateway", store.Middleware(CaptureText), func(c *gin.Context) {
		Start(c.Request.Context(), 2, "Excel")
		c.String(http.StatusOK, "response")
		c.Writer.Flush()
		close(started)
		liveTestWait(c.Request.Context(), finish)
	})
	server := httptest.NewServer(engine)
	t.Cleanup(server.Close)
	gateway := liveTestGet(t, server, "/gateway")
	liveTestGate(t, started)
	id := store.live.listing().Items[0].ID
	path := liveTestURL + "/" + id + "/live"
	detail := liveTestDial(t, server, path, 0, http.StatusOK)
	var record liveRecord
	detail.next(t, "record", &record)
	close(finish)
	require.NoError(t, <-gateway)
	var end liveEnd
	detail.next(t, "end", &end)
	require.Equal(t, liveEnd{ID: id, Saved: false}, end)
	require.Empty(t, store.live.listing().Items)
	liveTestDial(t, server, path, 0, http.StatusNotFound)
}

func TestLiveRegistryListingAndSubscriberLimits(t *testing.T) {
	store, _ := openTestStore(t)
	now := time.Now().UTC()
	// Reverse activation order: the earliest-started request activates last.
	for i := liveListLimit; i >= 0; i-- {
		r := &recording{store: store, allowed: CaptureText}
		r.entry.StartedAt = now.Add(time.Duration(i) * time.Second)
		r.start(CaptureText, attributionExcel, int64(i), "Excel")
		t.Cleanup(func() { r.finish(http.StatusOK, nil, errors.New("test complete"), true) })
	}
	listing := store.live.listing()
	require.Equal(t, liveListLimit+1, listing.Total)
	require.Len(t, listing.Items, liveListLimit)
	for i, row := range listing.Items {
		require.EqualValues(t, liveListLimit-i, row.AccountID)
	}
	for i := 0; i < liveSubscriberLimit; i++ {
		_, release, ok := store.live.subscribe()
		require.True(t, ok)
		defer release()
	}
	_, _, ok := store.live.subscribe()
	require.False(t, ok)
}
