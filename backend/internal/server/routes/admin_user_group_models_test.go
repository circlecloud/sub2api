package routes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type adminUserGroupModelsRouteUserRepo struct {
	service.UserRepository
	users map[int64]*service.User
	reads []int64
}

func (r *adminUserGroupModelsRouteUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	r.reads = append(r.reads, id)
	if user := r.users[id]; user != nil {
		return user, nil
	}
	return nil, service.ErrUserNotFound
}

func (*adminUserGroupModelsRouteUserRepo) GetUserAvatar(context.Context, int64) (*service.UserAvatar, error) {
	return nil, nil
}

func TestAdminUserGroupModelsRoutesRequireAdminJWT(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	cfg.JWT.Secret = "admin-user-group-models-route-signing-key"
	cfg.JWT.AccessTokenExpireMinutes = 60
	users := &adminUserGroupModelsRouteUserRepo{users: map[int64]*service.User{
		901: {ID: 901, Status: service.StatusActive, Role: service.RoleAdmin, TokenVersion: 1, RestrictPublicGroups: true},
		91:  {ID: 91, Status: service.StatusActive, Role: service.RoleUser, TokenVersion: 1, RestrictPublicGroups: true, AllowedGroups: []int64{71}},
		92:  {ID: 92, Status: service.StatusActive, Role: service.RoleUser, TokenVersion: 1},
	}}
	groups := &userGroupModelsRouteGroupRepo{}
	keys := service.NewAPIKeyService(nil, users, groups, &userGroupModelsRouteSubscriptionRepo{}, nil, nil, cfg)
	auth := service.NewAuthService(nil, users, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	adminAuth := middleware2.NewAdminAuthMiddleware(auth, service.NewUserService(users, nil, nil, nil), nil, nil)
	adminToken, err := auth.GenerateToken(context.Background(), users.users[901])
	require.NoError(t, err)
	userToken, err := auth.GenerateToken(context.Background(), users.users[92])
	require.NoError(t, err)

	auditCalls := 0
	auditLog := middleware2.AuditLogMiddleware(func(c *gin.Context) {
		auditCalls++
		c.Next()
		subject, ok := middleware2.GetAuthSubjectFromContext(c)
		require.True(t, ok)
		require.Equal(t, int64(901), subject.UserID, "target-user previews must preserve the authenticated admin")
	})
	h := &handler.Handlers{
		Admin: &handler.AdminHandlers{},
		Gateway: handler.NewGatewayHandler(
			nil, nil, nil, nil, nil, nil, nil, nil, nil, keys, nil, nil, nil, nil, cfg, nil,
		),
	}
	router := gin.New()
	RegisterAdminRoutes(router.Group("/api/v1"), h, adminAuth, auditLog, nil, nil, middleware2.NewPanelRateLimiter(nil, nil))

	for _, path := range []string{
		"/api/v1/admin/users/91/groups/available",
		"/api/v1/admin/users/91/groups/71/models",
	} {
		t.Run(path, func(t *testing.T) {
			for _, tc := range []struct {
				name       string
				token      string
				wantStatus int
				wantReads  []int64
			}{
				{name: "unauthenticated", wantStatus: http.StatusUnauthorized},
				{name: "user JWT", token: userToken, wantStatus: http.StatusForbidden, wantReads: []int64{92}},
				{name: "admin JWT", token: adminToken, wantStatus: http.StatusOK, wantReads: []int64{901, 91}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					users.reads, groups.calls, auditCalls = nil, 0, 0
					recorder := httptest.NewRecorder()
					req := httptest.NewRequest(http.MethodGet, path, nil)
					if tc.token != "" {
						req.Header.Set("Authorization", "Bearer "+tc.token)
					}
					router.ServeHTTP(recorder, req)
					require.Equal(t, tc.wantStatus, recorder.Code, recorder.Body.String())
					require.Equal(t, tc.wantReads, users.reads)
					if tc.wantStatus != http.StatusOK {
						require.Zero(t, groups.calls)
						require.Zero(t, auditCalls)
						return
					}
					require.Equal(t, 1, groups.calls)
					require.Equal(t, 1, auditCalls)
					if path == "/api/v1/admin/users/91/groups/71/models" {
						require.JSONEq(t, `{"code":0,"message":"success","data":{"group_id":71,"models":[]}}`, recorder.Body.String())
					} else {
						var body struct {
							Data []struct {
								ID int64 `json:"id"`
							} `json:"data"`
						}
						require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
						require.Len(t, body.Data, 1)
						require.Equal(t, int64(71), body.Data[0].ID)
					}
				})
			}
		})
	}

	for _, tc := range []struct {
		path       string
		wantStatus int
	}{
		{path: "/api/v1/admin/users/93/groups/available", wantStatus: http.StatusNotFound},
		{path: "/api/v1/admin/users/93/groups/71/models", wantStatus: http.StatusNotFound},
		{path: "/api/v1/admin/users/91/groups/72/models", wantStatus: http.StatusNotFound},
		{path: "/api/v1/admin/users/0/groups/available", wantStatus: http.StatusBadRequest},
		{path: "/api/v1/admin/users/91/groups/0/models", wantStatus: http.StatusBadRequest},
	} {
		t.Run(tc.path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("Authorization", "Bearer "+adminToken)
			router.ServeHTTP(recorder, req)
			require.Equal(t, tc.wantStatus, recorder.Code, recorder.Body.String())
		})
	}
}
