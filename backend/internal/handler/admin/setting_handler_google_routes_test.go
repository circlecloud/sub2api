//go:build unit

package admin_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	adminhandler "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/server/routes"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGoogleSettingsRegisteredRoutesRequireAdminAuthAndAudit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &googleSettingsRouteRepo{values: make(map[string]string)}
	settings := service.NewSettingService(repo, nil)
	h := &handler.Handlers{Admin: &handler.AdminHandlers{
		Setting: adminhandler.NewSettingHandler(settings, nil, nil, nil, nil, nil),
	}}
	auditCalls := 0
	auth := middleware.AdminAuthMiddleware(func(c *gin.Context) {
		switch c.GetHeader("Authorization") {
		case "Bearer admin":
			c.Next()
		case "":
			c.AbortWithStatus(http.StatusUnauthorized)
		default:
			c.AbortWithStatus(http.StatusForbidden)
		}
	})
	audit := middleware.AuditLogMiddleware(func(c *gin.Context) { auditCalls++; c.Next() })
	router := gin.New()
	routes.RegisterAdminRoutes(router.Group("/api/v1"), h, auth, audit, nil, nil, middleware.NewPanelRateLimiter(nil, nil))
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		for _, tc := range []struct {
			name   string
			auth   string
			status int
		}{
			{"anonymous", "", http.StatusUnauthorized},
			{"ordinary-user", "Bearer user", http.StatusForbidden},
			{"administrator", "Bearer admin", http.StatusOK},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				auditCalls = 0
				recorder := httptest.NewRecorder()
				request := httptest.NewRequest(method, "/api/v1/admin/settings/google", strings.NewReader(`{"antigravity_model_ids":["configured"]}`))
				request.Header.Set("Authorization", tc.auth)
				request.Header.Set("Content-Type", "application/json")
				router.ServeHTTP(recorder, request)
				require.Equal(t, tc.status, recorder.Code, recorder.Body.String())
				if tc.status == http.StatusOK {
					require.Equal(t, 1, auditCalls)
				} else {
					require.Zero(t, auditCalls)
				}
			})
		}
	}
	require.Equal(t, 1, repo.writes)
}

func TestSettingsCatalogRoutesRequireAdminAuthAndAudit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settingHandler := adminhandler.NewSettingHandler(nil, nil, nil, nil, nil, nil)
	stub := googleCatalogRouteStub{}
	settingHandler.SetGoogleModelListService(stub)
	settingHandler.SetGoogleQuotaBucketService(stub)
	settingHandler.SetOpenAISIWCModelListService(siwcCatalogRouteStub{})
	h := &handler.Handlers{Admin: &handler.AdminHandlers{Setting: settingHandler}}
	auditCalls := 0
	auth := middleware.AdminAuthMiddleware(func(c *gin.Context) {
		if c.GetHeader("Authorization") != "Bearer admin" {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Next()
	})
	audit := middleware.AuditLogMiddleware(func(c *gin.Context) { auditCalls++; c.Next() })
	router := gin.New()
	routes.RegisterAdminRoutes(router.Group("/api/v1"), h, auth, audit, nil, nil, middleware.NewPanelRateLimiter(nil, nil))
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/admin/settings/google/model-lists/accounts", ""},
		{http.MethodPost, "/api/v1/admin/settings/google/model-lists/sync", `{"tier":"free","account_id":7}`},
		{http.MethodPost, "/api/v1/admin/settings/google/quota-buckets/fetch", `{"account_id":7}`},
		{http.MethodGet, "/api/v1/admin/settings/openai/siwc/model-lists/accounts?tier=free", ""},
		{http.MethodPost, "/api/v1/admin/settings/openai/siwc/model-lists/sync", `{"tier":"free","account_id":7}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			for _, authenticated := range []bool{false, true} {
				auditCalls = 0
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/json")
				if authenticated {
					req.Header.Set("Authorization", "Bearer admin")
				}
				router.ServeHTTP(rec, req)
				if authenticated {
					require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
					require.Equal(t, 1, auditCalls)
				} else {
					require.Equal(t, http.StatusUnauthorized, rec.Code)
					require.Zero(t, auditCalls)
				}
			}
		})
	}
}

type googleCatalogRouteStub struct{}

func (googleCatalogRouteStub) SearchCandidates(context.Context, string, string) ([]service.GoogleModelListAccountCandidate, error) {
	return []service.GoogleModelListAccountCandidate{}, nil
}

func (googleCatalogRouteStub) Sync(context.Context, string, int64) (*service.GoogleSettings, error) {
	return &service.GoogleSettings{}, nil
}

func (googleCatalogRouteStub) Fetch(context.Context, int64) (*service.GoogleQuotaBucketFetchResult, error) {
	return &service.GoogleQuotaBucketFetchResult{Buckets: []service.GoogleQuotaBucket{}}, nil
}

type siwcCatalogRouteStub struct{}

func (siwcCatalogRouteStub) SearchCandidates(context.Context, string, string) ([]service.OpenAIModelListAccountCandidate, error) {
	return []service.OpenAIModelListAccountCandidate{}, nil
}

func (siwcCatalogRouteStub) Sync(context.Context, string, int64) ([]string, error) {
	return []string{"fixture-model"}, nil
}

func TestGoogleSettingsRouteAllowedMatchesOpenAISettings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var readOnly, allScoped adminaccess.Policy
	for _, permission := range adminaccess.PermissionCatalog() {
		if permission.Scope == "global" {
			allScoped.GlobalPermissions = append(allScoped.GlobalPermissions, permission.ID)
			if strings.HasSuffix(permission.ID, ".read") {
				readOnly.GlobalPermissions = append(readOnly.GlobalPermissions, permission.ID)
			}
		} else {
			rule := adminaccess.Rule{
				Permissions: []string{permission.ID}, AllGroups: true, IncludeUngrouped: true,
				AccountTypes: []string{"oauth", "apikey"},
			}
			allScoped.Rules = append(allScoped.Rules, rule)
			if strings.HasSuffix(permission.ID, ".read") {
				readOnly.Rules = append(readOnly.Rules, rule)
			}
		}
	}
	for _, tc := range []struct {
		name    string
		policy  adminaccess.Policy
		allowed bool
	}{
		{name: "ungranted"},
		{name: "read-only", policy: readOnly},
		{name: "all-scoped-permissions", policy: allScoped},
		{name: "full-access", policy: adminaccess.Policy{FullAccess: true}, allowed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, adminaccess.ValidatePolicy(tc.policy))
			for _, route := range []struct{ method, path string }{
				{http.MethodGet, "/api/v1/admin/settings/google/model-lists/accounts"},
				{http.MethodPost, "/api/v1/admin/settings/google/model-lists/sync"},
				{http.MethodPost, "/api/v1/admin/settings/google/quota-buckets/fetch"},
				{http.MethodGet, "/api/v1/admin/settings/openai/siwc/model-lists/accounts"},
				{http.MethodPost, "/api/v1/admin/settings/openai/siwc/model-lists/sync"},
			} {
				require.Equal(t, tc.allowed, adminaccess.RouteAllowed(tc.policy, route.method, route.path), route.path)
			}
			for _, method := range []string{http.MethodGet, http.MethodPut} {
				t.Run(method, func(t *testing.T) {
					for _, path := range []string{"/api/v1/admin/settings/openai", "/api/v1/admin/settings/google"} {
						require.Equal(t, tc.allowed, adminaccess.RouteAllowed(tc.policy, method, path), path)
					}
					repo := &googleSettingsRouteRepo{values: make(map[string]string)}
					settings := service.NewSettingService(repo, nil)
					h := &handler.Handlers{Admin: &handler.AdminHandlers{
						Setting: adminhandler.NewSettingHandler(settings, nil, nil, nil, nil, nil),
					}}
					auditCalls := 0
					auth := middleware.AdminAuthMiddleware(func(c *gin.Context) {
						if !adminaccess.RouteAllowed(tc.policy, c.Request.Method, c.FullPath()) {
							c.AbortWithStatus(http.StatusForbidden)
							return
						}
						c.Next()
					})
					audit := middleware.AuditLogMiddleware(func(c *gin.Context) { auditCalls++; c.Next() })
					router := gin.New()
					routes.RegisterAdminRoutes(router.Group("/api/v1"), h, auth, audit, nil, nil, middleware.NewPanelRateLimiter(nil, nil))
					request := httptest.NewRequest(method, "/api/v1/admin/settings/google", strings.NewReader(`{"antigravity_model_ids":["configured"]}`))
					request.Header.Set("Content-Type", "application/json")
					recorder := httptest.NewRecorder()
					router.ServeHTTP(recorder, request)
					if tc.allowed {
						require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
						require.Equal(t, 1, auditCalls)
						if method == http.MethodPut {
							require.Equal(t, 1, repo.writes)
						} else {
							require.Zero(t, repo.writes)
						}
					} else {
						require.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
						require.Zero(t, auditCalls)
						require.Zero(t, repo.writes)
						require.Empty(t, repo.values)
					}
				})
			}
		})
	}
}

type googleSettingsRouteRepo struct {
	service.SettingRepository
	values map[string]string
	writes int
}

func (r *googleSettingsRouteRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	values := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := r.values[key]; ok {
			values[key] = value
		}
	}
	return values, nil
}

func (r *googleSettingsRouteRepo) UpdateGoogleModelSettings(ctx context.Context, _ []string, mutate func(map[string]string) (map[string]string, error)) error {
	current := make(map[string]string, len(r.values))
	for key, value := range r.values {
		current[key] = value
	}
	updates, err := mutate(current)
	if err != nil {
		return err
	}
	return r.SetMultiple(ctx, updates)
}

func (r *googleSettingsRouteRepo) SetMultiple(_ context.Context, values map[string]string) error {
	r.writes++
	for key, value := range values {
		r.values[key] = value
	}
	return nil
}
