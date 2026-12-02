package repository

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"

	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSIWCCreationDraftExcludedFromFormalAccountQuery(t *testing.T) {
	client := newSIWCSQLiteTestClient(t)
	ctx := context.Background()
	for _, credentials := range []map[string]any{{"oauth_flow": "siwc", "_siwc_creation_draft": "synthetic-owner-hash"}, {"oauth_flow": "siwc"}, {"oauth_flow": "codex"}} {
		_, err := client.Account.Create().SetName("synthetic").SetPlatform(service.PlatformOpenAI).SetType(service.AccountTypeOAuth).SetCredentials(credentials).SetConcurrency(1).SetPriority(1).SetStatus(service.StatusActive).Save(ctx)
		require.NoError(t, err)
	}
	repo := &accountRepository{client: client}
	query, err := repo.buildAccountFilterQuery(service.AccountListFilters{})
	require.NoError(t, err)
	count, err := query.Clone().Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, count, "an internal authorization ID must not count as a created account")
	rows, err := query.Order(dbaccount.ByID()).All(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 2)
}

func siwcDraftAuthorizedCredentials() map[string]any {
	return map[string]any{"oauth_flow": "siwc", "client_id": "synthetic-issued-client", "ext_agent_host_id": "synthetic-host", "verified_issuer": openai.SIWCIssuer, "verified_subject": "synthetic-subject", "scope": openai.SIWCScopes, "refresh_token": "synthetic-refresh", "siwc_authorization_status": "authorized"}
}

func expectSIWCDraftLockedRead(mock sqlmock.Sqlmock, rows *sqlmock.Rows) {
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT .* FROM "accounts" .*FOR UPDATE`).WillReturnRows(rows)
	mock.ExpectQuery(`(?s)SELECT .* FROM "account_groups" .*`).WillReturnRows(sqlmock.NewRows([]string{"account_id", "group_id"}))
}

func TestSIWCCreationDraftCancellationProtectsOtherSessionsAndAuthorizedAccounts(t *testing.T) {
	token := strings.Repeat("a", 64)
	for _, scenario := range []string{"other session", "existing revoked", "authorized", "authorized with marker"} {
		t.Run(scenario, func(t *testing.T) {
			repo, mock, _ := newSIWCRepositoryMock(t)
			credentials := map[string]any{"oauth_flow": "siwc", service.OpenAISiwcCreationDraftKey: service.OpenAISiwcDraftOwnerHash(token)}
			supplied := token
			switch scenario {
			case "other session":
				supplied = strings.Repeat("b", 64)
			case "existing revoked":
				credentials = map[string]any{"oauth_flow": "siwc", "siwc_authorization_status": "revoked"}
			case "authorized":
				credentials = siwcDraftAuthorizedCredentials()
			case "authorized with marker":
				credentials = siwcDraftAuthorizedCredentials()
				credentials[service.OpenAISiwcCreationDraftKey] = service.OpenAISiwcDraftOwnerHash(token)
			}
			expectSIWCDraftLockedRead(mock, siwcTestAccountRows(t, 27, credentials))
			mock.ExpectCommit()
			require.NoError(t, repo.CancelOpenAISiwcCreationDraft(context.Background(), 27, supplied))
		})
	}
}

func expectSIWCDraftDeletion(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`(?s)SELECT .* FROM "account_groups" .*`).WillReturnRows(sqlmock.NewRows([]string{"group_id"}))
	mock.ExpectExec(`DELETE FROM "account_groups"`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM scheduled_test_plans`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`UPDATE "accounts"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO scheduler_outbox`).WillReturnResult(sqlmock.NewResult(1, 1))
}

func TestSIWCCreationDraftCancellationWinsBeforeLateAuthorization(t *testing.T) {
	repo, mock, _ := newSIWCRepositoryMock(t)
	token := strings.Repeat("a", 64)
	credentials := map[string]any{"oauth_flow": "siwc", service.OpenAISiwcCreationDraftKey: service.OpenAISiwcDraftOwnerHash(token)}
	expectSIWCDraftLockedRead(mock, siwcTestAccountRows(t, 27, credentials))
	expectSIWCDraftDeletion(mock)
	mock.ExpectCommit()
	require.NoError(t, repo.CancelOpenAISiwcCreationDraft(context.Background(), 27, token))
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("SELECT pg_advisory_xact_lock($1)")).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)SELECT .* FROM "accounts" .*FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
	applied, err := repo.UpdateOpenAISIWCCredentialsIfUnchanged(context.Background(), 27, credentials, nil, siwcDraftAuthorizedCredentials())
	require.NoError(t, err)
	require.False(t, applied, "late authorization must not restore a deleted draft")
}

func TestSIWCCreationDraftCleanupBoundAndLockedRecheck(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-24 * time.Hour)
	for _, scenario := range []string{"boundary", "recent", "promoted", "existing", "expired"} {
		t.Run(scenario, func(t *testing.T) {
			repo, mock, queries := newSIWCRepositoryMock(t)
			credentials := map[string]any{"oauth_flow": "siwc", service.OpenAISiwcCreationDraftKey: "synthetic-owner-hash"}
			createdAt := cutoff.Add(-time.Second)
			switch scenario {
			case "boundary":
				createdAt = cutoff
			case "recent":
				createdAt = now
			case "promoted":
				credentials = siwcDraftAuthorizedCredentials()
			case "existing":
				delete(credentials, service.OpenAISiwcCreationDraftKey)
			}
			mock.ExpectQuery("capture:draft-cleanup-candidates").WithArgs(cutoff).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(27)))
			rows := sqlmock.NewRows([]string{"id", "name", "platform", "type", "credentials", "extra", "status", "schedulable", "created_at"}).AddRow(int64(27), "synthetic", service.PlatformOpenAI, service.AccountTypeOAuth, siwcTestJSON(t, credentials), `{}`, service.StatusActive, false, createdAt)
			expectSIWCDraftLockedRead(mock, rows)
			if scenario == "expired" {
				expectSIWCDraftDeletion(mock)
			}
			mock.ExpectCommit()
			require.NoError(t, repo.CleanupExpiredOpenAISiwcDrafts(context.Background(), now))
			require.Contains(t, queries["capture:draft-cleanup-candidates"][0], `"created_at" <`)
			require.Contains(t, queries["capture:draft-cleanup-candidates"][0], `LIMIT 100`)
			require.Contains(t, queries["capture:draft-cleanup-candidates"][0], service.OpenAISiwcCreationDraftKey)
		})
	}
}
