package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGeminiEndpointsProxyPool(t *testing.T) {
	for _, endpoint := range []string{"models", "cachedContents"} {
		for _, scenario := range []string{"success", "empty_pool", "transport_failure", "canceled", "deadline"} {
			t.Run(endpoint+"/"+scenario, func(t *testing.T) {
				members := []ProxyPoolMember{{ID: 22, ProxyID: 77, NormalizedURL: "http://pool-gemini.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true}}
				if scenario == "empty_pool" {
					members = nil
				}
				resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: members})
				upstream := &geminiCompatHTTPUpstreamStub{response: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{},
					Body:       io.NopCloser(strings.NewReader(`{}`)),
				}}
				switch scenario {
				case "transport_failure":
					upstream.err = errors.New("proxy connection failed")
				case "canceled":
					upstream.err = context.Canceled
				case "deadline":
					upstream.err = context.DeadlineExceeded
				}
				compat := &GeminiMessagesCompatService{httpUpstream: upstream, proxyResolver: resolver}
				proxyID := int64(77)
				account := &Account{
					ID: 1, Type: AccountTypeAPIKey, ProxyID: &proxyID,
					Proxy:       &Proxy{ID: proxyID, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyRoundRobin},
					Credentials: map[string]any{"api_key": "test-key"},
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				target := "https://generativelanguage.googleapis.com/v1beta/" + endpoint
				var err error
				if endpoint == "models" {
					req, buildErr := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
					require.NoError(t, buildErr)
					_, err = compat.doGeminiModelsGET(req, account)
				} else {
					cache := &GeminiCachedContentService{compat: compat}
					_, err = cache.doUpstream(ctx, account, http.MethodPost, target, []byte(`{}`), time.Minute)
				}
				if scenario == "empty_pool" {
					require.Error(t, err)
					require.Zero(t, upstream.calls)
					if endpoint == "cachedContents" {
						require.ErrorIs(t, err, ErrGeminiCachedContentRequestNotSent)
					}
					return
				}
				require.Equal(t, 1, upstream.calls)
				require.Equal(t, members[0].NormalizedURL, upstream.lastProxyURL)
				if upstream.err == nil {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, upstream.err)
					require.NotErrorIs(t, err, ErrGeminiCachedContentRequestNotSent)
				}
				_, selected := resolver.selector.LatestSelectionForPool(account.ID, proxyID)
				require.Equal(t, scenario != "transport_failure", selected, "只有传输失败消费代理成员选择，取消和截止错误保持选择")
			})
		}
	}
}
