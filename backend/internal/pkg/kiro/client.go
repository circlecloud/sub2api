package kiro

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proberequest"
	"github.com/google/uuid"
)

const (
	KiroVersion              = "0.11.107"
	defaultKiroRegion        = "us-east-1"
	defaultKiroNodeVersion   = "22.22.0"
	defaultKiroSystemVersion = "darwin#24.6.0"
	defaultKiroAgentMode     = "vibe"
)

type RequestOptions struct {
	Region        string
	APIRegion     string
	MachineID     string
	ProfileARN    string
	KiroVersion   string
	SystemVersion string
	NodeVersion   string
	AgentMode     string
	Endpoint      string
	IsAPIKey      bool
}

type Endpoint struct {
	Name      string
	URL       string
	Origin    string
	AmzTarget string
}

// ExchangeObserver optionally observes an exchange before status handling consumes its body.
type ExchangeObserver func(*http.Request, func() (*http.Response, error)) (*http.Response, error)

type ClientOptions struct {
	ExchangeObserver ExchangeObserver
	HTTPClient       *http.Client
	Endpoints        []Endpoint
	UserAgent        string
	AmzUserAgent     string
	AgentMode        string
}

// Client uses Kiro-compatible application headers and account-provided client
// fingerprint fields. TLS-level impersonation is intentionally left to the
// repository-wide HTTP/proxy layer instead of being hard-coded here, so Kiro
// auth remains consistent with the rest of sub2api's transport configuration.
type Client struct {
	httpClient       *http.Client
	exchangeObserver ExchangeObserver
	endpoints        []Endpoint
	defaultEndpoints bool
	userAgent        string
	amzUserAgent     string
	agentMode        string
}

type ClientResponse struct {
	Endpoint Endpoint
	Response *http.Response
}

func DefaultEndpoints() []Endpoint {
	return []Endpoint{DefaultIDEEndpoint(RequestOptions{})}
}

func DefaultIDEEndpoint(opts RequestOptions) Endpoint {
	resolved := normalizeRequestOptions(opts)
	return Endpoint{
		Name:   "IDE",
		URL:    fmt.Sprintf("https://q.%s.amazonaws.com/generateAssistantResponse", resolved.apiRegion),
		Origin: "AI_EDITOR",
	}
}

// defaultResponseHeaderTimeout bounds only the wait for response headers,
// matching the other upstreams; streamed bodies are not bounded by it.
const defaultResponseHeaderTimeout = 300 * time.Second

// newDefaultHTTPClient sets no total timeout so long event streams are not cut
// off while reading the body.
func newDefaultHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = defaultResponseHeaderTimeout
	return &http.Client{Transport: transport}
}

func NewClient(opts ClientOptions) *Client {
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = newDefaultHTTPClient()
	}
	defaultEndpoints := len(opts.Endpoints) == 0
	endpoints := opts.Endpoints
	if defaultEndpoints {
		endpoints = DefaultEndpoints()
	}
	userAgent := opts.UserAgent
	if userAgent == "" {
		userAgent = defaultUserAgent("")
	}
	amzUserAgent := opts.AmzUserAgent
	if amzUserAgent == "" {
		amzUserAgent = defaultAmzUserAgent("")
	}
	agentMode := opts.AgentMode
	if agentMode == "" {
		agentMode = "spec"
	}
	return &Client{
		httpClient:       httpClient,
		exchangeObserver: opts.ExchangeObserver,
		endpoints:        append([]Endpoint(nil), endpoints...),
		defaultEndpoints: defaultEndpoints,
		userAgent:        userAgent,
		amzUserAgent:     amzUserAgent,
		agentMode:        agentMode,
	}
}

func (c *Client) Do(ctx context.Context, accessToken string, payload *KiroPayload) (*ClientResponse, error) {
	if payload == nil {
		return nil, fmt.Errorf("kiro payload is nil")
	}
	if c == nil {
		c = NewClient(ClientOptions{})
	}

	endpoints := c.endpoints
	var lastErr error
	var attempts []error
	for _, endpoint := range endpoints {
		attemptPayload := *payload
		attemptPayload.ConversationState.CurrentMessage.UserInputMessage.Origin = endpoint.Origin

		body, err := json.Marshal(&attemptPayload)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.URL, bytes.NewReader(body))
		if err != nil {
			lastErr = err
			attempts = append(attempts, endpointAttemptError(endpoint.Name, err))
			continue
		}
		c.setHeaders(req, endpoint, accessToken)

		resp, err := c.doExchange(req)
		if err != nil {
			lastErr = err
			attempts = append(attempts, endpointAttemptError(endpoint.Name, err))
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			lastErr = &HTTPStatusError{Endpoint: endpoint.Name, StatusCode: resp.StatusCode, Body: readRateLimitedBody(resp.Body)}
			attempts = append(attempts, lastErr)
			if proberequest.Enabled(ctx) {
				return nil, allEndpointsFailedError(lastErr, attempts)
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			bodyBytes, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			statusErr := &HTTPStatusError{Endpoint: endpoint.Name, StatusCode: resp.StatusCode, Body: string(bodyBytes)}
			lastErr = statusErr
			attempts = append(attempts, statusErr)
			if errors.Is(statusErr, ErrUnauthorized) || (proberequest.Enabled(ctx) && resp.StatusCode == 529) {
				return nil, statusErr
			}
			continue
		}
		return &ClientResponse{Endpoint: endpoint, Response: resp}, nil
	}

	return nil, allEndpointsFailedError(lastErr, attempts)
}

func (c *Client) DoWithOptions(ctx context.Context, accessToken string, payload *KiroPayload, opts RequestOptions) (*ClientResponse, error) {
	if payload == nil {
		return nil, fmt.Errorf("kiro payload is nil")
	}
	if c == nil {
		c = NewClient(ClientOptions{})
	}
	resolved := normalizeRequestOptions(opts)
	endpoints := c.endpoints
	if c.defaultEndpoints {
		endpoints = []Endpoint{DefaultIDEEndpoint(opts)}
	}
	endpoints = selectKiroEndpoint(endpoints, resolved.endpoint)

	var lastErr error
	var attempts []error
	for _, endpoint := range endpoints {
		attemptPayload := *payload
		attemptPayload.ConversationState.CurrentMessage.UserInputMessage.Origin = endpoint.Origin
		if resolved.profileARN != "" {
			attemptPayload.ProfileArn = resolved.profileARN
		}

		body, err := json.Marshal(&attemptPayload)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.URL, bytes.NewReader(body))
		if err != nil {
			lastErr = err
			attempts = append(attempts, endpointAttemptError(endpoint.Name, err))
			continue
		}
		c.setKiroRsIDEHeaders(req, accessToken, resolved)

		resp, err := c.doExchange(req)
		if err != nil {
			lastErr = err
			attempts = append(attempts, endpointAttemptError(endpoint.Name, err))
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			lastErr = &HTTPStatusError{Endpoint: endpoint.Name, StatusCode: resp.StatusCode, Body: readRateLimitedBody(resp.Body)}
			attempts = append(attempts, lastErr)
			if proberequest.Enabled(ctx) {
				return nil, allEndpointsFailedError(lastErr, attempts)
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			bodyBytes, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			statusErr := &HTTPStatusError{Endpoint: endpoint.Name, StatusCode: resp.StatusCode, Body: string(bodyBytes)}
			lastErr = statusErr
			attempts = append(attempts, statusErr)
			if errors.Is(statusErr, ErrUnauthorized) || (proberequest.Enabled(ctx) && resp.StatusCode == 529) {
				return nil, statusErr
			}
			continue
		}
		return &ClientResponse{Endpoint: endpoint, Response: resp}, nil
	}

	return nil, allEndpointsFailedError(lastErr, attempts)
}

// maxRateLimitedBodyBytes bounds the 429 body kept for diagnostics.
const maxRateLimitedBodyBytes = 64 << 10

// readRateLimitedBody drains and closes a 429 body, keeping at most
// maxRateLimitedBodyBytes; an empty body keeps the "rate limited" placeholder.
func readRateLimitedBody(body io.ReadCloser) string {
	defer func() { _ = body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(body, maxRateLimitedBodyBytes))
	_, _ = io.Copy(io.Discard, body)
	if strings.TrimSpace(string(data)) == "" {
		return "rate limited"
	}
	return string(data)
}

// endpointAttemptError tags a transport/request error with its endpoint name
// while keeping the original error in the chain.
func endpointAttemptError(endpoint string, err error) error {
	return fmt.Errorf("kiro endpoint %s: %w", endpoint, err)
}

// allEndpointsFailedError wraps ErrAllEndpointsFailed and the last attempt
// error (so errors.As still reaches the last HTTPStatusError) and lists every
// earlier endpoint failure in the message.
func allEndpointsFailedError(lastErr error, attempts []error) error {
	if lastErr == nil {
		return ErrAllEndpointsFailed
	}
	if len(attempts) <= 1 {
		return fmt.Errorf("%w: %w", ErrAllEndpointsFailed, lastErr)
	}
	summaries := make([]string, 0, len(attempts)-1)
	for _, attempt := range attempts[:len(attempts)-1] {
		summaries = append(summaries, endpointAttemptSummary(attempt))
	}
	return fmt.Errorf("%w: %w (earlier attempts: %s)", ErrAllEndpointsFailed, lastErr, strings.Join(summaries, "; "))
}

func endpointAttemptSummary(err error) string {
	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) && statusErr != nil {
		return fmt.Sprintf("%s HTTP %d", statusErr.Endpoint, statusErr.StatusCode)
	}
	return err.Error()
}

func (c *Client) doExchange(req *http.Request) (*http.Response, error) {
	client := proberequest.Client(c.httpClient, req.Context())
	if c.exchangeObserver != nil {
		return c.exchangeObserver(req, func() (*http.Response, error) { return client.Do(req) })
	}
	return client.Do(req)
}

func (c *Client) setHeaders(req *http.Request, endpoint Endpoint, accessToken string) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("X-Amz-Target", endpoint.AmzTarget)
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("X-Amz-User-Agent", c.amzUserAgent)
	req.Header.Set("x-amzn-kiro-agent-mode", c.agentMode)
	req.Header.Set("x-amzn-codewhisperer-optout", "true")
	req.Header.Set("Amz-Sdk-Request", "attempt=1; max=3")
	req.Header.Set("Amz-Sdk-Invocation-Id", uuid.NewString())
	if accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}
}

type normalizedRequestOptions struct {
	apiRegion     string
	machineID     string
	profileARN    string
	kiroVersion   string
	systemVersion string
	nodeVersion   string
	agentMode     string
	endpoint      string
	isAPIKey      bool
}

func normalizeRequestOptions(opts RequestOptions) normalizedRequestOptions {
	apiRegion := opts.APIRegion
	if apiRegion == "" {
		apiRegion = opts.Region
	}
	if apiRegion == "" {
		apiRegion = defaultKiroRegion
	}
	machineID := opts.MachineID
	if machineID == "" {
		machineID = "0000000000000000000000000000000000000000000000000000000000000000"
	}
	kiroVersion := opts.KiroVersion
	if kiroVersion == "" {
		kiroVersion = KiroVersion
	}
	systemVersion := opts.SystemVersion
	if systemVersion == "" {
		systemVersion = defaultKiroSystemVersion
	}
	nodeVersion := opts.NodeVersion
	if nodeVersion == "" {
		nodeVersion = defaultKiroNodeVersion
	}
	agentMode := opts.AgentMode
	if agentMode == "" {
		agentMode = defaultKiroAgentMode
	}
	return normalizedRequestOptions{
		apiRegion:     apiRegion,
		machineID:     machineID,
		profileARN:    opts.ProfileARN,
		kiroVersion:   kiroVersion,
		systemVersion: systemVersion,
		nodeVersion:   nodeVersion,
		agentMode:     agentMode,
		endpoint:      opts.Endpoint,
		isAPIKey:      opts.IsAPIKey,
	}
}

func selectKiroEndpoint(endpoints []Endpoint, name string) []Endpoint {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(endpoints) <= 1 {
		return endpoints
	}
	for _, endpoint := range endpoints {
		if strings.EqualFold(endpoint.Name, trimmed) {
			return []Endpoint{endpoint}
		}
	}
	for _, endpoint := range endpoints {
		if strings.EqualFold(endpoint.Name, "ide") {
			return []Endpoint{endpoint}
		}
	}
	return endpoints
}

func (c *Client) setKiroRsIDEHeaders(req *http.Request, accessToken string, opts normalizedRequestOptions) {
	host := fmt.Sprintf("q.%s.amazonaws.com", opts.apiRegion)
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "close")
	req.Header.Set("x-amzn-codewhisperer-optout", "true")
	req.Header.Set("x-amzn-kiro-agent-mode", opts.agentMode)
	req.Header.Set("X-Amz-User-Agent", fmt.Sprintf("aws-sdk-js/1.0.34 KiroIDE-%s-%s", opts.kiroVersion, opts.machineID))
	req.Header.Set("User-Agent", fmt.Sprintf("aws-sdk-js/1.0.34 ua/2.1 os/%s lang/js md/nodejs#%s api/codewhispererstreaming#1.0.34 m/E KiroIDE-%s-%s", opts.systemVersion, opts.nodeVersion, opts.kiroVersion, opts.machineID))
	req.Header.Set("Amz-Sdk-Request", "attempt=1; max=3")
	req.Header.Set("Amz-Sdk-Invocation-Id", uuid.NewString())
	if accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}
	if opts.isAPIKey {
		req.Header.Set("tokentype", "API_KEY")
	}
}

func defaultUserAgent(machineID string) string {
	if machineID != "" {
		return fmt.Sprintf("aws-sdk-js/1.0.18 ua/2.1 os/linux lang/js md/nodejs#20.16.0 api/codewhispererstreaming#1.0.18 m/E KiroIDE-%s-%s", KiroVersion, machineID)
	}
	return fmt.Sprintf("aws-sdk-js/1.0.18 ua/2.1 os/linux lang/js md/nodejs#20.16.0 api/codewhispererstreaming#1.0.18 m/E KiroIDE-%s", KiroVersion)
}

func defaultAmzUserAgent(machineID string) string {
	if machineID != "" {
		return fmt.Sprintf("aws-sdk-js/1.0.18 KiroIDE %s %s", KiroVersion, machineID)
	}
	return fmt.Sprintf("aws-sdk-js/1.0.18 KiroIDE %s", KiroVersion)
}
