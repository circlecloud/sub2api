package service

import (
	"context"
	"net/url"
	"strings"
	"time"
)

const openAILoginFlowLogDefaultLevel = "info"

type openAILoginFlowLoggerContextKey struct{}
type openAILoginSIWCObserverContextKey struct{}

// OpenAILoginSIWCObserver observes SIWC identity and phase for the initiating request.
// It receives no flow event payloads or credential data.
type OpenAILoginSIWCObserver struct {
	KnownSIWC func(parentID int64)
	Phase     func(phase string)
}

func WithOpenAILoginSIWCObserver(ctx context.Context, observer OpenAILoginSIWCObserver) context.Context {
	return context.WithValue(ctx, openAILoginSIWCObserverContextKey{}, observer)
}

func observeOpenAILoginSIWCTarget(ctx context.Context, parentID int64) {
	observer, _ := ctx.Value(openAILoginSIWCObserverContextKey{}).(OpenAILoginSIWCObserver)
	if observer.KnownSIWC != nil {
		observer.KnownSIWC(parentID)
	}
}

func observeOpenAILoginSIWCPhase(ctx context.Context, phase string) {
	observer, _ := ctx.Value(openAILoginSIWCObserverContextKey{}).(OpenAILoginSIWCObserver)
	if observer.Phase != nil {
		observer.Phase(phase)
	}
}

// OpenAILoginFlowLogEvent is a structured, stream-friendly event emitted by
// OpenAI Login account creation and Login-to-OAuth conversion flows.
type OpenAILoginFlowLogEvent struct {
	SessionID        string                  `json:"session_id,omitempty"`
	ChallengeID      string                  `json:"challenge_id,omitempty"`
	ExpiresAt        string                  `json:"expires_at,omitempty"`
	VerificationType string                  `json:"verification_type,omitempty"`
	RequiredFields   []string                `json:"required_fields,omitempty"`
	AccountID        int64                   `json:"account_id,omitempty"`
	Type             string                  `json:"type,omitempty"`
	At               string                  `json:"at,omitempty"`
	Level            string                  `json:"level,omitempty"`
	Phase            string                  `json:"phase,omitempty"`
	Message          string                  `json:"message,omitempty"`
	Method           string                  `json:"method,omitempty"`
	URL              string                  `json:"url,omitempty"`
	Status           *int                    `json:"status,omitempty"`
	Request          any                     `json:"request,omitempty"`
	Response         any                     `json:"response,omitempty"`
	Metadata         map[string]string       `json:"metadata,omitempty"`
	Workspaces       []OpenAIWorkspaceOption `json:"workspaces,omitempty"`
}

// OpenAILoginFlowLogger receives flow log events from service/repository code.
type OpenAILoginFlowLogger interface {
	LogOpenAILoginFlowEvent(ctx context.Context, event OpenAILoginFlowLogEvent)
}

// OpenAILoginFlowLoggerFunc adapts a function into OpenAILoginFlowLogger.
type OpenAILoginFlowLoggerFunc func(ctx context.Context, event OpenAILoginFlowLogEvent)

func (f OpenAILoginFlowLoggerFunc) LogOpenAILoginFlowEvent(ctx context.Context, event OpenAILoginFlowLogEvent) {
	if f != nil {
		f(ctx, event)
	}
}

// WithOpenAILoginFlowLogger stores logger in ctx. Passing nil is safe and keeps
// the returned context valid; EmitOpenAILoginFlowEvent will become a no-op.
func WithOpenAILoginFlowLogger(ctx context.Context, logger OpenAILoginFlowLogger) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAILoginFlowLoggerContextKey{}, logger)
}

// EmitOpenAILoginFlowEvent emits event to the context logger, if any. It never
// panics for a missing/nil logger, and fills stable defaults for stream clients.
func EmitOpenAILoginFlowEvent(ctx context.Context, event OpenAILoginFlowLogEvent) {
	if ctx == nil {
		return
	}
	if event.Type == "phase" {
		observeOpenAILoginSIWCPhase(ctx, event.Phase)
	}
	logger, _ := ctx.Value(openAILoginFlowLoggerContextKey{}).(OpenAILoginFlowLogger)
	if logger == nil {
		return
	}
	if strings.TrimSpace(event.At) == "" {
		event.At = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if strings.TrimSpace(event.Level) == "" {
		event.Level = openAILoginFlowLogDefaultLevel
	}
	localInteractionID := event.SessionID != "" && event.Metadata["session_id"] == event.SessionID
	event.Metadata = sanitizeOpenAILoginFlowMetadata(event.Metadata)
	if localInteractionID {
		event.Metadata["session_id"] = event.SessionID
	}
	logger.LogOpenAILoginFlowEvent(ctx, event)
}

func sanitizeOpenAILoginFlowMetadata(metadata map[string]string) map[string]string {
	if len(metadata) == 0 {
		return metadata
	}
	out := make(map[string]string, len(metadata))
	for key, value := range metadata {
		if strings.TrimSpace(key) == "" {
			continue
		}
		out[key] = sanitizeOpenAILoginFlowMetadataValue(key, value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeOpenAILoginFlowMetadataValue(key, value string) string {
	if key == "required_fields" && (value == "email" || value == "password" || value == "email,password") {
		return value
	}
	if openAILoginFlowMetadataSensitiveKey(key) {
		return "[REDACTED]"
	}
	if strings.Contains(strings.ToLower(strings.TrimSpace(key)), "url") {
		return sanitizeOpenAILoginFlowMetadataURL(value)
	}
	if openAILoginFlowMetadataFreeformLooksSensitive(value) {
		return "[REDACTED]"
	}
	return value
}

func sanitizeOpenAILoginFlowMetadataURL(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		if openAILoginFlowMetadataFreeformLooksSensitive(rawURL) {
			return "[REDACTED]"
		}
		return rawURL
	}
	if parsed.Path == "/auth/callback" && (parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "localhost") {
		return "[REDACTED]"
	}
	query := parsed.Query()
	changed := false
	for key := range query {
		if openAILoginFlowMetadataSensitiveKey(key) {
			query[key] = []string{"[REDACTED]"}
			changed = true
		}
	}
	if changed {
		parsed.RawQuery = query.Encode()
	}
	return parsed.String()
}

func openAILoginFlowMetadataSensitiveKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.ReplaceAll(normalized, "_", "-")
	if openAILoginFlowMetadataCredentialKey(normalized) {
		return true
	}
	switch normalized {
	case "session-id", "auth-session-id", "unified-session-id", "context", "nonce", "state", "code-verifier", "code-challenge", "login-hint":
		return true
	}
	return openAILoginFlowMetadataOneTimeCodeKey(normalized)
}

func openAILoginFlowMetadataCredentialKey(normalized string) bool {
	needles := []string{"secret", "password", "token", "access-token", "refresh-token", "id-token", "authorization", "cookie", "set-cookie", "openai-sentinel-token", "csrf"}
	for _, needle := range needles {
		if strings.Contains(normalized, needle) {
			return true
		}
	}
	return false
}

func openAILoginFlowMetadataOneTimeCodeKey(normalized string) bool {
	switch normalized {
	case "code", "otp", "email-code", "email-otp", "email-otp-code", "otp-code", "verification-code", "totp-code", "mfa-code":
		return true
	default:
		return false
	}
}

func openAILoginFlowMetadataFreeformLooksSensitive(value string) bool {
	lower := strings.ToLower(value)
	return strings.Contains(lower, "auth_session") || strings.Contains(lower, "session_id") || strings.Contains(lower, "openai-consent-decision") || strings.Contains(lower, `"context"`) || strings.Contains(lower, "sentinel") || strings.Contains(lower, "secret") || strings.Contains(lower, "password") || strings.Contains(lower, "token") || strings.Contains(lower, "cookie") || strings.Contains(lower, "authorization") || strings.Contains(lower, "csrf") || strings.Contains(lower, "?code=") || strings.Contains(lower, "&code=")
}

func emitOpenAILoginServiceFlowPhase(ctx context.Context, flow, phase, message string, metadata map[string]string) {
	md := map[string]string{}
	if strings.TrimSpace(flow) != "" {
		md["flow"] = strings.TrimSpace(flow)
	}
	for k, v := range metadata {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			md[k] = v
		}
	}
	if len(md) == 0 {
		md = nil
	}
	EmitOpenAILoginFlowEvent(ctx, OpenAILoginFlowLogEvent{Type: "phase", Phase: phase, Message: message, Metadata: md})
}

type openAICodexOAuthProgressContextKey struct{}

// The automatic Codex authorization paths opt in after selecting the protocol.
func withOpenAICodexOAuthProgress(ctx context.Context) context.Context {
	if logger, _ := ctx.Value(openAILoginFlowLoggerContextKey{}).(OpenAILoginFlowLogger); logger == nil {
		return ctx
	}
	return context.WithValue(ctx, openAICodexOAuthProgressContextKey{}, true)
}

func emitOpenAICodexOAuthPhase(ctx context.Context, phase, message string) {
	if enabled, _ := ctx.Value(openAICodexOAuthProgressContextKey{}).(bool); enabled {
		EmitOpenAILoginFlowEvent(ctx, OpenAILoginFlowLogEvent{
			Type:     "phase",
			Phase:    phase,
			Message:  message,
			Metadata: map[string]string{"oauth_flow": "codex"},
		})
	}
}

func emitOpenAILoginServiceFlowError(ctx context.Context, flow, phase string, err error) {
	if err == nil {
		return
	}
	EmitOpenAILoginFlowEvent(ctx, OpenAILoginFlowLogEvent{
		Type:    "error",
		Level:   "error",
		Phase:   phase,
		Message: err.Error(),
		Metadata: map[string]string{
			"flow": flow,
		},
	})
}
