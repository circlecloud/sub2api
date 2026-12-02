package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// Responses handles OpenAI Responses API endpoint for Anthropic platform groups.
// POST /v1/responses
// This converts Responses API requests to Anthropic format, forwards to Anthropic
// upstream, and converts responses back to Responses format.
func (h *GatewayHandler) Responses(c *gin.Context) {
	h.bindIDEExtensionEventAllowance(c)
	streamStarted := false

	requestStart := time.Now()

	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.responsesErrorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.responsesErrorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.gateway.responses",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)

	// Read request body
	body, err := readLenientJSONRequestBodyWithPrealloc(c.Request, h.cfg)
	if err != nil {
		if handleRequestBodyReadError(c, reqLog, err) {
			return
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		h.responsesErrorResponse(c, status, "invalid_request_error", message)
		return
	}

	if len(body) == 0 {
		h.responsesErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}

	setOpsRequestContext(c, "", false)

	// Validate JSON
	if !gjson.ValidBytes(body) {
		logRequestBodyParseFailure(reqLog, body, nil)
		h.responsesErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}

	// Extract model and stream using gjson (like OpenAI handler)
	modelResult := gjson.GetBytes(body, "model")
	if !modelResult.Exists() || modelResult.Type != gjson.String || modelResult.String() == "" {
		h.responsesErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	reqModel := modelResult.String()
	clientRequestModel := clientRequestedModel(c, reqModel)
	bindRequestedReasoningEffort(c, body, reqModel)
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	if !compositeTargetPlatformResolved(c, apiKey, reqModel) {
		h.responsesErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by composite groups")
		return
	}
	if rejectSystemOneOnlyPlatform(c, apiKey, h.responsesErrorResponse) {
		return
	}
	if cappedBody, changed, err := applyOpenAIReasoningEffortPolicyForRequest(c, apiKey, body); err != nil {
		respondOpenAIReasoningEffortPolicyError(c, err, h.responsesErrorResponse)
		return
	} else if changed {
		body = cappedBody
	}
	reqStream, ok := parseOpenAICompatibleStream(body)
	if !ok {
		h.responsesErrorResponse(c, http.StatusBadRequest, "invalid_request_error", invalidStreamFieldTypeMessage)
		return
	}
	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", reqStream))

	setOpsRequestContext(c, reqModel, reqStream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(reqStream, false)))
	requestCtx := c.Request.Context()
	// 定价上下文无条件装配：/v1/responses 是 token 计费端点，声明生图工具的
	// 混合请求同样按 token 计费（外加图片部分），其 token 利润保护不因请求体
	// 里的任何工具声明（含 Codex 被动 image_gen namespace）而关闭。生图意图
	// 仅用于能力路由与图片计费；独立图片/视频端点才在利润门范围之外。
	requestCtx, pricingAt := service.WithGatewayTokenRequestPricing(requestCtx)
	// body 已在本函数开头用 gjson.ValidBytes 校验过，之后只经过 sjson 改写
	// （applyOpenAIReasoningEffortPolicyForRequest），合法性保持，因此走跳过校验的
	// 变体，避免对同一份字节再全量校验一次。
	if service.IsImageGenerationIntentForPlatformValidated("/v1/responses", reqModel, body, openAICompatibleRequestPlatform(c.Request.Context(), apiKey)) {
		requestCtx = service.WithOpenAIImageGenerationIntent(requestCtx)
	}
	c.Request = c.Request.WithContext(requestCtx)

	// 解析渠道级模型映射
	channelMapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(requestCtx, apiKey.GroupID, reqModel)

	// Claude Code only restriction: /v1/responses is never a Claude Code
	// endpoint. With a fallback group the request continues and account selection
	// (checkClaudeCodeRestriction) schedules it in the fallback group; without one
	// it is rejected here.
	if apiKey.Group != nil && apiKey.Group.ClaudeCodeOnly && apiKey.Group.FallbackGroupID == nil {
		h.responsesErrorResponse(c, http.StatusForbidden, "permission_error",
			"This group is restricted to Claude Code clients (/v1/messages only)")
		return
	}
	if geminiImageGenerationRejected(c, apiKey, nil, reqModel, channelMapping.MappedModel) {
		h.responsesErrorResponse(c, http.StatusBadRequest, "invalid_request_error", service.ImageGenerationPermissionMessage())
		return
	}

	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, reqModel, body); decision != nil && !decision.AllowNextStage {
		h.responsesSecurityAuditError(c, decision)
		return
	}

	// Error passthrough binding
	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}

	subscription, _ := middleware2.GetSubscriptionFromContext(c)

	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())

	// 1. Acquire user concurrency slot; only queued requests increment the wait counter.
	userReleaseFunc, err := h.concurrencyHelper.AcquireGenerationUserSlotWithQueue(c, subject.UserID, subject.Concurrency, reqStream, &streamStarted)
	if err != nil {
		reqLog.Warn("gateway.responses.user_slot_acquire_failed", zap.Error(err))
		h.handleConcurrencyError(c, err, "user", streamStarted)
		return
	}
	userReleaseFunc = wrapReleaseOnDone(c.Request.Context(), userReleaseFunc)
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	requestCtx = c.Request.Context()
	// 2. Re-check billing
	if err := h.billingCacheService.CheckBillingEligibility(requestCtx, apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(requestCtx, apiKey)); err != nil {
		reqLog.Info("gateway.responses.billing_check_failed", zap.Error(err))
		if tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &apiKey, &subscription, err, streamStarted, false, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			reqModel, body = rebindBillingGroupRequestModel(c, nextKey, clientRequestModel, body)
			if nextKey.Group != nil && nextKey.Group.ClaudeCodeOnly {
				return service.ErrGroupEndpointNotSupported
			}
			validationCtx := c.Request.Context()
			if service.IsImageGenerationIntent("/v1/responses", reqModel, body) {
				validationCtx = service.WithOpenAIImageGenerationIntent(validationCtx)
			}
			return h.billingCacheService.CheckBillingEligibility(validationCtx, nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(validationCtx, nextKey))
		}) {
			if compositePlatformYieldPending(c) {
				return
			}
			requestCtx = c.Request.Context()
			if service.IsImageGenerationIntent("/v1/responses", reqModel, body) {
				requestCtx = service.WithOpenAIImageGenerationIntent(requestCtx)
			}
			channelMapping, _ = h.gatewayService.ResolveChannelMappingAndRestrict(requestCtx, apiKey.GroupID, reqModel)
		} else {
			if h.handleResponsesMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			status, code, message, reason, metadata, retryAfter := billingErrorDetailsWithMetadata(c.Request, err)
			if retryAfter > 0 {
				c.Header("Retry-After", strconv.Itoa(retryAfter))
			}
			h.responsesErrorResponseWithMetadata(c, status, code, message, reason, metadata)
			return
		}
	}

	// 余额模式在途预留：防止并发请求在预检时看到同一份余额而集体透支。
	inflightRelease, err := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(reqModel, body))
	if err != nil {
		reqLog.Info("gateway.responses.inflight_reservation_rejected", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(c.Request, err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.responsesErrorResponse(c, status, code, message)
		return
	}
	defer inflightRelease()

	// Parse request for session hash
	// body 已在本函数开头用 gjson.ValidBytes 校验过，之后只经过 sjson 改写
	// （applyOpenAIReasoningEffortPolicyForRequest），合法性保持，因此跳过重复校验。
	bodyRef := service.NewRequestBodyRef(body)
	parsedReq, _ := service.ParseGatewayRequestValidated(bodyRef, "responses")
	if parsedReq == nil {
		parsedReq = &service.ParsedRequest{Model: reqModel, Stream: reqStream, Body: bodyRef}
	}
	parsedReq.SessionContext = &service.SessionContext{
		ClientIP:  ip.GetClientIP(c),
		UserAgent: c.GetHeader("User-Agent"),
		APIKeyID:  apiKey.ID,
	}
	sessionHash := h.gatewayService.GenerateSessionHash(parsedReq)

	// 3. Account selection + failover loop
	fs := NewFailoverState(h.maxAccountSwitches, false)
	defer func() { fs.discardPendingOpenAIImageCooldown() }()
	resetFailoverAfterBillingGroupAdvance := func() {
		fs = NewFailoverState(h.maxAccountSwitches, false)
	}
	refreshBillingGroupRouteContext := func() {
		bodyRef = service.NewRequestBodyRef(body)
		parsedReq.Model = reqModel
		parsedReq.ReplaceBody(body)
		resetFailoverAfterBillingGroupAdvance()
		requestCtx = c.Request.Context()
		if service.IsImageGenerationIntent("/v1/responses", reqModel, body) {
			requestCtx = service.WithOpenAIImageGenerationIntent(requestCtx)
		}
		channelMapping, _ = h.gatewayService.ResolveChannelMappingAndRestrict(requestCtx, apiKey.GroupID, reqModel)
	}
	advanceToNextEligibleBillingGroup := func(failure error) bool {
		return tryAdvanceAPIKeyToNextBillingGroupValidated(c, &apiKey, &subscription, failure, streamStarted, false, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			reqModel, body = rebindBillingGroupRequestModel(c, nextKey, clientRequestModel, body)
			if nextKey.Group != nil && nextKey.Group.ClaudeCodeOnly {
				return service.ErrGroupEndpointNotSupported
			}
			imageIntent := service.IsImageGenerationIntent("/v1/responses", reqModel, body)
			if imageIntent && !service.GroupAllowsImageGeneration(nextKey.Group) {
				return service.ErrGroupImageNotSupported
			}
			validationCtx := c.Request.Context()
			if imageIntent {
				validationCtx = service.WithOpenAIImageGenerationIntent(validationCtx)
			}
			return h.billingCacheService.CheckBillingEligibility(validationCtx, nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(validationCtx, nextKey))
		})
	}

	for {
		if failoverClientGone(c) {
			return
		}
		selectCtx := service.WithAccountInterfaceCapability(requestCtx, service.AccountInterfaceCapabilityOpenAIResponses)
		selection, err := h.gatewayService.SelectAccountWithLoadAwareness(selectCtx, apiKey.GroupID, sessionHash, reqModel, fs.FailedAccountIDs, "", int64(0))
		if err == nil && (selection == nil || selection.Account == nil) {
			if selection != nil && selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
			err = service.ErrNoAvailableAccounts
		}
		if err != nil {
			if failoverClientGone(c) {
				reqLog.Info("gateway.responses.account_select_aborted_client_disconnected", zap.Error(err))
				return
			}
			fs.finalizePendingOpenAIImageCooldownBeforeUpstreamAttempt(requestCtx)
			if len(fs.FailedAccountIDs) == 0 || !isBillingGroupAccountExhaustion(err) {
				if tryYieldCompositePlatform(c, billingGroupSelectionFailoverCause(err, fs.LastFailoverErr), streamStarted, false, false) {
					return
				}
				recordCurrentBillingGroupAccountFailure(c, err, streamStarted, false)
				if advanceToNextEligibleBillingGroup(billingGroupSelectionFailoverCause(err, fs.LastFailoverErr)) {
					if compositePlatformYieldPending(c) {
						return
					}
					refreshBillingGroupRouteContext()
					continue
				}
				if h.handleResponsesMultiGroupRouteUnavailable(c, streamStarted) {
					return
				}
				cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, reqModel, reqModel, effectiveAPIKeyPlatform(c, apiKey))
				cls = classifySelectionFailureError(err, cls)
				if cls.ModelNotFound {
					h.responsesErrorResponse(c, cls.Status, cls.ErrType, cls.Message)
					return
				}
				markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				if clientMessage := accountSelectionClientMessage(err); clientMessage != "No available accounts" {
					h.responsesErrorResponse(c, http.StatusServiceUnavailable, "api_error", clientMessage)
					return
				}
				h.responsesNoAvailableAccountsResponse(c, http.StatusServiceUnavailable, apiKey.GroupID, apiKey.Group, reqModel, service.OpenAIAccountScheduleDecision{}, err, len(fs.FailedAccountIDs))
				return
			}
			action := fs.HandleSelectionExhausted(requestCtx)
			switch action {
			case FailoverContinue:
				continue
			case FailoverCanceled:
				failoverClientGone(c)
				return
			default:
				terminalErr := billingGroupSelectionFailoverCause(err, fs.LastFailoverErr)
				if tryYieldCompositePlatform(c, terminalErr, streamStarted, false, false) {
					return
				}
				recordCurrentBillingGroupAccountFailure(c, terminalErr, streamStarted, false)
				if advanceToNextEligibleBillingGroup(billingGroupSelectionFailoverCause(err, fs.LastFailoverErr)) {
					if compositePlatformYieldPending(c) {
						return
					}
					refreshBillingGroupRouteContext()
					continue
				}
				if h.handleResponsesMultiGroupRouteUnavailable(c, streamStarted) {
					return
				}
				if fs.LastFailoverErr != nil {
					h.handleResponsesFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
				} else {
					h.responsesErrorResponseWithMetadata(c, http.StatusBadGateway, "server_error", "All available accounts exhausted", errorReasonFailoverExhausted, nil)
				}
				return
			}
		}
		account := selection.Account
		if rejectSelectedAccountIfModerated(c, account.ID, selectionReleaseFunc(selection), h.responsesSecurityAuditError) {
			return
		}
		setOpsSelectedAccount(c, account.ID, account.Platform)

		// 4. Acquire account concurrency slot
		accountReleaseFunc := selection.ReleaseFunc
		if !selection.Acquired {
			if selection.WaitPlan == nil {
				fs.finalizePendingOpenAIImageCooldownBeforeUpstreamAttempt(requestCtx)
				markOpsRoutingCapacityLimited(c)
				if tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, streamStarted, false, false) {
					return
				}
				recordCurrentBillingGroupAccountFailure(c, service.ErrNoAvailableAccounts, streamStarted, false)
				if advanceToNextEligibleBillingGroup(accountSlotUnavailableFailoverCause(c, apiKey, streamStarted, false)) {
					if compositePlatformYieldPending(c) {
						return
					}
					refreshBillingGroupRouteContext()
					continue
				}
				if h.handleResponsesMultiGroupRouteUnavailable(c, streamStarted) {
					return
				}
				h.responsesNoAvailableAccountsResponse(c, http.StatusServiceUnavailable, apiKey.GroupID, apiKey.Group, reqModel, service.OpenAIAccountScheduleDecision{}, service.ErrNoAvailableAccounts, len(fs.FailedAccountIDs))
				return
			}
			waitScope := accountWaitPlanSlotType(selection.WaitPlan)
			accountReleaseFunc, err = h.concurrencyHelper.waitForAccountSelectionPlan(
				c,
				selection.WaitPlan,
				reqStream,
				&streamStarted,
				true,
			)
			if err != nil {
				fs.finalizePendingOpenAIImageCooldownBeforeUpstreamAttempt(requestCtx)
				reqLog.Warn("gateway.responses.account_slot_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				h.handleConcurrencyError(c, err, waitScope, streamStarted)
				return
			}
		}
		// 终检与准入后绑定必须使用选号结果携带的门：门安装在调度栈的局部
		// ctx 上（composite/fallback 还可能解析出与入口分组不同的门），直接用
		// requestCtx 会退化为空操作。
		admissionCtx := service.ContextWithSelectionProfitGate(requestCtx, selection)
		latest, vetoed, reason := h.gatewayService.GatewayProfitControlVetoLatest(admissionCtx, account)
		if vetoed {
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			reqLog.Debug("gateway.responses.account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
			if fs.RecordProfitVeto(account.ID) == FailoverExhausted {
				reqLog.Warn("gateway.responses.profit_veto_attempts_exhausted", zap.Int("profit_veto_count", fs.ProfitVetoCount()))
				if tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, streamStarted, false, false) {
					return
				}
				h.responsesErrorResponse(c, http.StatusServiceUnavailable, "api_error", profitVetoExhaustedMessage)
				return
			}
			continue
		}
		account = latest
		selection.Account = latest
		if selection.ProfitGateActive() {
			if err := h.gatewayService.BindStickySessionAfterProfitAdmission(admissionCtx, apiKey.GroupID, sessionHash, account.ID); err != nil {
				reqLog.Warn("gateway.responses.bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			}
		}
		accountReleaseFunc = wrapReleaseOnDone(c.Request.Context(), accountReleaseFunc)

		// 5. Forward request
		writerSizeBeforeForward := c.Writer.Size()
		forwardBody := body
		if channelMapping.Mapped {
			forwardBody = h.gatewayService.ReplaceModelInBody(body, channelMapping.MappedModel)
		}
		var result *service.ForwardResult
		setActualUpstreamEndpoint(c, "")
		if shouldUseAntigravityCompat(account) && !h.hasAntigravityForwarder(account) {
			h.responsesErrorResponse(c, http.StatusBadGateway, "upstream_error", "Antigravity compatibility service is not configured")
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			return
		}
		func() {
			restoreWriter := h.wrapGatewayStreamInitialEvents(c, reqStream)
			defer restoreWriter()
			if shouldUseAntigravityCompat(account) {
				setActualUpstreamEndpoint(c, EndpointAntigravityGenerateContent)
				result, err = h.antigravityForwarder(account).ForwardAsResponses(antigravityForwardContext(requestCtx, account, apiKey.GroupID), c, account, forwardBody, parsedReq)
			} else if account.Platform == service.PlatformKiro && h.kiroGatewayService != nil {
				result, err = h.kiroGatewayService.ForwardAsResponses(service.WithKiroCacheKey(requestCtx, sessionHash), c, account, forwardBody, parsedReq)
			} else {
				result, err = h.gatewayService.ForwardAsResponses(requestCtx, c, account, forwardBody, parsedReq)
			}
		}()

		if accountReleaseFunc != nil {
			accountReleaseFunc()
		}

		// 提交 usage 记录。成功路径与"流中断但 Forward 已观测到 usage 的部分结果"
		// 错误路径共用；已有部分结果的尝试记录 usage 后结束，不再重放。
		submitForwardUsage := func(result *service.ForwardResult) {
			userAgent := c.GetHeader("User-Agent")
			clientIP := ip.GetClientIP(c)
			requestPayloadHash := service.HashUsageRequestPayload(body)
			inboundEndpoint := GetInboundEndpoint(c)
			upstreamEndpoint := GetUpstreamEndpoint(c, account.Platform)

			quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)
			sessionID := service.ExtractClientSessionID(c)
			stampForwardRequestedReasoningEffort(result, service.RequestedReasoningEffortFromContext(c.Request.Context()))
			channelUsageFields := clientRequestedUsageFields(c, channelMapping, reqModel, result.UpstreamModel)
			h.submitUsageRecordTask(c.Request.Context(), func(ctx context.Context) {
				if err := h.gatewayService.RecordUsage(ctx, &service.RecordUsageInput{
					Result:             result,
					QuotaPlatform:      quotaPlatform,
					APIKey:             apiKey,
					User:               apiKey.User,
					Account:            account,
					Subscription:       subscription,
					PricingAt:          pricingAt,
					InboundEndpoint:    inboundEndpoint,
					UpstreamEndpoint:   upstreamEndpoint,
					UserAgent:          userAgent,
					IPAddress:          clientIP,
					RequestPayloadHash: requestPayloadHash,
					APIKeyService:      h.apiKeyService,
					SessionID:          sessionID,
					ChannelUsageFields: channelUsageFields,
				}); err != nil {
					reqLog.Error("gateway.responses.record_usage_failed",
						zap.Int64("account_id", account.ID),
						zap.Error(err),
					)
				}
			})
		}

		if err != nil && ((result != nil && result.ClientDisconnect) || failoverClientGone(c)) {
			fs.discardOpenAIImageCooldownAttempt(err)
			if result != nil {
				submitForwardUsage(result)
			}
			return
		}
		var failoverErr *service.UpstreamFailoverError
		_ = errors.As(err, &failoverErr)
		irreversibleAttempt := err != nil && (result != nil ||
			c.Writer.Size() != writerSizeBeforeForward || gatewayForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err))
		if irreversibleAttempt {
			failoverErr = fs.observeIrreversibleOpenAIImageCooldownAttempt(requestCtx, account.ID, err)
		} else {
			failoverErr = fs.observeOpenAIImageCooldownAttempt(requestCtx, account.ID, err)
		}
		if err != nil {
			if failoverErr != nil {
				// Partial results or client-visible output make replay unsafe.
				if result != nil || c.Writer.Size() != writerSizeBeforeForward {
					if result != nil {
						submitForwardUsage(result)
					}
					h.handleResponsesFailoverExhausted(c, failoverErr, streamStarted || c.Writer.Size() != writerSizeBeforeForward)
					return
				}
				action := fs.HandleFailoverError(requestCtx, h.gatewayService, account, account.ID, account.Platform, service.SameAccountFailoverRetryLimit(account), failoverErr)
				switch action {
				case FailoverContinue:
					continue
				case FailoverExhausted:
					if tryYieldCompositePlatform(c, failoverErr, streamStarted, false, result != nil) {
						return
					}
					if advanceToNextEligibleBillingGroup(billingGroupSelectionFailoverCause(err, fs.LastFailoverErr)) {
						if compositePlatformYieldPending(c) {
							return
						}
						refreshBillingGroupRouteContext()
						reqLog.Warn("gateway.responses.upstream_failover_billing_group_switching",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						continue
					}
					h.handleResponsesFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
					return
				case FailoverCanceled:
					failoverClientGone(c)
					return
				}
			}
			upstreamErrorAlreadyCommunicated := gatewayForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)
			wroteFallback := false
			if !upstreamErrorAlreadyCommunicated {
				wroteFallback = h.ensureForwardErrorResponse(c, streamStarted)
			}
			reqLog.Error("gateway.responses.forward_failed",
				zap.Int64("account_id", account.ID),
				zap.Bool("fallback_error_response_written", wroteFallback),
				zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
				zap.Error(err),
			)
			// The response is already committed, so the client retries; send that
			// retry through scheduling again instead of back to this account.
			h.gatewayService.ReleaseStickySessionAfterCommittedNoContent(context.WithoutCancel(requestCtx), apiKey.GroupID, sessionHash, account.ID, err)
			if result != nil {
				submitForwardUsage(result)
			}
			return
		}

		// 6. Record usage
		submitForwardUsage(result)
		return
	}
}

// responsesErrorResponse writes an error in OpenAI Responses API format.
func (h *GatewayHandler) responsesErrorResponse(c *gin.Context, status int, code, message string) {
	h.responsesErrorResponseWithReason(c, status, code, message, "")
}

func (h *GatewayHandler) responsesErrorResponseWithReason(c *gin.Context, status int, code, message, reason string) {
	h.responsesErrorResponseWithMetadata(c, status, code, message, reason, nil)
}

func (h *GatewayHandler) responsesErrorResponseWithMetadata(c *gin.Context, status int, code, message, reason string, metadata gin.H) {
	errorPayload := structuredErrorPayload(code, message, reason, metadata)
	// Responses 旧路径使用 code；保留 code 兼容，同时补齐与 OpenAI/Gateway SSE 一致的 error.type。
	errorPayload["code"] = code
	c.JSON(status, gin.H{
		"error": errorPayload,
	})
}

func (h *GatewayHandler) responsesNoAvailableAccountsResponse(c *gin.Context, status int, groupID *int64, group *service.Group, requestedModel string, decision service.OpenAIAccountScheduleDecision, err error, excludedAccountCount int) {
	if h.handleResponsesMultiGroupRouteUnavailable(c, false) {
		return
	}
	message, reason, metadata := buildNoAvailableAccountsStructuredError(groupID, group, requestedModel, decision, err, excludedAccountCount, group != nil && group.Platform == service.PlatformOpenAI && h.settingService.OpenAIHideGroupNameInErrors(c.Request.Context()))
	h.responsesErrorResponseWithMetadata(c, status, "api_error", message, reason, metadata)
}

// handleResponsesFailoverExhausted writes a failover-exhausted error in Responses format.
func (h *GatewayHandler) handleResponsesFailoverExhausted(c *gin.Context, lastErr *service.UpstreamFailoverError, streamStarted bool) {
	if billingGroupValidationFailure(c) != nil {
		h.handleResponsesMultiGroupRouteUnavailable(c, streamStarted)
		return
	}
	if lastErr != nil {
		applyRateLimitRetryAfter(c, lastErr, h.cfg)
	}

	statusCode := http.StatusBadGateway
	if lastErr != nil && lastErr.StatusCode > 0 {
		statusCode = lastErr.StatusCode
	}
	status, code, message := statusCode, "server_error", "All available accounts exhausted"
	if lastErr != nil && lastErr.IsCredentialFailure() {
		status, message = credentialFailoverClientResponse(lastErr)
	} else if lastErr != nil && lastErr.IsOpenAICapacityShed() && strings.TrimSpace(lastErr.ClientMessage) != "" {
		status = lastErr.ClientStatusCode
		if status <= 0 {
			status = http.StatusServiceUnavailable
		}
		message = lastErr.ClientMessage
	} else if lastErr != nil && service.IsOpenAISilentRefusalErrorBody(lastErr.ResponseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.OpenAISilentRefusalClientMessage(), "")
		status, code, message = http.StatusBadGateway, "upstream_error", service.OpenAISilentRefusalClientMessage()
	} else if lastErr != nil && statusCode == http.StatusTooManyRequests {
		status, code, message = http.StatusTooManyRequests, "rate_limit_error", "All available accounts are currently rate-limited. Please retry later."
	}
	if streamStarted {
		// A slot-wait heartbeat commits HTTP 200 before any upstream response.
		// In that case a terminal frame is still required; once any semantic or
		// official terminal bytes exist, preserve them without appending a second
		// generic response.failed.
		service.MarkOpsStreamError(c, code, message, status)
		if c != nil && c.Writer != nil && (c.Writer.Size() <= 0 || gatewayStreamHasOnlyHeartbeats(c)) {
			writeResponsesFailedSSEWithCode(c, code, "", message)
		}
		return
	}
	h.responsesErrorResponseWithMetadata(c, status, code, message, errorReasonFailoverExhausted, buildFailoverExhaustedMetadata(lastErr))
}
