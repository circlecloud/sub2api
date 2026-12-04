package openai

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func siwcTestSession() *OAuthSession {
	return &OAuthSession{OAuthFlow: SIWCFlow, State: "synthetic-state", Nonce: "synthetic-nonce", CodeVerifier: strings.Repeat("v", 43), AccountID: 10, AdminID: 20, HostID: "urn:uuid:00000000-0000-4000-8000-000000000001", AgentName: SIWCAgentName, RedirectURI: SIWCRedirectURI, CreatedAt: time.Now()}
}
func TestSIWCAuthorizationURL(t *testing.T) {
	session := siwcTestSession()
	raw, err := BuildSIWCAuthorizationURL(session, "", "")
	require.NoError(t, err)
	u, err := url.Parse(raw)
	require.NoError(t, err)
	require.Equal(t, SIWCAuthorizeURL, u.Scheme+"://"+u.Host+u.Path)
	q := u.Query()
	require.Equal(t, SIWCDynamicClientID, q.Get("client_id"))
	require.Equal(t, SIWCScopes, q.Get("scope"))
	require.Equal(t, SIWCResource, q.Get("resource"))
	require.Equal(t, SIWCRedirectURI, q.Get("redirect_uri"))
	require.Equal(t, session.Nonce, q.Get("nonce"))
	require.Equal(t, GenerateCodeChallenge(session.CodeVerifier), q.Get("code_challenge"))
	require.Empty(t, q.Get("code_verifier"))
	session.ClientID = "app_synthetic_registered"
	raw, err = BuildSIWCAuthorizationURL(session, "synthetic-id-token", "synthetic@example.invalid")
	require.NoError(t, err)
	u, _ = url.Parse(raw)
	require.Empty(t, u.Query().Get("agent_name_hint"))
	require.Equal(t, session.ClientID, u.Query().Get("client_id"))
	require.Equal(t, "synthetic-id-token", u.Query().Get("id_token_hint"))
}
func TestSIWCCallbackValidation(t *testing.T) {
	base := SIWCRedirectURI + "?state=synthetic-state&code=synthetic-code&client_id=app_synthetic_registered"
	cases := []struct {
		name, raw, registered string
		candidates            []string
		valid                 bool
	}{
		{name: "first registration", raw: base, valid: true},
		{name: "returning without ID", raw: SIWCRedirectURI + "?state=synthetic-state&code=synthetic-code", registered: "app_synthetic_registered", valid: true},
		{name: "missing first ID", raw: SIWCRedirectURI + "?state=synthetic-state&code=synthetic-code"},
		{name: "dynamic placeholder", raw: strings.Replace(base, "app_synthetic_registered", SIWCDynamicClientID, 1)},
		{name: "wrong state", raw: strings.Replace(base, "synthetic-state", "wrong-state", 1)},
		{name: "wrong host", raw: strings.Replace(base, "127.0.0.1", "localhost", 1)},
		{name: "wrong path", raw: strings.Replace(base, "/auth/callback", "/callback", 1)},
		{name: "userinfo", raw: strings.Replace(base, "127.0.0.1", "user@127.0.0.1", 1)},
		{name: "fragment", raw: base + "#"},
		{name: "duplicate state", raw: base + "&state=synthetic-state"},
		{name: "duplicate code", raw: base + "&code=other"},
		{name: "invalid encoding", raw: base + "&x=%zz"},
		{name: "issuer mismatch", raw: base + "&iss=https%3A%2F%2Fwrong.invalid"},
		{name: "error without code", raw: SIWCRedirectURI + "?state=synthetic-state&error=3p_login_workspace_scope_denied"},
		{name: "metadata mismatch", raw: base, candidates: []string{"app_other"}},
		{name: "registered mismatch", raw: base, registered: "app_other"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := siwcTestSession()
			session.ClientID = tc.registered
			parsed, err := ParseSIWCCallback(tc.raw, session, tc.candidates)
			if tc.valid {
				require.NoError(t, err)
				require.Equal(t, "app_synthetic_registered", parsed.ClientID)
			} else {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "synthetic-code")
			}
		})
	}
}
func TestSIWCSessionOwnershipTTLAndSingleConsumption(t *testing.T) {
	store := NewSessionStore()
	defer store.Stop()
	store.Set("synthetic", siwcTestSession())
	callback := SIWCRedirectURI + "?state=synthetic-state&code=synthetic-code&client_id=app_synthetic_registered"
	_, _, err := store.ConsumeSIWC("synthetic", 11, 20, callback, nil)
	require.Error(t, err)
	_, _, err = store.ConsumeSIWC("synthetic", 10, 21, callback, nil)
	require.Error(t, err)
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := store.ConsumeSIWC("synthetic", 10, 20, callback, nil); err == nil {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), successes.Load())
	old := siwcTestSession()
	old.CreatedAt = time.Now().Add(-SIWCSessionTTL - time.Second)
	store.Set("old", old)
	_, _, err = store.ConsumeSIWC("old", 10, 20, callback, nil)
	require.Error(t, err)
	store.Set("prior", siwcTestSession())
	store.Set("next", siwcTestSession())
	_, exists := store.Get("prior")
	require.False(t, exists)
}

type siwcRoundTrip func(*http.Request) (*http.Response, error)

func (f siwcRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func siwcJSONResponse(v any) *http.Response {
	body, _ := json.Marshal(v)
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(body)))}
}
func TestSIWCTokenFormsAndRevocationEndpoint(t *testing.T) {
	client := NewSIWCClient()
	requests := 0
	client.httpClient = &http.Client{Transport: siwcRoundTrip(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Method == http.MethodGet {
			require.Equal(t, SIWCDiscoveryURL, r.URL.String())
			return siwcJSONResponse(map[string]any{"issuer": SIWCIssuer, "revocation_endpoint": SIWCIssuer + "/api/accounts/oauth/revoke"}), nil
		}
		require.NoError(t, r.ParseForm())
		require.Equal(t, "app_synthetic_registered", r.PostForm.Get("client_id"))
		require.Empty(t, r.PostForm.Get("scope"))
		require.Empty(t, r.PostForm.Get("client_secret"))
		if r.URL.Path == "/api/accounts/oauth/revoke" {
			require.Equal(t, "synthetic-refresh", r.PostForm.Get("token"))
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		require.Equal(t, SIWCTokenURL, r.URL.String())
		require.Equal(t, SIWCResource, r.PostForm.Get("resource"))
		if r.PostForm.Get("grant_type") == "authorization_code" {
			require.Equal(t, SIWCRedirectURI, r.PostForm.Get("redirect_uri"))
			require.Equal(t, "synthetic-verifier", r.PostForm.Get("code_verifier"))
		} else {
			require.Equal(t, "refresh_token", r.PostForm.Get("grant_type"))
			require.Equal(t, "synthetic-refresh", r.PostForm.Get("refresh_token"))
		}
		return siwcJSONResponse(TokenResponse{AccessToken: "synthetic-access", RefreshToken: "synthetic-next", ExpiresIn: 3600, TokenType: "Bearer", Scope: SIWCScopes}), nil
	})}
	_, err := client.Exchange(context.Background(), "synthetic-code", "synthetic-verifier", SIWCRedirectURI, "app_synthetic_registered", "")
	require.NoError(t, err)
	_, err = client.Refresh(context.Background(), "synthetic-refresh", "app_synthetic_registered", "")
	require.NoError(t, err)
	require.NoError(t, client.Revoke(context.Background(), "synthetic-refresh", "app_synthetic_registered", ""))
	require.Equal(t, 4, requests)
	_, err = client.Refresh(context.Background(), "synthetic-refresh", SIWCDynamicClientID, "")
	require.Error(t, err)
	require.Equal(t, 4, requests)
}
func TestSIWCClientShadowsocksTokenAndJWKS(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	var tokenCalls, jwksCalls atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Connection", "close")
		switch SIWCIssuer + r.URL.Path {
		case SIWCTokenURL:
			tokenCalls.Add(1)
			_ = json.NewEncoder(w).Encode(TokenResponse{AccessToken: "synthetic-access", ExpiresIn: 3600, TokenType: "Bearer"})
		case SIWCJWKSURL:
			jwksCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{"kty": "RSA", "kid": "synthetic-key", "alg": "RS256", "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	originalTransport := http.DefaultTransport
	transport := originalTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, ServerName: "example.com", MinVersion: tls.VersionTLS12}
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	targets := make(chan string, 3)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				// The local SS NONE server reads the destination before relaying TLS.
				header := make([]byte, 2)
				if _, err := io.ReadFull(conn, header); err != nil || header[0] != 3 {
					return
				}
				address := make([]byte, int(header[1])+2)
				if _, err := io.ReadFull(conn, address); err != nil {
					return
				}
				port := int(address[len(address)-2])<<8 | int(address[len(address)-1])
				targets <- net.JoinHostPort(string(address[:len(address)-2]), fmt.Sprint(port))
				remote, err := net.DialTimeout("tcp", upstream.Listener.Addr().String(), time.Second)
				if err != nil {
					return
				}
				defer remote.Close()
				_ = remote.SetDeadline(time.Now().Add(5 * time.Second))
				go func() { _, _ = io.Copy(remote, conn) }()
				_, _ = io.Copy(conn, remote)
			}()
		}
	}()

	client := NewSIWCClient()
	proxyURL := "ss://none:synthetic-password@" + listener.Addr().String()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = client.Exchange(ctx, "synthetic-code", "synthetic-verifier", SIWCRedirectURI, "app_synthetic_registered", proxyURL)
	require.NoError(t, err)
	_, err = client.Refresh(ctx, "synthetic-refresh", "app_synthetic_registered", proxyURL)
	require.NoError(t, err)
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": SIWCIssuer, "sub": "synthetic-subject", "aud": "app_synthetic_registered", "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "nonce": "synthetic-nonce"})
	token.Header["kid"] = "synthetic-key"
	raw, err := token.SignedString(key)
	require.NoError(t, err)
	identity, err := client.VerifyIDToken(ctx, raw, "app_synthetic_registered", "synthetic-nonce", proxyURL)
	require.NoError(t, err)
	require.Equal(t, "synthetic-subject", identity.Subject)
	require.Equal(t, int32(2), tokenCalls.Load())
	require.Equal(t, int32(1), jwksCalls.Load())
	for range 3 {
		select {
		case target := <-targets:
			require.Equal(t, "auth.openai.com:443", target)
		case <-ctx.Done():
			t.Fatal("SIWC request did not reach the selected Shadowsocks proxy")
		}
	}
}

func TestSIWCClientRejectsInvalidProxy(t *testing.T) {
	for _, proxyURL := range []string{"ftp://127.0.0.1:1", "direct://", "http://:8080", "ss://none@127.0.0.1:1", "ss://unsupported:synthetic-password@127.0.0.1:1", "ss://2022-blake3-aes-128-gcm:synthetic-password@127.0.0.1:1"} {
		client, err := NewSIWCClient().client(proxyURL)
		require.Error(t, err)
		require.Nil(t, client)
		require.NotContains(t, err.Error(), "synthetic-password")
	}
}

func TestSIWCClientProxyDialFailureDoesNotConnectDirectly(t *testing.T) {
	var directCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		directCalls.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	proxyAddress := listener.Addr().String()
	require.NoError(t, listener.Close())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err = NewSIWCClient().request(ctx, http.MethodGet, upstream.URL, "ss://none:synthetic-password@"+proxyAddress, nil, nil)
	require.Error(t, err)
	require.Zero(t, directCalls.Load())
}

func TestSIWCIDTokenJWKSVerification(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	client := NewSIWCClient()
	var calls atomic.Int32
	client.httpClient = &http.Client{Transport: siwcRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		require.Equal(t, SIWCJWKSURL, r.URL.String())
		return siwcJSONResponse(map[string]any{"keys": []any{map[string]string{"kty": "RSA", "kid": "synthetic-key", "alg": "RS256", "use": "sig", "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}}), nil
	})}
	makeClaims := func() jwt.MapClaims {
		return jwt.MapClaims{"iss": SIWCIssuer, "sub": "synthetic-subject", "aud": "app_synthetic_registered", "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "nonce": "synthetic-nonce", "email": "synthetic@example.invalid"}
	}
	tests := []struct {
		name   string
		mutate func(jwt.MapClaims)
		valid  bool
	}{
		{name: "valid", valid: true},
		{name: "wrong issuer", mutate: func(c jwt.MapClaims) { c["iss"] = "https://other.invalid" }},
		{name: "wrong audience", mutate: func(c jwt.MapClaims) { c["aud"] = "app_other" }},
		{name: "expired", mutate: func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Minute).Unix() }},
		{name: "missing expiry", mutate: func(c jwt.MapClaims) { delete(c, "exp") }},
		{name: "missing subject", mutate: func(c jwt.MapClaims) { delete(c, "sub") }},
		{name: "missing iat", mutate: func(c jwt.MapClaims) { delete(c, "iat") }},
		{name: "future iat", mutate: func(c jwt.MapClaims) { c["iat"] = time.Now().Add(time.Hour).Unix() }},
		{name: "wrong nonce", mutate: func(c jwt.MapClaims) { c["nonce"] = "other" }},
		{name: "multiple audience missing azp", mutate: func(c jwt.MapClaims) { c["aud"] = []string{"app_synthetic_registered", "app_other"} }},
		{name: "wrong azp", mutate: func(c jwt.MapClaims) { c["azp"] = "app_other" }},
		{name: "multiple audience with azp", mutate: func(c jwt.MapClaims) {
			c["aud"] = []string{"app_synthetic_registered", "app_other"}
			c["azp"] = "app_synthetic_registered"
		}, valid: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			claims := makeClaims()
			if tc.mutate != nil {
				tc.mutate(claims)
			}
			token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
			token.Header["kid"] = "synthetic-key"
			raw, err := token.SignedString(key)
			require.NoError(t, err)
			identity, err := client.VerifyIDToken(context.Background(), raw, "app_synthetic_registered", "synthetic-nonce", "")
			if tc.valid {
				require.NoError(t, err)
				require.Equal(t, "synthetic-subject", identity.Subject)
			} else {
				require.Error(t, err)
			}
		})
	}
	for _, clientID := range []string{ClientID, WebOAuthClientID} {
		claims := makeClaims()
		claims["aud"] = []string{clientID}
		claims["email_verified"] = true
		delete(claims, "nonce")
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = "synthetic-key"
		raw, err := token.SignedString(key)
		require.NoError(t, err)
		identity, err := client.VerifyOAuthIDToken(context.Background(), raw, clientID, "")
		require.NoError(t, err)
		require.True(t, identity.EmailVerified)
		require.Equal(t, "synthetic@example.invalid", identity.Email)
		_, err = client.VerifyOAuthIDToken(context.Background(), raw+"forged", clientID, "")
		require.Error(t, err)
	}
	require.Equal(t, int32(1), calls.Load())
	forged := jwt.NewWithClaims(jwt.SigningMethodHS256, makeClaims())
	forged.Header["kid"] = "synthetic-key"
	raw, err := forged.SignedString([]byte("synthetic-hmac"))
	require.NoError(t, err)
	_, err = client.VerifyIDToken(context.Background(), raw, "app_synthetic_registered", "synthetic-nonce", "")
	require.Error(t, err)
	raw = fmt.Sprintf("%s.%s.", base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","kid":"synthetic-key"}`)), base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"synthetic"}`)))
	_, err = client.VerifyIDToken(context.Background(), raw, "app_synthetic_registered", "synthetic-nonce", "")
	require.Error(t, err)
}

func TestOAuthAccessTokenJWKSVerification(t *testing.T) {
	const (
		kid          = "synthetic-access-key"
		email        = "parent@example.invalid"
		profileClaim = "https://api.openai.com/profile"
		authClaim    = "https://api.openai.com/auth"
	)
	ctx := context.Background()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	wrongKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	jwks := map[string]any{"keys": []any{map[string]string{
		"kty": "RSA", "kid": kid, "alg": "RS256", "use": "sig",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}}
	var calls int
	client := &SIWCClient{httpClient: &http.Client{Transport: siwcRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, SIWCJWKSURL, r.URL.String())
		require.Nil(t, r.Body)
		require.Equal(t, http.Header{"Accept": {"application/json"}}, r.Header)
		return siwcJSONResponse(jwks), nil
	})}}
	now := time.Now()
	validClaims := func() jwt.MapClaims {
		return jwt.MapClaims{
			"iss": SIWCIssuer, "sub": "synthetic-subject", "aud": []string{SIWCResource},
			"exp": now.Add(time.Hour).Unix(), "iat": now.Add(-time.Minute).Unix(), "client_id": ClientID,
			profileClaim:         map[string]any{"email": email, "email_verified": true},
			authClaim:            map[string]any{"chatgpt_account_id": "signed-account", "chatgpt_user_id": "signed-user"},
			"chatgpt_account_id": "root-account", "chatgpt_user_id": "root-user",
		}
	}
	sign := func(t *testing.T, claims jwt.MapClaims, signingMethod jwt.SigningMethod, signingKey any, keyID string) string {
		t.Helper()
		token := jwt.NewWithClaims(signingMethod, claims)
		token.Header["kid"] = keyID
		token.Header["jku"] = "https://untrusted.invalid/keys"
		raw, err := token.SignedString(signingKey)
		require.NoError(t, err)
		return raw
	}

	for _, tc := range []struct {
		name   string
		mutate func(jwt.MapClaims)
		valid  bool
	}{
		{name: "verified profile and client_id", valid: true},
		{name: "verified root and azp", valid: true, mutate: func(c jwt.MapClaims) {
			delete(c, profileClaim)
			delete(c, "client_id")
			c["email"], c["email_verified"], c["azp"], c["aud"] = email, true, ClientID, SIWCResource
		}},
		{name: "matching verified emails and client claims", valid: true, mutate: func(c jwt.MapClaims) {
			c["email"], c["email_verified"], c["azp"] = "Parent@EXAMPLE.INVALID", true, ClientID
		}},
		{name: "ID token audience", mutate: func(c jwt.MapClaims) { c["aud"] = []string{ClientID} }},
		{name: "wrong issuer", mutate: func(c jwt.MapClaims) { c["iss"] = "https://wrong.invalid" }},
		{name: "wrong client_id", mutate: func(c jwt.MapClaims) { c["client_id"] = WebOAuthClientID }},
		{name: "conflicting azp", mutate: func(c jwt.MapClaims) { c["azp"] = WebOAuthClientID }},
		{name: "null azp", mutate: func(c jwt.MapClaims) { c["azp"] = nil }},
		{name: "missing client claim", mutate: func(c jwt.MapClaims) { delete(c, "client_id") }},
		{name: "expired", mutate: func(c jwt.MapClaims) { c["exp"] = now.Add(-time.Minute).Unix() }},
		{name: "missing expiry", mutate: func(c jwt.MapClaims) { delete(c, "exp") }},
		{name: "missing subject", mutate: func(c jwt.MapClaims) { delete(c, "sub") }},
		{name: "missing iat", mutate: func(c jwt.MapClaims) { delete(c, "iat") }},
		{name: "future iat", mutate: func(c jwt.MapClaims) { c["iat"] = now.Add(time.Minute).Unix() }},
		{name: "future nbf", mutate: func(c jwt.MapClaims) { c["nbf"] = now.Add(time.Minute).Unix() }},
		{name: "past nbf", valid: true, mutate: func(c jwt.MapClaims) { c["nbf"] = now.Add(-time.Minute).Unix() }},
		{name: "conflicting emails", mutate: func(c jwt.MapClaims) { c["email"] = "another@example.invalid" }},
		{name: "conflicting verification", mutate: func(c jwt.MapClaims) { c["email"], c["email_verified"] = email, false }},
		{name: "unverified email", mutate: func(c jwt.MapClaims) {
			c[profileClaim] = map[string]any{"email": email, "email_verified": false}
		}},
		{name: "verification on separate claim", mutate: func(c jwt.MapClaims) {
			c[profileClaim] = map[string]any{"email": email}
			c["email_verified"] = true
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := validClaims()
			if tc.mutate != nil {
				tc.mutate(claims)
			}
			raw := sign(t, claims, jwt.SigningMethodRS256, key, kid)
			identity, err := client.VerifyOAuthAccessToken(ctx, raw, ClientID, "")
			if !tc.valid {
				require.ErrorIs(t, err, errOAuthAccessTokenInvalid)
				require.Nil(t, identity)
				return
			}
			require.NoError(t, err)
			require.Equal(t, &OAuthAccessIdentity{Email: email, ChatGPTAccountID: "signed-account", ChatGPTUserID: "signed-user"}, identity)
		})
	}
	for _, raw := range []string{
		sign(t, validClaims(), jwt.SigningMethodRS256, wrongKey, kid),
		sign(t, validClaims(), jwt.SigningMethodHS256, []byte("synthetic-hmac"), kid),
		sign(t, validClaims(), jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, kid),
	} {
		identity, err := client.VerifyOAuthAccessToken(ctx, raw, ClientID, "")
		require.ErrorIs(t, err, errOAuthAccessTokenInvalid)
		require.Nil(t, identity)
	}
	require.Equal(t, 1, calls)
	unknownKeyToken := sign(t, validClaims(), jwt.SigningMethodRS256, key, "unknown-key")
	identity, err := client.VerifyOAuthAccessToken(ctx, unknownKeyToken, ClientID, "")
	require.ErrorIs(t, err, errOAuthAccessTokenInvalid)
	require.Nil(t, identity)
	require.Equal(t, 2, calls)

	t.Run("temporary network or JWKS failure", func(t *testing.T) {
		for _, failure := range []siwcRoundTrip{
			func(*http.Request) (*http.Response, error) {
				return nil, errors.New("synthetic-sensitive-network-error")
			},
			func(*http.Request) (*http.Response, error) {
				response := siwcJSONResponse(map[string]string{"error": "synthetic-sensitive-upstream-error"})
				response.StatusCode = http.StatusServiceUnavailable
				return response, nil
			},
		} {
			unavailable := &SIWCClient{httpClient: &http.Client{Transport: failure}}
			raw := sign(t, validClaims(), jwt.SigningMethodRS256, key, kid)
			identity, err := unavailable.VerifyOAuthAccessToken(ctx, raw, ClientID, "")
			require.ErrorIs(t, err, ErrOAuthAccessTokenKeysUnavailable)
			require.EqualError(t, err, "OpenAI access token signing keys unavailable")
			require.Nil(t, identity)

			identity, err = unavailable.VerifyOAuthAccessToken(ctx, raw, WebOAuthClientID, "")
			require.ErrorIs(t, err, errOAuthAccessTokenInvalid)
			require.EqualError(t, err, "OpenAI access token verification failed")
			require.Nil(t, identity)
		}
	})
}
