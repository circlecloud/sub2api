package repository

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestHTTPUpstreamAntigravityIDEHasIndependentHTTP1Pool(t *testing.T) {
	profile := service.HTTPUpstreamProfileFromContext(service.WithHTTPUpstreamProfile(context.Background(), service.HTTPUpstreamProfileAntigravityIDE))
	require.Equal(t, service.HTTPUpstreamProfileAntigravityIDE, profile)
	upstream := &httpUpstreamService{}
	mode := upstream.resolveProtocolMode(profile, "", nil)
	require.Equal(t, upstreamProtocolModeAntigravityIDEH1, mode)
	require.Equal(t, upstreamProtocolModeDefault, upstream.resolveProtocolMode(service.HTTPUpstreamProfileDefault, "", nil))
	settings := poolSettings{}
	require.NotEqual(t, buildPoolKey(settings, upstreamProtocolModeDefault), buildPoolKey(settings, mode))
	transport, err := buildUpstreamTransport(settings, nil, mode)
	require.NoError(t, err)
	defer transport.CloseIdleConnections()
	require.False(t, transport.ForceAttemptHTTP2)
	require.NotNil(t, transport.TLSNextProto)
	require.Empty(t, transport.TLSNextProto)
	cfg := &config.Config{}
	cfg.Gateway.ConnectionPoolIsolation = config.ConnectionPoolIsolationProxy
	isolated := NewHTTPUpstream(cfg).(*httpUpstreamService)
	first, err := isolated.getClientEntryWithProfileResponseHeaderTimeout("", 1, 9, 1, profile, 0, false, false)
	require.NoError(t, err)
	second, err := isolated.getClientEntryWithProfileResponseHeaderTimeout("", 2, 9, 1, profile, 0, false, false)
	require.NoError(t, err)
	require.NotSame(t, first, second, "IDE accounts do not share provider or group connection pools")
	legacyFirst, err := isolated.getClientEntryWithProfileResponseHeaderTimeout("", 1, 9, 1, service.HTTPUpstreamProfileDefault, 0, false, false)
	require.NoError(t, err)
	legacySecond, err := isolated.getClientEntryWithProfileResponseHeaderTimeout("", 2, 9, 1, service.HTTPUpstreamProfileDefault, 0, false, false)
	require.NoError(t, err)
	require.Same(t, legacyFirst, legacySecond, "default profile retains configured proxy isolation")
	for _, entry := range isolated.clients {
		entry.client.CloseIdleConnections()
	}
}
