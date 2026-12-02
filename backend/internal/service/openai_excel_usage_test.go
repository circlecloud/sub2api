package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

// The embedded repository is intentionally limited to operations exercised here.
type excelResourceAccountRepo struct {
	AccountRepository
	parent       *Account
	route        *Account
	err          error
	reads        []int64
	rateLimited  []int64
	modelLimited []int64
	extraUpdated []int64
}

func (r *excelResourceAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.reads = append(r.reads, id)
	if r.err != nil {
		return nil, r.err
	}
	for _, account := range []*Account{r.parent, r.route} {
		if account != nil && account.ID == id {
			return account, nil
		}
	}
	return nil, ErrAccountNotFound
}
func (r *excelResourceAccountRepo) UpdateOpenAIOAuthCredentialsIfUnchanged(ctx context.Context, id int64, expectedType string, expectedCredentials map[string]any, expectedProxyID *int64, credentials map[string]any) (bool, error) {
	repo, ok := r.AccountRepository.(OpenAIOAuthRefreshSuccessRepository)
	if !ok {
		return false, errors.New("Excel refresh test repository is missing OpenAI OAuth credential CAS")
	}
	return repo.UpdateOpenAIOAuthCredentialsIfUnchanged(ctx, id, expectedType, expectedCredentials, expectedProxyID, credentials)
}
func (r *excelResourceAccountRepo) SetModelRateLimit(_ context.Context, id int64, scope string, until time.Time, reason ...string) error {
	r.modelLimited = append(r.modelLimited, id)
	if r.parent != nil && r.parent.ID == id {
		why := ""
		if len(reason) > 0 {
			why = reason[0]
		}
		setAccountModelRateLimitSnapshot(r.parent, scope, until, why, time.Now())
	}
	return nil
}
func (r *excelResourceAccountRepo) SetRateLimited(_ context.Context, id int64, until time.Time) error {
	r.rateLimited = append(r.rateLimited, id)
	for _, account := range []*Account{r.parent, r.route} {
		if account != nil && account.ID == id {
			now := time.Now()
			account.RateLimitedAt, account.RateLimitResetAt = &now, &until
		}
	}
	return nil
}
func (r *excelResourceAccountRepo) ClearRateLimit(_ context.Context, id int64) error {
	for _, account := range []*Account{r.parent, r.route} {
		if account != nil && account.ID == id {
			account.RateLimitedAt, account.RateLimitResetAt, account.OverloadUntil = nil, nil, nil
		}
	}
	return nil
}
func (r *excelResourceAccountRepo) UpdateExtra(_ context.Context, id int64, updates map[string]any) error {
	r.extraUpdated = append(r.extraUpdated, id)
	return nil
}
func (r *excelResourceAccountRepo) BulkUpdate(_ context.Context, ids []int64, _ AccountBulkUpdate) (int64, error) {
	r.extraUpdated = append(r.extraUpdated, ids...)
	return int64(len(ids)), nil
}

func excelResourceAccounts() (*Account, *Account, *Account) {
	parent := &Account{ID: 91001, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 2, Credentials: openAITestOAuthRefreshCredentials()}
	excel := &Account{ID: 91002, ParentAccountID: &parent.ID, QuotaDimension: QuotaDimensionGlobal, UpstreamProtocol: UpstreamProtocolExcel, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: parent.Concurrency, Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5.6-sol": "gpt-5.6-sol"}}}
	spark := &Account{ID: 91003, ParentAccountID: &parent.ID, QuotaDimension: QuotaDimensionSpark, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 2}
	return parent, excel, spark
}

// The shadow owns scheduling state; its parent supplies usable credentials.
func TestExcelSchedulingParentProductQuotaIsolation(t *testing.T) {
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)
	now := time.Now()
	tests := []struct {
		name     string
		mutate   func(*Account)
		wantOK   bool
		wantWhy  string
		wantErr  bool
		noParent bool
	}{
		{name: "healthy", mutate: func(*Account) {}, wantOK: true},
		{name: "parent rate limited", mutate: func(a *Account) {
			a.RateLimitedAt, a.RateLimitResetAt = &now, &future
		}, wantOK: true},
		{name: "parent overloaded", mutate: func(a *Account) { a.OverloadUntil = &future }, wantOK: true},
		{name: "parent cooldown expired", mutate: func(a *Account) {
			a.RateLimitResetAt, a.OverloadUntil = &past, &past
		}, wantOK: true},
		{name: "parent manually paused", mutate: func(a *Account) { a.Schedulable = false }, wantOK: true},
		{name: "parent disabled", mutate: func(a *Account) { a.Status = StatusDisabled }, wantOK: true},
		{name: "parent inactive", mutate: func(a *Account) { a.Status = "inactive" }, wantOK: true},
		{name: "parent error status", mutate: func(a *Account) { a.Status = StatusError }, wantWhy: openAIExcelParentStatusErrorReason},
		{name: "parent credential cooldown", mutate: func(a *Account) { a.TempUnschedulableUntil = &future }, wantOK: true},
		{name: "parent token expired", mutate: func(a *Account) {
			a.AutoPauseOnExpired, a.ExpiresAt = true, &past
		}, wantOK: true},
		{name: "parent quota auto paused", mutate: func(a *Account) {
			a.Extra = map[string]any{
				"auto_pause_5h_threshold": 0.9,
				"codex_usage_updated_at":  now.Format(time.RFC3339),
				"codex_5h_used_percent":   95.0,
				"codex_5h_reset_at":       future.Format(time.RFC3339),
			}
		}, wantOK: true},
		{name: "parent not oauth", mutate: func(a *Account) { a.Type = AccountTypeAPIKey }, wantWhy: openAIExcelParentUnresolvableReason, wantErr: true},
		{name: "parent missing", mutate: func(*Account) {}, wantWhy: openAIExcelParentUnresolvableReason, wantErr: true, noParent: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent, excel, _ := excelResourceAccounts()
			tt.mutate(parent)
			repo := &excelResourceAccountRepo{parent: parent, route: excel}
			if tt.noParent {
				repo.parent = nil
			}
			svc := &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, nil), accountRepo: repo, cfg: &config.Config{}}
			snapshot, reason, err := svc.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), excel)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			if tt.wantOK {
				require.NotNil(t, snapshot)
				require.Empty(t, reason)
				// Runtime scheduling state remains local to the shadow.
				require.Nil(t, snapshot.RateLimitResetAt)
				require.Equal(t, excel.OverloadUntil, snapshot.OverloadUntil)
				require.True(t, snapshot.IsSchedulable())
				require.True(t, parentHealthyForShadow(excel, func(int64) *Account { return parent }))
				return
			}
			require.Nil(t, snapshot)
			require.Equal(t, tt.wantWhy, reason)
			require.Equal(t, tt.wantWhy, orExcelResourceReason(reason))
		})
	}
}

// 用户的核心运营场景:母账号被运维关闭(手动停调度 + status 非 active),只跑 Excel 影子。
// 影子独立占用调度容量,仍解析母账号凭据并使用母账号账本。
func TestExcelShadowServesWhileParentOperationallyClosed(t *testing.T) {
	parent, excel, _ := excelResourceAccounts()
	parent.Schedulable = false
	parent.Status = StatusDisabled
	repo := &excelResourceAccountRepo{parent: parent, route: excel}
	svc := &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, nil), accountRepo: repo, cfg: &config.Config{}}
	ctx := context.Background()

	snapshot, reason, err := svc.resolveOpenAIExcelSchedulingAccountWithReason(ctx, excel)
	require.NoError(t, err)
	require.Empty(t, reason)
	require.NotNil(t, snapshot)
	require.True(t, snapshot.IsSchedulable())
	require.True(t, parentHealthyForShadow(excel, func(int64) *Account { return parent }))
	// 调度容量归影子,凭据与账本仍归母账号。
	require.Equal(t, parent.ID, snapshot.ResourceAccountID())
	require.Equal(t, excel.ID, snapshot.SchedulingAccountID())
	require.Equal(t, excel.Concurrency, snapshot.Concurrency)

	// 关闭母号不影响凭据透传:转发仍能解析到母账号的 OAuth 凭据。
	credential, err := resolveCredentialAccount(ctx, repo, excel)
	require.NoError(t, err)
	require.Equal(t, parent.ID, credential.ID)

	// 关闭的母号进入 error 后必须停用影子,恢复为运维停用后可继续使用。
	parent.Status = StatusError
	blocked, reason, err := svc.resolveOpenAIExcelSchedulingAccountWithReason(ctx, excel)
	require.NoError(t, err)
	require.Nil(t, blocked)
	require.Equal(t, openAIExcelParentStatusErrorReason, reason)
	require.False(t, parentHealthyForShadow(excel, func(int64) *Account { return parent }))
	parent.Status = StatusDisabled
	require.True(t, parentHealthyForShadow(excel, func(int64) *Account { return parent }))

	// Expiry is handled by the credential provider rather than a permanent route gate.
	expired := time.Now().Add(-time.Hour)
	parent.AutoPauseOnExpired, parent.ExpiresAt = true, &expired
	available, reason, err := svc.resolveOpenAIExcelSchedulingAccountWithReason(ctx, excel)
	require.NoError(t, err)
	require.NotNil(t, available)
	require.Empty(t, reason)
}

func TestExcelSchedulerProxyExhaustionWaitsOnShadow(t *testing.T) {
	_, excel, _ := excelResourceAccounts()
	poolAccount := openAIProxyPoolTestAccount()
	excel.Proxy = poolAccount.Proxy
	excel.Extra = poolAccount.Extra
	resolver := NewProxyResolverWithAssignmentCache(&proxyResolverMemberRepoStub{}, nil, newAdminAccountProxyPoolCache())
	defer resolver.Stop()
	released := 0
	acquired, release, plan, err := prepareAccountSelectionProxyPool(context.Background(), resolver, excel, true, func() { released++ }, nil, time.Second, 10)
	require.NoError(t, err)
	require.False(t, acquired)
	require.Nil(t, release)
	require.Equal(t, 1, released)
	require.NotNil(t, plan)
	require.Equal(t, excel.ID, plan.AccountID)
	require.Equal(t, "proxy_ip", plan.Scope)
	require.NotNil(t, plan.AcquireProxySlot)
}

func TestExcelSchedulerTerminalProfitUsesLiveParent(t *testing.T) {
	parent, excel, _ := excelResourceAccounts()
	parent.RateMultiplier = floatPtr(2)
	excel.RateMultiplier = floatPtr(0.1)
	excel.UpdatedAt = time.Now().Add(time.Hour)
	cfg := &config.Config{}
	repo := &excelResourceAccountRepo{parent: parent, route: excel}
	svc := &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, nil), cfg: cfg, accountRepo: repo}
	ctx := context.WithValue(context.Background(), openAIProfitControlGateCtxKey{}, &openAIProfitControlGate{threshold: 1})
	latest, vetoed, reason := svc.ProfitControlVetoLatest(ctx, excel)
	require.True(t, vetoed)
	require.Equal(t, openAIProfitFilterReasonThreshold, reason)
	require.Equal(t, excel.ID, latest.ID)
	require.Equal(t, parent.RateMultiplier, latest.effectiveLedgerRateMultiplier())
	require.Equal(t, excel.RateMultiplier, latest.RateMultiplier)
	_, parentVetoed, parentReason := svc.ProfitControlVetoLatest(ctx, parent)
	require.Equal(t, parentVetoed, vetoed)
	require.Equal(t, parentReason, reason)
	require.Equal(t, 0.1, *excel.RateMultiplier)
	parent.RateMultiplier = floatPtr(0.5)
	latest, vetoed, _ = svc.ProfitControlVetoLatest(ctx, excel)
	require.False(t, vetoed)
	require.Equal(t, 0.5, *latest.effectiveLedgerRateMultiplier())
	require.Equal(t, 0.1, *latest.RateMultiplier)
	_, parentVetoed, _ = svc.ProfitControlVetoLatest(ctx, parent)
	require.Equal(t, parentVetoed, vetoed)
	repo.err = errors.New("parent unavailable")
	_, vetoed, _ = svc.ProfitControlVetoLatest(ctx, excel)
	require.True(t, vetoed, "never fall back to the shadow rate")
}

func TestExcelSchedulerWaitRejectsShadowConcurrencyReduction(t *testing.T) {
	parent, excel, _ := excelResourceAccounts()
	cfg := &config.Config{}
	repo := &excelResourceAccountRepo{parent: parent, route: excel}
	svc := &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, nil), cfg: cfg, accountRepo: repo}
	selection, err := svc.newSelectionResult(context.Background(), excel, false, nil, &AccountWaitPlan{AccountID: excel.ID, MaxConcurrency: 2, Timeout: time.Second})
	require.NoError(t, err)
	require.Equal(t, excel.ID, selection.WaitPlan.AccountID)
	require.NoError(t, selection.WaitPlan.Validate(context.Background()))
	parent.Concurrency = 1
	require.NoError(t, selection.WaitPlan.Validate(context.Background()), "parent capacity does not constrain the shadow")
	excel.Concurrency = 1
	err = selection.WaitPlan.Validate(context.Background())
	require.True(t, IsAccountWaitPlanInvalid(err))
	require.Equal(t, 2, selection.WaitPlan.MaxConcurrency, "invalidate the captured limit rather than silently mutate it")
	repo.err = errors.New("parent unavailable")
	require.True(t, IsAccountWaitPlanInvalid(selection.WaitPlan.Validate(context.Background())))
}

func TestExcelSchedulerWaitParentStatusCoupling(t *testing.T) {
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)
	tests := []struct {
		name        string
		mutate      func(*Account)
		wantInvalid bool
	}{
		{"manual pause", func(a *Account) { a.Schedulable = false }, false},
		{"disabled", func(a *Account) { a.Status = StatusDisabled }, false},
		{"inactive", func(a *Account) { a.Status = "inactive" }, false},
		{"inactive and manual pause", func(a *Account) { a.Status = StatusDisabled; a.Schedulable = false }, false},
		{"error", func(a *Account) { a.Status = StatusError }, true},
		{"error and manual pause", func(a *Account) { a.Status = StatusError; a.Schedulable = false }, true},
		{"Web rate limited", func(a *Account) { a.RateLimitResetAt = &future }, false},
		{"obsolete Excel scope", func(a *Account) {
			setAccountModelRateLimitSnapshot(a, OpenAIExcelTextRateLimitKey, future, "excel_text_rate_limit", time.Now())
		}, false},
		{"overloaded", func(a *Account) { a.OverloadUntil = &future }, false},
		{"business cooldown", func(a *Account) { a.TempUnschedulableUntil = &future }, false},
		{"authentication cooldown", func(a *Account) {
			a.TempUnschedulableUntil = &future
			a.TempUnschedulableReason = "OAuth 401: expired credentials"
		}, true},
		{"token expired", func(a *Account) { a.AutoPauseOnExpired = true; a.ExpiresAt = &past }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent, excel, _ := excelResourceAccounts()
			svc := &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, nil), cfg: &config.Config{}, accountRepo: &excelResourceAccountRepo{parent: parent, route: excel}}
			ctx := context.Background()
			selection, err := svc.newSelectionResult(ctx, excel, false, nil, &AccountWaitPlan{AccountID: excel.ID, MaxConcurrency: parent.Concurrency, Timeout: time.Second})
			require.NoError(t, err)
			require.Equal(t, excel.ID, selection.WaitPlan.AccountID)
			require.NoError(t, selection.WaitPlan.Validate(ctx))
			tt.mutate(parent)
			err = selection.WaitPlan.Validate(ctx)
			if tt.wantInvalid {
				var invalid *AccountWaitPlanInvalidError
				require.ErrorAs(t, err, &invalid)
				require.Equal(t, excel.ID, invalid.AccountID)
				require.Equal(t, AccountWaitPlanInvalidUnschedulable, invalid.Reason)
			} else {
				require.NoError(t, err)
			}
			if tt.name == "Web rate limited" {
				require.Equal(t, &future, parent.RateLimitResetAt)
			}
			delete(parent.Extra, modelRateLimitsKey)
			parent.Status = StatusDisabled
			parent.Schedulable = false
			parent.RateLimitResetAt, parent.OverloadUntil, parent.TempUnschedulableUntil, parent.ExpiresAt = nil, nil, nil, nil
			require.NoError(t, selection.WaitPlan.Validate(ctx), "recovery keeps operationally closed parents usable")
		})
	}
}

func TestExcelSchedulerLoadPlanCountsIndependentRoutes(t *testing.T) {
	parent, excel, spark := excelResourceAccounts()
	sibling := *excel
	sibling.ID++
	sibling.ID++
	accounts := []*Account{parent, excel, &sibling, spark}
	for _, sticky := range []int64{0, excel.ID, sibling.ID} {
		req := OpenAIAccountScheduleRequest{StickyAccountID: sticky}
		unique := deduplicateOpenAIExcelResourceCandidates(accounts, req)
		require.Equal(t, accounts, unique)
		svc := &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, nil), cfg: &config.Config{}}
		scheduler := &defaultOpenAIAccountScheduler{service: svc}
		plan := scheduler.buildOpenAIAccountLoadPlan(context.Background(), req, accounts, map[int64]*AccountLoadInfo{
			parent.ID:  {AccountID: parent.ID, LoadRate: 20},
			excel.ID:   {AccountID: excel.ID, LoadRate: 40},
			sibling.ID: {AccountID: sibling.ID, LoadRate: 80},
			spark.ID:   {AccountID: spark.ID, LoadRate: 60},
		})
		require.Equal(t, 4, plan.candidateCount)
		require.Len(t, plan.allCandidates, 4)
		require.Equal(t, calcLoadSkewByMoments(200, 12000, 4), plan.loadSkew)
	}
	require.Equal(t, []*Account{parent, spark}, deduplicateOpenAIExcelResourceCandidates([]*Account{parent, spark}, OpenAIAccountScheduleRequest{}))
}

func TestExcelUsageBillsParentOncePreservesRequestOwner(t *testing.T) {
	for _, subscriptionBilling := range []bool{false, true} {
		name := "balance"
		if subscriptionBilling {
			name = "subscription"
		}
		t.Run(name, func(t *testing.T) {
			parent, excel, _ := excelResourceAccounts()
			parent.RateMultiplier = floatPtr(0.4)
			excel.RateMultiplier = floatPtr(9)
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			svc.accountRepo = &excelResourceAccountRepo{parent: parent, route: excel}
			ledger := &openAIRecordUsageDedupBillingRepoStub{}
			svc.usageBillingRepo = ledger
			// Use the repository's exact Excel price card; never invent a model-price mapping.
			require.True(t, svc.billingService.HasIdentifiedTokenPricing("gpt-5.6-sol"))
			apiKey := &APIKey{ID: 102}
			input := &OpenAIRecordUsageInput{APIKey: apiKey, User: &User{ID: 101}, Account: excel, OriginalModel: "gpt-5.6-sol", UpstreamEndpoint: "https://chatgpt.com/backend-api/bps/responses", RequestPayloadHash: "excel-turn-payload", Result: &OpenAIForwardResult{RequestID: "excel-turn-once", Model: "gpt-5.6-sol", UpstreamModel: "gpt-5.6-sol", BillingModel: "gpt-5.6-sol", Usage: OpenAIUsage{InputTokens: 1000, CacheReadInputTokens: 200, OutputTokens: 100}}}
			if subscriptionBilling {
				groupID := int64(103)
				apiKey.GroupID = &groupID
				apiKey.Group = &Group{ID: groupID, SubscriptionType: SubscriptionTypeSubscription, RateMultiplier: 1}
				input.Subscription = &UserSubscription{ID: 104}
			}
			first, err := svc.RecordUsageWithResult(context.Background(), input)
			require.NoError(t, err)
			require.True(t, first.Billing.Applied)
			require.Equal(t, parent.ID, first.UsageLog.AccountID)
			require.Equal(t, input.User.ID, first.UsageLog.UserID)
			require.Equal(t, apiKey.ID, first.UsageLog.APIKeyID)
			require.Equal(t, parent.ID, ledger.lastCmd.AccountID)
			require.Equal(t, apiKey.ID, ledger.lastCmd.APIKeyID)
			require.Equal(t, input.User.ID, ledger.lastCmd.UserID)
			require.Equal(t, parent.BillingRateMultiplier(), *first.UsageLog.AccountRateMultiplier)
			require.Equal(t, input.Result.UpstreamModel, *first.UsageLog.UpstreamModel)
			require.Equal(t, input.UpstreamEndpoint, *first.UsageLog.UpstreamEndpoint)
			require.Equal(t, 800, first.UsageLog.InputTokens)
			require.Equal(t, 200, first.UsageLog.CacheReadTokens)
			require.Positive(t, first.UsageLog.TotalCost)
			if subscriptionBilling {
				require.Equal(t, input.Subscription.ID, *first.UsageLog.SubscriptionID)
				require.Equal(t, input.Subscription.ID, *ledger.lastCmd.SubscriptionID)
				require.Positive(t, ledger.lastCmd.SubscriptionCost)
				require.Zero(t, ledger.lastCmd.BalanceCost)
			} else {
				require.Positive(t, ledger.lastCmd.BalanceCost)
			}
			_, parentUpdated := svc.deferredService.lastUsedUpdates.Load(parent.ID)
			_, shadowUpdated := svc.deferredService.lastUsedUpdates.Load(excel.ID)
			require.True(t, parentUpdated)
			require.False(t, shadowUpdated)
			second, err := svc.RecordUsageWithResult(context.Background(), input)
			require.NoError(t, err)
			require.False(t, second.Billing.Applied, "retry must use the same billing idempotency key")
			require.Len(t, ledger.fingerprints, 1)
			require.Equal(t, []string{"excel-turn-once", "excel-turn-once"}, ledger.requestIDs)
		})
	}
}

// Mirror the repository's request-id uniqueness while retaining the existing
// call-count stub, so retries can verify both writes and persisted rows.
type excelUsageDedupLogRepo struct {
	openAIRecordUsageLogRepoStub
	records map[string]*UsageLog
}

func (r *excelUsageDedupLogRepo) Create(ctx context.Context, log *UsageLog) (bool, error) {
	_, err := r.openAIRecordUsageLogRepoStub.Create(ctx, log)
	if err != nil {
		return false, err
	}
	if r.records == nil {
		r.records = make(map[string]*UsageLog)
	}
	if _, exists := r.records[log.RequestID]; exists {
		return false, nil
	}
	r.records[log.RequestID] = log
	return true, nil
}

func TestExcelUsageIdentifiedPricingForwardAndRecord(t *testing.T) {
	for _, tc := range []struct {
		name               string
		model              string
		channel            bool
		group              bool
		groupID            bool
		failed             bool
		subscription, fast bool
		ingress            string
	}{
		{name: "channel_only", model: "excel-custom-priced-model", channel: true, group: true, groupID: true},
		{name: "channel_group_without_group_id", model: "excel-custom-priced-model", channel: true, group: true},
		{name: "global_without_group", model: "gpt-5.6-sol"},
		{name: "global_with_group", model: "gpt-5.6-sol", group: true, groupID: true},
		{name: "measured_success", model: "gpt-5.6-sol", group: true, groupID: true},
		{name: "measured_failure", model: "gpt-5.6-sol", failed: true, group: true, groupID: true},
		{name: "measured_subscription", model: "gpt-5.6-sol", subscription: true, group: true, groupID: true},
		{name: "fast_chat", model: "gpt-5.6-sol", fast: true, ingress: "chat", group: true, groupID: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, excel, _ := excelResourceAccounts()
			parent.RateMultiplier = floatPtr(0.4)
			parent.Credentials = excelTestParent().Credentials
			excel.Credentials = map[string]any{"model_mapping": map[string]any{"operator-excel-alias": tc.model}}
			excel.RateMultiplier = floatPtr(9)
			if tc.fast {
				settings := defaultOpenAIExcelSettings()
				settings.FastBillingEnabled = true
				excel = freezeExcelRequestSettings(excel, settings)
			}
			usageRepo := &excelUsageDedupLogRepo{}
			ledger := &openAIRecordUsageDedupBillingRepoStub{}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			svc.cfg.Excel = config.DefaultExcelConfig()
			svc.accountRepo = &excelResourceAccountRepo{parent: parent, route: excel}
			svc.rateLimitService = newExcelTestRateLimiter(t, svc.accountRepo)
			svc.usageBillingRepo = ledger
			groupID := int64(103)
			apiKey := &APIKey{ID: 102, UserID: 101}
			if tc.group {
				apiKey.Group = &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1.25}
			}
			if tc.groupID {
				apiKey.GroupID = &groupID
			}
			if tc.subscription {
				apiKey.Group.SubscriptionType = SubscriptionTypeSubscription
			}
			if tc.channel {
				require.False(t, svc.billingService.HasIdentifiedTokenPricing(tc.model))
				svc.resolver = newChannelPricingResolverForTest(t, groupID, PlatformOpenAI, tc.model, ChannelModelPricing{
					BillingMode: BillingModeToken, InputPrice: floatPtr(2e-6), OutputPrice: floatPtr(10e-6), CacheReadPrice: floatPtr(0.5e-6), CacheWritePrice: floatPtr(3e-6),
				})
			} else {
				require.True(t, svc.billingService.HasIdentifiedTokenPricing(tc.model))
			}
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
				require.Equal(t, parent.ID, id)
				require.Equal(t, basispointsExcelResponsesURL, req.URL.String())
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.Equal(t, tc.model, excelObject(t, body)["model"])
				resp := excelTestSSE(t)
				if tc.failed {
					response := excelCompletedResponse([]any{})
					response["status"] = "failed"
					response["error"] = map[string]any{"code": "fixture_failure", "message": "fixture failed"}
					resp.Body = io.NopCloser(strings.NewReader(excelFrame(t, map[string]any{"type": "response.failed", "response": response})))
				}
				resp.Header.Set("X-Request-Id", "excel-identified-price")
				return resp, nil
			}}
			svc.httpUpstream = transport
			ingress := tc.ingress
			if ingress == "" {
				ingress = "responses"
			}
			payload := excelPublicRequest(ingress, false)
			payload["model"] = "operator-excel-alias"
			raw := excelJSON(t, payload)
			c, _ := excelTestContext(string(raw))
			c.Set("api_key", apiKey)
			result, err := svc.forwardExcelResponses(c.Request.Context(), c, excel, raw, ingress, "")
			if tc.failed {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, 1, transport.calls)
			require.True(t, result.ResponsesFinalUsageCaptured)
			require.True(t, excel.IsBasispointsExcelShadow())
			require.Equal(t, tc.model, result.UpstreamModel)
			require.Equal(t, tc.model, result.BillingModel)
			input := &OpenAIRecordUsageInput{Result: result, APIKey: apiKey, User: &User{ID: 101}, Account: excel, OriginalModel: "operator-excel-alias", RequestPayloadHash: "excel-identified-payload"}
			if tc.subscription {
				input.Subscription = &UserSubscription{ID: 104}
			}
			first, err := svc.RecordUsageWithResult(context.Background(), input)
			require.NoError(t, err)
			require.NotNil(t, first)
			require.NotNil(t, first.Billing)
			require.True(t, first.Billing.Applied)
			require.Equal(t, 1, ledger.calls)
			require.Equal(t, 1, usageRepo.calls)
			require.Len(t, usageRepo.records, 1)
			require.Equal(t, parent.ID, first.UsageLog.AccountID)
			require.Equal(t, parent.ID, ledger.lastCmd.AccountID)
			require.Equal(t, apiKey.ID, first.UsageLog.APIKeyID)
			require.Equal(t, input.User.ID, first.UsageLog.UserID)
			require.Equal(t, parent.BillingRateMultiplier(), *first.UsageLog.AccountRateMultiplier)
			if tc.groupID {
				require.Equal(t, groupID, ledger.lastCmd.ActualGroupID)
			}
			require.Equal(t, tc.model, *first.UsageLog.UpstreamModel)
			require.Equal(t, 45, first.UsageLog.InputTokens)
			require.Equal(t, 40, first.UsageLog.CacheReadTokens)
			require.Equal(t, 15, first.UsageLog.CacheCreationTokens)
			require.Equal(t, 20, first.UsageLog.OutputTokens)
			multiplier := svc.cfg.Default.RateMultiplier
			if tc.groupID {
				multiplier = apiKey.Group.RateMultiplier
			}
			var expectedActualCost float64
			if tc.channel {
				expected := float64(45)*2e-6 + float64(15)*3e-6 + float64(40)*0.5e-6 + float64(20)*10e-6
				require.InDelta(t, expected, first.UsageLog.TotalCost, 1e-12)
				expectedActualCost = QuantizeUsageBillingAmount(expected * multiplier)
			} else {
				expected := expectedOpenAICost(t, svc, tc.model, result.Usage, multiplier)
				if tc.fast {
					fastCost, calcErr := svc.billingService.CalculateCostWithServiceTier(tc.model, UsageTokens{
						InputTokens: 45, OutputTokens: 20, CacheCreationTokens: 15, CacheReadTokens: 40,
					}, multiplier, "priority")
					require.NoError(t, calcErr)
					expected = fastCost
					require.NotNil(t, first.UsageLog.ServiceTier)
					require.Equal(t, "priority", *first.UsageLog.ServiceTier)
					require.Empty(t, result.UpstreamResponseServiceTier)
				}
				require.InDelta(t, expected.TotalCost, first.UsageLog.TotalCost, 1e-12)
				expectedActualCost = QuantizeUsageBillingAmount(expected.ActualCost)
			}
			require.Positive(t, first.UsageLog.ActualCost)
			// ActualCost matches settlement quantization; TotalCost retains pricing precision.
			require.Equal(t, expectedActualCost, first.UsageLog.ActualCost)
			require.Equal(t, expectedActualCost, first.Billing.ActualCost)
			if tc.subscription {
				require.Equal(t, input.Subscription.ID, *first.UsageLog.SubscriptionID)
				require.Equal(t, input.Subscription.ID, *ledger.lastCmd.SubscriptionID)
				require.Equal(t, expectedActualCost, ledger.lastCmd.SubscriptionCost)
				require.Positive(t, ledger.lastCmd.SubscriptionCost)
				require.Zero(t, ledger.lastCmd.BalanceCost)
			} else {
				require.Equal(t, expectedActualCost, ledger.lastCmd.BalanceCost)
			}
			second, err := svc.RecordUsageWithResult(context.Background(), input)
			require.NoError(t, err)
			require.False(t, second.Billing.Applied)
			require.Len(t, ledger.fingerprints, 1, "a retried record applies one charge")
			require.Len(t, usageRepo.records, 1, "a retried record persists one usage row")
		})
	}
}

func TestExcelUsagePricingRejectsUnidentifiedBeforeConsumption(t *testing.T) {
	for _, tc := range []struct {
		name            string
		model           string
		channel         bool
		missingAPIKey   bool
		missingGroup    bool
		missingResolver bool
		missingBilling  bool
	}{
		{name: "unknown", model: "excel-unknown-model"},
		{name: "fuzzy_family_price", model: "excel-unknown-haiku"},
		{name: "channel_without_api_key", model: "excel-custom-priced-model", channel: true, missingAPIKey: true},
		{name: "channel_without_group", model: "excel-custom-priced-model", channel: true, missingGroup: true},
		{name: "channel_without_resolver", model: "excel-custom-priced-model", channel: true, missingResolver: true},
		{name: "without_billing_service", model: "gpt-5.6-sol", missingBilling: true},
		{name: "channel_without_billing_service", model: "excel-custom-priced-model", channel: true, missingBilling: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, excel, _ := excelResourceAccounts()
			excel.Credentials = map[string]any{"model_mapping": map[string]any{"operator-excel-alias": tc.model}}
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			ledger := &openAIRecordUsageBillingRepoStub{}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			svc.cfg.Excel = config.DefaultExcelConfig()
			svc.accountRepo = &excelResourceAccountRepo{parent: parent, route: excel}
			svc.rateLimitService = newExcelTestRateLimiter(t, svc.accountRepo)
			svc.usageBillingRepo = ledger
			groupID := int64(103)
			apiKey := &APIKey{ID: 102, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1}}
			if tc.channel {
				svc.resolver = newChannelPricingResolverForTest(t, groupID, PlatformOpenAI, tc.model, ChannelModelPricing{BillingMode: BillingModeToken, InputPrice: floatPtr(2e-6), OutputPrice: floatPtr(10e-6)})
			}
			if tc.missingAPIKey {
				apiKey = nil
			}
			if tc.missingGroup {
				apiKey.Group = nil
			}
			if tc.missingResolver {
				svc.resolver = nil
			}
			if tc.missingBilling {
				svc.billingService = nil
			}
			transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
				t.Fatal("unidentified pricing must be rejected before uploads or upstream requests")
				return nil, errors.New("unexpected upstream request")
			}}
			svc.httpUpstream = transport
			raw := []byte(`{"model":"operator-excel-alias","input":"hello"}`)
			c, w := excelTestContext(string(raw))
			if apiKey != nil {
				c.Set("api_key", apiKey)
			}
			result, err := svc.forwardExcelResponses(c.Request.Context(), c, excel, raw, "responses", "")
			require.ErrorContains(t, err, "no configured pricing")
			require.Nil(t, result)
			require.Equal(t, http.StatusServiceUnavailable, w.Code)
			require.Zero(t, transport.calls)
			// A late/internal record must enforce the same price boundary even if
			// the caller supplies nonzero measured usage and a priced alias.
			recorded, err := svc.RecordUsageWithResult(context.Background(), &OpenAIRecordUsageInput{
				Account: excel, APIKey: apiKey, User: &User{ID: 101}, OriginalModel: "gpt-5.1",
				Result: &OpenAIForwardResult{Model: "gpt-5.1", BillingModel: "gpt-5.1", UpstreamModel: tc.model, Usage: OpenAIUsage{InputTokens: 100}},
			})
			require.Error(t, err)
			require.Nil(t, recorded)
			require.Zero(t, usageRepo.calls)
			require.Zero(t, ledger.calls)
		})
	}
}

func TestExcelUsageChannelPricingRequiresMeasuredTerminalUsage(t *testing.T) {
	for _, terminal := range []string{"completed", "failed", "incomplete"} {
		for _, usageKind := range []string{"missing", "null", "invalid", "measured"} {
			measured := usageKind == "measured"
			name := terminal + "/" + usageKind + "_usage"
			t.Run(name, func(t *testing.T) {
				parent, excel, _ := excelResourceAccounts()
				parent.Credentials = excelTestParent().Credentials
				const model = "excel-custom-priced-model"
				excel.Credentials = map[string]any{"model_mapping": map[string]any{"operator-excel-alias": model}}
				usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
				ledger := &openAIRecordUsageBillingRepoStub{}
				svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
				svc.cfg.Excel = config.DefaultExcelConfig()
				svc.accountRepo = &excelResourceAccountRepo{parent: parent, route: excel}
				svc.rateLimitService = newExcelTestRateLimiter(t, svc.accountRepo)
				svc.usageBillingRepo = ledger
				groupID := int64(103)
				apiKey := &APIKey{ID: 102, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1}}
				svc.resolver = newChannelPricingResolverForTest(t, groupID, PlatformOpenAI, model, ChannelModelPricing{BillingMode: BillingModeToken, InputPrice: floatPtr(2e-6), OutputPrice: floatPtr(10e-6)})
				transport := &excelTestHTTP{do: func(*http.Request, string, int64, int) (*http.Response, error) {
					response := excelCompletedResponse([]any{})
					response["model"] = model
					response["status"] = terminal
					switch usageKind {
					case "missing":
						delete(response, "usage")
					case "null":
						response["usage"] = nil
					case "invalid":
						response["usage"] = map[string]any{"input_tokens": "100", "output_tokens": 20}
					}
					if terminal == "incomplete" {
						response["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
					}
					if terminal == "failed" {
						response["error"] = map[string]any{"code": "server_error", "message": "upstream failed"}
					}
					prior := excelCompletedResponse([]any{})
					prior["status"] = "in_progress"
					prior["usage"] = map[string]any{"input_tokens": 9000, "output_tokens": 8000, "total_tokens": 17000}
					source := excelFrame(t, map[string]any{"type": "response.in_progress", "response": prior}) + excelFrame(t, map[string]any{"type": "response." + terminal, "response": response})
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"excel-terminal-usage"}}, Body: io.NopCloser(strings.NewReader(source))}, nil
				}}
				svc.httpUpstream = transport
				raw := []byte(`{"model":"operator-excel-alias","input":"hello","stream":true}`)
				c, _ := excelTestContext(string(raw))
				c.Set("api_key", apiKey)
				result, forwardErr := svc.forwardExcelResponses(c.Request.Context(), c, excel, raw, "responses", "")
				require.NotNil(t, result)
				require.Equal(t, measured, result.ResponsesFinalUsageCaptured)
				require.Equal(t, 1, transport.calls)
				if terminal != "completed" || !measured {
					require.Error(t, forwardErr)
				} else {
					require.NoError(t, forwardErr)
				}
				require.Equal(t, terminal == "completed" && measured, result.StreamCompleted)
				if measured {
					require.Equal(t, 100, result.Usage.InputTokens)
				} else {
					require.Zero(t, result.Usage.InputTokens)
					require.Zero(t, result.Usage.OutputTokens)
					require.False(t, result.BillableFailure)
				}
				recorded, err := svc.RecordUsageWithResult(context.Background(), &OpenAIRecordUsageInput{Result: result, APIKey: apiKey, User: &User{ID: 101}, Account: excel, OriginalModel: "operator-excel-alias"})
				if !measured {
					require.ErrorContains(t, err, "missing measured usage")
					require.Nil(t, recorded)
					require.Zero(t, usageRepo.calls)
					require.Zero(t, ledger.calls)
					return
				}
				// Failed responses with real tokens retain the existing billable-failure contract.
				require.NoError(t, err)
				require.True(t, recorded.Billing.Applied)
				require.Positive(t, recorded.UsageLog.ActualCost)
				require.Equal(t, 1, usageRepo.calls)
				require.Equal(t, 1, ledger.calls)
			})
		}
	}
}

func TestExcelUsageParentResolutionFailsClosed(t *testing.T) {
	parent, excel, _ := excelResourceAccounts()
	invalid := *parent
	invalid.Type = AccountTypeAPIKey
	for _, tc := range []struct {
		name   string
		parent *Account
		err    error
	}{
		{"missing", nil, nil}, {"repository_error", nil, errors.New("parent database unavailable")}, {"invalid_parent", &invalid, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			ledger := &openAIRecordUsageBillingRepoStub{}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			svc.accountRepo = &excelResourceAccountRepo{parent: tc.parent, err: tc.err}
			svc.usageBillingRepo = ledger
			err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{APIKey: &APIKey{ID: 2}, User: &User{ID: 1}, Account: excel, Result: &OpenAIForwardResult{Model: "gpt-5.6-sol", UpstreamModel: "gpt-5.6-sol"}})
			require.Error(t, err)
			require.Zero(t, ledger.calls)
			require.Zero(t, usageRepo.calls)
		})
	}
}

func TestExcelUsageMissingPriceDoesNotFallbackOrRecordZeroCost(t *testing.T) {
	parent, excel, _ := excelResourceAccounts()
	usageRepo := &openAIRecordUsageLogRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	svc.accountRepo = &excelResourceAccountRepo{parent: parent, route: excel}
	svc.billingService.fallbackPrices = map[string]*ModelPricing{}
	err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{APIKey: &APIKey{ID: 2}, User: &User{ID: 1}, Account: excel, OriginalModel: "gpt-5.1", Result: &OpenAIForwardResult{Model: "gpt-5.1", BillingModel: "gpt-5.1", UpstreamModel: "gpt-5.6-sol", Usage: OpenAIUsage{InputTokens: 100}}})
	require.ErrorContains(t, err, "no configured pricing")
	require.Zero(t, usageRepo.calls)
}

func TestExcelUsageSimpleModeUpdatesParentAndSparkKeepsOwnLedger(t *testing.T) {
	parent, excel, spark := excelResourceAccounts()
	for _, account := range []*Account{excel, spark} {
		t.Run(account.UpstreamProtocolOrDefault(), func(t *testing.T) {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			svc.accountRepo = &excelResourceAccountRepo{parent: parent, route: account}
			svc.cfg.RunMode = config.RunModeSimple
			require.True(t, svc.billingService.HasIdentifiedTokenPricing("gpt-5.6-sol"))
			err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{APIKey: &APIKey{ID: 2}, User: &User{ID: 1}, Account: account, Result: &OpenAIForwardResult{RequestID: "simple-excel", Model: "gpt-5.6-sol", UpstreamModel: "gpt-5.6-sol", Usage: OpenAIUsage{InputTokens: 100}}})
			require.NoError(t, err)
			require.Equal(t, account.ResourceAccountID(), usageRepo.lastLog.AccountID)
			_, updated := svc.deferredService.lastUsedUpdates.Load(account.ResourceAccountID())
			require.True(t, updated)
		})
	}
}

func TestExcel429PersistsShadowCooldownAndSparkRemainsIndependent(t *testing.T) {
	parent, excel, spark := excelResourceAccounts()
	repo := &excelResourceAccountRepo{parent: parent, route: excel}
	svc := newExcelTestRateLimiter(t, repo)
	headers := http.Header{"X-Codex-Primary-Used-Percent": {"100"}, "X-Codex-Primary-Window-Minutes": {"300"}, "X-Codex-Primary-Reset-After-Seconds": {"120"}}
	body := []byte(`{"error":{"type":"usage_limit_reached","plan_type":"plus"}}`)
	svc.handle429(context.Background(), excel, headers, body)
	require.Equal(t, []int64{excel.ID}, repo.rateLimited)
	require.Empty(t, repo.modelLimited)
	require.NotNil(t, excel.RateLimitResetAt)
	require.Nil(t, parent.RateLimitResetAt)
	require.Empty(t, repo.extraUpdated)
	svc.handle429(context.Background(), spark, headers, body)
	require.Empty(t, repo.modelLimited)
}

func TestExcelRuntimeBlocksAndRetryWindowsUseExplicitOwners(t *testing.T) {
	parent, excel, spark := excelResourceAccounts()
	svc := &OpenAIGatewayService{rateLimitService: newExcelTestRateLimiter(t, nil), accountRepo: &excelResourceAccountRepo{parent: parent, route: excel}}
	require.False(t, svc.openAIOAuth429RetryWindowActive(excel), "Excel 429 must persist the shadow cooldown")
	require.True(t, svc.openAIOAuth429RetryDeadline(excel).IsZero())
	require.True(t, svc.openAIOAuth429RetryWindowActive(parent), "ordinary OAuth retains its retry window")
	require.False(t, svc.openAIOAuth429RetryDeadline(parent).IsZero())
	require.True(t, svc.openAIOAuth429RetryDeadline(excel).IsZero())
	require.False(t, svc.openAIOAuth429RetryWindowActive(spark))
	until := time.Now().Add(time.Minute)
	excel.TempUnschedulableUntil = &until
	svc.BlockAccountScheduling(excel, until, openAIAccountRuntimeBlockLocalRuleReason)
	require.False(t, svc.isOpenAIAccountRuntimeBlocked(parent))
	require.True(t, svc.isOpenAIAccountRuntimeBlocked(excel))
	require.False(t, svc.isOpenAIAccountRuntimeBlocked(spark))
	require.Equal(t, openAIAccountRequestRuntimeBlockAccount, svc.openAIAccountRequestRuntimeBlockReason(excel, "gpt-5.6-sol"))
	require.False(t, svc.openAIOAuth429RetryDeadline(parent).IsZero())
	svc.ClearAccountSchedulingBlock(parent.ID)
	require.True(t, svc.isOpenAIAccountRuntimeBlocked(excel), "clearing the parent must preserve the local block")
	svc.ClearAccountSchedulingBlock(excel.ID)
	excel.TempUnschedulableUntil = nil
	require.False(t, svc.isOpenAIAccountRuntimeBlocked(excel))
	require.True(t, svc.openAIOAuth429RetryDeadline(excel).IsZero())
	svc.BlockAccountScheduling(excel, until, openAIAccountRuntimeBlockLocalRuleReason)
	require.Empty(t, svc.openAIAccountRequestRuntimeBlockReason(excel, "gpt-5.6-sol"), "ordinary account fields clear a stale local block")
	require.False(t, svc.isOpenAIAccountRuntimeBlocked(excel))
	svc.BlockAccountScheduling(parent, until, "429")
	require.True(t, svc.isOpenAIAccountRuntimeBlocked(parent))
	require.False(t, svc.isOpenAIAccountRuntimeBlocked(excel), "parent runtime state does not become shadow scheduling state")
	snapshot, reason, err := svc.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), excel)
	require.NoError(t, err)
	require.NotNil(t, snapshot)
	require.Empty(t, reason)
	svc.BlockAccountScheduling(parent, until, "401")
	snapshot, reason, err = svc.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), excel)
	require.NoError(t, err)
	require.NotNil(t, snapshot, "parent memory alone does not replace the credential gate")
	require.Empty(t, reason)
	parent.Status = StatusError
	snapshot, reason, err = svc.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), excel)
	require.NoError(t, err)
	require.Nil(t, snapshot)
	require.Equal(t, openAIExcelParentStatusErrorReason, reason)
	svc.ClearAccountSchedulingBlock(excel.ID)
	require.True(t, svc.isOpenAIAccountRuntimeBlocked(parent), "clearing the route retains the parent's runtime bookkeeping")
	parent.Status = StatusActive
	svc.ClearAccountSchedulingBlock(parent.ID)
	snapshot, reason, err = svc.resolveOpenAIExcelSchedulingAccountWithReason(context.Background(), excel)
	require.NoError(t, err)
	require.NotNil(t, snapshot)
	require.Empty(t, reason)
}

func TestExcelUsageReadsParentGlobalSnapshotWithoutProbe(t *testing.T) {
	parent, excel, _ := excelResourceAccounts()
	parent.Extra = map[string]any{"codex_5h_used_percent": 37.0, "codex_5h_reset_at": time.Now().Add(time.Hour).Format(time.RFC3339), "codex_7d_used_percent": 19.0, "codex_7d_reset_at": time.Now().Add(24 * time.Hour).Format(time.RFC3339)}
	excel.Extra = map[string]any{"codex_5h_used_percent": 99.0}
	repo := &excelResourceAccountRepo{parent: parent, route: excel}
	svc := &AccountUsageService{accountRepo: repo}
	usage, err := svc.GetUsageForAccount(context.Background(), excel, false)
	require.NoError(t, err)
	require.NotNil(t, usage.FiveHour)
	require.Equal(t, 37.0, usage.FiveHour.Utilization)
	require.Equal(t, 19.0, usage.SevenDay.Utilization)
	require.Equal(t, []int64{parent.ID}, repo.reads)
	require.Empty(t, repo.extraUpdated)
}
