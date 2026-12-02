package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const compositePlatformRequestKey = "composite_platform_request"

type compositePlatformYieldKind uint8

const (
	compositePlatformNextCandidate compositePlatformYieldKind = iota + 1
	compositePlatformGroupRebind
)

type compositePlatformYield struct {
	kind     compositePlatformYieldKind
	decision service.CompositeRouteDecision
	cause    error
}

type compositePlatformScope struct {
	groupID    int64
	candidates []service.CompositeRouteDecision
	cursor     int
}

// This state belongs to one HTTP generation request, never an account retry.
// Capturing it before the first model rewrite also covers concrete -> Composite
// billing-group switches.
type compositePlatformRequest struct {
	original    *http.Request
	body        []byte
	params      gin.Params
	model       string
	endpoint    string
	baseContext context.Context
	admission   context.Context
	keys        map[string]any
	header      http.Header
	status      int
	writer      gin.ResponseWriter
	scope       *compositePlatformScope
	pending     *compositePlatformYield
	bound       bool
	active      bool
}

func compositePlatformState(c *gin.Context) *compositePlatformRequest {
	if c == nil {
		return nil
	}
	value, _ := c.Get(compositePlatformRequestKey)
	state, _ := value.(*compositePlatformRequest)
	return state
}

// CaptureCompositePlatformRequest must run before any public-model rewrite.
// Only the ordinary HTTP text generation routes install this scope.
func CaptureCompositePlatformRequest(c *gin.Context, endpoint, model string, body []byte) {
	if c == nil || c.Request == nil || c.Request.Method != http.MethodPost || middleware2.HasForcePlatform(c) || c.Request.Context().Value(ctxkey.ForcePlatform) != nil || compositePlatformState(c) != nil {
		return
	}
	switch endpoint {
	case service.CompositeRouteEndpointMessages, service.CompositeRouteEndpointChatCompletions, service.CompositeRouteEndpointResponses, service.CompositeRouteEndpointGemini:
	default:
		return
	}
	if !validateCompositePlatformBody(c, body) {
		return
	}
	ctx := c.Request.Context()
	if err := httputil.ReserveRequestBodyMemory(ctx, int64(len(body))); err != nil {
		middleware2.AbortWithGatewayJSONError(c, err)
		return
	}
	state := &compositePlatformRequest{
		original: c.Request.Clone(ctx), body: append([]byte(nil), body...),
		params: append(gin.Params(nil), c.Params...), model: strings.TrimSpace(model),
		endpoint: endpoint, baseContext: ctx,
	}
	state.bound = compositePlatformBoundRequest(body) || service.IsOpenAIImageGenerationModel(state.model)
	c.Set(compositePlatformRequestKey, state)
}

func validateCompositePlatformBody(c *gin.Context, body []byte) bool {
	if err := middleware2.ValidateGatewayJSONBody(c, body); err != nil {
		middleware2.AbortWithGatewayJSONError(c, err)
		return false
	}
	if err := middleware2.ValidateGatewayRequestFields(c, body); err != nil {
		middleware2.AbortWithGatewayJSONError(c, err)
		return false
	}
	return true
}

// The overlay supplies only the private admission scope; cancellation and all
// ordinary request values continue to come from the original parent context.
// A concrete request captures replay input without changing its RPM semantics.
type compositeAdmissionContext struct {
	context.Context
	admission context.Context
}

func (c compositeAdmissionContext) Value(key any) any {
	if value := c.admission.Value(key); value != nil {
		return value
	}
	return c.Context.Value(key)
}

func enableCompositePlatformAdmission(c *gin.Context) {
	state := compositePlatformState(c)
	if state == nil {
		return
	}
	if state.admission == nil {
		state.admission = service.WithCompositeRequestAdmissionScope(context.Background())
		// A request may first enter Composite after a concrete handler has already
		// frozen pricing. Carry that original instant into the newly enabled scope.
		pricingAt := service.GatewayTokenRequestPricingAtFromContext(c.Request.Context())
		if pricingAt.IsZero() {
			pricingAt = service.OpenAIPricingAtFromContext(c.Request.Context())
		}
		service.CompositeRequestFrozenPricingTime(state.admission, pricingAt)
		state.baseContext = compositeAdmissionContext{Context: state.baseContext, admission: state.admission}
	}
	ctx := compositeAdmissionContext{Context: c.Request.Context(), admission: state.admission}
	selection, _ := middleware2.GetBillingGroupSelectionFromContext(c)
	c.Request = c.Request.WithContext(service.WithCompositeBillingSelection(ctx, selection))
}

func CompositePlatformRequestModel(c *gin.Context) (string, bool) {
	state := compositePlatformState(c)
	if state == nil {
		return "", false
	}
	return state.model, true
}

// CompositePlatformDecisionCompatible reflects the adapters already provided by
// the terminal handlers; it does not add a protocol conversion.
func CompositePlatformDecisionCompatible(endpoint string, decision service.CompositeRouteDecision) bool {
	if !decision.Matched {
		return false
	}
	switch endpoint {
	case service.CompositeRouteEndpointGemini:
		model := strings.TrimSpace(decision.UpstreamModel)
		if model == "" {
			model = decision.PublicModel
		}
		return decision.TargetPlatform == service.PlatformGemini ||
			(decision.TargetPlatform == service.PlatformAntigravity && isAntigravityGeminiModel(model))
	case service.CompositeRouteEndpointMessages, service.CompositeRouteEndpointChatCompletions, service.CompositeRouteEndpointResponses:
		return domain.IsConcretePlatform(decision.TargetPlatform) && decision.TargetPlatform != service.PlatformTypeSafe
	default:
		return false
	}
}

func compositePlatformBoundRequest(body []byte) bool {
	for _, path := range []string{"previous_response_id", "cachedContent", "cached_content", "session_id", "conversation_id"} {
		if value := gjson.GetBytes(body, path); value.Exists() && value.Type != gjson.Null && strings.TrimSpace(value.String()) != "" {
			return true
		}
	}
	bound := false
	gjson.GetBytes(body, "contents").ForEach(func(_, content gjson.Result) bool {
		content.Get("parts").ForEach(func(_, part gjson.Result) bool {
			for _, name := range []string{"thoughtSignature", "thought_signature"} {
				if signature := part.Get(name); signature.Exists() && signature.Type != gjson.Null && strings.TrimSpace(signature.String()) != "" {
					bound = true
					return false
				}
			}
			return true
		})
		return !bound
	})
	if bound {
		return true
	}
	gjson.GetBytes(body, "tools").ForEach(func(_, tool gjson.Result) bool {
		kind := strings.ToLower(tool.Get("type").String())
		if kind == "image_generation" || kind == "image_gen" {
			bound = true
		}
		return !bound
	})
	return bound
}

func compositePlatformReplaySafe(c *gin.Context, streamStarted, forcedAccount, partialResult bool) bool {
	state := compositePlatformState(c)
	return state != nil && state.active && !state.bound && !streamStarted && !forcedAccount && !partialResult &&
		c.Request != nil && c.Request.Context().Err() == nil && state.baseContext.Err() == nil &&
		!middleware2.HasForcePlatform(c) && c.Request.Context().Value(ctxkey.ForcePlatform) == nil &&
		!c.IsAborted() && !c.Writer.Written() && !service.IsResponseCommitted(c)
}

// tryYieldCompositePlatform is called only at an account-exhaustion terminal.
// A true result transfers ownership to the dispatcher: callers MUST return
// without writing, aborting, marking the group failed, or switching groups.
func tryYieldCompositePlatform(c *gin.Context, failure error, streamStarted, forcedAccount, partialResult bool) bool {
	if service.OpenAISiwcRequestSelected(c) {
		return false
	}
	if !compositePlatformReplaySafe(c, streamStarted, forcedAccount, partialResult) || failure == nil ||
		errors.Is(failure, context.Canceled) || errors.Is(failure, context.DeadlineExceeded) {
		return false
	}
	state := compositePlatformState(c)
	if state.pending != nil {
		// Pending work is not retry authority for a later failure. The caller
		// that registered it must return; cleanup checks the pending predicate.
		return false
	}
	var upstream *service.UpstreamFailoverError
	if errors.As(failure, &upstream) {
		if upstream == nil || !upstream.ShouldRetryNextAccount() {
			return false
		}
	} else if !isBillingGroupAccountExhaustion(failure) {
		return false
	}
	scope := state.scope
	if scope == nil || scope.cursor >= len(scope.candidates) {
		return false
	}
	// Stop the existing keepalive under its writer mutex before acknowledging
	// the handoff. If it won the race, the caller keeps its original terminal
	// error path instead of returning with only a heartbeat on the wire.
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) || !compositePlatformReplaySafe(c, streamStarted, forcedAccount, partialResult) {
		return false
	}
	state.pending = &compositePlatformYield{kind: compositePlatformNextCandidate, decision: scope.candidates[scope.cursor], cause: failure}
	scope.cursor++
	return true
}

// Defer-based queue cleanup uses this to release resources without emitting a
// queue-clear event after a handler has handed off its uncommitted response.
func compositePlatformYieldPending(c *gin.Context) bool {
	state := compositePlatformState(c)
	return state != nil && state.pending != nil
}

func compositePlatformNeedsGroupRebind(c *gin.Context, previous, next *service.APIKey) bool {
	state := compositePlatformState(c)
	if state == nil || !state.active || previous == nil || next == nil || previous.Group == nil || next.Group == nil {
		return false
	}
	dispatchPlatform := c.GetString("billing_group_dispatch_platform")
	if dispatchPlatform == "" {
		dispatchPlatform = previous.Group.Platform
	}
	return previous.Group.Platform == service.PlatformComposite || next.Group.Platform == service.PlatformComposite || state.scope != nil ||
		!billingGroupDispatchFamilyMatches(c, dispatchPlatform, next.Group.Platform)
}

func markCompositePlatformGroupRebind(c *gin.Context, previous, next *service.APIKey, cause error) {
	if compositePlatformNeedsGroupRebind(c, previous, next) {
		compositePlatformState(c).pending = &compositePlatformYield{kind: compositePlatformGroupRebind, cause: cause}
	}
}

func compositePlatformCandidates(ctx context.Context, resolver *service.CompositeRouteResolver, groupID int64, model, endpoint string) ([]service.CompositeRouteDecision, error) {
	if resolver == nil {
		resolver = service.NewCompositeRouteResolver(nil)
	}
	decisions, err := resolver.ResolveCandidates(ctx, groupID, model, endpoint)
	if err != nil {
		return nil, err
	}
	compatible := make([]service.CompositeRouteDecision, 0, len(decisions))
	for _, decision := range decisions {
		if CompositePlatformDecisionCompatible(endpoint, decision) {
			compatible = append(compatible, decision)
		}
	}
	return compatible, nil
}

// DispatchCompositePlatform calls only terminal handlers. Returning from each
// call runs every account/user/session/reservation defer before the next call.
// The Gin middleware chain and authentication are never re-entered.
func DispatchCompositePlatform(c *gin.Context, resolver *service.CompositeRouteResolver, terminal gin.HandlerFunc) {
	if c.IsAborted() {
		return
	}
	state := compositePlatformState(c)
	if state == nil || terminal == nil {
		if terminal != nil {
			terminal(c)
		}
		return
	}
	state.active = true
	state.keys = cloneCompositeKeys(c.Keys)
	state.header = c.Writer.Header().Clone()
	state.status = c.Writer.Status()
	state.writer = c.Writer
	if !prepareCompositePlatformGroup(c, state, resolver) {
		return
	}
	for {
		c.Set("billing_group_dispatch_platform", effectiveAPIKeyPlatformForContext(c))
		terminal(c)
		yield := state.pending
		if yield == nil {
			return
		}
		// Even an SSE keepalive written by a defer makes replay unsafe.
		if generationRequestParent(c).Err() != nil || state.baseContext.Err() != nil || c.IsAborted() {
			return
		}
		if c.Writer.Written() || state.writer.Written() {
			completeCompositePlatformCommittedFailure(c, state, yield.cause)
			return
		}
		state.pending = nil
		rebuildCompositePlatformRequest(c, state)
		if c.IsAborted() {
			return
		}
		if yield.kind == compositePlatformGroupRebind {
			state.scope = nil
			if !prepareCompositePlatformGroup(c, state, resolver) {
				return
			}
		} else {
			applyCompositePlatformDecision(c, state, yield.decision)
			if c.IsAborted() {
				return
			}
		}
	}
}

// Normally keepalive is stopped before yielding and queue defers are silent.
// A writer that nevertheless commits during unwind must finish the existing
// protocol, not replay the request or leave a heartbeat-only response.
func completeCompositePlatformCommittedFailure(c *gin.Context, state *compositePlatformRequest, cause error) {
	if service.IsResponseCommitted(c) {
		return
	}
	status, errType, message := http.StatusServiceUnavailable, "api_error", "No available accounts"
	var failure *service.UpstreamFailoverError
	if errors.As(cause, &failure) && failure != nil {
		status, errType, message = (&GatewayHandler{}).mapUpstreamError(failure.StatusCode)
	}
	switch state.endpoint {
	case service.CompositeRouteEndpointMessages:
		(&GatewayHandler{}).handleStreamingAwareError(c, status, errType, message, true)
	case service.CompositeRouteEndpointChatCompletions, service.CompositeRouteEndpointResponses:
		(&OpenAIGatewayHandler{}).handleStreamingAwareError(c, status, errType, message, true)
	case service.CompositeRouteEndpointGemini:
		service.MarkOpsStreamError(c, errType, message, status)
		c.SSEvent("error", gin.H{"error": gin.H{"code": status, "message": message, "status": "UNAVAILABLE"}})
		c.Writer.Flush()
	}
}

func prepareCompositePlatformGroup(c *gin.Context, state *compositePlatformRequest, resolver *service.CompositeRouteResolver) bool {
	if !validateCompositePlatformBody(c, state.body) {
		return false
	}
	key, _ := middleware2.GetAPIKeyFromContext(c)
	if key == nil || key.Group == nil {
		return true
	}
	selection, _ := middleware2.GetBillingGroupSelectionFromContext(c)
	c.Request = c.Request.WithContext(service.WithCompositeBillingSelection(c.Request.Context(), selection))
	if key.Group.Platform != service.PlatformComposite {
		requestmodel.ResetRequestBody(c.Request, state.body)
		return true
	}
	enableCompositePlatformAdmission(c)
	candidates, err := compositePlatformCandidates(c.Request.Context(), resolver, key.Group.ID, state.model, state.endpoint)
	if err != nil {
		if c.Request.Context().Err() == nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"type": "server_error", "message": "Failed to resolve composite model route"}})
		}
		return false
	}
	if len(candidates) == 0 {
		// Keep the original handler's established unsupported-model response.
		requestmodel.ResetRequestBody(c.Request, state.body)
		state.scope = nil
		return true
	}
	state.scope = &compositePlatformScope{groupID: key.Group.ID, candidates: candidates, cursor: 1}
	applyCompositePlatformDecision(c, state, candidates[0])
	return !c.IsAborted()
}

func applyCompositePlatformDecision(c *gin.Context, state *compositePlatformRequest, decision service.CompositeRouteDecision) {
	if !validateCompositePlatformBody(c, state.body) {
		return
	}
	state.bound = state.bound || service.IsOpenAIImageGenerationModel(decision.UpstreamModel)
	ctx := service.WithCompositeRouteDecision(service.ClearCompositeRouteContext(c.Request.Context()), decision)
	c.Request = c.Request.WithContext(ctx)
	body := state.body
	if state.endpoint != service.CompositeRouteEndpointGemini && decision.UpstreamModel != "" && decision.UpstreamModel != state.model && gjson.ValidBytes(body) {
		rewritten, err := sjson.SetBytes(body, "model", decision.UpstreamModel)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": gin.H{"type": "server_error", "message": "Failed to apply composite model route"}})
			return
		}
		body = service.RewriteCompositeRequestModel(rewritten, "model", decision.UpstreamModel)
	}
	if err := middleware2.ValidateGatewayJSONBody(c, body); err != nil {
		middleware2.AbortWithGatewayJSONError(c, err)
		return
	}
	requestmodel.ResetRequestBody(c.Request, body)
}

func effectiveAPIKeyPlatformForContext(c *gin.Context) string {
	key, _ := middleware2.GetAPIKeyFromContext(c)
	return effectiveAPIKeyPlatform(c, key)
}

func cloneCompositeKeys(keys map[string]any) map[string]any {
	out := make(map[string]any, len(keys))
	for key, value := range keys {
		out[key] = value
	}
	return out
}

func rebuildCompositePlatformRequest(c *gin.Context, state *compositePlatformRequest) {
	// Start from the pre-handler context, not an attempt's caches, queue notifier,
	// pricing/profit closure, sticky/session prefetch or reservation handle.
	ctx := service.ClearCompositeRouteContext(state.baseContext)
	key, _ := middleware2.GetAPIKeyFromContext(c)
	selection, _ := middleware2.GetBillingGroupSelectionFromContext(c)
	if key != nil && key.Group != nil {
		ctx = context.WithValue(ctx, ctxkey.Group, key.Group)
	}
	ctx = service.WithCompositeBillingSelection(ctx, selection)
	keys := cloneCompositeKeys(state.keys)
	for name, value := range c.Keys {
		if strings.HasPrefix(name, "billing_group_") || strings.HasPrefix(name, "ops_") || strings.HasPrefix(name, "security_") ||
			name == gatewayGenerationAdmissionKey || name == string(middleware2.ContextKeyAPIKey) || name == string(middleware2.ContextKeySubscription) || name == string(middleware2.ContextKeyBillingGroupSelection) {
			keys[name] = value
		}
	}
	for _, name := range []string{gin.BodyBytesKey, "parsed_request", "openai_parsed_request_body", "queue_notifier", service.OpsSkipPassthroughKey, service.OpsRectifierTimeoutExhaustedKey, service.OpsRectifierRetryCountKey, service.OpsOpenAIAccountSelectFailureKey} {
		delete(keys, name)
	}
	c.Keys = keys
	c.Writer = state.writer
	c.Writer.WriteHeader(state.status)
	for name := range c.Writer.Header() {
		delete(c.Writer.Header(), name)
	}
	for name, values := range state.header {
		c.Writer.Header()[name] = append([]string(nil), values...)
	}
	c.Request = state.original.Clone(ctx)
	c.Params = append(gin.Params(nil), state.params...)
	if !validateCompositePlatformBody(c, state.body) {
		return
	}
	requestmodel.ResetRequestBody(c.Request, state.body)
}
