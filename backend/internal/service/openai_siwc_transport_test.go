package service_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// Exercise the repository's real http.Client redirect policy using the same
// request factory as business inference. Only the test's socket destination is
// replaced with a local server after asserting the fixed public URL.
func TestOpenAISiwcRequestRealTransportDoesNotReplay307Or308(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var originCalls, targetCalls atomic.Int64
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetCalls.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(http.StatusNoContent)
			}))
			defer target.Close()
			body := []byte(`{"model":"visible","input":[{"role":"user","content":"synthetic conversation"}]}`)
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				originCalls.Add(1)
				require.Equal(t, "Bearer synthetic-bearer", r.Header.Get("Authorization"))
				require.Empty(t, r.Header.Get("Cookie"))
				received, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.True(t, bytes.Contains(received, []byte("synthetic conversation")))
				w.Header().Set("Location", target.URL+"/capture")
				w.WriteHeader(status)
			}))
			defer origin.Close()
			request, err := service.NewOpenAISiwcRequest(t.Context(), "synthetic-bearer", body, http.Header{"Cookie": {"caller-private"}}, service.OpenAISiwcResponsesRequest)
			require.NoError(t, err)
			require.Equal(t, service.OpenAISiwcResponsesURL, request.URL.String())
			require.True(t, service.HTTPUpstreamRedirectsDisabled(request.Context()))
			require.NotNil(t, request.GetBody, "307/308 could replay this body if redirects were enabled")
			request.URL, err = url.Parse(origin.URL + "/v1/responses")
			require.NoError(t, err)
			request.Host = ""
			upstream := repository.NewHTTPUpstream(nil)
			response, err := upstream.Do(request, "", 731, 1)
			require.NoError(t, err)
			require.Equal(t, status, response.StatusCode)
			require.NoError(t, response.Body.Close())
			require.Equal(t, int64(1), originCalls.Load())
			require.Zero(t, targetCalls.Load(), "redirect target must receive neither conversation body nor credentials")
		})
	}
}
