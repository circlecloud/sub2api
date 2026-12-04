package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

func siwcUsageShadow(t *testing.T, parent *Account, id int64) *Account {
	t.Helper()
	identity, err := SIWCShadowParentIdentity(parent)
	require.NoError(t, err)
	return &Account{
		ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive,
		ParentAccountID: &parent.ID, UpstreamProtocol: UpstreamProtocolSIWC, QuotaDimension: QuotaDimensionGlobal,
		Credentials: map[string]any{"oauth_flow": "siwc", "access_token": "siwc-test-token", SIWCShadowParentIdentityCredentialKey: identity},
		Extra:       map[string]any{"codex_7d_used_percent": 99.0},
	}
}

func newSIWCUsageFixture(t *testing.T, parentType string, handler http.HandlerFunc) (*AccountUsageService, *excelInitialUsageRepo, *Account, *Account, *Account) {
	t.Helper()
	svc, repo, parent, excel := newExcelInitialUsageFixture(t, handler)
	parent.Type = parentType
	if parentType == AccountTypeWeb {
		withOpenAIWebBackendAPIClientFactory(t, func(string) (*req.Client, error) {
			client := req.C()
			client.GetTransport().WrapRoundTripFunc(func(http.RoundTripper) req.HttpRoundTripFunc {
				return func(request *http.Request) (*http.Response, error) {
					require.Equal(t, "/backend-api/conversation/init", request.Header.Get("X-Openai-Target-Path"))
					return &http.Response{StatusCode: http.StatusOK,
						Header: http.Header{"Content-Type": {"application/json"}},
						Body:   io.NopCloser(strings.NewReader(chatgptInitSampleBody)), Request: request}, nil
				}
			})
			return client, nil
		})
	}
	RecordOpenAIAuthorizedIdentity(parent.Credentials, "quota-owner@example.invalid")
	parent.GroupIDs = []int64{11}
	child := siwcUsageShadow(t, parent, 301)
	child.GroupIDs = []int64{22}
	repo.accounts[child.ID] = child
	return svc, repo, parent, child, excel
}

func TestSIWCUsageReadsParentWindows(t *testing.T) {
	for _, parentType := range []string{AccountTypeOAuth, AccountTypeWeb} {
		t.Run(parentType, func(t *testing.T) {
			var calls atomic.Int32
			reset := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
			body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000,"reset_at":%d}}}`, reset.Unix())
			svc, repo, parent, child, _ := newSIWCUsageFixture(t, parentType, excelInitialQuotaHandler(t, &calls, body))
			stats := &excelWindowStatsRepo{}
			svc.usageLogRepo = stats
			ctx := context.Background()
			passive, err := svc.GetPassiveUsage(ctx, child.ID)
			require.NoError(t, err)
			require.Nil(t, passive.FiveHour)
			require.Nil(t, passive.SevenDay)
			require.Zero(t, calls.Load())

			first, err := svc.GetUsage(ctx, child.ID)
			require.NoError(t, err)
			require.NotNil(t, first.FiveHour)
			require.Zero(t, first.FiveHour.Utilization)
			require.Equal(t, reset, first.FiveHour.ResetsAt.UTC())
			require.EqualValues(t, 31, first.FiveHour.WindowStats.Requests)
			require.Nil(t, first.SevenDay)

			direct, err := svc.GetUsageForAccount(ctx, child)
			require.NoError(t, err)
			require.NotNil(t, direct.FiveHour)
			require.Equal(t, first.FiveHour.ResetsAt, direct.FiveHour.ResetsAt)
			passive, err = svc.GetPassiveUsage(ctx, child.ID)
			require.NoError(t, err)
			require.NotNil(t, passive.FiveHour)
			require.Equal(t, first.FiveHour.ResetsAt, passive.FiveHour.ResetsAt)
			require.EqualValues(t, 1, calls.Load())

			child.Status = StatusDisabled
			cached, err := svc.GetUsage(ctx, child.ID, true)
			require.NoError(t, err)
			require.NotNil(t, cached.FiveHour)
			require.Equal(t, first.FiveHour.ResetsAt, cached.FiveHour.ResetsAt)
			require.EqualValues(t, 1, calls.Load())
			require.Equal(t, []int64{parent.ID, parent.ID, parent.ID, parent.ID}, stats.ids)
			if parentType == AccountTypeWeb {
				require.NotEmpty(t, repo.writes)
				for _, id := range repo.writes {
					require.Equal(t, parent.ID, id)
				}
				ordinary, err := svc.GetUsage(ctx, parent.ID)
				require.NoError(t, err)
				require.NotNil(t, ordinary.OpenAIImageGen)
				require.Equal(t, ordinary.OpenAIImageGen.ResetsAt, first.OpenAIImageGen.ResetsAt)
				require.Equal(t, ordinary.OpenAIFileUpload.LimitRequests, first.OpenAIFileUpload.LimitRequests)
			} else {
				require.Equal(t, []int64{parent.ID}, repo.writes)
			}
		})
	}
}

func TestOpenAIWeeklyOnlyUsageAcrossAccountTypes(t *testing.T) {
	for _, snapshot := range []string{"complete WHAM", "legacy snapshot"} {
		t.Run(snapshot, func(t *testing.T) {
			var calls atomic.Int32
			body := `{"rate_limit":{"primary_window":{"used_percent":36,"limit_window_seconds":604800}}}`
			svc, _, parent, siwc, excel := newSIWCUsageFixture(t, AccountTypeOAuth, excelInitialQuotaHandler(t, &calls, body))
			svc.usageLogRepo = &excelWindowStatsRepo{}
			if snapshot == "legacy snapshot" {
				parent.Extra["codex_7d_used_percent"] = 36.0
				svc.cache.openAIProbeCache.Store(parent.ID, time.Now())
			}

			ids := []int64{parent.ID, siwc.ID, excel.ID}
			rows, failures, err := svc.GetUsageBatch(context.Background(), ids, false)
			require.NoError(t, err)
			require.Empty(t, failures)
			for _, id := range ids {
				row := rows[id]
				require.NotNil(t, row)
				require.NotNil(t, row.SevenDay)
				require.False(t, row.SevenDay.UtilizationUnknown)
				require.Equal(t, 36.0, row.SevenDay.Utilization)
				if snapshot == "legacy snapshot" && id != excel.ID {
					requireUnknownCodexWindowStats(t, row.FiveHour)
				} else {
					require.Nil(t, row.FiveHour)
				}
			}
		})
	}
}

func TestSIWCUsageForceBatchSharesParentRead(t *testing.T) {
	var calls atomic.Int32
	body := `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000}}}`
	svc, repo, parent, child, excel := newSIWCUsageFixture(t, AccountTypeOAuth, excelInitialQuotaHandler(t, &calls, body))
	ids := []int64{parent.ID, child.ID, excel.ID, child.ID}
	for id := int64(310); id < 320; id++ {
		repo.accounts[id] = siwcUsageShadow(t, parent, id)
		ids = append(ids, id)
	}
	rows, failures, err := svc.GetUsageBatch(context.Background(), ids, true)
	require.NoError(t, err)
	require.Empty(t, failures)
	require.Len(t, rows, 13)
	for _, row := range rows {
		require.NotNil(t, row.FiveHour)
		require.Zero(t, row.FiveHour.Utilization)
	}
	require.EqualValues(t, 1, calls.Load())
	require.Equal(t, []int64{parent.ID}, repo.writes)
}

func TestSIWCUsageUnavailableBindingHidesSnapshot(t *testing.T) {
	for _, state := range []string{"identity changed", "missing", "nested"} {
		t.Run(state, func(t *testing.T) {
			var calls atomic.Int32
			svc, repo, parent, child, excel := newSIWCUsageFixture(t, AccountTypeOAuth, excelInitialQuotaHandler(t, &calls, `{}`))
			parent.Extra["codex_5h_used_percent"] = 32.0
			switch state {
			case "identity changed":
				RecordOpenAIAuthorizedIdentity(parent.Credentials, "changed@example.invalid")
			case "missing":
				delete(repo.accounts, parent.ID)
			case "nested":
				parent.ParentAccountID = &excel.ID
			}
			ctx := context.Background()
			for _, mode := range []func() (*UsageInfo, error){
				func() (*UsageInfo, error) { return svc.GetUsage(ctx, child.ID) },
				func() (*UsageInfo, error) { return svc.GetUsageForAccount(ctx, child, true) },
				func() (*UsageInfo, error) { return svc.GetPassiveUsage(ctx, child.ID) },
			} {
				usage, err := mode()
				require.NoError(t, err)
				require.Nil(t, usage.FiveHour)
				require.Nil(t, usage.SevenDay)
			}
			_, err := svc.openAIQuotaService.QueryUsage(ctx, child.ID)
			require.ErrorIs(t, err, errSIWCQuotaUnavailable)
			require.Zero(t, calls.Load())
		})
	}
}

func TestSIWCUsageDiscardsInFlightReadAfterParentRebind(t *testing.T) {
	var calls atomic.Int32
	var rebind func()
	body := `{"rate_limit":{"primary_window":{"used_percent":50,"limit_window_seconds":18000}}}`
	handler := excelInitialQuotaHandler(t, &calls, body)
	svc, repo, parent, child, _ := newSIWCUsageFixture(t, AccountTypeOAuth, func(w http.ResponseWriter, r *http.Request) {
		rebind()
		handler(w, r)
	})
	rebind = func() { RecordOpenAIAuthorizedIdentity(parent.Credentials, "changed@example.invalid") }
	usage, err := svc.GetUsage(context.Background(), child.ID, true)
	require.NoError(t, err)
	require.Nil(t, usage.FiveHour)
	require.Nil(t, usage.SevenDay)
	require.Equal(t, errorCodeQuotaRefreshFailed, usage.ErrorCode)
	require.EqualValues(t, 1, calls.Load())
	require.Empty(t, repo.writes)
}

func TestSIWCUsageKeepsVerifiedCacheWhenParentCannotRefresh(t *testing.T) {
	var calls atomic.Int32
	svc, _, parent, child, _ := newSIWCUsageFixture(t, AccountTypeOAuth, excelInitialQuotaHandler(t, &calls, `{}`))
	parent.Extra["codex_5h_used_percent"] = 4.0
	parent.Status = StatusDisabled
	ctx := context.Background()
	usage, err := svc.GetUsage(ctx, child.ID)
	require.NoError(t, err)
	require.NotNil(t, usage.FiveHour)
	require.Equal(t, 4.0, usage.FiveHour.Utilization)
	require.Empty(t, usage.Error)
	usage, err = svc.GetUsage(ctx, child.ID, true)
	require.NoError(t, err)
	require.Equal(t, 4.0, usage.FiveHour.Utilization)
	require.Equal(t, errorCodeQuotaRefreshFailed, usage.ErrorCode)
	_, err = svc.openAIQuotaService.QueryUsage(ctx, child.ID)
	require.ErrorIs(t, err, errSIWCQuotaUnavailable)
	require.Zero(t, calls.Load())
}

func TestSIWCUsageRequiresParentScope(t *testing.T) {
	var calls atomic.Int32
	svc, _, parent, child, _ := newSIWCUsageFixture(t, AccountTypeOAuth, excelInitialQuotaHandler(t, &calls, `{}`))
	parent.Extra["codex_5h_used_percent"] = 0.0
	svc.usageLogRepo = &excelWindowStatsRepo{}
	childRule := adminaccess.Rule{GroupIDs: child.GroupIDs, AccountTypes: []string{AccountTypeOAuth}, Permissions: []string{"accounts.stats.read", "accounts.usage.read", "openai.quota.read"}}
	parentRule := adminaccess.Rule{GroupIDs: parent.GroupIDs, AccountTypes: []string{AccountTypeOAuth}, Permissions: []string{"accounts.usage.read"}}
	ctx := func(rules ...adminaccess.Rule) context.Context {
		return adminaccess.WithPrincipal(context.Background(), &adminaccess.Principal{Policy: adminaccess.Policy{Rules: rules}})
	}
	_, err := svc.GetUsage(ctx(childRule), child.ID)
	require.Equal(t, "SCOPED_ACCOUNT_NOT_FOUND", infraerrors.Reason(err))
	_, err = svc.GetUsage(ctx(parentRule), child.ID)
	require.Equal(t, "SCOPED_ACCOUNT_NOT_FOUND", infraerrors.Reason(err))
	_, _, err = svc.GetUsageBatch(ctx(childRule), []int64{child.ID}, true)
	require.Equal(t, "SCOPED_ACCOUNT_NOT_FOUND", infraerrors.Reason(err))
	_, err = svc.openAIQuotaService.QueryUsage(ctx(childRule, parentRule), child.ID)
	require.Equal(t, "SCOPED_ACCOUNT_NOT_FOUND", infraerrors.Reason(err))
	_, err = svc.GetTodayStats(ctx(childRule, parentRule), child.ID)
	require.Equal(t, "SCOPED_ACCOUNT_NOT_FOUND", infraerrors.Reason(err))
	usage, err := svc.GetPassiveUsage(ctx(childRule, parentRule), child.ID)
	require.NoError(t, err)
	require.NotNil(t, usage.FiveHour)
	require.Zero(t, usage.FiveHour.Utilization)
	require.Nil(t, usage.FiveHour.WindowStats)
	require.Zero(t, calls.Load())
}

func TestSIWCUsageScopedWebParentWithoutWorkspace(t *testing.T) {
	var calls atomic.Int32
	body := `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000}}}`
	svc, _, parent, child, _ := newSIWCUsageFixture(t, AccountTypeWeb, excelInitialQuotaHandler(t, &calls, body))
	delete(parent.Credentials, "chatgpt_account_id")
	RecordOpenAIAuthorizedIdentity(parent.Credentials, "quota-owner@example.invalid")
	identity, err := SIWCShadowParentIdentity(parent)
	require.NoError(t, err)
	child.Credentials[SIWCShadowParentIdentityCredentialKey] = identity
	policy := adminaccess.Policy{Rules: []adminaccess.Rule{{
		AccountTypes: []string{AccountTypeOAuth, AccountTypeWeb}, AllGroups: true,
		Permissions: []string{"accounts.usage.read", "openai.quota.read"},
	}}}
	ctx := adminaccess.WithPrincipal(context.Background(), &adminaccess.Principal{Policy: policy})
	usage, err := svc.GetUsage(ctx, child.ID, true)
	require.NoError(t, err)
	require.Empty(t, usage.Error)
	require.NotNil(t, usage.FiveHour)
	require.Zero(t, usage.FiveHour.Utilization)
	require.EqualValues(t, 1, calls.Load())
}

func TestSIWCQuotaQueryRefreshUsesParentSnapshot(t *testing.T) {
	var calls atomic.Int32
	body := `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000}}}`
	svc, repo, parent, child, _ := newSIWCUsageFixture(t, AccountTypeOAuth, excelInitialQuotaHandler(t, &calls, body))
	ctx := context.Background()
	quota, err := svc.openAIQuotaService.QueryUsage(ctx, child.ID)
	require.NoError(t, err)
	require.NotNil(t, quota.RateLimit)
	require.NotNil(t, quota.RateLimit.PrimaryWindow)
	require.NoError(t, svc.openAIQuotaService.CacheCreditsSnapshot(ctx, child.ID, quota))
	require.NoError(t, svc.openAIQuotaService.CacheQuotaRefreshResetCredits(ctx, child.ID, quota))
	require.Equal(t, []int64{parent.ID, parent.ID}, repo.writes)
	usage, err := svc.GetPassiveUsage(ctx, child.ID)
	require.NoError(t, err)
	require.NotNil(t, usage.FiveHour)
	require.Zero(t, usage.FiveHour.Utilization)
	require.Nil(t, usage.SevenDay)
	_, err = svc.openAIQuotaService.ResetCredit(ctx, child.ID)
	require.ErrorIs(t, err, errSIWCQuotaResetUnsupported)
	require.EqualValues(t, 1, calls.Load())
}

type siwcUsageLedgerRepo struct {
	*excelTodayBatchLogRepo
	failureIDs     []int64
	historyID      int64
	dailyFailureID int64
}

func (r *siwcUsageLedgerRepo) GetAccountUpstreamErrorCountsBatch(_ context.Context, ids []int64, _ time.Time) (map[int64]int64, error) {
	r.failureIDs = append([]int64(nil), ids...)
	return map[int64]int64{100: 6, 301: 99}, nil
}

func (r *siwcUsageLedgerRepo) GetAccountUsageStats(_ context.Context, id int64, _, _ time.Time) (*usagestats.AccountUsageStatsResponse, error) {
	r.historyID = id
	return &usagestats.AccountUsageStatsResponse{}, nil
}

func (r *siwcUsageLedgerRepo) GetAccountDailyUpstreamErrorCounts(_ context.Context, id int64, _, _ time.Time) (map[string]int64, error) {
	r.dailyFailureID = id
	return nil, nil
}

func TestSIWCUsageStatsShareParentLedger(t *testing.T) {
	svc, _, parent, child, excel := newSIWCUsageFixture(t, AccountTypeOAuth, http.NotFound)
	logs := &siwcUsageLedgerRepo{excelTodayBatchLogRepo: &excelTodayBatchLogRepo{excelTodayLogRepo: &excelTodayLogRepo{
		stats: map[int64]*usagestats.AccountStats{parent.ID: {Requests: 4}, child.ID: {Requests: 99}},
	}}}
	svc.usageLogRepo, svc.opsMonitoring = logs, opsMonitoringStatusStub(true)
	ctx := context.Background()
	today, err := svc.GetTodayStats(ctx, child.ID)
	require.NoError(t, err)
	require.EqualValues(t, 4, today.Requests)
	require.EqualValues(t, 6, *today.UpstreamErrors)
	require.Equal(t, []int64{parent.ID}, logs.singleIDs)
	require.Equal(t, []int64{parent.ID}, logs.failureIDs)

	rows, cacheable, err := svc.GetTodayStatsBatchWithCacheEligibility(ctx, []int64{child.ID, parent.ID, excel.ID})
	require.NoError(t, err)
	require.False(t, cacheable)
	require.Equal(t, today, rows[child.ID])
	require.Equal(t, today, rows[parent.ID])
	require.Equal(t, today.Requests, rows[excel.ID].Requests)
	require.Zero(t, *rows[excel.ID].UpstreamErrors)
	require.Equal(t, []int64{parent.ID}, logs.batchIDs)
	require.Equal(t, []int64{parent.ID, excel.ID}, logs.failureIDs)

	now := time.Now()
	_, err = svc.GetAccountUsageStats(ctx, child.ID, now.AddDate(0, 0, -10), now)
	require.NoError(t, err)
	require.Equal(t, parent.ID, logs.historyID)
	require.Equal(t, parent.ID, logs.dailyFailureID)

	RecordOpenAIAuthorizedIdentity(parent.Credentials, "different@example.invalid")
	_, err = svc.GetTodayStats(ctx, child.ID)
	require.ErrorIs(t, err, errSIWCQuotaUnavailable)
	rows, cacheable, err = svc.GetTodayStatsBatchWithCacheEligibility(ctx, []int64{child.ID, parent.ID})
	require.NoError(t, err)
	require.False(t, cacheable)
	require.NotContains(t, rows, child.ID)
	require.Equal(t, today, rows[parent.ID])
	rows, cacheable, err = svc.GetTodayStatsBatchWithCacheEligibility(ctx, []int64{parent.ID})
	require.NoError(t, err)
	require.True(t, cacheable)
	require.Equal(t, today, rows[parent.ID])
}
