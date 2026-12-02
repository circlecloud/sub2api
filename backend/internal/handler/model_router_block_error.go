package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// buildModelRouterBlockedOpsEntry records a failure independently of usage billing.
// Only explicit safe metadata is persisted; captured request/response bodies are excluded.
func buildModelRouterBlockedOpsEntry(c *gin.Context, blocked *service.ModelRouterBlockedError) *service.OpsInsertErrorLogInput {
	requestID, _ := c.Request.Context().Value(ctxkey.RequestID).(string)
	clientRequestID, _ := c.Request.Context().Value(ctxkey.ClientRequestID).(string)
	body, _ := json.Marshal(gin.H{
		"error":         gin.H{"type": service.ModelRouterBlockedErrorType, "code": service.ModelRouterBlockedErrorCode, "message": blocked.Error()},
		"request_model": blocked.RequestModel, "response_model": blocked.ResponseModel,
		"upstream_request_id": blocked.RequestID, "response_id": blocked.ResponseID,
	})
	entry := &service.OpsInsertErrorLogInput{
		RequestID: requestID, ClientRequestID: clientRequestID,
		Platform: service.PlatformOpenAI, Model: blocked.RequestModel,
		RequestedModel: blocked.RequestModel, UpstreamModel: blocked.ResponseModel,
		RequestPath: c.Request.URL.Path, Stream: c.GetBool(opsStreamKey),
		InboundEndpoint: GetInboundEndpoint(c), UpstreamEndpoint: GetUpstreamEndpoint(c, service.PlatformOpenAI),
		ErrorPhase: "upstream", ErrorType: service.ModelRouterBlockedErrorType,
		Severity: classifyOpsSeverity(service.ModelRouterBlockedErrorType, http.StatusBadGateway), StatusCode: http.StatusBadGateway,
		ErrorMessage: blocked.Error(), ErrorBody: string(body),
		ErrorSource: "upstream_http", ErrorOwner: "provider", CreatedAt: time.Now(),
	}
	if entry.RequestID == "" {
		entry.RequestID = blocked.RequestID
	}
	if id := c.GetInt64(opsAccountIDKey); id > 0 {
		entry.AccountID = &id
	}
	if apiKey := getOpsAPIKey(c); apiKey != nil {
		entry.APIKeyID = &apiKey.ID
		entry.APIKeyPrefix = keyPrefix(apiKey.Key, 8)
		entry.GroupID = apiKey.GroupID
		if apiKey.User != nil {
			entry.UserID = &apiKey.User.ID
		}
	}
	entry.RequestType = opsRequestTypeFromContext(c)
	if entry.RequestType == nil {
		requestType := int16(service.RequestTypeFromLegacy(entry.Stream, false))
		entry.RequestType = &requestType
	}
	applyOpsLatencyFieldsFromContext(c, entry)
	return entry
}

// Called before retry classification, health reporting and normal stream endings.
func writeModelRouterBlockedError(c *gin.Context, err error) bool {
	var blocked *service.ModelRouterBlockedError
	if !errors.As(err, &blocked) {
		return false
	}
	if _, written := c.Get("model_router_error_written"); written {
		return true
	}
	c.Set("model_router_error_written", true)
	service.StopOpenAICompactSSEKeepaliveCommitted(c)
	jsonCommitted := service.StopOpenAIImagesJSONKeepaliveCommitted(c)
	committed := c.Writer.Written()
	service.RecordOpenAIModelRouterBlocked(c, err, "http:"+c.Request.URL.Path)
	_ = c.Error(err)
	fields := gin.H{"type": service.ModelRouterBlockedErrorType, "code": service.ModelRouterBlockedErrorCode, "message": blocked.Error()}
	messages := strings.Contains(c.Request.URL.Path, "/messages")
	payload := gin.H{"error": fields}
	if messages {
		payload["type"] = "error"
	}
	if !committed {
		c.Header("Content-Type", "application/json")
		c.JSON(http.StatusBadGateway, payload)
		return true
	}
	if jsonCommitted {
		c.JSON(http.StatusOK, payload)
		c.Writer.Flush()
		return true
	}
	if inboundIsResponses(c) {
		writeResponsesFailedSSEWithCode(c, service.ModelRouterBlockedErrorType, service.ModelRouterBlockedErrorCode, blocked.Error())
		return true
	}
	data, _ := json.Marshal(payload)
	if messages || strings.Contains(c.Request.URL.Path, "/images") {
		_, _ = fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", data)
	} else {
		_, _ = fmt.Fprintf(c.Writer, "data: %s\n\n", data)
	}
	c.Writer.Flush()
	return true
}
