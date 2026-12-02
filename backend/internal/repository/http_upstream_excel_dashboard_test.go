package repository

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/exceldashboard"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestExcelDashboardReconnectCapturesTransportBodies(t *testing.T) {
	store, err := exceldashboard.Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	const clientRequest = "{ \"model\": \"alias\" }\n"
	const upstreamRequest = "{\"model\":\"upstream\"}"
	const stream = ": keepalive\r\n\r\ndata: {\"ok\":true}\r\n\r\n"
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	_, err = io.WriteString(zw, stream)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	encoded := zipped.Bytes()

	var sent [][]byte
	router := gin.New()
	router.POST("/responses", store.Middleware(exceldashboard.CaptureText), func(c *gin.Context) {
		ctx := c.Request.Context()
		original, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		exceldashboard.SetClientRequest(ctx, original, "application/json")
		exceldashboard.Start(ctx, 17, "Excel shadow")
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://excel.invalid/responses", strings.NewReader(upstreamRequest))
		require.NoError(t, err)
		req = service.WithExcelDashboardHTTPKind(req, "initial")
		resp, err, cancel := doWithReconnectRetry(req, 0, func(request *http.Request) (*http.Response, error) {
			p, err := io.ReadAll(request.Body)
			require.NoError(t, err)
			require.NoError(t, request.Body.Close())
			sent = append(sent, p)
			if len(sent) == 1 {
				return nil, io.ErrUnexpectedEOF
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{
				"Content-Type":     {"text/event-stream"},
				"Content-Encoding": {"gzip"},
			}, Body: io.NopCloser(bytes.NewReader(encoded)), ContentLength: int64(len(encoded))}, nil
		}, nil)
		defer cancel()
		require.NoError(t, err)
		require.Equal(t, 2, exceldashboard.AttemptNumber(resp.Request.Context()))
		decompressResponseBody(resp)
		defer resp.Body.Close()
		c.Header("Content-Type", resp.Header.Get("Content-Type"))
		_, err = io.Copy(c.Writer, resp.Body)
		require.NoError(t, err)
	})
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/responses", strings.NewReader(clientRequest)))
	require.Equal(t, stream, recorder.Body.String())
	require.Equal(t, [][]byte{[]byte(upstreamRequest), []byte(upstreamRequest)}, sent)

	entries, err := store.List(t.Context(), false, "", 1, 10)
	require.NoError(t, err)
	require.Len(t, entries.Items, 1)
	id := entries.Items[0].ID
	detail, err := store.Detail(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, detail.Attempts, 2)
	require.Equal(t, "initial", detail.Attempts[0].Kind)
	require.Equal(t, "retry", detail.Attempts[1].Kind)
	require.Equal(t, "gzip", detail.Attempts[1].Response.ContentEncoding)
	require.Equal(t, "unexpected EOF", detail.Attempts[0].Error)
	for _, body := range []struct {
		kind string
		num  int
		want []byte
	}{
		{exceldashboard.ClientRequest, 0, []byte(clientRequest)},
		{exceldashboard.UpstreamRequest, 1, sent[0]},
		{exceldashboard.UpstreamRequest, 2, sent[1]},
		{exceldashboard.UpstreamResponse, 2, encoded},
		{exceldashboard.ClientResponse, 0, recorder.Body.Bytes()},
	} {
		meta, r, err := store.OpenBody(t.Context(), id, body.kind, body.num)
		require.NoError(t, err, "%s #%d", body.kind, body.num)
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		require.NoError(t, r.Close())
		require.Equal(t, body.want, got, "%s #%d", body.kind, body.num)
		require.Equal(t, exceldashboard.StateComplete, meta.State)
	}
}
