package handler

import (
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func ensureCompositeTargetPlatform(c *gin.Context, apiKey *service.APIKey, model string) {
	if c == nil || c.Request == nil || apiKey == nil || apiKey.Group == nil || apiKey.Group.Platform != service.PlatformComposite {
		return
	}
	if _, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context()); ok {
		return
	}
	if platform, ok := service.DetectModelPlatform(model); ok {
		c.Request = c.Request.WithContext(service.WithResolvedTargetPlatform(c.Request.Context(), platform))
	}
}

func compositeTargetPlatformAllowed(c *gin.Context, apiKey *service.APIKey, model string, allowed ...string) bool {
	if c == nil || c.Request == nil || apiKey == nil || apiKey.Group == nil || apiKey.Group.Platform != service.PlatformComposite {
		return true
	}
	ensureCompositeTargetPlatform(c, apiKey, model)
	platform, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context())
	if !ok {
		return false
	}
	for _, allowedPlatform := range allowed {
		if platform == allowedPlatform {
			return true
		}
	}
	return false
}

func compositeTargetPlatformResolved(c *gin.Context, apiKey *service.APIKey, model string) bool {
	if c == nil || c.Request == nil || apiKey == nil || apiKey.Group == nil || apiKey.Group.Platform != service.PlatformComposite {
		return true
	}
	ensureCompositeTargetPlatform(c, apiKey, model)
	_, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context())
	return ok
}

func effectiveAPIKeyPlatform(c *gin.Context, apiKey *service.APIKey) string {
	if c != nil && c.Request != nil {
		if platform, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context()); ok {
			return platform
		}
	}
	if apiKey == nil || apiKey.Group == nil {
		return ""
	}
	return apiKey.Group.Platform
}

func openAIReasoningEffortPolicyForRequest(c *gin.Context, apiKey *service.APIKey) (string, []service.ReasoningEffortMapping, string, bool) {
	if apiKey == nil || apiKey.Group == nil {
		return "", nil, "", false
	}
	if apiKey.Group.Platform != service.PlatformAnthropic && apiKey.Group.Platform != service.PlatformOpenAI && apiKey.Group.Platform != service.PlatformComposite {
		return "", nil, "", false
	}
	effectivePlatform := effectiveAPIKeyPlatform(c, apiKey)
	if effectivePlatform != service.PlatformAnthropic && effectivePlatform != service.PlatformOpenAI {
		return "", nil, "", false
	}
	maxEffort, mappings := apiKey.Group.MaxReasoningEffort, apiKey.Group.ReasoningEffortMappings
	if effectivePlatform == service.PlatformAnthropic {
		maxEffort, mappings = anthropicCompatibleReasoningEffortPolicy(maxEffort, mappings)
	}
	return maxEffort, mappings, apiKey.Group.MaxReasoningEffortOverLimit, true
}

func anthropicReasoningEffortPolicyForRequest(c *gin.Context, apiKey *service.APIKey) (string, []service.ReasoningEffortMapping, string, bool) {
	if apiKey == nil || apiKey.Group == nil {
		return "", nil, "", false
	}
	if apiKey.Group.Platform != service.PlatformAnthropic && apiKey.Group.Platform != service.PlatformComposite {
		return "", nil, "", false
	}
	if effectiveAPIKeyPlatform(c, apiKey) != service.PlatformAnthropic {
		return "", nil, "", false
	}
	maxEffort, mappings := anthropicCompatibleReasoningEffortPolicy(apiKey.Group.MaxReasoningEffort, apiKey.Group.ReasoningEffortMappings)
	return maxEffort, mappings, apiKey.Group.MaxReasoningEffortOverLimit, true
}

func anthropicCompatibleReasoningEffortPolicy(maxEffort string, mappings []service.ReasoningEffortMapping) (string, []service.ReasoningEffortMapping) {
	if service.NormalizeMaxReasoningEffort(maxEffort) == "minimal" {
		maxEffort = "low"
	}
	normalizedMappings := append([]service.ReasoningEffortMapping(nil), mappings...)
	for i := range normalizedMappings {
		if service.NormalizeMaxReasoningEffort(normalizedMappings[i].To) == "minimal" {
			normalizedMappings[i].To = "low"
		}
	}
	return maxEffort, normalizedMappings
}

func bindRequestedReasoningEffort(c *gin.Context, body []byte, model string) {
	if c == nil || c.Request == nil {
		return
	}
	effort := service.CanonicalRequestedReasoningEffort(body, model)
	if effort == nil {
		return
	}
	c.Request = c.Request.WithContext(service.WithRequestedReasoningEffort(c.Request.Context(), *effort))
}

func stampOpenAIRequestedReasoningEffort(result *service.OpenAIForwardResult, c *gin.Context) {
	if result == nil || result.RequestedReasoningEffort != nil {
		return
	}
	if c == nil || c.Request == nil {
		return
	}
	result.RequestedReasoningEffort = service.RequestedReasoningEffortFromContext(c.Request.Context())
}

func stampForwardRequestedReasoningEffort(result *service.ForwardResult, requested *string) {
	if result == nil || result.RequestedReasoningEffort != nil {
		return
	}
	result.RequestedReasoningEffort = requested
}

func stampAnthropicForwardReasoningEffort(result *service.ForwardResult, c *gin.Context, parsed *service.ParsedRequest) {
	if result == nil {
		return
	}
	if c != nil && c.Request != nil {
		stampForwardRequestedReasoningEffort(result, service.RequestedReasoningEffortFromContext(c.Request.Context()))
	}
	if parsed == nil {
		return
	}
	if result.ReasoningEffortCaptured {
		// Never restore an explicit effort omitted from the accepted wire body.
		if result.ReasoningEffort != nil || result.RequestedReasoningEffort != nil || strings.TrimSpace(parsed.OutputEffort) != "" {
			return
		}
	} else if result.ReasoningEffort == nil {
		result.ReasoningEffort = service.NormalizeClaudeOutputEffort(parsed.OutputEffort)
	}
	// Providers without an explicit client effort retain their existing
	// thinking-enabled default; this is not an upstream-reported effort.
	if result.ReasoningEffort == nil && parsed.ThinkingEnabled {
		protocolModel := result.UpstreamModel
		if protocolModel == "" {
			protocolModel = result.Model
		}
		result.ReasoningEffort = service.DefaultEffortForThinkingEnabled(protocolModel)
	}
}

func applyOpenAIReasoningEffortPolicyForRequest(c *gin.Context, apiKey *service.APIKey, body []byte) ([]byte, bool, error) {
	bindRequestedReasoningEffort(c, body, strings.TrimSpace(gjson.GetBytes(body, "model").String()))
	maxEffort, mappings, overLimit, ok := openAIReasoningEffortPolicyForRequest(c, apiKey)
	if !ok {
		return body, false, nil
	}
	return service.ApplyOpenAIReasoningEffortPolicy(body, maxEffort, mappings, overLimit)
}

func (h *OpenAIGatewayHandler) resolveOpenAIImagePolicyCompositeTarget(c *gin.Context, apiKey *service.APIKey, publicModel, parsedModel, endpoint string) error {
	if apiKey == nil || apiKey.Group == nil || apiKey.Group.Platform != service.PlatformComposite {
		return nil
	}
	if _, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context()); !ok {
		if h.compositeResolver != nil {
			decision, err := h.compositeResolver.Resolve(c.Request.Context(), apiKey.Group.ID, publicModel, endpoint)
			if err != nil {
				return err
			}
			if !decision.Matched {
				return service.ErrGroupRequestNotSupported
			}
			c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), decision))
		} else {
			ensureCompositeTargetPlatform(c, apiKey, publicModel)
			ensureCompositeTargetPlatform(c, apiKey, parsedModel)
		}
	}
	if _, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context()); !ok {
		return service.ErrGroupRequestNotSupported
	}
	return nil
}

func (h *OpenAIGatewayHandler) applyOpenAIImageTaskReasoningEffortPolicyForRequest(c *gin.Context, apiKey *service.APIKey, task *service.OpenAIImageTask) error {
	if task == nil {
		return nil
	}
	if task.ReasoningEffortRequestModel == "" {
		model := task.RequestModel
		if model == "" {
			model = task.Model
		}
		task.ReasoningEffortRequestModel = clientRequestedModel(c, model)
	}
	if err := h.resolveOpenAIImagePolicyCompositeTarget(c, apiKey, task.ReasoningEffortRequestModel, task.Model, string(task.Downstream)); err != nil {
		return err
	}
	if apiKey != nil && apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite && effectiveAPIKeyPlatform(c, apiKey) != service.PlatformOpenAI {
		return service.ErrGroupEndpointNotSupported
	}
	maxEffort, mappings, overLimit, _ := openAIReasoningEffortPolicyForRequest(c, apiKey)
	if err := service.ApplyOpenAIImageTaskReasoningEffortPolicy(task, maxEffort, mappings, overLimit); err != nil {
		if service.IsReasoningEffortPolicyDenied(err) && apiKey != nil && apiKey.Group != nil {
			return &billingGroupImagePolicyError{groupID: apiKey.Group.ID, cause: err}
		}
		return err
	}
	if effectiveAPIKeyPlatform(c, apiKey) == service.PlatformOpenAI && service.IsOpenAIImageGenerationModel(task.Model) {
		upstream, resolved := service.ResolvedUpstreamModelFromContext(c.Request.Context())
		compositeMapped := apiKey != nil && apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite &&
			resolved && upstream == task.Model && task.ReasoningEffortRequestModel != task.Model
		// Record only a proven image-model request, not a text request's
		// auxiliary forced-tool task or an eligibility-rebuildable channel alias.
		if task.ReasoningEffortRequestModel == task.Model || compositeMapped {
			c.Set(billingGroupImageTaskModelKey, task.Model)
			c.Set(billingGroupImageTaskCompositeMappingKey, compositeMapped)
		}
	}
	return nil
}

func respondOpenAIImageTaskPreparationError(c *gin.Context, err error, write func(*gin.Context, int, string, string)) {
	if service.IsReasoningEffortPolicyDenied(err) {
		respondOpenAIReasoningEffortPolicyError(c, err, write)
		return
	}
	middleware.RecordExcelDashboardIngressError(c, err)
	write(c, http.StatusBadRequest, "invalid_request_error", err.Error())
}

func respondOpenAIReasoningEffortPolicyError(c *gin.Context, err error, write func(*gin.Context, int, string, string)) {
	if c == nil || err == nil || write == nil {
		return
	}
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)
	write(c, http.StatusForbidden, "permission_error", err.Error())
}

func applyAnthropicReasoningEffortPolicyForRequest(c *gin.Context, apiKey *service.APIKey, body []byte) ([]byte, bool, error) {
	maxEffort, mappings, overLimit, ok := anthropicReasoningEffortPolicyForRequest(c, apiKey)
	if !ok {
		return body, false, nil
	}
	return service.ApplyReasoningEffortPolicy(body, maxEffort, mappings, overLimit)
}

func bindOpenAIReasoningEffortPolicyForMessagesRequest(c *gin.Context, apiKey *service.APIKey, body []byte) {
	if c == nil || c.Request == nil {
		return
	}
	bindRequestedReasoningEffort(c, body, strings.TrimSpace(gjson.GetBytes(body, "model").String()))
	isCNTarget := service.IsCNProvider(effectiveAPIKeyPlatform(c, apiKey))
	if isCNTarget {
		effort := gjson.GetBytes(body, "output_config.effort")
		if effort.Type != gjson.String || strings.TrimSpace(effort.String()) == "" {
			return
		}
	}
	maxEffort, mappings, overLimit, ok := openAIReasoningEffortPolicyForRequest(c, apiKey)
	if !ok {
		return
	}
	if isCNTarget {
		c.Request = c.Request.WithContext(service.WithOpenAIReasoningEffortPolicy(c.Request.Context(), maxEffort, mappings, overLimit))
		return
	}
	c.Request = c.Request.WithContext(service.WithOpenAIReasoningEffortPolicyForMessages(c.Request.Context(), body, maxEffort, mappings, overLimit))
}
