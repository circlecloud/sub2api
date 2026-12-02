package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type adminTimeRangeRepo struct {
	service.UsageLogRepository
	ranges  map[string][2]time.Time
	filters map[string]usagestats.UsageLogFilters
	calls   map[string]int
}

func (r *adminTimeRangeRepo) record(name string, start, end time.Time, filters usagestats.UsageLogFilters) {
	r.ranges[name] = [2]time.Time{start, end}
	r.filters[name] = filters
	r.calls[name]++
}

func (r *adminTimeRangeRepo) ListWithFilters(_ context.Context, params pagination.PaginationParams, filters usagestats.UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	start, end := time.Time{}, time.Time{}
	if filters.StartTime != nil {
		start = *filters.StartTime
	}
	if filters.EndTime != nil {
		end = *filters.EndTime
	}
	r.record("list", start, end, filters)
	return []service.UsageLog{}, &pagination.PaginationResult{Page: params.Page, PageSize: params.PageSize}, nil
}

func (r *adminTimeRangeRepo) GetStatsWithFilters(_ context.Context, filters usagestats.UsageLogFilters) (*usagestats.UsageStats, error) {
	r.record("stats", *filters.StartTime, *filters.EndTime, filters)
	return &usagestats.UsageStats{TotalRequests: int64(r.calls["stats"])}, nil
}

func (r *adminTimeRangeRepo) GetDashboardStats(_ context.Context) (*usagestats.DashboardStats, error) {
	r.calls["overview"]++
	return &usagestats.DashboardStats{TotalRequests: 100, TodayRequests: 7}, nil
}

func (r *adminTimeRangeRepo) GetUsageTrendWithUsageFilters(_ context.Context, start, end time.Time, _ string, filters usagestats.UsageLogFilters) ([]usagestats.TrendDataPoint, error) {
	r.record("trend", start, end, filters)
	return []usagestats.TrendDataPoint{{Requests: int64(r.calls["trend"])}}, nil
}

func (r *adminTimeRangeRepo) GetModelStatsWithUsageFiltersBySource(_ context.Context, start, end time.Time, filters usagestats.UsageLogFilters, _ string) ([]usagestats.ModelStat, error) {
	r.record("models", start, end, filters)
	return []usagestats.ModelStat{{Requests: int64(r.calls["models"])}}, nil
}

func (r *adminTimeRangeRepo) GetGroupStatsWithUsageFilters(_ context.Context, start, end time.Time, filters usagestats.UsageLogFilters) ([]usagestats.GroupStat, error) {
	r.record("groups", start, end, filters)
	return []usagestats.GroupStat{}, nil
}

func (r *adminTimeRangeRepo) GetUserBreakdownStats(_ context.Context, start, end time.Time, _ usagestats.UserBreakdownDimension, _ int) ([]usagestats.UserBreakdownItem, error) {
	r.record("breakdown", start, end, usagestats.UsageLogFilters{})
	return []usagestats.UserBreakdownItem{}, nil
}

func newAdminTimeRangeRouter(t *testing.T) (*gin.Engine, *adminTimeRangeRepo) {
	t.Helper()
	reset := func() {
		resetDashboardReadCachesForTest()
		usageStatsCache = newSnapshotCache(30 * time.Second)
	}
	reset()
	t.Cleanup(reset)
	gin.SetMode(gin.TestMode)
	repo := &adminTimeRangeRepo{
		ranges: make(map[string][2]time.Time), filters: make(map[string]usagestats.UsageLogFilters), calls: make(map[string]int),
	}
	usage := NewUsageHandler(service.NewUsageService(repo, nil, nil, nil), nil, nil, nil)
	dashboard := NewDashboardHandler(service.NewDashboardService(repo, nil, nil, nil), nil, nil)
	router := gin.New()
	router.GET("/usage", usage.List)
	router.GET("/stats", usage.Stats)
	router.GET("/models", dashboard.GetModelStats)
	router.GET("/snapshot", dashboard.GetSnapshotV2)
	router.GET("/breakdown", dashboard.GetUserBreakdown)
	return router, repo
}

func requestAdminTimeRange(t *testing.T, router *gin.Engine, path string, query url.Values, status int) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"?"+query.Encode(), nil))
	require.Equal(t, status, rec.Code, rec.Body.String())
	return rec
}

func TestAdminExactTimeRangeRejectsInvalidPairs(t *testing.T) {
	for _, path := range []string{"/usage", "/stats", "/models", "/snapshot", "/breakdown"} {
		t.Run(path, func(t *testing.T) {
			router, repo := newAdminTimeRangeRouter(t)
			for _, pair := range [][2]string{
				{"2026-03-08T10:15:00Z", ""}, {"", "2026-03-08T10:45:00Z"}, {"", ""},
				{"invalid", "2026-03-08T10:45:00Z"},
				{"2026-03-08T10:15:00", "2026-03-08T10:45:00Z"},
				{"2026-03-08T10:15:00Z", "2026-03-08T10:45:00"},
				{"2026-03-08T10:45:00Z", "2026-03-08T10:15:00Z"},
				{"2026-03-08T10:15:00Z", "2026-03-08T10:15:00Z"},
				{"2026-03-08T10:15:00.001Z", "2026-03-08T10:45:00Z"},
				{"2026-03-08T10:15:00Z", "2026-03-08T10:45:00.0000000001Z"},
				{"2026-03-08T1:15:00Z", "2026-03-08T10:45:00Z"},
				{"2026-03-08T10:15:00+24:00", "2026-03-08T10:45:00Z"},
				{"2026-03-08T10:15:00+00:60", "2026-03-08T10:45:00Z"},
			} {
				query := url.Values{"start_time": {pair[0]}, "end_time": {pair[1]}, "start_date": {"2026-03-01"}, "end_date": {"2026-03-08"}}
				requestAdminTimeRange(t, router, path, query, http.StatusBadRequest)
			}
			for _, key := range []string{"start_time", "end_time"} {
				requestAdminTimeRange(t, router, path, url.Values{key: {"2026-03-08T10:15:00Z"}}, http.StatusBadRequest)
			}
			require.Empty(t, repo.calls, "invalid ranges must not reach the repository")
		})
	}
}

func TestAdminExactTimeRangeOverridesDatesAndPropagatesBoundaries(t *testing.T) {
	for _, path := range []string{"/usage", "/stats", "/models", "/snapshot", "/breakdown"} {
		for _, date := range []string{"2026-03-08", "invalid-date"} {
			t.Run(path+"/"+date, func(t *testing.T) {
				router, repo := newAdminTimeRangeRouter(t)
				query := url.Values{
					"start_time": {"2026-03-08T01:59:30.000-05:00"}, "end_time": {"2026-03-08T03:01:00-04:00"},
					"start_date": {date}, "end_date": {date}, "timezone": {"Asia/Shanghai"},
					"include_stats": {"false"}, "include_group_stats": {"true"},
				}
				rec := requestAdminTimeRange(t, router, path, query, http.StatusOK)
				start := time.Date(2026, 3, 8, 6, 59, 30, 0, time.UTC)
				end := time.Date(2026, 3, 8, 7, 1, 0, 0, time.UTC)
				require.NotEmpty(t, repo.ranges)
				for name, bounds := range repo.ranges {
					require.Equal(t, [2]time.Time{start, end}, bounds, name)
				}
				for _, name := range []string{"list", "stats", "trend", "groups"} {
					if _, ok := repo.filters[name]; ok {
						require.True(t, repo.filters[name].ExactTimeRange, name)
					}
				}
				if path == "/models" || path == "/snapshot" || path == "/breakdown" {
					var response struct {
						Data map[string]json.RawMessage `json:"data"`
					}
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
					require.JSONEq(t, `"2026-03-08T06:59:30Z"`, string(response.Data["start_time"]))
					require.JSONEq(t, `"2026-03-08T07:01:00Z"`, string(response.Data["end_time"]))
					require.JSONEq(t, `"2026-03-08"`, string(response.Data["end_date"]))
				}
			})
		}
	}
}

func TestAdminDateRangeCompatibility(t *testing.T) {
	for _, tc := range []struct {
		date  string
		hours time.Duration
	}{{"2026-03-08", 23}, {"2026-11-01", 25}} {
		for _, path := range []string{"/usage", "/stats", "/models", "/snapshot", "/breakdown"} {
			t.Run(path+"/"+tc.date, func(t *testing.T) {
				router, repo := newAdminTimeRangeRouter(t)
				query := url.Values{"start_date": {tc.date}, "end_date": {tc.date}, "timezone": {"America/New_York"}, "include_stats": {"false"}}
				rec := requestAdminTimeRange(t, router, path, query, http.StatusOK)
				for name, bounds := range repo.ranges {
					require.Equal(t, tc.hours*time.Hour, bounds[1].Sub(bounds[0]), name)
					require.Equal(t, tc.date, bounds[0].Format("2006-01-02"), name)
				}
				for name, filters := range repo.filters {
					require.False(t, filters.ExactTimeRange, name)
				}
				if path == "/models" || path == "/snapshot" || path == "/breakdown" {
					require.NotContains(t, rec.Body.String(), `"start_time"`)
					require.Contains(t, rec.Body.String(), `"end_date":"`+tc.date+`"`)
				}
				query.Set("start_date", "invalid")
				status := http.StatusOK
				if path == "/usage" || path == "/stats" {
					status = http.StatusBadRequest
				}
				requestAdminTimeRange(t, router, path, query, status)
			})
		}
	}
}

func TestAdminDateRangeKeepsOptionalUsageBounds(t *testing.T) {
	router, repo := newAdminTimeRangeRouter(t)
	requestAdminTimeRange(t, router, "/usage", url.Values{"start_date": {"2026-03-08"}, "timezone": {"UTC"}}, http.StatusOK)
	require.NotNil(t, repo.filters["list"].StartTime)
	require.Nil(t, repo.filters["list"].EndTime)
	requestAdminTimeRange(t, router, "/usage", url.Values{"end_date": {"2026-03-08"}, "timezone": {"UTC"}}, http.StatusOK)
	require.Nil(t, repo.filters["list"].StartTime)
	require.Equal(t, "2026-03-09T00:00:00Z", repo.filters["list"].EndTime.Format(time.RFC3339))
	// Stats historically uses the requested period unless both date fields are non-empty.
	requestAdminTimeRange(t, router, "/stats", url.Values{"start_date": {"invalid"}, "period": {"today"}, "timezone": {"UTC"}}, http.StatusOK)
	require.False(t, repo.filters["stats"].ExactTimeRange)
	require.Equal(t, 0, repo.filters["stats"].StartTime.Hour())
	require.WithinDuration(t, time.Now(), *repo.filters["stats"].EndTime, time.Minute)
}

func TestAdminExactTimeRangeCacheIsolation(t *testing.T) {
	for _, tc := range []struct{ path, call, header string }{
		{"/stats", "stats", "X-Usage-Stats-Cache"}, {"/models", "models", "X-Snapshot-Cache"}, {"/snapshot", "trend", "X-Snapshot-Cache"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			router, repo := newAdminTimeRangeRouter(t)
			for _, bounds := range []struct {
				start, end, cache string
				calls             int
			}{
				{"2026-03-08T10:15:00Z", "2026-03-08T10:45:00Z", "miss", 1},
				{"2026-03-08T10:16:00Z", "2026-03-08T10:45:00Z", "miss", 2},
				{"2026-03-08T10:16:00Z", "2026-03-08T10:45:00Z", "hit", 2},
				{"2026-03-08T10:16:00Z", "2026-03-08T10:46:00Z", "miss", 3},
				{"2026-03-08T18:15:00+08:00", "2026-03-08T18:45:00+08:00", "hit", 3},
			} {
				query := url.Values{"start_time": {bounds.start}, "end_time": {bounds.end}, "include_stats": {"false"}}
				rec := requestAdminTimeRange(t, router, tc.path, query, http.StatusOK)
				require.Equal(t, bounds.cache, rec.Header().Get(tc.header))
				require.Equal(t, bounds.calls, repo.calls[tc.call])
			}
		})
	}
}

func TestSnapshotExactTimeRangeKeepsOverviewSemantics(t *testing.T) {
	router, repo := newAdminTimeRangeRouter(t)
	for _, start := range []string{"2026-03-08T10:15:00Z", "2026-03-08T10:30:00Z"} {
		query := url.Values{"start_time": {start}, "end_time": {"2026-03-08T10:45:00Z"}, "include_trend": {"false"}, "include_model_stats": {"false"}}
		rec := requestAdminTimeRange(t, router, "/snapshot", query, http.StatusOK)
		require.Contains(t, rec.Body.String(), `"total_requests":100`)
		require.Contains(t, rec.Body.String(), `"today_requests":7`)
	}
	require.Equal(t, 2, repo.calls["overview"])
	require.Empty(t, repo.ranges)
}

func TestSnapshotExactTimeRangeSeparatesDateAggregationAndCostModes(t *testing.T) {
	router, repo := newAdminTimeRangeRouter(t)
	query := url.Values{"start_date": {"2026-03-08"}, "end_date": {"2026-03-08"}, "timezone": {"UTC"}, "include_stats": {"false"}}
	requestAdminTimeRange(t, router, "/snapshot", query, http.StatusOK)
	require.False(t, repo.filters["trend"].ExactTimeRange)
	query.Set("start_time", "2026-03-08T00:00:00Z")
	query.Set("end_time", "2026-03-09T00:00:00Z")
	for _, displayCost := range []string{"false", "true"} {
		query.Set("admin_display_cost", displayCost)
		rec := requestAdminTimeRange(t, router, "/snapshot", query, http.StatusOK)
		require.Equal(t, "miss", rec.Header().Get("X-Snapshot-Cache"))
		require.True(t, repo.filters["trend"].ExactTimeRange)
		require.Equal(t, displayCost == "true", repo.filters["trend"].AdminDisplayCost)
		require.Contains(t, rec.Body.String(), `"end_date":"2026-03-08"`)
	}
	require.Equal(t, 3, repo.calls["trend"])
}
