package repository

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestHTTPUpstreamProbeBudgetThreeSlots(t *testing.T) {
	for _, status := range []int{429, 529} {
		for _, retries := range []int{0, 1, 2} {
			for _, withTLS := range []bool{false, true} {
				t.Run(fmt.Sprintf("status=%d/retries=%d/tls=%v", status, retries, withTLS), func(t *testing.T) {
					var physical atomic.Int32
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						physical.Add(1)
						w.Header().Set("Retry-After", "2")
						w.WriteHeader(status)
					}))
					defer server.Close()
					upstream := NewHTTPUpstream(nil)
					for sample := 0; sample < 3; sample++ {
						ctx, budget := proberequest.WithBudget(t.Context(), 1+retries)
						for attempt := 0; attempt < retries+2; attempt++ {
							req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader("same sample"))
							require.NoError(t, err)
							var resp *http.Response
							if withTLS {
								resp, err = upstream.DoWithTLS(req, "", 17, 1, &tlsfingerprint.Profile{Name: "plain-http"})
							} else {
								resp, err = upstream.Do(req, "", 17, 1)
							}
							if attempt == retries+1 {
								require.ErrorIs(t, err, proberequest.ErrBudgetExhausted)
								continue
							}
							require.NoError(t, err)
							require.Equal(t, status, resp.StatusCode)
							require.NoError(t, resp.Body.Close())
							actual, headers := budget.LastResponse()
							require.Equal(t, status, actual)
							require.Equal(t, "2", headers.Get("Retry-After"))
						}
						require.Equal(t, 1+retries, budget.Used())
					}
					require.EqualValues(t, 3*(1+retries), physical.Load(), "the next physical send must be refused")
				})
			}
		}
	}
}

func TestHTTPUpstreamProbeDisablesReconnectOnlyForDetection(t *testing.T) {
	for _, detection := range []bool{false, true} {
		t.Run(fmt.Sprint(detection), func(t *testing.T) {
			var physical atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				physical.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				conn, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					_ = conn.Close()
				}
			}))
			defer server.Close()
			ctx := t.Context()
			var budget *proberequest.Budget
			if detection {
				ctx, budget = proberequest.WithBudget(ctx, 3)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader("replayable sample"))
			require.NoError(t, err)
			_, err = NewHTTPUpstream(nil).Do(req, "", 3, 1)
			require.Error(t, err)
			if detection {
				require.EqualValues(t, 1, physical.Load())
				require.Equal(t, 1, budget.Used())
				require.Equal(t, 2, budget.Remaining())
			} else {
				require.EqualValues(t, 2, physical.Load(), "ordinary requests retain reconnect replay")
			}
		})
	}
}

func TestHTTPUpstreamProbeRedirectsShareBudget(t *testing.T) {
	var physical atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		physical.Add(1)
		http.Redirect(w, r, "/again", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	ctx, budget := proberequest.WithBudget(t.Context(), 2)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader("sample"))
	require.NoError(t, err)
	_, err = NewHTTPUpstream(nil).Do(req, "", 4, 1)
	require.ErrorIs(t, err, proberequest.ErrBudgetExhausted)
	require.Equal(t, 2, budget.Used())
	require.EqualValues(t, 2, physical.Load())
}

func TestHTTPUpstreamProbeDoesNotChangeBusinessHTTP2Health(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer proxy.Close()
	cfg := &config.Config{Gateway: config.GatewayConfig{OpenAIHTTP2: config.GatewayOpenAIHTTP2Config{
		Enabled: true, AllowProxyFallbackToHTTP1: true, FallbackErrorThreshold: 3,
	}}}
	svc := NewHTTPUpstream(cfg).(*httpUpstreamService)
	svc.recordOpenAIHTTP2Failure(service.HTTPUpstreamProfileOpenAI, upstreamProtocolModeOpenAIH2, proxy.URL, errors.New("http2: protocol error"))
	state := svc.getOrCreateOpenAIHTTP2FallbackState(proxy.URL)
	ctx, _ := proberequest.WithBudget(service.WithHTTPUpstreamProfile(t.Context(), service.HTTPUpstreamProfileOpenAI), 2)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://upstream.example/probe", strings.NewReader("sample"))
	require.NoError(t, err)
	resp, err := svc.Do(req, proxy.URL, 8, 1)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	state.mu.Lock()
	require.Equal(t, 1, state.errorCount, "an HTTP/1 detection success must not reset business HTTP/2 failures")
	state.mu.Unlock()
	entry, err := svc.getClientEntry(proxy.URL, 8, 1, service.HTTPUpstreamProfileOpenAI, false, false)
	require.NoError(t, err)
	entry.client.Transport.(*http.Transport).DialContext = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("http2: protocol error")
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, "http://upstream.example/probe", strings.NewReader("sample"))
	require.NoError(t, err)
	_, err = svc.Do(req, proxy.URL, 8, 1)
	require.Error(t, err)
	state.mu.Lock()
	require.Equal(t, 1, state.errorCount, "an HTTP/1 detection error must not increase business HTTP/2 failures")
	state.mu.Unlock()
	require.Zero(t, atomic.LoadInt64(&entry.inFlight))
}

func TestHTTPUpstreamProbeGrokFallbackPreservesRealStatus(t *testing.T) {
	for _, status := range []int{429, 529} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var physical atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				physical.Add(1)
				if r.Host == grokCLIProxyHost {
					w.WriteHeader(http.StatusForbidden)
					_, _ = io.WriteString(w, "Access denied")
					return
				}
				w.Header().Set("Retry-After", "9")
				w.WriteHeader(status)
			}))
			defer server.Close()
			svc := NewHTTPUpstream(nil).(*httpUpstreamService)
			entry, err := svc.getClientEntry("", 77, 1, false, false)
			require.NoError(t, err)
			transport := server.Client().Transport.(*http.Transport).Clone()
			transport.TLSClientConfig.ServerName = server.Certificate().DNSNames[0]
			transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
			}
			entry.client.Transport = transport
			ctx, budget := proberequest.WithBudget(t.Context(), 2)
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+grokCLIProxyHost+"/v1/chat/completions", strings.NewReader(`{"model":"grok-4"}`))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer fixture")
			resp, err := svc.Do(req, "", 77, 1)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.Equal(t, status, resp.StatusCode)
			proberequest.ObserveResponse(ctx, &http.Response{StatusCode: http.StatusForbidden})
			actual, headers := budget.LastResponse()
			require.Equal(t, status, actual)
			require.Equal(t, "9", headers.Get("Retry-After"))
			require.Equal(t, 2, budget.Used())
			require.EqualValues(t, 2, physical.Load())
		})
	}
}
