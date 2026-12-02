package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

func bindOpenAIImagesAttemptContext(c *gin.Context) context.Context {
	requestCtx := service.WithOpenAIImagesEndpoint(service.WithOpenAIImageGenerationIntent(c.Request.Context()))
	requestCtx = service.WithOpenAIImageRequestRetryState(requestCtx)
	c.Request = c.Request.WithContext(requestCtx)
	return requestCtx
}

// Images handles OpenAI Images API requests.
// POST /v1/images/generations
// POST /v1/images/edits
func (h *OpenAIGatewayHandler) Images(c *gin.Context) {
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)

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
		"handler.openai_gateway.images",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)
	if !h.ensureResponsesDependencies(c, reqLog) {
		return
	}

	body, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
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

	if isMultipartImagesContentType(c.GetHeader("Content-Type")) {
		setOpsRequestContext(c, "", false)
	} else {
		setOpsRequestContext(c, "", false)
	}

	parsed, err := h.gatewayService.ParseOpenAIImagesRequest(c, body)
	if err != nil {
		middleware2.RecordExcelDashboardIngressError(c, err)
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	if routed, changed, routePolicyErr := h.gatewayService.ApplyOpenAIImagesGroupRoutingPolicy(c.Request.Context(), apiKey.GroupID, parsed); routePolicyErr != nil {
		if service.IsOpenAIImagesFreeOnlyUnsupportedParametersError(routePolicyErr) {
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", routePolicyErr.Error())
			return
		}
		reqLog.Warn("openai.images.group_route_policy_failed", zap.Error(routePolicyErr))
	} else if changed {
		parsed = routed
		reqLog.Info("openai.images.group_route_policy_applied", zap.String("capability", string(parsed.RequiredCapability)))
	}
	requestModel := parsed.Model
	if !middleware2.EnforceAPIKeyModelAllowlist(c, clientRequestedModel(c, requestModel)) {
		return
	}
	ensureCompositeTargetPlatform(c, apiKey, requestModel)
	clientRequestModel := clientRequestedModel(c, requestModel)
	routingModel := requestModel
	if resolvedModel, ok := service.ResolvedUpstreamModelFromContext(c.Request.Context()); ok {
		routingModel = resolvedModel
	}
	if !compositeTargetPlatformAllowed(c, apiKey, requestModel, service.PlatformOpenAI) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by this OpenAI-compatible endpoint for composite groups")
		return
	}

	reqLog = reqLog.With(
		zap.String("model", clientRequestModel),
		zap.String("routing_model", routingModel),
		zap.Bool("stream", parsed.Stream),
		zap.Bool("multipart", parsed.Multipart),
		zap.String("capability", string(parsed.RequiredCapability)),
		zap.String("img_quality", parsed.Quality),
		zap.String("img_size", parsed.Size),
	)

	if !service.GroupAllowsImageGeneration(apiKey.Group) {
		h.errorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
		return
	}
	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIImages, requestModel, parsed.ModerationBody()); decision != nil && !decision.AllowNextStage {
		h.openAISecurityAuditError(c, decision)
		return
	}

	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())
	userReleaseFunc, acquired := h.acquireGenerationUserSlot(c, subject.UserID, subject.Concurrency, parsed.Stream, &streamStarted, reqLog)
	if !acquired {
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	imageReleaseFunc, acquired := h.acquireImageGenerationSlot(c, streamStarted)
	if !acquired {
		return
	}
	if imageReleaseFunc != nil {
		defer imageReleaseFunc()
	}

	setOpsRequestContext(c, clientRequestModel, parsed.Stream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(parsed.Stream, false)))

	task, err := service.OpenAIImagesRequestToTask(parsed, body)
	if err != nil {
		middleware2.RecordExcelDashboardIngressError(c, err)
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	task.SetOpenAIImagePreuploadGroupID(apiKey.GroupID)
	if err := task.SetOpenAIImageUpscalePolicyHeaders(apiKey.GroupID, c.Request.Header); err != nil {
		h.errorResponse(c, http.StatusUnprocessableEntity, "invalid_request_error", err.Error())
		return
	}
	preuploadBinding, err := h.gatewayService.BindOpenAIImagePreuploads(c.Request.Context(), openAIImagePreuploadOwner(subject), task)
	if err != nil {
		h.handleOpenAIImagePreuploadBindingError(c, err, streamStarted)
		return
	}
	if preuploadBinding != nil {
		task.SetOpenAIImagePreuploadBinding(preuploadBinding)
	}

	imageCtx := service.PrepareOpenAIImageSizeRouting(c.Request.Context(), task)
	imageCtx = service.WithOpenAIImageHTTPSizeAdmission(imageCtx)
	c.Request = c.Request.WithContext(service.WithOpenAIImageSchedulingDiagnostics(service.WithExcelImageAdmissionTask(imageCtx, task), task))

	channelMapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, routingModel)
	task.ReasoningEffortRequestModel = clientRequestModel
	if err := h.applyOpenAIImageTaskReasoningEffortPolicyForRequest(c, apiKey, task); err != nil {
		respondOpenAIImageTaskPreparationError(c, err, h.errorResponse)
		return
	}

	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}

	subscription, _ := middleware2.GetSubscriptionFromContext(c)

	routingStart := time.Now()

	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("openai.images.billing_eligibility_check_failed", zap.Error(err))
		if tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &apiKey, &subscription, err, streamStarted, preuploadBinding != nil, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			if !service.GroupAllowsImageGeneration(nextKey.Group) {
				return service.ErrGroupImageNotSupported
			}
			if err := h.applyOpenAIImageTaskReasoningEffortPolicyForRequest(c, nextKey, task); err != nil {
				return err
			}
			return h.billingCacheService.CheckBillingEligibility(c.Request.Context(), nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(c.Request.Context(), nextKey))
		}) {
			channelMapping, _ = h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, routingModel)
			task.SetOpenAIImagePreuploadGroupID(apiKey.GroupID)
			if err := task.SetOpenAIImageUpscalePolicyHeaders(apiKey.GroupID, c.Request.Header); err != nil {
				h.errorResponse(c, http.StatusUnprocessableEntity, "invalid_request_error", err.Error())
				return
			}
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

	// 余额模式在途预留（与计费同口径估算；计费任务扣减余额缓存后才释放）。
	inflightDone, inflightErr := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, service.InflightEstimateRequest{Model: routingModel, BodyBytes: len(body), Kind: service.InflightEstimateImage, Units: parsed.N})
	if inflightErr != nil {
		status, code, message, retryAfter := billingErrorDetails(c.Request, inflightErr)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	defer inflightDone()

	sessionHash := h.gatewayService.GenerateExplicitSessionHash(c, body)
	requestCtx := service.PrepareOpenAIImageSizeRouting(bindOpenAIImagesAttemptContext(c), task)
	c.Request = c.Request.WithContext(requestCtx)

	maxAccountSwitches := h.maxAccountSwitches
	switchCount := 0
	profitVetoCount := 0
	failedAccountIDs := make(map[int64]struct{})
	sameAccountRetryCount := make(map[int64]int)
	var lastFailoverErr *service.UpstreamFailoverError
	stopJSONKeepalive := func() {}
	jsonKeepaliveStarted := false
	defer func() { stopJSONKeepalive() }()
	var oauth429FailoverState service.OpenAIOAuth429FailoverState
	var lastAccountSlotWaitErr error
	var lastRoutePlanErr error
	var pendingImageCooldown pendingOpenAIImageCooldownState
	defer pendingImageCooldown.discard()
	advanceImagesBillingGroup := func(groupErr error) bool {
		recordCurrentBillingGroupAccountFailure(c, groupErr, streamStarted, preuploadBinding != nil)
		if !tryAdvanceAPIKeyToNextBillingGroupValidated(c, &apiKey, &subscription, groupErr, streamStarted, preuploadBinding != nil, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			if !service.GroupAllowsImageGeneration(nextKey.Group) {
				return service.ErrGroupImageNotSupported
			}
			if err := h.applyOpenAIImageTaskReasoningEffortPolicyForRequest(c, nextKey, task); err != nil {
				return err
			}
			return h.billingCacheService.CheckBillingEligibility(c.Request.Context(), nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(c.Request.Context(), nextKey))
		}) {
			return false
		}
		channelMapping, _ = h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, routingModel)
		task.SetOpenAIImagePreuploadGroupID(apiKey.GroupID)
		if err := task.SetOpenAIImageUpscalePolicyHeaders(apiKey.GroupID, c.Request.Header); err != nil {
			h.errorResponse(c, http.StatusUnprocessableEntity, "invalid_request_error", err.Error())
			return false
		}
		requestCtx = service.PrepareOpenAIImageSizeRouting(bindOpenAIImagesAttemptContext(c), task)
		c.Request = c.Request.WithContext(requestCtx)
		failedAccountIDs = make(map[int64]struct{})
		sameAccountRetryCount = make(map[int64]int)
		switchCount = 0
		profitVetoCount = 0
		lastFailoverErr = nil
		lastAccountSlotWaitErr = nil
		lastRoutePlanErr = nil
		oauth429FailoverState = service.OpenAIOAuth429FailoverState{}
		return true
	}

	for {
		reqLog.Debug("openai.images.account_selecting", zap.Int("excluded_account_count", len(failedAccountIDs)))
		requirements := service.NewOpenAIImageSchedulingRequirements(task, channelMapping.MappedModel, preuploadBinding != nil, nil)
		selection, scheduleDecision, plan, err := h.gatewayService.SelectAccountWithSchedulerForImageTask(requestCtx, apiKey.GroupID, sessionHash, routingModel, failedAccountIDs, requirements)
		if err != nil {
			if failoverClientGone(c) {
				pendingImageCooldown.discard()
				return
			}
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(requestCtx)
			if h.handleOpenAIAccountSelectFailureAbort(c, reqLog, "openai.images.account_select_failed", apiKey.GroupID, apiKey.Group, parsed.Model, scheduleDecision, err, len(failedAccountIDs), streamStarted) {
				return
			}
			if advanceImagesBillingGroup(billingGroupSelectionFailoverCause(err, lastFailoverErr)) {
				continue
			}
			if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			if h.handleOpenAIImageLocalError(c, err, streamStarted) {
				return
			}
			if len(failedAccountIDs) == 0 {
				if tier, unsupported := h.gatewayService.OpenAIImageSizeTierUnsupported(c.Request.Context(), apiKey.GroupID, routingModel, service.OpenAIImageTaskRequestSize(task), "", parsed.RequiredCapabilityForModel(channelMapping.MappedModel)); unsupported {
					service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
					h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", service.OpenAIImageSizeTierUnsupportedMessage(service.OpenAIImageTaskRequestSize(task), tier), streamStarted)
					return
				}
			}
			if len(failedAccountIDs) == 0 || !isBillingGroupAccountExhaustion(err) {
				cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, clientRequestModel, routingModel, service.PlatformOpenAI)
				if !cls.ModelNotFound {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				}
				clientMessage := cls.Message
				if !cls.ModelNotFound {
					clientMessage = h.imageSelectionClientMessage(c, clientRequestModel, scheduleDecision, err)
				}
				h.handleStreamingAwareError(c, cls.Status, cls.ErrType, clientMessage, streamStarted)
				return
			}
			if lastFailoverErr != nil {
				h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
			} else if lastAccountSlotWaitErr != nil {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamStarted)
			} else if lastRoutePlanErr != nil {
				clientMessage := h.imageSelectionClientMessage(c, clientRequestModel, scheduleDecision, lastRoutePlanErr)
				h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", clientMessage, streamStarted)
			} else {
				h.handleFailoverExhaustedSimple(c, 502, streamStarted)
			}
			return
		}
		if selection == nil || selection.Account == nil {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(requestCtx)
			if advanceImagesBillingGroup(billingGroupSelectionFailoverCause(service.ErrNoAvailableAccounts, lastFailoverErr)) {
				continue
			}
			if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			if len(failedAccountIDs) > 0 && lastAccountSlotWaitErr != nil {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamStarted)
				return
			}
			cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, clientRequestModel, routingModel, service.PlatformOpenAI)
			if !cls.ModelNotFound {
				markOpsRoutingCapacityLimited(c)
			}
			clientMessage := cls.Message
			if !cls.ModelNotFound {
				clientMessage = h.imageSelectionClientMessage(c, clientRequestModel, scheduleDecision, service.ErrNoAvailableAccounts)
			}
			h.handleStreamingAwareError(c, cls.Status, cls.ErrType, clientMessage, streamStarted)
			return
		}

		reqLog.Debug("openai.images.account_schedule_decision",
			zap.String("layer", scheduleDecision.Layer),
			zap.Bool("sticky_session_hit", scheduleDecision.StickySessionHit),
			zap.Int("candidate_count", scheduleDecision.CandidateCount),
			zap.Int("top_k", scheduleDecision.TopK),
			zap.Int64("latency_ms", scheduleDecision.LatencyMs),
			zap.Float64("load_skew", scheduleDecision.LoadSkew),
		)

		account := selection.Account
		if rejectSelectedAccountIfModerated(c, account.ID, selectionReleaseFunc(selection), h.openAISecurityAuditError) {
			return
		}
		sessionHash = ensureOpenAIPoolModeSessionHash(sessionHash, account)
		reqLog.Debug("openai.images.account_selected", zap.Int64("account_id", account.ID), zap.String("account_name", account.Name))
		setOpsSelectedAccount(c, account.ID, account.Platform)
		service.StartExcelDashboardImageAccount(c.Request.Context(), account)

		lastRoutePlanErr = nil
		reqLog.Debug("openai.images.route_planned",
			zap.String("selector", string(plan.SelectorKind)),
			zap.String("upstream", string(plan.Upstream)),
			zap.String("downstream", string(plan.Downstream)),
		)

		admissionSessionHash := sessionHash
		if task.OpenAIImagePreuploadBinding() != nil {
			// Preupload ownership is independent of ordinary session admission.
			admissionSessionHash = ""
		}
		accountReleaseFunc, acquireStatus, acquireErr := h.acquireResponsesAccountSlotWithDecisionOptions(c, apiKey.GroupID, admissionSessionHash, selection, scheduleDecision, parsed.Stream, &streamStarted, reqLog, openAIAccountSlotAcquireOptions{
			validateAccountAdmission: true,
			imageAdmissionTask:       task,
			imageAdmissionPlan:       &plan,
		})
		if acquireStatus != openAIAccountSlotAcquireSucceeded {
			service.RecordOpenAIImageSchedulingAttempt(requestCtx, account, plan, "wait_failed")
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(requestCtx)
		} else {
			service.RecordOpenAIImageSchedulingAttempt(requestCtx, account, plan, "acquired")
		}
		switch acquireStatus {
		case openAIAccountSlotAcquireSucceeded:
			account = selection.Account
			lastAccountSlotWaitErr = nil
		case openAIAccountSlotAcquireRetrySelection:
			if errors.Is(acquireErr, errOpenAIAccountSlotProfitVetoed) {
				// Images 通常不装利润门；若上层上下文携带门，仍按终检否决语义排除重选。
				if !recordOpenAIProfitVeto(failedAccountIDs, account.ID, &profitVetoCount) {
					h.handleOpenAIProfitVetoExhausted(c, streamStarted, reqLog, profitVetoCount)
					return
				}
				continue
			}
			lastAccountSlotWaitErr = acquireErr
			h.gatewayService.RecordOpenAIAccountSwitch()
			failedAccountIDs[account.ID] = struct{}{}
			if switchCount >= maxAccountSwitches {
				if advanceImagesBillingGroup(acquireErr) {
					continue
				}
				if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
					return
				}
				h.handleConcurrencyError(c, acquireErr, "account", streamStarted)
				return
			}
			switchCount++
			reqLog.Warn("openai.images.account_slot_wait_timeout_switching",
				zap.Int64("account_id", account.ID),
				zap.Int("switch_count", switchCount),
				zap.Int("max_switches", maxAccountSwitches),
			)
			continue
		default:
			return
		}

		service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())
		if !parsed.Stream && !jsonKeepaliveStarted {
			stopJSONKeepalive = service.StartOpenAIImagesJSONKeepalive(c, h.openAIImagesJSONKeepaliveInterval())
			jsonKeepaliveStarted = true
		}
		forwardStart := time.Now()
		writerSizeBeforeForward := service.OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c)
		result, err := func() (*service.OpenAIForwardResult, error) {
			defer func() {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
			}()
			return h.gatewayService.ForwardOpenAIImageByRoute(requestCtx, c, account, task, plan, channelMapping.MappedModel)
		}()
		if err != nil {
			service.RecordOpenAIImageSchedulingAttempt(requestCtx, account, plan, "upstream_failed")
		} else {
			service.RecordOpenAIImageSchedulingAttempt(requestCtx, account, plan, "completed")
		}
		if parsed.Stream && c.Writer.Written() {
			streamStarted = true
		}
		forwardDurationMs := time.Since(forwardStart).Milliseconds()
		upstreamLatencyMs, _ := getContextInt64(c, service.OpsUpstreamLatencyMsKey)
		responseLatencyMs := forwardDurationMs
		if upstreamLatencyMs > 0 && forwardDurationMs > upstreamLatencyMs {
			responseLatencyMs = forwardDurationMs - upstreamLatencyMs
		}
		service.SetOpsLatencyMs(c, service.OpsResponseLatencyMsKey, responseLatencyMs)
		if result != nil && result.FirstTokenMs != nil {
			service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, int64(*result.FirstTokenMs))
		}
		if service.IsModelRouterBlocked(err) {
			stopJSONKeepalive()
			writeModelRouterBlockedError(c, err)
			return
		}
		if err != nil && ((result != nil && (result.ClientDisconnect || result.ClientDisconnected)) || failoverClientGone(c)) {
			pendingImageCooldown.discardAttempt(err)
			if hasBillableCodexImagesResult(result) {
				h.recordOpenAIImagesRouteSuccess(c, apiKey, subject, subscription, body, parsed, channelMapping, account, result)
			}
			return
		}
		if h.handleOpenAIImageLocalError(c, err, streamStarted) {
			pendingImageCooldown.discardAttempt(err)
			return
		}
		var failoverErr *service.UpstreamFailoverError
		_ = errors.As(err, &failoverErr)
		irreversibleAttempt := err != nil && (result != nil ||
			(failoverErr != nil && !openAIForwardMayFailover(c, writerSizeBeforeForward, failoverErr)) ||
			(failoverErr == nil && openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)))
		if irreversibleAttempt {
			failoverErr = pendingImageCooldown.observeIrreversibleAttempt(requestCtx, account.ID, err)
		} else {
			failoverErr = pendingImageCooldown.observe(requestCtx, account.ID, err)
		}
		if err != nil {
			if result != nil {
				pendingImageCooldown.finalize(requestCtx)
			}
			if result == nil || result.ImageCount <= 0 {
				var imageUpstreamErr *service.OpenAIImagesUpstreamError
				if errors.As(err, &imageUpstreamErr) && !service.IsOpenAIImagesRetryableUpstreamError(imageUpstreamErr) {
					h.recordOpenAIImagesSafetyRefusal(c, apiKey, account, clientRequestModel, parsed.Prompt, imageUpstreamErr)
				}
			}
			if result != nil && result.ImageCount > 0 {
				if result.UpstreamError && !result.BillableFailure {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(requestModel), false, nil)
				} else {
					// 已返回的部分图片不可安全重放，继续按实际图片结果记录 usage。
					h.recordOpenAIImagesRouteSuccess(c, apiKey, subject, subscription, body, parsed, channelMapping, account, result)
				}
				wroteFallback := h.ensureForwardErrorResponse(c, streamStarted)
				fields := []zap.Field{
					zap.Int64("account_id", account.ID),
					zap.Int("image_count", result.ImageCount),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Error(err),
				}
				if shouldLogOpenAIForwardFailureAsWarn(c, wroteFallback) {
					reqLog.Warn("openai.images.forward_partial_error_with_image_result", fields...)
					return
				}
				reqLog.Error("openai.images.forward_partial_error_with_image_result", fields...)
				return
			} else if result == nil {
				if failoverErr != nil {
					if failoverClientGone(c) {
						reqLog.Info("openai.images.failover_aborted_client_disconnected",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						return
					}
					if failoverErr.ShouldReportAccountScheduleFailure() {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, requestModel, false, result), false, nil, err)
					}
					if !openAIForwardMayFailover(c, writerSizeBeforeForward, failoverErr) {
						pendingImageCooldown.finalize(requestCtx)
						reqLog.Warn("openai.images.upstream_failover_skipped_after_flush",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						h.handleFailoverExhausted(c, failoverErr, true)
						return
					}
					if service.ShouldRetryProxyPoolSwitchFailover(account, failoverErr.StatusCode) {
						h.gatewayService.ReportProxyPoolUpstreamStatus(c.Request.Context(), account, failoverErr.StatusCode)
					}
					if failoverErr.ShouldReportAccountScheduleFailure() {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(requestModel), false, nil)
					}
					if !failoverErr.ShouldRetryNextAccount() {
						pendingImageCooldown.finalize(requestCtx)
						h.handleFailoverExhausted(c, failoverErr, false)
						return
					}
					if failoverErr.RetryableOnSameAccount {
						retryLimit := effectiveSameAccountRetryLimit(failoverErr, account)
						if sameAccountRetryAllowed(failoverErr, sameAccountRetryCount[account.ID], retryLimit) {
							sameAccountRetryCount[account.ID]++
							retryDelay := sameAccountRetryDelayFor(failoverErr, sameAccountRetryCount[account.ID])
							reqLog.Warn("openai.images.pool_mode_same_account_retry",
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
								zap.Int("retry_limit", retryLimit),
								zap.Int("retry_count", sameAccountRetryCount[account.ID]),
								zap.Duration("retry_delay", retryDelay),
							)
							select {
							case <-requestCtx.Done():
								pendingImageCooldown.discard()
								return
							case <-time.After(retryDelay):
							}
							continue
						}
					}
					if preuploadBinding != nil {
						pendingImageCooldown.finalize(requestCtx)
						reqLog.Warn("openai.images.bound_preupload_failover_blocked",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						h.handleFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					pendingImageCooldown.finalize(requestCtx)
					h.gatewayService.RecordOpenAIAccountSwitch()
					failedAccountIDs[account.ID] = struct{}{}
					lastFailoverErr = failoverErr
					if switchCount >= maxAccountSwitches {
						if advanceImagesBillingGroup(failoverErr) {
							continue
						}
						if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
							return
						}
						h.handleFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					switchCount++
					if h.gatewayService.ShouldStopOpenAIOAuth429Failover(account, failoverErr.StatusCode, switchCount, &oauth429FailoverState) {
						if advanceImagesBillingGroup(failoverErr) {
							continue
						}
						if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
							return
						}
						h.handleFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					reqLog.Warn("openai.images.upstream_failover_switching",
						zap.Int64("account_id", account.ID),
						zap.Int("upstream_status", failoverErr.StatusCode),
						zap.Int("switch_count", switchCount),
						zap.Int("max_switches", maxAccountSwitches),
					)
					continue
				}
				var imageUpstreamErr *service.OpenAIImagesUpstreamError
				if errors.As(err, &imageUpstreamErr) {
					retryableServerError := service.IsOpenAIImagesRetryableUpstreamError(imageUpstreamErr)
					if !service.IsExcelReferenceImageDownloadError(err) {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, requestModel, false, result), !retryableServerError, nil, err)
					}
					upstreamErrorAlreadyCommunicated := openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)
					wroteErrorResponse := false
					if !upstreamErrorAlreadyCommunicated {
						wroteErrorResponse = h.handleOpenAIImageClientFacingError(c, err, streamStarted)
					}
					logEvent := "openai.images.upstream_user_error"
					if retryableServerError {
						logEvent = "openai.images.upstream_server_error_after_flush"
					}
					reqLog.Warn(logEvent,
						zap.Int64("account_id", account.ID),
						zap.Int("status_code", imageUpstreamErr.StatusCode),
						zap.String("error_type", imageUpstreamErr.ErrorType),
						zap.String("error_code", imageUpstreamErr.Code),
						zap.Bool("error_response_written", wroteErrorResponse),
						zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
						zap.Error(err),
					)
					return
				}
				h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, requestModel, false, result), false, nil, err)
				upstreamErrorAlreadyCommunicated := openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)
				wroteFallback := false
				if upstreamMsg, upstreamStatus, ok := service.ExtractOpenAIImageUpstreamClientErrorDetail(err); ok {
					service.SetOpsUpstreamError(c, upstreamStatus, upstreamMsg, err.Error())
					if !upstreamErrorAlreadyCommunicated {
						h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", upstreamMsg, streamStarted)
						wroteFallback = true
					}
				} else if !upstreamErrorAlreadyCommunicated {
					wroteFallback = h.ensureForwardErrorResponse(c, streamStarted)
				}

				fields := []zap.Field{
					zap.Int64("account_id", account.ID),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
					zap.Error(err),
				}
				if shouldLogOpenAIForwardFailureAsWarn(c, wroteFallback) {
					reqLog.Warn("openai.images.forward_failed", fields...)
					return
				}
				reqLog.Error("openai.images.forward_failed", fields...)
				return
			} else {
				// Preserve explicit billable usage even when generation ends before
				// the first completed image; ordinary upstream errors remain unbilled.
				if result.UpstreamError && !result.BillableFailure {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(requestModel), false, nil)
				} else {
					h.recordOpenAIImagesRouteSuccess(c, apiKey, subject, subscription, body, parsed, channelMapping, account, result)
				}
				wroteFallback := func() bool {
					defer bindExcelImageSafetyViolation(c, err)()
					return h.ensureForwardErrorResponse(c, streamStarted)
				}()
				fields := []zap.Field{
					zap.Int64("account_id", account.ID),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Bool("upstream_error", result.UpstreamError),
					zap.Error(err),
				}
				if shouldLogOpenAIForwardFailureAsWarn(c, wroteFallback) {
					reqLog.Warn("openai.images.forward_failed", fields...)
					return
				}
				reqLog.Error("openai.images.forward_failed", fields...)
				return
			}
		}

		if (result != nil && (result.ClientDisconnect || result.ClientDisconnected)) || failoverClientGone(c) {
			pendingImageCooldown.discard()
			if hasBillableCodexImagesResult(result) {
				h.recordOpenAIImagesRouteSuccess(c, apiKey, subject, subscription, body, parsed, channelMapping, account, result)
			}
			return
		}
		pendingImageCooldown.finalize(requestCtx)
		if result != nil && result.UpstreamError {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(requestModel), false, nil)
			reqLog.Warn("openai.images.upstream_error_no_billing",
				zap.Int64("account_id", account.ID),
			)
			return
		}
		if result != nil {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, requestModel, false, result), true, result.FirstTokenMs)
		} else {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, requestModel, false, result), true, nil)
		}

		h.recordOpenAIImagesRouteSuccess(c, apiKey, subject, subscription, body, parsed, channelMapping, account, result)

		reqLog.Debug("openai.images.request_completed",
			zap.Int64("account_id", account.ID),
			zap.Int("switch_count", switchCount),
		)
		return
	}
}

func (h *OpenAIGatewayHandler) openAIImagesJSONKeepaliveInterval() time.Duration {
	if h.cfg == nil || h.cfg.Gateway.ImageNonstreamKeepaliveInterval <= 0 {
		return 0
	}
	return time.Duration(h.cfg.Gateway.ImageNonstreamKeepaliveInterval) * time.Second
}

func hasBillableCodexImagesResult(result *service.OpenAIForwardResult) bool {
	return result != nil && (strings.HasPrefix(result.UpstreamEndpoint, "/backend-api/codex/images/") || service.IsExcelImagesEndpoint(result.UpstreamEndpoint) || service.IsOpenAIWebBackendImageEndpoint(result.UpstreamEndpoint)) &&
		(!service.IsExcelImagesEndpoint(result.UpstreamEndpoint) || !result.UpstreamError || result.BillableFailure) &&
		(result.ImageCount > 0 || result.Usage.InputTokens > 0 || result.Usage.OutputTokens > 0 || service.HasOpenAIWebBackendMeasuredUsage(result) || (service.IsExcelImagesEndpoint(result.UpstreamEndpoint) && result.BillableFailure && result.ResponsesFinalUsageCaptured))
}

func (h *OpenAIGatewayHandler) recordOpenAIImagesRouteSuccess(
	c *gin.Context,
	apiKey *service.APIKey,
	subject middleware2.AuthSubject,
	subscription *service.UserSubscription,
	body []byte,
	parsed *service.OpenAIImagesRequest,
	channelMapping service.ChannelMappingResult,
	account *service.Account,
	result *service.OpenAIForwardResult,
) {
	if h == nil || h.gatewayService == nil || account == nil {
		return
	}
	requestedModel := ""
	if parsed != nil {
		requestedModel = parsed.Model
	}
	if result != nil {
		attachOpenAIImageRouteTimingBreakdownFromContext(c, result)
		h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, requestedModel, result), result.SucceededForScheduling(), result.FirstTokenMs)
	} else {
		h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, requestedModel, nil), false, nil)
		return
	}
	if failoverClientGone(c) && !hasBillableCodexImagesResult(result) {
		return
	}
	if service.IsOpenAIWebBackendImageEndpoint(result.UpstreamEndpoint) && result.ImageCount == 0 && !service.HasOpenAIWebBackendMeasuredUsage(result) {
		return
	}
	userAgent := c.GetHeader("User-Agent")

	clientIP := ip.GetClientIP(c)
	requestPayloadHash := openAIImagesRequestPayloadHash(body, parsed)
	inboundEndpoint := GetInboundEndpoint(c)
	usageUpstreamEndpoint := resolveOpenAIImagesUsageUpstreamEndpoint(c, account.Platform, result)
	quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)
	sessionID := service.ExtractClientSessionID(c)
	channelUsageFields := clientRequestedUsageFields(c, channelMapping, requestedModel, result.UpstreamModel)
	recordTask := func(ctx context.Context) {
		if err := h.gatewayService.RecordUsage(ctx, &service.OpenAIRecordUsageInput{
			Result:             result,
			APIKey:             apiKey,
			User:               apiKey.User,
			Account:            account,
			Subscription:       subscription,
			InboundEndpoint:    inboundEndpoint,
			UpstreamEndpoint:   usageUpstreamEndpoint,
			UserAgent:          userAgent,
			IPAddress:          clientIP,
			RequestPayloadHash: requestPayloadHash,
			APIKeyService:      h.apiKeyService,
			QuotaPlatform:      quotaPlatform,
			SessionID:          sessionID,
			ChannelUsageFields: channelUsageFields,
		}); err != nil {
			logger.L().With(
				zap.String("component", "handler.openai_gateway.images"),
				zap.Int64("user_id", subject.UserID),
				zap.Int64("api_key_id", apiKey.ID),
				zap.Any("group_id", apiKey.GroupID),
				zap.String("model", requestedModel),
				zap.Int64("account_id", account.ID),
			).Error("openai.images.record_usage_failed", zap.Error(err))
		}
	}
	h.submitOpenAIUsageRecordTask(c.Request.Context(), result, recordTask)
}

func openAIImagesRequestPayloadHash(body []byte, parsed *service.OpenAIImagesRequest) string {
	if len(body) > 0 {
		return service.HashUsageRequestPayload(body)
	}
	if parsed != nil && parsed.Multipart {
		return service.HashUsageRequestPayload([]byte(parsed.StickySessionSeed()))
	}
	return service.HashUsageRequestPayload(body)
}

func (h *OpenAIGatewayHandler) imageSelectionClientMessage(c *gin.Context, model string, decision service.OpenAIAccountScheduleDecision, err error) string {
	message := resolveOpenAIImagesNoAvailableAccountMessage(decision, err)
	if h.gatewayService.HideGroupNameInErrors(c.Request.Context()) || h.settingService.OpenAIHideGroupNameInErrors(c.Request.Context()) {
		message, _, _ = buildNoAvailableAccountsStructuredError(nil, nil, model, decision, err, 0, true)
	}
	return message
}

func resolveOpenAIImagesNoAvailableAccountMessage(decision service.OpenAIAccountScheduleDecision, err error) string {
	if msg := service.ChannelModelRestrictionClientMessage(err); strings.TrimSpace(msg) != "" {
		return msg
	}
	if strings.TrimSpace(decision.FailureReason) == "channel_model_restricted" {
		if detail := strings.TrimSpace(decision.FailureDetail); detail != "" {
			return detail
		}
	}
	return "No available compatible accounts"
}

func resolveOpenAIImagesUsageUpstreamEndpoint(c *gin.Context, platform string, result *service.OpenAIForwardResult) string {
	if result != nil {
		if endpoint := strings.TrimSpace(result.UpstreamEndpoint); endpoint != "" {
			return endpoint
		}
	}
	return GetUpstreamEndpoint(c, platform)
}

func isMultipartImagesContentType(contentType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "multipart/form-data")
}
