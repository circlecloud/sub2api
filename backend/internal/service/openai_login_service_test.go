package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type openAILoginTokenCacheStub struct {
	getCalled    int32
	setCalled    int32
	deleteCalled int32
	lockCalled   int32
	deletedKeys  []string
	deleteErr    error
	deleteHook   func() error
}

func (s *openAILoginTokenCacheStub) GetAccessToken(ctx context.Context, cacheKey string) (string, error) {
	s.getCalled++
	return "", nil
}
func (s *openAILoginTokenCacheStub) SetAccessToken(ctx context.Context, cacheKey string, token string, ttl time.Duration) error {
	s.setCalled++
	return nil
}
func (s *openAILoginTokenCacheStub) DeleteAccessToken(ctx context.Context, cacheKey string) error {
	s.deleteCalled++
	s.deletedKeys = append(s.deletedKeys, cacheKey)
	if s.deleteHook != nil {
		return s.deleteHook()
	}
	return s.deleteErr
}
func (s *openAILoginTokenCacheStub) AcquireRefreshLock(ctx context.Context, cacheKey string, ttl time.Duration) (bool, error) {
	s.lockCalled++
	return true, nil
}
func (s *openAILoginTokenCacheStub) ReleaseRefreshLock(ctx context.Context, cacheKey string) error {
	return nil
}

var _ OpenAITokenCache = (*openAILoginTokenCacheStub)(nil)

func TestSanitizeOpenAILoginClientErrorPreservesApplicationErrorMetadata(t *testing.T) {
	input := infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_BOOTSTRAP_FAILED", "failed to bootstrap chatgpt login session").WithMetadata(map[string]string{
		"upstream_status":      "403",
		"upstream_url":         "https://chatgpt.com/",
		"cloudflare_challenge": "true",
		"cf_ray":               "ray-403",
	})

	err := sanitizeOpenAILoginClientError("OPENAI_LOGIN_START_FAILED", "failed to start openai email login", input)
	require.Error(t, err)

	var app *infraerrors.ApplicationError
	require.True(t, errors.As(err, &app))
	require.Equal(t, int32(http.StatusBadGateway), app.Code)
	require.Equal(t, "OPENAI_LOGIN_BOOTSTRAP_FAILED", app.Reason)
	require.Equal(t, "failed to bootstrap chatgpt login session", app.Message)
	require.Equal(t, map[string]string{
		"upstream_status":      "403",
		"upstream_url":         "https://chatgpt.com/",
		"cloudflare_challenge": "true",
		"cf_ray":               "ray-403",
	}, app.Metadata)
}

type fakeOpenAILoginClient struct {
	startChallenge     *OpenAILoginChallenge
	startErr           error
	submitCredential   *OpenAILoginSessionCredential
	submitErr          error
	refreshCredential  *OpenAILoginSessionCredential
	refreshErr         error
	startCalls         int
	submitCalls        int
	refreshCalls       int
	resendCalls        int
	lastEmail          string
	lastStartProxyURL  string
	lastCode           string
	lastSubmitProxyURL string
	lastRefreshProxy   string
	onStart            func()
}

var _ OpenAILoginClient = (*fakeOpenAILoginClient)(nil)

func (f *fakeOpenAILoginClient) StartEmailLogin(ctx context.Context, email, proxyURL string, password ...*OpenAIAccountPasswordInput) (*OpenAILoginChallenge, error) {
	f.startCalls++
	f.lastEmail = email
	f.lastStartProxyURL = proxyURL
	if f.onStart != nil {
		f.onStart()
	}
	if f.startErr != nil {
		return nil, f.startErr
	}
	if f.startChallenge != nil {
		return f.startChallenge, nil
	}
	return &OpenAILoginChallenge{ChallengeID: "challenge-1", Email: email}, nil
}

func (f *fakeOpenAILoginClient) ResendEmailOTP(ctx context.Context, challenge *OpenAILoginChallenge, proxyURL string) error {
	f.resendCalls++
	return nil
}

func (f *fakeOpenAILoginClient) SubmitEmailCode(ctx context.Context, challenge *OpenAILoginChallenge, code, proxyURL string) (*OpenAILoginSessionCredential, error) {
	f.submitCalls++
	f.lastCode = code
	f.lastSubmitProxyURL = proxyURL
	if f.submitErr != nil {
		return nil, f.submitErr
	}
	if f.submitCredential != nil {
		return f.submitCredential, nil
	}
	return &OpenAILoginSessionCredential{AccessToken: "login-access", CookieHeader: "session=secret", SavedAt: time.Now().UTC().Format(time.RFC3339)}, nil
}

func (f *fakeOpenAILoginClient) RefreshSession(ctx context.Context, credential *OpenAILoginSessionCredential, proxyURL string) (*OpenAILoginSessionCredential, error) {
	f.refreshCalls++
	f.lastRefreshProxy = proxyURL
	if f.refreshErr != nil {
		return nil, f.refreshErr
	}
	if f.refreshCredential != nil {
		return f.refreshCredential, nil
	}
	return &OpenAILoginSessionCredential{AccessToken: "refreshed-access", CookieHeader: "session=new-secret", SavedAt: time.Now().UTC().Format(time.RFC3339)}, nil
}

type fakeMailCodeFetcher struct {
	mu           sync.Mutex
	otp          *MailCodeOTPResult
	otps         []*MailCodeOTPResult
	err          error
	errs         []error
	block        bool
	waitStarted  chan struct{}
	calls        int
	lastMailbox  string
	lastProvider *MailCodeProvider
	lastSince    time.Time
}

var _ MailCodeFetcher = (*fakeMailCodeFetcher)(nil)

func (f *fakeMailCodeFetcher) ListMessages(ctx context.Context, provider *MailCodeProvider, mailbox string) ([]MailCodeMessageSummary, error) {
	return nil, nil
}

func (f *fakeMailCodeFetcher) GetMessage(ctx context.Context, provider *MailCodeProvider, mailbox, messageID string) (*MailCodeMessage, error) {
	return nil, nil
}

func (f *fakeMailCodeFetcher) WaitForOpenAICode(ctx context.Context, provider *MailCodeProvider, mailbox string, since time.Time) (*MailCodeOTPResult, error) {
	f.mu.Lock()
	f.calls++
	call := f.calls
	f.lastProvider = provider
	f.lastMailbox = mailbox
	f.lastSince = since
	waitStarted := f.waitStarted
	block := f.block
	var err error
	if len(f.errs) >= call {
		err = f.errs[call-1]
	}
	if err == nil {
		err = f.err
	}
	var otp *MailCodeOTPResult
	if len(f.otps) >= call {
		otp = f.otps[call-1]
	} else if f.otp != nil {
		otp = f.otp
	} else {
		otp = &MailCodeOTPResult{Code: "123456", MessageID: "msg-1"}
	}
	f.mu.Unlock()
	if waitStarted != nil {
		select {
		case waitStarted <- struct{}{}:
		default:
		}
	}
	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	return otp, nil
}

func (f *fakeMailCodeFetcher) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeMailCodeFetcher) Test(ctx context.Context, provider *MailCodeProvider) error { return nil }

func TestOpenAILoginService_WaitEmailOTPWithProviderEmitsOTPRequiredOnlyAfterManualFallbackDelay(t *testing.T) {
	svc := &OpenAILoginService{
		fetcher:        &fakeMailCodeFetcher{block: true, waitStarted: make(chan struct{}, 1)},
		manualOTPDelay: 20 * time.Millisecond,
	}
	session := &openAILoginSession{ID: "sess-fallback", ManualOTPCh: make(chan string, 1)}
	eventCh := make(chan OpenAILoginFlowLogEvent, 10)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	ctx = WithOpenAILoginFlowLogger(ctx, OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) {
		eventCh <- event
	}))

	done := make(chan struct{}, 1)
	go func() {
		_, _ = svc.waitOpenAILoginEmailOTPOrManual(ctx, "create", &MailCodeProvider{ID: 1, Name: "mail"}, "login", time.Now(), session)
		done <- struct{}{}
	}()

	select {
	case event := <-eventCh:
		require.NotEqual(t, "otp_required", event.Phase, "manual OTP must not be requested before the fallback delay")
	case <-time.After(10 * time.Millisecond):
	}

	var required OpenAILoginFlowLogEvent
	require.Eventually(t, func() bool {
		select {
		case event := <-eventCh:
			if event.Phase == "otp_required" {
				required = event
				return true
			}
		default:
		}
		return false
	}, time.Second, 5*time.Millisecond)

	require.Equal(t, "sess-fallback", required.Metadata["session_id"])
	require.Equal(t, "login", required.Metadata["mailbox"])
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for otp wait goroutine")
	}
}

func TestOpenAILoginService_WaitEmailOTPWithProviderKeepsManualFallbackAfterFetcherFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		otp  *MailCodeOTPResult
		err  error
	}{
		{name: "fetcher error", err: errors.New("mail unavailable")},
		{name: "fetcher empty", otp: &MailCodeOTPResult{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &OpenAILoginService{fetcher: &fakeMailCodeFetcher{otp: tc.otp, err: tc.err}, manualOTPDelay: 10 * time.Millisecond}
			session := &openAILoginSession{ID: "sess-fallback", ManualOTPCh: make(chan string, 1)}
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()

			done := make(chan openAILoginOTPWaitResult, 1)
			go func() {
				otp, err := svc.waitOpenAILoginEmailOTPOrManual(ctx, "test", &MailCodeProvider{ID: 1, Name: "mail"}, "login", time.Now(), session)
				done <- openAILoginOTPWaitResult{otp: otp, err: err}
			}()

			require.Eventually(t, func() bool {
				openAILoginInteractions.Lock()
				defer openAILoginInteractions.Unlock()
				return openAILoginInteractions.sessions[session.ID] != nil
			}, time.Second, time.Millisecond)
			require.NoError(t, svc.SubmitManualOTP(session.ID, " 777888 "))

			select {
			case result := <-done:
				require.NoError(t, result.err)
				require.NotNil(t, result.otp)
				require.Equal(t, "777888", result.otp.Code)
			case <-time.After(time.Second):
				t.Fatal("timed out waiting for manual OTP fallback")
			}
		})
	}
}

type fakeMailProviderRepo struct {
	providers map[int64]*MailCodeProvider
	err       error
}

var _ MailCodeProviderRepository = (*fakeMailProviderRepo)(nil)

func (r *fakeMailProviderRepo) Create(ctx context.Context, provider *MailCodeProvider) error {
	return nil
}
func (r *fakeMailProviderRepo) List(ctx context.Context) ([]MailCodeProvider, error) { return nil, nil }
func (r *fakeMailProviderRepo) GetByID(ctx context.Context, id int64) (*MailCodeProvider, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.providers[id], nil
}
func (r *fakeMailProviderRepo) GetDefault(ctx context.Context) (*MailCodeProvider, error) {
	return nil, nil
}
func (r *fakeMailProviderRepo) Update(ctx context.Context, provider *MailCodeProvider) error {
	return nil
}
func (r *fakeMailProviderRepo) Delete(ctx context.Context, id int64) error     { return nil }
func (r *fakeMailProviderRepo) SetDefault(ctx context.Context, id int64) error { return nil }

type fakeMailboxRepo struct {
	mailboxes            map[int64]*MailCodeMailbox
	boundByAcct          map[int64]*MailCodeMailbox
	nextID               int64
	createCalls          int
	createdMailbox       *MailCodeMailbox
	bindCalls            int
	boundMailbox         int64
	boundAccount         int64
	bindErr              error
	unbindCalls          int
	unboundAccount       int64
	unbindErr            error
	getByBoundErr        error
	getByEmailCalls      int
	getByMailboxCalls    int
	lastLookupProviderID int64
	lastLookupEmail      string
}

var _ MailCodeMailboxRepository = (*fakeMailboxRepo)(nil)

func (r *fakeMailboxRepo) Create(ctx context.Context, mailbox *MailCodeMailbox) error {
	r.createCalls++
	if r.mailboxes == nil {
		r.mailboxes = map[int64]*MailCodeMailbox{}
	}
	for _, item := range r.mailboxes {
		if item.ProviderID != mailbox.ProviderID {
			continue
		}
		if normalizeOpenAILoginEmail(item.Email) == normalizeOpenAILoginEmail(mailbox.Email) || strings.EqualFold(strings.TrimSpace(item.Mailbox), strings.TrimSpace(mailbox.Mailbox)) {
			return ErrMailCodeMailboxAlreadyExists
		}
	}
	if mailbox.ID == 0 {
		r.nextID++
		mailbox.ID = r.nextID
	}
	stored := cloneMailCodeMailboxForOpenAILoginTest(mailbox)
	r.mailboxes[stored.ID] = stored
	r.createdMailbox = cloneMailCodeMailboxForOpenAILoginTest(stored)
	return nil
}
func (r *fakeMailboxRepo) ListByProviderID(ctx context.Context, providerID int64) ([]MailCodeMailbox, error) {
	return nil, nil
}
func (r *fakeMailboxRepo) GetByID(ctx context.Context, id int64) (*MailCodeMailbox, error) {
	mailbox := r.mailboxes[id]
	if mailbox == nil {
		return nil, ErrMailCodeMailboxNotFound
	}
	return cloneMailCodeMailboxForOpenAILoginTest(mailbox), nil
}
func (r *fakeMailboxRepo) GetByProviderAndID(ctx context.Context, providerID, mailboxID int64) (*MailCodeMailbox, error) {
	mailbox := r.mailboxes[mailboxID]
	if mailbox == nil || mailbox.ProviderID != providerID {
		return nil, ErrMailCodeMailboxNotFound
	}
	return cloneMailCodeMailboxForOpenAILoginTest(mailbox), nil
}
func (r *fakeMailboxRepo) GetByProviderAndEmail(ctx context.Context, providerID int64, email string) (*MailCodeMailbox, error) {
	r.getByEmailCalls++
	r.lastLookupProviderID = providerID
	r.lastLookupEmail = email
	email = normalizeOpenAILoginEmail(email)
	for _, mailbox := range r.mailboxes {
		if mailbox.ProviderID == providerID && normalizeOpenAILoginEmail(mailbox.Email) == email {
			return cloneMailCodeMailboxForOpenAILoginTest(mailbox), nil
		}
	}
	return nil, ErrMailCodeMailboxNotFound
}
func (r *fakeMailboxRepo) GetByProviderAndMailbox(ctx context.Context, providerID int64, mailboxName string) (*MailCodeMailbox, error) {
	r.getByMailboxCalls++
	mailboxName = strings.ToLower(strings.TrimSpace(mailboxName))
	for _, mailbox := range r.mailboxes {
		if mailbox.ProviderID == providerID && strings.ToLower(strings.TrimSpace(mailbox.Mailbox)) == mailboxName {
			return cloneMailCodeMailboxForOpenAILoginTest(mailbox), nil
		}
	}
	return nil, ErrMailCodeMailboxNotFound
}
func (r *fakeMailboxRepo) GetByBoundAccountID(ctx context.Context, accountID int64) (*MailCodeMailbox, error) {
	if r.getByBoundErr != nil {
		return nil, r.getByBoundErr
	}
	return r.boundByAcct[accountID], nil
}
func (r *fakeMailboxRepo) Update(ctx context.Context, mailbox *MailCodeMailbox) error { return nil }
func (r *fakeMailboxRepo) Delete(ctx context.Context, id int64) error                 { return nil }
func (r *fakeMailboxRepo) BindAccount(ctx context.Context, mailboxID, accountID int64) error {
	r.bindCalls++
	r.boundMailbox = mailboxID
	r.boundAccount = accountID
	if r.bindErr != nil {
		return r.bindErr
	}
	if current := r.boundByAcct[accountID]; current != nil && current.ID != mailboxID {
		return ErrMailCodeAccountAlreadyBound
	}
	if mailbox := r.mailboxes[mailboxID]; mailbox != nil {
		if mailbox.BoundAccountID != nil && *mailbox.BoundAccountID != accountID {
			return ErrMailCodeAccountAlreadyBound
		}
		mailbox.BoundAccountID = &accountID
		if r.boundByAcct == nil {
			r.boundByAcct = map[int64]*MailCodeMailbox{}
		}
		r.boundByAcct[accountID] = mailbox
	}
	return nil
}
func (r *fakeMailboxRepo) UnbindAccount(ctx context.Context, accountID int64) error {
	r.unbindCalls++
	r.unboundAccount = accountID
	if r.unbindErr != nil {
		return r.unbindErr
	}
	if mailbox := r.boundByAcct[accountID]; mailbox != nil {
		if stored := r.mailboxes[mailbox.ID]; stored != nil {
			stored.BoundAccountID = nil
		}
	}
	delete(r.boundByAcct, accountID)
	return nil
}

func cloneMailCodeMailboxForOpenAILoginTest(in *MailCodeMailbox) *MailCodeMailbox {
	if in == nil {
		return nil
	}
	out := *in
	if in.BoundAccountID != nil {
		id := *in.BoundAccountID
		out.BoundAccountID = &id
	}
	if in.Credentials != nil {
		out.Credentials = make(map[string]any, len(in.Credentials))
		for k, v := range in.Credentials {
			out.Credentials[k] = v
		}
	}
	if in.Metadata != nil {
		out.Metadata = make(map[string]any, len(in.Metadata))
		for k, v := range in.Metadata {
			out.Metadata[k] = v
		}
	}
	return &out
}

type fakeOpenAILoginAccountStore struct {
	mu             sync.Mutex
	nextID         int64
	accounts       map[int64]*Account
	created        *Account
	updated        *Account
	deletedID      int64
	boundGroups    []int64
	bindGroupsErr  error
	getByIDErr     error
	updateErr      error
	updateErrAfter int
	updateCalls    int
}

func newFakeOpenAILoginAccountStore() *fakeOpenAILoginAccountStore {
	return &fakeOpenAILoginAccountStore{nextID: 100, accounts: map[int64]*Account{}}
}

func (r *fakeOpenAILoginAccountStore) Create(ctx context.Context, account *Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if account.ID == 0 {
		r.nextID++
		account.ID = r.nextID
	}
	clone := cloneAccountForOpenAILoginTest(account)
	r.accounts[account.ID] = clone
	r.created = clone
	return nil
}

func (r *fakeOpenAILoginAccountStore) GetByID(ctx context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.getByIDErr != nil {
		return nil, r.getByIDErr
	}
	if acc, ok := r.accounts[id]; ok {
		return cloneAccountForOpenAILoginTest(acc), nil
	}
	return nil, errors.New("account not found")
}

func (r *fakeOpenAILoginAccountStore) Update(ctx context.Context, account *Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updateCalls++
	if r.updateErr != nil && (r.updateErrAfter <= 0 || r.updateCalls > r.updateErrAfter) {
		return r.updateErr
	}
	clone := cloneAccountForOpenAILoginTest(account)
	r.accounts[account.ID] = clone
	r.updated = clone
	return nil
}

func (r *fakeOpenAILoginAccountStore) Delete(ctx context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.accounts, id)
	r.deletedID = id
	return nil
}

func (r *fakeOpenAILoginAccountStore) BindGroups(ctx context.Context, accountID int64, groupIDs []int64) error {
	if r.bindGroupsErr != nil {
		return r.bindGroupsErr
	}
	r.boundGroups = append([]int64(nil), groupIDs...)
	return nil
}

type fakeOpenAILoginAccountRepo struct {
	AccountRepository
	store *fakeOpenAILoginAccountStore
}

var _ AccountRepository = (*fakeOpenAILoginAccountRepo)(nil)

func (r *fakeOpenAILoginAccountRepo) InitializeAccountAuthorizedEmail(ctx context.Context, id int64, authorizedEmail string, expected map[string]any) error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	current := r.store.accounts[id]
	if current == nil {
		return errors.New("account not found")
	}
	actual := cloneOpenAILoginToOAuthMap(current.Credentials)
	snapshot := cloneOpenAILoginToOAuthMap(expected)
	for _, key := range []string{"email", "password", "totp_secret"} {
		delete(actual, key)
		delete(snapshot, key)
	}
	if !reflect.DeepEqual(actual, snapshot) {
		return infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_CREDENTIALS_CHANGED", "credentials changed before identity initialization")
	}
	updated := cloneOpenAILoginToOAuthAccount(current)
	updated.Credentials["authorized_email"] = authorizedEmail
	r.store.accounts[id] = updated
	return nil
}

func (r *fakeOpenAILoginAccountRepo) FinalizeAccountPreservingLogin(ctx context.Context, account *Account, expectedEmail string) error {
	current, err := r.GetByID(ctx, account.ID)
	if err != nil {
		return err
	}
	if current != nil && normalizeOpenAILoginEmail(current.GetCredential("email")) != normalizeOpenAILoginEmail(expectedEmail) {
		return infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_IDENTITY_CHANGED", "login identity changed during authorization")
	}
	return r.UpdateAccountPreservingLogin(ctx, account)
}
func (r *fakeOpenAILoginAccountRepo) FinalizeOpenAIOAuthReauthorization(ctx context.Context, previous, authorized *Account, expectedEmail string, extra map[string]any) error {
	current, err := r.GetByID(ctx, authorized.ID)
	if err != nil {
		return err
	}
	current.Credentials = authorized.Credentials
	if !reflect.DeepEqual(previous.ProxyID, authorized.ProxyID) && reflect.DeepEqual(previous.ProxyID, current.ProxyID) {
		current.ProxyID = authorized.ProxyID
	}
	mergeAccountExtra(current, extra)
	ApplyOpenAIOAuthAuthorizationRecovery(previous, current)
	if err := r.FinalizeAccountPreservingLogin(ctx, current, expectedEmail); err != nil {
		return err
	}
	*authorized = *current
	return nil
}

func (r *fakeOpenAILoginAccountRepo) CompareAndSwapAccountPreservingLogin(ctx context.Context, account *Account, expected map[string]any) error {
	return r.RestoreAccountPreservingLogin(ctx, account, expected)
}

func (r *fakeOpenAILoginAccountRepo) RestoreAccountPreservingLogin(ctx context.Context, account *Account, expected map[string]any) error {
	current, err := r.GetByID(ctx, account.ID)
	if err != nil {
		return err
	}
	actual := cloneOpenAILoginToOAuthMap(current.Credentials)
	snapshot := cloneOpenAILoginToOAuthMap(expected)
	for _, key := range []string{"email", "password", "totp_secret"} {
		delete(actual, key)
		delete(snapshot, key)
	}
	if !reflect.DeepEqual(actual, snapshot) {
		return infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_CREDENTIALS_CHANGED", "credentials changed after authorization")
	}
	return r.UpdateAccountPreservingLogin(ctx, account)
}

func (r *fakeOpenAILoginAccountRepo) UpdateLoginCredentials(ctx context.Context, id int64, patch map[string]any) error {
	account, err := r.GetByID(ctx, id)
	if err != nil {
		return err
	}
	account = cloneOpenAILoginToOAuthAccount(account)
	if email, ok := patch["email"]; ok && email != account.Credentials["email"] {
		delete(account.Credentials, "password")
		delete(account.Credentials, "totp_secret")
	}
	for key, value := range patch {
		account.Credentials[key] = value
	}
	return r.Update(ctx, account)
}
func (r *fakeOpenAILoginAccountRepo) UpdateAccountPreservingLogin(ctx context.Context, account *Account) error {
	existing, err := r.GetByID(ctx, account.ID)
	if err != nil {
		return err
	}
	if existing != nil {
		for _, key := range []string{"email", "password", "totp_secret"} {
			if value, ok := existing.Credentials[key]; ok {
				account.Credentials[key] = value
			} else {
				delete(account.Credentials, key)
			}
		}
	}
	return r.Update(ctx, account)
}

func newFakeOpenAILoginAccountRepo() *fakeOpenAILoginAccountRepo {
	return &fakeOpenAILoginAccountRepo{store: newFakeOpenAILoginAccountStore()}
}

func (r *fakeOpenAILoginAccountRepo) Create(ctx context.Context, account *Account) error {
	return r.store.Create(ctx, account)
}

func (r *fakeOpenAILoginAccountRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	return r.store.GetByID(ctx, id)
}

func (r *fakeOpenAILoginAccountRepo) Update(ctx context.Context, account *Account) error {
	return r.store.Update(ctx, account)
}

func (r *fakeOpenAILoginAccountRepo) Delete(ctx context.Context, id int64) error {
	return r.store.Delete(ctx, id)
}

func (r *fakeOpenAILoginAccountRepo) BindGroups(ctx context.Context, accountID int64, groupIDs []int64) error {
	return r.store.BindGroups(ctx, accountID, groupIDs)
}

type fakeOpenAILoginGroupRepo struct {
	GroupRepository
	existing map[int64]bool
}

func (r *fakeOpenAILoginGroupRepo) ExistsByIDs(ctx context.Context, ids []int64) (map[int64]bool, error) {
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		out[id] = r.existing[id]
	}
	return out, nil
}

func cloneAccountForOpenAILoginTest(in *Account) *Account {
	if in == nil {
		return nil
	}
	out := *in
	out.Credentials = cloneCredentials(in.Credentials)
	if in.Extra != nil {
		out.Extra = make(map[string]any, len(in.Extra))
		for k, v := range in.Extra {
			out.Extra[k] = v
		}
	}
	if in.ProxyID != nil {
		id := *in.ProxyID
		out.ProxyID = &id
	}
	out.GroupIDs = append([]int64(nil), in.GroupIDs...)
	return &out
}

type fakeOpenAILoginProxyRepo struct {
	proxies map[int64]*Proxy
}

var _ ProxyRepository = (*fakeOpenAILoginProxyRepo)(nil)

func (r *fakeOpenAILoginProxyRepo) Create(ctx context.Context, proxy *Proxy) error { return nil }
func (r *fakeOpenAILoginProxyRepo) GetByID(ctx context.Context, id int64) (*Proxy, error) {
	return r.proxies[id], nil
}
func (r *fakeOpenAILoginProxyRepo) ListByIDs(ctx context.Context, ids []int64) ([]Proxy, error) {
	return nil, nil
}
func (r *fakeOpenAILoginProxyRepo) Update(ctx context.Context, proxy *Proxy) error { return nil }
func (r *fakeOpenAILoginProxyRepo) Delete(ctx context.Context, id int64) error     { return nil }
func (r *fakeOpenAILoginProxyRepo) List(ctx context.Context, params pagination.PaginationParams) ([]Proxy, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *fakeOpenAILoginProxyRepo) ListWithFilters(ctx context.Context, params pagination.PaginationParams, protocol, status, search string) ([]Proxy, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *fakeOpenAILoginProxyRepo) ListWithFiltersAndAccountCount(ctx context.Context, params pagination.PaginationParams, protocol, status, search string) ([]ProxyWithAccountCount, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *fakeOpenAILoginProxyRepo) ListActive(ctx context.Context) ([]Proxy, error) { return nil, nil }
func (r *fakeOpenAILoginProxyRepo) ListActiveWithAccountCount(ctx context.Context) ([]ProxyWithAccountCount, error) {
	return nil, nil
}
func (r *fakeOpenAILoginProxyRepo) ExistsByHostPortAuth(ctx context.Context, host string, port int, username, password string) (bool, error) {
	return false, nil
}
func (r *fakeOpenAILoginProxyRepo) CountAccountsByProxyID(ctx context.Context, proxyID int64) (int64, error) {
	return 0, nil
}
func (r *fakeOpenAILoginProxyRepo) ListAccountSummariesByProxyID(ctx context.Context, proxyID int64) ([]ProxyAccountSummary, error) {
	return nil, nil
}
func (r *fakeOpenAILoginProxyRepo) SweepExpiredProxies(ctx context.Context, now time.Time) (int64, error) {
	return 0, nil
}
func (r *fakeOpenAILoginProxyRepo) ListAllForFallback(ctx context.Context) ([]Proxy, error) {
	return nil, nil
}
func (r *fakeOpenAILoginProxyRepo) CountExpired(ctx context.Context) (int64, error) {
	return 0, nil
}
func (r *fakeOpenAILoginProxyRepo) CountExpiringSoon(ctx context.Context, now time.Time) (int64, error) {
	return 0, nil
}

func newOpenAILoginServiceForTest() (*OpenAILoginService, *fakeOpenAILoginClient, *fakeMailCodeFetcher, *fakeOpenAILoginAccountRepo, *fakeMailboxRepo) {
	providerRepo := &fakeMailProviderRepo{providers: map[int64]*MailCodeProvider{
		1: {ID: 1, Name: "inbucket", Type: MailCodeProviderTypeInbucket, Enabled: true},
	}}
	mailboxRepo := &fakeMailboxRepo{nextID: 10, mailboxes: map[int64]*MailCodeMailbox{
		10: {ID: 10, ProviderID: 1, Email: "USER@example.com", Mailbox: "user", Status: MailCodeMailboxStatusActive},
	}, boundByAcct: map[int64]*MailCodeMailbox{}}
	client := &fakeOpenAILoginClient{}
	fetcher := &fakeMailCodeFetcher{}
	accountRepo := newFakeOpenAILoginAccountRepo()
	svc := NewOpenAILoginService(accountRepo, nil, providerRepo, mailboxRepo, nil, fetcher, client)
	svc.otpWaitTimeout = time.Second
	svc.manualOTPDelay = 10 * time.Millisecond
	svc.now = func() time.Time { return time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC) }
	svc.sessionStore.now = svc.now
	return svc, client, fetcher, accountRepo, mailboxRepo
}

func withOpenAILoginPlanServer(t *testing.T, svc *OpenAILoginService, planType, expiresAt, accountID, userID, orgID string) {
	t.Helper()
	svc.privacyClientFactory = newMockChatGPTPrivacyClientFactory(t, func(r *http.Request) (*http.Response, error) {
		require.NotEmpty(t, r.Header.Get("Authorization"))
		var body map[string]any
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/backend-api/accounts/check/v4-2023-04-27":
			body = map[string]any{"accounts": map[string]any{
				orgID: map[string]any{
					"account":     map[string]any{"plan_type": planType, "is_default": true},
					"entitlement": map[string]any{"expires_at": expiresAt},
				},
			}}
		case r.Method == http.MethodGet && r.URL.Path == "/backend-api/subscriptions":
			require.Equal(t, accountID, r.URL.Query().Get("account_id"))
			body = map[string]any{"plan_type": planType, "active_until": expiresAt, "id": "sub_123", "will_renew": true}
		case r.Method == http.MethodPatch && r.URL.Path == "/backend-api/settings/account_user_setting":
			body = map[string]any{}
		default:
			t.Errorf("unexpected login metadata HTTP request: %s %s", r.Method, r.URL.Path)
			return nil, errors.New("unexpected login metadata HTTP request")
		}
		data, err := json.Marshal(body)
		require.NoError(t, err)
		return chatGPTTestJSONResponse(r, http.StatusOK, string(data)), nil
	})
}

func openAILoginPlanAccessToken(t *testing.T, accountID, userID, orgID string) string {
	t.Helper()
	payload := map[string]any{
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": accountID,
			"chatgpt_user_id":    userID,
			"poid":               orgID,
		},
	}
	data, err := json.Marshal(payload)
	require.NoError(t, err)
	return "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString(data) + ".sig"
}

type fakeOpenAILoginToOAuthClient struct {
	result      serviceOpenAILoginToOAuthAuthorizeResultShim
	err         error
	authorizeFn func(OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error)
	calls       int
	last        OpenAILoginToOAuthAuthorizeInput
}

type serviceOpenAILoginToOAuthAuthorizeResultShim struct {
	Code        string
	State       string
	RedirectURL string
}

var _ OpenAILoginToOAuthClient = (*fakeOpenAILoginToOAuthClient)(nil)

func (f *fakeOpenAILoginToOAuthClient) AuthorizeOAuthFromLoginSession(ctx context.Context, input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
	f.calls++
	f.last = input
	if f.authorizeFn != nil {
		return f.authorizeFn(input)
	}
	if f.err != nil {
		return nil, f.err
	}
	return &OpenAILoginToOAuthAuthorizeResult{
		Code:        f.result.Code,
		State:       f.result.State,
		RedirectURL: f.result.RedirectURL,
	}, nil
}

func TestOpenAILoginToOAuthService_WaitWorkspaceSelectionEmitsOptionsAndResumesOnSubmit(t *testing.T) {
	svc := NewOpenAILoginToOAuthService(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	svc.otpWaitTimeout = time.Second
	eventCh := make(chan OpenAILoginFlowLogEvent, 1)
	ctx := WithOpenAILoginFlowLogger(context.Background(), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) {
		eventCh <- event
	}))
	options := []OpenAIWorkspaceOption{{ID: "ws-a", Name: "Personal"}, {ID: "ws-b", Name: "Team"}}

	selectedCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		selected, err := svc.WaitForOpenAIWorkspaceSelection(ctx, options)
		if err != nil {
			errCh <- err
			return
		}
		selectedCh <- selected
	}()

	var event OpenAILoginFlowLogEvent
	select {
	case event = <-eventCh:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for workspace event")
	}
	require.Equal(t, "workspace_required", event.Phase)
	require.Len(t, event.Workspaces, 2)
	sessionID := event.Metadata["session_id"]
	require.NotEmpty(t, sessionID)
	require.NoError(t, SubmitOpenAILoginWorkspace(ctx, sessionID, event.ChallengeID, "ws-b"))

	select {
	case selected := <-selectedCh:
		require.Equal(t, "ws-b", selected)
	case err := <-errCh:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for workspace selection")
	}
}

func TestOpenAILoginToOAuthService_SubmitWorkspaceSelectionRejectsUnknownSession(t *testing.T) {
	svc := NewOpenAILoginToOAuthService(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	err := svc.SubmitWorkspaceSelection("missing", "ws-1")
	require.Error(t, err)
	require.Equal(t, "OPENAI_LOGIN_SESSION_NOT_FOUND", infraerrors.Reason(err))
}

func TestOpenAILoginToOAuthService_ConvertGetByIDErrorIsObservableServerError(t *testing.T) {
	accountRepo := newFakeOpenAILoginAccountRepo()
	loadErr := errors.New("database unavailable")
	accountRepo.store.getByIDErr = loadErr
	svc := NewOpenAILoginToOAuthService(accountRepo, nil, nil, nil, nil, nil, nil, nil, nil)

	account, err := svc.Convert(context.Background(), OpenAILoginToOAuthInput{AccountID: 42})
	require.Nil(t, account)
	require.Error(t, err)
	require.NotEqual(t, OpenAILoginToOAuthInvalidAccountReason, infraerrors.Reason(err))
	require.GreaterOrEqual(t, infraerrors.Code(err), http.StatusInternalServerError)
	require.ErrorIs(t, err, loadErr)
}

func TestOpenAILoginToOAuthService_ConvertRejectsNonLoginAccount(t *testing.T) {
	accountRepo := newFakeOpenAILoginAccountRepo()
	accountRepo.store.accounts[42] = &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "oauth"}}
	svc := NewOpenAILoginToOAuthService(accountRepo, nil, nil, nil, nil, nil, nil, nil, nil)

	account, err := svc.Convert(context.Background(), OpenAILoginToOAuthInput{AccountID: 42})
	require.Nil(t, account)
	require.Error(t, err)
	require.Equal(t, OpenAILoginToOAuthInvalidAccountReason, infraerrors.Reason(err))
}

func TestOpenAILoginToOAuthService_ConvertRejectsMissingSession(t *testing.T) {
	accountRepo := newFakeOpenAILoginAccountRepo()
	accountRepo.store.accounts[42] = &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
		"email":            "user@example.com",
		"mail_provider_id": int64(1),
		"mailbox_id":       int64(10),
	}}
	svc := NewOpenAILoginToOAuthService(accountRepo, nil, nil, nil, nil, nil, nil, nil, nil)

	account, err := svc.Convert(context.Background(), OpenAILoginToOAuthInput{AccountID: 42})
	require.Nil(t, account)
	require.Error(t, err)
	require.Equal(t, OpenAILoginToOAuthSessionMissingReason, infraerrors.Reason(err))
}

func TestOpenAILoginToOAuthService_ConvertUpdatesAccountAndUnbindsMailbox(t *testing.T) {
	proxyID := int64(7)
	accountRepo := newFakeOpenAILoginAccountRepo()
	accountRepo.store.accounts[42] = &Account{
		ID:          42,
		Name:        "login account",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		ProxyID:     &proxyID,
		Concurrency: 3,
		Priority:    9,
		Status:      StatusActive,
		Credentials: map[string]any{
			"access_token":     "login-access",
			"cookie_header":    "leak=top-secret",
			"cookies":          []any{map[string]any{"name": "session", "value": "secret"}},
			"session":          map[string]any{"access_token": "login-session-access", "cookie_header": "session=secret"},
			"password":         "StoredPassw0rd!",
			"email":            "user@example.com",
			"mail_provider_id": int64(1),
			"mailbox_id":       int64(10),
			"login_method":     OpenAILoginMethodEmailOTP,
		},
		Extra: map[string]any{
			"openai_passthrough":           true,
			"codex_cli_only":               true,
			"model_mapping":                map[string]any{"gpt": "gpt-4"},
			"openai_compact_mode":          "auto",
			"openai_login_backend_enabled": true,
			"openai_login_updated_at":      "2026-05-01T00:00:00Z",
			"openai_images_oauth_route":    "backend",
		},
	}
	mailboxRepo := &fakeMailboxRepo{mailboxes: map[int64]*MailCodeMailbox{10: {ID: 10, ProviderID: 1, Email: "user@example.com", Mailbox: "user", Status: MailCodeMailboxStatusActive}}, boundByAcct: map[int64]*MailCodeMailbox{42: {ID: 10, ProviderID: 1, Email: "user@example.com", Mailbox: "user"}}}
	providerRepo := &fakeMailProviderRepo{providers: map[int64]*MailCodeProvider{1: {ID: 1, Name: "inbucket", Type: MailCodeProviderTypeInbucket, Enabled: true, Config: map[string]any{"base_url": "http://mail.local"}}}}
	tokenCache := &openAILoginTokenCacheStub{}
	authClient := &fakeOpenAILoginToOAuthClient{result: serviceOpenAILoginToOAuthAuthorizeResultShim{Code: "auth-code", RedirectURL: "http://localhost:1455/auth/callback?code=auth-code"}}
	oauthClient := &openaiOAuthClientStateStub{}
	oauthService := NewOpenAIOAuthService(&fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: "http", Host: "127.0.0.1", Port: 8080}}}, oauthClient)
	defer oauthService.Stop()
	svc := NewOpenAILoginToOAuthService(accountRepo, mailboxRepo, providerRepo, nil, oauthService, authClient, tokenCache, nil, nil)
	svc.now = func() time.Time { return time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC) }

	updated, err := svc.Convert(context.Background(), OpenAILoginToOAuthInput{AccountID: 42})
	require.NoError(t, err)
	require.NotNil(t, updated)
	require.Equal(t, AccountTypeOAuth, updated.Type)
	require.Equal(t, "at", updated.GetCredential("access_token"))
	require.Equal(t, "rt", updated.GetCredential("refresh_token"))
	require.Equal(t, true, updated.Credentials[OpenAIHasRefreshTokenCredentialKey])
	require.NotZero(t, updated.GetCredentialAsInt64("_token_version"))
	require.Empty(t, updated.GetCredential("session"))
	require.Empty(t, updated.GetCredential("cookie_header"))
	require.Empty(t, updated.GetCredential("login_method"))
	require.Equal(t, AccountTypeWeb, updated.Extra["migrated_from"])
	require.Equal(t, "2026-05-03T12:00:00Z", updated.Extra["migrated_at"])
	require.Equal(t, int64(1), updated.Extra["previous_mail_provider_id"])
	require.Equal(t, int64(10), updated.Extra["previous_mailbox_id"])
	require.Equal(t, true, updated.Extra["openai_passthrough"])
	require.Equal(t, true, updated.Extra[openAIOAuthWebBackendEnabledExtraKey])
	require.NotContains(t, updated.Extra, openAIOAuthImagesBackendEnabledExtraKey)
	require.NotContains(t, updated.Extra, "openai_login_backend_enabled")
	require.NotContains(t, updated.Extra, "openai_login_updated_at")
	require.Equal(t, 1, authClient.calls)
	require.Equal(t, "login-session-access", authClient.last.Credential.AccessToken)
	require.Equal(t, "StoredPassw0rd!", authClient.last.Credential.Password)
	require.Equal(t, "user@example.com", authClient.last.Email)
	require.Equal(t, int64(1), authClient.last.MailProviderID)
	require.NotNil(t, authClient.last.MailProvider)
	require.Equal(t, MailCodeProviderTypeInbucket, authClient.last.MailProvider.Type)
	require.Equal(t, map[string]any{"base_url": "http://mail.local"}, authClient.last.MailProvider.Config)
	require.Equal(t, int64(10), authClient.last.MailboxID)
	require.Equal(t, "user", authClient.last.Mailbox)
	require.Equal(t, "http://127.0.0.1:8080", authClient.last.ProxyURL)
	require.Equal(t, 1, mailboxRepo.unbindCalls)
	require.Equal(t, int64(42), mailboxRepo.unboundAccount)
	require.Equal(t, int32(1), tokenCache.deleteCalled)
	require.Equal(t, []string{"openai:account:42"}, tokenCache.deletedKeys)
}

func TestOpenAILoginToOAuthService_ConvertTokenExchangeFailureLeavesAccountUnchanged(t *testing.T) {
	accountRepo := newFakeOpenAILoginAccountRepo()
	original := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
		"access_token":     "login-access",
		"session":          map[string]any{"access_token": "login-access"},
		"email":            "user@example.com",
		"mail_provider_id": int64(1),
		"mailbox_id":       int64(10),
	}}
	accountRepo.store.accounts[42] = cloneAccountForOpenAILoginTest(original)
	mailboxRepo := &fakeMailboxRepo{mailboxes: map[int64]*MailCodeMailbox{10: {ID: 10, ProviderID: 1, Email: "user@example.com", Mailbox: "user", Status: MailCodeMailboxStatusActive}}, boundByAcct: map[int64]*MailCodeMailbox{42: {ID: 10, ProviderID: 1, Email: "user@example.com", Mailbox: "user"}}}
	providerRepo := &fakeMailProviderRepo{providers: map[int64]*MailCodeProvider{1: {ID: 1, Enabled: true, Config: map[string]any{"base_url": "http://mail.local"}}}}
	authClient := &fakeOpenAILoginToOAuthClient{result: serviceOpenAILoginToOAuthAuthorizeResultShim{Code: "auth-code"}}
	oauthClient := &openaiOAuthClientStateStub{exchangeErr: errors.New("exchange failed")}
	oauthService := NewOpenAIOAuthService(nil, oauthClient)
	defer oauthService.Stop()
	svc := NewOpenAILoginToOAuthService(accountRepo, mailboxRepo, providerRepo, nil, oauthService, authClient, &openAILoginTokenCacheStub{}, nil, nil)

	account, err := svc.Convert(context.Background(), OpenAILoginToOAuthInput{AccountID: 42})
	require.Nil(t, account)
	require.Error(t, err)
	require.Equal(t, OpenAILoginToOAuthTokenExchangeFailedReason, infraerrors.Reason(err))
	stored, getErr := accountRepo.GetByID(context.Background(), 42)
	require.NoError(t, getErr)
	require.Equal(t, AccountTypeWeb, stored.Type)
	require.Equal(t, "login-access", stored.GetCredential("access_token"))
	require.Equal(t, 0, mailboxRepo.unbindCalls)
}

func TestOpenAILoginToOAuthService_ConvertCacheDeleteFailureRollsBackAccountAndMailbox(t *testing.T) {
	accountRepo := newFakeOpenAILoginAccountRepo()
	accountRepo.store.accounts[42] = &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
		"access_token":     "login-access",
		"session":          map[string]any{"access_token": "login-access"},
		"email":            "user@example.com",
		"mail_provider_id": int64(1),
		"mailbox_id":       int64(10),
	}}
	mailboxRepo := &fakeMailboxRepo{mailboxes: map[int64]*MailCodeMailbox{10: {ID: 10, ProviderID: 1, Email: "user@example.com", Mailbox: "user", Status: MailCodeMailboxStatusActive}}, boundByAcct: map[int64]*MailCodeMailbox{42: {ID: 10, ProviderID: 1, Email: "user@example.com", Mailbox: "user"}}}
	providerRepo := &fakeMailProviderRepo{providers: map[int64]*MailCodeProvider{1: {ID: 1, Enabled: true, Config: map[string]any{"base_url": "http://mail.local"}}}}
	authClient := &fakeOpenAILoginToOAuthClient{result: serviceOpenAILoginToOAuthAuthorizeResultShim{Code: "auth-code"}}
	oauthClient := &openaiOAuthClientStateStub{}
	oauthService := NewOpenAIOAuthService(nil, oauthClient)
	defer oauthService.Stop()
	tokenCache := &openAILoginTokenCacheStub{deleteErr: errors.New("cache delete failed")}
	svc := NewOpenAILoginToOAuthService(accountRepo, mailboxRepo, providerRepo, nil, oauthService, authClient, tokenCache, nil, nil)

	account, err := svc.Convert(context.Background(), OpenAILoginToOAuthInput{AccountID: 42})
	require.Nil(t, account)
	require.Error(t, err)
	require.Equal(t, OpenAILoginToOAuthUpdateFailedReason, infraerrors.Reason(err))
	stored, getErr := accountRepo.GetByID(context.Background(), 42)
	require.NoError(t, getErr)
	require.Equal(t, AccountTypeWeb, stored.Type)
	require.Equal(t, "login-access", stored.GetCredential("access_token"))
	require.Equal(t, 1, mailboxRepo.unbindCalls)
	require.Equal(t, 1, mailboxRepo.bindCalls)
	require.Equal(t, int32(1), tokenCache.deleteCalled)
}

func TestOpenAILoginToOAuthService_ConvertUnbindFailureWithRollbackFailureReportsOriginalStateLost(t *testing.T) {
	accountRepo := newFakeOpenAILoginAccountRepo()
	accountRepo.store.accounts[42] = &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
		"access_token":     "login-access",
		"session":          map[string]any{"access_token": "login-access"},
		"email":            "user@example.com",
		"mail_provider_id": int64(1),
		"mailbox_id":       int64(10),
	}}
	mailboxRepo := &fakeMailboxRepo{mailboxes: map[int64]*MailCodeMailbox{10: {ID: 10, ProviderID: 1, Email: "user@example.com", Mailbox: "user", Status: MailCodeMailboxStatusActive}}, boundByAcct: map[int64]*MailCodeMailbox{42: {ID: 10, ProviderID: 1, Email: "user@example.com", Mailbox: "user"}}, unbindErr: errors.New("unbind failed")}
	providerRepo := &fakeMailProviderRepo{providers: map[int64]*MailCodeProvider{1: {ID: 1, Enabled: true, Config: map[string]any{"base_url": "http://mail.local"}}}}
	authClient := &fakeOpenAILoginToOAuthClient{result: serviceOpenAILoginToOAuthAuthorizeResultShim{Code: "auth-code"}}
	oauthClient := &openaiOAuthClientStateStub{}
	oauthService := NewOpenAIOAuthService(nil, oauthClient)
	defer oauthService.Stop()
	svc := NewOpenAILoginToOAuthService(accountRepo, mailboxRepo, providerRepo, nil, oauthService, authClient, &openAILoginTokenCacheStub{}, nil, nil)

	accountRepo.store.updateErr = errors.New("rollback failed")
	accountRepo.store.updateErrAfter = 1
	account, err := svc.Convert(context.Background(), OpenAILoginToOAuthInput{AccountID: 42})
	require.Nil(t, account)
	require.Error(t, err)
	require.Equal(t, OpenAILoginToOAuthUpdateFailedReason, infraerrors.Reason(err))
	var app *infraerrors.ApplicationError
	require.True(t, errors.As(err, &app))
	require.Equal(t, "true", app.Metadata["rollback_failed"])
	require.Equal(t, AccountTypeOAuth, accountRepo.store.accounts[42].Type)
}

func TestOpenAILoginToOAuthService_ConvertUnbindFailureRollsBackAccount(t *testing.T) {
	accountRepo := newFakeOpenAILoginAccountRepo()
	accountRepo.store.accounts[42] = &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
		"access_token":     "login-access",
		"session":          map[string]any{"access_token": "login-access"},
		"email":            "user@example.com",
		"mail_provider_id": int64(1),
		"mailbox_id":       int64(10),
	}}
	mailboxRepo := &fakeMailboxRepo{mailboxes: map[int64]*MailCodeMailbox{10: {ID: 10, ProviderID: 1, Email: "user@example.com", Mailbox: "user", Status: MailCodeMailboxStatusActive}}, boundByAcct: map[int64]*MailCodeMailbox{42: {ID: 10, ProviderID: 1, Email: "user@example.com", Mailbox: "user"}}, unbindErr: errors.New("unbind failed")}
	providerRepo := &fakeMailProviderRepo{providers: map[int64]*MailCodeProvider{1: {ID: 1, Enabled: true, Config: map[string]any{"base_url": "http://mail.local"}}}}
	authClient := &fakeOpenAILoginToOAuthClient{result: serviceOpenAILoginToOAuthAuthorizeResultShim{Code: "auth-code"}}
	oauthClient := &openaiOAuthClientStateStub{}
	oauthService := NewOpenAIOAuthService(nil, oauthClient)
	defer oauthService.Stop()
	svc := NewOpenAILoginToOAuthService(accountRepo, mailboxRepo, providerRepo, nil, oauthService, authClient, &openAILoginTokenCacheStub{}, nil, nil)

	account, err := svc.Convert(context.Background(), OpenAILoginToOAuthInput{AccountID: 42})
	require.Nil(t, account)
	require.Error(t, err)
	require.Equal(t, OpenAILoginToOAuthUpdateFailedReason, infraerrors.Reason(err))
	stored, getErr := accountRepo.GetByID(context.Background(), 42)
	require.NoError(t, getErr)
	require.Equal(t, AccountTypeWeb, stored.Type)
	require.Equal(t, "login-access", stored.GetCredential("access_token"))
}

func newOpenAILoginToOAuthEmailOTPServiceForTest() (*OpenAILoginToOAuthService, *fakeOpenAILoginClient, *fakeMailCodeFetcher, *fakeOpenAILoginToOAuthClient, *fakeOpenAILoginAccountRepo, *fakeMailboxRepo) {
	providerRepo := &fakeMailProviderRepo{providers: map[int64]*MailCodeProvider{
		1: {ID: 1, Name: "inbucket", Type: MailCodeProviderTypeInbucket, Enabled: true, Config: map[string]any{"base_url": "http://mail.local"}},
	}}
	mailboxRepo := &fakeMailboxRepo{nextID: 10, mailboxes: map[int64]*MailCodeMailbox{
		10: {ID: 10, ProviderID: 1, Email: "user@example.com", Mailbox: "user", Status: MailCodeMailboxStatusActive},
	}, boundByAcct: map[int64]*MailCodeMailbox{}}
	loginClient := &fakeOpenAILoginClient{submitCredential: &OpenAILoginSessionCredential{AccessToken: "login-access", CookieHeader: "session=created", SavedAt: "2026-05-02T12:00:00Z"}}
	fetcher := &fakeMailCodeFetcher{otp: &MailCodeOTPResult{Code: "654321", MessageID: "msg-otp"}}
	authClient := &fakeOpenAILoginToOAuthClient{result: serviceOpenAILoginToOAuthAuthorizeResultShim{Code: "auth-code", RedirectURL: "http://localhost:1455/auth/callback?code=auth-code"}}
	accountRepo := newFakeOpenAILoginAccountRepo()
	oauthService := NewOpenAIOAuthService(&fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{}}, &openaiOAuthClientStateStub{})
	svc := NewOpenAILoginToOAuthService(accountRepo, mailboxRepo, providerRepo, &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{}}, oauthService, authClient, &openAILoginTokenCacheStub{}, fetcher, loginClient)
	svc.otpWaitTimeout = time.Second
	svc.now = func() time.Time { return time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC) }
	return svc, loginClient, fetcher, authClient, accountRepo, mailboxRepo
}

func TestOpenAILoginToOAuthService_CreateOAuthFromEmailOTPRejectsExplicitMailboxForDifferentLocalPart(t *testing.T) {
	svc, _, _, authClient, _, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()

	account, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{
		Email:          "other@example.com",
		MailProviderID: 1,
		MailboxID:      10,
		Name:           "wrong mailbox",
	})

	require.Nil(t, account)
	require.ErrorContains(t, err, "OPENAI_LOGIN_MAILBOX_EMAIL_MISMATCH")
	require.Equal(t, 0, authClient.calls)
}

func TestOpenAILoginToOAuthService_CreateOAuthFromEmailOTPReusesExistingMailboxByNameWithoutBinding(t *testing.T) {
	svc, _, _, authClient, _, mailboxRepo := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()
	legacyAccountID := int64(900)
	mailboxRepo.mailboxes[10] = &MailCodeMailbox{ID: 10, ProviderID: 1, Email: "legacy@example.net", Mailbox: "custom", Status: MailCodeMailboxStatusActive, BoundAccountID: &legacyAccountID}
	mailboxRepo.boundByAcct[legacyAccountID] = mailboxRepo.mailboxes[10]

	account, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{
		Email:          "custom@example.com",
		MailProviderID: 1,
		Name:           "custom oauth",
	})

	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, "custom@example.com", account.GetCredential("email"))
	require.Equal(t, int64(10), authClient.last.MailboxID)
	require.Equal(t, "custom", authClient.last.Mailbox)
	require.Equal(t, "custom@example.com", authClient.last.Email)
	require.Equal(t, 0, mailboxRepo.createCalls)
	require.Equal(t, 0, mailboxRepo.bindCalls)
}

func TestOpenAILoginToOAuthService_CreateOAuthFromEmailOTPSupportsManualOTPWithoutProvider(t *testing.T) {
	svc, _, fetcher, authClient, _, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()

	account, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{
		Email: "manual@example.com",
		Name:  "manual oauth",
	})

	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, "manual@example.com", account.GetCredential("email"))
	require.Equal(t, 0, fetcher.calls)
	require.Equal(t, 1, authClient.calls)
	require.Equal(t, "manual@example.com", authClient.last.Email)
	require.EqualValues(t, 0, authClient.last.MailProviderID)
	require.EqualValues(t, 0, authClient.last.MailboxID)
	require.NotNil(t, authClient.last.ManualOTPProvider)
}

func TestOpenAILoginToOAuthService_CreateOAuthFromEmailOTPUsesOAuthProxyOnlyForLoginFlow(t *testing.T) {
	svc, _, _, authClient, _, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()
	accountProxyID := int64(7)
	oauthProxyID := int64(8)
	proxyRepo := &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{
		7: {ID: 7, Protocol: "http", Host: "127.0.0.1", Port: 8080},
		8: {ID: 8, Protocol: "http", Host: "127.0.0.2", Port: 8081},
	}}
	svc.proxyRepo = proxyRepo
	svc.oauthService.proxyRepo = proxyRepo

	account, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{
		Email:          "custom@example.com",
		MailProviderID: 1,
		Name:           "custom oauth",
		ProxyID:        &accountProxyID,
		OAuthProxyID:   &oauthProxyID,
	})

	require.NoError(t, err)
	require.NotNil(t, account)
	require.NotNil(t, account.ProxyID)
	require.Equal(t, accountProxyID, *account.ProxyID)
	require.Equal(t, "http://127.0.0.2:8081", authClient.last.ProxyURL)
}

func TestOpenAILoginToOAuthService_CreateOAuthFromEmailOTPFallsBackToAccountProxyForLoginFlow(t *testing.T) {
	svc, _, _, authClient, _, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()
	accountProxyID := int64(7)
	proxyRepo := &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{
		7: {ID: 7, Protocol: "http", Host: "127.0.0.1", Port: 8080},
	}}
	svc.proxyRepo = proxyRepo
	svc.oauthService.proxyRepo = proxyRepo

	account, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{
		Email:          "custom@example.com",
		MailProviderID: 1,
		Name:           "custom oauth",
		ProxyID:        &accountProxyID,
	})

	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, "http://127.0.0.1:8080", authClient.last.ProxyURL)
}

func TestOpenAILoginToOAuthCreateFromEmailOTPDefaultsToCodexClientAndRedirect(t *testing.T) {
	svc, _, _, authClient, _, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()

	account, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{
		Email:          "codex@example.com",
		MailProviderID: 1,
		Name:           "codex oauth",
	})

	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, openai.ClientID, account.GetCredential("client_id"))
	require.NotEqual(t, openai.WebOAuthClientID, account.GetCredential("client_id"))
	require.Equal(t, 1, authClient.calls)
	assertOpenAILoginToOAuthAuthorizeInputUsesCodexClient(t, authClient.last)
}

func TestOpenAILoginToOAuthCreateFromEmailOTPIgnoresWebClientSelectionForCodex(t *testing.T) {
	svc, _, _, authClient, _, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()

	account, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{
		Email:          "chatgpt@example.com",
		MailProviderID: 1,
		Name:           "chatgpt oauth",
		ClientID:       openai.ChatGPTWebOAuthClientID,
	})

	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, openai.ClientID, account.GetCredential("client_id"))
	require.NotEqual(t, openai.ChatGPTWebOAuthClientID, account.GetCredential("client_id"))
	require.Equal(t, 1, authClient.calls)
	assertOpenAILoginToOAuthAuthorizeInputUsesCodexClient(t, authClient.last)
}

func assertOpenAILoginToOAuthAuthorizeInputUsesCodexClient(t *testing.T, input OpenAILoginToOAuthAuthorizeInput) {
	t.Helper()
	require.Equal(t, openai.DefaultRedirectURI, input.RedirectURI)
	parsed, err := url.Parse(input.AuthURL)
	require.NoError(t, err)
	query := parsed.Query()
	require.Equal(t, openai.ClientID, query.Get("client_id"))
	require.Equal(t, openai.DefaultRedirectURI, query.Get("redirect_uri"))
	require.Equal(t, "true", query.Get("codex_cli_simplified_flow"))
}

func TestOpenAILoginToOAuthService_CreateOAuthFromEmailOTPCompletesAndBindsGroups(t *testing.T) {
	svc, loginClient, fetcher, authClient, accountRepo, mailboxRepo := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()

	account, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{
		Email:          "custom@example.com",
		MailProviderID: 1,
		Name:           "custom oauth",
		Concurrency:    2,
		Priority:       5,
		GroupIDs:       []int64{1, 2},
		Password:       &OpenAIAccountPasswordInput{Password: " CreatePassw0rd! "},
	})

	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, "custom oauth", account.Name)
	require.Equal(t, openai.ClientID, account.GetCredential("client_id"))
	assertOpenAILoginToOAuthAuthorizeInputUsesCodexClient(t, authClient.last)
	require.Equal(t, PlatformOpenAI, account.Platform)
	require.Equal(t, AccountTypeOAuth, account.Type)
	require.Equal(t, StatusActive, account.Status)
	require.True(t, account.Schedulable)
	require.Equal(t, 2, account.Concurrency)
	require.Equal(t, 5, account.Priority)
	require.Equal(t, "at", account.GetCredential("access_token"))
	require.Equal(t, "rt", account.GetCredential("refresh_token"))
	require.Equal(t, true, account.Credentials[OpenAIHasRefreshTokenCredentialKey])
	require.Equal(t, true, account.Extra[openAIOAuthWebBackendEnabledExtraKey])
	require.NotContains(t, account.Extra, openAIOAuthImagesBackendEnabledExtraKey)
	require.NotZero(t, account.GetCredentialAsInt64("_token_version"))
	require.Equal(t, 0, loginClient.startCalls)
	require.Empty(t, loginClient.lastEmail)
	require.Equal(t, 0, fetcher.calls)
	require.Empty(t, fetcher.lastMailbox)
	require.Equal(t, 0, loginClient.submitCalls)
	require.Empty(t, loginClient.lastCode)
	require.Equal(t, 1, authClient.calls)
	require.Nil(t, authClient.last.Credential)
	require.Equal(t, " CreatePassw0rd! ", authClient.last.Password.Password)
	require.Equal(t, "custom@example.com", authClient.last.Email)
	require.Equal(t, int64(1), authClient.last.MailProviderID)
	require.Equal(t, int64(11), authClient.last.MailboxID)
	require.Equal(t, "custom", authClient.last.Mailbox)
	require.NotNil(t, authClient.last.ManualOTPProvider)
	require.Equal(t, account.ID, accountRepo.store.created.ID)
	require.Equal(t, []int64{1, 2}, accountRepo.store.boundGroups)
	require.Equal(t, []int64{1, 2}, account.GroupIDs)
	require.Equal(t, 1, mailboxRepo.createCalls)
}

func TestOpenAILoginToOAuthService_CreateOAuthFromEmailOTPRollsBackAccountWhenGroupBindFails(t *testing.T) {
	svc, _, _, _, accountRepo, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()
	accountRepo.store.bindGroupsErr = errors.New("bind groups failed")

	account, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{
		Email:          "custom@example.com",
		MailProviderID: 1,
		Name:           "custom oauth",
		GroupIDs:       []int64{1},
	})

	require.Nil(t, account)
	require.ErrorContains(t, err, "bind groups failed")
	require.NotNil(t, accountRepo.store.created)
	require.Equal(t, accountRepo.store.created.ID, accountRepo.store.deletedID)
}

func TestOpenAILoginToOAuthService_ReauthorizeOAuthFromEmailOTPUsesStoredPasswordBeforeForcingOTP(t *testing.T) {
	svc, _, _, authClient, accountRepo, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()
	accountRepo.store.accounts[42] = &Account{
		ID:          42,
		Name:        "existing oauth",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"access_token":  "old-at",
			"refresh_token": "old-rt",
			"email":         "user@example.com",
			"password":      " StoredPassw0rd! ",
		},
	}
	authClient.authorizeFn = func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
		if input.Password == nil || strings.TrimSpace(input.Password.Password) == "" {
			return nil, infraerrors.New(http.StatusBadRequest, OpenAILoginToOAuthForceOTPFailedReason, "Invalid authorization step")
		}
		require.Nil(t, input.Credential)
		require.Equal(t, " StoredPassw0rd! ", input.Password.Password)
		return &OpenAILoginToOAuthAuthorizeResult{Code: "auth-code", RedirectURL: "http://localhost:1455/auth/callback?code=auth-code"}, nil
	}

	updated, err := svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{
		AccountID:      42,
		MailProviderID: 1,
		MailboxID:      10,
	})

	require.NoError(t, err)
	require.NotNil(t, updated)
	require.Equal(t, 1, authClient.calls)
}

func TestOpenAILoginToOAuthService_ReauthorizeOAuthFromEmailOTPIgnoresStoredMailboxIDWhenRequested(t *testing.T) {
	svc, _, _, authClient, accountRepo, mailboxRepo := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()
	accountRepo.store.accounts[42] = &Account{
		ID:          42,
		Name:        "existing oauth",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"access_token":     "old-at",
			"refresh_token":    "old-rt",
			"email":            "custom@example.com",
			"mail_provider_id": int64(1),
			"mailbox_id":       int64(99),
		},
	}

	updated, err := svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{
		AccountID:             42,
		Email:                 "custom@example.com",
		MailProviderID:        1,
		MailboxID:             0,
		IgnoreStoredMailboxID: true,
	})

	require.NoError(t, err)
	require.NotNil(t, updated)
	require.Equal(t, 1, authClient.calls)
	require.NotEqual(t, int64(99), authClient.last.MailboxID)
	require.Equal(t, int64(11), authClient.last.MailboxID)
	require.Equal(t, "custom", authClient.last.Mailbox)
	require.Equal(t, 1, mailboxRepo.createCalls)
}

func TestOpenAILoginToOAuthService_ReauthorizeOAuthFromEmailOTPUpdatesTokenAndPreservesNonTokenCredentials(t *testing.T) {
	svc, loginClient, fetcher, authClient, accountRepo, mailboxRepo := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()
	now := time.Date(2026, 5, 3, 12, 0, 0, 0, time.UTC)
	accountRepo.store.accounts[42] = &Account{
		ID:           42,
		Name:         "existing oauth",
		Platform:     PlatformOpenAI,
		Type:         AccountTypeOAuth,
		Status:       StatusError,
		Schedulable:  false,
		ErrorMessage: "Token refresh failed (non-retryable): invalid_grant",
		Credentials: map[string]any{
			"access_token":            "old-at",
			"refresh_token":           "old-rt",
			"id_token":                "old-id-token",
			"expires_at":              "2099-01-01T00:00:00Z",
			"client_id":               "old-client",
			"chatgpt_account_id":      "old-account",
			"chatgpt_user_id":         "old-user",
			"organization_id":         "old-org",
			"plan_type":               "old-plan",
			"subscription_expires_at": "2099-12-31T00:00:00Z",
			"_token_version":          int64(1),
			"has_refresh_token":       true,
			"email":                   "user@example.com",
			"custom_model_field":      "keep-me",
			"session":                 map[string]any{"access_token": "old-login-session"},
			"cookie_header":           "session=old",
			"cookies":                 []any{map[string]any{"name": "session", "value": "old"}},
			"password":                "secret",
			"login_method":            OpenAILoginMethodEmailOTP,
			"mail_provider_id":        int64(1),
			"mailbox_id":              int64(10),
			"updated_at":              "2026-05-01T00:00:00Z",
		},
		RateLimitedAt:           &now,
		RateLimitResetAt:        &now,
		OverloadUntil:           &now,
		TempUnschedulableUntil:  &now,
		TempUnschedulableReason: "OAuth 401: old synthetic credential",
	}

	updated, err := svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{
		AccountID:      42,
		MailProviderID: 1,
		MailboxID:      10,
	})

	require.NoError(t, err)
	require.Equal(t, AccountTypeOAuth, updated.Type)
	require.Equal(t, "at", updated.GetCredential("access_token"))
	require.Equal(t, "rt", updated.GetCredential("refresh_token"))
	require.NotEqual(t, "2099-01-01T00:00:00Z", updated.GetCredential("expires_at"))
	require.Equal(t, openai.ClientID, updated.GetCredential("client_id"))
	require.NotEqual(t, openai.WebOAuthClientID, updated.GetCredential("client_id"))
	assertOpenAILoginToOAuthAuthorizeInputUsesCodexClient(t, authClient.last)
	for _, key := range []string{"id_token", "chatgpt_account_id", "chatgpt_user_id", "organization_id"} {
		require.NotContains(t, updated.Credentials, key)
	}
	require.Equal(t, "old-plan", updated.GetCredential("plan_type"))
	require.Equal(t, "2099-12-31T00:00:00Z", updated.GetCredential("subscription_expires_at"))
	require.Equal(t, true, updated.Credentials[OpenAIHasRefreshTokenCredentialKey])
	require.Greater(t, updated.GetCredentialAsInt64("_token_version"), int64(1))
	require.Equal(t, "keep-me", updated.GetCredential("custom_model_field"))
	require.Equal(t, "secret", updated.GetCredential("password"))
	require.Equal(t, OpenAILoginMethodEmailOTP, updated.GetCredential("login_method"))
	for _, key := range []string{"session", "cookie_header", "cookies", "mail_provider_id", "mailbox_id", "updated_at"} {
		require.NotContains(t, updated.Credentials, key)
	}
	require.Equal(t, StatusActive, updated.Status)
	require.True(t, updated.Schedulable)
	require.Empty(t, updated.ErrorMessage)
	require.Equal(t, &now, updated.RateLimitedAt)
	require.Equal(t, &now, updated.RateLimitResetAt)
	require.Equal(t, &now, updated.OverloadUntil)
	require.Nil(t, updated.TempUnschedulableUntil)
	require.Empty(t, updated.TempUnschedulableReason)
	require.Equal(t, 0, loginClient.startCalls)
	require.Empty(t, loginClient.lastEmail)
	require.Equal(t, 0, fetcher.calls)
	require.Empty(t, fetcher.lastMailbox)
	require.Equal(t, 0, loginClient.submitCalls)
	require.Equal(t, 1, authClient.calls)
	require.Nil(t, authClient.last.Credential)
	require.NotNil(t, authClient.last.ManualOTPProvider)
	require.NotNil(t, accountRepo.store.updated)
	require.Equal(t, 0, mailboxRepo.bindCalls)
}

func TestOpenAILoginToOAuthService_ReauthorizeOAuthFromEmailOTPUsesOAuthProxyWithoutPersistingIt(t *testing.T) {
	svc, _, _, authClient, accountRepo, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()
	accountProxyID := int64(7)
	oauthProxyID := int64(8)
	proxyRepo := &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{
		7: {ID: 7, Protocol: "http", Host: "127.0.0.1", Port: 8080},
		8: {ID: 8, Protocol: "http", Host: "127.0.0.2", Port: 8081},
	}}
	svc.proxyRepo = proxyRepo
	svc.oauthService.proxyRepo = proxyRepo
	accountRepo.store.accounts[42] = &Account{
		ID:          42,
		Name:        "existing oauth",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		ProxyID:     &accountProxyID,
		Credentials: map[string]any{"access_token": "old-at", "refresh_token": "old-rt", "email": "user@example.com"},
	}

	updated, err := svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{
		AccountID:      42,
		MailProviderID: 1,
		MailboxID:      10,
		OAuthProxyID:   &oauthProxyID,
	})

	require.NoError(t, err)
	require.NotNil(t, updated)
	require.NotNil(t, updated.ProxyID)
	require.Equal(t, accountProxyID, *updated.ProxyID)
	require.Equal(t, "http://127.0.0.2:8081", authClient.last.ProxyURL)
	require.NotNil(t, accountRepo.store.updated.ProxyID)
	require.Equal(t, accountProxyID, *accountRepo.store.updated.ProxyID)
}

func TestOpenAILoginToOAuthService_ReauthorizeOAuthFromEmailOTPProxyIDStillUpdatesAccountProxy(t *testing.T) {
	svc, _, _, authClient, accountRepo, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()
	oldProxyID := int64(7)
	newProxyID := int64(8)
	proxyRepo := &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{
		7: {ID: 7, Protocol: "http", Host: "127.0.0.1", Port: 8080},
		8: {ID: 8, Protocol: "http", Host: "127.0.0.2", Port: 8081},
	}}
	svc.proxyRepo = proxyRepo
	svc.oauthService.proxyRepo = proxyRepo
	accountRepo.store.accounts[42] = &Account{
		ID:          42,
		Name:        "existing oauth",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		ProxyID:     &oldProxyID,
		Credentials: map[string]any{"access_token": "old-at", "refresh_token": "old-rt", "email": "user@example.com"},
	}

	updated, err := svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{
		AccountID:      42,
		MailProviderID: 1,
		MailboxID:      10,
		ProxyID:        &newProxyID,
	})

	require.NoError(t, err)
	require.NotNil(t, updated)
	require.NotNil(t, updated.ProxyID)
	require.Equal(t, newProxyID, *updated.ProxyID)
	require.Equal(t, "http://127.0.0.2:8081", authClient.last.ProxyURL)
}

func TestOpenAILoginToOAuthService_ReauthorizeOAuthFromEmailOTPTokenCacheFailures(t *testing.T) {
	for _, failure := range []string{"before_commit", "after_commit", "authorization_failed"} {
		t.Run(failure, func(t *testing.T) {
			svc, _, _, authorizer, repo, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
			defer svc.oauthService.Stop()
			ctx := context.Background()
			cacheErr := errors.New("cache delete failed")
			cache := &openAILoginTokenCacheStub{}
			svc.tokenCache = cache
			until := time.Now().Add(time.Hour)
			const oldError = "Token revoked (401): old synthetic credential"
			const oldCooldown = "OAuth 401: old synthetic credential"
			repo.store.accounts[42] = &Account{
				ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
				Status: StatusError, ErrorMessage: oldError,
				TempUnschedulableUntil: &until, TempUnschedulableReason: oldCooldown,
				Credentials: map[string]any{"access_token": "old-at", "refresh_token": "old-rt", "email": "user@example.com"},
			}
			if failure == "authorization_failed" {
				authorizer.err = errors.New("synthetic authorization failed")
			}
			cache.deleteHook = func() error {
				if failure == "before_commit" {
					return cacheErr
				}
				if cache.deleteCalled == 2 {
					latest, err := repo.GetByID(ctx, 42)
					require.NoError(t, err)
					require.Equal(t, "at", latest.GetCredential("access_token"))
					latest.Status = StatusDisabled
					latest.Schedulable = false
					latest.TempUnschedulableUntil = &until
					latest.TempUnschedulableReason = "independent pause added after commit"
					require.NoError(t, repo.Update(ctx, latest))
					return cacheErr
				}
				return nil
			}
			account, err := svc.ReauthorizeOAuthFromEmailOTP(ctx, OpenAILoginReauthorizeOAuthInput{AccountID: 42})
			stored := repo.store.accounts[42]
			if failure == "after_commit" {
				require.NoError(t, err)
				require.Equal(t, StatusActive, account.Status)
				require.True(t, account.Schedulable)
				require.Equal(t, int32(2), cache.deleteCalled)
				require.Equal(t, "at", stored.GetCredential("access_token"))
				require.Equal(t, StatusDisabled, stored.Status)
				require.False(t, stored.Schedulable)
				require.Equal(t, "independent pause added after commit", stored.TempUnschedulableReason)
				return
			}
			require.Error(t, err)
			require.Nil(t, account)
			if failure == "before_commit" {
				require.ErrorIs(t, err, cacheErr)
				require.Equal(t, OpenAILoginToOAuthUpdateFailedReason, infraerrors.Reason(err))
				require.Equal(t, int32(1), cache.deleteCalled)
			} else {
				require.Zero(t, cache.deleteCalled)
			}
			require.Equal(t, "old-at", stored.GetCredential("access_token"))
			require.Equal(t, StatusError, stored.Status)
			require.False(t, stored.Schedulable)
			require.Equal(t, oldError, stored.ErrorMessage)
			require.Equal(t, oldCooldown, stored.TempUnschedulableReason)
		})
	}
}

func TestOpenAILoginToOAuthService_ReauthorizeOAuthFromEmailOTPRequiresAnAccessTokenToRecover(t *testing.T) {
	svc, exchange, repo := identityOAuthService(t)
	exchange.token.AccessToken = " "
	cache := &openAILoginTokenCacheStub{}
	svc.tokenCache = cache
	before := &Account{
		ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Status: StatusError, ErrorMessage: "OAuth 401: synthetic credential",
		Credentials: map[string]any{"access_token": "old-at", "email": "user@example.com"},
	}
	repo.store.accounts[before.ID] = before
	ctx := context.Background()
	account, err := svc.ReauthorizeOAuthFromEmailOTP(ctx, OpenAILoginReauthorizeOAuthInput{AccountID: before.ID})
	require.Equal(t, OpenAILoginToOAuthTokenExchangeFailedReason, infraerrors.Reason(err))
	require.Nil(t, account)
	require.Zero(t, cache.deleteCalled)
	stored, err := repo.GetByID(ctx, before.ID)
	require.NoError(t, err)
	require.Equal(t, before, stored)
}

func TestOpenAILoginToOAuthService_ReauthorizeOAuthFromEmailOTPGetByIDErrorIsObservableServerError(t *testing.T) {
	svc, loginClient, _, _, accountRepo, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()
	loadErr := errors.New("database unavailable")
	accountRepo.store.getByIDErr = loadErr

	account, err := svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{AccountID: 42, MailProviderID: 1, MailboxID: 10})

	require.Nil(t, account)
	require.Error(t, err)
	require.NotEqual(t, OpenAILoginToOAuthInvalidAccountReason, infraerrors.Reason(err))
	require.GreaterOrEqual(t, infraerrors.Code(err), http.StatusInternalServerError)
	require.ErrorIs(t, err, loadErr)
	require.Equal(t, 0, loginClient.startCalls)
}

func TestOpenAILoginToOAuthService_ReauthorizeOAuthFromEmailOTPRejectsNonOpenAIOAuthAccount(t *testing.T) {
	svc, loginClient, _, _, accountRepo, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
	defer svc.oauthService.Stop()
	accountRepo.store.accounts[42] = &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"email": "user@example.com"}}

	account, err := svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{AccountID: 42, MailProviderID: 1, MailboxID: 10})

	require.Nil(t, account)
	require.Error(t, err)
	require.Equal(t, OpenAILoginToOAuthInvalidAccountReason, infraerrors.Reason(err))
	require.Equal(t, 0, loginClient.startCalls)
}

func TestOpenAILoginToOAuthService_ReauthorizeOAuthRejectsInvalidTargetsBeforeLogin(t *testing.T) {
	parentID := int64(1)
	for _, tc := range []struct {
		name     string
		id       int64
		parentID *int64
		protocol string
		quota    string
	}{
		{name: "Excel shadow", id: 42, parentID: &parentID, protocol: UpstreamProtocolExcel},
		{name: "Spark shadow", id: 42, parentID: &parentID, protocol: UpstreamProtocolDefault, quota: QuotaDimensionSpark},
		{name: "legacy Spark shadow", id: 42, parentID: &parentID, quota: QuotaDimensionSpark},
		{name: "wrong row from repository", id: 43},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, loginClient, _, authClient, accountRepo, _ := newOpenAILoginToOAuthEmailOTPServiceForTest()
			defer svc.oauthService.Stop()
			accountRepo.store.accounts[42] = &Account{
				ID: tc.id, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
				ParentAccountID: tc.parentID, UpstreamProtocol: tc.protocol, QuotaDimension: tc.quota,
				Credentials: map[string]any{"email": "user@example.com"},
			}

			account, err := svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{AccountID: 42, MailProviderID: 1, MailboxID: 10})

			require.Nil(t, account)
			require.Equal(t, OpenAILoginToOAuthInvalidAccountReason, infraerrors.Reason(err))
			require.Zero(t, loginClient.startCalls)
			require.Zero(t, authClient.calls)
			require.Zero(t, accountRepo.store.updateCalls)
		})
	}
}

func TestOpenAILoginService_StartValidation(t *testing.T) {
	svc, client, _, _, _ := newOpenAILoginServiceForTest()
	ctx := context.Background()

	_, err := svc.Start(ctx, OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "", MailProviderID: 1, MailboxID: 10})
	require.ErrorContains(t, err, "OPENAI_LOGIN_EMAIL_REQUIRED")
	require.Equal(t, 0, client.startCalls)

	result, err := svc.Start(ctx, OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@other-domain.test", MailProviderID: 1, MailboxID: 10})
	require.NoError(t, err)
	require.Equal(t, "user@other-domain.test", result.Email)
	require.Equal(t, int64(10), result.MailboxID)
	require.Equal(t, 1, client.startCalls)

	_, err = svc.Start(ctx, OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "other@example.com", MailProviderID: 1, MailboxID: 10})
	require.ErrorContains(t, err, "OPENAI_LOGIN_MAILBOX_EMAIL_MISMATCH")
	require.Equal(t, 1, client.startCalls)

	svc.providerRepo.(*fakeMailProviderRepo).providers[1].Enabled = false
	_, err = svc.Start(ctx, OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@example.com", MailProviderID: 1, MailboxID: 10})
	require.ErrorContains(t, err, "OPENAI_LOGIN_MAIL_PROVIDER_DISABLED")
	require.Equal(t, 1, client.startCalls)
}

func TestOpenAILoginService_StartCreatesMailboxForCustomEmail(t *testing.T) {
	svc, client, _, _, mailboxRepo := newOpenAILoginServiceForTest()

	result, err := svc.Start(context.Background(), OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "custom@example.com", MailProviderID: 1})
	require.NoError(t, err)
	require.NotEmpty(t, result.LoginSessionID)
	require.Equal(t, "custom@example.com", result.Email)
	require.Equal(t, int64(11), result.MailboxID)
	require.Equal(t, 1, mailboxRepo.createCalls)
	require.NotNil(t, mailboxRepo.createdMailbox)
	require.Equal(t, "custom@example.com", mailboxRepo.createdMailbox.Email)
	require.Equal(t, "custom", mailboxRepo.createdMailbox.Mailbox)
	require.Equal(t, MailCodeMailboxStatusActive, mailboxRepo.createdMailbox.Status)
	require.Equal(t, 1, client.startCalls)
	require.Equal(t, "custom@example.com", client.lastEmail)

	session, ok := svc.sessionStore.Get(result.LoginSessionID)
	require.True(t, ok)
	require.Equal(t, int64(11), session.MailboxID)
}

func TestOpenAILoginService_StartCreatesSession(t *testing.T) {
	svc, client, _, _, _ := newOpenAILoginServiceForTest()
	proxyID := int64(7)
	svc.proxyRepo = &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{7: {ID: 7, Protocol: "http", Host: "127.0.0.1", Port: 8080}}}

	result, err := svc.Start(context.Background(), OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "USER@example.com", MailProviderID: 1, MailboxID: 10, ProxyID: &proxyID})
	require.NoError(t, err)
	require.NotEmpty(t, result.LoginSessionID)
	require.Equal(t, "user@example.com", result.Email)
	require.Equal(t, openAILoginStatusCodeSent, result.Status)
	require.Equal(t, 1, client.startCalls)
	require.Equal(t, "user@example.com", client.lastEmail)
	require.Equal(t, "http://127.0.0.1:8080", client.lastStartProxyURL)

	session, ok := svc.sessionStore.Get(result.LoginSessionID)
	require.True(t, ok)
	require.Equal(t, int64(1), session.MailProviderID)
	require.Equal(t, int64(10), session.MailboxID)
}

func TestOpenAILoginService_StartRecordsOTPSinceFiveSecondsBeforeSendingCode(t *testing.T) {
	svc, client, fetcher, _, _ := newOpenAILoginServiceForTest()
	beforeSend := time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)
	expectedSince := beforeSend.Add(-5 * time.Second)
	afterSend := beforeSend.Add(2 * time.Second)
	current := beforeSend
	svc.now = func() time.Time { return current }
	svc.sessionStore.now = svc.now
	client.onStart = func() {
		current = afterSend
	}

	start, err := svc.Start(context.Background(), OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@example.com", MailProviderID: 1, MailboxID: 10})
	require.NoError(t, err)

	_, err = svc.Complete(context.Background(), OpenAILoginCompleteInput{ClientID: openai.ChatGPTWebOAuthClientID, LoginSessionID: start.LoginSessionID})
	require.NoError(t, err)
	require.Equal(t, expectedSince, fetcher.lastSince)
}

func TestOpenAILoginService_StartAllowsMailboxAlreadyReferencedByAnotherAccount(t *testing.T) {
	svc, client, _, _, mailboxRepo := newOpenAILoginServiceForTest()
	otherAccountID := int64(999)
	mailboxRepo.mailboxes[10].BoundAccountID = &otherAccountID

	result, err := svc.Start(context.Background(), OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@example.com", MailProviderID: 1, MailboxID: 10})
	require.NoError(t, err)
	require.Equal(t, int64(10), result.MailboxID)
	require.Equal(t, 1, client.startCalls)
}

func TestOpenAILoginService_CreateWithEmailOTPReusesExistingMailboxByNameWithoutBinding(t *testing.T) {
	svc, client, fetcher, _, mailboxRepo := newOpenAILoginServiceForTest()
	legacyAccountID := int64(900)
	mailboxRepo.mailboxes[10] = &MailCodeMailbox{ID: 10, ProviderID: 1, Email: "legacy@example.net", Mailbox: "custom", Status: MailCodeMailboxStatusActive, BoundAccountID: &legacyAccountID}
	mailboxRepo.boundByAcct[legacyAccountID] = mailboxRepo.mailboxes[10]
	client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "access-created", CookieHeader: "session=created", SavedAt: "2026-05-02T12:00:00Z"}
	fetcher.otp = &MailCodeOTPResult{Code: "654321", MessageID: "msg-2"}

	account, err := svc.CreateWithEmailOTP(context.Background(), OpenAILoginCreateInput{
		Email:          "custom@example.com",
		MailProviderID: 1,
		ClientID:       openai.ChatGPTWebOAuthClientID,
		Name:           "custom login",
	})

	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, "custom@example.com", account.GetCredential("email"))
	require.Equal(t, "10", account.GetCredential("mailbox_id"))
	require.Equal(t, "custom@example.com", client.lastEmail)
	require.Equal(t, "custom", fetcher.lastMailbox)
	require.Equal(t, 0, mailboxRepo.createCalls)
	require.Equal(t, 0, mailboxRepo.bindCalls)
	require.Equal(t, legacyAccountID, *mailboxRepo.mailboxes[10].BoundAccountID)
}

func TestOpenAILoginService_CreateWithEmailOTPUsesOAuthProxyOnlyForLoginFlow(t *testing.T) {
	svc, client, fetcher, _, _ := newOpenAILoginServiceForTest()
	accountProxyID := int64(7)
	oauthProxyID := int64(8)
	svc.proxyRepo = &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{
		7: {ID: 7, Protocol: "http", Host: "127.0.0.1", Port: 8080},
		8: {ID: 8, Protocol: "http", Host: "127.0.0.2", Port: 8081},
	}}
	client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "access-created", CookieHeader: "session=created", SavedAt: "2026-05-02T12:00:00Z"}
	fetcher.otp = &MailCodeOTPResult{Code: "654321", MessageID: "msg-2"}

	account, err := svc.CreateWithEmailOTP(context.Background(), OpenAILoginCreateInput{
		Email:          "custom@example.com",
		MailProviderID: 1,
		ClientID:       openai.ChatGPTWebOAuthClientID,
		Name:           "custom login",
		ProxyID:        &accountProxyID,
		OAuthProxyID:   &oauthProxyID,
	})

	require.NoError(t, err)
	require.NotNil(t, account)
	require.NotNil(t, account.ProxyID)
	require.Equal(t, accountProxyID, *account.ProxyID)
	require.Equal(t, "http://127.0.0.2:8081", client.lastStartProxyURL)
	require.Equal(t, "http://127.0.0.2:8081", client.lastSubmitProxyURL)
}

type excelEmailOTPOAuthClient struct {
	openaiOAuthClientStateStub
	accessToken  string
	idToken      string
	lastProxyURL string
	omitRefresh  bool
}

func (s *excelEmailOTPOAuthClient) ExchangeCode(ctx context.Context, code, verifier, redirectURI, proxyURL, clientID string) (*openai.TokenResponse, error) {
	s.lastProxyURL = proxyURL
	response, err := s.openaiOAuthClientStateStub.ExchangeCode(ctx, code, verifier, redirectURI, proxyURL, clientID)
	if response != nil {
		response.AccessToken = s.accessToken
		response.IDToken = s.accessToken
		if s.idToken != "" {
			response.IDToken = s.idToken
		}
		if s.omitRefresh {
			response.RefreshToken = ""
		}
	}
	return response, err
}

func TestOpenAILoginService_ReauthorizeWebOAuthClientRotation(t *testing.T) {
	clients := []string{openai.WebOAuthClientID, openai.ExcelWebOAuthClientID, openai.ChatGPTWebOAuthClientID}
	for _, oldClient := range clients {
		for _, newClient := range clients {
			for _, cacheFails := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s_to_%s/cache_fails_%t", oldClient, newClient, cacheFails), func(t *testing.T) {
					svc, client, fetcher, repo, _ := newOpenAILoginServiceForTest()
					client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "session-new", CookieHeader: "cookie=new"}
					fetcher.otp = &MailCodeOTPResult{Code: "123456"}
					previous := &Account{
						ID: 200, Platform: PlatformOpenAI, Type: AccountTypeWeb,
						Status: StatusError, Schedulable: false, ErrorMessage: "Token revoked (401): old synthetic credential",
						Credentials: map[string]any{
							"email": "user@example.com", "mail_provider_id": int64(1), "mailbox_id": int64(10),
							"client_id": oldClient, "access_token": "old-access", "refresh_token": "old-refresh", "authorized_email": "user@example.com",
							"session": map[string]any{"client_id": oldClient, "refresh_token": "old-refresh", "access_token": "old-access"},
						},
					}
					repo.store.accounts[200] = cloneAccountForOpenAILoginTest(previous)
					exchange := &excelEmailOTPOAuthClient{accessToken: "oauth-new", omitRefresh: true}
					oauth := NewOpenAIOAuthService(nil, exchange)
					defer oauth.Stop()
					authorizer := &fakeOpenAILoginToOAuthClient{result: serviceOpenAILoginToOAuthAuthorizeResultShim{Code: "code"}}
					cache := &openAILoginTokenCacheStub{}
					if cacheFails {
						cache.deleteErr = errors.New("cache unavailable")
					}
					svc.loginToOAuthService = NewOpenAILoginToOAuthService(repo, svc.mailboxRepo, svc.providerRepo, nil, oauth, authorizer, cache, fetcher, client)
					updated, err := svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{AccountID: 200, ClientID: newClient})
					if cacheFails {
						require.Error(t, err)
						require.Nil(t, updated)
						require.Nil(t, repo.store.updated)
						require.Equal(t, previous, repo.store.accounts[200])
						require.Equal(t, int32(1), cache.deleteCalled)
						return
					}
					require.NoError(t, err)
					require.Equal(t, StatusActive, updated.Status)
					require.True(t, updated.Schedulable)
					require.Empty(t, updated.ErrorMessage)
					stored := repo.store.accounts[previous.ID]
					require.Equal(t, StatusActive, stored.Status)
					require.True(t, stored.Schedulable)
					require.Empty(t, stored.ErrorMessage)
					require.Equal(t, newClient, OpenAIWebClientIDFromAccount(updated))
					if newClient == openai.ChatGPTWebOAuthClientID {
						require.Equal(t, "session-new", updated.GetCredential("access_token"))
						require.Zero(t, exchange.exchangeCalled)
					} else {
						require.Equal(t, "oauth-new", updated.GetCredential("access_token"))
						require.Equal(t, newClient, exchange.lastClientID)
						require.Equal(t, int32(1), exchange.exchangeCalled)
					}
					require.Empty(t, OpenAIWebRefreshTokenFromAccount(stored))
					require.Empty(t, openAILoginSessionCredentialFromCredentials(stored.Credentials).RefreshToken)
					require.Equal(t, []string{OpenAITokenCacheKey(previous), OpenAITokenCacheKey(updated)}, cache.deletedKeys)
					shadow := &Account{ID: 201, ParentAccountID: &previous.ID, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
						UpstreamProtocol: UpstreamProtocolExcel, QuotaDimension: QuotaDimensionGlobal, Credentials: map[string]any{}}
					resolved, err := resolveCredentialAccount(context.Background(), repo, shadow)
					require.NoError(t, err)
					require.Equal(t, updated.Credentials, resolved.Credentials)
					require.Equal(t, cache.deletedKeys[1], OpenAITokenCacheKey(resolved))
					require.Empty(t, shadow.Credentials)
				})
			}
		}
	}
}

func TestOpenAILoginService_WebOAuthWithEmailOTP(t *testing.T) {
	for _, requestedClientID := range []string{openai.ExcelWebOAuthClientID, openai.WebOAuthClientID, "", " \t "} {
		clientID := openai.NormalizeWebOAuthClientID(requestedClientID)
		for _, reauthorize := range []bool{false, true} {
			for _, failure := range []string{"", "authorize", "state", "callback", "exchange", "empty_token", "email_mismatch"} {
				t.Run(fmt.Sprintf("%q/reauthorize_%t/result_%s", requestedClientID, reauthorize, failure), func(t *testing.T) {
					redirectURI := openai.DefaultRedirectURIByContextAndClientID(PlatformOpenAI, AccountTypeWeb, "oauth", clientID)
					svc, client, fetcher, accountRepo, _ := newOpenAILoginServiceForTest()
					client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "browser-access", RefreshToken: "browser-refresh", CookieHeader: "session=created", ChatGPTAccountID: "account-id", ChatGPTUserID: "user-id", OrganizationID: "org-id"}
					fetcher.otp = &MailCodeOTPResult{Code: "654321"}
					claims := `{"email":"CUSTOM@example.com","https://api.openai.com/auth":{"chatgpt_account_id":"excel-account","chatgpt_user_id":"user-id","organizations":[{"id":"excel-org","is_default":true}]}}`
					if failure == "email_mismatch" {
						claims = strings.Replace(claims, "CUSTOM@example.com", "other@example.com", 1)
					}
					exchange := &excelEmailOTPOAuthClient{accessToken: "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".sig"}
					if failure == "empty_token" {
						exchange.accessToken = "  "
					}
					if failure == "exchange" {
						exchange.exchangeErr = errors.New("exchange failed")
					}
					oauth := NewOpenAIOAuthService(nil, exchange)
					defer oauth.Stop()
					authorizer := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
						parsed, err := url.Parse(input.AuthURL)
						require.NoError(t, err)
						require.Equal(t, clientID, parsed.Query().Get("client_id"))
						require.Equal(t, redirectURI, parsed.Query().Get("redirect_uri"))
						require.Equal(t, redirectURI, input.RedirectURI)
						require.Equal(t, input.State, parsed.Query().Get("state"))
						if clientID == openai.ExcelWebOAuthClientID {
							require.Equal(t, openai.ExcelWebOAuthScopes, parsed.Query().Get("scope"))
							require.True(t, strings.HasPrefix(input.State, "bps."))
							require.True(t, strings.HasSuffix(input.State, ".PC"))
						}
						require.Nil(t, input.Credential)
						require.Zero(t, client.startCalls)
						require.Zero(t, client.submitCalls)
						require.Equal(t, int64(1), input.MailProviderID)
						require.NotNil(t, input.ManualOTPProvider)
						if failure == "authorize" {
							return nil, errors.New("authorization failed")
						}
						result := &OpenAILoginToOAuthAuthorizeResult{Code: "excel-code", State: input.State}
						if failure == "state" {
							result.State = "invalid-state"
						}
						if failure == "callback" {
							result.Code = ""
						}
						return result, nil
					}}
					cache := &openAILoginTokenCacheStub{}
					svc.loginToOAuthService = NewOpenAILoginToOAuthService(accountRepo, svc.mailboxRepo, svc.providerRepo, nil, oauth, authorizer, cache, fetcher, client)
					var account *Account
					var err error
					previous := &Account{ID: 200, Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
						"email": "custom@example.com", "mail_provider_id": int64(1), "client_id": requestedClientID,
						"access_token": "old-access", "refresh_token": "old-refresh",
					}}
					if requestedClientID == "" {
						delete(previous.Credentials, "client_id")
					}
					if reauthorize {
						accountRepo.store.accounts[200] = cloneAccountForOpenAILoginTest(previous)
						account, err = svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{AccountID: 200})
					} else {
						account, err = svc.CreateWithEmailOTP(context.Background(), OpenAILoginCreateInput{
							Email: "custom@example.com", MailProviderID: 1, ClientID: requestedClientID,
						})
					}
					if failure != "" {
						require.Error(t, err)
						require.Nil(t, account)
						require.Nil(t, accountRepo.store.created)
						require.Nil(t, accountRepo.store.updated)
						require.Zero(t, cache.deleteCalled)
						if reauthorize {
							require.Equal(t, previous, accountRepo.store.accounts[200])
						}
						switch failure {
						case "authorize", "state", "callback":
							require.Zero(t, exchange.exchangeCalled)
						default:
							require.Equal(t, int32(1), exchange.exchangeCalled)
						}
						if failure == "email_mismatch" {
							require.Equal(t, "OPENAI_LOGIN_OAUTH_IDENTITY_MISMATCH", infraerrors.Reason(err))
						}
						if failure == "empty_token" {
							require.Equal(t, OpenAILoginToOAuthTokenExchangeFailedReason, infraerrors.Reason(err))
						}
						require.Equal(t, "browser-access", client.submitCredential.AccessToken)
						return
					}
					require.NoError(t, err)
					require.Equal(t, int32(1), exchange.exchangeCalled)
					require.Equal(t, clientID, exchange.lastClientID)
					require.Equal(t, redirectURI, exchange.lastRedirectURI)
					require.Equal(t, AccountTypeWeb, account.Type)
					require.Equal(t, exchange.accessToken, account.GetCredential("access_token"))
					require.Equal(t, "rt", account.GetCredential("refresh_token"))
					require.Equal(t, clientID, account.GetCredential("client_id"))
					require.Equal(t, "excel-account", account.GetCredential("chatgpt_account_id"))
					require.Equal(t, "user-id", account.GetCredential("chatgpt_user_id"))
					require.Equal(t, "excel-org", account.GetCredential("organization_id"))
					require.Equal(t, "custom@example.com", account.GetCredential("email"))
					if reauthorize {
						require.Equal(t, account.ID, accountRepo.store.updated.ID)
						require.Equal(t, int32(2), cache.deleteCalled)
					} else {
						require.Equal(t, account.ID, accountRepo.store.created.ID)
					}
				})
			}
		}
	}
}

func TestOpenAILoginService_CreateWithEmailOTPCompletesAndCreatesAccount(t *testing.T) {
	svc, client, fetcher, accountRepo, mailboxRepo := newOpenAILoginServiceForTest()
	client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "access-created", CookieHeader: "session=created", SavedAt: "2026-05-02T12:00:00Z"}
	fetcher.otp = &MailCodeOTPResult{Code: "654321", MessageID: "msg-2"}

	account, err := svc.CreateWithEmailOTP(context.Background(), OpenAILoginCreateInput{
		Email:          "custom@example.com",
		MailProviderID: 1,
		ClientID:       openai.ChatGPTWebOAuthClientID,
		Name:           "custom login",
		Concurrency:    2,
		Priority:       5,
	})
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, "custom login", account.Name)
	require.Equal(t, "access-created", account.GetCredential("access_token"))
	require.Equal(t, openai.ChatGPTWebOAuthClientID, account.GetCredential("client_id"))
	require.Equal(t, "custom@example.com", account.GetCredential("email"))
	require.Equal(t, "11", account.GetCredential("mailbox_id"))
	require.Equal(t, 1, client.startCalls)
	require.Equal(t, 1, fetcher.calls)
	require.Equal(t, "custom", fetcher.lastMailbox)
	require.Equal(t, 1, client.submitCalls)
	require.Equal(t, "654321", client.lastCode)
	require.Equal(t, 1, mailboxRepo.createCalls)
	require.Equal(t, 0, mailboxRepo.bindCalls)
	require.Equal(t, account.ID, accountRepo.store.created.ID)
}

func TestOpenAILoginService_CreateWithEmailOTPAllowsManualOTPWithProvider(t *testing.T) {
	svc, client, fetcher, _, _ := newOpenAILoginServiceForTest()
	client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "access-created", CookieHeader: "session=created", SavedAt: "2026-05-02T12:00:00Z"}
	fetcher.block = true
	fetcher.waitStarted = make(chan struct{}, 1)
	eventCh := make(chan OpenAILoginFlowLogEvent, 10)
	ctx := WithOpenAILoginFlowLogger(context.Background(), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) {
		eventCh <- event
	}))

	accountCh := make(chan *Account, 1)
	errCh := make(chan error, 1)
	go func() {
		account, err := svc.CreateWithEmailOTP(ctx, OpenAILoginCreateInput{Email: "custom@example.com", MailProviderID: 1, Name: "custom login", ClientID: openai.ChatGPTWebOAuthClientID})
		if err != nil {
			errCh <- err
			return
		}
		accountCh <- account
	}()

	select {
	case <-fetcher.waitStarted:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for fetcher")
	}
	var sessionID string
	deadline := time.After(time.Second)
	for sessionID == "" {
		select {
		case event := <-eventCh:
			if event.Phase == "otp_required" && event.Metadata["mailbox"] == "custom" {
				sessionID = event.Metadata["session_id"]
			}
		case <-deadline:
			t.Fatal("timed out waiting for manual OTP event")
		}
	}
	require.NoError(t, svc.SubmitManualOTP(sessionID, "777888"))

	select {
	case account := <-accountCh:
		require.NotNil(t, account)
	case err := <-errCh:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for account")
	}
	require.Equal(t, "777888", client.lastCode)
}

func TestOpenAILoginService_CreateWithEmailOTPRollsBackAccountWhenGroupBindFails(t *testing.T) {
	svc, client, fetcher, accountRepo, mailboxRepo := newOpenAILoginServiceForTest()
	svc.groupRepo = &fakeOpenAILoginGroupRepo{existing: map[int64]bool{1: true}}
	accountRepo.store.bindGroupsErr = errors.New("bind groups failed")
	client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "access-created", CookieHeader: "session=created", SavedAt: "2026-05-02T12:00:00Z"}
	fetcher.otp = &MailCodeOTPResult{Code: "654321", MessageID: "msg-2"}

	account, err := svc.CreateWithEmailOTP(context.Background(), OpenAILoginCreateInput{
		Email:          "custom@example.com",
		MailProviderID: 1,
		ClientID:       openai.ChatGPTWebOAuthClientID,
		Name:           "custom login",
		GroupIDs:       []int64{1},
	})
	require.Nil(t, account)
	require.ErrorContains(t, err, "bind groups failed")
	require.Equal(t, accountRepo.store.created.ID, accountRepo.store.deletedID)
	require.Equal(t, 0, mailboxRepo.unbindCalls)
	require.Nil(t, mailboxRepo.mailboxes[11].BoundAccountID)
}

func TestOpenAILoginService_CreateWithEmailOTPCompletesAndPersistsPlanMetadata(t *testing.T) {
	svc, client, fetcher, _, _ := newOpenAILoginServiceForTest()
	accessToken := openAILoginPlanAccessToken(t, "acc_plus", "user_plus", "org_plus")
	withOpenAILoginPlanServer(t, svc, "plus", "2030-01-01T00:00:00Z", "acc_plus", "user_plus", "org_plus")
	client.submitCredential = &OpenAILoginSessionCredential{AccessToken: accessToken, CookieHeader: "session=created", SavedAt: "2026-05-02T12:00:00Z"}
	fetcher.otp = &MailCodeOTPResult{Code: "654321", MessageID: "msg-2"}

	account, err := svc.CreateWithEmailOTP(context.Background(), OpenAILoginCreateInput{
		Email:          "custom@example.com",
		MailProviderID: 1,
		ClientID:       openai.ChatGPTWebOAuthClientID,
		Name:           "custom login",
	})

	require.NoError(t, err)
	require.Empty(t, account.GetCredential("plan_type"))
	require.Equal(t, "plus", account.GetCredential("chatgpt_plan_type"))
	require.Equal(t, "2030-01-01T00:00:00Z", account.GetCredential("subscription_expires_at"))
	require.Equal(t, "acc_plus", account.GetCredential("chatgpt_account_id"))
	require.Equal(t, "user_plus", account.GetCredential("chatgpt_user_id"))
	require.Equal(t, "org_plus", account.GetCredential("organization_id"))
	sessionRaw, ok := account.Credentials["session"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "plus", sessionRaw["plan_type"])
	require.Equal(t, "2030-01-01T00:00:00Z", sessionRaw["subscription_expires_at"])
}

func TestOpenAILoginService_CompleteCreatesAccountWithoutBindingMailbox(t *testing.T) {
	svc, client, fetcher, accountRepo, mailboxRepo := newOpenAILoginServiceForTest()
	client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "access-created", CookieHeader: "session=created", SavedAt: "2026-05-02T12:00:00Z"}
	fetcher.otp = &MailCodeOTPResult{Code: "654321", MessageID: "msg-2"}

	start, err := svc.Start(context.Background(), OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@example.com", MailProviderID: 1, MailboxID: 10})
	require.NoError(t, err)
	account, err := svc.Complete(context.Background(), OpenAILoginCompleteInput{
		ClientID:       openai.ChatGPTWebOAuthClientID,
		LoginSessionID: start.LoginSessionID,
		Name:           "login account",
		Concurrency:    3,
		Priority:       9,
	})
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, PlatformOpenAI, account.Platform)
	require.Equal(t, openAILoginAccountType, account.Type)
	require.Equal(t, "login account", account.Name)
	require.Equal(t, 3, account.Concurrency)
	require.Equal(t, 9, account.Priority)
	require.Equal(t, "access-created", account.GetCredential("access_token"))
	require.Equal(t, OpenAILoginMethodEmailOTP, account.GetCredential("login_method"))
	require.Equal(t, "1", account.GetCredential("mail_provider_id"))
	require.Equal(t, "10", account.GetCredential("mailbox_id"))
	require.Equal(t, "user@example.com", account.GetCredential("email"))
	require.True(t, IsOpenAIWebAccount(account))
	require.True(t, account.IsOpenAIOAuth())
	require.Equal(t, true, account.Extra[openAIOAuthWebBackendEnabledExtraKey])
	require.NotContains(t, account.Extra, openAIOAuthImagesBackendEnabledExtraKey)
	require.True(t, account.IsOpenAIImagesBackendEnabled())
	require.Equal(t, 1, fetcher.calls)
	require.Equal(t, "user", fetcher.lastMailbox)
	require.Equal(t, 1, client.submitCalls)
	require.Equal(t, "654321", client.lastCode)
	require.Equal(t, 0, mailboxRepo.bindCalls)
	require.Equal(t, account.ID, accountRepo.store.created.ID)

	sessionRaw, ok := account.Credentials["session"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "session=created", sessionRaw["cookie_header"])

	_, ok = svc.sessionStore.Get(start.LoginSessionID)
	require.False(t, ok)
}

func TestOpenAILoginService_CompleteRejectsChangedProxy(t *testing.T) {
	svc, client, _, _, _ := newOpenAILoginServiceForTest()
	proxyA := int64(7)
	proxyB := int64(8)
	svc.proxyRepo = &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{
		7: {ID: 7, Protocol: "http", Host: "127.0.0.1", Port: 8080},
		8: {ID: 8, Protocol: "http", Host: "127.0.0.2", Port: 8081},
	}}

	start, err := svc.Start(context.Background(), OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@example.com", MailProviderID: 1, MailboxID: 10, ProxyID: &proxyA})
	require.NoError(t, err)

	account, err := svc.Complete(context.Background(), OpenAILoginCompleteInput{ClientID: openai.ChatGPTWebOAuthClientID, LoginSessionID: start.LoginSessionID, ProxyID: &proxyB})
	require.Nil(t, account)
	require.Error(t, err)
	var app *infraerrors.ApplicationError
	require.True(t, errors.As(err, &app))
	require.Equal(t, "OPENAI_LOGIN_PROXY_CHANGED", app.Reason)
	require.Equal(t, 0, client.submitCalls)
}

func TestOpenAILoginService_CompleteAllowsSameProxy(t *testing.T) {
	svc, client, fetcher, _, _ := newOpenAILoginServiceForTest()
	proxyA := int64(7)
	svc.proxyRepo = &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{
		7: {ID: 7, Protocol: "http", Host: "127.0.0.1", Port: 8080},
	}}
	fetcher.otp = &MailCodeOTPResult{Code: "654321", MessageID: "msg-2"}

	start, err := svc.Start(context.Background(), OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@example.com", MailProviderID: 1, MailboxID: 10, ProxyID: &proxyA})
	require.NoError(t, err)

	account, err := svc.Complete(context.Background(), OpenAILoginCompleteInput{ClientID: openai.ChatGPTWebOAuthClientID, LoginSessionID: start.LoginSessionID, ProxyID: &proxyA})
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, 1, client.submitCalls)
	require.Equal(t, "http://127.0.0.1:8080", client.lastSubmitProxyURL)
	require.NotNil(t, account.ProxyID)
	require.Equal(t, proxyA, *account.ProxyID)
}

func TestOpenAILoginService_CompleteRejectsProxyAddedAfterDirectStart(t *testing.T) {
	svc, client, _, _, _ := newOpenAILoginServiceForTest()
	proxyA := int64(7)
	svc.proxyRepo = &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{
		7: {ID: 7, Protocol: "http", Host: "127.0.0.1", Port: 8080},
	}}

	start, err := svc.Start(context.Background(), OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@example.com", MailProviderID: 1, MailboxID: 10})
	require.NoError(t, err)

	account, err := svc.Complete(context.Background(), OpenAILoginCompleteInput{ClientID: openai.ChatGPTWebOAuthClientID, LoginSessionID: start.LoginSessionID, ProxyID: &proxyA})
	require.Nil(t, account)
	require.Error(t, err)
	var app *infraerrors.ApplicationError
	require.True(t, errors.As(err, &app))
	require.Equal(t, "OPENAI_LOGIN_PROXY_CHANGED", app.Reason)
	require.Equal(t, 0, client.submitCalls)
}

func TestOpenAILoginService_CompleteIgnoresMailboxBindFailuresBecauseMailboxesAreReusable(t *testing.T) {
	svc, _, _, accountRepo, mailboxRepo := newOpenAILoginServiceForTest()
	mailboxRepo.bindErr = ErrMailCodeAccountAlreadyBound

	start, err := svc.Start(context.Background(), OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@example.com", MailProviderID: 1, MailboxID: 10})
	require.NoError(t, err)

	account, err := svc.Complete(context.Background(), OpenAILoginCompleteInput{ClientID: openai.ChatGPTWebOAuthClientID, LoginSessionID: start.LoginSessionID})
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, 0, mailboxRepo.bindCalls)
	require.NotNil(t, accountRepo.store.created)
	require.Zero(t, accountRepo.store.deletedID)
}

func TestOpenAILoginService_CompleteResendsOTPWhenFirstWaitFindsNoCode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, client, fetcher, _, _ := newOpenAILoginServiceForTest()
		client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "access-created", CookieHeader: "session=created", SavedAt: "2026-05-02T12:00:00Z"}
		fetcher.otps = []*MailCodeOTPResult{{Code: ""}, {Code: "778899", MessageID: "msg-retry"}}
		start, err := svc.Start(context.Background(), OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@example.com", MailProviderID: 1, MailboxID: 10})
		require.NoError(t, err)

		account, err := svc.Complete(context.Background(), OpenAILoginCompleteInput{ClientID: openai.ChatGPTWebOAuthClientID, LoginSessionID: start.LoginSessionID})
		require.NoError(t, err)
		require.NotNil(t, account)
		require.Equal(t, 2, fetcher.calls)
		require.Equal(t, 1, client.resendCalls)
		require.Equal(t, 1, client.submitCalls)
		require.Equal(t, "778899", client.lastCode)
	})
}

func TestOpenAILoginService_CreateWithEmailOTPEmitsSingleErrorLogWhenOTPStillMissing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, _, fetcher, _, _ := newOpenAILoginServiceForTest()
		fetcher.otps = []*MailCodeOTPResult{{Code: ""}, {Code: ""}}
		var events []OpenAILoginFlowLogEvent
		ctx := WithOpenAILoginFlowLogger(context.Background(), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) {
			if event.Type == "error" {
				events = append(events, event)
			}
		}))

		account, err := svc.CreateWithEmailOTP(ctx, OpenAILoginCreateInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@example.com", MailProviderID: 1, MailboxID: 10})
		require.Nil(t, account)
		require.Error(t, err)
		require.Len(t, events, 1)
	})
}

func TestOpenAILoginService_CompleteOTPErrorDoesNotSubmit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc, client, fetcher, _, _ := newOpenAILoginServiceForTest()
		fetcher.err = context.DeadlineExceeded
		start, err := svc.Start(context.Background(), OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@example.com", MailProviderID: 1, MailboxID: 10})
		require.NoError(t, err)

		account, err := svc.Complete(context.Background(), OpenAILoginCompleteInput{ClientID: openai.ChatGPTWebOAuthClientID, LoginSessionID: start.LoginSessionID})
		require.Nil(t, account)
		require.ErrorContains(t, err, "OPENAI_LOGIN_OTP_WAIT_FAILED")
		require.Equal(t, 0, client.submitCalls)
	})
}

func TestOpenAILoginService_ReauthorizeWebRejectsInvalidTargetsBeforeLogin(t *testing.T) {
	parentID := int64(1)
	for _, tc := range []struct {
		name     string
		id       int64
		parentID *int64
	}{
		{name: "child account", id: 42, parentID: &parentID},
		{name: "wrong row from repository", id: 43},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, loginClient, _, accountRepo, _ := newOpenAILoginServiceForTest()
			accountRepo.store.accounts[42] = &Account{
				ID: tc.id, Platform: PlatformOpenAI, Type: AccountTypeWeb,
				ParentAccountID: tc.parentID, Credentials: map[string]any{"email": "user@example.com"},
			}

			account, err := svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{AccountID: 42, ClientID: openai.ChatGPTWebOAuthClientID})

			require.Nil(t, account)
			require.Equal(t, "OPENAI_LOGIN_INVALID_ACCOUNT", infraerrors.Reason(err))
			require.Zero(t, loginClient.startCalls)
			require.Zero(t, accountRepo.store.updateCalls)
		})
	}
}

func TestOpenAILoginService_ReauthorizeWithEmailOTPUsesEmailOTPFlow(t *testing.T) {
	svc, client, fetcher, accountRepo, mailboxRepo := newOpenAILoginServiceForTest()
	account := &Account{
		ID:           200,
		Name:         "existing",
		Platform:     PlatformOpenAI,
		Type:         AccountTypeWeb,
		Status:       StatusActive,
		Schedulable:  true,
		ErrorMessage: "old error",
		Credentials: map[string]any{
			"login_method":       OpenAILoginMethodEmailOTP,
			"mail_provider_id":   int64(1),
			"mailbox_id":         int64(10),
			"email":              "user@example.com",
			"access_token":       "old-access",
			"custom_model_field": "keep-me",
			"session": map[string]any{
				"access_token":  "old-access",
				"cookie_header": "session=old",
			},
		},
		Extra: map[string]any{"existing": true},
	}
	accountRepo.store.accounts[account.ID] = cloneAccountForOpenAILoginTest(account)
	mailboxRepo.boundByAcct[account.ID] = mailboxRepo.mailboxes[10]
	client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "new-access", CookieHeader: "session=new", SavedAt: "2026-05-02T12:10:00Z"}
	fetcher.otp = &MailCodeOTPResult{Code: "112233", MessageID: "msg-3"}

	updated, err := svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{
		AccountID: account.ID,
		ClientID:  openai.ChatGPTWebOAuthClientID,
	})
	require.NoError(t, err)
	require.Equal(t, AccountTypeWeb, updated.Type)
	require.Equal(t, AccountTypeWeb, accountRepo.store.updated.Type)
	require.Equal(t, "new-access", updated.GetCredential("access_token"))
	require.Equal(t, openai.ChatGPTWebOAuthClientID, updated.GetCredential("client_id"))
	require.Equal(t, "keep-me", updated.GetCredential("custom_model_field"))
	require.Equal(t, "old error", updated.ErrorMessage)
	require.Equal(t, 1, client.startCalls)
	require.Equal(t, "user@example.com", client.lastEmail)
	require.Equal(t, 1, fetcher.calls)
	require.Equal(t, "user", fetcher.lastMailbox)
	require.Equal(t, 1, client.submitCalls)
	require.Equal(t, "112233", client.lastCode)
	require.Equal(t, 0, client.refreshCalls)
	require.NotNil(t, accountRepo.store.updated)
	require.True(t, accountRepo.store.updated.Extra[openAILoginExtraBackendEnabledKey].(bool))
	require.Equal(t, 0, mailboxRepo.bindCalls)
}

func TestOpenAILoginService_ReauthorizeWithEmailOTPPersistsPlanMetadata(t *testing.T) {
	svc, client, fetcher, accountRepo, mailboxRepo := newOpenAILoginServiceForTest()
	accessToken := openAILoginPlanAccessToken(t, "acc_reauth", "user_reauth", "org_reauth")
	withOpenAILoginPlanServer(t, svc, "pro", "2030-01-01T00:00:00Z", "acc_reauth", "user_reauth", "org_reauth")
	account := &Account{
		ID:          200,
		Name:        "existing",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"login_method":            OpenAILoginMethodEmailOTP,
			"mail_provider_id":        int64(1),
			"mailbox_id":              int64(10),
			"email":                   "user@example.com",
			"authorized_email":        "user@example.com",
			"plan_type":               "plus",
			"subscription_expires_at": "2029-01-01T00:00:00Z",
			"chatgpt_account_id":      "old-acc",
			"chatgpt_user_id":         "old-user",
			"organization_id":         "old-org",
			"custom_model_field":      "keep-me",
			"session":                 map[string]any{"cookie_header": "session=old", "plan_type": "plus"},
		},
	}
	accountRepo.store.accounts[account.ID] = cloneAccountForOpenAILoginTest(account)
	mailboxRepo.boundByAcct[account.ID] = mailboxRepo.mailboxes[10]
	client.submitCredential = &OpenAILoginSessionCredential{AccessToken: accessToken, CookieHeader: "session=new", SavedAt: "2026-05-02T12:10:00Z"}
	fetcher.otp = &MailCodeOTPResult{Code: "112233", MessageID: "msg-3"}

	updated, err := svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{ClientID: openai.ChatGPTWebOAuthClientID, AccountID: account.ID})

	require.NoError(t, err)
	require.Equal(t, "plus", updated.GetCredential("plan_type"))
	require.Equal(t, "pro", updated.GetCredential("chatgpt_plan_type"))
	require.Equal(t, "2030-01-01T00:00:00Z", updated.GetCredential("subscription_expires_at"))
	require.Equal(t, "acc_reauth", updated.GetCredential("chatgpt_account_id"))
	require.Equal(t, "user_reauth", updated.GetCredential("chatgpt_user_id"))
	require.Equal(t, "org_reauth", updated.GetCredential("organization_id"))
	require.Equal(t, "keep-me", updated.GetCredential("custom_model_field"))
	sessionRaw, ok := updated.Credentials["session"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "pro", sessionRaw["plan_type"])
	require.Equal(t, "2030-01-01T00:00:00Z", sessionRaw["subscription_expires_at"])
}

func TestOpenAILoginService_ReauthorizeWithEmailOTPAllowsManualOTPWithProvider(t *testing.T) {
	svc, client, fetcher, accountRepo, mailboxRepo := newOpenAILoginServiceForTest()
	account := &Account{
		ID:          200,
		Name:        "existing",
		Platform:    PlatformOpenAI,
		Type:        openAILoginAccountType,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"login_method":     OpenAILoginMethodEmailOTP,
			"mail_provider_id": int64(1),
			"mailbox_id":       int64(10),
			"email":            "user@example.com",
			"session":          map[string]any{"cookie_header": "session=old"},
		},
	}
	accountRepo.store.accounts[account.ID] = cloneAccountForOpenAILoginTest(account)
	mailboxRepo.boundByAcct[account.ID] = mailboxRepo.mailboxes[10]
	client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "new-access", CookieHeader: "session=new", SavedAt: "2026-05-02T12:10:00Z"}
	fetcher.block = true
	fetcher.waitStarted = make(chan struct{}, 1)
	eventCh := make(chan OpenAILoginFlowLogEvent, 10)
	ctx := WithOpenAILoginFlowLogger(context.Background(), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) {
		eventCh <- event
	}))

	updatedCh := make(chan *Account, 1)
	errCh := make(chan error, 1)
	go func() {
		updated, err := svc.ReauthorizeWithEmailOTP(ctx, OpenAILoginReauthorizeInput{ClientID: openai.ChatGPTWebOAuthClientID, AccountID: account.ID})
		if err != nil {
			errCh <- err
			return
		}
		updatedCh <- updated
	}()

	select {
	case <-fetcher.waitStarted:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for fetcher")
	}
	var sessionID string
	deadline := time.After(time.Second)
	for sessionID == "" {
		select {
		case event := <-eventCh:
			if event.Phase == "otp_required" && event.Metadata["mailbox"] == "user" {
				sessionID = event.Metadata["session_id"]
			}
		case <-deadline:
			t.Fatal("timed out waiting for manual OTP event")
		}
	}
	require.NoError(t, svc.SubmitManualOTP(sessionID, "445566"))

	select {
	case updated := <-updatedCh:
		require.NotNil(t, updated)
	case err := <-errCh:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for reauthorization")
	}
	require.Equal(t, "445566", client.lastCode)
}

func TestOpenAILoginService_ReauthorizeWithEmailOTPUsesOAuthProxyOnlyForLoginFlow(t *testing.T) {
	svc, client, fetcher, accountRepo, mailboxRepo := newOpenAILoginServiceForTest()
	accountProxyID := int64(7)
	oauthProxyID := int64(8)
	svc.proxyRepo = &fakeOpenAILoginProxyRepo{proxies: map[int64]*Proxy{
		7: {ID: 7, Protocol: "http", Host: "127.0.0.1", Port: 8080},
		8: {ID: 8, Protocol: "http", Host: "127.0.0.2", Port: 8081},
	}}
	account := &Account{
		ID:          200,
		Name:        "existing",
		Platform:    PlatformOpenAI,
		Type:        openAILoginAccountType,
		Status:      StatusActive,
		Schedulable: true,
		ProxyID:     &accountProxyID,
		Credentials: map[string]any{
			"login_method":     OpenAILoginMethodEmailOTP,
			"mail_provider_id": int64(1),
			"mailbox_id":       int64(10),
			"email":            "user@example.com",
			"access_token":     "old-access",
			"session":          map[string]any{"cookie_header": "session=old"},
		},
		Extra: map[string]any{"existing": true},
	}
	accountRepo.store.accounts[account.ID] = cloneAccountForOpenAILoginTest(account)
	mailboxRepo.boundByAcct[account.ID] = mailboxRepo.mailboxes[10]
	client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "new-access", CookieHeader: "session=new", SavedAt: "2026-05-02T12:10:00Z"}
	fetcher.otp = &MailCodeOTPResult{Code: "112233", MessageID: "msg-3"}

	updated, err := svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{ClientID: openai.ChatGPTWebOAuthClientID, AccountID: account.ID, OAuthProxyID: &oauthProxyID})

	require.NoError(t, err)
	require.NotNil(t, updated)
	require.NotNil(t, updated.ProxyID)
	require.Equal(t, accountProxyID, *updated.ProxyID)
	require.Equal(t, "http://127.0.0.2:8081", client.lastStartProxyURL)
	require.Equal(t, "http://127.0.0.2:8081", client.lastSubmitProxyURL)
	require.NotNil(t, accountRepo.store.updated.ProxyID)
	require.Equal(t, accountProxyID, *accountRepo.store.updated.ProxyID)
}

func TestOpenAILoginService_RefreshUpdatesAccountWithoutBindingMailbox(t *testing.T) {
	svc, client, _, accountRepo, mailboxRepo := newOpenAILoginServiceForTest()
	account := &Account{
		ID:       200,
		Name:     "existing",
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"login_method":     OpenAILoginMethodEmailOTP,
			"mail_provider_id": int64(1),
			"mailbox_id":       int64(10),
			"email":            "user@example.com",
			"access_token":     "old-access",
			"session":          map[string]any{"cookie_header": "session=old"},
		},
	}
	accountRepo.store.accounts[account.ID] = cloneAccountForOpenAILoginTest(account)
	mailboxRepo.bindErr = ErrMailCodeAccountAlreadyBound
	client.refreshCredential = &OpenAILoginSessionCredential{AccessToken: "new-access", CookieHeader: "session=new", SavedAt: "2026-05-02T12:10:00Z"}

	updated, err := svc.Refresh(context.Background(), OpenAILoginRefreshInput{AccountID: account.ID})
	require.NoError(t, err)
	require.NotNil(t, updated)
	require.Equal(t, AccountTypeWeb, updated.Type)
	require.Equal(t, AccountTypeWeb, accountRepo.store.updated.Type)
	require.Equal(t, "new-access", updated.GetCredential("access_token"))
	require.Equal(t, 1, client.refreshCalls)
	require.Equal(t, 0, mailboxRepo.bindCalls)
	require.NotNil(t, accountRepo.store.updated)
}

func TestOpenAILoginService_RefreshUpdatesPlanMetadataAndPreservesExistingFields(t *testing.T) {
	svc, client, _, accountRepo, mailboxRepo := newOpenAILoginServiceForTest()
	accessToken := openAILoginPlanAccessToken(t, "acc_team", "user_team", "org_team")
	withOpenAILoginPlanServer(t, svc, "team", "2030-01-01T00:00:00Z", "acc_team", "user_team", "org_team")
	account := &Account{
		ID:       200,
		Name:     "existing",
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"login_method":            OpenAILoginMethodEmailOTP,
			"mail_provider_id":        int64(1),
			"mailbox_id":              int64(10),
			"email":                   "user@example.com",
			"access_token":            "old-access",
			"plan_type":               "plus",
			"subscription_expires_at": "2029-01-01T00:00:00Z",
			"custom_model_field":      "keep-me",
			"password":                "old-password",
			"session": map[string]any{
				"access_token":  "old-access",
				"cookie_header": "session=old",
				"password":      "old-password",
				"plan_type":     "plus",
			},
		},
	}
	accountRepo.store.accounts[account.ID] = cloneAccountForOpenAILoginTest(account)
	mailboxRepo.bindErr = ErrMailCodeAccountAlreadyBound
	client.refreshCredential = &OpenAILoginSessionCredential{AccessToken: accessToken, CookieHeader: "session=new", SavedAt: "2026-05-02T12:10:00Z"}

	updated, err := svc.Refresh(context.Background(), OpenAILoginRefreshInput{AccountID: account.ID})

	require.NoError(t, err)
	require.Equal(t, "plus", updated.GetCredential("plan_type"))
	require.Equal(t, "team", updated.GetCredential("chatgpt_plan_type"))
	require.Equal(t, "2030-01-01T00:00:00Z", updated.GetCredential("subscription_expires_at"))
	require.Equal(t, "acc_team", updated.GetCredential("chatgpt_account_id"))
	require.Equal(t, "user_team", updated.GetCredential("chatgpt_user_id"))
	require.Equal(t, "org_team", updated.GetCredential("organization_id"))
	require.Equal(t, "keep-me", updated.GetCredential("custom_model_field"))
	require.Equal(t, "old-password", updated.GetCredential("password"))
	require.Equal(t, "user@example.com", updated.GetCredential("email"))
	require.Equal(t, "1", updated.GetCredential("mail_provider_id"))
	require.Equal(t, "10", updated.GetCredential("mailbox_id"))
	sessionRaw, ok := updated.Credentials["session"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "session=new", sessionRaw["cookie_header"])
	require.Equal(t, "old-password", sessionRaw["password"])
	require.Equal(t, "team", sessionRaw["plan_type"])
	require.Equal(t, "2030-01-01T00:00:00Z", sessionRaw["subscription_expires_at"])
	require.Equal(t, 1, client.refreshCalls)
	require.Equal(t, 0, mailboxRepo.bindCalls)
}

func TestOpenAILoginService_RefreshPreservesExistingMetadataWithoutPrivacyFactory(t *testing.T) {
	svc, client, _, accountRepo, mailboxRepo := newOpenAILoginServiceForTest()
	svc.privacyClientFactory = nil
	account := &Account{
		ID:       200,
		Name:     "existing",
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"login_method":            OpenAILoginMethodEmailOTP,
			"mail_provider_id":        int64(1),
			"mailbox_id":              int64(10),
			"email":                   "user@example.com",
			"access_token":            "old-access",
			"plan_type":               "plus",
			"subscription_expires_at": "2030-01-01T00:00:00Z",
			"session": map[string]any{
				"access_token":            "old-access",
				"cookie_header":           "session=old",
				"plan_type":               "plus",
				"subscription_expires_at": "2030-01-01T00:00:00Z",
				"chatgpt_account_id":      "acc_old",
				"chatgpt_user_id":         "user_old",
				"organization_id":         "org_old",
			},
		},
	}
	accountRepo.store.accounts[account.ID] = cloneAccountForOpenAILoginTest(account)
	mailboxRepo.bindErr = ErrMailCodeAccountAlreadyBound
	client.refreshCredential = &OpenAILoginSessionCredential{AccessToken: "new-access", CookieHeader: "session=new", SavedAt: "2026-05-02T12:10:00Z"}

	updated, err := svc.Refresh(context.Background(), OpenAILoginRefreshInput{AccountID: account.ID})

	require.NoError(t, err)
	require.Equal(t, "plus", updated.GetCredential("plan_type"))
	require.Equal(t, "plus", updated.GetCredential("chatgpt_plan_type"))
	require.Equal(t, "2030-01-01T00:00:00Z", updated.GetCredential("subscription_expires_at"))
	require.Equal(t, "acc_old", updated.GetCredential("chatgpt_account_id"))
	require.Equal(t, "user_old", updated.GetCredential("chatgpt_user_id"))
	require.Equal(t, "org_old", updated.GetCredential("organization_id"))
	sessionRaw, ok := updated.Credentials["session"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "session=new", sessionRaw["cookie_header"])
	require.Equal(t, "plus", sessionRaw["plan_type"])
	require.Equal(t, "2030-01-01T00:00:00Z", sessionRaw["subscription_expires_at"])
	require.Equal(t, "acc_old", sessionRaw["chatgpt_account_id"])
	require.Equal(t, "user_old", sessionRaw["chatgpt_user_id"])
	require.Equal(t, "org_old", sessionRaw["organization_id"])
	require.Equal(t, 1, client.refreshCalls)
	require.Equal(t, 0, mailboxRepo.bindCalls)
}

func TestOpenAILoginService_RefreshAllowsMailboxReferencedByAnotherAccount(t *testing.T) {
	svc, client, _, accountRepo, mailboxRepo := newOpenAILoginServiceForTest()
	account := &Account{
		ID:       200,
		Name:     "existing",
		Platform: PlatformOpenAI,
		Type:     openAILoginAccountType,
		Credentials: map[string]any{
			"login_method":     OpenAILoginMethodEmailOTP,
			"mail_provider_id": int64(1),
			"mailbox_id":       int64(10),
			"email":            "user@example.com",
			"access_token":     "old-access",
			"session":          map[string]any{"cookie_header": "session=old"},
		},
	}
	accountRepo.store.accounts[account.ID] = cloneAccountForOpenAILoginTest(account)
	otherAccountID := int64(999)
	mailboxRepo.mailboxes[10].BoundAccountID = &otherAccountID

	updated, err := svc.Refresh(context.Background(), OpenAILoginRefreshInput{AccountID: account.ID})
	require.NoError(t, err)
	require.NotNil(t, updated)
	require.Equal(t, 1, client.refreshCalls)
	require.NotNil(t, accountRepo.store.updated)
	require.Equal(t, 0, mailboxRepo.bindCalls)
}

func TestOpenAITokenProvider_OpenAILoginDoesNotTriggerOAuthRefresh(t *testing.T) {
	cache := &openAILoginTokenCacheStub{}
	account := &Account{
		ID:       301,
		Platform: PlatformOpenAI,
		Type:     openAILoginAccountType,
		Credentials: map[string]any{
			"access_token": "login-token",
			"expires_at":   time.Now().Add(time.Minute).Format(time.RFC3339),
			"session": map[string]any{
				"cookie_header": "session=secret",
			},
		},
	}
	repo := newFakeOpenAILoginAccountRepo()
	repo.store.accounts[account.ID] = cloneAccountForOpenAILoginTest(account)
	provider := NewOpenAITokenProvider(repo, cache, nil)
	token, err := provider.GetAccessToken(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, "login-token", token)
	require.Equal(t, int32(1), cache.getCalled)
	require.Equal(t, int32(0), cache.lockCalled)
	require.Equal(t, int32(1), cache.setCalled)
}

func TestOpenAIWebAccessTokenFromAccountRequiresRelogin(t *testing.T) {
	account := &Account{
		ID:          302,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Credentials: map[string]any{"session": map[string]any{"cookie_header": "session=secret"}},
	}
	token, err := OpenAIWebAccessTokenFromAccount(account)
	require.Empty(t, token)
	require.ErrorContains(t, err, "OPENAI_LOGIN_REAUTH_REQUIRED")
}

func TestOpenAIWebRefreshTokenFromAccountReadsTopLevelAndSession(t *testing.T) {
	account := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"session": map[string]any{
				"refresh_token": "refresh-session",
				"client_id":     "client-session",
			},
		},
	}
	require.Equal(t, "refresh-session", OpenAIWebRefreshTokenFromAccount(account))
	require.Equal(t, "client-session", OpenAIWebClientIDFromAccount(account))

	account.Credentials["refresh_token"] = "refresh-top"
	account.Credentials["client_id"] = "client-top"
	require.Equal(t, "refresh-top", OpenAIWebRefreshTokenFromAccount(account))
	require.Equal(t, "client-top", OpenAIWebClientIDFromAccount(account))
}

func TestOpenAIWebRefreshTokenDoesNotMixClientAndSession(t *testing.T) {
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
		"client_id": openai.WebOAuthClientID,
		"session":   map[string]any{"refresh_token": "synthetic-excel-rt", "client_id": openai.ExcelWebOAuthClientID},
	}}
	credential, err := OpenAIWebSessionCredentialFromAccount(account)
	require.NoError(t, err)
	require.Equal(t, openai.WebOAuthClientID, credential.ClientID)
	require.Empty(t, credential.RefreshToken)
	require.Empty(t, OpenAIWebRefreshTokenFromAccount(account))

	delete(account.Credentials, "client_id")
	account.Credentials["refresh_token"] = "synthetic-root-rt"
	require.Equal(t, "synthetic-root-rt", OpenAIWebRefreshTokenFromAccount(account))
	require.Equal(t, openai.WebOAuthClientID, OpenAIWebClientIDFromAccount(account))

	delete(account.Credentials["session"].(map[string]any), "refresh_token")
	require.Equal(t, openai.ExcelWebOAuthClientID, OpenAIWebClientIDFromAccount(account))

	account.Credentials["session"] = map[string]any{"expires_at": []string{"legacy-invalid"}}
	require.Equal(t, "synthetic-root-rt", OpenAIWebRefreshTokenFromAccount(account))
	require.Equal(t, openai.WebOAuthClientID, OpenAIWebClientIDFromAccount(account))
}

func TestOpenAIWebClientIDFromAccountDefaultsToPlatformOAuthClient(t *testing.T) {
	account := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"refresh_token": "refresh-top",
		},
	}
	require.Equal(t, openai.WebOAuthClientID, OpenAIWebClientIDFromAccount(account))
}

func TestOpenAIWebRefreshTokenFromAccountReadsNestedSessionMetadata(t *testing.T) {
	account := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"session": map[string]any{
				"refresh_token": "refresh-session",
				"client_id":     "client-session",
				"expires_at":    "2026-05-02T12:00:00Z",
			},
		},
	}
	require.Equal(t, "refresh-session", OpenAIWebRefreshTokenFromAccount(account))
	require.Equal(t, "client-session", OpenAIWebClientIDFromAccount(account))
	require.Equal(t, "2026-05-02T12:00:00Z", OpenAIWebExpiresAtFromAccount(account))
}

func openAILoginMailboxCredentialsForTest(providerType string) map[string]any {
	if providerType == MailCodeProviderTypeOutlook {
		return map[string]any{"client_id": "mail-client", "refresh_token": "mail-refresh-secret"}
	}
	return map[string]any{"username": "mail-user", "password": "mail-password-secret"}
}

func TestOpenAILoginMailBindingCredentialProvidersValidateImportedMailbox(t *testing.T) {
	for _, providerType := range []string{MailCodeProviderTypeOutlook, MailCodeProviderTypeIMAP} {
		for _, resolver := range []string{"login", "oauth"} {
			for _, tc := range []struct {
				name             string
				allowedAccountID int64
				modify           func(*MailCodeProvider, *MailCodeMailbox)
				reason           string
			}{
				{name: "unbound"},
				{name: "reauthorize unbound", allowedAccountID: 42},
				{name: "reauthorize own binding", allowedAccountID: 42, modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { id := int64(42); mailbox.BoundAccountID = &id }},
				{name: "create bound", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { id := int64(42); mailbox.BoundAccountID = &id }, reason: "OPENAI_LOGIN_MAILBOX_ALREADY_BOUND"},
				{name: "reauthorize other binding", allowedAccountID: 42, modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { id := int64(99); mailbox.BoundAccountID = &id }, reason: "OPENAI_LOGIN_MAILBOX_ALREADY_BOUND"},
				{name: "missing credentials", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { mailbox.Credentials = nil }, reason: "MAIL_CODE_CREDENTIALS_REQUIRED"},
				{name: "partial credentials", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) {
					mailbox.Credentials = map[string]any{"client_id": "mail-client", "username": "mail-user"}
				}, reason: "MAIL_CODE_CREDENTIALS_REQUIRED"},
				{name: "disabled provider", modify: func(provider *MailCodeProvider, _ *MailCodeMailbox) { provider.Enabled = false }, reason: "OPENAI_LOGIN_MAIL_PROVIDER_DISABLED"},
				{name: "disabled mailbox", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { mailbox.Status = MailCodeMailboxStatusDisabled }, reason: "OPENAI_LOGIN_MAILBOX_DISABLED"},
				{name: "unset mailbox status", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { mailbox.Status = "" }, reason: "OPENAI_LOGIN_MAILBOX_DISABLED"},
				{name: "other provider", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { mailbox.ProviderID = 2 }, reason: "OPENAI_LOGIN_MAILBOX_NOT_FOUND"},
				{name: "same local part other domain", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { mailbox.Email = "user+tag@other.example" }, reason: "OPENAI_LOGIN_MAILBOX_EMAIL_MISMATCH"},
				{name: "different plus tag", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { mailbox.Email = "user@example.com" }, reason: "OPENAI_LOGIN_MAILBOX_EMAIL_MISMATCH"},
			} {
				t.Run(providerType+"/"+resolver+"/"+tc.name, func(t *testing.T) {
					provider := &MailCodeProvider{ID: 1, Type: providerType, Enabled: true}
					mailbox := &MailCodeMailbox{ID: 10, ProviderID: 1, Email: "User+Tag@Example.COM", Mailbox: "user", Status: MailCodeMailboxStatusActive, Credentials: openAILoginMailboxCredentialsForTest(providerType)}
					if tc.modify != nil {
						tc.modify(provider, mailbox)
					}
					providerRepo := &fakeMailProviderRepo{providers: map[int64]*MailCodeProvider{1: provider}}
					mailboxRepo := &fakeMailboxRepo{mailboxes: map[int64]*MailCodeMailbox{10: mailbox}}
					resolve := (&OpenAILoginService{providerRepo: providerRepo, mailboxRepo: mailboxRepo}).resolveOpenAILoginMailbox
					if resolver == "oauth" {
						resolve = (&OpenAILoginToOAuthService{providerRepo: providerRepo, mailboxRepo: mailboxRepo}).resolveOpenAILoginToOAuthEmailOTPMailbox
					}
					resolvedProvider, resolvedMailbox, err := resolve(context.Background(), 1, 10, " user+tag@example.com ", tc.allowedAccountID)
					if tc.reason != "" {
						require.Error(t, err)
						require.Equal(t, tc.reason, infraerrors.Reason(err))
						require.Nil(t, resolvedProvider)
						require.Nil(t, resolvedMailbox)
						if tc.reason == "MAIL_CODE_CREDENTIALS_REQUIRED" {
							require.True(t, IsTerminalMailCodeError(err))
						}
					} else {
						require.NoError(t, err)
						require.Equal(t, provider, resolvedProvider)
						require.Equal(t, "user+tag@example.com", resolvedMailbox.Mailbox)
					}
					require.Zero(t, mailboxRepo.createCalls)
				})
			}
		}
	}
}

func TestOpenAILoginMailBindingCredentialProvidersUseProviderAndFullEmail(t *testing.T) {
	for _, providerType := range []string{MailCodeProviderTypeOutlook, MailCodeProviderTypeIMAP} {
		for _, resolver := range []string{"login", "oauth"} {
			t.Run(providerType+"/"+resolver, func(t *testing.T) {
				providerRepo := &fakeMailProviderRepo{providers: map[int64]*MailCodeProvider{1: {ID: 1, Type: providerType, Enabled: true}}}
				mailboxRepo := &fakeMailboxRepo{mailboxes: map[int64]*MailCodeMailbox{}}
				for i, email := range []string{"user@example.com", "user@other.example", "user+tag@example.com", "user+other@example.com"} {
					id := int64(i + 10)
					mailboxRepo.mailboxes[id] = &MailCodeMailbox{ID: id, ProviderID: 1, Email: email, Mailbox: "user", Status: MailCodeMailboxStatusActive, Credentials: openAILoginMailboxCredentialsForTest(providerType)}
				}
				mailboxRepo.mailboxes[20] = &MailCodeMailbox{ID: 20, ProviderID: 2, Email: "user+tag@example.com", Status: MailCodeMailboxStatusActive, Credentials: openAILoginMailboxCredentialsForTest(providerType)}
				resolve := (&OpenAILoginService{providerRepo: providerRepo, mailboxRepo: mailboxRepo}).resolveOpenAILoginMailbox
				if resolver == "oauth" {
					resolve = (&OpenAILoginToOAuthService{providerRepo: providerRepo, mailboxRepo: mailboxRepo}).resolveOpenAILoginToOAuthEmailOTPMailbox
				}
				for i, email := range []string{"user@example.com", "user@other.example", "user+tag@example.com", "user+other@example.com"} {
					_, mailbox, err := resolve(context.Background(), 1, 0, " "+strings.ToUpper(email)+" ", 0)
					require.NoError(t, err)
					require.Equal(t, int64(i+10), mailbox.ID)
					require.Equal(t, email, mailbox.Mailbox)
					require.Equal(t, int64(1), mailboxRepo.lastLookupProviderID)
					require.Equal(t, email, mailboxRepo.lastLookupEmail)
				}
				_, _, err := resolve(context.Background(), 1, 0, "user@missing.example", 0)
				require.Equal(t, "OPENAI_LOGIN_MAILBOX_NOT_FOUND", infraerrors.Reason(err))
				require.Equal(t, 5, mailboxRepo.getByEmailCalls)
				require.Zero(t, mailboxRepo.getByMailboxCalls)
				require.Zero(t, mailboxRepo.createCalls)
			})
		}
	}
}

func TestOpenAILoginMailBindingCredentialProvidersRejectWrongProviderRecord(t *testing.T) {
	for _, providerType := range []string{MailCodeProviderTypeOutlook, MailCodeProviderTypeIMAP} {
		err := validateResolvedOpenAILoginMailbox(&MailCodeProvider{ID: 1, Type: providerType}, &MailCodeMailbox{ProviderID: 2, Email: "user@example.com", Status: MailCodeMailboxStatusActive, Credentials: openAILoginMailboxCredentialsForTest(providerType)}, "user@example.com", 0)
		require.Equal(t, "OPENAI_LOGIN_MAILBOX_PROVIDER_MISMATCH", infraerrors.Reason(err))
	}
}

func TestOpenAILoginService_CredentialMailboxesKeepSecretsInMailbox(t *testing.T) {
	for _, providerType := range []string{MailCodeProviderTypeOutlook, MailCodeProviderTypeIMAP} {
		t.Run(providerType, func(t *testing.T) {
			svc, client, fetcher, _, mailboxRepo := newOpenAILoginServiceForTest()
			svc.providerRepo.(*fakeMailProviderRepo).providers[1].Type = providerType
			mailboxRepo.mailboxes[10].Email = "user+tag@example.com"
			mailboxRepo.mailboxes[10].Credentials = openAILoginMailboxCredentialsForTest(providerType)
			client.submitCredential = &OpenAILoginSessionCredential{AccessToken: "openai-access", RefreshToken: "openai-refresh", Password: "openai-password", CookieHeader: "session=openai"}
			account, err := svc.CreateWithEmailOTP(context.Background(), OpenAILoginCreateInput{Email: "user+tag@example.com", MailProviderID: 1, Name: "credential mailbox", ClientID: openai.ChatGPTWebOAuthClientID})
			require.NoError(t, err)
			require.Equal(t, "user+tag@example.com", fetcher.lastMailbox)
			require.Equal(t, "user+tag@example.com", account.GetCredential("email"))
			require.Equal(t, int64(1), account.GetCredentialAsInt64("mail_provider_id"))
			require.Equal(t, int64(10), account.GetCredentialAsInt64("mailbox_id"))
			require.Equal(t, "openai-access", account.GetCredential("access_token"))
			require.Equal(t, "openai-refresh", account.GetCredential("refresh_token"))
			require.Equal(t, "openai-password", account.GetCredential("password"))
			serialized, err := json.Marshal(account.Credentials)
			require.NoError(t, err)
			for _, value := range mailboxRepo.mailboxes[10].Credentials {
				require.NotContains(t, string(serialized), value)
			}
			require.NotContains(t, account.Credentials, "credentials")
			require.Zero(t, mailboxRepo.createCalls)
		})
	}
}

func TestOpenAILoginToOAuthService_CreateOAuthFromCredentialMailbox(t *testing.T) {
	for _, providerType := range []string{MailCodeProviderTypeOutlook, MailCodeProviderTypeIMAP} {
		t.Run(providerType, func(t *testing.T) {
			svc, _, _, authClient, _, mailboxRepo := newOpenAILoginToOAuthEmailOTPServiceForTest()
			defer svc.oauthService.Stop()
			svc.providerRepo.(*fakeMailProviderRepo).providers[1].Type = providerType
			mailboxRepo.mailboxes[10].Email = "user+tag@example.com"
			mailboxRepo.mailboxes[10].Credentials = openAILoginMailboxCredentialsForTest(providerType)
			account, err := svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{Email: "user+tag@example.com", MailProviderID: 1, Name: "credential mailbox"})
			require.NoError(t, err)
			require.Equal(t, "user+tag@example.com", authClient.last.Mailbox)
			require.Equal(t, "user+tag@example.com", authClient.last.Email)
			require.Equal(t, "at", account.GetCredential("access_token"))
			require.Equal(t, "rt", account.GetCredential("refresh_token"))
			recoveryInput, ok := openAIOAuthRecoveryInputFromAccount(account)
			require.True(t, ok)
			require.Equal(t, int64(1), recoveryInput.MailProviderID)
			require.Equal(t, "user+tag@example.com", recoveryInput.Email)
			serialized, err := json.Marshal(account.Credentials)
			require.NoError(t, err)
			for _, value := range mailboxRepo.mailboxes[10].Credentials {
				require.NotContains(t, string(serialized), value)
			}
			require.Zero(t, mailboxRepo.createCalls)
		})
	}
}

func TestOpenAILoginService_ReauthorizeCredentialMailboxBinding(t *testing.T) {
	for _, providerType := range []string{MailCodeProviderTypeOutlook, MailCodeProviderTypeIMAP} {
		for _, boundAccountID := range []int64{0, 42, 99} {
			t.Run(fmt.Sprintf("%s/binding_%d", providerType, boundAccountID), func(t *testing.T) {
				svc, client, fetcher, accountRepo, mailboxRepo := newOpenAILoginServiceForTest()
				svc.providerRepo.(*fakeMailProviderRepo).providers[1].Type = providerType
				mailboxRepo.mailboxes[10].Email = "user+tag@example.com"
				mailboxRepo.mailboxes[10].Credentials = openAILoginMailboxCredentialsForTest(providerType)
				if boundAccountID > 0 {
					id := boundAccountID
					mailboxRepo.mailboxes[10].BoundAccountID = &id
				}
				accountRepo.store.accounts[42] = &Account{ID: 42, Name: "existing login", Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
					"email": "user+tag@example.com", "login_method": OpenAILoginMethodEmailOTP, "mail_provider_id": int64(1), "mailbox_id": int64(10), "access_token": "old-openai-access", "session": map[string]any{"cookie_header": "session=old"},
				}}
				account, err := svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{AccountID: 42, ClientID: openai.ChatGPTWebOAuthClientID})
				if boundAccountID == 99 {
					require.Equal(t, "OPENAI_LOGIN_MAILBOX_ALREADY_BOUND", infraerrors.Reason(err))
					require.Nil(t, account)
					require.Zero(t, client.startCalls)
					require.Zero(t, fetcher.Calls())
					return
				}
				require.NoError(t, err)
				require.Equal(t, "user+tag@example.com", fetcher.lastMailbox)
				require.Equal(t, "user+tag@example.com", account.GetCredential("email"))
				require.Equal(t, 1, client.startCalls)
				require.Zero(t, mailboxRepo.createCalls)
			})
		}
	}
}

func TestOpenAILoginToOAuthService_ConvertCredentialMailboxValidation(t *testing.T) {
	for _, providerType := range []string{MailCodeProviderTypeOutlook, MailCodeProviderTypeIMAP} {
		for _, tc := range []struct {
			name   string
			modify func(*MailCodeProvider, *MailCodeMailbox)
			reason string
		}{
			{name: "unbound"},
			{name: "own binding", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { id := int64(42); mailbox.BoundAccountID = &id }},
			{name: "other binding", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { id := int64(99); mailbox.BoundAccountID = &id }, reason: OpenAILoginToOAuthOTPMailboxRequiredReason},
			{name: "other provider", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { mailbox.ProviderID = 2 }, reason: OpenAILoginToOAuthOTPMailboxRequiredReason},
			{name: "disabled provider", modify: func(provider *MailCodeProvider, _ *MailCodeMailbox) { provider.Enabled = false }, reason: OpenAILoginToOAuthOTPMailboxRequiredReason},
			{name: "disabled mailbox", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { mailbox.Status = MailCodeMailboxStatusDisabled }, reason: "OPENAI_LOGIN_MAILBOX_DISABLED"},
			{name: "missing credentials", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { mailbox.Credentials = nil }, reason: "MAIL_CODE_CREDENTIALS_REQUIRED"},
			{name: "different domain", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { mailbox.Email = "user+tag@other.example" }, reason: "OPENAI_LOGIN_MAILBOX_EMAIL_MISMATCH"},
			{name: "different tag", modify: func(_ *MailCodeProvider, mailbox *MailCodeMailbox) { mailbox.Email = "user@example.com" }, reason: "OPENAI_LOGIN_MAILBOX_EMAIL_MISMATCH"},
		} {
			t.Run(providerType+"/"+tc.name, func(t *testing.T) {
				svc, _, _, authClient, accountRepo, mailboxRepo := newOpenAILoginToOAuthEmailOTPServiceForTest()
				defer svc.oauthService.Stop()
				provider := svc.providerRepo.(*fakeMailProviderRepo).providers[1]
				provider.Type = providerType
				mailbox := mailboxRepo.mailboxes[10]
				mailbox.Email = "user+tag@example.com"
				mailbox.Credentials = openAILoginMailboxCredentialsForTest(providerType)
				if tc.modify != nil {
					tc.modify(provider, mailbox)
				}
				accountRepo.store.accounts[42] = &Account{ID: 42, Name: "existing login", Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{
					"email": "user+tag@example.com", "login_method": OpenAILoginMethodEmailOTP, "mail_provider_id": int64(1), "mailbox_id": int64(10), "access_token": "old-openai-access", "session": map[string]any{"cookie_header": "session=old"},
				}}
				account, err := svc.Convert(context.Background(), OpenAILoginToOAuthInput{AccountID: 42})
				if tc.reason != "" {
					require.Equal(t, tc.reason, infraerrors.Reason(err))
					require.Nil(t, account)
					require.Zero(t, authClient.calls)
					return
				}
				require.NoError(t, err)
				require.Equal(t, "user+tag@example.com", authClient.last.Mailbox)
				require.Equal(t, "user+tag@example.com", authClient.last.Email)
				require.Equal(t, "at", account.GetCredential("access_token"))
				require.Equal(t, "rt", account.GetCredential("refresh_token"))
				recoveryInput, ok := openAIOAuthRecoveryInputFromAccount(account)
				require.True(t, ok)
				require.Equal(t, int64(1), recoveryInput.MailProviderID)
				require.Equal(t, "user+tag@example.com", recoveryInput.Email)
				serialized, err := json.Marshal(account.Credentials)
				require.NoError(t, err)
				for _, value := range mailbox.Credentials {
					require.NotContains(t, string(serialized), value)
				}
			})
		}
	}
}

func TestOpenAILoginService_CredentialMailboxTerminalErrorStopsWithoutResend(t *testing.T) {
	for _, providerType := range []string{MailCodeProviderTypeOutlook, MailCodeProviderTypeIMAP} {
		for _, reason := range []string{"MAIL_CODE_CREDENTIALS_REQUIRED", "MAIL_CODE_AUTHENTICATION_FAILED"} {
			t.Run(providerType+"/"+reason, func(t *testing.T) {
				svc, client, fetcher, _, mailboxRepo := newOpenAILoginServiceForTest()
				svc.providerRepo.(*fakeMailProviderRepo).providers[1].Type = providerType
				mailboxRepo.mailboxes[10].Credentials = openAILoginMailboxCredentialsForTest(providerType)
				svc.manualOTPDelay = time.Hour
				svc.otpWaitTimeout = time.Hour
				fetcher.err = fmt.Errorf("mail fetch: %w", NewTerminalMailCodeError(reason, "mailbox authentication requires attention"))
				start, err := svc.Start(context.Background(), OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, Email: "user@example.com", MailProviderID: 1, MailboxID: 10})
				require.NoError(t, err)
				ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
				defer cancel()
				account, err := svc.Complete(ctx, OpenAILoginCompleteInput{ClientID: openai.ChatGPTWebOAuthClientID, LoginSessionID: start.LoginSessionID})
				require.Nil(t, account)
				require.Equal(t, reason, infraerrors.Reason(err))
				require.True(t, IsTerminalMailCodeError(err))
				require.NoError(t, ctx.Err())
				require.Equal(t, 1, fetcher.Calls())
				require.Zero(t, client.resendCalls)
				require.Zero(t, client.submitCalls)
			})
		}
	}
}

func TestOpenAILoginToOAuthService_TerminalEmailOTPErrorStopsWithoutResend(t *testing.T) {
	for _, providerType := range []string{MailCodeProviderTypeOutlook, MailCodeProviderTypeIMAP} {
		fetcher := &fakeMailCodeFetcher{err: fmt.Errorf("mail fetch: %w", NewTerminalMailCodeError("MAIL_CODE_AUTHENTICATION_FAILED", "mailbox authentication requires attention"))}
		client := &fakeOpenAILoginClient{}
		svc := &OpenAILoginToOAuthService{fetcher: fetcher, loginClient: client, otpWaitTimeout: time.Second}
		otp, err := svc.waitOpenAILoginToOAuthEmailOTPWithRetry(context.Background(), "test", &MailCodeProvider{ID: 1, Type: providerType}, &MailCodeMailbox{Mailbox: "user+tag@example.com"}, time.Now(), &OpenAILoginChallenge{}, "")
		require.Nil(t, otp)
		require.Equal(t, "MAIL_CODE_AUTHENTICATION_FAILED", infraerrors.Reason(err))
		require.True(t, IsTerminalMailCodeError(err))
		require.Equal(t, 1, fetcher.Calls())
		require.Zero(t, client.resendCalls)
	}
}

func TestOpenAILoginToOAuthService_RecoveryFindsCredentialMailboxByFullEmail(t *testing.T) {
	for _, providerType := range []string{MailCodeProviderTypeOutlook, MailCodeProviderTypeIMAP} {
		for _, imported := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/imported_%t", providerType, imported), func(t *testing.T) {
				svc, _, _, authClient, accountRepo, mailboxRepo := newOpenAILoginToOAuthEmailOTPServiceForTest()
				defer svc.oauthService.Stop()
				svc.providerRepo.(*fakeMailProviderRepo).providers[1].Type = providerType
				account := &Account{ID: 42, Name: "existing oauth", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{
					"email": "User+Tag@Example.COM", "mail_provider_id": int64(1), "mailbox_id": int64(99), "access_token": "old-openai-access", "refresh_token": "old-openai-refresh",
				}}
				accountRepo.store.accounts[42] = account
				boundAccountID := int64(42)
				mailboxRepo.mailboxes[10] = &MailCodeMailbox{ID: 10, ProviderID: 1, Email: "user+tag@other.example", Mailbox: "user+tag", Status: MailCodeMailboxStatusActive, Credentials: openAILoginMailboxCredentialsForTest(providerType)}
				mailboxRepo.mailboxes[20] = &MailCodeMailbox{ID: 20, ProviderID: 2, Email: "user+tag@example.com", Mailbox: "user+tag", Status: MailCodeMailboxStatusActive, Credentials: openAILoginMailboxCredentialsForTest(providerType)}
				if imported {
					mailboxRepo.mailboxes[12] = &MailCodeMailbox{ID: 12, ProviderID: 1, Email: "user+tag@example.com", Mailbox: "user+tag", Status: MailCodeMailboxStatusActive, BoundAccountID: &boundAccountID, Credentials: openAILoginMailboxCredentialsForTest(providerType)}
				}
				input, ok := openAIOAuthRecoveryInputFromAccount(account)
				require.True(t, ok)
				require.Zero(t, input.MailboxID)
				require.True(t, input.IgnoreStoredMailboxID)
				updated, err := svc.ReauthorizeOAuthFromEmailOTP(context.Background(), input)
				if !imported {
					require.Equal(t, "OPENAI_LOGIN_MAILBOX_NOT_FOUND", infraerrors.Reason(err))
					require.Nil(t, updated)
					require.Zero(t, authClient.calls)
				} else {
					require.NoError(t, err)
					require.Equal(t, int64(12), authClient.last.MailboxID)
					require.Equal(t, "user+tag@example.com", authClient.last.Mailbox)
					require.Equal(t, "user+tag@example.com", authClient.last.Email)
					require.Equal(t, "at", updated.GetCredential("access_token"))
					require.Equal(t, "rt", updated.GetCredential("refresh_token"))
					retryInput, retryOK := openAIOAuthRecoveryInputFromAccount(updated)
					require.True(t, retryOK)
					require.Equal(t, int64(1), retryInput.MailProviderID)
					require.Equal(t, "user+tag@example.com", retryInput.Email)
				}
				require.Equal(t, int64(1), mailboxRepo.lastLookupProviderID)
				require.Equal(t, "user+tag@example.com", mailboxRepo.lastLookupEmail)
				require.Zero(t, mailboxRepo.getByMailboxCalls)
				require.Zero(t, mailboxRepo.createCalls)
			})
		}
	}
}

func TestOpenAIWebMergeOAuthTokenCredentialsPreservesRefreshOnlyForSameClient(t *testing.T) {
	account := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeWeb,
		Credentials: map[string]any{
			"access_token":     "old-access",
			"refresh_token":    "old-refresh",
			"expires_at":       "old-expires",
			"client_id":        "old-client",
			"email":            "user@example.com",
			"plan_type":        "manual-plus",
			"login_method":     OpenAILoginMethodEmailOTP,
			"mail_provider_id": int64(1),
			"mailbox_id":       int64(10),
			"session": map[string]any{
				"cookie_header": "session=secret",
				"refresh_token": "session-refresh",
			},
		},
	}

	merged := MergeOpenAIWebOAuthTokenCredentials(account, &OpenAITokenInfo{
		AccessToken: "new-access",
		ExpiresAt:   12345,
		ClientID:    "new-client",
		PlanType:    "detected-pro",
	})
	require.Equal(t, "new-access", merged["access_token"])
	require.Equal(t, int64(12345), merged["expires_at"])
	require.Equal(t, "new-client", merged["client_id"])
	require.NotContains(t, merged, "refresh_token")
	require.Equal(t, "user@example.com", merged["email"])
	require.Equal(t, "manual-plus", merged["plan_type"])
	require.Equal(t, "detected-pro", merged["chatgpt_plan_type"])
	require.Equal(t, OpenAILoginMethodEmailOTP, merged["login_method"])
	require.Equal(t, int64(1), merged["mail_provider_id"])
	require.Equal(t, int64(10), merged["mailbox_id"])
	require.Equal(t, "session=secret", openAILoginSessionCredentialFromCredentials(merged).CookieHeader)
	require.Empty(t, openAILoginSessionCredentialFromCredentials(merged).RefreshToken)
	require.Equal(t, "session-refresh", openAILoginSessionCredentialFromCredentials(account.Credentials).RefreshToken)

	merged = MergeOpenAIWebOAuthTokenCredentials(account, &OpenAITokenInfo{AccessToken: "new-access", ClientID: "old-client"})
	require.Equal(t, "old-refresh", merged["refresh_token"])
	require.Equal(t, map[string]any{"cookie_header": "session=secret", "refresh_token": "old-refresh", "client_id": "old-client"}, merged["session"])

	for _, clientID := range []string{"", "old-client"} {
		merged = MergeOpenAIWebOAuthTokenCredentials(account, &OpenAITokenInfo{RefreshToken: "new-refresh", ClientID: clientID})
		require.Equal(t, "new-refresh", merged["refresh_token"])
		require.Equal(t, "new-refresh", openAILoginSessionCredentialFromCredentials(merged).RefreshToken)
		require.Equal(t, "session-refresh", openAILoginSessionCredentialFromCredentials(account.Credentials).RefreshToken)
	}
	account.Credentials["session"].(map[string]any)["client_id"] = "browser-client"
	merged = MergeOpenAIWebOAuthTokenCredentials(account, &OpenAITokenInfo{RefreshToken: "new-refresh", ClientID: "old-client"})
	require.Equal(t, "new-refresh", merged["refresh_token"])
	require.Empty(t, openAILoginSessionCredentialFromCredentials(merged).RefreshToken)
	require.Equal(t, "session-refresh", openAILoginSessionCredentialFromCredentials(account.Credentials).RefreshToken)
}
