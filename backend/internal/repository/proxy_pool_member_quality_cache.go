package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

var errProxyPoolMemberQualityRedisUnavailable = errors.New("proxy pool member quality Redis client is unavailable")

const proxyPoolMemberQualityPrefix = "proxy_pool:member_quality:"

type proxyPoolMemberQualityCache struct {
	rdb *redis.Client
}

func NewProxyPoolMemberQualityCache(rdb *redis.Client) service.ProxyPoolMemberQualityCache {
	return &proxyPoolMemberQualityCache{rdb: rdb}
}

func (c *proxyPoolMemberQualityCache) redisReady() error {
	if c == nil || c.rdb == nil {
		return errProxyPoolMemberQualityRedisUnavailable
	}
	return nil
}

func (c *proxyPoolMemberQualityCache) SetMemberQuality(ctx context.Context, poolID, memberID int64, report *service.ProxyQualityCheckResult, ttl time.Duration) error {
	if err := c.redisReady(); err != nil {
		return err
	}
	if poolID <= 0 || memberID <= 0 || report == nil {
		return nil
	}
	if ttl <= 0 {
		ttl = service.DefaultProxyPoolMemberQualityTTL
	}
	payload, err := json.Marshal(report)
	if err != nil {
		return err
	}
	return c.rdb.Set(ctx, proxyPoolMemberQualityKey(poolID, memberID), payload, ttl).Err()
}

func (c *proxyPoolMemberQualityCache) GetMemberQualities(ctx context.Context, poolID int64, memberIDs []int64) (map[int64]service.ProxyQualityCheckResult, error) {
	out := make(map[int64]service.ProxyQualityCheckResult)
	if err := c.redisReady(); err != nil {
		return out, err
	}
	if poolID <= 0 || len(memberIDs) == 0 {
		return out, nil
	}
	keys := make([]string, 0, len(memberIDs))
	requested := make([]int64, 0, len(memberIDs))
	seen := make(map[int64]struct{}, len(memberIDs))
	for _, memberID := range memberIDs {
		if memberID <= 0 {
			continue
		}
		if _, exists := seen[memberID]; exists {
			continue
		}
		seen[memberID] = struct{}{}
		requested = append(requested, memberID)
		keys = append(keys, proxyPoolMemberQualityKey(poolID, memberID))
	}
	if len(keys) == 0 {
		return out, nil
	}
	values, err := c.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return out, err
	}
	for i, value := range values {
		if value == nil {
			continue
		}
		var payload []byte
		switch typed := value.(type) {
		case string:
			payload = []byte(typed)
		case []byte:
			payload = typed
		default:
			continue
		}
		var report service.ProxyQualityCheckResult
		if json.Unmarshal(payload, &report) != nil {
			continue
		}
		out[requested[i]] = report
	}
	return out, nil
}

func (c *proxyPoolMemberQualityCache) DeleteMemberQuality(ctx context.Context, poolID, memberID int64) error {
	if err := c.redisReady(); err != nil {
		return err
	}
	if poolID <= 0 || memberID <= 0 {
		return nil
	}
	return c.rdb.Del(ctx, proxyPoolMemberQualityKey(poolID, memberID)).Err()
}

func proxyPoolMemberQualityKey(poolID, memberID int64) string {
	return fmt.Sprintf("%s%s:%s", proxyPoolMemberQualityPrefix, strconv.FormatInt(poolID, 10), strconv.FormatInt(memberID, 10))
}
