//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type admissionRejectCache struct {
	fakeConcurrencyCache
	queue bool
}

func (s *admissionRejectCache) AcquireUserSlot(context.Context, int64, int, string) (bool, error) {
	if s.queue {
		return false, nil
	}
	return false, &ConcurrencyError{SlotType: "user"}
}
func (s *admissionRejectCache) IncrementWaitCount(context.Context, int64, int) (bool, error) {
	return false, nil
}

func TestGatewayAdmissionCode_MessagesEntrypoint(t *testing.T) {
	for _, queue := range []bool{false, true} {
		code := gatewayConcurrencyLimitCode
		if queue {
			code = gatewayQueueFullCode
		}
		t.Run(code, func(t *testing.T) {
			group := &service.Group{ID: 1, Hydrated: true, Platform: service.PlatformAnthropic, Status: service.StatusActive}
			h, cleanup := newTestGatewayHandler(t, group, nil)
			defer cleanup()
			h.concurrencyHelper = NewConcurrencyHelper(service.NewConcurrencyService(&admissionRejectCache{queue: queue}), SSEPingFormatClaude, 0)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-5","max_tokens":32,"messages":[{"role":"user","content":"hello"}]}`))
			key := &service.APIKey{ID: 1, UserID: 2, GroupID: &group.ID, Group: group, User: &service.User{ID: 2, Concurrency: 1, Balance: 100}}
			c.Set(string(middleware.ContextKeyAPIKey), key)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 2, Concurrency: 1})
			h.Messages(c)
			require.Equal(t, 429, rec.Code, rec.Body.String())
			var payload struct {
				Error map[string]any `json:"error"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
			require.Equal(t, code, payload.Error["code"])
			require.NotEmpty(t, payload.Error["reason"])
		})
	}
}

func TestGatewayAdmissionCode_MetadataPreserved(t *testing.T) {
	for _, openai := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			metadata := gin.H{"scope": "user"}
			if openai {
				(&OpenAIGatewayHandler{}).handleStreamingAwareErrorDetails(c, 429, "rate_limit_error", gatewayQueueFullCode, "busy", "user_wait_queue_full", metadata, stream, false)
			} else {
				(&GatewayHandler{}).handleStreamingAwareErrorDetails(c, 429, "rate_limit_error", gatewayQueueFullCode, "busy", "user_wait_queue_full", metadata, stream)
			}
			require.Contains(t, rec.Body.String(), `"code":"gateway_queue_full"`)
			require.Contains(t, rec.Body.String(), `"reason":"user_wait_queue_full"`)
			require.Contains(t, rec.Body.String(), `"metadata":{"scope":"user"}`)
		}
	}
}

func TestGatewayAdmissionCode_ResponsesSSE(t *testing.T) {
	for _, openai := range []bool{false, true} {
		for _, queue := range []bool{false, true} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			var err error = &ConcurrencyError{SlotType: "user"}
			code := gatewayConcurrencyLimitCode
			if queue {
				err = &WaitQueueFullError{Scope: "user"}
				code = gatewayQueueFullCode
			}
			if openai {
				(&OpenAIGatewayHandler{}).handleConcurrencyError(c, err, "user", true)
			} else {
				(&GatewayHandler{}).handleConcurrencyError(c, err, "user", true)
			}
			require.Contains(t, rec.Body.String(), `"code":"`+code+`"`)
			require.Contains(t, rec.Body.String(), `"reason":`)
			require.Contains(t, rec.Body.String(), "event: response.failed")
		}
	}
}
