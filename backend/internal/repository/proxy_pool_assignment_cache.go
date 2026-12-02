package repository

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

var errProxyPoolAssignmentRedisUnavailable = errors.New("proxy pool assignment Redis client is unavailable")

const (
	proxyPoolAccountMembersPrefix = "proxy_pool:account_members:"
	proxyPoolMemberOwnerPrefix    = "proxy_pool:member_owner:"
	proxyPoolAccountPoolsPrefix   = "proxy_pool:account_pools:"
	proxyPoolPoolAccountsPrefix   = "proxy_pool:pool_accounts:"
	proxyPoolRuntimeActivePrefix  = "proxy_pool:runtime:active:"
	proxyPoolRuntimeRequestPrefix = "proxy_pool:runtime:request:"
	proxyPoolRuntimeSessionPrefix = "proxy_pool:runtime:session:"
	proxyPoolRuntimeCursorPrefix  = "proxy_pool:runtime:cursor:"
	proxyPoolRuntimeTriedPrefix   = "proxy_pool:runtime:tried:"
	proxyPoolRuntimeExpiryPrefix  = "proxy_pool:runtime:expiry:"
	proxyPoolRuntimePendingPrefix = "proxy_pool:runtime:pending_session:"
	proxyPoolMemberGeoPrefix      = "proxy_pool:member_geo:"
)

var (
	claimProxyPoolMemberOwnerScript = redis.NewScript(`
local owner = redis.call("GET", KEYS[1])
if owner and owner ~= ARGV[1] then
  return {0, 0}
end
if not owner then
  redis.call("PSETEX", KEYS[1], ARGV[2], ARGV[1])
  return {1, 1}
end
redis.call("PEXPIRE", KEYS[1], ARGV[2])
return {1, 0}
`)
	deleteProxyPoolMemberOwnerScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  redis.call("DEL", KEYS[1])
end
return 1
`)
	setProxyPoolAccountMembersScript = redis.NewScript(`
redis.call("PSETEX", KEYS[1], ARGV[2], ARGV[1])
redis.call("SADD", KEYS[2], ARGV[3])
redis.call("PEXPIRE", KEYS[2], ARGV[2])
redis.call("SADD", KEYS[3], ARGV[4])
redis.call("PEXPIRE", KEYS[3], ARGV[2])
return 1
`)
	deleteProxyPoolAccountMembersScript = redis.NewScript(`
redis.call("DEL", KEYS[1])
redis.call("SREM", KEYS[2], ARGV[1])
redis.call("SREM", KEYS[3], ARGV[2])
return 1
`)
	acquireProxyPoolMemberScript = redis.NewScript(`
local request_key = KEYS[1]
local session_key = KEYS[2]
local cursor_key = KEYS[3]
local expiry_key = KEYS[4]
local tried_key = KEYS[5]
local now = tonumber(ARGV[1])
local ttl = tonumber(ARGV[2])
local max_per_ip = tonumber(ARGV[3])
local request_token = ARGV[4]
local candidate_lease_token = ARGV[5]
local requested_session = ARGV[6]
local candidate_count = tonumber(ARGV[7])
local tried_count = tonumber(ARGV[8])
local active_prefix = ARGV[9]
for i = 1, tried_count do
  redis.call("SADD", tried_key, ARGV[9 + candidate_count + i])
end
if tried_count > 0 then
  redis.call("PEXPIRE", tried_key, ttl)
end
local existing_member = redis.call("HGET", request_key, "member_id")
local existing_lease = redis.call("HGET", request_key, "lease_token")
if existing_member and existing_lease then
  local existing_index = 0
  for i = 1, candidate_count do
    if ARGV[9 + i] == existing_member then
      existing_index = i
      break
    end
  end
  local composite = existing_lease .. ":" .. existing_member .. ":" .. request_token
  if existing_index > 0 then
    local expires = now + ttl
    local active_key = KEYS[5 + existing_index]
    local old_session_key = redis.call("HGET", request_key, "session_redis_key") or ""
    if old_session_key ~= "" and old_session_key ~= session_key and redis.call("GET", old_session_key) == existing_member then
      redis.call("DEL", old_session_key)
    end
    redis.call("ZADD", active_key, expires, composite)
    redis.call("PEXPIRE", active_key, ttl)
    redis.call("HSET", request_key, "session_key", requested_session, "session_redis_key", requested_session ~= "" and session_key or "", "expires_at", expires)
    redis.call("PEXPIRE", request_key, ttl)
    redis.call("ZADD", expiry_key, expires, composite)
    redis.call("PEXPIRE", expiry_key, ttl)
    redis.call("PEXPIRE", tried_key, ttl)
    if requested_session ~= "" then
      redis.call("SET", session_key, existing_member, "PX", ttl)
    end
    return {tonumber(existing_member), existing_lease, 0}
  end
  redis.call("ZREM", active_prefix .. existing_member, composite)
  redis.call("ZREM", expiry_key, composite)
  redis.call("SADD", tried_key, existing_member)
  redis.call("PEXPIRE", tried_key, ttl)
  local old_session_key = redis.call("HGET", request_key, "session_redis_key") or ""
  if old_session_key ~= "" and redis.call("GET", old_session_key) == existing_member then
    redis.call("DEL", old_session_key)
  end
  redis.call("DEL", request_key)
end
local preferred = ""
if requested_session ~= "" then
  preferred = redis.call("GET", session_key) or ""
end
local min = 2147483647
local candidates = {}
for i = 1, candidate_count do
  local member_id = ARGV[9 + i]
  local active_key = KEYS[5 + i]
  redis.call("ZREMRANGEBYSCORE", active_key, 0, now)
  if redis.call("SISMEMBER", tried_key, member_id) == 0 then
    local count = redis.call("ZCARD", active_key)
    if max_per_ip <= 0 or count < max_per_ip then
      if count < min then
        min = count
        candidates = {i}
      elseif count == min then
        table.insert(candidates, i)
      end
    end
  end
end
if #candidates == 0 then
  return {0, "", 0}
end
local selected_index = candidates[1]
if preferred ~= "" then
  for _, idx in ipairs(candidates) do
    if ARGV[9 + idx] == preferred then
      selected_index = idx
      break
    end
  end
else
  local cursor = redis.call("INCR", cursor_key)
  redis.call("PEXPIRE", cursor_key, ttl)
  selected_index = candidates[((cursor - 1) % #candidates) + 1]
end
local selected_member = ARGV[9 + selected_index]
local selected_active_key = KEYS[5 + selected_index]
local expires = now + ttl
local composite = candidate_lease_token .. ":" .. selected_member .. ":" .. request_token
redis.call("ZADD", selected_active_key, expires, composite)
redis.call("PEXPIRE", selected_active_key, ttl)
redis.call("HSET", request_key, "member_id", selected_member, "session_key", requested_session, "session_redis_key", requested_session ~= "" and session_key or "", "lease_token", candidate_lease_token, "expires_at", expires)
redis.call("PEXPIRE", request_key, ttl)
redis.call("ZADD", expiry_key, expires, composite)
redis.call("PEXPIRE", expiry_key, ttl)
redis.call("SADD", tried_key, selected_member)
redis.call("PEXPIRE", tried_key, ttl)
if requested_session ~= "" then
  redis.call("SET", session_key, selected_member, "PX", ttl)
end
return {tonumber(selected_member), candidate_lease_token, 1}
`)
	failProxyPoolMemberScript = redis.NewScript(`
local request_token = ARGV[1]
local expected_lease = ARGV[2]
local expected_member = ARGV[3]
local ttl = tonumber(ARGV[4])
local active_prefix = ARGV[5]
local member = redis.call("HGET", KEYS[1], "member_id")
local lease = redis.call("HGET", KEYS[1], "lease_token")
if not member or not lease or member ~= expected_member or lease ~= expected_lease then
  return 0
end
local composite = expected_lease .. ":" .. expected_member .. ":" .. request_token
redis.call("ZREM", active_prefix .. expected_member, composite)
redis.call("ZREM", KEYS[2], composite)
redis.call("SADD", KEYS[3], member)
redis.call("PEXPIRE", KEYS[3], ttl)
redis.call("DEL", KEYS[1])
if KEYS[4] ~= "" and redis.call("GET", KEYS[4]) == member then
  redis.call("DEL", KEYS[4])
end
return 1
`)
	releaseProxyPoolRequestScript = redis.NewScript(`
local request_token = ARGV[1]
local expected_lease = ARGV[2]
local expected_member = ARGV[3]
local active_prefix = ARGV[4]
local composite = expected_lease .. ":" .. expected_member .. ":" .. request_token
redis.call("ZREM", active_prefix .. expected_member, composite)
redis.call("ZREM", KEYS[2], composite)
local member = redis.call("HGET", KEYS[1], "member_id")
local lease = redis.call("HGET", KEYS[1], "lease_token")
if not member or not lease or lease ~= expected_lease or member ~= expected_member then
  return 0
end
local session_key = redis.call("HGET", KEYS[1], "session_redis_key") or ""
redis.call("DEL", KEYS[1])
if session_key ~= "" and redis.call("GET", session_key) == member then
  redis.call("DEL", session_key)
end
redis.call("DEL", KEYS[3])
return 1
`)
	heartbeatProxyPoolRequestScript = redis.NewScript(`
local request_token = ARGV[1]
local expected_lease = ARGV[2]
local now = tonumber(ARGV[3])
local ttl = tonumber(ARGV[4])
local active_prefix = ARGV[5]
local member = redis.call("HGET", KEYS[1], "member_id")
local lease = redis.call("HGET", KEYS[1], "lease_token")
if not member or not lease or lease ~= expected_lease then
  return 0
end
local expires = now + ttl
local composite = lease .. ":" .. member .. ":" .. request_token
local active_key = active_prefix .. member
redis.call("HSET", KEYS[1], "expires_at", expires)
redis.call("PEXPIRE", KEYS[1], ttl)
redis.call("ZADD", active_key, expires, composite)
redis.call("PEXPIRE", active_key, ttl)
redis.call("ZADD", KEYS[2], expires, composite)
redis.call("PEXPIRE", KEYS[2], ttl)
redis.call("PEXPIRE", KEYS[3], ttl)
local session_key = redis.call("HGET", KEYS[1], "session_redis_key") or ""
if session_key ~= "" and redis.call("GET", session_key) == member then
  redis.call("PEXPIRE", session_key, ttl)
end
return 1
`)
)

type proxyPoolAssignmentCache struct{ rdb *redis.Client }

func NewProxyPoolAssignmentCache(rdb *redis.Client) service.ProxyPoolAssignmentCache {
	return &proxyPoolAssignmentCache{rdb: rdb}
}

func (c *proxyPoolAssignmentCache) redisReady() error {
	if c == nil || c.rdb == nil {
		return errProxyPoolAssignmentRedisUnavailable
	}
	return nil
}

func (c *proxyPoolAssignmentCache) SetMemberGeo(ctx context.Context, poolID, memberID int64, geo service.ProxyPoolMemberGeo, ttl time.Duration) error {
	if err := c.redisReady(); err != nil {
		return err
	}
	if poolID <= 0 || memberID <= 0 {
		return nil
	}
	if ttl <= 0 {
		ttl = service.DefaultProxyPoolMemberGeoTTL
	}
	geo.MemberID = memberID
	payload, err := json.Marshal(geo)
	if err != nil {
		return err
	}
	key := proxyPoolMemberGeoKey(poolID)
	pipe := c.rdb.TxPipeline()
	pipe.HSet(ctx, key, strconv.FormatInt(memberID, 10), payload)
	pipe.Expire(ctx, key, ttl)
	_, err = pipe.Exec(ctx)
	return err
}

func (c *proxyPoolAssignmentCache) GetMemberGeos(ctx context.Context, poolID int64, memberIDs []int64) (map[int64]service.ProxyPoolMemberGeo, error) {
	out := make(map[int64]service.ProxyPoolMemberGeo)
	if err := c.redisReady(); err != nil {
		return out, err
	}
	if poolID <= 0 || len(memberIDs) == 0 {
		return out, nil
	}
	fields := make([]string, 0, len(memberIDs))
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
		fields = append(fields, strconv.FormatInt(memberID, 10))
	}
	if len(fields) == 0 {
		return out, nil
	}
	values, err := c.rdb.HMGet(ctx, proxyPoolMemberGeoKey(poolID), fields...).Result()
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
		var geo service.ProxyPoolMemberGeo
		if json.Unmarshal(payload, &geo) != nil {
			continue
		}
		geo.MemberID = requested[i]
		out[requested[i]] = geo
	}
	return out, nil
}

func (c *proxyPoolAssignmentCache) GetAccountMembers(ctx context.Context, poolID, accountID int64) ([]int64, error) {
	if err := c.redisReady(); err != nil {
		return nil, err
	}
	payload, err := c.rdb.Get(ctx, proxyPoolAccountMembersKey(poolID, accountID)).Bytes()
	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var memberIDs []int64
	if err := json.Unmarshal(payload, &memberIDs); err != nil {
		return nil, err
	}
	return memberIDs, nil
}
func (c *proxyPoolAssignmentCache) ClaimMemberOwner(ctx context.Context, poolID, memberID, accountID int64, ttl time.Duration) (bool, bool, error) {
	if err := c.redisReady(); err != nil {
		return false, false, err
	}
	if ttl <= 0 {
		ttl = service.DefaultProxyPoolAccountAssignmentTTL
	}
	value, err := claimProxyPoolMemberOwnerScript.Run(ctx, c.rdb, []string{
		proxyPoolMemberOwnerKey(poolID, memberID),
	}, strconv.FormatInt(accountID, 10), ttl.Milliseconds()).Result()
	if err != nil {
		return false, false, err
	}
	parts, ok := value.([]interface{})
	if !ok || len(parts) != 2 {
		return false, false, fmt.Errorf("invalid proxy pool owner claim result: %T", value)
	}
	claimed, err := redisScriptInt64(parts[0])
	if err != nil {
		return false, false, err
	}
	created, err := redisScriptInt64(parts[1])
	if err != nil {
		return false, false, err
	}
	return claimed == 1, created == 1, nil
}

func (c *proxyPoolAssignmentCache) DeleteMemberOwner(ctx context.Context, poolID, memberID, accountID int64) error {
	if err := c.redisReady(); err != nil {
		return err
	}
	return deleteProxyPoolMemberOwnerScript.Run(ctx, c.rdb, []string{
		proxyPoolMemberOwnerKey(poolID, memberID),
	}, strconv.FormatInt(accountID, 10)).Err()
}

func (c *proxyPoolAssignmentCache) SetAccountMembers(ctx context.Context, poolID, accountID int64, memberIDs []int64, ttl time.Duration) error {
	if err := c.redisReady(); err != nil {
		return err
	}
	if ttl <= 0 {
		ttl = service.DefaultProxyPoolAccountAssignmentTTL
	}
	payload, err := json.Marshal(memberIDs)
	if err != nil {
		return err
	}
	return setProxyPoolAccountMembersScript.Run(ctx, c.rdb, []string{
		proxyPoolAccountMembersKey(poolID, accountID),
		proxyPoolAccountPoolsKey(accountID),
		proxyPoolPoolAccountsKey(poolID),
	}, payload, ttl.Milliseconds(), poolID, accountID).Err()
}

func (c *proxyPoolAssignmentCache) DeleteAccountMembers(ctx context.Context, poolID, accountID int64) error {
	if err := c.redisReady(); err != nil {
		return err
	}
	return deleteProxyPoolAccountMembersScript.Run(ctx, c.rdb, []string{
		proxyPoolAccountMembersKey(poolID, accountID),
		proxyPoolAccountPoolsKey(accountID),
		proxyPoolPoolAccountsKey(poolID),
	}, poolID, accountID).Err()
}

func (c *proxyPoolAssignmentCache) ListAccountPools(ctx context.Context, accountID int64) ([]int64, error) {
	if err := c.redisReady(); err != nil {
		return nil, err
	}
	return redisInt64Set(ctx, c.rdb, proxyPoolAccountPoolsKey(accountID))
}
func (c *proxyPoolAssignmentCache) ListPoolAccounts(ctx context.Context, poolID int64) ([]int64, error) {
	if err := c.redisReady(); err != nil {
		return nil, err
	}
	return redisInt64Set(ctx, c.rdb, proxyPoolPoolAccountsKey(poolID))
}

func (c *proxyPoolAssignmentCache) AcquireMember(ctx context.Context, poolID, accountID int64, requestID, leaseToken, sessionKey string, memberIDs, tried []int64, maxConcurrency int, ttl time.Duration) (service.ProxyPoolAcquireResult, error) {
	if err := c.redisReady(); err != nil {
		return service.ProxyPoolAcquireResult{}, err
	}
	if ttl <= 0 {
		ttl = service.DefaultProxyPoolRuntimeTTL
	}
	requestID = strings.TrimSpace(requestID)
	leaseToken = strings.TrimSpace(leaseToken)
	if requestID == "" || leaseToken == "" {
		return service.ProxyPoolAcquireResult{}, nil
	}
	requestToken := sanitizeRuntimePart(requestID)
	keys := []string{
		proxyPoolRuntimeRequestKey(poolID, accountID, requestID),
		proxyPoolRuntimeSessionKey(poolID, accountID, sessionKey),
		proxyPoolRuntimeCursorKey(poolID, accountID),
		proxyPoolRuntimeExpiryKey(poolID, accountID),
		proxyPoolRuntimeTriedKey(poolID, accountID, requestID),
	}
	args := []interface{}{time.Now().UnixMilli(), ttl.Milliseconds(), maxConcurrency, requestToken, leaseToken, strings.TrimSpace(sessionKey), len(memberIDs), len(tried), proxyPoolRuntimeActivePrefix + fmt.Sprintf("%d:%d:", poolID, accountID)}
	for _, memberID := range memberIDs {
		keys = append(keys, proxyPoolRuntimeActiveKey(poolID, accountID, memberID))
		args = append(args, memberID)
	}
	for _, memberID := range tried {
		args = append(args, memberID)
	}
	value, err := acquireProxyPoolMemberScript.Run(ctx, c.rdb, keys, args...).Result()
	if err != nil {
		return service.ProxyPoolAcquireResult{}, err
	}
	parts, ok := value.([]interface{})
	if !ok || len(parts) != 3 {
		return service.ProxyPoolAcquireResult{}, fmt.Errorf("invalid proxy pool acquire result: %T", value)
	}
	memberID, err := redisScriptInt64(parts[0])
	if err != nil {
		return service.ProxyPoolAcquireResult{}, err
	}
	resultToken, err := redisScriptString(parts[1])
	if err != nil {
		return service.ProxyPoolAcquireResult{}, err
	}
	created, err := redisScriptInt64(parts[2])
	if err != nil {
		return service.ProxyPoolAcquireResult{}, err
	}
	return service.ProxyPoolAcquireResult{MemberID: memberID, LeaseToken: resultToken, Created: created == 1}, nil
}

// ReleaseRequest completes the normal long-request lease lifecycle without compensating failures.
func (c *proxyPoolAssignmentCache) ReleaseRequest(ctx context.Context, poolID, accountID int64, requestID, leaseToken string, memberID int64) error {
	if err := c.redisReady(); err != nil {
		return err
	}
	if poolID == 0 || accountID == 0 || strings.TrimSpace(requestID) == "" || strings.TrimSpace(leaseToken) == "" || memberID == 0 {
		return nil
	}
	return releaseProxyPoolRequestScript.Run(ctx, c.rdb, []string{
		proxyPoolRuntimeRequestKey(poolID, accountID, requestID),
		proxyPoolRuntimeExpiryKey(poolID, accountID),
		proxyPoolRuntimeTriedKey(poolID, accountID, requestID),
	}, sanitizeRuntimePart(requestID), leaseToken, memberID, proxyPoolRuntimeActivePrefix+fmt.Sprintf("%d:%d:", poolID, accountID)).Err()
}

func (c *proxyPoolAssignmentCache) FailMember(ctx context.Context, poolID, accountID int64, requestID, leaseToken string, memberID int64, sessionKey string, ttl time.Duration) (bool, error) {
	if err := c.redisReady(); err != nil {
		return false, err
	}
	if poolID == 0 || accountID == 0 || strings.TrimSpace(requestID) == "" || strings.TrimSpace(leaseToken) == "" || memberID == 0 {
		return false, nil
	}
	if ttl <= 0 {
		ttl = service.DefaultProxyPoolRuntimeTTL
	}
	redisSessionKey := ""
	if strings.TrimSpace(sessionKey) != "" {
		redisSessionKey = proxyPoolRuntimeSessionKey(poolID, accountID, sessionKey)
	}
	keys := []string{
		proxyPoolRuntimeRequestKey(poolID, accountID, requestID),
		proxyPoolRuntimeExpiryKey(poolID, accountID),
		proxyPoolRuntimeTriedKey(poolID, accountID, requestID),
		redisSessionKey,
	}
	result, err := failProxyPoolMemberScript.Run(ctx, c.rdb, keys, sanitizeRuntimePart(requestID), leaseToken, memberID, ttl.Milliseconds(), proxyPoolRuntimeActivePrefix+fmt.Sprintf("%d:%d:", poolID, accountID)).Int64()
	return result == 1, err
}

// HeartbeatMember keeps a long-running request lease active.
func (c *proxyPoolAssignmentCache) HeartbeatMember(ctx context.Context, poolID, accountID int64, requestID, leaseToken string, ttl time.Duration) error {
	if err := c.redisReady(); err != nil {
		return err
	}
	if poolID == 0 || accountID == 0 || strings.TrimSpace(requestID) == "" || strings.TrimSpace(leaseToken) == "" {
		return nil
	}
	if ttl <= 0 {
		ttl = service.DefaultProxyPoolRuntimeTTL
	}
	return heartbeatProxyPoolRequestScript.Run(ctx, c.rdb, []string{
		proxyPoolRuntimeRequestKey(poolID, accountID, requestID),
		proxyPoolRuntimeExpiryKey(poolID, accountID),
		proxyPoolRuntimeTriedKey(poolID, accountID, requestID),
	}, sanitizeRuntimePart(requestID), leaseToken, time.Now().UnixMilli(), ttl.Milliseconds(), proxyPoolRuntimeActivePrefix+fmt.Sprintf("%d:%d:", poolID, accountID)).Err()
}

func (c *proxyPoolAssignmentCache) GetTriedMembers(ctx context.Context, poolID, accountID int64, requestID string) ([]int64, error) {
	if err := c.redisReady(); err != nil {
		return nil, err
	}
	if poolID == 0 || accountID == 0 || strings.TrimSpace(requestID) == "" {
		return nil, nil
	}
	values, err := c.rdb.SMembers(ctx, proxyPoolRuntimeTriedKey(poolID, accountID, requestID)).Result()
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(values))
	for _, value := range values {
		parsed, parseErr := strconv.ParseInt(value, 10, 64)
		if parseErr != nil || parsed <= 0 {
			return nil, fmt.Errorf("invalid tried proxy pool member ID %q", value)
		}
		out = append(out, parsed)
	}
	return out, nil
}

func (c *proxyPoolAssignmentCache) GetRequest(ctx context.Context, poolID, accountID int64, requestID string) (*service.ProxyPoolRequestState, error) {
	if err := c.redisReady(); err != nil {
		return nil, err
	}
	values, err := c.rdb.HGetAll(ctx, proxyPoolRuntimeRequestKey(poolID, accountID, requestID)).Result()
	if err != nil {
		return nil, err
	}
	if len(values) == 0 {
		return nil, nil
	}
	memberID, err := strconv.ParseInt(values["member_id"], 10, 64)
	if err != nil {
		return nil, err
	}
	return &service.ProxyPoolRequestState{PoolID: poolID, AccountID: accountID, MemberID: memberID, SessionKey: values["session_key"], LeaseToken: values["lease_token"]}, nil
}
func (c *proxyPoolAssignmentCache) SetPendingSession(ctx context.Context, requestID, sessionKey string, ttl time.Duration) error {
	if err := c.redisReady(); err != nil {
		return err
	}
	if requestID == "" || sessionKey == "" {
		return nil
	}
	if ttl <= 0 {
		ttl = service.DefaultProxyPoolRuntimeTTL
	}
	return c.rdb.Set(ctx, proxyPoolRuntimePendingKey(requestID), sessionKey, ttl).Err()
}
func (c *proxyPoolAssignmentCache) GetPendingSession(ctx context.Context, requestID string) (string, error) {
	if err := c.redisReady(); err != nil {
		return "", err
	}
	if requestID == "" {
		return "", nil
	}
	value, err := c.rdb.Get(ctx, proxyPoolRuntimePendingKey(requestID)).Result()
	if err == redis.Nil {
		return "", nil
	}
	return value, err
}
func (c *proxyPoolAssignmentCache) GetActiveMemberCounts(ctx context.Context, poolID, accountID int64, memberIDs []int64) (map[int64]int, error) {
	if err := c.redisReady(); err != nil {
		return nil, err
	}
	out := make(map[int64]int, len(memberIDs))
	for _, memberID := range memberIDs {
		key := proxyPoolRuntimeActiveKey(poolID, accountID, memberID)
		if err := c.rdb.ZRemRangeByScore(ctx, key, "-inf", strconv.FormatInt(time.Now().UnixMilli(), 10)).Err(); err != nil {
			return nil, err
		}
		count, err := c.rdb.ZCard(ctx, key).Result()
		if err != nil {
			return nil, err
		}
		out[memberID] = int(count)
	}
	return out, nil
}
func (c *proxyPoolAssignmentCache) ClearRuntime(ctx context.Context, poolID, accountID int64) error {
	if err := c.redisReady(); err != nil {
		return err
	}
	// Remove this account's leases from the concurrency sets.
	leases, err := c.rdb.ZRange(ctx, proxyPoolRuntimeExpiryKey(poolID, accountID), 0, -1).Result()
	if err != nil {
		return err
	}
	for _, lease := range leases {
		parts := strings.SplitN(lease, ":", 3)
		if len(parts) != 3 {
			continue
		}
		if err := c.rdb.ZRem(ctx, proxyPoolRuntimeActiveKey(poolID, accountID, mustInt64(parts[1])), lease).Err(); err != nil {
			return err
		}
	}
	for _, pattern := range proxyPoolRuntimeAccountPatterns(poolID, accountID) {
		if strings.HasPrefix(pattern, proxyPoolRuntimeActivePrefix) {
			continue
		}
		var cursor uint64
		for {
			keys, next, err := c.rdb.Scan(ctx, cursor, pattern, 256).Result()
			if err != nil {
				return err
			}
			if len(keys) > 0 {
				if err := c.rdb.Del(ctx, keys...).Err(); err != nil {
					return err
				}
			}
			cursor = next
			if cursor == 0 {
				break
			}
		}
	}
	return nil
}
func redisScriptString(value interface{}) (string, error) {
	switch typed := value.(type) {
	case string:
		return typed, nil
	case []byte:
		return string(typed), nil
	default:
		return "", fmt.Errorf("invalid Redis string result %T", value)
	}
}

func redisScriptInt64(value interface{}) (int64, error) {
	switch typed := value.(type) {
	case int64:
		return typed, nil
	case string:
		return strconv.ParseInt(typed, 10, 64)
	case []byte:
		return strconv.ParseInt(string(typed), 10, 64)
	default:
		return 0, fmt.Errorf("invalid Redis integer result %T", value)
	}
}

func mustInt64(value string) int64 { n, _ := strconv.ParseInt(value, 10, 64); return n }
func redisInt64Set(ctx context.Context, rdb *redis.Client, key string) ([]int64, error) {
	values, err := rdb.SMembers(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(values))
	for _, value := range values {
		if parsed, parseErr := strconv.ParseInt(value, 10, 64); parseErr == nil && parsed > 0 {
			out = append(out, parsed)
		}
	}
	return out, nil
}

func proxyPoolMemberGeoKey(poolID int64) string {
	return fmt.Sprintf("%s%d", proxyPoolMemberGeoPrefix, poolID)
}
func proxyPoolAccountMembersKey(poolID, accountID int64) string {
	return fmt.Sprintf("%s%d:%d", proxyPoolAccountMembersPrefix, poolID, accountID)
}
func proxyPoolMemberOwnerKey(poolID, memberID int64) string {
	return fmt.Sprintf("%s%d:%d", proxyPoolMemberOwnerPrefix, poolID, memberID)
}
func proxyPoolAccountPoolsKey(accountID int64) string {
	return fmt.Sprintf("%s%d", proxyPoolAccountPoolsPrefix, accountID)
}
func proxyPoolPoolAccountsKey(poolID int64) string {
	return fmt.Sprintf("%s%d", proxyPoolPoolAccountsPrefix, poolID)
}
func proxyPoolRuntimeActiveKey(poolID, accountID, memberID int64) string {
	return fmt.Sprintf("%s%d:%d:%d", proxyPoolRuntimeActivePrefix, poolID, accountID, memberID)
}
func proxyPoolRuntimeRequestKey(poolID, accountID int64, requestID string) string {
	return fmt.Sprintf("%s%d:%d:%s", proxyPoolRuntimeRequestPrefix, poolID, accountID, sanitizeRuntimePart(requestID))
}
func proxyPoolRuntimeSessionKey(poolID, accountID int64, sessionKey string) string {
	return fmt.Sprintf("%s%d:%d:%s", proxyPoolRuntimeSessionPrefix, poolID, accountID, sanitizeRuntimePart(sessionKey))
}
func proxyPoolRuntimeCursorKey(poolID, accountID int64) string {
	return fmt.Sprintf("%s%d:%d", proxyPoolRuntimeCursorPrefix, poolID, accountID)
}
func proxyPoolRuntimeTriedKey(poolID, accountID int64, requestID string) string {
	return fmt.Sprintf("%s%d:%d:%s", proxyPoolRuntimeTriedPrefix, poolID, accountID, sanitizeRuntimePart(requestID))
}
func proxyPoolRuntimeExpiryKey(poolID, accountID int64) string {
	return fmt.Sprintf("%s%d:%d", proxyPoolRuntimeExpiryPrefix, poolID, accountID)
}
func proxyPoolRuntimeAccountPatterns(poolID, accountID int64) []string {
	prefix := fmt.Sprintf("%d:%d", poolID, accountID)
	return []string{
		proxyPoolRuntimeActivePrefix + prefix + ":*",
		proxyPoolRuntimeRequestPrefix + prefix + ":*",
		proxyPoolRuntimeSessionPrefix + prefix + ":*",
		proxyPoolRuntimeTriedPrefix + prefix + ":*",
		proxyPoolRuntimeCursorPrefix + prefix,
		proxyPoolRuntimeExpiryPrefix + prefix,
	}
}
func proxyPoolRuntimePendingKey(requestID string) string {
	return proxyPoolRuntimePendingPrefix + sanitizeRuntimePart(requestID)
}
func proxyPoolRuntimeLeaseValue(leaseToken string, memberID int64, requestToken string) string {
	return fmt.Sprintf("%s:%d:%s", leaseToken, memberID, requestToken)
}
func sanitizeRuntimePart(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "_"
	}
	sum := sha256.Sum256([]byte(value))
	return fmt.Sprintf("%x", sum[:])
}
