package service

import (
	"context"
	"time"
)

const (
	MailCodeProviderTypeInbucket = "inbucket"
	MailCodeProviderTypeOutlook  = "outlook"
	MailCodeProviderTypeIMAP     = "imap"

	MailCodeMailboxStatusActive   = "active"
	MailCodeMailboxStatusDisabled = "disabled"
)

// MailCodeProvider describes a mailbox/OTP provider used by login accounts.
type MailCodeProvider struct {
	ID        int64
	Name      string
	Type      string
	Enabled   bool
	IsDefault bool
	Config    map[string]any
	CreatedAt time.Time
	UpdatedAt time.Time
}

// MailCodeMailbox is one imported mailbox address from a mail code provider.
type MailCodeMailbox struct {
	ID             int64
	ProviderID     int64
	ProviderType   string         `json:"-"`
	Credentials    map[string]any `json:"-"`
	Email          string
	Mailbox        string
	Status         string
	Notes          *string
	BoundAccountID *int64
	BoundAccount   *MailCodeMailboxBoundAccount
	LastSeenAt     *time.Time
	Metadata       map[string]any
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// MailCodeMailboxBoundAccount is a lightweight account projection for mailbox binding displays.
type MailCodeMailboxBoundAccount struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Type     string `json:"type"`
}

type MailCodeProviderInput struct {
	Name      string
	Type      string
	Enabled   *bool
	IsDefault bool
	Config    map[string]any
}

type MailCodeMailboxInput struct {
	Credentials map[string]any
	Email       string
	Mailbox     string
	Status      string
	Notes       *string
	Metadata    map[string]any
}

type MailCodeMailboxImportInput struct {
	Items []MailCodeMailboxInput
}

type MailCodeMailboxImportResult struct {
	Created   int64                 `json:"created"`
	Skipped   int64                 `json:"skipped"`
	Updated   int64                 `json:"updated"`
	Mailboxes []MailCodeMailbox     `json:"mailboxes"`
	Errors    []MailCodeImportError `json:"errors,omitempty"`
}

type MailCodeProviderRepository interface {
	Create(ctx context.Context, provider *MailCodeProvider) error
	List(ctx context.Context) ([]MailCodeProvider, error)
	GetByID(ctx context.Context, id int64) (*MailCodeProvider, error)
	GetDefault(ctx context.Context) (*MailCodeProvider, error)
	Update(ctx context.Context, provider *MailCodeProvider) error
	Delete(ctx context.Context, id int64) error
	SetDefault(ctx context.Context, id int64) error
}

type MailCodeMailboxRepository interface {
	Create(ctx context.Context, mailbox *MailCodeMailbox) error
	ListByProviderID(ctx context.Context, providerID int64) ([]MailCodeMailbox, error)
	GetByID(ctx context.Context, id int64) (*MailCodeMailbox, error)
	GetByProviderAndID(ctx context.Context, providerID, mailboxID int64) (*MailCodeMailbox, error)
	GetByProviderAndEmail(ctx context.Context, providerID int64, email string) (*MailCodeMailbox, error)
	GetByProviderAndMailbox(ctx context.Context, providerID int64, mailbox string) (*MailCodeMailbox, error)
	GetByBoundAccountID(ctx context.Context, accountID int64) (*MailCodeMailbox, error)
	Update(ctx context.Context, mailbox *MailCodeMailbox) error
	Delete(ctx context.Context, id int64) error
	BindAccount(ctx context.Context, mailboxID, accountID int64) error
	UnbindAccount(ctx context.Context, accountID int64) error
}

// MailCodeMailboxCredentialsRepository isolates credential writes from ordinary mailbox edits.
// UpdateCredentials applies only nonempty whitelisted fields; refresh-token rotation is conditional.
type MailCodeMailboxCredentialsRepository interface {
	UpdateCredentials(ctx context.Context, providerID, mailboxID int64, credentials map[string]any) error
	UpdateOutlookRefreshToken(ctx context.Context, providerID, mailboxID int64, expectedClientID, expectedRefreshToken, newRefreshToken string) (bool, error)
}

type MailCodeImportError struct {
	Line    int    `json:"line,omitempty"`
	Email   string `json:"email,omitempty"`
	Mailbox string `json:"mailbox,omitempty"`
	Error   string `json:"error"`
}

type MailCodeMessageSummary struct {
	ID      string         `json:"id"`
	From    string         `json:"from"`
	To      []string       `json:"to"`
	Subject string         `json:"subject"`
	Date    *time.Time     `json:"date,omitempty"`
	Size    int64          `json:"size,omitempty"`
	Seen    bool           `json:"seen,omitempty"`
	Raw     map[string]any `json:"raw,omitempty"`
}

type MailCodeMessage struct {
	MailCodeMessageSummary
	Text       string         `json:"text,omitempty"`
	HTML       string         `json:"html,omitempty"`
	RawMessage map[string]any `json:"raw_message,omitempty"`
}

type MailCodeOTPResult struct {
	Code      string            `json:"code"`
	MessageID string            `json:"message_id"`
	Message   *MailCodeMessage  `json:"message,omitempty"`
	Provider  *MailCodeProvider `json:"-"`
	Mailbox   *MailCodeMailbox  `json:"-"`
}

// MailCodeMailboxTester checks a mailbox without consuming an OTP or changing message state.
type MailCodeMailboxTester interface {
	TestMailbox(ctx context.Context, provider *MailCodeProvider, mailbox string) error
}

// MailCodeFetcher abstracts provider-specific mailbox APIs.
type MailCodeFetcher interface {
	ListMessages(ctx context.Context, provider *MailCodeProvider, mailbox string) ([]MailCodeMessageSummary, error)
	GetMessage(ctx context.Context, provider *MailCodeProvider, mailbox, messageID string) (*MailCodeMessage, error)
	WaitForOpenAICode(ctx context.Context, provider *MailCodeProvider, mailbox string, since time.Time) (*MailCodeOTPResult, error)
	Test(ctx context.Context, provider *MailCodeProvider) error
}
