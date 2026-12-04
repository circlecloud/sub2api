package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type siwcModelListAdminFixture struct {
	openAIModelListAdminStub
	t            *testing.T
	parents      map[int64]*Account
	batchReads   int
	accountReads int
}

func (f *siwcModelListAdminFixture) ListAccounts(ctx context.Context, page, size int, filters AccountListFilters, sort, order string) ([]Account, int64, error) {
	require.Equal(f.t, AccountListFilters{Platform: PlatformOpenAI, AccountType: AccountTypeOAuth, ShadowType: UpstreamProtocolSIWC}, filters)
	require.Equal(f.t, openAIModelListAccountSearchPageSize, size)
	require.Equal(f.t, "id", sort)
	require.Equal(f.t, "asc", order)
	return f.openAIModelListAdminStub.ListAccounts(ctx, page, size, filters, sort, order)
}

func (f *siwcModelListAdminFixture) GetAccount(ctx context.Context, id int64) (*Account, error) {
	f.accountReads++
	if parent := f.parents[id]; parent != nil {
		return parent, nil
	}
	return f.openAIModelListAdminStub.GetAccount(ctx, id)
}

func (f *siwcModelListAdminFixture) GetAccountsByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	f.batchReads++
	parents := make([]*Account, 0, len(ids))
	for _, id := range ids {
		if parent := f.parents[id]; parent != nil {
			parents = append(parents, parent)
		}
	}
	return parents, nil
}

func (f *siwcModelListAdminFixture) addAccount(id int64, plan string) (*Account, *Account) {
	account := siwcInferenceAccount(id)
	account.Name = fmt.Sprintf("SIWC %d", id)
	account.GroupIDs = []int64{2}
	parent := siwcInferenceParent(id)
	parent.Name = "Parent fixture"
	parent.GroupIDs = []int64{1}
	parent.Credentials["plan_type"] = plan
	f.parents[parent.ID] = parent
	f.accounts = append(f.accounts, *account)
	return parent, account
}

func newSIWCModelListAdminFixture(t *testing.T) *siwcModelListAdminFixture {
	return &siwcModelListAdminFixture{t: t, openAIModelListAdminStub: openAIModelListAdminStub{paginate: true}, parents: make(map[int64]*Account)}
}

type siwcModelListFetcherFunc func(context.Context, *Account) ([]string, error)

func (f siwcModelListFetcherFunc) FetchSIWCSettingsModelIDs(ctx context.Context, a *Account) ([]string, error) {
	return f(ctx, a)
}

func TestSIWCSettingsModelListSearchUsesCurrentParentAndBatchesPages(t *testing.T) {
	admin := newSIWCModelListAdminFixture(t)
	for id := int64(1); id <= 108; id++ {
		plan := "free"
		if id > 100 {
			plan = "plus"
		}
		_, account := admin.addAccount(id, plan)
		account.Credentials["plan_type"] = "free"
	}
	admin.accounts[100].Credentials[SIWCShadowParentIdentityCredentialKey] = "stale-fixture-binding"
	svc := NewOpenAISIWCModelListService(admin, nil, nil)
	items, err := svc.SearchCandidates(t.Context(), " PAID ", " SYNTHETIC@EXAMPLE.INVALID ")
	require.NoError(t, err)
	require.Equal(t, []int64{102, 103, 104, 105, 106}, openAIModelListServiceCandidateIDs(items))
	require.Equal(t, OpenAIModelListAccountCandidate{ID: 102, Name: "SIWC 102", Email: "synthetic@example.invalid", PlanType: "plus", Type: AccountTypeOAuth, Status: StatusActive}, items[0])
	require.Equal(t, 3, admin.listCalls)
	require.Equal(t, 3, admin.batchReads)
	require.Zero(t, admin.accountReads)
}

func TestSIWCSettingsModelListRequiresReadableChildAndParent(t *testing.T) {
	admin := newSIWCModelListAdminFixture(t)
	parent, child := admin.addAccount(1, "free")
	fetcher := siwcModelListFetcherFunc(func(context.Context, *Account) ([]string, error) {
		t.Fatal("unauthorized or mismatched accounts must not fetch")
		return nil, nil
	})
	svc := NewOpenAISIWCModelListService(admin, newKiroTestSettingService(newKiroTestSettingRepo()), fetcher)
	readScope := func(groups ...int64) context.Context {
		return adminaccess.WithPrincipal(t.Context(), &adminaccess.Principal{Policy: adminaccess.Policy{Rules: []adminaccess.Rule{{
			AccountTypes: []string{AccountTypeOAuth}, GroupIDs: groups, Permissions: []string{"accounts.read"},
		}}}})
	}
	for _, groups := range [][]int64{{1}, {2}} {
		ctx := readScope(groups...)
		items, err := svc.SearchCandidates(ctx, "free", "")
		require.NoError(t, err)
		require.Empty(t, items)
		_, err = svc.Sync(ctx, "free", child.ID)
		require.ErrorIs(t, err, errSIWCModelListAccount)
	}
	items, err := svc.SearchCandidates(readScope(1, 2), "free", "parent fixture")
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Empty(t, items[0].Email)
	items, err = svc.SearchCandidates(readScope(1, 2), "free", "synthetic@example.invalid")
	require.NoError(t, err)
	require.Empty(t, items)
	for _, tc := range []struct {
		tier string
		id   int64
	}{{"unknown", child.ID}, {"free", 0}, {"free", parent.ID}, {"paid", child.ID}, {"free", 999}} {
		_, err := svc.Sync(t.Context(), tc.tier, tc.id)
		require.Error(t, err)
	}
	delete(admin.parents, parent.ID)
	_, err = svc.Sync(t.Context(), "free", child.ID)
	require.ErrorIs(t, err, errSIWCModelListAccount)
}

func TestSIWCSettingsModelListSyncWritesOnlyAcceptedTier(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tier     string
		plan     string
		mutate   func(*Account, *Account)
		models   []string
		fetchErr error
		reason   string
	}{
		{name: "free with rotated token", tier: "free", plan: "free", models: []string{" gpt-new ", "", "gpt-new", "other-model"}, mutate: func(_, child *Account) { child.Credentials["access_token"] = "rotated-fixture-token" }},
		{name: "paid", tier: "paid", plan: "plus", models: []string{" gpt-new ", "", "gpt-new", "other-model"}},
		{name: "upstream error", tier: "free", plan: "free", fetchErr: newUpstreamModelSyncUpstreamError("SIWC upstream failed", errors.New("fixture-private-detail"))},
		{name: "empty", tier: "free", plan: "free", models: []string{" "}, reason: "SIWC_MODEL_EMPTY"},
		{name: "invalid model", tier: "free", plan: "free", models: []string{"gpt-new", "unsafe model"}, reason: "SIWC_MODEL_INVALID"},
		{name: "plan changes during fetch", tier: "free", plan: "free", models: []string{"gpt-new"}, reason: "SIWC_MODEL_ACCOUNT_TIER", mutate: func(parent, _ *Account) { parent.Credentials["plan_type"] = "plus" }},
		{name: "subject changes during fetch", tier: "free", plan: "free", models: []string{"gpt-new"}, reason: "SIWC_MODEL_ACCOUNT_CHANGED", mutate: func(_, child *Account) { child.Credentials["verified_subject"] = "other-fixture-subject" }},
		{name: "parent identity changes during fetch", tier: "free", plan: "free", models: []string{"gpt-new"}, reason: "OPENAI_SIWC_PARENT_IDENTITY_MISMATCH", mutate: func(parent, _ *Account) { parent.Credentials["organization_id"] = "other-fixture-org" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			admin := newSIWCModelListAdminFixture(t)
			parent, child := admin.addAccount(1, tc.plan)
			repo := newKiroTestSettingRepo()
			repo.data[SettingKeyOpenAISIWCFreeModelIDs] = `["old-free"]`
			repo.data[SettingKeyOpenAISIWCPaidModelIDs] = `["old-paid"]`
			repo.data[SettingKeyOpenAIExcelFreeModels] = `["old-excel"]`
			fetcher := siwcModelListFetcherFunc(func(_ context.Context, selected *Account) ([]string, error) {
				require.Equal(t, child.ID, selected.ID)
				if tc.mutate != nil {
					tc.mutate(parent, child)
				}
				return tc.models, tc.fetchErr
			})
			svc := NewOpenAISIWCModelListService(admin, newKiroTestSettingService(repo), fetcher)
			ids, err := svc.Sync(t.Context(), tc.tier, child.ID)
			want := map[string]string{SettingKeyOpenAISIWCFreeModelIDs: `["old-free"]`, SettingKeyOpenAISIWCPaidModelIDs: `["old-paid"]`, SettingKeyOpenAIExcelFreeModels: `["old-excel"]`}
			if tc.fetchErr != nil || tc.reason != "" {
				require.Error(t, err)
				require.Empty(t, ids)
				require.Equal(t, tc.reason, infraerrors.Reason(err))
			} else {
				require.NoError(t, err)
				require.Equal(t, []string{"gpt-new", "other-model"}, ids)
				key := SettingKeyOpenAISIWCFreeModelIDs
				if tc.tier == "paid" {
					key = SettingKeyOpenAISIWCPaidModelIDs
				}
				want[key] = `["gpt-new","other-model"]`
			}
			require.Equal(t, want, repo.data)
		})
	}
}
