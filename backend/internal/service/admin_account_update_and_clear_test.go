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

