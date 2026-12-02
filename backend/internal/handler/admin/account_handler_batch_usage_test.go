package admin

import (

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type batchUsageAccountRepo struct {
	service.AccountRepository
	accounts []service.Account
}

func (r *batchUsageAccountRepo) GetByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	accountsByID := make(map[int64]service.Account, len(r.accounts))
	for _, account := range r.accounts {
		accountsByID[account.ID] = account
	}

	result := make([]*service.Account, 0, len(ids))
	for _, id := range ids {
		if account, ok := accountsByID[id]; ok {
			accountCopy := account
			result = append(result, &accountCopy)
		}
	}
	return result, nil
}

type batchResourceUsageLogRepo struct {
	service.UsageLogRepository
	mu       sync.Mutex
	parentID int64
	stats    map[int64]*usagestats.AccountStats
	queries  []struct {
		id    int64
		start time.Time
	}
}

type batchUsageLogRepo struct {
	service.UsageLogRepository
}

func (r *batchUsageLogRepo) GetAccountWindowStats(context.Context, int64, time.Time) (*usagestats.AccountStats, error) {
	return &usagestats.AccountStats{}, nil
}

type accountStatsRangeRepo struct {
	service.UsageLogRepository
	accountID  int64
	start, end time.Time
}

func (r *accountStatsRangeRepo) GetAccountUsageStats(_ context.Context, id int64, start, end time.Time) (*usagestats.AccountUsageStatsResponse, error) {
	r.accountID, r.start, r.end = id, start, end
	return &usagestats.AccountUsageStatsResponse{}, nil // Empty history must still carry the actual range.
}

func TestAccountHandlerGetStats_QueryRangeMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		query string
		days  int
	}{{"", 30}, {"?days=1", 1}, {"?days=90", 90}, {"?days=invalid", 30}} {
		t.Run(tc.query, func(t *testing.T) {
			repo := &accountStatsRangeRepo{}
			svc := service.NewAccountUsageService(nil, repo, nil, nil, nil, nil, service.NewUsageCache())
			h := &AccountHandler{accountUsageService: svc}
			router := gin.New()
			router.GET("/accounts/:id/stats", h.GetStats)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/accounts/42/stats"+tc.query, nil))
			require.Equal(t, http.StatusOK, w.Code)
			var resp struct {
				Data usagestats.AccountUsageStatsResponse `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			require.Equal(t, int64(42), repo.accountID)
			require.Equal(t, repo.start.AddDate(0, 0, tc.days), repo.end)
			require.Equal(t, repo.start.Format("2006-01-02"), resp.Data.StartDate)
			require.Equal(t, repo.end.AddDate(0, 0, -1).Format("2006-01-02"), resp.Data.EndDate)
			require.Equal(t, repo.start.Location().String(), resp.Data.Timezone)
			require.Empty(t, resp.Data.History)
		})
	}
}

func TestAccountHandlerGetBatchUsage_PreservesAutomaticAndForcedSemantics(t *testing.T) {
	gin.SetMode(gin.TestMode)

	accounts := []service.Account{
		{
			ID:          8101,
			Platform:    service.PlatformAnthropic,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: true,
			Extra:       map[string]any{"passive_usage_7d_utilization": 0.21},
		},
		{
			ID:          8102,
			Platform:    service.PlatformAnthropic,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusError,
			Schedulable: true,
			Extra:       map[string]any{"passive_usage_7d_utilization": 0.22},
		},
		{
			ID:          8103,
			Platform:    service.PlatformAnthropic,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusDisabled,
			Schedulable: true,
			Extra:       map[string]any{"passive_usage_7d_utilization": 0.23},
		},
		{
			ID:          8104,
			Platform:    service.PlatformAnthropic,
			Type:        service.AccountTypeOAuth,
			Status:      service.StatusActive,
			Schedulable: false,
			Extra:       map[string]any{"passive_usage_7d_utilization": 0.24},
		},
	}
	usageService := service.NewAccountUsageService(
		&batchUsageAccountRepo{accounts: accounts},
		&batchUsageLogRepo{},
		nil,
		nil,
		nil,
		nil,
		service.NewUsageCache(),
	)
	handler := NewAccountHandler(nil, nil, nil, nil, nil, nil, nil, usageService, nil, nil, nil, nil, nil, nil)

	for _, testCase := range []struct {
		name    string
		body    string
		wantIDs []string
		skipIDs []string
	}{
		{
			name:    "automatic includes paused accounts and cached abnormal accounts",
			body:    `{"account_ids":[8101,8102,8103,8104],"force":false}`,
			wantIDs: []string{"8101", "8102", "8103", "8104"},
		},
		{
			name:    "forced refresh probes all requested accounts",
			body:    `{"account_ids":[8101,8102,8103,8104],"force":true}`,
			wantIDs: []string{"8101", "8102", "8103", "8104"},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/usage/batch", bytes.NewBufferString(testCase.body))
			ctx.Request.Header.Set("Content-Type", "application/json")

			handler.GetBatchUsage(ctx)

			require.Equal(t, http.StatusOK, recorder.Code)
			var responseBody struct {
				Data struct {
					Usage  map[string]json.RawMessage `json:"usage"`
					Errors map[string]string          `json:"errors"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &responseBody))
			require.Empty(t, responseBody.Data.Errors)
			for _, accountID := range testCase.wantIDs {
				require.Contains(t, responseBody.Data.Usage, accountID)
			}
			for _, accountID := range testCase.skipIDs {
				require.NotContains(t, responseBody.Data.Usage, accountID)
			}
		})
	}
}
