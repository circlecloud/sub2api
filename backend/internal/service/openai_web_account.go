package service

func IsOpenAIWebAccount(account *Account) bool {
	return account != nil && account.IsOpenAI() && account.Type == AccountTypeWeb
}

// isOpenAIBackendOnlyWebAccount identifies Web accounts whose capabilities
// are the ChatGPT backend and images rather than the Codex text upstream.
func isOpenAIBackendOnlyWebAccount(account *Account) bool {
	return IsOpenAIWebAccount(account) && !IsOpenAIChatGPTCodexAccount(account)
}

// IsOpenAIChatGPTCodexAccount reports whether an account uses the ChatGPT
// Codex upstream instead of the public Platform API. Web accounts keep
// their backend-only behavior unless they explicitly use Agent Identity.
func IsOpenAIChatGPTCodexAccount(account *Account) bool {
	if account == nil || account.IsOpenAISiwc() {
		return false
	}
	if account.Type == AccountTypeOAuth {
		// Preserve legacy request-builder behavior for partially populated OpenAI
		// accounts while keeping other providers (notably Grok OAuth) separate.
		return account.Platform == "" || account.Platform == PlatformOpenAI
	}
	return IsOpenAIWebAccount(account) && account.IsOpenAIAgentIdentity()
}
