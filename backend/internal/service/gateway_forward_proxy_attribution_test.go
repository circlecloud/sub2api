package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGatewayForwardProxyPoolTransportFailureAttribution(t *testing.T) {
	gin.SetMode(gin.TestMode)
	poolID := int64(7)
	for _, tc := range []struct {
		name      string
		bound     bool
		proxyName string
		wantName  string
	}{
		{name: "managed pool", bound: true, proxyName: " failed-pool ", wantName: "failed-pool"},
		{name: "unnamed pool", bound: true, wantName: opsProxyNameUnnamed},
		// Preserve the existing Ops helper contract for an absent binding.
		{name: "no binding", proxyName: "pool", wantName: opsProxyNameDirect},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
			parsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(`{"model":"claude-3-5-sonnet-latest","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`)), PlatformAnthropic)
			require.NoError(t, err)
			upstream := &anthropicHTTPUpstreamRecorder{err: errors.New("connection reset by peer")}
			svc := newForwardPartialUsageServiceForTest(upstream)
			resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
				{ID: 11, ProxyID: poolID, NormalizedURL: "socks5://first.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
				{ID: 12, ProxyID: poolID, NormalizedURL: "socks5://next.example:1080", Scheme: ProxyProtocolSOCKS5, Status: ProxyPoolMemberStatusActive, Enabled: true},
			}})
			defer resolver.Stop()
			svc.proxyResolver = resolver
			account := newAnthropicOAuthAccountForPartialUsageTest()
			account.Proxy = &Proxy{ID: poolID, Name: tc.proxyName, Protocol: ProxyProtocolPool}
			if tc.bound {
				account.ProxyID = &poolID
			}

			result, err := svc.Forward(ctx, c, account, parsed)
			require.Nil(t, result)
			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover)
			require.True(t, failover.ProxyPoolTransportFailure, "must exercise the pool-specific branch")
			require.True(t, failover.RetryableOnSameAccount)
			require.Equal(t, http.StatusBadGateway, failover.StatusCode)
			require.Equal(t, gatewayTransportFailoverBody, failover.ResponseBody)
			require.False(t, c.Writer.Written())
			require.NotEmpty(t, upstream.lastProxyURL)
			require.Nil(t, resolver.consumeContextResolution(ctx, account.ID, poolID, upstream.lastReq.URL.String()), "failure reporting must consume the attempted selection")

			raw, ok := c.Get(OpsUpstreamErrorsKey)
			require.True(t, ok)
			events := raw.([]*OpsUpstreamErrorEvent)
			require.Len(t, events, 1)
			ev := events[0]
			if tc.bound {
				require.Equal(t, &poolID, ev.ProxyID, "Ops uses the managed proxy ID, not the pool member ID")
			} else {
				require.Nil(t, ev.ProxyID)
			}
			require.Equal(t, tc.wantName, ev.ProxyName)
			require.Equal(t, account.ID, ev.AccountID)
			require.Equal(t, account.Name, ev.AccountName)
			require.Equal(t, account.Platform, ev.Platform)
			require.Equal(t, "request_error", ev.Kind)
			require.Zero(t, ev.UpstreamStatusCode)
			require.Equal(t, "connection reset by peer", ev.Message)
			require.Equal(t, safeUpstreamURL(upstream.lastReq.URL.String()), ev.UpstreamURL)

			// Resolving the retry consumes a new selection, not the recorded snapshot.
			nextURL, err := svc.ResolveAccountProxyURL(ctx, account, upstream.lastReq.URL.String())
			require.NoError(t, err)
			require.NotEqual(t, upstream.lastProxyURL, nextURL)
			account.Proxy.ID = 99
			account.Proxy.Name = "next-pool"
			require.Equal(t, tc.wantName, ev.ProxyName)
			if tc.bound {
				require.Equal(t, &poolID, ev.ProxyID)
			}
		})
	}
}
