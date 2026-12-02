package service

import (
	"context"
	"strings"
)

// AccountInterfaceCapability describes which external API surface a request needs.
// Group.Platform is the external interface; Account.Platform is the real upstream provider.
type AccountInterfaceCapability string

const (
	AccountInterfaceCapabilityText                 AccountInterfaceCapability = "text"
	AccountInterfaceCapabilityAnthropicMessages    AccountInterfaceCapability = "anthropic_messages"
	AccountInterfaceCapabilityAnthropicCountTokens AccountInterfaceCapability = "anthropic_count_tokens"
	AccountInterfaceCapabilityOpenAIChat           AccountInterfaceCapability = "openai_chat"
	AccountInterfaceCapabilityOpenAIResponses      AccountInterfaceCapability = "openai_responses"
	AccountInterfaceCapabilityOpenAIImages         AccountInterfaceCapability = "openai_images"
	AccountInterfaceCapabilityOpenAIWebBackend     AccountInterfaceCapability = "openai_web_backend"
	AccountInterfaceCapabilityOpenAICompact        AccountInterfaceCapability = "openai_compact"
	AccountInterfaceCapabilityOpenAIWebSocket      AccountInterfaceCapability = "openai_ws"
	AccountInterfaceCapabilityOpenAIPrevious       AccountInterfaceCapability = "openai_previous_response"
	AccountInterfaceCapabilityKiroNative           AccountInterfaceCapability = "kiro_native"
)

type accountInterfaceCapabilityContextKey struct{}

// WithAccountInterfaceCapability annotates a request context with the external
// interface capability required by the current gateway route.
func WithAccountInterfaceCapability(ctx context.Context, capability AccountInterfaceCapability) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if capability == "" {
		return ctx
	}
	return context.WithValue(ctx, accountInterfaceCapabilityContextKey{}, capability)
}

func AccountInterfaceCapabilityFromContext(ctx context.Context, fallback AccountInterfaceCapability) AccountInterfaceCapability {
	if ctx != nil {
		if capability, ok := ctx.Value(accountInterfaceCapabilityContextKey{}).(AccountInterfaceCapability); ok && capability != "" {
			return capability
		}
	}
	return fallback
}

func defaultAccountInterfaceCapability(interfacePlatform string) AccountInterfaceCapability {
	switch strings.TrimSpace(interfacePlatform) {
	case PlatformOpenAI:
		return AccountInterfaceCapabilityText
	case PlatformAnthropic:
		return AccountInterfaceCapabilityAnthropicMessages
	case PlatformKiro:
		return AccountInterfaceCapabilityKiroNative
	default:
		return AccountInterfaceCapabilityText
	}
}

// AccountCandidatePlatformsForInterface returns upstream account platforms that
// may be queried for a group/interface platform and capability.
func AccountCandidatePlatformsForInterface(interfacePlatform string, capability AccountInterfaceCapability, hasForcePlatform bool) []string {
	interfacePlatform = strings.TrimSpace(interfacePlatform)
	if capability == "" {
		capability = defaultAccountInterfaceCapability(interfacePlatform)
	}
	if hasForcePlatform {
		return []string{interfacePlatform}
	}
	switch interfacePlatform {
	case PlatformAnthropic:
		switch capability {
		case AccountInterfaceCapabilityAnthropicCountTokens:
			return []string{PlatformAnthropic, PlatformAntigravity}
		case AccountInterfaceCapabilityAnthropicMessages, AccountInterfaceCapabilityText:
			return []string{PlatformAnthropic, PlatformAntigravity}
		default:
			return []string{PlatformAnthropic, PlatformAntigravity}
		}
	case PlatformOpenAI:
		return []string{PlatformOpenAI}

	case PlatformGemini:
		return []string{PlatformGemini, PlatformAntigravity}
	case PlatformKiro:
		return []string{PlatformKiro}
	case PlatformAntigravity:
		return []string{PlatformAntigravity}
	default:
		if interfacePlatform == "" {
			return nil
		}
		return []string{interfacePlatform}
	}
}

// AccountCanServeInterface checks a real upstream account against an external
// group/interface platform and route capability.
func AccountCanServeInterface(account *Account, interfacePlatform string, capability AccountInterfaceCapability, useMixed bool) bool {
	if account == nil {
		return false
	}
	interfacePlatform = strings.TrimSpace(interfacePlatform)
	if capability == "" {
		capability = defaultAccountInterfaceCapability(interfacePlatform)
	}

	if account.Platform == PlatformKiro {
		if interfacePlatform != PlatformKiro {
			return false
		}
		switch capability {
		case AccountInterfaceCapabilityKiroNative, AccountInterfaceCapabilityText,
			AccountInterfaceCapabilityAnthropicMessages, AccountInterfaceCapabilityOpenAIChat, AccountInterfaceCapabilityOpenAIResponses:
			return true
		default:
			return false
		}
	}

	if account.Platform == PlatformAntigravity {
		if interfacePlatform == PlatformAntigravity {
			return true
		}
		if useMixed && account.IsMixedSchedulingEnabled() && (interfacePlatform == PlatformAnthropic || interfacePlatform == PlatformGemini) {
			return true
		}
		return false
	}

	switch account.Platform {
	case PlatformOpenAI:
		if interfacePlatform != PlatformOpenAI {
			return false
		}
		if account.IsOpenAIFireFly() {
			return capability == AccountInterfaceCapabilityOpenAIImages
		}
		if isOpenAIBackendOnlyWebAccount(account) {
			return capability == AccountInterfaceCapabilityOpenAIWebBackend || capability == AccountInterfaceCapabilityOpenAIImages
		}
		if capability == AccountInterfaceCapabilityOpenAIWebBackend {
			return account.IsOpenAIWebBackendEnabled()
		}
		return true
	case PlatformAnthropic:
		return interfacePlatform == PlatformAnthropic
	case PlatformGemini:
		return interfacePlatform == PlatformGemini
	default:
		return account.Platform == interfacePlatform
	}
}

func filterAccountsForInterface(accounts []Account, interfacePlatform string, capability AccountInterfaceCapability, useMixed bool) []Account {
	if len(accounts) == 0 {
		return accounts
	}
	filtered := make([]Account, 0, len(accounts))
	for _, account := range accounts {
		acc := account
		if AccountCanServeInterface(&acc, interfacePlatform, capability, useMixed) {
			filtered = append(filtered, account)
		}
	}
	return filtered
}

func accountInterfaceCapabilityFromOpenAIRequest(req OpenAIAccountScheduleRequest) AccountInterfaceCapability {
	if strings.TrimSpace(req.PreviousResponseID) != "" {
		return AccountInterfaceCapabilityOpenAIPrevious
	}
	if req.RequiredTransport == OpenAIUpstreamTransportResponsesWebsocket || req.RequiredTransport == OpenAIUpstreamTransportResponsesWebsocketV2 {
		return AccountInterfaceCapabilityOpenAIWebSocket
	}
	if req.RequireOpenAIWebBackendEnabled {
		return AccountInterfaceCapabilityOpenAIWebBackend
	}
	if req.RequiredImageCapability != "" || req.RequireOpenAIImagesBackendEnabled {
		return AccountInterfaceCapabilityOpenAIImages
	}
	return accountInterfaceCapabilityFromOpenAIEndpoint(req.RequiredCapability, req.RequireCompact)
}

func accountInterfaceCapabilityFromOpenAIEndpoint(requiredCapability OpenAIEndpointCapability, requireCompact bool) AccountInterfaceCapability {
	if requireCompact || normalizeOpenAIEndpointCapability(requiredCapability) == OpenAIEndpointCapabilityResponsesCompact {
		return AccountInterfaceCapabilityOpenAICompact
	}
	switch normalizeOpenAIEndpointCapability(requiredCapability) {
	case OpenAIEndpointCapabilityResponsesWebSocket:
		return AccountInterfaceCapabilityOpenAIWebSocket
	case OpenAIEndpointCapabilityMessages:
		return AccountInterfaceCapabilityOpenAIResponses
	case OpenAIEndpointCapabilityResponses, OpenAIEndpointCapabilityResponsesNative:
		return AccountInterfaceCapabilityOpenAIResponses
	case OpenAIEndpointCapabilityChatCompletions, OpenAIEndpointCapabilityEmbeddings, OpenAIEndpointCapabilityFiles, OpenAIEndpointCapabilityAny:
		return AccountInterfaceCapabilityText
	default:
		return AccountInterfaceCapabilityText
	}
}

// OpenAIForwardResultFromGatewayForwardResult adapts Kiro/Gateway forwarding
// results so OpenAI-platform handlers can reuse the existing OpenAI usage path.
func OpenAIForwardResultFromGatewayForwardResult(result *ForwardResult) *OpenAIForwardResult {
	if result == nil {
		return nil
	}
	// ClaudeUsage 的 input/cache_read/cache_creation 互斥；OpenAI 记账把 InputTokens
	// 视为含缓存的总输入并扣除缓存分项，因此这里合回总数。
	totalInputTokens := result.Usage.InputTokens + result.Usage.CacheReadInputTokens + result.Usage.CacheCreationInputTokens
	usage := OpenAIUsage{
		InputTokens:              totalInputTokens,
		OutputTokens:             result.Usage.OutputTokens,
		CacheCreationInputTokens: result.Usage.CacheCreationInputTokens,
		CacheReadInputTokens:     result.Usage.CacheReadInputTokens,
		TextInputTokens:          totalInputTokens,
		TextOutputTokens:         normalizeOpenAITextOutputBreakdown(result.Usage.OutputTokens, 0, result.Usage.ImageOutputTokens, result.Usage.ThinkingTokens),
		ImageOutputTokens:        result.Usage.ImageOutputTokens,
		ThinkingTokens:           result.Usage.ThinkingTokens,
	}
	return &OpenAIForwardResult{
		RequestID:              result.RequestID,
		Usage:                  usage,
		Model:                  result.Model,
		UpstreamModel:          result.UpstreamModel,
		ReasoningEffort:        result.ReasoningEffort,
		Stream:                 result.Stream,
		Duration:               result.Duration,
		FirstTokenMs:           result.FirstTokenMs,
		FirstByteMs:            result.FirstByteMs,
		StreamFirstEventMs:     result.StreamFirstEventMs,
		ResponseHeaders:        result.ResponseHeaders.Clone(),
		ImageCount:             result.ImageCount,
		ImageInputCount:        result.ImageInputCount,
		FileInputCount:         result.FileInputCount,
		ImageSize:              result.ImageSize,
		CreditCost:             result.CreditCost,
		UpstreamUsage:          result.UpstreamUsage,
		ContextUsagePercentage: cloneFloat64Ptr(result.ContextUsagePercentage),
	}
}
