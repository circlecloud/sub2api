package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type OpenAIOAuthRecoveryScheduler interface {
	TryEnqueueOpenAIOAuthRecovery(accountID int64, trigger string) error
}

type OpenAIOAuthEmailReauthorizer interface {
	ReauthorizeOAuthFromEmailOTP(ctx context.Context, input OpenAILoginReauthorizeOAuthInput) (*Account, error)
}

func openAIOAuthRecoveryInputFromAccount(account *Account) (OpenAILoginReauthorizeOAuthInput, bool) {
	if account == nil || account.Platform != PlatformOpenAI || account.Type != AccountTypeOAuth {
		return OpenAILoginReauthorizeOAuthInput{}, false
	}

	email := normalizeOpenAILoginEmail(openAIOAuthRecoveryStringFromMap(account.Credentials, openAILoginCredentialEmailKey))
	if account.GetCredential("login_method") == OpenAILoginMethodPasswordTOTP {
		credentials, err := normalizeOpenAILoginCredentials(OpenAILoginMethodPasswordTOTP, email,
			&OpenAIAccountPasswordInput{Password: account.GetCredential("password")}, account.GetCredential("totp_secret"), "auto", nil)
		if err != nil || credentials.Email == "" || credentials.Password == "" || credentials.TOTPSecret == "" {
			return OpenAILoginReauthorizeOAuthInput{}, false
		}
		if authorizedEmail := openAILoginAuthorizedEmail(account); authorizedEmail != "" && authorizedEmail != credentials.Email {
			return OpenAILoginReauthorizeOAuthInput{}, false
		}
		return OpenAILoginReauthorizeOAuthInput{
			AccountID: account.ID, Email: credentials.Email,
			LoginMethod: OpenAILoginMethodPasswordTOTP, TOTPMode: "auto",
			Password: &OpenAIAccountPasswordInput{Password: credentials.Password}, TOTPSecret: credentials.TOTPSecret,
			IgnoreStoredMailboxID: true,
		}, true
	}
	providerID := openAIOAuthRecoveryFirstPositiveInt64(
		openAIOAuthRecoveryValueFromMap(account.Credentials, openAILoginCredentialMailProviderIDKey),
		openAIOAuthRecoveryValueFromMap(account.Extra, "openai_oauth_mail_provider_id"),
		openAIOAuthRecoveryValueFromMap(account.Extra, "previous_mail_provider_id"),
	)
	if email == "" || providerID <= 0 {
		return OpenAILoginReauthorizeOAuthInput{}, false
	}

	return OpenAILoginReauthorizeOAuthInput{
		AccountID:             account.ID,
		Email:                 email,
		MailProviderID:        providerID,
		MailboxID:             0,
		IgnoreStoredMailboxID: true,
	}, true
}

func isOpenAIRefreshTokenUnusableForRecovery(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "account_deactivated") ||
		strings.Contains(msg, "account has been deactivated") ||
		strings.Contains(msg, "invalid_client") ||
		strings.Contains(msg, "unauthorized_client") {
		return false
	}
	return strings.Contains(msg, "invalid_grant") ||
		strings.Contains(msg, "refresh_token_reused") ||
		strings.Contains(msg, "openai_oauth_reauth_required") ||
		strings.Contains(msg, "no refresh token available")
}

func isOpenAIOAuthManualChallengeError(err error) bool {
	if err == nil {
		return false
	}

	var appErr *infraerrors.ApplicationError
	if !errors.As(err, &appErr) || appErr == nil {
		return false
	}
	switch appErr.Reason {
	case OpenAILoginToOAuthPhoneVerificationRequiredReason, OpenAILoginToOAuthMFAChallengeRequiredReason,
		OpenAILoginManualRequiredReason, OpenAILoginToOAuthWorkspaceSelectionRequiredReason,
		"OPENAI_LOGIN_PASSWORD_REJECTED", "OPENAI_LOGIN_CREDENTIALS_REQUIRED", "OPENAI_LOGIN_UNSUPPORTED_PAGE",
		"OPENAI_LOGIN_MFA_UNSUPPORTED", "OPENAI_LOGIN_MFA_INPUT_REQUIRED", "OPENAI_LOGIN_MFA_CHALLENGE_MISSING",
		"OPENAI_LOGIN_TOTP_REJECTED", OpenAILoginToOAuthCloudflareChallengeReason:
		return true
	}
	return openAIOAuthRecoveryManualChallengeText(appErr.Metadata["page_type"]) ||
		openAIOAuthRecoveryManualChallengeText(appErr.Metadata["upstream_url"])
}

func appendOpenAIOAuthRecoveryErrorDetail(existing, detail string) string {
	existing = strings.TrimSpace(existing)
	detail = strings.TrimSpace(detail)
	if existing == "" {
		return detail
	}
	if detail == "" {
		return existing
	}
	return existing + "\n" + detail
}

func formatOpenAIOAuthRecoveryFailure(refreshErr, reauthErr error) string {
	parts := []string{
		"refresh_error=" + openAIOAuthRecoveryErrorString(refreshErr),
		"reauth_error=" + openAIOAuthRecoveryErrorString(reauthErr),
	}

	var appErr *infraerrors.ApplicationError
	if errors.As(reauthErr, &appErr) && appErr != nil {
		if reason := strings.TrimSpace(appErr.Reason); reason != "" {
			parts = append(parts, "reason="+reason)
		}
		if pageType := strings.TrimSpace(appErr.Metadata["page_type"]); pageType != "" {
			parts = append(parts, "page_type="+pageType)
		}
		if upstreamURL := strings.TrimSpace(appErr.Metadata["upstream_url"]); upstreamURL != "" {
			parts = append(parts, "upstream_url="+upstreamURL)
		}
	}
	return strings.Join(parts, " ")
}

func isOpenAIOAuthRecoveryFailure(message string) bool {
	detail, found := strings.CutPrefix(message, "refresh_error=")
	if !found {
		return false
	}
	refreshErr, _, found := strings.Cut(detail, " reauth_error=")
	return found && isOpenAIRefreshTokenUnusableForRecovery(errors.New(refreshErr))
}

func isOpenAIOAuthRecoveryQueueCooldown(reason string) bool {
	if reason == openAIOAuthRecoveryQueueReason("") || strings.HasPrefix(reason, openAIOAuthRecoveryQueueReason("")+":") {
		return true
	}
	if detail, found := strings.CutPrefix(reason, "openai oauth recovery queued: "); found {
		return isOpenAIRefreshTokenUnusableForRecovery(errors.New(detail))
	}
	return false
}

func openAIOAuthRecoveryValueFromMap(values map[string]any, key string) any {
	if values == nil {
		return nil
	}
	return values[key]
}

func openAIOAuthRecoveryStringFromMap(values map[string]any, key string) string {
	value := openAIOAuthRecoveryValueFromMap(values, key)
	if value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func openAIOAuthRecoveryFirstPositiveInt64(values ...any) int64 {
	for _, value := range values {
		if parsed, ok := openAIOAuthRecoveryInt64(value); ok && parsed > 0 {
			return parsed
		}
	}
	return 0
}

func openAIOAuthRecoveryInt64(value any) (int64, bool) {
	switch v := value.(type) {
	case nil:
		return 0, false
	case int:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		return int64(v), true
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i, true
		}
		if f, err := strconv.ParseFloat(v.String(), 64); err == nil {
			return int64(f), true
		}
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0, false
		}
		if i, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return i, true
		}
		if f, err := strconv.ParseFloat(trimmed, 64); err == nil {
			return int64(f), true
		}
	}
	return 0, false
}

func openAIOAuthRecoveryManualChallengeText(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return false
	}
	for _, marker := range []string{"add_phone", "add-phone", "mfa", "multi-factor", "two-factor", "totp"} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}

func openAIOAuthRecoveryErrorString(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(err.Error())
}
