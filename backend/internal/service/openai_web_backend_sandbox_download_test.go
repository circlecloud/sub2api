package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

type sandboxRoundTripForTest func(*http.Request) (*http.Response, error)

func (f sandboxRoundTripForTest) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func sandboxResponseForTest(status int, body []byte, location string) *http.Response {
	header := make(http.Header)
	if location != "" {
		header.Set("Location", location)
	}
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}
}

func sandboxDownloaderForTest(ctx context.Context, roundTrip sandboxRoundTripForTest) *openAIWebSandboxDownloader {
	d := newOpenAIWebSandboxDownloader(req.C(), http.Header{"Authorization": {"Bearer fixture-account"}, "Cookie": {"fixture-account-cookie"}}, newOpenAIWebSandboxBudget(ctx))
	d.accountHTTP.Transport = roundTrip
	d.publicHTTP.Transport = roundTrip
	d.validateTarget = func(context.Context, *url.URL) error { return nil }
	return d
}

func TestOpenAIWebSandboxDownloadURLAllowlist(t *testing.T) {
	for _, raw := range []string{
		"http://chatgpt.com/backend-api/estuary/content?id=x", "https://chatgpt.com.evil.test/backend-api/estuary/content", "https://chatgpt.com@evil.test/backend-api/estuary/content", "https://chatgpt.com/", "https://chatgpt.com/c/private", "https://chatgpt.com/backend-api/conversation/private", "https://chatgpt.com/backend-api/conversation/private/interpreter/download?sandbox_path=private", "https://chatgpt.com/backend-api/estuary/content#private", "https://chatgpt.com/backend-api/estuary/%2e%2e/private", "https://chatgpt.com/backend-api/estuary/%252e%252e/private", "https://chatgpt.com/backend-api/estuary/content%3fsecret", "https://chatgpt.com/backend-api/estuary/content%0a", "https://files.oaiusercontent.com.evil.test/file", "https://cdn.files.oaiusercontent.com/file", "https://files.oaiusercontent.com:444/file", "https://127.0.0.1/file", "https://169.254.169.254/file", "file:///mnt/data/file.png", "https://files.oaiusercontent.com/a\\b", "https://files.oaiusercontent.com/a//b",
	} {
		_, _, err := validateOpenAIWebSandboxDownloadURLForOrigin(raw, openAIWebSandboxOrigin)
		require.Error(t, err, raw)
		require.NotContains(t, err.Error(), raw)
	}
	for _, raw := range []string{"https://chatgpt.com/backend-api/estuary/content?id=fixture&sig=private", "https://chatgpt.com:443/backend-api/estuary/content?id=x", "https://files.oaiusercontent.com/file-123?sig=private"} {
		_, same, err := validateOpenAIWebSandboxDownloadURLForOrigin(raw, openAIWebSandboxOrigin)
		require.NoError(t, err)
		require.Equal(t, strings.Contains(raw, "chatgpt.com"), same)
	}
}

func TestOpenAIWebSandboxRedirectCredentialsAreOriginScoped(t *testing.T) {
	var accountCalls, publicCalls, validationCalls int
	client := req.C().SetCommonBearerAuthToken("default-must-not-leak")
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	publicOrigin, _ := url.Parse("https://files.oaiusercontent.com/")
	jar.SetCookies(publicOrigin, []*http.Cookie{{Name: "account-cookie-for-public-host", Value: "must-not-leak"}})
	client.GetClient().Jar = jar
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	d := newOpenAIWebSandboxDownloader(client, http.Header{"Authorization": {"Bearer generating-account"}, "Cookie": {"session=account"}}, newOpenAIWebSandboxBudget(ctx))
	defer d.close()
	d.validateTarget = func(context.Context, *url.URL) error { validationCalls++; return nil }
	d.accountHTTP.Transport = sandboxRoundTripForTest(func(r *http.Request) (*http.Response, error) {
		accountCalls++
		require.Equal(t, "Bearer generating-account", r.Header.Get("Authorization"))
		require.Contains(t, r.Header.Get("Cookie"), "session=account")
		requestDeadline, _ := r.Context().Deadline()
		require.Equal(t, deadline, requestDeadline)
		if accountCalls == 1 {
			return sandboxResponseForTest(302, nil, "https://files.oaiusercontent.com/file?sig=private"), nil
		}
		return sandboxResponseForTest(200, []byte("verified-body"), ""), nil
	})
	d.publicHTTP.Transport = sandboxRoundTripForTest(func(r *http.Request) (*http.Response, error) {
		publicCalls++
		require.Empty(t, r.Header.Get("Authorization"))
		require.Empty(t, r.Header.Get("Cookie"))
		require.Empty(t, r.Header.Get("ChatGPT-Account-Id"))
		require.Nil(t, d.publicHTTP.Jar)
		return sandboxResponseForTest(307, nil, "https://chatgpt.com/backend-api/estuary/content?id=final"), nil
	})
	body, err := d.get("https://chatgpt.com/backend-api/estuary/content?id=first", 1024, true, true)
	require.NoError(t, err)
	require.Equal(t, []byte("verified-body"), body)
	require.Equal(t, 2, accountCalls)
	require.Equal(t, 1, publicCalls)
	require.Equal(t, 3, validationCalls)
}

func TestOpenAIWebSandboxResolverBindsConversationMessageAndPath(t *testing.T) {
	var calls int
	d := sandboxDownloaderForTest(context.Background(), func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			require.Equal(t, "chatgpt.com", r.URL.Host)
			require.Equal(t, "/backend-api/conversation/conversation/interpreter/download", r.URL.Path)
			require.Equal(t, "message", r.URL.Query().Get("message_id"))
			require.Equal(t, "/mnt/data/a b.png", r.URL.Query().Get("sandbox_path"))
			require.Equal(t, "true", r.URL.Query().Get("download_intent"))
			return sandboxResponseForTest(200, []byte(`{"download_url":"https://files.oaiusercontent.com/image?sig=private"}`), ""), nil
		}
		require.Empty(t, r.Header.Get("Authorization"))
		require.Empty(t, r.Header.Get("Cookie"))
		return sandboxResponseForTest(200, []byte("image-body"), ""), nil
	})
	defer d.close()
	body, err := d.Download(openAIWebSandboxReference{"conversation", "message", "/mnt/data/a b.png"}, 1024)
	require.NoError(t, err)
	require.Equal(t, "image-body", string(body))
	require.Equal(t, 2, calls)
	_, err = d.Download(openAIWebSandboxReference{"conversation", "message", "/mnt/data/../private.png"}, 1024)
	require.ErrorContains(t, err, "invalid_reference")
	require.Equal(t, 2, calls)
}

func TestOpenAIWebSandboxRejectsRedirectSSRFAndResolverRedirects(t *testing.T) {
	for _, target := range []string{"https://127.0.0.1/private", "https://chatgpt.com/private", "https://files.oaiusercontent.com/../private"} {
		calls := 0
		d := sandboxDownloaderForTest(context.Background(), func(*http.Request) (*http.Response, error) {
			calls++
			return sandboxResponseForTest(302, nil, target), nil
		})
		_, err := d.get("https://files.oaiusercontent.com/file", 1024, true, true)
		require.ErrorContains(t, err, "unsafe_url")
		require.Equal(t, 1, calls)
		d.close()
	}
	d := sandboxDownloaderForTest(context.Background(), func(*http.Request) (*http.Response, error) {
		return sandboxResponseForTest(302, nil, "https://files.oaiusercontent.com/file"), nil
	})
	defer d.close()
	_, err := d.resolve(openAIWebSandboxReference{"conversation", "message", "/mnt/data/a.png"})
	require.ErrorContains(t, err, "invalid_redirect")
	d.validateTarget = func(context.Context, *url.URL) error { return errors.New("private resolved address must not leak") }
	_, err = d.get("https://files.oaiusercontent.com/file?sig=private", 1024, true, true)
	require.ErrorContains(t, err, "unsafe_url")
	require.NotContains(t, err.Error(), "private resolved address")
}

func TestOpenAIWebSandboxDownloadBudgetCancellationAndRedaction(t *testing.T) {
	calls := 0
	d := sandboxDownloaderForTest(context.Background(), func(*http.Request) (*http.Response, error) {
		calls++
		response := sandboxResponseForTest(200, []byte("abc"), "")
		response.ContentLength = -1
		return response, nil
	})
	defer d.close()
	d.budget.Limits.DownloadBytes = 5
	_, err := d.get("https://files.oaiusercontent.com/file", 100, true, true)
	require.NoError(t, err)
	_, err = d.get("https://files.oaiusercontent.com/file?sig=private", 100, true, true)
	require.ErrorContains(t, err, "download_limit")
	require.Equal(t, 2, calls)
	require.NotContains(t, err.Error(), "sig=private")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d = sandboxDownloaderForTest(ctx, func(*http.Request) (*http.Response, error) {
		t.Fatal("canceled request reached transport")
		return nil, nil
	})
	defer d.close()
	_, err = d.Download(openAIWebSandboxReference{"conversation", "message", "/mnt/data/private.png"}, 1024)
	require.ErrorIs(t, err, context.Canceled)
	ctx, cancel = context.WithCancel(context.Background())
	d = sandboxDownloaderForTest(ctx, func(*http.Request) (*http.Response, error) {
		cancel()
		return nil, errors.New("signed URL transport error")
	})
	defer d.close()
	_, err = d.get("https://files.oaiusercontent.com/file?sig=private", 1024, true, true)
	require.ErrorIs(t, err, context.Canceled)
}

func TestOpenAIWebSandboxUpstreamStatusIsPreservedWithoutPrivateData(t *testing.T) {
	d := sandboxDownloaderForTest(context.Background(), func(*http.Request) (*http.Response, error) {
		return sandboxResponseForTest(429, []byte("private response body sandbox:/mnt/data/private.png"), ""), nil
	})
	defer d.close()
	_, err := d.get("https://files.oaiusercontent.com/file?sig=private", 1024, true, true)
	var status *openAIImageStatusError
	require.ErrorAs(t, err, &status)
	require.Equal(t, 429, status.StatusCode)
	require.Empty(t, status.URL)
	require.Empty(t, status.ResponseBody)
	require.NotContains(t, err.Error(), "private")
	require.ErrorIs(t, openAIWebSandboxFailure("download_timeout"), context.DeadlineExceeded)
}

func TestOpenAIWebSandboxConfiguredProxyIsNotAResponseSelectedTarget(t *testing.T) {
	client := req.C().SetProxyURL("http://127.0.0.1:32123")
	calls := 0
	client.GetTransport().DialContext = func(context.Context, string, string) (net.Conn, error) {
		calls++
		return nil, errors.New("fixture proxy dial")
	}
	d := newOpenAIWebSandboxDownloader(client, nil, newOpenAIWebSandboxBudget(context.Background()))
	defer d.close()
	transport := d.accountHTTP.Transport.(*req.Transport)
	_, err := transport.DialContext(context.Background(), "tcp", "127.0.0.1:32123")
	require.ErrorContains(t, err, "fixture proxy dial")
	require.Equal(t, 1, calls)
	_, err = transport.DialContext(context.Background(), "tcp", "127.0.0.1:32124")
	require.Error(t, err)
	require.Equal(t, 1, calls)
}

func TestOpenAIWebSandboxConversationDetailIsOneBoundedRead(t *testing.T) {
	calls := 0
	d := sandboxDownloaderForTest(context.Background(), func(r *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, "/backend-api/conversation/conversation", r.URL.Path)
		return sandboxResponseForTest(200, []byte(`{"current_node":"output"}`), ""), nil
	})
	defer d.close()
	body, err := d.ConversationDetail("conversation")
	require.NoError(t, err)
	require.JSONEq(t, `{"current_node":"output"}`, string(body))
	require.Equal(t, 1, calls)
}
