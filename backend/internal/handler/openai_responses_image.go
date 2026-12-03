package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

type responsesImageRouteAccountKey struct {
	protocol  service.OpenAIImageProtocol
	accountID int64
}

func addResponsesImageRouteAccountFailure(excluded map[service.OpenAIImageProtocol]map[int64]struct{}, protocol service.OpenAIImageProtocol, accountID int64) {
	if excluded == nil {
		return
	}
	if excluded[protocol] == nil {
		excluded[protocol] = make(map[int64]struct{})
	}
	excluded[protocol][accountID] = struct{}{}
}

func responsesImageRouteExcludedAccountCount(excluded map[service.OpenAIImageProtocol]map[int64]struct{}) int {
	count := 0
	for _, accounts := range excluded {
		count += len(accounts)
	}
	return count
}

func responsesImageRouteHasAccountFailure(excluded map[service.OpenAIImageProtocol]map[int64]struct{}) bool {
	return responsesImageRouteExcludedAccountCount(excluded) > 0
}

func responsesImageRouteSelectionExcludedAccountIDs(
	excluded map[service.OpenAIImageProtocol]map[int64]struct{},
	protocol service.OpenAIImageProtocol,
) map[int64]struct{} {
	if excluded == nil {
		return nil
	}
	return excluded[protocol]
}

func responsesImageRouteProtocolForAccount(plan service.OpenAIImageRoutePlan, account *service.Account) service.OpenAIImageProtocol {
	if account != nil && account.IsOpenAIFireFly() {
		return service.OpenAIImageProtocolFireFly
	}
	return plan.Upstream
}

func responsesImageRouteSwitchingMessage(account *service.Account, failoverErr *service.UpstreamFailoverError, sameAccountRetry bool) string {
	statusCode := 0
	if failoverErr != nil {
		statusCode = failoverErr.StatusCode
	}
	if sameAccountRetry {
		return fmt.Sprintf("代理线路不可用 (status=%d)，正在切换代理...", statusCode)
	}
	accountName := ""
	if account != nil {
		accountName = account.Name
	}
	return fmt.Sprintf("账号 %s 不可用 (status=%d)，正在切换...", accountName, statusCode)
}

func (h *OpenAIGatewayHandler) prepareResponsesImageTask(c *gin.Context, apiKey *service.APIKey, body []byte, reqModel string, channelMapping service.ChannelMappingResult, requestedModels ...string) (*service.OpenAIImageTask, error) {
	publicModel := clientRequestedModel(c, reqModel)
	if len(requestedModels) > 0 {
		publicModel = requestedModels[0]
	}
	if err := h.resolveOpenAIImagePolicyCompositeTarget(c, apiKey, publicModel, reqModel, service.CompositeRouteEndpointResponses); err != nil {
		return nil, err
	}
	if openAICompatibleRequestPlatform(c.Request.Context(), apiKey) != service.PlatformOpenAI || service.IsOpenAIResponsesCompactPath(c) {
		return nil, nil
	}
	imageRequestModel := strings.TrimSpace(reqModel)
	parseBody := body
	if !service.IsOpenAIImageGenerationModel(imageRequestModel) && !service.IsOpenAIImageSpecialFormatRequest(body) {
		imageRequestModel = strings.TrimSpace(channelMapping.MappedModel)
		if !service.IsOpenAIImageGenerationModel(imageRequestModel) {
			return nil, nil
		}
		parseBody = h.gatewayService.ReplaceModelInBody(body, imageRequestModel)
	}
	task, err := service.ParseOpenAIResponsesImageTask(parseBody)
	if err != nil {
		return nil, err
	}
	if err := h.prepareResponsesImageToolModel(c, apiKey, task); err != nil {
		return nil, err
	}
	task.ReasoningEffortRequestModel = publicModel
	if err := h.applyOpenAIImageTaskReasoningEffortPolicyForRequest(c, apiKey, task); err != nil {
		return nil, err
	}
	return task, nil
}

func responsesImageToolModel(task *service.OpenAIImageTask) string {
	if task != nil {
		for _, tool := range gjson.GetBytes(task.Body, "tools").Array() {
			if tool.Get("type").String() == "image_generation" {
				return strings.TrimSpace(tool.Get("model").String())
			}
		}
	}
	return ""
}

func (h *OpenAIGatewayHandler) prepareResponsesImageToolModel(c *gin.Context, apiKey *service.APIKey, task *service.OpenAIImageTask) error {
	model := responsesImageToolModel(task)
	if apiKey == nil || task == nil || model == "" || model == task.Model || !service.IsOpenAIImageSpecialFormatRequest(task.Body) {
		return nil
	}
	if apiKey.ModelAllowlist != nil && apiKey.ModelAllowlist.Enabled && !apiKey.ModelAllowlist.Allows(model) {
		return fmt.Errorf("model %q is not available for this API key", model)
	}
	if apiKey.Group != nil && apiKey.Group.ModelAllowlistEnabled() && !apiKey.Group.ModelAllowlist.Allows(model) {
		return service.ErrGroupModelNotSupported
	}
	task.RequestModel = model
	mapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, model)
	if mapped := strings.TrimSpace(mapping.MappedModel); mapping.Mapped && mapped != "" {
		task.RequestModel = mapped
	}
	return nil
}

// withOpenAIImageGenerationToolContext records the request's image tool mode.
// A forced tool also carries its derived image task so an Excel account can
// serve it; a request that cannot be converted keeps Excel excluded.
func (h *OpenAIGatewayHandler) withOpenAIImageGenerationToolContext(c *gin.Context, apiKey *service.APIKey, downstream service.OpenAIImageProtocol, reqModel string, body []byte, preparedTasks ...*service.OpenAIImageTask) context.Context {
	ctx := service.WithOpenAIImageSizeRoutingNone(service.WithOpenAIForcedImageToolTask(c.Request.Context(), nil))
	mode := service.ClassifyOpenAIImageGenerationTool(reqModel, body)
	if apiKey == nil || !service.GroupAllowsImageGeneration(apiKey.Group) || openAICompatibleRequestPlatform(ctx, apiKey) != service.PlatformOpenAI {
		mode = service.OpenAIImageGenerationToolNone
		preparedTasks = nil
	}
	ctx = service.WithOpenAIImageGenerationToolMode(ctx, mode)
	if len(preparedTasks) > 0 && preparedTasks[0] != nil {
		return service.WithOpenAIImageHTTPSizeAdmission(service.PrepareOpenAIImageSizeRouting(ctx, preparedTasks[0]))
	}
	ctx = service.WithExcelImageAdmissionTask(ctx, nil)
	if apiKey != nil && service.GroupAllowsImageGeneration(apiKey.Group) && openAICompatibleRequestPlatform(ctx, apiKey) == service.PlatformOpenAI && service.IsOpenAIImageGenerationModel(reqModel) {
		return service.WithOpenAIImageHTTPSizeAdmission(service.WithOpenAIImageSizeRouting(ctx, service.OpenAIResponsesImageRequestSize(body)))
	}
	if mode == service.OpenAIImageGenerationToolNone {
		return service.WithOpenAIImageGenerationIntentNone(ctx)
	}
	ctx = service.WithOpenAIImageHTTPSizeAdmission(service.WithOpenAIImageSizeRouting(ctx, service.OpenAIResponsesImageRequestSize(body)))
	if mode != service.OpenAIImageGenerationToolForced {
		return ctx
	}
	task, err := service.BuildOpenAIForcedImageToolTask(downstream, body)
	if err != nil {
		return ctx
	}
	task.ReasoningEffortRequestModel = clientRequestedModel(c, reqModel)
	if err := h.applyOpenAIImageTaskReasoningEffortPolicyForRequest(c, apiKey, task); err != nil {
		return ctx
	}
	return service.WithOpenAIForcedImageToolTask(ctx, task)
}

func (h *OpenAIGatewayHandler) maybeHandleResponsesImageRoute(
	c *gin.Context,
	apiKey *service.APIKey,
	subject middleware2.AuthSubject,
	subscription *service.UserSubscription,
	body []byte,
	reqModel string,
	requiredCapability service.OpenAIEndpointCapability,
	channelMapping service.ChannelMappingResult,
	routingStart time.Time,
	streamStarted *bool,
	reqLog *zap.Logger,
	preparedTasks ...*service.OpenAIImageTask,
) bool {
	if h == nil ||
		h.gatewayService == nil ||
		openAICompatibleRequestPlatform(c.Request.Context(), apiKey) != service.PlatformOpenAI ||
		service.IsOpenAIResponsesCompactPath(c) {
		return false
	}
	var task *service.OpenAIImageTask
	if len(preparedTasks) > 0 {
		task = preparedTasks[0]
	}
	if task == nil {
		var err error
		task, err = h.prepareResponsesImageTask(c, apiKey, body, reqModel, channelMapping)
		if err != nil {
			respondOpenAIImageTaskPreparationError(c, err, h.errorResponse)
			return true
		}
	}
	if task == nil {
		return false
	}
	if apiKey != nil && !service.GroupAllowsImageGeneration(apiKey.Group) {
		h.handleStreamingAwareError(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage(), streamStartedValue(streamStarted))
		return true
	}
	imageChannelMappedModel := ""
	if mappedModel := strings.TrimSpace(channelMapping.MappedModel); mappedModel != "" && (responsesImageToolModel(task) == "" || responsesImageToolModel(task) == task.Model) && (service.IsOpenAIImageSpecialFormatRequest(task.Body) || service.IsOpenAIImageGenerationModel(mappedModel)) {
		imageChannelMappedModel = mappedModel
	}
	if reqLog == nil {
		reqLog = zap.NewNop()
	}

	imagesRequest := task.ToImagesRequest()
	if imagesRequest == nil {
		h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", "failed to build images request", streamStartedValue(streamStarted))
		return true
	}
	task.SetOpenAIImagePreuploadGroupID(apiKey.GroupID)
	if err := task.SetOpenAIImageUpscalePolicyHeaders(apiKey.GroupID, c.Request.Header); err != nil {
		h.handleStreamingAwareError(c, http.StatusUnprocessableEntity, "invalid_request_error", err.Error(), streamStartedValue(streamStarted))
		return true
	}
	preuploadBinding, err := h.gatewayService.BindOpenAIImagePreuploads(c.Request.Context(), openAIImagePreuploadOwner(subject), task)
	if err != nil {
		h.handleOpenAIImagePreuploadBindingError(c, err, streamStartedValue(streamStarted))
		return true
	}
	if preuploadBinding != nil {
		task.SetOpenAIImagePreuploadBinding(preuploadBinding)
	}

	imageCtx := service.WithOpenAIImageHTTPSizeAdmission(service.PrepareOpenAIImageSizeRouting(c.Request.Context(), task))
	c.Request = c.Request.WithContext(service.WithOpenAIImageSchedulingDiagnostics(service.WithExcelImageAdmissionTask(imageCtx, task), task))
	fireFlyConstraint := service.ComputeFireFlyImageConstraintsForTask(task)
	forceBackend := preuploadBinding != nil

	plans, err := service.PlanOpenAIResponsesImageRouteCandidates(service.OpenAIImageRoutePlanInput{
		Task:              task,
		ForceBackend:      forceBackend,
		FireFlyConstraint: &fireFlyConstraint,
	})
	if err != nil {
		h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", err.Error(), streamStartedValue(streamStarted))
		return true
	}

	sessionSeed := strings.TrimSpace(imagesRequest.StickySessionSeed())
	primaryPlan := plans[0]
	reqLog.Info("openai.responses.image_route_enabled",
		zap.String("model", task.Model),
		zap.Bool("force_backend", forceBackend),
		zap.String("selector", string(primaryPlan.SelectorKind)),
		zap.String("upstream", string(primaryPlan.Upstream)),
		zap.Int("candidate_plan_count", len(plans)),
	)
	h.forwardResponsesImageRoute(c, apiKey, subject, subscription, body, reqModel, task, plans, fireFlyConstraint, sessionSeed, channelMapping, imageChannelMappedModel, routingStart, streamStarted, reqLog)
	return true
}

func (h *OpenAIGatewayHandler) forwardResponsesImageRoute(
	c *gin.Context,
	apiKey *service.APIKey,
	subject middleware2.AuthSubject,
	subscription *service.UserSubscription,
	body []byte,
	reqModel string,
	task *service.OpenAIImageTask,
	plans []service.OpenAIImageRoutePlan,
	fireFlyConstraint service.FireFlyImageConstraintResult,
	sessionSeed string,
	channelMapping service.ChannelMappingResult,
	imageChannelMappedModel string,
	routingStart time.Time,
	streamStarted *bool,
	reqLog *zap.Logger,
) {
	if reqLog == nil {
		reqLog = zap.NewNop()
	}
	if task == nil {
		h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", "parsed image task is required", streamStartedValue(streamStarted))
		return
	}
	if len(plans) == 0 {
		h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", "image route plan is required", streamStartedValue(streamStarted))
		return
	}
	plan := plans[0]

	sessionHash := h.gatewayService.GenerateExplicitSessionHash(c, body)
	requestCtx := service.WithOpenAIImageRequestRetryState(service.WithOpenAIImageGenerationIntent(c.Request.Context()))
	requestCtx = service.WithOpenAIImageHTTPSizeAdmission(service.PrepareOpenAIImageSizeRouting(requestCtx, task))
	c.Request = c.Request.WithContext(requestCtx)
	maxAccountSwitches := h.maxAccountSwitches
	switchCount := 0
	// Account exclusions are scoped to the actual upstream protocol. A failed
	// Responses attempt must not prevent the same API key from being tried via
	// the Images fallback route.
	routeExcludedAccountIDs := make(map[service.OpenAIImageProtocol]map[int64]struct{})
	sameAccountRetryCount := make(map[responsesImageRouteAccountKey]int)
	var lastFailoverErr *service.UpstreamFailoverError
	var lastAccountSlotWaitErr error
	var lastRoutePlanErr error
	var pendingImageCooldown pendingOpenAIImageCooldownState
	defer pendingImageCooldown.discard()
	c.Set("billing_group_mapped_task", true)
	advanceResponsesImageBillingGroup := func(groupErr error) bool {
		started := streamStartedValue(streamStarted)
		preuploadBound := task.OpenAIImagePreuploadBinding() != nil
		recordCurrentBillingGroupAccountFailure(c, groupErr, started, preuploadBound)
		if !tryAdvanceAPIKeyToNextBillingGroupValidated(c, &apiKey, &subscription, groupErr, started, preuploadBound, func(nextKey *service.APIKey, nextSub *service.UserSubscription) error {
			if !service.GroupAllowsImageGeneration(nextKey.Group) {
				return service.ErrGroupImageNotSupported
			}
			if err := h.prepareResponsesImageToolModel(c, nextKey, task); err != nil {
				return err
			}
			if err := h.applyOpenAIImageTaskReasoningEffortPolicyForRequest(c, nextKey, task); err != nil {
				return err
			}
			nextConstraint := service.ComputeFireFlyImageConstraintsForTask(task)
			nextPlans, err := service.PlanOpenAIResponsesImageRouteCandidates(service.OpenAIImageRoutePlanInput{
				Task: task, ForceBackend: preuploadBound, FireFlyConstraint: &nextConstraint,
			})
			if err != nil {
				return err
			}
			if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), nextKey.User, nextKey, nextKey.Group, nextSub, service.QuotaPlatform(c.Request.Context(), nextKey)); err != nil {
				return err
			}
			fireFlyConstraint, plans = nextConstraint, nextPlans
			plan = plans[0]
			return nil
		}) {
			return false
		}
		channelMapping, _ = h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
		imageChannelMappedModel = ""
		if mappedModel := strings.TrimSpace(channelMapping.MappedModel); mappedModel != "" && (responsesImageToolModel(task) == "" || responsesImageToolModel(task) == task.Model) && (service.IsOpenAIImageSpecialFormatRequest(task.Body) || service.IsOpenAIImageGenerationModel(mappedModel)) {
			imageChannelMappedModel = mappedModel
		}
		task.SetOpenAIImagePreuploadGroupID(apiKey.GroupID)
		if err := task.SetOpenAIImageUpscalePolicyHeaders(apiKey.GroupID, c.Request.Header); err != nil {
			h.handleStreamingAwareError(c, http.StatusUnprocessableEntity, "invalid_request_error", err.Error(), streamStartedValue(streamStarted))
			return true
		}
		requestCtx = service.PrepareOpenAIImageSizeRouting(service.WithOpenAIImageRequestRetryState(c.Request.Context()), task)
		c.Request = c.Request.WithContext(requestCtx)
		routeExcludedAccountIDs = make(map[service.OpenAIImageProtocol]map[int64]struct{})
		sameAccountRetryCount = make(map[responsesImageRouteAccountKey]int)
		switchCount = 0
		lastFailoverErr = nil
		lastAccountSlotWaitErr = nil
		lastRoutePlanErr = nil

		return true
	}

	for {
		reqLog.Debug("openai.responses.image_route.account_selecting", zap.Int("excluded_account_count", responsesImageRouteExcludedAccountCount(routeExcludedAccountIDs)))
		selection, scheduleDecision, selectedPlan, err := h.selectResponsesImageRouteCandidateAccount(c, apiKey, task, plans, fireFlyConstraint, sessionHash, routeExcludedAccountIDs, imageChannelMappedModel)
		plan = selectedPlan
		if err != nil {
			if failoverClientGone(c) {
				pendingImageCooldown.discard()
				return
			}
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
			failureCount := responsesImageRouteExcludedAccountCount(routeExcludedAccountIDs)
			if h.handleOpenAIAccountSelectFailureAbort(c, reqLog, "openai.responses.image_route.account_select_failed", apiKey.GroupID, apiKey.Group, reqModel, scheduleDecision, err, failureCount, streamStartedValue(streamStarted)) {
				return
			}
			if advanceResponsesImageBillingGroup(billingGroupSelectionFailoverCause(err, lastFailoverErr)) {
				continue
			}
			if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStartedValue(streamStarted)) {
				return
			}
			if h.handleOpenAIImageLocalError(c, err, streamStartedValue(streamStarted)) {
				return
			}
			if !responsesImageRouteHasAccountFailure(routeExcludedAccountIDs) || !isBillingGroupAccountExhaustion(err) {
				clientMessage := h.responsesImageSelectionClientMessage(c, plan, task, scheduleDecision, err)
				h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", clientMessage, streamStartedValue(streamStarted))
				return
			}
			if lastFailoverErr != nil {
				h.handleFailoverExhausted(c, lastFailoverErr, streamStartedValue(streamStarted))
			} else if lastAccountSlotWaitErr != nil {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamStartedValue(streamStarted))
			} else {
				h.handleFailoverExhaustedSimple(c, 502, streamStartedValue(streamStarted))
			}
			return
		}
		if selection == nil || selection.Account == nil {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
			if advanceResponsesImageBillingGroup(billingGroupSelectionFailoverCause(service.ErrNoAvailableAccounts, lastFailoverErr)) {
				continue
			}
			if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStartedValue(streamStarted)) {
				return
			}
			hasRouteFailure := responsesImageRouteHasAccountFailure(routeExcludedAccountIDs)
			if hasRouteFailure && lastFailoverErr != nil {
				h.handleFailoverExhausted(c, lastFailoverErr, streamStartedValue(streamStarted))
				return
			}
			if hasRouteFailure && lastAccountSlotWaitErr != nil {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamStartedValue(streamStarted))
				return
			}
			if hasRouteFailure && lastRoutePlanErr != nil {
				clientMessage := h.responsesImageSelectionClientMessage(c, plan, task, scheduleDecision, lastRoutePlanErr)
				h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", clientMessage, streamStartedValue(streamStarted))
				return
			}
			clientMessage := h.responsesImageSelectionClientMessage(c, plan, task, scheduleDecision, nil)
			h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", clientMessage, streamStartedValue(streamStarted))
			return
		}

		fields := []zap.Field{
			zap.String("layer", scheduleDecision.Layer),
			zap.Bool("sticky_session_hit", scheduleDecision.StickySessionHit),
			zap.Int("candidate_count", scheduleDecision.CandidateCount),
			zap.Int("top_k", scheduleDecision.TopK),
			zap.Int64("latency_ms", scheduleDecision.LatencyMs),
			zap.Float64("load_skew", scheduleDecision.LoadSkew),
		}
		if plan.SelectorKind == service.OpenAIImageAccountSelectorEndpoint {
			fields = append(fields, zap.Bool("sticky_previous_hit", scheduleDecision.StickyPreviousHit))
		}
		reqLog.Debug("openai.responses.image_route.account_schedule_decision", fields...)

		account := selection.Account
		sessionHash = ensureOpenAIPoolModeSessionHash(sessionHash, account)
		setOpsSelectedAccount(c, account.ID, account.Platform)

		lastRoutePlanErr = nil

		admissionSessionHash := sessionHash
		if task.OpenAIImagePreuploadBinding() != nil {
			admissionSessionHash = ""
		}
		accountReleaseFunc, acquireStatus, acquireErr := h.acquireResponsesAccountSlotWithDecisionOptions(c, apiKey.GroupID, admissionSessionHash, selection, scheduleDecision, task.Stream, streamStarted, reqLog, openAIAccountSlotAcquireOptions{
			validateAccountAdmission: true,
			imageAdmissionTask:       task,
			imageAdmissionPlan:       &plan,
		})
		if acquireStatus != openAIAccountSlotAcquireSucceeded {
			service.RecordOpenAIImageSchedulingAttempt(c.Request.Context(), account, plan, "wait_failed")
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
		} else {
			service.RecordOpenAIImageSchedulingAttempt(c.Request.Context(), account, plan, "acquired")
		}
		switch acquireStatus {
		case openAIAccountSlotAcquireSucceeded:
			account = selection.Account
			lastAccountSlotWaitErr = nil
		case openAIAccountSlotAcquireRetrySelection:
			lastAccountSlotWaitErr = acquireErr
			h.gatewayService.RecordOpenAIAccountSwitch()
			addResponsesImageRouteAccountFailure(routeExcludedAccountIDs, responsesImageRouteProtocolForAccount(plan, account), account.ID)
			if switchCount >= maxAccountSwitches {
				if advanceResponsesImageBillingGroup(acquireErr) {
					continue
				}
				if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStartedValue(streamStarted)) {
					return
				}
				h.handleConcurrencyError(c, acquireErr, "account", streamStartedValue(streamStarted))
				return
			}
			switchCount++
			reqLog.Warn("openai.responses.image_route.account_slot_wait_timeout_switching",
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

		service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())
		if err := beginResponsesImageRouteStream(c, task, plan.Upstream, streamStarted, h.responsesImageRouteKeepaliveEnabled(c.Request.Context())); err != nil {
			pendingImageCooldown.finalizeBeforeUpstreamAttempt(c.Request.Context())
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			_ = c.Error(err)
			h.ensureForwardErrorResponse(c, streamStartedValue(streamStarted))
			reqLog.Warn("openai.responses.image_route.stream_begin_failed",
				zap.Int64("account_id", account.ID),
				zap.Error(err),
			)
			return
		}
		forwardCtx := c.Request.Context()
		if task.Stream {
			if progressWriter := service.OpenAIResponsesImageProgressWriterFromContext(forwardCtx); progressWriter == nil {
				pw := service.NewOpenAIResponsesImageProgressWriter(c, task.Model)
				pw.SetRouteMetadata(map[string]any{
					"route":    string(plan.Upstream),
					"account":  account.Name,
					"upstream": resolveOpenAIImageUpstreamLabel(plan.Upstream),
				})
				forwardCtx = service.WithOpenAIResponsesImageProgressWriter(forwardCtx, pw)
				c.Request = c.Request.WithContext(forwardCtx)
			}
		}
		forwardStart := time.Now()
		writerSizeBeforeForward := c.Writer.Size()
		result, err := func() (*service.OpenAIForwardResult, error) {
			defer func() {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
			}()
			return h.gatewayService.ForwardOpenAIImageByRoute(forwardCtx, c, account, task, plan, imageChannelMappedModel)
		}()
		if err != nil {
			service.RecordOpenAIImageSchedulingAttempt(c.Request.Context(), account, plan, "upstream_failed")
		} else {
			service.RecordOpenAIImageSchedulingAttempt(c.Request.Context(), account, plan, "completed")
		}
		if task.Stream && streamStarted != nil && c.Writer.Written() {
			*streamStarted = true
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

		markResponsesImageRouteClientDisconnect(c, result)
		if err != nil && ((result != nil && (result.ClientDisconnect || result.ClientDisconnected)) || failoverClientGone(c)) && !responsesImageRouteHasReliableUsage(result) {
			pendingImageCooldown.discardAttempt(err)
			return
		}
		if !responsesImageRouteHasReliableUsage(result) && h.handleOpenAIImageLocalError(c, err, streamStartedValue(streamStarted)) {
			pendingImageCooldown.discardAttempt(err)
			return
		}
		var failoverErr *service.UpstreamFailoverError
		_ = errors.As(err, &failoverErr)
		semanticProgress := task.Stream && openAIResponsesImageRouteHasSemanticProgress(c)
		irreversibleAttempt := err != nil && (result != nil ||
			(failoverErr != nil && !openAIForwardMayFailover(c, writerSizeBeforeForward, failoverErr)) ||
			(failoverErr == nil && openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)))
		if irreversibleAttempt {
			failoverErr = pendingImageCooldown.observeIrreversibleAttempt(c.Request.Context(), account.ID, err)
		} else {
			failoverErr = pendingImageCooldown.observe(c.Request.Context(), account.ID, err)
		}
		if err != nil {
			if result == nil {
				if failoverErr != nil {
					if failoverClientGone(c) {
						reqLog.Info("openai.responses.image_route.failover_aborted_client_disconnected",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						return
					}
					if !openAIForwardMayFailover(c, writerSizeBeforeForward, failoverErr) {
						pendingImageCooldown.finalize(c.Request.Context())
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(reqModel), false, nil)
						reqLog.Warn("openai.responses.image_route.upstream_failover_skipped_after_output",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						if !service.OpenAIImageStreamErrorCommunicated(c) {
							h.handleFailoverExhausted(c, failoverErr, streamStartedValue(streamStarted))
						}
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
						actualProtocol := responsesImageRouteProtocolForAccount(plan, account)
						retryKey := responsesImageRouteAccountKey{protocol: actualProtocol, accountID: account.ID}
						if sameAccountRetryCount[retryKey] < retryLimit {
							if task.Stream && semanticProgress {
								if pw := service.OpenAIResponsesImageProgressWriterFromContext(c.Request.Context()); pw != nil {
									_ = pw.EmitReasoning(responsesImageRouteSwitchingMessage(account, failoverErr, true))
								}
							}
							sameAccountRetryCount[retryKey]++
							reqLog.Warn("openai.responses.image_route.same_account_retry",
								zap.Int64("account_id", account.ID),
								zap.String("protocol", string(actualProtocol)),
								zap.Int("upstream_status", failoverErr.StatusCode),
								zap.Int("retry_limit", retryLimit),
								zap.Int("retry_count", sameAccountRetryCount[retryKey]),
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
					if task.OpenAIImagePreuploadBinding() != nil {
						pendingImageCooldown.finalize(c.Request.Context())
						reqLog.Warn("openai.responses.image_route.bound_preupload_failover_blocked",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						h.handleFailoverExhausted(c, failoverErr, streamStartedValue(streamStarted))
						return
					}
					if task.Stream && semanticProgress {
						if pw := service.OpenAIResponsesImageProgressWriterFromContext(c.Request.Context()); pw != nil {
							_ = pw.EmitReasoning(responsesImageRouteSwitchingMessage(account, failoverErr, false))
						}
					}
					pendingImageCooldown.finalize(c.Request.Context())
					h.gatewayService.RecordOpenAIAccountSwitch()
					addResponsesImageRouteAccountFailure(routeExcludedAccountIDs, responsesImageRouteProtocolForAccount(plan, account), account.ID)
					if failoverErr.StatusCode == http.StatusUnauthorized {
						// Invalid credentials cannot become valid by switching protocols.
						for _, protocol := range []service.OpenAIImageProtocol{service.OpenAIImageProtocolResponses, service.OpenAIImageProtocolImages, service.OpenAIImageProtocolBackend, service.OpenAIImageProtocolFireFly, service.OpenAIImageProtocolExcel} {
							addResponsesImageRouteAccountFailure(routeExcludedAccountIDs, protocol, account.ID)
						}
					}
					lastFailoverErr = failoverErr
					if switchCount >= maxAccountSwitches {
						if advanceResponsesImageBillingGroup(failoverErr) {
							continue
						}
						if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStartedValue(streamStarted)) {
							return
						}
						h.handleFailoverExhausted(c, failoverErr, streamStartedValue(streamStarted))
						return
					}
					switchCount++
					reqLog.Warn("openai.responses.image_route.upstream_failover_switching",
						zap.Int64("account_id", account.ID),
						zap.Int("upstream_status", failoverErr.StatusCode),
						zap.Int("switch_count", switchCount),
						zap.Int("max_switches", maxAccountSwitches),
					)
					continue
				}
				if !service.IsExcelReferenceImageDownloadError(err) {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(reqModel), false, nil)
				}
				upstreamErrorAlreadyCommunicated := openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)
				wroteErrorResponse := false
				if !upstreamErrorAlreadyCommunicated {
					fireFlyRoute := account.IsOpenAIFireFly()
					if h.handleOpenAIImageClientFacingError(c, err, streamStartedValue(streamStarted), fireFlyRoute) {
						wroteErrorResponse = true
					} else {
						errMsg := strings.TrimSpace(err.Error())
						if errMsg == "" {
							errMsg = "Upstream request failed"
						}
						if fireFlyRoute {
							errMsg = "Upstream request failed"
							if terminalMessage, ok := service.FireFlyImageTerminalClientMessage(err); ok && strings.TrimSpace(terminalMessage) != "" {
								errMsg = terminalMessage
							}
						}
						h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", errMsg, streamStartedValue(streamStarted))
						wroteErrorResponse = true
					}
				}
				fields := []zap.Field{
					zap.Int64("account_id", account.ID),
					zap.Bool("error_response_written", wroteErrorResponse),
					zap.Error(err),
				}
				if shouldLogOpenAIForwardFailureAsWarn(c, wroteErrorResponse) {
					reqLog.Warn("openai.responses.image_route.forward_failed", fields...)
					return
				}
				reqLog.Error("openai.responses.image_route.forward_failed", fields...)
				return
			}

			clientDisconnected := result.ClientDisconnect || result.ClientDisconnected || failoverClientGone(c)
			hasReliableUsage := responsesImageRouteHasReliableUsage(result)
			if clientDisconnected && !hasReliableUsage {
				return
			}
			pendingImageCooldown.finalize(c.Request.Context())
			if result.ImageCount > 0 || (clientDisconnected && hasReliableUsage) {
				h.recordResponsesImageRouteSuccess(c, apiKey, subject, subscription, body, reqModel, channelMapping, account, result)
			} else if noBillingReason := responsesImageRouteNoBillingReason(result); noBillingReason != "" {
				if noBillingReason != "client_disconnected" {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(reqModel), false, nil)
				}
				service.WriteOpenAIStreamNoBillingSSELog(c.Request.Context(), result, account, apiKey, noBillingReason)
				reqLog.Warn(responsesImageRouteNoBillingLogName(noBillingReason), zap.Int64("account_id", account.ID), zap.Error(err))
			} else {
				h.recordResponsesImageRouteSuccess(c, apiKey, subject, subscription, body, reqModel, channelMapping, account, result)
			}
			wroteErrorResponse := false
			if !clientDisconnected && !service.OpenAIImageStreamErrorCommunicated(c) {
				func() {
					defer bindExcelImageSafetyViolation(c, err)()
					if result.Stream {
						h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", err.Error(), streamStartedValue(streamStarted) || c.Writer.Written())
						wroteErrorResponse = true
					} else {
						wroteErrorResponse = h.ensureForwardErrorResponse(c, streamStartedValue(streamStarted))
					}
				}()
			}
			fields := []zap.Field{
				zap.Int64("account_id", account.ID),
				zap.Bool("error_response_written", wroteErrorResponse),
				zap.Bool("upstream_error", result.UpstreamError),
				zap.String("no_billing_reason", responsesImageRouteNoBillingReason(result)),
				zap.Error(err),
			}
			if shouldLogOpenAIForwardFailureAsWarn(c, wroteErrorResponse) {
				reqLog.Warn("openai.responses.image_route.forward_failed", fields...)
				return
			}
			reqLog.Error("openai.responses.image_route.forward_failed", fields...)
			return
		}

		markResponsesImageRouteClientDisconnect(c, result)
		noBillingReason := responsesImageRouteNoBillingReason(result)
		hasReliableUsage := responsesImageRouteHasReliableUsage(result)
		clientDisconnected := noBillingReason == "client_disconnected" || failoverClientGone(c)
		if clientDisconnected && !hasReliableUsage {
			pendingImageCooldown.discard()
			service.WriteOpenAIStreamNoBillingSSELog(c.Request.Context(), result, account, apiKey, "client_disconnected")
			reqLog.Warn(responsesImageRouteNoBillingLogName("client_disconnected"),
				zap.Int64("account_id", account.ID),
				zap.String("stream_end_reason", string(result.StreamEndReason)),
			)
			return
		}
		if noBillingReason != "" && !clientDisconnected {
			pendingImageCooldown.finalize(c.Request.Context())
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, account.GetMappedModel(reqModel), false, nil)
			service.WriteOpenAIStreamNoBillingSSELog(c.Request.Context(), result, account, apiKey, noBillingReason)
			reqLog.Warn(responsesImageRouteNoBillingLogName(noBillingReason),
				zap.Int64("account_id", account.ID),
				zap.String("stream_end_reason", string(result.StreamEndReason)),
			)
			return
		}
		pendingImageCooldown.discard()
		h.recordResponsesImageRouteSuccess(c, apiKey, subject, subscription, body, reqModel, channelMapping, account, result)
		reqLog.Debug("openai.responses.image_route.request_completed",
			zap.Int64("account_id", account.ID),
			zap.Int("switch_count", switchCount),
		)
		return
	}
}

func responsesImageRouteHasReliableUsage(result *service.OpenAIForwardResult) bool {
	if result == nil {
		return false
	}
	if result.ImageCount > 0 || service.HasOpenAIWebBackendMeasuredUsage(result) {
		return true
	}
	if service.IsExcelImagesEndpoint(result.UpstreamEndpoint) && result.BillableFailure && result.ResponsesFinalUsageCaptured {
		return true
	}
	if result.UpstreamError || !result.ResponsesFinalUsageCaptured {
		return false
	}
	return result.Usage.ImageOutputTokens > 0
}

func responsesImageRouteNoBillingReason(result *service.OpenAIForwardResult) string {
	if result == nil || !result.Stream {
		return ""
	}
	if result.ImageCount > 0 || service.HasOpenAIWebBackendMeasuredUsage(result) || (service.IsExcelImagesEndpoint(result.UpstreamEndpoint) && result.BillableFailure && result.ResponsesFinalUsageCaptured) {
		return ""
	}
	if result.UpstreamError {
		if result.StreamEndReason == service.OpenAIImageStreamEndReasonUpstreamIncomplete {
			return "upstream_incomplete"
		}
		return "upstream_error"
	}
	if result.StreamIncomplete || !result.StreamCompleted {
		switch result.StreamEndReason {
		case service.OpenAIImageStreamEndReasonClientDisconnected:
			return "client_disconnected"
		case service.OpenAIImageStreamEndReasonUpstreamIncomplete:
			return "upstream_incomplete"
		case service.OpenAIImageStreamEndReasonUpstreamError:
			return "upstream_error"
		default:
			return "stream_incomplete"
		}
	}
	return ""
}

func responsesImageRouteNoBillingLogName(reason string) string {
	switch reason {
	case "client_disconnected":
		return "openai.responses.image_route.client_disconnected_no_billing"
	case "upstream_incomplete", "stream_incomplete":
		return "openai.responses.image_route.upstream_incomplete_no_billing"
	case "upstream_error":
		return "openai.responses.image_route.upstream_error_no_billing"
	default:
		return "openai.responses.image_route.upstream_incomplete_no_billing"
	}
}

func markResponsesImageRouteClientDisconnect(c *gin.Context, result *service.OpenAIForwardResult) {
	if c == nil || result == nil || !result.ClientDisconnected {
		return
	}
	detail := fmt.Sprintf("stream_end_reason=%s stream_completed=%v stream_incomplete=%v image_count=%d upstream_error=%v", result.StreamEndReason, result.StreamCompleted, result.StreamIncomplete, result.ImageCount, result.UpstreamError)
	service.SetOpsRequestError(c, 499, "client_closed", "client disconnected before image stream completed", detail)
}

func responsesImageRouteAccountSupportsPlan(plan service.OpenAIImageRoutePlan, account *service.Account) bool {
	if account == nil {
		return false
	}
	if plan.Upstream == service.OpenAIImageProtocolExcel {
		return account.IsBasispointsExcelShadow() && account.SupportsOpenAIEndpointCapability(plan.EndpointCapability) && account.SupportsOpenAIImageCapability(plan.ImagesCapability)
	}
	if account.IsBasispointsExcelShadow() {
		return false
	}
	if account.IsOpenAIFireFly() {
		return plan.Upstream != service.OpenAIImageProtocolImages
	}
	if plan.EndpointCapability != service.OpenAIEndpointCapabilityAny &&
		!account.SupportsOpenAIEndpointCapability(plan.EndpointCapability) {
		return false
	}
	if plan.APIKeyImagesEndpointCapability != service.OpenAIEndpointCapabilityAny &&
		!account.SupportsOpenAIEndpointCapability(plan.APIKeyImagesEndpointCapability) {
		return false
	}
	return account.SupportsOpenAIImageCapability(plan.ImagesCapability)
}

func (h *OpenAIGatewayHandler) selectResponsesImageRouteCandidateAccount(
	c *gin.Context,
	apiKey *service.APIKey,
	task *service.OpenAIImageTask,
	plans []service.OpenAIImageRoutePlan,
	fireFlyConstraint service.FireFlyImageConstraintResult,
	sessionHash string,
	routeExcludedAccountIDs map[service.OpenAIImageProtocol]map[int64]struct{},
	channelModels ...string,
) (*service.AccountSelectionResult, service.OpenAIAccountScheduleDecision, service.OpenAIImageRoutePlan, error) {
	requestModel := strings.TrimSpace(task.RequestModel)
	if requestModel == "" {
		requestModel = task.Model
	}
	mappedModel := ""
	if len(channelModels) > 0 {
		mappedModel = channelModels[0]
	}
	requirements := service.NewOpenAIImageSchedulingRequirements(task, mappedModel, task.OpenAIImagePreuploadBinding() != nil, routeExcludedAccountIDs)
	return h.gatewayService.SelectAccountWithSchedulerForImageTask(c.Request.Context(), apiKey.GroupID, sessionHash, requestModel, nil, requirements)
}

func responsesImageTaskIs4K(task *service.OpenAIImageTask) bool {
	if task == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(task.SizeTier), "4K") {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(task.Size), "4K") || strings.Contains(strings.ToLower(strings.TrimSpace(task.Size)), "4096")
}

func (h *OpenAIGatewayHandler) responsesImageSelectionClientMessage(c *gin.Context, plan service.OpenAIImageRoutePlan, task *service.OpenAIImageTask, decision service.OpenAIAccountScheduleDecision, err error) string {
	if h.gatewayService.HideGroupNameInErrors(c.Request.Context()) || h.settingService.OpenAIHideGroupNameInErrors(c.Request.Context()) {
		model := ""
		if task != nil {
			model = task.RequestModel
			if model == "" {
				model = task.Model
			}
		}
		message, _, _ := buildNoAvailableAccountsStructuredError(nil, nil, model, decision, err, 0, true)
		return message
	}
	return resolveResponsesImageRouteNoAvailableAccountMessage(plan, task, decision, err)
}

func resolveResponsesImageRouteNoAvailableAccountMessage(plan service.OpenAIImageRoutePlan, task *service.OpenAIImageTask, decision service.OpenAIAccountScheduleDecision, err error) string {
	failureReason, _, typed := service.OpenAIAccountSelectionFailure(err)
	if typed && failureReason == service.OpenAISelectionFailureReasonChannelModelRestricted {
		if msg := service.ChannelModelRestrictionClientMessage(err); strings.TrimSpace(msg) != "" {
			return msg
		}
		if detail := strings.TrimSpace(decision.FailureDetail); detail != "" {
			return detail
		}
	}
	if typed && failureReason == "all_candidates_busy" {
		return "All compatible image accounts are busy; retry shortly or increase account concurrency."
	}
	if plan.SelectorKind == service.OpenAIImageAccountSelectorEndpoint && plan.ImagesCapability == service.OpenAIImagesCapabilityNative && responsesImageTaskIs4K(task) {
		return "No available OpenAI API key or paid OpenAI OAuth account supports 4K image generation on /v1/responses."
	}
	if plan.SelectorKind == service.OpenAIImageAccountSelectorEndpoint {
		if msg := openAIResponsesEndpointCapabilityClientMessage(err, plan.EndpointCapability); msg != "" {
			return msg
		}
	}
	return "No available compatible accounts"
}

func (h *OpenAIGatewayHandler) recordResponsesImageRouteSuccess(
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
	clientDisconnected := result.ClientDisconnect || result.ClientDisconnected || failoverClientGone(c)
	hasReliableUsage := responsesImageRouteHasReliableUsage(result)
	if clientDisconnected && !hasReliableUsage {
		return
	}
	if service.IsOpenAIWebBackendImageEndpoint(result.UpstreamEndpoint) && !hasReliableUsage {
		return
	}

	requestCtx := c.Request.Context()
	userAgent := c.GetHeader("User-Agent")
	clientIP := ip.GetClientIP(c)
	requestPayloadHash := service.HashUsageRequestPayload(body)
	inboundEndpoint := GetInboundEndpoint(c)
	usageUpstreamEndpoint := resolveOpenAIImagesUsageUpstreamEndpoint(c, account.Platform, result)
	quotaPlatform := service.QuotaPlatform(requestCtx, apiKey)
	sessionID := service.ExtractClientSessionID(c)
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
			ChannelUsageFields: service.BuildOpenAIResponsesImageRouteUsageFields(ctx, h.gatewayService, channelMapping, reqModel, account, result),
		}); err != nil {
			logger.L().With(
				zap.String("component", "handler.openai_gateway.responses_image_route"),
				zap.Int64("user_id", subject.UserID),
				zap.Int64("api_key_id", apiKey.ID),
				zap.Any("group_id", apiKey.GroupID),
				zap.String("model", reqModel),
				zap.Int64("account_id", account.ID),
			).Error("openai.responses.image_route.record_usage_failed", zap.Error(err))
		}
	}
	if clientDisconnected && result.ImageCount == 0 && hasReliableUsage {
		h.submitMandatoryUsageRecordTask(requestCtx, recordTask)
		return
	}
	h.submitOpenAIUsageRecordTask(requestCtx, result, recordTask)
}

func (h *OpenAIGatewayHandler) responsesImageRouteKeepaliveEnabled(ctx context.Context) bool {
	if h == nil || h.gatewayService == nil {
		return true
	}
	return h.gatewayService.OpenAIImageStreamKeepaliveEnabled(ctx)
}

func beginResponsesImageRouteStream(c *gin.Context, task *service.OpenAIImageTask, upstream service.OpenAIImageProtocol, streamStarted *bool, sendKeepalive bool) error {
	if c == nil || c.Writer == nil || task == nil || !task.Stream || streamStarted == nil || *streamStarted {
		return nil
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	if sendKeepalive {
		if _, err := c.Writer.Write([]byte(string(SSEPingFormatComment))); err != nil {
			return err
		}
	}
	*streamStarted = true
	c.Writer.Flush()
	return nil
}

func openAIResponsesImageRouteHasSemanticProgress(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	progressWriter := service.OpenAIResponsesImageProgressWriterFromContext(c.Request.Context())
	return progressWriter != nil && progressWriter.HasSemanticOutput()
}

func streamStartedValue(streamStarted *bool) bool {
	return streamStarted != nil && *streamStarted
}

func openAIImageClientFacingUpstreamError(err error) (message string, status int, errType string, code string, headers http.Header, ok bool) {
	if err == nil {
		return "", 0, "", "", nil, false
	}
	if terminalErr, terminal := service.FireFlyImageSubmitTerminalErrorDetail(err); terminal {
		message = strings.TrimSpace(terminalErr.FireFlyImageTerminalClientMessage())
		if message == "" {
			message = "Upstream request failed"
		}
		status = terminalErr.FireFlyImageTerminalStatusCode()
		if status <= 0 {
			status = http.StatusBadGateway
		}
		errType = "upstream_error"
		var imageUpstreamErr *service.OpenAIImagesUpstreamError
		if cause := terminalErr.FireFlyImageTerminalCause(); errors.As(cause, &imageUpstreamErr) && imageUpstreamErr != nil {
			errType = strings.TrimSpace(imageUpstreamErr.ErrorType)
			if errType == "" {
				errType = strings.TrimSpace(imageUpstreamErr.Code)
			}
			if errType == "" {
				errType = "upstream_error"
			}
			code = imageUpstreamErr.ClientErrorCode()
		}
		return message, status, errType, code, terminalErr.FireFlyImageTerminalResponseHeaders(), true
	}
	var imageUpstreamErr *service.OpenAIImagesUpstreamError
	if errors.As(err, &imageUpstreamErr) && imageUpstreamErr != nil {
		message = strings.TrimSpace(imageUpstreamErr.Message)
		if message == "" {
			message = strings.TrimSpace(imageUpstreamErr.Code)
		}
		if message == "" {
			message = strings.TrimSpace(imageUpstreamErr.ErrorType)
		}
		if message == "" {
			return "", 0, "", "", nil, false
		}
		status = imageUpstreamErr.StatusCode
		if status < http.StatusBadRequest || status >= http.StatusInternalServerError {
			status = http.StatusBadGateway
		}
		errType = strings.TrimSpace(imageUpstreamErr.ErrorType)
		if errType == "" {
			errType = strings.TrimSpace(imageUpstreamErr.Code)
		}
		if errType == "" {
			errType = "upstream_error"
		}
		code = imageUpstreamErr.ClientErrorCode()
		return message, status, errType, code, imageUpstreamErr.ResponseHeaders, true
	}
	if upstreamMsg, upstreamStatus, ok := service.ExtractOpenAIImageUpstreamClientErrorDetail(err); ok {
		return upstreamMsg, upstreamStatus, "invalid_request_error", "", nil, true
	}
	return "", 0, "", "", nil, false
}

func copyOpenAIImageTerminalResponseHeaders(c *gin.Context, header http.Header) {
	if c == nil || c.Writer == nil || len(header) == 0 {
		return
	}
	for _, name := range []string{"Retry-After", "X-Request-Id", "Request-Id"} {
		values := header.Values(name)
		if len(values) == 0 {
			continue
		}
		c.Writer.Header().Del(name)
		for _, value := range values {
			value = strings.TrimSpace(value)
			if value == "" || strings.ContainsAny(value, "\r\n") {
				continue
			}
			c.Writer.Header().Add(name, value)
		}
	}
}

// handleOpenAIImageLocalError terminates local preparation failures before any
// account scheduling or failover attribution. Cancellation has no response body.
func (h *OpenAIGatewayHandler) handleOpenAIImageLocalError(c *gin.Context, err error, streamStarted bool) bool {
	if errors.Is(err, context.Canceled) {
		return true
	}
	if message, ok := service.OpenAIImageSizeRequestErrorDetail(err); ok {
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
		h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", message, streamStarted)
		return true
	}
	var localErr *service.OpenAIImagesTextRenderError
	if !errors.As(err, &localErr) {
		return false
	}
	h.handleStreamingAwareErrorWithCode(c, localErr.StatusCode, localErr.ErrorType, localErr.Code, localErr.Message, streamStarted, false)
	return true
}

const excelImageSafetyViolationOutputKey = "excel_image_safety_violation_output"

// bindExcelImageSafetyViolation scopes the wire-only override to one terminal
// error output, so account retries and Ops attribution retain upstream fields.
func bindExcelImageSafetyViolation(c *gin.Context, err error) func() {
	var upstreamErr *service.OpenAIImagesUpstreamError
	if c == nil || !errors.As(err, &upstreamErr) || upstreamErr == nil || !upstreamErr.ExcelSafetyViolation {
		return func() {}
	}
	previous := c.GetBool(excelImageSafetyViolationOutputKey)
	c.Set(excelImageSafetyViolationOutputKey, true)
	return func() { c.Set(excelImageSafetyViolationOutputKey, previous) }
}

func applyExcelImageSafetyErrorFields(c *gin.Context, errorObj gin.H) {
	if c.GetBool(excelImageSafetyViolationOutputKey) {
		errorObj["type"] = "image_generation_user_error"
		errorObj["code"] = "content_policy_violation"
	}
}

func (h *OpenAIGatewayHandler) handleOpenAIImageClientFacingError(c *gin.Context, err error, streamStarted bool, fireFlyResponsesPath ...bool) bool {
	if c == nil || c.Writer == nil || service.IsResponseCommitted(c) {
		return false
	}
	defer bindExcelImageSafetyViolation(c, err)()
	upstreamMsg, upstreamStatus, upstreamErrType, upstreamCode, upstreamHeaders, ok := openAIImageClientFacingUpstreamError(err)
	if !ok {
		return false
	}
	copyOpenAIImageTerminalResponseHeaders(c, upstreamHeaders)
	service.SetOpsUpstreamError(c, upstreamStatus, upstreamMsg, err.Error())
	if streamStarted {
		fireFlyErrorWithCode := len(fireFlyResponsesPath) > 0 && fireFlyResponsesPath[0] && upstreamCode != ""
		if fireFlyErrorWithCode && inboundIsResponses(c) {
			service.MarkOpsStreamError(c, upstreamErrType, upstreamMsg, upstreamStatus)
			if writeResponsesFailedSSEWithCode(c, upstreamErrType, upstreamCode, upstreamMsg) {
				return true
			}
		}
		if fireFlyErrorWithCode {
			h.handleStreamingAwareErrorWithCode(c, upstreamStatus, upstreamErrType, upstreamCode, upstreamMsg, true, false)
		} else {
			h.handleStreamingAwareError(c, upstreamStatus, upstreamErrType, upstreamMsg, true)
		}
		return true
	}
	var imageUpstreamErr *service.OpenAIImagesUpstreamError
	if terminalErr, terminal := service.FireFlyImageSubmitTerminalErrorDetail(err); terminal {
		_ = errors.As(terminalErr.FireFlyImageTerminalCause(), &imageUpstreamErr)
	} else {
		_ = errors.As(err, &imageUpstreamErr)
	}
	if imageUpstreamErr != nil || upstreamCode != "" {
		errorObj := gin.H{
			"type":    upstreamErrType,
			"message": upstreamMsg,
		}
		if upstreamCode != "" {
			errorObj["code"] = upstreamCode
		}
		if imageUpstreamErr != nil {
			if param := strings.TrimSpace(imageUpstreamErr.Param); param != "" {
				errorObj["param"] = param
			}
		}
		applyExcelImageSafetyErrorFields(c, errorObj)
		c.JSON(upstreamStatus, gin.H{"error": errorObj})
		return true
	}
	h.handleStreamingAwareError(c, upstreamStatus, upstreamErrType, upstreamMsg, false)
	return true
}

func resolveOpenAIImageUpstreamLabel(upstream service.OpenAIImageProtocol) string {
	switch upstream {
	case service.OpenAIImageProtocolBackend:
		return "/backend-api/f/conversation"
	case service.OpenAIImageProtocolResponses:
		return "/v1/responses"
	case service.OpenAIImageProtocolImages:
		return "/v1/images/generations"
	default:
		return string(upstream)
	}
}
