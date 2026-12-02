package service

import (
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
