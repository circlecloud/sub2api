package routes

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type openAIWebRouteLoginClient struct {
	submitCalls int
}

var _ service.OpenAILoginClient = (*openAIWebRouteLoginClient)(nil)

func (c *openAIWebRouteLoginClient) StartEmailLogin(ctx context.Context, email, proxyURL string, password ...*service.OpenAIAccountPasswordInput) (*service.OpenAILoginChallenge, error) {
	return &service.OpenAILoginChallenge{ChallengeID: "challenge-" + email, Email: email}, nil
}

func (c *openAIWebRouteLoginClient) ResendEmailOTP(ctx context.Context, challenge *service.OpenAILoginChallenge, proxyURL string) error {
	return nil
}

func (c *openAIWebRouteLoginClient) SubmitEmailCode(ctx context.Context, challenge *service.OpenAILoginChallenge, code, proxyURL string) (*service.OpenAILoginSessionCredential, error) {
	c.submitCalls++
	return &service.OpenAILoginSessionCredential{AccessToken: "access-" + code, CookieHeader: "session=created", SavedAt: time.Now().UTC().Format(time.RFC3339)}, nil
}

func (c *openAIWebRouteLoginClient) RefreshSession(ctx context.Context, credential *service.OpenAILoginSessionCredential, proxyURL string) (*service.OpenAILoginSessionCredential, error) {
	return credential, nil
}

type openAIWebRouteMailFetcher struct {
	calls int
}

var _ service.MailCodeFetcher = (*openAIWebRouteMailFetcher)(nil)

func (f *openAIWebRouteMailFetcher) ListMessages(ctx context.Context, provider *service.MailCodeProvider, mailbox string) ([]service.MailCodeMessageSummary, error) {
	return nil, nil
}

func (f *openAIWebRouteMailFetcher) GetMessage(ctx context.Context, provider *service.MailCodeProvider, mailbox, messageID string) (*service.MailCodeMessage, error) {
	return nil, nil
}

func (f *openAIWebRouteMailFetcher) WaitForOpenAICode(ctx context.Context, provider *service.MailCodeProvider, mailbox string, since time.Time) (*service.MailCodeOTPResult, error) {
	f.calls++
	return &service.MailCodeOTPResult{Code: "123456", MessageID: "msg-1"}, nil
}

func (f *openAIWebRouteMailFetcher) Test(ctx context.Context, provider *service.MailCodeProvider) error {
	return nil
}

type openAIWebRouteMailProviderRepo struct{}

var _ service.MailCodeProviderRepository = (*openAIWebRouteMailProviderRepo)(nil)

func (r *openAIWebRouteMailProviderRepo) Create(ctx context.Context, provider *service.MailCodeProvider) error {
	return nil
}
func (r *openAIWebRouteMailProviderRepo) List(ctx context.Context) ([]service.MailCodeProvider, error) {
	return nil, nil
}
func (r *openAIWebRouteMailProviderRepo) GetByID(ctx context.Context, id int64) (*service.MailCodeProvider, error) {
	return &service.MailCodeProvider{ID: id, Name: "test-mail", Type: service.MailCodeProviderTypeInbucket, Enabled: true}, nil
}
func (r *openAIWebRouteMailProviderRepo) GetDefault(ctx context.Context) (*service.MailCodeProvider, error) {
	return nil, nil
}
func (r *openAIWebRouteMailProviderRepo) Update(ctx context.Context, provider *service.MailCodeProvider) error {
	return nil
}
func (r *openAIWebRouteMailProviderRepo) Delete(ctx context.Context, id int64) error     { return nil }
func (r *openAIWebRouteMailProviderRepo) SetDefault(ctx context.Context, id int64) error { return nil }

type openAIWebRouteMailboxRepo struct {
	mu        sync.Mutex
	nextID    int64
	byID      map[int64]*service.MailCodeMailbox
	byEmail   map[string]*service.MailCodeMailbox
	byMailbox map[string]*service.MailCodeMailbox
}

func newOpenAIWebRouteMailboxRepo() *openAIWebRouteMailboxRepo {
	return &openAIWebRouteMailboxRepo{nextID: 10, byID: map[int64]*service.MailCodeMailbox{}, byEmail: map[string]*service.MailCodeMailbox{}, byMailbox: map[string]*service.MailCodeMailbox{}}
}

var _ service.MailCodeMailboxRepository = (*openAIWebRouteMailboxRepo)(nil)

func (r *openAIWebRouteMailboxRepo) Create(ctx context.Context, mailbox *service.MailCodeMailbox) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	mailbox.ID = r.nextID
	stored := cloneOpenAIWebRouteMailbox(mailbox)
	r.byID[stored.ID] = stored
	r.byEmail[strings.ToLower(strings.TrimSpace(stored.Email))] = stored
	r.byMailbox[strings.ToLower(strings.TrimSpace(stored.Mailbox))] = stored
	return nil
}

func (r *openAIWebRouteMailboxRepo) ListByProviderID(ctx context.Context, providerID int64) ([]service.MailCodeMailbox, error) {
	return nil, nil
}
func (r *openAIWebRouteMailboxRepo) GetByID(ctx context.Context, id int64) (*service.MailCodeMailbox, error) {
	return r.GetByProviderAndID(ctx, 0, id)
}
func (r *openAIWebRouteMailboxRepo) GetByProviderAndID(ctx context.Context, providerID, mailboxID int64) (*service.MailCodeMailbox, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	mailbox := r.byID[mailboxID]
	if mailbox == nil {
		return nil, service.ErrMailCodeMailboxNotFound
	}
	return cloneOpenAIWebRouteMailbox(mailbox), nil
}
func (r *openAIWebRouteMailboxRepo) GetByProviderAndEmail(ctx context.Context, providerID int64, email string) (*service.MailCodeMailbox, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	mailbox := r.byEmail[strings.ToLower(strings.TrimSpace(email))]
	if mailbox == nil {
		return nil, service.ErrMailCodeMailboxNotFound
	}
	return cloneOpenAIWebRouteMailbox(mailbox), nil
}
func (r *openAIWebRouteMailboxRepo) GetByProviderAndMailbox(ctx context.Context, providerID int64, mailbox string) (*service.MailCodeMailbox, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	found := r.byMailbox[strings.ToLower(strings.TrimSpace(mailbox))]
	if found == nil {
		return nil, service.ErrMailCodeMailboxNotFound
	}
	return cloneOpenAIWebRouteMailbox(found), nil
}
func (r *openAIWebRouteMailboxRepo) GetByBoundAccountID(ctx context.Context, accountID int64) (*service.MailCodeMailbox, error) {
	return nil, service.ErrMailCodeMailboxNotFound
}
func (r *openAIWebRouteMailboxRepo) Update(ctx context.Context, mailbox *service.MailCodeMailbox) error {
	return nil
}
func (r *openAIWebRouteMailboxRepo) Delete(ctx context.Context, id int64) error { return nil }
func (r *openAIWebRouteMailboxRepo) BindAccount(ctx context.Context, mailboxID, accountID int64) error {
	return nil
}
func (r *openAIWebRouteMailboxRepo) UnbindAccount(ctx context.Context, accountID int64) error {
	return nil
}

func cloneOpenAIWebRouteMailbox(in *service.MailCodeMailbox) *service.MailCodeMailbox {
	if in == nil {
		return nil
	}
	out := *in
	return &out
}

type openAIWebRouteAccountRepo struct {
	service.AccountRepository
	mu       sync.Mutex
	nextID   int64
	created  []*service.Account
	accounts map[int64]*service.Account
}

func newOpenAIWebRouteAccountRepo() *openAIWebRouteAccountRepo {
	return &openAIWebRouteAccountRepo{nextID: 100, accounts: map[int64]*service.Account{}}
}

var _ service.AccountRepository = (*openAIWebRouteAccountRepo)(nil)
var _ service.OpenAILoginIdentityRepository = (*openAIWebRouteAccountRepo)(nil)

func (r *openAIWebRouteAccountRepo) FindOpenAILoginIdentity(ctx context.Context, accountType, accountID, userID string) (*service.Account, error) {
	accountID, userID = strings.TrimSpace(accountID), strings.TrimSpace(userID)
	if accountID == "" || userID == "" {
		return nil, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var existing *service.Account
	for _, account := range r.accounts {
		if account.Platform == service.PlatformOpenAI && account.Type == accountType && account.ParentAccountID == nil &&
			!account.IsOpenAIPersonalAccessToken() && !account.IsOpenAIAgentIdentity() &&
			strings.TrimSpace(account.GetCredential("chatgpt_account_id")) == accountID && strings.TrimSpace(account.GetCredential("chatgpt_user_id")) == userID {
			if existing != nil {
				return nil, infraerrors.New(http.StatusConflict, service.OpenAILoginIdentityConflictReason, "multiple accounts match the openai login identity")
			}
			existing = cloneOpenAIWebRouteAccount(account)
		}
	}
	return existing, nil
}

func (r *openAIWebRouteAccountRepo) Create(ctx context.Context, account *service.Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	account.ID = r.nextID
	stored := cloneOpenAIWebRouteAccount(account)
	r.created = append(r.created, stored)
	r.accounts[stored.ID] = stored
	return nil
}

func (r *openAIWebRouteAccountRepo) createdByID(id int64) *service.Account {
	r.mu.Lock()
	defer r.mu.Unlock()
	return cloneOpenAIWebRouteAccount(r.accounts[id])
}

func (r *openAIWebRouteAccountRepo) GetByID(ctx context.Context, id int64) (*service.Account, error) {
	return r.createdByID(id), nil
}
func (r *openAIWebRouteAccountRepo) GetByIDs(ctx context.Context, ids []int64) ([]*service.Account, error) {
	return nil, nil
}
func (r *openAIWebRouteAccountRepo) ExistsByID(ctx context.Context, id int64) (bool, error) {
	return false, nil
}
func (r *openAIWebRouteAccountRepo) GetByCRSAccountID(ctx context.Context, crsAccountID string) (*service.Account, error) {
	return nil, nil
}
func (r *openAIWebRouteAccountRepo) ListCRSAccountIDs(ctx context.Context) (map[string]int64, error) {
	return nil, nil
}
func (r *openAIWebRouteAccountRepo) FindByExtraField(ctx context.Context, key string, value any) ([]service.Account, error) {
	return nil, nil
}
func (r *openAIWebRouteAccountRepo) Update(ctx context.Context, account *service.Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.accounts[account.ID] = cloneOpenAIWebRouteAccount(account)
	return nil
}
func (r *openAIWebRouteAccountRepo) Delete(ctx context.Context, id int64) error { return nil }
func (r *openAIWebRouteAccountRepo) List(ctx context.Context, params pagination.PaginationParams) ([]service.Account, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *openAIWebRouteAccountRepo) ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters service.AccountListFilters) ([]service.Account, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *openAIWebRouteAccountRepo) ListByGroup(ctx context.Context, groupID int64) ([]service.Account, error) {
	return nil, nil
}
func (r *openAIWebRouteAccountRepo) ListActive(ctx context.Context) ([]service.Account, error) {
	return nil, nil
}
func (r *openAIWebRouteAccountRepo) ListOAuthRefreshCandidates(ctx context.Context) ([]service.Account, error) {
	return nil, nil
}
func (r *openAIWebRouteAccountRepo) ListByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	return nil, nil
}
func (r *openAIWebRouteAccountRepo) UpdateLastUsed(ctx context.Context, id int64) error { return nil }
func (r *openAIWebRouteAccountRepo) BatchUpdateLastUsed(ctx context.Context, updates map[int64]time.Time) error {
	return nil
}
func (r *openAIWebRouteAccountRepo) SetError(ctx context.Context, id int64, errorMsg string) error {
	return nil
}
func (r *openAIWebRouteAccountRepo) ClearError(ctx context.Context, id int64) error { return nil }
func (r *openAIWebRouteAccountRepo) SetSchedulable(ctx context.Context, id int64, schedulable bool) error {
	return nil
}
func (r *openAIWebRouteAccountRepo) AutoPauseExpiredAccounts(ctx context.Context, now time.Time) (int64, error) {
	return 0, nil
}
func (r *openAIWebRouteAccountRepo) BindGroups(ctx context.Context, accountID int64, groupIDs []int64) error {
	return nil
}
func (r *openAIWebRouteAccountRepo) ListSchedulable(ctx context.Context) ([]service.Account, error) {
	return nil, nil
}
func (r *openAIWebRouteAccountRepo) ListSchedulableByGroupID(ctx context.Context, groupID int64) ([]service.Account, error) {
	return nil, nil
}

func cloneOpenAIWebRouteAccount(in *service.Account) *service.Account {
	if in == nil {
		return nil
	}
	out := *in
	if in.Credentials != nil {
		out.Credentials = make(map[string]any, len(in.Credentials))
		for k, v := range in.Credentials {
			out.Credentials[k] = v
		}
	}
	if in.Extra != nil {
		out.Extra = make(map[string]any, len(in.Extra))
		for k, v := range in.Extra {
			out.Extra[k] = v
		}
	}
	return &out
}
