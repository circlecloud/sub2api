package repository

import (
	"context"
	"time"
)

func (c *geminiTokenCache) AcquireOwnedRefreshLock(ctx context.Context, key, owner string, ttl time.Duration) (bool, error) {
	return c.rdb.SetNX(ctx, oauthRefreshLockKeyPrefix+key, owner, ttl).Result()
}

func (c *geminiTokenCache) ReleaseOwnedRefreshLock(ctx context.Context, key, owner string) error {
	return c.rdb.Eval(ctx, `if redis.call("GET", KEYS[1]) == ARGV[1] then return redis.call("DEL", KEYS[1]) else return 0 end`, []string{oauthRefreshLockKeyPrefix + key}, owner).Err()
}
