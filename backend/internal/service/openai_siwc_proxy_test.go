package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	coderws "github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

type siwcProxyLeaseCache struct {
	*adminAccountProxyPoolCache
	releases atomic.Int32
}

func (c *siwcProxyLeaseCache) ReleaseRequest(ctx context.Context, pool, account int64, request, token string, member int64) error {
	c.releases.Add(1)
	return c.adminAccountProxyPoolCache.ReleaseRequest(ctx, pool, account, request, token, member)
}

type siwcProxyMembers struct {
	proxyResolverMemberRepoStub
	mu sync.Mutex
}

func (r *siwcProxyMembers) ListAvailableMembers(ctx context.Context, id int64, now time.Time) ([]ProxyPoolMember, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.proxyResolverMemberRepoStub.ListAvailableMembers(ctx, id, now)
}

func siwcProxyFixture(t *testing.T, mode string) (*OpenAIOAuthService, *OpenAIGatewayService, *Account, *siwcProxyLeaseCache, *siwcProxyMembers) {
	t.Helper()
	oauth, base, client, tokenCache := siwcTestService(t)
	account := siwcInferenceAccount(10)
	cache := &siwcProxyLeaseCache{adminAccountProxyPoolCache: newAdminAccountProxyPoolCache()}
	members := &siwcProxyMembers{proxyResolverMemberRepoStub: proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 81, ProxyID: 8, Scheme: ProxyProtocolHTTP, NormalizedURL: "http://synthetic-pool-a.invalid:8080", Enabled: true, Status: StatusActive, Weight: 1},
		{ID: 82, ProxyID: 8, Scheme: ProxyProtocolHTTP, NormalizedURL: "http://synthetic-pool-b.invalid:8080", Enabled: true, Status: StatusActive, Weight: 1},
	}}}
	switch mode {
	case "single":
		account.ProxyID = siwcTestProxyID(int64(8))
		account.Proxy = &Proxy{ID: 8, Protocol: ProxyProtocolHTTP, Host: "synthetic-fixed.invalid", Port: 8080}
	case "pool":
		account.ProxyID = siwcTestProxyID(int64(8))
		account.Proxy = &Proxy{ID: 8, Protocol: ProxyProtocolPool}
		account.Extra = map[string]any{AccountProxyPoolConfigExtraKey: AccountProxyPoolConfig{Count: 2, Concurrency: 1}}
	}
	base.accounts[10] = account
	repo := &siwcModelRepo{siwcTestAccountRepo: base}
	oauth.siwcAccountRepo, oauth.siwcRefreshAPI.accountRepo = repo, repo
	repo.accounts[*account.ParentAccountID] = siwcInferenceParent(account.ID)
	oauth.proxyRepo = &siwcAuthorizationProxyRepo{proxies: map[int64]*Proxy{8: account.Proxy}}
	oauth.proxyResolver = NewProxyResolverWithAssignmentCache(members, nil, cache)
	t.Cleanup(oauth.proxyResolver.Stop)
	client.identity.Subject = account.GetCredential("verified_subject")
	client.token.AccessToken, client.token.RefreshToken = "synthetic-rotated-at", "synthetic-rotated-rt"
	gateway := &OpenAIGatewayService{cfg: &config.Config{}, accountRepo: repo, proxyResolver: oauth.proxyResolver, openAITokenProvider: NewOpenAITokenProvider(repo, tokenCache, oauth)}
	oauth.siwcRefreshAPI.SetSIWCModelCatalogRefresher(gateway.RefreshSIWCModelCatalogAfterCredentialUpdate)
	return oauth, gateway, account, cache, members
}

func siwcProxyActive(cache *siwcProxyLeaseCache) int {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return cache.active[[3]int64{8, 10, 81}] + cache.active[[3]int64{8, 10, 82}]
}

func TestSIWCProxyRefreshRetainsAccountPoolLease(t *testing.T) {
	oauth, _, account, cache, _ := siwcProxyFixture(t, "pool")
	client := oauth.siwcClient.(*siwcTestOAuthClient)
	// The old ID-only resolution cannot enter an account-scoped pool assignment.
	_, err := oauth.ResolveProxyIDURL(t.Context(), account.ProxyID, openai.SIWCTokenURL)
	require.ErrorIs(t, err, ErrProxyPoolAssignmentInvalidID)
	_, err = oauth.RefreshSIWCAccount(context.Background(), account.ID)
	require.NoError(t, err)
	require.Contains(t, client.refreshProxy, "synthetic-pool-")
	require.Equal(t, client.refreshProxy, client.verifyProxy)
	require.Zero(t, siwcProxyActive(cache))
	require.EqualValues(t, 1, cache.releases.Load())
}

func TestSIWCProxyHTTPRefreshCatalogInferenceSameExit(t *testing.T) {
	for _, mode := range []string{"direct", "single", "pool"} {
		for _, expired := range []bool{false, true} {
			for _, protocol := range []string{"responses", "chat", "messages"} {
				t.Run(fmt.Sprintf("%s/expired=%t/%s", mode, expired, protocol), func(t *testing.T) {
					oauth, gateway, account, cache, _ := siwcProxyFixture(t, mode)
					if expired {
						account.Credentials["expires_at"] = time.Now().Add(-time.Minute).Format(time.RFC3339)
					}
					upstream := &httpUpstreamRecorder{responses: []*http.Response{
						siwcModelsResponse(`{"models":[{"slug":"visible","visibility":"list"}]}`),
						{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(siwcCompletedTextSSE()))},
					}}
					gateway.httpUpstream = upstream
					body := []byte(`{"model":"visible","input":"hello","stream":false}`)
					if protocol != "responses" {
						body = []byte(`{"model":"visible","messages":[{"role":"user","content":"hello"}],"max_tokens":16,"stream":false}`)
					}
					c, _ := siwcHTTPContext(body, "/v1/"+protocol)
					result, err := runSIWCHTTP(t, gateway, c, account, body, protocol)
					require.NoError(t, err)
					require.NotNil(t, result)
					require.Len(t, upstream.proxyURLs, 2)
					require.Equal(t, upstream.proxyURLs[0], upstream.proxyURLs[1])
					switch mode {
					case "direct":
						require.Empty(t, upstream.proxyURLs[0])
					case "single":
						require.Equal(t, account.Proxy.URL(), upstream.proxyURLs[0])
					case "pool":
						require.Contains(t, upstream.proxyURLs[0], "synthetic-pool-")
					}
					client := oauth.siwcClient.(*siwcTestOAuthClient)
					if expired {
						require.EqualValues(t, 1, client.refreshCalls.Load())
						require.Equal(t, upstream.proxyURLs[0], client.refreshProxy)
						require.Equal(t, client.refreshProxy, client.verifyProxy)
						fresh, err := gateway.accountRepo.GetByID(t.Context(), account.ID)
						require.NoError(t, err)
						require.Equal(t, "synthetic-rotated-rt", fresh.GetCredential("refresh_token"))
					} else {
						require.Zero(t, client.refreshCalls.Load())
					}
					require.Zero(t, siwcProxyActive(cache))
					if mode == "pool" {
						require.EqualValues(t, 1, cache.releases.Load())
					}
				})
			}
		}
	}
}

func TestSIWCProxyLifecycleReusesSchedulerAndNestedTimeout(t *testing.T) {
	_, gateway, account, cache, _ := siwcProxyFixture(t, "pool")
	root, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, acquired, scheduledRelease, err := gateway.proxyResolver.PrepareAccountProxyPoolRequest(root, account)
	require.NoError(t, err)
	require.True(t, acquired)
	ctx, release, err := gateway.prepareSIWCProxyRequest(root, account)
	require.NoError(t, err)
	require.Equal(t, proxyPoolRequestID(root), proxyPoolRequestID(ctx))
	timeout, stop := context.WithTimeout(ctx, time.Minute)
	nested, nestedRelease, err := gateway.prepareSIWCProxyRequest(timeout, account)
	require.NoError(t, err)
	first, err := resolveSIWCProxyURL(nested, gateway.proxyResolver, account, OpenAISiwcModelsURL)
	require.NoError(t, err)
	require.NotEmpty(t, first)
	nestedRelease()
	stop()
	require.Equal(t, 1, siwcProxyActive(cache))
	require.NoError(t, ctx.Err())
	release()
	release()
	scheduledRelease()
	cancel()
	require.Eventually(t, func() bool { return cache.releases.Load() == 1 }, time.Second, time.Millisecond)
	require.Zero(t, siwcProxyActive(cache))
}

func TestSIWCProxyBackgroundAndCancelReleaseOnce(t *testing.T) {
	for _, cancelFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelFirst), func(t *testing.T) {
			_, gateway, account, cache, _ := siwcProxyFixture(t, "pool")
			root, cancel := context.WithCancel(context.Background())
			if !cancelFirst {
				root = context.Background()
			}
			defer cancel()
			ctx, release, err := gateway.prepareSIWCProxyRequest(root, account)
			require.NoError(t, err)
			if !cancelFirst {
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				require.LessOrEqual(t, time.Until(deadline), siwcBackgroundProxyTimeout)
			}
			require.Equal(t, 1, siwcProxyActive(cache))
			if cancelFirst {
				cancel()
			}
			release()
			release()
			require.Eventually(t, func() bool { return cache.releases.Load() == 1 }, time.Second, time.Millisecond)
			require.Zero(t, siwcProxyActive(cache))
		})
	}
}

func TestSIWCProxyRejectsConfigurationAndMemberChanges(t *testing.T) {
	for _, change := range []string{"binding", "configuration", "member"} {
		t.Run(change, func(t *testing.T) {
			_, gateway, account, cache, members := siwcProxyFixture(t, "pool")
			ctx, release, err := gateway.prepareSIWCProxyRequest(t.Context(), account)
			require.NoError(t, err)
			defer release()
			fresh, err := gateway.accountRepo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			switch change {
			case "binding":
				fresh.ProxyID = siwcTestProxyID(int64(99))
			case "configuration":
				fresh.Extra = map[string]any{AccountProxyPoolConfigExtraKey: AccountProxyPoolConfig{Count: 1, Concurrency: 2}}
			case "member":
				pinned := ctx.Value(siwcProxyContextKey{}).(*siwcRequestProxy)
				members.mu.Lock()
				for i := range members.members {
					if members.members[i].ID == *pinned.resolved.MemberID {
						members.members[i].Enabled = false
					}
				}
				members.mu.Unlock()
			}
			_, err = resolveSIWCProxyURL(ctx, gateway.proxyResolver, fresh, OpenAISiwcResponsesURL)
			require.Error(t, err)
			release()
			require.Zero(t, siwcProxyActive(cache))
		})
	}
}

func TestSIWCProxyCatalogConcurrentLeasesDoNotShareExitOrCancellation(t *testing.T) {
	_, gateway, account, cache, _ := siwcProxyFixture(t, "pool")
	entered := make(chan string, 2)
	finish := make(chan struct{})
	gateway.httpUpstream = &siwcModelHTTP{do: func(req *http.Request, proxy string, _ int64, _ int) (*http.Response, error) {
		entered <- proxy
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-finish:
			return siwcModelsResponse(`{"models":[{"slug":"visible","visibility":"list"}]}`), nil
		}
	}}
	first, cancelFirst := context.WithCancel(context.WithValue(context.Background(), ctxkey.RequestID, "siwc-first"))
	defer cancelFirst()
	second, cancelSecond := context.WithCancel(context.WithValue(context.Background(), ctxkey.RequestID, "siwc-second"))
	defer cancelSecond()
	doneOne, doneTwo := make(chan error, 1), make(chan error, 1)
	go func() { _, err := gateway.FetchSIWCModelCatalog(first, account, true); doneOne <- err }()
	var one string
	select {
	case one = <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("first catalog did not reach fake upstream")
	}
	go func() { _, err := gateway.FetchSIWCModelCatalog(second, account, true); doneTwo <- err }()
	select {
	case two := <-entered:
		require.NotEqual(t, one, two)
	case <-time.After(3 * time.Second):
		t.Fatal("second request reused another lease's singleflight")
	}
	require.Equal(t, 2, siwcProxyActive(cache))
	cancelFirst()
	require.ErrorIs(t, <-doneOne, context.Canceled)
	close(finish)
	require.NoError(t, <-doneTwo)
	require.Eventually(t, func() bool { return siwcProxyActive(cache) == 0 }, time.Second, time.Millisecond)
	require.EqualValues(t, 2, cache.releases.Load())
}

func TestSIWCProxyWebSocketSchedulerReleaseWaitsForConnection(t *testing.T) {
	_, gateway, account, cache, _ := siwcProxyFixture(t, "pool")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, closeConnection := WithSIWCWebSocketProxyLifecycle(ctx)
	gateway.proxyResolver.RegisterAccountProxyPoolSession(ctx, "synthetic-pending-session")
	for turn := 0; turn < 3; turn++ {
		_, acquired, release, err := gateway.proxyResolver.PrepareAccountProxyPoolRequest(ctx, account)
		require.NoError(t, err)
		require.True(t, acquired)
		if turn == 0 {
			selectedCtx, releaseSelected, err := gateway.prepareSIWCProxyRequest(ctx, account)
			require.NoError(t, err)
			defer releaseSelected()
			require.NoError(t, adoptSIWCWebSocketProxyLease(selectedCtx))
		}
		state, err := cache.GetRequest(ctx, 8, account.ID, proxyPoolRequestID(ctx))
		require.NoError(t, err)
		require.NotNil(t, state)
		require.Equal(t, "synthetic-pending-session", state.SessionKey)
		release()
		require.Equal(t, 1, siwcProxyActive(cache))
		require.Zero(t, cache.releases.Load())
	}
	cancel()
	require.Equal(t, 1, siwcProxyActive(cache))
	closeConnection()
	closeConnection()
	require.Eventually(t, func() bool { return cache.releases.Load() == 1 }, time.Second, time.Millisecond)
	require.Zero(t, siwcProxyActive(cache))
}

func TestSIWCProxyWebSocketRejectedCandidateReleasesBeforeSelectedConnection(t *testing.T) {
	_, gateway, first, cache, members := siwcProxyFixture(t, "pool")
	first.Extra = map[string]any{AccountProxyPoolConfigExtraKey: AccountProxyPoolConfig{Count: 1, Concurrency: 1}}
	second := siwcInferenceAccount(20)
	second.ProxyID, second.Proxy = siwcTestProxyID(int64(9)), &Proxy{ID: 9, Protocol: ProxyProtocolPool}
	second.Extra = map[string]any{AccountProxyPoolConfigExtraKey: AccountProxyPoolConfig{Count: 1, Concurrency: 1}}
	gateway.accountRepo.(*siwcModelRepo).accounts[second.ID] = second
	members.members = append(members.members, ProxyPoolMember{ID: 91, ProxyID: 9, Scheme: ProxyProtocolHTTP, NormalizedURL: "http://synthetic-selected.invalid:8080", Enabled: true, Status: StatusActive, Weight: 1})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, closeConnection := WithSIWCWebSocketProxyLifecycle(ctx)
	defer closeConnection()
	_, acquired, releaseRejected, err := gateway.proxyResolver.PrepareAccountProxyPoolRequest(ctx, first)
	require.NoError(t, err)
	require.True(t, acquired)
	releaseRejected()
	require.Zero(t, siwcProxyActive(cache))
	require.EqualValues(t, 1, cache.releases.Load())
	_, acquired, releaseSelectedSlot, err := gateway.proxyResolver.PrepareAccountProxyPoolRequest(ctx, second)
	require.NoError(t, err)
	require.True(t, acquired)
	selectedCtx, releaseSelected, err := gateway.prepareSIWCProxyRequest(ctx, second)
	require.NoError(t, err)
	defer releaseSelected()
	require.NoError(t, adoptSIWCWebSocketProxyLease(selectedCtx))
	releaseSelectedSlot()
	cancel()
	cache.mu.Lock()
	secondActive := cache.active[[3]int64{9, 20, 91}]
	cache.mu.Unlock()
	require.Equal(t, 1, secondActive)
	require.Zero(t, siwcProxyActive(cache))
	closeConnection()
	cache.mu.Lock()
	secondActive = cache.active[[3]int64{9, 20, 91}]
	cache.mu.Unlock()
	require.Zero(t, secondActive)
	require.EqualValues(t, 2, cache.releases.Load())
}

func TestSIWCProxyPoolFailureReleasesLease(t *testing.T) {
	_, gateway, account, cache, _ := siwcProxyFixture(t, "pool")
	gateway.httpUpstream = &siwcModelHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return nil, errors.New("synthetic network failure")
	}}
	_, err := gateway.FetchSIWCModelCatalog(context.Background(), account, true)
	require.Error(t, err)
	require.NotEqual(t, "OPENAI_SIWC_PROXY_CHANGED", infraerrors.Reason(err))
	require.Zero(t, siwcProxyActive(cache))
	require.EqualValues(t, 1, cache.releases.Load())
}

type siwcProxyReadSignal struct {
	io.ReadCloser
	entered chan struct{}
	once    sync.Once
}

func (r *siwcProxyReadSignal) Read(p []byte) (int, error) {
	r.once.Do(func() { close(r.entered) })
	return r.ReadCloser.Read(p)
}

func TestSIWCProxyHTTPStreamLeaseLivesUntilCompletionOrCancel(t *testing.T) {
	for _, cancelStream := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelStream), func(t *testing.T) {
			_, gateway, account, cache, _ := siwcProxyFixture(t, "pool")
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			body := &siwcProxyReadSignal{ReadCloser: reader, entered: make(chan struct{})}
			gateway.httpUpstream = &httpUpstreamRecorder{responses: []*http.Response{
				siwcModelsResponse(`{"models":[{"slug":"visible","visibility":"list"}]}`),
				{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: body},
			}}
			payload := []byte(`{"model":"visible","input":"hello","stream":true}`)
			c, _ := siwcHTTPContext(payload, "/v1/responses")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c.Request = c.Request.WithContext(ctx)
			done := make(chan error, 1)
			go func() { _, err := gateway.Forward(ctx, c, account, payload); done <- err }()
			select {
			case <-body.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("inference stream did not start")
			}
			require.Equal(t, 1, siwcProxyActive(cache))
			require.Zero(t, cache.releases.Load())
			if cancelStream {
				cancel()
			} else {
				_, err := io.WriteString(writer, siwcCompletedTextSSE())
				require.NoError(t, err)
				_ = writer.Close()
			}
			select {
			case err := <-done:
				if !cancelStream {
					require.NoError(t, err)
				}
			case <-time.After(3 * time.Second):
				_ = writer.Close()
				t.Fatal("stream did not stop and release its lease")
			}
			require.Eventually(t, func() bool { return siwcProxyActive(cache) == 0 }, time.Second, time.Millisecond)
			require.EqualValues(t, 1, cache.releases.Load())
		})
	}
}

func TestSIWCProxyAccountTestRefreshAndInferenceSameExit(t *testing.T) {
	oauth, gateway, account, cache, _ := siwcProxyFixture(t, "pool")
	account.Credentials["expires_at"] = time.Now().Add(-time.Minute).Format(time.RFC3339)
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		siwcModelsResponse(`{"models":[{"slug":"visible","visibility":"list"}]}`),
		{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(siwcCompletedTextSSE()))},
	}}
	gateway.httpUpstream = upstream
	tests := &AccountTestService{cfg: gateway.cfg, accountRepo: gateway.accountRepo, openaiGatewayService: gateway, openAITokenProvider: gateway.openAITokenProvider, proxyResolver: gateway.proxyResolver, httpUpstream: upstream}
	c, recorder := siwcHTTPContext(nil, "/test")
	require.NoError(t, tests.testOpenAISiwcAccountConnection(c, account, "visible", "hello", AccountTestModeDefault, AccountTestOptions{}))
	require.Contains(t, recorder.Body.String(), "test_complete")
	require.Len(t, upstream.proxyURLs, 2)
	require.Equal(t, upstream.proxyURLs[0], upstream.proxyURLs[1])
	require.Equal(t, oauth.siwcClient.(*siwcTestOAuthClient).refreshProxy, upstream.proxyURLs[1])
	require.Zero(t, siwcProxyActive(cache))
	require.EqualValues(t, 1, cache.releases.Load())
}

func TestSIWCProxyCancelledRefreshPersistsRotatedCredential(t *testing.T) {
	oauth, gateway, account, cache, _ := siwcProxyFixture(t, "pool")
	client := oauth.siwcClient.(*siwcTestOAuthClient)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client.refreshFn = func(string, string) (*openai.TokenResponse, error) {
		cancel()
		return &openai.TokenResponse{AccessToken: "synthetic-after-cancel-at", RefreshToken: "synthetic-after-cancel-rt", ExpiresIn: 3600, TokenType: "Bearer", Scope: openai.SIWCScopes}, nil
	}
	_, err := oauth.RefreshSIWCAccount(ctx, account.ID)
	require.NoError(t, err)
	fresh, err := gateway.accountRepo.GetByID(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, "synthetic-after-cancel-rt", fresh.GetCredential("refresh_token"))
	require.Eventually(t, func() bool { return siwcProxyActive(cache) == 0 }, time.Second, time.Millisecond)
	require.EqualValues(t, 1, cache.releases.Load())
}

type siwcProxyWSConn struct {
	openAIWSClientConn
	cache  *siwcProxyLeaseCache
	closed chan int
	once   sync.Once
}

func (c *siwcProxyWSConn) CloseNow() error {
	c.once.Do(func() { c.closed <- siwcProxyActive(c.cache) })
	if closer, ok := c.openAIWSClientConn.(openAIWSForceCloser); ok {
		return closer.CloseNow()
	}
	return c.openAIWSClientConn.Close()
}

type siwcProxyWSDialer struct {
	localURL string
	cache    *siwcProxyLeaseCache
	routes   chan string
	closed   chan int
}

func (d *siwcProxyWSDialer) Dial(ctx context.Context, target string, headers http.Header, proxy string) (openAIWSClientConn, int, http.Header, error) {
	d.routes <- proxy
	conn, status, response, err := newDefaultOpenAIWSClientDialer().Dial(ctx, d.localURL, headers, "")
	if err != nil {
		return nil, status, response, err
	}
	return &siwcProxyWSConn{openAIWSClientConn: conn, cache: d.cache, closed: d.closed}, status, response, nil
}

func TestSIWCProxyWebSocketTwoTurnsKeepSamePhysicalLease(t *testing.T) {
	for _, cancelConnection := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelConnection), func(t *testing.T) { testSIWCProxyWebSocketTwoTurns(t, cancelConnection) })
	}
}

func testSIWCProxyWebSocketTwoTurns(t *testing.T, cancelConnection bool) {
	_, gateway, account, cache, _ := siwcProxyFixture(t, "pool")
	svc, _, local, _ := newSIWCWSService(t, func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for turn := 1; ; turn++ {
			if _, _, err := conn.Read(r.Context()); err != nil {
				return
			}
			payload := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_pool_%d","status":"completed","model":"siwc-model","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}`, turn)
			if conn.Write(r.Context(), coderws.MessageText, []byte(payload)) != nil {
				return
			}
		}
	}, account)
	svc.proxyResolver = gateway.proxyResolver
	var catalogRoute atomic.Value
	svc.httpUpstream = &siwcModelHTTP{do: func(_ *http.Request, proxy string, _ int64, _ int) (*http.Response, error) {
		catalogRoute.Store(proxy)
		return siwcModelsResponse(`{"models":[{"slug":"siwc-model","visibility":"list"}]}`), nil
	}}
	dialer := &siwcProxyWSDialer{localURL: local.localURL, cache: cache, routes: make(chan string, 1), closed: make(chan int, 1)}
	svc.openaiWSPassthroughDialer = dialer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx, closeLifecycle := WithSIWCWebSocketProxyLifecycle(ctx)
	defer closeLifecycle()
	var releaseTurn func()
	turns := make(chan int, 2)
	hooks := &OpenAIWSIngressHooks{
		BeforeTurn: func(int) error {
			_, acquired, release, err := svc.proxyResolver.PrepareAccountProxyPoolRequest(ctx, account)
			releaseTurn = release
			if err == nil && !acquired {
				return errors.New("synthetic pool slot unavailable")
			}
			return err
		},
		AfterTurn: func(_ int, _ *OpenAIForwardResult, err error) {
			if err == nil {
				releaseTurn()
				turns <- siwcProxyActive(cache)
			}
		},
	}
	client, done := siwcWSClient(t, ctx, svc, account, hooks)
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"siwc-model","input":"hello"}`)))
	readSIWCWSEvent(t, ctx, client)
	require.Equal(t, 1, <-turns)
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","previous_response_id":"resp_pool_1","input":[]}`)))
	readSIWCWSEvent(t, ctx, client)
	require.Equal(t, 1, <-turns)
	require.Equal(t, catalogRoute.Load(), <-dialer.routes)
	require.Zero(t, cache.releases.Load())
	if cancelConnection {
		cancel()
	} else {
		_ = client.CloseNow()
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("websocket relay did not stop")
	}
	require.Equal(t, 1, <-dialer.closed, "physical upstream closes before its proxy lease")
	closeLifecycle()
	require.Zero(t, siwcProxyActive(cache))
	require.EqualValues(t, 1, cache.releases.Load())
}
