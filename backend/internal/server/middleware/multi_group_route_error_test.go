package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAbortWithMultiGroupRouteStateReturnsOrderedMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := completedMultiGroupRouteStateForTest()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	require.True(t, abortWithMultiGroupRouteState(c, state))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)

	var payload struct {
		Code     string `json:"code"`
		Message  string `json:"message"`
		Reason   string `json:"reason"`
		Metadata struct {
			GroupFailures []service.APIKeyGroupFailure `json:"group_failures"`
		} `json:"metadata"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	require.Equal(t, "NO_AVAILABLE_BILLING_GROUP", payload.Code)
	require.Equal(t, "multi_group_route_unavailable", payload.Reason)
	require.Equal(t, "当前请求无可用分组: 分组 分组名称(#5) 无可用账号, 分组 按量计费(#3) 账户余额不足", payload.Message)
	require.Len(t, payload.Metadata.GroupFailures, 2)
	require.Equal(t, int64(5), payload.Metadata.GroupFailures[0].GroupID)
	require.Equal(t, service.GroupFailureCodeNoAvailableAccounts, payload.Metadata.GroupFailures[0].Code)
	require.Equal(t, int64(3), payload.Metadata.GroupFailures[1].GroupID)
	require.Equal(t, service.GroupFailureCodeInsufficientBalance, payload.Metadata.GroupFailures[1].Code)
}

func TestAbortWithMultiGroupRouteStateUsesProtocolEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name  string
		path  string
		check func(*testing.T, map[string]any)
	}{
		{
			name: "openai chat",
			path: "/v1/chat/completions",
			check: func(t *testing.T, payload map[string]any) {
				errorPayload, ok := payload["error"].(map[string]any)
				require.True(t, ok)
				require.Equal(t, "api_error", errorPayload["type"])
				require.Equal(t, "multi_group_route_unavailable", errorPayload["reason"])
				require.NotContains(t, errorPayload, "code")
			},
		},
		{
			name: "openai responses",
			path: "/v1/responses",
			check: func(t *testing.T, payload map[string]any) {
				errorPayload, ok := payload["error"].(map[string]any)
				require.True(t, ok)
				require.Equal(t, "api_error", errorPayload["type"])
				require.Equal(t, "api_error", errorPayload["code"])
				require.Equal(t, "multi_group_route_unavailable", errorPayload["reason"])
			},
		},
		{
			name: "anthropic",
			path: "/v1/messages",
			check: func(t *testing.T, payload map[string]any) {
				require.Equal(t, "error", payload["type"])
				errorPayload, ok := payload["error"].(map[string]any)
				require.True(t, ok)
				require.Equal(t, "api_error", errorPayload["type"])
				require.Equal(t, "multi_group_route_unavailable", errorPayload["reason"])
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, nil)

			require.True(t, abortWithMultiGroupRouteState(c, completedMultiGroupRouteStateForTest()))
			require.Equal(t, http.StatusServiceUnavailable, w.Code)
			var payload map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
			tc.check(t, payload)
		})
	}
}

func TestAbortWithBillingSelectionErrorMapsInvalidAndSuspendedSubscriptions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name string
		err  error
		code string
	}{
		{name: "invalid", err: service.ErrSubscriptionInvalid, code: "SUBSCRIPTION_INVALID"},
		{name: "suspended", err: service.ErrSubscriptionSuspended, code: "SUBSCRIPTION_SUSPENDED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

			abortWithBillingSelectionError(c, tc.err, nil)

			require.Equal(t, http.StatusForbidden, w.Code)
			var payload struct {
				Code string `json:"code"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
			require.Equal(t, tc.code, payload.Code)
		})
	}
}

func TestAbortWithGoogleMultiGroupRouteStateKeepsGoogleEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	state := completedMultiGroupRouteStateForTest()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	require.True(t, abortWithGoogleMultiGroupRouteState(c, state))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)

	var payload struct {
		Error struct {
			Code     int    `json:"code"`
			Message  string `json:"message"`
			Status   string `json:"status"`
			Reason   string `json:"reason"`
			Metadata struct {
				GroupFailures []service.APIKeyGroupFailure `json:"group_failures"`
			} `json:"metadata"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	require.Equal(t, http.StatusServiceUnavailable, payload.Error.Code)
	require.Equal(t, "INTERNAL", payload.Error.Status)
	require.Equal(t, "multi_group_route_unavailable", payload.Error.Reason)
	require.Len(t, payload.Error.Metadata.GroupFailures, 2)
}

func TestMultiGroupRouteProtocolForPathMatchesRegisteredImageRoutes(t *testing.T) {
	for _, path := range []string{
		"/v1/images/generations",
		"/images/generations",
		"/v1/images/edits",
		"/images/edits",
		"/v1/images/generations/async",
		"/images/generations/async",
		"/v1/images/edits/async",
		"/images/edits/async",
		"/v1/images/tasks/imgtask_123",
		"/images/tasks/imgtask_123",
		"/v1/images/preuploads",
		"/images/preuploads",
		"/v1/images/batches",
		"/v1/images/batches/models",
		"/v1/images/batches/imgbatch_123",
		"/v1/images/batches/imgbatch_123/items",
		"/v1/images/batches/imgbatch_123/items/item_123/content",
		"/v1/images/batches/imgbatch_123/download",
		"/v1/images/batches/imgbatch_123/cancel",
		"/v1/images/batches/imgbatch_123/outputs",
	} {
		t.Run(path, func(t *testing.T) {
			require.Equal(t, "openai", multiGroupRouteProtocolForPath(path))
		})
	}

	for _, path := range []string{
		"/v1/images/generations/sync",
		"/images/edits/async/result",
		"/v1/images/tasks",
		"/images/tasks/imgtask_123/result",
		"/images/batches",
		"/v1/images/batches/imgbatch_123/items/item_123",
	} {
		t.Run("unregistered "+path, func(t *testing.T) {
			require.Empty(t, multiGroupRouteProtocolForPath(path))
		})
	}
}

func TestAuthMultiGroupSummaryCapturesOriginalModelAcrossProtocols(t *testing.T) {
	for _, tc := range []struct {
		path  string
		write func(*gin.Context, *service.APIKeyGroupRouteState) bool
	}{
		{"/v1/responses", abortWithMultiGroupRouteState},
		{"/v1/messages", abortWithMultiGroupRouteState},
		{"/v1beta/models/gemini:generateContent", abortWithGoogleMultiGroupRouteState},
	} {
		t.Run(tc.path, func(t *testing.T) {
			state := service.NewAPIKeyGroupRouteState([]*service.Group{{ID: 19, Name: "hidden-one"}, {ID: 21, Name: "hidden-two"}})
			for i := range state.Statuses {
				state.RecordFailure(i, service.GroupFailurePhaseSelector, service.GroupFailureCodeDisabled, "", nil)
			}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{"model":"gpt-6.1-sol"}`))
			require.True(t, tc.write(c, state))
			require.Equal(t, http.StatusForbidden, w.Code)
			var payload map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
			err := payload["error"].(map[string]any)
			require.Equal(t, "模型 gpt-6.1-sol 无可用分组", err["message"])
			require.Empty(t, err["metadata"].(map[string]any)["group_failures"])
			require.Contains(t, w.Body.String(), `"group_failures":[]`)
			require.NotContains(t, w.Body.String(), "hidden-")
		})
	}
}

func completedMultiGroupRouteStateForTest() *service.APIKeyGroupRouteState {
	first := &service.Group{ID: 5, Name: "分组名称", Status: service.StatusActive}
	second := &service.Group{ID: 3, Name: "按量计费", Status: service.StatusActive}
	state := service.NewAPIKeyGroupRouteState([]*service.Group{first, second})
	state.RecordFailure(0, service.GroupFailurePhaseHandler, service.GroupFailureCodeNoAvailableAccounts, "internal account selector error", service.ErrNoAvailableAccounts)
	state.RecordFailure(1, service.GroupFailurePhaseSelector, service.GroupFailureCodeInsufficientBalance, "internal balance error", service.ErrInsufficientBalance)
	return state
}
