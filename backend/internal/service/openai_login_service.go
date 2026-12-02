package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	openaipkg "github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

const (
	openAILoginSessionTTL            = 10 * time.Minute
	openAILoginEmailOTPSinceLookback = 5 * time.Second

	OpenAIEmailOTPManualFallbackDelay = 10 * time.Second

	openAILoginStatusCodeSent = "code_sent"
	openAILoginAccountType    = AccountTypeWeb

	openAILoginCredentialMethodKey         = "login_method"
	openAILoginCredentialMailProviderIDKey = "mail_provider_id"
	openAILoginCredentialMailboxIDKey      = "mailbox_id"
	openAILoginCredentialEmailKey          = "email"
	openAILoginCredentialSessionKey        = "session"
	openAILoginCredentialUpdatedAtKey      = "updated_at"
	openAILoginCredentialAccessTokenKey    = "access_token"
	openAILoginCredentialRefreshTokenKey   = "refresh_token"
	openAILoginCredentialExpiresAtKey      = "expires_at"
	openAILoginCredentialClientIDKey       = "client_id"

	openAILoginExtraBackendEnabledKey = "openai_login_backend_enabled"
)

// OpenAILoginChallenge carries provider-specific state for an email OTP login flow.
// It intentionally stays generic so a future browser/Playwright implementation can
// add fields without changing the service boundary.
type OpenAILoginChallenge struct {
	ChallengeID string         `json:"challenge_id,omitempty"`
	State       string         `json:"state,omitempty"`
	SessionID   string         `json:"session_id,omitempty"`
	Email       string         `json:"email,omitempty"`
	Raw         map[string]any `json:"raw,omitempty"`
}

// OpenAILoginClient abstracts the OpenAI/ChatGPT email-login automation layer.
// Production implementations may drive a browser or an HTTP workflow; tests should
// inject a fake client.
type OpenAILoginClient interface {
	StartEmailLogin(ctx context.Context, email, proxyURL string, password ...*OpenAIAccountPasswordInput) (*OpenAILoginChallenge, error)
	ResendEmailOTP(ctx context.Context, challenge *OpenAILoginChallenge, proxyURL string) error
	SubmitEmailCode(ctx context.Context, challenge *OpenAILoginChallenge, code, proxyURL string) (*OpenAILoginSessionCredential, error)
	RefreshSession(ctx context.Context, credential *OpenAILoginSessionCredential, proxyURL string) (*OpenAILoginSessionCredential, error)
}

type openAILoginSession struct {
	ClientID         string // Binds direct OAuth login to its target client.
	OwnerID          int64
	Credential       *OpenAILoginSessionCredential
	LoginCredentials *openAILoginCredentials
	ID               string
	Email            string
	MailProviderID   int64
	MailboxID        int64
	ProxyID          *int64
	ProxyURL         string
	Challenge        *OpenAILoginChallenge
	Profile          *OpenAIAccountProfileInput
	Password         *OpenAIAccountPasswordInput
	ManualOTPCh      chan string // receives manually-submitted OTP while waiting for email OTP
	CreatedAt        time.Time
	ExpiresAt        time.Time
}

type openAILoginSessionStore struct {
	mu       sync.RWMutex
	sessions map[string]*openAILoginSession
	ttl      time.Duration
	now      func() time.Time
}

func newOpenAILoginSessionStore(ttl time.Duration) *openAILoginSessionStore {
	if ttl <= 0 {
		ttl = openAILoginSessionTTL
	}
	return &openAILoginSessionStore{
		sessions: make(map[string]*openAILoginSession),
		ttl:      ttl,
		now:      time.Now,
	}
}

func (s *openAILoginSessionStore) Set(session *openAILoginSession) {
	if s == nil || session == nil || strings.TrimSpace(session.ID) == "" {
		return
	}
	now := s.now()
	if session.CreatedAt.IsZero() {
		session.CreatedAt = now
	}
	if session.ExpiresAt.IsZero() {
		session.ExpiresAt = session.CreatedAt.Add(s.ttl)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(now)
	s.sessions[session.ID] = session
	id, expiresAt := session.ID, session.ExpiresAt
	time.AfterFunc(expiresAt.Sub(now), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if current := s.sessions[id]; current != nil && current.ExpiresAt.Equal(expiresAt) {
			delete(s.sessions, id)
		}
	})
}

func (s *openAILoginSessionStore) Get(id string) (*openAILoginSession, bool) {
	if s == nil {
		return nil, false
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, false
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(now)
	session, ok := s.sessions[id]
	if !ok || session == nil {
		return nil, false
	}
	if !session.ExpiresAt.IsZero() && !now.Before(session.ExpiresAt) {
		delete(s.sessions, id)
		return nil, false
	}
	return session, true
}

func (s *openAILoginSessionStore) Delete(id string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, strings.TrimSpace(id))
}

func (s *openAILoginSessionStore) cleanupLocked(now time.Time) {
	for id, session := range s.sessions {
		if session == nil || (!session.ExpiresAt.IsZero() && !now.Before(session.ExpiresAt)) {
			delete(s.sessions, id)
		}
	}
}

// OpenAILoginService coordinates email OTP login, mailbox lookup and account persistence.
type OpenAILoginService struct {
	accountRepo          AccountRepository
	groupRepo            GroupRepository
	providerRepo         MailCodeProviderRepository
	mailboxRepo          MailCodeMailboxRepository
	proxyRepo            ProxyRepository
	proxyResolver        *ProxyResolver
	fetcher              MailCodeFetcher
	loginClient          OpenAILoginClient
	loginToOAuthService  *OpenAILoginToOAuthService
	privacyClientFactory PrivacyClientFactory
	sessionStore         *openAILoginSessionStore
	now                  func() time.Time
	otpWaitTimeout       time.Duration
	manualOTPDelay       time.Duration
	loginSessionTTL      time.Duration
}

func NewOpenAILoginService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	providerRepo MailCodeProviderRepository,
	mailboxRepo MailCodeMailboxRepository,
	proxyRepo ProxyRepository,
	fetcher MailCodeFetcher,
	loginClient OpenAILoginClient,
) *OpenAILoginService {
	return newOpenAILoginService(accountRepo, groupRepo, providerRepo, mailboxRepo, proxyRepo, fetcher, loginClient, nil)
}

func newOpenAILoginService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	providerRepo MailCodeProviderRepository,
	mailboxRepo MailCodeMailboxRepository,
	proxyRepo ProxyRepository,
	fetcher MailCodeFetcher,
	loginClient OpenAILoginClient,
	privacyClientFactory PrivacyClientFactory,
) *OpenAILoginService {
	svc := &OpenAILoginService{
		accountRepo:          accountRepo,
		groupRepo:            groupRepo,
		providerRepo:         providerRepo,
		mailboxRepo:          mailboxRepo,
		proxyRepo:            proxyRepo,
		fetcher:              fetcher,
		loginClient:          loginClient,
		privacyClientFactory: privacyClientFactory,
		now:                  time.Now,
		otpWaitTimeout:       2 * time.Minute,
		manualOTPDelay:       OpenAIEmailOTPManualFallbackDelay,
		loginSessionTTL:      openAILoginSessionTTL,
	}
	svc.sessionStore = newOpenAILoginSessionStore(svc.loginSessionTTL)
	return svc
}

func (s *OpenAILoginService) SetProxyResolver(resolver *ProxyResolver) {
	s.proxyResolver = resolver
}

func (s *OpenAILoginService) Start(ctx context.Context, input OpenAILoginStartInput) (result *OpenAILoginStartResult, err error) {
	emitOpenAILoginServiceFlowPhase(ctx, "create", "start_login", "start openai login", map[string]string{"email": normalizeOpenAILoginEmail(input.Email)})
	defer func() {
		if err != nil {
			emitOpenAILoginServiceFlowError(ctx, "create", "start_login", err)
		}
	}()
	if s == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_SERVICE_NOT_CONFIGURED", "openai login service is not configured")
	}
	clientID := openaipkg.NormalizeWebOAuthClientID(input.ClientID)
	directOAuth := requiresOpenAIWebOAuthGrant(clientID)
	if s.loginClient == nil && !directOAuth {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_CLIENT_NOT_CONFIGURED", "openai login client is not configured")
	}

	loginCredentials, err := prepareOpenAILoginCredentials(ctx, s.accountRepo, nil, input.LoginMethod, input.Email, input.Password, input.TOTPSecret, input.TOTPMode)
	if err != nil {
		return nil, err
	}
	input.Email = loginCredentials.Email
	if loginCredentials.LoginMethod == OpenAILoginMethodPasswordTOTP {
		if !directOAuth {
			return s.startPasswordLogin(ctx, input, loginCredentials)
		}
		input.MailProviderID, input.MailboxID = 0, 0
		input.Password = &OpenAIAccountPasswordInput{Password: loginCredentials.Password}
	}
	var provider *MailCodeProvider
	var mailbox *MailCodeMailbox
	var email string
	var providerID int64
	var mailboxID int64

	if input.MailProviderID > 0 {
		provider, mailbox, err = s.resolveOpenAILoginMailbox(ctx, input.MailProviderID, input.MailboxID, input.Email, 0)
		if err != nil {
			return nil, err
		}
		email = normalizeOpenAILoginEmail(input.Email)
		providerID = provider.ID
		mailboxID = mailbox.ID
	} else {
		// Manual OTP mode: no mail provider, just use the email directly.
		email = normalizeOpenAILoginEmail(input.Email)
		if email == "" {
			return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_EMAIL_REQUIRED", "email is required")
		}
	}

	proxyURL, err := s.resolveOpenAILoginProxyURL(ctx, input.ProxyID)
	if err != nil {
		return nil, err
	}

	if directOAuth {
		id, err := generateOpenAILoginSessionID()
		if err != nil {
			return nil, err
		}
		expiresAt := s.currentTime().Add(s.loginSessionTTL)
		s.sessionStore.Set(&openAILoginSession{
			ID: id, OwnerID: openAILoginOwnerID(ctx), ClientID: clientID,
			Email: email, LoginCredentials: loginCredentials, MailProviderID: providerID, MailboxID: mailboxID,
			ProxyID: cloneInt64Ptr(input.ProxyID), ProxyURL: proxyURL,
			Profile: cloneOpenAIAccountProfileInput(input.Profile), Password: cloneOpenAIAccountPasswordInput(input.Password),
			CreatedAt: s.currentTime(), ExpiresAt: expiresAt,
		})
		return &OpenAILoginStartResult{LoginSessionID: id, Email: email, MailProviderID: providerID, MailboxID: mailboxID, ExpiresAt: expiresAt, Status: "pending_authorization"}, nil
	}

	startedAt := s.currentTime().Add(-openAILoginEmailOTPSinceLookback)
	challenge, err := s.loginClient.StartEmailLogin(ctx, email, proxyURL, input.Password)
	if err != nil {
		return nil, sanitizeOpenAILoginClientError("OPENAI_LOGIN_START_FAILED", "failed to start openai email login", err)
	}
	if challenge == nil {
		return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_START_FAILED", "openai login client returned no challenge")
	}
	if strings.TrimSpace(challenge.Email) == "" {
		challenge.Email = email
	}
	if challenge.Raw == nil {
		challenge.Raw = map[string]any{}
	}
	if input.Profile != nil {
		challenge.Raw["profile"] = input.Profile
	}
	if input.Password != nil {
		challenge.Raw["password"] = input.Password
	}

	sessionID, err := generateOpenAILoginSessionID()
	if err != nil {
		return nil, infraerrors.Newf(http.StatusInternalServerError, "OPENAI_LOGIN_SESSION_ID_FAILED", "failed to generate login session id: %v", err)
	}
	expiresAt := s.currentTime().Add(s.loginSessionTTL)

	session := &openAILoginSession{
		OwnerID:          openAILoginOwnerID(ctx),
		ID:               sessionID,
		LoginCredentials: loginCredentials,
		Email:            email,
		MailProviderID:   providerID,
		MailboxID:        mailboxID,
		ProxyID:          cloneInt64Ptr(input.ProxyID),
		ProxyURL:         proxyURL,
		Challenge:        challenge,
		Profile:          cloneOpenAIAccountProfileInput(input.Profile),
		Password:         cloneOpenAIAccountPasswordInput(input.Password),
		ManualOTPCh:      make(chan string, 1),
		CreatedAt:        startedAt,
		ExpiresAt:        expiresAt,
	}
	s.sessionStore.Set(session)

	return &OpenAILoginStartResult{
		LoginSessionID: sessionID,
		Email:          email,
		MailProviderID: providerID,
		MailboxID:      mailboxID,
		ExpiresAt:      expiresAt,
		Status:         openAILoginStatusCodeSent,
	}, nil
}

func (s *OpenAILoginService) CreateWithEmailOTP(ctx context.Context, input OpenAILoginCreateInput) (*Account, error) {
	emitOpenAILoginServiceFlowPhase(ctx, "create", "create_start", "create openai login account", map[string]string{"email": normalizeOpenAILoginEmail(input.Email)})
	flowProxyID := input.ProxyID
	if input.OAuthProxyID != nil {
		flowProxyID = input.OAuthProxyID
	}
	start, err := s.Start(ctx, OpenAILoginStartInput{
		ClientID:    input.ClientID,
		LoginMethod: input.LoginMethod, TOTPSecret: input.TOTPSecret, TOTPMode: input.TOTPMode,
		Email:          input.Email,
		MailProviderID: input.MailProviderID,
		MailboxID:      input.MailboxID,
		ProxyID:        flowProxyID,
		Profile:        input.Profile,
		Password:       input.Password,
	})
	if err != nil {
		return nil, err
	}
	account, err := s.complete(ctx, OpenAILoginCompleteInput{
		LoginSessionID: start.LoginSessionID,
		Name:           input.Name,
		ProxyID:        flowProxyID,
		ClientID:       input.ClientID,
		Concurrency:    input.Concurrency,
		Priority:       input.Priority,
		GroupIDs:       input.GroupIDs,
		Extra:          input.Extra,
		Profile:        input.Profile,
		Password:       input.Password,
	}, &input.ProxyID)
	if err != nil {
		return nil, err
	}

	emitOpenAILoginServiceFlowPhase(ctx, "create", "success", "saved openai login account", map[string]string{"account_id": fmt.Sprint(account.ID)})
	return account, nil
}

func (s *OpenAILoginService) Complete(ctx context.Context, input OpenAILoginCompleteInput) (*Account, error) {
	return s.complete(ctx, input, nil)
}

// accountProxyID overrides only a newly created account's final proxy; the login
// continues to use the session proxy, and matched accounts keep their own proxy.
func (s *OpenAILoginService) complete(ctx context.Context, input OpenAILoginCompleteInput, accountProxyID **int64) (account *Account, err error) {
	defer func() {
		if err != nil {
			emitOpenAILoginServiceFlowError(ctx, "create", "error", err)
		}
	}()
	if s == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_SERVICE_NOT_CONFIGURED", "openai login service is not configured")
	}
	if s.accountRepo == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_ACCOUNT_REPO_NOT_CONFIGURED", "account repository is not configured")
	}
	session, ok := s.sessionStore.Get(input.LoginSessionID)
	if !ok {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_SESSION_NOT_FOUND", "login session not found or expired")
	}

	if session.OwnerID != openAILoginOwnerID(ctx) {
		return nil, infraerrors.New(http.StatusForbidden, "OPENAI_LOGIN_SESSION_FORBIDDEN", "login session belongs to another administrator")
	}
	clientID := openaipkg.NormalizeWebOAuthClientID(input.ClientID)
	directOAuth := requiresOpenAIWebOAuthGrant(session.ClientID)
	if directOAuth {
		if strings.TrimSpace(input.ClientID) != "" && clientID != session.ClientID {
			return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_CLIENT_CHANGED", "oauth client cannot be changed after login has started")
		}
		clientID = session.ClientID
	}
	if !directOAuth && s.loginClient == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_CLIENT_NOT_CONFIGURED", "openai login client is not configured")
	}
	s.sessionStore.mu.Lock()
	if s.sessionStore.sessions[session.ID] != session {
		s.sessionStore.mu.Unlock()
		return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_SESSION_CONSUMED", "login session was already consumed")
	}
	delete(s.sessionStore.sessions, session.ID)
	s.sessionStore.mu.Unlock()
	var provider *MailCodeProvider
	var mailbox *MailCodeMailbox

	if session.MailProviderID > 0 {
		if s.fetcher == nil {
			return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_MAIL_FETCHER_NOT_CONFIGURED", "mail code fetcher is not configured")
		}
		provider, mailbox, err = s.validateMailBinding(ctx, session.MailProviderID, session.MailboxID, session.Email, 0)
		if err != nil {
			return nil, err
		}
	}

	proxyID := session.ProxyID
	proxyURL := session.ProxyURL
	if input.ProxyID != nil && !openAILoginProxyIDEqual(session.ProxyID, input.ProxyID) {
		return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_PROXY_CHANGED", "proxy cannot be changed after the login session has started; please restart openai login")
	}

	credential := session.Credential
	password := session.Password
	// A password login completed at Start keeps the password it authenticated with.
	passwordSubmittedAtCompletion := credential == nil && input.Password != nil && input.Password.Password != ""
	if passwordSubmittedAtCompletion {
		password = input.Password
	}
	var oauthIDToken, verifiedOAuthEmail, grantedRefreshToken string
	var createdPassword string
	if directOAuth {
		credential = &OpenAILoginSessionCredential{}
	}
	if credential == nil {
		otp, err := s.waitOpenAILoginEmailOTPWithRetry(ctx, "create", provider, mailbox, session.CreatedAt, session.Challenge, proxyURL, session)
		if err != nil {
			return nil, sanitizeOpenAILoginClientError("OPENAI_LOGIN_OTP_WAIT_FAILED", "failed to fetch openai email code", err)
		}
		code := ""
		if otp != nil {
			code = strings.TrimSpace(otp.Code)
		}
		if code == "" {
			return nil, infraerrors.New(http.StatusGatewayTimeout, "OPENAI_LOGIN_OTP_NOT_FOUND", "openai email code not found")
		}

		if session.Challenge != nil {
			if session.Challenge.Raw == nil {
				session.Challenge.Raw = map[string]any{}
			}
			profile := cloneOpenAIAccountProfileInput(input.Profile)
			if profile == nil {
				profile = cloneOpenAIAccountProfileInput(session.Profile)
			}
			if profile != nil {
				session.Challenge.Raw["profile"] = profile
			}
			if password != nil {
				session.Challenge.Raw["password"] = cloneOpenAIAccountPasswordInput(password)
			}
		}
		emitOpenAILoginServiceFlowPhase(ctx, "create", "account_save", "complete login and save account credential", nil)
		credential, err = s.loginClient.SubmitEmailCode(ctx, session.Challenge, code, proxyURL)
		if err != nil {
			return nil, sanitizeOpenAILoginClientError("OPENAI_LOGIN_COMPLETE_FAILED", "failed to complete openai email login", err)
		}
	}
	if credential == nil {
		return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_COMPLETE_FAILED", "openai login client returned no session credential")
	}
	if clientID == openaipkg.ChatGPTWebOAuthClientID {
		credential.ClientID = clientID
	}
	if !directOAuth {
		s.enrichOpenAILoginSessionCredential(ctx, credential, nil, proxyURL)
	}
	if requiresOpenAIWebOAuthGrant(clientID) {
		mailboxName := openAILoginMailboxNameFromEmail(session.Email)
		if mailbox != nil && strings.TrimSpace(mailbox.Mailbox) != "" {
			mailboxName = mailbox.Mailbox
		}
		profile := input.Profile
		if profile == nil {
			profile = session.Profile
		}
		loginCredentials := session.LoginCredentials
		if loginCredentials == nil {
			loginCredentials = &openAILoginCredentials{LoginMethod: OpenAILoginMethodEmailOTP}
		}
		browserCredential := credential
		if directOAuth {
			// OAuth owns its browser cookie jar; no ChatGPT Web session is required.
			browserCredential = nil
		}
		tokenInfo, exchangeErr := s.loginToOAuthService.authorizeAndExchangeOAuth(ctx, "create", OpenAIAuthURLInput{
			ProxyID: proxyID, Platform: PlatformOpenAI, AccountType: AccountTypeWeb, Mode: "oauth", ClientID: clientID,
		}, OpenAILoginToOAuthAuthorizeInput{
			CreatedPassword: &createdPassword,
			LoginMethod:     loginCredentials.LoginMethod, TOTPSecret: loginCredentials.TOTPSecret, TOTPMode: loginCredentials.TOTPMode, TOTPProvider: s.loginToOAuthService,
			Credential: browserCredential, ProxyURL: proxyURL, Email: session.Email,
			MailProviderID: session.MailProviderID, MailProvider: provider, MailboxID: session.MailboxID, Mailbox: mailboxName,
			Profile: profile, Password: cloneOpenAIAccountPasswordInput(password),
			WorkspaceSelector: s.loginToOAuthService, ManualOTPProvider: s.loginToOAuthService,
		})
		if exchangeErr != nil {
			return nil, exchangeErr
		}
		if err := applyOpenAILoginOAuthGrant(credential, tokenInfo, session.Email); err != nil {
			return nil, err
		}
		oauthIDToken, verifiedOAuthEmail, grantedRefreshToken = tokenInfo.IDToken, tokenInfo.verifiedEmail, tokenInfo.RefreshToken
	}
	now := s.currentTime()
	credentials := buildOpenAILoginAccountCredentials(credential, session.MailProviderID, session.MailboxID, session.Email, now)
	if oauthIDToken != "" {
		credentials["id_token"] = oauthIDToken
	}
	credentials["authorized_email"] = normalizeOpenAILoginEmail(session.Email)
	if !directOAuth {
		verifiedOAuthEmail = openAICompletedBrowserLoginEmail(credential, session.Email)
	}
	recordOpenAIAuthorizedIdentity(credentials, verifiedOAuthEmail, grantedRefreshToken)
	if session.LoginCredentials != nil {
		session.LoginCredentials.apply(credentials)
	}
	if passwordSubmittedAtCompletion {
		credentials["password"] = password.Password
	}
	if createdPassword != "" {
		credentials["password"] = createdPassword
	}
	extra := buildOpenAILoginAccountExtra(now)

	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = session.Email
	}
	newAccountProxyID := proxyID
	if accountProxyID != nil {
		newAccountProxyID = *accountProxyID
	}
	account = &Account{
		Name:               name,
		Platform:           PlatformOpenAI,
		Type:               openAILoginAccountType,
		Credentials:        credentials,
		Extra:              extra,
		ProxyID:            cloneInt64Ptr(newAccountProxyID),
		Concurrency:        input.Concurrency,
		Priority:           input.Priority,
		Status:             StatusActive,
		Schedulable:        true,
		AutoPauseOnExpired: true,
	}
	applyOpenAILoginImageSizeTiers(account, input.Extra)
	if account.Concurrency == 0 {
		account.Concurrency = 1
	}
	existing, err := findOpenAILoginIdentity(ctx, s.accountRepo, account)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		var tokenCache OpenAITokenCache
		if s.loginToOAuthService != nil {
			tokenCache = s.loginToOAuthService.tokenCache
		}
		return persistOpenAILoginRetryAccount(ctx, s.accountRepo, tokenCache, mergeOpenAILoginRetryAccount(existing, account))
	}
	if err := s.accountRepo.Create(ctx, account); err != nil {
		return nil, fmt.Errorf("create openai login account: %w", err)
	}
	if len(input.GroupIDs) > 0 {
		if err := s.validateGroupIDsExist(ctx, input.GroupIDs); err != nil {
			s.rollbackCreatedOpenAILoginAccount(ctx, account.ID)
			return nil, err
		}
		if err := s.accountRepo.BindGroups(ctx, account.ID, input.GroupIDs); err != nil {
			s.rollbackCreatedOpenAILoginAccount(ctx, account.ID)
			return nil, fmt.Errorf("bind groups: %w", err)
		}
		account.GroupIDs = append([]int64(nil), input.GroupIDs...)
	}
	s.sessionStore.Delete(input.LoginSessionID)
	return account, nil
}

func (s *OpenAILoginService) manualOTPFallbackDelay() time.Duration {
	if s != nil && s.manualOTPDelay != 0 {
		if s.manualOTPDelay < 0 {
			return 0
		}
		return s.manualOTPDelay
	}
	return OpenAIEmailOTPManualFallbackDelay
}

func (s *OpenAILoginService) waitOpenAILoginEmailOTPWithRetry(ctx context.Context, flow string, provider *MailCodeProvider, mailbox *MailCodeMailbox, since time.Time, challenge *OpenAILoginChallenge, proxyURL string, session *openAILoginSession) (*MailCodeOTPResult, error) {
	// If no provider is configured, use manual OTP flow immediately.
	if provider == nil {
		return s.waitManualOTP(ctx, flow, session)
	}
	if session.ManualOTPCh == nil {
		session.ManualOTPCh = make(chan string, 1)
	}
	mailboxName := ""
	if mailbox != nil {
		mailboxName = mailbox.Mailbox
	}
	attemptSince := since
	var lastErr error
	for attempt := 1; attempt <= 2; attempt++ {
		emitOpenAILoginServiceFlowPhase(ctx, flow, "wait_otp", "wait for openai email otp", map[string]string{"mailbox": mailboxName, "attempt": fmt.Sprint(attempt)})
		otpCtx, cancel := context.WithTimeout(ctx, s.otpWaitTimeout)
		otp, err := s.waitOpenAILoginEmailOTPOrManual(otpCtx, flow, provider, mailboxName, attemptSince, session)
		cancel()
		if err == nil && otp != nil && strings.TrimSpace(otp.Code) != "" {
			return otp, nil
		}
		if err != nil {
			if IsTerminalMailCodeError(err) || ctx.Err() != nil || infraerrors.Reason(err) == "OPENAI_LOGIN_CANCELLED" || infraerrors.Reason(err) == "OPENAI_LOGIN_INTERACTION_EXPIRED" {
				return nil, err
			}
			lastErr = err
		}
		if attempt == 2 {
			break
		}
		resendSince := s.currentTime().Add(-openAILoginEmailOTPSinceLookback)
		emitOpenAILoginServiceFlowPhase(ctx, flow, "resend_otp", "resend openai email otp", map[string]string{"mailbox": mailboxName, "attempt": fmt.Sprint(attempt + 1)})
		if err := s.loginClient.ResendEmailOTP(ctx, challenge, proxyURL); err != nil {
			return nil, err
		}
		attemptSince = resendSince
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, nil
}

type openAILoginOTPWaitResult struct {
	otp *MailCodeOTPResult
	err error
}

func (s *OpenAILoginService) waitOpenAILoginEmailOTPOrManual(ctx context.Context, flow string, provider *MailCodeProvider, mailboxName string, since time.Time, session *openAILoginSession) (*MailCodeOTPResult, error) {
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	fetchCh := make(chan openAILoginOTPWaitResult, 1)
	manualCh := make(chan openAILoginOTPWaitResult, 1)
	go func() {
		otp, err := s.fetcher.WaitForOpenAICode(waitCtx, provider, mailboxName, since)
		fetchCh <- openAILoginOTPWaitResult{otp: otp, err: err}
	}()
	go func() {
		delay := s.manualOTPFallbackDelay()
		if delay > 0 {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-waitCtx.Done():
				return
			}
		}
		result, err := waitOpenAILoginInteraction(context.WithValue(waitCtx, openAILoginMailboxContextKey{}, mailboxName), "email_otp", nil, nil, s.otpWaitTimeout, session.ID)
		if err != nil {
			manualCh <- openAILoginOTPWaitResult{err: err}
			return
		}
		manualCh <- openAILoginOTPWaitResult{otp: &MailCodeOTPResult{Code: result.(string)}}
	}()
	for {
		select {
		case result := <-fetchCh:
			if IsTerminalMailCodeError(result.err) {
				return nil, result.err
			}
			if result.err == nil && result.otp != nil && strings.TrimSpace(result.otp.Code) != "" {
				return result.otp, nil
			}
			fetchCh = nil
		case result := <-manualCh:
			return result.otp, result.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (s *OpenAILoginService) waitManualOTP(ctx context.Context, flow string, session *openAILoginSession) (*MailCodeOTPResult, error) {
	result, err := waitOpenAILoginInteraction(ctx, "email_otp", nil, nil, s.otpWaitTimeout, session.ID)
	if err != nil {
		return nil, err
	}
	return &MailCodeOTPResult{Code: result.(string)}, nil
}
func (s *OpenAILoginService) SubmitManualOTP(sessionID, code string) error {
	return SubmitOpenAILoginOTP(context.Background(), OpenAILoginSubmitOTPInput{SessionID: sessionID, Code: code})
}

func (s *OpenAILoginService) Refresh(ctx context.Context, input OpenAILoginRefreshInput) (*Account, error) {
	if s == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_SERVICE_NOT_CONFIGURED", "openai login service is not configured")
	}
	if s.accountRepo == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_ACCOUNT_REPO_NOT_CONFIGURED", "account repository is not configured")
	}
	if s.loginClient == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_CLIENT_NOT_CONFIGURED", "openai login client is not configured")
	}
	if input.AccountID <= 0 {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_ACCOUNT_ID_REQUIRED", "account_id is required")
	}
	account, err := s.accountRepo.GetByID(ctx, input.AccountID)
	if err != nil {
		return nil, fmt.Errorf("get account: %w", err)
	}
	if account == nil || !IsOpenAIWebAccount(account) {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_ACCOUNT", "account is not an OpenAI Web account")
	}

	providerID, mailboxID, email, err := s.resolveRefreshMailBinding(ctx, account, input)
	if err != nil {
		return nil, err
	}
	if providerID > 0 {
		if _, _, err := s.validateMailBinding(ctx, providerID, mailboxID, email, account.ID); err != nil {
			return nil, err
		}
	}
	proxyID := account.ProxyID
	if input.ProxyID != nil {
		proxyID = cloneInt64Ptr(input.ProxyID)
	}
	proxyURL, err := s.resolveOpenAILoginProxyURL(ctx, proxyID)
	if err != nil {
		return nil, err
	}

	currentCredential, err := OpenAIWebSessionCredentialFromAccount(account)
	if err != nil {
		return nil, err
	}
	previousCredentials := cloneOpenAIWebCredentials(account.Credentials)
	credential, err := s.loginClient.RefreshSession(ctx, currentCredential, proxyURL)
	if err != nil {
		if isOpenAILoginDeactivatedError(err) {
			errMsg := fmt.Sprintf("Account deactivated: %v", err)
			_ = s.accountRepo.SetError(ctx, account.ID, errMsg)
		}
		return nil, sanitizeOpenAILoginClientError("OPENAI_LOGIN_REFRESH_FAILED", "failed to refresh openai login session", err)
	}
	if credential == nil {
		return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_REFRESH_FAILED", "openai login client returned no session credential")
	}
	s.enrichOpenAILoginSessionCredential(ctx, credential, account.Credentials, proxyURL)

	now := s.currentTime()
	account.Type = AccountTypeWeb
	authorizedEmail := openAILoginAuthorizedEmail(account)
	refreshedCredentials := buildOpenAILoginAccountCredentials(credential, providerID, mailboxID, email, now)
	delete(refreshedCredentials, "authorized_email")
	if refreshedEmail := openAILoginAuthorizedEmail(&Account{Credentials: refreshedCredentials}); refreshedEmail != "" {
		if authorizedEmail != "" && refreshedEmail != authorizedEmail {
			return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_IDENTITY_CHANGED", "refreshed session identity does not match the authorized account")
		}
		authorizedEmail = refreshedEmail
	}
	if credential.PlanType != "" && credential.PlanType != stringCredential(account.Credentials, "chatgpt_plan_type") && credential.SubscriptionExpiresAt == "" {
		delete(account.Credentials, "subscription_expires_at")
	}
	verifiedEmail := normalizeOpenAILoginEmail(credential.AuthorizedEmail)
	if authorizedEmail != "" && authorizedEmail != verifiedEmail {
		verifiedEmail = ""
	}
	account.Credentials = MergeCredentials(account.Credentials, refreshedCredentials)
	if authorizedEmail != "" {
		account.Credentials["authorized_email"] = authorizedEmail
	} else {
		delete(account.Credentials, "authorized_email")
	}
	RecordOpenAIAuthorizedIdentity(account.Credentials, verifiedEmail)
	if method, ok := previousCredentials["login_method"]; ok {
		account.Credentials["login_method"] = method
	}
	account.ProxyID = proxyID
	mergeAccountExtra(account, buildOpenAILoginAccountExtra(now))
	if err := compareAndSwapOpenAILoginAccount(ctx, s.accountRepo, account, previousCredentials); err != nil {
		return nil, fmt.Errorf("update openai login account: %w", err)
	}
	return account, nil
}

func cloneOpenAIAccountProfileInput(input *OpenAIAccountProfileInput) *OpenAIAccountProfileInput {
	if input == nil {
		return nil
	}
	return &OpenAIAccountProfileInput{
		Name:      strings.TrimSpace(input.Name),
		Birthdate: strings.TrimSpace(input.Birthdate),
	}
}

func cloneOpenAIAccountPasswordInput(input *OpenAIAccountPasswordInput) *OpenAIAccountPasswordInput {
	if input == nil {
		return nil
	}
	return &OpenAIAccountPasswordInput{Password: input.Password}
}

func (s *OpenAILoginService) validateMailBinding(ctx context.Context, providerID, mailboxID int64, email string, allowedAccountID int64) (*MailCodeProvider, *MailCodeMailbox, error) {
	return s.resolveOpenAILoginMailbox(ctx, providerID, mailboxID, email, allowedAccountID)
}

func (s *OpenAILoginService) resolveOpenAILoginMailbox(ctx context.Context, providerID, mailboxID int64, email string, allowedAccountID int64) (*MailCodeProvider, *MailCodeMailbox, error) {
	return resolveOpenAILoginMailBinding(ctx, s.providerRepo, s.mailboxRepo, providerID, mailboxID, email, allowedAccountID)
}

func resolveOpenAILoginMailBinding(ctx context.Context, providerRepo MailCodeProviderRepository, mailboxRepo MailCodeMailboxRepository, providerID, mailboxID int64, email string, allowedAccountID int64) (*MailCodeProvider, *MailCodeMailbox, error) {
	if providerRepo == nil || mailboxRepo == nil {
		return nil, nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_MAIL_REPO_NOT_CONFIGURED", "mail code repositories are not configured")
	}
	if providerID <= 0 {
		return nil, nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_MAIL_PROVIDER_REQUIRED", "mail_provider_id is required")
	}
	inputEmail := normalizeOpenAILoginEmail(email)
	if inputEmail == "" {
		return nil, nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_EMAIL_REQUIRED", "email is required")
	}
	provider, err := providerRepo.GetByID(ctx, providerID)
	if err != nil {
		return nil, nil, fmt.Errorf("get mail provider: %w", err)
	}
	if provider == nil {
		return nil, nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_MAIL_PROVIDER_NOT_FOUND", "mail provider not found")
	}
	if !provider.Enabled {
		return nil, nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_MAIL_PROVIDER_DISABLED", "mail provider is disabled")
	}
	var mailbox *MailCodeMailbox
	if mailboxID > 0 || MailCodeProviderRequiresCredentials(provider.Type) {
		if mailboxID > 0 {
			mailbox, err = mailboxRepo.GetByProviderAndID(ctx, providerID, mailboxID)
		} else {
			mailbox, err = mailboxRepo.GetByProviderAndEmail(ctx, providerID, inputEmail)
		}
		if err != nil && !errors.Is(err, ErrMailCodeMailboxNotFound) {
			return nil, nil, fmt.Errorf("get mailbox: %w", err)
		}
		if errors.Is(err, ErrMailCodeMailboxNotFound) || mailbox == nil {
			return nil, nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_MAILBOX_NOT_FOUND", "mailbox not found")
		}
	} else {
		mailbox, err = createOrReuseOpenAILoginMailbox(ctx, mailboxRepo, providerID, inputEmail)
		if err != nil {
			return nil, nil, err
		}
	}
	if err := validateResolvedOpenAILoginMailbox(provider, mailbox, inputEmail, allowedAccountID); err != nil {
		return nil, nil, err
	}
	if MailCodeProviderRequiresCredentials(provider.Type) {
		mailbox.Mailbox = normalizeOpenAILoginEmail(mailbox.Email)
	} else if strings.TrimSpace(mailbox.Mailbox) == "" {
		mailbox.Mailbox = openAILoginMailboxNameFromEmail(inputEmail)
	}
	return provider, mailbox, nil
}

func createOrReuseOpenAILoginMailbox(ctx context.Context, repo MailCodeMailboxRepository, providerID int64, inputEmail string) (*MailCodeMailbox, error) {
	mailbox, err := findReusableOpenAILoginMailbox(ctx, repo, providerID, inputEmail)
	if err == nil {
		return mailbox, nil
	}
	if !errors.Is(err, ErrMailCodeMailboxNotFound) {
		return nil, err
	}

	mailbox = &MailCodeMailbox{
		ProviderID: providerID,
		Email:      inputEmail,
		Mailbox:    openAILoginMailboxNameFromEmail(inputEmail),
		Status:     MailCodeMailboxStatusActive,
		Metadata:   map[string]any{},
	}
	if err := repo.Create(ctx, mailbox); err != nil {
		if errors.Is(err, ErrMailCodeMailboxAlreadyExists) {
			if existing, lookupErr := findReusableOpenAILoginMailbox(ctx, repo, providerID, inputEmail); lookupErr == nil {
				return existing, nil
			}
		}
		return nil, fmt.Errorf("create mailbox: %w", err)
	}
	return mailbox, nil
}

func findReusableOpenAILoginMailbox(ctx context.Context, repo MailCodeMailboxRepository, providerID int64, inputEmail string) (*MailCodeMailbox, error) {
	mailbox, err := repo.GetByProviderAndEmail(ctx, providerID, inputEmail)
	if err == nil {
		return mailbox, nil
	}
	if !errors.Is(err, ErrMailCodeMailboxNotFound) {
		return nil, fmt.Errorf("get mailbox by email: %w", err)
	}

	mailboxName := openAILoginMailboxNameFromEmail(inputEmail)
	mailbox, err = repo.GetByProviderAndMailbox(ctx, providerID, mailboxName)
	if err == nil {
		return mailbox, nil
	}
	if !errors.Is(err, ErrMailCodeMailboxNotFound) {
		return nil, fmt.Errorf("get mailbox by name: %w", err)
	}
	return nil, ErrMailCodeMailboxNotFound
}

func validateResolvedOpenAILoginMailbox(provider *MailCodeProvider, mailbox *MailCodeMailbox, inputEmail string, allowedAccountID int64) error {
	if mailbox == nil {
		return infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_MAILBOX_NOT_FOUND", "mailbox not found")
	}
	if normalizeOpenAILoginEmail(inputEmail) == "" {
		return infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_EMAIL_REQUIRED", "email is required")
	}
	if provider != nil && MailCodeProviderRequiresCredentials(provider.Type) {
		if mailbox.ProviderID != provider.ID {
			return infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_MAILBOX_PROVIDER_MISMATCH", "mailbox does not belong to the selected provider")
		}
		if mailbox.Status != MailCodeMailboxStatusActive {
			return infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_MAILBOX_DISABLED", "mailbox is not active")
		}
		if normalizeOpenAILoginEmail(mailbox.Email) != normalizeOpenAILoginEmail(inputEmail) {
			return infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_MAILBOX_EMAIL_MISMATCH", "mailbox email does not match login email")
		}
		if mailbox.BoundAccountID != nil && (allowedAccountID <= 0 || *mailbox.BoundAccountID != allowedAccountID) {
			return infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_MAILBOX_ALREADY_BOUND", "mailbox is bound to another account")
		}
		if !MailCodeMailboxCredentialsConfigured(provider.Type, mailbox.Credentials) {
			return NewTerminalMailCodeError("MAIL_CODE_CREDENTIALS_REQUIRED", "mailbox credentials are not configured")
		}
		return nil
	}
	if mailbox.Status != "" && mailbox.Status != MailCodeMailboxStatusActive {
		return infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_MAILBOX_DISABLED", "mailbox is not active")
	}
	expectedMailboxName := strings.TrimSpace(openAILoginMailboxNameFromEmail(inputEmail))
	actualMailboxName := strings.TrimSpace(mailbox.Mailbox)
	if expectedMailboxName != "" && actualMailboxName != "" && !strings.EqualFold(actualMailboxName, expectedMailboxName) {
		return infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_MAILBOX_EMAIL_MISMATCH", "mailbox name does not match login email")
	}
	return nil
}

func (s *OpenAILoginService) ReauthorizeWithEmailOTP(ctx context.Context, input OpenAILoginReauthorizeInput) (*Account, error) {
	if s == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_SERVICE_NOT_CONFIGURED", "openai login service is not configured")
	}
	if s.accountRepo == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_ACCOUNT_REPO_NOT_CONFIGURED", "account repository is not configured")
	}
	if input.AccountID <= 0 {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_ACCOUNT_ID_REQUIRED", "account_id is required")
	}
	account, err := s.accountRepo.GetByID(ctx, input.AccountID)
	if err != nil {
		return nil, fmt.Errorf("get account: %w", err)
	}
	if !IsOpenAIWebAccount(account) || account.ID != input.AccountID || account.IsShadow() {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_ACCOUNT", "account is not an OpenAI Web account")
	}

	previousIdentityEmail := openAILoginAuthorizedEmail(account)
	ctx = WithOpenAILoginAccount(ctx, account.ID)
	loginCredentials, err := prepareOpenAILoginCredentials(ctx, s.accountRepo, account, input.LoginMethod, input.Email, input.Password, input.TOTPSecret, input.TOTPMode)
	if err != nil {
		return nil, err
	}
	input.Email = loginCredentials.Email
	providerID, mailboxID, email := s.resolveReauthorizeMailBindingDefaults(account, input)
	if loginCredentials.LoginMethod == OpenAILoginMethodPasswordTOTP {
		providerID, mailboxID = 0, 0
	}

	var provider *MailCodeProvider
	var mailbox *MailCodeMailbox

	if providerID > 0 {
		if s.fetcher == nil {
			return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_MAIL_FETCHER_NOT_CONFIGURED", "mail code fetcher is not configured")
		}
		provider, mailbox, err = s.resolveOpenAILoginMailbox(ctx, providerID, mailboxID, email, account.ID)
		if err != nil {
			return nil, err
		}
		email = normalizeOpenAILoginEmail(email)
	} else {
		// Manual OTP mode
		email = normalizeOpenAILoginEmail(email)
		if email == "" {
			return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_EMAIL_REQUIRED", "email is required")
		}
	}

	accountProxyID := account.ProxyID
	if input.ProxyID != nil {
		accountProxyID = cloneInt64Ptr(input.ProxyID)
	}
	flowProxyID := accountProxyID
	if input.OAuthProxyID != nil {
		flowProxyID = cloneInt64Ptr(input.OAuthProxyID)
	}
	proxyURL, err := s.resolveOpenAILoginProxyURL(ctx, flowProxyID)
	if err != nil {
		return nil, err
	}

	clientID := strings.TrimSpace(input.ClientID)
	if clientID == "" {
		clientID = OpenAIWebClientIDFromAccount(account)
	}
	clientID = openaipkg.NormalizeWebOAuthClientID(clientID)
	directOAuth := requiresOpenAIWebOAuthGrant(clientID)
	if !directOAuth && s.loginClient == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_CLIENT_NOT_CONFIGURED", "openai login client is not configured")
	}
	var credential *OpenAILoginSessionCredential
	var oauthIDToken, verifiedOAuthEmail, grantedRefreshToken string
	if directOAuth {
		credential = &OpenAILoginSessionCredential{}
	} else if loginCredentials.LoginMethod == OpenAILoginMethodPasswordTOTP {
		credential, err = s.passwordLogin(ctx, loginCredentials, proxyURL)
		if err != nil {
			return nil, err
		}
	} else {
		startedAt := s.currentTime().Add(-openAILoginEmailOTPSinceLookback)
		challenge, err := s.loginClient.StartEmailLogin(ctx, email, proxyURL)
		if err != nil {
			return nil, sanitizeOpenAILoginClientError("OPENAI_LOGIN_START_FAILED", "failed to start openai email login", err)
		}
		if challenge == nil {
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_START_FAILED", "openai login client returned no challenge")
		}
		if strings.TrimSpace(challenge.Email) == "" {
			challenge.Email = email
		}

		// Create a temporary session for manual OTP support during reauthorize.
		sessionID, _ := generateOpenAILoginSessionID()
		session := &openAILoginSession{
			OwnerID:        openAILoginOwnerID(ctx),
			ID:             sessionID,
			Email:          email,
			MailProviderID: providerID,
			MailboxID:      mailboxID,
			ProxyID:        flowProxyID,
			ProxyURL:       proxyURL,
			Challenge:      challenge,
			ManualOTPCh:    make(chan string, 1),
			CreatedAt:      startedAt,
			ExpiresAt:      s.currentTime().Add(s.loginSessionTTL),
		}
		s.sessionStore.Set(session)
		defer s.sessionStore.Delete(sessionID)

		otp, err := s.waitOpenAILoginEmailOTPWithRetry(ctx, "reauthorize", provider, mailbox, startedAt, challenge, proxyURL, session)
		if err != nil {
			return nil, sanitizeOpenAILoginClientError("OPENAI_LOGIN_OTP_WAIT_FAILED", "failed to fetch openai email code", err)
		}
		code := ""
		if otp != nil {
			code = strings.TrimSpace(otp.Code)
		}
		if code == "" {
			return nil, infraerrors.New(http.StatusGatewayTimeout, "OPENAI_LOGIN_OTP_NOT_FOUND", "openai email code not found")
		}

		credential, err = s.loginClient.SubmitEmailCode(ctx, challenge, code, proxyURL)
		if err != nil {
			return nil, sanitizeOpenAILoginClientError("OPENAI_LOGIN_COMPLETE_FAILED", "failed to complete openai email login", err)
		}
	}
	if credential == nil {
		return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_COMPLETE_FAILED", "openai login client returned no session credential")
	}
	if clientID == openaipkg.ChatGPTWebOAuthClientID {
		credential.ClientID = clientID
	}
	if requiresOpenAIWebOAuthGrant(clientID) {
		browserCredential := credential
		if directOAuth {
			browserCredential = nil
		} else {
			s.enrichOpenAILoginSessionCredential(ctx, credential, nil, proxyURL)
		}
		mailboxName := openAILoginMailboxNameFromEmail(email)
		if mailbox != nil && strings.TrimSpace(mailbox.Mailbox) != "" {
			mailboxName = mailbox.Mailbox
		}
		tokenInfo, err := s.loginToOAuthService.authorizeAndExchangeOAuth(ctx, "reauthorize", OpenAIAuthURLInput{
			ProxyID: flowProxyID, Platform: PlatformOpenAI, AccountType: AccountTypeWeb, Mode: "oauth", ClientID: clientID,
		}, OpenAILoginToOAuthAuthorizeInput{
			LoginMethod: loginCredentials.LoginMethod, Password: &OpenAIAccountPasswordInput{Password: loginCredentials.Password}, TOTPSecret: loginCredentials.TOTPSecret, TOTPMode: loginCredentials.TOTPMode, TOTPProvider: s.loginToOAuthService,
			Credential: browserCredential, ProxyURL: proxyURL, Email: email,
			MailProviderID: providerID, MailProvider: provider, MailboxID: mailboxID, Mailbox: mailboxName,
			WorkspaceSelector: s.loginToOAuthService, ManualOTPProvider: s.loginToOAuthService,
		})
		if err != nil {
			return nil, err
		}
		if err := applyOpenAILoginOAuthGrant(credential, tokenInfo, email); err != nil {
			return nil, err
		}
		oauthIDToken, verifiedOAuthEmail, grantedRefreshToken = tokenInfo.IDToken, tokenInfo.verifiedEmail, tokenInfo.RefreshToken
	}
	// Identity metadata and refresh tokens may only be reused for the same email.
	identityChanged := previousIdentityEmail != normalizeOpenAILoginEmail(email) || openAILoginMetadataIdentityChanged(account.Credentials, email, credential.ChatGPTAccountID, credential.ChatGPTUserID)
	existingCredentials := account.Credentials
	if identityChanged {
		existingCredentials = nil
	}
	if !directOAuth {
		s.enrichOpenAILoginSessionCredential(ctx, credential, existingCredentials, proxyURL)
	} else {
		preserveOpenAILoginSubscription(credential, existingCredentials)
	}
	if !identityChanged && strings.TrimSpace(credential.RefreshToken) == "" && strings.TrimSpace(credential.ClientID) == OpenAIWebClientIDFromAccount(account) {
		credential.RefreshToken = OpenAIWebRefreshTokenFromAccount(account)
	}
	if strings.TrimSpace(credential.AccessToken) == "" {
		return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_LOGIN_COMPLETE_FAILED", "openai login returned no access token")
	}
	previous := account
	account = cloneOpenAIWebOAuthAuthorizationAccount(account)
	now := s.currentTime()
	finalMailboxID := mailboxID
	if mailbox != nil {
		finalMailboxID = mailbox.ID
	}
	account.Type = AccountTypeWeb
	// Never retain a refresh token (including its nested session copy) from another client.
	if identityChanged || directOAuth {
		for _, key := range []string{"refresh_token", "id_token", "expires_at", "chatgpt_account_id", "chatgpt_user_id", "organization_id", "plan_type", "chatgpt_plan_type", "subscription_expires_at", "session", "cookie_header", "cookies", "session_token", "has_refresh_token"} {
			if key == "plan_type" && !identityChanged {
				continue // Preserve the administrator's plan override for the same identity.
			}
			delete(account.Credentials, key)
		}
	}
	if identityChanged || strings.TrimSpace(credential.ClientID) != OpenAIWebClientIDFromAccount(previous) {
		delete(account.Credentials, openAILoginCredentialRefreshTokenKey)
		delete(account.Credentials, "id_token")
	}
	if credential.PlanType != "" && credential.PlanType != stringCredential(account.Credentials, "chatgpt_plan_type") && credential.SubscriptionExpiresAt == "" {
		delete(account.Credentials, "subscription_expires_at")
	}
	account.Credentials = MergeCredentials(account.Credentials, buildOpenAILoginAccountCredentials(credential, providerID, finalMailboxID, email, now))
	if oauthIDToken != "" {
		account.Credentials["id_token"] = oauthIDToken
	}
	account.Credentials["login_method"] = loginCredentials.LoginMethod
	account.Credentials["authorized_email"] = normalizeOpenAILoginEmail(email)
	if !directOAuth {
		verifiedOAuthEmail = openAICompletedBrowserLoginEmail(credential, email)
	}
	recordOpenAIAuthorizedIdentity(account.Credentials, verifiedOAuthEmail, grantedRefreshToken)
	account.ProxyID = accountProxyID
	var tokenCache OpenAITokenCache
	if s.loginToOAuthService != nil {
		tokenCache = s.loginToOAuthService.tokenCache
	}
	writer := NewOpenAIWebOAuthAuthorizationService(s.accountRepo, nil, tokenCache)
	return writer.persistAccount(ctx, previous, account, buildOpenAILoginAccountExtra(now))
}

func requiresOpenAIWebOAuthGrant(clientID string) bool {
	return clientID == openaipkg.WebOAuthClientID || clientID == openaipkg.ExcelWebOAuthClientID
}

func applyOpenAILoginOAuthGrant(credential *OpenAILoginSessionCredential, tokenInfo *OpenAITokenInfo, email string) error {
	if tokenInfo == nil || strings.TrimSpace(tokenInfo.AccessToken) == "" {
		return infraerrors.New(http.StatusBadGateway, OpenAILoginToOAuthTokenExchangeFailedReason, "openai oauth exchange returned no access token")
	}
	tokenEmail := normalizeOpenAILoginEmail(tokenInfo.Email)
	tokenUserID := strings.TrimSpace(tokenInfo.ChatGPTUserID)
	loginUserID := strings.TrimSpace(credential.ChatGPTUserID)
	if (tokenEmail != "" && tokenEmail != normalizeOpenAILoginEmail(email)) ||
		(tokenUserID != "" && loginUserID != "" && tokenUserID != loginUserID) {
		return infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_OAUTH_IDENTITY_MISMATCH", "openai oauth identity does not match the login session")
	}
	if credential.ChatGPTAccountID != "" && tokenInfo.ChatGPTAccountID != "" && credential.ChatGPTAccountID != tokenInfo.ChatGPTAccountID {
		credential.PlanType = ""
		credential.SubscriptionExpiresAt = ""
		credential.OrganizationID = ""
	}
	credential.AccessToken = tokenInfo.AccessToken
	credential.RefreshToken = tokenInfo.RefreshToken
	credential.ClientID = tokenInfo.ClientID
	credential.ExpiresAt = time.Unix(tokenInfo.ExpiresAt, 0).UTC().Format(time.RFC3339)
	setStringIfNotEmpty(&credential.ChatGPTAccountID, tokenInfo.ChatGPTAccountID)
	setStringIfNotEmpty(&credential.ChatGPTUserID, tokenInfo.ChatGPTUserID)
	setStringIfNotEmpty(&credential.OrganizationID, tokenInfo.OrganizationID)
	if tokenInfo.PlanType != "" && credential.PlanType != "" && tokenInfo.PlanType != credential.PlanType {
		credential.SubscriptionExpiresAt = ""
	}
	setStringIfNotEmpty(&credential.PlanType, tokenInfo.PlanType)
	setStringIfNotEmpty(&credential.SubscriptionExpiresAt, tokenInfo.SubscriptionExpiresAt)
	return nil
}

func (s *OpenAILoginService) rollbackCreatedOpenAILoginAccount(ctx context.Context, accountID int64) {
	if s.accountRepo != nil {
		_ = s.accountRepo.Delete(ctx, accountID)
	}
}

func (s *OpenAILoginService) resolveReauthorizeMailBindingDefaults(account *Account, input OpenAILoginReauthorizeInput) (providerID, mailboxID int64, email string) {
	providerID = input.MailProviderID
	if providerID <= 0 {
		providerID = account.GetCredentialAsInt64(openAILoginCredentialMailProviderIDKey)
	}
	storedEmail := normalizeOpenAILoginEmail(account.GetCredential(openAILoginCredentialEmailKey))
	email = normalizeOpenAILoginEmail(input.Email)
	if email == "" {
		email = storedEmail
	}
	if input.MailboxID != nil {
		mailboxID = *input.MailboxID
	} else if email != "" && email == storedEmail {
		mailboxID = account.GetCredentialAsInt64(openAILoginCredentialMailboxIDKey)
	}
	return providerID, mailboxID, email
}

func (s *OpenAILoginService) resolveRefreshMailBinding(ctx context.Context, account *Account, input OpenAILoginRefreshInput) (int64, int64, string, error) {
	providerID := account.GetCredentialAsInt64(openAILoginCredentialMailProviderIDKey)
	mailboxID := account.GetCredentialAsInt64(openAILoginCredentialMailboxIDKey)
	email := normalizeOpenAILoginEmail(account.GetCredential(openAILoginCredentialEmailKey))
	if input.MailProviderID != nil {
		providerID = *input.MailProviderID
	}
	if input.MailboxID != nil {
		mailboxID = *input.MailboxID
	}
	if (mailboxID <= 0 || providerID <= 0 || email == "") && s.mailboxRepo != nil {
		if mailbox, err := s.mailboxRepo.GetByBoundAccountID(ctx, account.ID); err == nil && mailbox != nil {
			if providerID <= 0 {
				providerID = mailbox.ProviderID
			}
			if mailboxID <= 0 {
				mailboxID = mailbox.ID
			}
			if email == "" {
				email = normalizeOpenAILoginEmail(mailbox.Email)
			}
		}
	}
	if providerID <= 0 && mailboxID <= 0 && email != "" && account.GetCredential("login_method") == OpenAILoginMethodPasswordTOTP {
		return 0, 0, email, nil
	}
	if providerID <= 0 {
		return 0, 0, "", infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_MAIL_PROVIDER_REQUIRED", "mail_provider_id is required")
	}
	if mailboxID <= 0 {
		return 0, 0, "", infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_MAILBOX_REQUIRED", "mailbox_id is required")
	}
	if email == "" {
		return 0, 0, "", infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_EMAIL_REQUIRED", "email is required")
	}
	return providerID, mailboxID, email, nil
}

func (s *OpenAILoginService) resolveOpenAILoginProxyURL(ctx context.Context, proxyID *int64) (string, error) {
	if proxyID == nil {
		return "", nil
	}
	if *proxyID <= 0 {
		return "", infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_PROXY_NOT_FOUND", "proxy not found")
	}
	if s.proxyRepo == nil {
		return "", infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_PROXY_REPO_NOT_CONFIGURED", "proxy repository is not configured")
	}
	proxy, err := s.proxyRepo.GetByID(ctx, *proxyID)
	if err != nil {
		return "", infraerrors.Newf(http.StatusBadRequest, "OPENAI_LOGIN_PROXY_NOT_FOUND", "proxy not found: %v", err)
	}
	if proxy == nil {
		return "", infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_PROXY_NOT_FOUND", "proxy not found")
	}
	proxyURL, err := ResolveAccountProxyURL(ctx, s.proxyResolver, &Account{ProxyID: proxyID, Proxy: proxy}, "https://auth.openai.com")
	if err != nil {
		return "", infraerrors.Newf(http.StatusBadRequest, "OPENAI_LOGIN_PROXY_NOT_FOUND", "resolve proxy: %v", err)
	}
	return proxyURL, nil
}

func (s *OpenAILoginService) validateGroupIDsExist(ctx context.Context, groupIDs []int64) error {
	if len(groupIDs) == 0 {
		return nil
	}
	if s.groupRepo == nil {
		return infraerrors.New(http.StatusInternalServerError, "OPENAI_LOGIN_GROUP_REPO_NOT_CONFIGURED", "group repository is not configured")
	}
	if batchChecker, ok := s.groupRepo.(groupExistenceBatchChecker); ok {
		existsByID, err := batchChecker.ExistsByIDs(ctx, groupIDs)
		if err != nil {
			return fmt.Errorf("check groups exists: %w", err)
		}
		for _, groupID := range groupIDs {
			if groupID <= 0 || !existsByID[groupID] {
				return fmt.Errorf("get group: %w", ErrGroupNotFound)
			}
		}
		return nil
	}
	for _, groupID := range groupIDs {
		if groupID <= 0 {
			return fmt.Errorf("get group: %w", ErrGroupNotFound)
		}
		if _, err := s.groupRepo.GetByID(ctx, groupID); err != nil {
			return fmt.Errorf("get group: %w", err)
		}
	}
	return nil
}

func (s *OpenAILoginService) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *OpenAILoginService) enrichOpenAILoginSessionCredential(ctx context.Context, credential *OpenAILoginSessionCredential, existing map[string]any, proxyURL string) {
	if credential == nil || s == nil {
		return
	}
	accessToken := strings.TrimSpace(credential.AccessToken)
	if accessToken == "" {
		accessToken = stringCredential(existing, openAILoginCredentialAccessTokenKey)
	}
	if claims, err := openaipkg.DecodeIDToken(accessToken); err == nil && claims != nil {
		if info := claims.GetUserInfo(); info != nil {
			if (credential.ChatGPTAccountID == "" || info.ChatGPTAccountID == "" || credential.ChatGPTAccountID == info.ChatGPTAccountID) &&
				(credential.ChatGPTUserID == "" || info.ChatGPTUserID == "" || credential.ChatGPTUserID == info.ChatGPTUserID) {
				setStringIfEmpty(&credential.ChatGPTAccountID, info.ChatGPTAccountID)
				setStringIfEmpty(&credential.ChatGPTUserID, info.ChatGPTUserID)
				if credential.PlanType == "" || info.PlanType == "" || credential.PlanType == info.PlanType {
					setStringIfEmpty(&credential.SubscriptionExpiresAt, info.SubscriptionExpiresAt)
				}
				setStringIfEmpty(&credential.PlanType, info.PlanType)
				setStringIfEmpty(&credential.OrganizationID, info.OrganizationID)
				if claims.OpenAIAuth != nil {
					setStringIfNotEmpty(&credential.OrganizationID, claims.OpenAIAuth.POID)
				}
			}
		}
	} else if err != nil {
		slog.Debug("openai_login_access_token_decode_failed", "error", err.Error())
	}
	if openAILoginMetadataIdentityChanged(existing, "", credential.ChatGPTAccountID, credential.ChatGPTUserID) {
		existing = nil
	}
	hasFreshPlanType := strings.TrimSpace(credential.PlanType) != ""
	hasFreshSubscriptionExpiry := strings.TrimSpace(credential.SubscriptionExpiresAt) != ""
	setStringIfEmpty(&credential.Password, stringCredential(existing, "password"))
	// plan_type is an administrator override; detected ChatGPT metadata lives in chatgpt_plan_type.
	preserveOpenAILoginSubscription(credential, existing)
	setStringIfEmpty(&credential.ChatGPTAccountID, stringCredential(existing, "chatgpt_account_id"))
	setStringIfEmpty(&credential.ChatGPTUserID, stringCredential(existing, "chatgpt_user_id"))
	setStringIfEmpty(&credential.OrganizationID, stringCredential(existing, "organization_id"))
	if oldSession := openAILoginSessionCredentialFromCredentials(existing); oldSession != nil {
		setStringIfEmpty(&credential.Password, oldSession.Password)
		setStringIfEmpty(&credential.ChatGPTAccountID, oldSession.ChatGPTAccountID)
		setStringIfEmpty(&credential.ChatGPTUserID, oldSession.ChatGPTUserID)
		setStringIfEmpty(&credential.OrganizationID, oldSession.OrganizationID)
	}
	if accessToken == "" || s.privacyClientFactory == nil || credential.ClientID == openaipkg.ExcelWebOAuthClientID {
		return
	}
	orgID := strings.TrimSpace(credential.OrganizationID)
	forcePersonalSubscriptionLookup := false
	if info := fetchChatGPTAccountInfo(ctx, s.privacyClientFactory, accessToken, proxyURL, orgID); info != nil {
		appliedPlan := !hasFreshPlanType && strings.TrimSpace(info.PlanType) != ""
		if appliedPlan {
			if credential.PlanType != strings.TrimSpace(info.PlanType) {
				credential.SubscriptionExpiresAt = ""
			}
			credential.PlanType = strings.TrimSpace(info.PlanType)
		}
		if !hasFreshSubscriptionExpiry && info.SubscriptionExpiresAt != "" {
			if appliedPlan || (chatGPTAccountInfoBelongsToTokenAccount(&OpenAITokenInfo{ChatGPTAccountID: credential.ChatGPTAccountID}, info) && (info.PlanType == "" || credential.PlanType == info.PlanType)) {
				credential.SubscriptionExpiresAt = info.SubscriptionExpiresAt
			} else {
				forcePersonalSubscriptionLookup = true
			}
		}
	}
	if forcePersonalSubscriptionLookup || strings.TrimSpace(credential.SubscriptionExpiresAt) == "" {
		if expiresAt := fetchChatGPTSubscriptionExpiresAt(ctx, s.privacyClientFactory, accessToken, proxyURL, resolveOpenAILoginSubscriptionAccountID(credential, orgID)); expiresAt != "" {
			credential.SubscriptionExpiresAt = expiresAt
		}
	}
}

// Subscription expiry is reusable only while both identity and detected plan agree.
func preserveOpenAILoginSubscription(credential *OpenAILoginSessionCredential, existing map[string]any) {
	if openAILoginMetadataIdentityChanged(existing, "", credential.ChatGPTAccountID, credential.ChatGPTUserID) {
		return
	}
	oldPlan := stringCredential(existing, "chatgpt_plan_type")
	oldExpiry := stringCredential(existing, "subscription_expires_at")
	if old := openAILoginSessionCredentialFromCredentials(existing); old != nil {
		setStringIfEmpty(&oldPlan, old.PlanType)
		if old.PlanType == oldPlan {
			setStringIfEmpty(&oldExpiry, old.SubscriptionExpiresAt)
		}
	}
	if credential.PlanType == "" || credential.PlanType == oldPlan {
		setStringIfEmpty(&credential.PlanType, oldPlan)
		setStringIfEmpty(&credential.SubscriptionExpiresAt, oldExpiry)
	}
}

func openAILoginMetadataIdentityChanged(existing map[string]any, email, accountID, userID string) bool {
	oldEmail := openAILoginAuthorizedEmail(&Account{Credentials: existing})
	if oldEmail == "" {
		oldEmail = stringCredential(existing, "email")
	}
	oldAccountID := stringCredential(existing, "chatgpt_account_id")
	oldUserID := stringCredential(existing, "chatgpt_user_id")
	if old := openAILoginSessionCredentialFromCredentials(existing); old != nil {
		setStringIfEmpty(&oldAccountID, old.ChatGPTAccountID)
		setStringIfEmpty(&oldUserID, old.ChatGPTUserID)
	}
	for _, pair := range [][2]string{{normalizeOpenAILoginEmail(email), normalizeOpenAILoginEmail(oldEmail)}, {accountID, oldAccountID}, {userID, oldUserID}} {
		if strings.TrimSpace(pair[0]) != "" && strings.TrimSpace(pair[1]) != "" && strings.TrimSpace(pair[0]) != strings.TrimSpace(pair[1]) {
			return true
		}
	}
	return false
}

func setStringIfEmpty(dst *string, value string) {
	if dst == nil || strings.TrimSpace(*dst) != "" {
		return
	}
	setStringIfNotEmpty(dst, value)
}

func setStringIfNotEmpty(dst *string, value string) {
	if dst == nil {
		return
	}
	if trimmed := strings.TrimSpace(value); trimmed != "" {
		*dst = trimmed
	}
}

func stringCredential(credentials map[string]any, key string) string {
	if credentials == nil {
		return ""
	}
	if value, ok := credentials[key]; ok {
		return strings.TrimSpace(fmt.Sprint(value))
	}
	return ""
}

func openAILoginSessionCredentialFromCredentials(credentials map[string]any) *OpenAILoginSessionCredential {
	if credentials == nil {
		return nil
	}
	raw := credentials[openAILoginCredentialSessionKey]
	if raw == nil {
		return nil
	}
	credential := &OpenAILoginSessionCredential{}
	if err := decodeOpenAILoginSessionCredential(raw, credential); err != nil {
		return nil
	}
	return credential
}

func resolveOpenAILoginSubscriptionAccountID(credential *OpenAILoginSessionCredential, orgID string) string {
	if credential != nil {
		for _, candidate := range []string{credential.ChatGPTAccountID, credential.OrganizationID, orgID} {
			if trimmed := strings.TrimSpace(candidate); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func buildOpenAILoginAccountCredentials(credential *OpenAILoginSessionCredential, providerID, mailboxID int64, email string, now time.Time) map[string]any {
	if now.IsZero() {
		now = time.Now()
	}
	session := openAILoginSessionCredentialToMap(credential)
	creds := map[string]any{
		openAILoginCredentialMethodKey:         OpenAILoginMethodEmailOTP,
		openAILoginCredentialMailProviderIDKey: providerID,
		openAILoginCredentialMailboxIDKey:      mailboxID,
		openAILoginCredentialEmailKey:          normalizeOpenAILoginEmail(email),
		openAILoginCredentialSessionKey:        session,
		openAILoginCredentialUpdatedAtKey:      now.UTC().Format(time.RFC3339),
	}
	if credential != nil {
		if token := strings.TrimSpace(credential.AccessToken); token != "" {
			creds[openAILoginCredentialAccessTokenKey] = token
		}
		if token := strings.TrimSpace(credential.RefreshToken); token != "" {
			creds[openAILoginCredentialRefreshTokenKey] = token
		}
		if expiresAt := strings.TrimSpace(credential.ExpiresAt); expiresAt != "" {
			creds[openAILoginCredentialExpiresAtKey] = expiresAt
		}
		if clientID := strings.TrimSpace(credential.ClientID); clientID != "" {
			creds[openAILoginCredentialClientIDKey] = clientID
		}
		if password := credential.Password; password != "" {
			creds["password"] = password
		}
		if planType := strings.TrimSpace(credential.PlanType); planType != "" {
			creds["chatgpt_plan_type"] = planType
		}
		if expiresAt := strings.TrimSpace(credential.SubscriptionExpiresAt); expiresAt != "" {
			creds["subscription_expires_at"] = expiresAt
		}
		if accountID := strings.TrimSpace(credential.ChatGPTAccountID); accountID != "" {
			creds["chatgpt_account_id"] = accountID
		}
		if userID := strings.TrimSpace(credential.ChatGPTUserID); userID != "" {
			creds["chatgpt_user_id"] = userID
		}
		if orgID := strings.TrimSpace(credential.OrganizationID); orgID != "" {
			creds["organization_id"] = orgID
		}
	}
	return creds
}

func BuildOpenAILoginImportedAccountCredentials(credential *OpenAILoginSessionCredential, email string, metadata map[string]any, now time.Time) map[string]any {
	if now.IsZero() {
		now = time.Now()
	}
	session := openAILoginSessionCredentialToMap(credential)
	creds := map[string]any{
		openAILoginCredentialMethodKey:         OpenAILoginMethodCodexImport,
		openAILoginCredentialMailProviderIDKey: int64(0),
		openAILoginCredentialMailboxIDKey:      int64(0),
		openAILoginCredentialEmailKey:          normalizeOpenAILoginEmail(email),
		openAILoginCredentialSessionKey:        session,
		openAILoginCredentialUpdatedAtKey:      now.UTC().Format(time.RFC3339),
	}
	if credential != nil {
		if token := strings.TrimSpace(credential.AccessToken); token != "" {
			creds[openAILoginCredentialAccessTokenKey] = token
		}
		if token := strings.TrimSpace(credential.RefreshToken); token != "" {
			creds[openAILoginCredentialRefreshTokenKey] = token
		}
		if expiresAt := strings.TrimSpace(credential.ExpiresAt); expiresAt != "" {
			creds[openAILoginCredentialExpiresAtKey] = expiresAt
		}
		if clientID := strings.TrimSpace(credential.ClientID); clientID != "" {
			creds[openAILoginCredentialClientIDKey] = clientID
		}
		if password := credential.Password; password != "" {
			creds["password"] = password
		}
	}
	for key, value := range metadata {
		key = strings.TrimSpace(key)
		if key == "" || value == nil {
			continue
		}
		creds[key] = value
	}
	return creds
}

func buildOpenAILoginAccountExtra(now time.Time) map[string]any {
	if now.IsZero() {
		now = time.Now()
	}
	return map[string]any{
		openAIOAuthWebBackendEnabledExtraKey: true,
		openAILoginExtraBackendEnabledKey:    true,
		"openai_images_oauth_route":          string(OpenAIImagesOAuthRouteBackend),
		"openai_login_updated_at":            now.UTC().Format(time.RFC3339),
	}
}

// OpenAIWebSessionCredentialFromAccount reads Web session credentials.
func OpenAIWebSessionCredentialFromAccount(account *Account) (*OpenAILoginSessionCredential, error) {
	if account == nil || !IsOpenAIWebAccount(account) {
		return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_ACCOUNT", "account is not an OpenAI Web account")
	}
	credential := &OpenAILoginSessionCredential{}
	if account.Credentials != nil {
		raw, ok := account.Credentials[openAILoginCredentialSessionKey]
		if ok && raw != nil {
			if err := decodeOpenAILoginSessionCredential(raw, credential); err != nil {
				return nil, infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_SESSION_CREDENTIAL", "invalid openai login session credential")
			}
		}
	}
	if token := strings.TrimSpace(account.GetCredential(openAILoginCredentialAccessTokenKey)); token != "" {
		credential.AccessToken = token
	}
	applyOpenAIWebRefreshCredentials(account, credential)
	if expiresAt := strings.TrimSpace(account.GetCredential(openAILoginCredentialExpiresAtKey)); expiresAt != "" {
		credential.ExpiresAt = expiresAt
	}
	if password := strings.TrimSpace(account.GetCredential("password")); password != "" {
		credential.Password = password
	}
	if planType := strings.TrimSpace(account.GetCredential("chatgpt_plan_type")); planType != "" {
		credential.PlanType = planType
	}
	if expiresAt := strings.TrimSpace(account.GetCredential("subscription_expires_at")); expiresAt != "" {
		credential.SubscriptionExpiresAt = expiresAt
	}
	if accountID := strings.TrimSpace(account.GetCredential("chatgpt_account_id")); accountID != "" {
		credential.ChatGPTAccountID = accountID
	}
	if userID := strings.TrimSpace(account.GetCredential("chatgpt_user_id")); userID != "" {
		credential.ChatGPTUserID = userID
	}
	if organizationID := strings.TrimSpace(account.GetCredential("organization_id")); organizationID != "" {
		credential.OrganizationID = organizationID
	}
	return credential, nil
}

func applyOpenAIWebRefreshCredentials(account *Account, credential *OpenAILoginSessionCredential) {
	rootClient := strings.TrimSpace(account.GetCredential(openAILoginCredentialClientIDKey))
	rootRefresh := strings.TrimSpace(account.GetCredential(openAILoginCredentialRefreshTokenKey))
	sessionClient := strings.TrimSpace(credential.ClientID)
	sessionRefresh := strings.TrimSpace(credential.RefreshToken)
	if rootRefresh != "" {
		credential.RefreshToken = rootRefresh
		if rootClient != "" || (sessionRefresh != "" && rootRefresh != sessionRefresh) {
			credential.ClientID = rootClient
		}
		return
	}
	if rootClient != "" {
		credential.ClientID = rootClient
		if sessionClient != "" && sessionClient != rootClient {
			credential.RefreshToken = ""
		}
	}
}

func decodeOpenAILoginSessionCredential(raw any, credential *OpenAILoginSessionCredential) error {
	if credential == nil {
		return fmt.Errorf("credential is nil")
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, credential)
}

func openAILoginSessionCredentialToMap(credential *OpenAILoginSessionCredential) map[string]any {
	if credential == nil {
		return map[string]any{}
	}
	data, err := json.Marshal(credential)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func OpenAIWebAccessTokenFromAccount(account *Account) (string, error) {
	if account == nil || !IsOpenAIWebAccount(account) {
		return "", infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_ACCOUNT", "account is not an OpenAI Web account")
	}
	if token := strings.TrimSpace(account.GetCredential(openAILoginCredentialAccessTokenKey)); token != "" {
		return token, nil
	}
	credential, err := OpenAIWebSessionCredentialFromAccount(account)
	if err != nil {
		return "", err
	}
	if token := strings.TrimSpace(credential.AccessToken); token != "" {
		return token, nil
	}
	return "", infraerrors.New(http.StatusUnauthorized, "OPENAI_LOGIN_REAUTH_REQUIRED", "openai web session has no access token; please sign in again")
}

func OpenAIWebRefreshTokenFromAccount(account *Account) string {
	credential := openAIWebSessionCredentialFromAccount(account)
	if credential == nil {
		return ""
	}
	return strings.TrimSpace(credential.RefreshToken)
}

func OpenAIWebClientIDFromAccount(account *Account) string {
	credential := openAIWebSessionCredentialFromAccount(account)
	if credential == nil {
		return ""
	}
	if clientID := strings.TrimSpace(credential.ClientID); clientID != "" {
		return clientID
	}
	return openaipkg.WebOAuthClientID
}

func OpenAIWebExpiresAtFromAccount(account *Account) string {
	credential := openAIWebSessionCredentialFromAccount(account)
	if credential == nil {
		return ""
	}
	return strings.TrimSpace(credential.ExpiresAt)
}

func MergeOpenAIWebOAuthTokenCredentials(account *Account, tokenInfo *OpenAITokenInfo) map[string]any {
	var oldCredentials map[string]any
	if account != nil {
		oldCredentials = account.Credentials
	}
	merged := cloneOpenAIWebCredentials(oldCredentials)
	if tokenInfo == nil {
		return merged
	}
	identityChanged := openAILoginMetadataIdentityChanged(oldCredentials, tokenInfo.Email, tokenInfo.ChatGPTAccountID, tokenInfo.ChatGPTUserID)
	if identityChanged {
		for _, key := range []string{"refresh_token", "id_token", "expires_at", "authorized_email", "chatgpt_account_id", "chatgpt_user_id", "organization_id", "plan_type", "chatgpt_plan_type", "subscription_expires_at", "session", "cookie_header", "cookies", "session_token"} {
			delete(merged, key)
		}
	} else if plan := strings.TrimSpace(tokenInfo.PlanType); plan != "" && plan != stringCredential(merged, "chatgpt_plan_type") {
		delete(merged, "subscription_expires_at")
		if session, ok := merged[openAILoginCredentialSessionKey].(map[string]any); ok {
			delete(session, "subscription_expires_at")
		}
	}
	clientID := strings.TrimSpace(tokenInfo.ClientID)
	previousClientID := OpenAIWebClientIDFromAccount(account)
	if clientID != "" && clientID != previousClientID {
		clearOpenAIWebRefreshCredentials(merged)
		delete(merged, "id_token")
	}
	if token := strings.TrimSpace(tokenInfo.AccessToken); token != "" {
		merged[openAILoginCredentialAccessTokenKey] = token
	}
	refreshToken := strings.TrimSpace(tokenInfo.RefreshToken)
	if refreshToken == "" && !identityChanged && (clientID == "" || clientID == previousClientID) {
		refreshToken = OpenAIWebRefreshTokenFromAccount(account)
	}
	if refreshToken != "" {
		if clientID == "" {
			clientID = previousClientID
		}
		setOpenAIWebRefreshCredentials(merged, refreshToken, clientID)
	}
	if tokenInfo.ExpiresAt != 0 {
		merged[openAILoginCredentialExpiresAtKey] = tokenInfo.ExpiresAt
	}
	if token := strings.TrimSpace(tokenInfo.IDToken); token != "" {
		merged["id_token"] = token
	}
	if email := strings.TrimSpace(tokenInfo.Email); email != "" {
		merged[openAILoginCredentialEmailKey] = email
		merged["authorized_email"] = normalizeOpenAILoginEmail(email)
	}
	if accountID := strings.TrimSpace(tokenInfo.ChatGPTAccountID); accountID != "" {
		merged["chatgpt_account_id"] = accountID
	}
	if userID := strings.TrimSpace(tokenInfo.ChatGPTUserID); userID != "" {
		merged["chatgpt_user_id"] = userID
	}
	if organizationID := strings.TrimSpace(tokenInfo.OrganizationID); organizationID != "" {
		merged["organization_id"] = organizationID
	}
	if planType := strings.TrimSpace(tokenInfo.PlanType); planType != "" {
		merged["chatgpt_plan_type"] = planType
		if session, ok := merged[openAILoginCredentialSessionKey].(map[string]any); ok {
			session["plan_type"] = planType
		}
	}
	if subscriptionExpiresAt := strings.TrimSpace(tokenInfo.SubscriptionExpiresAt); subscriptionExpiresAt != "" {
		merged["subscription_expires_at"] = subscriptionExpiresAt
		if session, ok := merged[openAILoginCredentialSessionKey].(map[string]any); ok {
			session["subscription_expires_at"] = subscriptionExpiresAt
		}
	}
	if clientID != "" {
		merged[openAILoginCredentialClientIDKey] = clientID
	}
	return merged
}

func setOpenAIWebRefreshCredentials(credentials map[string]any, token, clientID string) {
	credentials[openAILoginCredentialRefreshTokenKey] = token
	if session, ok := credentials[openAILoginCredentialSessionKey].(map[string]any); ok {
		if sessionClient := stringCredential(session, openAILoginCredentialClientIDKey); clientID != "" && sessionClient != "" && sessionClient != clientID {
			delete(session, openAILoginCredentialRefreshTokenKey)
			return
		}
		session[openAILoginCredentialRefreshTokenKey] = token
		if clientID != "" {
			session[openAILoginCredentialClientIDKey] = clientID
		}
	}
}

func clearOpenAIWebRefreshCredentials(credentials map[string]any) {
	delete(credentials, openAILoginCredentialRefreshTokenKey)
	delete(credentials, "has_refresh_token")
	if session, ok := credentials[openAILoginCredentialSessionKey].(map[string]any); ok {
		delete(session, openAILoginCredentialRefreshTokenKey)
	}
}

func openAIWebSessionCredentialFromAccount(account *Account) *OpenAILoginSessionCredential {
	if !IsOpenAIWebAccount(account) {
		return nil
	}
	credential, err := OpenAIWebSessionCredentialFromAccount(account)
	if err == nil {
		return credential
	}
	credential = &OpenAILoginSessionCredential{ExpiresAt: strings.TrimSpace(account.GetCredential(openAILoginCredentialExpiresAtKey))}
	applyOpenAIWebRefreshCredentials(account, credential)
	return credential
}

func cloneOpenAIWebCredentials(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = cloneOpenAIWebCredentialValue(value)
	}
	return out
}

func cloneOpenAIWebCredentialValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return cloneOpenAIWebCredentials(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneOpenAIWebCredentialValue(item)
		}
		return out
	default:
		return value
	}
}

func normalizeOpenAILoginEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func openAILoginMailboxNameFromEmail(email string) string {
	email = normalizeOpenAILoginEmail(email)
	at := strings.LastIndex(email, "@")
	if at > 0 {
		return email[:at]
	}
	return email
}

func generateOpenAILoginSessionID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func openAILoginProxyIDEqual(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// isOpenAILoginDeactivatedError 检测 Login 账号刷新错误是否表示账号已被停用。
func isOpenAILoginDeactivatedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "deactivated") || strings.Contains(msg, "account disabled")
}

func sanitizeOpenAILoginClientError(reason, message string, err error) error {
	if err == nil {
		return nil
	}
	if IsTerminalMailCodeError(err) {
		return err
	}
	var app *infraerrors.ApplicationError
	if errors.As(err, &app) && app != nil {
		return infraerrors.Clone(app)
	}
	return infraerrors.New(http.StatusBadGateway, reason, message)
}
