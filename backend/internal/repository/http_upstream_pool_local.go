package repository

import (
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const localConnectionPoolNamespace = "local-group-sharing:"

// applyLocalPoolPolicy adjusts upstream results and keeps all transport and cache
// lifecycle work in the shared upstream implementation.
func (s *httpUpstreamService) applyLocalPoolPolicy(input upstreamPoolPolicyInput, upstream upstreamPoolPolicyResult) upstreamPoolPolicyResult {
	poolGroupID := input.poolGroupID
	if input.profile == service.HTTPUpstreamProfileAntigravityIDE {
		poolGroupID = 0
	}
	if poolGroupID > 0 {
		// Let upstream resolve the configured global capacity, including defaults.
		global := s.resolvePoolSettings(input.isolation, 0)
		upstream.settings.maxIdleConns = global.maxIdleConns
		upstream.settings.maxIdleConnsPerHost = global.maxIdleConnsPerHost
		upstream.settings.maxConnsPerHost = global.maxConnsPerHost
		if input.isolation == config.ConnectionPoolIsolationAccount || input.isolation == config.ConnectionPoolIsolationAccountProxy {
			key := buildCacheKey(input.isolation, input.proxyKey, poolGroupID, input.protocolMode)
			upstream.cacheKey = "group:" + strings.TrimPrefix(key, "account:")
		}
	}
	timeoutSuffix := ""
	if poolGroupID <= 0 && input.responseHeaderTimeout > 0 {
		upstream.settings.responseHeaderTimeout = input.responseHeaderTimeout
		timeoutSuffix = fmt.Sprintf("|rht:%dms", input.responseHeaderTimeout.Milliseconds())
	}
	upstream.cacheKey = localConnectionPoolNamespace + upstream.cacheKey + timeoutSuffix
	upstream.poolKey = localConnectionPoolNamespace + buildPoolKey(upstream.settings, input.protocolMode) + timeoutSuffix
	return upstream
}
