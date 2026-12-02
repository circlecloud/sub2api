package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

type excelCatalogFetcherStub struct {
	catalog *UpstreamModelCatalog
	err     error
	ids     []int64
}

func (s *excelCatalogFetcherStub) FetchExcelModelCatalog(_ context.Context, account *Account) (*UpstreamModelCatalog, error) {
	s.ids = append(s.ids, account.ID)
	return s.catalog, s.err
}

func excelModelListTestPair(id int64, parentPlan, shadowPlan string) (*Account, *Account) {
	parent := excelDiscoveryAccount(id+10000, AccountTypeOAuth, parentPlan)
	parent.Credentials["email"] = "parent@example.com"
	shadow := &Account{ID: id, Name: fmt.Sprintf("Excel shadow %d", id), ParentAccountID: &parent.ID, QuotaDimension: QuotaDimensionGlobal, UpstreamProtocol: UpstreamProtocolExcel, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Credentials: map[string]any{"plan_type": shadowPlan}}
	return parent, shadow
}

func TestExcelModelListStrictParentPlans(t *testing.T) {
	for _, plan := range []string{"free", "basic", " FREE ", "go", "plus", "prolite", "pro", "promax", "team", "self_serve_business_usage_based", "self_serve_business_prolite", "business", "enterprise", "ent26", "enterprise_cbp_usage_based", "enterprise_cbp_automation", "edu", "edu_plus", "edu_pro", "k12", "self_serve_business_pro", "ChatGPT-Pro", "chatgpt_pro_lite", " Pro Max ", "", "unknown", "abnormal", "future-plan"} {
		t.Run(plan, func(t *testing.T) {
			wantTier := "paid"
			switch plan {
			case "free", "basic", " FREE ":
				wantTier = "free"
			case "", "unknown", "abnormal", "future-plan":
				wantTier = ""
			}
			shadowPlan := "free"
			if wantTier != "paid" {
				shadowPlan = "plus"
			}
			parent, shadow := excelModelListTestPair(1, plan, shadowPlan)
			admin := &openAIModelListAdminStub{accounts: []Account{*parent, *shadow}}
			repo := newKiroTestSettingRepo()
			fetcher := &excelCatalogFetcherStub{catalog: &UpstreamModelCatalog{Models: []string{"live"}}}
			svc := NewOpenAIExcelModelListService(admin, newKiroTestSettingService(repo), fetcher)
			for _, tier := range []string{"free", "paid"} {
				items, err := svc.SearchCandidates(context.Background(), tier, "parent@example.com")
				require.NoError(t, err)
				if tier == wantTier {
					require.Len(t, items, 1)
					require.Equal(t, shadow.ID, items[0].ID)
					require.Equal(t, shadow.Name, items[0].Name)
					require.Equal(t, parent.GetOpenAIPlanType(), items[0].PlanType)
					require.Equal(t, "parent@example.com", items[0].Email)
				} else {
					require.Empty(t, items)
					_, err = svc.Sync(context.Background(), tier, shadow.ID)
					require.Error(t, err)
					require.Empty(t, fetcher.ids)
					require.Empty(t, repo.data)
				}
			}
		})
	}
}

func TestExcelModelListRequiresRealShadow(t *testing.T) {
	for _, kind := range []string{"parent", "web", "spark", "orphan", "nil"} {
		t.Run(kind, func(t *testing.T) {
			parent, shadow := excelModelListTestPair(1, "plus", "plus")
			switch kind {
			case "parent":
				shadow = parent
			case "web":
				shadow = excelDiscoveryAccount(1, AccountTypeWeb, "plus")
			case "spark":
				shadow.UpstreamProtocol = ""
				shadow.QuotaDimension = QuotaDimensionSpark
			case "orphan":
				shadow.ParentAccountID = nil
			case "nil":
				shadow = nil
			}
			admin := &openAIModelListAdminStub{accounts: []Account{*parent}}
			if shadow != nil {
				admin.accounts = append(admin.accounts, *shadow)
			}
			repo := newKiroTestSettingRepo()
			fetcher := &excelCatalogFetcherStub{catalog: &UpstreamModelCatalog{Models: []string{"live"}}}
			svc := NewOpenAIExcelModelListService(admin, newKiroTestSettingService(repo), fetcher)
			_, err := svc.candidate(context.Background(), shadow, "paid")
			require.Error(t, err)
			id := int64(999)
			if shadow != nil {
				id = shadow.ID
			}
			_, err = svc.Sync(context.Background(), "paid", id)
			require.Error(t, err)
			require.Empty(t, fetcher.ids)
			require.Empty(t, repo.data)
		})
	}
}

type excelModelListPagingAdmin struct {
	openAIModelListAdminStub
	t *testing.T
}

func (s *excelModelListPagingAdmin) ListAccounts(ctx context.Context, page, size int, filters AccountListFilters, sort, order string) ([]Account, int64, error) {
	require.Equal(s.t, 50, size)
	require.Equal(s.t, AccountListFilters{Platform: PlatformOpenAI, Status: StatusActive, ShadowType: "excel"}, filters)
	require.Equal(s.t, "id", sort)
	require.Equal(s.t, "asc", order)
	filtered := []Account{}
	for _, account := range s.accounts {
		if account.IsBasispointsExcelShadow() {
			filtered = append(filtered, account)
		}
	}
	stub := &openAIModelListAdminStub{accounts: filtered, paginate: true}
	s.listCalls++
	return stub.ListAccounts(ctx, page, size, filters, sort, order)
}

func TestExcelModelListPagingCountsEligibleCandidates(t *testing.T) {
	admin := &excelModelListPagingAdmin{t: t}
	for id := int64(1); id <= 108; id++ {
		plan := "unknown"
		if id > 100 {
			plan = "plus"
		}
		parent, shadow := excelModelListTestPair(id, plan, "free")
		admin.accounts = append(admin.accounts, *parent, *shadow)
	}
	svc := NewOpenAIExcelModelListService(admin, nil, nil)
	items, err := svc.SearchCandidates(context.Background(), "paid", "parent@example.com")
	require.NoError(t, err)
	require.Equal(t, []int64{101, 102, 103, 104, 105}, openAIModelListServiceCandidateIDs(items))
	require.Equal(t, 3, admin.listCalls)
}

func TestExcelModelListCandidatesAndSyncValidation(t *testing.T) {
	parent, shadow, _ := excelResourceAccounts()
	parent.Credentials = excelDiscoveryAccount(parent.ID, AccountTypeOAuth, "free").Credentials
	parent.Status = "inactive"
	shadow.Credentials = map[string]any{"plan_type": "plus"}
	web := excelDiscoveryAccount(1, AccountTypeWeb, "free")
	paid := excelDiscoveryAccount(2, AccountTypeOAuth, "plus")
	unknown := excelDiscoveryAccount(3, AccountTypeOAuth, "")
	wrong := excelDiscoveryAccount(4, AccountTypeOAuth, "free")
	delete(wrong.Credentials, "client_id")
	admin := &openAIModelListAdminStub{accounts: []Account{*web, *paid, *unknown, *wrong, *parent, *shadow}}
	fetcher := &excelCatalogFetcherStub{catalog: &UpstreamModelCatalog{Models: []string{"live"}}}
	settings := newKiroTestSettingService(newKiroTestSettingRepo())
	svc := NewOpenAIExcelModelListService(admin, settings, fetcher)
	free, err := svc.SearchCandidates(context.Background(), "free", "")
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{shadow.ID}, openAIModelListServiceCandidateIDs(free))
	candidates, err := svc.SearchCandidates(context.Background(), "paid", "")
	require.NoError(t, err)
	require.Empty(t, candidates)
	for _, c := range free {
		require.Equal(t, "free", c.PlanType)
	}
	for _, tc := range []struct {
		tier string
		id   int64
	}{{"invalid", 1}, {"free", 0}, {"free", 2}, {"free", 4}, {"free", 99999}} {
		_, err = svc.Sync(context.Background(), tc.tier, tc.id)
		require.Error(t, err)
	}
	require.Empty(t, fetcher.ids)
	models, err := svc.Sync(context.Background(), "free", shadow.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"live"}, models)
	require.Equal(t, []int64{shadow.ID}, fetcher.ids)
}

func TestExcelModelListNarrowSaveAndCache(t *testing.T) {
	for _, tier := range []string{"free", "paid"} {
		t.Run(tier, func(t *testing.T) {
			gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil))
			t.Cleanup(func() { gatewayForwardingCache.Store((*cachedGatewayForwardingSettings)(nil)) })
			repo := newKiroTestSettingRepo()
			repo.data[SettingKeyOpenAIExcelFreeModels] = `["old-free"]`
			repo.data[SettingKeyOpenAIExcelPaidModels] = `["old-paid"]`
			repo.data[SettingKeyOpenAIExcelContextCompactThreshold] = "12345"
			settings := newKiroTestSettingService(repo)
			require.Equal(t, []string{"old-free"}, settings.GetOpenAIExcelSettings(context.Background()).FreeModels)
			plan := "free"
			if tier == "paid" {
				plan = "plus"
			}
			parent, account := excelModelListTestPair(1, plan, "unknown")
			fetcher := &excelCatalogFetcherStub{catalog: &UpstreamModelCatalog{Models: []string{"future-model"}}}
			svc := NewOpenAIExcelModelListService(&openAIModelListAdminStub{accounts: []Account{*parent, *account}}, settings, fetcher)
			_, err := svc.Sync(context.Background(), tier, 1)
			require.NoError(t, err)
			snapshot := settings.GetOpenAIExcelSettings(context.Background())
			if tier == "free" {
				require.Equal(t, []string{"future-model"}, snapshot.FreeModels)
				require.Equal(t, []string{"old-paid"}, snapshot.PaidModels)
			} else {
				require.Equal(t, []string{"old-free"}, snapshot.FreeModels)
				require.Equal(t, []string{"future-model"}, snapshot.PaidModels)
			}
			require.Equal(t, "12345", repo.data[SettingKeyOpenAIExcelContextCompactThreshold])
			before := map[string]string{}
			for k, v := range repo.data {
				before[k] = v
			}
			for _, mode := range []string{"empty", "error", "nil"} {
				fetcher.catalog = &UpstreamModelCatalog{Models: []string{}}
				fetcher.err = nil
				if mode == "error" {
					fetcher.err = errors.New("failed")
				}
				if mode == "nil" {
					fetcher.catalog = nil
				}
				_, err = svc.Sync(context.Background(), tier, 1)
				require.Error(t, err)
				require.Equal(t, before, repo.data)
			}
		})
	}
}
