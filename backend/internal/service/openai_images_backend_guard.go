package service


const openAIWebBackendRouteDisabledMessage = "openai web backend route disabled for account"

func ensureOpenAIWebBackendEnabled(account *Account) error {
	if !isOpenAIWebBackendRouteAccount(account) || !account.IsOpenAIWebBackendEnabled() {
		return fmt.Errorf(openAIWebBackendRouteDisabledMessage)
	}
	return nil
}

func ensureOpenAIWebBackendEnabledForOAuthAccount(account *Account) error {
	if account == nil {
		return nil
	}
	return ensureOpenAIWebBackendEnabled(account)
}

func ensureOpenAIImagesBackendEnabled(account *Account) error {
	return ensureOpenAIWebBackendEnabled(account)
}

func ensureOpenAIImagesBackendEnabledForOAuthAccount(account *Account) error {
	return ensureOpenAIWebBackendEnabledForOAuthAccount(account)
}
