package admin

import (
	"encoding/json"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/gin-gonic/gin"
)

// scopedAdminRedeemCode 为分权限 key 裁剪兑换码字段，不返回备注、关联用户与分组配置。
func scopedAdminRedeemCode(code *dto.AdminRedeemCode) gin.H {
	if code == nil {
		return nil
	}
	return gin.H{
		"id": code.ID, "code": code.Code, "type": code.Type, "value": code.Value, "status": code.Status,
		"used_by": code.UsedBy, "used_at": code.UsedAt, "created_at": code.CreatedAt, "expires_at": code.ExpiresAt,
	}
}

// adminRedeemResultResponse 在首次执行与缓存重放后统一裁剪 create-and-redeem 响应。
// 幂等存储会对 code 字段脱敏，code 由调用方提交，因此用请求值回填，保证首次与重放一致。
func adminRedeemResultResponse(c *gin.Context, data any, code string) any {
	if adminaccess.FromContext(c.Request.Context()) == nil {
		return data
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil
	}
	var result struct {
		RedeemCode *dto.AdminRedeemCode `json:"redeem_code"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return nil
	}
	if result.RedeemCode != nil {
		result.RedeemCode.Code = code
	}
	return gin.H{"redeem_code": scopedAdminRedeemCode(result.RedeemCode)}
}
