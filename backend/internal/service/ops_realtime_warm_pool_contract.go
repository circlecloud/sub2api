package service

import (
	"context"
	"time"
)

// OpsRealtimeGroupRef is the minimal group projection required by warm-pool
// diagnostics when an Ops realtime account index is available.
type OpsRealtimeGroupRef struct {
	GroupID   int64  `json:"group_id"`
	GroupName string `json:"group_name"`
	Platform  string `json:"platform"`
	Status    string `json:"status,omitempty"`
}

// OpsRealtimeAccountCacheEntry is the account projection consumed by the
// warm-pool Ops view. The backing cache implementation is introduced separately.
type OpsRealtimeAccountCacheEntry struct {
	AccountID              int64                  `json:"account_id"`
	AccountName            string                 `json:"account_name"`
	Platform               string                 `json:"platform"`
	Type                   string                 `json:"type"`
	Concurrency            int                    `json:"concurrency"`
	Priority               int                    `json:"priority"`
	Status                 string                 `json:"status"`
	Schedulable            bool                   `json:"schedulable"`
	ErrorMessage           string                 `json:"error_message"`
	AutoPauseOnExpired     bool                   `json:"auto_pause_on_expired"`
	ExpiresAt              *time.Time             `json:"expires_at,omitempty"`
	RateLimitResetAt       *time.Time             `json:"rate_limit_reset_at,omitempty"`
	OverloadUntil          *time.Time             `json:"overload_until,omitempty"`
	TempUnschedulableUntil *time.Time             `json:"temp_unschedulable_until,omitempty"`
	GroupIDs               []int64                `json:"group_ids,omitempty"`
	Groups                 []*OpsRealtimeGroupRef `json:"groups,omitempty"`
}

type OpsRealtimeWarmAccountState struct {
	AccountID         int64      `json:"account_id"`
	State             string     `json:"state"`
	VerifiedAt        *time.Time `json:"verified_at,omitempty"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
	FailUntil         *time.Time `json:"fail_until,omitempty"`
	NetworkErrorAt    *time.Time `json:"network_error_at,omitempty"`
	NetworkErrorUntil *time.Time `json:"network_error_until,omitempty"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

type OpsRealtimeWarmBucketMeta struct {
	GroupID      int64      `json:"group_id"`
	LastAccessAt *time.Time `json:"last_access_at,omitempty"`
	LastRefillAt *time.Time `json:"last_refill_at,omitempty"`
	TakeCount    int64      `json:"take_count"`
}

type OpsRealtimeWarmGlobalState struct {
	TakeCount               int64      `json:"take_count"`
	LastBucketMaintenanceAt *time.Time `json:"last_bucket_maintenance_at,omitempty"`
	LastGlobalMaintenanceAt *time.Time `json:"last_global_maintenance_at,omitempty"`
}

// OpsRealtimeCache exposes the shared account index and warm-pool state used by
// the realtime projector, gateway and Ops diagnostics.
type OpsRealtimeCache interface {
	IsAccountIndexReady(ctx context.Context) (bool, error)
	ReplaceAccounts(ctx context.Context, accounts []*OpsRealtimeAccountCacheEntry) error
	UpsertAccount(ctx context.Context, account *OpsRealtimeAccountCacheEntry) error
	DeleteAccount(ctx context.Context, accountID int64) error
	ListAccountIDs(ctx context.Context, platformFilter string, groupIDFilter *int64) ([]int64, error)
	GetAccounts(ctx context.Context, accountIDs []int64) (map[int64]*OpsRealtimeAccountCacheEntry, error)

	SetWarmAccountState(ctx context.Context, state *OpsRealtimeWarmAccountState) error
	DeleteWarmAccountState(ctx context.Context, accountID int64) error
	GetWarmAccountStates(ctx context.Context, accountIDs []int64) (map[int64]*OpsRealtimeWarmAccountState, error)
	ClearWarmPoolState(ctx context.Context) error

	TouchWarmBucketAccess(ctx context.Context, groupID int64, at time.Time) error
	TouchWarmBucketRefill(ctx context.Context, groupID int64, at time.Time) error
	IncrementWarmBucketTake(ctx context.Context, groupID int64, delta int64) error
	TouchWarmBucketMember(ctx context.Context, groupID int64, memberToken string, touchedAt time.Time) error
	RemoveWarmBucketMember(ctx context.Context, groupID int64, memberToken string) error
	RemoveWarmBucketAccount(ctx context.Context, groupID, accountID int64) error
	RemoveWarmBucket(ctx context.Context, groupID int64) error
	ListWarmBucketGroupIDs(ctx context.Context) ([]int64, error)
	GetWarmBucketMetas(ctx context.Context, groupIDs []int64) (map[int64]*OpsRealtimeWarmBucketMeta, error)
	GetWarmBucketMemberTokens(ctx context.Context, groupID int64, minTouchedAt time.Time) ([]string, error)
	GetWarmBucketMemberTokensByGroups(ctx context.Context, groupIDs []int64, minTouchedAt time.Time) (map[int64][]string, error)

	IncrementWarmGlobalTake(ctx context.Context, delta int64) error
	TouchWarmLastBucketMaintenance(ctx context.Context, at time.Time) error
	TouchWarmLastGlobalMaintenance(ctx context.Context, at time.Time) error
	GetWarmGlobalState(ctx context.Context) (*OpsRealtimeWarmGlobalState, bool, error)
	GetWarmPoolOverviewSnapshot(ctx context.Context) (*OpsOpenAIWarmPoolStats, bool, error)
	SetWarmPoolOverviewSnapshot(ctx context.Context, stats *OpsOpenAIWarmPoolStats, ttl time.Duration) error
	DeleteWarmPoolOverviewSnapshot(ctx context.Context) error
	TryAcquireReconcileLeaderLock(ctx context.Context, owner string, ttl time.Duration) (func(), bool, error)
}
