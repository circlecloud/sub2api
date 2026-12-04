package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
)

func (s *OpenAIGatewayService) buildOpenAISiwcUpstreamRequest(ctx context.Context, c *gin.Context, account *Account, body []byte) (*http.Request, error) {
	if s.openAITokenProvider == nil {
		return nil, siwcStreamProtocolError("SIWC token provider is unavailable")
	}
	mode := siwcRequestMode(c)
	if mode == OpenAISiwcChatRequest || mode == OpenAISiwcMessagesRequest {
		mode = OpenAISiwcInternalRequest
	}
	body, err := NormalizeOpenAISiwcRequest(body, mode)
	if err != nil {
		return nil, err
	}
	// Final credential and relationship admission uses repository records.
	snapshot, err := s.openAITokenProvider.GetSIWCAuthSnapshot(ctx, account)
	if err != nil {
		return nil, err
	}
	requested := gjson.GetBytes(body, "model").String()
	if c != nil {
		if value, ok := c.Get("openai_siwc_requested_model"); ok {
			if model, ok := value.(string); ok && model != "" {
				requested = model
			}
		}
	}
	slug, err := s.ValidateSIWCModel(ctx, snapshot.Account, requested)
	fresh, parent, err := s.openAITokenProvider.revalidateSIWCAuthSnapshot(ctx, snapshot, true)
	if err != nil {
		return nil, err
	}
	body, err = sjson.SetBytes(body, "model", slug)
	if err != nil {
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	mapped, matched := fresh.ResolveMappedModel(requested)
	if mapped != slug || len(fresh.GetModelMapping()) > 0 && !matched {
		return nil, siwcParameterError("model", "SIWC model configuration changed before dispatch")
	}
	var inbound http.Header
	if c != nil && c.Request != nil {
		inbound = c.Request.Header
	}
	identity := newOpenAISiwcRequestIdentity(getAPIKeyIDFromContext(c), snapshot)
	body, err = identity.isolateHTTPPromptCacheKey(ctx, body)
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, openAISiwcTrustedSessionContextKey{}, openAISiwcTrustedSession{accountID: snapshot.Account.ID, value: identity.sessionID(inbound)})
	ctx = context.WithValue(ctx, openAISiwcUsageLedgerContextKey{}, newOpenAISiwcUsageLedger(fresh, parent))
	req, err := NewOpenAISiwcRequest(ctx, snapshot.AccessToken, body, inbound, mode)
	if err != nil {
		return nil, err
	}
	if c != nil {
		c.Set("openai_siwc_upstream_model", slug)
		c.Set("openai_siwc_dispatch_account", fresh)
		SetOpsUpstreamModel(c, slug)
	}
	auditSiwcIgnoredParameters(c, account)
	return req, nil
}

type openAISiwcUsageLedgerContextKey struct{}

func siwcHTTPUsageLedger(resp *http.Response, account *Account) *openAISiwcUsageLedger {
	if resp == nil || resp.Request == nil || account == nil {
		return nil
	}
	ledger, _ := resp.Request.Context().Value(openAISiwcUsageLedgerContextKey{}).(*openAISiwcUsageLedger)
	if ledger == nil || ledger.routeID != account.ID {
		return nil
	}
	return ledger
}

func siwcDispatchAccount(c *gin.Context, fallback *Account) *Account {
	if c != nil {
		if value, ok := c.Get("openai_siwc_dispatch_account"); ok {
			if account, ok := value.(*Account); ok && account != nil {
				return account
			}
		}
	}
	return fallback
}

func stripSiwcCompatParameters(body []byte) ([]byte, error) {
	out := body
	for _, name := range siwcUnsupportedFields {
		var err error
		out, err = sjson.DeleteBytes(out, name)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// validateSiwcCompatCapabilities runs before converters can drop unsupported
// declarations or content. Parameter omission is reported independently.
func validateSiwcCompatCapabilities(body []byte, mode OpenAISiwcRequestMode) error {
	if !gjson.ValidBytes(body) {
		return siwcParameterError("body", "SIWC requires valid JSON")
	}
	if gjson.GetBytes(body, "previous_response_id").String() != "" {
		return siwcParameterError("previous_response_id", "SIWC HTTP requests require complete input history")
	}
	for _, field := range []string{"audio", "modalities"} {
		if gjson.GetBytes(body, field).Exists() {
			return siwcParameterError(field, "SIWC does not support audio or video generation")
		}
	}
	for _, tool := range gjson.GetBytes(body, "tools").Array() {
		typ := tool.Get("type").String()
		if typ == "" && mode == OpenAISiwcMessagesRequest {
			continue
		}
		if typ == "function" || typ == "custom" || typ == "namespace" || typ == "web_search" || typ == "web_search_preview" || mode == OpenAISiwcMessagesRequest && strings.HasPrefix(typ, "web_search_") {
			continue
		}
		return siwcParameterError("tools", "SIWC does not support tool "+typ)
	}
	var inspectParts func(gjson.Result) error
	inspectParts = func(parts gjson.Result) error {
		if !parts.Exists() || parts.Type == gjson.Null || parts.Type == gjson.String {
			return nil
		}
		if !parts.IsArray() {
			return siwcParameterError("messages.content", "content must be text or a supported content-parts array")
		}
		for _, part := range parts.Array() {
			mediaType := strings.ToLower(part.Get("source.media_type").String())
			if strings.HasPrefix(mediaType, "audio/") || strings.HasPrefix(mediaType, "video/") {
				return siwcParameterError("messages.content.source", "SIWC does not support audio or video input")
			}
			typ := part.Get("type").String()
			switch typ {
			case "text", "image_url", "file", "input_text", "input_image", "input_file", "image", "document", "tool_use", "thinking", "redacted_thinking", "refusal":
			case "tool_result":
				if err := inspectParts(part.Get("content")); err != nil {
					return err
				}
			default:
				return siwcParameterError("messages.content", "SIWC does not support content type "+typ)
			}
		}
		return nil
	}
	for _, message := range gjson.GetBytes(body, "messages").Array() {
		if err := inspectParts(message.Get("content")); err != nil {
			return err
		}
	}
	return nil
}

func (s *OpenAIGatewayService) handleOpenAISiwcHTTPError(ctx context.Context, c *gin.Context, account *Account, resp *http.Response, payload []byte, protocol string, stream bool, original, billing, upstream string, start time.Time) (*OpenAIForwardResult, error) {
	failure := ParseOpenAISiwcError(resp.StatusCode, payload, resp.Header)
	var result *OpenAIForwardResult
	if failure.Usage != nil {
		result = &OpenAIForwardResult{Model: original, BillingModel: billing, UpstreamModel: upstream, Usage: *failure.Usage, RequestID: failure.RequestID, ResponseID: failure.ResponseID, Stream: stream, UpstreamError: true, UpstreamErrorCause: failure, BillableFailure: true, Duration: time.Since(start), UpstreamHeaders: resp.Header.Clone(), ResponseHeaders: resp.Header.Clone(), siwcUsageLedger: siwcHTTPUsageLedger(resp, account)}
		if slug, ok := c.Get("openai_siwc_upstream_model"); ok {
			if value, ok := slug.(string); ok {
				result.UpstreamModel = value
			}
		}
		c.Set("openai_siwc_measured_usage", true)
	}
	err := s.finishOpenAISiwcError(ctx, c, account, resp, failure, protocol, false)
	return result, err
}

func (s *OpenAIGatewayService) finishOpenAISiwcError(ctx context.Context, c *gin.Context, account *Account, resp *http.Response, cause error, protocol string, outputStarted bool) error {
	if errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) {
		return cause
	}
	var failure *OpenAISiwcProtocolError
	if !errors.As(cause, &failure) {
		status := infraerrors.Code(cause)
		if status < 400 || status > 599 {
			status = 502
		}
		failure = &OpenAISiwcProtocolError{StatusCode: status, Type: "upstream_error", Code: infraerrors.Reason(cause), Message: truncateString(redactOpsSensitiveText(sanitizeUpstreamErrorMessage(cause.Error())), 1024), Retryable: status == 503}
	}
	if account != nil {
		for _, key := range []string{"access_token", "refresh_token", "id_token", "client_secret"} {
			if secret := account.GetCredential(key); secret != "" {
				failure.Message = strings.ReplaceAll(failure.Message, secret, "[REDACTED]")
			}
		}
	}
	if failure.RequestID == "" && resp != nil {
		failure.RequestID = resp.Header.Get("x-request-id")
	}
	if c != nil {
		message, kind := failure.Message, "http_error"
		if IsOpenAISiwcEligibilityError(failure) {
			message, kind = siwcNotEligibleCode, "siwc_eligibility"
			c.Set(siwcEligibilityErrorContextKey, failure)
			MarkResponseCommitted(c)
			c.Set(OpsUpstreamErrorDetailKey, "")
			MarkOpsStreamErrorValue(c, OpsStreamError{ErrType: failure.Type, Code: failure.Code, Message: message, IntendedStatus: failure.StatusCode, RequestScoped: true})
		}
		setOpsUpstreamError(c, failure.StatusCode, message, "")
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{Platform: account.Platform, AccountID: account.ID, AccountName: account.Name, UpstreamStatusCode: failure.StatusCode, UpstreamRequestID: failure.RequestID, Kind: kind, Message: message})
	}
	s.pauseOpenAISiwcUsageLimit(ctx, account, failure)
	body := siwcErrorJSON(failure)
	measured := false
	if c != nil {
		value, _ := c.Get("openai_siwc_measured_usage")
		measured, _ = value.(bool)
	}
	if failure.Retryable && !strings.HasPrefix(failure.Code, "OPENAI_SIWC_") && !outputStarted && !measured && c != nil && !c.Writer.Written() {
		var header http.Header
		if resp != nil {
			header = resp.Header
		}
		failover := newOpenAIUpstreamFailoverError(failure.StatusCode, header, body, failure.Message, true)
		failover.Cause = failure
		failover.SameAccountRetryMax = 1
		failover.SameAccountRetryDelay = 250 * time.Millisecond
		return failover
	}
	if c == nil {
		return failure
	}
	if failure.RequestID != "" && !c.Writer.Written() {
		c.Header("x-request-id", failure.RequestID)
	}
	if outputStarted || c.Writer.Written() {
		if protocol == "messages" || protocol == "responses" {
			var envelope map[string]any
			_ = json.Unmarshal(body, &envelope)
			envelope["type"] = "error"
			body, _ = json.Marshal(envelope)
			_, _ = fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", body)
		} else {
			_, _ = fmt.Fprintf(c.Writer, "data: %s\n\n", body)
		}
		c.Writer.Flush()
	} else {
		if protocol == "messages" {
			var envelope map[string]any
			_ = json.Unmarshal(body, &envelope)
			envelope["type"] = "error"
			body, _ = json.Marshal(envelope)
		}
		c.Writer.Header().Set("Content-Type", "application/json")
		c.Data(failure.StatusCode, "application/json", body)
	}
	return failure
}

func (s *OpenAIGatewayService) pauseOpenAISiwcUsageLimit(ctx context.Context, account *Account, failure *OpenAISiwcProtocolError) {
	if account == nil || !account.IsOpenAISiwc() || failure == nil || failure.StatusCode != 429 || failure.Code != "subscription_sharing_usage_limit_exceeded" {
		return
	}
	// This is an explicitly local retry pause, not an official quota reset.
	until := time.Now().Add(time.Minute)
	account.TempUnschedulableUntil = &until
	account.TempUnschedulableReason = "siwc_local_usage_retry_pause"
	if s.accountRepo != nil {
		_ = s.accountRepo.SetTempUnschedulable(ctx, account.ID, until, account.TempUnschedulableReason)
	}
	if s.rateLimitService != nil && s.rateLimitService.tempUnschedCache != nil {
		_ = s.rateLimitService.tempUnschedCache.SetTempUnsched(ctx, account.ID, &TempUnschedState{UntilUnix: until.Unix(), StatusCode: 429, Source: "siwc_local_usage_retry_pause", Scope: "account"})
	}
}

// handleOpenAISiwcResponse uses one strict event reader and the existing public
// protocol converters. It never calls Codex error recovery, credential mutation,
// or generic cross-provider replay.
func (s *OpenAIGatewayService) handleOpenAISiwcResponse(ctx context.Context, resp *http.Response, c *gin.Context, account *Account, protocol string, clientStream bool, originalModel, billingModel, upstreamModel string, startTime time.Time) (*OpenAIForwardResult, error) {
	beginOpenAIStreamAttemptOutput(c)
	result := &OpenAIForwardResult{Model: originalModel, BillingModel: billingModel, UpstreamModel: upstreamModel, Stream: clientStream, siwcUsageLedger: siwcHTTPUsageLedger(resp, account)}
	if value, ok := c.Get("openai_siwc_upstream_model"); ok {
		if slug, ok := value.(string); ok {
			result.UpstreamModel = slug
		}
	}
	if resp == nil {
		return nil, s.finishOpenAISiwcError(ctx, c, account, nil, siwcStreamProtocolError("SIWC upstream response is missing"), protocol, false)
	}
	result.RequestID = resp.Header.Get("x-request-id")
	result.UpstreamHeaders = resp.Header.Clone()
	result.ResponseHeaders = resp.Header.Clone()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, s.finishOpenAISiwcError(ctx, c, account, resp, siwcStreamProtocolError("SIWC upstream returned an unexpected HTTP status"), protocol, false)
	}
	if err := ValidateOpenAISiwcSSEContentType(resp.Header); err != nil {
		return nil, s.finishOpenAISiwcError(ctx, c, account, resp, err, protocol, false)
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	acc := apicompat.NewBufferedResponseAccumulator()
	doneItems := newResponsesStreamOutputItems()
	bufferedCustomTypes := map[string]bool{}
	chatState := apicompat.NewResponsesEventToChatState()
	chatState.Model = originalModel
	chatState.IncludeUsage = true
	chatTools := map[int]*apicompat.ResponsesOutput{}
	streamedTools := map[int]bool{}
	sawText := false
	messagesState := apicompat.NewResponsesEventToAnthropicState()
	messagesCustom := &siwcMessagesCustomStream{}
	messagesState.Model = originalModel
	started := false
	write := func(sse string) error {
		if sse == "" {
			return nil
		}
		if !started {
			c.Header("Content-Type", "text/event-stream")
			c.Header("Cache-Control", "no-cache")
			c.Header("X-Accel-Buffering", "no")
			if result.RequestID != "" {
				c.Header("x-request-id", result.RequestID)
			}
			started = true
		}
		if _, err := io.WriteString(c.Writer, sse); err != nil {
			result.ClientDisconnect = true
			return err
		}
		c.Writer.Flush()
		return nil
	}
	maxFrameBytes := defaultMaxLineSize
	if s.cfg != nil && s.cfg.Gateway.MaxLineSize > 0 {
		maxFrameBytes = s.cfg.Gateway.MaxLineSize
	}
	tracker := streamResponseTiming(resp, startTime)
	readCtx, cancelRead := context.WithCancelCause(ctx)
	defer cancelRead(nil)
	var idleTimer *time.Timer
	if s.cfg != nil && s.cfg.Gateway.StreamDataIntervalTimeout > 0 {
		idleTimer = time.AfterFunc(time.Duration(s.cfg.Gateway.StreamDataIntervalTimeout)*time.Second, func() { cancelRead(siwcStreamProtocolError("SIWC upstream data interval timeout")) })
		defer idleTimer.Stop()
	}
	var bufferedBytes int64
	terminal, readErr := ReadOpenAISiwcSSE(readCtx, resp.Body, maxFrameBytes, func(payload []byte) error {
		if idleTimer != nil {
			idleTimer.Reset(time.Duration(s.cfg.Gateway.StreamDataIntervalTimeout) * time.Second)
		}
		if !clientStream {
			bufferedBytes += int64(len(payload))
			if bufferedBytes > resolveUpstreamResponseReadLimit(s.cfg) {
				return siwcStreamProtocolError("SIWC buffered response exceeds the configured limit")
			}
		}
		var event apicompat.ResponsesStreamEvent
		if err := json.Unmarshal(payload, &event); err != nil {
			return siwcStreamProtocolError("SIWC event has invalid Responses fields")
		}
		s.parseSSEUsageBytesWithType(payload, event.Type, &result.Usage)
		observer.ObserveOpenAI(payload, event.Type)
		if event.Response != nil && event.Response.ID != "" {
			result.ResponseID = event.Response.ID
		}
		if !clientStream {
			if event.Item != nil && event.Item.Type == "custom_tool_call" {
				bufferedCustomTypes[event.Item.CallID] = true
			}
			doneItems.Observe(payload)
			acc.ProcessEvent(&event)
			return nil
		}
		if event.Type == "response.output_text.delta" && event.Delta != "" || event.Type == "response.output_item.added" && event.Item != nil && (event.Item.Type == "function_call" || event.Item.Type == "custom_tool_call") {
			first, stream := tracker.RecordOutputAt(time.Now())
			result.FirstTokenMs = first
			result.StreamFirstEventMs = stream
		}
		conversionEvents := []apicompat.ResponsesStreamEvent{}
		if event.Type == "response.output_text.delta" && event.Delta != "" {
			sawText = true
		}
		if event.Type == "response.output_item.added" && event.Item != nil {
			streamedTools[event.OutputIndex] = true
		}
		if protocol != "responses" && event.Type == "response.completed" && event.Response != nil {
			for idx := range event.Response.Output {
				item := &event.Response.Output[idx]
				if (item.Type == "function_call" || item.Type == "custom_tool_call") && !streamedTools[idx] {
					conversionEvents = append(conversionEvents, apicompat.ResponsesStreamEvent{Type: "response.output_item.added", OutputIndex: idx, Item: item})
					doneType := "response.function_call_arguments.done"
					if item.Type == "custom_tool_call" {
						doneType = "response.custom_tool_call_input.done"
					}
					conversionEvents = append(conversionEvents, apicompat.ResponsesStreamEvent{Type: doneType, OutputIndex: idx, Arguments: item.Arguments, Input: item.Input}, apicompat.ResponsesStreamEvent{Type: "response.output_item.done", OutputIndex: idx, Item: item})
				}
				if item.Type == "message" && !sawText {
					for _, part := range item.Content {
						if part.Type == "output_text" && part.Text != "" {
							conversionEvents = append(conversionEvents, apicompat.ResponsesStreamEvent{Type: "response.output_text.delta", OutputIndex: idx, Delta: part.Text})
						}
					}
				}
			}
		}
		conversionEvents = append(conversionEvents, event)
		for _, convertedEvent := range conversionEvents {
			switch protocol {
			case "chat":
				if convertedEvent.Type == "response.output_item.added" && convertedEvent.Item != nil {
					chatTools[chatState.NextToolCallIndex] = convertedEvent.Item
				}
				for _, chunk := range apicompat.ResponsesEventToChatChunks(&convertedEvent, chatState) {
					sse, err := siwcChatChunkSSE(chunk, chatTools)
					if err != nil {
						return err
					}
					if err = write(sse); err != nil {
						return err
					}
				}
			case "messages":
				lowered, err := messagesCustom.Lower(convertedEvent)
				if err != nil {
					return err
				}
				for _, loweredEvent := range lowered {
					for _, converted := range apicompat.ResponsesEventToAnthropicEvents(&loweredEvent, messagesState) {
						sse, err := siwcMessagesEventSSE(converted, &loweredEvent)
						if err != nil {
							return err
						}
						if err = write(sse); err != nil {
							return err
						}
					}
				}
			default:
				if originalModel != result.UpstreamModel {
					for _, path := range []string{"model", "response.model"} {
						if gjson.GetBytes(payload, path).Type == gjson.String {
							var err error
							payload, err = sjson.SetBytes(payload, path, originalModel)
							if err != nil {
								return err
							}
						}
					}
				}
				var compact bytes.Buffer
				if err := json.Compact(&compact, payload); err != nil {
					return siwcStreamProtocolError("SIWC event is not valid JSON")
				}
				return write(fmt.Sprintf("event: %s\ndata: %s\n\n", event.Type, compact.Bytes()))
			}
		}
		return nil
	})
	result.Duration = time.Since(startTime)
	result.FirstByteMs = tracker.Value()
	result.UpstreamResponseModel = observedUpstreamResponseModel(c)
	result.UpstreamResponseModelConflict = observedUpstreamResponseModelConflict(c)
	result.UpstreamResponseServiceTier = observedUpstreamResponseServiceTier(c)
	if readErr != nil {
		if cause := context.Cause(readCtx); cause != nil && ctx.Err() == nil {
			readErr = cause
		}
		var failure *OpenAISiwcProtocolError
		if errors.As(readErr, &failure) {
			if failure.Usage != nil {
				result.Usage = *failure.Usage
			}
			if failure.ResponseID != "" {
				result.ResponseID = failure.ResponseID
			}
		}
		result.UpstreamError = true
		result.UpstreamErrorCause = readErr
		result.UpstreamTerminalEvent = gjson.GetBytes(terminal, "type").String()
		result.BillableFailure = openAIUsageHasTokens(&result.Usage) || failure != nil && failure.Usage != nil
		c.Set("openai_siwc_measured_usage", result.BillableFailure)
		if result.ClientDisconnect || errors.Is(readErr, context.Canceled) || errors.Is(readErr, context.DeadlineExceeded) {
			return result, readErr
		}
		failureErr := s.finishOpenAISiwcError(ctx, c, account, resp, asSiwcProtocolError(readErr), protocol, started)
		if !started && !result.BillableFailure {
			var retry *UpstreamFailoverError
			if errors.As(failureErr, &retry) {
				return nil, failureErr
			}
		}
		return result, failureErr
	}
	result.StreamCompleted = true
	result.UpstreamTerminalEvent = "response.completed"
	if clientStream {
		if protocol == "chat" {
			if err := write("data: [DONE]\n\n"); err != nil {
				return result, err
			}
		}
		logOpenAISuccessMissingUsage(ctx, c, account, resp, &result.Usage, "response.completed", false)
		return result, nil
	}
	originalOutputEmpty := len(gjson.GetBytes(terminal, "response.output").Array()) == 0
	terminal, _ = normalizeResponsesStreamingTerminalOutput(terminal, acc, doneItems, nil)
	var event apicompat.ResponsesStreamEvent
	if err := json.Unmarshal(terminal, &event); err != nil || event.Response == nil {
		return result, s.finishOpenAISiwcError(ctx, c, account, resp, siwcStreamProtocolError("SIWC completed response is missing"), protocol, false)
	}
	acc.SupplementResponseOutput(event.Response)
	if originalOutputEmpty && !doneItems.HasItems() {
		changed := false
		for i := range event.Response.Output {
			item := &event.Response.Output[i]
			if item.Type == "function_call" && bufferedCustomTypes[item.CallID] {
				item.Type = "custom_tool_call"
				item.Input = item.Arguments
				item.Arguments = ""
				changed = true
			}
		}
		if changed {
			if output, err := json.Marshal(event.Response.Output); err == nil {
				terminal, _ = sjson.SetRawBytes(terminal, "response.output", output)
			}
		}
	}
	event.Response.RenderCustomToolCalls = true
	var output []byte
	var err error
	switch protocol {
	case "chat":
		output, err = json.Marshal(apicompat.ResponsesToChatCompletions(event.Response, originalModel))
		if err == nil {
			output, err = restoreSiwcChatBufferedTools(output, event.Response)
		}
	case "messages":
		output, err = json.Marshal(apicompat.ResponsesToAnthropic(event.Response, originalModel))
		if err == nil {
			output, err = restoreSiwcMessagesBufferedTools(output, event.Response)
		}
	default:
		// Preserve native fields that are outside the compatibility structs.
		output = []byte(gjson.GetBytes(terminal, "response").Raw)
		if len(gjson.GetBytes(output, "output").Array()) == 0 {
			if rebuilt, marshalErr := json.Marshal(event.Response.Output); marshalErr == nil {
				output, _ = sjson.SetRawBytes(output, "output", rebuilt)
			}
		}
		output, _ = sjson.SetBytes(output, "model", originalModel)
	}
	if err != nil {
		return result, err
	}
	if result.RequestID != "" {
		c.Header("x-request-id", result.RequestID)
	}
	c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.Data(http.StatusOK, "application/json; charset=utf-8", output)
	logOpenAISuccessMissingUsage(ctx, c, account, resp, &result.Usage, "response.completed", false)
	return result, nil
}

func auditSiwcIgnoredParameters(c *gin.Context, account *Account) {
	if c == nil {
		return
	}
	value, ok := c.Get("openai_siwc_ignored_parameters")
	if !ok {
		return
	}
	names, _ := value.([]string)
	logger.L().Info("SIWC compatibility parameters omitted", zap.Int64("account_id", account.ID), zap.Strings("parameter_names", names))
}
