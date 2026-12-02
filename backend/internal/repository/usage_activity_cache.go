package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	usageActivityCacheVersion = "v2"
	usageActivitySnapshotTTL  = 8 * 24 * time.Hour
)

type UsageActivityCache struct {
	rdb redis.UniversalClient
}

func NewUsageActivityCache(rdb redis.UniversalClient) *UsageActivityCache {
	return &UsageActivityCache{rdb: rdb}
}

func (c *UsageActivityCache) GetUsageActivitySnapshot(ctx context.Context, weekStart string, userID int64, timezoneName string) (*service.UsageActivitySnapshot, error) {
	payload, err := c.rdb.Get(ctx, c.snapshotKey(weekStart, userID, timezoneName)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, service.ErrUsageActivityCacheMiss
	}
	if err != nil {
		return nil, err
	}
	var snapshot service.UsageActivitySnapshot
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return nil, fmt.Errorf("%w: %v", service.ErrUsageActivityCacheCorrupt, err)
	}
	if strings.TrimSpace(snapshot.Coverage.Start) == "" || strings.TrimSpace(snapshot.Coverage.End) == "" || snapshot.Items == nil {
		return nil, service.ErrUsageActivityCacheCorrupt
	}
	return &snapshot, nil
}

func (c *UsageActivityCache) SetUsageActivitySnapshot(ctx context.Context, weekStart string, userID int64, timezoneName string, snapshot *service.UsageActivitySnapshot) error {
	if snapshot == nil {
		return errors.New("nil usage activity snapshot")
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	return c.rdb.Set(ctx, c.snapshotKey(weekStart, userID, timezoneName), payload, usageActivitySnapshotTTL).Err()
}

func (c *UsageActivityCache) snapshotKey(weekStart string, userID int64, timezoneName string) string {
	return fmt.Sprintf("usage:activity:%s:%s:%d:%s", usageActivityCacheVersion, weekStart, userID, timezoneName)
}
