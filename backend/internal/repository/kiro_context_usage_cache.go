package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

// kiroContextUsageDefaultTTL 是调用方传入非正 TTL 时的兜底有效期，避免写入永不过期的 key。
const kiroContextUsageDefaultTTL = 24 * time.Hour

// GetKiroContextUsage 读取 Kiro 会话上一次请求的用量原始值；未命中返回 ("", false, nil)。
// 取值的解析由 service 层负责。
func (c *gatewayCache) GetKiroContextUsage(ctx context.Context, key string) (string, bool, error) {
	if c == nil || c.rdb == nil {
		return "", false, errors.New("gateway cache unavailable")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", false, nil
	}
	value, err := c.rdb.Get(ctx, key).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return "", false, nil
		}
		return "", false, err
	}
	return value, true, nil
}

// SetKiroContextUsage 覆盖写入会话用量原始值，并把有效期重置为 ttl。
func (c *gatewayCache) SetKiroContextUsage(ctx context.Context, key string, value string, ttl time.Duration) error {
	if c == nil || c.rdb == nil {
		return errors.New("gateway cache unavailable")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("invalid kiro context usage key")
	}
	if ttl <= 0 {
		ttl = kiroContextUsageDefaultTTL
	}
	return c.rdb.Set(ctx, key, value, ttl).Err()
}

// Compile-time assertion: gatewayCache must implement KiroContextUsageStore.
var _ service.KiroContextUsageStore = (*gatewayCache)(nil)
