package exceldashboard

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

type archivedDisplayFixture struct {
	Body
	wire []byte
}

func newArchivedDisplayFixture(wire []byte, encoding string) archivedDisplayFixture {
	return archivedDisplayFixture{
		Body: Body{State: StateComplete, Size: int64(len(wire)), StoredSize: int64(len(wire)), ContentEncoding: encoding},
		wire: wire,
	}
}

func saveDisplayFixture(t *testing.T, store *Store, client archivedDisplayFixture, upstream ...archivedDisplayFixture) string {
	t.Helper()
	id := uuid.NewString()
	entry := record{
		Detail: Detail{Summary: Summary{ID: id, RequestID: id, Path: "/responses", StartedAt: time.Now(), FinishedAt: time.Now()}, ClientRequest: client.Body},
		Files:  make(map[string]string),
	}
	write := func(kind string, attempt int, body archivedDisplayFixture) {
		name := bodyName(kind, attempt)
		relative := filepath.Join("bodies", id, name)
		path := filepath.Join(store.root, relative)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, body.wire, 0o600))
		entry.Files[name] = relative
	}
	write(ClientRequest, 0, client)
	for i, body := range upstream {
		attempt := i + 1
		entry.Attempts = append(entry.Attempts, Attempt{Number: attempt, Request: body.Body})
		write(UpstreamRequest, attempt, body)
	}
	entry.AttemptCount = len(entry.Attempts)
	require.NoError(t, store.save(entry))
	return id
}

func newDisplayTestRouter(store *Store) *gin.Engine {
	router := gin.New()
	store.RegisterAdminRoutes(router.Group("/admin"))
	return router
}

func getDisplayTestRoute(router *gin.Engine, suffix string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/excel-dashboard/"+suffix, nil))
	return w
}

func TestRequestDisplayHTTPDecodesHistoricalBodiesAndPreservesRawDownload(t *testing.T) {
	store, _ := openTestStore(t)
	router := newDisplayTestRouter(store)
	const original = "{ \"fraction\":2.1000e+02, \"id\":9007199254740993, \"empty\":[] }\n"
	for _, encoding := range []string{"", "identity", " GZIP ", "x-gzip", "deflate", "zstd"} {
		t.Run(encoding, func(t *testing.T) {
			var buffer bytes.Buffer
			var compress io.WriteCloser
			switch encoding {
			case " GZIP ", "x-gzip":
				compress = gzip.NewWriter(&buffer)
			case "deflate":
				compress = zlib.NewWriter(&buffer)
			case "zstd":
				writer, err := zstd.NewWriter(&buffer, zstd.WithEncoderConcurrency(1))
				require.NoError(t, err)
				compress = writer
			}
			if compress == nil {
				buffer.WriteString(original)
			} else {
				_, err := io.WriteString(compress, original)
				require.NoError(t, err)
				require.NoError(t, compress.Close())
			}
			id := saveDisplayFixture(t, store, newArchivedDisplayFixture(buffer.Bytes(), encoding))
			bodyPath := id + "/body/client_request"
			w := getDisplayTestRoute(router, bodyPath+"/display")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			var envelope struct {
				Code int            `json:"code"`
				Data RequestDisplay `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
			require.Zero(t, envelope.Code)
			require.Equal(t, original, envelope.Data.Text)
			require.NotNil(t, envelope.Data.Attachments)
			require.Empty(t, envelope.Data.Attachments)

			w = getDisplayTestRoute(router, bodyPath)
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, buffer.Bytes(), w.Body.Bytes())
			require.Empty(t, w.Header().Get("Content-Encoding"))
		})
	}
}

func TestRequestDisplayHTTPAttachmentScopeAndHeaders(t *testing.T) {
	store, _ := openTestStore(t)
	router := newDisplayTestRouter(store)
	const pngBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jvMsAAAAASUVORK5CYII="
	png, err := base64.StdEncoding.DecodeString(pngBase64)
	require.NoError(t, err)
	client := newArchivedDisplayFixture([]byte(fmt.Sprintf(`{"input":[{"content":[{"type":"input_image","image_url":"data:image/png;base64,%s"},{"type":"input_file","filename":"damaged.txt","file_data":"not-base64"}]}]}`, pngBase64)), "")
	const svg = `<svg xmlns="http://www.w3.org/2000/svg"><script></script></svg>`
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	_, err = fmt.Fprintf(writer, `{"input":[{"content":[{"type":"input_file","filename":%q,"file_data":"data:image/png;base64,%s"}]}]}`, "folder/票据\r\nX-Bad: fake.svg", base64.StdEncoding.EncodeToString([]byte(svg)))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	upstream := newArchivedDisplayFixture(compressed.Bytes(), "gzip")
	id := saveDisplayFixture(t, store, client, newArchivedDisplayFixture([]byte(`{}`), ""), upstream)
	otherID := saveDisplayFixture(t, store, newArchivedDisplayFixture([]byte(`{}`), ""))
	clientPath := id + "/body/client_request"
	upstreamPath := id + "/body/upstream_request"

	w := getDisplayTestRoute(router, clientPath+"/display")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), pngBase64)
	var envelope struct {
		Code int            `json:"code"`
		Data RequestDisplay `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	require.Zero(t, envelope.Code)
	require.True(t, json.Valid([]byte(envelope.Data.Text)))
	require.Equal(t, []RequestAttachment{
		{ID: "1", Path: "/input/0/content/0/image_url", Filename: "attachment-1.png", MediaType: "image/png", Size: int64(len(png)), Status: "ready"},
		{ID: "2", Path: "/input/0/content/1/file_data", Filename: "damaged.txt", MediaType: "application/octet-stream", Status: "invalid"},
	}, envelope.Data.Attachments)

	w = getDisplayTestRoute(router, clientPath+"/attachments/1")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, png, w.Body.Bytes())
	require.Equal(t, "image/png", w.Header().Get("Content-Type"))
	require.Equal(t, `attachment; filename=attachment-1.png`, w.Header().Get("Content-Disposition"))
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	require.Equal(t, strconv.Itoa(len(png)), w.Header().Get("Content-Length"))

	w = getDisplayTestRoute(router, upstreamPath+"/attachments/1?attempt=2")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, svg, w.Body.String())
	require.Empty(t, w.Header().Get("Content-Encoding"))
	require.Equal(t, "application/octet-stream", w.Header().Get("Content-Type"))
	require.Empty(t, w.Header().Get("X-Bad"))
	disposition, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	require.NoError(t, err)
	require.Equal(t, "attachment", disposition)
	require.Equal(t, "票据__X-Bad_ fake.svg", params["filename"])

	for _, path := range []string{
		clientPath + "/attachments/0", clientPath + "/attachments/01", clientPath + "/attachments/+1",
		clientPath + "/attachments/2", clientPath + "/attachments/unknown", clientPath + "/attachments/1?attempt=2",
		upstreamPath + "/attachments/1?attempt=1", upstreamPath + "/attachments/1?attempt=3",
		otherID + "/body/client_request/attachments/1", id + "/body/upstream_response/display?attempt=2",
	} {
		w = getDisplayTestRoute(router, path)
		require.Equal(t, http.StatusNotFound, w.Code, path)
	}
	require.Equal(t, http.StatusBadRequest, getDisplayTestRoute(router, upstreamPath+"/display?attempt=-1").Code)
}

func TestRequestDisplayHTTPRejectsUnavailablePreviews(t *testing.T) {
	store, _ := openTestStore(t)
	router := newDisplayTestRouter(store)
	const original = `{"input":"private captured request"}`
	var expanding bytes.Buffer
	compress := gzip.NewWriter(&expanding)
	chunk := make([]byte, 64<<10)
	for i := 0; i <= maxRequestDisplayInputBytes/len(chunk); i++ {
		_, err := compress.Write(chunk)
		require.NoError(t, err)
	}
	require.NoError(t, compress.Close())

	for _, tt := range []struct {
		name           string
		modify         func(*archivedDisplayFixture)
		wantStatus     int
		wantDiagnostic string
	}{
		{"invalid json", func(f *archivedDisplayFixture) { *f = newArchivedDisplayFixture([]byte("{broken"), "") }, http.StatusUnprocessableEntity, "cannot be shown as JSON"},
		{"unsupported encoding", func(f *archivedDisplayFixture) { f.ContentEncoding = "br" }, http.StatusUnprocessableEntity, "encoding is unsupported"},
		{"bad gzip", func(f *archivedDisplayFixture) { f.ContentEncoding = "gzip" }, http.StatusUnprocessableEntity, "could not decode"},
		{"interrupted archive", func(f *archivedDisplayFixture) { f.State = StateInterrupted }, http.StatusUnprocessableEntity, "body is incomplete"},
		{"truncated archive", func(f *archivedDisplayFixture) { f.StoredSize++; f.Size++ }, http.StatusUnprocessableEntity, "body is incomplete"},
		{"wire too large", func(f *archivedDisplayFixture) { f.StoredSize = maxRequestDisplayInputBytes + 1; f.Size = f.StoredSize }, http.StatusRequestEntityTooLarge, "exceeds the preview limit"},
		{"decoded too large", func(f *archivedDisplayFixture) { *f = newArchivedDisplayFixture(expanding.Bytes(), "gzip") }, http.StatusRequestEntityTooLarge, "exceeds the preview limit"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fixture := newArchivedDisplayFixture([]byte(original), "")
			tt.modify(&fixture)
			id := saveDisplayFixture(t, store, fixture)
			bodyPath := id + "/body/client_request"
			w := getDisplayTestRoute(router, bodyPath+"/display")
			require.Equal(t, tt.wantStatus, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), tt.wantDiagnostic)
			require.NotContains(t, w.Body.String(), "private captured request")
			require.Less(t, w.Body.Len(), 256)
		})
	}
}

func TestRequestDisplayHTTPStopsWhenCanceledWhileWaiting(t *testing.T) {
	store, _ := openTestStore(t)
	router := newDisplayTestRouter(store)
	for i := 0; i < cap(requestDisplaySlots); i++ {
		requestDisplaySlots <- struct{}{}
	}
	t.Cleanup(func() {
		for i := 0; i < cap(requestDisplaySlots); i++ {
			<-requestDisplaySlots
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/admin/excel-dashboard/missing/body/client_request/display", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		router.ServeHTTP(w, req)
	}()
	cancel()
	select {
	case <-done:
		require.Empty(t, w.Body.String())
	case <-time.After(time.Second):
		t.Fatal("canceled preview remained blocked")
	}
}
