//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// Stubs
// ---------------------------------------------------------------------------

// userRepoStubForGroupUpdate implements UserRepository for AdminUpdateAPIKeyGroupID tests.
type userRepoStubForGroupUpdate struct {
	addGroupErr    error
	addGroupCalled bool
	addedUserID    int64
	addedGroupID   int64
}

func (s *userRepoStubForGroupUpdate) AddGroupToAllowedGroups(_ context.Context, userID int64, groupID int64) error {
	s.addGroupCalled = true
	s.addedUserID = userID
	s.addedGroupID = groupID
	return s.addGroupErr
}

func (s *userRepoStubForGroupUpdate) Create(context.Context, *User) error { panic("unexpected") }
func (s *userRepoStubForGroupUpdate) CreateWithEmailAliasGuard(context.Context, *User) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) GetByID(context.Context, int64) (*User, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) GetByEmail(context.Context, string) (*User, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) GetFirstAdmin(context.Context) (*User, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) Update(context.Context, *User, UserUpdateFields) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) Delete(context.Context, int64) error { panic("unexpected") }
func (s *userRepoStubForGroupUpdate) GetUserAvatar(context.Context, int64) (*UserAvatar, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) UpsertUserAvatar(context.Context, int64, UpsertUserAvatarInput) (*UserAvatar, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) DeleteUserAvatar(context.Context, int64) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) List(context.Context, pagination.PaginationParams) ([]User, *pagination.PaginationResult, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) ListWithFilters(context.Context, pagination.PaginationParams, UserListFilters) ([]User, *pagination.PaginationResult, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) UpdateBalance(context.Context, int64, float64) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) DeductBalance(context.Context, int64, float64) error {
	panic("unexpected")
}

func (s *userRepoStubForGroupUpdate) AdjustBalance(ctx context.Context, id int64, delta float64) (BalanceChange, error) {
	panic("unexpected AdjustBalance call")
}

func (s *userRepoStubForGroupUpdate) SetBalance(ctx context.Context, id int64, value float64) (BalanceChange, error) {
	panic("unexpected SetBalance call")
}
func (s *userRepoStubForGroupUpdate) UpdateConcurrency(context.Context, int64, int) error {
	panic("unexpected")
}

func (s *userRepoStubForGroupUpdate) BatchSetConcurrency(context.Context, []int64, int) (int, error) {
	return 0, nil
}
func (s *userRepoStubForGroupUpdate) BatchAddConcurrency(context.Context, []int64, int) (int, error) {
	return 0, nil
}
func (s *userRepoStubForGroupUpdate) BatchUpdateLimits(context.Context, []int64, *int, *int) (int, error) {
	return 0, nil
}
func (s *userRepoStubForGroupUpdate) ExistsByEmail(context.Context, string) (bool, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) ExistsByEmailAlias(context.Context, string) (bool, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) RemoveGroupFromAllowedGroups(context.Context, int64) (int64, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) UpdateTotpSecret(context.Context, int64, *string) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) EnableTotp(context.Context, int64) error  { panic("unexpected") }
func (s *userRepoStubForGroupUpdate) DisableTotp(context.Context, int64) error { panic("unexpected") }
func (s *userRepoStubForGroupUpdate) GetByIDIncludeDeleted(ctx context.Context, id int64) (*User, error) {
	panic("unexpected GetByIDIncludeDeleted call")
}
func (s *userRepoStubForGroupUpdate) ListUserAuthIdentities(context.Context, int64) ([]UserAuthIdentityRecord, error) {
	panic("unexpected")
}

func (s *userRepoStubForGroupUpdate) UnbindUserAuthProvider(context.Context, int64, string) error {
	panic("unexpected")
}

func (s *userRepoStubForGroupUpdate) GetLatestUsedAtByUserIDs(context.Context, []int64) (map[int64]*time.Time, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) GetLatestUsedAtByUserID(context.Context, int64) (*time.Time, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) UpdateUserLastActiveAt(context.Context, int64, time.Time) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupUpdate) RemoveGroupFromUserAllowedGroups(context.Context, int64, int64) error {
	panic("unexpected")
}

// apiKeyRepoStubForGroupUpdate implements APIKeyRepository for AdminUpdateAPIKeyGroupID tests.
type apiKeyRepoStubForGroupUpdate struct {
	key       *APIKey
	getErr    error
	updateErr error
	updated   *APIKey // captures what was passed to Update
}

func (s *apiKeyRepoStubForGroupUpdate) GetByID(_ context.Context, _ int64) (*APIKey, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	clone := *s.key
	return &clone, nil
}
func (s *apiKeyRepoStubForGroupUpdate) Update(_ context.Context, key *APIKey, _ APIKeyUpdateFields) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	clone := *key
	s.updated = &clone
	return nil
}

// Unused methods – panic on unexpected call.
func (s *apiKeyRepoStubForGroupUpdate) Create(context.Context, *APIKey) error { panic("unexpected") }
func (s *apiKeyRepoStubForGroupUpdate) GetKeyAndOwnerID(context.Context, int64) (string, int64, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) GetByKey(context.Context, string) (*APIKey, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) GetByKeyForAuth(context.Context, string) (*APIKey, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) Delete(context.Context, int64) error { panic("unexpected") }
func (s *apiKeyRepoStubForGroupUpdate) DeleteWithAudit(context.Context, int64) error {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) ListByUserID(context.Context, int64, pagination.PaginationParams, APIKeyListFilters) ([]APIKey, *pagination.PaginationResult, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) VerifyOwnership(context.Context, int64, []int64) ([]int64, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) CountByUserID(context.Context, int64) (int64, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) ExistsByKey(context.Context, string) (bool, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) ListByGroupID(context.Context, int64, pagination.PaginationParams) ([]APIKey, *pagination.PaginationResult, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) SearchAPIKeys(context.Context, int64, string, int) ([]APIKey, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) ClearGroupIDByGroupID(context.Context, int64) (int64, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) CountByGroupID(context.Context, int64) (int64, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) ListKeysByUserID(context.Context, int64) ([]string, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) ListKeysByGroupID(context.Context, int64) ([]string, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) IncrementQuotaUsed(context.Context, int64, float64) (float64, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) UpdateLastUsed(context.Context, int64, time.Time) error {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) IncrementRateLimitUsage(context.Context, int64, float64) error {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) ResetRateLimitWindows(context.Context, int64) error {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) GetRateLimitData(context.Context, int64) (*APIKeyRateLimitData, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupUpdate) UpdateGroupIDByUserAndGroup(context.Context, int64, int64, int64) (int64, error) {
	panic("unexpected")
}

// groupRepoStubForGroupUpdate implements GroupRepository for AdminUpdateAPIKeyGroupID tests.
type groupRepoStubForGroupUpdate struct {
	group          *Group
	groupsByID     map[int64]*Group
	getErr         error
	lastGetByIDArg int64
}

func (s *groupRepoStubForGroupUpdate) GetByID(_ context.Context, id int64) (*Group, error) {
	s.lastGetByIDArg = id
	if s.getErr != nil {
		return nil, s.getErr
	}
	group := s.group
	if s.groupsByID != nil {
		if mapped, ok := s.groupsByID[id]; ok {
			group = mapped
		}
	}
	clone := *group
	return &clone, nil
}

// Unused methods – panic on unexpected call.
func (s *groupRepoStubForGroupUpdate) Create(context.Context, *Group) error { panic("unexpected") }
func (s *groupRepoStubForGroupUpdate) GetByIDLite(context.Context, int64) (*Group, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupUpdate) Update(context.Context, *Group) error { panic("unexpected") }
func (s *groupRepoStubForGroupUpdate) Delete(context.Context, int64) error  { panic("unexpected") }
func (s *groupRepoStubForGroupUpdate) DeleteCascade(context.Context, int64) ([]int64, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupUpdate) List(context.Context, pagination.PaginationParams) ([]Group, *pagination.PaginationResult, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupUpdate) ListWithFilters(context.Context, pagination.PaginationParams, string, string, string, *bool) ([]Group, *pagination.PaginationResult, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupUpdate) ListActive(context.Context) ([]Group, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupUpdate) ListActiveByPlatform(context.Context, string) ([]Group, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupUpdate) ExistsByName(context.Context, string) (bool, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupUpdate) GetAccountCount(context.Context, int64) (int64, int64, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupUpdate) DeleteAccountGroupsByGroupID(context.Context, int64) (int64, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupUpdate) GetAccountIDsByGroupIDs(context.Context, []int64) ([]int64, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupUpdate) BindAccountsToGroup(context.Context, int64, []int64) error {
	panic("unexpected")
}
func (s *groupRepoStubForGroupUpdate) UpdateSortOrders(context.Context, []GroupSortOrderUpdate) error {
	panic("unexpected")
}

type userSubRepoStubForGroupUpdate struct {
	userSubRepoNoop
	getActiveSub  *UserSubscription
	getActiveErr  error
	called        bool
	calledUserID  int64
	calledGroupID int64
}

func (s *userSubRepoStubForGroupUpdate) GetActiveByUserIDAndGroupID(_ context.Context, userID, groupID int64) (*UserSubscription, error) {
	s.called = true
	s.calledUserID = userID
	s.calledGroupID = groupID
	if s.getActiveErr != nil {
		return nil, s.getActiveErr
	}
	if s.getActiveSub == nil {
		return nil, ErrSubscriptionNotFound
	}
	clone := *s.getActiveSub
	return &clone, nil
}

type apiKeyGroupRouteRepoStubForAdminUpdate struct {
	currentRoute    *APIKeyGroupRoute
	enableIDs       []int64
	enableErr       error
	disableCalled   bool
	disableID       int64
	disableFallback int64
	unbindCalled    bool
	unbindID        int64
}

func (s *apiKeyGroupRouteRepoStubForAdminUpdate) EnableByAPIKeyID(_ context.Context, apiKeyID int64, groupIDs []int64) error {
	if s.enableErr != nil {
		return s.enableErr
	}
	s.enableIDs = append([]int64(nil), groupIDs...)
	s.currentRoute = &APIKeyGroupRoute{APIKeyID: apiKeyID, GroupIDs: append([]int64(nil), groupIDs...)}
	return nil
}
func (s *apiKeyGroupRouteRepoStubForAdminUpdate) DisableByAPIKeyID(_ context.Context, apiKeyID int64, fallbackGroupID int64) error {
	s.disableCalled = true
	s.disableID = apiKeyID
	s.disableFallback = fallbackGroupID
	if fallbackGroupID <= 0 {
		return errors.New("fallback group id must be non-zero")
	}
	s.currentRoute = nil
	return nil
}
func (s *apiKeyGroupRouteRepoStubForAdminUpdate) UnbindByAPIKeyID(_ context.Context, apiKeyID int64) error {
	s.unbindCalled = true
	s.unbindID = apiKeyID
	s.currentRoute = nil
	return nil
}
func (s *apiKeyGroupRouteRepoStubForAdminUpdate) GetByAPIKeyID(context.Context, int64) (*APIKeyGroupRoute, error) {
	return s.currentRoute, nil
}
func (s *apiKeyGroupRouteRepoStubForAdminUpdate) GetByAPIKeyIDs(context.Context, []int64) (map[int64]*APIKeyGroupRoute, error) {
	return nil, nil
}
func (s *apiKeyGroupRouteRepoStubForAdminUpdate) ListAPIKeyIDsByGroupID(context.Context, int64) ([]int64, error) {
	return nil, nil
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestAdminService_AdminUpdateAPIKeyGroupID_KeyNotFound(t *testing.T) {
	repo := &apiKeyRepoStubForGroupUpdate{getErr: ErrAPIKeyNotFound}
	svc := &adminServiceImpl{apiKeyRepo: repo}

	_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 999, int64Ptr(1), nil, nil)
	require.ErrorIs(t, err, ErrAPIKeyNotFound)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_NilGroupID_NoOp(t *testing.T) {
	existing := &APIKey{ID: 1, Key: "sk-test", GroupID: int64Ptr(5)}
	repo := &apiKeyRepoStubForGroupUpdate{key: existing}
	svc := &adminServiceImpl{apiKeyRepo: repo}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, nil, nil, nil)
	require.NoError(t, err)
	require.Equal(t, int64(1), got.APIKey.ID)
	// Update should NOT have been called (updated stays nil)
	require.Nil(t, repo.updated)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_EnableMultiGroupRoute(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test"}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{groupsByID: map[int64]*Group{
		10: {ID: 10, Name: "Claude", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, Platform: PlatformAnthropic},
		11: {ID: 11, Name: "Kiro", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, Platform: PlatformKiro},
	}}
	routeRepo := &apiKeyGroupRouteRepoStubForAdminUpdate{}
	cache := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, groupRouteRepo: routeRepo, authCacheInvalidator: cache}
	enabled := true
	ids := []int64{10, 11}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, nil, &enabled, &ids)

	require.NoError(t, err)
	require.Equal(t, []int64{10, 11}, routeRepo.enableIDs)
	require.NotNil(t, got.APIKey.GroupID)
	require.Equal(t, int64(10), *got.APIKey.GroupID)
	require.NotNil(t, got.APIKey.GroupRoute)
	require.Equal(t, []int64{10, 11}, got.APIKey.GroupRoute.GroupIDs)
	require.Equal(t, []string{"sk-test"}, cache.keys)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_EnableMultiGroupRouteAllowsMixedInterfacesInOrder(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test"}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{groupsByID: map[int64]*Group{
		10: {ID: 10, Name: "OpenAI", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, Platform: PlatformOpenAI},
		11: {ID: 11, Name: "Gemini", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, Platform: PlatformGemini},
	}}
	routeRepo := &apiKeyGroupRouteRepoStubForAdminUpdate{}
	cache := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, groupRouteRepo: routeRepo, authCacheInvalidator: cache}
	enabled := true
	ids := []int64{11, 10}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, nil, &enabled, &ids)

	require.NoError(t, err)
	require.Equal(t, []int64{11, 10}, routeRepo.enableIDs)
	require.NotNil(t, got.APIKey.GroupRoute)
	require.Equal(t, []int64{11, 10}, got.APIKey.GroupRoute.GroupIDs)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_DisableMultiGroupRouteUsesFallback(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", GroupID: int64Ptr(10)}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 11, Status: StatusActive, Platform: PlatformAnthropic}}
	routeRepo := &apiKeyGroupRouteRepoStubForAdminUpdate{currentRoute: &APIKeyGroupRoute{APIKeyID: 1, GroupIDs: []int64{10, 11}}}
	cache := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, groupRouteRepo: routeRepo, authCacheInvalidator: cache}
	disabled := false

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(11), &disabled, nil)

	require.NoError(t, err)
	require.Equal(t, int64(1), routeRepo.disableID)
	require.Equal(t, int64(11), routeRepo.disableFallback)
	require.Nil(t, got.APIKey.GroupRoute)
	require.Equal(t, int64(11), *got.APIKey.GroupID)
	require.Equal(t, []string{"sk-test"}, cache.keys)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_ChangingPrimaryReordersExistingRoute(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", GroupID: int64Ptr(10)}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{groupsByID: map[int64]*Group{
		10: {ID: 10, Status: StatusActive, Platform: PlatformAnthropic},
		11: {ID: 11, Status: StatusActive, Platform: PlatformKiro},
	}}
	routeRepo := &apiKeyGroupRouteRepoStubForAdminUpdate{currentRoute: &APIKeyGroupRoute{APIKeyID: 1, GroupIDs: []int64{10, 11}}}
	cache := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, groupRouteRepo: routeRepo, authCacheInvalidator: cache}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(11), nil, nil)

	require.NoError(t, err)
	require.Equal(t, []int64{11, 10}, routeRepo.enableIDs)
	require.Equal(t, []int64{11, 10}, got.APIKey.GroupRoute.GroupIDs)
	require.Equal(t, int64(11), *got.APIKey.GroupID)
	require.Equal(t, []string{"sk-test"}, cache.keys)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_UnbindExistingRoute(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", GroupID: int64Ptr(10), GroupRoute: &APIKeyGroupRoute{APIKeyID: 1, GroupIDs: []int64{10, 11}}}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	routeRepo := &apiKeyGroupRouteRepoStubForAdminUpdate{currentRoute: &APIKeyGroupRoute{APIKeyID: 1, GroupIDs: []int64{10, 11}}}
	cache := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRouteRepo: routeRepo, authCacheInvalidator: cache}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(0), nil, nil)

	require.NoError(t, err)
	require.False(t, routeRepo.disableCalled, "解绑不能传入非法 fallback 调用 DisableByAPIKeyID")
	require.True(t, routeRepo.unbindCalled)
	require.Equal(t, int64(1), routeRepo.unbindID)
	require.Nil(t, got.APIKey.GroupID)
	require.Nil(t, got.APIKey.GroupRoute)
	require.Nil(t, apiKeyRepo.updated, "route repository owns the atomic route + group_id mutation")
	require.Equal(t, []string{"sk-test"}, cache.keys)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_Unbind(t *testing.T) {
	existing := &APIKey{ID: 1, Key: "sk-test", GroupID: int64Ptr(5), Group: &Group{ID: 5, Name: "Old"}}
	repo := &apiKeyRepoStubForGroupUpdate{key: existing}
	cache := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{apiKeyRepo: repo, authCacheInvalidator: cache}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(0), nil, nil)
	require.NoError(t, err)
	require.Nil(t, got.APIKey.GroupID, "group_id should be nil after unbind")
	require.Nil(t, got.APIKey.Group, "group object should be nil after unbind")
	require.NotNil(t, repo.updated, "Update should have been called")
	require.Nil(t, repo.updated.GroupID)
	require.Equal(t, []string{"sk-test"}, cache.keys, "cache should be invalidated")
}

func TestAdminService_AdminUpdateAPIKeyGroupID_BindActiveGroup(t *testing.T) {
	existing := &APIKey{ID: 1, Key: "sk-test", GroupID: nil}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Name: "Pro", Status: StatusActive}}
	cache := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, authCacheInvalidator: cache}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(10), nil, nil)
	require.NoError(t, err)
	require.NotNil(t, got.APIKey.GroupID)
	require.Equal(t, int64(10), *got.APIKey.GroupID)
	require.Equal(t, int64(10), *apiKeyRepo.updated.GroupID)
	require.Equal(t, []string{"sk-test"}, cache.keys)
	// M3: verify correct group ID was passed to repo
	require.Equal(t, int64(10), groupRepo.lastGetByIDArg)
	// C1 fix: verify Group object is populated
	require.NotNil(t, got.APIKey.Group)
	require.Equal(t, "Pro", got.APIKey.Group.Name)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_SameGroup_Idempotent(t *testing.T) {
	existing := &APIKey{ID: 1, Key: "sk-test", GroupID: int64Ptr(10), Group: &Group{ID: 10, Name: "Pro"}}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Name: "Pro", Status: StatusActive}}
	cache := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, authCacheInvalidator: cache}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(10), nil, nil)
	require.NoError(t, err)
	require.NotNil(t, got.APIKey.GroupID)
	require.Equal(t, int64(10), *got.APIKey.GroupID)
	// Update is still called (current impl doesn't short-circuit on same group)
	require.NotNil(t, apiKeyRepo.updated)
	require.Equal(t, []string{"sk-test"}, cache.keys)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_GroupNotFound(t *testing.T) {
	existing := &APIKey{ID: 1, Key: "sk-test"}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{getErr: ErrGroupNotFound}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo}

	_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(99), nil, nil)
	require.ErrorIs(t, err, ErrGroupNotFound)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_GroupNotActive(t *testing.T) {
	existing := &APIKey{ID: 1, Key: "sk-test"}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 5, Status: StatusDisabled}}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo}

	_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(5), nil, nil)
	require.Error(t, err)
	require.Equal(t, "GROUP_NOT_ACTIVE", infraerrors.Reason(err))
}

func TestAdminService_AdminUpdateAPIKeyGroupID_UpdateFails(t *testing.T) {
	existing := &APIKey{ID: 1, Key: "sk-test", GroupID: int64Ptr(3)}
	repo := &apiKeyRepoStubForGroupUpdate{key: existing, updateErr: errors.New("db write error")}
	svc := &adminServiceImpl{apiKeyRepo: repo}

	_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(0), nil, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "update api key")
}

func TestAdminService_AdminUpdateAPIKeyGroupID_NegativeGroupID(t *testing.T) {
	existing := &APIKey{ID: 1, Key: "sk-test"}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo}

	_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(-5), nil, nil)
	require.Error(t, err)
	require.Equal(t, "INVALID_GROUP_ID", infraerrors.Reason(err))
}

func TestAdminService_AdminUpdateAPIKeyGroupID_PointerIsolation(t *testing.T) {
	existing := &APIKey{ID: 1, Key: "sk-test", GroupID: nil}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Name: "Pro", Status: StatusActive}}
	cache := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, authCacheInvalidator: cache}

	inputGID := int64(10)
	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, &inputGID, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, got.APIKey.GroupID)
	// Mutating the input pointer must NOT affect the stored value
	inputGID = 999
	require.Equal(t, int64(10), *got.APIKey.GroupID)
	require.Equal(t, int64(10), *apiKeyRepo.updated.GroupID)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_NilCacheInvalidator(t *testing.T) {
	existing := &APIKey{ID: 1, Key: "sk-test"}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 7, Status: StatusActive}}
	// authCacheInvalidator is nil – should not panic
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(7), nil, nil)
	require.NoError(t, err)
	require.NotNil(t, got.APIKey.GroupID)
	require.Equal(t, int64(7), *got.APIKey.GroupID)
}

// ---------------------------------------------------------------------------
// Tests: AllowedGroup auto-sync
// ---------------------------------------------------------------------------

func TestAdminService_AdminUpdateAPIKeyGroupID_ExclusiveGroup_AddsAllowedGroup(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", GroupID: nil}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Name: "Exclusive", Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard}}
	userRepo := &userRepoStubForGroupUpdate{}
	cache := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo, authCacheInvalidator: cache}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(10), nil, nil)
	require.NoError(t, err)
	require.NotNil(t, got.APIKey.GroupID)
	require.Equal(t, int64(10), *got.APIKey.GroupID)
	// 验证 AddGroupToAllowedGroups 被调用，且参数正确
	require.True(t, userRepo.addGroupCalled)
	require.Equal(t, int64(42), userRepo.addedUserID)
	require.Equal(t, int64(10), userRepo.addedGroupID)
	// 验证 result 标记了自动授权
	require.True(t, got.AutoGrantedGroupAccess)
	require.NotNil(t, got.GrantedGroupID)
	require.Equal(t, int64(10), *got.GrantedGroupID)
	require.Equal(t, "Exclusive", got.GrantedGroupName)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_ExclusiveGroupAlreadyAllowedDoesNotGrantAgain(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", User: &User{ID: 42, AllowedGroups: []int64{10}}}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Name: "Exclusive", Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard}}
	userRepo := &userRepoStubForGroupUpdate{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(10), nil, nil)

	require.NoError(t, err)
	require.False(t, userRepo.addGroupCalled)
	require.False(t, got.AutoGrantedGroupAccess)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_NonExclusiveGroup_NoAllowedGroupUpdate(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", GroupID: nil}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Name: "Public", Status: StatusActive, IsExclusive: false, SubscriptionType: SubscriptionTypeStandard}}
	userRepo := &userRepoStubForGroupUpdate{}
	cache := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo, authCacheInvalidator: cache}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(10), nil, nil)
	require.NoError(t, err)
	require.NotNil(t, got.APIKey.GroupID)
	// 非专属分组不触发 AddGroupToAllowedGroups
	require.False(t, userRepo.addGroupCalled)
	require.False(t, got.AutoGrantedGroupAccess)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_SubscriptionGroup_Blocked(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", GroupID: nil}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Name: "Sub", Status: StatusActive, IsExclusive: false, SubscriptionType: SubscriptionTypeSubscription}}
	userRepo := &userRepoStubForGroupUpdate{}
	userSubRepo := &userSubRepoStubForGroupUpdate{getActiveErr: ErrSubscriptionNotFound}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo, userSubRepo: userSubRepo}

	// 无有效订阅时应拒绝绑定
	_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(10), nil, nil)
	require.Error(t, err)
	require.Equal(t, "SUBSCRIPTION_REQUIRED", infraerrors.Reason(err))
	require.True(t, userSubRepo.called)
	require.Equal(t, int64(42), userSubRepo.calledUserID)
	require.Equal(t, int64(10), userSubRepo.calledGroupID)
	require.False(t, userRepo.addGroupCalled)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_SubscriptionGroup_RequiresRepo(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", GroupID: nil}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Name: "Sub", Status: StatusActive, IsExclusive: false, SubscriptionType: SubscriptionTypeSubscription}}
	userRepo := &userRepoStubForGroupUpdate{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo}

	_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(10), nil, nil)
	require.Error(t, err)
	require.Equal(t, "SUBSCRIPTION_REPOSITORY_UNAVAILABLE", infraerrors.Reason(err))
	require.False(t, userRepo.addGroupCalled)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_SubscriptionGroup_AllowsActiveSubscription(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", GroupID: nil}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Name: "Sub", Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeSubscription}}
	userRepo := &userRepoStubForGroupUpdate{}
	userSubRepo := &userSubRepoStubForGroupUpdate{
		getActiveSub: &UserSubscription{ID: 99, UserID: 42, GroupID: 10},
	}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo, userSubRepo: userSubRepo}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(10), nil, nil)
	require.NoError(t, err)
	require.True(t, userSubRepo.called)
	require.NotNil(t, got.APIKey.GroupID)
	require.Equal(t, int64(10), *got.APIKey.GroupID)
	require.False(t, userRepo.addGroupCalled)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_ExclusiveGroup_AllowedGroupAddFails_ReturnsError(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", GroupID: nil}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Name: "Exclusive", Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard}}
	userRepo := &userRepoStubForGroupUpdate{addGroupErr: errors.New("db error")}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo}

	// 严格模式：AddGroupToAllowedGroups 失败时，整体操作报错
	_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(10), nil, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "add group to user allowed groups")
	require.True(t, userRepo.addGroupCalled)
	// 无事务测试桩路径也必须补偿回原绑定状态。
	require.NotNil(t, apiKeyRepo.updated)
	require.Nil(t, apiKeyRepo.updated.GroupID)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_Unbind_NoAllowedGroupUpdate(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", GroupID: int64Ptr(10), Group: &Group{ID: 10, Name: "Exclusive"}}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	userRepo := &userRepoStubForGroupUpdate{}
	cache := &authCacheInvalidatorStub{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, userRepo: userRepo, authCacheInvalidator: cache}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(0), nil, nil)
	require.NoError(t, err)
	require.Nil(t, got.APIKey.GroupID)
	// 解绑时不修改 allowed_groups
	require.False(t, userRepo.addGroupCalled)
	require.False(t, got.AutoGrantedGroupAccess)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_MultiGroupRouteAutoGrantsExclusiveGroups(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test"}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{groupsByID: map[int64]*Group{
		10: {ID: 10, Name: "Exclusive", Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard, Platform: PlatformAnthropic},
	}}
	userRepo := &userRepoStubForGroupUpdate{}
	routeRepo := &apiKeyGroupRouteRepoStubForAdminUpdate{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo, groupRouteRepo: routeRepo}
	enabled := true
	ids := []int64{10}

	got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, nil, &enabled, &ids)

	require.NoError(t, err)
	require.True(t, userRepo.addGroupCalled)
	require.True(t, got.AutoGrantedGroupAccess)
	require.Equal(t, int64(10), *got.GrantedGroupID)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_MultiGroupRouteFailureDoesNotGrantExclusiveAccess(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test"}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{groupsByID: map[int64]*Group{
		10: {ID: 10, Name: "Exclusive", Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard, Platform: PlatformAnthropic},
	}}
	userRepo := &userRepoStubForGroupUpdate{}
	routeRepo := &apiKeyGroupRouteRepoStubForAdminUpdate{enableErr: errors.New("route write failed")}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo, groupRouteRepo: routeRepo}
	enabled := true
	ids := []int64{10}

	_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, nil, &enabled, &ids)

	require.Error(t, err)
	require.Contains(t, err.Error(), "enable api key group route")
	require.False(t, userRepo.addGroupCalled, "route 持久化失败前不得授予 allowed_groups")
	require.Nil(t, apiKeyRepo.updated, "route repository should own the atomic route + group_id write")
}

func TestAdminService_AdminUpdateAPIKeyGroupID_MultiGroupGrantFailureRestoresPreviousRoute(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", GroupID: int64Ptr(5)}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{groupsByID: map[int64]*Group{
		10: {ID: 10, Name: "Exclusive", Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard, Platform: PlatformAnthropic},
	}}
	userRepo := &userRepoStubForGroupUpdate{addGroupErr: errors.New("grant write failed")}
	routeRepo := &apiKeyGroupRouteRepoStubForAdminUpdate{currentRoute: &APIKeyGroupRoute{APIKeyID: 1, GroupIDs: []int64{5, 6}}}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo, groupRouteRepo: routeRepo}
	enabled := true
	ids := []int64{10}

	_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, nil, &enabled, &ids)

	require.Error(t, err)
	require.Contains(t, err.Error(), "add group to user allowed groups")
	require.Equal(t, []int64{5, 6}, routeRepo.currentRoute.GroupIDs)
	require.Nil(t, apiKeyRepo.updated, "route repository owns both the forward write and compensation")
}

func TestAdminService_AdminUpdateAPIKeyGroupID_ExclusiveAPIKeyUpdateFailureDoesNotGrantAccess(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test"}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing, updateErr: errors.New("api key write failed")}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Name: "Exclusive", Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard}}
	userRepo := &userRepoStubForGroupUpdate{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo}

	_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(10), nil, nil)

	require.Error(t, err)
	require.Contains(t, err.Error(), "update api key")
	require.False(t, userRepo.addGroupCalled, "API key 持久化失败前不得授予 allowed_groups")
}

func TestAdminService_AdminUpdateAPIKeyGroupID_MultiGroupRouteRequiresSubscription(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test"}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{groupsByID: map[int64]*Group{
		10: {ID: 10, Name: "Sub", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, Platform: PlatformAnthropic},
	}}
	userSubRepo := &userSubRepoStubForGroupUpdate{getActiveErr: ErrSubscriptionNotFound}
	routeRepo := &apiKeyGroupRouteRepoStubForAdminUpdate{}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userSubRepo: userSubRepo, groupRouteRepo: routeRepo}
	enabled := true
	ids := []int64{10}

	_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, nil, &enabled, &ids)

	require.Error(t, err)
	require.Equal(t, "SUBSCRIPTION_REQUIRED", infraerrors.Reason(err))
	require.Empty(t, routeRepo.enableIDs)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_DisableMultiGroupRouteFallbackRequiresSubscription(t *testing.T) {
	existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", GroupID: int64Ptr(10)}
	apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
	groupRepo := &groupRepoStubForGroupUpdate{group: &Group{ID: 10, Name: "Sub", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, Platform: PlatformAnthropic}}
	userSubRepo := &userSubRepoStubForGroupUpdate{getActiveErr: ErrSubscriptionNotFound}
	routeRepo := &apiKeyGroupRouteRepoStubForAdminUpdate{currentRoute: &APIKeyGroupRoute{APIKeyID: 1, GroupIDs: []int64{10, 11}}}
	svc := &adminServiceImpl{apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userSubRepo: userSubRepo, groupRouteRepo: routeRepo}
	disabled := false

	_, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, nil, &disabled, nil)

	require.Error(t, err)
	require.Equal(t, "SUBSCRIPTION_REQUIRED", infraerrors.Reason(err))
	require.True(t, userSubRepo.called)
	require.Equal(t, int64(42), userSubRepo.calledUserID)
	require.Equal(t, int64(10), userSubRepo.calledGroupID)
	require.False(t, routeRepo.disableCalled)
}

func TestAdminService_AdminUpdateAPIKeyGroupID_RejectsSubscriptionScopeWithoutSelf(t *testing.T) {
	for _, operation := range []string{"single", "enable route", "replace route", "change primary", "disable with target", "disable with fallback"} {
		t.Run(operation, func(t *testing.T) {
			existing := &APIKey{ID: 1, UserID: 42, Key: "sk-test", GroupID: int64Ptr(5)}
			apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: existing}
			groupRepo := &groupRepoStubForGroupUpdate{groupsByID: map[int64]*Group{
				5: {ID: 5, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard},
				9: {ID: 9, Name: "Exclusive", Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeStandard},
				10: {
					ID: 10, Name: "Source", Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeSubscription,
					Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{9}}},
				},
			}}
			userRepo := &userRepoStubForGroupUpdate{}
			userSubRepo := &userSubRepoStubForGroupUpdate{getActiveSub: &UserSubscription{
				ID: 99, UserID: 42, GroupID: 10, Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour),
			}}
			routeRepo := &apiKeyGroupRouteRepoStubForAdminUpdate{}
			cache := &authCacheInvalidatorStub{}
			svc := &adminServiceImpl{
				apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo, userSubRepo: userSubRepo,
				groupRouteRepo: routeRepo, authCacheInvalidator: cache,
			}
			groupID := int64Ptr(10)
			var multi *bool
			var billingGroupIDs *[]int64
			switch operation {
			case "enable route":
				enabled, ids := true, []int64{9, 10}
				groupID, multi, billingGroupIDs = nil, &enabled, &ids
			case "replace route":
				ids := []int64{9, 10}
				groupID, billingGroupIDs = nil, &ids
				routeRepo.currentRoute = &APIKeyGroupRoute{APIKeyID: 1, GroupIDs: []int64{5, 9}}
			case "change primary":
				routeRepo.currentRoute = &APIKeyGroupRoute{APIKeyID: 1, GroupIDs: []int64{5, 9}}
			case "disable with target":
				disabled := false
				multi = &disabled
				routeRepo.currentRoute = &APIKeyGroupRoute{APIKeyID: 1, GroupIDs: []int64{5, 9}}
			case "disable with fallback":
				disabled := false
				groupID, multi = nil, &disabled
				routeRepo.currentRoute = &APIKeyGroupRoute{APIKeyID: 1, GroupIDs: []int64{10, 9}}
			}
			originalRoute := routeRepo.currentRoute

			got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, groupID, multi, billingGroupIDs)

			require.ErrorIs(t, err, ErrGroupNotAllowed)
			require.Nil(t, got)
			require.Nil(t, apiKeyRepo.updated)
			require.Equal(t, int64(5), *existing.GroupID)
			require.False(t, userRepo.addGroupCalled, "validation must finish before granting exclusive groups")
			require.False(t, userSubRepo.called, "source-only groups are rejected before subscription lookup")
			require.Empty(t, routeRepo.enableIDs)
			require.False(t, routeRepo.disableCalled)
			require.False(t, routeRepo.unbindCalled)
			require.Equal(t, originalRoute, routeRepo.currentRoute)
			require.Empty(t, cache.keys)
		})
	}
}

func TestAdminService_AdminUpdateAPIKeyGroupID_AllowsBindableSubscriptionScope(t *testing.T) {
	for _, scope := range []string{"unset", "empty", "includes self"} {
		for _, multi := range []bool{false, true} {
			name := scope + "/single"
			if multi {
				name = scope + "/multi"
			}
			t.Run(name, func(t *testing.T) {
				group := &Group{ID: 10, Name: "Subscription", Status: StatusActive, IsExclusive: true, SubscriptionType: SubscriptionTypeSubscription}
				switch scope {
				case "empty":
					group.Extra.Subscription = &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{}}
				case "includes self":
					group.Extra.Subscription = &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{9, 10}}
				}
				apiKeyRepo := &apiKeyRepoStubForGroupUpdate{key: &APIKey{ID: 1, UserID: 42, Key: "sk-test"}}
				groupRepo := &groupRepoStubForGroupUpdate{group: group}
				userRepo := &userRepoStubForGroupUpdate{}
				userSubRepo := &userSubRepoStubForGroupUpdate{getActiveSub: &UserSubscription{
					ID: 99, UserID: 42, GroupID: 10, Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour),
				}}
				routeRepo := &apiKeyGroupRouteRepoStubForAdminUpdate{}
				svc := &adminServiceImpl{
					apiKeyRepo: apiKeyRepo, groupRepo: groupRepo, userRepo: userRepo, userSubRepo: userSubRepo, groupRouteRepo: routeRepo,
				}
				var enabled *bool
				var ids *[]int64
				if multi {
					routeIDs := []int64{10}
					enabled, ids = &multi, &routeIDs
				}

				got, err := svc.AdminUpdateAPIKeyGroupID(context.Background(), 1, int64Ptr(10), enabled, ids)

				require.NoError(t, err)
				require.Equal(t, int64(10), *got.APIKey.GroupID)
				require.True(t, userSubRepo.called)
				require.Equal(t, int64(42), userSubRepo.calledUserID)
				require.Equal(t, int64(10), userSubRepo.calledGroupID)
				require.False(t, userRepo.addGroupCalled)
				require.False(t, got.AutoGrantedGroupAccess)
				if multi {
					require.Equal(t, []int64{10}, routeRepo.enableIDs)
				} else {
					require.NotNil(t, apiKeyRepo.updated)
				}
			})
		}
	}
}
