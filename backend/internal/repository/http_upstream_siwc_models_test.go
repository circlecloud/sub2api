package repository

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSIWCModelsTransportNeverFollowsSameHostRedirect(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var directoryCalls, destinationCalls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/models" {
					directoryCalls.Add(1)
					require.Equal(t, "Bearer synthetic-token", r.Header.Get("Authorization"))
					http.Redirect(w, r, "/credential-must-not-reach", status)
					return
				}
				destinationCalls.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(server.Close)
			transport := &http.Transport{
				// The fixed public host is routed only to this synthetic local TLS
				// server; this test never resolves or contacts OpenAI.
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
				DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
				},
			}
			t.Cleanup(transport.CloseIdleConnections)
			req, err := http.NewRequestWithContext(service.WithHTTPUpstreamRedirectsDisabled(context.Background()), http.MethodGet, service.OpenAISiwcModelsURL, nil)
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer synthetic-token")
			client := httpClientForUpstreamRequest(&http.Client{Transport: transport}, req)
			response, err := client.Do(req)
			require.NoError(t, err)
			require.Equal(t, status, response.StatusCode)
			require.NoError(t, response.Body.Close())
			require.Equal(t, int32(1), directoryCalls.Load())
			require.Zero(t, destinationCalls.Load())
		})
	}
}
