package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const (
	errorReasonNoAvailableAccounts     = "no_available_accounts"
	errorReasonFailoverExhausted       = "failover_exhausted"
	errorReasonRequestCanceled         = "request_canceled"
	errorReasonRequestTimeout          = "request_timeout"
	errorReasonKiroAccountQueueFull    = "kiro_account_queue_full"
	errorReasonKiroAccountQueueTimeout = "kiro_account_queue_timeout"
	openAIStatusClientClosedRequest    = 499
)

func kiroAccountQueueErrorReason(err error) string {
	switch {
	case errors.Is(err, service.ErrKiroAccountQueueTooLong):
		return errorReasonKiroAccountQueueFull
	case errors.Is(err, service.ErrKiroAccountQueueTimeout):
		return errorReasonKiroAccountQueueTimeout
	default:
		return ""
	}
}

func structuredErrorPayload(errType, message, reason string, metadata gin.H) gin.H {
	payload := gin.H{
		"type":    errType,
		"message": message,
	}
	if reason = strings.TrimSpace(reason); reason != "" {
		payload["reason"] = reason
	}
	if len(metadata) > 0 {
		payload["metadata"] = metadata
	}
	return payload
}

func buildNoAvailableAccountsStructuredError(groupID *int64, group *service.Group, requestedModel string, decision service.OpenAIAccountScheduleDecision, err error, excludedAccountCount int, hideGroup ...bool) (string, string, gin.H) {
	if len(hideGroup) > 0 && hideGroup[0] {
		message := "当前分组无可用账号"
		if decision.FailureReason == "channel_model_restricted" || decision.FailureReason == "model_unsupported" || service.ChannelModelRestrictionClientMessage(err) != "" {
			message = fmt.Sprintf("当前分组不支持 %s 模型", strings.TrimSpace(requestedModel))
		}
		return message, errorReasonNoAvailableAccounts, nil
	}
	id, hasID := resolveStructuredErrorGroupID(groupID, group)
	groupName := ""
	if group != nil {
		groupName = strings.TrimSpace(group.Name)
	}

	display := groupName
	if display == "" && hasID {
		display = strconv.FormatInt(id, 10)
	}
	if display == "" {
		display = "默认"
	}

	failureReason := strings.TrimSpace(decision.FailureReason)
	if failureReason == "" && err != nil && errors.Is(err, service.ErrNoAvailableAccounts) {
		failureReason = errorReasonNoAvailableAccounts
	}
	if failureReason == "" {
		failureReason = errorReasonNoAvailableAccounts
	}

	metadata := gin.H{
		"requested_model":        strings.TrimSpace(requestedModel),
		"failure_reason":         failureReason,
		"candidate_count":        decision.CandidateCount,
		"excluded_account_count": excludedAccountCount,
	}
	if hasID {
		metadata["group_id"] = id
	}
	if groupName != "" {
		metadata["group_name"] = groupName
	}

	if failureReason == "channel_model_restricted" {
		if detail := strings.TrimSpace(decision.FailureDetail); detail != "" {
			return detail, errorReasonNoAvailableAccounts, metadata
		}
		if msg := service.ChannelModelRestrictionClientMessage(err); msg != "" {
			return msg, errorReasonNoAvailableAccounts, metadata
		}
	}

	if failureReason == "model_unsupported" {
		model := strings.TrimSpace(requestedModel)
		if model != "" {
			return fmt.Sprintf("模型 %s 当前没有可用账号凭证，请检查分组账号或模型映射配置。", model), errorReasonNoAvailableAccounts, metadata
		}
	}

	return fmt.Sprintf("分组 %s 无可用账号", display), errorReasonNoAvailableAccounts, metadata
}

func resolveStructuredErrorGroupID(groupID *int64, group *service.Group) (int64, bool) {
	if groupID != nil && *groupID > 0 {
		return *groupID, true
	}
	if group != nil && group.ID > 0 {
		return group.ID, true
	}
	return 0, false
}

func buildOpenAIAccountSelectAbortStructuredError(groupID *int64, group *service.Group, requestedModel string, decision service.OpenAIAccountScheduleDecision, err error, excludedAccountCount int) (int, string, string, gin.H) {
	status := openAIStatusClientClosedRequest
	message := "请求已取消"
	reason := errorReasonRequestCanceled
	if errors.Is(err, context.DeadlineExceeded) {
		status = http.StatusGatewayTimeout
		message = "请求超时"
		reason = errorReasonRequestTimeout
	}

	failureReason := strings.TrimSpace(decision.FailureReason)
	if failureReason == "" {
		failureReason = reason
	}
	failureDetail := strings.TrimSpace(decision.FailureDetail)
	if failureDetail == "" && err != nil {
		failureDetail = strings.TrimSpace(err.Error())
	}

	metadata := gin.H{
		"requested_model":        strings.TrimSpace(requestedModel),
		"failure_reason":         failureReason,
		"candidate_count":        decision.CandidateCount,
		"excluded_account_count": excludedAccountCount,
	}
	if failureDetail != "" {
		metadata["failure_detail"] = failureDetail
	}
	if id, ok := resolveStructuredErrorGroupID(groupID, group); ok {
		metadata["group_id"] = id
	}
	if group != nil {
		if groupName := strings.TrimSpace(group.Name); groupName != "" {
			metadata["group_name"] = groupName
		}
	}
	return status, message, reason, metadata
}

func buildFailoverExhaustedMetadata(failoverErr *service.UpstreamFailoverError) gin.H {
	metadata := gin.H{}
	if failoverErr == nil {
		return metadata
	}
	if failoverErr.StatusCode > 0 {
		metadata["upstream_status_code"] = failoverErr.StatusCode
	}
	if requestID := strings.TrimSpace(failoverErr.UpstreamRequestID); requestID != "" {
		metadata["upstream_request_id"] = requestID
	}
	if endpoint := strings.TrimSpace(failoverErr.UpstreamEndpoint); endpoint != "" {
		metadata["upstream_endpoint"] = endpoint
	}
	if phase := strings.TrimSpace(failoverErr.Phase); phase != "" {
		metadata["phase"] = phase
	}
	if failoverErr.RetryableOnSameAccount {
		metadata["retryable_on_same_account"] = true
	}
	if failoverErr.ExcelRetryExhausted {
		metadata["retryable"] = true
	}
	return metadata
}

func withFailoverRetryableHint(outer gin.H, metadata gin.H) gin.H {
	if retryable, _ := metadata["retryable"].(bool); retryable {
		outer["retryable"] = true
	}
	return outer
}

func marshalStructuredSSEPayload(outer gin.H) string {
	b, err := json.Marshal(outer)
	if err != nil {
		return `{"error":{"type":"api_error","message":"Internal server error"}}`
	}
	return string(b)
}

func (h *GatewayHandler) handleNoAvailableAccounts(c *gin.Context, status int, groupID *int64, group *service.Group, requestedModel string, decision service.OpenAIAccountScheduleDecision, err error, excludedAccountCount int, streamStarted bool) {
	if h.handleMultiGroupRouteUnavailable(c, streamStarted) {
		return
	}
	message, reason, metadata := buildNoAvailableAccountsStructuredError(groupID, group, requestedModel, decision, err, excludedAccountCount)
	h.handleStreamingAwareErrorWithMetadata(c, status, "api_error", message, reason, metadata, streamStarted)
}

func (h *OpenAIGatewayHandler) redactOpenAIGroupError(c *gin.Context, message string, metadata gin.H, model string) (string, gin.H) {
	if !h.gatewayService.HideGroupNameInErrors(c.Request.Context()) && !h.settingService.OpenAIHideGroupNameInErrors(c.Request.Context()) {
		return message, metadata
	}
	delete(metadata, "group_name")
	delete(metadata, "group_id")
	delete(metadata, "failure_detail")
	if strings.Contains(message, "不支持") {
		return fmt.Sprintf("当前分组不支持 %s 模型", strings.TrimSpace(model)), metadata
	}
	return "当前分组无可用账号", metadata
}

func (h *OpenAIGatewayHandler) handleOpenAINoAvailableAccounts(c *gin.Context, status int, groupID *int64, group *service.Group, requestedModel string, decision service.OpenAIAccountScheduleDecision, err error, excludedAccountCount int, streamStarted bool) {
	if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
		return
	}
	if h.handleOpenAIAccountSelectRequestAbort(c, groupID, group, requestedModel, decision, err, excludedAccountCount, streamStarted) {
		return
	}
	hideGroup := (group == nil || group.Platform == service.PlatformOpenAI) && (h.gatewayService.HideGroupNameInErrors(c.Request.Context()) || h.settingService.OpenAIHideGroupNameInErrors(c.Request.Context()))
	message, reason, metadata := buildNoAvailableAccountsStructuredError(groupID, group, requestedModel, decision, err, excludedAccountCount, hideGroup)
	h.handleStreamingAwareErrorWithMetadata(c, status, "api_error", message, reason, metadata, streamStarted)
}

func isOpenAIAccountSelectRequestAbort(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func openAIAccountSelectErrorForLog(group *service.Group, err error) error {
	platform := service.PlatformOpenAI
	if group != nil && strings.TrimSpace(group.Platform) != "" {
		platform = group.Platform
	}
	return openAICompatibleSelectionErrorForLog(err, platform)
}

func (h *OpenAIGatewayHandler) handleOpenAIAccountSelectFailureAbort(c *gin.Context, reqLog *zap.Logger, logMessage string, groupID *int64, group *service.Group, requestedModel string, decision service.OpenAIAccountScheduleDecision, err error, excludedAccountCount int, streamStarted bool) bool {
	logOpenAIAccountSelectFailure(c, reqLog, logMessage, decision, openAIAccountSelectErrorForLog(group, err), excludedAccountCount)
	return h.handleOpenAIAccountSelectRequestAbort(c, groupID, group, requestedModel, decision, err, excludedAccountCount, streamStarted)
}

func (h *OpenAIGatewayHandler) handleAnthropicAccountSelectFailureAbort(c *gin.Context, reqLog *zap.Logger, logMessage string, groupID *int64, group *service.Group, requestedModel string, decision service.OpenAIAccountScheduleDecision, err error, excludedAccountCount int, streamStarted bool) bool {
	logOpenAIAccountSelectFailure(c, reqLog, logMessage, decision, openAIAccountSelectErrorForLog(group, err), excludedAccountCount)
	return h.handleAnthropicAccountSelectRequestAbort(c, groupID, group, requestedModel, decision, err, excludedAccountCount, streamStarted)
}

func (h *OpenAIGatewayHandler) handleOpenAIAccountSelectRequestAbort(c *gin.Context, groupID *int64, group *service.Group, requestedModel string, decision service.OpenAIAccountScheduleDecision, err error, excludedAccountCount int, streamStarted bool) bool {
	if isOpenAIAccountSelectRequestAbort(err) {
		status, message, reason, metadata := buildOpenAIAccountSelectAbortStructuredError(groupID, group, requestedModel, decision, err, excludedAccountCount)
		if (group == nil || group.Platform == service.PlatformOpenAI) && (h.gatewayService.HideGroupNameInErrors(c.Request.Context()) || h.settingService.OpenAIHideGroupNameInErrors(c.Request.Context())) {
			metadata = nil
		}
		h.handleStreamingAwareErrorWithMetadata(c, status, "api_error", message, reason, metadata, streamStarted)
		return true
	}
	return h.handleOpenAIKiroQueueLimitError(c, err, streamStarted)
}

func (h *OpenAIGatewayHandler) handleOpenAIKiroQueueLimitError(c *gin.Context, err error, streamStarted bool) bool {
	if !service.IsKiroAccountQueueLimitError(err) {
		return false
	}
	h.handleStreamingAwareErrorWithMetadata(c, http.StatusTooManyRequests, "rate_limit_error", service.KiroAccountQueueTooLongClientMessage, kiroAccountQueueErrorReason(err), nil, streamStarted)
	return true
}

func (h *OpenAIGatewayHandler) handleAnthropicKiroQueueLimitError(c *gin.Context, err error, streamStarted bool) bool {
	if !service.IsKiroAccountQueueLimitError(err) {
		return false
	}
	h.anthropicStreamingAwareErrorWithMetadata(c, http.StatusTooManyRequests, "rate_limit_error", service.KiroAccountQueueTooLongClientMessage, kiroAccountQueueErrorReason(err), nil, streamStarted)
	return true
}

func (h *OpenAIGatewayHandler) anthropicErrorResponseWithMetadata(c *gin.Context, status int, errType, message, reason string, metadata gin.H) {
	c.JSON(status, withFailoverRetryableHint(gin.H{
		"type":  "error",
		"error": structuredErrorPayload(errType, message, reason, metadata),
	}, metadata))
}

func (h *OpenAIGatewayHandler) anthropicStreamingAwareErrorWithMetadata(c *gin.Context, status int, errType, message, reason string, metadata gin.H, streamStarted bool) {
	if streamStarted {
		flusher, ok := c.Writer.(http.Flusher)
		if ok {
			errPayload := marshalStructuredSSEPayload(withFailoverRetryableHint(gin.H{
				"type":  "error",
				"error": structuredErrorPayload(errType, message, reason, metadata),
			}, metadata))
			fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", errPayload) //nolint:errcheck
			flusher.Flush()
		}
		return
	}
	h.anthropicErrorResponseWithMetadata(c, status, errType, message, reason, metadata)
}

func (h *OpenAIGatewayHandler) handleAnthropicAccountSelectRequestAbort(c *gin.Context, groupID *int64, group *service.Group, requestedModel string, decision service.OpenAIAccountScheduleDecision, err error, excludedAccountCount int, streamStarted bool) bool {
	if isOpenAIAccountSelectRequestAbort(err) {
		status, message, reason, metadata := buildOpenAIAccountSelectAbortStructuredError(groupID, group, requestedModel, decision, err, excludedAccountCount)
		h.anthropicStreamingAwareErrorWithMetadata(c, status, "api_error", message, reason, metadata, streamStarted)
		return true
	}
	return h.handleAnthropicKiroQueueLimitError(c, err, streamStarted)
}

func (h *OpenAIGatewayHandler) handleAnthropicNoAvailableAccounts(c *gin.Context, status int, groupID *int64, group *service.Group, requestedModel string, decision service.OpenAIAccountScheduleDecision, err error, excludedAccountCount int, streamStarted bool) {
	if h.handleAnthropicMultiGroupRouteUnavailable(c, streamStarted) {
		return
	}
	if h.handleAnthropicAccountSelectRequestAbort(c, groupID, group, requestedModel, decision, err, excludedAccountCount, streamStarted) {
		return
	}
	message, reason, metadata := buildNoAvailableAccountsStructuredError(groupID, group, requestedModel, decision, err, excludedAccountCount)
	h.anthropicStreamingAwareErrorWithMetadata(c, status, "api_error", message, reason, metadata, streamStarted)
}
