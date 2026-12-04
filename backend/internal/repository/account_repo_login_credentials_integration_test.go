//go:build integration

package repository

import (
	"context"
	"encoding/base64"
	"net/url"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

var _ service.AccountLoginCredentialsRepository = (*accountRepository)(nil)
var _ service.AccountLoginFinalizationRepository = (*accountRepository)(nil)
var _ service.AccountLoginTokenSnapshotRepository = (*accountRepository)(nil)
var _ service.AccountLoginAuthorizedIdentityRepository = (*accountRepository)(nil)

type syntheticWebOAuthClient struct {
	clientID     string
	refreshToken string
}

func (*syntheticWebOAuthClient) ExchangeCode(context.Context, string, string, string, string, string) (*openai.TokenResponse, error) {
	return &openai.TokenResponse{AccessToken: "synthetic-grant-at", RefreshToken: "synthetic-grant-rt", ExpiresIn: 3600}, nil
}

func (c *syntheticWebOAuthClient) RefreshToken(ctx context.Context, refreshToken, proxyURL string) (*openai.TokenResponse, error) {
	return c.RefreshTokenWithClientID(ctx, refreshToken, proxyURL, "")
}

func (c *syntheticWebOAuthClient) RefreshTokenWithClientID(_ context.Context, refreshToken, _ string, clientID string) (*openai.TokenResponse, error) {
	c.refreshToken, c.clientID = refreshToken, clientID
	return &openai.TokenResponse{AccessToken: "synthetic-refreshed-at", RefreshToken: "synthetic-rotated-rt", ExpiresIn: 3600}, nil
}

func TestOpenAIWebOAuthCallbackAndManualRefreshPersistPairedCredentials(t *testing.T) {
	for _, clientID := range []string{openai.WebOAuthClientID, openai.ExcelWebOAuthClientID, openai.ChatGPTWebOAuthClientID} {
		t.Run(clientID, func(t *testing.T) {
			tx := testEntTx(t)
			ctx := dbent.NewTxContext(context.Background(), tx)
			repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
			account := mustCreateAccount(t, tx.Client(), &service.Account{
				Name: "synthetic Web OAuth", Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb,
				Status: service.StatusActive, Credentials: map[string]any{
					"session": map[string]any{"access_token": "synthetic-session-at", "refresh_token": "synthetic-old-rt", "client_id": clientID, "cookie_header": "test=synthetic"},
				},
			})
			client := &syntheticWebOAuthClient{}
			oauth := service.NewOpenAIOAuthService(nil, client)
			t.Cleanup(oauth.Stop)
			oauth.SetSIWCDependencies(repo, nil, nil, service.NewOAuthRefreshAPI(repo, nil))
			auth := service.NewOpenAIWebOAuthAuthorizationService(repo, oauth, nil)
			start, err := oauth.GenerateAuthURLForContext(ctx, service.OpenAIAuthURLInput{Platform: service.PlatformOpenAI, AccountType: service.AccountTypeWeb, Mode: "oauth", ClientID: clientID})
			require.NoError(t, err)
			authURL, err := url.Parse(start.AuthURL)
			require.NoError(t, err)
			_, err = auth.ExchangeCode(ctx, account.ID, service.OpenAIWebOAuthExchangeCodeInput{SessionID: start.SessionID, State: authURL.Query().Get("state"), Code: "synthetic-code", ClientID: clientID})
			require.NoError(t, err)
			stored, err := repo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			assertStoredCredential := func(account *service.Account, wantRefresh string) {
				t.Helper()
				require.Equal(t, wantRefresh, account.GetCredential("refresh_token"))
				session := account.Credentials["session"].(map[string]any)
				require.Equal(t, wantRefresh, session["refresh_token"])
				require.Equal(t, clientID, session["client_id"])
				require.Equal(t, "test=synthetic", session["cookie_header"])
				require.Equal(t, wantRefresh, service.OpenAIWebRefreshTokenFromAccount(account))
				require.Equal(t, clientID, service.OpenAIWebClientIDFromAccount(account))
				chat, err := service.OpenAIWebSessionCredentialFromAccount(account)
				require.NoError(t, err)
				require.Equal(t, wantRefresh, chat.RefreshToken)
				portable := service.PortableOpenAICredentials(account.Platform, account.Credentials)
				require.Equal(t, wantRefresh, portable["refresh_token"])
				require.Equal(t, wantRefresh, portable["session"].(map[string]any)["refresh_token"])
			}
			assertStoredCredential(stored, "synthetic-grant-rt")
			beforeVersion := stored.GetCredentialAsInt64("_token_version")
			beforeRotation := stored
			_, err = oauth.RefreshWebAccountToken(ctx, stored)
			if clientID == openai.ChatGPTWebOAuthClientID {
				require.ErrorContains(t, err, "OPENAI_OAUTH_REAUTH_REQUIRED")
				require.Empty(t, client.refreshToken)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "synthetic-grant-rt", client.refreshToken)
			require.Equal(t, clientID, client.clientID)
			stored, err = repo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			assertStoredCredential(stored, "synthetic-rotated-rt")
			require.Greater(t, stored.GetCredentialAsInt64("_token_version"), beforeVersion)
			applied, err := repo.SetOpenAIWebRefreshErrorIfCredentialsUnchanged(ctx, stored.ID, beforeRotation.Credentials, beforeRotation.ProxyID, "refresh_token_reused")
			require.NoError(t, err)
			require.False(t, applied)
			latest, err := repo.GetByID(ctx, stored.ID)
			require.NoError(t, err)
			require.Equal(t, service.StatusActive, latest.Status)
			assertStoredCredential(latest, "synthetic-rotated-rt")
		})
	}
}

func TestFinalizeOpenAIWebAuthorizationPreservesIndependentState(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	client := tx.Client()
	repo := newAccountRepositoryWithSQL(client, tx, nil)
	const credentialError = "Token revoked (401): synthetic stale credential"
	const credentialCooldown = "OAuth 401: synthetic stale credential"
	const independentError = "Workspace deactivated (403): synthetic active fault"
	const independentCooldown = "synthetic independent scheduling policy"
	until := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	for _, tc := range []struct {
		name         string
		status       string
		errorMessage string
		cooldown     string
		schedulable  bool
		rotateToken  bool
		emptyError   bool
		legacyProof  bool
	}{
		{name: "credential fault cleared", status: service.StatusActive, schedulable: true},
		{name: "legacy completed login with blank error", status: service.StatusActive, schedulable: true, emptyError: true, legacyProof: true},
		{name: "blank error without a prior login write", status: service.StatusError, emptyError: true},
		{name: "manual disable during authorization", status: service.StatusDisabled, errorMessage: credentialError, cooldown: credentialCooldown},
		{name: "independent error and cooldown during authorization", status: service.StatusError, errorMessage: independentError, cooldown: independentCooldown},
		{name: "independent cooldown during authorization", status: service.StatusActive, schedulable: true, cooldown: independentCooldown},
		{name: "same-identity credential rotation wins", rotateToken: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := mustCreateAccount(t, client, &service.Account{
				Name: "synthetic Web Excel account", Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb,
				Status: service.StatusError, ErrorMessage: credentialError, Credentials: map[string]any{
					"email": "synthetic@example.invalid", "authorized_email": "synthetic@example.invalid",
					"client_id": openai.ExcelWebOAuthClientID, "access_token": "synthetic-original",
				},
			})
			initial := client.Account.UpdateOneID(account.ID).SetSchedulable(false).
				SetTempUnschedulableUntil(until).SetTempUnschedulableReason(credentialCooldown)
			if tc.emptyError {
				initial.SetErrorMessage("")
			}
			if tc.legacyProof {
				loginTime := until.Add(-2 * time.Hour)
				account.Credentials["updated_at"] = loginTime.Format(time.RFC3339)
				initial.SetUpdatedAt(loginTime).SetCredentials(account.Credentials).
					SetExtra(map[string]any{"openai_login_updated_at": loginTime.Format(time.RFC3339)})
			}
			require.NoError(t, initial.Exec(ctx))
			before, err := repo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			if tc.legacyProof {
				// The regular Web request saves the supplied login email before exchanging the grant.
				require.NoError(t, repo.UpdateLoginCredentials(ctx, account.ID, map[string]any{"email": "synthetic@example.invalid"}))
			}
			authorized := *before
			authorized.Credentials = copyJSONMap(before.Credentials)
			authorized.Credentials["access_token"] = "synthetic-new-grant"
			update := client.Account.UpdateOneID(account.ID).SetName("renamed during authorization").
				SetRateLimitedAt(until.Add(-time.Hour)).SetRateLimitResetAt(until).SetOverloadUntil(until).
				SetExtra(map[string]any{"independent_usage_limit": true})
			if tc.status == service.StatusDisabled || tc.errorMessage == independentError {
				update.SetStatus(tc.status).SetErrorMessage(tc.errorMessage)
			}
			if tc.cooldown == independentCooldown {
				update.SetTempUnschedulableReason(tc.cooldown)
			}
			if tc.rotateToken {
				credentials := copyJSONMap(before.Credentials)
				credentials["access_token"] = "synthetic-concurrent-token"
				update.SetCredentials(credentials)
			}
			require.NoError(t, update.Exec(ctx))
			err = repo.FinalizeOpenAIWebAuthorization(ctx, before, &authorized, map[string]any{"openai_login_updated_at": "authorization-fixture"})
			got, readErr := repo.GetByID(ctx, account.ID)
			require.NoError(t, readErr)
			if tc.rotateToken {
				require.ErrorContains(t, err, "OPENAI_LOGIN_CREDENTIALS_CHANGED")
				require.Equal(t, "synthetic-concurrent-token", got.GetCredential("access_token"))
				require.Equal(t, service.StatusError, got.Status)
				return
			}
			require.NoError(t, err)
			require.Equal(t, got, &authorized)
			require.Equal(t, "synthetic-new-grant", got.GetCredential("access_token"))
			require.Equal(t, "renamed during authorization", got.Name)
			require.Equal(t, until.Add(-time.Hour), got.RateLimitedAt.UTC())
			require.Equal(t, until, got.RateLimitResetAt.UTC())
			require.Equal(t, until, got.OverloadUntil.UTC())
			require.Equal(t, true, got.Extra["independent_usage_limit"])
			require.Equal(t, tc.status, got.Status)
			require.Equal(t, tc.errorMessage, got.ErrorMessage)
			require.Equal(t, tc.schedulable, got.Schedulable)
			require.Equal(t, tc.cooldown, got.TempUnschedulableReason)
			if tc.cooldown == "" {
				require.Nil(t, got.TempUnschedulableUntil)
			} else {
				require.Equal(t, until, got.TempUnschedulableUntil.UTC())
			}
		})
	}
}

func TestFinalizeOpenAIOAuthReauthorizationPreservesIndependentState(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	client := tx.Client()
	repo := newAccountRepositoryWithSQL(client, tx, nil)
	const authError = "Token revoked (401): synthetic credential"
	const authPause = "OAuth 401: synthetic credential"
	const independentError = "Workspace deactivated (403): synthetic independent fault"
	const independentPause = "synthetic independent scheduling policy"
	now := time.Now().UTC().Truncate(time.Second)
	until := now.Add(time.Hour)
	for _, tc := range []struct {
		name, status, failure, pause            string
		newStatus, newFailure, newPause         string
		wantStatus, wantFailure, wantPause      string
		startsScheduled, stopScheduling         bool
		wantScheduled, rotateToken, extendPause bool
	}{
		{name: "credential error and cooldown", status: service.StatusError, failure: authError, pause: authPause, wantStatus: service.StatusActive, wantScheduled: true},
		{name: "queue recovery error and cooldown", status: service.StatusError, failure: "refresh_error=invalid_grant reauth_error=manual verification required", pause: "openai_oauth_recovery:oauth_401", wantStatus: service.StatusActive, wantScheduled: true},
		{name: "legacy Web metadata on a Codex account", status: service.StatusError, wantStatus: service.StatusError},
		{name: "disabled before authorization", status: service.StatusDisabled, failure: authError, pause: authPause, wantStatus: service.StatusDisabled, wantFailure: authError, wantPause: authPause},
		{name: "disabled during authorization", status: service.StatusError, failure: authError, pause: authPause, newStatus: service.StatusDisabled, newFailure: authError, wantStatus: service.StatusDisabled, wantFailure: authError, wantPause: authPause},
		{name: "standalone manual scheduling off", status: service.StatusActive, pause: authPause, wantStatus: service.StatusActive},
		{name: "scheduling turned off during authorization", status: service.StatusError, failure: authError, startsScheduled: true, stopScheduling: true, wantStatus: service.StatusActive},
		{name: "independent error and pause", status: service.StatusError, failure: independentError, pause: independentPause, wantStatus: service.StatusError, wantFailure: independentError, wantPause: independentPause},
		{name: "new error and pause", status: service.StatusError, failure: authError, pause: authPause, newStatus: service.StatusError, newFailure: independentError, newPause: independentPause, wantStatus: service.StatusError, wantFailure: independentError, wantPause: independentPause},
		{name: "renewed 401 pause", status: service.StatusActive, startsScheduled: true, pause: authPause, extendPause: true, wantStatus: service.StatusActive, wantScheduled: true, wantPause: authPause},
		{name: "concurrent token rotation", status: service.StatusError, failure: authError, pause: authPause, rotateToken: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const email = "synthetic@example.invalid"
			account := mustCreateAccount(t, client, &service.Account{
				Name: "synthetic OAuth account", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
				Status: tc.status, ErrorMessage: tc.failure, Credentials: map[string]any{
					"email": email, "authorized_email": email, "access_token": "synthetic-original",
					"updated_at": now.Format(time.RFC3339),
				},
			})
			initial := client.Account.UpdateOneID(account.ID).SetSchedulable(tc.startsScheduled).SetUpdatedAt(now).
				SetExtra(map[string]any{"openai_login_updated_at": now.Format(time.RFC3339)})
			if tc.pause != "" {
				initial.SetTempUnschedulableUntil(until).SetTempUnschedulableReason(tc.pause)
			}
			require.NoError(t, initial.Exec(ctx))
			before, err := repo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			authorized := *before
			authorized.Credentials = copyJSONMap(before.Credentials)
			authorized.Credentials["access_token"] = "synthetic-new-grant"

			latest := client.Account.UpdateOneID(account.ID).SetName("concurrently renamed").
				SetRateLimitedAt(now).SetRateLimitResetAt(until).SetOverloadUntil(until).
				SetExtra(map[string]any{"independent_usage_limit": true})
			if tc.newStatus != "" {
				latest.SetStatus(tc.newStatus).SetErrorMessage(tc.newFailure)
			}
			if tc.stopScheduling {
				latest.SetSchedulable(false)
			}
			if tc.newPause != "" {
				latest.SetTempUnschedulableReason(tc.newPause)
			}
			if tc.extendPause {
				latest.SetTempUnschedulableUntil(until.Add(time.Minute))
			}
			if tc.rotateToken {
				credentials := copyJSONMap(before.Credentials)
				credentials["access_token"] = "synthetic-concurrent-token"
				latest.SetCredentials(credentials)
			}
			require.NoError(t, latest.Exec(ctx))
			require.NoError(t, repo.UpdateLoginCredentials(ctx, before.ID, map[string]any{"password": "newly saved synthetic password"}))

			err = repo.FinalizeOpenAIOAuthReauthorization(ctx, before, &authorized, email, map[string]any{"openai_oauth_mail_provider_id": 17})
			stored, readErr := repo.GetByID(ctx, account.ID)
			require.NoError(t, readErr)
			if tc.rotateToken {
				require.ErrorContains(t, err, "OPENAI_LOGIN_CREDENTIALS_CHANGED")
				require.Equal(t, "synthetic-concurrent-token", stored.GetCredential("access_token"))
				require.Equal(t, service.StatusError, stored.Status)
				return
			}
			require.NoError(t, err)
			require.Equal(t, stored, &authorized)
			require.Equal(t, "synthetic-new-grant", stored.GetCredential("access_token"))
			require.Equal(t, "newly saved synthetic password", stored.GetCredential("password"))
			require.Equal(t, "concurrently renamed", stored.Name)
			require.Equal(t, now, stored.RateLimitedAt.UTC())
			require.Equal(t, until, stored.RateLimitResetAt.UTC())
			require.Equal(t, until, stored.OverloadUntil.UTC())
			require.Equal(t, true, stored.Extra["independent_usage_limit"])
			require.EqualValues(t, 17, stored.Extra["openai_oauth_mail_provider_id"])
			require.Equal(t, tc.wantStatus, stored.Status)
			require.Equal(t, tc.wantFailure, stored.ErrorMessage)
			require.Equal(t, tc.wantScheduled, stored.Schedulable)
			require.Equal(t, tc.wantPause, stored.TempUnschedulableReason)
			switch {
			case tc.wantPause == "":
				require.Nil(t, stored.TempUnschedulableUntil)
			case tc.extendPause:
				require.Equal(t, until.Add(time.Minute), stored.TempUnschedulableUntil.UTC())
			default:
				require.Equal(t, until, stored.TempUnschedulableUntil.UTC())
			}
		})
	}
}

func TestFinalizeOpenAIOAuthReauthorizationRejectsRowConvertedToCredentialShadow(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	client := tx.Client()
	repo := newAccountRepositoryWithSQL(client, tx, nil)
	parent := mustCreateAccount(t, client, &service.Account{
		Name: "synthetic parent", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "synthetic-parent-token"},
	})
	account := mustCreateAccount(t, client, &service.Account{
		Name: "synthetic OAuth account", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{"email": "synthetic@example.invalid", "access_token": "synthetic-original"},
	})
	before, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	authorized := *before
	authorized.Credentials = copyJSONMap(before.Credentials)
	authorized.Credentials["access_token"] = "synthetic-new-grant"
	require.NoError(t, client.Account.UpdateOneID(account.ID).SetParentAccountID(parent.ID).SetUpstreamProtocol("excel").Exec(ctx))

	err = repo.FinalizeOpenAIOAuthReauthorization(ctx, before, &authorized, "synthetic@example.invalid", nil)
	require.ErrorContains(t, err, "OPENAI_LOGIN_ACCOUNT_CHANGED")
	shadow, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.True(t, shadow.IsCredentialShadow())
	require.Equal(t, "synthetic-original", shadow.GetCredential("access_token"))
	storedParent, err := repo.GetByID(ctx, parent.ID)
	require.NoError(t, err)
	require.Equal(t, "synthetic-parent-token", storedParent.GetCredential("access_token"))
}

func TestFinalizeOpenAIWebAuthorizationRefreshesSchedulerSnapshot(t *testing.T) {
	ctx := context.Background()
	cache := &schedulerCacheRecorder{}
	repo := newAccountRepositoryWithSQL(integrationEntClient, integrationDB, cache)
	before := mustCreateAccount(t, integrationEntClient, &service.Account{
		Name: "synthetic Excel scheduler snapshot", Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb,
		Status: service.StatusError, ErrorMessage: "Unauthorized (401): synthetic old credential",
		Credentials: map[string]any{"client_id": openai.ExcelWebOAuthClientID, "access_token": "synthetic-old-token"},
	})
	require.NoError(t, integrationEntClient.Account.UpdateOneID(before.ID).SetSchedulable(false).Exec(ctx))
	before, err := repo.GetByID(ctx, before.ID)
	require.NoError(t, err)
	authorized := *before
	authorized.Credentials = map[string]any{"client_id": openai.ExcelWebOAuthClientID, "access_token": "synthetic-new-token"}
	require.NoError(t, repo.FinalizeOpenAIWebAuthorization(ctx, before, &authorized, nil))
	require.Len(t, cache.setAccounts, 1)
	require.Equal(t, &authorized, cache.setAccounts[0])
	require.Equal(t, service.StatusActive, cache.setAccounts[0].Status)
	require.True(t, cache.setAccounts[0].Schedulable)
}

func TestAccountLoginCredentialsAtomicPatch(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
	account := mustCreateAccount(t, tx.Client(), &service.Account{
		Name: "login-patch", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{
			"email": "old@example.com", "password": "old-password", "totp_secret": "OLDSECRET",
			"access_token": "original-token", "refresh_token": "original-refresh", "custom": "keep",
			"session": map[string]any{"email": "old@example.com", "password": "nested-password", "totp_secret": "NESTEDSECRET", "access_token": "session-token"},
		},
	})
	password := "  exact password  "
	require.NoError(t, patchAccountLoginCredentials(repo, ctx, account.ID, "OLD@example.com", &password, nil))
	got, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, password, got.Credentials["password"])
	require.Equal(t, "OLDSECRET", got.Credentials["totp_secret"])
	require.Equal(t, "original-token", got.Credentials["access_token"])
	require.Equal(t, "keep", got.Credentials["custom"])
	require.Equal(t, map[string]any{"access_token": "session-token"}, got.Credentials["session"])

	// A changed email clears both canonical and legacy secrets atomically.
	require.NoError(t, patchAccountLoginCredentials(repo, ctx, account.ID, "new@example.com", nil, nil))
	got, err = repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "new@example.com", got.Credentials["email"])
	require.NotContains(t, got.Credentials, "password")
	require.NotContains(t, got.Credentials, "totp_secret")
	require.Equal(t, "original-refresh", got.Credentials["refresh_token"])

	// A stale authorization snapshot cannot revive removed top-level or nested secrets.
	stale := map[string]any{"email": "old@example.com", "password": "stale", "totp_secret": "STALE", "access_token": "new-token", "session": map[string]any{"email": "old@example.com", "password": "stale", "totp_secret": "STALE", "access_token": "new-session"}}
	require.Error(t, repo.UpdateCredentials(ctx, account.ID, stale), "old-identity tokens must not overwrite the account")
	stale["email"] = "new@example.com"
	require.NoError(t, repo.UpdateCredentials(ctx, account.ID, stale))
	got, err = repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "new@example.com", got.Credentials["email"])
	require.NotContains(t, got.Credentials, "password")
	require.NotContains(t, got.Credentials, "totp_secret")
	require.Equal(t, "new-token", got.Credentials["access_token"])
	require.Equal(t, map[string]any{"access_token": "new-session"}, got.Credentials["session"])

	secret := "NEWSECRET"
	require.NoError(t, patchAccountLoginCredentials(repo, ctx, account.ID, "third@example.com", &password, &secret))
	// Existing refresh callers receive the same protection through UpdateCredentials.
	require.Error(t, repo.UpdateCredentials(ctx, account.ID, map[string]any{"access_token": "anonymous-stale-token"}))
	require.NoError(t, repo.UpdateCredentials(ctx, account.ID, map[string]any{"email": "third@example.com", "access_token": "refreshed"}))
	got, err = repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "third@example.com", got.Credentials["email"])
	require.Equal(t, password, got.Credentials["password"])
	require.Equal(t, secret, got.Credentials["totp_secret"])
	require.Equal(t, "refreshed", got.Credentials["access_token"])
	staleAccount := *got
	staleAccount.Name = "authorized-account"
	staleAccount.Credentials = stale
	require.Error(t, repo.UpdateAccountPreservingLogin(ctx, &staleAccount))
	staleAccount.Credentials["email"] = "third@example.com"
	require.NoError(t, repo.FinalizeAccountPreservingLogin(ctx, &staleAccount, "third@example.com"))
	got, err = repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "authorized-account", got.Name)
	require.Equal(t, "third@example.com", got.Credentials["email"])
	require.Equal(t, password, got.Credentials["password"])
	require.Equal(t, secret, got.Credentials["totp_secret"])
	require.Equal(t, "new-token", got.Credentials["access_token"])
	require.NoError(t, repo.UpdateLoginCredentials(ctx, account.ID, map[string]any{"password": "password-only"}))
	got, err = repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "third@example.com", got.Credentials["email"])
	require.Equal(t, "password-only", got.Credentials["password"])
	require.Equal(t, secret, got.Credentials["totp_secret"])
	require.ErrorIs(t, patchAccountLoginCredentials(repo, ctx, -1, "missing@example.com", nil, nil), service.ErrAccountNotFound)
}

func TestAccountLoginCredentialsLegacyMigration(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
	account := mustCreateAccount(t, tx.Client(), &service.Account{
		Name: "legacy-login-patch", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{"session": map[string]any{"email": "legacy@example.com", "password": "legacy-password", "totp_secret": "LEGACY", "cookie_header": "session=token"}},
	})
	require.NoError(t, patchAccountLoginCredentials(repo, ctx, account.ID, "legacy@example.com", nil, nil))
	got, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "legacy-password", got.Credentials["password"])
	require.Equal(t, "LEGACY", got.Credentials["totp_secret"])
	require.Equal(t, map[string]any{"cookie_header": "session=token"}, got.Credentials["session"])
}

func TestAccountLoginCredentialsConflictingLegacySession(t *testing.T) {
	for _, action := range []string{"patch", "refresh", "cas"} {
		t.Run(action, func(t *testing.T) {
			tx := testEntTx(t)
			ctx := dbent.NewTxContext(context.Background(), tx)
			repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
			account := mustCreateAccount(t, tx.Client(), &service.Account{
				Name: "conflicting-legacy", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
				Credentials: map[string]any{
					"email": "new@example.test", "access_token": "original-token",
					"session": map[string]any{"email": "old@example.test", "password": "synthetic old password", "totp_secret": "JBSWY3DPEHPK3PXP"},
				},
			})
			switch action {
			case "patch":
				require.NoError(t, patchAccountLoginCredentials(repo, ctx, account.ID, "new@example.test", nil, nil))
			case "refresh":
				require.NoError(t, repo.UpdateCredentials(ctx, account.ID, map[string]any{"email": "new@example.test", "access_token": "refreshed"}))
			case "cas":
				expected := account.Credentials
				account.Credentials = map[string]any{"email": "new@example.test", "access_token": "refreshed"}
				require.NoError(t, repo.CompareAndSwapAccountPreservingLogin(ctx, account, expected))
			}
			got, err := repo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			require.Equal(t, "new@example.test", got.GetCredential("email"))
			require.NotContains(t, got.Credentials, "password")
			require.NotContains(t, got.Credentials, "totp_secret")
			if session, ok := got.Credentials["session"].(map[string]any); ok {
				require.NotContains(t, session, "password")
				require.NotContains(t, session, "totp_secret")
			}
		})
	}
}

func TestAccountLoginCredentialsBulkKeepsEachAccountsInputs(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
	accounts := []struct{ email, password, totp, accountType string }{
		{"first@example.test", "  first synthetic password  ", "JBSWY3DPEHPK3PXP", service.AccountTypeWeb},
		{"second@example.test", " second synthetic password ", "JBSWY3DPEHPK3PXQ", service.AccountTypeOAuth},
	}
	var ids []int64
	for _, fixture := range accounts {
		account := mustCreateAccount(t, tx.Client(), &service.Account{
			Name: fixture.email, Platform: service.PlatformOpenAI, Type: fixture.accountType,
			Credentials: map[string]any{"email": fixture.email, "access_token": "original-token"},
		})
		ids = append(ids, account.ID)
		rows, err := repo.BulkUpdate(ctx, []int64{account.ID}, service.AccountBulkUpdate{
			PatchOpenAILoginInputs: true,
			Credentials:            map[string]any{"password": fixture.password, "totp_secret": fixture.totp},
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, rows)
	}
	rows, err := repo.BulkUpdate(ctx, ids, service.AccountBulkUpdate{Credentials: map[string]any{
		"model_mapping": map[string]any{"alias": "target"},
	}})
	require.NoError(t, err)
	require.EqualValues(t, 2, rows)
	for i, id := range ids {
		got, err := repo.GetByID(ctx, id)
		require.NoError(t, err)
		fixture := accounts[i]
		require.Equal(t, fixture.email, got.GetCredential("email"))
		require.True(t, fixture.password == got.GetCredential("password"), "stored password differs")
		require.True(t, fixture.totp == got.GetCredential("totp_secret"), "stored TOTP seed differs")
		require.Equal(t, map[string]any{"alias": "target"}, got.Credentials["model_mapping"])
	}
	const sharedPassword = "  shared synthetic password  "
	rows, err = repo.BulkUpdate(ctx, ids, service.AccountBulkUpdate{
		PatchOpenAILoginInputs: true, Credentials: map[string]any{"password": sharedPassword},
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, rows)
	for i, id := range ids {
		got, err := repo.GetByID(ctx, id)
		require.NoError(t, err)
		require.True(t, sharedPassword == got.GetCredential("password"), "shared password was not applied")
		require.True(t, accounts[i].totp == got.GetCredential("totp_secret"), "stored TOTP seed differs")
	}
	rows, err = repo.BulkUpdate(ctx, ids, service.AccountBulkUpdate{
		PatchOpenAILoginInputs: true, Credentials: map[string]any{"email": accounts[1].email},
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, rows)
	changed, err := repo.GetByID(ctx, ids[0])
	require.NoError(t, err)
	require.Equal(t, accounts[1].email, changed.GetCredential("email"))
	require.NotContains(t, changed.Credentials, "password")
	require.NotContains(t, changed.Credentials, "totp_secret")
	unchanged, err := repo.GetByID(ctx, ids[1])
	require.NoError(t, err)
	require.True(t, sharedPassword == unchanged.GetCredential("password"), "shared password was not retained")
	require.True(t, accounts[1].totp == unchanged.GetCredential("totp_secret"), "stored TOTP seed differs")
}

func TestAccountLoginCredentialsLegacyIdentityInitialization(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
	account := mustCreateAccount(t, tx.Client(), &service.Account{
		Name: "legacy-empty-identity", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "imported-token"},
	})
	account.Credentials = map[string]any{"access_token": "first-token"}
	require.NoError(t, repo.FinalizeAccountPreservingLogin(ctx, account, ""))
	account.Credentials = map[string]any{"email": "initialized@example.com", "access_token": "second-token"}
	require.NoError(t, repo.FinalizeAccountPreservingLogin(ctx, account, ""))
	got, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "initialized@example.com", got.Credentials["email"])
	account.Credentials = map[string]any{"email": "stale@example.com", "access_token": "stale-token"}
	require.Error(t, repo.FinalizeAccountPreservingLogin(ctx, account, ""))
	got, err = repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "initialized@example.com", got.Credentials["email"])
	require.Equal(t, "second-token", got.Credentials["access_token"])
}

func TestAccountLoginCredentialsLegacyJWTIdentityInitializationAndRefresh(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
	legacyJWT := "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString([]byte(`{"email":"first@example.com"}`)) + ".test"
	account := mustCreateAccount(t, tx.Client(), &service.Account{
		Name: "legacy-jwt-before-new-login", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{"email": "first@example.com", "access_token": legacyJWT, "refresh_token": "legacy-refresh"},
	})
	beforeInitialization := copyJSONMap(account.Credentials)
	require.NotContains(t, beforeInitialization, "authorized_email")
	// The service derives this identity from the old JWT, not the new login input.
	// A metadata edit during extraction must survive this narrow marker mutation.
	require.NoError(t, tx.Client().Account.UpdateOneID(account.ID).SetName("concurrent-metadata").Exec(ctx))
	require.NoError(t, repo.InitializeAccountAuthorizedEmail(ctx, account.ID, "first@example.com", beforeInitialization))
	initialized, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "concurrent-metadata", initialized.Name)
	require.Equal(t, "first@example.com", initialized.Credentials["authorized_email"])
	require.Equal(t, legacyJWT, initialized.Credentials["access_token"])

	// Neither a stale initializer nor a matching snapshot may replace an existing marker.
	require.Error(t, repo.InitializeAccountAuthorizedEmail(ctx, account.ID, "other@example.com", beforeInitialization))
	require.Error(t, repo.InitializeAccountAuthorizedEmail(ctx, account.ID, "other@example.com", initialized.Credentials))
	require.NoError(t, repo.UpdateLoginCredentials(ctx, account.ID, map[string]any{"email": "second@example.com", "password": "second-password"}))
	got, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	// Generic OAuth refresh copies current credentials and merges tokenInfo.Email=A.
	refreshed := copyJSONMap(got.Credentials)
	refreshed["email"] = "first@example.com"
	refreshed["access_token"] = "refreshed-first-token"
	refreshed["refresh_token"] = "rotated-first-refresh"
	require.NoError(t, repo.UpdateCredentials(ctx, account.ID, refreshed))
	got, err = repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "second@example.com", got.Credentials["email"])
	require.Equal(t, "second-password", got.Credentials["password"])
	require.Equal(t, "first@example.com", got.Credentials["authorized_email"])
	require.Equal(t, "refreshed-first-token", got.Credentials["access_token"])
	require.Equal(t, "rotated-first-refresh", got.Credentials["refresh_token"])
}

func TestSIWCParentIdentityCASPostgres(t *testing.T) {
	const email = "synthetic@example.invalid"
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
	for _, tc := range []struct {
		name    string
		edit    func(map[string]any)
		applies bool
		stale   bool
	}{
		{name: "stale proof can be replaced using the current snapshot", applies: true, stale: true, edit: func(map[string]any) {}},
		{name: "unrelated settings and pending login inputs", applies: true, edit: func(current map[string]any) {
			current["email"] = "pending@example.invalid"
			current["password"] = "synthetic-new-password"
			current["model_mapping"] = map[string]any{"synthetic-model": "synthetic-current-model"}
			current["session"].(map[string]any)["totp_secret"] = "SYNTHETICNEWSEED"
		}},
		{name: "changed nested access token", edit: func(current map[string]any) {
			current["session"].(map[string]any)["access_token"] = "synthetic-rotated-access"
		}},
		{name: "changed refresh token", edit: func(current map[string]any) {
			current["refresh_token"] = "synthetic-rotated-refresh"
		}},
		{name: "added top-level access token takes precedence", edit: func(current map[string]any) {
			current["access_token"] = "synthetic-new-access"
		}},
		{name: "changed nested client ID", edit: func(current map[string]any) {
			current["session"].(map[string]any)["client_id"] = "synthetic-other-client"
		}},
		{name: "changed authorized email", edit: func(current map[string]any) {
			current["authorized_email"] = "other@example.invalid"
		}},
		{name: "already initialized", edit: func(current map[string]any) {
			service.RecordOpenAIAuthorizedIdentity(current, email)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := mustCreateAccount(t, tx.Client(), &service.Account{
				Name: "synthetic legacy parent", Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb,
				Credentials: map[string]any{
					"email": email, "password": "synthetic-old-password", "refresh_token": "synthetic-old-refresh",
					"session": map[string]any{"access_token": "synthetic-signed-access", "totp_secret": "SYNTHETICOLDSEED"},
				},
			})
			if tc.stale {
				stale := copyJSONMap(account.Credentials)
				service.RecordOpenAIAuthorizedIdentity(stale, email)
				stale["refresh_token"] = "synthetic-rotated-refresh"
				require.NoError(t, tx.Client().Account.UpdateOneID(account.ID).SetCredentials(stale).Exec(ctx))
			}
			snapshot, err := repo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			verified := copyJSONMap(snapshot.Credentials)
			service.RecordOpenAIAuthorizedIdentity(verified, email)
			marker, ok := verified[service.OpenAIAuthorizedIdentityCredentialKey].(string)
			require.True(t, ok)
			updated := copyJSONMap(snapshot.Credentials)
			updated["session"] = copyJSONMap(snapshot.Credentials["session"].(map[string]any))
			tc.edit(updated)
			require.NoError(t, tx.Client().Account.UpdateOneID(account.ID).SetCredentials(updated).SetName("synthetic concurrent name").Exec(ctx))

			applied, err := repo.InitializeSIWCShadowParentIdentity(ctx, snapshot, email, marker)
			require.NoError(t, err)
			require.Equal(t, tc.applies, applied)
			if tc.applies {
				updated["authorized_email"] = email
				updated[service.OpenAIAuthorizedIdentityCredentialKey] = marker
			}
			current, err := repo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			require.Equal(t, "synthetic concurrent name", current.Name)
			require.Equal(t, updated, current.Credentials)
			if tc.applies {
				require.NoError(t, service.ValidateSIWCShadowParent(current))
				applied, err = repo.InitializeSIWCShadowParentIdentity(ctx, current, "other@example.invalid", "synthetic-replacement-marker")
				require.NoError(t, err)
				require.False(t, applied)
			}
		})
	}
}

func TestAccountLoginCredentialsRefreshUsesAuthorizedIdentity(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
	account := mustCreateAccount(t, tx.Client(), &service.Account{
		Name: "separate-token-identity", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{"email": "first@example.com", "authorized_email": "first@example.com", "access_token": "first-token", "refresh_token": "first-refresh"},
	})
	// A failed login leaves the old authorized tokens usable with newly saved inputs.
	require.NoError(t, repo.UpdateLoginCredentials(ctx, account.ID, map[string]any{"email": "second@example.com", "password": "second-password", "totp_secret": "SECOND"}))
	refresh := map[string]any{"email": "first@example.com", "authorized_email": "first@example.com", "access_token": "refreshed-first-token", "refresh_token": "rotated-first-refresh"}
	beforeRefresh := copyJSONMap(account.Credentials)
	account.Credentials = refresh
	require.NoError(t, repo.CompareAndSwapAccountPreservingLogin(ctx, account, beforeRefresh))
	require.NoError(t, repo.UpdateCredentials(ctx, account.ID, refresh))
	got, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "second@example.com", got.Credentials["email"])
	require.Equal(t, "second-password", got.Credentials["password"])
	require.Equal(t, "SECOND", got.Credentials["totp_secret"])
	require.Equal(t, "first@example.com", got.Credentials["authorized_email"])
	require.Equal(t, "rotated-first-refresh", got.Credentials["refresh_token"])
	// An older refresh producer can identify tokens by email without dropping the marker.
	require.NoError(t, repo.UpdateCredentials(ctx, account.ID, map[string]any{"email": "first@example.com", "access_token": "marker-preserved-token"}))
	got, err = repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "first@example.com", got.Credentials["authorized_email"])
	require.Equal(t, "second@example.com", got.Credentials["email"])

	// Once the second identity finishes authorization, first-identity refreshes are stale.
	beforeReplacement := copyJSONMap(got.Credentials)
	account.Credentials = map[string]any{"email": "second@example.com", "authorized_email": "second@example.com", "access_token": "second-token"}
	require.NoError(t, repo.FinalizeAccountPreservingLogin(ctx, account, "second@example.com"))
	staleRefresh := *account
	staleRefresh.Credentials = refresh
	require.Error(t, repo.CompareAndSwapAccountPreservingLogin(ctx, &staleRefresh, beforeReplacement))
	require.Error(t, repo.UpdateCredentials(ctx, account.ID, refresh))
	got, err = repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "second@example.com", got.Credentials["authorized_email"])
	require.Equal(t, "second-token", got.Credentials["access_token"])
}

func TestAccountLoginCredentialsIdentityAndRestoreCAS(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
	account := mustCreateAccount(t, tx.Client(), &service.Account{
		Name: "identity-cas", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{"email": "first@example.com", "password": "first", "access_token": "original-token"},
	})
	original := *account
	candidate := *account
	candidate.Name = "finished-authorization"
	candidate.Credentials = map[string]any{"email": "first@example.com", "access_token": "authorized-token"}
	require.NoError(t, repo.UpdateLoginCredentials(ctx, account.ID, map[string]any{"email": "second@example.com", "password": "second"}))
	require.Error(t, repo.FinalizeAccountPreservingLogin(ctx, &candidate, "first@example.com"))
	got, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "identity-cas", got.Name)
	require.Equal(t, "second@example.com", got.Credentials["email"])
	require.Equal(t, "second", got.Credentials["password"])
	require.Equal(t, "original-token", got.Credentials["access_token"])

	// A finalization for the current identity keeps secrets submitted while it ran.
	candidate.Credentials["email"] = "second@example.com"
	require.NoError(t, repo.FinalizeAccountPreservingLogin(ctx, &candidate, "SECOND@example.com"))
	written := copyJSONMap(candidate.Credentials)
	require.NoError(t, repo.UpdateLoginCredentials(ctx, account.ID, map[string]any{"password": "latest-password"}))
	require.NoError(t, repo.RestoreAccountPreservingLogin(ctx, &original, written))
	got, err = repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "original-token", got.Credentials["access_token"])
	require.Equal(t, "second@example.com", got.Credentials["email"])
	require.Equal(t, "latest-password", got.Credentials["password"])

	// Another request's token update makes compensation obsolete.
	require.NoError(t, repo.FinalizeAccountPreservingLogin(ctx, &candidate, "second@example.com"))
	written = copyJSONMap(candidate.Credentials)
	require.NoError(t, repo.UpdateCredentials(ctx, account.ID, map[string]any{"email": "second@example.com", "access_token": "newer-token"}))
	require.Error(t, repo.RestoreAccountPreservingLogin(ctx, &original, written))
	got, err = repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, "newer-token", got.Credentials["access_token"])
	require.Equal(t, "finished-authorization", got.Name)
}

func TestAccountLoginCredentialsCallerTransactionRollback(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := newAccountRepositoryWithSQL(client, integrationDB, nil)
	account := mustCreateAccount(t, client, &service.Account{
		Name: "login-rollback", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: map[string]any{"email": "original@example.com", "access_token": "token"},
	})
	t.Cleanup(func() { _ = client.Account.DeleteOneID(account.ID).Exec(ctx) })
	var before, after int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT count(*) FROM scheduler_outbox WHERE account_id = $1", account.ID).Scan(&before))
	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, repo.UpdateLoginCredentials(dbent.NewTxContext(ctx, tx), account.ID, map[string]any{"email": "changed@example.com", "password": "changed"}))
	require.NoError(t, tx.Rollback())
	got, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, account.Credentials, got.Credentials)
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT count(*) FROM scheduler_outbox WHERE account_id = $1", account.ID).Scan(&after))
	require.Equal(t, before, after)
}

func TestAccountLoginCredentialsConcurrentIdentityChange(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := newAccountRepositoryWithSQL(client, integrationDB, nil)
	for _, finalize := range []bool{false, true} {
		t.Run(map[bool]string{false: "refresh", true: "finalize"}[finalize], func(t *testing.T) {
			account := mustCreateAccount(t, client, &service.Account{
				Name: "concurrent-identity", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
				Credentials: map[string]any{"email": "first@example.com", "access_token": "original-token"},
			})
			t.Cleanup(func() { _ = client.Account.DeleteOneID(account.ID).Exec(ctx) })
			candidate := *account
			candidate.Credentials = map[string]any{"email": "first@example.com", "access_token": "stale-result-token"}
			tx, err := client.Tx(ctx)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			require.NoError(t, repo.UpdateLoginCredentials(dbent.NewTxContext(ctx, tx), account.ID, map[string]any{"email": "second@example.com", "password": "second-password"}))
			started := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				close(started)
				if finalize {
					done <- repo.FinalizeAccountPreservingLogin(ctx, &candidate, "first@example.com")
				} else {
					done <- repo.UpdateCredentials(ctx, account.ID, candidate.Credentials)
				}
			}()
			<-started
			require.NoError(t, tx.Commit())
			require.ErrorContains(t, <-done, "account login identity changed")
			got, err := repo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			require.Equal(t, "second@example.com", got.Credentials["email"])
			require.Equal(t, "second-password", got.Credentials["password"])
			require.Equal(t, "original-token", got.Credentials["access_token"])
		})
	}
}

func TestAccountLoginCredentialsStaleMetadataEdit(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := newAccountRepositoryWithSQL(client, integrationDB, nil)
	account := mustCreateAccount(t, client, &service.Account{
		Name: "concurrent-metadata", Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb,
		Credentials: map[string]any{"email": "account@example.test", "password": "synthetic old password", "totp_secret": "JBSWY3DPEHPK3PXP"},
	})
	t.Cleanup(func() { _ = client.Account.DeleteOneID(account.ID).Exec(ctx) })
	stale, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	const password, totp = "  synthetic new password  ", "JBSWY3DPEHPK3PXQ"
	require.NoError(t, repo.UpdateLoginCredentials(ctx, account.ID, map[string]any{"password": password, "totp_secret": totp}))
	notes := "ordinary metadata edit"
	stale.Notes = &notes
	err = repo.UpdateWithAccountBillingSettings(ctx, stale, service.AccountBillingSettingsUpdate{
		SetNotes: true, ExpectedOpenAICredentials: stale.Credentials,
	})
	require.ErrorContains(t, err, "account credentials changed during editing")
	latest, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.True(t, password == latest.GetCredential("password"), "new password was overwritten")
	require.True(t, totp == latest.GetCredential("totp_secret"), "new TOTP seed was overwritten")
	require.Nil(t, latest.Notes)

	latest.Notes = &notes
	require.NoError(t, repo.UpdateWithAccountBillingSettings(ctx, latest, service.AccountBillingSettingsUpdate{
		SetNotes: true, ExpectedOpenAICredentials: latest.Credentials,
	}))
	stored, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, &notes, stored.Notes)
	require.True(t, password == stored.GetCredential("password"), "new password was overwritten on retry")
	require.True(t, totp == stored.GetCredential("totp_secret"), "new TOTP seed was overwritten on retry")
}

func TestAccountLoginCredentialsConcurrentTokenUpdate(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := newAccountRepositoryWithSQL(client, integrationDB, nil)
	for _, tc := range []struct {
		name                      string
		patchFirst, accountUpdate bool
	}{
		{"patch-before-refresh", true, false},
		{"refresh-before-patch", false, false},
		{"patch-before-authorize", true, true},
		{"authorize-before-patch", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := mustCreateAccount(t, client, &service.Account{
				Name: "concurrent-login", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
				Credentials: map[string]any{"email": "old@example.com", "password": "old", "access_token": "old-token"},
			})
			t.Cleanup(func() { _ = client.Account.DeleteOneID(account.ID).Exec(ctx) })
			password := "new-password"
			patch := func(ctx context.Context) error {
				return patchAccountLoginCredentials(repo, ctx, account.ID, "old@example.com", &password, nil)
			}
			token := func(ctx context.Context) error {
				credentials := map[string]any{"email": "old@example.com", "password": "old", "access_token": "new-token"}
				if tc.accountUpdate {
					stale := *account
					stale.Credentials = credentials
					stale.Name = "authorized"
					return repo.FinalizeAccountPreservingLogin(ctx, &stale, "old@example.com")
				}
				return repo.UpdateCredentials(ctx, account.ID, credentials)
			}
			first, second := patch, token
			if !tc.patchFirst {
				first, second = token, patch
			}
			tx, err := client.Tx(ctx)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			require.NoError(t, first(dbent.NewTxContext(ctx, tx)))
			started := make(chan struct{})
			done := make(chan error, 1)
			go func() { close(started); done <- second(ctx) }()
			<-started
			require.NoError(t, tx.Commit())
			require.NoError(t, <-done)
			got, err := repo.GetByID(ctx, account.ID)
			require.NoError(t, err)
			require.Equal(t, "old@example.com", got.Credentials["email"])
			require.Equal(t, password, got.Credentials["password"])
			require.Equal(t, "new-token", got.Credentials["access_token"])
			if tc.accountUpdate {
				require.Equal(t, "authorized", got.Name)
			}
		})
	}
}
