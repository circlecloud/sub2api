package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

var _ service.OpenAISessionCache = (*gatewayCache)(nil)

func openAISessionKeys(groupID int64, hash string, accountID int64) (string, string, string) {
	member := fmt.Sprintf("%d:%s", groupID, hash)
	return "openai_session_v2:binding:" + member, fmt.Sprintf("openai_session_v2:account:%d", accountID), member
}

// TIME and all mapping/index mutations execute on the same Redis instance.
// expected=0 allows creation but never overwrites a competing account binding.
var admitOpenAISessionScript = redis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1])*1000 + math.floor(tonumber(t[2])/1000)
local current = redis.call('GET', KEYS[1])
local target = ARGV[1]
local expected = ARGV[2]
local member = ARGV[3]
local capacity = tonumber(ARGV[4])
local ttl = tonumber(ARGV[5])*1000
local renewal = tonumber(ARGV[6])*1000
local function expireIndex(key)
 local last = redis.call('ZREVRANGE', key, 0, 0, 'WITHSCORES')
 if #last == 0 then redis.call('DEL', key)
 else redis.call('PEXPIREAT', key, math.ceil(tonumber(last[2]))) end
end
redis.call('ZREMRANGEBYSCORE', KEYS[2], '-inf', now)
if current and current ~= target and current ~= expected then return 2 end
local deadline
if current == target then
 local remaining = redis.call('PTTL', KEYS[1])
 if remaining < 0 then return redis.error_reply('invalid session expiration') end
 deadline = now + remaining
 if renewal > 0 then deadline = math.max(deadline, now + renewal) end
else
 if redis.call('ZCARD', KEYS[2]) >= capacity then
  expireIndex(KEYS[2])
  return 1
 end
 deadline = now + ttl
 if current and current == expected then
  redis.call('ZREM', KEYS[3], member)
  expireIndex(KEYS[3])
 end
end
redis.call('SET', KEYS[1], target, 'PXAT', math.ceil(deadline))
redis.call('ZADD', KEYS[2], deadline, member)
expireIndex(KEYS[2])
return 0
`)

func (c *gatewayCache) GetOpenAISession(ctx context.Context, groupID int64, hash string) (int64, error) {
	key, _, _ := openAISessionKeys(groupID, hash, 0)
	id, err := c.rdb.Get(ctx, key).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	return id, err
}

var countOpenAISessionsScript = redis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1])*1000 + math.floor(tonumber(t[2])/1000)
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
local count = redis.call('ZCARD', KEYS[1])
if count == 0 then redis.call('DEL', KEYS[1]) end
return count
`)

func (c *gatewayCache) CountOpenAISessions(ctx context.Context, accountID int64) (int64, error) {
	_, key, _ := openAISessionKeys(0, "", accountID)
	return countOpenAISessionsScript.Run(ctx, c.rdb, []string{key}).Int64()
}

func (c *gatewayCache) AdmitOpenAISession(ctx context.Context, groupID int64, hash string, accountID, expectedAccountID, capacity int64, ttlSeconds, renewalSeconds int) (service.OpenAISessionAdmission, error) {
	if hash == "" || accountID <= 0 || expectedAccountID < 0 || capacity < 1 || capacity > 1<<53-1 || ttlSeconds < 1 || ttlSeconds > 604800 || renewalSeconds < 0 || renewalSeconds > 604800 {
		return service.OpenAISessionBindingConflict, errors.New("invalid OpenAI session admission")
	}
	binding, index, member := openAISessionKeys(groupID, hash, accountID)
	_, oldIndex, _ := openAISessionKeys(groupID, hash, expectedAccountID)
	result, err := admitOpenAISessionScript.Run(ctx, c.rdb, []string{binding, index, oldIndex}, accountID, expectedAccountID, member, capacity, ttlSeconds, renewalSeconds).Int()
	return service.OpenAISessionAdmission(result), err
}

var deleteOpenAISessionScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
redis.call('DEL', KEYS[1])
redis.call('ZREM', KEYS[2], ARGV[2])
local last = redis.call('ZREVRANGE', KEYS[2], 0, 0, 'WITHSCORES')
if #last == 0 then redis.call('DEL', KEYS[2])
else redis.call('PEXPIREAT', KEYS[2], math.ceil(tonumber(last[2]))) end
return 1
`)

func (c *gatewayCache) DeleteOpenAISession(ctx context.Context, groupID int64, hash string, expectedAccountID int64) (bool, error) {
	key, index, member := openAISessionKeys(groupID, hash, expectedAccountID)
	result, err := deleteOpenAISessionScript.Run(ctx, c.rdb, []string{key, index}, expectedAccountID, member).Int()
	return result == 1, err
}
