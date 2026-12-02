package admin

import (
	"encoding/json"
	"net/http"
	"slices"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// adminUserResponse 对受限密钥使用字段白名单，避免完整管理员 DTO 新增字段时隐式扩大授权。
// 订阅及用量由各自的独立接口提供，用户资料接口不嵌入这些关联数据。
func adminUserResponse(c *gin.Context, user *service.User) any {
	principal := adminaccess.RestrictedFromContext(c.Request.Context())
	if principal == nil {
		return dto.UserFromServiceAdmin(user)
	}
	if user == nil {
		return nil
	}
	out := gin.H{"id": user.ID}
	permissions := principal.Policy.GlobalPermissions
	if slices.Contains(permissions, "users.read") {
		out["email"] = user.Email
		out["username"] = user.Username
		out["role"] = user.Role
		out["status"] = user.Status
		out["concurrency"] = user.Concurrency
		out["rpm_limit"] = user.RPMLimit
		out["last_active_at"] = user.LastActiveAt
		out["created_at"] = user.CreatedAt
		out["updated_at"] = user.UpdatedAt
		out["deleted_at"] = user.DeletedAt
	}
	if slices.Contains(permissions, "users.balance.read") {
		out["balance"] = user.Balance
		out["frozen_balance"] = user.FrozenBalance
		out["total_recharged"] = user.TotalRecharged
	}
	if slices.Contains(permissions, "groups.read") {
		out["allowed_groups"] = user.AllowedGroups
		out["restrict_public_groups"] = user.RestrictPublicGroups
		out["group_rates"] = user.GroupRates
	}
	return out
}

// scopedCreateUserFields 是分权限 key 创建用户时允许提交的字段。
var scopedCreateUserFields = []string{"email", "password", "username", "role", "balance", "attributes"}

// validateScopedCreateUserRequest 拒绝白名单外字段（400）以及管理员角色、非零余额（403）。
func validateScopedCreateUserRequest(c *gin.Context, req *CreateUserRequest) bool {
	var fields map[string]json.RawMessage
	if raw, ok := c.Get(gin.BodyBytesKey); ok {
		if body, isBytes := raw.([]byte); isBytes {
			_ = json.Unmarshal(body, &fields)
		}
	}
	for field := range fields {
		if !slices.Contains(scopedCreateUserFields, field) {
			response.BadRequest(c, "管理密钥创建用户不支持字段："+field)
			return false
		}
	}
	if req.Role != "" && req.Role != service.RoleUser {
		response.Error(c, http.StatusForbidden, "管理密钥只能创建普通用户")
		return false
	}
	if req.Balance != nil && *req.Balance != 0 {
		response.Error(c, http.StatusForbidden, "管理密钥创建用户不能设置初始余额")
		return false
	}
	return true
}

// scopedCreatedUserResponse 只返回创建确认所需字段及写入的属性。
func scopedCreatedUserResponse(user *service.User, attributes map[string]string) gin.H {
	if attributes == nil {
		attributes = map[string]string{}
	}
	return gin.H{"id": user.ID, "email": user.Email, "username": user.Username, "role": user.Role, "status": user.Status, "attributes": attributes}
}

// scopedAdminAPIKeyResponse 为分权限 key 裁剪调用 key 字段，不嵌入用户与分组配置。
func scopedAdminAPIKeyResponse(key *dto.APIKey) gin.H {
	if key == nil {
		return nil
	}
	return gin.H{"id": key.ID, "user_id": key.UserID, "name": key.Name, "key": key.Key, "group_id": key.GroupID, "status": key.Status, "created_at": key.CreatedAt}
}
