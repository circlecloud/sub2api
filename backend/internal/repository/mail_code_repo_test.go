package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "modernc.org/sqlite"
)

func newMailCodeEntRepos(t *testing.T) (service.MailCodeProviderRepository, service.MailCodeMailboxRepository, *dbent.Client) {
	t.Helper()
	dbName := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=memory&cache=shared&_fk=1", dbName))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })

	return NewMailCodeProviderRepository(client), NewMailCodeMailboxRepository(client), client
}

func TestMailCodeProviderRepositorySetDefaultKeepsSingleDefault(t *testing.T) {
	providerRepo, _, _ := newMailCodeEntRepos(t)
	ctx := context.Background()

	first := &service.MailCodeProvider{Name: "first", Type: service.MailCodeProviderTypeInbucket, Enabled: true, Config: map[string]any{"base_url": "http://one"}}
	second := &service.MailCodeProvider{Name: "second", Type: service.MailCodeProviderTypeInbucket, Enabled: true, Config: map[string]any{"base_url": "http://two"}}
	require.NoError(t, providerRepo.Create(ctx, first))
	require.NoError(t, providerRepo.Create(ctx, second))

	require.NoError(t, providerRepo.SetDefault(ctx, first.ID))
	require.NoError(t, providerRepo.SetDefault(ctx, second.ID))

	providers, err := providerRepo.List(ctx)
	require.NoError(t, err)
	var defaults []service.MailCodeProvider
	for _, provider := range providers {
		if provider.IsDefault {
			defaults = append(defaults, provider)
		}
	}
	require.Len(t, defaults, 1)
	require.Equal(t, second.ID, defaults[0].ID)

	got, err := providerRepo.GetDefault(ctx)
	require.NoError(t, err)
	require.Equal(t, second.ID, got.ID)
}

func TestMailCodeMailboxRepositoryUniqueConstraints(t *testing.T) {
	providerRepo, mailboxRepo, client := newMailCodeEntRepos(t)
	ctx := context.Background()

	provider := &service.MailCodeProvider{Name: "main", Type: service.MailCodeProviderTypeInbucket, Enabled: true, Config: map[string]any{}}
	require.NoError(t, providerRepo.Create(ctx, provider))

	mailbox := &service.MailCodeMailbox{
		ProviderID: provider.ID,
		Email:      "user@example.com",
		Mailbox:    "user",
		Status:     service.MailCodeMailboxStatusActive,
		Metadata:   map[string]any{},
	}
	require.NoError(t, mailboxRepo.Create(ctx, mailbox))

	err := mailboxRepo.Create(ctx, &service.MailCodeMailbox{
		ProviderID: provider.ID,
		Email:      "user@example.com",
		Mailbox:    "user2",
		Status:     service.MailCodeMailboxStatusActive,
		Metadata:   map[string]any{},
	})
	require.ErrorIs(t, err, service.ErrMailCodeMailboxAlreadyExists)

	err = mailboxRepo.Create(ctx, &service.MailCodeMailbox{
		ProviderID: provider.ID,
		Email:      "other@example.com",
		Mailbox:    "user",
		Status:     service.MailCodeMailboxStatusActive,
		Metadata:   map[string]any{},
	})
	require.ErrorIs(t, err, service.ErrMailCodeMailboxAlreadyExists)

	require.NoError(t, mailboxRepo.Delete(ctx, mailbox.ID))
	recreated := &service.MailCodeMailbox{
		ProviderID: provider.ID,
		Email:      "user@example.com",
		Mailbox:    "user",
		Status:     service.MailCodeMailboxStatusActive,
		Metadata:   map[string]any{},
	}
	require.NoError(t, mailboxRepo.Create(ctx, recreated), "soft-deleted mailbox should not occupy active unique indexes")

	account, err := client.Account.Create().
		SetName("account-1").
		SetPlatform("openai").
		SetType("oauth").
		Save(ctx)
	require.NoError(t, err)

	recreated.BoundAccountID = &account.ID
	require.NoError(t, mailboxRepo.Update(ctx, recreated))
	err = mailboxRepo.Create(ctx, &service.MailCodeMailbox{
		ProviderID:     provider.ID,
		Email:          "bound@example.com",
		Mailbox:        "bound",
		Status:         service.MailCodeMailboxStatusActive,
		BoundAccountID: &account.ID,
		Metadata:       map[string]any{},
	})
	require.ErrorIs(t, err, service.ErrMailCodeAccountAlreadyBound)
}
