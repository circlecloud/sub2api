package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	coderws "github.com/coder/websocket"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

type siwcProxyRefreshGate struct{ calls int }

func (g *siwcProxyRefreshGate) acquire(context.Context) (func(), error) {
	g.calls++
	return func() {}, nil
}

func TestSIWCProxyProductionRefreshWrappersRetainExit(t *testing.T) {
	for _, entry := range []string{"background_rate_gate", "oauth_recovery"} {
		t.Run(entry, func(t *testing.T) {
			oauth, gateway, account, cache, _ := siwcProxyFixture(t, "pool")
			account.Credentials["expires_at"] = time.Now().Add(-time.Minute).Format(time.RFC3339)
			client := oauth.siwcClient.(*siwcTestOAuthClient)
			upstream := &httpUpstreamRecorder{err: errors.New("unexpected SIWC HTTP request")}
			gateway.httpUpstream = upstream
			client.refreshFn = func(_, _ string) (*openai.TokenResponse, error) {
				require.Equal(t, 1, siwcProxyActive(cache))
				require.Zero(t, cache.releases.Load())
				return client.token, nil
			}
			executor := NewOpenAITokenRefresher(oauth, gateway.accountRepo)
			switch entry {
			case "background_rate_gate":
				service := &TokenRefreshService{accountRepo: gateway.accountRepo, refreshAPI: oauth.siwcRefreshAPI}
				gate := &siwcProxyRefreshGate{}
				require.NoError(t, service.refreshWithRetryWithRateGate(context.Background(), account, executor, executor, time.Minute, gate))
				require.Equal(t, 1, gate.calls)
			case "oauth_recovery":
				queue := &OpenAIOAuthRecoveryQueue{refreshAPI: oauth.siwcRefreshAPI, refresher: executor}
				result, err := queue.forceRefreshWithRefreshAPI(context.Background(), account)
				require.NoError(t, err)
				require.True(t, result.Refreshed)
			}
			require.Contains(t, client.refreshProxy, "synthetic-pool-")
			require.Equal(t, client.refreshProxy, client.verifyProxy)
			fresh, err := gateway.accountRepo.GetByID(t.Context(), account.ID)
			require.NoError(t, err)
			require.Equal(t, "synthetic-rotated-rt", fresh.GetCredential("refresh_token"))
			require.Empty(t, upstream.requests)
			require.Zero(t, siwcProxyActive(cache))
			require.EqualValues(t, 1, cache.releases.Load())
		})
	}
}

func TestSIWCProxyMissingServicesPrecedePoolFailure(t *testing.T) {
	for _, protocol := range []string{"responses", "chat", "messages", "account_test"} {
		t.Run(protocol, func(t *testing.T) {
			_, gateway, account, _, members := siwcProxyFixture(t, "pool")
			gateway.openAITokenProvider = nil
			members.err = errors.New("synthetic pool unavailable")
			payload := []byte(`{"model":"visible","input":"hello"}`)
			if protocol == "chat" || protocol == "messages" {
				payload = []byte(`{"model":"visible","messages":[{"role":"user","content":"hello"}],"max_tokens":16}`)
			}
			c, _ := siwcHTTPContext(payload, "/v1/"+protocol)
			if protocol == "account_test" {
				tests := &AccountTestService{proxyResolver: gateway.proxyResolver}
				err := tests.testOpenAISiwcAccountConnection(c, account, "visible", "hello", AccountTestModeDefault, AccountTestOptions{})
				require.ErrorContains(t, err, "SIWC account test authentication is unavailable")
			} else {
				_, err := runSIWCHTTP(t, gateway, c, account, payload, protocol)
				require.ErrorContains(t, err, "SIWC token provider is unavailable")
			}
			require.Zero(t, members.listCalls)
		})
	}
}

func TestSIWCProxyRetainCancellationSharesOneOwner(t *testing.T) {
	_, gateway, account, cache, _ := siwcProxyFixture(t, "pool")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, release, err := gateway.prepareSIWCProxyRequest(ctx, account)
	require.NoError(t, err)
	pinned := ctx.Value(siwcProxyContextKey{}).(*siwcRequestProxy)
	resolved := pinned.resolved
	key := proxyPoolRequestLeaseKey{resolved.assignmentScope, resolved.ProxyID, account.ID, resolved.requestID, resolved.leaseToken, *resolved.MemberID}
	assignment := gateway.proxyResolver.assignment
	first, err := assignment.retainRequestLease(ctx, key)
	require.NoError(t, err)
	second, err := assignment.retainRequestLease(ctx, key)
	require.NoError(t, err)
	var group sync.WaitGroup
	group.Add(2)
	go func() { defer group.Done(); cancel() }()
	go func() { defer group.Done(); release() }()
	group.Wait()
	require.Equal(t, 1, siwcProxyActive(cache))
	require.Zero(t, cache.releases.Load())
	first()
	first()
	require.Equal(t, 1, siwcProxyActive(cache))
	second()
	second()
	release()
	require.Zero(t, siwcProxyActive(cache))
	require.EqualValues(t, 1, cache.releases.Load())
	_, err = assignment.retainRequestLease(context.Background(), key)
	require.Error(t, err)
	count := 0
	assignment.requestLeases.Range(func(any, any) bool { count++; return true })
	require.Zero(t, count)
}

type siwcCancelledResponseClient struct {
	*openai.SIWCClient
	cancel         context.CancelFunc
	verifyDeadline atomic.Int64
}

func (c *siwcCancelledResponseClient) Refresh(ctx context.Context, refresh, id, proxy string) (*openai.TokenResponse, error) {
	result, err := c.SIWCClient.Refresh(ctx, refresh, id, proxy)
	if err == nil {
		c.cancel()
	}
	return result, err
}
func (c *siwcCancelledResponseClient) VerifyIDToken(ctx context.Context, token, id, nonce, proxy string) (*openai.SIWCIdentity, error) {
	if deadline, ok := ctx.Deadline(); ok {
		c.verifyDeadline.Store(deadline.UnixNano())
	}
	return c.SIWCClient.VerifyIDToken(ctx, token, id, nonce, proxy)
}

type siwcRefreshCleanupRepo struct {
	*siwcTestAccountRepo
	savedDeadline atomic.Int64
}

func (r *siwcRefreshCleanupRepo) UpdateOpenAISIWCCredentialsIfUnchanged(ctx context.Context, id int64, expected map[string]any, proxy *int64, credentials map[string]any) (bool, error) {
	if deadline, ok := ctx.Deadline(); ok {
		r.savedDeadline.Store(deadline.UnixNano())
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return r.siwcTestAccountRepo.UpdateOpenAISIWCCredentialsIfUnchanged(ctx, id, expected, proxy, credentials)
}

// Both token and uncached JWKS traffic use a local CONNECT proxy and TLS server.
// Direct dials are rejected, so this fixture cannot reach an external service.
func siwcRefreshTLSProxy(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Connection", "close"); handler(w, r) }))
	t.Cleanup(upstream.Close)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "auth.openai.com:443" {
			http.Error(w, "unexpected synthetic target", 400)
			return
		}
		remote, err := net.Dial("tcp", upstream.Listener.Addr().String())
		if err != nil {
			http.Error(w, "synthetic proxy failure", 502)
			return
		}
		client, buffer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			_ = remote.Close()
			return
		}
		defer client.Close()
		defer remote.Close()
		_, _ = io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
		done := make(chan struct{})
		go func() { _, _ = io.Copy(remote, buffer); _ = remote.Close(); close(done) }()
		_, _ = io.Copy(client, remote)
		_ = client.Close()
		<-done
	}))
	t.Cleanup(proxy.Close)
	original := http.DefaultTransport
	transport := original.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // Isolated synthetic certificate.
	allowed := proxy.Listener.Addr().String()
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != allowed {
			return nil, errors.New("synthetic fixture forbids external dials")
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	http.DefaultTransport = transport
	t.Cleanup(func() { transport.CloseIdleConnections(); http.DefaultTransport = original })
	return proxy.URL
}

func TestSIWCProxyCancelledResponseVerifiesUncachedJWKSBeforeSave(t *testing.T) {
	for _, mode := range []string{"valid", "invalid_identity", "cleanup_timeout", "cancel_before_response"} {
		t.Run(mode, func(t *testing.T) {
			oauth, gateway, account, cache, members := siwcProxyFixture(t, "pool")
			key, err := rsa.GenerateKey(rand.Reader, 2048)
			require.NoError(t, err)
			claims := jwt.MapClaims{"iss": openai.SIWCIssuer, "sub": account.GetCredential("verified_subject"), "aud": account.GetCredential("client_id"), "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix()}
			if mode == "invalid_identity" {
				claims["aud"] = "synthetic-wrong-client"
			}
			token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
			token.Header["kid"] = "synthetic-key"
			raw, err := token.SignedString(key)
			require.NoError(t, err)
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			var jwksCalls, unexpectedCalls atomic.Int32
			tokenEntered := make(chan struct{})
			releaseHandlers := make(chan struct{})
			defer close(releaseHandlers)
			proxyURL := siwcRefreshTLSProxy(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/accounts/oauth/token":
					if mode == "cancel_before_response" {
						_, _ = io.Copy(io.Discard, r.Body)
						close(tokenEntered)
						select {
						case <-r.Context().Done():
						case <-releaseHandlers:
						}
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "synthetic-cleanup-at", "refresh_token": "synthetic-cleanup-rt", "id_token": raw, "token_type": "Bearer", "expires_in": 3600, "scope": openai.SIWCScopes})
				case "/.well-known/jwks.json":
					jwksCalls.Add(1)
					require.ErrorIs(t, parent.Err(), context.Canceled)
					require.Equal(t, 1, siwcProxyActive(cache), "JWKS must retain the original pool slot after cancellation")
					if mode == "cleanup_timeout" {
						select {
						case <-r.Context().Done():
						case <-releaseHandlers:
						}
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{"kty": "RSA", "kid": "synthetic-key", "alg": "RS256", "use": "sig", "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
				default:
					unexpectedCalls.Add(1)
					http.Error(w, "unexpected synthetic path", 400)
				}
			})
			members.members = members.members[:1]
			members.members[0].NormalizedURL = proxyURL
			repo := &siwcRefreshCleanupRepo{siwcTestAccountRepo: gateway.accountRepo.(*siwcTestAccountRepo)}
			oauth.siwcAccountRepo, oauth.siwcRefreshAPI.accountRepo, gateway.accountRepo = repo, repo, repo
			client := &siwcCancelledResponseClient{SIWCClient: openai.NewSIWCClient(), cancel: cancel}
			oauth.siwcClient = client
			started := time.Now()
			done := make(chan error, 1)
			go func() { _, err := oauth.RefreshSIWCAccount(parent, account.ID); done <- err }()
			if mode == "cancel_before_response" {
				select {
				case <-tokenEntered:
					cancel()
				case <-time.After(3 * time.Second):
					t.Fatal("refresh did not reach the synthetic token endpoint")
				}
			}
			var refreshErr error
			select {
			case refreshErr = <-done:
			case <-time.After(siwcRefreshFinalizationTimeout + 3*time.Second):
				t.Fatal("refresh finalization exceeded its bound")
			}
			fresh, err := repo.GetByID(context.Background(), account.ID)
			require.NoError(t, err)
			if mode == "valid" {
				require.NoError(t, refreshErr)
				require.Equal(t, "synthetic-cleanup-rt", fresh.GetCredential("refresh_token"))
				require.Equal(t, client.verifyDeadline.Load(), repo.savedDeadline.Load(), "identity verification and CAS share one deadline")
			} else {
				require.Error(t, refreshErr)
				require.Equal(t, account.GetCredential("refresh_token"), fresh.GetCredential("refresh_token"))
				require.Zero(t, repo.savedDeadline.Load())
			}
			require.Zero(t, unexpectedCalls.Load())
			if mode == "cancel_before_response" {
				require.Zero(t, jwksCalls.Load())
			} else {
				require.EqualValues(t, 1, jwksCalls.Load())
				require.NotZero(t, client.verifyDeadline.Load())
			}
			if mode == "cleanup_timeout" {
				require.Less(t, time.Since(started), siwcRefreshFinalizationTimeout+2*time.Second)
			}
			require.Eventually(t, func() bool { return siwcProxyActive(cache) == 0 }, time.Second, time.Millisecond)
			require.EqualValues(t, 1, cache.releases.Load())
			count := 0
			oauth.proxyResolver.assignment.requestLeases.Range(func(any, any) bool { count++; return true })
			require.Zero(t, count, fmt.Sprintf("lease owner leaked for %s", mode))
		})
	}
}

func TestSIWCProxyWebSocketMissingAuthenticationPrecedesPoolFailure(t *testing.T) {
	_, gateway, account, _, members := siwcProxyFixture(t, "pool")
	svc, _, _, _ := newSIWCWSService(t, func(http.ResponseWriter, *http.Request) { t.Error("unconfigured SIWC reached an upstream") }, account)
	svc.proxyResolver, svc.openAITokenProvider = gateway.proxyResolver, nil
	members.err = errors.New("synthetic pool unavailable")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, done := siwcWSClient(t, ctx, svc, account, nil)
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"siwc-model","input":"hello"}`)))
	require.Contains(t, string(readSIWCWSEvent(t, ctx, client)), "OPENAI_SIWC_AUTH_UNAVAILABLE")
	_ = client.CloseNow()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("unconfigured SIWC websocket did not stop")
	}
	require.Zero(t, members.listCalls)
}
