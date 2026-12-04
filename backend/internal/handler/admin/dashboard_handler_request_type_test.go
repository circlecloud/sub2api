package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type dashboardUsageRepoCapture struct {
	trendDisplayCost bool
	modelDisplayCost bool
	trendFilters     usagestats.UsageLogFilters
	modelFilters     usagestats.UsageLogFilters
	breakdownFilters usagestats.UserBreakdownDimension
	trendCalls       int
	modelCalls       int
	service.UsageLogRepository
	trendRequestType      *int16
	trendStream           *bool
	trendNativeCompaction *bool
	modelRequestType      *int16
	modelStream           *bool
	modelNativeCompaction *bool
	groupFilters          usagestats.UsageLogFilters
	groupCalls            int
	groupNativeCompaction *bool
	trendMismatch         *bool
	modelMismatch         *bool
	groupMismatch         *bool
	rankingLimit          int
	ranking               []usagestats.UserSpendingRankingItem
	rankingTotal          float64
}

func (s *dashboardUsageRepoCapture) GetUsageTrendWithUsageFilters(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	filters usagestats.UsageLogFilters,
) ([]usagestats.TrendDataPoint, error) {
	s.trendFilters = filters
	s.trendCalls++
	s.trendDisplayCost = filters.AdminDisplayCost
	s.trendRequestType = filters.RequestType
	s.trendStream = filters.Stream
	s.trendNativeCompaction = filters.NativeCompactionV2
	s.trendMismatch = filters.UpstreamModelMismatch
	return []usagestats.TrendDataPoint{}, nil
}

func (s *dashboardUsageRepoCapture) GetUsageTrendWithFilters(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	userID, apiKeyID, accountID, groupID int64,
	model string,
	requestType *int16,
	stream *bool,
	billingType *int8,
) ([]usagestats.TrendDataPoint, error) {
	s.trendRequestType = requestType
	s.trendStream = stream
	return []usagestats.TrendDataPoint{}, nil
}

func (s *dashboardUsageRepoCapture) GetModelStatsWithUsageFiltersBySource(
	ctx context.Context,
	startTime, endTime time.Time,
	filters usagestats.UsageLogFilters,
	source string,
) ([]usagestats.ModelStat, error) {
	s.modelFilters = filters
	s.modelCalls++
	s.modelDisplayCost = filters.AdminDisplayCost
	s.modelRequestType = filters.RequestType
	s.modelStream = filters.Stream
	s.modelNativeCompaction = filters.NativeCompactionV2
	s.modelMismatch = filters.UpstreamModelMismatch
	return []usagestats.ModelStat{}, nil
}

func (s *dashboardUsageRepoCapture) GetGroupStatsWithUsageFilters(
	ctx context.Context,
	startTime, endTime time.Time,
	filters usagestats.UsageLogFilters,
) ([]usagestats.GroupStat, error) {
	s.groupFilters = filters
	s.groupCalls++
	s.groupNativeCompaction = filters.NativeCompactionV2
	s.groupMismatch = filters.UpstreamModelMismatch
	return []usagestats.GroupStat{}, nil
}

func (s *dashboardUsageRepoCapture) GetModelStatsWithFilters(
	ctx context.Context,
	startTime, endTime time.Time,
	userID, apiKeyID, accountID, groupID int64,
	requestType *int16,
	stream *bool,
	billingType *int8,
) ([]usagestats.ModelStat, error) {
	s.modelRequestType = requestType
	s.modelStream = stream
	return []usagestats.ModelStat{}, nil
}

func (s *dashboardUsageRepoCapture) GetUserSpendingRanking(
	ctx context.Context,
	startTime, endTime time.Time,
	limit int,
) (*usagestats.UserSpendingRankingResponse, error) {
	s.rankingLimit = limit
	return &usagestats.UserSpendingRankingResponse{
		Ranking:         s.ranking,
		TotalActualCost: s.rankingTotal,
		TotalRequests:   44,
		TotalTokens:     1234,
	}, nil
}

func (s *dashboardUsageRepoCapture) GetUserBreakdownStats(_ context.Context, _, _ time.Time, dim usagestats.UserBreakdownDimension, _ int) ([]usagestats.UserBreakdownItem, error) {
	s.breakdownFilters = dim
	return []usagestats.UserBreakdownItem{}, nil
}

func newDashboardRequestTypeTestRouter(repo *dashboardUsageRepoCapture) *gin.Engine {
	gin.SetMode(gin.TestMode)
	dashboardSvc := service.NewDashboardService(repo, nil, nil, nil)
	handler := NewDashboardHandler(dashboardSvc, nil, nil)
	router := gin.New()
	router.GET("/admin/dashboard/snapshot-v2", handler.GetSnapshotV2)
	router.GET("/admin/dashboard/trend", handler.GetUsageTrend)
	router.GET("/admin/dashboard/models", handler.GetModelStats)
	router.GET("/admin/dashboard/groups", handler.GetGroupStats)
	router.GET("/admin/dashboard/user-breakdown", handler.GetUserBreakdown)
	router.GET("/admin/dashboard/users-ranking", handler.GetUserSpendingRanking)
	return router
}

func TestDashboardSubscriptionGroupFilters(t *testing.T) {
	for _, endpoint := range []string{"trend", "models", "groups", "snapshot-v2", "user-breakdown"} {
		t.Run(endpoint, func(t *testing.T) {
			dashboardTrendCache = newSnapshotCache(30 * time.Second)
			dashboardModelStatsCache = newSnapshotCache(30 * time.Second)
			dashboardGroupStatsCache = newSnapshotCache(30 * time.Second)
			dashboardSnapshotV2Cache = newSnapshotCache(30 * time.Second)
			repo := &dashboardUsageRepoCapture{}
			router := newDashboardRequestTypeTestRouter(repo)
			prefix := "/admin/dashboard/" + endpoint + "?include_stats=false&include_group_stats=true&user_id=7&group_id=8&"
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, prefix+"subscription_group_id=41", nil))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			filters := repo.trendFilters
			switch endpoint {
			case "models":
				filters = repo.modelFilters
			case "groups":
				filters = repo.groupFilters
			case "user-breakdown":
				filters = usagestats.UsageLogFilters{UserID: repo.breakdownFilters.UserID, GroupID: repo.breakdownFilters.GroupID, BillingType: repo.breakdownFilters.BillingType, SubscriptionGroupID: repo.breakdownFilters.SubscriptionGroupID}
			case "snapshot-v2":
				require.Equal(t, int64(41), repo.modelFilters.SubscriptionGroupID)
				require.Equal(t, int64(41), repo.groupFilters.SubscriptionGroupID)
			}
			require.Equal(t, int64(7), filters.UserID)
			require.Equal(t, int64(8), filters.GroupID)
			require.Equal(t, int64(41), filters.SubscriptionGroupID)
			require.NotNil(t, filters.BillingType)
			require.Equal(t, service.BillingTypeSubscription, *filters.BillingType)
			for _, invalid := range []string{"billing_type=0&subscription_group_id=41", "subscription_group_id=0", "subscription_group_id=bad"} {
				rec = httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, prefix+invalid, nil))
				require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			}
			for _, source := range []string{"42", "41"} {
				rec = httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, prefix+"subscription_group_id="+source, nil))
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			}
			switch endpoint {
			case "trend":
				require.Equal(t, 2, repo.trendCalls)
			case "models":
				require.Equal(t, 2, repo.modelCalls)
			case "groups":
				require.Equal(t, 2, repo.groupCalls)
			case "snapshot-v2":
				require.Equal(t, 2, repo.trendCalls)
				require.Equal(t, 2, repo.modelCalls)
				require.Equal(t, 2, repo.groupCalls)
			}
		})
	}
}

func TestDashboardLegacyGroupStatsPreservesAdminDisplayCost(t *testing.T) {
	repo := &dashboardUsageRepoCapture{}
	svc := service.NewDashboardService(repo, nil, nil, nil)
	start := time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC)
	_, err := svc.GetGroupStatsWithFilters(context.Background(), start, start.Add(24*time.Hour), 42, 0, 0, 0, nil, nil, nil)
	require.NoError(t, err)
	require.True(t, repo.groupFilters.AdminDisplayCost)
	require.Equal(t, int64(42), repo.groupFilters.UserID)
}

func TestDashboardGroupDisplayCostCacheIsolation(t *testing.T) {
	for _, path := range []string{
		"/admin/dashboard/groups?",
		"/admin/dashboard/snapshot-v2?include_stats=false&include_trend=false&include_model_stats=false&include_group_stats=true&",
	} {
		dashboardGroupStatsCache = newSnapshotCache(30 * time.Second)
		dashboardSnapshotV2Cache = newSnapshotCache(30 * time.Second)
		repo := &dashboardUsageRepoCapture{}
		router := newDashboardRequestTypeTestRouter(repo)
		for i, flag := range []string{"", "false", "true", "false"} {
			rec := httptest.NewRecorder()
			query := path + "user_id=42&start_date=2026-03-08&end_date=2026-03-08"
			if flag != "" {
				query += "&admin_display_cost=" + flag
			}
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, query, nil))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			if i < 2 {
				require.Equal(t, flag != "false", repo.groupFilters.AdminDisplayCost)
			}
			require.Equal(t, int64(42), repo.groupFilters.UserID)
		}
		require.Equal(t, 2, repo.groupCalls, "raw and display costs must have separate cache entries")
	}
}

func TestDashboardUsagePageDisplayCostCacheIsolation(t *testing.T) {
	dashboardTrendCache = newSnapshotCache(30 * time.Second)
	dashboardModelStatsCache = newSnapshotCache(30 * time.Second)
	dashboardSnapshotV2Cache = newSnapshotCache(30 * time.Second)
	repo := &dashboardUsageRepoCapture{}
	router := newDashboardRequestTypeTestRouter(repo)
	for _, flag := range []string{"true", "false"} {
		for _, path := range []string{"/admin/dashboard/models?", "/admin/dashboard/snapshot-v2?include_stats=false&include_model_stats=false&"} {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"admin_display_cost="+flag, nil))
			require.Equal(t, http.StatusOK, rec.Code)
		}
		require.Equal(t, flag == "true", repo.modelDisplayCost)
		require.Equal(t, flag == "true", repo.trendDisplayCost)
	}
}

func TestDashboardTrendRequestTypePriority(t *testing.T) {
	repo := &dashboardUsageRepoCapture{}
	router := newDashboardRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/admin/dashboard/trend?request_type=ws_v2&stream=bad", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, repo.trendRequestType)
	require.Equal(t, int16(service.RequestTypeWSV2), *repo.trendRequestType)
	require.Nil(t, repo.trendStream)
}

func TestDashboardTrendInvalidRequestType(t *testing.T) {
	repo := &dashboardUsageRepoCapture{}
	router := newDashboardRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/admin/dashboard/trend?request_type=bad", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestDashboardTrendInvalidStream(t *testing.T) {
	repo := &dashboardUsageRepoCapture{}
	router := newDashboardRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/admin/dashboard/trend?stream=bad", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestDashboardModelStatsRequestTypePriority(t *testing.T) {
	repo := &dashboardUsageRepoCapture{}
	router := newDashboardRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/admin/dashboard/models?request_type=sync&stream=bad", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, repo.modelRequestType)
	require.Equal(t, int16(service.RequestTypeSync), *repo.modelRequestType)
	require.Nil(t, repo.modelStream)
}

func TestDashboardModelStatsInvalidRequestType(t *testing.T) {
	repo := &dashboardUsageRepoCapture{}
	router := newDashboardRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/admin/dashboard/models?request_type=bad", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestDashboardModelStatsInvalidStream(t *testing.T) {
	repo := &dashboardUsageRepoCapture{}
	router := newDashboardRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/admin/dashboard/models?stream=bad", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestDashboardModelStatsInvalidModelSource(t *testing.T) {
	repo := &dashboardUsageRepoCapture{}
	router := newDashboardRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/admin/dashboard/models?model_source=invalid", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestDashboardModelStatsValidModelSource(t *testing.T) {
	repo := &dashboardUsageRepoCapture{}
	router := newDashboardRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/admin/dashboard/models?model_source=upstream", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
}

func TestDashboardNativeCompactionFilterPropagatesAlongsideTransport(t *testing.T) {
	resetDashboardReadCachesForTest()
	repo := &dashboardUsageRepoCapture{}
	router := newDashboardRequestTypeTestRouter(repo)

	for _, path := range []string{
		"/admin/dashboard/trend?request_type=stream&native_compaction_v2=true",
		"/admin/dashboard/models?request_type=stream&native_compaction_v2=true",
		"/admin/dashboard/groups?request_type=stream&native_compaction_v2=true",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, path)
	}

	require.NotNil(t, repo.trendNativeCompaction)
	require.True(t, *repo.trendNativeCompaction)
	require.NotNil(t, repo.modelNativeCompaction)
	require.True(t, *repo.modelNativeCompaction)
	require.NotNil(t, repo.groupNativeCompaction)
	require.True(t, *repo.groupNativeCompaction)
	require.NotNil(t, repo.trendRequestType)
	require.Equal(t, int16(service.RequestTypeStream), *repo.trendRequestType)
}

func TestDashboardNativeCompactionFilterRejectsInvalidBoolean(t *testing.T) {
	repo := &dashboardUsageRepoCapture{}
	router := newDashboardRequestTypeTestRouter(repo)

	for _, path := range []string{
		"/admin/dashboard/trend?native_compaction_v2=invalid",
		"/admin/dashboard/models?native_compaction_v2=invalid",
		"/admin/dashboard/groups?native_compaction_v2=invalid",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code, path)
	}
}

func TestDashboardModelAuditFilterPropagatesToTrendModelAndGroupQueries(t *testing.T) {
	resetDashboardReadCachesForTest()
	repo := &dashboardUsageRepoCapture{}
	router := newDashboardRequestTypeTestRouter(repo)

	for _, path := range []string{
		"/admin/dashboard/trend?upstream_model_mismatch=true",
		"/admin/dashboard/models?upstream_model_mismatch=true",
		"/admin/dashboard/groups?upstream_model_mismatch=true",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, path)
	}

	require.NotNil(t, repo.trendMismatch)
	require.True(t, *repo.trendMismatch)
	require.NotNil(t, repo.modelMismatch)
	require.True(t, *repo.modelMismatch)
	require.NotNil(t, repo.groupMismatch)
	require.True(t, *repo.groupMismatch)
}

func TestDashboardModelAuditFilterRejectsInvalidBoolean(t *testing.T) {
	repo := &dashboardUsageRepoCapture{}
	router := newDashboardRequestTypeTestRouter(repo)

	for _, path := range []string{
		"/admin/dashboard/trend?upstream_model_mismatch=invalid",
		"/admin/dashboard/models?upstream_model_mismatch=invalid",
		"/admin/dashboard/groups?upstream_model_mismatch=invalid",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code, path)
	}
}

func TestDashboardUsersRankingLimitAndCache(t *testing.T) {
	dashboardUsersRankingCache = newSnapshotCache(5 * time.Minute)
	repo := &dashboardUsageRepoCapture{
		ranking: []usagestats.UserSpendingRankingItem{
			{UserID: 7, Email: "rank@example.com", ActualCost: 10.5, Requests: 3, Tokens: 300},
		},
		rankingTotal: 88.8,
	}
	router := newDashboardRequestTypeTestRouter(repo)

	req := httptest.NewRequest(http.MethodGet, "/admin/dashboard/users-ranking?limit=100&start_date=2025-01-01&end_date=2025-01-02", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 50, repo.rankingLimit)
	require.Contains(t, rec.Body.String(), "\"total_actual_cost\":88.8")
	require.Contains(t, rec.Body.String(), "\"total_requests\":44")
	require.Contains(t, rec.Body.String(), "\"total_tokens\":1234")
	require.Equal(t, "miss", rec.Header().Get("X-Snapshot-Cache"))

	req2 := httptest.NewRequest(http.MethodGet, "/admin/dashboard/users-ranking?limit=100&start_date=2025-01-01&end_date=2025-01-02", nil)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)

	require.Equal(t, http.StatusOK, rec2.Code)
	require.Equal(t, "hit", rec2.Header().Get("X-Snapshot-Cache"))
}
