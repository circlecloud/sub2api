package repository

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestFireFlyCredentialsCASIncludesAtomicOutbox(t *testing.T) {
	for _, test := range []struct {
		name string
		rows int64
		err  error
	}{{"success", 1, nil}, {"conflict", 0, nil}, {"outbox failure", 0, errors.New("outbox failed")}} {
		t.Run(test.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			expected := mock.ExpectExec(`(?s)WITH updated AS.*UPDATE accounts.*deleted_at IS NULL.*platform=\$3.*type=\$4.*credentials=\$5::jsonb.*proxy_id IS NOT DISTINCT FROM \$6.*auth_mode.*adobe.*INSERT INTO scheduler_outbox`).WithArgs(`{"access_token":"new","auth_mode":"adobe"}`, int64(17), service.PlatformOpenAI, service.AccountTypeFireFly, `{"auth_mode":"adobe","cookie_header":"sid=old"}`, nil, service.SchedulerOutboxEventAccountChanged)
			if test.err != nil {
				expected.WillReturnError(test.err)
			} else {
				expected.WillReturnResult(sqlmock.NewResult(0, test.rows))
			}
			repo := &accountRepository{sql: db}
			applied, err := repo.UpdateFireFlyCredentialsIfUnchanged(context.Background(), 17, map[string]any{"auth_mode": "adobe", "cookie_header": "sid=old"}, nil, map[string]any{"auth_mode": "adobe", "access_token": "new"})
			if test.err != nil {
				require.ErrorIs(t, err, test.err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, test.rows > 0, applied)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
