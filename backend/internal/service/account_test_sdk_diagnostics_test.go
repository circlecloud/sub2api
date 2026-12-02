package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
)

type sdkDiagnosticTransport func(*http.Request) (*http.Response, error)

func (f sdkDiagnosticTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func (f sdkDiagnosticTransport) Do(r *http.Request) (*http.Response, error)        { return f(r) }
func (f sdkDiagnosticTransport) DoPlain(r *http.Request, _ string) (*http.Response, error) {
	return f(r)
}
func (f sdkDiagnosticTransport) CloseIdleConnections() {}

type sdkDiagnosticUpstream struct{ f sdkDiagnosticTransport }

func (u sdkDiagnosticUpstream) Do(r *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return u.f(r)
}
func (u sdkDiagnosticUpstream) DoWithTLS(r *http.Request, p string, id int64, n int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(r, p, id, n)
}

func TestAccountTestSDKKiroRaw429(t *testing.T) {
	for _, options := range []bool{false, true} {
		t.Run(fmt.Sprint(options), func(t *testing.T) {
			c, _ := diagnosticTestContext(64 << 10)
			raw := "vendor rate limit\n" + strings.Repeat("x", 20<<10) + "\nend"
			client := kiro.NewClient(kiro.ClientOptions{HTTPClient: &http.Client{Transport: sdkDiagnosticTransport(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 429, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(raw))}, nil
			})}, Endpoints: []kiro.Endpoint{{Name: "test", URL: "https://upstream.invalid/kiro"}}, ExchangeObserver: observeAccountTestExchange})
			var err error
			if options {
				_, err = client.DoWithOptions(c.Request.Context(), "", &kiro.KiroPayload{}, kiro.RequestOptions{})
			} else {
				_, err = client.Do(c.Request.Context(), "", &kiro.KiroPayload{})
			}
			require.ErrorContains(t, err, "HTTP 429")
			require.ErrorContains(t, err, "vendor rate limit")
			event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
			require.Equal(t, 429, event.UpstreamStatusCode)
			require.Equal(t, raw, *event.ErrorResponseBody)
		})
	}
}

func TestAccountTestSDKFireFlyExchanges(t *testing.T) {
	for _, route := range []string{"executor", "plain", "upstream"} {
		for _, limit := range []int64{64, 64 << 10} {
			t.Run(fmt.Sprintf("%s/%d", route, limit), func(t *testing.T) {
				c, _ := diagnosticTestContext(limit)
				raw := "download failed\n" + strings.Repeat("x", 20<<10) + "\nend"
				transport := sdkDiagnosticTransport(func(r *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 503, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(raw))}, nil
				})
				client := NewFireFlyImageClient(sdkDiagnosticUpstream{transport})
				ctx := c.Request.Context()
				if route != "upstream" {
					ctx = withFireFlyHTTPExecutor(ctx, transport)
				}
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://upstream.invalid/download", nil)
				require.NoError(t, err)
				var resp *http.Response
				if route == "plain" {
					resp, err = client.doDownloadHTTPRequest(req, nil, "")
				} else {
					resp, err = client.doHTTPRequest(req, nil, "")
				}
				require.NoError(t, err)
				body, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
				require.Equal(t, raw, string(body))
				event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
				require.Equal(t, 503, event.UpstreamStatusCode)
				require.Equal(t, raw[:min(int64(len(raw)), limit)], *event.ErrorResponseBody)
				require.Equal(t, int64(len(raw)) > limit, event.ErrorResponseBodyTruncated)
			})
		}
	}
}

func TestAccountTestSDKWSHandshakeIsolation(t *testing.T) {
	raw := "handshake refused\n" + strings.Repeat("x", 20<<10) + "\nend"
	transport := sdkDiagnosticTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 429, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(raw))}, nil
	})
	shared := &http.Client{Transport: transport}
	dialer := &coderOpenAIWSClientDialer{proxyClients: map[string]*openAIWSProxyClientEntry{"http://proxy.invalid:80": {client: shared}}}
	// Parallel account tests and ordinary calls use the same immutable client.
	for i := 0; i < 12; i++ {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			c, _ := diagnosticTestContext(64 << 10)
			ctx := c.Request.Context()
			if i%2 == 0 {
				ctx = context.Background()
			}
			_, status, _, err := dialer.Dial(ctx, "wss://upstream.invalid/socket", nil, "http://proxy.invalid:80")
			require.Error(t, err)
			require.Equal(t, 429, status)
			var handshake *openAIWSHandshakeError
			require.ErrorAs(t, err, &handshake)
			require.Equal(t, 1024, len(handshake.Body)) // coder/websocket's diagnostic prefix remains unchanged.
			event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
			if i%2 == 0 {
				require.Nil(t, event.ErrorResponseBody)
			} else {
				require.Equal(t, raw, *event.ErrorResponseBody)
				require.Equal(t, 429, event.UpstreamStatusCode)
			}
			_, ok := shared.Transport.(sdkDiagnosticTransport)
			require.True(t, ok)
		})
	}
}

func TestAccountTestSDKFireFlyNoResponseAndOrdinary(t *testing.T) {
	for _, plain := range []bool{false, true} {
		t.Run(fmt.Sprint(plain), func(t *testing.T) {
			c, _ := diagnosticTestContext(1024)
			sentinel := errors.New("transport unavailable")
			executor := sdkDiagnosticTransport(func(*http.Request) (*http.Response, error) { return nil, sentinel })
			client := NewFireFlyImageClient(nil)
			req := c.Request.WithContext(withFireFlyHTTPExecutor(c.Request.Context(), executor))
			send := client.doHTTPRequest
			if plain {
				send = client.doDownloadHTTPRequest
			}
			resp, err := send(req, nil, "")
			require.Nil(t, resp)
			require.ErrorIs(t, err, sentinel)
			event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
			require.NotNil(t, event.UpstreamResponseReceived)
			require.False(t, *event.UpstreamResponseReceived)
			body := &sdkUnreadableBody{t: t}
			executor = sdkDiagnosticTransport(func(*http.Request) (*http.Response, error) { return &http.Response{StatusCode: 503, Body: body}, nil })
			req = req.WithContext(withFireFlyHTTPExecutor(context.Background(), executor))
			resp, err = send(req, nil, "")
			require.NoError(t, err)
			require.Same(t, body, resp.Body)
		})
	}
}

func TestAccountTestSDKWSNoResponseAndUpgrade(t *testing.T) {
	c, d := diagnosticTestContext(1024)
	sentinel := errors.New("dial unavailable")
	transport := accountTestWSHandshakeTransport{base: sdkDiagnosticTransport(func(*http.Request) (*http.Response, error) { return nil, sentinel })}
	resp, err := transport.RoundTrip(c.Request)
	require.Nil(t, resp)
	require.ErrorIs(t, err, sentinel)
	event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
	require.NotNil(t, event.UpstreamResponseReceived)
	require.False(t, *event.UpstreamResponseReceived)
	require.Zero(t, event.UpstreamStatusCode)
	d.current = nil
	body := &sdkUnreadableBody{t: t}
	transport.base = sdkDiagnosticTransport(func(*http.Request) (*http.Response, error) { return &http.Response{StatusCode: 101, Body: body}, nil })
	resp, err = transport.RoundTrip(c.Request)
	require.NoError(t, err)
	require.Same(t, body, resp.Body)
	require.NotNil(t, d.current)
	require.Equal(t, 101, d.current.status)
}

func TestAccountTestSDKProxySecrets(t *testing.T) {
	for _, route := range []string{"kiro", "firefly", "plain", "ws"} {
		t.Run(route, func(t *testing.T) {
			c, _ := diagnosticTestContext(4096)
			proxy := "http://test-proxy-user:test-proxy-password@proxy.invalid:80"
			raw := "denied test-proxy-user and test-proxy-password"
			send := sdkDiagnosticTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 407, Body: io.NopCloser(strings.NewReader(raw))}, nil
			})
			req := c.Request.WithContext(withFireFlyHTTPExecutor(c.Request.Context(), send))
			var resp *http.Response
			var err error
			switch route {
			case "kiro":
				resp, err = kiroAccountTestExchangeObserver(proxy)(req, func() (*http.Response, error) { return send(req) })
			case "firefly":
				resp, err = NewFireFlyImageClient(nil).doHTTPRequest(req, nil, proxy)
			case "plain":
				resp, err = NewFireFlyImageClient(nil).doDownloadHTTPRequest(req, nil, proxy)
			case "ws":
				resp, err = (accountTestWSHandshakeTransport{base: send, proxyURL: proxy}).RoundTrip(req)
			}
			require.NoError(t, err)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, raw, string(body))
			require.NoError(t, resp.Body.Close())
			event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
			require.Equal(t, "denied [REDACTED] and [REDACTED]", *event.ErrorResponseBody)
		})
	}
}

func TestAccountTestSDKWSBlockedHandshake(t *testing.T) {
	for _, cancelRequest := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelRequest), func(t *testing.T) {
			c, _ := diagnosticTestContext(4096)
			ctx, cancel := context.WithCancel(c.Request.Context())
			defer cancel()
			reader, writer := io.Pipe()
			defer writer.Close()
			started := make(chan struct{})
			go func() { _, _ = writer.Write([]byte("partial failure")); close(started) }()
			transport := accountTestWSHandshakeTransport{base: sdkDiagnosticTransport(func(*http.Request) (*http.Response, error) { return &http.Response{StatusCode: 429, Body: reader}, nil })}
			done := make(chan error, 1)
			go func() {
				resp, err := transport.RoundTrip(c.Request.WithContext(ctx))
				if resp != nil {
					_ = resp.Body.Close()
				}
				done <- err
			}()
			<-started
			if cancelRequest {
				cancel()
			}
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(5 * time.Second):
				t.Fatal("handshake capture did not release blocked body")
			}
			event := withAccountTestDiagnostics(c, TestEvent{Type: "error"})
			require.Equal(t, 429, event.UpstreamStatusCode)
			require.Equal(t, "partial failure", *event.ErrorResponseBody)
			require.True(t, event.ErrorResponseBodyTruncated)
		})
	}
}

type sdkUnreadableBody struct{ t *testing.T }

func (b *sdkUnreadableBody) Read([]byte) (int, error) {
	b.t.Fatal("upgraded connection must not be read")
	return 0, io.EOF
}
func (b *sdkUnreadableBody) Close() error { return nil }
