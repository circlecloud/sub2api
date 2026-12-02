package service

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// SessionLimitOwnershipCache is optional: legacy caches admit sessions but cannot
// safely compensate failed requests. Only a newly inserted session gets a token;
// any subsequent registration or refresh must atomically invalidate that token.
type SessionLimitOwnershipCache interface {
	RegisterSessionOwned(context.Context, int64, string, int, time.Duration) (bool, string, error)
	ReleaseSessionOwned(context.Context, int64, string, string) error
}

type sessionRegistrationKey struct {
	accountID int64
	sessionID string
}

type sessionRegistrationContextKey struct{}

// SessionRegistrations tracks only registrations made by this request, including
// selection failures before an account is returned to the handler.
type SessionRegistrations struct {
	mu     sync.Mutex
	tokens map[sessionRegistrationKey]string
}

func WithSessionRegistrations(ctx context.Context) (context.Context, *SessionRegistrations) {
	r := &SessionRegistrations{tokens: make(map[sessionRegistrationKey]string)}
	return context.WithValue(ctx, sessionRegistrationContextKey{}, r), r
}

func (r *SessionRegistrations) Keep(accountID int64, sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.tokens, sessionRegistrationKey{accountID, sessionID})
}

// Release uses a detached, bounded context because clients may already be gone.
func (r *SessionRegistrations) Release(s *GatewayService) {
	cache, ok := s.sessionLimitCache.(SessionLimitOwnershipCache)
	if !ok {
		return
	}
	// Drain under the lock, but never hold it across Redis calls. A later
	// registration belongs to the next cleanup, not this detached batch.
	r.mu.Lock()
	tokens := r.tokens
	r.tokens = make(map[sessionRegistrationKey]string)
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for key, token := range tokens {
		if err := cache.ReleaseSessionOwned(ctx, key.accountID, key.sessionID, token); err != nil {
			slog.Debug("session_limit.release_failed", "account_id", key.accountID, "error", err)
		}
	}
}

// SessionLimitCache 管理账号级别的活跃会话跟踪
// 用于 Anthropic OAuth/SetupToken 账号的会话数量限制
//
// Key 格式: session_limit:account:{accountID}
// 数据结构: Sorted Set (member=sessionUUID, score=timestamp)
//
// 会话在空闲超时后自动过期，无需手动清理
type SessionLimitCache interface {
	// RegisterSession 注册会话活动
	// - 如果会话已存在，刷新其时间戳并返回 true
	// - 如果会话不存在且活跃会话数 < maxSessions，添加新会话并返回 true
	// - 如果会话不存在且活跃会话数 >= maxSessions，返回 false（拒绝）
	//
	// 参数:
	//   accountID: 账号 ID
	//   sessionUUID: 从 metadata.user_id 中提取的会话 UUID
	//   maxSessions: 最大并发会话数限制
	//   idleTimeout: 会话空闲超时时间
	//
	// 返回:
	//   allowed: true 表示允许（在限制内或会话已存在），false 表示拒绝（超出限制且是新会话）
	//   error: 操作错误
	RegisterSession(ctx context.Context, accountID int64, sessionUUID string, maxSessions int, idleTimeout time.Duration) (allowed bool, err error)

	// RefreshSession 刷新现有会话的时间戳
	// 用于活跃会话保持活动状态
	RefreshSession(ctx context.Context, accountID int64, sessionUUID string, idleTimeout time.Duration) error

	// UnregisterSession 立即移除会话注册（不等待空闲超时）
	// 用于请求最终失败的场景：上游从未真正服务该会话，不应继续占用会话槽，
	// 否则 max_sessions 受限的账号会被失败请求的 session hash 卡满整个空闲窗口，
	// 导致后续新会话在超时窗口内全部被拒
	UnregisterSession(ctx context.Context, accountID int64, sessionUUID string) error

	// GetActiveSessionCount 获取当前活跃会话数
	// 返回未过期的会话数量
	GetActiveSessionCount(ctx context.Context, accountID int64) (int, error)

	// GetActiveSessionCountBatch 批量获取多个账号的活跃会话数
	// idleTimeouts: 每个账号的空闲超时时间配置，key 为 accountID；若为 nil 或某账号不在其中，则使用默认超时
	// 返回 map[accountID]count，查询失败的账号不在 map 中
	GetActiveSessionCountBatch(ctx context.Context, accountIDs []int64, idleTimeouts map[int64]time.Duration) (map[int64]int, error)

	// IsSessionActive 检查特定会话是否活跃（未过期）
	IsSessionActive(ctx context.Context, accountID int64, sessionUUID string) (bool, error)

	// ========== 5h窗口费用缓存 ==========
	// Key 格式: window_cost:account:{accountID}
	// 用于缓存账号在当前5h窗口内的标准费用，减少数据库聚合查询压力

	// GetWindowCost 获取缓存的窗口费用
	// 返回 (cost, true, nil) 如果缓存命中
	// 返回 (0, false, nil) 如果缓存未命中
	// 返回 (0, false, err) 如果发生错误
	GetWindowCost(ctx context.Context, accountID int64) (cost float64, hit bool, err error)

	// SetWindowCost 设置窗口费用缓存
	SetWindowCost(ctx context.Context, accountID int64, cost float64) error

	// GetWindowCostBatch 批量获取窗口费用缓存
	// 返回 map[accountID]cost，缓存未命中的账号不在 map 中
	GetWindowCostBatch(ctx context.Context, accountIDs []int64) (map[int64]float64, error)
}
