package service

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

type siwcEligibilitySchedulerRecorder struct {
	OpenAIAccountScheduler
	successes int
	failures  int
}

func (s *siwcEligibilitySchedulerRecorder) ReportResult(_ int64, success bool, _ *int) {
	if success {
		s.successes++
	} else {
		s.failures++
	}
}

func TestOpenAISiwcEligibilitySchedulingIsNeutralAcrossWrappersAndResults(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
	recorder := &siwcEligibilitySchedulerRecorder{}
	svc := &OpenAIGatewayService{cfg: passthroughLifecycleConfig(), openaiScheduler: recorder,
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: openAIWebBackendSettingRepoStub{}}}}
	account := siwcHTTPAccountFixture()
	failure := ParseOpenAISiwcError(502, []byte(`{"error":{"upstream_error":{"type":"subscription_sharing_user_not_eligible"}}}`), nil)
	for _, wrapped := range []error{failure, fmt.Errorf("wrapped: %w", failure), &UpstreamFailoverError{Cause: failure}} {
		for _, success := range []bool{false, true} {
			require.False(t, svc.ReportOpenAIAccountScheduleResult(account, "siwc-model", success, nil, wrapped))
		}
	}
	result := &OpenAIForwardResult{UpstreamErrorCause: failure}
	require.False(t, result.SucceededForScheduling(), "an unmetered rejection is still a failed request")
	svc.ReportOpenAIAccountScheduleResult(account, "siwc-model", result.SucceededForScheduling(), nil, result.UpstreamErrorCause)
	require.Zero(t, recorder.successes)
	require.Zero(t, recorder.failures)

	ordinary := ParseOpenAISiwcError(502, []byte(`{"error":{"code":"ordinary_failure","message":"ordinary diagnostic"}}`), nil)
	svc.ReportOpenAIAccountScheduleResult(account, "siwc-model", false, nil, ordinary)
	require.Equal(t, 1, recorder.failures, "a later request must retain ordinary failure health")
	other := &Account{ID: account.ID + 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	svc.ReportOpenAIAccountScheduleResult(other, "siwc-model", false, nil, failure)
	require.Equal(t, 2, recorder.failures, "SIWC classification must not affect other account protocols")
	fresh := &OpenAIForwardResult{}
	require.True(t, fresh.SucceededForScheduling())
	svc.ReportOpenAIAccountScheduleResult(account, "siwc-model", true, nil)
	require.Equal(t, 1, recorder.successes)
}

type siwcEligibility403Counter struct {
	count   int64
	resetID int64
}

func (c *siwcEligibility403Counter) IncrementOpenAI403Count(context.Context, int64, int) (int64, error) {
	c.count++
	return c.count, nil
}
func (c *siwcEligibility403Counter) ResetOpenAI403Count(_ context.Context, accountID int64) error {
	c.count = 0
	c.resetID = accountID
	return nil
}

func TestOpenAISiwcEligibilityUsageKeeps403CounterAndRequestPricing(t *testing.T) {
	for _, test := range []struct {
		name     string
		eligible bool
		measured bool
		failed   bool
	}{
		{"eligibility_without_usage", true, false, true},
		{"eligibility_with_usage", true, true, true},
		{"ordinary_zero_usage_success", false, false, false},
		{"ordinary_measured_failure", false, true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			logs := &openAIRecordUsageLogRepoStub{inserted: true}
			users := &openAIRecordUsageUserRepoStub{}
			svc := newOpenAIRecordUsageServiceForTest(logs, users, &openAIRecordUsageSubRepoStub{}, nil)
			svc.resolver = NewModelPricingResolver(nil, svc.billingService)
			counter := &siwcEligibility403Counter{count: 3}
			svc.rateLimitService = NewRateLimitService(nil, nil, nil, nil, nil)
			svc.rateLimitService.SetOpenAI403CounterCache(counter)
			result := &OpenAIForwardResult{Model: "gpt-5.1", UpstreamModel: "gpt-5.1", RequestID: "resp_" + test.name, UpstreamError: test.failed, BillableFailure: test.failed && test.measured}
			if test.eligible {
				result.UpstreamErrorCause = ParseOpenAISiwcError(403, []byte(`{"error":{"code":"subscription_sharing_user_not_eligible"}}`), nil)
			} else if test.failed {
				result.UpstreamErrorCause = ParseOpenAISiwcError(502, []byte(`{"error":{"code":"ordinary_failure"}}`), nil)
			}
			if test.measured {
				result.Usage = OpenAIUsage{InputTokens: 9, OutputTokens: 3}
			}
			price := 0.03
			group := &Group{ID: 195, RateMultiplier: 1, ModelPricing: []ChannelModelPricing{{Models: []string{"gpt-5.1"}, BillingMode: BillingModePerRequest, PerRequestPrice: &price}}}
			account := siwcHTTPAccountFixture()
			parent := siwcInferenceParent(account.ID)
			svc.accountRepo = &excelResourceAccountRepo{parent: parent, route: account}
			require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{Result: result, APIKey: &APIKey{ID: 101, GroupID: &group.ID, Group: group}, User: &User{ID: 201}, Account: account}))
			wantCount, wantResetID := int64(0), account.ID
			if test.eligible {
				wantCount, wantResetID = 3, 0
			}
			require.Equal(t, wantCount, counter.count)
			require.Equal(t, wantResetID, counter.resetID)
			wantCalls := 1
			if test.eligible && !test.measured {
				wantCalls = 0
			}
			require.Equal(t, wantCalls, logs.calls)
			require.Equal(t, wantCalls, users.deductCalls)
			billing := svc.usageBillingRepo.(*openAIRecordUsageBillingRepoStub)
			require.Equal(t, wantCalls, billing.calls)
			if wantCalls > 0 {
				require.Equal(t, parent.ID, logs.lastLog.AccountID)
				require.Equal(t, parent.ID, billing.lastCmd.AccountID)
				require.InDelta(t, price, billing.lastCmd.ActualCost, 1e-9)
			}
		})
	}
}
