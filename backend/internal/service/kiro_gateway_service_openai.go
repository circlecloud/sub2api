package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/gin-gonic/gin"
)

// ForwardAsChatCompletions accepts an OpenAI Chat Completions API request body,
// converts it through the CC → Responses → Anthropic → Kiro pipeline, forwards
// to the Kiro upstream, and converts the response back to Chat Completions format.
func (s *KiroGatewayService) ForwardAsChatCompletions(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	parsed *ParsedRequest,
) (*ForwardResult, error) {
	startTime := time.Now()

	// 1. Parse Chat Completions request
	var ccReq apicompat.ChatCompletionsRequest
	if err := json.Unmarshal(body, &ccReq); err != nil {
		writeGatewayCCError(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return nil, fmt.Errorf("parse chat completions request: %w", err)
	}
	originalModel := kiroOpenAIOriginalModel(ccReq.Model, parsed)
	clientStream := ccReq.Stream
	includeUsage := ccReq.StreamOptions != nil && ccReq.StreamOptions.IncludeUsage

	// 2. Convert CC → Responses → Anthropic (chained conversion)
	responsesReq, err := apicompat.ChatCompletionsToResponses(&ccReq)
	if err != nil {
		writeGatewayCCError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, fmt.Errorf("convert chat completions to responses: %w", err)
	}
	anthropicReq, err := apicompat.ResponsesToAnthropicRequest(responsesReq)
	if err != nil {
		writeGatewayCCError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, fmt.Errorf("convert responses to anthropic: %w", err)
	}

	// 3. Marshal to kiro.AnthropicRequest
	anthropicJSON, err := json.Marshal(anthropicReq)
	if err != nil {
		writeGatewayCCError(c, http.StatusInternalServerError, "server_error", "Failed to marshal anthropic request")
		return nil, fmt.Errorf("marshal anthropic request: %w", err)
	}
	var kiroReq kiro.AnthropicRequest
	if err := json.Unmarshal(anthropicJSON, &kiroReq); err != nil {
		writeGatewayCCError(c, http.StatusInternalServerError, "server_error", "Failed to parse kiro request")
		return nil, fmt.Errorf("unmarshal kiro request: %w", err)
	}

	kiro.FoldToolResultTrailingImages(&kiroReq)

	// 4. Model validation and mapping
	requestModel := strings.TrimSpace(kiroReq.Model)
	if requestModel == "" {
		requestModel = originalModel
	}
	mappedModel, supported := s.settingService.KiroResolveSupportedModel(ctx, account, requestModel)
	contextWindow := s.resolveKiroContextWindow(ctx, requestModel, mappedModel)
	if !supported {
		return nil, &UpstreamFailoverError{
			Origin:                 GatewayFailureOriginLocal,
			StatusCode:             http.StatusPaymentRequired,
			ResponseBody:           []byte("kiro subscription does not support requested model"),
			RetryableOnSameAccount: false,
			Phase:                  "model_selection",
		}
	}

	// 5. Translate to Kiro payload
	payload, err := kiro.TranslateAnthropicRequestWithOptions(kiroReq, mappedModel, s.kiroTranslateOptions(ctx))
	if err != nil {
		writeGatewayCCError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, fmt.Errorf("translate anthropic request: %w", err)
	}

	// 6. Get access token
	accessToken, err := s.getAccessToken(ctx, account)
	if err != nil {
		recordKiroLocalRejection(c, "kiro access token unavailable: "+err.Error())
		writeGatewayCCError(c, http.StatusBadGateway, "server_error", "Failed to get access token")
		return nil, fmt.Errorf("get access token: %w", err)
	}

	// 7. Build request options
	requestOptions := s.buildKiroRequestOptions(ctx, account)

	// 8. Send request to Kiro upstream
	client, err := s.upstreamClientForAccount(ctx, account, requestOptions)
	if err != nil {
		return nil, s.handleKiroClientError(ctx, c, account, err, false, GatewayFailureOriginLocal)
	}
	upstreamStart := time.Now()
	clientResp, err := client.DoWithOptions(ctx, accessToken, payload, requestOptions)
	if err != nil {
		return nil, s.handleKiroClientError(ctx, c, account, err, false, GatewayFailureOriginUpstream)
	}
	if clientResp == nil || clientResp.Response == nil {
		return nil, &UpstreamFailoverError{
			Origin:                 GatewayFailureOriginUpstream,
			StatusCode:             http.StatusBadGateway,
			RetryableOnSameAccount: true,
			Phase:                  "response_header",
		}
	}
	firstByteTracker := trackResponseFirstByte(clientResp.Response, upstreamStart)
	defer clientResp.Response.Body.Close()
	contextUsage := s.contextUsageSession(ctx, c)
	cachedContext := contextUsage.cachedContext(ctx)

	// 9. Handle response
	reasoningEffort := extractCCReasoningEffortFromBody(body)
	var result *ForwardResult

	if clientStream {
		result, err = s.handleKiroCCStreaming(clientResp, c, account, originalModel, mappedModel, reasoningEffort, startTime, includeUsage, contextWindow, cachedContext)
	} else {
		result, err = s.handleKiroCCBuffered(clientResp, c, account, originalModel, mappedModel, reasoningEffort, startTime, contextWindow, cachedContext)
	}
	if err != nil {
		return nil, err
	}
	result.FirstByteMs = firstByteTracker.Value()
	result.ResponseHeaders = clientResp.Response.Header.Clone()

	// 10. Use the per-request meteringEvent usage reported by Kiro.
	result.UpstreamUsage = kiroMeteringUpstreamUsageMetric(ctx, s.settingService, result.CreditCost)
	if result.UpstreamUsage != nil {
		result.CreditCost = &result.UpstreamUsage.Quantity
	} else {
		result.CreditCost = nil
	}
	contextUsage.remember(ctx, c, result)

	return result, nil
}

func ensureKiroResponsesAnthropicMessagesForOrphanFunctionOutput(req *apicompat.ResponsesRequest, anthropicReq *apicompat.AnthropicRequest) {
	if req == nil || anthropicReq == nil || len(anthropicReq.Messages) > 0 {
		return
	}
	var items []apicompat.ResponsesInputItem
	if err := json.Unmarshal(req.Input, &items); err != nil {
		return
	}
	for _, item := range items {
		if strings.TrimSpace(item.Type) != "function_call_output" || strings.TrimSpace(item.CallID) != "" {
			continue
		}
		outputContent := item.Output
		if outputContent == "" {
			outputContent = "(empty)"
		}
		contentJSON, err := json.Marshal(outputContent)
		if err != nil {
			return
		}
		blockJSON, err := json.Marshal([]apicompat.AnthropicContentBlock{{
			Type:    "tool_result",
			Content: contentJSON,
		}})
		if err != nil {
			return
		}
		anthropicReq.Messages = []apicompat.AnthropicMessage{{
			Role:    "user",
			Content: blockJSON,
		}}
		return
	}
}

// ForwardAsResponses accepts an OpenAI Responses API request body, converts it
// through the Responses → Anthropic → Kiro pipeline, forwards to the Kiro
// upstream, and converts the response back to Responses format.
func (s *KiroGatewayService) ForwardAsResponses(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	parsed *ParsedRequest,
) (*ForwardResult, error) {
	startTime := time.Now()

	// 1. Parse Responses request
	var responsesReq apicompat.ResponsesRequest
	if err := json.Unmarshal(body, &responsesReq); err != nil {
		writeResponsesError(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return nil, fmt.Errorf("parse responses request: %w", err)
	}
	originalModel := kiroOpenAIOriginalModel(responsesReq.Model, parsed)
	clientStream := responsesReq.Stream
	apicompat.NormalizeResponsesRequestForKiroCompat(&responsesReq)

	// 2. Convert Responses → Anthropic
	anthropicReq, err := apicompat.ResponsesToAnthropicRequest(&responsesReq)
	if err != nil {
		writeResponsesError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, fmt.Errorf("convert responses to anthropic: %w", err)
	}
	ensureKiroResponsesAnthropicMessagesForOrphanFunctionOutput(&responsesReq, anthropicReq)

	// 3. Marshal to kiro.AnthropicRequest
	anthropicJSON, err := json.Marshal(anthropicReq)
	if err != nil {
		writeResponsesError(c, http.StatusInternalServerError, "server_error", "Failed to marshal anthropic request")
		return nil, fmt.Errorf("marshal anthropic request: %w", err)
	}
	var kiroReq kiro.AnthropicRequest
	if err := json.Unmarshal(anthropicJSON, &kiroReq); err != nil {
		writeResponsesError(c, http.StatusInternalServerError, "server_error", "Failed to parse kiro request")
		return nil, fmt.Errorf("unmarshal kiro request: %w", err)
	}

	kiro.FoldToolResultTrailingImages(&kiroReq)

	// 4. Model validation and mapping
	requestModel := strings.TrimSpace(kiroReq.Model)
	if requestModel == "" {
		requestModel = originalModel
	}
	mappedModel, supported := s.settingService.KiroResolveSupportedModel(ctx, account, requestModel)
	contextWindow := s.resolveKiroContextWindow(ctx, requestModel, mappedModel)
	if !supported {
		return nil, &UpstreamFailoverError{
			Origin:                 GatewayFailureOriginLocal,
			StatusCode:             http.StatusPaymentRequired,
			ResponseBody:           []byte("kiro subscription does not support requested model"),
			RetryableOnSameAccount: false,
			Phase:                  "model_selection",
		}
	}

	// 5. Translate to Kiro payload
	payload, err := kiro.TranslateAnthropicRequestWithOptions(kiroReq, mappedModel, s.kiroTranslateOptions(ctx))
	if err != nil {
		writeResponsesError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, fmt.Errorf("translate anthropic request: %w", err)
	}

	// 6. Get access token
	accessToken, err := s.getAccessToken(ctx, account)
	if err != nil {
		recordKiroLocalRejection(c, "kiro access token unavailable: "+err.Error())
		writeResponsesError(c, http.StatusBadGateway, "server_error", "Failed to get access token")
		return nil, fmt.Errorf("get access token: %w", err)
	}

	// 7. Build request options
	requestOptions := s.buildKiroRequestOptions(ctx, account)

	// 8. Send request to Kiro upstream
	client, err := s.upstreamClientForAccount(ctx, account, requestOptions)
	if err != nil {
		return nil, s.handleKiroClientError(ctx, c, account, err, false, GatewayFailureOriginLocal)
	}
	upstreamStart := time.Now()
	clientResp, err := client.DoWithOptions(ctx, accessToken, payload, requestOptions)
	if err != nil {
		return nil, s.handleKiroClientError(ctx, c, account, err, false, GatewayFailureOriginUpstream)
	}
	if clientResp == nil || clientResp.Response == nil {
		return nil, &UpstreamFailoverError{
			Origin:                 GatewayFailureOriginUpstream,
			StatusCode:             http.StatusBadGateway,
			RetryableOnSameAccount: true,
			Phase:                  "response_header",
		}
	}
	firstByteTracker := trackResponseFirstByte(clientResp.Response, upstreamStart)
	defer clientResp.Response.Body.Close()
	contextUsage := s.contextUsageSession(ctx, c)
	cachedContext := contextUsage.cachedContext(ctx)

	// 9. Handle response
	reasoningEffort := ExtractResponsesReasoningEffortFromBody(body)
	var result *ForwardResult

	if clientStream {
		result, err = s.handleKiroResponsesStreaming(clientResp, c, account, originalModel, mappedModel, reasoningEffort, startTime, contextWindow, cachedContext)
	} else {
		result, err = s.handleKiroResponsesBuffered(clientResp, c, account, originalModel, mappedModel, reasoningEffort, startTime, contextWindow, cachedContext)
	}
	if err != nil {
		return nil, err
	}
	result.FirstByteMs = firstByteTracker.Value()
	result.ResponseHeaders = clientResp.Response.Header.Clone()

	// 10. Use the per-request meteringEvent usage reported by Kiro.
	result.UpstreamUsage = kiroMeteringUpstreamUsageMetric(ctx, s.settingService, result.CreditCost)
	if result.UpstreamUsage != nil {
		result.CreditCost = &result.UpstreamUsage.Quantity
	} else {
		result.CreditCost = nil
	}
	contextUsage.remember(ctx, c, result)

	return result, nil
}

func kiroOpenAIOriginalModel(fallback string, parsed *ParsedRequest) string {
	if parsed != nil {
		if model := strings.TrimSpace(parsed.Model); model != "" {
			return model
		}
	}
	return fallback
}

// recordKiroFirstOutput forwards the converter's first-token predicate (text,
// thinking or tool call) to the upstream timing tracker, so T-R and T-B share
// the tracker's request/first-byte base. RecordOutputAt keeps the first value.
func recordKiroFirstOutput(tracker *FirstByteTracker, conv *kiro.AnthropicStreamConverter) {
	if tracker == nil || conv == nil {
		return
	}
	if at := conv.FirstTokenAt(); !at.IsZero() {
		tracker.RecordOutputAt(at)
	}
}

func newKiroOpenAIStreamFailoverError(message string) *UpstreamFailoverError {
	message = strings.TrimSpace(message)
	if message == "" {
		message = "failed to parse Kiro event stream"
	}
	return &UpstreamFailoverError{
		Origin:                 GatewayFailureOriginUpstream,
		StatusCode:             http.StatusBadGateway,
		ResponseBody:           []byte(message),
		RetryableOnSameAccount: true,
		Phase:                  "first_token",
	}
}

// handleKiroCCStreaming reads Kiro event stream, converts through
// Kiro → Anthropic → Responses → CC pipeline, and writes CC SSE chunks.
func (s *KiroGatewayService) handleKiroCCStreaming(
	clientResp *kiro.ClientResponse,
	c *gin.Context,
	account *Account,
	originalModel string,
	mappedModel string,
	reasoningEffort *string,
	startTime time.Time,
	includeUsage bool,
	contextWindow KiroContextWindowResolution,
	cachedContext kiro.CachedContext,
) (*ForwardResult, error) {
	requestID := requestIDFromHeader(clientResp.Response.Header)

	// Write SSE headers
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)

	// Set up the Kiro → Anthropic converter
	conv := kiro.NewAnthropicStreamConverterAtWithContextWindow(originalModel, startTime, contextWindow.Window)
	conv.SetCachedContext(cachedContext)

	// Set up the Anthropic → Responses → CC state machines
	anthState := apicompat.NewAnthropicEventToResponsesState()
	anthState.Model = originalModel
	ccState := apicompat.NewResponsesEventToChatState()
	ccState.Model = originalModel
	ccState.IncludeUsage = includeUsage

	// Reuse the tracker installed on the response body so T-R and T-B share
	// the upstream request start and first-byte base.
	firstByteTracker := responseFirstByteTracker(clientResp.Response, startTime)
	var meteringCreditCost *float64
	var contextUsagePercentage *float64

	resultWithUsage := func() *ForwardResult {
		upstreamModel := ""
		if mappedModel != originalModel {
			upstreamModel = mappedModel
		}
		firstTokenMs, streamFirstEventMs := firstByteTracker.OutputLatencies()
		return &ForwardResult{
			RequestID:              requestID,
			Usage:                  kiroStreamConverterUsage(conv),
			Model:                  originalModel,
			UpstreamModel:          upstreamModel,
			ReasoningEffort:        reasoningEffort,
			Stream:                 true,
			Duration:               time.Since(startTime),
			FirstByteMs:            firstByteTracker.Value(),
			FirstTokenMs:           firstTokenMs,
			StreamFirstEventMs:     streamFirstEventMs,
			CreditCost:             meteringCreditCost,
			ContextUsagePercentage: contextUsagePercentage,
		}
	}
	// disconnectedResult is resultWithUsage for a client that went away before
	// the stream completed.
	disconnectedResult := func() *ForwardResult {
		result := resultWithUsage()
		result.ClientDisconnect = true
		return result
	}

	// processFrames converts Anthropic frames to CC chunks and writes them.
	processFrames := func(frames []kiro.AnthropicStreamFrame) (bool, error) {
		for _, frame := range frames {
			// Marshal frame.Data → unmarshal to AnthropicStreamEvent.
			var anthEvt apicompat.AnthropicStreamEvent
			frameJSON, err := json.Marshal(frame.Data)
			if err != nil {
				return false, err
			}
			if err := json.Unmarshal(frameJSON, &anthEvt); err != nil {
				return false, err
			}
			// Ensure the event type is set from the frame.
			if anthEvt.Type == "" {
				anthEvt.Type = frame.Event
			}

			// Chain: Anthropic event → Responses events → CC chunks.
			responsesEvents := apicompat.AnthropicEventToResponsesEvents(&anthEvt, anthState)
			for _, resEvt := range responsesEvents {
				ccChunks := apicompat.ResponsesEventToChatChunks(&resEvt, ccState)
				for _, chunk := range ccChunks {
					sse, err := apicompat.ChatChunkToSSE(chunk)
					if err != nil {
						return false, err
					}
					if _, err := fmt.Fprint(c.Writer, sse); err != nil {
						return true, nil // client disconnected
					}
				}
			}
		}
		c.Writer.Flush()
		return false, nil
	}

	// Process Begin frame.
	beginFrame := conv.Begin()
	clientDisconnected, err := processFrames([]kiro.AnthropicStreamFrame{beginFrame})
	if err != nil {
		s.recordKiroStreamError(c, account, err)
		return nil, newKiroOpenAIStreamFailoverError(err.Error())
	}
	if clientDisconnected {
		return disconnectedResult(), nil
	}

	// Read Kiro event stream
	streamBody := newKiroIdleTimeoutReadCloser(clientResp.Response.Body, s.kiroStreamIdleTimeout())
	defer func() { _ = streamBody.Close() }()
	decoder := kiro.NewEventStreamDecoder(streamBody)
	for {
		event, err := decoder.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			s.recordKiroStreamError(c, account, err)
			return nil, newKiroOpenAIStreamFailoverError("failed to parse Kiro event stream")
		}

		meteringCreditCost = addKiroMeteringCreditCost(meteringCreditCost, event)
		applyKiroResponsesStateCreditCost(anthState, meteringCreditCost)
		if event.ContextUsagePercentage != nil {
			contextUsagePercentage = cloneFloat64Ptr(event.ContextUsagePercentage)
		}
		applyKiroResponsesStateContextMetadata(anthState, contextWindow, event.ContextUsagePercentage)
		frames, err := conv.HandleEvent(event)
		if err != nil {
			s.recordKiroStreamError(c, account, err)
			return nil, newKiroOpenAIStreamFailoverError(err.Error())
		}
		recordKiroFirstOutput(firstByteTracker, conv)
		if len(frames) > 0 {
			clientDisconnected, err := processFrames(frames)
			if err != nil {
				s.recordKiroStreamError(c, account, err)
				return nil, newKiroOpenAIStreamFailoverError(err.Error())
			}
			if clientDisconnected {
				return disconnectedResult(), nil
			}
		}
	}

	// Finish: flush remaining frames from converter. The completed event is
	// produced from Finish's message_stop frame, so reasoning tokens go first.
	applyKiroResponsesStateReasoningTokens(anthState, conv.ThinkingTokens())
	finishFrames := conv.Finish()
	if len(finishFrames) > 0 {
		clientDisconnected, err := processFrames(finishFrames)
		if err != nil {
			s.recordKiroStreamError(c, account, err)
			return nil, newKiroOpenAIStreamFailoverError(err.Error())
		}
		if clientDisconnected {
			return disconnectedResult(), nil
		}
	}

	// Finalize both state machines. A failed write here means the client did
	// not receive the end of the stream.
	finalizeWriteFailed := false
	writeFinal := func(sse string) {
		if _, err := fmt.Fprint(c.Writer, sse); err != nil {
			finalizeWriteFailed = true
		}
	}
	finalResEvents := apicompat.FinalizeAnthropicResponsesStream(anthState)
	for _, resEvt := range finalResEvents {
		ccChunks := apicompat.ResponsesEventToChatChunks(&resEvt, ccState)
		for _, chunk := range ccChunks {
			sse, _ := apicompat.ChatChunkToSSE(chunk)
			writeFinal(sse)
		}
	}
	finalCCChunks := apicompat.FinalizeResponsesChatStream(ccState)
	for _, chunk := range finalCCChunks {
		sse, _ := apicompat.ChatChunkToSSE(chunk)
		writeFinal(sse)
	}

	// Write [DONE] marker
	writeFinal("data: [DONE]\n\n")
	c.Writer.Flush()

	if finalizeWriteFailed {
		return disconnectedResult(), nil
	}
	return resultWithUsage(), nil
}

// handleKiroCCBuffered reads all Kiro events, aggregates them into an Anthropic
// response, then converts through Anthropic → Responses → CC pipeline.
func (s *KiroGatewayService) handleKiroCCBuffered(
	clientResp *kiro.ClientResponse,
	c *gin.Context,
	account *Account,
	originalModel string,
	mappedModel string,
	reasoningEffort *string,
	startTime time.Time,
	contextWindow KiroContextWindowResolution,
	cachedContext kiro.CachedContext,
) (*ForwardResult, error) {
	requestID := requestIDFromHeader(clientResp.Response.Header)

	events, err := kiro.DecodeEventStream(clientResp.Response.Body)
	if err != nil {
		s.recordKiroStreamError(c, account, err)
		return nil, &UpstreamFailoverError{
			Origin:                 GatewayFailureOriginUpstream,
			StatusCode:             http.StatusBadGateway,
			ResponseBody:           []byte(err.Error()),
			RetryableOnSameAccount: true,
			Phase:                  "first_token",
		}
	}
	if len(events) == 0 {
		s.recordKiroStreamError(c, account, errKiroEmptyEventStream)
		return nil, &UpstreamFailoverError{
			Origin:                 GatewayFailureOriginUpstream,
			StatusCode:             http.StatusBadGateway,
			ResponseBody:           []byte(errKiroEmptyEventStream.Error()),
			RetryableOnSameAccount: true,
			Phase:                  "first_token",
		}
	}

	// Aggregate Kiro events into Anthropic response shape
	aggregate := kiro.AggregateAnthropicResponseWithContextWindow(originalModel, events, contextWindow.Window)
	applyKiroCachedContextSplit(&aggregate.Usage, cachedContext)

	// Build apicompat.AnthropicResponse from aggregate
	var anthResp apicompat.AnthropicResponse
	aggJSON, err := json.Marshal(aggregate)
	if err != nil {
		writeGatewayCCError(c, http.StatusInternalServerError, "server_error", "Failed to marshal aggregate response")
		return nil, fmt.Errorf("marshal aggregate: %w", err)
	}
	if err := json.Unmarshal(aggJSON, &anthResp); err != nil {
		writeGatewayCCError(c, http.StatusInternalServerError, "server_error", "Failed to parse aggregate response")
		return nil, fmt.Errorf("unmarshal anthropic response: %w", err)
	}

	// Chain: Anthropic → Responses → Chat Completions
	responsesResp := apicompat.AnthropicToResponsesResponse(&anthResp)
	contextUsagePercentage := lastKiroContextUsagePercentage(events)
	meteringCreditCost := kiroMeteringCreditCost(events)
	applyKiroResponsesUsageContextMetadata(responsesResp.Usage, contextWindow, contextUsagePercentage)
	applyKiroResponsesUsageCreditCost(responsesResp.Usage, meteringCreditCost)
	applyKiroResponsesUsageReasoningTokens(responsesResp.Usage, aggregate.Usage.ThinkingTokens)
	ccResp := apicompat.ResponsesToChatCompletions(responsesResp, originalModel)

	c.JSON(http.StatusOK, ccResp)

	upstreamModel := ""
	if mappedModel != originalModel {
		upstreamModel = mappedModel
	}
	return &ForwardResult{
		RequestID:              requestID,
		Usage:                  ClaudeUsage{InputTokens: aggregate.Usage.InputTokens, CacheReadInputTokens: aggregate.Usage.CacheReadInputTokens, OutputTokens: aggregate.Usage.OutputTokens, ThinkingTokens: aggregate.Usage.ThinkingTokens},
		Model:                  originalModel,
		UpstreamModel:          upstreamModel,
		ReasoningEffort:        reasoningEffort,
		Stream:                 false,
		Duration:               time.Since(startTime),
		CreditCost:             meteringCreditCost,
		ContextUsagePercentage: contextUsagePercentage,
	}, nil
}

// handleKiroResponsesStreaming reads Kiro event stream, converts through
// Kiro → Anthropic → Responses pipeline, and writes Responses SSE events.
func (s *KiroGatewayService) handleKiroResponsesStreaming(
	clientResp *kiro.ClientResponse,
	c *gin.Context,
	account *Account,
	originalModel string,
	mappedModel string,
	reasoningEffort *string,
	startTime time.Time,
	contextWindow KiroContextWindowResolution,
	cachedContext kiro.CachedContext,
) (*ForwardResult, error) {
	requestID := requestIDFromHeader(clientResp.Response.Header)

	// Write SSE headers
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)

	// Set up the Kiro → Anthropic converter
	conv := kiro.NewAnthropicStreamConverterAtWithContextWindow(originalModel, startTime, contextWindow.Window)
	conv.SetCachedContext(cachedContext)

	// Set up the Anthropic → Responses state machine
	anthState := apicompat.NewAnthropicEventToResponsesState()
	anthState.Model = originalModel

	// Reuse the tracker installed on the response body so T-R and T-B share
	// the upstream request start and first-byte base.
	firstByteTracker := responseFirstByteTracker(clientResp.Response, startTime)
	var meteringCreditCost *float64
	var contextUsagePercentage *float64

	resultWithUsage := func() *ForwardResult {
		upstreamModel := ""
		if mappedModel != originalModel {
			upstreamModel = mappedModel
		}
		firstTokenMs, streamFirstEventMs := firstByteTracker.OutputLatencies()
		return &ForwardResult{
			RequestID:              requestID,
			Usage:                  kiroStreamConverterUsage(conv),
			Model:                  originalModel,
			UpstreamModel:          upstreamModel,
			ReasoningEffort:        reasoningEffort,
			Stream:                 true,
			Duration:               time.Since(startTime),
			FirstByteMs:            firstByteTracker.Value(),
			FirstTokenMs:           firstTokenMs,
			StreamFirstEventMs:     streamFirstEventMs,
			CreditCost:             meteringCreditCost,
			ContextUsagePercentage: contextUsagePercentage,
		}
	}
	// disconnectedResult is resultWithUsage for a client that went away before
	// the stream completed.
	disconnectedResult := func() *ForwardResult {
		result := resultWithUsage()
		result.ClientDisconnect = true
		return result
	}

	// processFrames converts Anthropic frames to Responses SSE events and writes them.
	processFrames := func(frames []kiro.AnthropicStreamFrame) (bool, error) {
		for _, frame := range frames {
			// Marshal frame.Data → unmarshal to AnthropicStreamEvent.
			var anthEvt apicompat.AnthropicStreamEvent
			frameJSON, err := json.Marshal(frame.Data)
			if err != nil {
				return false, err
			}
			if err := json.Unmarshal(frameJSON, &anthEvt); err != nil {
				return false, err
			}
			if anthEvt.Type == "" {
				anthEvt.Type = frame.Event
			}

			// Chain: Anthropic event → Responses events.
			responsesEvents := apicompat.AnthropicEventToResponsesEvents(&anthEvt, anthState)
			for _, resEvt := range responsesEvents {
				sse, err := apicompat.ResponsesEventToSSE(resEvt)
				if err != nil {
					return false, err
				}
				if _, err := fmt.Fprint(c.Writer, sse); err != nil {
					return true, nil // client disconnected
				}
			}
		}
		if len(frames) > 0 {
			c.Writer.Flush()
		}
		return false, nil
	}

	// Process Begin frame.
	beginFrame := conv.Begin()
	clientDisconnected, err := processFrames([]kiro.AnthropicStreamFrame{beginFrame})
	if err != nil {
		s.recordKiroStreamError(c, account, err)
		return nil, newKiroOpenAIStreamFailoverError(err.Error())
	}
	if clientDisconnected {
		return disconnectedResult(), nil
	}

	// Read Kiro event stream
	streamBody := newKiroIdleTimeoutReadCloser(clientResp.Response.Body, s.kiroStreamIdleTimeout())
	defer func() { _ = streamBody.Close() }()
	decoder := kiro.NewEventStreamDecoder(streamBody)
	for {
		event, err := decoder.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			s.recordKiroStreamError(c, account, err)
			return nil, newKiroOpenAIStreamFailoverError("failed to parse Kiro event stream")
		}

		meteringCreditCost = addKiroMeteringCreditCost(meteringCreditCost, event)
		applyKiroResponsesStateCreditCost(anthState, meteringCreditCost)
		if event.ContextUsagePercentage != nil {
			contextUsagePercentage = cloneFloat64Ptr(event.ContextUsagePercentage)
		}
		applyKiroResponsesStateContextMetadata(anthState, contextWindow, event.ContextUsagePercentage)
		frames, err := conv.HandleEvent(event)
		if err != nil {
			s.recordKiroStreamError(c, account, err)
			return nil, newKiroOpenAIStreamFailoverError(err.Error())
		}
		recordKiroFirstOutput(firstByteTracker, conv)
		if len(frames) > 0 {
			clientDisconnected, err := processFrames(frames)
			if err != nil {
				s.recordKiroStreamError(c, account, err)
				return nil, newKiroOpenAIStreamFailoverError(err.Error())
			}
			if clientDisconnected {
				return disconnectedResult(), nil
			}
		}
	}

	// Finish: flush remaining frames from converter. The completed event is
	// produced from Finish's message_stop frame, so reasoning tokens go first.
	applyKiroResponsesStateReasoningTokens(anthState, conv.ThinkingTokens())
	finishFrames := conv.Finish()
	if len(finishFrames) > 0 {
		clientDisconnected, err := processFrames(finishFrames)
		if err != nil {
			s.recordKiroStreamError(c, account, err)
			return nil, newKiroOpenAIStreamFailoverError(err.Error())
		}
		if clientDisconnected {
			return disconnectedResult(), nil
		}
	}

	// Finalize the Anthropic → Responses state machine. A failed write here
	// means the client did not receive the end of the stream.
	finalizeWriteFailed := false
	if finalEvents := apicompat.FinalizeAnthropicResponsesStream(anthState); len(finalEvents) > 0 {
		for _, evt := range finalEvents {
			sse, err := apicompat.ResponsesEventToSSE(evt)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprint(c.Writer, sse); err != nil {
				finalizeWriteFailed = true
			}
		}
		c.Writer.Flush()
	}

	if finalizeWriteFailed {
		return disconnectedResult(), nil
	}
	return resultWithUsage(), nil
}

// handleKiroResponsesBuffered reads all Kiro events, aggregates them into an
// Anthropic response, then converts to Responses format.
func (s *KiroGatewayService) handleKiroResponsesBuffered(
	clientResp *kiro.ClientResponse,
	c *gin.Context,
	account *Account,
	originalModel string,
	mappedModel string,
	reasoningEffort *string,
	startTime time.Time,
	contextWindow KiroContextWindowResolution,
	cachedContext kiro.CachedContext,
) (*ForwardResult, error) {
	requestID := requestIDFromHeader(clientResp.Response.Header)

	events, err := kiro.DecodeEventStream(clientResp.Response.Body)
	if err != nil {
		s.recordKiroStreamError(c, account, err)
		return nil, &UpstreamFailoverError{
			Origin:                 GatewayFailureOriginUpstream,
			StatusCode:             http.StatusBadGateway,
			ResponseBody:           []byte(err.Error()),
			RetryableOnSameAccount: true,
			Phase:                  "first_token",
		}
	}
	if len(events) == 0 {
		s.recordKiroStreamError(c, account, errKiroEmptyEventStream)
		return nil, &UpstreamFailoverError{
			Origin:                 GatewayFailureOriginUpstream,
			StatusCode:             http.StatusBadGateway,
			ResponseBody:           []byte(errKiroEmptyEventStream.Error()),
			RetryableOnSameAccount: true,
			Phase:                  "first_token",
		}
	}

	// Aggregate Kiro events into Anthropic response shape
	aggregate := kiro.AggregateAnthropicResponseWithContextWindow(originalModel, events, contextWindow.Window)
	applyKiroCachedContextSplit(&aggregate.Usage, cachedContext)

	// Build apicompat.AnthropicResponse from aggregate
	var anthResp apicompat.AnthropicResponse
	aggJSON, err := json.Marshal(aggregate)
	if err != nil {
		writeResponsesError(c, http.StatusInternalServerError, "server_error", "Failed to marshal aggregate response")
		return nil, fmt.Errorf("marshal aggregate: %w", err)
	}
	if err := json.Unmarshal(aggJSON, &anthResp); err != nil {
		writeResponsesError(c, http.StatusInternalServerError, "server_error", "Failed to parse aggregate response")
		return nil, fmt.Errorf("unmarshal anthropic response: %w", err)
	}

	// Convert to Responses format
	responsesResp := apicompat.AnthropicToResponsesResponse(&anthResp)
	responsesResp.Model = originalModel
	contextUsagePercentage := lastKiroContextUsagePercentage(events)
	meteringCreditCost := kiroMeteringCreditCost(events)
	applyKiroResponsesUsageContextMetadata(responsesResp.Usage, contextWindow, contextUsagePercentage)
	applyKiroResponsesUsageCreditCost(responsesResp.Usage, meteringCreditCost)
	applyKiroResponsesUsageReasoningTokens(responsesResp.Usage, aggregate.Usage.ThinkingTokens)

	c.JSON(http.StatusOK, responsesResp)

	upstreamModel := ""
	if mappedModel != originalModel {
		upstreamModel = mappedModel
	}
	return &ForwardResult{
		RequestID:              requestID,
		Usage:                  ClaudeUsage{InputTokens: aggregate.Usage.InputTokens, CacheReadInputTokens: aggregate.Usage.CacheReadInputTokens, OutputTokens: aggregate.Usage.OutputTokens, ThinkingTokens: aggregate.Usage.ThinkingTokens},
		Model:                  originalModel,
		UpstreamModel:          upstreamModel,
		ReasoningEffort:        reasoningEffort,
		Stream:                 false,
		Duration:               time.Since(startTime),
		CreditCost:             meteringCreditCost,
		ContextUsagePercentage: contextUsagePercentage,
	}, nil
}
