package repository

import (
	"context"
	"errors"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func patchAccountLoginCredentials(repo *accountRepository, ctx context.Context, id int64, email string, password, secret *string) error {
	patch := map[string]any{"email": email}
	if password != nil {
		patch["password"] = *password
	}
	if secret != nil {
		patch["totp_secret"] = *secret
	}
	return repo.UpdateLoginCredentials(ctx, id, patch)
}

func TestLoginCredentialsPatchRejectsOneTimeCodes(t *testing.T) {
	repo := &accountRepository{}
	for _, key := range []string{"otp", "totp_code", "verification_code", "access_token"} {
		require.Error(t, repo.UpdateLoginCredentials(context.Background(), 1, map[string]any{key: "123456"}))
	}
	require.Error(t, repo.UpdateLoginCredentials(context.Background(), 1, map[string]any{"email": nil}))
}

func TestMergeCurrentOpenAILoginFields(t *testing.T) {
	current := map[string]any{"email": "current@example.com", "password": "current", "totp_secret": "CURRENT"}
	next := map[string]any{"email": "old@example.com", "password": "old", "totp_secret": "OLD", "access_token": "token", "session": map[string]any{"password": "old", "cookie_header": "cookie"}}
	merged := mergeCurrentOpenAILoginFields(current, next)
	require.Equal(t, "current@example.com", merged["email"])
	require.Equal(t, "current", merged["password"])
	require.Equal(t, "CURRENT", merged["totp_secret"])
	require.Equal(t, "token", merged["access_token"])
	require.Equal(t, map[string]any{"cookie_header": "cookie"}, merged["session"])
	require.Equal(t, "old", next["session"].(map[string]any)["password"], "input snapshot must not be mutated")
	merged = mergeCurrentOpenAILoginFields(map[string]any{"email": "new@example.com"}, next)
	require.NotContains(t, merged, "password")
	require.NotContains(t, merged, "totp_secret")
}

func TestLoginTokenSnapshotEqual(t *testing.T) {
	current := map[string]any{"email": "current@example.com", "password": "new", "totp_secret": "NEW", "access_token": "token", "session": map[string]any{"cookie_header": "cookie"}}
	expected := map[string]any{"email": "old@example.com", "password": "old", "access_token": "token", "session": map[string]any{"cookie_header": "cookie", "password": "nested-old"}}
	matches, err := loginTokenSnapshotEqual(current, expected)
	require.NoError(t, err)
	require.True(t, matches)
	expected["access_token"] = "different-token"
	matches, err = loginTokenSnapshotEqual(current, expected)
	require.NoError(t, err)
	require.False(t, matches)
}

func TestPatchLoginCredentialsTransaction(t *testing.T) {
	for _, scenario := range []string{"commit", "outbox-failure", "missing", "update-failure"} {
		t.Run(scenario, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
			t.Cleanup(func() { _ = client.Close() })
			repo := newAccountRepositoryWithSQL(client, db, nil)
			failure := errors.New("storage unavailable")
			mock.ExpectBegin()
			update := mock.ExpectExec(`(?s)UPDATE accounts SET credentials = .*session,password.*CASE WHEN.*updated_at = NOW\(\).*WHERE id = \$2 AND deleted_at IS NULL`).
				WithArgs(`{"email":"user@example.com","password":"  untrimmed  ","totp_secret":"SECRET"}`, int64(27))
			switch scenario {
			case "missing":
				update.WillReturnResult(sqlmock.NewResult(0, 0))
			case "update-failure":
				update.WillReturnError(failure)
			default:
				update.WillReturnResult(sqlmock.NewResult(0, 1))
			}
			if scenario == "commit" || scenario == "outbox-failure" {
				outbox := mock.ExpectExec("INSERT INTO scheduler_outbox").
					WithArgs(service.SchedulerOutboxEventAccountChanged, int64(27), nil, nil, sqlmock.AnyArg())
				if scenario == "outbox-failure" {
					outbox.WillReturnError(failure)
				} else {
					outbox.WillReturnResult(sqlmock.NewResult(1, 1))
				}
			}
			if scenario == "commit" {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			password, secret := "  untrimmed  ", "SECRET"
			err = patchAccountLoginCredentials(repo, context.Background(), 27, "user@example.com", &password, &secret)
			switch scenario {
			case "commit":
				require.NoError(t, err)
			case "missing":
				require.ErrorIs(t, err, service.ErrAccountNotFound)
			default:
				require.ErrorIs(t, err, failure)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
