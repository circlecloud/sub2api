package service

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestSIWCModelRemovalAppliesToSubsequentRequests(t *testing.T) {
	account := siwcInferenceAccount(1)
	gateway, _, _ := newSIWCModelGateway(t, account)
	gateway.settingService = siwcTestModelSettings("removed-model")
	ctx := t.Context()
	first, err := gateway.FetchOpenAIModelsList(ctx, account)
	require.NoError(t, err)
	require.Contains(t, string(first.Body), `"id":"removed-model"`)
	_, err = siwcTestDispatchModel(ctx, gateway, account, "removed-model")
	require.NoError(t, err)

	require.NoError(t, gateway.settingService.settingRepo.SetMultiple(ctx, map[string]string{
		SettingKeyOpenAISIWCFreeModelIDs: `["replacement-model"]`,
		SettingKeyOpenAISIWCPaidModelIDs: `["replacement-model"]`,
	}))
	_, err = siwcTestDispatchModel(ctx, gateway, account, "removed-model")
	require.Equal(t, "OPENAI_SIWC_MODEL_NOT_AVAILABLE", infraerrors.Reason(err))
	slug, err := siwcTestDispatchModel(ctx, gateway, account, "replacement-model")
	require.NoError(t, err)
	require.Equal(t, "replacement-model", slug)
	latest, err := gateway.FetchOpenAIModelsList(ctx, account)
	require.NoError(t, err)
	require.Contains(t, string(latest.Body), `"id":"replacement-model"`)
	require.NotContains(t, string(latest.Body), `"id":"removed-model"`)
	require.NotEqual(t, first.ETag, latest.ETag)
}

type siwcBlockingProxyMembers struct {
	ProxyPoolMemberRepository
	entered, release chan struct{}
	once             sync.Once
}

func (m *siwcBlockingProxyMembers) ListAvailableMembers(ctx context.Context, _ int64, _ time.Time) ([]ProxyPoolMember, error) {
	m.once.Do(func() { close(m.entered) })
	select {
	case <-m.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return []ProxyPoolMember{{ID: 1, ProxyID: 8, Scheme: "http", NormalizedURL: "http://synthetic-proxy.invalid:8080", Status: StatusActive, Enabled: true, Weight: 1}}, nil
}

func TestSIWCInferenceRevalidatesAfterBlockingProxyResolution(t *testing.T) {
	for _, change := range []string{"revocation", "rotation"} {
		t.Run(change, func(t *testing.T) {
			account := siwcInferenceAccount(1)
			proxyID := int64(8)
			account.ProxyID = &proxyID
			account.Proxy = &Proxy{ID: 8, Protocol: ProxyProtocolPool, Status: StatusActive, PoolStrategy: "random"}
			gateway, repo, httpClient := newSIWCModelGateway(t, account)
			gateway.settingService = siwcTestModelSettings("visible")
			attempt, err := repo.GetByID(t.Context(), account.ID)
			require.NoError(t, err)
			members := &siwcBlockingProxyMembers{entered: make(chan struct{}), release: make(chan struct{})}
			gateway.proxyResolver = NewProxyResolver(members)
			t.Cleanup(gateway.proxyResolver.Stop)
			var upstreamCalls atomic.Int32
			httpClient.do = func(*http.Request, string, int64, int) (*http.Response, error) {
				upstreamCalls.Add(1)
				return nil, errors.New("unexpected inference request")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			payload := []byte(`{"model":"visible","input":"hello"}`)
			c, _ := siwcHTTPContext(payload, "/v1/responses")
			c.Request = c.Request.WithContext(ctx)
			done := make(chan error, 1)
			go func() { _, err := gateway.Forward(ctx, c, attempt, payload); done <- err }()
			select {
			case <-members.entered:
			case err := <-done:
				t.Fatalf("forward returned before proxy admission: %v", err)
			case <-ctx.Done():
				t.Fatal("forward did not enter proxy admission")
			}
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
			select {
			case err = <-done:
			case <-ctx.Done():
				t.Fatal("forward did not finish after proxy admission")
			}
			var failure *OpenAISiwcProtocolError
			require.ErrorAs(t, err, &failure)
			if change == "revocation" {
				require.Equal(t, "OPENAI_SIWC_REVOKED", failure.Code)
			} else {
				require.Equal(t, "OPENAI_SIWC_CREDENTIAL_CHANGED", failure.Code)
			}
			require.Zero(t, upstreamCalls.Load(), "the stale Bearer must never leave the process")
		})
	}
}
