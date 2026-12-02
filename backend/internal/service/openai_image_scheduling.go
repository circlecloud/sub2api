package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// OpenAIImageSchedulingRequirements keeps the canonical request separate from
// account-local protocol adaptation. Evaluating a route never acquires resources.
type OpenAIImageSchedulingRequirements struct {
	Task               *OpenAIImageTask
	ChannelMappedModel string
	ForceBackend       bool
	ExcludedRoutes     map[OpenAIImageProtocol]map[int64]struct{}
	constraint         FireFlyImageConstraintResult
}

type openAIImageSchedulingContextKey struct{}

func NewOpenAIImageSchedulingRequirements(task *OpenAIImageTask, mappedModel string, forceBackend bool, excluded map[OpenAIImageProtocol]map[int64]struct{}) *OpenAIImageSchedulingRequirements {
	return &OpenAIImageSchedulingRequirements{Task: task, ChannelMappedModel: mappedModel, ForceBackend: forceBackend, ExcludedRoutes: excluded, constraint: ComputeFireFlyImageConstraintsForTask(task)}
}

func imageSchedulingRequirements(ctx context.Context) *OpenAIImageSchedulingRequirements {
	if ctx == nil {
		return nil
	}
	requirements, _ := ctx.Value(openAIImageSchedulingContextKey{}).(*OpenAIImageSchedulingRequirements)
	return requirements
}

// EvaluateOpenAIImageAccount uses the same planner and adapters as execution.
// Preferences apply within one account only, never between account priorities.
func EvaluateOpenAIImageAccount(requirements *OpenAIImageSchedulingRequirements, account *Account) (OpenAIImageRoutePlan, string) {
	return evaluateOpenAIImageAccount(requirements, account, nil)
}

func evaluateOpenAIImageAccount(requirements *OpenAIImageSchedulingRequirements, account *Account, record func(OpenAIImageRouteDiagnostic)) (OpenAIImageRoutePlan, string) {
	if requirements == nil || requirements.Task == nil || account == nil {
		return OpenAIImageRoutePlan{}, "image_request_missing"
	}
	task := cloneOpenAIImageTask(requirements.Task)
	if mapped := strings.TrimSpace(requirements.ChannelMappedModel); mapped != "" && !openAIImageTaskUsesSeparateToolModel(task) {
		task.RequestModel = mapped
	}
	bound := task.OpenAIImagePreuploadBinding()
	if bound != nil && bound.AccountID != account.ID {
		return OpenAIImageRoutePlan{}, "image_bound_account_mismatch"
	}
	forceBackend := requirements.ForceBackend || bound != nil || task.Downstream == OpenAIImageProtocolBackend
	if forceBackend && (!account.IsOpenAIOAuth() || account.IsOpenAIFireFly() || account.IsBasispointsExcelShadow()) {
		return OpenAIImageRoutePlan{}, "image_backend_required"
	}
	if account.IsOpenAIFireFly() && requirements.constraint.Avoid {
		reason := "image_firefly_constraint"
		switch requirements.constraint.Reason {
		case FireFlyImageConstraintReasonTextFilesExceed30KB, FireFlyImageConstraintReasonNonTextFile, FireFlyImageConstraintReasonUnknownFile, FireFlyImageConstraintReasonPromptExceeds32000:
			reason = "image_firefly_" + string(requirements.constraint.Reason)
		}
		if record != nil {
			record(OpenAIImageRouteDiagnostic{Protocol: OpenAIImageProtocolFireFly, Reason: reason})
		}
		return OpenAIImageRoutePlan{}, reason
	}
	if isOpenAIBackendImageRouteAccount(account) {
		prepared, err := prepareOpenAIImageBackendRoutePlanTask(task)
		if err != nil {
			return OpenAIImageRoutePlan{}, "image_backend_parameters"
		}
		task = prepared
	}
	input := OpenAIImageRoutePlanInput{Task: task, Account: account, ForceBackend: forceBackend, FireFlyConstraint: &requirements.constraint}
	// An OAuth account's explicit backend route is an account-local preference.
	if task.Downstream == OpenAIImageProtocolResponses && account.IsOpenAIOAuth() && account.ResolveOpenAIWebBackendRoute() == OpenAIWebBackendRoute {
		input.ForceBackend = true
	}
	inputs := []OpenAIImageRoutePlanInput{input}
	if task.Downstream == OpenAIImageProtocolResponses && !forceBackend && account.IsOpenAIApiKey() && !account.IsBasispointsExcelShadow() {
		fallback := input
		fallback.ForceBackend = false
		fallback.ResponsesImagesFallback = true
		inputs = append(inputs, fallback)
	}
	reason := "image_route_incompatible"
	var sizePolicyRejected, sizeInvalidRejected bool
	var rejectedSizePlan OpenAIImageRoutePlan
	for _, candidate := range inputs {
		plan, err := PlanOpenAIImageRoute(candidate)
		if err != nil {
			reason = imageRouteRejectionReason(err)
			protocol := task.Downstream
			switch {
			case account.IsBasispointsExcelShadow():
				protocol = OpenAIImageProtocolExcel
			case account.IsOpenAIFireFly():
				protocol = OpenAIImageProtocolFireFly
			case candidate.ForceBackend:
				protocol = OpenAIImageProtocolBackend
			case candidate.ResponsesImagesFallback:
				protocol = OpenAIImageProtocolImages
			}
			if record != nil {
				record(OpenAIImageRouteDiagnostic{Protocol: protocol, Reason: reason})
			}
			continue
		}
		if forceBackend && plan.Upstream != OpenAIImageProtocolBackend {
			reason = "image_backend_required"
			continue
		}
		if _, excluded := requirements.ExcludedRoutes[plan.Upstream][account.ID]; excluded {
			reason = "image_protocol_excluded"
			if record != nil {
				record(OpenAIImageRouteDiagnostic{Protocol: plan.Upstream, Capability: plan.EndpointCapability, Reason: reason})
			}
			continue
		}
		if plan.Upstream == OpenAIImageProtocolBackend {
			if _, err := PrepareOpenAIImageBackendRouteTask(task); err != nil {
				reason = "image_backend_parameters"
				continue
			}
		}
		if plan.Upstream == OpenAIImageProtocolImages && account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedream) {
			if _, _, err := buildSeedreamImagesBody(task, task.ToImagesRequest(), account.GetMappedModel(resolveOpenAIImageTaskRequestModel(task))); err != nil {
				reason = "image_seedream_parameters"
				continue
			}
		}
		resolved, requestTier, sizeErr := resolveOpenAIImageRouteSize(account, task, plan, requirements.Task.imageInputSize())
		if sizeErr == nil {
			sizeErr = validateOpenAIImageSizePolicy(account, requestTier, resolved.ImageGenerationSizeTier)
		}
		if sizeErr != nil {
			reason = "image_size_invalid"
			rejectedSizePlan = resolved
			if IsOpenAIImageSizePolicyRejection(sizeErr) {
				reason = openAIImageSizeTierUnsupportedReason
				sizePolicyRejected = true
			} else if strings.Contains(sizeErr.Error(), "internal image route") {
				reason = "image_size_profile_missing"
			} else {
				sizeInvalidRejected = true
			}
			if record != nil {
				stage := "route_size"
				if policyErr, ok := sizeErr.(*openAIImageSizePolicyError); ok {
					stage = policyErr.stage
				}
				record(OpenAIImageRouteDiagnostic{Protocol: plan.Upstream, Capability: plan.EndpointCapability, Reason: reason, RequestSizeTier: requestTier, GenerationSizeTier: resolved.ImageGenerationSizeTier, GenerationSizeKnown: resolved.ImageGenerationSizeTier != "", SizeProfile: resolved.ImageSizeProfile, SizeStage: stage})
			}
			continue
		}
		plan = resolved
		if record != nil {
			record(OpenAIImageRouteDiagnostic{Protocol: plan.Upstream, Capability: plan.EndpointCapability, RequestSizeTier: requestTier, GenerationSizeTier: plan.ImageGenerationSizeTier, GenerationSizeKnown: plan.ImageGenerationSizeTier != "", SizeProfile: plan.ImageSizeProfile})
		}
		return plan, ""
	}
	if sizePolicyRejected {
		return rejectedSizePlan, openAIImageSizeTierUnsupportedReason
	}
	if sizeInvalidRejected {
		return rejectedSizePlan, "image_size_invalid"
	}
	return OpenAIImageRoutePlan{}, reason
}

func imageRouteRejectionReason(err error) string {
	message := strings.ToLower(err.Error())
	for _, field := range []string{"partial_images", "output_format", "response_format", "background", "quality", "size", "mask", "preupload", "remote files", "inline images", "reference", "model", "capability"} {
		if strings.Contains(message, field) {
			return "image_" + strings.ReplaceAll(field, " ", "_") + "_incompatible"
		}
	}
	return "image_route_incompatible"
}

// SelectAccountWithSchedulerForImageTask puts each compatible account in the
// scheduler once, and returns the plan bound to the final fresh account snapshot.
func (s *OpenAIGatewayService) SelectAccountWithSchedulerForImageTask(ctx context.Context, groupID *int64, sessionHash, requestedModel string, excludedIDs map[int64]struct{}, requirements *OpenAIImageSchedulingRequirements) (*AccountSelectionResult, OpenAIAccountScheduleDecision, OpenAIImageRoutePlan, error) {
	if requirements == nil || requirements.Task == nil {
		return nil, OpenAIAccountScheduleDecision{}, OpenAIImageRoutePlan{}, fmt.Errorf("image scheduling requirements are required")
	}
	ctx = PrepareOpenAIImageSizeRouting(ctx, requirements.Task)
	ctx = context.WithValue(ctx, openAIImageSchedulingContextKey{}, requirements)
	ctx = WithExcelImageAdmissionTask(ctx, requirements.Task)
	localExcluded := cloneExcludedAccountIDs(excludedIDs)
	var lastDecision OpenAIAccountScheduleDecision
	for scan := 0; scan < openAIAccountSelectionProbeLimit; scan++ {
		var selection *AccountSelectionResult
		var decision OpenAIAccountScheduleDecision
		var err error
		if binding := requirements.Task.OpenAIImagePreuploadBinding(); binding != nil {
			if _, excluded := localExcluded[binding.AccountID]; excluded {
				return nil, lastDecision, OpenAIImageRoutePlan{}, withOpenAIAccountSelectionDecision(ErrNoAvailableAccounts, lastDecision)
			}
			selection, decision, err = s.SelectForcedOpenAIImageAccount(ctx, groupID, binding.AccountID)
		} else {
			selection, decision, err = s.selectAccountWithSchedulerForImageRoute(ctx, groupID, "", sessionHash, requestedModel, localExcluded, OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityAny, OpenAIImagesCapabilityBasic, "", false, PlatformOpenAI, false)
		}
		if err != nil || selection == nil || selection.Account == nil {
			return selection, decision, OpenAIImageRoutePlan{}, s.classifyOpenAIImageTaskSelectionError(ctx, groupID, requestedModel, requirements, err)
		}
		plan, reason := EvaluateOpenAIImageAccount(requirements, selection.Account)
		if reason != "" {
			releaseOpenAIAccountSelection(selection)
			decision.setFailure(reason, reason)
			lastDecision = decision
			localExcluded = addExcludedAccountID(localExcluded, selection.Account.ID)
			continue
		}
		RecordOpenAIImageSchedulingAttempt(ctx, selection.Account, plan, "selected")
		if selection.WaitPlan != nil {
			RecordOpenAIImageSchedulingAttempt(ctx, selection.Account, plan, "waiting")
		}
		return selection, decision, plan, nil
	}
	selectErr := withOpenAIAccountSelectionDecision(ErrNoAvailableAccounts, lastDecision)
	return nil, lastDecision, OpenAIImageRoutePlan{}, s.classifyOpenAIImageTaskSelectionError(ctx, groupID, requestedModel, requirements, selectErr)
}

func (s *OpenAIGatewayService) classifyOpenAIImageTaskSelectionError(ctx context.Context, groupID *int64, requestedModel string, requirements *OpenAIImageSchedulingRequirements, err error) error {
	if _, classified := OpenAIImageSizeRequestErrorDetail(err); classified {
		return err
	}
	if !errors.Is(err, ErrNoAvailableAccounts) || requirements == nil || requirements.Task == nil || requirements.Task.OpenAIImagePreuploadBinding() != nil {
		return err
	}
	if mapped := strings.TrimSpace(requirements.ChannelMappedModel); mapped != "" && !openAIImageTaskUsesSeparateToolModel(requirements.Task) {
		requestedModel = mapped
	}
	if tier, rejected := s.OpenAIImageSizeTierUnsupported(ctx, groupID, requestedModel, requirements.Task.imageInputSize(), OpenAIEndpointCapabilityAny, OpenAIImagesCapabilityBasic); rejected {
		return &OpenAIImageSizeRequestError{Size: requirements.Task.imageInputSize(), Tier: tier}
	}
	return err
}

// Each priority tier shares the existing load/fairness and bounded wait machinery.
// Ordinary affinity is considered only after higher-priority tiers were attempted.
func (s *defaultOpenAIAccountScheduler) selectImagePriorityPools(ctx context.Context, req OpenAIAccountScheduleRequest, filtered []*Account, loadMap map[int64]*AccountLoadInfo, budget *openAISelectionProbeBudget, stats openAISelectionFilterStats, allowWaitPlan bool) (*AccountSelectionResult, int, int, float64, openAISelectFailureInfo, error) {
	budget.enableLimit()
	sorted := append([]*Account(nil), filtered...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return openAIAccountSchedulingPriority(sorted[i]) < openAIAccountSchedulingPriority(sorted[j])
	})
	req.SubscriptionPriority = false
	// Image priority owns ordering, while session capacity keeps its admission mode.
	req.imageSessionSchedulingMode = req.SessionSchedulingMode
	req.SessionSchedulingMode = OpenAISchedulingDefault
	var attempts []openAIAccountLoadSelectionAttempt
	for start := 0; start < len(sorted); {
		end := start + 1
		for end < len(sorted) && openAIAccountSchedulingPriority(sorted[end]) == openAIAccountSchedulingPriority(sorted[start]) {
			end++
		}
		tier := sorted[start:end]
		attempt := s.trySelectByLoadBalancePool(ctx, req, tier, loadMap, budget, allowWaitPlan)
		if attempt.err != nil {
			return nil, len(filtered), attempt.topK, attempt.loadSkew, openAISelectFailureInfoFromError(attempt.err), attempt.err
		}
		if attempt.result != nil {
			return attempt.result, len(filtered), attempt.topK, attempt.loadSkew, openAISelectFailureInfo{}, nil
		}
		attempts = append(attempts, attempt)
		start = end
	}
	for _, attempt := range attempts {
		selection, count, topK, skew, failure, err := s.finishLoadBalanceSelectionFallback(ctx, req, attempt, budget, stats, allowWaitPlan)
		if selection != nil || err != nil {
			return selection, count, topK, skew, failure, err
		}
	}
	return nil, len(filtered), 0, 0, openAISelectFailureInfo{}, noAvailableOpenAISelectionError(req.RequestedModel, false, stats.summary("image_priority_pools"))
}
