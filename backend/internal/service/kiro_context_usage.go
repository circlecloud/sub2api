package service

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// KiroContextUsageStore 是 GatewayCache 的可选能力：按会话保存 Kiro 上一次请求的用量
// （格式见 formatKiroCachedContext），用于把本次输入拆分为缓存读取与非缓存输入。拆分只影响展示，
// 不参与计费。
// 注意：若未来以装饰器包装 GatewayCache，装饰器必须同时实现本接口，否则拆分静默降级为不拆分
// （编译断言只覆盖 *gatewayCache 本体）。
type KiroContextUsageStore interface {
	// GetKiroContextUsage 读取 key 对应的会话用量原始值；未命中返回 ("", false, nil)。
	GetKiroContextUsage(ctx context.Context, key string) (string, bool, error)
	// SetKiroContextUsage 覆盖写入会话用量原始值，并把有效期重置为 ttl。
	SetKiroContextUsage(ctx context.Context, key string, value string, ttl time.Duration) error
}

const (
	kiroContextUsageKeyPrefix = "kiro:ctx_usage:"
	// kiroContextUsageTTL 是会话上下文用量的有效期；同一会话每次完整结束的请求重新写入即续期。
	kiroContextUsageTTL = 24 * time.Hour
	// kiroContextUsageTimeout 限定单次读写耗时，超时按未命中降级，不影响请求。
	kiroContextUsageTimeout = 200 * time.Millisecond
)

// kiroContextUsageKey 构建会话上下文用量 key：kiro:ctx_usage:{apiKeyID}:{cacheKey}。
func kiroContextUsageKey(apiKeyID int64, cacheKey string) string {
	return kiroContextUsageKeyPrefix + strconv.FormatInt(apiKeyID, 10) + ":" + cacheKey
}

// formatKiroCachedContext 把本次用量编码为 "{总输入}:{输出}"（十进制）；总输入为拆分前的
// InputTokens + CacheReadInputTokens，输出 ≤ 0 记为 0。总输入 ≤ 0（无上下文信息）时返回 false。
func formatKiroCachedContext(usage ClaudeUsage) (string, bool) {
	totalInput := usage.InputTokens + usage.CacheReadInputTokens
	if totalInput <= 0 {
		return "", false
	}
	output := max(usage.OutputTokens, 0)
	return strconv.Itoa(totalInput) + ":" + strconv.Itoa(output), true
}

// parseKiroCachedContext 解析 formatKiroCachedContext 的编码，并兼容旧的单值 "{总输入}"
// （输出按 0）。空值、无法解析或含负数时返回 false，按未命中处理。
func parseKiroCachedContext(raw string) (kiro.CachedContext, bool) {
	inputPart, outputPart, hasOutput := strings.Cut(strings.TrimSpace(raw), ":")
	input, err := strconv.Atoi(inputPart)
	if err != nil || input <= 0 {
		return kiro.CachedContext{}, false
	}
	output := 0
	if hasOutput {
		output, err = strconv.Atoi(outputPart)
		if err != nil || output < 0 {
			return kiro.CachedContext{}, false
		}
	}
	return kiro.CachedContext{InputTokens: input, OutputTokens: output}, true
}

// shouldRememberKiroContext 判断本次请求是否完整结束：客户端断开（含流式收尾写失败）或请求
// 已取消时不写入，保留上一次确认的会话用量。c 或 c.Request 为 nil 时视为未取消。
func shouldRememberKiroContext(c *gin.Context, result *ForwardResult) bool {
	if result == nil || result.ClientDisconnect {
		return false
	}
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return false
	}
	return true
}

// kiroContextUsageSession 绑定一次 Kiro 请求与其会话级上下文用量记录；nil 表示不拆分。
type kiroContextUsageSession struct {
	store KiroContextUsageStore
	key   string
}

// contextUsageSession 在缓存 key、API key 与存储能力齐备时返回会话记录，否则返回 nil。
func (s *KiroGatewayService) contextUsageSession(ctx context.Context, c *gin.Context) *kiroContextUsageSession {
	if s == nil || s.cache == nil || c == nil {
		return nil
	}
	store, ok := s.cache.(KiroContextUsageStore)
	if !ok {
		return nil
	}
	cacheKey, ok := KiroCacheKeyFromContext(ctx)
	if !ok {
		return nil
	}
	apiKey := getAPIKeyFromContext(c)
	if apiKey == nil || apiKey.ID <= 0 {
		return nil
	}
	return &kiroContextUsageSession{store: store, key: kiroContextUsageKey(apiKey.ID, cacheKey)}
}

// cachedContext 读取同一会话上一次请求的用量；未命中、读取失败或值无效时返回零值（不拆分）。
func (u *kiroContextUsageSession) cachedContext(ctx context.Context) kiro.CachedContext {
	if u == nil {
		return kiro.CachedContext{}
	}
	opCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), kiroContextUsageTimeout)
	defer cancel()
	raw, ok, err := u.store.GetKiroContextUsage(opCtx, u.key)
	if err != nil {
		logger.FromContext(ctx).Debug("kiro.context_usage.get_failed", zap.Error(err))
		return kiro.CachedContext{}
	}
	if !ok {
		return kiro.CachedContext{}
	}
	prev, _ := parseKiroCachedContext(raw)
	return prev
}

// remember 在请求完整结束时以本次总输入与输出覆盖会话用量并续期（见 shouldRememberKiroContext）；
// 总输入为 0（无上下文信息）时不写入。
func (u *kiroContextUsageSession) remember(ctx context.Context, c *gin.Context, result *ForwardResult) {
	if u == nil || !shouldRememberKiroContext(c, result) {
		return
	}
	value, ok := formatKiroCachedContext(result.Usage)
	if !ok {
		return
	}
	opCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), kiroContextUsageTimeout)
	defer cancel()
	if err := u.store.SetKiroContextUsage(opCtx, u.key, value, kiroContextUsageTTL); err != nil {
		logger.FromContext(ctx).Debug("kiro.context_usage.set_failed", zap.Error(err))
	}
}

// mergeKiroCacheReadForAccountStats 把 Kiro 展示用的缓存读取合并回输入。Kiro 按 credits 计费，
// 拆分只用于展示，账号统计成本仍按拆分前的总输入计算；其他平台原样返回。
func mergeKiroCacheReadForAccountStats(account *Account, tokens UsageTokens) UsageTokens {
	if account == nil || account.Platform != PlatformKiro {
		return tokens
	}
	tokens.InputTokens += tokens.CacheReadTokens
	tokens.CacheReadTokens = 0
	return tokens
}

// applyKiroCachedContextSplit 把聚合响应的总输入按上一次会话用量拆为非缓存输入与缓存读取
// （重复调用结果不变）。
func applyKiroCachedContextSplit(usage *kiro.AnthropicResponseUsage, prev kiro.CachedContext) {
	if usage == nil {
		return
	}
	usage.InputTokens, usage.CacheReadInputTokens = kiro.SplitCachedInputTokens(usage.InputTokens+usage.CacheReadInputTokens, prev)
}
