package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"golang.org/x/sync/singleflight"
)

// cachedVersionBounds 缓存 Claude Code 版本号上下限（进程内缓存，60s TTL）
type cachedVersionBounds struct {
	min       string // 空字符串 = 不检查
	max       string // 空字符串 = 不检查
	expiresAt int64  // unix nano
}

// versionBoundsCache 版本号上下限进程内缓存
var versionBoundsCache atomic.Value // *cachedVersionBounds

// versionBoundsSF 防止缓存过期时 thundering herd
var versionBoundsSF singleflight.Group

// versionBoundsCacheTTL 缓存有效期
const versionBoundsCacheTTL = 60 * time.Second

// versionBoundsErrorTTL DB 错误时的短缓存，快速重试
const versionBoundsErrorTTL = 5 * time.Second

// versionBoundsDBTimeout singleflight 内 DB 查询超时，独立于请求 context
const versionBoundsDBTimeout = 5 * time.Second

// cachedBackendMode Backend Mode cache (in-process, 60s TTL)
type cachedBackendMode struct {
	value     bool
	expiresAt int64 // unix nano
}

var backendModeCache atomic.Value // *cachedBackendMode
var backendModeSF singleflight.Group

const backendModeCacheTTL = 60 * time.Second
const backendModeErrorTTL = 5 * time.Second
const backendModeDBTimeout = 5 * time.Second

// cachedGatewayForwardingSettings 缓存网关转发行为设置（进程内缓存，60s TTL）
type cachedGatewayForwardingSettings struct {
	openAIResponsesDeveloperPrefixModels    []string
	openAIExcel                             OpenAIExcelSettings
	openAITTFTMode                          string
	fingerprintUnification                  bool
	metadataPassthrough                     bool
	cchSigning                              bool
	claudeOAuthSystemPromptInjection        bool
	claudeOAuthSystemPrompt                 string
	claudeOAuthSystemPromptBlocks           string
	anthropicCacheTTL1hInjection            bool
	rewriteMessageCacheControl              bool
	clientDatelineNormalization             bool
	openAIStreamRectifier                   bool
	openAIStreamResponseHeaderRectifier     bool
	openAIStreamFirstTokenRectifier         bool
	openAIStreamRectifierAdaptive           bool
	openAIStreamRectifierAdaptiveSettings   OpenAIStreamRectifierAdaptiveSettings
	openAIStreamResponseHeaderTimeouts      []int
	openAIStreamFirstTokenRectifierTimeouts []int
	openAIImageStreamKeepaliveEnabled       bool
	openAIImageStreamKeepaliveInterval      int
	openAILoginImageRequestCooldownSeconds  int
	openAIStickySessionNoSlotAction         string
	openAISessionScheduling                 OpenAISessionSchedulingSettings
	expiresAt                               int64 // unix nano
}

var gatewayForwardingCache atomic.Value // *cachedGatewayForwardingSettings
var gatewayForwardingSF singleflight.Group

const gatewayForwardingCacheTTL = 60 * time.Second
const gatewayForwardingErrorTTL = 5 * time.Second
const gatewayForwardingDBTimeout = 5 * time.Second

// cachedAccountSchedulingThresholds 缓存平台自动停调阈值（进程内缓存，60s TTL）
type cachedAccountSchedulingThresholds struct {
	thresholds map[string]int
	expiresAt  int64 // unix nano
}

var accountSchedulingThresholdsCache atomic.Value // *cachedAccountSchedulingThresholds
var accountSchedulingThresholdsSF singleflight.Group

const accountSchedulingThresholdsCacheTTL = 60 * time.Second
const accountSchedulingThresholdsErrorTTL = 5 * time.Second
const accountSchedulingThresholdsDBTimeout = 5 * time.Second

type OpenAIWarmPoolSettings struct {
	Enabled                      bool
	BucketTargetSize             int
	BucketRefillBelow            int
	BucketSyncFillMin            int
	BucketEntryTTLSeconds        int
	BucketRefillCooldownSeconds  int
	BucketRefillIntervalSeconds  int
	GlobalTargetSize             int
	GlobalRefillBelow            int
	GlobalEntryTTLSeconds        int
	GlobalRefillCooldownSeconds  int
	GlobalRefillIntervalSeconds  int
	NetworkErrorPoolSize         int
	NetworkErrorEntryTTLSeconds  int
	ProbeMaxCandidates           int
	ProbeConcurrency             int
	ProbeTimeoutSeconds          int
	ProbeFailureCooldownSeconds  int
	StartupGroupIDs              []int64
	ReleaseInactiveStartupGroups bool
}

type cachedOpenAIWarmPoolSettings struct {
	settings  OpenAIWarmPoolSettings
	expiresAt int64 // unix nano
}

var openAIWarmPoolCache atomic.Value // *cachedOpenAIWarmPoolSettings
var openAIWarmPoolSF singleflight.Group

const openAIWarmPoolCacheTTL = 60 * time.Second
const openAIWarmPoolErrorTTL = 5 * time.Second
const openAIWarmPoolDBTimeout = 5 * time.Second

var (
	defaultOpenAIResponseHeaderRectifierTimeouts = []int{8, 10, 12}
	defaultOpenAIFirstTokenRectifierTimeouts     = []int{5, 8, 10}
)

// cachedAntigravityUserAgentVersion 缓存 Antigravity UA 版本号（进程内缓存，60s TTL）
type cachedAntigravityUserAgentVersion struct {
	version   string
	expiresAt int64 // unix nano
}

const antigravityUserAgentVersionCacheTTL = 60 * time.Second
const antigravityUserAgentVersionErrorTTL = 5 * time.Second
const antigravityUserAgentVersionDBTimeout = 5 * time.Second

// DefaultOpenAICodexUserAgent 是 OpenAI Codex 默认 User-Agent，用于规避浏览器 UA 的质询。
// 默认采用 codex_cli_rs 身份，避免历史 codex-tui 出口触发 sub2api 的身份风控指纹。
const DefaultOpenAICodexUserAgent = codexCLIUserAgent

// cachedOpenAICodexUserAgent 缓存 OpenAI Codex UA（进程内缓存，60s TTL）
type cachedOpenAICodexUserAgent struct {
	value     string
	expiresAt int64 // unix nano
}

// cachedOpenAICodexClientVersion 缓存出站 Codex 客户端版本号（进程内缓存，60s TTL）
type cachedOpenAICodexClientVersion struct {
	version   string
	expiresAt int64 // unix nano
}

const openAICodexClientVersionCacheTTL = 60 * time.Second
const openAICodexClientVersionErrorTTL = 5 * time.Second
const openAICodexClientVersionDBTimeout = 5 * time.Second

// openAICodexClientVersionSFKey singleflight 键。
const openAICodexClientVersionSFKey = "openai_codex_client_version"

// cachedClaudeCodeClientVersion 缓存出站 Claude Code 客户端版本号（进程内缓存，60s TTL）
type cachedClaudeCodeClientVersion struct {
	version   string
	expiresAt int64 // unix nano
}

const claudeCodeClientVersionCacheTTL = 60 * time.Second
const claudeCodeClientVersionErrorTTL = 5 * time.Second
const claudeCodeClientVersionDBTimeout = 5 * time.Second

// claudeCodeClientVersionSFKey singleflight 键。
const claudeCodeClientVersionSFKey = "claude_code_client_version"

type cachedOpenAIQuotaAutoPauseSettings struct {
	settings  OpsOpenAIAccountQuotaAutoPauseSettings
	expiresAt int64
}

const openAICodexUserAgentCacheTTL = 60 * time.Second
const openAICodexUserAgentErrorTTL = 5 * time.Second
const openAICodexUserAgentDBTimeout = 5 * time.Second

const codexRestrictionPolicyCacheTTL = 60 * time.Second
const codexRestrictionPolicyDBTimeout = 5 * time.Second

// cachedCodexRestrictionPolicy codex_cli_only 全局加固策略缓存（进程内，60s TTL）。
// GetCodexRestrictionPolicy 在每个 codex_cli_only 账号的网关请求热路径上被调用，避免每次访问 DB。
type cachedCodexRestrictionPolicy struct {
	value     CodexRestrictionPolicy
	expiresAt int64 // unix nano
}

// cachedCyberSessionBlockRuntime cyber 会话屏蔽开关、TTL 与用户白名单缓存（60s TTL）。
// GetCyberSessionBlockRuntime 在网关请求热路径上被调用，避免每次访问 DB。
type cachedCyberSessionBlockRuntime struct {
	allowlistedUsers map[int64]struct{}
	enabled          bool
	ttl              time.Duration
	expiresAt        int64 // unix nano
}

const cyberSessionBlockRuntimeCacheTTL = 60 * time.Second
const cyberSessionBlockRuntimeErrorTTL = 5 * time.Second
const cyberSessionBlockRuntimeDBTimeout = 5 * time.Second

const openAIQuotaAutoPauseSettingsCacheTTL = 60 * time.Second
const openAIQuotaAutoPauseSettingsErrorTTL = 5 * time.Second
const openAIQuotaAutoPauseSettingsDBTimeout = 5 * time.Second

const openAIQuotaAutoPauseSettingsRefreshKey = "openai_quota_auto_pause_settings"

// GetCyberSessionBlockRuntime 返回 (开关, TTL)，进程内缓存 ~60s，
// 供网关热路径读取时避免 DB 往返。
// 屏蔽设置与用户白名单在单次 singleflight 中一起读取。
// 默认值：开关 false，TTL 1h（与粘性会话对齐）。
func (s *SettingService) GetCyberSessionBlockRuntime(ctx context.Context) (bool, time.Duration) {
	if cached, ok := s.cyberSessionBlockRuntimeCache.Load().(*cachedCyberSessionBlockRuntime); ok && cached != nil {
		if time.Now().UnixNano() < cached.expiresAt {
			return cached.enabled, cached.ttl
		}
	}
	result, _, _ := s.cyberSessionBlockRuntimeSF.Do("cyber_session_block_runtime", func() (any, error) {
		s.cyberSessionBlockRuntimeMu.Lock()
		defer s.cyberSessionBlockRuntimeMu.Unlock()
		if cached, ok := s.cyberSessionBlockRuntimeCache.Load().(*cachedCyberSessionBlockRuntime); ok && cached != nil {
			if time.Now().UnixNano() < cached.expiresAt {
				return cached, nil
			}
		}
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cyberSessionBlockRuntimeDBTimeout)
		defer cancel()

		enabledVal, enabledErr := s.settingRepo.GetValue(dbCtx, SettingKeyCyberSessionBlockEnabled)
		ttlVal, ttlErr := s.settingRepo.GetValue(dbCtx, SettingKeyCyberSessionBlockTTLSeconds)

		previous, _ := s.cyberSessionBlockRuntimeCache.Load().(*cachedCyberSessionBlockRuntime)
		cacheTTL := cyberSessionBlockRuntimeCacheTTL
		if enabledErr != nil && !errors.Is(enabledErr, ErrSettingNotFound) {
			slog.Warn("failed to get cyber_session_block_enabled setting", "error", enabledErr)
			cacheTTL = cyberSessionBlockRuntimeErrorTTL
		}

		enabled := enabledErr == nil && strings.TrimSpace(enabledVal) == "true"

		ttl := time.Hour
		if ttlErr == nil {
			if n, perr := strconv.Atoi(strings.TrimSpace(ttlVal)); perr == nil && n > 0 {
				ttl = time.Duration(n) * time.Second
			}
		}

		allowlistVal, allowlistErr := s.settingRepo.GetValue(dbCtx, SettingKeyCyberPolicyUserAllowlist)
		var allowlistedUsers map[int64]struct{}
		if allowlistErr == nil {
			allowlistedUsers, allowlistErr = ParseCyberPolicyUserAllowlist(allowlistVal)
		}
		if allowlistErr != nil && !errors.Is(allowlistErr, ErrSettingNotFound) {
			slog.Warn("failed to load risk control user allowlist", "error", allowlistErr)
			cacheTTL = cyberSessionBlockRuntimeErrorTTL
			if previous != nil {
				allowlistedUsers = previous.allowlistedUsers
			}
		}
		entry := &cachedCyberSessionBlockRuntime{
			allowlistedUsers: allowlistedUsers,
			enabled:          enabled,
			ttl:              ttl,
			expiresAt:        time.Now().Add(cacheTTL).UnixNano(),
		}
		s.cyberSessionBlockRuntimeCache.Store(entry)
		return entry, nil
	})
	if entry, ok := result.(*cachedCyberSessionBlockRuntime); ok && entry != nil {
		return entry.enabled, entry.ttl
	}
	return false, time.Hour
}

// GetAntigravityUserAgentVersion 返回 Antigravity 上游请求使用的版本号。
// 后台设置优先；为空、缺失或非法时回退到 ANTIGRAVITY_USER_AGENT_VERSION / 内置默认值。
func (s *SettingService) GetAntigravityUserAgentVersion(ctx context.Context) string {
	fallback := antigravity.GetDefaultUserAgentVersion()
	if s == nil || s.settingRepo == nil {
		return fallback
	}
	if cached, ok := s.antigravityUAVersionCache.Load().(*cachedAntigravityUserAgentVersion); ok && cached != nil {
		if time.Now().UnixNano() < cached.expiresAt {
			return cached.version
		}
	}

	result, _, _ := s.antigravityUAVersionSF.Do("antigravity_user_agent_version", func() (any, error) {
		if cached, ok := s.antigravityUAVersionCache.Load().(*cachedAntigravityUserAgentVersion); ok && cached != nil {
			if time.Now().UnixNano() < cached.expiresAt {
				return cached.version, nil
			}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), antigravityUserAgentVersionDBTimeout)
		defer cancel()
		value, err := s.settingRepo.GetValue(dbCtx, SettingKeyAntigravityUserAgentVersion)
		if err != nil && !errors.Is(err, ErrSettingNotFound) {
			slog.Warn("failed to get antigravity user agent version setting", "error", err)
			s.antigravityUAVersionCache.Store(&cachedAntigravityUserAgentVersion{
				version:   fallback,
				expiresAt: time.Now().Add(antigravityUserAgentVersionErrorTTL).UnixNano(),
			})
			return fallback, nil
		}
		version := antigravity.NormalizeUserAgentVersion(value)
		if version == "" {
			version = fallback
		}
		s.antigravityUAVersionCache.Store(&cachedAntigravityUserAgentVersion{
			version:   version,
			expiresAt: time.Now().Add(antigravityUserAgentVersionCacheTTL).UnixNano(),
		})
		return version, nil
	})
	if version, ok := result.(string); ok && version != "" {
		return version
	}
	return fallback
}

// GetOpenAICodexUserAgent 返回 OpenAI Codex 上游请求使用的 User-Agent。
// 后台设置优先；为空时回退到内置默认值。
func (s *SettingService) GetOpenAICodexUserAgent(ctx context.Context) string {
	fallback := DefaultOpenAICodexUserAgent
	if s == nil || s.settingRepo == nil {
		return fallback
	}
	if cached, ok := s.openAICodexUACache.Load().(*cachedOpenAICodexUserAgent); ok && cached != nil {
		if time.Now().UnixNano() < cached.expiresAt {
			return cached.value
		}
	}

	result, _, _ := s.openAICodexUASF.Do("openai_codex_user_agent", func() (any, error) {
		if cached, ok := s.openAICodexUACache.Load().(*cachedOpenAICodexUserAgent); ok && cached != nil {
			if time.Now().UnixNano() < cached.expiresAt {
				return cached.value, nil
			}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAICodexUserAgentDBTimeout)
		defer cancel()
		value, err := s.settingRepo.GetValue(dbCtx, SettingKeyOpenAICodexUserAgent)
		if err != nil && !errors.Is(err, ErrSettingNotFound) {
			slog.Warn("failed to get openai codex user agent setting", "error", err)
			s.openAICodexUACache.Store(&cachedOpenAICodexUserAgent{
				value:     fallback,
				expiresAt: time.Now().Add(openAICodexUserAgentErrorTTL).UnixNano(),
			})
			return fallback, nil
		}
		// Preserve invalid header bytes for canonical identity validation.
		ua := strings.Trim(value, " \t")
		if ua == "" {
			ua = fallback
		}
		s.openAICodexUACache.Store(&cachedOpenAICodexUserAgent{
			value:     ua,
			expiresAt: time.Now().Add(openAICodexUserAgentCacheTTL).UnixNano(),
		})
		return ua, nil
	})
	if ua, ok := result.(string); ok && ua != "" {
		return ua
	}
	return fallback
}

// GetOpenAICodexClientVersion 返回出站声明的 Codex 客户端版本号。
// 优先级：管理员在面板覆写的版本 → 自动同步到的官方最新稳定版 → 内置常量。
// 上游会按客户端身份进行风控分层，陈旧版本可能被优先丢弃，故该值需保持跟随官方发布；
// 自动同步让运维不必为了跟版本而发新版本。
func (s *SettingService) GetOpenAICodexClientVersion(ctx context.Context) string {
	fallback := codexCLIVersion
	if s == nil || s.settingRepo == nil {
		return fallback
	}
	if cached, ok := s.openAICodexVersionCache.Load().(*cachedOpenAICodexClientVersion); ok && cached != nil {
		if time.Now().UnixNano() < cached.expiresAt {
			return cached.version
		}
	}

	result, _, _ := s.openAICodexVersionSF.Do(openAICodexClientVersionSFKey, func() (any, error) {
		if cached, ok := s.openAICodexVersionCache.Load().(*cachedOpenAICodexClientVersion); ok && cached != nil {
			if time.Now().UnixNano() < cached.expiresAt {
				return cached.version, nil
			}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAICodexClientVersionDBTimeout)
		defer cancel()
		values, err := s.settingRepo.GetMultiple(dbCtx, []string{
			SettingKeyOpenAICodexClientVersion,
			SettingKeyOpenAICodexClientVersionSynced,
		})
		if err != nil {
			slog.Warn("failed to get openai codex client version setting", "error", err)
			s.openAICodexVersionCache.Store(&cachedOpenAICodexClientVersion{
				version:   fallback,
				expiresAt: time.Now().Add(openAICodexClientVersionErrorTTL).UnixNano(),
			})
			return fallback, nil
		}
		version := NormalizeCodexClientVersion(values[SettingKeyOpenAICodexClientVersion])
		if version == "" {
			version = NormalizeCodexClientVersion(values[SettingKeyOpenAICodexClientVersionSynced])
		}
		if version == "" {
			version = fallback
		}
		s.openAICodexVersionCache.Store(&cachedOpenAICodexClientVersion{
			version:   version,
			expiresAt: time.Now().Add(openAICodexClientVersionCacheTTL).UnixNano(),
		})
		return version, nil
	})
	if version, ok := result.(string); ok && version != "" {
		return version
	}
	return fallback
}

// InvalidateOpenAICodexClientVersionCache 丢弃版本号缓存，下次读取回源。
// 面板保存与自动同步写入后调用。
func (s *SettingService) InvalidateOpenAICodexClientVersionCache() {
	if s == nil {
		return
	}
	s.openAICodexVersionSF.Forget(openAICodexClientVersionSFKey)
	s.openAICodexVersionCache.Store((*cachedOpenAICodexClientVersion)(nil))
}

// NormalizeClaudeCodeClientVersion 校验并归一化 Claude Code 客户端版本号，非法值返回空串。
// 容忍前导 "v" 与首尾空白；合法性复用 claude.IsSupportedCLIVersion（严格三段纯数字 semver、
// 无预发布/构建后缀、且不低于内置基线）。
func NormalizeClaudeCodeClientVersion(version string) string {
	normalized := strings.TrimSpace(version)
	normalized = strings.TrimPrefix(normalized, "v")
	if normalized == "" {
		return ""
	}
	if !claude.IsSupportedCLIVersion(normalized) {
		return ""
	}
	return normalized
}

// GetClaudeCodeClientVersion 返回出站声明的 Claude Code CLI 客户端版本号。
// 优先级：管理员在面板覆写的版本 → 自动同步到的官方最新版本 → claude.CLIVersion()
// （环境变量 SUB2API_CLAUDE_CLI_VERSION 覆盖 + 内置基线）。
// 版本太旧会被 Anthropic 拒绝（HTTP 400 claude_code_version_too_old），故该值需保持跟随官方发布。
//
// ⚠️ 一致性约束：同一次请求里，拼 User-Agent（claude-cli/<版本>）的版本号和用于
// billing attribution 的版本号必须是同一个值，否则 Anthropic 侧对不上、判为非正版客户端。
// 因此调用点必须在一次请求内只取一次本函数并复用；本缓存的唯一主动变更点是
// 同步任务写入后调用 InvalidateClaudeCodeClientVersionCache，60s TTL 不会在极短时间内抖动。
func (s *SettingService) GetClaudeCodeClientVersion(ctx context.Context) string {
	fallback := claude.CLIVersion()
	if s == nil || s.settingRepo == nil {
		return fallback
	}
	if cached, ok := s.claudeCodeVersionCache.Load().(*cachedClaudeCodeClientVersion); ok && cached != nil {
		if time.Now().UnixNano() < cached.expiresAt {
			return cached.version
		}
	}

	result, _, _ := s.claudeCodeVersionSF.Do(claudeCodeClientVersionSFKey, func() (any, error) {
		if cached, ok := s.claudeCodeVersionCache.Load().(*cachedClaudeCodeClientVersion); ok && cached != nil {
			if time.Now().UnixNano() < cached.expiresAt {
				return cached.version, nil
			}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), claudeCodeClientVersionDBTimeout)
		defer cancel()
		values, err := s.settingRepo.GetMultiple(dbCtx, []string{
			SettingKeyClaudeCodeClientVersion,
			SettingKeyClaudeCodeClientVersionSynced,
		})
		if err != nil {
			slog.Warn("failed to get claude code client version setting", "error", err)
			s.claudeCodeVersionCache.Store(&cachedClaudeCodeClientVersion{
				version:   fallback,
				expiresAt: time.Now().Add(claudeCodeClientVersionErrorTTL).UnixNano(),
			})
			return fallback, nil
		}
		version := NormalizeClaudeCodeClientVersion(values[SettingKeyClaudeCodeClientVersion])
		if version == "" {
			if raw := values[SettingKeyClaudeCodeClientVersion]; strings.TrimSpace(raw) != "" {
				slog.Warn("ignoring invalid claude_code_client_version setting; falling back to the next layer",
					"value", raw)
			}
			version = NormalizeClaudeCodeClientVersion(values[SettingKeyClaudeCodeClientVersionSynced])
			if version == "" && strings.TrimSpace(values[SettingKeyClaudeCodeClientVersionSynced]) != "" {
				slog.Warn("ignoring invalid claude_code_client_version_synced setting; falling back to the built-in pin",
					"value", values[SettingKeyClaudeCodeClientVersionSynced])
			}
		}
		if version == "" {
			version = fallback
		}
		s.claudeCodeVersionCache.Store(&cachedClaudeCodeClientVersion{
			version:   version,
			expiresAt: time.Now().Add(claudeCodeClientVersionCacheTTL).UnixNano(),
		})
		return version, nil
	})
	if version, ok := result.(string); ok && version != "" {
		return version
	}
	return fallback
}

// InvalidateClaudeCodeClientVersionCache 丢弃版本号缓存，下次读取回源。
// 面板保存与自动同步写入后调用。
func (s *SettingService) InvalidateClaudeCodeClientVersionCache() {
	if s == nil {
		return
	}
	s.claudeCodeVersionSF.Forget(claudeCodeClientVersionSFKey)
	s.claudeCodeVersionCache.Store((*cachedClaudeCodeClientVersion)(nil))
}

// GetOpenAICodexCanonicalUserAgent 返回出站规范 Codex User-Agent。
// 未填面板 UA 时按当前生效的客户端版本号拼出标准 Codex CLI UA。
//
// 面板 UA 只贡献客户端名与 OS / 架构 / 终端指纹，版本段一律用生效版本重建：该输入框是
// 唯一能改 UA 后缀的地方，但它填写于某个历史版本，逐字沿用会把出站身份永久钉死在陈旧
// 版本上并绕过自动同步——而陈旧身份正是上游风控更严格的那一侧。
// 需要固定版本请填「Codex 客户端版本号」并关闭自动同步。
func (s *SettingService) GetOpenAICodexCanonicalUserAgent(ctx context.Context) string {
	if s == nil {
		return codexCLIUserAgent
	}
	version := s.GetOpenAICodexClientVersion(ctx)
	ua := s.GetOpenAICodexUserAgent(ctx)
	if _, pairedUA, ok := openai.PairCodexClientIdentity(ua); ok {
		if rebuilt := openai.SetCodexUserAgentVersion(pairedUA, version); rebuilt != "" {
			return rebuilt
		}
	}
	// Invalid fingerprints must not discard the independently resolved version.
	return buildCodexCLIUserAgent(version)
}

var legacyClaudeCodeCodexWhitelistEntry = openai.AllowedClientEntry{
	Originator: "Claude Code",
	UAContains: []string{"Claude Code/"},
}

// MigrateOpenAIAllowClaudeCodeCodexPluginSetting folds the deprecated global Claude Code
// plugin allow switch into codex_cli_only_whitelist. The app-server identity model is the
// same originator + UA marker pair, so runtime checks no longer need a separate flag.
func (s *SettingService) MigrateOpenAIAllowClaudeCodeCodexPluginSetting(ctx context.Context) error {
	if s == nil || s.settingRepo == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codexRestrictionPolicyDBTimeout)
	defer cancel()

	legacyValue, err := s.settingRepo.GetValue(dbCtx, SettingKeyOpenAIAllowClaudeCodeCodexPlugin)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return nil
		}
		return fmt.Errorf("get deprecated %s setting: %w", SettingKeyOpenAIAllowClaudeCodeCodexPlugin, err)
	}
	if strings.TrimSpace(legacyValue) != "true" {
		return nil
	}

	rawWhitelist, err := s.settingRepo.GetValue(dbCtx, SettingKeyCodexCLIOnlyWhitelist)
	if err != nil && !errors.Is(err, ErrSettingNotFound) {
		return fmt.Errorf("get %s setting: %w", SettingKeyCodexCLIOnlyWhitelist, err)
	}

	var entries []openai.AllowedClientEntry
	if strings.TrimSpace(rawWhitelist) != "" {
		if err := json.Unmarshal([]byte(rawWhitelist), &entries); err != nil {
			return fmt.Errorf("parse %s setting: %w", SettingKeyCodexCLIOnlyWhitelist, err)
		}
	}
	if codexClientEntriesContain(entries, legacyClaudeCodeCodexWhitelistEntry) {
		return nil
	}

	entries = append(entries, legacyClaudeCodeCodexWhitelistEntry)
	encoded, err := json.Marshal(entries)
	if err != nil {
		return fmt.Errorf("marshal %s setting: %w", SettingKeyCodexCLIOnlyWhitelist, err)
	}
	if err := s.settingRepo.Set(dbCtx, SettingKeyCodexCLIOnlyWhitelist, string(encoded)); err != nil {
		return fmt.Errorf("set %s setting: %w", SettingKeyCodexCLIOnlyWhitelist, err)
	}
	s.codexRestrictionPolicySF.Forget("codex_restriction_policy")
	s.codexRestrictionPolicyCache.Store(&cachedCodexRestrictionPolicy{expiresAt: 0})
	return nil
}

// MigrateGrokDefaultTextModel upgrades the pre-4.6 built-in default for
// existing installations. Explicit operator choices are left untouched.
func (s *SettingService) MigrateGrokDefaultTextModel(ctx context.Context) error {
	if s == nil || s.settingRepo == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codexRestrictionPolicyDBTimeout)
	defer cancel()

	value, err := s.settingRepo.GetValue(dbCtx, SettingKeyGrokDefaultTextModel)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return nil
		}
		return fmt.Errorf("get %s setting: %w", SettingKeyGrokDefaultTextModel, err)
	}
	// Only migrate the value that was previously shipped as the built-in
	// default. Any other value is an explicit operator choice or a future
	// default and must remain unchanged.
	if strings.TrimSpace(value) != "grok-4.5" {
		return nil
	}
	if err := s.settingRepo.Set(dbCtx, SettingKeyGrokDefaultTextModel, "grok-4.6"); err != nil {
		return fmt.Errorf("set %s setting: %w", SettingKeyGrokDefaultTextModel, err)
	}
	return nil
}

// MigrateCodexBodyFingerprintToSignals 把已废弃的 codex_cli_only_allow_body_engine_fingerprint
// 开关并入引擎指纹信号列表。幂等:信号键已存在(非空)则不动;缺失时写默认种子,
// 并把 body 路径行的 Required 设为旧 body 开关的值(旧 true ⇒ 勾上 body 行)。
func (s *SettingService) MigrateCodexBodyFingerprintToSignals(ctx context.Context) error {
	if s == nil || s.settingRepo == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codexRestrictionPolicyDBTimeout)
	defer cancel()

	if v, err := s.settingRepo.GetValue(dbCtx, SettingKeyCodexCLIOnlyEngineFingerprintSignals); err == nil && strings.TrimSpace(v) != "" {
		return nil // 已配置/已迁移
	} else if err != nil && !errors.Is(err, ErrSettingNotFound) {
		return fmt.Errorf("get %s setting: %w", SettingKeyCodexCLIOnlyEngineFingerprintSignals, err)
	}

	bodyOn := false
	if v, err := s.settingRepo.GetValue(dbCtx, SettingKeyCodexCLIOnlyAllowBodyEngineFingerprint); err == nil {
		bodyOn = strings.TrimSpace(v) == "true"
	} else if !errors.Is(err, ErrSettingNotFound) {
		return fmt.Errorf("get deprecated %s setting: %w", SettingKeyCodexCLIOnlyAllowBodyEngineFingerprint, err)
	}

	seed := make([]openai.EngineFingerprintSignal, len(openai.DefaultEngineFingerprintSignals))
	copy(seed, openai.DefaultEngineFingerprintSignals)
	if bodyOn {
		for i := range seed {
			if seed[i].Type == openai.FingerprintSignalBodyPath {
				seed[i].Required = true
			}
		}
	}
	encoded, err := json.Marshal(seed)
	if err != nil {
		return fmt.Errorf("marshal %s setting: %w", SettingKeyCodexCLIOnlyEngineFingerprintSignals, err)
	}
	if err := s.settingRepo.Set(dbCtx, SettingKeyCodexCLIOnlyEngineFingerprintSignals, string(encoded)); err != nil {
		return fmt.Errorf("set %s setting: %w", SettingKeyCodexCLIOnlyEngineFingerprintSignals, err)
	}
	s.codexRestrictionPolicySF.Forget("codex_restriction_policy")
	s.codexRestrictionPolicyCache.Store(&cachedCodexRestrictionPolicy{expiresAt: 0})
	return nil
}

func codexClientEntriesContain(entries []openai.AllowedClientEntry, want openai.AllowedClientEntry) bool {
	wantOriginator := strings.TrimSpace(want.Originator)
	if wantOriginator == "" {
		return false
	}
	wantMarkers := normalizedCodexClientMarkers(want.UAContains)
	if len(wantMarkers) == 0 {
		return false
	}
	for _, entry := range entries {
		if !strings.EqualFold(strings.TrimSpace(entry.Originator), wantOriginator) {
			continue
		}
		gotMarkers := normalizedCodexClientMarkers(entry.UAContains)
		if len(gotMarkers) != len(wantMarkers) {
			continue
		}
		matched := true
		for marker := range wantMarkers {
			if _, ok := gotMarkers[marker]; !ok {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func normalizedCodexClientMarkers(markers []string) map[string]struct{} {
	normalized := make(map[string]struct{}, len(markers))
	for _, marker := range markers {
		marker = strings.TrimSpace(marker)
		if marker == "" {
			continue
		}
		normalized[strings.ToLower(marker)] = struct{}{}
	}
	return normalized
}

// GetCodexRestrictionPolicy 读取 codex_cli_only 全局加固策略（黑/白名单、最低版本、引擎指纹门）。
// 仅在调用方已确认账号 codex_cli_only 开启时读取；进程内 atomic.Value 缓存（60s TTL）避免热路径访问 DB。
// 任意键缺失/解析失败 → 安全默认：空名单、空版本、默认种子指纹信号。
func (s *SettingService) GetCodexRestrictionPolicy(ctx context.Context) CodexRestrictionPolicy {
	if cached, ok := s.codexRestrictionPolicyCache.Load().(*cachedCodexRestrictionPolicy); ok && cached != nil {
		if time.Now().UnixNano() < cached.expiresAt {
			return cached.value
		}
	}
	result, _, _ := s.codexRestrictionPolicySF.Do("codex_restriction_policy", func() (any, error) {
		if cached, ok := s.codexRestrictionPolicyCache.Load().(*cachedCodexRestrictionPolicy); ok && cached != nil {
			if time.Now().UnixNano() < cached.expiresAt {
				return cached.value, nil
			}
		}
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codexRestrictionPolicyDBTimeout)
		defer cancel()

		pol := CodexRestrictionPolicy{EngineFingerprintSignals: openai.DefaultEngineFingerprintSignals} // 安全默认：默认种子指纹信号
		if v, err := s.settingRepo.GetValue(dbCtx, SettingKeyMinCodexVersion); err == nil {
			pol.MinCodexVersion = strings.TrimSpace(v)
		}
		if v, err := s.settingRepo.GetValue(dbCtx, SettingKeyMaxCodexVersion); err == nil {
			pol.MaxCodexVersion = strings.TrimSpace(v)
		}
		if v, err := s.settingRepo.GetValue(dbCtx, SettingKeyCodexCLIOnlyAllowAppServerClients); err == nil {
			pol.AllowAppServerClients = strings.TrimSpace(v) == "true" // 仅显式 "true" 开启
		}
		pol.EngineFingerprintSignals = s.loadEngineFingerprintSignals(dbCtx)
		pol.Whitelist = s.loadCodexClientEntries(dbCtx, SettingKeyCodexCLIOnlyWhitelist)
		pol.Blacklist = s.loadCodexClientEntries(dbCtx, SettingKeyCodexCLIOnlyBlacklist)

		s.codexRestrictionPolicyCache.Store(&cachedCodexRestrictionPolicy{
			value:     pol,
			expiresAt: time.Now().Add(codexRestrictionPolicyCacheTTL).UnixNano(),
		})
		return pol, nil
	})
	if pol, ok := result.(CodexRestrictionPolicy); ok {
		return pol
	}
	return CodexRestrictionPolicy{EngineFingerprintSignals: openai.DefaultEngineFingerprintSignals}
}

// loadCodexClientEntries 读取并解析 []openai.AllowedClientEntry JSON 设置；缺失/空/非法 → nil（安全忽略）。
func (s *SettingService) loadCodexClientEntries(ctx context.Context, key string) []openai.AllowedClientEntry {
	v, err := s.settingRepo.GetValue(ctx, key)
	if err != nil || strings.TrimSpace(v) == "" {
		return nil
	}
	var entries []openai.AllowedClientEntry
	if json.Unmarshal([]byte(v), &entries) != nil {
		return nil
	}
	return entries
}

// loadEngineFingerprintSignals 读取引擎指纹信号列表;缺失/空/非法 → 默认种子。
func (s *SettingService) loadEngineFingerprintSignals(ctx context.Context) []openai.EngineFingerprintSignal {
	v, err := s.settingRepo.GetValue(ctx, SettingKeyCodexCLIOnlyEngineFingerprintSignals)
	if err != nil || strings.TrimSpace(v) == "" {
		return openai.DefaultEngineFingerprintSignals
	}
	sigs, ok := openai.ParseEngineFingerprintSignals(v)
	if !ok {
		return openai.DefaultEngineFingerprintSignals
	}
	return sigs
}

// ValidateCodexClientEntriesJSON 校验 codex_cli_only 名单 JSON 配置（黑名单语义）：
// 空=合法（禁用）；非空须为 []AllowedClientEntry 的 JSON 数组。黑名单是 OR 宽 deny，
// 允许 originator-only 条目，故不校验 ua_contains。白名单请用 ValidateCodexWhitelistEntriesJSON。
func ValidateCodexClientEntriesJSON(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var entries []openai.AllowedClientEntry
	if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
		return fmt.Errorf("must be empty or a valid JSON array of {originator, ua_contains}")
	}
	return nil
}

// ValidateCodexWhitelistEntriesJSON 在 ValidateCodexClientEntriesJSON 的数组结构校验之上，额外要求
// 每条白名单条目「有可能命中」（openai.AllowedClientEntry.IsWhitelistable）。白名单是双因子 AND：
// originator-only、空或含空白 ua_contains 的条目会在运行时静默失效——这里让管理员在写入时即收到反馈，
// 而非存入永不命中的死规则。黑名单（OR 宽 deny）仍用 ValidateCodexClientEntriesJSON。
func ValidateCodexWhitelistEntriesJSON(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var entries []openai.AllowedClientEntry
	if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
		return fmt.Errorf("must be empty or a valid JSON array of {originator, ua_contains}")
	}
	for i, e := range entries {
		if !e.IsWhitelistable() {
			return fmt.Errorf("entry %d: whitelist requires a non-empty originator and at least one non-empty ua_contains (double-factor AND; otherwise the rule never matches)", i)
		}
	}
	return nil
}

// ValidateEngineFingerprintSignalsJSON 服务层包装,复用 openai 校验逻辑。
func ValidateEngineFingerprintSignalsJSON(raw string) error {
	return openai.ValidateEngineFingerprintSignalsJSON(raw)
}

// IsBackendModeEnabled checks if backend mode is enabled
// Uses in-process atomic.Value cache with 60s TTL, zero-lock hot path
func (s *SettingService) IsBackendModeEnabled(ctx context.Context) bool {
	if cached, ok := backendModeCache.Load().(*cachedBackendMode); ok && cached != nil {
		if time.Now().UnixNano() < cached.expiresAt {
			return cached.value
		}
	}
	result, _, _ := backendModeSF.Do("backend_mode", func() (any, error) {
		if cached, ok := backendModeCache.Load().(*cachedBackendMode); ok && cached != nil {
			if time.Now().UnixNano() < cached.expiresAt {
				return cached.value, nil
			}
		}
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), backendModeDBTimeout)
		defer cancel()
		value, err := s.settingRepo.GetValue(dbCtx, SettingKeyBackendModeEnabled)
		if err != nil {
			if errors.Is(err, ErrSettingNotFound) {
				// Setting not yet created (fresh install) - default to disabled with full TTL
				backendModeCache.Store(&cachedBackendMode{
					value:     false,
					expiresAt: time.Now().Add(backendModeCacheTTL).UnixNano(),
				})
				return false, nil
			}
			slog.Warn("failed to get backend_mode_enabled setting", "error", err)
			backendModeCache.Store(&cachedBackendMode{
				value:     false,
				expiresAt: time.Now().Add(backendModeErrorTTL).UnixNano(),
			})
			return false, nil
		}
		enabled := value == "true"
		backendModeCache.Store(&cachedBackendMode{
			value:     enabled,
			expiresAt: time.Now().Add(backendModeCacheTTL).UnixNano(),
		})
		return enabled, nil
	})
	if val, ok := result.(bool); ok {
		return val
	}
	return false
}

// GetGatewayForwardingSettings returns cached gateway forwarding settings.
// Uses in-process atomic.Value cache with 60s TTL, zero-lock hot path.
// Returns (fingerprintUnification, metadataPassthrough, cchSigning).
func (s *SettingService) GetGatewayForwardingSettings(ctx context.Context) (fingerprintUnification, metadataPassthrough, cchSigning bool) {
	settings := s.getGatewayForwardingSettings(ctx)
	return settings.fingerprintUnification, settings.metadataPassthrough, settings.cchSigning
}

// IsAnthropicCacheTTL1hInjectionEnabled 检查是否对 Anthropic OAuth/SetupToken 请求体注入 1h cache_control ttl。
func (s *SettingService) IsAnthropicCacheTTL1hInjectionEnabled(ctx context.Context) bool {
	return s.getGatewayForwardingSettings(ctx).anthropicCacheTTL1hInjection
}

func (s *SettingService) IsOpenAIStreamRectifierEnabled(ctx context.Context) bool {
	return s.getGatewayForwardingSettings(ctx).openAIStreamRectifier
}

func (s *SettingService) IsOpenAIStreamRectifierAdaptiveEnabled(ctx context.Context) bool {
	return s.getGatewayForwardingSettings(ctx).openAIStreamRectifierAdaptive
}

func (s *SettingService) GetOpenAIStreamRectifierAdaptiveSettings(ctx context.Context) OpenAIStreamRectifierAdaptiveSettings {
	return NormalizeOpenAIStreamRectifierAdaptiveSettings(s.getGatewayForwardingSettings(ctx).openAIStreamRectifierAdaptiveSettings)
}

func (s *SettingService) GetOpenAIStreamRectifierPhaseEnabled(ctx context.Context) (responseHeaderEnabled, firstTokenEnabled bool) {
	settings := s.getGatewayForwardingSettings(ctx)
	return settings.openAIStreamResponseHeaderRectifier, settings.openAIStreamFirstTokenRectifier
}

func (s *SettingService) GetOpenAIStreamRectifierTimeouts(ctx context.Context) (responseHeaderTimeouts, firstTokenTimeouts []int) {
	settings := s.getGatewayForwardingSettings(ctx)
	return cloneIntSlice(settings.openAIStreamResponseHeaderTimeouts), cloneIntSlice(settings.openAIStreamFirstTokenRectifierTimeouts)
}

func (s *SettingService) GetOpenAISessionSchedulingSettings(ctx context.Context) OpenAISessionSchedulingSettings {
	if s == nil {
		return DefaultOpenAISessionSchedulingSettings()
	}
	settings := s.getGatewayForwardingSettings(ctx)
	if settings.openAISessionScheduling.Validate() != nil {
		return DefaultOpenAISessionSchedulingSettings()
	}
	return settings.openAISessionScheduling
}

func (s *SettingService) GetOpenAIStickySessionNoSlotAction(ctx context.Context) string {
	return NormalizeOpenAIStickySessionNoSlotAction(s.getGatewayForwardingSettings(ctx).openAIStickySessionNoSlotAction)
}

func (s *SettingService) getGatewayForwardingSettings(ctx context.Context) cachedGatewayForwardingSettings {
	var cfg *config.Config
	if s != nil {
		cfg = s.cfg
	}
	adaptiveDefaults := defaultOpenAIStreamRectifierAdaptiveSettingsFromConfig(cfg)
	defaults := cachedGatewayForwardingSettings{
		openAIResponsesDeveloperPrefixModels:    DefaultOpenAIResponsesDeveloperPrefixModels(),
		openAIExcel:                             defaultOpenAIExcelSettings(),
		openAITTFTMode:                          OpenAITTFTModeSemantic,
		fingerprintUnification:                  true,
		metadataPassthrough:                     false,
		cchSigning:                              false,
		claudeOAuthSystemPromptInjection:        true,
		anthropicCacheTTL1hInjection:            false,
		rewriteMessageCacheControl:              s.defaultRewriteMessageCacheControl(),
		clientDatelineNormalization:             true,
		openAIStreamRectifier:                   defaultOpenAIStreamRectifierEnabledFromConfig(cfg),
		openAIStreamResponseHeaderRectifier:     defaultOpenAIStreamResponseHeaderRectifierEnabledFromConfig(cfg),
		openAIStreamFirstTokenRectifier:         defaultOpenAIStreamFirstTokenRectifierEnabledFromConfig(cfg),
		openAIStreamRectifierAdaptive:           defaultOpenAIStreamRectifierAdaptiveEnabledFromConfig(cfg),
		openAIStreamRectifierAdaptiveSettings:   adaptiveDefaults,
		openAIStreamResponseHeaderTimeouts:      defaultOpenAIResponseHeaderRectifierTimeoutsFromConfig(cfg),
		openAIStreamFirstTokenRectifierTimeouts: defaultOpenAIFirstTokenRectifierTimeoutsFromConfig(cfg),
		openAIImageStreamKeepaliveEnabled:       defaultOpenAIImageStreamKeepaliveEnabledFromConfig(cfg),
		openAIImageStreamKeepaliveInterval:      defaultOpenAIImageStreamKeepaliveIntervalFromConfig(cfg),
		openAILoginImageRequestCooldownSeconds:  defaultOpenAILoginImageRequestCooldownSeconds(),
		openAIStickySessionNoSlotAction:         defaultOpenAIStickySessionNoSlotActionFromConfig(cfg),
	}
	if s == nil || s.settingRepo == nil {
		return defaults
	}
	if cached, ok := gatewayForwardingCache.Load().(*cachedGatewayForwardingSettings); ok && cached != nil {
		if time.Now().UnixNano() < cached.expiresAt {
			return *cached
		}
	}
	val, _, _ := gatewayForwardingSF.Do("gateway_forwarding", func() (any, error) {
		for {
			loaded := gatewayForwardingCache.Load()
			if cached, ok := loaded.(*cachedGatewayForwardingSettings); ok && cached != nil {
				if time.Now().UnixNano() < cached.expiresAt {
					return *cached, nil
				}
			}
		}
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gatewayForwardingDBTimeout)
		defer cancel()
		values, err := s.settingRepo.GetMultiple(dbCtx, []string{
			SettingKeyOpenAITTFTMode,
			SettingKeyEnableFingerprintUnification,
			SettingKeyEnableMetadataPassthrough,
			SettingKeyEnableCCHSigning,
			SettingKeyEnableClaudeOAuthSystemPromptInjection,
			SettingKeyClaudeOAuthSystemPrompt,
			SettingKeyClaudeOAuthSystemPromptBlocks,
			SettingKeyEnableAnthropicCacheTTL1hInjection,
			SettingKeyRewriteMessageCacheControl,
			SettingKeyEnableClientDatelineNormalization,
		})
		if err != nil {
			slog.Warn("failed to get gateway forwarding settings", "error", err)
			gatewayForwardingCache.Store(&cachedGatewayForwardingSettings{
				openAITTFTMode:                   OpenAITTFTModeSemantic,
				fingerprintUnification:           true,
				metadataPassthrough:              false,
				cchSigning:                       false,
				claudeOAuthSystemPromptInjection: true,
				anthropicCacheTTL1hInjection:     false,
				rewriteMessageCacheControl:       s.defaultRewriteMessageCacheControl(),
				clientDatelineNormalization:      true,
				expiresAt:                        time.Now().Add(gatewayForwardingErrorTTL).UnixNano(),
			})
			return gatewayForwardingSettingsResult{openAITTFTMode: OpenAITTFTModeSemantic, fp: true, claudeOAuthSystemPromptInjection: true, rewriteMessageCacheControl: s.defaultRewriteMessageCacheControl(), clientDatelineNormalization: true}, nil
		}
	})
	if result, ok := val.(cachedGatewayForwardingSettings); ok {
		return result
	}
	return defaults
}

// GetOpenAIResponsesDeveloperPrefixModels shares the forwarding snapshot and
// returns a copy so callers cannot change the published configuration.
func (s *SettingService) GetOpenAIResponsesDeveloperPrefixModels(ctx context.Context) []string {
	settings := s.getGatewayForwardingSettings(ctx)
	for settings.openAIResponsesDeveloperPrefixModels == nil {
		// SystemSettings-based publications do not carry this OpenAI-only field.
		// Reload on its first use without invalidating unrelated cached getters
		// or a complete snapshot published by another concurrent caller.
		for {
			cached, _ := gatewayForwardingCache.Load().(*cachedGatewayForwardingSettings)
			if cached == nil || cached.openAIResponsesDeveloperPrefixModels != nil {
				break
			}
			expired := *cached
			expired.expiresAt = 0
			if gatewayForwardingCache.CompareAndSwap(cached, &expired) {
				break
			}
		}
		settings = s.getGatewayForwardingSettings(ctx)
	}
	return append([]string{}, settings.openAIResponsesDeveloperPrefixModels...)
}

// GetOpenAITTFTMode 返回 Responses first_token_ms 的统计口径。
func (s *SettingService) GetOpenAITTFTMode(ctx context.Context) string {
	return s.getGatewayForwardingSettings(ctx).openAITTFTMode
}

func cloneIntSlice(values []int) []int {
	if len(values) == 0 {
		return nil
	}
	cloned := make([]int, len(values))
	copy(cloned, values)
	return cloned
}

func cloneInt64Slice(values []int64) []int64 {
	if len(values) == 0 {
		return nil
	}
	cloned := make([]int64, len(values))
	copy(cloned, values)
	return cloned
}

func sanitizePositiveIntSlice(values []int) []int {
	if len(values) == 0 {
		return nil
	}
	result := make([]int, 0, len(values))
	for _, value := range values {
		if value <= 0 {
			continue
		}
		result = append(result, value)
	}
	if len(result) == 0 {
		return nil
	}
	sort.Ints(result)
	return result
}

func normalizeOpenAIStreamRectifierTimeouts(values, fallback []int) []int {
	if sanitized := sanitizePositiveIntSlice(values); len(sanitized) > 0 {
		return sanitized
	}
	return sanitizePositiveIntSlice(fallback)
}

func normalizePositiveInt64Slice(values []int64) []int64 {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(values))
	result := make([]int64, 0, len(values))
	for _, value := range values {
		if value <= 0 {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	if len(result) == 0 {
		return nil
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

func encodePositiveInt64CSV(values []int64) string {
	normalized := normalizePositiveInt64Slice(values)
	if len(normalized) == 0 {
		return ""
	}
	parts := make([]string, 0, len(normalized))
	for _, value := range normalized {
		parts = append(parts, strconv.FormatInt(value, 10))
	}
	return strings.Join(parts, ",")
}

func parsePositiveInt64CSV(raw string) []int64 {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	values := make([]int64, 0, len(parts))
	for _, part := range parts {
		value := strings.TrimSpace(part)
		if value == "" {
			continue
		}
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed <= 0 {
			continue
		}
		values = append(values, parsed)
	}
	return normalizePositiveInt64Slice(values)
}

func defaultOpenAIStreamRectifierEnabledFromConfig(cfg *config.Config) bool {
	if cfg == nil {
		return true
	}
	return cfg.Gateway.OpenAIStreamRectifierEnabled
}

func defaultOpenAIStreamResponseHeaderRectifierEnabledFromConfig(cfg *config.Config) bool {
	if cfg == nil {
		return true
	}
	return cfg.Gateway.OpenAIStreamResponseHeaderRectifierEnabled
}

func defaultOpenAIStreamFirstTokenRectifierEnabledFromConfig(cfg *config.Config) bool {
	if cfg == nil {
		return true
	}
	return cfg.Gateway.OpenAIStreamFirstTokenRectifierEnabled
}

func defaultOpenAIStreamRectifierAdaptiveEnabledFromConfig(cfg *config.Config) bool {
	return cfg != nil && cfg.Gateway.OpenAIStreamRectifierAdaptiveEnabled
}

func defaultOpenAIResponseHeaderRectifierTimeoutsFromConfig(cfg *config.Config) []int {
	if cfg != nil {
		if values := sanitizePositiveIntSlice(cfg.Gateway.OpenAIStreamResponseHeaderRectifierTimeouts); len(values) > 0 {
			return values
		}
	}
	return cloneIntSlice(defaultOpenAIResponseHeaderRectifierTimeouts)
}

func defaultOpenAIFirstTokenRectifierTimeoutsFromConfig(cfg *config.Config) []int {
	if cfg != nil {
		if values := sanitizePositiveIntSlice(cfg.Gateway.OpenAIStreamFirstTokenRectifierTimeouts); len(values) > 0 {
			return values
		}
	}
	return cloneIntSlice(defaultOpenAIFirstTokenRectifierTimeouts)
}

func parseOpenAIStreamRectifierTimeoutsSettingOrDefault(settings map[string]string, key string, fallback []int) []int {
	fallback = sanitizePositiveIntSlice(fallback)
	if settings == nil {
		return fallback
	}
	raw, ok := settings[key]
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	var values []int
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		slog.Warn("failed to parse openai stream rectifier timeouts", "key", key, "error", err)
		return fallback
	}
	if sanitized := sanitizePositiveIntSlice(values); len(sanitized) > 0 {
		return sanitized
	}
	slog.Warn("invalid openai stream rectifier timeouts, using fallback", "key", key)
	return fallback
}

func defaultOpenAIWarmPoolSettingsFromConfig(cfg *config.Config) OpenAIWarmPoolSettings {
	defaults := OpenAIWarmPoolSettings{
		Enabled:                     false,
		BucketTargetSize:            10,
		BucketRefillBelow:           3,
		BucketSyncFillMin:           1,
		BucketEntryTTLSeconds:       30,
		BucketRefillCooldownSeconds: 15,
		BucketRefillIntervalSeconds: 30,
		GlobalTargetSize:            30,
		GlobalRefillBelow:           10,
		GlobalEntryTTLSeconds:       300,
		GlobalRefillCooldownSeconds: 60,
		GlobalRefillIntervalSeconds: 300,
		NetworkErrorPoolSize:        3,
		NetworkErrorEntryTTLSeconds: 120,
		ProbeMaxCandidates:          24,
		ProbeConcurrency:            4,
		ProbeTimeoutSeconds:         15,
		ProbeFailureCooldownSeconds: 120,
	}
	if cfg == nil {
		return defaults
	}
	warmPool := cfg.Gateway.OpenAIWS.AccountWarmPool
	if warmPool.Enabled {
		defaults.Enabled = true
	}
	if warmPool.BucketTargetSize > 0 {
		defaults.BucketTargetSize = warmPool.BucketTargetSize
	}
	if warmPool.BucketRefillBelow > 0 {
		defaults.BucketRefillBelow = warmPool.BucketRefillBelow
	}
	if warmPool.BucketSyncFillMin > 0 {
		defaults.BucketSyncFillMin = warmPool.BucketSyncFillMin
	}
	if warmPool.BucketEntryTTLSeconds > 0 {
		defaults.BucketEntryTTLSeconds = warmPool.BucketEntryTTLSeconds
	}
	if warmPool.BucketRefillCooldownSeconds > 0 {
		defaults.BucketRefillCooldownSeconds = warmPool.BucketRefillCooldownSeconds
	}
	if warmPool.BucketRefillIntervalSeconds > 0 {
		defaults.BucketRefillIntervalSeconds = warmPool.BucketRefillIntervalSeconds
	}
	if warmPool.GlobalTargetSize > 0 {
		defaults.GlobalTargetSize = warmPool.GlobalTargetSize
	}
	if warmPool.GlobalRefillBelow > 0 {
		defaults.GlobalRefillBelow = warmPool.GlobalRefillBelow
	}
	if warmPool.GlobalEntryTTLSeconds > 0 {
		defaults.GlobalEntryTTLSeconds = warmPool.GlobalEntryTTLSeconds
	}
	if warmPool.GlobalRefillCooldownSeconds > 0 {
		defaults.GlobalRefillCooldownSeconds = warmPool.GlobalRefillCooldownSeconds
	}
	if warmPool.GlobalRefillIntervalSeconds > 0 {
		defaults.GlobalRefillIntervalSeconds = warmPool.GlobalRefillIntervalSeconds
	}
	if warmPool.NetworkErrorPoolSize > 0 {
		defaults.NetworkErrorPoolSize = warmPool.NetworkErrorPoolSize
	}
	if warmPool.NetworkErrorEntryTTLSeconds > 0 {
		defaults.NetworkErrorEntryTTLSeconds = warmPool.NetworkErrorEntryTTLSeconds
	}
	if warmPool.ProbeMaxCandidates > 0 {
		defaults.ProbeMaxCandidates = warmPool.ProbeMaxCandidates
	}
	if warmPool.ProbeConcurrency > 0 {
		defaults.ProbeConcurrency = warmPool.ProbeConcurrency
	}
	if warmPool.ProbeTimeoutSeconds > 0 {
		defaults.ProbeTimeoutSeconds = warmPool.ProbeTimeoutSeconds
	}
	if warmPool.ProbeFailureCooldownSeconds > 0 {
		defaults.ProbeFailureCooldownSeconds = warmPool.ProbeFailureCooldownSeconds
	}
	defaults.ReleaseInactiveStartupGroups = warmPool.ReleaseInactiveStartupGroups
	return sanitizeOpenAIWarmPoolSettings(defaults, defaults)
}

func sanitizeOpenAIWarmPoolSettings(input OpenAIWarmPoolSettings, fallback OpenAIWarmPoolSettings) OpenAIWarmPoolSettings {
	result := input
	if result.BucketTargetSize <= 0 {
		result.BucketTargetSize = fallback.BucketTargetSize
	}
	if result.BucketTargetSize <= 0 {
		result.BucketTargetSize = 10
	}
	if result.BucketRefillBelow <= 0 {
		result.BucketRefillBelow = fallback.BucketRefillBelow
	}
	if result.BucketRefillBelow <= 0 {
		result.BucketRefillBelow = 3
	}
	if result.BucketRefillBelow >= result.BucketTargetSize {
		result.BucketRefillBelow = result.BucketTargetSize - 1
	}
	if result.BucketRefillBelow <= 0 {
		result.BucketRefillBelow = 1
	}
	if result.BucketSyncFillMin < 0 {
		result.BucketSyncFillMin = fallback.BucketSyncFillMin
	}
	if result.BucketSyncFillMin < 0 {
		result.BucketSyncFillMin = 0
	}
	if result.BucketSyncFillMin > result.BucketTargetSize {
		result.BucketSyncFillMin = result.BucketTargetSize
	}
	if result.BucketEntryTTLSeconds <= 0 {
		result.BucketEntryTTLSeconds = fallback.BucketEntryTTLSeconds
	}
	if result.BucketEntryTTLSeconds <= 0 {
		result.BucketEntryTTLSeconds = 30
	}
	if result.BucketRefillCooldownSeconds < 0 {
		result.BucketRefillCooldownSeconds = fallback.BucketRefillCooldownSeconds
	}
	if result.BucketRefillCooldownSeconds < 0 {
		result.BucketRefillCooldownSeconds = 15
	}
	if result.BucketRefillIntervalSeconds < 0 {
		result.BucketRefillIntervalSeconds = fallback.BucketRefillIntervalSeconds
	}
	if result.BucketRefillIntervalSeconds < 0 {
		result.BucketRefillIntervalSeconds = 30
	}
	if result.GlobalTargetSize <= 0 {
		result.GlobalTargetSize = fallback.GlobalTargetSize
	}
	if result.GlobalTargetSize <= 0 {
		result.GlobalTargetSize = 30
	}
	if result.GlobalRefillBelow <= 0 {
		result.GlobalRefillBelow = fallback.GlobalRefillBelow
	}
	if result.GlobalRefillBelow <= 0 {
		result.GlobalRefillBelow = 10
	}
	if result.GlobalRefillBelow > result.GlobalTargetSize {
		result.GlobalRefillBelow = result.GlobalTargetSize
	}
	if result.GlobalEntryTTLSeconds <= 0 {
		result.GlobalEntryTTLSeconds = fallback.GlobalEntryTTLSeconds
	}
	if result.GlobalEntryTTLSeconds <= 0 {
		result.GlobalEntryTTLSeconds = 300
	}
	if result.GlobalRefillCooldownSeconds < 0 {
		result.GlobalRefillCooldownSeconds = fallback.GlobalRefillCooldownSeconds
	}
	if result.GlobalRefillCooldownSeconds < 0 {
		result.GlobalRefillCooldownSeconds = 60
	}
	if result.GlobalRefillIntervalSeconds < 0 {
		result.GlobalRefillIntervalSeconds = fallback.GlobalRefillIntervalSeconds
	}
	if result.GlobalRefillIntervalSeconds < 0 {
		result.GlobalRefillIntervalSeconds = 300
	}
	if result.NetworkErrorPoolSize < 0 {
		result.NetworkErrorPoolSize = fallback.NetworkErrorPoolSize
	}
	if result.NetworkErrorPoolSize < 0 {
		result.NetworkErrorPoolSize = 3
	}
	if result.NetworkErrorEntryTTLSeconds < 0 {
		result.NetworkErrorEntryTTLSeconds = fallback.NetworkErrorEntryTTLSeconds
	}
	if result.NetworkErrorEntryTTLSeconds < 0 {
		result.NetworkErrorEntryTTLSeconds = 120
	}
	if result.ProbeMaxCandidates <= 0 {
		result.ProbeMaxCandidates = fallback.ProbeMaxCandidates
	}
	if result.ProbeMaxCandidates <= 0 {
		result.ProbeMaxCandidates = 24
	}
	if result.ProbeConcurrency <= 0 {
		result.ProbeConcurrency = fallback.ProbeConcurrency
	}
	if result.ProbeConcurrency <= 0 {
		result.ProbeConcurrency = 4
	}
	if result.ProbeTimeoutSeconds <= 0 {
		result.ProbeTimeoutSeconds = fallback.ProbeTimeoutSeconds
	}
	if result.ProbeTimeoutSeconds <= 0 {
		result.ProbeTimeoutSeconds = 15
	}
	if result.ProbeFailureCooldownSeconds < 0 {
		result.ProbeFailureCooldownSeconds = fallback.ProbeFailureCooldownSeconds
	}
	if result.ProbeFailureCooldownSeconds < 0 {
		result.ProbeFailureCooldownSeconds = 120
	}
	result.StartupGroupIDs = normalizePositiveInt64Slice(result.StartupGroupIDs)
	return result
}

func openAIWarmPoolSettingsFromSystemSettings(settings *SystemSettings, fallback OpenAIWarmPoolSettings) OpenAIWarmPoolSettings {
	if settings == nil {
		return cloneOpenAIWarmPoolSettings(fallback)
	}
	return sanitizeOpenAIWarmPoolSettings(OpenAIWarmPoolSettings{
		Enabled:                      settings.OpenAIWarmPoolEnabled,
		BucketTargetSize:             settings.OpenAIWarmPoolBucketTargetSize,
		BucketRefillBelow:            settings.OpenAIWarmPoolBucketRefillBelow,
		BucketSyncFillMin:            settings.OpenAIWarmPoolBucketSyncFillMin,
		BucketEntryTTLSeconds:        settings.OpenAIWarmPoolBucketEntryTTLSeconds,
		BucketRefillCooldownSeconds:  settings.OpenAIWarmPoolBucketRefillCooldownSeconds,
		BucketRefillIntervalSeconds:  settings.OpenAIWarmPoolBucketRefillIntervalSeconds,
		GlobalTargetSize:             settings.OpenAIWarmPoolGlobalTargetSize,
		GlobalRefillBelow:            settings.OpenAIWarmPoolGlobalRefillBelow,
		GlobalEntryTTLSeconds:        settings.OpenAIWarmPoolGlobalEntryTTLSeconds,
		GlobalRefillCooldownSeconds:  settings.OpenAIWarmPoolGlobalRefillCooldownSeconds,
		GlobalRefillIntervalSeconds:  settings.OpenAIWarmPoolGlobalRefillIntervalSeconds,
		NetworkErrorPoolSize:         settings.OpenAIWarmPoolNetworkErrorPoolSize,
		NetworkErrorEntryTTLSeconds:  settings.OpenAIWarmPoolNetworkErrorEntryTTLSeconds,
		ProbeMaxCandidates:           settings.OpenAIWarmPoolProbeMaxCandidates,
		ProbeConcurrency:             settings.OpenAIWarmPoolProbeConcurrency,
		ProbeTimeoutSeconds:          settings.OpenAIWarmPoolProbeTimeoutSeconds,
		ProbeFailureCooldownSeconds:  settings.OpenAIWarmPoolProbeFailureCooldownSeconds,
		StartupGroupIDs:              cloneInt64Slice(settings.OpenAIWarmPoolStartupGroupIDs),
		ReleaseInactiveStartupGroups: settings.OpenAIWarmPoolReleaseInactiveStartupGroups,
	}, fallback)
}

func cloneOpenAIWarmPoolSettings(settings OpenAIWarmPoolSettings) OpenAIWarmPoolSettings {
	settings.StartupGroupIDs = cloneInt64Slice(settings.StartupGroupIDs)
	return settings
}

func applyOpenAIWarmPoolSanitizationToSystemSettings(settings *SystemSettings, fallback OpenAIWarmPoolSettings) {
	if settings == nil {
		return
	}
	sanitized := openAIWarmPoolSettingsFromSystemSettings(settings, fallback)
	settings.OpenAIWarmPoolEnabled = sanitized.Enabled
	settings.OpenAIWarmPoolBucketTargetSize = sanitized.BucketTargetSize
	settings.OpenAIWarmPoolBucketRefillBelow = sanitized.BucketRefillBelow
	settings.OpenAIWarmPoolBucketSyncFillMin = sanitized.BucketSyncFillMin
	settings.OpenAIWarmPoolBucketEntryTTLSeconds = sanitized.BucketEntryTTLSeconds
	settings.OpenAIWarmPoolBucketRefillCooldownSeconds = sanitized.BucketRefillCooldownSeconds
	settings.OpenAIWarmPoolBucketRefillIntervalSeconds = sanitized.BucketRefillIntervalSeconds
	settings.OpenAIWarmPoolGlobalTargetSize = sanitized.GlobalTargetSize
	settings.OpenAIWarmPoolGlobalRefillBelow = sanitized.GlobalRefillBelow
	settings.OpenAIWarmPoolGlobalEntryTTLSeconds = sanitized.GlobalEntryTTLSeconds
	settings.OpenAIWarmPoolGlobalRefillCooldownSeconds = sanitized.GlobalRefillCooldownSeconds
	settings.OpenAIWarmPoolGlobalRefillIntervalSeconds = sanitized.GlobalRefillIntervalSeconds
	settings.OpenAIWarmPoolNetworkErrorPoolSize = sanitized.NetworkErrorPoolSize
	settings.OpenAIWarmPoolNetworkErrorEntryTTLSeconds = sanitized.NetworkErrorEntryTTLSeconds
	settings.OpenAIWarmPoolProbeMaxCandidates = sanitized.ProbeMaxCandidates
	settings.OpenAIWarmPoolProbeConcurrency = sanitized.ProbeConcurrency
	settings.OpenAIWarmPoolProbeTimeoutSeconds = sanitized.ProbeTimeoutSeconds
	settings.OpenAIWarmPoolProbeFailureCooldownSeconds = sanitized.ProbeFailureCooldownSeconds
	settings.OpenAIWarmPoolStartupGroupIDs = cloneInt64Slice(sanitized.StartupGroupIDs)
	settings.OpenAIWarmPoolReleaseInactiveStartupGroups = sanitized.ReleaseInactiveStartupGroups
}

func parseBoolSettingOrDefault(settings map[string]string, key string, defaultValue bool) bool {
	if v, ok := settings[key]; ok {
		if normalized := strings.TrimSpace(v); normalized != "" {
			return normalized == "true"
		}
	}
	return defaultValue
}

func parseFloatSettingOrDefault(settings map[string]string, key string, defaultValue float64) float64 {
	if v, ok := settings[key]; ok {
		if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return parsed
		}
	}
	return defaultValue
}

func parseIntSettingOrDefault(settings map[string]string, key string, defaultValue int) int {
	if v, ok := settings[key]; ok {
		if parsed, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return parsed
		}
	}
	return defaultValue
}

func (s *SettingService) GetOpenAIWarmPoolSettings(ctx context.Context) OpenAIWarmPoolSettings {

	var cfg *config.Config
	if s != nil {
		cfg = s.cfg
	}
	defaults := defaultOpenAIWarmPoolSettingsFromConfig(cfg)
	if s == nil || s.settingRepo == nil {
		return cloneOpenAIWarmPoolSettings(defaults)
	}
	if cached, ok := openAIWarmPoolCache.Load().(*cachedOpenAIWarmPoolSettings); ok && cached != nil {
		if time.Now().UnixNano() < cached.expiresAt {
			return cloneOpenAIWarmPoolSettings(cached.settings)
		}
	}
	val, _, _ := openAIWarmPoolSF.Do("openai_warm_pool", func() (any, error) {
		if cached, ok := openAIWarmPoolCache.Load().(*cachedOpenAIWarmPoolSettings); ok && cached != nil {
			if time.Now().UnixNano() < cached.expiresAt {
				return cloneOpenAIWarmPoolSettings(cached.settings), nil
			}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAIWarmPoolDBTimeout)
		defer cancel()
		values, err := s.settingRepo.GetMultiple(dbCtx, []string{
			SettingKeyOpenAIWarmPoolEnabled,
			SettingKeyOpenAIWarmPoolBucketTargetSize,
			SettingKeyOpenAIWarmPoolBucketRefillBelow,
			SettingKeyOpenAIWarmPoolBucketSyncFillMin,
			SettingKeyOpenAIWarmPoolBucketEntryTTLSeconds,
			SettingKeyOpenAIWarmPoolBucketRefillCooldownSeconds,
			SettingKeyOpenAIWarmPoolBucketRefillIntervalSeconds,
			SettingKeyOpenAIWarmPoolGlobalTargetSize,
			SettingKeyOpenAIWarmPoolGlobalRefillBelow,
			SettingKeyOpenAIWarmPoolGlobalEntryTTLSeconds,
			SettingKeyOpenAIWarmPoolGlobalRefillCooldownSeconds,
			SettingKeyOpenAIWarmPoolGlobalRefillIntervalSeconds,
			SettingKeyOpenAIWarmPoolNetworkErrorPoolSize,
			SettingKeyOpenAIWarmPoolNetworkErrorEntryTTLSeconds,
			SettingKeyOpenAIWarmPoolProbeMaxCandidates,
			SettingKeyOpenAIWarmPoolProbeConcurrency,
			SettingKeyOpenAIWarmPoolProbeTimeoutSeconds,
			SettingKeyOpenAIWarmPoolProbeFailureCooldownSeconds,
			SettingKeyOpenAIWarmPoolStartupGroupIDs,
			SettingKeyOpenAIWarmPoolReleaseInactiveStartupGroups,
		})
		if err != nil {
			slog.Warn("failed to get openai warm pool settings", "error", err)
			openAIWarmPoolCache.Store(&cachedOpenAIWarmPoolSettings{
				settings:  defaults,
				expiresAt: time.Now().Add(openAIWarmPoolErrorTTL).UnixNano(),
			})
			return defaults, nil
		}
		settings := sanitizeOpenAIWarmPoolSettings(OpenAIWarmPoolSettings{
			Enabled:                      parseBoolSettingOrDefault(values, SettingKeyOpenAIWarmPoolEnabled, defaults.Enabled),
			BucketTargetSize:             parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolBucketTargetSize, defaults.BucketTargetSize),
			BucketRefillBelow:            parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolBucketRefillBelow, defaults.BucketRefillBelow),
			BucketSyncFillMin:            parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolBucketSyncFillMin, defaults.BucketSyncFillMin),
			BucketEntryTTLSeconds:        parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolBucketEntryTTLSeconds, defaults.BucketEntryTTLSeconds),
			BucketRefillCooldownSeconds:  parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolBucketRefillCooldownSeconds, defaults.BucketRefillCooldownSeconds),
			BucketRefillIntervalSeconds:  parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolBucketRefillIntervalSeconds, defaults.BucketRefillIntervalSeconds),
			GlobalTargetSize:             parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolGlobalTargetSize, defaults.GlobalTargetSize),
			GlobalRefillBelow:            parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolGlobalRefillBelow, defaults.GlobalRefillBelow),
			GlobalEntryTTLSeconds:        parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolGlobalEntryTTLSeconds, defaults.GlobalEntryTTLSeconds),
			GlobalRefillCooldownSeconds:  parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolGlobalRefillCooldownSeconds, defaults.GlobalRefillCooldownSeconds),
			GlobalRefillIntervalSeconds:  parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolGlobalRefillIntervalSeconds, defaults.GlobalRefillIntervalSeconds),
			NetworkErrorPoolSize:         parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolNetworkErrorPoolSize, defaults.NetworkErrorPoolSize),
			NetworkErrorEntryTTLSeconds:  parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolNetworkErrorEntryTTLSeconds, defaults.NetworkErrorEntryTTLSeconds),
			ProbeMaxCandidates:           parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolProbeMaxCandidates, defaults.ProbeMaxCandidates),
			ProbeConcurrency:             parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolProbeConcurrency, defaults.ProbeConcurrency),
			ProbeTimeoutSeconds:          parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolProbeTimeoutSeconds, defaults.ProbeTimeoutSeconds),
			ProbeFailureCooldownSeconds:  parseIntSettingOrDefault(values, SettingKeyOpenAIWarmPoolProbeFailureCooldownSeconds, defaults.ProbeFailureCooldownSeconds),
			StartupGroupIDs:              parsePositiveInt64CSV(values[SettingKeyOpenAIWarmPoolStartupGroupIDs]),
			ReleaseInactiveStartupGroups: parseBoolSettingOrDefault(values, SettingKeyOpenAIWarmPoolReleaseInactiveStartupGroups, defaults.ReleaseInactiveStartupGroups),
		}, defaults)
		openAIWarmPoolCache.Store(&cachedOpenAIWarmPoolSettings{
			settings:  settings,
			expiresAt: time.Now().Add(openAIWarmPoolCacheTTL).UnixNano(),
		})
		return settings, nil
	})
	if settings, ok := val.(OpenAIWarmPoolSettings); ok {
		return cloneOpenAIWarmPoolSettings(settings)
	}
	return cloneOpenAIWarmPoolSettings(defaults)
}

// IsRewriteMessageCacheControlEnabled 检查是否启用 messages cache_control 改写。
func (s *SettingService) IsRewriteMessageCacheControlEnabled(ctx context.Context) bool {
	return s.getGatewayForwardingSettings(ctx).rewriteMessageCacheControl
}

// IsClientDatelineNormalizationEnabled 检查是否启用 Anthropic OAuth/SetupToken 请求体
// 的客户端 dateline 归一化。默认开启。
func (s *SettingService) IsClientDatelineNormalizationEnabled(ctx context.Context) bool {
	return s.getGatewayForwardingSettings(ctx).clientDatelineNormalization
}

// GetClaudeOAuthSystemPromptInjectionSettings returns the Claude OAuth mimic
// system block switch, legacy custom expansion prompt, and configurable blocks JSON.
// Empty values mean use the built-in Claude Code default blocks.
func (s *SettingService) GetClaudeOAuthSystemPromptInjectionSettings(ctx context.Context) (enabled bool, prompt string, blocks string) {
	result := s.getGatewayForwardingSettings(ctx)
	return result.claudeOAuthSystemPromptInjection, result.claudeOAuthSystemPrompt, result.claudeOAuthSystemPromptBlocks
}

// GetClaudeCodeVersionBounds 获取 Claude Code 版本号上下限要求
// 使用进程内 atomic.Value 缓存，60 秒 TTL，热路径零锁开销
// singleflight 防止缓存过期时 thundering herd
// 返回空字符串表示不做对应方向的版本检查
func (s *SettingService) GetClaudeCodeVersionBounds(ctx context.Context) (min, max string) {
	if cached, ok := versionBoundsCache.Load().(*cachedVersionBounds); ok {
		if time.Now().UnixNano() < cached.expiresAt {
			return cached.min, cached.max
		}
	}
	// singleflight: 同一时刻只有一个 goroutine 查询 DB，其余复用结果
	type bounds struct{ min, max string }
	result, err, _ := versionBoundsSF.Do("version_bounds", func() (any, error) {
		// 二次检查，避免排队的 goroutine 重复查询
		if cached, ok := versionBoundsCache.Load().(*cachedVersionBounds); ok {
			if time.Now().UnixNano() < cached.expiresAt {
				return bounds{cached.min, cached.max}, nil
			}
		}
		// 使用独立 context：断开请求取消链，避免客户端断连导致空值被长期缓存
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), versionBoundsDBTimeout)
		defer cancel()
		values, err := s.settingRepo.GetMultiple(dbCtx, []string{
			SettingKeyMinClaudeCodeVersion,
			SettingKeyMaxClaudeCodeVersion,
		})
		if err != nil {
			// fail-open: DB 错误时不阻塞请求，但记录日志并使用短 TTL 快速重试
			slog.Warn("failed to get claude code version bounds setting, skipping version check", "error", err)
			versionBoundsCache.Store(&cachedVersionBounds{
				min:       "",
				max:       "",
				expiresAt: time.Now().Add(versionBoundsErrorTTL).UnixNano(),
			})
			return bounds{"", ""}, nil
		}
		b := bounds{
			min: values[SettingKeyMinClaudeCodeVersion],
			max: values[SettingKeyMaxClaudeCodeVersion],
		}
		versionBoundsCache.Store(&cachedVersionBounds{
			min:       b.min,
			max:       b.max,
			expiresAt: time.Now().Add(versionBoundsCacheTTL).UnixNano(),
		})
		return b, nil
	})
	if err != nil {
		return "", ""
	}
	b, ok := result.(bounds)
	if !ok {
		return "", ""
	}
	return b.min, b.max
}

// GetOpenAIQuotaAutoPauseSettings returns the current global default quota auto-pause
// settings. It is invoked on the OpenAI scheduling hot path (once per request) and is
// therefore designed to never block on the DB:
//
//   - Fresh cached value → returned immediately.
//   - Stale or empty cache → the last known value is returned, and a background
//     goroutine refreshes the cache via singleflight (stale-while-revalidate).
//   - First call with no cache yet → zero defaults are returned and the same async
//     refresh is kicked off; the next call gets the freshly populated value.
//
// Callers that need the freshly persisted value synchronously (tests, post-update
// confirmation, optional startup warm-up) should call WarmOpenAIQuotaAutoPauseSettings.
func (s *SettingService) GetOpenAIQuotaAutoPauseSettings(ctx context.Context) OpsOpenAIAccountQuotaAutoPauseSettings {
	if s == nil {
		return OpsOpenAIAccountQuotaAutoPauseSettings{}
	}
	cached, _ := s.openAIQuotaAutoPauseSettingsCache.Load().(*cachedOpenAIQuotaAutoPauseSettings)
	now := time.Now().UnixNano()
	if cached != nil && now < cached.expiresAt {
		return cached.settings
	}
	// Stale or unset: trigger background refresh without blocking this request.
	// singleflight.DoChan dedupes concurrent refreshes; we deliberately ignore the
	// returned channel — the result is observable via the atomic cache.
	s.openAIQuotaAutoPauseSettingsSF.DoChan(openAIQuotaAutoPauseSettingsRefreshKey, func() (any, error) {
		s.refreshOpenAIQuotaAutoPauseSettings(context.Background())
		return nil, nil
	})
	if cached != nil {
		return cached.settings // serve stale value while revalidating
	}
	return OpsOpenAIAccountQuotaAutoPauseSettings{}
}

// WarmOpenAIQuotaAutoPauseSettings synchronously loads the quota auto-pause settings
// into the in-memory cache. Useful for application startup (so the first request hits
// a warm cache) and for tests that need deterministic reads immediately after
// constructing the service.
func (s *SettingService) WarmOpenAIQuotaAutoPauseSettings(ctx context.Context) OpsOpenAIAccountQuotaAutoPauseSettings {
	if s == nil {
		return OpsOpenAIAccountQuotaAutoPauseSettings{}
	}
	s.refreshOpenAIQuotaAutoPauseSettings(ctx)
	cached, _ := s.openAIQuotaAutoPauseSettingsCache.Load().(*cachedOpenAIQuotaAutoPauseSettings)
	if cached == nil {
		return OpsOpenAIAccountQuotaAutoPauseSettings{}
	}
	return cached.settings
}

// refreshOpenAIQuotaAutoPauseSettings reads the latest settings from the DB and stores
// them into the in-memory cache. On error it stores the prior value (or zero defaults
// if nothing is cached yet) with the shorter error TTL so the next refresh comes
// sooner. Always uses its own timeout-bounded context to keep refresh latency
// predictable regardless of the caller.
func (s *SettingService) refreshOpenAIQuotaAutoPauseSettings(ctx context.Context) {
	if s == nil || s.settingRepo == nil {
		return
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAIQuotaAutoPauseSettingsDBTimeout)
	defer cancel()

	settings := OpsOpenAIAccountQuotaAutoPauseSettings{}
	ttl := openAIQuotaAutoPauseSettingsCacheTTL
	raw, err := s.settingRepo.GetValue(dbCtx, SettingKeyOpsAdvancedSettings)
	if err == nil {
		cfg := defaultOpsAdvancedSettings()
		if strings.TrimSpace(raw) != "" {
			if jsonErr := json.Unmarshal([]byte(raw), cfg); jsonErr == nil {
				normalizeOpsAdvancedSettings(cfg)
			}
		}
		settings = cfg.OpenAIAccountQuotaAutoPause
	} else if !errors.Is(err, ErrSettingNotFound) {
		// Real error: keep serving prior value but refresh sooner.
		if prior, _ := s.openAIQuotaAutoPauseSettingsCache.Load().(*cachedOpenAIQuotaAutoPauseSettings); prior != nil {
			settings = prior.settings
		}
		ttl = openAIQuotaAutoPauseSettingsErrorTTL
	}

	s.openAIQuotaAutoPauseSettingsCache.Store(&cachedOpenAIQuotaAutoPauseSettings{
		settings:  settings,
		expiresAt: time.Now().Add(ttl).UnixNano(),
	})
}

// SetOpenAIQuotaAutoPauseSettings writes the given settings directly into the in-memory
// cache. Called from settings-write code paths so that the next read reflects the new
// value immediately, without waiting for the background refresh.
func (s *SettingService) SetOpenAIQuotaAutoPauseSettings(settings OpsOpenAIAccountQuotaAutoPauseSettings) {
	if s == nil {
		return
	}
	s.openAIQuotaAutoPauseSettingsCache.Store(&cachedOpenAIQuotaAutoPauseSettings{
		settings:  settings,
		expiresAt: time.Now().Add(openAIQuotaAutoPauseSettingsCacheTTL).UnixNano(),
	})
}
