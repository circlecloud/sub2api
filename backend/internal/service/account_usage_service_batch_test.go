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

	httppool "github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

type usagePredictionRoundTripper func(*http.Request) (*http.Response, error)

func (f usagePredictionRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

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

func TestAccountUsageBatchExcelForceRefreshPreservesParentPath(t *testing.T) {
	for _, ids := range [][]int64{{100, 200}, {200, 100}} {
		t.Run(fmt.Sprint(ids), func(t *testing.T) {
			var calls atomic.Int32
			body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":25,"limit_window_seconds":18000,"reset_at":%d},"secondary_window":{"used_percent":50,"limit_window_seconds":604800,"reset_at":%d}}}`, time.Now().Add(time.Hour).Unix(), time.Now().Add(24*time.Hour).Unix())
			svc, repo, parent, _ := newExcelInitialUsageFixture(t, excelInitialQuotaHandler(t, &calls, body))
			parent.Type = AccountTypeOAuth
			result, failures, err := svc.GetUsageBatch(context.Background(), ids, true)
			require.NoError(t, err)
			require.Empty(t, failures)
			require.Empty(t, result[100].Error)
			require.EqualValues(t, 2, calls.Load(), "each explicit row refresh retains its original query path")
			require.NotEmpty(t, repo.writes, "the accepted current observation is persisted")
			for _, ownerID := range repo.writes {
				require.Equal(t, parent.ID, ownerID, "each accepted observation targets the shared parent")
			}
			require.NotNil(t, result[100].FiveHour, "the explicit parent refresh returns its usage window")
			require.NotNil(t, result[200].FiveHour, "the explicit Excel refresh returns its usage window")
			require.Equal(t, 25.0, result[100].FiveHour.Utilization)
			require.Equal(t, 25.0, result[200].FiveHour.Utilization)
		})
	}
}

func TestAccountUsageService_PredictionSingleBatchAndForceRefresh(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	account := usagePredictionTestAccount(now)
	account.CreatedAt = now.Add(-90 * 24 * time.Hour)
	account.Credentials = map[string]any{"access_token": "prediction-test-token", "chatgpt_account_id": "prediction-test-account"}
	// Isolate the pooled client by proxy key; no real upstream request is made.
	account.Proxy = &Proxy{ID: 8701, Protocol: "http", Host: "prediction-test.invalid", Port: 18701}
	client, err := httppool.GetClient(httppool.Options{
		ProxyURL: account.Proxy.URL(), Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second,
	})
	require.NoError(t, err)
	originalTransport := client.Transport
	t.Cleanup(func() { client.Transport = originalTransport })
	end := now.Add(24 * time.Hour)
	duration := usagePredictionWindow
	probeCalls := 0
	client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) {
		probeCalls++
		if req.URL.String() != chatgptWhamUsageURL {
			return nil, fmt.Errorf("unexpected prediction probe URL: %s", req.URL)
		}
		body := fmt.Sprintf(`{"rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_at":%d},"secondary_window":{"used_percent":3,"limit_window_seconds":%d,"reset_at":%d}}}`, now.Add(time.Hour).Unix(), int64(duration/time.Second), end.Unix())
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})

	accounts := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{account}}}
	logs := &usagePredictionLogRepoStub{history: usablePredictionTestHistory()}
	svc := &AccountUsageService{accountRepo: accounts, usageLogRepo: logs, cache: NewUsageCache()}
	for _, tc := range []struct {
		name  string
		batch bool
		force bool
	}{
		{"single", false, false}, {"batch", true, false},
		{"single force", false, true}, {"batch 30d", true, false}, {"batch force", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.force {
				end = end.Add(time.Hour)
				if tc.batch {
					duration = usagePredictionWindow
				} else {
					duration = 30 * 24 * time.Hour
				}
			}
			before := logs.historyCalls
			var usage *UsageInfo
			if tc.batch {
				result, failures, err := svc.GetUsageBatch(context.Background(), []int64{account.ID, account.ID}, tc.force)
				require.NoError(t, err)
				require.Empty(t, failures)
				require.Len(t, result, 1)
				usage = result[account.ID]
			} else {
				var err error
				usage, err = svc.GetUsage(context.Background(), account.ID, tc.force)
				require.NoError(t, err)
			}
			require.Empty(t, usage.Error)
			require.Empty(t, usage.ErrorCode)
			require.LessOrEqual(t, logs.historyCalls-before, 1)
			prediction := usage.SevenDay.Prediction
			if tc.force {
				require.Equal(t, before+1, logs.historyCalls)
				require.NotNil(t, prediction)
				require.NotNil(t, prediction.Current)
				require.Equal(t, account.ID, logs.accountID)
				require.Equal(t, "estimate", prediction.Current.Kind)
				require.Equal(t, 3.0, usage.SevenDay.Utilization)
				require.Equal(t, 3.0, prediction.Current.UsedPercent)
				require.Equal(t, int64(2333), prediction.Current.Requests)
				require.True(t, prediction.CurrentStart.Equal(end.Add(-duration)))
				require.True(t, prediction.CurrentEnd.Equal(end))
				require.True(t, logs.start.Equal(end.Add(-duration)))
				require.True(t, prediction.Current.SampleStart.Equal(logs.start))
				require.True(t, prediction.Current.SampleEnd.Equal(logs.end))
				require.False(t, logs.end.After(time.Now()))
				require.Empty(t, prediction.RecentResets)
				require.NotNil(t, usage.SevenDay.WindowMinutes)
				require.Equal(t, int(duration/time.Minute), *usage.SevenDay.WindowMinutes)
				require.Equal(t, int(duration/time.Minute), prediction.Current.WindowMinutes)
			}
			require.True(t, logs.windowStarts[len(logs.windowStarts)-1].Equal(end.Add(-duration)))
			require.Equal(t, int64(408), usage.SevenDay.WindowStats.Requests)
			require.Nil(t, usage.FiveHour.Prediction)
		})
	}
	require.Equal(t, 2, probeCalls)

	logs.historyErr = fmt.Errorf("history query failed")
	before := logs.historyCalls
	result, failures, err := svc.GetUsageBatch(context.Background(), []int64{account.ID}, false)
	require.NoError(t, err)
	require.Empty(t, failures)
	require.Empty(t, result[account.ID].Error)
	require.Equal(t, before+1, logs.historyCalls)
	require.Nil(t, result[account.ID].SevenDay.Prediction)
	require.Equal(t, int64(408), result[account.ID].SevenDay.WindowStats.Requests)
}

func TestAccountUsageService_PredictionBatchMixedWindows(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	var accounts []Account
	for i, minutes := range []int{10080, 43200, 1500, 0} {
		account := usagePredictionTestAccount(now)
		account.ID += int64(i)
		account.CreatedAt = now.Add(-90 * 24 * time.Hour)
		account.Extra["codex_7d_window_minutes"] = minutes
		markOpenAIQuotaPredictionSample(account.Extra)
		accounts = append(accounts, account)
	}
	repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: accounts}}
	logs := &usagePredictionLogRepoStub{history: usablePredictionTestHistory()}
	svc := &AccountUsageService{accountRepo: repo, usageLogRepo: logs, cache: NewUsageCache(), quotaPredictionService: NewQuotaPredictionService(&predictionConcurrentCache{}, logs)}
	result, failures, err := svc.GetUsageBatch(context.Background(), []int64{8701, 8702, 8703, 8704}, false)
	require.NoError(t, err)
	require.Empty(t, failures)
	require.Len(t, result, 4)
	for _, account := range accounts {
		require.NotNil(t, result[account.ID])
		progress := result[account.ID].SevenDay
		require.NotNil(t, progress)
		require.NotNil(t, progress.WindowMinutes)
		minutes := account.Extra["codex_7d_window_minutes"].(int)
		require.Equal(t, minutes, *progress.WindowMinutes)
		if minutes == 0 {
			require.Nil(t, progress.Prediction)
			require.Nil(t, progress.WindowStats)
			continue
		}
		require.NotNil(t, progress.WindowStats)
		require.NotNil(t, progress.Prediction)
		require.NotNil(t, progress.Prediction.Current)
		duration := time.Duration(minutes) * time.Minute
		end := now.Add(24 * time.Hour)
		require.Equal(t, 3.0, progress.Utilization)
		require.Equal(t, duration, progress.Prediction.CurrentEnd.Sub(progress.Prediction.CurrentStart))
		require.True(t, progress.Prediction.CurrentStart.Equal(end.Add(-duration)))
		require.True(t, progress.Prediction.CurrentEnd.Equal(end))
		require.True(t, progress.Prediction.Current.SampleStart.Equal(end.Add(-duration)))
		require.True(t, progress.Prediction.Current.SampleEnd.Equal(now))
		require.Equal(t, minutes, progress.Prediction.Current.WindowMinutes)
		require.Equal(t, "estimate", progress.Prediction.Current.Kind)
		require.Equal(t, 3.0, progress.Prediction.Current.UsedPercent)
		require.Equal(t, int64(2333), progress.Prediction.Current.Requests)
		require.Empty(t, progress.Prediction.RecentResets)
	}
	require.Equal(t, 3, logs.historyCalls)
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

func mockOpenAIWebBatchWham(t *testing.T, account *Account, initURL string) *atomic.Int32 {
	t.Helper()
	account.Proxy = &Proxy{ID: account.ID, Protocol: "http", Host: fmt.Sprintf("openai-web-batch-%d.invalid", account.ID), Port: 18702}
	client, err := httppool.GetClient(httppool.Options{
		ProxyURL: account.Proxy.URL(), Timeout: 15 * time.Second, ResponseHeaderTimeout: 10 * time.Second,
	})
	require.NoError(t, err)
	originalTransport := client.Transport
	direct := http.DefaultTransport.(*http.Transport).Clone()
	direct.Proxy = nil
	t.Cleanup(func() {
		client.Transport = originalTransport
		direct.CloseIdleConnections()
	})
	calls := &atomic.Int32{}
	client.Transport = usagePredictionRoundTripper(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case chatgptWhamUsageURL:
			calls.Add(1)
			if req.Method != http.MethodGet {
				t.Errorf("WHAM method = %s, want GET", req.Method)
			}
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"detail":"WHAM unavailable"}`)), Request: req}, nil
		default:
			t.Errorf("unexpected OpenAI Web batch URL: %s", req.URL)
			return nil, fmt.Errorf("unexpected OpenAI Web batch URL: %s", req.URL)
		}
	})
	withOpenAIWebBackendAPIClientFactory(t, func(proxyURL string) (*req.Client, error) {
		require.Equal(t, account.Proxy.URL(), proxyURL)
		client := req.C().SetTimeout(time.Second)
		client.GetTransport().WrapRoundTripFunc(func(http.RoundTripper) req.HttpRoundTripFunc {
			return func(request *http.Request) (*http.Response, error) {
				if request.URL.String() != initURL {
					t.Errorf("unexpected OpenAI Web init URL: %s", request.URL)
					return nil, fmt.Errorf("unexpected OpenAI Web init URL: %s", request.URL)
				}
				return direct.RoundTrip(request)
			}
		})
		return client, nil
	})
	return calls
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

func TestAccountUsageService_GetUsageBatch_StatusBoundaryMatchesGetUsage(t *testing.T) {
	stubWebCodexProbe(t)
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(chatgptInitSampleBody))
	}))
	defer server.Close()
	restore := openAIChatGPTConversationInitURLForTest(server.URL)
	defer restore()

	for _, status := range []string{"", StatusActive, StatusError, StatusDisabled, "unknown"} {
		for _, force := range []bool{false, true} {
			for _, batch := range []bool{false, true} {
				// Use fresh caches to prove query eligibility, not a prior request's cached result.
				repo := &accountUsageCodexProbeRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{{
					ID: 7248, Platform: PlatformOpenAI, Type: AccountTypeWeb,
					Status: status, Schedulable: false,
					Credentials: map[string]any{"access_token": "token"},
					Extra:       map[string]any{"openai_device_id": "device-1", "openai_session_id": "session-1"},
				}}}}
				svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}
				before := requests
				var usage *UsageInfo
				var err error
				if batch {
					var results map[int64]*UsageInfo
					var accountErrors map[int64]string
					results, accountErrors, err = svc.GetUsageBatch(context.Background(), []int64{7248}, force)
					if len(accountErrors) != 0 {
						t.Fatalf("status=%q force=%v: account errors=%v", status, force, accountErrors)
					}
					usage = results[7248]
				} else {
					usage, err = svc.GetUsage(context.Background(), 7248, force)
				}
				if err != nil || usage == nil || usage.Error != "" {
					t.Fatalf("status=%q force=%v batch=%v: usage=%#v err=%v", status, force, batch, usage, err)
				}
				wantRequests := 0
				if status == "" || status == StatusActive {
					wantRequests = 1
				}
				if got := requests - before; got != wantRequests {
					t.Fatalf("status=%q force=%v batch=%v: requests=%d, want %d", status, force, batch, got, wantRequests)
				}
				if (usage.OpenAIChatGPTInitUpdatedAt != nil) != (wantRequests == 1) {
					t.Fatalf("status=%q force=%v batch=%v: unexpected usage timestamp %v", status, force, batch, usage.OpenAIChatGPTInitUpdatedAt)
				}
			}
		}
	}
}

func TestAccountUsageService_AbnormalUsageExpiredCacheReturnsDefault(t *testing.T) {
	repo := &stubOpenAIAccountRepo{accounts: []Account{{ID: 7249, Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusError}}}
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}
	svc.cache.antigravityCache.Store(int64(7249), &antigravityUsageCache{
		usageInfo: &UsageInfo{FiveHour: &UsageProgress{Utilization: 89}},
		timestamp: time.Now().Add(-apiCacheTTL - time.Second),
	})
	usage, err := svc.GetUsage(context.Background(), 7249)
	if err != nil || usage == nil || usage.FiveHour != nil || usage.Error != "" {
		t.Fatalf("expired cache must return default usage, got %#v %v", usage, err)
	}
}

func TestAccountUsageService_AbnormalOpenAIWebNeverQueriesUpstream(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	restore := openAIChatGPTConversationInitURLForTest(server.URL)
	defer restore()
	repo := &stubOpenAIAccountRepo{accounts: []Account{{ID: 7250, Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusError, Credentials: map[string]any{"access_token": "token"}}}}
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}
	for _, force := range []bool{false, true} {
		usage, err := svc.GetUsage(context.Background(), 7250, force)
		if err != nil || usage == nil || usage.Error != "" {
			t.Fatalf("unexpected single usage: %#v %v", usage, err)
		}
		batch, errs, err := svc.GetUsageBatch(context.Background(), []int64{7250}, force)
		if err != nil || len(errs) != 0 || batch[7250] == nil {
			t.Fatalf("unexpected batch: %#v %#v %v", batch, errs, err)
		}
	}
	if requests != 0 {
		t.Fatalf("abnormal account sent %d upstream requests", requests)
	}
}

func TestAccountUsageService_AbnormalUsageCacheNeverProbes(t *testing.T) {
	for _, platform := range []string{PlatformAntigravity, PlatformOpenAI} {
		for _, cached := range []bool{false, true} {
			for _, force := range []bool{false, true} {
				account := Account{ID: 7251, Platform: platform, Type: AccountTypeOAuth, Status: StatusError, Schedulable: true}
				repo := &stubOpenAIAccountRepo{accounts: []Account{account}}
				svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}
				if cached {
					if platform == PlatformAntigravity {
						svc.cache.antigravityCache.Store(account.ID, &antigravityUsageCache{usageInfo: &UsageInfo{FiveHour: &UsageProgress{Utilization: 47}}, timestamp: time.Now()})
					} else {
						repo.accounts[0].Extra = map[string]any{"codex_5h_used_percent": 47.0}
					}
				}
				check := func(usage *UsageInfo, err error) {
					t.Helper()
					if err != nil || usage == nil || usage.Error != "" {
						t.Fatalf("platform=%s cached=%v force=%v: usage=%#v err=%v", platform, cached, force, usage, err)
					}
					if cached && (usage.FiveHour == nil || usage.FiveHour.Utilization != 47) {
						t.Fatalf("expected backend cached utilization, got %#v", usage)
					}
					if !cached && usage.FiveHour != nil && usage.FiveHour.Utilization != 0 {
						t.Fatalf("expected default zero, got %#v", usage)
					}
				}
				usage, err := svc.GetUsage(context.Background(), account.ID, force)
				check(usage, err)
				batch, errorsByAccount, err := svc.GetUsageBatch(context.Background(), []int64{account.ID, account.ID}, force)
				if len(errorsByAccount) != 0 || len(batch) != 1 {
					t.Fatalf("unexpected batch result: %#v %#v", batch, errorsByAccount)
				}
				check(batch[account.ID], err)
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
