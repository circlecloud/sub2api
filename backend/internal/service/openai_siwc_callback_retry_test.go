package service

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

func requireSIWCCallbackReason(t *testing.T, err error, reason string) {
	t.Helper()
	require.Error(t, err)
	_, status := infraerrors.ToHTTP(err)
	require.Equal(t, "OPENAI_SIWC_"+reason, status.Reason)
}

func TestSIWCCallbackRetryPreservesSessionAndTTL(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*OpenAIExchangeCodeInput)
	}{
		{"address", func(in *OpenAIExchangeCodeInput) {
			in.CallbackURL = strings.Replace(in.CallbackURL, "127.0.0.1", "localhost", 1)
		}},
		{"state", func(in *OpenAIExchangeCodeInput) {
			u, _ := url.Parse(in.CallbackURL)
			q := u.Query()
			q.Set("state", "synthetic-wrong-state")
			u.RawQuery = q.Encode()
			in.CallbackURL = u.String()
		}},
		{"client ID", func(in *OpenAIExchangeCodeInput) {
			in.CallbackURL = strings.Replace(in.CallbackURL, "app_synthetic_registered", openai.SIWCDynamicClientID, 1)
		}},
		{"parameters", func(in *OpenAIExchangeCodeInput) { in.CallbackURL += "&code=duplicate" }},
		{"empty callback", func(in *OpenAIExchangeCodeInput) { in.CallbackURL = "" }},
		{"metadata", func(in *OpenAIExchangeCodeInput) { in.CandidateClientIDs = []string{"app_other"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, repo, client, _ := siwcTestService(t)
			_, input := siwcTestStart(t, s, 10)
			session, ok := s.sessionStore.Get(input.SessionID)
			require.True(t, ok)
			// Give the attempt an existing age so a retry cannot silently renew it.
			aged := *session
			aged.CreatedAt = time.Now().Add(-9 * time.Minute)
			s.sessionStore.Set(input.SessionID, &aged)
			createdAt := aged.CreatedAt
			valid := *input
			tc.mutate(input)
			_, err := s.CompleteSIWCAuthorization(context.Background(), input)
			requireSIWCCallbackReason(t, err, "INVALID_CALLBACK")
			retained, ok := s.sessionStore.Get(input.SessionID)
			require.True(t, ok, "a malformed callback must leave the same attempt available")
			require.Equal(t, createdAt, retained.CreatedAt)
			require.Zero(t, repo.saves)
			require.Zero(t, client.exchangeCalls.Load())
			_, err = s.CompleteSIWCAuthorization(context.Background(), &valid)
			require.NoError(t, err)
			_, err = s.CompleteSIWCAuthorization(context.Background(), &valid)
			requireSIWCCallbackReason(t, err, "INVALID_SESSION")
			require.Equal(t, int32(1), client.exchangeCalls.Load())
		})
	}
}

func TestSIWCCallbackWrongOwnerCannotInspectOrConsume(t *testing.T) {
	for _, tc := range []struct {
		name               string
		accountID, adminID int64
	}{
		{"account", 11, 20},
		{"administrator", 10, 21},
		{"missing account", 0, 20},
		{"missing administrator", 10, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, repo, client, _ := siwcTestService(t)
			_, valid := siwcTestStart(t, s, 10)
			wrong := *valid
			wrong.AccountID, wrong.AdminID = tc.accountID, tc.adminID
			wrong.CallbackURL = "malformed callback with synthetic-private-code"
			_, err := s.CompleteSIWCAuthorization(context.Background(), &wrong)
			requireSIWCCallbackReason(t, err, "INVALID_SESSION")
			wrong.SessionID = "synthetic-unknown-session"
			_, missingErr := s.CompleteSIWCAuthorization(context.Background(), &wrong)
			require.EqualError(t, missingErr, err.Error(), "ownership must not disclose whether a session exists")
			require.Zero(t, repo.saves)
			require.Zero(t, client.exchangeCalls.Load())
			_, err = s.CompleteSIWCAuthorization(context.Background(), valid)
			require.NoError(t, err)
			require.Equal(t, int32(1), client.exchangeCalls.Load())
		})
	}
}

func TestSIWCCallbackWrongStoredFlowIsRetained(t *testing.T) {
	s, repo, client, _ := siwcTestService(t)
	_, input := siwcTestStart(t, s, 10)
	session, ok := s.sessionStore.Get(input.SessionID)
	require.True(t, ok)
	original := *session
	foreign := original
	foreign.OAuthFlow = "codex"
	s.sessionStore.Set(input.SessionID, &foreign)
	_, err := s.CompleteSIWCAuthorization(context.Background(), input)
	requireSIWCCallbackReason(t, err, "INVALID_SESSION")
	retained, ok := s.sessionStore.Get(input.SessionID)
	require.True(t, ok)
	require.Equal(t, foreign, *retained)
	require.Zero(t, repo.saves)
	require.Zero(t, client.exchangeCalls.Load())
	s.sessionStore.Set(input.SessionID, &original)
	_, err = s.CompleteSIWCAuthorization(context.Background(), input)
	require.NoError(t, err)
}

func TestSIWCCallbackConcurrentCompleteExchangesOnce(t *testing.T) {
	s, _, client, _ := siwcTestService(t)
	_, input := siwcTestStart(t, s, 10)
	start := make(chan struct{})
	errorsSeen := make(chan error, 32)
	var wg sync.WaitGroup
	for i := 0; i < cap(errorsSeen); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := s.CompleteSIWCAuthorization(context.Background(), input)
			errorsSeen <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errorsSeen)
	successes := 0
	for err := range errorsSeen {
		if err == nil {
			successes++
		} else {
			requireSIWCCallbackReason(t, err, "INVALID_SESSION")
		}
	}
	require.Equal(t, 1, successes)
	require.Equal(t, int32(1), client.exchangeCalls.Load())
}

func TestSIWCCallbackNewSessionWrittenFirstInvalidatesOld(t *testing.T) {
	s, _, client, _ := siwcTestService(t)
	_, old := siwcTestStart(t, s, 10)
	_, next := siwcTestStart(t, s, 10)
	_, err := s.CompleteSIWCAuthorization(context.Background(), old)
	requireSIWCCallbackReason(t, err, "INVALID_SESSION")
	require.Zero(t, client.exchangeCalls.Load())
	_, err = s.CompleteSIWCAuthorization(context.Background(), next)
	require.NoError(t, err)
	require.Equal(t, int32(1), client.exchangeCalls.Load())
}

type siwcCallbackReadGateRepo struct {
	*siwcTestAccountRepo
	reads   atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (r *siwcCallbackReadGateRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	if r.reads.Add(1) == 1 {
		close(r.entered)
		select {
		case <-r.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return r.siwcTestAccountRepo.GetByID(ctx, id)
}

func TestSIWCCallbackConsumedFirstKeepsAccountCASProtection(t *testing.T) {
	s, repo, client, _ := siwcTestService(t)
	_, old := siwcTestStart(t, s, 10)
	gate := &siwcCallbackReadGateRepo{siwcTestAccountRepo: repo, entered: make(chan struct{}), release: make(chan struct{})}
	s.siwcAccountRepo = gate
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	completed := make(chan error, 1)
	go func() {
		_, err := s.CompleteSIWCAuthorization(ctx, old)
		completed <- err
	}()
	select {
	case <-gate.entered:
	case <-ctx.Done():
		t.Fatal("callback did not reach the account read after consuming the session")
	}
	// This writes a replacement while the earlier callback is paused at a DB boundary.
	// It also proves the SessionStore lock is released before account I/O.
	next, err := s.GenerateAuthURLForContext(ctx, OpenAIAuthURLInput{OAuthFlow: openai.SIWCFlow, AccountID: 10, AdminID: 20})
	close(gate.release)
	require.NoError(t, err)
	select {
	case err := <-completed:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("consumed callback did not complete")
	}
	require.Equal(t, int32(1), client.exchangeCalls.Load())
	parsed, err := url.Parse(next.AuthURL)
	require.NoError(t, err)
	newCallback := openai.SIWCRedirectURI + "?" + url.Values{"state": {parsed.Query().Get("state")}, "code": {"synthetic-next-code"}, "client_id": {"app_synthetic_registered"}}.Encode()
	_, err = s.CompleteSIWCAuthorization(ctx, &OpenAIExchangeCodeInput{SessionID: next.SessionID, AccountID: 10, AdminID: 20, CallbackURL: newCallback})
	requireSIWCCallbackReason(t, err, "ACCOUNT_CHANGED")
	_, err = s.CompleteSIWCAuthorization(ctx, old)
	requireSIWCCallbackReason(t, err, "INVALID_SESSION")
	require.Equal(t, int32(1), client.exchangeCalls.Load())
}

func TestSIWCCallbackExpiredAttemptCannotExchange(t *testing.T) {
	s, repo, client, _ := siwcTestService(t)
	_, input := siwcTestStart(t, s, 10)
	session, ok := s.sessionStore.Get(input.SessionID)
	require.True(t, ok)
	expired := *session
	expired.CreatedAt = time.Now().Add(-openai.SIWCSessionTTL - time.Second)
	s.sessionStore.Set(input.SessionID, &expired)
	_, err := s.CompleteSIWCAuthorization(context.Background(), input)
	requireSIWCCallbackReason(t, err, "INVALID_SESSION")
	require.Zero(t, client.exchangeCalls.Load())
	require.Zero(t, repo.saves)
}

func TestSIWCCallbackWaitingForLockConsumesValidSessionWithoutExchange(t *testing.T) {
	s, repo, client, cache := siwcTestService(t)
	_, input := siwcTestStart(t, s, 10)
	key := "openai:siwc:lock:10"
	acquired, err := cache.AcquireOwnedRefreshLock(context.Background(), key, "synthetic-worker", time.Minute)
	require.NoError(t, err)
	require.True(t, acquired)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	result, err := s.CompleteSIWCAuthorization(ctx, input)
	require.Nil(t, result)
	requireSIWCCallbackReason(t, err, "AUTHORIZATION_LOCK_TIMEOUT")
	require.Equal(t, http.StatusServiceUnavailable, infraerrors.Code(err))
	require.Zero(t, repo.saves)
	require.Zero(t, client.exchangeCalls.Load())
	require.NoError(t, cache.ReleaseOwnedRefreshLock(context.Background(), key, "synthetic-worker"))
	_, err = s.CompleteSIWCAuthorization(context.Background(), input)
	requireSIWCCallbackReason(t, err, "INVALID_SESSION")
	_, fresh := siwcTestStart(t, s, 10)
	_, err = s.CompleteSIWCAuthorization(context.Background(), fresh)
	require.NoError(t, err)
	require.Equal(t, int32(1), client.exchangeCalls.Load())
}

func TestSIWCCallbackRequiresBoundRegistrationForExistingAccount(t *testing.T) {
	for _, tc := range []struct {
		name           string
		removeClientID bool
	}{
		{name: "no registration", removeClientID: true},
		{name: "registration without verified identity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, repo, client, cache := siwcTestService(t)
			_, input := siwcTestStart(t, s, 10)
			session, ok := s.sessionStore.Get(input.SessionID)
			require.True(t, ok)
			credentials := repo.accounts[10].Credentials
			delete(credentials, "verified_issuer")
			delete(credentials, "verified_subject")
			if tc.removeClientID {
				delete(credentials, "client_id")
				session.ClientID = ""
			}
			session.CredentialsSnapshot = shallowCopyMap(credentials)
			s.sessionStore.Set(input.SessionID, session)

			_, err := s.CompleteSIWCAuthorization(context.Background(), input)
			requireSIWCCallbackReason(t, err, "REGISTRATION_INVALID")
			require.Zero(t, client.exchangeCalls.Load())
			require.Zero(t, repo.saves)
			require.Zero(t, cache.deletes)
			_, err = s.CompleteSIWCAuthorization(context.Background(), input)
			requireSIWCCallbackReason(t, err, "INVALID_SESSION")
		})
	}
}

func TestSIWCCallbackExchangeFailureCannotReplay(t *testing.T) {
	for _, exchangeErr := range []error{
		&openai.SIWCOAuthError{Status: 400, Code: "invalid_grant"},
		context.DeadlineExceeded,
	} {
		t.Run(exchangeErr.Error(), func(t *testing.T) {
			s, repo, client, _ := siwcTestService(t)
			_, input := siwcTestStart(t, s, 10)
			client.exchangeErr = exchangeErr
			_, err := s.CompleteSIWCAuthorization(context.Background(), input)
			require.Error(t, err)
			stored, err := repo.GetByID(context.Background(), 10)
			require.NoError(t, err)
			require.Equal(t, "app_synthetic_registered", stored.GetCredential("client_id"))
			require.Empty(t, stored.GetCredential("access_token"))
			client.exchangeErr = nil
			_, err = s.CompleteSIWCAuthorization(context.Background(), input)
			requireSIWCCallbackReason(t, err, "INVALID_SESSION")
			require.Equal(t, int32(1), client.exchangeCalls.Load())
		})
	}
}

func TestSIWCRefreshStillContainsPersistenceFailure(t *testing.T) {
	s, repo, client, _ := siwcTestService(t)
	_, input := siwcTestStart(t, s, 10)
	_, err := s.CompleteSIWCAuthorization(context.Background(), input)
	require.NoError(t, err)
	client.refreshFn = func(_, _ string) (*openai.TokenResponse, error) {
		repo.readErr = errors.New("synthetic-private-database-text")
		return client.token, nil
	}
	result, err := s.RefreshSIWCAccount(context.Background(), 10)
	require.Nil(t, result)
	require.True(t, isProviderScopedTerminalRefreshError(err))
	require.EqualError(t, err, "provider OAuth failure contained for this cycle")
	require.NotContains(t, errors.Unwrap(err).Error(), "synthetic-private-database-text")
	require.Equal(t, int32(1), client.refreshCalls.Load())
}

type siwcCallbackExchangeHookClient struct {
	SIWCOAuthClient
	afterExchange func()
}

func (c *siwcCallbackExchangeHookClient) Exchange(ctx context.Context, code, verifier, redirect, clientID, proxyURL string) (*openai.TokenResponse, error) {
	token, err := c.SIWCOAuthClient.Exchange(ctx, code, verifier, redirect, clientID, proxyURL)
	if err == nil {
		c.afterExchange()
	}
	return token, err
}

func TestSIWCCallbackPreservesRegistrationIdentityAndCASGuards(t *testing.T) {
	t.Run("registration owned by another account", func(t *testing.T) {
		s, repo, client, _ := siwcTestService(t)
		_, input := siwcTestStart(t, s, 10)
		repo.accounts[11] = &Account{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"oauth_flow": "siwc", "client_id": "app_synthetic_registered"}}
		_, err := s.CompleteSIWCAuthorization(context.Background(), input)
		requireSIWCCallbackReason(t, err, "CLIENT_ID_IN_USE")
		require.Zero(t, client.exchangeCalls.Load())
		require.Zero(t, repo.saves)
		_, err = s.CompleteSIWCAuthorization(context.Background(), input)
		requireSIWCCallbackReason(t, err, "INVALID_SESSION")
	})
	t.Run("invalid verified identity", func(t *testing.T) {
		s, repo, client, _ := siwcTestService(t)
		_, input := siwcTestStart(t, s, 10)
		client.verifyErr = errors.New("synthetic ID signature rejected")
		_, err := s.CompleteSIWCAuthorization(context.Background(), input)
		requireSIWCCallbackReason(t, err, "INVALID_IDENTITY")
		stored, err := repo.GetByID(context.Background(), 10)
		require.NoError(t, err)
		require.Equal(t, "app_synthetic_registered", stored.GetCredential("client_id"))
		require.Empty(t, stored.GetCredential("access_token"))
		_, err = s.CompleteSIWCAuthorization(context.Background(), input)
		requireSIWCCallbackReason(t, err, "INVALID_SESSION")
		require.Equal(t, int32(1), client.exchangeCalls.Load())
	})
	t.Run("concurrent protected credential change", func(t *testing.T) {
		s, repo, client, _ := siwcTestService(t)
		_, input := siwcTestStart(t, s, 10)
		s.siwcClient = &siwcCallbackExchangeHookClient{SIWCOAuthClient: client, afterExchange: func() {
			repo.mu.Lock()
			defer repo.mu.Unlock()
			repo.accounts[10].Credentials["access_token"] = "synthetic-concurrent-token"
		}}
		result, err := s.CompleteSIWCAuthorization(context.Background(), input)
		require.Nil(t, result)
		requireSIWCCallbackReason(t, err, "ACCOUNT_CHANGED")
		var contained *providerCycleContainmentRefreshError
		require.NotErrorAs(t, err, &contained)
		_, status := infraerrors.ToHTTP(err)
		require.Equal(t, map[string]string{"stage": "credentials"}, status.Metadata)
		stored, err := repo.GetByID(context.Background(), 10)
		require.NoError(t, err)
		require.Equal(t, "synthetic-concurrent-token", stored.GetCredential("access_token"))
		_, err = s.CompleteSIWCAuthorization(context.Background(), input)
		requireSIWCCallbackReason(t, err, "INVALID_SESSION")
		require.Equal(t, int32(1), client.exchangeCalls.Load())
	})
}
