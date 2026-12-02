package repository

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestMailCodeMailboxRepositoryCredentialsWritesAreIsolated(t *testing.T) {
	ctx := context.Background()
	providers, mailboxes, client := newMailCodeEntRepos(t)
	credentialsRepo := mailboxes.(service.MailCodeMailboxCredentialsRepository)
	provider := &service.MailCodeProvider{Name: "outlook", Type: service.MailCodeProviderTypeOutlook, Enabled: true}
	require.NoError(t, providers.Create(ctx, provider))
	first := &service.MailCodeMailbox{ProviderID: provider.ID, Email: "user+tag@one.example", Mailbox: "user+tag@one.example", Status: service.MailCodeMailboxStatusActive, Credentials: map[string]any{"client_id": "first-client", "refresh_token": "first-secret", "password": " first-password ", "future": "preserved"}}
	second := &service.MailCodeMailbox{ProviderID: provider.ID, Email: "user+tag@two.example", Mailbox: "user+tag@two.example", Status: service.MailCodeMailboxStatusActive, Credentials: map[string]any{"client_id": "second-client", "refresh_token": "second-secret"}}
	require.NoError(t, mailboxes.Create(ctx, first))
	require.NoError(t, mailboxes.Create(ctx, second))
	stale, err := mailboxes.GetByID(ctx, first.ID)
	require.NoError(t, err)
	require.Equal(t, " first-password ", stale.Credentials["password"])
	for _, old := range []struct{ client, token string }{{"wrong-client", "first-secret"}, {"first-client", "wrong-token"}} {
		updated, err := credentialsRepo.UpdateOutlookRefreshToken(ctx, provider.ID, first.ID, old.client, old.token, "not-applied")
		require.NoError(t, err)
		require.False(t, updated)
	}
	updated, err := credentialsRepo.UpdateOutlookRefreshToken(ctx, provider.ID, first.ID, "first-client", "first-secret", "rotated-secret")
	require.NoError(t, err)
	require.True(t, updated)
	notes := "ordinary edit"
	stale.Notes = &notes
	stale.Status = service.MailCodeMailboxStatusDisabled
	require.NoError(t, mailboxes.Update(ctx, stale))
	require.Equal(t, "rotated-secret", stale.Credentials["refresh_token"])
	require.Equal(t, " first-password ", stale.Credentials["password"])
	require.NoError(t, credentialsRepo.UpdateCredentials(ctx, provider.ID, first.ID, map[string]any{"client_id": "", "refresh_token": " ", "password": ""}))
	got, err := mailboxes.GetByID(ctx, first.ID)
	require.NoError(t, err)
	require.Equal(t, " first-password ", got.Credentials["password"])
	require.ErrorIs(t, credentialsRepo.UpdateCredentials(ctx, provider.ID, first.ID, map[string]any{"client_id": "admin-client"}), service.ErrMailCodeMailboxInvalid)
	require.ErrorIs(t, credentialsRepo.UpdateCredentials(ctx, provider.ID, first.ID, map[string]any{"username": "rejected-secret"}), service.ErrMailCodeMailboxInvalid)
	require.NoError(t, credentialsRepo.UpdateCredentials(ctx, provider.ID, first.ID, map[string]any{"password": " replacement-password "}))
	require.NoError(t, credentialsRepo.UpdateCredentials(ctx, provider.ID, first.ID, map[string]any{"client_id": "admin-client", "refresh_token": "admin-secret"}))
	updated, err = credentialsRepo.UpdateOutlookRefreshToken(ctx, provider.ID, first.ID, "first-client", "rotated-secret", "obsolete-secret")
	require.NoError(t, err)
	require.False(t, updated)
	got, err = mailboxes.GetByID(ctx, first.ID)
	require.NoError(t, err)
	require.Equal(t, "admin-client", got.Credentials["client_id"])
	require.Equal(t, "admin-secret", got.Credentials["refresh_token"])
	require.Equal(t, " replacement-password ", got.Credentials["password"])
	require.Equal(t, "preserved", got.Credentials["future"])
	other, err := mailboxes.GetByID(ctx, second.ID)
	require.NoError(t, err)
	require.Equal(t, "second-secret", other.Credentials["refresh_token"])
	require.NotContains(t, other.Credentials, "password")
	entity, err := client.MailCodeMailbox.Get(ctx, first.ID)
	require.NoError(t, err)
	require.Equal(t, " replacement-password ", entity.Credentials["password"])
	raw, err := json.Marshal(entity)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "admin-secret")
	require.NotContains(t, string(raw), "replacement-password")
	require.NotContains(t, string(raw), "credentials")
	require.NotContains(t, entity.String(), "admin-secret")
	require.NotContains(t, entity.String(), "replacement-password")
	require.NoError(t, mailboxes.Delete(ctx, first.ID))
	updated, err = credentialsRepo.UpdateOutlookRefreshToken(ctx, provider.ID, first.ID, "admin-client", "admin-secret", "deleted-secret")
	require.NoError(t, err)
	require.False(t, updated)
}

func TestMailCodeMailboxRepositoryOutlookPreservesWhitespaceOnlyPassword(t *testing.T) {
	ctx := context.Background()
	providers, mailboxes, _ := newMailCodeEntRepos(t)
	provider := &service.MailCodeProvider{Name: "outlook", Type: service.MailCodeProviderTypeOutlook, Enabled: true}
	require.NoError(t, providers.Create(ctx, provider))
	box := &service.MailCodeMailbox{ProviderID: provider.ID, Email: "user@example.com", Mailbox: "user@example.com", Status: service.MailCodeMailboxStatusActive, Credentials: map[string]any{"client_id": "client", "refresh_token": "refresh-canary", "password": "   "}}
	require.NoError(t, mailboxes.Create(ctx, box))
	got, err := mailboxes.GetByID(ctx, box.ID)
	require.NoError(t, err)
	require.Equal(t, "   ", got.Credentials["password"])
	credentialsRepo := mailboxes.(service.MailCodeMailboxCredentialsRepository)
	require.NoError(t, credentialsRepo.UpdateCredentials(ctx, provider.ID, box.ID, map[string]any{"password": " \t "}))
	require.NoError(t, credentialsRepo.UpdateCredentials(ctx, provider.ID, box.ID, map[string]any{"password": ""}))
	updated, err := credentialsRepo.UpdateOutlookRefreshToken(ctx, provider.ID, box.ID, "client", "refresh-canary", "rotated-canary")
	require.NoError(t, err)
	require.True(t, updated)
	got, err = mailboxes.GetByID(ctx, box.ID)
	require.NoError(t, err)
	require.Equal(t, " \t ", got.Credentials["password"])
	require.Equal(t, "client", got.Credentials["client_id"])
	require.Equal(t, "rotated-canary", got.Credentials["refresh_token"])
}

func TestMailCodeMailboxRepositoryIMAPCredentialPatchPreservesPassword(t *testing.T) {
	ctx := context.Background()
	providers, mailboxes, _ := newMailCodeEntRepos(t)
	provider := &service.MailCodeProvider{Name: "imap", Type: service.MailCodeProviderTypeIMAP, Enabled: true}
	require.NoError(t, providers.Create(ctx, provider))
	box := &service.MailCodeMailbox{ProviderID: provider.ID, Email: "user@example.com", Mailbox: "user@example.com", Status: service.MailCodeMailboxStatusActive, Credentials: map[string]any{"username": "user@example.com", "password": " password-canary "}}
	require.NoError(t, mailboxes.Create(ctx, box))
	credentialsRepo := mailboxes.(service.MailCodeMailboxCredentialsRepository)
	require.NoError(t, credentialsRepo.UpdateCredentials(ctx, provider.ID, box.ID, map[string]any{"username": "custom-login", "password": " \t "}))
	got, err := mailboxes.GetByID(ctx, box.ID)
	require.NoError(t, err)
	require.Equal(t, "custom-login", got.Credentials["username"])
	require.Equal(t, " password-canary ", got.Credentials["password"])
	require.NoError(t, credentialsRepo.UpdateCredentials(ctx, provider.ID, box.ID, map[string]any{"password": " replacement-canary "}))
	got, err = mailboxes.GetByID(ctx, box.ID)
	require.NoError(t, err)
	require.Equal(t, " replacement-canary ", got.Credentials["password"])
}
