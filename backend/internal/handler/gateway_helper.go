package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

const gatewayStreamHeartbeatBytesKey = "gateway_stream_heartbeat_bytes"

func recordGatewayStreamHeartbeat(c *gin.Context, written int) {
	if c == nil || written <= 0 {
		return
	}
	total, _ := c.Get(gatewayStreamHeartbeatBytesKey)
	bytes, _ := total.(int)
	c.Set(gatewayStreamHeartbeatBytesKey, bytes+written)
}

func gatewayStreamHasOnlyHeartbeats(c *gin.Context) bool {
	if c == nil || c.Writer == nil {
		return false
	}
	value, ok := c.Get(gatewayStreamHeartbeatBytesKey)
	if !ok {
		return false
	}
	heartbeatBytes, _ := value.(int)
	return heartbeatBytes > 0 && c.Writer.Size()-gatewayStreamInitialQuotaBytes(c) == heartbeatBytes
}

// claudeCodeValidator is a singleton validator for Claude Code client detection
var claudeCodeValidator = service.NewClaudeCodeValidator()

// SetClaudeCodeClientContext 检查请求是否来自 Claude Code 客户端，并设置到 context 中
// 返回更新后的 context
func SetClaudeCodeClientContext(c *gin.Context, body []byte, parsedReq *service.ParsedRequest) {
	if c == nil || c.Request == nil {
		return
	}
	ua := c.GetHeader("User-Agent")
	// Fast path：非 Claude CLI UA 直接判定 false，避免热路径二次 JSON 反序列化。
	if !claudeCodeValidator.ValidateUserAgent(ua) {
		ctx := service.SetClaudeCodeClient(c.Request.Context(), false)
		c.Request = c.Request.WithContext(ctx)
		return
	}

	isClaudeCode := false
	if !strings.Contains(c.Request.URL.Path, "messages") {
		// 与 Validate 行为一致：非 messages 路径 UA 命中即可视为 Claude Code 客户端。
		isClaudeCode = true
	} else {
		// 仅在确认为 Claude CLI 且 messages 路径时再做 body 解析。
		bodyMap := claudeCodeBodyMapFromParsedRequest(parsedReq)
		if bodyMap == nil && len(body) > 0 {
			_ = json.Unmarshal(body, &bodyMap)
		}
		isClaudeCode = claudeCodeValidator.Validate(c.Request, bodyMap)
	}

	// 更新 request context
	ctx := service.SetClaudeCodeClient(c.Request.Context(), isClaudeCode)

	// 仅在确认为 Claude Code 客户端时提取版本号写入 context
	if isClaudeCode {
		if version := claudeCodeValidator.ExtractVersion(ua); version != "" {
			ctx = service.SetClaudeCodeVersion(ctx, version)
		}
	}

	c.Request = c.Request.WithContext(ctx)
}

func claudeCodeBodyMapFromParsedRequest(parsedReq *service.ParsedRequest) map[string]any {
	if parsedReq == nil {
		return nil
	}
	bodyMap := map[string]any{
		"model": parsedReq.Model,
	}
	// 探测识别（max_tokens=1）需要看到该字段，复用已解析请求时一并带上。
	if parsedReq.MaxTokens > 0 {
		bodyMap["max_tokens"] = parsedReq.MaxTokens
	}
	if parsedReq.HasSystem {
		if system, ok := parsedReq.SystemValue(); ok {
			bodyMap["system"] = system
		} else {
			bodyMap["system"] = nil
		}
	}
	if parsedReq.MetadataUserID != "" {
		bodyMap["metadata"] = map[string]any{"user_id": parsedReq.MetadataUserID}
	}
	return bodyMap
}

// 并发槽位等待相关常量
//
// 性能优化说明：
// 原实现使用固定间隔（100ms）轮询并发槽位，存在以下问题：
// 1. 高并发时频繁轮询增加 Redis 压力
// 2. 固定间隔可能导致多个请求同时重试（惊群效应）
//
// 新实现使用指数退避 + 抖动算法：
// 1. 初始退避 100ms，每次乘以 1.5，最大 2s
// 2. 添加 ±20% 的随机抖动，分散重试时间点
// 3. 减少 Redis 压力，避免惊群效应
const (
	// maxConcurrencyWait 等待并发槽位的最大时间
	maxConcurrencyWait = 30 * time.Second
	// defaultPingInterval 流式响应等待时发送 ping 的默认间隔
	defaultPingInterval = 10 * time.Second
	// initialBackoff 初始退避时间
	initialBackoff = 100 * time.Millisecond
	// backoffMultiplier 退避时间乘数（指数退避）
	backoffMultiplier = 1.5
	// maxBackoff 最大退避时间
	maxBackoff = 2 * time.Second
)

// SSEPingFormat defines the format of SSE ping events for different platforms
type SSEPingFormat string

const (
	// SSEPingFormatClaude is the Claude/Anthropic SSE ping format
	SSEPingFormatClaude SSEPingFormat = "data: {\"type\": \"ping\"}\n\n"
	// SSEPingFormatNone indicates no ping should be sent (e.g., OpenAI has no ping spec)
	SSEPingFormatNone SSEPingFormat = ""
	// SSEPingFormatComment is an SSE comment ping for OpenAI/Codex CLI clients
	SSEPingFormatComment SSEPingFormat = ":\n\n"
)

// ConcurrencyError represents a concurrency limit error with context
type ConcurrencyError struct {
	SlotType  string
	IsTimeout bool
}

type WaitQueueFullError struct {
	Scope string
}

func (e *WaitQueueFullError) Error() string {
	return waitQueueFullReason(e.Scope)
}

func (e *ConcurrencyError) Error() string {
	if e.IsTimeout {
		return fmt.Sprintf("timeout waiting for %s concurrency slot", e.SlotType)
	}
	return fmt.Sprintf("%s concurrency limit reached", e.SlotType)
}

func concurrencyFailureReason(err error, slotType string) string {
	if code := keyAdmissionErrorCode(err); code != "" {
		return code
	}
	if err != nil {
		if queueErr, ok := err.(*WaitQueueFullError); ok {
			scope := strings.TrimSpace(queueErr.Scope)
			if scope == "" {
				scope = slotType
			}
			return waitQueueFullReason(scope)
		}
		if reason := strings.TrimSpace(err.Error()); reason != "" {
			return reason
		}
	}
	slotType = strings.TrimSpace(slotType)
	if slotType == "" {
		return "concurrency limit reached"
	}
	return fmt.Sprintf("%s concurrency limit reached", slotType)
}

func waitQueueFullReason(scope string) string {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return "wait queue full"
	}
	return fmt.Sprintf("%s wait queue full", scope)
}

type QueueEventWriter func(c *gin.Context, streamStarted *bool, message string) bool

// ConcurrencyHelper provides common concurrency slot management for gateway handlers
type ConcurrencyHelper struct {
	concurrencyService *service.ConcurrencyService
	pingFormat         SSEPingFormat
	pingInterval       time.Duration
	queueEventWriter   QueueEventWriter
}

// NewConcurrencyHelper creates a new ConcurrencyHelper
func NewConcurrencyHelper(concurrencyService *service.ConcurrencyService, pingFormat SSEPingFormat, pingInterval time.Duration) *ConcurrencyHelper {
	if pingInterval < 0 {
		pingInterval = defaultPingInterval
	}
	return &ConcurrencyHelper{
		concurrencyService: concurrencyService,
		pingFormat:         pingFormat,
		pingInterval:       pingInterval,
	}
}

func (h *ConcurrencyHelper) EnableOpenAIQueueEvents() {
	if h == nil {
		return
	}
	h.queueEventWriter = writeOpenAIStreamQueueMessageEvent
}

func releaseAcquiredAccountSelection(selection *service.AccountSelectionResult) {
	if selection == nil || !selection.Acquired || selection.ReleaseFunc == nil {
		return
	}
	releaseFunc := selection.ReleaseFunc
	selection.Acquired = false
	selection.ReleaseFunc = nil
	releaseFunc()
}

// wrapReleaseOnDone ensures release runs at most once and still triggers on context cancellation.
// 用于避免客户端断开或上游超时导致的并发槽位泄漏。
// 优化：基于 context.AfterFunc 注册回调，避免每请求额外守护 goroutine。
func wrapReleaseOnDone(ctx context.Context, releaseFunc func()) func() {
	if releaseFunc == nil {
		return nil
	}
	var once sync.Once
	releaseOnce := func() {
		once.Do(releaseFunc)
	}
	stop := context.AfterFunc(ctx, releaseOnce)

	return func() {
		_ = stop()
		releaseOnce()
	}
}

// IncrementWaitCount increments the wait count for a user
func (h *ConcurrencyHelper) IncrementWaitCount(ctx context.Context, userID int64, maxWait int) (bool, error) {
	return h.concurrencyService.IncrementWaitCount(ctx, userID, maxWait)
}

// DecrementWaitCount decrements the wait count for a user
func (h *ConcurrencyHelper) DecrementWaitCount(ctx context.Context, userID int64) {
	h.concurrencyService.DecrementWaitCount(ctx, userID)
}

// IncrementAccountWaitCount increments the wait count for an account
func (h *ConcurrencyHelper) IncrementAccountWaitCount(ctx context.Context, accountID int64, maxWait int) (bool, error) {
	return h.concurrencyService.IncrementAccountWaitCount(ctx, accountID, maxWait)
}

// DecrementAccountWaitCount decrements the wait count for an account
func (h *ConcurrencyHelper) DecrementAccountWaitCount(ctx context.Context, accountID int64) {
	h.concurrencyService.DecrementAccountWaitCount(ctx, accountID)
}

func (h *ConcurrencyHelper) acquireAccountWaitQueueSlot(ctx context.Context, accountID int64, maxWait int) (bool, func()) {
	if h == nil || h.concurrencyService == nil {
		return true, func() {}
	}
	return h.concurrencyService.AcquireAccountWaitQueueSlot(ctx, accountID, maxWait)
}

// TryAcquireUserSlot 尝试立即获取用户并发槽位。
// 返回值: (releaseFunc, acquired, error)
func (h *ConcurrencyHelper) TryAcquireUserSlot(ctx context.Context, userID int64, maxConcurrency int) (func(), bool, error) {
	result, err := h.concurrencyService.AcquireUserSlot(ctx, userID, maxConcurrency)
	if err != nil {
		return nil, false, err
	}
	if !result.Acquired {
		return nil, false, nil
	}
	return result.ReleaseFunc, true, nil
}

func (h *ConcurrencyHelper) TryAcquireUserSlotForAPIKey(ctx context.Context, userID int64, maxConcurrency int, apiKeyID int64) (func(), bool, error) {
	releaseFunc, acquired, err := h.TryAcquireUserSlot(ctx, userID, maxConcurrency)
	if err != nil || !acquired {
		return releaseFunc, acquired, err
	}
	return h.withAPIKeySlot(ctx, apiKeyID, releaseFunc), true, nil
}

// AcquireOpenAIWSIngressLease bounds the whole client WebSocket lifecycle,
// independently from per-turn user and account slots.
func (h *ConcurrencyHelper) AcquireOpenAIWSIngressLease(ctx context.Context, apiKeyID int64, maxConnections int) (*service.OpenAIWSIngressLease, bool, error) {
	if h == nil || h.concurrencyService == nil {
		return nil, false, fmt.Errorf("concurrency service is unavailable")
	}
	return h.concurrencyService.AcquireOpenAIWSIngressLease(ctx, apiKeyID, maxConnections)
}

// TryAcquireAccountSlot 尝试立即获取账号并发槽位。
// 返回值: (releaseFunc, acquired, error)
func (h *ConcurrencyHelper) TryAcquireAccountSlot(ctx context.Context, accountID int64, maxConcurrency int) (func(), bool, error) {
	result, err := h.concurrencyService.AcquireAccountSlot(ctx, accountID, maxConcurrency)
	if err != nil {
		return nil, false, err
	}
	if !result.Acquired {
		return nil, false, nil
	}
	return result.ReleaseFunc, true, nil
}

func (h *ConcurrencyHelper) TryAcquireAccountSelectionPlan(ctx context.Context, plan *service.AccountWaitPlan) (func(), bool, error) {
	if plan == nil {
		return nil, false, fmt.Errorf("account wait plan is required")
	}
	if err := plan.Validate(ctx); err != nil {
		return nil, false, err
	}
	accountRelease, acquired, err := h.TryAcquireAccountSlot(ctx, plan.AccountID, plan.MaxConcurrency)
	if err != nil || !acquired {
		return nil, acquired, err
	}
	return plan.CompleteAcquire(ctx, accountRelease)
}

// AcquireAccountSelectionPlanWithQueue acquires all resources described by an account wait plan
// while enforcing its bounded wait queue. The wait counter is released exactly once on every
// queued success, failure, cancellation, or invalidation path.
func (h *ConcurrencyHelper) AcquireAccountSelectionPlanWithQueue(c *gin.Context, plan *service.AccountWaitPlan, isStream bool, streamStarted *bool, tryImmediate bool) (func(), error) {
	if plan == nil {
		return nil, fmt.Errorf("account wait plan is required")
	}
	ctx := c.Request.Context()
	if tryImmediate {
		releaseFunc, acquired, err := h.TryAcquireAccountSelectionPlan(ctx, plan)
		if err != nil {
			return nil, err
		}
		if acquired {
			return releaseFunc, nil
		}
	} else if err := plan.Validate(ctx); err != nil {
		return nil, err
	}

	canWait, releaseWait := h.acquireAccountWaitQueueSlot(ctx, plan.AccountID, plan.EffectiveMaxWaiting())
	if !canWait {
		return nil, &WaitQueueFullError{Scope: accountWaitPlanSlotType(plan)}
	}
	defer releaseWait()

	releaseFunc, err := h.waitForAccountSelectionPlan(c, plan, isStream, streamStarted, false)
	if err != nil {
		return nil, err
	}
	releaseWait()
	return releaseFunc, nil
}

const gatewayGenerationAdmissionKey = "gateway_generation_admission"

// Request identity survives handler and billing-group fallback; lease ownership does not.
// Keep cancellation rooted in the original request while retaining new routing values.
type gatewayGenerationAdmission struct {
	parent    context.Context
	execution context.Context
	rpm       *service.KeyGenerationRPMState
}

type gatewayGenerationParentContext struct {
	context.Context
	values context.Context
}

func (c gatewayGenerationParentContext) Value(key any) any {
	if value := c.values.Value(key); value != nil {
		return value
	}
	return c.Context.Value(key)
}

func generationRequestParent(c *gin.Context) context.Context {
	if value, ok := c.Get(gatewayGenerationAdmissionKey); ok {
		if state, ok := value.(*gatewayGenerationAdmission); ok {
			if state.execution != nil && keyAdmissionErrorCode(context.Cause(state.execution)) != "" {
				return state.execution
			}
			return state.parent
		}
	}
	return c.Request.Context()
}

func prepareGenerationAdmission(c *gin.Context) *gatewayGenerationAdmission {
	value, _ := c.Get(gatewayGenerationAdmissionKey)
	state, _ := value.(*gatewayGenerationAdmission)
	if state == nil {
		state = &gatewayGenerationAdmission{parent: c.Request.Context(), rpm: service.NewKeyGenerationRPMState()}
		c.Set(gatewayGenerationAdmissionKey, state)
	}
	parent := gatewayGenerationParentContext{Context: generationRequestParent(c), values: context.WithoutCancel(c.Request.Context())}
	c.Request = c.Request.WithContext(parent)
	return state
}

// AcquireGenerationUserSlotWithQueue is deliberately separate from non-generation
// user/statistics tracking (files, caches and polling must never consume Key RPM).
func (h *ConcurrencyHelper) AcquireGenerationUserSlotWithQueue(c *gin.Context, userID int64, maxConcurrency int, isStream bool, streamStarted *bool) (func(), error) {
	key, _ := middleware2.GetAPIKeyFromContext(c)
	if err := h.generationDependencyError(key); err != nil {
		return nil, err
	}
	state := prepareGenerationAdmission(c)
	if cause := context.Cause(c.Request.Context()); keyAdmissionErrorCode(cause) != "" {
		return nil, cause
	}
	release, err := h.AcquireUserSlotWithQueue(c, userID, maxConcurrency, isStream, streamStarted)
	if err != nil {
		return nil, err
	}
	return h.withGenerationAdmission(c, state, release)
}

func (h *ConcurrencyHelper) AcquireGenerationUserSlotWithWait(c *gin.Context, userID int64, maxConcurrency int, isStream bool, streamStarted *bool) (func(), error) {
	key, _ := middleware2.GetAPIKeyFromContext(c)
	if err := h.generationDependencyError(key); err != nil {
		return nil, err
	}
	state := prepareGenerationAdmission(c)
	if cause := context.Cause(c.Request.Context()); keyAdmissionErrorCode(cause) != "" {
		return nil, cause
	}
	release, err := h.AcquireUserSlotWithWait(c, userID, maxConcurrency, isStream, streamStarted)
	if err != nil {
		return nil, err
	}
	return h.withGenerationAdmission(c, state, release)
}

func (h *ConcurrencyHelper) generationDependencyError(key *service.APIKey) error {
	if h != nil && h.concurrencyService != nil {
		return nil
	}
	cause := fmt.Errorf("concurrency service is unavailable")
	if key != nil && (key.ConcurrencyLimit > 0 || key.RPMLimit > 0) {
		return &service.KeyAdmissionError{Err: service.ErrKeyAdmissionUnavailable, Cause: cause}
	}
	return cause
}

func (h *ConcurrencyHelper) acquireKeyGeneration(ctx context.Context, key *service.APIKey, state *service.KeyGenerationRPMState) (*service.KeyGenerationLease, error) {
	if key == nil {
		return nil, nil
	}
	var concurrency *service.ConcurrencyService
	if h != nil {
		concurrency = h.concurrencyService
	}
	return concurrency.AcquireKeyGeneration(ctx, key.ID, key.ConcurrencyLimit, key.RPMLimit, state)
}

func (h *ConcurrencyHelper) withGenerationAdmission(c *gin.Context, state *gatewayGenerationAdmission, releaseUser func()) (func(), error) {
	key, _ := middleware2.GetAPIKeyFromContext(c)
	lease, err := h.acquireKeyGeneration(c.Request.Context(), key, state.rpm)
	if err != nil {
		if releaseUser != nil {
			releaseUser()
		}
		return nil, err
	}
	ctx := c.Request.Context()
	if lease != nil {
		ctx = lease.Context()
		c.Request = c.Request.WithContext(ctx)
	}
	state.execution = ctx
	return wrapReleaseOnDone(ctx, func() {
		if lease != nil {
			lease.Release()
		}
		if releaseUser != nil {
			releaseUser()
		}
	}), nil
}

// AcquireUserSlotWithQueue acquires a user concurrency slot using the bounded user wait queue.
// It tries the user slot first; only requests that cannot immediately run enter the wait counter.
func (h *ConcurrencyHelper) AcquireUserSlotWithQueue(c *gin.Context, userID int64, maxConcurrency int, isStream bool, streamStarted *bool) (func(), error) {
	ctx := c.Request.Context()
	releaseFunc, acquired, err := h.TryAcquireUserSlot(ctx, userID, maxConcurrency)
	if err != nil {
		return nil, err
	}
	if acquired {
		return h.withAPIKeySlotFromGin(c, releaseFunc), nil
	}

	maxWait := service.CalculateMaxWait(maxConcurrency)
	canWait, err := h.IncrementWaitCount(ctx, userID, maxWait)
	if err != nil {
		return nil, err
	}
	if !canWait {
		return nil, &WaitQueueFullError{Scope: "user"}
	}

	waitCounted := true
	releaseWait := func() {
		if waitCounted {
			h.DecrementWaitCount(ctx, userID)
			waitCounted = false
		}
	}
	defer releaseWait()

	releaseFunc, err = h.waitForUserSlotQueued(c, userID, maxConcurrency, maxWait, isStream, streamStarted)
	if err != nil {
		return nil, err
	}
	releaseWait()
	h.writeQueueClearEvent(c, isStream, streamStarted)
	return h.withAPIKeySlotFromGin(c, releaseFunc), nil
}

// AcquireUserSlotWithWait acquires a user concurrency slot, waiting if necessary.
// For streaming requests, sends ping events during the wait.
// streamStarted is updated if streaming response has begun.
func (h *ConcurrencyHelper) AcquireUserSlotWithWait(c *gin.Context, userID int64, maxConcurrency int, isStream bool, streamStarted *bool) (func(), error) {
	return h.acquireUserSlotWithWaitTimeout(c, userID, maxConcurrency, maxConcurrencyWait, isStream, streamStarted)
}

func (h *ConcurrencyHelper) acquireUserSlotWithWaitTimeout(c *gin.Context, userID int64, maxConcurrency int, timeout time.Duration, isStream bool, streamStarted *bool) (func(), error) {
	ctx := c.Request.Context()

	// Try to acquire immediately
	releaseFunc, acquired, err := h.TryAcquireUserSlot(ctx, userID, maxConcurrency)
	if err != nil {
		return nil, err
	}

	if acquired {
		return h.withAPIKeySlotFromGin(c, releaseFunc), nil
	}

	queueLimit := service.CalculateMaxWait(maxConcurrency) - maxConcurrency
	if queueLimit < 1 {
		queueLimit = 1
	}
	canWait, err := h.IncrementWaitCount(ctx, userID, queueLimit)
	if err != nil {
		return nil, err
	}
	if !canWait {
		return nil, &WaitQueueFullError{Scope: "user"}
	}
	defer h.DecrementWaitCount(ctx, userID)

	// Need to wait - handle streaming ping if needed
	releaseFunc, err = h.waitForSlotWithPingTimeout(c, "user", userID, maxConcurrency, timeout, isStream, streamStarted, false)
	if err != nil {
		return nil, err
	}
	return h.withAPIKeySlotFromGin(c, releaseFunc), nil
}

func (h *ConcurrencyHelper) withAPIKeySlotFromGin(c *gin.Context, releaseFunc func()) func() {
	if c == nil {
		return releaseFunc
	}
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil {
		return releaseFunc
	}
	return h.withAPIKeySlot(c.Request.Context(), apiKey.ID, releaseFunc)
}

func (h *ConcurrencyHelper) withAPIKeySlot(ctx context.Context, apiKeyID int64, releaseFunc func()) func() {
	if h == nil || h.concurrencyService == nil || apiKeyID <= 0 {
		return releaseFunc
	}
	apiKeyReleaseFunc := h.concurrencyService.TrackAPIKeySlot(ctx, apiKeyID)
	return func() {
		if releaseFunc != nil {
			releaseFunc()
		}
		if apiKeyReleaseFunc != nil {
			apiKeyReleaseFunc()
		}
	}
}

// AcquireAccountSlotWithWait acquires an account concurrency slot, waiting if necessary.
// For streaming requests, sends ping events during the wait.
// streamStarted is updated if streaming response has begun.
func (h *ConcurrencyHelper) AcquireAccountSlotWithWait(c *gin.Context, accountID int64, maxConcurrency int, isStream bool, streamStarted *bool) (func(), error) {
	ctx := c.Request.Context()

	// Try to acquire immediately
	releaseFunc, acquired, err := h.TryAcquireAccountSlot(ctx, accountID, maxConcurrency)
	if err != nil {
		return nil, err
	}

	if acquired {
		return releaseFunc, nil
	}

	// Need to wait - handle streaming ping if needed
	return h.waitForSlotWithPing(c, "account", accountID, maxConcurrency, isStream, streamStarted)
}

func accountWaitPlanSlotType(plan *service.AccountWaitPlan) string {
	if plan != nil && plan.Scope == "proxy_ip" {
		return "proxy_ip"
	}
	return "account"
}

// waitForSlotWithPing waits for a concurrency slot, sending ping events for streaming requests.
// streamStarted pointer is updated when streaming begins (for proper error handling by caller).
func (h *ConcurrencyHelper) waitForSlotWithPing(c *gin.Context, slotType string, id int64, maxConcurrency int, isStream bool, streamStarted *bool) (func(), error) {
	return h.waitForSlotWithPingTimeout(c, slotType, id, maxConcurrency, maxConcurrencyWait, isStream, streamStarted, false)
}

func (h *ConcurrencyHelper) waitForUserSlotQueued(c *gin.Context, userID int64, maxConcurrency int, maxWait int, isStream bool, streamStarted *bool) (func(), error) {
	parentCtx := c.Request.Context()
	ctx, cancel := context.WithTimeout(parentCtx, maxConcurrencyWait)
	defer cancel()
	needPing := isStream && h.pingFormat != "" && h.pingInterval > 0
	needQueueEvent := isStream && h.queueEventWriter != nil

	var flusher http.Flusher
	if needPing {
		var ok bool
		flusher, ok = c.Writer.(http.Flusher)
		if !ok {
			return nil, fmt.Errorf("streaming not supported")
		}
	}

	var tickCh <-chan time.Time
	if (needPing || needQueueEvent) && h.pingInterval > 0 {
		ticker := time.NewTicker(h.pingInterval)
		defer ticker.Stop()
		tickCh = ticker.C
	}

	queueState := &queueEventState{}
	h.writeUserQueueEvent(c, userID, isStream, streamStarted, queueState)

	backoff := initialBackoff
	timer := time.NewTimer(backoff)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			if parentErr := parentCtx.Err(); parentErr != nil {
				return nil, parentErr
			}
			return nil, &ConcurrencyError{SlotType: "user", IsTimeout: true}
		case <-tickCh:
			if needQueueEvent {
				h.writeUserQueueEvent(c, userID, isStream, streamStarted, queueState)

			}
			if needPing {
				if streamStarted != nil && !*streamStarted {
					c.Header("Content-Type", "text/event-stream")
					c.Header("Cache-Control", "no-cache")
					c.Header("Connection", "keep-alive")
					c.Header("X-Accel-Buffering", "no")
					*streamStarted = true
				}
				if _, err := fmt.Fprint(c.Writer, string(h.pingFormat)); err != nil {
					return nil, err
				}
				flusher.Flush()
			}
		case <-timer.C:
			h.writeUserQueueEvent(c, userID, isStream, streamStarted, queueState)
			releaseFunc, acquired, err := h.TryAcquireUserSlot(ctx, userID, maxConcurrency)
			if err != nil {
				return nil, err
			}
			if acquired {
				return releaseFunc, nil
			}
			backoff = nextBackoff(backoff)
			timer.Reset(backoff)
		}
	}
}

type queueEventState struct {
	position    int
	lastMessage string
}

func (h *ConcurrencyHelper) writeUserQueueEvent(c *gin.Context, userID int64, isStream bool, streamStarted *bool, state *queueEventState) bool {
	if h == nil || h.queueEventWriter == nil || h.concurrencyService == nil || !isStream {
		return false
	}
	queueLength, err := h.concurrencyService.GetUserWaitingCount(c.Request.Context(), userID)
	if err != nil {
		queueLength = 0
	}
	message, changed := nextQueueMessage(state, "请求", queueLength)
	if !changed || !h.queueEventWriter(c, streamStarted, message) {
		return false
	}
	if state != nil {
		state.lastMessage = message
	}
	return true
}

func (h *ConcurrencyHelper) writeAccountQueueEvent(c *gin.Context, slotType string, accountID int64, isStream bool, streamStarted *bool, state *queueEventState) bool {
	if h == nil || h.queueEventWriter == nil || h.concurrencyService == nil || !isStream {
		return false
	}
	queueLength, err := h.concurrencyService.GetAccountWaitingCount(c.Request.Context(), accountID)
	if err != nil {
		queueLength = 0
	}
	subject := "账号"
	if slotType == "proxy_ip" {
		subject = "代理 IP"
	}
	message, changed := nextQueueMessage(state, subject, queueLength)
	if !changed || !h.queueEventWriter(c, streamStarted, message) {
		return false
	}
	if state != nil {
		state.lastMessage = message
	}
	return true
}

func nextQueueMessage(state *queueEventState, subject string, queueLength int) (string, bool) {
	var queuePosition *int
	if state != nil {
		queuePosition = &state.position
	}
	position := updateQueuePosition(queuePosition, queueLength)
	message := openAIQueueMessage(subject, position, queueLength)
	return message, state == nil || message != state.lastMessage
}

func updateQueuePosition(queuePosition *int, queueLength int) int {
	if queueLength < 0 {
		queueLength = 0
	}
	if queuePosition == nil {
		return queueLength
	}
	if *queuePosition <= 0 || queueLength < *queuePosition {
		*queuePosition = queueLength
	}
	return *queuePosition
}

func (h *ConcurrencyHelper) writeQueueClearEvent(c *gin.Context, isStream bool, streamStarted *bool) {
	if h == nil || h.queueEventWriter == nil || !isStream {
		return
	}
	h.queueEventWriter(c, streamStarted, "")
}

// waitForSlotWithPingTimeout waits for a concurrency slot with a custom timeout.
func (h *ConcurrencyHelper) waitForSlotWithPingTimeout(c *gin.Context, slotType string, id int64, maxConcurrency int, timeout time.Duration, isStream bool, streamStarted *bool, tryImmediate bool) (func(), error) {
	return h.waitForSlotWithPingTimeoutAfterAcquire(c, slotType, id, maxConcurrency, timeout, isStream, streamStarted, tryImmediate, nil, nil)
}

func (h *ConcurrencyHelper) waitForAccountSelectionPlan(c *gin.Context, plan *service.AccountWaitPlan, isStream bool, streamStarted *bool, tryImmediate bool) (func(), error) {
	if plan == nil {
		return nil, fmt.Errorf("account wait plan is required")
	}
	return h.waitForSlotWithPingTimeoutAfterAcquire(
		c,
		accountWaitPlanSlotType(plan),
		plan.AccountID,
		plan.MaxConcurrency,
		plan.EffectiveTimeout(maxConcurrencyWait),
		isStream,
		streamStarted,
		tryImmediate,
		plan.ValidateAccountForWait,
		plan.AcquireProxySlot,
	)
}

func (h *ConcurrencyHelper) waitForSlotWithPingTimeoutAfterAcquire(
	c *gin.Context,
	slotType string,
	id int64,
	maxConcurrency int,
	timeout time.Duration,
	isStream bool,
	streamStarted *bool,
	tryImmediate bool,
	validateAccountForWait func(context.Context) error,
	afterAcquire func(context.Context) (bool, func(), error),
) (func(), error) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()

	acquireSlot := func() (*service.AcquireResult, error) {
		if validateAccountForWait != nil {
			if err := validateAccountForWait(ctx); err != nil {
				return nil, err
			}
		}
		if slotType == "user" {
			return h.concurrencyService.AcquireUserSlot(ctx, id, maxConcurrency)
		}
		return h.concurrencyService.AcquireAccountSlot(ctx, id, maxConcurrency)
	}
	completeAcquire := func(result *service.AcquireResult) (func(), bool, error) {
		if result == nil || !result.Acquired {
			return nil, false, nil
		}
		if afterAcquire == nil {
			return result.ReleaseFunc, true, nil
		}
		plan := &service.AccountWaitPlan{AcquireProxySlot: afterAcquire}
		return plan.CompleteAcquire(ctx, result.ReleaseFunc)
	}

	if tryImmediate {
		result, err := acquireSlot()
		if err != nil {
			return nil, err
		}
		release, acquired, completeErr := completeAcquire(result)
		if completeErr != nil {
			return nil, completeErr
		}
		if acquired {
			return release, nil
		}
	}

	// Determine if ping is needed (streaming + ping format defined)
	needPing := isStream && h.pingFormat != "" && h.pingInterval > 0
	needAccountQueueEvent := (slotType == "account" || slotType == "proxy_ip") && isStream && h.queueEventWriter != nil

	var flusher http.Flusher
	if needPing {
		var ok bool
		flusher, ok = c.Writer.(http.Flusher)
		if !ok {
			return nil, fmt.Errorf("streaming not supported")
		}
	}

	// Only create ping ticker if ping is needed
	var pingCh <-chan time.Time
	if needPing {
		pingTicker := time.NewTicker(h.pingInterval)
		defer pingTicker.Stop()
		pingCh = pingTicker.C
	}

	accountQueueState := &queueEventState{}
	accountQueueEventWritten := false
	if needAccountQueueEvent {
		accountQueueEventWritten = h.writeAccountQueueEvent(c, slotType, id, isStream, streamStarted, accountQueueState) || accountQueueEventWritten
	}

	backoff := initialBackoff
	timer := time.NewTimer(backoff)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			if parentErr := c.Request.Context().Err(); parentErr != nil {
				return nil, parentErr
			}
			return nil, &ConcurrencyError{
				SlotType:  slotType,
				IsTimeout: true,
			}

		case <-pingCh:
			// Send ping to keep connection alive
			if !*streamStarted {
				c.Header("Content-Type", "text/event-stream")
				c.Header("Cache-Control", "no-cache")
				c.Header("Connection", "keep-alive")
				c.Header("X-Accel-Buffering", "no")
				*streamStarted = true
			}
			written, err := fmt.Fprint(c.Writer, string(h.pingFormat))
			if err != nil {
				return nil, err
			}
			recordGatewayStreamHeartbeat(c, written)
			flusher.Flush()

		case <-timer.C:
			if needAccountQueueEvent {
				accountQueueEventWritten = h.writeAccountQueueEvent(c, slotType, id, isStream, streamStarted, accountQueueState) || accountQueueEventWritten
			}
			// Try to acquire slot
			result, err := acquireSlot()
			if err != nil {
				if accountQueueEventWritten && service.IsAccountWaitPlanInvalid(err) {
					h.writeQueueClearEvent(c, isStream, streamStarted)
				}
				return nil, err
			}

			release, acquired, completeErr := completeAcquire(result)
			if completeErr != nil {
				if accountQueueEventWritten && service.IsAccountWaitPlanInvalid(completeErr) {
					h.writeQueueClearEvent(c, isStream, streamStarted)
				}
				return nil, completeErr
			}
			if acquired {
				if accountQueueEventWritten {
					h.writeQueueClearEvent(c, isStream, streamStarted)
				}
				return release, nil
			}
			backoff = nextBackoff(backoff)
			timer.Reset(backoff)
		}
	}
}

// AcquireAccountSlotWithWaitTimeout acquires an account slot with a custom timeout (keeps SSE ping).
func (h *ConcurrencyHelper) AcquireAccountSlotWithWaitTimeout(c *gin.Context, accountID int64, maxConcurrency int, timeout time.Duration, isStream bool, streamStarted *bool) (func(), error) {
	return h.waitForSlotWithPingTimeout(c, "account", accountID, maxConcurrency, timeout, isStream, streamStarted, true)
}

// nextBackoff 计算下一次退避时间
// 性能优化：使用指数退避 + 随机抖动，避免惊群效应
// current: 当前退避时间
// 返回值：下一次退避时间（100ms ~ 2s 之间）
func nextBackoff(current time.Duration) time.Duration {
	// 指数退避：当前时间 * 1.5
	next := time.Duration(float64(current) * backoffMultiplier)
	if next > maxBackoff {
		next = maxBackoff
	}
	// 添加 ±20% 的随机抖动（jitter 范围 0.8 ~ 1.2）
	// 抖动可以分散多个请求的重试时间点，避免同时冲击 Redis
	jitter := 0.8 + rand.Float64()*0.4
	jittered := time.Duration(float64(next) * jitter)
	if jittered < initialBackoff {
		return initialBackoff
	}
	if jittered > maxBackoff {
		return maxBackoff
	}
	return jittered
}
