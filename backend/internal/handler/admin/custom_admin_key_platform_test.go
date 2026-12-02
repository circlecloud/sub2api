package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// --- 公共桩 ---

type platformAttrDefRepo struct {
	service.UserAttributeDefinitionRepository
	defs []service.UserAttributeDefinition
}

func (r *platformAttrDefRepo) List(_ context.Context, enabledOnly bool) ([]service.UserAttributeDefinition, error) {
	out := make([]service.UserAttributeDefinition, 0, len(r.defs))
	for _, d := range r.defs {
		if !enabledOnly || d.Enabled {
			out = append(out, d)
		}
	}
	return out, nil
}

type platformAttrValueRepo struct {
	service.UserAttributeValueRepository
	values    []service.UserAttributeValue
	upserts   [][]service.UpdateUserAttributeInput
	upsertErr error
}

func (r *platformAttrValueRepo) GetByUserID(context.Context, int64) ([]service.UserAttributeValue, error) {
	return r.values, nil
}
func (r *platformAttrValueRepo) UpsertBatch(_ context.Context, _ int64, inputs []service.UpdateUserAttributeInput) error {
	if r.upsertErr != nil {
		return r.upsertErr
	}
	r.upserts = append(r.upserts, inputs)
	return nil
}

func newPlatformAttrService(values *platformAttrValueRepo) *service.UserAttributeService {
	defs := &platformAttrDefRepo{defs: []service.UserAttributeDefinition{
		{ID: 1, Key: "platform_source", Name: "来源", Type: service.AttributeTypeText, Enabled: true},
		{ID: 2, Key: "disabled_attr", Name: "停用", Type: service.AttributeTypeText, Enabled: false},
	}}
	return service.NewUserAttributeService(defs, values)
}

type platformAdminService struct {
	*stubAdminService
	targetRole   string
	groups       map[int64]*service.Group
	created      int
	keyFilters   service.APIKeyListFilters
	listedAPIKey bool
}

func newPlatformAdminService() *platformAdminService {
	return &platformAdminService{
		stubAdminService: newStubAdminService(),
		targetRole:       service.RoleUser,
		groups: map[int64]*service.Group{
			3: {ID: 3, Name: "公开", Platform: service.PlatformOpenAI, Status: service.StatusActive},
			4: {ID: 4, Name: "专属", Platform: service.PlatformOpenAI, Status: service.StatusActive, IsExclusive: true},
			5: {ID: 5, Name: "范围外", Platform: service.PlatformOpenAI, Status: service.StatusActive},
		},
	}
}

func (s *platformAdminService) GetUser(_ context.Context, id int64) (*service.User, error) {
	return &service.User{ID: id, Email: "target@example.com", Role: s.targetRole, Status: service.StatusActive}, nil
}
func (s *platformAdminService) GetGroup(_ context.Context, id int64) (*service.Group, error) {
	if g, ok := s.groups[id]; ok {
		cp := *g
		return &cp, nil
	}
	return nil, service.ErrGroupNotFound
}
func (s *platformAdminService) GetAllGroupsIncludingInactive(context.Context) ([]service.Group, error) {
	return []service.Group{*s.groups[3], *s.groups[4], *s.groups[5]}, nil
}
func (s *platformAdminService) GetUserAPIKeys(_ context.Context, userID int64, _, _ int, _, _ string, filters service.APIKeyListFilters) ([]service.APIKey, int64, error) {
	s.keyFilters, s.listedAPIKey = filters, true
	groupID := int64(3)
	return []service.APIKey{{ID: 11, UserID: userID, Key: "sk-visible", Name: "平台 key", GroupID: &groupID, Status: service.StatusActive, IPWhitelist: []string{"1.1.1.1"}}}, 1, nil
}
func (s *platformAdminService) CreateUser(_ context.Context, input *service.CreateUserInput) (*service.User, error) {
	s.created++
	return &service.User{ID: 100, Email: input.Email, Username: input.Username, Notes: input.Notes, Role: service.RoleUser, Status: service.StatusActive, Balance: 0}, nil
}
func (s *platformAdminService) CreateUserWithAttributes(ctx context.Context, input *service.CreateUserInput, write func(context.Context, int64) error) (*service.User, error) {
	user := &service.User{ID: 100, Email: input.Email, Username: input.Username, Role: service.RoleUser, Status: service.StatusActive}
	if err := write(ctx, user.ID); err != nil {
		return nil, err // 事务回滚：用户不计入已创建
	}
	s.created++
	return user, nil
}

type platformAPIKeyRepo struct {
	service.APIKeyRepository
	created []*service.APIKey
}

func (r *platformAPIKeyRepo) Create(_ context.Context, key *service.APIKey) error {
	key.ID = int64(500 + len(r.created))
	r.created = append(r.created, key)
	return nil
}

type platformUserRepo struct {
	service.UserRepository
}

func (platformUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	return &service.User{ID: id, Role: service.RoleUser, Status: service.StatusActive}, nil
}

type platformGroupRepo struct {
	service.GroupRepository
	admin *platformAdminService
}

func (r platformGroupRepo) GetByID(ctx context.Context, id int64) (*service.Group, error) {
	return r.admin.GetGroup(ctx, id)
}

func platformRouter(t *testing.T, policy *adminaccess.Policy, register func(*gin.Engine)) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 9})
		if policy != nil && c.GetHeader("X-Test-Full") != "true" {
			c.Request = c.Request.WithContext(adminaccess.WithPrincipal(c.Request.Context(), &adminaccess.Principal{KeyID: "platform", Policy: *policy}))
		}
		c.Next()
	})
	register(r)
	return r
}

func platformDoJSON(r http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func responseData(t *testing.T, w *httptest.ResponseRecorder) json.RawMessage {
	t.Helper()
	var out struct {
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), w.Body.String())
	return out.Data
}

func useMemoryIdempotency(t *testing.T) {
	t.Helper()
	previous := service.DefaultIdempotencyCoordinator()
	t.Cleanup(func() { service.SetDefaultIdempotencyCoordinator(previous) })
	service.SetDefaultIdempotencyCoordinator(service.NewIdempotencyCoordinator(newMemoryIdempotencyRepoStub(), service.DefaultIdempotencyConfig()))
}

// --- 创建用户 ---

func TestScopedAdminCreateUserRestrictionsAndAttributes(t *testing.T) {
	policy := &adminaccess.Policy{GlobalPermissions: []string{"users.create"}}
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"管理员角色", `{"email":"a@example.com","password":"secret1","role":"admin"}`, 403},
		{"初始余额", `{"email":"a@example.com","password":"secret1","balance":10}`, 403},
		{"分组字段", `{"email":"a@example.com","password":"secret1","allowed_groups":[3]}`, 400},
		{"备注字段", `{"email":"a@example.com","password":"secret1","notes":"x"}`, 400},
		{"属性不存在", `{"email":"a@example.com","password":"secret1","attributes":{"missing":"x"}}`, 400},
		{"属性未启用", `{"email":"a@example.com","password":"secret1","attributes":{"disabled_attr":"x"}}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newPlatformAdminService()
			values := &platformAttrValueRepo{}
			h := NewUserHandler(svc, nil, nil, nil, nil, nil, nil)
			h.SetPlatformDeps(newPlatformAttrService(values), nil)
			r := platformRouter(t, policy, func(r *gin.Engine) { r.POST("/users", h.Create) })
			w := platformDoJSON(r, "POST", "/users", tc.body, nil)
			require.Equal(t, tc.want, w.Code, w.Body.String())
			require.Zero(t, svc.created)
			require.Empty(t, values.upserts)
		})
	}

	t.Run("属性写入失败整体回滚", func(t *testing.T) {
		svc := newPlatformAdminService()
		values := &platformAttrValueRepo{upsertErr: errors.New("write failed")}
		h := NewUserHandler(svc, nil, nil, nil, nil, nil, nil)
		h.SetPlatformDeps(newPlatformAttrService(values), nil)
		r := platformRouter(t, policy, func(r *gin.Engine) { r.POST("/users", h.Create) })
		w := platformDoJSON(r, "POST", "/users", `{"email":"a@example.com","password":"secret1","attributes":{"platform_source":"p1"}}`, nil)
		require.Equal(t, 500, w.Code, w.Body.String())
		require.Zero(t, svc.created)
	})

	t.Run("正常创建返回裁剪字段", func(t *testing.T) {
		svc := newPlatformAdminService()
		values := &platformAttrValueRepo{}
		h := NewUserHandler(svc, nil, nil, nil, nil, nil, nil)
		h.SetPlatformDeps(newPlatformAttrService(values), nil)
		r := platformRouter(t, policy, func(r *gin.Engine) { r.POST("/users", h.Create) })
		w := platformDoJSON(r, "POST", "/users", `{"email":"a@example.com","password":"secret1","username":"平台用户","role":"user","balance":0,"attributes":{"platform_source":"p1"}}`, nil)
		require.Equal(t, 200, w.Code, w.Body.String())
		var data map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(responseData(t, w), &data))
		require.ElementsMatch(t, []string{"id", "email", "username", "role", "status", "attributes"}, platformMapKeys(data))
		require.JSONEq(t, `{"platform_source":"p1"}`, string(data["attributes"]))
		require.Equal(t, 1, svc.created)
		require.Equal(t, [][]service.UpdateUserAttributeInput{{{AttributeID: 1, Value: "p1"}}}, values.upserts)
	})

	t.Run("普通管理员可写属性且响应不变", func(t *testing.T) {
		svc := newPlatformAdminService()
		values := &platformAttrValueRepo{}
		h := NewUserHandler(svc, nil, nil, nil, nil, nil, nil)
		h.SetPlatformDeps(newPlatformAttrService(values), nil)
		r := platformRouter(t, nil, func(r *gin.Engine) { r.POST("/users", h.Create) })
		w := platformDoJSON(r, "POST", "/users", `{"email":"a@example.com","password":"secret1","notes":"内部","attributes":{"platform_source":"p1"}}`, nil)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Contains(t, string(responseData(t, w)), `"notes"`)
		require.Len(t, values.upserts, 1)
	})
}

func platformMapKeys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// --- 用户属性读取 ---

func TestUserAttributeValuesIncludeAttributeKey(t *testing.T) {
	values := &platformAttrValueRepo{values: []service.UserAttributeValue{{ID: 1, UserID: 7, AttributeID: 1, Value: "p1"}, {ID: 2, UserID: 7, AttributeID: 2, Value: "old"}}}
	h := NewUserAttributeHandler(newPlatformAttrService(values))
	r := platformRouter(t, nil, func(r *gin.Engine) { r.GET("/users/:id/attributes", h.GetUserAttributes) })
	w := platformDoJSON(r, "GET", "/users/7/attributes", "", nil)
	require.Equal(t, 200, w.Code, w.Body.String())
	var items []map[string]any
	require.NoError(t, json.Unmarshal(responseData(t, w), &items))
	require.Len(t, items, 2)
	require.Equal(t, "platform_source", items[0]["attribute_key"])
	require.Equal(t, "disabled_attr", items[1]["attribute_key"])
}

// --- 兑换码 ---

type platformRedeemRepo struct {
	service.RedeemCodeRepository
	userID  int64
	lookups int
}

func (r *platformRedeemRepo) GetByCode(_ context.Context, code string) (*service.RedeemCode, error) {
	r.lookups++
	used := r.userID
	return &service.RedeemCode{ID: 77, Code: code, Type: service.RedeemTypeBalance, Value: 5, Status: service.StatusUsed, UsedBy: &used, Notes: "内部备注"}, nil
}

func TestScopedAdminCreateAndRedeemRestrictions(t *testing.T) {
	policy := &adminaccess.Policy{GlobalPermissions: []string{"redeem.balance.write"}}
	for _, tc := range []struct {
		name, body, role string
		want             int
	}{
		{"非余额类型", `{"code":"abc-1","type":"concurrency","value":1,"user_id":7}`, service.RoleUser, 400},
		{"金额非正", `{"code":"abc-1","value":-1,"user_id":7}`, service.RoleUser, 400},
		{"附带分组", `{"code":"abc-1","value":1,"user_id":7,"group_id":3}`, service.RoleUser, 400},
		{"附带有效期", `{"code":"abc-1","value":1,"user_id":7,"validity_days":3}`, service.RoleUser, 400},
		{"目标为管理员", `{"code":"abc-1","value":1,"user_id":7}`, service.RoleAdmin, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newPlatformAdminService()
			svc.targetRole = tc.role
			repo := &platformRedeemRepo{userID: 7}
			h := NewRedeemHandler(svc, service.NewRedeemService(repo, nil, nil, nil, nil, nil, nil, nil))
			r := platformRouter(t, policy, func(r *gin.Engine) { r.POST("/redeem", h.CreateAndRedeem) })
			w := platformDoJSON(r, "POST", "/redeem", tc.body, map[string]string{"Idempotency-Key": "k1"})
			require.Equal(t, tc.want, w.Code, w.Body.String())
			require.Zero(t, repo.lookups)
		})
	}
}

func TestScopedAdminCreateAndRedeemReplayIsTrimmed(t *testing.T) {
	useMemoryIdempotency(t)
	policy := &adminaccess.Policy{GlobalPermissions: []string{"redeem.balance.write"}}
	repo := &platformRedeemRepo{userID: 7}
	h := NewRedeemHandler(newPlatformAdminService(), service.NewRedeemService(repo, nil, nil, nil, nil, nil, nil, nil))
	r := platformRouter(t, policy, func(r *gin.Engine) { r.POST("/redeem", h.CreateAndRedeem) })
	var first string
	for i := 0; i < 2; i++ {
		w := platformDoJSON(r, "POST", "/redeem", `{"code":"abc-1","value":5,"user_id":7}`, map[string]string{"Idempotency-Key": "same"})
		require.Equal(t, 200, w.Code, w.Body.String())
		body := string(responseData(t, w))
		require.NotContains(t, body, "notes")
		require.NotContains(t, body, "内部备注")
		require.Contains(t, body, `"code":"abc-1"`)
		if i == 0 {
			first = body
		} else {
			require.Equal(t, "true", w.Header().Get("X-Idempotency-Replayed"))
			require.JSONEq(t, first, body)
		}
	}
	require.Equal(t, 1, repo.lookups)
}

func TestScopedAdminRedeemReadIsTrimmed(t *testing.T) {
	policy := &adminaccess.Policy{GlobalPermissions: []string{"redeem.read"}}
	svc := newStubAdminService()
	svc.redeems[0].Notes = "内部备注"
	h := NewRedeemHandler(svc, nil)
	r := platformRouter(t, policy, func(r *gin.Engine) {
		r.GET("/redeem-codes", h.List)
		r.GET("/redeem-codes/:id", h.GetByID)
	})
	for _, path := range []string{"/redeem-codes", "/redeem-codes/5"} {
		w := platformDoJSON(r, "GET", path, "", nil)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "notes")
		require.NotContains(t, w.Body.String(), "validity_days")
		require.Contains(t, w.Body.String(), `"code":"R-TEST"`)
		full := platformDoJSON(r, "GET", path, "", map[string]string{"X-Test-Full": "true"})
		require.Contains(t, full.Body.String(), `"notes"`)
	}
}

// --- 替用户建 key ---

func newPlatformKeyHandler(svc *platformAdminService) (*UserHandler, *platformAPIKeyRepo) {
	repo := &platformAPIKeyRepo{}
	keys := service.NewAPIKeyService(repo, platformUserRepo{}, platformGroupRepo{admin: svc}, nil, nil, nil, &config.Config{})
	h := NewUserHandler(svc, nil, nil, nil, nil, nil, nil)
	h.SetPlatformDeps(nil, keys)
	return h, repo
}

func TestScopedAdminCreateUserAPIKey(t *testing.T) {
	policy := &adminaccess.Policy{Rules: []adminaccess.Rule{{Permissions: []string{"users.api_keys.create"}, GroupIDs: []int64{3, 4}, Platforms: []string{service.PlatformOpenAI}}}}
	for _, tc := range []struct {
		name, body, role string
		key              string
		want             int
		configure        func(*platformAdminService)
	}{
		{"专属分组", `{"name":"k","group_id":4}`, service.RoleUser, "k1", 403, nil},
		{"超出规则范围", `{"name":"k","group_id":5}`, service.RoleUser, "k1", 403, nil},
		{"平台不匹配", `{"name":"k","group_id":3}`, service.RoleUser, "k1", 403, func(s *platformAdminService) { s.groups[3].Platform = service.PlatformAnthropic }},
		{"停用分组", `{"name":"k","group_id":3}`, service.RoleUser, "k1", 403, func(s *platformAdminService) { s.groups[3].Status = service.StatusDisabled }},
		{"目标为管理员", `{"name":"k","group_id":3}`, service.RoleAdmin, "k1", 403, nil},
		{"白名单外字段", `{"name":"k","group_id":3,"quota":1}`, service.RoleUser, "k1", 400, nil},
		{"缺少幂等键", `{"name":"k","group_id":3}`, service.RoleUser, "", 400, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useMemoryIdempotency(t)
			svc := newPlatformAdminService()
			svc.targetRole = tc.role
			if tc.configure != nil {
				tc.configure(svc)
			}
			h, repo := newPlatformKeyHandler(svc)
			r := platformRouter(t, policy, func(r *gin.Engine) { r.POST("/users/:id/api-keys", h.CreateUserAPIKey) })
			headers := map[string]string{}
			if tc.key != "" {
				headers["Idempotency-Key"] = tc.key
			}
			w := platformDoJSON(r, "POST", "/users/7/api-keys", tc.body, headers)
			require.Equal(t, tc.want, w.Code, w.Body.String())
			require.Empty(t, repo.created)
		})
	}

	t.Run("范围内公开分组成功且重放返回同一把key", func(t *testing.T) {
		useMemoryIdempotency(t)
		h, repo := newPlatformKeyHandler(newPlatformAdminService())
		r := platformRouter(t, policy, func(r *gin.Engine) { r.POST("/users/:id/api-keys", h.CreateUserAPIKey) })
		var firstKey string
		for i := 0; i < 2; i++ {
			w := platformDoJSON(r, "POST", "/users/7/api-keys", `{"name":"平台 key","group_id":3}`, map[string]string{"Idempotency-Key": "same"})
			require.Equal(t, 200, w.Code, w.Body.String())
			var data map[string]any
			require.NoError(t, json.Unmarshal(responseData(t, w), &data))
			require.NotContains(t, data, "ip_whitelist")
			require.NotContains(t, data, "user")
			key, _ := data["key"].(string)
			require.True(t, strings.HasPrefix(key, "sk-"), key)
			if i == 0 {
				firstKey = key
			} else {
				require.Equal(t, "true", w.Header().Get("X-Idempotency-Replayed"))
				require.Equal(t, firstKey, key)
			}
		}
		require.Len(t, repo.created, 1)
		require.Equal(t, int64(7), repo.created[0].UserID)
	})
}

func TestScopedAdminListUserAPIKeysScopesGroupsAndSearch(t *testing.T) {
	policy := &adminaccess.Policy{Rules: []adminaccess.Rule{{Permissions: []string{"users.api_keys.create"}, GroupIDs: []int64{3}}}}
	svc := newPlatformAdminService()
	h := NewUserHandler(svc, nil, nil, nil, nil, nil, nil)
	r := platformRouter(t, policy, func(r *gin.Engine) { r.GET("/users/:id/api-keys", h.GetUserAPIKeys) })
	w := platformDoJSON(r, "GET", "/users/7/api-keys?search=%E5%B9%B3%E5%8F%B0", "", nil)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, "平台", svc.keyFilters.Name)
	require.Equal(t, []int64{3}, svc.keyFilters.GroupIDs)
	require.NotContains(t, w.Body.String(), "ip_whitelist")
	require.Contains(t, w.Body.String(), `"key":"sk-visible"`)

	full := platformDoJSON(r, "GET", "/users/7/api-keys?search=k", "", map[string]string{"X-Test-Full": "true"})
	require.Equal(t, 200, full.Code)
	require.Nil(t, svc.keyFilters.GroupIDs)
	require.Equal(t, "k", svc.keyFilters.Name)
	require.Contains(t, full.Body.String(), "ip_whitelist")
}

func TestAdminFullAccessCreateUserAPIKeyAndReplay(t *testing.T) {
	useMemoryIdempotency(t)
	svc := newPlatformAdminService()
	svc.groups[22] = &service.Group{ID: 22, Name: "公开", Platform: service.PlatformOpenAI, Status: service.StatusActive}
	h, repo := newPlatformKeyHandler(svc)
	r := platformRouter(t, &adminaccess.Policy{FullAccess: true}, func(r *gin.Engine) {
		r.POST("/api/v1/admin/users/:id/api-keys", h.CreateUserAPIKey)
	})
	var first json.RawMessage
	for i := 0; i < 2; i++ {
		w := platformDoJSON(r, "POST", "/api/v1/admin/users/3/api-keys", `{"name":"全权 key","group_id":22}`, map[string]string{"Idempotency-Key": "full-access"})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Len(t, repo.created, 1)
		require.Equal(t, int64(3), repo.created[0].UserID)
		require.Equal(t, int64(22), *repo.created[0].GroupID)
		data := responseData(t, w)
		expected, err := json.Marshal(dto.APIKeyFromService(repo.created[0]))
		require.NoError(t, err)
		require.JSONEq(t, string(expected), string(data))
		if i == 0 {
			first = data
		} else {
			require.Equal(t, "true", w.Header().Get("X-Idempotency-Replayed"))
			require.JSONEq(t, string(first), string(data))
		}
	}
}

func TestAdminFullAccessListUserAPIKeys(t *testing.T) {
	svc := newPlatformAdminService()
	h, _ := newPlatformKeyHandler(svc)
	r := platformRouter(t, &adminaccess.Policy{FullAccess: true}, func(r *gin.Engine) {
		r.GET("/api/v1/admin/users/:id/api-keys", h.GetUserAPIKeys)
	})
	w := platformDoJSON(r, "GET", "/api/v1/admin/users/3/api-keys?search=visible", "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.True(t, svc.listedAPIKey)
	require.Nil(t, svc.keyFilters.GroupIDs)
	require.Equal(t, "visible", svc.keyFilters.Name)
	var data struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	require.NoError(t, json.Unmarshal(responseData(t, w), &data))
	require.Len(t, data.Items, 1)
	require.JSONEq(t, `["1.1.1.1"]`, string(data.Items[0]["ip_whitelist"]))
	require.Contains(t, data.Items[0], "quota")
	require.Contains(t, data.Items[0], "updated_at")
}

func TestAdminFullAccessCreateUserAPIKeyBusinessBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, body, role, status, key string
		want                          int
	}{
		{"专属分组", `{"name":"k","group_id":4}`, service.RoleUser, service.StatusActive, "k1", http.StatusForbidden},
		{"停用分组", `{"name":"k","group_id":3}`, service.RoleUser, service.StatusDisabled, "k1", http.StatusForbidden},
		{"目标为管理员", `{"name":"k","group_id":3}`, service.RoleAdmin, service.StatusActive, "k1", http.StatusForbidden},
		{"缺少幂等键", `{"name":"k","group_id":3}`, service.RoleUser, service.StatusActive, "", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useMemoryIdempotency(t)
			svc := newPlatformAdminService()
			svc.targetRole = tc.role
			svc.groups[3].Status = tc.status
			h, repo := newPlatformKeyHandler(svc)
			r := platformRouter(t, &adminaccess.Policy{FullAccess: true}, func(r *gin.Engine) {
				r.POST("/api/v1/admin/users/:id/api-keys", h.CreateUserAPIKey)
			})
			w := platformDoJSON(r, "POST", "/api/v1/admin/users/3/api-keys", tc.body, map[string]string{"Idempotency-Key": tc.key})
			require.Equal(t, tc.want, w.Code, w.Body.String())
			require.Empty(t, repo.created)
		})
	}
}
