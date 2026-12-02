package httpclient

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/stretchr/testify/require"
)

func TestProbeBudgetPreservesDestinationValidation(t *testing.T) {
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	for _, allowPrivate := range []bool{false, true} {
		client, err := GetClient(Options{ValidateResolvedIP: true, AllowPrivateHosts: allowPrivate})
		require.NoError(t, err)
		original := client.Transport
		ctx, budget := proberequest.WithBudget(t.Context(), 1)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		require.NoError(t, err)
		resp, err := proberequest.Client(client, ctx).Do(req)
		if allowPrivate {
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.Equal(t, 1, budget.Used())
			require.EqualValues(t, 1, sends.Load())
		} else {
			require.Error(t, err)
			require.Zero(t, budget.Used(), "local validation rejection is not a physical send")
			require.Zero(t, sends.Load())
		}
		require.Same(t, original, client.Transport)
	}
}
