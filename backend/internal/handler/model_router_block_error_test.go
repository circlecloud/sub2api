package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestModelRouterBlockedFailureLog(t *testing.T) {
	for _, mode := range []string{"http", "stream", "websocket"} {
		t.Run(mode, func(t *testing.T) {
			requestType := service.RequestTypeSync
			if mode == "stream" {
				requestType = service.RequestTypeStream
			} else if mode == "websocket" {
				requestType = service.RequestTypeWSV2
			}
			setupOpsErrorLogTestQueue(t, 4)
			repo := &ingressRejectOpsRepo{}
			ops := service.NewOpsService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			router := gin.New()
			router.Use(OpsErrorLoggerMiddleware(ops))
			router.POST("/v1/responses", func(c *gin.Context) {
				c.Set(opsAccountIDKey, int64(42))
				c.Set(opsStreamKey, mode != "http")
				setOpsEndpointContext(c, "", int16(requestType))
				blocked := &service.ModelRouterBlockedError{RequestModel: "request-model", ResponseModel: "response-model", RequestID: "upstream-id", ResponseID: "response-id"}
				if mode == "stream" {
					c.Header("Content-Type", "text/event-stream")
					_, _ = c.Writer.WriteString("data: {\"secret_response\":true}\n\n")
					c.Writer.Flush()
				}
				if mode == "websocket" {
					service.RecordOpenAIModelRouterBlocked(c, blocked, mode)
					service.RecordOpenAIModelRouterBlocked(c, blocked, mode)
				} else {
					require.True(t, writeModelRouterBlockedError(c, blocked))
					require.True(t, writeModelRouterBlockedError(c, blocked))
				}
			})
			router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"secret_request":true}`)))
			require.Equal(t, int64(1), OpsErrorLogQueueLength())
			job := <-opsErrorLogQueue
			require.Empty(t, opsErrorLogQueue)
			flushOpsErrorLogBatch([]opsErrorLogJob{job})
			require.Equal(t, 1, repo.insertCalls)
			require.Len(t, repo.entries, 1)
			entry := repo.entries[0]
			require.Equal(t, "invalid_response", entry.ErrorType)
			require.Equal(t, "model_router", service.MapUserErrorCategory(entry.ErrorPhase, entry.ErrorType))
			require.Equal(t, http.StatusBadGateway, entry.StatusCode)
			require.Equal(t, "P1", entry.Severity)
			require.NotNil(t, entry.RequestType)
			require.Equal(t, int16(requestType), *entry.RequestType)
			require.Equal(t, "request-model", entry.RequestedModel)
			require.Equal(t, "response-model", entry.UpstreamModel)
			require.Equal(t, int64(42), *entry.AccountID)
			require.Contains(t, entry.ErrorBody, `"code":"model_router"`)
			require.Contains(t, entry.ErrorBody, `"response_id":"response-id"`)
			require.NotContains(t, entry.ErrorBody, "secret")
		})
	}
}

func TestModelRouterBlockedImageJSONKeepalive(t *testing.T) {
	for _, path := range []string{"/v1/images/generations", "/v1/images/edits"} {
		t.Run(path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, path, nil)
			stop := service.StartOpenAIImagesJSONKeepalive(c, time.Millisecond)
			defer stop()
			require.Eventually(t, c.Writer.Written, time.Second, time.Millisecond)
			err := &service.ModelRouterBlockedError{RequestModel: "gpt-6-astra", ResponseModel: "gpt-5.6-luna"}
			require.True(t, writeModelRouterBlockedError(c, err))
			require.Equal(t, http.StatusOK, recorder.Code)
			require.Equal(t, "application/json; charset=utf-8", recorder.Header().Get("Content-Type"))
			var payload struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
			require.Equal(t, "model_router", payload.Error.Code)
			require.NotContains(t, recorder.Body.String(), "data:")
			before := recorder.Body.String()
			require.True(t, writeModelRouterBlockedError(c, err))
			require.Equal(t, before, recorder.Body.String())
		})
	}
}

func TestModelRouterBlockedProtocolErrors(t *testing.T) {
	for _, path := range []string{"/v1/responses", "/v1/responses/compact", "/v1/chat/completions", "/v1/messages", "/v1/embeddings", "/v1/images/generations"} {
		for _, committed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%v", path, committed), func(t *testing.T) {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest("POST", path, nil)
				if committed {
					c.Header("Content-Type", "text/event-stream")
					_, _ = c.Writer.WriteString(": ping\n\n")
					c.Writer.Flush()
				}
				err := fmt.Errorf("forward: %w", &service.ModelRouterBlockedError{RequestModel: "gpt-6-astra", ResponseModel: "gpt-5.6-luna"})
				require.True(t, writeModelRouterBlockedError(c, err))
				first := recorder.Body.String()
				require.True(t, writeModelRouterBlockedError(c, err))
				require.Equal(t, first, recorder.Body.String())
				require.Equal(t, 1, strings.Count(first, `"code":"model_router"`))
				require.Contains(t, first, `"type":"invalid_response"`)
				require.NotContains(t, first, "response.completed")
				require.NotContains(t, first, "[DONE]")
				if committed {
					require.Equal(t, http.StatusOK, recorder.Code)
					if strings.Contains(path, "/responses") {
						require.Contains(t, first, "event: response.failed")
					}
				} else {
					require.Equal(t, http.StatusBadGateway, recorder.Code)
					var payload map[string]any
					require.NoError(t, json.Unmarshal([]byte(first), &payload))
				}
			})
		}
	}
}
