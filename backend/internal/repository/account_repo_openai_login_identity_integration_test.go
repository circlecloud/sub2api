//go:build integration

package repository

import (
	"context"
	"testing"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestFindOpenAILoginIdentityMatchesBothIDsAndType(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
	for _, mode := range []string{service.OpenAIAuthModePersonalAccessToken, service.OpenAIAuthModeAgentIdentity} {
		mustCreateAccount(t, tx.Client(), &service.Account{
			Name: "separate-auth-mode", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
			Credentials: map[string]any{"chatgpt_account_id": t.Name(), "chatgpt_user_id": "user", "auth_mode": mode},
		})
	}
	got, err := repo.FindOpenAILoginIdentity(ctx, service.AccountTypeOAuth, t.Name(), "user")
	require.NoError(t, err)
	require.Nil(t, got)
	for _, accountType := range []string{service.AccountTypeOAuth, service.AccountTypeWeb} {
		account := mustCreateAccount(t, tx.Client(), &service.Account{
			Name: accountType, Platform: service.PlatformOpenAI, Type: accountType,
			Credentials: map[string]any{"chatgpt_account_id": t.Name(), "chatgpt_user_id": "user", "email": "same@example.com"},
		})
		got, err := repo.FindOpenAILoginIdentity(ctx, accountType, t.Name(), "user")
		require.NoError(t, err)
		require.Equal(t, account.ID, got.ID)
	}
	for _, identity := range [][2]string{{t.Name() + "-other", "user"}, {t.Name(), "other-user"}, {t.Name(), "USER"}} {
		got, err := repo.FindOpenAILoginIdentity(ctx, service.AccountTypeOAuth, identity[0], identity[1])
		require.NoError(t, err)
		require.Nil(t, got)
	}
}

func TestFindOpenAILoginIdentityFiltersAccounts(t *testing.T) {
	for _, scenario := range []string{"deleted", "shadow", "other-platform", "other-type", "numeric-account-id", "numeric-user-id", "missing-account-id", "null-user-id", "blank-account-id"} {
		t.Run(scenario, func(t *testing.T) {
			tx := testEntTx(t)
			ctx := dbent.NewTxContext(context.Background(), tx)
			repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
			account := &service.Account{Name: "candidate", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{"chatgpt_account_id": "7", "chatgpt_user_id": "8"}}
			switch scenario {
			case "shadow":
				parent := mustCreateAccount(t, tx.Client(), &service.Account{Name: "parent", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth})
				account.ParentAccountID = &parent.ID
				account.QuotaDimension = service.QuotaDimensionSpark
			case "other-platform":
				account.Platform = service.PlatformAnthropic
			case "other-type":
				account.Type = service.AccountTypeWeb
			case "numeric-account-id":
				account.Credentials["chatgpt_account_id"] = 7
			case "numeric-user-id":
				account.Credentials["chatgpt_user_id"] = 8
			case "missing-account-id":
				delete(account.Credentials, "chatgpt_account_id")
			case "null-user-id":
				account.Credentials["chatgpt_user_id"] = nil
			case "blank-account-id":
				account.Credentials["chatgpt_account_id"] = " \t\u3000"
			}
			mustCreateAccount(t, tx.Client(), account)
			if scenario == "deleted" {
				_, err := tx.Client().ExecContext(ctx, `UPDATE accounts SET deleted_at=NOW() WHERE id=$1`, account.ID)
				require.NoError(t, err)
			}
			got, err := repo.FindOpenAILoginIdentity(ctx, service.AccountTypeOAuth, "7", "8")
			require.NoError(t, err)
			require.Nil(t, got)
		})
	}
}

func TestFindOpenAILoginIdentityTrimsIDsAndPreservesConfiguration(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
	group := mustCreateGroup(t, tx.Client(), &service.Group{Name: "existing-group", Platform: service.PlatformOpenAI})
	account, err := tx.Client().Account.Create().
		SetName("existing-account").SetPlatform(service.PlatformOpenAI).SetType(service.AccountTypeOAuth).
		SetCredentials(map[string]any{"chatgpt_account_id": "\u3000 account \t", "chatgpt_user_id": "\n user \u00a0"}).
		SetExtra(map[string]any{"model_mapping": map[string]any{"requested": "upstream"}}).
		SetNotes("preserved notes").SetPriority(73).SetConcurrency(9).SetRateMultiplier(2.5).SetLoadFactor(4).
		SetStatus(service.StatusDisabled).SetSchedulable(false).Save(ctx)
	require.NoError(t, err)
	_, err = tx.Client().AccountGroup.Create().SetAccountID(account.ID).SetGroupID(group.ID).SetPriority(37).Save(ctx)
	require.NoError(t, err)
	baseline, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	got, err := repo.FindOpenAILoginIdentity(ctx, service.AccountTypeOAuth, " \taccount\n", "\u3000user\u00a0")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, account.ID, got.ID)
	require.Equal(t, baseline.Extra, got.Extra)
	require.Equal(t, account.Notes, got.Notes)
	require.Equal(t, account.Priority, got.Priority)
	require.Equal(t, account.Concurrency, got.Concurrency)
	require.Equal(t, 2.5, *got.RateMultiplier)
	require.Equal(t, 4, *got.LoadFactor)
	require.Equal(t, service.StatusDisabled, got.Status)
	require.False(t, got.Schedulable)
	require.Equal(t, []int64{group.ID}, got.GroupIDs)
	require.Len(t, got.AccountGroups, 1)
	require.Equal(t, 37, got.AccountGroups[0].Priority)
}

func TestFindOpenAILoginIdentityHistoricalConflict(t *testing.T) {
	tx := testEntTx(t)
	ctx := dbent.NewTxContext(context.Background(), tx)
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
	for _, accountID := range []string{"private-account", " \tprivate-account\n"} {
		mustCreateAccount(t, tx.Client(), &service.Account{
			Name: "historical-account", Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb,
			Credentials: map[string]any{"chatgpt_account_id": accountID, "chatgpt_user_id": "private-user", "access_token": "private-token"},
		})
	}
	got, err := repo.FindOpenAILoginIdentity(ctx, service.AccountTypeWeb, "private-account", "private-user")
	require.Nil(t, got)
	require.Equal(t, 409, infraerrors.Code(err))
	require.Equal(t, "OPENAI_LOGIN_IDENTITY_CONFLICT", infraerrors.FromError(err).Reason)
	require.NotContains(t, err.Error(), "private-")
	count, err := tx.Client().Account.Query().Count(ctx)
	require.NoError(t, err)
	require.GreaterOrEqual(t, count, 2)
}
