package service

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestSIWCAuthorizationCatalogConcurrentRoutesStayIndependent(t *testing.T) {
	account := siwcInferenceAccount(1)
	boundID := int64(8)
	account.ProxyID = &boundID
	account.Proxy = &Proxy{ID: boundID, Protocol: ProxyProtocolHTTP, Host: "bound-proxy.invalid", Port: 8080}
	gateway, repo, httpClient := newSIWCModelGateway(t, account)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered, release := make(chan string, 3), make(chan struct{})
	boundURL := account.Proxy.URL()
	temporaryB := "http://synthetic-user:synthetic-password@temporary-b.invalid:8080"
	temporaryC := "http://temporary-c.invalid:8080"
	httpClient.do = func(req *http.Request, proxyURL string, _ int64, _ int) (*http.Response, error) {
		entered <- proxyURL
		select {
		case <-release:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
		model := map[string]string{boundURL: "bound-model", temporaryB: "b-model", temporaryC: "c-model"}[proxyURL]
		return siwcModelsResponse(`{"models":[{"slug":"` + model + `","visibility":"list"}]}`), nil
	}
	start := func(ctx context.Context) <-chan error {
		done := make(chan error, 1)
		go func() { done <- gateway.RefreshSIWCModelCatalogAfterCredentialUpdate(ctx, account) }()
		return done
	}
	waitRoute := func(want string) {
		t.Helper()
		select {
		case got := <-entered:
			require.Equal(t, want, got)
		case <-time.After(5 * time.Second):
			t.Fatal("model discovery reused a different authorization route")
		}
	}
	boundDone := start(ctx)
	waitRoute(boundURL)
	bDone := start(withSIWCAuthorizationProxy(ctx, account.ID, temporaryB))
	waitRoute(temporaryB)
	cDone := start(withSIWCAuthorizationProxy(ctx, account.ID, temporaryC))
	waitRoute(temporaryC)
	close(release)
	require.Equal(t, "OPENAI_SIWC_CATALOG_SUPERSEDED", infraerrors.Reason(<-boundDone))
	require.Equal(t, "OPENAI_SIWC_CATALOG_SUPERSEDED", infraerrors.Reason(<-bDone))
	require.NoError(t, <-cDone)
	fresh, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"c-model"}, OpenAISiwcConfiguredModelIDs(fresh))
	require.Equal(t, &boundID, fresh.ProxyID)
}

type siwcCatalogObservedContext struct {
	context.Context
	observed chan struct{}
	once     sync.Once
}

func (c *siwcCatalogObservedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.observed) })
	return c.Context.Done()
}

func TestSIWCCatalogConcurrentDefaultRouteCoalesces(t *testing.T) {
	account := siwcInferenceAccount(1)
	gateway, _, httpClient := newSIWCModelGateway(t, account)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	httpClient.do = func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-release:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
		return siwcModelsResponse(`{"models":[{"slug":"synthetic-model","visibility":"list"}]}`), nil
	}
	start := func(ctx context.Context) <-chan error {
		done := make(chan error, 1)
		go func() { done <- gateway.RefreshSIWCModelCatalogAfterCredentialUpdate(ctx, account) }()
		return done
	}
	firstDone := start(ctx)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("model discovery did not start")
	}
	observed := &siwcCatalogObservedContext{Context: ctx, observed: make(chan struct{})}
	secondDone := start(observed)
	// The outer request checks Done only after joining the in-flight refresh.
	select {
	case <-observed.observed:
	case <-time.After(5 * time.Second):
		t.Fatal("second model discovery did not join the in-flight request")
	}
	close(release)
	require.NoError(t, <-firstDone)
	require.NoError(t, <-secondDone)
	require.Equal(t, int32(1), calls.Load())
}

func TestSIWCTwoInstancesRejectLateCatalogAndPreserveLatestSuccess(t *testing.T) {
	for _, newerFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "newer success", true: "newer failure"}[newerFails], func(t *testing.T) {
			account := siwcInferenceAccount(1)
			first, repo, firstHTTP := newSIWCModelGateway(t, account)
			firstHTTP.do = func(*http.Request, string, int64, int) (*http.Response, error) {
				return siwcModelsResponse(`{"models":[{"slug":"initial-model","visibility":"list"}]}`), nil
			}
			_, err := first.FetchSIWCModelCatalog(context.Background(), account, true)
			require.NoError(t, err)
			initial, _ := json.Marshal(account.Extra[OpenAISiwcModelCatalogExtraKey])
			entered, release := make(chan struct{}), make(chan struct{})
			firstHTTP.do = func(*http.Request, string, int64, int) (*http.Response, error) {
				close(entered)
				<-release
				return siwcModelsResponse(`{"models":[{"slug":"late-old-model","visibility":"list"}]}`), nil
			}
			oldDone := make(chan error, 1)
			go func() { _, err := first.FetchSIWCModelCatalog(context.Background(), account, true); oldDone <- err }()
			<-entered
			second := &OpenAIGatewayService{accountRepo: repo, openAITokenProvider: NewOpenAITokenProvider(repo, nil, nil), httpUpstream: &siwcModelHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				if newerFails {
					response := siwcModelsResponse(`{}`)
					response.StatusCode = http.StatusServiceUnavailable
					return response, nil
				}
				return siwcModelsResponse(`{"models":[{"slug":"newest-model","visibility":"list"}]}`), nil
			}}}
			_, err = second.FetchSIWCModelCatalog(context.Background(), account, true)
			if newerFails {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			close(release)
			require.Equal(t, "OPENAI_SIWC_CATALOG_SUPERSEDED", infraerrors.Reason(<-oldDone))
			fresh, err := repo.GetByID(context.Background(), 1)
			require.NoError(t, err)
			if newerFails {
				current, _ := json.Marshal(fresh.Extra[OpenAISiwcModelCatalogExtraKey])
				require.Equal(t, string(initial), string(current), "failed reservation never refreshes the successful catalog's TTL")
				require.Equal(t, []string{"initial-model"}, OpenAISiwcConfiguredModelIDs(fresh))
			} else {
				require.Equal(t, []string{"newest-model"}, OpenAISiwcConfiguredModelIDs(fresh))
			}
		})
	}
}

func TestSIWCCatalogBackgroundTickRecoversWithoutTokenRefresh(t *testing.T) {
	for _, scenario := range []string{"authorization callback failure", "expired directory"} {
		t.Run(scenario, func(t *testing.T) {
			account := siwcInferenceAccount(1)
			account.Schedulable = false
			gateway, repo, httpClient := newSIWCModelGateway(t, account)
			api := NewOAuthRefreshAPI(repo, nil)
			api.SetSIWCModelCatalogRefresher(gateway.RefreshSIWCModelCatalogAfterCredentialUpdate)
			calls := 0
			fail := scenario == "authorization callback failure"
			httpClient.do = func(*http.Request, string, int64, int) (*http.Response, error) {
				calls++
				if fail {
					response := siwcModelsResponse(`{}`)
					response.StatusCode = 503
					return response, nil
				}
				return siwcModelsResponse(`{"models":[{"slug":"recovered-model","visibility":"list"}]}`), nil
			}
			if fail {
				api.refreshSIWCModelCatalog(context.Background(), account)
				require.Equal(t, 1, calls)
				fail = false
			} else {
				account.Extra = map[string]any{OpenAISiwcModelCatalogExtraKey: OpenAISiwcModelCatalogSnapshot{Version: 1, CredentialEpoch: OpenAISiwcCredentialEpoch(account), SyncedAt: time.Now().Add(-7 * time.Hour).UTC().Format(time.RFC3339), Models: []string{"expired-model"}}}
			}
			require.Empty(t, OpenAISiwcConfiguredModelIDs(account))
			before := account.GetCredential("access_token")
			background := &TokenRefreshService{accountRepo: repo, refreshAPI: api}
			refresher := NewOpenAITokenRefresher(nil, repo)
			state := &tokenRefreshProviderState{service: background, registration: tokenRefreshRegistration{platform: PlatformOpenAI, refresher: refresher, executor: refresher}}
			fresh, err := repo.GetByID(context.Background(), 1)
			require.NoError(t, err)
			stats := background.processCandidatePage(context.Background(), []Account{*fresh}, map[string]*tokenRefreshProviderState{PlatformOpenAI: state}, time.Minute)
			require.Zero(t, stats.needsRefresh)
			require.Zero(t, stats.refreshed, "a directory GET does not count as a token rotation")
			require.Zero(t, stats.failed)
			fresh, err = repo.GetByID(context.Background(), 1)
			require.NoError(t, err)
			require.Equal(t, []string{"recovered-model"}, OpenAISiwcConfiguredModelIDs(fresh))
			require.Equal(t, before, fresh.GetCredential("access_token"))
			require.Equal(t, int64(1), fresh.GetCredentialAsInt64("_token_version"))
			require.False(t, fresh.Schedulable)
			fresh.Schedulable = true
			require.True(t, fresh.IsSchedulable())
			require.True(t, fresh.IsModelSupported("recovered-model"))
		})
	}
}

func TestSIWCCatalogBackgroundTickUsesBoundedRetryBackoff(t *testing.T) {
	account := siwcInferenceAccount(1)
	gateway, repo, httpClient := newSIWCModelGateway(t, account)
	api := NewOAuthRefreshAPI(repo, nil)
	api.SetSIWCModelCatalogRefresher(gateway.RefreshSIWCModelCatalogAfterCredentialUpdate)
	calls := 0
	fail := true
	httpClient.do = func(*http.Request, string, int64, int) (*http.Response, error) {
		calls++
		if fail {
			response := siwcModelsResponse(`{}`)
			response.StatusCode = 503
			return response, nil
		}
		return siwcModelsResponse(`{"models":[{"slug":"recovered","visibility":"list"}]}`), nil
	}
	background := &TokenRefreshService{accountRepo: repo, refreshAPI: api}
	refresher := NewOpenAITokenRefresher(nil, repo)
	state := &tokenRefreshProviderState{service: background, registration: tokenRefreshRegistration{platform: PlatformOpenAI, refresher: refresher, executor: refresher}}
	for i := 0; i < 2; i++ {
		fresh, err := repo.GetByID(context.Background(), 1)
		require.NoError(t, err)
		background.processCandidatePage(context.Background(), []Account{*fresh}, map[string]*tokenRefreshProviderState{PlatformOpenAI: state}, time.Minute)
	}
	require.Equal(t, 1, calls, "the second tick must respect catalog-specific backoff")
	background.siwcCatalogRetryMu.Lock()
	retry := background.siwcCatalogRetries[1]
	retry.nextAttempt = time.Now().Add(-time.Second)
	background.siwcCatalogRetries[1] = retry
	background.siwcCatalogRetryMu.Unlock()
	fail = false
	fresh, err := repo.GetByID(context.Background(), 1)
	require.NoError(t, err)
	background.processCandidatePage(context.Background(), []Account{*fresh}, map[string]*tokenRefreshProviderState{PlatformOpenAI: state}, time.Minute)
	require.Equal(t, 2, calls)
	fresh, err = repo.GetByID(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, []string{"recovered"}, OpenAISiwcConfiguredModelIDs(fresh))
}

func TestSIWCDirectoryKeepsVisibleCodexRetirementNamedSlugAndRejectsCompact(t *testing.T) {
	account := siwcInferenceAccount(1)
	account.Extra = map[string]any{"openai_passthrough": true}
	account.Credentials["model_mapping"] = map[string]any{"public-alias": "gpt-5.5", "codex": "literal-siwc-slug"}
	gateway, repo, httpClient := newSIWCModelGateway(t, account)
	httpClient.do = func(*http.Request, string, int64, int) (*http.Response, error) {
		return siwcModelsResponse(`{"models":[{"slug":"gpt-5.5","visibility":"list"},{"slug":"literal-siwc-slug","visibility":"list"}]}`), nil
	}
	_, err := gateway.FetchOpenAIModelsList(context.Background(), account)
	require.NoError(t, err)
	fresh, err := repo.GetByID(context.Background(), 1)
	require.NoError(t, err)
	require.True(t, fresh.IsModelSupported("public-alias"))
	require.True(t, supportsOpenAIRequestModel(fresh, "public-alias", false))
	require.False(t, isRetiredOpenAISubscriptionModel(fresh, "gpt-5.5"))
	require.Equal(t, "gpt-5.5", resolveOpenAIAccountUpstreamModelForRequest(fresh, "public-alias", false))
	require.Equal(t, "literal-siwc-slug", resolveOpenAIAccountUpstreamModelForRequest(fresh, "codex", false))
	require.Empty(t, resolveOpenAIAccountUpstreamModelForRequest(fresh, "public-alias", true))
	billing, upstream := resolveOpenAIForwardMappedModels(fresh, "public-alias", false)
	require.Equal(t, "gpt-5.5", billing)
	require.Equal(t, billing, upstream)
	response, err := gateway.FetchOpenAIModelsList(context.Background(), fresh)
	require.NoError(t, err)
	projected, err := projectAccountModelsBody(response.Body, fresh, nil, false)
	require.NoError(t, err)
	require.Contains(t, string(projected), "public-alias", "passthrough cannot bypass SIWC account model mapping")
	supported, known := fresh.OpenAICompactSupportKnown()
	require.True(t, known)
	require.False(t, supported)
}
