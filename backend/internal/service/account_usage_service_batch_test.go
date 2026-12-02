package service

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)


func TestAccountUsageBatchExcelParentPreservesQuerySemantics(t *testing.T) {
	for _, ids := range [][]int64{{100, 200}, {200, 100}} {
		for iteration := 0; iteration < 20; iteration++ {
			now := time.Now().UTC()
			parentID := int64(100)
			parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{"codex_5h_used_percent": 37.0, "codex_7d_used_percent": 19.0, "codex_5h_reset_at": now.Add(time.Hour).Format(time.RFC3339), "codex_7d_reset_at": now.Add(24 * time.Hour).Format(time.RFC3339), "codex_usage_updated_at": now.Format(time.RFC3339)}}
			shadow := &Account{ID: 200, Platform: PlatformOpenAI, Type: AccountTypeOAuth, ParentAccountID: &parentID, UpstreamProtocol: UpstreamProtocolExcel}
			repo := &excelTodayAccountRepo{accounts: map[int64]*Account{100: parent, 200: shadow}}
			svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache(), openAIProbeMethodReader: openAIUsageProbeMethodReaderStub{method: "wham"}}
			result, failures, err := svc.GetUsageBatch(context.Background(), ids, false)
			require.NoError(t, err)
			require.Empty(t, failures)
			require.NotSame(t, result[100], result[200], "parent and cached-only shadow have different query semantics")
			require.NotEmpty(t, result[100].UpdateMethod)
			require.Equal(t, "usage", result[200].UpdateMethod)
			require.Equal(t, 37.0, result[100].FiveHour.Utilization)
			require.Equal(t, 37.0, result[200].FiveHour.Utilization)
		}
	}
}

// Minimal UsageLogRepository stub for batch usage tests (HEAD lacks geminiUsageLogRepoStub).
type usageBatchLogRepoStub struct{}

var _ UsageLogRepository = (*usageBatchLogRepoStub)(nil)

func (r *usageBatchLogRepoStub) Create(context.Context, *UsageLog) (bool, error) {
	return false, nil
}
func (r *usageBatchLogRepoStub) GetByID(context.Context, int64) (*UsageLog, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) Delete(context.Context, int64) error { return nil }
func (r *usageBatchLogRepoStub) ListByUser(context.Context, int64, pagination.PaginationParams) ([]UsageLog, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *usageBatchLogRepoStub) ListByAPIKey(context.Context, int64, pagination.PaginationParams) ([]UsageLog, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *usageBatchLogRepoStub) ListByAccount(context.Context, int64, pagination.PaginationParams) ([]UsageLog, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *usageBatchLogRepoStub) ListByUserAndTimeRange(context.Context, int64, time.Time, time.Time) ([]UsageLog, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *usageBatchLogRepoStub) ListByAPIKeyAndTimeRange(context.Context, int64, time.Time, time.Time) ([]UsageLog, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *usageBatchLogRepoStub) ListByAccountAndTimeRange(context.Context, int64, time.Time, time.Time) ([]UsageLog, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *usageBatchLogRepoStub) ListByModelAndTimeRange(context.Context, string, time.Time, time.Time) ([]UsageLog, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *usageBatchLogRepoStub) GetAccountWindowStats(context.Context, int64, time.Time) (*usagestats.AccountStats, error) {
	return &usagestats.AccountStats{}, nil
}
func (r *usageBatchLogRepoStub) GetAccountTodayStats(context.Context, int64) (*usagestats.AccountStats, error) {
	return &usagestats.AccountStats{}, nil
}
func (r *usageBatchLogRepoStub) GetDashboardStats(context.Context) (*usagestats.DashboardStats, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetUsageTrendWithFilters(context.Context, time.Time, time.Time, string, int64, int64, int64, int64, string, *int16, *bool, *int8) ([]usagestats.TrendDataPoint, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetModelStatsWithFilters(context.Context, time.Time, time.Time, int64, int64, int64, int64, *int16, *bool, *int8) ([]usagestats.ModelStat, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetEndpointStatsWithFilters(context.Context, time.Time, time.Time, int64, int64, int64, int64, string, *int16, *bool, *int8) ([]usagestats.EndpointStat, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetUpstreamEndpointStatsWithFilters(context.Context, time.Time, time.Time, int64, int64, int64, int64, string, *int16, *bool, *int8) ([]usagestats.EndpointStat, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetGroupStatsWithFilters(context.Context, time.Time, time.Time, int64, int64, int64, int64, *int16, *bool, *int8) ([]usagestats.GroupStat, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetUserBreakdownStats(context.Context, time.Time, time.Time, usagestats.UserBreakdownDimension, int) ([]usagestats.UserBreakdownItem, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetAllGroupUsageSummary(context.Context, time.Time) ([]usagestats.GroupUsageSummary, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetAPIKeyUsageTrend(context.Context, time.Time, time.Time, string, int) ([]usagestats.APIKeyUsageTrendPoint, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetUserUsageTrend(context.Context, time.Time, time.Time, string, int, string) ([]usagestats.UserUsageTrendPoint, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetUserSpendingRanking(context.Context, time.Time, time.Time, int) (*usagestats.UserSpendingRankingResponse, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetBatchUserUsageStats(context.Context, []int64, time.Time, time.Time) (map[int64]*usagestats.BatchUserUsageStats, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetBatchAPIKeyUsageStats(context.Context, []int64, time.Time, time.Time) (map[int64]*usagestats.BatchAPIKeyUsageStats, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetUserDashboardStats(context.Context, int64) (*usagestats.UserDashboardStats, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetAPIKeyDashboardStats(context.Context, int64) (*usagestats.UserDashboardStats, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetUserUsageTrendByUserID(context.Context, int64, time.Time, time.Time, string) ([]usagestats.TrendDataPoint, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetUserModelStats(context.Context, int64, time.Time, time.Time) ([]usagestats.ModelStat, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) ListWithFilters(context.Context, pagination.PaginationParams, usagestats.UsageLogFilters) ([]UsageLog, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *usageBatchLogRepoStub) GetGlobalStats(context.Context, time.Time, time.Time) (*usagestats.UsageStats, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetStatsWithFilters(context.Context, usagestats.UsageLogFilters) (*usagestats.UsageStats, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetAccountUsageStats(context.Context, int64, time.Time, time.Time) (*usagestats.AccountUsageStatsResponse, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetUserStatsAggregated(context.Context, int64, time.Time, time.Time) (*usagestats.UsageStats, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetUserActualCostSummary(context.Context, int64, time.Time, time.Time, time.Time, time.Time) (*usagestats.UserActualCostSummary, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetAPIKeyStatsAggregated(context.Context, int64, time.Time, time.Time) (*usagestats.UsageStats, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetAccountStatsAggregated(context.Context, int64, time.Time, time.Time) (*usagestats.UsageStats, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetModelStatsAggregated(context.Context, string, time.Time, time.Time) (*usagestats.UsageStats, error) {
	return nil, nil
}
func (r *usageBatchLogRepoStub) GetDailyStatsAggregated(context.Context, int64, time.Time, time.Time) ([]map[string]any, error) {
	return nil, nil
}

func TestAccountUsageService_GetUsageBatch_OpenAIWebWithoutHistoryQueriesAndPersistsUsage(t *testing.T) {
	var requestCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if got := r.Header.Get("X-Openai-Target-Path"); got != "/backend-api/conversation/init" {
			t.Errorf("X-Openai-Target-Path = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(chatgptInitSampleBody))
	}))
	defer server.Close()
	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	repo := &accountUsageCodexProbeRepo{
		updateExtraCh: make(chan map[string]any, 1),
		stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
			ID:          7101,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeWeb,
			Status:      StatusActive,
			Schedulable: false,
			Credentials: map[string]any{
				"access_token": "login-access-token",
				"session": map[string]any{
					"cookie_header": "secret=session",
				},
			},
			Extra: map[string]any{
				"openai_device_id":  "device-1",
				"openai_session_id": "session-1",
			},
		}}},
	}
	whamCalls := mockOpenAIWebBatchWham(t, &repo.accounts[0], server.URL+"/backend-api/conversation/init")
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	usageByAccount, errorsByAccount, err := svc.GetUsageBatch(context.Background(), []int64{7101}, false)
	require.EqualValues(t, 1, whamCalls.Load())
	if err != nil {
		t.Fatalf("GetUsageBatch() error = %v", err)
	}
	if got := errorsByAccount[7101]; got != "" {
		t.Fatalf("unexpected account error %q", got)
	}
	usage := usageByAccount[7101]
	if usage == nil || usage.OpenAIChatGPTInitUpdatedAt == nil || usage.OpenAIImageGen == nil || usage.OpenAIFileUpload == nil {
		t.Fatalf("expected queried OpenAI Web usage, got %#v", usage)
	}
	if got := requestCount.Load(); got != 1 {
		t.Fatalf("upstream request count = %d, want 1", got)
	}
	select {
	case updates := <-repo.updateExtraCh:
		if updates["chatgpt_init_updated_at"] == nil {
			t.Fatalf("expected persisted chatgpt init timestamp, got %#v", updates)
		}
	case <-time.After(time.Second):
		t.Fatal("expected batch first query to persist usage")
	}
}

func TestAccountUsageService_GetUsageBatch_OpenAIWebInitialFailureUsesUsageErrorContract(t *testing.T) {
	var initCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		initCalls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"detail":"rate limited"}`))
	}))
	defer server.Close()
	restore := openAIChatGPTConversationInitURLForTest(server.URL + "/backend-api/conversation/init")
	defer restore()

	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
		ID:          7102,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeWeb,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"access_token": "login-access-token",
		},
		Extra: map[string]any{
			"openai_device_id":  "device-1",
			"openai_session_id": "session-1",
		},
	}}}}
	whamCalls := mockOpenAIWebBatchWham(t, &repo.accounts[0], server.URL+"/backend-api/conversation/init")
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}

	usageByAccount, errorsByAccount, err := svc.GetUsageBatch(context.Background(), []int64{7102}, false)
	require.EqualValues(t, 1, whamCalls.Load())
	require.EqualValues(t, 1, initCalls.Load())
	if err != nil {
		t.Fatalf("GetUsageBatch() error = %v", err)
	}
	if got := errorsByAccount[7102]; got != "" {
		t.Fatalf("expected UsageInfo error contract, errors map = %q", got)
	}
	usage := usageByAccount[7102]
	if usage == nil || usage.ErrorCode != "OPENAI_WEB_USAGE_REFRESH_FAILED" || usage.Error == "" {
		t.Fatalf("expected per-usage refresh error, got %#v", usage)
	}
}

func TestAccountUsageService_GetUsageBatch_AllStatusesReusePassiveSnapshotsWithAndWithoutForce(t *testing.T) {
	t.Parallel()

	repo := &stubOpenAIAccountRepo{
		accounts: []Account{
			{
				ID:          7201,
				Platform:    PlatformAnthropic,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: true,
				Extra:       map[string]any{"passive_usage_7d_utilization": 0.25},
			},
			{
				ID:          7202,
				Platform:    PlatformAnthropic,
				Type:        AccountTypeOAuth,
				Status:      StatusError,
				Schedulable: true,
				Extra:       map[string]any{"passive_usage_7d_utilization": 0.35},
			},
			{
				ID:          7203,
				Platform:    PlatformAnthropic,
				Type:        AccountTypeOAuth,
				Status:      StatusDisabled,
				Schedulable: true,
				Extra:       map[string]any{"passive_usage_7d_utilization": 0.45},
			},
			{
				ID:          7204,
				Platform:    PlatformAnthropic,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: false,
				Extra:       map[string]any{"passive_usage_7d_utilization": 0.55},
			},
		},
	}
	svc := &AccountUsageService{
		accountRepo:  repo,
		usageLogRepo: &usageBatchLogRepoStub{},
		cache:        NewUsageCache(),
	}
	accountIDs := []int64{7201, 7202, 7203, 7204}

	for _, force := range []bool{false, true} {
		usageByAccount, errorsByAccount, err := svc.GetUsageBatch(context.Background(), accountIDs, force)
		if err != nil || len(errorsByAccount) != 0 {
			t.Fatalf("GetUsageBatch(force=%v): errors=%v err=%v", force, errorsByAccount, err)
		}
		for accountID, utilization := range map[int64]float64{7201: 25, 7202: 35, 7203: 45, 7204: 55} {
			usage := usageByAccount[accountID]
			if usage == nil || usage.Source != "passive" || usage.SevenDay == nil {
				t.Fatalf("force=%v: expected passive snapshot for account %d, got %#v", force, accountID, usage)
			}
			// Extra stores fractions; multiplying 0.55 by 100 can yield 55.00000000000001.
			if got := usage.SevenDay.Utilization; math.IsNaN(got) || math.Abs(got-utilization) > 1e-9 {
				t.Fatalf("force=%v account=%d: utilization=%.17g, want %g", force, accountID, got, utilization)
			}
		}
	}
}


func TestAccountUsageService_GetUsageBatch_BestEffortByAccount(t *testing.T) {
	t.Parallel()

	resetAt := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)

	repo := &stubOpenAIAccountRepo{
		accounts: []Account{
			{
				ID:          7001,
				Platform:    PlatformAnthropic,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: true,
				Extra: map[string]any{
					"passive_usage_7d_utilization": 0.62,
				},
			},
			{
				ID:          7002,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: true,
				Extra: map[string]any{
					"codex_usage_updated_at":  time.Now().UTC().Format(time.RFC3339),
					"codex_5h_used_percent":   18.0,
					"codex_5h_reset_at":       resetAt.Format(time.RFC3339),
					"codex_7d_used_percent":   34.0,
					"codex_7d_reset_at":       resetAt.Add(24 * time.Hour).Format(time.RFC3339),
					"workspace_id":            "org-test",
					"chatgpt_account_id":      "acct-test",
					"openai_snapshot_version": "test",
				},
			},
			{
				ID:          7003,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Schedulable: true,
			},
		},
	}

	svc := &AccountUsageService{
		accountRepo:  repo,
		usageLogRepo: &usageBatchLogRepoStub{},
		cache:        NewUsageCache(),
	}

	usageByAccount, errorsByAccount, err := svc.GetUsageBatch(context.Background(), []int64{7001, 7002, 7003, 7002}, false)
	if err != nil {
		t.Fatalf("GetUsageBatch() error = %v", err)
	}

	if usageByAccount[7001] == nil || usageByAccount[7001].Source != "passive" {
		t.Fatalf("expected anthropic passive usage, got %#v", usageByAccount[7001])
	}

	if usageByAccount[7002] == nil || usageByAccount[7002].FiveHour == nil || usageByAccount[7002].FiveHour.Utilization != 18.0 {
		t.Fatalf("expected openai snapshot usage, got %#v", usageByAccount[7002])
	}

	if !strings.Contains(strings.ToLower(errorsByAccount[7003]), "does not support usage query") {
		t.Fatalf("expected API key account error to be preserved, got %q", errorsByAccount[7003])
	}
}

// Model ClearError's persisted effect so this regression catches both the write
// and mutations of the account returned by the repository.
type usageErrorAccountRepo struct {
	stubOpenAIAccountRepo
	clearCalls int
}

func (r *usageErrorAccountRepo) ClearError(ctx context.Context, id int64) error {
	r.clearCalls++
	account, err := r.GetByID(ctx, id)
	if err != nil {
		return err
	}
	account.Status = StatusActive
	account.ErrorMessage = ""
	return nil
}

func TestAccountUsageService_OpenAIQueriesPreserveRefreshError(t *testing.T) {
	for _, scenario := range []string{"cached_expired_access", "cached_valid_access_invalid_refresh", "failed_probe_missing_access", "probe_throttled"} {
		for _, query := range []string{"usage", "usage_batch", "forced_usage_batch", "today", "today_batch"} {
			t.Run(scenario+"/"+query, func(t *testing.T) {
				const message = "Token refresh failed (non-retryable): refresh_token_invalidated"
				account := Account{
					ID: 7358, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
					Status: StatusError, ErrorMessage: message,
					Credentials: map[string]any{"refresh_token": "invalid-refresh-token"},
				}
				cache := NewUsageCache()
				if strings.HasPrefix(scenario, "cached_") {
					account.Credentials["access_token"] = "cached-access-token"
					expiresAt := time.Now().Add(-time.Hour)
					if scenario == "cached_valid_access_invalid_refresh" {
						expiresAt = time.Now().Add(time.Hour)
					}
					account.Credentials["expires_at"] = expiresAt.Format(time.RFC3339)
					account.Extra = map[string]any{"codex_5h_used_percent": 18.0, "codex_7d_used_percent": 34.0}
				}
				if scenario == "probe_throttled" {
					cache.openAIProbeCache.Store(account.ID, time.Now())
				}
				// Forced requests take the probe path, but fail locally without
				// credentials; no external network is needed for this regression.
				if query == "forced_usage_batch" {
					delete(account.Credentials, "access_token")
				}
				repo := &usageErrorAccountRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{account}}}
				svc := &AccountUsageService{accountRepo: repo, usageLogRepo: &usageBatchLogRepoStub{}, cache: cache}
				ctx := context.Background()
				switch query {
				case "usage":
					usage, err := svc.GetUsage(ctx, account.ID)
					if err != nil || usage == nil {
						t.Fatalf("GetUsage: usage=%v err=%v", usage, err)
					}
				case "usage_batch", "forced_usage_batch":
					usage, failures, err := svc.GetUsageBatch(ctx, []int64{account.ID}, query == "forced_usage_batch")
					if err != nil || len(failures) != 0 || usage[account.ID] == nil {
						t.Fatalf("GetUsageBatch: usage=%v failures=%v err=%v", usage, failures, err)
					}
				case "today":
					if _, err := svc.GetTodayStats(ctx, account.ID); err != nil {
						t.Fatal(err)
					}
				case "today_batch":
					if _, err := svc.GetTodayStatsBatch(ctx, []int64{account.ID}); err != nil {
						t.Fatal(err)
					}
				}
				stored, err := repo.GetByID(ctx, account.ID)
				if err != nil {
					t.Fatal(err)
				}
				if repo.clearCalls != 0 || stored.Status != StatusError || stored.ErrorMessage != message {
					t.Fatalf("query erased refresh error: clearCalls=%d status=%q error=%q", repo.clearCalls, stored.Status, stored.ErrorMessage)
				}
			})
		}
	}
}
