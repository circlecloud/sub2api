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

var errProxyPoolMemberObservabilityRedisUnavailable = errors.New("proxy pool member observability Redis client is unavailable")

const (
	proxyPoolMemberConnectivityPrefix = "proxy_pool:member_connectivity:"
	proxyPoolMemberUpstreamPrefix     = "proxy_pool:member_upstream:"
)

type proxyPoolMemberObservabilityCache struct {
	rdb *redis.Client
}

func NewProxyPoolMemberObservabilityCache(rdb *redis.Client) service.ProxyPoolMemberObservabilityCache {
	return &proxyPoolMemberObservabilityCache{rdb: rdb}
}

func (c *proxyPoolMemberObservabilityCache) redisReady() error {
	if c == nil || c.rdb == nil {
		return errProxyPoolMemberObservabilityRedisUnavailable
	}
	return nil
}

func (c *proxyPoolMemberObservabilityCache) GetMemberConnectivityStates(ctx context.Context, poolID int64, memberIDs []int64) (map[int64]service.ProxyPoolMemberConnectivityState, error) {
	out := make(map[int64]service.ProxyPoolMemberConnectivityState)
	if err := c.redisReady(); err != nil {
		return out, err
	}
	requested, keys := proxyPoolMemberObservabilityKeys(poolID, memberIDs, proxyPoolMemberConnectivityKey)
	if len(keys) == 0 {
		return out, nil
	}
	values, err := c.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return out, err
	}
	for i, value := range values {
		payload, ok := proxyPoolMemberObservabilityPayload(value)
		if !ok {
			continue
		}
		var state service.ProxyPoolMemberConnectivityState
		if json.Unmarshal(payload, &state) != nil {
			continue
		}
		out[requested[i]] = state
	}
	return out, nil
}

func (c *proxyPoolMemberObservabilityCache) GetMemberUpstreamStates(ctx context.Context, poolID int64, memberIDs []int64) (map[int64]service.ProxyPoolMemberUpstreamState, error) {
	out := make(map[int64]service.ProxyPoolMemberUpstreamState)
	if err := c.redisReady(); err != nil {
		return out, err
	}
	requested, keys := proxyPoolMemberObservabilityKeys(poolID, memberIDs, proxyPoolMemberUpstreamKey)
	if len(keys) == 0 {
		return out, nil
	}
	values, err := c.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return out, err
	}
	for i, value := range values {
		payload, ok := proxyPoolMemberObservabilityPayload(value)
		if !ok {
			continue
		}
		var state service.ProxyPoolMemberUpstreamState
		if json.Unmarshal(payload, &state) != nil {
			continue
		}
		out[requested[i]] = state
	}
	return out, nil
}

func (c *proxyPoolMemberObservabilityCache) SetMemberConnectivityState(ctx context.Context, poolID, memberID int64, state service.ProxyPoolMemberConnectivityState, ttl time.Duration) error {
	return c.setState(ctx, proxyPoolMemberConnectivityKey(poolID, memberID), poolID, memberID, state, ttl, service.DefaultProxyPoolMemberConnectivityTTL)
}

func (c *proxyPoolMemberObservabilityCache) SetMemberUpstreamState(ctx context.Context, poolID, memberID int64, state service.ProxyPoolMemberUpstreamState, ttl time.Duration) error {
	return c.setState(ctx, proxyPoolMemberUpstreamKey(poolID, memberID), poolID, memberID, state, ttl, service.DefaultProxyPoolMemberUpstreamTTL)
}

func (c *proxyPoolMemberObservabilityCache) setState(ctx context.Context, key string, poolID, memberID int64, state any, ttl, defaultTTL time.Duration) error {
	if err := c.redisReady(); err != nil {
		return err
	}
	if poolID <= 0 || memberID <= 0 {
		return nil
	}
	if ttl <= 0 {
		ttl = defaultTTL
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return c.rdb.Set(ctx, key, payload, ttl).Err()
}

func (c *proxyPoolMemberObservabilityCache) DeleteMemberStates(ctx context.Context, poolID, memberID int64) error {
	return c.DeletePoolMemberStates(ctx, poolID, []int64{memberID})
}

func (c *proxyPoolMemberObservabilityCache) DeletePoolMemberStates(ctx context.Context, poolID int64, memberIDs []int64) error {
	if err := c.redisReady(); err != nil {
		return err
	}
	_, connectivityKeys := proxyPoolMemberObservabilityKeys(poolID, memberIDs, proxyPoolMemberConnectivityKey)
	_, upstreamKeys := proxyPoolMemberObservabilityKeys(poolID, memberIDs, proxyPoolMemberUpstreamKey)
	keys := append(connectivityKeys, upstreamKeys...)
	if len(keys) == 0 {
		return nil
	}
	return c.rdb.Del(ctx, keys...).Err()
}

func proxyPoolMemberObservabilityKeys(poolID int64, memberIDs []int64, keyFn func(int64, int64) string) ([]int64, []string) {
	if poolID <= 0 || len(memberIDs) == 0 {
		return nil, nil
	}
	requested := make([]int64, 0, len(memberIDs))
	keys := make([]string, 0, len(memberIDs))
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
		keys = append(keys, keyFn(poolID, memberID))
	}
	return requested, keys
}

func proxyPoolMemberObservabilityPayload(value any) ([]byte, bool) {
	switch typed := value.(type) {
	case string:
		return []byte(typed), true
	case []byte:
		return typed, true
	default:
		return nil, false
	}
}

func proxyPoolMemberConnectivityKey(poolID, memberID int64) string {
	return fmt.Sprintf("%s%s:%s", proxyPoolMemberConnectivityPrefix, strconv.FormatInt(poolID, 10), strconv.FormatInt(memberID, 10))
}

func proxyPoolMemberUpstreamKey(poolID, memberID int64) string {
	return fmt.Sprintf("%s%s:%s", proxyPoolMemberUpstreamPrefix, strconv.FormatInt(poolID, 10), strconv.FormatInt(memberID, 10))
}
