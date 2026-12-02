package admin

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// Kiro 系统设置 admin handler。
//
// 路由：
//
//	GET  /api/v1/admin/settings/kiro
//	PUT  /api/v1/admin/settings/kiro
//
// 与现有 OpenAI 设置（setting_handler_openai.go）的模式一致：独立 GET/PUT
// 接口，与通用 SystemSettings 解耦，避免散在 SystemSettings 大对象上。

// KiroSettingsDTO 是 Kiro 系统设置的传输形态。所有字段都是可读可写的，
// 缺省值由后端 service.defaultKiroSystemSettings 决定。
type KiroSettingsDTO struct {
	CreditUSDRate                 float64        `json:"credit_usd_rate"`
	DefaultRegion                 string         `json:"default_region"`
	DefaultProfileARN             string         `json:"default_profile_arn"`
	FreeModelIDs                  []string       `json:"free_model_ids"`
	PaidModelIDs                  []string       `json:"paid_model_ids"`
	DefaultContextWindow          int            `json:"default_context_window"`
	AccountRequestIntervalSeconds int            `json:"account_request_interval_seconds"`
	AccountQueueTimeoutSeconds    int            `json:"account_queue_timeout_seconds"`
	AccountQueueMaxSize           int            `json:"account_queue_max_size"`
	ModelContextWindows           map[string]int `json:"model_context_windows"`
	KeepHistoryImagesEnabled      bool           `json:"keep_history_images_enabled"`
	ManyImageDownscaleEnabled     bool           `json:"many_image_downscale_enabled"`
}

// UpdateKiroSettingsRequest 支持部分更新：客户端只传需要修改的字段，未传字段
// 保留原值。指针类型的零值（nil）即"不修改"。
type UpdateKiroSettingsRequest struct {
	CreditUSDRate                 *float64       `json:"credit_usd_rate"`
	DefaultRegion                 *string        `json:"default_region"`
	DefaultProfileARN             *string        `json:"default_profile_arn"`
	FreeModelIDs                  []string       `json:"free_model_ids"`
	PaidModelIDs                  []string       `json:"paid_model_ids"`
	DefaultContextWindow          *int           `json:"default_context_window"`
	AccountRequestIntervalSeconds *int           `json:"account_request_interval_seconds"`
	AccountQueueTimeoutSeconds    *int           `json:"account_queue_timeout_seconds"`
	AccountQueueMaxSize           *int           `json:"account_queue_max_size"`
	ModelContextWindows           map[string]int `json:"model_context_windows"`
	KeepHistoryImagesEnabled      *bool          `json:"keep_history_images_enabled"`
	ManyImageDownscaleEnabled     *bool          `json:"many_image_downscale_enabled"`
}

type SyncKiroModelListRequest struct {
	Tier      string `json:"tier"`
	AccountID int64  `json:"account_id"`
}

// GetKiroSettings 返回当前 Kiro 系统设置（缺省值已由 service 层补齐）。
func (h *SettingHandler) GetKiroSettings(c *gin.Context) {
	settings, err := h.settingService.GetKiroSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, kiroSettingsDTOFromService(settings))
}

// UpdateKiroSettings 写入 Kiro 系统设置。
//   - 部分更新：未提供的字段保留旧值
//   - 校验：CreditUSDRate ∈ (0, 100)
//   - 校验失败返回 400；持久化失败返回 500
func (h *SettingHandler) UpdateKiroSettings(c *gin.Context) {
	var req UpdateKiroSettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	ctx := c.Request.Context()
	current, err := h.settingService.GetKiroSettings(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	merged := mergeKiroSettings(current, &req)
	if err := h.settingService.UpdateKiroSettings(ctx, merged); err != nil {
		// 校验类错误用 400，DB/未配置类错误用 500
		if isKiroValidationError(err) {
			response.BadRequest(c, err.Error())
			return
		}
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, kiroSettingsDTOFromService(merged))
}

func (h *SettingHandler) SyncKiroModelList(c *gin.Context) {
	var req SyncKiroModelListRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	tier := strings.ToLower(strings.TrimSpace(req.Tier))
	if tier != "free" && tier != "paid" {
		response.BadRequest(c, "tier must be free or paid")
		return
	}
	if req.AccountID <= 0 {
		response.BadRequest(c, "account_id is required")
		return
	}
	if h.adminService == nil || h.kiroModelService == nil {
		response.InternalError(c, "Kiro model sync dependencies are not configured")
		return
	}

	ctx := c.Request.Context()
	account, err := h.adminService.GetAccount(ctx, req.AccountID)
	if err != nil || account == nil {
		response.BadRequest(c, "Kiro account not found")
		return
	}
	if account.Platform != service.PlatformKiro {
		response.BadRequest(c, "account platform must be kiro")
		return
	}
	isFree := service.KiroAccountHasFreeSubscription(account)
	if tier == "free" && !isFree {
		response.BadRequest(c, "tier free requires a Kiro Free account")
		return
	}
	if tier == "paid" && isFree {
		response.BadRequest(c, "tier paid requires a non-Free Kiro account")
		return
	}

	models, err := h.kiroModelService.FetchAvailableModelsForAccount(ctx, account)
	if err != nil {
		response.InternalError(c, "Failed to fetch Kiro models: "+err.Error())
		return
	}
	ids := make([]string, 0, len(models))
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	ids = normalizeKiroModelIDsForHandler(ids)
	if len(ids) == 0 {
		response.BadRequest(c, "fetched Kiro model list is empty")
		return
	}

	current, err := h.settingService.GetKiroSettings(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	merged := *current
	if tier == "free" {
		merged.FreeModelIDs = ids
	} else {
		merged.PaidModelIDs = ids
	}
	if err := h.settingService.UpdateKiroSettings(ctx, &merged); err != nil {
		if isKiroValidationError(err) {
			response.BadRequest(c, err.Error())
			return
		}
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, kiroSettingsDTOFromService(&merged))
}

func kiroSettingsDTOFromService(in *service.KiroSystemSettings) KiroSettingsDTO {
	if in == nil {
		return KiroSettingsDTO{}
	}
	return KiroSettingsDTO{
		CreditUSDRate:                 in.CreditUSDRate,
		DefaultRegion:                 in.DefaultRegion,
		DefaultProfileARN:             in.DefaultProfileARN,
		FreeModelIDs:                  append([]string(nil), in.FreeModelIDs...),
		PaidModelIDs:                  append([]string(nil), in.PaidModelIDs...),
		DefaultContextWindow:          in.DefaultContextWindow,
		AccountRequestIntervalSeconds: in.AccountRequestIntervalSeconds,
		AccountQueueTimeoutSeconds:    in.AccountQueueTimeoutSeconds,
		AccountQueueMaxSize:           in.AccountQueueMaxSize,
		ModelContextWindows:           copyKiroModelContextWindows(in.ModelContextWindows),
		KeepHistoryImagesEnabled:      in.KeepHistoryImagesEnabled,
		ManyImageDownscaleEnabled:     in.ManyImageDownscaleEnabled,
	}
}

func mergeKiroSettings(base *service.KiroSystemSettings, req *UpdateKiroSettingsRequest) *service.KiroSystemSettings {
	out := *base
	if req == nil {
		return &out
	}
	if req.CreditUSDRate != nil {
		out.CreditUSDRate = *req.CreditUSDRate
	}
	if req.DefaultRegion != nil {
		out.DefaultRegion = strings.TrimSpace(*req.DefaultRegion)
	}
	if req.DefaultProfileARN != nil {
		out.DefaultProfileARN = strings.TrimSpace(*req.DefaultProfileARN)
	}
	if req.FreeModelIDs != nil {
		out.FreeModelIDs = normalizeKiroModelIDsForHandler(req.FreeModelIDs)
	}
	if req.PaidModelIDs != nil {
		out.PaidModelIDs = normalizeKiroModelIDsForHandler(req.PaidModelIDs)
	}
	if req.DefaultContextWindow != nil {
		out.DefaultContextWindow = *req.DefaultContextWindow
	}
	if req.AccountRequestIntervalSeconds != nil {
		out.AccountRequestIntervalSeconds = *req.AccountRequestIntervalSeconds
	}
	if req.AccountQueueTimeoutSeconds != nil {
		out.AccountQueueTimeoutSeconds = *req.AccountQueueTimeoutSeconds
	}
	if req.AccountQueueMaxSize != nil {
		out.AccountQueueMaxSize = *req.AccountQueueMaxSize
	}
	if req.ModelContextWindows != nil {
		out.ModelContextWindows = copyKiroModelContextWindows(req.ModelContextWindows)
	}
	if req.KeepHistoryImagesEnabled != nil {
		out.KeepHistoryImagesEnabled = *req.KeepHistoryImagesEnabled
	}
	if req.ManyImageDownscaleEnabled != nil {
		out.ManyImageDownscaleEnabled = *req.ManyImageDownscaleEnabled
	}
	return &out
}

// isKiroValidationError 判断 service 层错误是否属于"配置非法"，用于决定 HTTP 状态码。
func normalizeKiroModelIDsForHandler(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func copyKiroModelContextWindows(in map[string]int) map[string]int {
	if in == nil {
		return nil
	}
	out := make(map[string]int, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func isKiroValidationError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "credit_usd_rate") ||
		strings.Contains(msg, "default_region") ||
		strings.Contains(msg, "default_profile_arn") ||
		strings.Contains(msg, "free_model_ids") ||
		strings.Contains(msg, "paid_model_ids") ||
		strings.Contains(msg, "default_context_window") ||
		strings.Contains(msg, "account_request_interval_seconds") ||
		strings.Contains(msg, "account_queue_timeout_seconds") ||
		strings.Contains(msg, "account_queue_max_size") ||
		strings.Contains(msg, "model_context_windows")
}
