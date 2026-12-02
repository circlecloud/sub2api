package service

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestNewOpenAIGatewayServiceUsesFireFlySettingsFromKV(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		fireFlyImageHTTPResponse(http.StatusOK, `{"access_token":"ims-token","expires_in":3600}`),
		fireFlyImageHTTPResponse(http.StatusAccepted, `{"links":{"result":{"href":"https://poll.example.test/result/kv"}}}`),
		fireFlyImageHTTPResponse(http.StatusOK, `{"status":"succeeded","outputs":[{"presignedUrl":"https://cdn.example.test/kv.jpg"}]}`),
		fireFlyImageHTTPResponse(http.StatusOK, `kv-bytes`),
		fireFlyImageHTTPResponse(http.StatusOK, fireFlyFeatureAuthQuotaResponse(1, 2)),
	}}
	repo := newFireFlyTestSettingRepo()
	repo.setValue(SettingKeyFireFlyBaseURL, "https://firefly-kv.test/v1")
	repo.setValue(SettingKeyFireFlyIMSTokenURL, "https://ims-kv.test/token")
	repo.setValue(SettingKeyFireFlyClientID, "kv-client")
	repo.setValue(SettingKeyFireFlyOrigin, "https://origin-kv.test")
	repo.setValue(SettingKeyFireFlyReferer, "https://referer-kv.test/app/")
	repo.setValue(SettingKeyFireFlyUserAgent, "kv-agent")
	repo.setValue(SettingKeyFireFlyTokenScope, "kv-scope")
	repo.setValue(SettingKeyFireFlyFeatureAuthProfileURL, "https://feature-kv.test/profile?quota=1")
	repo.setValue(SettingKeyFireFlyGeneratePath, "https://generate-kv.test/v3/generate?mode=async")
	repo.setValue(SettingKeyFireFlyPollAttempts, "1")
	repo.setValue(SettingKeyFireFlyPollIntervalSeconds, "1")
	settingSvc := newFireFlyTestSettingService(repo)
	svc := NewOpenAIGatewayService(
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		&config.Config{},
		nil,
		nil,
		nil,
		nil,
		nil,
		upstream,
		nil,
		nil,
		nil,
		nil,
		nil,
		settingSvc,
	)
	account := testFireFlyImageAccount()
	svc.fireFlyAnonymousPool = testFireFlyAnonymousPool(account.ID, testFireFlyAnonymousDevice())

	result, err := svc.ForwardOpenAIImageToFireFly(context.Background(), account, fireFlyGenerationTask(), "")

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Len(t, result.Images, 1)
	require.Len(t, upstream.requests, 5)
	require.Equal(t, "ims-kv.test", upstream.requests[0].URL.Host)
	tokenForm, err := url.ParseQuery(string(upstream.bodies[0]))
	require.NoError(t, err)
	require.Equal(t, "kv-client", tokenForm.Get("client_id"))
	require.Equal(t, "kv-scope", tokenForm.Get("scope"))
	require.Equal(t, "https://origin-kv.test", upstream.requests[0].Header.Get("Origin"))
	require.Equal(t, "https://referer-kv.test/app/", upstream.requests[0].Header.Get("Referer"))
	require.Equal(t, "kv-agent", upstream.requests[0].Header.Get("User-Agent"))
	require.Equal(t, "generate-kv.test", upstream.requests[1].URL.Host)
	require.Equal(t, "/v3/generate", upstream.requests[1].URL.Path)
	require.Equal(t, "async", upstream.requests[1].URL.Query().Get("mode"))
	require.Equal(t, "kv-client", upstream.requests[1].Header.Get("X-Api-Key"))
	require.Equal(t, "https://origin-kv.test", upstream.requests[1].Header.Get("Origin"))
	require.Equal(t, "https://referer-kv.test/app/", upstream.requests[1].Header.Get("Referer"))
	require.Equal(t, "kv-agent", upstream.requests[1].Header.Get("User-Agent"))
	require.Equal(t, "https://poll.example.test/result/kv", upstream.requests[2].URL.String())
	require.Equal(t, "https://cdn.example.test/kv.jpg", upstream.requests[3].URL.String())
	require.Equal(t, "https://origin-kv.test", upstream.requests[3].Header.Get("Origin"))
	require.Equal(t, "https://referer-kv.test/app/", upstream.requests[3].Header.Get("Referer"))
	require.Equal(t, "kv-agent", upstream.requests[3].Header.Get("User-Agent"))
	require.Equal(t, "feature-kv.test", upstream.requests[4].URL.Host)
	require.Equal(t, "/profile", upstream.requests[4].URL.Path)
	require.Equal(t, "1", upstream.requests[4].URL.Query().Get("quota"))
	require.Equal(t, "kv-client", upstream.requests[4].Header.Get("X-Api-Key"))
	expectedProxyURL := account.Proxy.URL()
	require.Equal(t, []string{expectedProxyURL, expectedProxyURL, expectedProxyURL, "", expectedProxyURL}, upstream.proxyURLs)
	require.Equal(t, "/v3/generate", result.UpstreamEndpoint)
}
