package httputil

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

const samplePayload = `{"model":"gpt-5.5","input":"hi","stream":false}`

func newRequestWithBody(t *testing.T, body []byte, encoding string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if encoding != "" {
		req.Header.Set("Content-Encoding", encoding)
	}
	req.ContentLength = int64(len(body))
	return req
}

func TestReadRequestBodyWithPrealloc_PassesThroughIdentity(t *testing.T) {
	req := newRequestWithBody(t, []byte(samplePayload), "")
	got, err := ReadRequestBodyWithPrealloc(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(got) != samplePayload {
		t.Fatalf("body mismatch: got %q", got)
	}
}

func TestReadRequestBodyWithPrealloc_DecodesZstd(t *testing.T) {
	enc, _ := zstd.NewWriter(nil)
	compressed := enc.EncodeAll([]byte(samplePayload), nil)
	_ = enc.Close()

	req := newRequestWithBody(t, compressed, "zstd")
	got, err := ReadRequestBodyWithPrealloc(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(got) != samplePayload {
		t.Fatalf("body mismatch: got %q", got)
	}
	if req.Header.Get("Content-Encoding") != "" {
		t.Fatalf("Content-Encoding should be cleared after decoding")
	}
	if req.ContentLength != int64(len(samplePayload)) {
		t.Fatalf("ContentLength not updated: %d", req.ContentLength)
	}
}

func TestReadRequestBodyWithPrealloc_DecodesGzip(t *testing.T) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write([]byte(samplePayload)); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}

	req := newRequestWithBody(t, buf.Bytes(), "gzip")
	got, err := ReadRequestBodyWithPrealloc(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(got) != samplePayload {
		t.Fatalf("body mismatch: got %q", got)
	}
}

func TestReadRequestBodyWithPrealloc_DecodesDeflate(t *testing.T) {
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write([]byte(samplePayload)); err != nil {
		t.Fatalf("zlib write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}

	req := newRequestWithBody(t, buf.Bytes(), "deflate")
	got, err := ReadRequestBodyWithPrealloc(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(got) != samplePayload {
		t.Fatalf("body mismatch: got %q", got)
	}
}

func TestReadRequestBodyWithPrealloc_RejectsUnsupportedEncoding(t *testing.T) {
	req := newRequestWithBody(t, []byte(samplePayload), "br")
	_, err := ReadRequestBodyWithPrealloc(req)
	if err == nil {
		t.Fatal("expected error for unsupported encoding, got nil")
	}
	if !strings.Contains(err.Error(), "br") {
		t.Fatalf("error should mention encoding, got %v", err)
	}
}

func TestReadRequestBodyWithPrealloc_RejectsCorruptZstd(t *testing.T) {
	req := newRequestWithBody(t, []byte("not actually zstd"), "zstd")
	_, err := ReadRequestBodyWithPrealloc(req)
	if err == nil {
		t.Fatal("expected error for corrupt zstd body, got nil")
	}
}

func TestReadRequestBodyWithPrealloc_NilBody(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "/v1/responses", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	got, err := ReadRequestBodyWithPrealloc(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil body, got %q", got)
	}
}

func TestReadRequestBodyWithPrealloc_RespectsIdentityEncoding(t *testing.T) {
	req := newRequestWithBody(t, []byte(samplePayload), "identity")
	got, err := ReadRequestBodyWithPrealloc(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(got) != samplePayload {
		t.Fatalf("body mismatch: got %q", got)
	}
}

type trackingReadCloser struct {
	io.Reader
	closeCalls int
}

func (r *trackingReadCloser) Close() error {
	r.closeCalls++
	return nil
}

func TestPeekRequestBodyWithPrealloc_DecodesAndRestoresWireRequest(t *testing.T) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write([]byte(samplePayload)); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}

	originalBody := &trackingReadCloser{Reader: bytes.NewReader(compressed.Bytes())}
	req := newRequestWithBody(t, compressed.Bytes(), "gzip")
	req.Body = originalBody
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	originalLength := req.ContentLength
	originalContentLength := req.Header.Get("Content-Length")

	got, err := PeekRequestBodyWithPrealloc(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(got) != samplePayload {
		t.Fatalf("decoded body mismatch: got %q", got)
	}
	if req.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding changed: %q", req.Header.Get("Content-Encoding"))
	}
	if req.Header.Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type changed: %q", req.Header.Get("Content-Type"))
	}
	if req.ContentLength != originalLength {
		t.Fatalf("ContentLength changed: got %d want %d", req.ContentLength, originalLength)
	}
	if req.Header.Get("Content-Length") != originalContentLength {
		t.Fatalf("Content-Length changed: got %q want %q", req.Header.Get("Content-Length"), originalContentLength)
	}

	restored, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("read restored body: %v", err)
	}
	if !bytes.Equal(restored, compressed.Bytes()) {
		t.Fatalf("wire body mismatch: got %x want %x", restored, compressed.Bytes())
	}
	if err := req.Body.Close(); err != nil {
		t.Fatalf("close restored body: %v", err)
	}
	if originalBody.closeCalls != 1 {
		t.Fatalf("original body close calls: got %d want 1", originalBody.closeCalls)
	}
}

func TestPeekRequestBodyWithPrealloc_PreservesMaxBytesErrorAndClose(t *testing.T) {
	originalBody := &trackingReadCloser{Reader: strings.NewReader("12345")}
	req := httptest.NewRequest(http.MethodPost, "/images/generations", nil)
	req.Body = http.MaxBytesReader(httptest.NewRecorder(), originalBody, 4)
	req.ContentLength = 5

	_, err := PeekRequestBodyWithPrealloc(req)
	if err == nil {
		t.Fatal("expected body limit error")
	}
	var maxErr *http.MaxBytesError
	if !errors.As(err, &maxErr) {
		t.Fatalf("expected MaxBytesError, got %T: %v", err, err)
	}

	_, err = ReadRequestBodyWithPrealloc(req)
	if err == nil {
		t.Fatal("expected replayed body limit error")
	}
	if !errors.As(err, &maxErr) {
		t.Fatalf("expected replayed MaxBytesError, got %T: %v", err, err)
	}
	if err := req.Body.Close(); err != nil {
		t.Fatalf("close replayed body: %v", err)
	}
	if originalBody.closeCalls != 1 {
		t.Fatalf("original body close calls: got %d want 1", originalBody.closeCalls)
	}
}
