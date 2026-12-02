//go:build integration

package repository

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestUsageBillingRepositoryApply_AdmittedBalanceConcurrent100(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)
	user := mustCreateUser(t, client, &service.User{Email: uuid.NewString() + "@example.com", PasswordHash: "hash", Balance: 0.1})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-admitted-" + uuid.NewString(), Name: "admitted-balance", Quota: 1000})
	const requests = 100
	requestIDs := make([]string, requests)
	command := func(requestID string) *service.UsageBillingCommand {
		return &service.UsageBillingCommand{RequestID: requestID, UserID: user.ID, APIKeyID: key.ID, SelectFundingSource: true, ActualCost: 1, APIKeyQuotaCost: 1}
	}
	type outcome struct {
		result *service.UsageBillingApplyResult
		err    error
	}
	outcomes := make(chan outcome, requests)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range requestIDs {
		requestIDs[i] = uuid.NewString()
		wg.Add(1)
		go func(requestID string) {
			defer wg.Done()
			<-start
			// These requests have already passed admission. Settlement must not
			// rerun a positive-balance guard after another request creates debt.
			result, err := repo.Apply(ctx, command(requestID))
			outcomes <- outcome{result, err}
		}(requestIDs[i])
	}
	close(start)
	wg.Wait()
	close(outcomes)
	applied := 0
	for outcome := range outcomes {
		require.NoError(t, outcome.err)
		require.NotNil(t, outcome.result)
		require.True(t, outcome.result.Applied)
		require.Equal(t, service.BillingTypeBalance, outcome.result.BillingType)
		require.Equal(t, 1.0, outcome.result.ActualCost)
		require.Nil(t, outcome.result.SubscriptionID)
		applied++
	}
	require.Equal(t, requests, applied)
	assertTotals := func() {
		var balance, quotaUsed float64
		require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT balance FROM users WHERE id=$1`, user.ID).Scan(&balance))
		require.Equal(t, -99.9, balance)
		require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT quota_used FROM api_keys WHERE id=$1`, key.ID).Scan(&quotaUsed))
		require.Equal(t, 100.0, quotaUsed)
	}
	assertTotals()
	for _, requestID := range requestIDs {
		result, err := repo.Apply(ctx, command(requestID))
		require.NoError(t, err)
		require.False(t, result.Applied)
	}
	assertTotals()
}

func TestUsageBillingRepositoryApply_LegacySourceCompatibility(t *testing.T) {
	for _, withLog := range []bool{false, true} {
		t.Run(fmt.Sprintf("with_log=%v", withLog), func(t *testing.T) {
			ctx := context.Background()
			client := testEntClient(t)
			repo := NewUsageBillingRepository(client, integrationDB)
			user := mustCreateUser(t, client, &service.User{Email: uuid.NewString() + "@example.com", PasswordHash: "hash", Balance: 10})
			key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-legacy-" + uuid.NewString(), Name: "legacy"})
			account := mustCreateAccount(t, client, &service.Account{Name: "legacy-" + uuid.NewString(), Type: service.AccountTypeAPIKey})
			group := mustCreateGroup(t, client, &service.Group{Name: "legacy-" + uuid.NewString(), Platform: service.PlatformAnthropic, SubscriptionType: service.SubscriptionTypeSubscription})
			sub := mustCreateSubscription(t, client, &service.UserSubscription{UserID: user.ID, GroupID: group.ID})
			requestID := uuid.NewString()
			legacy := &service.UsageBillingCommand{RequestID: requestID, APIKeyID: key.ID, UserID: user.ID, AccountID: account.ID, Model: "model", BillingType: service.BillingTypeSubscription, SubscriptionID: &sub.ID, SubscriptionCost: 1}
			first, err := repo.Apply(ctx, legacy)
			require.NoError(t, err)
			require.True(t, first.Applied)
			if withLog {
				_, err := NewUsageLogRepository(client, integrationDB).Create(ctx, &service.UsageLog{RequestID: requestID, UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, GroupID: &group.ID, Model: "model", SubscriptionID: &sub.ID, BillingType: service.BillingTypeSubscription, ActualCost: 1, TotalCost: 1, RateMultiplier: 1, CreatedAt: time.Now()})
				require.NoError(t, err)
			}
			retry := &service.UsageBillingCommand{RequestID: requestID, APIKeyID: key.ID, UserID: user.ID, AccountID: account.ID, Model: "model", SelectFundingSource: true, ActualGroupID: group.ID, ActualCost: 1}
			result, err := repo.Apply(ctx, retry)
			if withLog {
				require.NoError(t, err)
				require.False(t, result.Applied)
			} else {
				require.ErrorIs(t, err, service.ErrUsageBillingRequestConflict)
			}
			var usage, balance float64
			require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT daily_usage_usd FROM user_subscriptions WHERE id=$1`, sub.ID).Scan(&usage))
			require.Equal(t, 1.0, usage)
			require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT balance FROM users WHERE id=$1`, user.ID).Scan(&balance))
			require.Equal(t, 10.0, balance)
		})
	}
}

func TestUsageBillingRepositoryApply_SubscriptionCandidatesConcurrent(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)
	user := mustCreateUser(t, client, &service.User{Email: uuid.NewString() + "@example.com", PasswordHash: "hash", Balance: 0.1})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-funding-" + uuid.NewString(), Name: "funding", Quota: 1000})
	account := mustCreateAccount(t, client, &service.Account{Name: "funding-" + uuid.NewString(), Type: service.AccountTypeAPIKey})
	limit := 1.0
	var ids []int64
	for i := 0; i < 2; i++ {
		group := mustCreateGroup(t, client, &service.Group{Name: "funding-" + uuid.NewString(), Platform: service.PlatformAnthropic, SubscriptionType: service.SubscriptionTypeSubscription, DailyLimitUSD: &limit})
		sub := mustCreateSubscription(t, client, &service.UserSubscription{UserID: user.ID, GroupID: group.ID})
		_, err := integrationDB.ExecContext(ctx, `UPDATE user_subscriptions SET starts_at=NOW()-INTERVAL '1 hour', expires_at=NOW()+INTERVAL '10 days', status='active', daily_window_start=NOW(), weekly_window_start=NOW(), monthly_window_start=NOW(), daily_usage_usd=0.9 WHERE id=$1`, sub.ID)
		require.NoError(t, err)
		ids = append(ids, sub.ID)
	}
	const count = 20
	type outcome struct {
		result *service.UsageBillingApplyResult
		err    error
	}
	outcomes := make(chan outcome, count)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			cmd := &service.UsageBillingCommand{RequestID: uuid.NewString(), APIKeyID: key.ID, UserID: user.ID, AccountID: account.ID, ActualCost: 2, APIKeyQuotaCost: 2, SelectFundingSource: true, SubscriptionCandidateIDs: []int64{ids[1], ids[0]}}
			result, err := repo.Apply(ctx, cmd)
			outcomes <- outcome{result, err}
		}()
	}
	close(start)
	wg.Wait()
	close(outcomes)
	subscriptionCharges := 0
	for outcome := range outcomes {
		require.NoError(t, outcome.err)
		require.True(t, outcome.result.Applied)
		require.Equal(t, 2.0, outcome.result.ActualCost)
		if outcome.result.BillingType == service.BillingTypeSubscription {
			subscriptionCharges++
			require.NotNil(t, outcome.result.SubscriptionID)
			require.NotNil(t, outcome.result.SubscriptionGroupID)
		} else {
			require.Nil(t, outcome.result.SubscriptionID)
		}
	}
	require.Equal(t, 2, subscriptionCharges)
	var balance, quota float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT balance FROM users WHERE id=$1`, user.ID).Scan(&balance))
	require.InDelta(t, -35.9, balance, 1e-8)
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT quota_used FROM api_keys WHERE id=$1`, key.ID).Scan(&quota))
	require.Equal(t, 40.0, quota)
	for _, id := range ids {
		var usage float64
		require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT daily_usage_usd FROM user_subscriptions WHERE id=$1`, id).Scan(&usage))
		require.Equal(t, 2.9, usage)
	}
	cmd := &service.UsageBillingCommand{RequestID: uuid.NewString(), APIKeyID: key.ID, UserID: user.ID, ActualCost: 1, SelectFundingSource: true, SubscriptionCandidateIDs: ids}
	first, err := repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.True(t, first.Applied)
	cmd.SubscriptionCandidateIDs = nil
	cmd.RequestFingerprint = ""
	duplicate, err := repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.False(t, duplicate.Applied)
}

func TestUsageBillingRepositoryApply_SimpleModeWindowsConcurrentAndRetry(t *testing.T) {
	for _, expired := range []bool{false, true} {
		t.Run(fmt.Sprintf("expired=%v", expired), func(t *testing.T) {
			ctx := context.Background()
			client := testEntClient(t)
			repo := NewUsageBillingRepository(client, integrationDB)
			user := mustCreateUser(t, client, &service.User{Email: uuid.NewString() + "@example.com", PasswordHash: "hash", Balance: 100})
			key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-simple-" + uuid.NewString(), Name: "simple-windows", Quota: 100})
			account := mustCreateAccount(t, client, &service.Account{Name: "simple-" + uuid.NewString(), Type: service.AccountTypeAPIKey, Extra: map[string]any{"quota_limit": 100.0}})
			group := mustCreateGroup(t, client, &service.Group{Name: "simple-" + uuid.NewString(), Platform: service.PlatformAnthropic, SubscriptionType: service.SubscriptionTypeSubscription})
			subscription := mustCreateSubscription(t, client, &service.UserSubscription{UserID: user.ID, GroupID: group.ID})
			if expired {
				_, err := integrationDB.ExecContext(ctx, `UPDATE api_keys SET usage_5h=99, usage_1d=99, usage_7d=99, window_5h_start=NOW()-INTERVAL '8 days', window_1d_start=NOW()-INTERVAL '8 days', window_7d_start=NOW()-INTERVAL '8 days' WHERE id=$1`, key.ID)
				require.NoError(t, err)
			}
			const unique = 8
			ids := make([]string, unique)
			for i := range ids {
				ids[i] = uuid.NewString()
			}
			command := func(id string) *service.UsageBillingCommand {
				return &service.UsageBillingCommand{RequestID: id, APIKeyID: key.ID, UserID: user.ID, AccountID: account.ID, AccountType: account.Type, SubscriptionID: &subscription.ID, APIKeyRateLimitCost: 0.25}
			}
			type outcome struct {
				result *service.UsageBillingApplyResult
				err    error
			}
			results := make(chan outcome, unique*2)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := 0; i < unique*2; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					<-start
					result, err := repo.Apply(ctx, command(ids[i%unique]))
					results <- outcome{result, err}
				}(i)
			}
			close(start)
			wg.Wait()
			close(results)
			applied := 0
			for outcome := range results {
				require.NoError(t, outcome.err)
				require.NotNil(t, outcome.result)
				if outcome.result.Applied {
					applied++
				}
			}
			require.Equal(t, unique, applied)
			var usage5h, usage1d, usage7d, quota, balance, subUsage, accountQuota float64
			require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT usage_5h, usage_1d, usage_7d, quota_used FROM api_keys WHERE id=$1`, key.ID).Scan(&usage5h, &usage1d, &usage7d, &quota))
			require.Equal(t, 2.0, usage5h)
			require.Equal(t, 2.0, usage1d)
			require.Equal(t, 2.0, usage7d)
			require.Zero(t, quota)
			require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT balance FROM users WHERE id=$1`, user.ID).Scan(&balance))
			require.Equal(t, 100.0, balance)
			require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT daily_usage_usd FROM user_subscriptions WHERE id=$1`, subscription.ID).Scan(&subUsage))
			require.Zero(t, subUsage)
			require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COALESCE((extra->>'quota_used')::numeric, 0) FROM accounts WHERE id=$1`, account.ID).Scan(&accountQuota))
			require.Zero(t, accountQuota)
			cfg := &config.Config{RunMode: config.RunModeSimple, SimpleModeKeyRateLimitEnabled: true}
			eligibility := service.NewBillingCacheService(nil, nil, nil, NewAPIKeyRepository(client, integrationDB), nil, nil, cfg)
			t.Cleanup(eligibility.Stop)
			for _, window := range []struct {
				key  service.APIKey
				want error
			}{
				{service.APIKey{ID: key.ID, RateLimit5h: 2}, service.ErrAPIKeyRateLimit5hExceeded},
				{service.APIKey{ID: key.ID, RateLimit1d: 2}, service.ErrAPIKeyRateLimit1dExceeded},
				{service.APIKey{ID: key.ID, RateLimit7d: 2}, service.ErrAPIKeyRateLimit7dExceeded},
			} {
				require.ErrorIs(t, eligibility.CheckBillingEligibility(ctx, user, &window.key, nil, nil), window.want)
			}
			// Settlement remains idempotent when a key is deleted after admission;
			// its own windows are skipped without releasing the completed claim.
			deletedKeyRequest := command(uuid.NewString())
			_, err := integrationDB.ExecContext(ctx, `UPDATE api_keys SET deleted_at=NOW() WHERE id=$1`, key.ID)
			require.NoError(t, err)
			result, err := repo.Apply(ctx, deletedKeyRequest)
			require.NoError(t, err)
			require.True(t, result.Applied)
			result, err = repo.Apply(ctx, deletedKeyRequest)
			require.NoError(t, err)
			require.False(t, result.Applied)
			var claims int
			require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_billing_dedup WHERE request_id=$1 AND api_key_id=$2`, deletedKeyRequest.RequestID, key.ID).Scan(&claims))
			require.Equal(t, 1, claims)
			require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT usage_5h, usage_1d, usage_7d FROM api_keys WHERE id=$1`, key.ID).Scan(&usage5h, &usage1d, &usage7d))
			require.Equal(t, 2.0, usage5h)
			require.Equal(t, 2.0, usage1d)
			require.Equal(t, 2.0, usage7d)
			_, err = integrationDB.ExecContext(ctx, `UPDATE api_keys SET deleted_at=NULL WHERE id=$1`, key.ID)
			require.NoError(t, err)
			result, err = repo.Apply(ctx, deletedKeyRequest)
			require.NoError(t, err)
			require.False(t, result.Applied, "restoring a key must not replay a completed settlement")

			// A real window update failure must roll back both its counters and
			// dedup claim, allowing the identical command to succeed on retry.
			constraintName := fmt.Sprintf("simple_mode_window_retry_%d", key.ID)
			_, err = integrationDB.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE api_keys ADD CONSTRAINT %s CHECK (id <> %d OR usage_5h <= 2)`, pq.QuoteIdentifier(constraintName), key.ID))
			require.NoError(t, err)
			dropConstraintSQL := fmt.Sprintf(`ALTER TABLE api_keys DROP CONSTRAINT IF EXISTS %s`, pq.QuoteIdentifier(constraintName))
			t.Cleanup(func() {
				_, err := integrationDB.ExecContext(context.Background(), dropConstraintSQL)
				require.NoError(t, err)
			})
			retry := command(uuid.NewString())
			_, err = repo.Apply(ctx, retry)
			var constraintErr *pq.Error
			require.ErrorAs(t, err, &constraintErr)
			require.Equal(t, pq.ErrorCode("23514"), constraintErr.Code)
			require.Equal(t, constraintName, constraintErr.Constraint)
			require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_billing_dedup WHERE request_id=$1 AND api_key_id=$2`, retry.RequestID, key.ID).Scan(&claims))
			require.Zero(t, claims)
			require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT usage_5h, usage_1d, usage_7d FROM api_keys WHERE id=$1`, key.ID).Scan(&usage5h, &usage1d, &usage7d))
			require.Equal(t, 2.0, usage5h)
			require.Equal(t, 2.0, usage1d)
			require.Equal(t, 2.0, usage7d)
			_, err = integrationDB.ExecContext(ctx, dropConstraintSQL)
			require.NoError(t, err)
			result, err = repo.Apply(ctx, retry)
			require.NoError(t, err)
			require.True(t, result.Applied)
			result, err = repo.Apply(ctx, retry)
			require.NoError(t, err)
			require.False(t, result.Applied)
			require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT usage_5h, usage_1d, usage_7d FROM api_keys WHERE id=$1`, key.ID).Scan(&usage5h, &usage1d, &usage7d))
			require.Equal(t, 2.25, usage5h)
			require.Equal(t, 2.25, usage1d)
			require.Equal(t, 2.25, usage7d)
		})
	}
}

func TestUsageBillingRepositoryApply_DeduplicatesBalanceBilling(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)

	user := mustCreateUser(t, client, &service.User{
		Email:        fmt.Sprintf("usage-billing-user-%d@example.com", time.Now().UnixNano()),
		PasswordHash: "hash",
		Balance:      100,
	})
	apiKey := mustCreateApiKey(t, client, &service.APIKey{
		UserID: user.ID,
		Key:    "sk-usage-billing-" + uuid.NewString(),
		Name:   "billing",
		Quota:  1,
	})
	account := mustCreateAccount(t, client, &service.Account{
		Name: "usage-billing-account-" + uuid.NewString(),
		Type: service.AccountTypeAPIKey,
	})

	requestID := uuid.NewString()
	cmd := &service.UsageBillingCommand{
		RequestID:           requestID,
		APIKeyID:            apiKey.ID,
		UserID:              user.ID,
		AccountID:           account.ID,
		AccountType:         service.AccountTypeAPIKey,
		BalanceCost:         1.25,
		APIKeyQuotaCost:     1.25,
		APIKeyRateLimitCost: 1.25,
	}

	result1, err := repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.NotNil(t, result1)
	require.True(t, result1.Applied)
	require.True(t, result1.APIKeyQuotaExhausted)

	result2, err := repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.NotNil(t, result2)
	require.False(t, result2.Applied)

	var balance float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT balance FROM users WHERE id = $1", user.ID).Scan(&balance))
	require.InDelta(t, 98.75, balance, 0.000001)

	var quotaUsed float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT quota_used FROM api_keys WHERE id = $1", apiKey.ID).Scan(&quotaUsed))
	require.InDelta(t, 1.25, quotaUsed, 0.000001)

	var usage5h float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT usage_5h FROM api_keys WHERE id = $1", apiKey.ID).Scan(&usage5h))
	require.InDelta(t, 1.25, usage5h, 0.000001)

	var status string
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT status FROM api_keys WHERE id = $1", apiKey.ID).Scan(&status))
	require.Equal(t, service.StatusAPIKeyQuotaExhausted, status)

	var dedupCount int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM usage_billing_dedup WHERE request_id = $1 AND api_key_id = $2", requestID, apiKey.ID).Scan(&dedupCount))
	require.Equal(t, 1, dedupCount)
}

func TestUsageBillingRepositoryApply_DeduplicatesSubscriptionBilling(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)

	user := mustCreateUser(t, client, &service.User{
		Email:        fmt.Sprintf("usage-billing-sub-user-%d@example.com", time.Now().UnixNano()),
		PasswordHash: "hash",
	})
	group := mustCreateGroup(t, client, &service.Group{
		Name:             "usage-billing-group-" + uuid.NewString(),
		Platform:         service.PlatformAnthropic,
		SubscriptionType: service.SubscriptionTypeSubscription,
	})
	apiKey := mustCreateApiKey(t, client, &service.APIKey{
		UserID:  user.ID,
		GroupID: &group.ID,
		Key:     "sk-usage-billing-sub-" + uuid.NewString(),
		Name:    "billing-sub",
	})
	subscription := mustCreateSubscription(t, client, &service.UserSubscription{
		UserID:  user.ID,
		GroupID: group.ID,
	})

	requestID := uuid.NewString()
	cmd := &service.UsageBillingCommand{
		RequestID:        requestID,
		APIKeyID:         apiKey.ID,
		UserID:           user.ID,
		AccountID:        0,
		SubscriptionID:   &subscription.ID,
		SubscriptionCost: 2.5,
	}

	result1, err := repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.True(t, result1.Applied)

	result2, err := repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.False(t, result2.Applied)

	var dailyUsage float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT daily_usage_usd FROM user_subscriptions WHERE id = $1", subscription.ID).Scan(&dailyUsage))
	require.InDelta(t, 2.5, dailyUsage, 0.000001)
}

func TestUsageBillingRepositoryApply_RequestFingerprintConflict(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)

	user := mustCreateUser(t, client, &service.User{
		Email:        fmt.Sprintf("usage-billing-conflict-user-%d@example.com", time.Now().UnixNano()),
		PasswordHash: "hash",
		Balance:      100,
	})
	apiKey := mustCreateApiKey(t, client, &service.APIKey{
		UserID: user.ID,
		Key:    "sk-usage-billing-conflict-" + uuid.NewString(),
		Name:   "billing-conflict",
	})

	requestID := uuid.NewString()
	_, err := repo.Apply(ctx, &service.UsageBillingCommand{
		RequestID:   requestID,
		APIKeyID:    apiKey.ID,
		UserID:      user.ID,
		BalanceCost: 1.25,
	})
	require.NoError(t, err)

	_, err = repo.Apply(ctx, &service.UsageBillingCommand{
		RequestID:   requestID,
		APIKeyID:    apiKey.ID,
		UserID:      user.ID,
		BalanceCost: 2.50,
	})
	require.ErrorIs(t, err, service.ErrUsageBillingRequestConflict)
}

func TestUsageBillingRepositoryApply_DeletedAPIKeyStillBillsBalance(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)

	user := mustCreateUser(t, client, &service.User{
		Email:        fmt.Sprintf("usage-billing-deleted-key-user-%d@example.com", time.Now().UnixNano()),
		PasswordHash: "hash",
		Balance:      100,
	})
	apiKey := mustCreateApiKey(t, client, &service.APIKey{
		UserID:      user.ID,
		Key:         "sk-usage-billing-deleted-key-" + uuid.NewString(),
		Name:        "billing-deleted-key",
		Quota:       50,
		RateLimit5h: 50,
	})
	account := mustCreateAccount(t, client, &service.Account{
		Name: "usage-billing-deleted-key-account-" + uuid.NewString(),
		Type: service.AccountTypeAPIKey,
	})

	_, err := integrationDB.ExecContext(ctx, "UPDATE api_keys SET deleted_at = NOW() WHERE id = $1", apiKey.ID)
	require.NoError(t, err)

	requestID := uuid.NewString()
	result, err := repo.Apply(ctx, &service.UsageBillingCommand{
		RequestID:           requestID,
		APIKeyID:            apiKey.ID,
		UserID:              user.ID,
		AccountID:           account.ID,
		AccountType:         service.AccountTypeAPIKey,
		BalanceCost:         1.25,
		APIKeyQuotaCost:     1.25,
		APIKeyRateLimitCost: 1.25,
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Applied)
	require.False(t, result.APIKeyQuotaExhausted)

	var balance float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT balance FROM users WHERE id = $1", user.ID).Scan(&balance))
	require.InDelta(t, 98.75, balance, 0.000001)

	var quotaUsed, usage5h float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT quota_used, usage_5h FROM api_keys WHERE id = $1", apiKey.ID).Scan(&quotaUsed, &usage5h))
	require.InDelta(t, 0, quotaUsed, 0.000001)
	require.InDelta(t, 0, usage5h, 0.000001)

	var dedupCount int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM usage_billing_dedup WHERE request_id = $1 AND api_key_id = $2", requestID, apiKey.ID).Scan(&dedupCount))
	require.Equal(t, 1, dedupCount)
}

func TestUsageBillingRepositoryApply_DeletedAccountStillBillsBalance(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)

	user := mustCreateUser(t, client, &service.User{
		Email:        fmt.Sprintf("usage-billing-deleted-account-user-%d@example.com", time.Now().UnixNano()),
		PasswordHash: "hash",
		Balance:      100,
	})
	apiKey := mustCreateApiKey(t, client, &service.APIKey{
		UserID: user.ID,
		Key:    "sk-usage-billing-deleted-account-" + uuid.NewString(),
		Name:   "billing-deleted-account",
	})
	account := mustCreateAccount(t, client, &service.Account{
		Name:     "usage-billing-deleted-account-" + uuid.NewString(),
		Platform: service.PlatformGemini,
		Type:     service.AccountTypeServiceAccount,
	})

	_, err := integrationDB.ExecContext(ctx, "UPDATE accounts SET deleted_at = NOW() WHERE id = $1", account.ID)
	require.NoError(t, err)

	requestID := uuid.NewString()
	result, err := repo.Apply(ctx, &service.UsageBillingCommand{
		RequestID:        requestID,
		APIKeyID:         apiKey.ID,
		UserID:           user.ID,
		AccountID:        account.ID,
		AccountType:      service.AccountTypeServiceAccount,
		BalanceCost:      1.25,
		AccountQuotaCost: 1.25,
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Applied)
	require.Nil(t, result.QuotaState)

	var balance float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT balance FROM users WHERE id = $1", user.ID).Scan(&balance))
	require.InDelta(t, 98.75, balance, 0.000001)

	var dedupCount int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM usage_billing_dedup WHERE request_id = $1 AND api_key_id = $2", requestID, apiKey.ID).Scan(&dedupCount))
	require.Equal(t, 1, dedupCount)
}

func TestUsageBillingRepositoryApply_UpdatesAccountQuota(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)

	user := mustCreateUser(t, client, &service.User{
		Email:        fmt.Sprintf("usage-billing-account-user-%d@example.com", time.Now().UnixNano()),
		PasswordHash: "hash",
	})
	apiKey := mustCreateApiKey(t, client, &service.APIKey{
		UserID: user.ID,
		Key:    "sk-usage-billing-account-" + uuid.NewString(),
		Name:   "billing-account",
	})
	account := mustCreateAccount(t, client, &service.Account{
		Name: "usage-billing-account-quota-" + uuid.NewString(),
		Type: service.AccountTypeAPIKey,
		Extra: map[string]any{
			"quota_limit": 100.0,
		},
	})

	_, err := repo.Apply(ctx, &service.UsageBillingCommand{
		RequestID:        uuid.NewString(),
		APIKeyID:         apiKey.ID,
		UserID:           user.ID,
		AccountID:        account.ID,
		AccountType:      service.AccountTypeAPIKey,
		AccountQuotaCost: 3.5,
	})
	require.NoError(t, err)

	var quotaUsed float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT COALESCE((extra->>'quota_used')::numeric, 0) FROM accounts WHERE id = $1", account.ID).Scan(&quotaUsed))
	require.InDelta(t, 3.5, quotaUsed, 0.000001)
}

// service_account 只设总上限：累加 quota_used；日/周用量只在设置了对应 limit 时累加，未跨越上限不入队调度 outbox。
func TestUsageBillingRepositoryApply_UpdatesServiceAccountQuota(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)

	user := mustCreateUser(t, client, &service.User{
		Email:        fmt.Sprintf("usage-billing-sa-user-%d@example.com", time.Now().UnixNano()),
		PasswordHash: "hash",
	})
	apiKey := mustCreateApiKey(t, client, &service.APIKey{
		UserID: user.ID,
		Key:    "sk-usage-billing-sa-" + uuid.NewString(),
		Name:   "billing-sa",
	})
	account := mustCreateAccount(t, client, &service.Account{
		Name:     "usage-billing-sa-quota-" + uuid.NewString(),
		Platform: service.PlatformGemini,
		Type:     service.AccountTypeServiceAccount,
		Extra: map[string]any{
			"quota_limit": 100.0,
		},
	})

	for _, cost := range []float64{2.25, 1.5} {
		_, err := repo.Apply(ctx, &service.UsageBillingCommand{
			RequestID:        uuid.NewString(),
			APIKeyID:         apiKey.ID,
			UserID:           user.ID,
			AccountID:        account.ID,
			AccountType:      service.AccountTypeServiceAccount,
			AccountQuotaCost: cost,
		})
		require.NoError(t, err)
	}

	var quotaUsed float64
	var hasDailyUsed, hasWeeklyUsed bool
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT COALESCE((extra->>'quota_used')::numeric, 0), extra ? 'quota_daily_used', extra ? 'quota_weekly_used' FROM accounts WHERE id = $1",
		account.ID,
	).Scan(&quotaUsed, &hasDailyUsed, &hasWeeklyUsed))
	require.InDelta(t, 3.75, quotaUsed, 0.000001)
	require.False(t, hasDailyUsed)
	require.False(t, hasWeeklyUsed)

	var outboxCount int
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM scheduler_outbox WHERE event_type = $1 AND account_id = $2",
		service.SchedulerOutboxEventAccountChanged, account.ID,
	).Scan(&outboxCount))
	require.Zero(t, outboxCount, "service_account under its limit must not enqueue scheduler outbox")
}

func TestUsageBillingRepositoryApply_EnqueuesSchedulerOutboxOnQuotaCrossing(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)

	newFixture := func(t *testing.T, extra map[string]any) (int64, int64) {
		t.Helper()
		user := mustCreateUser(t, client, &service.User{
			Email:        fmt.Sprintf("usage-billing-outbox-user-%d-%s@example.com", time.Now().UnixNano(), uuid.NewString()),
			PasswordHash: "hash",
		})
		apiKey := mustCreateApiKey(t, client, &service.APIKey{
			UserID: user.ID,
			Key:    "sk-usage-billing-outbox-" + uuid.NewString(),
			Name:   "billing-outbox",
		})
		account := mustCreateAccount(t, client, &service.Account{
			Name:  "usage-billing-outbox-" + uuid.NewString(),
			Type:  service.AccountTypeAPIKey,
			Extra: extra,
		})
		return apiKey.ID, account.ID
	}

	outboxCountFor := func(t *testing.T, accountID int64) int {
		t.Helper()
		var count int
		require.NoError(t, integrationDB.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM scheduler_outbox WHERE event_type = $1 AND account_id = $2",
			service.SchedulerOutboxEventAccountChanged, accountID,
		).Scan(&count))
		return count
	}

	t.Run("daily_first_crossing_enqueues", func(t *testing.T) {
		apiKeyID, accountID := newFixture(t, map[string]any{
			"quota_daily_limit": 10.0,
		})
		// 第一次低于日限额：不应入队 outbox
		_, err := repo.Apply(ctx, &service.UsageBillingCommand{
			RequestID:        uuid.NewString(),
			APIKeyID:         apiKeyID,
			AccountID:        accountID,
			AccountType:      service.AccountTypeAPIKey,
			AccountQuotaCost: 4,
		})
		require.NoError(t, err)
		require.Equal(t, 0, outboxCountFor(t, accountID), "below limit should not enqueue")

		// 第二次跨越日限额：应入队一次 outbox
		_, err = repo.Apply(ctx, &service.UsageBillingCommand{
			RequestID:        uuid.NewString(),
			APIKeyID:         apiKeyID,
			AccountID:        accountID,
			AccountType:      service.AccountTypeAPIKey,
			AccountQuotaCost: 8,
		})
		require.NoError(t, err)
		require.Equal(t, 1, outboxCountFor(t, accountID), "crossing daily limit should enqueue once")

		// 再次递增（已超）：不应重复入队
		_, err = repo.Apply(ctx, &service.UsageBillingCommand{
			RequestID:        uuid.NewString(),
			APIKeyID:         apiKeyID,
			AccountID:        accountID,
			AccountType:      service.AccountTypeAPIKey,
			AccountQuotaCost: 2,
		})
		require.NoError(t, err)
		require.Equal(t, 1, outboxCountFor(t, accountID), "subsequent increments beyond limit should not re-enqueue")
	})

	t.Run("weekly_first_crossing_enqueues", func(t *testing.T) {
		apiKeyID, accountID := newFixture(t, map[string]any{
			"quota_weekly_limit": 10.0,
		})
		_, err := repo.Apply(ctx, &service.UsageBillingCommand{
			RequestID:        uuid.NewString(),
			APIKeyID:         apiKeyID,
			AccountID:        accountID,
			AccountType:      service.AccountTypeAPIKey,
			AccountQuotaCost: 15, // 单次即跨越
		})
		require.NoError(t, err)
		require.Equal(t, 1, outboxCountFor(t, accountID), "single-shot crossing weekly limit should enqueue once")
	})

	t.Run("total_first_crossing_enqueues", func(t *testing.T) {
		apiKeyID, accountID := newFixture(t, map[string]any{
			"quota_limit": 10.0,
		})
		_, err := repo.Apply(ctx, &service.UsageBillingCommand{
			RequestID:        uuid.NewString(),
			APIKeyID:         apiKeyID,
			AccountID:        accountID,
			AccountType:      service.AccountTypeAPIKey,
			AccountQuotaCost: 4,
		})
		require.NoError(t, err)
		require.Equal(t, 0, outboxCountFor(t, accountID), "below limit should not enqueue")

		_, err = repo.Apply(ctx, &service.UsageBillingCommand{
			RequestID:        uuid.NewString(),
			APIKeyID:         apiKeyID,
			AccountID:        accountID,
			AccountType:      service.AccountTypeAPIKey,
			AccountQuotaCost: 8,
		})
		require.NoError(t, err)
		require.Equal(t, 1, outboxCountFor(t, accountID), "crossing total limit should enqueue once")
	})
}

func TestIncrementUsageBillingAccountQuota_StatementVariantsMatchFullStatement(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	now := time.Now().UTC()
	at := func(offset time.Duration) string { return now.Add(offset).Format(time.RFC3339) }

	// dailyUnset/weeklyUnset 为库中该维度视为未设置上限：省略该维度的语句在这些配置上命中，其余配置命中 0 行。
	configs := []struct {
		name        string
		extra       map[string]any
		rawExtra    string
		dailyUnset  bool
		weeklyUnset bool
		wantErr     bool
	}{
		{name: "no_limits", extra: map[string]any{}, dailyUnset: true, weeklyUnset: true},
		{name: "total_only", extra: map[string]any{"quota_limit": 100.0, "quota_used": 3.0}, dailyUnset: true, weeklyUnset: true},
		{name: "zero_and_negative_period_limits", extra: map[string]any{"quota_limit": 5.0, "quota_daily_limit": 0.0, "quota_weekly_limit": -1.0}, dailyUnset: true, weeklyUnset: true},
		{name: "null_period_limits", extra: map[string]any{"quota_daily_limit": nil, "quota_weekly_limit": nil}, dailyUnset: true, weeklyUnset: true},
		{name: "string_period_limits", extra: map[string]any{"quota_daily_limit": "10", "quota_weekly_limit": "0"}},
		{name: "daily_rolling_active", extra: map[string]any{"quota_daily_limit": 10.0, "quota_daily_used": 4.0, "quota_daily_start": at(-time.Hour)}, weeklyUnset: true},
		{name: "daily_rolling_expired", extra: map[string]any{"quota_daily_limit": 10.0, "quota_daily_used": 9.0, "quota_daily_start": at(-30 * time.Hour)}, weeklyUnset: true},
		{name: "daily_fixed_expired", extra: map[string]any{
			"quota_daily_limit": 10.0, "quota_daily_used": 7.0, "quota_daily_reset_mode": "fixed",
			"quota_daily_reset_hour": 3, "quota_reset_timezone": "Asia/Shanghai", "quota_daily_reset_at": at(-2 * time.Hour),
		}, weeklyUnset: true},
		{name: "weekly_rolling_active", extra: map[string]any{"quota_weekly_limit": 50.0, "quota_weekly_used": 20.0, "quota_weekly_start": at(-48 * time.Hour)}, dailyUnset: true},
		{name: "weekly_fixed_expired", extra: map[string]any{
			"quota_weekly_limit": 50.0, "quota_weekly_used": 49.0, "quota_weekly_reset_mode": "fixed",
			"quota_weekly_reset_day": 1, "quota_weekly_reset_hour": 0, "quota_reset_timezone": "UTC", "quota_weekly_reset_at": at(-time.Hour),
		}, dailyUnset: true},
		{name: "daily_and_weekly", extra: map[string]any{
			"quota_limit": 100.0, "quota_daily_limit": 10.0, "quota_weekly_limit": 50.0,
			"quota_daily_used": 1.0, "quota_weekly_used": 2.0, "quota_daily_start": at(-time.Hour), "quota_weekly_start": at(-200 * time.Hour),
		}},
		{name: "array_extra", rawExtra: `[]`},
		{name: "scalar_extra", rawExtra: `"value"`},
		{name: "non_numeric_daily_limit", extra: map[string]any{"quota_daily_limit": "abc"}, weeklyUnset: true, wantErr: true},
		{name: "boolean_weekly_limit", extra: map[string]any{"quota_weekly_limit": true}, dailyUnset: true, wantErr: true},
	}

	for _, cfg := range configs {
		for _, hints := range [][2]bool{{false, false}, {true, false}, {false, true}, {true, true}} {
			t.Run(fmt.Sprintf("%s/daily=%v/weekly=%v", cfg.name, hints[0], hints[1]), func(t *testing.T) {
				variant := mustCreateAccount(t, client, &service.Account{
					Name:  "usage-billing-quota-variant-" + uuid.NewString(),
					Type:  service.AccountTypeAPIKey,
					Extra: maps.Clone(cfg.extra),
				})
				reference := mustCreateAccount(t, client, &service.Account{
					Name:  "usage-billing-quota-reference-" + uuid.NewString(),
					Type:  service.AccountTypeAPIKey,
					Extra: maps.Clone(cfg.extra),
				})
				if cfg.rawExtra != "" {
					_, err := integrationDB.ExecContext(ctx, "UPDATE accounts SET extra = $1::jsonb WHERE id IN ($2, $3)", cfg.rawExtra, variant.ID, reference.ID)
					require.NoError(t, err)
					t.Cleanup(func() {
						_, _ = integrationDB.ExecContext(ctx, "UPDATE accounts SET extra = '{}'::jsonb WHERE id IN ($1, $2)", variant.ID, reference.ID)
					})
				}

				if cfg.wantErr {
					sqlState := func(accountID int64, daily, weekly bool) pq.ErrorCode {
						tx, err := integrationDB.BeginTx(ctx, nil)
						require.NoError(t, err)
						defer func() { _ = tx.Rollback() }()
						_, err = incrementUsageBillingAccountQuota(ctx, tx, accountID, 2.5, daily, weekly)
						var pqErr *pq.Error
						require.ErrorAs(t, err, &pqErr)
						return pqErr.Code
					}
					require.Equal(t, sqlState(reference.ID, true, true), sqlState(variant.ID, hints[0], hints[1]))
					return
				}

				tx, err := integrationDB.BeginTx(ctx, nil)
				require.NoError(t, err)
				defer func() { _ = tx.Rollback() }()

				isObject := cfg.rawExtra == ""
				wantHit := (hints[0] && hints[1]) || (isObject && (hints[0] || cfg.dailyUnset) && (hints[1] || cfg.weeklyUnset))
				_, err = tx.ExecContext(ctx, "SAVEPOINT quota_variant_probe")
				require.NoError(t, err)
				probe, err := execAccountQuotaIncrement(ctx, tx, accountQuotaIncrementSQLs[accountQuotaIncrementSQLIndex(hints[0], hints[1])], variant.ID, 2.5)
				require.NoError(t, err)
				require.Equal(t, wantHit, probe != nil, "variant statement hit")
				_, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT quota_variant_probe")
				require.NoError(t, err)

				got, err := incrementUsageBillingAccountQuota(ctx, tx, variant.ID, 2.5, hints[0], hints[1])
				require.NoError(t, err)
				want, err := incrementUsageBillingAccountQuota(ctx, tx, reference.ID, 2.5, true, true)
				require.NoError(t, err)
				require.Equal(t, *want, *got)

				var gotExtra, wantExtra string
				var sameExtra, sameUpdatedAt bool
				require.NoError(t, tx.QueryRowContext(ctx,
					"SELECT v.extra::text, r.extra::text, v.extra = r.extra, v.updated_at = r.updated_at FROM accounts v, accounts r WHERE v.id = $1 AND r.id = $2",
					variant.ID, reference.ID,
				).Scan(&gotExtra, &wantExtra, &sameExtra, &sameUpdatedAt))
				require.True(t, sameExtra, "variant extra %s != reference extra %s", gotExtra, wantExtra)
				require.True(t, sameUpdatedAt)
			})
		}
	}
}

func TestDashboardAggregationRepositoryCleanupUsageBillingDedup_BatchDeletesOldRows(t *testing.T) {
	ctx := context.Background()
	repo := newDashboardAggregationRepositoryWithSQL(integrationDB)

	oldRequestID := "dedup-old-" + uuid.NewString()
	newRequestID := "dedup-new-" + uuid.NewString()
	oldCreatedAt := time.Now().UTC().AddDate(0, 0, -400)
	newCreatedAt := time.Now().UTC().Add(-time.Hour)

	_, err := integrationDB.ExecContext(ctx, `
		INSERT INTO usage_billing_dedup (request_id, api_key_id, request_fingerprint, created_at)
		VALUES ($1, 1, $2, $3), ($4, 1, $5, $6)
	`,
		oldRequestID, strings.Repeat("a", 64), oldCreatedAt,
		newRequestID, strings.Repeat("b", 64), newCreatedAt,
	)
	require.NoError(t, err)

	require.NoError(t, repo.CleanupUsageBillingDedup(ctx, time.Now().UTC().AddDate(0, 0, -365)))

	var oldCount int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM usage_billing_dedup WHERE request_id = $1", oldRequestID).Scan(&oldCount))
	require.Equal(t, 0, oldCount)

	var newCount int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM usage_billing_dedup WHERE request_id = $1", newRequestID).Scan(&newCount))
	require.Equal(t, 1, newCount)

	var archivedCount int
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM usage_billing_dedup_archive WHERE request_id = $1", oldRequestID).Scan(&archivedCount))
	require.Equal(t, 1, archivedCount)
}

func TestUsageBillingRepositoryApply_DeduplicatesAgainstArchivedKey(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB)
	aggRepo := newDashboardAggregationRepositoryWithSQL(integrationDB)

	user := mustCreateUser(t, client, &service.User{
		Email:        fmt.Sprintf("usage-billing-archive-user-%d@example.com", time.Now().UnixNano()),
		PasswordHash: "hash",
		Balance:      100,
	})
	apiKey := mustCreateApiKey(t, client, &service.APIKey{
		UserID: user.ID,
		Key:    "sk-usage-billing-archive-" + uuid.NewString(),
		Name:   "billing-archive",
	})

	requestID := uuid.NewString()
	cmd := &service.UsageBillingCommand{
		RequestID:   requestID,
		APIKeyID:    apiKey.ID,
		UserID:      user.ID,
		BalanceCost: 1.25,
	}

	result1, err := repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.True(t, result1.Applied)

	_, err = integrationDB.ExecContext(ctx, `
		UPDATE usage_billing_dedup
		SET created_at = $1
		WHERE request_id = $2 AND api_key_id = $3
	`, time.Now().UTC().AddDate(0, 0, -400), requestID, apiKey.ID)
	require.NoError(t, err)
	require.NoError(t, aggRepo.CleanupUsageBillingDedup(ctx, time.Now().UTC().AddDate(0, 0, -365)))

	result2, err := repo.Apply(ctx, cmd)
	require.NoError(t, err)
	require.False(t, result2.Applied)

	var balance float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT balance FROM users WHERE id = $1", user.ID).Scan(&balance))
	require.InDelta(t, 98.75, balance, 0.000001)
}
