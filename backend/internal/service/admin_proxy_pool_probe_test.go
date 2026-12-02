//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type adminProxyProbeFunc func(context.Context, string) (*ProxyExitInfo, int64, error)

func (f adminProxyProbeFunc) ProbeProxy(ctx context.Context, raw string) (*ProxyExitInfo, int64, error) {
	return f(ctx, raw)
}

type adminProxyLatencyMemory struct{ info *ProxyLatencyInfo }

func (c *adminProxyLatencyMemory) GetProxyLatencies(context.Context, []int64) (map[int64]*ProxyLatencyInfo, error) {
	return map[int64]*ProxyLatencyInfo{9: c.info}, nil
}
func (c *adminProxyLatencyMemory) SetProxyLatency(_ context.Context, _ int64, info *ProxyLatencyInfo) error {
	c.info = info
	return nil
}

func adminProbePoolService(members []ProxyPoolMember) *adminServiceImpl {
	pool := &Proxy{ID: 9, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin, PoolCandidateEnabledSet: true}
	return &adminServiceImpl{proxyRepo: &proxyRepoStub{proxy: pool}, proxyResolver: NewProxyResolver(&proxyResolverMemberRepoStub{members: members})}
}
func adminProbeMember(raw, scheme string) ProxyPoolMember {
	return ProxyPoolMember{ID: 1, ProxyID: 9, NormalizedURL: raw, Scheme: scheme, Enabled: true, Status: ProxyPoolMemberStatusActive, Weight: 1}
}

func TestAdminProxyPoolProbeRejectsUnsafeMembers(t *testing.T) {
	for _, tc := range []struct{ name, raw, scheme string }{
		{"empty", "", "http"}, {"direct", "direct://", "direct"}, {"direct scheme", "http://localhost:80", "direct"},
		{"malformed", "http://user:secret@%zz:80", "http"}, {"missing host", "http://:80", "http"},
		{"bad port", "http://localhost:65536", "http"}, {"zero port", "http://localhost:0", "http"},
		{"unsupported", "ftp://localhost:80", "ftp"}, {"invalid ss", "ss://unknown:secret@localhost:80", "ss"},
		{"path", "http://localhost:80/path", "http"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := adminProbePoolService([]ProxyPoolMember{adminProbeMember(tc.raw, tc.scheme)})
			calls := 0
			svc.proxyProber = adminProxyProbeFunc(func(context.Context, string) (*ProxyExitInfo, int64, error) {
				calls++
				return &ProxyExitInfo{IP: "unexpected"}, 1, nil
			})
			result, err := svc.TestProxy(context.Background(), 9)
			require.NoError(t, err)
			require.False(t, result.Success)
			require.NotContains(t, result.Message, "secret")
			quality, err := svc.CheckProxyQuality(context.Background(), 9)
			require.NoError(t, err)
			require.Equal(t, 1, quality.FailedCount)
			require.Len(t, quality.Items, 1)
			require.Zero(t, calls)
		})
	}
}

func TestAdminProxyPoolProbeUnavailableReplacesSnapshot(t *testing.T) {
	for _, mode := range []string{"empty", "disabled", "cooldown", "resolver missing", "candidate empty", "repository error"} {
		for _, quality := range []bool{false, true} {
			t.Run(mode+map[bool]string{false: "/connectivity", true: "/quality"}[quality], func(t *testing.T) {
				member := adminProbeMember("http://localhost:8080", "http")
				svc := adminProbePoolService(nil)
				switch mode {
				case "disabled":
					member.Enabled = false
					svc = adminProbePoolService([]ProxyPoolMember{member})
				case "cooldown":
					until := time.Now().Add(time.Hour)
					member.DisabledUntil = &until
					svc = adminProbePoolService([]ProxyPoolMember{member})
				case "resolver missing":
					svc.proxyResolver = nil
				case "candidate empty":
					svc.proxyRepo.(*proxyRepoStub).proxy.PoolCandidateEnabled = true
					svc.proxyResolver.candidates = &proxyResolverCandidateSource{}
				case "repository error":
					svc.proxyResolver = NewProxyResolver(&proxyResolverMemberRepoStub{err: errors.New("ss://method:secret@host:80")})
				}
				latency := int64(20)
				score := 100
				cache := &adminProxyLatencyMemory{info: &ProxyLatencyInfo{Success: true, LatencyMs: &latency, IPAddress: "old-ip", Country: "old-country", City: "old-city", QualityStatus: "pass", QualityScore: &score}}
				svc.proxyLatencyCache = cache
				svc.proxyProber = adminProxyProbeFunc(func(context.Context, string) (*ProxyExitInfo, int64, error) {
					t.Fatal("unavailable pool must not probe")
					return nil, 0, nil
				})
				if quality {
					result, err := svc.CheckProxyQuality(context.Background(), 9)
					require.NoError(t, err)
					require.Equal(t, 1, result.FailedCount)
					require.Empty(t, result.ExitIP)
				} else {
					result, err := svc.TestProxy(context.Background(), 9)
					require.NoError(t, err)
					require.False(t, result.Success)
				}
				require.False(t, cache.info.Success)
				require.Nil(t, cache.info.LatencyMs)
				require.Empty(t, cache.info.IPAddress)
				require.Empty(t, cache.info.Country)
				require.Empty(t, cache.info.City)
				require.NotEqual(t, "pass", cache.info.QualityStatus)
				require.NotContains(t, cache.info.Message, "secret")
			})
		}
	}
}

func TestAdminProxyPoolProbeUsesMemberAndPreservesSingleProxy(t *testing.T) {
	for _, protocol := range []string{"ss", "http", "direct"} {
		t.Run(protocol, func(t *testing.T) {
			p := &Proxy{ID: 9, Protocol: protocol, Host: "localhost", Port: 8388, Username: "aes-128-gcm", Password: "p@ss:word"}
			want := p.URL()
			svc := &adminServiceImpl{proxyRepo: &proxyRepoStub{proxy: p}}
			for _, pool := range []bool{false, true} {
				if pool {
					if protocol == "direct" {
						continue
					}
					svc = adminProbePoolService([]ProxyPoolMember{adminProbeMember(want, protocol)})
				}
				calls := 0
				svc.proxyProber = adminProxyProbeFunc(func(_ context.Context, raw string) (*ProxyExitInfo, int64, error) {
					calls++
					require.Equal(t, want, raw)
					return &ProxyExitInfo{IP: "192.0.2.1"}, 2, nil
				})
				result, err := svc.TestProxy(context.Background(), 9)
				require.NoError(t, err)
				require.True(t, result.Success)
				require.Equal(t, 1, calls)
				svc.proxyQualityProbeTargets = []proxyQualityTarget{}
				quality, err := svc.CheckProxyQuality(context.Background(), 9)
				require.NoError(t, err)
				require.Equal(t, 1, quality.PassedCount)
				require.Equal(t, 2, calls)
			}
		})
	}
}

func TestAdminProxyProbeErrorsRedacted(t *testing.T) {
	svc := adminProbePoolService([]ProxyPoolMember{adminProbeMember("ss://aes-128-gcm:secret@localhost:8388", "ss")})
	svc.proxyProber = adminProxyProbeFunc(func(context.Context, string) (*ProxyExitInfo, int64, error) {
		return nil, 0, errors.New("ss://aes-128-gcm:secret@localhost:8388")
	})
	result, err := svc.TestProxy(context.Background(), 9)
	require.NoError(t, err)
	require.NotContains(t, result.Message, "secret")
	quality, err := svc.CheckProxyQuality(context.Background(), 9)
	require.NoError(t, err)
	require.NotContains(t, quality.Items[0].Message, "secret")
}

func TestAdminProxyProbeRepositoryErrors(t *testing.T) {
	svc := &adminServiceImpl{proxyRepo: &proxyRepoStub{getErr: ErrProxyNotFound}}
	_, err := svc.TestProxy(context.Background(), 9)
	require.ErrorIs(t, err, ErrProxyNotFound)
	_, err = svc.CheckProxyQuality(context.Background(), 9)
	require.ErrorIs(t, err, ErrProxyNotFound)
}
