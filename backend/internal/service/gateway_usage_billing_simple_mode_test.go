package service

import (
	"context"
	"strconv"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

// Simple mode returns from RecordUsage before the financial billing pipeline.
func TestSimpleModeRecordsUsageWithoutFinancialSideEffects(t *testing.T) {
	for _, subscription := range []bool{false, true} {
		for _, billingRepoPresent := range []bool{false, true} {
			t.Run("subscription="+strconv.FormatBool(subscription)+"/repository="+strconv.FormatBool(billingRepoPresent), func(t *testing.T) {
				usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
				userRepo := &openAIRecordUsageUserRepoStub{}
				subRepo := &openAIRecordUsageSubRepoStub{}
				svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
				svc.cfg.RunMode = config.RunModeSimple
				ledger := &openAIRecordUsageBillingRepoStub{}
				if billingRepoPresent {
					svc.usageBillingRepo = ledger
				}
				writes := make(chan cacheWriteTask, 8)
				svc.billingCacheService = &BillingCacheService{cacheWriteChan: writes}
				apiKey := &APIKey{ID: 13, Quota: 100, RateLimit5h: 10}
				input := &OpenAIRecordUsageInput{APIKey: apiKey, User: &User{ID: 7}, Account: &Account{ID: 9, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, Result: &OpenAIForwardResult{RequestID: "simple-req", Model: "gpt-5.1", Usage: OpenAIUsage{InputTokens: 1000, OutputTokens: 100}}}
				if subscription {
					groupID := int64(5)
					apiKey.GroupID = &groupID
					apiKey.Group = &Group{ID: groupID, SubscriptionType: SubscriptionTypeSubscription, RateMultiplier: 1}
					input.Subscription = &UserSubscription{ID: 17}
				}
				result, err := svc.RecordUsageWithResult(context.Background(), input)
				require.NoError(t, err)
				require.NotNil(t, result.UsageLog)
				require.Positive(t, result.UsageLog.TotalCost, "simple usage retains pricing for reporting")
				require.Nil(t, result.Billing)
				require.Equal(t, 1, usageRepo.calls)
				require.Zero(t, ledger.calls, "simple mode does not enter transactional billing")
				require.Zero(t, userRepo.deductCalls)
				require.Empty(t, writes, "simple mode does not enqueue financial cache changes")
				_, scheduled := svc.deferredService.lastUsedUpdates.Load(input.Account.ID)
				require.True(t, scheduled)
				if subscription {
					require.Equal(t, input.Subscription.ID, *result.UsageLog.SubscriptionID)
				}
			})
		}
	}
}
