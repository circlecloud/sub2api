//go:build integration

package repository

import (
	"context"
	"testing"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// This fixture runs exclusively against the disposable PostgreSQL migration harness.
func TestMailCodeMailboxCredentialsPostgres(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	providers := NewMailCodeProviderRepository(tx.Client())
	mailboxes := NewMailCodeMailboxRepository(tx.Client())
	credentialsRepo := mailboxes.(service.MailCodeMailboxCredentialsRepository)
	provider := &service.MailCodeProvider{Name: "pg-outlook", Type: service.MailCodeProviderTypeOutlook, Enabled: true}
	require.NoError(t, providers.Create(ctx, provider))

	rows, err := tx.QueryContext(ctx, `INSERT INTO mail_code_mailboxes (provider_id,email,mailbox) VALUES ($1,'default@example.com','default@example.com') RETURNING id,credentials::text,pg_typeof(credentials)::text`, provider.ID)
	require.NoError(t, err)
	require.True(t, rows.Next())
	var mailboxID int64
	var defaultValue, columnType string
	require.NoError(t, rows.Scan(&mailboxID, &defaultValue, &columnType))
	require.NoError(t, rows.Close())
	require.JSONEq(t, `{}`, defaultValue)
	require.Equal(t, "jsonb", columnType)

	require.NoError(t, credentialsRepo.UpdateCredentials(ctx, provider.ID, mailboxID, map[string]any{"client_id": "client-one", "refresh_token": "refresh-one"}))
	stale, err := mailboxes.GetByID(ctx, mailboxID)
	require.NoError(t, err)
	require.Equal(t, "refresh-one", stale.Credentials["refresh_token"])
	for _, expected := range []struct{ client, token string }{{"client-two", "refresh-one"}, {"client-one", "refresh-two"}} {
		updated, err := credentialsRepo.UpdateOutlookRefreshToken(ctx, provider.ID, mailboxID, expected.client, expected.token, "not-applied")
		require.NoError(t, err)
		require.False(t, updated)
	}
	updated, err := credentialsRepo.UpdateOutlookRefreshToken(ctx, provider.ID, mailboxID, "client-one", "refresh-one", "rotated-one")
	require.NoError(t, err)
	require.True(t, updated)

	notes := "status and notes edit"
	stale.Notes = &notes
	stale.Status = service.MailCodeMailboxStatusDisabled
	require.NoError(t, mailboxes.Update(ctx, stale))
	got, err := mailboxes.GetByID(ctx, mailboxID)
	require.NoError(t, err)
	require.Equal(t, "rotated-one", got.Credentials["refresh_token"])
	require.Equal(t, notes, *got.Notes)
	require.Equal(t, service.MailCodeMailboxStatusDisabled, got.Status)

	require.NoError(t, credentialsRepo.UpdateCredentials(ctx, provider.ID, mailboxID, map[string]any{"client_id": "admin-client", "refresh_token": "admin-refresh"}))
	updated, err = credentialsRepo.UpdateOutlookRefreshToken(ctx, provider.ID, mailboxID, "client-one", "rotated-one", "obsolete-refresh")
	require.NoError(t, err)
	require.False(t, updated)
	got, err = mailboxes.GetByID(ctx, mailboxID)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"client_id": "admin-client", "refresh_token": "admin-refresh"}, got.Credentials)
	require.NoError(t, mailboxes.Delete(ctx, mailboxID))
	updated, err = credentialsRepo.UpdateOutlookRefreshToken(ctx, provider.ID, mailboxID, "admin-client", "admin-refresh", "deleted-refresh")
	require.NoError(t, err)
	require.False(t, updated)
}

func TestMailCodeMailboxCredentialPatchRacePostgres(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	client := tx.Client()
	providers := NewMailCodeProviderRepository(client)
	mailboxes := NewMailCodeMailboxRepository(client)
	provider := &service.MailCodeProvider{Name: "patch-race", Type: service.MailCodeProviderTypeOutlook, Enabled: true}
	require.NoError(t, providers.Create(ctx, provider))
	box := &service.MailCodeMailbox{ProviderID: provider.ID, Email: "patch@example.com", Mailbox: "patch@example.com", Status: service.MailCodeMailboxStatusActive, Credentials: map[string]any{"client_id": "same-client", "refresh_token": "old-token"}}
	require.NoError(t, mailboxes.Create(ctx, box))
	intervened := false
	client.MailCodeMailbox.Use(func(next dbent.Mutator) dbent.Mutator {
		return dbent.MutateFunc(func(ctx context.Context, mutation dbent.Mutation) (dbent.Value, error) {
			if !intervened {
				intervened = true
				if _, err := tx.ExecContext(ctx, `UPDATE mail_code_mailboxes SET credentials=jsonb_set(credentials,'{refresh_token}','"rotated-token"'::jsonb) WHERE id=$1`, box.ID); err != nil {
					return nil, err
				}
			}
			return next.Mutate(ctx, mutation)
		})
	})
	require.NoError(t, mailboxes.(service.MailCodeMailboxCredentialsRepository).UpdateCredentials(ctx, provider.ID, box.ID, map[string]any{"client_id": "same-client", "refresh_token": ""}))
	require.True(t, intervened)
	got, err := mailboxes.GetByID(ctx, box.ID)
	require.NoError(t, err)
	require.Equal(t, "rotated-token", got.Credentials["refresh_token"])
}

func TestMailCodeMailboxRefreshCASRacePostgres(t *testing.T) {
	for _, tc := range []struct{ name, mutation string }{
		{"authorization-edit", `UPDATE mail_code_mailboxes SET credentials='{"client_id":"admin-client","refresh_token":"admin-token"}'::jsonb WHERE id=$1`},
		{"soft-delete", `UPDATE mail_code_mailboxes SET deleted_at=NOW() WHERE id=$1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := testEntTx(t)
			ctx := dbent.NewTxContext(context.Background(), tx)
			client := tx.Client()
			providers := NewMailCodeProviderRepository(client)
			mailboxes := NewMailCodeMailboxRepository(client)
			provider := &service.MailCodeProvider{Name: "cas-race", Type: service.MailCodeProviderTypeOutlook, Enabled: true}
			require.NoError(t, providers.Create(ctx, provider))
			box := &service.MailCodeMailbox{ProviderID: provider.ID, Email: "race@example.com", Mailbox: "race@example.com", Status: service.MailCodeMailboxStatusActive, Credentials: map[string]any{"client_id": "old-client", "refresh_token": "old-token"}}
			require.NoError(t, mailboxes.Create(ctx, box))
			intervened := false
			client.MailCodeMailbox.Use(func(next dbent.Mutator) dbent.Mutator {
				return dbent.MutateFunc(func(ctx context.Context, mutation dbent.Mutation) (dbent.Value, error) {
					// Inject the administrator's write after the repository snapshot was read,
					// immediately before the conditional UPDATE reaches PostgreSQL.
					if !intervened {
						intervened = true
						if _, err := tx.ExecContext(ctx, tc.mutation, box.ID); err != nil {
							return nil, err
						}
					}
					return next.Mutate(ctx, mutation)
				})
			})
			updated, err := mailboxes.(service.MailCodeMailboxCredentialsRepository).UpdateOutlookRefreshToken(ctx, provider.ID, box.ID, "old-client", "old-token", "obsolete-token")
			require.NoError(t, err)
			require.True(t, intervened)
			require.False(t, updated)
			rows, err := tx.QueryContext(ctx, `SELECT credentials->>'refresh_token' FROM mail_code_mailboxes WHERE id=$1`, box.ID)
			require.NoError(t, err)
			require.True(t, rows.Next())
			var token string
			require.NoError(t, rows.Scan(&token))
			require.NoError(t, rows.Close())
			if tc.name == "authorization-edit" {
				require.Equal(t, "admin-token", token)
			} else {
				require.Equal(t, "old-token", token)
			}
		})
	}
}
