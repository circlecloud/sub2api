package repository

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	kiroAccountFlowQueueKeyPrefix     = "queue:kiro:account-flow:"
	kiroAccountFlowStartKeyPrefix     = "kiro:account-flow:start:"
	kiroAccountFlowAdmissionKeyPrefix = "lock:kiro:account-flow:admission:"
)

var kiroAccountFlowEnqueueScript = redis.NewScript(`
	local key = KEYS[1]
	local maxSize = tonumber(ARGV[1])
	local token = ARGV[2]
	local ttlMillis = tonumber(ARGV[3])
	local current = redis.call('LLEN', key)
	if maxSize <= 0 or current >= maxSize then
		return {0, current}
	end
	redis.call('RPUSH', key, token)
	local newLen = current + 1
	if ttlMillis > 0 then
		redis.call('PEXPIRE', key, ttlMillis)
	end
	return {1, newLen}
`)

var kiroAccountFlowPopHeadScript = redis.NewScript(`
	local key = KEYS[1]
	local token = ARGV[1]
	local head = redis.call('LINDEX', key, 0)
	if head == false or head ~= token then
		return 0
	end
	redis.call('LPOP', key)
	return 1
`)

var kiroAccountFlowReleaseAdmissionScript = redis.NewScript(`
	local key = KEYS[1]
	local token = ARGV[1]
	if redis.call('GET', key) ~= token then
		return 0
	end
	redis.call('DEL', key)
	return 1
`)

type kiroAccountFlowStore struct {
	rdb redis.UniversalClient
}

func NewKiroAccountFlowStore(rdb redis.UniversalClient) service.KiroAccountFlowStore {
	return &kiroAccountFlowStore{rdb: rdb}
}

func (s *kiroAccountFlowStore) TryAcquireAdmission(ctx context.Context, poolHash, token string, ttl time.Duration) (bool, error) {
	return s.rdb.SetNX(ctx, kiroAccountFlowAdmissionKey(poolHash), token, ttl).Result()
}

func (s *kiroAccountFlowStore) ReleaseAdmission(ctx context.Context, poolHash, token string) error {
	return kiroAccountFlowReleaseAdmissionScript.Run(ctx, s.rdb, []string{kiroAccountFlowAdmissionKey(poolHash)}, token).Err()
}

func (s *kiroAccountFlowStore) QueueLength(ctx context.Context, poolHash string) (int, error) {
	length, err := s.rdb.LLen(ctx, kiroAccountFlowQueueKey(poolHash)).Result()
	if err != nil {
		return 0, err
	}
	return int(length), nil
}

func (s *kiroAccountFlowStore) EnqueueIfNotFull(ctx context.Context, poolHash, token string, maxSize int, ttl time.Duration) (bool, int, error) {
	result, err := kiroAccountFlowEnqueueScript.Run(ctx, s.rdb, []string{kiroAccountFlowQueueKey(poolHash)}, maxSize, token, ttl.Milliseconds()).Slice()
	if err != nil {
		return false, 0, err
	}
	if len(result) != 2 {
		return false, 0, fmt.Errorf("unexpected kiro account flow enqueue result: %v", result)
	}
	ok, err := redisInt(result[0])
	if err != nil {
		return false, 0, err
	}
	length, err := redisInt(result[1])
	if err != nil {
		return false, 0, err
	}
	return ok == 1, length, nil
}

func (s *kiroAccountFlowStore) Position(ctx context.Context, poolHash, token string) (int, int, bool, error) {
	items, err := s.rdb.LRange(ctx, kiroAccountFlowQueueKey(poolHash), 0, -1).Result()
	if err != nil {
		return 0, 0, false, err
	}
	for i, item := range items {
		if item == token {
			return i, len(items), i == 0, nil
		}
	}
	return 0, len(items), false, service.ErrKiroAccountFlowTokenNotFound
}

func (s *kiroAccountFlowStore) Remove(ctx context.Context, poolHash, token string) error {
	return s.rdb.LRem(ctx, kiroAccountFlowQueueKey(poolHash), 0, token).Err()
}

func (s *kiroAccountFlowStore) PopHeadIfToken(ctx context.Context, poolHash, token string) (bool, error) {
	result, err := kiroAccountFlowPopHeadScript.Run(ctx, s.rdb, []string{kiroAccountFlowQueueKey(poolHash)}, token).Int()
	if err != nil {
		return false, err
	}
	return result == 1, nil
}

func (s *kiroAccountFlowStore) TryStartGate(ctx context.Context, accountID int64, interval time.Duration) (bool, error) {
	if interval <= 0 {
		return true, nil
	}
	return s.rdb.SetNX(ctx, kiroAccountFlowStartKey(accountID), "1", interval).Result()
}

func kiroAccountFlowQueueKey(poolHash string) string {
	return kiroAccountFlowQueueKeyPrefix + poolHash
}

func kiroAccountFlowAdmissionKey(poolHash string) string {
	return kiroAccountFlowAdmissionKeyPrefix + poolHash
}

func kiroAccountFlowStartKey(accountID int64) string {
	return kiroAccountFlowStartKeyPrefix + strconv.FormatInt(accountID, 10)
}

func redisInt(value any) (int, error) {
	switch v := value.(type) {
	case int:
		return v, nil
	case int8:
		return int(v), nil
	case int16:
		return int(v), nil
	case int32:
		return int(v), nil
	case int64:
		return int(v), nil
	case uint:
		return int(v), nil
	case uint8:
		return int(v), nil
	case uint16:
		return int(v), nil
	case uint32:
		return int(v), nil
	case uint64:
		return int(v), nil
	default:
		return 0, fmt.Errorf("unexpected redis integer type %T", value)
	}
}
