package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type openAIRecordUsageLogRepoStub struct {
	UsageLogRepository

	inserted   bool
	err        error
	calls      int
	lastLog    *UsageLog
	lastCtxErr error
}

func (s *openAIRecordUsageLogRepoStub) Create(ctx context.Context, log *UsageLog) (bool, error) {
	s.calls++
	s.lastLog = log
	s.lastCtxErr = ctx.Err()
	return s.inserted, s.err
}

type openAIRecordUsageBillingRepoStub struct {
	UsageBillingRepository

	result           *UsageBillingApplyResult
	err              error
	calls            int
	lastCmd          *UsageBillingCommand
	lastCtxErr       error
	balanceRepo      UserRepository
	subscriptionRepo UserSubscriptionRepository
	accountRepo      func() AccountRepository
}

type openAIRecordUsageAccountRepoStub struct {
	AccountRepository
	account *Account
	calls   int
}

func (s *openAIRecordUsageAccountRepoStub) GetByID(_ context.Context, _ int64) (*Account, error) {
	s.calls++
	return s.account, nil
}

func (s *openAIRecordUsageBillingRepoStub) Apply(ctx context.Context, cmd *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	s.calls++
	s.lastCmd = cmd
	s.lastCtxErr = ctx.Err()
	if s.err != nil {
		return nil, s.err
	}
	result := &UsageBillingApplyResult{Applied: true}
	if s.result != nil {
		clone := *s.result
		result = &clone
	}
	if result.Applied && cmd.SelectFundingSource {
		if result.ActualCost == 0 {
			result.ActualCost = cmd.ActualCost
		}
		if result.NewBalance == nil && cmd.SubscriptionID != nil && cmd.SubscriptionCost > 0 && result.SubscriptionID == nil {
			result.BillingType = BillingTypeSubscription
			result.SubscriptionID = cmd.SubscriptionID
			groupID := cmd.ActualGroupID
			result.SubscriptionGroupID = &groupID
		}
	}
	if result.Applied {
		if cmd.SubscriptionCost > 0 && cmd.SubscriptionID != nil && s.subscriptionRepo != nil {
			if err := s.subscriptionRepo.IncrementUsage(ctx, *cmd.SubscriptionID, cmd.SubscriptionCost); err != nil {
				return nil, err
			}
		} else if cmd.BalanceCost > 0 && s.balanceRepo != nil {
			if err := s.balanceRepo.DeductBalance(ctx, cmd.UserID, cmd.BalanceCost); err != nil {
				return nil, err
			}
		}
		if cmd.AccountQuotaCost > 0 && s.accountRepo != nil && s.accountRepo() != nil {
			if err := s.accountRepo().IncrementQuotaUsed(ctx, cmd.AccountID, cmd.AccountQuotaCost); err != nil {
				return nil, err
			}
		}
	}
	return result, nil
}

type openAIRecordUsageDedupBillingRepoStub struct {
	UsageBillingRepository

	fingerprints map[string]string
	calls        int
	lastCmd      *UsageBillingCommand
	requestIDs   []string
}

func (s *openAIRecordUsageDedupBillingRepoStub) Apply(_ context.Context, cmd *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	s.calls++
	s.lastCmd = cmd
	cmd.Normalize()
	s.requestIDs = append(s.requestIDs, cmd.RequestID)
	if s.fingerprints == nil {
		s.fingerprints = make(map[string]string)
	}
	key := cmd.RequestID + "|" + strconv.FormatInt(cmd.APIKeyID, 10)
	if existing, ok := s.fingerprints[key]; ok {
		if existing != cmd.RequestFingerprint {
			return nil, ErrUsageBillingRequestConflict
		}
		return &UsageBillingApplyResult{Applied: false}, nil
	}
	s.fingerprints[key] = cmd.RequestFingerprint
	return &UsageBillingApplyResult{Applied: true, BillingType: cmd.BillingType, SubscriptionID: cmd.SubscriptionID, ActualCost: cmd.ActualCost}, nil
}

func setSIWCLedgerTestIdentity(parent *Account, email string) {
	parent.Credentials["access_token"] = "synthetic-ledger-owner-access-token-" + email
	RecordOpenAIAuthorizedIdentity(parent.Credentials, email)
}

func TestOpenAIUsageDirectExcelAndSIWCShareParentLedger(t *testing.T) {
	parent, excel, _ := excelResourceAccounts()
	setSIWCLedgerTestIdentity(parent, "ledger@example.com")
	parentRate, childRate := 1.7, 6.0
	parent.RateMultiplier, excel.RateMultiplier = &parentRate, &childRate
	identity, err := SIWCShadowParentIdentity(parent)
	require.NoError(t, err)
	siwc := &Account{
		ID: 91004, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		ParentAccountID: &parent.ID, UpstreamProtocol: UpstreamProtocolSIWC, RateMultiplier: &childRate,
		Credentials: map[string]any{"oauth_flow": "siwc", SIWCShadowParentIdentityCredentialKey: identity},
		Extra:       map[string]any{AccountExtraUpstreamRequestIDHeader: "X-Siwc-Request-Id"},
	}
	logs := &openAIRecordUsageLogRepoStub{inserted: true}
	ledger := &openAIRecordUsageDedupBillingRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(logs, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	svc.accountRepo = &excelResourceAccountRepo{parent: parent, route: excel}
	svc.usageBillingRepo = ledger
	svc.resolver = NewModelPricingResolver(nil, svc.billingService)
	group := &Group{ID: 15, RateMultiplier: 1.4}
	key := &APIKey{ID: 13, GroupID: &group.ID, Group: group}
	user := &User{ID: 11}
	pricingAt := time.Now()

	var totalTokens int
	var totalCost, paidCost float64
	for i, account := range []*Account{parent, excel, siwc} {
		input := &OpenAIRecordUsageInput{
			Account: account, APIKey: key, User: user, PricingAt: pricingAt,
			RequestPayloadHash: fmt.Sprintf("payload-%d", i),
			Result: &OpenAIForwardResult{
				RequestID: fmt.Sprintf("request-%d", i), Model: "gpt-5.6-sol", UpstreamModel: "gpt-5.6-sol",
				Usage:           OpenAIUsage{InputTokens: 100, OutputTokens: 20, CacheReadInputTokens: 30},
				UpstreamHeaders: http.Header{"X-Siwc-Request-Id": {"siwc-trace"}},
			},
		}
		if account == excel {
			input.Result.UpstreamEndpoint = excelResponsesEndpoint
			input.Result.ResponsesFinalUsageCaptured = true
		}
		result, err := svc.RecordUsageWithResult(context.Background(), input)
		require.NoError(t, err)
		require.True(t, result.Billing.Applied)
		log := result.UsageLog
		require.Same(t, logs.lastLog, log)
		require.Equal(t, parent.ID, log.AccountID)
		require.Equal(t, parent.ID, ledger.lastCmd.AccountID)
		require.Equal(t, parentRate, *log.AccountRateMultiplier)
		require.Equal(t, group.RateMultiplier, log.RateMultiplier)
		require.Equal(t, 70, log.InputTokens)
		require.Equal(t, 20, log.OutputTokens)
		require.Equal(t, 30, log.CacheReadTokens)
		require.Positive(t, log.TotalCost)
		require.InDelta(t, log.TotalCost*group.RateMultiplier, log.ActualCost, 1e-8)
		require.InDelta(t, log.ActualCost, ledger.lastCmd.ActualCost, 1e-8)
		if account == siwc {
			require.NotNil(t, log.UpstreamRequestID)
			require.Equal(t, "siwc-trace", *log.UpstreamRequestID)
		}
		totalTokens += log.TotalTokens()
		totalCost += log.TotalCost
		paidCost += log.ActualCost

		replay, err := svc.RecordUsageWithResult(context.Background(), input)
		require.NoError(t, err)
		require.False(t, replay.Billing.Applied)
		require.Nil(t, replay.UsageLog)
	}
	require.Equal(t, 3, logs.calls)
	require.Len(t, ledger.fingerprints, 3)
	require.Equal(t, 360, totalTokens)
	require.InDelta(t, totalCost*group.RateMultiplier, paidCost, 3e-8)

	// An execution snapshot may arrive at settlement after the parent reauthorizes.
	setSIWCLedgerTestIdentity(parent, "replacement@example.com")
	_, err = svc.RecordUsageWithResult(context.Background(), &OpenAIRecordUsageInput{
		Account: siwc, APIKey: key, User: user,
		Result: &OpenAIForwardResult{RequestID: "after-rebind", Model: "gpt-5.6-sol", Usage: OpenAIUsage{InputTokens: 100}},
	})
	require.ErrorContains(t, err, "changed identity")
	require.Equal(t, 3, logs.calls)
	require.Equal(t, 6, ledger.calls)
}

func TestOpenAISiwcUsageSettlesAgainstParentSnapshotAfterExecution(t *testing.T) {
	for _, tc := range []struct {
		name        string
		change      func(*excelResourceAccountRepo)
		wantFailure bool
	}{
		{name: "parent lookup unavailable", change: func(repo *excelResourceAccountRepo) { repo.err = errors.New("temporary lookup failure") }, wantFailure: true},
		{name: "parent reauthorized", change: func(repo *excelResourceAccountRepo) {
			setSIWCLedgerTestIdentity(repo.parent, "replacement@example.com")
			*repo.parent.RateMultiplier = 20
		}},
		{name: "parent soft deleted", change: func(repo *excelResourceAccountRepo) { repo.parent = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, _, _ := excelResourceAccounts()
			setSIWCLedgerTestIdentity(parent, "original@example.com")
			const parentRate = 1.45
			rate := float64(parentRate)
			parent.RateMultiplier = &rate
			identity, err := SIWCShadowParentIdentity(parent)
			require.NoError(t, err)
			route := &Account{
				ID: parent.ID + 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
				ParentAccountID: &parent.ID, UpstreamProtocol: UpstreamProtocolSIWC,
				Credentials: map[string]any{"oauth_flow": "siwc", SIWCShadowParentIdentityCredentialKey: identity},
			}
			accountRepo := &excelResourceAccountRepo{parent: parent, route: route}
			users := &openAIRecordUsageUserRepoStub{}
			logs := &openAIRecordUsageLogRepoStub{inserted: true}
			svc := newOpenAIRecordUsageServiceForTest(logs, users, &openAIRecordUsageSubRepoStub{}, nil)
			svc.accountRepo = accountRepo
			result := &OpenAIForwardResult{
				RequestID: "siwc-executed-usage", Model: "gpt-5.6-sol", UpstreamModel: "gpt-5.6-sol",
				Usage: OpenAIUsage{InputTokens: 100, OutputTokens: 20}, UpstreamError: tc.wantFailure,
				BillableFailure: tc.wantFailure, siwcUsageLedger: newOpenAISiwcUsageLedger(route, parent),
			}
			tc.change(accountRepo)

			recorded, err := svc.RecordUsageWithResult(context.Background(), &OpenAIRecordUsageInput{
				Account: route, APIKey: &APIKey{ID: 27}, User: &User{ID: 19}, Result: result,
			})
			require.NoError(t, err)
			require.True(t, recorded.Billing.Applied)
			require.Equal(t, parent.ID, recorded.UsageLog.AccountID)
			require.Equal(t, parentRate, *recorded.UsageLog.AccountRateMultiplier)
			require.Equal(t, 120, recorded.UsageLog.TotalTokens())
			require.Positive(t, recorded.UsageLog.ActualCost)
			require.Equal(t, 1, users.deductCalls)
			require.InDelta(t, recorded.UsageLog.ActualCost, users.lastAmount, 1e-8)
			require.Equal(t, 1, logs.calls)
			require.Empty(t, accountRepo.reads)
		})
	}
}

func TestOpenAIGatewayServiceRecordUsage_RejectsNilInput(t *testing.T) {
	svc := &OpenAIGatewayService{}
	require.Error(t, svc.RecordUsage(context.Background(), nil))
	require.Error(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{}))
}

func TestRecordCyberPolicyUsageLog_BillsRealUpstreamTokens(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	usage := OpenAIUsage{InputTokens: 1200, OutputTokens: 300}

	// 流式 cyber：上游 response.failed 报告了真实 token，须按真实 token 计费并扣费，
	// 与 WS cyber / 正常请求口径一致（不再是 tokens=0 免费行）。
	svc.RecordCyberPolicyUsageLog(context.Background(), CyberPolicyUsageInput{
		APIKey:       &APIKey{ID: 2, User: &User{ID: 1}},
		Account:      &Account{ID: 3},
		RequestID:    "rid-cyber-stream",
		Model:        "gpt-5.1",
		Stream:       true,
		InputTokens:  1200,
		OutputTokens: 300,
	})

	require.Equal(t, 1, usageRepo.calls)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "gpt-5.1", usageRepo.lastLog.Model)
	require.Equal(t, 1200, usageRepo.lastLog.InputTokens)
	require.Equal(t, 300, usageRepo.lastLog.OutputTokens)
	require.Equal(t, RequestTypeCyberBlocked, usageRepo.lastLog.RequestType, "cyber 行须标 request_type=cyber")
	require.True(t, usageRepo.lastLog.Stream, "cyber 不覆盖真实 stream 字段")

	expected := expectedOpenAICost(t, svc, "gpt-5.1", usage, 1.1)
	require.Greater(t, usageRepo.lastLog.ActualCost, 0.0, "流式 cyber 有真实 token，须计费")
	require.InDelta(t, expected.ActualCost, usageRepo.lastLog.ActualCost, 1e-12)
	require.Equal(t, 1, userRepo.deductCalls, "按真实 token 扣费，与 WS/正常请求一致")
	require.InDelta(t, expected.ActualCost, userRepo.lastAmount, 1e-12)
}

func TestRecordCyberPolicyUsageLog_NonStreamZeroTokensZeroCost(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

	// 非流式直接拒：上游未报 token，mark token 为 0 → cost 自然为 0，仍写一条 cyber 行（可见）。
	svc.RecordCyberPolicyUsageLog(context.Background(), CyberPolicyUsageInput{
		APIKey:    &APIKey{ID: 2, User: &User{ID: 1}},
		Account:   &Account{ID: 3},
		RequestID: "rid-cyber-400",
		Model:     "gpt-5.1",
		Stream:    false,
	})

	require.Equal(t, 1, usageRepo.calls)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, 0, usageRepo.lastLog.InputTokens)
	require.Equal(t, 0, usageRepo.lastLog.OutputTokens)
	require.Zero(t, usageRepo.lastLog.TotalCost)
	require.Equal(t, RequestTypeCyberBlocked, usageRepo.lastLog.RequestType)
}

func TestRecordCyberPolicyUsageLog_SkipsWhenIncomplete(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	acct := &Account{ID: 3}
	svc.RecordCyberPolicyUsageLog(context.Background(), CyberPolicyUsageInput{Account: acct, Model: "gpt-5"})                              // APIKey nil
	svc.RecordCyberPolicyUsageLog(context.Background(), CyberPolicyUsageInput{APIKey: &APIKey{ID: 2}, Account: acct, Model: "gpt-5"})      // User nil
	svc.RecordCyberPolicyUsageLog(context.Background(), CyberPolicyUsageInput{APIKey: &APIKey{ID: 2, User: &User{ID: 1}}, Model: "gpt-5"}) // Account nil
	svc.RecordCyberPolicyUsageLog(context.Background(), CyberPolicyUsageInput{APIKey: &APIKey{ID: 2, User: &User{ID: 1}}, Account: acct})  // Model 空
	require.Equal(t, 0, usageRepo.calls, "APIKey/User/Account 缺失或 Model 空时跳过，不记不扣费")
}

func TestGatewayServiceRecordUsage_KiroMissingCreditCostDoesNotFallbackToTokenBilling(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newKiroClaudeRecordUsageServiceForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
	apiKey := &APIKey{ID: 7, UserID: 9}
	user := &User{ID: 9}
	account := &Account{ID: 42, Platform: PlatformKiro}
	result := &ForwardResult{
		Model: "claude-sonnet-4-6",
		Usage: ClaudeUsage{InputTokens: 1000, OutputTokens: 500},
	}

	err := svc.RecordUsage(context.Background(), &RecordUsageInput{
		Result:  result,
		APIKey:  apiKey,
		User:    user,
		Account: account,
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeCredit), *usageRepo.lastLog.BillingMode)
	require.Zero(t, usageRepo.lastLog.TotalCost)
	require.Zero(t, usageRepo.lastLog.ActualCost)
}

func TestGatewayServiceRecordUsage_PersistsKiroContextUsagePercentage(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newKiroClaudeRecordUsageServiceForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
	apiKey := &APIKey{ID: 7, UserID: 9}
	user := &User{ID: 9}
	account := &Account{ID: 42, Platform: PlatformKiro}
	pct := 37.5

	err := svc.RecordUsage(context.Background(), &RecordUsageInput{
		Result: &ForwardResult{
			Model:                  "claude-sonnet-4-6",
			Usage:                  ClaudeUsage{InputTokens: 375000, OutputTokens: 500},
			ContextUsagePercentage: &pct,
		},
		APIKey:  apiKey,
		User:    user,
		Account: account,
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.ContextUsagePercentage)
	require.InDelta(t, pct, *usageRepo.lastLog.ContextUsagePercentage, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_KiroMissingCreditCostDoesNotFallbackToTokenBilling(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	account := &Account{ID: 42, Platform: PlatformKiro}
	apiKey := &APIKey{ID: 7, UserID: 9}
	user := &User{ID: 9}
	result := &OpenAIForwardResult{
		Model: "gpt-5.4",
		Usage: OpenAIUsage{InputTokens: 1000, OutputTokens: 500},
	}

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result:  result,
		APIKey:  apiKey,
		User:    user,
		Account: account,
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeCredit), *usageRepo.lastLog.BillingMode)
	require.Zero(t, usageRepo.lastLog.TotalCost)
	require.Zero(t, usageRepo.lastLog.ActualCost)
}

func TestOpenAIGatewayServiceRecordUsage_PersistsKiroContextUsagePercentage(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	account := &Account{ID: 42, Platform: PlatformKiro}
	apiKey := &APIKey{ID: 7, UserID: 9}
	user := &User{ID: 9}
	pct := 37.5

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			Model:                  "gpt-5.4",
			Usage:                  OpenAIUsage{InputTokens: 375000, OutputTokens: 500},
			ContextUsagePercentage: &pct,
		},
		APIKey:  apiKey,
		User:    user,
		Account: account,
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.ContextUsagePercentage)
	require.InDelta(t, pct, *usageRepo.lastLog.ContextUsagePercentage, 1e-12)
}

func TestGatewayServiceRecordUsage_CompositeKiroPersistsCreditUsageAndModels(t *testing.T) {
	groupID := int64(505)
	creditCost := 8.0
	channelRate := 0.25
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newKiroClaudeRecordUsageServiceForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
	svc.resolver = newCompositeKiroChannelPricingResolverForTest(t, groupID, "claude-sonnet-4.6", channelRate)
	apiKey := &APIKey{ID: 7, UserID: 9, GroupID: i64p(groupID), Group: &Group{ID: groupID, Platform: PlatformComposite, RateMultiplier: 1.1}}
	user := &User{ID: 9}
	account := &Account{ID: 42, Platform: PlatformKiro}
	ctx := WithCompositeRouteDecision(context.Background(), CompositeRouteDecision{
		Matched:        true,
		PublicModel:    "router/kiro-sonnet",
		TargetPlatform: PlatformKiro,
		UpstreamModel:  "claude-sonnet-4.6",
	})

	err := svc.RecordUsage(ctx, &RecordUsageInput{
		Result: &ForwardResult{
			Model:      "router/kiro-sonnet",
			CreditCost: &creditCost,
			Usage:      ClaudeUsage{InputTokens: 1_000_000, OutputTokens: 500_000},
			UpstreamUsage: &UpstreamUsageMetric{
				Quantity: creditCost,
				Unit:     "kiro_credit",
				Source:   "metering_event",
			},
		},
		APIKey:        apiKey,
		User:          user,
		Account:       account,
		QuotaPlatform: PlatformKiro,
		ChannelUsageFields: ChannelUsageFields{
			OriginalModel:      "router/kiro-sonnet",
			ChannelMappedModel: "claude-sonnet-4.6",
			BillingModelSource: BillingModelSourceUpstream,
		},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "router/kiro-sonnet", usageRepo.lastLog.RequestedModel)
	require.NotNil(t, usageRepo.lastLog.UpstreamModel)
	require.Equal(t, "claude-sonnet-4.6", *usageRepo.lastLog.UpstreamModel)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeCredit), *usageRepo.lastLog.BillingMode)
	require.InDelta(t, 2.0, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 2.2, usageRepo.lastLog.ActualCost, 1e-12)
	require.NotNil(t, usageRepo.lastLog.UpstreamUsageQuantity)
	require.InDelta(t, creditCost, *usageRepo.lastLog.UpstreamUsageQuantity, 1e-12)
	require.NotNil(t, usageRepo.lastLog.UpstreamUsageUSDPerUnit)
	require.InDelta(t, channelRate, *usageRepo.lastLog.UpstreamUsageUSDPerUnit, 1e-12)
	require.NotNil(t, usageRepo.lastLog.UpstreamUsageUnit)
	require.Equal(t, "kiro_credit", *usageRepo.lastLog.UpstreamUsageUnit)
	require.NotNil(t, usageRepo.lastLog.UpstreamUsageSource)
	require.Equal(t, "metering_event", *usageRepo.lastLog.UpstreamUsageSource)
}

func TestOpenAIGatewayServiceRecordUsage_CompositeKiroBackfillsUpstreamModelAndUsesCreditPricing(t *testing.T) {
	groupID := int64(506)
	creditCost := 4.0
	channelRate := 0.5
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	svc.resolver = newCompositeKiroChannelPricingResolverForTest(t, groupID, "claude-sonnet-4.6", channelRate)
	ctx := WithCompositeRouteDecision(context.Background(), CompositeRouteDecision{
		Matched:        true,
		PublicModel:    "router/kiro-chat",
		TargetPlatform: PlatformKiro,
		UpstreamModel:  "claude-sonnet-4.6",
	})

	err := svc.RecordUsage(ctx, &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			Model:      "router/kiro-chat",
			CreditCost: &creditCost,
			Usage:      OpenAIUsage{InputTokens: 1_000_000, OutputTokens: 500_000},
			UpstreamUsage: &UpstreamUsageMetric{
				Quantity: creditCost,
				Unit:     "kiro_credit",
				Source:   "metering_event",
			},
		},
		APIKey: &APIKey{
			ID:      7,
			UserID:  9,
			GroupID: i64p(groupID),
			Group:   &Group{ID: groupID, Platform: PlatformComposite, RateMultiplier: 1.0},
		},
		User:          &User{ID: 9},
		Account:       &Account{ID: 42, Platform: PlatformKiro},
		QuotaPlatform: PlatformKiro,
		ChannelUsageFields: ChannelUsageFields{
			OriginalModel:      "router/kiro-chat",
			ChannelMappedModel: "claude-sonnet-4.6",
			BillingModelSource: BillingModelSourceUpstream,
		},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "router/kiro-chat", usageRepo.lastLog.RequestedModel)
	require.NotNil(t, usageRepo.lastLog.UpstreamModel)
	require.Equal(t, "claude-sonnet-4.6", *usageRepo.lastLog.UpstreamModel)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeCredit), *usageRepo.lastLog.BillingMode)
	require.InDelta(t, 2.0, usageRepo.lastLog.TotalCost, 1e-12)
	require.NotNil(t, usageRepo.lastLog.UpstreamUsageUSDPerUnit)
	require.InDelta(t, channelRate, *usageRepo.lastLog.UpstreamUsageUSDPerUnit, 1e-12)
}

func TestGatewayServiceCalculateRecordUsageCost_KiroCreditChannelPricingOverridesDefaultRate(t *testing.T) {
	groupID := int64(501)
	creditCost := 8.0
	channelRate := 0.25
	billingService := NewBillingService(&config.Config{}, nil)
	svc := &GatewayService{
		billingService: billingService,
		resolver: newChannelPricingResolverForTest(t, groupID, PlatformKiro, "claude-sonnet-4.6", ChannelModelPricing{
			Platform:        PlatformKiro,
			BillingMode:     BillingModeCredit,
			PerRequestPrice: &channelRate,
		}),
	}

	cost := svc.calculateRecordUsageCost(
		context.Background(),
		&ForwardResult{Model: "claude-sonnet-4.6", CreditCost: &creditCost},
		&APIKey{GroupID: i64p(groupID), Group: &Group{ID: groupID, Platform: PlatformKiro}},
		&Account{ID: 42, Platform: PlatformKiro},
		"claude-sonnet-4.6",
		1.5,
		1.0,
		time.Time{},
	)

	require.NotNil(t, cost)
	require.Equal(t, string(BillingModeCredit), cost.BillingMode)
	require.InDelta(t, 2.0, cost.TotalCost, 1e-12)
	require.InDelta(t, 3.0, cost.ActualCost, 1e-12)
}

func TestGatewayServiceCalculateRecordUsageCost_KiroTokenChannelPricingDoesNotOverrideCreditRate(t *testing.T) {
	groupID := int64(502)
	creditCost := 8.0
	inputPrice := 99.0
	billingService := NewBillingService(&config.Config{}, nil)
	svc := &GatewayService{
		billingService: billingService,
		resolver: newChannelPricingResolverForTest(t, groupID, PlatformKiro, "claude-sonnet-4.6", ChannelModelPricing{
			Platform:    PlatformKiro,
			BillingMode: BillingModeToken,
			InputPrice:  &inputPrice,
		}),
	}

	cost := svc.calculateRecordUsageCost(
		context.Background(),
		&ForwardResult{Model: "claude-sonnet-4.6", CreditCost: &creditCost},
		&APIKey{GroupID: i64p(groupID), Group: &Group{ID: groupID, Platform: PlatformKiro}},
		&Account{ID: 42, Platform: PlatformKiro},
		"claude-sonnet-4.6",
		1.5,
		1.0,
		time.Time{},
	)

	require.NotNil(t, cost)
	require.Equal(t, string(BillingModeCredit), cost.BillingMode)
	require.InDelta(t, creditCost*defaultKiroCreditUSDRate, cost.TotalCost, 1e-12)
	require.InDelta(t, creditCost*defaultKiroCreditUSDRate*1.5, cost.ActualCost, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_KiroTokenChannelPricingDoesNotOverrideCreditRate(t *testing.T) {
	groupID := int64(504)
	creditCost := 8.0
	inputPrice := 99.0
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	svc.resolver = newChannelPricingResolverForTest(t, groupID, PlatformKiro, "claude-sonnet-4.6", ChannelModelPricing{
		Platform:    PlatformKiro,
		BillingMode: BillingModeToken,
		InputPrice:  &inputPrice,
	})
	account := &Account{ID: 42, Platform: PlatformKiro}
	apiKey := &APIKey{ID: 7, UserID: 9, GroupID: i64p(groupID), Group: &Group{ID: groupID, Platform: PlatformKiro, RateMultiplier: 1.1}}
	user := &User{ID: 9}

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			Model:      "claude-sonnet-4.6",
			CreditCost: &creditCost,
			Usage:      OpenAIUsage{InputTokens: 1000, OutputTokens: 500},
		},
		APIKey:  apiKey,
		User:    user,
		Account: account,
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeCredit), *usageRepo.lastLog.BillingMode)
	require.InDelta(t, creditCost*defaultKiroCreditUSDRate, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, creditCost*defaultKiroCreditUSDRate*1.1, usageRepo.lastLog.ActualCost, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_KiroCreditChannelPricingOverridesDefaultRate(t *testing.T) {
	groupID := int64(503)
	creditCost := 8.0
	channelRate := 0.25
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	svc.resolver = newChannelPricingResolverForTest(t, groupID, PlatformKiro, "claude-sonnet-4.6", ChannelModelPricing{
		Platform:        PlatformKiro,
		BillingMode:     BillingModeCredit,
		PerRequestPrice: &channelRate,
	})
	account := &Account{ID: 42, Platform: PlatformKiro}
	apiKey := &APIKey{ID: 7, UserID: 9, GroupID: i64p(groupID), Group: &Group{ID: groupID, Platform: PlatformKiro, RateMultiplier: 1.1}}
	user := &User{ID: 9}

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			Model:      "claude-sonnet-4.6",
			CreditCost: &creditCost,
			Usage:      OpenAIUsage{InputTokens: 1000, OutputTokens: 500},
		},
		APIKey:  apiKey,
		User:    user,
		Account: account,
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeCredit), *usageRepo.lastLog.BillingMode)
	require.InDelta(t, 2.0, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 2.2, usageRepo.lastLog.ActualCost, 1e-12)
}

type openAIRecordUsageUserRepoStub struct {
	UserRepository

	deductCalls      int
	deductErr        error
	lastAmount       float64
	lastCtxErr       error
	balanceRepo      UserRepository
	subscriptionRepo UserSubscriptionRepository
	accountRepo      func() AccountRepository
}

func (s *openAIRecordUsageUserRepoStub) DeductBalance(ctx context.Context, id int64, amount float64) error {
	s.deductCalls++
	s.lastAmount = amount
	s.lastCtxErr = ctx.Err()
	return s.deductErr
}

func (s *openAIRecordUsageUserRepoStub) AdjustBalance(ctx context.Context, id int64, delta float64) (BalanceChange, error) {
	panic("unexpected AdjustBalance call")
}

func (s *openAIRecordUsageUserRepoStub) SetBalance(ctx context.Context, id int64, value float64) (BalanceChange, error) {
	panic("unexpected SetBalance call")
}

type openAIRecordUsageSubRepoStub struct {
	UserSubscriptionRepository

	incrementCalls int
	incrementErr   error
	lastCtxErr     error
}

func (s *openAIRecordUsageSubRepoStub) IncrementUsage(ctx context.Context, id int64, costUSD float64) error {
	s.incrementCalls++
	s.lastCtxErr = ctx.Err()
	return s.incrementErr
}

type openAIRecordUsageAPIKeyQuotaStub struct {
	quotaCalls          int
	rateLimitCalls      int
	err                 error
	lastAmount          float64
	lastQuotaCtxErr     error
	lastRateLimitCtxErr error
}

func (s *openAIRecordUsageAPIKeyQuotaStub) UpdateQuotaUsed(ctx context.Context, apiKeyID int64, cost float64) error {
	s.quotaCalls++
	s.lastAmount = cost
	s.lastQuotaCtxErr = ctx.Err()
	return s.err
}

func (s *openAIRecordUsageAPIKeyQuotaStub) UpdateRateLimitUsage(ctx context.Context, apiKeyID int64, cost float64) error {
	s.rateLimitCalls++
	s.lastAmount = cost
	s.lastRateLimitCtxErr = ctx.Err()
	return s.err
}

type openAIUserGroupRateRepoStub struct {
	UserGroupRateRepository

	rate  *float64
	err   error
	calls int
}

func (s *openAIUserGroupRateRepoStub) GetByUserAndGroup(ctx context.Context, userID, groupID int64) (*float64, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.rate, nil
}

func i64p(v int64) *int64 {
	return &v
}

func newKiroClaudeRecordUsageServiceForTest(usageRepo UsageLogRepository, billingRepo UsageBillingRepository, userRepo UserRepository, subRepo UserSubscriptionRepository) *GatewayService {
	cfg := &config.Config{}
	cfg.Default.RateMultiplier = 1.1
	svc := NewGatewayService(
		nil,
		nil,
		usageRepo,
		billingRepo,
		userRepo,
		subRepo,
		nil,
		nil,
		cfg,
		nil,
		nil,
		NewBillingService(cfg, nil),
		nil,
		&BillingCacheService{},
		nil,
		nil,
		&DeferredService{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)
	if svc.usageBillingRepo == nil {
		svc.usageBillingRepo = &openAIRecordUsageBillingRepoStub{balanceRepo: userRepo, subscriptionRepo: subRepo, accountRepo: func() AccountRepository { return svc.accountRepo }}
	}
	return svc
}

func newOpenAIRecordUsageServiceForTest(usageRepo UsageLogRepository, userRepo UserRepository, subRepo UserSubscriptionRepository, rateRepo UserGroupRateRepository) *OpenAIGatewayService {
	cfg := &config.Config{}
	cfg.Default.RateMultiplier = 1.1
	svc := NewOpenAIGatewayService(
		nil,
		usageRepo,
		nil,
		userRepo,
		subRepo,
		rateRepo,
		nil,
		cfg,
		nil,
		nil,
		NewBillingService(cfg, nil),
		nil,
		&BillingCacheService{},
		nil,
		&DeferredService{},
		nil,
		nil,
		nil,
		nil,
	)
	svc.usageBillingRepo = &openAIRecordUsageBillingRepoStub{balanceRepo: userRepo, subscriptionRepo: subRepo, accountRepo: func() AccountRepository { return svc.accountRepo }}
	svc.userGroupRateResolver = newUserGroupRateResolver(
		rateRepo,
		nil,
		resolveUserGroupRateCacheTTL(cfg),
		nil,
		"service.openai_gateway.test",
	)
	return svc
}

func openAIRecordUsageAPIKeyWithGroup(svc *OpenAIGatewayService, id int64, groupLongContext bool) *APIKey {
	svc.resolver = NewModelPricingResolver(nil, svc.billingService)
	return &APIKey{
		ID: id,
		Group: &Group{
			ID:                        1,
			LongContextPricingEnabled: groupLongContext,
		},
	}
}

func newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo UsageLogRepository, billingRepo UsageBillingRepository, userRepo UserRepository, subRepo UserSubscriptionRepository, rateRepo UserGroupRateRepository) *OpenAIGatewayService {
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, rateRepo)
	svc.usageBillingRepo = billingRepo
	return svc
}

func expectedOpenAICost(t *testing.T, svc *OpenAIGatewayService, model string, usage OpenAIUsage, multiplier float64) *CostBreakdown {
	t.Helper()

	cost, err := svc.billingService.CalculateCost(model, UsageTokens{
		InputTokens:         max(usage.InputTokens-usage.CacheReadInputTokens-usage.CacheCreationInputTokens, 0),
		OutputTokens:        usage.OutputTokens,
		CacheCreationTokens: usage.CacheCreationInputTokens,
		CacheReadTokens:     usage.CacheReadInputTokens,
	}, multiplier)
	require.NoError(t, err)
	return cost
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func TestOpenAIGatewayServiceRecordUsage_PersistsFirstByteMs(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	firstByteMs := 42

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:   "resp_first_byte",
			Usage:       OpenAIUsage{},
			Model:       "gpt-5.1",
			Duration:    time.Second,
			FirstByteMs: &firstByteMs,
		},
		APIKey:  &APIKey{ID: 1000, Quota: 100, Group: &Group{RateMultiplier: 1}},
		User:    &User{ID: 2000},
		Account: &Account{ID: 3000, Type: AccountTypeAPIKey},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.FirstByteMs)
	require.Equal(t, firstByteMs, *usageRepo.lastLog.FirstByteMs)
}

func TestOpenAIGatewayServiceRecordUsage_ZeroUsageStillWritesUsageLog(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	quotaSvc := &openAIRecordUsageAPIKeyQuotaStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_zero_usage",
			Usage:     OpenAIUsage{},
			Model:     "gpt-5.1",
			Duration:  time.Second,
		},
		APIKey:        &APIKey{ID: 1000, Quota: 100, Group: &Group{RateMultiplier: 1}},
		User:          &User{ID: 2000},
		Account:       &Account{ID: 3000, Type: AccountTypeAPIKey},
		APIKeyService: quotaSvc,
	})

	require.NoError(t, err)
	require.Equal(t, 1, billingRepo.calls)
	require.Equal(t, 1, usageRepo.calls)
	require.Equal(t, 0, userRepo.deductCalls)
	require.Equal(t, 0, subRepo.incrementCalls)
	require.Equal(t, 0, quotaSvc.quotaCalls)
	require.Equal(t, 0, quotaSvc.rateLimitCalls)

	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "resp_zero_usage", usageRepo.lastLog.RequestID)
	require.Zero(t, usageRepo.lastLog.InputTokens)
	require.Zero(t, usageRepo.lastLog.OutputTokens)
	require.Zero(t, usageRepo.lastLog.CacheCreationTokens)
	require.Zero(t, usageRepo.lastLog.CacheReadTokens)
	require.Zero(t, usageRepo.lastLog.ImageOutputTokens)
	require.Zero(t, usageRepo.lastLog.ImageCount)
	require.Zero(t, usageRepo.lastLog.InputCost)
	require.Zero(t, usageRepo.lastLog.OutputCost)
	require.Zero(t, usageRepo.lastLog.TotalCost)
	require.Zero(t, usageRepo.lastLog.ActualCost)

	require.NotNil(t, billingRepo.lastCmd)
	require.Zero(t, billingRepo.lastCmd.BalanceCost)
	require.Zero(t, billingRepo.lastCmd.SubscriptionCost)
	require.Zero(t, billingRepo.lastCmd.APIKeyQuotaCost)
	require.Zero(t, billingRepo.lastCmd.APIKeyRateLimitCost)
	require.Zero(t, billingRepo.lastCmd.AccountQuotaCost)
}

func TestOpenAIGatewayServiceRecordUsage_MissingPricingRecordsZeroCostUsageLog(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	quotaSvc := &openAIRecordUsageAPIKeyQuotaStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_missing_pricing",
			Usage: OpenAIUsage{
				InputTokens:  1200,
				OutputTokens: 300,
			},
			Model:    "pricing-missing-test-model",
			Duration: time.Second,
		},
		APIKey:        &APIKey{ID: 1002, Quota: 100, Group: &Group{RateMultiplier: 1}},
		User:          &User{ID: 2002},
		Account:       &Account{ID: 3002, Type: AccountTypeAPIKey},
		APIKeyService: quotaSvc,
	})

	require.NoError(t, err)
	require.Equal(t, 1, billingRepo.calls)
	require.Equal(t, 1, usageRepo.calls)
	require.Equal(t, 0, userRepo.deductCalls)
	require.Equal(t, 0, subRepo.incrementCalls)
	require.Equal(t, 0, quotaSvc.quotaCalls)
	require.Equal(t, 0, quotaSvc.rateLimitCalls)

	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "resp_missing_pricing", usageRepo.lastLog.RequestID)
	require.Equal(t, "pricing-missing-test-model", usageRepo.lastLog.Model)
	require.Equal(t, "pricing-missing-test-model", usageRepo.lastLog.RequestedModel)
	require.Equal(t, 1200, usageRepo.lastLog.InputTokens)
	require.Equal(t, 300, usageRepo.lastLog.OutputTokens)
	require.Zero(t, usageRepo.lastLog.TotalCost)
	require.Zero(t, usageRepo.lastLog.ActualCost)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeToken), *usageRepo.lastLog.BillingMode)

	require.NotNil(t, billingRepo.lastCmd)
	require.Zero(t, billingRepo.lastCmd.BalanceCost)
	require.Zero(t, billingRepo.lastCmd.SubscriptionCost)
	require.Zero(t, billingRepo.lastCmd.APIKeyQuotaCost)
	require.Zero(t, billingRepo.lastCmd.APIKeyRateLimitCost)
	require.Zero(t, billingRepo.lastCmd.AccountQuotaCost)
}

func TestOpenAIGatewayServiceRecordUsage_PersistsTokenBreakdownAfterCache(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_token_breakdown",
			Model:     "gpt-5.5",
			Usage: OpenAIUsage{
				InputTokens:          2530,
				CacheReadInputTokens: 2500,
				OutputTokens:         2199,
				ImageOutputTokens:    2058,
				TextOutputTokens:     141,
			},
		},
		APIKey:  &APIKey{ID: 7, UserID: 42, Group: &Group{ID: 1, Name: "test"}},
		User:    &User{ID: 42},
		Account: &Account{ID: 99, Platform: PlatformOpenAI},
		ChannelUsageFields: ChannelUsageFields{
			OriginalModel:      "gpt-5.5",
			ChannelMappedModel: "gpt-5.5",
		},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, 30, usageRepo.lastLog.InputTokens)
	require.Equal(t, 2500, usageRepo.lastLog.CacheReadTokens)
	require.Equal(t, 30, usageRepo.lastLog.TextInputTokens)
	require.Equal(t, 0, usageRepo.lastLog.ImageInputTokens)
	require.Equal(t, 2199, usageRepo.lastLog.OutputTokens)
	require.Equal(t, 141, usageRepo.lastLog.TextOutputTokens)
	require.Equal(t, 2058, usageRepo.lastLog.ImageOutputTokens)
}

func TestOpenAIGatewayServiceRecordUsage_UsesUserSpecificGroupRate(t *testing.T) {
	groupID := int64(11)
	groupRate := 1.4
	userRate := 1.8
	usage := OpenAIUsage{InputTokens: 15, OutputTokens: 4, CacheReadInputTokens: 3}

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	rateRepo := &openAIUserGroupRateRepoStub{rate: &userRate}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, rateRepo)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_user_group_rate",
			Usage:     usage,
			Model:     "gpt-5.1",
			Duration:  time.Second,
		},
		APIKey: &APIKey{
			ID:      1001,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:             groupID,
				RateMultiplier: groupRate,
			},
		},
		User:    &User{ID: 2001},
		Account: &Account{ID: 3001},
	})

	require.NoError(t, err)
	require.Equal(t, 1, rateRepo.calls)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, userRate, usageRepo.lastLog.RateMultiplier)
	require.Equal(t, 12, usageRepo.lastLog.InputTokens)
	require.Equal(t, 3, usageRepo.lastLog.CacheReadTokens)

	expected := expectedOpenAICost(t, svc, "gpt-5.1", usage, userRate)
	require.InDelta(t, expected.ActualCost, usageRepo.lastLog.ActualCost, 1e-12)
	require.InDelta(t, expected.ActualCost, userRepo.lastAmount, 1e-12)
	require.Equal(t, 1, userRepo.deductCalls)
}

func TestOpenAIGatewayServiceRecordUsage_PeakRateAffectsTokenModeImageOutputTokens(t *testing.T) {
	groupID := int64(14)
	groupRate := 1.0
	usage := OpenAIUsage{
		InputTokens:       1000,
		OutputTokens:      600,
		ImageOutputTokens: 100,
	}

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	svc.resolver = newOpenAITokenImageChannelPricingResolverForTest(t, groupID, "gpt-5.1")

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:  "resp_peak_image_tokens",
			Usage:      usage,
			Model:      "gpt-5.1",
			Duration:   time.Second,
			ImageCount: 1,
		},
		APIKey: &APIKey{
			ID:      1004,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:                 groupID,
				RateMultiplier:     groupRate,
				SubscriptionType:   "subscription",
				PeakRateEnabled:    true,
				PeakStart:          "00:00",
				PeakEnd:            "23:59",
				PeakRateMultiplier: 3.0,
			},
		},
		User:    &User{ID: 2004},
		Account: &Account{ID: 3004},
		// The peak window excludes 23:59, so do not depend on the wall clock.
		PricingAt: time.Date(2026, time.January, 15, 12, 0, 0, 0, time.UTC),
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, 3.0, usageRepo.lastLog.RateMultiplier)
	require.Equal(t, usage.ImageOutputTokens, usageRepo.lastLog.ImageOutputTokens)

	expected, err := svc.billingService.CalculateCostUnified(CostInput{
		Ctx:     context.Background(),
		Model:   "gpt-5.1",
		GroupID: i64p(groupID),
		Tokens: UsageTokens{
			InputTokens:       usage.InputTokens,
			OutputTokens:      usage.OutputTokens,
			ImageOutputTokens: usage.ImageOutputTokens,
		},
		RateMultiplier: 1.0,
		Resolver:       svc.resolver,
	})
	require.NoError(t, err)
	expectedActual := expected.TotalCost * 3.0

	require.InDelta(t, expected.TotalCost, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, expected.ImageOutputCost, usageRepo.lastLog.ImageOutputCost, 1e-12)
	require.InDelta(t, expectedActual, usageRepo.lastLog.ActualCost, 1e-12)
	require.InDelta(t, expectedActual, userRepo.lastAmount, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_TimePricingUsesPricingAt(t *testing.T) {
	groupID := int64(16)
	requestStart := time.Date(2024, time.January, 2, 2, 0, 0, 0, time.UTC) // 上海 10:00
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, &openAIRecordUsageSubRepoStub{}, nil)
	svc.resolver = newOpenAITokenImageChannelPricingResolverWithTimeForTest(t, groupID, "gpt-5.1", &ChannelTimePricing{
		Timezone: "Asia/Shanghai",
		Periods:  []ChannelTimePricingPeriod{{StartTime: "09:00", EndTime: "12:00", Multiplier: 2}},
	})

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "openai_time_pricing_request_start",
			Model:     "gpt-5.1",
			Usage:     OpenAIUsage{InputTokens: 1000, OutputTokens: 500},
		},
		APIKey: &APIKey{ID: 1006, GroupID: i64p(groupID), Group: &Group{
			ID: groupID, RateMultiplier: 0.8, SubscriptionType: SubscriptionTypeSubscription,
		}},
		User:      &User{ID: 2006},
		Account:   &Account{ID: 3006},
		PricingAt: requestStart,
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	baseCost := 1000*3e-6 + 500*15e-6
	require.InDelta(t, baseCost*2, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, baseCost*2*0.8, usageRepo.lastLog.ActualCost, 1e-12)
	require.InDelta(t, 0.8, usageRepo.lastLog.RateMultiplier, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_TimePricingUsesExplicitPricingAt(t *testing.T) {
	groupID := int64(17)
	pricingAt := time.Date(2024, time.January, 2, 0, 0, 0, 0, time.UTC) // 上海 08:00
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, &openAIRecordUsageSubRepoStub{}, nil)
	svc.resolver = newOpenAITokenImageChannelPricingResolverWithTimeForTest(t, groupID, "gpt-5.1", &ChannelTimePricing{
		Timezone: "Asia/Shanghai",
		Periods:  []ChannelTimePricingPeriod{{StartTime: "09:00", EndTime: "12:00", Multiplier: 2}},
	})

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "openai_time_pricing_explicit",
			Model:     "gpt-5.1",
			Usage:     OpenAIUsage{InputTokens: 1000, OutputTokens: 500},
		},
		APIKey: &APIKey{ID: 1007, GroupID: i64p(groupID), Group: &Group{
			ID: groupID, RateMultiplier: 0.8, SubscriptionType: SubscriptionTypeSubscription,
		}},
		User:      &User{ID: 2007},
		Account:   &Account{ID: 3007},
		PricingAt: pricingAt,
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	baseCost := 1000*3e-6 + 500*15e-6
	require.InDelta(t, baseCost, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, baseCost*0.8, usageRepo.lastLog.ActualCost, 1e-12)
	require.InDelta(t, 0.8, usageRepo.lastLog.RateMultiplier, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_DeepSeekAccountStatsUsesRequestPricingAtAndUpstreamModel(t *testing.T) {
	for _, model := range []struct {
		name        string
		offPeakCost float64
	}{
		{"deepseek-v4-flash", 1000*1.5e-7 + 500*6e-7 + 1000*3e-9},
		{"deepseek-v4-pro", 1000*6.6e-7 + 500*1.98e-6 + 1000*2.2e-8},
	} {
		for _, slot := range []struct {
			name       string
			pricingAt  time.Time
			multiplier float64
		}{
			{"peak", time.Date(2026, time.August, 24, 2, 0, 0, 0, time.UTC), 2},
			{"off_peak", time.Date(2026, time.August, 24, 12, 0, 0, 0, time.UTC), 1},
		} {
			t.Run(model.name+"/"+slot.name, func(t *testing.T) {
				usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
				userRepo := &openAIRecordUsageUserRepoStub{}
				svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, &openAIRecordUsageSubRepoStub{}, nil)
				groupID := int64(18)
				cache := newEmptyChannelCache()
				cache.channelByGroupID[groupID] = &Channel{ID: 1, Status: StatusActive}
				cache.groupPlatform[groupID] = PlatformDeepseek
				cache.loadedAt = time.Now()
				svc.channelService = &ChannelService{}
				svc.channelService.cache.Store(cache)
				svc.resolver = NewModelPricingResolver(svc.channelService, svc.billingService)
				alias := "customer-chat"
				inputPrice, outputPrice, cachePrice := 1e-6, 2e-6, 1e-7
				group := &Group{ID: groupID, Platform: PlatformDeepseek, RateMultiplier: 0.8,
					ModelPricing: []ChannelModelPricing{{
						Models: []string{alias}, BillingMode: BillingModeToken,
						InputPrice: &inputPrice, OutputPrice: &outputPrice, CacheReadPrice: &cachePrice,
					}},
				}
				err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
					Result: &OpenAIForwardResult{
						RequestID: "openai_deepseek_account_stats_" + model.name + "_" + slot.name,
						Model:     alias, BillingModel: alias, UpstreamModel: model.name,
						Usage: OpenAIUsage{InputTokens: 2000, OutputTokens: 500, CacheReadInputTokens: 1000},
					},
					APIKey: &APIKey{ID: 1008, GroupID: &groupID, Group: group},
					User:   &User{ID: 2008}, Account: &Account{ID: 3008, Platform: PlatformDeepseek},
					PricingAt:          slot.pricingAt,
					ChannelUsageFields: ChannelUsageFields{OriginalModel: alias, BillingModelSource: BillingModelSourceRequested},
				})
				require.NoError(t, err)
				require.NotNil(t, usageRepo.lastLog)
				log := usageRepo.lastLog
				require.Equal(t, alias, log.RequestedModel)
				require.NotNil(t, log.UpstreamModel)
				require.Equal(t, model.name, *log.UpstreamModel)
				require.WithinDuration(t, time.Now(), log.CreatedAt, time.Minute)
				require.False(t, log.CreatedAt.Equal(slot.pricingAt), "request pricing time must differ from record creation")
				customerTotal := 1000*inputPrice + 500*outputPrice + 1000*cachePrice
				require.InDelta(t, customerTotal, log.TotalCost, 1e-12)
				require.InDelta(t, customerTotal*0.8, log.ActualCost, 1e-12)
				require.Equal(t, 1, userRepo.deductCalls)
				require.InDelta(t, customerTotal*0.8, userRepo.lastAmount, 1e-12)
				require.NotNil(t, log.AccountStatsCost)
				require.InDelta(t, model.offPeakCost*slot.multiplier, *log.AccountStatsCost, 1e-12,
					"account cost must use the upstream model and historical PricingAt")
			})
		}
	}
}

func TestOpenAIGatewayServiceRecordUsage_IncludesEndpointMetadata(t *testing.T) {
	tests := []struct {
		name             string
		upstreamEndpoint string
		wantUpstream     string
	}{
		{
			name:             "responses endpoint",
			upstreamEndpoint: " /v1/responses ",
			wantUpstream:     "/v1/responses",
		},
		{
			name:             "firefly native endpoint",
			upstreamEndpoint: " /v2/3p-images/generate-async ",
			wantUpstream:     "/v2/3p-images/generate-async",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			userRepo := &openAIRecordUsageUserRepoStub{}
			subRepo := &openAIRecordUsageSubRepoStub{}
			rateRepo := &openAIUserGroupRateRepoStub{}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, rateRepo)

			err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{
					RequestID: "resp_endpoint_metadata",
					Usage: OpenAIUsage{
						InputTokens:  8,
						OutputTokens: 2,
					},
					Model:    "gpt-5.1",
					Duration: time.Second,
				},
				APIKey: &APIKey{
					ID:    1002,
					Group: &Group{RateMultiplier: 1},
				},
				User:             &User{ID: 2002},
				Account:          &Account{ID: 3002},
				InboundEndpoint:  " /v1/chat/completions ",
				UpstreamEndpoint: tt.upstreamEndpoint,
			})

			require.NoError(t, err)
			require.NotNil(t, usageRepo.lastLog)
			require.NotNil(t, usageRepo.lastLog.InboundEndpoint)
			require.Equal(t, "/v1/chat/completions", *usageRepo.lastLog.InboundEndpoint)
			require.NotNil(t, usageRepo.lastLog.UpstreamEndpoint)
			require.Equal(t, tt.wantUpstream, *usageRepo.lastLog.UpstreamEndpoint)
		})
	}
}

func TestOpenAIGatewayServiceRecordUsage_FallsBackToGroupDefaultRateOnResolverError(t *testing.T) {
	groupID := int64(12)
	groupRate := 1.6
	usage := OpenAIUsage{InputTokens: 10, OutputTokens: 5, CacheReadInputTokens: 2}

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	rateRepo := &openAIUserGroupRateRepoStub{err: errors.New("db unavailable")}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, rateRepo)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_group_default_on_error",
			Usage:     usage,
			Model:     "gpt-5.1",
			Duration:  time.Second,
		},
		APIKey: &APIKey{
			ID:      1002,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:             groupID,
				RateMultiplier: groupRate,
			},
		},
		User:    &User{ID: 2002},
		Account: &Account{ID: 3002},
	})

	require.NoError(t, err)
	require.Equal(t, 1, rateRepo.calls)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, groupRate, usageRepo.lastLog.RateMultiplier)

	expected := expectedOpenAICost(t, svc, "gpt-5.1", usage, groupRate)
	require.InDelta(t, expected.ActualCost, userRepo.lastAmount, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_FallsBackToGroupDefaultRateWhenResolverMissing(t *testing.T) {
	groupID := int64(13)
	groupRate := 1.25
	usage := OpenAIUsage{InputTokens: 9, OutputTokens: 4, CacheReadInputTokens: 1}

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	svc.userGroupRateResolver = nil

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_group_default_nil_resolver",
			Usage:     usage,
			Model:     "gpt-5.1",
			Duration:  time.Second,
		},
		APIKey: &APIKey{
			ID:      1003,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:             groupID,
				RateMultiplier: groupRate,
			},
		},
		User:    &User{ID: 2003},
		Account: &Account{ID: 3003},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, groupRate, usageRepo.lastLog.RateMultiplier)
}

func TestOpenAIGatewayServiceRecordUsage_DuplicateUsageLogSkipsBilling(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: false}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: false}}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_duplicate",
			Usage: OpenAIUsage{
				InputTokens:  8,
				OutputTokens: 4,
			},
			Model:    "gpt-5.1",
			Duration: time.Second,
		},
		APIKey:  &APIKey{ID: 1004},
		User:    &User{ID: 2004},
		Account: &Account{ID: 3004},
	})

	require.NoError(t, err)
	require.Equal(t, 1, billingRepo.calls)
	require.Zero(t, usageRepo.calls, "dedup does not write a new guessed usage log")
	require.Equal(t, 0, userRepo.deductCalls)
	require.Equal(t, 0, subRepo.incrementCalls)
}

func TestOpenAIGatewayServiceRecordUsage_DuplicateBillingKeySkipsBillingWithRepo(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: false}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: false}}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	quotaSvc := &openAIRecordUsageAPIKeyQuotaStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_duplicate_billing_key",
			Usage: OpenAIUsage{
				InputTokens:  8,
				OutputTokens: 4,
			},
			Model:    "gpt-5.1",
			Duration: time.Second,
		},
		APIKey: &APIKey{
			ID:    10045,
			Quota: 100,
		},
		User:          &User{ID: 20045},
		Account:       &Account{ID: 30045},
		APIKeyService: quotaSvc,
	})

	require.NoError(t, err)
	require.Equal(t, 1, billingRepo.calls)
	require.Zero(t, usageRepo.calls, "dedup must skip log and quota effects")
	require.Equal(t, 0, userRepo.deductCalls)
	require.Equal(t, 0, subRepo.incrementCalls)
	require.Equal(t, 0, quotaSvc.quotaCalls)
}

func TestOpenAIGatewayServiceRecordUsage_OpenAIWSTurnsIgnoreConnectionClientRequestIDForBilling(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billingRepo := &openAIRecordUsageDedupBillingRepoStub{}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)
	ctx := context.WithValue(context.Background(), ctxkey.ClientRequestID, "ws-client-connection-id")
	inputBase := &OpenAIRecordUsageInput{
		APIKey: &APIKey{
			ID:    10046,
			Quota: 100,
			Group: &Group{RateMultiplier: 1},
		},
		User:    &User{ID: 20046},
		Account: &Account{ID: 30046, Type: AccountTypeAPIKey},
	}

	first, err := svc.RecordUsageWithResult(ctx, &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_ws_turn_1",
			Usage: OpenAIUsage{
				InputTokens:  8,
				OutputTokens: 4,
			},
			Model:        "gpt-5.1",
			Duration:     time.Second,
			Stream:       true,
			OpenAIWSMode: true,
		},
		APIKey:  inputBase.APIKey,
		User:    inputBase.User,
		Account: inputBase.Account,
	})
	require.NoError(t, err)
	require.NotNil(t, first)
	require.NotNil(t, first.Billing)
	require.True(t, first.Billing.Applied)

	second, err := svc.RecordUsageWithResult(ctx, &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_ws_turn_2",
			Usage: OpenAIUsage{
				InputTokens:  10,
				OutputTokens: 6,
			},
			Model:        "gpt-5.1",
			Duration:     time.Second,
			Stream:       true,
			OpenAIWSMode: true,
		},
		APIKey:  inputBase.APIKey,
		User:    inputBase.User,
		Account: inputBase.Account,
	})
	require.NoError(t, err)
	require.NotNil(t, second)
	require.NotNil(t, second.Billing)
	require.True(t, second.Billing.Applied)
	require.Equal(t, []string{"resp_ws_turn_1", "resp_ws_turn_2"}, billingRepo.requestIDs)
	require.Equal(t, 2, billingRepo.calls)
	require.Equal(t, 2, usageRepo.calls)
	require.Equal(t, "resp_ws_turn_2", usageRepo.lastLog.RequestID)
}

func TestOpenAIGatewayServiceRecordUsage_BillsWhenUsageLogCreateReturnsError(t *testing.T) {
	usage := OpenAIUsage{InputTokens: 8, OutputTokens: 4}
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: false, err: errors.New("usage log batch state uncertain")}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_usage_log_error",
			Usage:     usage,
			Model:     "gpt-5.1",
			Duration:  time.Second,
		},
		APIKey:  &APIKey{ID: 10041},
		User:    &User{ID: 20041},
		Account: &Account{ID: 30041},
	})

	require.NoError(t, err)
	require.Equal(t, 1, usageRepo.calls)
	require.Equal(t, 1, userRepo.deductCalls)
	require.Equal(t, 0, subRepo.incrementCalls)
}

func TestOpenAIGatewayServiceRecordUsage_UsageLogWriteErrorDoesNotSkipBilling(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: false, err: MarkUsageLogCreateNotPersisted(context.Canceled)}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	quotaSvc := &openAIRecordUsageAPIKeyQuotaStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_not_persisted",
			Usage: OpenAIUsage{
				InputTokens:  8,
				OutputTokens: 4,
			},
			Model:    "gpt-5.1",
			Duration: time.Second,
		},
		APIKey: &APIKey{
			ID:    10043,
			Quota: 100,
		},
		User:          &User{ID: 20043},
		Account:       &Account{ID: 30043},
		APIKeyService: quotaSvc,
	})

	require.NoError(t, err)
	require.Equal(t, 1, usageRepo.calls)
	require.Equal(t, 1, userRepo.deductCalls)
	require.Equal(t, 0, subRepo.incrementCalls)
	require.Zero(t, quotaSvc.quotaCalls)
	atomicBilling := svc.usageBillingRepo.(*openAIRecordUsageBillingRepoStub)
	require.Equal(t, usageRepo.lastLog.ActualCost, atomicBilling.lastCmd.APIKeyQuotaCost)
	require.NoError(t, atomicBilling.lastCtxErr)
}

func TestOpenAIGatewayServiceRecordUsage_BillingUsesDetachedContext(t *testing.T) {
	usage := OpenAIUsage{InputTokens: 10, OutputTokens: 6, CacheReadInputTokens: 2}
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: false, err: context.DeadlineExceeded}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	quotaSvc := &openAIRecordUsageAPIKeyQuotaStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

	reqCtx, cancel := context.WithCancel(context.Background())
	cancel()

	err := svc.RecordUsage(reqCtx, &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_detached_billing_ctx",
			Usage:     usage,
			Model:     "gpt-5.1",
			Duration:  time.Second,
		},
		APIKey: &APIKey{
			ID:    10042,
			Quota: 100,
		},
		User:          &User{ID: 20042},
		Account:       &Account{ID: 30042},
		APIKeyService: quotaSvc,
	})

	require.NoError(t, err)
	require.Equal(t, 1, userRepo.deductCalls)
	require.NoError(t, userRepo.lastCtxErr)
	require.Zero(t, quotaSvc.quotaCalls)
	atomicBilling := svc.usageBillingRepo.(*openAIRecordUsageBillingRepoStub)
	require.Equal(t, usageRepo.lastLog.ActualCost, atomicBilling.lastCmd.APIKeyQuotaCost)
	require.NoError(t, atomicBilling.lastCtxErr)
	require.NoError(t, quotaSvc.lastQuotaCtxErr)
}

func TestOpenAIGatewayServiceRecordUsage_BillingRepoUsesDetachedContext(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)

	reqCtx, cancel := context.WithCancel(context.Background())
	cancel()

	err := svc.RecordUsage(reqCtx, &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_detached_billing_repo_ctx",
			Usage: OpenAIUsage{
				InputTokens:  8,
				OutputTokens: 4,
			},
			Model:    "gpt-5.1",
			Duration: time.Second,
		},
		APIKey:  &APIKey{ID: 10046},
		User:    &User{ID: 20046},
		Account: &Account{ID: 30046},
	})

	require.NoError(t, err)
	require.Equal(t, 1, billingRepo.calls)
	require.NoError(t, billingRepo.lastCtxErr)
	require.Equal(t, 1, usageRepo.calls)
	require.NoError(t, usageRepo.lastCtxErr)
}

func TestOpenAIGatewayServiceRecordUsage_BillingFingerprintIncludesRequestPayloadHash(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	payloadHash := HashUsageRequestPayload([]byte(`{"model":"gpt-5","input":"hello"}`))
	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "openai_payload_hash",
			Usage: OpenAIUsage{
				InputTokens:  10,
				OutputTokens: 6,
			},
			Model:    "gpt-5",
			Duration: time.Second,
		},
		APIKey:             &APIKey{ID: 501, Quota: 100},
		User:               &User{ID: 601},
		Account:            &Account{ID: 701},
		RequestPayloadHash: payloadHash,
	})
	require.NoError(t, err)
	require.NotNil(t, billingRepo.lastCmd)
	require.Equal(t, payloadHash, billingRepo.lastCmd.RequestPayloadHash)
}

func TestOpenAIGatewayServiceRecordUsage_UsesFallbackRequestIDForBillingAndUsageLog(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)

	ctx := context.WithValue(context.Background(), ctxkey.RequestID, "req-local-fallback")
	err := svc.RecordUsage(ctx, &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "",
			Usage: OpenAIUsage{
				InputTokens:  8,
				OutputTokens: 4,
			},
			Model:    "gpt-5.1",
			Duration: time.Second,
		},
		APIKey:  &APIKey{ID: 10047},
		User:    &User{ID: 20047},
		Account: &Account{ID: 30047},
	})

	require.NoError(t, err)
	require.NotNil(t, billingRepo.lastCmd)
	require.Equal(t, "local:req-local-fallback", billingRepo.lastCmd.RequestID)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "local:req-local-fallback", usageRepo.lastLog.RequestID)
}

func TestOpenAIGatewayServiceRecordUsage_PrefersClientRequestIDOverUpstreamRequestID(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)

	ctx := context.WithValue(context.Background(), ctxkey.ClientRequestID, "openai-client-stable-123")
	err := svc.RecordUsage(ctx, &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "upstream-openai-volatile-456",
			Usage: OpenAIUsage{
				InputTokens:  8,
				OutputTokens: 4,
			},
			Model:    "gpt-5.1",
			Duration: time.Second,
		},
		APIKey:  &APIKey{ID: 10049},
		User:    &User{ID: 20049},
		Account: &Account{ID: 30049},
	})

	require.NoError(t, err)
	require.NotNil(t, billingRepo.lastCmd)
	require.Equal(t, "client:openai-client-stable-123", billingRepo.lastCmd.RequestID)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "client:openai-client-stable-123", usageRepo.lastLog.RequestID)
}

func TestOpenAIGatewayServiceRecordUsage_WSModePrefersUpstreamRequestIDOverClientRequestID(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)

	ctx := context.WithValue(context.Background(), ctxkey.ClientRequestID, "openai-ws-connection-123")
	err := svc.RecordUsage(ctx, &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:    "resp_openai_ws_turn_456",
			OpenAIWSMode: true,
			Usage: OpenAIUsage{
				InputTokens:  8,
				OutputTokens: 4,
			},
			Model:    "gpt-5.1",
			Duration: time.Second,
		},
		APIKey:  &APIKey{ID: 10050},
		User:    &User{ID: 20050},
		Account: &Account{ID: 30050},
	})

	require.NoError(t, err)
	require.NotNil(t, billingRepo.lastCmd)
	require.Equal(t, "resp_openai_ws_turn_456", billingRepo.lastCmd.RequestID)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "resp_openai_ws_turn_456", usageRepo.lastLog.RequestID)
}

func TestOpenAIGatewayServiceRecordUsage_GeneratesRequestIDWhenAllSourcesMissing(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{}
	billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "",
			Usage: OpenAIUsage{
				InputTokens:  8,
				OutputTokens: 4,
			},
			Model:    "gpt-5.1",
			Duration: time.Second,
		},
		APIKey:  &APIKey{ID: 10050},
		User:    &User{ID: 20050},
		Account: &Account{ID: 30050},
	})

	require.NoError(t, err)
	require.NotNil(t, billingRepo.lastCmd)
	require.True(t, strings.HasPrefix(billingRepo.lastCmd.RequestID, "generated:"))
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, billingRepo.lastCmd.RequestID, usageRepo.lastLog.RequestID)
}

func TestOpenAIGatewayServiceRecordUsage_FingerprintConflictDoesNotWriteUsageLog(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{}
	billingRepo := &openAIRecordUsageBillingRepoStub{err: ErrUsageBillingRequestConflict}
	userRepo := &openAIRecordUsageUserRepoStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, &openAIRecordUsageSubRepoStub{}, nil)
	result, err := svc.RecordUsageWithResult(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{RequestID: "openai-conflict", Usage: OpenAIUsage{InputTokens: 8, OutputTokens: 4}, Model: "gpt-5.1", Duration: time.Second},
		APIKey: &APIKey{ID: 10048}, User: &User{ID: 20048}, Account: &Account{ID: 30048},
	})
	require.ErrorIs(t, err, ErrUsageBillingRequestConflict)
	require.Nil(t, result)
	require.Equal(t, 1, billingRepo.calls)
	require.Zero(t, usageRepo.calls)
	require.Zero(t, userRepo.deductCalls)
}

func TestOpenAIGatewayServiceRecordUsage_BillingErrorWritesUnsettledUsageLog(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{}
	billingErr := errors.New("billing tx failed")
	billingRepo := &openAIRecordUsageBillingRepoStub{err: billingErr}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_billing_fail",
			Usage: OpenAIUsage{
				InputTokens:  8,
				OutputTokens: 4,
			},
			Model:    "gpt-5.1",
			Duration: time.Second,
		},
		APIKey:  &APIKey{ID: 10048},
		User:    &User{ID: 20048},
		Account: &Account{ID: 30048},
	})

	require.ErrorIs(t, err, billingErr)
	require.Equal(t, 1, billingRepo.calls)
	require.Equal(t, 1, usageRepo.calls)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, 8, usageRepo.lastLog.InputTokens)
	require.Equal(t, 4, usageRepo.lastLog.OutputTokens)
	require.Greater(t, usageRepo.lastLog.InputCost, 0.0)
	require.Greater(t, usageRepo.lastLog.OutputCost, 0.0)
	require.Greater(t, usageRepo.lastLog.TotalCost, 0.0)
	require.Zero(t, usageRepo.lastLog.ActualCost)
}

func TestOpenAIGatewayServiceRecordUsage_UpdatesAPIKeyQuotaWhenConfigured(t *testing.T) {
	usage := OpenAIUsage{InputTokens: 10, OutputTokens: 6, CacheReadInputTokens: 2}
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	quotaSvc := &openAIRecordUsageAPIKeyQuotaStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_quota_update",
			Usage:     usage,
			Model:     "gpt-5.1",
			Duration:  time.Second,
		},
		APIKey: &APIKey{
			ID:    1005,
			Quota: 100,
		},
		User:          &User{ID: 2005},
		Account:       &Account{ID: 3005},
		APIKeyService: quotaSvc,
	})

	require.NoError(t, err)
	require.Zero(t, quotaSvc.quotaCalls)
	atomicBilling := svc.usageBillingRepo.(*openAIRecordUsageBillingRepoStub)
	require.Equal(t, usageRepo.lastLog.ActualCost, atomicBilling.lastCmd.APIKeyQuotaCost)
	require.NoError(t, atomicBilling.lastCtxErr)
	require.Equal(t, 0, quotaSvc.rateLimitCalls)
	expected := expectedOpenAICost(t, svc, "gpt-5.1", usage, 1.1)
	require.InDelta(t, QuantizeUsageBillingAmount(expected.ActualCost), atomicBilling.lastCmd.APIKeyQuotaCost, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_ClampsActualInputTokensToZero(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_clamp_actual_input",
			Usage: OpenAIUsage{
				InputTokens:          2,
				OutputTokens:         1,
				CacheReadInputTokens: 5,
			},
			Model:    "gpt-5.1",
			Duration: time.Second,
		},
		APIKey:  &APIKey{ID: 1006},
		User:    &User{ID: 2006},
		Account: &Account{ID: 3006},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, 0, usageRepo.lastLog.InputTokens)
}

func TestOpenAIGatewayServiceRecordUsage_GPT56SeparatesCacheWriteForBillingAndStats(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	svc.billingService = NewBillingService(svc.cfg, &PricingService{pricingData: map[string]*LiteLLMModelPricing{
		"gpt-5.6-sol": {
			InputCostPerToken:       5e-6,
			OutputCostPerToken:      30e-6,
			CacheReadInputTokenCost: 0.5e-6,
		},
	}})

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_gpt56_cache_write",
			Usage: OpenAIUsage{
				InputTokens:              1000,
				OutputTokens:             50,
				CacheCreationInputTokens: 200,
				CacheReadInputTokens:     100,
			},
			Model:    "gpt-5.6-sol",
			Duration: time.Second,
		},
		APIKey:  &APIKey{ID: 1056},
		User:    &User{ID: 2056},
		Account: &Account{ID: 3056},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, 700, usageRepo.lastLog.InputTokens)
	require.Equal(t, 200, usageRepo.lastLog.CacheCreationTokens)
	require.Equal(t, 100, usageRepo.lastLog.CacheReadTokens)
	require.Equal(t, 1050, usageRepo.lastLog.TotalTokens())
	require.InDelta(t, 700*5e-6, usageRepo.lastLog.InputCost, 1e-12)
	require.InDelta(t, 200*6.25e-6, usageRepo.lastLog.CacheCreationCost, 1e-12)
	require.InDelta(t, 100*0.5e-6, usageRepo.lastLog.CacheReadCost, 1e-12)
	require.InDelta(t, 50*30e-6, usageRepo.lastLog.OutputCost, 1e-12)
	require.InDelta(t, usageRepo.lastLog.TotalCost*1.1, usageRepo.lastLog.ActualCost, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_Gpt54LongContextBillingDisabledWhenGroupAndAccountOff(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_gpt54_long_context",
			Usage: OpenAIUsage{
				InputTokens:  300000,
				OutputTokens: 2000,
			},
			Model:    "gpt-5.4-2026-03-05",
			Duration: time.Second,
		},
		APIKey:  openAIRecordUsageAPIKeyWithGroup(svc, 1014, false),
		User:    &User{ID: 2014},
		Account: &Account{ID: 3014, Platform: PlatformOpenAI},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)

	expectedInput := 300000 * 2.5e-6
	expectedOutput := 2000 * 15e-6
	require.InDelta(t, expectedInput, usageRepo.lastLog.InputCost, 1e-10)
	require.InDelta(t, expectedOutput, usageRepo.lastLog.OutputCost, 1e-10)
	require.InDelta(t, expectedInput+expectedOutput, usageRepo.lastLog.TotalCost, 1e-10)
	require.InDelta(t, (expectedInput+expectedOutput)*1.1, usageRepo.lastLog.ActualCost, 1e-10)
	require.False(t, usageRepo.lastLog.LongContextBillingApplied)
	require.Equal(t, 1, userRepo.deductCalls)
}

// swapInOpenAILadderCatalog 给测试服务换上带 above_272k 阶梯字段的目录：
// 静态兜底价已不带阶梯，长上下文相关测试需要目录数据。
func swapInOpenAILadderCatalog(t *testing.T, svc *OpenAIGatewayService) {
	t.Helper()
	cfg := &config.Config{}
	cfg.Default.RateMultiplier = 1.1
	svc.billingService = NewBillingService(cfg, newStubPricingServiceFromJSON(t, openAILadderCatalogJSON))
}

func TestOpenAIGatewayServiceRecordUsage_Gpt54LongContextBillingEnabledPerAccount(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	swapInOpenAILadderCatalog(t, svc)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_gpt54_long_context_disabled",
			Usage: OpenAIUsage{
				InputTokens:  300000,
				OutputTokens: 2000,
			},
			Model:    "gpt-5.4-2026-03-05",
			Duration: time.Second,
		},
		APIKey: openAIRecordUsageAPIKeyWithGroup(svc, 1015, true),
		User:   &User{ID: 2015},
		Account: &Account{
			ID:       3015,
			Platform: PlatformOpenAI,
			Extra:    map[string]any{"openai_long_context_billing_enabled": true},
		},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)

	expectedInput := 300000 * 2.5e-6 * 2.0
	expectedOutput := 2000 * 15e-6 * 1.5
	require.InDelta(t, expectedInput, usageRepo.lastLog.InputCost, 1e-10)
	require.InDelta(t, expectedOutput, usageRepo.lastLog.OutputCost, 1e-10)
	require.InDelta(t, expectedInput+expectedOutput, usageRepo.lastLog.TotalCost, 1e-10)
	require.InDelta(t, (expectedInput+expectedOutput)*1.1, usageRepo.lastLog.ActualCost, 1e-10)
	require.True(t, usageRepo.lastLog.LongContextBillingApplied)
}

func TestOpenAIGatewayServiceRecordUsage_GroupOrAccountLongContextAllows(t *testing.T) {
	tokens := OpenAIUsage{InputTokens: 300000, OutputTokens: 2000}
	baseInput := 300000 * 2.5e-6
	baseOutput := 2000 * 15e-6

	t.Run("group on account off", func(t *testing.T) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		swapInOpenAILadderCatalog(t, svc)
		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result:  &OpenAIForwardResult{RequestID: "resp_and_off", Usage: tokens, Model: "gpt-5.4-2026-03-05", Duration: time.Second},
			APIKey:  openAIRecordUsageAPIKeyWithGroup(svc, 1020, true),
			User:    &User{ID: 2020},
			Account: &Account{ID: 3020, Platform: PlatformOpenAI},
		})
		require.NoError(t, err)
		require.True(t, usageRepo.lastLog.LongContextBillingApplied)
		require.InDelta(t, baseInput*2, usageRepo.lastLog.InputCost, 1e-10)
		require.InDelta(t, baseOutput*1.5, usageRepo.lastLog.OutputCost, 1e-10)
	})

	t.Run("group off account on", func(t *testing.T) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		swapInOpenAILadderCatalog(t, svc)
		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{RequestID: "resp_and_group_off", Usage: tokens, Model: "gpt-5.4-2026-03-05", Duration: time.Second},
			APIKey: openAIRecordUsageAPIKeyWithGroup(svc, 1021, false),
			User:   &User{ID: 2021},
			Account: &Account{
				ID: 3021, Platform: PlatformOpenAI,
				Extra: map[string]any{"openai_long_context_billing_enabled": true},
			},
		})
		require.NoError(t, err)
		require.True(t, usageRepo.lastLog.LongContextBillingApplied)
		require.InDelta(t, baseInput*2, usageRepo.lastLog.InputCost, 1e-10)
		require.InDelta(t, baseOutput*1.5, usageRepo.lastLog.OutputCost, 1e-10)
	})

	t.Run("group on account on", func(t *testing.T) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		swapInOpenAILadderCatalog(t, svc)
		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{RequestID: "resp_and_on", Usage: tokens, Model: "gpt-5.4-2026-03-05", Duration: time.Second},
			APIKey: openAIRecordUsageAPIKeyWithGroup(svc, 1022, true),
			User:   &User{ID: 2022},
			Account: &Account{
				ID: 3022, Platform: PlatformOpenAI,
				Extra: map[string]any{"openai_long_context_billing_enabled": true},
			},
		})
		require.NoError(t, err)
		require.True(t, usageRepo.lastLog.LongContextBillingApplied)
		require.InDelta(t, baseInput*2, usageRepo.lastLog.InputCost, 1e-10)
		require.InDelta(t, baseOutput*1.5, usageRepo.lastLog.OutputCost, 1e-10)
	})
}

// openai_long_context_billing_enabled is an OpenAI-only account setting, so it
// must not veto the official Grok >=200k ladder: a Grok account has no way to
// ever set that flag, which would make the group toggle unreachable.
func TestOpenAIGatewayServiceRecordUsage_GrokLongContextFollowsGroupToggleOnly(t *testing.T) {
	baseInput := 250000 * 2e-6
	baseOutput := 1000 * 6e-6

	grokAccount := func(id int64) *Account {
		return &Account{ID: id, Platform: PlatformGrok, Type: AccountTypeOAuth}
	}

	t.Run("group on applies the official ladder", func(t *testing.T) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID: "resp_grok_longctx_on",
				Usage:     OpenAIUsage{InputTokens: 250000, OutputTokens: 1000},
				Model:     "grok-4.5",
				Duration:  time.Second,
			},
			APIKey:  openAIRecordUsageAPIKeyWithGroup(svc, 1030, true),
			User:    &User{ID: 2030},
			Account: grokAccount(3030),
		})
		require.NoError(t, err)
		require.True(t, usageRepo.lastLog.LongContextBillingApplied)
		require.InDelta(t, baseInput*2, usageRepo.lastLog.InputCost, 1e-10)
		require.InDelta(t, baseOutput*2, usageRepo.lastLog.OutputCost, 1e-10)
	})

	t.Run("group off keeps the base card", func(t *testing.T) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID: "resp_grok_longctx_off",
				Usage:     OpenAIUsage{InputTokens: 250000, OutputTokens: 1000},
				Model:     "grok-4.5",
				Duration:  time.Second,
			},
			APIKey:  openAIRecordUsageAPIKeyWithGroup(svc, 1031, false),
			User:    &User{ID: 2031},
			Account: grokAccount(3031),
		})
		require.NoError(t, err)
		require.False(t, usageRepo.lastLog.LongContextBillingApplied)
		require.InDelta(t, baseInput, usageRepo.lastLog.InputCost, 1e-10)
		require.InDelta(t, baseOutput, usageRepo.lastLog.OutputCost, 1e-10)
	})
}

func TestOpenAIGatewayServiceRecordUsage_SparkShadowUsesCurrentParentBillingSetting(t *testing.T) {
	tests := []struct {
		name          string
		parentEnabled bool
	}{
		{name: "parent opt out overrides stale enabled shadow", parentEnabled: false},
		{name: "parent opt in overrides stale disabled shadow", parentEnabled: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			accountRepo := &openAIRecordUsageAccountRepoStub{account: &Account{
				ID:       4016,
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra:    map[string]any{openAILongContextBillingEnabledKey: tt.parentEnabled},
			}}
			svc := newOpenAIRecordUsageServiceForTest(
				usageRepo,
				&openAIRecordUsageUserRepoStub{},
				&openAIRecordUsageSubRepoStub{},
				nil,
			)
			swapInOpenAILadderCatalog(t, svc)
			svc.accountRepo = accountRepo
			parentID := int64(4016)

			err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{
					RequestID: "resp_gpt54_shadow_parent_setting",
					Usage:     OpenAIUsage{InputTokens: 300000, OutputTokens: 2000},
					Model:     "gpt-5.4-2026-03-05",
					Duration:  time.Second,
				},
				APIKey: openAIRecordUsageAPIKeyWithGroup(svc, 1016, false),
				User:   &User{ID: 2016},
				Account: &Account{
					ID:              3016,
					Platform:        PlatformOpenAI,
					Type:            AccountTypeOAuth,
					ParentAccountID: &parentID,
					QuotaDimension:  QuotaDimensionSpark,
					Extra: map[string]any{
						openAILongContextBillingEnabledKey: !tt.parentEnabled,
					},
				},
			})

			require.NoError(t, err)
			require.Equal(t, 1, accountRepo.calls)
			require.Equal(t, tt.parentEnabled, usageRepo.lastLog.LongContextBillingApplied)
		})
	}
}

func TestOpenAIGatewayServiceRecordUsage_ServiceTierPriorityUsesFastPricing(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	serviceTier := "priority"
	usage := OpenAIUsage{InputTokens: 100, OutputTokens: 50}

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:   "resp_service_tier_priority",
			ServiceTier: &serviceTier,
			Usage:       usage,
			Model:       "gpt-5.4",
			Duration:    time.Second,
		},
		APIKey:  &APIKey{ID: 1015},
		User:    &User{ID: 2015},
		Account: &Account{ID: 3015},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.ServiceTier)
	require.Equal(t, serviceTier, *usageRepo.lastLog.ServiceTier)

	baseCost, calcErr := svc.billingService.CalculateCost("gpt-5.4", UsageTokens{InputTokens: 100, OutputTokens: 50}, 1.0)
	require.NoError(t, calcErr)
	require.InDelta(t, baseCost.TotalCost*2, usageRepo.lastLog.TotalCost, 1e-10)
}

func TestOpenAIGatewayServiceRecordUsage_ServiceTierFlexHalvesCost(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	serviceTier := "flex"
	usage := OpenAIUsage{InputTokens: 100, OutputTokens: 50, CacheReadInputTokens: 20}

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:   "resp_service_tier_flex",
			ServiceTier: &serviceTier,
			Usage:       usage,
			Model:       "gpt-5.4",
			Duration:    time.Second,
		},
		APIKey:  &APIKey{ID: 1016},
		User:    &User{ID: 2016},
		Account: &Account{ID: 3016},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)

	baseCost, calcErr := svc.billingService.CalculateCost("gpt-5.4", UsageTokens{InputTokens: 80, OutputTokens: 50, CacheReadTokens: 20}, 1.0)
	require.NoError(t, calcErr)
	require.InDelta(t, baseCost.TotalCost*0.5, usageRepo.lastLog.TotalCost, 1e-10)
}

func TestNormalizeOpenAIServiceTier(t *testing.T) {
	t.Run("fast maps to priority", func(t *testing.T) {
		got := normalizeOpenAIServiceTier(" fast ")
		require.NotNil(t, got)
		require.Equal(t, "priority", *got)
	})

	t.Run("openai official tiers preserved", func(t *testing.T) {
		// OpenAI 官方文档定义的合法 tier 值都应被透传保留，避免因白名单过窄
		// 静默剥离客户端显式发送的合法字段。Codex 会发 priority/flex/ultrafast。
		for _, tier := range []string{"priority", "flex", "auto", "default", "scale", "ultrafast"} {
			got := normalizeOpenAIServiceTier(tier)
			require.NotNil(t, got, "tier %q should not be normalized to nil", tier)
			require.Equal(t, tier, *got)
		}
	})

	t.Run("invalid ignored", func(t *testing.T) {
		require.Nil(t, normalizeOpenAIServiceTier("turbo"))
		require.Nil(t, normalizeOpenAIServiceTier("xxx"))
	})
}

func TestExtractOpenAIServiceTier(t *testing.T) {
	require.Equal(t, "priority", *extractOpenAIServiceTier(map[string]any{"service_tier": "fast"}))
	require.Equal(t, "flex", *extractOpenAIServiceTier(map[string]any{"service_tier": "flex"}))
	require.Equal(t, "auto", *extractOpenAIServiceTier(map[string]any{"service_tier": "auto"}))
	require.Equal(t, "default", *extractOpenAIServiceTier(map[string]any{"service_tier": "default"}))
	require.Equal(t, "scale", *extractOpenAIServiceTier(map[string]any{"service_tier": "scale"}))
	require.Equal(t, "ultrafast", *extractOpenAIServiceTier(map[string]any{"service_tier": "ultrafast"}))
	require.Nil(t, extractOpenAIServiceTier(map[string]any{"service_tier": 1}))
	require.Nil(t, extractOpenAIServiceTier(nil))
}

func TestExtractOpenAIServiceTierFromBody(t *testing.T) {
	require.Equal(t, "priority", *extractOpenAIServiceTierFromBody([]byte(`{"service_tier":"fast"}`)))
	require.Equal(t, "flex", *extractOpenAIServiceTierFromBody([]byte(`{"service_tier":"flex"}`)))
	require.Equal(t, "auto", *extractOpenAIServiceTierFromBody([]byte(`{"service_tier":"auto"}`)))
	require.Equal(t, "default", *extractOpenAIServiceTierFromBody([]byte(`{"service_tier":"default"}`)))
	require.Equal(t, "scale", *extractOpenAIServiceTierFromBody([]byte(`{"service_tier":"scale"}`)))
	require.Equal(t, "ultrafast", *extractOpenAIServiceTierFromBody([]byte(`{"service_tier":"ultrafast"}`)))
	require.Nil(t, extractOpenAIServiceTierFromBody([]byte(`{"service_tier":"turbo"}`)))
	require.Nil(t, extractOpenAIServiceTierFromBody(nil))
}

func TestOpenAIGatewayServiceRecordUsage_UsesRequestedModelAndUpstreamModelMetadataFields(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	serviceTier := "priority"
	reasoning := "high"

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:       "resp_billing_model_override",
			BillingModel:    "gpt-5.1-codex",
			Model:           "gpt-5.1",
			UpstreamModel:   "gpt-5.1-codex",
			ServiceTier:     &serviceTier,
			ReasoningEffort: &reasoning,
			Usage: OpenAIUsage{
				InputTokens:  20,
				OutputTokens: 10,
			},
			Duration:     2 * time.Second,
			FirstTokenMs: func() *int { v := 120; return &v }(),
		},
		APIKey:    &APIKey{ID: 10, GroupID: i64p(11), Group: &Group{ID: 11, RateMultiplier: 1.2}},
		User:      &User{ID: 20},
		Account:   &Account{ID: 30},
		UserAgent: "codex-cli/1.0",
		IPAddress: "127.0.0.1",
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "gpt-5.1", usageRepo.lastLog.Model)
	require.Equal(t, "gpt-5.1", usageRepo.lastLog.RequestedModel)
	require.NotNil(t, usageRepo.lastLog.UpstreamModel)
	require.Equal(t, "gpt-5.1-codex", *usageRepo.lastLog.UpstreamModel)
	require.NotNil(t, usageRepo.lastLog.ServiceTier)
	require.Equal(t, serviceTier, *usageRepo.lastLog.ServiceTier)
	require.NotNil(t, usageRepo.lastLog.ReasoningEffort)
	require.Equal(t, reasoning, *usageRepo.lastLog.ReasoningEffort)
	require.NotNil(t, usageRepo.lastLog.RequestedReasoningEffort)
	require.Equal(t, reasoning, *usageRepo.lastLog.RequestedReasoningEffort)
	require.NotNil(t, usageRepo.lastLog.UserAgent)
	require.Equal(t, "codex-cli/1.0", *usageRepo.lastLog.UserAgent)
	require.NotNil(t, usageRepo.lastLog.IPAddress)
	require.Equal(t, "127.0.0.1", *usageRepo.lastLog.IPAddress)
	require.NotNil(t, usageRepo.lastLog.GroupID)
	require.Equal(t, int64(11), *usageRepo.lastLog.GroupID)
	require.Equal(t, 1, userRepo.deductCalls)
}

func TestOpenAIGatewayServiceRecordUsage_PersistsRequestedReasoningEffort(t *testing.T) {
	for _, requested := range []string{"max", "auto", ""} {
		t.Run("requested="+requested, func(t *testing.T) {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			userRepo := &openAIRecordUsageUserRepoStub{}
			subRepo := &openAIRecordUsageSubRepoStub{}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
			var requestedEffort *string
			if requested != "" {
				requestedEffort = &requested
			}
			forwarded := "xhigh"

			err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{
					RequestID:                "resp_requested_effort",
					Model:                    "gpt-5.4",
					ReasoningEffort:          &forwarded,
					RequestedReasoningEffort: requestedEffort,
					Usage: OpenAIUsage{
						InputTokens:  20,
						OutputTokens: 10,
					},
					Duration: time.Second,
				},
				APIKey:  &APIKey{ID: 10},
				User:    &User{ID: 20},
				Account: &Account{ID: 30},
			})

			require.NoError(t, err)
			require.NotNil(t, usageRepo.lastLog)
			require.NotNil(t, usageRepo.lastLog.ReasoningEffort)
			require.Equal(t, forwarded, *usageRepo.lastLog.ReasoningEffort)
			require.NotNil(t, usageRepo.lastLog.RequestedReasoningEffort)
			if requested == "" {
				require.Equal(t, forwarded, *usageRepo.lastLog.RequestedReasoningEffort)
			} else {
				require.Equal(t, requested, *usageRepo.lastLog.RequestedReasoningEffort)
			}
		})
	}
}

func TestOpenAIGatewayServiceRecordUsage_PreservesChannelMappedUpstreamModel(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:     "openai_channel_mapping_models",
			Model:         "gpt-5.6-terra",
			UpstreamModel: "gpt-5.6-terra",
			Usage: OpenAIUsage{
				InputTokens:  20,
				OutputTokens: 10,
			},
			Duration: time.Second,
		},
		APIKey:  &APIKey{ID: 10},
		User:    &User{ID: 20},
		Account: &Account{ID: 30},
		ChannelUsageFields: ChannelUsageFields{
			OriginalModel:      "gpt-5.6-sol",
			ChannelMappedModel: "gpt-5.6-terra",
		},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "gpt-5.6-sol", usageRepo.lastLog.RequestedModel)
	require.Equal(t, "gpt-5.6-terra", usageRepo.lastLog.Model)
	require.NotNil(t, usageRepo.lastLog.UpstreamModel)
	require.Equal(t, "gpt-5.6-terra", *usageRepo.lastLog.UpstreamModel)
}

func TestOpenAIGatewayServiceRecordUsage_PreservesLoopedChannelAndAccountUpstreamModel(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:     "openai_looped_mapping_models",
			Model:         "gpt-5.6-terra",
			UpstreamModel: "gpt-5.6-sol",
			Usage:         OpenAIUsage{InputTokens: 20, OutputTokens: 10},
			Duration:      time.Second,
		},
		APIKey:  &APIKey{ID: 10},
		User:    &User{ID: 20},
		Account: &Account{ID: 30},
		ChannelUsageFields: ChannelUsageFields{
			OriginalModel:      "gpt-5.6-sol",
			ChannelMappedModel: "gpt-5.6-terra",
		},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "gpt-5.6-sol", usageRepo.lastLog.RequestedModel)
	require.Equal(t, "gpt-5.6-terra", usageRepo.lastLog.Model)
	require.NotNil(t, usageRepo.lastLog.UpstreamModel)
	require.Equal(t, "gpt-5.6-sol", *usageRepo.lastLog.UpstreamModel)
}

func TestOpenAIGatewayServiceRecordUsage_PersistsTimingBreakdown(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	intp := func(v int) *int { return &v }

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:          "resp_timing_breakdown",
			Model:              "gpt-5.1",
			Usage:              OpenAIUsage{InputTokens: 12, OutputTokens: 3},
			Stream:             true,
			OpenAIWSMode:       true,
			Duration:           1500 * time.Millisecond,
			FirstTokenMs:       intp(120),
			AuthLatencyMs:      intp(11),
			RoutingLatencyMs:   intp(22),
			GatewayPrepareMs:   intp(33),
			UpstreamLatencyMs:  intp(44),
			StreamFirstEventMs: intp(55),
		},
		APIKey:  &APIKey{ID: 10},
		User:    &User{ID: 20},
		Account: &Account{ID: 30},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.True(t, usageRepo.lastLog.OpenAIWSMode)
	require.NotNil(t, usageRepo.lastLog.FirstTokenMs)
	require.NotNil(t, usageRepo.lastLog.AuthLatencyMs)
	require.NotNil(t, usageRepo.lastLog.RoutingLatencyMs)
	require.NotNil(t, usageRepo.lastLog.GatewayPrepareLatencyMs)
	require.NotNil(t, usageRepo.lastLog.UpstreamLatencyMs)
	require.NotNil(t, usageRepo.lastLog.StreamFirstEventMs)
	require.Equal(t, 120, *usageRepo.lastLog.FirstTokenMs)
	require.Equal(t, 11, *usageRepo.lastLog.AuthLatencyMs)
	require.Equal(t, 22, *usageRepo.lastLog.RoutingLatencyMs)
	require.Equal(t, 33, *usageRepo.lastLog.GatewayPrepareLatencyMs)
	require.Equal(t, 44, *usageRepo.lastLog.UpstreamLatencyMs)
	require.Equal(t, 55, *usageRepo.lastLog.StreamFirstEventMs)
}

func TestOpenAIGatewayServiceRecordUsage_BillsMappedRequestsUsingRequestedModel(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	usage := OpenAIUsage{InputTokens: 20, OutputTokens: 10}

	// Billing should use the requested model ("gpt-5.1"), not the upstream mapped model ("gpt-5.1-codex").
	// This ensures pricing is always based on the model the user requested.
	expectedCost, err := svc.billingService.CalculateCost("gpt-5.1", UsageTokens{
		InputTokens:  20,
		OutputTokens: 10,
	}, 1.1)
	require.NoError(t, err)

	err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:     "resp_upstream_model_billing_fallback",
			Model:         "gpt-5.1",
			UpstreamModel: "gpt-5.1-codex",
			Usage:         usage,
			Duration:      time.Second,
		},
		APIKey:  &APIKey{ID: 10},
		User:    &User{ID: 20},
		Account: &Account{ID: 30},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "gpt-5.1", usageRepo.lastLog.Model)
	expectedActualCost := QuantizeUsageBillingAmount(expectedCost.ActualCost)
	require.Equal(t, expectedActualCost, usageRepo.lastLog.ActualCost)
	require.Equal(t, expectedCost.TotalCost, usageRepo.lastLog.TotalCost)
	require.Equal(t, expectedActualCost, userRepo.lastAmount)
}

func TestOpenAIGatewayServiceRecordUsage_FallsBackToUpstreamModelWhenRequestedModelPricingFails(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	usage := OpenAIUsage{InputTokens: 20, OutputTokens: 10}

	expectedCost, err := svc.billingService.CalculateCost("gpt-5.4-mini", UsageTokens{
		InputTokens:  20,
		OutputTokens: 10,
	}, 1.1)
	require.NoError(t, err)
	require.True(t, expectedCost.ActualCost > 0)

	err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:     "resp_billing_fallback_to_upstream_model",
			Model:         "not-priceable-alias",
			UpstreamModel: "gpt-5.4-mini",
			Usage:         usage,
			Duration:      time.Second,
		},
		APIKey:  &APIKey{ID: 10},
		User:    &User{ID: 20},
		Account: &Account{ID: 30},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "not-priceable-alias", usageRepo.lastLog.Model)
	require.NotNil(t, usageRepo.lastLog.UpstreamModel)
	require.Equal(t, "gpt-5.4-mini", *usageRepo.lastLog.UpstreamModel)
	require.Equal(t, expectedCost.ActualCost, usageRepo.lastLog.ActualCost)
	require.Equal(t, expectedCost.TotalCost, usageRepo.lastLog.TotalCost)
	require.Equal(t, expectedCost.ActualCost, userRepo.lastAmount)
}

func TestOpenAIGatewayServiceRecordUsage_ImageOnlyResponsesWithoutImageFallsBackToUpstreamTokenBilling(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	svc.billingService = NewBillingService(svc.cfg, &PricingService{pricingData: map[string]*LiteLLMModelPricing{
		"gpt-image-2": {
			OutputCostPerImage: 0.04,
			Mode:               "image_generation",
		},
		"gpt-5.4-mini": {
			InputCostPerToken:  1e-6,
			OutputCostPerToken: 2e-6,
			Mode:               "chat",
		},
	}})
	usage := OpenAIUsage{InputTokens: 100, OutputTokens: 50}
	expectedCost, err := svc.billingService.CalculateCost("gpt-5.4-mini", UsageTokens{
		InputTokens:  100,
		OutputTokens: 50,
	}, 1.1)
	require.NoError(t, err)
	require.True(t, expectedCost.ActualCost > 0)

	err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:     "resp_image_intent_text_only_token_billing",
			Model:         "gpt-image-2",
			UpstreamModel: "gpt-5.4-mini",
			Usage:         usage,
			Duration:      time.Second,
		},
		APIKey:  &APIKey{ID: 10},
		User:    &User{ID: 20},
		Account: &Account{ID: 30},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Zero(t, usageRepo.lastLog.ImageCount)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeToken), *usageRepo.lastLog.BillingMode)
	require.InDelta(t, expectedCost.ActualCost, usageRepo.lastLog.ActualCost, 1e-12)
	require.InDelta(t, expectedCost.TotalCost, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, expectedCost.ActualCost, userRepo.lastAmount, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_ChannelMappedDoesNotOverrideBillingModelWhenUnmapped(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	usage := OpenAIUsage{InputTokens: 20, OutputTokens: 10}

	// 渠道未发生模型映射时，应使用 result.BillingModel 中记录的实际上游计费模型，
	// 而不是未映射的原始请求模型。
	expectedCost, err := svc.billingService.CalculateCost("gpt-5.1", UsageTokens{
		InputTokens:  20,
		OutputTokens: 10,
	}, 1.1)
	require.NoError(t, err)

	err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:     "resp_channel_unmapped_billing",
			Model:         "glm",
			BillingModel:  "gpt-5.1",
			UpstreamModel: "gpt-5.1",
			Usage:         usage,
			Duration:      time.Second,
		},
		APIKey:  &APIKey{ID: 10},
		User:    &User{ID: 20},
		Account: &Account{ID: 30},
		ChannelUsageFields: ChannelUsageFields{
			ChannelID:          1,
			OriginalModel:      "glm",
			ChannelMappedModel: "glm", // channel did NOT map
			BillingModelSource: BillingModelSourceChannelMapped,
		},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, QuantizeUsageBillingAmount(expectedCost.ActualCost), usageRepo.lastLog.ActualCost)
	require.True(t, usageRepo.lastLog.ActualCost > 0, "cost must not be zero")
}

func TestOpenAIGatewayServiceRecordUsage_ChannelMappedOverridesBillingModelWhenMapped(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	usage := OpenAIUsage{InputTokens: 20, OutputTokens: 10}

	// When channel DID map the model (ChannelMappedModel != OriginalModel),
	// billing should use the channel-mapped model, honoring admin intent.
	expectedCost, err := svc.billingService.CalculateCost("gpt-5.1", UsageTokens{
		InputTokens:  20,
		OutputTokens: 10,
	}, 1.1)
	require.NoError(t, err)

	err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:     "resp_channel_mapped_billing",
			Model:         "glm",
			BillingModel:  "gpt-5.1-codex",
			UpstreamModel: "gpt-5.1-codex",
			Usage:         usage,
			Duration:      time.Second,
		},
		APIKey:  &APIKey{ID: 10},
		User:    &User{ID: 20},
		Account: &Account{ID: 30},
		ChannelUsageFields: ChannelUsageFields{
			ChannelID:          1,
			OriginalModel:      "glm",
			ChannelMappedModel: "gpt-5.1", // channel mapped glm → gpt-5.1
			BillingModelSource: BillingModelSourceChannelMapped,
		},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, QuantizeUsageBillingAmount(expectedCost.ActualCost), usageRepo.lastLog.ActualCost)
	require.True(t, usageRepo.lastLog.ActualCost > 0, "cost must not be zero")
}

func TestOpenAIGatewayServiceRecordUsage_ResponsesMappedBillingModelHonorsBillingModelSource(t *testing.T) {
	usage := OpenAIUsage{InputTokens: 20, OutputTokens: 10}
	tokens := UsageTokens{InputTokens: 20, OutputTokens: 10}

	tests := []struct {
		name               string
		billingModelSource string
		wantBillingModel   string
	}{
		{
			name:               "upstream uses mapped billing model",
			billingModelSource: BillingModelSourceUpstream,
			wantBillingModel:   "gpt-5.5",
		},
		{
			name:               "requested overrides mapped billing model",
			billingModelSource: BillingModelSourceRequested,
			wantBillingModel:   "gpt-5.4",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			userRepo := &openAIRecordUsageUserRepoStub{}
			subRepo := &openAIRecordUsageSubRepoStub{}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

			expectedCost, err := svc.billingService.CalculateCost(tt.wantBillingModel, tokens, 1.1)
			require.NoError(t, err)

			err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{
					RequestID:     "resp_mapped_billing_model_source",
					Model:         "gpt-5.4",
					BillingModel:  "gpt-5.5",
					UpstreamModel: "gpt-5.5",
					Usage:         usage,
					Duration:      time.Second,
				},
				APIKey:  &APIKey{ID: 10},
				User:    &User{ID: 20},
				Account: &Account{ID: 30},
				ChannelUsageFields: ChannelUsageFields{
					OriginalModel:      "gpt-5.4",
					ChannelMappedModel: "gpt-5.4",
					BillingModelSource: tt.billingModelSource,
				},
			})

			require.NoError(t, err)
			require.NotNil(t, usageRepo.lastLog)
			require.Equal(t, "gpt-5.4", usageRepo.lastLog.Model)
			require.InDelta(t, expectedCost.ActualCost, usageRepo.lastLog.ActualCost, 1e-12)
			require.InDelta(t, expectedCost.ActualCost, userRepo.lastAmount, 1e-12)
			require.True(t, usageRepo.lastLog.ActualCost > 0, "cost must not be zero")
		})
	}
}

func TestOpenAIGatewayServiceRecordUsage_BillsCompactOpenAIModelAlias(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	usage := OpenAIUsage{InputTokens: 20, OutputTokens: 10}

	expectedCost, err := svc.billingService.CalculateCost("gpt-5.5", UsageTokens{
		InputTokens:  20,
		OutputTokens: 10,
	}, 1.1)
	require.NoError(t, err)

	err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:     "resp_compact_openai_alias",
			Model:         "gpt5.5",
			UpstreamModel: "gpt-5.4",
			Usage:         usage,
			Duration:      time.Second,
		},
		APIKey:  &APIKey{ID: 10},
		User:    &User{ID: 20},
		Account: &Account{ID: 30},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "gpt5.5", usageRepo.lastLog.Model)
	require.NotNil(t, usageRepo.lastLog.UpstreamModel)
	require.Equal(t, "gpt-5.4", *usageRepo.lastLog.UpstreamModel)
	require.InDelta(t, expectedCost.ActualCost, usageRepo.lastLog.ActualCost, 1e-12)
	require.True(t, usageRepo.lastLog.ActualCost > 0, "cost must not be zero")
	require.InDelta(t, expectedCost.ActualCost, userRepo.lastAmount, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_FallsBackToUpstreamModelWhenPrimaryUnpriceable(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	usage := OpenAIUsage{InputTokens: 20, OutputTokens: 10}

	expectedCost, err := svc.billingService.CalculateCost("gpt-5.4", UsageTokens{
		InputTokens:  20,
		OutputTokens: 10,
	}, 1.1)
	require.NoError(t, err)

	err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:     "resp_unpriceable_primary_upstream_fallback",
			Model:         "not-priceable-alias",
			BillingModel:  "not-priceable-alias",
			UpstreamModel: "gpt-5.4",
			Usage:         usage,
			Duration:      time.Second,
		},
		APIKey:  &APIKey{ID: 10},
		User:    &User{ID: 20},
		Account: &Account{ID: 30},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.InDelta(t, expectedCost.ActualCost, usageRepo.lastLog.ActualCost, 1e-12)
	require.True(t, usageRepo.lastLog.ActualCost > 0, "cost must not be zero")
	require.InDelta(t, expectedCost.ActualCost, userRepo.lastAmount, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_UnpricedTokenModelFallsBackToZeroCostUsageLog(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_unpriceable_without_upstream",
			Model:     "not-priceable-alias",
			Usage:     OpenAIUsage{InputTokens: 20, OutputTokens: 10},
			Duration:  time.Second,
		},
		APIKey:  &APIKey{ID: 10},
		User:    &User{ID: 20},
		Account: &Account{ID: 30},
	})

	require.NoError(t, err)
	require.Equal(t, 1, usageRepo.calls)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "not-priceable-alias", usageRepo.lastLog.Model)
	require.Equal(t, 20, usageRepo.lastLog.InputTokens)
	require.Equal(t, 10, usageRepo.lastLog.OutputTokens)
	require.Zero(t, usageRepo.lastLog.TotalCost)
	require.Zero(t, usageRepo.lastLog.ActualCost)
	require.Equal(t, 0, userRepo.deductCalls)
	require.Equal(t, 0, subRepo.incrementCalls)
}

func TestOpenAIGatewayServiceRecordUsage_SubscriptionBillingSetsSubscriptionFields(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	subscription := &UserSubscription{ID: 99}

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_subscription_billing",
			Usage:     OpenAIUsage{InputTokens: 10, OutputTokens: 5},
			Model:     "gpt-5.1",
			Duration:  time.Second,
		},
		APIKey:       &APIKey{ID: 100, GroupID: i64p(88), Group: &Group{ID: 88, SubscriptionType: SubscriptionTypeSubscription, RateMultiplier: 1.0}},
		User:         &User{ID: 200},
		Account:      &Account{ID: 300},
		Subscription: subscription,
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, BillingTypeSubscription, usageRepo.lastLog.BillingType)
	require.NotNil(t, usageRepo.lastLog.SubscriptionID)
	require.Equal(t, subscription.ID, *usageRepo.lastLog.SubscriptionID)
	require.Equal(t, 1, subRepo.incrementCalls)
	require.Equal(t, 0, userRepo.deductCalls)
}

func TestOpenAIGatewayServiceRecordUsage_SimpleModeSkipsBillingAfterPersist(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	svc.cfg.RunMode = config.RunModeSimple

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_simple_mode",
			Usage:     OpenAIUsage{InputTokens: 10, OutputTokens: 5},
			Model:     "gpt-5.1",
			Duration:  time.Second,
		},
		APIKey:  &APIKey{ID: 1000},
		User:    &User{ID: 2000},
		Account: &Account{ID: 3000},
	})

	require.NoError(t, err)
	require.Equal(t, 1, usageRepo.calls)
	require.Equal(t, 0, userRepo.deductCalls)
	require.Equal(t, 0, subRepo.incrementCalls)
}

func TestOpenAIGatewayServiceRecordUsage_RecordsInputMediaCounts(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:       "resp_input_media_counts",
			Model:           "gpt-image-2",
			Usage:           OpenAIUsage{InputTokens: 123, OutputTokens: 456},
			ImageCount:      2,
			ImageInputCount: 10,
			FileInputCount:  3,
			Duration:        time.Second,
		},
		APIKey:  &APIKey{ID: 1007},
		User:    &User{ID: 2007},
		Account: &Account{ID: 3007},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, 10, usageRepo.lastLog.ImageInputCount)
	require.Equal(t, 3, usageRepo.lastLog.FileInputCount)
}

func TestOpenAIGatewayServiceRecordUsage_ImageOnlyUsageStillPersists(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:  "resp_image_only_usage",
			Model:      "gpt-image-2",
			ImageCount: 2,
			ImageSize:  "1K",
			Duration:   time.Second,
		},
		APIKey:  &APIKey{ID: 1007},
		User:    &User{ID: 2007},
		Account: &Account{ID: 3007},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, 2, usageRepo.lastLog.ImageCount)
	require.NotNil(t, usageRepo.lastLog.ImageSize)
	require.Equal(t, "1K", *usageRepo.lastLog.ImageSize)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeImage), *usageRepo.lastLog.BillingMode)
}

func TestOpenAIGatewayServiceRecordUsage_EmptyImageSizeDefaultsBeforeBillingAndPersistence(t *testing.T) {
	imagePrice2K := 0.31
	groupID := int64(1201)
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:  "resp_image_default_size",
			Model:      "gpt-image-2",
			ImageCount: 2,
			ImageSize:  "",
			Duration:   time.Second,
		},
		APIKey: &APIKey{
			ID:      11201,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:             groupID,
				RateMultiplier: 1.0,
				ImagePrice2K:   &imagePrice2K,
			},
		},
		User:    &User{ID: 21201},
		Account: &Account{ID: 31201},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, 2, usageRepo.lastLog.ImageCount)
	require.NotNil(t, usageRepo.lastLog.ImageSize)
	require.Equal(t, ImageBillingSize2K, *usageRepo.lastLog.ImageSize)
	require.NotNil(t, usageRepo.lastLog.ImageSizeSource)
	require.Equal(t, ImageSizeSourceDefault, *usageRepo.lastLog.ImageSizeSource)
	require.Nil(t, usageRepo.lastLog.ImageInputSize)
	require.Nil(t, usageRepo.lastLog.ImageOutputSize)
	require.InDelta(t, 0.62, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.62, usageRepo.lastLog.ActualCost, 1e-12)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeImage), *usageRepo.lastLog.BillingMode)
}

func TestOpenAIGatewayServiceRecordUsage_CapturedImageSizeSurvivesResolution(t *testing.T) {
	for _, size := range []string{"", "auto", "1024x1024"} {
		t.Run(size, func(t *testing.T) {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			price := 0.44
			groupID := int64(1202)
			result := openAIImageResultToForwardResult(nil, &OpenAIImageResult{
				RequestID: "captured_image_size", Model: "gpt-image-2", ImageCount: 2,
				ImageInputSize: size, imageInputSizeCaptured: true,
				ImageSize: "4K", ImageOutputSizes: []string{"1536x1024", "4096x4096"},
				Usage: OpenAIUsage{InputTokens: 10, OutputTokens: 20},
			})
			ApplyOpenAIImageBillingResolution(result)
			require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: result,
				APIKey: &APIKey{ID: 11202, GroupID: &groupID, Group: &Group{ID: groupID, RateMultiplier: 1.5, ImagePrice4K: &price}},
				User:   &User{ID: 21202}, Account: &Account{ID: 31202},
			}))
			log := usageRepo.lastLog
			require.NotNil(t, log)
			if size == "" {
				require.Nil(t, log.ImageInputSize)
			} else {
				require.Equal(t, size, *log.ImageInputSize)
			}
			require.Equal(t, "1536x1024", *log.ImageOutputSize)
			require.Equal(t, "4K", *log.ImageSize)
			require.Equal(t, 2, log.ImageCount)
			require.Equal(t, map[string]int{"2K": 1, "4K": 1}, log.ImageSizeBreakdown)
			require.InDelta(t, 0.88, log.TotalCost, 1e-12)
			require.InDelta(t, 1.32, log.ActualCost, 1e-12)
			require.InDelta(t, 1.5, log.RateMultiplier, 1e-12)
		})
	}
}

func TestOpenAIGatewayServiceRecordUsage_OutputImageSizeWinsBeforeBillingAndPersistence(t *testing.T) {
	imagePrice1K := 0.11
	imagePrice4K := 0.44
	groupID := int64(1202)
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_image_output_size",
			Model:     "gpt-image-2",
			Usage: OpenAIUsage{
				ImageCacheReadTokens: 40,
			},
			ImageCount:       1,
			ImageInputSize:   "1024x1024",
			ImageOutputSizes: []string{"3840x2160"},
			Duration:         time.Second,
		},
		APIKey: &APIKey{
			ID:      11202,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:             groupID,
				RateMultiplier: 1.0,
				ImagePrice1K:   &imagePrice1K,
				ImagePrice4K:   &imagePrice4K,
			},
		},
		User:    &User{ID: 21202},
		Account: &Account{ID: 31202},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.ImageSize)
	require.Equal(t, ImageBillingSize4K, *usageRepo.lastLog.ImageSize)
	require.NotNil(t, usageRepo.lastLog.ImageInputSize)
	require.Equal(t, "1024x1024", *usageRepo.lastLog.ImageInputSize)
	require.NotNil(t, usageRepo.lastLog.ImageOutputSize)
	require.Equal(t, "3840x2160", *usageRepo.lastLog.ImageOutputSize)
	require.NotNil(t, usageRepo.lastLog.ImageSizeSource)
	require.Equal(t, ImageSizeSourceOutput, *usageRepo.lastLog.ImageSizeSource)
	require.Equal(t, map[string]int{ImageBillingSize4K: 1, "image_cache_read_tokens": 40}, usageRepo.lastLog.ImageSizeBreakdown)
	require.InDelta(t, 0.44, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.44, usageRepo.lastLog.ActualCost, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_ImageUsesPerImageBillingEvenWithUsageTokens(t *testing.T) {
	imagePrice := 0.02
	groupID := int64(12)

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID: "resp_image_per_request",
			Model:     "gpt-image-2",
			Usage: OpenAIUsage{
				InputTokens:       1110,
				OutputTokens:      1756,
				ImageOutputTokens: 1756,
			},
			ImageCount: 2,
			ImageSize:  "1K",
			Duration:   time.Second,
		},
		APIKey: &APIKey{
			ID:      1008,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:             groupID,
				RateMultiplier: 1.0,
				ImagePrice1K:   &imagePrice,
			},
		},
		User:    &User{ID: 2008},
		Account: &Account{ID: 3008},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeImage), *usageRepo.lastLog.BillingMode)
	require.Equal(t, 2, usageRepo.lastLog.ImageCount)
	require.InDelta(t, 0.04, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.04, usageRepo.lastLog.ActualCost, 1e-12)
	require.InDelta(t, 0.0, usageRepo.lastLog.InputCost, 1e-12)
	require.InDelta(t, 0.0, usageRepo.lastLog.OutputCost, 1e-12)
	// Per-image totals are persisted without a token image-output component.
	require.Zero(t, usageRepo.lastLog.ImageOutputCost)
	require.InDelta(t, 1.0, usageRepo.lastLog.RateMultiplier, 1e-12)
	require.InDelta(t, 0.04, userRepo.lastAmount, 1e-12)
	cost := svc.calculateOpenAIImageCost(context.Background(), "gpt-image-2", &APIKey{
		GroupID: &groupID, Group: &Group{ID: groupID, ImagePrice1K: &imagePrice},
	}, &OpenAIForwardResult{ImageCount: 2, ImageSize: "1K"}, 1)
	require.NotNil(t, cost)
	require.Equal(t, string(BillingModeImage), cost.BillingMode)
	require.InDelta(t, 0.04, cost.ImageOutputCost, 1e-12)
	require.InDelta(t, 0.04, cost.TotalCost, 1e-12)
	require.InDelta(t, 0.04, cost.ActualCost, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_ImageSharedMultiplierPreservesExistingBehavior(t *testing.T) {
	imagePrice := 0.2
	groupID := int64(121)

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:  "resp_image_shared_multiplier",
			Model:      "gpt-image-2",
			ImageCount: 1,
			ImageSize:  "1K",
			Duration:   time.Second,
		},
		APIKey: &APIKey{
			ID:      10121,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:                   groupID,
				RateMultiplier:       0.15,
				ImageRateIndependent: false,
				ImageRateMultiplier:  1,
				ImagePrice1K:         &imagePrice,
			},
		},
		User:    &User{ID: 20121},
		Account: &Account{ID: 30121},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.InDelta(t, 0.2, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.03, usageRepo.lastLog.ActualCost, 1e-12)
	require.InDelta(t, 0.15, usageRepo.lastLog.RateMultiplier, 1e-12)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeImage), *usageRepo.lastLog.BillingMode)
}

func TestOpenAIGatewayServiceRecordUsage_ImageSharedMultiplierUsesUserGroupOverride(t *testing.T) {
	imagePrice := 0.5
	userRate := 0.2
	groupID := int64(125)

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(
		usageRepo,
		&openAIRecordUsageUserRepoStub{},
		&openAIRecordUsageSubRepoStub{},
		&openAIUserGroupRateRepoStub{rate: &userRate},
	)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:  "resp_image_user_group_override",
			Model:      "gpt-image-2",
			ImageCount: 1,
			ImageSize:  "1K",
			Duration:   time.Second,
		},
		APIKey: &APIKey{
			ID:      10125,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:                   groupID,
				RateMultiplier:       0.15,
				ImageRateIndependent: false,
				ImageRateMultiplier:  1,
				ImagePrice1K:         &imagePrice,
			},
		},
		User:    &User{ID: 20125},
		Account: &Account{ID: 30125},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.InDelta(t, 0.5, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.1, usageRepo.lastLog.ActualCost, 1e-12)
	require.InDelta(t, 0.2, usageRepo.lastLog.RateMultiplier, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_ImageIndependentMultiplierUsesImageRate(t *testing.T) {
	imagePrice := 0.2
	groupID := int64(122)

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:  "resp_image_independent_multiplier",
			Model:      "gpt-image-2",
			ImageCount: 1,
			ImageSize:  "1K",
			Duration:   time.Second,
		},
		APIKey: &APIKey{
			ID:      10122,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:                   groupID,
				RateMultiplier:       0.15,
				ImageRateIndependent: true,
				ImageRateMultiplier:  1,
				ImagePrice1K:         &imagePrice,
			},
		},
		User:    &User{ID: 20122},
		Account: &Account{ID: 30122},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.InDelta(t, 0.2, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.2, usageRepo.lastLog.ActualCost, 1e-12)
	require.InDelta(t, 1.0, usageRepo.lastLog.RateMultiplier, 1e-12)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeImage), *usageRepo.lastLog.BillingMode)
}

func TestGrokVideoBillingUsesSeparateVideoRateMultiplier(t *testing.T) {
	imagePrice2K := 0.4
	videoPrice480P := 0.08
	groupID := int64(126)

	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:    "video-request-123",
			ResponseID:   "video-request-123",
			Model:        "grok-imagine-video-1.5",
			BillingModel: "grok-imagine-video-1.5",
			// Pure video completion clears ImageCount (handler contract).
			ImageCount:           0,
			VideoCount:           1,
			VideoResolution:      VideoBillingResolution480P,
			VideoDurationSeconds: 1,
			Duration:             time.Second,
		},
		APIKey: &APIKey{
			ID:      10126,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:                   groupID,
				Platform:             PlatformGrok,
				RateMultiplier:       0.15,
				ImageRateIndependent: true,
				ImageRateMultiplier:  0.5,
				ImagePrice2K:         &imagePrice2K,
				VideoRateIndependent: true,
				VideoRateMultiplier:  0.25,
				VideoPrice480P:       &videoPrice480P,
			},
		},
		User:    &User{ID: 20126},
		Account: &Account{ID: 30126, Platform: PlatformGrok},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "grok-imagine-video-1.5", usageRepo.lastLog.Model)
	require.Equal(t, 0, usageRepo.lastLog.ImageCount)
	require.Nil(t, usageRepo.lastLog.ImageSize)
	require.InDelta(t, 0.08, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.02, usageRepo.lastLog.ActualCost, 1e-12)
	require.InDelta(t, 0.25, usageRepo.lastLog.RateMultiplier, 1e-12)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeVideo), *usageRepo.lastLog.BillingMode)
	require.Equal(t, 1, usageRepo.lastLog.VideoCount)
	require.NotNil(t, usageRepo.lastLog.VideoResolution)
	require.Equal(t, VideoBillingResolution480P, *usageRepo.lastLog.VideoResolution)
	require.NotNil(t, usageRepo.lastLog.VideoDurationSeconds)
	require.Equal(t, 1, *usageRepo.lastLog.VideoDurationSeconds)
}

func TestOpenAIGatewayServiceRecordUsage_GrokVideoUsesDefaultRateCard(t *testing.T) {
	groupID := int64(1261)
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:       "video-default-rate-card",
			ResponseID:      "video-default-rate-card",
			Model:           "grok-imagine-video-1.5",
			BillingModel:    "grok-imagine-video-1.5",
			ImageCount:      0,
			VideoCount:      1,
			VideoResolution: VideoBillingResolution720P,
			Duration:        time.Second,
		},
		APIKey: &APIKey{
			ID:      101261,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:             groupID,
				Platform:       PlatformGrok,
				RateMultiplier: 1,
			},
		},
		User:    &User{ID: 201261},
		Account: &Account{ID: 301261, Platform: PlatformGrok},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Nil(t, usageRepo.lastLog.ImageSize)
	// 结果未携带 duration 时按上游默认 8 秒计费：0.14 USD/s × 8s。
	require.InDelta(t, 0.14*8, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.14*8, usageRepo.lastLog.ActualCost, 1e-12)
	require.Equal(t, 0, usageRepo.lastLog.ImageCount)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeVideo), *usageRepo.lastLog.BillingMode)
	require.Equal(t, 1, usageRepo.lastLog.VideoCount)
	require.NotNil(t, usageRepo.lastLog.VideoDurationSeconds)
	require.Equal(t, VideoBillingDefaultDurationSeconds, *usageRepo.lastLog.VideoDurationSeconds)
}

func TestOpenAIGatewayServiceRecordUsage_GroupImagePriceOverridesChannelImagePrice(t *testing.T) {
	groupID := int64(127)
	channelPrice := 0.201
	groupImagePrice2K := 0.021
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	svc.resolver = newOpenAIImageChannelPricingResolverForTest(t, groupID, "grok-imagine-image-quality", channelPrice)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:    "resp_grok_image_group_price",
			Model:        "grok-imagine-image-quality",
			BillingModel: "grok-imagine-image-quality",
			ImageCount:   1,
			ImageSize:    ImageBillingSize2K,
			Duration:     time.Second,
		},
		APIKey: &APIKey{
			ID:      10127,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:                   groupID,
				Platform:             PlatformGrok,
				RateMultiplier:       1,
				ImageRateIndependent: true,
				ImageRateMultiplier:  1,
				ImagePrice2K:         &groupImagePrice2K,
			},
		},
		User:    &User{ID: 20127},
		Account: &Account{ID: 30127, Platform: PlatformGrok},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, 1, usageRepo.lastLog.ImageCount)
	require.Equal(t, ImageBillingSize2K, *usageRepo.lastLog.ImageSize)
	require.InDelta(t, 0.021, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.021, usageRepo.lastLog.ActualCost, 1e-12)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeImage), *usageRepo.lastLog.BillingMode)
}

func TestOpenAIGatewayServiceRecordUsage_GroupVideoPriceOverridesChannelImagePrice(t *testing.T) {
	groupID := int64(128)
	channelPrice := 0.201
	groupVideoPrice720P := 0.037
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	svc.resolver = newOpenAIImageChannelPricingResolverForTest(t, groupID, "grok-imagine-video", channelPrice)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:            "resp_grok_video_group_price",
			Model:                "grok-imagine-video",
			BillingModel:         "grok-imagine-video",
			ImageCount:           0,
			VideoCount:           1,
			VideoResolution:      VideoBillingResolution720P,
			VideoDurationSeconds: 1,
			Duration:             time.Second,
		},
		APIKey: &APIKey{
			ID:      10128,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:                   groupID,
				Platform:             PlatformGrok,
				RateMultiplier:       1,
				VideoRateIndependent: true,
				VideoRateMultiplier:  1,
				VideoPrice720P:       &groupVideoPrice720P,
			},
		},
		User:    &User{ID: 20128},
		Account: &Account{ID: 30128, Platform: PlatformGrok},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, 0, usageRepo.lastLog.ImageCount)
	require.Nil(t, usageRepo.lastLog.ImageSize)
	require.InDelta(t, 0.037, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.037, usageRepo.lastLog.ActualCost, 1e-12)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeVideo), *usageRepo.lastLog.BillingMode)
}

func TestOpenAIGatewayServiceRecordUsage_GroupVideoModelPriceOverridesFlatAndChannelPrice(t *testing.T) {
	groupID := int64(129)
	channelPrice := 0.201
	flatVideoPrice720P := 0.037
	modelVideoPrice720P := 0.123
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	svc.resolver = newOpenAIImageChannelPricingResolverForTest(t, groupID, "grok-imagine-video-1.5-preview", channelPrice)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:            "resp_grok_video_model_price",
			Model:                "grok-imagine-video-1.5-preview",
			BillingModel:         "grok-imagine-video-1.5-preview",
			ImageCount:           0,
			VideoCount:           1,
			VideoResolution:      VideoBillingResolution720P,
			VideoDurationSeconds: 2,
			Duration:             time.Second,
		},
		APIKey: &APIKey{
			ID:      10129,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:                   groupID,
				Platform:             PlatformGrok,
				RateMultiplier:       1,
				VideoRateIndependent: true,
				VideoRateMultiplier:  1,
				VideoPrice720P:       &flatVideoPrice720P,
				VideoModelPrices: map[string]map[string]float64{
					VideoPriceFamilyGrokImagineVideo15: {VideoBillingResolution720P: modelVideoPrice720P},
				},
			},
		},
		User:    &User{ID: 20129},
		Account: &Account{ID: 30129, Platform: PlatformGrok},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.InDelta(t, modelVideoPrice720P*2, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, modelVideoPrice720P*2, usageRepo.lastLog.ActualCost, 1e-12)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeVideo), *usageRepo.lastLog.BillingMode)
}

func TestOpenAIGatewayServiceRecordUsage_HydratesGroupImagePriceWhenAuthSnapshotOmitsIt(t *testing.T) {
	groupID := int64(130)
	groupImagePrice2K := 0.021
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	channelService := &ChannelService{groupRepo: &openAIMediaPriceGroupRepoStub{group: &Group{
		ID:             groupID,
		Platform:       PlatformGrok,
		RateMultiplier: 1,
		ImagePrice2K:   &groupImagePrice2K,
	}}}
	channelCache := newEmptyChannelCache()
	channelCache.loadedAt = time.Now()
	channelService.cache.Store(channelCache)
	svc.channelService = channelService
	refreshed := svc.apiKeyWithFreshGroupMediaPricing(context.Background(), &APIKey{GroupID: i64p(groupID), Group: &Group{ID: groupID}})
	require.NotNil(t, refreshed.Group.ImagePrice2K)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:    "resp_grok_image_hydrated_price",
			Model:        "grok-imagine-image-quality",
			BillingModel: "grok-imagine-image-quality",
			ImageCount:   1,
			ImageSize:    ImageBillingSize2K,
			Duration:     time.Second,
		},
		APIKey: &APIKey{
			ID:      10130,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:             groupID,
				Platform:       PlatformGrok,
				RateMultiplier: 1,
			},
		},
		User:    &User{ID: 20130},
		Account: &Account{ID: 30130, Platform: PlatformGrok},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.InDelta(t, 0.021, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.021, usageRepo.lastLog.ActualCost, 1e-12)
	require.Equal(t, string(BillingModeImage), *usageRepo.lastLog.BillingMode)
}

func TestOpenAIGatewayServiceRecordUsage_HydratesGroupVideoPriceWhenAuthSnapshotOmitsIt(t *testing.T) {
	groupID := int64(131)
	groupVideoPrice720P := 0.037
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	channelService := &ChannelService{groupRepo: &openAIMediaPriceGroupRepoStub{group: &Group{
		ID:             groupID,
		Platform:       PlatformGrok,
		RateMultiplier: 1,
		VideoPrice720P: &groupVideoPrice720P,
	}}}
	channelCache := newEmptyChannelCache()
	channelCache.loadedAt = time.Now()
	channelService.cache.Store(channelCache)
	svc.channelService = channelService
	refreshed := svc.apiKeyWithFreshGroupMediaPricing(context.Background(), &APIKey{GroupID: i64p(groupID), Group: &Group{ID: groupID}})
	require.NotNil(t, refreshed.Group.VideoPrice720P)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:            "resp_grok_video_hydrated_price",
			Model:                "grok-imagine-video",
			BillingModel:         "grok-imagine-video",
			ImageCount:           0,
			VideoCount:           1,
			VideoResolution:      VideoBillingResolution720P,
			VideoDurationSeconds: 1,
			Duration:             time.Second,
		},
		APIKey: &APIKey{
			ID:      10131,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:             groupID,
				Platform:       PlatformGrok,
				RateMultiplier: 1,
			},
		},
		User:    &User{ID: 20131},
		Account: &Account{ID: 30131, Platform: PlatformGrok},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Nil(t, usageRepo.lastLog.ImageSize)
	require.InDelta(t, 0.037, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.037, usageRepo.lastLog.ActualCost, 1e-12)
	require.Equal(t, string(BillingModeVideo), *usageRepo.lastLog.BillingMode)
}

// 视频请求命中渠道 token 计费时走 token 路径；此时行是 billing_mode='token'、image_count=1、
// image_size=NULL，必须携带 video_count>0 才能通过 usage_logs 的 image_size check 约束
// （迁移 172），否则整个计费事务会因约束违反而丢失。
func TestOpenAIGatewayServiceRecordUsage_GrokVideoWithTokenChannelPricingKeepsVideoMetadata(t *testing.T) {
	groupID := int64(132)
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	svc.resolver = newOpenAITokenImageChannelPricingResolverForTest(t, groupID, "grok-imagine-video")

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:            "resp_grok_video_token_channel",
			Model:                "grok-imagine-video",
			BillingModel:         "grok-imagine-video",
			ImageCount:           0,
			VideoCount:           1,
			VideoResolution:      VideoBillingResolution720P,
			VideoDurationSeconds: 5,
			Usage:                OpenAIUsage{InputTokens: 100, OutputTokens: 200},
			Duration:             time.Second,
		},
		APIKey: &APIKey{
			ID:      10132,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:             groupID,
				Platform:       PlatformGrok,
				RateMultiplier: 1,
			},
		},
		User:    &User{ID: 20132},
		Account: &Account{ID: 30132, Platform: PlatformGrok},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeToken), *usageRepo.lastLog.BillingMode)
	require.Nil(t, usageRepo.lastLog.ImageSize)
	require.Equal(t, 0, usageRepo.lastLog.ImageCount)
	require.Equal(t, 1, usageRepo.lastLog.VideoCount)
	require.NotNil(t, usageRepo.lastLog.VideoResolution)
	require.Equal(t, VideoBillingResolution720P, *usageRepo.lastLog.VideoResolution)
	require.NotNil(t, usageRepo.lastLog.VideoDurationSeconds)
	require.Equal(t, 5, *usageRepo.lastLog.VideoDurationSeconds)
}

func TestOpenAIGatewayServiceRecordUsage_ChannelImageBillingUsesImageCountAndSharedMultiplier(t *testing.T) {
	groupID := int64(123)
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	svc.resolver = newOpenAIImageChannelPricingResolverForTest(t, groupID, "gpt-image-2", 0.25)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:  "resp_image_channel_shared",
			Model:      "gpt-image-2",
			ImageCount: 3,
			ImageSize:  "1K",
			Duration:   time.Second,
		},
		APIKey: &APIKey{
			ID:      10123,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:                   groupID,
				RateMultiplier:       0.15,
				ImageRateIndependent: false,
				ImageRateMultiplier:  1,
			},
		},
		User:    &User{ID: 20123},
		Account: &Account{ID: 30123},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.InDelta(t, 0.75, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.1125, usageRepo.lastLog.ActualCost, 1e-12)
	require.InDelta(t, 0.15, usageRepo.lastLog.RateMultiplier, 1e-12)
	require.Equal(t, 3, usageRepo.lastLog.ImageCount)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeImage), *usageRepo.lastLog.BillingMode)
}

func TestOpenAIGatewayServiceRecordUsage_ChannelImageBillingUsesImageCountAndIndependentMultiplier(t *testing.T) {
	groupID := int64(124)
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	svc.resolver = newOpenAIImageChannelPricingResolverForTest(t, groupID, "gpt-image-2", 0.25)

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:  "resp_image_channel_independent",
			Model:      "gpt-image-2",
			ImageCount: 3,
			ImageSize:  "1K",
			Duration:   time.Second,
		},
		APIKey: &APIKey{
			ID:      10124,
			GroupID: i64p(groupID),
			Group: &Group{
				ID:                   groupID,
				RateMultiplier:       0.15,
				ImageRateIndependent: true,
				ImageRateMultiplier:  1,
			},
		},
		User:    &User{ID: 20124},
		Account: &Account{ID: 30124},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.InDelta(t, 0.75, usageRepo.lastLog.TotalCost, 1e-12)
	require.InDelta(t, 0.75, usageRepo.lastLog.ActualCost, 1e-12)
	require.InDelta(t, 1.0, usageRepo.lastLog.RateMultiplier, 1e-12)
	require.Equal(t, 3, usageRepo.lastLog.ImageCount)
	require.NotNil(t, usageRepo.lastLog.BillingMode)
	require.Equal(t, string(BillingModeImage), *usageRepo.lastLog.BillingMode)
}

func newCompositeKiroChannelPricingResolverForTest(t *testing.T, groupID int64, model string, creditUSDPerUnit float64) *ModelPricingResolver {
	t.Helper()
	cache := newEmptyChannelCache()
	cache.pricingByGroupModel[channelModelKey{groupID: groupID, platform: PlatformKiro, model: normalizeChannelPricingModelName(model)}] = &ChannelModelPricing{
		Platform:        PlatformKiro,
		Models:          []string{model},
		BillingMode:     BillingModeCredit,
		PerRequestPrice: &creditUSDPerUnit,
	}
	cache.channelByGroupID[groupID] = &Channel{ID: groupID, Status: StatusActive}
	cache.groupPlatform[groupID] = PlatformComposite
	cache.loadedAt = time.Now()
	cs := &ChannelService{}
	cs.cache.Store(cache)
	return NewModelPricingResolver(cs, NewBillingService(&config.Config{}, nil))
}

func newOpenAIImageChannelPricingResolverForTest(t *testing.T, groupID int64, model string, price float64) *ModelPricingResolver {
	t.Helper()
	return newChannelPricingResolverForTest(t, groupID, "", model, ChannelModelPricing{
		BillingMode:     BillingModeImage,
		PerRequestPrice: &price,
	})
}

func newChannelPricingResolverForTest(t *testing.T, groupID int64, platform, model string, pricing ChannelModelPricing) *ModelPricingResolver {
	t.Helper()
	cache := newEmptyChannelCache()
	pricing.Models = []string{model}
	cache.pricingByGroupModel[channelModelKey{groupID: groupID, platform: platform, model: normalizeChannelPricingModelName(model)}] = &pricing
	cache.channelByGroupID[groupID] = &Channel{ID: groupID, Status: StatusActive}
	cache.groupPlatform[groupID] = platform
	cache.loadedAt = time.Now()
	cs := &ChannelService{}
	cs.cache.Store(cache)
	return NewModelPricingResolver(cs, NewBillingService(&config.Config{}, nil))
}

func newOpenAITokenImageChannelPricingResolverForTest(t *testing.T, groupID int64, model string) *ModelPricingResolver {
	t.Helper()
	inputPrice := 3e-6
	outputPrice := 15e-6
	imageOutputPrice := 15e-6
	cache := newEmptyChannelCache()
	cache.pricingByGroupModel[channelModelKey{groupID: groupID, model: model}] = &ChannelModelPricing{
		BillingMode:      BillingModeToken,
		InputPrice:       &inputPrice,
		OutputPrice:      &outputPrice,
		ImageOutputPrice: &imageOutputPrice,
	}
	cache.channelByGroupID[groupID] = &Channel{ID: groupID, Status: StatusActive}
	cache.groupPlatform[groupID] = ""
	cache.loadedAt = time.Now()
	cs := &ChannelService{}
	cs.cache.Store(cache)
	return NewModelPricingResolver(cs, NewBillingService(&config.Config{}, nil))
}

func newOpenAITokenImageChannelPricingResolverWithTimeForTest(
	t *testing.T,
	groupID int64,
	model string,
	timePricing *ChannelTimePricing,
) *ModelPricingResolver {
	t.Helper()
	resolver := newOpenAITokenImageChannelPricingResolverForTest(t, groupID, model)
	cached, ok := resolver.channelService.cache.Load().(*channelCache)
	require.True(t, ok)
	cached.pricingByGroupModel[channelModelKey{groupID: groupID, model: model}].TimePricing = timePricing
	return resolver
}

type openAIMediaPriceGroupRepoStub struct {
	GroupRepository
	group *Group
	err   error
}

func (s *openAIMediaPriceGroupRepoStub) GetByIDLite(context.Context, int64) (*Group, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.group, nil
}

func TestGatewayServiceCalculateRecordUsageCost_ChannelImageBillingUsesImageCount(t *testing.T) {
	groupID := int64(126)
	billingService := NewBillingService(&config.Config{}, nil)
	svc := &GatewayService{
		billingService: billingService,
		resolver:       newOpenAIImageChannelPricingResolverForTest(t, groupID, "gemini-image", 0.25),
	}

	cost := svc.calculateRecordUsageCost(
		context.Background(),
		&ForwardResult{Model: "gemini-image", ImageCount: 2, ImageSize: "1K"},
		&APIKey{GroupID: i64p(groupID), Group: &Group{ID: groupID}},
		nil,
		"gemini-image",
		0.15,
		1.0,
		time.Time{},
	)

	require.NotNil(t, cost)
	require.Equal(t, string(BillingModeImage), cost.BillingMode)
	require.InDelta(t, 0.5, cost.TotalCost, 1e-12)
	require.InDelta(t, 0.5, cost.ActualCost, 1e-12)
}

func TestGatewayServiceCalculateRecordUsageCost_ChannelImageBillingUsesSizeTier(t *testing.T) {
	groupID := int64(127)
	defaultPrice := 0.10
	price4K := 0.40
	cache := newEmptyChannelCache()
	cache.pricingByGroupModel[channelModelKey{groupID: groupID, model: "gemini-image"}] = &ChannelModelPricing{
		BillingMode:     BillingModeImage,
		PerRequestPrice: &defaultPrice,
		Intervals: []PricingInterval{{
			TierLabel:       "4K",
			PerRequestPrice: &price4K,
		}},
	}
	cache.channelByGroupID[groupID] = &Channel{ID: groupID, Status: StatusActive}
	cache.loadedAt = time.Now()
	channelService := &ChannelService{}
	channelService.cache.Store(cache)

	svc := &GatewayService{
		billingService: NewBillingService(&config.Config{}, nil),
		resolver:       NewModelPricingResolver(channelService, NewBillingService(&config.Config{}, nil)),
	}

	cost := svc.calculateRecordUsageCost(
		context.Background(),
		&ForwardResult{Model: "gemini-image", ImageCount: 2, ImageSize: "4K"},
		&APIKey{GroupID: i64p(groupID), Group: &Group{ID: groupID}},
		nil,
		"gemini-image",
		1.0,
		1.0,
		time.Time{},
	)

	require.NotNil(t, cost)
	require.Equal(t, string(BillingModeImage), cost.BillingMode)
	require.InDelta(t, 0.80, cost.TotalCost, 1e-12)
	require.InDelta(t, 0.80, cost.ActualCost, 1e-12)
}

func TestGatewayServiceCalculateRecordUsageCost_GroupImagePriceOverridesChannelImagePrice(t *testing.T) {
	groupID := int64(129)
	channelPrice := 0.25
	groupImagePrice2K := 0.021

	svc := &GatewayService{
		billingService: NewBillingService(&config.Config{}, nil),
		resolver:       newOpenAIImageChannelPricingResolverForTest(t, groupID, "gemini-image", channelPrice),
	}

	cost := svc.calculateRecordUsageCost(
		context.Background(),
		&ForwardResult{Model: "gemini-image", ImageCount: 2, ImageSize: ImageBillingSize2K},
		&APIKey{
			GroupID: i64p(groupID),
			Group: &Group{
				ID:           groupID,
				ImagePrice2K: &groupImagePrice2K,
			},
		},
		nil,
		"gemini-image",
		1.0,
		1.0,
		time.Time{},
	)

	require.NotNil(t, cost)
	require.Equal(t, string(BillingModeImage), cost.BillingMode)
	require.InDelta(t, 0.042, cost.TotalCost, 1e-12)
	require.InDelta(t, 0.042, cost.ActualCost, 1e-12)
}

func TestRecordUsageKeepsCompactionSemanticFlagOrthogonalToTransport(t *testing.T) {
	logStub := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(logStub, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

	apiKey := &APIKey{ID: 20, UserID: 21, Group: &Group{RateMultiplier: 1}}
	require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		NativeCompactionV2: true,
		Result: &OpenAIForwardResult{
			Model:    "gpt-5",
			Stream:   true,
			Duration: time.Second,
			Usage:    OpenAIUsage{InputTokens: 100, OutputTokens: 10},
		},
		APIKey:  apiKey,
		User:    &User{ID: 21},
		Account: &Account{ID: 22},
	}))

	require.NotNil(t, logStub.lastLog)
	require.True(t, logStub.lastLog.Stream)
	require.True(t, logStub.lastLog.NativeCompactionV2)
	require.Equal(t, RequestTypeStream, RequestTypeFromLegacy(logStub.lastLog.Stream, logStub.lastLog.OpenAIWSMode))
}

func TestRecordUsageMarksCyberRequestType(t *testing.T) {
	logStub := &openAIRecordUsageLogRepoStub{inserted: true}
	userStub := &openAIRecordUsageUserRepoStub{}
	subStub := &openAIRecordUsageSubRepoStub{}
	rateStub := &openAIUserGroupRateRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(logStub, userStub, subStub, rateStub)

	in := &OpenAIRecordUsageInput{
		CyberBlocked:       true,
		NativeCompactionV2: true,
		Result: &OpenAIForwardResult{
			Model:    "gpt-5",
			Duration: time.Second,
			Usage:    OpenAIUsage{InputTokens: 100, OutputTokens: 0},
		},
		APIKey:  &APIKey{ID: 2, Group: &Group{RateMultiplier: 1}},
		User:    &User{ID: 1},
		Account: &Account{ID: 3},
	}
	require.NoError(t, svc.RecordUsage(context.Background(), in))
	require.NotNil(t, logStub.lastLog)
	require.Equal(t, RequestTypeCyberBlocked, logStub.lastLog.RequestType)
	require.True(t, logStub.lastLog.NativeCompactionV2)
	require.Equal(t, 100, logStub.lastLog.InputTokens, "计费 token 不变(正常计费)")
}

func TestGatewayServiceCalculateRecordUsageCost_ChannelImageBillingNormalizesMissingSizeTier(t *testing.T) {
	groupID := int64(128)
	defaultPrice := 0.10
	price2K := 0.22
	cache := newEmptyChannelCache()
	cache.pricingByGroupModel[channelModelKey{groupID: groupID, model: "gemini-image"}] = &ChannelModelPricing{
		BillingMode:     BillingModeImage,
		PerRequestPrice: &defaultPrice,
		Intervals: []PricingInterval{{
			TierLabel:       "2K",
			PerRequestPrice: &price2K,
		}},
	}
	cache.channelByGroupID[groupID] = &Channel{ID: groupID, Status: StatusActive}
	cache.loadedAt = time.Now()
	channelService := &ChannelService{}
	channelService.cache.Store(cache)

	svc := &GatewayService{
		billingService: NewBillingService(&config.Config{}, nil),
		resolver:       NewModelPricingResolver(channelService, NewBillingService(&config.Config{}, nil)),
	}

	cost := svc.calculateRecordUsageCost(
		context.Background(),
		&ForwardResult{Model: "gemini-image", ImageCount: 2, ImageSize: ""},
		&APIKey{GroupID: i64p(groupID), Group: &Group{ID: groupID}},
		&Account{ID: 42, Platform: PlatformGemini},
		"gemini-image",
		1.0,
		1.0,
		time.Time{},
	)

	require.NotNil(t, cost)
	require.Equal(t, string(BillingModeImage), cost.BillingMode)
	require.InDelta(t, 0.44, cost.TotalCost, 1e-12)
	require.InDelta(t, 0.44, cost.ActualCost, 1e-12)
}

func TestOpenAIGatewayServiceRecordUsage_ServiceTierDowngradedByUpstreamResponse(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	serviceTier := "priority"
	usage := OpenAIUsage{InputTokens: 100, OutputTokens: 50}

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:                   "resp_service_tier_downgraded",
			ServiceTier:                 &serviceTier,
			UpstreamResponseServiceTier: "default",
			Usage:                       usage,
			Model:                       "gpt-5.4",
			Duration:                    time.Second,
		},
		APIKey:  &APIKey{ID: 1017},
		User:    &User{ID: 2017},
		Account: &Account{ID: 3017, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.ServiceTier)
	require.Equal(t, "default", *usageRepo.lastLog.ServiceTier, "usage log must record the tier actually billed")

	baseCost, calcErr := svc.billingService.CalculateCost("gpt-5.4", UsageTokens{InputTokens: 100, OutputTokens: 50}, 1.0)
	require.NoError(t, calcErr)
	require.InDelta(t, baseCost.TotalCost, usageRepo.lastLog.TotalCost, 1e-10, "a request served at default must not pay the priority price")
}

func TestOpenAIGatewayServiceRecordUsage_CodexDefaultEchoKeepsFastBilling(t *testing.T) {
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeSetupToken} {
		t.Run(accountType, func(t *testing.T) {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			svc := newOpenAIRecordUsageServiceForTest(
				usageRepo,
				&openAIRecordUsageUserRepoStub{},
				&openAIRecordUsageSubRepoStub{},
				nil,
			)
			serviceTier := "priority"
			tokens := UsageTokens{InputTokens: 100, OutputTokens: 50}

			err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{
					RequestID:                   "resp_codex_default_echo",
					ServiceTier:                 &serviceTier,
					UpstreamResponseServiceTier: "default",
					Usage:                       OpenAIUsage{InputTokens: tokens.InputTokens, OutputTokens: tokens.OutputTokens},
					Model:                       "gpt-5.6-sol",
					Duration:                    time.Second,
				},
				APIKey:  &APIKey{ID: 1019},
				User:    &User{ID: 2019},
				Account: &Account{ID: 3019, Platform: PlatformOpenAI, Type: accountType},
			})

			require.NoError(t, err)
			require.NotNil(t, usageRepo.lastLog)
			require.NotNil(t, usageRepo.lastLog.ServiceTier)
			require.Equal(t, "priority", *usageRepo.lastLog.ServiceTier)

			fastCost, calcErr := svc.billingService.CalculateCostWithServiceTier("gpt-5.6-sol", tokens, 1.0, "priority")
			require.NoError(t, calcErr)
			require.InDelta(t, fastCost.TotalCost, usageRepo.lastLog.TotalCost, 1e-10)
		})
	}
}

func TestOpenAIGatewayServiceRecordUsage_ShadowUsesParentCredentialTierContract(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(
		usageRepo,
		&openAIRecordUsageUserRepoStub{},
		&openAIRecordUsageSubRepoStub{},
		nil,
	)
	parentID := int64(9001)
	accountRepo := &openAIRecordUsageAccountRepoStub{account: &Account{
		ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
	}}
	svc.accountRepo = accountRepo
	serviceTier := "priority"
	tokens := UsageTokens{InputTokens: 100, OutputTokens: 50}

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:                   "resp_shadow_codex_default_echo",
			ServiceTier:                 &serviceTier,
			UpstreamResponseServiceTier: "default",
			Usage:                       OpenAIUsage{InputTokens: tokens.InputTokens, OutputTokens: tokens.OutputTokens},
			Model:                       "gpt-5.6-sol",
			Duration:                    time.Second,
		},
		APIKey: &APIKey{ID: 1020},
		User:   &User{ID: 2020},
		Account: &Account{
			ID: 3020, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
			ParentAccountID: &parentID,
		},
	})

	require.NoError(t, err)
	require.Equal(t, 1, accountRepo.calls)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.ServiceTier)
	require.Equal(t, "priority", *usageRepo.lastLog.ServiceTier)

	fastCost, calcErr := svc.billingService.CalculateCostWithServiceTier("gpt-5.6-sol", tokens, 1.0, "priority")
	require.NoError(t, calcErr)
	require.InDelta(t, fastCost.TotalCost, usageRepo.lastLog.TotalCost, 1e-10)
}

func TestOpenAIGatewayServiceRecordUsage_FreeOpenAIFastChargesStandard(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(
		usageRepo,
		&openAIRecordUsageUserRepoStub{},
		&openAIRecordUsageSubRepoStub{},
		nil,
	)
	svc.resolver = NewModelPricingResolver(nil, svc.billingService)
	groupID := int64(77)
	serviceTier := "priority"
	tokens := UsageTokens{InputTokens: 100, OutputTokens: 50}
	inputPrice := 0.001
	outputPrice := 0.002
	fastMultiplier := 3.0
	apiKey := &APIKey{
		ID:      1020,
		GroupID: &groupID,
		Group: &Group{
			ID: groupID, Platform: PlatformOpenAI, Status: StatusActive,
			Hydrated: true, RateMultiplier: 0.5, FreeOpenAIFast: true,
			ModelPricing: []ChannelModelPricing{{
				Models:         []string{"gpt-5.6-sol"},
				BillingMode:    BillingModeToken,
				InputPrice:     &inputPrice,
				OutputPrice:    &outputPrice,
				FastMultiplier: &fastMultiplier,
			}},
		},
	}

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:                   "resp_free_fast",
			ServiceTier:                 &serviceTier,
			UpstreamResponseServiceTier: "default",
			Usage:                       OpenAIUsage{InputTokens: tokens.InputTokens, OutputTokens: tokens.OutputTokens},
			Model:                       "gpt-5.6-sol",
			Duration:                    time.Second,
		},
		APIKey:  apiKey,
		User:    &User{ID: 2020},
		Account: &Account{ID: 3020, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.NotNil(t, usageRepo.lastLog.ServiceTier)
	require.Equal(t, "priority", *usageRepo.lastLog.ServiceTier)
	require.InDelta(t, 0.5, usageRepo.lastLog.RateMultiplier, 1e-12)

	standardTotal := float64(tokens.InputTokens)*inputPrice + float64(tokens.OutputTokens)*outputPrice
	require.InDelta(t, standardTotal*fastMultiplier, usageRepo.lastLog.TotalCost, 1e-10)
	require.InDelta(t, standardTotal*0.5, usageRepo.lastLog.ActualCost, 1e-10)
}

func TestOpenAIGatewayServiceRecordUsage_FreeOpenAIFastMissingPricingRecordsZeroCostUsageLog(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(
		usageRepo,
		&openAIRecordUsageUserRepoStub{},
		&openAIRecordUsageSubRepoStub{},
		nil,
	)
	svc.resolver = NewModelPricingResolver(nil, svc.billingService)
	groupID := int64(78)
	serviceTier := "priority"
	apiKey := &APIKey{
		ID:      1021,
		GroupID: &groupID,
		Group: &Group{
			ID: groupID, Platform: PlatformOpenAI, Status: StatusActive,
			Hydrated: true, RateMultiplier: 1, FreeOpenAIFast: true,
		},
	}

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:   "resp_free_fast_missing_pricing",
			ServiceTier: &serviceTier,
			Usage:       OpenAIUsage{InputTokens: 1200, OutputTokens: 300},
			Model:       "pricing-missing-test-model",
			Duration:    time.Second,
		},
		APIKey:  apiKey,
		User:    &User{ID: 2021},
		Account: &Account{ID: 3021, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
	})

	require.NoError(t, err)
	require.Equal(t, 1, usageRepo.calls)
	require.NotNil(t, usageRepo.lastLog)
	require.Equal(t, "resp_free_fast_missing_pricing", usageRepo.lastLog.RequestID)
	require.Equal(t, 1200, usageRepo.lastLog.InputTokens)
	require.Equal(t, 300, usageRepo.lastLog.OutputTokens)
	require.NotNil(t, usageRepo.lastLog.ServiceTier)
	require.Equal(t, "priority", *usageRepo.lastLog.ServiceTier)
	require.Zero(t, usageRepo.lastLog.TotalCost)
	require.Zero(t, usageRepo.lastLog.ActualCost)
}

func TestGroupBillsOpenAIFastAtStandardRequiresOpenAIAccount(t *testing.T) {
	apiKey := &APIKey{Group: &Group{Platform: PlatformComposite, FreeOpenAIFast: true}}

	require.True(t, groupBillsOpenAIFastAtStandard(
		apiKey,
		&Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth},
		"priority",
	))
	require.False(t, groupBillsOpenAIFastAtStandard(
		apiKey,
		&Account{Platform: PlatformGrok, Type: AccountTypeAPIKey},
		"priority",
	))
}

// "免费 Fast" 只把 priority 降到 Standard 价；Ultrafast 是独立的更高档位，
// 分组强制 Ultrafast 时仍按 Ultrafast 计费。
func TestGroupBillsOpenAIFastAtStandardExcludesUltrafast(t *testing.T) {
	apiKey := &APIKey{Group: &Group{Platform: PlatformOpenAI, FreeOpenAIFast: true, ForceOpenAIUltrafast: true}}

	require.False(t, groupBillsOpenAIFastAtStandard(
		apiKey,
		&Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth},
		OpenAIFastTierUltrafast,
	))
}

func TestOpenAIGatewayServiceRecordUsage_ServiceTierNeverRaisedByUpstreamResponse(t *testing.T) {
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	subRepo := &openAIRecordUsageSubRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)
	usage := OpenAIUsage{InputTokens: 100, OutputTokens: 50}

	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:                   "resp_service_tier_not_raised",
			UpstreamResponseServiceTier: "priority",
			Usage:                       usage,
			Model:                       "gpt-5.4",
			Duration:                    time.Second,
		},
		APIKey:  &APIKey{ID: 1018},
		User:    &User{ID: 2018},
		Account: &Account{ID: 3018, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
	})

	require.NoError(t, err)
	require.NotNil(t, usageRepo.lastLog)
	require.Nil(t, usageRepo.lastLog.ServiceTier)

	baseCost, calcErr := svc.billingService.CalculateCost("gpt-5.4", UsageTokens{InputTokens: 100, OutputTokens: 50}, 1.0)
	require.NoError(t, calcErr)
	require.InDelta(t, baseCost.TotalCost, usageRepo.lastLog.TotalCost, 1e-10)
}

func TestOpenAIGatewayServiceRecordUsage_ImageBillingUsesSizeParameterTier(t *testing.T) {
	price2K := 0.15
	price4K := 0.30
	groupID := int64(13)

	for _, tc := range []struct {
		name      string
		imageSize string
		wantCost  float64
	}{
		{name: "maps 1792x1024 to 2K", imageSize: "1792*1024", wantCost: 0.15},
		{name: "maps 1152x2048 to 2K", imageSize: "1152x2048", wantCost: 0.15},
		{name: "maps 2048x2048 to 2K", imageSize: "2048x2048", wantCost: 0.15},
		{name: "maps 4096x4096 to 4K", imageSize: "4096x4096", wantCost: 0.30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			userRepo := &openAIRecordUsageUserRepoStub{}
			subRepo := &openAIRecordUsageSubRepoStub{}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, subRepo, nil)

			err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{
					RequestID:  "resp_image_size_tier_" + tc.imageSize,
					Model:      "gpt-image-2",
					ImageCount: 1,
					ImageSize:  tc.imageSize,
					Duration:   time.Second,
				},
				APIKey: &APIKey{
					ID:      1009,
					GroupID: i64p(groupID),
					Group: &Group{
						ID:             groupID,
						RateMultiplier: 1.0,
						ImagePrice2K:   &price2K,
						ImagePrice4K:   &price4K,
					},
				},
				User:    &User{ID: 2009},
				Account: &Account{ID: 3009},
			})

			require.NoError(t, err)
			require.NotNil(t, usageRepo.lastLog)
			require.InDelta(t, tc.wantCost, usageRepo.lastLog.TotalCost, 1e-12)
			require.InDelta(t, tc.wantCost, usageRepo.lastLog.ActualCost, 1e-12)
		})
	}
}

const openAIRecordUsageSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><rect width="16" height="16" fill="black"/></svg>`

func openAIWebSVGRecordUsageTaskForTest(t *testing.T, svc *OpenAIGatewayService, protocol OpenAIImageProtocol, model, toolModel string, stream bool) (*OpenAIImageTask, *gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	body := map[string]any{"model": model, "output_format": "svg", "stream": stream}
	endpoint := openAIImagesGenerationsEndpoint
	switch protocol {
	case OpenAIImageProtocolImages:
		body["prompt"] = "draw a vector square"
	case OpenAIImageProtocolResponses:
		endpoint = "/v1/responses"
		body["input"] = "draw a vector square"
		tool := map[string]any{"type": "image_generation", "output_format": "svg"}
		if toolModel != "" {
			tool["model"] = toolModel
		}
		body["tools"] = []any{tool}
		delete(body, "output_format")
	case OpenAIImageProtocolChatCompletions:
		endpoint = "/v1/chat/completions"
		body["messages"] = []any{map[string]any{"role": "user", "content": "draw a vector square"}}
		body["stream_options"] = map[string]any{"include_usage": true}
	default:
		t.Fatalf("unexpected image billing protocol %q", protocol)
	}
	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(encoded))
	c.Request.Header.Set("Content-Type", "application/json")
	var task *OpenAIImageTask
	switch protocol {
	case OpenAIImageProtocolImages:
		var parsed *OpenAIImagesRequest
		parsed, err = svc.ParseOpenAIImagesRequest(c, encoded)
		require.NoError(t, err)
		task, err = OpenAIImagesRequestToTask(parsed, encoded)
	case OpenAIImageProtocolResponses:
		task, err = ParseOpenAIResponsesImageTask(encoded)
	case OpenAIImageProtocolChatCompletions:
		task, err = ParseOpenAIChatCompletionsImageTask(encoded)
	}
	require.NoError(t, err)
	return task, c, recorder
}

func mockOpenAIWebSVGRecordUsageForTest(t *testing.T, svc *OpenAIGatewayService, text string, usage map[string]any, artifacts ...OpenAIImageArtifact) *int {
	t.Helper()
	repo := newOpenAIImageBackendModelMappingRepoStub()
	repo.values[SettingKeyOpenAIWebBackendModelMapping] = `{"default_model":"gpt-5.5","model_mapping":{"gpt-5.4":"gpt-5.5"}}`
	svc.settingService = NewSettingService(repo, &config.Config{})
	posts := new(int)
	client := newOpenAIImageTestReqClient(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case openAIChatGPTStartURL:
			return newOpenAIImageTestHTTPResponse(r, http.StatusOK, nil, nil), nil
		case openAIChatGPTChatRequirementsURL:
			return newOpenAIImageTestHTTPResponse(r, http.StatusOK, nil, []byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`)), nil
		case openAIChatGPTConversationInitURL:
			return newOpenAIImageTestHTTPResponse(r, http.StatusOK, nil, []byte(`{}`)), nil
		case openAIChatGPTConversationPrepareURL, openAIChatGPTConversationURL:
			payload, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.Equal(t, "gpt-5.5", gjson.GetBytes(payload, "model").String())
			if len(artifacts) == 0 {
				require.False(t, gjson.GetBytes(payload, "system_hints").Exists())
			}
			if r.URL.String() == openAIChatGPTConversationPrepareURL {
				return newOpenAIImageTestHTTPResponse(r, http.StatusOK, nil, []byte(`{"conduit_token":"conduit"}`)), nil
			}
			(*posts)++
			userID := gjson.GetBytes(payload, "messages.0.id").String()
			event := map[string]any{
				"conversation_id": "conv_svg_usage", "parent_id": userID,
				"message": map[string]any{
					"id": "assistant_svg_usage", "author": map[string]any{"role": "assistant"}, "channel": "final", "end_turn": true,
					"metadata": map[string]any{"model_slug": "gpt-5.6"},
					"content":  map[string]any{"content_type": "text", "parts": []string{text}},
				},
			}
			if len(artifacts) > 0 {
				artifact := artifacts[0]
				event["message"].(map[string]any)["content"] = map[string]any{
					"content_type": "multimodal_text", "parts": []any{map[string]any{"b64_json": artifact.B64JSON, "mime_type": artifact.MIMEType}},
				}
			}
			if usage != nil {
				event["usage"] = usage
			}
			encoded, err := json.Marshal(event)
			require.NoError(t, err)
			// A repeated terminal snapshot must not add a second generation or usage charge.
			sse := fmt.Sprintf("data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", encoded, encoded)
			return newOpenAIImageTestHTTPResponse(r, http.StatusOK, http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_svg_usage"}}, []byte(sse)), nil
		default:
			t.Fatalf("unexpected SVG billing request %s %s", r.Method, r.URL.String())
			return nil, fmt.Errorf("unexpected SVG billing request")
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(string) (*req.Client, error) { return client, nil })
	return posts
}

func openAIWebSVGRecordUsageForTest() map[string]any {
	return map[string]any{
		"input_tokens": 100, "output_tokens": 8,
		"input_tokens_details":  map[string]any{"text_tokens": 100, "cached_tokens": 13, "cache_write_tokens": 7},
		"output_tokens_details": map[string]any{"text_tokens": 8},
	}
}

func openAIWebSVGRecordUsageGroupForTest(mode BillingMode, model string) *Group {
	enabled := true
	return &Group{
		ID: 195, RateMultiplier: 1.5, ImageCountBilling: true,
		ImageRateIndependent: true, ImageRateMultiplier: 7, ImagePrice1K: floatPtr(9),
		Extra: domain.GroupExtra{ImageTokenBillingEnabled: &enabled},
		ModelPricing: []ChannelModelPricing{
			{Models: []string{model}, BillingMode: mode,
				InputPrice: floatPtr(2e-6), OutputPrice: floatPtr(5e-6), CacheReadPrice: floatPtr(0.25e-6), CacheWritePrice: floatPtr(3e-6),
				ImageInputPrice: floatPtr(0.02), ImageOutputPrice: floatPtr(0.05), PerRequestPrice: floatPtr(0.03)},
			{Models: []string{"*"}, BillingMode: BillingModeToken, InputPrice: floatPtr(0.5), OutputPrice: floatPtr(0.5)},
		},
	}
}

func TestOpenAIGatewayServiceRecordUsage_WebBackendSVGTextPricing(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		protocol                 OpenAIImageProtocol
		model, toolModel, billed string
	}{
		{"images", OpenAIImageProtocolImages, "gpt-5.4", "", "gpt-5.4"},
		{"responses_tool_model", OpenAIImageProtocolResponses, "gpt-5.6", "gpt-5.4", "gpt-5.4"},
		{"responses_top_model", OpenAIImageProtocolResponses, "gpt-5.4", "", "gpt-5.4"},
		{"chat", OpenAIImageProtocolChatCompletions, "gpt-5.4", "", "gpt-5.4"},
		{"auto_uses_mapped_text_model", OpenAIImageProtocolImages, "auto", "", "gpt-5.5"},
	} {
		for _, stream := range []bool{false, true} {
			for _, mode := range []BillingMode{BillingModeToken, BillingModePerRequest} {
				t.Run(fmt.Sprintf("%s/stream_%t/%s", tc.name, stream, mode), func(t *testing.T) {
					logs := &openAIRecordUsageLogRepoStub{inserted: true}
					users := &openAIRecordUsageUserRepoStub{}
					svc := newOpenAIRecordUsageServiceForTest(logs, users, &openAIRecordUsageSubRepoStub{}, nil)
					svc.resolver = NewModelPricingResolver(nil, svc.billingService)
					posts := mockOpenAIWebSVGRecordUsageForTest(t, svc, openAIRecordUsageSVG, openAIWebSVGRecordUsageForTest())
					task, c, recorder := openAIWebSVGRecordUsageTaskForTest(t, svc, tc.protocol, tc.model, tc.toolModel, stream)
					account := testOpenAIImageBackendAccount()
					result, err := svc.ForwardOpenAIImageByRoute(c.Request.Context(), c, account, task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolBackend, Downstream: tc.protocol}, "")
					require.NoError(t, err)
					require.NotNil(t, result)
					require.Equal(t, 1, *posts)
					require.Equal(t, 1, result.ImageCount)
					require.Equal(t, tc.model, result.Model)
					require.Equal(t, tc.billed, result.BillingModel)
					require.Equal(t, "gpt-5.5", result.UpstreamModel)
					require.Equal(t, "gpt-5.6", result.UpstreamResponseModel)
					require.Equal(t, OpenAIUsage{InputTokens: 100, OutputTokens: 8, TextInputTokens: 100, TextOutputTokens: 8, CacheReadInputTokens: 13, CacheCreationInputTokens: 7}, result.Usage)
					require.True(t, HasOpenAIWebBackendMeasuredUsage(result))
					require.Contains(t, recorder.Body.String(), base64.StdEncoding.EncodeToString([]byte(openAIRecordUsageSVG)))
					if stream {
						require.Equal(t, 1, strings.Count(recorder.Body.String(), "data: [DONE]"))
					}
					group := openAIWebSVGRecordUsageGroupForTest(mode, tc.billed)
					err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
						Result: result, APIKey: &APIKey{ID: 1950, GroupID: &group.ID, Group: group}, User: &User{ID: 1951}, Account: account,
						ChannelUsageFields: ChannelUsageFields{OriginalModel: tc.model}, InboundEndpoint: c.Request.URL.Path, UpstreamEndpoint: result.UpstreamEndpoint,
					})
					require.NoError(t, err)
					billing := svc.usageBillingRepo.(*openAIRecordUsageBillingRepoStub)
					require.Equal(t, 1, billing.calls)
					require.Equal(t, 1, logs.calls)
					require.Equal(t, 1, users.deductCalls)
					log := logs.lastLog
					require.NotNil(t, log)
					require.Equal(t, string(mode), *log.BillingMode)
					require.Equal(t, 1, log.ImageCount)
					require.Equal(t, 80, log.InputTokens)
					require.Equal(t, 8, log.OutputTokens)
					require.Equal(t, 13, log.CacheReadTokens)
					require.Equal(t, 7, log.CacheCreationTokens)
					require.Zero(t, log.ImageInputTokens)
					require.Zero(t, log.ImageOutputTokens)
					require.Zero(t, log.ImageInputCost)
					require.Zero(t, log.ImageOutputCost)
					require.Equal(t, tc.model, log.RequestedModel)
					require.Equal(t, "gpt-5.5", *log.UpstreamModel)
					require.Equal(t, "gpt-5.6", *log.UpstreamResponseModel)
					require.InDelta(t, 1.5, log.RateMultiplier, 1e-12)
					want := 80*2e-6 + 8*5e-6 + 13*0.25e-6 + 7*3e-6
					if mode == BillingModePerRequest {
						want = 0.03
					} else {
						require.InDelta(t, 80*2e-6, log.InputCost, 1e-12)
						require.InDelta(t, 8*5e-6, log.OutputCost, 1e-12)
						require.InDelta(t, 13*0.25e-6, log.CacheReadCost, 1e-12)
						require.InDelta(t, 7*3e-6, log.CacheCreationCost, 1e-12)
					}
					require.InDelta(t, want, log.TotalCost, 1e-12)
					settled := QuantizeUsageBillingAmount(want * 1.5)
					require.Equal(t, settled, log.ActualCost)
					require.Equal(t, settled, users.lastAmount)
					require.Equal(t, settled, billing.lastCmd.ActualCost)
				})
			}
		}
	}
}

func TestOpenAIGatewayServiceRecordUsage_WebBackendSVGFailureUsage(t *testing.T) {
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses, OpenAIImageProtocolChatCompletions} {
		for _, measured := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/measured_%t", protocol, measured), func(t *testing.T) {
				logs := &openAIRecordUsageLogRepoStub{inserted: true}
				users := &openAIRecordUsageUserRepoStub{}
				svc := newOpenAIRecordUsageServiceForTest(logs, users, &openAIRecordUsageSubRepoStub{}, nil)
				svc.resolver = NewModelPricingResolver(nil, svc.billingService)
				var usage map[string]any
				if measured {
					usage = openAIWebSVGRecordUsageForTest()
				}
				posts := mockOpenAIWebSVGRecordUsageForTest(t, svc, `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`, usage)
				task, c, _ := openAIWebSVGRecordUsageTaskForTest(t, svc, protocol, "gpt-5.4", "", false)
				account := testOpenAIImageBackendAccount()
				result, err := svc.ForwardOpenAIImageByRoute(c.Request.Context(), c, account, task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolBackend, Downstream: protocol}, "")
				require.Error(t, err)
				require.NotNil(t, result, "the irreversible result prevents a new generation even without usage")
				require.Equal(t, 1, *posts)
				require.Zero(t, result.ImageCount)
				require.False(t, result.BillableFailure)
				require.Equal(t, "gpt-5.4", result.BillingModel)
				require.Equal(t, measured, HasOpenAIWebBackendMeasuredUsage(result))
				if !measured {
					require.Equal(t, OpenAIUsage{}, result.Usage)
					require.Zero(t, logs.calls)
					require.Zero(t, svc.usageBillingRepo.(*openAIRecordUsageBillingRepoStub).calls)
					require.Zero(t, users.deductCalls)
					// Handlers must not submit this failure for per-request billing.
					// A direct token-mode record below also remains a zero-cost fact.
				}
				group := openAIWebSVGRecordUsageGroupForTest(BillingModeToken, "gpt-5.4")
				err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
					Result: result, APIKey: &APIKey{ID: 1960, GroupID: &group.ID, Group: group}, User: &User{ID: 1961}, Account: account,
				})
				require.NoError(t, err)
				require.Equal(t, 1, svc.usageBillingRepo.(*openAIRecordUsageBillingRepoStub).calls)
				require.Equal(t, 1, logs.calls)
				require.Equal(t, string(BillingModeToken), *logs.lastLog.BillingMode)
				require.Zero(t, logs.lastLog.ImageCount)
				require.Zero(t, logs.lastLog.ImageInputTokens)
				require.Zero(t, logs.lastLog.ImageOutputTokens)
				require.Zero(t, logs.lastLog.ImageOutputCost)
				if measured {
					want := 80*2e-6 + 8*5e-6 + 13*0.25e-6 + 7*3e-6
					require.Equal(t, 80, logs.lastLog.InputTokens)
					require.Equal(t, 8, logs.lastLog.OutputTokens)
					require.Equal(t, 13, logs.lastLog.CacheReadTokens)
					require.Equal(t, 7, logs.lastLog.CacheCreationTokens)
					require.InDelta(t, want, logs.lastLog.TotalCost, 1e-12)
					require.Equal(t, QuantizeUsageBillingAmount(want*1.5), users.lastAmount)
					require.Equal(t, 1, users.deductCalls)
				} else {
					require.Zero(t, logs.lastLog.TotalTokens())
					require.Zero(t, logs.lastLog.TotalCost)
					require.Zero(t, logs.lastLog.ActualCost)
					require.Zero(t, users.deductCalls)
				}
			})
		}
	}
}

func openAIRecordUsagePNGForTest(t *testing.T) []byte {
	t.Helper()
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	return encoded.Bytes()
}

func openAIRecordUsageAnimatedGIFForTest(t *testing.T) []byte {
	t.Helper()
	palette := color.Palette{color.Black, color.White}
	first := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
	second := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
	second.SetColorIndex(1, 1, 1)
	var animation bytes.Buffer
	require.NoError(t, gif.EncodeAll(&animation, &gif.GIF{Image: []*image.Paletted{first, second}, Delay: []int{8, 12}}))
	return animation.Bytes()
}

func TestOpenAIGatewayServiceRecordUsage_NativeImageFormatsKeepImagePricing(t *testing.T) {
	animation := openAIRecordUsageAnimatedGIFForTest(t)
	for _, format := range []string{"svg", "gif", "png"} {
		for _, countBilling := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/count_%t", format, countBilling), func(t *testing.T) {
				encoded := base64.StdEncoding.EncodeToString(openAIRecordUsagePNGForTest(t))
				if format == "svg" {
					encoded = base64.StdEncoding.EncodeToString([]byte(openAIRecordUsageSVG))
				} else if format == "gif" {
					encoded = base64.StdEncoding.EncodeToString(animation)
				}
				usage := openAIWebSVGRecordUsageForTest()
				usage["input_tokens_details"].(map[string]any)["text_tokens"] = 80
				usage["input_tokens_details"].(map[string]any)["image_tokens"] = 20
				usage["output_tokens_details"] = map[string]any{"text_tokens": 0, "image_tokens": 8}
				artifact := map[string]any{"b64_json": encoded}
				if format == "svg" {
					artifact["size"] = "16x16"
				}
				body, err := json.Marshal(map[string]any{"data": []any{artifact}, "usage": usage})
				require.NoError(t, err)
				upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req_native_image_usage"}}, Body: io.NopCloser(bytes.NewReader(body))}}
				logs := &openAIRecordUsageLogRepoStub{inserted: true}
				users := &openAIRecordUsageUserRepoStub{}
				svc := newOpenAIRecordUsageServiceForTest(logs, users, &openAIRecordUsageSubRepoStub{}, nil)
				svc.httpUpstream = upstream
				svc.resolver = NewModelPricingResolver(nil, svc.billingService)
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
				task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", N: 1, Size: "1024x1024", ExplicitSize: true, OutputFormat: format, ResponseFormat: "b64_json"}
				account := testOpenAIImageImagesAPIKeyAccount(nil)
				result, err := svc.ForwardOpenAIImageByRoute(c.Request.Context(), c, account, task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolImages, Downstream: OpenAIImageProtocolImages}, "")
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Len(t, upstream.requests, 1)
				require.Equal(t, 1, result.ImageCount)
				require.True(t, hasTrustedImageTokenUsage(result))
				require.False(t, HasOpenAIWebBackendMeasuredUsage(result))
				require.Contains(t, recorder.Body.String(), encoded)
				if format == "svg" {
					require.Equal(t, []string{"16x16"}, result.ImageOutputSizes)
				}
				group := openAIWebSVGRecordUsageGroupForTest(BillingModeToken, "gpt-image-2")
				group.ImageCountBilling = countBilling
				err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
					Result: result, APIKey: &APIKey{ID: 1970, GroupID: &group.ID, Group: group}, User: &User{ID: 1971}, Account: account,
				})
				require.NoError(t, err)
				require.Equal(t, 1, logs.calls)
				require.Equal(t, 1, svc.usageBillingRepo.(*openAIRecordUsageBillingRepoStub).calls)
				require.Equal(t, 1, users.deductCalls)
				require.Equal(t, 1, logs.lastLog.ImageCount)
				if countBilling {
					require.Equal(t, ImageBillingSize1K, *logs.lastLog.ImageSize)
					require.Equal(t, string(BillingModeImage), *logs.lastLog.BillingMode)
					require.InDelta(t, 9, logs.lastLog.TotalCost, 1e-12)
					require.InDelta(t, 9*7, users.lastAmount, 1e-12)
				} else {
					// The existing cache allocator removes reads from text first,
					// then reconciles cache writes against the image input bucket.
					require.Equal(t, 67, logs.lastLog.TextInputTokens)
					require.Equal(t, 13, logs.lastLog.ImageInputTokens)
					want := 67*2e-6 + 13*0.02 + 8*0.05 + 13*0.25e-6 + 7*3e-6
					require.Equal(t, string(BillingModeToken), *logs.lastLog.BillingMode)
					require.InDelta(t, want, logs.lastLog.TotalCost, 1e-12)
					require.Greater(t, logs.lastLog.ImageInputCost, float64(0))
					require.Greater(t, logs.lastLog.ImageOutputCost, float64(0))
					require.Equal(t, QuantizeUsageBillingAmount(want*1.5), users.lastAmount)
				}
			})
		}
	}
}

func TestOpenAIGatewayServiceRecordUsage_WebBackendRasterFormatsKeepImagePricing(t *testing.T) {
	for _, format := range []string{"gif", "png"} {
		t.Run(format, func(t *testing.T) {
			encoded := base64.StdEncoding.EncodeToString(openAIRecordUsagePNGForTest(t))
			if format == "gif" {
				encoded = base64.StdEncoding.EncodeToString(openAIRecordUsageAnimatedGIFForTest(t))
			}
			logs := &openAIRecordUsageLogRepoStub{inserted: true}
			users := &openAIRecordUsageUserRepoStub{}
			svc := newOpenAIRecordUsageServiceForTest(logs, users, &openAIRecordUsageSubRepoStub{}, nil)
			svc.resolver = NewModelPricingResolver(nil, svc.billingService)
			posts := mockOpenAIWebSVGRecordUsageForTest(t, svc, "", openAIWebSVGRecordUsageForTest(), OpenAIImageArtifact{B64JSON: encoded, MIMEType: "image/" + format})
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)
			task := &OpenAIImageTask{Downstream: OpenAIImageProtocolImages, Model: "gpt-image-2", Prompt: "draw", N: 1, OutputFormat: format, ResponseFormat: "b64_json"}
			account := testOpenAIImageBackendAccount()
			result, err := svc.ForwardOpenAIImageByRoute(c.Request.Context(), c, account, task, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolBackend, Downstream: OpenAIImageProtocolImages}, "")
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, 1, *posts)
			require.Equal(t, 1, result.ImageCount)
			require.Contains(t, recorder.Body.String(), encoded)
			group := openAIWebSVGRecordUsageGroupForTest(BillingModeToken, "gpt-image-2")
			group.ImageCountBilling = false
			err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: result, APIKey: &APIKey{ID: 1980, GroupID: &group.ID, Group: group}, User: &User{ID: 1981}, Account: account,
			})
			require.NoError(t, err)
			require.Equal(t, 1, logs.calls)
			require.Equal(t, 1, svc.usageBillingRepo.(*openAIRecordUsageBillingRepoStub).calls)
			require.Equal(t, 1, users.deductCalls)
			require.Equal(t, 1, logs.lastLog.ImageCount)
			require.Equal(t, string(BillingModeImage), *logs.lastLog.BillingMode)
			require.InDelta(t, 9, logs.lastLog.TotalCost, 1e-12)
			require.InDelta(t, 9*7, users.lastAmount, 1e-12)
		})
	}
}
