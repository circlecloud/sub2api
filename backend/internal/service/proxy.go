package service

import (
	"encoding/json"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	FallbackModeNone   = "none"
	FallbackModeProxy  = "proxy"
	FallbackModeDirect = "direct"

	ProxyProtocolHTTP    = "http"
	ProxyProtocolHTTPS   = "https"
	ProxyProtocolSOCKS5  = "socks5"
	ProxyProtocolSOCKS5H = "socks5h"
	ProxyProtocolSS      = "ss"
	ProxyProtocolDirect  = "direct"
	ProxyProtocolPool    = "pool"

	ProxyDirectHost = "direct"
	ProxyDirectPort = 0
	ProxyPoolHost   = "pool"
	ProxyPoolPort   = 0
)

type ProxyPoolAccountIPBindingConfig struct {
	AllowSharedAccounts bool `json:"allow_shared_accounts"`
}

type ProxyPoolJSONConfig struct {
	AccountIPBinding *ProxyPoolAccountIPBindingConfig `json:"account_ip_binding,omitempty"`
}

type Proxy struct {
	ID             int64
	Name           string
	Protocol       string
	Host           string
	Port           int
	Username       string
	Password       string
	Status         string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	ExpiresAt      *time.Time
	FallbackMode   string
	BackupProxyID  *int64
	ExpiryWarnDays int

	PoolStrategy                        string
	PoolEngine                          string
	PoolHealthCheckURL                  string
	PoolCheckIntervalSeconds            int
	PoolFailThreshold                   int
	PoolRecoverySeconds                 int
	PoolSwitchOnStatus                  bool
	PoolAutoDisableOnFailure            bool
	PoolSwitchStatusCodes               []int
	PoolCandidateEnabled                bool
	PoolCandidateEnabledSet             bool
	PoolCandidateSize                   int
	PoolCandidateRefillBelow            int
	PoolCandidateEntryTTLSeconds        int
	PoolCandidateProbeIntervalSeconds   int
	PoolCandidateProbeTimeoutSeconds    int
	PoolCandidateProbeConcurrency       int
	PoolCandidateFailureCooldownSeconds int
	PoolCandidateScanBatchSize          int
	PoolLinks                           string
	PoolAllowSharedAccounts             bool
	PoolAllowSharedAccountsSet          bool
}

func (p *Proxy) IsActive() bool {
	return p.Status == StatusActive
}

// IsExpired 报告代理是否已过期（基于 expires_at，与 status 无关）。
func (p *Proxy) IsExpired(now time.Time) bool {
	return p.ExpiresAt != nil && !p.ExpiresAt.After(now)
}

func (p *Proxy) IsDirect() bool {
	if p == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(p.Protocol), ProxyProtocolDirect)
}

func (p *Proxy) NormalizeDirect() {
	if !p.IsDirect() {
		return
	}
	p.Protocol = ProxyProtocolDirect
	p.Host = ProxyDirectHost
	p.Port = ProxyDirectPort
	p.Username = ""
	p.Password = ""
}

func (p *Proxy) IsPool() bool {
	if p == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(p.Protocol), ProxyProtocolPool)
}

func (p *Proxy) PoolAllowsSharedAccounts() bool {
	if p == nil || !p.PoolAllowSharedAccountsSet {
		return true
	}
	return p.PoolAllowSharedAccounts
}

func (p *Proxy) GetPoolSwitchStatusCodes() []int {
	if p == nil {
		return nil
	}
	return NormalizeProxyPoolSwitchStatusCodes(p.PoolSwitchStatusCodes)
}

func (p *Proxy) IsPoolSwitchStatus(statusCode int) bool {
	if p == nil || !p.IsPool() || !p.PoolSwitchOnStatus {
		return false
	}
	for _, code := range p.GetPoolSwitchStatusCodes() {
		if code == statusCode {
			return true
		}
	}
	return false
}

func NormalizeProxyPoolSwitchStatusCodes(raw any) []int {
	codes := normalizeHTTPStatusCodes(raw)
	if len(codes) == 0 {
		return append([]int(nil), DefaultProxyPoolSwitchStatusCodes...)
	}
	return codes
}

func normalizeHTTPStatusCodes(raw any) []int {
	seen := make(map[int]struct{})
	codes := make([]int, 0)
	add := func(code int) {
		if code < 100 || code > 599 {
			return
		}
		if _, exists := seen[code]; exists {
			return
		}
		seen[code] = struct{}{}
		codes = append(codes, code)
	}
	var walk func(any)
	walk = func(value any) {
		switch v := value.(type) {
		case nil:
			return
		case []int:
			for _, code := range v {
				add(code)
			}
		case []int64:
			for _, code := range v {
				add(int(code))
			}
		case []float64:
			for _, code := range v {
				add(int(code))
			}
		case []string:
			for _, code := range v {
				walk(code)
			}
		case []any:
			for _, code := range v {
				walk(code)
			}
		case int:
			add(v)
		case int64:
			add(int(v))
		case float64:
			add(int(v))
		case json.Number:
			i, err := v.Int64()
			if err == nil {
				add(int(i))
			}
		case string:
			trimmed := strings.TrimSpace(v)
			if trimmed == "" {
				return
			}
			var decoded []any
			if strings.HasPrefix(trimmed, "[") && json.Unmarshal([]byte(trimmed), &decoded) == nil {
				walk(decoded)
				return
			}
			if i, err := strconv.Atoi(trimmed); err == nil {
				add(i)
			}
		case []byte:
			if len(v) == 0 {
				return
			}
			var decoded []any
			if json.Unmarshal(v, &decoded) == nil {
				walk(decoded)
			}
		}
	}
	walk(raw)
	sort.Ints(codes)
	return codes
}

func (p *Proxy) NormalizePool() {
	if !p.IsPool() {
		return
	}
	p.Protocol = ProxyProtocolPool
	p.Host = ProxyPoolHost
	p.Port = ProxyPoolPort
	p.Username = ""
	p.Password = ""
	ApplyProxyPoolDefaults(p)
}

func (p *Proxy) NormalizeSpecialProtocol() {
	p.NormalizeDirect()
	p.NormalizePool()
}

// NormalizeProxyPassword preserves Shadowsocks key material verbatim.
func NormalizeProxyPassword(protocol, password string) string {
	if strings.EqualFold(strings.TrimSpace(protocol), ProxyProtocolSS) {
		return password
	}
	return strings.TrimSpace(password)
}

func IsValidProxyProtocol(protocol string) bool {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case ProxyProtocolHTTP, ProxyProtocolHTTPS, ProxyProtocolSOCKS5, ProxyProtocolSOCKS5H, ProxyProtocolSS, ProxyProtocolDirect, ProxyProtocolPool:
		return true
	default:
		return false
	}
}

func (p *Proxy) URL() string {
	if p.IsDirect() || p.IsPool() {
		return ""
	}
	u := &url.URL{
		Scheme: p.Protocol,
		Host:   net.JoinHostPort(p.Host, strconv.Itoa(p.Port)),
	}
	if p.Username != "" && p.Password != "" {
		u.User = url.UserPassword(p.Username, p.Password)
	}
	return u.String()
}

type ProxyWithAccountCount struct {
	Proxy
	AccountCount    int64
	PoolMemberCount int64
	LatencyMs       *int64
	LatencyStatus   string
	LatencyMessage  string
	IPAddress       string
	Country         string
	CountryCode     string
	Region          string
	City            string
	QualityStatus   string
	QualityScore    *int
	QualityGrade    string
	QualitySummary  string
	QualityChecked  *int64
	LatencyChecked  *time.Time
}

type ProxyAccountSummary struct {
	ID       int64
	Name     string
	Platform string
	Type     string
	Notes    *string
}
