package service

import (
	"fmt"
	"strings"
)

type OpenAIImageRoutePlanInput struct {
	Task                    *OpenAIImageTask
	ChannelMappedModel      string
	ForceBackend            bool
	Account                 *Account
	FireFlyConstraint       *FireFlyImageConstraintResult
	AvoidFireFly            bool
	ResponsesImagesFallback bool
}

func PlanOpenAIImageRoute(input OpenAIImageRoutePlanInput) (OpenAIImageRoutePlan, error) {
	if input.Task == nil {
		return OpenAIImageRoutePlan{}, fmt.Errorf("openai image task is required")
	}
	if mapped := strings.TrimSpace(input.ChannelMappedModel); mapped != "" && !openAIImageTaskUsesSeparateToolModel(input.Task) {
		local := *input.Task
		local.RequestModel = mapped
		input.Task = &local
	}
	if input.Account != nil && input.Account.IsBasispointsExcelShadow() {
		return planExcelImageRoute(input.Task, input.Account)
	}
	if err := normalizeOpenAIImageTaskReferenceValues(input.Task); err != nil {
		return OpenAIImageRoutePlan{}, err
	}
	if input.Account != nil {
		if err := validateOpenAIImageTaskReferenceByteLimits(input.Task); err != nil {
			return OpenAIImageRoutePlan{}, err
		}
	}
	downstream, err := resolveOpenAIImageRoutePlanDownstream(input.Task)
	if err != nil {
		return OpenAIImageRoutePlan{}, err
	}
	if err := validateOpenAIImageRoutePlanTask(input.Task, input.Account); err != nil {
		return OpenAIImageRoutePlan{}, err
	}
	constraint := resolveOpenAIImageRoutePlanFireFlyConstraint(input)
	avoidFireFly := input.AvoidFireFly || constraint.Avoid
	if avoidFireFly && input.Account != nil && input.Account.IsOpenAIFireFly() {
		return OpenAIImageRoutePlan{}, fireFlyImageRoutePlanConstraintError(constraint)
	}

	var plan OpenAIImageRoutePlan
	switch downstream {
	case OpenAIImageProtocolResponses:
		if input.ResponsesImagesFallback {
			plan, err = planOpenAIResponsesToImagesFallbackRoute(input.Task, input.Account)
		} else {
			plan, err = planOpenAIResponsesImageRoute(input.Task, input.ForceBackend, input.Account, avoidFireFly)
		}
	case OpenAIImageProtocolChatCompletions:
		plan, err = planOpenAIChatCompletionsImageRoute(input.Task, input.Account)
	case OpenAIImageProtocolImages:
		plan, err = planOpenAIImagesRoute(input.Task, input.Account, avoidFireFly)
	case OpenAIImageProtocolBackend:
		if err := ensureOpenAIWebBackendEnabledForOAuthAccount(input.Account); err != nil {
			return OpenAIImageRoutePlan{}, err
		}
		if _, err := PrepareOpenAIImageBackendRouteTask(input.Task); err != nil {
			return OpenAIImageRoutePlan{}, err
		}
		plan = OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolBackend,
			Upstream:         OpenAIImageProtocolBackend,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityBasic,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}
	default:
		return OpenAIImageRoutePlan{}, fmt.Errorf("unsupported openai image downstream: %q", downstream)
	}
	if err != nil {
		return OpenAIImageRoutePlan{}, err
	}
	if openAIImagesRequestRequiresNativeEndpoint(input.Task.ToImagesRequest()) {
		switch plan.Upstream {
		case OpenAIImageProtocolBackend:
			// The shared backend validation below preserves author/frame options.
		case OpenAIImageProtocolImages:
			if input.Account != nil && input.Account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedream) {
				return OpenAIImageRoutePlan{}, fmt.Errorf("this Images upstream cannot preserve GIF/SVG or native author/frame controls")
			}
			if IsOpenAIWebBackendSVGTask(input.Task) && !openAIImageTaskHasNativeMappedModel(input.Task, input.Account) {
				return OpenAIImageRoutePlan{}, fmt.Errorf("SVG with a text model requires WebBackend")
			}
		default:
			return OpenAIImageRoutePlan{}, fmt.Errorf("GIF/SVG output, markup and author/frame controls require a compatible Images or WebBackend upstream")
		}
	}
	if plan.Upstream == OpenAIImageProtocolBackend {
		if err := ValidateOpenAIImageBackendRouteTask(input.Task); err != nil {
			return OpenAIImageRoutePlan{}, err
		}
	} else if err := validateOpenAIImageReferenceInputCountForUpstream(input.Task, plan.Upstream); err != nil {
		return OpenAIImageRoutePlan{}, err
	}
	return plan, nil
}

func resolveOpenAIImageRoutePlanFireFlyConstraint(input OpenAIImageRoutePlanInput) FireFlyImageConstraintResult {
	if input.FireFlyConstraint != nil {
		return *input.FireFlyConstraint
	}
	return ComputeFireFlyImageConstraintsForTask(input.Task)
}

func fireFlyImageRoutePlanConstraintError(constraint FireFlyImageConstraintResult) error {
	if constraint.Avoid {
		if err := constraint.Err(); err != nil {
			return err
		}
	}
	return fmt.Errorf("firefly image upstream is not compatible with this request")
}

func resolveOpenAIImageRoutePlanDownstream(task *OpenAIImageTask) (OpenAIImageProtocol, error) {
	if task == nil {
		return "", fmt.Errorf("openai image task is required")
	}

	switch task.Downstream {
	case OpenAIImageProtocolResponses, OpenAIImageProtocolImages, OpenAIImageProtocolBackend, OpenAIImageProtocolChatCompletions:
		return task.Downstream, nil
	case "":
		if normalizeOpenAIImagesEndpointPath(task.Endpoint) != "" {
			return OpenAIImageProtocolImages, nil
		}
		return "", fmt.Errorf("unsupported openai image downstream: endpoint %q does not resolve to /v1/images/*", task.Endpoint)
	default:
		return "", fmt.Errorf("unsupported openai image downstream: %q", task.Downstream)
	}
}

func validateOpenAIImageRoutePlanTask(task *OpenAIImageTask, account *Account) error {
	model := resolveOpenAIImageTaskRequestModel(task)
	mappedModel := ""
	if account != nil {
		mappedModel = strings.TrimSpace(account.GetMappedModel(model))
	}
	if IsOpenAIWebBackendSVGTask(task) && !IsOpenAIImageGenerationModel(mappedModel) {
		if account != nil && (account.IsOpenAIFireFly() || account.IsOpenAIApiKey() || account.ResolveOpenAIWebBackendRoute() != OpenAIWebBackendRoute) {
			return fmt.Errorf("SVG with a text model requires WebBackend")
		}
		return nil
	}
	if openAIImageTaskHasNativeModelIntent(task) || IsOpenAIImageGenerationModel(mappedModel) || (account != nil && account.IsOpenAIFireFly() && model != "") {
		return nil
	}
	if model == "" {
		return fmt.Errorf("openai image route requires an image model")
	}
	return fmt.Errorf("openai image route requires an image model, got %q", model)
}

// PlanOpenAIResponsesImageRouteCandidates returns ordered route candidates for
// a Responses image request. Existing native/backend behavior remains first;
// the Images API route is appended only when the request can be represented
// without weakening preupload/backend affinity.
func PlanOpenAIResponsesImageRouteCandidates(input OpenAIImageRoutePlanInput) (plans []OpenAIImageRoutePlan, err error) {
	defer func() {
		if err != nil || input.Account != nil || input.Task == nil || input.Task.Downstream != OpenAIImageProtocolResponses || openAIImagesRequestRequiresNativeEndpoint(input.Task.ToImagesRequest()) {
			return
		}
		if input.ForceBackend || len(plans) == 0 || plans[0].Upstream == OpenAIImageProtocolBackend {
			return
		}
		if prepared, prepareErr := prepareExcelImageTask(input.Task); prepareErr == nil {
			plans = append(plans, OpenAIImageRoutePlan{
				Downstream: OpenAIImageProtocolResponses, Upstream: OpenAIImageProtocolExcel,
				SelectorKind:       OpenAIImageAccountSelectorImages,
				ImagesCapability:   resolveOpenAIImageRoutePlanImagesCapability(prepared),
				EndpointCapability: ResolveOpenAIImageTaskEndpointCapability(prepared),
				Transport:          OpenAIUpstreamTransportHTTPSSE,
			})
		}
	}()
	primary, err := PlanOpenAIImageRoute(input)
	if err != nil {
		return nil, err
	}
	plans = []OpenAIImageRoutePlan{primary}
	if openAIImagesRequestRequiresNativeEndpoint(input.Task.ToImagesRequest()) {
		if input.Account == nil && !input.ForceBackend && primary.Upstream != OpenAIImageProtocolBackend {
			if backend, backendErr := planOpenAIResponsesImageBackendRoute(input.Task, nil); backendErr == nil {
				plans = append(plans, backend)
			}
		}
		return plans, nil
	}
	if input.ForceBackend || input.Task == nil || input.Task.OpenAIImagePreuploadBinding() != nil || primary.Upstream == OpenAIImageProtocolBackend {
		return plans, nil
	}
	fallbackInput := input
	fallbackInput.ForceBackend = false
	fallbackInput.Account = nil
	fallbackInput.FireFlyConstraint = nil
	fallbackInput.AvoidFireFly = false
	fallbackInput.ResponsesImagesFallback = true
	fallback, fallbackErr := PlanOpenAIImageRoute(fallbackInput)
	if fallbackErr != nil {
		return plans, nil
	}
	return append(plans, fallback), nil
}

func planOpenAIResponsesToImagesFallbackRoute(task *OpenAIImageTask, account *Account) (OpenAIImageRoutePlan, error) {
	capability, err := validateOpenAIResponsesToImagesFallbackTask(task)
	if err != nil {
		return OpenAIImageRoutePlan{}, err
	}
	if account != nil && !account.SupportsOpenAIResponsesImagesFallback(capability) {
		return OpenAIImageRoutePlan{}, fmt.Errorf("responses images fallback requires an openai api key account with %s capability", capability)
	}
	return OpenAIImageRoutePlan{
		Downstream:                     OpenAIImageProtocolResponses,
		Upstream:                       OpenAIImageProtocolImages,
		SelectorKind:                   OpenAIImageAccountSelectorEndpoint,
		ImagesCapability:               OpenAIImagesCapabilityNative,
		EndpointCapability:             capability,
		APIKeyImagesEndpointCapability: capability,
		Transport:                      OpenAIUpstreamTransportHTTPSSE,
	}, nil
}

func validateOpenAIResponsesToImagesFallbackTask(task *OpenAIImageTask) (OpenAIEndpointCapability, error) {
	if task == nil {
		return OpenAIEndpointCapabilityAny, fmt.Errorf("openai image task is required")
	}
	if task.OpenAIImagePreuploadBinding() != nil {
		return OpenAIEndpointCapabilityAny, fmt.Errorf("responses images fallback does not support preupload-bound references")
	}
	if task.HasMask && openAIImageTaskHasFileReference(task) {
		return OpenAIEndpointCapabilityAny, fmt.Errorf("mask cannot be combined with input_file")
	}
	inputs, _, err := classifyOpenAIResponsesImagesReferences(task)
	if err != nil {
		return OpenAIEndpointCapabilityAny, err
	}
	imageCount := openAIResponsesImagesReferenceImageCount(inputs)
	if task.HasMask && imageCount == 0 {
		return OpenAIEndpointCapabilityAny, fmt.Errorf("mask requires at least one image reference")
	}
	if imageCount == 0 {
		return OpenAIEndpointCapabilityImagesGenerations, nil
	}
	if err := validateOpenAIReferenceInputCount(imageCount, openAIImagesMaxTranscodedReferenceInputs); err != nil {
		return OpenAIEndpointCapabilityAny, err
	}
	return OpenAIEndpointCapabilityImagesEdits, nil
}

func openAIResponsesImagesFallbackImageInputCount(task *OpenAIImageTask) int {
	inputs, _, err := classifyOpenAIResponsesImagesReferences(task)
	if err != nil {
		return 0
	}
	return openAIResponsesImagesReferenceImageCount(inputs)
}

func openAIResponsesImagesReferenceImageCount(inputs []openAIReferenceInput) int {
	count := 0
	for _, input := range inputs {
		if classifyOpenAIImagesMultipartReferenceField(input.FieldName) == "image" {
			count++
		}
	}
	return count
}

func validateOpenAIResponsesNativeImageRouteAccount(account *Account) error {
	if account == nil || account.IsOpenAIFireFly() {
		return nil
	}
	// OAuth accounts on the Responses image route carry native capability
	// implicitly; it is a route selection, not an API-key credential flag.
	if account.IsOpenAIOAuth() && account.ResolveOpenAIWebBackendRoute() == OpenAIImagesOAuthRouteResponses {
		return nil
	}
	if !account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative) {
		return fmt.Errorf("responses image native route requires responses_native capability")
	}
	return nil
}

func planOpenAIResponsesImageRoute(task *OpenAIImageTask, forceBackend bool, account *Account, avoidFireFly bool) (OpenAIImageRoutePlan, error) {
	if openAIImagesRequestRequiresNativeEndpoint(task.ToImagesRequest()) {
		if forceBackend || (IsOpenAIWebBackendSVGTask(task) && !openAIImageTaskHasNativeMappedModel(task, account)) || (account != nil && account.IsOpenAIOAuth() && account.ResolveOpenAIWebBackendRoute() == OpenAIWebBackendRoute) {
			return planOpenAIResponsesImageBackendRoute(task, account)
		}
		if account == nil {
			capability, err := validateOpenAIResponsesToImagesFallbackTask(task)
			if err != nil {
				return OpenAIImageRoutePlan{}, err
			}
			return OpenAIImageRoutePlan{Downstream: OpenAIImageProtocolResponses, Upstream: OpenAIImageProtocolImages,
				SelectorKind: OpenAIImageAccountSelectorImages, ImagesCapability: OpenAIImagesCapabilityNative,
				APIKeyImagesEndpointCapability: capability, Transport: OpenAIUpstreamTransportHTTPSSE}, nil
		}
		if account.IsOpenAIApiKey() {
			return planOpenAIResponsesToImagesFallbackRoute(task, account)
		}
		if canUseOpenAICodexImages(task, account) {
			return OpenAIImageRoutePlan{Downstream: OpenAIImageProtocolResponses, Upstream: OpenAIImageProtocolImages,
				SelectorKind: OpenAIImageAccountSelectorImages, ImagesCapability: OpenAIImagesCapabilityNative,
				Transport: OpenAIUpstreamTransportHTTPSSE}, nil
		}
		return OpenAIImageRoutePlan{}, fmt.Errorf("account has no compatible Images or WebBackend route for GIF/SVG or native author/frame controls")
	}
	if account.IsOpenAIFireFly() {
		return planOpenAIFireFlyImageRoute(OpenAIImageProtocolResponses), nil
	}
	if forceBackend && task.OpenAIImagePreuploadBinding() != nil {
		return planOpenAIResponsesImageBackendRoute(task, account)
	}
	nativePlan := OpenAIImageRoutePlan{
		Downstream:         OpenAIImageProtocolResponses,
		Upstream:           OpenAIImageProtocolResponses,
		SelectorKind:       OpenAIImageAccountSelectorEndpoint,
		ImagesCapability:   OpenAIImagesCapabilityNative,
		EndpointCapability: OpenAIEndpointCapabilityResponsesNative,
		Transport:          OpenAIUpstreamTransportHTTPSSE,
	}
	if forceBackend {
		backendPlan, err := planOpenAIResponsesImageBackendRoute(task, account)
		if err == nil {
			return backendPlan, nil
		}
		if account != nil && !(avoidFireFly && (account.IsOpenAIApiKey() || account.ResolveOpenAIWebBackendRoute() == OpenAIImagesOAuthRouteResponses)) {
			return OpenAIImageRoutePlan{}, err
		}
		if err := validateOpenAIResponsesNativeImageRouteAccount(account); err != nil {
			return OpenAIImageRoutePlan{}, err
		}
		return nativePlan, nil
	}
	if err := validateOpenAIResponsesNativeImageRouteAccount(account); err != nil {
		return OpenAIImageRoutePlan{}, err
	}
	if isOpenAIImage4KRequest(task) {
		return nativePlan, nil
	}

	return nativePlan, nil
}

func planOpenAIResponsesImageBackendRoute(task *OpenAIImageTask, account *Account) (OpenAIImageRoutePlan, error) {
	if err := ensureOpenAIWebBackendEnabledForOAuthAccount(account); err != nil {
		return OpenAIImageRoutePlan{}, err
	}
	if _, err := PrepareOpenAIImageBackendRouteTask(task); err != nil {
		return OpenAIImageRoutePlan{}, err
	}
	return OpenAIImageRoutePlan{
		Downstream:       OpenAIImageProtocolResponses,
		Upstream:         OpenAIImageProtocolBackend,
		SelectorKind:     OpenAIImageAccountSelectorImages,
		ImagesCapability: OpenAIImagesCapabilityBasic,
		Transport:        OpenAIUpstreamTransportHTTPSSE,
	}, nil
}

func isOpenAIImage4KRequest(task *OpenAIImageTask) bool {
	if task == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(task.SizeTier), "4K") {
		return true
	}
	if strings.TrimSpace(task.Size) == "" {
		return false
	}
	return normalizeOpenAIImageSizeTier(task.Size) == "4K"
}

func planOpenAIChatCompletionsImageRoute(task *OpenAIImageTask, account *Account) (OpenAIImageRoutePlan, error) {
	if IsOpenAIWebBackendSVGTask(task) && account == nil {
		plan, err := planOpenAIResponsesImageBackendRoute(task, nil)
		plan.Downstream = OpenAIImageProtocolChatCompletions
		return plan, err
	}
	if openAIImagesRequestRequiresNativeEndpoint(task.ToImagesRequest()) && account != nil && account.IsOpenAIApiKey() {
		plan, err := planOpenAIResponsesToImagesFallbackRoute(task, account)
		plan.Downstream = OpenAIImageProtocolChatCompletions
		return plan, err
	}
	if account.IsOpenAIFireFly() {
		return planOpenAIFireFlyImageRoute(OpenAIImageProtocolChatCompletions), nil
	}
	plan := OpenAIImageRoutePlan{
		Downstream:         OpenAIImageProtocolChatCompletions,
		Upstream:           OpenAIImageProtocolResponses,
		SelectorKind:       OpenAIImageAccountSelectorEndpoint,
		EndpointCapability: OpenAIEndpointCapabilityResponsesNative,
		Transport:          OpenAIUpstreamTransportHTTPSSE,
	}
	if account == nil {
		return plan, nil
	}
	if !account.IsOpenAI() {
		return OpenAIImageRoutePlan{}, fmt.Errorf("openai image route planner requires an openai account")
	}
	if account.IsOpenAIApiKey() {
		return plan, nil
	}
	if !account.IsOpenAIOAuth() {
		return OpenAIImageRoutePlan{}, fmt.Errorf("unsupported openai image account type: %s", account.Type)
	}

	switch account.ResolveOpenAIWebBackendRoute() {
	case OpenAIWebBackendRoute:
		if err := ensureOpenAIWebBackendEnabled(account); err != nil {
			return OpenAIImageRoutePlan{}, err
		}
		if _, err := PrepareOpenAIImageBackendRouteTask(task); err != nil {
			return OpenAIImageRoutePlan{}, err
		}
		return OpenAIImageRoutePlan{
			Downstream:       OpenAIImageProtocolChatCompletions,
			Upstream:         OpenAIImageProtocolBackend,
			SelectorKind:     OpenAIImageAccountSelectorImages,
			ImagesCapability: OpenAIImagesCapabilityBasic,
			Transport:        OpenAIUpstreamTransportHTTPSSE,
		}, nil
	case OpenAIImagesOAuthRouteResponses:
		return plan, nil
	default:
		return OpenAIImageRoutePlan{}, fmt.Errorf("unsupported openai oauth images route: %s", account.ResolveOpenAIWebBackendRoute())
	}
}

func planOpenAIFireFlyImageRoute(downstream OpenAIImageProtocol) OpenAIImageRoutePlan {
	return OpenAIImageRoutePlan{
		Downstream:       downstream,
		Upstream:         OpenAIImageProtocolFireFly,
		SelectorKind:     OpenAIImageAccountSelectorImages,
		ImagesCapability: OpenAIImagesCapabilityBasic,
		Transport:        OpenAIUpstreamTransportHTTPSSE,
	}
}

func resolveOpenAIImageRoutePlanImagesCapability(task *OpenAIImageTask) OpenAIImagesCapability {
	if task != nil && task.ImagesCapability != "" {
		return task.ImagesCapability
	}
	imagesRequest := task.ToImagesRequest()
	if imagesRequest == nil {
		return OpenAIImagesCapabilityNative
	}
	if strings.TrimSpace(imagesRequest.Size) != "" {
		imagesRequest.ExplicitSize = true
	}
	imagesRequest.RequiredCapability = classifyOpenAIImagesCapability(imagesRequest)
	return imagesRequest.RequiredCapability
}

func ResolveOpenAIImageTaskEndpointCapability(task *OpenAIImageTask) OpenAIEndpointCapability {
	if task == nil {
		return OpenAIEndpointCapabilityAny
	}
	switch normalizeOpenAIImagesEndpointPath(task.Endpoint) {
	case openAIImagesGenerationsEndpoint:
		return OpenAIEndpointCapabilityImagesGenerations
	case openAIImagesEditsEndpoint:
		return OpenAIEndpointCapabilityImagesEdits
	default:
		return OpenAIEndpointCapabilityAny
	}
}

func planOpenAIImagesRoute(task *OpenAIImageTask, account *Account, avoidFireFly bool) (OpenAIImageRoutePlan, error) {
	capability := resolveOpenAIImageRoutePlanImagesCapability(task)
	apiKeyEndpointCapability := ResolveOpenAIImageTaskEndpointCapability(task)
	upstream := OpenAIImageProtocolImages
	selector := OpenAIImageAccountSelectorImages
	endpointCapability := OpenAIEndpointCapabilityAny

	plan := OpenAIImageRoutePlan{
		Downstream:                     OpenAIImageProtocolImages,
		Upstream:                       upstream,
		SelectorKind:                   selector,
		ImagesCapability:               capability,
		EndpointCapability:             endpointCapability,
		APIKeyImagesEndpointCapability: apiKeyEndpointCapability,
		Transport:                      OpenAIUpstreamTransportHTTPSSE,
	}
	if account == nil {
		if IsOpenAIWebBackendSVGTask(task) {
			if _, err := PrepareOpenAIImageBackendRouteTask(task); err != nil {
				return OpenAIImageRoutePlan{}, err
			}
			plan.Upstream = OpenAIImageProtocolBackend
			plan.ImagesCapability = OpenAIImagesCapabilityBasic
			plan.APIKeyImagesEndpointCapability = OpenAIEndpointCapabilityAny
		}
		return plan, nil
	}
	if account.IsOpenAIFireFly() {
		return planOpenAIFireFlyImageRoute(OpenAIImageProtocolImages), nil
	}
	if !account.IsOpenAI() {
		return OpenAIImageRoutePlan{}, fmt.Errorf("openai image route planner requires an openai account")
	}
	if account.IsOpenAIApiKey() {
		if apiKeyEndpointCapability == OpenAIEndpointCapabilityAny || account.SupportsOpenAIEndpointCapability(apiKeyEndpointCapability) {
			return plan, nil
		}
		if account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityResponsesNative) {
			plan.Upstream = OpenAIImageProtocolResponses
			plan.SelectorKind = OpenAIImageAccountSelectorEndpoint
			plan.EndpointCapability = OpenAIEndpointCapabilityResponsesNative
			plan.APIKeyImagesEndpointCapability = OpenAIEndpointCapabilityAny
			if plan.ImagesCapability == OpenAIImagesCapabilityBasic {
				plan.ImagesCapability = OpenAIImagesCapabilityNative
			}
			return plan, nil
		}
		return OpenAIImageRoutePlan{}, fmt.Errorf("openai api key account does not support %s", apiKeyEndpointCapability)
	}
	if !account.IsOpenAIOAuth() {
		return OpenAIImageRoutePlan{}, fmt.Errorf("unsupported openai image account type: %s", account.Type)
	}
	plan.APIKeyImagesEndpointCapability = OpenAIEndpointCapabilityAny

	switch account.ResolveOpenAIWebBackendRoute() {
	case OpenAIWebBackendRoute:
		if isOpenAIImageAnimatedOrVectorFormat(task.OutputFormat) {
			if _, err := prepareOpenAIImageBackendRoutePlanTask(task); err != nil {
				return OpenAIImageRoutePlan{}, err
			}
			if err := ensureOpenAIWebBackendEnabled(account); err != nil {
				return OpenAIImageRoutePlan{}, err
			}
			plan.Upstream = OpenAIImageProtocolBackend
			plan.ImagesCapability = OpenAIImagesCapabilityBasic
			return plan, nil
		}
		if avoidFireFly {
			if err := ensureOpenAIWebBackendEnabled(account); err != nil {
				return OpenAIImageRoutePlan{}, err
			}
			plan.Upstream = OpenAIImageProtocolBackend
			plan.SelectorKind = OpenAIImageAccountSelectorImages
			plan.ImagesCapability = OpenAIImagesCapabilityBasic
			plan.EndpointCapability = OpenAIEndpointCapabilityAny
			return plan, nil
		}
		if capability != OpenAIImagesCapabilityBasic {
			return OpenAIImageRoutePlan{}, fmt.Errorf("openai oauth backend images route requires basic image capability")
		}
		if err := ensureOpenAIWebBackendEnabled(account); err != nil {
			return OpenAIImageRoutePlan{}, err
		}
		plan.Upstream = OpenAIImageProtocolBackend
		plan.ImagesCapability = OpenAIImagesCapabilityBasic
		return plan, nil
	case OpenAIImagesOAuthRouteResponses:
		if canUseOpenAICodexImages(task, account) {
			plan.Upstream = OpenAIImageProtocolImages
			return plan, nil
		}
		model := resolveOpenAIImageNativeAPIUpstreamModel(account, resolveOpenAIImageTaskRequestModel(task))
		if requiresCodexDirectImages(model) {
			return OpenAIImageRoutePlan{}, fmt.Errorf("image model %s requires the native Images endpoint and cannot use Codex Responses", model)
		}
		plan.Upstream = OpenAIImageProtocolResponses
		if avoidFireFly {
			plan.SelectorKind = OpenAIImageAccountSelectorEndpoint
			plan.EndpointCapability = OpenAIEndpointCapabilityResponsesNative
			if plan.ImagesCapability == OpenAIImagesCapabilityBasic {
				plan.ImagesCapability = OpenAIImagesCapabilityNative
			}
		}
		return plan, nil
	default:
		return OpenAIImageRoutePlan{}, fmt.Errorf("unsupported openai oauth images route: %s", account.ResolveOpenAIWebBackendRoute())
	}
}
