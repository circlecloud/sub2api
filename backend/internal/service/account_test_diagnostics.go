package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/tidwall/gjson"
)

// Diagnostics are opt-in, private to account tests, and independent of the
// gateway's public error policy. Bound diagnostic memory even for media streams.
const accountTestDiagnosticMaxBytes int64 = defaultUpstreamResponseReadMaxBytes

type accountTestDiagnosticsKey struct{}
type accountTestOpenAIBackendAuxiliaryKey struct{}
type accountTestDiagnostics struct {
	mu      sync.Mutex
	limit   int64
	current *accountTestDiagnosticBody
	secrets []string
}

type accountTestDiagnosticBody struct {
	io.ReadCloser
	owner          *accountTestDiagnostics
	status         int
	body           []byte
	truncated      bool
	readFailed     bool
	sse            bool
	preframed      bool
	frame          []byte
	frameTruncated bool
	discardFrame   bool
	lastLineEmpty  bool
	failure        bool
	summary        string
}

func (s *AccountTestService) initAccountTestDiagnostics(c *gin.Context) {
	if c.Request.Context().Value(accountTestDiagnosticsKey{}) != nil {
		return
	}
	d := &accountTestDiagnostics{limit: resolveUpstreamResponseReadLimit(s.cfg)}
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), accountTestDiagnosticsKey{}, d))
}

// Only account-test clients install diagnostics. A reused client must still
// inspect each request's context, rather than retain the installing test's state.
func wrapAccountTestOpenAIBackendDiagnostics(ctx context.Context, client *req.Client, proxyURL string) {
	if ctx == nil || client == nil {
		return
	}
	if d, _ := ctx.Value(accountTestDiagnosticsKey{}).(*accountTestDiagnostics); d == nil {
		return
	}
	transport := client.GetTransport()
	if transport == nil {
		return
	}
	transport.WrapRoundTripFunc(func(rt http.RoundTripper) req.HttpRoundTripFunc {
		return func(request *http.Request) (*http.Response, error) {
			if request == nil {
				return rt.RoundTrip(request)
			}
			if d, _ := request.Context().Value(accountTestDiagnosticsKey{}).(*accountTestDiagnostics); d == nil {
				return rt.RoundTrip(request)
			}
			rememberAccountTestDiagnosticProxy(request, proxyURL)
			observation := request
			if isAccountTestOpenAIBackendAuxiliaryRequest(request) {
				observation = request.WithContext(context.WithValue(request.Context(), accountTestOpenAIBackendAuxiliaryKey{}, true))
			}
			return observeAccountTestDiagnostics(observation, func() (*http.Response, error) {
				// The marker affects diagnostics only; preserve the transport's input.
				return rt.RoundTrip(request)
			})
		}
	})
}

func isAccountTestOpenAIBackendAuxiliaryRequest(request *http.Request) bool {
	if request == nil || request.URL == nil {
		return false
	}
	for _, endpoint := range []string{
		openAIChatGPTStartURL,
		openAIChatGPTChatRequirementsURL,
		openAIChatGPTConversationInitRequestURL(),
		openAIChatGPTConversationPrepareURL,
	} {
		target, err := url.Parse(endpoint)
		if err == nil && request.URL.Scheme == target.Scheme && request.URL.Host == target.Host && request.URL.EscapedPath() == target.EscapedPath() {
			return true
		}
	}
	return false
}

func accountTestOpenAIImageErrorMessage(c *gin.Context, err error) string {
	if err == nil {
		return ""
	}
	var failover *UpstreamFailoverError
	if errors.As(err, &failover) && failover != nil {
		if failover.Origin == GatewayFailureOriginLocal && c != nil && c.Request != nil {
			if d, _ := c.Request.Context().Value(accountTestDiagnosticsKey{}).(*accountTestDiagnostics); d != nil {
				d.mu.Lock()
				d.current = nil
				d.mu.Unlock()
			}
		}
		if strings.TrimSpace(failover.ClientMessage) != "" {
			return failover.ClientMessage
		}
	}
	return err.Error()
}

func rememberAccountTestDiagnosticProxy(req *http.Request, proxy string) {
	if req == nil {
		return
	}
	d, _ := req.Context().Value(accountTestDiagnosticsKey{}).(*accountTestDiagnostics)
	if d == nil || proxy == "" {
		return
	}
	if parsed, err := url.Parse(proxy); err == nil && parsed.User != nil {
		password, _ := parsed.User.Password()
		d.mu.Lock()
		d.secrets = append(d.secrets, parsed.User.String(), parsed.User.Username(), password)
		d.mu.Unlock()
	}
}

// Read HTTP errors and SSE frames within the configured safety limit, then
// replay every byte to the existing consumer. Public gateway contexts opt out;
// status handling, retries and account health keep their original inputs.
func observeAccountTestDiagnostics(req *http.Request, send func() (*http.Response, error)) (*http.Response, error) {
	if req == nil {
		return send()
	}
	d, _ := req.Context().Value(accountTestDiagnosticsKey{}).(*accountTestDiagnostics)
	if d == nil {
		return send()
	}
	d.mu.Lock()
	for key, values := range req.Header {
		lower := strings.ToLower(key)
		// Backend identity headers can be echoed as unlabelled text or vendor fields.
		backendIdentity := lower == "oai-session-id" || lower == "oai-device-id" || lower == "chatgpt-account-id"
		if backendIdentity || lower == "authorization" || lower == "proxy-authorization" || strings.Contains(lower, "cookie") || strings.Contains(lower, "token") || strings.Contains(lower, "api-key") || strings.Contains(lower, "api_key") || strings.Contains(lower, "apikey") || strings.Contains(lower, "state") {
			for _, value := range values {
				d.secrets = append(d.secrets, value)
				if lower == "authorization" || lower == "proxy-authorization" {
					if _, value, ok := strings.Cut(value, " "); ok {
						d.secrets = append(d.secrets, value)
					}
				}
			}
		}
	}
	for _, cookie := range req.Cookies() {
		d.secrets = append(d.secrets, cookie.Value)
	}
	if req.URL != nil {
		for key, values := range req.URL.Query() {
			if strings.Contains(strings.ToLower(key), "key") || strings.Contains(strings.ToLower(key), "token") {
				d.secrets = append(d.secrets, values...)
			}
		}
	}
	previous := d.current
	d.mu.Unlock()
	resp, err := send()
	if auxiliary, _ := req.Context().Value(accountTestOpenAIBackendAuxiliaryKey{}).(bool); auxiliary && err == nil && resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// Successful backend setup is not the image request's error response.
		// Request credentials were remembered above, without reading its body.
		return resp, err
	}
	// A wrapped transport may already have recorded this exact response.
	if resp != nil {
		observed := resp.Body
		for observed != nil {
			switch body := observed.(type) {
			case *accountTestDiagnosticBody:
				return resp, err
			case *accountTestAuditBody:
				observed = body.ReadCloser
			case *openAIRequestContextReadCloser:
				observed = body.ReadCloser
			default:
				observed = nil
			}
		}
	}
	b := &accountTestDiagnosticBody{owner: d}
	if resp != nil {
		b.status = resp.StatusCode
		contentType := resp.Header.Get("Content-Type")
		b.sse = contentType == "" || strings.Contains(contentType, "text/event-stream") || strings.Contains(req.Header.Get("Accept"), "text/event-stream")
	}
	d.mu.Lock()
	// Keep a nested HTTP observation made during this send if the wrapper returns only an error.
	if resp == nil && d.current != nil && d.current != previous {
		d.mu.Unlock()
		return resp, err
	}
	if req.Method == http.MethodPost || resp == nil || err != nil || b.status < 200 || b.status >= 300 || d.current == nil {
		d.current = b
	}
	d.mu.Unlock()
	if resp == nil || resp.Body == nil || resp.StatusCode == http.StatusSwitchingProtocols {
		// An upgraded connection is not an HTTP response body to pre-read.
		return resp, err
	}
	b.ReadCloser = resp.Body
	if b.status < 200 || b.status >= 300 {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, d.limit+1))
		d.mu.Lock()
		b.body = append([]byte(nil), raw[:min(int64(len(raw)), d.limit)]...)
		b.truncated = int64(len(raw)) > d.limit || readErr != nil
		b.readFailed = readErr != nil
		b.failure = true
		d.mu.Unlock()
		rest := io.Reader(resp.Body)
		if readErr != nil {
			rest = io.MultiReader(&accountTestDiagnosticReadError{err: readErr}, rest)
		}
		b.ReadCloser = &accountTestDiagnosticReplay{Reader: io.MultiReader(bytes.NewReader(raw), rest), Closer: resp.Body}
	} else if b.sse {
		// Observe the complete bounded frame before the existing protocol parser
		// can reject a long line at its own smaller scanner limit.
		b.preframed = true
		b.ReadCloser = &accountTestErrorBody{ReadCloser: resp.Body, limit: d.limit, onFrame: b.captureFrame}
	}
	resp.Body = b
	return resp, err
}

type accountTestDiagnosticReplay struct {
	io.Reader
	io.Closer
}
type accountTestDiagnosticReadError struct{ err error }

func (r *accountTestDiagnosticReadError) Read([]byte) (int, error) {
	err := r.err
	r.err = io.EOF
	return 0, err
}

func (b *accountTestDiagnosticBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	d := b.owner
	d.mu.Lock()
	defer d.mu.Unlock()
	if b.failure || b.preframed {
		return n, err
	}
	data := p[:n]
	if !b.sse && len(b.body) < 16 {
		prefix := append(append([]byte(nil), b.body...), data...)
		if bytes.HasPrefix(bytes.TrimSpace(prefix), []byte("data:")) || bytes.HasPrefix(bytes.TrimSpace(prefix), []byte("event:")) {
			b.sse = true
			data = prefix
			b.body = nil
		}
	}
	if !b.sse {
		remaining := d.limit - int64(len(b.body))
		if remaining < 0 {
			remaining = 0
		}
		b.body = append(b.body, p[:min(int64(n), remaining)]...)
		b.readFailed = b.readFailed || (err != nil && err != io.EOF)
		b.truncated = b.truncated || int64(n) > remaining || b.readFailed
		if b.readFailed || b.truncated {
			d.current = b
		}
		if err != nil {
			_, reason := accountTestResponseTerminal(b.body)
			status := gjson.GetBytes(b.body, "status").String()
			if b.readFailed || b.truncated || reason != "" || status == "failed" || status == "error" || status == "canceled" || status == "cancelled" {
				d.current = b
			}
		}
		return n, err
	}
	for _, ch := range data {
		if int64(len(b.frame)) < d.limit {
			b.frame = append(b.frame, ch)
		} else {
			b.frameTruncated = true
		}
		if ch == '\n' {
			if b.lastLineEmpty {
				b.finishFrame()
			}
			b.lastLineEmpty = true
		} else if ch != '\r' {
			b.lastLineEmpty = false
		}
	}
	if err != nil {
		b.finishFrame()
	}
	return n, err
}

func (b *accountTestDiagnosticBody) captureFrame(raw []byte, truncated bool, readErr error) {
	d := b.owner
	d.mu.Lock()
	defer d.mu.Unlock()
	if b.failure {
		return
	}
	b.readFailed = b.readFailed || (readErr != nil && readErr != io.EOF)
	if truncated || b.readFailed {
		b.truncated = true
		d.current = b
	}
	if b.discardFrame {
		if bytes.HasSuffix(raw, []byte("\n\n")) || bytes.HasSuffix(raw, []byte("\r\n\r\n")) || len(bytes.TrimSpace(raw)) == 0 {
			b.discardFrame = false
		}
		return
	}
	trimmed := bytes.TrimSpace(raw)
	isSSE := bytes.HasPrefix(trimmed, []byte("data:")) || bytes.HasPrefix(trimmed, []byte("event:")) || bytes.HasPrefix(trimmed, []byte(":")) || bytes.HasPrefix(trimmed, []byte("id:")) || bytes.HasPrefix(trimmed, []byte("retry:"))
	if !b.sse || (!isSSE && len(trimmed) > 0) {
		b.sse = false
		remaining := d.limit - int64(len(b.body))
		if remaining < 0 {
			remaining = 0
		}
		b.body = append(b.body, raw[:min(int64(len(raw)), remaining)]...)
		b.truncated = b.truncated || truncated || int64(len(raw)) > remaining || b.readFailed
		_, reason := accountTestResponseTerminal(b.body)
		status := gjson.GetBytes(b.body, "status").String()
		if b.readFailed || b.truncated || reason != "" || status == "failed" || status == "error" || status == "canceled" || status == "cancelled" {
			d.current = b
		}
		return
	}
	b.frame = raw[:min(int64(len(raw)), d.limit)]
	b.frameTruncated = truncated || b.readFailed
	if truncated || b.readFailed {
		b.truncated = true
	}
	b.finishFrame()
	if truncated && !b.failure && !bytes.HasSuffix(raw, []byte("\n\n")) && !bytes.HasSuffix(raw, []byte("\r\n\r\n")) {
		b.discardFrame = true
	}
}

func (b *accountTestDiagnosticBody) finishFrame() {
	if len(b.frame) == 0 {
		return
	}
	var parser accountTestSSEFrameParser
	var frame openAICompatSSEFrame
	for _, line := range strings.Split(string(b.frame), "\n") {
		if next, ready := parser.AddLine(strings.TrimSuffix(line, "\r")); ready {
			frame = next
		}
	}
	if frame.Data == "" {
		if next, ready := parser.Finish(); ready {
			frame = next
		}
	}
	payload := []byte(openAICompatPayloadWithEventType(frame.Data, frame.EventType))
	_, reason := accountTestResponseTerminal(payload)
	failed := reason != "" || frame.EventType == "error" || gjson.GetBytes(payload, "error").Exists() || gjson.GetBytes(payload, "type").String() == "error"
	if failed && !b.failure {
		b.body = append([]byte(nil), b.frame...)
		b.truncated = b.frameTruncated
		b.failure = true
		valid := gjson.ValidBytes(payload)
		if !valid && !bytes.HasSuffix(b.frame, []byte("\n\n")) && !bytes.HasSuffix(b.frame, []byte("\r\n\r\n")) {
			b.truncated, b.readFailed = true, true
		}
		if valid {
			code := firstValidTrimmedGJSONString(payload, "response.error.code", "error.code", "code")
			message := firstValidTrimmedGJSONString(payload, "response.error.message", "error.message", "message")
			b.summary = message
			if code != "" {
				b.summary = code
				if message != "" {
					b.summary += ": " + message
				}
			}
		}
		b.owner.current = b
	}
	// Successful image/base64 frames are never accumulated or emitted as errors.
	b.frame = nil
	b.frameTruncated = false
}

// Preserve formatting and custom fields. Redact credential values, not entire
// JSON lines or arbitrary error objects; the log redactor has a different job.
var accountTestDiagnosticCredential = regexp.MustCompile(`(?i)("(?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|api[_-]?key|access[_-]?token|refresh[_-]?token|password|passwd|pwd|token|ticket|x-codex-turn-state|turn[_-]?state|session[_-]?id)"\s*:\s*)"(?:[^"\\]|\\.)*"`)
var accountTestDiagnosticHeader = regexp.MustCompile(`(?im)^((?:authorization|proxy-authorization|cookie|set-cookie|x-api-key)\s*:\s*)[^\r\n]*`)
var accountTestDiagnosticBearer = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9_+/=.-]+`)
var accountTestDiagnosticAssignment = regexp.MustCompile(`(?im)\b((?:api[_-]?key|access[_-]?token|refresh[_-]?token|password|passwd|pwd|token|ticket|x-codex-turn-state)\s*=\s*)(?:\\"(?:[^"\\\r\n]|\\[^"\\\r\n]|\\{2}[^"\\\r\n]|\\{3}"|\\{4})*(?:\\"|\\{0,3}$)|"(?:[^"\\\r\n]|\\[^\r\n])*(?:"|\\?$)|'(?:[^'\\\r\n]|\\[^\r\n])*(?:'|\\?$)|[^\s&;,<>"']+)`)
var accountTestDiagnosticJSONString = regexp.MustCompile(`"(?:[^"\\\r\n]|\\.)*"`)
var accountTestDiagnosticPartialJSONString = regexp.MustCompile(`"(?:[^"\\\r\n]|\\.)*\\?$`)
var accountTestDiagnosticPartialCredential = regexp.MustCompile(`(?i)("(?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|api[_-]?key|access[_-]?token|refresh[_-]?token|password|passwd|pwd|token|ticket|x-codex-turn-state|turn[_-]?state|session[_-]?id)"\s*:\s*)"[^"\r\n]*$`)

func redactAccountTestDiagnosticPartial(message string, secrets []string) string {
	longest := 0
	for _, secret := range accountTestDiagnosticSecretVariants(secrets) {
		for n := min(len(secret), len(message)); n > longest; n-- {
			if strings.HasSuffix(message, secret[:n]) {
				longest = n
				break
			}
		}
	}
	if longest > 0 {
		return message[:len(message)-longest] + "[REDACTED]"
	}
	return message
}

func accountTestDiagnosticSecretVariants(secrets []string) []string {
	variants := append([]string(nil), secrets...)
	for _, secret := range secrets {
		encoded, _ := json.Marshal(secret)
		escaped := string(encoded[1 : len(encoded)-1])
		if escaped != secret {
			variants = append(variants, escaped)
		}
		if strings.Contains(escaped, "/") {
			variants = append(variants, strings.ReplaceAll(escaped, "/", `\/`))
		}
	}
	return variants
}

// JSON messages encode assignment quotes and backslashes. Redact their decoded
// string contents, then re-encode only changed strings so sibling fields and
// their types retain the original representation.
func redactAccountTestDiagnosticAssignmentString(raw string, partial bool) string {
	if !strings.Contains(raw, "=") {
		return raw
	}
	// An unfinished JSON escape has at most five trailing bytes. Keep partial
	// strings unterminated after redaction; response completeness is unchanged.
	for trim := 0; trim <= min(5, len(raw)-1); trim++ {
		candidate := raw[:len(raw)-trim]
		if partial {
			candidate += `"`
		}
		var value string
		if err := json.Unmarshal([]byte(candidate), &value); err != nil {
			if !partial {
				return raw
			}
			continue
		}
		redacted := accountTestDiagnosticAssignment.ReplaceAllString(value, `${1}[REDACTED]`)
		if redacted == value {
			return raw
		}
		encoded, _ := json.Marshal(redacted)
		if partial {
			encoded = encoded[:len(encoded)-1]
		}
		return string(encoded)
	}
	return raw
}

func redactAccountTestDiagnosticAssignments(message string) string {
	isJSONValue := func(start int) bool {
		prefix := strings.TrimRight(message[:start], " \t\r\n")
		return prefix == "" || strings.HasSuffix(prefix, ":") || strings.HasSuffix(prefix, "[") || strings.HasSuffix(prefix, ",")
	}
	// Process JSON string values separately: an encoded newline must not make
	// the next diagnostic field part of an unquoted assignment's value.
	var output strings.Builder
	cursor := 0
	for _, span := range accountTestDiagnosticJSONString.FindAllStringIndex(message, -1) {
		if !isJSONValue(span[0]) {
			continue
		}
		output.WriteString(accountTestDiagnosticAssignment.ReplaceAllString(message[cursor:span[0]], `${1}[REDACTED]`))
		output.WriteString(redactAccountTestDiagnosticAssignmentString(message[span[0]:span[1]], false))
		cursor = span[1]
	}
	if tail := accountTestDiagnosticPartialJSONString.FindStringIndex(message[cursor:]); tail != nil && isJSONValue(cursor+tail[0]) {
		start := cursor + tail[0]
		output.WriteString(accountTestDiagnosticAssignment.ReplaceAllString(message[cursor:start], `${1}[REDACTED]`))
		output.WriteString(redactAccountTestDiagnosticAssignmentString(message[start:], true))
		cursor = len(message)
	}
	output.WriteString(accountTestDiagnosticAssignment.ReplaceAllString(message[cursor:], `${1}[REDACTED]`))
	return output.String()
}

func redactAccountTestDiagnostic(message string, secrets []string) string {
	secrets = accountTestDiagnosticSecretVariants(secrets)
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, secret := range secrets {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "[REDACTED]")
		}
	}
	message = accountTestDiagnosticCredential.ReplaceAllString(message, `${1}"[REDACTED]"`)
	message = accountTestDiagnosticPartialCredential.ReplaceAllString(message, `${1}"[REDACTED]`)
	message = accountTestDiagnosticBearer.ReplaceAllString(message, `${1} [REDACTED]`)
	message = redactAccountTestDiagnosticAssignments(message)
	message = accountTestProxyUserinfo.ReplaceAllString(message, `${1}[REDACTED]@`)
	return accountTestDiagnosticHeader.ReplaceAllString(message, `${1}[REDACTED]`)
}

func readAccountTestResponseBody(c *gin.Context, reader io.Reader) ([]byte, error) {
	limit := accountTestDiagnosticMaxBytes
	if d, _ := c.Request.Context().Value(accountTestDiagnosticsKey{}).(*accountTestDiagnostics); d != nil {
		limit = d.limit
	}
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if int64(len(body)) > limit {
		return body[:limit], ErrUpstreamResponseBodyTooLarge
	}
	return body, err
}

func withAccountTestDiagnostics(c *gin.Context, event TestEvent) TestEvent {
	if c.Request == nil || (event.Type != "error" && !(event.Type == "test_complete" && !event.Success)) {
		return event
	}
	var secrets []string
	if known, ok := c.Get(accountTestSecretsKey); ok {
		secrets = append(secrets, known.([]string)...)
	}
	if d, _ := c.Request.Context().Value(accountTestDiagnosticsKey{}).(*accountTestDiagnostics); d != nil {
		d.mu.Lock()
		secrets = append(secrets, d.secrets...)
		if b := d.current; b != nil {
			received := b.status > 0
			event.UpstreamResponseReceived = &received
			event.UpstreamStatusCode = b.status
			if b.sse && !b.failure && len(b.frame) > 0 {
				// The consumer stopped before this frame's delimiter or EOF.
				b.frameTruncated = true
				b.readFailed = true
				b.finishFrame()
			}
			if b.sse && b.failure && !b.truncated && b.summary != "" && strings.HasPrefix(event.Error, "Stream read error:") {
				event.Error = b.summary
			}
			if b.truncated {
				event.ErrorResponseBodyTruncated = true
				event.ErrorResponseBodyLimit = d.limit
				if b.readFailed && int64(len(b.body)) < d.limit {
					event.ErrorResponseBodyLimit = 0
				}
			}
			if b.status > 0 && (!b.sse || b.failure) {
				body := string(b.body)
				event.ErrorResponseBody = &body
				event.ErrorResponseBodyTruncated = b.truncated
				event.ErrorResponseBodyLimit = d.limit
				if b.readFailed && int64(len(b.body)) < d.limit {
					event.ErrorResponseBodyLimit = 0
				}
			}
		}
		d.mu.Unlock()
	}
	if event.ErrorResponseBodyTruncated {
		event.Error = redactAccountTestDiagnosticPartial(event.Error, secrets)
		event.Text = redactAccountTestDiagnosticPartial(event.Text, secrets)
	}
	event.Error = redactAccountTestDiagnostic(event.Error, append([]string(nil), secrets...))
	event.Text = redactAccountTestDiagnostic(event.Text, append([]string(nil), secrets...))
	if event.ErrorResponseBody != nil {
		raw := *event.ErrorResponseBody
		if event.ErrorResponseBodyTruncated {
			raw = redactAccountTestDiagnosticPartial(raw, secrets)
		}
		body := redactAccountTestDiagnostic(raw, secrets)
		event.ErrorResponseBody = &body
	}
	return event
}
