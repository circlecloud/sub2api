//go:build integration

package repository

import (
	"context"
	"encoding/base64"
	"testing"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

var _ service.AccountLoginCredentialsRepository = (*accountRepository)(nil)
var _ service.AccountLoginFinalizationRepository = (*accountRepository)(nil)
var _ service.AccountLoginTokenSnapshotRepository = (*accountRepository)(nil)
var _ service.AccountLoginAuthorizedIdentityRepository = (*accountRepository)(nil)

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
