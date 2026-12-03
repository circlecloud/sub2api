package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Freeze the funding protocol before concurrency admission or credential lookup.
// Scheduler results outside that protocol are released and excluded without
// sending an upstream request or consuming the account-switch retry budget.
func admitOpenAISiwcCandidate(c *gin.Context, selection *service.AccountSelectionResult, mode service.OpenAISiwcRequestMode, body []byte, excluded map[int64]struct{}) bool {
	if selection == nil || selection.Account == nil {
		return false
	}
	account := selection.Account
	if !service.OpenAISiwcFailoverAllowed(c, account) {
		releaseAcquiredAccountSelection(selection)
		excluded[account.ID] = struct{}{}
		return false
	}
	if account.IsOpenAISiwc() {
		service.MarkOpenAISiwcRequest(c, mode, body)
	}
	return true
}

func revalidateOpenAISiwcWSKey(ctx context.Context, lookup openAIWSTurnAPIKeyLookup, conn *service.APIKey) (*service.APIKey, error) {
	reject := func(code, message string) (*service.APIKey, error) {
		return nil, &service.OpenAISiwcProtocolError{StatusCode: http.StatusForbidden, Type: "authentication_error", Code: code, Message: message}
	}
	if lookup == nil || conn == nil || conn.Key == "" {
		return reject("key_admission_unavailable", "API key admission is unavailable")
	}
	latest, err := lookup.GetByKey(ctx, conn.Key)
	if err != nil || latest == nil || latest.ID != conn.ID || latest.UserID != conn.UserID {
		return reject("api_key_invalid", "API key is no longer available")
	}
	if !latest.IsActive() || latest.IsExpired() || latest.IsQuotaExhausted() {
		return reject("api_key_rejected", "API key is disabled, expired or exhausted")
	}
	if latest.User == nil || !latest.User.IsActive() {
		return reject("user_inactive", "User account is not active")
	}
	turnKey := *latest
	if conn.GroupID != nil {
		var group *service.Group
		if latest.GroupID != nil && *latest.GroupID == *conn.GroupID {
			group = latest.Group
		}
		if group == nil && latest.GroupRoute != nil {
			for _, candidate := range latest.GroupRoute.Groups {
				if candidate != nil && candidate.ID == *conn.GroupID {
					group = candidate
					break
				}
			}
		}
		if group == nil || !group.IsActive() || conn.Group == nil || group.Platform != conn.Group.Platform || group.SubscriptionType != conn.Group.SubscriptionType {
			return reject("group_unavailable", "The connection's billing group is no longer available")
		}
		if !group.IsSubscriptionType() && !latest.User.CanBindGroup(group.ID, group.IsExclusive) {
			return reject("group_access_denied", "The connection's billing group is no longer available")
		}
		turnKey.GroupID, turnKey.Group = conn.GroupID, group
	}
	turnKey.BillingSubscriptionCandidates = conn.BillingSubscriptionCandidates
	return &turnKey, nil
}

func terminateOpenAISiwcWSLeaseLoss(ctx context.Context, c *gin.Context, conn *coderws.Conn, cause error) bool {
	code, message := "", ""
	switch {
	case errors.Is(cause, service.ErrKeyAdmissionUnavailable):
		code = "key_admission_unavailable"
		_, _, _, message = concurrencyErrorResponse(cause, "key")
	case errors.Is(cause, service.ErrOpenAIWSIngressLeaseLost):
		code, message = "websocket_ingress_lease_lost", "WebSocket ingress capacity lease lost; please reconnect"
	default:
		return false
	}
	service.MarkOpsStreamErrorValue(c, service.OpsStreamError{ErrType: "service_unavailable", Code: code, Message: message, IntendedStatus: http.StatusServiceUnavailable, RequestScoped: true})
	_ = writeOpenAIWSJSONEvent(ctx, conn, gin.H{"type": "response.failed", "response": gin.H{"status": "failed", "error": gin.H{"type": "service_unavailable", "code": code, "message": message}}})
	closeOpenAIClientWS(conn, coderws.StatusTryAgainLater, message)
	return true
}

func openAISiwcFailureMayRetry(c *gin.Context, err error) bool {
	if !service.OpenAISiwcRequestSelected(c) {
		return true
	}
	var protocol *service.OpenAISiwcProtocolError
	return errors.As(err, &protocol) && protocol.StatusCode == http.StatusServiceUnavailable && protocol.Retryable && !strings.HasPrefix(protocol.Code, "OPENAI_SIWC_")
}

// Preserve the public SIWC error contract after the bounded same-protocol
// retry budget is exhausted. Ordinary providers keep their gateway mappings.
func (h *OpenAIGatewayHandler) handleOpenAISiwcFailoverExhausted(c *gin.Context, failure *service.UpstreamFailoverError, messages bool) bool {
	if c == nil || !service.OpenAISiwcRequestSelected(c) || failure == nil {
		return false
	}
	var protocol *service.OpenAISiwcProtocolError
	if !errors.As(failure, &protocol) || protocol == nil {
		return false
	}
	if generationClientCanceled(c) {
		return true
	}
	status := protocol.StatusCode
	if status < 400 || status > 599 {
		status = failure.StatusCode
	}
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	message := service.SanitizeUpstreamErrorMessage(protocol.Message)
	service.SetOpsUpstreamError(c, status, message, "")
	requestID := protocol.RequestID
	if requestID == "" {
		requestID = failure.ResponseHeaders.Get("x-request-id")
	}
	errorObject := gin.H{"type": protocol.Type, "code": protocol.Code, "param": protocol.Param, "message": message}
	if requestID != "" {
		errorObject["request_id"] = requestID
	}
	// Requested stream mode does not commit HTTP headers. Keep the real status
	// while they remain mutable; use a terminal event after actual output.
	service.StopOpenAICompactSSEKeepaliveCommitted(c)
	if !c.Writer.Written() {
		applyRateLimitRetryAfter(c, failure, h.cfg)
		if requestID != "" {
			c.Header("x-request-id", requestID)
		}
		body := gin.H{"error": errorObject}
		if messages {
			body["type"] = "error"
		}
		c.Header("Content-Type", "application/json; charset=utf-8")
		c.JSON(status, body)
		return true
	}
	service.MarkOpsStreamFailure(c, protocol.Type, protocol.Code, message, status)
	body := gin.H{"error": errorObject}
	eventPrefix := "data: "
	if messages {
		body["type"] = "error"
		eventPrefix = "event: error\ndata: "
	} else if inboundIsResponses(c) {
		body = gin.H{"type": "response.failed", "response": gin.H{"status": "failed", "error": errorObject}}
		eventPrefix = "event: response.failed\ndata: "
	}
	payload, _ := json.Marshal(body)
	if _, err := io.WriteString(c.Writer, eventPrefix+string(payload)+"\n\n"); err != nil {
		_ = c.Error(err)
	} else {
		c.Writer.Flush()
	}
	return true
}

// HTTP ingress recognizes a few Codex bootstrap items before account selection.
// SIWC receives the client's full original input; public protocol validation then
// rejects unsupported items instead of silently changing their meaning.
func restoreOpenAISiwcInput(body, original []byte) []byte {
	input := gjson.GetBytes(original, "input")
	if !input.Exists() {
		return body
	}
	if restored, err := sjson.SetRawBytes(body, "input", []byte(input.Raw)); err == nil {
		return restored
	}
	return body
}
