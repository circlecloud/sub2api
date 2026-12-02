package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	openaiwsv2 "github.com/Wei-Shaw/sub2api/internal/service/openai_ws_v2"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func (s *OpenAIGatewayService) isOpenAIWSGeneratePrewarmEnabled() bool {
	return s != nil && s.cfg != nil && s.cfg.Gateway.OpenAIWS.PrewarmGenerateEnabled
}

// performOpenAIWSGeneratePrewarm 在 WSv2 下执行可选的 generate=false 预热。
// 预热默认关闭，仅在配置开启后生效；失败时按可恢复错误回退到 HTTP。
func (s *OpenAIGatewayService) performOpenAIWSGeneratePrewarm(
	ctx context.Context,
	lease *openAIWSConnLease,
	decision OpenAIWSProtocolDecision,
	payload map[string]any,
	previousResponseID string,
	reqBody map[string]any,
	account *Account,
	stateStore OpenAIWSStateStore,
	groupID int64,
) error {
	if s == nil {
		return nil
	}
	if lease == nil || account == nil {
		logOpenAIWSModeInfo("prewarm_skip reason=invalid_state has_lease=%v has_account=%v", lease != nil, account != nil)
		return nil
	}
	connID := strings.TrimSpace(lease.ConnID())
	if !s.isOpenAIWSGeneratePrewarmEnabled() {
		return nil
	}
	if decision.Transport != OpenAIUpstreamTransportResponsesWebsocketV2 {
		logOpenAIWSModeInfo(
			"prewarm_skip account_id=%d conn_id=%s reason=transport_not_v2 transport=%s",
			account.ID,
			connID,
			normalizeOpenAIWSLogValue(string(decision.Transport)),
		)
		return nil
	}
	if strings.TrimSpace(previousResponseID) != "" {
		logOpenAIWSModeInfo(
			"prewarm_skip account_id=%d conn_id=%s reason=has_previous_response_id previous_response_id=%s",
			account.ID,
			connID,
			truncateOpenAIWSLogValue(previousResponseID, openAIWSIDValueMaxLen),
		)
		return nil
	}
	if lease.IsPrewarmed() {
		logOpenAIWSModeInfo("prewarm_skip account_id=%d conn_id=%s reason=already_prewarmed", account.ID, connID)
		return nil
	}
	if NeedsToolContinuation(reqBody) {
		logOpenAIWSModeInfo("prewarm_skip account_id=%d conn_id=%s reason=tool_continuation", account.ID, connID)
		return nil
	}
	prewarmStart := time.Now()
	logOpenAIWSModeInfo("prewarm_start account_id=%d conn_id=%s", account.ID, connID)

	prewarmPayload := make(map[string]any, len(payload)+1)
	for k, v := range payload {
		prewarmPayload[k] = v
	}
	prewarmPayload["generate"] = false
	prewarmPayloadJSON, err := s.settingService.migrateOpenAIResponsesInstructions(ctx, account, payloadAsJSONBytes(prewarmPayload), "")
	if err != nil {
		return wrapOpenAIWSFallback("prewarm_write", err)
	}

	if err := lease.WriteJSONWithContextTimeout(ctx, json.RawMessage(prewarmPayloadJSON), s.openAIWSWriteTimeout()); err != nil {
		lease.MarkBroken()
		logOpenAIWSModeInfo(
			"prewarm_write_fail account_id=%d conn_id=%s cause=%s",
			account.ID,
			connID,
			truncateOpenAIWSLogValue(err.Error(), openAIWSLogValueMaxLen),
		)
		return wrapOpenAIWSFallback("prewarm_write", err)
	}
	logOpenAIWSModeInfo("prewarm_write_sent account_id=%d conn_id=%s payload_bytes=%d", account.ID, connID, len(prewarmPayloadJSON))

	prewarmResponseID := ""
	prewarmEventCount := 0
	prewarmTerminalCount := 0
	for {
		message, readErr := lease.ReadMessageWithContextTimeout(ctx, s.openAIWSReadTimeout())
		if readErr != nil {
			lease.MarkBroken()
			closeStatus, closeReason := summarizeOpenAIWSReadCloseError(readErr)
			logOpenAIWSModeInfo(
				"prewarm_read_fail account_id=%d conn_id=%s close_status=%s close_reason=%s cause=%s events=%d",
				account.ID,
				connID,
				closeStatus,
				closeReason,
				truncateOpenAIWSLogValue(readErr.Error(), openAIWSLogValueMaxLen),
				prewarmEventCount,
			)
			return wrapOpenAIWSFallback("prewarm_"+classifyOpenAIWSReadFallbackReason(readErr), readErr)
		}

		eventType, eventResponseID, _ := parseOpenAIWSEventEnvelope(message)
		if eventType == "" {
			continue
		}
		prewarmEventCount++
		if prewarmResponseID == "" && eventResponseID != "" {
			prewarmResponseID = eventResponseID
		}
		if prewarmEventCount <= openAIWSPrewarmEventLogHead || eventType == "error" || isOpenAIWSTerminalEvent(eventType) {
			logOpenAIWSModeInfo(
				"prewarm_event account_id=%d conn_id=%s idx=%d type=%s bytes=%d",
				account.ID,
				connID,
				prewarmEventCount,
				truncateOpenAIWSLogValue(eventType, openAIWSLogValueMaxLen),
				len(message),
			)
		}

		if eventType == "error" {
			errCodeRaw, errTypeRaw, errMsgRaw := parseOpenAIWSErrorEventFields(message)
			prewarmModel, _ := reqBody["model"].(string)
			_ = s.persistOpenAIWSRateLimitSignal(openAIWSAccountUpstreamErrorEffect{}, ctx, account, lease.HandshakeHeaders(), message, errCodeRaw, errTypeRaw, errMsgRaw, prewarmModel)
			errMsg := strings.TrimSpace(errMsgRaw)
			if errMsg == "" {
				errMsg = "OpenAI websocket prewarm error"
			}
			fallbackReason, canFallback := classifyOpenAIWSErrorEventFromRaw(errCodeRaw, errTypeRaw, errMsgRaw)
			errCode, errType, errMessage := summarizeOpenAIWSErrorEventFieldsFromRaw(errCodeRaw, errTypeRaw, errMsgRaw)
			logOpenAIWSModeInfo(
				"prewarm_error_event account_id=%d conn_id=%s idx=%d fallback_reason=%s can_fallback=%v err_code=%s err_type=%s err_message=%s",
				account.ID,
				connID,
				prewarmEventCount,
				truncateOpenAIWSLogValue(fallbackReason, openAIWSLogValueMaxLen),
				canFallback,
				errCode,
				errType,
				errMessage,
			)
			lease.MarkBroken()
			if canFallback {
				return wrapOpenAIWSFallback("prewarm_"+fallbackReason, errors.New(errMsg))
			}
			return wrapOpenAIWSFallback("prewarm_error_event", errors.New(errMsg))
		}

		if isOpenAIWSTerminalEvent(eventType) {
			prewarmTerminalCount++
			break
		}
	}

	lease.MarkPrewarmed()
	if prewarmResponseID != "" && stateStore != nil {
		ttl := s.openAIWSResponseStickyTTL()
		logOpenAIWSBindResponseAccountWarn(groupID, account.ID, prewarmResponseID, stateStore.BindResponseAccount(ctx, groupID, prewarmResponseID, account.ID, ttl))
		stateStore.BindResponseConn(prewarmResponseID, lease.ConnID(), ttl)
	}
	logOpenAIWSModeInfo(
		"prewarm_done account_id=%d conn_id=%s response_id=%s events=%d terminal_events=%d duration_ms=%d",
		account.ID,
		connID,
		truncateOpenAIWSLogValue(prewarmResponseID, openAIWSIDValueMaxLen),
		prewarmEventCount,
		prewarmTerminalCount,
		time.Since(prewarmStart).Milliseconds(),
	)
	return nil
}

func payloadAsJSON(payload map[string]any) string {
	return string(payloadAsJSONBytes(payload))
}

func payloadAsJSONBytes(payload map[string]any) []byte {
	if len(payload) == 0 {
		return []byte("{}")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return []byte("{}")
	}
	return body
}

func isOpenAIWSTerminalEvent(eventType string) bool {
	switch strings.TrimSpace(eventType) {
	case "error", "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		return true
	default:
		return false
	}
}

func normalizeOpenAIWSTerminalEvent(eventType string) string {
	switch strings.TrimSpace(eventType) {
	case "error":
		return "error"
	case "response.completed":
		return "response.completed"
	case "response.done":
		return "response.done"
	case "response.failed":
		return "response.failed"
	case "response.incomplete":
		return "response.incomplete"
	case "response.cancelled", "response.canceled":
		return "response.cancelled"
	default:
		return ""
	}
}

// markOpenAIWSClientVisibleFailure records only terminal/error protocol events
// that were delivered to the client. Callers invoke it only after any hidden
// failover/recovery decision and a successful downstream write.
func markOpenAIWSClientVisibleFailure(c *gin.Context, eventType string, payload []byte) {
	if failure, ok := openAIWSProtocolFailure(eventType, payload); ok {
		markOpsStreamError(c, failure)
	}
}

func openAIWSProtocolFailure(eventType string, payload []byte) (OpsStreamError, bool) {
	eventType = strings.TrimSpace(eventType)
	if eventType != "error" && eventType != "response.failed" {
		return OpsStreamError{}, false
	}
	prefix := "error"
	if eventType == "response.failed" {
		prefix = "response.error"
	}
	code := strings.TrimSpace(gjson.GetBytes(payload, prefix+".code").String())
	errType := strings.TrimSpace(gjson.GetBytes(payload, prefix+".type").String())
	message := strings.TrimSpace(gjson.GetBytes(payload, prefix+".message").String())
	if eventType == "response.failed" && code == "" && errType == "" && message == "" {
		prefix = "error"
		code = strings.TrimSpace(gjson.GetBytes(payload, prefix+".code").String())
		errType = strings.TrimSpace(gjson.GetBytes(payload, prefix+".type").String())
		message = strings.TrimSpace(gjson.GetBytes(payload, prefix+".message").String())
	}
	status := int(gjson.GetBytes(payload, prefix+".status_code").Int())
	if status == 0 {
		status = int(gjson.GetBytes(payload, prefix+".status").Int())
	}
	if status == 0 && eventType == "error" {
		status = int(gjson.GetBytes(payload, "status").Int())
	}
	if status == 0 {
		status = openAIWSErrorHTTPStatusFromRaw(code, errType)
	}
	if errType == "" {
		errType = "upstream_error"
	}
	if code == "" {
		code = strings.ReplaceAll(eventType, ".", "_")
	}
	if message == "" {
		message = "upstream websocket request failed"
	}
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	return OpsStreamError{ErrType: errType, Code: code, Message: message, IntendedStatus: status, CountTowardsSLA: true}, true
}

// markOpenAIWSFinalUpstreamFailure runs after retry decisions and before any
// downstream write (including dropped drain frames). Delivery is not required.
func markOpenAIWSFinalUpstreamFailure(c *gin.Context, eventType string, payload []byte, headers http.Header) {
	failure, ok := openAIWSProtocolFailure(eventType, payload)
	if !ok || c == nil {
		return
	}
	if previous, exists := GetOpsStreamError(c); exists && previous.Turn == c.GetInt(OpsStreamTurnKey) {
		return
	}
	detail := openAIWSFailureDetail("protocol_frame", payload, headers, nil)
	SetOpsUpstreamError(c, failure.IntendedStatus, failure.Message, detail)
	markOpsStreamError(c, failure)
}

func openAIWSPayloadTransientStatus(payload []byte) int {
	if len(payload) == 0 {
		return 0
	}
	status := int(gjson.GetBytes(payload, "response.error.status_code").Int())
	if status == 0 {
		status = int(gjson.GetBytes(payload, "response.error.status").Int())
	}
	if status == 0 {
		status = int(gjson.GetBytes(payload, "error.status_code").Int())
	}
	if status == 0 {
		status = int(gjson.GetBytes(payload, "error.status").Int())
	}
	if shouldCooldownOpenAITransientUpstreamError(status, payload) {
		return status
	}
	if status != 0 {
		return 0
	}
	code := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "response.error.code").String()))
	errType := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "response.error.type").String()))
	if code == "" {
		code = strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "error.code").String()))
	}
	if errType == "" {
		errType = strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "error.type").String()))
	}
	switch {
	case code == "server_is_overloaded", code == "slow_down":
		return http.StatusServiceUnavailable
	case strings.Contains(code, "server_error"),
		strings.Contains(code, "internal_error"),
		strings.Contains(code, "upstream_error"),
		strings.Contains(errType, "server_error"),
		strings.Contains(errType, "internal_error"),
		strings.Contains(errType, "upstream_error"):
		return http.StatusInternalServerError
	default:
		return 0
	}
}

func (s *OpenAIGatewayService) handleOpenAIWSTerminalTransientFailure(ctx context.Context, account *Account, canonicalModel string, headers http.Header, payload []byte) string {
	eventType, _, _ := parseOpenAIWSEventEnvelope(payload)
	terminalEvent := normalizeOpenAIWSTerminalEvent(eventType)
	if terminalEvent != "response.failed" {
		return terminalEvent
	}
	s.handleOpenAIWSFailureAccountSideEffects(ctx, account, canonicalModel, headers, payload)
	status := openAIWSPayloadTransientStatus(payload)
	if account != nil && account.Platform == PlatformGrok {
		if status == 0 {
			status = grokWSResponseFailedStatus(payload)
		}
		if status != 0 && !ShouldRetryProxyPoolSwitchFailover(account, status) {
			_ = s.handleOpenAIWSAccountUpstreamErrorOnce(openAIWSAccountUpstreamErrorEffect{}, ctx, account, status, headers, payload, canonicalModel)
		}
		return terminalEvent
	}
	if status != 0 && !ShouldRetryProxyPoolSwitchFailover(account, status) {
		s.handleOpenAIAccountUpstreamError(ctx, account, status, headers, payload, canonicalModel)
	}
	return terminalEvent
}

func grokWSResponseFailedStatus(payload []byte) int {
	if len(payload) == 0 {
		return 0
	}
	status := int(gjson.GetBytes(payload, "response.error.status_code").Int())
	if status == 0 {
		status = int(gjson.GetBytes(payload, "response.error.status").Int())
	}
	if status == 0 {
		status = int(gjson.GetBytes(payload, "error.status_code").Int())
	}
	if status == 0 {
		status = int(gjson.GetBytes(payload, "error.status").Int())
	}
	if status != 0 {
		return status
	}
	code := strings.TrimSpace(gjson.GetBytes(payload, "response.error.code").String())
	errType := strings.TrimSpace(gjson.GetBytes(payload, "response.error.type").String())
	message := strings.TrimSpace(gjson.GetBytes(payload, "response.error.message").String())
	if code == "" {
		code = strings.TrimSpace(gjson.GetBytes(payload, "error.code").String())
	}
	if errType == "" {
		errType = strings.TrimSpace(gjson.GetBytes(payload, "error.type").String())
	}
	if message == "" {
		message = strings.TrimSpace(gjson.GetBytes(payload, "error.message").String())
	}
	if isOpenAIWSRateLimitError(code, errType, message) {
		return http.StatusTooManyRequests
	}
	code = strings.ToLower(code)
	errType = strings.ToLower(errType)
	message = strings.ToLower(message)
	switch {
	case code == "token_invalidated",
		strings.Contains(code, "invalid_api_key"),
		strings.Contains(code, "unauthorized"),
		strings.Contains(errType, "authentication"):
		return http.StatusUnauthorized
	case strings.Contains(code, "forbidden"),
		strings.Contains(errType, "permission"):
		return http.StatusForbidden
	case code == "server_is_overloaded", code == "slow_down", strings.Contains(message, "overloaded"):
		return http.StatusServiceUnavailable
	case strings.Contains(code, "server_error"),
		strings.Contains(code, "internal_error"),
		strings.Contains(code, "upstream_error"),
		strings.Contains(errType, "server_error"),
		strings.Contains(errType, "internal_error"),
		strings.Contains(errType, "upstream_error"):
		return http.StatusInternalServerError
	default:
		return 0
	}
}

// handleOpenAIWSFailureAccountSideEffects applies both structured credential
// failures and transient failures. Its return value lets stream callers avoid
// applying the same transition twice for an error/response.failed pair.
func (s *OpenAIGatewayService) handleOpenAIWSFailureAccountSideEffects(ctx context.Context, account *Account, canonicalModel string, headers http.Header, payload []byte) bool {
	message := extractOpenAISSEErrorMessage(payload)
	status := openAIStreamFailureStatus(payload, message)
	switch status {
	case http.StatusUnauthorized, http.StatusTooManyRequests, 529:
		s.handleOpenAIStreamTerminalAccountSideEffectsContext(ctx, account, payload, message, headers, status, canonicalModel)
		return true
	case http.StatusForbidden:
		if !openAIStream403AccountFailure(payload, message) {
			return false
		}
		s.handleOpenAIStreamTerminalAccountSideEffectsContext(ctx, account, payload, message, headers, status, canonicalModel)
		return true
	}

	status = openAIWSPayloadTransientStatus(payload)
	if status == 0 {
		return false
	}
	s.handleOpenAIAccountUpstreamError(ctx, account, status, headers, payload, canonicalModel)
	return true
}

type openAIWSAccountUpstreamErrorEffect struct {
	Handled             bool
	AccountStateChanged bool
	outcome             openAIAccountUpstreamErrorOutcome
}

func (e openAIWSAccountUpstreamErrorEffect) attachTo(failoverErr *UpstreamFailoverError) *UpstreamFailoverError {
	return failoverErr.withOpenAIAccountUpstreamErrorOutcome(e.outcome)
}

func openAIWSImageRateLimitIntent(account *Account, statusCode int, responseBody []byte, imageIntent bool) bool {
	return imageIntent && account != nil && account.Platform == PlatformOpenAI && isOpenAIImageRateLimitError(statusCode, responseBody)
}

func (s *OpenAIGatewayService) handleOpenAIWSAccountUpstreamErrorOnce(effect openAIWSAccountUpstreamErrorEffect, ctx context.Context, account *Account, statusCode int, headers http.Header, responseBody []byte, canonicalModel ...string) openAIWSAccountUpstreamErrorEffect {
	return s.handleOpenAIWSAccountUpstreamErrorOnceForImageIntent(effect, ctx, account, statusCode, headers, responseBody, false, canonicalModel...)
}

func (s *OpenAIGatewayService) handleOpenAIWSAccountUpstreamErrorOnceForImageIntent(
	effect openAIWSAccountUpstreamErrorEffect,
	ctx context.Context,
	account *Account,
	statusCode int,
	headers http.Header,
	responseBody []byte,
	imageIntent bool,
	canonicalModel ...string,
) openAIWSAccountUpstreamErrorEffect {
	if effect.Handled {
		return effect
	}
	if account != nil && account.Platform == PlatformGrok {
		s.handleGrokAccountUpstreamError(ctx, account, statusCode, headers, responseBody)
		return openAIWSAccountUpstreamErrorEffect{
			Handled:             true,
			AccountStateChanged: s.isOpenAIAccountRuntimeBlocked(account),
		}
	}
	var outcome openAIAccountUpstreamErrorOutcome
	if openAIWSImageRateLimitIntent(account, statusCode, responseBody, imageIntent) {
		outcome = s.handleOpenAIImageAccountUpstreamError(ctx, account, statusCode, headers, responseBody, canonicalModel...)
	} else {
		outcome = s.handleOpenAIAccountUpstreamErrorOutcome(ctx, account, statusCode, headers, responseBody, false, canonicalModel...)
	}
	return openAIWSAccountUpstreamErrorEffect{
		Handled:             true,
		AccountStateChanged: outcome.shouldDisable,
		outcome:             outcome,
	}
}

func (s *OpenAIGatewayService) handleOpenAIWSErrorEventTransientFailure(ctx context.Context, account *Account, canonicalModel string, headers http.Header, payload []byte, imageIntentOverride ...bool) openAIWSAccountUpstreamErrorEffect {
	eventType, _, _ := parseOpenAIWSEventEnvelope(payload)
	if eventType != "error" {
		return openAIWSAccountUpstreamErrorEffect{}
	}
	// A structured 529 error can be the only failure frame, even when the
	// existing transient classifier has no account transition to apply.
	if failure, ok := openAIWSProtocolFailure(eventType, payload); ok && failure.IntendedStatus == 529 &&
		s != nil && s.rateLimitService != nil && account != nil && account.Platform == PlatformOpenAI &&
		!ShouldRetryProxyPoolSwitchFailover(account, failure.IntendedStatus) {
		stateCtx, cancel := openAIAccountStateContext(ctx)
		s.rateLimitService.observeIntelligenceCondition(stateCtx, account, failure.IntendedStatus, openAICapacityShedRuleBody(payload), canonicalModel)
		cancel()
	}
	imageIntent := len(imageIntentOverride) > 0 && imageIntentOverride[0]
	codeRaw, errTypeRaw, msgRaw := parseOpenAIWSErrorEventFields(payload)
	if isOpenAIWSRateLimitError(codeRaw, errTypeRaw, msgRaw) {
		if account != nil && account.Platform == PlatformGrok {
			if ShouldRetryProxyPoolSwitchFailover(account, http.StatusTooManyRequests) {
				return openAIWSAccountUpstreamErrorEffect{}
			}
			return s.handleOpenAIWSAccountUpstreamErrorOnce(openAIWSAccountUpstreamErrorEffect{}, ctx, account, http.StatusTooManyRequests, headers, payload, canonicalModel)
		}
		if isOpenAIImageRateLimitError(http.StatusTooManyRequests, payload) {
			if !openAIWSImageRateLimitIntent(account, http.StatusTooManyRequests, payload, imageIntent) {
				return openAIWSAccountUpstreamErrorEffect{Handled: true}
			}
			return s.handleOpenAIWSAccountUpstreamErrorOnceForImageIntent(openAIWSAccountUpstreamErrorEffect{}, ctx, account, http.StatusTooManyRequests, headers, payload, true, canonicalModel)
		}
		if ShouldRetryProxyPoolSwitchFailover(account, http.StatusTooManyRequests) {
			return openAIWSAccountUpstreamErrorEffect{}
		}
		headers = openAIWSSemantic429Headers(account, canonicalModel, headers)
		return s.handleOpenAIWSAccountUpstreamErrorOnce(openAIWSAccountUpstreamErrorEffect{}, ctx, account, http.StatusTooManyRequests, headers, payload, canonicalModel)
	}
	status := openAIWSPayloadTransientStatus(payload)
	if status == 0 || ShouldRetryProxyPoolSwitchFailover(account, status) {
		return openAIWSAccountUpstreamErrorEffect{}
	}
	return s.handleOpenAIWSAccountUpstreamErrorOnce(openAIWSAccountUpstreamErrorEffect{}, ctx, account, status, headers, payload, canonicalModel)
}

func (s *OpenAIGatewayService) handleOpenAIWSDialTransientFailure(ctx context.Context, account *Account, canonicalModel string, err error, imageIntentOverride ...bool) openAIWSAccountUpstreamErrorEffect {
	var dialErr *openAIWSDialError
	if !errors.As(err, &dialErr) || dialErr == nil {
		return openAIWSAccountUpstreamErrorEffect{}
	}
	imageIntent := len(imageIntentOverride) > 0 && imageIntentOverride[0]
	if account != nil && account.Platform == PlatformGrok {
		if ShouldRetryProxyPoolSwitchFailover(account, dialErr.StatusCode) {
			return openAIWSAccountUpstreamErrorEffect{}
		}
		return s.handleOpenAIWSAccountUpstreamErrorOnce(openAIWSAccountUpstreamErrorEffect{}, ctx, account, dialErr.StatusCode, dialErr.ResponseHeaders, dialErr.ResponseBody, canonicalModel)
	}
	if isOpenAIImageRateLimitError(dialErr.StatusCode, dialErr.ResponseBody) {
		if !openAIWSImageRateLimitIntent(account, dialErr.StatusCode, dialErr.ResponseBody, imageIntent) {
			return openAIWSAccountUpstreamErrorEffect{Handled: true}
		}
		return s.handleOpenAIWSAccountUpstreamErrorOnceForImageIntent(openAIWSAccountUpstreamErrorEffect{}, ctx, account, dialErr.StatusCode, dialErr.ResponseHeaders, dialErr.ResponseBody, true, canonicalModel)
	}
	if ShouldRetryProxyPoolSwitchFailover(account, dialErr.StatusCode) ||
		!shouldCooldownOpenAITransientUpstreamError(dialErr.StatusCode, dialErr.ResponseBody) {
		return openAIWSAccountUpstreamErrorEffect{}
	}
	return s.handleOpenAIWSAccountUpstreamErrorOnce(openAIWSAccountUpstreamErrorEffect{}, ctx, account, dialErr.StatusCode, dialErr.ResponseHeaders, dialErr.ResponseBody, canonicalModel)
}

// isOpenAIWSMeaningfulEvent delegates to the v2 relay's shared business-event
// predicate so legacy ingress and passthrough use identical first-event rules.
// first-token keeps its separate legacy predicate.
func isOpenAIWSMeaningfulEvent(eventType string, message []byte) bool {
	return openaiwsv2.IsMeaningfulEvent(eventType, message)
}

func isOpenAIWSBusinessEvent(eventType string, message []byte) bool {
	return gjson.ValidBytes(message) && (strings.HasPrefix(eventType, "response.") && eventType != "response.create" || eventType == "error" && isOpenAIWSMeaningfulEvent(eventType, message))
}

func openAIWSAttemptDuration(start, end time.Time) time.Duration {
	if end.IsZero() {
		end = time.Now()
	}
	return end.Sub(start)
}

func isOpenAIWSTokenEvent(eventType string) bool {
	eventType = strings.TrimSpace(eventType)
	if eventType == "" {
		return false
	}
	switch eventType {
	case "response.created", "response.in_progress", "response.output_item.added", "response.output_item.done":
		return false
	}
	if strings.Contains(eventType, ".delta") {
		return true
	}
	if strings.HasPrefix(eventType, "response.output_text") {
		return true
	}
	if strings.HasPrefix(eventType, "response.output") {
		return true
	}
	// 终止事件（response.completed/done/failed/...）由 isOpenAIWSTerminalEvent 单独处理。
	// 不能把它们当作 token event，否则当上游没有可识别的 delta 时，
	// firstTokenMs 会被填到终止时刻，等于把"总耗时"误报为"首 token 延迟"。
	return false
}

func replaceOpenAIWSMessageModel(message []byte, fromModel, toModel string) []byte {
	if len(message) == 0 {
		return message
	}
	if strings.TrimSpace(fromModel) == "" || strings.TrimSpace(toModel) == "" || fromModel == toModel {
		return message
	}
	if !bytes.Contains(message, []byte(`"model"`)) || !bytes.Contains(message, []byte(fromModel)) {
		return message
	}
	modelValues := gjson.GetManyBytes(message, "model", "response.model")
	replaceModel := modelValues[0].Exists() && modelValues[0].Str == fromModel
	replaceResponseModel := modelValues[1].Exists() && modelValues[1].Str == fromModel
	if !replaceModel && !replaceResponseModel {
		return message
	}
	updated := message
	if replaceModel {
		if next, err := sjson.SetBytes(updated, "model", toModel); err == nil {
			updated = next
		}
	}
	if replaceResponseModel {
		if next, err := sjson.SetBytes(updated, "response.model", toModel); err == nil {
			updated = next
		}
	}
	return updated
}

func populateOpenAIUsageFromResponseJSON(body []byte, usage *OpenAIUsage) {
	if usage == nil || len(body) == 0 {
		return
	}
	if parsed, ok := extractOpenAIUsageFromJSONBytes(body); ok {
		*usage = parsed
	}
}

func getOpenAIGroupIDFromContext(c *gin.Context) int64 {
	if c == nil {
		return 0
	}
	value, exists := c.Get("api_key")
	if !exists {
		return 0
	}
	apiKey, ok := value.(*APIKey)
	if !ok || apiKey == nil || apiKey.GroupID == nil {
		return 0
	}
	return *apiKey.GroupID
}

// SelectAccountByPreviousResponseID 按 previous_response_id 命中账号粘连。
// 未命中或账号不可用时返回 (nil, nil)，由调用方继续走常规调度。
func (s *OpenAIGatewayService) SelectAccountByPreviousResponseID(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requireCompact bool,
) (*AccountSelectionResult, error) {
	// 分组利润控制：公共入口装门，保证不经 selectAccountWithScheduler
	// 的调用方也无法绕过利润准入（scheduler 内部路径已在唯一调度入口装门）。
	ctx = s.withOpenAIProfitControlGate(ctx, groupID)
	return s.selectAccountByPreviousResponseIDForCapability(ctx, groupID, previousResponseID, requestedModel, excludedIDs, "", requireCompact)
}

func (s *OpenAIGatewayService) selectAccountByPreviousResponseIDForCapability(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredCapability OpenAIEndpointCapability,
	requireCompact bool,
) (*AccountSelectionResult, error) {
	if s == nil {
		return nil, nil
	}
	ctx = withOpenAIModelListRequestSnapshot(ctx)
	accountID, account, responseID, store := s.resolveAccountByPreviousResponseIDForCapability(ctx, groupID, previousResponseID, requestedModel, excludedIDs, requiredCapability, requireCompact)
	if accountID <= 0 || account == nil || store == nil {
		return nil, nil
	}

	result, acquireErr := s.tryAcquireAccountSlot(ctx, openAIAccountSchedulingID(account), account.Concurrency)
	if acquireErr != nil {
		return nil, acquireErr
	}
	if result == nil {
		return nil, errors.New("account slot acquire returned nil result")
	}
	if result.Acquired {
		selection, selectionErr := s.newSelectionResult(ctx, account, true, result.ReleaseFunc, nil)
		if selectionErr != nil {
			return nil, selectionErr
		}
		logOpenAIWSBindResponseAccountWarn(
			derefGroupID(groupID),
			accountID,
			responseID,
			store.BindResponseAccount(ctx, derefGroupID(groupID), responseID, accountID, s.openAIWSResponseStickyTTL()),
		)
		return selection, nil
	}

	if s.openAIStickySessionNoSlotAction(ctx) == OpenAIStickySessionNoSlotActionExceedConcurrency {
		return attachSelectionProfitGate(ctx, &AccountSelectionResult{
			Account:               account,
			Acquired:              true,
			preserveStickyBinding: true,
		}), nil
	}
	cfg := s.schedulingConfig()
	return s.newSelectionResult(ctx, account, false, nil, &AccountWaitPlan{
		AccountID:      openAIAccountSchedulingID(account),
		MaxConcurrency: account.Concurrency,
		Timeout:        cfg.StickySessionWaitTimeout,
		MaxWaiting:     cfg.StickySessionMaxWaiting,
	})
}

func (s *OpenAIGatewayService) ResolveAccountIDByPreviousResponseIDForScheduler(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredCapability OpenAIEndpointCapability,
	requireCompact bool,
) int64 {
	accountID, _, _, _ := s.resolveAccountByPreviousResponseIDForCapability(ctx, groupID, previousResponseID, requestedModel, excludedIDs, requiredCapability, requireCompact)
	return accountID
}

func (s *OpenAIGatewayService) resolveAccountByPreviousResponseIDForCapability(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredCapability OpenAIEndpointCapability,
	requireCompact bool,
) (int64, *Account, string, OpenAIWSStateStore) {
	if s == nil {
		return 0, nil, "", nil
	}
	ctx = withOpenAIModelListRequestSnapshot(ctx)
	responseID := strings.TrimSpace(previousResponseID)
	if responseID == "" {
		return 0, nil, "", nil
	}
	store := s.getOpenAIWSStateStore()
	if store == nil {
		return 0, nil, "", nil
	}

	accountID, err := store.GetResponseAccount(ctx, derefGroupID(groupID), responseID)
	if err != nil || accountID <= 0 {
		return 0, nil, "", nil
	}
	if excludedIDs != nil {
		if _, excluded := excludedIDs[accountID]; excluded {
			return 0, nil, "", nil
		}
	}

	account, err := s.getSchedulableAccount(ctx, accountID)
	if err != nil || account == nil {
		_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
		return 0, nil, "", nil
	}
	if s.accountRepo != nil {
		latest, latestErr := s.accountRepo.GetByID(ctx, account.ID)
		if latestErr != nil || latest == nil {
			_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
			return 0, nil, "", nil
		}
		account = latest
	}
	if !account.IsOpenAIApiKey() && s.getOpenAIWSProtocolResolver().Resolve(account).Transport != OpenAIUpstreamTransportResponsesWebsocketV2 {
		return 0, nil, "", nil
	}
	if shouldClearStickySession(account, requestedModel) || !account.IsOpenAI() || !account.IsSchedulable() {
		_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
		return 0, nil, "", nil
	}
	if !s.shouldSkipOpenAIScheduleGroupMembershipCheck() && !openAIStickyAccountMatchesGroup(account, groupID) {
		return 0, nil, "", nil
	}
	if !parentHealthyForShadow(account, s.parentAccountLookup(ctx)) {
		_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
		return 0, nil, "", nil
	}
	if !isOpenAIAccountPersistentModelCompatible(ctx, account, requestedModel, requireCompact, s.settingService) {
		return 0, nil, "", nil
	}
	if !account.SupportsOpenAIEndpointCapability(requiredCapability) {
		return 0, nil, "", nil
	}
	// Quota auto-pause must also gate the previous_response_id sticky path; otherwise an
	// account over its 5h/7d threshold keeps serving the same response chain even though
	// normal scheduling skips it. Pause is transient, so fall through to normal scheduling
	// without deleting the binding (the window may reset before the next turn).
	if paused, _ := shouldAutoPauseOpenAIAccountByQuota(ctx, account); paused {
		return 0, nil, "", nil
	}
	// 分组利润控制：与 quota auto-pause 同语义——利润不合格是暂时
	// 状态（上游倍率/高峰随时间变化），只跳过本次复用、落回普通调度，不删除
	// 绑定（倍率恢复后可继续按 previous_response_id 粘连）。
	if vetoed, _ := openAIProfitControlVetoReason(ctx, account); vetoed {
		return 0, nil, "", nil
	}
	if s.schedulerSnapshot != nil && s.accountRepo != nil {
		latest, latestErr := s.accountRepo.GetByID(ctx, account.ID)
		if latestErr != nil || latest == nil {
			_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
			return 0, nil, "", nil
		}
		if shouldClearStickySession(latest, requestedModel) || !latest.IsOpenAI() || !latest.IsSchedulable() {
			_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
			return 0, nil, "", nil
		}
		if !s.openAIAccountMatchesSchedulingGroup(latest, groupID) {
			return 0, nil, "", nil
		}
		if s.openAIGroupRequiresPrivacySet(ctx, groupID) && !latest.IsPrivacySet() {
			return 0, nil, "", nil
		}
		if !parentHealthyForShadow(latest, s.parentAccountLookup(ctx)) {
			_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
			return 0, nil, "", nil
		}
		if !isOpenAIAccountPersistentModelCompatible(ctx, latest, requestedModel, requireCompact, s.settingService) {
			return 0, nil, "", nil
		}
		if !latest.SupportsOpenAIEndpointCapability(requiredCapability) {
			return 0, nil, "", nil
		}
		if paused, _ := shouldAutoPauseOpenAIAccountByQuota(ctx, latest); paused {
			return 0, nil, "", nil
		}
		if vetoed, _ := openAIProfitControlVetoReason(ctx, latest); vetoed {
			return 0, nil, "", nil
		}
		account = latest
	}
	ctx = s.withIntelligenceCandidates(ctx, OpenAIAccountScheduleRequest{RequestedModel: requestedModel, RequireCompact: requireCompact}, []*Account{account}, true)
	if s.isOpenAIAccountRequestRuntimeBlockedWithContext(ctx, account, requestedModel, requireCompact) {
		_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
		return 0, nil, "", nil
	}
	if requireCompact && openAICompactSupportTier(account) == 0 {
		_ = store.DeleteResponseAccount(ctx, derefGroupID(groupID), responseID)
		return 0, nil, "", nil
	}
	return accountID, account, responseID, store
}

func classifyOpenAIWSAcquireError(err error) string {
	if err == nil {
		return "acquire_conn"
	}
	var dialErr *openAIWSDialError
	if errors.As(err, &dialErr) {
		switch dialErr.StatusCode {
		case 426:
			return "upgrade_required"
		case 401, 403:
			return "auth_failed"
		case 429:
			return "upstream_rate_limited"
		}
		if dialErr.StatusCode >= 500 {
			return "upstream_5xx"
		}
		return "dial_failed"
	}
	if errors.Is(err, errOpenAIWSConnQueueFull) {
		return "conn_queue_full"
	}
	if errors.Is(err, errOpenAIWSPreferredConnUnavailable) {
		return "preferred_conn_unavailable"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "acquire_timeout"
	}
	return "acquire_conn"
}

func isOpenAIWSRateLimitError(codeRaw, errTypeRaw, msgRaw string) bool {
	code := strings.ToLower(strings.TrimSpace(codeRaw))
	errType := strings.ToLower(strings.TrimSpace(errTypeRaw))
	msg := strings.ToLower(strings.TrimSpace(msgRaw))

	if strings.Contains(errType, "rate_limit") || strings.Contains(errType, "usage_limit") {
		return true
	}
	if strings.Contains(code, "rate_limit") || strings.Contains(code, "usage_limit") || strings.Contains(code, "insufficient_quota") {
		return true
	}
	if strings.Contains(msg, "usage limit") && strings.Contains(msg, "reached") {
		return true
	}
	if strings.Contains(msg, "rate limit") && (strings.Contains(msg, "reached") || strings.Contains(msg, "exceeded")) {
		return true
	}
	return false
}

func isOpenAIWSBillingLimitedError(codeRaw, errTypeRaw, msgRaw string) bool {
	code := strings.ToLower(strings.TrimSpace(codeRaw))
	errType := strings.ToLower(strings.TrimSpace(errTypeRaw))
	msg := strings.ToLower(strings.TrimSpace(msgRaw))

	if code == "payment_required" || strings.Contains(code, "billing") || strings.Contains(code, "payment") || strings.Contains(code, "hard_limit") {
		return true
	}
	if strings.Contains(errType, "billing") || strings.Contains(errType, "payment") || strings.Contains(errType, "hard_limit") {
		return true
	}
	return strings.Contains(msg, "billing") || strings.Contains(msg, "payment required") || strings.Contains(msg, "hard limit")
}

func (s *OpenAIGatewayService) persistOpenAIWSRateLimitSignal(args ...any) openAIWSAccountUpstreamErrorEffect {
	effect := openAIWSAccountUpstreamErrorEffect{}
	argOffset := 0
	if len(args) > 0 {
		if currentEffect, ok := args[0].(openAIWSAccountUpstreamErrorEffect); ok {
			effect = currentEffect
			argOffset = 1
		}
	}
	if len(args) < argOffset+7 {
		return effect
	}
	ctx, _ := args[argOffset].(context.Context)
	account, _ := args[argOffset+1].(*Account)
	headers, _ := args[argOffset+2].(http.Header)
	responseBody, _ := args[argOffset+3].([]byte)
	codeRaw, _ := args[argOffset+4].(string)
	errTypeRaw, _ := args[argOffset+5].(string)
	msgRaw, _ := args[argOffset+6].(string)
	model := ""
	imageIntent := false
	for _, extra := range args[argOffset+7:] {
		switch value := extra.(type) {
		case string:
			if model == "" {
				model = strings.TrimSpace(value)
			}
		case bool:
			imageIntent = value
		}
	}
	if s == nil || s.rateLimitService == nil || account == nil || account.Platform != PlatformOpenAI {
		return effect
	}
	if !isOpenAIWSRateLimitError(codeRaw, errTypeRaw, msgRaw) {
		return effect
	}
	if model == "" {
		model = firstNonEmpty(gjson.GetBytes(responseBody, "model").String(), gjson.GetBytes(responseBody, "response.model").String())
	}
	if isOpenAIImageRateLimitError(http.StatusTooManyRequests, responseBody) {
		if effect.Handled || !imageIntent {
			return effect
		}
		return s.handleOpenAIWSAccountUpstreamErrorOnceForImageIntent(effect, ctx, account, http.StatusTooManyRequests, headers, responseBody, true, model)
	}
	if ShouldRetryProxyPoolSwitchFailover(account, http.StatusTooManyRequests) {
		return effect
	}
	// 仅已建立连接后收到的 WS 语义事件需要隔离成功握手时的全局限流快照。
	// 拨号 HTTP 429 即使携带错误响应体，也必须保留实际握手响应头。
	if strings.TrimSpace(gjson.GetBytes(responseBody, "type").String()) != "" {
		headers = openAIWSSemantic429Headers(account, model, headers)
	}
	return s.handleOpenAIWSAccountUpstreamErrorOnce(effect, ctx, account, http.StatusTooManyRequests, headers, responseBody, model)
}

func openAIWSSemantic429Headers(account *Account, model string, headers http.Header) http.Header {
	if isCodexSparkModel(model) && isOpenAIOAuthAccount(account) {
		return headers
	}
	return nil
}

func (s *OpenAIGatewayService) newOpenAIWSRateLimitFailoverError(account *Account, headers http.Header, responseBody []byte, message string, requestCtx ...context.Context) *UpstreamFailoverError {
	return s.newOpenAIAccountFailoverError(
		account,
		http.StatusTooManyRequests,
		headers,
		responseBody,
		strings.TrimSpace(message),
		false,
		false,
		requestCtx...,
	)
}

func classifyOpenAIWSErrorEventFromRaw(codeRaw, errTypeRaw, msgRaw string) (string, bool) {
	code := strings.ToLower(strings.TrimSpace(codeRaw))
	errType := strings.ToLower(strings.TrimSpace(errTypeRaw))
	msg := strings.ToLower(strings.TrimSpace(msgRaw))

	switch code {
	case "upgrade_required":
		return "upgrade_required", true
	case "websocket_not_supported", "websocket_unsupported":
		return "ws_unsupported", true
	case "websocket_connection_limit_reached":
		return "ws_connection_limit_reached", true
	case "invalid_encrypted_content":
		return "invalid_encrypted_content", true
	case "previous_response_not_found":
		return "previous_response_not_found", true
	case "token_invalidated", "invalid_api_key", "authentication_failed", "invalid_authentication", "unauthorized":
		return "auth_failed", true
	}
	if strings.Contains(errType, "authentication") ||
		(strings.Contains(msg, "token") && strings.Contains(msg, "invalidated")) ||
		strings.Contains(msg, "authentication failed") ||
		strings.Contains(msg, "invalid authentication") ||
		strings.Contains(msg, "invalid api key") ||
		strings.Contains(msg, "unauthorized") {
		return "auth_failed", true
	}
	if isOpenAIWSRateLimitError(codeRaw, errTypeRaw, msgRaw) {
		return "upstream_rate_limited", false
	}
	if isOpenAIWSBillingLimitedError(codeRaw, errTypeRaw, msgRaw) {
		return "billing_limited", true
	}
	if strings.Contains(msg, "deactivated_workspace") ||
		(strings.Contains(msg, "workspace") && strings.Contains(msg, "deactivated")) {
		return "billing_limited", true
	}
	if strings.Contains(msg, "upgrade required") || strings.Contains(msg, "status 426") {
		return "upgrade_required", true
	}
	if strings.Contains(errType, "upgrade") {
		return "upgrade_required", true
	}
	if strings.Contains(msg, "websocket") && strings.Contains(msg, "unsupported") {
		return "ws_unsupported", true
	}
	if strings.Contains(msg, "connection limit") && strings.Contains(msg, "websocket") {
		return "ws_connection_limit_reached", true
	}
	if strings.Contains(msg, "invalid_encrypted_content") ||
		(strings.Contains(msg, "encrypted content") && strings.Contains(msg, "could not be verified")) {
		return "invalid_encrypted_content", true
	}
	if strings.Contains(msg, "previous_response_not_found") ||
		(strings.Contains(msg, "previous response") && strings.Contains(msg, "not found")) {
		return "previous_response_not_found", true
	}
	if strings.Contains(errType, "server_error") || strings.Contains(code, "server_error") {
		return "upstream_error_event", true
	}
	return "event_error", false
}

func classifyOpenAIWSErrorEvent(message []byte) (string, bool) {
	if len(message) == 0 {
		return "event_error", false
	}
	return classifyOpenAIWSErrorEventFromRaw(parseOpenAIWSErrorEventFields(message))
}

func openAIWSErrorHTTPStatusFromRaw(codeRaw, errTypeRaw string) int {
	code := strings.ToLower(strings.TrimSpace(codeRaw))
	errType := strings.ToLower(strings.TrimSpace(errTypeRaw))
	switch {
	case code == "token_invalidated",
		strings.Contains(errType, "authentication"),
		strings.Contains(code, "invalid_api_key"),
		strings.Contains(code, "unauthorized"):
		return http.StatusUnauthorized
	case strings.Contains(errType, "invalid_request"),
		strings.Contains(code, "invalid_request"),
		strings.Contains(code, "bad_request"),
		code == "invalid_encrypted_content",
		code == "previous_response_not_found":
		return http.StatusBadRequest
	case strings.Contains(errType, "permission"),
		strings.Contains(code, "forbidden"):
		return http.StatusForbidden
	case strings.Contains(code, "websocket_connection_limit_reached"):
		return http.StatusTooManyRequests
	case isOpenAIWSRateLimitError(codeRaw, errTypeRaw, ""):
		return http.StatusTooManyRequests
	case isOpenAIWSBillingLimitedError(codeRaw, errTypeRaw, ""):
		return http.StatusPaymentRequired
	default:
		return http.StatusBadGateway
	}
}

func openAIWSErrorHTTPStatus(message []byte) int {
	if len(message) == 0 {
		return http.StatusBadGateway
	}
	codeRaw, errTypeRaw, _ := parseOpenAIWSErrorEventFields(message)
	return openAIWSErrorHTTPStatusFromRaw(codeRaw, errTypeRaw)
}

func (s *OpenAIGatewayService) openAIWSFallbackCooldown() time.Duration {
	if s == nil || s.cfg == nil {
		return 30 * time.Second
	}
	seconds := s.cfg.Gateway.OpenAIWS.FallbackCooldownSeconds
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func (s *OpenAIGatewayService) isOpenAIWSFallbackCooling(accountID int64) bool {
	if s == nil || accountID <= 0 {
		return false
	}
	cooldown := s.openAIWSFallbackCooldown()
	if cooldown <= 0 {
		return false
	}
	rawUntil, ok := s.openaiWSFallbackUntil.Load(accountID)
	if !ok || rawUntil == nil {
		return false
	}
	until, ok := rawUntil.(time.Time)
	if !ok || until.IsZero() {
		s.openaiWSFallbackUntil.Delete(accountID)
		return false
	}
	if time.Now().Before(until) {
		return true
	}
	s.openaiWSFallbackUntil.Delete(accountID)
	return false
}

func (s *OpenAIGatewayService) markOpenAIWSFallbackCooling(accountID int64, _ string) {
	if s == nil || accountID <= 0 {
		return
	}
	cooldown := s.openAIWSFallbackCooldown()
	if cooldown <= 0 {
		return
	}
	s.openaiWSFallbackUntil.Store(accountID, time.Now().Add(cooldown))
}

func (s *OpenAIGatewayService) clearOpenAIWSFallbackCooling(accountID int64) {
	if s == nil || accountID <= 0 {
		return
	}
	s.openaiWSFallbackUntil.Delete(accountID)
}
