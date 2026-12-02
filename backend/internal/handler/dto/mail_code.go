package dto

import (
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

type MailCodeProvider struct {
	ID        int64          `json:"id"`
	Name      string         `json:"name"`
	Type      string         `json:"type"`
	Enabled   bool           `json:"enabled"`
	IsDefault bool           `json:"is_default"`
	Config    map[string]any `json:"config"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

type MailCodeMailbox struct {
	CredentialsConfigured bool                         `json:"credentials_configured"`
	OAuthClientID         string                       `json:"oauth_client_id"`
	IMAPUsername          string                       `json:"imap_username"`
	ID                    int64                        `json:"id"`
	ProviderID            int64                        `json:"provider_id"`
	Email                 string                       `json:"email"`
	Mailbox               string                       `json:"mailbox"`
	Status                string                       `json:"status"`
	Notes                 *string                      `json:"notes,omitempty"`
	BoundAccountID        *int64                       `json:"bound_account_id,omitempty"`
	BoundAccount          *MailCodeMailboxBoundAccount `json:"bound_account,omitempty"`
	LastSeenAt            *time.Time                   `json:"last_seen_at,omitempty"`
	Metadata              map[string]any               `json:"metadata"`
	CreatedAt             time.Time                    `json:"created_at"`
	UpdatedAt             time.Time                    `json:"updated_at"`
}

type MailCodeMailboxBoundAccount struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Type     string `json:"type"`
}

type MailCodeMailboxImportResult struct {
	Created   int64                         `json:"created"`
	Skipped   int64                         `json:"skipped"`
	Updated   int64                         `json:"updated"`
	Mailboxes []MailCodeMailbox             `json:"mailboxes"`
	Errors    []service.MailCodeImportError `json:"errors,omitempty"`
}

func MailCodeProviderFromService(provider *service.MailCodeProvider) *MailCodeProvider {
	if provider == nil {
		return nil
	}
	return &MailCodeProvider{
		ID:        provider.ID,
		Name:      provider.Name,
		Type:      provider.Type,
		Enabled:   provider.Enabled,
		IsDefault: provider.IsDefault,
		Config:    redactMailCodeConfig(provider.Config),
		CreatedAt: provider.CreatedAt,
		UpdatedAt: provider.UpdatedAt,
	}
}

func MailCodeMailboxFromService(mailbox *service.MailCodeMailbox) *MailCodeMailbox {
	if mailbox == nil {
		return nil
	}
	providerType := mailbox.ProviderType
	if providerType == "" {
		providerType = service.MailCodeProviderTypeInbucket
	}
	out := &MailCodeMailbox{
		CredentialsConfigured: service.MailCodeMailboxCredentialsConfigured(providerType, mailbox.Credentials),
		ID:                    mailbox.ID,
		ProviderID:            mailbox.ProviderID,
		Email:                 mailbox.Email,
		Mailbox:               mailbox.Mailbox,
		Status:                mailbox.Status,
		Notes:                 mailbox.Notes,
		BoundAccountID:        mailbox.BoundAccountID,
		LastSeenAt:            mailbox.LastSeenAt,
		Metadata:              redactMailCodeConfig(mailbox.Metadata),
		CreatedAt:             mailbox.CreatedAt,
		UpdatedAt:             mailbox.UpdatedAt,
	}
	switch providerType {
	case service.MailCodeProviderTypeOutlook:
		out.OAuthClientID, _ = mailbox.Credentials["client_id"].(string)
	case service.MailCodeProviderTypeIMAP:
		out.IMAPUsername, _ = mailbox.Credentials["username"].(string)
	}
	if mailbox.BoundAccount != nil {
		out.BoundAccount = &MailCodeMailboxBoundAccount{
			ID:       mailbox.BoundAccount.ID,
			Name:     mailbox.BoundAccount.Name,
			Platform: mailbox.BoundAccount.Platform,
			Type:     mailbox.BoundAccount.Type,
		}
	}
	return out
}

func MailCodeMailboxImportResultFromService(result *service.MailCodeMailboxImportResult) *MailCodeMailboxImportResult {
	if result == nil {
		return nil
	}
	mailboxes := make([]MailCodeMailbox, 0, len(result.Mailboxes))
	for i := range result.Mailboxes {
		mailboxes = append(mailboxes, *MailCodeMailboxFromService(&result.Mailboxes[i]))
	}
	return &MailCodeMailboxImportResult{
		Created:   result.Created,
		Skipped:   result.Skipped,
		Updated:   result.Updated,
		Mailboxes: mailboxes,
		Errors:    result.Errors,
	}
}

func redactMailCodeConfig(config map[string]any) map[string]any {
	if len(config) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(config))
	for key, value := range config {
		if mailCodeConfigKeyIsSensitive(key) {
			continue
		}
		out[key] = redactMailCodeValue(value)
	}
	return out
}

func redactMailCodeValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return redactMailCodeConfig(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = redactMailCodeValue(item)
		}
		return out
	default:
		return value
	}
}

func mailCodeConfigKeyIsSensitive(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	if strings.Contains(normalized, "secret") || strings.Contains(normalized, "password") || strings.Contains(normalized, "token") {
		return true
	}
	return normalized == "api_key" || normalized == "apikey" || normalized == "credentials"
}

func cloneMailCodeMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}
