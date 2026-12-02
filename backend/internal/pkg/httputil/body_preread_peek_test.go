package httputil

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestPeekPrereadBodyBorrowsValidatedBytes(t *testing.T) {
	for _, encoding := range []string{"", "identity", " Identity "} {
		t.Run(encoding, func(t *testing.T) {
			body := []byte(`{"model":"gpt","messages":[]}`)
			ctx, release := WithRequestBodyMemoryBudget(context.Background(), NewBodyMemoryBudget(int64(len(body))))
			defer release()
			if err := ReserveRequestBodyMemory(ctx, int64(len(body))); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
			preread := NewPrereadBody(body)
			req.Body = preread
			req.ContentLength = int64(len(body))
			req.Header.Set("Content-Length", "29")
			req.Header.Set("Content-Type", "application/json")
			if encoding != "" {
				req.Header.Set("Content-Encoding", encoding)
			}
			headers := req.Header.Clone()
			// PrereadBody retains the complete immutable payload, even after a
			// multipart or other sequential reader has consumed some bytes.
			if _, err := preread.Read(make([]byte, 3)); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				got, err := PeekRequestBodyWithPrealloc(req)
				if err != nil || !bytes.Equal(got, body) {
					t.Fatalf("preread peek: body=%q err=%v", got, err)
				}
				if &got[0] != &body[0] || req.Body != preread {
					t.Fatal("peek copied or replaced the validated body")
				}
				if req.ContentLength != int64(len(body)) || !reflect.DeepEqual(req.Header, headers) {
					t.Fatal("peek changed request metadata")
				}
			}
			remaining, err := io.ReadAll(preread)
			if err != nil || !bytes.Equal(remaining, body[3:]) {
				t.Fatalf("peek moved the sequential reader: remaining=%q err=%v", remaining, err)
			}
		})
	}
}

func TestPeekPrereadBodyChecksCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	req.Body = NewPrereadBody([]byte(`{}`))
	if _, err := PeekRequestBodyWithPrealloc(req); !errors.Is(err, context.Canceled) {
		t.Fatalf("preread bypassed context cancellation: %v", err)
	}
}

func TestPeekCompressedPrereadBodyStillDecodes(t *testing.T) {
	body := []byte(`{"model":"gpt"}`)
	var wire bytes.Buffer
	writer := gzip.NewWriter(&wire)
	if _, err := writer.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Body = NewPrereadBody(wire.Bytes())
	req.ContentLength = int64(wire.Len())
	req.Header.Set("Content-Encoding", "gzip")
	got, err := PeekRequestBodyWithPrealloc(req)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("compressed preread bypassed decode: body=%q err=%v", got, err)
	}
	if req.Header.Get("Content-Encoding") != "gzip" || req.ContentLength != int64(wire.Len()) {
		t.Fatal("peek changed compressed metadata")
	}
	replayed, err := io.ReadAll(req.Body)
	if err != nil || !bytes.Equal(replayed, wire.Bytes()) {
		t.Fatalf("peek changed compressed wire bytes: %v", err)
	}
}

func TestPeekPrereadBodyRejectsUnsupportedEncoding(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Body = NewPrereadBody([]byte(`{}`))
	req.Header.Set("Content-Encoding", "unsupported")
	if _, err := PeekRequestBodyWithPrealloc(req); err == nil {
		t.Fatal("preread bypassed unsupported encoding error")
	}
}
