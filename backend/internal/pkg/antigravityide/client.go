// Package antigravityide implements the independent Antigravity IDE wire protocol.
// Wire identities and request shapes are adapted from narrafork-unified-gateway
// revision 73149a380d95143181cb466bd6114fe8fd919105 (agcore/client.go and oauth.go).
package antigravityide

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyurl"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
)

const (
	BaseURL                  = "https://daily-cloudcode-pa.googleapis.com"
	ProductionBaseURL        = "https://cloudcode-pa.googleapis.com"
	DefaultHubVersion        = "2.28.2"
	DefaultHubBuild          = "1010700967"
	DefaultNodeVersion       = "2.6.0"
	HubUserAgent             = "antigravity/hub/2.28.2 (aidev_client; os_type=windows; arch=amd64; cl=1010700967)"
	NodeUserAgent            = "antigravity/2.6.0 windows/amd64 google-api-nodejs-client/10.3.0"
	NodeAPIClientHeaderValue = "gl-node/22.21.1"
	managementBodyLimit      = 8 << 20
)

// ErrProxyTransportConflict means an injected dial policy cannot safely be
// composed with a proxy dialer. Explicit proxy selection never discards that policy.
var ErrProxyTransportConflict = errors.New("IDE injected dial hooks cannot be combined with a SOCKS or Shadowsocks proxy")

// ClientOptions keeps inference and Node management transports separate. A client
// should be scoped to one account/proxy identity. Injected standard transports are
// cloned before forcing HTTP/1.1; custom RoundTrippers must enforce HTTP/1.1 themselves.
type ClientOptions struct {
	ProxyURL             string
	BaseURL              string
	HTTPClient           *http.Client
	ManagementHTTPClient *http.Client
	Timeout              time.Duration
}

type Client struct {
	baseURL    string
	inference  *http.Client
	finite     *http.Client
	management *http.Client
}

// NewClient creates independent role-specific HTTP/1.1 pools using standard TLS.
// Streaming waits up to 120s for headers without a whole-response deadline.
// Finite inference has a 10-minute total deadline and no separate header timer;
// management has a 30s total/header deadline. Explicit injected deadlines prevail.
func NewClient(options ClientOptions) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(options.BaseURL), "/")
	if base == "" {
		base = BaseURL
	}
	if _, err := parseBaseURL(base); err != nil {
		return nil, err
	}
	inference, err := roleClient(options.HTTPClient, options.ProxyURL, roleTimeout(options.Timeout, options.HTTPClient, 0), 120*time.Second)
	if err != nil {
		return nil, err
	}
	finite, err := roleClient(options.HTTPClient, options.ProxyURL, roleTimeout(options.Timeout, options.HTTPClient, 10*time.Minute), 0)
	if err != nil {
		inference.CloseIdleConnections()
		return nil, err
	}
	management, err := roleClient(options.ManagementHTTPClient, options.ProxyURL, roleTimeout(options.Timeout, options.ManagementHTTPClient, 30*time.Second), 30*time.Second)
	if err != nil {
		inference.CloseIdleConnections()
		finite.CloseIdleConnections()
		return nil, err
	}
	return &Client{baseURL: base, inference: inference, finite: finite, management: management}, nil
}

func roleTimeout(explicit time.Duration, injected *http.Client, fallback time.Duration) time.Duration {
	if explicit > 0 {
		return explicit
	}
	if injected != nil && injected.Timeout > 0 {
		return injected.Timeout
	}
	return fallback
}

func roleClient(injected *http.Client, rawProxy string, timeout, headerTimeout time.Duration) (*http.Client, error) {
	var client http.Client
	var transport *http.Transport
	injectedTransport := false
	if injected != nil {
		client = *injected
		if injected.Transport != nil {
			if standard, ok := injected.Transport.(*http.Transport); ok {
				transport = standard.Clone()
				injectedTransport = true
			} else if strings.TrimSpace(rawProxy) != "" {
				return nil, errors.New("proxy configuration requires a standard HTTP transport")
			}
		}
	}
	if injected == nil || injected.Transport == nil {
		transport = http.DefaultTransport.(*http.Transport).Clone()
	}
	if transport != nil {
		transport.ForceAttemptHTTP2 = false
		transport.Protocols = new(http.Protocols)
		transport.Protocols.SetHTTP1(true)
		transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		} else {
			transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		}
		transport.TLSClientConfig.NextProtos = nil
		if !injectedTransport {
			transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
			transport.TLSHandshakeTimeout = 10 * time.Second
			transport.ResponseHeaderTimeout = headerTimeout
			transport.IdleConnTimeout = 90 * time.Second
			transport.MaxIdleConns = 32
			transport.MaxIdleConnsPerHost = 8
			transport.Proxy = nil
		}
		if strings.TrimSpace(rawProxy) != "" {
			_, parsed, err := proxyurl.Parse(rawProxy)
			if err != nil {
				return nil, fmt.Errorf("parse IDE proxy: %w", err)
			}
			if injectedTransport && parsed != nil && (parsed.Scheme == "socks5" || parsed.Scheme == "socks5h" || parsed.Scheme == "ss") &&
				(transport.DialContext != nil || transport.Dial != nil || transport.DialTLSContext != nil || transport.DialTLS != nil) {
				return nil, ErrProxyTransportConflict
			}
			// Explicit proxy selection replaces every inherited proxy route. SOCKS
			// and SS use DialContext rather than Transport.Proxy, so retaining the
			// old Proxy would silently chain two unrelated proxies.
			transport.Proxy = nil
			if err := proxyutil.ConfigureTransportProxy(transport, parsed); err != nil {
				return nil, err
			}
		}
		client.Transport = transport
	}
	if timeout > 0 && (client.Timeout <= 0 || timeout < client.Timeout) {
		client.Timeout = timeout
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client, nil
}

func (c *Client) CloseIdleConnections() {
	if c == nil {
		return
	}
	if c.inference != nil {
		c.inference.CloseIdleConnections()
	}
	if c.management != nil {
		c.management.CloseIdleConnections()
	}
	if c.finite != nil {
		c.finite.CloseIdleConnections()
	}
}

func parseBaseURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || parsed == nil || parsed.User != nil || parsed.Hostname() == "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("invalid IDE base URL")
	}
	host := strings.ToLower(parsed.Hostname())
	local := host == "localhost" || host == "127.0.0.1" || host == "::1"
	formal := (host == "daily-cloudcode-pa.googleapis.com" || host == "cloudcode-pa.googleapis.com") && (parsed.Port() == "" || parsed.Port() == "443")
	if !(local && (parsed.Scheme == "http" || parsed.Scheme == "https")) && !(formal && parsed.Scheme == "https") {
		return nil, errors.New("unsupported IDE API endpoint")
	}
	return parsed, nil
}

type APIActionProfile struct {
	Action string
	Stream bool
}

func ResolveAPIAction(action string) (APIActionProfile, error) {
	action = normalizeOperation(action)
	switch strings.ToLower(action) {
	case "", "streamgeneratecontent":
		return APIActionProfile{Action: "streamGenerateContent", Stream: true}, nil
	case "generatecontent", "image", "imagegen", "imagegeneration", "image_gen", "web", "websearch", "web_search", "webgeneratecontent":
		return APIActionProfile{Action: "generateContent"}, nil
	default:
		return APIActionProfile{}, errors.New("unsupported IDE inference action")
	}
}

func normalizeOperation(operation string) string {
	operation = strings.TrimPrefix(strings.TrimSpace(operation), "/")
	operation = strings.TrimPrefix(operation, "v1internal:")
	return strings.TrimPrefix(operation, "v1internal/")
}

func NewAPIRequestWithURL(ctx context.Context, baseURL, action, accessToken string, body []byte) (*http.Request, error) {
	profile, err := ResolveAPIAction(action)
	if err != nil {
		return nil, err
	}
	parsed, err := parseBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	parsed.Path = "/v1internal:" + profile.Action
	if profile.Stream {
		parsed.RawQuery = "alt=sse"
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("User-Agent", HubUserAgent)
	if profile.Stream && len(body) > 0 {
		req.ContentLength = -1
		req.TransferEncoding = []string{"chunked"}
	}
	return req, nil
}

// DoInference transfers one request only. Retry policy belongs to the caller,
// which knows whether downstream content has already been emitted.
func (c *Client) DoInference(ctx context.Context, action, accessToken string, body []byte) (*http.Response, error) {
	if c == nil || c.inference == nil {
		return nil, errors.New("IDE client is not configured")
	}
	req, err := NewAPIRequestWithURL(ctx, c.baseURL, action, accessToken, body)
	if err != nil {
		return nil, err
	}
	profile, _ := ResolveAPIAction(action)
	if !profile.Stream {
		if c.finite == nil {
			return nil, errors.New("IDE finite inference client is not configured")
		}
		return c.finite.Do(req)
	}
	return c.inference.Do(req)
}

func canonicalManagementOperation(operation string) (string, bool) {
	switch strings.ToLower(normalizeOperation(operation)) {
	case "loadcodeassist":
		return "loadCodeAssist", true
	case "onboarduser":
		return "onboardUser", true
	case "fetchavailablemodels":
		return "fetchAvailableModels", true
	case "retrieveuserquota":
		return "retrieveUserQuota", true
	case "retrieveuserquotasummary":
		return "retrieveUserQuotaSummary", true
	case "fetchuserinfo":
		return "fetchUserInfo", true
	case "setusersettings":
		return "setUserSettings", true
	default:
		return "", false
	}
}

// NewManagementRequestWithURL implements the Node/Hub role split, including the
// quota-summary exception. Quota summary reuses the Hub connection identity.
func NewManagementRequestWithURL(ctx context.Context, baseURL, operation, accessToken string, body []byte) (*http.Request, error) {
	operation, ok := canonicalManagementOperation(operation)
	if !ok {
		return nil, errors.New("unsupported IDE management operation")
	}
	parsed, err := parseBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	parsed.Path = "/v1internal:" + operation
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	if operation == "retrieveUserQuotaSummary" {
		req.Header.Set("User-Agent", HubUserAgent)
	} else {
		req.Header.Set("User-Agent", NodeUserAgent)
		req.Header.Set("X-Goog-Api-Client", NodeAPIClientHeaderValue)
		req.Header.Set("Accept", "*/*")
		req.Close = true
	}
	return req, nil
}

// StatusError exposes a bounded upstream body to the existing management DTO
// adapters. Error deliberately omits the body, which may contain sensitive data.
type StatusError struct {
	StatusCode int
	Body       []byte
	Operation  string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("IDE management %s returned HTTP %d", e.Operation, e.StatusCode)
}

// DoManagement returns the complete JSON object on success; it never unwraps or
// renames response fields. It makes one attempt, allowing the service to apply its
// existing account/host retry and credential-refresh rules.
func (c *Client) DoManagement(ctx context.Context, operation, accessToken string, body []byte) (json.RawMessage, error) {
	if c == nil || c.management == nil || c.inference == nil {
		return nil, errors.New("IDE client is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := c.management.Timeout
	if deadline <= 0 {
		deadline = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	operation, ok := canonicalManagementOperation(operation)
	if !ok {
		return nil, errors.New("unsupported IDE management operation")
	}
	req, err := NewManagementRequestWithURL(ctx, c.baseURL, operation, accessToken, body)
	if err != nil {
		return nil, err
	}
	client := c.management
	if normalizeOperation(operation) == "retrieveUserQuotaSummary" {
		client = c.inference
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, managementBodyLimit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > managementBodyLimit {
		return nil, errors.New("IDE management response exceeds byte limit")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &StatusError{StatusCode: resp.StatusCode, Body: raw, Operation: normalizeOperation(operation)}
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return nil, errors.New("invalid IDE management JSON object")
	}
	return json.RawMessage(raw), nil
}

type ClientMetadata struct {
	IDEType    string `json:"ide_type"`
	IDEVersion string `json:"ide_version"`
	IDEName    string `json:"ide_name"`
}

func clientMetadata() ClientMetadata {
	return ClientMetadata{IDEType: "ANTIGRAVITY", IDEVersion: DefaultNodeVersion, IDEName: "antigravity"}
}
func (c *Client) LoadCodeAssist(ctx context.Context, token string) (json.RawMessage, error) {
	body, _ := json.Marshal(struct {
		Metadata ClientMetadata `json:"metadata"`
	}{clientMetadata()})
	return c.DoManagement(ctx, "loadCodeAssist", token, body)
}
func (c *Client) OnboardUser(ctx context.Context, token, tierID string) (json.RawMessage, error) {
	body, _ := json.Marshal(struct {
		TierID   string         `json:"tier_id"`
		Metadata ClientMetadata `json:"metadata"`
	}{tierID, clientMetadata()})
	return c.DoManagement(ctx, "onboardUser", token, body)
}
func (c *Client) projectOperation(ctx context.Context, operation, token, project string) (json.RawMessage, error) {
	body, _ := json.Marshal(map[string]string{"project": strings.TrimSpace(project)})
	return c.DoManagement(ctx, operation, token, body)
}
func (c *Client) FetchAvailableModels(ctx context.Context, token, project string) (json.RawMessage, error) {
	return c.projectOperation(ctx, "fetchAvailableModels", token, project)
}
func (c *Client) RetrieveUserQuota(ctx context.Context, token, project string) (json.RawMessage, error) {
	return c.projectOperation(ctx, "retrieveUserQuota", token, project)
}
func (c *Client) RetrieveUserQuotaSummary(ctx context.Context, token, project string) (json.RawMessage, error) {
	return c.projectOperation(ctx, "retrieveUserQuotaSummary", token, project)
}
func (c *Client) FetchUserInfo(ctx context.Context, token, project string) (json.RawMessage, error) {
	return c.projectOperation(ctx, "fetchUserInfo", token, project)
}
func (c *Client) SetUserSettings(ctx context.Context, token string) (json.RawMessage, error) {
	return c.DoManagement(ctx, "setUserSettings", token, []byte(`{"user_settings":{}}`))
}
