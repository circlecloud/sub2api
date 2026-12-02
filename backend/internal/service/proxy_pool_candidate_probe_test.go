package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHTTPProxyPoolCandidateProberProbeExitInfoUsesMemberProxy(t *testing.T) {
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Contains(t, r.RequestURI, "ip-api.com")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"success","query":"203.0.113.9","city":"Tokyo","regionName":"Tokyo","country":"Japan","countryCode":"JP"}`)
	}))
	defer proxyServer.Close()

	member := ProxyPoolMember{ID: 101, ProxyID: 9, NormalizedURL: strings.Replace(proxyServer.URL, "http://", "http://", 1)}
	info, err := HTTPProxyPoolCandidateProber{}.ProbeExitInfo(context.Background(), member, time.Second)

	require.NoError(t, err)
	require.Equal(t, "203.0.113.9", info.IP)
	require.Equal(t, "Japan", info.Country)
	require.Equal(t, "JP", info.CountryCode)
	require.Equal(t, "Tokyo", info.Region)
	require.Equal(t, "Tokyo", info.City)
}
