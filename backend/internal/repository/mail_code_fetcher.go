package repository

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/mail"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	mailReceiveMaxMessages = 100
	mailReceiveMaxBody     = 2 << 20
	mailReceiveMaxBytes    = 24 << 20
)

var errMailMessageTooLarge = errors.New("mail message exceeds size limit")

type mailReceiveConfig struct {
	host         string
	port         int
	timeout      time.Duration
	pollInterval time.Duration
	maxWait      time.Duration
}

type mailMessageLocator struct {
	ProviderID  int64  `json:"provider"`
	MailboxID   int64  `json:"mailbox"`
	Address     string `json:"address"`
	Protocol    string `json:"protocol"`
	Host        string `json:"host,omitempty"`
	Folder      string `json:"folder,omitempty"`
	UIDValidity uint32 `json:"uidvalidity,omitempty"`
	UID         uint32 `json:"uid,omitempty"`
	GraphID     string `json:"graph_id,omitempty"`
}

type mailCodeFetcher struct {
	mailboxes service.MailCodeMailboxRepository
	inbucket  service.MailCodeFetcher
	imap      *imapMailReceiver
	outlook   *outlookMailReceiver
	mu        sync.Mutex
	returned  map[string]time.Time
}

// NewMailCodeFetcher routes receiving without depending on MailCodeService.
func NewMailCodeFetcher(mailboxes service.MailCodeMailboxRepository) service.MailCodeFetcher {
	imapReceiver := newIMAPMailReceiver()
	return &mailCodeFetcher{
		mailboxes: mailboxes,
		inbucket:  NewInbucketMailCodeFetcher(),
		imap:      imapReceiver,
		outlook:   newOutlookMailReceiver(mailboxes, imapReceiver),
		returned:  make(map[string]time.Time),
	}
}

var _ service.MailCodeMailboxTester = (*mailCodeFetcher)(nil)

func (f *mailCodeFetcher) ListMessages(ctx context.Context, provider *service.MailCodeProvider, mailbox string) ([]service.MailCodeMessageSummary, error) {
	if mailIsInbucket(provider) {
		return f.inbucket.ListMessages(ctx, provider, mailbox)
	}
	cfg, record, err := f.resolve(ctx, provider, mailbox)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()
	messages, err := f.list(ctx, provider, record, cfg, time.Time{})
	if err != nil {
		return nil, err
	}
	result := make([]service.MailCodeMessageSummary, 0, len(messages))
	for _, message := range messages {
		result = append(result, message.MailCodeMessageSummary)
	}
	return result, nil
}

func (f *mailCodeFetcher) GetMessage(ctx context.Context, provider *service.MailCodeProvider, mailbox, messageID string) (*service.MailCodeMessage, error) {
	if mailIsInbucket(provider) {
		return f.inbucket.GetMessage(ctx, provider, mailbox, messageID)
	}
	cfg, record, err := f.resolve(ctx, provider, mailbox)
	if err != nil {
		return nil, err
	}
	locator, err := decodeMailLocator(messageID, provider, record)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()
	if provider.Type == service.MailCodeProviderTypeIMAP {
		if locator.Protocol != "imap" || locator.Host != cfg.address() {
			return nil, invalidMailLocator()
		}
		return f.imap.get(ctx, provider, record, cfg, passwordMailAuth(record), locator)
	}
	return f.outlook.get(ctx, provider, record, cfg, locator)
}

func (f *mailCodeFetcher) WaitForOpenAICode(ctx context.Context, provider *service.MailCodeProvider, mailbox string, since time.Time) (*service.MailCodeOTPResult, error) {
	if mailIsInbucket(provider) {
		return f.inbucket.WaitForOpenAICode(ctx, provider, mailbox, since)
	}
	cfg, _, err := f.resolve(ctx, provider, mailbox)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.maxWait)
	defer cancel()
	for {
		// Reload on every poll so disabling a mailbox or replacing its credentials
		// takes effect without waiting for this receive operation to finish.
		cfg, record, err := f.resolve(ctx, provider, mailbox)
		if err != nil {
			return nil, err
		}
		pollCtx, pollCancel := context.WithTimeout(ctx, cfg.timeout)
		messages, err := f.list(pollCtx, provider, record, cfg, since)
		pollCancel()
		if err != nil {
			return nil, err
		}
		sort.SliceStable(messages, func(i, j int) bool {
			return inbucketMessageSummaryIsNewer(messages[i].MailCodeMessageSummary, messages[j].MailCodeMessageSummary)
		})
		bodyBytes := int64(0)
		for i := range messages {
			message := &messages[i]
			if !inbucketMessageIsSince(message.Date, since) || !inbucketMessageSummaryLooksLikeOpenAIOTP(message.MailCodeMessageSummary) {
				continue
			}
			locator, err := decodeMailLocator(message.ID, provider, record)
			if err != nil {
				return nil, err
			}
			if locator.Protocol == "imap" || locator.Protocol == "outlook-imap" {
				if message.Size > mailReceiveMaxBody || bodyBytes+message.Size > mailReceiveMaxBytes/2 {
					continue
				}
				bodyCtx, bodyCancel := context.WithTimeout(ctx, cfg.timeout)
				fullMessage, err := f.GetMessage(bodyCtx, provider, mailbox, message.ID)
				bodyCancel()
				if errors.Is(err, errMailMessageTooLarge) {
					bodyBytes += mailReceiveMaxBody + 1
					continue
				}
				if err != nil {
					return nil, err
				}
				message = fullMessage
				consumed := int64(len(message.Text) + len(message.HTML))
				if message.Size > consumed {
					consumed = message.Size
				}
				bodyBytes += consumed
				if bodyBytes > mailReceiveMaxBytes/2 {
					continue
				}
			}
			content := strings.Join([]string{message.Subject, message.Text, message.HTML}, "\n")
			code := inbucketExtractOpenAIOTP(content)
			if code == "" || !f.claim(provider.ID, record.ID, message.ID) {
				continue
			}
			return &service.MailCodeOTPResult{Code: code, MessageID: message.ID, Message: message, Provider: provider, Mailbox: record}, nil
		}
		if err := waitMailRetry(ctx, cfg.pollInterval); err != nil {
			return nil, err
		}
	}
}

func (f *mailCodeFetcher) Test(ctx context.Context, provider *service.MailCodeProvider) error {
	if mailIsInbucket(provider) {
		return f.inbucket.Test(ctx, provider)
	}
	cfg, err := parseMailReceiveConfig(provider)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()
	if provider.Type == service.MailCodeProviderTypeOutlook {
		return f.outlook.testPublic(ctx, cfg)
	}
	return f.imap.testPublic(ctx, cfg)
}

func (f *mailCodeFetcher) TestMailbox(ctx context.Context, provider *service.MailCodeProvider, mailbox string) error {
	if mailIsInbucket(provider) {
		_, err := f.inbucket.ListMessages(ctx, provider, mailbox)
		return err
	}
	cfg, record, err := f.resolve(ctx, provider, mailbox)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()
	if provider.Type == service.MailCodeProviderTypeOutlook {
		return f.outlook.testMailbox(ctx, provider, record, cfg)
	}
	return f.imap.testMailbox(ctx, cfg, passwordMailAuth(record))
}

func (f *mailCodeFetcher) resolve(ctx context.Context, provider *service.MailCodeProvider, mailbox string) (mailReceiveConfig, *service.MailCodeMailbox, error) {
	cfg, err := parseMailReceiveConfig(provider)
	if err != nil {
		return cfg, nil, err
	}
	if !provider.Enabled {
		return cfg, nil, terminalMailError("mail_provider_disabled", "邮件服务已停用")
	}
	mailbox = strings.TrimSpace(mailbox)
	address, err := mail.ParseAddress(mailbox)
	if err != nil || address.Address != mailbox || !strings.Contains(mailbox, "@") {
		return cfg, nil, terminalMailError("mailbox_invalid", "需要完整邮箱地址")
	}
	if f.mailboxes == nil {
		return cfg, nil, terminalMailError("mailbox_unavailable", "邮箱仓储不可用")
	}
	record, err := f.mailboxes.GetByProviderAndMailbox(ctx, provider.ID, mailbox)
	if err != nil {
		if ctx.Err() != nil {
			return cfg, nil, ctx.Err()
		}
		return cfg, nil, terminalMailError("mailbox_unavailable", "邮箱不存在或不可用")
	}
	if err := validateReceiveMailbox(provider, record, mailbox); err != nil {
		return cfg, nil, err
	}
	return cfg, record, nil
}

func validateReceiveMailbox(provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox, expected string) error {
	if mailbox == nil || mailbox.ProviderID != provider.ID || mailbox.ID <= 0 || !strings.EqualFold(mailbox.Mailbox, expected) || !strings.EqualFold(mailbox.Email, expected) {
		return terminalMailError("mailbox_unavailable", "邮箱不存在或不可用")
	}
	if mailbox.Status != service.MailCodeMailboxStatusActive {
		return terminalMailError("mailbox_disabled", "邮箱已停用")
	}
	if !service.MailCodeMailboxCredentialsConfigured(provider.Type, mailbox.Credentials) {
		return terminalMailError("mailbox_credentials_missing", "请先配置邮箱收件凭据")
	}
	return nil
}

func (f *mailCodeFetcher) list(ctx context.Context, provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox, cfg mailReceiveConfig, since time.Time) ([]service.MailCodeMessage, error) {
	if provider.Type == service.MailCodeProviderTypeIMAP {
		return f.imap.list(ctx, provider, mailbox, cfg, passwordMailAuth(mailbox), "imap", since)
	}
	return f.outlook.list(ctx, provider, mailbox, cfg, since)
}

func (f *mailCodeFetcher) claim(providerID, mailboxID int64, messageID string) bool {
	key := strconv.FormatInt(providerID, 10) + ":" + strconv.FormatInt(mailboxID, 10) + ":" + messageID
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	for existing, expiry := range f.returned {
		if !expiry.After(now) {
			delete(f.returned, existing)
		}
	}
	if _, exists := f.returned[key]; exists {
		return false
	}
	if len(f.returned) >= 4096 {
		var oldest string
		var earliest time.Time
		for existing, expiry := range f.returned {
			if earliest.IsZero() || expiry.Before(earliest) {
				oldest, earliest = existing, expiry
			}
		}
		delete(f.returned, oldest)
	}
	if f.returned == nil {
		f.returned = make(map[string]time.Time)
	}
	f.returned[key] = now.Add(24 * time.Hour)
	return true
}

func mailIsInbucket(provider *service.MailCodeProvider) bool {
	return provider != nil && (provider.Type == "" || provider.Type == service.MailCodeProviderTypeInbucket)
}

func terminalMailError(code, message string) error {
	return service.NewTerminalMailCodeError(code, message)
}

func parseMailReceiveConfig(provider *service.MailCodeProvider) (mailReceiveConfig, error) {
	cfg := mailReceiveConfig{port: 993, timeout: 30 * time.Second, pollInterval: 2 * time.Second, maxWait: 90 * time.Second}
	if provider == nil || (provider.Type != service.MailCodeProviderTypeIMAP && provider.Type != service.MailCodeProviderTypeOutlook) {
		return cfg, terminalMailError("mail_provider_invalid", "邮件服务类型无效")
	}
	for _, setting := range []struct {
		name    string
		target  *time.Duration
		maximum time.Duration
	}{
		{"timeout_seconds", &cfg.timeout, 120 * time.Second}, {"poll_interval_seconds", &cfg.pollInterval, 60 * time.Second}, {"max_wait_seconds", &cfg.maxWait, 10 * time.Minute},
	} {
		value, _, err := inbucketConfigDuration(provider.Config, setting.name, *setting.target)
		if err != nil || value <= 0 || value > setting.maximum {
			return cfg, terminalMailError("mail_config_invalid", "收件超时或轮询参数超出有效范围")
		}
		*setting.target = value
	}
	if provider.Type == service.MailCodeProviderTypeOutlook {
		return cfg, nil
	}
	cfg.host, _ = provider.Config["host"].(string)
	cfg.host = strings.TrimSpace(cfg.host)
	if !validMailHost(cfg.host) {
		return cfg, terminalMailError("mail_config_invalid", "IMAP 服务器地址无效")
	}
	if raw, exists := provider.Config["port"]; exists {
		var port int64
		switch v := raw.(type) {
		case int:
			port = int64(v)
		case int64:
			port = v
		case float64:
			port = int64(v)
			if float64(port) != v {
				return cfg, terminalMailError("mail_config_invalid", "IMAP 端口无效")
			}
		case string:
			parsed, err := strconv.ParseInt(v, 10, 32)
			if err != nil {
				return cfg, terminalMailError("mail_config_invalid", "IMAP 端口无效")
			}
			port = parsed
		default:
			return cfg, terminalMailError("mail_config_invalid", "IMAP 端口无效")
		}
		if port < 1 || port > 65535 {
			return cfg, terminalMailError("mail_config_invalid", "IMAP 端口无效")
		}
		cfg.port = int(port)
	}
	return cfg, nil
}

func validMailHost(host string) bool {
	if host == "" || len(host) > 253 || strings.ContainsAny(host, "/\\@?# \t\r\n") {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

func (cfg mailReceiveConfig) address() string {
	return net.JoinHostPort(strings.ToLower(cfg.host), strconv.Itoa(cfg.port))
}

func mailCredential(mailbox *service.MailCodeMailbox, field string) string {
	value, _ := mailbox.Credentials[field].(string)
	if field == "password" || field == "refresh_token" {
		return value
	}
	return strings.TrimSpace(value)
}

func encodeMailLocator(locator mailMessageLocator) string {
	data, _ := json.Marshal(locator)
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeMailLocator(value string, provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox) (mailMessageLocator, error) {
	var locator mailMessageLocator
	if len(value) > 8192 {
		return locator, invalidMailLocator()
	}
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return locator, invalidMailLocator()
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&locator) != nil || decoder.Decode(new(any)) != io.EOF {
		return locator, invalidMailLocator()
	}
	if locator.ProviderID != provider.ID || locator.MailboxID != mailbox.ID || locator.Address != strings.ToLower(mailbox.Mailbox) {
		return locator, invalidMailLocator()
	}
	switch locator.Protocol {
	case "graph":
		if locator.GraphID == "" || locator.GraphID == "." || locator.GraphID == ".." || len(locator.GraphID) > 2048 || strings.ContainsAny(locator.GraphID, "\x00\r\n") || locator.Host != "" || locator.Folder != "" || locator.UID != 0 || locator.UIDValidity != 0 {
			return locator, invalidMailLocator()
		}
	case "imap", "outlook-imap":
		if locator.UID == 0 || locator.UIDValidity == 0 || locator.Folder == "" || len(locator.Folder) > 1024 || strings.ContainsAny(locator.Folder, "\x00\r\n") || locator.GraphID != "" || locator.Host == "" {
			return locator, invalidMailLocator()
		}
	default:
		return locator, invalidMailLocator()
	}
	return locator, nil
}

func invalidMailLocator() error {
	return terminalMailError("mail_message_invalid", "邮件标识无效或不属于当前邮箱")
}

func waitMailRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Do not wrap upstream errors: IMAP servers can echo passwords and OAuth
// responses can contain refresh tokens. Context and network types are enough.
func mailReceiveError(ctx context.Context, operation string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return fmt.Errorf("%s: connection timed out", operation)
	}
	return fmt.Errorf("%s failed", operation)
}
