package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const siwcAdminModelsPath = "/api/v1/admin/accounts"

var siwcAdminFreeModels = []string{"free-second", "common-z", "free-first", "common-a"}
var siwcAdminPaidModels = []string{"paid-second", "common-a", "paid-first", "common-z"}

type siwcCatalogAdmin struct {
	*excelCatalogAdmin
	service.ScopedAdminAccounts
	parentReads [][]int64
}

func (s *siwcCatalogAdmin) GetAccountsByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	s.parentReads = append(s.parentReads, ids)
	var accounts []*service.Account
	for _, id := range ids {
		if account := s.accounts[id]; account != nil {
			accounts = append(accounts, account)
		}
	}
	return accounts, nil
}

type siwcAdminModelSettings struct {
	service.SettingRepository
	reads       int
	siwcReadErr error
}

func (s *siwcAdminModelSettings) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	s.reads++
	if s.siwcReadErr != nil && (slices.Contains(keys, service.SettingKeyOpenAISIWCFreeModelIDs) || slices.Contains(keys, service.SettingKeyOpenAISIWCPaidModelIDs)) {
		return nil, s.siwcReadErr
	}
	configured := map[string]string{
		service.SettingKeyOpenAIFreeModelIDs:     `["codex-free"]`,
		service.SettingKeyOpenAIPaidModelIDs:     `["codex-paid"]`,
		service.SettingKeyOpenAISIWCFreeModelIDs: `["free-second","common-z","free-first","common-a"]`,
		service.SettingKeyOpenAISIWCPaidModelIDs: `["paid-second","common-a","paid-first","common-z"]`,
	}
	values := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := configured[key]; ok {
			values[key] = value
		}
	}
	return values, nil
}

func newSIWCAdminCatalogFixture() (*siwcCatalogAdmin, *AccountHandler, *siwcAdminModelSettings, *syncUpstreamHTTPUpstream) {
	free := &service.Account{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeWeb, GroupIDs: []int64{1}, Credentials: map[string]any{
		"chatgpt_plan_type": " Free ", "access_token": "parent-secret", "model_mapping": map[string]any{"mother-alias": "mother-target"},
	}}
	paid := &service.Account{ID: 2, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{"plan_type": "plus"}}
	unknown := &service.Account{ID: 3, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{"plan_type": "new-tier"}}
	codex := &service.Account{ID: 4, Name: "Codex", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: map[string]any{"plan_type": "free"}}
	shadow := func(id, parentID int64, childPlan string) *service.Account {
		return &service.Account{
			ID: id, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, GroupIDs: []int64{2},
			ParentAccountID: &parentID, UpstreamProtocol: service.UpstreamProtocolSIWC, QuotaDimension: service.QuotaDimensionGlobal,
			Credentials: map[string]any{"oauth_flow": "siwc", "plan_type": childPlan},
		}
	}
	accounts := map[int64]*service.Account{
		1: free, 2: paid, 3: unknown, 4: codex,
		11: shadow(11, free.ID, "plus"), 12: shadow(12, paid.ID, "free"), 13: shadow(13, unknown.ID, "free"),
		14: shadow(14, free.ID, ""), 15: shadow(15, free.ID, ""), 16: shadow(16, 99, "free"),
	}
	accounts[13].Name = "未知套餐"
	accounts[14].Name = " SIWC 免费 "
	accounts[14].Credentials["access_token"] = "other-child-token"
	accounts[14].Extra = map[string]any{service.OpenAISiwcModelCatalogExtraKey: map[string]any{"models": []string{"stale-model"}}}
	accounts[15].Credentials["model_mapping"] = map[string]any{"z-alias": "not-yet-observed", "a-whitelist": "a-whitelist"}
	projection := &batchAvailableModelsAdminService{stubAdminService: newStubAdminService(), projectionAccounts: []*service.Account{codex, accounts[11], accounts[12], accounts[13], accounts[14], accounts[15], accounts[16]}}
	admin := &siwcCatalogAdmin{excelCatalogAdmin: &excelCatalogAdmin{batchAvailableModelsAdminService: projection, accounts: accounts, reads: map[int64]int{}}}
	upstream := &syncUpstreamHTTPUpstream{}
	settings := &siwcAdminModelSettings{}
	h := &AccountHandler{adminService: admin, settingService: service.NewSettingService(settings, nil), accountTestService: service.NewAccountTestService(nil, nil, nil, nil, nil, upstream)}
	return admin, h, settings, upstream
}

func requestSIWCAdminModels(t *testing.T, router *gin.Engine, method, path, body string, output any) {
	t.Helper()
	req := httptest.NewRequest(method, siwcAdminModelsPath+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), output))
}

func siwcAdminModelIDs(items []availableModelItem) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}

func TestSIWCAdminAccountModelCatalog(t *testing.T) {
	admin, h, settings, upstream := newSIWCAdminCatalogFixture()
	router := gin.New()
	router.GET(siwcAdminModelsPath+"/:id/models", h.GetAvailableModels)
	router.POST(siwcAdminModelsPath+"/:id/models/sync-upstream", h.SyncUpstreamModels)
	router.POST(siwcAdminModelsPath+"/models/batch", h.GetBatchAvailableModels)

	for _, tc := range []struct {
		path string
		want []string
	}{
		{"/4/models", []string{"codex-free"}},
		{"/11/models", siwcAdminFreeModels},
		{"/12/models", siwcAdminPaidModels},
		{"/13/models", siwcAdminPaidModels},
		{"/15/models", []string{"a-whitelist", "z-alias"}},
		{"/15/models?refresh=true", siwcAdminFreeModels},
		{"/16/models", siwcAdminPaidModels},
		{"/16/models?refresh=true", siwcAdminPaidModels},
	} {
		var result struct{ Data []availableModelItem }
		requestSIWCAdminModels(t, router, http.MethodGet, tc.path, "", &result)
		require.Equal(t, tc.want, siwcAdminModelIDs(result.Data), tc.path)
	}
	for _, tc := range []struct {
		path string
		want []string
	}{
		{"/12/models/sync-upstream", siwcAdminPaidModels},
		{"/13/models/sync-upstream", siwcAdminPaidModels},
		{"/15/models/sync-upstream", siwcAdminFreeModels},
		{"/16/models/sync-upstream", siwcAdminPaidModels},
	} {
		var result struct{ Data service.UpstreamModelCatalog }
		requestSIWCAdminModels(t, router, http.MethodPost, tc.path, "", &result)
		require.Equal(t, tc.want, result.Data.Models, tc.path)
		require.Len(t, result.Data.Metadata, len(tc.want))
		for _, id := range tc.want {
			require.Equal(t, service.UpstreamModelMetadata{ID: id, DisplayName: id}, result.Data.Metadata[id])
		}
	}

	var batch struct{ Data batchAvailableModelsResponse }
	requestSIWCAdminModels(t, router, http.MethodPost, "/models/batch", `{"account_ids":[11,14]}`, &batch)
	require.Equal(t, 1, batch.Data.SignatureCount)
	require.Equal(t, siwcAdminFreeModels, siwcAdminModelIDs(batch.Data.Models))
	requestSIWCAdminModels(t, router, http.MethodPost, "/models/batch", `{"account_ids":[15]}`, &batch)
	require.Equal(t, []string{"a-whitelist", "z-alias"}, siwcAdminModelIDs(batch.Data.Models))

	admin.parentReads = nil
	admin.projectionCalls = 0
	settings.reads = 0
	requestSIWCAdminModels(t, router, http.MethodPost, "/models/batch", `{"account_ids":[14,13,12,11]}`, &batch)
	require.Equal(t, 4, batch.Data.Count)
	require.Equal(t, 2, batch.Data.SignatureCount)
	require.Equal(t, []string{"common-z", "common-a"}, siwcAdminModelIDs(batch.Data.Models))
	require.Equal(t, []availableModelRepresentativeItem{
		{ID: 14, Name: "SIWC 免费", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth},
		{ID: 13, Name: "未知套餐", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth},
	}, batch.Data.RepresentativeAccounts)
	require.Equal(t, [][]int64{{1, 2, 3}}, admin.parentReads)
	require.Equal(t, 1, admin.projectionCalls)
	require.Equal(t, 1, settings.reads)
	require.Zero(t, admin.reads[1]+admin.reads[2]+admin.reads[3])

	settings.reads = 0
	requestSIWCAdminModels(t, router, http.MethodPost, "/models/batch", `{"account_ids":[4,11]}`, &batch)
	require.Equal(t, 2, batch.Data.SignatureCount)
	require.Empty(t, batch.Data.Models)
	require.Equal(t, 2, settings.reads)
	require.Zero(t, upstream.calls)
	require.Nil(t, admin.accounts[15].Extra)
	require.True(t, admin.accounts[15].IsSIWCShadow())
	require.Equal(t, map[string]any{"z-alias": "not-yet-observed", "a-whitelist": "a-whitelist"}, admin.accounts[15].Credentials["model_mapping"])
}

func TestSIWCAdminAccountModelCatalogSettingsReadFailure(t *testing.T) {
	_, h, settings, upstream := newSIWCAdminCatalogFixture()
	settings.siwcReadErr = errors.New("SIWC settings unavailable")
	router := gin.New()
	router.GET(siwcAdminModelsPath+"/:id/models", h.GetAvailableModels)
	router.POST(siwcAdminModelsPath+"/:id/models/sync-upstream", h.SyncUpstreamModels)
	router.POST(siwcAdminModelsPath+"/models/batch", h.GetBatchAvailableModels)

	for _, tc := range []struct {
		path string
		want []string
	}{
		{"/4/models", []string{"codex-free"}},
		{"/11/models", []string{}},
		{"/15/models", []string{"a-whitelist", "z-alias"}},
		{"/15/models?refresh=true", []string{}},
	} {
		var result struct{ Data []availableModelItem }
		requestSIWCAdminModels(t, router, http.MethodGet, tc.path, "", &result)
		require.NotNil(t, result.Data, tc.path)
		require.Equal(t, tc.want, siwcAdminModelIDs(result.Data), tc.path)
	}

	var syncResult struct{ Data service.UpstreamModelCatalog }
	requestSIWCAdminModels(t, router, http.MethodPost, "/15/models/sync-upstream", "", &syncResult)
	require.Equal(t, []string{}, syncResult.Data.Models)

	settings.reads = 0
	var batch struct{ Data batchAvailableModelsResponse }
	requestSIWCAdminModels(t, router, http.MethodPost, "/models/batch", `{"account_ids":[11,12,13]}`, &batch)
	require.Equal(t, 2, batch.Data.SignatureCount)
	require.Equal(t, []availableModelItem{}, batch.Data.Models)
	require.Equal(t, 1, settings.reads)
	require.Zero(t, upstream.calls)
}

func TestSIWCAdminAccountModelCatalogHonorsParentScope(t *testing.T) {
	admin, h, _, _ := newSIWCAdminCatalogFixture()
	admin.accounts[12].GroupIDs = []int64{3}
	rule := func(group int64, accountType string, permissions ...string) adminaccess.Rule {
		return adminaccess.Rule{GroupIDs: []int64{group}, AccountTypes: []string{accountType}, Permissions: permissions}
	}
	childRead := rule(2, service.AccountTypeOAuth, "accounts.read")
	childIdentity := rule(2, service.AccountTypeOAuth, "accounts.identity.read")
	parentRead := rule(1, service.AccountTypeWeb, "accounts.read")
	parentIdentity := rule(1, service.AccountTypeWeb, "accounts.identity.read")
	for _, tc := range []struct {
		name  string
		rules []adminaccess.Rule
		want  []string
	}{
		{"both identities", []adminaccess.Rule{childRead, childIdentity, parentRead, parentIdentity}, siwcAdminFreeModels},
		{"parent group out of scope", []adminaccess.Rule{childRead, childIdentity}, siwcAdminPaidModels},
		{"parent read out of scope", []adminaccess.Rule{childRead, childIdentity, parentIdentity}, siwcAdminPaidModels},
		{"parent identity out of scope", []adminaccess.Rule{childRead, childIdentity, parentRead}, siwcAdminPaidModels},
		{"child identity out of scope", []adminaccess.Rule{childRead, parentRead, parentIdentity}, siwcAdminPaidModels},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.Use(func(c *gin.Context) {
				principal := &adminaccess.Principal{Policy: adminaccess.Policy{Rules: tc.rules}}
				c.Request = c.Request.WithContext(adminaccess.WithPrincipal(c.Request.Context(), principal))
			}, h.ScopedAdminKeyAccounts)
			router.GET(siwcAdminModelsPath+"/:id/models", h.GetAvailableModels)
			for _, path := range []string{"/11/models", "/11/models?refresh=true"} {
				var result struct{ Data []availableModelItem }
				requestSIWCAdminModels(t, router, http.MethodGet, path, "", &result)
				require.Equal(t, tc.want, siwcAdminModelIDs(result.Data), path)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, siwcAdminModelsPath+"/12/models", nil))
			require.Equal(t, http.StatusNotFound, rec.Code)
		})
	}
}
