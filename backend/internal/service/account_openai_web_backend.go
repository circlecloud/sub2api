package service

const openAIOAuthWebBackendEnabledExtraKey = "openai_oauth_web_backend_enabled"

// IsOpenAIWebBackendEnabled reports whether an OpenAI account may participate
// in the ChatGPT web-backend scheduler.
//
// OpenAI Web accounts are always eligible when active and schedulable.
// OAuth accounts prefer accounts.extra.openai_oauth_web_backend_enabled (bool).
// When the web key is missing, accounts.extra.openai_oauth_images_backend_enabled
// remains a legacy compatibility fallback. API Key accounts never participate.
func (a *Account) IsOpenAIWebBackendEnabled() bool {
	if a == nil || !a.IsOpenAI() {
		return false
	}
	if IsOpenAIWebAccount(a) {
		return true
	}
	if a.Type != AccountTypeOAuth || a.Extra == nil {
		return false
	}
	if enabled, ok := a.Extra[openAIOAuthWebBackendEnabledExtraKey].(bool); ok {
		return enabled
	}
	if _, exists := a.Extra[openAIOAuthWebBackendEnabledExtraKey]; exists {
		return false
	}
	enabled, ok := a.Extra[openAIOAuthImagesBackendEnabledExtraKey].(bool)
	return ok && enabled
}
