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
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// ForwardAsAnthropic accepts an Anthropic Messages request body, converts it
// to OpenAI Responses API format, forwards to the OpenAI upstream, and converts
// the response back to Anthropic Messages format. This enables Claude Code
// clients to access OpenAI models through the standard /v1/messages endpoint.
func (s *OpenAIGatewayService) ForwardAsAnthropic(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	promptCacheKey string,
	defaultMappedModel string,
) (forwardResult *OpenAIForwardResult, forwardErr error) {
	if account.IsOpenAISiwc() {
		markOpenAISiwcRequest(c, OpenAISiwcMessagesRequest, body)
		if err := validateSiwcCompatCapabilities(body, OpenAISiwcMessagesRequest); err != nil {
			return nil, s.finishOpenAISiwcError(ctx, c, account, nil, err, "messages", false)
		}
		identityCtx, err := withOpenAISiwcOriginalPromptCacheKey(ctx, body)
		if err != nil {
			return nil, s.finishOpenAISiwcError(ctx, c, account, nil, err, "messages", false)
		}
		ctx = identityCtx
		stripped, err := stripSiwcCompatParameters(body)
		if err != nil {
			return nil, err
		}
		body = stripped
	}
	ctx = withOpenAICodex429BalanceState(ctx, c)
	ResetExcelRetryExhaustion(c)
	ctx = withModelRouterSchedulingModel(ctx, account, gjson.GetBytes(body, "model").String())
	if account.IsBasispointsExcelShadow() {
		return s.forwardExcelResponses(ctx, c, account, body, "messages", promptCacheKey)
	}
	rememberOpenCodeInboundBody(c, body)
	beginUpstreamResponseModelObservation(c)
	ClearActualOpenAIUpstreamEndpoint(c)
	// Web Search 模拟：Chat Completions 转换会丢掉 web_search 工具，纯 web_search
	// 请求在此直接调用搜索 API 构造 Anthropic 响应，不访问上游。
	if groupID := getOpenAIGroupIDFromContext(c); !account.IsOpenAISiwc() && shouldEmulateWebSearchFor(ctx, s.settingService, s.channelService, account, &groupID, body) {
		stream := gjson.GetBytes(body, "stream").Bool()
		res, err := writeEmulatedWebSearch(ctx, c, s.proxyResolver, account, body, gjson.GetBytes(body, "model").String(), stream)
		if err != nil {
			return nil, err
		}
		return &OpenAIForwardResult{Model: res.Model, Stream: stream, Duration: res.Duration}, nil
	}
	if shouldForwardOpenAIResponsesViaRawChatCompletions(account) {
		SetActualOpenAIUpstreamEndpoint(c, "/v1/chat/completions")
	}
	setCodexToolNameReverse(c, nil)
	if _, err := s.prepareCodexAccountIdentitySource(ctx, c, account); err != nil {
		return nil, err
	}

	// 上游协议统一由 resolveUpstreamProtocol 判定（按模型分流时带上游模型目录）。Anthropic 分流必须先于
	// ShouldUseResponsesAPI：Anthropic 协议账号经 probe 落标
	// openai_responses_supported=false，否则会命中 CC 直转。
	routingModel := upstreamRoutingModel(account, body, defaultMappedModel)
	if account.IsOpenCodeGo() && IsOpenCodeUnsupportedModel(routingModel) {
		return nil, writeOpenCodeUnsupportedModelError(c, true, routingModel)
	}
	upstreamProtocol := APIProtocolResponses
	if !account.IsOpenAISiwc() {
		upstreamProtocol = s.resolveUpstreamProtocolFor(ctx, account, APIProtocolAnthropic, routingModel)
	}
	switch upstreamProtocol {
	case APIProtocolAnthropic:
		// 上游为供应商原生 Anthropic 端点：/v1/messages 零转换直通（仅模型名映射 +
		// 少量 body 清洗），完整保留 thinking / tool_use / cache 语义。
		return s.forwardAnthropicViaNativeAnthropicEndpoint(ctx, c, account, body, defaultMappedModel)
	case APIProtocolChatCompletions:
		// 固定 chat_completions 的多协议账号、规则命中 CC 的按模型分流账号，以及
		// 不支持 Responses 的其他 APIKey 账号，均将 Messages 转为 CC。
		return s.forwardAnthropicViaRawChatCompletions(ctx, c, account, body, defaultMappedModel)
	}
	SetActualOpenAIUpstreamEndpoint(c, openAIResponsesUpstreamEndpoint)

	startTime := time.Now()

	// 1. Parse Anthropic request
	var anthropicReq apicompat.AnthropicRequest
	if err := json.Unmarshal(body, &anthropicReq); err != nil {
		return nil, fmt.Errorf("parse anthropic request: %w", err)
	}
	anthropicDigestReq := cloneAnthropicRequestForDigest(&anthropicReq)
	originalModel := anthropicReq.Model
	applyOpenAICompatModelNormalization(&anthropicReq)
	normalizedModel := anthropicReq.Model
	clientStream := anthropicReq.Stream // client's original stream preference
	ctx = s.EnsureOpenAIStreamFirstTokenRectifierContext(ctx, clientStream, 1, 1)

	// 2. Model mapping
	billingModel := resolveOpenAIForwardModel(account, normalizedModel, defaultMappedModel)
	upstreamModel := normalizeOpenAIModelForUpstream(account, billingModel)
	if err := validateGPT61RawEffort(body, upstreamModel); err != nil {
		writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	promptCacheKey = strings.TrimSpace(promptCacheKey)
	apiKeyID := getAPIKeyIDFromContext(c)
	anthropicDigestChain := ""
	anthropicMatchedDigestChain := ""
	compatPromptCacheInjected := false
	// Grok is outside the gpt-5/codex compat injector, but Claude Code still
	// carries a stable session id. Prefer that as the Grok prompt-cache seed so
	// multi-turn /v1/messages traffic can hit xAI's server-side cache.
	if promptCacheKey == "" && account.Platform == PlatformGrok {
		if sessionSeed := extractClaudeCodeSessionID(c, body); sessionSeed != "" {
			promptCacheKey = sessionSeed
			compatPromptCacheInjected = true
		} else if sessionSeed := promptCacheKeyFromAnthropicMetadataSession(&anthropicReq); sessionSeed != "" {
			promptCacheKey = sessionSeed
			compatPromptCacheInjected = true
		}
	}
	if !account.IsOpenAISiwc() && promptCacheKey == "" && shouldAutoInjectPromptCacheKeyForCompat(upstreamModel) {
		promptCacheKey = promptCacheKeyFromAnthropicMetadataSession(&anthropicReq)
		if promptCacheKey == "" {
			promptCacheKey = deriveAnthropicCacheControlPromptCacheKey(&anthropicReq)
		}
		if promptCacheKey == "" {
			anthropicDigestChain = buildOpenAICompatAnthropicDigestChain(anthropicDigestReq)
			if reusedKey, matchedChain := s.findOpenAICompatAnthropicDigestPromptCacheKey(account, apiKeyID, anthropicDigestChain); reusedKey != "" {
				promptCacheKey = reusedKey
				anthropicMatchedDigestChain = matchedChain
			} else {
				promptCacheKey = promptCacheKeyFromAnthropicDigest(anthropicDigestChain)
			}
		}
		compatPromptCacheInjected = promptCacheKey != ""
	}
	compatReplayTrimmed := false
	compatReplayGuardEnabled := !account.IsOpenAISiwc() && shouldAutoInjectPromptCacheKeyForCompat(upstreamModel)
	compatContinuationEnabled := !account.IsOpenAISiwc() && openAICompatContinuationEnabled(account, upstreamModel)
	previousResponseID := ""
	if compatContinuationEnabled {
		previousResponseID = s.getOpenAICompatSessionResponseID(ctx, c, account, promptCacheKey)
	}
	compatContinuationDisabled := compatContinuationEnabled &&
		s.isOpenAICompatSessionContinuationDisabled(ctx, c, account, promptCacheKey)
	compatTurnState := ""
	// ChatGPT/Codex credentials rely on session_id + x-codex-turn-state; trimming to a
	// sliding 12-message window makes the cached prefix stall at system/tools.
	// Keep full replay there so upstream prompt caching can grow turn by turn.
	if compatReplayGuardEnabled && !((account.UsesOpenAICodexProtocol() && account.Platform != PlatformGrok) || IsOpenAIChatGPTCodexAccount(account)) && previousResponseID == "" && !compatContinuationDisabled {
		compatReplayTrimmed = applyAnthropicCompatFullReplayGuard(&anthropicReq)
	}

	// 3. Convert Anthropic → Responses after compatibility-only replay guard.
	anthropicReq.Model = upstreamModel
	responsesReq, err := apicompat.AnthropicToResponsesWithOptions(&anthropicReq, apicompat.AnthropicToResponsesOptions{
		MinOutputTokens:                configuredMinOutputTokens(s.cfg),
		DeferReasoningEffortValidation: true,
	})
	if err != nil {
		return nil, fmt.Errorf("convert anthropic to responses: %w", err)
	}

	// Upstream always uses streaming (upstream may not support sync mode).
	// The client's original preference determines the response format.
	responsesReq.Stream = true
	isStream := true

	// 3b. Handle BetaFastMode → service_tier: "priority"
	if containsBetaToken(c.GetHeader("anthropic-beta"), claude.BetaFastMode) {
		responsesReq.ServiceTier = "priority"
	}

	// 3c. ChatGPT/Codex accounts whose model supports tool_search get Claude
	// Code's ToolSearch as the native protocol, keeping deferred tools out of
	// the top-level tools.
	if (account.UsesOpenAICodexProtocol() || IsOpenAIChatGPTCodexAccount(account)) && account.Platform != PlatformGrok &&
		string(accountCodexToolCapabilities(account, upstreamModel)["supports_search_tool"]) == "true" {
		if err := apicompat.ApplyNativeToolSearch(&anthropicReq, responsesReq); err != nil {
			return nil, fmt.Errorf("apply native tool_search: %w", err)
		}
	}

	responsesReq.Model = upstreamModel
	if responsesReq.Reasoning != nil {
		responsesReq.Reasoning.Effort = openAICompatAnthropicReasoningEffort(&anthropicReq, upstreamModel, responsesReq.Reasoning.Effort)
	}
	if previousResponseID != "" {
		responsesReq.PreviousResponseID = previousResponseID
		trimAnthropicCompatResponsesInputToLatestTurn(responsesReq)
	}
	if compatReplayGuardEnabled && !((account.UsesOpenAICodexProtocol() && account.Platform != PlatformGrok) || IsOpenAIChatGPTCodexAccount(account)) {
		appendOpenAICompatClaudeCodeTodoGuard(responsesReq)
	}

	logFields := []zap.Field{
		zap.Int64("account_id", account.ID),
		zap.String("original_model", originalModel),
		zap.String("normalized_model", normalizedModel),
		zap.String("billing_model", billingModel),
		zap.String("upstream_model", upstreamModel),
		zap.Bool("stream", isStream),
	}
	if compatPromptCacheInjected {
		logFields = append(logFields,
			zap.Bool("compat_prompt_cache_key_injected", true),
			zap.String("compat_prompt_cache_key_sha256", hashSensitiveValueForLog(promptCacheKey)),
		)
	}
	if compatReplayTrimmed {
		logFields = append(logFields,
			zap.Bool("compat_full_replay_trimmed", true),
			zap.Int("compat_messages_after_trim", len(anthropicReq.Messages)),
		)
	}
	if previousResponseID != "" {
		logFields = append(logFields,
			zap.Bool("compat_previous_response_id_attached", true),
			zap.String("compat_previous_response_id", truncateOpenAIWSLogValue(previousResponseID, openAIWSIDValueMaxLen)),
		)
	}
	if compatTurnState != "" {
		logFields = append(logFields, zap.Bool("compat_turn_state_attached", true))
	}
	logger.L().Debug("openai messages: model mapping applied", logFields...)
	if account.Platform == PlatformOpenAI {
		apicompat.IncludeWebSearchSources(responsesReq)
	}

	// 4. Marshal Responses request body, then apply the ChatGPT/Codex transform.
	responsesBody, err := json.Marshal(responsesReq)
	if err != nil {
		return nil, fmt.Errorf("marshal responses request: %w", err)
	}
	if account.IsOpenAISiwc() {
		responsesBody, err = adaptSiwcMessagesToolHistory(body, responsesBody)
		if err != nil {
			return nil, s.finishOpenAISiwcError(ctx, c, account, nil, err, "messages", false)
		}
	}
	// responsesReq lives until billing after the stream; only its scalar
	// fields are read from here on, so drop the body-sized input.
	responsesReq.Input = nil

	if (account.UsesOpenAICodexProtocol() && account.Platform != PlatformGrok) || IsOpenAIChatGPTCodexAccount(account) {
		var reqBody map[string]any
		if err := json.Unmarshal(responsesBody, &reqBody); err != nil {
			return nil, fmt.Errorf("unmarshal for codex transform: %w", err)
		}
		storeEnabled := account.IsOpenAIStoreEnabled()
		if storeEnabled {
			reqBody["store"] = true
		}
		codexResult := applyCodexOAuthTransformWithOptions(reqBody, codexOAuthTransformOptions{
			StoreEnabled:            storeEnabled,
			SkipDefaultInstructions: true,
			PreserveToolCallIDs:     true,
		})
		if codexResult.Error != nil {
			writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", codexResult.Error.Error())
			return nil, codexResult.Error
		}
		setCodexToolNameReverse(c, codexResult.ToolNameReverse)
		forcedTemplateText := ""
		if s.cfg != nil {
			forcedTemplateText = s.cfg.Gateway.ForcedCodexInstructionsTemplate
		}
		templateUpstreamModel := upstreamModel
		if codexResult.NormalizedModel != "" {
			templateUpstreamModel = codexResult.NormalizedModel
		}
		existingInstructions, _ := reqBody["instructions"].(string)
		if strings.TrimSpace(existingInstructions) == "" {
			existingInstructions = extractPromptLikeInstructionsFromInput(reqBody)
		}
		if _, err := applyForcedCodexInstructionsTemplate(reqBody, forcedTemplateText, forcedCodexInstructionsTemplateData{
			ExistingInstructions: strings.TrimSpace(existingInstructions),
			OriginalModel:        originalModel,
			NormalizedModel:      normalizedModel,
			BillingModel:         billingModel,
			UpstreamModel:        templateUpstreamModel,
		}); err != nil {
			return nil, err
		}
		ensureCodexOAuthInstructionsField(reqBody)
		if shouldAutoInjectPromptCacheKeyForCompat(upstreamModel) {
			appendOpenAICompatClaudeCodeTodoGuardToRequestBody(reqBody)
		}
		if codexResult.NormalizedModel != "" {
			upstreamModel = codexResult.NormalizedModel
		}
		if codexResult.PromptCacheKey != "" {
			promptCacheKey = codexResult.PromptCacheKey
		}
		applyCodexAccountIdentityClientMetadataMap(reqBody, codexAccountIdentitySource(c, account), apiKeyID, codexClientSessionID(c))
		delete(reqBody, "prompt_cache_key")
		if shouldAutoInjectPromptCacheKeyForCompat(upstreamModel) {
			compatTurnState = s.getOpenAICompatSessionTurnState(ctx, c, account, promptCacheKey)
		}
		// OAuth codex transform forces stream=true upstream, so always use
		// the streaming response handler regardless of what the client asked.
		isStream = true
		responsesBody, err = json.Marshal(reqBody)
		if err != nil {
			return nil, fmt.Errorf("remarshal after codex transform: %w", err)
		}
	}

	// For API key accounts (including OpenAI-compatible upstream gateways),
	// ensure promptCacheKey is also propagated via the request body so that
	// upstreams using the Responses API can derive a stable session identifier
	// from prompt_cache_key. This makes our Anthropic /v1/messages compatibility
	// path behave more like a native Responses client.
	if account.Type == AccountTypeAPIKey {
		if trimmedKey := strings.TrimSpace(promptCacheKey); trimmedKey != "" {
			var reqBody map[string]any
			if err := json.Unmarshal(responsesBody, &reqBody); err != nil {
				return nil, fmt.Errorf("unmarshal for prompt cache key injection: %w", err)
			}
			if existing, ok := reqBody["prompt_cache_key"].(string); !ok || strings.TrimSpace(existing) == "" {
				reqBody["prompt_cache_key"] = trimmedKey
				updated, err := json.Marshal(reqBody)
				if err != nil {
					return nil, fmt.Errorf("remarshal after prompt cache key injection: %w", err)
				}
				responsesBody = updated
			}
		}
	}
	if account.Platform == PlatformOpenAI {
		policyBody, changed, policyErr := ApplyOpenAIReasoningEffortPolicyFromContext(ctx, responsesBody)
		if policyErr != nil {
			if IsReasoningEffortPolicyDenied(policyErr) {
				MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
				writeAnthropicError(c, http.StatusForbidden, "forbidden_error", policyErr.Error())
			}
			return nil, policyErr
		}
		if changed {
			responsesBody = policyBody
			if responsesReq.Reasoning != nil {
				responsesReq.Reasoning.Effort = gjson.GetBytes(responsesBody, "reasoning.effort").String()
			}
		}
	}

	if err := validateGPT61CompatRequest(responsesBody, upstreamModel); err != nil {
		writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}

	responsesBody, _, err = normalizeGPT6ResponsesSampling(responsesBody, upstreamModel)
	if err != nil {
		return nil, fmt.Errorf("normalize GPT-6 responses sampling: %w", err)
	}

	// 4c. Apply OpenAI fast policy (may filter service_tier or block the request).
	// Mirrors the Claude anthropic-beta "fast-mode-2026-02-01" filter, but keyed
	// on the body-level service_tier field (priority/flex).
	updatedBody, policyErr := s.applyOpenAIFastPolicyToBody(ctx, account, upstreamModel, responsesBody)
	if policyErr != nil {
		var blocked *OpenAIFastBlockedError
		if errors.As(policyErr, &blocked) {
			MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
			writeAnthropicError(c, http.StatusForbidden, "forbidden_error", blocked.Message)
		}
		return nil, policyErr
	}
	responsesBody = updatedBody
	responsesReq.ServiceTier = normalizedOpenAIServiceTierValue(gjson.GetBytes(responsesBody, "service_tier").String())
	grokCacheIdentity := ""
	if account.Platform == PlatformGrok {
		grokIntentBody := responsesBody
		grokCacheIdentity = resolveGrokCacheIdentity(c, grokIntentBody, promptCacheKey, upstreamModel)
		patchedBody, patchErr := patchGrokResponsesBody(grokIntentBody, upstreamModel)
		if patchErr != nil {
			return nil, patchErr
		}
		responsesBody, patchErr = applyGrokResponsesCacheIdentity(patchedBody, grokIntentBody, grokCacheIdentity, account.IsGrokOAuth())
		if patchErr != nil {
			return nil, fmt.Errorf("apply grok prompt cache identity: %w", patchErr)
		}
		responsesBody, patchErr = applyGrokFreeMessagesFunctionToolCacheRoute(responsesBody, grokIntentBody, account, grokCacheIdentity)
		if patchErr != nil {
			return nil, fmt.Errorf("apply grok Free function-tool cache route: %w", patchErr)
		}
	}

	ctx, releaseSIWCProxy, err := s.prepareSIWCHTTPProxyRequest(ctx, account)
	if err != nil {
		return nil, s.finishOpenAISiwcError(ctx, c, account, nil, err, "messages", false)
	}
	defer releaseSIWCProxy()
	// 5. Get access token
	token, _, err := s.getRequestCredential(ctx, c, account)
	if err != nil {
		if account.IsOpenAISiwc() {
			return nil, s.finishOpenAISiwcError(ctx, c, account, nil, err, "messages", false)
		}
		return nil, fmt.Errorf("get access token: %w", err)
	}

	// 6. Build upstream request
	if (account.UsesOpenAICodexProtocol() && account.Platform != PlatformGrok) || IsOpenAIChatGPTCodexAccount(account) {
		// Messages 兼容桥即使 body 未带 todo-guard/prompt_cache_key 标记（如映射到非
		// gpt-5/codex 模型），也必须让 buildUpstreamRequest 走 bridge 分支，以保留
		// 既有 body/session/conversation 行为。身份头在 post-build 阶段统一恢复。
		setOpenAICompatMessagesBridgeContext(c, true)
	}
	upstreamCtx, releaseUpstreamCtx := detachUpstreamContext(ctx)
	if account.IsOpenAISiwc() {
		upstreamCtx = ctx
	}
	upstreamCtx = s.ApplyOpenAIStreamResponseHeaderRectifierContext(upstreamCtx, clientStream)
	if rectifier, ok := getOpenAIStreamFirstTokenRectifier(ctx); ok && clientStream {
		s.logOpenAIStreamResponseHeaderRectifierEnabled(ctx, account, rectifier)
	}
	var upstreamReq *http.Request
	if account.Platform == PlatformGrok {
		upstreamReq, err = buildGrokResponsesRequest(upstreamCtx, c, account, responsesBody, token, grokCacheIdentity, s.cfg, s.settingService)
	} else {
		upstreamReq, err = s.buildUpstreamRequest(upstreamCtx, c, account, responsesBody, token, isStream, promptCacheKey, false)
	}
	releaseUpstreamCtx()
	if err != nil {
		if account.IsOpenAISiwc() {
			return nil, s.finishOpenAISiwcError(ctx, c, account, nil, err, "messages", false)
		}
		return nil, fmt.Errorf("build upstream request: %w", err)
	}

	// Override session_id with a deterministic UUID derived from the isolated
	// session key, ensuring different API keys produce different upstream sessions.
	if !account.IsOpenAISiwc() && account.Platform != PlatformGrok && promptCacheKey != "" {
		isolatedSessionID := generateSessionUUID(isolateOpenAIUpstreamSessionID(apiKeyID, codexAccountIdentitySource(c, account), promptCacheKey))
		upstreamReq.Header.Set("session_id", isolatedSessionID)
		if upstreamReq.Header.Get("conversation_id") != "" {
			upstreamReq.Header.Set("conversation_id", isolatedSessionID)
		}
	}
	if (account.UsesOpenAICodexProtocol() && account.Platform != PlatformGrok) || IsOpenAIChatGPTCodexAccount(account) {
		// buildUpstreamRequest 保留 Messages bridge 的 body/session 兼容行为，并会先
		// 清除身份头。真正发送前恢复完整 Codex 身份，避免 ChatGPT Codex 上游因缺失
		// originator/OpenAI-Beta 返回 404（issue #3901）。
		ensureCodexIdentityHeaders(upstreamReq.Header)
		enforceCodexIdentityHeaders(upstreamReq.Header)
		logger.L().Debug("openai messages: upstream identity restored",
			zap.Int64("account_id", account.ID),
			zap.String("upstream_model", upstreamModel),
			zap.Bool("compat_identity_restored", true),
		)
	}
	if ((account.UsesOpenAICodexProtocol() && account.Platform != PlatformGrok) || IsOpenAIChatGPTCodexAccount(account)) && promptCacheKey != "" && strings.TrimSpace(c.GetHeader("conversation_id")) == "" {
		upstreamReq.Header.Del("conversation_id")
	}
	if compatTurnState != "" && upstreamReq.Header.Get("x-codex-turn-state") == "" {
		upstreamReq.Header.Set("x-codex-turn-state", compatTurnState)
	}

	if account.IsOpenAISiwc() {
		account = siwcDispatchAccount(c, account)
	}
	// 7. Send request
	prepareLatencyMs := time.Since(startTime).Milliseconds()
	SetOpsLatencyMs(c, OpsGatewayPrepareLatencyMsKey, prepareLatencyMs)
	proxyURL, err := s.resolveOpenAIRequestProxyURL(ctx, account, upstreamReq)
	if err != nil {
		writeAnthropicError(c, http.StatusBadGateway, "api_error", "Resolve proxy failed")
		return nil, fmt.Errorf("resolve proxy: %w", err)
	}
	// Grok may reject encrypted reasoning replayed under a different OAuth
	// account/cache identity. Match forwardGrokResponses: one strip+retry before
	// treating the 400 as a hard failure / failover trigger.
	var upstreamStart time.Time
	var resp *http.Response
	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			if account.Platform != PlatformGrok {
				break
			}
			upstreamCtxRetry, releaseRetry := detachUpstreamContext(ctx)
			upstreamCtxRetry = s.ApplyOpenAIStreamResponseHeaderRectifierContext(upstreamCtxRetry, clientStream)
			upstreamReq, err = buildGrokResponsesRequest(upstreamCtxRetry, c, account, responsesBody, token, grokCacheIdentity, s.cfg, s.settingService)
			releaseRetry()
			if err != nil {
				return nil, fmt.Errorf("build grok retry request: %w", err)
			}
		}
		upstreamStart = time.Now()
		resp, err = s.doOpenAIHTTPUpstream(upstreamReq, proxyURL, account)
		responseHeaderLatencyMs := time.Since(upstreamStart).Milliseconds()
		SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, responseHeaderLatencyMs)
		SetOpsLatencyMs(c, OpsOpenAIResponseHeaderLatencyMsKey, responseHeaderLatencyMs)
		if err != nil {
			if rectifierErr, ok := s.newOpenAIStreamResponseHeaderRectifierTimeoutErrorIfActive(ctx, c, account, err); ok {
				return nil, rectifierErr
			}
			return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, false)
		}
		if account.Platform != PlatformGrok || attempt > 0 || resp.StatusCode != http.StatusBadRequest {
			break
		}
		respBody := s.readUpstreamErrorBody(resp)
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		// Prefer explicit decrypt errors; also strip once on any 400 when the
		// outbound body still carries reasoning.encrypted_content (account
		// switch often returns opaque "Upstream error: 400").
		shouldStrip := isGrokInvalidEncryptedContentResponse(resp.StatusCode, respBody) ||
			requestHasGrokEncryptedReasoning(responsesBody)
		if !shouldStrip {
			resp.Body = io.NopCloser(bytes.NewReader(respBody))
			break
		}
		retryBody, changed, trimErr := trimGrokInvalidEncryptedContentRetryBody(responsesBody)
		if trimErr != nil {
			return nil, fmt.Errorf("prepare Grok invalid encrypted_content retry: %w", trimErr)
		}
		if !changed {
			resp.Body = io.NopCloser(bytes.NewReader(respBody))
			break
		}
		responsesBody = retryBody
		logger.L().Info("openai messages: retrying after stripping invalid Grok encrypted_content",
			zap.Int64("account_id", account.ID),
			zap.Bool("cache_identity_present", strings.TrimSpace(grokCacheIdentity) != ""),
			zap.String("upstream_error_preview", truncateOpenAIWSLogValue(string(respBody), 240)),
		)
	}
	firstByteTracker := trackResponseFirstByte(resp, upstreamStart)
	defer func() { _ = resp.Body.Close() }()

	// 8. Handle error response with failover
	if resp.StatusCode >= 400 {
		respBody, upstreamMsg := s.readOpenAIUpstreamError(resp)
		if account.IsOpenAISiwc() {
			return s.handleOpenAISiwcHTTPError(ctx, c, account, resp, respBody, "messages", clientStream, originalModel, billingModel, upstreamModel, startTime)
		}
		if !agentIdentityTaskRecoveryWasTried(ctx) && s.isAgentIdentityAccount(ctx, account) && isAgentIdentityTaskInvalidHTTPResponse(resp.StatusCode, respBody) {
			expectedTaskID := account.GetCredential("task_id")
			if err := s.recoverAgentIdentityTask(ctx, account, expectedTaskID); err != nil {
				return nil, fmt.Errorf("agent identity task recovery failed: %w", err)
			}
			return s.ForwardAsAnthropic(markAgentIdentityTaskRecoveryTried(ctx), c, account, body, promptCacheKey, defaultMappedModel)
		}
		if previousResponseID != "" && (isOpenAICompatPreviousResponseNotFound(resp.StatusCode, upstreamMsg, respBody) || isOpenAICompatPreviousResponseUnsupported(resp.StatusCode, upstreamMsg, respBody)) {
			if isOpenAICompatPreviousResponseUnsupported(resp.StatusCode, upstreamMsg, respBody) {
				s.disableOpenAICompatSessionContinuation(ctx, c, account, promptCacheKey)
			} else {
				s.deleteOpenAICompatSessionResponseID(ctx, c, account, promptCacheKey)
			}
			logger.L().Info("openai messages: previous_response_id unavailable, retrying without continuation",
				zap.Int64("account_id", account.ID),
				zap.String("previous_response_id", truncateOpenAIWSLogValue(previousResponseID, openAIWSIDValueMaxLen)),
				zap.String("upstream_model", upstreamModel),
			)
			return s.ForwardAsAnthropic(ctx, c, account, body, promptCacheKey, defaultMappedModel)
		}
		// Grok account-switched history often fails decrypt; strip encrypted
		// reasoning once at the client-body level so failover accounts can accept
		// the multi-turn tool continuation instead of cascading 400s.
		if account.Platform == PlatformGrok &&
			isGrokInvalidEncryptedContentResponse(resp.StatusCode, respBody) &&
			!grokEncryptedContentStripRetried(ctx) {
			if strippedBody, ok := stripAnthropicThinkingSignatures(body); ok {
				logger.L().Info("openai messages: stripping thinking signatures for Grok failover retry",
					zap.Int64("account_id", account.ID),
				)
				return s.ForwardAsAnthropic(markGrokEncryptedContentStripRetried(ctx), c, account, strippedBody, promptCacheKey, defaultMappedModel)
			}
		}
		if foErr := s.failoverOpenAIUpstreamHTTPError(ctx, c, account, resp, respBody, upstreamMsg, upstreamModel); foErr != nil {
			return nil, foErr
		}
		// Non-failover error: return Anthropic-formatted error to client
		return s.handleAnthropicErrorResponse(resp, c, account, billingModel)
	}
	if account.Platform == PlatformGrok && account.Type == AccountTypeOAuth && !account.IsShadow() {
		s.updateGrokUsageFromResponse(withGrokTeamRateLimitModel(ctx, upstreamModel), account, resp.Header, resp.StatusCode)
	}

	if ((account.UsesOpenAICodexProtocol() && account.Platform != PlatformGrok) || IsOpenAIChatGPTCodexAccount(account)) && promptCacheKey != "" {
		if turnState := strings.TrimSpace(resp.Header.Get("x-codex-turn-state")); turnState != "" {
			s.bindOpenAICompatSessionTurnState(ctx, c, account, promptCacheKey, turnState)
		}
	}

	// 9. Handle normal response
	// Upstream is always streaming; choose response format based on client preference.
	var result *OpenAIForwardResult
	var handleErr error
	if clientStream {
		result, handleErr = s.handleAnthropicStreamingResponse(ctx, resp, c, account, originalModel, billingModel, upstreamModel, startTime)
	} else {
		// Client wants JSON: buffer the streaming response and assemble a JSON reply.
		result, handleErr = s.handleAnthropicBufferedStreamingResponse(resp, c, account, originalModel, billingModel, upstreamModel, startTime)
	}

	// cyber_policy：标记已设、error 已按 Anthropic 格式发给客户端。丢弃 result、返回哨兵，
	// 使 handler 落入 tokens=0 免费用量行（对齐 /v1/responses），不计费、不 failover。
	if GetOpsCyberPolicy(c) != nil {
		if handleErr == nil {
			handleErr = errOpenAICyberPolicyForwarded
		}
		return nil, handleErr
	}

	// Propagate ServiceTier and ReasoningEffort to result for billing
	if handleErr == nil && result != nil {
		if compatContinuationEnabled && promptCacheKey != "" && result.ResponseID != "" {
			s.bindOpenAICompatSessionResponseID(ctx, c, account, promptCacheKey, result.ResponseID)
		}
		if promptCacheKey != "" && anthropicDigestChain != "" {
			s.bindOpenAICompatAnthropicDigestPromptCacheKey(account, apiKeyID, anthropicDigestChain, promptCacheKey, anthropicMatchedDigestChain)
		}
		// 计费 tier 优先采用上游回显值；上游未回显时回退到最终出站 body（经过
		// fast policy filter/force 之后）里的 tier。
		if tier := resolvedOpenAIUpstreamServiceTier(c, extractOpenAIServiceTierFromBody(responsesBody)); tier != nil {
			result.ServiceTier = tier
		}
		if responsesReq.Reasoning != nil && responsesReq.Reasoning.Effort != "" {
			re := responsesReq.Reasoning.Effort
			result.ReasoningEffort = &re
		}
	}

	if handleErr == nil && account.IsShadow() && account.ParentAccountID != nil {
		notifyOpenAIAutoReset(*account.ParentAccountID)
	}

	stampOpenAIResponsesUpstreamEndpoint(c, result)
	if result != nil {
		result.FirstByteMs = firstByteTracker.Value()
	}
	return result, handleErr
}

func ensureCodexOAuthInstructionsField(reqBody map[string]any) {
	if reqBody == nil {
		return
	}
	if value, ok := reqBody["instructions"]; !ok || value == nil {
		reqBody["instructions"] = ""
		return
	}
	if _, ok := reqBody["instructions"].(string); !ok {
		reqBody["instructions"] = ""
	}
}

// handleAnthropicErrorResponse reads an upstream error and returns it in
// Anthropic error format.
func (s *OpenAIGatewayService) handleAnthropicErrorResponse(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	requestedModel ...string,
) (*OpenAIForwardResult, error) {
	return s.handleCompatErrorResponse(resp, c, account, writeAnthropicError, requestedModel...)
}

// handleAnthropicBufferedStreamingResponse reads all Responses SSE events from
// the upstream streaming response, finds the terminal event (response.completed
// / response.incomplete / response.failed), converts the complete response to
// Anthropic Messages JSON format, and writes it to the client.
// This is used when the client requested stream=false but the upstream is always
// streaming.
func (s *OpenAIGatewayService) handleAnthropicBufferedStreamingResponse(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	startTime time.Time,
) (*OpenAIForwardResult, error) {
	if account != nil && account.IsOpenAISiwc() {
		return s.handleOpenAISiwcResponse(c.Request.Context(), resp, c, account, "messages", false, originalModel, billingModel, upstreamModel, startTime)
	}
	bufferedExcel := excelBufferedProtocolRepairBody(resp.Body)
	startTime = responseFirstByteTracker(resp, startTime).start
	requestID := resp.Header.Get("x-request-id")

	var payload []byte
	terminalPayload := &payload
	if account.IsBasispointsExcelShadow() {
		terminalPayload = nil
	}
	finalResponse, usage, acc, prior, err := s.readOpenAICompatBufferedTerminal(resp, c, account, "openai messages buffered", requestID, terminalPayload)
	if err != nil {
		if IsModelRouterBlocked(err) {
			return nil, err
		}
		if account.IsBasispointsExcelShadow() {
			return nil, writeExcelCompatTerminalError(c, "messages", "invalid upstream stream", excelBlankErrorCode(err))
		}
		var readErr *openAICompatBufferedReadError
		if errors.As(err, &readErr) && readErr != nil {
			return nil, readErr.cause
		}
		return nil, err
	}

	if finalResponse == nil {
		writeAnthropicError(c, http.StatusBadGateway, "api_error", "Upstream stream ended without a terminal response event")
		return nil, fmt.Errorf("upstream stream ended without terminal event")
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	prior.apply(observer)
	observer.Observe(finalResponse.Model, true)
	observer.ObserveServiceTier(finalResponse.ServiceTier, true)

	if account.IsBasispointsExcelShadow() && !excelCompatTerminalAccepted(finalResponse) {
		return nil, writeExcelCompatTerminalError(c, "messages", "response."+strings.TrimSpace(finalResponse.Status), excelResponseErrorCode(finalResponse))
	}
	if strings.TrimSpace(finalResponse.Status) == "failed" {
		if _, explicit := openAIExplicitStreamFailureStatus(payload); !explicit {
			payload, _ = json.Marshal(gin.H{"type": "response.failed", "response": finalResponse})
		}
		message := openAICompatFailedResponseMessage(finalResponse)
		explicitHandled, failover := s.handleOpenAIExplicitStreamFailure(c, account, payload, message, resp.Header, upstreamModel, false)
		if failover != nil {
			return nil, failover
		}
		if hit, code, msg := detectOpenAICyberPolicy(payload); hit {
			MarkOpsCyberPolicy(c, CyberPolicyMark{
				Code:           code,
				Message:        msg,
				Body:           truncateString(string(payload), 4096),
				UpstreamStatus: http.StatusOK,
				UpstreamInTok:  usage.InputTokens,
				UpstreamOutTok: usage.OutputTokens,
			})
			clientMsg := msg
			if clientMsg == "" {
				clientMsg = "Request blocked by upstream cyber-security policy"
			}
			writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", clientMsg)
			return nil, fmt.Errorf("openai cyber_policy: %s", msg)
		}
		if !explicitHandled && openAIStreamFailedEventShouldFailover(payload, message) {
			return nil, s.newOpenAIStreamFailoverErrorWithModel(c, account, false, requestID, payload, message, upstreamModel, resp.Header)
		}
		if !explicitHandled {
			message = s.recordOpenAIStreamUpstreamError(c, account, false, requestID, "http_error", payload, message)
		}
		// 统一走语义状态推断 + body 归一化（与 /v1/responses 路径一致），
		// 使按错误码配置的透传规则可命中。
		if status, errType, errMsg, matched := applyOpenAIStreamFailedErrorPassthroughRule(
			c, account.Platform, payload, message,
		); matched {
			if errMsg == "" {
				errMsg = message
			}
			MarkResponseCommitted(c)
			writeAnthropicError(c, status, errType, errMsg)
			return nil, fmt.Errorf("upstream response failed (passthrough): %s", errMsg)
		}
		writeAnthropicError(c, http.StatusBadGateway, "api_error", message)
		return nil, fmt.Errorf("upstream response failed: %s", message)
	}
	if strings.TrimSpace(finalResponse.Status) == "completed" {
		logOpenAISuccessMissingUsage(c.Request.Context(), c, account, resp, &usage, "response.completed", false)
	}

	// When the terminal event has an empty output array, reconstruct from
	// accumulated delta events so the client receives the full content.
	acc.SupplementResponseOutput(finalResponse)
	if bufferedExcel {
		finalResponse = excelAnthropicRefusalResponse(excelBufferedVisibleReasoningResponse(finalResponse))
	}

	anthropicResp := apicompat.ResponsesToAnthropic(finalResponse, compositeClientModel(c.Request.Context(), originalModel))

	if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.JSON(http.StatusOK, anthropicResp)

	result := &OpenAIForwardResult{
		RequestID:                     requestID,
		ResponseID:                    finalResponse.ID,
		Usage:                         usage,
		Model:                         originalModel,
		BillingModel:                  billingModel,
		UpstreamModel:                 upstreamModel,
		UpstreamResponseModel:         observedUpstreamResponseModel(c),
		UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
		UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
		Stream:                        false,
		Duration:                      time.Since(startTime),
	}
	// Grok /v1/messages uses Responses upstream; count native search for surcharge.
	if account != nil && account.IsGrok() && finalResponse != nil {
		if body, err := json.Marshal(finalResponse); err == nil {
			if n := countGrokNativeSearchCallsFromJSONBytes(body); n > 0 {
				result.SearchCount = n
			}
		}
	}
	return result, nil
}

func isOpenAICompatResponsesTerminalEvent(eventType string) bool {
	switch strings.TrimSpace(eventType) {
	case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled", "error":
		return true
	default:
		return false
	}
}

type openAIMessagesImageUsageSource struct {
	inputFromTool  bool
	outputFromTool bool
}

func openAIMessagesImageTokensWithPresence(value gjson.Result, paths ...string) (int, bool) {
	for _, path := range paths {
		reported := value.Get(path)
		if reported.Type != gjson.Number {
			continue
		}
		tokens := reported.Int()
		if tokens >= 0 && float64(tokens) == reported.Float() && int64(int(tokens)) == tokens {
			return int(tokens), true
		}
	}
	return 0, false
}

// Messages treats bare error events as terminal snapshots too. Keep this policy
// local, including presence-aware image details and the inner response's priority.
func (s *OpenAIGatewayService) parseOpenAIMessagesStreamUsage(payload []byte, eventType string, usage *OpenAIUsage, imageSource *openAIMessagesImageUsageSource) {
	terminal := isOpenAICompatResponsesTerminalEvent(eventType)
	if !terminal && !bytes.Contains(payload, []byte(`"usage"`)) {
		return
	}
	container := gjson.ParseBytes(payload)
	if response := container.Get("response"); terminal && response.Get("usage").IsObject() {
		container = response
	}
	parsed, ok, standard := extractOpenAIUsageSnapshotFromJSONBytes([]byte(container.Raw))
	if !ok {
		return
	}
	if !standard {
		if parsed.ImageInputTokens > 0 && parsed.ImageInputTokens >= usage.ImageInputTokens {
			imageSource.inputFromTool = true
		}
		if parsed.ImageOutputTokens > 0 && parsed.ImageOutputTokens >= usage.ImageOutputTokens {
			imageSource.outputFromTool = true
		}
		mergeOpenAIUsageSnapshot(usage, &parsed)
		return
	}

	imageInputReported, imageOutputReported := false, false
	imageInputFromTool, imageOutputFromTool := false, false
	for _, path := range []string{"", "response", "data", "data.response"} {
		candidate := container
		if path != "" {
			candidate = container.Get(path)
		}
		usageContainer := candidate.Get("usage")
		if !usageContainer.IsObject() {
			continue
		}
		value := usageContainer
		if nested := value.Get("usage"); nested.IsObject() {
			value = nested
		}
		input, inputPresent := openAIMessagesImageTokensWithPresence(value, "input_tokens_details.image_tokens", "prompt_tokens_details.image_tokens")
		output, outputPresent := openAIMessagesImageTokensWithPresence(value, "output_tokens_details.image_tokens", "completion_tokens_details.image_tokens")
		for _, toolUsage := range []gjson.Result{usageContainer.Get("tool_usage.image_gen"), candidate.Get("tool_usage.image_gen")} {
			if !inputPresent {
				input, inputPresent = openAIMessagesImageTokensWithPresence(toolUsage, "input_tokens_details.image_tokens")
				imageInputFromTool = inputPresent
			}
			if !outputPresent {
				output, outputPresent = openAIMessagesImageTokensWithPresence(toolUsage, "output_tokens_details.image_tokens")
				imageOutputFromTool = outputPresent
			}
		}
		parsed.ImageInputTokens, imageInputReported = input, inputPresent
		parsed.ImageOutputTokens, imageOutputReported = output, outputPresent
		break
	}
	if !terminal {
		mergeOpenAIUsageNonZero(usage, parsed)
		if parsed.ImageInputTokens > 0 {
			imageSource.inputFromTool = imageInputFromTool
		}
		if parsed.ImageOutputTokens > 0 {
			imageSource.outputFromTool = imageOutputFromTool
		}
		return
	}
	if !openAIUsageHasTokens(&parsed) && openAIUsageHasTokens(usage) {
		return
	}
	// Ordinary image details belong to the aggregate and cannot outlive a lower
	// authoritative total. Hosted-tool measurements have an independent scope.
	if !imageInputReported && parsed.ImageInputTokens == 0 && (imageSource.inputFromTool || usage.ImageInputTokens <= parsed.InputTokens) {
		parsed.ImageInputTokens = usage.ImageInputTokens
	}
	if !imageOutputReported && parsed.ImageOutputTokens == 0 && (imageSource.outputFromTool || usage.ImageOutputTokens <= parsed.OutputTokens) {
		parsed.ImageOutputTokens = usage.ImageOutputTokens
	}
	*usage = parsed
}

func (s *OpenAIGatewayService) recordOpenAIMessagesStreamUpstreamError(c *gin.Context, account *Account, upstreamRequestID, kind, message string, payload ...[]byte) {
	var body []byte
	if len(payload) > 0 {
		body = payload[0]
	}
	s.recordOpenAIStreamUpstreamError(c, account, false, upstreamRequestID, kind, body, message)
}

// A non-retryable bare error can precede response.failed, which carries the
// authoritative HTTP status. Retain it as the fallback if no terminal arrives.
func shouldDeferOpenAICompatBareError(payload string, outputStarted ...bool) bool {
	if gjson.Get(payload, "type").String() != "error" {
		return false
	}
	body := []byte(payload)
	if hit, _, _ := detectOpenAICyberPolicy(body); hit {
		return false
	}
	return (len(outputStarted) > 0 && outputStarted[0]) || !openAIStreamErrorEventShouldFailover(body, extractOpenAISSEErrorMessage(body))
}

func isOpenAICompatDoneSentinelLine(line string) bool {
	payload, ok := extractOpenAISSEDataLine(line)
	return ok && strings.TrimSpace(payload) == "[DONE]"
}

// openAICompatBufferedReadError 只标记错误发生在上游响应体读取阶段；
// 具体端点自行决定是否允许重放请求，避免共享读取器扩大重试范围。
type openAICompatBufferedReadError struct {
	cause error
}

func (e *openAICompatBufferedReadError) Error() string { return e.cause.Error() }
func (e *openAICompatBufferedReadError) Unwrap() error { return e.cause }

func openAICompatTerminalResponse(event *apicompat.ResponsesStreamEvent, payload []byte) *apicompat.ResponsesResponse {
	if event == nil {
		return nil
	}
	if event.Response != nil {
		if _, explicit := openAIExplicitStreamFailureStatus(payload); explicit {
			event.Response.Status = "failed"
		}
		return event.Response
	}
	switch strings.TrimSpace(event.Type) {
	case "response.failed", "error":
		message := extractOpenAISSEErrorMessage(payload)
		if message == "" {
			message = "Upstream response failed"
		}
		return &apicompat.ResponsesResponse{
			Status: "failed",
			Error:  &apicompat.ResponsesError{Code: event.Code, Message: message},
		}
	default:
		return nil
	}
}

func openAICompatBufferedPriorModel(event *apicompat.ResponsesStreamEvent) (string, bool) {
	if event == nil || event.Response == nil || isOpenAICompatResponsesTerminalEvent(event.Type) {
		return "", false
	}
	model := strings.TrimSpace(event.Response.Model)
	if model == "" {
		return "", false
	}
	return model, true
}

// openAICompatPriorModelAudit 是一次缓冲读取的固定大小审计状态。
// 只有 Grok 折叠非终止 model：保留一条按既有上限截断的声明和冲突位。
// 后面的不同声明只置冲突，不按事件数量或原文长度继续保存。
type openAICompatPriorModelAudit struct {
	enabled  bool
	observer upstreamResponseModelObserver
}

func newOpenAICompatPriorModelAudit(account *Account) openAICompatPriorModelAudit {
	return openAICompatPriorModelAudit{enabled: account != nil && account.IsGrok()}
}

func (a *openAICompatPriorModelAudit) record(event *apicompat.ResponsesStreamEvent) {
	if a == nil || !a.enabled {
		return
	}
	model, ok := openAICompatBufferedPriorModel(event)
	if !ok {
		return
	}
	a.observer.Observe(model, false)
}

func (a openAICompatPriorModelAudit) apply(observer *upstreamResponseModelObserver) {
	if !a.enabled || observer == nil {
		return
	}
	if a.observer.first != "" {
		observer.Observe(a.observer.first, false)
	}
	if a.observer.conflict {
		observer.conflict = true
	}
}

func (s *OpenAIGatewayService) readOpenAICompatBufferedTerminal(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	logPrefix string,
	requestID string,
	terminalPayload ...*[]byte,
) (*apicompat.ResponsesResponse, OpenAIUsage, *apicompat.BufferedResponseAccumulator, openAICompatPriorModelAudit, error) {
	captureTerminalPayload := func(payload string) {
		if len(terminalPayload) > 0 && terminalPayload[0] != nil {
			*terminalPayload[0] = []byte(payload)
		}
	}
	acc := apicompat.NewBufferedResponseAccumulator()
	acc.XAIServerSideSearch = account != nil && account.IsGrok()
	outputSlots := &openAICompatOutputSlots{xaiServerSideSearch: acc.XAIServerSideSearch}
	var usage OpenAIUsage
	if resp == nil || resp.Body == nil {
		return nil, usage, acc, openAICompatPriorModelAudit{}, errors.New("upstream response body is nil")
	}
	prior := newOpenAICompatPriorModelAudit(account)
	recordPrior := func(event *apicompat.ResponsesStreamEvent) {
		prior.record(event)
	}
	var pendingResponse *apicompat.ResponsesResponse
	var pendingPayload string
	pendingTerminal := func() (*apicompat.ResponsesResponse, OpenAIUsage, *apicompat.BufferedResponseAccumulator, openAICompatPriorModelAudit, error) {
		if pendingResponse != nil {
			captureTerminalPayload(pendingPayload)
		}
		return pendingResponse, usage, acc, prior, nil
	}

	scanner := s.newUpstreamSSEScanner(resp.Body)

	streamInterval := time.Duration(0)
	if s.cfg != nil && s.cfg.Gateway.StreamDataIntervalTimeout > 0 {
		streamInterval = time.Duration(s.cfg.Gateway.StreamDataIntervalTimeout) * time.Second
	}
	var timeoutCh <-chan time.Time
	var timeoutTimer *time.Timer
	resetTimeout := func() {
		if streamInterval <= 0 {
			return
		}
		if timeoutTimer == nil {
			timeoutTimer = time.NewTimer(streamInterval)
			timeoutCh = timeoutTimer.C
			return
		}
		if !timeoutTimer.Stop() {
			select {
			case <-timeoutTimer.C:
			default:
			}
		}
		timeoutTimer.Reset(streamInterval)
	}
	stopTimeout := func() {
		if timeoutTimer == nil {
			return
		}
		if !timeoutTimer.Stop() {
			select {
			case <-timeoutTimer.C:
			default:
			}
		}
	}
	resetTimeout()
	defer stopTimeout()

	type scanEvent struct {
		line string
		err  error
	}
	events := make(chan scanEvent, 16)
	done := make(chan struct{})
	queueBudget := newSSEQueueBudget(s.cfg)
	go func() {
		defer close(events)
		for scanner.Scan() {
			if !queueBudget.acquire(len(scanner.Bytes()), done) {
				return
			}
			select {
			case events <- scanEvent{line: scanner.Text()}:
			case <-done:
				queueBudget.release(len(scanner.Bytes()))
				return
			}
		}
		if err := scanner.Err(); err != nil {
			select {
			case events <- scanEvent{err: err}:
			case <-done:
			}
		}
	}()
	defer close(done)

	var parser openAICompatSSEFrameParser
	for {
		select {
		case ev, ok := <-events:
			if ok {
				queueBudget.release(len(ev.line))
			}
			if !ok {
				if frame, ok := parser.Finish(); ok {
					payload := openAICompatPayloadWithEventType(frame.Data, frame.EventType)
					payload = string(restoreCodexToolNamesFromContext(c, []byte(payload)))
					outputSlots.Observe([]byte(payload))
					var event apicompat.ResponsesStreamEvent
					if err := json.Unmarshal([]byte(payload), &event); err == nil {
						s.parseSSEUsageBytesWithType([]byte(payload), event.Type, &usage)
						acc.ProcessEvent(&event)
						recordPrior(&event)
						if response := openAICompatTerminalResponse(&event, []byte(payload)); isOpenAICompatResponsesTerminalEvent(event.Type) && response != nil {
							if _, explicit := openAIExplicitStreamFailureStatus([]byte(payload)); pendingResponse != nil && !explicit {
								return pendingTerminal()
							}
							if event.Usage != nil {
								usage = copyOpenAIUsageFromResponsesUsage(event.Usage)
								if response.Usage == nil {
									response.Usage = event.Usage
								}
							}
							if response.Usage != nil {
								usage = copyOpenAIUsageFromResponsesUsage(response.Usage)
							}
							outputSlots.fillTerminalOutput(event.Type, response)
							captureTerminalPayload(payload)
							return response, usage, acc, prior, nil
						}
					}
				}
				return pendingTerminal()
			}
			resetTimeout()
			if ev.err != nil {
				if !errors.Is(ev.err, context.Canceled) && !errors.Is(ev.err, context.DeadlineExceeded) {
					logger.L().Warn(logPrefix+": read error",
						zap.Error(ev.err),
						zap.String("request_id", requestID),
					)
				}
				return nil, usage, acc, prior, &openAICompatBufferedReadError{cause: ev.err}
			}

			if isOpenAICompatDoneSentinelLine(ev.line) {
				return pendingTerminal()
			}
			frame, ok := parser.AddLine(ev.line)
			if !ok {
				continue
			}
			payload := openAICompatPayloadWithEventType(frame.Data, frame.EventType)
			payload = string(restoreCodexToolNamesFromContext(c, []byte(payload)))
			outputSlots.Observe([]byte(payload))

			var event apicompat.ResponsesStreamEvent
			if err := json.Unmarshal([]byte(payload), &event); err != nil {
				logger.L().Warn(logPrefix+": failed to parse event",
					zap.Error(err),
					zap.String("request_id", requestID),
				)
				continue
			}
			s.parseSSEUsageBytesWithType([]byte(payload), event.Type, &usage)

			acc.ProcessEvent(&event)
			recordPrior(&event)

			if response := openAICompatTerminalResponse(&event, []byte(payload)); isOpenAICompatResponsesTerminalEvent(event.Type) && response != nil {
				if len(terminalPayload) > 0 && terminalPayload[0] != nil && shouldDeferOpenAICompatBareError(payload) {
					pendingResponse, pendingPayload = response, payload
					continue
				}
				if _, explicit := openAIExplicitStreamFailureStatus([]byte(payload)); pendingResponse != nil && !explicit {
					return pendingTerminal()
				}
				if event.Usage != nil {
					usage = copyOpenAIUsageFromResponsesUsage(event.Usage)
					if response.Usage == nil {
						response.Usage = event.Usage
					}
				}
				if response.Usage != nil {
					usage = copyOpenAIUsageFromResponsesUsage(response.Usage)
				}
				outputSlots.fillTerminalOutput(event.Type, response)
				captureTerminalPayload(payload)
				return response, usage, acc, prior, nil
			}

		case <-timeoutCh:
			_ = resp.Body.Close()
			logger.L().Warn(logPrefix+": data interval timeout",
				zap.String("request_id", requestID),
				zap.Duration("interval", streamInterval),
			)
			return nil, usage, acc, prior, fmt.Errorf("stream data interval timeout")
		}
	}
}

// anthropicStreamEventHasOutput recognizes content prepared for the client, not
// stream metadata, empty block boundaries, signatures, or termination events.
func anthropicStreamEventHasOutput(event apicompat.AnthropicStreamEvent) bool {
	switch event.Type {
	case "content_block_start":
		if event.ContentBlock == nil {
			return false
		}
		switch block := event.ContentBlock; block.Type {
		case "text":
			return block.Text != ""
		case "thinking":
			return block.Thinking != ""
		case "tool_use", "server_tool_use":
			return strings.TrimSpace(block.ID) != "" && strings.TrimSpace(block.Name) != ""
		}
	case "content_block_delta":
		if event.Delta == nil {
			return false
		}
		switch delta := event.Delta; delta.Type {
		case "text_delta":
			return delta.Text != ""
		case "thinking_delta":
			return delta.Thinking != ""
		case "input_json_delta":
			return delta.PartialJSON != ""
		}
	}
	return false
}

// anthropicStreamDataHasOutput applies the same output predicate to native and
// converted SSE payloads. The payload type takes precedence over the event field.
func anthropicStreamDataHasOutput(eventType, data string) bool {
	var event apicompat.AnthropicStreamEvent
	if json.Unmarshal([]byte(data), &event) != nil {
		return false
	}
	if event.Type == "" {
		event.Type = strings.TrimSpace(eventType)
	}
	return anthropicStreamEventHasOutput(event)
}

// Bound the timing side channel independently of the passthrough scanner's
// per-line limit. An oversized unfinished frame makes first-output timing unknown
// for the rest of this stream without affecting forwarded bytes or usage.
const maxAnthropicFirstOutputFrameBytes = 1 << 20

type anthropicFirstOutputObserver struct {
	parser     openAICompatSSEFrameParser
	frameBytes int
	stopped    bool
}

func (o *anthropicFirstOutputObserver) stop() {
	o.parser = openAICompatSSEFrameParser{}
	o.frameBytes = 0
	o.stopped = true
}

func (o *anthropicFirstOutputObserver) AddLine(line string) bool {
	if o.stopped {
		return false
	}
	if len(line)+1 > maxAnthropicFirstOutputFrameBytes-o.frameBytes {
		o.stop()
		return false
	}
	o.frameBytes += len(line) + 1
	frame, ok := o.parser.AddLine(line)
	if line == "" {
		o.frameBytes = 0
	}
	if ok && anthropicStreamDataHasOutput(frame.EventType, frame.Data) {
		o.stop()
		return true
	}
	return false
}

func (o *anthropicFirstOutputObserver) Finish() bool {
	if o.stopped {
		return false
	}
	frame, ok := o.parser.Finish()
	o.stop()
	return ok && anthropicStreamDataHasOutput(frame.EventType, frame.Data)
}

func anthropicSSEHasOutput(data []byte) bool {
	var parser openAICompatSSEFrameParser
	for _, line := range strings.Split(string(data), "\n") {
		if frame, ok := parser.AddLine(strings.TrimSuffix(line, "\r")); ok && anthropicStreamDataHasOutput(frame.EventType, frame.Data) {
			return true
		}
	}
	frame, ok := parser.Finish()
	return ok && anthropicStreamDataHasOutput(frame.EventType, frame.Data)
}

// handleAnthropicStreamingResponse reads Responses SSE events from upstream,
// converts each to Anthropic SSE events, and writes them to the client.
// When StreamKeepaliveInterval is configured, it uses a goroutine + channel
// pattern to send Anthropic ping events during periods of upstream silence,
// preventing proxy/client timeout disconnections.
func (s *OpenAIGatewayService) handleAnthropicStreamingResponse(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	startTime time.Time,
) (*OpenAIForwardResult, error) {
	if account != nil && account.IsOpenAISiwc() {
		return s.handleOpenAISiwcResponse(ctx, resp, c, account, "messages", true, originalModel, billingModel, upstreamModel, startTime)
	}
	beginOpenAIStreamAttemptOutput(c)
	requestID := resp.Header.Get("x-request-id")
	writeStreamHeaders := s.newStreamHeaderWriter(c, resp.Header)

	state := apicompat.NewResponsesEventToAnthropicState()
	state.Model = compositeClientModel(c.Request.Context(), originalModel)
	state.XAIServerSideSearch = account != nil && account.IsGrok()
	var usage OpenAIUsage
	var imageUsageSource openAIMessagesImageUsageSource
	responseID := ""
	var firstTokenMs *int
	clientDisconnected := false
	clientOutputStarted := false
	var streamFailoverErr error
	var streamNonFailoverErr error
	terminalEventType := ""
	searchCount := 0
	streamSearchSeen := make(map[string]struct{})
	countSearch := account != nil && account.IsGrok()
	bufferedExcel := excelBufferedProtocolRepairBody(resp.Body)
	rectifier, rectifierEnabled := getOpenAIStreamFirstTokenRectifier(ctx)
	if bufferedExcel {
		rectifierEnabled = false
	}
	firstByteTracker := streamResponseTiming(resp, startTime)
	startTime = firstByteTracker.start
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

	scanner := s.newUpstreamSSEScanner(resp.Body)

	streamInterval := time.Duration(0)
	if s.cfg != nil && s.cfg.Gateway.StreamDataIntervalTimeout > 0 {
		streamInterval = time.Duration(s.cfg.Gateway.StreamDataIntervalTimeout) * time.Second
	}
	var intervalTicker *time.Ticker
	if streamInterval > 0 {
		intervalTicker = time.NewTicker(streamInterval)
		defer intervalTicker.Stop()
	}
	var intervalCh <-chan time.Time
	if intervalTicker != nil {
		intervalCh = intervalTicker.C
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}

	recordOutput := func(event apicompat.AnthropicStreamEvent) {
		if firstTokenMs != nil || !anthropicStreamEventHasOutput(event) {
			return
		}
		first, stream := firstByteTracker.RecordOutputAt(time.Now())
		firstTokenMs = first
		if first != nil {
			SetOpsLatencyMs(c, OpsTimeToFirstTokenMsKey, int64(*first))
		}
		if stream != nil {
			SetOpsLatencyMs(c, OpsStreamFirstEventLatencyMsKey, int64(*stream))
		}
	}

	// resultWithUsage builds the final result snapshot.
	resultWithUsage := func() *OpenAIForwardResult {
		first, stream := firstByteTracker.OutputLatencies()
		out := &OpenAIForwardResult{
			RequestID:                     requestID,
			ResponseID:                    responseID,
			Usage:                         usage,
			Model:                         originalModel,
			BillingModel:                  billingModel,
			UpstreamModel:                 upstreamModel,
			UpstreamResponseModel:         observedUpstreamResponseModel(c),
			UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
			UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
			Stream:                        true,
			Duration:                      time.Since(startTime),
			FirstByteMs:                   firstByteTracker.Value(),
			FirstTokenMs:                  first,
			StreamFirstEventMs:            stream,
			ClientDisconnect:              clientDisconnected,
		}
		if searchCount > 0 {
			out.SearchCount = searchCount
		}
		return out
	}

	// Until the first content_block_delta the translated prelude is held, so a
	// failure before any content reaches the client still fails over and the
	// next attempt starts a fresh message.
	var held strings.Builder
	emit := func(sse string, release bool) error {
		if !clientOutputStarted && !release {
			_, _ = held.WriteString(sse)
			return nil
		}
		writeStreamHeaders()
		if held.Len() > 0 {
			sse = held.String() + sse
			held.Reset()
		}
		if _, err := fmt.Fprint(c.Writer, sse); err != nil {
			return err
		}
		clientOutputStarted = true
		return nil
	}
	// A failure that does not fail over still shows the client the prelude it
	// would have seen without holding.
	releaseHeld := func() {
		if held.Len() > 0 && !clientDisconnected && emit("", true) == nil {
			c.Writer.Flush()
		}
	}

	// processDataLine handles a single "data: ..." SSE line from upstream.
	processDataLine := func(payload string) bool {
		payload = string(restoreCodexToolNamesFromContext(c, []byte(payload)))
		if countSearch {
			searchCount += countGrokNativeSearchCallsInSSEDataDedup([]byte(payload), streamSearchSeen)
			searchCount = grokSearchCountWithTerminalUsage(searchCount, []byte(payload))
		}

		var event apicompat.ResponsesStreamEvent
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			logger.L().Warn("openai messages stream: failed to parse event",
				zap.Error(err),
				zap.String("request_id", requestID),
			)
			return false
		}
		observer.ObserveOpenAI([]byte(payload), event.Type)

		eventType := strings.TrimSpace(event.Type)
		isBareErrorEvent := eventType == "error"
		isTerminalEvent := isOpenAICompatResponsesTerminalEvent(eventType) || isBareErrorEvent
		s.parseOpenAIMessagesStreamUsage([]byte(payload), eventType, &usage, &imageUsageSource)
		if isTerminalEvent {
			terminalEventType = eventType
			if event.Response != nil {
				if id := strings.TrimSpace(event.Response.ID); id != "" {
					responseID = id
				}
			}
		}

		if account.IsBasispointsExcelShadow() && excelCompatEventFailed(&event) {
			streamNonFailoverErr = writeExcelCompatTerminalError(c, "messages", event.Type, firstNonEmpty(event.Code, excelResponseErrorCode(event.Response)))
			clientDisconnected = true // Do not emit a successful message_stop after error.
			return true
		}
		if streamErrorKind := openAIStreamUpstreamErrorKind(payload, event.Type); streamErrorKind != "" {
			outputStarted := openAIStreamClientOutputStarted(c, clientOutputStarted)
			payloadBytes := []byte(payload)
			message := extractOpenAISSEErrorMessage(payloadBytes)
			if message == "" {
				message = "OpenAI stream returned an upstream error event"
			}
			// cyber_policy 致命不可重试：标记供 handler 事后记录；以 Anthropic SSE error 事件
			// 回写让客户端感知并停止重试（F4），丢弃后续转换输出。
			if eventType == "response.failed" || isBareErrorEvent {
				payloadBytes := []byte(payload)
				explicitHandled, failover := s.handleOpenAIExplicitStreamFailure(c, account, payloadBytes, message, resp.Header, upstreamModel, outputStarted)
				if failover != nil {
					streamFailoverErr = failover
					return true
				}
				if hit, code, msg := detectOpenAICyberPolicy(payloadBytes); hit {
					MarkOpsCyberPolicy(c, CyberPolicyMark{
						Code:           code,
						Message:        msg,
						Body:           truncateString(payload, 4096),
						UpstreamStatus: http.StatusOK,
						UpstreamInTok:  usage.InputTokens,
						UpstreamOutTok: usage.OutputTokens,
					})
					if !clientDisconnected {
						clientMsg := msg
						if clientMsg == "" {
							clientMsg = "Request blocked by upstream cyber-security policy"
						}
						if emit(buildAnthropicStreamErrorSSE("invalid_request_error", clientMsg), true) == nil {
							c.Writer.Flush()
						}
						clientDisconnected = true
					}
					return true
				}
				message := extractOpenAISSEErrorMessage(payloadBytes)
				// Once Anthropic output has started, switching accounts would splice
				// two model streams together. Surface a proper Anthropic error event
				// instead of returning a failover error that the handler cannot retry.
				shouldFailover := openAIStreamFailedEventShouldFailover(payloadBytes, message)
				if isBareErrorEvent {
					shouldFailover = openAIStreamErrorEventShouldFailover(payloadBytes, message)
				}
				if !explicitHandled && !openAIStreamClientOutputStarted(c, clientOutputStarted) && shouldFailover {
					streamFailoverErr = s.newOpenAIStreamFailoverErrorWithModel(c, account, false, requestID, payloadBytes, message, upstreamModel, resp.Header)
					return true
				}
				if !explicitHandled {
					s.handleOpenAIStreamTerminalAccountSideEffects(c, account, payloadBytes, message, resp.Header, upstreamModel)
					message = s.recordOpenAIStreamUpstreamError(c, account, false, requestID, "http_error", payloadBytes, message)
				}
				errStatus, errType, errMsg := http.StatusBadGateway, "api_error", message
				// 统一走语义状态推断 + body 归一化（与 /v1/responses 路径一致），
				// 使按错误码配置的透传规则可命中。
				if status, et, em, matched := applyOpenAIStreamFailedErrorPassthroughRule(
					c, account.Platform, payloadBytes, message,
				); matched {
					if em == "" {
						em = errMsg
					}
					errStatus, errType, errMsg = status, et, em
					MarkResponseCommitted(c)
				}

				if !clientDisconnected {
					if !outputStarted && held.Len() == 0 && !c.Writer.Written() {
						writeAnthropicError(c, errStatus, errType, errMsg)
						clientOutputStarted = true
					} else if emit(buildAnthropicStreamErrorSSE(errType, errMsg), true) == nil {
						c.Writer.Flush()
					}
				}
				streamNonFailoverErr = fmt.Errorf("upstream response failed: %s", errMsg)
				return true
			}
			// response.failed 与 bare error 只有在尚无客户端语义输出时才允许切号，
			// 避免把两个账号的 Anthropic 流拼接到同一响应。
			if !openAIStreamClientOutputStarted(c, clientOutputStarted) && openAIStreamFailedEventShouldFailover(payloadBytes, message) {
				streamFailoverErr = s.newOpenAIStreamFailoverError(c, account, false, requestID, payloadBytes, message, resp.Header)
				return true
			}
			message = s.recordOpenAIStreamUpstreamError(c, account, false, requestID, streamErrorKind, payloadBytes, message)
			errStatus, errType, errMsg := http.StatusBadGateway, "api_error", message
			// 统一走语义状态推断 + body 归一化（与 /v1/responses 路径一致），
			// 使按错误码配置的透传规则可命中。
			if status, et, em, matched := applyOpenAIStreamFailedErrorPassthroughRule(
				c, account.Platform, payloadBytes, message,
			); matched {
				if em == "" {
					em = errMsg
				}
				errStatus, errType, errMsg = status, et, em
				MarkResponseCommitted(c)
			}
			if !clientDisconnected {
				if !outputStarted && !c.Writer.Written() {
					writeAnthropicError(c, errStatus, errType, errMsg)
					clientOutputStarted = true
				} else {
					writeStreamHeaders()
					if _, err := fmt.Fprint(c.Writer, buildAnthropicStreamErrorSSE(errType, errMsg)); err == nil {
						c.Writer.Flush()
					}
				}
			}
			streamNonFailoverErr = fmt.Errorf("upstream response failed: %s", errMsg)
			return true
		}

		// Project a copy only at this channel's compatibility boundary.
		conversionEvent := event
		if bufferedExcel {
			conversionEvent = excelAnthropicRefusalEvent(event, []byte(payload))
		}
		if isTerminalEvent {
			// The client and billing must observe the same reconciled snapshot,
			// including a retained progressive snapshot after an empty terminal.
			terminalUsage := &apicompat.ResponsesUsage{
				InputTokens:              usage.InputTokens,
				OutputTokens:             usage.OutputTokens,
				CacheCreationInputTokens: usage.CacheCreationInputTokens,
				InputTokensDetails:       &apicompat.ResponsesInputTokensDetails{CachedTokens: usage.CacheReadInputTokens},
			}
			conversionEvent.Usage = terminalUsage
			if conversionEvent.Response != nil {
				response := *conversionEvent.Response
				response.Usage = terminalUsage
				conversionEvent.Response = &response
			}
		}
		events := apicompat.ResponsesEventToAnthropicEvents(&conversionEvent, state)
		if !clientDisconnected {
			for _, evt := range events {
				sse, err := apicompat.ResponsesAnthropicEventToSSE(evt)
				if err != nil {
					logger.L().Warn("openai messages stream: failed to marshal event",
						zap.Error(err),
						zap.String("request_id", requestID),
					)
					continue
				}
				recordOutput(evt)
				if err := emit(sse, isTerminalEvent || evt.Type == "content_block_delta"); err != nil {
					clientDisconnected = true
					logger.L().Info("openai messages stream: client disconnected, continuing to drain upstream for billing",
						zap.String("request_id", requestID),
					)
					break
				}
			}
		}
		// gin's Flush commits the 200 header first; flushing while the prelude
		// is held would make the attempt ineligible for failover.
		if clientOutputStarted && len(events) > 0 && !clientDisconnected {
			c.Writer.Flush()
		}
		return isTerminalEvent
	}

	// finalizeStream sends any remaining Anthropic events and returns the result.
	finalizeStream := func() (*OpenAIForwardResult, error) {
		if streamFailoverErr != nil {
			return resultWithUsage(), streamFailoverErr
		}
		if streamNonFailoverErr != nil {
			return resultWithUsage(), streamNonFailoverErr
		}
		if finalEvents := apicompat.FinalizeResponsesAnthropicStream(state); len(finalEvents) > 0 && !clientDisconnected {
			for _, evt := range finalEvents {
				sse, err := apicompat.ResponsesAnthropicEventToSSE(evt)
				if err != nil {
					continue
				}
				recordOutput(evt)
				if err := emit(sse, true); err != nil {
					clientDisconnected = true
					logger.L().Info("openai messages stream: client disconnected during final flush",
						zap.String("request_id", requestID),
					)
					break
				}
			}
			if !clientDisconnected {
				c.Writer.Flush()
			}
		}
		logOpenAISuccessMissingUsage(c.Request.Context(), c, account, resp, &usage, terminalEventType, clientDisconnected)
		return resultWithUsage(), nil
	}

	// handleScanErr logs scanner errors if meaningful.
	handleScanErr := func(err error) {
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			logger.L().Warn("openai messages stream: read error",
				zap.Error(err),
				zap.String("request_id", requestID),
			)
		}
	}
	pendingBareError := ""
	missingTerminalErr := func() (*OpenAIForwardResult, error) {
		if !clientOutputStarted && c.Request.Context().Err() != nil {
			clientDisconnected = true
		}
		if pendingBareError != "" {
			if !clientDisconnected {
				processDataLine(pendingBareError)
				return finalizeStream()
			}
			s.parseSSEUsageBytes([]byte(pendingBareError), &usage)
		}
		result := resultWithUsage()
		if clientDisconnected {
			return result, fmt.Errorf("stream usage incomplete: missing terminal event")
		}
		message := "OpenAI messages stream ended before a terminal event"
		if !clientOutputStarted {
			return result, s.newOpenAIStreamFailoverError(c, account, false, requestID, nil, message, resp.Header)
		}
		s.recordOpenAIMessagesStreamUpstreamError(c, account, requestID, "stream_missing_terminal", message)
		return result, fmt.Errorf("stream usage incomplete: missing terminal event")
	}
	excelComment := func(line string) bool {
		if account == nil || !account.IsBasispointsExcelShadow() || !strings.HasPrefix(line, ":") {
			return false
		}
		if !clientDisconnected {
			writeStreamHeaders()
			if _, err := fmt.Fprint(c.Writer, "event: ping\ndata: {\"type\":\"ping\"}\n\n"); err != nil {
				clientDisconnected = true
			} else {
				c.Writer.Flush()
			}
		}
		return true
	}
	processFrame := func(frame openAICompatSSEFrame) bool {
		payload := openAICompatPayloadWithEventType(frame.Data, frame.EventType)
		if !account.IsBasispointsExcelShadow() && shouldDeferOpenAICompatBareError(payload, openAIStreamClientOutputStarted(c, clientOutputStarted)) {
			pendingBareError = payload
			return false
		}
		if pendingBareError != "" {
			if _, explicit := openAIExplicitStreamFailureStatus([]byte(payload)); !explicit && isOpenAICompatResponsesTerminalEvent(gjson.Get(payload, "type").String()) {
				return processDataLine(pendingBareError)
			}
		}
		return processDataLine(payload)
	}

	// ── Determine keepalive interval ──
	keepaliveInterval := time.Duration(0)
	if s.cfg != nil && s.cfg.Gateway.StreamKeepaliveInterval > 0 {
		keepaliveInterval = time.Duration(s.cfg.Gateway.StreamKeepaliveInterval) * time.Second
	}

	// ── No data interval / keepalive / first-token rectifier: fast synchronous path (no goroutine overhead) ──
	if streamInterval <= 0 && keepaliveInterval <= 0 && firstEventCh == nil {
		var parser openAICompatSSEFrameParser
		for scanner.Scan() {
			stopFirstEventGate()
			line := scanner.Text()
			if isOpenAICompatDoneSentinelLine(line) {
				return missingTerminalErr()
			}
			if excelComment(line) {
				continue
			}
			frame, ok := parser.AddLine(line)
			if !ok {
				continue
			}
			if processFrame(frame) {
				return finalizeStream()
			}
		}
		if err := scanner.Err(); err != nil {
			if IsModelRouterBlocked(err) {
				return nil, err
			}
			handleScanErr(err)
			releaseHeld()
			return resultWithUsage(), fmt.Errorf("stream usage incomplete: %w", err)
		}
		if frame, ok := parser.Finish(); ok {
			if strings.TrimSpace(frame.Data) == "[DONE]" {
				return missingTerminalErr()
			}
			if processFrame(frame) {
				return finalizeStream()
			}
		}
		return missingTerminalErr()
	}

	// ── With keepalive: goroutine + channel + select ──
	type scanEvent struct {
		line string
		err  error
	}
	events := make(chan scanEvent, 16)
	done := make(chan struct{})
	var lastReadAt int64
	atomic.StoreInt64(&lastReadAt, time.Now().UnixNano())
	queueBudget := newSSEQueueBudget(s.cfg)
	sendEvent := func(ev scanEvent) bool {
		if !queueBudget.acquire(len(ev.line), done) {
			return false
		}
		select {
		case events <- ev:
			return true
		case <-done:
			queueBudget.release(len(ev.line))
			return false
		}
	}
	go func() {
		defer close(events)
		for scanner.Scan() {
			atomic.StoreInt64(&lastReadAt, time.Now().UnixNano())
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

	var keepaliveTicker *time.Ticker
	if keepaliveInterval > 0 {
		keepaliveTicker = time.NewTicker(keepaliveInterval)
		defer keepaliveTicker.Stop()
	}
	var keepaliveCh <-chan time.Time
	if keepaliveTicker != nil {
		keepaliveCh = keepaliveTicker.C
	}
	lastDataAt := time.Now()
	var parser openAICompatSSEFrameParser

	for {
		select {
		case ev, ok := <-events:
			if ok {
				queueBudget.release(len(ev.line))
			}
			if !ok {
				// Upstream closed
				if frame, ok := parser.Finish(); ok {
					if strings.TrimSpace(frame.Data) == "[DONE]" {
						return missingTerminalErr()
					}
					if processFrame(frame) {
						return finalizeStream()
					}
				}
				return missingTerminalErr()
			}
			if ev.err != nil {
				if IsModelRouterBlocked(ev.err) {
					return nil, ev.err
				}
				handleScanErr(ev.err)
				releaseHeld()
				return resultWithUsage(), fmt.Errorf("stream usage incomplete: %w", ev.err)
			}
			lastDataAt = time.Now()
			line := ev.line
			if isOpenAICompatDoneSentinelLine(line) {
				return missingTerminalErr()
			}
			if excelComment(line) {
				continue
			}
			frame, ok := parser.AddLine(line)
			if !ok {
				continue
			}
			if processFrame(frame) {
				return finalizeStream()
			}

		case <-intervalCh:
			lastRead := time.Unix(0, atomic.LoadInt64(&lastReadAt))
			if time.Since(lastRead) < streamInterval {
				continue
			}
			if clientDisconnected {
				return resultWithUsage(), fmt.Errorf("stream usage incomplete after timeout")
			}
			logger.L().Warn("openai messages stream: data interval timeout",
				zap.String("request_id", requestID),
				zap.String("model", originalModel),
				zap.Duration("interval", streamInterval),
			)
			releaseHeld()
			return resultWithUsage(), fmt.Errorf("stream data interval timeout")

		case <-firstEventCh:
			if firstTokenMs != nil {
				continue
			}
			_ = resp.Body.Close()
			return nil, s.newOpenAIStreamFirstTokenRectifierTimeoutError(ctx, c, account, rectifier, "first_token")

		case <-firstEventStoppedCh:
			firstEventCh = nil
			firstEventStoppedCh = nil

		case <-keepaliveCh:
			if clientDisconnected {
				continue
			}
			// While the prelude is held nothing else reaches the client, so every
			// tick pings. Account headers stay private and the bytes count as
			// keepalive: the attempt that finally answers may be another one.
			if clientOutputStarted && time.Since(lastDataAt) < keepaliveInterval {
				continue
			}
			if clientOutputStarted {
				writeStreamHeaders()
			} else {
				setSSEHeaders(c)
			}
			n, err := fmt.Fprint(c.Writer, "event: ping\ndata: {\"type\":\"ping\"}\n\n")
			if err != nil {
				// Client disconnected
				logger.L().Info("openai messages stream: client disconnected during keepalive",
					zap.String("request_id", requestID),
				)
				clientDisconnected = true
				continue
			}
			if !clientOutputStarted {
				recordOpenAIStreamKeepaliveBytes(c, n)
			}
			c.Writer.Flush()
		}
	}
}

func excelAnthropicRefusalParts(parts []apicompat.ResponsesContentPart) []apicompat.ResponsesContentPart {
	if parts == nil {
		return nil
	}
	out := append([]apicompat.ResponsesContentPart(nil), parts...)
	for i := range out {
		if out[i].Type == "refusal" {
			out[i].Type, out[i].Text, out[i].Refusal = "output_text", out[i].Refusal, ""
		}
	}
	return out
}

func excelAnthropicRefusalResponse(response *apicompat.ResponsesResponse) *apicompat.ResponsesResponse {
	if response == nil {
		return nil
	}
	copy := *response
	copy.Output = append([]apicompat.ResponsesOutput(nil), response.Output...)
	for i := range copy.Output {
		copy.Output[i].Content = excelAnthropicRefusalParts(copy.Output[i].Content)
	}
	return &copy
}

func excelAnthropicRefusalEvent(event apicompat.ResponsesStreamEvent, payload []byte) apicompat.ResponsesStreamEvent {
	copy := event
	copy.Response = excelAnthropicRefusalResponse(event.Response)
	if event.Item != nil {
		item := *event.Item
		item.Content = excelAnthropicRefusalParts(item.Content)
		copy.Item = &item
	}
	if event.Part != nil {
		part := *event.Part
		if part.Type == "refusal" {
			part.Type, part.Text, part.Refusal = "output_text", part.Refusal, ""
		}
		copy.Part = &part
	}
	switch event.Type {
	case "response.refusal.delta":
		copy.Type = "response.output_text.delta"
	case "response.refusal.done":
		copy.Type = "response.output_text.done"
		var wire struct {
			Refusal string `json:"refusal"`
		}
		if json.Unmarshal(payload, &wire) == nil {
			copy.Text = wire.Refusal
		}
	}
	return copy
}

// writeAnthropicError writes an error response in Anthropic Messages API format.
// Once the response is committed as SSE (keepalive pings went out), a bare JSON
// body would be unreadable to the client's SSE parser, so the error is written
// as an SSE error event instead.
func writeAnthropicError(c *gin.Context, statusCode int, errType, message string) {
	if c.Writer.Written() && strings.HasPrefix(c.Writer.Header().Get("Content-Type"), "text/event-stream") {
		if _, err := fmt.Fprint(c.Writer, buildAnthropicStreamErrorSSE(errType, message)); err == nil {
			c.Writer.Flush()
		}
		return
	}
	c.JSON(statusCode, gin.H{
		"type": "error",
		"error": gin.H{
			"type":    errType,
			"message": message,
		},
	})
}

// buildAnthropicStreamErrorSSE builds one Anthropic SSE `error` event so a
// streaming response can terminate with a visible error (e.g. upstream
// cyber_policy) and programmatic clients stop retrying.
// Marshal 失败的兜底仅保留固定提示。
func buildAnthropicStreamErrorSSE(errType, message string) string {
	payload, err := json.Marshal(gin.H{
		"type": "error",
		"error": gin.H{
			"type":    errType,
			"message": message,
		},
	})
	if err != nil {
		return "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"" + errType + "\",\"message\":\"upstream error\"}}\n\n"
	}
	return "event: error\ndata: " + string(payload) + "\n\n"
}

func copyOpenAIUsageFromResponsesUsage(usage *apicompat.ResponsesUsage) OpenAIUsage {
	if usage == nil {
		return OpenAIUsage{}
	}
	result := OpenAIUsage{
		InputTokens:              usage.InputTokens,
		OutputTokens:             usage.OutputTokens,
		CacheCreationInputTokens: usage.CacheCreationInputTokens,
	}
	if usage.InputTokensDetails != nil {
		result.CacheReadInputTokens = usage.InputTokensDetails.CachedTokens
	}
	if usage.OutputTokensDetails != nil {
		result.ThinkingTokens = usage.OutputTokensDetails.ReasoningTokens
	}
	return result
}
