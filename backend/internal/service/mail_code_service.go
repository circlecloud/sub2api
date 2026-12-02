package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/mail"
	"net/url"
	"strconv"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var (
	ErrMailCodeProviderNotFound      = infraerrors.NotFound("MAIL_CODE_PROVIDER_NOT_FOUND", "mail code provider not found")
	ErrMailCodeProviderInvalid       = infraerrors.BadRequest("MAIL_CODE_PROVIDER_INVALID", "mail code provider input is invalid")
	ErrMailCodeProviderAlreadyExists = infraerrors.Conflict("MAIL_CODE_PROVIDER_ALREADY_EXISTS", "mail code provider already exists")
	ErrMailCodeProviderUnavailable   = infraerrors.ServiceUnavailable("MAIL_CODE_PROVIDER_UNAVAILABLE", "mail code provider is unavailable")

	ErrMailCodeMailboxNotFound      = infraerrors.NotFound("MAIL_CODE_MAILBOX_NOT_FOUND", "mail code mailbox not found")
	ErrMailCodeMailboxInvalid       = infraerrors.BadRequest("MAIL_CODE_MAILBOX_INVALID", "mail code mailbox input is invalid")
	ErrMailCodeMailboxAlreadyExists = infraerrors.Conflict("MAIL_CODE_MAILBOX_ALREADY_EXISTS", "mail code mailbox already exists")
	ErrMailCodeAccountAlreadyBound  = infraerrors.Conflict("MAIL_CODE_ACCOUNT_ALREADY_BOUND", "account is already bound to a mail code mailbox")
	ErrMailCodeFetcherUnavailable   = infraerrors.ServiceUnavailable("MAIL_CODE_FETCHER_UNAVAILABLE", "mail code fetcher is unavailable")
)

// MailCodeService coordinates provider/mailbox management and provider-specific message APIs.
type MailCodeService struct {
	providerRepo MailCodeProviderRepository
	mailboxRepo  MailCodeMailboxRepository
	fetcher      MailCodeFetcher
}

func NewMailCodeService(providerRepo MailCodeProviderRepository, mailboxRepo MailCodeMailboxRepository, fetcher MailCodeFetcher) *MailCodeService {
	return &MailCodeService{
		providerRepo: providerRepo,
		mailboxRepo:  mailboxRepo,
		fetcher:      fetcher,
	}
}

func (s *MailCodeService) CreateProvider(ctx context.Context, input MailCodeProviderInput) (*MailCodeProvider, error) {
	if s == nil || s.providerRepo == nil {
		return nil, ErrMailCodeProviderUnavailable
	}
	name := strings.TrimSpace(input.Name)
	providerType := strings.ToLower(strings.TrimSpace(input.Type))
	if name == "" || providerType == "" {
		return nil, ErrMailCodeProviderInvalid.WithMetadata(map[string]string{"reason": "name and type are required"})
	}

	config, err := normalizeMailCodeProviderConfig(providerType, input.Config)
	if err != nil {
		return nil, err
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	provider := &MailCodeProvider{
		Name:      name,
		Type:      providerType,
		Enabled:   enabled,
		IsDefault: false,
		Config:    config,
	}
	if err := s.providerRepo.Create(ctx, provider); err != nil {
		return nil, fmt.Errorf("create mail code provider: %w", err)
	}
	if input.IsDefault {
		if err := s.providerRepo.SetDefault(ctx, provider.ID); err != nil {
			return nil, fmt.Errorf("set default mail code provider: %w", err)
		}
		provider.IsDefault = true
	}
	return provider, nil
}

func (s *MailCodeService) ListProviders(ctx context.Context) ([]MailCodeProvider, error) {
	if s == nil || s.providerRepo == nil {
		return nil, ErrMailCodeProviderUnavailable
	}
	providers, err := s.providerRepo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list mail code providers: %w", err)
	}
	return providers, nil
}

func (s *MailCodeService) GetProvider(ctx context.Context, id int64) (*MailCodeProvider, error) {
	if s == nil || s.providerRepo == nil {
		return nil, ErrMailCodeProviderUnavailable
	}
	if id <= 0 {
		return nil, ErrMailCodeProviderInvalid.WithMetadata(map[string]string{"reason": "provider id must be positive"})
	}
	provider, err := s.providerRepo.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get mail code provider: %w", err)
	}
	return provider, nil
}

func (s *MailCodeService) GetDefaultProvider(ctx context.Context) (*MailCodeProvider, error) {
	if s == nil || s.providerRepo == nil {
		return nil, ErrMailCodeProviderUnavailable
	}
	provider, err := s.providerRepo.GetDefault(ctx)
	if err != nil {
		return nil, fmt.Errorf("get default mail code provider: %w", err)
	}
	return provider, nil
}

func (s *MailCodeService) UpdateProvider(ctx context.Context, id int64, input MailCodeProviderInput) (*MailCodeProvider, error) {
	provider, err := s.GetProvider(ctx, id)
	if err != nil {
		return nil, err
	}

	if name := strings.TrimSpace(input.Name); name != "" {
		provider.Name = name
	}
	if providerType := strings.ToLower(strings.TrimSpace(input.Type)); providerType != "" && providerType != provider.Type {
		if s.mailboxRepo == nil {
			return nil, ErrMailCodeProviderUnavailable
		}
		mailboxes, err := s.mailboxRepo.ListByProviderID(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("check mail code provider mailboxes: %w", err)
		}
		if len(mailboxes) != 0 {
			return nil, ErrMailCodeProviderInvalid.WithMetadata(map[string]string{"reason": "provider type cannot change while mailboxes exist"})
		}
		provider.Type = providerType
	}
	if input.Enabled != nil {
		provider.Enabled = *input.Enabled
	}
	if input.Config != nil {
		provider.Config = cloneMap(input.Config)
	}
	provider.Config, err = normalizeMailCodeProviderConfig(provider.Type, provider.Config)
	if err != nil {
		return nil, err
	}

	wantDefault := input.IsDefault
	if wantDefault && !provider.IsDefault {
		// SetDefault is performed after the field update to avoid tripping the partial unique index.
		provider.IsDefault = false
	}

	if err := s.providerRepo.Update(ctx, provider); err != nil {
		return nil, fmt.Errorf("update mail code provider: %w", err)
	}
	if wantDefault {
		if err := s.providerRepo.SetDefault(ctx, id); err != nil {
			return nil, fmt.Errorf("set default mail code provider: %w", err)
		}
		provider, err = s.providerRepo.GetByID(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("reload mail code provider: %w", err)
		}
	}
	return provider, nil
}

func (s *MailCodeService) DeleteProvider(ctx context.Context, id int64) error {
	if _, err := s.GetProvider(ctx, id); err != nil {
		return err
	}
	if err := s.providerRepo.Delete(ctx, id); err != nil {
		return fmt.Errorf("delete mail code provider: %w", err)
	}
	return nil
}

func (s *MailCodeService) SetDefaultProvider(ctx context.Context, id int64) (*MailCodeProvider, error) {
	if _, err := s.GetProvider(ctx, id); err != nil {
		return nil, err
	}
	if err := s.providerRepo.SetDefault(ctx, id); err != nil {
		return nil, fmt.Errorf("set default mail code provider: %w", err)
	}
	return s.providerRepo.GetByID(ctx, id)
}

func (s *MailCodeService) TestProvider(ctx context.Context, id int64) error {
	provider, err := s.GetProvider(ctx, id)
	if err != nil {
		return err
	}
	if s.fetcher == nil {
		return ErrMailCodeFetcherUnavailable
	}
	if err := s.fetcher.Test(ctx, provider); err != nil {
		return fmt.Errorf("test mail code provider: %w", err)
	}
	return nil
}

func (s *MailCodeService) ListMailboxes(ctx context.Context, providerID int64) ([]MailCodeMailbox, error) {
	if s == nil || s.mailboxRepo == nil {
		return nil, ErrMailCodeProviderUnavailable
	}
	provider, err := s.GetProvider(ctx, providerID)
	if err != nil {
		return nil, err
	}
	mailboxes, err := s.mailboxRepo.ListByProviderID(ctx, providerID)
	if err != nil {
		return nil, fmt.Errorf("list mail code mailboxes: %w", err)
	}
	for i := range mailboxes {
		mailboxes[i].ProviderType = provider.Type
	}
	return mailboxes, nil
}

func (s *MailCodeService) GetMailbox(ctx context.Context, providerID, mailboxID int64) (*MailCodeMailbox, error) {
	if s == nil || s.mailboxRepo == nil {
		return nil, ErrMailCodeProviderUnavailable
	}
	if providerID <= 0 || mailboxID <= 0 {
		return nil, ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "provider id and mailbox id must be positive"})
	}
	mailbox, err := s.mailboxRepo.GetByProviderAndID(ctx, providerID, mailboxID)
	if err != nil {
		return nil, fmt.Errorf("get mail code mailbox: %w", err)
	}
	provider, err := s.GetProvider(ctx, providerID)
	if err != nil {
		return nil, err
	}
	mailbox.ProviderType = provider.Type
	return mailbox, nil
}

func (s *MailCodeService) CreateMailbox(ctx context.Context, providerID int64, input MailCodeMailboxInput) (*MailCodeMailbox, error) {
	if s == nil || s.mailboxRepo == nil {
		return nil, ErrMailCodeProviderUnavailable
	}
	provider, err := s.GetProvider(ctx, providerID)
	if err != nil {
		return nil, err
	}
	mailbox, err := normalizeMailboxCreateInputForProvider(provider, input)
	if err != nil {
		return nil, err
	}
	if existing, err := s.findExistingMailbox(ctx, providerID, mailbox.Email, mailbox.Mailbox); err == nil {
		existing.ProviderType = provider.Type
		return existing, nil
	} else if !errors.Is(err, ErrMailCodeMailboxNotFound) {
		return nil, err
	}
	if err := s.mailboxRepo.Create(ctx, mailbox); err != nil {
		if errors.Is(err, ErrMailCodeMailboxAlreadyExists) {
			if existing, lookupErr := s.findExistingMailbox(ctx, providerID, mailbox.Email, mailbox.Mailbox); lookupErr == nil {
				existing.ProviderType = provider.Type
				return existing, nil
			}
		}
		return nil, fmt.Errorf("create mail code mailbox: %w", err)
	}
	mailbox.ProviderType = provider.Type
	return mailbox, nil
}

func (s *MailCodeService) UpdateMailbox(ctx context.Context, providerID, mailboxID int64, input MailCodeMailboxInput) (*MailCodeMailbox, error) {
	mailbox, err := s.GetMailbox(ctx, providerID, mailboxID)
	if err != nil {
		return nil, err
	}
	providerType := mailbox.ProviderType
	originalEmail, originalMailbox := mailbox.Email, mailbox.Mailbox
	if strings.TrimSpace(input.Email) != "" {
		email, defaultMailbox, err := normalizeMailboxEmail(input.Email)
		if err != nil {
			return nil, err
		}
		mailbox.Email = email
		if strings.TrimSpace(input.Mailbox) == "" {
			mailbox.Mailbox = defaultMailbox
		}
	}
	if strings.TrimSpace(input.Mailbox) != "" {
		mailbox.Mailbox = normalizeMailboxName(input.Mailbox)
	}
	if MailCodeProviderRequiresCredentials(providerType) {
		if strings.TrimSpace(input.Mailbox) != "" && mailbox.Mailbox != mailbox.Email {
			return nil, ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "mailbox must match the complete email address"})
		}
		mailbox.Mailbox = mailbox.Email
	}
	if mailbox.BoundAccountID != nil && (mailbox.Email != originalEmail || mailbox.Mailbox != originalMailbox) {
		return nil, ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "unbind the account before changing the mailbox address"})
	}
	credentialEmail := ""
	if len(input.Credentials) > 0 {
		credentialEmail = mailbox.Email
	}
	credentials, patch, err := NormalizeMailCodeMailboxCredentials(providerType, mailbox.Credentials, input.Credentials, credentialEmail)
	if err != nil {
		return nil, err
	}
	if len(patch) != 0 && !MailCodeMailboxCredentialsConfigured(providerType, credentials) {
		return nil, NewTerminalMailCodeError("MAIL_CODE_CREDENTIALS_REQUIRED", "mailbox credentials are not configured")
	}
	var credentialsRepo MailCodeMailboxCredentialsRepository
	if len(patch) != 0 {
		var ok bool
		credentialsRepo, ok = s.mailboxRepo.(MailCodeMailboxCredentialsRepository)
		if !ok {
			return nil, ErrMailCodeProviderUnavailable
		}
	}
	if strings.TrimSpace(input.Status) != "" {
		status, err := normalizeMailboxStatus(input.Status)
		if err != nil {
			return nil, err
		}
		mailbox.Status = status
	}
	if input.Notes != nil {
		notes := strings.TrimSpace(*input.Notes)
		mailbox.Notes = &notes
	}
	if input.Metadata != nil {
		if MailCodeProviderRequiresCredentials(providerType) && mailCodeMetadataContainsCredentials(input.Metadata) {
			return nil, ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "mailbox credentials must use the credentials field"})
		}
		mailbox.Metadata = cloneMap(input.Metadata)
	}
	if err := s.mailboxRepo.Update(ctx, mailbox); err != nil {
		return nil, fmt.Errorf("update mail code mailbox: %w", err)
	}
	if len(patch) != 0 {
		if err := credentialsRepo.UpdateCredentials(ctx, providerID, mailboxID, patch); err != nil {
			return nil, fmt.Errorf("update mail code mailbox credentials: %w", err)
		}
	}
	return s.GetMailbox(ctx, providerID, mailboxID)
}

func (s *MailCodeService) DeleteMailbox(ctx context.Context, providerID, mailboxID int64) error {
	mailbox, err := s.GetMailbox(ctx, providerID, mailboxID)
	if err != nil {
		return err
	}
	if err := s.mailboxRepo.Delete(ctx, mailbox.ID); err != nil {
		return fmt.Errorf("delete mail code mailbox: %w", err)
	}
	return nil
}

func (s *MailCodeService) ImportMailboxes(ctx context.Context, providerID int64, input MailCodeMailboxImportInput) (*MailCodeMailboxImportResult, error) {
	if s == nil || s.mailboxRepo == nil {
		return nil, ErrMailCodeProviderUnavailable
	}
	provider, err := s.GetProvider(ctx, providerID)
	if err != nil {
		return nil, err
	}

	result := &MailCodeMailboxImportResult{
		Mailboxes: make([]MailCodeMailbox, 0, len(input.Items)),
	}
	seenEmails := make(map[string]struct{}, len(input.Items))
	seenMailboxes := make(map[string]struct{}, len(input.Items))
	for index, item := range input.Items {
		mailbox, err := normalizeMailboxCreateInputForProvider(provider, item)
		if err != nil {
			result.Skipped++
			result.Errors = append(result.Errors, MailCodeImportError{Line: index + 1, Error: "invalid mailbox input or credentials"})
			continue
		}

		if _, ok := seenEmails[mailbox.Email]; ok {
			result.Skipped++
			continue
		}
		if _, ok := seenMailboxes[mailbox.Mailbox]; ok {
			result.Skipped++
			continue
		}
		seenEmails[mailbox.Email] = struct{}{}
		seenMailboxes[mailbox.Mailbox] = struct{}{}

		if exists, err := s.mailboxExists(ctx, providerID, mailbox.Email, mailbox.Mailbox); err != nil {
			return nil, err
		} else if exists {
			result.Skipped++
			continue
		}

		if err := s.mailboxRepo.Create(ctx, mailbox); err != nil {
			if errors.Is(err, ErrMailCodeMailboxAlreadyExists) || errors.Is(err, ErrMailCodeAccountAlreadyBound) {
				result.Skipped++
				continue
			}
			return nil, fmt.Errorf("import mail code mailbox: %w", err)
		}
		result.Created++
		mailbox.ProviderType = provider.Type
		result.Mailboxes = append(result.Mailboxes, *mailbox)
	}
	return result, nil
}

func (s *MailCodeService) ListMessages(ctx context.Context, providerID, mailboxID int64) ([]MailCodeMessageSummary, error) {
	provider, mailbox, err := s.providerMailbox(ctx, providerID, mailboxID)
	if err != nil {
		return nil, err
	}
	if s.fetcher == nil {
		return nil, ErrMailCodeFetcherUnavailable
	}
	messages, err := s.fetcher.ListMessages(ctx, provider, mailbox.Mailbox)
	if err != nil {
		return nil, fmt.Errorf("list mail code messages: %w", err)
	}
	return messages, nil
}

func (s *MailCodeService) GetMessage(ctx context.Context, providerID, mailboxID int64, messageID string) (*MailCodeMessage, error) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return nil, ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "message id is required"})
	}
	provider, mailbox, err := s.providerMailbox(ctx, providerID, mailboxID)
	if err != nil {
		return nil, err
	}
	if s.fetcher == nil {
		return nil, ErrMailCodeFetcherUnavailable
	}
	message, err := s.fetcher.GetMessage(ctx, provider, mailbox.Mailbox, messageID)
	if err != nil {
		return nil, fmt.Errorf("get mail code message: %w", err)
	}
	return message, nil
}

func (s *MailCodeService) BindMailboxAccount(ctx context.Context, providerID, mailboxID, accountID int64) (*MailCodeMailbox, error) {
	if accountID <= 0 {
		return nil, ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "account id must be positive"})
	}
	mailbox, err := s.GetMailbox(ctx, providerID, mailboxID)
	if err != nil {
		return nil, err
	}
	if err := s.mailboxRepo.BindAccount(ctx, mailbox.ID, accountID); err != nil {
		return nil, fmt.Errorf("bind mail code mailbox account: %w", err)
	}
	return s.GetMailbox(ctx, providerID, mailboxID)
}

func (s *MailCodeService) UnbindMailboxAccount(ctx context.Context, providerID, mailboxID int64) (*MailCodeMailbox, error) {
	mailbox, err := s.GetMailbox(ctx, providerID, mailboxID)
	if err != nil {
		return nil, err
	}
	if mailbox.BoundAccountID == nil {
		return mailbox, nil
	}
	if err := s.mailboxRepo.UnbindAccount(ctx, *mailbox.BoundAccountID); err != nil {
		return nil, fmt.Errorf("unbind mail code mailbox account: %w", err)
	}
	return s.GetMailbox(ctx, providerID, mailboxID)
}

func (s *MailCodeService) UnbindAccount(ctx context.Context, accountID int64) error {
	if s == nil || s.mailboxRepo == nil {
		return ErrMailCodeProviderUnavailable
	}
	if accountID <= 0 {
		return ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "account id must be positive"})
	}
	if err := s.mailboxRepo.UnbindAccount(ctx, accountID); err != nil {
		return fmt.Errorf("unbind mail code account: %w", err)
	}
	return nil
}

func (s *MailCodeService) mailboxExists(ctx context.Context, providerID int64, email, mailbox string) (bool, error) {
	if _, err := s.findExistingMailbox(ctx, providerID, email, mailbox); err == nil {
		return true, nil
	} else if !errors.Is(err, ErrMailCodeMailboxNotFound) {
		return false, err
	}
	return false, nil
}

func (s *MailCodeService) findExistingMailbox(ctx context.Context, providerID int64, email, mailbox string) (*MailCodeMailbox, error) {
	if found, err := s.mailboxRepo.GetByProviderAndEmail(ctx, providerID, email); err == nil {
		return found, nil
	} else if !errors.Is(err, ErrMailCodeMailboxNotFound) {
		return nil, fmt.Errorf("check mail code mailbox email: %w", err)
	}
	if found, err := s.mailboxRepo.GetByProviderAndMailbox(ctx, providerID, mailbox); err == nil {
		return found, nil
	} else if !errors.Is(err, ErrMailCodeMailboxNotFound) {
		return nil, fmt.Errorf("check mail code mailbox name: %w", err)
	}
	return nil, ErrMailCodeMailboxNotFound
}

func (s *MailCodeService) providerMailbox(ctx context.Context, providerID, mailboxID int64) (*MailCodeProvider, *MailCodeMailbox, error) {
	provider, err := s.GetProvider(ctx, providerID)
	if err != nil {
		return nil, nil, err
	}
	if !provider.Enabled {
		return nil, nil, ErrMailCodeProviderUnavailable.WithMetadata(map[string]string{"reason": "provider is disabled"})
	}
	mailbox, err := s.GetMailbox(ctx, providerID, mailboxID)
	if err != nil {
		return nil, nil, err
	}
	if mailbox.Status != MailCodeMailboxStatusActive {
		return nil, nil, ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "mailbox is not active"})
	}
	if !MailCodeMailboxCredentialsConfigured(provider.Type, mailbox.Credentials) {
		return nil, nil, NewTerminalMailCodeError("MAIL_CODE_CREDENTIALS_REQUIRED", "mailbox credentials are not configured")
	}
	return provider, mailbox, nil
}

// TestMailbox only checks authentication and read access; it never invokes OTP polling.
func (s *MailCodeService) TestMailbox(ctx context.Context, providerID, mailboxID int64) error {
	provider, mailbox, err := s.providerMailbox(ctx, providerID, mailboxID)
	if err != nil {
		return err
	}
	tester, ok := s.fetcher.(MailCodeMailboxTester)
	if !ok {
		if provider.Type == MailCodeProviderTypeInbucket && s.fetcher != nil {
			_, err := s.fetcher.ListMessages(ctx, provider, mailbox.Mailbox)
			return err
		}
		return ErrMailCodeFetcherUnavailable
	}
	if err := tester.TestMailbox(ctx, provider, mailbox.Mailbox); err != nil {
		return fmt.Errorf("test mail code mailbox: %w", err)
	}
	return nil
}

func normalizeMailboxCreateInputForProvider(provider *MailCodeProvider, input MailCodeMailboxInput) (*MailCodeMailbox, error) {
	mailbox, err := normalizeMailboxCreateInput(provider.ID, input)
	if err != nil {
		return nil, err
	}
	mailbox.ProviderType = provider.Type
	if MailCodeProviderRequiresCredentials(provider.Type) {
		if mailCodeMetadataContainsCredentials(input.Metadata) {
			return nil, ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "mailbox credentials must use the credentials field"})
		}
		if strings.TrimSpace(input.Mailbox) != "" && normalizeMailboxName(input.Mailbox) != mailbox.Email {
			return nil, ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "mailbox must match the complete email address"})
		}
		mailbox.Mailbox = mailbox.Email
	}
	mailbox.Credentials, _, err = NormalizeMailCodeMailboxCredentials(provider.Type, nil, input.Credentials, mailbox.Email)
	if err != nil {
		return nil, err
	}
	if !MailCodeMailboxCredentialsConfigured(provider.Type, mailbox.Credentials) {
		return nil, NewTerminalMailCodeError("MAIL_CODE_CREDENTIALS_REQUIRED", "mailbox credentials are not configured")
	}
	return mailbox, nil
}

func normalizeMailboxCreateInput(providerID int64, input MailCodeMailboxInput) (*MailCodeMailbox, error) {
	email, mailboxName, err := normalizeMailboxEmail(input.Email)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Mailbox) != "" {
		mailboxName = normalizeMailboxName(input.Mailbox)
	}
	status := input.Status
	if strings.TrimSpace(status) == "" {
		status = MailCodeMailboxStatusActive
	}
	status, err = normalizeMailboxStatus(status)
	if err != nil {
		return nil, err
	}
	notes := input.Notes
	if notes != nil {
		trimmed := strings.TrimSpace(*notes)
		notes = &trimmed
	}
	return &MailCodeMailbox{
		ProviderID: providerID,
		Email:      email,
		Mailbox:    mailboxName,
		Status:     status,
		Notes:      notes,
		Metadata:   cloneMap(input.Metadata),
	}, nil
}

func normalizeMailboxEmail(raw string) (email string, mailbox string, err error) {
	email = strings.ToLower(strings.TrimSpace(raw))
	at := strings.LastIndex(email, "@")
	parsed, parseErr := mail.ParseAddress(email)
	if parseErr != nil || parsed.Address != email || len(email) > 255 || strings.Contains(email, "----") || email == "" || at <= 0 || at == len(email)-1 {
		return "", "", ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "valid email is required"})
	}
	local := email[:at]
	return email, local, nil
}

func normalizeMailboxName(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func normalizeMailboxStatus(raw string) (string, error) {
	status := strings.ToLower(strings.TrimSpace(raw))
	switch status {
	case MailCodeMailboxStatusActive, MailCodeMailboxStatusDisabled:
		return status, nil
	default:
		return "", ErrMailCodeMailboxInvalid.WithMetadata(map[string]string{"reason": "status must be active or disabled"})
	}
}

func normalizeMailCodeProviderConfig(providerType string, input map[string]any) (map[string]any, error) {
	config := cloneMap(input)
	if providerType != MailCodeProviderTypeInbucket && providerType != MailCodeProviderTypeOutlook && providerType != MailCodeProviderTypeIMAP {
		return nil, ErrMailCodeProviderInvalid.WithMetadata(map[string]string{"reason": "unsupported provider type"})
	}
	limits := map[string]float64{"timeout_seconds": 120, "poll_interval_seconds": 60, "max_wait_seconds": 600}
	if providerType == MailCodeProviderTypeInbucket {
		// Keep existing duration/default handling in the Inbucket fetcher.
		if value, exists := config["base_url"]; exists {
			baseURL, ok := value.(string)
			parsed, err := url.Parse(strings.TrimSpace(baseURL))
			if !ok || err != nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
				return nil, ErrMailCodeProviderInvalid.WithMetadata(map[string]string{"reason": "base_url must be an HTTP or HTTPS URL"})
			}
			config["base_url"] = strings.TrimSpace(baseURL)
		}
		return config, nil
	}
	for key, max := range limits {
		if raw, exists := config[key]; exists {
			value, ok := mailCodeConfigNumber(raw)
			if !ok || value <= 0 || value > max {
				return nil, ErrMailCodeProviderInvalid.WithMetadata(map[string]string{"reason": key + " is out of range"})
			}
			config[key] = value
		}
	}
	for key := range config {
		if _, ok := limits[key]; ok {
			continue
		}
		if providerType == MailCodeProviderTypeIMAP && (key == "host" || key == "port") {
			continue
		}
		return nil, ErrMailCodeProviderInvalid.WithMetadata(map[string]string{"reason": "unsupported provider configuration field"})
	}
	if providerType == MailCodeProviderTypeIMAP {
		host, _ := config["host"].(string)
		host = strings.TrimSpace(host)
		if !validMailCodeIMAPHost(host) {
			return nil, ErrMailCodeProviderInvalid.WithMetadata(map[string]string{"reason": "host must be a hostname or IP address"})
		}
		config["host"] = host
		port := float64(993)
		if raw, exists := config["port"]; exists {
			var ok bool
			port, ok = mailCodeConfigNumber(raw)
			if !ok || port < 1 || port > 65535 || math.Trunc(port) != port {
				return nil, ErrMailCodeProviderInvalid.WithMetadata(map[string]string{"reason": "port must be between 1 and 65535"})
			}
		}
		config["port"] = int(port)
	}
	return config, nil
}

func validMailCodeIMAPHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	if host == "" || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') && char != '-' {
				return false
			}
		}
	}
	return true
}

func mailCodeConfigNumber(raw any) (float64, bool) {
	var value float64
	switch typed := raw.(type) {
	case float64:
		value = typed
	case int:
		value = float64(typed)
	case int64:
		value = float64(typed)
	case string:
		var err error
		value, err = strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	return value, !math.IsNaN(value) && !math.IsInf(value, 0)
}

func cloneMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
