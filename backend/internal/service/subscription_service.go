package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/subscriptionplan"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/dgraph-io/ristretto"
	"golang.org/x/sync/singleflight"
)

// MaxExpiresAt is the maximum allowed expiration date (year 2099)
// This prevents time.Time JSON serialization errors (RFC 3339 requires year <= 9999)
var MaxExpiresAt = time.Date(2099, 12, 31, 23, 59, 59, 0, time.UTC)

// MaxValidityDays is the maximum allowed validity days for subscriptions (100 years)
const MaxValidityDays = 36500

var (
	ErrSubscriptionNotFound          = infraerrors.NotFound("SUBSCRIPTION_NOT_FOUND", "subscription not found")
	ErrSubscriptionExpired           = infraerrors.Forbidden("SUBSCRIPTION_EXPIRED", "subscription has expired")
	ErrSubscriptionSuspended         = infraerrors.Forbidden("SUBSCRIPTION_SUSPENDED", "subscription is suspended")
	ErrSubscriptionAlreadyExists     = infraerrors.Conflict("SUBSCRIPTION_ALREADY_EXISTS", "subscription already exists for this user and group")
	ErrSubscriptionAssignConflict    = infraerrors.Conflict("SUBSCRIPTION_ASSIGN_CONFLICT", "subscription exists but request conflicts with existing assignment semantics")
	ErrSubscriptionNotRevoked        = infraerrors.Conflict("SUBSCRIPTION_NOT_REVOKED", "subscription is not revoked")
	ErrSubscriptionRestoreConflict   = infraerrors.Conflict("SUBSCRIPTION_RESTORE_CONFLICT", "subscription already exists for this user and group")
	ErrGroupNotSubscriptionType      = infraerrors.BadRequest("GROUP_NOT_SUBSCRIPTION_TYPE", "group is not a subscription type")
	ErrInvalidInput                  = infraerrors.BadRequest("INVALID_INPUT", "at least one of resetDaily, resetWeekly, or resetMonthly must be true")
	ErrDailyLimitExceeded            = infraerrors.TooManyRequests("DAILY_LIMIT_EXCEEDED", "daily usage limit exceeded")
	ErrWeeklyLimitExceeded           = infraerrors.TooManyRequests("WEEKLY_LIMIT_EXCEEDED", "weekly usage limit exceeded")
	ErrMonthlyLimitExceeded          = infraerrors.TooManyRequests("MONTHLY_LIMIT_EXCEEDED", "monthly usage limit exceeded")
	ErrSubscriptionNilInput          = infraerrors.BadRequest("SUBSCRIPTION_NIL_INPUT", "subscription input cannot be nil")
	ErrAdjustWouldExpire             = infraerrors.BadRequest("ADJUST_WOULD_EXPIRE", "adjustment would result in expired subscription (remaining days must be > 0)")
	ErrInvalidSubscriptionExpiry     = infraerrors.BadRequest("INVALID_SUBSCRIPTION_EXPIRES_AT", "subscription expires_at must be a valid timestamp not later than 2099-12-31T23:59:59Z")
	ErrSubscriptionBatchFilterNeeded = infraerrors.BadRequest("SUBSCRIPTION_BATCH_FILTER_REQUIRED", "at least one batch filter must be provided")
)

// SubscriptionService 订阅服务
type SubscriptionService struct {
	groupRepo           GroupRepository
	userSubRepo         UserSubscriptionRepository
	billingCacheService *BillingCacheService
	entClient           *dbent.Client

	userRepo             UserRepository
	settingService       *SettingService
	authCacheInvalidator APIKeyAuthCacheInvalidator
	redeemRepo           RedeemCodeRepository

	// L1 缓存：加速中间件热路径的订阅查询
	subCacheL1         *ristretto.Cache
	subCacheGroup      singleflight.Group
	subCacheTTL        time.Duration
	subCacheJitter     int        // 抖动百分比
	subCacheMu         sync.Mutex // Coordinates invalidation with in-flight cache fills only.
	subCacheGeneration uint64

	maintenanceQueue *SubscriptionMaintenanceQueue
	now              func() time.Time
}

func (s *SubscriptionService) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

type SubscriptionServiceOption func(*SubscriptionService)

func WithSubscriptionConcurrencyDependencies(userRepo UserRepository, settingService *SettingService, authInvalidator APIKeyAuthCacheInvalidator, redeemRepos ...RedeemCodeRepository) SubscriptionServiceOption {
	return func(s *SubscriptionService) {
		s.userRepo = userRepo
		s.settingService = settingService
		s.authCacheInvalidator = authInvalidator
		if len(redeemRepos) > 0 {
			s.redeemRepo = redeemRepos[0]
		}
	}
}

type SubscriptionConcurrencyAdjustmentOption func(*subscriptionConcurrencyAdjustmentConfig)

type subscriptionConcurrencyAdjustmentConfig struct {
	groupIDs []int64
	reason   string
}

func newSubscriptionConcurrencyAdjustmentConfig(opts ...SubscriptionConcurrencyAdjustmentOption) subscriptionConcurrencyAdjustmentConfig {
	cfg := subscriptionConcurrencyAdjustmentConfig{}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

func WithExpiredSubscriptionGroups(groupIDs ...int64) SubscriptionConcurrencyAdjustmentOption {
	return func(cfg *subscriptionConcurrencyAdjustmentConfig) {
		cfg.reason = "expired"
		cfg.groupIDs = append(cfg.groupIDs, groupIDs...)
	}
}

func WithSubscriptionConcurrencySource(groupID int64, reason string) SubscriptionConcurrencyAdjustmentOption {
	return func(cfg *subscriptionConcurrencyAdjustmentConfig) {
		cfg.reason = strings.ToLower(strings.TrimSpace(reason))
		if groupID != 0 {
			cfg.groupIDs = append(cfg.groupIDs, groupID)
		}
	}
}

// NewSubscriptionService 创建订阅服务
func NewSubscriptionService(groupRepo GroupRepository, userSubRepo UserSubscriptionRepository, billingCacheService *BillingCacheService, entClient *dbent.Client, cfg *config.Config, opts ...SubscriptionServiceOption) *SubscriptionService {
	svc := &SubscriptionService{
		groupRepo:           groupRepo,
		userSubRepo:         userSubRepo,
		billingCacheService: billingCacheService,
		entClient:           entClient,
		now:                 time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(svc)
		}
	}
	svc.initSubCache(cfg)
	svc.initMaintenanceQueue(cfg)
	svc.StartSubCacheInvalidationSubscriber(context.Background())
	return svc
}

func (s *SubscriptionService) initMaintenanceQueue(cfg *config.Config) {
	if cfg == nil {
		return
	}
	mc := cfg.SubscriptionMaintenance
	if mc.WorkerCount <= 0 || mc.QueueSize <= 0 {
		return
	}
	s.maintenanceQueue = NewSubscriptionMaintenanceQueue(mc.WorkerCount, mc.QueueSize)
}

// Stop stops the maintenance worker pool.
func (s *SubscriptionService) Stop() {
	if s == nil {
		return
	}
	if s.maintenanceQueue != nil {
		s.maintenanceQueue.Stop()
	}
}

// initSubCache 初始化订阅 L1 缓存
func (s *SubscriptionService) initSubCache(cfg *config.Config) {
	if cfg == nil {
		return
	}
	sc := cfg.SubscriptionCache
	if sc.L1Size <= 0 || sc.L1TTLSeconds <= 0 {
		return
	}
	cache, err := ristretto.NewCache(&ristretto.Config{
		NumCounters: int64(sc.L1Size) * 10,
		MaxCost:     int64(sc.L1Size),
		BufferItems: 64,
	})
	if err != nil {
		log.Printf("Warning: failed to init subscription L1 cache: %v", err)
		return
	}
	s.subCacheL1 = cache
	s.subCacheTTL = time.Duration(sc.L1TTLSeconds) * time.Second
	s.subCacheJitter = sc.JitterPercent
}

// subCacheKey 生成订阅缓存 key（热路径，避免 fmt.Sprintf 开销）
func subCacheKey(userID, groupID int64) string {
	return "sub:" + strconv.FormatInt(userID, 10) + ":" + strconv.FormatInt(groupID, 10)
}

// jitteredTTL 为 TTL 添加抖动，避免集中过期
func (s *SubscriptionService) jitteredTTL(ttl time.Duration) time.Duration {
	if ttl <= 0 || s.subCacheJitter <= 0 {
		return ttl
	}
	pct := s.subCacheJitter
	if pct > 100 {
		pct = 100
	}
	delta := float64(pct) / 100
	factor := 1 - delta + rand.Float64()*(2*delta)
	if factor <= 0 {
		return ttl
	}
	return time.Duration(float64(ttl) * factor)
}

// InvalidateGroupSubscriptions refreshes only users holding active subscriptions
// of the changed original group. Both removed and added target scopes share this key.
func (s *SubscriptionService) InvalidateGroupSubscriptions(ctx context.Context, groupID int64) {
	if s == nil || s.userSubRepo == nil {
		return
	}
	userIDs, err := s.userSubRepo.ListActiveUserIDsByGroupID(ctx, groupID)
	if err != nil {
		log.Printf("[SubscriptionCache] enumerate group subscriptions failed group_id=%d err=%v", groupID, err)
		return
	}
	for _, userID := range userIDs {
		if err := s.invalidateSubscriptionCaches(userID, groupID); err != nil {
			log.Printf("[SubscriptionCache] group invalidation failed user_id=%d group_id=%d err=%v", userID, groupID, err)
		}
		if s.authCacheInvalidator != nil {
			s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
		}
	}
}

// InvalidateSubCache 失效指定用户+分组的订阅 L1 缓存
func (s *SubscriptionService) InvalidateSubCache(userID, groupID int64) {
	s.invalidateSubCacheKeySync(subCacheKey(userID, groupID))
}

// InvalidateSubCacheSync 失效订阅 L1 缓存并等待 Ristretto 删除操作生效。
func (s *SubscriptionService) InvalidateSubCacheSync(userID, groupID int64) {
	s.invalidateSubCacheKeySync(subCacheKey(userID, groupID))
}

func (s *SubscriptionService) invalidateSubCacheKeySync(key string) {
	s.subCacheMu.Lock()
	defer s.subCacheMu.Unlock()
	s.subCacheGeneration++
	s.subCacheGroup.Forget(key)
	// Existing notifications contain userID:groupID; invalidate the same user's
	// qualification list without broadcasting a new cache protocol.
	parts := strings.Split(key, ":")
	userKey := key
	if len(parts) == 3 {
		userKey = parts[0] + ":" + parts[1] + ":candidates"
	}
	s.subCacheGroup.Forget(userKey)
	if s.subCacheL1 != nil {
		s.subCacheL1.Del(key)
		s.subCacheL1.Del(userKey)
		s.subCacheL1.Wait()
	}
}

// StartSubCacheInvalidationSubscriber 启动跨实例订阅 L1 缓存失效订阅。
func (s *SubscriptionService) StartSubCacheInvalidationSubscriber(ctx context.Context) {
	if s.billingCacheService == nil || s.subCacheL1 == nil {
		return
	}
	if err := s.billingCacheService.SubscribeSubscriptionCacheInvalidation(ctx, func(cacheKey string) {
		s.invalidateSubCacheKeySync(cacheKey)
	}); err != nil {
		log.Printf("Warning: failed to start subscription cache invalidation subscriber: %v", err)
	}
}

func (s *SubscriptionService) invalidateSubscriptionCaches(userID, groupID int64) error {
	s.InvalidateSubCacheSync(userID, groupID)
	if s.billingCacheService == nil {
		return nil
	}

	cacheCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.billingCacheService.InvalidateSubscription(cacheCtx, userID, groupID); err != nil {
		return fmt.Errorf("invalidate billing subscription cache: %w", err)
	}
	if err := s.billingCacheService.PublishSubscriptionCacheInvalidation(cacheCtx, subCacheKey(userID, groupID)); err != nil {
		return fmt.Errorf("publish subscription cache invalidation: %w", err)
	}
	return nil
}

func (s *SubscriptionService) invalidateSubscription(ctx context.Context, userID, groupID int64) {
	if err := s.invalidateSubscriptionCaches(userID, groupID); err != nil {
		log.Printf("[SubscriptionCache] Invalidate subscription caches failed: user_id=%d group_id=%d err=%v", userID, groupID, err)
	}
}

func (s *SubscriptionService) RecalculateUserConcurrency(ctx context.Context, userID int64, opts ...SubscriptionConcurrencyAdjustmentOption) error {
	if s == nil || s.userRepo == nil || s.userSubRepo == nil {
		return nil
	}

	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return err
	}

	subs, err := s.userSubRepo.ListActiveByUserID(ctx, userID)
	if err != nil {
		return err
	}

	target := 0
	targetGroupName := ""
	for i := range subs {
		group := subs[i].Group
		if group == nil || group.ID != subs[i].GroupID {
			if s.groupRepo == nil {
				continue
			}
			group, err = s.groupRepo.GetByID(ctx, subs[i].GroupID)
			if err != nil {
				return err
			}
		}
		if group != nil && group.SubscriptionConcurrencyValue() > target {
			target = group.SubscriptionConcurrencyValue()
			targetGroupName = strings.TrimSpace(group.Name)
		}
	}
	if target <= 0 {
		if s.settingService != nil {
			target = s.settingService.GetDefaultConcurrency(ctx)
		}
	}

	delta := target - user.Concurrency
	if delta == 0 {
		return nil
	}
	if err := s.userRepo.UpdateConcurrency(ctx, userID, delta); err != nil {
		return err
	}
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
	}
	s.recordSystemConcurrencyAdjustment(ctx, userID, delta, s.subscriptionConcurrencyAdjustmentNote(ctx, delta, targetGroupName, opts...))
	return nil
}

func (s *SubscriptionService) recalculateUserConcurrencyBestEffort(ctx context.Context, userID int64, opts ...SubscriptionConcurrencyAdjustmentOption) {
	if s == nil || s.userRepo == nil {
		return
	}
	if err := s.RecalculateUserConcurrency(ctx, userID, opts...); err != nil {
		log.Printf("[SubscriptionConcurrency] Recalculate user concurrency failed: user_id=%d err=%v", userID, err)
	}
}

func (s *SubscriptionService) subscriptionConcurrencyAdjustmentNote(ctx context.Context, delta int, targetGroupName string, opts ...SubscriptionConcurrencyAdjustmentOption) string {
	const fallback = "订阅调整"
	if delta > 0 {
		if targetGroupName != "" {
			return "订阅: " + targetGroupName
		}
		return fallback
	}

	cfg := newSubscriptionConcurrencyAdjustmentConfig(opts...)
	if len(cfg.groupIDs) == 0 || cfg.reason == "" {
		return fallback
	}

	suffix := ""
	switch cfg.reason {
	case "expired":
		suffix = "订阅到期"
	case "revoked":
		suffix = "订阅撤销"
	case "shortened":
		suffix = "订阅缩短"
	default:
		return fallback
	}

	name := s.subscriptionConcurrencySourceGroupName(ctx, cfg.groupIDs)
	if name == "" {
		return fallback
	}
	return suffix + ": " + name
}

func (s *SubscriptionService) subscriptionConcurrencySourceGroupName(ctx context.Context, groupIDs []int64) string {
	if s == nil || s.groupRepo == nil {
		return ""
	}
	bestConcurrency := -1
	bestName := ""
	seen := make(map[int64]struct{}, len(groupIDs))
	for _, groupID := range groupIDs {
		if groupID == 0 {
			continue
		}
		if _, ok := seen[groupID]; ok {
			continue
		}
		seen[groupID] = struct{}{}
		group, err := s.groupRepo.GetByID(ctx, groupID)
		if err != nil {
			log.Printf("[SubscriptionConcurrency] Load source group failed: group_id=%d err=%v", groupID, err)
			continue
		}
		if group == nil || strings.TrimSpace(group.Name) == "" {
			continue
		}
		if group.SubscriptionConcurrencyValue() > bestConcurrency {
			bestConcurrency = group.SubscriptionConcurrencyValue()
			bestName = strings.TrimSpace(group.Name)
		}
	}
	return bestName
}

func (s *SubscriptionService) recordSystemConcurrencyAdjustment(ctx context.Context, userID int64, delta int, note string) {
	if s == nil || s.redeemRepo == nil || delta == 0 {
		return
	}
	now := time.Now()
	usedBy := userID
	code := "SC-" + strconv.FormatInt(userID, 36) + "-" + strconv.FormatInt(now.UnixNano(), 36)
	if err := s.redeemRepo.Create(ctx, &RedeemCode{
		Code:   code,
		Type:   AdjustmentTypeSystemConcurrency,
		Value:  float64(delta),
		Status: StatusUsed,
		UsedBy: &usedBy,
		UsedAt: &now,
		Notes:  note,
	}); err != nil {
		log.Printf("[SubscriptionConcurrency] Record system concurrency adjustment failed: user_id=%d delta=%d err=%v", userID, delta, err)
	}
}

const subscriptionDurationAdjustmentSchema = "subscription_duration_adjustment/v1"

// subscriptionDurationAdjustmentNote records administrator-originated subscription expiry changes.
type subscriptionDurationAdjustmentNote struct {
	Schema            string    `json:"schema"`
	Event             string    `json:"event"`
	Source            string    `json:"source"`
	GroupID           int64     `json:"group_id"`
	AdjustedDays      float64   `json:"adjusted_days"`
	PreviousExpiresAt time.Time `json:"previous_expires_at"`
	NewExpiresAt      time.Time `json:"new_expires_at"`
	OccurredAt        time.Time `json:"occurred_at"`
}

func (s *SubscriptionService) recordAdminSubscriptionDurationAdjustment(ctx context.Context, sub *UserSubscription, adjustedDays float64, previousExpiresAt, newExpiresAt time.Time) {
	if s == nil || s.redeemRepo == nil || sub == nil || adjustedDays == 0 {
		return
	}
	now := time.Now()
	usedBy := sub.UserID
	groupID := sub.GroupID
	redeemType := RedeemTypeSubscription
	if adjustedDays < 0 {
		redeemType = RedeemTypeSubscriptionDeduct
	}
	note := subscriptionDurationAdjustmentNote{
		Schema:            subscriptionDurationAdjustmentSchema,
		Event:             "admin_adjustment",
		Source:            "admin",
		GroupID:           groupID,
		AdjustedDays:      adjustedDays,
		PreviousExpiresAt: previousExpiresAt.UTC(),
		NewExpiresAt:      newExpiresAt.UTC(),
		OccurredAt:        now.UTC(),
	}
	payload, err := json.Marshal(note)
	if err != nil {
		log.Printf("[Subscription] Marshal admin subscription duration adjustment note failed: subscription_id=%d user_id=%d adjusted_days=%f err=%v", sub.ID, sub.UserID, adjustedDays, err)
		return
	}
	code := "AS-" + strconv.FormatInt(sub.UserID, 36) + "-" + strconv.FormatInt(now.UnixNano(), 36)
	if err := s.redeemRepo.Create(ctx, &RedeemCode{
		Code:    code,
		Type:    redeemType,
		Value:   adjustedDays,
		Status:  StatusUsed,
		UsedBy:  &usedBy,
		UsedAt:  &now,
		Notes:   string(payload),
		GroupID: &groupID,
	}); err != nil {
		log.Printf("[Subscription] Record admin subscription duration adjustment failed: subscription_id=%d user_id=%d adjusted_days=%f err=%v", sub.ID, sub.UserID, adjustedDays, err)
	}
}

func (s *SubscriptionService) recordAdminSubscriptionAssignment(ctx context.Context, sub *UserSubscription) {
	if sub == nil || sub.StartsAt.IsZero() || sub.ExpiresAt.IsZero() || !sub.ExpiresAt.After(sub.StartsAt) {
		return
	}
	adjustedDays := sub.ExpiresAt.Sub(sub.StartsAt).Hours() / 24
	s.recordAdminSubscriptionDurationAdjustment(ctx, sub, adjustedDays, sub.StartsAt, sub.ExpiresAt)
}

func (s *SubscriptionService) recordAdminSubscriptionRevocation(ctx context.Context, sub *UserSubscription, revokedAt time.Time) {
	if sub == nil || sub.ExpiresAt.IsZero() || revokedAt.IsZero() || !sub.ExpiresAt.After(revokedAt) {
		return
	}
	adjustedDays := revokedAt.Sub(sub.ExpiresAt).Hours() / 24
	s.recordAdminSubscriptionDurationAdjustment(ctx, sub, adjustedDays, sub.ExpiresAt, revokedAt)
}

func (s *SubscriptionService) recalculateSubscriptionTargets(ctx context.Context, targets map[subscriptionCacheTarget]struct{}) error {
	if len(targets) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(targets))
	var errs []error
	for target := range targets {
		if _, ok := seen[target.UserID]; ok {
			continue
		}
		seen[target.UserID] = struct{}{}
		if err := s.RecalculateUserConcurrency(ctx, target.UserID); err != nil {
			log.Printf("[SubscriptionConcurrency] Recalculate user concurrency failed: user_id=%d err=%v", target.UserID, err)
			errs = append(errs, fmt.Errorf("user %d: %w", target.UserID, err))
		}
	}
	return errors.Join(errs...)
}

// AssignSubscriptionInput 分配订阅输入
type AssignSubscriptionInput struct {
	UserID       int64
	GroupID      int64
	ValidityDays int
	AssignedBy   int64
	Notes        string
}

// AssignSubscription 分配订阅给用户（不允许重复分配）
func (s *SubscriptionService) AssignSubscription(ctx context.Context, input *AssignSubscriptionInput) (*UserSubscription, error) {
	if input == nil {
		return nil, ErrSubscriptionNilInput
	}
	sub, _, err := s.assignSubscriptionWithReuse(ctx, input)
	if err != nil {
		return nil, err
	}
	s.recalculateUserConcurrencyBestEffort(ctx, input.UserID)
	return sub, nil
}

// AssignOrExtendSubscription 分配或续期订阅（用于兑换码等场景）
// 如果用户已有同分组的订阅：
//   - 未过期：从当前过期时间累加天数
//   - 已过期：从当前时间开始计算新的过期时间，并激活订阅
//
// 如果没有订阅：创建新订阅
func (s *SubscriptionService) AssignOrExtendSubscription(ctx context.Context, input *AssignSubscriptionInput) (*UserSubscription, bool, error) {
	return s.assignOrExtendSubscription(ctx, input, false)
}

func (s *SubscriptionService) assignOrExtendSubscription(ctx context.Context, input *AssignSubscriptionInput, deferCacheInvalidation bool) (*UserSubscription, bool, error) {
	if input == nil {
		return nil, false, ErrSubscriptionNilInput
	}
	operationAt := s.currentTime()
	// 检查分组是否存在且为订阅类型
	group, err := s.groupRepo.GetByID(ctx, input.GroupID)
	if err != nil {
		return nil, false, fmt.Errorf("group not found: %w", err)
	}
	if !group.IsSubscriptionType() {
		return nil, false, ErrGroupNotSubscriptionType
	}

	validityDays := input.ValidityDays
	if validityDays <= 0 {
		validityDays = 30
	}
	if validityDays > MaxValidityDays {
		validityDays = MaxValidityDays
	}

	// 外部事务内的初始查询使用行锁；无事务时先做普通查询，
	// 续期 helper 会在自己的事务内按 ID 重新加锁读取最新行。
	execCtx := ctx
	var existingSub *UserSubscription
	if dbent.TxFromContext(execCtx) != nil {
		existingSub, err = s.userSubRepo.GetByUserIDAndGroupIDForUpdate(execCtx, input.UserID, input.GroupID)
	} else {
		existingSub, err = s.userSubRepo.GetByUserIDAndGroupID(execCtx, input.UserID, input.GroupID)
	}
	if err != nil {
		if !errors.Is(err, ErrSubscriptionNotFound) {
			return nil, false, err
		}
		existingSub = nil
	}

	// 已有订阅，执行续期；外部事务会被复用，无外部事务时由 helper 管理事务。
	if existingSub != nil {
		if err := s.updateExistingSubscriptionTerm(execCtx, existingSub.ID, group, validityDays, input.Notes, false, operationAt); err != nil {
			return nil, false, err
		}

		// 失效订阅缓存
		s.maybeInvalidateAssignmentCaches(ctx, input.UserID, input.GroupID, deferCacheInvalidation)
		s.recalculateUserConcurrencyBestEffort(ctx, input.UserID)

		// 返回更新后的订阅
		sub, err := s.userSubRepo.GetByID(execCtx, existingSub.ID)
		return sub, true, err // true 表示是续期
	}

	// 没有订阅，创建新订阅；支付履约/兑换路径传入的外部事务保持原子性。
	sub, err := s.createSubscription(execCtx, input, group, operationAt)
	if err != nil {
		return nil, false, err
	}

	// 失效订阅缓存
	s.maybeInvalidateAssignmentCaches(ctx, input.UserID, input.GroupID, deferCacheInvalidation)
	s.recalculateUserConcurrencyBestEffort(ctx, input.UserID)

	return sub, false, nil // false 表示是新建
}

func (s *SubscriptionService) maybeInvalidateAssignmentCaches(ctx context.Context, userID, groupID int64, deferred bool) {
	// Outer transaction owners (payment fulfillment and redeem) perform a
	// synchronous invalidation after commit. Invalidating inside their
	// transactions can reload the pre-commit subscription into cache.
	if deferred {
		return
	}
	s.invalidateSubscription(ctx, userID, groupID)
}

func (s *SubscriptionService) withSubscriptionUpdateTx(ctx context.Context, update func(context.Context) error) error {
	if dbent.TxFromContext(ctx) != nil || s.entClient == nil {
		return update(ctx)
	}

	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin subscription update transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	execCtx := dbent.NewTxContext(ctx, tx)
	if err := update(execCtx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit subscription update transaction: %w", err)
	}
	committed = true
	return nil
}

func (s *SubscriptionService) updateExistingSubscriptionTerm(
	ctx context.Context,
	subscriptionID int64,
	group *Group,
	validityDays int,
	notes string,
	assignmentSemantics bool,
	operationAt time.Time,
) error {
	return s.withSubscriptionUpdateTx(ctx, func(execCtx context.Context) error {
		existingSub, err := s.userSubRepo.GetByIDForUpdate(execCtx, subscriptionID)
		if err != nil {
			return fmt.Errorf("lock subscription for renewal: %w", err)
		}
		existingSub.Group = group
		if assignmentSemantics && existingSub.Status == SubscriptionStatusSuspended {
			return nil
		}

		now := operationAt
		isExpired := !existingSub.ExpiresAt.After(now)
		if assignmentSemantics {
			isExpired = existingSub.Status == SubscriptionStatusExpired ||
				(existingSub.Status != SubscriptionStatusSuspended && !existingSub.ExpiresAt.After(now))
		}
		newExpiresAt := existingSub.ExpiresAt.AddDate(0, 0, validityDays)
		if isExpired {
			newExpiresAt = now.AddDate(0, 0, validityDays)
		}
		if newExpiresAt.After(MaxExpiresAt) {
			newExpiresAt = MaxExpiresAt
		}
		if assignmentSemantics && strings.TrimSpace(existingSub.Notes) == strings.TrimSpace(notes) {
			notes = ""
		}

		if isExpired {
			renewed := renewedSubscriptionTerm(existingSub, notes, now, newExpiresAt)
			if err := s.userSubRepo.Update(execCtx, renewed); err != nil {
				return fmt.Errorf("renew expired subscription: %w", err)
			}
			return nil
		}

		// 未到期续费只延长到期时间/恢复状态/追加备注，不重置用量窗口。
		if err := s.userSubRepo.ExtendExpiry(execCtx, existingSub.ID, newExpiresAt); err != nil {
			return fmt.Errorf("extend subscription: %w", err)
		}
		if existingSub.Status != SubscriptionStatusActive {
			if err := s.userSubRepo.UpdateStatus(execCtx, existingSub.ID, SubscriptionStatusActive); err != nil {
				return fmt.Errorf("update subscription status: %w", err)
			}
		}
		if notes != "" {
			if err := s.userSubRepo.UpdateNotes(execCtx, existingSub.ID, appendSubscriptionNotes(existingSub.Notes, notes)); err != nil {
				return fmt.Errorf("update subscription notes: %w", err)
			}
		}
		return nil
	})
}

func renewedSubscriptionTerm(existingSub *UserSubscription, notes string, startsAt, expiresAt time.Time) *UserSubscription {
	renewed := *existingSub
	dailyWindowStart, weeklyWindowStart, monthlyWindowStart := subscriptionWindowStarts(existingSub.Group, startsAt)
	renewed.StartsAt = startsAt
	renewed.ExpiresAt = expiresAt
	renewed.Status = SubscriptionStatusActive
	renewed.DailyWindowStart = &dailyWindowStart
	renewed.WeeklyWindowStart = &weeklyWindowStart
	renewed.MonthlyWindowStart = &monthlyWindowStart
	renewed.DailyUsageUSD = 0
	renewed.WeeklyUsageUSD = 0
	renewed.MonthlyUsageUSD = 0
	renewed.Notes = appendSubscriptionNotes(existingSub.Notes, notes)
	return &renewed
}

func appendSubscriptionNotes(existingNotes, newNotes string) string {
	if newNotes == "" {
		return existingNotes
	}
	if existingNotes == "" {
		return newNotes
	}
	return existingNotes + "\n" + newNotes
}

// createSubscription 创建新订阅（内部方法）
func (s *SubscriptionService) createSubscription(ctx context.Context, input *AssignSubscriptionInput, group *Group, now time.Time) (*UserSubscription, error) {
	if input == nil {
		return nil, ErrSubscriptionNilInput
	}
	validityDays := input.ValidityDays
	if validityDays <= 0 {
		validityDays = 30
	}
	if validityDays > MaxValidityDays {
		validityDays = MaxValidityDays
	}

	expiresAt := now.AddDate(0, 0, validityDays)
	if expiresAt.After(MaxExpiresAt) {
		expiresAt = MaxExpiresAt
	}

	sub := &UserSubscription{
		UserID:     input.UserID,
		GroupID:    input.GroupID,
		StartsAt:   now,
		ExpiresAt:  expiresAt,
		Status:     SubscriptionStatusActive,
		AssignedAt: now,
		Notes:      input.Notes,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if group != nil && group.SubscriptionResetType() == domain.SubscriptionResetTypePurchase {
		dailyWindowStart, weeklyWindowStart, monthlyWindowStart := subscriptionWindowStarts(group, now)
		sub.DailyWindowStart = &dailyWindowStart
		sub.WeeklyWindowStart = &weeklyWindowStart
		sub.MonthlyWindowStart = &monthlyWindowStart
	}
	// 只有当 AssignedBy > 0 时才设置（0 表示系统分配，如兑换码）
	if input.AssignedBy > 0 {
		sub.AssignedBy = &input.AssignedBy
	}

	if err := s.userSubRepo.Create(ctx, sub); err != nil {
		return nil, err
	}

	// 重新获取完整订阅信息（包含关联）
	return s.userSubRepo.GetByID(ctx, sub.ID)
}

// BulkAssignSubscriptionInput 批量分配订阅输入
type BulkAssignSubscriptionInput struct {
	UserIDs      []int64
	GroupID      int64
	ValidityDays int
	AssignedBy   int64
	Notes        string
}

// BulkAssignResult 批量分配结果
type BulkAssignResult struct {
	SuccessCount  int
	CreatedCount  int
	ReusedCount   int
	FailedCount   int
	Subscriptions []UserSubscription
	Errors        []string
	Statuses      map[int64]string
}

// BulkAssignSubscription 批量分配订阅
func (s *SubscriptionService) BulkAssignSubscription(ctx context.Context, input *BulkAssignSubscriptionInput) (*BulkAssignResult, error) {
	if input == nil {
		return nil, ErrSubscriptionNilInput
	}
	result := &BulkAssignResult{
		Subscriptions: make([]UserSubscription, 0),
		Errors:        make([]string, 0),
		Statuses:      make(map[int64]string),
	}

	for _, userID := range input.UserIDs {
		sub, reused, err := s.assignSubscriptionWithReuse(ctx, &AssignSubscriptionInput{
			UserID:       userID,
			GroupID:      input.GroupID,
			ValidityDays: input.ValidityDays,
			AssignedBy:   input.AssignedBy,
			Notes:        input.Notes,
		})
		if err != nil {
			result.FailedCount++
			result.Errors = append(result.Errors, fmt.Sprintf("user %d: %v", userID, err))
			result.Statuses[userID] = "failed"
		} else {
			s.recalculateUserConcurrencyBestEffort(ctx, userID)
			result.SuccessCount++
			result.Subscriptions = append(result.Subscriptions, *sub)
			if reused {
				result.ReusedCount++
				result.Statuses[userID] = "reused"
			} else {
				result.CreatedCount++
				result.Statuses[userID] = "created"
			}
		}
	}

	return result, nil
}

func (s *SubscriptionService) assignSubscriptionWithReuse(ctx context.Context, input *AssignSubscriptionInput) (*UserSubscription, bool, error) {
	if input == nil {
		return nil, false, ErrSubscriptionNilInput
	}
	operationAt := s.currentTime()
	// 检查分组是否存在且为订阅类型
	group, err := s.groupRepo.GetByID(ctx, input.GroupID)
	if err != nil {
		return nil, false, fmt.Errorf("group not found: %w", err)
	}
	if !group.IsSubscriptionType() {
		return nil, false, ErrGroupNotSubscriptionType
	}

	// 检查是否已存在订阅；若已存在，则按幂等成功返回现有订阅
	exists, err := s.userSubRepo.ExistsByUserIDAndGroupID(ctx, input.UserID, input.GroupID)
	if err != nil {
		return nil, false, err
	}
	if exists {
		sub, getErr := s.userSubRepo.GetByUserIDAndGroupID(ctx, input.UserID, input.GroupID)
		if getErr != nil {
			return nil, false, getErr
		}
		if sub.Status == SubscriptionStatusExpired ||
			(sub.Status != SubscriptionStatusSuspended && !sub.ExpiresAt.After(operationAt)) {
			validityDays := normalizeAssignValidityDays(input.ValidityDays)
			if err := s.updateExistingSubscriptionTerm(ctx, sub.ID, group, validityDays, input.Notes, true, operationAt); err != nil {
				return nil, false, err
			}
			s.maybeInvalidateAssignmentCaches(ctx, input.UserID, input.GroupID, false)
			renewed, getErr := s.userSubRepo.GetByID(ctx, sub.ID)
			return renewed, true, getErr
		}
		if conflictReason, conflict := detectAssignSemanticConflict(sub, input); conflict {
			return nil, false, ErrSubscriptionAssignConflict.WithMetadata(map[string]string{
				"conflict_reason": conflictReason,
			})
		}
		return sub, true, nil
	}

	sub, err := s.createSubscription(ctx, input, group, operationAt)
	if err != nil {
		if errors.Is(err, ErrSubscriptionAlreadyExists) {
			existing, getErr := s.userSubRepo.GetByUserIDAndGroupID(ctx, input.UserID, input.GroupID)
			if getErr != nil {
				return nil, false, err
			}
			if conflictReason, conflict := detectAssignSemanticConflict(existing, input); conflict {
				return nil, false, ErrSubscriptionAssignConflict.WithMetadata(map[string]string{
					"conflict_reason": conflictReason,
				})
			}
			return existing, true, nil
		}
		return nil, false, err
	}

	s.recordAdminSubscriptionAssignment(ctx, sub)

	// 失效订阅缓存
	s.invalidateSubscription(ctx, input.UserID, input.GroupID)

	return sub, false, nil
}

func detectAssignSemanticConflict(existing *UserSubscription, input *AssignSubscriptionInput) (string, bool) {
	if existing == nil || input == nil {
		return "", false
	}

	normalizedDays := normalizeAssignValidityDays(input.ValidityDays)
	if !existing.StartsAt.IsZero() {
		expectedExpiresAt := existing.StartsAt.AddDate(0, 0, normalizedDays)
		if expectedExpiresAt.After(MaxExpiresAt) {
			expectedExpiresAt = MaxExpiresAt
		}
		if !existing.ExpiresAt.Equal(expectedExpiresAt) {
			return "validity_days_mismatch", true
		}
	}

	existingNotes := strings.TrimSpace(existing.Notes)
	inputNotes := strings.TrimSpace(input.Notes)
	if existingNotes != inputNotes {
		return "notes_mismatch", true
	}

	return "", false
}

func normalizeAssignValidityDays(days int) int {
	if days <= 0 {
		days = 30
	}
	if days > MaxValidityDays {
		days = MaxValidityDays
	}
	return days
}

// ExpireSubscriptionNow 将订阅到期时间扣减到当前时刻，并标记为 expired。
func (s *SubscriptionService) ExpireSubscriptionNow(ctx context.Context, subscriptionID int64) (*UserSubscription, error) {
	sub, err := s.userSubRepo.GetByID(ctx, subscriptionID)
	if err != nil {
		return nil, ErrSubscriptionNotFound
	}

	now := time.Now()
	if err := s.userSubRepo.ExtendExpiry(ctx, subscriptionID, now); err != nil {
		return nil, err
	}
	if sub.Status != SubscriptionStatusSuspended && sub.Status != SubscriptionStatusExpired {
		if err := s.userSubRepo.UpdateStatus(ctx, subscriptionID, SubscriptionStatusExpired); err != nil {
			return nil, err
		}
	}

	// 失效订阅缓存
	s.invalidateSubscription(ctx, sub.UserID, sub.GroupID)
	s.recalculateUserConcurrencyBestEffort(ctx, sub.UserID, WithSubscriptionConcurrencySource(sub.GroupID, "expired"))

	return s.userSubRepo.GetByID(ctx, subscriptionID)
}

// RevokeSubscription 撤销订阅
func (s *SubscriptionService) RevokeSubscription(ctx context.Context, subscriptionID int64) error {
	// 先获取订阅信息用于失效缓存
	sub, err := s.userSubRepo.GetByID(ctx, subscriptionID)
	if err != nil {
		return err
	}

	revokedAt := time.Now()
	if err := s.userSubRepo.Delete(ctx, subscriptionID); err != nil {
		return err
	}
	s.recordAdminSubscriptionRevocation(ctx, sub, revokedAt)

	if err := s.invalidateSubscriptionCaches(sub.UserID, sub.GroupID); err != nil {
		return err
	}
	s.recalculateUserConcurrencyBestEffort(ctx, sub.UserID, WithSubscriptionConcurrencySource(sub.GroupID, "revoked"))
	return nil
}

// RestoreSubscription 恢复已撤销订阅
func (s *SubscriptionService) RestoreSubscription(ctx context.Context, subscriptionID int64) (*UserSubscription, error) {
	sub, err := s.userSubRepo.GetByIDIncludeDeleted(ctx, subscriptionID)
	if err != nil {
		return nil, err
	}
	if sub.DeletedAt == nil {
		return nil, ErrSubscriptionNotRevoked
	}

	exists, err := s.userSubRepo.ExistsActiveByUserIDAndGroupID(ctx, sub.UserID, sub.GroupID)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, ErrSubscriptionRestoreConflict
	}

	restoredStatus := sub.Status
	now := time.Now()
	if restoredStatus == SubscriptionStatusActive && !sub.ExpiresAt.After(now) {
		restoredStatus = SubscriptionStatusExpired
	}

	restored, err := s.userSubRepo.Restore(ctx, subscriptionID, restoredStatus)
	if err != nil {
		return nil, err
	}

	if err := s.invalidateSubscriptionCaches(restored.UserID, restored.GroupID); err != nil {
		return nil, err
	}
	return restored, nil
}

// ExtendSubscription 调整订阅时长（正数延长，负数缩短）
func (s *SubscriptionService) ExtendSubscription(ctx context.Context, subscriptionID int64, days int) (*UserSubscription, error) {
	var previousExpiresAt, newExpiresAt time.Time
	err := s.withSubscriptionUpdateTx(ctx, func(txCtx context.Context) error {
		// Lock the row before reading its expiry. Without this lock, concurrent
		// adjustments can both calculate from the same stale expiry and lose one
		// of the updates when they write the absolute timestamp.
		sub, err := s.userSubRepo.GetByIDForUpdate(txCtx, subscriptionID)
		if err != nil {
			return ErrSubscriptionNotFound
		}

		// 限制调整天数范围
		if days > MaxValidityDays {
			days = MaxValidityDays
		}
		if days < -MaxValidityDays {
			days = -MaxValidityDays
		}

		now := time.Now()
		if s.now != nil {
			now = s.now()
		}
		isExpired := !sub.ExpiresAt.After(now)

		// 如果订阅已过期，不允许负向调整
		if isExpired && days < 0 {
			return infraerrors.BadRequest("CANNOT_SHORTEN_EXPIRED", "cannot shorten an expired subscription")
		}

		// 计算新的过期时间，并保留行锁内的快照用于调整记录。
		previousExpiresAt = sub.ExpiresAt
		if isExpired {
			// 已过期：从当前时间开始增加天数
			newExpiresAt = now.AddDate(0, 0, days)
		} else {
			// 未过期：从原过期时间增加/减少天数
			newExpiresAt = sub.ExpiresAt.AddDate(0, 0, days)
		}

		if newExpiresAt.After(MaxExpiresAt) {
			newExpiresAt = MaxExpiresAt
		}

		// 检查新的过期时间必须大于当前时间
		if !newExpiresAt.After(now) {
			return ErrAdjustWouldExpire
		}

		if err := s.userSubRepo.ExtendExpiry(txCtx, subscriptionID, newExpiresAt); err != nil {
			return err
		}

		// 如果订阅已过期，恢复为active状态
		if sub.Status == SubscriptionStatusExpired {
			if err := s.userSubRepo.UpdateStatus(txCtx, subscriptionID, SubscriptionStatusActive); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sub, err := s.userSubRepo.GetByID(ctx, subscriptionID)
	if err != nil {
		return nil, err
	}
	s.recordAdminSubscriptionDurationAdjustment(ctx, sub, float64(days), previousExpiresAt, newExpiresAt)

	// 失效订阅缓存
	s.invalidateSubscription(ctx, sub.UserID, sub.GroupID)
	s.recalculateUserConcurrencyBestEffort(ctx, sub.UserID)

	return sub, nil
}

// SetSubscriptionExpiry directly updates a subscription expiry timestamp.
func (s *SubscriptionService) SetSubscriptionExpiry(ctx context.Context, subscriptionID int64, expiresAt time.Time) (*UserSubscription, error) {
	if expiresAt.IsZero() || expiresAt.After(MaxExpiresAt) {
		return nil, ErrInvalidSubscriptionExpiry
	}

	sub, err := s.userSubRepo.GetByID(ctx, subscriptionID)
	if err != nil {
		return nil, ErrSubscriptionNotFound
	}

	expiresAt = expiresAt.UTC()
	previousExpiresAt := sub.ExpiresAt
	if err := s.userSubRepo.ExtendExpiry(ctx, subscriptionID, expiresAt); err != nil {
		return nil, err
	}

	targetStatus := SubscriptionStatusExpired
	if expiresAt.After(time.Now()) {
		targetStatus = SubscriptionStatusActive
	}
	desiredStatus := desiredSubscriptionStatusAfterExpiryUpdate(sub.Status, targetStatus)
	if sub.Status != desiredStatus {
		if err := s.userSubRepo.UpdateStatus(ctx, subscriptionID, desiredStatus); err != nil {
			return nil, err
		}
	}

	adjustedDays := expiresAt.Sub(previousExpiresAt).Hours() / 24
	s.recordAdminSubscriptionDurationAdjustment(ctx, sub, adjustedDays, previousExpiresAt, expiresAt)

	s.invalidateSubscription(ctx, sub.UserID, sub.GroupID)
	s.recalculateUserConcurrencyBestEffort(ctx, sub.UserID)

	return s.userSubRepo.GetByID(ctx, subscriptionID)
}

// SubscriptionBatchFilter describes the current list filter selection for batch operations.
type SubscriptionBatchFilter struct {
	UserID   *int64
	GroupID  *int64
	Status   string
	Platform string
}

func (f SubscriptionBatchFilter) normalized() SubscriptionBatchFilter {
	f.Status = strings.TrimSpace(strings.ToLower(f.Status))
	f.Platform = strings.TrimSpace(strings.ToLower(f.Platform))
	return f
}

func (f SubscriptionBatchFilter) HasCriteria() bool {
	return f.UserID != nil || f.GroupID != nil || strings.TrimSpace(f.Status) != "" || strings.TrimSpace(f.Platform) != ""
}

// BulkSetSubscriptionExpiryResult 表示按当前筛选结果统一设置订阅到期时间的结果。
type BulkSetSubscriptionExpiryResult struct {
	ExpiresAt    time.Time
	Status       string
	UpdatedCount int
}

// BulkRevokeSubscriptionsResult 表示按当前筛选结果批量删除订阅的结果。
type BulkRevokeSubscriptionsResult struct {
	DeletedCount int
}

type subscriptionCacheTarget struct {
	UserID  int64
	GroupID int64
}

func (s *SubscriptionService) listAllFilteredSubscriptions(ctx context.Context, filter SubscriptionBatchFilter) ([]UserSubscription, error) {
	filter = filter.normalized()
	if !filter.HasCriteria() {
		return nil, ErrSubscriptionBatchFilterNeeded
	}

	const pageSize = 100
	page := 1
	allSubs := make([]UserSubscription, 0)
	for {
		subs, pag, err := s.List(ctx, page, pageSize, filter.UserID, filter.GroupID, filter.Status, filter.Platform, "created_at", "desc")
		if err != nil {
			return nil, err
		}
		allSubs = append(allSubs, subs...)
		if pag == nil || page >= pag.Pages {
			break
		}
		page++
	}
	// Batch lifecycle updates share settlement's ascending subscription lock order.
	sort.Slice(allSubs, func(i, j int) bool { return allSubs[i].ID < allSubs[j].ID })
	return allSubs, nil
}

func desiredSubscriptionStatusAfterExpiryUpdate(currentStatus, targetStatus string) string {
	if currentStatus == SubscriptionStatusSuspended {
		return SubscriptionStatusSuspended
	}
	return targetStatus
}

func (s *SubscriptionService) invalidateSubscriptionTargets(targets map[subscriptionCacheTarget]struct{}) {
	if len(targets) == 0 {
		return
	}

	for target := range targets {
		if err := s.invalidateSubscriptionCaches(target.UserID, target.GroupID); err != nil {
			log.Printf("[SubscriptionCache] Invalidate subscription caches failed: user_id=%d group_id=%d err=%v", target.UserID, target.GroupID, err)
		}
	}
}

// SetFilteredSubscriptionsExpiry 将当前筛选结果中的所有订阅统一设置为相同到期时间。
func (s *SubscriptionService) SetFilteredSubscriptionsExpiry(ctx context.Context, filter SubscriptionBatchFilter, expiresAt time.Time) (*BulkSetSubscriptionExpiryResult, error) {
	if expiresAt.IsZero() || expiresAt.After(MaxExpiresAt) {
		return nil, ErrInvalidSubscriptionExpiry
	}

	allSubs, err := s.listAllFilteredSubscriptions(ctx, filter)
	if err != nil {
		return nil, err
	}

	targetStatus := SubscriptionStatusExpired
	if expiresAt.After(time.Now()) {
		targetStatus = SubscriptionStatusActive
	}
	result := &BulkSetSubscriptionExpiryResult{
		ExpiresAt:    expiresAt,
		Status:       targetStatus,
		UpdatedCount: 0,
	}
	if len(allSubs) == 0 {
		return result, nil
	}

	execCtx := ctx
	var tx *dbent.Tx
	if s.entClient != nil {
		tx, err = s.entClient.Tx(ctx)
		if err != nil {
			return nil, fmt.Errorf("begin transaction: %w", err)
		}
		execCtx = dbent.NewTxContext(ctx, tx)
	}
	committed := false
	defer func() {
		if tx != nil && !committed {
			_ = tx.Rollback()
		}
	}()

	targets := make(map[subscriptionCacheTarget]struct{}, len(allSubs))
	for i := range allSubs {
		sub := allSubs[i]
		if err := s.userSubRepo.ExtendExpiry(execCtx, sub.ID, expiresAt); err != nil {
			return nil, err
		}
		desiredStatus := desiredSubscriptionStatusAfterExpiryUpdate(sub.Status, targetStatus)
		if sub.Status != desiredStatus {
			if err := s.userSubRepo.UpdateStatus(execCtx, sub.ID, desiredStatus); err != nil {
				return nil, err
			}
		}
		targets[subscriptionCacheTarget{UserID: sub.UserID, GroupID: sub.GroupID}] = struct{}{}
		result.UpdatedCount++
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit transaction: %w", err)
		}
		committed = true
	}

	s.invalidateSubscriptionTargets(targets)
	if err := s.recalculateSubscriptionTargets(ctx, targets); err != nil {
		return nil, err
	}
	return result, nil
}

// RevokeFilteredSubscriptions 删除当前筛选结果中的所有订阅。
func (s *SubscriptionService) RevokeFilteredSubscriptions(ctx context.Context, filter SubscriptionBatchFilter) (*BulkRevokeSubscriptionsResult, error) {
	allSubs, err := s.listAllFilteredSubscriptions(ctx, filter)
	if err != nil {
		return nil, err
	}

	result := &BulkRevokeSubscriptionsResult{DeletedCount: 0}
	if len(allSubs) == 0 {
		return result, nil
	}

	execCtx := ctx
	var tx *dbent.Tx
	if s.entClient != nil {
		tx, err = s.entClient.Tx(ctx)
		if err != nil {
			return nil, fmt.Errorf("begin transaction: %w", err)
		}
		execCtx = dbent.NewTxContext(ctx, tx)
	}
	committed := false
	defer func() {
		if tx != nil && !committed {
			_ = tx.Rollback()
		}
	}()

	targets := make(map[subscriptionCacheTarget]struct{}, len(allSubs))
	revokedAt := time.Now()
	for i := range allSubs {
		sub := allSubs[i]
		if err := s.userSubRepo.Delete(execCtx, sub.ID); err != nil {
			return nil, err
		}
		s.recordAdminSubscriptionRevocation(execCtx, &sub, revokedAt)
		targets[subscriptionCacheTarget{UserID: sub.UserID, GroupID: sub.GroupID}] = struct{}{}
		result.DeletedCount++
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit transaction: %w", err)
		}
		committed = true
	}

	s.invalidateSubscriptionTargets(targets)
	if err := s.recalculateSubscriptionTargets(ctx, targets); err != nil {
		return nil, err
	}
	return result, nil
}

// GetByID 根据ID获取订阅
func (s *SubscriptionService) GetByID(ctx context.Context, id int64) (*UserSubscription, error) {
	sub, err := s.userSubRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if sub != nil {
		if err := HydrateSubscriptionUsableGroups(ctx, s.groupRepo, sub.Group); err != nil {
			return nil, err
		}
	}
	return sub, nil
}

// GetActiveSubscription 获取用户对特定分组的有效订阅
// 使用 L1 缓存 + singleflight 加速中间件热路径。
// 返回缓存对象的浅拷贝，调用方可安全修改字段而不会污染缓存或触发 data race。
func (s *SubscriptionService) GetActiveSubscription(ctx context.Context, userID, groupID int64) (*UserSubscription, error) {
	key := subCacheKey(userID, groupID)

	// L1 缓存命中：返回浅拷贝
	if s.subCacheL1 != nil {
		if v, ok := s.subCacheL1.Get(key); ok {
			if sub, ok := v.(*UserSubscription); ok {
				cp := *sub
				return &cp, nil
			}
		}
	}

	// singleflight 防止并发击穿
	value, err, _ := s.subCacheGroup.Do(key, func() (any, error) {
		sub, err := s.userSubRepo.GetActiveByUserIDAndGroupID(ctx, userID, groupID)
		if err != nil {
			return nil, err // 直接透传 repo 已翻译的错误（NotFound → ErrSubscriptionNotFound，其他错误原样返回）
		}
		// 写入 L1 缓存
		if s.subCacheL1 != nil {
			_ = s.subCacheL1.SetWithTTL(key, sub, 1, s.jitteredTTL(s.subCacheTTL))
		}
		return sub, nil
	})
	if err != nil {
		return nil, err
	}
	// singleflight 返回的也是缓存指针，需要浅拷贝
	sub, ok := value.(*UserSubscription)
	if !ok || sub == nil {
		return nil, ErrSubscriptionNotFound
	}
	cp := *sub
	return &cp, nil
}

// ListBillingSubscriptions caches qualification data, never a selected payer or
// authoritative usage. Returned objects own all of their mutable data.
func (s *SubscriptionService) ListBillingSubscriptions(ctx context.Context, userID int64) ([]UserSubscription, error) {
	key := "sub:" + strconv.FormatInt(userID, 10) + ":candidates"
	if s.subCacheL1 != nil {
		if value, ok := s.subCacheL1.Get(key); ok {
			if subs, ok := value.([]UserSubscription); ok {
				return cloneBillingSubscriptions(subs), nil
			}
		}
	}
	value, err, _ := s.subCacheGroup.Do(key, func() (any, error) {
		s.subCacheMu.Lock()
		// A previous flight may have filled the cache after the outer miss.
		if s.subCacheL1 != nil {
			if value, ok := s.subCacheL1.Get(key); ok {
				if subs, ok := value.([]UserSubscription); ok {
					s.subCacheMu.Unlock()
					return subs, nil
				}
			}
		}
		generation := s.subCacheGeneration
		s.subCacheMu.Unlock()
		subs, err := s.userSubRepo.ListActiveByUserID(ctx, userID)
		if err != nil {
			return nil, err
		}
		subs = cloneBillingSubscriptions(subs)
		s.subCacheMu.Lock()
		defer s.subCacheMu.Unlock()
		if s.subCacheL1 != nil && generation == s.subCacheGeneration {
			s.subCacheL1.SetWithTTL(key, subs, 1, s.jitteredTTL(s.subCacheTTL))
			s.subCacheL1.Wait()
		}
		return subs, nil
	})
	if err != nil {
		return nil, err
	}
	return cloneBillingSubscriptions(value.([]UserSubscription)), nil
}

func cloneBillingSubscriptions(subs []UserSubscription) []UserSubscription {
	out := make([]UserSubscription, len(subs))
	for i := range subs {
		out[i] = subs[i]
		out[i].DailyWindowStart = cloneGroupValuePointer(subs[i].DailyWindowStart)
		out[i].WeeklyWindowStart = cloneGroupValuePointer(subs[i].WeeklyWindowStart)
		out[i].MonthlyWindowStart = cloneGroupValuePointer(subs[i].MonthlyWindowStart)
		out[i].AssignedBy = cloneGroupValuePointer(subs[i].AssignedBy)
		out[i].DeletedAt = cloneGroupValuePointer(subs[i].DeletedAt)
		out[i].User, out[i].AssignedByUser = nil, nil
		if g := subs[i].Group; g != nil {
			out[i].Group = &Group{ID: g.ID, Name: g.Name, Status: g.Status,
				SubscriptionType: g.SubscriptionType, Extra: g.Extra.Clone(),
				DailyLimitUSD:   cloneGroupValuePointer(g.DailyLimitUSD),
				WeeklyLimitUSD:  cloneGroupValuePointer(g.WeeklyLimitUSD),
				MonthlyLimitUSD: cloneGroupValuePointer(g.MonthlyLimitUSD)}
		}
	}
	return out
}

// ListUserSubscriptions 获取用户的所有订阅
func (s *SubscriptionService) ListUserSubscriptions(ctx context.Context, userID int64) ([]UserSubscription, error) {
	subs, err := s.userSubRepo.ListByUserID(ctx, userID)
	if err != nil {
		return nil, err
	}
	normalizeExpiredWindows(subs)
	normalizeSubscriptionStatus(subs)
	if err := s.hydrateSubscriptionDisplay(ctx, subs); err != nil {
		return nil, err
	}
	return subs, nil
}

// ListActiveUserSubscriptions 获取用户的所有有效订阅
func (s *SubscriptionService) ListActiveUserSubscriptions(ctx context.Context, userID int64) ([]UserSubscription, error) {
	subs, err := s.userSubRepo.ListActiveByUserID(ctx, userID)
	if err != nil {
		return nil, err
	}
	normalizeExpiredWindows(subs)
	if err := s.hydrateSubscriptionDisplay(ctx, subs); err != nil {
		return nil, err
	}
	return subs, nil
}

// ListGroupSubscriptions 获取分组的所有订阅
func (s *SubscriptionService) ListGroupSubscriptions(ctx context.Context, groupID int64, page, pageSize int) ([]UserSubscription, *pagination.PaginationResult, error) {
	params := pagination.PaginationParams{Page: page, PageSize: pageSize}
	subs, pag, err := s.userSubRepo.ListByGroupID(ctx, groupID, params)
	if err != nil {
		return nil, nil, err
	}
	normalizeExpiredWindows(subs)
	normalizeSubscriptionStatus(subs)
	if err := s.hydrateSubscriptionDisplay(ctx, subs); err != nil {
		return nil, nil, err
	}
	return subs, pag, nil
}

// List 获取所有订阅（分页，支持筛选和排序）
func (s *SubscriptionService) List(ctx context.Context, page, pageSize int, userID, groupID *int64, status, platform, sortBy, sortOrder string) ([]UserSubscription, *pagination.PaginationResult, error) {
	params := pagination.PaginationParams{Page: page, PageSize: pageSize}
	subs, pag, err := s.userSubRepo.List(ctx, params, userID, groupID, status, platform, sortBy, sortOrder)
	if err != nil {
		return nil, nil, err
	}
	normalizeExpiredWindows(subs)
	normalizeSubscriptionStatus(subs)
	if err := s.hydrateSubscriptionDisplay(ctx, subs); err != nil {
		return nil, nil, err
	}
	return subs, pag, nil
}

func (s *SubscriptionService) hydrateSubscriptionDisplay(ctx context.Context, subs []UserSubscription) error {
	groups := make([]*Group, 0, len(subs))
	for i := range subs {
		if subs[i].Group != nil {
			groups = append(groups, subs[i].Group)
		}
	}
	return HydrateSubscriptionUsableGroups(ctx, s.groupRepo, groups...)
}

// normalizeExpiredWindows 将已过期窗口的数据清零（仅影响返回数据，不影响数据库）
// 这确保前端显示正确的当前窗口状态，而不是过期窗口的历史数据
func normalizeExpiredWindows(subs []UserSubscription) {
	normalizeExpiredWindowsAt(subs, time.Now())
}

func normalizeExpiredWindowsAt(subs []UserSubscription, now time.Time) {
	for i := range subs {
		sub := &subs[i]
		// 日窗口过期：清零展示数据
		if sub.canAutomaticallyResetDailyAt(now) {
			sub.DailyWindowStart = nil
			sub.DailyUsageUSD = 0
		}
		// 周窗口过期：清零展示数据
		if sub.canAutomaticallyResetWeeklyAt(now) {
			sub.WeeklyWindowStart = nil
			sub.WeeklyUsageUSD = 0
		}
		// 月窗口过期：清零展示数据
		if sub.canAutomaticallyResetMonthlyAt(now) {
			sub.MonthlyWindowStart = nil
			sub.MonthlyUsageUSD = 0
		}
	}
}

// normalizeSubscriptionStatus 根据实际过期时间修正状态（仅影响返回数据，不影响数据库）
// 这确保前端显示正确的状态，即使定时任务尚未更新数据库
func normalizeSubscriptionStatus(subs []UserSubscription) {
	now := time.Now()
	for i := range subs {
		sub := &subs[i]
		if sub.Status == SubscriptionStatusActive && !sub.ExpiresAt.After(now) {
			sub.Status = SubscriptionStatusExpired
		}
	}
}

// startOfDay 返回给定时间所在日期的零点（保持原时区）
func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func subscriptionWindowStarts(group *Group, at time.Time) (daily, weekly, monthly time.Time) {
	if group == nil {
		return at, at, at
	}
	switch group.SubscriptionResetType() {
	case domain.SubscriptionResetTypeCalendar:
		return timezone.StartOfDay(at), timezone.StartOfWeek(at), timezone.StartOfMonth(at)
	case domain.SubscriptionResetTypePurchase:
		anchor := timezone.StartOfDay(at)
		return anchor, anchor, anchor
	default:
		return at, at, at
	}
}

func (s *SubscriptionService) resetSubscriptionUsageAt(ctx context.Context, id int64, group *Group, daily, weekly, monthly bool, resetAt time.Time) error {
	dailyStart, weeklyStart, monthlyStart := subscriptionWindowStarts(group, resetAt)
	if weeklyStart.Equal(monthlyStart) {
		return s.userSubRepo.ResetUsageWindows(ctx, id, daily, weekly, monthly, dailyStart, weeklyStart)
	}
	if daily {
		if err := s.userSubRepo.ResetUsageWindows(ctx, id, true, false, false, dailyStart, dailyStart); err != nil {
			return err
		}
	}
	if weekly {
		if err := s.userSubRepo.ResetUsageWindows(ctx, id, false, true, false, weeklyStart, weeklyStart); err != nil {
			return err
		}
	}
	if monthly {
		return s.userSubRepo.ResetUsageWindows(ctx, id, false, false, true, monthlyStart, monthlyStart)
	}
	return nil
}

// CheckAndActivateWindow 检查并激活待激活窗口（首次使用时）
func (s *SubscriptionService) CheckAndActivateWindow(ctx context.Context, sub *UserSubscription) error {
	return s.checkAndActivateWindowAt(ctx, sub, s.currentTime())
}

func (s *SubscriptionService) checkAndActivateWindowAt(ctx context.Context, sub *UserSubscription, windowStart time.Time) error {
	daily := sub.DailyWindowStart == nil
	weekly := sub.WeeklyWindowStart == nil
	monthly := sub.MonthlyWindowStart == nil
	if !daily && !weekly && !monthly {
		return nil
	}

	dailyStart, weeklyStart, monthlyStart := subscriptionWindowStarts(sub.Group, windowStart)
	if daily && weekly && monthly && weeklyStart.Equal(monthlyStart) {
		if err := s.userSubRepo.ActivateWindows(ctx, sub.ID, dailyStart, weeklyStart); err != nil {
			return err
		}
		sub.DailyWindowStart = &dailyStart
		sub.WeeklyWindowStart = &weeklyStart
		sub.MonthlyWindowStart = &monthlyStart
		return nil
	}
	for _, pending := range []struct {
		enabled                bool
		start                  time.Time
		daily, weekly, monthly bool
		target                 **time.Time
	}{
		{daily, dailyStart, true, false, false, &sub.DailyWindowStart},
		{weekly, weeklyStart, false, true, false, &sub.WeeklyWindowStart},
		{monthly, monthlyStart, false, false, true, &sub.MonthlyWindowStart},
	} {
		if !pending.enabled {
			continue
		}
		if err := s.userSubRepo.ActivatePendingWindows(ctx, sub.ID, pending.start, pending.daily, pending.weekly, pending.monthly); err != nil {
			return err
		}
		start := pending.start
		*pending.target = &start
	}
	return nil
}

// AdminResetQuota manually resets the daily, weekly, and/or monthly usage windows.
func (s *SubscriptionService) AdminResetQuota(ctx context.Context, subscriptionID int64, resetDaily, resetWeekly, resetMonthly bool) (*UserSubscription, error) {
	if !resetDaily && !resetWeekly && !resetMonthly {
		return nil, ErrInvalidInput
	}
	execCtx := ctx
	var tx *dbent.Tx
	committed := false
	if dbent.TxFromContext(ctx) == nil && s.entClient != nil {
		var err error
		tx, err = s.entClient.Tx(ctx)
		if err != nil {
			return nil, fmt.Errorf("begin transaction: %w", err)
		}
		execCtx = dbent.NewTxContext(ctx, tx)
		defer func() {
			if !committed {
				_ = tx.Rollback()
			}
		}()
	}
	sub, err := s.userSubRepo.GetByID(execCtx, subscriptionID)
	if err != nil {
		return nil, err
	}
	now := s.currentTime()
	group := sub.Group
	if group == nil {
		group, err = s.groupRepo.GetByID(execCtx, sub.GroupID)
		if err != nil {
			return nil, err
		}
		sub.Group = group
	}
	if err := s.resetSubscriptionUsageAt(execCtx, sub.ID, group, resetDaily, resetWeekly, resetMonthly, now); err != nil {
		return nil, err
	}
	if s.redeemRepo != nil {
		resets := quotaResetDimensions(resetDaily, resetWeekly, resetMonthly)
		resetQuotaUSD := quotaResetAmountUSD(group, resets)
		usedAt := now
		note, err := quotaResetAdminAuditNote(group, sub.GroupID, resetQuotaUSD, resets, usedAt)
		if err != nil {
			return nil, fmt.Errorf("marshal admin quota reset audit note: %w", err)
		}
		record := &RedeemCode{
			Code:    fmt.Sprintf("ADMIN-RESET-%d-%d-Q", usedAt.Unix(), rand.IntN(9999)),
			Type:    RedeemTypeQuotaReset,
			Value:   resetQuotaUSD,
			Status:  StatusUsed,
			UsedBy:  &sub.UserID,
			UsedAt:  &usedAt,
			Notes:   note,
			GroupID: &sub.GroupID,
		}
		if err := s.redeemRepo.Create(execCtx, record); err != nil {
			return nil, err
		}
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit transaction: %w", err)
		}
		committed = true
	}
	// 失效订阅缓存并广播跨实例 L1 失效。
	s.invalidateSubscription(ctx, sub.UserID, sub.GroupID)
	// Return the refreshed subscription from DB
	return s.userSubRepo.GetByID(ctx, subscriptionID)
}

// AdminSetQuotaUsage manually sets current usage values.
func (s *SubscriptionService) AdminSetQuotaUsage(ctx context.Context, subscriptionID int64, daily, weekly, monthly float64) (*UserSubscription, error) {
	if daily < 0 || weekly < 0 || monthly < 0 {
		return nil, ErrInvalidInput
	}
	sub, err := s.userSubRepo.GetByID(ctx, subscriptionID)
	if err != nil {
		return nil, err
	}
	// 只激活仍为空的窗口；已有日/周/月锚点保持不动。
	if sub.DailyWindowStart == nil || sub.WeeklyWindowStart == nil || sub.MonthlyWindowStart == nil {
		if err := s.checkAndActivateWindowAt(ctx, sub, s.currentTime()); err != nil {
			return nil, err
		}
	}
	if err := s.userSubRepo.SetUsage(ctx, sub.ID, daily, weekly, monthly); err != nil {
		return nil, err
	}
	// 失效订阅缓存并广播跨实例 L1 失效。
	s.invalidateSubscription(ctx, sub.UserID, sub.GroupID)
	return s.userSubRepo.GetByID(ctx, subscriptionID)
}

// CheckAndResetWindows 检查并重置过期的窗口
func (s *SubscriptionService) CheckAndResetWindows(ctx context.Context, sub *UserSubscription) error {
	return s.checkAndResetWindowsAt(ctx, sub, s.currentTime())
}

func (s *SubscriptionService) checkAndResetWindowsAt(ctx context.Context, sub *UserSubscription, maintenanceAt time.Time) error {
	needsInvalidateCache := false

	// 日窗口按配置时区的日历日推进到维护时刻所在日 0 点；一次性日卡不自然重置。
	if windowStart, ok := sub.automaticDailyWindowStartAt(maintenanceAt); ok {
		expectedWindowStart := sub.DailyWindowStart
		if err := s.userSubRepo.ResetDailyUsage(ctx, sub.ID, expectedWindowStart, windowStart); err != nil {
			return err
		}
		sub.DailyWindowStart = &windowStart
		sub.DailyUsageUSD = 0
		needsInvalidateCache = true
	}

	if windowStart, ok := sub.automaticWeeklyWindowStartAt(maintenanceAt); ok {
		expectedWindowStart := sub.WeeklyWindowStart
		if err := s.userSubRepo.ResetWeeklyUsage(ctx, sub.ID, expectedWindowStart, windowStart); err != nil {
			return err
		}
		sub.WeeklyWindowStart = &windowStart
		sub.WeeklyUsageUSD = 0
		needsInvalidateCache = true
	}

	if windowStart, ok := sub.automaticMonthlyWindowStartAt(maintenanceAt); ok {
		expectedWindowStart := sub.MonthlyWindowStart
		if err := s.userSubRepo.ResetMonthlyUsage(ctx, sub.ID, expectedWindowStart, windowStart); err != nil {
			return err
		}
		sub.MonthlyWindowStart = &windowStart
		sub.MonthlyUsageUSD = 0
		needsInvalidateCache = true
	}

	// 如果有窗口被重置，失效缓存以保持一致性。
	if needsInvalidateCache {
		s.invalidateSubscription(ctx, sub.UserID, sub.GroupID)
	}

	return nil
}

// CheckUsageLimits 检查使用限额（返回错误如果超限）
// 用于中间件的快速预检查，additionalCost 通常为 0
func (s *SubscriptionService) CheckUsageLimits(ctx context.Context, sub *UserSubscription, group *Group, additionalCost float64) error {
	if !sub.CheckDailyLimit(group, additionalCost) {
		return ErrDailyLimitExceeded
	}
	if !sub.CheckWeeklyLimit(group, additionalCost) {
		return ErrWeeklyLimitExceeded
	}
	if !sub.CheckMonthlyLimit(group, additionalCost) {
		return ErrMonthlyLimitExceeded
	}
	return nil
}

// ValidateAndCheckLimits 合并验证+限额检查（中间件热路径专用）
// 仅做内存检查，不触发 DB 写入。调用方必须在放行请求前同步完成窗口维护。
// 返回 needsMaintenance 表示是否需要执行窗口维护并回读数据库快照。
func (s *SubscriptionService) ValidateAndCheckLimits(sub *UserSubscription, group *Group) (needsMaintenance bool, err error) {
	return s.validateAndCheckLimitsAt(sub, group, s.currentTime())
}

func (s *SubscriptionService) validateAndCheckLimitsAt(sub *UserSubscription, group *Group, now time.Time) (needsMaintenance bool, err error) {
	sub.Group = group
	// 1. 验证订阅状态
	if sub.Status == SubscriptionStatusExpired {
		return false, ErrSubscriptionExpired
	}
	if sub.Status == SubscriptionStatusSuspended {
		return false, ErrSubscriptionSuspended
	}
	if !sub.ExpiresAt.After(now) {
		return false, ErrSubscriptionExpired
	}

	// 2. 内存中修正待激活或过期窗口的用量，确保预检查不会误拒绝用户。
	//    调用方随后同步推进 DB 窗口，并用回读快照重新校验。
	if sub.DailyWindowStart == nil {
		sub.DailyUsageUSD = 0
		needsMaintenance = true
	} else if sub.canAutomaticallyResetDailyAt(now) {
		sub.DailyUsageUSD = 0
		needsMaintenance = true
	}
	if sub.WeeklyWindowStart == nil {
		sub.WeeklyUsageUSD = 0
		needsMaintenance = true
	} else if sub.canAutomaticallyResetWeeklyAt(now) {
		sub.WeeklyUsageUSD = 0
		needsMaintenance = true
	}
	if sub.MonthlyWindowStart == nil {
		sub.MonthlyUsageUSD = 0
		needsMaintenance = true
	} else if sub.canAutomaticallyResetMonthlyAt(now) {
		sub.MonthlyUsageUSD = 0
		needsMaintenance = true
	}

	// 3. 检查用量限额
	if !sub.CheckDailyLimit(group, 0) {
		return needsMaintenance, ErrDailyLimitExceeded
	}
	if !sub.CheckWeeklyLimit(group, 0) {
		return needsMaintenance, ErrWeeklyLimitExceeded
	}
	if !sub.CheckMonthlyLimit(group, 0) {
		return needsMaintenance, ErrMonthlyLimitExceeded
	}

	return needsMaintenance, nil
}

// DoWindowMaintenance 异步执行窗口维护（激活+重置）
// 使用独立 context，不受请求取消影响。
// 注意：此方法仅在 ValidateAndCheckLimits 返回 needsMaintenance=true 时调用，
// 而 IsExpired()=true 的订阅在 ValidateAndCheckLimits 中已被拦截返回错误，
// 因此进入此方法的订阅一定未过期，无需处理过期状态同步。
func (s *SubscriptionService) DoWindowMaintenance(sub *UserSubscription) {
	if s == nil {
		return
	}
	maintenanceAt := s.currentTime()
	if s.maintenanceQueue != nil {
		err := s.maintenanceQueue.TryEnqueue(func() {
			s.doWindowMaintenanceAt(sub, maintenanceAt)
		})
		if err != nil {
			log.Printf("Subscription maintenance enqueue failed: %v", err)
		}
		return
	}

	s.doWindowMaintenanceAt(sub, maintenanceAt)
}

// EnsureWindowMaintenance synchronously activates pending windows and resets expired windows.
// It refreshes the caller's snapshot because a competing CAS may have already advanced a window.
func (s *SubscriptionService) EnsureWindowMaintenance(ctx context.Context, sub *UserSubscription, maintenanceAt time.Time) error {
	if s == nil {
		return nil
	}
	if sub == nil {
		return ErrSubscriptionNilInput
	}
	if maintenanceAt.IsZero() {
		maintenanceAt = s.currentTime()
	}
	if err := s.ensureWindowMaintenanceAt(ctx, sub, maintenanceAt); err != nil {
		return err
	}
	refreshed, err := s.userSubRepo.GetByID(ctx, sub.ID)
	if err != nil {
		return err
	}
	*sub = *refreshed
	s.invalidateSubscription(ctx, sub.UserID, sub.GroupID)
	return nil
}

func (s *SubscriptionService) doWindowMaintenance(sub *UserSubscription) {
	s.doWindowMaintenanceAt(sub, s.currentTime())
}

func (s *SubscriptionService) doWindowMaintenanceAt(sub *UserSubscription, maintenanceAt time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := s.ensureWindowMaintenanceAt(ctx, sub, maintenanceAt); err != nil {
		log.Printf("Failed to maintain subscription windows: %v", err)
	}

	// 失效订阅缓存，确保后续请求拿到更新后的数据
	s.invalidateSubscription(ctx, sub.UserID, sub.GroupID)
}

func (s *SubscriptionService) ensureWindowMaintenanceAt(ctx context.Context, sub *UserSubscription, maintenanceAt time.Time) error {
	// 激活待激活窗口（首次使用时），按维度处理，避免移动已有窗口
	if sub.DailyWindowStart == nil || sub.WeeklyWindowStart == nil || sub.MonthlyWindowStart == nil {
		if err := s.checkAndActivateWindowAt(ctx, sub, maintenanceAt); err != nil {
			return fmt.Errorf("activate subscription windows: %w", err)
		}
	}

	// 重置过期窗口
	if err := s.checkAndResetWindowsAt(ctx, sub, maintenanceAt); err != nil {
		return fmt.Errorf("reset subscription windows: %w", err)
	}
	return nil
}

// RecordUsage 记录使用量到订阅
func (s *SubscriptionService) RecordUsage(ctx context.Context, subscriptionID int64, costUSD float64) error {
	return s.userSubRepo.IncrementUsage(ctx, subscriptionID, costUSD)
}

// SubscriptionProgress 订阅进度
type SubscriptionProgress struct {
	ID            int64                `json:"id"`
	GroupName     string               `json:"group_name"`
	ExpiresAt     time.Time            `json:"expires_at"`
	ExpiresInDays int                  `json:"expires_in_days"`
	Daily         *UsageWindowProgress `json:"daily,omitempty"`
	Weekly        *UsageWindowProgress `json:"weekly,omitempty"`
	Monthly       *UsageWindowProgress `json:"monthly,omitempty"`
}

// UsageWindowProgress 使用窗口进度
type UsageWindowProgress struct {
	LimitUSD        float64   `json:"limit_usd"`
	UsedUSD         float64   `json:"used_usd"`
	RemainingUSD    float64   `json:"remaining_usd"`
	Percentage      float64   `json:"percentage"`
	WindowStart     time.Time `json:"window_start"`
	ResetsAt        time.Time `json:"resets_at"`
	ResetsInSeconds int64     `json:"resets_in_seconds"`
}

// GetSubscriptionProgress 获取订阅使用进度
func (s *SubscriptionService) GetSubscriptionProgress(ctx context.Context, subscriptionID int64) (*SubscriptionProgress, error) {
	sub, err := s.userSubRepo.GetByID(ctx, subscriptionID)
	if err != nil {
		return nil, ErrSubscriptionNotFound
	}

	group := sub.Group
	if group == nil {
		group, err = s.groupRepo.GetByID(ctx, sub.GroupID)
		if err != nil {
			return nil, err
		}
	}

	if err := HydrateSubscriptionUsableGroups(ctx, s.groupRepo, group); err != nil {
		return nil, err
	}
	return s.calculateProgress(sub, group), nil
}

// calculateProgress 根据已加载的订阅和分组数据计算使用进度（纯内存计算，无 DB 查询）
func (s *SubscriptionService) calculateProgress(sub *UserSubscription, group *Group) *SubscriptionProgress {
	sub.Group = group
	now := s.currentTime()
	progress := &SubscriptionProgress{
		ID:            sub.ID,
		GroupName:     group.Name,
		ExpiresAt:     sub.ExpiresAt,
		ExpiresInDays: sub.daysRemainingAt(now),
	}

	// 日进度
	if group.HasDailyLimit() && sub.DailyWindowStart != nil {
		limit := *group.DailyLimitUSD
		resetsAt := sub.DailyWindowStart.Add(24 * time.Hour)
		if dailyResetTime := sub.DailyResetTime(); dailyResetTime != nil {
			resetsAt = *dailyResetTime
		}
		progress.Daily = &UsageWindowProgress{
			LimitUSD:        limit,
			UsedUSD:         sub.DailyUsageUSD,
			RemainingUSD:    limit - sub.DailyUsageUSD,
			Percentage:      (sub.DailyUsageUSD / limit) * 100,
			WindowStart:     *sub.DailyWindowStart,
			ResetsAt:        resetsAt,
			ResetsInSeconds: int64(resetsAt.Sub(now).Seconds()),
		}
		if progress.Daily.RemainingUSD < 0 {
			progress.Daily.RemainingUSD = 0
		}
		if progress.Daily.Percentage > 100 {
			progress.Daily.Percentage = 100
		}
		if progress.Daily.ResetsInSeconds < 0 {
			progress.Daily.ResetsInSeconds = 0
		}
	}

	// 周进度
	if group.HasWeeklyLimit() && sub.WeeklyWindowStart != nil {
		limit := *group.WeeklyLimitUSD
		resetsAt := sub.WeeklyWindowStart.Add(7 * 24 * time.Hour)
		if weeklyResetTime := sub.WeeklyResetTime(); weeklyResetTime != nil {
			resetsAt = *weeklyResetTime
		}
		progress.Weekly = &UsageWindowProgress{
			LimitUSD:        limit,
			UsedUSD:         sub.WeeklyUsageUSD,
			RemainingUSD:    limit - sub.WeeklyUsageUSD,
			Percentage:      (sub.WeeklyUsageUSD / limit) * 100,
			WindowStart:     *sub.WeeklyWindowStart,
			ResetsAt:        resetsAt,
			ResetsInSeconds: int64(resetsAt.Sub(now).Seconds()),
		}
		if progress.Weekly.RemainingUSD < 0 {
			progress.Weekly.RemainingUSD = 0
		}
		if progress.Weekly.Percentage > 100 {
			progress.Weekly.Percentage = 100
		}
		if progress.Weekly.ResetsInSeconds < 0 {
			progress.Weekly.ResetsInSeconds = 0
		}
	}

	// 月进度
	if group.HasMonthlyLimit() && sub.MonthlyWindowStart != nil {
		limit := *group.MonthlyLimitUSD
		resetsAt := sub.MonthlyWindowStart.Add(30 * 24 * time.Hour)
		if monthlyResetTime := sub.MonthlyResetTime(); monthlyResetTime != nil {
			resetsAt = *monthlyResetTime
		}
		progress.Monthly = &UsageWindowProgress{
			LimitUSD:        limit,
			UsedUSD:         sub.MonthlyUsageUSD,
			RemainingUSD:    limit - sub.MonthlyUsageUSD,
			Percentage:      (sub.MonthlyUsageUSD / limit) * 100,
			WindowStart:     *sub.MonthlyWindowStart,
			ResetsAt:        resetsAt,
			ResetsInSeconds: int64(resetsAt.Sub(now).Seconds()),
		}
		if progress.Monthly.RemainingUSD < 0 {
			progress.Monthly.RemainingUSD = 0
		}
		if progress.Monthly.Percentage > 100 {
			progress.Monthly.Percentage = 100
		}
		if progress.Monthly.ResetsInSeconds < 0 {
			progress.Monthly.ResetsInSeconds = 0
		}
	}

	return progress
}

// GetUserSubscriptionsWithProgress 获取用户所有订阅及进度
func (s *SubscriptionService) GetUserSubscriptionsWithProgress(ctx context.Context, userID int64) ([]SubscriptionProgress, error) {
	// ListActiveByUserID 已使用 .WithGroup() eager-load Group 关联，1 次查询获取所有数据
	subs, err := s.userSubRepo.ListActiveByUserID(ctx, userID)
	if err != nil {
		return nil, err
	}

	if err := s.hydrateSubscriptionDisplay(ctx, subs); err != nil {
		return nil, err
	}
	progresses := make([]SubscriptionProgress, 0, len(subs))
	for i := range subs {
		sub := &subs[i]
		group := sub.Group
		if group == nil {
			continue
		}
		progresses = append(progresses, *s.calculateProgress(sub, group))
	}

	return progresses, nil
}

// ValidateSubscription 验证订阅是否有效
func (s *SubscriptionService) ValidateSubscription(ctx context.Context, sub *UserSubscription) error {
	if sub.Status == SubscriptionStatusExpired {
		return ErrSubscriptionExpired
	}
	if sub.Status == SubscriptionStatusSuspended {
		return ErrSubscriptionSuspended
	}
	if sub.IsExpired() {
		// 更新状态
		_ = s.userSubRepo.UpdateStatus(ctx, sub.ID, SubscriptionStatusExpired)
		return ErrSubscriptionExpired
	}
	return nil
}

const quotaResetUsageThreshold = 0.95

// reachedQuotaLimits returns quota dimensions whose usage has reached the reset threshold.
func reachedQuotaLimits(sub *UserSubscription, group *Group) []string {
	if sub == nil || group == nil {
		return nil
	}
	limits := make([]string, 0, 3)
	if group.HasDailyLimit() && isQuotaResetThresholdReached(sub.DailyUsageUSD, *group.DailyLimitUSD) {
		limits = append(limits, "daily")
	}
	if group.HasWeeklyLimit() && isQuotaResetThresholdReached(sub.WeeklyUsageUSD, *group.WeeklyLimitUSD) {
		limits = append(limits, "weekly")
	}
	if group.HasMonthlyLimit() && isQuotaResetThresholdReached(sub.MonthlyUsageUSD, *group.MonthlyLimitUSD) {
		limits = append(limits, "monthly")
	}
	return limits
}

func isQuotaResetThresholdReached(usage, limit float64) bool {
	return limit > 0 && usage >= limit*quotaResetUsageThreshold
}

// isAnyQuotaLimitReached 检查用户订阅是否有任意一个限额维度的使用量已达到手动重置阈值。
func isAnyQuotaLimitReached(sub *UserSubscription, group *Group) bool {
	return len(reachedQuotaLimits(sub, group)) > 0
}

// ResetQuotaResult holds the result of a user-initiated quota reset.
type ResetQuotaResult struct {
	Subscription      *UserSubscription `json:"subscription"`
	DaysConsumed      int               `json:"days_consumed"`
	Resets            []string          `json:"resets"` // "daily", "weekly", "monthly"
	PreviousExpiresAt time.Time         `json:"previous_expires_at"`
	NewExpiresAt      time.Time         `json:"new_expires_at"`
	Note              string            `json:"note"`
}

func (s *SubscriptionService) UserResetQuotaByPlan(ctx context.Context, userID, groupID, planID int64) (*ResetQuotaResult, error) {
	// 1. 在事务内加锁读取订阅，避免并发重置/续期丢失更新。
	execCtx := ctx
	var tx *dbent.Tx
	committed := false
	if dbent.TxFromContext(ctx) == nil && s.entClient != nil {
		var err error
		tx, err = s.entClient.Tx(ctx)
		if err != nil {
			return nil, fmt.Errorf("begin transaction: %w", err)
		}
		execCtx = dbent.NewTxContext(ctx, tx)
		defer func() {
			if !committed {
				_ = tx.Rollback()
			}
		}()
	}
	entClient := s.entClient
	if activeTx := dbent.TxFromContext(execCtx); activeTx != nil {
		entClient = activeTx.Client()
	}

	sub, err := s.userSubRepo.GetByUserIDAndGroupIDForUpdate(execCtx, userID, groupID)
	if err != nil {
		if errors.Is(err, ErrSubscriptionNotFound) {
			return nil, ErrSubscriptionNotFound
		}
		return nil, err
	}
	now := s.currentTime()
	if sub.Status != SubscriptionStatusActive || !sub.ExpiresAt.After(now) {
		return nil, ErrSubscriptionNotFound
	}

	// 2. 查询套餐并验证归属/重置开关
	plan, err := entClient.SubscriptionPlan.Get(execCtx, planID)
	if err != nil {
		return nil, infraerrors.BadRequest("PLAN_NOT_FOUND", "subscription plan not found")
	}
	if plan.GroupID != groupID {
		return nil, infraerrors.BadRequest("PLAN_GROUP_MISMATCH", "plan does not belong to the specified group")
	}
	if !plan.ResetEnabled {
		return nil, infraerrors.BadRequest("PLAN_RESET_DISABLED", "quota reset is disabled for this plan")
	}

	// 3. 校验是否有任意限额达到手动重置阈值
	group, err := s.groupRepo.GetByID(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if !isAnyQuotaLimitReached(sub, group) {
		return nil, infraerrors.BadRequest("QUOTA_NOT_REACHED", "no quota usage has reached 95%, reset is not allowed")
	}

	// 4. 计算重置维度与到期时间。日限额重置扣减后必须剩余 >24h；
	// 周/月限额重置允许补偿到套餐天数 - 1 天，并单独记录补偿时长。
	validityDays := psComputeValidityDays(plan.ValidityDays, plan.ValidityUnit)
	resets := resetDimensionsForValidityDaysAndGroup(validityDays, group)
	if len(resets) == 0 {
		return nil, infraerrors.BadRequest("PLAN_RESET_NO_LIMITS", "plan does not reset any configured quota limit")
	}

	previousExpiresAt := sub.ExpiresAt
	newExpiresAt, compensationDuration, ok := calculateQuotaResetExpiry(now, previousExpiresAt, validityDays, resets)
	if !ok {
		return nil, infraerrors.BadRequest("INSUFFICIENT_DAYS", "insufficient remaining days for quota reset")
	}
	deductedDays := validityDays
	resetQuotaUSD := quotaResetAmountUSD(group, resets)
	note := quotaResetNote(plan.Name, deductedDays, previousExpiresAt, newExpiresAt, resets)

	// 7. 在事务中扣减时长、重置窗口、写兑换记录并追加订阅备注，避免半成功。
	if err := s.userSubRepo.ExtendExpiry(execCtx, sub.ID, newExpiresAt); err != nil {
		return nil, err
	}
	if err := s.resetQuotaWindows(execCtx, entClient, sub, group, validityDays, now); err != nil {
		return nil, err
	}
	if err := s.appendSubscriptionResetNote(execCtx, sub, note); err != nil {
		return nil, err
	}
	if s.redeemRepo != nil {
		usedAt := now
		resetNote, err := quotaResetAuditNote(plan.Name, group, groupID, deductedDays, resetQuotaUSD, resets, previousExpiresAt, newExpiresAt, usedAt)
		if err != nil {
			return nil, fmt.Errorf("marshal quota reset audit note: %w", err)
		}
		deductionNote, err := quotaResetDeductionAuditNote(plan.Name, group, groupID, deductedDays, resets, previousExpiresAt, newExpiresAt, usedAt)
		if err != nil {
			return nil, fmt.Errorf("marshal quota reset deduction audit note: %w", err)
		}
		resetCodePrefix := fmt.Sprintf("RESET-%d-%d", now.Unix(), rand.IntN(9999))
		deductionRecord := &RedeemCode{
			Code:         resetCodePrefix + "-D",
			Type:         RedeemTypeSubscriptionDeduct,
			Value:        -float64(deductedDays),
			Status:       StatusUsed,
			UsedBy:       &userID,
			UsedAt:       &usedAt,
			Notes:        deductionNote,
			GroupID:      &groupID,
			ValidityDays: deductedDays,
		}
		if err := s.redeemRepo.Create(execCtx, deductionRecord); err != nil {
			return nil, err
		}
		resetRecord := &RedeemCode{
			Code:         resetCodePrefix + "-Q",
			Type:         RedeemTypeQuotaReset,
			Value:        resetQuotaUSD,
			Status:       StatusUsed,
			UsedBy:       &userID,
			UsedAt:       &usedAt,
			Notes:        resetNote,
			GroupID:      &groupID,
			ValidityDays: deductedDays,
		}
		if err := s.redeemRepo.Create(execCtx, resetRecord); err != nil {
			return nil, err
		}
		if compensationDuration > 0 {
			compensationDays := compensationDuration.Hours() / 24
			compensationNote, err := quotaResetCompensationAuditNote(plan.Name, group, groupID, compensationDays, resets, previousExpiresAt.AddDate(0, 0, -validityDays), newExpiresAt, usedAt)
			if err != nil {
				return nil, fmt.Errorf("marshal quota reset compensation audit note: %w", err)
			}
			compensationRecord := &RedeemCode{
				Code:         resetCodePrefix + "-C",
				Type:         RedeemTypeSubscription,
				Value:        compensationDays,
				Status:       StatusUsed,
				UsedBy:       &userID,
				UsedAt:       &usedAt,
				Notes:        compensationNote,
				GroupID:      &groupID,
				ValidityDays: int(compensationDays),
			}
			if err := s.redeemRepo.Create(execCtx, compensationRecord); err != nil {
				return nil, err
			}
		}
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit transaction: %w", err)
		}
		committed = true
	}

	// 8. 失效缓存并广播跨实例 L1 失效
	s.invalidateSubscription(ctx, sub.UserID, sub.GroupID)

	// 9. 返回结果
	updatedSub, err := s.userSubRepo.GetByID(ctx, sub.ID)
	if err != nil {
		return nil, err
	}
	return &ResetQuotaResult{
		Subscription:      updatedSub,
		DaysConsumed:      deductedDays,
		Resets:            resets,
		PreviousExpiresAt: previousExpiresAt,
		NewExpiresAt:      newExpiresAt,
		Note:              note,
	}, nil
}

func (s *SubscriptionService) resetQuotaWindows(ctx context.Context, entClient *dbent.Client, sub *UserSubscription, group *Group, validityDays int, resetAt time.Time) error {
	if tx := dbent.TxFromContext(ctx); tx != nil {
		entClient = tx.Client()
	}
	if validityDays >= 30 {
		return s.resetSubscriptionUsageAt(ctx, sub.ID, group, true, true, true, resetAt)
	}
	if validityDays >= 7 {
		if err := s.resetSubscriptionUsageAt(ctx, sub.ID, group, true, true, false, resetAt); err != nil {
			return err
		}
		if group.HasWeeklyLimit() && group.HasMonthlyLimit() {
			deduct := *group.WeeklyLimitUSD
			if sub.MonthlyUsageUSD > 0 && deduct > 0 {
				actualDeduct := minFloat64(deduct, sub.MonthlyUsageUSD)
				_, err := entClient.UserSubscription.UpdateOneID(sub.ID).
					AddMonthlyUsageUsd(-actualDeduct).
					Save(ctx)
				return err
			}
		}
		return nil
	}
	if validityDays >= 1 {
		if err := s.resetSubscriptionUsageAt(ctx, sub.ID, group, true, false, false, resetAt); err != nil {
			return err
		}
		if group.HasDailyLimit() {
			deduct := *group.DailyLimitUSD
			if deduct > 0 {
				if group.HasWeeklyLimit() && sub.WeeklyUsageUSD > 0 {
					actualDeduct := minFloat64(deduct, sub.WeeklyUsageUSD)
					if _, err := entClient.UserSubscription.UpdateOneID(sub.ID).
						AddWeeklyUsageUsd(-actualDeduct).
						Save(ctx); err != nil {
						return err
					}
				}
				if group.HasMonthlyLimit() && sub.MonthlyUsageUSD > 0 {
					actualDeduct := minFloat64(deduct, sub.MonthlyUsageUSD)
					if _, err := entClient.UserSubscription.UpdateOneID(sub.ID).
						AddMonthlyUsageUsd(-actualDeduct).
						Save(ctx); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func minFloat64(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func calculateQuotaResetExpiry(now, previousExpiresAt time.Time, validityDays int, resets []string) (time.Time, time.Duration, bool) {
	if validityDays <= 0 {
		return time.Time{}, 0, false
	}

	newExpiresAt := previousExpiresAt.AddDate(0, 0, -validityDays)
	remainingAfterDeduction := newExpiresAt.Sub(now)
	if quotaResetAllowsDateCompensation(resets) {
		if !previousExpiresAt.After(now.Add(time.Duration(validityDays) * 24 * time.Hour)) {
			return time.Time{}, 0, false
		}
		targetRemaining := time.Duration(validityDays-1) * 24 * time.Hour
		if remainingAfterDeduction < targetRemaining {
			compensatedExpiresAt := now.Add(targetRemaining)
			return compensatedExpiresAt, compensatedExpiresAt.Sub(newExpiresAt), true
		}
		return newExpiresAt, 0, true
	}

	if remainingAfterDeduction <= 24*time.Hour {
		return time.Time{}, 0, false
	}
	return newExpiresAt, 0, true
}

func quotaResetAllowsDateCompensation(resets []string) bool {
	for _, reset := range resets {
		if reset == "weekly" || reset == "monthly" {
			return true
		}
	}
	return false
}

func requiredRemainingDaysForQuotaReset(validityDays int, resets []string) int {
	if validityDays <= 0 {
		return 0
	}
	if quotaResetAllowsDateCompensation(resets) {
		return validityDays
	}
	return validityDays + 1
}

func quotaResetCompensationNote(planName string, compensation time.Duration, previousExpiresAt, newExpiresAt time.Time) string {
	return fmt.Sprintf(
		"额度重置日期补偿：套餐[%s]，增加订阅时长%s，到期时间: %s -> %s",
		planName,
		formatQuotaResetCompensationDuration(compensation),
		previousExpiresAt.UTC().Format(time.RFC3339),
		newExpiresAt.UTC().Format(time.RFC3339),
	)
}

func formatQuotaResetCompensationDuration(duration time.Duration) string {
	if duration%time.Hour == 0 {
		hours := int(duration / time.Hour)
		if hours%24 == 0 {
			return fmt.Sprintf("%d天", hours/24)
		}
		return fmt.Sprintf("%d小时", hours)
	}
	minutes := int(duration.Round(time.Minute) / time.Minute)
	return fmt.Sprintf("%d分钟", minutes)
}

func (s *SubscriptionService) appendSubscriptionResetNote(ctx context.Context, sub *UserSubscription, note string) error {
	if strings.TrimSpace(note) == "" {
		return nil
	}
	newNotes := sub.Notes
	if strings.TrimSpace(newNotes) != "" {
		newNotes += "\n"
	}
	newNotes += note
	return s.userSubRepo.UpdateNotes(ctx, sub.ID, newNotes)
}

func resetDimensionsForValidityDays(validityDays int) []string {
	resets := make([]string, 0, 3)
	if validityDays >= 1 {
		resets = append(resets, "daily")
	}
	if validityDays >= 7 {
		resets = append(resets, "weekly")
	}
	if validityDays >= 30 {
		resets = append(resets, "monthly")
	}
	return resets
}

func resetDimensionsForValidityDaysAndGroup(validityDays int, group *Group) []string {
	resets := resetDimensionsForValidityDays(validityDays)
	filtered := resets[:0]
	for _, dim := range resets {
		if resetDimensionHasLimit(group, dim) {
			filtered = append(filtered, dim)
		}
	}
	return filtered
}

func quotaResetNote(planName string, actualConsumed int, previousExpiresAt, newExpiresAt time.Time, resets []string) string {
	return fmt.Sprintf(
		"通过套餐[%s]重置额度，消耗%d天时长，到期时间: %s -> %s，重置维度: %s",
		planName,
		actualConsumed,
		previousExpiresAt.UTC().Format(time.RFC3339),
		newExpiresAt.UTC().Format(time.RFC3339),
		strings.Join(resets, "+"),
	)
}

const subscriptionQuotaEventSchema = "subscription_quota_event/v1"

type subscriptionQuotaEventNote struct {
	Schema               string    `json:"schema"`
	Event                string    `json:"event"`
	Reason               string    `json:"reason,omitempty"`
	PlanName             string    `json:"plan_name"`
	GroupID              int64     `json:"group_id"`
	GroupName            string    `json:"group_name"`
	GroupDailyLimitUSD   float64   `json:"group_daily_limit_usd"`
	GroupWeeklyLimitUSD  float64   `json:"group_weekly_limit_usd"`
	GroupMonthlyLimitUSD float64   `json:"group_monthly_limit_usd"`
	ResetQuotaUSD        float64   `json:"reset_quota_usd,omitempty"`
	ConsumedDays         int       `json:"consumed_days,omitempty"`
	DeductedDays         int       `json:"deducted_days,omitempty"`
	CompensationDays     float64   `json:"compensation_days,omitempty"`
	Resets               []string  `json:"resets"`
	PreviousExpiresAt    time.Time `json:"previous_expires_at"`
	NewExpiresAt         time.Time `json:"new_expires_at"`
	OccurredAt           time.Time `json:"occurred_at"`
}

func quotaResetAuditNote(planName string, group *Group, groupID int64, actualConsumed int, resetQuotaUSD float64, resets []string, previousExpiresAt, newExpiresAt, occurredAt time.Time) (string, error) {
	note := newSubscriptionQuotaEventNote("quota_reset", "quota_reset", planName, group, groupID, actualConsumed, 0, resetQuotaUSD, resets, previousExpiresAt, newExpiresAt, occurredAt)
	return marshalSubscriptionQuotaEventNote(note)
}

func quotaResetDeductionAuditNote(planName string, group *Group, groupID int64, actualConsumed int, resets []string, previousExpiresAt, newExpiresAt, occurredAt time.Time) (string, error) {
	note := newSubscriptionQuotaEventNote("subscription_deduct", "quota_reset", planName, group, groupID, 0, actualConsumed, 0, resets, previousExpiresAt, newExpiresAt, occurredAt)
	return marshalSubscriptionQuotaEventNote(note)
}

func quotaResetCompensationAuditNote(planName string, group *Group, groupID int64, compensationDays float64, resets []string, previousExpiresAt, newExpiresAt, occurredAt time.Time) (string, error) {
	note := newSubscriptionQuotaEventNote("subscription_compensation", "quota_reset", planName, group, groupID, 0, 0, 0, resets, previousExpiresAt, newExpiresAt, occurredAt)
	note.CompensationDays = compensationDays
	return marshalSubscriptionQuotaEventNote(note)
}

func quotaResetAdminAuditNote(group *Group, groupID int64, resetQuotaUSD float64, resets []string, occurredAt time.Time) (string, error) {
	note := newSubscriptionQuotaEventNote("quota_reset", "admin_reset", "", group, groupID, 0, 0, resetQuotaUSD, resets, time.Time{}, time.Time{}, occurredAt)
	return marshalSubscriptionQuotaEventNote(note)
}

func newSubscriptionQuotaEventNote(event, reason, planName string, group *Group, groupID int64, consumedDays, deductedDays int, resetQuotaUSD float64, resets []string, previousExpiresAt, newExpiresAt, occurredAt time.Time) subscriptionQuotaEventNote {
	note := subscriptionQuotaEventNote{
		Schema:            subscriptionQuotaEventSchema,
		Event:             event,
		Reason:            reason,
		PlanName:          planName,
		GroupID:           groupID,
		ResetQuotaUSD:     resetQuotaUSD,
		ConsumedDays:      consumedDays,
		DeductedDays:      deductedDays,
		Resets:            append([]string(nil), resets...),
		PreviousExpiresAt: previousExpiresAt.UTC(),
		NewExpiresAt:      newExpiresAt.UTC(),
		OccurredAt:        occurredAt.UTC(),
	}
	if group != nil {
		note.GroupName = group.Name
		note.GroupDailyLimitUSD = quotaLimitValue(group.DailyLimitUSD)
		note.GroupWeeklyLimitUSD = quotaLimitValue(group.WeeklyLimitUSD)
		note.GroupMonthlyLimitUSD = quotaLimitValue(group.MonthlyLimitUSD)
	}
	return note
}

func quotaResetDimensions(resetDaily, resetWeekly, resetMonthly bool) []string {
	resets := make([]string, 0, 3)
	if resetDaily {
		resets = append(resets, "daily")
	}
	if resetWeekly {
		resets = append(resets, "weekly")
	}
	if resetMonthly {
		resets = append(resets, "monthly")
	}
	return resets
}

func quotaResetAmountUSD(group *Group, resets []string) float64 {
	if group == nil {
		return 0
	}
	for i := len(resets) - 1; i >= 0; i-- {
		var amount float64
		switch resets[i] {
		case "monthly":
			amount = quotaLimitValue(group.MonthlyLimitUSD)
		case "weekly":
			amount = quotaLimitValue(group.WeeklyLimitUSD)
		case "daily":
			amount = quotaLimitValue(group.DailyLimitUSD)
		}
		if amount > 0 {
			return amount
		}
	}
	return 0
}

func quotaLimitValue(limit *float64) float64 {
	if limit == nil {
		return 0
	}
	return *limit
}

func marshalSubscriptionQuotaEventNote(note subscriptionQuotaEventNote) (string, error) {
	payload, err := json.Marshal(note)
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

func hasReachedLimit(reached []string, dim string) bool {
	for _, item := range reached {
		if item == dim {
			return true
		}
	}
	return false
}

func resetDimensionHasLimit(group *Group, dim string) bool {
	if group == nil {
		return false
	}
	switch dim {
	case "daily":
		return group.HasDailyLimit()
	case "weekly":
		return group.HasWeeklyLimit()
	case "monthly":
		return group.HasMonthlyLimit()
	default:
		return false
	}
}

func resetWarning(group *Group, reached, resets []string) string {
	for _, dim := range resets {
		if resetDimensionHasLimit(group, dim) && !hasReachedLimit(reached, dim) {
			return "WASTEFUL_RESET"
		}
	}
	return ""
}

// ResetOption represents a single reset option available to the user.
type ResetOption struct {
	PlanID                int64    `json:"plan_id"`
	PlanName              string   `json:"plan_name"`
	CostDays              int      `json:"cost_days"`
	RequiredRemainingDays int      `json:"required_remaining_days"`
	Resets                []string `json:"resets"`
	Available             bool     `json:"available"`
	Warning               string   `json:"warning,omitempty"`
}

// ResetOptionsResponse holds the response for reset options query.
type ResetOptionsResponse struct {
	RemainingDays int           `json:"remaining_days"`
	ExpiresAt     time.Time     `json:"expires_at"`
	ReachedLimits []string      `json:"reached_limits"`
	Options       []ResetOption `json:"options"`
}

func (s *SubscriptionService) GetResetOptions(ctx context.Context, userID, groupID int64) (*ResetOptionsResponse, error) {
	// 1. 查询用户活跃订阅
	sub, err := s.userSubRepo.GetActiveByUserIDAndGroupID(ctx, userID, groupID)
	if err != nil {
		return nil, ErrSubscriptionNotFound
	}

	// 2. 计算剩余天数
	now := time.Now()
	remaining := sub.ExpiresAt.Sub(now)
	remainingDays := int(remaining.Hours() / 24)

	// 3. 查询该分组下所有允许用于重置的套餐；套餐可不在售但仍允许存量用户重置。
	plans, err := s.entClient.SubscriptionPlan.Query().
		Where(
			subscriptionplan.GroupIDEQ(groupID),
			subscriptionplan.ResetEnabledEQ(true),
		).
		Order(subscriptionplan.BySortOrder()).
		All(ctx)
	if err != nil {
		return nil, err
	}
	group, err := s.groupRepo.GetByID(ctx, groupID)
	if err != nil {
		return nil, err
	}
	reachedLimits := reachedQuotaLimits(sub, group)

	// 4. 构建选项
	options := make([]ResetOption, 0, len(plans))
	for _, plan := range plans {
		validityDays := psComputeValidityDays(plan.ValidityDays, plan.ValidityUnit)
		resets := resetDimensionsForValidityDaysAndGroup(validityDays, group)
		if len(resets) == 0 {
			continue
		}

		_, _, available := calculateQuotaResetExpiry(now, sub.ExpiresAt, validityDays, resets)

		options = append(options, ResetOption{
			PlanID:                plan.ID,
			PlanName:              plan.Name,
			CostDays:              validityDays,
			RequiredRemainingDays: requiredRemainingDaysForQuotaReset(validityDays, resets),
			Resets:                resets,
			Available:             available,
			Warning:               resetWarning(group, reachedLimits, resets),
		})
	}

	return &ResetOptionsResponse{
		RemainingDays: remainingDays,
		ExpiresAt:     sub.ExpiresAt,
		ReachedLimits: reachedLimits,
		Options:       options,
	}, nil
}
