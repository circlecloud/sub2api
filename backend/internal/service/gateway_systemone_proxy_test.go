package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type systemOneProxyUpstream struct {
	systemOneHTTPUpstream
	doProxy func(*http.Request, string) (*http.Response, error)
}

func (u *systemOneProxyUpstream) Do(req *http.Request, proxyURL string, _ int64, _ int) (*http.Response, error) {
	return u.doProxy(req, proxyURL)
}

func systemOneProxyAccount() *Account {
	proxyID := int64(7)
	return &Account{
		ID: 31, Platform: PlatformTypeSafe, Type: AccountTypeAPIKey, ProxyID: &proxyID,
		Proxy:       &Proxy{ID: proxyID, Protocol: ProxyProtocolPool, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{503}},
		Credentials: map[string]any{"base_url": "http://typesafe.invalid", "api_key": "ts-test"},
	}
}

func systemOneProxyResolver(t *testing.T, urls ...string) *ProxyResolver {
	t.Helper()
	members := make([]ProxyPoolMember, len(urls))
	for i, raw := range urls {
		members[i] = ProxyPoolMember{ID: int64(i + 11), ProxyID: 7, NormalizedURL: raw, Scheme: "http", Status: ProxyPoolMemberStatusActive, Enabled: true}
	}
	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: members})
	t.Cleanup(resolver.Stop)
	return resolver
}

func TestForwardSystemOneProxyPoolUsesMemberAndReleasesLease(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"success", http.StatusOK, `{"answers":{},"usage":{"input_tokens":3}}`},
		{"upstream error", http.StatusServiceUnavailable, `{"detail":"unavailable"}`},
		{"decode error", http.StatusOK, `not json`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan string, 1)
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- r.URL.String()
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer proxy.Close()
			resolver := systemOneProxyResolver(t, proxy.URL)
			account := systemOneProxyAccount()
			require.Empty(t, account.Proxy.URL())
			upstream := &systemOneProxyUpstream{doProxy: func(req *http.Request, raw string) (*http.Response, error) {
				require.Equal(t, proxy.URL, raw)
				require.Equal(t, 1, resolver.Telemetry().MemberRuntime(7, 11).InUse)
				proxyURL, err := url.Parse(raw)
				require.NoError(t, err)
				transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
				t.Cleanup(transport.CloseIdleConnections)
				return (&http.Client{Transport: transport}).Do(req)
			}}
			svc := newSystemOneTestService(upstream)
			svc.proxyResolver = resolver
			result, err := svc.ForwardSystemOne(context.Background(), newSystemOneTestContext(), account, []byte(`{}`))
			if tc.name == "success" {
				require.NoError(t, err)
				require.Equal(t, 3, result.Usage.InputTokens)
			} else {
				require.Error(t, err)
			}
			require.Equal(t, "http://typesafe.invalid/v1/systemone", <-requests)
			require.Zero(t, resolver.Telemetry().MemberRuntime(7, 11).InUse)
		})
	}
}

func TestForwardSystemOneProxyPoolResolutionFailureDoesNotSend(t *testing.T) {
	for _, missingResolver := range []bool{false, true} {
		svc := newSystemOneTestService(&systemOneProxyUpstream{doProxy: func(*http.Request, string) (*http.Response, error) {
			t.Fatal("unresolved pool must not send directly")
			return nil, nil
		}})
		if !missingResolver {
			svc.proxyResolver = systemOneProxyResolver(t)
		}
		_, err := svc.ForwardSystemOne(context.Background(), newSystemOneTestContext(), systemOneProxyAccount(), []byte(`{}`))
		require.ErrorIs(t, err, ErrNoProxyPoolMembersAvailable)
	}
}

func TestForwardSystemOneProxyPoolTransportRetrySwitchesMember(t *testing.T) {
	resolver := systemOneProxyResolver(t, "http://member-a.example:8080", "http://member-b.example:8080")
	account := systemOneProxyAccount()
	require.False(t, account.IsPoolMode())
	var used []string
	upstream := &systemOneProxyUpstream{doProxy: func(_ *http.Request, raw string) (*http.Response, error) {
		used = append(used, raw)
		if len(used) == 1 {
			return nil, errors.New("proxy connection refused")
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"answers":{}}`))}, nil
	}}
	svc := newSystemOneTestService(upstream)
	svc.proxyResolver = resolver
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := svc.ForwardSystemOne(ctx, newSystemOneTestContext(), account, []byte(`{}`))
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.True(t, failover.RetryableOnSameAccount)
	require.True(t, failover.ProxyPoolTransportFailure)
	require.Equal(t, http.StatusBadGateway, failover.StatusCode)
	_, err = svc.ForwardSystemOne(ctx, newSystemOneTestContext(), account, []byte(`{}`))
	require.NoError(t, err)
	require.Len(t, used, 2)
	require.NotEqual(t, used[0], used[1])
	for _, id := range []int64{11, 12} {
		require.Zero(t, resolver.Telemetry().MemberRuntime(7, id).InUse)
	}
}

func TestForwardSystemOneProxyPoolRetryPolicy(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		switchOn   bool
		disable    bool
		wantRetry  bool
		wantCaller bool
	}{
		{name: "pool status switch", status: 503, switchOn: true, wantRetry: true},
		{name: "switch disabled", status: 503},
		{name: "status not configured", status: 500, switchOn: true},
		{name: "account disabled", status: 503, switchOn: true, disable: true},
		{name: "caller bad request", status: 400, switchOn: true, wantCaller: true},
		{name: "caller too large", status: 413, switchOn: true, wantCaller: true},
		{name: "caller unprocessable", status: 422, switchOn: true, wantCaller: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := systemOneProxyAccount()
			account.Proxy.PoolSwitchOnStatus = tc.switchOn
			account.Proxy.PoolSwitchStatusCodes = []int{503, 400, 413, 422}
			require.False(t, account.IsPoolMode())
			svc := newSystemOneTestService(newSystemOneStatusUpstream(tc.status, `{"detail":"unavailable"}`))
			svc.proxyResolver = systemOneProxyResolver(t, "http://member.example:8080")
			if tc.disable {
				account.Credentials["custom_error_codes_enabled"] = true
				account.Credentials["custom_error_codes"] = []any{float64(tc.status)}
				svc.rateLimitService = NewRateLimitService(&systemOnePolicyAccountRepo{account: account}, nil, &config.Config{}, nil, nil)
			}
			_, err := svc.ForwardSystemOne(context.Background(), newSystemOneTestContext(), account, []byte(`{}`))
			if tc.wantCaller {
				var upstreamErr *SystemOneUpstreamError
				require.ErrorAs(t, err, &upstreamErr)
				return
			}
			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover)
			require.Equal(t, tc.wantRetry, failover.RetryableOnSameAccount)
		})
	}
}

func TestForwardSystemOneProxyPoolCancellationDoesNotRetryMember(t *testing.T) {
	resolver := systemOneProxyResolver(t, "http://member.example:8080")
	svc := newSystemOneTestService(&systemOneProxyUpstream{doProxy: func(*http.Request, string) (*http.Response, error) {
		return nil, context.Canceled
	}})
	svc.proxyResolver = resolver
	_, err := svc.ForwardSystemOne(context.Background(), newSystemOneTestContext(), systemOneProxyAccount(), []byte(`{}`))
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, resolver.Telemetry().MemberRuntime(7, 11).InUse)
}
