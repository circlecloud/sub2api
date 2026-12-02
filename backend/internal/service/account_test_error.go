package service

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
	"github.com/gin-gonic/gin"
)

const accountTestLogLimit = 2048
const accountTestLastErrorKey = "account_test_last_error"
const accountTestSecretsKey = "account_test_error_secrets"

var accountTestSafeErrors = map[string]string{
	"missing_terminal":        "Stream ended before response.completed",
	"response_error":          "Upstream response failed",
	"response_incomplete":     "Upstream response incomplete",
	"cancelled":               "Account test cancelled",
	"invalid_response":        "Invalid upstream response frame",
	"stream_read_error":       "Unable to read upstream response stream",
	"downstream_write_failed": "Unable to deliver account test stream",
	"model_blocked":           "Upstream response blocked by model policy",
	"request_failed":          "Account test request failed",
	"upstream_http_error":     "Upstream returned an unsuccessful HTTP status",
	"configuration_error":     "Account test configuration unavailable",
	"test_failed":             "Account test failed",
}

func safeAccountTestError(message string) (string, string) {
	message = strings.TrimPrefix(message, "Failed to prepare account test: ")
	for code, safe := range accountTestSafeErrors {
		if message == code || message == safe {
			return code, safe
		}
	}
	code := "test_failed"
	switch {
	case strings.HasPrefix(message, "Stream read error:"):
		code = "stream_read_error"
	case strings.HasPrefix(message, "Request failed:"):
		code = "request_failed"
	case strings.HasPrefix(message, "API returned "), strings.HasPrefix(message, "Excel upstream HTTP "):
		code = "upstream_http_error"
	case strings.HasPrefix(message, "No access token"), strings.HasPrefix(message, "No API key"), strings.HasPrefix(message, "Invalid base URL"), strings.HasPrefix(message, "Failed to prepare account test"), strings.HasPrefix(message, "Failed to resolve proxy"):
		code = "configuration_error"
	}
	return code, accountTestSafeErrors[code]
}

var (
	accountTestProxyUserinfo = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^\s/"<>]*@`)
	accountTestSecretHeader  = regexp.MustCompile(`(?im)\b((?:authorization|proxy-authorization|cookie|set-cookie)\s*[:=]\s*)[^\r\n]+`)
	accountTestQuotedSecret  = regexp.MustCompile(`(?i)\b((?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|api[_ -]?key|access[_ -]?token|refresh[_ -]?token|state|ticket)["']?\s*[:=]\s*)(?:"[^"\r\n]*"|'[^'\r\n]*')`)
	accountTestOpaqueSecret  = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]+|gAAAAA[A-Za-z0-9_=-]{20,})`)
)

// Admin account tests display the complete upstream body, including custom
// fields and whitespace. Credential redaction is applied at event serialization;
// persistent logs are sanitized separately.
func accountTestUpstreamDetail(body []byte) string {
	return string(body)
}

// Preserve SSE data whitespace after the protocol's optional single space.
// Keep this local to account tests; public gateway parsing is unchanged.
type accountTestSSEFrameParser struct {
	openAICompatSSEFrameParser
}

func (p *accountTestSSEFrameParser) AddLine(line string) (openAICompatSSEFrame, bool) {
	if data, ok := strings.CutPrefix(line, "data:"); ok {
		p.dataLines = append(p.dataLines, strings.TrimPrefix(data, " "))
		return openAICompatSSEFrame{}, false
	}
	return p.openAICompatSSEFrameParser.AddLine(line)
}

func accountTestHTTPError(prefix string, status int, body []byte) string {
	message := fmt.Sprintf("%s %d", prefix, status)
	if detail := accountTestUpstreamDetail(body); detail != "" {
		message += ": " + detail
	}
	return message
}

// Observe the test's original SSE frames before the public Excel bridge applies
// its generic error policy. Return every byte unchanged and retain the complete
// first terminal error payload for the administrator's test response.
// The bridge reads in a goroutine; the test consumes the diagnostic separately.
type accountTestErrorBody struct {
	io.ReadCloser
	mu             sync.Mutex
	parser         accountTestSSEFrameParser
	reader         *bufio.Reader
	readErr        error
	pending        []byte
	linePending    []byte
	lineHasContent bool
	limit          int64
	onFrame        func([]byte, bool, error)
	stopped        bool
	code, detail   string
}

func (b *accountTestErrorBody) observe(frame openAICompatSSEFrame) {
	payload := []byte(openAICompatPayloadWithEventType(frame.Data, frame.EventType))
	if !json.Valid(payload) {
		return
	}
	completed, reason := accountTestResponseTerminal(payload)
	if completed || reason != "" {
		b.stopped = true
		b.code = reason
		if reason != "" {
			b.detail = frame.Data
		}
	}
}

func (b *accountTestErrorBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(b.pending) == 0 {
		if b.readErr != nil {
			return 0, b.readErr
		}
		if b.reader == nil {
			b.reader = bufio.NewReader(b.ReadCloser)
		}
		// Observe a complete frame before replaying it unchanged. This keeps
		// large admin errors available even if the public bridge rejects a
		// line at its own size limit. Never hold mu during upstream I/O.
		limit := b.limit
		if limit <= 0 {
			limit = defaultUpstreamResponseReadMaxBytes
		}
		for {
			raw, err := b.reader.ReadSlice('\n')
			partial := err == bufio.ErrBufferFull
			if partial {
				err = nil
			}
			b.pending = append(b.pending, raw...)
			for _, ch := range raw {
				if ch != '\r' && ch != '\n' {
					b.lineHasContent = true
					break
				}
			}
			blankLine := !partial && !b.lineHasContent
			if !partial {
				b.lineHasContent = false
			}
			b.mu.Lock()
			if int64(len(b.pending)) > limit {
				b.stopped = true
				b.linePending = nil
				b.parser = accountTestSSEFrameParser{}
			}
			line := ""
			if !b.stopped && b.onFrame == nil {
				b.linePending = append(b.linePending, raw...)
				if !partial {
					line = strings.TrimSuffix(strings.TrimSuffix(string(b.linePending), "\n"), "\r")
					b.linePending = nil
					if frame, ready := b.parser.AddLine(line); ready {
						b.observe(frame)
					}
				}
				if err != nil && !b.stopped {
					if frame, ready := b.parser.Finish(); ready {
						b.observe(frame)
					}
				}
			}
			b.mu.Unlock()
			b.readErr = err
			if err != nil || blankLine || int64(len(b.pending)) > limit {
				break
			}
		}
		if b.onFrame != nil {
			b.onFrame(b.pending, int64(len(b.pending)) > limit, b.readErr)
		}
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	if len(b.pending) == 0 {
		b.pending = nil
		return n, b.readErr
	}
	return n, nil
}

func (b *accountTestErrorBody) failure() (string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	message := accountTestSafeErrors[b.code]
	if b.detail != "" {
		message += ": " + b.detail
	}
	return b.code, message
}

// Register credentials used by this test to redact even unlabeled echoes in
// diagnostics. Admin error events retain upstream formatting while redacting credentials.
func rememberAccountTestSecrets(c *gin.Context, req *http.Request, proxy string) {
	var secrets []string
	if previous, ok := c.Get(accountTestSecretsKey); ok {
		secrets, _ = previous.([]string)
	}
	for key, values := range req.Header {
		key = strings.ToLower(key)
		if key != "authorization" && key != "proxy-authorization" && key != "cookie" && key != "x-api-key" && key != "api-key" && !strings.Contains(key, "token") && !strings.Contains(key, "state") {
			continue
		}
		for _, value := range values {
			secrets = append(secrets, value)
			if key == "authorization" || key == "proxy-authorization" {
				if _, credential, ok := strings.Cut(value, " "); ok {
					secrets = append(secrets, credential)
				}
			}
		}
	}
	for _, cookie := range req.Cookies() {
		secrets = append(secrets, cookie.Value)
	}
	if u, err := url.Parse(proxy); err == nil && u.User != nil {
		password, _ := u.User.Password()
		secrets = append(secrets, u.User.String(), u.User.Username(), password)
	}
	c.Set(accountTestSecretsKey, secrets)
}

// sanitizeAccountTestLog protects persistent logs, not the admin test response.
func sanitizeAccountTestLog(c *gin.Context, message string) string {
	var secrets []string
	truncated := false
	if values, ok := c.Get(accountTestSecretsKey); ok {
		known, _ := values.([]string)
		secrets = append(secrets, known...)
	}
	if c.Request != nil {
		if d, _ := c.Request.Context().Value(accountTestDiagnosticsKey{}).(*accountTestDiagnostics); d != nil {
			d.mu.Lock()
			secrets = append(secrets, d.secrets...)
			truncated = d.current != nil && d.current.truncated
			d.mu.Unlock()
		}
	}
	// Longest first, before truncation: a partial ticket must never escape.
	if truncated {
		message = redactAccountTestDiagnosticPartial(message, secrets)
	}
	secrets = accountTestDiagnosticSecretVariants(secrets)
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, secret := range secrets {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "[REDACTED]")
		}
	}
	message = accountTestProxyUserinfo.ReplaceAllString(message, `${1}[REDACTED]@`)
	message = accountTestOpaqueSecret.ReplaceAllString(message, "[REDACTED]")
	message = accountTestQuotedSecret.ReplaceAllString(message, `${1}"***"`)
	message = redactOpsSensitiveText(message)
	message = logredact.RedactTextExcludingKeys(message, []string{"code"}, "state", "ticket", "x-codex-turn-state", "turn_state", "session_id", "api key", "access token", "refresh token", "accessToken", "refreshToken", "apiKey")
	// Cookie/header values can contain whitespace and multiple cookie pairs.
	message = accountTestSecretHeader.ReplaceAllString(message, "[credential header redacted]")
	message = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, message)
	// Keep persistent diagnostics single-line and safe to render.
	message = strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(strings.TrimSpace(message))
	runes := []rune(message)
	if len(runes) > accountTestLogLimit {
		message = string(runes[:accountTestLogLimit-1]) + "…"
	}
	return message
}
