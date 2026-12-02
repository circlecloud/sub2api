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
