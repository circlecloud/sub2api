package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type fireFlyBFPRoundTripperFunc func(req *http.Request) (*http.Response, error)

func (fn fireFlyBFPRoundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

type fireFlyRecordingExecutor struct {
	client       *http.Client
	responder    fireFlyBFPRoundTripperFunc
	requests     []*http.Request
	doCalls      int
	plainDoCalls int
	closeCalls   atomic.Int64
}

func newFireFlyRecordingExecutor(t *testing.T, responder fireFlyBFPRoundTripperFunc) *fireFlyRecordingExecutor {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	executor := &fireFlyRecordingExecutor{responder: responder}
	executor.client = &http.Client{Transport: executor, Jar: jar}
	return executor
}

func (e *fireFlyRecordingExecutor) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header = req.Header.Clone()
	e.requests = append(e.requests, clone)
	return e.responder(req)
}

func (e *fireFlyRecordingExecutor) Do(req *http.Request) (*http.Response, error) {
	e.doCalls++
	return e.client.Do(req)
}

func (e *fireFlyRecordingExecutor) DoPlain(req *http.Request, _ string) (*http.Response, error) {
	e.plainDoCalls++
	return e.client.Do(req)
}

func (e *fireFlyRecordingExecutor) CookieJar() http.CookieJar {
	return e.client.Jar
}

func (e *fireFlyRecordingExecutor) CloseIdleConnections() {
	e.closeCalls.Add(1)
}

type fireFlyFailingRandomReader struct {
	err error
}

func (r fireFlyFailingRandomReader) Read(_ []byte) (int, error) {
	return 0, r.err
}

type fireFlyBlockingRandomReader struct {
	entered chan struct{}
	release <-chan struct{}
	value   byte
	once    sync.Once
}

func (r *fireFlyBlockingRandomReader) Read(dst []byte) (int, error) {
	r.once.Do(func() { close(r.entered) })
	<-r.release
	for i := range dst {
		dst[i] = r.value
	}
	return len(dst), nil
}

type fireFlyFirstReadBlockingReader struct {
	entered chan struct{}
	release <-chan struct{}
	reader  io.Reader
	once    sync.Once
}

func (r *fireFlyFirstReadBlockingReader) Read(dst []byte) (int, error) {
	r.once.Do(func() {
		close(r.entered)
		<-r.release
	})
	return r.reader.Read(dst)
}

func fireFlyBFPTestResponse(req *http.Request, statusCode int, body string, cookies ...string) *http.Response {
	header := make(http.Header)
	for _, cookie := range cookies {
		header.Add("Set-Cookie", cookie)
	}
	return &http.Response{
		StatusCode: statusCode,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func decodeFireFlyARPPayloadForTest(t *testing.T, arp string) fireFlyARPPayload {
	t.Helper()
	decoded, err := base64.StdEncoding.DecodeString(arp)
	require.NoError(t, err)
	var payload fireFlyARPPayload
	require.NoError(t, json.Unmarshal(decoded, &payload))
	return payload
}

func requireFireFlyUUIDv4(t *testing.T, sid string) {
	t.Helper()
	raw := strings.ReplaceAll(strings.TrimSpace(sid), "-", "")
	require.Len(t, raw, 32)
	decoded, err := hex.DecodeString(raw)
	require.NoError(t, err)
	require.Len(t, decoded, 16)
	require.Equal(t, byte(4), decoded[6]>>4)
	require.Equal(t, byte(0x80), decoded[8]&0xc0)
}

func TestFireFlyCryptoRandomGenerationDoesNotHoldRuntimeHookMutex(t *testing.T) {
	firstRelease := make(chan struct{})
	var releaseFirstOnce sync.Once
	releaseFirst := func() { releaseFirstOnce.Do(func() { close(firstRelease) }) }
	defer releaseFirst()
	firstReader := &fireFlyBlockingRandomReader{
		entered: make(chan struct{}),
		release: firstRelease,
		value:   0x11,
	}
	cleanupFirst := setFireFlyRuntimeHooksForTest(fireFlyRuntimeHookOverrides{cryptoRandReader: firstReader})
	t.Cleanup(cleanupFirst)
	firstSnapshot := snapshotFireFlyRuntimeHooks()
	firstResult := make(chan error, 1)
	go func() {
		_, err := newFireFlyDeviceRandomnessFromReader(firstSnapshot.cryptoRandReader)
		firstResult <- err
	}()

	select {
	case <-firstReader.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first random reader did not start")
	}

	secondRelease := make(chan struct{})
	var releaseSecondOnce sync.Once
	releaseSecond := func() { releaseSecondOnce.Do(func() { close(secondRelease) }) }
	defer releaseSecond()
	secondReader := &fireFlyBlockingRandomReader{
		entered: make(chan struct{}),
		release: secondRelease,
		value:   0x22,
	}
	setterResult := make(chan func(), 1)
	go func() {
		setterResult <- setFireFlyRuntimeHooksForTest(fireFlyRuntimeHookOverrides{cryptoRandReader: secondReader})
	}()

	var cleanupSecond func()
	select {
	case cleanupSecond = <-setterResult:
		t.Cleanup(cleanupSecond)
	case <-time.After(2 * time.Second):
		t.Fatal("runtime hook setter was blocked by random I/O")
	}

	secondSnapshot := snapshotFireFlyRuntimeHooks()
	secondResult := make(chan error, 1)
	go func() {
		_, err := newFireFlyDeviceRandomnessFromReader(secondSnapshot.cryptoRandReader)
		secondResult <- err
	}()

	select {
	case <-secondReader.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("second random generation was globally serialized")
	}

	releaseFirst()
	releaseSecond()
	require.NoError(t, <-firstResult)
	require.NoError(t, <-secondResult)
}

func TestFireFlyRaceMintDevicesKeepsStartupRandomSnapshot(t *testing.T) {
	randomRelease := make(chan struct{})
	var releaseRandomOnce sync.Once
	releaseRandom := func() { releaseRandomOnce.Do(func() { close(randomRelease) }) }
	defer releaseRandom()
	randomReader := &fireFlyFirstReadBlockingReader{
		entered: make(chan struct{}),
		release: randomRelease,
		reader: bytes.NewReader(bytes.Join([][]byte{
			bytes.Repeat([]byte{0x31}, 16),
			bytes.Repeat([]byte{0x32}, 16),
			bytes.Repeat([]byte{0x33}, 16),
		}, nil)),
	}
	executor := newFireFlyRecordingExecutor(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Hostname() {
		case "idg.adobe.com":
			return fireFlyBFPTestResponse(req, http.StatusOK, `{"reason_code":0,"request_id":"fp-snapshot"}`), nil
		case "cdn123.forter.com":
			return fireFlyBFPTestResponse(req, http.StatusOK, `{"c":"challenge","d":0}`), nil
		default:
			return nil, errors.New("unexpected FireFly request: " + req.URL.String())
		}
	})
	cleanupInitial := setFireFlyRuntimeHooksForTest(fireFlyRuntimeHookOverrides{
		bfpDeviceMinter: mintFireFlyBFPDevice,
		browserExecutorFactory: func(string, *FireFlySettings, fireFlyOutboundRequestValidator) (fireFlyHTTPExecutor, error) {
			return executor, nil
		},
		cryptoRandReader: randomReader,
	})
	t.Cleanup(cleanupInitial)

	pool := NewFireFlyAnonymousPool()
	mintResult := make(chan fireFlyAnonymousMintResult, 1)
	go func() {
		device, err := pool.raceMintDevices(fireFlyAnonymousPoolKey("snapshot"), 2, "", time.Minute, nil)
		mintResult <- fireFlyAnonymousMintResult{device: device, err: err}
	}()

	select {
	case <-randomReader.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("snapshot random reader did not start")
	}

	replacementResult := make(chan func(), 1)
	go func() {
		replacementResult <- setFireFlyRuntimeHooksForTest(fireFlyRuntimeHookOverrides{
			cryptoRandReader: fireFlyFailingRandomReader{err: errors.New("replacement reader must not be used")},
		})
	}()
	select {
	case cleanupReplacement := <-replacementResult:
		t.Cleanup(cleanupReplacement)
	case <-time.After(2 * time.Second):
		t.Fatal("runtime hook replacement was blocked by in-flight mint")
	}

	releaseRandom()
	select {
	case result := <-mintResult:
		require.NoError(t, result.err)
		require.NotNil(t, result.device)
		require.Equal(t, "fp-snapshot", result.device.FP)
		require.Same(t, executor, result.device.browserExecutor)
		result.device.closeBrowserExecutor()
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight mint did not finish with its startup snapshot")
	}
}

func TestNewFireFlyBrowserExecutorSupportsShadowsocksProxy(t *testing.T) {
	t.Parallel()

	executor, err := newFireFlyBrowserExecutor("ss://aes-256-gcm:pass@127.0.0.1:8388", nil, nil)
	require.NoError(t, err)
	require.NotNil(t, executor)
	require.NotNil(t, fireFlyExecutorCookieJar(executor))
	t.Cleanup(executor.CloseIdleConnections)
}

func TestNewFireFlyBrowserExecutorClientTimeoutDoesNotCutOffSubmitPhase(t *testing.T) {
	executorValue, err := newFireFlyBrowserExecutor("", nil, nil)
	require.NoError(t, err)
	t.Cleanup(executorValue.CloseIdleConnections)

	executor, ok := executorValue.(*fireFlyBrowserExecutor)
	require.True(t, ok)
	require.NotNil(t, executor.session)
	require.NotNil(t, executor.session.HTTPClient())
	require.Greater(t, executor.session.HTTPClient().Timeout, fireFlySubmitTimeout)
	require.NotEqual(t, fireFlyBFPTimeout, executor.session.HTTPClient().Timeout)
}

func TestPostFireFlyBFPUsesConfiguredBrowserHeadersAndDedicatedAPIKey(t *testing.T) {
	var captured *http.Request
	client := &http.Client{Transport: fireFlyBFPRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		captured = req.Clone(req.Context())
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"reason_code":0,"request_id":"fp-custom"}`)),
			Request:    req,
		}, nil
	})}

	fp, err := postFireFlyBFP(context.Background(), client, []byte(`{"fingerprint":true}`), &FireFlySettings{
		Origin:    "https://bfp-origin.example.test",
		Referer:   "https://bfp-referer.example.test/",
		UserAgent: "bfp-agent",
	})

	require.NoError(t, err)
	require.Equal(t, "fp-custom", fp)
	require.NotNil(t, captured)
	require.Equal(t, "https://bfp-origin.example.test", captured.Header.Get("Origin"))
	require.Equal(t, "https://bfp-referer.example.test/", captured.Header.Get("Referer"))
	require.Equal(t, "bfp-agent", captured.Header.Get("User-Agent"))
	require.Equal(t, "genuine-bfp-ims-guest", captured.Header.Get("X-Api-Key"))
	require.Empty(t, captured.Header.Get("X-Client-Id"))
}

func TestMintFireFlyBFPDeviceUsesUniqueForterQueryAndValidARP(t *testing.T) {
	t.Cleanup(setFireFlyRuntimeHooksForTest(fireFlyRuntimeHookOverrides{
		cryptoRandReader: bytes.NewReader(bytes.Join([][]byte{
			bytes.Repeat([]byte{0x01}, 16),
			bytes.Repeat([]byte{0x02}, 16),
			bytes.Repeat([]byte{0x03}, 16),
			bytes.Repeat([]byte{0x04}, 16),
			bytes.Repeat([]byte{0x05}, 16),
			bytes.Repeat([]byte{0x06}, 16),
		}, nil)),
	}))

	var bfpCalls int
	executor := newFireFlyRecordingExecutor(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Hostname() {
		case "idg.adobe.com":
			bfpCalls++
			return fireFlyBFPTestResponse(req, http.StatusOK, `{"reason_code":0,"request_id":"fp-mint-`+string(rune('0'+bfpCalls))+`"}`), nil
		case "cdn123.forter.com":
			return fireFlyBFPTestResponse(req, http.StatusOK, `{"c":"challenge","d":0}`), nil
		default:
			t.Fatalf("unexpected FireFly request: %s", req.URL.String())
			return nil, nil
		}
	})

	var devices []*FireFlyAnonymousDevice
	for i := 0; i < 2; i++ {
		device, err := mintFireFlyBFPDevice(withFireFlyHTTPExecutor(context.Background(), executor), 2, "http://fixed-proxy.example:8080", nil)
		require.NoError(t, err)
		require.NotNil(t, device)
		devices = append(devices, device)
	}

	var forterRequests []*http.Request
	for _, req := range executor.requests {
		if req.URL.Hostname() == "cdn123.forter.com" {
			forterRequests = append(forterRequests, req)
		}
	}
	require.Len(t, forterRequests, 2)
	firstU := forterRequests[0].URL.Query().Get("u")
	secondU := forterRequests[1].URL.Query().Get("u")
	for _, forterU := range []string{firstU, secondU} {
		require.Len(t, forterU, 32)
		require.Equal(t, strings.ToLower(forterU), forterU)
		_, err := hex.DecodeString(forterU)
		require.NoError(t, err)
	}
	require.NotEqual(t, firstU, secondU)
	require.Equal(t, "2", forterRequests[0].URL.Query().Get("v"))
	require.Equal(t, "2", forterRequests[1].URL.Query().Get("v"))

	require.Equal(t, "UDF43-mnf-a4_31ck", fireFlyForterTokenMarker)
	for _, device := range devices {
		payload := decodeFireFlyARPPayloadForTest(t, device.ARP)
		requireFireFlyUUIDv4(t, payload.SID)
		require.Contains(t, payload.FTR, "__UDF43-mnf-a4_31ck_")
		require.True(t, strings.HasSuffix(payload.FTR, "-v2_tt"))
	}
}

func TestFireFlyAnonymousSessionMintUsesOneExecutorAndCookieJar(t *testing.T) {
	randomReader := bytes.NewReader(bytes.Join([][]byte{
		bytes.Repeat([]byte{0x11}, 16),
		bytes.Repeat([]byte{0x22}, 16),
		bytes.Repeat([]byte{0x33}, 16),
	}, nil))
	executor := newFireFlyRecordingExecutor(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Hostname() {
		case "idg.adobe.com":
			return fireFlyBFPTestResponse(req, http.StatusOK, `{"reason_code":0,"request_id":"fp-shared"}`, "bfp_cookie=bfp; Domain=idg.adobe.com; Path=/; Secure"), nil
		case "cdn123.forter.com":
			return fireFlyBFPTestResponse(req, http.StatusOK, `{"c":"challenge","d":0}`, "forter_cookie=forter; Domain=cdn123.forter.com; Path=/; Secure"), nil
		case "adobeid-na1.services.adobe.com":
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			form, err := url.ParseQuery(string(body))
			require.NoError(t, err)
			if form.Get("fingerprint_request_id") == "" {
				require.Empty(t, req.URL.Query().Get("jslVersion"))
				return fireFlyBFPTestResponse(req, http.StatusBadRequest, `{"error":"invalid_credentials"}`, "ims_preflight=ready; Domain=adobeid-na1.services.adobe.com; Path=/; Secure"), nil
			}
			require.Equal(t, "v2-v0.54.0-3-g58cfcb7", req.URL.Query().Get("jslVersion"))
			require.Contains(t, req.Header.Get("Cookie"), "ims_preflight=ready")
			return fireFlyBFPTestResponse(req, http.StatusOK, `{"access_token":"ims-token","guestId":"ims-guest","expires_in":3600}`, "ims_cookie=ims; Domain=adobeid-na1.services.adobe.com; Path=/; Secure"), nil
		default:
			t.Fatalf("unexpected FireFly request: %s", req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(setFireFlyRuntimeHooksForTest(fireFlyRuntimeHookOverrides{
		bfpDeviceMinter: mintFireFlyBFPDevice,
		browserExecutorFactory: func(proxyURL string, settings *FireFlySettings, validator fireFlyOutboundRequestValidator) (fireFlyHTTPExecutor, error) {
			require.Equal(t, "http://fixed-proxy.example:8080", proxyURL)
			require.NotNil(t, settings)
			require.Nil(t, validator)
			return executor, nil
		},
		cryptoRandReader: randomReader,
	}))

	upstream := &httpUpstreamRecorder{}
	client := NewFireFlyAnonymousSessionClient(upstream)
	session, err := client.MintSession(context.Background(), 2, "http://fixed-proxy.example:8080", &FireFlySettings{
		IMSTokenURL: defaultFireFlyIMSTokenURL,
	})

	require.NoError(t, err)
	require.NotNil(t, session)
	require.Same(t, executor, session.Device.browserExecutor)
	require.Same(t, executor, fireFlyAnonymousSessionExecutor(session))
	require.Len(t, executor.requests, 4)
	require.Equal(t, []string{"idg.adobe.com", "cdn123.forter.com", "adobeid-na1.services.adobe.com", "adobeid-na1.services.adobe.com"}, []string{
		executor.requests[0].URL.Hostname(),
		executor.requests[1].URL.Hostname(),
		executor.requests[2].URL.Hostname(),
		executor.requests[3].URL.Hostname(),
	})
	require.Empty(t, executor.requests[2].URL.Query().Get("jslVersion"))
	require.Equal(t, "v2-v0.54.0-3-g58cfcb7", executor.requests[3].URL.Query().Get("jslVersion"))
	require.Empty(t, upstream.requests, "production browser executor must bypass the recorder compatibility branch")
	require.Contains(t, session.CookieHeader, "ims_preflight=ready")
	require.Contains(t, session.CookieHeader, "ims_cookie=ims")

	for rawURL, cookieName := range map[string]string{
		fireFlyBFPEndpoint:        "bfp_cookie",
		fireFlyForterPoWBaseURL:   "forter_cookie",
		defaultFireFlyIMSTokenURL: "ims_cookie",
	} {
		parsed, parseErr := url.Parse(rawURL)
		require.NoError(t, parseErr)
		var names []string
		for _, cookie := range executor.CookieJar().Cookies(parsed) {
			names = append(names, cookie.Name)
		}
		require.Contains(t, names, cookieName)
	}

	session.Device.closeBrowserExecutor()
	session.Device.closeBrowserExecutor()
	require.Equal(t, int64(1), executor.closeCalls.Load())
}

func TestFireFlyFactoryExecutorClosesWhenMinterReturnsDifferentExecutor(t *testing.T) {
	t.Run("generate device", func(t *testing.T) {
		factoryExecutor := newFireFlyRecordingExecutor(t, func(req *http.Request) (*http.Response, error) {
			return nil, errors.New("factory executor must not be used: " + req.URL.String())
		})
		deviceExecutor := newFireFlyRecordingExecutor(t, func(req *http.Request) (*http.Response, error) {
			return nil, errors.New("device executor must not be used: " + req.URL.String())
		})
		hooks := fireFlyRuntimeHookSnapshot{
			bfpDeviceMinter: func(_ context.Context, usesRemaining int, proxyURL string, _ *FireFlySettings) (*FireFlyAnonymousDevice, error) {
				return &FireFlyAnonymousDevice{
					FP:              "fp-device-executor",
					UsesRemaining:   usesRemaining,
					ProxyURL:        proxyURL,
					browserExecutor: deviceExecutor,
				}, nil
			},
			browserExecutorFactory: func(string, *FireFlySettings, fireFlyOutboundRequestValidator) (fireFlyHTTPExecutor, error) {
				return factoryExecutor, nil
			},
			cryptoRandReader: bytes.NewReader(bytes.Repeat([]byte{0x41}, 48)),
		}

		device, err := generateFireFlyBFPDeviceWithHooks(2, "", nil, hooks)

		require.NoError(t, err)
		require.NotNil(t, device)
		require.Same(t, deviceExecutor, device.browserExecutor)
		require.Equal(t, int64(1), factoryExecutor.closeCalls.Load())
		require.Equal(t, int64(0), deviceExecutor.closeCalls.Load())
		device.closeBrowserExecutor()
		device.closeBrowserExecutor()
		require.Equal(t, int64(1), deviceExecutor.closeCalls.Load())
	})

	t.Run("mint session", func(t *testing.T) {
		factoryExecutor := newFireFlyRecordingExecutor(t, func(req *http.Request) (*http.Response, error) {
			return nil, errors.New("factory executor must not be used: " + req.URL.String())
		})
		deviceExecutor := newFireFlyRecordingExecutor(t, func(req *http.Request) (*http.Response, error) {
			return fireFlyBFPTestResponse(req, http.StatusOK, `{"access_token":"ims-token","guestId":"ims-guest","expires_in":3600}`), nil
		})
		cleanup := setFireFlyRuntimeHooksForTest(fireFlyRuntimeHookOverrides{
			bfpDeviceMinter: func(_ context.Context, usesRemaining int, proxyURL string, _ *FireFlySettings) (*FireFlyAnonymousDevice, error) {
				return &FireFlyAnonymousDevice{
					FP:              "fp-device-executor",
					UsesRemaining:   usesRemaining,
					ProxyURL:        proxyURL,
					browserExecutor: deviceExecutor,
				}, nil
			},
			browserExecutorFactory: func(string, *FireFlySettings, fireFlyOutboundRequestValidator) (fireFlyHTTPExecutor, error) {
				return factoryExecutor, nil
			},
		})
		t.Cleanup(cleanup)

		session, err := NewFireFlyAnonymousSessionClient().MintSession(context.Background(), 2, "", nil)

		require.NoError(t, err)
		require.NotNil(t, session)
		require.Same(t, deviceExecutor, session.Device.browserExecutor)
		require.Equal(t, int64(1), factoryExecutor.closeCalls.Load())
		require.Equal(t, int64(0), deviceExecutor.closeCalls.Load())
		session.Device.closeBrowserExecutor()
		session.Device.closeBrowserExecutor()
		require.Equal(t, int64(1), deviceExecutor.closeCalls.Load())
	})
}

func TestMintFireFlyBFPDeviceRandomFailureStopsBeforeRequests(t *testing.T) {
	t.Cleanup(setFireFlyRuntimeHooksForTest(fireFlyRuntimeHookOverrides{
		cryptoRandReader: fireFlyFailingRandomReader{err: errors.New("secure random unavailable")},
	}))

	executor := newFireFlyRecordingExecutor(t, func(req *http.Request) (*http.Response, error) {
		return fireFlyBFPTestResponse(req, http.StatusOK, `{}`), nil
	})
	device, err := mintFireFlyBFPDevice(withFireFlyHTTPExecutor(context.Background(), executor), 2, "", nil)

	require.Nil(t, device)
	require.ErrorContains(t, err, "generate forter device id")
	require.ErrorContains(t, err, "secure random unavailable")
	require.Empty(t, executor.requests)
}

func TestBuildFireFlyARPConsumesOnlyUUIDRandomness(t *testing.T) {
	t.Cleanup(setFireFlyRuntimeHooksForTest(fireFlyRuntimeHookOverrides{
		cryptoRandReader: bytes.NewReader(bytes.Repeat([]byte{0xff}, 16)),
	}))

	arp := buildFireFlyARP("forter-token", time.Time{})

	require.NotEmpty(t, arp)
	payload := decodeFireFlyARPPayloadForTest(t, arp)
	require.Equal(t, "forter-token_tt", payload.FTR)
	requireFireFlyUUIDv4(t, payload.SID)
}

func TestBuildFireFlyFakeFingerprintUsesConfiguredBrowserVersion(t *testing.T) {
	tests := []struct {
		name      string
		settings  *FireFlySettings
		wantFull  string
		wantMajor string
	}{
		{name: "default user agent", wantFull: "151.0.0.0", wantMajor: "151"},
		{
			name:      "custom chrome user agent",
			settings:  &FireFlySettings{UserAgent: "Mozilla/5.0 Chrome/127.0.6533.89 Safari/537.36"},
			wantFull:  "127.0.6533.89",
			wantMajor: "127",
		},
		{
			name:      "custom chromium user agent",
			settings:  &FireFlySettings{UserAgent: "Mozilla/5.0 Chromium/129.4.5.6 Safari/537.36"},
			wantFull:  "129.4.5.6",
			wantMajor: "129",
		},
		{
			name:      "unparseable user agent uses protocol fallback",
			settings:  &FireFlySettings{UserAgent: "custom-browser"},
			wantFull:  fireFlyBrowserFullVersionFallback,
			wantMajor: fireFlyBrowserMajorVersionFallback,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := buildFireFlyFakeFingerprintWithSettings(tt.settings)

			require.NoError(t, err)
			require.Equal(t, "Chromium "+tt.wantMajor, gjson.GetBytes(body, "userAgentData.brandsVersion.0").String())
			require.Equal(t, tt.wantFull, gjson.GetBytes(body, "userAgentData.uaFullVersion").String())
			require.Equal(t, tt.wantFull, gjson.GetBytes(body, "browserDetails.version").String())
		})
	}
}
