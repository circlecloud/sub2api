//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestAccountRepositoryPreviewAndDeleteBatchAccountsAbovePostgresParameterLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping PostgreSQL parameter-limit regression test in short mode")
	}

	const accountCount = 65536
	ctx := context.Background()
	client := testEntClient(t)
	repo := newAccountRepositoryWithSQL(client, integrationDB, nil)
	prefix := fmt.Sprintf("batch-delete-parameter-limit-%d", time.Now().UnixNano())
	group := mustCreateGroup(t, client, &service.Group{
		Name: prefix + "-group", Platform: service.PlatformAnthropic, RateMultiplier: 1,
	})
	groupPayload, err := json.Marshal(map[string]any{"group_ids": []int64{group.ID}})
	require.NoError(t, err)
	groupPayloadJSON := string(groupPayload)
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), `DELETE FROM scheduler_outbox WHERE payload @> $1::jsonb`, groupPayloadJSON)
		_, _ = integrationDB.ExecContext(context.Background(), `DELETE FROM account_groups WHERE account_id IN (SELECT id FROM accounts WHERE name LIKE $1)`, prefix+"%")
		_, _ = integrationDB.ExecContext(context.Background(), `DELETE FROM accounts WHERE name LIKE $1`, prefix+"%")
		_, _ = integrationDB.ExecContext(context.Background(), `DELETE FROM groups WHERE id = $1`, group.ID)
	})

	var firstID, lastID int64
	var insertedCount int
	err = integrationDB.QueryRowContext(ctx, `
		WITH inserted AS (
			INSERT INTO accounts (name, platform, type, credentials, extra, status)
			SELECT $1 || '-' || lpad(value::text, 6, '0'), $2, $3, '{}'::jsonb, '{}'::jsonb, $4
			FROM generate_series(1, $5) AS value
			RETURNING id
		)
		SELECT MIN(id), MAX(id), COUNT(*) FROM inserted
	`, prefix, service.PlatformAnthropic, service.AccountTypeAPIKey, service.StatusActive, accountCount).
		Scan(&firstID, &lastID, &insertedCount)
	require.NoError(t, err)
	require.Equal(t, accountCount, insertedCount)
	_, err = integrationDB.ExecContext(ctx, `
		INSERT INTO account_groups (account_id, group_id, priority)
		VALUES ($1, $3, 1), ($2, $3, 2)
	`, firstID, lastID, group.ID)
	require.NoError(t, err)

	filter := service.AccountBulkFilter{Search: prefix}
	preview, err := repo.PreviewBatchDeleteTargets(ctx, service.AccountBatchDeleteTarget{Filters: &filter})
	require.NoError(t, err)
	require.Equal(t, int64(accountCount), preview.Count)
	require.Equal(t, int64(accountCount), preview.DirectCount)
	require.Zero(t, preview.ShadowCount)
	require.Len(t, preview.TargetIDs, accountCount)
	require.Equal(t, firstID, preview.TargetIDs[0])
	require.Equal(t, lastID, preview.TargetIDs[len(preview.TargetIDs)-1])
	require.Equal(t, service.AccountBatchDeleteTargetHash(preview.TargetIDs), preview.TargetHash)

	result, err := repo.DeleteBatchAccounts(ctx, service.AccountBatchDeleteTarget{Filters: &filter}, preview.TargetHash)
	require.NoError(t, err)
	require.Equal(t, int64(accountCount), result.DeletedCount)
	require.Equal(t, preview.TargetIDs, result.DeletedIDs)
	require.Equal(t, []int64{group.ID}, result.AffectedGroupIDs)

	var deletedCount, remainingBindings, outboxCount int
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE name LIKE $1 AND deleted_at IS NOT NULL`, prefix+"%").Scan(&deletedCount))
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM account_groups WHERE account_id = ANY($1)`, pq.Array(preview.TargetIDs)).Scan(&remainingBindings))
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduler_outbox WHERE event_type = $1 AND payload @> $2::jsonb`, service.SchedulerOutboxEventAccountBulkChanged, groupPayloadJSON).Scan(&outboxCount))
	require.Equal(t, accountCount, deletedCount)
	require.Zero(t, remainingBindings)
	require.Equal(t, (accountCount+accountBatchDeleteOutboxChunkSize-1)/accountBatchDeleteOutboxChunkSize, outboxCount)
}

func TestAccountRepositoryDeleteBatchAccountsIsAtomicAndPreservesUsageHistory(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	cache := &bulkGroupsSchedulerCacheRecorder{}
	repo := newAccountRepositoryWithSQL(client, integrationDB, cache)
	suffix := time.Now().UnixNano()
	prefix := fmt.Sprintf("batch-delete-%d", suffix)

	group := mustCreateGroup(t, client, &service.Group{
		Name: prefix + "-group", Platform: service.PlatformOpenAI, RateMultiplier: 1,
	})
	parent := mustCreateAccount(t, client, &service.Account{
		Name: prefix + "-parent", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"access_token": "parent-token"}, Extra: map[string]any{},
	})
	require.NoError(t, repo.BindGroups(ctx, parent.ID, []int64{group.ID}))
	shadow := &service.Account{
		Name: prefix + "-shadow", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"model_mapping": map[string]any{}},
		Extra: map[string]any{}, QuotaDimension: service.QuotaDimensionSpark,
	}
	require.NoError(t, repo.CreateShadowWithAccountGroups(ctx, parent.ID, shadow, []service.AccountGroup{{GroupID: group.ID, Priority: 1}}))

	user := mustCreateUser(t, client, &service.User{Email: fmt.Sprintf("%s@example.com", prefix)})
	apiKey := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-" + prefix})
	_, err := integrationDB.ExecContext(ctx, `
		INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model)
		VALUES ($1, $2, $3, $4, 'gpt-test')
	`, user.ID, apiKey.ID, parent.ID, prefix+"-request")
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, `
		INSERT INTO scheduled_test_plans (account_id, model_id, cron_expression)
		VALUES ($1, 'gpt-test', '0 * * * *')
	`, parent.ID)
	require.NoError(t, err)
	var providerID int64
	err = integrationDB.QueryRowContext(ctx, `
		INSERT INTO mail_code_providers (name, type) VALUES ($1, 'test') RETURNING id
	`, prefix+"-mail-provider").Scan(&providerID)
	require.NoError(t, err)
	var mailboxID int64
	err = integrationDB.QueryRowContext(ctx, `
		INSERT INTO mail_code_mailboxes (provider_id, email, mailbox, bound_account_id)
		VALUES ($1, $2, $3, $4) RETURNING id
	`, providerID, prefix+"@example.com", prefix, parent.ID).Scan(&mailboxID)
	require.NoError(t, err)
	var monitorID int64
	err = integrationDB.QueryRowContext(ctx, `
		INSERT INTO channel_monitors (name, provider, endpoint, api_key_encrypted, primary_model, interval_seconds, created_by, account_id)
		VALUES ($1, 'openai', 'https://example.com', 'encrypted', 'gpt-test', 60, $2, $3) RETURNING id
	`, prefix+"-monitor", user.ID, parent.ID).Scan(&monitorID)
	require.NoError(t, err)

	routing, err := json.Marshal(map[string][]int64{"gpt-test": {parent.ID, shadow.ID, 999999}})
	require.NoError(t, err)
	_, err = integrationDB.ExecContext(ctx, `UPDATE groups SET model_routing = $1::jsonb, model_routing_enabled = true WHERE id = $2`, routing, group.ID)
	require.NoError(t, err)
	var channelID int64
	err = integrationDB.QueryRowContext(ctx, `INSERT INTO channels (name) VALUES ($1) RETURNING id`, prefix+"-channel").Scan(&channelID)
	require.NoError(t, err)
	var pricingRuleID int64
	err = integrationDB.QueryRowContext(ctx, `
		INSERT INTO channel_account_stats_pricing_rules (channel_id, name, account_ids)
		VALUES ($1, 'rule', $2) RETURNING id
	`, channelID, pq.Array([]int64{parent.ID, 999999})).Scan(&pricingRuleID)
	require.NoError(t, err)

	filter := service.AccountBulkFilter{Search: prefix + "-parent"}
	preview, err := repo.PreviewBatchDeleteTargets(ctx, service.AccountBatchDeleteTarget{Filters: &filter})
	require.NoError(t, err)
	require.Equal(t, int64(2), preview.Count)
	require.Equal(t, int64(1), preview.DirectCount)
	require.Equal(t, int64(1), preview.ShadowCount)

	late := mustCreateAccount(t, client, &service.Account{
		Name: prefix + "-parent-late", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{}, Extra: map[string]any{},
	})
	_, err = repo.DeleteBatchAccounts(ctx, service.AccountBatchDeleteTarget{Filters: &filter}, preview.TargetHash)
	require.Error(t, err)
	require.True(t, errors.Is(err, service.ErrAccountBatchDeleteTargetChanged))

	fresh, err := repo.PreviewBatchDeleteTargets(ctx, service.AccountBatchDeleteTarget{Filters: &filter})
	require.NoError(t, err)
	require.Equal(t, int64(3), fresh.Count)
	require.Equal(t, int64(2), fresh.DirectCount)
	require.Equal(t, int64(1), fresh.ShadowCount)
	_, err = integrationDB.ExecContext(ctx, `TRUNCATE scheduler_outbox`)
	require.NoError(t, err)

	result, err := repo.DeleteBatchAccounts(ctx, service.AccountBatchDeleteTarget{Filters: &filter}, fresh.TargetHash)
	require.NoError(t, err)
	require.Equal(t, int64(3), result.DeletedCount)
	require.Equal(t, int64(2), result.DirectDeletedCount)
	require.Equal(t, int64(1), result.ShadowCount)
	require.ElementsMatch(t, []int64{parent.ID, shadow.ID, late.ID}, result.DeletedIDs)
	require.ElementsMatch(t, []int64{parent.ID, late.ID}, result.DirectDeletedIDs)

	for _, accountID := range []int64{parent.ID, shadow.ID, late.ID} {
		_, getErr := repo.GetByID(ctx, accountID)
		require.ErrorIs(t, getErr, service.ErrAccountNotFound)
	}
	orphanShadow := &service.Account{
		Name: prefix + "-orphan", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{}, Extra: map[string]any{},
		QuotaDimension: service.QuotaDimensionSpark,
	}
	err = repo.CreateShadowWithAccountGroups(ctx, parent.ID, orphanShadow, nil)
	require.ErrorIs(t, err, service.ErrAccountNotFound)
	var deletedRows int
	err = integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE id = ANY($1) AND deleted_at IS NOT NULL`, pq.Array(result.DeletedIDs)).Scan(&deletedRows)
	require.NoError(t, err)
	require.Equal(t, 3, deletedRows)

	var usageCount, bindingCount, planCount int
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_logs WHERE account_id = $1`, parent.ID).Scan(&usageCount))
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM account_groups WHERE account_id = ANY($1)`, pq.Array(result.DeletedIDs)).Scan(&bindingCount))
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled_test_plans WHERE account_id = $1`, parent.ID).Scan(&planCount))
	require.Equal(t, 1, usageCount, "usage history must survive account soft deletion")
	require.Zero(t, bindingCount)
	require.Zero(t, planCount)

	var mailboxAccountID, monitorAccountID *int64
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT bound_account_id FROM mail_code_mailboxes WHERE id = $1`, mailboxID).Scan(&mailboxAccountID))
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT account_id FROM channel_monitors WHERE id = $1`, monitorID).Scan(&monitorAccountID))
	require.Nil(t, mailboxAccountID)
	require.Nil(t, monitorAccountID)

	var storedRouting []byte
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT model_routing FROM groups WHERE id = $1`, group.ID).Scan(&storedRouting))
	var routingAfter map[string][]int64
	require.NoError(t, json.Unmarshal(storedRouting, &routingAfter))
	require.Equal(t, []int64{999999}, routingAfter["gpt-test"])
	var accountIDs pq.Int64Array
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT account_ids FROM channel_account_stats_pricing_rules WHERE id = $1`, pricingRuleID).Scan(&accountIDs))
	require.Equal(t, pq.Int64Array{999999}, accountIDs)

	require.Equal(t, 1, cache.deleteBatchCalls)
	require.ElementsMatch(t, result.DeletedIDs, cache.deleteAccountIDs)
	var outboxPayload []byte
	err = integrationDB.QueryRowContext(ctx, `
		SELECT payload FROM scheduler_outbox WHERE event_type = $1 ORDER BY id DESC LIMIT 1
	`, service.SchedulerOutboxEventAccountBulkChanged).Scan(&outboxPayload)
	require.NoError(t, err)
	var payload struct {
		AccountIDs []int64 `json:"account_ids"`
		GroupIDs   []int64 `json:"group_ids"`
	}
	require.NoError(t, json.Unmarshal(outboxPayload, &payload))
	require.ElementsMatch(t, result.DeletedIDs, payload.AccountIDs)
	require.Contains(t, payload.GroupIDs, group.ID)
}
