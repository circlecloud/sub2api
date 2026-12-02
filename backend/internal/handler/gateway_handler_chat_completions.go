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

// ChatCompletions handles OpenAI Chat Completions API endpoint for Anthropic platform groups.
// POST /v1/chat/completions
// This converts Chat Completions requests to Anthropic format (via Responses format chain),
// forwards to Anthropic upstream, and converts responses back to Chat Completions format.
func (h *GatewayHandler) ChatCompletions(c *gin.Context) {
	h.bindIDEExtensionEventAllowance(c)
	streamStarted := false

	requestStart := time.Now()

	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.chatCompletionsErrorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.chatCompletionsErrorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.gateway.chat_completions",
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
		h.chatCompletionsErrorResponse(c, status, "invalid_request_error", message)
		return
	}

	if len(body) == 0 {
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}

	setOpsRequestContext(c, "", false)

	// Validate JSON
	if !gjson.ValidBytes(body) {
		logRequestBodyParseFailure(reqLog, body, nil)
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}

	// Extract model and stream
	modelResult := gjson.GetBytes(body, "model")
	if !modelResult.Exists() || modelResult.Type != gjson.String || modelResult.String() == "" {
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	reqModel := modelResult.String()
	clientRequestModel := clientRequestedModel(c, reqModel)
	bindRequestedReasoningEffort(c, body, reqModel)
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	if !compositeTargetPlatformResolved(c, apiKey, reqModel) {
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by composite groups")
		return
	}
	if rejectSystemOneOnlyPlatform(c, apiKey, h.chatCompletionsErrorResponse) {
		return
	}
	if cappedBody, changed, err := applyOpenAIReasoningEffortPolicyForRequest(c, apiKey, body); err != nil {
		respondOpenAIReasoningEffortPolicyError(c, err, h.chatCompletionsErrorResponse)
		return
	} else if changed {
		body = cappedBody
	}
	reqStream, ok := parseOpenAICompatibleStream(body)
	if !ok {
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", invalidStreamFieldTypeMessage)
		return
	}
	if service.IsGPTImageGenerationModel(reqModel) {
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "This model is not supported on the Chat Completions endpoint")
		return
	}
	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", reqStream))

	setOpsRequestContext(c, reqModel, reqStream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(reqStream, false)))
	pricingCtx, pricingAt := service.WithGatewayTokenRequestPricing(c.Request.Context())
	c.Request = c.Request.WithContext(pricingCtx)

	// 解析渠道级模型映射
	channelMapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)

	// Claude Code only restriction: /v1/chat/completions is never a Claude Code
	// endpoint. With a fallback group the request continues and account selection
	// (checkClaudeCodeRestriction) schedules it in the fallback group; without one
	// it is rejected here.
	if apiKey.Group != nil && apiKey.Group.ClaudeCodeOnly && apiKey.Group.FallbackGroupID == nil {
		h.chatCompletionsErrorResponse(c, http.StatusForbidden, "permission_error",
			"This group is restricted to Claude Code clients (/v1/messages only)")
		return
	}
	if geminiImageGenerationRejected(c, apiKey, nil, reqModel, channelMapping.MappedModel) {
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", service.ImageGenerationPermissionMessage())
		return
	}

	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIChat, reqModel, body); decision != nil && !decision.AllowNextStage {
		h.openAISecurityAuditError(c, decision)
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
		reqLog.Warn("gateway.cc.user_slot_acquire_failed", zap.Error(err))
		h.handleConcurrencyError(c, err, "user", streamStarted)
		return
	}
	userReleaseFunc = wrapReleaseOnDone(c.Request.Context(), userReleaseFunc)
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	// 2. Re-check billing
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("gateway.cc.billing_check_failed", zap.Error(err))
		if tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &apiKey, &subscription, err, streamStarted, false, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			reqModel, body = rebindBillingGroupRequestModel(c, nextKey, clientRequestModel, body)
			if nextKey.Group != nil && nextKey.Group.ClaudeCodeOnly {
				return service.ErrGroupEndpointNotSupported
			}
			return h.billingCacheService.CheckBillingEligibility(c.Request.Context(), nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(c.Request.Context(), nextKey))
		}) {
			if compositePlatformYieldPending(c) {
				return
			}
			channelMapping, _ = h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
		} else {
			if h.handleCCMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			status, code, message, reason, metadata, retryAfter := billingErrorDetailsWithMetadata(c.Request, err)
			if retryAfter > 0 {
				c.Header("Retry-After", strconv.Itoa(retryAfter))
			}
			h.chatCompletionsErrorResponseWithMetadata(c, status, code, message, reason, metadata)
			return
		}
	}

	// 余额模式在途预留：防止并发请求在预检时看到同一份余额而集体透支。
	inflightRelease, err := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(reqModel, body))
	if err != nil {
		reqLog.Info("gateway.cc.inflight_reservation_rejected", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(c.Request, err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.chatCompletionsErrorResponse(c, status, code, message)
		return
	}
	defer inflightRelease()

	// Parse request for session hash
	// body 已在本函数开头用 gjson.ValidBytes 校验过，之后只经过 sjson 改写
	// （applyOpenAIReasoningEffortPolicyForRequest），合法性保持，因此跳过重复校验。
	bodyRef := service.NewRequestBodyRef(body)
	parsedReq, _ := service.ParseGatewayRequestValidated(bodyRef, "chat_completions")
	if parsedReq == nil {
		parsedReq = &service.ParsedRequest{Model: reqModel, Stream: reqStream, Body: bodyRef}
	}
	parsedReq.SessionContext = &service.SessionContext{
		ClientIP:  ip.GetClientIP(c),
		UserAgent: c.GetHeader("User-Agent"),
		APIKeyID:  apiKey.ID,
	}
	sessionHash := h.gatewayService.GenerateSessionHash(parsedReq)
	groupPlatform := effectiveAPIKeyPlatform(c, apiKey)
	selectionSessionHash := sessionHash
	if groupPlatform == service.PlatformGemini && selectionSessionHash != "" {
		selectionSessionHash = "gemini:" + selectionSessionHash
	}
	// 3. Account selection + failover loop
	fs := NewFailoverState(h.maxAccountSwitches, false)
	if groupPlatform == service.PlatformGemini {
		fs = NewFailoverState(h.maxAccountSwitchesGemini, false)
	}
	defer func() { fs.discardPendingOpenAIImageCooldown() }()
	resetFailoverAfterBillingGroupAdvance := func() {
		fs = NewFailoverState(h.maxAccountSwitches, false)
		if groupPlatform == service.PlatformGemini {
			fs = NewFailoverState(h.maxAccountSwitchesGemini, false)
		}
	}
	refreshBillingGroupRouteContext := func() {
		bodyRef = service.NewRequestBodyRef(body)
		parsedReq.Model = reqModel
		parsedReq.ReplaceBody(body)
		channelMapping, _ = h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
		groupPlatform = ""
		if apiKey.Group != nil {
			groupPlatform = apiKey.Group.Platform
		}
		selectionSessionHash = sessionHash
		if groupPlatform == service.PlatformGemini && selectionSessionHash != "" {
			selectionSessionHash = "gemini:" + selectionSessionHash
		}
		resetFailoverAfterBillingGroupAdvance()
	}
	advanceToNextEligibleBillingGroup := func(failure error) bool {
		return tryAdvanceAPIKeyToNextBillingGroupValidated(c, &apiKey, &subscription, failure, streamStarted, false, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			reqModel, body = rebindBillingGroupRequestModel(c, nextKey, clientRequestModel, body)
			if nextKey.Group != nil && nextKey.Group.ClaudeCodeOnly {
				return service.ErrGroupEndpointNotSupported
			}
			return h.billingCacheService.CheckBillingEligibility(c.Request.Context(), nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(c.Request.Context(), nextKey))
		})
	}

	for {
		if failoverClientGone(c) {
			return
		}
		selectCtx := service.WithAccountInterfaceCapability(c.Request.Context(), service.AccountInterfaceCapabilityOpenAIChat)
		selection, err := h.gatewayService.SelectAccountWithLoadAwareness(selectCtx, apiKey.GroupID, selectionSessionHash, reqModel, fs.FailedAccountIDs, "", int64(0))
		if err == nil && (selection == nil || selection.Account == nil) {
			if selection != nil && selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
			err = service.ErrNoAvailableAccounts
		}
		if err != nil {
			if failoverClientGone(c) {
				reqLog.Info("gateway.cc.account_select_aborted_client_disconnected", zap.Error(err))
				return
			}
			fs.finalizePendingOpenAIImageCooldownBeforeUpstreamAttempt(c.Request.Context())
			markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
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
				if h.handleCCMultiGroupRouteUnavailable(c, streamStarted) {
					return
				}
				cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, reqModel, reqModel, groupPlatform)
				cls = classifySelectionFailureError(err, cls)
				if cls.ModelNotFound {
					h.chatCompletionsErrorResponse(c, cls.Status, cls.ErrType, cls.Message)
					return
				}
				markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				if clientMessage := accountSelectionClientMessage(err); clientMessage != "No available accounts" {
					h.chatCompletionsErrorResponse(c, http.StatusServiceUnavailable, "api_error", clientMessage)
					return
				}
				h.chatCompletionsNoAvailableAccountsResponse(c, http.StatusServiceUnavailable, apiKey.GroupID, apiKey.Group, reqModel, service.OpenAIAccountScheduleDecision{}, err, len(fs.FailedAccountIDs))
				return
			}
			action := fs.HandleSelectionExhausted(c.Request.Context())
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
				if h.handleCCMultiGroupRouteUnavailable(c, streamStarted) {
					return
				}
				if fs.LastFailoverErr != nil {
					h.handleCCFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
				} else {
					h.chatCompletionsErrorResponseWithMetadata(c, http.StatusBadGateway, "server_error", "All available accounts exhausted", errorReasonFailoverExhausted, nil)
				}
				return
			}
		}
		account := selection.Account
		if rejectSelectedAccountIfModerated(c, account.ID, selectionReleaseFunc(selection), h.openAISecurityAuditError) {
			return
		}
		setOpsSelectedAccount(c, account.ID, account.Platform)

		// 4. Acquire account concurrency slot
		accountReleaseFunc := selection.ReleaseFunc
		if !selection.Acquired {
			if selection.WaitPlan == nil {
				fs.finalizePendingOpenAIImageCooldownBeforeUpstreamAttempt(c.Request.Context())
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
				if h.handleCCMultiGroupRouteUnavailable(c, streamStarted) {
					return
				}
				h.chatCompletionsNoAvailableAccountsResponse(c, http.StatusServiceUnavailable, apiKey.GroupID, apiKey.Group, reqModel, service.OpenAIAccountScheduleDecision{}, service.ErrNoAvailableAccounts, len(fs.FailedAccountIDs))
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
				fs.finalizePendingOpenAIImageCooldownBeforeUpstreamAttempt(c.Request.Context())
				reqLog.Warn("gateway.cc.account_slot_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				h.handleConcurrencyError(c, err, waitScope, streamStarted)
				return
			}
		}
		// 终检与准入后绑定使用选号结果携带的门（见 responses 同名注释）。
		admissionCtx := service.ContextWithSelectionProfitGate(c.Request.Context(), selection)
		latest, vetoed, reason := h.gatewayService.GatewayProfitControlVetoLatest(admissionCtx, account)
		if vetoed {
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			reqLog.Debug("gateway.cc.account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
			if fs.RecordProfitVeto(account.ID) == FailoverExhausted {
				reqLog.Warn("gateway.cc.profit_veto_attempts_exhausted", zap.Int("profit_veto_count", fs.ProfitVetoCount()))
				if tryYieldCompositePlatform(c, service.ErrNoAvailableAccounts, streamStarted, false, false) {
					return
				}
				h.chatCompletionsErrorResponse(c, http.StatusServiceUnavailable, "api_error", profitVetoExhaustedMessage)
				return
			}
			continue
		}
		account = latest
		selection.Account = latest
		if selection.ProfitGateActive() {
			if err := h.gatewayService.BindStickySessionAfterProfitAdmission(admissionCtx, apiKey.GroupID, selectionSessionHash, account.ID); err != nil {
				reqLog.Warn("gateway.cc.bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			}
		}
		accountReleaseFunc = wrapReleaseOnDone(c.Request.Context(), accountReleaseFunc)

		if groupPlatform == service.PlatformGemini && account.Platform != service.PlatformGemini {
			fs.finalizePendingOpenAIImageCooldownBeforeUpstreamAttempt(c.Request.Context())
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			fs.FailedAccountIDs[account.ID] = struct{}{}
			continue
		}

		// 5. Forward request
		writerSizeBeforeForward := c.Writer.Size()
		forwardBody := body
		if channelMapping.Mapped {
			forwardBody = h.gatewayService.ReplaceModelInBody(body, channelMapping.MappedModel)
		}
		var result *service.ForwardResult
		setActualUpstreamEndpoint(c, "")
		if account.Platform == service.PlatformGemini && h.geminiCompatService == nil {
			fs.finalizePendingOpenAIImageCooldownBeforeUpstreamAttempt(c.Request.Context())
			h.chatCompletionsErrorResponse(c, http.StatusBadGateway, "upstream_error", "Gemini compatibility service is not configured")
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			return
		}
		if account.Platform != service.PlatformGemini && shouldUseAntigravityCompat(account) && !h.hasAntigravityForwarder(account) {
			h.chatCompletionsErrorResponse(c, http.StatusBadGateway, "upstream_error", "Antigravity compatibility service is not configured")
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			return
		}
		func() {
			restoreWriter := h.wrapGatewayStreamInitialEvents(c, reqStream)
			defer restoreWriter()
			if account.Platform == service.PlatformGemini {
				result, err = h.geminiCompatService.ForwardAsChatCompletions(c.Request.Context(), c, account, forwardBody)
			} else if shouldUseAntigravityCompat(account) {
				setActualUpstreamEndpoint(c, EndpointAntigravityGenerateContent)
				result, err = h.antigravityForwarder(account).ForwardAsChatCompletions(antigravityForwardContext(c.Request.Context(), account, apiKey.GroupID), c, account, forwardBody, parsedReq)
			} else if account.Platform == service.PlatformKiro && h.kiroGatewayService != nil {
				result, err = h.kiroGatewayService.ForwardAsChatCompletions(service.WithKiroCacheKey(c.Request.Context(), sessionHash), c, account, forwardBody, parsedReq)
			} else {
				result, err = h.gatewayService.ForwardAsChatCompletions(c.Request.Context(), c, account, forwardBody, parsedReq)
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
					reqLog.Error("gateway.cc.record_usage_failed",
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
			failoverErr = fs.observeIrreversibleOpenAIImageCooldownAttempt(c.Request.Context(), account.ID, err)
		} else {
			failoverErr = fs.observeOpenAIImageCooldownAttempt(c.Request.Context(), account.ID, err)
		}
		if err != nil {
			if failoverErr != nil {
				if result != nil || c.Writer.Size() != writerSizeBeforeForward {
					if result != nil {
						submitForwardUsage(result)
					}
					h.handleCCFailoverExhausted(c, failoverErr, streamStarted || c.Writer.Size() != writerSizeBeforeForward)
					return
				}
				action := fs.HandleFailoverError(c.Request.Context(), h.gatewayService, account, account.ID, account.Platform, service.SameAccountFailoverRetryLimit(account), failoverErr)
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
						reqLog.Warn("gateway.cc.upstream_failover_billing_group_switching",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						continue
					}
					h.handleCCFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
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
			reqLog.Error("gateway.cc.forward_failed",
				zap.Int64("account_id", account.ID),
				zap.Bool("fallback_error_response_written", wroteFallback),
				zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
				zap.Error(err),
			)
			h.gatewayService.ReleaseStickySessionAfterCommittedNoContent(context.WithoutCancel(c.Request.Context()), apiKey.GroupID, selectionSessionHash, account.ID, err)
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

// chatCompletionsErrorResponse writes an error in OpenAI Chat Completions format.
func (h *GatewayHandler) chatCompletionsErrorResponse(c *gin.Context, status int, errType, message string) {
	h.chatCompletionsErrorResponseWithReason(c, status, errType, message, "")
}

func (h *GatewayHandler) chatCompletionsErrorResponseWithReason(c *gin.Context, status int, errType, message, reason string) {
	h.chatCompletionsErrorResponseWithMetadata(c, status, errType, message, reason, nil)
}

func (h *GatewayHandler) chatCompletionsErrorResponseWithMetadata(c *gin.Context, status int, errType, message, reason string, metadata gin.H) {
	c.JSON(status, gin.H{
		"error": structuredErrorPayload(errType, message, reason, metadata),
	})
}

func (h *GatewayHandler) chatCompletionsNoAvailableAccountsResponse(c *gin.Context, status int, groupID *int64, group *service.Group, requestedModel string, decision service.OpenAIAccountScheduleDecision, err error, excludedAccountCount int) {
	if h.handleMultiGroupRouteUnavailable(c, false) {
		return
	}
	message, reason, metadata := buildNoAvailableAccountsStructuredError(groupID, group, requestedModel, decision, err, excludedAccountCount, group != nil && group.Platform == service.PlatformOpenAI && h.settingService.OpenAIHideGroupNameInErrors(c.Request.Context()))
	h.chatCompletionsErrorResponseWithMetadata(c, status, "api_error", message, reason, metadata)
}

// handleCCFailoverExhausted writes a failover-exhausted error in CC format.
func (h *GatewayHandler) handleCCFailoverExhausted(c *gin.Context, lastErr *service.UpstreamFailoverError, streamStarted bool) {
	if billingGroupValidationFailure(c) != nil {
		h.handleCCMultiGroupRouteUnavailable(c, streamStarted)
		return
	}
	if streamStarted {
		return
	}
	if lastErr != nil {
		applyRateLimitRetryAfter(c, lastErr, h.cfg)
	}
	if lastErr != nil && lastErr.IsCredentialFailure() {
		status, message := credentialFailoverClientResponse(lastErr)
		h.chatCompletionsErrorResponse(c, status, "server_error", message)
		return
	}
	if lastErr != nil && lastErr.IsOpenAICapacityShed() && strings.TrimSpace(lastErr.ClientMessage) != "" {
		status := lastErr.ClientStatusCode
		if status <= 0 {
			status = http.StatusServiceUnavailable
		}
		h.chatCompletionsErrorResponse(c, status, "server_error", lastErr.ClientMessage)
		return
	}
	statusCode := http.StatusBadGateway
	if lastErr != nil && lastErr.StatusCode > 0 {
		statusCode = lastErr.StatusCode
	}
	if lastErr != nil && service.IsOpenAISilentRefusalErrorBody(lastErr.ResponseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.OpenAISilentRefusalClientMessage(), "")
		h.chatCompletionsErrorResponse(c, http.StatusBadGateway, "upstream_error", service.OpenAISilentRefusalClientMessage())
		return
	}
	h.chatCompletionsErrorResponseWithMetadata(c, statusCode, "server_error", "All available accounts exhausted", errorReasonFailoverExhausted, buildFailoverExhaustedMetadata(lastErr))
}
