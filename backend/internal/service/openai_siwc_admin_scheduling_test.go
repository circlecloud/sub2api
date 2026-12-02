//go:build unit

package service

import (
	"context"
	"maps"
	"testing"

	"github.com/stretchr/testify/require"
)

type siwcAdminSwitchRepo struct{ *siwcIsolationRepo }

func (r *siwcAdminSwitchRepo) SetSchedulable(_ context.Context, _ int64, enabled bool) error {
	r.account.Schedulable = enabled
	return nil
}
func (r *siwcAdminSwitchRepo) ClearError(context.Context, int64) error {
	markAccountErrorStateCleared(r.account)
	return nil
}
func (r *siwcAdminSwitchRepo) ClearRateLimit(context.Context, int64) error              { return nil }
func (r *siwcAdminSwitchRepo) ClearAntigravityQuotaScopes(context.Context, int64) error { return nil }
func (r *siwcAdminSwitchRepo) ClearModelRateLimits(context.Context, int64) error        { return nil }
func (r *siwcAdminSwitchRepo) ClearTempUnschedulable(context.Context, int64) error      { return nil }

type siwcBulkCaptureRepo struct {
	*bulkAccountRepoBehaviorStub
	updates AccountBulkUpdate
}

func (r *siwcBulkCaptureRepo) BulkUpdate(ctx context.Context, ids []int64, updates AccountBulkUpdate) (int64, error) {
	r.updates = updates
	return r.bulkAccountRepoBehaviorStub.BulkUpdate(ctx, ids, updates)
}

func TestSIWCAdministratorCanEnableQualifiedAndAlwaysDisable(t *testing.T) {
	account := siwcInferenceAccount(71)
	account.Schedulable = false
	repo := &siwcAdminSwitchRepo{&siwcIsolationRepo{account: account}}
	admin := &adminServiceImpl{accountRepo: repo}
	updated, err := admin.SetAccountSchedulable(context.Background(), 71, true)
	require.NoError(t, err)
	require.True(t, updated.IsSchedulable())
	repo.account.Credentials["siwc_authorization_status"] = "revoked"
	_, err = admin.SetAccountSchedulable(context.Background(), 71, true)
	require.Error(t, err)
	updated, err = admin.SetAccountSchedulable(context.Background(), 71, false)
	require.NoError(t, err)
	require.False(t, updated.Schedulable)
	for _, enabled := range []bool{false, true} {
		repo.account.Schedulable = enabled
		updated, err = admin.ClearAccountError(context.Background(), 71)
		require.NoError(t, err)
		require.Equal(t, enabled, updated.Schedulable)
		require.False(t, updated.IsSchedulable(), "error clearing cannot restore revoked authorization")
	}
}

func TestSIWCBulkSchedulingReturnsQualifiedAndRejectedAccountResults(t *testing.T) {
	qualified, revoked := siwcInferenceAccount(71), siwcInferenceAccount(72)
	revoked.Credentials["siwc_authorization_status"] = "revoked"
	legacy := &Account{ID: 73, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
	insufficient := siwcInferenceAccount(74)
	insufficient.Credentials["scope"] = "openid profile email offline_access"
	for _, filter := range []bool{false, true} {
		repo := &bulkAccountRepoBehaviorStub{
			getByIDsAccounts: []*Account{qualified, revoked, legacy, insufficient},
			resolveTargets: []BulkAccountTargetRef{
				{ID: 71, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
				{ID: 72, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
				{ID: 73, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
				{ID: 74, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
				{ID: 75, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
			},
		}
		enabled := true
		input := &BulkUpdateAccountsInput{AccountIDs: []int64{71, 72, 73, 74, 75}, Schedulable: &enabled}
		if filter {
			input.AccountIDs = nil
			input.Filters = &AccountBulkFilter{Platform: PlatformOpenAI}
		}
		result, err := (&adminServiceImpl{accountRepo: repo}).BulkUpdateAccounts(context.Background(), input)
		require.NoError(t, err)
		require.Equal(t, 2, result.Success)
		require.Equal(t, 3, result.Failed)
		require.Equal(t, []int64{71, 72, 73, 74, 75}, repo.getByIDsInput)
		require.Equal(t, []int64{71, 73}, repo.bulkUpdateIDs)
		require.Equal(t, []int64{71, 73}, result.SuccessIDs)
		require.Equal(t, []int64{72, 74, 75}, result.FailedIDs)
		require.Len(t, result.Results, 5)
		require.Contains(t, result.Results[0].Error, "revoked")
		require.Contains(t, result.Results[1].Error, "required scopes")
		require.Equal(t, ErrAccountNotFound.Error(), result.Results[2].Error)
	}
}

func TestSIWCAdminExtraEditsPreserveManagedCatalogAndIgnoreInjection(t *testing.T) {
	for _, inputExtra := range []map[string]any{{}, {OpenAISiwcModelCatalogExtraKey: map[string]any{"models": []string{"forged"}}, OpenAISiwcModelCatalogRevisionExtraKey: int64(999)}} {
		account := siwcInferenceAccount(71)
		account.Extra = map[string]any{OpenAISiwcModelCatalogExtraKey: map[string]any{"models": []string{"managed"}}, OpenAISiwcModelCatalogRevisionExtraKey: int64(7)}
		repo := &siwcIsolationRepo{account: account}
		admin := &adminServiceImpl{accountRepo: repo}
		updated, err := admin.UpdateAccount(context.Background(), 71, &UpdateAccountInput{Name: "edited", Extra: maps.Clone(inputExtra)})
		require.NoError(t, err)
		require.Equal(t, account.Extra[OpenAISiwcModelCatalogExtraKey], updated.Extra[OpenAISiwcModelCatalogExtraKey])
		require.Equal(t, int64(7), updated.Extra[OpenAISiwcModelCatalogRevisionExtraKey])
		bulkRepo := &siwcBulkCaptureRepo{bulkAccountRepoBehaviorStub: &bulkAccountRepoBehaviorStub{getByIDsAccounts: []*Account{account}}}
		_, err = (&adminServiceImpl{accountRepo: bulkRepo}).BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{71}, Extra: maps.Clone(inputExtra)})
		require.NoError(t, err)
		require.NotContains(t, bulkRepo.updates.Extra, OpenAISiwcModelCatalogExtraKey)
		require.NotContains(t, bulkRepo.updates.Extra, OpenAISiwcModelCatalogRevisionExtraKey)
	}
}
