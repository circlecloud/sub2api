package browserhttp

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNewChromeAutoSessionPlainClientSharesSessionSemantics(t *testing.T) {
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	const timeout = 7 * time.Second

	session, err := NewChromeAutoSession("", WithCookieJar(jar), WithTimeout(timeout))
	require.NoError(t, err)

	require.Same(t, jar, session.CookieJar())
	require.Same(t, jar, session.HTTPClient().Jar)
	require.Same(t, jar, session.PlainHTTPClient().Jar)
	require.Equal(t, timeout, session.HTTPClient().Timeout)
	require.Equal(t, timeout, session.PlainHTTPClient().Timeout)
	require.Same(t, session.httpTransport, session.PlainHTTPClient().Transport)
	require.ErrorIs(t, session.PlainHTTPClient().CheckRedirect(nil, nil), http.ErrUseLastResponse)
}

func TestPlainHTTPRequestsUseConfiguredProxy(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("direct:" + r.Method))
	}))
	defer origin.Close()

	proxyRequests := make(chan string, 2)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		proxyRequests <- r.Method + " " + r.URL.String() + " " + string(body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied:" + r.Method))
	}))
	defer proxy.Close()

	session, err := NewChromeAutoSession(proxy.URL, WithTimeout(5*time.Second))
	require.NoError(t, err)

	getResp, err := session.Get(context.Background(), Request{URL: origin.URL + "/get"})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, getResp.StatusCode)
	require.Equal(t, "proxied:GET", getResp.Body)
	require.Equal(t, "GET "+origin.URL+"/get ", <-proxyRequests)

	postResp, err := session.PostForm(context.Background(), Request{
		URL:  origin.URL + "/post",
		Form: mapValues("name", "alice"),
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, postResp.StatusCode)
	require.Equal(t, "proxied:POST", postResp.Body)
	require.Equal(t, "POST "+origin.URL+"/post name=alice", <-proxyRequests)
}

func TestPlainHTTPPostJSONUsesConfiguredProxy(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("direct"))
	}))
	defer origin.Close()

	proxyRequests := make(chan string, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		proxyRequests <- r.Method + " " + r.URL.String() + " " + string(body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied"))
	}))
	defer proxy.Close()

	session, err := NewChromeAutoSession(proxy.URL, WithTimeout(5*time.Second))
	require.NoError(t, err)

	resp, err := session.PostJSON(context.Background(), Request{
		URL:  origin.URL + "/json",
		JSON: map[string]string{"name": "alice"},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "proxied", resp.Body)
	require.Equal(t, "POST "+origin.URL+"/json {\"name\":\"alice\"}", <-proxyRequests)
}

func TestHTTPSProxyTLSConfigPreservesSNIAndRequiresTLS12(t *testing.T) {
	cfg := httpsProxyTLSConfig("proxy.example.com")

	require.Equal(t, "proxy.example.com", cfg.ServerName)
	require.Equal(t, uint16(tls.VersionTLS12), cfg.MinVersion)
}

func mapValues(key, value string) map[string][]string {
	return map[string][]string{key: {value}}
}
