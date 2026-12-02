package repository

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestHTTPUpstreamPoolPolicyDefaultReturnsUpstreamResult(t *testing.T) {
	s := NewHTTPUpstream(nil).(*httpUpstreamService)
	upstream := upstreamPoolPolicyResult{
		cacheKey: "future-upstream-key", poolKey: "future-upstream-pool",
		settings: poolSettings{maxIdleConns: 17, maxIdleConnsPerHost: 19, maxConnsPerHost: 23, responseHeaderTimeout: 29 * time.Second},
	}
	input := upstreamPoolPolicyInput{poolGroupID: 8, responseHeaderTimeout: time.Second}
	require.Equal(t, upstream, s.applyPoolPolicy(false, input, upstream))
	require.False(t, bool(s.requestPoolPolicy(nil)))
}

func TestHTTPUpstreamPoolPolicyDefaultIgnoresGroupAndTimeout(t *testing.T) {
	for _, isolation := range []string{config.ConnectionPoolIsolationProxy, config.ConnectionPoolIsolationAccount, config.ConnectionPoolIsolationAccountProxy} {
		for _, tls := range []bool{false, true} {
			for _, explicitFalse := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/tls=%v/false-reader=%v", isolation, tls, explicitFalse), func(t *testing.T) {
					cfg := &config.Config{Gateway: config.GatewayConfig{
						ConnectionPoolIsolation: isolation, ResponseHeaderTimeout: 17,
						MaxIdleConns: 71, MaxIdleConnsPerHost: 59, MaxConnsPerHost: 83,
					}}
					s := newPoolPolicyTestService(t, cfg, false)
					if explicitFalse {
						s.poolPolicy = func(context.Context) bool { return false }
					}
					first, err := poolPolicyTestEntry(s, tls, "http://proxy-a:8080", 101, 8, 3, service.HTTPUpstreamProfileDefault, 3*time.Second)
					require.NoError(t, err)
					second, err := poolPolicyTestEntry(s, tls, "http://proxy-a:8080", 202, 8, 5, service.HTTPUpstreamProfileDefault, 9*time.Second)
					require.NoError(t, err)
					if isolation == config.ConnectionPoolIsolationProxy {
						require.Same(t, first, second)
					} else {
						require.NotSame(t, first, second)
						require.Equal(t, 3, first.client.Transport.(*http.Transport).MaxIdleConns)
						require.Equal(t, 3, first.client.Transport.(*http.Transport).MaxIdleConnsPerHost)
						require.Equal(t, 3, first.client.Transport.(*http.Transport).MaxConnsPerHost)
						require.Equal(t, 5, second.client.Transport.(*http.Transport).MaxIdleConns)
						require.Equal(t, 5, second.client.Transport.(*http.Transport).MaxIdleConnsPerHost)
						require.Equal(t, 5, second.client.Transport.(*http.Transport).MaxConnsPerHost)
					}
					for _, groupID := range []int64{-1, 0, 9} {
						again, err := poolPolicyTestEntry(s, tls, "http://proxy-a:8080", 101, groupID, 3, service.HTTPUpstreamProfileDefault, 11*time.Second)
						require.NoError(t, err)
						require.Same(t, first, again)
					}
					settings := s.resolvePoolSettings(isolation, 3)
					key := buildCacheKey(isolation, "http://proxy-a:8080", 101, upstreamProtocolModeDefault)
					poolKey := buildPoolKey(settings, upstreamProtocolModeDefault)
					if tls {
						key, poolKey = "tls:"+key, poolKey+":tls"
					}
					require.Same(t, first, s.clients[key])
					require.Equal(t, poolKey, first.poolKey)
					require.Equal(t, 17*time.Second, first.client.Transport.(*http.Transport).ResponseHeaderTimeout)
				})
			}
		}
	}
}

func TestHTTPUpstreamPoolPolicyDefaultPreservesProfileTimeout(t *testing.T) {
	for _, tls := range []bool{false, true} {
		for _, tc := range []struct {
			profile service.HTTPUpstreamProfile
			want    time.Duration
		}{
			{service.HTTPUpstreamProfileDefault, 17 * time.Second},
			{service.HTTPUpstreamProfileLongStream, 17 * time.Second},
			{service.HTTPUpstreamProfileOpenAI, 41 * time.Second},
			{service.HTTPUpstreamProfileGrok, 43 * time.Second},
		} {
			t.Run(fmt.Sprintf("%s/tls=%v", tc.profile, tls), func(t *testing.T) {
				cfg := &config.Config{Gateway: config.GatewayConfig{ResponseHeaderTimeout: 17, OpenAIResponseHeaderTimeout: 41, GrokResponseHeaderTimeout: 43}}
				s := newPoolPolicyTestService(t, cfg, false)
				first, err := poolPolicyTestEntry(s, tls, "", 101, 8, 3, tc.profile, time.Second)
				require.NoError(t, err)
				again, err := poolPolicyTestEntry(s, tls, "", 101, 9, 3, tc.profile, 2*time.Second)
				require.NoError(t, err)
				require.Same(t, first, again)
				require.Equal(t, tc.want, first.client.Transport.(*http.Transport).ResponseHeaderTimeout)
			})
		}
	}
}

func TestHTTPUpstreamPoolPolicySwitchKeepsNamespacedEntries(t *testing.T) {
	for _, isolation := range []string{config.ConnectionPoolIsolationProxy, config.ConnectionPoolIsolationAccount, config.ConnectionPoolIsolationAccountProxy} {
		for _, tls := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/tls=%v", isolation, tls), func(t *testing.T) {
				var enabled atomic.Bool
				s := newPoolPolicyTestService(t, &config.Config{Gateway: config.GatewayConfig{ConnectionPoolIsolation: isolation}}, false)
				s.poolPolicy = func(context.Context) bool { return enabled.Load() }
				original, err := poolPolicyTestEntry(s, tls, "", 101, 0, 3, service.HTTPUpstreamProfileDefault, 0)
				require.NoError(t, err)
				enabled.Store(true)
				local, err := poolPolicyTestEntry(s, tls, "", 101, 0, 3, service.HTTPUpstreamProfileDefault, 0)
				require.NoError(t, err)
				require.NotSame(t, original, local)
				require.Len(t, s.clients, 2)
				enabled.Store(false)
				again, err := poolPolicyTestEntry(s, tls, "", 101, 0, 3, service.HTTPUpstreamProfileDefault, 0)
				require.NoError(t, err)
				require.Same(t, original, again)
				enabled.Store(true)
				again, err = poolPolicyTestEntry(s, tls, "", 101, 0, 3, service.HTTPUpstreamProfileDefault, 0)
				require.NoError(t, err)
				require.Same(t, local, again)
			})
		}
	}
}

func TestHTTPUpstreamPoolPolicySharesCacheLimitAndIdleEviction(t *testing.T) {
	for _, tls := range []bool{false, true} {
		t.Run(fmt.Sprintf("tls=%v", tls), func(t *testing.T) {
			s := newPoolPolicyTestService(t, &config.Config{Gateway: config.GatewayConfig{MaxUpstreamClients: 2, ClientIdleTTLSeconds: 1}}, false)
			acquire := func(account int64, local upstreamPoolPolicySnapshot) (*upstreamClientEntry, error) {
				if tls {
					return s.getClientEntryWithTLSResolved("", account, 8, 3, &tlsfingerprint.Profile{Name: "synthetic"}, service.HTTPUpstreamProfileDefault, 0, true, true, local)
				}
				return s.getClientEntryWithProfileResponseHeaderTimeout("", account, 8, 3, service.HTTPUpstreamProfileDefault, 0, true, true, local)
			}
			original, err := acquire(101, false)
			require.NoError(t, err)
			local, err := acquire(101, true)
			require.NoError(t, err)
			_, err = acquire(202, false)
			require.ErrorIs(t, err, errUpstreamClientLimitReached)
			require.Len(t, s.clients, 2)
			atomic.StoreInt64(&original.lastUsed, time.Now().Add(-time.Minute).UnixNano())
			atomic.StoreInt64(&local.lastUsed, time.Now().Add(-time.Minute).UnixNano())
			s.mu.Lock()
			s.evictIdleLocked(time.Now())
			s.mu.Unlock()
			require.Len(t, s.clients, 2, "both policies keep active entries")
			atomic.AddInt64(&original.inFlight, -1)
			s.mu.Lock()
			s.evictIdleLocked(time.Now())
			s.mu.Unlock()
			require.Len(t, s.clients, 1)
			require.True(t, hasEntry(s, local))
			_, err = acquire(202, false)
			require.NoError(t, err)
			require.Len(t, s.clients, 2)
		})
	}
}

func TestHTTPUpstreamPoolPolicyReadsOnceAcrossEntryAndReconnect(t *testing.T) {
	for _, path := range []string{"http", "tls", "tls-nil", "tls-plain-http"} {
		t.Run(path, func(t *testing.T) {
			s := newPoolPolicyTestService(t, nil, false)
			var reads atomic.Int32
			s.poolPolicy = func(context.Context) bool { return reads.Add(1) == 1 }
			var entry *upstreamClientEntry
			var err error
			profile := &tlsfingerprint.Profile{Name: "synthetic"}
			if path == "tls" {
				entry, err = s.getClientEntryWithTLSResolved("", 101, 8, 3, profile, service.HTTPUpstreamProfileDefault, 0, false, false, true)
			} else {
				entry, err = s.getClientEntryWithProfileResponseHeaderTimeout("", 101, 8, 3, service.HTTPUpstreamProfileDefault, 0, false, false, true)
			}
			require.NoError(t, err)
			var attempts atomic.Int32
			entry.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if attempts.Add(1) == 1 {
					return nil, &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
			})
			ctx := service.WithHTTPUpstreamPoolGroupID(t.Context(), 8)
			target := "https://synthetic.invalid/"
			if path == "tls-plain-http" {
				target = "http://synthetic.invalid/"
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader("replay"))
			require.NoError(t, err)
			var resp *http.Response
			switch path {
			case "http":
				resp, err = s.Do(req, "", 101, 3)
			case "tls-nil":
				resp, err = s.DoWithTLS(req, "", 101, 3, nil)
			default:
				resp, err = s.DoWithTLS(req, "", 101, 3, profile)
			}
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.EqualValues(t, 1, reads.Load())
			require.EqualValues(t, 2, attempts.Load())
			require.Zero(t, atomic.LoadInt64(&entry.inFlight))
			require.Len(t, s.clients, 1)
		})
	}
}

func TestHTTPUpstreamPoolPolicyTLSProbeUsesOneSnapshot(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("local=%v", enabled), func(t *testing.T) {
			var physical atomic.Int32
			proxy := newLocalTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				physical.Add(1)
				http.Error(w, "synthetic CONNECT failure", http.StatusBadGateway)
			}))
			defer proxy.Close()
			s := newPoolPolicyTestService(t, &config.Config{Gateway: config.GatewayConfig{MaxIdleConns: 71, MaxConnsPerHost: 83, ResponseHeaderTimeout: 17}}, false)
			var reads atomic.Int32
			s.poolPolicy = func(context.Context) bool { reads.Add(1); return enabled }
			ctx, budget := proberequest.WithBudget(service.WithHTTPUpstreamPoolGroupID(t.Context(), 8), 1)
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://synthetic.invalid/probe", strings.NewReader("sample"))
			require.NoError(t, err)
			profile := &tlsfingerprint.Profile{Name: "synthetic", ALPNProtocols: []string{"h2", "http/1.1"}}
			_, err = s.DoWithTLS(req, proxy.URL, 101, 3, profile)
			require.Error(t, err)
			require.EqualValues(t, 1, reads.Load())
			require.EqualValues(t, 1, physical.Load())
			require.Equal(t, 1, budget.Used())
			require.Equal(t, []string{"h2", "http/1.1"}, profile.ALPNProtocols)
			require.Len(t, s.clients, 1)
			for key, entry := range s.clients {
				require.Equal(t, enabled, strings.Contains(key, localConnectionPoolNamespace))
				require.Zero(t, atomic.LoadInt64(&entry.inFlight))
				want := 3
				if enabled {
					want = 83
				}
				require.Equal(t, want, entry.client.Transport.(*http.Transport).MaxConnsPerHost)
			}
		})
	}
}

func TestHTTPUpstreamPoolPolicySwitchKeepsStreamingBody(t *testing.T) {
	finish := make(chan struct{})
	var finishOnce sync.Once
	finishStream := func() { finishOnce.Do(func() { close(finish) }) }
	defer finishStream()
	server := newLocalTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/stream" {
			_, _ = io.WriteString(w, "ok")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: before\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-finish:
			_, _ = io.WriteString(w, "data: after\n\n")
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	// Close the stream before closing the server even when an assertion fails.
	defer finishStream()
	var enabled atomic.Bool
	s := newPoolPolicyTestService(t, nil, false)
	s.poolPolicy = func(context.Context) bool { return enabled.Load() }
	ctx := service.WithHTTPUpstreamPoolGroupID(t.Context(), 8)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/stream", nil)
	require.NoError(t, err)
	resp, err := s.Do(req, "", 101, 3)
	require.NoError(t, err)
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	line, err := reader.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "data: before\n", line)
	original, err := poolPolicyTestEntry(s, false, "", 101, 8, 3, service.HTTPUpstreamProfileDefault, 0)
	require.NoError(t, err)
	transport := original.client.Transport
	require.EqualValues(t, 1, atomic.LoadInt64(&original.inFlight))
	enabled.Store(true)
	localReq, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/normal", nil)
	require.NoError(t, err)
	localResp, err := s.Do(localReq, "", 202, 5)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, localResp.Body)
	require.NoError(t, err)
	require.NoError(t, localResp.Body.Close())
	require.Len(t, s.clients, 2)
	require.Same(t, transport, original.client.Transport)
	enabled.Store(false)
	again, err := poolPolicyTestEntry(s, false, "", 101, 8, 3, service.HTTPUpstreamProfileDefault, 0)
	require.NoError(t, err)
	require.Same(t, original, again)
	finishStream()
	rest, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Contains(t, string(rest), "data: after")
	require.NoError(t, resp.Body.Close())
	require.Zero(t, atomic.LoadInt64(&original.inFlight))
}

// The real settings service and production provider use only these in-memory
// settings and loopback HTTP endpoints in the integration below.
type poolPolicyMemorySettingRepo struct {
	service.SettingRepository
	mu       sync.Mutex
	values   map[string]string
	writeErr error
}

func (r *poolPolicyMemorySettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	value, ok := r.values[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return value, nil
}

func (r *poolPolicyMemorySettingRepo) GetAll(context.Context) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make(map[string]string, len(r.values))
	for key, value := range r.values {
		result[key] = value
	}
	return result, nil
}

func (r *poolPolicyMemorySettingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	all, err := r.GetAll(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[string]string)
	for _, key := range keys {
		if value, ok := all[key]; ok {
			result[key] = value
		}
	}
	return result, nil
}

func (r *poolPolicyMemorySettingRepo) SetMultiple(_ context.Context, values map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.writeErr != nil {
		return r.writeErr
	}
	if r.values == nil {
		r.values = make(map[string]string)
	}
	for key, value := range values {
		r.values[key] = value
	}
	return nil
}

func TestHTTPUpstreamPoolPolicySettingServiceChangesRealPoolReuse(t *testing.T) {
	server := newLocalTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.RemoteAddr)
	}))
	defer server.Close()
	cfg := &config.Config{Gateway: config.GatewayConfig{ConnectionPoolIsolation: config.ConnectionPoolIsolationAccountProxy, MaxConnsPerHost: 83}}
	repo := &poolPolicyMemorySettingRepo{}
	settings := service.NewSettingService(repo, cfg)
	s := ProvideHTTPUpstream(cfg, settings).(*httpUpstreamService)
	t.Cleanup(func() {
		for _, entry := range s.clients {
			entry.client.CloseIdleConnections()
		}
	})
	request := func(accountID int64, concurrency int) string {
		t.Helper()
		ctx := service.WithHTTPUpstreamPoolGroupID(t.Context(), 8)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		require.NoError(t, err)
		resp, err := s.Do(req, "", accountID, concurrency)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		return string(body)
	}
	first, second := request(101, 3), request(202, 5)
	require.NotEqual(t, first, second, "default accounts use distinct real sockets")
	require.NoError(t, settings.UpdateSettings(t.Context(), &service.SystemSettings{ConnectionPoolGroupSharingEnabled: true}))
	sharedFirst, sharedSecond := request(101, 3), request(202, 5)
	require.Equal(t, sharedFirst, sharedSecond, "saved local mode shares the real HTTP connection")
	require.NotEqual(t, first, sharedFirst)
	require.NoError(t, settings.UpdateSettings(t.Context(), &service.SystemSettings{ConnectionPoolGroupSharingEnabled: false}))
	require.Equal(t, first, request(101, 3))
	require.Equal(t, second, request(202, 5))
	repo.mu.Lock()
	repo.writeErr = errors.New("synthetic write failure")
	repo.mu.Unlock()
	require.Error(t, settings.UpdateSettings(t.Context(), &service.SystemSettings{ConnectionPoolGroupSharingEnabled: true}))
	require.Equal(t, first, request(101, 3), "failed save keeps the last successful policy")
	repo.mu.Lock()
	repo.writeErr = nil
	repo.mu.Unlock()
	require.NoError(t, settings.UpdateSettings(t.Context(), &service.SystemSettings{ConnectionPoolGroupSharingEnabled: true}))
	cold := ProvideHTTPUpstream(cfg, service.NewSettingService(repo, cfg)).(*httpUpstreamService)
	defer func() {
		for _, entry := range cold.clients {
			entry.client.CloseIdleConnections()
		}
	}()
	require.True(t, bool(cold.requestPoolPolicy(nil)), "production provider warms the saved setting")
	nilDependency := ProvideHTTPUpstream(cfg, nil).(*httpUpstreamService)
	require.False(t, bool(nilDependency.requestPoolPolicy(nil)))
}
