package admin

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *SettingHandler) SetImageUpscaleService(s *service.ImageUpscaleService) {
	h.imageUpscaleService = s
}

func (h *SettingHandler) GetImageUpscaleSettings(c *gin.Context) {
	if h.imageUpscaleService == nil {
		response.InternalError(c, "Image upscale service unavailable")
		return
	}
	cfg, err := h.imageUpscaleService.Get(c.Request.Context())
	if err != nil {
		response.InternalError(c, "Read image upscale settings failed")
		return
	}
	response.Success(c, cfg)
}
func (h *SettingHandler) UpdateImageUpscaleSettings(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.imageUpscaleService == nil {
		response.InternalError(c, "Image upscale service unavailable")
		return
	}
	var cfg service.ImageUpscaleSettings
	if c.ShouldBindJSON(&cfg) != nil {
		response.BadRequest(c, "Invalid image upscale settings")
		return
	}
	out, err := h.imageUpscaleService.Update(c.Request.Context(), cfg)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, out)
}
func (h *SettingHandler) CheckImageUpscaleHealth(c *gin.Context) {
	if h.imageUpscaleService == nil {
		response.InternalError(c, "Image upscale service unavailable")
		return
	}
	var req struct {
		Check string `json:"check"`
	}
	if c.ShouldBindJSON(&req) != nil || (req.Check != "healthz" && req.Check != "readyz") {
		response.BadRequest(c, "check must be healthz or readyz")
		return
	}
	out, err := h.imageUpscaleService.Health(c.Request.Context(), req.Check)
	if err != nil {
		response.BadRequest(c, "Image upscale health check failed")
		return
	}
	response.Success(c, out)
}
