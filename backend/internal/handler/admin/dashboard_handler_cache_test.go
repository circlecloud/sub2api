package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type dashboardUsageRepoCacheProbe struct {
	service.UsageLogRepository
	trendCalls      atomic.Int32
	usersTrendCalls atomic.Int32
	groupCalls      atomic.Int32
	groupFilters    usagestats.UsageLogFilters
	breakdownDim    usagestats.UserBreakdownDimension
}

func (r *dashboardUsageRepoCacheProbe) GetGroupStatsWithUsageFilters(_ context.Context, _, _ time.Time, filters usagestats.UsageLogFilters) ([]usagestats.GroupStat, error) {
	r.groupCalls.Add(1)
	r.groupFilters = filters
	id := int64(7)
	if filters.GroupSource == usagestats.GroupSourceBilling {
		id = 9
	}
	return []usagestats.GroupStat{{GroupID: id, Requests: 1, Cost: 2, ActualCost: 1}}, nil
}

func (r *dashboardUsageRepoCacheProbe) GetUserBreakdownStats(_ context.Context, _, _ time.Time, dim usagestats.UserBreakdownDimension, _ int) ([]usagestats.UserBreakdownItem, error) {
	r.breakdownDim = dim
	return []usagestats.UserBreakdownItem{}, nil
}

func TestDashboardHandler_GroupSourceCacheIsolation(t *testing.T) {
	t.Cleanup(resetDashboardReadCachesForTest)
	resetDashboardReadCachesForTest()
	gin.SetMode(gin.TestMode)
	repo := &dashboardUsageRepoCacheProbe{}
	handler := NewDashboardHandler(service.NewDashboardService(repo, nil, nil, nil), nil, nil)
	router := gin.New()
	router.GET("/snapshot", handler.GetSnapshotV2)
	router.GET("/groups", handler.GetGroupStats)
	for _, tc := range []struct {
		path, source, cache, group string
		calls                      int32
	}{
		{"/snapshot", "", "miss", `"group_id":7`, 1},
		{"/snapshot", "&group_source=billing", "miss", `"group_id":9`, 2},
		{"/snapshot", "&group_source=request", "hit", `"group_id":7`, 2},
		{"/snapshot", "&group_source=billing", "hit", `"group_id":9`, 2},
		{"/groups", "&group_source=request", "hit", `"group_id":7`, 2},
		{"/groups", "&group_source=billing", "hit", `"group_id":9`, 2},
	} {
		rec := httptest.NewRecorder()
		query := "?start_date=2026-03-01&end_date=2026-03-02&include_stats=false&include_trend=false&include_model_stats=false&include_group_stats=true"
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path+query+tc.source, nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, tc.cache, rec.Header().Get("X-Snapshot-Cache"))
		require.Contains(t, rec.Body.String(), tc.group)
		require.Equal(t, tc.calls, repo.groupCalls.Load())
	}
}

func TestDashboardHandler_GroupSourceValidationAndDrilldown(t *testing.T) {
	t.Cleanup(resetDashboardReadCachesForTest)
	resetDashboardReadCachesForTest()
	gin.SetMode(gin.TestMode)
	repo := &dashboardUsageRepoCacheProbe{}
	handler := NewDashboardHandler(service.NewDashboardService(repo, nil, nil, nil), nil, nil)
	router := gin.New()
	router.GET("/snapshot", handler.GetSnapshotV2)
	router.GET("/groups", handler.GetGroupStats)
	router.GET("/breakdown", handler.GetUserBreakdown)
	for _, endpoint := range []string{"/snapshot", "/groups", "/breakdown"} {
		for _, query := range []string{"group_source=", "group_source=invalid", "group_source=REQUEST"} {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, endpoint+"?"+query, nil))
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		}
	}
	for _, query := range []string{"group_dimension_id=", "group_dimension_id=-1", "group_dimension_id=x", "group_dimension_id=9223372036854775808"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/breakdown?"+query, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	}
	for _, dimension := range []string{"0", "9"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/breakdown?group_source=billing&group_dimension_id="+dimension+"&group_id=7&subscription_group_id=9&user_id=42&api_key_id=8", nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, "billing", repo.breakdownDim.GroupSource)
		require.NotNil(t, repo.breakdownDim.GroupDimensionID)
		require.Equal(t, int64(7), repo.breakdownDim.GroupID)
		require.Equal(t, int64(9), repo.breakdownDim.SubscriptionGroupID)
		require.Equal(t, int64(42), repo.breakdownDim.UserID)
		require.Equal(t, int64(8), repo.breakdownDim.APIKeyID)
		if dimension == "0" {
			require.Zero(t, *repo.breakdownDim.GroupDimensionID)
		} else {
			require.Equal(t, int64(9), *repo.breakdownDim.GroupDimensionID)
		}
	}
}

func TestDashboardHandler_GroupBreakdownFiltersMatchSnapshot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &dashboardUsageRepoCacheProbe{}
	handler := NewDashboardHandler(service.NewDashboardService(repo, nil, nil, nil), nil, nil)
	router := gin.New()
	router.GET("/breakdown", handler.GetUserBreakdown)
	for _, extra := range []string{
		"", "&upstream_model_mismatch=true&stream=true", "&upstream_model_mismatch=false&stream=false",
		"&upstream_model_mismatch=true&request_type=stream&stream=false",
		"&upstream_model_mismatch=false&request_type=sync&stream=invalid",
	} {
		for _, groupID := range []string{"7", "0"} {
			query := "?group_source=billing&group_dimension_id=9&group_id=" + groupID + "&subscription_group_id=9&user_id=42&api_key_id=8&model=selected-model&admin_display_cost=true" + extra
			request := httptest.NewRequest(http.MethodGet, "/breakdown"+query, nil)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = request
			expected, err := parseDashboardSnapshotV2Filters(ctx)
			require.NoError(t, err)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, request)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			dim := repo.breakdownDim
			require.Equal(t, expected.GroupSource, dim.GroupSource)
			require.NotNil(t, dim.GroupDimensionID)
			require.Equal(t, int64(9), *dim.GroupDimensionID)
			require.Equal(t, expected.GroupID, dim.GroupID)
			require.Equal(t, expected.GroupIDSet, dim.GroupIDSet)
			require.Equal(t, expected.SubscriptionGroupID, dim.SubscriptionGroupID)
			require.Equal(t, expected.UserID, dim.UserID)
			require.Equal(t, expected.APIKeyID, dim.APIKeyID)
			require.Equal(t, expected.Model, dim.Model)
			require.Equal(t, expected.UpstreamModelMismatch, dim.UpstreamModelMismatch)
			require.Equal(t, expected.RequestType, dim.RequestType)
			require.Equal(t, expected.Stream, dim.Stream)
			require.Equal(t, expected.GroupAdminDisplayCost, dim.AdminDisplayCost)
		}
	}
	for _, extra := range []string{"&upstream_model_mismatch=invalid", "&stream=invalid"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/breakdown?group_source=billing&group_dimension_id=0&group_id=7"+extra, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	}
}

func (r *dashboardUsageRepoCacheProbe) GetUsageTrendWithFilters(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	userID, apiKeyID, accountID, groupID int64,
	model string,
	requestType *int16,
	stream *bool,
	billingType *int8,
) ([]usagestats.TrendDataPoint, error) {
	r.trendCalls.Add(1)
	return []usagestats.TrendDataPoint{{
		Date:        "2026-03-11",
		Requests:    1,
		TotalTokens: 2,
		Cost:        3,
		ActualCost:  4,
	}}, nil
}

func (r *dashboardUsageRepoCacheProbe) GetUserUsageTrend(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	limit int,
	metric string,
) ([]usagestats.UserUsageTrendPoint, error) {
	r.usersTrendCalls.Add(1)
	return []usagestats.UserUsageTrendPoint{{
		Date:       "2026-03-11",
		UserID:     1,
		Email:      "cache@test.dev",
		Requests:   2,
		Tokens:     20,
		Cost:       2,
		ActualCost: 1,
	}}, nil
}

func resetDashboardReadCachesForTest() {
	dashboardTrendCache = newSnapshotCache(30 * time.Second)
	dashboardUsersTrendCache = newSnapshotCache(30 * time.Second)
	dashboardAPIKeysTrendCache = newSnapshotCache(30 * time.Second)
	dashboardModelStatsCache = newSnapshotCache(30 * time.Second)
	dashboardGroupStatsCache = newSnapshotCache(30 * time.Second)
	dashboardSnapshotV2Cache = newSnapshotCache(30 * time.Second)
}

func TestDashboardHandler_GetUsageTrend_UsesCache(t *testing.T) {
	t.Cleanup(resetDashboardReadCachesForTest)
	resetDashboardReadCachesForTest()

	gin.SetMode(gin.TestMode)
	repo := &dashboardUsageRepoCacheProbe{}
	dashboardSvc := service.NewDashboardService(repo, nil, nil, nil)
	handler := NewDashboardHandler(dashboardSvc, nil, nil)
	router := gin.New()
	router.GET("/admin/dashboard/trend", handler.GetUsageTrend)

	req1 := httptest.NewRequest(http.MethodGet, "/admin/dashboard/trend?start_date=2026-03-01&end_date=2026-03-07&granularity=day", nil)
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusOK, rec1.Code)
	require.Equal(t, "miss", rec1.Header().Get("X-Snapshot-Cache"))

	req2 := httptest.NewRequest(http.MethodGet, "/admin/dashboard/trend?start_date=2026-03-01&end_date=2026-03-07&granularity=day", nil)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusOK, rec2.Code)
	require.Equal(t, "hit", rec2.Header().Get("X-Snapshot-Cache"))
	require.Equal(t, int32(1), repo.trendCalls.Load())
}

func TestDashboardHandler_GetUserUsageTrend_UsesCache(t *testing.T) {
	t.Cleanup(resetDashboardReadCachesForTest)
	resetDashboardReadCachesForTest()

	gin.SetMode(gin.TestMode)
	repo := &dashboardUsageRepoCacheProbe{}
	dashboardSvc := service.NewDashboardService(repo, nil, nil, nil)
	handler := NewDashboardHandler(dashboardSvc, nil, nil)
	router := gin.New()
	router.GET("/admin/dashboard/users-trend", handler.GetUserUsageTrend)

	req1 := httptest.NewRequest(http.MethodGet, "/admin/dashboard/users-trend?start_date=2026-03-01&end_date=2026-03-07&granularity=day&limit=8", nil)
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusOK, rec1.Code)
	require.Equal(t, "miss", rec1.Header().Get("X-Snapshot-Cache"))

	req2 := httptest.NewRequest(http.MethodGet, "/admin/dashboard/users-trend?start_date=2026-03-01&end_date=2026-03-07&granularity=day&limit=8", nil)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusOK, rec2.Code)
	require.Equal(t, "hit", rec2.Header().Get("X-Snapshot-Cache"))
	require.Equal(t, int32(1), repo.usersTrendCalls.Load())

	for _, tc := range []struct {
		metric, cache string
		calls         int32
	}{
		{"actual_cost", "miss", 2},
		{"actual_cost", "hit", 2},
		{"tokens", "hit", 2},
	} {
		req := httptest.NewRequest(http.MethodGet, "/admin/dashboard/users-trend?start_date=2026-03-01&end_date=2026-03-07&granularity=day&limit=8&metric="+tc.metric, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, tc.cache, rec.Header().Get("X-Snapshot-Cache"))
		require.Equal(t, tc.calls, repo.usersTrendCalls.Load())
	}
}
