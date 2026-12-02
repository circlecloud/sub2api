//go:build unit

package service

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestShouldRetryFailoverOnSameAccountKeepsAccountPoolModeSeparateFromProxyPool(t *testing.T) {
	tests := []struct {
		name       string
		account    *Account
		statusCode int
		expected   bool
	}{
		{
			name: "apikey_pool_mode_keeps_retry_status_codes",
			account: &Account{
				Type: AccountTypeAPIKey,
				Credentials: map[string]any{
					"pool_mode":                    true,
					"pool_mode_retry_status_codes": []any{float64(502)},
				},
			},
			statusCode: http.StatusBadGateway,
			expected:   true,
		},
		{
			name: "apikey_without_account_pool_mode_does_not_retry_429_without_proxy_pool_switch",
			account: &Account{
				Type:        AccountTypeAPIKey,
				Credentials: map[string]any{},
			},
			statusCode: http.StatusTooManyRequests,
			expected:   false,
		},
		{
			name: "oauth_proxy_pool_switch_on_status_true_retries_429_without_account_pool_mode",
			account: &Account{
				Type:  AccountTypeOAuth,
				Proxy: &Proxy{Protocol: ProxyProtocolPool, PoolSwitchOnStatus: true},
			},
			statusCode: http.StatusTooManyRequests,
			expected:   true,
		},
		{
			name: "oauth_proxy_pool_switch_on_status_false_does_not_retry_429",
			account: &Account{
				Type:  AccountTypeOAuth,
				Proxy: &Proxy{Protocol: ProxyProtocolPool, PoolSwitchOnStatus: false},
			},
			statusCode: http.StatusTooManyRequests,
			expected:   false,
		},
		{
			name: "oauth_proxy_pool_switch_on_status_true_does_not_retry_unconfigured_status",
			account: &Account{
				Type:  AccountTypeOAuth,
				Proxy: &Proxy{Protocol: ProxyProtocolPool, PoolSwitchOnStatus: true},
			},
			statusCode: http.StatusBadGateway,
			expected:   false,
		},
		{
			name: "oauth_proxy_pool_switch_custom_status_retries_configured_502_without_account_pool_mode",
			account: &Account{
				Type:  AccountTypeOAuth,
				Proxy: &Proxy{Protocol: ProxyProtocolPool, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{502, 503}},
			},
			statusCode: http.StatusBadGateway,
			expected:   true,
		},
		{
			name: "oauth_proxy_pool_switch_custom_status_overrides_default_429",
			account: &Account{
				Type:  AccountTypeOAuth,
				Proxy: &Proxy{Protocol: ProxyProtocolPool, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{502, 503}},
			},
			statusCode: http.StatusTooManyRequests,
			expected:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expected, ShouldRetryFailoverOnSameAccount(tt.account, tt.statusCode))
		})
	}
}

func TestSameAccountFailoverRetryLimitSeparatesAccountPoolModeFromProxyPool(t *testing.T) {
	poolModeAccount := &Account{
		Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"pool_mode":             true,
			"pool_mode_retry_count": float64(5),
		},
	}
	proxyPoolAccount := &Account{
		Type:  AccountTypeOAuth,
		Proxy: &Proxy{Protocol: ProxyProtocolPool, PoolSwitchOnStatus: true},
	}

	require.Equal(t, 5, SameAccountFailoverRetryLimit(poolModeAccount))
	require.Equal(t, defaultSameAccountFailoverRetryCount, SameAccountFailoverRetryLimit(proxyPoolAccount))
}
