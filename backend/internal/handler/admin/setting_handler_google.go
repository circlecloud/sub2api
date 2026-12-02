package admin

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *SettingHandler) GetGoogleSettings(c *gin.Context) {
	if h == nil || h.settingService == nil {
		response.InternalError(c, "Google settings dependencies are not configured")
		return
	}
	settings, err := h.settingService.GetGoogleSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, settings)
}

func (h *SettingHandler) UpdateGoogleSettings(c *gin.Context) {
	var patch service.GoogleSettingsPatch
	if err := c.ShouldBindJSON(&patch); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if h == nil || h.settingService == nil {
		response.InternalError(c, "Google settings dependencies are not configured")
		return
	}
	settings, err := h.settingService.UpdateGoogleSettings(c.Request.Context(), &patch)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, settings)
}
