package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
)

// openaiCCRawAllowedHeaders 是 CC 直转路径专用的客户端 header 透传白名单。
//
// **关键**：不能复用 openaiAllowedHeaders——后者含 Codex 客户端专属 header
// （originator / session_id / x-codex-turn-state / x-codex-turn-metadata / conversation_id），
// 这些在 ChatGPT OAuth 上游是必需的，但透传给 DeepSeek/Kimi/GLM 等第三方
// OpenAI 兼容上游会造成：
//   - 完全忽略（多数友好厂商）——隐性污染上游统计
//   - 400 "unknown parameter"（严格上游）——可见错误
//
// 这里仅放行通用 HTTP header；content-type / authorization / accept 由上下文
// 显式设置，不依赖透传。
//
// 参见决策记录：
// pensieve/short-term/maxims/dont-reuse-shared-headers-whitelist-across-different-upstream-trust-domains
var openaiCCRawAllowedHeaders = map[string]bool{
	"accept-language": true,
	"user-agent":      true,
}

// forwardAsRawChatCompletions 直转客户端的 Chat Completions 请求到上游
// `{base_url}/v1/chat/completions`，**不**做 CC↔Responses 协议转换。
//
// 适用场景：account.platform=openai && account.type=apikey && 上游已被探测确认
// 不支持 /v1/responses 端点（如 GLM/Qwen 等第三方 OpenAI 兼容上游）；CN 供应商
// 固定 chat_completions 协议也走此路径。
//
// 与 ForwardAsChatCompletions 的关键差异：
//
//   - 不调用 apicompat.ChatCompletionsToResponses，body 仅做模型 ID 改写
//   - 上游 URL 拼到 /v1/chat/completions 而非 /v1/responses
//   - 流式响应 SSE 直接透传给客户端（上游 chunk 已是 CC 格式）
//   - 非流式响应 JSON 直接透传，仅按需提取 usage
//   - 不应用 codex OAuth transform（APIKey 路径无 OAuth）
//   - 不注入 prompt_cache_key（OAuth 专属机制）
//
// 调用入口：openai_gateway_chat_completions.go::ForwardAsChatCompletions
// 在函数顶部按 openai_compat.ShouldUseResponsesAPI 分流。
func (s *OpenAIGatewayService) forwardAsRawChatCompletions(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	defaultMappedModel string,
) (*OpenAIForwardResult, error) {
	return s.forwardAsRawChatCompletionsWithImageIntent(ctx, c, account, body, defaultMappedModel)
}

func (s *OpenAIGatewayService) forwardAsRawChatCompletionsWithImageIntent(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	defaultMappedModel string,
	canonicalImageIntent ...bool,
) (*OpenAIForwardResult, error) {
	startTime := time.Now()

	// 1. Parse minimal fields needed for routing/billing
	originalModel := gjson.GetBytes(body, "model").String()
	if originalModel == "" {
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return nil, fmt.Errorf("missing model in request")
	}
	clientStream := gjson.GetBytes(body, "stream").Bool()
	ctx = s.EnsureOpenAIStreamFirstTokenRectifierContext(ctx, clientStream, 1, 1)

	// 2. Resolve model mapping (same as ForwardAsChatCompletions)
	billingModel := resolveOpenAIForwardModel(account, originalModel, defaultMappedModel)
	upstreamModel := normalizeOpenAIModelForUpstream(account, billingModel)
	if err := validateGPT61CompatRequest(body, upstreamModel); err != nil {
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	SetOpsUpstreamModel(c, upstreamModel)
	if !GroupAllowsImageGeneration(apiKeyGroup(getAPIKeyFromContext(c))) && isOpenAIImageGenerationModel(upstreamModel) {
		MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalFeatureGate)
		writeChatCompletionsError(c, http.StatusForbidden, "permission_error", ImageGenerationPermissionMessage())
		return nil, errors.New("image generation disabled for group")
	}
	grokCacheIdentity := ""
	if account.Platform == PlatformGrok {
		// Resolve before image bridging or other body rewrites so the fallback is
		// anchored to the client's stable conversation prefix.
		grokCacheIdentity = resolveGrokCacheIdentity(c, body, "", upstreamModel)
	}
	if openai.RequiresResponsesForToolCalls(upstreamModel) && (len(gjson.GetBytes(body, "tools").Array()) > 0 || len(gjson.GetBytes(body, "functions").Array()) > 0) {
		err := fmt.Errorf("%s requires Responses for tool calls; this account only supports Chat Completions", normalizeKnownOpenAICodexModel(upstreamModel))
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	reasoningEffort := extractOpenAIReasoningEffortFromBody(body, upstreamModel, billingModel, originalModel)
	// 国产模型默认 effort 补充：需要 mappedModel 判定，推迟到 billingModel 算出之后。
	reasoningEffort = ApplyThinkingEnabledFallback(reasoningEffort, body, billingModel)

	if openai.IsGPT6SolOrLunaModelSpelling(upstreamModel) &&
		(len(gjson.GetBytes(body, "tools").Array()) > 0 || len(gjson.GetBytes(body, "functions").Array()) > 0) &&
		(reasoningEffort == nil || *reasoningEffort != "none") {
		err := fmt.Errorf("model %s with reasoning tool calls requires Responses API", upstreamModel)
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}

	// 3. Rewrite model in body (no protocol conversion)
	upstreamBody := body
	if upstreamModel != originalModel {
		upstreamBody = ReplaceModelInBody(body, upstreamModel)
	}
	if normalizedBody, normalized := NormalizeGLMOpenAIReasoningEffort(upstreamBody, upstreamModel); normalized {
		upstreamBody = normalizedBody
		// Billing follows the GLM effort actually forwarded to the upstream.
		reasoningEffort = extractOpenAIReasoningEffortFromBody(upstreamBody, upstreamModel, billingModel, originalModel)
	}

	// 4. Apply OpenAI fast policy on the CC body
	updatedBody, policyErr := s.applyOpenAIFastPolicyToBody(ctx, account, upstreamModel, upstreamBody)
	if policyErr != nil {
		var blocked *OpenAIFastBlockedError
		if errors.As(policyErr, &blocked) {
			MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
			writeChatCompletionsError(c, http.StatusForbidden, "permission_error", blocked.Message)
		}
		return nil, policyErr
	}
	upstreamBody = updatedBody
	// Keep the final outbound tier separate from the observed response tier so
	// usage recording can apply the selected credential's response contract.
	serviceTier := extractOpenAIServiceTierFromBody(upstreamBody)
	if account.Platform == PlatformGrok {
		strippedBody, stripErr := stripRedundantGrokChatViewImageTool(upstreamBody)
		if stripErr != nil {
			return nil, fmt.Errorf("strip redundant Grok Chat view_image tool: %w", stripErr)
		}
		upstreamBody = strippedBody
	}

	// Grok Composer does not accept image_url parts directly, but Grok Build
	// can describe the images first. Bridge only this exact failure mode.
	token, tokenKind, err := s.getRequestCredential(ctx, c, account)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("account %d missing %s credential", account.ID, tokenKind)
	}

	var bridgeUsage OpenAIUsage
	if account.Platform == PlatformGrok {
		bridgedBody, usage, bridged, bridgeErr := s.bridgeGrokComposerImageInputs(ctx, c, account, upstreamBody, token)
		if bridgeErr != nil {
			var failoverErr *UpstreamFailoverError
			if !errors.As(bridgeErr, &failoverErr) && c != nil && c.Writer != nil && !c.Writer.Written() {
				writeChatCompletionsError(c, http.StatusBadGateway, "upstream_error", bridgeErr.Error())
			}
			return nil, bridgeErr
		}
		if bridged {
			upstreamBody = bridgedBody
			addOpenAIUsage(&bridgeUsage, usage)
		}
	}

	if clientStream {
		var usageErr error
		upstreamBody, usageErr = ensureOpenAIChatStreamUsage(upstreamBody)
		if usageErr != nil {
			return nil, fmt.Errorf("enable stream usage: %w", usageErr)
		}
	}
	if account.Platform == PlatformGrok {
		upstreamBody, err = stripGrokChatPromptCacheKey(upstreamBody)
		if err != nil {
			return nil, fmt.Errorf("remove Responses-only Grok prompt cache key: %w", err)
		}
		upstreamBody, err = normalizeGrokChatReasoningEffort(upstreamBody, upstreamModel)
		if err != nil {
			return nil, fmt.Errorf("normalize Grok chat reasoning effort: %w", err)
		}
		upstreamBody, err = sanitizeGrokUnsupportedFields(upstreamBody)
		if err != nil {
			return nil, fmt.Errorf("sanitize Grok unsupported fields: %w", err)
		}
	}
	upstreamBody = applyRawChatCompletionsReasoningCompatRequest(account, upstreamBody)
	upstreamBody = clampOllamaCloudUpstreamMaxTokens(account, upstreamBody)

	logger.L().Debug("openai chat_completions raw: forwarding without protocol conversion",
		zap.Int64("account_id", account.ID),
		zap.String("original_model", originalModel),
		zap.String("billing_model", billingModel),
		zap.String("upstream_model", upstreamModel),
		zap.Bool("stream", clientStream),
	)

	// 5. Build and send upstream request via the shared CC pipeline
	targetURL, err := s.rawChatCompletionsURL(account)
	if err != nil {
		return nil, err
	}
	upstreamBody, err = normalizeStrictChatDeveloperRoles(account, targetURL, upstreamBody)
	if err != nil {
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	SetActualOpenAIUpstreamEndpoint(c, grokChatRawEndpoint)
	customUA := account.GetOpenAIUserAgent()
	if customUA == "" && account.IsGrokOAuth() {
		customUA = defaultGrokUpstreamUserAgent()
	}
	resp, firstByteTracker, err := s.sendCCUpstreamRequest(ctx, c, account, targetURL, upstreamBody, clientStream, token, customUA, grokCacheIdentity)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	// 7. Handle error response with failover
	if resp.StatusCode >= 400 {
		respBody, upstreamMsg := s.readOpenAIUpstreamError(resp)
		if account.Platform == PlatformGrok {
			shouldFailover := s.shouldFailoverGrokUpstreamError(resp.StatusCode, respBody)
			kind := "http_error"
			if shouldFailover {
				kind = "failover"
			}
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: resp.StatusCode,
				UpstreamRequestID:  firstNonEmpty(resp.Header.Get("x-request-id"), resp.Header.Get("xai-request-id")),
				Kind:               kind,
				Message:            upstreamMsg,
			})
			if !ShouldRetryProxyPoolSwitchFailover(account, resp.StatusCode) {
				s.handleGrokAccountUpstreamError(withGrokTeamRateLimitModel(ctx, upstreamModel), account, resp.StatusCode, resp.Header, respBody)
			}
			if shouldFailover {
				retryable, retryDelay, retryDeadline, retryMax := grokSameAccountRetryMetadata(account, resp.StatusCode, respBody)
				return nil, &UpstreamFailoverError{
					Origin:                   GatewayFailureOriginUpstream,
					StatusCode:               resp.StatusCode,
					ResponseBody:             respBody,
					ResponseHeaders:          resp.Header.Clone(),
					RetryableOnSameAccount:   retryable && ShouldRetryFailoverOnSameAccount(account, resp.StatusCode),
					RequestScopedTransient:   retryable && resp.StatusCode == http.StatusTooManyRequests,
					SameAccountRetryDelay:    retryDelay,
					SameAccountRetryDeadline: retryDeadline,
					SameAccountRetryMax:      retryMax,
				}
			}
			return s.handleChatCompletionsErrorResponse(resp, c, account, billingModel)
		}
		if foErr := s.failoverOpenAIUpstreamHTTPError(ctx, c, account, resp, respBody, upstreamMsg, upstreamModel, canonicalImageIntent...); foErr != nil {
			return nil, foErr
		}
		return s.handleChatCompletionsErrorResponse(resp, c, account, billingModel)
	}

	if account.Platform == PlatformGrok {
		s.updateGrokUsageFromResponse(withGrokTeamRateLimitModel(ctx, upstreamModel), account, resp.Header, resp.StatusCode)
	}

	// 8. Forward response
	var result *OpenAIForwardResult
	var forwardErr error
	if clientStream {
		result, forwardErr = s.streamRawChatCompletions(
			ctx,
			c,
			resp,
			account,
			originalModel,
			billingModel,
			upstreamModel,
			reasoningEffort,
			serviceTier,
			startTime,
			len(body),
			openAIImageIntentBoundaryForAttempt(c, canonicalImageIntent...),
		)
	} else {
		result, forwardErr = s.bufferRawChatCompletions(c, resp, account, originalModel, billingModel, upstreamModel, reasoningEffort, serviceTier, startTime)
	}
	if result != nil {
		addOpenAIUsage(&result.Usage, bridgeUsage)
		result.UpstreamEndpoint = grokChatRawEndpoint
		result.FirstByteMs = firstByteTracker.Value()
	}
	return result, forwardErr
}

func (s *OpenAIGatewayService) rawChatCompletionsURL(account *Account) (string, error) {
	if account.Platform == PlatformGrok {
		targetURL, err := buildGrokChatCompletionsURL(account, s.cfg, s.settingService)
		if err != nil {
			return "", fmt.Errorf("invalid grok base_url: %w", err)
		}
		return targetURL, nil
	}

	return s.openAIChatCompletionsTargetURL(account)
}

// streamRawChatCompletions 透传上游 CC SSE 流到客户端，并提取 usage（包括
// 末尾 [DONE] 之前的 chunk 中的 usage 字段，按 OpenAI CC 协议）。
//
// usage 字段仅在客户端请求 stream_options.include_usage=true 时出现于上游响应中。
// 网关会对上游强制打开 include_usage 以保证计费完整，并原样向下游透传 usage，
// 让级联代理或下游计费系统也能拿到完整用量。
func (s *OpenAIGatewayService) streamRawChatCompletions(
	ctx context.Context,
	c *gin.Context,
	resp *http.Response,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	serviceTier *string,
	startTime time.Time,
	requestBodyLen int,
	imageIntent openAIImageIntentBoundary,
) (*OpenAIForwardResult, error) {
	beginOpenAIStreamAttemptOutput(c)
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	requestID := resp.Header.Get("x-request-id")
	initialResponseHeaders := resp.Header.Clone()
	writeStreamHeaders := s.newStreamHeaderWriter(c, resp.Header)
	rectifier, rectifierEnabled := getOpenAIStreamFirstTokenRectifier(ctx)
	// Reuse the attempt clock installed at the actual upstream request.
	firstByteTracker := streamResponseTiming(resp, startTime)
	startTime = firstByteTracker.start
	var streamFirstEventMs *int
	var firstEventGate *firstEventGate
	var firstEventCh <-chan time.Time
	var firstEventStoppedCh <-chan struct{}
	stopFirstEventGate := func() {
		if firstEventGate != nil {
			firstEventGate.Stop()
		}
	}
	if rectifierEnabled && rectifier.FirstTokenTimeout > 0 {
		firstEventGate = newFirstEventGate(rectifier.FirstTokenTimeout)
		firstEventCh = firstEventGate.C()
		firstEventStoppedCh = firstEventGate.Stopped()
		s.logOpenAIStreamFirstTokenRectifierEnabled(ctx, account, rectifier)
		defer stopFirstEventGate()
		resp.Body = wrapReadCloserOnFirstByte(resp.Body, stopFirstEventGate)
	}

	var usage OpenAIUsage
	var firstTokenMs *int
	clientDisconnected := false
	clientOutputStarted := false
	flushPending := false
	flushToClient := func() {
		if flushPending && !clientDisconnected && clientOutputStarted {
			c.Writer.Flush()
		}
		flushPending = false
	}
	upstreamReader := &flushBeforeUpstreamRead{r: resp.Body, flush: flushToClient}
	scanner := s.newUpstreamSSEScanner(s.filterUpstreamIDEEvents(ctx, upstreamReader, nil, false))
	pendingLines := make([]string, 0, 8)
	deferredErrorEventLines := make([]string, 0, 2)
	currentSSEEventType := ""
	refusalDetector := newOpenAIChatSilentRefusalDetector(requestBodyLen)
	var terminal openAIRawStreamTerminalState
	var streamFailoverErr *UpstreamFailoverError
	var streamTerminalErr error
	openAI429EffectHandled := false
	grokErrorHandled := false

	requestCanceled := func() bool {
		return c != nil && c.Request != nil && c.Request.Context().Err() != nil
	}
	writeLine := func(line string) {
		if clientDisconnected {
			return
		}
		if !clientOutputStarted && !refusalDetector.ShouldReleaseClientOutput() {
			pendingLines = append(pendingLines, line)
			return
		}
		if !clientOutputStarted {
			writeStreamHeaders()
			for _, pending := range pendingLines {
				if _, werr := c.Writer.WriteString(pending + "\n"); werr != nil {
					clientDisconnected = true
					logger.L().Debug("openai chat_completions raw: client disconnected, continuing to drain upstream for billing",
						zap.Error(werr),
						zap.String("request_id", requestID),
					)
					return
				}
			}
			pendingLines = pendingLines[:0]
			clientOutputStarted = true
		}
		if _, werr := c.Writer.WriteString(line + "\n"); werr != nil {
			clientDisconnected = true
			logger.L().Debug("openai chat_completions raw: client disconnected, continuing to drain upstream for billing",
				zap.Error(werr),
				zap.String("request_id", requestID),
			)
		}
	}
	flushDeferredErrorEventLines := func() {
		for _, deferred := range deferredErrorEventLines {
			writeLine(deferred)
		}
		deferredErrorEventLines = deferredErrorEventLines[:0]
	}

	processLineNow := func(line string) bool {
		refusalDetector.ObserveSSELine(line)
		if eventType, ok := extractOpenAISSEEventLine(line); ok {
			currentSSEEventType = strings.ToLower(strings.TrimSpace(eventType))
			if !openAIStreamClientOutputStarted(c, clientOutputStarted) && rawChatCompletionsSSETerminalErrorEventType(nil, currentSSEEventType) != "" {
				deferredErrorEventLines = append(deferredErrorEventLines, line)
				return false
			}
		}

		if payload, ok := extractOpenAISSEDataLine(line); ok {
			trimmedPayload := strings.TrimSpace(payload)
			terminal.ObserveDataLine(trimmedPayload)
			if trimmedPayload != "[DONE]" {
				payloadBytes := []byte(payload)
				observer.ObserveOpenAI(payloadBytes, strings.TrimSpace(gjson.GetBytes(payloadBytes, "type").String()))
				if originalModel != upstreamModel {
					line = s.replaceModelInSSELine(line, upstreamModel, originalModel)
				}
				usageOnlyChunk := isOpenAIChatUsageOnlyStreamChunk(payload)
				if u := extractCCStreamUsage(payload); u != nil {
					usage = *u
				}

				streamErrorKind, terminalEventType := rawChatCompletionsSSEUpstreamError(payloadBytes, currentSSEEventType)
				if streamErrorKind != "" {
					message := extractOpenAISSEErrorMessage(payloadBytes)
					if message == "" {
						message = "OpenAI stream returned an upstream error event"
					}
					outputStarted := openAIStreamClientOutputStarted(c, clientOutputStarted)
					if !requestCanceled() && !account.IsBasispointsExcelShadow() {
						explicitPayload := []byte(openAICompatPayloadWithEventType(payload, terminalEventType))
						if handled, failover := s.handleOpenAIExplicitStreamFailure(c, account, explicitPayload, message, initialResponseHeaders, upstreamModel, outputStarted, imageIntent); handled {
							if failover != nil {
								streamFailoverErr = failover
								return true
							}
							status, errType, errMsg := http.StatusBadGateway, "upstream_error", message
							if matchedStatus, matchedType, matchedMsg, matched := applyOpenAIStreamFailedErrorPassthroughRule(c, account.Platform, explicitPayload, message); matched {
								status, errType = matchedStatus, matchedType
								if matchedMsg != "" {
									errMsg = matchedMsg
								}
								MarkResponseCommitted(c)
							}
							if !clientDisconnected {
								if !outputStarted {
									writeChatCompletionsError(c, status, errType, errMsg)
								} else {
									_, _ = fmt.Fprint(c.Writer, buildChatStreamErrorSSE(errType, errMsg))
									c.Writer.Flush()
								}
							}
							streamTerminalErr = fmt.Errorf("upstream response failed: %s", errMsg)
							return true
						}
					}
					if !outputStarted && !requestCanceled() && openAIStreamProtocolErrorEventShouldFailover(terminalEventType, payloadBytes, message) {
						streamFailoverErr = s.newOpenAIStreamFailoverErrorWithHeadersAndImageIntent(
							c,
							account,
							false,
							initialResponseHeaders,
							requestID,
							payloadBytes,
							message,
							imageIntent,
							upstreamModel,
						)
						// Raw Chat Completions must expose the exact upstream SSE error
						// payload to the handler's failover/passthrough state machine.
						streamFailoverErr.ResponseBody = append([]byte(nil), payloadBytes...)
						deferredErrorEventLines = deferredErrorEventLines[:0]
						return true
					}

					if !requestCanceled() {
						if account != nil && account.Platform == PlatformGrok && !grokErrorHandled {
							statusCode := openAIStreamErrorStatusCode(payloadBytes, message)
							if !ShouldRetryProxyPoolSwitchFailover(account, statusCode) {
								s.handleGrokAccountUpstreamError(ctx, account, statusCode, initialResponseHeaders, payloadBytes)
							}
							grokErrorHandled = true
						}
						if account != nil && account.Platform == PlatformOpenAI && !openAI429EffectHandled {
							openAI429EffectHandled = s.finalizeOpenAIStream429AccountEffectAfterOutput(
								c,
								account,
								initialResponseHeaders,
								payloadBytes,
								message,
								imageIntent,
								upstreamModel,
							)
						}
					}
					s.recordOpenAIStreamUpstreamError(c, account, false, requestID, streamErrorKind, payloadBytes, message)
					if streamTerminalErr == nil {
						streamTerminalErr = fmt.Errorf("upstream response failed: %s", message)
					}
					flushDeferredErrorEventLines()
				}

				if firstTokenMs == nil && !usageOnlyChunk {
					firstTokenMs, streamFirstEventMs = firstByteTracker.RecordOutputAt(time.Now())
					SetOpsLatencyMs(c, OpsTimeToFirstTokenMsKey, int64(*firstTokenMs))
					if streamFirstEventMs != nil {
						SetOpsLatencyMs(c, OpsStreamFirstEventLatencyMsKey, int64(*streamFirstEventMs))
					}
					stopFirstEventGate()
					// Output control interval differs from E-B; do not sample it.
				}
			}
		}
		line = applyRawChatCompletionsReasoningCompatSSELine(account, line)
		line = stripEmptyChatToolCallIdentityFromSSELine(line)

		if line == "" && len(deferredErrorEventLines) > 0 {
			flushDeferredErrorEventLines()
		}
		writeLine(line)
		if line == "" {
			currentSSEEventType = ""
		}
		// 不逐行 flush：scanner 下次向上游读取前统一 flush（见 flushBeforeUpstreamRead）。
		flushPending = true
		return false
	}

	pendingBareError := ""
	flushPendingBareError := func() bool {
		if pendingBareError == "" {
			return false
		}
		line := pendingBareError
		pendingBareError = ""
		currentSSEEventType = "error"
		stop := processLineNow(line)
		if !stop {
			processLineNow("")
		}
		return stop
	}
	processLine := func(line string) bool {
		if payload, ok := extractOpenAISSEDataLine(line); ok && !account.IsBasispointsExcelShadow() {
			normalized := openAICompatPayloadWithEventType(payload, currentSSEEventType)
			if shouldDeferOpenAICompatBareError(normalized, openAIStreamClientOutputStarted(c, clientOutputStarted)) {
				pendingBareError = line
				return false
			}
			if strings.TrimSpace(payload) == "[DONE]" {
				if flushPendingBareError() {
					return true
				}
			} else if gjson.Get(normalized, "type").String() == "response.failed" {
				if _, explicit := openAIExplicitStreamFailureStatus([]byte(normalized)); explicit {
					pendingBareError = ""
					deferredErrorEventLines = deferredErrorEventLines[:0]
				} else if flushPendingBareError() {
					return true
				}
			}
		}
		if pendingBareError != "" && line == "" {
			return false
		}
		return processLineNow(line)
	}

	resultWithUsage := func() *OpenAIForwardResult {
		return &OpenAIForwardResult{
			RequestID:                     requestID,
			UpstreamHeaders:               resp.Header,
			Usage:                         usage,
			Model:                         originalModel,
			BillingModel:                  billingModel,
			UpstreamModel:                 upstreamModel,
			UpstreamResponseModel:         observedUpstreamResponseModel(c),
			UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
			UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
			ReasoningEffort:               reasoningEffort,
			ServiceTier:                   resolvedOpenAIUpstreamServiceTier(c, serviceTier),
			Stream:                        true,
			Duration:                      time.Since(startTime),
			FirstTokenMs:                  firstTokenMs,
			StreamFirstEventMs:            firstByteTracker.StreamEventLatency(),
		}
	}

	var scanErr error
	if !rectifierEnabled {
		for scanner.Scan() {
			if processLine(scanner.Text()) {
				break
			}
		}
		if streamFailoverErr == nil {
			scanErr = scanner.Err()
		}
	} else {
		type scanEvent struct {
			line  string
			err   error
			flush chan struct{}
		}
		events := make(chan scanEvent, 16)
		done := make(chan struct{})
		sendEvent := func(ev scanEvent) bool {
			select {
			case events <- ev:
				return true
			case <-done:
				return false
			}
		}
		// 扫描协程只通知读取边界；Writer 和 flush 状态仍由当前协程独占。
		upstreamReader.flush = func() {
			flushed := make(chan struct{})
			if sendEvent(scanEvent{flush: flushed}) {
				select {
				case <-flushed:
				case <-done:
				}
			}
		}
		go func() {
			defer close(events)
			for scanner.Scan() {
				stopFirstEventGate()
				if !sendEvent(scanEvent{line: scanner.Text()}) {
					return
				}
			}
			if err := scanner.Err(); err != nil {
				_ = sendEvent(scanEvent{err: err})
			}
		}()
		defer close(done)
		for scanErr == nil {
			select {
			case ev, ok := <-events:
				if !ok {
					goto scanComplete
				}
				if ev.flush != nil {
					flushToClient()
					close(ev.flush)
					continue
				}
				if ev.err != nil {
					scanErr = ev.err
					break
				}
				if processLine(ev.line) {
					goto scanComplete
				}
			case <-firstEventCh:
				if firstTokenMs != nil {
					continue
				}
				_ = resp.Body.Close()
				return nil, s.newOpenAIStreamFirstTokenRectifierTimeoutError(ctx, c, account, rectifier, OpenAIStreamRectifierPhaseFirstToken)

			case <-firstEventStoppedCh:
				firstEventCh = nil
				firstEventStoppedCh = nil
			}
		}
	}

scanComplete:
	if streamFailoverErr == nil && streamTerminalErr == nil && !requestCanceled() {
		flushPendingBareError()
	}
	if IsModelRouterBlocked(scanErr) {
		return nil, scanErr
	}
	if streamFailoverErr != nil {
		return nil, streamFailoverErr
	}
	if len(deferredErrorEventLines) > 0 {
		flushDeferredErrorEventLines()
	}
	flushToClient()
	if scanErr != nil && !errors.Is(scanErr, context.Canceled) && !errors.Is(scanErr, context.DeadlineExceeded) {
		logger.L().Warn("openai chat_completions raw: stream read error",
			zap.Error(scanErr),
			zap.String("request_id", requestID),
		)
	}
	if streamTerminalErr != nil {
		return resultWithUsage(), streamTerminalErr
	}

	// 客户端取消/断开后上游读失败与上游截断不可区分（取消会连带取消上游请求），
	// 沿用既有语义：按已收到的用量正常收尾计费，不判为上游故障。
	clientAborted := clientDisconnected ||
		errors.Is(scanErr, context.Canceled) ||
		errors.Is(scanErr, context.DeadlineExceeded)

	// 上游在任何终止信号之前结束：连接被 reset（scanErr != nil）或干净 EOF。
	// 两者都不能再记成功——此前统一返回 nil error，把上游截断伪装成
	// `HTTP 200 + usage 0/0`，客户端收到半截回答且 Ops 侧完全无感。
	if !clientAborted && terminal.IsTruncated(clientOutputStarted) {
		cause := scanErr
		if cause == nil {
			cause = ErrOpenAIUpstreamStreamTruncated
		}
		logger.L().Warn("openai chat_completions raw: upstream stream truncated before terminal chunk",
			zap.Error(cause),
			zap.String("request_id", requestID),
			zap.Int64("account_id", account.ID),
			zap.String("upstream_model", upstreamModel),
			zap.Bool("saw_sse_data", terminal.sawDataLine),
			zap.Bool("client_output_started", clientOutputStarted),
		)
		if !clientOutputStarted {
			// 响应头尚未提交：可以透明换号重试，客户端不会看到半截流。
			return nil, newOpenAIRawStreamTruncatedFailoverError(c, account, requestID, cause)
		}
		// 已写出语义字节：无法再 failover，改为带类型的上游错误。handler 会据此
		// 补发 SSE error 帧并把本次请求计入 SLA 失败。
		recordOpenAIRawStreamTruncation(c, account, requestID, cause, "http_error")
		return resultWithUsage(), newOpenAIUpstreamStreamReadError(cause)
	}

	if scanErr == nil && !clientDisconnected && !clientOutputStarted {
		if refusalDetector.IsSilentRefusal() {
			return nil, newOpenAISilentRefusalFailoverError(c, account, requestID)
		}
		if len(pendingLines) > 0 {
			writeStreamHeaders()
			for _, pending := range pendingLines {
				if _, werr := c.Writer.WriteString(pending + "\n"); werr != nil {
					clientDisconnected = true
					logger.L().Debug("openai chat_completions raw: client disconnected during final flush",
						zap.Error(werr),
						zap.String("request_id", requestID),
					)
					break
				}
			}
			if !clientDisconnected {
				c.Writer.Flush()
				clientOutputStarted = true
			}
		}
	}

	return resultWithUsage(), nil
}

func rawChatCompletionsSSEUpstreamError(payload []byte, sseEventType string) (kind string, terminalEventType string) {
	terminalEventType = rawChatCompletionsSSETerminalErrorEventType(payload, sseEventType)
	eventType := terminalEventType
	if eventType == "" {
		eventType = strings.TrimSpace(gjson.GetBytes(payload, "type").String())
	}
	kind = openAIStreamUpstreamErrorKind(string(payload), eventType)
	return kind, terminalEventType
}

func rawChatCompletionsSSETerminalErrorEventType(payload []byte, sseEventType string) string {
	for _, eventType := range []string{
		strings.ToLower(strings.TrimSpace(sseEventType)),
		strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "type").String())),
	} {
		switch eventType {
		case "response.failed", "error":
			return eventType
		}
	}
	if len(payload) == 0 || !gjson.ValidBytes(payload) {
		return ""
	}
	if gjson.GetBytes(payload, "error").Exists() {
		return "error"
	}
	if strings.EqualFold(strings.TrimSpace(gjson.GetBytes(payload, "response.status").String()), "failed") && gjson.GetBytes(payload, "response.error").Exists() {
		return "response.failed"
	}
	return ""
}

// ensureOpenAIChatStreamUsage 确保 raw Chat Completions 流式请求会让上游返回 usage。
// usage 也会继续向下游透传，支持级联代理和下游计费系统。
func ensureOpenAIChatStreamUsage(body []byte) ([]byte, error) {
	updated, err := sjson.SetBytes(body, "stream_options.include_usage", true)
	if err != nil {
		return body, err
	}
	return updated, nil
}

func isOpenAIChatUsageOnlyStreamChunk(payload string) bool {
	if strings.TrimSpace(payload) == "" {
		return false
	}
	if !gjson.Get(payload, "usage").Exists() {
		return false
	}
	choices := gjson.Get(payload, "choices")
	return choices.Exists() && choices.IsArray() && len(choices.Array()) == 0
}

// extractCCStreamUsage 从单个 CC 流式 chunk 的 payload 中提取 usage 字段。
// CC 协议中 usage 仅出现在末尾 chunk（且仅当 include_usage 生效时），
// 但上游可能在多个 chunk 中重复——总是用最新值。
func extractCCStreamUsage(payload string) *OpenAIUsage {
	if parsed, ok := extractOpenAIUsageFromJSONBytes([]byte(payload)); ok {
		return &parsed
	}
	return nil
}

// bufferRawChatCompletions 透传上游 CC 非流式 JSON 响应。
func (s *OpenAIGatewayService) bufferRawChatCompletions(
	c *gin.Context,
	resp *http.Response,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	serviceTier *string,
	startTime time.Time,
) (*OpenAIForwardResult, error) {
	startTime = responseFirstByteTracker(resp, startTime).start
	requestID := resp.Header.Get("x-request-id")

	respBody, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		if !errors.Is(err, ErrUpstreamResponseBodyTooLarge) && !IsModelRouterBlocked(err) {
			writeChatCompletionsError(c, http.StatusBadGateway, "api_error", "Failed to read upstream response")
		}
		return nil, fmt.Errorf("read upstream body: %w", err)
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	observer.ObserveOpenAI(respBody, strings.TrimSpace(gjson.GetBytes(respBody, "type").String()))

	var usage OpenAIUsage
	usageOK := false
	if parsedUsage, ok := extractOpenAIUsageFromJSONBytes(respBody); ok {
		usage = parsedUsage
		usageOK = true
	}
	if !usageOK {
		var reqCtx context.Context
		if c != nil && c.Request != nil {
			reqCtx = c.Request.Context()
		}
		if wrappedErr, handled := s.handleNonStreamingWrappedErrorChatCompletions(reqCtx, resp, c, account, respBody, billingModel, upstreamModel); handled {
			return nil, wrappedErr
		}
	}
	responseModel := strings.TrimSpace(gjson.GetBytes(respBody, "model").String())
	if requiresBillableGrokChatUsage(account, billingModel, upstreamModel, responseModel) && !hasBillableGrokChatUsage(usage) {
		upstreamRequestID := firstNonEmpty(requestID, resp.Header.Get("xai-request-id"))
		return nil, newGrokMissingUsageFailoverError(c, account, upstreamRequestID)
	}
	respBody = applyRawChatCompletionsReasoningCompatResponse(account, respBody)
	respBody = s.replaceModelInResponseBody(respBody, upstreamModel, originalModel)

	if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		c.Writer.Header().Set("Content-Type", ct)
	} else {
		c.Writer.Header().Set("Content-Type", "application/json")
	}
	c.Writer.WriteHeader(http.StatusOK)
	_, _ = c.Writer.Write(respBody)

	return &OpenAIForwardResult{
		RequestID:                     requestID,
		UpstreamHeaders:               resp.Header,
		Usage:                         usage,
		Model:                         originalModel,
		BillingModel:                  billingModel,
		UpstreamModel:                 upstreamModel,
		UpstreamResponseModel:         observedUpstreamResponseModel(c),
		UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
		UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
		ReasoningEffort:               reasoningEffort,
		ServiceTier:                   resolvedOpenAIUpstreamServiceTier(c, serviceTier),
		Stream:                        false,
		Duration:                      time.Since(startTime),
	}, nil
}
