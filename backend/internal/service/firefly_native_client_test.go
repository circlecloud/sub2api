package service

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type fireFlyCountingCloseReader struct {
	reader io.Reader
	read   int
	closed bool
}

type fireFlyBrowserSessionStub struct {
	httpClient  *http.Client
	plainClient *http.Client
	jar         http.CookieJar
	remembered  []string
}

func (s *fireFlyBrowserSessionStub) HTTPClient() *http.Client { return s.httpClient }

func (s *fireFlyBrowserSessionStub) PlainHTTPClient() *http.Client { return s.plainClient }

func (s *fireFlyBrowserSessionStub) CookieJar() http.CookieJar { return s.jar }

func (s *fireFlyBrowserSessionStub) RememberURL(rawURL string) {
	s.remembered = append(s.remembered, rawURL)
}

func (s *fireFlyBrowserSessionStub) CloseIdleConnections() {}

type fireFlyOutboundValidatorFunc func(req *http.Request) error

func (fn fireFlyOutboundValidatorFunc) ValidateRequestHost(req *http.Request) error {
	return fn(req)
}

func (r *fireFlyCountingCloseReader) Read(dst []byte) (int, error) {
	n, err := r.reader.Read(dst)
	r.read += n
	return n, err
}

func (r *fireFlyCountingCloseReader) Close() error {
	r.closed = true
	return nil
}

func TestFireFlyIMSBrowserHeadersUseConfiguredUserAgentVersion(t *testing.T) {
	tests := []struct {
		name      string
		settings  *FireFlySettings
		wantUA    string
		wantMajor string
	}{
		{
			name:      "default user agent",
			wantUA:    defaultFireFlyUserAgent,
			wantMajor: "151",
		},
		{
			name:      "custom chrome user agent",
			settings:  &FireFlySettings{UserAgent: "Mozilla/5.0 Chrome/126.0.6478.127 Safari/537.36"},
			wantUA:    "Mozilla/5.0 Chrome/126.0.6478.127 Safari/537.36",
			wantMajor: "126",
		},
		{
			name:      "custom chromium user agent",
			settings:  &FireFlySettings{UserAgent: "Mozilla/5.0 Chromium/128.1.2.3 Safari/537.36"},
			wantUA:    "Mozilla/5.0 Chromium/128.1.2.3 Safari/537.36",
			wantMajor: "128",
		},
		{
			name:      "unparseable user agent keeps header and uses fallback version",
			settings:  &FireFlySettings{UserAgent: "configured-custom-browser"},
			wantUA:    "configured-custom-browser",
			wantMajor: fireFlyBrowserMajorVersionFallback,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := make(http.Header)
			setFireFlyIMSBrowserFormHeaders(header, "cross-site", tt.settings)

			require.Equal(t, tt.wantUA, header.Get("User-Agent"))
			require.Equal(t, fmt.Sprintf(`"Chromium";v="%s", "Google Chrome";v="%s", "Not_A Brand";v="99"`, tt.wantMajor, tt.wantMajor), header.Get("Sec-Ch-Ua"))
		})
	}
}

func TestFireFlyIMSTokenPreflightURLRemovesOnlyJSLVersion(t *testing.T) {
	preflightURL, err := fireFlyIMSTokenPreflightURL("https://ims.example.test:8443/ims/check/v6/token?keep=one&jslVersion=v2-test&keep=two&JslVersion=case-sensitive#fragment")

	require.NoError(t, err)
	parsed, err := url.Parse(preflightURL)
	require.NoError(t, err)
	require.Equal(t, "https", parsed.Scheme)
	require.Equal(t, "ims.example.test:8443", parsed.Host)
	require.Equal(t, "/ims/check/v6/token", parsed.Path)
	require.Equal(t, "fragment", parsed.Fragment)
	require.Equal(t, []string{"one", "two"}, parsed.Query()["keep"])
	require.Equal(t, "case-sensitive", parsed.Query().Get("JslVersion"))
	require.NotContains(t, parsed.Query(), "jslVersion")
}

func TestFireFlyIMSTokenPreflightURLRejectsUnsafeConfiguration(t *testing.T) {
	for _, raw := range []string{
		"ftp://ims.example.test/token?jslVersion=v2",
		"https:///token?jslVersion=v2",
		"https://user:secret@ims.example.test/token?jslVersion=v2",
		"https://ims.example.test/token?value=%zz",
	} {
		t.Run(raw, func(t *testing.T) {
			preflightURL, err := fireFlyIMSTokenPreflightURL(raw)

			require.Error(t, err)
			require.Empty(t, preflightURL)
			require.Equal(t, "invalid firefly IMS token URL configuration", err.Error())
			require.NotContains(t, err.Error(), raw)
		})
	}
}

func TestFireFlyAnonymousSessionClientMintTokenPreflightsWithSameClientAndCookieJar(t *testing.T) {
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	preflightBody := &fireFlyCountingCloseReader{reader: strings.NewReader(strings.Repeat("x", fireFlyIMSTokenPreflightReadLimit+1024))}
	var requests []*http.Request
	transport := fireFlyBFPRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		clone := req.Clone(req.Context())
		clone.Header = req.Header.Clone()
		requests = append(requests, clone)
		formBytes, readErr := io.ReadAll(req.Body)
		require.NoError(t, readErr)
		form, parseErr := url.ParseQuery(string(formBytes))
		require.NoError(t, parseErr)
		switch len(requests) {
		case 1:
			require.Empty(t, req.URL.Query().Get("jslVersion"))
			require.Equal(t, "one", req.URL.Query().Get("keep"))
			require.Empty(t, form.Get("fingerprint_request_id"))
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Header: http.Header{
					"Content-Type": []string{"application/json"},
					"Set-Cookie":   []string{"relay=preflight-cookie; Domain=ims.example.test; Path=/; Secure; HttpOnly"},
				},
				Body:    preflightBody,
				Request: req,
			}, nil
		case 2:
			require.Equal(t, "v2-custom", req.URL.Query().Get("jslVersion"))
			require.Equal(t, "one", req.URL.Query().Get("keep"))
			require.Equal(t, "fp-123", form.Get("fingerprint_request_id"))
			require.Contains(t, req.Header.Get("Cookie"), "relay=preflight-cookie")
			return fireFlyBFPTestResponse(req, http.StatusOK, `{"access_token":"ims-token","guestId":"ims-guest","expires_in":3600}`), nil
		default:
			t.Fatalf("unexpected IMS request %d: %s", len(requests), req.URL.String())
			return nil, nil
		}
	})
	httpClient := &http.Client{Transport: transport, Jar: jar}
	client := NewFireFlyAnonymousSessionClient()

	token, err := client.MintToken(context.Background(), httpClient, "fp-123", &FireFlySettings{
		IMSTokenURL: "https://ims.example.test/ims/check/v6/token?jslVersion=v2-custom&keep=one",
		ClientID:    "custom-client",
		TokenScope:  "scope-a,scope-b",
	})

	require.NoError(t, err)
	require.Equal(t, "ims-token", token.AccessToken)
	require.Contains(t, token.CookieHeader, "relay=preflight-cookie")
	require.Len(t, requests, 2)
	require.True(t, preflightBody.closed)
	require.LessOrEqual(t, preflightBody.read, fireFlyIMSTokenPreflightReadLimit+1)
}

func TestFireFlyImageProgressMissingIMSTokenUsesSafeDiagnostic(t *testing.T) {
	reason := imageProgressSafeErrorReason(fmt.Errorf("mint token: %w", errFireFlyIMSTokenResponseMissingAccessToken))

	require.Equal(t, fireFlyIMSTokenMissingAccessTokenClientMessage, reason)
	require.NotContains(t, reason, "Bearer")
	require.NotContains(t, reason, "https://")
	require.NotContains(t, reason, "fingerprint")
}

func TestFireFlyNativeClientAcquireSessionMintsTokenForLegacyCachedDevice(t *testing.T) {
	device := testFireFlyAnonymousDevice()
	account := testFireFlyImageAccount()
	pool := testFireFlyAnonymousPool(account.ID, device)
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","guestId":"guest","expires_in":3600}`)}
	client := NewFireFlyImageClient(upstream)

	session, err := client.AcquireSession(context.Background(), pool, account, &FireFlySettings{IMSTokenURL: "https://ims.example.test/token"}, device.ProxyURL)

	require.NoError(t, err)
	require.NotNil(t, session)
	require.NotNil(t, upstream.lastReq)
}

func TestFireFlyNativeClientAcquireSessionRefreshesExpiredCachedSessionWithSavedCookie(t *testing.T) {
	account := testFireFlyImageAccount()
	device := testFireFlyAnonymousDevice()
	device.ProxyURL = "http://refresh-cache.example:8080"
	token := &FireFlyToken{
		AccessToken:  "cached-token",
		GuestID:      "cached-guest",
		ExpiresAt:    time.Now().Add(-time.Minute),
		CookieHeader: "gds=old-gds; gas=old-gas; relay=fake-relay",
	}
	session, err := newFireFlyAnonymousSession(device, token, device.ProxyURL)
	require.NoError(t, err)
	pool := NewFireFlyAnonymousPool()
	markFireFlyAnonymousSessionLeaseAccount(session, account.ID)
	pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{session}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":1,"token":{"exp":"1"}}`),
		{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
				"Set-Cookie":   []string{"gas=new-gas; Domain=.services.adobe.com; Path=/; Secure; HttpOnly"},
			},
			Body: io.NopCloser(strings.NewReader(`{"access_token":"refreshed-token","guestId":"refreshed-guest","expires_in":3600}`)),
		},
	}}
	client := NewFireFlyImageClient(upstream)

	out, err := client.AcquireSession(context.Background(), pool, account, &FireFlySettings{
		IMSTokenURL: defaultFireFlyIMSTokenURL,
		ClientID:    "refresh-client",
		Origin:      "https://refresh-origin.example.test",
		Referer:     "https://refresh-referer.example.test/",
		UserAgent:   "refresh-agent",
		TokenScope:  "refresh-scope",
	}, device.ProxyURL)

	require.NoError(t, err)
	require.Same(t, session, out)
	require.True(t, out.CacheHit)
	require.Equal(t, "refreshed-token", out.AccessToken)
	require.Equal(t, "refreshed-guest", out.GuestID)
	require.Contains(t, out.CookieHeader, "gds=old-gds")
	require.Contains(t, out.CookieHeader, "gas=new-gas")
	require.Len(t, upstream.requests, 2)
	refreshReq := upstream.requests[1]
	require.Equal(t, "adobeid-na1.services.adobe.com", refreshReq.URL.Host)
	require.Equal(t, "/ims/check/v6/token", refreshReq.URL.Path)
	require.Equal(t, "same-site", refreshReq.Header.Get("Sec-Fetch-Site"))
	require.Equal(t, "https://refresh-origin.example.test", refreshReq.Header.Get("Origin"))
	require.Equal(t, "https://refresh-referer.example.test/", refreshReq.Header.Get("Referer"))
	require.Equal(t, "refresh-agent", refreshReq.Header.Get("User-Agent"))
	require.Equal(t, "gds=old-gds; gas=old-gas; relay=fake-relay", refreshReq.Header.Get("Cookie"))
	values, err := url.ParseQuery(string(upstream.bodies[1]))
	require.NoError(t, err)
	require.Equal(t, "refresh-client", values.Get("client_id"))
	require.Equal(t, "refresh-scope", values.Get("scope"))
	require.Empty(t, values.Get("fingerprint_request_id"))
	require.Empty(t, values.Get("guest_allowed"))
}

func TestFireFlyNativeClientRefreshMissingAccessTokenDoesNotPartiallyUpdateSession(t *testing.T) {
	account := testFireFlyImageAccount()
	device := testFireFlyAnonymousDevice()
	oldExpiresAt := time.Now().Add(time.Hour)
	oldToken := &FireFlyToken{
		AccessToken:  "cached-token",
		GuestID:      "cached-guest",
		ExpiresAt:    oldExpiresAt,
		CookieHeader: "gds=old-gds; relay=old-relay",
	}
	session, err := newFireFlyAnonymousSession(device, oldToken, "http://refresh.example:8080")
	require.NoError(t, err)
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
			"Set-Cookie":   []string{"gds=new-gds; Domain=.services.adobe.com; Path=/; Secure; HttpOnly"},
		},
		Body: io.NopCloser(strings.NewReader(`{"guestId":"new-guest","expires_in":7200}`)),
	}}
	client := NewFireFlyImageClient(upstream)
	settings := &FireFlySettings{IMSTokenURL: defaultFireFlyIMSTokenURL}

	err = client.refreshFireFlyCachedSession(context.Background(), account, session, session.ProxyURL, settings)

	require.ErrorIs(t, err, errFireFlyIMSTokenResponseMissingAccessToken)
	require.Same(t, oldToken, session.Token)
	require.Equal(t, "cached-token", session.AccessToken)
	require.Equal(t, "cached-guest", session.GuestID)
	require.Equal(t, oldExpiresAt, session.ExpiresAt)
	require.Equal(t, "gds=old-gds; relay=old-relay", session.CookieHeader)
	require.Len(t, upstream.requests, 1, "cached refresh must not run anonymous preflight")
	require.Equal(t, defaultFireFlyIMSTokenURL, upstream.requests[0].URL.String())
	form, err := url.ParseQuery(string(upstream.bodies[0]))
	require.NoError(t, err)
	require.Empty(t, form.Get("fingerprint_request_id"))
	require.Empty(t, form.Get("guest_allowed"))
}

func TestFireFlyNativeClientAcquireSessionValidatesCachedSessionWithIMSValidateToken(t *testing.T) {
	account := testFireFlyImageAccount()
	device := testFireFlyAnonymousDevice()
	device.ProxyURL = "http://probe-cache.example:8080"
	token := &FireFlyToken{AccessToken: "cached-token", GuestID: "cached-guest", ExpiresIn: time.Hour, CookieHeader: "gds=old-gds; gas=old-gas"}
	session, err := newFireFlyAnonymousSession(device, token, device.ProxyURL)
	require.NoError(t, err)
	pool := NewFireFlyAnonymousPool()
	markFireFlyAnonymousSessionLeaseAccount(session, account.ID)
	pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{session}
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"valid":true,"expires_at":4102444800000,"token":{"exp":"4102444800"}}`)}
	client := NewFireFlyImageClient(upstream)

	out, err := client.AcquireSession(context.Background(), pool, account, &FireFlySettings{
		ClientID:            "validate-client",
		Origin:              "https://validate-origin.example.test",
		Referer:             "https://validate-referer.example.test/",
		UserAgent:           "validate-agent",
		IMSValidateTokenURL: "https://validate.example.test/token?version=custom",
	}, device.ProxyURL)

	require.NoError(t, err)
	require.Same(t, session, out)
	require.True(t, out.CacheHit)
	require.Len(t, upstream.requests, 1)
	probeReq := upstream.requests[0]
	require.Equal(t, http.MethodPost, probeReq.Method)
	require.Equal(t, "validate.example.test", probeReq.URL.Host)
	require.Equal(t, "/token", probeReq.URL.Path)
	require.Equal(t, "custom", probeReq.URL.Query().Get("version"))
	require.Equal(t, "application/x-www-form-urlencoded;charset=UTF-8", probeReq.Header.Get("Content-Type"))
	require.Equal(t, "https://validate-origin.example.test", probeReq.Header.Get("Origin"))
	require.Equal(t, "https://validate-referer.example.test/", probeReq.Header.Get("Referer"))
	require.Equal(t, "validate-agent", probeReq.Header.Get("User-Agent"))
	require.Equal(t, "cross-site", probeReq.Header.Get("Sec-Fetch-Site"))
	require.Equal(t, "gds=old-gds; gas=old-gas", probeReq.Header.Get("Cookie"))
	values, err := url.ParseQuery(string(upstream.bodies[0]))
	require.NoError(t, err)
	require.Equal(t, "at", values.Get("type"))
	require.Equal(t, "validate-client", values.Get("client_id"))
	require.Equal(t, "cached-token", values.Get("token"))
	require.Empty(t, probeReq.Header.Get("Authorization"))
}

func TestFireFlyNativeClientAcquireSessionValidatesCachedSessionWithSingleFutureExpiryDoesNotRefresh(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "expires_at only", body: `{"valid":true,"expires_at":4102444800000}`},
		{name: "token exp only", body: `{"valid":true,"token":{"exp":"4102444800"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := testFireFlyImageAccount()
			device := testFireFlyAnonymousDevice()
			device.ProxyURL = "http://probe-single-expiry.example:8080"
			token := &FireFlyToken{AccessToken: "cached-token", GuestID: "cached-guest", ExpiresIn: time.Hour, CookieHeader: "gds=old-gds; gas=old-gas"}
			session, err := newFireFlyAnonymousSession(device, token, device.ProxyURL)
			require.NoError(t, err)
			pool := NewFireFlyAnonymousPool()
			markFireFlyAnonymousSessionLeaseAccount(session, account.ID)
			pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{session}
			upstream := &httpUpstreamRecorder{responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, tc.body),
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"should-not-refresh","guestId":"should-not-refresh","expires_in":3600}`),
			}}
			client := NewFireFlyImageClient(upstream)

			out, err := client.AcquireSession(context.Background(), pool, account, &FireFlySettings{IMSTokenURL: "https://ims.example.test/token"}, device.ProxyURL)

			require.NoError(t, err)
			require.Same(t, session, out)
			require.True(t, out.CacheHit)
			require.Equal(t, "cached-token", out.AccessToken)
			require.Equal(t, "cached-guest", out.GuestID)
			require.Len(t, upstream.requests, 1)
			require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
		})
	}
}

func TestFireFlyNativeClientAcquireSessionRejectsExpiredIMSValidateToken(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "expires_at expired",
			body: fmt.Sprintf(`{"valid":true,"expires_at":%d,"token":{"exp":"4102444800"}}`, time.Now().Add(-time.Minute).UnixMilli()),
		},
		{
			name: "token exp expired string",
			body: fmt.Sprintf(`{"valid":true,"expires_at":4102444800000,"token":{"exp":"%d"}}`, time.Now().Add(-time.Minute).Unix()),
		},
		{
			name: "expires_at near expiry",
			body: fmt.Sprintf(`{"valid":true,"expires_at":%d,"token":{"exp":"4102444800"}}`, time.Now().Add(fireFlyAnonymousTokenExpirySkew/2).UnixMilli()),
		},
		{
			name: "token exp near expiry string",
			body: fmt.Sprintf(`{"valid":true,"expires_at":4102444800000,"token":{"exp":"%d"}}`, time.Now().Add(fireFlyAnonymousTokenExpirySkew/2).Unix()),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := testFireFlyImageAccount()
			device := testFireFlyAnonymousDevice()
			device.ProxyURL = "http://probe-expired.example:8080"
			cachedToken := &FireFlyToken{AccessToken: "cached-token", GuestID: "cached-guest", ExpiresIn: time.Hour}
			cachedSession, err := newFireFlyAnonymousSession(device, cachedToken, device.ProxyURL)
			require.NoError(t, err)
			pool := NewFireFlyAnonymousPool()
			markFireFlyAnonymousSessionLeaseAccount(cachedSession, account.ID)
			pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{cachedSession}
			upstream := &httpUpstreamRecorder{responses: []*http.Response{
				fireFlyImageHTTPResponse(http.StatusOK, tc.body),
				fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"fresh-token","guestId":"fresh-guest","expires_in":3600}`),
			}}
			client := NewFireFlyImageClient(upstream)

			out, err := client.AcquireSession(context.Background(), pool, account, &FireFlySettings{}, device.ProxyURL)

			require.NoError(t, err)
			require.NotNil(t, out)
			require.NotSame(t, cachedSession, out)
			require.Equal(t, "fresh-token", out.AccessToken)
			require.False(t, out.CacheHit)
			require.Len(t, upstream.requests, 2)
			require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
			require.Zero(t, pool.ReadySessionCount(time.Now()))
		})
	}
}

func TestFireFlyNativeClientAcquireSessionDiscardsInvalidCachedSessionAndMintsFresh(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	account := testFireFlyImageAccount()
	device := testFireFlyAnonymousDevice()
	device.ProxyURL = "http://probe-invalid.example:8080"
	cachedToken := &FireFlyToken{AccessToken: "cached-token", GuestID: "cached-guest", ExpiresIn: time.Hour}
	cachedSession, err := newFireFlyAnonymousSession(device, cachedToken, device.ProxyURL)
	require.NoError(t, err)
	pool := NewFireFlyAnonymousPool()
	markFireFlyAnonymousSessionLeaseAccount(cachedSession, account.ID)
	pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{cachedSession}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusUnauthorized, `{"title":"ErrInvalidOauthToken","status":401,"error_code":401013,"message":"Oauth token is not valid"}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"fresh-token","guestId":"fresh-guest","expires_in":3600}`),
	}}
	client := NewFireFlyImageClient(upstream)

	out, err := client.AcquireSession(context.Background(), pool, account, &FireFlySettings{IMSTokenURL: "https://ims.example.test/token"}, device.ProxyURL)

	require.NoError(t, err)
	require.NotNil(t, out)
	require.Equal(t, "fresh-token", out.AccessToken)
	require.False(t, out.CacheHit)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
	require.Empty(t, upstream.requests[0].Header.Get("Authorization"))
	require.Equal(t, "https://ims.example.test/token", upstream.requests[1].URL.String())
	require.Zero(t, pool.ReadySessionCount(time.Now()))
}

func TestFireFlyNativeClientAcquireSessionInvalidCachedSessionWithoutCookieMintsFresh(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	account := testFireFlyImageAccount()
	device := testFireFlyAnonymousDevice()
	device.ProxyURL = "http://invalid-no-cookie.example:8080"
	token := &FireFlyToken{AccessToken: "cached-token", GuestID: "cached-guest", ExpiresIn: time.Hour}
	cachedSession, err := newFireFlyAnonymousSession(device, token, device.ProxyURL)
	require.NoError(t, err)
	pool := NewFireFlyAnonymousPool()
	markFireFlyAnonymousSessionLeaseAccount(cachedSession, account.ID)
	pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{cachedSession}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"valid":false}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"fresh-token","guestId":"fresh-guest","expires_in":3600}`),
	}}
	client := NewFireFlyImageClient(upstream)

	out, err := client.AcquireSession(context.Background(), pool, account, &FireFlySettings{IMSTokenURL: defaultFireFlyIMSTokenURL}, device.ProxyURL)

	require.NoError(t, err)
	require.NotNil(t, out)
	require.NotSame(t, cachedSession, out)
	require.Equal(t, "fresh-token", out.AccessToken)
	require.False(t, out.CacheHit)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
	values, err := url.ParseQuery(string(upstream.bodies[1]))
	require.NoError(t, err)
	require.Equal(t, "true", values.Get("guest_allowed"))
	require.NotEmpty(t, values.Get("fingerprint_request_id"))
	require.Zero(t, pool.ReadySessionCount(time.Now()))
}

func TestFireFlyNativeClientAcquireSessionRefreshInvalidMintsFresh(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	account := testFireFlyImageAccount()
	device := testFireFlyAnonymousDevice()
	device.ProxyURL = "http://refresh-invalid.example:8080"
	token := &FireFlyToken{AccessToken: "cached-token", GuestID: "cached-guest", ExpiresAt: time.Now().Add(time.Minute), CookieHeader: "gds=old-gds"}
	cachedSession, err := newFireFlyAnonymousSession(device, token, device.ProxyURL)
	require.NoError(t, err)
	pool := NewFireFlyAnonymousPool()
	markFireFlyAnonymousSessionLeaseAccount(cachedSession, account.ID)
	pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{cachedSession}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"valid":false}`),
		fireFlyImageHTTPResponse(http.StatusUnauthorized, `{"error":"invalid_token","error_description":"token is not valid"}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"fresh-token","guestId":"fresh-guest","expires_in":3600}`),
	}}
	client := NewFireFlyImageClient(upstream)

	out, err := client.AcquireSession(context.Background(), pool, account, &FireFlySettings{IMSTokenURL: defaultFireFlyIMSTokenURL}, device.ProxyURL)

	require.NoError(t, err)
	require.Equal(t, "fresh-token", out.AccessToken)
	require.False(t, out.CacheHit)
	require.Len(t, upstream.requests, 3)
	require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
	require.Equal(t, "/ims/check/v6/token", upstream.requests[1].URL.Path)
	require.Zero(t, pool.ReadySessionCount(time.Now()))
}

func TestFireFlyNativeClientAcquireSessionValidate400InvalidMintsFresh(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	account := testFireFlyImageAccount()
	device := testFireFlyAnonymousDevice()
	device.ProxyURL = "http://validate-400-invalid.example:8080"
	cachedToken := &FireFlyToken{AccessToken: "cached-token", GuestID: "cached-guest", ExpiresIn: time.Hour}
	cachedSession, err := newFireFlyAnonymousSession(device, cachedToken, device.ProxyURL)
	require.NoError(t, err)
	pool := NewFireFlyAnonymousPool()
	markFireFlyAnonymousSessionLeaseAccount(cachedSession, account.ID)
	pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{cachedSession}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error":"invalid token","error_description":"invalid oauth token"}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"fresh-token","guestId":"fresh-guest","expires_in":3600}`),
	}}
	client := NewFireFlyImageClient(upstream)

	out, err := client.AcquireSession(context.Background(), pool, account, &FireFlySettings{IMSTokenURL: "https://ims.example.test/token"}, device.ProxyURL)

	require.NoError(t, err)
	require.NotNil(t, out)
	require.Equal(t, "fresh-token", out.AccessToken)
	require.False(t, out.CacheHit)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
	require.Equal(t, "https://ims.example.test/token", upstream.requests[1].URL.String())
	require.Zero(t, pool.ReadySessionCount(time.Now()))
}

func TestFireFlyNativeClientAcquireSessionRefresh400InvalidMintsFresh(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	account := testFireFlyImageAccount()
	device := testFireFlyAnonymousDevice()
	device.ProxyURL = "http://refresh-400-invalid.example:8080"
	token := &FireFlyToken{AccessToken: "cached-token", GuestID: "cached-guest", ExpiresIn: time.Hour, CookieHeader: "gds=old-gds"}
	cachedSession, err := newFireFlyAnonymousSession(device, token, device.ProxyURL)
	require.NoError(t, err)
	pool := NewFireFlyAnonymousPool()
	markFireFlyAnonymousSessionLeaseAccount(cachedSession, account.ID)
	pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{cachedSession}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"valid":false}`),
		fireFlyImageHTTPResponse(http.StatusBadRequest, `{"error":"invalid_token","error_description":"invalid token"}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"fresh-token","guestId":"fresh-guest","expires_in":3600}`),
	}}
	client := NewFireFlyImageClient(upstream)

	out, err := client.AcquireSession(context.Background(), pool, account, &FireFlySettings{IMSTokenURL: defaultFireFlyIMSTokenURL}, device.ProxyURL)

	require.NoError(t, err)
	require.NotNil(t, out)
	require.Equal(t, "fresh-token", out.AccessToken)
	require.False(t, out.CacheHit)
	require.Len(t, upstream.requests, 3)
	require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
	require.Equal(t, "/ims/check/v6/token", upstream.requests[1].URL.Path)
	require.Zero(t, pool.ReadySessionCount(time.Now()))
}

func TestFireFlyNativeClientAcquireSessionRefreshMissingExpiryDoesNotMintFresh(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	account := testFireFlyImageAccount()
	device := testFireFlyAnonymousDevice()
	device.ProxyURL = "http://refresh-missing-expiry.example:8080"
	token := &FireFlyToken{AccessToken: "cached-token", GuestID: "cached-guest", ExpiresIn: time.Hour, CookieHeader: "gds=old-gds"}
	cachedSession, err := newFireFlyAnonymousSession(device, token, device.ProxyURL)
	require.NoError(t, err)
	pool := NewFireFlyAnonymousPool()
	markFireFlyAnonymousSessionLeaseAccount(cachedSession, account.ID)
	pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{cachedSession}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"valid":false}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"refreshed-token","guestId":"refreshed-guest"}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"fresh-token","guestId":"fresh-guest","expires_in":3600}`),
	}}
	client := NewFireFlyImageClient(upstream)

	out, err := client.AcquireSession(context.Background(), pool, account, &FireFlySettings{IMSTokenURL: defaultFireFlyIMSTokenURL}, device.ProxyURL)

	require.Error(t, err)
	require.Nil(t, out)
	require.Contains(t, err.Error(), "expiry")
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
	require.Equal(t, "/ims/check/v6/token", upstream.requests[1].URL.Path)
	require.Zero(t, pool.ReadySessionCount(time.Now()))
}

func TestFireFlyNativeClientAcquireSessionRefresh5xxDoesNotMintFresh(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	account := testFireFlyImageAccount()
	device := testFireFlyAnonymousDevice()
	device.ProxyURL = "http://refresh-5xx.example:8080"
	token := &FireFlyToken{AccessToken: "cached-token", GuestID: "cached-guest", ExpiresIn: time.Hour, CookieHeader: "gds=old-gds"}
	cachedSession, err := newFireFlyAnonymousSession(device, token, device.ProxyURL)
	require.NoError(t, err)
	pool := NewFireFlyAnonymousPool()
	markFireFlyAnonymousSessionLeaseAccount(cachedSession, account.ID)
	pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{cachedSession}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"valid":false}`),
		fireFlyImageHTTPResponse(http.StatusBadGateway, `{"error":"bad gateway"}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"fresh-token","guestId":"fresh-guest","expires_in":3600}`),
	}}
	client := NewFireFlyImageClient(upstream)

	out, err := client.AcquireSession(context.Background(), pool, account, &FireFlySettings{IMSTokenURL: defaultFireFlyIMSTokenURL}, device.ProxyURL)

	require.Error(t, err)
	require.Nil(t, out)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
	require.Equal(t, "/ims/check/v6/token", upstream.requests[1].URL.Path)
	require.Zero(t, pool.ReadySessionCount(time.Now()))
}

func TestFireFlyNativeClientAcquireSessionProbe401WithoutInvalidOauthTokenDoesNotMintFresh(t *testing.T) {
	withTestFireFlyBFPDeviceMinter(t)
	account := testFireFlyImageAccount()
	device := testFireFlyAnonymousDevice()
	device.ProxyURL = "http://probe-other-unauthorized.example:8080"
	cachedToken := &FireFlyToken{AccessToken: "cached-token", GuestID: "cached-guest", ExpiresIn: time.Hour}
	cachedSession, err := newFireFlyAnonymousSession(device, cachedToken, device.ProxyURL)
	require.NoError(t, err)
	pool := NewFireFlyAnonymousPool()
	markFireFlyAnonymousSessionLeaseAccount(cachedSession, account.ID)
	pool.sessions[fireFlyAnonymousAccountPoolKey(account.ID)] = []*FireFlyAnonymousSession{cachedSession}
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusUnauthorized, `{"title":"SomeOtherUnauthorized","status":401,"message":"profile blocked"}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"fresh-token","guestId":"fresh-guest","expires_in":3600}`),
	}}
	client := NewFireFlyImageClient(upstream)

	out, err := client.AcquireSession(context.Background(), pool, account, &FireFlySettings{IMSTokenURL: "https://ims.example.test/token"}, device.ProxyURL)

	require.Error(t, err)
	require.Nil(t, out)
	require.Len(t, upstream.requests, 1)
	require.Equal(t, "/ims/validate_token/v1", upstream.requests[0].URL.Path)
	require.NotEqual(t, "https://ims.example.test/token", upstream.requests[0].URL.String())
	require.Zero(t, pool.ReadySessionCount(time.Now()))
}

func TestFireFlyAnonymousSessionClientMintTokenPersistsCookieHeader(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
			"Set-Cookie": []string{
				"gds=old-gds; Domain=.services.adobe.com; Path=/; Secure; HttpOnly",
				"gas=old-gas; Domain=.services.adobe.com; Path=/; Secure; HttpOnly",
			},
		},
		Body: io.NopCloser(strings.NewReader(`{"access_token":"ims-token","guestId":"ims-guest","expires_in":3600}`)),
	}}
	client := NewFireFlyAnonymousSessionClient(upstream)

	token, err := client.MintToken(context.Background(), http.DefaultClient, "fp-123", &FireFlySettings{IMSTokenURL: defaultFireFlyIMSTokenURL})

	require.NoError(t, err)
	require.Equal(t, "ims-token", token.AccessToken)
	require.Equal(t, "gds=old-gds; gas=old-gas", token.CookieHeader)

	session, err := newFireFlyAnonymousSession(testFireFlyAnonymousDevice(), token, "http://proxy.example:8080")
	require.NoError(t, err)
	require.Equal(t, token.CookieHeader, session.CookieHeader)
}

func TestFireFlyAnonymousSessionClientMintTokenRejectsMissingAccessToken(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
			"Set-Cookie":   []string{"gds=missing-token-gds; Domain=.services.adobe.com; Path=/; Secure; HttpOnly"},
		},
		Body: io.NopCloser(strings.NewReader(`{"guestId":"guest-without-token","expires_in":3600}`)),
	}}
	client := NewFireFlyAnonymousSessionClient(upstream)

	token, err := client.MintToken(context.Background(), http.DefaultClient, "fp-123", &FireFlySettings{IMSTokenURL: defaultFireFlyIMSTokenURL})

	require.Nil(t, token)
	require.ErrorIs(t, err, errFireFlyIMSTokenResponseMissingAccessToken)
	require.Equal(t, fireFlyIMSTokenMissingAccessTokenClientMessage, err.Error())
	require.NotContains(t, err.Error(), "guest-without-token")
	require.NotContains(t, err.Error(), "missing-token-gds")
}

func TestFireFlyAnonymousSessionClientMintTokenResponseCookieOverridesJarCookie(t *testing.T) {
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	imsURL, err := url.Parse(defaultFireFlyIMSTokenURL)
	require.NoError(t, err)
	jar.SetCookies(imsURL, []*http.Cookie{
		{Name: "gds", Value: "jar-old-gds"},
		{Name: "gas", Value: "jar-old-gas"},
		{Name: "jar_only", Value: "jar-only-value"},
	})
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
			"Set-Cookie": []string{
				"gds=response-new-gds; Domain=.services.adobe.com; Path=/; Secure; HttpOnly",
				"gas=response-new-gas; Domain=.services.adobe.com; Path=/; Secure; HttpOnly",
			},
		},
		Body: io.NopCloser(strings.NewReader(`{"access_token":"ims-token","guestId":"ims-guest","expires_in":3600}`)),
	}}
	client := NewFireFlyAnonymousSessionClient(upstream)
	httpClient := &http.Client{Jar: jar}

	token, err := client.MintToken(context.Background(), httpClient, "fp-123", &FireFlySettings{IMSTokenURL: imsURL.String()})

	require.NoError(t, err)
	require.Equal(t, "gds=response-new-gds; gas=response-new-gas; jar_only=jar-only-value", token.CookieHeader)
}

func TestFireFlyAnonymousSessionClientMintSessionUsesSingleSettingsSnapshot(t *testing.T) {
	var bfpSettings *FireFlySettings
	t.Cleanup(setFireFlyBFPDeviceMinterForTest(func(_ context.Context, usesRemaining int, proxyURL string, settings *FireFlySettings) (*FireFlyAnonymousDevice, error) {
		bfpSettings = settings
		device := testFireFlyAnonymousDevice()
		device.UsesRemaining = usesRemaining
		device.ProxyURL = proxyURL
		return device, nil
	}))
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","guestId":"ims-guest","expires_in":3600}`)}
	client := NewFireFlyAnonymousSessionClient(upstream)
	settings := &FireFlySettings{
		IMSTokenURL: "https://ims.example.test/token",
		ClientID:    "snapshot-client",
		Origin:      "https://snapshot-origin.example.test",
		Referer:     "https://snapshot-referer.example.test/",
		UserAgent:   "snapshot-agent",
		TokenScope:  "snapshot-scope",
	}

	session, err := client.MintSession(context.Background(), 4, "http://proxy.example.test:8080", settings)

	require.NoError(t, err)
	require.NotNil(t, session)
	require.NotNil(t, bfpSettings)
	require.NotSame(t, settings, bfpSettings)
	require.Equal(t, "snapshot-client", bfpSettings.ClientID)
	require.Equal(t, "https://snapshot-origin.example.test", bfpSettings.Origin)
	require.Equal(t, "https://snapshot-referer.example.test/", bfpSettings.Referer)
	require.Equal(t, "snapshot-agent", bfpSettings.UserAgent)
	require.Equal(t, "snapshot-scope", bfpSettings.TokenScope)
	form, err := url.ParseQuery(string(upstream.lastBody))
	require.NoError(t, err)
	require.Equal(t, bfpSettings.ClientID, form.Get("client_id"))
	require.Equal(t, bfpSettings.TokenScope, form.Get("scope"))
	require.Equal(t, bfpSettings.Origin, upstream.lastReq.Header.Get("Origin"))
	require.Equal(t, bfpSettings.Referer, upstream.lastReq.Header.Get("Referer"))
	require.Equal(t, bfpSettings.UserAgent, upstream.lastReq.Header.Get("User-Agent"))
}

func TestFireFlyAnonymousSessionClientMintToken(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "numeric expires_in", body: `{"access_token":"ims-token","guestId":"ims-guest-1","expires_in":3600}`},
		{name: "string expires_in", body: `{"access_token":"ims-token","guestId":"ims-guest-1","expires_in":"3600"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, tc.body)}
			client := NewFireFlyAnonymousSessionClient(upstream)
			settings := &FireFlySettings{
				IMSTokenURL: "https://ims.example.test/token",
				ClientID:    "custom-client",
				Origin:      "https://origin.example.test",
				Referer:     "https://referer.example.test/app/",
				UserAgent:   "custom-agent",
				TokenScope:  "scope-a,scope-b",
			}

			token, err := client.MintToken(context.Background(), http.DefaultClient, "fp-123", settings)

			require.NoError(t, err)
			require.NotNil(t, token)
			require.Equal(t, "ims-token", token.AccessToken)
			require.Equal(t, "ims-guest-1", token.GuestID)
			require.NotNil(t, upstream.lastReq)
			require.Equal(t, http.MethodPost, upstream.lastReq.Method)
			require.Equal(t, "https://ims.example.test/token", upstream.lastReq.URL.String())
			require.Equal(t, "https://origin.example.test", upstream.lastReq.Header.Get("Origin"))
			require.Equal(t, "https://referer.example.test/app/", upstream.lastReq.Header.Get("Referer"))
			require.Equal(t, "custom-agent", upstream.lastReq.Header.Get("User-Agent"))
			require.Equal(t, "application/x-www-form-urlencoded;charset=UTF-8", upstream.lastReq.Header.Get("Content-Type"))
			form, err := url.ParseQuery(string(upstream.lastBody))
			require.NoError(t, err)
			require.Equal(t, "true", form.Get("guest_allowed"))
			require.Equal(t, "custom-client", form.Get("client_id"))
			require.Equal(t, "scope-a,scope-b", form.Get("scope"))
			require.Equal(t, "fp-123", form.Get("fingerprint_request_id"))
			require.NotContains(t, upstream.lastReq.URL.Path, "/v1/images/generations")
			require.NotContains(t, upstream.lastReq.URL.Path, "/v1/images/edits")
		})
	}
}

func TestFireFlyBrowserExecutorDoPlainUsesPlainSessionClientAndValidator(t *testing.T) {
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	apiCalls := 0
	plainCalls := 0
	validatorCalls := 0
	session := &fireFlyBrowserSessionStub{
		httpClient: &http.Client{
			Jar: jar,
			Transport: fireFlyBFPRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				apiCalls++
				return fireFlyBFPTestResponse(req, http.StatusOK, "api"), nil
			}),
		},
		plainClient: &http.Client{
			Jar: jar,
			Transport: fireFlyBFPRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				plainCalls++
				return fireFlyBFPTestResponse(req, http.StatusOK, "plain"), nil
			}),
		},
		jar: jar,
	}
	executor := &fireFlyBrowserExecutor{
		session: session,
		validator: fireFlyOutboundValidatorFunc(func(req *http.Request) error {
			validatorCalls++
			require.NotNil(t, req)
			return nil
		}),
	}
	apiReq, err := http.NewRequest(http.MethodPost, "https://firefly.example.test/generate", nil)
	require.NoError(t, err)
	apiResp, err := executor.Do(apiReq)
	require.NoError(t, err)
	_ = apiResp.Body.Close()
	downloadReq, err := http.NewRequest(http.MethodGet, "https://assets.example.test/image.png", nil)
	require.NoError(t, err)
	downloadResp, err := executor.DoPlain(downloadReq, "")
	require.NoError(t, err)
	_ = downloadResp.Body.Close()

	require.Equal(t, 1, apiCalls)
	require.Equal(t, 1, plainCalls)
	require.Equal(t, 2, validatorCalls, "plain downloads must retain outbound SSRF validation")
	require.Same(t, jar, session.httpClient.Jar)
	require.Same(t, jar, session.plainClient.Jar)
	require.Equal(t, []string{apiReq.URL.String(), downloadReq.URL.String()}, session.remembered)
}

func TestFireFlyBrowserExecutorDoPlainLimitsHeadersButNotBody(t *testing.T) {
	const timeout = 5 * time.Millisecond
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	plainClient := &http.Client{
		Timeout: time.Millisecond,
		Jar:     jar,
		Transport: fireFlyBFPRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{},
				Body:       &delayedFireFlyReadCloser{delay: 20 * time.Millisecond, body: []byte("slow-browser-body")},
				Request:    req,
			}, nil
		}),
	}
	session := &fireFlyBrowserSessionStub{httpClient: plainClient, plainClient: plainClient, jar: jar}
	executor := &fireFlyBrowserExecutor{session: session}
	ctx := withFireFlyDownloadArtifactResponseHeaderTimeout(context.Background(), timeout)
	ctx = WithHTTPUpstreamResponseHeaderTimeout(ctx, timeout)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://assets.example.test/slow.png", nil)
	require.NoError(t, err)

	resp, err := executor.DoPlain(req, "")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	require.Equal(t, []byte("slow-browser-body"), body)
	require.Equal(t, time.Millisecond, plainClient.Timeout, "request-scoped timeout must not mutate the shared client")
}

func TestFireFlyBrowserExecutorDoPlainReturnsTypedHeaderTimeout(t *testing.T) {
	const timeout = 5 * time.Millisecond
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	release := make(chan struct{})
	finished := make(chan struct{})
	plainClient := &http.Client{
		Jar: jar,
		Transport: fireFlyBFPRoundTripperFunc(func(*http.Request) (*http.Response, error) {
			defer close(finished)
			<-release
			return nil, errors.New("released after header timeout")
		}),
	}
	session := &fireFlyBrowserSessionStub{httpClient: plainClient, plainClient: plainClient, jar: jar}
	executor := &fireFlyBrowserExecutor{session: session}
	ctx := WithHTTPUpstreamResponseHeaderTimeout(context.Background(), timeout)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://assets.example.test/timeout.png", nil)
	require.NoError(t, err)

	resp, err := executor.DoPlain(req, "")
	close(release)
	<-finished

	require.Nil(t, resp)
	timeoutErr, ok := AsUpstreamResponseHeaderTimeoutError(err)
	require.True(t, ok)
	require.Equal(t, timeout, timeoutErr.Timeout)
}

func TestFireFlyBrowserExecutorDoPlainParentCancellationWins(t *testing.T) {
	const timeout = time.Second
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	plainClient := &http.Client{
		Jar: jar,
		Transport: fireFlyBFPRoundTripperFunc(func(*http.Request) (*http.Response, error) {
			defer close(finished)
			close(started)
			<-release
			return nil, errors.New("released after parent cancellation")
		}),
	}
	session := &fireFlyBrowserSessionStub{httpClient: plainClient, plainClient: plainClient, jar: jar}
	executor := &fireFlyBrowserExecutor{session: session}
	ctx, cancel := context.WithCancel(context.Background())
	ctx = WithHTTPUpstreamResponseHeaderTimeout(ctx, timeout)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://assets.example.test/canceled.png", nil)
	require.NoError(t, err)
	go func() {
		<-started
		cancel()
	}()

	resp, err := executor.DoPlain(req, "")
	close(release)
	<-finished

	require.Nil(t, resp)
	require.ErrorIs(t, err, context.Canceled)
	_, typed := AsUpstreamResponseHeaderTimeoutError(err)
	require.False(t, typed)
}

func TestFireFlyImageClientRequestContextPrefersBrowserExecutor(t *testing.T) {
	executor := newFireFlyRecordingExecutor(t, func(req *http.Request) (*http.Response, error) {
		return fireFlyBFPTestResponse(req, http.StatusOK, `{"source":"browser-executor"}`), nil
	})
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"source":"http-upstream"}`)}
	client := NewFireFlyImageClient(upstream)
	req, err := http.NewRequestWithContext(withFireFlyHTTPExecutor(context.Background(), executor), http.MethodGet, "https://firefly.example.test/request", nil)
	require.NoError(t, err)

	body, err := client.doJSONOnce(req, testFireFlyImageAccount(), "http://ignored-proxy.example:8080", fireFlyReadLimit)

	require.NoError(t, err)
	require.JSONEq(t, `{"source":"browser-executor"}`, string(body))
	require.Len(t, executor.requests, 1)
	require.Equal(t, 1, executor.doCalls)
	require.Zero(t, executor.plainDoCalls)
	require.Empty(t, upstream.requests)
}

func TestFireFlyImageClientPresignedDownloadUsesPlainExecutorWhileAPIsKeepBrowserExecutor(t *testing.T) {
	const (
		pollURL      = "https://poll.example.test/result/plain-download"
		presignedURL = "https://assets.example.test/generated.png?X-Amz-Signature=secret-signature"
	)
	executor := newFireFlyRecordingExecutor(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case "https://firefly.example.test/v2/3p-images/generate-async":
			return fireFlyBFPTestResponse(req, http.StatusAccepted, `{"links":{"result":{"href":"`+pollURL+`"}}}`), nil
		case pollURL:
			return fireFlyBFPTestResponse(req, http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"`+presignedURL+`"}]}`), nil
		case presignedURL:
			return fireFlyBFPTestResponse(req, http.StatusOK, "plain-image"), nil
		default:
			t.Fatalf("unexpected FireFly request: %s", req.URL.String())
			return nil, nil
		}
	})
	upstream := &httpUpstreamRecorder{err: errors.New("shared HTTP upstream must not handle session requests")}
	client := NewFireFlyImageClient(upstream)
	ctx := withFireFlyFixedProxyURL(withFireFlyHTTPExecutor(context.Background(), executor), "http://session-proxy.example:8080")
	settings := &FireFlySettings{
		BaseURL:             "https://firefly.example.test",
		PollAttempts:        1,
		PollIntervalSeconds: 0,
	}
	account := testFireFlyImageAccount()

	submit, _, err := client.SubmitWithMeta(ctx, account, "token", "guest", "arp", &FireFlyGenerateRequest{Prompt: "draw"}, settings)
	require.NoError(t, err)
	urls, err := client.PollResult(ctx, account, "token", "guest", "draw", fireFlySubmitPollURL(submit, FireFlyRequestMeta{}), settings)
	require.NoError(t, err)
	require.Equal(t, []string{presignedURL}, urls)
	body, _, err := client.DownloadArtifact(ctx, account, urls[0], settings)

	require.NoError(t, err)
	require.Equal(t, []byte("plain-image"), body)
	require.Equal(t, 2, executor.doCalls, "submit and poll must keep the browser/H2 executor path")
	require.Equal(t, 1, executor.plainDoCalls, "absolute poll output must use the session plain client path")
	require.Len(t, executor.requests, 3)
	require.Empty(t, upstream.requests)
}

func TestFireFlyImageClientDownloadTransportErrorDoesNotExposePresignedURL(t *testing.T) {
	const presignedURL = "https://assets.example.test/generated.png?X-Amz-Credential=credential&X-Amz-Signature=secret-signature"
	executor := newFireFlyRecordingExecutor(t, func(*http.Request) (*http.Response, error) {
		return nil, context.Canceled
	})
	client := NewFireFlyImageClient(&httpUpstreamRecorder{err: errors.New("shared HTTP upstream must not handle session requests")})
	ctx := withFireFlyHTTPExecutor(context.Background(), executor)

	body, header, err := client.DownloadArtifact(ctx, testFireFlyImageAccount(), presignedURL, nil)

	require.Nil(t, body)
	require.Nil(t, header)
	require.ErrorIs(t, err, context.Canceled)
	require.NotContains(t, err.Error(), presignedURL)
	require.NotContains(t, err.Error(), "secret-signature")
	require.Zero(t, executor.doCalls)
	require.Equal(t, 1, executor.plainDoCalls)
}

func TestFireFlyImageClientDownloadMalformedInitialURLRedactsSecrets(t *testing.T) {
	const (
		query        = "X-Amz-Credential=credential&X-Amz-Signature=secret-signature"
		presignedURL = "https://assets.example.test/generated%zz.png?" + query + "#secret-fragment"
	)
	client := NewFireFlyImageClient(&httpUpstreamRecorder{})

	body, header, err := client.DownloadArtifact(context.Background(), testFireFlyImageAccount(), presignedURL, nil)

	require.Nil(t, body)
	require.Nil(t, header)
	require.Error(t, err)
	require.NotContains(t, err.Error(), query)
	require.NotContains(t, err.Error(), "credential")
	require.NotContains(t, err.Error(), "secret-signature")
	require.NotContains(t, err.Error(), "secret-fragment")
	var requestErr *url.Error
	require.ErrorAs(t, err, &requestErr)
	require.Equal(t, "https://assets.example.test/generated%zz.png", requestErr.URL)
}

func TestFireFlyImageClientDownloadMalformedRedirectLocationRedactsSecrets(t *testing.T) {
	const (
		query    = "X-Amz-Credential=redirect-credential&X-Amz-Signature=redirect-signature"
		location = "https://redirect.example.test/generated%zz.png?" + query + "#redirect-fragment"
	)
	resp := fireFlyImageHTTPResponse(http.StatusFound, "")
	resp.Header.Set("Location", location)
	client := NewFireFlyImageClient(&httpUpstreamRecorder{resp: resp})

	body, header, err := client.DownloadArtifact(context.Background(), testFireFlyImageAccount(), "https://assets.example.test/generated.png", nil)

	require.Nil(t, body)
	require.Equal(t, location, header.Get("Location"))
	require.Error(t, err)
	require.NotContains(t, err.Error(), query)
	require.NotContains(t, err.Error(), "redirect-credential")
	require.NotContains(t, err.Error(), "redirect-signature")
	require.NotContains(t, err.Error(), "redirect-fragment")
	var requestErr *url.Error
	require.ErrorAs(t, err, &requestErr)
	require.Equal(t, "https://redirect.example.test/generated%zz.png", requestErr.URL)
}

func TestNewFireFlyDownloadTransportErrorPreservesSanitizedURLError(t *testing.T) {
	const (
		query        = "X-Amz-Credential=transport-credential&X-Amz-Signature=transport-signature"
		presignedURL = "https://assets.example.test/generated.png?" + query + "#transport-fragment"
	)
	sentinel := &net.DNSError{Err: "dial sentinel", Name: "assets.example.test", IsTimeout: true}

	err := newFireFlyDownloadTransportError(&url.Error{Op: "Get", URL: presignedURL, Err: sentinel})

	require.Error(t, err)
	require.ErrorIs(t, err, sentinel)
	require.NotContains(t, err.Error(), query)
	require.NotContains(t, err.Error(), "transport-credential")
	require.NotContains(t, err.Error(), "transport-signature")
	require.NotContains(t, err.Error(), "transport-fragment")
	var requestErr *url.Error
	require.ErrorAs(t, err, &requestErr)
	require.Equal(t, "Get", requestErr.Op)
	require.Equal(t, "https://assets.example.test/generated.png", requestErr.URL)
	require.Same(t, sentinel, requestErr.Err)
	var netErr net.Error
	require.ErrorAs(t, err, &netErr)
	require.True(t, netErr.Timeout())
}

func TestNewFireFlyTransportErrorPreservesNetworkSemanticsAndRedactsAddresses(t *testing.T) {
	cause := &url.Error{
		Op:  "Post",
		URL: "https://user:secret@firefly.example.test/private/generate?token=secret",
		Err: fmt.Errorf("TLS handshake failed: %w", &net.OpError{
			Op:     "read",
			Net:    "tcp",
			Source: &net.TCPAddr{IP: net.ParseIP("10.0.0.7"), Port: 53001},
			Addr:   &net.TCPAddr{IP: net.ParseIP("203.0.113.9"), Port: 443},
			Err:    syscall.ECONNRESET,
		}),
	}

	err := newFireFlyTransportError(cause)

	require.Equal(t, "upstream request failed: Post: TLS handshake failed: read: connection reset by peer", err.Error())
	require.ErrorIs(t, err, syscall.ECONNRESET)
	for _, secret := range []string{"user", "secret", "firefly.example.test", "/private/generate", "10.0.0.7", "203.0.113.9", "53001", ":443"} {
		require.NotContains(t, err.Error(), secret)
	}
}

func TestSanitizeFireFlyImageUpstreamErrorMessageRedactsSensitiveIdentifiers(t *testing.T) {
	message := `Post failed from 192.0.2.44 and 2001:db8::7: Authorization: Bearer bearer-secret token=token-secret password="password-secret" api_key=api-secret Cookie: session=cookie-secret X-ARP-Session-ID=arp-secret fingerprint_request_id=fp-secret Forter-Token=forter-secret proxyuser:proxypass@proxy.example.test:8080`

	sanitized := sanitizeFireFlyImageUpstreamErrorMessage(message)

	for _, semantic := range []string{"Post failed", "Authorization:", "token=", "password=", "api_key=", "Cookie:", "X-ARP-Session-ID=", "fingerprint_request_id=", "Forter-Token="} {
		require.Contains(t, sanitized, semantic)
	}
	for _, secret := range []string{"192.0.2.44", "2001:db8::7", "bearer-secret", "token-secret", "password-secret", "api-secret", "cookie-secret", "arp-secret", "fp-secret", "forter-secret", "proxyuser", "proxypass", "proxy.example.test"} {
		require.NotContains(t, sanitized, secret)
	}
	require.Contains(t, sanitized, "[redacted address]")
	require.Contains(t, sanitized, "[redacted userinfo]")
}

func TestIsFireFlyRouteSubmitRetryableErrorStrictClassifier(t *testing.T) {
	temporaryDNS := &net.DNSError{Err: "temporary failure", Name: "hidden.example.test", IsTemporary: true}
	permanentDNS := &net.DNSError{Err: "no such host", Name: "hidden.example.test"}
	tlsReset := &url.Error{Op: "Post", URL: "https://hidden.example.test/private", Err: fmt.Errorf("TLS handshake failed: %w", syscall.ECONNRESET)}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "bare connection reset is not proven pre-write", err: syscall.ECONNRESET, want: false},
		{name: "bare connection refused is not proven pre-write", err: syscall.ECONNREFUSED, want: false},
		{name: "temporary dns", err: temporaryDNS, want: true},
		{name: "tls handshake reset", err: tlsReset, want: true},
		{name: "server error", err: fireFlyImageUpstreamError(http.StatusBadGateway, nil, []byte(`{"message":"temporary outage"}`)), want: true},
		{name: "client error", err: fireFlyImageUpstreamError(http.StatusTooManyRequests, nil, []byte(`{"message":"rate limited"}`)), want: false},
		{name: "context canceled", err: context.Canceled, want: false},
		{name: "context deadline", err: context.DeadlineExceeded, want: false},
		{name: "permanent dns", err: permanentDNS, want: false},
		{name: "bare eof", err: io.EOF, want: false},
		{name: "unexpected eof", err: io.ErrUnexpectedEOF, want: false},
		{name: "certificate", err: x509.UnknownAuthorityError{}, want: false},
		{name: "proxy auth", err: errors.New("proxy authentication required"), want: false},
		{name: "url parse wrapping reset", err: &url.Error{Op: "parse", URL: "https://hidden.example.test", Err: syscall.ECONNRESET}, want: false},
		{name: "parse", err: errors.New("parse firefly response: invalid character"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, isFireFlyRouteSubmitRetryableError(tt.err))
		})
	}
}

func TestFireFlyFeatureAuthProfileQuotaParsesNestedComplimentaryGenerations(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{
		"profiles":[{
			"features":[{
				"featureId":"firefly_3p:external:gpt_image_2",
				"resources":[
					{"selectedResource":{"resourceType":"other_resource"},"effectiveQuotas":{"provisionedQuota":99,"consumedQuota":98}},
					{"selectedResource":{"resourceType":"firefly_complimentary_generations"},"effectiveQuotas":{"provisionedQuota":5,"consumedQuota":1}}
				]
			}]
		}]
	}`)}
	client := NewFireFlyImageClient(upstream)
	account := testFireFlyImageAccount()
	session := &FireFlyAnonymousSession{AccessToken: "feature-token"}

	quota, err := client.queryFireFlyFeatureAuthProfile(context.Background(), account, session, "http://feature-proxy.example:8080", &FireFlySettings{
		ClientID:              "feature-client",
		Origin:                "https://feature-origin.example.test",
		Referer:               "https://feature-referer.example.test/",
		UserAgent:             "feature-agent",
		FeatureAuthProfileURL: "https://feature.example.test/profile?quota=custom",
	})

	require.NoError(t, err)
	require.True(t, quota.Valid)
	require.Equal(t, "firefly_complimentary_generations", quota.ResourceType)
	require.Equal(t, float64(5), quota.ProvisionedQuota)
	require.Equal(t, float64(1), quota.ConsumedQuota)
	require.Equal(t, float64(4), quota.RemainingQuota)
	require.True(t, quota.CanGenerate)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, http.MethodPost, upstream.lastReq.Method)
	require.Equal(t, "https://feature.example.test/profile?quota=custom", upstream.lastReq.URL.String())
	require.Equal(t, "Bearer feature-token", upstream.lastReq.Header.Get("Authorization"))
	require.Equal(t, "feature-client", upstream.lastReq.Header.Get("X-Api-Key"))
	require.Equal(t, "https://feature-origin.example.test", upstream.lastReq.Header.Get("Origin"))
	require.Equal(t, "https://feature-referer.example.test/", upstream.lastReq.Header.Get("Referer"))
	require.Equal(t, "feature-agent", upstream.lastReq.Header.Get("User-Agent"))
	require.Equal(t, "application/json", upstream.lastReq.Header.Get("Content-Type"))
	require.NotEmpty(t, upstream.lastReq.Header.Get("X-Request-Id"))
	require.Equal(t, "http://feature-proxy.example:8080", upstream.lastProxyURL)
	require.Equal(t, fireFlyFeatureAuthProfilePayload, upstream.lastBody)
}

func TestFireFlyFeatureAuthProfileQuotaDetectsExhaustedComplimentaryGenerations(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{
		"data":{"selectedResource":{"resourceType":"firefly_complimentary_generations"},"effectiveQuotas":{"provisionedQuota":5,"consumedQuota":5}}
	}`)}
	client := NewFireFlyImageClient(upstream)
	session := &FireFlyAnonymousSession{AccessToken: "feature-token"}

	quota, err := client.queryFireFlyFeatureAuthProfile(context.Background(), testFireFlyImageAccount(), session, "", nil)

	require.NoError(t, err)
	require.True(t, quota.Valid)
	require.Equal(t, float64(5), quota.ProvisionedQuota)
	require.Equal(t, float64(5), quota.ConsumedQuota)
	require.Equal(t, float64(0), quota.RemainingQuota)
	require.False(t, quota.CanGenerate)
}

func TestFireFlyFeatureAuthProfileQuotaMissingQuotaReturnsClearError(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"data":[{"selectedResource":{"resourceType":"other_resource"}}]}`)}
	client := NewFireFlyImageClient(upstream)
	session := &FireFlyAnonymousSession{AccessToken: "feature-token"}

	quota, err := client.queryFireFlyFeatureAuthProfile(context.Background(), testFireFlyImageAccount(), session, "", nil)

	require.Error(t, err)
	require.ErrorContains(t, err, "firefly feature auth quota")
	require.False(t, quota.Valid)
	require.False(t, isFireFlyProbeTokenInvalidError(err))
	require.Len(t, upstream.requests, 1)
}

func TestFireFlyNativeClientUploadImage(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-1","mediaType":"image/jpeg"}`)}
	client := NewFireFlyImageClient(upstream)
	account := testFireFlyImageAccount()
	settings := &FireFlySettings{
		BaseURL:         "https://firefly-native.test",
		UploadImagePath: "https://upload.example.test/v3/storage/image?mode=custom",
		ClientID:        "upload-client",
		Origin:          "https://upload-origin.example.test",
		Referer:         "https://upload-referer.example.test/",
		UserAgent:       "upload-agent",
	}

	out, err := client.UploadImage(context.Background(), account, "bearer-token", "arp-1", []byte("jpeg-bytes"), "image/jpeg", settings)

	require.NoError(t, err)
	require.Equal(t, "blob-1", out.ID)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, http.MethodPost, upstream.lastReq.Method)
	require.Equal(t, "upload.example.test", upstream.lastReq.URL.Host)
	require.Equal(t, "/v3/storage/image", upstream.lastReq.URL.Path)
	require.Equal(t, "custom", upstream.lastReq.URL.Query().Get("mode"))
	require.Equal(t, "image/jpeg", upstream.lastReq.Header.Get("Content-Type"))
	require.Equal(t, "Bearer bearer-token", upstream.lastReq.Header.Get("Authorization"))
	require.Equal(t, "upload-client", upstream.lastReq.Header.Get("X-Api-Key"))
	require.Equal(t, "https://upload-origin.example.test", upstream.lastReq.Header.Get("Origin"))
	require.Equal(t, "https://upload-referer.example.test/", upstream.lastReq.Header.Get("Referer"))
	require.Equal(t, "upload-agent", upstream.lastReq.Header.Get("User-Agent"))
	require.Equal(t, "arp-1", upstream.lastReq.Header.Get("X-Arp-Session-Id"))
	require.Equal(t, "jpeg-bytes", string(upstream.lastBody))
	require.Equal(t, "http://user:pass@127.0.0.1:8080", upstream.lastProxyURL)
	require.NotContains(t, upstream.lastReq.URL.Path, "/v1/images/generations")
	require.NotContains(t, upstream.lastReq.URL.Path, "/v1/images/edits")
}

func TestFireFlyNativeClientUploadImageFallsBackToImagesID(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"images":[{"id":"blob-1"}]}`)}
	client := NewFireFlyImageClient(upstream)

	out, err := client.UploadImage(context.Background(), testFireFlyImageAccount(), "bearer-token", "arp-1", []byte("jpeg-bytes"), "image/jpeg", &FireFlySettings{BaseURL: "https://firefly-native.test"})

	require.NoError(t, err)
	require.Equal(t, "blob-1", out.ID)
}

func TestFireFlyNativeClientUploadImageResolvesProxyPoolMember(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-1"}`)}
	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}})
	client := NewFireFlyImageClient(upstream, resolver)
	account := testFireFlyImagePoolProxyAccount()

	out, err := client.UploadImage(context.Background(), account, "bearer-token", "arp-1", []byte("jpeg-bytes"), "image/jpeg", &FireFlySettings{BaseURL: "https://firefly-native.test"})

	require.NoError(t, err)
	require.Equal(t, "blob-1", out.ID)
	require.Equal(t, "http://pool-firefly.example:8080", upstream.lastProxyURL)
}

func TestFireFlyNativeClientPoolProxyRequiresResolver(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"id":"should-not-send"}`)}
	client := NewFireFlyImageClient(upstream)

	out, err := client.UploadImage(context.Background(), testFireFlyImagePoolProxyAccount(), "bearer-token", "arp-1", []byte("jpeg-bytes"), "image/jpeg", &FireFlySettings{BaseURL: "https://firefly-native.test"})

	require.Nil(t, out)
	require.ErrorIs(t, err, ErrNoProxyPoolMembersAvailable)
	require.ErrorContains(t, err, "resolve firefly proxy")
	require.Empty(t, upstream.requests)
}

func TestFireFlyNativeClientProxyWithoutProxyIDUsesLoadedProxy(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-1"}`)}
	client := NewFireFlyImageClient(upstream)
	account := testFireFlyImageAccount()
	account.ProxyID = nil
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolHTTP, Host: "127.0.0.1", Port: 8080}

	out, err := client.UploadImage(context.Background(), account, "bearer-token", "arp-1", []byte("jpeg-bytes"), "image/jpeg", &FireFlySettings{BaseURL: "https://firefly-native.test"})

	require.NoError(t, err)
	require.Equal(t, "blob-1", out.ID)
	require.Equal(t, "http://127.0.0.1:8080", upstream.lastProxyURL)
}

func TestFireFlyNativeClientSubmitWithMetaCapturesOverrideStatusLink(t *testing.T) {
	submitResp := fireFlyImageHTTPResponse(http.StatusAccepted, `{"resultUrl":"https://firefly-wrong999999.adobe.io/jobs/result/wrong-id"}`)
	submitResp.Header.Set("x-override-status-link", "https://bks-real.adobe.io/v2/jobs/result/abc?host=firefly-real.adobe.io%2F")
	upstream := &httpUpstreamRecorder{resp: submitResp}
	client := NewFireFlyImageClient(upstream)

	out, meta, err := client.SubmitWithMeta(context.Background(), testFireFlyImageAccount(), "bearer-token", "guest-1", "arp-1", &FireFlyGenerateRequest{Prompt: "draw a cat"}, &FireFlySettings{BaseURL: "https://firefly-native.test"})

	require.NoError(t, err)
	require.NotNil(t, out)
	require.Equal(t, "https://bks-real.adobe.io/v2/jobs/result/abc?host=firefly-real.adobe.io%2F", meta.OverrideStatusLink)
}

func TestFireFlyNativeClientSubmitBuildsNativeBodyAndRuneNonce(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusAccepted, `{"resultUrl":"https://poll.example.test/result/1"}`)}
	client := NewFireFlyImageClient(upstream)
	prompt := strings.Repeat("汉", 300) + "tail"
	settings := &FireFlySettings{
		BaseURL:        "https://firefly-native.test/root",
		GeneratePath:   "/v2/3p-images/generate-async?mode=relative",
		DefaultModelID: "default-model",
		ClientID:       "generate-client",
		Origin:         "https://generate-origin.example.test",
		Referer:        "https://generate-referer.example.test/",
		UserAgent:      "generate-agent",
	}
	req := &FireFlyGenerateRequest{
		Prompt:               prompt,
		Size:                 FireFlyGenerateSize{Width: 1024, Height: 1024},
		N:                    2,
		Seeds:                []int64{11, 22},
		Output:               FireFlyGenerateOutput{StoreInputs: true},
		ReferenceBlobs:       []FireFlyReferenceBlob{{ID: "blob-1"}},
		ModelSpecificPayload: map[string]any{"style": "photo"},
		ModelID:              "firefly-model",
		ModelVersion:         "v3",
	}

	out, err := client.Submit(context.Background(), testFireFlyImageAccount(), "bearer-token", "guest-1", "arp-1", req, settings)

	require.NoError(t, err)
	require.Equal(t, "https://poll.example.test/result/1", out.ResultURL)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, http.MethodPost, upstream.lastReq.Method)
	require.Equal(t, "/root/v2/3p-images/generate-async", upstream.lastReq.URL.Path)
	require.Equal(t, "relative", upstream.lastReq.URL.Query().Get("mode"))
	require.Equal(t, "Bearer bearer-token", upstream.lastReq.Header.Get("Authorization"))
	require.Equal(t, "generate-client", upstream.lastReq.Header.Get("X-Api-Key"))
	require.Equal(t, "https://generate-origin.example.test", upstream.lastReq.Header.Get("Origin"))
	require.Equal(t, "https://generate-referer.example.test/", upstream.lastReq.Header.Get("Referer"))
	require.Equal(t, "generate-agent", upstream.lastReq.Header.Get("User-Agent"))
	require.Equal(t, "arp-1", upstream.lastReq.Header.Get("X-Arp-Session-Id"))
	truncated := string([]rune(prompt)[:256])
	expectedNonce := fmt.Sprintf("%x", sha256.Sum256([]byte("guest-1-"+truncated)))
	require.Equal(t, expectedNonce, upstream.lastReq.Header.Get("X-Nonce"))
	require.Equal(t, prompt, gjson.GetBytes(upstream.lastBody, "prompt").String())
	require.Equal(t, int64(2), gjson.GetBytes(upstream.lastBody, "n").Int())
	require.Equal(t, int64(11), gjson.GetBytes(upstream.lastBody, "seeds.0").Int())
	require.True(t, gjson.GetBytes(upstream.lastBody, "output.storeInputs").Bool())
	require.Equal(t, int64(1024), gjson.GetBytes(upstream.lastBody, "size.width").Int())
	require.Equal(t, int64(1024), gjson.GetBytes(upstream.lastBody, "size.height").Int())
	require.Equal(t, "blob-1", gjson.GetBytes(upstream.lastBody, "referenceBlobs.0.id").String())

	require.Equal(t, "photo", gjson.GetBytes(upstream.lastBody, "modelSpecificPayload.style").String())
	require.Equal(t, "firefly-model", gjson.GetBytes(upstream.lastBody, "modelId").String())
	require.Equal(t, "v3", gjson.GetBytes(upstream.lastBody, "modelVersion").String())
	require.NotContains(t, upstream.lastReq.URL.Path, "/v1/images/generations")
	require.NotContains(t, upstream.lastReq.URL.Path, "/v1/images/edits")
}

func TestFireFlyNativeClientPollResultUsesProvidedOfficialFireFlyResultLink(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"outputs":[{"image":{"presignedUrl":"https://cdn.example.test/final.png"}}]}`)}
	client := NewFireFlyImageClient(upstream)
	settings := &FireFlySettings{PollAttempts: 1, PollIntervalSeconds: 0}

	urls, err := client.PollResult(
		context.Background(),
		testFireFlyImageAccount(),
		"bearer-token",
		"guest-1",
		"prompt",
		"https://firefly-epo855232.adobe.io/jobs/result/0776ad48-ef5f-4e9d-91af-ac13c26079fc",
		settings,
	)

	require.NoError(t, err)
	require.Equal(t, []string{"https://cdn.example.test/final.png"}, urls)
	require.Len(t, upstream.requests, 1)
	pollReq := upstream.requests[0]
	require.Equal(t, http.MethodGet, pollReq.Method)
	require.Equal(t, "https", pollReq.URL.Scheme)
	require.Equal(t, "firefly-epo855232.adobe.io", pollReq.URL.Host)
	require.Equal(t, "/jobs/result/0776ad48-ef5f-4e9d-91af-ac13c26079fc", pollReq.URL.Path)
	require.Empty(t, pollReq.URL.Query().Get("host"))
	require.Equal(t, "Bearer bearer-token", pollReq.Header.Get("Authorization"))
}

func TestFireFlyNativeClientPollResultWaitsPastOfficialProgressOutputs(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"links":{"result":{"href":"https://firefly-epo855232.adobe.io/jobs/result/0776ad48-ef5f-4e9d-91af-ac13c26079fc"},"cancel":{"href":"https://firefly-epo855232.adobe.io/jobs/cancel/0776ad48-ef5f-4e9d-91af-ac13c26079fc"}},"status":"IN_PROGRESS","progress":0.0}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"modelId":"gemini-flash","modelVersion":"nano-banana-3","outputs":[{"seed":881338,"image":{"id":"9e3ec845-063d-4dcd-9927-608af9cece09","presignedUrl":"https://cdn.example.test/progress.png"}}],"contentType":"image/png","progress":80.0,"links":{"result":{"href":"https://firefly-epo855232.adobe.io/jobs/result/0776ad48-ef5f-4e9d-91af-ac13c26079fc"},"cancel":{"href":"https://firefly-epo855232.adobe.io/jobs/cancel/0776ad48-ef5f-4e9d-91af-ac13c26079fc"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"modelId":"gemini-flash","modelVersion":"nano-banana-3","outputs":[{"seed":881338,"image":{"id":"9e3ec845-063d-4dcd-9927-608af9cece09","presignedUrl":"https://cdn.example.test/final.png","creativeCloudFileId":"urn:aaid:sc:US:bef4b32a-57ac-40b0-a9ff-68bd1fbc5b1d"}}],"contentType":"image/png"}`),
	}}
	client := NewFireFlyImageClient(upstream)
	settings := &FireFlySettings{PollAttempts: 3, PollIntervalSeconds: 0}

	urls, err := client.PollResult(
		context.Background(),
		testFireFlyImageAccount(),
		"bearer-token",
		"guest-1",
		"prompt",
		"https://firefly-epo855232.adobe.io/jobs/result/0776ad48-ef5f-4e9d-91af-ac13c26079fc",
		settings,
	)

	require.NoError(t, err)
	require.Equal(t, []string{"https://cdn.example.test/final.png"}, urls)
	require.Len(t, upstream.requests, 3)
	for _, req := range upstream.requests {
		require.Equal(t, "firefly-epo855232.adobe.io", req.URL.Host)
		require.Equal(t, "/jobs/result/0776ad48-ef5f-4e9d-91af-ac13c26079fc", req.URL.Path)
		require.Empty(t, req.URL.Query().Get("host"))
	}
}

func TestFireFlyPollResultRequestURLPreservesNonOfficialResultURL(t *testing.T) {
	resultURL := "  https://poll.example.test/job/1?x=1  "

	out := fireFlyPollResultRequestURL(resultURL)

	require.Equal(t, resultURL, out)
}

func TestFireFlyPollResultRequestURLDoesNotDoubleEscapeOfficialResultPath(t *testing.T) {
	out := fireFlyPollResultRequestURL("https://firefly-epo855232.adobe.io/jobs/result/id%2Fpart")

	parsed, err := url.Parse(out)
	require.NoError(t, err)
	require.Equal(t, "bks-epo8552.adobe.io", parsed.Host)
	require.Equal(t, "/v2/jobs/result/id%2Fpart", parsed.EscapedPath())
	require.Equal(t, "firefly-epo855232.adobe.io/", parsed.Query().Get("host"))
}

func TestFireFlyNativeClientPollResultUsesOriginalURLForNonOfficialResultLink(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, `{"outputs":[{"image":{"presignedUrl":"https://cdn.example.test/final.png"}}]}`)}
	client := NewFireFlyImageClient(upstream)
	settings := &FireFlySettings{PollAttempts: 1, PollIntervalSeconds: 0}
	resultURL := "https://poll.example.test/job/1?x=1"

	urls, err := client.PollResult(
		context.Background(),
		testFireFlyImageAccount(),
		"bearer-token",
		"guest-1",
		"prompt",
		resultURL,
		settings,
	)

	require.NoError(t, err)
	require.Equal(t, []string{"https://cdn.example.test/final.png"}, urls)
	require.Len(t, upstream.requests, 1)
	pollReq := upstream.requests[0]
	require.Equal(t, http.MethodGet, pollReq.Method)
	require.Equal(t, resultURL, pollReq.URL.String())
	require.Equal(t, "poll.example.test", pollReq.URL.Host)
	require.NotContains(t, pollReq.URL.Host, "bks-")
	require.Equal(t, "Bearer bearer-token", pollReq.Header.Get("Authorization"))
}

func TestFireFlyNativeClientPollResultSuccessAndErrorMapping(t *testing.T) {
	t.Run("success returns presigned urls after polling", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusOK, `{"status":"running"}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"outputs":[{"image":{"presignedUrl":"https://cdn.example.test/a.jpg"}},{"image":{"presignedUrl":"https://cdn.example.test/b.jpg"}}]}`),
		}}
		client := NewFireFlyImageClient(upstream)
		settings := &FireFlySettings{
			PollAttempts:        2,
			PollIntervalSeconds: 0,
			ClientID:            "poll-client",
			Origin:              "https://poll-origin.example.test",
			Referer:             "https://poll-referer.example.test/",
			UserAgent:           "poll-agent",
		}

		urls, err := client.PollResult(context.Background(), testFireFlyImageAccount(), "bearer-token", "guest-1", "prompt", "https://poll.example.test/job/1", settings)

		require.NoError(t, err)
		require.Equal(t, []string{"https://cdn.example.test/a.jpg", "https://cdn.example.test/b.jpg"}, urls)
		require.Len(t, upstream.requests, 2)
		require.Equal(t, http.MethodGet, upstream.requests[0].Method)
		require.Equal(t, "Bearer bearer-token", upstream.requests[0].Header.Get("Authorization"))
		require.Equal(t, "poll-client", upstream.requests[0].Header.Get("X-Api-Key"))
		require.Equal(t, "https://poll-origin.example.test", upstream.requests[0].Header.Get("Origin"))
		require.Equal(t, "https://poll-referer.example.test/", upstream.requests[0].Header.Get("Referer"))
		require.Equal(t, "poll-agent", upstream.requests[0].Header.Get("User-Agent"))
	})

	for _, tc := range []struct {
		name    string
		code    string
		message string
	}{
		{
			name:    "actual upstream error code with unsafe message",
			code:    "upstream_error",
			message: "The generated images appear to be unsafe. Try modifying the prompts or the seeds.",
		},
		{
			name:    "image unsafe compatibility code",
			code:    "image_unsafe",
			message: "unsafe image",
		},
		{
			name:    "content policy compatibility code",
			code:    "content_policy_violation",
			message: "content rejected by policy",
		},
		{
			name:    "safety compatibility code",
			code:    "safety_error",
			message: "content rejected by safety policy",
		},
	} {
		t.Run(tc.name+" maps to non retryable content policy violation", func(t *testing.T) {
			body := fmt.Sprintf(`{"status":"failed","error_code":%q,"message":%q}`, tc.code, tc.message)
			upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusOK, body)}
			client := NewFireFlyImageClient(upstream)

			urls, err := client.PollResult(context.Background(), testFireFlyImageAccount(), "bearer-token", "guest-1", "prompt", "https://poll.example.test/job/1", &FireFlySettings{PollAttempts: 1})

			require.Nil(t, urls)
			var fireflyErr *FireFlyImageUpstreamError
			require.ErrorAs(t, err, &fireflyErr)
			require.Equal(t, http.StatusBadRequest, fireflyErr.StatusCode)
			require.Equal(t, FireFlyErrorContentPolicyViolation, fireflyErr.Category)
			require.Equal(t, "content_policy_violation", fireflyErr.Code)
			require.Equal(t, tc.message, fireflyErr.Message)
			require.False(t, fireflyErr.Retryable)
			require.False(t, fireflyErr.Failover)
			require.NotNil(t, fireflyErr.Cause)
			require.Equal(t, http.StatusBadRequest, fireflyErr.Cause.StatusCode)
			require.Equal(t, "invalid_request_error", fireflyErr.Cause.ErrorType)
			require.Equal(t, "content_policy_violation", fireflyErr.Cause.Code)
			require.Equal(t, tc.message, fireflyErr.Cause.Message)
		})
	}

	t.Run("runtime error is retryable and failover eligible", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{resp: fireFlyImageHTTPResponse(http.StatusInternalServerError, `{"error_code":"runtime_error","message":"try again"}`)}
		client := NewFireFlyImageClient(upstream)

		_, err := client.PollResult(context.Background(), testFireFlyImageAccount(), "bearer-token", "guest-1", "prompt", "https://poll.example.test/job/1", &FireFlySettings{PollAttempts: 1})

		var fireflyErr *FireFlyImageUpstreamError
		require.ErrorAs(t, err, &fireflyErr)
		require.Equal(t, FireFlyErrorRuntime, fireflyErr.Category)
		require.True(t, fireflyErr.Retryable)
		require.True(t, fireflyErr.Failover)
	})

	t.Run("proxy pool poll 429 switches member within same poll request", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited"}}`),
			fireFlyImageHTTPResponse(http.StatusOK, `{"outputs":[{"image":{"presignedUrl":"https://cdn.example.test/a.jpg"}}]}`),
		}}
		repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
			{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
			{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		}}
		resolver := NewProxyResolver(repo)
		client := NewFireFlyImageClient(upstream, resolver)
		account := testFireFlyImagePoolProxyAccount()
		account.Proxy.PoolSwitchOnStatus = true

		urls, err := client.PollResult(context.Background(), account, "bearer-token", "guest-1", "prompt", "https://poll.example.test/job/1", &FireFlySettings{PollAttempts: 2, PollIntervalSeconds: 0})

		require.NoError(t, err)
		require.Equal(t, []string{"https://cdn.example.test/a.jpg"}, urls)
		require.Len(t, upstream.proxyURLs, 2)
		require.ElementsMatch(t, []string{"http://pool-firefly-a.example:8080", "http://pool-firefly-b.example:8080"}, upstream.proxyURLs)
		require.NotEqual(t, upstream.proxyURLs[0], upstream.proxyURLs[1])
		require.Len(t, repo.failures, 1)
		require.Equal(t, fireFlyProxyPoolMemberIDForURL(t, repo.members, upstream.proxyURLs[0]), repo.failures[0].MemberID)
		require.Equal(t, http.StatusTooManyRequests, repo.failures[0].StatusCode)
	})
}

func TestFireFlyNativeClientDownloadUsesDirectEgressEvenWhenAccountHasProxy(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/jpeg"}}, Body: io.NopCloser(strings.NewReader("image-bytes"))}}
	client := NewFireFlyImageClient(upstream)
	account := testFireFlyImageAccount()

	data, err := client.Download(context.Background(), account, "https://cdn.example.test/generated.jpg", nil)

	require.NoError(t, err)
	require.Equal(t, []byte("image-bytes"), data)
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, http.MethodGet, upstream.lastReq.Method)
	require.Equal(t, "https://cdn.example.test/generated.jpg", upstream.lastReq.URL.String())
	require.Equal(t, "", upstream.lastProxyURL)
	require.NotEmpty(t, fireFlyAccountProxyURL(account))
}

func TestFireFlyNativeClientDownloadDirectSuccessDoesNotRequireProxyPoolResolver(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/jpeg"}}, Body: io.NopCloser(strings.NewReader("image-bytes"))}}
	client := NewFireFlyImageClient(upstream)
	account := testFireFlyImagePoolProxyAccount()

	data, err := client.Download(context.Background(), account, "https://cdn.example.test/generated.jpg", nil)

	require.NoError(t, err)
	require.Equal(t, []byte("image-bytes"), data)
	require.Len(t, upstream.requests, 1)
	require.Equal(t, "", upstream.proxyURLs[0])
}

func TestFireFlyNativeClientDownloadFallsBackToAccountProxy(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusBadGateway, `{"message":"direct failed"}`),
		{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/jpeg"}}, Body: io.NopCloser(strings.NewReader("image-bytes"))},
	}}
	client := NewFireFlyImageClient(upstream)
	account := testFireFlyImageAccount()

	data, err := client.Download(context.Background(), account, "https://cdn.example.test/generated.jpg", nil)

	require.NoError(t, err)
	require.Equal(t, []byte("image-bytes"), data)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "", upstream.proxyURLs[0])
	require.Equal(t, "http://user:pass@127.0.0.1:8080", upstream.proxyURLs[1])
}

func TestFireFlyNativeClientDownloadTransportErrorFallsBackToAccountProxy(t *testing.T) {
	upstream := &httpUpstreamRecorder{
		errors: []error{fmt.Errorf("direct dial failed"), nil},
		responses: []*http.Response{
			{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/jpeg"}}, Body: io.NopCloser(strings.NewReader("image-bytes"))},
		},
	}
	client := NewFireFlyImageClient(upstream)
	account := testFireFlyImageAccount()

	data, err := client.Download(context.Background(), account, "https://cdn.example.test/generated.jpg", nil)

	require.NoError(t, err)
	require.Equal(t, []byte("image-bytes"), data)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "", upstream.proxyURLs[0])
	require.Equal(t, "http://user:pass@127.0.0.1:8080", upstream.proxyURLs[1])
}

func TestFireFlyNativeClientDownloadFallsBackToProxyPoolMember(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusBadGateway, `{"message":"direct failed"}`),
		{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/jpeg"}}, Body: io.NopCloser(strings.NewReader("image-bytes"))},
	}}
	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}})
	client := NewFireFlyImageClient(upstream, resolver)

	data, err := client.Download(context.Background(), testFireFlyImagePoolProxyAccount(), "https://cdn.example.test/generated.jpg", nil)

	require.NoError(t, err)
	require.Equal(t, []byte("image-bytes"), data)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "", upstream.proxyURLs[0])
	require.Equal(t, "http://pool-firefly.example:8080", upstream.proxyURLs[1])
}

func TestFireFlyNativeClientProxyPoolSwitchesMemberAfterUpstreamStatus(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-1"}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-2"}`),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	client := NewFireFlyImageClient(upstream, resolver)
	account := testFireFlyImagePoolProxyAccount()
	account.Proxy.PoolSwitchOnStatus = true

	_, err := client.UploadImage(context.Background(), account, "bearer-token", "arp-1", []byte("jpeg-bytes"), "image/jpeg", &FireFlySettings{BaseURL: "https://firefly-native.test"})
	require.NoError(t, err)
	resolver.ReportUpstreamStatusForTarget(account, "https://firefly-native.test/v2/storage/image", http.StatusTooManyRequests)
	_, err = client.UploadImage(context.Background(), account, "bearer-token", "arp-1", []byte("jpeg-bytes"), "image/jpeg", &FireFlySettings{BaseURL: "https://firefly-native.test"})
	require.NoError(t, err)

	require.Len(t, upstream.proxyURLs, 2)
	require.ElementsMatch(t, []string{"http://pool-firefly-a.example:8080", "http://pool-firefly-b.example:8080"}, upstream.proxyURLs)
	require.NotEqual(t, upstream.proxyURLs[0], upstream.proxyURLs[1])
	require.Empty(t, repo.failures, "status-only reporting switches the selected member without recording a repository failure")
}

func TestFireFlyNativeClientUploadImageRetriesProxyPoolMemberOn429InRequest(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited"}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"id":"blob-2"}`),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	client := NewFireFlyImageClient(upstream, resolver)
	account := testFireFlyImagePoolProxyAccount()
	account.Proxy.PoolSwitchOnStatus = true

	out, err := client.UploadImage(context.Background(), account, "bearer-token", "arp-1", []byte("jpeg-bytes"), "image/jpeg", &FireFlySettings{BaseURL: "https://firefly-native.test"})

	require.NoError(t, err)
	require.NotNil(t, out)
	require.Equal(t, "blob-2", out.ID)
	require.Len(t, upstream.proxyURLs, 2)
	require.ElementsMatch(t, []string{"http://pool-firefly-a.example:8080", "http://pool-firefly-b.example:8080"}, upstream.proxyURLs)
	require.NotEqual(t, upstream.proxyURLs[0], upstream.proxyURLs[1])
	require.Len(t, repo.failures, 1)
	require.Equal(t, fireFlyProxyPoolMemberIDForURL(t, repo.members, upstream.proxyURLs[0]), repo.failures[0].MemberID)
	require.Equal(t, http.StatusTooManyRequests, repo.failures[0].StatusCode)
}

func TestFireFlyNativeClientSubmitRetriesProxyPoolMemberOn429InRequest(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited"}}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"resultUrl":"https://poll.example.test/result/2"}`),
	}}
	repo := &proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}}
	resolver := NewProxyResolver(repo)
	client := NewFireFlyImageClient(upstream, resolver)
	account := testFireFlyImagePoolProxyAccount()
	account.Proxy.PoolSwitchOnStatus = true
	req := &FireFlyGenerateRequest{Prompt: "draw a cat", Size: FireFlyGenerateSize{Width: 1024, Height: 1024}, N: 1, ModelID: "gpt-image"}

	out, err := client.Submit(context.Background(), account, "bearer-token", "guest-1", "arp-1", req, &FireFlySettings{BaseURL: "https://firefly-native.test"})

	require.NoError(t, err)
	require.NotNil(t, out)
	require.Equal(t, "https://poll.example.test/result/2", out.ResultURL)
	require.Len(t, upstream.proxyURLs, 2)
	require.ElementsMatch(t, []string{"http://pool-firefly-a.example:8080", "http://pool-firefly-b.example:8080"}, upstream.proxyURLs)
	require.NotEqual(t, upstream.proxyURLs[0], upstream.proxyURLs[1])
	require.Len(t, repo.failures, 1)
	require.Equal(t, fireFlyProxyPoolMemberIDForURL(t, repo.members, upstream.proxyURLs[0]), repo.failures[0].MemberID)
	require.Equal(t, http.StatusTooManyRequests, repo.failures[0].StatusCode)
}

func TestFireFlyNativeClientDownloadFallbackDoesNotSwitchProxyPoolMemberOn429(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusBadGateway, `{"message":"direct failed"}`),
		fireFlyImageHTTPResponse(http.StatusTooManyRequests, `{"error":{"message":"rate limited"}}`),
		{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/jpeg"}}, Body: io.NopCloser(strings.NewReader("image-bytes"))},
	}}
	resolver := NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{
		{ID: 22, ProxyID: 42, NormalizedURL: "http://pool-firefly-a.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
		{ID: 23, ProxyID: 42, NormalizedURL: "http://pool-firefly-b.example:8080", Scheme: ProxyProtocolHTTP, Status: ProxyPoolMemberStatusActive, Enabled: true},
	}})
	client := NewFireFlyImageClient(upstream, resolver)
	account := testFireFlyImagePoolProxyAccount()
	account.Proxy.PoolSwitchOnStatus = true

	data, err := client.Download(context.Background(), account, "https://cdn.example.test/generated.jpg", nil)

	require.Nil(t, data)
	require.Error(t, err)
	require.Len(t, upstream.proxyURLs, 2)
	require.Equal(t, "", upstream.proxyURLs[0])
	require.Contains(t, []string{"http://pool-firefly-a.example:8080", "http://pool-firefly-b.example:8080"}, upstream.proxyURLs[1])
}

func TestFireFlyNativeClientDownloadTransportErrorPreservesCauseAndClosesResponseBody(t *testing.T) {
	cause := errors.New("direct dial failed")
	body := &fireFlyTrackingReadCloser{Reader: strings.NewReader("partial")}
	client := NewFireFlyImageClient(&responseAndErrorUpstream{resp: &http.Response{StatusCode: http.StatusOK, Body: body}, err: cause})
	account := testFireFlyImageAccount()
	account.ProxyID = nil
	account.Proxy = nil

	data, err := client.Download(context.Background(), account, "https://cdn.example.test/generated.jpg", nil)

	require.Nil(t, data)
	require.ErrorIs(t, err, cause)
	require.True(t, body.closed)
}

func TestFireFlyNativeClientRejectsOversizedDownload(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"image/jpeg"}}, Body: io.NopCloser(&oversizedReader{remaining: fireFlyImageLimit + 1})}}
	client := NewFireFlyImageClient(upstream)
	account := testFireFlyImageAccount()
	account.ProxyID = nil
	account.Proxy = nil

	data, err := client.Download(context.Background(), account, "https://cdn.example.test/generated.jpg", nil)

	require.Nil(t, data)
	require.ErrorContains(t, err, "response too large")
}

func TestFireFlyAnonymousSessionClientRejectsOversizedJSONResponse(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(&oversizedReader{remaining: fireFlyReadLimit + 1})}}
	client := NewFireFlyAnonymousSessionClient(upstream)

	token, err := client.MintToken(context.Background(), http.DefaultClient, "fp-123", &FireFlySettings{IMSTokenURL: "https://ims.example.test/token"})

	require.Nil(t, token)
	require.ErrorContains(t, err, "response too large")
}

func testFireFlyImagePoolProxyAccount() *Account {
	account := testFireFlyImageAccount()
	account.Proxy = &Proxy{ID: 42, Protocol: ProxyProtocolPool, PoolStrategy: PoolStrategyStickyAccount}
	account.ProxyID = &account.Proxy.ID
	return account
}

type responseAndErrorUpstream struct {
	resp *http.Response
	err  error
}

func (u *responseAndErrorUpstream) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return u.resp, u.err
}

func (u *responseAndErrorUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, concurrency)
}

type fireFlyTrackingReadCloser struct {
	*strings.Reader
	closed bool
}

func (r *fireFlyTrackingReadCloser) Close() error {
	r.closed = true
	return nil
}

type oversizedReader struct {
	remaining int64
}

func (r *oversizedReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	for i := range p {
		p[i] = 'x'
	}
	r.remaining -= int64(len(p))
	return len(p), nil
}

func TestFireFlyNativeErrorClassification(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		category  FireFlyErrorCategory
		retryable bool
		failover  bool
	}{
		{name: "taste exhausted", status: http.StatusPaymentRequired, body: `{"error_code":"taste_exhausted","message":"out"}`, category: FireFlyErrorTasteExhausted},
		{name: "invalid usage", status: http.StatusForbidden, body: `{"error":{"code":"invalid_usage","message":"invalid"}}`, category: FireFlyErrorInvalidUsage},
		{name: "unauthorized", status: http.StatusUnauthorized, body: `{"error":{"message":"unauthorized"}}`, category: FireFlyErrorUnauthorized},
		{name: "quota exceeded", status: http.StatusTooManyRequests, body: `{"error_code":"quota_exceeded","message":"quota"}`, category: FireFlyErrorQuotaExceeded},
		{name: "safety error", status: http.StatusBadRequest, body: `{"error_code":"safety_error","message":"content rejected"}`, category: FireFlyErrorContentPolicyViolation},
		{name: "bad request", status: http.StatusBadRequest, body: `{"message":"bad"}`, category: FireFlyErrorBadRequest},
		{name: "safety service unavailable bad request is runtime", status: http.StatusBadRequest, body: `{"error_code":"safety_error","message":"safety service unavailable"}`, category: FireFlyErrorRuntime, retryable: true, failover: true},
		{name: "safety service unavailable is runtime", status: http.StatusServiceUnavailable, body: `{"error_code":"upstream_error","message":"safety service unavailable"}`, category: FireFlyErrorRuntime, retryable: true, failover: true},
		{name: "5xx retryable", status: http.StatusBadGateway, body: `{"message":"bad gateway"}`, category: FireFlyErrorRuntime, retryable: true, failover: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := fireFlyImageUpstreamError(tc.status, http.Header{"X-Request-Id": []string{"req-1"}}, []byte(tc.body))
			require.Equal(t, tc.category, err.Category)
			require.Equal(t, tc.retryable, err.Retryable)
			require.Equal(t, tc.failover, err.Failover)
		})
	}
}
