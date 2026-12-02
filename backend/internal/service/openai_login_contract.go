package service

import (
	"context"
	"time"
)

type OpenAIPasswordLoginInput struct {
	Email, Password, TOTPSecret, TOTPMode, ProxyURL string
	ManualOTPProvider                               OpenAIEmailOTPManualProvider
	TOTPProvider                                    OpenAITOTPManualProvider
	WorkspaceSelector                               OpenAIWorkspaceSelectionProvider
}

type OpenAIPasswordLoginClient interface {
	LoginWithPassword(ctx context.Context, input OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error)
}

const (
	OpenAILoginMethodEmailOTP          = "email_otp"
	OpenAILoginMethodPasswordTOTP      = "password_totp"
	OpenAILoginMethodCodexImport       = "codex_import"
	OpenAILoginErrorCodeReauthRequired = "REAUTH_REQUIRED"
)

type OpenAIAccountProfileInput struct {
	Name      string `json:"name,omitempty"`
	Birthdate string `json:"birthdate,omitempty"`
}

type OpenAIAccountPasswordInput struct {
	Password string `json:"password,omitempty"`
}

type OpenAILoginStartInput struct {
	ClientID       string                      `json:"client_id,omitempty"`
	LoginMethod    string                      `json:"login_method,omitempty"`
	TOTPSecret     string                      `json:"totp_secret,omitempty"`
	TOTPMode       string                      `json:"totp_mode,omitempty"`
	Email          string                      `json:"email"`
	MailProviderID int64                       `json:"mail_provider_id"`
	MailboxID      int64                       `json:"mailbox_id,omitempty"`
	ProxyID        *int64                      `json:"proxy_id,omitempty"`
	Profile        *OpenAIAccountProfileInput  `json:"profile,omitempty"`
	Password       *OpenAIAccountPasswordInput `json:"password,omitempty"`
}

type OpenAILoginCreateInput struct {
	LoginMethod    string                      `json:"login_method,omitempty"`
	TOTPSecret     string                      `json:"totp_secret,omitempty"`
	TOTPMode       string                      `json:"totp_mode,omitempty"`
	Email          string                      `json:"email"`
	MailProviderID int64                       `json:"mail_provider_id"`
	MailboxID      int64                       `json:"mailbox_id,omitempty"`
	ProxyID        *int64                      `json:"proxy_id,omitempty"`
	OAuthProxyID   *int64                      `json:"oauth_proxy_id,omitempty"`
	ClientID       string                      `json:"client_id,omitempty"`
	Name           string                      `json:"name"`
	Concurrency    int                         `json:"concurrency"`
	Priority       int                         `json:"priority"`
	GroupIDs       []int64                     `json:"group_ids"`
	Extra          map[string]any              `json:"extra,omitempty"`
	Profile        *OpenAIAccountProfileInput  `json:"profile,omitempty"`
	Password       *OpenAIAccountPasswordInput `json:"password,omitempty"`
}

type OpenAILoginReauthorizeInput struct {
	LoginMethod    string                      `json:"login_method,omitempty"`
	Password       *OpenAIAccountPasswordInput `json:"password,omitempty"`
	TOTPSecret     string                      `json:"totp_secret,omitempty"`
	TOTPMode       string                      `json:"totp_mode,omitempty"`
	AccountID      int64                       `json:"account_id"`
	Email          string                      `json:"email"`
	MailProviderID int64                       `json:"mail_provider_id"`
	MailboxID      *int64                      `json:"mailbox_id,omitempty"`
	ProxyID        *int64                      `json:"proxy_id,omitempty"`
	OAuthProxyID   *int64                      `json:"oauth_proxy_id,omitempty"`
	ClientID       string                      `json:"client_id,omitempty"`
}

type OpenAILoginStartResult struct {
	LoginSessionID string    `json:"login_session_id"`
	Email          string    `json:"email"`
	MailProviderID int64     `json:"mail_provider_id"`
	MailboxID      int64     `json:"mailbox_id"`
	ExpiresAt      time.Time `json:"expires_at"`
	Status         string    `json:"status"`
}

type OpenAILoginCompleteInput struct {
	LoginSessionID string                      `json:"login_session_id"`
	Name           string                      `json:"name"`
	ProxyID        *int64                      `json:"proxy_id,omitempty"`
	ClientID       string                      `json:"client_id,omitempty"`
	Concurrency    int                         `json:"concurrency"`
	Priority       int                         `json:"priority"`
	GroupIDs       []int64                     `json:"group_ids"`
	Extra          map[string]any              `json:"extra,omitempty"`
	Profile        *OpenAIAccountProfileInput  `json:"profile,omitempty"`
	Password       *OpenAIAccountPasswordInput `json:"password,omitempty"`
}

type OpenAILoginRefreshInput struct {
	AccountID      int64  `json:"account_id"`
	MailProviderID *int64 `json:"mail_provider_id,omitempty"`
	MailboxID      *int64 `json:"mailbox_id,omitempty"`
	ProxyID        *int64 `json:"proxy_id,omitempty"`
}

type OpenAILoginSessionCredential struct {
	AuthorizedEmail       string              `json:"-"`
	AccessToken           string              `json:"access_token,omitempty"`
	RefreshToken          string              `json:"refresh_token,omitempty"`
	ExpiresAt             string              `json:"expires_at,omitempty"`
	ClientID              string              `json:"client_id,omitempty"`
	Cookies               []OpenAILoginCookie `json:"cookies,omitempty"`
	CookieHeader          string              `json:"cookie_header,omitempty"`
	SavedAt               string              `json:"saved_at,omitempty"`
	Password              string              `json:"password,omitempty"`
	PlanType              string              `json:"plan_type,omitempty"`
	SubscriptionExpiresAt string              `json:"subscription_expires_at,omitempty"`
	ChatGPTAccountID      string              `json:"chatgpt_account_id,omitempty"`
	ChatGPTUserID         string              `json:"chatgpt_user_id,omitempty"`
	OrganizationID        string              `json:"organization_id,omitempty"`
}

type OpenAILoginCookie struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Domain   string `json:"domain,omitempty"`
	Path     string `json:"path,omitempty"`
	Secure   bool   `json:"secure,omitempty"`
	HTTPOnly bool   `json:"http_only,omitempty"`
}

type OpenAILoginSubmitOTPInput struct {
	ChallengeID      string `json:"challenge_id,omitempty"`
	VerificationType string `json:"verification_type,omitempty"`
	SessionID        string `json:"session_id"`
	Code             string `json:"code"`
}
