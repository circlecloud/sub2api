package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"go.uber.org/zap"
)

// TempUnscheduler 用于 HandleFailoverError 中同账号重试耗尽后的临时封禁。
// GatewayService 隐式实现此接口。
type TempUnscheduler interface {
	TempUnscheduleRetryableError(ctx context.Context, account *service.Account, failoverErr *service.UpstreamFailoverError)
}

type ProxyPoolUpstreamStatusReporter interface {
	ReportProxyPoolUpstreamStatus(ctx context.Context, account *service.Account, statusCode int)
}

type openAIImageCooldownPending interface {
	HasPendingOpenAIImageCooldown() bool
	FinalizePendingOpenAIImageCooldown(context.Context)
	DiscardPendingOpenAIImageCooldown()
}

type pendingOpenAIImageCooldownState struct {
	accountID   int64
	pending     openAIImageCooldownPending
	failoverErr *service.UpstreamFailoverError
}

// observe records the result of a real upstream attempt. A subsequent attempt
// on the same account proves the previous member was not the terminal outcome,
// so the old effect is discarded. Crossing accounts commits the old effect.
func (s *pendingOpenAIImageCooldownState) observe(ctx context.Context, accountID int64, err error) *service.UpstreamFailoverError {
	var failoverErr *service.UpstreamFailoverError
	_ = errors.As(err, &failoverErr)
	if errors.Is(err, service.ErrNoProxyPoolMembersAvailable) {
		s.finalizeBeforeUpstreamAttempt(ctx)
		return failoverErr
	}

	var pending openAIImageCooldownPending
	if !errors.As(err, &pending) || !pending.HasPendingOpenAIImageCooldown() {
		pending = nil
	}
	s.replace(ctx, accountID, pending, failoverErr)
	return failoverErr
}

func (s *pendingOpenAIImageCooldownState) replace(ctx context.Context, accountID int64, pending openAIImageCooldownPending, failoverErr *service.UpstreamFailoverError) {
	if s == nil {
		return
	}
	if s.accountID == accountID && s.pending != nil && s.failoverErr != nil && s.failoverErr == failoverErr {
		return
	}
	if s.pending != nil {
		if s.accountID != accountID {
			s.finalize(ctx)
		} else {
			s.discard()
		}
	}
	if pending == nil {
		return
	}
	s.accountID = accountID
	s.pending = pending
	s.failoverErr = failoverErr
}

// finalizeBeforeUpstreamAttempt resolves a pending effect when failover stops
// before another upstream request is issued. Cancellation is the exception: it
// is client-driven and must not create a cooldown.
func (s *pendingOpenAIImageCooldownState) finalizeBeforeUpstreamAttempt(ctx context.Context) {
	if ctx != nil && ctx.Err() != nil {
		s.discard()
		return
	}
	s.finalize(ctx)
}

func (s *pendingOpenAIImageCooldownState) discardAttempt(err error) *service.UpstreamFailoverError {
	var failoverErr *service.UpstreamFailoverError
	_ = errors.As(err, &failoverErr)
	var attemptPending openAIImageCooldownPending
	if !errors.As(err, &attemptPending) || !attemptPending.HasPendingOpenAIImageCooldown() {
		attemptPending = nil
	}
	previousPending := s.pending
	s.discard()
	if attemptPending != nil && attemptPending != previousPending {
		attemptPending.DiscardPendingOpenAIImageCooldown()
	}
	return failoverErr
}

// observeIrreversibleAttempt first records the real upstream outcome, then
// commits only the pending effect produced by that attempt. This ordering is
// important: a generic error from the next proxy member discards the previous
// image-only evidence even when downstream output makes further failover unsafe.
// A client disconnect discards both the previous and current attempt effects.
func (s *pendingOpenAIImageCooldownState) observeIrreversibleAttempt(ctx context.Context, accountID int64, err error) *service.UpstreamFailoverError {
	if ctx != nil && ctx.Err() != nil {
		return s.discardAttempt(err)
	}

	failoverErr := s.observe(ctx, accountID, err)
	s.finalize(ctx)
	return failoverErr
}

func (s *pendingOpenAIImageCooldownState) finalize(ctx context.Context) {
	if s == nil || s.pending == nil {
		return
	}
	s.pending.FinalizePendingOpenAIImageCooldown(ctx)
	s.accountID = 0
	s.pending = nil
	s.failoverErr = nil
}

func (s *pendingOpenAIImageCooldownState) discard() {
	if s == nil || s.pending == nil {
		return
	}
	s.pending.DiscardPendingOpenAIImageCooldown()
	s.accountID = 0
	s.pending = nil
	s.failoverErr = nil
}

// FailoverAction 表示 failover 错误处理后的下一步动作
type FailoverAction int

const (
	// FailoverContinue 继续循环（同账号重试或切换账号，调用方统一 continue）
	FailoverContinue FailoverAction = iota
	// FailoverExhausted 切换次数耗尽（调用方应返回错误响应）
	FailoverExhausted
	// FailoverCanceled context 已取消（调用方应直接 return）
	FailoverCanceled
)

const (
	// maxSameAccountRetries 同账号重试次数默认上限（针对 RetryableOnSameAccount 错误）。
	// 生产调用方通常传入 service.SameAccountFailoverRetryLimit(account)，该常量仅作兜底/测试默认值。
	maxSameAccountRetries = 3
	// sameAccountRetryDelay 同账号重试间隔
	sameAccountRetryDelay = 500 * time.Millisecond
	// maxRequestScopedRetryDelay 限制请求级瞬时错误的指数退避上限，避免高重试配置
	// 将单次请求拖入分钟级等待。
	maxRequestScopedRetryDelay = 8 * time.Second
	// singleAccountBackoffDelay 单账号分组 503 退避重试固定延时。
	// Service 层在 SingleAccountRetry 模式下已做充分原地重试（最多 3 次、总等待 30s），
	// Handler 层只需短暂间隔后重新进入 Service 层即可。
	singleAccountBackoffDelay = 2 * time.Second
	// maxProfitVetoAttempts 单次请求内允许的分组利润门终检否决次数上限。
	// 利润否决不产生上游请求，因此不会推进 SwitchCount；没有独立上限的话，
	// 「选号 → 终检否决 → 重选」在候选池与账号快照短暂不一致时可以空转很久。
	// 取值与 maxAccountSwitches 默认值一致：混合定价的大分组仍有充分重选机会，
	// 同时把整池越线时的无谓选号开销限制在常数级。
	maxProfitVetoAttempts = 10
)

// profitVetoExhaustedMessage 是利润否决次数耗尽时返回给客户端的文案。
// 语义上等同于「无可用账号」：候选账号都不满足分组的利润约束。
const profitVetoExhaustedMessage = "No available accounts: all candidates rejected by group profit control"

func sameAccountRetryDelayFor(failoverErr *service.UpstreamFailoverError, retryCount int) time.Duration {
	if failoverErr == nil {
		return sameAccountRetryDelay
	}
	if failoverErr.SameAccountRetryDelay > 0 {
		return failoverErr.SameAccountRetryDelay
	}
	if !failoverErr.RequestScopedTransient || retryCount <= 1 {
		return sameAccountRetryDelay
	}

	delay := sameAccountRetryDelay
	for i := 1; i < retryCount; i++ {
		if delay >= maxRequestScopedRetryDelay/2 {
			return maxRequestScopedRetryDelay
		}
		delay *= 2
	}
	return delay
}

func sameAccountRetryAllowed(failoverErr *service.UpstreamFailoverError, retryCount, retryLimit int) bool {
	if failoverErr == nil || !failoverErr.RetryableOnSameAccount {
		return false
	}
	if !sameAccountRetryDeadlineAllows(failoverErr) {
		return false
	}
	// Error-specific caps (Grok capacity/stream-idle) remain hard limits even
	// when the error also carries a freshly reconstructed deadline.

	if failoverErr.SameAccountRetryMax > 0 {
		if retryLimit <= 0 {
			return false
		}
		if failoverErr.SameAccountRetryMax < retryLimit {
			retryLimit = failoverErr.SameAccountRetryMax
		}
		return retryCount < retryLimit
	}
	// OAuth 429 explicitly opts into a deadline window. It is intentionally not
	// bounded by the ordinary/default pool retry count.

	if !failoverErr.SameAccountRetryDeadline.IsZero() {
		return true
	}
	return retryLimit > 0 && retryCount < retryLimit
}

// sameAccountRetryDeadlineAllows prevents a retry from starting after the
// service-provided same-account retry window has elapsed.
func sameAccountRetryDeadlineAllows(failoverErr *service.UpstreamFailoverError) bool {
	return failoverErr == nil || failoverErr.SameAccountRetryDeadline.IsZero() || time.Now().Before(failoverErr.SameAccountRetryDeadline)
}

// effectiveSameAccountRetryLimit applies an error-specific cap without
// overriding an explicit account setting of zero (which disables retries).
func effectiveSameAccountRetryLimit(failoverErr *service.UpstreamFailoverError, account *service.Account) int {
	if account == nil {
		return 0
	}
	limit := account.GetPoolModeRetryCount()
	if limit > 0 && failoverErr != nil && failoverErr.SameAccountRetryMax > 0 && failoverErr.SameAccountRetryMax < limit {
		return failoverErr.SameAccountRetryMax
	}
	return limit
}

// FailoverState 跨循环迭代共享的 failover 状态
type FailoverState struct {
	SwitchCount           int
	MaxSwitches           int
	FailedAccountIDs      map[int64]struct{}
	SameAccountRetryCount map[int64]int
	LastFailoverErr       *service.UpstreamFailoverError
	ForceCacheBilling     bool
	hasBoundSession       bool

	// profitVetoedAccountIDs 记录被分组利润门终检否决的账号，是 FailedAccountIDs
	// 的子集。之所以单独维护：HandleSelectionExhausted 的 503 退避分支会清空
	// FailedAccountIDs，而利润否决在同一请求内的判定不会改变（下游倍率 D 已在
	// 请求开始冻结），被清空的账号会被立即重选并再次否决，形成没有任何上游请求、
	// SwitchCount 也不前进的活锁。清空后必须把它们放回排除集。
	profitVetoedAccountIDs map[int64]struct{}
	// profitVetoCount 本次请求累计的利润否决次数，用于 maxProfitVetoAttempts 上限。
	profitVetoCount      int
	pendingImageCooldown pendingOpenAIImageCooldownState
}

// NewFailoverState 创建 failover 状态
func NewFailoverState(maxSwitches int, hasBoundSession bool) *FailoverState {
	return &FailoverState{
		MaxSwitches:            maxSwitches,
		FailedAccountIDs:       make(map[int64]struct{}),
		SameAccountRetryCount:  make(map[int64]int),
		hasBoundSession:        hasBoundSession,
		profitVetoedAccountIDs: make(map[int64]struct{}),
	}
}

// retryAccountSelectionAfterWaitPlanInvalid recognizes a wait-plan invalidation,
// excludes the stale account, and lets the caller re-enter its existing selection loop.
// No upstream attempt occurred; each entry keeps its existing selection-budget semantics.
func retryAccountSelectionAfterWaitPlanInvalid(failedAccountIDs map[int64]struct{}, accountID int64, err error) bool {
	var invalidErr *service.AccountWaitPlanInvalidError
	if !errors.As(err, &invalidErr) || failedAccountIDs == nil {
		return false
	}
	if invalidErr.AccountID > 0 {
		accountID = invalidErr.AccountID
	}
	if accountID > 0 {
		failedAccountIDs[accountID] = struct{}{}
	}
	return true
}

// RecordProfitVeto 记录一次分组利润门终检否决：把账号加入排除列表（同时登记到
// 利润否决集，使其不被 503 退避分支清掉）并递增否决计数。
//
// 返回 FailoverContinue 表示调用方可以继续重选下一个账号；返回 FailoverExhausted
// 表示本次请求的利润否决次数已达上限，调用方应按「无可用账号」终止，
// 不得继续 continue。
func (s *FailoverState) RecordProfitVeto(accountID int64) FailoverAction {
	s.FailedAccountIDs[accountID] = struct{}{}
	if s.profitVetoedAccountIDs == nil {
		s.profitVetoedAccountIDs = make(map[int64]struct{})
	}
	s.profitVetoedAccountIDs[accountID] = struct{}{}
	s.profitVetoCount++
	if s.profitVetoCount >= maxProfitVetoAttempts {
		return FailoverExhausted
	}
	return FailoverContinue
}

// ProfitVetoCount 返回本次请求累计的利润否决次数（供日志使用）。
func (s *FailoverState) ProfitVetoCount() int { return s.profitVetoCount }

// allExclusionsAreProfitVetoed 判断排除列表是否已全部由利润门否决贡献。
// 此时清空 FailedAccountIDs 会被原样恢复，退避重试不会带来任何新候选。
func (s *FailoverState) allExclusionsAreProfitVetoed() bool {
	if len(s.profitVetoedAccountIDs) == 0 || len(s.FailedAccountIDs) == 0 {
		return false
	}
	for id := range s.FailedAccountIDs {
		if _, ok := s.profitVetoedAccountIDs[id]; !ok {
			return false
		}
	}
	return true
}

func (s *FailoverState) observeOpenAIImageCooldownAttempt(ctx context.Context, accountID int64, err error) *service.UpstreamFailoverError {
	if s == nil {
		return nil
	}
	return s.pendingImageCooldown.observe(ctx, accountID, err)
}

func (s *FailoverState) observeIrreversibleOpenAIImageCooldownAttempt(ctx context.Context, accountID int64, err error) *service.UpstreamFailoverError {
	if s == nil {
		return nil
	}
	return s.pendingImageCooldown.observeIrreversibleAttempt(ctx, accountID, err)
}

func (s *FailoverState) discardPendingOpenAIImageCooldown() {
	if s == nil {
		return
	}
	s.pendingImageCooldown.discard()
}

func (s *FailoverState) discardOpenAIImageCooldownAttempt(err error) *service.UpstreamFailoverError {
	if s == nil {
		return nil
	}
	return s.pendingImageCooldown.discardAttempt(err)
}

func (s *FailoverState) finalizePendingOpenAIImageCooldown(ctx context.Context) {
	if s == nil {
		return
	}
	s.pendingImageCooldown.finalize(ctx)
}

func (s *FailoverState) finalizePendingOpenAIImageCooldownBeforeUpstreamAttempt(ctx context.Context) {
	if s == nil {
		return
	}
	s.pendingImageCooldown.finalizeBeforeUpstreamAttempt(ctx)
}

// HandleFailoverError 处理 UpstreamFailoverError，返回下一步动作。
// 包含：缓存计费判断、代理池成员上报、同账号重试、临时封禁、切换计数、Antigravity 延时。
func (s *FailoverState) HandleFailoverError(
	ctx context.Context,
	gatewayService TempUnscheduler,
	account *service.Account,
	accountID int64,
	platform string,
	retryLimit int,
	failoverErr *service.UpstreamFailoverError,
) FailoverAction {
	// 客户端已断开：failover 只会用已取消的 context 重新选号并必然失败，
	// 不应再被当成账号耗尽处理（误报 502）。
	if ctx != nil && ctx.Err() != nil {
		s.discardOpenAIImageCooldownAttempt(failoverErr)
		return FailoverCanceled
	}
	if failoverErr == nil {
		s.observeOpenAIImageCooldownAttempt(ctx, accountID, nil)
		return FailoverExhausted
	}
	s.observeOpenAIImageCooldownAttempt(ctx, accountID, failoverErr)
	s.LastFailoverErr = failoverErr

	if !failoverErr.ShouldRetryNextAccount() {
		s.finalizePendingOpenAIImageCooldown(ctx)
		return FailoverExhausted
	}
	proxyPoolStatusRetry := service.ShouldRetryProxyPoolSwitchFailover(account, failoverErr.StatusCode)
	proxyPoolRetry := failoverErr.ProxyPoolTransportFailure || proxyPoolStatusRetry
	retryOnSameAccount := failoverErr.RetryableOnSameAccount

	// 代理池状态码失败必须按 attempt 在下一次 resolver 选择前上报一次；transport
	// failure 已由 resolver 隔离，两个控制面都不得改写账号级重试资格。
	if proxyPoolStatusRetry {
		if reporter, ok := gatewayService.(ProxyPoolUpstreamStatusReporter); ok {
			reporter.ReportProxyPoolUpstreamStatus(ctx, account, failoverErr.StatusCode)
		}
	}

	// 同账号重试不算切换账号，粘性会话仅在实际切换时强制缓存计费；代理池状态只负责隔离失败成员。
	retryCount := s.SameAccountRetryCount[accountID]
	sameAccountRetry := sameAccountRetryAllowed(failoverErr, retryCount, retryLimit)
	if needForceCacheBilling(s.hasBoundSession, failoverErr, sameAccountRetry) {
		s.ForceCacheBilling = true
	}
	if sameAccountRetry {
		s.SameAccountRetryCount[accountID]++
		retryDelay := sameAccountRetryDelayFor(failoverErr, s.SameAccountRetryCount[accountID])
		logger.FromContext(ctx).Warn("gateway.failover_same_account_retry",
			zap.Int64("account_id", accountID),
			zap.Int("upstream_status", failoverErr.StatusCode),
			zap.Int("same_account_retry_count", s.SameAccountRetryCount[accountID]),
			zap.Int("same_account_retry_max", retryLimit),
			zap.Duration("retry_delay", retryDelay),
		)
		if !sleepWithContext(ctx, retryDelay) {
			s.discardPendingOpenAIImageCooldown()
			return FailoverCanceled
		}
		return FailoverContinue
	}

	// 非代理池的同账号重试耗尽后保留临时封禁语义；代理池成员失败不能污染账号状态。
	if retryOnSameAccount && !proxyPoolRetry && gatewayService != nil && (account == nil || !account.IgnoresOpenAITransientSchedulingState()) {
		tempAccount := account
		if tempAccount == nil {
			tempAccount = &service.Account{ID: accountID}
		}
		gatewayService.TempUnscheduleRetryableError(ctx, tempAccount, failoverErr)
	}

	// 加入失败列表，使下一轮选择切换真实账号；账号池仍只记录真实账号 ID。
	s.FailedAccountIDs[accountID] = struct{}{}

	if ctx != nil && ctx.Err() != nil {
		s.discardPendingOpenAIImageCooldown()
		return FailoverCanceled
	}

	// 检查是否耗尽
	if s.SwitchCount >= s.MaxSwitches {
		s.finalizePendingOpenAIImageCooldown(ctx)
		return FailoverExhausted
	}

	// 递增切换计数
	s.SwitchCount++
	logger.FromContext(ctx).Warn("gateway.failover_switch_account",
		zap.Int64("account_id", accountID),
		zap.Int("upstream_status", failoverErr.StatusCode),
		zap.Int("switch_count", s.SwitchCount),
		zap.Int("max_switches", s.MaxSwitches),
	)

	// Antigravity 平台换号线性递增延时
	if platform == service.PlatformAntigravity {
		delay := time.Duration(s.SwitchCount-1) * time.Second
		if !sleepWithContext(ctx, delay) {
			s.discardPendingOpenAIImageCooldown()
			return FailoverCanceled
		}
	}
	if ctx != nil && ctx.Err() != nil {
		s.discardPendingOpenAIImageCooldown()
		return FailoverCanceled
	}

	s.finalizePendingOpenAIImageCooldown(ctx)
	return FailoverContinue
}

// HandleSelectionExhausted 处理选号失败（所有候选账号都在排除列表中）时的退避重试决策。
// 针对 Antigravity 单账号分组的 503 (MODEL_CAPACITY_EXHAUSTED) 场景：
// 清除排除列表、等待退避后重新选号。
//
// 返回 FailoverContinue 时，调用方应设置 SingleAccountRetry context 并 continue。
// 返回 FailoverExhausted 时，调用方应返回错误响应。
// 返回 FailoverCanceled 时，调用方应直接 return。
func (s *FailoverState) HandleSelectionExhausted(ctx context.Context) FailoverAction {
	// 客户端已断开时选号失败是 context canceled 的必然结果，
	// 不代表账号耗尽，直接按取消终止。
	if ctx != nil && ctx.Err() != nil {
		s.discardPendingOpenAIImageCooldown()
		return FailoverCanceled
	}

	if s.LastFailoverErr != nil &&
		s.LastFailoverErr.StatusCode == http.StatusServiceUnavailable &&
		s.SwitchCount <= s.MaxSwitches {

		// 排除列表全由利润门否决贡献时，清空后会被原样恢复：退避重试拿不到
		// 任何新候选，而利润否决不推进 SwitchCount，退避条件将永远成立。
		// 这里直接判定耗尽，避免每 2s 空转一轮的活锁。
		if s.allExclusionsAreProfitVetoed() {
			logger.FromContext(ctx).Warn("gateway.failover_selection_exhausted_by_profit_veto",
				zap.Int("profit_veto_count", s.profitVetoCount),
				zap.Int("excluded_accounts", len(s.FailedAccountIDs)),
			)
			return FailoverExhausted
		}

		logger.FromContext(ctx).Warn("gateway.failover_single_account_backoff",
			zap.Duration("backoff_delay", singleAccountBackoffDelay),
			zap.Int("switch_count", s.SwitchCount),
			zap.Int("max_switches", s.MaxSwitches),
		)
		if !sleepWithContext(ctx, singleAccountBackoffDelay) {
			s.discardPendingOpenAIImageCooldown()
			return FailoverCanceled
		}
		if ctx != nil && ctx.Err() != nil {
			s.discardPendingOpenAIImageCooldown()
			return FailoverCanceled
		}
		s.finalizePendingOpenAIImageCooldown(ctx)
		logger.FromContext(ctx).Warn("gateway.failover_single_account_retry",
			zap.Int("switch_count", s.SwitchCount),
			zap.Int("max_switches", s.MaxSwitches),
		)
		s.FailedAccountIDs = make(map[int64]struct{})
		// 利润门否决的账号不参与退避重试的解除：判定依据（冻结的下游倍率）在
		// 同一请求内不变，放它们回池只会被再次否决。
		for id := range s.profitVetoedAccountIDs {
			s.FailedAccountIDs[id] = struct{}{}
		}
		return FailoverContinue
	}
	s.finalizePendingOpenAIImageCooldown(ctx)
	return FailoverExhausted
}

// needForceCacheBilling 判断 failover 时是否需要强制缓存计费。
// 粘性会话实际切换账号、或上游明确标记时，将 input_tokens 转为 cache_read 计费。
func needForceCacheBilling(hasBoundSession bool, failoverErr *service.UpstreamFailoverError, sameAccountRetry bool) bool {
	return (hasBoundSession && !sameAccountRetry) || (failoverErr != nil && failoverErr.ForceCacheBilling)
}

// failoverClientGone 判断下游客户端是否已断开（请求 context 已取消）。
// 客户端断开后 failover 必须静默终止：用已取消的 context 重新选号只会得到
// context.Canceled，并被误报成账号耗尽（通用 502）；上游 detach 的在途请求
// 照常完成计费，但不再为无人接收的响应启动新的上游尝试。
// 响应尚未提交时把状态码标记为 499（client closed request），供访问日志归类。
func failoverClientGone(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.Context().Err() == nil {
		return false
	}
	// 先停 compact 心跳（接管 ResponseWriter，建立 happens-before），与
	// handleStreamingAwareError/errorResponse 等终结路径对齐，避免心跳
	// goroutine 与下面的状态标记并发触碰同一 writer。心跳已提交 200 时
	// 状态码已固化，不再标 499。
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		return true
	}
	if !c.Writer.Written() {
		c.Status(statusClientClosedRequest)
	}
	return true
}

// sleepWithContext 等待指定时长，返回 false 表示 context 已取消。
func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
