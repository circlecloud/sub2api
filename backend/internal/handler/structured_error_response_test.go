package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestExcelRetryExhaustionFailoverPublicOutputs(t *testing.T) {
	for _, path := range []string{"/v1/responses", "/v1/chat/completions", "/v1/messages"} {
		for _, streaming := range []bool{false, true} {
			for _, exhausted := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/stream=%t/exhausted=%t", path, streaming, exhausted), func(t *testing.T) {
					w := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(w)
					c.Request = httptest.NewRequest(http.MethodPost, path, nil)
					err := &service.UpstreamFailoverError{StatusCode: http.StatusServiceUnavailable, ExcelRetryExhausted: exhausted}
					h := &OpenAIGatewayHandler{}
					if path == "/v1/messages" {
						h.handleAnthropicFailoverExhausted(c, err, streaming)
					} else {
						h.handleFailoverExhausted(c, err, streaming)
					}
					body := w.Body.String()
					if streaming {
						for _, line := range strings.Split(body, "\n") {
							if strings.HasPrefix(line, "data: ") {
								body = strings.TrimPrefix(line, "data: ")
								break
							}
						}
					} else {
						require.Equal(t, http.StatusBadGateway, w.Code)
					}
					var payload map[string]any
					require.NoError(t, json.Unmarshal([]byte(body), &payload))
					if exhausted {
						require.Equal(t, true, payload["retryable"])
					} else {
						require.NotContains(t, payload, "retryable")
					}
					require.False(t, err.RetryableOnSameAccount)
				})
			}
		}
	}
}

func TestStructuredNoAvailableAccountsGroupRedaction(t *testing.T) {
	for _, reason := range []string{"no_available_accounts", "channel_model_restricted", "model_unsupported"} {
		t.Run(reason, func(t *testing.T) {
			group := &service.Group{ID: 123, Name: "private-group", Platform: service.PlatformOpenAI}
			decision := service.OpenAIAccountScheduleDecision{FailureReason: reason, FailureDetail: "分组 private-group 不支持 gpt-test 模型"}
			message, _, metadata := buildNoAvailableAccountsStructuredError(nil, group, "gpt-test", decision, service.ErrNoAvailableAccounts, 0, true)
			want := "当前分组无可用账号"
			if reason != "no_available_accounts" { want = "当前分组不支持 gpt-test 模型" }
			require.Equal(t, want, message)
			require.Empty(t, metadata)
			require.Contains(t, decision.FailureDetail, "private-group")
			require.Equal(t, "private-group", group.Name)
			_, _, original := buildNoAvailableAccountsStructuredError(nil, group, "gpt-test", decision, service.ErrNoAvailableAccounts, 0, false)
			require.Equal(t, "private-group", original["group_name"])
		})
	}
}

func TestStructuredNoAvailableAccountsPayload_UsesGroupMessageAndMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	groupID := int64(123)
	err := service.ErrNoAvailableAccounts
	decision := service.OpenAIAccountScheduleDecision{
		CandidateCount: 0,
		FailureReason:  "filtered_by_model",
		FailureDetail:  "candidate_count=0 filtered_by_model=1",
	}

	h := &GatewayHandler{}
	h.chatCompletionsNoAvailableAccountsResponse(c, http.StatusServiceUnavailable, &groupID, &service.Group{ID: groupID, Name: "xxx"}, "gpt-5.4", decision, err, 1)

	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	errPayload := payload["error"].(map[string]any)
	require.Equal(t, "api_error", errPayload["type"])
	require.Equal(t, "分组 xxx 无可用账号", errPayload["message"])
	require.Equal(t, "no_available_accounts", errPayload["reason"])
	require.NotContains(t, errPayload["message"], "candidate_count")
	require.NotContains(t, errPayload["message"], "filtered_by")

	metadata := errPayload["metadata"].(map[string]any)
	require.EqualValues(t, 123, metadata["group_id"])
	require.Equal(t, "xxx", metadata["group_name"])
	require.Equal(t, "gpt-5.4", metadata["requested_model"])
	require.Equal(t, "filtered_by_model", metadata["failure_reason"])
	require.NotContains(t, metadata, "failure_detail")
	require.EqualValues(t, 0, metadata["candidate_count"])
	require.EqualValues(t, 1, metadata["excluded_account_count"])
}

func TestStructuredNoAvailableAccountsPayload_UsesModelCredentialsMessageForModelUnsupported(t *testing.T) {
	groupID := int64(123)
	message, reason, metadata := buildNoAvailableAccountsStructuredError(
		&groupID,
		&service.Group{ID: groupID, Name: "Kiro"},
		"claude-sonnet-4.6",
		service.OpenAIAccountScheduleDecision{FailureReason: "model_unsupported"},
		service.ErrNoAvailableAccounts,
		0,
	)

	require.Equal(t, "模型 claude-sonnet-4.6 当前没有可用账号凭证，请检查分组账号或模型映射配置。", message)
	require.Equal(t, "no_available_accounts", reason)
	require.Equal(t, "model_unsupported", metadata["failure_reason"])
	require.Equal(t, "claude-sonnet-4.6", metadata["requested_model"])
}

func TestResponsesNoAvailableAccountsPayload_DoesNotAppendRawErrorToMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	groupID := int64(456)
	rawErr := service.ErrNoAvailableAccounts
	decision := service.OpenAIAccountScheduleDecision{FailureDetail: "candidate_count=0 filtered_by_status=2"}

	h := &GatewayHandler{}
	h.responsesNoAvailableAccountsResponse(c, http.StatusServiceUnavailable, &groupID, nil, "gpt-5.4", decision, rawErr, 0)

	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	errPayload := payload["error"].(map[string]any)
	require.Equal(t, "api_error", errPayload["type"])
	require.Equal(t, "api_error", errPayload["code"])
	require.Equal(t, "分组 456 无可用账号", errPayload["message"])
	require.Equal(t, "no_available_accounts", errPayload["reason"])
	require.NotContains(t, errPayload["message"], rawErr.Error())
	require.NotContains(t, errPayload["message"], "filtered_by_status")
	require.NotContains(t, errPayload["metadata"].(map[string]any), "failure_detail")
}

func TestOpenAIResponsesNoAvailableAccounts_ChannelRestrictionKeepsDetailForNativeCapability(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	groupID := int64(457)
	detail := "当前分组 Responses Native 不支持 gpt-5.4 模型"
	decision := service.OpenAIAccountScheduleDecision{
		FailureReason: "channel_model_restricted",
		FailureDetail: detail,
	}

	restrictionErr := &service.OpenAIAccountSelectionError{
		Reason: service.OpenAISelectionFailureReasonChannelModelRestricted,
		Detail: detail,
		Cause:  service.NewChannelModelRestrictionError(groupID, "Responses Native", "gpt-5.4", "gpt-5.4"),
	}
	require.Empty(t, openAIResponsesEndpointCapabilityClientMessage(restrictionErr, service.OpenAIEndpointCapabilityResponsesNative))

	h := &OpenAIGatewayHandler{}
	h.handleOpenAINoAvailableAccounts(c, http.StatusServiceUnavailable, &groupID, nil, "gpt-5.4", decision, service.ErrNoAvailableAccounts, 0, false)

	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	errPayload := payload["error"].(map[string]any)
	require.Equal(t, detail, errPayload["message"])
	require.Equal(t, "no_available_accounts", errPayload["reason"])
	require.NotContains(t, errPayload["message"], "chat_completions upstream accounts are incompatible")
	metadata := errPayload["metadata"].(map[string]any)
	require.Equal(t, "channel_model_restricted", metadata["failure_reason"])
}

func TestHandleOpenAIAccountSelectFailureAbort_LogsAndHandlesRequestCanceled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	groupID := int64(5)
	h := &OpenAIGatewayHandler{}
	decision := service.OpenAIAccountScheduleDecision{
		Layer:         "load_balance",
		FailureReason: "request_canceled",
		FailureDetail: "context canceled",
	}

	handled := h.handleOpenAIAccountSelectFailureAbort(c, nil, "openai.responses.image_route.account_select_failed", &groupID, &service.Group{ID: groupID, Name: "NarraFork"}, "gpt-5.5", decision, context.Canceled, 0, false)

	require.True(t, handled)
	require.Equal(t, openAIStatusClientClosedRequest, w.Code)
	failure := service.GetOpsOpenAIAccountSelectFailure(c)
	require.NotNil(t, failure)
	require.Equal(t, "request_canceled", failure.FailureReason)
	require.Equal(t, "context canceled", failure.FailureDetail)

	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	errPayload := payload["error"].(map[string]any)
	require.Equal(t, "api_error", errPayload["type"])
	require.Equal(t, "请求已取消", errPayload["message"])
	require.Equal(t, "request_canceled", errPayload["reason"])
	require.NotEqual(t, "no_available_accounts", errPayload["reason"])
	require.NotContains(t, errPayload["message"], "No available compatible accounts")
	require.NotContains(t, errPayload["message"], "无可用账号")
	metadata := errPayload["metadata"].(map[string]any)
	require.Equal(t, "request_canceled", metadata["failure_reason"])
	require.Equal(t, "context canceled", metadata["failure_detail"])
	require.EqualValues(t, 5, metadata["group_id"])
	require.Equal(t, "NarraFork", metadata["group_name"])
	require.Equal(t, "gpt-5.5", metadata["requested_model"])
}

func TestHandleOpenAIAccountSelectFailureAbort_NonContextErrorDoesNotWriteAbortResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	decision := service.OpenAIAccountScheduleDecision{
		Layer:         "load_balance",
		FailureReason: "request_canceled",
		FailureDetail: "context canceled",
	}

	handled := h.handleOpenAIAccountSelectFailureAbort(c, nil, "openai.account_select_failed", nil, nil, "gpt-5.5", decision, service.ErrNoAvailableAccounts, 0, false)

	require.False(t, handled)
	require.False(t, w.Body.Len() > 0, "non-context account selection errors must not write request-abort responses")
	require.Equal(t, http.StatusOK, w.Code)
}

func TestOpenAIAccountSelectError_DeadlineExceededReportsRequestTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	decision := service.OpenAIAccountScheduleDecision{
		Layer:         "load_balance",
		FailureReason: "request_timeout",
		FailureDetail: "context deadline exceeded",
	}

	handled := h.handleOpenAIAccountSelectRequestAbort(c, nil, nil, "gpt-5.5", decision, context.DeadlineExceeded, 0, false)

	require.True(t, handled)
	require.Equal(t, http.StatusGatewayTimeout, w.Code)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	errPayload := payload["error"].(map[string]any)
	require.Equal(t, "api_error", errPayload["type"])
	require.Equal(t, "请求超时", errPayload["message"])
	require.Equal(t, "request_timeout", errPayload["reason"])
	require.NotEqual(t, "no_available_accounts", errPayload["reason"])
	metadata := errPayload["metadata"].(map[string]any)
	require.Equal(t, "request_timeout", metadata["failure_reason"])
	require.Equal(t, "context deadline exceeded", metadata["failure_detail"])
}

func TestOpenAIAccountSelectError_RequestDeadlineWinsOverQueueTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	err := errors.Join(service.ErrKiroAccountQueueTimeout, context.DeadlineExceeded)
	handled := h.handleOpenAIAccountSelectRequestAbort(c, nil, nil, "gpt-5.5", service.OpenAIAccountScheduleDecision{}, err, 0, false)

	require.True(t, handled)
	require.Equal(t, http.StatusGatewayTimeout, w.Code)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	errPayload := payload["error"].(map[string]any)
	require.Equal(t, "request_timeout", errPayload["reason"])
	require.Equal(t, "api_error", errPayload["type"])
}

func TestOpenAIAccountSelectError_ContextCanceledDoesNotReportNoAvailableAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	groupID := int64(5)
	h := &OpenAIGatewayHandler{}
	decision := service.OpenAIAccountScheduleDecision{
		Layer:         "load_balance",
		FailureReason: "request_canceled",
		FailureDetail: "context canceled",
	}

	handled := h.handleOpenAIAccountSelectRequestAbort(c, &groupID, &service.Group{ID: groupID, Name: "NarraFork"}, "gpt-5.5", decision, context.Canceled, 0, false)

	require.True(t, handled)
	require.Equal(t, openAIStatusClientClosedRequest, w.Code)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	errPayload := payload["error"].(map[string]any)
	require.Equal(t, "api_error", errPayload["type"])
	require.Equal(t, "请求已取消", errPayload["message"])
	require.Equal(t, "request_canceled", errPayload["reason"])
	require.NotEqual(t, "no_available_accounts", errPayload["reason"])
	require.NotContains(t, errPayload["message"], "无可用账号")
	metadata := errPayload["metadata"].(map[string]any)
	require.Equal(t, "request_canceled", metadata["failure_reason"])
	require.Equal(t, "context canceled", metadata["failure_detail"])
	require.EqualValues(t, 5, metadata["group_id"])
	require.Equal(t, "NarraFork", metadata["group_name"])
	require.Equal(t, "gpt-5.5", metadata["requested_model"])
}

func TestGatewayResponsesFailoverExhaustedStructuredMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	h := &GatewayHandler{}
	h.handleResponsesFailoverExhausted(c, &service.UpstreamFailoverError{
		StatusCode:   http.StatusUnauthorized,
		ResponseBody: []byte(`{"error":{"message":"bad key"}}`),
		Phase:        "response_header",
	}, false)

	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	errPayload := payload["error"].(map[string]any)
	require.Equal(t, "failover_exhausted", errPayload["reason"])
	require.Equal(t, "All available accounts exhausted", errPayload["message"])
	metadata := errPayload["metadata"].(map[string]any)
	require.EqualValues(t, http.StatusUnauthorized, metadata["upstream_status_code"])
	require.NotContains(t, metadata, "last_error")
	require.NotContains(t, metadata, "debug")
	require.NotContains(t, metadata, "failure_detail")
	require.Equal(t, "response_header", metadata["phase"])
}

func TestOpenAIResponsesAcquireAccountSlotNoSelectionUsesStructuredError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	groupID := int64(789)
	streamStarted := false
	h := &OpenAIGatewayHandler{}

	release, slotResult := h.acquireResponsesAccountSlot(c, &groupID, "", nil, false, &streamStarted, nil)
	require.Equal(t, openAISlotAcquireFailed, slotResult)
	require.Nil(t, release)

	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	errPayload := payload["error"].(map[string]any)
	require.Equal(t, "分组 789 无可用账号", errPayload["message"])
	require.Equal(t, "no_available_accounts", errPayload["reason"])
	require.EqualValues(t, 789, errPayload["metadata"].(map[string]any)["group_id"])
}

func TestOpenAIAccountSelectFailure_KiroQueueTooLongMapsTo429(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	handled := h.handleOpenAIAccountSelectFailureAbort(c, nil, "openai.account_select_failed", nil, nil, "claude-sonnet-4.6", service.OpenAIAccountScheduleDecision{}, service.ErrKiroAccountQueueTooLong, 0, false)

	require.True(t, handled)
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	errPayload := payload["error"].(map[string]any)
	require.Equal(t, "rate_limit_error", errPayload["type"])
	require.Equal(t, "当前请求队列过长 无法处理该请求", errPayload["message"])
	require.Equal(t, "kiro_account_queue_full", errPayload["reason"])
}

func TestOpenAIAccountSelectFailure_KiroQueueTimeoutMapsTo429(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	h := &OpenAIGatewayHandler{}
	handled := h.handleOpenAIAccountSelectFailureAbort(c, nil, "openai.account_select_failed", nil, nil, "claude-sonnet-4.6", service.OpenAIAccountScheduleDecision{}, service.ErrKiroAccountQueueTimeout, 0, false)

	require.True(t, handled)
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	errPayload := payload["error"].(map[string]any)
	require.Equal(t, "rate_limit_error", errPayload["type"])
	require.Equal(t, "当前请求队列过长 无法处理该请求", errPayload["message"])
	require.Equal(t, "kiro_account_queue_timeout", errPayload["reason"])
}

func TestOpenAIMessagesAccountSelectFailure_KiroQueueLimitMapsToAnthropic429(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	h := &OpenAIGatewayHandler{}
	handled := h.handleAnthropicAccountSelectFailureAbort(c, nil, "openai_messages.account_select_failed", nil, nil, "claude-sonnet-4.6", service.OpenAIAccountScheduleDecision{}, service.ErrKiroAccountQueueTooLong, 0, false)

	require.True(t, handled)
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	require.Equal(t, "error", payload["type"])
	errPayload := payload["error"].(map[string]any)
	require.Equal(t, "rate_limit_error", errPayload["type"])
	require.Equal(t, "当前请求队列过长 无法处理该请求", errPayload["message"])
	require.Equal(t, "kiro_account_queue_full", errPayload["reason"])
}

func TestOpenAIStreamingAwareErrorWithMetadata_ResponsesRouteWritesResponseFailed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	h := &OpenAIGatewayHandler{}
	h.handleStreamingAwareErrorWithMetadata(c, http.StatusServiceUnavailable, "api_error", "分组 xxx 无可用账号", "no_available_accounts", gin.H{"group_id": int64(123)}, true)

	_, errPayload := parseResponsesFailedSSE(t, w.Body.String())
	require.Equal(t, "server_error", errPayload["code"])
	require.Equal(t, "分组 xxx 无可用账号", errPayload["message"])
}
