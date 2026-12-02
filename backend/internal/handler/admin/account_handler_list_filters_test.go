package admin

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupAccountListFilterRouter(adminSvc *stubAdminService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	accountHandler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router.GET("/api/v1/admin/accounts", accountHandler.List)
	return router
}

func TestAccountHandlerListNormalizesGroupFilters(t *testing.T) {
	adminSvc := newStubAdminService()
	adminSvc.accounts = []service.Account{{ID: 1, Name: "acc", Status: service.StatusActive}}
	router := setupAccountListFilterRouter(adminSvc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts?group=3,1,2&group_exclude=5,4&group_match=exact", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, adminSvc.lastListAccounts.calls)
	require.Equal(t, "1,2,3", adminSvc.lastListAccounts.filters.GroupIDs)
	require.Equal(t, "4,5", adminSvc.lastListAccounts.filters.GroupExcludeIDs)
	require.True(t, adminSvc.lastListAccounts.filters.GroupExact)
}

func TestAccountHandlerListNormalizesOpenAIPlanTypeFilter(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "canonical", raw: "K12", want: "k12"},
		{name: "business prolite preserves raw plan", raw: " SELF_SERVE_BUSINESS_PROLITE ", want: "self_serve_business_prolite"},
		{name: "business pro preserves raw plan", raw: " self_serve_business_pro ", want: "self_serve_business_pro"},
		{name: "pro alias", raw: "chatgptpro", want: "pro"},
		{name: "prolite alias with whitespace", raw: " chatgptprolite ", want: "prolite"},
		{name: "abnormal compatibility", raw: "abnormal", want: "abnormal"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			adminSvc := newStubAdminService()
			adminSvc.accounts = []service.Account{{ID: 1, Name: "acc", Status: service.StatusActive}}
			router := setupAccountListFilterRouter(adminSvc)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts?openai_plan_type="+url.QueryEscape(tt.raw), nil)
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, tt.want, adminSvc.lastListAccounts.filters.OpenAIPlanType)
		})
	}
}

func TestAccountHandlerListRejectsInvalidOpenAIPlanTypeFilter(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupAccountListFilterRouter(adminSvc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts?openai_plan_type=enterprise", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, 0, adminSvc.lastListAccounts.calls)
}

func TestAccountHandlerListPassesRefreshTokenFilter(t *testing.T) {
	adminSvc := newStubAdminService()
	adminSvc.accounts = []service.Account{{ID: 1, Name: "acc", Status: service.StatusActive}}
	router := setupAccountListFilterRouter(adminSvc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts?has_refresh_token=yes", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, adminSvc.lastListAccounts.calls)
	require.Equal(t, "yes", adminSvc.lastListAccounts.filters.HasRefreshToken)
}

func TestAccountHandlerListUngroupedClearsExcludeAndExact(t *testing.T) {
	adminSvc := newStubAdminService()
	adminSvc.accounts = []service.Account{{ID: 1, Name: "acc", Status: service.StatusActive}}
	router := setupAccountListFilterRouter(adminSvc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts?group=ungrouped&group_exclude=5,4&group_match=exact", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, adminSvc.lastListAccounts.calls)
	require.Equal(t, "ungrouped", adminSvc.lastListAccounts.filters.GroupIDs)
	require.Empty(t, adminSvc.lastListAccounts.filters.GroupExcludeIDs)
	require.False(t, adminSvc.lastListAccounts.filters.GroupExact)
}

func TestAccountHandlerListRejectsInvalidGroupFilter(t *testing.T) {
	adminSvc := newStubAdminService()
	router := setupAccountListFilterRouter(adminSvc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts?group=1,nope", nil)
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, 0, adminSvc.lastListAccounts.calls)
}

func TestAccountsListETagIncludesOpenAIPlanTypeFilter(t *testing.T) {
	proETag := buildAccountsListETag[AccountWithConcurrency](nil, 0, 1, 20, "", "", "", "", "pro", false)
	freeETag := buildAccountsListETag[AccountWithConcurrency](nil, 0, 1, 20, "", "", "", "", "free", false)

	require.NotEmpty(t, proETag)
	require.NotEmpty(t, freeETag)
	require.NotEqual(t, proETag, freeETag)
	require.Equal(t, proETag, buildAccountsListETag[AccountWithConcurrency](nil, 0, 1, 20, "", "", "", "", "pro", false))
}

func TestAccountHandlerListOpenAIPlanTypeETag(t *testing.T) {
	for _, lite := range []string{"false", "true"} {
		t.Run(lite, func(t *testing.T) {
			adminSvc := newStubAdminService()
			router := setupAccountListFilterRouter(adminSvc)
			request := func(plan, etag string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts?lite="+lite+"&openai_plan_type="+plan, nil)
				req.Header.Set("If-None-Match", etag)
				router.ServeHTTP(rec, req)
				require.Equal(t, plan, adminSvc.lastListAccounts.filters.OpenAIPlanType)
				return rec
			}
			pro := request("pro", "")
			require.Equal(t, http.StatusOK, pro.Code)
			etag := pro.Header().Get("ETag")
			require.NotEmpty(t, etag)
			repeat := request("pro", etag)
			require.Equal(t, http.StatusNotModified, repeat.Code)
			require.Equal(t, etag, repeat.Header().Get("ETag"))
			free := request("free", etag)
			require.Equal(t, http.StatusOK, free.Code)
			require.NotEqual(t, etag, free.Header().Get("ETag"))
		})
	}
}

func TestAccountHandlerListGroupMatchAnyOrEmptyIsContains(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{name: "any", url: "/api/v1/admin/accounts?group=3,1,2&group_match=any"},
		{name: "empty", url: "/api/v1/admin/accounts?group=3,1,2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			adminSvc := newStubAdminService()
			adminSvc.accounts = []service.Account{{ID: 1, Name: "acc", Status: service.StatusActive}}
			router := setupAccountListFilterRouter(adminSvc)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tt.url, nil)
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, "1,2,3", adminSvc.lastListAccounts.filters.GroupIDs)
			require.False(t, adminSvc.lastListAccounts.filters.GroupExact)
		})
	}
}
