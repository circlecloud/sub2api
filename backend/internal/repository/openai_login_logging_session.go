package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const openAILoginFlowRedacted = "[REDACTED]"

type openAILoginLoggingSession struct {
	ctx     context.Context
	session openAILoginHTTPSession
	flow    string
}

func newOpenAILoginLoggingSession(ctx context.Context, session openAILoginHTTPSession, flow string) openAILoginHTTPSession {
	if session == nil {
		return nil
	}
	if existing, ok := session.(*openAILoginLoggingSession); ok {
		return existing
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return &openAILoginLoggingSession{ctx: ctx, session: session, flow: strings.TrimSpace(flow)}
}

func (s *openAILoginLoggingSession) Get(ctx context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
	return s.do(ctx, "GET", req, s.session.Get)
}

func (s *openAILoginLoggingSession) PostForm(ctx context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
	return s.do(ctx, "POST", req, s.session.PostForm)
}

func (s *openAILoginLoggingSession) PostJSON(ctx context.Context, req openAILoginHTTPRequest) (*openAILoginHTTPResponse, error) {
	return s.do(ctx, "POST", req, s.session.PostJSON)
}

func (s *openAILoginLoggingSession) SetCookie(cookie openAILoginHTTPCookie) {
	s.session.SetCookie(cookie)
}

func (s *openAILoginLoggingSession) Cookies() []openAILoginHTTPCookie {
	return s.session.Cookies()
}

func (s *openAILoginLoggingSession) do(ctx context.Context, method string, req openAILoginHTTPRequest, next func(context.Context, openAILoginHTTPRequest) (*openAILoginHTTPResponse, error)) (*openAILoginHTTPResponse, error) {
	emitCtx := s.emitContext(ctx)
	safeURL := openAILoginFlowSanitizeURL(req.URL)
	service.EmitOpenAILoginFlowEvent(emitCtx, service.OpenAILoginFlowLogEvent{
		Type:     "request",
		Phase:    "http",
		Method:   method,
		URL:      safeURL,
		Message:  method + " " + safeURL,
		Request:  openAILoginFlowRequestPayload(req),
		Metadata: s.metadata(nil),
	})
	resp, err := next(ctx, req)
	if err != nil {
		service.EmitOpenAILoginFlowEvent(emitCtx, service.OpenAILoginFlowLogEvent{
			Type:     "error",
			Level:    "error",
			Phase:    "http",
			Method:   method,
			URL:      safeURL,
			Message:  "request failed",
			Metadata: s.metadata(map[string]string{"error": openAILoginFlowSanitizeFreeform(err.Error())}),
		})
		return resp, err
	}
	status := 0
	if resp != nil {
		status = resp.StatusCode
	}
	service.EmitOpenAILoginFlowEvent(emitCtx, service.OpenAILoginFlowLogEvent{
		Type:     "response",
		Phase:    "http",
		Method:   method,
		URL:      safeURL,
		Status:   &status,
		Message:  fmt.Sprintf("%s %s -> %d", method, safeURL, status),
		Response: openAILoginFlowResponsePayload(resp),
		Metadata: s.metadata(nil),
	})
	return resp, nil
}

func (s *openAILoginLoggingSession) emitContext(ctx context.Context) context.Context {
	if s != nil && s.ctx != nil {
		return s.ctx
	}
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (s *openAILoginLoggingSession) metadata(extra map[string]string) map[string]string {
	md := map[string]string{}
	if s != nil && strings.TrimSpace(s.flow) != "" {
		md["flow"] = strings.TrimSpace(s.flow)
	}
	for k, v := range extra {
		md[k] = v
	}
	if len(md) == 0 {
		return nil
	}
	return md
}

func openAILoginFlowRequestPayload(req openAILoginHTTPRequest) map[string]any {
	payload := map[string]any{
		"url": openAILoginFlowSanitizeURL(req.URL),
	}
	if query := openAILoginFlowSanitizeValues(req.Query); len(query) > 0 {
		payload["query"] = query
	}
	if form := openAILoginFlowSanitizeValues(req.Form); len(form) > 0 {
		payload["form"] = form
	}
	if headers := openAILoginFlowSanitizeHeaders(req.Headers); len(headers) > 0 {
		payload["headers"] = headers
	}
	if req.JSON != nil {
		payload["json"] = openAILoginFlowSanitizeAny(req.JSON, "")
	}
	return payload
}

func openAILoginFlowResponsePayload(resp *openAILoginHTTPResponse) map[string]any {
	payload := map[string]any{}
	if resp == nil {
		return payload
	}
	payload["status"] = resp.StatusCode
	if rawURL := openAILoginFlowSanitizeURL(resp.URL); rawURL != "" {
		payload["url"] = rawURL
	}
	if resp.Headers != nil {
		if location := openAILoginFlowSanitizeURL(resp.Headers.Get("Location")); location != "" {
			payload["location"] = location
		}
		if headers := openAILoginFlowSanitizeHeaders(resp.Headers); len(headers) > 0 {
			payload["headers"] = headers
		}
	}
	if resp.JSON != nil {
		payload["json"] = openAILoginFlowSanitizeResponseAny(resp.JSON, "")
	}
	if snippet := openAILoginFlowBodySnippet(resp.Body, 512); snippet != "" {
		payload["body_snippet"] = snippet
	}
	return payload
}

func openAILoginFlowSanitizeURL(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return openAILoginFlowSanitizeFreeform(rawURL)
	}
	if parsed.Path == "/auth/callback" && (parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "localhost") {
		return openAILoginFlowRedacted
	}
	parsed.User = nil
	parsed.Fragment = ""
	query := parsed.Query()
	changed := false
	for key, values := range query {
		if openAILoginFlowSensitiveKey(key) {
			query[key] = []string{openAILoginFlowRedacted}
			changed = true
			continue
		}
		for _, value := range values {
			if openAILoginFlowFreeformLooksSensitive(value) {
				query[key] = []string{openAILoginFlowRedacted}
				changed = true
				break
			}
		}
	}
	if changed {
		parsed.RawQuery = query.Encode()
	}
	return parsed.String()
}

func openAILoginFlowSanitizeHeaders(headers http.Header) map[string]any {
	if len(headers) == 0 {
		return nil
	}
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make(map[string]any, len(keys))
	for _, key := range keys {
		values := headers.Values(key)
		if openAILoginFlowSensitiveKey(key) {
			out[key] = openAILoginFlowRedacted
			continue
		}
		out[key] = openAILoginFlowStringOrSlice(values, key)
	}
	return out
}

func openAILoginFlowSanitizeValues(values url.Values) map[string]any {
	if len(values) == 0 {
		return nil
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make(map[string]any, len(keys))
	for _, key := range keys {
		out[key] = openAILoginFlowStringOrSlice(values[key], key)
	}
	return out
}

func openAILoginFlowStringOrSlice(values []string, key string) any {
	if openAILoginFlowSensitiveKey(key) {
		return openAILoginFlowRedacted
	}
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = openAILoginFlowSanitizeMetadataValue(key, value)
		if strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "http://") || strings.EqualFold(key, "Location") || strings.EqualFold(key, "Referer") {
			out[i] = openAILoginFlowSanitizeURL(value)
		}
	}
	if len(out) == 1 {
		return out[0]
	}
	return out
}

func openAILoginFlowSanitizeAny(value any, key string) any {
	return openAILoginFlowSanitizeAnyWithKeyFunc(value, key, openAILoginFlowSensitiveKey)
}

func openAILoginFlowSanitizeResponseAny(value any, key string) any {
	return openAILoginFlowSanitizeAnyWithKeyFunc(value, key, openAILoginFlowResponseSensitiveKey)
}

func openAILoginFlowSanitizeAnyWithKeyFunc(value any, key string, sensitiveKey func(string) bool) any {
	if sensitiveKey != nil && sensitiveKey(key) {
		return openAILoginFlowRedacted
	}
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		keys := make([]string, 0, len(typed))
		for k := range typed {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if key == "error" && k == "code" && openAILoginFlowPublicErrorCode(typed[k]) {
				out[k] = typed[k]
			} else {
				out[k] = openAILoginFlowSanitizeAnyWithKeyFunc(typed[k], k, sensitiveKey)
			}
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(typed))
		keys := make([]string, 0, len(typed))
		for k := range typed {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if key == "error" && k == "code" && openAILoginFlowPublicErrorCode(typed[k]) {
				out[k] = typed[k]
			} else if sensitiveKey != nil && sensitiveKey(k) {
				out[k] = openAILoginFlowRedacted
			} else {
				out[k] = openAILoginFlowSanitizeAnyWithKeyFunc(typed[k], k, sensitiveKey)
			}
		}
		return out
	case string:
		if strings.Contains(strings.ToLower(key), "url") || strings.HasPrefix(typed, "http://") || strings.HasPrefix(typed, "https://") {
			return openAILoginFlowSanitizeURL(typed)
		}
		return openAILoginFlowSanitizeFreeform(typed)
	case []any:
		out := make([]any, len(typed))
		for i := range typed {
			out[i] = openAILoginFlowSanitizeAnyWithKeyFunc(typed[i], key, sensitiveKey)
		}
		return out
	case []string:
		if sensitiveKey != nil && sensitiveKey(key) {
			return openAILoginFlowRedacted
		}
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = openAILoginFlowSanitizeAnyWithKeyFunc(item, key, sensitiveKey)
		}
		return out
	default:
		return value
	}
}

// Only known public error enums may bypass code redaction inside an error object.
// An arbitrary alphabetic value may still be an OAuth authorization code.
func openAILoginFlowPublicErrorCode(value any) bool {
	code, ok := value.(string)
	if !ok {
		return false
	}
	switch code {
	case "unknown_parameter", "invalid_request_error", "invalid_request", "invalid_parameter",
		"wrong_email_otp_code", "invalid_password", "invalid_username_or_password", "invalid_totp",
		"rate_limit_exceeded", "expired_code", "challenge_not_found", "not_found", "route_not_found",
		"method_not_allowed", "unsupported_endpoint", "account_deactivated", "3p_login_workspace_scope_denied":
		return true
	default:
		return false
	}
}

func openAILoginFlowSensitiveKey(key string) bool {
	normalized := normalizeOpenAILoginFlowSensitiveKey(key)
	if openAILoginFlowCredentialSensitiveKey(normalized) {
		return true
	}
	switch normalized {
	case "oai-client-auth-session", "oauth-resource-consent", "pending-agent-registration", "oauth-consent-availability", "session-id", "auth-session-id", "unified-session-id", "context", "nonce", "state", "code-challenge", "code-verifier", "login-hint", "id-token-hint":
		return true
	}
	return openAILoginFlowOneTimeCodeSensitiveKey(normalized)
}

func openAILoginFlowResponseSensitiveKey(key string) bool {
	return openAILoginFlowSensitiveKey(key)
}

func normalizeOpenAILoginFlowSensitiveKey(key string) string {
	normalized := strings.ToLower(strings.TrimSpace(key))
	return strings.ReplaceAll(normalized, "_", "-")
}

func openAILoginFlowCredentialSensitiveKey(normalized string) bool {
	needles := []string{"secret", "password", "token", "access-token", "refresh-token", "id-token", "authorization", "cookie", "set-cookie", "openai-sentinel-token", "csrf"}
	for _, needle := range needles {
		if strings.Contains(normalized, needle) {
			return true
		}
	}
	return false
}

func openAILoginFlowOneTimeCodeSensitiveKey(normalized string) bool {
	switch normalized {
	case "code", "otp", "totp", "email-code", "email-otp", "email-otp-code", "otp-code", "verification-code", "totp-code", "mfa-code":
		return true
	default:
		return false
	}
}

func openAILoginFlowBodySnippet(body string, maxRunes int) string {
	body = strings.TrimSpace(body)
	if body == "" || maxRunes <= 0 {
		return ""
	}
	var decoded any
	if json.Unmarshal([]byte(body), &decoded) == nil {
		encoded, err := json.Marshal(openAILoginFlowSanitizeResponseAny(decoded, ""))
		if err != nil {
			return openAILoginFlowRedacted
		}
		body = string(encoded)
	} else if openAILoginFlowFreeformLooksSensitive(body) || strings.Contains(body, `"code"`) {
		return openAILoginFlowRedacted
	}
	if utf8.RuneCountInString(body) <= maxRunes {
		return body
	}
	runes := []rune(body)
	return string(runes[:maxRunes])
}

func openAILoginFlowSanitizeMetadataValue(key, value string) string {
	if openAILoginFlowSensitiveKey(key) {
		return openAILoginFlowRedacted
	}
	if strings.Contains(strings.ToLower(strings.TrimSpace(key)), "url") {
		return openAILoginFlowSanitizeURL(value)
	}
	return openAILoginFlowSanitizeFreeform(value)
}

func openAILoginFlowSanitizeFreeform(value string) string {
	if openAILoginFlowFreeformLooksSensitive(value) {
		return openAILoginFlowRedacted
	}
	return value
}

func openAILoginFlowFreeformLooksSensitive(value string) bool {
	lower := strings.ToLower(value)
	return strings.Contains(lower, "auth_session") || strings.Contains(lower, "session_id") || strings.Contains(lower, "openai-consent-decision") || strings.Contains(lower, `"context"`) || strings.Contains(lower, "sentinel") || strings.Contains(lower, "secret") || strings.Contains(lower, `"otp"`) || strings.Contains(lower, `"totp"`) || strings.Contains(lower, "password") || strings.Contains(lower, "token") || strings.Contains(lower, "cookie") || strings.Contains(lower, "authorization") || strings.Contains(lower, "csrf") || strings.Contains(lower, "?code=") || strings.Contains(lower, "&code=")
}

func emitOpenAILoginFlowPhase(ctx context.Context, flow, phase, message string, metadata map[string]string) {
	md := map[string]string{}
	if strings.TrimSpace(flow) != "" {
		md["flow"] = strings.TrimSpace(flow)
	}
	for k, v := range metadata {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			md[k] = openAILoginFlowSanitizeMetadataValue(k, v)
		}
	}
	if len(md) == 0 {
		md = nil
	}
	service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "phase", Phase: phase, Message: message, Metadata: md})
}

func emitOpenAILoginFlowError(ctx context.Context, flow, phase string, err error) {
	if err == nil {
		return
	}
	md := map[string]string{"flow": strings.TrimSpace(flow)}
	service.EmitOpenAILoginFlowEvent(ctx, service.OpenAILoginFlowLogEvent{Type: "error", Level: "error", Phase: phase, Message: "flow failed", Metadata: md})
}
