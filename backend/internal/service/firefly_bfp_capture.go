package service

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	mrand "math/rand"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"time"
)

const (
	fireFlyAnonymousDefaultUses = 3
	fireFlyBFPTimeout           = 45 * time.Second
	fireFlyBFPReadLimit         = 1 << 20
	fireFlyBFPEndpoint          = "https://idg.adobe.com/v1/api/bfp_capture"
	fireFlyForterPoWBaseURL     = "https://cdn123.forter.com"
	fireFlyForterTokenMarker    = "UDF43-mnf-a4_31ck"
)

type fireFlyBFPDeviceMinterFunc func(ctx context.Context, usesRemaining int, proxyURL string, settings *FireFlySettings) (*FireFlyAnonymousDevice, error)

type fireFlyRuntimeHookSnapshot struct {
	bfpDeviceMinter        fireFlyBFPDeviceMinterFunc
	browserExecutorFactory fireFlyBrowserExecutorFactoryFunc
	cryptoRandReader       io.Reader
}

type fireFlyRuntimeHookOverrides struct {
	bfpDeviceMinter        fireFlyBFPDeviceMinterFunc
	browserExecutorFactory fireFlyBrowserExecutorFactoryFunc
	cryptoRandReader       io.Reader
}

var fireFlyRuntimeHooks struct {
	mu                     sync.Mutex
	bfpDeviceMinter        fireFlyBFPDeviceMinterFunc
	browserExecutorFactory fireFlyBrowserExecutorFactoryFunc
	cryptoRandReader       io.Reader
}

type fireFlyLockedReader struct {
	mu     sync.Mutex
	reader io.Reader
}

func (r *fireFlyLockedReader) Read(dst []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reader.Read(dst)
}

func init() {
	fireFlyRuntimeHooks.bfpDeviceMinter = mintFireFlyBFPDevice
	fireFlyRuntimeHooks.browserExecutorFactory = newFireFlyBrowserExecutor
	fireFlyRuntimeHooks.cryptoRandReader = rand.Reader
}

func snapshotFireFlyRuntimeHooks() fireFlyRuntimeHookSnapshot {
	fireFlyRuntimeHooks.mu.Lock()
	defer fireFlyRuntimeHooks.mu.Unlock()
	return fireFlyRuntimeHookSnapshot{
		bfpDeviceMinter:        fireFlyRuntimeHooks.bfpDeviceMinter,
		browserExecutorFactory: fireFlyRuntimeHooks.browserExecutorFactory,
		cryptoRandReader:       fireFlyRuntimeHooks.cryptoRandReader,
	}
}

func setFireFlyRuntimeHooksForTest(overrides fireFlyRuntimeHookOverrides) func() {
	fireFlyRuntimeHooks.mu.Lock()
	previous := fireFlyRuntimeHookSnapshot{
		bfpDeviceMinter:        fireFlyRuntimeHooks.bfpDeviceMinter,
		browserExecutorFactory: fireFlyRuntimeHooks.browserExecutorFactory,
		cryptoRandReader:       fireFlyRuntimeHooks.cryptoRandReader,
	}
	if overrides.bfpDeviceMinter != nil {
		fireFlyRuntimeHooks.bfpDeviceMinter = overrides.bfpDeviceMinter
	}
	if overrides.browserExecutorFactory != nil {
		fireFlyRuntimeHooks.browserExecutorFactory = overrides.browserExecutorFactory
	}
	if overrides.cryptoRandReader != nil {
		fireFlyRuntimeHooks.cryptoRandReader = &fireFlyLockedReader{reader: overrides.cryptoRandReader}
	}
	fireFlyRuntimeHooks.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			fireFlyRuntimeHooks.mu.Lock()
			fireFlyRuntimeHooks.bfpDeviceMinter = previous.bfpDeviceMinter
			fireFlyRuntimeHooks.browserExecutorFactory = previous.browserExecutorFactory
			fireFlyRuntimeHooks.cryptoRandReader = previous.cryptoRandReader
			fireFlyRuntimeHooks.mu.Unlock()
		})
	}
}

func setFireFlyBFPDeviceMinterForTest(minter fireFlyBFPDeviceMinterFunc) func() {
	return setFireFlyRuntimeHooksForTest(fireFlyRuntimeHookOverrides{bfpDeviceMinter: minter})
}

func setFireFlyBrowserHTTPClientFactoryForTest(factory func(proxyURL string, settings *FireFlySettings) (*http.Client, error)) func() {
	if factory == nil {
		return func() {}
	}
	return setFireFlyRuntimeHooksForTest(fireFlyRuntimeHookOverrides{
		browserExecutorFactory: func(proxyURL string, settings *FireFlySettings, _ fireFlyOutboundRequestValidator) (fireFlyHTTPExecutor, error) {
			client, err := factory(proxyURL, settings)
			if err != nil {
				return nil, err
			}
			if client == nil {
				return nil, fmt.Errorf("firefly browser http client is required")
			}
			return client, nil
		},
	})
}

type fireFlyCryptoRandReaderContextKey struct{}

func withFireFlyCryptoRandReader(ctx context.Context, reader io.Reader) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if reader == nil {
		return ctx
	}
	return context.WithValue(ctx, fireFlyCryptoRandReaderContextKey{}, reader)
}

func fireFlyCryptoRandReaderFromContext(ctx context.Context) io.Reader {
	if ctx == nil {
		return nil
	}
	reader, _ := ctx.Value(fireFlyCryptoRandReaderContextKey{}).(io.Reader)
	return reader
}

func readFireFlyCryptoRandom(reader io.Reader, dst []byte) error {
	if reader == nil {
		return fmt.Errorf("firefly secure random reader is required")
	}
	_, err := io.ReadFull(reader, dst)
	return err
}

func fireFlyHTTPExecutorsIdentical(left, right fireFlyHTTPExecutor) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	leftValue := reflect.ValueOf(left)
	rightValue := reflect.ValueOf(right)
	if leftValue.Type() != rightValue.Type() || !leftValue.Type().Comparable() {
		return false
	}
	return leftValue.Interface() == rightValue.Interface()
}

func closeFireFlyFactoryExecutorUnlessTransferred(factory fireFlyHTTPExecutor, device *FireFlyAnonymousDevice, mintErr error) {
	if factory == nil {
		return
	}
	if mintErr == nil && device != nil && fireFlyHTTPExecutorsIdentical(factory, device.browserExecutor) {
		return
	}
	factory.CloseIdleConnections()
}

// GenerateFireFlyBFPDevice mints the native FireFly anonymous browser identity.
// The FP comes from Adobe's BFP capture endpoint; ARP is built from a Forter PoW
// token with the same egress proxy, matching firefly-gateway's working flow.
func GenerateFireFlyBFPDevice(usesRemaining int, proxyURL string) (*FireFlyAnonymousDevice, error) {
	return generateFireFlyBFPDeviceWithSettings(usesRemaining, proxyURL, defaultFireFlySettings())
}

func generateFireFlyBFPDeviceWithSettings(usesRemaining int, proxyURL string, settings *FireFlySettings) (*FireFlyAnonymousDevice, error) {
	return generateFireFlyBFPDeviceWithHooks(usesRemaining, proxyURL, settings, snapshotFireFlyRuntimeHooks())
}

func generateFireFlyBFPDeviceWithHooks(usesRemaining int, proxyURL string, settings *FireFlySettings, hooks fireFlyRuntimeHookSnapshot) (*FireFlyAnonymousDevice, error) {
	if usesRemaining <= 0 {
		usesRemaining = fireFlyAnonymousDefaultUses
	}
	resolved := resolveFireFlyClientSettings(settings)
	ctx, cancel := context.WithTimeout(context.Background(), fireFlyBFPTimeout)
	defer cancel()
	executor, err := hooks.browserExecutorFactory(strings.TrimSpace(proxyURL), resolved, nil)
	if err != nil {
		return nil, newFireFlyTransportError(fmt.Errorf("create firefly browser session: %w", err))
	}
	mintCtx := withFireFlyHTTPExecutor(ctx, executor)
	mintCtx = withFireFlyCryptoRandReader(mintCtx, hooks.cryptoRandReader)
	device, err := hooks.bfpDeviceMinter(mintCtx, usesRemaining, strings.TrimSpace(proxyURL), resolved)
	closeFireFlyFactoryExecutorUnlessTransferred(executor, device, err)
	return device, err
}

type fireFlyDeviceRandomness struct {
	forterU           string
	forterFingerprint string
	arpSID            string
}

func newFireFlyDeviceRandomness() (fireFlyDeviceRandomness, error) {
	return newFireFlyDeviceRandomnessFromReader(snapshotFireFlyRuntimeHooks().cryptoRandReader)
}

func newFireFlyDeviceRandomnessFromReader(reader io.Reader) (fireFlyDeviceRandomness, error) {
	forterU, err := fireFlyRandomHex(reader, 16)
	if err != nil {
		return fireFlyDeviceRandomness{}, fmt.Errorf("generate forter device id: %w", err)
	}
	fingerprintSource := make([]byte, 16)
	if err := readFireFlyCryptoRandom(reader, fingerprintSource); err != nil {
		return fireFlyDeviceRandomness{}, fmt.Errorf("generate forter fingerprint hash: %w", err)
	}
	arpSID, err := newFireFlyARPSIDFromReader(reader)
	if err != nil {
		return fireFlyDeviceRandomness{}, err
	}
	return fireFlyDeviceRandomness{
		forterU:           forterU,
		forterFingerprint: fmt.Sprintf("%x", md5.Sum(fingerprintSource)),
		arpSID:            arpSID,
	}, nil
}

func newFireFlyARPSID() (string, error) {
	return newFireFlyARPSIDFromReader(snapshotFireFlyRuntimeHooks().cryptoRandReader)
}

func newFireFlyARPSIDFromReader(reader io.Reader) (string, error) {
	uuidBytes := make([]byte, 16)
	if err := readFireFlyCryptoRandom(reader, uuidBytes); err != nil {
		return "", fmt.Errorf("generate firefly arp sid: %w", err)
	}
	uuidBytes[6] = (uuidBytes[6] & 0x0f) | 0x40
	uuidBytes[8] = (uuidBytes[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		uuidBytes[0:4], uuidBytes[4:6], uuidBytes[6:8], uuidBytes[8:10], uuidBytes[10:16]), nil
}

func fireFlyRandomHex(reader io.Reader, byteCount int) (string, error) {
	if byteCount <= 0 {
		return "", fmt.Errorf("random byte count must be positive")
	}
	buf := make([]byte, byteCount)
	if err := readFireFlyCryptoRandom(reader, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func mintFireFlyBFPDevice(ctx context.Context, usesRemaining int, proxyURL string, settings *FireFlySettings) (*FireFlyAnonymousDevice, error) {
	resolved := resolveFireFlyClientSettings(settings)
	hooks := snapshotFireFlyRuntimeHooks()
	randomReader := fireFlyCryptoRandReaderFromContext(ctx)
	if randomReader == nil {
		randomReader = hooks.cryptoRandReader
	}
	executor := fireFlyHTTPExecutorFromContext(ctx)
	ownsExecutor := false
	if executor == nil {
		var err error
		executor, err = hooks.browserExecutorFactory(strings.TrimSpace(proxyURL), resolved, nil)
		if err != nil {
			return nil, newFireFlyTransportError(fmt.Errorf("create firefly browser session: %w", err))
		}
		ownsExecutor = true
	}
	keepExecutor := false
	defer func() {
		if ownsExecutor && !keepExecutor {
			executor.CloseIdleConnections()
		}
	}()
	randomness, err := newFireFlyDeviceRandomnessFromReader(randomReader)
	if err != nil {
		return nil, err
	}
	body, err := buildFireFlyFakeFingerprintWithSettings(resolved)
	if err != nil {
		return nil, fmt.Errorf("build firefly fingerprint: %w", err)
	}
	fp, err := postFireFlyBFP(ctx, executor, body, resolved)
	if err != nil {
		return nil, fmt.Errorf("firefly bfp capture: %w", err)
	}
	forterToken, err := computeFireFlyForterToken(ctx, executor, randomness.forterU, randomness.forterFingerprint)
	if err != nil {
		return nil, fmt.Errorf("firefly forter token: %w", err)
	}
	now := time.Now()
	device := &FireFlyAnonymousDevice{
		FP:              fp,
		ARP:             buildFireFlyARPWithSID(forterToken, "", randomness.arpSID),
		ForterID:        firstFireFlyRunes(fp, 8),
		UsesRemaining:   usesRemaining,
		MintedAt:        now,
		ProxyURL:        strings.TrimSpace(proxyURL),
		browserExecutor: executor,
	}
	keepExecutor = true
	return device, nil
}

func postFireFlyBFP(ctx context.Context, executor fireFlyHTTPExecutor, body []byte, settings *FireFlySettings) (string, error) {
	resolved := resolveFireFlyClientSettings(settings)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fireFlyBFPEndpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "en-US")
	req.Header.Set("Origin", resolved.Origin)
	req.Header.Set("Referer", resolved.Referer)
	req.Header.Set("User-Agent", resolved.UserAgent)
	req.Header.Set("X-Api-Key", "genuine-bfp-ims-guest")
	req.Header.Set("X-Client-Id", "")
	if executor == nil {
		return "", fmt.Errorf("firefly browser session is required")
	}
	resp, err := executor.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, fireFlyBFPReadLimit+1))
	if err != nil {
		return "", err
	}
	if len(respBody) > fireFlyBFPReadLimit {
		return "", fmt.Errorf("bfp response too large")
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("bfp_capture status=%d body=%s", resp.StatusCode, fireFlyBFPErrorSnippet(respBody))
	}
	var out struct {
		ReasonCode int    `json:"reason_code"`
		RequestID  string `json:"request_id"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return "", fmt.Errorf("parse bfp response: %w", err)
	}
	if strings.TrimSpace(out.RequestID) == "" {
		return "", fmt.Errorf("bfp_capture returned empty request_id: %s", fireFlyBFPErrorSnippet(respBody))
	}
	return strings.TrimSpace(out.RequestID), nil
}

func computeFireFlyForterToken(ctx context.Context, executor fireFlyHTTPExecutor, forterU, fingerprintHash string) (string, error) {
	forterU = strings.TrimSpace(forterU)
	if len(forterU) != 32 {
		return "", fmt.Errorf("forter device id must be 32 hex characters")
	}
	if _, err := hex.DecodeString(forterU); err != nil {
		return "", fmt.Errorf("forter device id must be 32 hex characters: %w", err)
	}
	endpoint, err := url.Parse(fireFlyForterPoWBaseURL)
	if err != nil {
		return "", err
	}
	query := endpoint.Query()
	query.Set("u", forterU)
	query.Set("v", "2")
	endpoint.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return "", err
	}
	if executor == nil {
		return "", fmt.Errorf("firefly browser session is required")
	}
	resp, err := executor.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, fireFlyBFPReadLimit+1))
	if err != nil {
		return "", err
	}
	if len(body) > fireFlyBFPReadLimit {
		return "", fmt.Errorf("forter pow response too large")
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", fmt.Errorf("forter pow status=%d body=%s", resp.StatusCode, fireFlyBFPErrorSnippet(body))
	}
	var pow struct {
		C string `json:"c"`
		D int    `json:"d"`
	}
	if err := json.Unmarshal(body, &pow); err != nil {
		return "", fmt.Errorf("parse forter pow response: %w", err)
	}
	if strings.TrimSpace(pow.C) == "" || pow.D < 0 || pow.D > 8 {
		return "", fmt.Errorf("invalid forter pow response: %s", fireFlyBFPErrorSnippet(body))
	}
	suffix := strings.Repeat("0", pow.D)
	y := 0
	for {
		if y%2048 == 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			default:
			}
		}
		hash := md5.Sum([]byte(fmt.Sprintf("%s%d", pow.C, y)))
		if strings.HasSuffix(fmt.Sprintf("%x", hash), suffix) {
			break
		}
		y++
	}
	fingerprintHash = strings.TrimSpace(fingerprintHash)
	if fingerprintHash == "" {
		return "", fmt.Errorf("forter fingerprint hash is required")
	}
	return fmt.Sprintf("%s_%d__%s_%s-%d-v2", fingerprintHash, time.Now().UnixMilli(), fireFlyForterTokenMarker, pow.C, y), nil
}

type fireFlyARPPayload struct {
	SID string `json:"sid"`
	ARK string `json:"ark,omitempty"`
	FTR string `json:"ftr"`
}

func buildFireFlyARPWithSID(forterToken, ark, sid string) string {
	payload, _ := json.Marshal(fireFlyARPPayload{
		SID: strings.TrimSpace(sid),
		ARK: strings.TrimSpace(ark),
		FTR: strings.TrimSpace(forterToken) + "_tt",
	})
	return base64.StdEncoding.EncodeToString(payload)
}

func buildFireFlyARP(forterToken string, _ time.Time) string {
	sid, err := newFireFlyARPSID()
	if err != nil {
		return ""
	}
	return buildFireFlyARPWithSID(forterToken, "", sid)
}

func buildFireFlyFakeFingerprint() ([]byte, error) {
	return buildFireFlyFakeFingerprintWithSettings(nil)
}

func buildFireFlyFakeFingerprintWithSettings(settings *FireFlySettings) ([]byte, error) {
	resolved := resolveFireFlyClientSettings(settings)
	builder := newFireFlyFakeFingerprintBuilder()
	return builder.build(fireFlyBrowserVersionFromUserAgent(resolved.UserAgent))
}

type fireFlyFakeFingerprintBuilder struct {
	mu  sync.Mutex
	rng *mrand.Rand
}

func newFireFlyFakeFingerprintBuilder() *fireFlyFakeFingerprintBuilder {
	var seedBytes [8]byte
	_, _ = rand.Read(seedBytes[:])
	seed := int64(binary.LittleEndian.Uint64(seedBytes[:]))
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	return &fireFlyFakeFingerprintBuilder{rng: mrand.New(mrand.NewSource(seed))}
}

func (b *fireFlyFakeFingerprintBuilder) rnd() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rng.Float64()
}

func (b *fireFlyFakeFingerprintBuilder) jitter(v, amp float64) float64 {
	return v + (b.rnd()-0.5)*amp
}

func (b *fireFlyFakeFingerprintBuilder) randHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return fmt.Sprintf("%x", buf)
}

func (b *fireFlyFakeFingerprintBuilder) md5hex(value string) string {
	hash := md5.Sum([]byte(value))
	return fmt.Sprintf("%x", hash)
}

func (b *fireFlyFakeFingerprintBuilder) rect(x, y, w, h float64) map[string]float64 {
	x = b.jitter(x, 1.0)
	y = b.jitter(y, 1.0)
	w = b.jitter(w, 0.4)
	h = b.jitter(h, 0.4)
	return map[string]float64{"x": x, "y": y, "width": w, "height": h, "top": y, "right": x + w, "bottom": y + h, "left": x}
}

func (b *fireFlyFakeFingerprintBuilder) fontRect(x, y, w, h float64) map[string]any {
	rect := b.rect(x, y, w, h)
	out := make(map[string]any, len(rect)+1)
	for key, value := range rect {
		out[key] = value
	}
	out["font"] = "math"
	return out
}

func (b *fireFlyFakeFingerprintBuilder) build(browserVersion fireFlyBrowserVersion) ([]byte, error) {
	if strings.TrimSpace(browserVersion.Full) == "" || strings.TrimSpace(browserVersion.Major) == "" {
		browserVersion = fireFlyBrowserVersionFromUserAgent("")
	}
	screens := [][2]int{{1920, 1080}, {2560, 1440}, {1536, 864}, {1440, 900}, {1366, 768}, {3840, 2160}}
	screen := screens[int(b.rnd()*float64(len(screens)))]
	hardwareConcurrency := []int{4, 6, 8, 12, 16}[int(b.rnd()*5)]
	deviceMemory := []int{4, 8, 16}[int(b.rnd()*3)]
	gpus := [][2]string{
		{"Google Inc. (Intel)", "ANGLE (Intel, Intel(R) UHD Graphics 630 Direct3D11 vs_5_0 ps_5_0, D3D11)"},
		{"Google Inc. (Intel)", "ANGLE (Intel, Intel(R) Iris(R) Xe Graphics Direct3D11 vs_5_0 ps_5_0, D3D11)"},
		{"Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 Direct3D11 vs_5_0 ps_5_0, D3D11)"},
		{"Google Inc. (AMD)", "ANGLE (AMD, AMD Radeon RX 580 Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	}
	gpu := gpus[int(b.rnd()*float64(len(gpus)))]
	idgToken := fmt.Sprintf("%s-%s-%s-%s-%s", b.randHex(4), b.randHex(2), b.randHex(2), b.randHex(2), b.randHex(6))
	fontPrefs := map[string]float64{
		"default": b.jitter(162.0, 4),
		"apple":   b.jitter(162.0, 4),
		"serif":   b.jitter(137.0, 4),
		"sans":    b.jitter(162.0, 4),
		"mono":    b.jitter(122.0, 4),
		"min":     b.jitter(10.0, 1),
		"system":  b.jitter(162.0, 4),
	}
	canvasHash := b.md5hex(b.randHex(8))
	body := map[string]any{
		"metaData": map[string]any{
			"duration": map[string]int{
				"fonts": 220, "fontPreferences": 12, "audio": 1, "screenFrame": 0, "canvas": 150,
				"osCpu": 0, "languages": 1, "colorDepth": 0, "deviceMemory": 0, "screenResolution": 0,
				"hardwareConcurrency": 0, "timezone": 2, "sessionStorage": 0, "localStorage": 0, "indexedDB": 0,
				"openDatabase": 0, "cpuClass": 0, "platform": 0, "plugins": 0, "headless": 55,
				"touchSupport": 0, "vendor": 0, "vendorFlavors": 0, "cookiesEnabled": 1, "colorGamut": 0,
				"forcedColors": 0, "monochrome": 0, "contrast": 0, "reducedMotion": 0, "reducedTransparency": 0,
				"hdr": 0, "math": 0, "pdfViewerEnabled": 0, "architecture": 0, "applePay": 0,
				"privateClickMeasurement": 0, "userAgentData": 55, "mathml": 70, "clientRect": 65,
				"idgTokenLs": 0, "webGlBasics": 10, "webGlExtensions": 12, "browserDetails": 1, "speech": 170,
			},
			"totalTime":   650,
			"privateMeta": map[string]string{"idgTokenLs": idgToken},
		},
		"fonts":               fireFlyBFPFonts,
		"fontPreferences":     fontPrefs,
		"audio":               80.0 + float64(int(b.rnd()*8000))/100.0,
		"screenFrame":         [4]int{0, 0, 40, 0},
		"canvas":              map[string]any{"winding": true, "geometry": canvasHash, "text": canvasHash[:16]},
		"languages":           map[string]any{"default": []string{"en-US"}},
		"colorDepth":          24,
		"deviceMemory":        deviceMemory,
		"screenResolution":    [2]int{screen[0], screen[1]},
		"hardwareConcurrency": hardwareConcurrency,
		"timezone":            "America/New_York",
		"sessionStorage":      true,
		"localStorage":        true,
		"indexedDB":           true,
		"openDatabase":        false,
		"platform":            "Win32",
		"plugins":             fireFlyBFPPlugins,
		"headless": map[string]any{
			"chromium": true,
			"likeHeadless": map[string]any{
				"noChrome": false, "hasPermissionsBug": false, "noPlugins": false, "noMimeTypes": false,
				"notificationIsDenied": false, "prefersLightColor": true, "uaDataIsBlank": false, "pdfIsDisabled": false,
				"noTaskbar": false, "hasVvpScreenRes": false, "noWebShare": false, "noContentIndex": true,
				"noContactsManager": true, "noDownlinkMax": true,
			},
			"headless": map[string]any{"webDriverIsOn": false, "hasHeadlessUA": false},
			"stealth":  map[string]any{"hasIframeProxy": false, "hasHighChromeIndex": false, "hasBadChromeRuntime": false},
		},
		"touchSupport":        map[string]any{"maxTouchPoints": 0, "touchEvent": false, "touchStart": false},
		"vendor":              "Google Inc.",
		"vendorFlavors":       []string{"chrome"},
		"cookiesEnabled":      true,
		"colorGamut":          "srgb",
		"forcedColors":        false,
		"monochrome":          0,
		"contrast":            0,
		"reducedMotion":       false,
		"reducedTransparency": false,
		"hdr":                 false,
		"math":                b.md5hex(b.randHex(8)),
		"pdfViewerEnabled":    true,
		"architecture":        255,
		"applePay":            -1,
		"userAgentData": map[string]any{
			"architecture": "x86", "bitness": "64", "brands": []string{"Chromium"}, "brandsVersion": []string{"Chromium " + browserVersion.Major},
			"mobile": false, "model": "", "platform": "Windows", "platformVersion": "10.0", "uaFullVersion": browserVersion.Full,
		},
		"mathml": b.fontRect(8, 8, b.jitter(2084.3, 6), b.jitter(329.8, 6)),
		"clientRect": map[string]any{
			"selection":       b.rect(22.5, -342.5, 168, 23),
			"progress":        b.rect(262.5, 355.4, 164, 20),
			"summary":         b.rect(262.5, -1.5, 75.4, 67),
			"button":          b.rect(262.5, -166.5, 20, 10),
			"table":           b.rect(64.5, 8, 100.0, 141),
			"simpletext":      b.rect(20.1, 433, 279.9, 32.9),
			"transformedText": b.rect(8, 286.5, 292, 209.0),
		},
		"webGlBasics": map[string]string{
			"version": "WebGL 1.0 (OpenGL ES 2.0 Chromium)", "vendor": "WebKit",
			"vendorUnmasked": gpu[0], "renderer": "WebKit WebGL", "rendererUnmasked": gpu[1],
			"shadingLanguageVersion": "WebGL GLSL ES 1.0 (OpenGL ES GLSL ES 1.0 Chromium)",
		},
		"webGlExtensions":          b.md5hex(b.randHex(8)),
		"browserDetails":           map[string]any{"private": false, "name": "Chrome", "version": browserVersion.Full, "platform": "win", "detailedName": "chrome"},
		"speech":                   map[string]any{"numVoices": 3, "voices": []string{"Microsoft David - English (United States)", "Microsoft Zira - English (United States)", "Microsoft Mark - English (United States)"}},
		"mode":                     "kBlocking",
		"fontBatchSizeNonBlocking": 3,
		"version":                  "1.0.13",
	}
	return json.Marshal(body)
}

var fireFlyBFPFonts = []string{
	"Arial", "Arial Narrow", "Book Antiqua", "Bookman Old Style", "Calibri", "Calibri Light", "Cambria", "Cambria Math",
	"Candara", "Century", "Century Gothic", "Comic Sans MS", "Consolas", "Constantia", "Corbel", "Courier New",
	"Franklin Gothic Medium", "Garamond", "Georgia", "Helvetica", "Impact", "Lucida Console", "Microsoft Sans Serif",
	"Palatino Linotype", "Segoe UI", "SimHei", "SimSun", "Symbol", "Tahoma", "Times New Roman", "Trebuchet MS", "Verdana",
	"Webdings", "Wingdings", "Wingdings 2", "Wingdings 3",
}

var fireFlyBFPPlugins = []map[string]any{
	{"name": "PDF Viewer", "description": "Portable Document Format", "mimeTypes": []map[string]string{{"type": "application/pdf", "suffixes": "pdf"}, {"type": "text/pdf", "suffixes": "pdf"}}},
	{"name": "Chrome PDF Viewer", "description": "Portable Document Format", "mimeTypes": []map[string]string{{"type": "application/pdf", "suffixes": "pdf"}, {"type": "text/pdf", "suffixes": "pdf"}}},
	{"name": "Chromium PDF Viewer", "description": "Portable Document Format", "mimeTypes": []map[string]string{{"type": "application/pdf", "suffixes": "pdf"}, {"type": "text/pdf", "suffixes": "pdf"}}},
	{"name": "Microsoft Edge PDF Viewer", "description": "Portable Document Format", "mimeTypes": []map[string]string{{"type": "application/pdf", "suffixes": "pdf"}, {"type": "text/pdf", "suffixes": "pdf"}}},
	{"name": "WebKit built-in PDF", "description": "Portable Document Format", "mimeTypes": []map[string]string{{"type": "application/pdf", "suffixes": "pdf"}, {"type": "text/pdf", "suffixes": "pdf"}}},
}

func fireFlyBFPErrorSnippet(body []byte) string {
	value := strings.TrimSpace(string(body))
	if len(value) > 160 {
		value = value[:160]
	}
	return value
}

func firstFireFlyRunes(value string, n int) string {
	runes := []rune(strings.TrimSpace(value))
	if n <= 0 || len(runes) <= n {
		return string(runes)
	}
	return string(runes[:n])
}
