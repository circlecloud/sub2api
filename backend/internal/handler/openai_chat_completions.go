package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// ChatCompletions handles OpenAI Chat Completions API requests.
// POST /v1/chat/completions
func (h *OpenAIGatewayHandler) ChatCompletions(c *gin.Context) {
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)
	bindOpenAIIDEExtensionEventAllowance(c, h)

	requestStart := time.Now()

	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.openai_gateway.chat_completions",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)

	if !h.ensureResponsesDependencies(c, reqLog) {
		return
	}

	body, err := readLenientJSONRequestBodyWithPrealloc(c.Request, h.cfg)
	if err != nil {
		if handleRequestBodyReadError(c, reqLog, err) {
			return
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		h.errorResponse(c, status, "invalid_request_error", message)
		return
	}
	if len(body) == 0 {
		middleware2.RecordExcelDashboardIngressMessage(c, "Request body is empty")
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}

	if !gjson.ValidBytes(body) {
		logRequestBodyParseFailure(reqLog, body, nil)
		middleware2.RecordExcelDashboardIngressMessage(c, "Failed to parse request body")
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}

	modelResult := gjson.GetBytes(body, "model")
	if !modelResult.Exists() || modelResult.Type != gjson.String || modelResult.String() == "" {
		middleware2.RecordExcelDashboardIngressMessage(c, "model is required")
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	reqModel := modelResult.String()
	clientRequestModel := clientRequestedModel(c, reqModel)
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	if !openAICompatibleTextTargetAllowed(c, apiKey, reqModel) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by this OpenAI-compatible endpoint for composite groups")
		return
	}
	reasoningPolicyBody := body
	imageTask, err := h.prepareChatCompletionsImageTask(c, apiKey, reasoningPolicyBody, reqModel)
	if err != nil {
		respondOpenAIImageTaskPreparationError(c, err, h.errorResponse)
		return
	}
	if imageTask == nil {
		if cappedBody, changed, err := applyOpenAIReasoningEffortPolicyForRequest(c, apiKey, body); err != nil {
			respondOpenAIReasoningEffortPolicyError(c, err, h.errorResponse)
			return
		} else if changed {
			body = cappedBody
		}
	}
	reqStream, ok := parseOpenAICompatibleStream(body)
	if !ok {
		middleware2.RecordExcelDashboardIngressMessage(c, invalidStreamFieldTypeMessage)
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", invalidStreamFieldTypeMessage)
		return
	}
	if _, err := service.ValidateOpenAIServiceTierField(body); err != nil {
		middleware2.RecordExcelDashboardIngressError(c, err)
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	bodyRef := service.NewRequestBodyRef(body)
	parsedReq, _ := service.ParseGatewayRequest(bodyRef, "chat_completions")
	if parsedReq == nil {
		parsedReq = &service.ParsedRequest{Model: reqModel, Stream: reqStream, Body: bodyRef}
	}
	defer func() {
		if !compositePlatformYieldPending(c) {
			writeOpenAIStreamRectifierQueueFinalClearEvent(c, &streamStarted, reqStream)
		}
	}()
	if reqStream {
		bindOpenAIStreamQueueNotifier(c, &streamStarted)
	}
	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", reqStream))

	setOpsRequestContext(c, reqModel, reqStream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(reqStream, false)))

	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIChat, reqModel, body); decision != nil && !decision.AllowNextStage {
		h.openAISecurityAuditError(c, decision)
		return
	}
	if h.rejectIfCyberSessionBlocked(c, apiKey, body, reqModel, cyberBlockFormatChat) {
		return
	}

	// 解析渠道级模型映射
	channelMapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)

	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}

	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	requestPlatform := openAICompatibleRequestPlatform(c.Request.Context(), apiKey)

	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())
	routingStart := time.Now()

	userReleaseFunc, acquired := h.acquireGenerationUserSlot(c, subject.UserID, subject.Concurrency, reqStream, &streamStarted, reqLog)
	if !acquired {
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("openai_chat_completions.billing_eligibility_check_failed", zap.Error(err))
		if tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &apiKey, &subscription, err, streamStarted, false, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			reqModel, body = rebindBillingGroupRequestModel(c, nextKey, clientRequestModel, body)
			reasoningPolicyBody = service.ReplaceModelInBody(reasoningPolicyBody, reqModel)
			bodyRef = service.NewRequestBodyRef(body)
			parsedReq.Model = reqModel
			parsedReq.ReplaceBody(body)
			if nextKey.Group != nil && nextKey.Group.ClaudeCodeOnly {
				return service.ErrGroupEndpointNotSupported
			}
			if service.IsOpenAIImageGenerationModel(reqModel) && !service.GroupAllowsImageGeneration(nextKey.Group) {
				return service.ErrGroupImageNotSupported
			}
			nextTask, prepareErr := h.prepareChatCompletionsImageTask(c, nextKey, reasoningPolicyBody, reqModel, clientRequestModel)
			if prepareErr != nil {
				return prepareErr
			}
			if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(c.Request.Context(), nextKey)); err != nil {
				return err
			}
			imageTask = nextTask
			return nil
		}) {
			if compositePlatformYieldPending(c) {
				return
			}
			channelMapping, _ = h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
			requestPlatform = openAICompatibleRequestPlatform(c.Request.Context(), apiKey)
		} else {
			if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			status, code, message, reason, metadata, retryAfter := billingErrorDetailsWithMetadata(c.Request, err)
			if retryAfter > 0 {
				c.Header("Retry-After", strconv.Itoa(retryAfter))
			}
			h.handleStreamingAwareErrorWithMetadata(c, status, code, message, reason, metadata, streamStarted)
			return
		}
	}

	// 余额模式在途预留：防止并发请求在预检时看到同一份余额而集体透支。
	inflightRelease, err := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(reqModel, body))
	if err != nil {
		reqLog.Info("openai_chat_completions.inflight_reservation_rejected", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(c.Request, err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	defer inflightRelease()

	if requestPlatform == service.PlatformKiro && service.IsOpenAIImageGenerationModel(reqModel) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "This model is not supported on the Chat Completions endpoint for Kiro")
		return
	}
	// Keep native tool admission and mapped Chat passthrough on their existing
	// protocols; only dedicated image models carry the parsed image task.
	chatForwardModel := openAIChannelForwardModel(channelMapping, reqModel)
	c.Request = c.Request.WithContext(h.withOpenAIImageGenerationToolContext(c, apiKey, service.OpenAIImageProtocolChatCompletions, chatForwardModel, body, imageTask))
	imageSizeRouted := requestPlatform == service.PlatformOpenAI && service.GroupAllowsImageGeneration(apiKey.Group) &&
		(imageTask != nil || service.IsOpenAIImageGenerationModel(chatForwardModel) || service.ClassifyOpenAIImageGenerationTool(reqModel, body) != service.OpenAIImageGenerationToolNone)
	// A forced image_generation tool_choice on a text model executes image
	// generation, so it shares the image concurrency slot with Responses/Images.
	// Image models are classified as none here and take the dedicated route.
	if service.OpenAIImageGenerationToolForcedFromContext(c.Request.Context()) {
		imageReleaseFunc, imageAcquired := h.acquireImageGenerationSlot(c, streamStarted)
		if !imageAcquired {
			return
		}
		if imageReleaseFunc != nil {
			defer imageReleaseFunc()
		}
	}

	if h.maybeHandleChatCompletionsImageRoute(
		c,
		apiKey,
		subject,
		subscription,
		body,
		reqModel,
		reqStream,
		channelMapping,
		routingStart,
		&streamStarted,
		reqLog,
		imageTask,
	) {
		return
	}

	sessionHash := h.gatewayService.GenerateSessionHash(c, body)
	promptCacheKey := h.gatewayService.ExtractSessionID(c, body)
	// 重试循环可能为池模式账号改写 sessionHash，Kiro 会话缓存 key 取改写前的原始值。
	kiroCacheKey := sessionHash

	maxAccountSwitches := h.maxAccountSwitches
	switchCount := 0
	profitVetoCount := 0
	rectifierScope := openAIStreamRectifierScope(EndpointChatCompletions, reqModel, channelMapping, apiKey.GroupID)
	requestRectifierCtx := service.WithOpenAIStreamRectifierAdaptiveScope(c.Request.Context(), rectifierScope)
	rectifierPolicy := h.gatewayService.ResolveOpenAIStreamRectifierPolicy(requestRectifierCtx)
	requestRectifierCtx = service.WithOpenAIStreamRectifierPolicy(requestRectifierCtx, rectifierPolicy)
	recordRectifierSamples := shouldRecordOpenAIStreamRectifierSamples(reqStream, rectifierPolicy)
	rectifierState := newOpenAIRectifierAttemptState()
	schedulerBucket := h.gatewayService.ResolveOpenAISchedulerBucketString(apiKey.GroupID)
	failedAccountIDs := make(map[int64]struct{})
	sameAccountRetryCount := make(map[int64]int)
	var lastFailoverErr *service.UpstreamFailoverError
	var oauth429FailoverState service.OpenAIOAuth429FailoverState
	var lastAccountSlotWaitErr error
	var rectifierRetrySelection *service.AccountSelectionResult
	var pendingImageCooldown pendingOpenAIImageCooldownState
	defer pendingImageCooldown.discard()
	refreshChatCompletionsRectifierContext := func() {
		schedulerBucket = h.gatewayService.ResolveOpenAISchedulerBucketString(apiKey.GroupID)
		rectifierScope = openAIStreamRectifierScope(EndpointChatCompletions, reqModel, channelMapping, apiKey.GroupID)
		requestRectifierCtx = service.WithOpenAIStreamRectifierAdaptiveScope(c.Request.Context(), rectifierScope)
		rectifierPolicy = h.gatewayService.ResolveOpenAIStreamRectifierPolicy(requestRectifierCtx)
		requestRectifierCtx = service.WithOpenAIStreamRectifierPolicy(requestRectifierCtx, rectifierPolicy)
		recordRectifierSamples = shouldRecordOpenAIStreamRectifierSamples(reqStream, rectifierPolicy)
	}
	resetAccountFailoverAfterBillingGroupAdvance := func() {
		failedAccountIDs = make(map[int64]struct{})
		sameAccountRetryCount = make(map[int64]int)
		lastFailoverErr = nil
		lastAccountSlotWaitErr = nil
		switchCount = 0
		rectifierState.reset()
		rectifierRetrySelection = nil
	}
	refreshChatCompletionsBillingGroupRouteContext := func() {
		resetAccountFailoverAfterBillingGroupAdvance()
		channelMapping, _ = h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
		requestPlatform = openAICompatibleRequestPlatform(c.Request.Context(), apiKey)
		chatForwardModel = openAIChannelForwardModel(channelMapping, reqModel)
		c.Request = c.Request.WithContext(h.withOpenAIImageGenerationToolContext(c, apiKey, service.OpenAIImageProtocolChatCompletions, chatForwardModel, body))
		imageSizeRouted = requestPlatform == service.PlatformOpenAI && service.GroupAllowsImageGeneration(apiKey.Group) &&
			(service.IsOpenAIImageGenerationModel(chatForwardModel) || service.ClassifyOpenAIImageGenerationTool(reqModel, body) != service.OpenAIImageGenerationToolNone)
		refreshChatCompletionsRectifierContext()
		if c.Keys != nil {
			delete(c.Keys, openAIQuotaBalanceEventWrittenKey)
		}
	}
	advanceToNextEligibleChatCompletionsBillingGroup := func(failure error) bool {
		return tryAdvanceAPIKeyToNextBillingGroupValidated(c, &apiKey, &subscription, failure, streamStarted, false, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			reqModel, body = rebindBillingGroupRequestModel(c, nextKey, clientRequestModel, body)
			reasoningPolicyBody = service.ReplaceModelInBody(reasoningPolicyBody, reqModel)
			bodyRef = service.NewRequestBodyRef(body)
			parsedReq.Model = reqModel
			parsedReq.ReplaceBody(body)
			if nextKey.Group != nil && nextKey.Group.ClaudeCodeOnly {
				return service.ErrGroupEndpointNotSupported
			}
			return h.billingCacheService.CheckBillingEligibility(c.Request.Context(), nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(c.Request.Context(), nextKey))
		})
	}

	// 分组利润控制：chat completions 文本入口请求级装门并固定 pricingAt。
	ccPricingCtx, pricingAt := h.gatewayService.WithOpenAIRequestPricingContext(c.Request.Context(), apiKey.GroupID)
	c.Request = c.Request.WithContext(ccPricingCtx)

	for {
		// 每次分组切换后重新解析调度模型；Kiro 保留自身转发映射语义。
		forwardModel := reqModel
		if requestPlatform != service.PlatformKiro {
			forwardModel = openAIChannelForwardModel(channelMapping, reqModel)
		}
		if failoverClientGone(c) {
			return
		}
		var (
			selection        *service.AccountSelectionResult
			scheduleDecision service.OpenAIAccountScheduleDecision
			err              error
		)
		if rectifierRetrySelection != nil {
			selection = rectifierRetrySelection
			rectifierRetrySelection = nil
		} else {
			reqLog.Debug("openai_chat_completions.account_selecting", zap.Int("excluded_account_count", len(failedAccountIDs)))
			// 保留渠道模型库存限制；通过后沿用上游账号调度逻辑。
			if restrictionErr := h.gatewayService.OpenAIRequestChannelRestrictionError(c.Request.Context(), apiKey.GroupID, reqModel); restrictionErr != nil {
				err = restrictionErr
				scheduleDecision = openAIChannelRestrictionDecision(restrictionErr)
			} else {
				selection, scheduleDecision, err = h.gatewayService.SelectAccountWithSchedulerForCapability(
					c.Request.Context(),
					apiKey.GroupID,
					"",
					sessionHash,
					forwardModel,
					failedAccountIDs,
					service.OpenAIUpstreamTransportAny,
					service.OpenAIEndpointCapabilityChatCompletions,
					false,
					false,
					true,
					requestPlatform,
				)
			}
		}
		if err != nil {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
			if h.handleOpenAIAccountSelectFailureAbort(c, reqLog, "openai_chat_completions.account_select_failed", apiKey.GroupID, apiKey.Group, reqModel, scheduleDecision, openAICompatibleSelectionErrorForLog(err, requestPlatform), len(failedAccountIDs), streamStarted) {
				return
			}
			markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
			if tryYieldCompositePlatform(c, billingGroupSelectionFailoverCause(err, lastFailoverErr), streamStarted, false, false) {
				return
			}
			recordCurrentBillingGroupAccountFailure(c, err, streamStarted, false)
			if advanceToNextEligibleChatCompletionsBillingGroup(billingGroupSelectionFailoverCause(err, lastFailoverErr)) {
				if compositePlatformYieldPending(c) {
					return
				}
				refreshChatCompletionsBillingGroupRouteContext()
				continue
			}
			if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			if h.handleOpenAIImageLocalError(c, err, streamStarted) {
				return
			}
			if len(failedAccountIDs) == 0 || !isBillingGroupAccountExhaustion(err) {
				if message := h.openAIForcedImageToolNoAccountMessage(c, apiKey, scheduleDecision, err); message != "" {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", message, streamStarted)
					return
				}
				cls := classifyOpenAICompatibleNoAccountErrorFromGin(c, h.gatewayService, apiKey, forwardModel, reqModel)
				cls = classifySelectionFailureError(err, cls)
				if !cls.ModelNotFound {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				}
				h.handleStreamingAwareError(c, cls.Status, cls.ErrType, cls.Message, streamStarted)
				return
			}
			if lastFailoverErr != nil {
				h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
			} else if lastAccountSlotWaitErr != nil {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamStarted)
			} else {
				h.handleStreamingAwareError(c, http.StatusBadGateway, "api_error", "Upstream request failed", streamStarted)
			}
			return
		}
		if selection == nil || selection.Account == nil {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
			markOpsRoutingCapacityLimited(c)
			logOpenAIAccountSelectFailure(c, reqLog, "openai_chat_completions.account_select_failed", scheduleDecision, service.ErrNoAvailableAccounts, len(failedAccountIDs))
			if tryYieldCompositePlatform(c, billingGroupSelectionFailoverCause(service.ErrNoAvailableAccounts, lastFailoverErr), streamStarted, false, false) {
				return
			}
			recordCurrentBillingGroupAccountFailure(c, service.ErrNoAvailableAccounts, streamStarted, false)
			if advanceToNextEligibleChatCompletionsBillingGroup(billingGroupSelectionFailoverCause(service.ErrNoAvailableAccounts, lastFailoverErr)) {
				if compositePlatformYieldPending(c) {
					return
				}
				refreshChatCompletionsBillingGroupRouteContext()
				continue
			}
			if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			if len(failedAccountIDs) > 0 && lastFailoverErr == nil && lastAccountSlotWaitErr != nil {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamStarted)
				return
			}
			if message := h.openAIForcedImageToolNoAccountMessage(c, apiKey, scheduleDecision, nil); message != "" {
				h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", message, streamStarted)
				return
			}
			cls := classifyOpenAICompatibleNoAccountErrorFromGin(c, h.gatewayService, apiKey, forwardModel, reqModel)
			if !cls.ModelNotFound {
				markOpsRoutingCapacityLimited(c)
			}
			h.handleStreamingAwareError(c, cls.Status, cls.ErrType, cls.Message, streamStarted)
			return
		}
		if !admitOpenAISiwcCandidate(c, selection, service.OpenAISiwcChatRequest, body, failedAccountIDs) {
			continue
		}
		account := selection.Account
		if rejectSelectedAccountIfModerated(c, account.ID, selectionReleaseFunc(selection), h.openAISecurityAuditError) {
			return
		}
		sessionHash = ensureOpenAIPoolModeSessionHash(sessionHash, account)
		reqLog.Debug("openai_chat_completions.account_selected", zap.Int64("account_id", account.ID), zap.String("account_name", account.Name))
		setOpsSelectedAccount(c, account.ID, account.Platform)
		service.StartExcelDashboardToolAccount(c.Request.Context(), account)

		var imageAdmissionPlan *service.OpenAIImageRoutePlan
		if imageSizeRouted {
			toolBody := openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
			toolPlan := h.gatewayService.ResolveOpenAIImageHTTPToolRoutePlan(c.Request.Context(), account, service.OpenAIImageProtocolChatCompletions, toolBody, "")
			imageAdmissionPlan = &toolPlan
		}
		accountReleaseFunc, acquireStatus, acquireErr := h.acquireResponsesAccountSlotWithDecisionOptions(c, apiKey.GroupID, sessionHash, selection, scheduleDecision, reqStream, &streamStarted, reqLog, openAIAccountSlotAcquireOptions{
			validateAccountAdmission: true,
			imageAdmissionPlan:       imageAdmissionPlan,
		})
		if acquireStatus != openAIAccountSlotAcquireSucceeded {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
		}
		switch acquireStatus {
		case openAIAccountSlotAcquireSucceeded:
			if imageAdmissionPlan != nil {
				account = selection.Account
			}
			lastAccountSlotWaitErr = nil
		case openAIAccountSlotAcquireRetrySelection:
			if errors.Is(acquireErr, errOpenAIAccountSlotProfitVetoed) {
				// helper 已释放槽位；利润终检否决只计入独立预算并重新选号。
				if !recordOpenAIProfitVeto(failedAccountIDs, account.ID, &profitVetoCount) {
					if tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, streamStarted, false, false) {
						return
					}
					h.handleOpenAIProfitVetoExhausted(c, streamStarted, reqLog, profitVetoCount)
					return
				}
				continue
			}
			lastAccountSlotWaitErr = acquireErr
			lastFailoverErr = nil
			h.gatewayService.RecordOpenAIAccountSwitch()
			failedAccountIDs[account.ID] = struct{}{}
			refreshChatCompletionsRectifierContext()
			if switchCount >= maxAccountSwitches {
				if tryYieldCompositePlatform(c, openAIAccountSlotExhaustionCause(acquireErr), streamStarted, false, false) {
					return
				}
				recordCurrentBillingGroupAccountFailure(c, acquireErr, streamStarted, false)
				if advanceToNextEligibleChatCompletionsBillingGroup(acquireErr) {
					if compositePlatformYieldPending(c) {
						return
					}
					refreshChatCompletionsBillingGroupRouteContext()
					reqLog.Warn("openai_chat_completions.account_capacity_billing_group_switching",
						zap.Int64("account_id", account.ID),
						zap.Int("switch_count", switchCount),
					)
					continue
				}
				if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
					return
				}
				h.handleConcurrencyError(c, acquireErr, "account", streamStarted)
				return
			}
			switchCount++
			reqLog.Warn("openai_chat_completions.account_slot_wait_timeout_switching",
				zap.Int64("account_id", account.ID),
				zap.Int("switch_count", switchCount),
				zap.Int("max_switches", maxAccountSwitches),
			)
			continue
		default:
			return
		}

		setContextLatencyMsIfAbsent(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())

		forwardBody := body
		if account.Platform != service.PlatformKiro && channelMapping.Mapped {
			forwardBody = h.gatewayService.ReplaceModelInBody(body, channelMapping.MappedModel)
		}
		rectifierUpstreamModel := service.ResolveOpenAIStreamRectifierUpstreamModel(account, strings.TrimSpace(gjson.GetBytes(forwardBody, "model").String()), "")
		rectifierScope = openAIStreamRectifierScopeForModel(rectifierUpstreamModel, apiKey.GroupID, EndpointChatCompletions)
		requestRectifierCtx = service.WithOpenAIStreamRectifierAdaptiveScope(c.Request.Context(), rectifierScope)
		rectifierPolicy = h.gatewayService.ResolveOpenAIStreamRectifierPolicy(requestRectifierCtx)
		requestRectifierCtx = service.WithOpenAIStreamRectifierPolicy(requestRectifierCtx, rectifierPolicy)
		recordRectifierSamples = shouldRecordOpenAIStreamRectifierSamples(reqStream, rectifierPolicy)
		forwardStart := time.Now()
		forwardCtx := h.gatewayService.PrepareOpenAIStreamFirstTokenRectifierContext(
			requestRectifierCtx,
			reqStream,
			rectifierState.currentAttempt(service.OpenAIStreamRectifierPhaseResponseHeader),
			rectifierState.currentAttempt(service.OpenAIStreamRectifierPhaseFirstToken),
		)
		if apiKey.GroupID != nil && *apiKey.GroupID > 0 {
			forwardCtx = service.WithHTTPUpstreamPoolGroupID(forwardCtx, *apiKey.GroupID)
		}
		c.Request = c.Request.WithContext(service.WithIntelligenceConditionRequestModel(c.Request.Context(), forwardModel))
		forwardCtx = service.WithIntelligenceConditionRequestModel(forwardCtx, forwardModel)
		h.writeOpenAIStreamInitialEvents(c, &streamStarted, reqStream, apiKey, subscription)
		writerSizeBeforeForward := c.Writer.Size()
		result, err := func() (*service.OpenAIForwardResult, error) {
			defer func() {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
			}()
			if account.Platform == service.PlatformKiro {
				service.SetActualOpenAIUpstreamEndpoint(c, EndpointKiroGenerate)
				if h.kiroGatewayService == nil {
					return nil, errors.New("kiro gateway service unavailable")
				}
				gatewayResult, forwardErr := h.kiroGatewayService.ForwardAsChatCompletions(service.WithKiroCacheKey(forwardCtx, kiroCacheKey), c, account, forwardBody, parsedReq)
				return service.OpenAIForwardResultFromGatewayForwardResult(gatewayResult), forwardErr
			}
			return h.gatewayService.ForwardAsChatCompletions(forwardCtx, c, account, forwardBody, promptCacheKey, "")
		}()
		var cyberBlockBodyChat []byte
		if service.GetOpsCyberPolicy(c) != nil {
			cyberBlockBodyChat = body
		}
		if writeModelRouterBlockedError(c, err) {
			return
		}
		h.recordCyberPolicyIfMarked(c, apiKey, account, subscription, reqModel, err != nil, cyberBlockBodyChat, clientRequestedUsageFields(c, channelMapping, reqModel, ""), service.HashUsageRequestPayload(body))

		forwardDurationMs := time.Since(forwardStart).Milliseconds()
		upstreamLatencyMs, _ := getContextInt64(c, service.OpsUpstreamLatencyMsKey)
		responseLatencyMs := forwardDurationMs
		if upstreamLatencyMs > 0 && forwardDurationMs > upstreamLatencyMs {
			responseLatencyMs = forwardDurationMs - upstreamLatencyMs
		}
		service.SetOpsLatencyMs(c, service.OpsResponseLatencyMsKey, responseLatencyMs)
		if err == nil && result != nil && result.FirstTokenMs != nil {
			service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, int64(*result.FirstTokenMs))
		}
		// #5148 对齐：错误返回携带的部分 result（流中断前上游已计量的 usage）照常
		// 入账；failover 错误恒定 result=nil，不会重复计费。
		submitChatUsage := func(res *service.OpenAIForwardResult) {
			if res == nil || (account.IsBasispointsExcelShadow() && !res.HasExcelBillableUsage()) {
				return
			}
			if account.IsOpenAISiwc() && service.IsOpenAISiwcEligibilityError(res.UpstreamErrorCause) && !res.BillableFailure {
				return
			}
			stampOpenAIRequestedReasoningEffort(res, c)
			userAgent := c.GetHeader("User-Agent")
			clientIP := ip.GetClientIP(c)
			inboundEndpoint := GetInboundEndpoint(c)
			upstreamEndpoint := resolveOpenAIUpstreamEndpoint(c, account, res)
			quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)
			sessionID := service.ExtractClientSessionID(c)
			cyberBlocked := service.GetOpsCyberPolicy(c) != nil
			channelUsageFields := clientRequestedUsageFields(c, channelMapping, reqModel, res.UpstreamModel)
			h.submitOpenAIUsageRecordTask(c.Request.Context(), res, func(ctx context.Context) {
				if err := h.gatewayService.RecordUsage(ctx, &service.OpenAIRecordUsageInput{
					Result:             res,
					APIKey:             apiKey,
					User:               apiKey.User,
					Account:            account,
					Subscription:       subscription,
					InboundEndpoint:    inboundEndpoint,
					UpstreamEndpoint:   upstreamEndpoint,
					UserAgent:          userAgent,
					IPAddress:          clientIP,
					APIKeyService:      h.apiKeyService,
					QuotaPlatform:      quotaPlatform,
					SessionID:          sessionID,
					ChannelUsageFields: channelUsageFields,
					PricingAt:          pricingAt,
					CyberBlocked:       cyberBlocked,
				}); err != nil {
					logger.L().With(
						zap.String("component", "handler.openai_gateway.chat_completions"),
						zap.Int64("user_id", subject.UserID),
						zap.Int64("api_key_id", apiKey.ID),
						zap.Any("group_id", apiKey.GroupID),
						zap.String("model", reqModel),
						zap.Int64("account_id", account.ID),
					).Error("openai_chat_completions.record_usage_failed", zap.Error(err))
				}
			})
		}
		if err != nil && ((result != nil && (result.ClientDisconnect || result.ClientDisconnected)) || failoverClientGone(c)) {
			pendingImageCooldown.discardAttempt(err)
			if account.IsBasispointsExcelShadow() || account.IsOpenAISiwc() && result != nil && result.BillableFailure {
				submitChatUsage(result)
			}
			return
		}
		var failoverErr *service.UpstreamFailoverError
		_ = errors.As(err, &failoverErr)
		irreversibleAttempt := err != nil && (result != nil ||
			c.Writer.Size() != writerSizeBeforeForward || openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err))
		if irreversibleAttempt {
			failoverErr = pendingImageCooldown.observeIrreversibleAttempt(c.Request.Context(), account.ID, err)
		} else {
			failoverErr = pendingImageCooldown.observe(c.Request.Context(), account.ID, err)
		}
		if err != nil {
			if result != nil && result.ImageCount > 0 {
				reqLog.Warn("openai_chat_completions.forward_partial_error_with_image_result",
					zap.Int64("account_id", account.ID),
					zap.Int("image_count", result.ImageCount),
					zap.Error(err),
				)
			} else {
				if timeoutErr, ok := service.AsOpenAIRectifierTimeoutError(err); ok && result == nil {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(forwardModel), false, nil)
					recordOpenAIStreamRectifierSampleIf(recordRectifierSamples, c.Request.Context(), h.gatewayService, buildOpenAIStreamRectifierTimeoutSample(rectifierScope, timeoutErr, account.ID, "", service.GetOpsRectifierRetryCount(c), false))
					maxAttempts := rectifierPolicy.MaxAttemptsForPhase(timeoutErr.Phase)
					retryLimit := openAIRectifierRetryLimit(maxAttempts)
					if rectifierState.currentAttempt(timeoutErr.Phase) < maxAttempts {
						rectifierState.advance(timeoutErr.Phase)
						retryCount := service.IncrementOpsRectifierRetryCount(c)
						writeOpenAIStreamRectifierQueueEvent(c, &streamStarted, retryCount, maxAttempts)
						logOpenAIRectifierTimeoutRetry(reqLog, "openai_chat_completions.rectifier_timeout_retry", account.ID, schedulerBucket, timeoutErr, rectifierState, retryCount, retryLimit)
						rectifierRetrySelection = h.newRectifierRetrySelection(c.Request.Context(), account)
						continue
					}
					recordOpenAIStreamRectifierSampleIf(recordRectifierSamples, c.Request.Context(), h.gatewayService, buildOpenAIStreamRectifierTimeoutSample(rectifierScope, timeoutErr, account.ID, "", service.GetOpsRectifierRetryCount(c), true))
					logOpenAIRectifierTimeoutExhausted(reqLog, "openai_chat_completions.rectifier_timeout_exhausted", account.ID, schedulerBucket, timeoutErr, service.GetOpsRectifierRetryCount(c), retryLimit)
					h.handleRectifierTimeoutExhausted(c, timeoutErr, streamStarted)
					return
				}
				if failoverErr != nil {
					if failoverClientGone(c) {
						reqLog.Info("openai_chat_completions.failover_aborted_client_disconnected",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						return
					}
					if result != nil || c.Writer.Size() != writerSizeBeforeForward || !openAISiwcFailureMayRetry(c, failoverErr) {
						h.gatewayService.ObserveOpenAIAccountHealthFailure(c.Request.Context(), account, err)
						h.handleFailoverExhausted(c, failoverErr, streamStarted || c.Writer.Size() != writerSizeBeforeForward)
						submitChatUsage(result)
						return
					}
					proxyPoolRetry := service.ShouldRetryProxyPoolSwitchFailover(account, failoverErr.StatusCode)
					if proxyPoolRetry {
						h.gatewayService.ReportProxyPoolUpstreamStatus(c.Request.Context(), account, failoverErr.StatusCode)
					}
					if failoverErr.ShouldReportAccountScheduleFailure() {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, forwardModel, nil), false, nil, err)
					}
					if !failoverErr.ShouldRetryNextAccount() {
						pendingImageCooldown.finalize(c.Request.Context())
						h.handleFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					// 同账号重试只由 failover 分类与账号预算控制；代理池状态仅隔离失败成员。
					if failoverErr.RetryableOnSameAccount {
						retryLimit := effectiveSameAccountRetryLimit(failoverErr, account)
						if sameAccountRetryAllowed(failoverErr, sameAccountRetryCount[account.ID], retryLimit) {
							sameAccountRetryCount[account.ID]++
							retryDelay := sameAccountRetryDelayFor(failoverErr, sameAccountRetryCount[account.ID])
							reqLog.Warn("openai_chat_completions.same_account_retry",
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
								zap.String("failover_phase", failoverErr.Phase),
								zap.Int("retry_limit", retryLimit),
								zap.Int("retry_count", sameAccountRetryCount[account.ID]),
								zap.Duration("retry_delay", retryDelay),
							)
							select {
							case <-c.Request.Context().Done():
								pendingImageCooldown.discard()
								return
							case <-time.After(retryDelay):
							}
							continue
						}
					}
					pendingImageCooldown.finalize(c.Request.Context())
					h.gatewayService.RecordOpenAIAccountSwitch()
					failedAccountIDs[account.ID] = struct{}{}
					lastFailoverErr = failoverErr
					rectifierState.reset()
					rectifierRetrySelection = nil
					if switchCount >= maxAccountSwitches {
						if tryYieldCompositePlatform(c, failoverErr, streamStarted, false, result != nil) {
							return
						}
						if advanceToNextEligibleChatCompletionsBillingGroup(billingGroupSelectionFailoverCause(err, lastFailoverErr)) {
							if compositePlatformYieldPending(c) {
								return
							}
							refreshChatCompletionsBillingGroupRouteContext()
							reqLog.Warn("openai_chat_completions.upstream_failover_billing_group_switching",
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
								zap.String("failover_phase", failoverErr.Phase),
							)
							continue
						}
						h.handleFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					switchCount++
					if h.gatewayService.ShouldStopOpenAIOAuth429Failover(account, failoverErr.StatusCode, switchCount, &oauth429FailoverState) {
						if tryYieldCompositePlatform(c, failoverErr, streamStarted, false, result != nil) {
							return
						}
						if advanceToNextEligibleChatCompletionsBillingGroup(billingGroupSelectionFailoverCause(err, lastFailoverErr)) {
							if compositePlatformYieldPending(c) {
								return
							}
							refreshChatCompletionsBillingGroupRouteContext()
							reqLog.Warn("openai_chat_completions.rate_limit_billing_group_switching",
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
							)
							continue
						}
						h.handleFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					reqLog.Warn("openai_chat_completions.upstream_failover_switching",
						zap.Int64("account_id", account.ID),
						zap.Int("upstream_status", failoverErr.StatusCode),
						zap.String("failover_phase", failoverErr.Phase),
						zap.Int("switch_count", switchCount),
						zap.Int("max_switches", maxAccountSwitches),
					)
					continue
				}
				h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, forwardModel, false, nil), false, nil, err)
				upstreamErrorAlreadyCommunicated := openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)
				recordOpenAIStreamRectifierSampleIf(recordRectifierSamples, c.Request.Context(), h.gatewayService, buildOpenAIStreamRectifierFailureSample(rectifierScope, account.ID, "", service.GetOpsRectifierRetryCount(c), rectifierState, openAIForwardFailureStatusCode(err)))
				wroteFallback := false
				if !upstreamErrorAlreadyCommunicated {
					wroteFallback = h.ensureOpenAIStreamReadErrorResponse(c, err, streamStarted)
					if !wroteFallback {
						wroteFallback = h.ensureForwardErrorResponse(c, streamStarted)
					}
				}
				reqLog.Warn("openai_chat_completions.forward_failed",
					zap.Int64("account_id", account.ID),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
					zap.Error(err),
				)
				submitChatUsage(result)
				return
			}
		}
		if result != nil {
			attachOpenAITimingBreakdownFromContext(c, result)
			recordOpenAIStreamRectifierSuccessSamples(recordRectifierSamples, c, h.gatewayService, rectifierScope, result, account.ID, service.GetOpsRectifierRetryCount(c), rectifierState)
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, forwardModel, result), result.SucceededForScheduling(), result.FirstTokenMs, result.UpstreamErrorCause)
		} else {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, forwardModel, nil), false, nil)
			return
		}
		if !result.SucceededForScheduling() && result.ImageCount <= 0 {
			// A measured Excel truncation is billable without clearing scheduler failures.
			if account.IsBasispointsExcelShadow() && result.ResponsesFinalUsageCaptured || account.IsOpenAISiwc() && result.BillableFailure {
				submitChatUsage(result)
			}
			return
		}

		submitChatUsage(result)
		writeOpenAIStreamCompletionEvents(c, &streamStarted, reqStream, apiKey, subscription)
		reqLog.Debug("openai_chat_completions.request_completed",
			zap.Int64("account_id", account.ID),
			zap.Int("switch_count", switchCount),
		)
		return
	}
}

// resolveOpenAIUpstreamEndpoint returns the actual upstream endpoint for an
// OpenAI-compatible account. A forwarding result is authoritative because a
// single inbound route may choose raw Chat or a Responses bridge at runtime.
// The account-based derivation remains as a fallback for existing callers and
// forwarding paths that do not report their endpoint yet.
func resolveOpenAIUpstreamEndpoint(c *gin.Context, account *service.Account, result *service.OpenAIForwardResult) string {
	if result != nil {
		if endpoint := strings.TrimSpace(result.UpstreamEndpoint); endpoint != "" {
			return endpoint
		}
	}
	if endpoint := service.GetActualOpenAIUpstreamEndpoint(c); endpoint != "" {
		return endpoint
	}
	if account != nil && account.Type == service.AccountTypeAPIKey &&
		!openai_compat.ShouldUseResponsesAPI(account.Extra) {
		return EndpointChatCompletions
	}
	return GetUpstreamEndpoint(c, account.Platform)
}
