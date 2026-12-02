package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/imroc/req/v3"
)

const openAIWebSandboxOrigin = "https://chatgpt.com"

// Reasons are fixed strings: upstream bodies, signed URLs and private sandbox
// names must not become task errors or logs.
type openAIWebSandboxError struct {
	Reason     string
	StatusCode int
}

func (e *openAIWebSandboxError) Error() string { return "sandbox delivery: " + e.Reason }

// Preserve existing upstream-status handling without retaining the response
// body, request URL or signed redirect location in the error chain.
func (e *openAIWebSandboxError) Unwrap() error {
	if e.Reason == "download_timeout" {
		return context.DeadlineExceeded
	}
	if e.StatusCode <= 0 {
		return nil
	}
	return &openAIImageStatusError{Origin: GatewayFailureOriginUpstream, StatusCode: e.StatusCode, Message: "sandbox download request failed", Phase: "download"}
}

func openAIWebSandboxFailure(reason string) error {
	return &openAIWebSandboxError{Reason: reason}
}

type openAIWebSandboxLimits struct {
	DownloadBytes int64
	Entries       int
	EntryBytes    int64
	ExpandedBytes int64
	Images        int
	Pixels        int64
	TotalPixels   int64
}

func defaultOpenAIWebSandboxLimits() openAIWebSandboxLimits {
	return openAIWebSandboxLimits{DownloadBytes: 64 << 20, Entries: 128, EntryBytes: 32 << 20, ExpandedBytes: 128 << 20, Images: 64, Pixels: 40_000_000, TotalPixels: 160_000_000}
}

// One budget is shared by URL resolution, all downloads and all archives in an
// attempt. Creating a downloader does not create or extend an execution context.
type openAIWebSandboxBudget struct {
	ctx        context.Context
	Limits     openAIWebSandboxLimits
	Downloaded int64
	Expanded   int64
	Entries    int
	Images     int
	Pixels     int64
}

func newOpenAIWebSandboxBudget(ctx context.Context) *openAIWebSandboxBudget {
	if ctx == nil {
		ctx = context.Background()
	}
	return &openAIWebSandboxBudget{ctx: ctx, Limits: defaultOpenAIWebSandboxLimits()}
}

func (b *openAIWebSandboxBudget) check() error {
	if b == nil || b.ctx == nil {
		return openAIWebSandboxFailure("invalid_budget")
	}
	return b.ctx.Err()
}

type openAIWebSandboxDownloader struct {
	budget         *openAIWebSandboxBudget
	origin         string
	headers        http.Header
	accountHTTP    *http.Client
	publicHTTP     *http.Client
	validateTarget func(context.Context, *url.URL) error
}

// The factory is replaceable only by local fixture tests. Production always
// starts from the fixed ChatGPT origin and the explicit HTTPS host allowlist.
var openAIWebSandboxDownloaderFactory = newOpenAIWebSandboxDownloader
var openAIWebSandboxPublicHTTPClientFactory = func(ctx context.Context) *http.Client {
	return newOpenAIChatImageRemoteHTTPClient(resolveOpenAIChatImageRemoteHTTPTimeout(ctx))
}
var openAIWebSandboxTargetValidator = validateOpenAIChatImageRemoteURLTarget

func newOpenAIWebSandboxDownloader(client *req.Client, headers http.Header, budget *openAIWebSandboxBudget) *openAIWebSandboxDownloader {
	accountHTTP := newOpenAIChatImageRemoteHTTPClient(resolveOpenAIChatImageRemoteHTTPTimeout(budget.ctx))
	if client != nil {
		*accountHTTP = *client.GetClient()
		transport := client.GetTransport().Clone()
		originalDial := transport.DialContext
		if originalDial == nil {
			originalDial = (&net.Dialer{}).DialContext
		}
		// An operator-configured proxy may itself be local. Its exact endpoint
		// is not a response-selected SSRF target; direct destination dials are
		// still resolved and pinned by the safe dialer.
		proxyAddress := ""
		if transport.Proxy != nil {
			probe, _ := http.NewRequestWithContext(budget.ctx, http.MethodGet, openAIWebSandboxOrigin, nil)
			if proxyURL, err := transport.Proxy(probe); err == nil && proxyURL != nil {
				port := proxyURL.Port()
				if port == "" {
					port = "80"
					if proxyURL.Scheme == "https" {
						port = "443"
					}
					if strings.HasPrefix(proxyURL.Scheme, "socks") {
						port = "1080"
					}
				}
				proxyAddress = net.JoinHostPort(proxyURL.Hostname(), port)
			}
		}
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			if proxyAddress != "" && address == proxyAddress {
				return originalDial(ctx, network, address)
			}
			return openAIChatImageSafeDialContext(ctx, network, address)
		}
		accountHTTP.Transport = transport
	}
	accountHTTP.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// This client has neither the account's default headers nor its cookie jar,
	// even when a redirect moves back and forth between the two allowed origins.
	publicHTTP := openAIWebSandboxPublicHTTPClientFactory(budget.ctx)
	return &openAIWebSandboxDownloader{budget: budget, origin: openAIWebSandboxOrigin, headers: cloneHTTPHeader(headers), accountHTTP: accountHTTP, publicHTTP: publicHTTP, validateTarget: openAIWebSandboxTargetValidator}
}

func (d *openAIWebSandboxDownloader) close() {
	if d == nil {
		return
	}
	if d.accountHTTP != nil {
		d.accountHTTP.CloseIdleConnections()
	}
	if d.publicHTTP != nil {
		d.publicHTTP.CloseIdleConnections()
	}
}

func validateOpenAIWebSandboxDownloadURLForOrigin(raw, origin string) (*url.URL, bool, error) {
	return validateOpenAIWebSandboxURLForOrigin(raw, origin, false)
}

func validateOpenAIWebSandboxURLForOrigin(raw, origin string, metadata bool) (*url.URL, bool, error) {
	if raw == "" || len(raw) > 16<<10 || strings.IndexFunc(raw, unicode.IsControl) >= 0 || strings.ContainsAny(raw, "\\#") {
		return nil, false, openAIWebSandboxFailure("unsafe_url")
	}
	u, err := url.Parse(raw)
	base, baseErr := url.Parse(origin)
	if err != nil || baseErr != nil || u.User != nil || u.Fragment != "" || u.Opaque != "" || u.Host == "" || u.Hostname() == "" {
		return nil, false, openAIWebSandboxFailure("unsafe_url")
	}
	samePort := u.Port() == base.Port() || u.Scheme == "https" && (u.Port() == "" || u.Port() == "443") && (base.Port() == "" || base.Port() == "443")
	sameOrigin := strings.EqualFold(u.Hostname(), base.Hostname()) && u.Scheme == base.Scheme && samePort
	// Only a fixture may supply a different origin. Production never derives
	// this value from an upstream response or runtime configuration.
	if !sameOrigin && (u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "files.oaiusercontent.com") || u.Port() != "" && u.Port() != "443") {
		return nil, false, openAIWebSandboxFailure("unsafe_url")
	}
	decoded := u.Path
	if decoded == "" || strings.ContainsAny(decoded, "\\?#") || strings.IndexFunc(decoded, unicode.IsControl) >= 0 {
		return nil, false, openAIWebSandboxFailure("unsafe_url")
	}
	if again, err := url.PathUnescape(decoded); err != nil || again != decoded {
		return nil, false, openAIWebSandboxFailure("unsafe_url")
	}
	for _, segment := range strings.Split(strings.TrimPrefix(decoded, "/"), "/") {
		if segment == "." || segment == ".." || segment == "" {
			return nil, false, openAIWebSandboxFailure("unsafe_url")
		}
	}
	if sameOrigin && !openAIWebSandboxAllowedAccountPath(decoded, metadata) {
		return nil, false, openAIWebSandboxFailure("unsafe_url")
	}
	return u, sameOrigin, nil
}

func openAIWebSandboxAllowedAccountPath(p string, metadata bool) bool {
	if p == "/backend-api/estuary/content" {
		return true
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(parts) == 4 && parts[0] == "backend-api" && parts[1] == "files" && openAIWebSandboxValidID(parts[2]) && parts[3] == "download" {
		return true
	}
	if metadata && len(parts) == 3 && parts[0] == "backend-api" && parts[1] == "conversation" && openAIWebSandboxValidID(parts[2]) {
		return true
	}
	if len(parts) >= 5 && parts[0] == "backend-api" && parts[1] == "conversation" && openAIWebSandboxValidID(parts[2]) {
		if metadata && len(parts) == 5 && parts[3] == "interpreter" && parts[4] == "download" {
			return true
		}
		return len(parts) == 6 && parts[3] == "attachment" && openAIWebSandboxValidID(parts[4]) && parts[5] == "download"
	}
	return false
}

func (d *openAIWebSandboxDownloader) get(raw string, limit int64, download, redirects bool) ([]byte, error) {
	for hop := 0; hop <= 5; hop++ {
		if err := d.budget.check(); err != nil {
			return nil, err
		}
		target, sameOrigin, err := validateOpenAIWebSandboxURLForOrigin(raw, d.origin, !download)
		if err != nil {
			return nil, err
		}
		if d.validateTarget == nil || d.validateTarget(d.budget.ctx, target) != nil {
			if err := d.budget.check(); err != nil {
				return nil, err
			}
			return nil, openAIWebSandboxFailure("unsafe_url")
		}
		request, err := http.NewRequestWithContext(d.budget.ctx, http.MethodGet, target.String(), nil)
		if err != nil {
			return nil, openAIWebSandboxFailure("unsafe_url")
		}
		httpClient := d.publicHTTP
		if sameOrigin {
			httpClient = d.accountHTTP
			request.Header = cloneOpenAIBackendAPITargetHeaders(d.headers, target.String())
			request.Header.Del("Content-Type")
		} else {
			request.Header.Set("User-Agent", openAIImageBackendUserAgent)
		}
		request.Header.Set("Accept", "application/octet-stream")
		resp, err := httpClient.Do(request)
		if err != nil {
			if err := d.budget.check(); err != nil {
				return nil, err
			}
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				return nil, openAIWebSandboxFailure("download_timeout")
			}
			return nil, openAIWebSandboxFailure("download_request_failed")
		}
		if resp.StatusCode == 301 || resp.StatusCode == 302 || resp.StatusCode == 303 || resp.StatusCode == 307 || resp.StatusCode == 308 {
			location := resp.Header.Get("Location")
			_ = resp.Body.Close()
			if !redirects {
				return nil, openAIWebSandboxFailure("invalid_redirect")
			}
			if hop == 5 {
				return nil, openAIWebSandboxFailure("redirect_limit")
			}
			next, err := url.Parse(location)
			if err != nil || location == "" {
				return nil, openAIWebSandboxFailure("invalid_redirect")
			}
			// ResolveReference cleans dot segments. Reject them before joining,
			// so traversal cannot disappear before the per-hop URL validation.
			for _, segment := range strings.Split(next.Path, "/") {
				if segment == "." || segment == ".." {
					return nil, openAIWebSandboxFailure("unsafe_url")
				}
			}
			raw = target.ResolveReference(next).String()
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_ = resp.Body.Close()
			return nil, &openAIWebSandboxError{Reason: "download_request_failed", StatusCode: resp.StatusCode}
		}
		if download {
			limit = min(limit, d.budget.Limits.DownloadBytes-d.budget.Downloaded)
		}
		if limit <= 0 || resp.ContentLength > limit {
			_ = resp.Body.Close()
			return nil, openAIWebSandboxFailure("download_limit")
		}
		body, readErr := readOpenAIWebSandboxBounded(d.budget, resp.Body, limit, download)
		_ = resp.Body.Close()
		return body, readErr
	}
	return nil, openAIWebSandboxFailure("redirect_limit")
}

func readOpenAIWebSandboxBounded(budget *openAIWebSandboxBudget, reader io.Reader, limit int64, download bool) ([]byte, error) {
	var result []byte
	buffer := make([]byte, 32<<10)
	for {
		if err := budget.check(); err != nil {
			return nil, err
		}
		count, err := reader.Read(buffer[:min(int64(len(buffer)), limit-int64(len(result))+1)])
		if count > 0 {
			if download {
				budget.Downloaded += int64(count)
			}
			if int64(len(result))+int64(count) > limit || download && budget.Downloaded > budget.Limits.DownloadBytes {
				return nil, openAIWebSandboxFailure("download_limit")
			}
			result = append(result, buffer[:count]...)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			if ctxErr := budget.check(); ctxErr != nil {
				return nil, ctxErr
			}
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				return nil, openAIWebSandboxFailure("download_timeout")
			}
			return nil, openAIWebSandboxFailure("download_read_failed")
		}
		if count == 0 {
			return nil, openAIWebSandboxFailure("download_read_failed")
		}
	}
	if err := budget.check(); err != nil {
		return nil, err
	}
	return result, nil
}

func (d *openAIWebSandboxDownloader) resolve(reference openAIWebSandboxReference) (string, error) {
	canonical, ok := normalizeOpenAIWebSandboxPath(reference.Path)
	if !ok || canonical != reference.Path || !openAIWebSandboxValidID(reference.ConversationID) || !openAIWebSandboxValidID(reference.MessageID) {
		return "", openAIWebSandboxFailure("invalid_reference")
	}
	target := d.origin + "/backend-api/conversation/" + url.PathEscape(reference.ConversationID) + "/interpreter/download"
	query := url.Values{"download_intent": {"true"}, "message_id": {reference.MessageID}, "sandbox_path": {reference.Path}}
	return d.resolveURL(target + "?" + query.Encode())
}

func (d *openAIWebSandboxDownloader) resolveLegacy(conversationID, pointer string) (string, error) {
	var target string
	switch {
	case strings.HasPrefix(pointer, "file-service://"):
		id := strings.TrimPrefix(pointer, "file-service://")
		if !openAIWebSandboxValidID(id) {
			return "", openAIWebSandboxFailure("invalid_reference")
		}
		target = d.origin + "/backend-api/files/" + url.PathEscape(id) + "/download"
	case strings.HasPrefix(pointer, "sediment://"):
		id := strings.TrimPrefix(pointer, "sediment://")
		if !openAIWebSandboxValidID(id) || !openAIWebSandboxValidID(conversationID) {
			return "", openAIWebSandboxFailure("invalid_reference")
		}
		target = d.origin + "/backend-api/conversation/" + url.PathEscape(conversationID) + "/attachment/" + url.PathEscape(id) + "/download"
	default:
		return "", openAIWebSandboxFailure("invalid_reference")
	}
	return d.resolveURL(target)
}

func (d *openAIWebSandboxDownloader) resolveURL(target string) (string, error) {
	body, err := d.get(target, 64<<10, false, false)
	if err != nil {
		return "", err
	}
	var result struct {
		DownloadURL string `json:"download_url"`
	}
	if json.Unmarshal(body, &result) != nil || result.DownloadURL == "" {
		return "", openAIWebSandboxFailure("invalid_response")
	}
	if _, _, err := validateOpenAIWebSandboxDownloadURLForOrigin(result.DownloadURL, d.origin); err != nil {
		return "", err
	}
	return result.DownloadURL, nil
}

// ConversationDetail performs one bounded same-account read. Polling policy and
// requested-turn/branch extraction remain with the generation executor.
func (d *openAIWebSandboxDownloader) ConversationDetail(conversationID string) ([]byte, error) {
	if !openAIWebSandboxValidID(conversationID) {
		return nil, openAIWebSandboxFailure("invalid_reference")
	}
	return d.get(d.origin+"/backend-api/conversation/"+url.PathEscape(conversationID), openAIEditableFileConversationDetailMaxBytes, false, false)
}

func (d *openAIWebSandboxDownloader) Download(reference openAIWebSandboxReference, maxBytes int64) ([]byte, error) {
	downloadURL, err := d.resolve(reference)
	if err != nil {
		return nil, err
	}
	return d.get(downloadURL, maxBytes, true, true)
}
