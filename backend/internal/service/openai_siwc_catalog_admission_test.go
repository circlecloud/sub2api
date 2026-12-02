package service

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestSIWCCachedCatalogRejectsConcurrentPublishedModelRemoval(t *testing.T) {
	account := siwcInferenceAccount(1)
	first, repo, httpClient := newSIWCModelGateway(t, account)
	httpClient.do = func(*http.Request, string, int64, int) (*http.Response, error) {
		return siwcModelsResponse(`{"models":[{"slug":"removed-model","visibility":"list"}]}`), nil
	}
	_, err := first.FetchOpenAIModelsList(context.Background(), account)
	require.NoError(t, err)
	entered, release := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	repo.beforeGet = func() {
		// GetAuth reads twice; the next read is the cache-hit's final
		// authoritative account check, after it chose the old revision key.
		if reads.Add(1) == 3 {
			close(entered)
			<-release
		}
	}
	oldDone := make(chan error, 1)
	go func() {
		_, err := first.ValidateSIWCModel(context.Background(), account, "removed-model")
		oldDone <- err
	}()
	<-entered
	second := &OpenAIGatewayService{accountRepo: repo, openAITokenProvider: NewOpenAITokenProvider(repo, nil, nil), httpUpstream: &siwcModelHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return siwcModelsResponse(`{"models":[{"slug":"replacement-model","visibility":"list"}]}`), nil
	}}}
	_, err = second.FetchSIWCModelCatalog(context.Background(), account, true)
	close(release)
	require.NoError(t, err)
	require.Equal(t, "OPENAI_SIWC_CATALOG_CHANGED", infraerrors.Reason(<-oldDone))
	fresh, err := repo.GetByID(context.Background(), 1)
	require.NoError(t, err)
	require.False(t, fresh.IsModelSupported("removed-model"))
	require.True(t, fresh.IsModelSupported("replacement-model"))
}

type siwcBlockingProxyMembers struct {
	ProxyPoolMemberRepository
	entered, release chan struct{}
}

func (m *siwcBlockingProxyMembers) ListAvailableMembers(ctx context.Context, _ int64, _ time.Time) ([]ProxyPoolMember, error) {
	close(m.entered)
	select {
	case <-m.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return []ProxyPoolMember{{ID: 1, ProxyID: 8, Scheme: "http", NormalizedURL: "http://synthetic-proxy.invalid:8080", Status: StatusActive, Enabled: true, Weight: 1}}, nil
}

func TestSIWCModelCatalogRevalidatesAfterBlockingProxyResolution(t *testing.T) {
	for _, change := range []string{"revocation", "rotation"} {
		t.Run(change, func(t *testing.T) {
			account := siwcInferenceAccount(1)
			proxyID := int64(8)
			account.ProxyID = &proxyID
			account.Proxy = &Proxy{ID: 8, Protocol: ProxyProtocolPool, Status: StatusActive, PoolStrategy: "random"}
			gateway, repo, httpClient := newSIWCModelGateway(t, account)
			members := &siwcBlockingProxyMembers{entered: make(chan struct{}), release: make(chan struct{})}
			gateway.proxyResolver = NewProxyResolver(members)
			t.Cleanup(gateway.proxyResolver.Stop)
			var upstreamCalls atomic.Int32
			httpClient.do = func(*http.Request, string, int64, int) (*http.Response, error) {
				upstreamCalls.Add(1)
				return siwcModelsResponse(`{"models":[]}`), nil
			}
			done := make(chan error, 1)
			go func() { _, err := gateway.FetchOpenAIModelsList(context.Background(), account); done <- err }()
			<-members.entered
			repo.mu.Lock()
			if change == "revocation" {
				account.Credentials = siwcCredentialsAfterRevocation(account, "revoked")
			} else {
				replacement := shallowCopyMap(account.Credentials)
				replacement["access_token"] = "synthetic-rotated"
				replacement["_token_version"] = int64(2)
				account.Credentials = replacement
			}
			repo.mu.Unlock()
			close(members.release)
			err := <-done
			if change == "revocation" {
				require.Equal(t, "OPENAI_SIWC_REVOKED", infraerrors.Reason(err))
			} else {
				require.Equal(t, "OPENAI_SIWC_CREDENTIAL_CHANGED", infraerrors.Reason(err))
			}
			require.Zero(t, upstreamCalls.Load(), "the stale Bearer must never leave the process")
		})
	}
}
