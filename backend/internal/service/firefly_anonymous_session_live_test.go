package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tidwall/gjson"
)

func TestLiveFireFlyAnonymousSessionAccessTokenResponse(t *testing.T) {
	if os.Getenv("FIREFLY_LIVE_ACCESS_TOKEN_TEST") != "1" {
		t.Skip("set FIREFLY_LIVE_ACCESS_TOKEN_TEST=1 to mint a real FireFly anonymous session access token")
	}

	proxyURL := strings.TrimSpace(os.Getenv("FIREFLY_LIVE_PROXY_URL"))
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	startedAt := time.Now()
	session, preTokenDebug, rawBody, err := liveMintFireFlyAnonymousSessionWithRawTokenResponse(ctx, fireFlyAnonymousSessionMaxUses, proxyURL, nil)
	if strings.TrimSpace(preTokenDebug) != "" {
		t.Logf("firefly live pre-token debug:\n%s", preTokenDebug)
	}
	if err != nil {
		t.Fatalf("mint real firefly anonymous session: %v\nerror detail:\n%s", err, describeFireFlyLiveError(err))
	}
	if session == nil || session.Token == nil || strings.TrimSpace(session.AccessToken) == "" {
		t.Fatalf("mint real firefly anonymous session returned empty token")
	}

	now := time.Now()
	usableUntil := session.ExpiresAt.Add(-fireFlyAnonymousTokenExpirySkew)
	usableFor := time.Until(usableUntil).Truncate(time.Second)
	if usableFor < 0 {
		usableFor = 0
	}

	t.Logf("firefly live token response full dump:")
	t.Logf("  proxy_url_set: %t", proxyURL != "")
	t.Logf("  request_duration: %s", now.Sub(startedAt).Truncate(time.Millisecond))
	t.Logf("  raw_ims_token_response: %s", string(rawBody))
	t.Logf("  access_token: %s", session.AccessToken)
	t.Logf("  access_token_len: %d", len(session.AccessToken))
	t.Logf("  guest_id: %q", session.GuestID)
	t.Logf("  expires_in_seconds: %.0f", session.Token.ExpiresIn.Seconds())
	t.Logf("  minted_at: %s", session.MintedAt.Format(time.RFC3339Nano))
	t.Logf("  expires_at: %s", session.ExpiresAt.Format(time.RFC3339Nano))
	t.Logf("  token_expiry_skew_seconds: %.0f", fireFlyAnonymousTokenExpirySkew.Seconds())
	t.Logf("  pool_usable_until: %s", usableUntil.Format(time.RFC3339Nano))
	t.Logf("  pool_usable_for: %s", usableFor)
	if session.Device != nil {
		t.Logf("  device_fp: %s", strings.TrimSpace(session.Device.FP))
		t.Logf("  device_arp: %s", strings.TrimSpace(session.Device.ARP))
		t.Logf("  device_forter_id: %s", strings.TrimSpace(session.Device.ForterID))
		t.Logf("  device_uses_remaining: %d", session.Device.UsesRemaining)
		t.Logf("  device_minted_at: %s", session.Device.MintedAt.Format(time.RFC3339Nano))
		t.Logf("  device_expires_at: %s", session.Device.ExpiresAt.Format(time.RFC3339Nano))
	}
}

func liveMintFireFlyAnonymousSessionWithRawTokenResponse(ctx context.Context, usesRemaining int, proxyURL string, settings *FireFlySettings) (*FireFlyAnonymousSession, string, []byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resolved := resolveFireFlyClientSettings(settings)
	executor, err := snapshotFireFlyRuntimeHooks().browserExecutorFactory(strings.TrimSpace(proxyURL), resolved, nil)
	if err != nil {
		return nil, "", nil, err
	}
	device, debug, err := liveMintFireFlyBFPDeviceWithDebug(ctx, executor, usesRemaining, strings.TrimSpace(proxyURL))
	if err != nil {
		executor.CloseIdleConnections()
		return nil, debug, nil, err
	}
	if device == nil {
		executor.CloseIdleConnections()
		return nil, debug, nil, fmt.Errorf("firefly anonymous device mint returned nil")
	}
	device.UsesRemaining = usesRemaining
	token, rawBody, err := liveMintFireFlyTokenWithRawResponse(ctx, executor, device.FP, resolved)
	if err != nil {
		device.closeBrowserExecutor()
		return nil, debug, rawBody, err
	}
	session, err := newFireFlyAnonymousSession(device, token, proxyURL)
	if err != nil {
		device.closeBrowserExecutor()
		return nil, debug, rawBody, err
	}
	return session, debug, rawBody, nil
}

func liveMintFireFlyBFPDeviceWithDebug(ctx context.Context, executor fireFlyHTTPExecutor, usesRemaining int, proxyURL string) (*FireFlyAnonymousDevice, string, error) {
	var debug strings.Builder
	debug.WriteString("bfp_capture_endpoint: ")
	debug.WriteString(fireFlyBFPEndpoint)
	debug.WriteString("\n")
	debug.WriteString("proxy_url_set: ")
	debug.WriteString(fmt.Sprintf("%t", strings.TrimSpace(proxyURL) != ""))
	debug.WriteString("\n")
	body, err := buildFireFlyFakeFingerprint()
	if err != nil {
		debug.WriteString("build_fake_fingerprint_error: ")
		debug.WriteString(describeFireFlyLiveError(err))
		debug.WriteString("\n")
		return nil, debug.String(), fmt.Errorf("build firefly fingerprint: %w", err)
	}
	debug.WriteString("bfp_capture_request_body_len: ")
	debug.WriteString(fmt.Sprintf("%d", len(body)))
	debug.WriteString("\n")
	debug.WriteString("bfp_capture_request_body: ")
	debug.Write(body)
	debug.WriteString("\n")

	fp, statusCode, respBody, err := postFireFlyBFPWithDebug(ctx, executor, body)
	debug.WriteString("bfp_capture_status: ")
	debug.WriteString(fmt.Sprintf("%d", statusCode))
	debug.WriteString("\n")
	debug.WriteString("bfp_capture_response_body_len: ")
	debug.WriteString(fmt.Sprintf("%d", len(respBody)))
	debug.WriteString("\n")
	debug.WriteString("bfp_capture_response_body: ")
	debug.Write(respBody)
	debug.WriteString("\n")
	if err != nil {
		debug.WriteString("bfp_capture_error_detail:\n")
		debug.WriteString(describeFireFlyLiveError(err))
		debug.WriteString("\n")
		return nil, debug.String(), fmt.Errorf("firefly bfp capture: %w", err)
	}
	debug.WriteString("bfp_capture_request_id: ")
	debug.WriteString(fp)
	debug.WriteString("\n")

	randomness, err := newFireFlyDeviceRandomness()
	if err != nil {
		return nil, debug.String(), fmt.Errorf("generate firefly device randomness: %w", err)
	}
	forterToken, err := computeFireFlyForterToken(ctx, executor, randomness.forterU, randomness.forterFingerprint)
	if err != nil {
		debug.WriteString("forter_token_error_detail:\n")
		debug.WriteString(describeFireFlyLiveError(err))
		debug.WriteString("\n")
		return nil, debug.String(), fmt.Errorf("firefly forter token: %w", err)
	}
	debug.WriteString("forter_token: ")
	debug.WriteString(forterToken)
	debug.WriteString("\n")
	now := time.Now()
	return &FireFlyAnonymousDevice{
		FP:              fp,
		ARP:             buildFireFlyARPWithSID(forterToken, "", randomness.arpSID),
		ForterID:        firstFireFlyRunes(fp, 8),
		UsesRemaining:   usesRemaining,
		MintedAt:        now,
		ProxyURL:        strings.TrimSpace(proxyURL),
		browserExecutor: executor,
	}, debug.String(), nil
}

func postFireFlyBFPWithDebug(ctx context.Context, executor fireFlyHTTPExecutor, body []byte) (string, int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fireFlyBFPEndpoint, bytes.NewReader(body))
	if err != nil {
		return "", 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "en-US")
	req.Header.Set("Origin", defaultFireFlyOrigin)
	req.Header.Set("Referer", defaultFireFlyReferer)
	req.Header.Set("User-Agent", defaultFireFlyUserAgent)
	req.Header.Set("X-Api-Key", "genuine-bfp-ims-guest")
	req.Header.Set("X-Client-Id", "")
	resp, err := executor.Do(req)
	if err != nil {
		return "", 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, fireFlyBFPReadLimit+1))
	if err != nil {
		return "", resp.StatusCode, respBody, err
	}
	if len(respBody) > fireFlyBFPReadLimit {
		return "", resp.StatusCode, respBody, fmt.Errorf("bfp response too large")
	}
	if resp.StatusCode != http.StatusOK {
		return "", resp.StatusCode, respBody, fmt.Errorf("bfp_capture status=%d body=%s", resp.StatusCode, fireFlyBFPErrorSnippet(respBody))
	}
	var out struct {
		ReasonCode int    `json:"reason_code"`
		RequestID  string `json:"request_id"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return "", resp.StatusCode, respBody, fmt.Errorf("parse bfp response: %w", err)
	}
	if strings.TrimSpace(out.RequestID) == "" {
		return "", resp.StatusCode, respBody, fmt.Errorf("bfp_capture returned empty request_id: %s", fireFlyBFPErrorSnippet(respBody))
	}
	return strings.TrimSpace(out.RequestID), resp.StatusCode, respBody, nil
}

func liveMintFireFlyTokenWithRawResponse(ctx context.Context, executor fireFlyHTTPExecutor, fp string, settings *FireFlySettings) (*FireFlyToken, []byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if executor == nil {
		return nil, nil, fmt.Errorf("firefly anonymous session http executor is required")
	}
	resolved := resolveFireFlyClientSettings(settings)
	form := url.Values{}
	form.Set("guest_allowed", "true")
	form.Set("client_id", resolved.ClientID)
	form.Set("scope", resolved.TokenScope)
	form.Set("fingerprint_request_id", strings.TrimSpace(fp))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(resolved.IMSTokenURL), bytes.NewReader([]byte(form.Encode())))
	if err != nil {
		return nil, nil, err
	}
	setFireFlyCommonHeaders(req.Header, resolved)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded;charset=UTF-8")
	resp, err := executor.Do(req)
	if err != nil {
		return nil, nil, newFireFlyTransportError(err)
	}
	if resp == nil {
		return nil, nil, fmt.Errorf("upstream request failed: empty response")
	}
	defer func() { _ = resp.Body.Close() }()
	body, readErr := readFireFlyLimitedResponse(resp.Body, fireFlyReadLimit)
	if readErr != nil {
		return nil, body, readErr
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, body, fireFlyImageUpstreamError(resp.StatusCode, resp.Header, body)
	}
	var out FireFlyTokenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, body, fmt.Errorf("parse firefly token response: %w", err)
	}
	if strings.TrimSpace(out.AccessToken) == "" {
		return nil, body, fmt.Errorf("firefly token response missing access_token")
	}
	expiresInSeconds := int64(0)
	if result := gjson.GetBytes(body, "expires_in"); result.Exists() {
		expiresInSeconds = result.Int()
	}
	expiresIn := time.Duration(expiresInSeconds) * time.Second
	if expiresIn <= 0 {
		expiresIn = fireFlyDefaultTokenTTL
	}
	return &FireFlyToken{AccessToken: strings.TrimSpace(out.AccessToken), GuestID: strings.TrimSpace(out.GuestID), ExpiresIn: expiresIn, ExpiresAt: time.Now().Add(expiresIn)}, body, nil
}

func describeFireFlyLiveError(err error) string {
	if err == nil {
		return "<nil>"
	}
	var builder strings.Builder
	for depth, current := 0, err; current != nil && depth < 16; depth++ {
		builder.WriteString(fmt.Sprintf("[%d] type=%T error=%q go=%#v\n", depth, current, current.Error(), current))
		var urlErr *url.Error
		if errors.As(current, &urlErr) {
			builder.WriteString(fmt.Sprintf("    url_error_op=%q url=%q err_type=%T err=%#v\n", urlErr.Op, urlErr.URL, urlErr.Err, urlErr.Err))
		}
		var netErr net.Error
		if errors.As(current, &netErr) {
			builder.WriteString(fmt.Sprintf("    net_error_timeout=%t temporary=%t\n", netErr.Timeout(), netErr.Temporary()))
		}
		current = errors.Unwrap(current)
	}
	return builder.String()
}
