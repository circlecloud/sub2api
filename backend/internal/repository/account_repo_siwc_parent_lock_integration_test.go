//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestCreateSIWCShadowConcurrentDifferentParentsPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	first, second := newSIWCPostgresHarness(t), newSIWCPostgresHarness(t)
	firstInput, secondInput := first.newCreateInput(t), second.newCreateInput(t)
	firstCallback := first.start(t, service.OpenAIAuthURLInput{CreateShadow: firstInput}, "")
	secondCallback := second.start(t, service.OpenAIAuthURLInput{CreateShadow: secondInput}, "")

	// Pause the first insert after it has acquired its production locks. The
	// two-integer advisory key belongs only to this test trigger.
	_, err := integrationDB.ExecContext(ctx, fmt.Sprintf(`CREATE FUNCTION siwc_test_pause_first_parent() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.parent_account_id = %d AND NEW.upstream_protocol = 'siwc' THEN
				PERFORM pg_advisory_xact_lock(987654, 456789);
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER siwc_test_pause_first_parent BEFORE INSERT ON accounts
		FOR EACH ROW EXECUTE FUNCTION siwc_test_pause_first_parent()`, firstInput.ParentAccountID))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := integrationDB.ExecContext(context.Background(), `DROP TRIGGER siwc_test_pause_first_parent ON accounts; DROP FUNCTION siwc_test_pause_first_parent()`)
		require.NoError(t, err)
	})
	barrier, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = barrier.Rollback() }()
	_, err = barrier.ExecContext(ctx, `SELECT pg_advisory_xact_lock(987654, 456789)`)
	require.NoError(t, err)
	var firstErr error
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		_, firstErr = first.oauth.CompleteSIWCAuthorization(ctx, firstCallback)
	}()
	defer func() { cancel(); <-firstDone }()
	require.Eventually(t, func() bool {
		var paused bool
		err := integrationDB.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND classid = 987654 AND objid = 456789 AND objsubid = 2 AND NOT granted
		)`).Scan(&paused)
		return err == nil && paused
	}, 5*time.Second, 20*time.Millisecond, "the first transaction must reach its insert")

	secondCtx, stopSecond := context.WithTimeout(ctx, 5*time.Second)
	defer stopSecond()
	created, err := second.oauth.CompleteSIWCAuthorization(secondCtx, secondCallback)
	require.NoError(t, err)
	require.True(t, created.IsSIWCShadow())
	require.Equal(t, &secondInput.ParentAccountID, created.ParentAccountID)
	require.NoError(t, barrier.Rollback())
	select {
	case <-firstDone:
		require.NoError(t, firstErr)
	case <-ctx.Done():
		t.Fatal("the first transaction must complete after its insert is released")
	}
}

func TestAccountRepositorySIWCGenericWriteShapePostgres(t *testing.T) {
	ctx := context.Background()
	f := newSIWCPostgresHarness(t)
	input := f.newCreateInput(t)
	parent, err := f.repo.GetByID(ctx, input.ParentAccountID)
	require.NoError(t, err)

	payload := map[string]any{"oauth_flow": " \u2002SiWC\t"}
	require.Error(t, f.repo.UpdateCredentials(ctx, parent.ID, payload))
	count, err := f.repo.BulkUpdate(ctx, []int64{parent.ID}, service.AccountBulkUpdate{Credentials: payload})
	require.NoError(t, err)
	require.Zero(t, count)

	parent.UpstreamProtocol = service.UpstreamProtocolExcel
	require.ErrorContains(t, f.repo.Update(ctx, parent), "parent account are inconsistent")
	parent.UpstreamProtocol = service.UpstreamProtocolDefault
	parent.QuotaDimension = service.QuotaDimensionSpark
	require.ErrorContains(t, f.repo.Update(ctx, parent), "parent account are inconsistent")

	stored, err := f.repo.GetByID(ctx, parent.ID)
	require.NoError(t, err)
	require.Nil(t, stored.ParentAccountID)
	require.Equal(t, service.UpstreamProtocolDefault, stored.UpstreamProtocol)
	require.Equal(t, service.QuotaDimensionGlobal, stored.QuotaDimension)
	require.Empty(t, stored.GetCredential("oauth_flow"))
}
