package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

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

func (r *batchUsageAccountRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	for _, account := range r.accounts {
		if account.ID == id {
			copy := account
			return &copy, nil
		}
	}
	return nil, fmt.Errorf("account %d not found", id)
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

func (r *batchResourceUsageLogRepo) GetAccountWindowStats(_ context.Context, id int64, start time.Time) (*usagestats.AccountStats, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries = append(r.queries, struct {
		id    int64
		start time.Time
	}{id, start})
	if id != r.parentID || r.stats[start.Unix()] == nil {
		return nil, fmt.Errorf("unexpected ledger account %d or window %s", id, start)
	}
	return r.stats[start.Unix()], nil
}

func TestAccountHandlerGetBatchUsage_OpenAIResourceRowsAndWindowStats(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, parentType := range []string{service.AccountTypeOAuth, service.AccountTypeWeb} {
		for _, windows := range []struct {
			longMinutes int
			fiveHour    bool
		}{
			{longMinutes: 7 * 24 * 60, fiveHour: true},
			{longMinutes: 30 * 24 * 60, fiveHour: true},
			{longMinutes: 7 * 24 * 60, fiveHour: false},
		} {
			longMinutes := windows.longMinutes
			for _, ids := range [][]int64{{8201, 8202}, {8202, 8201}, {8202}} {
				for _, force := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/%dm/5h=%t/%v/force=%t", parentType, longMinutes, windows.fiveHour, ids, force), func(t *testing.T) {
						now := time.Now().UTC().Truncate(time.Second)
						shortReset, longReset := now.Add(time.Hour), now.Add(24*time.Hour)
						shortStart := shortReset.Add(-5 * time.Hour)
						longStart := longReset.Add(-time.Duration(longMinutes) * time.Minute)
						parentID := int64(8201)
						accounts := []service.Account{
							{ID: parentID, Platform: service.PlatformOpenAI, Type: parentType, Status: service.StatusError, Extra: map[string]any{
								"codex_usage_updated_at": now.Format(time.RFC3339), "codex_usage_complete_at": now.Format(time.RFC3339),
								"codex_5h_used_percent": 12.0, "codex_5h_window_minutes": 300, "codex_5h_reset_at": shortReset.Format(time.RFC3339),
								"codex_7d_used_percent": 34.0, "codex_7d_window_minutes": longMinutes, "codex_7d_reset_at": longReset.Format(time.RFC3339),
								"openai_oauth_codex_7d_used_percent": 99.0,
								"chatgpt_init_updated_at":            now.Format(time.RFC3339), "chatgpt_limits_image_gen_remaining": 4.0,
								"chatgpt_limits_file_upload_remaining": 9.0,
							}},
							{ID: 8202, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive,
								ParentAccountID: &parentID, UpstreamProtocol: service.UpstreamProtocolExcel, Extra: map[string]any{"codex_7d_used_percent": 98.0}},
						}
						logs := &batchResourceUsageLogRepo{parentID: parentID, stats: map[int64]*usagestats.AccountStats{
							shortStart.Unix(): {Requests: 3, Tokens: 1200, Cost: 1.5, StandardCost: 3, UserCost: 2.25},
							longStart.Unix():  {Requests: 17, Tokens: 9400, Cost: 7.5, StandardCost: 15, UserCost: 11.25},
						}}
						if !windows.fiveHour {
							for _, key := range []string{"codex_5h_used_percent", "codex_5h_window_minutes", "codex_5h_reset_at"} {
								delete(accounts[0].Extra, key)
							}
							delete(logs.stats, shortStart.Unix())
						}
						svc := service.NewAccountUsageService(&batchUsageAccountRepo{accounts: accounts}, logs, nil, nil, nil, nil, service.NewUsageCache())
						handler := &AccountHandler{accountUsageService: svc}
						body, err := json.Marshal(map[string]any{"account_ids": ids, "force": force})
						require.NoError(t, err)
						recorder := httptest.NewRecorder()
						ctx, _ := gin.CreateTestContext(recorder)
						ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/usage/batch", bytes.NewReader(body))
						ctx.Request.Header.Set("Content-Type", "application/json")
						handler.GetBatchUsage(ctx)
						require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
						var envelope struct {
							Data struct {
								Usage  map[string]*service.UsageInfo `json:"usage"`
								Errors map[string]string             `json:"errors"`
							} `json:"data"`
						}
						require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
						require.Empty(t, envelope.Data.Errors)
						require.Len(t, envelope.Data.Usage, len(ids))
						for _, id := range ids {
							require.Contains(t, envelope.Data.Usage, strconv.FormatInt(id, 10))
						}
						child := envelope.Data.Usage["8202"]
						require.NotNil(t, child)
						if windows.fiveHour {
							require.NotNil(t, child.FiveHour)
							require.Equal(t, 12.0, child.FiveHour.Utilization)
							require.Equal(t, &service.WindowStats{Requests: 3, Tokens: 1200, Cost: 1.5, StandardCost: 3, UserCost: 2.25}, child.FiveHour.WindowStats)
						} else {
							require.Nil(t, child.FiveHour, "a complete 7d-only snapshot must not synthesize an Excel 5h window")
						}
						require.NotNil(t, child.SevenDay)
						require.Equal(t, 34.0, child.SevenDay.Utilization)
						require.Equal(t, &service.WindowStats{Requests: 17, Tokens: 9400, Cost: 7.5, StandardCost: 15, UserCost: 11.25}, child.SevenDay.WindowStats)
						require.NotNil(t, child.SevenDay.WindowMinutes)
						require.Equal(t, longMinutes, *child.SevenDay.WindowMinutes)
						require.Nil(t, child.OpenAIImageGen, "Excel must not reuse the Web display object")
						require.Nil(t, child.OpenAIFileUpload)
						if parent := envelope.Data.Usage["8201"]; parent != nil {
							if windows.fiveHour {
								require.NotNil(t, parent.FiveHour)
								require.Equal(t, child.FiveHour.Utilization, parent.FiveHour.Utilization)
								require.Equal(t, child.FiveHour.WindowStats, parent.FiveHour.WindowStats)
							} else {
								require.Nil(t, parent.FiveHour)
							}
							require.NotNil(t, parent.SevenDay)
							require.Equal(t, child.SevenDay.Utilization, parent.SevenDay.Utilization)
							require.Equal(t, child.SevenDay.WindowStats, parent.SevenDay.WindowStats)
							require.Equal(t, child.SevenDay.WindowMinutes, parent.SevenDay.WindowMinutes)
							if parentType == service.AccountTypeWeb {
								require.NotNil(t, parent.OpenAIImageGen)
								require.NotNil(t, parent.OpenAIImageGen.RemainingRequests)
								require.Equal(t, 4.0, *parent.OpenAIImageGen.RemainingRequests)
								require.NotNil(t, parent.OpenAIFileUpload)
								require.NotNil(t, parent.OpenAIFileUpload.RemainingRequests)
								require.Equal(t, 9.0, *parent.OpenAIFileUpload.RemainingRequests)
							} else {
								require.Nil(t, parent.OpenAIImageGen)
								require.Nil(t, parent.OpenAIFileUpload)
							}
						}
						logs.mu.Lock()
						defer logs.mu.Unlock()
						require.NotEmpty(t, logs.queries)
						for _, query := range logs.queries {
							require.Equal(t, parentID, query.id)
							require.True(t, (windows.fiveHour && query.start.Equal(shortStart)) || query.start.Equal(longStart), "window start: %s", query.start)
						}
					})
				}
			}
		}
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
