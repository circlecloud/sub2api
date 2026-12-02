package repository

import (
	"context"
	"fmt"
	"strings"

	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqljson"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbmailcodemailbox "github.com/Wei-Shaw/sub2api/ent/mailcodemailbox"
	dbmailcodeprovider "github.com/Wei-Shaw/sub2api/ent/mailcodeprovider"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type mailCodeProviderRepository struct {
	client *dbent.Client
}

func NewMailCodeProviderRepository(client *dbent.Client) service.MailCodeProviderRepository {
	return &mailCodeProviderRepository{client: client}
}

func (r *mailCodeProviderRepository) Create(ctx context.Context, provider *service.MailCodeProvider) error {
	if provider == nil {
		return nil
	}
	client := clientFromContext(ctx, r.client)
	created, err := client.MailCodeProvider.Create().
		SetName(provider.Name).
		SetType(provider.Type).
		SetEnabled(provider.Enabled).
		SetIsDefault(provider.IsDefault).
		SetConfig(cloneMapForRepo(provider.Config)).
		Save(ctx)
	if err != nil {
		return translatePersistenceError(err, nil, service.ErrMailCodeProviderAlreadyExists)
	}
	applyMailCodeProviderEntity(provider, created)
	return nil
}

func (r *mailCodeProviderRepository) List(ctx context.Context) ([]service.MailCodeProvider, error) {
	client := clientFromContext(ctx, r.client)
	providers, err := client.MailCodeProvider.Query().
		Order(dbent.Desc(dbmailcodeprovider.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]service.MailCodeProvider, 0, len(providers))
	for _, provider := range providers {
		out = append(out, *mailCodeProviderEntityToService(provider))
	}
	return out, nil
}

func (r *mailCodeProviderRepository) GetByID(ctx context.Context, id int64) (*service.MailCodeProvider, error) {
	client := clientFromContext(ctx, r.client)
	provider, err := client.MailCodeProvider.Query().Where(dbmailcodeprovider.IDEQ(id)).Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrMailCodeProviderNotFound, nil)
	}
	return mailCodeProviderEntityToService(provider), nil
}

func (r *mailCodeProviderRepository) GetDefault(ctx context.Context) (*service.MailCodeProvider, error) {
	client := clientFromContext(ctx, r.client)
	provider, err := client.MailCodeProvider.Query().Where(dbmailcodeprovider.IsDefault(true)).Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrMailCodeProviderNotFound, nil)
	}
	return mailCodeProviderEntityToService(provider), nil
}

func (r *mailCodeProviderRepository) Update(ctx context.Context, provider *service.MailCodeProvider) error {
	if provider == nil {
		return nil
	}
	client := clientFromContext(ctx, r.client)
	updated, err := client.MailCodeProvider.UpdateOneID(provider.ID).
		SetName(provider.Name).
		SetType(provider.Type).
		SetEnabled(provider.Enabled).
		SetIsDefault(provider.IsDefault).
		SetConfig(cloneMapForRepo(provider.Config)).
		Save(ctx)
	if err != nil {
		return translatePersistenceError(err, service.ErrMailCodeProviderNotFound, service.ErrMailCodeProviderAlreadyExists)
	}
	applyMailCodeProviderEntity(provider, updated)
	return nil
}

func (r *mailCodeProviderRepository) Delete(ctx context.Context, id int64) error {
	return mailCodeWithTx(ctx, r.client, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := txClient.MailCodeProvider.Query().Where(dbmailcodeprovider.IDEQ(id)).Only(txCtx); err != nil {
			return translatePersistenceError(err, service.ErrMailCodeProviderNotFound, nil)
		}
		if _, err := txClient.MailCodeMailbox.Delete().Where(dbmailcodemailbox.ProviderIDEQ(id)).Exec(txCtx); err != nil {
			return err
		}
		if _, err := txClient.MailCodeProvider.Delete().Where(dbmailcodeprovider.IDEQ(id)).Exec(txCtx); err != nil {
			return err
		}
		return nil
	})
}

func (r *mailCodeProviderRepository) SetDefault(ctx context.Context, id int64) error {
	return mailCodeWithTx(ctx, r.client, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := txClient.MailCodeProvider.Query().Where(dbmailcodeprovider.IDEQ(id)).Only(txCtx); err != nil {
			return translatePersistenceError(err, service.ErrMailCodeProviderNotFound, nil)
		}
		if _, err := txClient.MailCodeProvider.Update().Where(dbmailcodeprovider.IsDefault(true)).SetIsDefault(false).Save(txCtx); err != nil {
			return err
		}
		if _, err := txClient.MailCodeProvider.UpdateOneID(id).SetIsDefault(true).Save(txCtx); err != nil {
			return translatePersistenceError(err, service.ErrMailCodeProviderNotFound, service.ErrMailCodeProviderAlreadyExists)
		}
		return nil
	})
}

type mailCodeMailboxRepository struct {
	client *dbent.Client
}

func NewMailCodeMailboxRepository(client *dbent.Client) service.MailCodeMailboxRepository {
	return &mailCodeMailboxRepository{client: client}
}

func (r *mailCodeMailboxRepository) Create(ctx context.Context, mailbox *service.MailCodeMailbox) error {
	if mailbox == nil {
		return nil
	}
	client := clientFromContext(ctx, r.client)
	builder := client.MailCodeMailbox.Create().
		SetProviderID(mailbox.ProviderID).
		SetEmail(mailbox.Email).
		SetMailbox(mailbox.Mailbox).
		SetStatus(mailbox.Status).
		SetNillableNotes(mailbox.Notes).
		SetNillableBoundAccountID(mailbox.BoundAccountID).
		SetNillableLastSeenAt(mailbox.LastSeenAt).
		SetCredentials(cloneMapForRepo(mailbox.Credentials)).
		SetMetadata(cloneMapForRepo(mailbox.Metadata))
	created, err := builder.Save(ctx)
	if err != nil {
		return translateMailCodeMailboxPersistenceError(err, nil)
	}
	applyMailCodeMailboxEntity(mailbox, created)
	return nil
}

func (r *mailCodeMailboxRepository) ListByProviderID(ctx context.Context, providerID int64) ([]service.MailCodeMailbox, error) {
	client := clientFromContext(ctx, r.client)
	mailboxes, err := client.MailCodeMailbox.Query().
		Where(dbmailcodemailbox.ProviderIDEQ(providerID)).
		Order(dbent.Desc(dbmailcodemailbox.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]service.MailCodeMailbox, 0, len(mailboxes))
	for _, mailbox := range mailboxes {
		out = append(out, *mailCodeMailboxEntityToService(mailbox))
	}
	if err := attachMailCodeBoundAccounts(ctx, client, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *mailCodeMailboxRepository) GetByID(ctx context.Context, id int64) (*service.MailCodeMailbox, error) {
	client := clientFromContext(ctx, r.client)
	mailbox, err := client.MailCodeMailbox.Query().Where(dbmailcodemailbox.IDEQ(id)).Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrMailCodeMailboxNotFound, nil)
	}
	return mailCodeMailboxEntityToServiceWithAccount(ctx, client, mailbox)
}

func (r *mailCodeMailboxRepository) GetByProviderAndID(ctx context.Context, providerID, mailboxID int64) (*service.MailCodeMailbox, error) {
	client := clientFromContext(ctx, r.client)
	mailbox, err := client.MailCodeMailbox.Query().
		Where(dbmailcodemailbox.ProviderIDEQ(providerID), dbmailcodemailbox.IDEQ(mailboxID)).
		Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrMailCodeMailboxNotFound, nil)
	}
	return mailCodeMailboxEntityToServiceWithAccount(ctx, client, mailbox)
}

func (r *mailCodeMailboxRepository) GetByProviderAndEmail(ctx context.Context, providerID int64, email string) (*service.MailCodeMailbox, error) {
	client := clientFromContext(ctx, r.client)
	mailbox, err := client.MailCodeMailbox.Query().
		Where(dbmailcodemailbox.ProviderIDEQ(providerID), dbmailcodemailbox.EmailEQ(email)).
		Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrMailCodeMailboxNotFound, nil)
	}
	return mailCodeMailboxEntityToServiceWithAccount(ctx, client, mailbox)
}

func (r *mailCodeMailboxRepository) GetByProviderAndMailbox(ctx context.Context, providerID int64, mailboxName string) (*service.MailCodeMailbox, error) {
	client := clientFromContext(ctx, r.client)
	mailbox, err := client.MailCodeMailbox.Query().
		Where(dbmailcodemailbox.ProviderIDEQ(providerID), dbmailcodemailbox.MailboxEQ(mailboxName)).
		Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrMailCodeMailboxNotFound, nil)
	}
	return mailCodeMailboxEntityToServiceWithAccount(ctx, client, mailbox)
}

func (r *mailCodeMailboxRepository) GetByBoundAccountID(ctx context.Context, accountID int64) (*service.MailCodeMailbox, error) {
	client := clientFromContext(ctx, r.client)
	mailbox, err := client.MailCodeMailbox.Query().
		Where(dbmailcodemailbox.BoundAccountIDEQ(accountID)).
		Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrMailCodeMailboxNotFound, nil)
	}
	return mailCodeMailboxEntityToServiceWithAccount(ctx, client, mailbox)
}

func (r *mailCodeMailboxRepository) Update(ctx context.Context, mailbox *service.MailCodeMailbox) error {
	if mailbox == nil {
		return nil
	}
	client := clientFromContext(ctx, r.client)
	builder := client.MailCodeMailbox.UpdateOneID(mailbox.ID).
		SetProviderID(mailbox.ProviderID).
		SetEmail(mailbox.Email).
		SetMailbox(mailbox.Mailbox).
		SetStatus(mailbox.Status).
		SetMetadata(cloneMapForRepo(mailbox.Metadata))
	if mailbox.Notes != nil {
		builder.SetNotes(*mailbox.Notes)
	} else {
		builder.ClearNotes()
	}
	if mailbox.BoundAccountID != nil {
		builder.SetBoundAccountID(*mailbox.BoundAccountID)
	} else {
		builder.ClearBoundAccountID()
	}
	if mailbox.LastSeenAt != nil {
		builder.SetLastSeenAt(*mailbox.LastSeenAt)
	} else {
		builder.ClearLastSeenAt()
	}
	updated, err := builder.Save(ctx)
	if err != nil {
		return translateMailCodeMailboxPersistenceError(err, service.ErrMailCodeMailboxNotFound)
	}
	applyMailCodeMailboxEntity(mailbox, updated)
	return nil
}

// UpdateCredentials merges only supplied nonempty credential fields. The conditional
// update is retried against fresh state so an omitted refresh token is never restored
// from an older mailbox snapshot while OAuth rotates it concurrently.
func (r *mailCodeMailboxRepository) UpdateCredentials(ctx context.Context, providerID, mailboxID int64, input map[string]any) error {
	client := clientFromContext(ctx, r.client)
	provider, err := client.MailCodeProvider.Query().Where(dbmailcodeprovider.IDEQ(providerID)).Only(ctx)
	if err != nil {
		return translatePersistenceError(err, service.ErrMailCodeProviderNotFound, nil)
	}
	for attempt := 0; attempt < 8; attempt++ {
		mailbox, err := client.MailCodeMailbox.Query().Where(dbmailcodemailbox.IDEQ(mailboxID), dbmailcodemailbox.ProviderIDEQ(providerID)).Only(ctx)
		if err != nil {
			return translatePersistenceError(err, service.ErrMailCodeMailboxNotFound, nil)
		}
		credentials, patch, err := service.NormalizeMailCodeMailboxCredentials(provider.Type, mailbox.Credentials, input, "")
		if err != nil {
			return err
		}
		if len(patch) == 0 {
			return nil
		}
		if !service.MailCodeMailboxCredentialsConfigured(provider.Type, credentials) {
			return service.NewTerminalMailCodeError("MAIL_CODE_CREDENTIALS_REQUIRED", "mailbox credentials are not configured")
		}
		updated, err := client.MailCodeMailbox.Update().
			Where(dbmailcodemailbox.IDEQ(mailboxID), dbmailcodemailbox.ProviderIDEQ(providerID), dbmailcodemailbox.DeletedAtIsNil(), matchMailCodeCredentials(mailbox.Credentials)).
			SetCredentials(credentials).Save(ctx)
		if err != nil {
			return err
		}
		if updated > 0 {
			return nil
		}
	}
	return infraerrors.Conflict("MAIL_CODE_CREDENTIALS_CHANGED", "mailbox credentials changed; retry the update")
}

// UpdateOutlookRefreshToken only rotates the authorization that was actually used.
func (r *mailCodeMailboxRepository) UpdateOutlookRefreshToken(ctx context.Context, providerID, mailboxID int64, expectedClientID, expectedRefreshToken, newRefreshToken string) (bool, error) {
	if strings.TrimSpace(expectedClientID) == "" || strings.TrimSpace(expectedRefreshToken) == "" || strings.TrimSpace(newRefreshToken) == "" {
		return false, service.ErrMailCodeMailboxInvalid
	}
	client := clientFromContext(ctx, r.client)
	mailbox, err := client.MailCodeMailbox.Query().Where(dbmailcodemailbox.IDEQ(mailboxID), dbmailcodemailbox.ProviderIDEQ(providerID)).Only(ctx)
	if dbent.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if mailbox.Credentials["client_id"] != expectedClientID || mailbox.Credentials["refresh_token"] != expectedRefreshToken {
		return false, nil
	}
	credentials := cloneMapForRepo(mailbox.Credentials)
	credentials["refresh_token"] = newRefreshToken
	updated, err := client.MailCodeMailbox.Update().
		Where(dbmailcodemailbox.IDEQ(mailboxID), dbmailcodemailbox.ProviderIDEQ(providerID), dbmailcodemailbox.DeletedAtIsNil(), func(s *entsql.Selector) {
			s.Where(sqljson.ValueEQ(dbmailcodemailbox.FieldCredentials, expectedClientID, sqljson.Path("client_id")))
			s.Where(sqljson.ValueEQ(dbmailcodemailbox.FieldCredentials, expectedRefreshToken, sqljson.Path("refresh_token")))
		}).SetCredentials(credentials).Save(ctx)
	return updated > 0, err
}

func matchMailCodeCredentials(credentials map[string]any) func(*entsql.Selector) {
	return func(s *entsql.Selector) {
		for _, key := range []string{"client_id", "refresh_token", "username", "password"} {
			if value, exists := credentials[key]; exists {
				s.Where(sqljson.ValueEQ(dbmailcodemailbox.FieldCredentials, value, sqljson.Path(key)))
			} else {
				s.Where(entsql.Not(sqljson.HasKey(dbmailcodemailbox.FieldCredentials, sqljson.Path(key))))
			}
		}
	}
}

func (r *mailCodeMailboxRepository) Delete(ctx context.Context, id int64) error {
	client := clientFromContext(ctx, r.client)
	_, err := client.MailCodeMailbox.Delete().Where(dbmailcodemailbox.IDEQ(id)).Exec(ctx)
	return err
}

func (r *mailCodeMailboxRepository) BindAccount(ctx context.Context, mailboxID, accountID int64) error {
	client := clientFromContext(ctx, r.client)
	if _, err := client.Account.Query().Where(dbaccount.IDEQ(accountID)).Only(ctx); err != nil {
		return translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}
	_, err := client.MailCodeMailbox.UpdateOneID(mailboxID).
		SetBoundAccountID(accountID).
		Save(ctx)
	if err != nil {
		return translateMailCodeMailboxPersistenceError(err, service.ErrMailCodeMailboxNotFound)
	}
	return nil
}

func (r *mailCodeMailboxRepository) UnbindAccount(ctx context.Context, accountID int64) error {
	client := clientFromContext(ctx, r.client)
	_, err := client.MailCodeMailbox.Update().
		Where(dbmailcodemailbox.BoundAccountIDEQ(accountID)).
		ClearBoundAccountID().
		Save(ctx)
	return err
}

func mailCodeWithTx(ctx context.Context, client *dbent.Client, fn func(txCtx context.Context, txClient *dbent.Client) error) error {
	if tx := dbent.TxFromContext(ctx); tx != nil {
		return fn(ctx, tx.Client())
	}
	tx, err := client.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin mail code transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	if err := fn(txCtx, tx.Client()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit mail code transaction: %w", err)
	}
	return nil
}

func translateMailCodeMailboxPersistenceError(err error, notFound *infraerrors.ApplicationError) error {
	if err == nil {
		return nil
	}
	if isUniqueConstraintViolation(err) {
		message := strings.ToLower(err.Error())
		if strings.Contains(message, "bound_account") {
			return service.ErrMailCodeAccountAlreadyBound.WithCause(err)
		}
		return service.ErrMailCodeMailboxAlreadyExists.WithCause(err)
	}
	return translatePersistenceError(err, notFound, nil)
}

func mailCodeProviderEntityToService(provider *dbent.MailCodeProvider) *service.MailCodeProvider {
	if provider == nil {
		return nil
	}
	return &service.MailCodeProvider{
		ID:        provider.ID,
		Name:      provider.Name,
		Type:      provider.Type,
		Enabled:   provider.Enabled,
		IsDefault: provider.IsDefault,
		Config:    cloneMapForRepo(provider.Config),
		CreatedAt: provider.CreatedAt,
		UpdatedAt: provider.UpdatedAt,
	}
}

func applyMailCodeProviderEntity(dst *service.MailCodeProvider, src *dbent.MailCodeProvider) {
	if dst == nil || src == nil {
		return
	}
	mapped := mailCodeProviderEntityToService(src)
	*dst = *mapped
}

func mailCodeMailboxEntityToService(mailbox *dbent.MailCodeMailbox) *service.MailCodeMailbox {
	if mailbox == nil {
		return nil
	}
	out := &service.MailCodeMailbox{
		ID:             mailbox.ID,
		ProviderID:     mailbox.ProviderID,
		Email:          mailbox.Email,
		Mailbox:        mailbox.Mailbox,
		Status:         mailbox.Status,
		Notes:          mailbox.Notes,
		BoundAccountID: mailbox.BoundAccountID,
		LastSeenAt:     mailbox.LastSeenAt,
		Metadata:       cloneMapForRepo(mailbox.Metadata),
		Credentials:    cloneMapForRepo(mailbox.Credentials),
		CreatedAt:      mailbox.CreatedAt,
		UpdatedAt:      mailbox.UpdatedAt,
	}
	return out
}

func mailCodeMailboxEntityToServiceWithAccount(ctx context.Context, client *dbent.Client, mailbox *dbent.MailCodeMailbox) (*service.MailCodeMailbox, error) {
	out := mailCodeMailboxEntityToService(mailbox)
	if out == nil {
		return nil, nil
	}
	mailboxes := []service.MailCodeMailbox{*out}
	if err := attachMailCodeBoundAccounts(ctx, client, mailboxes); err != nil {
		return nil, err
	}
	return &mailboxes[0], nil
}

func attachMailCodeBoundAccounts(ctx context.Context, client *dbent.Client, mailboxes []service.MailCodeMailbox) error {
	ids := make([]int64, 0)
	seen := make(map[int64]struct{})
	for i := range mailboxes {
		if mailboxes[i].BoundAccountID == nil {
			continue
		}
		id := *mailboxes[i].BoundAccountID
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	accounts, err := client.Account.Query().Where(dbaccount.IDIn(ids...)).All(ctx)
	if err != nil {
		return err
	}
	summaries := make(map[int64]*service.MailCodeMailboxBoundAccount, len(accounts))
	for _, account := range accounts {
		summaries[account.ID] = &service.MailCodeMailboxBoundAccount{
			ID:       account.ID,
			Name:     account.Name,
			Platform: account.Platform,
			Type:     account.Type,
		}
	}
	for i := range mailboxes {
		if mailboxes[i].BoundAccountID == nil {
			continue
		}
		mailboxes[i].BoundAccount = summaries[*mailboxes[i].BoundAccountID]
	}
	return nil
}

func applyMailCodeMailboxEntity(dst *service.MailCodeMailbox, src *dbent.MailCodeMailbox) {
	if dst == nil || src == nil {
		return
	}
	mapped := mailCodeMailboxEntityToService(src)
	*dst = *mapped
}

func cloneMapForRepo(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
