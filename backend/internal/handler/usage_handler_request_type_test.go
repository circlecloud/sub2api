package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type userUsageRepoCapture struct {
	service.UsageLogRepository
	listParams         pagination.PaginationParams
	listFilters        usagestats.UsageLogFilters
	statsFilters       usagestats.UsageLogFilters
	trendFilters       usagestats.UsageLogFilters
	modelFilters       usagestats.UsageLogFilters
	groupFilters       usagestats.UsageLogFilters
	listRows           []service.UsageLog
	stats              *usagestats.UsageStats
	modelStats         []usagestats.ModelStat
	groupStats         []usagestats.GroupStat
	summaryFilters     usagestats.UsageLogFilters
	summaryTimezone    string
	summaryGranularity string
	summaryGroupByKey  bool
}

func (s *userUsageRepoCapture) ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters usagestats.UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	s.listParams = params
	s.listFilters = filters
	return s.listRows, &pagination.PaginationResult{
		Total:    int64(len(s.listRows)),
		Page:     params.Page,
		PageSize: params.PageSize,
		Pages:    0,
	}, nil
}

func (s *userUsageRepoCapture) GetStatsWithFilters(ctx context.Context, filters usagestats.UsageLogFilters) (*usagestats.UsageStats, error) {
	s.statsFilters = filters
	if s.stats != nil {
		return s.stats, nil
	}
	return &usagestats.UsageStats{}, nil
}

func (s *userUsageRepoCapture) GetUsageTrendWithFilters(ctx context.Context, startTime, endTime time.Time, granularity string, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8) ([]usagestats.TrendDataPoint, error) {
	s.trendFilters = usagestats.UsageLogFilters{
		UserID:      userID,
		APIKeyID:    apiKeyID,
		AccountID:   accountID,
		GroupID:     groupID,
		Model:       model,
		RequestType: requestType,
		Stream:      stream,
		BillingType: billingType,
	}
	return []usagestats.TrendDataPoint{}, nil
}

func (s *userUsageRepoCapture) GetUsageTrendWithUsageFilters(_ context.Context, _, _ time.Time, _ string, filters usagestats.UsageLogFilters) ([]usagestats.TrendDataPoint, error) {
	s.trendFilters = filters
	return []usagestats.TrendDataPoint{}, nil
}

func (s *userUsageRepoCapture) GetModelStatsWithUsageFiltersBySource(_ context.Context, _, _ time.Time, filters usagestats.UsageLogFilters, _ string) ([]usagestats.ModelStat, error) {
	s.modelFilters = filters
	return s.modelStats, nil
}

func (s *userUsageRepoCapture) GetModelStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, requestType *int16, stream *bool, billingType *int8) ([]usagestats.ModelStat, error) {
	return s.modelStats, nil
}

func (s *userUsageRepoCapture) GetGroupStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, requestType *int16, stream *bool, billingType *int8) ([]usagestats.GroupStat, error) {
	s.groupFilters = usagestats.UsageLogFilters{
		UserID:      userID,
		APIKeyID:    apiKeyID,
		AccountID:   accountID,
		GroupID:     groupID,
		RequestType: requestType,
		Stream:      stream,
		BillingType: billingType,
	}
	return s.groupStats, nil
}

func (s *userUsageRepoCapture) GetGroupStatsWithUsageFilters(_ context.Context, _, _ time.Time, filters usagestats.UsageLogFilters) ([]usagestats.GroupStat, error) {
	s.groupFilters = filters
	return s.groupStats, nil
}

func TestUserUsageGroupSourceAndDimension(t *testing.T) {
	for _, endpoint := range []string{"/usage/dashboard/snapshot-v2", "/usage/summary/api-keys"} {
		t.Run(endpoint, func(t *testing.T) {
			for _, source := range []string{"", "&group_source=request", "&group_source=billing"} {
				repo := &userUsageRepoCapture{groupStats: []usagestats.GroupStat{{GroupID: 9, AccountCost: 99}}}
				router := newUserUsageRequestTypeTestRouter(repo)
				rec := httptest.NewRecorder()
				query := "?include_group_stats=true&user_id=99&group_id=7&subscription_group_id=9&group_dimension_id=0" + source
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, endpoint+query, nil))
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				filters := repo.groupFilters
				if endpoint == "/usage/summary/api-keys" {
					filters = repo.summaryFilters
					require.NotNil(t, filters.GroupDimensionID)
					require.Zero(t, *filters.GroupDimensionID)
				} else {
					require.Nil(t, filters.GroupDimensionID, "dimension restriction belongs to drilldown only")
					require.Empty(t, repo.trendFilters.GroupSource)
					require.Empty(t, repo.modelFilters.GroupSource)
				}
				wantSource := usagestats.GroupSourceRequest
				if source == "&group_source=billing" {
					wantSource = usagestats.GroupSourceBilling
				}
				require.Equal(t, wantSource, filters.GroupSource)
				require.Equal(t, int64(42), filters.UserID)
				require.Equal(t, int64(7), filters.GroupID)
				require.Equal(t, int64(9), filters.SubscriptionGroupID)
				require.False(t, filters.AdminDisplayCost)
				require.NotContains(t, rec.Body.String(), "account_cost")
			}
			for _, query := range []string{"group_source=", "group_source=invalid", "group_source=REQUEST"} {
				rec := httptest.NewRecorder()
				newUserUsageRequestTypeTestRouter(&userUsageRepoCapture{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, endpoint+"?"+query, nil))
				require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			}
		})
	}
	for _, query := range []string{"group_dimension_id=", "group_dimension_id=-1", "group_dimension_id=x", "group_dimension_id=9223372036854775808"} {
		rec := httptest.NewRecorder()
		newUserUsageRequestTypeTestRouter(&userUsageRepoCapture{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/usage/summary/api-keys?"+query, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	}
}

func TestUserUsageGroupSourceKeepsAPIKeyOwnership(t *testing.T) {
	for _, endpoint := range []string{"/usage/dashboard/snapshot-v2", "/usage/summary", "/usage/summary/api-keys"} {
		for _, owner := range []int64{42, 99} {
			repo := &userUsageRepoCapture{}
			keys := &dailyUsageAPIKeyRepoStub{keys: map[int64]*service.APIKey{7: {ID: 7, UserID: owner}}}
			handler := NewUsageHandler(service.NewUsageService(repo, nil, nil, nil), nil, service.NewAPIKeyService(keys, nil, nil, nil, nil, nil, nil), nil, nil, nil, nil)
			router := gin.New()
			router.Use(func(c *gin.Context) { c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42}) })
			router.GET("/usage/dashboard/snapshot-v2", handler.DashboardSnapshotV2)
			router.GET("/usage/summary", handler.Summary)
			router.GET("/usage/summary/api-keys", handler.SummaryAPIKeys)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, endpoint+"?api_key_id=7&user_id=99&group_source=billing&group_dimension_id=0&include_group_stats=true", nil))
			if owner == 99 {
				require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
				require.Zero(t, repo.groupFilters.UserID)
				require.Zero(t, repo.summaryFilters.UserID)
			} else {
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				filters := repo.groupFilters
				if endpoint == "/usage/summary" || endpoint == "/usage/summary/api-keys" {
					filters = repo.summaryFilters
				}
				require.Equal(t, int64(42), filters.UserID)
				require.Equal(t, int64(7), filters.APIKeyID)
			}
		}
	}
}

func TestUserGroupStatsCannotEnableAdminDisplayCost(t *testing.T) {
	for _, query := range []string{"", "&admin_display_cost=true", "&admin_display_cost=false"} {
		repo := &userUsageRepoCapture{}
		router := newUserUsageRequestTypeTestRouter(repo)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/usage/dashboard/snapshot-v2?start_date=2026-03-08&end_date=2026-03-08&include_group_stats=true"+query, nil))
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		require.Equal(t, int64(42), repo.groupFilters.UserID)
		require.False(t, repo.groupFilters.AdminDisplayCost)
	}
}

func (s *userUsageRepoCapture) GetUserUsageSummary(_ context.Context, timezoneName, granularity string, groupByAPIKey bool, filters usagestats.UsageLogFilters, _ int) ([]usagestats.UserUsageSummaryRow, *usagestats.UserUsageAggregate, bool, error) {
	s.summaryFilters = filters
	s.summaryTimezone = timezoneName
	s.summaryGranularity = granularity
	s.summaryGroupByKey = groupByAPIKey
	return []usagestats.UserUsageSummaryRow{}, &usagestats.UserUsageAggregate{}, false, nil
}

func (s *userUsageRepoCapture) GetUserUsageAPIKeyBreakdown(_ context.Context, filters usagestats.UsageLogFilters, _ int) ([]usagestats.UserUsageAPIKeyRow, *usagestats.UserUsageAggregate, bool, error) {
	s.summaryFilters = filters
	return []usagestats.UserUsageAPIKeyRow{}, &usagestats.UserUsageAggregate{}, false, nil
}

func newUserUsageRequestTypeTestRouter(repo *userUsageRepoCapture) *gin.Engine {
	gin.SetMode(gin.TestMode)
	usageSvc := service.NewUsageService(repo, nil, nil, nil)
	handler := NewUsageHandler(usageSvc, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
		c.Next()
	})
	router.GET("/usage", handler.List)
	router.GET("/usage/stats", handler.Stats)
	router.GET("/usage/summary", handler.Summary)
	router.GET("/usage/summary/api-keys", handler.SummaryAPIKeys)
	router.GET("/usage/dashboard/models", handler.DashboardModels)
	router.GET("/usage/dashboard/trend", handler.DashboardTrend)
	router.GET("/usage/dashboard/snapshot-v2", handler.DashboardSnapshotV2)
	return router
}

func TestUserUsageSubscriptionGroupFilter(t *testing.T) {
	for _, endpoint := range []string{"/usage", "/usage/stats", "/usage/summary", "/usage/summary/api-keys", "/usage/dashboard/trend", "/usage/dashboard/models", "/usage/dashboard/snapshot-v2"} {
		t.Run(endpoint, func(t *testing.T) {
			repo := &userUsageRepoCapture{}
			router := newUserUsageRequestTypeTestRouter(repo)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, endpoint+"?include_group_stats=true&user_id=99&group_id=7&subscription_group_id=9", nil))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			filters := repo.listFilters
			if endpoint == "/usage/stats" {
				filters = repo.statsFilters
			}
			if endpoint == "/usage/summary" || endpoint == "/usage/summary/api-keys" {
				filters = repo.summaryFilters
			}
			if endpoint == "/usage/dashboard/models" {
				filters = repo.modelFilters
			}
			if endpoint == "/usage/dashboard/trend" || endpoint == "/usage/dashboard/snapshot-v2" {
				filters = repo.trendFilters
			}
			if endpoint == "/usage/dashboard/snapshot-v2" {
				require.Equal(t, int64(42), repo.modelFilters.UserID)
				require.Equal(t, int64(42), repo.groupFilters.UserID)
				require.Equal(t, int64(9), repo.modelFilters.SubscriptionGroupID)
				require.Equal(t, int64(9), repo.groupFilters.SubscriptionGroupID)
			}
			require.Equal(t, int64(42), filters.UserID)
			require.Equal(t, int64(7), filters.GroupID)
			require.Equal(t, int64(9), filters.SubscriptionGroupID)
			require.NotNil(t, filters.BillingType)
			require.Equal(t, service.BillingTypeSubscription, *filters.BillingType)
			for _, invalid := range []string{"billing_type=0&subscription_group_id=9", "subscription_group_id=0", "subscription_group_id=-3", "subscription_group_id=bad"} {
				rec = httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, endpoint+"?"+invalid, nil))
				require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestUserUsageSummaryRequiresAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/usage/summary", NewUsageHandler(nil, nil, nil, nil, nil, nil, nil).Summary)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/usage/summary", nil))
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestUserUsageSummaryScopesUserAndParsesTimezoneGrouping(t *testing.T) {
	repo := &userUsageRepoCapture{}
	router := newUserUsageRequestTypeTestRouter(repo)
	req := httptest.NewRequest(http.MethodGet, "/usage/summary?start_date=2026-03-08&end_date=2026-03-08&timezone=America/New_York&granularity=hour&group_by_api_key=true&group_id=9&model=gpt-5", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, int64(42), repo.summaryFilters.UserID)
	require.Equal(t, int64(9), repo.summaryFilters.GroupID)
	require.True(t, repo.summaryFilters.GroupIDSet)
	require.Equal(t, "gpt-5", repo.summaryFilters.Model)
	require.Equal(t, "America/New_York", repo.summaryTimezone)
	require.Equal(t, "hour", repo.summaryGranularity)
	require.True(t, repo.summaryGroupByKey)
	require.Equal(t, 23*time.Hour, repo.summaryFilters.EndTime.Sub(*repo.summaryFilters.StartTime))
}

func TestUserUsageSummaryGroupSourcePreservesUserScopeAndFilters(t *testing.T) {
	for _, tt := range []struct {
		name   string
		query  string
		source string
	}{
		{name: "default", source: usagestats.GroupSourceRequest},
		{name: "request", query: "&group_source=request", source: usagestats.GroupSourceRequest},
		{name: "billing", query: "&group_source=billing", source: usagestats.GroupSourceBilling},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &userUsageRepoCapture{}
			router := newUserUsageRequestTypeTestRouter(repo)
			rec := httptest.NewRecorder()
			query := "/usage/summary?user_id=99&start_date=2026-03-01&end_date=2026-03-02&timezone=UTC&group_id=7&subscription_group_id=9&model=gpt-5&request_type=sync&stream=bad&billing_mode=token&granularity=day&group_by_api_key=true" + tt.query
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, query, nil))

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, tt.source, repo.summaryFilters.GroupSource)
			require.Equal(t, int64(42), repo.summaryFilters.UserID)
			require.Equal(t, int64(7), repo.summaryFilters.GroupID)
			require.True(t, repo.summaryFilters.GroupIDSet)
			require.Nil(t, repo.summaryFilters.GroupDimensionID)
			require.Equal(t, int64(9), repo.summaryFilters.SubscriptionGroupID)
			require.NotNil(t, repo.summaryFilters.BillingType)
			require.Equal(t, service.BillingTypeSubscription, *repo.summaryFilters.BillingType)
			require.Equal(t, "gpt-5", repo.summaryFilters.Model)
			require.Equal(t, usagestats.ModelSourceRequested, repo.summaryFilters.ModelFilterSource)
			require.NotNil(t, repo.summaryFilters.RequestType)
			require.Equal(t, int16(service.RequestTypeSync), *repo.summaryFilters.RequestType)
			require.Nil(t, repo.summaryFilters.Stream)
			require.Equal(t, "token", repo.summaryFilters.BillingMode)
			require.Equal(t, "UTC", repo.summaryTimezone)
			require.Equal(t, "day", repo.summaryGranularity)
			require.True(t, repo.summaryGroupByKey)
			require.Equal(t, 48*time.Hour, repo.summaryFilters.EndTime.Sub(*repo.summaryFilters.StartTime))
		})
	}
}

func TestUserUsageSummaryRejectsInvalidGroupSource(t *testing.T) {
	for _, source := range []string{"", "invalid", "REQUEST"} {
		t.Run(source, func(t *testing.T) {
			repo := &userUsageRepoCapture{}
			rec := httptest.NewRecorder()
			newUserUsageRequestTypeTestRouter(repo).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/usage/summary?group_source="+source, nil))
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			require.Zero(t, repo.summaryFilters.UserID)
		})
	}
}

func TestUserUsageSummaryRejectsInvalidRangeAndTimezone(t *testing.T) {
	repo := &userUsageRepoCapture{}
	router := newUserUsageRequestTypeTestRouter(repo)
	for _, path := range []string{
		"/usage/summary?start_date=2026-01-01&end_date=2026-02-01&granularity=hour",
		"/usage/summary?start_date=2026-03-01&end_date=2026-03-02&timezone=Not/AZone",
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code)
	}
}

func TestUserUsageSummaryAPIKeysDistinguishesMissingAndExplicitGroupZero(t *testing.T) {
	tests := []struct {
		name       string
		groupQuery string
		groupID    int64
		groupIDSet bool
	}{
		{name: "missing", groupQuery: "", groupID: 0, groupIDSet: false},
		{name: "ungrouped", groupQuery: "&group_id=0", groupID: 0, groupIDSet: true},
		{name: "group", groupQuery: "&group_id=17", groupID: 17, groupIDSet: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &userUsageRepoCapture{}
			router := newUserUsageRequestTypeTestRouter(repo)
			path := "/usage/summary/api-keys?start_date=2026-03-01&end_date=2026-03-02" + tt.groupQuery
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))

			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, int64(42), repo.summaryFilters.UserID)
			require.Equal(t, tt.groupID, repo.summaryFilters.GroupID)
			require.Equal(t, tt.groupIDSet, repo.summaryFilters.GroupIDSet)
			require.NotNil(t, repo.summaryFilters.StartTime)
			require.NotNil(t, repo.summaryFilters.EndTime)
			require.Equal(t, 48*time.Hour, repo.summaryFilters.EndTime.Sub(*repo.summaryFilters.StartTime))
		})
	}
}

func TestUserUsageListRequestTypePriority(t *testing.T) {
	repo := &userUsageRepoCapture{}
	router := newUserUsageRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/usage?request_type=ws_v2&stream=bad", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, int64(42), repo.listFilters.UserID)
	require.NotNil(t, repo.listFilters.RequestType)
	require.Equal(t, int16(service.RequestTypeWSV2), *repo.listFilters.RequestType)
	require.Nil(t, repo.listFilters.Stream)
}

func TestUserUsageListInvalidRequestType(t *testing.T) {
	repo := &userUsageRepoCapture{}
	router := newUserUsageRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/usage?request_type=invalid", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestUserUsageListInvalidStream(t *testing.T) {
	repo := &userUsageRepoCapture{}
	router := newUserUsageRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/usage?stream=invalid", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestUserUsageListNativeCompactionFilter(t *testing.T) {
	repo := &userUsageRepoCapture{}
	router := newUserUsageRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/usage?request_type=stream&native_compaction_v2=true", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, repo.listFilters.RequestType)
	require.Equal(t, int16(service.RequestTypeStream), *repo.listFilters.RequestType)
	require.NotNil(t, repo.listFilters.NativeCompactionV2)
	require.True(t, *repo.listFilters.NativeCompactionV2)
}

func TestUserUsageListInvalidNativeCompactionFilter(t *testing.T) {
	repo := &userUsageRepoCapture{}
	router := newUserUsageRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/usage?native_compaction_v2=unknown", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestUserUsageListAdvancedFilters(t *testing.T) {
	repo := &userUsageRepoCapture{}
	router := newUserUsageRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/usage?group_id=7&model=gpt-5&billing_type=1&billing_mode=image&start_date=2026-03-01&end_date=2026-03-02", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, int64(42), repo.listFilters.UserID)
	require.Equal(t, int64(7), repo.listFilters.GroupID)
	require.Equal(t, "gpt-5", repo.listFilters.Model)
	require.Equal(t, usagestats.ModelSourceRequested, repo.listFilters.ModelFilterSource)
	require.NotNil(t, repo.listFilters.BillingType)
	require.Equal(t, int8(1), *repo.listFilters.BillingType)
	require.Equal(t, "image", repo.listFilters.BillingMode)
	require.NotNil(t, repo.listFilters.StartTime)
	require.NotNil(t, repo.listFilters.EndTime)
}

func TestUserUsageListInvalidBillingMode(t *testing.T) {
	repo := &userUsageRepoCapture{}
	router := newUserUsageRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/usage?billing_mode=bad", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestUserUsageListAllowsVideoBillingMode(t *testing.T) {
	repo := &userUsageRepoCapture{}
	router := newUserUsageRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/usage?billing_mode=video", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "video", repo.listFilters.BillingMode)
}

func TestUserUsageListKeepsUserBillingAndIPWithoutAdminCostFields(t *testing.T) {
	ipAddress := "203.0.113.10"
	upstreamModel := "upstream-private-model"
	billingTier := "internal-tier"
	channelID := int64(99)
	accountRateMultiplier := 1.7
	accountStatsCost := 0.12
	repo := &userUsageRepoCapture{
		listRows: []service.UsageLog{{
			ID:                    1,
			UserID:                42,
			APIKeyID:              7,
			AccountID:             5,
			RequestID:             "req_user_billing",
			Model:                 "gpt-5",
			NativeCompactionV2:    true,
			InputCost:             0.01,
			OutputCost:            0.02,
			CacheCreationCost:     0.03,
			CacheReadCost:         0.04,
			TotalCost:             0.10,
			ActualCost:            0.08,
			RateMultiplier:        0.8,
			IPAddress:             &ipAddress,
			UpstreamModel:         &upstreamModel,
			BillingTier:           &billingTier,
			ChannelID:             &channelID,
			AccountRateMultiplier: &accountRateMultiplier,
			AccountStatsCost:      &accountStatsCost,
		}},
	}
	router := newUserUsageRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/usage", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, `"input_cost":0.01`)
	require.Contains(t, body, `"output_cost":0.02`)
	require.Contains(t, body, `"cache_creation_cost":0.03`)
	require.Contains(t, body, `"cache_read_cost":0.04`)
	require.Contains(t, body, `"total_cost":0.1`)
	require.Contains(t, body, `"actual_cost":0.08`)
	require.Contains(t, body, `"rate_multiplier":0.8`)
	require.Contains(t, body, `"native_compaction_v2":true`)
	require.Contains(t, body, `"ip_address":"203.0.113.10"`)
	require.NotContains(t, body, "upstream_endpoint")
	require.NotContains(t, body, "account_rate_multiplier")
	require.NotContains(t, body, "account_stats_cost")
	require.NotContains(t, body, "upstream_model")
	require.NotContains(t, body, "upstream_response_model")
	require.NotContains(t, body, "upstream_model_mismatch")
	require.NotContains(t, body, "billing_tier")
	require.NotContains(t, body, "channel_id")
	require.NotContains(t, body, `"account":`)
}

func TestUserUsageStatsUsesScopedFilters(t *testing.T) {
	accountCost := 0.12
	repo := &userUsageRepoCapture{
		stats: &usagestats.UsageStats{
			TotalCost:        0.10,
			TotalActualCost:  0.08,
			TotalAccountCost: &accountCost,
			UpstreamEndpoints: []usagestats.EndpointStat{{
				Endpoint: "/v1/responses",
			}},
			EndpointPaths: []usagestats.EndpointStat{{
				Endpoint: "/v1/chat/completions -> /v1/responses",
			}},
		},
	}
	router := newUserUsageRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/usage/stats?group_id=9&request_type=sync&billing_mode=token&start_date=2026-03-01&end_date=2026-03-02", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, int64(42), repo.statsFilters.UserID)
	require.Equal(t, int64(9), repo.statsFilters.GroupID)
	require.Equal(t, usagestats.ModelSourceRequested, repo.statsFilters.ModelFilterSource)
	require.NotNil(t, repo.statsFilters.RequestType)
	require.Equal(t, int16(service.RequestTypeSync), *repo.statsFilters.RequestType)
	require.Equal(t, "token", repo.statsFilters.BillingMode)
	require.Contains(t, rec.Body.String(), `"total_cost":0.1`)
	require.Contains(t, rec.Body.String(), `"total_actual_cost":0.08`)
	require.NotContains(t, rec.Body.String(), "total_account_cost")
	require.NotContains(t, rec.Body.String(), "upstream_endpoints")
	require.NotContains(t, rec.Body.String(), "endpoint_paths")
}

func TestUserUsageDashboardModelsOmitsAccountCost(t *testing.T) {
	repo := &userUsageRepoCapture{
		modelStats: []usagestats.ModelStat{{
			Model:       "gpt-5",
			Requests:    2,
			TotalTokens: 30,
			Cost:        0.10,
			ActualCost:  0.08,
			AccountCost: 0.07,
		}},
	}
	router := newUserUsageRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/usage/dashboard/models?start_date=2026-03-01&end_date=2026-03-02", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, `"cost":0.1`)
	require.Contains(t, body, `"actual_cost":0.08`)
	require.NotContains(t, body, "account_cost")
}

func TestUserUsageDashboardModelsRejectsAdminModelSources(t *testing.T) {
	repo := &userUsageRepoCapture{}
	router := newUserUsageRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/usage/dashboard/models?model_source=upstream&start_date=2026-03-01&end_date=2026-03-02", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestUserUsageSnapshotUsesScopedFilters(t *testing.T) {
	repo := &userUsageRepoCapture{
		modelStats: []usagestats.ModelStat{{Model: "gpt-5", AccountCost: 0.07}},
		groupStats: []usagestats.GroupStat{{GroupID: 1, GroupName: "default", AccountCost: 0.06}},
	}
	router := newUserUsageRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/usage/dashboard/snapshot-v2?include_trend=true&include_model_stats=true&include_group_stats=true&group_id=11&request_type=stream&start_date=2026-03-01&end_date=2026-03-02", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, int64(42), repo.trendFilters.UserID)
	require.Equal(t, int64(11), repo.trendFilters.GroupID)
	require.NotNil(t, repo.trendFilters.RequestType)
	require.Equal(t, int16(service.RequestTypeStream), *repo.trendFilters.RequestType)
	require.Equal(t, int64(42), repo.groupFilters.UserID)
	require.Equal(t, int64(11), repo.groupFilters.GroupID)
	require.NotContains(t, rec.Body.String(), "account_cost")
}

func TestUserUsageSnapshotRejectsInvalidIncludeFlags(t *testing.T) {
	repo := &userUsageRepoCapture{}
	router := newUserUsageRequestTypeTestRouter(repo)

	for _, query := range []string{
		"include_trend=bad",
		"include_model_stats=bad",
		"include_group_stats=bad",
	} {
		req := httptest.NewRequest(http.MethodGet, "/usage/dashboard/snapshot-v2?start_date=2026-03-01&end_date=2026-03-02&"+query, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusBadRequest, rec.Code, query)
	}
}
