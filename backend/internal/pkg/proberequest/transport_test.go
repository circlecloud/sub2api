package proberequest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestTransportStatusRetriesUseOneSharedBudget(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, 529} {
		for _, retries := range []int{0, 1, 2} {
			t.Run(fmt.Sprintf("%d/retries=%d", status, retries), func(t *testing.T) {
				var physical atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					physical.Add(1)
					w.Header().Set("Retry-After", "5")
					w.WriteHeader(status)
				}))
				defer server.Close()
				ctx, budget := WithBudget(t.Context(), retries+1)
				shared := server.Client()
				client := Client(Client(shared, ctx), ctx)
				for attempt := 0; attempt < retries+2; attempt++ {
					req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, bytes.NewBufferString("sample"))
					if err != nil {
						t.Fatal(err)
					}
					resp, err := client.Do(req)
					if attempt == retries+1 {
						if !errors.Is(err, ErrBudgetExhausted) {
							t.Fatalf("extra attempt was allowed: %v", err)
						}
						break
					}
					if err != nil {
						t.Fatal(err)
					}
					_ = resp.Body.Close()
					actualStatus, headers := budget.LastResponse()
					if actualStatus != status || headers.Get("Retry-After") != "5" {
						t.Fatalf("missing real response metadata: %d %v", actualStatus, headers)
					}
				}
				if int(physical.Load()) != retries+1 || budget.Used() != retries+1 {
					t.Fatalf("retry counts multiplied: physical=%d budget=%d", physical.Load(), budget.Used())
				}
				if Client(shared, t.Context()) != shared {
					t.Fatal("ordinary shared client was changed")
				}
				resp, err := shared.Get(server.URL)
				if err != nil {
					t.Fatal(err)
				}
				_ = resp.Body.Close()
				if int(physical.Load()) != retries+2 || budget.Used() != retries+1 {
					t.Fatal("detection budget affected ordinary requests")
				}
			})
		}
	}
}

func TestTransportRedirectsShareBudget(t *testing.T) {
	for _, limit := range []int{1, 2, 3} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			var physical atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				physical.Add(1)
				http.Redirect(w, r, "/next", http.StatusTemporaryRedirect)
			}))
			defer server.Close()
			ctx, budget := WithBudget(t.Context(), limit)
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, bytes.NewBufferString("same sample"))
			if err != nil {
				t.Fatal(err)
			}
			_, err = Client(server.Client(), ctx).Do(req)
			if !errors.Is(err, ErrBudgetExhausted) || budget.Used() != limit || int(physical.Load()) != limit {
				t.Fatalf("redirect bypassed budget: physical=%d used=%d err=%v", physical.Load(), budget.Used(), err)
			}
		})
	}
}

func TestTransportFreshHTTP1ConnectionAndNoReplay(t *testing.T) {
	var physical atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		physical.Add(1)
		if r.ProtoMajor != 1 || !r.Close {
			t.Errorf("detection must use a fresh HTTP/1 connection: %s close=%v", r.Proto, r.Close)
		}
		if r.URL.Path == "/drop" {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
		_, _ = io.WriteString(w, "HTTP 429 and 529 in a successful body")
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	shared := server.Client()
	base := shared.Transport.(*http.Transport)
	ctx, budget := WithBudget(t.Context(), 2)
	client := Client(shared, ctx)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if status, _ := budget.LastResponse(); status != 200 {
		t.Fatal("status was inferred from response text")
	}
	req, _ = http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/drop", bytes.NewBufferString("sample"))
	_, err = client.Do(req)
	if err == nil || physical.Load() != 2 || budget.Used() != 2 {
		t.Fatalf("transport internally replayed: physical=%d used=%d err=%v", physical.Load(), budget.Used(), err)
	}
	if status, _ := budget.LastResponse(); status != 0 {
		t.Fatal("failed connection reused an earlier HTTP response")
	}
	if base.DisableKeepAlives {
		t.Fatal("shared business transport was mutated")
	}
}

type opaqueTransport func(*http.Request) (*http.Response, error)

func (f opaqueTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestTransportRejectsOpaqueRetriesBeforeSending(t *testing.T) {
	calls := 0
	base := opaqueTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: http.NoBody}, nil
	})
	ctx, budget := WithBudget(t.Context(), 2)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.invalid", nil)
	_, err := Client(&http.Client{Transport: base}, ctx).Do(req)
	if !errors.Is(err, ErrUnsupportedTransport) || calls != 0 || budget.Used() != 0 {
		t.Fatalf("opaque transport pretended to enforce budget: calls=%d used=%d err=%v", calls, budget.Used(), err)
	}
	resp, err := (&http.Client{Transport: WrapTransport(base)}).Get("https://example.invalid")
	if err != nil || calls != 1 {
		t.Fatalf("ordinary transport behavior changed: %v", err)
	}
	_ = resp.Body.Close()
}
