package service

const (
	// defaultSameAccountFailoverRetryCount is intentionally named for generic
	// same-account failover. It currently matches the account pool-mode default,
	// but proxy-pool status-code switching does not depend on account pool-mode semantics.
	defaultSameAccountFailoverRetryCount = defaultPoolModeRetryCount
)

// ShouldRetryFailoverOnSameAccount reports whether an upstream failover error
// may be retried on the same scheduled account. Account pool-mode retry and
// proxy-pool status-code switching are intentionally independent controls.
func ShouldRetryFailoverOnSameAccount(account *Account, statusCode int) bool {
	return ShouldRetryAccountPoolModeFailover(account, statusCode) || ShouldRetryProxyPoolSwitchFailover(account, statusCode)
}

func ShouldRetryOpenAITransientProcessingOnSameAccount(account *Account, statusCode int, upstreamMsg string, responseBody []byte) bool {
	return account != nil && account.IsPoolMode() && isOpenAITransientProcessingError(statusCode, upstreamMsg, responseBody)
}

// ShouldRetryAccountPoolModeFailover is the API key/Bedrock account pool-mode
// retry rule. It must not be used for proxy pool behavior.
func ShouldRetryAccountPoolModeFailover(account *Account, statusCode int) bool {
	return account != nil && account.IsPoolMode() && account.IsPoolModeRetryableStatus(statusCode)
}

// ShouldRetryProxyPoolSwitchFailover is the proxy-pool-only rule that allows a
// same-account retry so the next attempt can switch proxy pool member.
func ShouldRetryProxyPoolSwitchFailover(account *Account, statusCode int) bool {
	return account != nil && account.Proxy != nil && account.Proxy.IsPoolSwitchStatus(statusCode)
}

// SameAccountFailoverRetryLimit returns the retry budget for same-account
// failover. Account pool-mode can override the count; proxy-pool switching uses
// the same default budget without making the account a pool-mode account.
func SameAccountFailoverRetryLimit(account *Account) int {
	if account != nil && account.IsPoolMode() {
		return account.GetPoolModeRetryCount()
	}
	return defaultSameAccountFailoverRetryCount
}
