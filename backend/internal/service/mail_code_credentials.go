package service

import (
	"errors"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// MailCodeProviderRequiresCredentials reports whether credentials belong to each mailbox.
func MailCodeProviderRequiresCredentials(providerType string) bool {
	return providerType == MailCodeProviderTypeOutlook || providerType == MailCodeProviderTypeIMAP
}

// MailCodeMailboxCredentialsConfigured checks configuration completeness, not authentication.
func MailCodeMailboxCredentialsConfigured(providerType string, credentials map[string]any) bool {
	switch providerType {
	case MailCodeProviderTypeInbucket:
		return true
	case MailCodeProviderTypeOutlook:
		return mailCodeCredentialString(credentials, "client_id") != "" && mailCodeCredentialString(credentials, "refresh_token") != ""
	case MailCodeProviderTypeIMAP:
		return mailCodeCredentialString(credentials, "username") != "" && mailCodeCredentialString(credentials, "password") != ""
	default:
		return false
	}
}

func mailCodeCredentialString(credentials map[string]any, key string) string {
	value, _ := credentials[key].(string)
	return strings.TrimSpace(value)
}

// NormalizeMailCodeMailboxCredentials returns only nonempty, type-specific credential fields.
// Secret values are preserved verbatim, since whitespace can be part of a password.
func NormalizeMailCodeMailboxCredentials(providerType string, existing, input map[string]any, email string) (map[string]any, map[string]any, error) {
	out := cloneMap(existing)
	patch := map[string]any{}
	var keys []string
	switch providerType {
	case MailCodeProviderTypeInbucket:
		if len(input) > 0 {
			return nil, nil, ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "this provider does not use mailbox credentials"})
		}
		return out, patch, nil
	case MailCodeProviderTypeOutlook:
		keys = []string{"client_id", "refresh_token", "password"}
	case MailCodeProviderTypeIMAP:
		keys = []string{"username", "password"}
	default:
		return nil, nil, ErrMailCodeProviderInvalid
	}
	for key, value := range input {
		allowed := false
		for _, candidate := range keys {
			if key == candidate {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, nil, ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "unsupported credential field"})
		}
		text, ok := value.(string)
		if !ok {
			return nil, nil, ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "credential fields must be strings"})
		}
		empty := strings.TrimSpace(text) == ""
		if providerType == MailCodeProviderTypeOutlook && key == "password" {
			empty = text == ""
		}
		if empty {
			continue
		}
		if key == "client_id" || key == "username" {
			text = strings.TrimSpace(text)
		}
		out[key] = text
		patch[key] = text
	}
	if providerType == MailCodeProviderTypeOutlook && len(existing) > 0 && mailCodeCredentialString(patch, "client_id") != "" && mailCodeCredentialString(patch, "client_id") != mailCodeCredentialString(existing, "client_id") && mailCodeCredentialString(patch, "refresh_token") == "" {
		return nil, nil, ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "changing client_id requires a refresh_token"})
	}
	if providerType == MailCodeProviderTypeIMAP && mailCodeCredentialString(out, "username") == "" && email != "" {
		out["username"] = email
		patch["username"] = email
	}
	return out, patch, nil
}

func mailCodeMetadataContainsCredentials(value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			key = strings.ToLower(strings.TrimSpace(key))
			if key == "credentials" || key == "client_id" || key == "username" || key == "api_key" || strings.Contains(key, "password") || strings.Contains(key, "token") || strings.Contains(key, "secret") || mailCodeMetadataContainsCredentials(item) {
				return true
			}
		}
	case []any:
		for _, item := range typed {
			if mailCodeMetadataContainsCredentials(item) {
				return true
			}
		}
	}
	return false
}

type terminalMailCodeError struct{ error }

// NewTerminalMailCodeError creates a safe application error that stops automatic OTP polling.
// Callers must supply a public message, never an upstream response or credential.
func NewTerminalMailCodeError(code, message string) error {
	return &terminalMailCodeError{infraerrors.BadRequest(code, message)}
}

func (e *terminalMailCodeError) Unwrap() error { return e.error }

// IsTerminalMailCodeError recognizes terminal errors through ordinary error wrapping.
func IsTerminalMailCodeError(err error) bool {
	var terminal *terminalMailCodeError
	return errors.As(err, &terminal)
}
