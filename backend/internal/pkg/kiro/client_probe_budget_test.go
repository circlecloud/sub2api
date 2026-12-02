package kiro

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/stretchr/testify/require"
)

func TestClientProbeBudgetPreservesEndpointFallback(t *testing.T) {
	for _, withOptions := range []bool{false, true} {
		for _, limit := range []int{1, 2} {
			t.Run(fmt.Sprintf("options=%v/limit=%d", withOptions, limit), func(t *testing.T) {
				var sends atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					sends.Add(1)
					if r.URL.Path == "/primary" {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					_, _ = io.WriteString(w, "success")
				}))
				defer server.Close()
				client := NewClient(ClientOptions{HTTPClient: server.Client(), Endpoints: []Endpoint{
					{Name: "primary", URL: server.URL + "/primary"}, {Name: "backup", URL: server.URL + "/backup"},
				}})
				ctx, budget := proberequest.WithBudget(t.Context(), limit)
				var result *ClientResponse
				var err error
				if withOptions {
					result, err = client.DoWithOptions(ctx, "fixture", &KiroPayload{}, RequestOptions{})
				} else {
					result, err = client.Do(ctx, "fixture", &KiroPayload{})
				}
				if limit == 1 {
					require.ErrorIs(t, err, proberequest.ErrBudgetExhausted)
				} else {
					require.NoError(t, err)
					require.Equal(t, "backup", result.Endpoint.Name)
					require.NoError(t, result.Response.Body.Close())
				}
				require.EqualValues(t, limit, sends.Load())
				require.Equal(t, limit, budget.Used())
			})
		}
	}
}

func TestClientProbeBudgetProductionPoolAndStatusRetries(t *testing.T) {
	for _, status := range []int{429, 529} {
		for _, withOptions := range []bool{false, true} {
			t.Run(fmt.Sprintf("status=%d/options=%v", status, withOptions), func(t *testing.T) {
				var sends atomic.Int32
				proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					sends.Add(1)
					w.Header().Set("Retry-After", "7")
					w.WriteHeader(status)
				}))
				defer proxy.Close()
				// Use the same pooled timing-wrapped client as KiroGatewayService.
				shared, err := httpclient.GetClient(httpclient.Options{ProxyURL: proxy.URL})
				require.NoError(t, err)
				original := shared.Transport
				client := NewClient(ClientOptions{HTTPClient: shared, Endpoints: []Endpoint{
					{Name: "primary", URL: "http://kiro.invalid/primary"}, {Name: "backup", URL: "http://kiro.invalid/backup"},
				}})
				ctx, budget := proberequest.WithBudget(t.Context(), 2)
				call := func(callCtx context.Context) error {
					var err error
					if withOptions {
						_, err = client.DoWithOptions(callCtx, "fixture", &KiroPayload{}, RequestOptions{})
					} else {
						_, err = client.Do(callCtx, "fixture", &KiroPayload{})
					}
					return err
				}
				for i := 0; i < 2; i++ {
					err = call(ctx)
					var httpErr *HTTPStatusError
					require.ErrorAs(t, err, &httpErr)
					require.Equal(t, status, httpErr.StatusCode)
					require.EqualValues(t, i+1, sends.Load(), "the sampler owns 429/529 retries")
				}
				err = call(ctx)
				require.ErrorIs(t, err, proberequest.ErrBudgetExhausted)
				require.EqualValues(t, 2, sends.Load())
				require.Equal(t, 2, budget.Used())
				actual, headers := budget.LastResponse()
				require.Equal(t, status, actual)
				require.Equal(t, "7", headers.Get("Retry-After"))
				require.Same(t, original, shared.Transport)
				require.Error(t, call(t.Context()))
				require.EqualValues(t, 4, sends.Load(), "ordinary Kiro requests retain endpoint retries")
			})
		}
	}
}
