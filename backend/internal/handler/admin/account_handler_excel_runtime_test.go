package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type excelRuntimeConcurrencyCache struct {
	service.ConcurrencyCache
	counts  map[int64]int
	queries [][]int64
	loads   [][]service.AccountWithConcurrency
}

func (c *excelRuntimeConcurrencyCache) GetAccountConcurrencyBatch(_ context.Context, ids []int64) (map[int64]int, error) {
	c.queries = append(c.queries, append([]int64(nil), ids...))
	result := make(map[int64]int, len(ids))
	for _, id := range ids {
		result[id] = c.counts[id]
	}
	return result, nil
}

func (c *excelRuntimeConcurrencyCache) GetAccountsLoadBatch(_ context.Context, accounts []service.AccountWithConcurrency) (map[int64]*service.AccountLoadInfo, error) {
	c.loads = append(c.loads, append([]service.AccountWithConcurrency(nil), accounts...))
	result := make(map[int64]*service.AccountLoadInfo, len(accounts))
	for _, account := range accounts {
		count := c.counts[account.ID]
		result[account.ID] = &service.AccountLoadInfo{AccountID: account.ID, CurrentConcurrency: count, LoadRate: count * 100 / account.MaxConcurrency}
	}
	return result, nil
}

func excelRuntimeAccounts() []service.Account {
	parentID := int64(731)
	return []service.Account{
		{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 4},
		{ID: 732, ParentAccountID: &parentID, UpstreamProtocol: service.UpstreamProtocolExcel, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 4},
		{ID: 733, ParentAccountID: &parentID, QuotaDimension: service.QuotaDimensionSpark, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Concurrency: 4},
		{ID: 734, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Concurrency: 4},
	}
}

func TestAccountHandlerExcelFastBillingCredentials(t *testing.T) {
	accounts := excelRuntimeAccounts()
	parent, route := &accounts[0], &accounts[1]
	local := map[string]any{"enabled": false, "models": []string{"gpt-5.6-sol"}}
	parent.Credentials = map[string]any{"access_token": "private", "excel_fast_billing": map[string]any{"enabled": true}}
	route.Credentials = map[string]any{"excel_fast_billing": local}
	for _, parents := range []map[int64]*service.Account{{parent.ID: parent}, {}} {
		display := excelRuntimeDisplayAccount(route, parents)
		require.Equal(t, local, excelShadowResponseCredentials(display)["excel_fast_billing"])
		require.NotContains(t, excelShadowResponseCredentials(display), "access_token")
	}
}

func TestAccountHandlerExcelRuntime_ParentErrorDisplay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name              string
		parentStatus      string
		parentError       string
		parentSchedulable bool
		shadowStatus      string
		shadowError       string
		shadowSchedulable bool
		wantStatus        string
		wantError         string
	}{
		{"authentication", service.StatusError, "HTTP 401 authentication required: parent-secret", true, service.StatusActive, "", true, service.StatusActive, ""},
		{"ordinary error", service.StatusError, "upstream failure: private-diagnostic", true, service.StatusActive, "", true, service.StatusActive, ""},
		{"blank parent error", service.StatusError, "   ", true, service.StatusActive, "", true, service.StatusActive, ""},
		{"diagnostic metadata", service.StatusError, "plan pro user owner@example.com parent-refresh-secret", true, service.StatusActive, "", true, service.StatusActive, ""},
		{"empty parent error", service.StatusError, "", true, service.StatusActive, "", true, service.StatusActive, ""},
		{"local scheduling off", service.StatusError, "private-diagnostic", true, service.StatusActive, "", false, service.StatusActive, ""},
		{"local error", service.StatusError, "HTTP 401 invalid_grant", true, service.StatusError, "shadow-specific error", true, service.StatusError, "shadow-specific error"},
		{"local disabled", service.StatusError, "private-diagnostic", true, service.StatusDisabled, "shadow-specific note", true, service.StatusDisabled, "shadow-specific note"},
		{"parent disabled", service.StatusDisabled, "private-diagnostic", true, service.StatusActive, "", true, service.StatusActive, ""},
		{"parent scheduling off", service.StatusActive, "private-diagnostic", false, service.StatusActive, "", true, service.StatusActive, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accounts := excelRuntimeAccounts()
			parent, shadow := &accounts[0], &accounts[1]
			parent.Status, parent.ErrorMessage, parent.Schedulable = tc.parentStatus, tc.parentError, tc.parentSchedulable
			parent.Credentials = map[string]any{"access_token": "parent-secret", "refresh_token": "parent-refresh-secret", "plan_type": "pro", "email": "owner@example.com"}
			shadow.Status, shadow.ErrorMessage, shadow.Schedulable = tc.shadowStatus, tc.shadowError, tc.shadowSchedulable
			shadow.Credentials = map[string]any{"model_mapping": map[string]any{"local": "gpt-5.6-sol"}}
			shadowBefore, err := json.Marshal(shadow)
			require.NoError(t, err)
			adminSvc := &excelRuntimeParentAdmin{stubAdminService: newStubAdminService(), parent: parent}
			adminSvc.accounts = accounts[1:2] // Load the credential owner outside the current page.
			h := &AccountHandler{adminService: adminSvc}
			router := gin.New()
			router.GET("/accounts", h.List)
			router.GET("/accounts/:id", h.GetByID)

			for _, recovered := range []bool{false, true} {
				wantStatus, wantError := tc.wantStatus, tc.wantError
				if recovered {
					parent.Status, parent.ErrorMessage, parent.Schedulable = service.StatusActive, "", true
					wantStatus, wantError = shadow.Status, shadow.ErrorMessage
				}
				parentBefore, err := json.Marshal(parent)
				require.NoError(t, err)
				display := excelRuntimeDisplayAccount(shadow, map[int64]*service.Account{parent.ID: parent})
				require.NotSame(t, shadow, display)
				require.Equal(t, shadow.Status, display.Status)
				require.Equal(t, shadow.ErrorMessage, display.ErrorMessage)
				require.Equal(t, shadow.Schedulable, display.Schedulable)

				for _, path := range []string{"/accounts?lite=false", "/accounts?lite=true", "/accounts/732"} {
					t.Run("recovered="+strconv.FormatBool(recovered)+path, func(t *testing.T) {
						rec := httptest.NewRecorder()
						router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
						require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
						for _, secret := range []string{"parent-secret", "parent-refresh-secret"} {
							require.NotContains(t, rec.Body.String(), secret)
						}
						var payload struct {
							Data json.RawMessage `json:"data"`
						}
						require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
						var row struct {
							Status                 string `json:"status"`
							ErrorMessage           string `json:"error_message"`
							ErrorFromParent        *bool  `json:"error_from_parent"`
							Schedulable            bool   `json:"schedulable"`
							ParentCredentialStatus struct {
								NeedsReauth bool  `json:"needs_reauth"`
								Usable      *bool `json:"usable"`
							} `json:"parent_credential_status"`
						}
						data := payload.Data
						if path != "/accounts/732" {
							var page struct {
								Items []json.RawMessage `json:"items"`
							}
							require.NoError(t, json.Unmarshal(data, &page))
							require.Len(t, page.Items, 1)
							data = page.Items[0]
						}
						require.NoError(t, json.Unmarshal(data, &row))
						require.Equal(t, !recovered && (tc.name == "authentication" || tc.name == "local error"), row.ParentCredentialStatus.NeedsReauth)
						require.NotNil(t, row.ParentCredentialStatus.Usable)
						require.Equal(t, recovered || tc.parentStatus != service.StatusError, *row.ParentCredentialStatus.Usable)
						require.Equal(t, wantStatus, row.Status)
						require.Equal(t, wantError, row.ErrorMessage)
						require.Nil(t, row.ErrorFromParent)
						require.Equal(t, shadow.Schedulable, row.Schedulable)
					})
				}
				parentAfter, err := json.Marshal(parent)
				require.NoError(t, err)
				require.JSONEq(t, string(parentBefore), string(parentAfter))
				shadowAfter, err := json.Marshal(shadow)
				require.NoError(t, err)
				require.JSONEq(t, string(shadowBefore), string(shadowAfter))
			}
		})
	}
}

func TestAccountHandlerExcelRuntime_ShadowSchedulingState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	accounts := excelRuntimeAccounts()
	parent, shadow := &accounts[0], &accounts[1]
	now := time.Now().UTC().Truncate(time.Second)
	resetAt, tempUntil, overloadUntil := now.Add(time.Hour), now.Add(2*time.Hour), now.Add(3*time.Hour)
	parentReset := now.Add(24 * time.Hour)
	parent.Status, parent.Schedulable = service.StatusError, false
	parent.ErrorMessage = "upstream business failure"
	parent.RateLimitedAt, parent.RateLimitResetAt, parent.OverloadUntil = &now, &parentReset, &parentReset
	parent.TempUnschedulableUntil = &parentReset
	limit := map[string]any{"rate_limit_reset_at": parentReset.Format(time.RFC3339)}
	parent.Extra = map[string]any{
		"codex_7d_used_percent": 100.0, "codex_7d_reset_at": parentReset.Format(time.RFC3339),
		"model_rate_limits":                      map[string]any{"parent-model": limit},
		service.AccountExtraOpenAIImageSizeTiers: []any{service.ImageBillingSize1K},
	}
	shadow.RateLimitedAt, shadow.RateLimitResetAt = &now, &resetAt
	shadow.TempUnschedulableUntil, shadow.TempUnschedulableReason = &tempUntil, "shadow temporary pause"
	shadow.OverloadUntil, shadow.Schedulable = &overloadUntil, false
	shadow.ErrorMessage = "shadow-specific diagnostic"
	shadow.LastUsedAt, shadow.SessionWindowStart, shadow.SessionWindowEnd = &now, &now, &resetAt
	shadow.SessionWindowStatus = "shadow-window"
	shadow.Extra = map[string]any{"model_rate_limits": map[string]any{"own-model": limit}, service.AccountExtraOpenAIImageSizeTiers: []any{service.ImageBillingSize4K}}
	original, err := json.Marshal(accounts)
	require.NoError(t, err)
	adminSvc := &excelRuntimeParentAdmin{stubAdminService: newStubAdminService(), parent: parent}
	adminSvc.accounts = accounts[1:2]
	h := &AccountHandler{adminService: adminSvc}
	router := gin.New()
	router.GET("/accounts", h.List)
	router.GET("/accounts/:id", h.GetByID)
	for _, parentAvailable := range []bool{true, false} {
		if !parentAvailable {
			adminSvc.err = errors.New("database unavailable")
		}
		for _, path := range []string{"/accounts", "/accounts?lite=true", "/accounts/732"} {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var payload struct {
				Data json.RawMessage `json:"data"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
			var item dto.Account
			if path == "/accounts/732" {
				require.NoError(t, json.Unmarshal(payload.Data, &item))
			} else {
				var page struct {
					Items []dto.Account `json:"items"`
				}
				require.NoError(t, json.Unmarshal(payload.Data, &page))
				require.Len(t, page.Items, 1)
				item = page.Items[0]
			}
			require.Equal(t, shadow.Status, item.Status)
			require.Equal(t, shadow.ErrorMessage, item.ErrorMessage)
			require.Equal(t, shadow.LastUsedAt, item.LastUsedAt)
			require.Equal(t, shadow.SessionWindowStart, item.SessionWindowStart)
			require.Equal(t, shadow.SessionWindowEnd, item.SessionWindowEnd)
			require.Equal(t, shadow.SessionWindowStatus, item.SessionWindowStatus)
			require.Equal(t, shadow.Schedulable, item.Schedulable)
			require.Equal(t, shadow.RateLimitedAt, item.RateLimitedAt)
			require.Equal(t, shadow.RateLimitResetAt, item.RateLimitResetAt)
			require.Equal(t, shadow.TempUnschedulableUntil, item.TempUnschedulableUntil)
			require.Equal(t, shadow.TempUnschedulableReason, item.TempUnschedulableReason)
			require.Equal(t, shadow.OverloadUntil, item.OverloadUntil)
			require.Equal(t, shadow.Extra["model_rate_limits"], item.Extra["model_rate_limits"])
			require.Equal(t, shadow.Extra[service.AccountExtraOpenAIImageSizeTiers], item.Extra[service.AccountExtraOpenAIImageSizeTiers])
			require.False(t, item.ErrorFromParent)
		}
	}
	unchanged, err := json.Marshal(accounts)
	require.NoError(t, err)
	require.JSONEq(t, string(original), string(unchanged))
}

func TestAccountHandlerExcelRuntime_ListDetailCapacity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	accounts := excelRuntimeAccounts()
	adminSvc := &excelRuntimeParentAdmin{stubAdminService: newStubAdminService(), parent: &accounts[0]}
	adminSvc.accounts = accounts
	cache := &excelRuntimeConcurrencyCache{counts: map[int64]int{accounts[0].ID: 1, accounts[1].ID: 0, accounts[2].ID: 2}}
	h := &AccountHandler{adminService: adminSvc, concurrencyService: service.NewConcurrencyService(cache)}
	router := gin.New()
	router.GET("/accounts", h.List)
	router.GET("/accounts/:id", h.GetByID)
	router.GET("/accounts/:id/capacity", h.GetCapacity)

	for _, lite := range []bool{false, true} {
		for _, parentOnPage := range []bool{false, true} {
			t.Run("lite="+strconv.FormatBool(lite)+"/parent="+strconv.FormatBool(parentOnPage), func(t *testing.T) {
				adminSvc.accounts = accounts
				if !parentOnPage {
					adminSvc.accounts = accounts[1:]
				}
				cache.queries = nil
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/accounts?lite="+strconv.FormatBool(lite), nil))
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var payload struct {
					Data struct {
						Items []struct {
							ID                 int64 `json:"id"`
							Concurrency        int   `json:"concurrency"`
							CurrentConcurrency int   `json:"current_concurrency"`
						} `json:"items"`
					} `json:"data"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
				require.Len(t, payload.Data.Items, len(adminSvc.accounts))
				for i, item := range payload.Data.Items {
					account := &adminSvc.accounts[i]
					require.Equal(t, account.ID, item.ID)
					require.Equal(t, account.Concurrency, item.Concurrency)
					require.Equal(t, cache.counts[account.SchedulingAccountID()], item.CurrentConcurrency)
				}
				wanted := make([]int64, 0, len(adminSvc.accounts))
				for _, account := range adminSvc.accounts {
					wanted = append(wanted, account.ID)
				}
				require.Equal(t, [][]int64{wanted}, cache.queries)
			})
		}
	}

	adminSvc.accounts = accounts[1:] // The parent need not be returned by List.
	for _, account := range adminSvc.accounts {
		for _, capacity := range []bool{false, true} {
			path := "/accounts/" + strconv.FormatInt(account.ID, 10)
			if capacity {
				path += "/capacity"
			}
			cache.queries = nil
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var payload struct {
				Data struct {
					ID                 int64 `json:"id"`
					CurrentConcurrency int   `json:"current_concurrency"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
			if !capacity {
				require.Equal(t, account.ID, payload.Data.ID)
			}
			require.Equal(t, cache.counts[account.SchedulingAccountID()], payload.Data.CurrentConcurrency)
			require.Equal(t, [][]int64{{account.SchedulingAccountID()}}, cache.queries)
		}
	}
}

type excelRuntimeParentAdmin struct {
	*stubAdminService
	parent     *service.Account
	parents    []*service.Account
	queries    [][]int64
	getQueries []int64
	err        error
}

func (s *excelRuntimeParentAdmin) GetAccount(ctx context.Context, id int64) (*service.Account, error) {
	s.getQueries = append(s.getQueries, id)
	return s.stubAdminService.GetAccount(ctx, id)
}

func (s *excelRuntimeParentAdmin) GetAccountsByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	s.queries = append(s.queries, append([]int64(nil), ids...))
	if s.err != nil {
		return nil, s.err
	}
	if s.parents != nil {
		return s.parents, nil
	}
	if s.parent == nil {
		return nil, nil
	}
	return []*service.Account{s.parent}, nil
}

func TestAccountHandlerExcelRuntime_DetailKeepsProjectedParentSnapshot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, state := range []string{"missing parent", "with snapshots", "no snapshots", "null snapshots"} {
		t.Run(state, func(t *testing.T) {
			accounts := excelRuntimeAccounts()
			parent := &accounts[0]
			child := &accounts[1]
			parent.Extra = map[string]any{
				"codex_reset_credit_snapshot": map[string]any{"remaining": 3.0},
				"codex_credits_snapshot":      map[string]any{"balance": 8.0},
			}
			child.Extra = map[string]any{
				"codex_reset_credit_snapshot": map[string]any{"remaining": 99.0},
				"codex_credits_snapshot":      map[string]any{"balance": 99.0},
				"route_marker":                "excel",
			}
			adminSvc := &excelRuntimeParentAdmin{stubAdminService: newStubAdminService()}
			adminSvc.accounts = []service.Account{*child}
			if state != "missing parent" {
				adminSvc.parent = parent
			}
			if state == "no snapshots" {
				parent.Extra = nil
			} else if state == "null snapshots" {
				parent.Extra = map[string]any{"codex_reset_credit_snapshot": nil, "codex_credits_snapshot": nil}
			}
			h := &AccountHandler{adminService: adminSvc}
			router := gin.New()
			router.GET("/accounts/:id", h.GetByID)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/accounts/"+strconv.FormatInt(child.ID, 10), nil))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var payload struct {
				Data struct {
					ID    int64          `json:"id"`
					Extra map[string]any `json:"extra"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
			require.Equal(t, child.ID, payload.Data.ID)
			require.NotContains(t, payload.Data.Extra, "route_marker")
			for _, key := range []string{"codex_reset_credit_snapshot", "codex_credits_snapshot"} {
				if state == "with snapshots" || state == "null snapshots" {
					require.Contains(t, payload.Data.Extra, key)
					require.Equal(t, parent.Extra[key], payload.Data.Extra[key])
				} else {
					require.NotContains(t, payload.Data.Extra, key)
				}
			}
			require.Equal(t, map[string]any{"remaining": 99.0}, child.Extra["codex_reset_credit_snapshot"])
			require.Equal(t, map[string]any{"balance": 99.0}, child.Extra["codex_credits_snapshot"])
		})
	}
}

func TestAccountHandlerExcelRuntime_ParentChangesWithoutShadowWrites(t *testing.T) {
	gin.SetMode(gin.TestMode)
	accounts := excelRuntimeAccounts()
	parent, child := &accounts[0], &accounts[1]
	child.Concurrency = 99
	localRate, localLoad := 1.7, 25
	child.RateMultiplier, child.LoadFactor = &localRate, &localLoad
	child.Schedulable = false
	child.GroupIDs = []int64{17}
	child.Credentials = map[string]any{"model_mapping": map[string]any{"own": "gpt-5.6-sol"}, "header_override_enabled": true, "header_overrides": map[string]any{"X-Local": "own"}, "temp_unschedulable_enabled": false, "temp_unschedulable_rules": []any{}}
	child.Extra = map[string]any{"stale": true}
	parent.Credentials = map[string]any{"access_token": "parent-secret", "user_agent": "parent-agent", "model_mapping": map[string]any{"parent": "secret"}}
	adminSvc := &excelRuntimeParentAdmin{stubAdminService: newStubAdminService(), parent: parent}
	adminSvc.accounts = []service.Account{*child, *child}
	cache := &excelRuntimeConcurrencyCache{counts: map[int64]int{parent.ID: 2, child.ID: 3}}
	h := &AccountHandler{adminService: adminSvc, concurrencyService: service.NewConcurrencyService(cache)}
	router := gin.New()
	router.GET("/accounts", h.List)
	router.GET("/accounts/:id", h.GetByID)
	router.GET("/accounts/:id/capacity", h.GetCapacity)
	for _, count := range []int{8, 16} {
		parent.Concurrency = count
		parent.Priority = count + 1
		parent.LoadFactor = &count
		rate := float64(count) / 10
		parent.RateMultiplier = &rate
		parent.Extra = map[string]any{
			"shared":                      float64(count),
			"codex_reset_credit_snapshot": map[string]any{"available_count": float64(count % 16), "credits": []any{map[string]any{"expires_at": "2099-01-01T00:00:00Z"}}},
			"codex_credits_snapshot":      map[string]any{"credits": map[string]any{"balance": strconv.Itoa(count)}},
		}
		parent.Proxy = &service.Proxy{ID: int64(count), Protocol: "http", Host: "parent.proxy", Port: 8080}
		parent.ProxyID = &parent.Proxy.ID
		for _, path := range []string{"/accounts?lite=false", "/accounts?lite=true", "/accounts/732"} {
			adminSvc.queries = nil
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, [][]int64{{parent.ID}}, adminSvc.queries)
			require.NotContains(t, rec.Body.String(), "parent-secret")
			require.NotContains(t, rec.Body.String(), "parent-agent")
			var payload struct {
				Data json.RawMessage `json:"data"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
			var rows []map[string]any
			if path == "/accounts/732" {
				var row map[string]any
				require.NoError(t, json.Unmarshal(payload.Data, &row))
				rows = append(rows, row)
			} else {
				var page struct {
					Items []map[string]any `json:"items"`
				}
				require.NoError(t, json.Unmarshal(payload.Data, &page))
				rows = page.Items
			}
			for _, row := range rows {
				require.Equal(t, float64(child.Concurrency), row["concurrency"])
				require.Equal(t, float64(localLoad), row["load_factor"])
				require.Equal(t, float64(child.Priority), row["priority"])
				require.Equal(t, localRate, row["rate_multiplier"])
				require.Equal(t, false, row["schedulable"])
				require.Equal(t, []any{float64(17)}, row["group_ids"])
				require.Nil(t, row["proxy_id"], "local direct route does not inherit the parent proxy")
				require.Equal(t, parent.Extra, row["extra"])
				require.Equal(t, child.Credentials, row["credentials"])
			}
		}
		filter, groups := h.projectExcelSchedulerPools(context.Background(), []service.Account{*child}, map[int64][]service.Account{17: {*child}})
		require.Equal(t, child.Concurrency, groups[17][0].Concurrency)
		cache.loads = nil
		// Each iteration inspects the cache request; local capacity stays constant
		// while the parent changes, so use a fresh short-lived load cache.
		h.concurrencyService = service.NewConcurrencyService(cache)
		loads := h.fetchOpenAIAccountLoadMap(context.Background(), []*service.Account{&filter[0]})
		require.Len(t, cache.loads, 1)
		require.Len(t, cache.loads[0], 1)
		require.Equal(t, localLoad, cache.loads[0][0].MaxConcurrency)
		require.Equal(t, 300/localLoad, loads[child.ID].LoadRate)
		response, err := h.buildAccountResponseWithRuntime(context.Background(), child)
		require.NoError(t, err)
		require.Equal(t, child.Concurrency, response.Concurrency)
		require.Equal(t, child.Credentials, response.Credentials)
		sibling, err := h.buildAccountResponseWithRuntime(context.Background(), child)
		require.NoError(t, err)
		response.Extra["response_only"] = true
		response.Credentials["response_only"] = true
		require.NotContains(t, parent.Extra, "response_only")
		require.NotContains(t, child.Credentials, "response_only")
		require.Equal(t, parent.Extra, sibling.Extra)
		require.Equal(t, child.Credentials, sibling.Credentials)
		require.Equal(t, "gpt-5.6-sol", child.Credentials["model_mapping"].(map[string]any)["own"])
		require.Equal(t, "own", child.Credentials["header_overrides"].(map[string]any)["X-Local"])
		require.Equal(t, 99, child.Concurrency)
		require.Equal(t, map[string]any{"stale": true}, child.Extra)
		require.Nil(t, child.Proxy)
	}
	adminSvc.parent = nil
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/accounts/732/capacity", nil))
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	degraded, err := h.buildAccountResponseWithRuntime(context.Background(), child)
	require.NoError(t, err)
	require.Equal(t, child.Concurrency, degraded.Concurrency)
	require.Equal(t, *child.RateMultiplier, degraded.RateMultiplier)
	require.Equal(t, child.LoadFactor, degraded.LoadFactor)
	require.Nil(t, degraded.Proxy)
	require.Empty(t, degraded.Extra)
	require.Contains(t, degraded.ErrorMessage, "unavailable")
	require.False(t, degraded.Schedulable)
}

func TestAccountHandlerExcelRuntime_CapacityCombinesParentCapacityAndLocalPool(t *testing.T) {
	gin.SetMode(gin.TestMode)
	accounts := excelRuntimeAccounts()
	parent, child := &accounts[0], &accounts[1]
	child.Concurrency = 99
	poolID := int64(7)
	parent.ProxyID = &poolID
	parent.Proxy = &service.Proxy{ID: poolID, Protocol: service.ProxyProtocolPool}
	child.ProxyID = &poolID
	child.Proxy = &service.Proxy{ID: poolID, Protocol: service.ProxyProtocolPool}
	cache := &accountListAssignmentCache{counts: map[int64]int{11: 1, 12: 2}}
	repo := &accountListPoolMemberRepo{handlerProxyPoolMemberRepo: handlerProxyPoolMemberRepo{members: []service.ProxyPoolMember{
		{ID: 11, ProxyID: poolID, NormalizedURL: "http://192.0.2.11:8080", Scheme: "http", Enabled: true, Status: service.ProxyPoolMemberStatusActive},
		{ID: 12, ProxyID: poolID, NormalizedURL: "http://192.0.2.12:8080", Scheme: "http", Enabled: true, Status: service.ProxyPoolMemberStatusActive},
	}}}
	resolver := service.NewProxyResolverWithAssignmentCache(repo, nil, cache)
	adminSvc := &excelRuntimeParentAdmin{stubAdminService: newStubAdminService(), parent: parent}
	adminSvc.accounts = []service.Account{*child}
	h := &AccountHandler{adminService: adminSvc, proxyResolver: resolver}
	router := gin.New()
	router.GET("/accounts/:id/capacity", h.GetCapacity)
	for _, perProxy := range []int{3, 5} {
		parent.Concurrency = perProxy * 3
		parent.Extra = map[string]any{service.AccountProxyPoolConfigExtraKey: service.AccountProxyPoolConfig{Count: 1, Concurrency: 1}}
		child.Extra = map[string]any{service.AccountProxyPoolConfigExtraKey: service.AccountProxyPoolConfig{Count: 2, Concurrency: perProxy}}
		adminSvc.accounts = []service.Account{*child}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/accounts/732/capacity", nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var payload struct {
			Data service.AccountCapacitySnapshot `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
		require.NotNil(t, payload.Data.ProxyPoolAssignment)
		require.Equal(t, 2*perProxy, payload.Data.ProxyPoolAssignment.EffectiveConcurrency)
		require.Equal(t, 99, child.Concurrency)
		require.Equal(t, poolID, child.Proxy.ID)
		require.Equal(t, service.AccountProxyPoolConfig{Count: 2, Concurrency: perProxy}, child.Extra[service.AccountProxyPoolConfigExtraKey])
	}
}

func TestAccountHandlerExcelRuntime_ParentLoadFailurePreservesLocalIntelligenceDetection(t *testing.T) {
	for _, mode := range []string{"enabled", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			accounts := excelRuntimeAccounts()
			parent, child := &accounts[0], &accounts[1]
			config := map[string]any{
				"mode":                mode,
				"activation_revision": "shadow-revision",
				"rules": []any{
					map[string]any{"model": "local-model", "mode": "enabled"},
					map[string]any{"model": "other-model", "mode": "disabled"},
				},
			}
			child.Extra = map[string]any{service.IntelligenceDetectionConfigExtraKey: config, "stale": true}
			parent.Extra = map[string]any{service.IntelligenceDetectionConfigExtraKey: map[string]any{"mode": "inherit", "activation_revision": "parent-revision"}}
			adminSvc := &excelRuntimeParentAdmin{
				stubAdminService: newStubAdminService(),
				parent:           parent,
				err:              errors.New("database unavailable"),
			}
			h := &AccountHandler{adminService: adminSvc}

			item, err := h.buildAccountResponseWithRuntime(context.Background(), child)
			require.NoError(t, err)

			require.Equal(t, [][]int64{{parent.ID}}, adminSvc.queries)
			require.Contains(t, item.ErrorMessage, "unavailable")
			require.Equal(t, map[string]any{service.IntelligenceDetectionConfigExtraKey: config}, item.Extra)
			require.Equal(t, map[string]any{service.IntelligenceDetectionConfigExtraKey: config, "stale": true}, child.Extra)
		})
	}
}

func TestAccountHandlerExcelRuntime_InvalidParentFailsClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, reason := range []string{"missing", "wrong-id", "wrong-type", "wrong-platform", "shadow", "query-error"} {
		t.Run(reason, func(t *testing.T) {
			accounts := excelRuntimeAccounts()
			parent, child := &accounts[0], &accounts[1]
			limit := map[string]any{"rate_limit_reset_at": "2099-01-01T00:00:00Z"}
			childExtra := map[string]any{"stale": true, "model_rate_limits": map[string]any{
				"openai:image_generation": limit, "openai:excel_image_quota": limit, "own-model": limit,
			}}
			child.Extra = childExtra
			parent.Credentials = map[string]any{"email": "invalid@example.com"}
			parent.Extra = map[string]any{"codex_reset_credit_snapshot": map[string]any{"available_count": 10}}
			child.Proxy = &service.Proxy{ID: 91, Protocol: "http", Host: "stale.proxy"}
			child.ProxyID = &child.Proxy.ID
			child.Credentials = map[string]any{"model_mapping": map[string]any{"own": "gpt-5.6-sol"}, "access_token": "stale-token", "user_agent": "stale-agent"}
			adminSvc := &excelRuntimeParentAdmin{stubAdminService: newStubAdminService(), parent: parent}
			switch reason {
			case "missing":
				adminSvc.parent = nil
			case "wrong-id":
				parent.ID++
			case "wrong-type":
				parent.Type = service.AccountTypeAPIKey
			case "wrong-platform":
				parent.Platform = service.PlatformAnthropic
			case "shadow":
				parent.ParentAccountID = &child.ID
			case "query-error":
				adminSvc.err = errors.New("database unavailable")
			}
			h := &AccountHandler{adminService: adminSvc}
			item, err := h.buildAccountResponseWithRuntime(context.Background(), child)
			require.NoError(t, err)
			require.Equal(t, child.Concurrency, item.Concurrency)
			require.Equal(t, child.ProxyID, item.ProxyID)
			require.NotNil(t, item.Proxy)
			require.Equal(t, child.Proxy.Host, item.Proxy.Host)
			require.NotContains(t, item.Extra, "stale")
			require.Equal(t, map[string]any{"own-model": limit, "openai:image_generation": limit}, item.Extra["model_rate_limits"], "local ordinary model limits survive when the parent is unavailable")
			require.Equal(t, [][]int64{{*child.ParentAccountID}}, adminSvc.queries)
			adminSvc.accounts = []service.Account{*child}
			router := gin.New()
			router.GET("/accounts", h.List)
			router.GET("/accounts/:id", h.GetByID)
			for _, path := range []string{"/accounts", "/accounts?lite=true", "/accounts/732"} {
				adminSvc.queries = nil
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				require.Equal(t, [][]int64{{*child.ParentAccountID}}, adminSvc.queries)
				require.Contains(t, rec.Body.String(), "openai:image_generation")
				require.NotContains(t, rec.Body.String(), "openai:excel_image_quota")
				require.NotContains(t, rec.Body.String(), "excel_text_quota")
				require.Contains(t, rec.Body.String(), "own-model")
				require.Contains(t, rec.Body.String(), "unavailable")
			}
			require.NotContains(t, item.Credentials, "access_token")
			require.NotContains(t, item.Credentials, "user_agent")
			require.Equal(t, child.Credentials["model_mapping"], item.Credentials["model_mapping"])
			item.Credentials["model_mapping"] = map[string]any{"own": "changed"}
			require.Equal(t, "gpt-5.6-sol", child.Credentials["model_mapping"].(map[string]any)["own"])
			require.Empty(t, item.ParentEmail)
			require.Contains(t, item.ErrorMessage, "unavailable")
			require.Equal(t, child.Schedulable, item.Schedulable)
			require.Equal(t, child.Status, item.Status)
			_, err = h.excelCapacityRuntimeAccount(context.Background(), child)
			require.Error(t, err)
			filter, groups := h.projectExcelSchedulerPools(context.Background(), []service.Account{*child}, map[int64][]service.Account{17: {*child}})
			require.Empty(t, filter)
			require.Empty(t, groups[17])
			require.Equal(t, 4, child.Concurrency)
			require.Equal(t, "stale.proxy", child.Proxy.Host)
			require.Equal(t, childExtra, child.Extra)
			require.Contains(t, child.Extra["model_rate_limits"], "openai:image_generation")
			require.Contains(t, child.Extra["model_rate_limits"], "openai:excel_image_quota")
		})
	}
}

func TestAccountHandlerExcelRuntime_SchedulerResourceLoad(t *testing.T) {
	for _, parentOnPage := range []bool{false, true} {
		t.Run(strconv.FormatBool(parentOnPage), func(t *testing.T) {
			accounts := excelRuntimeAccounts()
			cache := &excelRuntimeConcurrencyCache{counts: map[int64]int{accounts[0].ID: 1, accounts[1].ID: 0, accounts[2].ID: 2}}
			h := &AccountHandler{concurrencyService: service.NewConcurrencyService(cache)}
			var rows []*service.Account
			if parentOnPage {
				rows = append(rows, &accounts[0])
			}
			rows = append(rows, &accounts[1], &accounts[2], nil, &accounts[1])
			loads := h.fetchOpenAIAccountLoadMap(context.Background(), rows)
			wanted := []service.AccountWithConcurrency{}
			if parentOnPage {
				wanted = append(wanted, service.AccountWithConcurrency{ID: accounts[0].ID, MaxConcurrency: 4})
			}
			wanted = append(wanted, service.AccountWithConcurrency{ID: accounts[1].ID, MaxConcurrency: 4}, service.AccountWithConcurrency{ID: accounts[2].ID, MaxConcurrency: 4})
			require.Equal(t, [][]service.AccountWithConcurrency{wanted}, cache.loads)
			require.Len(t, loads, len(wanted))
			require.Zero(t, loads[accounts[1].ID].CurrentConcurrency)
			if parentOnPage {
				require.Equal(t, 1, loads[accounts[0].ID].CurrentConcurrency)
				require.Equal(t, 25, loads[accounts[0].ID].LoadRate)
			}
			require.Equal(t, 2, loads[accounts[2].ID].CurrentConcurrency)
			expected := service.BuildOpenAIAccountSchedulerScoreSnapshot([]*service.Account{&accounts[0], &accounts[1], &accounts[2]}, loads)
			scores := h.scoreOpenAIAccountSchedulerPool(context.Background(), accounts[:3], loads)
			require.Contains(t, scores, accounts[1].ID)
			for id, score := range expected {
				require.Equal(t, score.BaseScore, scores[id].BaseScore)
			}
		})
	}
}
