package repository

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func enableLocalConnectionPoolPolicy(s *httpUpstreamService) {
	s.poolPolicy = func(context.Context) bool { return true }
}

func newPoolPolicyTestService(t *testing.T, cfg *config.Config, local bool) *httpUpstreamService {
	t.Helper()
	s := NewHTTPUpstream(cfg).(*httpUpstreamService)
	if local {
		enableLocalConnectionPoolPolicy(s)
	}
	t.Cleanup(func() {
		for _, entry := range s.clients {
			entry.client.CloseIdleConnections()
		}
	})
	return s
}

func poolPolicyTestEntry(s *httpUpstreamService, tls bool, proxy string, accountID, groupID int64, concurrency int, profile service.HTTPUpstreamProfile, timeout time.Duration) (*upstreamClientEntry, error) {
	if tls {
		return s.getClientEntryWithTLSResolved(proxy, accountID, groupID, concurrency, &tlsfingerprint.Profile{Name: "synthetic"}, profile, timeout, false, false)
	}
	return s.getClientEntryWithProfileResponseHeaderTimeout(proxy, accountID, groupID, concurrency, profile, timeout, false, false)
}

func TestHTTPUpstreamLocalPoolPolicyScopes(t *testing.T) {
	for _, isolation := range []string{config.ConnectionPoolIsolationProxy, config.ConnectionPoolIsolationAccount, config.ConnectionPoolIsolationAccountProxy} {
		for _, groupID := range []int64{-8, 0, 8} {
			for _, tls := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/group=%d/tls=%v", isolation, groupID, tls), func(t *testing.T) {
					cfg := &config.Config{Gateway: config.GatewayConfig{
						ConnectionPoolIsolation: isolation, MaxIdleConns: 71, MaxIdleConnsPerHost: 59, MaxConnsPerHost: 83,
					}}
					s := newPoolPolicyTestService(t, cfg, true)
					first, err := poolPolicyTestEntry(s, tls, "http://proxy-a:8080", 101, groupID, 3, service.HTTPUpstreamProfileDefault, 0)
					require.NoError(t, err)
					second, err := poolPolicyTestEntry(s, tls, "http://proxy-a:8080", 202, groupID, 5, service.HTTPUpstreamProfileDefault, 0)
					require.NoError(t, err)
					if groupID > 0 || isolation == config.ConnectionPoolIsolationProxy {
						require.Same(t, first, second)
					} else {
						require.NotSame(t, first, second)
					}
					transport := first.client.Transport.(*http.Transport)
					if groupID > 0 || isolation == config.ConnectionPoolIsolationProxy {
						require.Equal(t, 71, transport.MaxIdleConns)
						require.Equal(t, 59, transport.MaxIdleConnsPerHost)
						require.Equal(t, 83, transport.MaxConnsPerHost)
					} else {
						require.Equal(t, 3, transport.MaxIdleConns)
						require.Equal(t, 3, transport.MaxIdleConnsPerHost)
						require.Equal(t, 3, transport.MaxConnsPerHost)
					}
					otherGroup, err := poolPolicyTestEntry(s, tls, "http://proxy-a:8080", 101, 9, 3, service.HTTPUpstreamProfileDefault, 0)
					require.NoError(t, err)
					if isolation == config.ConnectionPoolIsolationProxy {
						require.Same(t, first, otherGroup)
					} else {
						require.NotSame(t, first, otherGroup)
					}
					otherProxy, err := poolPolicyTestEntry(s, tls, "http://proxy-b:8080", 101, groupID, 3, service.HTTPUpstreamProfileDefault, 0)
					require.NoError(t, err)
					require.NotSame(t, first, otherProxy)
					for key := range s.clients {
						require.Contains(t, key, localConnectionPoolNamespace)
					}
				})
			}
		}
	}
}

func TestHTTPUpstreamLocalPoolPolicyTimeoutBuckets(t *testing.T) {
	for _, groupID := range []int64{-3, 0, 8} {
		for _, tls := range []bool{false, true} {
			t.Run(fmt.Sprintf("group=%d/tls=%v", groupID, tls), func(t *testing.T) {
				s := newPoolPolicyTestService(t, &config.Config{Gateway: config.GatewayConfig{ResponseHeaderTimeout: 17}}, true)
				first, err := poolPolicyTestEntry(s, tls, "", 101, groupID, 3, service.HTTPUpstreamProfileDefault, 3*time.Second)
				require.NoError(t, err)
				second, err := poolPolicyTestEntry(s, tls, "", 101, groupID, 3, service.HTTPUpstreamProfileDefault, 9*time.Second)
				require.NoError(t, err)
				if groupID > 0 {
					require.Same(t, first, second)
					require.Equal(t, 17*time.Second, first.client.Transport.(*http.Transport).ResponseHeaderTimeout)
				} else {
					require.NotSame(t, first, second)
					require.Equal(t, 3*time.Second, first.client.Transport.(*http.Transport).ResponseHeaderTimeout)
					require.Equal(t, 9*time.Second, second.client.Transport.(*http.Transport).ResponseHeaderTimeout)
				}
			})
		}
	}
}

func TestHTTPUpstreamLocalPoolPolicyKeepsProfileAndIDEIsolation(t *testing.T) {
	for _, tls := range []bool{false, true} {
		t.Run(fmt.Sprintf("tls=%v", tls), func(t *testing.T) {
			cfg := &config.Config{Gateway: config.GatewayConfig{
				ConnectionPoolIsolation: config.ConnectionPoolIsolationProxy, MaxIdleConns: 71,
				OpenAIResponseHeaderTimeout: 41, ResponseHeaderTimeout: 17,
			}}
			s := newPoolPolicyTestService(t, cfg, true)
			openAI, err := poolPolicyTestEntry(s, tls, "", 101, 8, 3, service.HTTPUpstreamProfileOpenAI, time.Second)
			require.NoError(t, err)
			require.Equal(t, 41*time.Second, openAI.client.Transport.(*http.Transport).ResponseHeaderTimeout)
			first, err := poolPolicyTestEntry(s, tls, "", 101, 8, 3, service.HTTPUpstreamProfileAntigravityIDE, 0)
			require.NoError(t, err)
			second, err := poolPolicyTestEntry(s, tls, "", 202, 8, 5, service.HTTPUpstreamProfileAntigravityIDE, 0)
			require.NoError(t, err)
			require.NotSame(t, first, second)
			require.Equal(t, 3, first.client.Transport.(*http.Transport).MaxConnsPerHost)
			require.Equal(t, 5, second.client.Transport.(*http.Transport).MaxConnsPerHost)
		})
	}
}

func TestHTTPUpstreamLocalPoolPolicyUsesUpstreamGlobalCapacity(t *testing.T) {
	cfg := &config.Config{Gateway: config.GatewayConfig{MaxIdleConns: 71, MaxIdleConnsPerHost: 59, MaxConnsPerHost: 83}}
	s := newPoolPolicyTestService(t, cfg, true)
	input := upstreamPoolPolicyInput{isolation: config.ConnectionPoolIsolationAccountProxy, poolGroupID: 8, protocolMode: upstreamProtocolModeDefault}
	for _, capacity := range []int{83, 97} {
		cfg.Gateway.MaxConnsPerHost = capacity
		base := s.resolvePoolSettings(input.isolation, 3)
		adjusted := s.applyPoolPolicy(true, input, upstreamPoolPolicyResult{settings: base})
		global := s.resolvePoolSettings(input.isolation, 0)
		require.Equal(t, global, adjusted.settings)
		require.Equal(t, capacity, adjusted.settings.maxConnsPerHost)
	}
}
