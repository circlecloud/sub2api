package handler

import (
	"context"
	"errors"
	"strconv"
	"strings"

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
			c.Set(billingGroupValidationFailureKey, err)
			c.Set(billingGroupUseUpstreamFailureKey, false)
			return apiKey, nil, false
		nextKey := cloneAPIKeyForBillingGroup(apiKey, candidate.Group)
		if nextKey == nil {
			return apiKey, nil, false
		}
		applyBillingGroupContext(c, nextKey, candidate)
		return nextKey, candidate.Subscription, true
	}

	return apiKey, nil, false
}

	if c == nil || c.Request == nil || candidate == nil || middleware2.HasForcePlatform(c) || currentPlatform == service.PlatformComposite || candidate.Platform == service.PlatformComposite {
		return true
	}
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
	if service.IsAPIKeyGroupRequestCompatibilityError(err) {
	}
	return state.RecordSelectionFailureFromError(selection, service.GroupFailurePhaseHandler, err)
}

func tryAdvanceAPIKeyToNextBillingGroup(c *gin.Context, apiKey **service.APIKey, subscription **service.UserSubscription, failure error, streamStarted bool, forcedAccount bool) bool {
	if c == nil || c.Request == nil || apiKey == nil || *apiKey == nil {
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
	*apiKey = nextKey
	if subscription != nil {
		*subscription = nextSub
	}
	return true
}

type billingGroupAdvanceValidator func(*service.APIKey, *service.UserSubscription) error

func tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c *gin.Context, apiKey **service.APIKey, subscription **service.UserSubscription, validationErr error, streamStarted bool, forcedAccount bool, validator billingGroupAdvanceValidator) bool {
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

		selection, _ := middleware2.GetBillingGroupSelectionFromContext(c)
		if state, ok := middleware2.GetBillingGroupRouteStateFromContext(c); ok && state != nil && state.HasBalanceFailure() &&
			selection != nil && selection.Group != nil && selection.Subscription == nil && !selection.Group.IsSubscriptionType() {
			state.CoverSelectionPayAsYouGoByBalance(selection)
			failure = service.ErrInsufficientBalance
			continue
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
	state, ok := middleware2.GetBillingGroupRouteStateFromContext(c)
	if !ok || state == nil || !state.Complete() {
		return 0, "", nil, false
	}
	model := c.GetString(billingGroupDisplayModelKey)
	message := state.SummaryForModel(model)
	if errorType, code := state.ErrorClassification(); errorType != "api_error" {
		service.SetOpsLocalErrorType(c, errorType, code)
	}
	return state.HTTPStatus(), message, gin.H{"group_failures": failures}, true
}

func (h *GatewayHandler) handleMultiGroupRouteUnavailable(c *gin.Context, streamStarted bool) bool {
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
	status, message, metadata, ok := multiGroupRouteUnavailableDetails(c)
	if !ok || streamStarted {
		return false
	}
	h.handleStreamingAwareErrorWithMetadata(c, status, "api_error", message, "multi_group_route_unavailable", metadata, false)
	return true
}

func (h *OpenAIGatewayHandler) handleAnthropicMultiGroupRouteUnavailable(c *gin.Context, streamStarted bool) bool {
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

func subscriptionValue(subscription **service.UserSubscription) *service.UserSubscription {
	if subscription == nil {
		return nil
	}
	return *subscription
}
