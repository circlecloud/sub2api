package service

import "strings"

func ResolveOpenAIStreamRectifierUpstreamModel(account *Account, requestedModel, defaultMappedModel string) string {
	model := resolveOpenAIForwardModel(account, strings.TrimSpace(requestedModel), strings.TrimSpace(defaultMappedModel))
	model = normalizeOpenAIModelForUpstream(account, model)
	return NormalizeOpenAIStreamRectifierModel(model)
}
