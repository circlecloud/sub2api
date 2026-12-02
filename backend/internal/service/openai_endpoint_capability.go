package service

import (
	"errors"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
)

const (
	// OpenAISelectionFailureReasonEndpointIncompatible 表示账号与当前入口能力不兼容。
	OpenAISelectionFailureReasonEndpointIncompatible = "endpoint_incompatible"
	// OpenAISelectionFailureReasonModelUnsupported 表示没有候选账号支持请求模型。
	OpenAISelectionFailureReasonModelUnsupported = "model_unsupported"
	// OpenAISelectionFailureReasonChannelModelRestricted 表示渠道模型策略拒绝了请求。
	OpenAISelectionFailureReasonChannelModelRestricted = "channel_model_restricted"
	// OpenAISelectionFailureReasonImageCapabilityMismatch 表示候选账号缺少请求所需图片能力。
	OpenAISelectionFailureReasonImageCapabilityMismatch = "image_capability_mismatch"
)

// OpenAIEndpointCapability 表示某个 OpenAI 入口所要求的上游协议能力。
type OpenAIEndpointCapability string

// OpenAIEndpointSupportState preserves the distinction between an endpoint
// capability that was explicitly enabled, explicitly disabled, or never
// configured. The unknown state is important for legacy text behavior while
// experimental Images fallback must fail closed unless support is explicit.
type OpenAIEndpointSupportState string

const (
	OpenAIEndpointSupportUnknown     OpenAIEndpointSupportState = "unknown"
	OpenAIEndpointSupportUnsupported OpenAIEndpointSupportState = "unsupported"
	OpenAIEndpointSupportSupported   OpenAIEndpointSupportState = "supported"
)

const (
	OpenAIEndpointCapabilityAny               OpenAIEndpointCapability = ""
	OpenAIEndpointCapabilityChatCompletions   OpenAIEndpointCapability = "chat_completions"
	OpenAIEndpointCapabilityEmbeddings        OpenAIEndpointCapability = "embeddings"
	OpenAIEndpointCapabilityImagesGenerations OpenAIEndpointCapability = "images_generations"
	OpenAIEndpointCapabilityImagesEdits       OpenAIEndpointCapability = "images_edits"
	OpenAIEndpointCapabilitySeedream          OpenAIEndpointCapability = "seedream"
	OpenAIEndpointCapabilityAlphaSearch       OpenAIEndpointCapability = "alpha_search"
	OpenAIEndpointCapabilityLive              OpenAIEndpointCapability = "live"
	// OpenAIEndpointCapabilityGrokMediaGeneration keeps new image/video generation
	// away from Grok accounts explicitly disabled by operators or entitlement probes.
	OpenAIEndpointCapabilityGrokMediaGeneration OpenAIEndpointCapability = "grok_media_generation"
	OpenAIEndpointCapabilityFiles               OpenAIEndpointCapability = "files"
	OpenAIEndpointCapabilityResponses           OpenAIEndpointCapability = "responses"
	OpenAIEndpointCapabilityResponsesNative     OpenAIEndpointCapability = "responses_native"
	OpenAIEndpointCapabilityMessages            OpenAIEndpointCapability = "messages"
	OpenAIEndpointCapabilityResponsesCompact    OpenAIEndpointCapability = "responses_compact"
	OpenAIEndpointCapabilityResponsesWebSocket  OpenAIEndpointCapability = "responses_websocket"
)

var defaultOpenAIAPIKeyEndpointCapabilities = [...]OpenAIEndpointCapability{
	OpenAIEndpointCapabilityChatCompletions,
	OpenAIEndpointCapabilityEmbeddings,
	OpenAIEndpointCapabilityImagesGenerations,
	OpenAIEndpointCapabilityImagesEdits,
}

func defaultOpenAIAPIKeyEndpointCapabilitySet() map[string]bool {
	result := make(map[string]bool, len(defaultOpenAIAPIKeyEndpointCapabilities))
	for _, capability := range defaultOpenAIAPIKeyEndpointCapabilities {
		result[string(capability)] = true
	}
	return result
}

func isConfigurableOpenAIAPIKeyEndpointCapability(capability string) bool {
	switch OpenAIEndpointCapability(capability) {
	case OpenAIEndpointCapabilityChatCompletions,
		OpenAIEndpointCapabilityEmbeddings,
		OpenAIEndpointCapabilityImagesGenerations,
		OpenAIEndpointCapabilityImagesEdits,
		OpenAIEndpointCapabilitySeedance,
		OpenAIEndpointCapabilitySeedream:
		return true
	default:
		return false
	}
}

func normalizeOpenAIEndpointCapability(capability OpenAIEndpointCapability) OpenAIEndpointCapability {
	switch capability {
	case OpenAIEndpointCapabilityChatCompletions,
		OpenAIEndpointCapabilityEmbeddings,
		OpenAIEndpointCapabilityImagesGenerations,
		OpenAIEndpointCapabilityImagesEdits,
		OpenAIEndpointCapabilitySeedance,
		OpenAIEndpointCapabilitySeedream,
		OpenAIEndpointCapabilityAlphaSearch,
		OpenAIEndpointCapabilityLive,
		OpenAIEndpointCapabilityGrokMediaGeneration,
		OpenAIEndpointCapabilityFiles,
		OpenAIEndpointCapabilityResponses,
		OpenAIEndpointCapabilityResponsesNative,
		OpenAIEndpointCapabilityMessages,
		OpenAIEndpointCapabilityResponsesCompact,
		OpenAIEndpointCapabilityResponsesWebSocket:
		return capability
	default:
		return OpenAIEndpointCapabilityAny
	}
}

func IsOpenAIAPIKeyChatCompletionsOnlyUpstream(account *Account) bool {
	return account != nil && account.IsOpenAIApiKey() && !openai_compat.ShouldUseResponsesAPI(account.Extra)
}

// OpenAIEndpointCapabilitySupport reports the effective API-key configuration
// state for one configurable endpoint. Missing, null, empty, or otherwise
// ineffective configuration resolves to the default API-key capability set.
func (a *Account) OpenAIEndpointCapabilitySupport(capability OpenAIEndpointCapability) OpenAIEndpointSupportState {
	capability = normalizeOpenAIEndpointCapability(capability)
	if capability == OpenAIEndpointCapabilityAny || a == nil {
		return OpenAIEndpointSupportUnsupported
	}
	if a.IsOpenAISiwc() {
		if a.SupportsOpenAIEndpointCapability(capability) {
			return OpenAIEndpointSupportSupported
		}
		return OpenAIEndpointSupportUnsupported
	}
	if capability == OpenAIEndpointCapabilitySeedream && (!a.IsOpenAIApiKey() || a.IsShadow()) {
		return OpenAIEndpointSupportUnsupported
	}
	if capability == OpenAIEndpointCapabilitySeedance {
		// Seedance is opt-in and cannot inherit credentials from a shadow.
		if !a.IsOpenAIApiKey() || a.IsShadow() || strings.TrimSpace(a.GetCredential("base_url")) == "" {
			return OpenAIEndpointSupportUnsupported
		}
	}
	if capability == OpenAIEndpointCapabilityImagesGenerations || capability == OpenAIEndpointCapabilityImagesEdits {
		if a.IsBasispointsExcelShadow() && len(a.GetModelMapping()) > 0 {
			return OpenAIEndpointSupportSupported
		}
		if !a.IsOpenAIApiKey() {
			return OpenAIEndpointSupportUnsupported
		}
	}
	return a.openAIEndpointCapabilityExplicitState(string(capability))
}

// SupportsOpenAIEndpointCapability 返回账号是否兼容指定 OpenAI 入口。
//
// 说明：
// - 常规 /v1/responses 允许 chat_completions 上游（由兼容层兜底）
// - 依赖原生 Responses 状态语义的 /v1/responses 请求不允许 chat-only 账号
// - /v1/messages、/v1/responses/compact、Responses WebSocket 不允许 chat-only 账号
func (a *Account) SupportsOpenAIEndpointCapability(capability OpenAIEndpointCapability) bool {
	requestedCapability := capability
	capability = normalizeOpenAIEndpointCapability(capability)
	if capability == OpenAIEndpointCapabilityAny {
		return requestedCapability == OpenAIEndpointCapabilityAny
	}
	if a == nil || a.IsOpenAIFireFly() {
		return false
	}
	if a.IsOpenAISiwc() {
		switch capability {
		case OpenAIEndpointCapabilityResponses, OpenAIEndpointCapabilityResponsesNative,
			OpenAIEndpointCapabilityChatCompletions, OpenAIEndpointCapabilityMessages,
			OpenAIEndpointCapabilityResponsesWebSocket:
			return true
		default:
			return false
		}
	}
	// Seedream serves both public Images entrances through its unified upstream.
	if (capability == OpenAIEndpointCapabilityImagesGenerations || capability == OpenAIEndpointCapabilityImagesEdits) && a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedream) {
		return true
	}
	if capability == OpenAIEndpointCapabilityImagesGenerations || capability == OpenAIEndpointCapabilityImagesEdits || capability == OpenAIEndpointCapabilitySeedance || capability == OpenAIEndpointCapabilitySeedream {
		return a.OpenAIEndpointCapabilitySupport(capability) == OpenAIEndpointSupportSupported
	}
	if capability == OpenAIEndpointCapabilityLive {
		return a.Platform == PlatformOpenAI &&
			a.Type == AccountTypeOAuth &&
			!a.IsOpenAIPersonalAccessToken() &&
			!a.IsOpenAIAgentIdentity()
	}
	if capability == OpenAIEndpointCapabilityFiles {
		return a.IsOpenAI()
	}
	if !a.IsOpenAICompatible() {
		return false
	}
	if a.IsGrok() {
		switch capability {
		case OpenAIEndpointCapabilityChatCompletions, OpenAIEndpointCapabilityResponses:
			return true
		case OpenAIEndpointCapabilityGrokMediaGeneration:
			eligible, reason := a.GrokMediaGenerationEligibility()
			return eligible || reason == "billing_unobserved"
		default:
			return false
		}
	}
	if !a.IsOpenAI() {
		// Compatible providers retain the upstream text capability contract.
		switch capability {
		case OpenAIEndpointCapabilityChatCompletions:
		case OpenAIEndpointCapabilityResponses:
			if a.Type == AccountTypeAPIKey && !openai_compat.ShouldUseResponsesAPI(a.Extra) {
				return false
			}
			capability = OpenAIEndpointCapabilityChatCompletions
		case OpenAIEndpointCapabilityAlphaSearch:
			if a.Type != AccountTypeOAuth && a.Type != AccountTypeAPIKey {
				return false
			}
		case OpenAIEndpointCapabilityEmbeddings:
			if a.Type != AccountTypeAPIKey {
				return false
			}
		case OpenAIEndpointCapabilityResponsesNative, OpenAIEndpointCapabilityMessages,
			OpenAIEndpointCapabilityResponsesCompact, OpenAIEndpointCapabilityResponsesWebSocket:
			// Local text adapters use the existing text-generation capability contract.
			configured, found := a.openAIEndpointCapabilitySet()
			return !found || configured[string(capability)] || configured[string(OpenAIEndpointCapabilityChatCompletions)]
		default:
			return false
		}
		configured, found := a.openAIEndpointCapabilitySet()
		if !found {
			return true
		}
		return configured[string(capability)] || (capability == OpenAIEndpointCapabilityAlphaSearch && configured[string(OpenAIEndpointCapabilityChatCompletions)])
	}
	if capability == OpenAIEndpointCapabilityAlphaSearch && !IsOpenAIChatGPTCodexAccount(a) && a.Type != AccountTypeAPIKey {
		return false
	}
	if a.IsOpenAIBackendImageLogin() && !IsOpenAIChatGPTCodexAccount(a) {
		return false
	}
	if capability == OpenAIEndpointCapabilityEmbeddings && a.Type != AccountTypeAPIKey {
		return false
	}
	if configured, found := a.openAIEndpointCapabilitySet(); found {
		switch capability {
		case OpenAIEndpointCapabilityChatCompletions,
			OpenAIEndpointCapabilityEmbeddings:
			return configured[string(capability)]
		case OpenAIEndpointCapabilityAlphaSearch:
			return configured[string(capability)] || configured[string(OpenAIEndpointCapabilityChatCompletions)]
		case OpenAIEndpointCapabilityResponses:
			return configured[string(OpenAIEndpointCapabilityResponses)] || configured[string(OpenAIEndpointCapabilityChatCompletions)]
		case OpenAIEndpointCapabilityResponsesNative,
			OpenAIEndpointCapabilityMessages,
			OpenAIEndpointCapabilityResponsesCompact,
			OpenAIEndpointCapabilityResponsesWebSocket:
			textGenerationEnabled := configured[string(OpenAIEndpointCapabilityChatCompletions)]
			return (configured[string(capability)] || textGenerationEnabled) && !IsOpenAIAPIKeyChatCompletionsOnlyUpstream(a)
		default:
			return false
		}
	}
	switch capability {
	case OpenAIEndpointCapabilityChatCompletions,
		OpenAIEndpointCapabilityEmbeddings,
		OpenAIEndpointCapabilityAlphaSearch,
		OpenAIEndpointCapabilityResponses:
		return true
	case OpenAIEndpointCapabilityResponsesNative,
		OpenAIEndpointCapabilityMessages,
		OpenAIEndpointCapabilityResponsesCompact,
		OpenAIEndpointCapabilityResponsesWebSocket:
		return !IsOpenAIAPIKeyChatCompletionsOnlyUpstream(a)
	default:
		return false
	}
}

// SupportsOpenAIResponsesImagesFallback reports whether this account may be
// used as an Images API fallback after the native Responses pool is exhausted.
// Images fallback eligibility is intentionally independent of ResponsesNative:
// an API key may support both protocols and should remain eligible for the
// corresponding Images endpoint.
func (a *Account) SupportsOpenAIResponsesImagesFallback(requiredImagesCapability OpenAIEndpointCapability) bool {
	requiredImagesCapability = normalizeOpenAIEndpointCapability(requiredImagesCapability)
	if requiredImagesCapability != OpenAIEndpointCapabilityImagesGenerations && requiredImagesCapability != OpenAIEndpointCapabilityImagesEdits {
		return false
	}
	return a != nil &&
		a.IsOpenAIApiKey() &&
		a.SupportsOpenAIEndpointCapability(requiredImagesCapability)
}

// ShouldTryOpenAIResponsesImagesFallbackAfterSelectionError reports whether a
// native Responses selection failure is a soft capability miss. Request,
// permission, and parameter errors are intentionally excluded.
func ShouldTryOpenAIResponsesImagesFallbackAfterSelectionError(err error) bool {
	if err == nil {
		return false
	}
	reason, _, ok := OpenAIAccountSelectionFailure(err)
	if !ok {
		return errors.Is(err, ErrNoAvailableAccounts)
	}
	switch reason {
	case OpenAISelectionFailureReasonEndpointIncompatible,
		OpenAISelectionFailureReasonImageCapabilityMismatch:
		return true
	default:
		return false
	}
}

func ResolveOpenAIEndpointCapabilityClientMessage(failureReason string, capability OpenAIEndpointCapability) string {
	if strings.TrimSpace(failureReason) != OpenAISelectionFailureReasonEndpointIncompatible {
		return ""
	}
	switch normalizeOpenAIEndpointCapability(capability) {
	case OpenAIEndpointCapabilityResponsesNative:
		return "No available OpenAI accounts support native /v1/responses semantics; chat_completions upstream accounts are incompatible."
	case OpenAIEndpointCapabilityMessages:
		return "No available OpenAI accounts support /v1/messages; chat_completions upstream accounts are incompatible."
	case OpenAIEndpointCapabilityResponsesCompact:
		return "No available OpenAI accounts support /v1/responses/compact; chat_completions upstream accounts are incompatible."
	case OpenAIEndpointCapabilityResponsesWebSocket:
		return "No available OpenAI accounts support Responses WebSocket; chat_completions upstream accounts are incompatible."
	default:
		return ""
	}
}

func ResolveOpenAIEndpointCapabilityCloseReason(failureReason string, capability OpenAIEndpointCapability) string {
	return ResolveOpenAIEndpointCapabilityCloseReasonForModel(failureReason, capability, "")
}

func ResolveOpenAIEndpointCapabilityCloseReasonForModel(failureReason string, capability OpenAIEndpointCapability, requestedModel string) string {
	failureReason = strings.TrimSpace(failureReason)
	capability = normalizeOpenAIEndpointCapability(capability)
	if failureReason == OpenAISelectionFailureReasonModelUnsupported && capability == OpenAIEndpointCapabilityResponsesWebSocket {
		requestedModel = strings.TrimSpace(requestedModel)
		if requestedModel == "" {
			return "Requested model is not supported by available Responses WebSocket accounts"
		}
		return "Requested model " + requestedModel + " is not supported by available Responses WebSocket accounts"
	}
	if failureReason != OpenAISelectionFailureReasonEndpointIncompatible {
		return ""
	}
	switch capability {
	case OpenAIEndpointCapabilityResponsesWebSocket:
		return "Responses WebSocket is not supported for chat_completions upstream accounts"
	default:
		return ResolveOpenAIEndpointCapabilityClientMessage(failureReason, capability)
	}
}
