package service

import "context"

const (
	OpenAILoginToOAuthInvalidAccountReason             = "OPENAI_LOGIN_TO_OAUTH_INVALID_ACCOUNT"
	OpenAILoginToOAuthSessionMissingReason             = "OPENAI_LOGIN_TO_OAUTH_SESSION_MISSING"
	OpenAILoginToOAuthAuthorizationFailedReason        = "OPENAI_LOGIN_TO_OAUTH_AUTHORIZATION_FAILED"
	OpenAILoginToOAuthCallbackNotReachedReason         = "OPENAI_LOGIN_TO_OAUTH_CALLBACK_NOT_REACHED"
	OpenAILoginToOAuthStateMismatchReason              = "OPENAI_LOGIN_TO_OAUTH_STATE_MISMATCH"
	OpenAILoginToOAuthTokenExchangeFailedReason        = "OPENAI_LOGIN_TO_OAUTH_TOKEN_EXCHANGE_FAILED"
	OpenAILoginToOAuthCloudflareChallengeReason        = "OPENAI_LOGIN_TO_OAUTH_CLOUDFLARE_CHALLENGE"
	OpenAILoginToOAuthPhoneVerificationRequiredReason  = "OPENAI_LOGIN_TO_OAUTH_PHONE_VERIFICATION_REQUIRED"
	OpenAILoginToOAuthMFAChallengeRequiredReason       = "OPENAI_LOGIN_TO_OAUTH_MFA_CHALLENGE_REQUIRED"
	OpenAILoginToOAuthUpdateFailedReason               = "OPENAI_LOGIN_TO_OAUTH_UPDATE_FAILED"
	OpenAILoginToOAuthOTPMailboxRequiredReason         = "OPENAI_LOGIN_TO_OAUTH_OTP_MAILBOX_REQUIRED"
	OpenAILoginToOAuthOTPFailedReason                  = "OPENAI_LOGIN_TO_OAUTH_OTP_FAILED"
	OpenAILoginToOAuthForceOTPFailedReason             = "OPENAI_LOGIN_TO_OAUTH_FORCE_OTP_FAILED"
	OpenAILoginToOAuthWorkspaceSelectionRequiredReason = "OPENAI_LOGIN_TO_OAUTH_WORKSPACE_SELECTION_REQUIRED"
)

type OpenAILoginToOAuthInput struct {
	LoginMethod string                      `json:"login_method,omitempty"`
	Email       string                      `json:"email,omitempty"`
	TOTPSecret  string                      `json:"totp_secret,omitempty"`
	TOTPMode    string                      `json:"totp_mode,omitempty"`
	AccountID   int64                       `json:"-"`
	ProxyID     *int64                      `json:"proxy_id,omitempty"`
	Profile     *OpenAIAccountProfileInput  `json:"profile,omitempty"`
	Password    *OpenAIAccountPasswordInput `json:"password,omitempty"`
	ClientID    string                      `json:"client_id,omitempty"`
}

type OpenAILoginCreateOAuthInput struct {
	OAuthFlow      string                      `json:"oauth_flow,omitempty"`
	AccountID      int64                       `json:"account_id,omitempty"`
	CreateShadow   *SIWCCreateShadowInput      `json:"create_shadow,omitempty"`
	AdminID        int64                       `json:"-"`
	LoginMethod    string                      `json:"login_method,omitempty"`
	TOTPSecret     string                      `json:"totp_secret,omitempty"`
	TOTPMode       string                      `json:"totp_mode,omitempty"`
	Email          string                      `json:"email"`
	MailProviderID int64                       `json:"mail_provider_id"`
	MailboxID      int64                       `json:"mailbox_id,omitempty"`
	ProxyID        *int64                      `json:"proxy_id,omitempty"`
	OAuthProxyID   *int64                      `json:"oauth_proxy_id,omitempty"`
	Name           string                      `json:"name"`
	Concurrency    int                         `json:"concurrency"`
	Priority       int                         `json:"priority"`
	GroupIDs       []int64                     `json:"group_ids"`
	Extra          map[string]any              `json:"extra,omitempty"`
	Profile        *OpenAIAccountProfileInput  `json:"profile,omitempty"`
	Password       *OpenAIAccountPasswordInput `json:"password,omitempty"`
	ClientID       string                      `json:"client_id,omitempty"`
}

type OpenAILoginReauthorizeOAuthInput struct {
	OAuthFlow             string                      `json:"oauth_flow,omitempty"`
	AdminID               int64                       `json:"-"`
	LoginMethod           string                      `json:"login_method,omitempty"`
	TOTPSecret            string                      `json:"totp_secret,omitempty"`
	TOTPMode              string                      `json:"totp_mode,omitempty"`
	AccountID             int64                       `json:"account_id"`
	Email                 string                      `json:"email"`
	MailProviderID        int64                       `json:"mail_provider_id"`
	MailboxID             int64                       `json:"mailbox_id,omitempty"`
	IgnoreStoredMailboxID bool                        `json:"ignore_stored_mailbox_id,omitempty"`
	ProxyID               *int64                      `json:"proxy_id,omitempty"`
	OAuthProxyID          *int64                      `json:"oauth_proxy_id,omitempty"`
	Profile               *OpenAIAccountProfileInput  `json:"profile,omitempty"`
	Password              *OpenAIAccountPasswordInput `json:"password,omitempty"`
	ClientID              string                      `json:"client_id,omitempty"`
}

type OpenAIWorkspaceOption struct {
	ID                    string `json:"id"`
	Name                  string `json:"name,omitempty"`
	DisplayName           string `json:"display_name,omitempty"`
	Email                 string `json:"email,omitempty"`
	Kind                  string `json:"kind,omitempty"`
	ProfilePictureAltText string `json:"profile_picture_alt_text,omitempty"`
}

type OpenAIWorkspaceSelectionProvider interface {
	WaitForOpenAIWorkspaceSelection(ctx context.Context, options []OpenAIWorkspaceOption) (string, error)
}

// OpenAIWorkspaceSelectionValidator checks unattended selections before contacting upstream.
type OpenAIWorkspaceSelectionValidator interface {
	ValidateOpenAIWorkspaceSelection(ctx context.Context, workspaceID string) error
}

type OpenAIEmailOTPManualProvider interface {
	WaitForOpenAIEmailOTP(ctx context.Context) (string, error)
}

type OpenAITOTPManualProvider interface {
	WaitForOpenAITOTP(ctx context.Context) (string, error)
}

type OpenAILoginToOAuthAuthorizeInput struct {
	OAuthFlow    string
	AgentName    string
	ClientID     string
	LoginMethod  string
	TOTPSecret   string
	TOTPMode     string
	TOTPProvider OpenAITOTPManualProvider
	Credential   *OpenAILoginSessionCredential
	AuthURL      string
	State        string
	RedirectURI  string
	ProxyURL     string

	Email             string
	MailProviderID    int64
	MailProvider      *MailCodeProvider
	MailboxID         int64
	Mailbox           string
	Profile           *OpenAIAccountProfileInput
	Password          *OpenAIAccountPasswordInput
	CreatedPassword   *string `json:"-"`
	WorkspaceSelector OpenAIWorkspaceSelectionProvider
	ManualOTPProvider OpenAIEmailOTPManualProvider
}

type OpenAILoginToOAuthAuthorizeResult struct {
	Code               string
	State              string
	RedirectURL        string
	CandidateClientIDs []string
}

type OpenAILoginToOAuthClient interface {
	AuthorizeOAuthFromLoginSession(ctx context.Context, input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error)
}
