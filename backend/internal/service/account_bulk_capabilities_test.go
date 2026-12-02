package service

import (
	"context"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func bulkExcelAccount(id int64) *Account {
	parent := int64(100)
	return &Account{ID: id, ParentAccountID: &parent, Platform: PlatformOpenAI, Type: AccountTypeOAuth, UpstreamProtocol: UpstreamProtocolExcel, QuotaDimension: QuotaDimensionGlobal, Credentials: map[string]any{}, Extra: map[string]any{}}
}

func TestBulkAccountCapabilitiesIdentityIntersection(t *testing.T) {
	excel := bulkExcelAccount(1)
	parent := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	spark := *excel
	spark.UpstreamProtocol, spark.QuotaDimension = UpstreamProtocolDefault, QuotaDimensionSpark
	siwc := *excel
	siwc.UpstreamProtocol = UpstreamProtocolSIWC
	for _, tc := range []struct {
		name                                         string
		accounts                                     []*Account
		all, has, other, proxy, rules, compact, long bool
		min                                          int
	}{
		{"empty", nil, false, false, false, false, false, false, false, 1},
		{"excel", []*Account{excel}, true, true, false, true, true, false, false, 0},
		{"ordinary", []*Account{parent}, false, false, false, true, true, true, true, 1},
		{"siwc route", []*Account{&siwc}, false, false, true, true, false, false, false, 1},
		{"parent with siwc", []*Account{parent, &siwc}, false, false, true, true, false, false, false, 1},
		{"mixed parent", []*Account{excel, parent}, false, true, false, true, true, false, false, 1},
		{"mixed spark", []*Account{excel, &spark}, false, true, true, false, false, false, false, 1},
		{"parent with spark", []*Account{parent, &spark}, false, false, true, false, false, true, true, 1},
		{"spark only", []*Account{&spark}, false, false, true, false, false, true, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := SummarizeBulkAccountCapabilities(tc.accounts)
			require.True(t, got.IdentityComplete)
			require.Equal(t, tc.all, got.AllExcel)
			require.Equal(t, tc.has, got.HasExcel)
			require.Equal(t, tc.other, got.HasOtherShadow)
			require.Equal(t, tc.proxy, got.CanEditProxy)
			require.Equal(t, tc.rules, got.CanEditTempUnschedulable)
			require.Equal(t, tc.compact, got.CanEditCompact)
			require.Equal(t, tc.long, got.CanEditLongContext)
			require.Equal(t, tc.all, got.CanEditExcelFastBilling)
			require.Equal(t, tc.min, got.MinConcurrency)
		})
	}
	for _, mutate := range []func(*Account){
		func(a *Account) { *a.ParentAccountID = 0 },
		func(a *Account) { a.Platform = PlatformAnthropic },
		func(a *Account) { a.Type = AccountTypeWeb },
		func(a *Account) { a.QuotaDimension = QuotaDimensionSpark },
		func(a *Account) { a.UpstreamProtocol = "excel " },
	} {
		a := bulkExcelAccount(1)
		mutate(a)
		got := SummarizeBulkAccountCapabilities([]*Account{a})
		require.False(t, got.AllExcel)
		require.True(t, got.HasOtherShadow)
		require.False(t, got.CanEditProxy)
	}
	legacy := bulkExcelAccount(1)
	legacy.QuotaDimension = ""
	require.True(t, SummarizeBulkAccountCapabilities([]*Account{legacy}).AllExcel)
	incomplete := SummarizeBulkAccountCapabilities([]*Account{excel, nil})
	require.False(t, incomplete.IdentityComplete)
	require.False(t, incomplete.CanEditProxy)
	require.False(t, incomplete.CanEditExcelFastBilling)
}

func TestBulkExcelCredentialsIncrementalSemantics(t *testing.T) {
	for _, tc := range []struct {
		name  string
		patch map[string]any
		tier  bool
	}{
		{"omitted", map[string]any{"model_mapping": map[string]any{}}, true},
		{"inherit", map[string]any{excelFastBillingCredentialKey: nil}, false},
		{"disabled", map[string]any{excelFastBillingCredentialKey: map[string]any{"enabled": false, "models": []string{}}}, false},
		{"all models", map[string]any{excelFastBillingCredentialKey: map[string]any{"enabled": true, "models": []string{}}}, true},
		{"clear rules", map[string]any{"temp_unschedulable_enabled": false, "temp_unschedulable_rules": []any{}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := bulkExcelAccount(1)
			a.Credentials = map[string]any{excelFastBillingCredentialKey: map[string]any{"enabled": true, "models": []string{}}, "compact_model_mapping": map[string]any{"keep": "compact"}, "header_overrides": map[string]any{"x-test": "keep"}, "model_mapping": map[string]any{"before": "model"}, "temp_unschedulable_enabled": true, "temp_unschedulable_rules": []any{map[string]any{"status_code": 429}}}
			repo := newExcelLifecycleRepo()
			repo.accounts[1] = a
			svc := &adminServiceImpl{accountRepo: repo}
			_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{1}, Credentials: tc.patch})
			require.NoError(t, err)
			require.Equal(t, tc.tier, excelFastBillingTier(a, OpenAIExcelSettings{}, "any-model") != nil)
			require.Equal(t, map[string]any{"keep": "compact"}, a.Credentials["compact_model_mapping"])
			require.Equal(t, map[string]any{"x-test": "keep"}, a.Credentials["header_overrides"])
			for key, value := range tc.patch {
				require.Equal(t, value, a.Credentials[key])
			}
		})
	}
}

type bulkExcelResolvedRepo struct {
	*excelLifecycleRepo
	resolved []BulkAccountTargetRef
	loaded   bool
	writes   int
}

func (r *bulkExcelResolvedRepo) ResolveBulkUpdateTargets(context.Context, AccountBulkFilter) ([]BulkAccountTargetRef, error) {
	return r.resolved, nil
}
func (r *bulkExcelResolvedRepo) GetByIDs(ctx context.Context, ids []int64) ([]*Account, error) {
	r.loaded = true
	var accounts []*Account
	for _, id := range ids {
		if account := r.accounts[id]; account != nil {
			accounts = append(accounts, cloneExcelLifecycleAccount(account))
		}
	}
	return accounts, nil
}
func (r *bulkExcelResolvedRepo) BulkUpdate(ctx context.Context, ids []int64, u AccountBulkUpdate) (int64, error) {
	r.writes++
	return r.excelLifecycleRepo.BulkUpdate(ctx, ids, u)
}

func TestBulkExcelRevalidatesResolvedTargets(t *testing.T) {
	for _, mode := range []string{"ids", "filters"} {
		for _, kind := range []string{"parent", "spark", "wrong quota", "missing"} {
			t.Run(mode+"/"+kind, func(t *testing.T) {
				a, b := bulkExcelAccount(1), bulkExcelAccount(2)
				switch kind {
				case "parent":
					b.ParentAccountID = nil
				case "spark":
					b.UpstreamProtocol = UpstreamProtocolDefault
					b.QuotaDimension = QuotaDimensionSpark
				case "wrong quota":
					b.QuotaDimension = QuotaDimensionSpark
				}
				repo := &bulkExcelResolvedRepo{excelLifecycleRepo: newExcelLifecycleRepo(), resolved: []BulkAccountTargetRef{{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, {ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth}}}
				repo.accounts[1] = a
				if kind != "missing" {
					repo.accounts[2] = b
				}
				input := &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2}, Credentials: map[string]any{excelFastBillingCredentialKey: nil}}
				if mode == "filters" {
					input.AccountIDs = nil
					input.Filters = &AccountBulkFilter{Platform: PlatformOpenAI}
				}
				svc := &adminServiceImpl{accountRepo: repo}
				_, err := svc.BulkUpdateAccounts(context.Background(), input)
				require.Error(t, err)
				require.True(t, repo.loaded)
				require.Zero(t, repo.writes)
				if kind == "missing" {
					require.ErrorIs(t, err, ErrAccountNotFound)
				} else {
					require.Equal(t, "ACCOUNT_BULK_CAPABILITY_MISMATCH", infraerrors.Reason(err))
				}
			})
		}
	}
}

func TestBulkExcelRejectsUnsupportedPatchesBeforeWriting(t *testing.T) {
	for _, credentials := range []map[string]any{
		{"access_token": "forbidden"},
		{"compact_model_mapping": map[string]any{}},
		{excelFastBillingCredentialKey: map[string]any{"enabled": "false"}},
		{excelFastBillingCredentialKey: map[string]any{"enabled": true, "models": []string{" "}}},
	} {
		repo := &bulkExcelResolvedRepo{excelLifecycleRepo: newExcelLifecycleRepo()}
		repo.accounts[1] = bulkExcelAccount(1)
		svc := &adminServiceImpl{accountRepo: repo}
		_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{1}, Credentials: credentials})
		require.Error(t, err)
		require.Zero(t, repo.writes)
	}
}

func TestBulkExcelMixedRulesAndLongContext(t *testing.T) {
	for _, otherKind := range []string{"parent", "spark"} {
		for _, longContext := range []bool{false, true} {
			repo := &bulkExcelResolvedRepo{excelLifecycleRepo: newExcelLifecycleRepo()}
			repo.accounts[1] = bulkExcelAccount(1)
			other := bulkExcelAccount(2)
			other.UpstreamProtocol = UpstreamProtocolDefault
			if otherKind == "parent" {
				other.ParentAccountID = nil
			} else {
				other.QuotaDimension = QuotaDimensionSpark
			}
			repo.accounts[2] = other
			input := &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2}, Credentials: map[string]any{"temp_unschedulable_enabled": false, "temp_unschedulable_rules": []any{}}}
			if longContext {
				input.Credentials = nil
				input.Extra = map[string]any{openAILongContextBillingEnabledKey: false}
			}
			_, err := (&adminServiceImpl{accountRepo: repo}).BulkUpdateAccounts(context.Background(), input)
			if !longContext && otherKind == "parent" {
				require.NoError(t, err)
				require.Equal(t, 1, repo.writes)
			} else {
				require.Error(t, err)
				require.Zero(t, repo.writes)
			}
		}
	}
}

func TestBulkCapabilitiesRejectIncompleteIdentity(t *testing.T) {
	for _, mutate := range []func(*Account){
		func(a *Account) { *a.ParentAccountID = 0 },
		func(a *Account) { a.ParentAccountID = nil },
		func(a *Account) { a.UpstreamProtocol = "unknown" },
		func(a *Account) { a.QuotaDimension = "unknown" },
	} {
		a := bulkExcelAccount(1)
		mutate(a)
		c := SummarizeBulkAccountCapabilities([]*Account{a})
		require.False(t, c.IdentityComplete)
		require.False(t, c.AllExcel)
		require.False(t, c.CanEditProxy)
		require.False(t, c.CanEditTempUnschedulable)
		require.False(t, c.CanEditCompact)
		require.False(t, c.CanEditLongContext)
	}
}

func TestBulkExcelZeroResourceValues(t *testing.T) {
	repo := newExcelLifecycleRepo()
	repo.accounts[1] = bulkExcelAccount(1)
	load, zero, rate := 5, 0, 0.0
	repo.accounts[1].LoadFactor = &load
	svc := &adminServiceImpl{accountRepo: repo}
	_, err := svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{1}, Concurrency: &zero, RateMultiplier: &rate, LoadFactor: &zero})
	require.NoError(t, err)
	require.Zero(t, repo.accounts[1].Concurrency)
	require.Equal(t, &rate, repo.accounts[1].RateMultiplier)
	require.Nil(t, repo.accounts[1].LoadFactor)
	repo.accounts[2] = &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	_, err = svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{AccountIDs: []int64{1, 2}, Concurrency: &zero})
	require.Equal(t, "ACCOUNT_BULK_CAPABILITY_MISMATCH", infraerrors.Reason(err))
}
