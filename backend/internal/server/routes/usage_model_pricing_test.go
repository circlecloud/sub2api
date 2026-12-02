package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type usageModelPricingRouteUserRepo struct {
	service.UserRepository
	user *service.User
}

func (r *usageModelPricingRouteUserRepo) GetByID(context.Context, int64) (*service.User, error) {
	return r.user, nil
}

func (*usageModelPricingRouteUserRepo) GetUserAvatar(context.Context, int64) (*service.UserAvatar, error) {
	return nil, nil
}

func (*usageModelPricingRouteUserRepo) UpdateUserLastActiveAt(context.Context, int64, time.Time) error {
	return nil
}

type usageModelPricingRouteAuditRepo struct {
	service.AuditLogRepository
	writes atomic.Int64
}

func (r *usageModelPricingRouteAuditRepo) BatchInsert(_ context.Context, logs []*service.AuditLog) (int64, error) {
	r.writes.Add(int64(len(logs)))
	return int64(len(logs)), nil
}

func TestUsageModelPricingRouteRequiresUserOrAdminJWT(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, role := range []string{service.RoleUser, service.RoleAdmin} {
		t.Run(role, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.JWT.Secret = "usage-pricing-route-signing-key"
			cfg.JWT.AccessTokenExpireMinutes = 60
			now := time.Now()
			users := &usageModelPricingRouteUserRepo{user: &service.User{
				ID: 91, Status: service.StatusActive, Role: role, TokenVersion: 1, LastActiveAt: &now,
			}}
			auth := service.NewAuthService(nil, users, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
			jwtAuth := middleware2.NewJWTAuthMiddleware(auth, service.NewUserService(users, nil, nil, nil), nil, nil)
			token, err := auth.GenerateToken(context.Background(), users.user)
			require.NoError(t, err)
			h := &handler.Handlers{Usage: handler.NewUsageHandler(nil, nil, nil, nil, nil, nil, service.NewBillingService(cfg, nil))}
			auditRepo := &usageModelPricingRouteAuditRepo{}
			audit := service.NewAuditLogService(auditRepo, nil)
			audit.Start()
			t.Cleanup(audit.Stop)
			chains := make(map[string][]string)
			router := gin.New()
			RegisterUserRoutes(router.Group("/api/v1"), h, middleware2.JWTAuthMiddleware(func(c *gin.Context) {
				names := c.HandlerNames()
				chains[c.FullPath()] = names[:len(names)-1]
				jwtAuth(c)
			}), middleware2.NewAuditLogMiddleware(audit), nil, middleware2.NewPanelRateLimiter(nil, nil))

			for _, tc := range []struct {
				name          string
				authorization string
				apiKey        string
				wantStatus    int
			}{
				{name: "anonymous", wantStatus: http.StatusUnauthorized},
				{name: "API key header", apiKey: "sk-price-fixture", wantStatus: http.StatusUnauthorized},
				{name: "API key bearer", authorization: "Bearer sk-price-fixture", wantStatus: http.StatusUnauthorized},
				{name: "JWT", authorization: "Bearer " + token, wantStatus: http.StatusOK},
			} {
				t.Run(tc.name, func(t *testing.T) {
					recorder := httptest.NewRecorder()
					req := httptest.NewRequest(http.MethodPost, "/api/v1/usage/model-pricing", strings.NewReader(`{"models":["no-price-route-fixture"]}`))
					req.Header.Set("Content-Type", "application/json")
					if tc.authorization != "" {
						req.Header.Set("Authorization", tc.authorization)
					}
					if tc.apiKey != "" {
						req.Header.Set("x-api-key", tc.apiKey)
					}
					router.ServeHTTP(recorder, req)
					require.Equal(t, tc.wantStatus, recorder.Code, recorder.Body.String())
					if tc.wantStatus == http.StatusOK {
						require.JSONEq(t, `{"code":0,"message":"success","data":{"no-price-route-fixture":null}}`, recorder.Body.String())
					}
				})
			}

			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/usage/stats", nil))
			require.Equal(t, http.StatusUnauthorized, recorder.Code)
			require.NotEmpty(t, chains["/api/v1/usage/model-pricing"])
			require.Equal(t, chains["/api/v1/usage/stats"], chains["/api/v1/usage/model-pricing"], "pricing inherits the existing usage authentication and rate limits")
			audit.Stop()
			require.Zero(t, auditRepo.writes.Load(), "the read-only pricing POST does not write audit records")
		})
	}
}
