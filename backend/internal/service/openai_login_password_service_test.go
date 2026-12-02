package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

type passwordServiceTestClient struct {
	*fakeOpenAILoginClient
	login func(OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error)
}

func (c *passwordServiceTestClient) LoginWithPassword(_ context.Context, input OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
	return c.login(input)
}
func TestOpenAILoginPasswordCompleteConsumesSessionOnce(t *testing.T) {
	svc, base, _, repo, _ := newOpenAILoginServiceForTest()
	svc.loginClient = &passwordServiceTestClient{fakeOpenAILoginClient: base, login: func(OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
		return &OpenAILoginSessionCredential{AccessToken: "fixture-token"}, nil
	}}
	ctx := WithOpenAILoginOwner(context.Background(), 7)
	started, err := svc.Start(ctx, OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, LoginMethod: OpenAILoginMethodPasswordTOTP, Email: "person@example.com", Password: &OpenAIAccountPasswordInput{Password: "fixture"}, TOTPSecret: "JBSWY3DPEHPK3PXP"})
	require.NoError(t, err)
	launch := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-launch
			_, err := svc.Complete(ctx, OpenAILoginCompleteInput{LoginSessionID: started.LoginSessionID, ClientID: openai.ChatGPTWebOAuthClientID})
			results <- err
		}()
	}
	close(launch)
	successes := 0
	for i := 0; i < 2; i++ {
		if <-results == nil {
			successes++
		}
	}
	require.Equal(t, 1, successes)
	require.Len(t, repo.store.accounts, 1)
}
func TestOpenAILoginPasswordStartCancellationClearsSecrets(t *testing.T) {
	svc, base, _, repo, _ := newOpenAILoginServiceForTest()
	svc.loginClient = &passwordServiceTestClient{fakeOpenAILoginClient: base, login: func(OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
		return &OpenAILoginSessionCredential{AccessToken: "fixture-token"}, nil
	}}
	ctx := WithOpenAILoginOwner(context.Background(), 7)
	started, err := svc.Start(ctx, OpenAILoginStartInput{ClientID: openai.ChatGPTWebOAuthClientID, LoginMethod: OpenAILoginMethodPasswordTOTP, Email: "person@example.com", Password: &OpenAIAccountPasswordInput{Password: "fixture"}, TOTPSecret: "JBSWY3DPEHPK3PXP"})
	require.NoError(t, err)
	require.Error(t, svc.CancelSession(WithOpenAILoginOwner(context.Background(), 8), started.LoginSessionID))
	require.NoError(t, svc.CancelSession(ctx, started.LoginSessionID))
	_, exists := svc.sessionStore.Get(started.LoginSessionID)
	require.False(t, exists)
	_, err = svc.Complete(ctx, OpenAILoginCompleteInput{LoginSessionID: started.LoginSessionID, ClientID: openai.ChatGPTWebOAuthClientID})
	require.Error(t, err)
	require.Empty(t, repo.store.accounts)
}

func TestOpenAILoginPasswordRejectsCompletionAfterIdentityChanged(t *testing.T) {
	svc, base, _, repo, _ := newOpenAILoginServiceForTest()
	existing := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"email": "first@example.com", "access_token": "original-token", "password": "first-password"}}
	require.NoError(t, repo.Create(context.Background(), existing))
	svc.loginClient = &passwordServiceTestClient{fakeOpenAILoginClient: base, login: func(OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
		require.NoError(t, repo.UpdateLoginCredentials(context.Background(), existing.ID, map[string]any{"email": "second@example.com", "password": "second-password"}))
		return &OpenAILoginSessionCredential{AccessToken: "first-identity-token"}, nil
	}}
	_, err := svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{AccountID: existing.ID, LoginMethod: OpenAILoginMethodPasswordTOTP, ClientID: openai.ChatGPTWebOAuthClientID})
	require.Error(t, err)
	saved, err := repo.GetByID(context.Background(), existing.ID)
	require.NoError(t, err)
	require.Equal(t, "second@example.com", saved.GetCredential("email"))
	require.Equal(t, "second-password", saved.GetCredential("password"))
	require.Equal(t, "original-token", saved.GetCredential("access_token"))
}

type concurrentLoginTokenCache struct {
	*openAILoginTokenCacheStub
	onDelete func()
}

func (c *concurrentLoginTokenCache) DeleteAccessToken(context.Context, string) error {
	c.onDelete()
	return errors.New("cache unavailable")
}
func TestOpenAILoginPasswordRollbackPreservesConcurrentToken(t *testing.T) {
	repo := newFakeOpenAILoginAccountRepo()
	existing := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"email": "person@example.com", "password": "fixture", "access_token": "original"}}
	require.NoError(t, repo.Create(context.Background(), existing))
	exchange := &excelEmailOTPOAuthClient{accessToken: "first-result"}
	oauth := NewOpenAIOAuthService(nil, exchange)
	defer oauth.Stop()
	authorizer := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
		return &OpenAILoginToOAuthAuthorizeResult{Code: "code", State: input.State}, nil
	}}
	cache := &concurrentLoginTokenCache{openAILoginTokenCacheStub: &openAILoginTokenCacheStub{}, onDelete: func() {
		current, err := repo.GetByID(context.Background(), existing.ID)
		require.NoError(t, err)
		current = cloneOpenAILoginToOAuthAccount(current)
		current.Credentials["access_token"] = "concurrent-refresh"
		require.NoError(t, repo.Update(context.Background(), current))
	}}
	svc := NewOpenAILoginToOAuthService(repo, nil, nil, nil, oauth, authorizer, cache, nil, nil)
	_, err := svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{AccountID: existing.ID, LoginMethod: OpenAILoginMethodPasswordTOTP})
	require.Error(t, err)
	saved, err := repo.GetByID(context.Background(), existing.ID)
	require.NoError(t, err)
	require.Equal(t, "concurrent-refresh", saved.GetCredential("access_token"))
	require.Equal(t, "fixture", saved.GetCredential("password"))
}

func TestOpenAILoginPasswordNewEmailDoesNotReuseOldIdentityTokens(t *testing.T) {
	svc, base, _, repo, _ := newOpenAILoginServiceForTest()
	existing := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"email": "first@example.com", "password": "old-password", "access_token": "old-access", "refresh_token": "old-refresh", "client_id": openai.ChatGPTWebOAuthClientID, "chatgpt_account_id": "old-account", "chatgpt_user_id": "old-user", "organization_id": "old-org", "plan_type": "pro", "chatgpt_plan_type": "pro", "cookie_header": "old-cookie", "session": map[string]any{"access_token": "old-access", "refresh_token": "old-refresh", "client_id": openai.ChatGPTWebOAuthClientID, "password": "old-password"}}}
	require.NoError(t, repo.Create(context.Background(), existing))
	svc.loginClient = &passwordServiceTestClient{fakeOpenAILoginClient: base, login: func(input OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
		require.Equal(t, "second@example.com", input.Email)
		return &OpenAILoginSessionCredential{AccessToken: "new-access"}, nil
	}}
	updated, err := svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{AccountID: existing.ID, LoginMethod: OpenAILoginMethodPasswordTOTP, Email: "second@example.com", Password: &OpenAIAccountPasswordInput{Password: "new-password"}, ClientID: openai.ChatGPTWebOAuthClientID})
	require.NoError(t, err)
	require.Equal(t, "new-access", updated.GetCredential("access_token"))
	require.Empty(t, OpenAIWebRefreshTokenFromAccount(updated))
	require.Empty(t, openAILoginSessionCredentialFromCredentials(updated.Credentials).RefreshToken)
	for _, key := range []string{"chatgpt_account_id", "chatgpt_user_id", "organization_id", "plan_type", "chatgpt_plan_type", "cookie_header"} {
		require.Empty(t, updated.GetCredential(key))
	}
	require.Equal(t, "new-password", updated.GetCredential("password"))
}

func TestOpenAILoginPasswordFailedIdentityChangeDoesNotRelabelOldTokens(t *testing.T) {
	for _, knownIdentity := range []bool{false, true} {
		svc, base, _, repo, _ := newOpenAILoginServiceForTest()
		existing := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"email": "first@example.com", "password": "old-password", "access_token": "old-access", "refresh_token": "old-refresh", "client_id": openai.ChatGPTWebOAuthClientID, "chatgpt_account_id": "old-account", "chatgpt_user_id": "old-user", "organization_id": "old-org", "plan_type": "pro", "chatgpt_plan_type": "pro", "cookie_header": "old-cookie", "session": map[string]any{"access_token": "old-access", "refresh_token": "old-refresh", "client_id": openai.ChatGPTWebOAuthClientID}}}
		if knownIdentity {
			RecordOpenAIAuthorizedIdentity(existing.Credentials, "first@example.com")
		}
		require.NoError(t, repo.Create(context.Background(), existing))
		calls := 0
		svc.loginClient = &passwordServiceTestClient{fakeOpenAILoginClient: base, login: func(input OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
			calls++
			require.Equal(t, "second@example.com", input.Email)
			if calls == 1 {
				return nil, errors.New("first attempt failed")
			}
			return &OpenAILoginSessionCredential{AccessToken: "second-access", AuthorizedEmail: "second@example.com"}, nil
		}}
		_, err := svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{AccountID: existing.ID, LoginMethod: OpenAILoginMethodPasswordTOTP, Email: "second@example.com", Password: &OpenAIAccountPasswordInput{Password: "new-password"}, ClientID: openai.ChatGPTWebOAuthClientID})
		require.Error(t, err)
		failed, err := repo.GetByID(context.Background(), existing.ID)
		require.NoError(t, err)
		require.Equal(t, "second@example.com", failed.GetCredential("email"))
		require.Equal(t, "old-refresh", failed.GetCredential("refresh_token"))
		if knownIdentity {
			require.Equal(t, "first@example.com", openAITrustedAuthorizedEmail(failed))
		}
		updated, err := svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{AccountID: existing.ID, LoginMethod: OpenAILoginMethodPasswordTOTP, ClientID: openai.ChatGPTWebOAuthClientID})
		require.NoError(t, err)
		require.Equal(t, "second-access", updated.GetCredential("access_token"))
		require.Empty(t, OpenAIWebRefreshTokenFromAccount(updated))
		require.Empty(t, openAILoginSessionCredentialFromCredentials(updated.Credentials).RefreshToken)
		for _, key := range []string{"chatgpt_account_id", "chatgpt_user_id", "organization_id", "plan_type", "chatgpt_plan_type", "cookie_header"} {
			require.Empty(t, updated.GetCredential(key))
		}
		require.Equal(t, "second@example.com", openAITrustedAuthorizedEmail(updated))
	}
}

type passwordRefreshTestClient struct {
	*fakeOpenAILoginClient
	refresh func() (*OpenAILoginSessionCredential, error)
}

func (c *passwordRefreshTestClient) RefreshSession(context.Context, *OpenAILoginSessionCredential, string) (*OpenAILoginSessionCredential, error) {
	return c.refresh()
}
func TestOpenAILoginPasswordRefreshPreservesNewInputsAndTokens(t *testing.T) {
	for _, tokenChanged := range []bool{false, true} {
		svc, base, _, repo, _ := newOpenAILoginServiceForTest()
		account := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"email": "person@example.com", "authorized_email": "person@example.com", "password": "old-password", "access_token": "old-token", "login_method": OpenAILoginMethodPasswordTOTP, "session": map[string]any{"access_token": "old-token", "cookie_header": "fixture=cookie"}}}
		require.NoError(t, repo.Create(context.Background(), account))
		svc.loginClient = &passwordRefreshTestClient{fakeOpenAILoginClient: base, refresh: func() (*OpenAILoginSessionCredential, error) {
			require.NoError(t, repo.UpdateLoginCredentials(context.Background(), account.ID, map[string]any{"password": "new-password"}))
			if tokenChanged {
				latest, err := repo.GetByID(context.Background(), account.ID)
				require.NoError(t, err)
				latest = cloneOpenAILoginToOAuthAccount(latest)
				latest.Credentials["access_token"] = "newer-token"
				require.NoError(t, repo.Update(context.Background(), latest))
			}
			return &OpenAILoginSessionCredential{AccessToken: "refreshed-token", CookieHeader: "fixture=cookie"}, nil
		}}
		_, err := svc.Refresh(context.Background(), OpenAILoginRefreshInput{AccountID: account.ID})
		if tokenChanged {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
		latest, err := repo.GetByID(context.Background(), account.ID)
		require.NoError(t, err)
		require.Equal(t, "new-password", latest.GetCredential("password"))
		require.Equal(t, OpenAILoginMethodPasswordTOTP, latest.GetCredential("login_method"))
		if tokenChanged {
			require.Equal(t, "newer-token", latest.GetCredential("access_token"))
		} else {
			require.Equal(t, "refreshed-token", latest.GetCredential("access_token"))
		}
	}
}

func TestOpenAILoginPasswordSaveBeforeUpstreamFailure(t *testing.T) {
	svc, client, _, repo, _ := newOpenAILoginServiceForTest()
	account := &Account{Name: "test", Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"email": "person@example.com", "access_token": "old-token", "password": "old"}}
	require.NoError(t, repo.Create(context.Background(), account))
	called := false
	svc.loginClient = &passwordServiceTestClient{fakeOpenAILoginClient: client, login: func(input OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
		called = true
		saved, err := repo.GetByID(context.Background(), account.ID)
		require.NoError(t, err)
		require.Equal(t, " new password ", saved.Credentials["password"])
		require.Equal(t, "old-token", saved.Credentials["access_token"])
		require.Equal(t, "manual", input.TOTPMode)
		return nil, errors.New("upstream rejected")
	}}
	_, err := svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{ClientID: openai.ChatGPTWebOAuthClientID, AccountID: account.ID, LoginMethod: OpenAILoginMethodPasswordTOTP, Password: &OpenAIAccountPasswordInput{Password: " new password "}, TOTPSecret: "JBSWY3DPEHPK3PXP", TOTPMode: "manual"})
	require.Error(t, err)
	require.True(t, called)
	saved, err := repo.GetByID(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, " new password ", saved.Credentials["password"])
	require.Equal(t, "JBSWY3DPEHPK3PXP", saved.Credentials["totp_secret"])
	require.Equal(t, "old-token", saved.Credentials["access_token"])
}
func TestOpenAILoginPasswordMissingCredentialsResumeAndSave(t *testing.T) {
	svc, base, _, repo, _ := newOpenAILoginServiceForTest()
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"email": "person@example.com", "access_token": "old"}}
	require.NoError(t, repo.Create(context.Background(), account))
	events := make(chan OpenAILoginFlowLogEvent, 16)
	done := make(chan error, 1)
	svc.loginClient = &passwordServiceTestClient{fakeOpenAILoginClient: base, login: func(input OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
		saved, err := repo.GetByID(context.Background(), account.ID)
		require.NoError(t, err)
		require.Equal(t, " supplied ", saved.GetCredential("password"))
		return nil, errors.New("upstream rejected")
	}}
	ctx := WithOpenAILoginFlowLogger(WithOpenAILoginOwner(context.Background(), 7), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) { events <- event }))
	go func() {
		_, err := svc.ReauthorizeWithEmailOTP(ctx, OpenAILoginReauthorizeInput{ClientID: openai.ChatGPTWebOAuthClientID, AccountID: account.ID, LoginMethod: OpenAILoginMethodPasswordTOTP})
		done <- err
	}()
	event := waitOpenAILoginTestPhase(t, events, "credentials_required")
	require.Equal(t, []string{"password"}, event.RequiredFields)
	require.NoError(t, SubmitOpenAILoginCredentials(ctx, OpenAILoginSubmitCredentialsInput{SessionID: event.SessionID, ChallengeID: event.ChallengeID, Password: &OpenAIAccountPasswordInput{Password: " supplied "}}))
	require.Error(t, <-done)
	saved, err := repo.GetByID(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, " supplied ", saved.GetCredential("password"))
	require.Equal(t, "old", saved.GetCredential("access_token"))
}

func TestOpenAILoginPasswordCreateMissingCredentialsResume(t *testing.T) {
	svc, base, _, repo, _ := newOpenAILoginServiceForTest()
	var loginInput OpenAIPasswordLoginInput
	loginCalls := 0
	svc.loginClient = &passwordServiceTestClient{fakeOpenAILoginClient: base, login: func(input OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
		loginCalls++
		loginInput = input
		return &OpenAILoginSessionCredential{AccessToken: "session-token"}, nil
	}}
	events := make(chan OpenAILoginFlowLogEvent, 16)
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx = WithOpenAILoginFlowLogger(WithOpenAILoginOwner(ctx, 7), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) { events <- event }))
	var account *Account
	go func() {
		var err error
		account, err = svc.CreateWithEmailOTP(ctx, OpenAILoginCreateInput{
			ClientID: openai.ChatGPTWebOAuthClientID, Email: "person@example.com",
			LoginMethod: OpenAILoginMethodPasswordTOTP, TOTPMode: "auto",
			Name: "web account", Concurrency: 3, Priority: 5,
		})
		done <- err
	}()
	event := waitOpenAILoginTestPhase(t, events, "credentials_required")
	require.NotEmpty(t, event.SessionID)
	require.NotEmpty(t, event.ChallengeID)
	require.Equal(t, []string{"password"}, event.RequiredFields)
	require.Empty(t, repo.store.accounts)
	require.NoError(t, SubmitOpenAILoginCredentials(ctx, OpenAILoginSubmitCredentialsInput{
		SessionID: event.SessionID, ChallengeID: event.ChallengeID, Email: "person@example.com",
		Password: &OpenAIAccountPasswordInput{Password: " supplied "}, TOTPSecret: "JBSWY3DPEHPK3PXP",
	}))
	require.NoError(t, <-done)
	require.Equal(t, 1, loginCalls)
	require.Equal(t, "person@example.com", loginInput.Email)
	require.Equal(t, " supplied ", loginInput.Password)
	require.Equal(t, "JBSWY3DPEHPK3PXP", loginInput.TOTPSecret)
	require.Equal(t, "auto", loginInput.TOTPMode)
	require.NotNil(t, loginInput.TOTPProvider)
	require.NotNil(t, account)
	require.Equal(t, AccountTypeWeb, account.Type)
	require.Equal(t, "web account", account.Name)
	require.Equal(t, 3, account.Concurrency)
	require.Equal(t, 5, account.Priority)
	require.Equal(t, openai.ChatGPTWebOAuthClientID, OpenAIWebClientIDFromAccount(account))
	require.Len(t, repo.store.accounts, 1)
	saved, err := repo.GetByID(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, "person@example.com", saved.GetCredential("email"))
	require.Equal(t, " supplied ", saved.GetCredential("password"))
	require.Equal(t, "JBSWY3DPEHPK3PXP", saved.GetCredential("totp_secret"))
	require.Equal(t, "session-token", saved.GetCredential("access_token"))
	require.Zero(t, base.startCalls)
	require.Zero(t, base.submitCalls)
}

func TestOpenAILoginPasswordSaveFailureStopsUpstream(t *testing.T) {
	svc, client, _, repo, _ := newOpenAILoginServiceForTest()
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"email": "person@example.com"}}
	require.NoError(t, repo.Create(context.Background(), account))
	repo.store.updateErr = errors.New("database unavailable")
	svc.loginClient = &passwordServiceTestClient{fakeOpenAILoginClient: client, login: func(OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
		t.Fatal("upstream must not run when save fails")
		return nil, nil
	}}
	_, err := svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{ClientID: openai.ChatGPTWebOAuthClientID, AccountID: account.ID, LoginMethod: OpenAILoginMethodPasswordTOTP, Password: &OpenAIAccountPasswordInput{Password: "test"}})
	require.Error(t, err)
}
func TestOpenAILoginPasswordTargetsCreateAndReauthorize(t *testing.T) {
	for _, clientID := range []string{openai.ChatGPTWebOAuthClientID, openai.WebOAuthClientID, openai.ExcelWebOAuthClientID} {
		for _, reauth := range []bool{false, true} {
			t.Run(clientID+map[bool]string{false: "/create", true: "/reauthorize"}[reauth], func(t *testing.T) {
				svc, base, fetcher, repo, _ := newOpenAILoginServiceForTest()
				client := &passwordServiceTestClient{fakeOpenAILoginClient: base, login: func(input OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
					require.Equal(t, " pass ", input.Password)
					return &OpenAILoginSessionCredential{AccessToken: "session-token", CookieHeader: "session=test"}, nil
				}}
				svc.loginClient = client
				exchange := &excelEmailOTPOAuthClient{accessToken: "oauth-token"}
				oauth := NewOpenAIOAuthService(nil, exchange)
				defer oauth.Stop()
				authorizer := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
					require.Equal(t, OpenAILoginMethodPasswordTOTP, input.LoginMethod)
					require.Equal(t, "JBSWY3DPEHPK3PXP", input.TOTPSecret)
					return &OpenAILoginToOAuthAuthorizeResult{Code: "code", State: input.State}, nil
				}}
				svc.loginToOAuthService = NewOpenAILoginToOAuthService(repo, svc.mailboxRepo, svc.providerRepo, nil, oauth, authorizer, nil, fetcher, client)
				var account *Account
				var err error
				if reauth {
					existing := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"email": "person@example.com", "access_token": "old-token"}}
					require.NoError(t, repo.Create(context.Background(), existing))
					account, err = svc.ReauthorizeWithEmailOTP(context.Background(), OpenAILoginReauthorizeInput{AccountID: existing.ID, ClientID: clientID, LoginMethod: OpenAILoginMethodPasswordTOTP, Password: &OpenAIAccountPasswordInput{Password: " pass "}, TOTPSecret: "JBSWY3DPEHPK3PXP"})
				} else {
					account, err = svc.CreateWithEmailOTP(context.Background(), OpenAILoginCreateInput{ClientID: clientID, LoginMethod: OpenAILoginMethodPasswordTOTP, Email: "person@example.com", Password: &OpenAIAccountPasswordInput{Password: " pass "}, TOTPSecret: "JBSWY3DPEHPK3PXP"})
				}
				require.NoError(t, err)
				require.Equal(t, " pass ", account.GetCredential("password"))
				require.Equal(t, "JBSWY3DPEHPK3PXP", account.GetCredential("totp_secret"))
				require.Equal(t, clientID, OpenAIWebClientIDFromAccount(account))
				require.Zero(t, base.startCalls)
				require.Zero(t, base.submitCalls)
			})
		}
	}
}

func TestOpenAILoginPasswordCodexCreateAndReauthorize(t *testing.T) {
	for _, reauth := range []bool{false, true} {
		repo := newFakeOpenAILoginAccountRepo()
		exchange := &excelEmailOTPOAuthClient{accessToken: "codex-token"}
		oauth := NewOpenAIOAuthService(nil, exchange)
		authorizer := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
			require.Equal(t, OpenAILoginMethodPasswordTOTP, input.LoginMethod)
			require.Equal(t, " pass ", input.Password.Password)
			require.NotNil(t, input.TOTPProvider)
			return &OpenAILoginToOAuthAuthorizeResult{Code: "code", State: input.State}, nil
		}}
		svc := NewOpenAILoginToOAuthService(repo, nil, nil, nil, oauth, authorizer, nil, nil, nil)
		var account *Account
		var err error
		if reauth {
			existing := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"email": "person@example.com", "access_token": "old"}}
			require.NoError(t, repo.Create(context.Background(), existing))
			account, err = svc.ReauthorizeOAuthFromEmailOTP(context.Background(), OpenAILoginReauthorizeOAuthInput{AccountID: existing.ID, LoginMethod: OpenAILoginMethodPasswordTOTP, Password: &OpenAIAccountPasswordInput{Password: " pass "}})
		} else {
			account, err = svc.CreateOAuthFromEmailOTP(context.Background(), OpenAILoginCreateOAuthInput{Email: "person@example.com", LoginMethod: OpenAILoginMethodPasswordTOTP, Password: &OpenAIAccountPasswordInput{Password: " pass "}})
		}
		require.NoError(t, err)
		require.Equal(t, "codex-token", account.GetCredential("access_token"))
		require.Equal(t, " pass ", account.GetCredential("password"))
		oauth.Stop()
	}
}

func TestOpenAILoginPasswordCodexCreateMissingCredentialsResume(t *testing.T) {
	repo := newFakeOpenAILoginAccountRepo()
	exchange := &excelEmailOTPOAuthClient{accessToken: "codex-token"}
	oauth := NewOpenAIOAuthService(nil, exchange)
	defer oauth.Stop()
	var authorizeInput OpenAILoginToOAuthAuthorizeInput
	authorizeCalls := 0
	authorizer := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
		authorizeCalls++
		authorizeInput = input
		return &OpenAILoginToOAuthAuthorizeResult{Code: "code", State: input.State}, nil
	}}
	svc := NewOpenAILoginToOAuthService(repo, nil, nil, nil, oauth, authorizer, nil, nil, nil)
	events := make(chan OpenAILoginFlowLogEvent, 16)
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx = WithOpenAILoginFlowLogger(WithOpenAILoginOwner(ctx, 7), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) { events <- event }))
	var account *Account
	go func() {
		var err error
		account, err = svc.CreateOAuthFromEmailOTP(ctx, OpenAILoginCreateOAuthInput{
			Email: "person@example.com", LoginMethod: OpenAILoginMethodPasswordTOTP, TOTPMode: "auto",
			Name: "oauth account", Concurrency: 3, Priority: 5,
		})
		done <- err
	}()
	event := waitOpenAILoginTestPhase(t, events, "credentials_required")
	require.NotEmpty(t, event.SessionID)
	require.NotEmpty(t, event.ChallengeID)
	require.Equal(t, []string{"password"}, event.RequiredFields)
	require.Empty(t, repo.store.accounts)
	require.NoError(t, SubmitOpenAILoginCredentials(ctx, OpenAILoginSubmitCredentialsInput{
		SessionID: event.SessionID, ChallengeID: event.ChallengeID, Email: "person@example.com",
		Password: &OpenAIAccountPasswordInput{Password: " supplied "}, TOTPSecret: "JBSWY3DPEHPK3PXP",
	}))
	require.NoError(t, <-done)
	require.Equal(t, 1, authorizeCalls)
	require.Equal(t, OpenAILoginMethodPasswordTOTP, authorizeInput.LoginMethod)
	require.Equal(t, "person@example.com", authorizeInput.Email)
	require.NotNil(t, authorizeInput.Password)
	require.Equal(t, " supplied ", authorizeInput.Password.Password)
	require.Equal(t, "JBSWY3DPEHPK3PXP", authorizeInput.TOTPSecret)
	require.Equal(t, "auto", authorizeInput.TOTPMode)
	require.NotNil(t, authorizeInput.TOTPProvider)
	require.NotNil(t, account)
	require.Equal(t, AccountTypeOAuth, account.Type)
	require.Equal(t, "oauth account", account.Name)
	require.Equal(t, 3, account.Concurrency)
	require.Equal(t, 5, account.Priority)
	require.Len(t, repo.store.accounts, 1)
	saved, err := repo.GetByID(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, "person@example.com", saved.GetCredential("email"))
	require.Equal(t, " supplied ", saved.GetCredential("password"))
	require.Equal(t, "JBSWY3DPEHPK3PXP", saved.GetCredential("totp_secret"))
	require.Equal(t, "codex-token", saved.GetCredential("access_token"))
}

func TestOpenAILoginPasswordWebConversionWithoutMailbox(t *testing.T) {
	repo := newFakeOpenAILoginAccountRepo()
	existing := &Account{Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"email": "person@example.com"}}
	require.NoError(t, repo.Create(context.Background(), existing))
	exchange := &excelEmailOTPOAuthClient{accessToken: "legacy-token"}
	oauth := NewOpenAIOAuthService(nil, exchange)
	defer oauth.Stop()
	authorizer := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
		require.Equal(t, OpenAILoginMethodPasswordTOTP, input.LoginMethod)
		require.Equal(t, "fixture", input.Password.Password)
		return &OpenAILoginToOAuthAuthorizeResult{Code: "code", State: input.State}, nil
	}}
	svc := NewOpenAILoginToOAuthService(repo, nil, nil, nil, oauth, authorizer, nil, nil, nil)
	account, err := svc.Convert(context.Background(), OpenAILoginToOAuthInput{AccountID: existing.ID, LoginMethod: OpenAILoginMethodPasswordTOTP, Password: &OpenAIAccountPasswordInput{Password: "fixture"}, ClientID: openai.WebOAuthClientID})
	require.NoError(t, err)
	require.Equal(t, "legacy-token", account.GetCredential("access_token"))
	require.Equal(t, "fixture", account.GetCredential("password"))
}

type openAILoginAuthorizeFunc func(context.Context, OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error)

func (f openAILoginAuthorizeFunc) AuthorizeOAuthFromLoginSession(ctx context.Context, input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
	return f(ctx, input)
}

func TestOpenAILoginWebCompletePersistsSubmittedPassword(t *testing.T) {
	const password = "  synthetic complete password  "
	ctx := context.Background()
	svc, _, fetcher, repo, _ := newOpenAILoginServiceForTest()
	oauth := NewOpenAIOAuthService(nil, &excelEmailOTPOAuthClient{accessToken: "fixture-token"})
	defer oauth.Stop()
	authorizer := openAILoginAuthorizeFunc(func(_ context.Context, input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
		if input.Password == nil || input.Password.Password != password {
			return nil, errors.New("authorization did not receive the submitted password")
		}
		return &OpenAILoginToOAuthAuthorizeResult{Code: "code", State: input.State}, nil
	})
	svc.loginToOAuthService = NewOpenAILoginToOAuthService(repo, nil, nil, nil, oauth, authorizer, nil, fetcher, nil)
	started, err := svc.Start(ctx, OpenAILoginStartInput{ClientID: openai.WebOAuthClientID, Email: "complete@example.test"})
	require.NoError(t, err)
	account, err := svc.Complete(ctx, OpenAILoginCompleteInput{
		LoginSessionID: started.LoginSessionID,
		Password:       &OpenAIAccountPasswordInput{Password: password},
	})
	require.NoError(t, err)
	stored, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.True(t, password == stored.GetCredential("password"), "submitted password was not persisted")
}

func TestOpenAILoginFirstCreateCredentialsStayWithAccount(t *testing.T) {
	for _, target := range []string{"oauth", "web"} {
		for _, method := range []string{OpenAILoginMethodPasswordTOTP, OpenAILoginMethodEmailOTP} {
			t.Run(target+"/"+method, func(t *testing.T) {
				svc, _, fetcher, repo, _ := newOpenAILoginServiceForTest()
				oauth := NewOpenAIOAuthService(nil, &excelEmailOTPOAuthClient{accessToken: "fixture-token"})
				defer oauth.Stop()
				passwords := map[string]string{"first@example.com": "  First!$特殊\\\"  ", "second@example.com": " Second#\\\\不同  "}
				secrets := map[string]string{"first@example.com": "JBSWY3DPEHPK3PXP", "second@example.com": "JBSWY3DPEHPK3PXQ"}
				authorizer := openAILoginAuthorizeFunc(func(ctx context.Context, input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
					if method == OpenAILoginMethodPasswordTOTP {
						if input.Password.Password != passwords[input.Email] || input.TOTPSecret != secrets[input.Email] {
							return nil, errors.New("account credentials crossed")
						}
					} else {
						*input.CreatedPassword = passwords[input.Email]
					}
					_, err := input.WorkspaceSelector.WaitForOpenAIWorkspaceSelection(ctx, []OpenAIWorkspaceOption{{ID: input.Email, Kind: "personal"}, {ID: "org-a", Kind: "organization"}})
					if err != nil {
						return nil, err
					}
					return &OpenAILoginToOAuthAuthorizeResult{Code: "code", State: input.State}, nil
				})
				svc.loginToOAuthService = NewOpenAILoginToOAuthService(repo, nil, nil, nil, oauth, authorizer, nil, fetcher, nil)
				events := make(chan OpenAILoginFlowLogEvent, 32)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				ctx = WithOpenAILoginFlowLogger(WithOpenAILoginOwner(ctx, 7), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) { events <- event }))
				type creation struct {
					account *Account
					err     error
				}
				results := map[string]chan creation{}
				workspaceEvents := map[string]OpenAILoginFlowLogEvent{}
				for _, email := range []string{"first@example.com", "second@example.com"} {
					results[email] = make(chan creation, 1)
					go func(email string) {
						var password *OpenAIAccountPasswordInput
						secret := ""
						if method == OpenAILoginMethodPasswordTOTP && email == "first@example.com" {
							password = &OpenAIAccountPasswordInput{Password: passwords[email]}
							secret = "jbsw y3dp ehpk3pxp="
						}
						var account *Account
						var err error
						if target == "oauth" {
							account, err = svc.loginToOAuthService.CreateOAuthFromEmailOTP(ctx, OpenAILoginCreateOAuthInput{Email: email, LoginMethod: method, Password: password, TOTPSecret: secret})
						} else {
							account, err = svc.CreateWithEmailOTP(ctx, OpenAILoginCreateInput{ClientID: openai.WebOAuthClientID, Email: email, LoginMethod: method, Password: password, TOTPSecret: secret})
						}
						results[email] <- creation{account, err}
					}(email)
					if method == OpenAILoginMethodPasswordTOTP && email == "second@example.com" {
						event := waitOpenAILoginTestPhase(t, events, "credentials_required")
						require.NoError(t, SubmitOpenAILoginCredentials(ctx, OpenAILoginSubmitCredentialsInput{SessionID: event.SessionID, ChallengeID: event.ChallengeID, Email: email, Password: &OpenAIAccountPasswordInput{Password: passwords[email]}, TOTPSecret: "jbsw y3dp ehpk3pxq="}))
					}
					workspaceEvents[email] = waitOpenAILoginTestPhase(t, events, "workspace_required")
				}
				// Complete the later account first while the earlier request is still waiting.
				for _, email := range []string{"second@example.com", "first@example.com"} {
					event := workspaceEvents[email]
					require.Equal(t, email, event.Workspaces[0].ID)
					require.NoError(t, SubmitOpenAILoginWorkspace(ctx, event.SessionID, event.ChallengeID, email))
					result := <-results[email]
					require.NoError(t, result.err)
					saved, err := repo.GetByID(ctx, result.account.ID)
					require.NoError(t, err)
					require.Equal(t, email, saved.GetCredential("email"))
					require.Equal(t, passwords[email], saved.GetCredential("password"))
					if method == OpenAILoginMethodPasswordTOTP {
						require.Equal(t, secrets[email], saved.GetCredential("totp_secret"))
					}
				}
				require.Len(t, repo.store.accounts, 2)
			})
		}
	}
}

func TestOpenAILoginUnattendedRecoveryPreservesModeAndWorkspace(t *testing.T) {
	for _, scenario := range []string{"matching", "different_single", "different_direct", "different_token", "missing_token_id", "missing_saved_id", "missing_password", "manual_totp", "manual_email", "wrong_password"} {
		t.Run(scenario, func(t *testing.T) {
			svc, tokenClient, repo := identityOAuthService(t)
			account := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{
				"email": "user@example.com", "authorized_email": "user@example.com", "access_token": "original-token", "chatgpt_account_id": "original",
				"login_method": OpenAILoginMethodPasswordTOTP, "password": "  P!$特殊  ", "totp_secret": "JBSWY3DPEHPK3PXP",
			}}
			if scenario == "missing_saved_id" {
				delete(account.Credentials, "chatgpt_account_id")
			}
			if scenario == "missing_password" {
				delete(account.Credentials, "password")
			}
			require.NoError(t, repo.Create(context.Background(), account))
			tokenWorkspace := "original"
			if scenario == "different_single" || scenario == "different_direct" || scenario == "different_token" {
				tokenWorkspace = "other"
			}
			if scenario == "missing_token_id" {
				tokenWorkspace = ""
			}
			tokenClient.token.AccessToken = "recovered-token"
			tokenClient.token.IDToken = openAILoginPlanAccessToken(t, tokenWorkspace, "user", "org")
			svc.authClient = openAILoginAuthorizeFunc(func(ctx context.Context, input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
				require.Equal(t, OpenAILoginMethodPasswordTOTP, input.LoginMethod)
				require.Equal(t, "auto", input.TOTPMode)
				require.Equal(t, "  P!$特殊  ", input.Password.Password)
				require.Zero(t, input.MailProviderID)
				var err error
				switch scenario {
				case "matching", "different_token":
					var selected string
					selected, err = input.WorkspaceSelector.WaitForOpenAIWorkspaceSelection(ctx, []OpenAIWorkspaceOption{{ID: "other"}, {ID: "original"}})
					require.Equal(t, "original", selected)
				case "manual_totp":
					_, err = input.TOTPProvider.WaitForOpenAITOTP(ctx)
				case "manual_email":
					_, err = input.ManualOTPProvider.WaitForOpenAIEmailOTP(ctx)
				case "wrong_password":
					err = infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_PASSWORD_REJECTED", "password verification rejected")
				}
				if err != nil {
					return nil, err
				}
				return &OpenAILoginToOAuthAuthorizeResult{Code: "code", State: input.State}, nil
			})
			ctx, cancel := context.WithTimeout(withOpenAILoginUnattended(context.Background(), account.GetCredential("chatgpt_account_id")), 200*time.Millisecond)
			defer cancel()
			for attempt := 0; attempt < 2; attempt++ {
				input := OpenAILoginReauthorizeOAuthInput{AccountID: account.ID, LoginMethod: OpenAILoginMethodPasswordTOTP, TOTPMode: "auto"}
				if scenario != "missing_password" {
					var ok bool
					input, ok = openAIOAuthRecoveryInputFromAccount(account)
					require.True(t, ok)
				}
				updated, err := svc.ReauthorizeOAuthFromEmailOTP(ctx, input)
				if scenario != "matching" {
					require.Error(t, err)
					require.True(t, isOpenAIOAuthManualChallengeError(err))
					saved, loadErr := repo.GetByID(context.Background(), account.ID)
					require.NoError(t, loadErr)
					require.Equal(t, "original-token", saved.GetCredential("access_token"))
					require.Equal(t, account.GetCredential("chatgpt_account_id"), saved.GetCredential("chatgpt_account_id"))
					require.NoError(t, ctx.Err())
					break
				}
				require.NoError(t, err)
				require.Equal(t, "recovered-token", updated.GetCredential("access_token"))
				require.Equal(t, "original", updated.GetCredential("chatgpt_account_id"))
				require.Equal(t, OpenAILoginMethodPasswordTOTP, updated.GetCredential("login_method"))
				account = updated
			}
		})
	}
}

func TestOpenAILoginCreatedPasswordFirstCreate(t *testing.T) {
	for _, target := range []string{"oauth", "web"} {
		for _, scenario := range []string{"registered", "unchanged", "failed"} {
			t.Run(target+"/"+scenario, func(t *testing.T) {
				svc, _, fetcher, repo, _ := newOpenAILoginServiceForTest()
				exchange := &excelEmailOTPOAuthClient{accessToken: "created-token"}
				oauth := NewOpenAIOAuthService(nil, exchange)
				defer oauth.Stop()
				actualPassword := "  Registered!$特殊\\\"Password  "
				authorizer := &fakeOpenAILoginToOAuthClient{authorizeFn: func(input OpenAILoginToOAuthAuthorizeInput) (*OpenAILoginToOAuthAuthorizeResult, error) {
					require.Nil(t, input.Credential)
					if scenario != "unchanged" {
						require.NotNil(t, input.CreatedPassword)
						*input.CreatedPassword = actualPassword
					}
					if scenario == "failed" {
						return nil, errors.New("registration failed")
					}
					return &OpenAILoginToOAuthAuthorizeResult{Code: "code", State: input.State}, nil
				}}
				svc.loginToOAuthService = NewOpenAILoginToOAuthService(repo, nil, nil, nil, oauth, authorizer, nil, fetcher, nil)
				var account *Account
				var err error
				var events []OpenAILoginFlowLogEvent
				ctx := WithOpenAILoginFlowLogger(context.Background(), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) { events = append(events, event) }))
				if target == "oauth" {
					account, err = svc.loginToOAuthService.CreateOAuthFromEmailOTP(ctx, OpenAILoginCreateOAuthInput{Email: "created@example.com"})
				} else {
					account, err = svc.CreateWithEmailOTP(ctx, OpenAILoginCreateInput{ClientID: openai.WebOAuthClientID, Email: "created@example.com"})
				}
				encoded, encodeErr := json.Marshal(events)
				require.NoError(t, encodeErr)
				require.NotContains(t, string(encoded), "Registered")
				require.NotContains(t, string(encoded), "CreatedPassword")
				if scenario == "failed" {
					require.Error(t, err)
					require.Empty(t, repo.store.accounts)
					return
				}
				require.NoError(t, err)
				saved, err := repo.GetByID(context.Background(), account.ID)
				require.NoError(t, err)
				if scenario == "registered" {
					require.Equal(t, actualPassword, saved.GetCredential("password"))
				} else {
					require.NotContains(t, saved.Credentials, "password")
				}
			})
		}
	}
}

func TestOpenAILoginPasswordCreateFailureDoesNotCreateAccount(t *testing.T) {
	svc, client, _, repo, _ := newOpenAILoginServiceForTest()
	svc.loginClient = &passwordServiceTestClient{fakeOpenAILoginClient: client, login: func(OpenAIPasswordLoginInput) (*OpenAILoginSessionCredential, error) {
		return nil, errors.New("upstream rejected")
	}}
	_, err := svc.CreateWithEmailOTP(context.Background(), OpenAILoginCreateInput{ClientID: openai.ChatGPTWebOAuthClientID, LoginMethod: OpenAILoginMethodPasswordTOTP, Email: "person@example.com", Password: &OpenAIAccountPasswordInput{Password: "test"}})
	require.Error(t, err)
	require.Empty(t, repo.store.accounts)
}
