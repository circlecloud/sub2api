package service

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestCreateExcelShadowCoexistsWithIndependentStorage(t *testing.T) {
	ctx := context.Background()
	repo := newExcelLifecycleRepo()
	svc := &adminServiceImpl{accountRepo: repo, cfg: &config.Config{}}
	proxyID := int64(7)
	rate, load := 1.5, 9
	parent := &Account{Name: "parent", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 6, Priority: 42, RateMultiplier: &rate, LoadFactor: &load, ProxyID: &proxyID, Credentials: map[string]any{"access_token": "secret", "refresh_token": "secret", "header_override_enabled": true, "header_overrides": map[string]any{"x-parent": "private"}}, Extra: map[string]any{openAILongContextBillingEnabledKey: true, AccountProxyPoolConfigExtraKey: map[string]any{"count": 2, "concurrency": 3}}}
	parent.Extra[AccountExtraOpenAIImageSizeTiers] = []string{ImageBillingSize1K}
	require.NoError(t, repo.Create(ctx, parent))
	spark, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{})
	require.NoError(t, err)
	excel, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{ShadowType: "excel", Concurrency: 999, Priority: 1})
	require.NoError(t, err)
	require.Equal(t, "parent (Excel)", excel.Name)
	require.Equal(t, UpstreamProtocolExcel, excel.UpstreamProtocol)
	require.Equal(t, QuotaDimensionGlobal, excel.QuotaDimension)
	require.True(t, spark.IsSparkShadow())
	require.Equal(t, UpstreamProtocolDefault, spark.UpstreamProtocol)
	stored := repo.accounts[excel.ID]
	require.Equal(t, 999, stored.Concurrency)
	require.Equal(t, 1, stored.Priority)
	require.Nil(t, stored.RateMultiplier)
	require.Nil(t, stored.LoadFactor)
	require.Nil(t, stored.ProxyID)
	require.Nil(t, stored.Proxy)
	require.Empty(t, stored.Extra)
	runtime, err := ComposeExcelShadowRuntimeAccount(stored, parent)
	require.NoError(t, err)
	require.NotContains(t, runtime.Extra, AccountExtraOpenAIImageSizeTiers)
	require.Nil(t, runtime.OpenAIImageSizeTiers())
	require.Equal(t, 1, spark.Concurrency)
	require.Equal(t, 50, spark.Priority)
	require.Equal(t, parent.ProxyID, spark.ProxyID)
	require.True(t, spark.IsOpenAILongContextBillingEnabled())
	require.Equal(t, parent.Extra[AccountProxyPoolConfigExtraKey], spark.Extra[AccountProxyPoolConfigExtraKey])
	require.Empty(t, excel.Credentials["model_mapping"])
	require.Empty(t, stored.Credentials["model_mapping"])
	require.Len(t, excel.Credentials, 1)
	for _, kind := range []string{"spark", "excel"} {
		_, err = svc.CreateShadow(ctx, parent.ID, ShadowOptions{ShadowType: kind})
		require.Error(t, err)
		code := "SPARK_SHADOW_ALREADY_EXISTS"
		if kind == "excel" {
			code = "EXCEL_SHADOW_ALREADY_EXISTS"
		}
		require.Equal(t, code, infraerrors.Reason(err))
	}
	all, err := repo.ListShadowsByParent(ctx, parent.ID)
	require.NoError(t, err)
	require.Len(t, all, 2)
	require.NoError(t, svc.DeleteAccount(ctx, parent.ID))
	require.Empty(t, repo.accounts)
}

func TestCreateExcelShadowDefaultConcurrency(t *testing.T) {
	ctx := context.Background()
	repo := newExcelLifecycleRepo()
	parent := &Account{Name: "parent", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 6, Credentials: map[string]any{"access_token": "valid"}}
	require.NoError(t, repo.Create(ctx, parent))
	svc := &adminServiceImpl{accountRepo: repo}
	shadow, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{ShadowType: "excel"})
	require.NoError(t, err)
	require.Equal(t, 10, shadow.Concurrency)
	require.Equal(t, 10, repo.accounts[shadow.ID].Concurrency)
	require.Equal(t, 6, repo.accounts[parent.ID].Concurrency)
}

func TestCreateWebExcelShadow(t *testing.T) {
	ctx := context.Background()
	repo := newExcelLifecycleRepo()
	parent := &Account{Name: "web", Platform: PlatformOpenAI, Type: AccountTypeWeb, Credentials: map[string]any{"access_token": "valid"}}
	require.NoError(t, repo.Create(ctx, parent))
	svc := &adminServiceImpl{accountRepo: repo}
	shadow, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{ShadowType: "excel"})
	require.NoError(t, err)
	require.Equal(t, AccountTypeOAuth, shadow.Type)
	require.Equal(t, AccountTypeWeb, repo.accounts[parent.ID].Type)
	require.Empty(t, shadow.GetCredential("access_token"))
	resolved, err := resolveCredentialAccount(ctx, repo, shadow)
	require.NoError(t, err)
	require.Equal(t, "valid", resolved.GetCredential("access_token"))
	_, err = svc.CreateShadow(ctx, parent.ID, ShadowOptions{ShadowType: "spark"})
	require.Equal(t, "SPARK_SHADOW_INVALID_PARENT", infraerrors.Reason(err))
}

func TestCreateExcelShadowIndependentIdentity(t *testing.T) {
	ctx := context.Background()
	repo := newExcelLifecycleRepo()
	parent := &Account{Name: "parent", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusDisabled, Schedulable: false, GroupIDs: []int64{7}}
	require.NoError(t, repo.Create(ctx, parent))
	svc := &adminServiceImpl{accountRepo: repo}
	excel, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{ShadowType: "excel", Name: "independent", GroupIDs: []int64{9}})
	require.NoError(t, err)
	require.NotEqual(t, parent.ID, excel.ID)
	require.Equal(t, parent.ID, *excel.ParentAccountID)
	require.Equal(t, "independent", excel.Name)
	require.Equal(t, []int64{9}, repo.accounts[excel.ID].GroupIDs)
	require.Equal(t, StatusActive, excel.Status)
	require.True(t, excel.Schedulable)
	require.Equal(t, []int64{7}, repo.accounts[parent.ID].GroupIDs)
}

func TestCreateExcelShadowParentValidation(t *testing.T) {
	ctx := context.Background()
	for _, tt := range []struct {
		name, platform, kind, code string
		shadow                     bool
	}{
		{"wrong platform", PlatformAnthropic, AccountTypeOAuth, "EXCEL_SHADOW_INVALID_PARENT", false},
		{"wrong type", PlatformOpenAI, AccountTypeAPIKey, "EXCEL_SHADOW_INVALID_PARENT", false},
		{"nested shadow", PlatformOpenAI, AccountTypeOAuth, "EXCEL_SHADOW_PARENT_IS_SHADOW", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := newExcelLifecycleRepo()
			parent := &Account{Platform: tt.platform, Type: tt.kind}
			if tt.shadow {
				id := int64(100)
				parent.ParentAccountID = &id
			}
			require.NoError(t, repo.Create(ctx, parent))
			svc := &adminServiceImpl{accountRepo: repo, cfg: &config.Config{}}
			_, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{ShadowType: "excel"})
			require.Error(t, err)
			require.Equal(t, tt.code, infraerrors.Reason(err))
		})
	}
	repo := newExcelLifecycleRepo()
	svc := &adminServiceImpl{accountRepo: repo, cfg: &config.Config{}}
	_, err := svc.CreateShadow(ctx, 0, ShadowOptions{ShadowType: "invalid"})
	require.Equal(t, "SHADOW_TYPE_INVALID", infraerrors.Reason(err))
}

func TestExcelAndSparkShadowCredentialErrorMessages(t *testing.T) {
	ctx := context.Background()
	parentID := int64(1)
	for _, tt := range []struct {
		name, quota, protocol, prefix string
	}{
		{"spark", QuotaDimensionSpark, UpstreamProtocolDefault, "spark shadow"},
		{"legacy spark", "", "", "spark shadow"},
		{"legacy spark explicit default", "", UpstreamProtocolDefault, "spark shadow"},
		{"excel", QuotaDimensionGlobal, UpstreamProtocolExcel, "excel shadow"},
		{"excel default quota", "", UpstreamProtocolExcel, "excel shadow"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			shadow := &Account{ParentAccountID: &parentID, QuotaDimension: tt.quota, UpstreamProtocol: tt.protocol}
			_, err := resolveCredentialAccount(ctx, nil, shadow)
			require.EqualError(t, err, "resolve "+tt.prefix+" parent 1: account repository unavailable")
			repo := newExcelLifecycleRepo()
			_, err = resolveCredentialAccount(ctx, repo, shadow)
			require.ErrorIs(t, err, ErrAccountNotFound)
			require.Contains(t, err.Error(), "resolve "+tt.prefix+" parent 1: ")
			repo.accounts[parentID] = &Account{ID: parentID, Platform: PlatformAnthropic, Type: AccountTypeOAuth}
			_, err = resolveCredentialAccount(ctx, repo, shadow)
			require.EqualError(t, err, tt.prefix+" parent 1 is not OpenAI OAuth")
			repo.accounts[parentID] = &Account{ID: parentID, ParentAccountID: &parentID}
			_, err = resolveCredentialAccount(ctx, repo, shadow)
			require.EqualError(t, err, tt.prefix+" parent 1 is itself a shadow")
		})
	}
}

func TestExcelAndSparkShadowCRSErrorMessages(t *testing.T) {
	ctx := context.Background()
	parentID := int64(1)
	parent := &Account{ID: parentID, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	for _, tt := range []struct {
		name, kind   string
		spark, excel bool
	}{
		{"spark", "spark-shadow", true, false},
		{"excel", "excel-shadow", false, true},
		{"coexisting", "spark-shadow", true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := newExcelLifecycleRepo()
			if tt.spark {
				repo.accounts[2] = &Account{ID: 2, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionSpark}
			}
			if tt.excel {
				repo.accounts[3] = &Account{ID: 3, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionGlobal, UpstreamProtocol: UpstreamProtocolExcel}
			}
			err := guardCRSShadowParentInvariant(ctx, repo, parent, PlatformAnthropic, AccountTypeOAuth)
			require.EqualError(t, err, "cannot change a "+tt.kind+" parent account to anthropic/oauth; it must stay OpenAI OAuth (delete the shadow first)")
		})
	}
}

type shadowChildrenRepo struct {
	AccountRepository
	list func(context.Context, int64) ([]*Account, error)
}

func (r shadowChildrenRepo) ListShadowsByParent(ctx context.Context, parentID int64) ([]*Account, error) {
	return r.list(ctx, parentID)
}

func TestListShadowsByParentAndKind(t *testing.T) {
	parentID, otherID := int64(10), int64(20)
	queryErr := errors.New("list children failed")
	children := []*Account{
		nil,
		{ID: 1},
		{ID: 2, ParentAccountID: &otherID, QuotaDimension: QuotaDimensionSpark},
		{ID: 3, ParentAccountID: &otherID, UpstreamProtocol: UpstreamProtocolExcel},
		{ID: 4, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionSpark, UpstreamProtocol: UpstreamProtocolDefault},
		{ID: 5, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionSpark},
		{ID: 6, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionGlobal, UpstreamProtocol: UpstreamProtocolExcel},
		{ID: 7, ParentAccountID: &parentID, UpstreamProtocol: UpstreamProtocolExcel},
		{ID: 8, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionSpark, UpstreamProtocol: UpstreamProtocolExcel},
		{ID: 9, ParentAccountID: &parentID},
		{ID: 10, ParentAccountID: &parentID, QuotaDimension: " spark", UpstreamProtocol: UpstreamProtocolDefault},
		{ID: 11, ParentAccountID: &parentID, QuotaDimension: QuotaDimensionGlobal, UpstreamProtocol: "excel "},
	}
	for _, tt := range []struct {
		name, quota, protocol string
		want                  []int64
		err                   error
	}{
		{"spark", QuotaDimensionSpark, UpstreamProtocolDefault, []int64{4, 5}, nil},
		{"excel", QuotaDimensionGlobal, UpstreamProtocolExcel, []int64{6, 7}, nil},
		{"strict pair", QuotaDimensionSpark, UpstreamProtocolExcel, []int64{8}, nil},
		{"defaults", QuotaDimensionGlobal, UpstreamProtocolDefault, []int64{9}, nil},
		{"unknown protocol", QuotaDimensionGlobal, "future", nil, nil},
		{"query error", QuotaDimensionGlobal, UpstreamProtocolExcel, nil, queryErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			svc := &adminServiceImpl{accountRepo: shadowChildrenRepo{list: func(gotCtx context.Context, gotID int64) ([]*Account, error) {
				require.Equal(t, ctx, gotCtx)
				require.Equal(t, parentID, gotID)
				return children, tt.err
			}}}
			got, err := svc.listShadowsByParentAndKind(ctx, parentID, tt.quota, tt.protocol)
			require.ErrorIs(t, err, tt.err)
			var ids []int64
			for _, child := range got {
				ids = append(ids, child.ID)
			}
			require.Equal(t, tt.want, ids)
		})
	}
}

// excelLifecycleRepo records resource writes without a shared database.
type excelLifecycleRepo struct {
	AccountRepository
	accounts   map[int64]*Account
	nextID     int64
	updatedIDs []int64
}

func newExcelLifecycleRepo() *excelLifecycleRepo {
	return &excelLifecycleRepo{accounts: map[int64]*Account{}}
}
func cloneExcelLifecycleAccount(a *Account) *Account {
	copy := *a
	copy.Credentials = maps.Clone(a.Credentials)
	copy.Extra = maps.Clone(a.Extra)
	return &copy
}
func (r *excelLifecycleRepo) Create(_ context.Context, a *Account) error {
	r.nextID++
	a.ID = r.nextID
	r.accounts[a.ID] = cloneExcelLifecycleAccount(a)
	return nil
}
func (r *excelLifecycleRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if a := r.accounts[id]; a != nil {
		return cloneExcelLifecycleAccount(a), nil
	}
	return nil, ErrAccountNotFound
}
func (r *excelLifecycleRepo) GetByIDs(ctx context.Context, ids []int64) ([]*Account, error) {
	var out []*Account
	for _, id := range ids {
		a, err := r.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}
func (r *excelLifecycleRepo) Update(_ context.Context, a *Account) error {
	r.updatedIDs = append(r.updatedIDs, a.ID)
	r.accounts[a.ID] = cloneExcelLifecycleAccount(a)
	return nil
}
func (r *excelLifecycleRepo) Delete(_ context.Context, id int64) error {
	delete(r.accounts, id)
	return nil
}
func (r *excelLifecycleRepo) BindGroups(_ context.Context, id int64, ids []int64) error {
	r.accounts[id].GroupIDs = append([]int64(nil), ids...)
	return nil
}
func (r *excelLifecycleRepo) ListShadowsByParent(_ context.Context, id int64) ([]*Account, error) {
	var out []*Account
	for _, a := range r.accounts {
		if a.ParentAccountID != nil && *a.ParentAccountID == id {
			out = append(out, cloneExcelLifecycleAccount(a))
		}
	}
	return out, nil
}
func (r *excelLifecycleRepo) BulkUpdate(_ context.Context, ids []int64, updates AccountBulkUpdate) (int64, error) {
	for _, id := range ids {
		if a := r.accounts[id]; a != nil {
			if len(updates.Credentials) > 0 {
				if a.Credentials == nil || updates.ReplaceCredentials {
					a.Credentials = map[string]any{}
				}
				maps.Copy(a.Credentials, updates.Credentials)
			}
			if updates.Concurrency != nil {
				a.Concurrency = *updates.Concurrency
			}
			if updates.Priority != nil {
				a.Priority = *updates.Priority
			}
			if updates.RateMultiplier != nil {
				a.RateMultiplier = updates.RateMultiplier
			}
			if updates.LoadFactor != nil {
				a.LoadFactor = updates.LoadFactor
				if *updates.LoadFactor <= 0 {
					a.LoadFactor = nil
				}
			}
			if updates.ProxyID != nil {
				a.ProxyID = updates.ProxyID
				if *a.ProxyID == 0 {
					a.ProxyID = nil
				}
			}
			for key, value := range updates.Extra {
				if a.Extra == nil {
					a.Extra = map[string]any{}
				}
				a.Extra[key] = value
			}
		}
	}
	return int64(len(ids)), nil
}

func TestExcelShadowResourceEditing(t *testing.T) {
	ctx := context.Background()
	pid := int64(10)
	parent := &Account{ID: pid, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 5, Priority: 20}
	excel := &Account{ID: 11, ParentAccountID: &pid, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, UpstreamProtocol: UpstreamProtocolExcel, Concurrency: 5, Priority: 20}
	spark := &Account{ID: 12, ParentAccountID: &pid, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, QuotaDimension: QuotaDimensionSpark, Concurrency: 3, Priority: 15}
	repo := &excelLifecycleRepo{accounts: map[int64]*Account{10: parent, 11: excel, 12: spark}}
	svc := &adminServiceImpl{accountRepo: repo, cfg: &config.Config{}}
	concurrency, priority := 8, 30
	rate, load := 2.5, 10
	for _, input := range []*UpdateAccountInput{{RateMultiplier: &rate}, {LoadFactor: &load}} {
		_, err := svc.UpdateAccount(ctx, 11, input)
		require.NoError(t, err)
	}
	for _, input := range []*BulkUpdateAccountsInput{{AccountIDs: []int64{11}, RateMultiplier: &rate}, {AccountIDs: []int64{11}, LoadFactor: &load}} {
		_, err := svc.BulkUpdateAccounts(ctx, input)
		require.NoError(t, err)
	}
	_, err := svc.UpdateAccount(ctx, 11, &UpdateAccountInput{Concurrency: &concurrency})
	require.NoError(t, err)
	_, err = svc.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{AccountIDs: []int64{11}, Concurrency: &concurrency, Priority: &priority, RateMultiplier: &rate, LoadFactor: &load})
	require.NoError(t, err)
	require.Equal(t, priority, repo.accounts[11].Priority)
	require.Equal(t, concurrency, repo.accounts[11].Concurrency)
	require.Equal(t, rate, *repo.accounts[11].RateMultiplier)
	require.Equal(t, load, *repo.accounts[11].LoadFactor)
	require.Equal(t, 5, repo.accounts[10].Concurrency)
	require.Equal(t, 20, repo.accounts[10].Priority)
	repo.updatedIDs = nil
	_, err = svc.UpdateAccount(ctx, 10, &UpdateAccountInput{Concurrency: &concurrency, Priority: &priority, RateMultiplier: &rate, LoadFactor: &load})
	require.NoError(t, err)
	require.Equal(t, []int64{10}, repo.updatedIDs)
	require.Equal(t, 8, repo.accounts[11].Concurrency)
	require.Equal(t, 30, repo.accounts[11].Priority)
	require.Equal(t, 2.5, *repo.accounts[11].RateMultiplier)
	require.Equal(t, 10, *repo.accounts[11].LoadFactor)
	require.Empty(t, repo.accounts[11].GetCredential("access_token"))
	require.Equal(t, pid, *repo.accounts[11].ParentAccountID)
	require.Equal(t, 3, repo.accounts[12].Concurrency)
	require.Equal(t, 15, repo.accounts[12].Priority)
	concurrency, priority = 12, 40
	parentRate, parentLoad := 3.5, 14
	_, err = svc.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{AccountIDs: []int64{10}, Concurrency: &concurrency, Priority: &priority, RateMultiplier: &parentRate, LoadFactor: &parentLoad})
	require.NoError(t, err)
	require.Equal(t, []int64{10}, repo.updatedIDs)
	require.Equal(t, 8, repo.accounts[11].Concurrency)
	require.Equal(t, 30, repo.accounts[11].Priority)
	require.Equal(t, 2.5, *repo.accounts[11].RateMultiplier)
	require.Equal(t, 10, *repo.accounts[11].LoadFactor)
	require.Empty(t, repo.accounts[11].GetCredential("access_token"))
	require.Equal(t, pid, *repo.accounts[11].ParentAccountID)
	proxy := int64(91)
	_, err = svc.UpdateAccount(ctx, 10, &UpdateAccountInput{ProxyID: &proxy})
	require.NoError(t, err)
	require.Nil(t, repo.accounts[11].ProxyID)
	require.Equal(t, &proxy, repo.accounts[12].ProxyID)
	clearProxy := int64(0)
	_, err = svc.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{AccountIDs: []int64{10}, ProxyID: &clearProxy})
	require.NoError(t, err)
	require.Nil(t, repo.accounts[11].ProxyID)
	require.Nil(t, repo.accounts[12].ProxyID)
	pool := AccountProxyPoolConfig{Count: 2, Concurrency: 3}
	require.NoError(t, svc.propagateProxyPoolConfigToShadows(ctx, 10, pool, true))
	got, configured := repo.accounts[12].GetProxyPoolConfig()
	require.True(t, configured)
	require.Equal(t, pool, got)
	_, configured = repo.accounts[11].GetProxyPoolConfig()
	require.False(t, configured)
	require.NoError(t, svc.propagateProxyPoolConfigToShadows(ctx, 10, pool, false))
	for _, id := range []int64{11, 12} {
		_, configured := repo.accounts[id].GetProxyPoolConfig()
		require.False(t, configured)
	}
	require.NotContains(t, repo.updatedIDs, int64(11), "parent edits never persist Excel shared configuration")
	require.Equal(t, 8, repo.accounts[11].Concurrency)
	require.Equal(t, 30, repo.accounts[11].Priority)
	require.Equal(t, 2.5, *repo.accounts[11].RateMultiplier)
	require.Equal(t, 10, *repo.accounts[11].LoadFactor)
	require.Empty(t, repo.accounts[11].GetCredential("access_token"))
	require.Equal(t, pid, *repo.accounts[11].ParentAccountID)

	_, err = svc.UpdateAccount(ctx, 11, &UpdateAccountInput{Credentials: map[string]any{"access_token": "blocked"}})
	require.Error(t, err)
	_, err = svc.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{AccountIDs: []int64{11}, Credentials: map[string]any{"model_mapping": defaultExcelShadowModelMapping()}})
	require.NoError(t, err)
	require.Equal(t, defaultExcelShadowModelMapping(), repo.accounts[11].Credentials["model_mapping"])
	_, err = svc.UpdateAccount(ctx, 11, &UpdateAccountInput{Credentials: map[string]any{"model_mapping": defaultExcelShadowModelMapping()}})
	require.NoError(t, err)
	require.Equal(t, defaultExcelShadowModelMapping(), repo.accounts[11].Credentials["model_mapping"])
	local := map[string]any{"temp_unschedulable_enabled": false, "temp_unschedulable_rules": []any{}}
	repo.accounts[11].Credentials["compact_model_mapping"] = map[string]any{"keep": "compact"}
	_, err = svc.UpdateAccount(ctx, 11, &UpdateAccountInput{Priority: &priority, Credentials: local})
	require.NoError(t, err)
	require.Equal(t, priority, repo.accounts[11].Priority)
	require.Equal(t, false, repo.accounts[11].Credentials["temp_unschedulable_enabled"])
	require.Equal(t, map[string]any{"keep": "compact"}, repo.accounts[11].Credentials["compact_model_mapping"])
	_, err = svc.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{AccountIDs: []int64{11, 12}, Credentials: local})
	require.Error(t, err, "Spark must reject Excel-only rule keys")
	_, err = svc.UpdateAccount(ctx, 10, &UpdateAccountInput{Type: AccountTypeAPIKey})
	require.Error(t, err)
	require.Error(t, guardCRSShadowParentInvariant(ctx, repo, parent, PlatformAnthropic, AccountTypeOAuth))
}

func TestExcelShadowParentPoolEditsOnlyPersistSpark(t *testing.T) {
	for _, bulk := range []bool{false, true} {
		name := "single"
		if bulk {
			name = "bulk"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			pid, proxyID := int64(10), int64(7)
			parent := &Account{ID: pid, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ProxyID: &proxyID, Proxy: &Proxy{ID: proxyID, Protocol: ProxyProtocolPool}, Extra: map[string]any{}}
			excel := &Account{ID: 11, ParentAccountID: &pid, Platform: PlatformOpenAI, Type: AccountTypeOAuth, UpstreamProtocol: UpstreamProtocolExcel, Extra: map[string]any{"sentinel": true}}
			spark := &Account{ID: 12, ParentAccountID: &pid, Platform: PlatformOpenAI, Type: AccountTypeOAuth, QuotaDimension: QuotaDimensionSpark}
			repo := &excelLifecycleRepo{accounts: map[int64]*Account{10: parent, 11: excel, 12: spark}}
			svc := &adminServiceImpl{accountRepo: repo, cfg: &config.Config{}}
			for _, pool := range []AccountProxyPoolConfig{{Count: 2, Concurrency: 3}, {Count: 0}} {
				var err error
				if bulk {
					_, err = svc.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{AccountIDs: []int64{pid}, ProxyPoolConfig: &pool})
				} else {
					_, err = svc.UpdateAccount(ctx, pid, &UpdateAccountInput{ProxyPoolConfig: &pool})
				}
				require.NoError(t, err)
				require.Equal(t, excel, repo.accounts[excel.ID])
				require.NotContains(t, repo.updatedIDs, excel.ID)
				got, configured := repo.accounts[spark.ID].GetProxyPoolConfig()
				require.Equal(t, pool.Count > 0, configured)
				if configured {
					require.Equal(t, pool, got)
				}
			}
			require.Contains(t, repo.updatedIDs, spark.ID)
		})
	}
}

// Excel 协议无条件可用，包含 cfg 缺失的场景；母账号与类型校验仍然生效。
func TestCreateExcelShadowWithoutConfig(t *testing.T) {
	ctx := context.Background()
	repo := newExcelLifecycleRepo()
	parent := &Account{Name: "parent", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
	require.NoError(t, repo.Create(ctx, parent))
	svc := &adminServiceImpl{accountRepo: repo}
	excel, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{ShadowType: "excel"})
	require.NoError(t, err)
	require.True(t, excel.IsBasispointsExcelShadow())
	require.Equal(t, UpstreamProtocolExcel, excel.UpstreamProtocol)
	spark, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{})
	require.NoError(t, err)
	require.True(t, spark.IsSparkShadow())
	_, err = svc.CreateShadow(ctx, parent.ID, ShadowOptions{ShadowType: "excel"})
	require.Equal(t, "EXCEL_SHADOW_ALREADY_EXISTS", infraerrors.Reason(err))
	_, err = svc.CreateShadow(ctx, parent.ID, ShadowOptions{ShadowType: "invalid"})
	require.Equal(t, "SHADOW_TYPE_INVALID", infraerrors.Reason(err))
}

type excelAtomicCreateRaceRepo struct{ *excelLifecycleRepo }

func (r *excelAtomicCreateRaceRepo) CreateShadowWithAccountGroups(ctx context.Context, _ int64, shadow *Account, _ []AccountGroup) error {
	if err := r.excelLifecycleRepo.Create(ctx, shadow); err != nil {
		return err
	}
	return errors.New("unique constraint")
}

type excelCreateRaceRepo struct{ *excelLifecycleRepo }

func (r *excelCreateRaceRepo) Create(ctx context.Context, shadow *Account) error {
	if err := r.excelLifecycleRepo.Create(ctx, shadow); err != nil {
		return err
	}
	return errors.New("unique constraint")
}
func TestCreateShadowConcurrentConflict(t *testing.T) {
	for _, tt := range []struct {
		kind, reason string
	}{
		{"spark", "SPARK_SHADOW_ALREADY_EXISTS"},
		{"excel", "EXCEL_SHADOW_ALREADY_EXISTS"},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			ctx := context.Background()
			for _, atomic := range []bool{false, true} {
				memory := newExcelLifecycleRepo()
				parent := &Account{Name: "parent", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
				require.NoError(t, memory.Create(ctx, parent))
				var repo AccountRepository = &excelCreateRaceRepo{memory}
				if atomic {
					repo = &excelAtomicCreateRaceRepo{memory}
				}
				svc := &adminServiceImpl{accountRepo: repo, cfg: &config.Config{}}
				_, err := svc.CreateShadow(ctx, parent.ID, ShadowOptions{ShadowType: tt.kind})
				require.Equal(t, tt.reason, infraerrors.Reason(err), "atomic=%t", atomic)
			}
		})
	}
}

type excelDeleteFailureRepo struct {
	*excelLifecycleRepo
	deleted []int64
}

func (r *excelDeleteFailureRepo) Delete(ctx context.Context, id int64) error {
	if r.accounts[id].IsBasispointsExcelShadow() {
		return errors.New("child delete failed")
	}
	r.deleted = append(r.deleted, id)
	return r.excelLifecycleRepo.Delete(ctx, id)
}
func TestExcelShadowDeleteFailureKeepsParent(t *testing.T) {
	ctx := context.Background()
	memory := newExcelLifecycleRepo()
	parent := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	require.NoError(t, memory.Create(ctx, parent))
	require.NoError(t, memory.Create(ctx, &Account{ParentAccountID: &parent.ID, UpstreamProtocol: UpstreamProtocolExcel}))
	repo := &excelDeleteFailureRepo{excelLifecycleRepo: memory}
	svc := &adminServiceImpl{accountRepo: repo}
	require.ErrorContains(t, svc.DeleteAccount(ctx, parent.ID), "child delete failed")
	require.Contains(t, memory.accounts, parent.ID)
	require.NotContains(t, repo.deleted, parent.ID)
}
