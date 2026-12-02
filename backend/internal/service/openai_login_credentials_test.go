package service

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAILoginCredentialsAuthorizedIdentityIsIndependent(t *testing.T) {
	account := &Account{Credentials: map[string]any{"email": "new@example.com"}}
	require.Empty(t, openAILoginAuthorizedEmail(account))
	token := func(email string) string {
		return "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString([]byte(`{"email":"`+email+`"}`)) + ".fixture"
	}
	account.Credentials["access_token"] = token("old@example.com")
	require.Equal(t, "old@example.com", openAILoginAuthorizedEmail(account))
	account.Credentials["id_token"] = token("other@example.com")
	require.Empty(t, openAILoginAuthorizedEmail(account))
	account.Credentials["authorized_email"] = "saved@example.com"
	require.Equal(t, "saved@example.com", openAILoginAuthorizedEmail(account))
}

func TestOpenAILoginCredentialsAuthorizedIdentitySurvivesChangedInputAndRefresh(t *testing.T) {
	for _, proven := range []bool{false, true} {
		t.Run(map[bool]string{false: "opaque", true: "legacy_jwt"}[proven], func(t *testing.T) {
			ctx := context.Background()
			svc, base, _, repo, _ := newOpenAILoginServiceForTest()
			oldToken := "opaque-old"
			expectedIdentity := ""
			if proven {
				oldToken = "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString([]byte(`{"email":"old@example.com"}`)) + ".fixture"
				expectedIdentity = "old@example.com"
			}
			account := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"email": "old@example.com", "access_token": oldToken, "password": "old-password", "login_method": OpenAILoginMethodPasswordTOTP, "session": map[string]any{"access_token": oldToken, "cookie_header": "fixture=cookie"}}}
			require.NoError(t, repo.Create(ctx, account))
			concurrent := cloneOpenAILoginToOAuthAccount(account)
			concurrent.Name = "admin-renamed"
			concurrent.Status = "disabled"
			concurrent.ErrorMessage = "admin-note"
			concurrent.Extra = map[string]any{"admin_flag": true}
			require.NoError(t, repo.Update(ctx, concurrent))
			_, err := prepareOpenAILoginCredentials(ctx, repo, account, OpenAILoginMethodPasswordTOTP, "new@example.com", &OpenAIAccountPasswordInput{Password: "new-password"}, "", "auto")
			require.NoError(t, err)
			saved, err := repo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			require.Equal(t, expectedIdentity, saved.GetCredential("authorized_email"))
			require.Equal(t, "admin-renamed", saved.Name)
			require.Equal(t, "disabled", saved.Status)
			require.Equal(t, "admin-note", saved.ErrorMessage)
			require.Equal(t, true, saved.Extra["admin_flag"])
			svc.loginClient = &passwordRefreshTestClient{fakeOpenAILoginClient: base, refresh: func() (*OpenAILoginSessionCredential, error) {
				return &OpenAILoginSessionCredential{AccessToken: "opaque-refreshed", CookieHeader: "fixture=cookie"}, nil
			}}
			_, err = svc.Refresh(ctx, OpenAILoginRefreshInput{AccountID: account.ID})
			require.NoError(t, err)
			saved, err = repo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			require.Equal(t, "new@example.com", saved.GetCredential("email"))
			require.Equal(t, "new-password", saved.GetCredential("password"))
			require.Equal(t, expectedIdentity, saved.GetCredential("authorized_email"))
		})
	}
}

func TestOpenAILoginCredentialsPreservePasswordAndNormalizeTOTP(t *testing.T) {
	c, err := normalizeOpenAILoginCredentials("password_totp", " Person@example.com ", &OpenAIAccountPasswordInput{Password: "  p a s s  "}, " jbsw y3dp ehpk 3pxp= ", "", nil)
	require.NoError(t, err)
	require.Equal(t, "  p a s s  ", c.Password)
	require.Equal(t, "JBSWY3DPEHPK3PXP", c.TOTPSecret)
	require.Equal(t, "auto", c.TOTPMode)
}
func TestOpenAILoginCredentialsIdentityChange(t *testing.T) {
	account := &Account{Credentials: map[string]any{"email": "old@example.com", "password": "old-pass", "totp_secret": "JBSWY3DPEHPK3PXP"}}
	c, err := normalizeOpenAILoginCredentials("password_totp", "new@example.com", nil, "", "manual", account)
	require.NoError(t, err)
	require.Empty(t, c.Password)
	require.Empty(t, c.TOTPSecret)
	c, err = normalizeOpenAILoginCredentials("password_totp", "", &OpenAIAccountPasswordInput{}, "", "manual", account)
	require.NoError(t, err)
	require.Equal(t, "old-pass", c.Password)
	require.Equal(t, "JBSWY3DPEHPK3PXP", c.TOTPSecret)
	require.Equal(t, "manual", c.TOTPMode)
}
func TestOpenAILoginCredentialsReadLegacySessionForSameIdentity(t *testing.T) {
	const password = "  synthetic legacy password  "
	const totp = "JBSWY3DPEHPK3PXP"
	account := &Account{Credentials: map[string]any{
		"session": map[string]any{"email": "legacy@example.test", "password": password, "totp_secret": totp},
	}}
	c, err := normalizeOpenAILoginCredentials(OpenAILoginMethodPasswordTOTP, "", nil, "", "auto", account)
	require.NoError(t, err)
	require.Equal(t, "legacy@example.test", c.Email)
	require.True(t, password == c.Password, "legacy password was not resolved")
	require.True(t, totp == c.TOTPSecret, "legacy TOTP seed was not resolved")

	c, err = normalizeOpenAILoginCredentials(OpenAILoginMethodPasswordTOTP, "other@example.test", nil, "", "auto", account)
	require.NoError(t, err)
	require.Empty(t, c.Password)
	require.Empty(t, c.TOTPSecret)

	account.Credentials["password"] = ""
	c, err = normalizeOpenAILoginCredentials(OpenAILoginMethodPasswordTOTP, "legacy@example.test", nil, "", "auto", account)
	require.NoError(t, err)
	require.Empty(t, c.Password)

	delete(account.Credentials, "password")
	account.Credentials["email"] = "other@example.test"
	c, err = normalizeOpenAILoginCredentials(OpenAILoginMethodPasswordTOTP, "", nil, "", "auto", account)
	require.NoError(t, err)
	require.Equal(t, "other@example.test", c.Email)
	require.Empty(t, c.Password)
	require.Empty(t, c.TOTPSecret)
}

func TestOpenAILoginCredentialsValidate(t *testing.T) {
	for _, tc := range []struct{ method, email, secret, mode string }{{method: "invalid"}, {email: "display <mail@example.com>"}, {secret: "!invalid"}, {mode: "invalid"}} {
		_, err := normalizeOpenAILoginCredentials(tc.method, tc.email, nil, tc.secret, tc.mode, nil)
		require.Error(t, err)
	}
	c, err := normalizeOpenAILoginCredentials("", "", nil, "", "", nil)
	require.NoError(t, err)
	require.Equal(t, OpenAILoginMethodEmailOTP, c.LoginMethod)
}
