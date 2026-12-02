package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type usageActivityRepositoryStub struct {
	mu       sync.Mutex
	calls    int
	userIDs  []int64
	timezone []string
}

func (s *usageActivityRepositoryStub) GetUserDailyActivity(_ context.Context, userID int64, timezoneName string, start, end time.Time) ([]usagestats.UserDailyActivity, error) {
	s.mu.Lock()
	s.calls++
	s.userIDs = append(s.userIDs, userID)
	s.timezone = append(s.timezone, timezoneName)
	s.mu.Unlock()
	if end.After(start) {
		return []usagestats.UserDailyActivity{{Date: start.Format(time.DateOnly), Requests: 2, TotalTokens: 10, ActualCost: 0.5}}, nil
	}
	return nil, nil
}

func (s *usageActivityRepositoryStub) snapshot() (int, []int64, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, append([]int64(nil), s.userIDs...), append([]string(nil), s.timezone...)
}

func newUsageActivityHandlerRouter(activityService *service.UsageActivityService, authenticated bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewUsageHandler(nil, activityService, nil, nil, nil, nil, nil)
	router := gin.New()
	if authenticated {
		router.Use(func(c *gin.Context) {
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
			c.Next()
		})
	}
	router.GET("/usage/dashboard/activity", h.DashboardActivity)
	return router
}

func TestDashboardActivityRequiresAuthentication(t *testing.T) {
	repo := &usageActivityRepositoryStub{}
	router := newUsageActivityHandlerRouter(service.NewUsageActivityService(repo, nil), false)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/usage/dashboard/activity?timezone=UTC", nil))

	require.Equal(t, http.StatusUnauthorized, recorder.Code)
	calls, _, _ := repo.snapshot()
	require.Zero(t, calls)
}

func TestDashboardActivityRejectsInvalidTimezone(t *testing.T) {
	repo := &usageActivityRepositoryStub{}
	router := newUsageActivityHandlerRouter(service.NewUsageActivityService(repo, nil), true)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/usage/dashboard/activity?timezone=not/a-zone", nil))

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	calls, _, _ := repo.snapshot()
	require.Zero(t, calls)
}

func TestDashboardActivityUsesAuthenticatedUser(t *testing.T) {
	repo := &usageActivityRepositoryStub{}
	router := newUsageActivityHandlerRouter(service.NewUsageActivityService(repo, nil), true)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/usage/dashboard/activity?timezone=America%2FNew_York&user_id=999", nil))

	require.Equal(t, http.StatusOK, recorder.Code)
	calls, userIDs, timezones := repo.snapshot()
	require.Equal(t, 2, calls)
	require.Equal(t, []int64{42, 42}, userIDs)
	require.Equal(t, []string{"America/New_York", "America/New_York"}, timezones)
	var envelope struct {
		Code int                           `json:"code"`
		Data service.UsageActivityResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	require.Zero(t, envelope.Code)
	require.Len(t, envelope.Data.Items, 365)
	require.Equal(t, "America/New_York", envelope.Data.Timezone)
}
