package repository

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type receiveMailboxRepo struct {
	service.MailCodeMailboxRepository
	mu            sync.Mutex
	mailboxes     map[int64]*service.MailCodeMailbox
	refreshWrites int
}

func newReceiveMailboxRepo(providerType string) *receiveMailboxRepo {
	credentials := map[string]any{"client_id": "client-one", "refresh_token": "refresh-one"}
	if providerType == service.MailCodeProviderTypeIMAP {
		credentials = map[string]any{"username": "box+tag@example.com", "password": " password "}
	}
	return &receiveMailboxRepo{mailboxes: map[int64]*service.MailCodeMailbox{1: {ID: 1, ProviderID: 11, Email: "box+tag@example.com", Mailbox: "box+tag@example.com", Status: service.MailCodeMailboxStatusActive, Credentials: credentials}}}
}

func cloneReceiveMailbox(value *service.MailCodeMailbox) *service.MailCodeMailbox {
	if value == nil {
		return nil
	}
	copy := *value
	copy.Credentials = make(map[string]any, len(value.Credentials))
	for key, field := range value.Credentials {
		copy.Credentials[key] = field
	}
	return &copy
}

func (r *receiveMailboxRepo) GetByProviderAndID(_ context.Context, providerID, mailboxID int64) (*service.MailCodeMailbox, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	value := r.mailboxes[mailboxID]
	if value == nil || value.ProviderID != providerID {
		return nil, fmt.Errorf("not found")
	}
	return cloneReceiveMailbox(value), nil
}
func (r *receiveMailboxRepo) GetByProviderAndMailbox(_ context.Context, providerID int64, mailbox string) (*service.MailCodeMailbox, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, value := range r.mailboxes {
		if value.ProviderID == providerID && value.Mailbox == mailbox {
			return cloneReceiveMailbox(value), nil
		}
	}
	return nil, fmt.Errorf("not found")
}
func (r *receiveMailboxRepo) UpdateCredentials(_ context.Context, providerID, mailboxID int64, credentials map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	value := r.mailboxes[mailboxID]
	if value == nil || value.ProviderID != providerID {
		return fmt.Errorf("not found")
	}
	value.Credentials = make(map[string]any, len(credentials))
	for key, field := range credentials {
		value.Credentials[key] = field
	}
	return nil
}
func (r *receiveMailboxRepo) UpdateOutlookRefreshToken(_ context.Context, providerID, mailboxID int64, expectedClientID, expectedRefreshToken, newRefreshToken string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	value := r.mailboxes[mailboxID]
	if value == nil || value.ProviderID != providerID || value.Credentials["client_id"] != expectedClientID || value.Credentials["refresh_token"] != expectedRefreshToken {
		return false, nil
	}
	value.Credentials["refresh_token"] = newRefreshToken
	r.refreshWrites++
	return true, nil
}

func receiveProvider(providerType string) *service.MailCodeProvider {
	return &service.MailCodeProvider{ID: 11, Type: providerType, Enabled: true, Config: map[string]any{}}
}

func TestMailCodeFetcherPreservesInbucketDelegation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		require.Equal(t, "/api/v1/mailbox/local-part", req.URL.Path)
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()
	provider := &service.MailCodeProvider{Type: service.MailCodeProviderTypeInbucket, Config: map[string]any{"base_url": server.URL}}
	messages, err := NewMailCodeFetcher(nil).ListMessages(context.Background(), provider, "local-part")
	require.NoError(t, err)
	require.Empty(t, messages)
}

func TestMailCodeFetcherFullMailboxIsolationAndConfiguration(t *testing.T) {
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
	fetcher := NewMailCodeFetcher(repo).(*mailCodeFetcher)
	provider := receiveProvider(service.MailCodeProviderTypeOutlook)
	for _, mailbox := range []string{"box", "box@example.com", "another+tag@example.com"} {
		_, err := fetcher.ListMessages(context.Background(), provider, mailbox)
		require.True(t, service.IsTerminalMailCodeError(err))
	}
	provider.Enabled = false
	_, err := fetcher.ListMessages(context.Background(), provider, "box+tag@example.com")
	require.True(t, service.IsTerminalMailCodeError(err))
	provider.Enabled = true
	repo.mailboxes[1].Status = service.MailCodeMailboxStatusDisabled
	_, err = fetcher.ListMessages(context.Background(), provider, "box+tag@example.com")
	require.True(t, service.IsTerminalMailCodeError(err))
	repo.mailboxes[1].Status = service.MailCodeMailboxStatusActive
	repo.mailboxes[1].Credentials = map[string]any{"client_id": "client"}
	_, err = fetcher.ListMessages(context.Background(), provider, "box+tag@example.com")
	require.True(t, service.IsTerminalMailCodeError(err))
}

func TestMailCodeLocatorRejectsCrossMailboxAndProtocol(t *testing.T) {
	provider := receiveProvider(service.MailCodeProviderTypeIMAP)
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeIMAP)
	mailbox := repo.mailboxes[1]
	locator := mailMessageLocator{ProviderID: 11, MailboxID: 1, Address: mailbox.Email, Protocol: "imap", Host: "imap.example.com:993", Folder: "INBOX", UIDValidity: 88, UID: 42}
	value := encodeMailLocator(locator)
	decoded, err := decodeMailLocator(value, provider, mailbox)
	require.NoError(t, err)
	require.Equal(t, uint32(42), decoded.UID)
	other := cloneReceiveMailbox(mailbox)
	other.ID = 2
	_, err = decodeMailLocator(value, provider, other)
	require.Error(t, err)
	provider.ID = 12
	_, err = decodeMailLocator(value, provider, mailbox)
	require.Error(t, err)
	provider.ID = 11
	locator.UIDValidity = 0
	_, err = decodeMailLocator(encodeMailLocator(locator), provider, mailbox)
	require.Error(t, err)
	locator.Protocol = "graph"
	locator.GraphID = "graph-id"
	_, err = decodeMailLocator(encodeMailLocator(locator), provider, mailbox)
	require.Error(t, err)
	_, err = decodeMailLocator(strings.Repeat("x", 8193), provider, mailbox)
	require.Error(t, err)
}

func TestMailReceiveDeduplicationIsMailboxScoped(t *testing.T) {
	fetcher := NewMailCodeFetcher(nil).(*mailCodeFetcher)
	require.True(t, fetcher.claim(11, 1, "same-message"))
	require.False(t, fetcher.claim(11, 1, "same-message"))
	require.True(t, fetcher.claim(11, 2, "same-message"))
	require.True(t, fetcher.claim(12, 1, "same-message"))
}

func TestMailReceiveConfigLimits(t *testing.T) {
	for _, config := range []map[string]any{
		{"host": "https://imap.example.com"}, {"host": "imap.example.com:993"}, {"host": "user@imap.example.com"},
		{"host": "imap.example.com", "port": 993.5}, {"host": "imap.example.com", "port": 0},
		{"host": "imap.example.com", "timeout_seconds": 121}, {"host": "imap.example.com", "poll_interval_seconds": 61}, {"host": "imap.example.com", "max_wait_seconds": 601},
	} {
		provider := receiveProvider(service.MailCodeProviderTypeIMAP)
		provider.Config = config
		_, err := parseMailReceiveConfig(provider)
		require.Error(t, err)
	}
	provider := receiveProvider(service.MailCodeProviderTypeIMAP)
	provider.Config["host"] = "::1"
	cfg, err := parseMailReceiveConfig(provider)
	require.NoError(t, err)
	require.Equal(t, "[::1]:993", cfg.address())
	require.Equal(t, 30*time.Second, cfg.timeout)
}
