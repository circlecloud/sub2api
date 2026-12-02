package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountHandlerShadowTypeQueryFilters(t *testing.T) {
	for _, endpoint := range []string{"", "?lite=1", "/data", "/upstream-billing-rates"} {
		for _, value := range []string{"omitted", "", "none", "all", "spark", "excel", "invalid", "SPARK", " spark ", " "} {
			t.Run(endpoint+"/"+value, func(t *testing.T) {
				adminSvc := newStubAdminService()
				router := setupAccountListFilterRouter(adminSvc)
				handler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
				router.GET("/api/v1/admin/accounts/data", handler.ExportData)
				router.GET("/api/v1/admin/accounts/upstream-billing-rates", handler.GetUpstreamBillingRates)
				query := url.Values{"platform": {"openai"}, "type": {"oauth"}, "group": {"2,1"}, "search": {"shadow"}}
				if value != "omitted" {
					query.Set("shadow_type", value)
				}
				separator := "?"
				if endpoint == "?lite=1" {
					separator = "&"
				}
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts"+endpoint+separator+query.Encode(), nil))
				if value == "invalid" || value == "SPARK" || value == " spark " || value == " " {
					require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
					require.Zero(t, adminSvc.lastListAccounts.calls)
					return
				}
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				want := value
				if value == "omitted" {
					want = ""
				}
				require.Equal(t, service.AccountListFilters{ShadowType: want, Platform: "openai", AccountType: "oauth", GroupIDs: "1,2", Search: "shadow"}, adminSvc.lastListAccounts.filters)
			})
		}
	}
}

func TestAccountHandlerShadowTypeBulkFilters(t *testing.T) {
	for _, endpoint := range []string{"bulk-update", "bulk-update/preview", "bulk-update/resolve", "batch-delete/preview", "batch-delete/confirm"} {
		for _, raw := range []string{`""`, `"none"`, `"all"`, `"spark"`, `"excel"`, `"invalid"`, `"SPARK"`, `" spark "`, `true`, `1`, `{}`, `[]`, `null`} {
			for _, nested := range []bool{true, false} {
				if !nested && endpoint != "bulk-update/preview" && endpoint != "bulk-update/resolve" {
					continue
				}
				t.Run(endpoint+"/"+raw+"/"+map[bool]string{true: "nested", false: "flat"}[nested], func(t *testing.T) {
					adminSvc := newStubAdminService()
					router := setupAccountBulkTargetsRouter(adminSvc)
					deleteSvc := &atomicBatchDeleteAdminService{stubAdminService: adminSvc, previewResult: &service.AccountBatchDeletePreview{}}
					if endpoint == "batch-delete/preview" || endpoint == "batch-delete/confirm" {
						router, _ = setupAccountAtomicBatchDeleteRouter(deleteSvc, 1)
					}
					body := `"shadow_type":` + raw + `,"platform":"openai","type":"oauth","group":"1"`
					if nested {
						body = `"filters":{` + body + `}`
					}
					body = `{` + body + `,"schedulable":false}`
					rec := httptest.NewRecorder()
					req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/"+endpoint, bytes.NewBufferString(body))
					req.Header.Set("Content-Type", "application/json")
					router.ServeHTTP(rec, req)
					var value string
					err := json.Unmarshal([]byte(raw), &value)
					valid := err == nil && raw != `null` && (value == "" || value == "none" || value == "all" || value == "spark" || value == "excel")
					if !valid {
						require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
						require.Nil(t, adminSvc.lastBulkPreview)
						require.Nil(t, adminSvc.lastBulkResolve)
						require.Nil(t, adminSvc.lastBulkUpdateInput)
						require.Nil(t, deleteSvc.previewTarget.Filters)
						require.Zero(t, deleteSvc.confirmCalls)
						return
					}
					if endpoint == "batch-delete/confirm" {
						// A valid selector still requires a signed preview before deleting.
						require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
						return
					}
					require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
					var filter *service.AccountBulkFilter
					switch endpoint {
					case "bulk-update":
						require.NotNil(t, adminSvc.lastBulkUpdateInput)
						filter = adminSvc.lastBulkUpdateInput.Filters
					case "bulk-update/preview":
						filter = adminSvc.lastBulkPreview
					case "bulk-update/resolve":
						filter = adminSvc.lastBulkResolve
					case "batch-delete/preview":
						filter = deleteSvc.previewTarget.Filters
					}
					require.Equal(t, &service.AccountBulkFilter{ShadowType: value, Platform: "openai", AccountType: "oauth", GroupIDs: "1"}, filter)
				})
			}
		}
	}
}

func TestAccountShadowTypeConversionRejectsInvalidValues(t *testing.T) {
	for _, value := range []string{"invalid", "SPARK", " spark ", " "} {
		_, err := toServiceBulkUpdateAccountFilters(&BulkUpdateAccountFilters{ShadowType: accountShadowTypeFilter(value)})
		require.Error(t, err)
	}
	filter, err := toServiceBulkUpdateAccountFilters(&BulkUpdateAccountFilters{})
	require.NoError(t, err)
	require.Equal(t, &service.AccountBulkFilter{}, filter)
}

func TestAccountShadowTypeDeleteFilterHash(t *testing.T) {
	hashes := make(map[string]bool)
	for _, value := range []string{"", "none", "all", "spark", "excel"} {
		target, err := (accountBatchDeleteFilterRequest{Filters: &BulkUpdateAccountFilters{ShadowType: accountShadowTypeFilter(value)}}).target()
		require.NoError(t, err)
		hash := accountBatchDeleteFiltersHash(target)
		require.False(t, hashes[hash])
		hashes[hash] = true
	}
}
