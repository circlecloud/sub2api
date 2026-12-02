//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type simpleModeUsageLedger struct {
	UsageBillingRepository
	data         APIKeyRateLimitData
	fingerprints map[string]string
	err          error
	calls        int
	applied      int
}

func (s *simpleModeUsageLedger) Apply(_ context.Context, cmd *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	cmd.Normalize()
	if s.fingerprints == nil {
		s.fingerprints = make(map[string]string)
	}
	if fingerprint, ok := s.fingerprints[cmd.RequestID]; ok {
		if fingerprint != cmd.RequestFingerprint {
			return nil, ErrUsageBillingRequestConflict
		}
		return &UsageBillingApplyResult{}, nil
	}
	s.fingerprints[cmd.RequestID] = cmd.RequestFingerprint
	s.data.Usage5h += cmd.APIKeyRateLimitCost
	s.data.Usage1d += cmd.APIKeyRateLimitCost
	s.data.Usage7d += cmd.APIKeyRateLimitCost
	now := time.Now()
	s.data.Window5hStart, s.data.Window1dStart, s.data.Window7dStart = &now, &now, &now
	s.applied++
	return &UsageBillingApplyResult{Applied: true}, nil
}

func (s *simpleModeUsageLedger) GetRateLimitData(context.Context, int64) (*APIKeyRateLimitData, error) {
	return &s.data, s.err
}

func simpleModeUsageRecorder(openAI bool, logs *openAIRecordUsageLogRepoStub, repo UsageBillingRepository, key *APIKey) (func() error, *DeferredService) {
	user := &User{ID: 2}
	account := &Account{ID: 3, Type: AccountTypeAPIKey}
	if openAI {
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(logs, repo, nil, nil, nil)
		svc.cfg.RunMode = config.RunModeSimple
		svc.cfg.SimpleModeKeyRateLimitEnabled = true
		return func() error {
			return svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{RequestID: "retry-request", Model: "gpt-5.1", Usage: OpenAIUsage{InputTokens: 100, OutputTokens: 20}},
				APIKey: key, User: user, Account: account, RequestPayloadHash: "payload",
			})
		}, svc.deferredService
	}
	svc := newGatewayRecordUsageServiceWithBillingRepoForTest(logs, repo, nil, nil)
	svc.cfg.RunMode = config.RunModeSimple
	svc.cfg.SimpleModeKeyRateLimitEnabled = true
	return func() error {
		return svc.RecordUsage(context.Background(), &RecordUsageInput{
			Result: &ForwardResult{RequestID: "retry-request", Model: "claude-sonnet-4", Usage: ClaudeUsage{InputTokens: 100, OutputTokens: 20}},
			APIKey: key, User: user, Account: account, RequestPayloadHash: "payload",
		})
	}, svc.deferredService
}

func requireSimpleModeLastUsedScheduled(t *testing.T, deferred *DeferredService, notBefore time.Time) {
	t.Helper()
	count := 0
	deferred.lastUsedUpdates.Range(func(key, value any) bool {
		count++
		require.Equal(t, int64(3), key)
		updatedAt, ok := value.(time.Time)
		require.True(t, ok)
		require.False(t, updatedAt.Before(notBefore), "accepted upstream usage must schedule last-used even when window billing fails or is deduplicated")
		return true
	})
	require.Equal(t, 1, count, "retries coalesce into one pending account update")
}

func TestSimpleModeRecordUsageWindowRetryAndEligibility(t *testing.T) {
	for _, openAI := range []bool{false, true} {
		for _, window := range []string{"5h", "1d", "7d"} {
			t.Run(fmt.Sprintf("openai=%v/window=%s", openAI, window), func(t *testing.T) {
				logs := &openAIRecordUsageLogRepoStub{inserted: true}
				dbErr := errors.New("database unavailable")
				ledger := &simpleModeUsageLedger{err: dbErr}
				key := &APIKey{ID: 1, RateLimit5h: 10, Group: &Group{RateMultiplier: 1.5}}
				record, deferred := simpleModeUsageRecorder(openAI, logs, ledger, key)
				started := time.Now()
				require.ErrorIs(t, record(), dbErr)
				requireSimpleModeLastUsedScheduled(t, deferred, started)
				require.Zero(t, ledger.applied)
				require.Equal(t, 1, logs.calls)
				require.Positive(t, logs.lastLog.ActualCost, "retain priced usage when its window transaction fails")
				ledger.err = nil
				started = time.Now()
				require.NoError(t, record())
				requireSimpleModeLastUsedScheduled(t, deferred, started)
				started = time.Now()
				require.NoError(t, record())
				requireSimpleModeLastUsedScheduled(t, deferred, started)
				require.Equal(t, 2, logs.calls, "a deduplicated settlement must not write another usage log")
				require.Equal(t, 3, ledger.calls, "each usage attempt must apply billing only once")
				require.Equal(t, 1, ledger.applied, "retry must count each request once")
				cost := QuantizeUsageBillingAmount(logs.lastLog.ActualCost)
				require.Equal(t, cost, ledger.data.Usage5h)
				require.Equal(t, cost, ledger.data.Usage1d)
				require.Equal(t, cost, ledger.data.Usage7d)
				key.RateLimit5h = 0
				var want error
				switch window {
				case "5h":
					key.RateLimit5h, want = cost, ErrAPIKeyRateLimit5hExceeded
				case "1d":
					key.RateLimit1d, want = cost, ErrAPIKeyRateLimit1dExceeded
				case "7d":
					key.RateLimit7d, want = cost, ErrAPIKeyRateLimit7dExceeded
				}
				eligibility := &BillingCacheService{cfg: &config.Config{RunMode: config.RunModeSimple, SimpleModeKeyRateLimitEnabled: true}, apiKeyRateLimitLoader: ledger}
				require.ErrorIs(t, eligibility.CheckBillingEligibility(context.Background(), nil, key, nil, nil), want)
			})
		}
		t.Run(fmt.Sprintf("openai=%v/missing_repository", openAI), func(t *testing.T) {
			logs := &openAIRecordUsageLogRepoStub{inserted: true}
			record, deferred := simpleModeUsageRecorder(openAI, logs, nil, &APIKey{ID: 1, RateLimit5h: 10})
			for attempt := 1; attempt <= 2; attempt++ {
				started := time.Now()
				require.ErrorIs(t, record(), ErrBillingServiceUnavailable)
				requireSimpleModeLastUsedScheduled(t, deferred, started)
				require.Equal(t, attempt, logs.calls)
				require.Positive(t, logs.lastLog.ActualCost)
			}
		})
	}
}

func TestSimpleModeRecordUsageWindowConflictDoesNotScheduleLastUsed(t *testing.T) {
	for _, openAI := range []bool{false, true} {
		t.Run(fmt.Sprintf("openai=%v", openAI), func(t *testing.T) {
			logs := &openAIRecordUsageLogRepoStub{inserted: true}
			ledger := &simpleModeUsageLedger{err: ErrUsageBillingRequestConflict}
			record, deferred := simpleModeUsageRecorder(openAI, logs, ledger, &APIKey{ID: 1, RateLimit5h: 10})
			require.ErrorIs(t, record(), ErrUsageBillingRequestConflict)
			_, scheduled := deferred.lastUsedUpdates.Load(int64(3))
			require.False(t, scheduled, "conflicting usage must not create account activity")
			require.Zero(t, logs.calls)
			require.Zero(t, ledger.applied)

			ledger.err = nil
			started := time.Now()
			require.NoError(t, record())
			requireSimpleModeLastUsedScheduled(t, deferred, started)
			lastUsed, _ := deferred.lastUsedUpdates.Load(int64(3))

			ledger.err = ErrUsageBillingRequestConflict
			require.ErrorIs(t, record(), ErrUsageBillingRequestConflict)
			currentLastUsed, _ := deferred.lastUsedUpdates.Load(int64(3))
			require.Equal(t, lastUsed, currentLastUsed, "conflicting usage must not refresh account activity")
			require.Equal(t, 1, logs.calls)
			require.Equal(t, 3, ledger.calls)
			require.Equal(t, 1, ledger.applied)
		})
	}
}

func TestSimpleModeRecordUsageWindowOptIn(t *testing.T) {
	for _, openAI := range []bool{false, true} {
		for _, enabled := range []bool{false, true} {
			for _, stream := range []bool{false, true} {
				for _, subscriptionBilling := range []bool{false, true} {
					t.Run(fmt.Sprintf("openai=%v/enabled=%v/stream=%v/subscription=%v", openAI, enabled, stream, subscriptionBilling), func(t *testing.T) {
						logs := &openAIRecordUsageLogRepoStub{inserted: true}
						billing := &openAIRecordUsageBillingRepoStub{}
						users := &openAIRecordUsageUserRepoStub{}
						subs := &openAIRecordUsageSubRepoStub{}
						key := &APIKey{ID: 1, Quota: 100, RateLimit5h: 30, Group: &Group{RateMultiplier: 1}}
						user := &User{ID: 2, Balance: 0}
						account := &Account{ID: 3, Type: AccountTypeAPIKey, Extra: map[string]any{"quota_limit": 100.0}}
						var subscription *UserSubscription
						if subscriptionBilling {
							groupID := int64(4)
							key.GroupID = &groupID
							key.Group.ID = groupID
							key.Group.SubscriptionType = SubscriptionTypeSubscription
							subscription = &UserSubscription{ID: 5}
						}
						if openAI {
							svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(logs, billing, users, subs, nil)
							svc.cfg.RunMode = config.RunModeSimple
							svc.cfg.SimpleModeKeyRateLimitEnabled = enabled
							err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
								Result: &OpenAIForwardResult{RequestID: "simple-request", Model: "gpt-5.1", Usage: OpenAIUsage{InputTokens: 100, OutputTokens: 20}, Stream: stream},
								APIKey: key, User: user, Account: account, Subscription: subscription,
							})
							require.NoError(t, err)
						} else {
							svc := newGatewayRecordUsageServiceWithBillingRepoForTest(logs, billing, users, subs)
							svc.cfg.RunMode = config.RunModeSimple
							svc.cfg.SimpleModeKeyRateLimitEnabled = enabled
							err := svc.RecordUsage(context.Background(), &RecordUsageInput{
								Result: &ForwardResult{RequestID: "simple-request", Model: "claude-sonnet-4", Usage: ClaudeUsage{InputTokens: 100, OutputTokens: 20}, Stream: stream},
								APIKey: key, User: user, Account: account, Subscription: subscription,
							})
							require.NoError(t, err)
						}
						require.Equal(t, 1, logs.calls)
						require.Positive(t, logs.lastLog.ActualCost)
						require.Zero(t, users.deductCalls)
						require.Zero(t, subs.incrementCalls)
						if !enabled {
							require.Zero(t, billing.calls)
							return
						}
						require.Equal(t, 1, billing.calls)
						require.InDelta(t, logs.lastLog.ActualCost, billing.lastCmd.APIKeyRateLimitCost, 1e-12)
						require.Zero(t, billing.lastCmd.BalanceCost)
						require.Zero(t, billing.lastCmd.SubscriptionCost)
						require.Zero(t, billing.lastCmd.APIKeyQuotaCost)
						require.Zero(t, billing.lastCmd.AccountQuotaCost)
					})
				}
			}
		}
	}
}
