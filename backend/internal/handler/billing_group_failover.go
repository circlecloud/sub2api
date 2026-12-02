package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const billingGroupDisplayModelKey = "billing_group_display_model"
const billingGroupImageTaskModelKey = "billing_group_image_task_model"
const billingGroupImageTaskCompositeMappingKey = "billing_group_image_task_composite_mapping"

// A prepared image task can be reused only for its same OpenAI task model.
// Public policy matching and later channel/account wire mapping stay separate.
func billingGroupCanReuseImageTask(c *gin.Context, model, platform string) bool {
	return c != nil && c.Request != nil && c.Request.Method == http.MethodPost &&
		platform == service.PlatformOpenAI && model != "" && c.GetString(billingGroupImageTaskModelKey) == model
}

// Capture the public HTTP model before group switches clear composite routing.
// WebSocket turns explicitly refresh this value with their effective model.
func captureBillingGroupDisplayModel(c *gin.Context, model string) {
	if c == nil {
		return
	}
	if strings.TrimSpace(model) == "" {
		setBillingGroupDisplayModel(c, "")
		return
	}
	if _, exists := c.Get(billingGroupDisplayModelKey); !exists {
		setBillingGroupDisplayModel(c, clientRequestedModel(c, model))
	}
}

func setBillingGroupDisplayModel(c *gin.Context, model string) {
	if c == nil {
		return
	}
	model = strings.TrimSpace(model)
	if model == "" {
		delete(c.Keys, billingGroupDisplayModelKey)
		return
	}
	c.Set(billingGroupDisplayModelKey, model)
}

func advanceAPIKeyToNextBillingGroup(c *gin.Context, apiKey *service.APIKey) (*service.APIKey, *service.UserSubscription, bool) {
	if c == nil || apiKey == nil {
		return apiKey, nil, false
	}
	if apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite && !billingGroupCanRebindRequestModel(c) {
		if upstream, resolved := service.ResolvedUpstreamModelFromContext(c.Request.Context()); resolved {
			if public, known := service.RequestedPublicModelFromContext(c.Request.Context()); known && upstream != public &&
				!billingGroupCanReuseImageTask(c, upstream, effectiveAPIKeyPlatform(c, apiKey)) {
				return apiKey, nil, false
			}
		}
	}
	candidates, ok := middleware2.GetBillingGroupCandidatesFromContext(c)
	if !ok || len(candidates) == 0 {
		return apiKey, nil, false
	}

	currentIndex := -1
	if selection, ok := middleware2.GetBillingGroupSelectionFromContext(c); ok && selection != nil {
		currentIndex = uniqueBillingGroupCandidateIndex(candidates, func(candidate *service.APIKeyGroupSelection) bool {
			return candidate == selection
		})
		if currentIndex < 0 {
			currentIndex = uniqueBillingGroupCandidateIndex(candidates, func(candidate *service.APIKeyGroupSelection) bool {
				return candidate != nil && candidate.Group == selection.Group && candidate.SortOrder == selection.SortOrder
			})
		}
	} else if apiKey.Group != nil {
		currentIndex = uniqueBillingGroupCandidateIndex(candidates, func(candidate *service.APIKeyGroupSelection) bool {
			return candidate != nil && candidate.Group == apiKey.Group
		})
	}
	if currentIndex < 0 && apiKey.GroupID != nil {
		currentIndex = uniqueBillingGroupCandidateIndex(candidates, func(candidate *service.APIKeyGroupSelection) bool {
			return candidate != nil && candidate.Group != nil && candidate.Group.ID == *apiKey.GroupID
		})
	}
	if currentIndex < 0 {
		return apiKey, nil, false
	}

	dispatchPlatform := c.GetString("billing_group_dispatch_platform")
	if dispatchPlatform == "" {
		dispatchPlatform = effectiveAPIKeyPlatform(c, apiKey)
		c.Set("billing_group_dispatch_platform", dispatchPlatform)
	}
	for i := currentIndex + 1; i < len(candidates); i++ {
		candidate := candidates[i]
		if candidate == nil || candidate.Group == nil {
			continue
		}
		if !candidate.Group.IsActive() {
			recordBillingGroupQualificationFailure(c, candidate, service.ErrNoAvailableBillingGroup)
			continue
		}
		if !candidate.Group.IsSubscriptionType() && (apiKey.User == nil || !apiKey.User.CanBindGroup(candidate.Group.ID, candidate.Group.IsExclusive)) {
			recordBillingGroupQualificationFailure(c, candidate, service.ErrGroupNotAllowed)
			continue
		}
		if !billingGroupUsesCurrentDispatch(c, dispatchPlatform, candidate.Group) ||
			(c.GetString(billingGroupImageTaskModelKey) != "" && !billingGroupCanRebindRequestModel(c) && candidate.Group.Platform != service.PlatformComposite && candidate.Group.Platform != service.PlatformOpenAI) {
			if state, ok := middleware2.GetBillingGroupRouteStateFromContext(c); ok && state != nil {
				state.BypassSelection(candidate)
			}
			continue
		}
		if err := middleware2.ValidateBillingGroupEndpoint(c, candidate.Group); err != nil {
			recordBillingGroupQualificationFailure(c, candidate, err)
			continue
		}
		if err := middleware2.ValidateBillingGroupModelAllowlist(c, candidate.Group); err != nil {
			recordBillingGroupQualificationFailure(c, candidate, err)
			continue
		}
		decision, compositeErr := resolveBillingGroupCompositeCandidate(c, candidate.Group, dispatchPlatform)
		if errors.Is(compositeErr, errBillingGroupDispatchBypass) {
			if state, ok := middleware2.GetBillingGroupRouteStateFromContext(c); ok && state != nil {
				state.BypassSelection(candidate)
			}
			continue
		}
		if compositeErr != nil {
			if billingGroupQualificationFailure(compositeErr, &candidate.Group.ID) {
				recordBillingGroupQualificationFailure(c, candidate, compositeErr)
				continue
			}
			c.Set(billingGroupValidationFailureKey, compositeErr)
			c.Set(billingGroupUseUpstreamFailureKey, false)
			return apiKey, nil, false
		}
		refreshed, err := candidate.Refresh(c.Request.Context(), apiKey.User)
		if err != nil {
			if billingGroupQualificationFailure(err, &candidate.Group.ID) {
				recordBillingGroupQualificationFailure(c, candidate, err)
				continue
			}
			c.Set(billingGroupValidationFailureKey, err)
			c.Set(billingGroupUseUpstreamFailureKey, false)
			return apiKey, nil, false
		}
		candidate = refreshed
		candidates[i] = candidate
		nextKey := cloneAPIKeyForBillingGroup(apiKey, candidate.Group)
		if nextKey == nil {
			return apiKey, nil, false
		}
		applyBillingGroupContext(c, nextKey, candidate)
		if candidate.Group.Platform == service.PlatformComposite {
			enableCompositePlatformAdmission(c)
		}
		if decision.Matched {
			c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), decision))
		}
		return nextKey, candidate.Subscription, true
	}

	return apiKey, nil, false
}

var errBillingGroupDispatchBypass = errors.New("billing group requires another protocol handler")

type billingGroupRequestValidationError struct {
	status  int
	code    string
	message string
	cause   error
}

func (e *billingGroupRequestValidationError) Error() string { return e.message }
func (e *billingGroupRequestValidationError) Unwrap() error { return e.cause }

// Only a policy rejection attributed to this candidate is retry authority.
// Keep the policy cause available for the terminal permission-error response.
type billingGroupImagePolicyError struct {
	groupID int64
	cause   error
}

func (e *billingGroupImagePolicyError) Error() string { return e.cause.Error() }
func (e *billingGroupImagePolicyError) Unwrap() error { return e.cause }
func (e *billingGroupImagePolicyError) Is(target error) bool {
	return target == service.ErrGroupRequestNotSupported
}

func resolveBillingGroupCompositeCandidate(c *gin.Context, group *service.Group, dispatchPlatform string) (service.CompositeRouteDecision, error) {
	var decision service.CompositeRouteDecision
	if c == nil || c.Request == nil || group == nil || group.Platform != service.PlatformComposite || middleware2.HasForcePlatform(c) {
		return decision, nil
	}
	model, captured := middleware2.GetBillingGroupRequestModel(c)
	if !captured {
		model = c.GetString(billingGroupDisplayModelKey)
	}
	if model == "" {
		return decision, nil
	}
	endpoint := c.GetString(middleware2.BillingGroupCompositeEndpointKey)
	if endpoint == "" {
		path := c.Request.URL.Path
		switch {
		case strings.Contains(path, "/v1beta/"):
			endpoint = service.CompositeRouteEndpointGemini
		case strings.Contains(path, "/embeddings"):
			endpoint = service.CompositeRouteEndpointEmbeddings
		case strings.Contains(path, "/images/"):
			endpoint = service.CompositeRouteEndpointImages
		case strings.Contains(path, "/chat/completions"):
			endpoint = service.CompositeRouteEndpointChatCompletions
		case strings.Contains(path, "/messages/count_tokens"):
			endpoint = service.CompositeRouteEndpointCountTokens
		case strings.Contains(path, "/messages"):
			endpoint = service.CompositeRouteEndpointMessages
		default:
			endpoint = service.CompositeRouteEndpointResponses
		}
	}
	value, _ := c.Get(middleware2.BillingGroupCompositeResolverKey)
	resolver, _ := value.(*service.CompositeRouteResolver)
	if resolver == nil {
		resolver = service.NewCompositeRouteResolver(nil)
	}
	resolved, err := resolver.Resolve(c.Request.Context(), group.ID, model, endpoint)
	if state := compositePlatformState(c); state != nil && state.active {
		var compatible []service.CompositeRouteDecision
		compatible, err = compositePlatformCandidates(c.Request.Context(), resolver, group.ID, state.model, state.endpoint)
		if err == nil && len(compatible) > 0 {
			resolved = compatible[0]
		} else if err == nil && resolved.Matched {
			return decision, service.ErrGroupEndpointNotSupported
		}
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return decision, err
		}
		return decision, &billingGroupRequestValidationError{status: http.StatusInternalServerError, code: "server_error", message: "Failed to resolve composite model route", cause: err}
	}
	if resolved.OAuthAmbiguous() {
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
		return decision, &billingGroupRequestValidationError{status: http.StatusBadRequest, code: "invalid_request_error", message: resolved.AmbiguousMessage()}
	}
	if !resolved.Matched {
		// Unknown aliases and ambiguous ownership are not a capability diagnosis.
		return decision, errBillingGroupDispatchBypass
	}
	if taskModel := c.GetString(billingGroupImageTaskModelKey); taskModel != "" && !billingGroupCanRebindRequestModel(c) {
		if resolved.UpstreamModel != taskModel {
			// Prepared image tasks retain their target even on endpoints that can
			// otherwise rebuild text requests for another group's public alias.
			return decision, errBillingGroupDispatchBypass
		}
		if resolved.TargetPlatform != service.PlatformOpenAI {
			return decision, service.ErrGroupEndpointNotSupported
		}
	}
	if resolved.UpstreamModel != model && !billingGroupCanRebindRequestModel(c) &&
		!billingGroupCanReuseImageTask(c, resolved.UpstreamModel, resolved.TargetPlatform) {
		// Preserve existing frame/task/resource replay boundaries when this
		// handler cannot rebuild a mapped request for the selected group.
		return decision, errBillingGroupDispatchBypass
	}
	switch endpoint {
	case service.CompositeRouteEndpointGemini:
		if resolved.TargetPlatform != service.PlatformGemini && resolved.TargetPlatform != service.PlatformAntigravity {
			return decision, service.ErrGroupEndpointNotSupported
		}
	case service.CompositeRouteEndpointEmbeddings, service.CompositeRouteEndpointImages:
		if resolved.TargetPlatform != service.PlatformOpenAI {
			return decision, service.ErrGroupEndpointNotSupported
		}
	default:
		if state := compositePlatformState(c); state != nil && state.active && CompositePlatformDecisionCompatible(state.endpoint, resolved) {
			// This is a Composite candidate, even though its concrete target is
			// represented below as a temporary group for the legacy family check.
			// The safe dispatcher can switch families after the old handler exits.
			break
		}
		if !billingGroupUsesCurrentDispatch(c, dispatchPlatform, &service.Group{Platform: resolved.TargetPlatform}) {
			return decision, errBillingGroupDispatchBypass
		}
	}
	return resolved, nil
}

func billingGroupCanRebindRequestModel(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.Method != http.MethodPost || c.GetBool("billing_group_mapped_task") {
		return false
	}
	path := c.Request.URL.Path
	if strings.HasSuffix(path, "/chat/completions") && c.GetString(billingGroupImageTaskModelKey) != "" {
		// Chat's eligibility callback reuses its already prepared image task.
		return false
	}
	if state := compositePlatformState(c); state != nil && state.active && !state.bound &&
		(strings.HasSuffix(path, "/messages") || strings.HasSuffix(path, "/responses/compact")) {
		return true
	}
	return strings.HasSuffix(path, "/responses") || strings.HasSuffix(path, "/chat/completions") ||
		strings.HasSuffix(path, "/embeddings") || strings.Contains(path, "/v1beta/models/")
}

func rebindBillingGroupRequestModel(c *gin.Context, apiKey *service.APIKey, clientModel string, body []byte) (string, []byte) {
	if model := c.GetString(billingGroupImageTaskModelKey); model != "" && c.GetBool(billingGroupImageTaskCompositeMappingKey) &&
		(apiKey == nil || apiKey.Group == nil || apiKey.Group.Platform != service.PlatformComposite) {
		// Concrete groups reuse the former Composite image target. Ordinary
		// channel aliases still reach their eligibility-stage task rebuilder.
		return model, service.ReplaceModelInBody(body, model)
	}
	model := clientModel
	if original, captured := middleware2.GetBillingGroupRequestModel(c); captured && original != "" {
		model = original
	}
	if apiKey != nil && apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite {
		if upstream, resolved := service.ResolvedUpstreamModelFromContext(c.Request.Context()); resolved && upstream != "" {
			model = upstream
		}
	}
	return model, service.ReplaceModelInBody(body, model)
}

func billingGroupUsesCurrentDispatch(c *gin.Context, currentPlatform string, candidate *service.Group) bool {
	if state := compositePlatformState(c); state != nil && state.active && candidate != nil {
		key, _ := middleware2.GetAPIKeyFromContext(c)
		involved := state.scope != nil || candidate.Platform == service.PlatformComposite || (key != nil && key.Group != nil && key.Group.Platform == service.PlatformComposite) ||
			!billingGroupDispatchFamilyMatches(c, currentPlatform, candidate.Platform)
		if involved {
			if service.StopOpenAICompactSSEKeepaliveCommitted(c) || !compositePlatformReplaySafe(c, false, false, false) {
				return false
			}
			return candidate.Platform == service.PlatformComposite || CompositePlatformDecisionCompatible(state.endpoint, service.CompositeRouteDecision{Matched: true, TargetPlatform: candidate.Platform, UpstreamModel: state.model})
		}
	}
	if c == nil || c.Request == nil || candidate == nil || middleware2.HasForcePlatform(c) || currentPlatform == service.PlatformComposite || candidate.Platform == service.PlatformComposite {
		return true
	}
	return billingGroupDispatchFamilyMatches(c, currentPlatform, candidate.Platform)
}

func billingGroupDispatchFamilyMatches(c *gin.Context, first, second string) bool {
	path := c.Request.URL.Path
	if !strings.HasSuffix(path, "/messages") && !strings.HasSuffix(path, "/chat/completions") && !strings.Contains(path, "/responses") {
		return true
	}
	openAI := func(platform string) bool {
		return domain.UsesOpenAIGateway(platform) || (platform == service.PlatformKiro && !strings.HasSuffix(path, "/messages"))
	}
	return openAI(first) == openAI(second)
}

func uniqueBillingGroupCandidateIndex(candidates []*service.APIKeyGroupSelection, matches func(*service.APIKeyGroupSelection) bool) int {
	if matches == nil {
		return -1
	}
	matchedIndex := -1
	for i, candidate := range candidates {
		if !matches(candidate) {
			continue
		}
		if matchedIndex >= 0 {
			return -1
		}
		matchedIndex = i
	}
	return matchedIndex
}

func cloneAPIKeyForBillingGroup(apiKey *service.APIKey, group *service.Group) *service.APIKey {
	if apiKey == nil || group == nil {
		return nil
	}
	selectedCopy := *apiKey
	if apiKey.User != nil {
		selectedUser := *apiKey.User
		selectedCopy.User = &selectedUser
	}
	if apiKey.GroupID == nil || *apiKey.GroupID != group.ID {
		selectedCopy.BillingSubscriptionCandidates = make([]*service.UserSubscription, 0)
	}
	selectedCopy.Group = group
	selectedCopy.GroupID = &group.ID
	service.SetAPIKeyUserGroupRPMOverride(&selectedCopy, group.ID)
	return &selectedCopy
}

func applyBillingGroupContext(c *gin.Context, apiKey *service.APIKey, selection *service.APIKeyGroupSelection) {
	if c == nil || apiKey == nil || selection == nil || selection.Group == nil {
		return
	}
	apiKey.BillingSubscriptionCandidates = selection.SubscriptionCandidates
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware2.ContextKeyBillingGroupSelection), selection)
	if selection.Subscription != nil {
		c.Set(string(middleware2.ContextKeySubscription), selection.Subscription)
	} else if c.Keys != nil {
		delete(c.Keys, string(middleware2.ContextKeySubscription))
	}

	// A group switch may occur after composite routing has already resolved a
	// target for the previous candidate. Clear that decision before downstream
	// handlers/services resolve the new group's platform.
	ctx := service.ClearCompositeRouteContext(c.Request.Context())
	ctx = context.WithValue(ctx, ctxkey.Group, selection.Group)
	ctx = service.WithCompositeBillingSelection(ctx, selection)
	c.Request = c.Request.WithContext(ctx)
}

func restoreBillingGroupContext(c *gin.Context, apiKey *service.APIKey, subscription *service.UserSubscription, selection *service.APIKeyGroupSelection) {
	if c == nil || apiKey == nil {
		return
	}
	if selection != nil && selection.Group != nil {
		applyBillingGroupContext(c, apiKey, selection)
		if subscription != nil {
			c.Set(string(middleware2.ContextKeySubscription), subscription)
		} else if c.Keys != nil {
			delete(c.Keys, string(middleware2.ContextKeySubscription))
		}
		return
	}
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	if c.Keys != nil {
		delete(c.Keys, string(middleware2.ContextKeyBillingGroupSelection))
	}
	if subscription != nil {
		c.Set(string(middleware2.ContextKeySubscription), subscription)
	} else if c.Keys != nil {
		delete(c.Keys, string(middleware2.ContextKeySubscription))
	}
	if apiKey.Group != nil {
		ctx := context.WithValue(c.Request.Context(), ctxkey.Group, apiKey.Group)
		c.Request = c.Request.WithContext(ctx)
	}
}

func recordCurrentBillingGroupAccountFailure(c *gin.Context, err error, streamStarted bool, forcedAccount bool) bool {
	if c == nil || streamStarted || forcedAccount || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || service.IsKiroAccountQueueLimitError(err) {
		return false
	}
	state, ok := middleware2.GetBillingGroupRouteStateFromContext(c)
	if !ok || state == nil {
		return false
	}
	selection, ok := middleware2.GetBillingGroupSelectionFromContext(c)
	if !ok || selection == nil {
		return false
	}
	if service.IsAPIKeyGroupRequestCompatibilityError(err) {
		return state.RecordSelectionFailureFromError(selection, service.GroupFailurePhaseHandler, err)
	}
	code := service.GroupFailureCodeServiceUnavailable
	message := "服务不可用"
	if errors.Is(err, service.ErrNoAvailableAccounts) || errors.Is(err, service.ErrNoAvailableCompactAccounts) || err == nil {
		code = service.GroupFailureCodeNoAvailableAccounts
		message = "无可用账号"
	}
	return state.RecordSelectionFailure(selection, service.GroupFailurePhaseHandler, code, message, err)
}

func recordCurrentBillingGroupValidationFailure(c *gin.Context, err error) bool {
	if c == nil {
		return false
	}
	selection, _ := middleware2.GetBillingGroupSelectionFromContext(c)
	return recordBillingGroupQualificationFailure(c, selection, err)
}

func recordBillingGroupQualificationFailure(c *gin.Context, selection *service.APIKeyGroupSelection, err error) bool {
	if c == nil || selection == nil || err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var imagePolicyErr *billingGroupImagePolicyError
	if errors.As(err, &imagePolicyErr) && (selection.Group == nil || !billingGroupQualificationFailure(err, &selection.Group.ID)) {
		return false
	}
	state, ok := middleware2.GetBillingGroupRouteStateFromContext(c)
	if !ok || state == nil {
		return false
	}
	if service.IsAPIKeyGroupRequestCompatibilityError(err) {
		return state.RecordSelectionFailureFromError(selection, service.GroupFailurePhaseHandler, err)
	}
	if errors.Is(err, service.ErrGroupNotAllowed) {
		return state.RecordSelectionFailure(selection, service.GroupFailurePhaseHandler, service.GroupFailureCodeNotAllowed, "", err)
	}
	if errors.Is(err, service.ErrNoAvailableBillingGroup) {
		return state.RecordSelectionFailure(selection, service.GroupFailurePhaseHandler, service.GroupFailureCodeDisabled, "", err)
	}
	return state.RecordSelectionFailureFromError(selection, service.GroupFailurePhaseHandler, err)
}

// A previous group's upstream failure is response evidence only. Callers pass
// the current group's failure explicitly, and clear it when the group changes.
const billingGroupUpstreamFailureKey = "billing_group_upstream_failure"
const billingGroupUpstreamPlatformKey = "billing_group_upstream_platform"
const billingGroupValidationFailureKey = "billing_group_validation_failure"
const billingGroupUseUpstreamFailureKey = "billing_group_use_upstream_failure"
const billingGroupLocalFailureKey = "billing_group_local_failure"

func billingGroupSelectionFailoverCause(selectionErr error, currentFailure *service.UpstreamFailoverError) error {
	// A routing result must not turn an explicit account-level stop into a retry.
	if currentFailure != nil && !currentFailure.ShouldRetryNextBillingGroup() {
		return currentFailure
	}
	if currentFailure != nil && isBillingGroupAccountExhaustion(selectionErr) {
		return currentFailure
	}
	return selectionErr
}

// Qualification failures belong to the selected group, not to the request or
// its global identity. Keep the existing funding and compatibility categories;
// the classifier's generic service-unavailable fallback is not retry authority.
func billingGroupQualificationFailure(err error, groupID *int64) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		switch failure := cause.(type) {
		case interface{ Unwrap() []error }, *service.UpstreamFailoverError:
			return false
		case *billingGroupImagePolicyError:
			if failure == nil || failure.groupID <= 0 || groupID == nil || failure.groupID != *groupID || !service.IsReasoningEffortPolicyDenied(failure.cause) {
				return false
			}
		case *service.ChannelModelRestrictionError:
			if failure == nil || groupID == nil || failure.GroupID != *groupID {
				return false
			}
		case *service.OpenAIAccountSelectionError:
			if failure == nil {
				return false
			}
			if !service.IsAPIKeyGroupRequestCompatibilityError(failure) {
				switch failure.Reason {
				case "no_available_accounts", "no_available_compact_accounts", "all_excluded", "all_candidates_filtered", "all_candidates_became_unschedulable":
				default:
					return false
				}
			}
		}
	}
	if errors.Is(err, service.ErrBillingServiceUnavailable) || errors.Is(err, service.ErrUserRPMExceeded) ||
		errors.Is(err, service.ErrAPIKeyRateLimit5hExceeded) || errors.Is(err, service.ErrAPIKeyRateLimit1dExceeded) || errors.Is(err, service.ErrAPIKeyRateLimit7dExceeded) {
		return false
	}
	if service.IsAPIKeyGroupRequestCompatibilityError(err) || errors.Is(err, service.ErrNoAvailableAccounts) || errors.Is(err, service.ErrNoAvailableCompactAccounts) {
		return true
	}
	if groupID != nil && (errors.Is(err, service.ErrGroupNotAllowed) || errors.Is(err, service.ErrNoAvailableBillingGroup)) {
		return true
	}
	code, _ := service.ClassifyAPIKeyGroupFailure(err)
	switch code {
	case service.GroupFailureCodeInsufficientBalance, service.GroupFailureCodeUsageLimitExceeded,
		service.GroupFailureCodeSubscriptionExpired, service.GroupFailureCodeSubscriptionInvalid,
		service.GroupFailureCodeSubscriptionSuspend, service.GroupFailureCodeSubscriptionMissing,
		service.GroupFailureCodeRequestNotSupported:
		return true
	}
	return errors.Is(err, service.ErrGroupRPMExceeded) || errors.Is(err, service.ErrUserPlatformDailyQuotaExhausted) ||
		errors.Is(err, service.ErrUserPlatformWeeklyQuotaExhausted) || errors.Is(err, service.ErrUserPlatformMonthlyQuotaExhausted)
}

func isBillingGroupAccountExhaustion(err error) bool {
	if err == nil {
		return false
	}
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		if _, joined := cause.(interface{ Unwrap() []error }); joined {
			return false
		}
	}
	var failure *service.UpstreamFailoverError
	if errors.As(err, &failure) || service.IsAPIKeyGroupRequestCompatibilityError(err) || service.ChannelModelRestrictionClientMessage(err) != "" {
		return false
	}
	if reason, _, typed := service.OpenAIAccountSelectionFailure(err); typed {
		switch reason {
		case service.OpenAISelectionFailureReasonEndpointIncompatible, service.OpenAISelectionFailureReasonModelUnsupported,
			service.OpenAISelectionFailureReasonChannelModelRestricted, service.OpenAISelectionFailureReasonImageCapabilityMismatch:
			return false
		}
	}
	return errors.Is(err, service.ErrNoAvailableAccounts) || errors.Is(err, service.ErrNoAvailableCompactAccounts)
}

func billingGroupRetainedUpstreamFailure(c *gin.Context) *service.UpstreamFailoverError {
	if c == nil || !c.GetBool(billingGroupUseUpstreamFailureKey) {
		return nil
	}
	value, _ := c.Get(billingGroupUpstreamFailureKey)
	failure, _ := value.(*service.UpstreamFailoverError)
	return failure
}

func billingGroupValidationFailure(c *gin.Context) error {
	if c == nil {
		return nil
	}
	value, _ := c.Get(billingGroupValidationFailureKey)
	err, _ := value.(error)
	return err
}

func tryAdvanceAPIKeyToNextBillingGroup(c *gin.Context, apiKey **service.APIKey, subscription **service.UserSubscription, failure error, streamStarted bool, forcedAccount bool) bool {
	if service.OpenAISiwcRequestSelected(c) {
		return false
	}
	if c == nil || c.Request == nil || apiKey == nil || *apiKey == nil {
		return false
	}
	if state := compositePlatformState(c); state != nil && state.active {
		if state.pending != nil && state.pending.kind == compositePlatformGroupRebind {
			state.pending = nil
		}
		involved := state.scope != nil || ((*apiKey).Group != nil && (*apiKey).Group.Platform == service.PlatformComposite)
		if involved && !compositePlatformReplaySafe(c, streamStarted, forcedAccount, false) {
			return false
		}
	}
	var upstreamFailure *service.UpstreamFailoverError
	qualificationFailure := false
	c.Set(billingGroupLocalFailureKey, false)
	if errors.As(failure, &upstreamFailure) && upstreamFailure != nil {
		c.Set(billingGroupUseUpstreamFailureKey, false)
		c.Set(billingGroupLocalFailureKey, upstreamFailure.Origin != service.GatewayFailureOriginUpstream)
		if upstreamFailure.Origin == service.GatewayFailureOriginUpstream {
			c.Set(billingGroupUpstreamFailureKey, upstreamFailure)
			c.Set(billingGroupUpstreamPlatformKey, effectiveAPIKeyPlatform(c, *apiKey))
			c.Set(billingGroupUseUpstreamFailureKey, true)
		}
		if !upstreamFailure.ShouldRetryNextBillingGroup() {
			return false
		}
	} else {
		qualificationFailure = billingGroupQualificationFailure(failure, (*apiKey).GroupID)
		c.Set(billingGroupUseUpstreamFailureKey, qualificationFailure)
		c.Set(billingGroupLocalFailureKey, !qualificationFailure)
		if !qualificationFailure {
			return false
		}
	}
	if c.Request.Context().Err() != nil || streamStarted || forcedAccount || errors.Is(failure, context.Canceled) || errors.Is(failure, context.DeadlineExceeded) {
		if qualificationFailure {
			c.Set(billingGroupUseUpstreamFailureKey, false)
			c.Set(billingGroupLocalFailureKey, true)
		}
		return false
	}
	if qualificationFailure {
		if isBillingGroupAccountExhaustion(failure) {
			recordCurrentBillingGroupAccountFailure(c, failure, streamStarted, forcedAccount)
		} else {
			recordCurrentBillingGroupValidationFailure(c, failure)
		}
	}
	nextKey, nextSub, switched := advanceAPIKeyToNextBillingGroup(c, *apiKey)
	if !switched {
		return false
	}
	delete(c.Keys, billingGroupValidationFailureKey)
	c.Set(billingGroupLocalFailureKey, false)
	c.Set(billingGroupUseUpstreamFailureKey, false)
	markCompositePlatformGroupRebind(c, *apiKey, nextKey, failure)
	*apiKey = nextKey
	if subscription != nil {
		*subscription = nextSub
	}
	return true
}

type billingGroupAdvanceValidator func(*service.APIKey, *service.UserSubscription) error

func tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c *gin.Context, apiKey **service.APIKey, subscription **service.UserSubscription, validationErr error, streamStarted bool, forcedAccount bool, validator billingGroupAdvanceValidator) bool {
	if apiKey != nil && *apiKey != nil {
		if billingGroupQualificationFailure(validationErr, (*apiKey).GroupID) {
			return tryAdvanceAPIKeyToNextBillingGroupValidated(c, apiKey, subscription, validationErr, streamStarted, forcedAccount, validator)
		}
	}
	// Eligibility and request validation retain their local terminal response.
	if c != nil && validationErr != nil {
		c.Set(billingGroupLocalFailureKey, true)
		c.Set(billingGroupUseUpstreamFailureKey, false)
	}
	return false
}

func tryAdvanceAPIKeyToNextBillingGroupValidated(c *gin.Context, apiKey **service.APIKey, subscription **service.UserSubscription, failure error, streamStarted bool, forcedAccount bool, validator billingGroupAdvanceValidator) bool {
	if c == nil || c.Request == nil || apiKey == nil || *apiKey == nil {
		return false
	}
	originalKey := *apiKey
	var originalSub *service.UserSubscription
	if subscription != nil {
		originalSub = *subscription
	}
	originalSelection, _ := middleware2.GetBillingGroupSelectionFromContext(c)
	originalRequest := c.Request
	originalDispatchPlatform, hadDispatchPlatform := c.Get("billing_group_dispatch_platform")
	var originalScope *compositePlatformScope
	var originalPending *compositePlatformYield
	if state := compositePlatformState(c); state != nil {
		originalScope, originalPending = state.scope, state.pending
	}

	for tryAdvanceAPIKeyToNextBillingGroup(c, apiKey, subscription, failure, streamStarted, forcedAccount) {
		selection, _ := middleware2.GetBillingGroupSelectionFromContext(c)
		if state, ok := middleware2.GetBillingGroupRouteStateFromContext(c); ok && state != nil && state.HasBalanceFailure() &&
			selection != nil && selection.Group != nil && selection.Subscription == nil && !selection.Group.IsSubscriptionType() {
			state.CoverSelectionPayAsYouGoByBalance(selection)
			failure = service.ErrInsufficientBalance
			continue
		}
		var validationErr error
		if validator != nil {
			validationErr = validator(*apiKey, subscriptionValue(subscription))
		}
		if validationErr == nil && !compositePlatformYieldPending(c) {
			validationErr = refreshBillingGroupInflightReservation(c, *apiKey, subscriptionValue(subscription))
		}
		if validationErr == nil {
			return true
		}
		recordCurrentBillingGroupValidationFailure(c, validationErr)
		if billingGroupQualificationFailure(validationErr, (*apiKey).GroupID) {
			failure = validationErr
			continue
		}
		c.Set(billingGroupValidationFailureKey, validationErr)
		c.Set(billingGroupUseUpstreamFailureKey, false)
		break
	}

	if service.IsReasoningEffortPolicyDenied(failure) && billingGroupQualificationFailure(failure, (*apiKey).GroupID) && billingGroupValidationFailure(c) == nil {
		c.Set(billingGroupValidationFailureKey, failure)
		c.Set(billingGroupUseUpstreamFailureKey, false)
	}
	*apiKey = originalKey
	if subscription != nil {
		*subscription = originalSub
	}
	restoreBillingGroupContext(c, originalKey, originalSub, originalSelection)
	c.Request = originalRequest
	if hadDispatchPlatform {
		c.Set("billing_group_dispatch_platform", originalDispatchPlatform)
	} else {
		delete(c.Keys, "billing_group_dispatch_platform")
	}
	if state := compositePlatformState(c); state != nil {
		state.scope, state.pending = originalScope, originalPending
	}
	if state, _ := originalRequest.Context().Value(requestInflightReservationKey{}).(*requestInflightReservation); state != nil {
		// 失败候选可能已归还旧 handler 引用，回滚路由时不能恢复已失效的句柄。
		c.Request = c.Request.WithContext(service.WithInflightReservation(originalRequest.Context(), state.current))
	}
	return false
}

func multiGroupRouteUnavailableDetails(c *gin.Context) (int, string, gin.H, bool) {
	if c == nil || c.GetBool(billingGroupLocalFailureKey) || billingGroupValidationFailure(c) != nil || billingGroupRetainedUpstreamFailure(c) != nil {
		return 0, "", nil, false
	}
	state, ok := middleware2.GetBillingGroupRouteStateFromContext(c)
	if !ok || state == nil || !state.Complete() {
		return 0, "", nil, false
	}
	failures := state.PublicFailures()
	model := c.GetString(billingGroupDisplayModelKey)
	if originalModel, captured := middleware2.GetBillingGroupRequestModel(c); captured {
		model = originalModel
	}
	message := state.SummaryForModel(model)
	if errorType, code := state.ErrorClassification(); errorType != "api_error" {
		service.SetOpsLocalErrorType(c, errorType, code)
	}
	return state.HTTPStatus(), message, gin.H{"group_failures": failures}, true
}

func writeBillingGroupValidationFailure(c *gin.Context, write func(int, string, string, string, gin.H)) bool {
	if failoverClientGone(c) {
		return true
	}
	err := billingGroupValidationFailure(c)
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		if !c.Writer.Written() {
			c.Status(statusClientClosedRequest)
		}
		return true
	}
	status, code, message, reason, metadata, retryAfter := billingErrorDetailsWithMetadata(c.Request, err)
	var requestErr *billingGroupRequestValidationError
	if errors.As(err, &requestErr) {
		status, code, message = requestErr.status, requestErr.code, requestErr.message
	}
	if errors.Is(err, service.ErrGroupRequestNotSupported) {
		status, code, message = http.StatusBadRequest, "invalid_request_error", "Model is not supported by this group"
	}
	var imagePolicyErr *billingGroupImagePolicyError
	if errors.As(err, &imagePolicyErr) && imagePolicyErr != nil && billingGroupQualificationFailure(err, &imagePolicyErr.groupID) {
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)
		status, code, message = http.StatusForbidden, "permission_error", err.Error()
	}
	if retryAfter > 0 {
		c.Header("Retry-After", strconv.Itoa(retryAfter))
	}
	write(status, code, message, reason, metadata)
	return true
}

func (h *GatewayHandler) handleMultiGroupRouteUnavailable(c *gin.Context, streamStarted bool) bool {
	if writeBillingGroupValidationFailure(c, func(status int, code, message, reason string, metadata gin.H) {
		h.handleStreamingAwareErrorWithMetadata(c, status, code, message, reason, metadata, streamStarted)
	}) {
		return true
	}
	if failure := billingGroupRetainedUpstreamFailure(c); failure != nil {
		h.handleFailoverExhausted(c, failure, c.GetString(billingGroupUpstreamPlatformKey), streamStarted)
		return true
	}
	status, message, metadata, ok := multiGroupRouteUnavailableDetails(c)
	if !ok || streamStarted {
		return false
	}
	h.handleStreamingAwareErrorWithMetadata(c, status, "api_error", message, "multi_group_route_unavailable", metadata, false)
	return true
}

func (h *OpenAIGatewayHandler) handleOpenAIMultiGroupRouteUnavailable(c *gin.Context, streamStarted bool) bool {
	if writeBillingGroupValidationFailure(c, func(status int, code, message, reason string, metadata gin.H) {
		h.handleStreamingAwareErrorWithMetadata(c, status, code, message, reason, metadata, streamStarted)
	}) {
		return true
	}
	if failure := billingGroupRetainedUpstreamFailure(c); failure != nil {
		h.handleFailoverExhausted(c, failure, streamStarted)
		return true
	}
	status, message, metadata, ok := multiGroupRouteUnavailableDetails(c)
	if !ok || streamStarted {
		return false
	}
	h.handleStreamingAwareErrorWithMetadata(c, status, "api_error", message, "multi_group_route_unavailable", metadata, false)
	return true
}

func (h *OpenAIGatewayHandler) handleOpenAIResponsesMultiGroupRouteUnavailable(c *gin.Context, streamStarted, requestedStream bool) bool {
	if failoverClientGone(c) {
		return true
	}
	if billingGroupValidationFailure(c) == nil {
		if failure := billingGroupRetainedUpstreamFailure(c); failure != nil {
			h.handleFailoverExhausted(c, failure, shouldEmitOpenAIResponsesFailoverAsSSE(streamStarted, requestedStream, failure))
			return true
		}
	}
	return h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted)
}

func (h *OpenAIGatewayHandler) handleAnthropicMultiGroupRouteUnavailable(c *gin.Context, streamStarted bool) bool {
	if writeBillingGroupValidationFailure(c, func(status int, code, message, reason string, metadata gin.H) {
		h.anthropicStreamingAwareErrorWithMetadata(c, status, code, message, reason, metadata, streamStarted)
	}) {
		return true
	}
	if failure := billingGroupRetainedUpstreamFailure(c); failure != nil {
		h.handleAnthropicFailoverExhausted(c, failure, streamStarted)
		return true
	}
	status, message, metadata, ok := multiGroupRouteUnavailableDetails(c)
	if !ok || streamStarted {
		return false
	}
	h.anthropicStreamingAwareErrorWithMetadata(c, status, "api_error", message, "multi_group_route_unavailable", metadata, false)
	return true
}

func (h *GatewayHandler) handleGeminiMultiGroupRouteUnavailable(c *gin.Context, streamStarted bool) bool {
	if streamStarted {
		return false
	}
	if writeBillingGroupValidationFailure(c, func(status int, code, message, reason string, metadata gin.H) {
		googleErrorWithMetadata(c, status, message, reason, metadata)
	}) {
		return true
	}
	if failure := billingGroupRetainedUpstreamFailure(c); failure != nil {
		h.handleGeminiFailoverExhausted(c, failure)
		return true
	}
	status, message, metadata, ok := multiGroupRouteUnavailableDetails(c)
	if !ok || streamStarted {
		return false
	}
	googleErrorWithMetadata(c, status, message, "multi_group_route_unavailable", metadata)
	return true
}

func (h *GatewayHandler) handleResponsesMultiGroupRouteUnavailable(c *gin.Context, streamStarted bool) bool {
	if writeBillingGroupValidationFailure(c, func(status int, code, message, reason string, metadata gin.H) {
		h.responsesErrorResponseWithMetadata(c, status, code, message, reason, metadata)
	}) {
		return true
	}
	if failure := billingGroupRetainedUpstreamFailure(c); failure != nil {
		h.handleResponsesFailoverExhausted(c, failure, streamStarted)
		return true
	}
	if status, message, metadata, ok := multiGroupRouteUnavailableDetails(c); ok && !streamStarted {
		h.responsesErrorResponseWithMetadata(c, status, "api_error", message, "multi_group_route_unavailable", metadata)
		return true
	}
	return false
}

func (h *GatewayHandler) handleCCMultiGroupRouteUnavailable(c *gin.Context, streamStarted bool) bool {
	if writeBillingGroupValidationFailure(c, func(status int, code, message, reason string, metadata gin.H) {
		h.chatCompletionsErrorResponseWithMetadata(c, status, code, message, reason, metadata)
	}) {
		return true
	}
	if failure := billingGroupRetainedUpstreamFailure(c); failure != nil {
		h.handleCCFailoverExhausted(c, failure, streamStarted)
		return true
	}
	if status, message, metadata, ok := multiGroupRouteUnavailableDetails(c); ok && !streamStarted {
		h.chatCompletionsErrorResponseWithMetadata(c, status, "api_error", message, "multi_group_route_unavailable", metadata)
		return true
	}
	return false
}

func subscriptionValue(subscription **service.UserSubscription) *service.UserSubscription {
	if subscription == nil {
		return nil
	}
	return *subscription
}
