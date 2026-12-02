package repository

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

var errProxyPoolSelectionRedisUnavailable = errors.New("proxy pool selection Redis client is unavailable")

const proxyPoolSelectionIndexTTL = service.DefaultProxyPoolSelectionTTL + 24*time.Hour

var recordProxyPoolSelectionScript = redis.NewScript(`
local current_selected_at = tonumber(redis.call('HGET', KEYS[1], 'last_selected_at') or '0')
local total = redis.call('HINCRBY', KEYS[1], 'total_selections', ARGV[1])
if tonumber(ARGV[2]) > current_selected_at then
  redis.call('HSET', KEYS[1],
    'last_selected_at', ARGV[2],
    'last_target_url', ARGV[3],
    'last_target_host', ARGV[4])
end
redis.call('EXPIRE', KEYS[1], ARGV[5])
redis.call('SADD', KEYS[2], ARGV[6])
redis.call('EXPIRE', KEYS[2], ARGV[7])
return total
`)

type proxyPoolSelectionStore struct {
	rdb      *redis.Client
	ttl      time.Duration
	indexTTL time.Duration
}

func NewProxyPoolSelectionStore(rdb *redis.Client) service.ProxyPoolSelectionStore {
	return &proxyPoolSelectionStore{
		rdb:      rdb,
		ttl:      service.DefaultProxyPoolSelectionTTL,
		indexTTL: proxyPoolSelectionIndexTTL,
	}
}

func (s *proxyPoolSelectionStore) RecordSelection(ctx context.Context, selection service.ProxyPoolSelection) error {
	if err := s.redisReady(); err != nil {
		return err
	}
	if selection.PoolID <= 0 || selection.MemberID <= 0 {
		return nil
	}
	increment := selection.TotalSelections
	if increment <= 0 {
		increment = 1
	}
	selectedAt := selection.LastSelectedAt
	if selectedAt.IsZero() {
		selectedAt = time.Now()
	}
	return recordProxyPoolSelectionScript.Run(ctx, s.rdb, []string{
		proxyPoolSelectionMemberKey(selection.PoolID, selection.MemberID),
		proxyPoolSelectionIndexKey(selection.PoolID),
	},
		increment,
		selectedAt.UnixMicro(),
		selection.LastTargetURL,
		selection.LastTargetHost,
		int64(s.selectionTTL()/time.Second),
		selection.MemberID,
		int64(s.selectionIndexTTL()/time.Second),
	).Err()
}

func (s *proxyPoolSelectionStore) ListSelections(ctx context.Context, poolID int64) (map[int64]service.ProxyPoolSelection, error) {
	selections := make(map[int64]service.ProxyPoolSelection)
	if err := s.redisReady(); err != nil {
		return selections, err
	}
	if poolID <= 0 {
		return selections, nil
	}

	indexKey := proxyPoolSelectionIndexKey(poolID)
	members, err := s.rdb.SMembers(ctx, indexKey).Result()
	if err != nil {
		return selections, err
	}
	if len(members) == 0 {
		return selections, nil
	}

	type memberRead struct {
		member   string
		memberID int64
		cmd      *redis.MapStringStringCmd
	}
	reads := make([]memberRead, 0, len(members))
	staleMembers := make([]interface{}, 0)
	pipe := s.rdb.Pipeline()
	for _, member := range members {
		memberID, parseErr := strconv.ParseInt(member, 10, 64)
		if parseErr != nil || memberID <= 0 {
			staleMembers = append(staleMembers, member)
			continue
		}
		reads = append(reads, memberRead{
			member:   member,
			memberID: memberID,
			cmd:      pipe.HGetAll(ctx, proxyPoolSelectionMemberKey(poolID, memberID)),
		})
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return selections, err
	}

	for _, read := range reads {
		values, err := read.cmd.Result()
		if err != nil {
			return selections, err
		}
		if len(values) == 0 {
			staleMembers = append(staleMembers, read.member)
			continue
		}
		total, err := strconv.ParseInt(values["total_selections"], 10, 64)
		if err != nil {
			return selections, fmt.Errorf("parse proxy pool member %d total selections: %w", read.memberID, err)
		}
		selectedAtMicros, err := strconv.ParseInt(values["last_selected_at"], 10, 64)
		if err != nil {
			return selections, fmt.Errorf("parse proxy pool member %d last selected time: %w", read.memberID, err)
		}
		selections[read.memberID] = service.ProxyPoolSelection{
			PoolID:          poolID,
			MemberID:        read.memberID,
			TotalSelections: total,
			LastSelectedAt:  time.UnixMicro(selectedAtMicros).UTC(),
			LastTargetURL:   values["last_target_url"],
			LastTargetHost:  values["last_target_host"],
		}
	}
	if len(staleMembers) > 0 {
		_ = s.rdb.SRem(ctx, indexKey, staleMembers...).Err()
	}
	return selections, nil
}

func (s *proxyPoolSelectionStore) DeleteSelection(ctx context.Context, poolID, memberID int64) error {
	if err := s.redisReady(); err != nil {
		return err
	}
	if poolID <= 0 || memberID <= 0 {
		return nil
	}
	_, err := s.rdb.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.Del(ctx, proxyPoolSelectionMemberKey(poolID, memberID))
		pipe.SRem(ctx, proxyPoolSelectionIndexKey(poolID), memberID)
		return nil
	})
	return err
}

func (s *proxyPoolSelectionStore) redisReady() error {
	if s == nil || s.rdb == nil {
		return errProxyPoolSelectionRedisUnavailable
	}
	return nil
}

func (s *proxyPoolSelectionStore) selectionTTL() time.Duration {
	if s != nil && s.ttl > 0 {
		return s.ttl
	}
	return service.DefaultProxyPoolSelectionTTL
}

func (s *proxyPoolSelectionStore) selectionIndexTTL() time.Duration {
	if s != nil && s.indexTTL > 0 {
		return s.indexTTL
	}
	return proxyPoolSelectionIndexTTL
}

func proxyPoolSelectionIndexKey(poolID int64) string {
	return fmt.Sprintf("proxy_pool:member_selection:v1:{%d}:members", poolID)
}

func proxyPoolSelectionMemberKey(poolID, memberID int64) string {
	return fmt.Sprintf("proxy_pool:member_selection:v1:{%d}:%d", poolID, memberID)
}
