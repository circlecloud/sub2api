package service

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

type ExpiredSubscriptionRef struct {
	UserID  int64
	GroupID int64
}

type UserSubscriptionRepository interface {
	Create(ctx context.Context, sub *UserSubscription) error
	GetByID(ctx context.Context, id int64) (*UserSubscription, error)
	GetByIDForUpdate(ctx context.Context, id int64) (*UserSubscription, error)
	GetByIDIncludeDeleted(ctx context.Context, id int64) (*UserSubscription, error)
	GetByUserIDAndGroupID(ctx context.Context, userID, groupID int64) (*UserSubscription, error)
	GetByUserIDAndGroupIDForUpdate(ctx context.Context, userID, groupID int64) (*UserSubscription, error)
	GetActiveByUserIDAndGroupID(ctx context.Context, userID, groupID int64) (*UserSubscription, error)
	Update(ctx context.Context, sub *UserSubscription) error
	Delete(ctx context.Context, id int64) error
	Restore(ctx context.Context, subscriptionID int64, restoredStatus string) (*UserSubscription, error)

	ListByUserID(ctx context.Context, userID int64) ([]UserSubscription, error)
	ListActiveByUserID(ctx context.Context, userID int64) ([]UserSubscription, error)
	ListByGroupID(ctx context.Context, groupID int64, params pagination.PaginationParams) ([]UserSubscription, *pagination.PaginationResult, error)
	List(ctx context.Context, params pagination.PaginationParams, userID, groupID *int64, status, platform, sortBy, sortOrder string) ([]UserSubscription, *pagination.PaginationResult, error)

	ExistsByUserIDAndGroupID(ctx context.Context, userID, groupID int64) (bool, error)
	ExistsActiveByUserIDAndGroupID(ctx context.Context, userID, groupID int64) (bool, error)
	ExtendExpiry(ctx context.Context, subscriptionID int64, newExpiresAt time.Time) error
	UpdateStatus(ctx context.Context, subscriptionID int64, status string) error
	UpdateNotes(ctx context.Context, subscriptionID int64, notes string) error

	// ActivateWindows 首次使用时原子激活三个窗口。dailyStart 与 periodicStart
	// 由 reset type 计算；仅在周/月锚点相同且三个窗口均未激活时使用。
	ActivateWindows(ctx context.Context, id int64, dailyStart, periodicStart time.Time) error
	// ActivatePendingWindows 仅激活指定且仍为空的窗口；支持各维度独立日历边界。
	ActivatePendingWindows(ctx context.Context, id int64, start time.Time, daily, weekly, monthly bool) error
	// ResetUsageWindows 手动重置所选窗口的用量。dailyStart 与 periodicStart
	// 由应用层按 reset type 计算；request 使用重置时刻，calendar 使用对应日历边界。
	ResetUsageWindows(ctx context.Context, id int64, resetDaily, resetWeekly, resetMonthly bool, dailyStart, periodicStart time.Time) error
	ResetDailyUsage(ctx context.Context, id int64, expectedWindowStart *time.Time, newWindowStart time.Time) error
	ResetWeeklyUsage(ctx context.Context, id int64, expectedWindowStart *time.Time, newWindowStart time.Time) error
	ResetMonthlyUsage(ctx context.Context, id int64, expectedWindowStart *time.Time, newWindowStart time.Time) error
	SetUsage(ctx context.Context, id int64, dailyUsageUSD, weeklyUsageUSD, monthlyUsageUSD float64) error
	IncrementUsage(ctx context.Context, id int64, costUSD float64) error

	ListActiveUserIDsByGroupID(ctx context.Context, groupID int64) ([]int64, error)
	BatchUpdateExpiredStatus(ctx context.Context) ([]ExpiredSubscriptionRef, error)
}
