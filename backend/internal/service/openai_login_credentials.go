package service

import (
	"context"
	"encoding/base32"
	"net/http"
	"net/mail"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	openaipkg "github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

type openAILoginCredentials struct{ Email, Password, TOTPSecret, TOTPMode, LoginMethod string }

// The submitted email can change before authentication succeeds. Token reuse must
// rely on an independently recorded successful identity, not on login inputs.
func openAILoginAuthorizedEmail(account *Account) string {
	if account == nil {
		return ""
	}
	if email := normalizeOpenAILoginEmail(account.GetCredential("authorized_email")); email != "" {
		return email
	}
	tokens := []string{account.GetCredential("id_token"), account.GetCredential("access_token")}
	if credential := openAILoginSessionCredentialFromCredentials(account.Credentials); credential != nil {
		tokens = append(tokens, credential.AccessToken)
	}
	authorizedEmail := ""
	for _, token := range tokens {
		if claims, err := openaipkg.DecodeIDToken(token); err == nil && claims != nil {
			if info := claims.GetUserInfo(); info != nil {
				if email := normalizeOpenAILoginEmail(info.Email); email != "" {
					if authorizedEmail != "" && authorizedEmail != email {
						return ""
					}
					authorizedEmail = email
				}
			}
		}
	}
	return authorizedEmail
}

func normalizeOpenAILoginCredentials(method, email string, password *OpenAIAccountPasswordInput, secret, mode string, account *Account) (*openAILoginCredentials, error) {
	if method == "" {
		method = OpenAILoginMethodEmailOTP
	}
	if method != OpenAILoginMethodEmailOTP && method != OpenAILoginMethodPasswordTOTP {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_METHOD", "unsupported login method")
	}
	if mode == "" {
		mode = "auto"
	}
	if mode != "auto" && mode != "manual" {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_TOTP_MODE", "unsupported TOTP mode")
	}
	result := &openAILoginCredentials{Email: normalizeOpenAILoginEmail(email), LoginMethod: method, TOTPMode: mode}
	if account != nil {
		oldEmail := normalizeOpenAILoginEmail(account.GetCredential("email"))
		if result.Email == "" {
			result.Email = oldEmail
		}
		if result.Email == oldEmail {
			result.Password = account.GetCredential("password")
			result.TOTPSecret = account.GetCredential("totp_secret")
		}
	}
	if result.Email != "" {
		address, err := mail.ParseAddress(result.Email)
		if err != nil || address.Address != result.Email {
			return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_EMAIL", "invalid email address")
		}
	}
	if password != nil && password.Password != "" {
		result.Password = password.Password
	}
	if secret != "" {
		secret = strings.ToUpper(strings.Join(strings.Fields(secret), ""))
		secret = strings.TrimRight(secret, "=")
		decoded, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
		if err != nil || len(decoded) == 0 {
			return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_TOTP_SECRET", "invalid Base32 TOTP secret")
		}
		result.TOTPSecret = secret
	}
	return result, nil
}

func (c *openAILoginCredentials) apply(credentials map[string]any) {
	credentials["email"] = c.Email
	if c.Password != "" {
		credentials["password"] = c.Password
	}
	if c.TOTPSecret != "" {
		credentials["totp_secret"] = c.TOTPSecret
	}
	credentials["login_method"] = c.LoginMethod
}

// Persist only submitted values. The repository resolves identity changes atomically.
func saveOpenAILoginInput(ctx context.Context, repo AccountRepository, account *Account, email string, password *OpenAIAccountPasswordInput, secret string) error {
	patch := map[string]any{}
	if strings.TrimSpace(email) != "" {
		patch["email"] = normalizeOpenAILoginEmail(email)
	}
	if password != nil && password.Password != "" {
		patch["password"] = password.Password
	}
	if secret != "" {
		patch["totp_secret"] = secret
	}
	if len(patch) == 0 {
		return nil
	}
	// Preserve independently verifiable legacy token identity before editing login inputs.
	if account.GetCredential("authorized_email") == "" {
		if authorizedEmail := openAILoginAuthorizedEmail(account); authorizedEmail != "" {
			previous := cloneOpenAIWebCredentials(account.Credentials)
			writer, ok := repo.(AccountLoginAuthorizedIdentityRepository)
			if !ok {
				return infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_CREDENTIAL_SAVE_UNAVAILABLE", "atomic login credential storage is unavailable")
			}
			if err := writer.InitializeAccountAuthorizedEmail(ctx, account.ID, authorizedEmail, previous); err != nil {
				return infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_CREDENTIAL_SAVE_FAILED", "failed to save authorized identity").WithCause(err)
			}
			fresh, err := repo.GetByID(ctx, account.ID)
			if err != nil {
				return err
			}
			if fresh != nil {
				account.Credentials = fresh.Credentials
			}
		}
	}
	writer, ok := repo.(AccountLoginCredentialsRepository)
	if !ok {
		return infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_CREDENTIAL_SAVE_UNAVAILABLE", "atomic login credential storage is unavailable")
	}
	if err := writer.UpdateLoginCredentials(ctx, account.ID, patch); err != nil {
		return infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_CREDENTIAL_SAVE_FAILED", "failed to save login credentials").WithCause(err)
	}
	fresh, err := repo.GetByID(ctx, account.ID)
	if err != nil {
		return err
	}
	if fresh != nil {
		account.Credentials = fresh.Credentials
	}
	return nil
}

func finalizeOpenAILoginAccount(ctx context.Context, repo AccountRepository, account *Account, expectedEmail string) error {
	if writer, ok := repo.(AccountLoginFinalizationRepository); ok {
		return writer.FinalizeAccountPreservingLogin(ctx, account, expectedEmail)
	}
	return updateOpenAILoginAccount(ctx, repo, account)
}

func compareAndSwapOpenAILoginAccount(ctx context.Context, repo AccountRepository, account *Account, expected map[string]any) error {
	if writer, ok := repo.(AccountLoginTokenSnapshotRepository); ok {
		return writer.CompareAndSwapAccountPreservingLogin(ctx, account, expected)
	}
	return updateOpenAILoginAccount(ctx, repo, account)
}

func updateOpenAILoginAccount(ctx context.Context, repo AccountRepository, account *Account) error {
	if writer, ok := repo.(interface {
		UpdateAccountPreservingLogin(context.Context, *Account) error
	}); ok {
		return writer.UpdateAccountPreservingLogin(ctx, account)
	}
	return repo.Update(ctx, account)
}

func prepareOpenAILoginCredentials(ctx context.Context, repo AccountRepository, account *Account, method, email string, password *OpenAIAccountPasswordInput, secret, mode string) (*openAILoginCredentials, error) {
	result, err := normalizeOpenAILoginCredentials(method, email, password, secret, mode, account)
	if err != nil {
		return nil, err
	}
	if account != nil && !account.IsOpenAISiwc() {
		normalizedSecret := ""
		if secret != "" {
			normalizedSecret = result.TOTPSecret
		}
		if err = saveOpenAILoginInput(ctx, repo, account, email, password, normalizedSecret); err != nil {
			return nil, err
		}
	}
	if result.LoginMethod != OpenAILoginMethodPasswordTOTP {
		return result, nil
	}
	missing := []string{}
	if result.Email == "" {
		missing = append(missing, "email")
	}
	if result.Password == "" {
		missing = append(missing, "password")
	}
	if len(missing) == 0 {
		return result, nil
	}
	accountID := int64(0)
	if account != nil {
		accountID = account.ID
	}
	supplied, err := WaitForOpenAILoginCredentials(ctx, accountID, missing)
	if err != nil {
		return nil, err
	}
	if supplied.TOTPMode == "" {
		supplied.TOTPMode = result.TOTPMode
	}
	result, err = normalizeOpenAILoginCredentials(method, supplied.Email, supplied.Password, supplied.TOTPSecret, supplied.TOTPMode, &Account{Credentials: map[string]any{"email": result.Email, "password": result.Password, "totp_secret": result.TOTPSecret}})
	if err != nil {
		return nil, err
	}
	if result.Email == "" || result.Password == "" {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_CREDENTIALS_REQUIRED", "email and password are required")
	}
	if account != nil && !account.IsOpenAISiwc() {
		normalizedSecret := ""
		if supplied.TOTPSecret != "" {
			normalizedSecret = result.TOTPSecret
		}
		if err = saveOpenAILoginInput(ctx, repo, account, supplied.Email, supplied.Password, normalizedSecret); err != nil {
			return nil, err
		}
	}
	return result, nil
}
