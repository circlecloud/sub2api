//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type apiKeyGroupRouteTxContextKey struct{}
type apiKeyGroupRouteOuterTxContextKey struct{}

type apiKeyRepoStubForGroupRoute struct {
	key                  *APIKey
	keys                 []APIKey
	created              *APIKey
	updated              *APIKey
	createErr            error
	updateErr            error
	txCalls              int
	createSawTx          bool
	updateSawTx          bool
	afterCommitCallbacks []func(context.Context)
}

func (s *apiKeyRepoStubForGroupRoute) Create(ctx context.Context, key *APIKey) error {
	s.createSawTx = ctx.Value(apiKeyGroupRouteTxContextKey{}) == true
	if s.createErr != nil {
		return s.createErr
	}
	clone := *key
	if clone.ID == 0 {
		clone.ID = 101
		key.ID = 101
	}
	s.created = &clone
	return nil
}
func (s *apiKeyRepoStubForGroupRoute) GetByID(_ context.Context, _ int64) (*APIKey, error) {
	if s.key == nil {
		return nil, ErrAPIKeyNotFound
	}
	clone := *s.key
	return &clone, nil
}
func (s *apiKeyRepoStubForGroupRoute) GetKeyAndOwnerID(context.Context, int64) (string, int64, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) GetByKey(context.Context, string) (*APIKey, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) GetByKeyForAuth(context.Context, string) (*APIKey, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) Update(ctx context.Context, key *APIKey, _ APIKeyUpdateFields) error {
	s.updateSawTx = ctx.Value(apiKeyGroupRouteTxContextKey{}) == true
	if s.updateErr != nil {
		return s.updateErr
	}
	clone := *key
	s.updated = &clone
	return nil
}
func (s *apiKeyRepoStubForGroupRoute) WithTx(ctx context.Context, fn func(context.Context) error) error {
	s.txCalls++
	createdBefore := s.created
	updatedBefore := s.updated
	if err := fn(context.WithValue(ctx, apiKeyGroupRouteTxContextKey{}, true)); err != nil {
		s.created = createdBefore
		s.updated = updatedBefore
		return err
	}
	return nil
}
func (s *apiKeyRepoStubForGroupRoute) AfterCommit(ctx context.Context, fn func(context.Context)) {
	if ctx.Value(apiKeyGroupRouteOuterTxContextKey{}) == true {
		s.afterCommitCallbacks = append(s.afterCommitCallbacks, fn)
		return
	}
	fn(ctx)
}
func (s *apiKeyRepoStubForGroupRoute) commitOuterTransaction(ctx context.Context) {
	callbacks := append([]func(context.Context){}, s.afterCommitCallbacks...)
	s.afterCommitCallbacks = nil
	for _, callback := range callbacks {
		callback(ctx)
	}
}
func (s *apiKeyRepoStubForGroupRoute) rollbackOuterTransaction() {
	s.afterCommitCallbacks = nil
}
func (s *apiKeyRepoStubForGroupRoute) Delete(context.Context, int64) error { panic("unexpected") }
func (s *apiKeyRepoStubForGroupRoute) DeleteWithAudit(context.Context, int64) error {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) ListByUserID(context.Context, int64, pagination.PaginationParams, APIKeyListFilters) ([]APIKey, *pagination.PaginationResult, error) {
	out := append([]APIKey(nil), s.keys...)
	return out, &pagination.PaginationResult{Total: int64(len(out))}, nil
}
func (s *apiKeyRepoStubForGroupRoute) ListAllByUserID(context.Context, int64, APIKeyListFilters) ([]APIKey, error) {
	return append([]APIKey(nil), s.keys...), nil
}
func (s *apiKeyRepoStubForGroupRoute) VerifyOwnership(context.Context, int64, []int64) ([]int64, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) CountByUserID(context.Context, int64) (int64, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) ExistsByKey(context.Context, string) (bool, error) {
	return false, nil
}
func (s *apiKeyRepoStubForGroupRoute) ListByGroupID(context.Context, int64, pagination.PaginationParams) ([]APIKey, *pagination.PaginationResult, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) SearchAPIKeys(context.Context, int64, string, int) ([]APIKey, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) ClearGroupIDByGroupID(context.Context, int64) (int64, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) UpdateGroupIDByUserAndGroup(context.Context, int64, int64, int64) (int64, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) CountByGroupID(context.Context, int64) (int64, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) ListKeysByUserID(context.Context, int64) ([]string, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) ListKeysByGroupID(context.Context, int64) ([]string, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) IncrementQuotaUsed(context.Context, int64, float64) (float64, error) {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) UpdateLastUsed(context.Context, int64, time.Time) error {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) IncrementRateLimitUsage(context.Context, int64, float64) error {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) ResetRateLimitWindows(context.Context, int64) error {
	panic("unexpected")
}
func (s *apiKeyRepoStubForGroupRoute) GetRateLimitData(context.Context, int64) (*APIKeyRateLimitData, error) {
	panic("unexpected")
}

type userSubRepoStubForGroupRoute struct {
	userSubRepoNoop
	subs map[int64]*UserSubscription
}

func (s *userSubRepoStubForGroupRoute) GetActiveByUserIDAndGroupID(_ context.Context, userID, groupID int64) (*UserSubscription, error) {
	if s == nil {
		return nil, ErrSubscriptionNotFound
	}
	sub := s.subs[groupID]
	if sub == nil || sub.UserID != userID {
		return nil, ErrSubscriptionNotFound
	}
	clone := *sub
	return &clone, nil
}

type userRepoStubForGroupRoute struct{ user *User }

func (s *userRepoStubForGroupRoute) GetByID(_ context.Context, _ int64) (*User, error) {
	if s.user == nil {
		return nil, ErrUserNotFound
	}
	clone := *s.user
	return &clone, nil
}
func (s *userRepoStubForGroupRoute) GetByIDIncludeDeleted(ctx context.Context, id int64) (*User, error) {
	return s.GetByID(ctx, id)
}
func (s *userRepoStubForGroupRoute) Create(context.Context, *User) error { panic("unexpected") }
func (s *userRepoStubForGroupRoute) CreateWithEmailAliasGuard(context.Context, *User) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) GetByEmail(context.Context, string) (*User, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) GetFirstAdmin(context.Context) (*User, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) Update(context.Context, *User, UserUpdateFields) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) Delete(context.Context, int64) error { panic("unexpected") }
func (s *userRepoStubForGroupRoute) GetUserAvatar(context.Context, int64) (*UserAvatar, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) UpsertUserAvatar(context.Context, int64, UpsertUserAvatarInput) (*UserAvatar, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) DeleteUserAvatar(context.Context, int64) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) List(context.Context, pagination.PaginationParams) ([]User, *pagination.PaginationResult, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) ListWithFilters(context.Context, pagination.PaginationParams, UserListFilters) ([]User, *pagination.PaginationResult, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) UpdateBalance(context.Context, int64, float64) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) DeductBalance(context.Context, int64, float64) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) AdjustBalance(context.Context, int64, float64) (BalanceChange, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) SetBalance(context.Context, int64, float64) (BalanceChange, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) UpdateConcurrency(context.Context, int64, int) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) BatchSetConcurrency(context.Context, []int64, int) (int, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) BatchAddConcurrency(context.Context, []int64, int) (int, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) BatchUpdateLimits(context.Context, []int64, *int, *int) (int, error) {
	return 0, nil
}
func (s *userRepoStubForGroupRoute) ExistsByEmail(context.Context, string) (bool, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) ExistsByEmailAlias(context.Context, string) (bool, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) AddGroupToAllowedGroups(context.Context, int64, int64) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) RemoveGroupFromAllowedGroups(context.Context, int64) (int64, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) UpdateTotpSecret(context.Context, int64, *string) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) EnableTotp(context.Context, int64) error  { panic("unexpected") }
func (s *userRepoStubForGroupRoute) DisableTotp(context.Context, int64) error { panic("unexpected") }
func (s *userRepoStubForGroupRoute) ListUserAuthIdentities(context.Context, int64) ([]UserAuthIdentityRecord, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) UnbindUserAuthProvider(context.Context, int64, string) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) GetLatestUsedAtByUserIDs(context.Context, []int64) (map[int64]*time.Time, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) GetLatestUsedAtByUserID(context.Context, int64) (*time.Time, error) {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) UpdateUserLastActiveAt(context.Context, int64, time.Time) error {
	panic("unexpected")
}
func (s *userRepoStubForGroupRoute) RemoveGroupFromUserAllowedGroups(context.Context, int64, int64) error {
	panic("unexpected")
}

type groupRepoStubForGroupRoute struct {
	groups map[int64]*Group
	seen   []int64
}

func (s *groupRepoStubForGroupRoute) GetByID(_ context.Context, id int64) (*Group, error) {
	s.seen = append(s.seen, id)
	if g, ok := s.groups[id]; ok {
		clone := *g
		return &clone, nil
	}
	return nil, ErrGroupNotFound
}
func (s *groupRepoStubForGroupRoute) Create(context.Context, *Group) error { panic("unexpected") }
func (s *groupRepoStubForGroupRoute) GetByIDLite(context.Context, int64) (*Group, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupRoute) Update(context.Context, *Group) error { panic("unexpected") }
func (s *groupRepoStubForGroupRoute) Delete(context.Context, int64) error  { panic("unexpected") }
func (s *groupRepoStubForGroupRoute) DeleteCascade(context.Context, int64) ([]int64, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupRoute) List(context.Context, pagination.PaginationParams) ([]Group, *pagination.PaginationResult, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupRoute) ListWithFilters(context.Context, pagination.PaginationParams, string, string, string, *bool) ([]Group, *pagination.PaginationResult, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupRoute) ListActive(context.Context) ([]Group, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupRoute) ListActiveByPlatform(context.Context, string) ([]Group, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupRoute) ExistsByName(context.Context, string) (bool, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupRoute) GetAccountCount(context.Context, int64) (int64, int64, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupRoute) DeleteAccountGroupsByGroupID(context.Context, int64) (int64, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupRoute) GetAccountIDsByGroupIDs(context.Context, []int64) ([]int64, error) {
	panic("unexpected")
}
func (s *groupRepoStubForGroupRoute) BindAccountsToGroup(context.Context, int64, []int64) error {
	panic("unexpected")
}
func (s *groupRepoStubForGroupRoute) UpdateSortOrders(context.Context, []GroupSortOrderUpdate) error {
	panic("unexpected")
}

type groupRouteRepoStub struct {
	routes         map[int64]*APIKeyGroupRoute
	enabled        []*APIKeyGroupRoute
	disabledIDs    []int64
	listedGroupIDs []int64
	listIDsByGroup map[int64][]int64
	getCalls       []int64
	batchCalls     [][]int64
	enableErr      error
	disableErr     error
	enableSawTx    bool
	disableSawTx   bool
}

func (s *groupRouteRepoStub) GetByAPIKeyID(_ context.Context, apiKeyID int64) (*APIKeyGroupRoute, error) {
	s.getCalls = append(s.getCalls, apiKeyID)
	if route, ok := s.routes[apiKeyID]; ok {
		clone := *route
		clone.GroupIDs = append([]int64(nil), route.GroupIDs...)
		clone.Groups = append([]*Group(nil), route.Groups...)
		return &clone, nil
	}
	return nil, ErrAPIKeyGroupRouteNotFound
}
func (s *groupRouteRepoStub) GetByAPIKeyIDs(_ context.Context, apiKeyIDs []int64) (map[int64]*APIKeyGroupRoute, error) {
	s.batchCalls = append(s.batchCalls, append([]int64(nil), apiKeyIDs...))
	out := make(map[int64]*APIKeyGroupRoute)
	for _, id := range apiKeyIDs {
		if route, ok := s.routes[id]; ok {
			clone := *route
			clone.GroupIDs = append([]int64(nil), route.GroupIDs...)
			clone.Groups = append([]*Group(nil), route.Groups...)
			out[id] = &clone
		}
	}
	return out, nil
}
func (s *groupRouteRepoStub) EnableByAPIKeyID(ctx context.Context, apiKeyID int64, groupIDs []int64) error {
	s.enableSawTx = ctx.Value(apiKeyGroupRouteTxContextKey{}) == true
	if s.enableErr != nil {
		return s.enableErr
	}
	route := &APIKeyGroupRoute{APIKeyID: apiKeyID, GroupIDs: append([]int64(nil), groupIDs...)}
	s.enabled = append(s.enabled, route)
	return nil
}
func (s *groupRouteRepoStub) DisableByAPIKeyID(ctx context.Context, apiKeyID int64, _ int64) error {
	s.disableSawTx = ctx.Value(apiKeyGroupRouteTxContextKey{}) == true
	if s.disableErr != nil {
		return s.disableErr
	}
	s.disabledIDs = append(s.disabledIDs, apiKeyID)
	return nil
}
func (s *groupRouteRepoStub) UnbindByAPIKeyID(_ context.Context, apiKeyID int64) error {
	s.disabledIDs = append(s.disabledIDs, apiKeyID)
	return nil
}

func (s *groupRouteRepoStub) ListAPIKeyIDsByGroupID(_ context.Context, groupID int64) ([]int64, error) {
	s.listedGroupIDs = append(s.listedGroupIDs, groupID)
	return append([]int64(nil), s.listIDsByGroup[groupID]...), nil
}

func testAPIKeyGroupRouteService(repo *apiKeyRepoStubForGroupRoute, groupRepo *groupRepoStubForGroupRoute, routeRepo *groupRouteRepoStub) *APIKeyService {
	return NewAPIKeyService(
		repo,
		&userRepoStubForGroupRoute{user: &User{ID: 7, AllowedGroups: []int64{1, 2, 3}}},
		groupRepo,
		&userSubRepoStubForGroupRoute{subs: map[int64]*UserSubscription{
			2: {ID: 20, UserID: 7, GroupID: 2, Status: SubscriptionStatusActive, ExpiresAt: time.Now().Add(time.Hour)},
		}},
		nil,
		nil,
		&config.Config{},
		WithAPIKeyGroupRouteRepository(routeRepo),
	)
}

func TestAPIKeyService_Create_DefaultDoesNotEnableRoute(t *testing.T) {
	gid := int64(1)
	repo := &apiKeyRepoStubForGroupRoute{}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{1: {ID: 1, Status: StatusActive}}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)

	key, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{Name: "default", GroupID: &gid})

	require.NoError(t, err)
	require.NotNil(t, repo.created)
	require.Equal(t, gid, *repo.created.GroupID)
	require.Nil(t, key.GroupRoute)
	require.Empty(t, routeRepo.enabled)
}

func TestAPIKeyService_Create_RejectsSubscriptionScopeWithoutSelf(t *testing.T) {
	for _, multi := range []bool{false, true} {
		t.Run(map[bool]string{false: "single group", true: "multiple groups"}[multi], func(t *testing.T) {
			gid := int64(2)
			repo := &apiKeyRepoStubForGroupRoute{}
			groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
				1: {ID: 1, Status: StatusActive, SubscriptionType: "standard"},
				2: {
					ID: 2, Status: StatusActive, SubscriptionType: "subscription",
					Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{1}}},
				},
			}}
			routeRepo := &groupRouteRepoStub{}
			svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)
			req := CreateAPIKeyRequest{Name: "scoped", GroupID: &gid, MultiGroupRoutingEnabled: multi}
			if multi {
				req.BillingGroupIDs = []int64{1, 2}
			}

			key, err := svc.Create(context.Background(), 7, req)

			require.ErrorIs(t, err, ErrGroupNotAllowed)
			require.Nil(t, key)
			require.Nil(t, repo.created)
			require.Zero(t, repo.txCalls)
			require.Empty(t, routeRepo.enabled)
		})
	}
}

func TestAPIKeyService_Create_MultiGroupRoutingEnablesRoute(t *testing.T) {
	repo := &apiKeyRepoStubForGroupRoute{}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Status: StatusActive},
		2: {ID: 2, Status: StatusActive},
	}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)

	key, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{
		Name:                     "multi",
		MultiGroupRoutingEnabled: true,
		BillingGroupIDs:          []int64{1, 2},
	})

	require.NoError(t, err)
	require.NotNil(t, repo.created)
	require.Equal(t, int64(1), *repo.created.GroupID)
	require.Len(t, routeRepo.enabled, 1)
	require.Equal(t, int64(101), routeRepo.enabled[0].APIKeyID)
	require.Equal(t, []int64{1, 2}, routeRepo.enabled[0].GroupIDs)
	require.Equal(t, 1, repo.txCalls)
	require.True(t, repo.createSawTx)
	require.True(t, routeRepo.enableSawTx)
	require.NotNil(t, key.GroupRoute)
	require.Equal(t, []int64{1, 2}, key.GroupRoute.GroupIDs)
}

func TestAPIKeyService_Create_MultiGroupRoutingNormalizesDuplicateIDsForValidationWriteAndReturn(t *testing.T) {
	repo := &apiKeyRepoStubForGroupRoute{}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Name: "first", Status: StatusActive},
		2: {ID: 2, Name: "second", Status: StatusActive},
	}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)

	key, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{
		Name:                     "duplicates",
		MultiGroupRoutingEnabled: true,
		BillingGroupIDs:          []int64{1, 2, 1, 2},
	})

	require.NoError(t, err)
	require.Equal(t, []int64{1, 2}, groupRepo.seen, "each normalized group must be loaded once")
	require.Equal(t, int64(1), *repo.created.GroupID)
	require.NotNil(t, repo.created.Group)
	require.Equal(t, int64(1), repo.created.Group.ID)
	require.Len(t, routeRepo.enabled, 1)
	require.Equal(t, []int64{1, 2}, routeRepo.enabled[0].GroupIDs)
	require.Equal(t, int64(1), *key.GroupID)
	require.NotNil(t, key.Group)
	require.Equal(t, int64(1), key.Group.ID)
	require.NotNil(t, key.GroupRoute)
	require.Equal(t, []int64{1, 2}, key.GroupRoute.GroupIDs)
	require.Len(t, key.GroupRoute.Groups, 2)
	require.Equal(t, int64(1), key.GroupRoute.Groups[0].ID)
	require.Equal(t, int64(2), key.GroupRoute.Groups[1].ID)
}

func TestAPIKeyService_Create_MultiGroupRoutingRollsBackWhenRouteWriteFails(t *testing.T) {
	repo := &apiKeyRepoStubForGroupRoute{}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Status: StatusActive},
		2: {ID: 2, Status: StatusActive},
	}}
	routeRepo := &groupRouteRepoStub{
		routes:    map[int64]*APIKeyGroupRoute{},
		enableErr: errors.New("injected route write failure"),
	}
	cache := &apiKeyCacheStub{}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)
	svc.cache = cache

	key, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{
		Name:                     "rollback",
		MultiGroupRoutingEnabled: true,
		BillingGroupIDs:          []int64{1, 2},
	})

	require.ErrorContains(t, err, "enable api key group route")
	require.Nil(t, key)
	require.Equal(t, 1, repo.txCalls)
	require.True(t, repo.createSawTx)
	require.True(t, routeRepo.enableSawTx)
	require.Nil(t, repo.created, "transaction rollback must not leave the created key")
	require.Empty(t, cache.deleteAuthKeys, "cache invalidation must wait for commit")
}

func TestAPIKeyService_Create_MultiGroupRoutingAllowsMixedBillingTypesForCompatiblePlatforms(t *testing.T) {
	repo := &apiKeyRepoStubForGroupRoute{}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Status: StatusActive, Platform: PlatformKiro, SubscriptionType: SubscriptionTypeStandard},
		2: {ID: 2, Status: StatusActive, Platform: PlatformKiro, SubscriptionType: SubscriptionTypeSubscription},
	}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)

	key, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{
		Name:                     "mixed",
		MultiGroupRoutingEnabled: true,
		BillingGroupIDs:          []int64{1, 2},
	})

	require.NoError(t, err)
	require.NotNil(t, repo.created)
	require.Equal(t, int64(1), *repo.created.GroupID)
	require.Len(t, routeRepo.enabled, 1)
	require.Equal(t, []int64{1, 2}, routeRepo.enabled[0].GroupIDs)
	require.NotNil(t, key.GroupRoute)
	require.Equal(t, []int64{1, 2}, key.GroupRoute.GroupIDs)
}

func TestAPIKeyService_Create_MultiGroupRoutingAllowsKiroOpenAICompatibleRoute(t *testing.T) {
	repo := &apiKeyRepoStubForGroupRoute{}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Status: StatusActive, Platform: PlatformKiro, SubscriptionType: SubscriptionTypeStandard},
		2: {ID: 2, Status: StatusActive, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard},
	}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)

	key, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{
		Name:                     "kiro-openai",
		MultiGroupRoutingEnabled: true,
		BillingGroupIDs:          []int64{1, 2},
	})

	require.NoError(t, err)
	require.NotNil(t, key.GroupRoute)
	require.Equal(t, []int64{1, 2}, key.GroupRoute.GroupIDs)
}

func TestAPIKeyService_Create_MultiGroupRoutingAllowsMixedInterfacesInConfiguredOrder(t *testing.T) {
	repo := &apiKeyRepoStubForGroupRoute{}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Status: StatusActive, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard},
		2: {ID: 2, Status: StatusActive, Platform: PlatformGemini, SubscriptionType: SubscriptionTypeStandard},
	}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)

	key, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{
		Name:                     "mixed-interfaces",
		MultiGroupRoutingEnabled: true,
		BillingGroupIDs:          []int64{1, 2},
	})

	require.NoError(t, err)
	require.NotNil(t, repo.created)
	require.NotNil(t, key.GroupRoute)
	require.Equal(t, []int64{1, 2}, routeRepo.enabled[0].GroupIDs)
}

func TestAPIKeyService_Update_MultiGroupRoutingAllowsMixedInterfacesInConfiguredOrder(t *testing.T) {
	gid := int64(1)
	repo := &apiKeyRepoStubForGroupRoute{key: &APIKey{ID: 10, UserID: 7, Key: "k", GroupID: &gid, Status: StatusActive}}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Status: StatusActive, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeStandard},
		2: {ID: 2, Status: StatusActive, Platform: PlatformGemini, SubscriptionType: SubscriptionTypeStandard},
	}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)
	enable := true

	key, err := svc.Update(context.Background(), 10, 7, UpdateAPIKeyRequest{
		MultiGroupRoutingEnabled: &enable,
		BillingGroupIDs:          &[]int64{2, 1},
	})

	require.NoError(t, err)
	require.NotNil(t, key.GroupRoute)
	require.Equal(t, []int64{2, 1}, routeRepo.enabled[0].GroupIDs)
}

func TestAPIKeyService_Update_MultiGroupRoutingAllowsMixedBillingTypes(t *testing.T) {
	gid := int64(1)
	repo := &apiKeyRepoStubForGroupRoute{key: &APIKey{ID: 10, UserID: 7, Key: "k", GroupID: &gid, Status: StatusActive}}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Status: StatusActive, Platform: PlatformKiro, SubscriptionType: SubscriptionTypeStandard},
		2: {ID: 2, Status: StatusActive, Platform: PlatformKiro, SubscriptionType: SubscriptionTypeSubscription},
	}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)
	enable := true

	key, err := svc.Update(context.Background(), 10, 7, UpdateAPIKeyRequest{
		MultiGroupRoutingEnabled: &enable,
		BillingGroupIDs:          &[]int64{1, 2},
	})

	require.NoError(t, err)
	require.NotNil(t, repo.updated)
	require.Len(t, routeRepo.enabled, 1)
	require.Equal(t, []int64{1, 2}, routeRepo.enabled[0].GroupIDs)
	require.Equal(t, 1, repo.txCalls)
	require.True(t, repo.updateSawTx)
	require.True(t, routeRepo.enableSawTx)
	require.NotNil(t, key.GroupRoute)
	require.Equal(t, []int64{1, 2}, key.GroupRoute.GroupIDs)
}

func TestAPIKeyService_Update_RejectsSubscriptionScopeWithoutSelf(t *testing.T) {
	for _, mode := range []string{"single group", "enable multiple groups", "update multiple groups"} {
		t.Run(mode, func(t *testing.T) {
			originalGroupID := int64(1)
			repo := &apiKeyRepoStubForGroupRoute{key: &APIKey{ID: 101, UserID: 7, Key: "sk-test", GroupID: &originalGroupID}}
			groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
				1: {ID: 1, Status: StatusActive, SubscriptionType: "standard"},
				2: {
					ID: 2, Status: StatusActive, SubscriptionType: "subscription",
					Extra: domain.GroupExtra{Subscription: &domain.GroupSubscriptionExtra{UsableGroupIDs: []int64{1}}},
				},
			}}
			routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
			svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)
			var req UpdateAPIKeyRequest
			if mode == "single group" {
				groupID := int64(2)
				req.GroupID = &groupID
			} else {
				groupIDs := []int64{1, 2}
				req.BillingGroupIDs = &groupIDs
				if mode == "enable multiple groups" {
					enabled := true
					req.MultiGroupRoutingEnabled = &enabled
				} else {
					routeRepo.routes[101] = &APIKeyGroupRoute{APIKeyID: 101, GroupIDs: []int64{1}}
				}
			}

			key, err := svc.Update(context.Background(), 101, 7, req)

			require.ErrorIs(t, err, ErrGroupNotAllowed)
			require.Nil(t, key)
			require.Nil(t, repo.updated)
			require.Equal(t, originalGroupID, *repo.key.GroupID)
			require.Zero(t, repo.txCalls)
			require.Empty(t, routeRepo.enabled)
			require.Empty(t, routeRepo.disabledIDs)
		})
	}
}

func TestAPIKeyService_Update_EnableReturnsNormalizedPersistedGroupState(t *testing.T) {
	oldGID := int64(1)
	repo := &apiKeyRepoStubForGroupRoute{key: &APIKey{ID: 10, UserID: 7, Key: "k", GroupID: &oldGID, Status: StatusActive}}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Name: "first", Status: StatusActive},
		2: {ID: 2, Name: "second", Status: StatusActive},
	}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)
	enable := true

	key, err := svc.Update(context.Background(), 10, 7, UpdateAPIKeyRequest{
		MultiGroupRoutingEnabled: &enable,
		BillingGroupIDs:          &[]int64{2, 1, 2, 1},
	})

	require.NoError(t, err)
	require.Equal(t, []int64{2, 1}, groupRepo.seen)
	require.Equal(t, int64(2), *repo.updated.GroupID)
	require.NotNil(t, repo.updated.Group)
	require.Equal(t, int64(2), repo.updated.Group.ID)
	require.Len(t, routeRepo.enabled, 1)
	require.Equal(t, []int64{2, 1}, routeRepo.enabled[0].GroupIDs)
	require.Equal(t, int64(2), *key.GroupID)
	require.NotNil(t, key.Group)
	require.Equal(t, int64(2), key.Group.ID)
	require.NotNil(t, key.GroupRoute)
	require.Equal(t, []int64{2, 1}, key.GroupRoute.GroupIDs)
	require.Len(t, key.GroupRoute.Groups, 2)
	require.Equal(t, int64(2), key.GroupRoute.Groups[0].ID)
	require.Equal(t, int64(1), key.GroupRoute.Groups[1].ID)
}

func TestAPIKeyService_Update_ExistingRouteUpdatesBillingGroupsWithoutFlag(t *testing.T) {
	oldGID := int64(1)
	newGID := int64(3)
	repo := &apiKeyRepoStubForGroupRoute{key: &APIKey{ID: 10, UserID: 7, Key: "k", GroupID: &oldGID, Status: StatusActive}}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Name: "old-primary", Status: StatusActive},
		2: {ID: 2, Name: "secondary", Status: StatusActive},
		3: {ID: 3, Name: "new-primary", Status: StatusActive},
	}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{
		10: {APIKeyID: 10, GroupIDs: []int64{1, 2}},
	}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)

	key, err := svc.Update(context.Background(), 10, 7, UpdateAPIKeyRequest{
		GroupID:         &newGID,
		BillingGroupIDs: &[]int64{3, 2},
	})

	require.NoError(t, err)
	require.Equal(t, []int64{3, 2}, groupRepo.seen)
	require.Equal(t, 1, repo.txCalls)
	require.True(t, repo.updateSawTx)
	require.True(t, routeRepo.enableSawTx)
	require.NotNil(t, repo.updated)
	require.NotNil(t, repo.updated.GroupID)
	require.Equal(t, int64(3), *repo.updated.GroupID)
	require.NotNil(t, repo.updated.Group)
	require.Equal(t, int64(3), repo.updated.Group.ID)
	require.Len(t, routeRepo.enabled, 1)
	require.Equal(t, []int64{3, 2}, routeRepo.enabled[0].GroupIDs)
	require.NotNil(t, key.GroupID)
	require.Equal(t, int64(3), *key.GroupID)
	require.NotNil(t, key.Group)
	require.Equal(t, int64(3), key.Group.ID)
	require.NotNil(t, key.GroupRoute)
	require.Equal(t, []int64{3, 2}, key.GroupRoute.GroupIDs)
	require.Len(t, key.GroupRoute.Groups, 2)
	require.Equal(t, int64(3), key.GroupRoute.Groups[0].ID)
	require.Equal(t, int64(2), key.GroupRoute.Groups[1].ID)
}

func TestAPIKeyService_Update_BillingGroupsWithoutFlagRequiresExistingRoute(t *testing.T) {
	oldGID := int64(1)
	repo := &apiKeyRepoStubForGroupRoute{key: &APIKey{ID: 10, UserID: 7, Key: "k", GroupID: &oldGID, Status: StatusActive}}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		2: {ID: 2, Status: StatusActive},
		3: {ID: 3, Status: StatusActive},
	}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)

	key, err := svc.Update(context.Background(), 10, 7, UpdateAPIKeyRequest{
		BillingGroupIDs: &[]int64{3, 2},
	})

	require.Nil(t, key)
	require.ErrorIs(t, err, ErrAPIKeyMultiGroupRoutingEnableRequired)
	require.Empty(t, groupRepo.seen)
	require.Nil(t, repo.updated)
	require.Zero(t, repo.txCalls)
	require.Empty(t, routeRepo.enabled)
}

type groupRouteAuthCacheStub struct {
	apiKeyCacheStub
	publishedAuthKeys []string
}

func (s *groupRouteAuthCacheStub) PublishAuthCacheInvalidation(_ context.Context, cacheKey string) error {
	s.publishedAuthKeys = append(s.publishedAuthKeys, cacheKey)
	return nil
}

func TestAPIKeyService_Update_MultiGroupRoutingRollsBackWhenRouteWriteFails(t *testing.T) {
	gid := int64(1)
	repo := &apiKeyRepoStubForGroupRoute{key: &APIKey{ID: 10, UserID: 7, Key: "k", Name: "before", GroupID: &gid, Status: StatusActive}}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Status: StatusActive},
		2: {ID: 2, Status: StatusActive},
	}}
	routeRepo := &groupRouteRepoStub{
		routes:    map[int64]*APIKeyGroupRoute{},
		enableErr: errors.New("injected route write failure"),
	}
	cache := &groupRouteAuthCacheStub{}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)
	svc.cache = cache
	enable := true
	disabled := StatusDisabled
	name := "after"

	key, err := svc.Update(context.Background(), 10, 7, UpdateAPIKeyRequest{
		Name:                     &name,
		Status:                   &disabled,
		MultiGroupRoutingEnabled: &enable,
		BillingGroupIDs:          &[]int64{1, 2},
	})

	require.ErrorContains(t, err, "enable api key group route")
	require.Nil(t, key)
	require.Equal(t, 1, repo.txCalls)
	require.True(t, repo.updateSawTx)
	require.True(t, routeRepo.enableSawTx)
	require.Nil(t, repo.updated, "transaction rollback must not leave a partial main-record update")
	require.Empty(t, cache.publishedAuthKeys, "auth cache invalidation publication must wait for commit")
	require.Empty(t, cache.deleteAuthKeys, "auth cache invalidation must wait for commit")

	svc.InvalidateAuthCacheByKey(context.Background(), repo.key.Key)
	require.Equal(t, []string{svc.authCacheKey(repo.key.Key)}, cache.deleteAuthKeys)
	require.Equal(t, []string{svc.authCacheKey(repo.key.Key)}, cache.publishedAuthKeys)
}

func TestAPIKeyService_Update_OuterTransactionDefersCacheInvalidationUntilCommit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		commit bool
	}{
		{name: "commit", commit: true},
		{name: "rollback", commit: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gid := int64(1)
			repo := &apiKeyRepoStubForGroupRoute{key: &APIKey{ID: 10, UserID: 7, Key: "k", GroupID: &gid, Status: StatusActive}}
			groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
				1: {ID: 1, Status: StatusActive},
				2: {ID: 2, Status: StatusActive},
			}}
			routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
			cache := &apiKeyCacheStub{}
			svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)
			svc.cache = cache
			enable := true
			ctx := context.WithValue(context.Background(), apiKeyGroupRouteOuterTxContextKey{}, true)

			_, err := svc.Update(ctx, 10, 7, UpdateAPIKeyRequest{
				MultiGroupRoutingEnabled: &enable,
				BillingGroupIDs:          &[]int64{1, 2},
			})

			require.NoError(t, err)
			require.Len(t, repo.afterCommitCallbacks, 1)
			require.Empty(t, cache.deleteAuthKeys, "outer transaction must defer cache invalidation")
			if tc.commit {
				repo.commitOuterTransaction(context.Background())
				require.Equal(t, []string{svc.authCacheKey("k")}, cache.deleteAuthKeys)
			} else {
				repo.rollbackOuterTransaction()
				require.Empty(t, cache.deleteAuthKeys, "rolled back transaction must discard cache invalidation")
			}
		})
	}
}

func TestAPIKeyService_Update_GroupIDOnlyReordersMixedBillingRoute(t *testing.T) {
	oldGID := int64(1)
	newGID := int64(3)
	repo := &apiKeyRepoStubForGroupRoute{key: &APIKey{ID: 10, UserID: 7, Key: "k", GroupID: &oldGID, Status: StatusActive}}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Status: StatusActive, Platform: PlatformKiro, SubscriptionType: SubscriptionTypeStandard},
		2: {ID: 2, Status: StatusActive, Platform: PlatformKiro, SubscriptionType: SubscriptionTypeSubscription},
		3: {ID: 3, Status: StatusActive, Platform: PlatformKiro, SubscriptionType: SubscriptionTypeStandard},
	}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{10: {APIKeyID: 10, GroupIDs: []int64{1, 2}}}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)

	key, err := svc.Update(context.Background(), 10, 7, UpdateAPIKeyRequest{GroupID: &newGID})

	require.NoError(t, err)
	require.NotNil(t, repo.updated.GroupID)
	require.Equal(t, newGID, *repo.updated.GroupID)
	require.Len(t, routeRepo.enabled, 1)
	require.Equal(t, []int64{3, 1, 2}, routeRepo.enabled[0].GroupIDs)
	require.NotNil(t, key.GroupRoute)
	require.Equal(t, []int64{3, 1, 2}, key.GroupRoute.GroupIDs)
}

func TestAPIKeyService_Update_GroupIDOnlyReordersMultiGroupRoute(t *testing.T) {
	oldGID := int64(1)
	newGID := int64(3)
	repo := &apiKeyRepoStubForGroupRoute{key: &APIKey{ID: 10, UserID: 7, Key: "k", GroupID: &oldGID, Status: StatusActive}}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Status: StatusActive},
		2: {ID: 2, Status: StatusActive},
		3: {ID: 3, Status: StatusActive},
	}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{10: {APIKeyID: 10, GroupIDs: []int64{1, 2, 3, 2}}}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)

	key, err := svc.Update(context.Background(), 10, 7, UpdateAPIKeyRequest{GroupID: &newGID})

	require.NoError(t, err)
	require.NotNil(t, repo.updated.GroupID)
	require.Equal(t, newGID, *repo.updated.GroupID)
	require.Len(t, routeRepo.enabled, 1)
	require.Equal(t, []int64{3, 1, 2}, routeRepo.enabled[0].GroupIDs)
	require.NotNil(t, key.GroupRoute)
	require.Equal(t, []int64{3, 1, 2}, key.GroupRoute.GroupIDs)
}

func TestAPIKeyService_Update_GroupIDOnlyDoesNotEnableRouteWhenMissing(t *testing.T) {
	oldGID := int64(1)
	newGID := int64(2)
	repo := &apiKeyRepoStubForGroupRoute{key: &APIKey{ID: 10, UserID: 7, Key: "k", GroupID: &oldGID, Status: StatusActive}}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{1: {ID: 1, Status: StatusActive}, 2: {ID: 2, Status: StatusActive}}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)

	key, err := svc.Update(context.Background(), 10, 7, UpdateAPIKeyRequest{GroupID: &newGID})

	require.NoError(t, err)
	require.NotNil(t, repo.updated.GroupID)
	require.Equal(t, newGID, *repo.updated.GroupID)
	require.Empty(t, routeRepo.enabled)
	require.Nil(t, key.GroupRoute)
}

func TestAPIKeyService_Update_DisableMultiGroupRoutingUsesRouteFallback(t *testing.T) {
	oldGID := int64(9)
	repo := &apiKeyRepoStubForGroupRoute{key: &APIKey{ID: 10, UserID: 7, Key: "k", GroupID: &oldGID, Status: StatusActive}}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{1: {ID: 1, Status: StatusActive}, 9: {ID: 9, Status: StatusActive}}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{10: {APIKeyID: 10, GroupIDs: []int64{1, 2}}}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)
	disable := false

	key, err := svc.Update(context.Background(), 10, 7, UpdateAPIKeyRequest{MultiGroupRoutingEnabled: &disable})

	require.NoError(t, err)
	require.Equal(t, []int64{10}, routeRepo.disabledIDs)
	require.NotNil(t, repo.updated.GroupID)
	require.Equal(t, int64(1), *repo.updated.GroupID)
	require.NotNil(t, repo.updated.Group)
	require.Equal(t, int64(1), repo.updated.Group.ID)
	require.Equal(t, int64(1), *key.GroupID)
	require.NotNil(t, key.Group)
	require.Equal(t, int64(1), key.Group.ID)
	require.Nil(t, key.GroupRoute)
}

func TestAPIKeyService_Update_PlainRepositorySupportsNonRouteChanges(t *testing.T) {
	gid := int64(1)
	repo := &apiKeyRepoStub{apiKey: &APIKey{ID: 10, UserID: 7, Key: "k", Name: "before", GroupID: &gid, Status: StatusActive}}
	svc := &APIKeyService{apiKeyRepo: repo}
	name := "after"

	key, err := svc.Update(context.Background(), 10, 7, UpdateAPIKeyRequest{Name: &name})

	require.NoError(t, err)
	require.Equal(t, "after", key.Name)
	require.Len(t, repo.updatedKeys, 1)
	require.Equal(t, "after", repo.updatedKeys[0].Name)
}

func TestAPIKeyService_Update_PlainRepositoryFailsClosedForRouteChanges(t *testing.T) {
	gid := int64(1)
	repo := &apiKeyRepoStub{apiKey: &APIKey{ID: 10, UserID: 7, Key: "k", GroupID: &gid, Status: StatusActive}}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{
		1: {ID: 1, Status: StatusActive},
		2: {ID: 2, Status: StatusActive},
	}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{}}
	svc := NewAPIKeyService(
		repo,
		&userRepoStubForGroupRoute{user: &User{ID: 7, AllowedGroups: []int64{1, 2}}},
		groupRepo,
		&userSubRepoStubForGroupRoute{subs: map[int64]*UserSubscription{}},
		nil,
		nil,
		&config.Config{},
		WithAPIKeyGroupRouteRepository(routeRepo),
	)
	enable := true

	key, err := svc.Update(context.Background(), 10, 7, UpdateAPIKeyRequest{
		MultiGroupRoutingEnabled: &enable,
		BillingGroupIDs:          &[]int64{1, 2},
	})

	require.Nil(t, key)
	require.Equal(t, 500, infraerrors.Code(err))
	require.ErrorContains(t, err, "api key repository does not support transactions")
	require.Empty(t, repo.updatedKeys, "route mutation must not degrade to a non-atomic write")
	require.Empty(t, routeRepo.enabled)
}

func TestAPIKeyService_ListHydratesGroupRoutesBatch(t *testing.T) {
	repo := &apiKeyRepoStubForGroupRoute{keys: []APIKey{{ID: 1, UserID: 7, Key: "k1"}, {ID: 2, UserID: 7, Key: "k2"}}}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{1: {ID: 1, Status: StatusActive}, 2: {ID: 2, Status: StatusActive}}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{2: {APIKeyID: 2, GroupIDs: []int64{1, 2}}}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)

	keys, _, err := svc.List(context.Background(), 7, pagination.PaginationParams{Page: 1, PageSize: 10}, APIKeyListFilters{})

	require.NoError(t, err)
	require.Nil(t, keys[0].GroupRoute)
	require.NotNil(t, keys[1].GroupRoute)
	require.Equal(t, []int64{1, 2}, keys[1].GroupRoute.GroupIDs)
	require.Equal(t, [][]int64{{1, 2}}, routeRepo.batchCalls)
}

func TestAPIKeyService_ListByCurrentConcurrencyHydratesGroupRoutesBatch(t *testing.T) {
	repo := &apiKeyRepoStubForGroupRoute{keys: []APIKey{{ID: 1, UserID: 7, Key: "k1"}, {ID: 2, UserID: 7, Key: "k2"}}}
	groupRepo := &groupRepoStubForGroupRoute{groups: map[int64]*Group{1: {ID: 1, Status: StatusActive}, 2: {ID: 2, Status: StatusActive}}}
	routeRepo := &groupRouteRepoStub{routes: map[int64]*APIKeyGroupRoute{2: {APIKeyID: 2, GroupIDs: []int64{1, 2}}}}
	svc := testAPIKeyGroupRouteService(repo, groupRepo, routeRepo)

	keys, page, err := svc.List(context.Background(), 7, pagination.PaginationParams{
		Page:      1,
		PageSize:  1,
		SortBy:    apiKeySortCurrentConcurrency,
		SortOrder: pagination.SortOrderDesc,
	}, APIKeyListFilters{})

	require.NoError(t, err)
	require.Len(t, keys, 1)
	require.Equal(t, int64(2), keys[0].ID)
	require.NotNil(t, keys[0].GroupRoute)
	require.Equal(t, []int64{1, 2}, keys[0].GroupRoute.GroupIDs)
	require.Equal(t, [][]int64{{2}}, routeRepo.batchCalls)
	require.Equal(t, int64(2), page.Total)
}
