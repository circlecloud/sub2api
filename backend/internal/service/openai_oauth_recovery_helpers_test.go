package service

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestOpenAIOAuthRecoveryInputHelperBuildsEmailProviderAndZeroMailbox(t *testing.T) {
	account := &Account{
		ID:       123,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"email":            " User@Example.COM ",
			"mail_provider_id": json.Number("42"),
		},
	}

	input, ok := openAIOAuthRecoveryInputFromAccount(account)
	require.True(t, ok)
	require.Equal(t, int64(123), input.AccountID)
	require.Equal(t, "user@example.com", input.Email)
	require.Equal(t, int64(42), input.MailProviderID)
	require.Equal(t, int64(0), input.MailboxID)
	require.True(t, input.IgnoreStoredMailboxID)
}

func TestOpenAIOAuthRecoveryInputHelperDoesNotReadMailboxID(t *testing.T) {
	account := &Account{
		ID:       124,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"email":            "user@example.com",
			"mail_provider_id": int64(7),
			"mailbox_id":       int64(99),
		},
		Extra: map[string]any{
			"openai_oauth_mailbox_id": int64(88),
		},
	}

	input, ok := openAIOAuthRecoveryInputFromAccount(account)
	require.True(t, ok)
	require.Equal(t, int64(0), input.MailboxID)
}

func TestOpenAIOAuthRecoveryInputHelperReadsPreviousMailProviderID(t *testing.T) {
	account := &Account{
		ID:       125,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"email": "user@example.com",
		},
		Extra: map[string]any{
			"previous_mail_provider_id": "56",
		},
	}

	input, ok := openAIOAuthRecoveryInputFromAccount(account)
	require.True(t, ok)
	require.Equal(t, int64(56), input.MailProviderID)
	require.Equal(t, int64(0), input.MailboxID)
}

func TestOpenAIOAuthRecoveryInputHelperRejectsMissingDataAndNonOpenAIOAuth(t *testing.T) {
	cases := []struct {
		name    string
		account *Account
	}{
		{name: "nil", account: nil},
		{name: "missing email", account: &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"mail_provider_id": int64(1)}}},
		{name: "missing provider", account: &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"email": "user@example.com"}}},
		{name: "non openai", account: &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth, Credentials: map[string]any{"email": "user@example.com", "mail_provider_id": int64(1)}}},
		{name: "non oauth", account: &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"email": "user@example.com", "mail_provider_id": int64(1)}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := openAIOAuthRecoveryInputFromAccount(tc.account)
			require.False(t, ok)
		})
	}
}

func TestOpenAIOAuthRecoveryPasswordTOTPInput(t *testing.T) {
	for _, scenario := range []string{"valid", "missing_password", "missing_secret", "invalid_secret", "different_email", "legacy", "legacy_provider"} {
		t.Run(scenario, func(t *testing.T) {
			account := &Account{ID: 81, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{
				"email": "fixture@example.com", "authorized_email": "fixture@example.com", "login_method": OpenAILoginMethodPasswordTOTP,
				"password": "  P!$特殊\\\"  ", "totp_secret": "jbsw y3dp ehpk3pxp=",
			}}
			switch scenario {
			case "missing_password":
				delete(account.Credentials, "password")
			case "missing_secret":
				delete(account.Credentials, "totp_secret")
			case "invalid_secret":
				account.Credentials["totp_secret"] = "not-base32!"
			case "different_email":
				account.Credentials["authorized_email"] = "other@example.com"
			case "legacy", "legacy_provider":
				delete(account.Credentials, "login_method")
				if scenario == "legacy_provider" {
					account.Credentials["mail_provider_id"] = int64(7)
				}
			}
			input, ok := openAIOAuthRecoveryInputFromAccount(account)
			if scenario == "legacy_provider" {
				require.True(t, ok)
				require.NotEqual(t, OpenAILoginMethodPasswordTOTP, input.LoginMethod)
				require.Nil(t, input.Password)
				return
			}
			if scenario != "valid" {
				require.False(t, ok)
				return
			}
			require.True(t, ok)
			require.Equal(t, OpenAILoginMethodPasswordTOTP, input.LoginMethod)
			require.Equal(t, "auto", input.TOTPMode)
			require.Equal(t, account.GetCredential("password"), input.Password.Password)
			require.Equal(t, "JBSWY3DPEHPK3PXP", input.TOTPSecret)
			require.Zero(t, input.MailProviderID)
			require.Zero(t, input.MailboxID)
		})
	}
}

func TestIsOpenAIRefreshTokenUnusableForRecovery(t *testing.T) {
	trueCases := []error{
		errors.New("invalid_grant: token revoked"),
		errors.New("refresh_token_reused"),
		infraerrors.New(http.StatusBadRequest, "OPENAI_OAUTH_REAUTH_REQUIRED", "please sign in again"),
		errors.New("no refresh token available"),
	}
	for _, err := range trueCases {
		require.True(t, isOpenAIRefreshTokenUnusableForRecovery(err), err.Error())
	}

	falseCases := []error{
		nil,
		errors.New("account_deactivated"),
		errors.New("account has been deactivated"),
		errors.New("invalid_client"),
		errors.New("unauthorized_client"),
	}
	for _, err := range falseCases {
		require.False(t, isOpenAIRefreshTokenUnusableForRecovery(err))
	}
}

func TestIsOpenAIOAuthManualChallengeError(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{
			name: "add phone reason",
			err:  infraerrors.New(http.StatusConflict, OpenAILoginToOAuthPhoneVerificationRequiredReason, "phone required"),
		},
		{
			name: "mfa reason string",
			err:  infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_TO_OAUTH_MFA_CHALLENGE_REQUIRED", "mfa required"),
		},
		{
			name: "metadata page type",
			err: infraerrors.New(http.StatusConflict, "OTHER", "manual challenge").WithMetadata(map[string]string{
				"page_type": "multi-factor",
			}),
		},
		{
			name: "metadata upstream url",
			err: infraerrors.New(http.StatusConflict, "OTHER", "manual challenge").WithMetadata(map[string]string{
				"upstream_url": "https://auth.openai.com/add-phone",
			}),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.True(t, isOpenAIOAuthManualChallengeError(tc.err))
		})
	}

	require.False(t, isOpenAIOAuthManualChallengeError(nil))
	require.False(t, isOpenAIOAuthManualChallengeError(errors.New("plain error")))
}

func TestAppendOpenAIOAuthRecoveryErrorDetail(t *testing.T) {
	require.Equal(t, "old\nnew", appendOpenAIOAuthRecoveryErrorDetail(" old ", " new "))
	require.Equal(t, "old", appendOpenAIOAuthRecoveryErrorDetail(" old ", "  "))
	require.Equal(t, "new", appendOpenAIOAuthRecoveryErrorDetail("  ", " new "))
	require.Empty(t, appendOpenAIOAuthRecoveryErrorDetail("  ", "\t"))
}

func TestFormatOpenAIOAuthRecoveryFailure(t *testing.T) {
	refreshErr := errors.New("invalid_grant")
	reauthErr := infraerrors.New(http.StatusConflict, OpenAILoginToOAuthPhoneVerificationRequiredReason, "phone required").WithMetadata(map[string]string{
		"page_type":    "add_phone",
		"upstream_url": "https://auth.openai.com/add-phone",
	})

	detail := formatOpenAIOAuthRecoveryFailure(refreshErr, reauthErr)
	require.Contains(t, detail, "refresh_error=invalid_grant")
	require.Contains(t, detail, "reauth_error=error:")
	require.Contains(t, detail, "reason=OPENAI_LOGIN_TO_OAUTH_PHONE_VERIFICATION_REQUIRED")
	require.Contains(t, detail, "page_type=add_phone")
	require.Contains(t, detail, "upstream_url=https://auth.openai.com/add-phone")
}
