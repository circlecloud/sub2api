package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestMailCodeServiceMailboxCredentialsAndFullAddress(t *testing.T) {
	for _, providerType := range []string{MailCodeProviderTypeOutlook, MailCodeProviderTypeIMAP} {
		t.Run(providerType, func(t *testing.T) {
			ctx := context.Background()
			providers, mailboxes := newMemoryMailCodeProviderRepo(), newMemoryMailCodeMailboxRepo()
			provider := &MailCodeProvider{Name: "mail", Type: providerType, Enabled: true}
			require.NoError(t, providers.Create(ctx, provider))
			svc := NewMailCodeService(providers, mailboxes, nil)
			_, err := svc.CreateMailbox(ctx, provider.ID, MailCodeMailboxInput{Email: "user+tag@example.com"})
			require.True(t, IsTerminalMailCodeError(err))
			credentials := map[string]any{"client_id": "client-1", "refresh_token": "refresh-canary", "password": " password-canary "}
			if providerType == MailCodeProviderTypeIMAP {
				credentials = map[string]any{"password": " password-canary "}
			}
			for _, email := range []string{"User+tag@Example.COM", "user+other@example.com", "user+tag@another.com"} {
				box, err := svc.CreateMailbox(ctx, provider.ID, MailCodeMailboxInput{Email: email, Credentials: credentials})
				require.NoError(t, err)
				require.Equal(t, box.Email, box.Mailbox)
				require.Equal(t, providerType, box.ProviderType)
				require.Contains(t, box.Mailbox, "+")
				require.True(t, MailCodeMailboxCredentialsConfigured(providerType, box.Credentials))
				require.Equal(t, " password-canary ", box.Credentials["password"])
				if providerType == MailCodeProviderTypeIMAP {
					require.Equal(t, box.Email, box.Credentials["username"])
				}
			}
			require.Len(t, mailboxes.items, 3)
			_, err = svc.CreateMailbox(ctx, provider.ID, MailCodeMailboxInput{Email: "new@example.com", Mailbox: "new", Credentials: credentials})
			require.ErrorIs(t, err, ErrMailCodeMailboxInvalid)
		})
	}
}

func TestMailCodeServiceOutlookPreservesWhitespaceOnlyPassword(t *testing.T) {
	ctx := context.Background()
	providers, mailboxes := newMemoryMailCodeProviderRepo(), newMemoryMailCodeMailboxRepo()
	provider := &MailCodeProvider{Name: "outlook", Type: MailCodeProviderTypeOutlook, Enabled: true}
	require.NoError(t, providers.Create(ctx, provider))
	svc := NewMailCodeService(providers, mailboxes, nil)
	box, err := svc.CreateMailbox(ctx, provider.ID, MailCodeMailboxInput{Email: "user@example.com", Credentials: map[string]any{"client_id": "client", "refresh_token": "refresh-canary", "password": "   "}})
	require.NoError(t, err)
	require.Equal(t, "   ", box.Credentials["password"])
	box, err = svc.UpdateMailbox(ctx, provider.ID, box.ID, MailCodeMailboxInput{Credentials: map[string]any{"password": " \t "}})
	require.NoError(t, err)
	require.Equal(t, " \t ", box.Credentials["password"])
	box, err = svc.UpdateMailbox(ctx, provider.ID, box.ID, MailCodeMailboxInput{Credentials: map[string]any{"password": ""}})
	require.NoError(t, err)
	require.Equal(t, " \t ", box.Credentials["password"])
	require.Equal(t, "client", box.Credentials["client_id"])
	require.Equal(t, "refresh-canary", box.Credentials["refresh_token"])
	stored, err := mailboxes.GetByID(ctx, box.ID)
	require.NoError(t, err)
	require.Equal(t, " \t ", stored.Credentials["password"])
}

func TestMailCodeServiceUpdateCredentialsPreservesEmptySecretsAndBinding(t *testing.T) {
	ctx := context.Background()
	providers, mailboxes := newMemoryMailCodeProviderRepo(), newMemoryMailCodeMailboxRepo()
	provider := &MailCodeProvider{Name: "outlook", Type: MailCodeProviderTypeOutlook, Enabled: true}
	require.NoError(t, providers.Create(ctx, provider))
	svc := NewMailCodeService(providers, mailboxes, nil)
	box, err := svc.CreateMailbox(ctx, provider.ID, MailCodeMailboxInput{Email: "user@example.com", Credentials: map[string]any{"client_id": "one", "refresh_token": "old-secret", "password": " old-password "}})
	require.NoError(t, err)
	notes := "updated"
	box, err = svc.UpdateMailbox(ctx, provider.ID, box.ID, MailCodeMailboxInput{Notes: &notes, Credentials: map[string]any{"client_id": "", "refresh_token": " ", "password": ""}})
	require.NoError(t, err)
	require.Equal(t, "old-secret", box.Credentials["refresh_token"])
	require.Equal(t, " old-password ", box.Credentials["password"])
	require.Equal(t, notes, *box.Notes)
	_, err = svc.UpdateMailbox(ctx, provider.ID, box.ID, MailCodeMailboxInput{Credentials: map[string]any{"client_id": "two"}})
	require.ErrorIs(t, err, ErrMailCodeMailboxInvalid)
	box, err = svc.UpdateMailbox(ctx, provider.ID, box.ID, MailCodeMailboxInput{Credentials: map[string]any{"client_id": "two", "refresh_token": "new-secret"}})
	require.NoError(t, err)
	require.Equal(t, "two", box.Credentials["client_id"])
	require.Equal(t, "new-secret", box.Credentials["refresh_token"])
	require.Equal(t, " old-password ", box.Credentials["password"])
	box, err = svc.UpdateMailbox(ctx, provider.ID, box.ID, MailCodeMailboxInput{Credentials: map[string]any{"password": " replacement-password "}})
	require.NoError(t, err)
	require.Equal(t, " replacement-password ", box.Credentials["password"])
	require.Equal(t, "two", box.Credentials["client_id"])
	require.Equal(t, "new-secret", box.Credentials["refresh_token"])
	_, err = svc.UpdateMailbox(ctx, provider.ID, box.ID, MailCodeMailboxInput{Credentials: map[string]any{"metadata": "secret-canary"}})
	require.ErrorIs(t, err, ErrMailCodeMailboxInvalid)
	require.NotContains(t, err.Error(), "secret-canary")
	_, err = svc.UpdateMailbox(ctx, provider.ID, box.ID, MailCodeMailboxInput{Metadata: map[string]any{"nested": map[string]any{"refresh_token": "metadata-canary"}}})
	require.ErrorIs(t, err, ErrMailCodeMailboxInvalid)
	require.NotContains(t, err.Error(), "metadata-canary")
	require.NoError(t, mailboxes.BindAccount(ctx, box.ID, 7))
	_, err = svc.UpdateMailbox(ctx, provider.ID, box.ID, MailCodeMailboxInput{Email: "other@example.com"})
	require.ErrorIs(t, err, ErrMailCodeMailboxInvalid)
	stored, err := mailboxes.GetByID(ctx, box.ID)
	require.NoError(t, err)
	require.Equal(t, "user@example.com", stored.Email)
	require.Equal(t, int64(7), *stored.BoundAccountID)
}

func TestMailCodeServiceImportCredentialsSkipsDuplicatesAndRedactsErrors(t *testing.T) {
	ctx := context.Background()
	providers, mailboxes := newMemoryMailCodeProviderRepo(), newMemoryMailCodeMailboxRepo()
	provider := &MailCodeProvider{Name: "outlook", Type: MailCodeProviderTypeOutlook, Enabled: true}
	require.NoError(t, providers.Create(ctx, provider))
	svc := NewMailCodeService(providers, mailboxes, nil)
	creds := map[string]any{"client_id": "client", "refresh_token": "refresh-canary", "password": " password-canary "}
	result, err := svc.ImportMailboxes(ctx, provider.ID, MailCodeMailboxImportInput{Items: []MailCodeMailboxInput{
		{Email: "one+tag@example.com", Credentials: creds},
		{Email: "one+tag@example.com", Credentials: map[string]any{"client_id": "different", "refresh_token": "replacement-secret", "password": "replacement-password"}},
		{Email: "one+tag@another.com", Credentials: creds},
		{Email: "bad----password-canary----refresh-canary", Credentials: creds},
		{Email: "missing@example.com"},
	}})
	require.NoError(t, err)
	require.EqualValues(t, 2, result.Created)
	require.EqualValues(t, 3, result.Skipped)
	require.Equal(t, 4, result.Errors[0].Line)
	require.Empty(t, result.Errors[0].Email)
	require.Empty(t, result.Errors[0].Mailbox)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	for _, forbidden := range []string{"refresh-canary", "password-canary", "replacement-secret", "replacement-password"} {
		require.NotContains(t, string(raw), forbidden)
	}
	var payload struct {
		Mailboxes []map[string]json.RawMessage `json:"mailboxes"`
	}
	require.NoError(t, json.Unmarshal(raw, &payload))
	require.Len(t, payload.Mailboxes, 2)
	for _, mailbox := range payload.Mailboxes {
		for _, field := range []string{"Credentials", "credentials", "refresh_token", "password"} {
			require.NotContains(t, mailbox, field)
		}
	}
	require.Equal(t, "invalid mailbox input or credentials", result.Errors[0].Error)
	stored, err := mailboxes.GetByProviderAndEmail(ctx, provider.ID, "one+tag@example.com")
	require.NoError(t, err)
	require.Equal(t, "refresh-canary", stored.Credentials["refresh_token"])
	require.Equal(t, " password-canary ", stored.Credentials["password"])
}

func TestNormalizeMailCodeOutlookCredentialsPreservesOptionalPassword(t *testing.T) {
	existing := map[string]any{"client_id": "client", "refresh_token": "refresh-canary"}
	credentials, patch, err := NormalizeMailCodeMailboxCredentials(MailCodeProviderTypeOutlook, nil, existing, "user@example.com")
	require.NoError(t, err)
	require.Equal(t, existing, credentials)
	require.Equal(t, existing, patch)
	require.NotContains(t, credentials, "password")
	require.True(t, MailCodeMailboxCredentialsConfigured(MailCodeProviderTypeOutlook, credentials))
	credentials, patch, err = NormalizeMailCodeMailboxCredentials(MailCodeProviderTypeOutlook, existing, map[string]any{"password": ""}, "user@example.com")
	require.NoError(t, err)
	require.Equal(t, existing, credentials)
	require.Empty(t, patch)
	require.NotContains(t, credentials, "password")

	credentials, patch, err = NormalizeMailCodeMailboxCredentials(MailCodeProviderTypeOutlook, existing, map[string]any{"password": " password-canary \t"}, "user@example.com")
	require.NoError(t, err)
	require.Equal(t, " password-canary \t", credentials["password"])
	require.Equal(t, map[string]any{"password": " password-canary \t"}, patch)
	require.Equal(t, "client", credentials["client_id"])
	require.Equal(t, "refresh-canary", credentials["refresh_token"])
	require.NotContains(t, existing, "password")
	_, _, err = NormalizeMailCodeMailboxCredentials(MailCodeProviderTypeOutlook, existing, map[string]any{"password": 123}, "user@example.com")
	require.ErrorIs(t, err, ErrMailCodeMailboxInvalid)
}

func TestMailCodeOutlookCredentialsConfiguredRequiresOAuthFields(t *testing.T) {
	for _, credentials := range []map[string]any{
		{"password": "password-canary"},
		{"client_id": "client", "password": "password-canary"},
		{"refresh_token": "refresh-canary", "password": "password-canary"},
	} {
		require.False(t, MailCodeMailboxCredentialsConfigured(MailCodeProviderTypeOutlook, credentials))
	}
	require.True(t, MailCodeMailboxCredentialsConfigured(MailCodeProviderTypeOutlook, map[string]any{"client_id": "client", "refresh_token": "refresh-canary"}))
	require.True(t, MailCodeMailboxCredentialsConfigured(MailCodeProviderTypeOutlook, map[string]any{"client_id": "client", "refresh_token": "refresh-canary", "password": "password-canary"}))
}

func TestMailCodeServiceProviderConfigAndTypeValidation(t *testing.T) {
	for _, tc := range []struct {
		name         string
		providerType string
		config       map[string]any
	}{
		{"unknown", "unknown", nil},
		{"missing-host", MailCodeProviderTypeIMAP, nil},
		{"url-host", MailCodeProviderTypeIMAP, map[string]any{"host": "https://imap.example.com"}},
		{"port-in-host", MailCodeProviderTypeIMAP, map[string]any{"host": "imap.example.com:993"}},
		{"bad-port", MailCodeProviderTypeIMAP, map[string]any{"host": "imap.example.com", "port": 65536}},
		{"fraction-port", MailCodeProviderTypeIMAP, map[string]any{"host": "imap.example.com", "port": 99.3}},
		{"tls-option", MailCodeProviderTypeIMAP, map[string]any{"host": "imap.example.com", "tls": false}},
		{"outlook-url", MailCodeProviderTypeOutlook, map[string]any{"base_url": "https://example.com"}},
		{"bad-duration", MailCodeProviderTypeOutlook, map[string]any{"max_wait_seconds": 601}},
		{"nan-duration", MailCodeProviderTypeOutlook, map[string]any{"timeout_seconds": "NaN"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewMailCodeService(newMemoryMailCodeProviderRepo(), newMemoryMailCodeMailboxRepo(), nil)
			_, err := svc.CreateProvider(context.Background(), MailCodeProviderInput{Name: "mail", Type: tc.providerType, Config: tc.config})
			require.ErrorIs(t, err, ErrMailCodeProviderInvalid)
		})
	}
	ctx := context.Background()
	providers, mailboxes := newMemoryMailCodeProviderRepo(), newMemoryMailCodeMailboxRepo()
	svc := NewMailCodeService(providers, mailboxes, nil)
	provider, err := svc.CreateProvider(ctx, MailCodeProviderInput{Name: "imap", Type: MailCodeProviderTypeIMAP, Config: map[string]any{"host": "imap.example.com"}})
	require.NoError(t, err)
	require.Equal(t, 993, provider.Config["port"])
	_, err = svc.CreateMailbox(ctx, provider.ID, MailCodeMailboxInput{Email: "one@example.com", Credentials: map[string]any{"password": "secret"}})
	require.NoError(t, err)
	_, err = svc.UpdateProvider(ctx, provider.ID, MailCodeProviderInput{Type: MailCodeProviderTypeOutlook, Config: map[string]any{}})
	require.ErrorIs(t, err, ErrMailCodeProviderInvalid)
}

func TestMailCodeServiceInbucketPreservesLegacyDurationsOnProviderEdits(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config map[string]any
	}{
		{"positive-durations", map[string]any{"timeout_seconds": 300, "poll_interval_seconds": "120", "max_wait_seconds": 900}},
		{"default-durations", map[string]any{"timeout_seconds": nil, "poll_interval_seconds": nil, "max_wait_seconds": nil}},
		{"typed-durations", map[string]any{"timeout_seconds": json.Number("300"), "poll_interval_seconds": 90 * time.Second, "max_wait_seconds": float32(900)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			providers := newMemoryMailCodeProviderRepo()
			tc.config["base_url"] = "https://mail.example.com"
			legacy := &MailCodeProvider{Name: "legacy", Type: MailCodeProviderTypeInbucket, Enabled: true, Config: tc.config}
			require.NoError(t, providers.Create(ctx, legacy))
			svc := NewMailCodeService(providers, newMemoryMailCodeMailboxRepo(), nil)
			updated, err := svc.UpdateProvider(ctx, legacy.ID, MailCodeProviderInput{Name: "renamed"})
			require.NoError(t, err)
			require.Equal(t, "renamed", updated.Name)
			require.Equal(t, tc.config, updated.Config)
			enabled := false
			updated, err = svc.UpdateProvider(ctx, legacy.ID, MailCodeProviderInput{Enabled: &enabled})
			require.NoError(t, err)
			require.False(t, updated.Enabled)
			require.Equal(t, tc.config, updated.Config)
			created, err := svc.CreateProvider(ctx, MailCodeProviderInput{Name: "imported", Type: MailCodeProviderTypeInbucket, Config: tc.config})
			require.NoError(t, err)
			require.Equal(t, tc.config, created.Config)
		})
	}
}

func TestMailCodeTerminalErrorPreservesPublicApplicationError(t *testing.T) {
	err := fmt.Errorf("fetch mailbox: %w", NewTerminalMailCodeError("MAIL_CODE_AUTH_FAILED", "mailbox authentication failed"))
	require.True(t, IsTerminalMailCodeError(err))
	require.False(t, IsTerminalMailCodeError(fmt.Errorf("temporary error")))
	require.Equal(t, 400, infraerrors.Code(err))
	require.Equal(t, "MAIL_CODE_AUTH_FAILED", infraerrors.Reason(err))
	require.Equal(t, "mailbox authentication failed", infraerrors.Message(err))
	for _, providerType := range []string{MailCodeProviderTypeOutlook, MailCodeProviderTypeIMAP} {
		require.True(t, MailCodeProviderRequiresCredentials(providerType))
		require.False(t, MailCodeMailboxCredentialsConfigured(providerType, nil))
	}
	require.False(t, MailCodeProviderRequiresCredentials(MailCodeProviderTypeInbucket))
	require.True(t, MailCodeMailboxCredentialsConfigured(MailCodeProviderTypeInbucket, nil))
}

type mailboxTestFetcher struct {
	tests, polls, lists int
	mailbox             string
}

func (f *mailboxTestFetcher) ListMessages(context.Context, *MailCodeProvider, string) ([]MailCodeMessageSummary, error) {
	f.lists++
	return nil, nil
}
func (f *mailboxTestFetcher) GetMessage(context.Context, *MailCodeProvider, string, string) (*MailCodeMessage, error) {
	return nil, nil
}
func (f *mailboxTestFetcher) WaitForOpenAICode(context.Context, *MailCodeProvider, string, time.Time) (*MailCodeOTPResult, error) {
	f.polls++
	return nil, nil
}
func (f *mailboxTestFetcher) Test(context.Context, *MailCodeProvider) error { return nil }
func (f *mailboxTestFetcher) TestMailbox(_ context.Context, _ *MailCodeProvider, mailbox string) error {
	f.tests++
	f.mailbox = mailbox
	return nil
}

func TestMailCodeServiceTestMailboxDoesNotConsumeOTP(t *testing.T) {
	ctx := context.Background()
	providers, mailboxes := newMemoryMailCodeProviderRepo(), newMemoryMailCodeMailboxRepo()
	provider := &MailCodeProvider{Name: "imap", Type: MailCodeProviderTypeIMAP, Enabled: true}
	require.NoError(t, providers.Create(ctx, provider))
	fetcher := &mailboxTestFetcher{}
	svc := NewMailCodeService(providers, mailboxes, fetcher)
	box, err := svc.CreateMailbox(ctx, provider.ID, MailCodeMailboxInput{Email: "user+tag@example.com", Credentials: map[string]any{"password": "password"}})
	require.NoError(t, err)
	require.NoError(t, svc.TestMailbox(ctx, provider.ID, box.ID))
	require.Equal(t, 1, fetcher.tests)
	require.Equal(t, box.Email, fetcher.mailbox)
	require.Zero(t, fetcher.polls)
	require.Zero(t, fetcher.lists)
	mailboxes.items[box.ID].Credentials = nil
	err = svc.TestMailbox(ctx, provider.ID, box.ID)
	require.True(t, IsTerminalMailCodeError(err))
	require.Equal(t, 1, fetcher.tests)
}

func (r *memoryMailCodeMailboxRepo) UpdateCredentials(ctx context.Context, providerID, mailboxID int64, input map[string]any) error {
	box, err := r.GetByProviderAndID(ctx, providerID, mailboxID)
	if err != nil {
		return err
	}
	credentials, _, err := NormalizeMailCodeMailboxCredentials(box.ProviderType, box.Credentials, input, "")
	if err != nil {
		return err
	}
	r.items[mailboxID].Credentials = credentials
	return nil
}

func (r *memoryMailCodeMailboxRepo) UpdateOutlookRefreshToken(ctx context.Context, providerID, mailboxID int64, clientID, refreshToken, newToken string) (bool, error) {
	box, err := r.GetByProviderAndID(ctx, providerID, mailboxID)
	if err != nil {
		return false, err
	}
	if box.Credentials["client_id"] != clientID || box.Credentials["refresh_token"] != refreshToken {
		return false, nil
	}
	r.items[mailboxID].Credentials["refresh_token"] = newToken
	return true, nil
}
