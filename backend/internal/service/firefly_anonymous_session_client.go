package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/browserhttp"
	"github.com/tidwall/gjson"
)

const (
	fireFlyIMSTokenPreflightReadLimit              = 64 << 10
	fireFlyIMSTokenMissingAccessTokenClientMessage = "IMS Token 响应缺少 access_token"
)

var errFireFlyIMSTokenResponseMissingAccessToken = errors.New(fireFlyIMSTokenMissingAccessTokenClientMessage)

type fireFlyBrowserExecutorFactoryFunc func(proxyURL string, settings *FireFlySettings, validator fireFlyOutboundRequestValidator) (fireFlyHTTPExecutor, error)

type fireFlyBrowserSession interface {
	HTTPClient() *http.Client
	PlainHTTPClient() *http.Client
	CookieJar() http.CookieJar
	RememberURL(string)
	CloseIdleConnections()
}

type fireFlyBrowserExecutorConfig struct {
	timeout     time.Duration
	userAgent   string
	initialURLs []string
}

func newFireFlyBrowserSession(proxyURL string, config fireFlyBrowserExecutorConfig, jar http.CookieJar) (fireFlyBrowserSession, error) {
	return browserhttp.NewChromeAutoSession(strings.TrimSpace(proxyURL),
		browserhttp.WithTimeout(config.timeout),
		browserhttp.WithUserAgent(config.userAgent),
		browserhttp.WithInitialURLs(config.initialURLs...),
		browserhttp.WithCookieJar(jar),
	)
}

type fireFlyBrowserExecutor struct {
	mu         sync.RWMutex
	session    fireFlyBrowserSession
	validator  fireFlyOutboundRequestValidator
	config     fireFlyBrowserExecutorConfig
	proxyURL   string
	closed     bool
	cookieFree bool
}

func newFireFlyBrowserExecutor(proxyURL string, settings *FireFlySettings, validator fireFlyOutboundRequestValidator) (fireFlyHTTPExecutor, error) {
	resolved := resolveFireFlyClientSettings(settings)
	config := fireFlyBrowserExecutorConfig{
		timeout:     fireFlyBrowserSessionTimeout,
		userAgent:   resolved.UserAgent,
		initialURLs: []string{fireFlyBFPEndpoint, fireFlyForterPoWBaseURL, resolved.IMSTokenURL, resolved.BaseURL},
	}
	proxyURL = strings.TrimSpace(proxyURL)
	session, err := newFireFlyBrowserSession(proxyURL, config, nil)
	if err != nil {
		return nil, err
	}
	if session == nil {
		return nil, fmt.Errorf("firefly browser session is required")
	}
	return &fireFlyBrowserExecutor{session: session, validator: validator, config: config, proxyURL: proxyURL}, nil
}

func (e *fireFlyBrowserExecutor) Do(req *http.Request) (*http.Response, error) {
	return e.do(req)
}

func (e *fireFlyBrowserExecutor) DoPlain(req *http.Request, proxyURL string) (*http.Response, error) {
	if err := e.validateRequest(req); err != nil {
		return nil, err
	}
	proxyURL = strings.TrimSpace(proxyURL)

	e.mu.RLock()
	if e.closed {
		e.mu.RUnlock()
		return nil, fmt.Errorf("firefly browser executor is closed")
	}
	if e.session == nil {
		e.mu.RUnlock()
		return nil, fmt.Errorf("firefly browser session is required")
	}
	if proxyURL == e.proxyURL {
		client := e.session.PlainHTTPClient()
		if client == nil {
			e.mu.RUnlock()
			return nil, fmt.Errorf("firefly browser session is required")
		}
		e.session.RememberURL(req.URL.String())
		resp, err := doFireFlyBrowserPlainRequest(req, e.requestClient(client), nil)
		e.mu.RUnlock()
		return wrapFireFlyAttemptResponseBody(req.Context(), resp), err
	}
	config := e.config
	jar := e.session.CookieJar()
	e.mu.RUnlock()

	temporarySession, err := newFireFlyBrowserSession(proxyURL, config, jar)
	if err != nil {
		return nil, err
	}
	if temporarySession == nil || temporarySession.PlainHTTPClient() == nil {
		if temporarySession != nil {
			temporarySession.CloseIdleConnections()
		}
		return nil, fmt.Errorf("firefly browser session is required")
	}
	temporarySession.RememberURL(req.URL.String())
	resp, err := doFireFlyBrowserPlainRequest(req, e.requestClient(temporarySession.PlainHTTPClient()), temporarySession.CloseIdleConnections)
	return wrapFireFlyAttemptResponseBody(req.Context(), resp), err
}

func (e *fireFlyBrowserExecutor) do(req *http.Request) (*http.Response, error) {
	if err := e.validateRequest(req); err != nil {
		return nil, err
	}

	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return nil, fmt.Errorf("firefly browser executor is closed")
	}
	if e.session == nil || e.session.HTTPClient() == nil {
		return nil, fmt.Errorf("firefly browser session is required")
	}
	e.session.RememberURL(req.URL.String())
	resp, err := e.requestClient(e.session.HTTPClient()).Do(req)
	return wrapFireFlyAttemptResponseBody(req.Context(), resp), err
}

// Login image operations are token-only, including downloads on the same host.
func (e *fireFlyBrowserExecutor) requestClient(client *http.Client) *http.Client {
	if !e.cookieFree || client == nil {
		return client
	}
	clone := *client
	clone.Jar = nil
	return &clone
}

func (e *fireFlyBrowserExecutor) validateRequest(req *http.Request) error {
	if e == nil {
		return fmt.Errorf("firefly browser executor is required")
	}
	if err := validateFireFlyBrowserRequest(req); err != nil {
		return err
	}
	if e.validator != nil {
		return e.validator.ValidateRequestHost(req)
	}
	return nil
}

type fireFlyBrowserPlainDoResult struct {
	resp *http.Response
	err  error
}

type fireFlyBrowserPlainResponseBody struct {
	io.ReadCloser
	once    sync.Once
	cleanup func()
}

func (b *fireFlyBrowserPlainResponseBody) Close() error {
	if b == nil {
		return nil
	}
	var err error
	b.once.Do(func() {
		if b.ReadCloser != nil {
			err = b.ReadCloser.Close()
		}
		if b.cleanup != nil {
			b.cleanup()
		}
	})
	return err
}

func doFireFlyBrowserPlainRequest(req *http.Request, client *http.Client, cleanup func()) (*http.Response, error) {
	if req == nil || client == nil {
		if cleanup != nil {
			cleanup()
		}
		return nil, fmt.Errorf("firefly browser plain request is required")
	}
	var cleanupOnce sync.Once
	finish := func() {
		cleanupOnce.Do(func() {
			if cleanup != nil {
				cleanup()
			}
		})
	}
	clientClone := *client
	clientClone.Timeout = 0
	timeout, hasTimeout := HTTPUpstreamResponseHeaderTimeoutFromContext(req.Context())
	if !hasTimeout {
		resp, err := clientClone.Do(req)
		if err != nil {
			closeFireFlyResponseBody(resp)
			finish()
			return nil, err
		}
		return bindFireFlyBrowserPlainResponseBody(resp, finish), nil
	}

	requestCtx, requestCancel := context.WithCancel(req.Context())
	request := req.Clone(requestCtx)
	resultCh := make(chan fireFlyBrowserPlainDoResult)
	go func() {
		resp, err := clientClone.Do(request)
		result := fireFlyBrowserPlainDoResult{resp: resp, err: err}
		select {
		case resultCh <- result:
		case <-requestCtx.Done():
			closeFireFlyResponseBody(resp)
			finish()
		}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	completeError := func(result fireFlyBrowserPlainDoResult, err error) (*http.Response, error) {
		requestCancel()
		closeFireFlyResponseBody(result.resp)
		finish()
		return nil, err
	}

	select {
	case result := <-resultCh:
		if parentErr := req.Context().Err(); parentErr != nil {
			return completeError(result, parentErr)
		}
		if result.err != nil {
			return completeError(result, result.err)
		}
		return bindFireFlyBrowserPlainResponseBody(result.resp, func() {
			requestCancel()
			finish()
		}), nil
	case <-req.Context().Done():
		requestCancel()
		return nil, req.Context().Err()
	case <-timer.C:
		if parentErr := req.Context().Err(); parentErr != nil {
			requestCancel()
			return nil, parentErr
		}
		requestCancel()
		return nil, &UpstreamResponseHeaderTimeoutError{Timeout: timeout, Err: context.DeadlineExceeded}
	}
}

func bindFireFlyBrowserPlainResponseBody(resp *http.Response, cleanup func()) *http.Response {
	if resp == nil || resp.Body == nil {
		if cleanup != nil {
			cleanup()
		}
		return resp
	}
	resp.Body = &fireFlyBrowserPlainResponseBody{ReadCloser: resp.Body, cleanup: cleanup}
	return resp
}

func (e *fireFlyBrowserExecutor) CookieJar() http.CookieJar {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed || e.session == nil {
		return nil
	}
	return e.session.CookieJar()
}

// RebindProxy replaces only the browser transport while retaining the logical
// session's CookieJar, Chrome Auto fingerprint configuration, user agent,
// initial cookie URLs, and outbound validator. The old transport remains
// untouched unless the replacement is fully constructed.
func (e *fireFlyBrowserExecutor) RebindProxy(proxyURL string) error {
	if e == nil {
		return fmt.Errorf("firefly browser executor is required")
	}
	proxyURL = strings.TrimSpace(proxyURL)

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return fmt.Errorf("firefly browser executor is closed")
	}
	if e.session == nil {
		return fmt.Errorf("firefly browser session is required")
	}
	if proxyURL == e.proxyURL {
		return nil
	}

	previous := e.session
	replacement, err := newFireFlyBrowserSession(proxyURL, e.config, previous.CookieJar())
	if err != nil {
		return err
	}
	if replacement == nil {
		return fmt.Errorf("firefly browser session is required")
	}

	e.session = replacement
	e.proxyURL = proxyURL
	previous.CloseIdleConnections()
	return nil
}

// CloseIdleConnections permanently closes this executor. It is intentionally
// idempotent; a disposed logical session cannot be reactivated by RebindProxy.
func (e *fireFlyBrowserExecutor) CloseIdleConnections() {
	if e == nil {
		return
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	session := e.session
	e.session = nil
	e.mu.Unlock()
	if session != nil {
		session.CloseIdleConnections()
	}
}

func validateFireFlyBrowserRequest(req *http.Request) error {
	if req == nil || req.URL == nil {
		return fmt.Errorf("firefly request url is required")
	}
	scheme := strings.ToLower(strings.TrimSpace(req.URL.Scheme))
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("firefly request url must use http or https")
	}
	if strings.TrimSpace(req.URL.Hostname()) == "" {
		return fmt.Errorf("firefly request host is required")
	}
	if req.URL.User != nil {
		return fmt.Errorf("firefly request url must not contain userinfo")
	}
	return nil
}

func fireFlyOutboundValidator(upstream HTTPUpstream) fireFlyOutboundRequestValidator {
	validator, _ := upstream.(fireFlyOutboundRequestValidator)
	return validator
}

type FireFlyAnonymousSessionClient struct {
	httpUpstream  HTTPUpstream
	account       *Account
	proxyResolver *ProxyResolver
}

func NewFireFlyAnonymousSessionClient(httpUpstream ...HTTPUpstream) *FireFlyAnonymousSessionClient {
	var upstream HTTPUpstream
	if len(httpUpstream) > 0 {
		upstream = httpUpstream[0]
	}
	return &FireFlyAnonymousSessionClient{httpUpstream: upstream}
}

func (c *FireFlyAnonymousSessionClient) WithUpstreamContext(account *Account, resolver *ProxyResolver) *FireFlyAnonymousSessionClient {
	if c == nil {
		return nil
	}
	clone := *c
	clone.account = account
	clone.proxyResolver = resolver
	return &clone
}

func (c *FireFlyAnonymousSessionClient) MintSession(ctx context.Context, usesRemaining int, proxyURL string, settings *FireFlySettings) (*FireFlyAnonymousSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, fireFlyBFPTimeout)
		defer cancel()
	}
	resolved := resolveFireFlyClientSettings(settings)
	hooks := snapshotFireFlyRuntimeHooks()
	var upstream HTTPUpstream
	if c != nil {
		upstream = c.httpUpstream
	}
	executor, err := hooks.browserExecutorFactory(strings.TrimSpace(proxyURL), resolved, fireFlyOutboundValidator(upstream))
	if err != nil {
		return nil, newFireFlyTransportError(fmt.Errorf("create firefly browser session: %w", err))
	}
	mintCtx := withFireFlyHTTPExecutor(ctx, executor)
	mintCtx = withFireFlyCryptoRandReader(mintCtx, hooks.cryptoRandReader)
	device, err := hooks.bfpDeviceMinter(mintCtx, usesRemaining, strings.TrimSpace(proxyURL), resolved)
	closeFireFlyFactoryExecutorUnlessTransferred(executor, device, err)
	if err != nil {
		return nil, err
	}
	if device == nil {
		return nil, fmt.Errorf("firefly anonymous device mint returned nil")
	}
	device.UsesRemaining = usesRemaining
	token, err := c.mintToken(ctx, device.browserExecutor, nil, device.FP, resolved)
	if err != nil {
		device.closeBrowserExecutor()
		return nil, err
	}
	session, err := newFireFlyAnonymousSession(device, token, proxyURL)
	if err != nil {
		device.closeBrowserExecutor()
		return nil, err
	}
	return session, nil
}

func (c *FireFlyAnonymousSessionClient) MintSessionWithDeviceIdentity(ctx context.Context, device *FireFlyAnonymousDevice, usesRemaining int, proxyURL string, settings *FireFlySettings) (*FireFlyAnonymousSession, error) {
	if device == nil {
		return nil, fmt.Errorf("firefly anonymous device is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, fireFlyBFPTimeout)
		defer cancel()
	}
	resolved := resolveFireFlyClientSettings(settings)
	hooks := snapshotFireFlyRuntimeHooks()
	var upstream HTTPUpstream
	if c != nil {
		upstream = c.httpUpstream
	}
	executor, err := hooks.browserExecutorFactory(strings.TrimSpace(proxyURL), resolved, fireFlyOutboundValidator(upstream))
	if err != nil {
		return nil, newFireFlyTransportError(fmt.Errorf("create firefly browser session: %w", err))
	}
	clonedDevice := &FireFlyAnonymousDevice{
		FP:                 device.FP,
		ARP:                device.ARP,
		ForterID:           device.ForterID,
		UsesRemaining:      usesRemaining,
		MintedAt:           device.MintedAt,
		ExpiresAt:          device.ExpiresAt,
		ProxyURL:           strings.TrimSpace(proxyURL),
		LastLeaseAccountID: device.LastLeaseAccountID,
		browserExecutor:    executor,
	}
	token, err := c.mintToken(ctx, executor, nil, clonedDevice.FP, resolved)
	if err != nil {
		clonedDevice.closeBrowserExecutor()
		return nil, err
	}
	session, err := newFireFlyAnonymousSession(clonedDevice, token, proxyURL)
	if err != nil {
		clonedDevice.closeBrowserExecutor()
		return nil, err
	}
	return session, nil
}

func (c *FireFlyAnonymousSessionClient) MintToken(ctx context.Context, client *http.Client, fp string, settings *FireFlySettings) (*FireFlyToken, error) {
	return c.mintToken(ctx, nil, client, fp, settings)
}

func (c *FireFlyAnonymousSessionClient) mintToken(ctx context.Context, executor fireFlyHTTPExecutor, client *http.Client, fp string, settings *FireFlySettings) (*FireFlyToken, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if executor == nil && client == nil && (c == nil || c.httpUpstream == nil) {
		return nil, fmt.Errorf("firefly anonymous session http client is required")
	}
	resolved := resolveFireFlyClientSettings(settings)
	formalURL := strings.TrimSpace(resolved.IMSTokenURL)
	preflightURL, err := fireFlyIMSTokenPreflightURL(formalURL)
	if err != nil {
		return nil, err
	}

	// Production anonymous sessions and direct HTTP-client callers retain one
	// logical cookie jar across the preflight and formal mint. The HTTPUpstream
	// compatibility branch has no cookie-jar contract, so it keeps its legacy
	// single-request behavior instead of issuing a misleading preflight.
	if executor != nil || (client != nil && (c == nil || c.httpUpstream == nil)) {
		preflightReq, requestErr := newFireFlyIMSAnonymousTokenRequest(ctx, preflightURL, "", false, resolved)
		if requestErr != nil {
			return nil, requestErr
		}
		preflightResp, _ := c.doFireFlyAnonymousTokenRequest(ctx, executor, client, preflightReq)
		closeFireFlyIMSTokenPreflightResponse(preflightResp)
	}

	req, err := newFireFlyIMSAnonymousTokenRequest(ctx, formalURL, fp, true, resolved)
	if err != nil {
		return nil, err
	}
	resp, err := c.doFireFlyAnonymousTokenRequest(ctx, executor, client, req)
	if err != nil {
		return nil, newFireFlyTransportError(err)
	}
	if resp == nil {
		return nil, fmt.Errorf("upstream request failed: empty response")
	}
	defer func() { _ = resp.Body.Close() }()
	body, readErr := readFireFlyLimitedResponse(resp.Body, fireFlyReadLimit)
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, fireFlyImageUpstreamError(resp.StatusCode, resp.Header, body)
	}
	var out FireFlyTokenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("parse firefly token response: %w", err)
	}
	accessToken := strings.TrimSpace(out.AccessToken)
	if accessToken == "" {
		return nil, errFireFlyIMSTokenResponseMissingAccessToken
	}
	expiresInSeconds := int64(0)
	if result := gjson.GetBytes(body, "expires_in"); result.Exists() {
		expiresInSeconds = result.Int()
	}
	expiresIn := time.Duration(expiresInSeconds) * time.Second
	if expiresIn <= 0 {
		expiresIn = fireFlyDefaultTokenTTL
	}
	cookieHeader := ""
	var jar http.CookieJar
	if executor != nil {
		jar = fireFlyExecutorCookieJar(executor)
	} else if client != nil {
		jar = client.Jar
	}
	if jar != nil && req.URL != nil {
		cookieHeader = fireFlyCookieHeaderFromCookies(jar.Cookies(req.URL))
	}
	cookieHeader = mergeFireFlyCookieHeader(cookieHeader, resp.Cookies())
	return &FireFlyToken{AccessToken: accessToken, GuestID: strings.TrimSpace(out.GuestID), ExpiresIn: expiresIn, ExpiresAt: time.Now().Add(expiresIn), CookieHeader: cookieHeader}, nil
}

func fireFlyIMSTokenPreflightURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return "", errors.New("invalid firefly IMS token URL configuration")
	}
	if err := validateFireFlyBrowserRequest(&http.Request{URL: parsed}); err != nil {
		return "", errors.New("invalid firefly IMS token URL configuration")
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return "", errors.New("invalid firefly IMS token URL configuration")
	}
	query.Del("jslVersion")
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func newFireFlyIMSAnonymousTokenRequest(ctx context.Context, endpoint, fp string, includeFingerprint bool, settings *FireFlySettings) (*http.Request, error) {
	form := url.Values{}
	form.Set("guest_allowed", "true")
	form.Set("client_id", settings.ClientID)
	form.Set("scope", settings.TokenScope)
	if includeFingerprint {
		form.Set("fingerprint_request_id", strings.TrimSpace(fp))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	setFireFlyIMSBrowserFormHeaders(req.Header, "same-site", settings)
	return req, nil
}

func (c *FireFlyAnonymousSessionClient) doFireFlyAnonymousTokenRequest(ctx context.Context, executor fireFlyHTTPExecutor, client *http.Client, req *http.Request) (*http.Response, error) {
	if executor != nil {
		resp, err := executor.Do(req)
		return wrapFireFlyAttemptResponseBody(req.Context(), resp), err
	}
	if c != nil && c.httpUpstream != nil {
		proxyURL, err := fireFlyResolveAccountProxyURL(ctx, c.proxyResolver, c.account, req.URL.String())
		if err != nil {
			return nil, fmt.Errorf("resolve firefly proxy: %w", err)
		}
		var accountID int64
		var concurrency int
		if c.account != nil {
			accountID = c.account.ID
			concurrency = c.account.Concurrency
		}
		resp, err := c.httpUpstream.Do(req, proxyURL, accountID, concurrency)
		return wrapFireFlyAttemptResponseBody(req.Context(), resp), err
	}
	resp, err := client.Do(req)
	return wrapFireFlyAttemptResponseBody(req.Context(), resp), err
}

func closeFireFlyIMSTokenPreflightResponse(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	_, _ = readFireFlyLimitedResponse(resp.Body, fireFlyIMSTokenPreflightReadLimit)
	_ = resp.Body.Close()
}

func fireFlyCookieHeaderFromCookies(cookies []*http.Cookie) string {
	return mergeFireFlyCookieHeader("", cookies)
}

func mergeFireFlyCookieHeader(existing string, cookies []*http.Cookie) string {
	type cookiePair struct {
		name  string
		value string
	}
	pairs := make([]cookiePair, 0, len(cookies))
	indexes := make(map[string]int, len(cookies))
	for _, part := range strings.Split(existing, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, value, ok := strings.Cut(part, "=")
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if !ok || name == "" || value == "" {
			continue
		}
		if idx, exists := indexes[name]; exists {
			pairs[idx].value = value
			continue
		}
		indexes[name] = len(pairs)
		pairs = append(pairs, cookiePair{name: name, value: value})
	}
	for _, cookie := range cookies {
		if cookie == nil {
			continue
		}
		name := strings.TrimSpace(cookie.Name)
		value := strings.TrimSpace(cookie.Value)
		if name == "" || value == "" {
			continue
		}
		if idx, exists := indexes[name]; exists {
			pairs[idx].value = value
			continue
		}
		indexes[name] = len(pairs)
		pairs = append(pairs, cookiePair{name: name, value: value})
	}
	out := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		out = append(out, pair.name+"="+pair.value)
	}
	return strings.Join(out, "; ")
}
