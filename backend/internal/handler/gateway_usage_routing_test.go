package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGatewayUsageReturnsMultiGroupRoutingPreview(t *testing.T) {
	gin.SetMode(gin.TestMode)

	groupA := &service.Group{ID: 1, Name: "standard", SubscriptionType: service.SubscriptionTypeStandard}
	groupB := &service.Group{ID: 2, Name: "subscription", SubscriptionType: service.SubscriptionTypeSubscription}
	user := &service.User{ID: 7, Status: service.StatusActive, Balance: 10}
	apiKey := &service.APIKey{
		ID:         100,
		UserID:     user.ID,
		Status:     service.StatusActive,
		User:       user,
		Group:      groupB,
		GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{groupA, groupB}},
	}
	apiKey.GroupID = &groupB.ID
	selection := &service.APIKeyGroupSelection{Group: groupB, Subscription: &service.UserSubscription{ID: 99, UserID: user.ID, GroupID: groupB.ID}, SortOrder: 1}
	h := &GatewayHandler{}

	router := gin.New()
	router.GET("/v1/usage", func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: user.ID})
		c.Set(string(middleware2.ContextKeyBillingGroupSelection), selection)
		h.Usage(c)
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/usage", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["multi_group_routing_enabled"])
	require.Equal(t, []any{float64(1), float64(2)}, body["group_ids"])
	current, ok := body["current_group"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, float64(2), current["group_id"])
	require.Equal(t, "subscription", current["group_name"])
	require.Equal(t, service.SubscriptionTypeSubscription, current["subscription_type"])
	require.Equal(t, "subscription", current["billing_mode"])
	require.Equal(t, float64(1), current["sort_order"])
	require.Equal(t, float64(99), current["subscription_id"])
}

func TestGatewayUsageZeroesInactiveSubscriptionWindows(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dailyLimit := 10.0
	weeklyLimit := 20.0
	monthlyLimit := 30.0
	weeklyStart := time.Now().UTC().Add(-time.Hour)
	group := &service.Group{
		ID:               1,
		Name:             "subscription",
		SubscriptionType: service.SubscriptionTypeSubscription,
		DailyLimitUSD:    &dailyLimit,
		WeeklyLimitUSD:   &weeklyLimit,
		MonthlyLimitUSD:  &monthlyLimit,
	}
	user := &service.User{ID: 7, Status: service.StatusActive, Balance: 0}
	apiKey := &service.APIKey{ID: 100, UserID: user.ID, Status: service.StatusActive, User: user, Group: group}
	apiKey.GroupID = &group.ID
	subscription := &service.UserSubscription{
		ID:                99,
		UserID:            user.ID,
		GroupID:           group.ID,
		Status:            service.SubscriptionStatusActive,
		ExpiresAt:         time.Now().Add(24 * time.Hour),
		DailyUsageUSD:     9,
		WeeklyUsageUSD:    5,
		MonthlyUsageUSD:   29,
		WeeklyWindowStart: &weeklyStart,
	}
	h := &GatewayHandler{}

	router := gin.New()
	router.GET("/v1/usage", func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: user.ID})
		c.Set(string(middleware2.ContextKeySubscription), subscription)
		h.Usage(c)
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/usage", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, float64(10), body["remaining"])
	payload, ok := body["subscription"].(map[string]any)
	require.True(t, ok)
	require.Zero(t, payload["daily_usage_usd"])
	require.Equal(t, float64(5), payload["weekly_usage_usd"])
	require.Zero(t, payload["monthly_usage_usd"])
}

func TestGatewayUsageReturnsUnavailableReason(t *testing.T) {
	gin.SetMode(gin.TestMode)

	group := &service.Group{ID: 1, Name: "subscription", SubscriptionType: service.SubscriptionTypeSubscription}
	user := &service.User{ID: 7, Status: service.StatusActive, Balance: 0}
	apiKey := &service.APIKey{ID: 100, UserID: user.ID, Status: service.StatusActive, User: user, Group: group, GroupRoute: &service.APIKeyGroupRoute{Groups: []*service.Group{group}}}
	apiKey.GroupID = &group.ID
	h := &GatewayHandler{}

	router := gin.New()
	router.GET("/v1/usage", func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: user.ID})
		c.Set(string(middleware2.ContextKeyCurrentGroupUnavailableReason), "insufficient balance")
		h.Usage(c)
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/usage", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["multi_group_routing_enabled"])
	require.Equal(t, "insufficient balance", body["current_group_unavailable_reason"])
	require.Nil(t, body["current_group"])
}
