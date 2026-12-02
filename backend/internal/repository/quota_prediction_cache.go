package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const quotaPredictionTTL = 120 * 24 * time.Hour

type quotaPredictionCache struct{ rdb *redis.Client }

func NewQuotaPredictionCache(rdb *redis.Client) service.QuotaPredictionCache {
	return &quotaPredictionCache{rdb: rdb}
}

func quotaPredictionKey(id int64, scope string) string {
	return fmt.Sprintf("quota:prediction:v1:%d:%s", id, scope)
}

func (c *quotaPredictionCache) Get(ctx context.Context, id int64, scope string) (*service.QuotaPredictionDocument, error) {
	data, err := c.rdb.Get(ctx, quotaPredictionKey(id, scope)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc service.QuotaPredictionDocument
	// Corrupt JSON is disposable; a later observation may establish a new document.
	if json.Unmarshal(data, &doc) != nil {
		return nil, nil
	}
	return &doc, nil
}

func (c *quotaPredictionCache) Set(ctx context.Context, id int64, scope string, doc *service.QuotaPredictionDocument) error {
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return c.rdb.Set(ctx, quotaPredictionKey(id, scope), data, quotaPredictionTTL).Err()
}
