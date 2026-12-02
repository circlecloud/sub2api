package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAttachMessagesTimingBreakdownFromContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	keys := []string{
		service.OpsAuthLatencyMsKey,
		service.OpsRoutingLatencyMsKey,
		service.OpsFirstByteLatencyMsKey,
		service.OpsTimeToFirstTokenMsKey,
		service.OpsStreamFirstEventLatencyMsKey,
	}
	for _, tc := range []struct {
		name     string
		observed bool
		value    int64
	}{
		{name: "missing"},
		{name: "zero", observed: true},
		{name: "observed", observed: true, value: 17},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			if tc.observed {
				for _, key := range keys {
					c.Set(key, tc.value)
				}
			}
			// These attempt-local metrics are not part of the Messages handler snapshot.
			c.Set(service.OpsGatewayPrepareLatencyMsKey, int64(99))
			c.Set(service.OpsUpstreamLatencyMsKey, int64(99))
			result := &service.ForwardResult{}
			attachMessagesTimingBreakdownFromContext(c, result)
			for _, key := range keys {
				c.Set(key, int64(999))
			}
			for _, value := range []*int{result.AuthLatencyMs, result.RoutingLatencyMs, result.FirstByteMs, result.FirstTokenMs, result.StreamFirstEventMs} {
				if tc.observed {
					require.NotNil(t, value)
					require.Equal(t, int(tc.value), *value, "the submitted value must be independent of later context reuse")
				} else {
					require.Nil(t, value)
				}
			}
		})
	}

	t.Run("existing_result", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		for _, key := range keys {
			c.Set(key, int64(99))
		}
		zero, observed := 0, 17
		result := &service.ForwardResult{AuthLatencyMs: &zero, RoutingLatencyMs: &observed, FirstByteMs: &zero, FirstTokenMs: &observed, StreamFirstEventMs: &zero}
		expected := *result
		attachMessagesTimingBreakdownFromContext(c, result)
		require.Equal(t, expected, *result, "forwarded timing, including a real zero, has priority")
	})
	attachMessagesTimingBreakdownFromContext(nil, &service.ForwardResult{})
	attachMessagesTimingBreakdownFromContext(&gin.Context{}, nil)
}

func TestUsageUnrestrictedIncludesWeeklyWindowStart(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)

	weeklyWindowStart := time.Date(2026, time.July, 13, 0, 30, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	c.Set(string(middleware.ContextKeySubscription), &service.UserSubscription{
		WeeklyWindowStart: &weeklyWindowStart,
	})

	handler := &GatewayHandler{}
	handler.usageUnrestricted(
		c,
		context.Background(),
		&service.APIKey{Group: &service.Group{
			Name:             "Weekly plan",
			SubscriptionType: service.SubscriptionTypeSubscription,
		}},
		middleware.AuthSubject{},
		nil,
		nil,
		nil,
		gin.H{"multi_group_routing_enabled": true},
	)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Subscription struct {
			WeeklyWindowStart *time.Time `json:"weekly_window_start"`
		} `json:"subscription"`
		MultiGroupRoutingEnabled bool `json:"multi_group_routing_enabled"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.NotNil(t, response.Subscription.WeeklyWindowStart)
	require.True(t, weeklyWindowStart.Equal(*response.Subscription.WeeklyWindowStart))
	require.True(t, response.MultiGroupRoutingEnabled)
}
