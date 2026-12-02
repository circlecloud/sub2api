package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMultiGroupRouteUnavailableProtocolEnvelopes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	model := "公开\"模型\\\n\t" + strings.Repeat("模", 130)

	t.Run("OpenAI", func(t *testing.T) {
		c, w := multiGroupRouteErrorContext(t, "/v1/chat/completions")
		setOpsRequestContext(c, model, false)
		h := &OpenAIGatewayHandler{}
		require.True(t, h.handleOpenAIMultiGroupRouteUnavailable(c, false))
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		payload := decodeJSONMap(t, w)
		errorPayload := payload["error"].(map[string]any)
		assertMultiGroupRouteErrorModelAndMetadata(t, c, errorPayload)
		require.Equal(t, "api_error", errorPayload["type"])
		require.Equal(t, "multi_group_route_unavailable", errorPayload["reason"])
		require.Len(t, errorPayload["metadata"].(map[string]any)["group_failures"], 2)
	})

	t.Run("Anthropic", func(t *testing.T) {
		c, w := multiGroupRouteErrorContext(t, "/v1/messages")
		setOpsRequestContext(c, model, false)
		h := &OpenAIGatewayHandler{}
		require.True(t, h.handleAnthropicMultiGroupRouteUnavailable(c, false))
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		payload := decodeJSONMap(t, w)
		require.Equal(t, "error", payload["type"])
		errorPayload := payload["error"].(map[string]any)
		assertMultiGroupRouteErrorModelAndMetadata(t, c, errorPayload)
		require.Equal(t, "api_error", errorPayload["type"])
		require.Equal(t, "multi_group_route_unavailable", errorPayload["reason"])
	})

	t.Run("Responses", func(t *testing.T) {
		c, w := multiGroupRouteErrorContext(t, "/v1/responses")
		setOpsRequestContext(c, model, false)
		h := &GatewayHandler{}
		h.responsesNoAvailableAccountsResponse(c, http.StatusServiceUnavailable, nil, nil, "gpt-test", service.OpenAIAccountScheduleDecision{}, service.ErrNoAvailableAccounts, 0)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		payload := decodeJSONMap(t, w)
		errorPayload := payload["error"].(map[string]any)
		assertMultiGroupRouteErrorModelAndMetadata(t, c, errorPayload)
		require.Equal(t, "api_error", errorPayload["code"])
		require.Equal(t, "multi_group_route_unavailable", errorPayload["reason"])
	})

	t.Run("Gemini", func(t *testing.T) {
		c, w := multiGroupRouteErrorContext(t, "/v1beta/models/gemini:generateContent")
		setOpsRequestContext(c, model, false)
		require.True(t, (&GatewayHandler{}).handleGeminiMultiGroupRouteUnavailable(c, false))
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		payload := decodeJSONMap(t, w)
		errorPayload := payload["error"].(map[string]any)
		assertMultiGroupRouteErrorModelAndMetadata(t, c, errorPayload)
		require.Equal(t, float64(http.StatusServiceUnavailable), errorPayload["code"])
		require.Equal(t, "INTERNAL", errorPayload["status"])
		require.Equal(t, "multi_group_route_unavailable", errorPayload["reason"])
	})
}

func TestMultiGroupRouteUnavailableDoesNotWriteAfterStreamStarted(t *testing.T) {
	c, w := multiGroupRouteErrorContext(t, "/v1/responses")
	setOpsRequestContext(c, "public-model", true)
	h := &OpenAIGatewayHandler{}

	require.False(t, h.handleOpenAIMultiGroupRouteUnavailable(c, true))
	require.Equal(t, 0, w.Body.Len())
}

func TestMultiGroupRouteUnavailableStreamingModelMessage(t *testing.T) {
	for _, tc := range []struct {
		name      string
		path      string
		responses bool
		write     func(*gin.Context, int, string, gin.H)
	}{
		{name: "OpenAI", path: "/v1/chat/completions", write: func(c *gin.Context, status int, message string, metadata gin.H) {
			(&OpenAIGatewayHandler{}).handleStreamingAwareErrorWithMetadata(c, status, "api_error", message, "multi_group_route_unavailable", metadata, true)
		}},
		{name: "Anthropic", path: "/v1/messages", write: func(c *gin.Context, status int, message string, metadata gin.H) {
			(&OpenAIGatewayHandler{}).anthropicStreamingAwareErrorWithMetadata(c, status, "api_error", message, "multi_group_route_unavailable", metadata, true)
		}},
		{name: "Responses", path: "/v1/responses", responses: true, write: func(c *gin.Context, status int, message string, metadata gin.H) {
			(&GatewayHandler{}).handleStreamingAwareErrorWithMetadata(c, status, "api_error", message, "multi_group_route_unavailable", metadata, true)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w := multiGroupRouteErrorContext(t, tc.path)
			setOpsRequestContext(c, "公开\"模型\\\n\t"+strings.Repeat("模", 130), true)
			status, message, metadata, ok := multiGroupRouteUnavailableDetails(c)
			require.True(t, ok)
			tc.write(c, status, message, metadata)
			if tc.responses {
				require.Contains(t, w.Body.String(), "event: response.failed\n")
			} else {
				require.Contains(t, w.Body.String(), "event: error\n")
			}
			var payload map[string]any
			for _, line := range strings.Split(w.Body.String(), "\n") {
				if strings.HasPrefix(line, "data: ") {
					require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &payload))
				}
			}
			require.NotNil(t, payload)
			if tc.responses {
				payload = payload["response"].(map[string]any)
			}
			errorPayload := payload["error"].(map[string]any)
			assertMultiGroupRouteErrorModelAndMetadata(t, c, errorPayload)
		})
	}
}

func TestMultiGroupRouteUnavailableCompactKeepaliveWritesModelResponseFailed(t *testing.T) {
	c, w := multiGroupRouteErrorContext(t, EndpointResponses)
	setOpsRequestContext(c, "公开\"模型\\\n\t"+strings.Repeat("模", 130), true)
	service.MarkOpenAICompactClientStream(c)
	stop := service.StartOpenAICompactSSEKeepalive(c, 5*time.Millisecond)
	defer stop()
	require.Eventually(t, c.Writer.Written, time.Second, time.Millisecond)

	require.True(t, (&OpenAIGatewayHandler{}).handleOpenAIMultiGroupRouteUnavailable(c, false))
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, 1, strings.Count(w.Body.String(), "event: response.failed\n"))
	require.NotContains(t, w.Body.String(), "event: error\n")
	var payload map[string]any
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if strings.HasPrefix(line, "data: ") {
			require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &payload))
		}
	}
	require.NotNil(t, payload)
	response := payload["response"].(map[string]any)
	errorPayload := response["error"].(map[string]any)
	require.NotContains(t, errorPayload, "type")
	require.Equal(t, "server_error", errorPayload["code"])
	assertMultiGroupRouteErrorModelAndMetadata(t, c, errorPayload)
}

func assertMultiGroupRouteErrorModelAndMetadata(t *testing.T, c *gin.Context, errorPayload map[string]any) {
	t.Helper()
	_, message, metadata, ok := multiGroupRouteUnavailableDetails(c)
	require.True(t, ok)
	require.Equal(t, message, errorPayload["message"])
	require.Contains(t, message, `模型 公开\"模型\\\n\t`)
	require.Contains(t, message, "…")
	require.Equal(t, "multi_group_route_unavailable", errorPayload["reason"])
	wantMetadata, err := json.Marshal(metadata)
	require.NoError(t, err)
	gotMetadata, err := json.Marshal(errorPayload["metadata"])
	require.NoError(t, err)
	require.JSONEq(t, string(wantMetadata), string(gotMetadata))
}

func multiGroupRouteErrorContext(t *testing.T, path string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	first := &service.Group{ID: 5, Name: "分组名称", Status: service.StatusActive}
	second := &service.Group{ID: 3, Name: "按量计费", Status: service.StatusActive}
	state := service.NewAPIKeyGroupRouteState([]*service.Group{first, second})
	state.RecordFailure(0, service.GroupFailurePhaseHandler, service.GroupFailureCodeNoAvailableAccounts, "internal selector error", service.ErrNoAvailableAccounts)
	state.RecordFailure(1, service.GroupFailurePhaseSelector, service.GroupFailureCodeInsufficientBalance, "internal balance error", service.ErrInsufficientBalance)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	c.Set(string(middleware2.ContextKeyBillingGroupRouteState), state)
	return c, w
}

func decodeJSONMap(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	return payload
}
