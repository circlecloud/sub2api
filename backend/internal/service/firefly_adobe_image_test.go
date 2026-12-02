package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFireFlyAdobeNonceUTF16(t *testing.T) {
	for _, prompt := range []string{"hello", strings.Repeat("x", 255) + "😀suffix", strings.Repeat("😀", 128) + "suffix"} {
		expected := prompt
		if strings.HasPrefix(prompt, "xxx") {
			expected = strings.Repeat("x", 255) + "�"
		}
		if strings.HasPrefix(prompt, "😀") {
			expected = strings.Repeat("😀", 128)
		}
		require.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte("raw-id-"+expected))), fireFlyAdobeNonce("raw-id", prompt))
	}
	require.NotEqual(t, fireFlyNonce("id", strings.Repeat("😀", 200)), fireFlyAdobeNonce("id", strings.Repeat("😀", 200)))
}

func TestFireFlyAdobeGenerationRecoveryKeepsTask(t *testing.T) {
	for _, stage := range []string{"submit", "poll", "none"} {
		t.Run(stage, func(t *testing.T) {
			responses := []*http.Response{}
			if stage == "submit" {
				responses = append(responses, fireFlyImageHTTPResponse(401, `{"error":"unauthorized"}`))
			}
			responses = append(responses, fireFlyImageHTTPResponse(202, `{"resultUrl":"https://poll.example.test/result/original"}`))
			if stage == "poll" {
				responses = append(responses, fireFlyImageHTTPResponse(401, `{"error":"unauthorized"}`))
			}
			responses = append(responses, fireFlyImageHTTPResponse(200, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/output.jpg"}]}`), fireFlyImageHTTPResponse(200, "image-data"))
			upstream := &httpUpstreamRecorder{responses: responses}
			a := adobeTestAccount()
			a.Credentials = adobeTestCredentials()
			a.Status = StatusActive
			withTestFireFlyFreshSessionHTTPUpstream(t, upstream, a)
			repo := &adobeAuthRepo{account: a}
			auth := NewFireFlyAdobeAuthService(repo, nil, nil)
			refreshes := 0
			auth.exchange = func(context.Context, string, *Proxy) (map[string]any, error) {
				refreshes++
				creds := adobeTestCredentials()
				creds["access_token"] = "fresh"
				return creds, nil
			}
			gateway := testFireFlyImageService(upstream, "https://firefly-native.test")
			gateway.fireFlyAdobeAuth = auth
			result, err := gateway.ForwardOpenAIImageToFireFly(context.Background(), a, fireFlyGenerationTask(), "")
			require.NoError(t, err)
			require.Len(t, result.Images, 1)
			expectedRefreshes := 1
			if stage == "none" {
				expectedRefreshes = 0
			}
			require.Equal(t, expectedRefreshes, refreshes)
			submissions := 0
			polls := 0
			for _, req := range upstream.requests {
				require.Empty(t, req.Header.Get("Cookie"))
				require.Empty(t, req.Header.Get("X-Arp-Session-Id"))
				switch req.URL.Host {
				case "firefly-native.test":
					submissions++
					require.Equal(t, fireFlyAdobeNonce("user", fireFlyGenerationTask().Prompt), req.Header.Get("X-Nonce"))
					var payload FireFlyGenerateRequest
					require.NoError(t, json.Unmarshal(fireFlyRecordedRequestBody(t, req), &payload))
					require.Equal(t, "ff-image-generate", payload.GenerationMetadata.Submodule)
				case "poll.example.test":
					polls++
					require.Equal(t, "/result/original", req.URL.Path)
					require.Empty(t, req.Header.Get("X-Nonce"))
				case "cdn.example.test":
					require.Empty(t, req.Header.Get("Authorization"))
					require.Empty(t, req.Header.Get("X-Api-Key"))
				default:
					t.Fatalf("unexpected endpoint %s", req.URL.Host)
				}
			}
			expectedSubmits := 1
			if stage == "submit" {
				expectedSubmits = 2
			}
			require.Equal(t, expectedSubmits, submissions)
			expectedPolls := 1
			if stage == "poll" {
				expectedPolls = 2
			}
			require.Equal(t, expectedPolls, polls)
		})
	}
}

func TestFireFlyAdobeCookieFreeBrowserRequests(t *testing.T) {
	endpoint, _ := url.Parse("https://firefly.adobe.io/test")
	jar, _ := cookiejar.New(nil)
	jar.SetCookies(endpoint, []*http.Cookie{{Name: "ims_sid", Value: "secret"}})
	client := &http.Client{Jar: jar, Transport: adobeRoundTripper(func(req *http.Request) (*http.Response, error) {
		require.Empty(t, req.Header.Get("Cookie"))
		return fireFlyImageHTTPResponse(200, "data"), nil
	})}
	executor := &fireFlyBrowserExecutor{session: &fireFlyBrowserSessionStub{httpClient: client, plainClient: client, jar: jar}, cookieFree: true}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, endpoint.String(), nil)
	response, err := executor.Do(req)
	require.NoError(t, err)
	response.Body.Close()
	response, err = executor.DoPlain(req, "")
	require.NoError(t, err)
	response.Body.Close()
	require.Same(t, jar, client.Jar)
}

func TestFireFlyAdobeUnknownSubmitIsNotRepeated(t *testing.T) {
	for _, failure := range []error{io.EOF, context.DeadlineExceeded} {
		upstream := &httpUpstreamRecorder{err: failure}
		a := adobeTestAccount()
		a.Credentials = adobeTestCredentials()
		withTestFireFlyFreshSessionHTTPUpstream(t, upstream, a)
		gateway := testFireFlyImageService(upstream, "https://firefly-native.test")
		gateway.fireFlyAdobeAuth = NewFireFlyAdobeAuthService(&adobeAuthRepo{account: a}, nil, nil)
		_, err := gateway.ForwardOpenAIImageToFireFly(context.Background(), a, fireFlyGenerationTask(), "")
		require.Error(t, err)
		require.Len(t, upstream.requests, 1)
		var unknown *fireFlyImageSubmitOutcomeUnknownError
		require.ErrorAs(t, err, &unknown)
	}
}

func TestFireFlyAdobeUploadHeaders(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{fireFlyImageHTTPResponse(200, `{"id":"blob"}`)}}
	a := adobeTestAccount()
	a.Credentials = adobeTestCredentials()
	client := NewFireFlyImageClient(upstream)
	_, err := client.UploadImage(context.Background(), a, "token", "anonymous-arp", []byte("image"), "image/png", nil)
	require.NoError(t, err)
	require.Equal(t, "Bearer token", upstream.lastReq.Header.Get("Authorization"))
	require.Equal(t, "clio-playground-web", upstream.lastReq.Header.Get("X-Api-Key"))
	require.Empty(t, upstream.lastReq.Header.Get("Cookie"))
	require.Empty(t, upstream.lastReq.Header.Get("X-Arp-Session-Id"))
}

func TestFireFlyAdobeDoesNotRefreshEntitlementOrRateLimit(t *testing.T) {
	for _, status := range []int{403, 429} {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{fireFlyImageHTTPResponse(status, `{"error":"denied"}`)}}
		a := adobeTestAccount()
		a.Credentials = adobeTestCredentials()
		withTestFireFlyFreshSessionHTTPUpstream(t, upstream, a)
		auth := NewFireFlyAdobeAuthService(&adobeAuthRepo{account: a}, nil, nil)
		auth.exchange = func(context.Context, string, *Proxy) (map[string]any, error) {
			t.Fatal("must not refresh non-auth failure")
			return nil, nil
		}
		gateway := testFireFlyImageService(upstream, "https://firefly-native.test")
		gateway.fireFlyAdobeAuth = auth
		_, err := gateway.ForwardOpenAIImageToFireFly(context.Background(), a, fireFlyGenerationTask(), "")
		require.Error(t, err)
		require.Len(t, upstream.requests, 1)
		require.False(t, shouldSkipFireFlyAccountStateMutation(a, &FireFlyImageUpstreamError{StatusCode: status}))
	}
}
