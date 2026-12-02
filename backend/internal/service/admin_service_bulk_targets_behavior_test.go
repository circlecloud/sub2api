package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

type bulkAccountRepoBehaviorStub struct {
	AccountRepository

	previewFilter AccountBulkFilter
	previewResult *BulkAccountTargetPreview
	previewErr    error

	resolveCalled  bool
	resolveFilter  AccountBulkFilter
	resolveTargets []BulkAccountTargetRef
	resolveErr     error

	bulkUpdateCalled bool
	bulkUpdateIDs    []int64
	bulkUpdateErr    error

	bulkUpdateByFilterCalled  bool
	bulkUpdateByFilterFilter  AccountBulkFilter
	bulkUpdateByFilterUpdates AccountBulkUpdate
	bulkUpdateByFilterRows    int64
	bulkUpdateByFilterErr     error

	getByIDsInput    []int64
	getByIDsAccounts []*Account
	getByIDsErr      error

	bindGroupsCalls     []int64
	batchBindAccountIDs []int64
	batchBindGroupIDs   []int64
	batchBindErr        error
}

func (r *bulkAccountRepoBehaviorStub) PreviewBulkUpdateTargets(_ context.Context, filter AccountBulkFilter) (*BulkAccountTargetPreview, error) {
	r.previewFilter = filter
	if r.previewErr != nil {
		return nil, r.previewErr
	}
	return r.previewResult, nil
}

func (r *bulkAccountRepoBehaviorStub) ResolveBulkUpdateTargets(_ context.Context, filter AccountBulkFilter) ([]BulkAccountTargetRef, error) {
	r.resolveCalled = true
	r.resolveFilter = filter
	if r.resolveErr != nil {
		return nil, r.resolveErr
	}
	return append([]BulkAccountTargetRef(nil), r.resolveTargets...), nil
}

func (r *bulkAccountRepoBehaviorStub) BulkUpdate(_ context.Context, ids []int64, _ AccountBulkUpdate) (int64, error) {
	r.bulkUpdateCalled = true
	r.bulkUpdateIDs = append([]int64(nil), ids...)
	if r.bulkUpdateErr != nil {
		return 0, r.bulkUpdateErr
	}
	return int64(len(ids)), nil
}

func (r *bulkAccountRepoBehaviorStub) BulkUpdateByFilter(_ context.Context, filter AccountBulkFilter, updates AccountBulkUpdate) (int64, error) {
	r.bulkUpdateByFilterCalled = true
	r.bulkUpdateByFilterFilter = filter
	r.bulkUpdateByFilterUpdates = updates
	if r.bulkUpdateByFilterErr != nil {
		return 0, r.bulkUpdateByFilterErr
	}
	return r.bulkUpdateByFilterRows, nil
}

func (r *bulkAccountRepoBehaviorStub) GetByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	r.getByIDsInput = append([]int64(nil), ids...)
	if r.getByIDsErr != nil {
		return nil, r.getByIDsErr
	}
	return append([]*Account(nil), r.getByIDsAccounts...), nil
}

func (r *bulkAccountRepoBehaviorStub) BindGroups(_ context.Context, accountID int64, _ []int64) error {
	r.bindGroupsCalls = append(r.bindGroupsCalls, accountID)
	return nil
}

func (r *bulkAccountRepoBehaviorStub) BindGroupsBatch(_ context.Context, accountIDs []int64, groupIDs []int64) error {
	r.batchBindAccountIDs = append([]int64(nil), accountIDs...)
	r.batchBindGroupIDs = append([]int64(nil), groupIDs...)
	return r.batchBindErr
}

type bulkGroupRepoBehaviorStub struct {
	GroupRepository
	groups map[int64]*Group
}

func (r *bulkGroupRepoBehaviorStub) GetByID(_ context.Context, id int64) (*Group, error) {
	if r.groups != nil {
		if group, ok := r.groups[id]; ok {
			return group, nil
		}
	}
	return &Group{ID: id, Name: "group"}, nil
}

func (r *bulkGroupRepoBehaviorStub) ExistsByIDs(_ context.Context, ids []int64) (map[int64]bool, error) {
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

func TestAdminService_PreviewBulkUpdateTargets_UsesRepositoryPreview(t *testing.T) {
	repo := &bulkAccountRepoBehaviorStub{
		previewResult: &BulkAccountTargetPreview{Count: 2, Platforms: []string{PlatformOpenAI}, Types: []string{AccountTypeOAuth}},
	}
	svc := &adminServiceImpl{accountRepo: repo}

	filter := AccountBulkFilter{Platform: PlatformOpenAI, AccountType: AccountTypeOAuth, Search: "bulk"}
	got, err := svc.PreviewBulkUpdateTargets(context.Background(), filter)

	require.NoError(t, err)
	require.Equal(t, repo.previewResult, got)
	require.Equal(t, filter, repo.previewFilter)
}

func TestAdminService_ResolveBulkUpdateTargets_UsesRepositoryResolver(t *testing.T) {
	targets := []BulkAccountTargetRef{{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth}}
	repo := &bulkAccountRepoBehaviorStub{resolveTargets: targets}
	svc := &adminServiceImpl{accountRepo: repo}

	filter := AccountBulkFilter{Platform: PlatformOpenAI, GroupIDs: "12", GroupExact: true}
	got, err := svc.ResolveBulkUpdateTargets(context.Background(), filter)

	require.NoError(t, err)
	require.Equal(t, targets, got)
	require.Equal(t, filter, repo.resolveFilter)
}

func TestAdminService_BulkUpdateAccounts_IDScopeUsesBatchBindGroups(t *testing.T) {
	repo := &bulkAccountRepoBehaviorStub{
		getByIDsAccounts: []*Account{{ID: 1, Platform: PlatformOpenAI}, {ID: 2, Platform: PlatformOpenAI}},
	}
	svc := &adminServiceImpl{
		accountRepo: repo,
		groupRepo:   &bulkGroupRepoBehaviorStub{},
	}
	groupIDs := []int64{10, 11}
	schedulable := true

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs:  []int64{1, 2},
		GroupIDs:    &groupIDs,
		Schedulable: &schedulable,
	})

	require.NoError(t, err)
	require.Equal(t, []int64{1, 2}, repo.bulkUpdateIDs)
	require.Equal(t, []int64{1, 2}, repo.batchBindAccountIDs)
	require.Equal(t, groupIDs, repo.batchBindGroupIDs)
	require.Empty(t, repo.bindGroupsCalls, "batch binder should replace per-account BindGroups calls")
	require.Equal(t, 2, result.Success)
	require.Equal(t, []int64{1, 2}, result.SuccessIDs)
}

func TestAdminService_BulkUpdateAccounts_RejectsBothIDsAndFilters(t *testing.T) {
	repo := &bulkAccountRepoBehaviorStub{}
	svc := &adminServiceImpl{accountRepo: repo}
	schedulable := true

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs:  []int64{1},
		Filters:     &AccountBulkFilter{Platform: PlatformOpenAI},
		Schedulable: &schedulable,
	})

	require.Nil(t, result)
	require.Error(t, err)
	require.Contains(t, err.Error(), "exactly one of account_ids or filters must be provided")
	require.Empty(t, repo.bulkUpdateIDs)
}

func TestAdminService_BulkUpdateAccounts_ClearGroupsSkipsMixedChannelCheck(t *testing.T) {
	repo := &bulkAccountRepoBehaviorStub{
		resolveTargets: []BulkAccountTargetRef{
			{ID: 1, Platform: PlatformAntigravity, Type: AccountTypeOAuth},
			{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeOAuth},
		},
	}
	svc := &adminServiceImpl{accountRepo: repo}
	groupIDs := []int64{}
	schedulable := false

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		Filters:     &AccountBulkFilter{Platform: PlatformAnthropic, Search: "bulk"},
		GroupIDs:    &groupIDs,
		Schedulable: &schedulable,
	})

	require.NoError(t, err)
	require.Equal(t, 2, result.Success)
	require.Equal(t, []int64{1, 2}, repo.bulkUpdateIDs)
	require.Equal(t, []int64{1, 2}, repo.batchBindAccountIDs)
	require.Empty(t, repo.batchBindGroupIDs)
}

func TestAdminService_BulkUpdateAccounts_NonEmptyGroupsRequireMixedChannelConfirmation(t *testing.T) {
	repo := &bulkAccountRepoBehaviorStub{
		resolveTargets: []BulkAccountTargetRef{
			{ID: 1, Platform: PlatformAntigravity, Type: AccountTypeOAuth},
			{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeOAuth},
		},
		getByIDsAccounts: []*Account{
			{ID: 1, Platform: PlatformAntigravity, Type: AccountTypeOAuth},
			{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeOAuth},
		},
	}
	svc := &adminServiceImpl{
		accountRepo: repo,
		groupRepo: &bulkGroupRepoBehaviorStub{groups: map[int64]*Group{
			10: {ID: 10, Name: "mixed-target"},
		}},
	}
	groupIDs := []int64{10}
	schedulable := false

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		Filters:     &AccountBulkFilter{Platform: PlatformAnthropic, Search: "bulk"},
		GroupIDs:    &groupIDs,
		Schedulable: &schedulable,
	})

	require.Nil(t, result)
	require.Error(t, err)
	var mixed *MixedChannelError
	require.True(t, errors.As(err, &mixed), "expected mixed-channel error, got %T", err)
	require.Equal(t, int64(10), mixed.GroupID)
	require.Equal(t, "mixed-target", mixed.GroupName)
	require.Empty(t, repo.bulkUpdateIDs, "mixed-channel pre-check must run before writes")
	require.Empty(t, repo.batchBindAccountIDs)
}

func TestAdminService_BulkUpdateAccounts_FilterSchedulableUsesRepositoryFilterUpdate(t *testing.T) {
	repo := &bulkAccountRepoBehaviorStub{bulkUpdateByFilterRows: 25}
	svc := &adminServiceImpl{accountRepo: repo}
	schedulable := false
	filter := AccountBulkFilter{Platform: PlatformOpenAI, AccountType: AccountTypeOAuth, GroupIDs: "12", GroupExact: true, Search: "filtered"}

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		Filters:     &filter,
		Schedulable: &schedulable,
	})

	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, repo.bulkUpdateByFilterCalled, "filter schedulable update should use repository SQL filter update")
	require.Equal(t, filter, repo.bulkUpdateByFilterFilter)
	require.NotNil(t, repo.bulkUpdateByFilterUpdates.Schedulable)
	require.False(t, *repo.bulkUpdateByFilterUpdates.Schedulable)
	require.False(t, repo.resolveCalled, "filter schedulable update must not resolve all target IDs")
	require.False(t, repo.bulkUpdateCalled, "filter schedulable update must not use id-array bulk update")
	require.Equal(t, 25, result.Success)
	require.Zero(t, result.Failed)
	require.Empty(t, result.SuccessIDs)
	require.Empty(t, result.Results)
}

func TestAdminService_BulkUpdateAccounts_FiltersModeUsesResolvedTargets(t *testing.T) {
	repo := &bulkAccountRepoBehaviorStub{
		resolveTargets: []BulkAccountTargetRef{
			{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
			{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
		},
		getByIDsAccounts: []*Account{
			{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive},
			{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive},
		},
	}
	svc := &adminServiceImpl{accountRepo: repo}
	schedulable := true
	priority := 10

	result, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		Filters:     &AccountBulkFilter{Platform: PlatformOpenAI, GroupIDs: "12", GroupExact: true},
		Schedulable: &schedulable,
		Priority:    &priority,
	})

	require.NoError(t, err)
	require.Equal(t, []int64{7, 11}, repo.bulkUpdateIDs)
	require.Equal(t, []int64{7, 11}, repo.getByIDsInput)
	require.Equal(t, AccountBulkFilter{Platform: PlatformOpenAI, GroupIDs: "12", GroupExact: true}, repo.resolveFilter)
	require.Equal(t, 2, result.Success)
	require.Equal(t, []int64{7, 11}, result.SuccessIDs)
}
