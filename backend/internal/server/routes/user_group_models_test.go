package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type userGroupModelsRouteUserRepo struct {
	service.UserRepository
	user  *service.User
	calls int
}

func (r *userGroupModelsRouteUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	r.calls++
	if id != r.user.ID {
		return nil, service.ErrUserNotFound
	}
	return r.user, nil
}

func (*userGroupModelsRouteUserRepo) GetUserAvatar(context.Context, int64) (*service.UserAvatar, error) {
	return nil, nil
}

func (*userGroupModelsRouteUserRepo) UpdateUserLastActiveAt(context.Context, int64, time.Time) error {
	return nil
}

type userGroupModelsRouteGroupRepo struct {
	service.GroupRepository
	calls int
}

func (r *userGroupModelsRouteGroupRepo) ListActive(context.Context) ([]service.Group, error) {
	r.calls++
	return []service.Group{{
		ID: 71, Platform: service.PlatformOpenAI, Status: service.StatusActive,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{}},
	}}, nil
}

type userGroupModelsRouteSubscriptionRepo struct {
	service.UserSubscriptionRepository
}

func (*userGroupModelsRouteSubscriptionRepo) ListActiveByUserID(context.Context, int64) ([]service.UserSubscription, error) {
	return nil, nil
}

func TestUserGroupModelsRouteRequiresJWT(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	cfg.JWT.Secret = "group-models-route-test-signing-key"
	cfg.JWT.AccessTokenExpireMinutes = 60
	now := time.Now()
	users := &userGroupModelsRouteUserRepo{user: &service.User{
		ID: 91, Status: service.StatusActive, Role: service.RoleUser, TokenVersion: 1, LastActiveAt: &now,
	}}
	groups := &userGroupModelsRouteGroupRepo{}
	keys := service.NewAPIKeyService(nil, users, groups, &userGroupModelsRouteSubscriptionRepo{}, nil, nil, cfg)
	auth := service.NewAuthService(nil, users, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	jwtAuth := middleware2.NewJWTAuthMiddleware(auth, service.NewUserService(users, nil, nil, nil), nil, nil)
	token, err := auth.GenerateToken(context.Background(), users.user)
	require.NoError(t, err)

	h := &handler.Handlers{
		APIKey: handler.NewAPIKeyHandler(keys),
		Gateway: handler.NewGatewayHandler(
			nil, nil, nil, nil, nil, nil, nil, nil, nil, keys, nil, nil, nil, nil, cfg, nil,
		),
	}
	router := gin.New()
	RegisterUserRoutes(router.Group("/api/v1"), h, jwtAuth, middleware2.AuditLogMiddleware(func(c *gin.Context) {
		c.Next()
	}), nil, middleware2.NewPanelRateLimiter(nil, nil))

	for _, tc := range []struct {
		name          string
		authorization string
		apiKey        string
		wantStatus    int
	}{
		{name: "missing JWT", wantStatus: http.StatusUnauthorized},
		{name: "API key header", apiKey: "sk-preview-only", wantStatus: http.StatusUnauthorized},
		{name: "API key bearer", authorization: "Bearer sk-preview-only", wantStatus: http.StatusUnauthorized},
		{name: "authenticated", authorization: "Bearer " + token, wantStatus: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			users.calls, groups.calls = 0, 0
			recorder := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/groups/71/models", nil)
			if tc.authorization != "" {
				req.Header.Set("Authorization", tc.authorization)
			}
			if tc.apiKey != "" {
				req.Header.Set("x-api-key", tc.apiKey)
			}
			router.ServeHTTP(recorder, req)
			require.Equal(t, tc.wantStatus, recorder.Code, recorder.Body.String())
			if tc.wantStatus == http.StatusOK {
				require.JSONEq(t, `{"code":0,"message":"success","data":{"group_id":71,"models":[]}}`, recorder.Body.String())
				require.Equal(t, 2, users.calls, "JWT authentication and available-group authorization both load the user")
				require.Equal(t, 1, groups.calls)
			} else {
				require.Zero(t, users.calls)
				require.Zero(t, groups.calls)
			}
		})
	}
}
