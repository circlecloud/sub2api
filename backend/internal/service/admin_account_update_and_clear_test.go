//go:build unit

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "modernc.org/sqlite"
)

type updateAndClearAccountRepo struct {
	AccountRepository
	client                *dbent.Client
	failClearTemp         bool
	lockedAccountOverride *Account
	lockedReadCalls       int
	afterCommit           func()
}

func (r *updateAndClearAccountRepo) clientFor(ctx context.Context) *dbent.Client {
	if tx := dbent.TxFromContext(ctx); tx != nil {
		return tx.Client()
	}
	return r.client
}

func (r *updateAndClearAccountRepo) WithLockedAccount(ctx context.Context, id int64, fn func(context.Context, *Account) error) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	account, err := r.GetByID(txCtx, id)
	if err != nil {
		return err
	}
	r.lockedReadCalls++
	if r.lockedAccountOverride != nil {
		override := *r.lockedAccountOverride
		override.Credentials = maps.Clone(r.lockedAccountOverride.Credentials)
		override.Extra = maps.Clone(r.lockedAccountOverride.Extra)
		account = &override
	}
	if err := fn(txCtx, account); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if r.afterCommit != nil {
		r.afterCommit()
	}
	return nil
}

func (r *updateAndClearAccountRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	entity, err := r.clientFor(ctx).Account.Query().Where(dbaccount.IDEQ(id)).Only(ctx)
	if err != nil {
		return nil, err
	}
	errorMessage := ""
	if entity.ErrorMessage != nil {
		errorMessage = *entity.ErrorMessage
	}
	tempReason := ""
	if entity.TempUnschedulableReason != nil {
		tempReason = *entity.TempUnschedulableReason
	}
	return &Account{
		ID:                      entity.ID,
		Name:                    entity.Name,
		Platform:                entity.Platform,
		Type:                    entity.Type,
		Credentials:             entity.Credentials,
		Extra:                   entity.Extra,
		Status:                  entity.Status,
		ErrorMessage:            errorMessage,
		Schedulable:             entity.Schedulable,
		Concurrency:             entity.Concurrency,
		Priority:                entity.Priority,
		TempUnschedulableUntil:  entity.TempUnschedulableUntil,
		TempUnschedulableReason: tempReason,
		RateLimitedAt:           entity.RateLimitedAt,
		RateLimitResetAt:        entity.RateLimitResetAt,
		OverloadUntil:           entity.OverloadUntil,
	}, nil
}

func (r *updateAndClearAccountRepo) Update(ctx context.Context, account *Account) error {
	_, err := r.clientFor(ctx).Account.UpdateOneID(account.ID).
		SetCredentials(account.Credentials).
		SetExtra(account.Extra).
		SetStatus(account.Status).
		SetErrorMessage(account.ErrorMessage).
		SetSchedulable(account.Schedulable).
		Save(ctx)
	return err
}

func (r *updateAndClearAccountRepo) ClearError(ctx context.Context, id int64) error {
	_, err := r.clientFor(ctx).Account.UpdateOneID(id).
		SetStatus(StatusActive).
		SetErrorMessage("").
		SetSchedulable(true).
		Save(ctx)
	return err
}

func (r *updateAndClearAccountRepo) ClearRateLimit(ctx context.Context, id int64) error {
	_, err := r.clientFor(ctx).Account.UpdateOneID(id).
		ClearRateLimitedAt().
		ClearRateLimitResetAt().
		ClearOverloadUntil().
		Save(ctx)
	return err
}

func (r *updateAndClearAccountRepo) ClearAntigravityQuotaScopes(context.Context, int64) error {
	return nil
}

func (r *updateAndClearAccountRepo) ClearModelRateLimits(context.Context, int64) error {
	return nil
}

func (r *updateAndClearAccountRepo) ClearTempUnschedulable(ctx context.Context, id int64) error {
	if r.failClearTemp {
		return errors.New("clear temp state failed")
	}
	_, err := r.clientFor(ctx).Account.UpdateOneID(id).
		ClearTempUnschedulableUntil().
		ClearTempUnschedulableReason().
		Save(ctx)
	return err
}

type updateAndClearRuntimeBlocker struct {
	cleared []int64
}

type updateAndClearTokenInvalidator struct {
	calls   int
	ctxErr  error
	account *Account
}

func (i *updateAndClearTokenInvalidator) InvalidateToken(ctx context.Context, account *Account) error {
	i.calls++
	i.ctxErr = ctx.Err()
	i.account = account
	return nil
}

func (*updateAndClearRuntimeBlocker) BlockAccountScheduling(*Account, time.Time, string) {}

func (b *updateAndClearRuntimeBlocker) ClearAccountSchedulingBlock(accountID int64) {
	b.cleared = append(b.cleared, accountID)
}

func newUpdateAndClearTestClient(t *testing.T) *dbent.Client {
	t.Helper()
	dsn := fmt.Sprintf("file:update_and_clear_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	driver := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(driver)))
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func createErroredUpdateAndClearAccount(t *testing.T, client *dbent.Client) int64 {
	t.Helper()
	now := time.Now().UTC()
	entity, err := client.Account.Create().
		SetName("reauth-target").
		SetPlatform(PlatformOpenAI).
		SetType(AccountTypeOAuth).
		SetCredentials(map[string]any{
			"access_token":   "old-access",
			"model_mapping":  map[string]any{"alias": "gpt-existing"},
			"_token_version": int64(7),
		}).
		SetExtra(map[string]any{
			"model_rate_limits":        map[string]any{"gpt-5": map[string]any{"reason": "limited"}},
			"antigravity_quota_scopes": map[string]any{"scope": "blocked"},
			"operator_note":            "keep",
		}).
		SetStatus(StatusError).
		SetErrorMessage("expired credential").
		SetSchedulable(false).
		SetConcurrency(1).
		SetPriority(1).
		SetRateLimitedAt(now).
		SetRateLimitResetAt(now.Add(time.Hour)).
		SetOverloadUntil(now.Add(time.Hour)).
		SetTempUnschedulableUntil(now.Add(time.Hour)).
		SetTempUnschedulableReason("refresh failed").
		Save(context.Background())
	require.NoError(t, err)
	return entity.ID
}

func TestAdminOpenAILoginCredentialsSurviveAccountEdits(t *testing.T) {
	const oldPassword, newPassword = "  original fixture  ", "  replacement fixture  "
	const oldTOTP, newTOTP = "JBSWY3DPEHPK3PXP", "JBSWY3DPEHPK3PXQ"
	for _, accountType := range []string{AccountTypeWeb, AccountTypeOAuth} {
		for _, tt := range []struct {
			name                   string
			credentials            map[string]any
			wantEmail              string
			wantPassword, wantTOTP string
		}{
			{"omitted", map[string]any{"model_mapping": map[string]any{"alias": "gpt-existing"}}, "first@example.test", oldPassword, oldTOTP},
			{"explicit", map[string]any{"password": newPassword, "totp_secret": newTOTP}, "first@example.test", newPassword, newTOTP},
			{"clear", map[string]any{"password": "", "totp_secret": ""}, "first@example.test", "", ""},
			{"different identity", map[string]any{"email": "second@example.test", "password": newPassword}, "second@example.test", newPassword, ""},
		} {
			t.Run(accountType+"/"+tt.name, func(t *testing.T) {
				ctx := context.Background()
				client := newUpdateAndClearTestClient(t)
				accountID := createErroredUpdateAndClearAccount(t, client)
				_, err := client.Account.UpdateOneID(accountID).SetType(accountType).SetCredentials(map[string]any{
					"email": "first@example.test", "password": oldPassword, "totp_secret": oldTOTP,
					"session": map[string]any{"password": "legacy fixture", "totp_secret": newTOTP, "access_token": "session-token"},
				}).Save(ctx)
				require.NoError(t, err)
				repo := &updateAndClearAccountRepo{client: client}
				svc := &adminServiceImpl{accountRepo: repo, entClient: client}
				_, err = svc.UpdateAccount(ctx, accountID, &UpdateAccountInput{Credentials: tt.credentials})
				require.NoError(t, err)
				stored, err := repo.GetByID(ctx, accountID)
				require.NoError(t, err)
				require.Equal(t, tt.wantEmail, stored.GetCredential("email"))
				require.True(t, tt.wantPassword == stored.GetCredential("password"), "stored password differs")
				require.True(t, tt.wantTOTP == stored.GetCredential("totp_secret"), "stored TOTP seed differs")
				if session, ok := stored.Credentials["session"].(map[string]any); ok {
					_, legacyPassword := session["password"]
					_, legacyTOTP := session["totp_secret"]
					require.False(t, legacyPassword || legacyTOTP, "legacy login secrets remained")
				}
			})
		}
	}
}

func TestAdminOpenAICreateKeepsEachAccountsLoginCredentials(t *testing.T) {
	ctx := context.Background()
	_, _, _, repo, _ := newOpenAILoginServiceForTest()
	svc := &adminServiceImpl{accountRepo: repo}
	inputs := []CreateAccountInput{
		{Name: "first", Platform: PlatformOpenAI, Type: AccountTypeWeb, SkipDefaultGroupBind: true,
			Credentials: map[string]any{"email": "first@example.test", "password": "  first! fixture  ", "totp_secret": "JBSWY3DPEHPK3PXP"}},
		{Name: "second", Platform: PlatformOpenAI, Type: AccountTypeOAuth, SkipDefaultGroupBind: true,
			Credentials: map[string]any{"email": "second@example.test", "password": " second! fixture ", "totp_secret": "JBSWY3DPEHPK3PXQ"}},
	}
	var ids []int64
	for _, input := range inputs {
		input.Credentials = maps.Clone(input.Credentials)
		account, err := svc.CreateAccount(ctx, &input)
		require.NoError(t, err)
		ids = append(ids, account.ID)
	}
	require.NotEqual(t, ids[0], ids[1])
	for i, id := range ids {
		stored, err := repo.GetByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, inputs[i].Credentials["email"], stored.GetCredential("email"))
		require.True(t, inputs[i].Credentials["password"] == stored.GetCredential("password"), "stored password differs")
		require.True(t, inputs[i].Credentials["totp_secret"] == stored.GetCredential("totp_secret"), "stored TOTP seed differs")
	}
}

func TestBulkOpenAIAccountEditAcceptsLoginFieldsForCompatibleTargets(t *testing.T) {
	accounts := []*Account{
		{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeWeb},
		{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
		{ID: 3, Platform: PlatformGrok, Type: AccountTypeOAuth},
	}
	for _, size := range []int{1, 2, 3} {
		var ids []int64
		for _, account := range accounts[:size] {
			ids = append(ids, account.ID)
		}
		repo := &longContextBillingRepoStub{accounts: accounts[:size]}
		svc := &adminServiceImpl{accountRepo: repo}
		result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
			AccountIDs: ids, Credentials: map[string]any{"password": "  synthetic shared password  "},
		})
		if size == 3 {
			require.ErrorContains(t, err, "OpenAI login credential updates require OpenAI Web or OAuth accounts")
			require.Zero(t, repo.bulkUpdateCalls)
		} else {
			require.NoError(t, err)
			require.Equal(t, ids, result.SuccessIDs)
			require.Equal(t, 1, repo.bulkUpdateCalls)
		}
	}
}

func TestUpdateAccountAndClearErrorKeepsLoginSecretsForSameIdentity(t *testing.T) {
	const password, newPassword = "  original fixture  ", "  synthetic replacement  "
	const totp = "JBSWY3DPEHPK3PXP"
	for _, tt := range []struct {
		name                   string
		credentials            map[string]any
		wantPassword, wantTOTP string
	}{
		{"same identity", map[string]any{"email": "FIRST@example.test"}, password, totp},
		{"new identity", map[string]any{"email": "second@example.test"}, "", ""},
		{"new user ID", map[string]any{"chatgpt_user_id": "other-user"}, "", ""},
		{"new identity with replacement", map[string]any{"email": "second@example.test", "password": newPassword}, newPassword, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			client := newUpdateAndClearTestClient(t)
			accountID := createErroredUpdateAndClearAccount(t, client)
			_, err := client.Account.UpdateOneID(accountID).SetCredentials(map[string]any{
				"email": "first@example.test", "chatgpt_user_id": "first-user",
				"session": map[string]any{"password": password, "totp_secret": totp, "access_token": "legacy-access"},
			}).Save(ctx)
			require.NoError(t, err)
			repo := &updateAndClearAccountRepo{client: client}
			svc := &adminServiceImpl{accountRepo: repo, entClient: client}
			tt.credentials["access_token"] = "next-access"
			_, err = svc.UpdateAccountAndClearError(ctx, accountID, &UpdateAccountInput{
				Credentials: tt.credentials, OpenAICredentialMode: OpenAICredentialModeSession,
				RequiredPlatform: PlatformOpenAI, AllowedCurrentTypes: []string{AccountTypeOAuth},
			})
			require.NoError(t, err)
			stored, err := repo.GetByID(ctx, accountID)
			require.NoError(t, err)
			require.Equal(t, "next-access", stored.GetCredential("access_token"))
			require.True(t, tt.wantPassword == stored.GetCredential("password"), "stored password differs")
			require.True(t, tt.wantTOTP == stored.GetCredential("totp_secret"), "stored TOTP seed differs")
			if session, ok := stored.Credentials["session"].(map[string]any); ok {
				_, oldPassword := session["password"]
				_, oldTOTP := session["totp_secret"]
				require.False(t, oldPassword || oldTOTP, "legacy login secrets remained")
			}
		})
	}
}

func TestUpdateAccountAndClearErrorCommitsAllStateTogether(t *testing.T) {
	client := newUpdateAndClearTestClient(t)
	accountID := createErroredUpdateAndClearAccount(t, client)
	repo := &updateAndClearAccountRepo{client: client}
	blocker := &updateAndClearRuntimeBlocker{}
	svc := &adminServiceImpl{accountRepo: repo, entClient: client, runtimeBlocker: blocker}

	updated, err := svc.UpdateAccountAndClearError(context.Background(), accountID, &UpdateAccountInput{
		Credentials:         map[string]any{"access_token": "new-access", "refresh_token": "new-refresh"},
		Extra:               map[string]any{"reauthorized": true},
		RequiredPlatform:    PlatformOpenAI,
		AllowedCurrentTypes: []string{AccountTypeOAuth},
	})

	require.NoError(t, err)
	require.Equal(t, StatusActive, updated.Status)
	require.Empty(t, updated.ErrorMessage)
	require.True(t, updated.Schedulable)
	require.Equal(t, "new-access", updated.Credentials["access_token"])
	require.Equal(t, "new-refresh", updated.Credentials["refresh_token"])
	require.Equal(t, map[string]any{"alias": "gpt-existing"}, updated.Credentials["model_mapping"])
	require.Greater(t, updated.GetCredentialAsInt64("_token_version"), int64(7))
	require.Equal(t, "keep", updated.Extra["operator_note"])
	require.Equal(t, true, updated.Extra["reauthorized"])
	require.NotContains(t, updated.Extra, modelRateLimitsKey)
	require.NotContains(t, updated.Extra, "antigravity_quota_scopes")
	require.Nil(t, updated.RateLimitedAt)
	require.Nil(t, updated.RateLimitResetAt)
	require.Nil(t, updated.OverloadUntil)
	require.Nil(t, updated.TempUnschedulableUntil)
	require.Empty(t, updated.TempUnschedulableReason)
	require.Equal(t, []int64{accountID}, blocker.cleared)
}

func TestUpdateAccountAndClearErrorReturnsCommittedSnapshotWhenRequestContextCancelsAfterCommit(t *testing.T) {
	client := newUpdateAndClearTestClient(t)
	accountID := createErroredUpdateAndClearAccount(t, client)
	ctx, cancel := context.WithCancel(context.Background())
	repo := &updateAndClearAccountRepo{client: client, afterCommit: cancel}
	blocker := &updateAndClearRuntimeBlocker{}
	invalidator := &updateAndClearTokenInvalidator{}
	svc := &adminServiceImpl{
		accountRepo:           repo,
		entClient:             client,
		runtimeBlocker:        blocker,
		tokenCacheInvalidator: invalidator,
	}

	updated, err := svc.UpdateAccountAndClearError(ctx, accountID, &UpdateAccountInput{
		Credentials:         map[string]any{"access_token": "new-after-commit"},
		RequiredPlatform:    PlatformOpenAI,
		AllowedCurrentTypes: []string{AccountTypeOAuth},
	})

	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.NoError(t, err, "a committed credential update must not be reported as failed")
	require.NotNil(t, updated)
	require.Equal(t, "new-after-commit", updated.Credentials["access_token"])
	require.Greater(t, updated.GetCredentialAsInt64("_token_version"), int64(7))
	require.Equal(t, StatusActive, updated.Status)
	require.True(t, updated.Schedulable)
	require.Equal(t, []int64{accountID}, blocker.cleared)
	require.Equal(t, 1, invalidator.calls)
	require.NoError(t, invalidator.ctxErr)
	require.Equal(t, accountID, invalidator.account.ID)
}

func TestUpdateAccountAndClearErrorRevalidatesLockedAccountAfterConcurrentTypeChange(t *testing.T) {
	client := newUpdateAndClearTestClient(t)
	accountID := createErroredUpdateAndClearAccount(t, client)
	repo := &updateAndClearAccountRepo{
		client: client,
		lockedAccountOverride: &Account{
			ID:          accountID,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "concurrent-key"},
			Extra:       map[string]any{"operator_note": "concurrent"},
		},
	}
	svc := &adminServiceImpl{accountRepo: repo, entClient: client}

	updated, err := svc.UpdateAccountAndClearError(context.Background(), accountID, &UpdateAccountInput{
		Credentials:         map[string]any{"access_token": "must-not-write"},
		RequiredPlatform:    PlatformOpenAI,
		AllowedCurrentTypes: []string{AccountTypeOAuth, AccountTypeWeb},
	})

	require.Nil(t, updated)
	require.ErrorContains(t, err, "account type changed")
	require.Equal(t, 1, repo.lockedReadCalls)
	stored, getErr := repo.GetByID(context.Background(), accountID)
	require.NoError(t, getErr)
	require.Equal(t, "old-access", stored.Credentials["access_token"])
	require.Equal(t, StatusError, stored.Status)
}

func TestUpdateAccountAndClearErrorMergesAgainstLatestLockedCredentialsAndExtra(t *testing.T) {
	client := newUpdateAndClearTestClient(t)
	accountID := createErroredUpdateAndClearAccount(t, client)
	repo := &updateAndClearAccountRepo{
		client: client,
		lockedAccountOverride: &Account{
			ID:       accountID,
			Name:     "reauth-target",
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"access_token":  "concurrent-access",
				"refresh_token": "concurrent-refresh",
				"model_mapping": map[string]any{"alias": "gpt-latest"},
			},
			Extra: map[string]any{
				"operator_note":     "concurrent-note",
				"concurrent_marker": true,
				modelRateLimitsKey:  map[string]any{"gpt-5": map[string]any{"reason": "limited"}},
			},
			Status:      StatusError,
			Schedulable: false,
			Concurrency: 1,
			Priority:    1,
		},
	}
	svc := &adminServiceImpl{accountRepo: repo, entClient: client}

	updated, err := svc.UpdateAccountAndClearError(context.Background(), accountID, &UpdateAccountInput{
		Credentials:         map[string]any{"access_token": "reauthorized-access"},
		Extra:               map[string]any{"reauthorized": true},
		RequiredPlatform:    PlatformOpenAI,
		AllowedCurrentTypes: []string{AccountTypeOAuth},
	})

	require.NoError(t, err)
	require.Equal(t, "reauthorized-access", updated.Credentials["access_token"])
	require.Equal(t, "concurrent-refresh", updated.Credentials["refresh_token"])
	require.Equal(t, map[string]any{"alias": "gpt-latest"}, updated.Credentials["model_mapping"])
	require.Equal(t, "concurrent-note", updated.Extra["operator_note"])
	require.Equal(t, true, updated.Extra["concurrent_marker"])
	require.Equal(t, true, updated.Extra["reauthorized"])
	require.NotContains(t, updated.Extra, modelRateLimitsKey)
}

func TestUpdateAccountAndClearErrorImportedWebClientRefreshPairing(t *testing.T) {
	for _, tc := range []struct {
		name        string
		oldClient   string
		newClient   string
		nested      bool
		newRefresh  string
		wantRefresh string
		accountType string
	}{
		{"changed client", openai.WebOAuthClientID, openai.ExcelWebOAuthClientID, false, "", "", AccountTypeWeb},
		{"same client", openai.ExcelWebOAuthClientID, openai.ExcelWebOAuthClientID, false, "", "locked-refresh", AccountTypeWeb},
		{"nested old client changed", openai.WebOAuthClientID, openai.ExcelWebOAuthClientID, true, "", "", AccountTypeWeb},
		{"nested same client", openai.ExcelWebOAuthClientID, openai.ExcelWebOAuthClientID, true, "", "locked-refresh", AccountTypeWeb},
		{"default platform retained", "", openai.WebOAuthClientID, false, "", "locked-refresh", AccountTypeWeb},
		{"default platform changed", "", openai.ExcelWebOAuthClientID, false, "", "", AccountTypeWeb},
		{"new refresh retained", openai.WebOAuthClientID, openai.ExcelWebOAuthClientID, false, "new-refresh", "new-refresh", AccountTypeWeb},
		{"oauth unchanged", openai.ClientID, openai.ExcelWebOAuthClientID, false, "", "locked-refresh", AccountTypeOAuth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newUpdateAndClearTestClient(t)
			accountID := createErroredUpdateAndClearAccount(t, client)
			old := map[string]any{"access_token": "locked-access", "refresh_token": "locked-refresh"}
			if tc.oldClient != "" {
				old["client_id"] = tc.oldClient
			}
			if tc.nested {
				old = map[string]any{"session": old}
			}
			repo := &updateAndClearAccountRepo{client: client, lockedAccountOverride: &Account{
				ID: accountID, Name: "reauth-target", Platform: PlatformOpenAI, Type: tc.accountType,
				Credentials: old, Extra: map[string]any{}, Concurrency: 1, Priority: 1,
			}}
			svc := &adminServiceImpl{accountRepo: repo, entClient: client}
			incoming := BuildOpenAILoginImportedAccountCredentials(&OpenAILoginSessionCredential{
				AccessToken: "new-access", ClientID: tc.newClient, RefreshToken: tc.newRefresh,
			}, "", nil, time.Now())
			// Pairing is enforced by the locked Web identity, not a caller-controlled marker.
			incoming["login_method"] = "caller-supplied-method"
			updated, err := svc.UpdateAccountAndClearError(context.Background(), accountID, &UpdateAccountInput{
				Credentials: incoming, RequiredPlatform: PlatformOpenAI,
				AllowedCurrentTypes: []string{tc.accountType}, OpenAICredentialMode: OpenAICredentialModeSession,
			})
			require.NoError(t, err)
			require.Equal(t, 1, repo.lockedReadCalls)
			require.Equal(t, tc.wantRefresh, stringCredential(updated.Credentials, "refresh_token"))
			require.Equal(t, tc.newClient, updated.Credentials["client_id"])
			stored, err := repo.GetByID(context.Background(), accountID)
			require.NoError(t, err)
			require.Equal(t, tc.wantRefresh, stringCredential(stored.Credentials, "refresh_token"))
			session, ok := stored.Credentials["session"].(map[string]any)
			require.True(t, ok)
			require.Equal(t, tc.newClient, session["client_id"])
			if tc.accountType != AccountTypeOAuth {
				require.Equal(t, tc.wantRefresh, stringCredential(session, "refresh_token"))
			}
		})
	}
}

func TestUpdateAccountAndClearErrorReplacesMutuallyExclusiveOpenAIAuthenticationModes(t *testing.T) {
	tests := []struct {
		name       string
		current    map[string]any
		incoming   map[string]any
		mode       OpenAICredentialMode
		want       map[string]any
		absentKeys []string
	}{
		{
			name: "pat to session",
			current: map[string]any{
				"access_token": "old-pat", "auth_mode": OpenAIAuthModePersonalAccessToken,
				"openai_auth_mode": "personal_access_token", "token_type": "Bearer",
			},
			incoming:   map[string]any{"access_token": "session-access", "refresh_token": "session-refresh", "client_id": "session-client"},
			mode:       OpenAICredentialModeSession,
			want:       map[string]any{"access_token": "session-access", "refresh_token": "session-refresh", "client_id": "session-client"},
			absentKeys: []string{"auth_mode", "openai_auth_mode", "agent_runtime_id", "agent_private_key", "task_id"},
		},
		{
			name: "agent to session",
			current: map[string]any{
				"auth_mode": OpenAIAuthModeAgentIdentity, "agent_runtime_id": "runtime-old",
				"agent_private_key": "private-old", "task_id": "task-old",
			},
			incoming:   map[string]any{"access_token": "session-access", "refresh_token": "session-refresh", "id_token": "session-id"},
			mode:       OpenAICredentialModeSession,
			want:       map[string]any{"access_token": "session-access", "refresh_token": "session-refresh", "id_token": "session-id"},
			absentKeys: []string{"auth_mode", "openai_auth_mode", "agent_runtime_id", "agent_private_key", "task_id"},
		},
		{
			name: "pat to agent",
			current: map[string]any{
				"access_token": "old-pat", "auth_mode": OpenAIAuthModePersonalAccessToken,
				"openai_auth_mode": "personal_access_token", "refresh_token": "stale-refresh",
			},
			incoming: map[string]any{
				"auth_mode": OpenAIAuthModeAgentIdentity, "agent_runtime_id": "runtime-new",
				"agent_private_key": "private-new", "task_id": "task-new",
			},
			mode: OpenAICredentialModeAgentIdentity,
			want: map[string]any{
				"auth_mode": OpenAIAuthModeAgentIdentity, "agent_runtime_id": "runtime-new",
				"agent_private_key": "private-new", "task_id": "task-new",
			},
			absentKeys: []string{"access_token", "refresh_token", "id_token", "client_id", "openai_auth_mode", "login_method", "session"},
		},
		{
			name: "session to agent",
			current: map[string]any{
				"access_token": "session-access", "refresh_token": "session-refresh", "id_token": "session-id",
				"client_id": "session-client", "login_method": OpenAILoginMethodCodexImport,
				"session": map[string]any{"refresh_token": "nested-refresh"},
			},
			incoming: map[string]any{
				"auth_mode": OpenAIAuthModeAgentIdentity, "agent_runtime_id": "runtime-new",
				"agent_private_key": "private-new", "task_id": "task-new",
			},
			mode: OpenAICredentialModeAgentIdentity,
			want: map[string]any{
				"auth_mode": OpenAIAuthModeAgentIdentity, "agent_runtime_id": "runtime-new",
				"agent_private_key": "private-new", "task_id": "task-new",
			},
			absentKeys: []string{"access_token", "refresh_token", "id_token", "client_id", "openai_auth_mode", "login_method", "session"},
		},
		{
			name: "session to pat",
			current: map[string]any{
				"access_token": "session-access", "refresh_token": "session-refresh", "id_token": "session-id",
				"client_id": "session-client", "login_method": OpenAILoginMethodCodexImport,
				"session": map[string]any{"refresh_token": "nested-refresh"},
			},
			incoming: map[string]any{"access_token": "new-pat", "auth_mode": OpenAIAuthModePersonalAccessToken},
			mode:     OpenAICredentialModePAT,
			want: map[string]any{
				"access_token": "new-pat", "auth_mode": OpenAIAuthModePersonalAccessToken,
				"openai_auth_mode": "personal_access_token", "token_type": "Bearer",
			},
			absentKeys: []string{"refresh_token", "id_token", "expires_at", "client_id", "login_method", "session", "agent_runtime_id", "agent_private_key", "task_id"},
		},
		{
			name: "agent to pat",
			current: map[string]any{
				"auth_mode": OpenAIAuthModeAgentIdentity, "agent_runtime_id": "runtime-old",
				"agent_private_key": "private-old", "task_id": "task-old",
			},
			incoming: map[string]any{"access_token": "new-pat", "auth_mode": OpenAIAuthModePersonalAccessToken},
			mode:     OpenAICredentialModePAT,
			want: map[string]any{
				"access_token": "new-pat", "auth_mode": OpenAIAuthModePersonalAccessToken,
				"openai_auth_mode": "personal_access_token", "token_type": "Bearer",
			},
			absentKeys: []string{"refresh_token", "session", "agent_runtime_id", "agent_private_key", "task_id"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newUpdateAndClearTestClient(t)
			accountID := createErroredUpdateAndClearAccount(t, client)
			current := maps.Clone(tt.current)
			current["model_mapping"] = map[string]any{"alias": "gpt-preserved"}
			_, err := client.Account.UpdateOneID(accountID).SetCredentials(current).Save(context.Background())
			require.NoError(t, err)

			repo := &updateAndClearAccountRepo{client: client}
			svc := &adminServiceImpl{accountRepo: repo, entClient: client}
			updated, err := svc.UpdateAccountAndClearError(context.Background(), accountID, &UpdateAccountInput{
				Credentials:          tt.incoming,
				RequiredPlatform:     PlatformOpenAI,
				AllowedCurrentTypes:  []string{AccountTypeOAuth},
				OpenAICredentialMode: tt.mode,
			})

			require.NoError(t, err)
			for key, want := range tt.want {
				require.Equal(t, want, updated.Credentials[key], key)
			}
			for _, key := range tt.absentKeys {
				require.NotContains(t, updated.Credentials, key)
			}
			require.Equal(t, map[string]any{"alias": "gpt-preserved"}, updated.Credentials["model_mapping"])
		})
	}
}

func TestUpdateAccountAndClearErrorRollsBackCredentialAndErrorChanges(t *testing.T) {
	client := newUpdateAndClearTestClient(t)
	accountID := createErroredUpdateAndClearAccount(t, client)
	repo := &updateAndClearAccountRepo{client: client, failClearTemp: true}
	blocker := &updateAndClearRuntimeBlocker{}
	svc := &adminServiceImpl{accountRepo: repo, entClient: client, runtimeBlocker: blocker}

	updated, err := svc.UpdateAccountAndClearError(context.Background(), accountID, &UpdateAccountInput{
		Credentials:         map[string]any{"access_token": "new-access", "refresh_token": "new-refresh"},
		RequiredPlatform:    PlatformOpenAI,
		AllowedCurrentTypes: []string{AccountTypeOAuth},
	})

	require.Nil(t, updated)
	require.ErrorContains(t, err, "clear temp state failed")
	stored, getErr := repo.GetByID(context.Background(), accountID)
	require.NoError(t, getErr)
	require.Equal(t, StatusError, stored.Status)
	require.Equal(t, "expired credential", stored.ErrorMessage)
	require.False(t, stored.Schedulable)
	require.Equal(t, "old-access", stored.Credentials["access_token"])
	require.NotContains(t, stored.Credentials, "refresh_token")
	require.Contains(t, stored.Extra, modelRateLimitsKey)
	require.Contains(t, stored.Extra, "antigravity_quota_scopes")
	require.NotNil(t, stored.RateLimitResetAt)
	require.NotNil(t, stored.TempUnschedulableUntil)
	require.Empty(t, blocker.cleared)
}
