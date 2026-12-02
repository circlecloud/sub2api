package service

import (
	"encoding/json"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	AccountProxyPoolConfigExtraKey = "proxy_pool_config"
	MaxAccountProxyPoolBinding     = 256
)

type AccountProxyPoolConfig struct {
	Count       int `json:"count"`
	Concurrency int `json:"concurrency"`
}

func DefaultAccountProxyPoolConfig() AccountProxyPoolConfig {
	return AccountProxyPoolConfig{Count: 1, Concurrency: 0}
}

func (c AccountProxyPoolConfig) Enabled() bool {
	return c.Count > 0
}

func (a *Account) GetProxyPoolConfig() (AccountProxyPoolConfig, bool) {
	if a == nil {
		return AccountProxyPoolConfig{}, false
	}
	return AccountProxyPoolConfigFromExtra(a.Extra)
}

// EffectiveProxyPoolConfig is the runtime configuration for pool-backed accounts.
// Missing or cleared account settings use the product default rather than the
// legacy account-level selector.
func (a *Account) EffectiveProxyPoolConfig() (AccountProxyPoolConfig, bool) {
	if a == nil || a.Proxy == nil || !a.Proxy.IsPool() {
		return AccountProxyPoolConfig{}, false
	}
	if cfg, configured := a.GetProxyPoolConfig(); configured && cfg.Enabled() {
		return cfg, true
	}
	return DefaultAccountProxyPoolConfig(), true
}

func (a *Account) ProxyPoolBindingAccountID() int64 {
	if a == nil {
		return 0
	}
	if !a.IsBasispointsExcelShadow() && a.ParentAccountID != nil && *a.ParentAccountID > 0 {
		return *a.ParentAccountID
	}
	return a.ID
}

func AccountProxyPoolConfigFromExtra(extra map[string]any) (AccountProxyPoolConfig, bool) {
	if extra == nil {
		return AccountProxyPoolConfig{}, false
	}
	raw, ok := extra[AccountProxyPoolConfigExtraKey]
	if !ok || raw == nil {
		return AccountProxyPoolConfig{}, false
	}
	var cfg AccountProxyPoolConfig
	payload, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(payload, &cfg) != nil {
		return AccountProxyPoolConfig{}, false
	}
	return cfg, true
}

func ValidateAccountProxyPoolConfig(cfg *AccountProxyPoolConfig) error {
	if cfg == nil {
		return nil
	}
	if cfg.Count < 0 || cfg.Count > MaxAccountProxyPoolBinding {
		return infraerrors.BadRequest("PROXY_POOL_BINDING_COUNT_INVALID", "proxy pool binding count must be between 0 and 256")
	}
	if cfg.Concurrency < 0 || cfg.Concurrency > MaxAccountProxyPoolBinding {
		return infraerrors.BadRequest("PROXY_POOL_BINDING_CONCURRENCY_INVALID", "proxy pool binding concurrency must be between 0 and 256")
	}
	return nil
}

func NormalizeAccountProxyPoolConfigExtra(extra map[string]any, explicit *AccountProxyPoolConfig) (map[string]any, *AccountProxyPoolConfig, error) {
	cfg := explicit
	if cfg == nil && extra != nil {
		if raw, exists := extra[AccountProxyPoolConfigExtraKey]; exists && raw != nil {
			parsed, ok := AccountProxyPoolConfigFromExtra(extra)
			if !ok {
				return nil, nil, infraerrors.BadRequest("PROXY_POOL_BINDING_COUNT_INVALID", "proxy_pool_config must contain numeric count and concurrency values")
			}
			cfg = &parsed
		}
	}
	merged, err := MergeAccountProxyPoolConfig(extra, cfg)
	if err != nil {
		return nil, nil, err
	}
	return merged, cfg, nil
}

func MergeAccountProxyPoolConfig(extra map[string]any, cfg *AccountProxyPoolConfig) (map[string]any, error) {
	if err := ValidateAccountProxyPoolConfig(cfg); err != nil {
		return nil, err
	}
	out := make(map[string]any, len(extra)+1)
	for key, value := range extra {
		out[key] = value
	}
	if cfg == nil {
		return out, nil
	}
	if cfg.Count == 0 {
		delete(out, AccountProxyPoolConfigExtraKey)
		return out, nil
	}
	out[AccountProxyPoolConfigExtraKey] = map[string]any{
		"count":       cfg.Count,
		"concurrency": cfg.Concurrency,
	}
	return out, nil
}

func ValidateAccountProxyPoolCombination(cfg *AccountProxyPoolConfig, proxy *Proxy) error {
	if cfg == nil || cfg.Count == 0 {
		return nil
	}
	if proxy == nil || !proxy.IsPool() {
		return infraerrors.BadRequest("PROXY_POOL_BINDING_PROXY_INVALID", "proxy_pool_config requires a pool proxy")
	}
	return nil
}

func EffectiveAccountProxyPoolConcurrency(accountConcurrency, assignedCount, perIPConcurrency int) int {
	if assignedCount <= 0 {
		return 0
	}
	if perIPConcurrency <= 0 {
		return accountConcurrency
	}
	capacity := assignedCount * perIPConcurrency
	if accountConcurrency <= 0 || capacity < accountConcurrency {
		return capacity
	}
	return accountConcurrency
}

func proxyPoolSessionKey(value string) string {
	return strings.TrimSpace(value)
}
