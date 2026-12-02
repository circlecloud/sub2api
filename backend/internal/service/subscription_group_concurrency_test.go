//go:build unit

package service

import (
	"context"
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type subscriptionConcurrencyUserRepoStub struct {
	users             map[int64]*User
	updateConcurrency []int
}

func newSubscriptionConcurrencyUserRepoStub(users ...*User) *subscriptionConcurrencyUserRepoStub {
	stub := &subscriptionConcurrencyUserRepoStub{users: make(map[int64]*User, len(users))}
	for _, user := range users {
		if user == nil {
			continue
		}
		cp := *user
		stub.users[cp.ID] = &cp
	}
	return stub
}

func (s *subscriptionConcurrencyUserRepoStub) Create(context.Context, *User) error {
	panic("unexpected Create call")
}
func (s *subscriptionConcurrencyUserRepoStub) CreateWithEmailAliasGuard(context.Context, *User) error {
	panic("unexpected CreateWithEmailAliasGuard call")
}
func (s *subscriptionConcurrencyUserRepoStub) GetByEmail(context.Context, string) (*User, error) {
	panic("unexpected GetByEmail call")
}
func (s *subscriptionConcurrencyUserRepoStub) GetFirstAdmin(context.Context) (*User, error) {
	panic("unexpected GetFirstAdmin call")
}
func (s *subscriptionConcurrencyUserRepoStub) Update(context.Context, *User, UserUpdateFields) error {
	panic("unexpected Update call")
}
func (s *subscriptionConcurrencyUserRepoStub) Delete(context.Context, int64) error {
	panic("unexpected Delete call")
}
func (s *subscriptionConcurrencyUserRepoStub) GetUserAvatar(context.Context, int64) (*UserAvatar, error) {
	panic("unexpected GetUserAvatar call")
}
func (s *subscriptionConcurrencyUserRepoStub) UpsertUserAvatar(context.Context, int64, UpsertUserAvatarInput) (*UserAvatar, error) {
	panic("unexpected UpsertUserAvatar call")
}
func (s *subscriptionConcurrencyUserRepoStub) DeleteUserAvatar(context.Context, int64) error {
	panic("unexpected DeleteUserAvatar call")
}
func (s *subscriptionConcurrencyUserRepoStub) List(context.Context, pagination.PaginationParams) ([]User, *pagination.PaginationResult, error) {
	panic("unexpected List call")
}
func (s *subscriptionConcurrencyUserRepoStub) ListWithFilters(context.Context, pagination.PaginationParams, UserListFilters) ([]User, *pagination.PaginationResult, error) {
	panic("unexpected ListWithFilters call")
}
func (s *subscriptionConcurrencyUserRepoStub) GetLatestUsedAtByUserIDs(context.Context, []int64) (map[int64]*time.Time, error) {
	panic("unexpected GetLatestUsedAtByUserIDs call")
}
func (s *subscriptionConcurrencyUserRepoStub) GetLatestUsedAtByUserID(context.Context, int64) (*time.Time, error) {
	panic("unexpected GetLatestUsedAtByUserID call")
}
func (s *subscriptionConcurrencyUserRepoStub) UpdateUserLastActiveAt(context.Context, int64, time.Time) error {
	panic("unexpected UpdateUserLastActiveAt call")
}
func (s *subscriptionConcurrencyUserRepoStub) UpdateBalance(context.Context, int64, float64) error {
	panic("unexpected UpdateBalance call")
}
func (s *subscriptionConcurrencyUserRepoStub) DeductBalance(context.Context, int64, float64) error {
	panic("unexpected DeductBalance call")
}
func (s *subscriptionConcurrencyUserRepoStub) AdjustBalance(context.Context, int64, float64) (BalanceChange, error) {
	panic("unexpected AdjustBalance call")
}
func (s *subscriptionConcurrencyUserRepoStub) SetBalance(context.Context, int64, float64) (BalanceChange, error) {
	panic("unexpected SetBalance call")
}
func (s *subscriptionConcurrencyUserRepoStub) ExistsByEmail(context.Context, string) (bool, error) {
	panic("unexpected ExistsByEmail call")
}
func (s *subscriptionConcurrencyUserRepoStub) ExistsByEmailAlias(context.Context, string) (bool, error) {
	panic("unexpected ExistsByEmailAlias call")
}
func (s *subscriptionConcurrencyUserRepoStub) RemoveGroupFromAllowedGroups(context.Context, int64) (int64, error) {
	panic("unexpected RemoveGroupFromAllowedGroups call")
}
func (s *subscriptionConcurrencyUserRepoStub) AddGroupToAllowedGroups(context.Context, int64, int64) error {
	panic("unexpected AddGroupToAllowedGroups call")
}
func (s *subscriptionConcurrencyUserRepoStub) RemoveGroupFromUserAllowedGroups(context.Context, int64, int64) error {
	panic("unexpected RemoveGroupFromUserAllowedGroups call")
}
func (s *subscriptionConcurrencyUserRepoStub) ListUserAuthIdentities(context.Context, int64) ([]UserAuthIdentityRecord, error) {
	panic("unexpected ListUserAuthIdentities call")
}
func (s *subscriptionConcurrencyUserRepoStub) UnbindUserAuthProvider(context.Context, int64, string) error {
	panic("unexpected UnbindUserAuthProvider call")
}
func (s *subscriptionConcurrencyUserRepoStub) UpdateTotpSecret(context.Context, int64, *string) error {
	panic("unexpected UpdateTotpSecret call")
}
func (s *subscriptionConcurrencyUserRepoStub) EnableTotp(context.Context, int64) error {
	panic("unexpected EnableTotp call")
}
func (s *subscriptionConcurrencyUserRepoStub) DisableTotp(context.Context, int64) error {
	panic("unexpected DisableTotp call")
}

func (s *subscriptionConcurrencyUserRepoStub) GetByID(_ context.Context, id int64) (*User, error) {
	user := s.users[id]
	if user == nil {
		return nil, ErrUserNotFound
	}
	cp := *user
	return &cp, nil
}

func (s *subscriptionConcurrencyUserRepoStub) GetByIDIncludeDeleted(ctx context.Context, id int64) (*User, error) {
	return s.GetByID(ctx, id)
}

func (s *subscriptionConcurrencyUserRepoStub) UpdateConcurrency(_ context.Context, id int64, amount int) error {
	user := s.users[id]
	if user == nil {
		return ErrUserNotFound
	}
	user.Concurrency += amount
	s.updateConcurrency = append(s.updateConcurrency, amount)
	return nil
}

func (s *subscriptionConcurrencyUserRepoStub) BatchSetConcurrency(context.Context, []int64, int) (int, error) {
	panic("unexpected BatchSetConcurrency call")
}

func (s *subscriptionConcurrencyUserRepoStub) BatchAddConcurrency(context.Context, []int64, int) (int, error) {
	panic("unexpected BatchAddConcurrency call")
}

func (s *subscriptionConcurrencyUserRepoStub) BatchUpdateLimits(context.Context, []int64, *int, *int) (int, error) {
	return 0, nil
}

type subscriptionConcurrencySubRepoStub struct {
	userSubRepoNoop
	subs []UserSubscription
}

func (s *subscriptionConcurrencySubRepoStub) GetByID(_ context.Context, id int64) (*UserSubscription, error) {
	for i := range s.subs {
		if s.subs[i].ID == id {
			return &s.subs[i], nil
		}
	}
	return nil, ErrSubscriptionNotFound
}

func (s *subscriptionConcurrencySubRepoStub) ListActiveByUserID(_ context.Context, userID int64) ([]UserSubscription, error) {
	out := make([]UserSubscription, 0)
	now := time.Now()
	for _, sub := range s.subs {
		if sub.UserID == userID && sub.Status == SubscriptionStatusActive && sub.ExpiresAt.After(now) {
			out = append(out, sub)
		}
	}
	return out, nil
}

func (s *subscriptionConcurrencySubRepoStub) GetByUserIDAndGroupID(_ context.Context, userID, groupID int64) (*UserSubscription, error) {
	for i := range s.subs {
		if s.subs[i].UserID == userID && s.subs[i].GroupID == groupID {
			return &s.subs[i], nil
		}
	}
	return nil, ErrSubscriptionNotFound
}

func (s *subscriptionConcurrencySubRepoStub) GetByUserIDAndGroupIDForUpdate(ctx context.Context, userID, groupID int64) (*UserSubscription, error) {
	return s.GetByUserIDAndGroupID(ctx, userID, groupID)
}

func (s *subscriptionConcurrencySubRepoStub) UpdateStatus(_ context.Context, id int64, status string) error {
	for i := range s.subs {
		if s.subs[i].ID == id {
			s.subs[i].Status = status
			return nil
		}
	}
	return ErrSubscriptionNotFound
}

func (s *subscriptionConcurrencySubRepoStub) ExtendExpiry(_ context.Context, id int64, expiresAt time.Time) error {
	for i := range s.subs {
		if s.subs[i].ID == id {
			s.subs[i].ExpiresAt = expiresAt
			return nil
		}
	}
	return ErrSubscriptionNotFound
}

func (s *subscriptionConcurrencySubRepoStub) UpdateNotes(_ context.Context, id int64, notes string) error {
	for i := range s.subs {
		if s.subs[i].ID == id {
			s.subs[i].Notes = notes
			return nil
		}
	}
	return ErrSubscriptionNotFound
}

func (s *subscriptionConcurrencySubRepoStub) Delete(_ context.Context, id int64) error {
	for i := range s.subs {
		if s.subs[i].ID == id {
			s.subs = append(s.subs[:i], s.subs[i+1:]...)
			return nil
		}
	}
	return ErrSubscriptionNotFound
}

type subscriptionConcurrencyGroupRepoStub struct {
	groupRepoNoop
	groups map[int64]*Group
}

func (s *subscriptionConcurrencyGroupRepoStub) GetByID(_ context.Context, id int64) (*Group, error) {
	group := s.groups[id]
	if group == nil {
		return nil, ErrGroupNotFound
	}
	cp := *group
	return &cp, nil
}

type subscriptionConcurrencyAuthInvalidatorStub struct {
	userIDs []int64
}

func (s *subscriptionConcurrencyAuthInvalidatorStub) InvalidateAuthCacheByKey(context.Context, string) {
}
func (s *subscriptionConcurrencyAuthInvalidatorStub) InvalidateAuthCacheByGroupID(context.Context, int64) {
}
func (s *subscriptionConcurrencyAuthInvalidatorStub) InvalidateAuthCacheByUserID(_ context.Context, userID int64) {
	s.userIDs = append(s.userIDs, userID)
}

type subscriptionConcurrencyRedeemRepoStub struct {
	created []RedeemCode
	err     error
}

func (s *subscriptionConcurrencyRedeemRepoStub) Create(_ context.Context, code *RedeemCode) error {
	if s.err != nil {
		return s.err
	}
	if code != nil {
		cp := *code
		s.created = append(s.created, cp)
	}
	return nil
}
func (s *subscriptionConcurrencyRedeemRepoStub) CreateBatch(context.Context, []RedeemCode) error {
	panic("unexpected CreateBatch call")
}
func (s *subscriptionConcurrencyRedeemRepoStub) GetByID(context.Context, int64) (*RedeemCode, error) {
	panic("unexpected GetByID call")
}
func (s *subscriptionConcurrencyRedeemRepoStub) GetByCode(context.Context, string) (*RedeemCode, error) {
	panic("unexpected GetByCode call")
}
func (s *subscriptionConcurrencyRedeemRepoStub) Update(context.Context, *RedeemCode) error {
	panic("unexpected Update call")
}
func (s *subscriptionConcurrencyRedeemRepoStub) BatchUpdate(context.Context, []int64, RedeemCodeBatchUpdateFields) (int64, error) {
	panic("unexpected BatchUpdate call")
}
func (s *subscriptionConcurrencyRedeemRepoStub) Delete(context.Context, int64) error {
	panic("unexpected Delete call")
}
func (s *subscriptionConcurrencyRedeemRepoStub) Use(context.Context, int64, int64) error {
	panic("unexpected Use call")
}
func (s *subscriptionConcurrencyRedeemRepoStub) List(context.Context, pagination.PaginationParams) ([]RedeemCode, *pagination.PaginationResult, error) {
	panic("unexpected List call")
}
func (s *subscriptionConcurrencyRedeemRepoStub) ListWithFilters(context.Context, pagination.PaginationParams, string, string, string) ([]RedeemCode, *pagination.PaginationResult, error) {
	panic("unexpected ListWithFilters call")
}
func (s *subscriptionConcurrencyRedeemRepoStub) ListByUser(context.Context, int64, int) ([]RedeemCode, error) {
	panic("unexpected ListByUser call")
}
func (s *subscriptionConcurrencyRedeemRepoStub) ListByUserPaginated(context.Context, int64, pagination.PaginationParams, string) ([]RedeemCode, *pagination.PaginationResult, error) {
	panic("unexpected ListByUserPaginated call")
}
func (s *subscriptionConcurrencyRedeemRepoStub) SumPositiveBalanceByUser(context.Context, int64) (float64, error) {
	panic("unexpected SumPositiveBalanceByUser call")
}

func TestSubscriptionService_RecalculateUserConcurrency_UsesMaxActiveSubscriptionGroupConcurrency(t *testing.T) {
	userRepo := newSubscriptionConcurrencyUserRepoStub(&User{ID: 42, Concurrency: 1})
	subRepo := &subscriptionConcurrencySubRepoStub{subs: []UserSubscription{
		{UserID: 42, GroupID: 1, Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour)},
		{UserID: 42, GroupID: 2, Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour)},
		{UserID: 42, GroupID: 3, Status: SubscriptionStatusExpired, ExpiresAt: time.Now().Add(time.Hour)},
	}}
	groupRepo := &subscriptionConcurrencyGroupRepoStub{groups: map[int64]*Group{
		1: {ID: 1, Name: "Basic", SubscriptionConcurrency: 4},
		2: {ID: 2, Name: "Pro", SubscriptionConcurrency: 9},
		3: {ID: 3, Name: "Max", SubscriptionConcurrency: 99},
	}}
	invalidator := &subscriptionConcurrencyAuthInvalidatorStub{}
	redeemRepo := &subscriptionConcurrencyRedeemRepoStub{}
	svc := NewSubscriptionService(groupRepo, subRepo, nil, nil, nil,
		WithSubscriptionConcurrencyDependencies(userRepo, nil, invalidator, redeemRepo),
	)

	err := svc.RecalculateUserConcurrency(context.Background(), 42)

	require.NoError(t, err)
	require.Equal(t, []int{8}, userRepo.updateConcurrency)
	require.Equal(t, 9, userRepo.users[42].Concurrency)
	require.Equal(t, []int64{42}, invalidator.userIDs)
	require.Len(t, redeemRepo.created, 1)
	require.Equal(t, AdjustmentTypeSystemConcurrency, redeemRepo.created[0].Type)
	require.Equal(t, float64(8), redeemRepo.created[0].Value)
	require.Equal(t, StatusUsed, redeemRepo.created[0].Status)
	require.NotNil(t, redeemRepo.created[0].UsedBy)
	require.Equal(t, int64(42), *redeemRepo.created[0].UsedBy)
	require.NotNil(t, redeemRepo.created[0].UsedAt)
	require.Equal(t, "订阅: Pro", redeemRepo.created[0].Notes)
}

func TestSubscriptionService_RecalculateUserConcurrency_FallsBackToDefaultWithoutActiveConcurrency(t *testing.T) {
	userRepo := newSubscriptionConcurrencyUserRepoStub(&User{ID: 7, Concurrency: 11})
	subRepo := &subscriptionConcurrencySubRepoStub{subs: []UserSubscription{
		{UserID: 7, GroupID: 1, Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour)},
	}}
	groupRepo := &subscriptionConcurrencyGroupRepoStub{groups: map[int64]*Group{
		1: {ID: 1, SubscriptionConcurrency: 0},
	}}
	invalidator := &subscriptionConcurrencyAuthInvalidatorStub{}
	settingSvc := NewSettingService(newMockSettingRepo(), &config.Config{Default: config.DefaultConfig{UserConcurrency: 3}})
	svc := NewSubscriptionService(groupRepo, subRepo, nil, nil, nil,
		WithSubscriptionConcurrencyDependencies(userRepo, settingSvc, invalidator),
	)

	err := svc.RecalculateUserConcurrency(context.Background(), 7)

	require.NoError(t, err)
	require.Equal(t, []int{-8}, userRepo.updateConcurrency)
	require.Equal(t, []int64{7}, invalidator.userIDs)
}

func TestSubscriptionService_RecalculateUserConcurrency_RecordFailureDoesNotFail(t *testing.T) {
	userRepo := newSubscriptionConcurrencyUserRepoStub(&User{ID: 42, Concurrency: 1})
	subRepo := &subscriptionConcurrencySubRepoStub{subs: []UserSubscription{
		{UserID: 42, GroupID: 10, Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour)},
	}}
	groupRepo := &subscriptionConcurrencyGroupRepoStub{groups: map[int64]*Group{
		10: {ID: 10, Name: "Pro", SubscriptionConcurrency: 9},
	}}
	invalidator := &subscriptionConcurrencyAuthInvalidatorStub{}
	redeemRepo := &subscriptionConcurrencyRedeemRepoStub{err: errors.New("record failed")}
	svc := NewSubscriptionService(groupRepo, subRepo, nil, nil, nil,
		WithSubscriptionConcurrencyDependencies(userRepo, nil, invalidator, redeemRepo),
	)

	err := svc.RecalculateUserConcurrency(context.Background(), 42)

	require.NoError(t, err)
	require.Equal(t, []int{8}, userRepo.updateConcurrency)
	require.Equal(t, []int64{42}, invalidator.userIDs)
	require.Empty(t, redeemRepo.created)
}

func TestSubscriptionService_RecalculateUserConcurrency_SkipsWriteAndAuthInvalidationWhenUnchanged(t *testing.T) {
	userRepo := newSubscriptionConcurrencyUserRepoStub(&User{ID: 8, Concurrency: 5})
	subRepo := &subscriptionConcurrencySubRepoStub{subs: []UserSubscription{
		{UserID: 8, GroupID: 1, Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour)},
	}}
	groupRepo := &subscriptionConcurrencyGroupRepoStub{groups: map[int64]*Group{
		1: {ID: 1, SubscriptionConcurrency: 5},
	}}
	invalidator := &subscriptionConcurrencyAuthInvalidatorStub{}
	redeemRepo := &subscriptionConcurrencyRedeemRepoStub{}
	svc := NewSubscriptionService(groupRepo, subRepo, nil, nil, nil,
		WithSubscriptionConcurrencyDependencies(userRepo, nil, invalidator, redeemRepo),
	)

	err := svc.RecalculateUserConcurrency(context.Background(), 8)

	require.NoError(t, err)
	require.Empty(t, userRepo.updateConcurrency)
	require.Empty(t, invalidator.userIDs)
	require.Empty(t, redeemRepo.created)
}

type adminSubscriptionConcurrencySubRepoStub struct {
	userSubRepoNoop
	activeUserIDsByGroup map[int64][]int64
}

func (s *adminSubscriptionConcurrencySubRepoStub) ListActiveUserIDsByGroupID(_ context.Context, groupID int64) ([]int64, error) {
	ids := append([]int64(nil), s.activeUserIDsByGroup[groupID]...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, nil
}

type adminSubscriptionConcurrencyRecalculatorStub struct {
	userIDs []int64
	errs    map[int64]error
}

func (s *adminSubscriptionConcurrencyRecalculatorStub) RecalculateUserConcurrency(_ context.Context, userID int64, _ ...SubscriptionConcurrencyAdjustmentOption) error {
	s.userIDs = append(s.userIDs, userID)
	if s.errs != nil {
		return s.errs[userID]
	}
	return nil
}

func TestAdminService_UpdateGroup_RecalculatesUsersWhenSubscriptionConcurrencyChanges(t *testing.T) {
	existing := &Group{ID: 10, Name: "sub", SubscriptionConcurrency: 2}
	groupRepo := &groupRepoStubForAdmin{getByID: existing}
	subRepo := &adminSubscriptionConcurrencySubRepoStub{activeUserIDsByGroup: map[int64][]int64{10: {102, 101, 101}}}
	recalculator := &adminSubscriptionConcurrencyRecalculatorStub{}
	svc := &adminServiceImpl{groupRepo: groupRepo, userSubRepo: subRepo, subscriptionConcurrencyRecalculator: recalculator}
	newConcurrency := 6

	_, err := svc.UpdateGroup(context.Background(), 10, &UpdateGroupInput{SubscriptionConcurrency: &newConcurrency})

	require.NoError(t, err)
	require.Equal(t, 6, groupRepo.updated.SubscriptionConcurrency)
	require.Equal(t, []int64{101, 102}, recalculator.userIDs)
}

func TestAdminService_RecalculateActiveSubscriptionUsersForGroup_ReturnsAggregateErrorAndContinues(t *testing.T) {
	subRepo := &adminSubscriptionConcurrencySubRepoStub{activeUserIDsByGroup: map[int64][]int64{10: {101, 102, 103}}}
	recalculator := &adminSubscriptionConcurrencyRecalculatorStub{errs: map[int64]error{
		101: errors.New("first failed"),
		103: errors.New("third failed"),
	}}
	svc := &adminServiceImpl{userSubRepo: subRepo, subscriptionConcurrencyRecalculator: recalculator}

	err := svc.recalculateActiveSubscriptionUsersForGroup(context.Background(), 10)

	require.Error(t, err)
	require.Contains(t, err.Error(), "user 101")
	require.Contains(t, err.Error(), "user 103")
	require.Equal(t, []int64{101, 102, 103}, recalculator.userIDs)
}

func TestAdminService_UpdateGroup_TreatsRecalculateFailureAsBestEffort(t *testing.T) {
	existing := &Group{ID: 10, Name: "sub", SubscriptionConcurrency: 2}
	groupRepo := &groupRepoStubForAdmin{getByID: existing}
	subRepo := &adminSubscriptionConcurrencySubRepoStub{activeUserIDsByGroup: map[int64][]int64{10: {101}}}
	recalculator := &adminSubscriptionConcurrencyRecalculatorStub{errs: map[int64]error{101: errors.New("recalculate failed")}}
	svc := &adminServiceImpl{groupRepo: groupRepo, userSubRepo: subRepo, subscriptionConcurrencyRecalculator: recalculator}
	newConcurrency := 6

	updated, err := svc.UpdateGroup(context.Background(), 10, &UpdateGroupInput{SubscriptionConcurrency: &newConcurrency})

	require.NoError(t, err)
	require.NotNil(t, updated)
	require.Equal(t, []int64{101}, recalculator.userIDs)
}

func TestAdminService_UpdateGroup_DoesNotRecalculateWhenSubscriptionConcurrencyUnchanged(t *testing.T) {
	existing := &Group{ID: 10, Name: "sub", SubscriptionConcurrency: 6}
	groupRepo := &groupRepoStubForAdmin{getByID: existing}
	subRepo := &adminSubscriptionConcurrencySubRepoStub{activeUserIDsByGroup: map[int64][]int64{10: {101}}}
	recalculator := &adminSubscriptionConcurrencyRecalculatorStub{}
	svc := &adminServiceImpl{groupRepo: groupRepo, userSubRepo: subRepo, subscriptionConcurrencyRecalculator: recalculator}
	newConcurrency := 6

	_, err := svc.UpdateGroup(context.Background(), 10, &UpdateGroupInput{SubscriptionConcurrency: &newConcurrency})

	require.NoError(t, err)
	require.Empty(t, recalculator.userIDs)
}

func TestSubscriptionService_AssignSubscription_TreatsRecalculateFailureAsBestEffort(t *testing.T) {
	groupRepo := &subscriptionConcurrencyGroupRepoStub{groups: map[int64]*Group{10: {ID: 10, SubscriptionType: SubscriptionTypeSubscription, SubscriptionConcurrency: 9}}}
	subRepo := newSubscriptionUserSubRepoStub()
	userRepo := newSubscriptionConcurrencyUserRepoStub(&User{ID: 42, Concurrency: 1})
	svc := NewSubscriptionService(groupRepo, subRepo, nil, nil, nil,
		WithSubscriptionConcurrencyDependencies(userRepo, nil, nil),
	)

	sub, err := svc.AssignSubscription(context.Background(), &AssignSubscriptionInput{UserID: 404, GroupID: 10, ValidityDays: 30})

	require.NoError(t, err)
	require.NotNil(t, sub)
}

func TestSubscriptionService_ExpireSubscriptionNow_RecordsConcurrencyAdjustment(t *testing.T) {
	userRepo := newSubscriptionConcurrencyUserRepoStub(&User{ID: 42, Concurrency: 9})
	subRepo := &subscriptionConcurrencySubRepoStub{subs: []UserSubscription{
		{ID: 1, UserID: 42, GroupID: 10, Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(24 * time.Hour)},
	}}
	groupRepo := &subscriptionConcurrencyGroupRepoStub{groups: map[int64]*Group{
		10: {ID: 10, Name: "Pro", SubscriptionConcurrency: 9},
	}}
	redeemRepo := &subscriptionConcurrencyRedeemRepoStub{}
	settingSvc := NewSettingService(newMockSettingRepo(), &config.Config{Default: config.DefaultConfig{UserConcurrency: 3}})
	svc := NewSubscriptionService(groupRepo, subRepo, nil, nil, nil,
		WithSubscriptionConcurrencyDependencies(userRepo, settingSvc, nil, redeemRepo),
	)

	_, err := svc.ExpireSubscriptionNow(context.Background(), 1)

	require.NoError(t, err)
	require.Equal(t, []int{-6}, userRepo.updateConcurrency)
	require.Len(t, redeemRepo.created, 1)
}

func TestSubscriptionService_RevokeSubscription_RecordsConcurrencyAdjustment(t *testing.T) {
	userRepo := newSubscriptionConcurrencyUserRepoStub(&User{ID: 42, Concurrency: 9})
	subRepo := &subscriptionConcurrencySubRepoStub{subs: []UserSubscription{
		{ID: 1, UserID: 42, GroupID: 10, Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(24 * time.Hour)},
	}}
	groupRepo := &subscriptionConcurrencyGroupRepoStub{groups: map[int64]*Group{
		10: {ID: 10, Name: "Pro", SubscriptionConcurrency: 9},
	}}
	redeemRepo := &subscriptionConcurrencyRedeemRepoStub{}
	settingSvc := NewSettingService(newMockSettingRepo(), &config.Config{Default: config.DefaultConfig{UserConcurrency: 3}})
	svc := NewSubscriptionService(groupRepo, subRepo, nil, nil, nil,
		WithSubscriptionConcurrencyDependencies(userRepo, settingSvc, nil, redeemRepo),
	)

	err := svc.RevokeSubscription(context.Background(), 1)

	require.NoError(t, err)
	require.Equal(t, []int{-6}, userRepo.updateConcurrency)
	require.Len(t, redeemRepo.created, 2)
	require.Equal(t, RedeemTypeSubscriptionDeduct, redeemRepo.created[0].Type)
	require.Equal(t, AdjustmentTypeSystemConcurrency, redeemRepo.created[1].Type)
	require.Equal(t, float64(-6), redeemRepo.created[1].Value)
}

func TestRedeemService_RedeemNegativeSubscription_RecalculatesUserConcurrencyAfterExpiry(t *testing.T) {
	userRepo := newSubscriptionConcurrencyUserRepoStub(&User{ID: 42, Concurrency: 9})
	subRepo := &subscriptionConcurrencySubRepoStub{subs: []UserSubscription{
		{ID: 1, UserID: 42, GroupID: 10, Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(24 * time.Hour), Notes: "active"},
	}}
	groupRepo := &subscriptionConcurrencyGroupRepoStub{groups: map[int64]*Group{
		10: {ID: 10, Name: "Pro", SubscriptionConcurrency: 9},
	}}
	redeemRepo := &subscriptionConcurrencyRedeemRepoStub{}
	settingSvc := NewSettingService(newMockSettingRepo(), &config.Config{Default: config.DefaultConfig{UserConcurrency: 3}})
	subscriptionSvc := NewSubscriptionService(groupRepo, subRepo, nil, nil, nil,
		WithSubscriptionConcurrencyDependencies(userRepo, settingSvc, nil, redeemRepo),
	)
	redeemSvc := &RedeemService{subscriptionService: subscriptionSvc}

	err := redeemSvc.reduceOrCancelSubscription(context.Background(), 42, 10, 7, "NEG-SUB")

	require.NoError(t, err)
	require.Equal(t, []int{-6}, userRepo.updateConcurrency)
	require.Equal(t, SubscriptionStatusExpired, subRepo.subs[0].Status)
	require.False(t, subRepo.subs[0].ExpiresAt.After(time.Now()))
	require.Len(t, redeemRepo.created, 1)
}

func TestAdminService_DeleteGroup_RecalculatesAffectedUsers(t *testing.T) {
	repo := &groupRepoStub{affectedUserIDs: []int64{102, 101, 101}}
	recalculator := &adminSubscriptionConcurrencyRecalculatorStub{}
	svc := &adminServiceImpl{groupRepo: repo, subscriptionConcurrencyRecalculator: recalculator}

	err := svc.DeleteGroup(context.Background(), 10)

	require.NoError(t, err)
	require.Equal(t, []int64{10}, repo.deleteCalls)
	require.Equal(t, []int64{102, 101}, recalculator.userIDs)
}

func TestAdminService_BulkUpdateGroups_DoesNotRecalculateWhenCopyAccountsFailsAfterSubscriptionConcurrencyChange(t *testing.T) {
	newConcurrency := 8
	repo := &groupRepoStubForAdmin{
		getByIDMap: map[int64]*Group{
			1:  {ID: 1, Name: "target", Platform: PlatformAnthropic, RateMultiplier: 1, Status: StatusActive, SubscriptionConcurrency: 2},
			10: {ID: 10, Name: "source", Platform: PlatformAnthropic, RateMultiplier: 1, Status: StatusActive},
		},
		accountIDsByGroupIDs: map[int64][]int64{10: {101}},
		clearErr:             errors.New("clear failed"),
	}
	subRepo := &adminSubscriptionConcurrencySubRepoStub{activeUserIDsByGroup: map[int64][]int64{1: {201, 201, 202}}}
	recalculator := &adminSubscriptionConcurrencyRecalculatorStub{}
	svc := &adminServiceImpl{groupRepo: repo, userSubRepo: subRepo, subscriptionConcurrencyRecalculator: recalculator}

	result, err := svc.BulkUpdateGroups(context.Background(), &BulkUpdateGroupsInput{
		GroupIDs:  []int64{1},
		FieldMask: []string{"subscription_concurrency", "copy_accounts_from_group_ids"},
		Patch: BulkUpdateGroupPatch{
			SubscriptionConcurrency:  &newConcurrency,
			CopyAccountsFromGroupIDs: []int64{10},
		},
	})

	require.NoError(t, err)
	require.Equal(t, 0, result.Success)
	require.Equal(t, 1, result.Failed)
	require.Equal(t, 8, repo.updates[0].SubscriptionConcurrency)
	require.Empty(t, recalculator.userIDs, "copy 失败后事务应回滚，不应按未生效的订阅并发变更重算")
}

func TestAdminService_CreateGroup_RejectsNegativeSubscriptionConcurrency(t *testing.T) {
	svc := &adminServiceImpl{groupRepo: &groupRepoStubForAdmin{}}

	_, err := svc.CreateGroup(context.Background(), &CreateGroupInput{
		Name:                    "sub",
		RateMultiplier:          1,
		SubscriptionConcurrency: -1,
	})

	require.Error(t, err)
	require.Contains(t, err.Error(), "subscription_concurrency must be >= 0")
}

func TestAdminService_UpdateGroup_RejectsNegativeSubscriptionConcurrency(t *testing.T) {
	existing := &Group{ID: 10, Name: "sub", RateMultiplier: 1, SubscriptionConcurrency: 2}
	negative := -1
	repo := &groupRepoStubForAdmin{getByID: existing}
	svc := &adminServiceImpl{groupRepo: repo}

	_, err := svc.UpdateGroup(context.Background(), 10, &UpdateGroupInput{SubscriptionConcurrency: &negative})

	require.Error(t, err)
	require.Contains(t, err.Error(), "subscription_concurrency must be >= 0")
	require.Nil(t, repo.updated)
}
