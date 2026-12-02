package browserhttp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyurl"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
	utls "github.com/refraction-networking/utls"
	"golang.org/x/net/http2"
	xproxy "golang.org/x/net/proxy"
)

const (
	ChromeAutoFingerprint = "chrome_auto"
)

var ChromeAutoALPNProtocols = []string{"h2", "http/1.1"}

type schemeTransport struct {
	https http.RoundTripper
	http  http.RoundTripper
}

func (t schemeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req != nil && req.URL != nil && strings.EqualFold(req.URL.Scheme, "http") && t.http != nil {
		return t.http.RoundTrip(req)
	}
	return t.https.RoundTrip(req)
}

type Session struct {
	client        *http.Client
	httpClient    *http.Client
	jar           http.CookieJar
	h2Transport   *http2.Transport
	httpTransport *http.Transport

	alpnProtocols []string
	fingerprint   string
	userAgent     string
	defaultDomain string
	defaultPath   string

	mu              sync.Mutex
	knownCookieURLs map[string]struct{}
	cookies         map[string]Cookie
}

type Request struct {
	URL     string
	Query   url.Values
	Form    url.Values
	Headers http.Header
	JSON    any
}

type Response struct {
	StatusCode int
	URL        string
	Headers    http.Header
	Body       string
	JSON       map[string]any
}

type Cookie struct {
	Name     string
	Value    string
	Domain   string
	Path     string
	Secure   bool
	HTTPOnly bool
}

type Option func(*options)

type options struct {
	Timeout       time.Duration
	UserAgent     string
	InitialURLs   []string
	DefaultDomain string
	DefaultPath   string
	CookieJar     http.CookieJar
}

func NewChromeAutoSession(rawProxyURL string, opts ...Option) (*Session, error) {
	cfg := options{
		Timeout:       30 * time.Second,
		UserAgent:     "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36",
		DefaultDomain: "chatgpt.com",
		DefaultPath:   "/",
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if strings.TrimSpace(cfg.DefaultPath) == "" {
		cfg.DefaultPath = "/"
	}

	_, parsedProxyURL, err := proxyurl.Parse(rawProxyURL)
	if err != nil {
		return nil, err
	}
	jar := cfg.CookieJar
	if jar == nil {
		jar, err = cookiejar.New(nil)
		if err != nil {
			return nil, err
		}
	}
	h2Transport := &http2.Transport{
		DialTLSContext: func(ctx context.Context, network, addr string, tlsConfig *tls.Config) (net.Conn, error) {
			return dialChromeAutoTLS(ctx, network, addr, tlsConfig, parsedProxyURL)
		},
		IdleConnTimeout: cfg.Timeout,
	}
	httpTransport := &http.Transport{
		IdleConnTimeout:       cfg.Timeout,
		ResponseHeaderTimeout: cfg.Timeout,
	}
	if err := proxyutil.ConfigureTransportProxy(httpTransport, parsedProxyURL); err != nil {
		return nil, err
	}
	client := &http.Client{
		Transport:     schemeTransport{https: h2Transport, http: httpTransport},
		Jar:           jar,
		Timeout:       cfg.Timeout,
		CheckRedirect: noRedirect,
	}
	s := &Session{
		client: client,
		httpClient: &http.Client{
			Transport:     httpTransport,
			Jar:           jar,
			Timeout:       cfg.Timeout,
			CheckRedirect: noRedirect,
		},
		jar:             jar,
		h2Transport:     h2Transport,
		httpTransport:   httpTransport,
		alpnProtocols:   append([]string(nil), ChromeAutoALPNProtocols...),
		fingerprint:     ChromeAutoFingerprint,
		userAgent:       strings.TrimSpace(cfg.UserAgent),
		defaultDomain:   strings.TrimPrefix(strings.TrimSpace(cfg.DefaultDomain), "."),
		defaultPath:     strings.TrimSpace(cfg.DefaultPath),
		knownCookieURLs: make(map[string]struct{}),
		cookies:         make(map[string]Cookie),
	}
	for _, rawURL := range cfg.InitialURLs {
		s.RememberURL(rawURL)
	}
	return s, nil
}

func WithTimeout(timeout time.Duration) Option {
	return func(o *options) { o.Timeout = timeout }
}

func WithUserAgent(userAgent string) Option {
	return func(o *options) { o.UserAgent = userAgent }
}

func WithInitialURLs(urls ...string) Option {
	return func(o *options) { o.InitialURLs = append(o.InitialURLs, urls...) }
}

func WithDefaultCookieDomain(domain string) Option {
	return func(o *options) { o.DefaultDomain = domain }
}

func WithDefaultCookiePath(path string) Option {
	return func(o *options) { o.DefaultPath = path }
}

func WithCookieJar(jar http.CookieJar) Option {
	return func(o *options) { o.CookieJar = jar }
}

func (s *Session) Get(ctx context.Context, request Request) (*Response, error) {
	req, err := s.newHTTPRequest(ctx, http.MethodGet, request)
	if err != nil {
		return nil, err
	}
	return s.do(s.clientForScheme(req.URL.Scheme), req, request.URL)
}

func (s *Session) PostForm(ctx context.Context, request Request) (*Response, error) {
	body := strings.NewReader(request.Form.Encode())
	req, err := s.newHTTPRequest(ctx, http.MethodPost, request)
	if err != nil {
		return nil, err
	}
	req.Body = io.NopCloser(body)
	req.ContentLength = int64(body.Len())
	if req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return s.do(s.clientForScheme(req.URL.Scheme), req, request.URL)
}

func (s *Session) PostJSON(ctx context.Context, request Request) (*Response, error) {
	var bodyBytes []byte
	if request.JSON != nil {
		encoded, err := json.Marshal(request.JSON)
		if err != nil {
			return nil, err
		}
		bodyBytes = encoded
	}
	req, err := s.newHTTPRequest(ctx, http.MethodPost, request)
	if err != nil {
		return nil, err
	}
	body := bytes.NewReader(bodyBytes)
	req.Body = io.NopCloser(body)
	req.ContentLength = int64(body.Len())
	if req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return s.do(s.clientForScheme(req.URL.Scheme), req, request.URL)
}

func (s *Session) SetCookie(cookie Cookie) {
	cookie.Name = strings.TrimSpace(cookie.Name)
	if cookie.Name == "" {
		return
	}
	if strings.TrimSpace(cookie.Path) == "" {
		cookie.Path = s.defaultPath
	}
	if strings.TrimSpace(cookie.Path) == "" {
		cookie.Path = "/"
	}
	cookie.Domain = strings.TrimPrefix(strings.TrimSpace(cookie.Domain), ".")
	if cookie.Domain == "" {
		cookie.Domain = s.defaultDomain
	}
	targetURL := cookieURL(cookie)
	if targetURL != nil && s.jar != nil {
		s.jar.SetCookies(targetURL, []*http.Cookie{{
			Name:     cookie.Name,
			Value:    cookie.Value,
			Domain:   cookie.Domain,
			Path:     cookie.Path,
			Secure:   cookie.Secure,
			HttpOnly: cookie.HTTPOnly,
		}})
		s.RememberURL(targetURL.String())
	}
	s.rememberCookie(cookie)
}

func (s *Session) Cookies() []Cookie {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	urls := make([]string, 0, len(s.knownCookieURLs))
	for rawURL := range s.knownCookieURLs {
		urls = append(urls, rawURL)
	}
	s.mu.Unlock()
	for _, rawURL := range urls {
		s.rememberJarCookies(rawURL)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	cookies := make([]Cookie, 0, len(s.cookies))
	for _, cookie := range s.cookies {
		if strings.TrimSpace(cookie.Name) != "" {
			cookies = append(cookies, cookie)
		}
	}
	return cookies
}

func (s *Session) HTTPClient() *http.Client { return s.client }

func (s *Session) CloseIdleConnections() {
	if s == nil {
		return
	}
	if s.h2Transport != nil {
		s.h2Transport.CloseIdleConnections()
	}
	if s.httpTransport != nil {
		s.httpTransport.CloseIdleConnections()
	}
}

func (s *Session) PlainHTTPClient() *http.Client { return s.httpClient }

func (s *Session) H2Transport() *http2.Transport { return s.h2Transport }

func (s *Session) CookieJar() http.CookieJar { return s.jar }

func (s *Session) ALPNProtocols() []string { return append([]string(nil), s.alpnProtocols...) }

func (s *Session) Fingerprint() string { return s.fingerprint }

func (s *Session) RememberURL(rawURL string) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return
	}
	origin := parsed.Scheme + "://" + parsed.Host + "/"
	s.mu.Lock()
	defer s.mu.Unlock()
	s.knownCookieURLs[origin] = struct{}{}
}

func (s *Session) newHTTPRequest(ctx context.Context, method string, request Request) (*http.Request, error) {
	parsed, err := url.Parse(strings.TrimSpace(request.URL))
	if err != nil {
		return nil, err
	}
	if len(request.Query) > 0 {
		query := parsed.Query()
		for key, values := range request.Query {
			for _, value := range values {
				query.Add(key, value)
			}
		}
		parsed.RawQuery = query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header = request.Headers.Clone()
	if req.Header == nil {
		req.Header = http.Header{}
	}
	if s.userAgent != "" && req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", s.userAgent)
	}
	return req, nil
}

func (s *Session) clientForScheme(scheme string) *http.Client {
	if strings.EqualFold(scheme, "http") && s.httpClient != nil {
		return s.httpClient
	}
	return s.client
}

func (s *Session) do(client *http.Client, req *http.Request, requestURL string) (*Response, error) {
	if client == nil {
		client = s.client
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, readErr
	}
	out := &Response{
		StatusCode: resp.StatusCode,
		URL:        requestURL,
		Headers:    resp.Header.Clone(),
		Body:       string(body),
	}
	if resp.Request != nil && resp.Request.URL != nil {
		out.URL = resp.Request.URL.String()
	}
	if out.URL == "" {
		out.URL = requestURL
	}
	if len(body) > 0 {
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err == nil && payload != nil {
			out.JSON = payload
		}
	}
	s.RememberURL(requestURL)
	s.RememberURL(out.URL)
	s.rememberResponseCookies(out.URL, resp.Cookies())
	s.rememberJarCookies(requestURL)
	s.rememberJarCookies(out.URL)
	return out, nil
}

func (s *Session) rememberResponseCookies(rawURL string, cookies []*http.Cookie) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" {
		return
	}
	host := parsed.Hostname()
	for _, cookie := range cookies {
		if cookie == nil || strings.TrimSpace(cookie.Name) == "" {
			continue
		}
		domain := strings.TrimPrefix(strings.TrimSpace(cookie.Domain), ".")
		if domain == "" {
			domain = host
		}
		path := strings.TrimSpace(cookie.Path)
		if path == "" {
			path = "/"
		}
		s.rememberCookie(Cookie{
			Name:     strings.TrimSpace(cookie.Name),
			Value:    cookie.Value,
			Domain:   domain,
			Path:     path,
			Secure:   cookie.Secure,
			HTTPOnly: cookie.HttpOnly,
		})
	}
}

func (s *Session) rememberJarCookies(rawURL string) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || s.jar == nil {
		return
	}
	for _, cookie := range s.jar.Cookies(parsed) {
		if cookie == nil || strings.TrimSpace(cookie.Name) == "" {
			continue
		}
		s.rememberCookie(Cookie{
			Name:   strings.TrimSpace(cookie.Name),
			Value:  cookie.Value,
			Domain: parsed.Hostname(),
			Path:   "/",
			Secure: parsed.Scheme == "https",
		})
	}
}

func (s *Session) rememberCookie(cookie Cookie) {
	cookie.Name = strings.TrimSpace(cookie.Name)
	if cookie.Name == "" {
		return
	}
	cookie.Domain = strings.TrimPrefix(strings.TrimSpace(cookie.Domain), ".")
	if strings.TrimSpace(cookie.Path) == "" {
		cookie.Path = "/"
	}
	key := strings.ToLower(cookie.Domain) + "|" + cookie.Path + "|" + strings.ToLower(cookie.Name)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cookies[key] = cookie
}

func noRedirect(req *http.Request, via []*http.Request) error {
	return http.ErrUseLastResponse
}

func cookieURL(cookie Cookie) *url.URL {
	domain := strings.TrimPrefix(strings.TrimSpace(cookie.Domain), ".")
	if domain == "" {
		domain = "chatgpt.com"
	}
	path := strings.TrimSpace(cookie.Path)
	if path == "" {
		path = "/"
	}
	return &url.URL{Scheme: "https", Host: domain, Path: path}
}

func dialChromeAutoTLS(ctx context.Context, network, addr string, tlsConfig *tls.Config, proxyURL *url.URL) (net.Conn, error) {
	plainConn, err := dialTunnel(ctx, network, addr, proxyURL)
	if err != nil {
		return nil, err
	}
	return chromeAutoTLSHandshake(ctx, plainConn, addr, tlsConfig)
}

func dialTunnel(ctx context.Context, network, addr string, proxyURL *url.URL) (net.Conn, error) {
	if proxyURL == nil {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	scheme := strings.ToLower(proxyURL.Scheme)
	switch scheme {
	case "http", "https":
		return dialHTTPProxyTunnel(ctx, proxyURL, addr)
	case "socks5", "socks5h":
		dialer, err := xproxy.FromURL(proxyURL, xproxy.Direct)
		if err != nil {
			return nil, fmt.Errorf("create SOCKS5 dialer: %w", err)
		}
		if contextDialer, ok := dialer.(xproxy.ContextDialer); ok {
			return contextDialer.DialContext(ctx, "tcp", addr)
		}
		return dialProxyWithContext(ctx, dialer, "tcp", addr)
	case "ss":
		transport := &http.Transport{}
		if err := proxyutil.ConfigureTransportProxy(transport, proxyURL); err != nil {
			return nil, err
		}
		if transport.DialContext == nil {
			return nil, fmt.Errorf("create Shadowsocks dialer: missing dial context")
		}
		return transport.DialContext(ctx, "tcp", addr)
	default:
		return nil, fmt.Errorf("unsupported proxy scheme: %s", scheme)
	}
}

func dialHTTPProxyTunnel(ctx context.Context, proxyURL *url.URL, targetAddr string) (net.Conn, error) {
	proxyAddr := proxyURL.Host
	if proxyURL.Port() == "" {
		if strings.EqualFold(proxyURL.Scheme, "https") {
			proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "443")
		} else {
			proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "80")
		}
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("connect to proxy: %w", err)
	}
	if strings.EqualFold(proxyURL.Scheme, "https") {
		serverName := proxyURL.Hostname()
		tlsConn := tls.Client(conn, httpsProxyTLSConfig(serverName))
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("TLS handshake with proxy: %w", err)
		}
		conn = tlsConn
	}

	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: targetAddr},
		Host:   targetAddr,
		Header: make(http.Header),
	}
	if proxyURL.User != nil {
		username := proxyURL.User.Username()
		password, _ := proxyURL.User.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(username+":"+password)))
	}
	if err := req.Write(conn); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write CONNECT request: %w", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read CONNECT response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("proxy CONNECT failed: %s", resp.Status)
	}
	return conn, nil
}

func httpsProxyTLSConfig(serverName string) *tls.Config {
	return &tls.Config{
		ServerName: serverName,
		MinVersion: tls.VersionTLS12,
	}
}

func chromeAutoTLSHandshake(ctx context.Context, conn net.Conn, addr string, tlsConfig *tls.Config) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	cfg := &utls.Config{ServerName: host, NextProtos: ChromeAutoALPNProtocols}
	if tlsConfig != nil {
		cfg.Rand = tlsConfig.Rand
		cfg.Time = tlsConfig.Time
		cfg.RootCAs = tlsConfig.RootCAs
		cfg.ClientCAs = tlsConfig.ClientCAs
		cfg.InsecureSkipVerify = tlsConfig.InsecureSkipVerify
		cfg.CipherSuites = tlsConfig.CipherSuites
		cfg.SessionTicketsDisabled = tlsConfig.SessionTicketsDisabled
		cfg.MinVersion = tlsConfig.MinVersion
		cfg.MaxVersion = tlsConfig.MaxVersion
		cfg.DynamicRecordSizingDisabled = tlsConfig.DynamicRecordSizingDisabled
		cfg.KeyLogWriter = tlsConfig.KeyLogWriter
		if strings.TrimSpace(tlsConfig.ServerName) != "" {
			cfg.ServerName = tlsConfig.ServerName
		}
	}
	uconn := utls.UClient(conn, cfg, utls.HelloChrome_Auto)
	if err := uconn.BuildHandshakeState(); err == nil {
		for _, ext := range uconn.Extensions {
			if alpnExt, ok := ext.(*utls.ALPNExtension); ok {
				alpnExt.AlpnProtocols = ChromeAutoALPNProtocols
			}
		}
	}
	if err := uconn.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("TLS handshake failed: %w", err)
	}
	return uconn, nil
}

func dialProxyWithContext(ctx context.Context, dialer xproxy.Dialer, network, addr string) (net.Conn, error) {
	type result struct {
		conn net.Conn
		err  error
	}
	done := make(chan result, 1)
	go func() {
		conn, err := dialer.Dial(network, addr)
		done <- result{conn: conn, err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-done:
		if res.conn != nil && ctx.Err() != nil {
			_ = res.conn.Close()
			return nil, ctx.Err()
		}
		return res.conn, res.err
	}
}
