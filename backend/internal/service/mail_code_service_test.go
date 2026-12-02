package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMailCodeServiceCreateMailboxReusesExistingEmailOrMailbox(t *testing.T) {
	ctx := context.Background()
	providerRepo := newMemoryMailCodeProviderRepo()
	mailboxRepo := newMemoryMailCodeMailboxRepo()
	provider := &MailCodeProvider{Name: "main", Type: MailCodeProviderTypeInbucket, Enabled: true, Config: map[string]any{}}
	require.NoError(t, providerRepo.Create(ctx, provider))
	existing := &MailCodeMailbox{
		ProviderID: provider.ID,
		Email:      "legacy@example.net",
		Mailbox:    "shared",
		Status:     MailCodeMailboxStatusActive,
		Metadata:   map[string]any{},
	}
	require.NoError(t, mailboxRepo.Create(ctx, existing))

	svc := NewMailCodeService(providerRepo, mailboxRepo, nil)
	sameEmail, err := svc.CreateMailbox(ctx, provider.ID, MailCodeMailboxInput{Email: "LEGACY@example.net"})
	require.NoError(t, err)
	require.Equal(t, existing.ID, sameEmail.ID)
	require.Equal(t, "legacy@example.net", sameEmail.Email)

	sameMailbox, err := svc.CreateMailbox(ctx, provider.ID, MailCodeMailboxInput{Email: "shared@example.com"})
	require.NoError(t, err)
	require.Equal(t, existing.ID, sameMailbox.ID)
	require.Equal(t, "shared", sameMailbox.Mailbox)
	require.Len(t, mailboxRepo.items, 1)
}

func TestMailCodeServiceImportMailboxesNormalizesAndSkipsDuplicates(t *testing.T) {
	ctx := context.Background()
	providerRepo := newMemoryMailCodeProviderRepo()
	mailboxRepo := newMemoryMailCodeMailboxRepo()
	provider := &MailCodeProvider{Name: "main", Type: MailCodeProviderTypeInbucket, Enabled: true, Config: map[string]any{}}
	require.NoError(t, providerRepo.Create(ctx, provider))
	require.NoError(t, mailboxRepo.Create(ctx, &MailCodeMailbox{
		ProviderID: provider.ID,
		Email:      "existing@example.com",
		Mailbox:    "existing",
		Status:     MailCodeMailboxStatusActive,
		Metadata:   map[string]any{},
	}))

	svc := NewMailCodeService(providerRepo, mailboxRepo, nil)
	result, err := svc.ImportMailboxes(ctx, provider.ID, MailCodeMailboxImportInput{Items: []MailCodeMailboxInput{
		{Email: " User@Example.COM "},
		{Email: "user@example.com"},
		{Email: "Other@Example.com", Mailbox: " user "},
		{Email: " existing@example.com "},
		{Email: "bad-address"},
	}})
	require.NoError(t, err)
	require.Equal(t, int64(1), result.Created)
	require.Equal(t, int64(4), result.Skipped)
	require.Equal(t, int64(0), result.Updated)
	require.Len(t, result.Mailboxes, 1)
	require.Len(t, result.Errors, 1)

	created := result.Mailboxes[0]
	require.Equal(t, "user@example.com", created.Email)
	require.Equal(t, "user", created.Mailbox)
	require.Equal(t, MailCodeMailboxStatusActive, created.Status)
}

type memoryMailCodeProviderRepo struct {
	nextID    int64
	items     map[int64]*MailCodeProvider
	defaultID int64
}

func newMemoryMailCodeProviderRepo() *memoryMailCodeProviderRepo {
	return &memoryMailCodeProviderRepo{items: make(map[int64]*MailCodeProvider)}
}

func (r *memoryMailCodeProviderRepo) Create(_ context.Context, provider *MailCodeProvider) error {
	r.nextID++
	provider.ID = r.nextID
	stored := *provider
	stored.Config = cloneMap(provider.Config)
	r.items[provider.ID] = &stored
	return nil
}

func (r *memoryMailCodeProviderRepo) List(_ context.Context) ([]MailCodeProvider, error) {
	out := make([]MailCodeProvider, 0, len(r.items))
	for _, item := range r.items {
		copy := *item
		out = append(out, copy)
	}
	return out, nil
}

func (r *memoryMailCodeProviderRepo) GetByID(_ context.Context, id int64) (*MailCodeProvider, error) {
	item, ok := r.items[id]
	if !ok {
		return nil, ErrMailCodeProviderNotFound
	}
	copy := *item
	copy.Config = cloneMap(item.Config)
	return &copy, nil
}

func (r *memoryMailCodeProviderRepo) GetDefault(_ context.Context) (*MailCodeProvider, error) {
	if r.defaultID == 0 {
		return nil, ErrMailCodeProviderNotFound
	}
	return r.GetByID(context.Background(), r.defaultID)
}

func (r *memoryMailCodeProviderRepo) Update(_ context.Context, provider *MailCodeProvider) error {
	if _, ok := r.items[provider.ID]; !ok {
		return ErrMailCodeProviderNotFound
	}
	stored := *provider
	stored.Config = cloneMap(provider.Config)
	r.items[provider.ID] = &stored
	return nil
}

func (r *memoryMailCodeProviderRepo) Delete(_ context.Context, id int64) error {
	delete(r.items, id)
	if r.defaultID == id {
		r.defaultID = 0
	}
	return nil
}

func (r *memoryMailCodeProviderRepo) SetDefault(_ context.Context, id int64) error {
	if _, ok := r.items[id]; !ok {
		return ErrMailCodeProviderNotFound
	}
	for _, item := range r.items {
		item.IsDefault = false
	}
	r.items[id].IsDefault = true
	r.defaultID = id
	return nil
}

type memoryMailCodeMailboxRepo struct {
	nextID int64
	items  map[int64]*MailCodeMailbox
}

func newMemoryMailCodeMailboxRepo() *memoryMailCodeMailboxRepo {
	return &memoryMailCodeMailboxRepo{items: make(map[int64]*MailCodeMailbox)}
}

func (r *memoryMailCodeMailboxRepo) Create(_ context.Context, mailbox *MailCodeMailbox) error {
	for _, item := range r.items {
		if item.ProviderID != mailbox.ProviderID {
			continue
		}
		if item.Email == mailbox.Email || item.Mailbox == mailbox.Mailbox {
			return ErrMailCodeMailboxAlreadyExists
		}
	}
	r.nextID++
	mailbox.ID = r.nextID
	stored := *mailbox
	stored.Metadata = cloneMap(mailbox.Metadata)
	stored.Credentials = cloneMap(mailbox.Credentials)
	r.items[mailbox.ID] = &stored
	return nil
}

func (r *memoryMailCodeMailboxRepo) ListByProviderID(_ context.Context, providerID int64) ([]MailCodeMailbox, error) {
	out := make([]MailCodeMailbox, 0)
	for _, item := range r.items {
		if item.ProviderID == providerID {
			copy := *item
			out = append(out, copy)
		}
	}
	return out, nil
}

func (r *memoryMailCodeMailboxRepo) GetByID(_ context.Context, id int64) (*MailCodeMailbox, error) {
	item, ok := r.items[id]
	if !ok {
		return nil, ErrMailCodeMailboxNotFound
	}
	copy := *item
	copy.Metadata = cloneMap(item.Metadata)
	copy.Credentials = cloneMap(item.Credentials)
	return &copy, nil
}

func (r *memoryMailCodeMailboxRepo) GetByProviderAndID(_ context.Context, providerID, mailboxID int64) (*MailCodeMailbox, error) {
	item, ok := r.items[mailboxID]
	if !ok || item.ProviderID != providerID {
		return nil, ErrMailCodeMailboxNotFound
	}
	copy := *item
	copy.Metadata = cloneMap(item.Metadata)
	copy.Credentials = cloneMap(item.Credentials)
	return &copy, nil
}

func (r *memoryMailCodeMailboxRepo) GetByProviderAndEmail(_ context.Context, providerID int64, email string) (*MailCodeMailbox, error) {
	for _, item := range r.items {
		if item.ProviderID == providerID && item.Email == email {
			copy := *item
			return &copy, nil
		}
	}
	return nil, ErrMailCodeMailboxNotFound
}

func (r *memoryMailCodeMailboxRepo) GetByProviderAndMailbox(_ context.Context, providerID int64, mailbox string) (*MailCodeMailbox, error) {
	for _, item := range r.items {
		if item.ProviderID == providerID && item.Mailbox == mailbox {
			copy := *item
			return &copy, nil
		}
	}
	return nil, ErrMailCodeMailboxNotFound
}

func (r *memoryMailCodeMailboxRepo) GetByBoundAccountID(_ context.Context, accountID int64) (*MailCodeMailbox, error) {
	for _, item := range r.items {
		if item.BoundAccountID != nil && *item.BoundAccountID == accountID {
			copy := *item
			return &copy, nil
		}
	}
	return nil, ErrMailCodeMailboxNotFound
}

func (r *memoryMailCodeMailboxRepo) Update(_ context.Context, mailbox *MailCodeMailbox) error {
	current, ok := r.items[mailbox.ID]
	if !ok {
		return ErrMailCodeMailboxNotFound
	}
	stored := *mailbox
	stored.Metadata = cloneMap(mailbox.Metadata)
	stored.Credentials = cloneMap(current.Credentials)
	r.items[mailbox.ID] = &stored
	return nil
}

func (r *memoryMailCodeMailboxRepo) Delete(_ context.Context, id int64) error {
	delete(r.items, id)
	return nil
}

func (r *memoryMailCodeMailboxRepo) BindAccount(_ context.Context, mailboxID, accountID int64) error {
	item, ok := r.items[mailboxID]
	if !ok {
		return ErrMailCodeMailboxNotFound
	}
	for _, candidate := range r.items {
		if candidate.ID != mailboxID && candidate.BoundAccountID != nil && *candidate.BoundAccountID == accountID {
			return ErrMailCodeAccountAlreadyBound
		}
	}
	item.BoundAccountID = &accountID
	return nil
}

func (r *memoryMailCodeMailboxRepo) UnbindAccount(_ context.Context, accountID int64) error {
	for _, item := range r.items {
		if item.BoundAccountID != nil && *item.BoundAccountID == accountID {
			item.BoundAccountID = nil
		}
	}
	return nil
}
