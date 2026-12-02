package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

func (h *OpenAIGatewayHandler) prepareChatCompletionsImageTask(c *gin.Context, apiKey *service.APIKey, body []byte, reqModel string, requestedModels ...string) (*service.OpenAIImageTask, error) {
	publicModel := clientRequestedModel(c, reqModel)
	if len(requestedModels) > 0 {
		publicModel = requestedModels[0]
	}
	if err := h.resolveOpenAIImagePolicyCompositeTarget(c, apiKey, publicModel, reqModel, service.CompositeRouteEndpointChatCompletions); err != nil {
		return nil, err
	}
	if openAICompatibleRequestPlatform(c.Request.Context(), apiKey) != service.PlatformOpenAI || (!service.IsOpenAIImageGenerationModel(reqModel) && !service.IsOpenAIWebBackendSVGRequest(body)) {
		return nil, nil
	}
	task, err := service.ParseOpenAIChatCompletionsImageTask(body)
	if err != nil {
		return nil, err
	}
	task.ReasoningEffortRequestModel = publicModel
	if err := h.applyOpenAIImageTaskReasoningEffortPolicyForRequest(c, apiKey, task); err != nil {
		return nil, err
	}
	return task, nil
}

func (h *OpenAIGatewayHandler) maybeHandleChatCompletionsImageRoute(
	c *gin.Context,
	apiKey *service.APIKey,
	subject middleware2.AuthSubject,
	subscription *service.UserSubscription,
	body []byte,
	reqModel string,
	reqStream bool,
	channelMapping service.ChannelMappingResult,
	routingStart time.Time,
	streamStarted *bool,
	reqLog *zap.Logger,
	preparedTasks ...*service.OpenAIImageTask,
) bool {
	if h == nil ||
		h.gatewayService == nil ||
		openAICompatibleRequestPlatform(c.Request.Context(), apiKey) != service.PlatformOpenAI ||
		(!service.IsOpenAIImageGenerationModel(reqModel) && !service.IsOpenAIWebBackendSVGRequest(body)) {
		return false
	}
	if apiKey != nil && !service.GroupAllowsImageGeneration(apiKey.Group) {
		h.errorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
		return true
	}
	if reqLog == nil {
		reqLog = zap.NewNop()
	}
	var task *service.OpenAIImageTask
	if len(preparedTasks) > 0 {
		task = preparedTasks[0]
	}
	if task == nil {
		var err error
		task, err = h.prepareChatCompletionsImageTask(c, apiKey, body, reqModel)
		if err != nil {
			respondOpenAIImageTaskPreparationError(c, err, h.errorResponse)
			return true
		}
	}
	reqLog.Info("openai.chat_completions.image_route_enabled", zap.String("model", reqModel))
	h.forwardChatCompletionsImageRoute(c, apiKey, subject, subscription, body, reqModel, reqStream, channelMapping, routingStart, streamStarted, reqLog, task)
	return true
}

func (h *OpenAIGatewayHandler) forwardChatCompletionsImageRoute(
	c *gin.Context,
	apiKey *service.APIKey,
	subject middleware2.AuthSubject,
	subscription *service.UserSubscription,
	body []byte,
	reqModel string,
	reqStream bool,
	channelMapping service.ChannelMappingResult,
	routingStart time.Time,
	streamStarted *bool,
	reqLog *zap.Logger,
	task *service.OpenAIImageTask,
) {
	if reqLog == nil {
		reqLog = zap.NewNop()
	}

	sessionHash := h.gatewayService.GenerateSessionHash(c, body)
	requestCtx := service.WithOpenAIImageRequestRetryState(service.WithOpenAIImageGenerationIntent(c.Request.Context()))
	requestCtx = service.WithOpenAIImageHTTPSizeAdmission(service.PrepareOpenAIImageSizeRouting(requestCtx, task))
	requestCtx = service.WithOpenAIImageSchedulingDiagnostics(requestCtx, task)
	c.Request = c.Request.WithContext(requestCtx)
	promptCacheKey := h.gatewayService.ExtractSessionID(c, body)
	maxAccountSwitches := h.maxAccountSwitches
	switchCount := 0
	failedAccountIDs := make(map[int64]struct{})
	sameAccountRetryCount := make(map[int64]int)
	var lastFailoverErr *service.UpstreamFailoverError
	var lastAccountSlotWaitErr error
	var lastRoutePlanErr error
	fireFlyConstraint := service.ComputeFireFlyImageConstraintsForTask(task)
	var pendingImageCooldown pendingOpenAIImageCooldownState
	defer pendingImageCooldown.discard()
	c.Set("billing_group_mapped_task", true)
	advanceChatCompletionsImageBillingGroup := func(groupErr error) bool {
		started := streamStartedValue(streamStarted)
		recordCurrentBillingGroupAccountFailure(c, groupErr, started, false)
		if !tryAdvanceAPIKeyToNextBillingGroupValidated(c, &apiKey, &subscription, groupErr, started, false, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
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
		channelMapping, _ = h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
		fireFlyConstraint = service.ComputeFireFlyImageConstraintsForTask(task)
		requestCtx = service.PrepareOpenAIImageSizeRouting(service.WithOpenAIImageRequestRetryState(c.Request.Context()), task)
		c.Request = c.Request.WithContext(requestCtx)
		failedAccountIDs = make(map[int64]struct{})
		sameAccountRetryCount = make(map[int64]int)
		switchCount = 0
		lastFailoverErr = nil
		lastAccountSlotWaitErr = nil
		lastRoutePlanErr = nil
		return true
	}

	for {
		reqLog.Debug("openai.chat_completions.image_route.account_selecting", zap.Int("excluded_account_count", len(failedAccountIDs)))
		if err := task.SetOpenAIImageUpscalePolicyHeaders(apiKey.GroupID, c.Request.Header); err != nil {
			h.handleStreamingAwareError(c, http.StatusUnprocessableEntity, "invalid_request_error", err.Error(), streamStartedValue(streamStarted))
			return
		}
		var selection *service.AccountSelectionResult
		var scheduleDecision service.OpenAIAccountScheduleDecision
		var err error
		if service.IsOpenAIWebBackendSVGTask(task) || strings.EqualFold(strings.TrimSpace(task.OutputFormat), "gif") || strings.EqualFold(strings.TrimSpace(task.OutputFormat), "svg") {
			requirements := service.NewOpenAIImageSchedulingRequirements(task, channelMapping.MappedModel, false, nil)
			selection, scheduleDecision, _, err = h.gatewayService.SelectAccountWithSchedulerForImageTask(c.Request.Context(), apiKey.GroupID, sessionHash, reqModel, failedAccountIDs, requirements)
		} else if fireFlyConstraint.Avoid {
			selection, scheduleDecision, err = h.gatewayService.SelectAccountWithSchedulerForFireFlyConstrainedImages(
				c.Request.Context(),
				apiKey.GroupID,
				sessionHash,
				reqModel,
				failedAccountIDs,
			)
		} else {
			selection, scheduleDecision, err = h.gatewayService.SelectAccountWithSchedulerForFireFlyPreferredImages(
				c.Request.Context(),
				apiKey.GroupID,
				sessionHash,
				reqModel,
				failedAccountIDs,
				service.OpenAIImagesCapabilityBasic,
			)
		}
		if err != nil {
			if failoverClientGone(c) {
				pendingImageCooldown.discard()
				return
			}
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
			if h.handleOpenAIAccountSelectFailureAbort(c, reqLog, "openai.chat_completions.image_route.account_select_failed", apiKey.GroupID, apiKey.Group, reqModel, scheduleDecision, err, len(failedAccountIDs), streamStartedValue(streamStarted)) {
				return
			}
			if advanceChatCompletionsImageBillingGroup(billingGroupSelectionFailoverCause(err, lastFailoverErr)) {
				continue
			}
			if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStartedValue(streamStarted)) {
				return
			}
			if h.handleOpenAIImageLocalError(c, err, streamStartedValue(streamStarted)) {
				return
			}
			if len(failedAccountIDs) == 0 || !isBillingGroupAccountExhaustion(err) {
				h.handleOpenAINoAvailableAccounts(c, http.StatusServiceUnavailable, apiKey.GroupID, apiKey.Group, reqModel, scheduleDecision, err, len(failedAccountIDs), streamStartedValue(streamStarted))
				return
			}
			if lastFailoverErr != nil {
				h.handleFailoverExhausted(c, lastFailoverErr, streamStartedValue(streamStarted))
			} else if lastAccountSlotWaitErr != nil {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamStartedValue(streamStarted))
			} else if lastRoutePlanErr != nil {
				clientMessage := h.imageSelectionClientMessage(c, reqModel, scheduleDecision, lastRoutePlanErr)
				h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", clientMessage, streamStartedValue(streamStarted))
			} else {
				h.handleFailoverExhaustedSimple(c, 502, streamStartedValue(streamStarted))
			}
			return
		}
		if selection == nil || selection.Account == nil {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
			logOpenAIAccountSelectFailure(c, reqLog, "openai.chat_completions.image_route.account_select_failed", scheduleDecision, service.ErrNoAvailableAccounts, len(failedAccountIDs))
			if advanceChatCompletionsImageBillingGroup(billingGroupSelectionFailoverCause(service.ErrNoAvailableAccounts, lastFailoverErr)) {
				continue
			}
			if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStartedValue(streamStarted)) {
				return
			}
			if len(failedAccountIDs) > 0 && lastAccountSlotWaitErr != nil {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamStartedValue(streamStarted))
				return
			}
			h.handleOpenAINoAvailableAccounts(c, http.StatusServiceUnavailable, apiKey.GroupID, apiKey.Group, reqModel, scheduleDecision, service.ErrNoAvailableAccounts, len(failedAccountIDs), streamStartedValue(streamStarted))
			return
		}

		account := selection.Account
		sessionHash = ensureOpenAIPoolModeSessionHash(sessionHash, account)
		setOpsSelectedAccount(c, account.ID, account.Platform)
		reqLog.Debug("openai.chat_completions.image_route.account_selected", zap.Int64("account_id", account.ID), zap.String("account_name", account.Name))

		plan := service.OpenAIImageRoutePlan{
			Downstream: service.OpenAIImageProtocolChatCompletions,
			Upstream:   service.OpenAIImageProtocolChatCompletions,
		}
		if !service.IsOpenAIAPIKeyChatCompletionsOnlyUpstream(account) {
			planned, planErr := service.PlanOpenAIImageRoute(service.OpenAIImageRoutePlanInput{Task: task, Account: account, FireFlyConstraint: &fireFlyConstraint})
			if planErr != nil {
				pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
				releaseAcquiredAccountSelection(selection)
				h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(reqModel), false, nil)
				h.gatewayService.RecordOpenAIAccountSwitch()
				failedAccountIDs[account.ID] = struct{}{}
				lastRoutePlanErr = planErr
				if switchCount >= maxAccountSwitches {
					if advanceChatCompletionsImageBillingGroup(planErr) {
						continue
					}
					if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStartedValue(streamStarted)) {
						return
					}
					clientMessage := resolveOpenAIChatCompletionsImageNoAvailableAccountMessage(scheduleDecision, planErr)
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", clientMessage, streamStartedValue(streamStarted))
					return
				}
				switchCount++
				reqLog.Warn("openai.chat_completions.image_route.plan_rejected_account",
					zap.Int64("account_id", account.ID),
					zap.Error(planErr),
					zap.Int("switch_count", switchCount),
					zap.Int("max_switches", maxAccountSwitches),
				)
				continue
			}
			plan = planned
		}
		plan.ImageRequestModel = openAIChannelForwardModel(channelMapping, task.Model)
		plan.ImageMappedModel = account.GetMappedModel(plan.ImageRequestModel)
		if service.IsOpenAIAPIKeyChatCompletionsOnlyUpstream(account) {
			toolBody := openAIModelMappedBody(task.Body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
			plan = h.gatewayService.ResolveOpenAIImageHTTPToolRoutePlan(c.Request.Context(), account, service.OpenAIImageProtocolChatCompletions, toolBody, resolveOpenAIForwardDefaultMappedModel(apiKey, ""))
		}
		service.RecordOpenAIImageSchedulingAttempt(c.Request.Context(), account, plan, "selected")

		streamForSlot := reqStream
		if task != nil {
			streamForSlot = task.Stream
		}
		accountReleaseFunc, acquireStatus, acquireErr := h.acquireResponsesAccountSlotWithDecisionOptions(c, apiKey.GroupID, sessionHash, selection, scheduleDecision, streamForSlot, streamStarted, reqLog, openAIAccountSlotAcquireOptions{
			validateAccountAdmission: true,
			imageAdmissionTask:       task,
			imageAdmissionPlan:       &plan,
		})
		if acquireStatus != openAIAccountSlotAcquireSucceeded {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
		}
		switch acquireStatus {
		case openAIAccountSlotAcquireSucceeded:
			account = selection.Account
			lastAccountSlotWaitErr = nil
		case openAIAccountSlotAcquireRetrySelection:
			lastAccountSlotWaitErr = acquireErr
			h.gatewayService.RecordOpenAIAccountSwitch()
			failedAccountIDs[account.ID] = struct{}{}
			if switchCount >= maxAccountSwitches {
				if advanceChatCompletionsImageBillingGroup(acquireErr) {
					continue
				}
				if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStartedValue(streamStarted)) {
					return
				}
				h.handleConcurrencyError(c, acquireErr, "account", streamStartedValue(streamStarted))
				return
			}
			switchCount++
			reqLog.Warn("openai.chat_completions.image_route.account_slot_wait_timeout_switching",
				zap.Int64("account_id", account.ID),
				zap.Int("switch_count", switchCount),
				zap.Int("max_switches", maxAccountSwitches),
			)
			continue
		default:
			return
		}

		if rejectSelectedAccountIfModerated(c, account.ID, accountReleaseFunc, h.openAISecurityAuditError) {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
			return
		}

		setContextLatencyMsIfAbsent(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())
		forwardStart := time.Now()
		forwardCtx := c.Request.Context()
		if apiKey.GroupID != nil && *apiKey.GroupID > 0 {
			forwardCtx = service.WithHTTPUpstreamPoolGroupID(forwardCtx, *apiKey.GroupID)
		}
		writerSizeBeforeForward := c.Writer.Size()
		var result *service.OpenAIForwardResult
		var forwardErr error
		func() {
			defer func() {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
			}()
			if service.IsOpenAIAPIKeyChatCompletionsOnlyUpstream(account) {
				if sizeErr := service.ValidateOpenAIImageSizeForAccount(forwardCtx, account, task, plan); sizeErr != nil {
					forwardErr = sizeErr
					return
				}
				defaultMappedModel := resolveOpenAIForwardDefaultMappedModel(apiKey, "")
				finalModel, matched := account.ResolveMappedModel(openAIChannelForwardModel(channelMapping, task.Model))
				if !matched && defaultMappedModel != "" {
					finalModel = defaultMappedModel
				}
				prepared, prepareErr := service.PrepareOpenAIImageTaskQualityForUpstream(task, finalModel, service.OpenAIImageProtocolChatCompletions)
				if prepareErr != nil {
					forwardErr = prepareErr
					return
				}
				forwardBody := prepared.Body
				if channelMapping.Mapped {
					forwardBody = h.gatewayService.ReplaceModelInBody(forwardBody, channelMapping.MappedModel)
				}
				result, forwardErr = h.gatewayService.ForwardAsChatCompletionsWithImageIntent(forwardCtx, c, account, forwardBody, promptCacheKey, defaultMappedModel)
				if result != nil {
					result.RequestedReasoningEffort = task.RequestedReasoningEffort()
					if prepared.Quality != "" {
						quality := prepared.Quality
						result.ReasoningEffort = &quality
					}
				}
				return
			}
			result, forwardErr = h.gatewayService.ForwardOpenAIImageByRoute(forwardCtx, c, account, task, plan, channelMapping.MappedModel)
		}()
		forwardDurationMs := time.Since(forwardStart).Milliseconds()
		upstreamLatencyMs, _ := getContextInt64(c, service.OpsUpstreamLatencyMsKey)
		responseLatencyMs := forwardDurationMs
		if upstreamLatencyMs > 0 && forwardDurationMs > upstreamLatencyMs {
			responseLatencyMs = forwardDurationMs - upstreamLatencyMs
		}
		service.SetOpsLatencyMs(c, service.OpsResponseLatencyMsKey, responseLatencyMs)
		if forwardErr == nil && result != nil && result.FirstTokenMs != nil {
			service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, int64(*result.FirstTokenMs))
		}

		if writeModelRouterBlockedError(c, forwardErr) {
			return
		}
		if forwardErr != nil && ((result != nil && (result.ClientDisconnect || result.ClientDisconnected)) || failoverClientGone(c)) {
			pendingImageCooldown.discardAttempt(forwardErr)
			if service.HasOpenAIWebBackendMeasuredUsage(result) || (result != nil && service.IsOpenAIWebBackendImageEndpoint(result.UpstreamEndpoint) && result.ImageCount > 0) {
				h.recordChatCompletionsImageRouteSuccess(c, apiKey, subject, subscription, body, reqModel, channelMapping, account, result)
			}
			return
		}
		if h.handleOpenAIImageLocalError(c, forwardErr, streamStartedValue(streamStarted)) {
			pendingImageCooldown.discardAttempt(forwardErr)
			return
		}
		var failoverErr *service.UpstreamFailoverError
		_ = errors.As(forwardErr, &failoverErr)
		irreversibleAttempt := forwardErr != nil && (result != nil ||
			(failoverErr != nil && !openAIForwardMayFailover(c, writerSizeBeforeForward, failoverErr)) ||
			(failoverErr == nil && openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, forwardErr)))
		if irreversibleAttempt {
			failoverErr = pendingImageCooldown.observeIrreversibleAttempt(c.Request.Context(), account.ID, forwardErr)
		} else {
			failoverErr = pendingImageCooldown.observe(c.Request.Context(), account.ID, forwardErr)
		}
		if forwardErr != nil {
			if result == nil {
				if failoverErr != nil {
					if failoverClientGone(c) {
						reqLog.Info("openai.chat_completions.image_route.failover_aborted_client_disconnected",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						return
					}
					if !openAIForwardMayFailover(c, writerSizeBeforeForward, failoverErr) {
						pendingImageCooldown.finalize(c.Request.Context())
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(reqModel), false, nil)
						reqLog.Warn("openai.chat_completions.image_route.upstream_failover_skipped_after_flush",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						return
					}
					proxyPoolRetry := service.ShouldRetryProxyPoolSwitchFailover(account, failoverErr.StatusCode)
					if proxyPoolRetry {
						h.gatewayService.ReportProxyPoolUpstreamStatus(c.Request.Context(), account, failoverErr.StatusCode)
					}
					if failoverErr.ShouldReportAccountScheduleFailure() {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(reqModel), false, nil)
					}
					if !failoverErr.ShouldRetryNextAccount() {
						pendingImageCooldown.finalize(c.Request.Context())
						h.handleFailoverExhausted(c, failoverErr, streamStartedValue(streamStarted))
						return
					}
					if failoverErr.RetryableOnSameAccount {
						retryLimit := service.SameAccountFailoverRetryLimit(account)
						if sameAccountRetryCount[account.ID] < retryLimit {
							sameAccountRetryCount[account.ID]++
							reqLog.Warn("openai.chat_completions.image_route.same_account_retry",
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
								zap.Int("retry_limit", retryLimit),
								zap.Int("retry_count", sameAccountRetryCount[account.ID]),
							)
							select {
							case <-c.Request.Context().Done():
								pendingImageCooldown.discard()
								return
							case <-time.After(sameAccountRetryDelay):
							}
							continue
						}
					}
					pendingImageCooldown.finalize(c.Request.Context())
					h.gatewayService.RecordOpenAIAccountSwitch()
					failedAccountIDs[account.ID] = struct{}{}
					lastFailoverErr = failoverErr
					if switchCount >= maxAccountSwitches {
						if advanceChatCompletionsImageBillingGroup(failoverErr) {
							continue
						}
						if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStartedValue(streamStarted)) {
							return
						}
						h.handleFailoverExhausted(c, failoverErr, streamStartedValue(streamStarted))
						return
					}
					switchCount++
					reqLog.Warn("openai.chat_completions.image_route.upstream_failover_switching",
						zap.Int64("account_id", account.ID),
						zap.Int("upstream_status", failoverErr.StatusCode),
						zap.Int("switch_count", switchCount),
						zap.Int("max_switches", maxAccountSwitches),
					)
					continue
				}
				var imageUpstreamErr *service.OpenAIImagesUpstreamError
				if errors.As(forwardErr, &imageUpstreamErr) {
					retryableServerError := service.IsOpenAIImagesRetryableUpstreamError(imageUpstreamErr)
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(reqModel), !retryableServerError, nil)
					upstreamErrorAlreadyCommunicated := openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, forwardErr)
					wroteErrorResponse := false
					if !upstreamErrorAlreadyCommunicated {
						wroteErrorResponse = h.handleOpenAIImageClientFacingError(c, forwardErr, streamStartedValue(streamStarted))
					}
					reqLog.Warn("openai.chat_completions.image_route.upstream_user_error",
						zap.Int64("account_id", account.ID),
						zap.Int("status_code", imageUpstreamErr.StatusCode),
						zap.String("error_type", imageUpstreamErr.ErrorType),
						zap.String("error_code", imageUpstreamErr.Code),
						zap.Bool("error_response_written", wroteErrorResponse),
						zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
						zap.Error(forwardErr),
					)
					return
				}
				h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(reqModel), false, nil)
				wroteErrorResponse := h.ensureForwardErrorResponse(c, streamStartedValue(streamStarted))
				reqLog.Warn("openai.chat_completions.image_route.forward_failed",
					zap.Int64("account_id", account.ID),
					zap.Bool("error_response_written", wroteErrorResponse),
					zap.Error(forwardErr),
				)
				return
			}

			if result.ClientDisconnect || result.ClientDisconnected || failoverClientGone(c) {
				return
			}
			pendingImageCooldown.finalize(c.Request.Context())
			if result.UpstreamError {
				h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(reqModel), false, nil)
			} else {
				h.recordChatCompletionsImageRouteSuccess(c, apiKey, subject, subscription, body, reqModel, channelMapping, account, result)
			}
			wroteErrorResponse := h.ensureForwardErrorResponse(c, streamStartedValue(streamStarted))
			reqLog.Warn("openai.chat_completions.image_route.forward_failed",
				zap.Int64("account_id", account.ID),
				zap.Bool("error_response_written", wroteErrorResponse),
				zap.Bool("upstream_error", result.UpstreamError),
				zap.Error(forwardErr),
			)
			return
		}

		if (result != nil && (result.ClientDisconnect || result.ClientDisconnected)) || failoverClientGone(c) {
			pendingImageCooldown.discard()
			if service.HasOpenAIWebBackendMeasuredUsage(result) || (result != nil && service.IsOpenAIWebBackendImageEndpoint(result.UpstreamEndpoint) && result.ImageCount > 0) {
				h.recordChatCompletionsImageRouteSuccess(c, apiKey, subject, subscription, body, reqModel, channelMapping, account, result)
			}
			return
		}
		pendingImageCooldown.finalize(c.Request.Context())
		if result != nil && result.UpstreamError {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(reqModel), false, nil)
			reqLog.Warn("openai.chat_completions.image_route.upstream_error_no_billing",
				zap.Int64("account_id", account.ID),
			)
			return
		}
		h.recordChatCompletionsImageRouteSuccess(c, apiKey, subject, subscription, body, reqModel, channelMapping, account, result)
		reqLog.Debug("openai.chat_completions.image_route.request_completed",
			zap.Int64("account_id", account.ID),
			zap.Int("switch_count", switchCount),
		)
		return
	}
}

func resolveOpenAIChatCompletionsImageNoAvailableAccountMessage(decision service.OpenAIAccountScheduleDecision, err error) string {
	return resolveOpenAIImagesNoAvailableAccountMessage(decision, err)
}

func (h *OpenAIGatewayHandler) recordChatCompletionsImageRouteSuccess(
	c *gin.Context,
	apiKey *service.APIKey,
	subject middleware2.AuthSubject,
	subscription *service.UserSubscription,
	body []byte,
	reqModel string,
	channelMapping service.ChannelMappingResult,
	account *service.Account,
	result *service.OpenAIForwardResult,
) {
	if h == nil || h.gatewayService == nil || account == nil {
		return
	}
	if result != nil {
		attachOpenAIImageRouteTimingBreakdownFromContext(c, result)
		h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, reqModel, result), result.SucceededForScheduling(), result.FirstTokenMs)
	} else {
		h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIForwardSchedulingModel(account, reqModel, nil), false, nil)
		return
	}
	backendUsage := service.HasOpenAIWebBackendMeasuredUsage(result)
	backendImage := service.IsOpenAIWebBackendImageEndpoint(result.UpstreamEndpoint) && result.ImageCount > 0
	if failoverClientGone(c) && !backendUsage && !backendImage {
		return
	}
	if service.IsOpenAIWebBackendImageEndpoint(result.UpstreamEndpoint) && !backendUsage && !backendImage {
		return
	}

	userAgent := c.GetHeader("User-Agent")
	clientIP := ip.GetClientIP(c)
	requestPayloadHash := service.HashUsageRequestPayload(body)
	inboundEndpoint := GetInboundEndpoint(c)
	upstreamEndpoint := resolveOpenAIUpstreamEndpoint(c, account, result)
	sessionID := service.ExtractClientSessionID(c)
	h.submitOpenAIUsageRecordTask(c.Request.Context(), result, func(ctx context.Context) {
		if err := h.gatewayService.RecordUsage(ctx, &service.OpenAIRecordUsageInput{
			Result:             result,
			APIKey:             apiKey,
			User:               apiKey.User,
			Account:            account,
			Subscription:       subscription,
			InboundEndpoint:    inboundEndpoint,
			UpstreamEndpoint:   upstreamEndpoint,
			UserAgent:          userAgent,
			IPAddress:          clientIP,
			RequestPayloadHash: requestPayloadHash,
			APIKeyService:      h.apiKeyService,
			SessionID:          sessionID,
			ChannelUsageFields: channelMapping.ToUsageFields(reqModel, result.UpstreamModel),
		}); err != nil {
			logger.L().With(
				zap.String("component", "handler.openai_gateway.chat_completions_image_route"),
				zap.Int64("user_id", subject.UserID),
				zap.Int64("api_key_id", apiKey.ID),
				zap.Any("group_id", apiKey.GroupID),
				zap.String("model", reqModel),
				zap.Int64("account_id", account.ID),
			).Error("openai.chat_completions.image_route.record_usage_failed", zap.Error(err))
		}
	})
}
