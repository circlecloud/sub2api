//go:build unit

package service

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeProxyPoolSwitchStatusCodes(t *testing.T) {
	tests := []struct {
		name     string
		raw      []any
		expected []int
	}{
		{
			name:     "nil_uses_default_429",
			raw:      nil,
			expected: []int{429},
		},
		{
			name:     "empty_uses_default_429",
			raw:      []any{},
			expected: []int{429},
		},
		{
			name:     "normalizes_supported_number_types",
			raw:      []any{float64(503), int(502), int64(429), json.Number("520"), "529"},
			expected: []int{429, 502, 503, 520, 529},
		},
		{
			name:     "filters_invalid_values_and_dedupes",
			raw:      []any{float64(99), float64(600), "oops", float64(502), float64(502), "503"},
			expected: []int{502, 503},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expected, NormalizeProxyPoolSwitchStatusCodes(tt.raw))
		})
	}
}

func TestProxyIsPoolSwitchStatus(t *testing.T) {
	tests := []struct {
		name       string
		proxy      *Proxy
		statusCode int
		expected   bool
	}{
		{
			name:       "nil_proxy_uses_default_429_for_helper_only",
			proxy:      nil,
			statusCode: 429,
			expected:   false,
		},
		{
			name:       "unconfigured_pool_uses_default_429",
			proxy:      &Proxy{Protocol: ProxyProtocolPool, PoolSwitchOnStatus: true},
			statusCode: 429,
			expected:   true,
		},
		{
			name:       "configured_list_allows_502",
			proxy:      &Proxy{Protocol: ProxyProtocolPool, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{502, 503}},
			statusCode: 502,
			expected:   true,
		},
		{
			name:       "configured_list_overrides_default_429",
			proxy:      &Proxy{Protocol: ProxyProtocolPool, PoolSwitchOnStatus: true, PoolSwitchStatusCodes: []int{502, 503}},
			statusCode: 429,
			expected:   false,
		},
		{
			name:       "switch_disabled_never_matches",
			proxy:      &Proxy{Protocol: ProxyProtocolPool, PoolSwitchOnStatus: false, PoolSwitchStatusCodes: []int{502}},
			statusCode: 502,
			expected:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expected, tt.proxy.IsPoolSwitchStatus(tt.statusCode))
		})
	}
}
