package repository

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSIWCAccountEditPreservesLatestAdministratorSchedulingSwitch(t *testing.T) {
	for _, currentSwitch := range []bool{false, true} {
		for _, staleFormSwitch := range []bool{false, true} {
			t.Run(map[bool]string{false: "disabled", true: "enabled"}[currentSwitch]+"/form-"+map[bool]string{false: "disabled", true: "enabled"}[staleFormSwitch], func(t *testing.T) {
				repo, mock, _ := newSIWCRepositoryMock(t)
				credentials := map[string]any{"oauth_flow": "siwc", "client_id": "issued-client-27", "access_token": "synthetic-access", "model_mapping": map[string]any{"alias": "visible"}}
				mock.ExpectBegin()
				expectSIWCTryLock(mock, true)
				expectSIWCOwnershipCheck(mock, 27, "issued-client-27", false)
				mock.ExpectQuery(`(?s)SELECT .* FROM "accounts" .*FOR UPDATE`).WillReturnRows(siwcTestAccountRows(t, 27, credentials, currentSwitch))
				mock.ExpectQuery(`(?s)SELECT .*FROM accounts.*FOR NO KEY UPDATE`).
					WithArgs(int64(27), service.PlatformOpenAI, service.AccountTypeOAuth, siwcTestJSON(t, credentials), nil).
					WillReturnRows(sqlmock.NewRows([]string{"identity", "ollama_identity", "proxy_identity", "enabled", "rate_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "opencode_identity", "opencode_auto", "opencode_snapshot", "grok_models", "model_metadata", "group_enabled", "extra"}).AddRow(true, false, true, nil, nil, nil, nil, nil, nil, false, nil, nil, nil, nil, nil, []byte(`{}`)))
				mutations := 0
				repo.client.Account.Use(func(next dbent.Mutator) dbent.Mutator {
					return dbent.MutateFunc(func(ctx context.Context, mutation dbent.Mutation) (dbent.Value, error) {
						got, specified := mutation.(*dbent.AccountMutation).Schedulable()
						require.True(t, specified)
						require.Equal(t, currentSwitch, got)
						mutations++
						return next.Mutate(ctx, mutation)
					})
				})
				mock.ExpectExec(`(?s)UPDATE "accounts" SET .*`).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectQuery(`(?s)SELECT .* FROM "accounts" WHERE "id" = \$1`).WithArgs(int64(27)).WillReturnRows(siwcTestAccountRows(t, 27, credentials, currentSwitch))
				mock.ExpectExec("INSERT INTO scheduler_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
				mock.ExpectCommit()
				account := &service.Account{ID: 27, Name: "edited name", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: staleFormSwitch, Credentials: credentials}
				require.NoError(t, repo.Update(context.Background(), account))
				require.Equal(t, currentSwitch, account.Schedulable)
				require.Equal(t, 1, mutations)
			})
		}
	}
}
